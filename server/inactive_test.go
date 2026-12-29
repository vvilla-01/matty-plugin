package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/mattermost/mattermost/server/public/pluginapi/cluster"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// Inactive accounts (inactive.go): what counts as using an account, when one
// goes, what is done to it, and what the admins see. The database is a table
// in memory that Mattermost's own part (UpdateUserAuth, UpdateUserActive)
// changes as the real one does; inactive_e2e_test.go holds the queries to a
// real database.

const inactiveAdmin = "uid-victor"

// inactiveStart is the scene's clock at the start.
var inactiveStart = time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

func inactiveDaysAgo(days int) int64 {
	return inactiveStart.AddDate(0, 0, -days).UnixMilli()
}

// fakeInactivePerson is a row of Users with its Status, Sessions and Posts.
type fakeInactivePerson struct {
	inactiveAccount
	PostedAt  int64
	ViewedAt  int64
	Email     string
	Zone      string
	Password  string // Mattermost's column; the account read says whether it is empty
	Remote    bool
	DeletedAt int64
}

type inactiveScene struct {
	t      *testing.T
	p      *Plugin
	api    *plugintest.API
	kv     map[string][]byte
	faults *kvFaults

	mu       sync.Mutex
	clock    time.Time
	database string
	people   map[string]*fakeInactivePerson
	readErr  error
	calls    []string        // what was asked of Mattermost, in order
	refuse   map[string]bool // refused, and nothing done
	fail     map[string]bool // done, and an error all the same
	tokens   bool            // whether the server takes access tokens
	told     []string        // to the admins
	warned   []string        // to the owners, each with whose it is
	mailOff  string          // as in inactiveStatus
	audits   []*model.AuditRecord
	onWait   func()
	onRead   func(id string) // as an account, or with "" everybody's, is read
}

func newInactiveScene(t *testing.T) *inactiveScene {
	t.Helper()

	kv := map[string][]byte{}
	p, _, faults := kvBackedPluginWithFaultsOn(kv, &kvFaults{readFails: map[string]bool{}, writeFails: map[string]bool{}, writes: map[string]int{}})
	api, ok := p.API.(*plugintest.API)
	require.True(t, ok)

	s := &inactiveScene{t: t, p: p, api: api, kv: kv, faults: faults, clock: inactiveStart, database: "postgres", people: map[string]*fakeInactivePerson{}, refuse: map[string]bool{}, fail: map[string]bool{}, tokens: true}

	api.On("GetConfig").Return(func() *model.Config {
		s.mu.Lock()
		defer s.mu.Unlock()
		database, tokens, mails := s.database, s.tokens, s.mailOff != inactiveMailNotifications
		cfg := &model.Config{}
		cfg.SqlSettings.DriverName = &database
		if tokens { // a false never gets here, as in life
			cfg.ServiceSettings.EnableUserAccessTokens = &tokens
		}
		if mails {
			cfg.EmailSettings.SendEmailNotifications = &mails
		}
		cfg.EmailSettings.SMTPServer, cfg.EmailSettings.SMTPPort = model.NewPointer("mail.example.org"), model.NewPointer("25")
		if s.mailOff == inactiveMailServer {
			cfg.EmailSettings.SMTPServer, cfg.EmailSettings.SMTPPort = model.NewPointer(model.EmailSMTPDefaultServer), model.NewPointer(model.EmailSMTPDefaultPort)
		}

		return cfg
	}).Maybe()
	api.On("HasPermissionTo", mock.Anything, model.PermissionManageSystem).Return(func(userID string, _ *model.Permission) bool {
		return userID == inactiveAdmin
	}).Maybe()
	api.On("GetUser", mock.Anything).Return(func(userID string) (*model.User, *model.AppError) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.refuse["read "+userID] {
			return nil, model.NewAppError("fake", "read was refused", nil, "", http.StatusInternalServerError)
		}
		person := s.people[userID]

		return &model.User{Id: model.NewId(), Username: person.Username, Email: person.Email, CreateAt: person.CreateAt, UpdateAt: person.UpdateAt, Locale: "en", Timezone: model.StringMap{"useAutomaticTimezone": "true", "automaticTimezone": person.Zone}}, nil
	}).Maybe()
	api.On("UpdateUserAuth", mock.Anything, mock.Anything).Return(func(userID string, auth *model.UserAuth) (*model.UserAuth, *model.AppError) {
		require.Equal(t, &model.UserAuth{}, auth, "it stays an account with a password of its own")
		return auth, s.asked("erase", userID, func(person *fakeInactivePerson) {
			person.Password, person.SessionAt = "", 0
		})
	}).Maybe()
	api.On("UpdateUserActive", mock.Anything, mock.Anything).Return(func(userID string, active bool) *model.AppError {
		require.False(t, active, "nobody is ever activated")
		return s.asked("deactivate", userID, func(person *fakeInactivePerson) {
			person.DeletedAt, person.SessionAt = s.clock.UnixMilli(), 0
		})
	}).Maybe()
	api.On("GetUsers", mock.Anything).Return([]*model.User{{Id: inactiveAdmin, Username: "victor", Roles: "system_user system_admin"}}, (*model.AppError)(nil)).Maybe()
	api.On("GetDirectChannel", "uid-bot", mock.Anything).Return(func(_, other string) (*model.Channel, *model.AppError) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.refuse["open "+other] {
			return nil, model.NewAppError("fake", "open was refused", nil, "", http.StatusForbidden)
		}

		return &model.Channel{Id: "dm-" + other}, nil
	}).Maybe()
	api.On("CreatePost", mock.Anything).Return(func(post *model.Post) (*model.Post, *model.AppError) {
		require.Equal(t, "uid-bot", post.UserId)
		s.mu.Lock()
		defer s.mu.Unlock()
		to := strings.TrimPrefix(post.ChannelId, "dm-")
		switch {
		case s.refuse["write "+to]:
			return nil, model.NewAppError("fake", "write was refused", nil, "", http.StatusInternalServerError)
		case to == inactiveAdmin:
			s.told = append(s.told, post.Message)
		default:
			s.warned = append(s.warned, to+": "+post.Message)
		}

		return post, nil
	}).Maybe()
	api.On("LogAuditRec", mock.Anything).Run(func(args mock.Arguments) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.audits = append(s.audits, args.Get(0).(*model.AuditRecord))
	}).Return().Maybe()
	for _, level := range []string{"LogInfo", "LogWarn"} {
		for pairs := range 7 {
			args := []any{mock.Anything}
			for range pairs * 2 {
				args = append(args, mock.Anything)
			}
			api.On(level, args...).Return().Maybe()
		}
	}

	p.bridgeLock.Lock()
	p.botUserID = "uid-bot"
	p.bridgeLock.Unlock()

	r := p.inactives()
	r.now = s.now
	r.wait = func(ctx context.Context, _ time.Duration) bool {
		s.mu.Lock()
		then := s.onWait
		s.mu.Unlock()
		if then != nil {
			then()
		}

		return ctx.Err() == nil
	}
	r.pause = func(time.Duration) {}
	r.store = func(*Plugin) (inactiveStore, error) { return s, nil }
	r.schedule = func(cluster.JobPluginAPI, func()) (clipsJob, error) { return nil, nil }
	p.lastSeen().now = s.now

	// Both steps together after thirty days, but where a test is about one
	// after the other (twoSteps).
	p.setConfiguration(&configuration{EnableInactiveAccounts: true, InactiveDays: 30, InactiveDeactivateDays: 30})

	s.person("uid-victor", "victor", 400).Roles = "system_user system_admin"

	// The save that switched it on.
	p.inactiveConfigured()

	return s
}

// person is somebody last used that many days before the scene starts.
func (s *inactiveScene) person(id, name string, days int) *fakeInactivePerson {
	at := inactiveDaysAgo(days)
	person := &fakeInactivePerson{
		inactiveAccount: inactiveAccount{ID: id, Username: name, Roles: "system_user", CreateAt: at, UpdateAt: at},
		Password:        "secret",
		Email:           name + "@example.com",
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.people[id] = person

	return person
}

func (s *inactiveScene) edit(id string, change func(*fakeInactivePerson)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change(s.people[id])
}

func (s *inactiveScene) of(id string) fakeInactivePerson {
	s.mu.Lock()
	defer s.mu.Unlock()

	return *s.people[id]
}

// asked is Mattermost doing something to an account, or refusing to.
func (s *inactiveScene) asked(what, id string, change func(*fakeInactivePerson)) *model.AppError {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.calls = append(s.calls, what+" "+id)
	if s.refuse[what+" "+id] {
		return model.NewAppError("fake", what+" was refused", nil, "", http.StatusInternalServerError)
	}
	person := s.people[id]
	change(person)
	person.UpdateAt = s.clock.UnixMilli()
	if s.fail[what+" "+id] {
		return model.NewAppError("fake", what+" failed at the end", nil, "", http.StatusInternalServerError)
	}

	return nil
}

func (s *inactiveScene) accounts(_ context.Context, id string, now int64) ([]inactiveAccount, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	require.Equal(s.t, s.clock.UnixMilli(), now)
	if then := s.onRead; then != nil {
		s.mu.Unlock()
		then(id)
		s.mu.Lock()
	}
	if s.readErr != nil {
		return nil, s.readErr
	}
	var accounts []inactiveAccount
	for _, person := range s.people {
		if person.DeletedAt == 0 && !person.Remote && (id == "" || person.ID == id) {
			account := person.inactiveAccount
			account.Password = person.Password != ""
			accounts = append(accounts, account)
		}
	}

	return accounts, nil
}

func (s *inactiveScene) posted(_ context.Context, since int64, ids []string) (map[string]int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	newest := map[string]int64{}
	for _, id := range ids {
		if at := s.people[id].PostedAt; at >= since && at != 0 {
			newest[id] = at
		}
	}

	return newest, s.readErr
}

func (s *inactiveScene) viewed(_ context.Context, ids []string) (map[string]int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	newest := map[string]int64{}
	for _, id := range ids {
		newest[id] = s.people[id].ViewedAt
	}

	return newest, s.readErr
}

func (s *inactiveScene) now() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.clock
}

func (s *inactiveScene) configure(change func(*configuration)) {
	cfg := *s.p.getConfiguration()
	change(&cfg)
	s.p.setConfiguration(&cfg)
	s.p.inactiveConfigured()
}

// goOn lets time pass with the job looking every half hour, as it does while
// the server runs.
func (s *inactiveScene) goOn(d time.Duration) {
	for passed := time.Duration(0); passed < d; passed += inactiveJobEvery {
		s.jump(inactiveJobEvery)
		s.p.inactiveTick(context.Background())
	}
}

// jump lets time pass with nothing running.
func (s *inactiveScene) jump(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clock = s.clock.Add(d)
}

func (s *inactiveScene) asks() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	calls := s.calls
	s.calls = nil

	return calls
}

func (s *inactiveScene) status() inactiveStatus {
	return s.p.inactiveStatusNow(context.Background())
}

func inactiveNames(status inactiveStatus) []string {
	names := []string{}
	for _, next := range status.Next {
		names = append(names, next.Username)
	}

	return names
}

func TestInactiveAccountsAreLeftAloneUntilAnAdminSwitchesItOn(t *testing.T) {
	require.Equal(t, false, manifestDefaults(t)["EnableInactiveAccounts"])
	require.EqualValues(t, 30, manifestDefaults(t)["InactiveDays"])
	require.EqualValues(t, 60, manifestDefaults(t)["InactiveDeactivateDays"])

	s := newInactiveScene(t)
	s.person("uid-bob", "bob", 90)
	s.configure(func(c *configuration) { c.EnableInactiveAccounts = false })
	s.goOn(72 * time.Hour)
	require.Empty(t, s.asks())
	require.Equal(t, &inactiveState{}, s.p.mustInactiveState(t), "nothing is counted from")

	// The card says who would go, all the same.
	status := s.status()
	require.False(t, status.On)
	require.Equal(t, 1, status.Due)
	require.Equal(t, []string{"bob"}, inactiveNames(status))
	require.Zero(t, status.StartsAt)
}

// The whole of it: nobody goes for a day; then whoever has been away long
// enough has the password erased first and is deactivated after it, and the
// admins are told once.
func TestAnInactiveAccountLosesItsPasswordAndIsDeactivatedADayAfterItIsSwitchedOn(t *testing.T) {
	s := newInactiveScene(t)
	s.person("uid-bob", "bob", 90)
	s.person("uid-carol", "carol", 10)
	s.person("uid-dave", "dave", 45).AuthService = "gitlab"
	s.person("uid-relay", "relay", 90).Bot = true
	s.person("uid-far", "far", 90).Remote = true

	status := s.status()
	require.Equal(t, inactiveStart.Add(24*time.Hour).UnixMilli(), status.StartsAt)
	require.Equal(t, []string{"bob", "dave", "carol"}, inactiveNames(status))
	require.Equal(t, status.StartsAt, status.Next[0].At, "nobody goes before the wait is over")
	require.Equal(t, inactiveDaysAgo(90), status.Next[0].Last)
	require.Equal(t, inactiveStart.AddDate(0, 0, 20).UnixMilli(), status.Next[2].At)
	require.Equal(t, 2, status.Due)
	require.Equal(t, 3, status.Accounts)
	require.Equal(t, 1, status.Admins)

	s.goOn(23*time.Hour + 30*time.Minute)
	require.Empty(t, s.asks())

	s.goOn(30 * time.Minute)
	require.Equal(t, []string{"erase uid-bob", "deactivate uid-bob", "deactivate uid-dave"}, s.asks(),
		"the password goes first, and one that signs in through GitLab has none here")
	require.Empty(t, s.of("uid-bob").Password)
	require.NotZero(t, s.of("uid-bob").DeletedAt)
	require.Equal(t, "secret", s.of("uid-carol").Password)
	require.Zero(t, s.of("uid-victor").DeletedAt, "a system admin is never deactivated")
	require.Zero(t, s.of("uid-relay").DeletedAt)
	require.Zero(t, s.of("uid-far").DeletedAt)

	require.Equal(t, []string{strings.Join([]string{
		"2 accounts were deactivated after 30 days without activity:",
		"- @bob, last used on " + time.UnixMilli(inactiveDaysAgo(90)).Format(inactiveDateLayout),
		"- @dave, last used on " + time.UnixMilli(inactiveDaysAgo(45)).Format(inactiveDateLayout),
		"",
		"To let somebody back in, activate the account in **System Console > Users**. Their old password no longer works: they choose a new one with **Forgot your password?**, or you set one there.",
	}, "\n")}, s.told)
	require.Len(t, s.audits, 2)
	require.Equal(t, "mattyDeactivateInactive", s.audits[0].EventName)
	require.Equal(t, model.AuditStatusSuccess, s.audits[0].Status)

	status = s.status()
	require.Zero(t, status.StartsAt)
	require.Equal(t, []string{"carol"}, inactiveNames(status))
	require.Len(t, status.Log, 2)
	require.Equal(t, "dave", status.Log[0].Username, "the newest first")
	require.False(t, status.Log[0].Password)
	require.True(t, status.Log[1].Password)
	require.Zero(t, status.Due)

	// Carol goes on her own thirtieth day, and nobody is told anything in
	// between.
	s.goOn(18*24*time.Hour + 23*time.Hour + 30*time.Minute)
	require.Empty(t, s.asks())
	require.Len(t, s.told, 1)
	s.goOn(30 * time.Minute)
	require.Equal(t, []string{"erase uid-carol", "deactivate uid-carol"}, s.asks())
	require.Contains(t, s.told[1], "1 account was deactivated after 30 days without activity:\n- @carol, last used on ")
	require.Empty(t, s.p.mustInactiveState(t).Tried, "nothing is left over from an attempt that went through")
}

func (p *Plugin) mustInactiveState(t *testing.T) *inactiveState {
	t.Helper()
	state, _, err := p.inactiveStateNow()
	require.NoError(t, err)

	return &state
}

// inactiveBothSteps is a scene as the settings are on a new server: the
// password goes after thirty days and the account after sixty. The day's wait is
// over.
func inactiveBothSteps(t *testing.T) *inactiveScene {
	t.Helper()
	s := newInactiveScene(t)
	s.configure(func(c *configuration) { c.InactiveDays, c.InactiveDeactivateDays = 0, 0 })
	require.Equal(t, inactiveStart.Add(24*time.Hour).UnixMilli(), s.status().StartsAt, "more days start no wait")
	s.goOn(24 * time.Hour)

	return s
}

// lastUsed is somebody last used that many days before now.
func (s *inactiveScene) lastUsed(id, name string, days int) *fakeInactivePerson {
	person := s.person(id, name, 0)
	at := s.now().AddDate(0, 0, -days).UnixMilli()
	person.CreateAt, person.UpdateAt = at, at

	return person
}

// The whole of the two steps: after thirty days without use the password goes
// and the account stays, and after sixty, counted from the same day, the
// account is deactivated.
func TestThePasswordGoesAfterThirtyDaysAndTheAccountAfterSixty(t *testing.T) {
	s := inactiveBothSteps(t)
	bob := s.lastUsed("uid-bob", "bob", 0)
	bob.StatusAt, bob.SessionAt = s.now().UnixMilli(), s.now().UnixMilli()
	bob.CreateAt, bob.UpdateAt = 1, 1
	s.lastUsed("uid-dave", "dave", 0).AuthService = "gitlab"
	last := s.now()

	status := s.status()
	require.Equal(t, 30, status.PasswordDays)
	require.Equal(t, 60, status.Days)
	require.Equal(t, []string{"bob", "dave"}, inactiveNames(status), "whose password goes first is first")
	require.Equal(t, inactiveNext{UserID: "uid-bob", Username: "bob", Last: last.UnixMilli(), PasswordAt: last.AddDate(0, 0, 30).UnixMilli(), At: last.AddDate(0, 0, 60).UnixMilli()}, status.Next[0])
	require.Equal(t, inactiveNext{UserID: "uid-dave", Username: "dave", Last: last.UnixMilli(), At: last.AddDate(0, 0, 60).UnixMilli()}, status.Next[1])

	s.goOn(29*24*time.Hour + 23*time.Hour + 30*time.Minute)
	require.Empty(t, s.asks())
	require.Zero(t, s.status().PasswordsDue)
	s.jump(30 * time.Minute)
	status = s.status()
	require.Equal(t, 1, status.PasswordsDue)
	require.Zero(t, status.Due)
	s.p.inactiveTick(context.Background())
	require.Equal(t, []string{"erase uid-bob"}, s.asks())
	require.Empty(t, s.of("uid-bob").Password)
	require.Zero(t, s.of("uid-bob").DeletedAt)
	require.Equal(t, []string{strings.Join([]string{
		"The password of 1 account was reset after 30 days without activity:",
		"- @bob, last used on " + last.Format(inactiveDateLayout),
		"",
		"The account is still active. Whoever comes back chooses a new password with **Forgot your password?**, or you set one in **System Console > Users**. An account nobody uses for 60 days is deactivated.",
	}, "\n")}, s.told)
	require.Len(t, s.audits, 1)
	require.Equal(t, "mattyResetInactivePassword", s.audits[0].EventName)
	require.Equal(t, false, s.audits[0].EventData.ResultState["deactivated"])

	// A tab that had stood open all that time closes with its session, and
	// Mattermost takes that for activity.
	s.edit("uid-bob", func(p *fakeInactivePerson) { p.StatusAt = s.clock.Add(5 * time.Minute).UnixMilli() })
	s.goOn(30 * time.Minute)
	status = s.status()
	require.Equal(t, inactiveNext{UserID: "uid-bob", Username: "bob", Last: last.UnixMilli(), Reset: true, At: last.AddDate(0, 0, 60).UnixMilli()}, status.Next[0])
	require.Len(t, status.Log, 1)
	require.True(t, status.Log[0].PasswordOnly)
	require.Equal(t, 30, status.Log[0].Days)
	require.Zero(t, status.PasswordsDue)

	s.goOn(29*24*time.Hour + 23*time.Hour)
	require.Empty(t, s.asks())
	require.Len(t, s.told, 1)
	s.goOn(30 * time.Minute)
	require.ElementsMatch(t, []string{"deactivate uid-bob", "deactivate uid-dave"}, s.asks())
	require.Contains(t, s.told[1], "2 accounts were deactivated after 60 days without activity:\n- @")
	require.Contains(t, s.told[1], "- @bob, last used on "+last.Format(inactiveDateLayout))
	require.Contains(t, s.told[1], "Their old password no longer works")
	require.Empty(t, s.p.mustInactiveState(t).Tried)
	log := s.status().Log
	require.Len(t, log, 3)
	for _, entry := range log[:2] {
		require.Equal(t, 60, entry.Days)
		require.False(t, entry.PasswordOnly)
		require.Equal(t, entry.Username == "bob", entry.Password)
	}
}

// Whoever has been away for more than the second number of days when it is
// switched on is deactivated at the first look, and the others only lose their
// password. One message tells of both.
func TestTheFirstLookDoesBothSteps(t *testing.T) {
	s := newInactiveScene(t)
	s.configure(func(c *configuration) { c.InactiveDays, c.InactiveDeactivateDays = 30, 60 })
	s.person("uid-bob", "bob", 90)
	s.person("uid-carol", "carol", 45)
	s.person("uid-erin", "erin", 40)
	s.person("uid-dave", "dave", 45).AuthService = "saml"
	status := s.status()
	require.Equal(t, 1, status.Due)
	require.Equal(t, 2, status.PasswordsDue)
	require.Equal(t, []string{"bob", "carol", "erin", "dave"}, inactiveNames(status))
	require.Equal(t, status.StartsAt, status.Next[1].PasswordAt)
	require.Equal(t, inactiveStart.AddDate(0, 0, 15).UnixMilli(), status.Next[1].At)

	s.goOn(24 * time.Hour)
	require.Equal(t, []string{"erase uid-bob", "deactivate uid-bob", "erase uid-carol", "erase uid-erin"}, s.asks())
	require.Len(t, s.told, 1)
	require.Contains(t, s.told[0], "1 account was deactivated after 60 days without activity:\n- @bob, last used on ")
	require.Contains(t, s.told[0], "\n\nThe passwords of 2 accounts were reset after 30 days without activity:\n- @carol, last used on ")
	require.Contains(t, s.told[0], "The accounts are still active.")

	// Each goes on its own sixtieth day.
	s.goOn(14*24*time.Hour - 30*time.Minute)
	require.Empty(t, s.asks())
	s.goOn(30 * time.Minute)
	require.ElementsMatch(t, []string{"deactivate uid-carol", "deactivate uid-dave"}, s.asks())
	s.goOn(5 * 24 * time.Hour)
	require.Equal(t, []string{"deactivate uid-erin"}, s.asks())
}

// Whoever comes back between the two steps has all of the days again.
func TestSomebodyBackAfterTheirPasswordWasResetStartsAfresh(t *testing.T) {
	for name, back := range map[string]struct {
		after time.Duration
		do    func(p *fakeInactivePerson, now int64)
		asks  []string
	}{
		"with a new password": {5 * 24 * time.Hour, func(p *fakeInactivePerson, now int64) {
			p.Password, p.UpdateAt = "another", now
		}, []string{"erase uid-bob"}},
		"with a new password in the same minute": {10 * time.Second, func(p *fakeInactivePerson, now int64) {
			p.Password, p.UpdateAt = "another", now
		}, []string{"erase uid-bob"}},
		"with a new password on the last day": {30*24*time.Hour - time.Minute, func(p *fakeInactivePerson, now int64) {
			p.Password, p.UpdateAt = "another", now
		}, []string{"erase uid-bob"}},
		"switched to GitLab": {5 * 24 * time.Hour, func(p *fakeInactivePerson, now int64) {
			p.AuthService, p.UpdateAt, p.LoginAt = "gitlab", now, now
		}, nil},
		"with a session that was not ended": {5 * 24 * time.Hour, func(p *fakeInactivePerson, now int64) {
			p.SessionAt, p.StatusAt = now, now
		}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			s := inactiveBothSteps(t)
			s.lastUsed("uid-bob", "bob", 30)
			s.p.inactiveTick(context.Background())
			require.Equal(t, []string{"erase uid-bob"}, s.asks())
			require.True(t, s.p.mustInactiveState(t).Tried["uid-bob"].Reset)

			s.goOn(back.after.Truncate(inactiveJobEvery))
			s.jump(back.after % inactiveJobEvery)
			s.edit("uid-bob", func(p *fakeInactivePerson) { back.do(p, s.clock.UnixMilli()) })
			at := s.now()
			s.p.inactiveTick(context.Background())
			require.Empty(t, s.p.mustInactiveState(t).Tried)
			status := s.status()
			require.Equal(t, at.UnixMilli(), status.Next[0].Last)
			require.Equal(t, strings.HasPrefix(name, "with a session"), status.Next[0].Reset, "the card says so while there is no other")
			require.Equal(t, at.AddDate(0, 0, 60).UnixMilli(), status.Next[0].At)

			s.goOn(30*24*time.Hour - inactiveJobEvery)
			require.Empty(t, s.asks())
			s.goOn(inactiveJobEvery)
			require.Equal(t, back.asks, s.asks())
			s.goOn(30*24*time.Hour - inactiveJobEvery)
			require.Empty(t, s.asks())
			s.goOn(inactiveJobEvery)
			require.Equal(t, []string{"deactivate uid-bob"}, s.asks())
		})
	}
}

// An account that is named on the list, made an admin's or given to a program
// between the two steps stays, without its password.
func TestAnAccountIsLeftAloneBetweenTheTwoSteps(t *testing.T) {
	for name, change := range map[string]func(*inactiveScene){
		"named on the list": func(s *inactiveScene) { s.configure(func(c *configuration) { c.InactiveKeep = "bob" }) },
		"a system admin": func(s *inactiveScene) {
			s.edit("uid-bob", func(p *fakeInactivePerson) { p.Roles = "system_user system_admin" })
		},
		"used by a program": func(s *inactiveScene) { s.edit("uid-bob", func(p *fakeInactivePerson) { p.Token = true }) },
	} {
		t.Run(name, func(t *testing.T) {
			s := inactiveBothSteps(t)
			s.lastUsed("uid-bob", "bob", 30)
			s.goOn(24 * time.Hour)
			require.Equal(t, []string{"erase uid-bob"}, s.asks())
			change(s)
			s.goOn(90 * 24 * time.Hour)
			require.Empty(t, s.asks())
			require.Empty(t, s.status().Next)
		})
	}
}

// Switching it off after the first step and on again much later gives a day to
// look at the card, and then goes on where it was: nobody has come back.
func TestTheSecondStepAfterItWasSwitchedOff(t *testing.T) {
	s := inactiveBothSteps(t)
	s.lastUsed("uid-bob", "bob", 30)
	s.p.inactiveTick(context.Background())
	require.Equal(t, []string{"erase uid-bob"}, s.asks())
	s.configure(func(c *configuration) { c.EnableInactiveAccounts = false })
	s.goOn(60 * 24 * time.Hour)
	status := s.status()
	require.Equal(t, 1, status.Due)
	require.True(t, status.Next[0].Reset)
	s.configure(func(c *configuration) { c.EnableInactiveAccounts = true })
	s.goOn(23*time.Hour + 30*time.Minute)
	require.Empty(t, s.asks())
	s.goOn(30 * time.Minute)
	require.Equal(t, []string{"deactivate uid-bob"}, s.asks())
}

// Lowering either number gives a day to look at the card first, also when it
// is the other that decides; raising them, or a number that changes nothing,
// does not.
func TestLoweringEitherNumberOfDaysStartsTheWaitAgain(t *testing.T) {
	for name, c := range map[string]struct {
		from, to [2]int
		waits    bool
	}{
		"the password sooner":                       {[2]int{30, 60}, [2]int{20, 60}, true},
		"the account sooner":                        {[2]int{30, 60}, [2]int{30, 50}, true},
		"both later":                                {[2]int{30, 60}, [2]int{40, 90}, false},
		"the password later":                        {[2]int{30, 60}, [2]int{60, 60}, false},
		"the password later and the account sooner": {[2]int{30, 60}, [2]int{40, 50}, true},
		"the account sooner than the password":      {[2]int{30, 30}, [2]int{30, 10}, false},
		"the defaults written out":                  {[2]int{0, 0}, [2]int{30, 60}, false},
		"the password alone, which held both up":    {[2]int{90, 60}, [2]int{30, 60}, true},
	} {
		t.Run(name, func(t *testing.T) {
			s := newInactiveScene(t)
			s.configure(func(cfg *configuration) { cfg.InactiveDays, cfg.InactiveDeactivateDays = c.from[0], c.from[1] })
			s.goOn(48 * time.Hour)
			require.Zero(t, s.status().StartsAt)
			s.configure(func(cfg *configuration) { cfg.InactiveDays, cfg.InactiveDeactivateDays = c.to[0], c.to[1] })
			want := int64(0)
			if c.waits {
				want = s.now().Add(24 * time.Hour).UnixMilli()
			}
			require.Equal(t, want, s.status().StartsAt)
		})
	}
}

// 4.12.0 had one number of days, after which it did both. A server that had it
// on goes on without another wait, and an account that failed there is tried
// again.
func TestAServerThatHadOneNumberOfDaysGoesOn(t *testing.T) {
	for _, days := range []int{30, 90} {
		s := newInactiveScene(t)
		s.goOn(48 * time.Hour)
		s.kv[kvInactiveState] = []byte(fmt.Sprintf(`{"since":%d,"days":%d,"looked":%d,"tried":{"uid-bob":{"at":%d,"last":%d}}}`,
			inactiveStart.UnixMilli(), days, s.now().UnixMilli(), s.now().Add(-25*time.Hour).UnixMilli(), inactiveDaysAgo(100)))
		bob := s.person("uid-bob", "bob", 100)
		bob.Password, bob.UpdateAt = "", s.now().Add(-25*time.Hour-time.Minute).UnixMilli()
		s.person("uid-carol", "carol", 45)
		s.configure(func(c *configuration) { c.InactiveDays, c.InactiveDeactivateDays = days, 60 })
		status := s.status()
		require.Zero(t, status.StartsAt)
		require.Equal(t, max(days, 60), status.Days)
		s.p.inactiveTick(context.Background())
		if days == 30 {
			require.Equal(t, []string{"deactivate uid-bob", "erase uid-carol"}, s.asks())
		} else {
			require.Equal(t, []string{"deactivate uid-bob"}, s.asks())
		}
	}
}

// With fewer days until the account is deactivated than until the password goes
// both happen together, and the card says so.
func TestTheAccountNeverGoesBeforeThePassword(t *testing.T) {
	s := newInactiveScene(t)
	require.Zero(t, s.status().DaysSet)
	s.configure(func(c *configuration) { c.InactiveDays, c.InactiveDeactivateDays = 40, 10 })
	status := s.status()
	require.Equal(t, []int{40, 40, 10}, []int{status.PasswordDays, status.Days, status.DaysSet})
	s.person("uid-bob", "bob", 38)
	s.goOn(47*time.Hour + 30*time.Minute)
	require.Empty(t, s.asks())
	s.goOn(30 * time.Minute)
	require.Equal(t, []string{"erase uid-bob", "deactivate uid-bob"}, s.asks())
}

// 4.12.0 left an account that Mattermost would refuse to deactivate its
// password, and said so. That it goes now is told of, though the failure is an
// old one.
func TestAPasswordErasedAfterAnOldFailureIsToldOf(t *testing.T) {
	s := inactiveBothSteps(t)
	s.lastUsed("uid-bob", "bob", 100).Email = "<bob@example.com>"
	last := s.now().AddDate(0, 0, -100).UnixMilli()
	_, err := s.p.changeInactiveState(func(state *inactiveState) {
		state.Tried = map[string]inactiveAttempt{"uid-bob": {At: s.now().Add(-25 * time.Hour).UnixMilli(), Last: last}}
	})
	require.NoError(t, err)
	s.p.inactiveTick(context.Background())
	require.Equal(t, []string{"erase uid-bob"}, s.asks())
	require.Len(t, s.told, 1)
	require.Contains(t, s.told[0], "- @bob: its password was erased. Mattermost refuses to deactivate it")
	s.goOn(5 * 24 * time.Hour)
	require.Len(t, s.told, 1)
}

// A second step that fails is tried again every day, also when a tab that had
// stood open closed after the first.
func TestATabThatClosedAfterTheFirstStepHoldsUpNothing(t *testing.T) {
	s := inactiveBothSteps(t)
	s.lastUsed("uid-bob", "bob", 30)
	last := s.now().AddDate(0, 0, -30).UnixMilli()
	s.p.inactiveTick(context.Background())
	require.Equal(t, []string{"erase uid-bob"}, s.asks())
	s.jump(5 * time.Minute)
	s.edit("uid-bob", func(p *fakeInactivePerson) { p.StatusAt = s.clock.UnixMilli() })
	s.refuse["deactivate uid-bob"] = true
	s.goOn(30 * 24 * time.Hour)
	require.Equal(t, []string{"deactivate uid-bob"}, s.asks())
	next := s.status().Next[0]
	require.Equal(t, last, next.Last)
	require.True(t, next.Reset)
	require.LessOrEqual(t, next.At, s.now().Add(25*time.Hour).UnixMilli())
	s.goOn(25 * time.Hour)
	require.Equal(t, []string{"deactivate uid-bob"}, s.asks())
}

// A password that cannot be erased is tried again every day and told of once.
// When the days for the second step are over too, it is that which fails, and
// that is told of.
func TestAPasswordThatCannotBeErased(t *testing.T) {
	s := inactiveBothSteps(t)
	s.lastUsed("uid-bob", "bob", 30)
	s.refuse["erase uid-bob"] = true
	s.p.inactiveTick(context.Background())
	require.Equal(t, []string{"erase uid-bob"}, s.asks())
	require.Equal(t, []string{"The password of 1 inactive account could not be reset. This is tried again every day:\n- @bob: fake: erase was refused"}, s.told)
	require.Equal(t, model.AuditStatusFail, s.audits[0].Status)
	status := s.status()
	require.Len(t, status.Log, 1)
	require.True(t, status.Log[0].PasswordOnly)
	require.False(t, status.Next[0].Reset)
	require.Greater(t, status.Next[0].PasswordAt, s.now().Add(23*time.Hour).UnixMilli())

	s.goOn(3 * 24 * time.Hour)
	require.Len(t, s.asks(), 2, "at the first look a day after, each time")
	require.Len(t, s.told, 1)
	require.Len(t, s.status().Log, 1)
	s.refuse = map[string]bool{}
	s.goOn(24 * time.Hour)
	require.Equal(t, []string{"erase uid-bob"}, s.asks())
	require.Len(t, s.told, 2)
	require.Empty(t, s.status().Log[0].Error)
	require.Len(t, s.status().Log, 1)

	// Its deactivation fails: another matter, and told of.
	s.refuse["deactivate uid-bob"] = true
	s.goOn(27 * 24 * time.Hour)
	require.NotEmpty(t, s.asks())
	require.Len(t, s.told, 3)
	require.Equal(t, "1 inactive account could not be deactivated. This is tried again every day:\n- @bob: its password was erased. fake: deactivate was refused", s.told[2])
	require.Len(t, s.status().Log, 2)
}

// Mattermost erased the password and could not end the sessions: whoever still
// has one may be using it, and that counts.
func TestASessionThatOutlivedThePasswordCounts(t *testing.T) {
	s := inactiveBothSteps(t)
	s.lastUsed("uid-bob", "bob", 30)
	s.fail["erase uid-bob"] = true
	s.p.inactiveTick(context.Background())
	require.Equal(t, []string{"erase uid-bob"}, s.asks())
	require.Contains(t, s.told[0], "The password of 1 account was reset")
	s.edit("uid-bob", func(p *fakeInactivePerson) { p.SessionAt = s.clock.Add(-40 * 24 * time.Hour).UnixMilli() })
	s.goOn(10 * 24 * time.Hour)
	s.edit("uid-bob", func(p *fakeInactivePerson) { p.StatusAt = s.clock.UnixMilli() })
	at := s.now()
	s.goOn(30 * time.Minute)
	require.Equal(t, at.UnixMilli(), s.status().Next[0].Last)
}

// The log on the card holds the newest of either step, and however many
// passwords go, whoever was deactivated stays in sight.
func TestTheCardShowsTheNewestOfEitherStep(t *testing.T) {
	log := []inactiveEntry{}
	for i := range 40 {
		log = append(log, inactiveEntry{UserID: fmt.Sprint("p", i), PasswordOnly: true})
	}
	for i := range 40 {
		log = append(log, inactiveEntry{UserID: fmt.Sprint("d", i)})
	}
	log = append(log, inactiveEntry{UserID: "failed", Error: "no"}, inactiveEntry{UserID: "p1", PasswordOnly: true, Error: "no"})
	shown := inactiveLogOf(log, map[string]inactiveAttempt{"failed": {}, "p1": {Reset: true}, "d1": {}})
	require.Len(t, shown, 2*inactiveLogShown+1)
	require.Equal(t, "p0", shown[0].UserID)
	require.Equal(t, "d0", shown[inactiveLogShown].UserID)
	require.Equal(t, "failed", shown[2*inactiveLogShown].UserID)
}

// Every sign Mattermost or the plugin keeps of somebody having been here
// counts, whichever is the newest.
func TestAnythingSomebodyDidKeepsTheirAccount(t *testing.T) {
	recent := inactiveDaysAgo(3)
	for name, change := range map[string]func(*inactiveScene, *fakeInactivePerson){
		"signing in":               func(_ *inactiveScene, p *fakeInactivePerson) { p.LoginAt = recent },
		"their status":             func(_ *inactiveScene, p *fakeInactivePerson) { p.StatusAt = recent },
		"a session's last request": func(_ *inactiveScene, p *fakeInactivePerson) { p.SessionAt = recent },
		"a channel read":           func(_ *inactiveScene, p *fakeInactivePerson) { p.ViewedAt = recent },
		"a post":                   func(_ *inactiveScene, p *fakeInactivePerson) { p.PostedAt = recent },
		"a new password, or being activated again": func(_ *inactiveScene, p *fakeInactivePerson) { p.UpdateAt = recent },
		"when the plugin last saw them": func(s *inactiveScene, p *fakeInactivePerson) {
			s.kv[kvSeenPrefix+p.ID] = []byte(fmt.Sprint(recent))
		},
		"a connection open here now": func(s *inactiveScene, p *fakeInactivePerson) {
			s.p.OnWebSocketConnect("conn-1", p.ID)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newInactiveScene(t)
			change(s, s.person("uid-bob", "bob", 90))
			s.goOn(25 * time.Hour)
			require.Empty(t, s.asks())
			require.Zero(t, s.status().Due)
		})
	}
}

func TestSomebodyWhoComesBackAtTheLastMomentStays(t *testing.T) {
	s := newInactiveScene(t)
	s.person("uid-bob", "bob", 90)
	s.person("uid-carol", "carol", 80)
	s.person("uid-dave", "dave", 70)
	s.goOn(23*time.Hour + 30*time.Minute)

	// While bob's is under way, carol signs in.
	s.onWait = func() {
		s.edit("uid-carol", func(p *fakeInactivePerson) { p.LoginAt = s.clock.UnixMilli() })
	}
	s.goOn(30 * time.Minute)
	require.Equal(t, []string{"erase uid-bob", "deactivate uid-bob", "erase uid-dave", "deactivate uid-dave"}, s.asks())
}

// A save while a look is under way ends the look, and the next goes by it.
func TestSomebodyPutOnTheListAtTheLastMomentStays(t *testing.T) {
	s := newInactiveScene(t)
	s.person("uid-bob", "bob", 90)
	s.person("uid-carol", "carol", 80)
	s.person("uid-dave", "dave", 70)
	s.goOn(23*time.Hour + 30*time.Minute)

	s.onWait = func() { s.configure(func(c *configuration) { c.InactiveKeep = "carol" }) }
	s.goOn(30 * time.Minute)
	require.Equal(t, []string{"erase uid-bob", "deactivate uid-bob"}, s.asks())
	s.goOn(30 * time.Minute)
	require.Equal(t, []string{"erase uid-dave", "deactivate uid-dave"}, s.asks())
}

func TestTheListOfAccountsNeverDeactivated(t *testing.T) {
	require.Equal(t, []string{"alice", "bob", "carol", "dave"}, inactiveKept("@Alice\r\n# not: erin\nbob, carol\n\n  dave ;bob\n"))
	require.Empty(t, inactiveKept(" \n#\n"))

	s := newInactiveScene(t)
	s.person("uid-bob", "bob", 90)
	s.person("uid-carol", "carol", 90)
	s.person("uid-relay", "relay", 90).Bot = true
	s.configure(func(c *configuration) { c.InactiveKeep = "@Bob\nnobody\nrelay\nvictor" })
	status := s.status()
	require.Equal(t, 1, status.Kept, "a system admin and a bot are left alone anyway")
	require.Equal(t, []string{"nobody"}, status.Unknown)
	require.Empty(t, status.Renamed)
	s.goOn(25 * time.Hour)
	require.Equal(t, []string{"erase uid-carol", "deactivate uid-carol"}, s.asks())
}

// Somebody on the list stays on it when the username changes, also when
// somebody else takes the old one, and the card says so.
func TestAnAccountOnTheListThatIsRenamedStaysOnIt(t *testing.T) {
	s := newInactiveScene(t)
	s.person("uid-bob", "bob", 90)
	s.configure(func(c *configuration) { c.InactiveKeep = "bob" })
	s.goOn(25 * time.Hour)
	s.edit("uid-bob", func(p *fakeInactivePerson) { p.Username = "Robert" })
	s.goOn(40 * 24 * time.Hour)
	require.Empty(t, s.asks())
	status := s.status()
	require.Equal(t, 1, status.Kept)
	require.Equal(t, []inactiveRename{{From: "bob", To: "Robert"}}, status.Renamed)
	require.Empty(t, status.Unknown)

	s.person("uid-bob2", "bob", 90)
	s.goOn(time.Hour)
	status = s.status()
	require.Equal(t, 2, status.Kept)
	require.Equal(t, []inactiveRename{{From: "bob", To: "Robert"}}, status.Renamed)

	// With the new name on the list instead, robert was never off it.
	s.edit("uid-bob2", func(p *fakeInactivePerson) { p.DeletedAt = 1 })
	s.configure(func(c *configuration) { c.InactiveKeep = "robert" })
	status = s.status()
	require.Equal(t, 1, status.Kept)
	require.Empty(t, status.Renamed)
	require.Zero(t, status.StartsAt)
	s.goOn(time.Hour)
	require.Empty(t, s.asks())
}

// The list protects a renamed account also after it was deactivated for a
// while, and after the feature was off.
func TestARenamedAccountStaysOnTheListThroughABreak(t *testing.T) {
	for name, pause := range map[string]func(*inactiveScene, bool){
		"the account is deactivated and activated again": func(s *inactiveScene, on bool) {
			s.edit("uid-bob", func(p *fakeInactivePerson) {
				p.DeletedAt, p.UpdateAt = s.clock.UnixMilli(), s.clock.UnixMilli()
				if on {
					p.DeletedAt = 0
				}
			})
		},
		"the feature is switched off and on again": func(s *inactiveScene, on bool) {
			s.configure(func(c *configuration) { c.EnableInactiveAccounts = on })
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newInactiveScene(t)
			s.person("uid-bob", "bob", 90)
			s.configure(func(c *configuration) { c.InactiveKeep = "bob" })
			s.edit("uid-bob", func(p *fakeInactivePerson) { p.Username = "robert" })
			s.goOn(25 * time.Hour)
			pause(s, false)
			s.goOn(14 * 24 * time.Hour)
			pause(s, true)
			s.goOn(40 * 24 * time.Hour)
			require.Empty(t, s.asks())
			require.Equal(t, []inactiveRename{{From: "bob", To: "robert"}}, s.status().Renamed)
		})
	}
}

// Somebody who leaves the list, by a slip or with an older backup put back,
// goes a day later and not at the next look.
func TestTheDaysWaitStartsAgainWhenSomebodyLeavesTheList(t *testing.T) {
	for name, save := range map[string]func(*inactiveScene, *configuration){
		"at the save": func(s *inactiveScene, cfg *configuration) {
			s.p.setConfiguration(cfg)
			s.p.inactiveConfigured()
		},
		"at the next look, when the save could not see to it": func(s *inactiveScene, cfg *configuration) {
			s.p.setConfiguration(cfg)
			s.p.inactiveTick(context.Background())
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newInactiveScene(t)
			s.person("uid-bob", "bob", 90)
			s.configure(func(c *configuration) { c.InactiveKeep = "bob\ncarol\nvictor" })
			s.goOn(14 * 24 * time.Hour)
			require.Zero(t, s.status().StartsAt)

			// Names that kept nobody, or somebody who never goes, change
			// nothing.
			cfg := *s.p.getConfiguration()
			cfg.InactiveKeep = "bob"
			save(s, &cfg)
			require.Zero(t, s.status().StartsAt)

			none := cfg
			none.InactiveKeep = ""
			save(s, &none)
			require.Equal(t, s.now().Add(24*time.Hour).UnixMilli(), s.status().StartsAt)
			s.goOn(23*time.Hour + 30*time.Minute)
			require.Empty(t, s.asks())
			s.goOn(30 * time.Minute)
			require.Equal(t, []string{"erase uid-bob", "deactivate uid-bob"}, s.asks())
		})
	}
}

// Mattermost keeps no time for most of what a program does with an access
// token or as a connected app, so an account with either is left alone, and
// the card names it. And the directory decides over LDAP's.
func TestAccountsAProgramMayBeUsingAreLeftAlone(t *testing.T) {
	s := newInactiveScene(t)
	s.person("uid-script", "script", 90).Token = true
	s.person("uid-app", "app", 80).App = true
	s.person("uid-fresh", "fresh", 3).Token = true
	s.person("uid-carol", "carol", 90).AuthService = "ldap"
	s.goOn(25 * time.Hour)
	require.Empty(t, s.asks())
	status := s.status()
	require.Equal(t, 2, status.Programs)
	require.Equal(t, []string{"script", "app"}, status.ProgramNames)
	require.Equal(t, 1, status.LDAP)
	require.Zero(t, status.Accounts)
	require.Zero(t, status.Due)

	require.Zero(t, status.StartsAt)
}

// Until a token stopped working nobody could tell whether it was in use, so its
// account has its days from then, whichever way it stopped.
func TestAnAccountHasItsDaysFromWhenNoProgramCanUseItAnyMore(t *testing.T) {
	for name, stop := range map[string]func(*inactiveScene){
		"the token is taken away, or has run out": func(s *inactiveScene) {
			s.edit("uid-script", func(p *fakeInactivePerson) { p.Token = false })
		},
		"the server takes no tokens any more": func(s *inactiveScene) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.tokens = false
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newInactiveScene(t)
			s.person("uid-script", "script", 90).Token = true
			s.goOn(20 * 24 * time.Hour)
			stop(s)
			last := s.now().UnixMilli()
			s.goOn(29*24*time.Hour + 23*time.Hour + 30*time.Minute)
			require.Empty(t, s.asks())
			status := s.status()
			require.Zero(t, status.Programs)
			require.Equal(t, last, status.Next[0].Last)
			s.goOn(30 * time.Minute)
			require.Equal(t, []string{"erase uid-script", "deactivate uid-script"}, s.asks())
		})
	}

	// One replaced within the days, and later taken away, starts again; and
	// nothing is remembered of an account that has been used since.
	s := newInactiveScene(t)
	s.person("uid-script", "script", 90).Token = true
	s.goOn(24 * time.Hour)
	s.edit("uid-script", func(p *fakeInactivePerson) { p.Token = false })
	s.goOn(20 * 24 * time.Hour)
	s.edit("uid-script", func(p *fakeInactivePerson) { p.Token = true })
	s.goOn(30 * time.Minute)
	s.edit("uid-script", func(p *fakeInactivePerson) { p.Token = false })
	s.goOn(20 * 24 * time.Hour)
	require.Empty(t, s.asks())
	require.Contains(t, s.p.mustInactiveState(t).Programs, "uid-script")
	s.edit("uid-script", func(p *fakeInactivePerson) { p.LoginAt = s.clock.UnixMilli() })
	s.goOn(30 * time.Minute)
	require.Empty(t, s.p.mustInactiveState(t).Programs)
}

// A connected app that only reads leaves no sign, and its sign-in is over
// after 30 days, until it next signs in again by itself.
func TestAnAppBetweenTwoSignInsKeepsItsAccount(t *testing.T) {
	s := newInactiveScene(t)
	s.person("uid-app", "app", 45)
	s.edit("uid-app", func(p *fakeInactivePerson) { p.AppAt = inactiveDaysAgo(6) })
	s.goOn(23 * 24 * time.Hour)
	require.Empty(t, s.asks(), "also when it was never seen signed in")

	s.edit("uid-app", func(p *fakeInactivePerson) { p.App = true })
	s.goOn(30 * 24 * time.Hour)
	require.Equal(t, []string{"app"}, s.status().ProgramNames)
	s.edit("uid-app", func(p *fakeInactivePerson) { p.App, p.AppAt = false, s.clock.UnixMilli() })
	s.goOn(20 * time.Hour)
	require.Empty(t, s.asks())
	s.edit("uid-app", func(p *fakeInactivePerson) { p.App = true })
	s.goOn(24 * time.Hour)
	require.Empty(t, s.asks())
}

func TestTheDaysHaveAFloor(t *testing.T) {
	for days, want := range map[int]int{-1: 30, 0: 30, 1: 7, 6: 7, 7: 7, 45: 45, 99999: 36500} {
		require.Equal(t, want, (&configuration{InactiveDays: days}).inactiveDays(), "%d", days)
	}
	for days, want := range map[[2]int]int{
		{30, 60}: 60, {0, 0}: 60, {30, -5}: 60, {30, 0}: 60, {7, 1}: 7, {30, 99999}: 36500,
		// Never before the password goes: with 90 days from before there were
		// two settings, both come after 90.
		{90, 60}: 90, {90, 0}: 90, {30, 10}: 30, {30, 30}: 30,
	} {
		require.Equal(t, want, (&configuration{InactiveDays: days[0], InactiveDeactivateDays: days[1]}).inactiveDeactivateDays(), "%v", days)
	}
}

// An account an admin activates again starts afresh, though it was last used
// long ago.
func TestAnAccountActivatedAgainGetsItsThirtyDays(t *testing.T) {
	s := newInactiveScene(t)
	s.person("uid-bob", "bob", 90)
	s.goOn(25 * time.Hour)
	require.Len(t, s.asks(), 2)

	s.goOn(5 * 24 * time.Hour)
	s.edit("uid-bob", func(p *fakeInactivePerson) { p.DeletedAt, p.UpdateAt = 0, s.clock.UnixMilli() })
	s.goOn(29*24*time.Hour + 23*time.Hour + 30*time.Minute)
	require.Empty(t, s.asks())
	s.goOn(30 * time.Minute)
	require.Equal(t, []string{"deactivate uid-bob"}, s.asks(), "nobody has set a password meanwhile")
	require.True(t, s.status().Log[0].Password)
	require.Contains(t, s.told[1], "Their old password no longer works")
}

// Switching it off and on again, or lowering the days, gives a day to look at
// the card first; raising the days does not.
func TestTheDaysWaitStartsAgainWhenMoreAccountsWouldGo(t *testing.T) {
	s := newInactiveScene(t)
	s.goOn(48 * time.Hour)
	s.person("uid-bob", "bob", 20)

	s.configure(func(c *configuration) { c.InactiveDays, c.InactiveDeactivateDays = 10, 10 })
	require.Equal(t, s.now().Add(24*time.Hour).UnixMilli(), s.status().StartsAt)
	s.goOn(23*time.Hour + 30*time.Minute)
	require.Empty(t, s.asks())

	s.configure(func(c *configuration) { c.EnableInactiveAccounts = false })
	s.configure(func(c *configuration) { c.EnableInactiveAccounts = true })
	s.goOn(23*time.Hour + 30*time.Minute)
	require.Empty(t, s.asks())
	s.configure(func(c *configuration) { c.InactiveDays, c.InactiveDeactivateDays = 12, 12 })
	require.NotEqual(t, s.now().Add(24*time.Hour).UnixMilli(), s.status().StartsAt)
	s.goOn(30 * time.Minute)
	require.Equal(t, []string{"erase uid-bob", "deactivate uid-bob"}, s.asks())
}

// Two months with the server off are nobody's two months away.
func TestTheTimeTheServerWasOffCountsAgainstNobody(t *testing.T) {
	s := newInactiveScene(t)
	s.person("uid-bob", "bob", 5)
	s.person("uid-carol", "carol", 25)
	s.goOn(48 * time.Hour)

	s.jump(60 * 24 * time.Hour)
	s.p.inactiveTick(context.Background())
	require.Empty(t, s.asks())
	status := s.status()
	require.Zero(t, status.Due)
	require.Equal(t, s.now().Add(3*24*time.Hour).UnixMilli(), status.Next[0].At, "carol was three days short when it went off")

	s.goOn(3 * 24 * time.Hour)
	require.Equal(t, []string{"erase uid-carol", "deactivate uid-carol"}, s.asks())
	s.goOn(20 * 24 * time.Hour)
	require.Equal(t, []string{"erase uid-bob", "deactivate uid-bob"}, s.asks())
}

// A clock that jumps ahead locks nobody out, and once it is set right the
// days are counted as before.
func TestAClockThatWasWrongForAWhile(t *testing.T) {
	s := newInactiveScene(t)
	s.person("uid-bob", "bob", 27)
	s.goOn(26 * time.Hour)

	s.jump(365 * 24 * time.Hour)
	s.p.inactiveTick(context.Background())
	s.goOn(4 * time.Hour)
	require.Empty(t, s.asks())
	s.jump(-365 * 24 * time.Hour)
	s.p.inactiveTick(context.Background())
	require.Empty(t, s.asks())
	require.Less(t, s.p.mustInactiveState(t).away(), (5 * time.Hour).Milliseconds())

	s.goOn(3 * 24 * time.Hour)
	require.Equal(t, []string{"erase uid-bob", "deactivate uid-bob"}, s.asks())
}

func TestIdleTimeLeavesOutTheGapsItSpans(t *testing.T) {
	gaps := []inactiveGap{{From: 10, To: 20}, {From: 50, To: 70}}
	for _, c := range []struct{ last, now, want int64 }{
		{0, 100, 70},
		{15, 100, 60},
		{20, 100, 60},
		{60, 100, 30},
		{80, 100, 20},
		{0, 60, 40},
		{120, 100, -20},
	} {
		require.Equal(t, c.want, inactiveIdle(c.last, c.now, gaps), "%+v", c)
	}

	state := inactiveState{Since: 1, Days: 30, Looked: 1}
	for i := range inactiveMostGaps + 20 {
		state.look(true, 30, 60, 7, int64(i+1)*3*time.Hour.Milliseconds())
	}
	require.Len(t, state.Gaps, inactiveMostGaps, "the oldest make room")
}

// The password is gone and Mattermost will not deactivate the account: it is
// tried again in a day, though erasing the password changed the account.
func TestADeactivationThatFailsIsTriedAgainInADay(t *testing.T) {
	s := newInactiveScene(t)
	s.person("uid-bob", "bob", 90)
	s.person("uid-carol", "carol", 80)
	s.refuse["deactivate uid-bob"] = true
	s.refuse["erase uid-carol"] = true
	s.goOn(24 * time.Hour)
	require.Equal(t, []string{"erase uid-bob", "deactivate uid-bob", "erase uid-carol"}, s.asks(), "without erasing the password nobody is deactivated")
	require.Equal(t, []string{strings.Join([]string{
		"2 inactive accounts could not be deactivated. This is tried again every day:",
		"- @bob: its password was erased. fake: deactivate was refused",
		"- @carol: fake: erase was refused",
	}, "\n")}, s.told)
	status := s.status()
	require.Equal(t, "carol", status.Log[0].Username)
	require.Contains(t, status.Log[0].Error, "erase was refused")
	require.False(t, status.Log[0].Password)
	require.True(t, status.Log[1].Password)
	require.Zero(t, status.Due)
	require.Greater(t, status.Next[0].At, s.now().Add(23*time.Hour).UnixMilli())

	s.goOn(24 * time.Hour)
	require.Empty(t, s.asks())
	s.goOn(30 * time.Minute)
	require.Equal(t, []string{"deactivate uid-bob", "erase uid-carol"}, s.asks(), "there is no password left to erase")
	require.Len(t, s.told, 1, "a failure is told of once")
	require.True(t, s.status().Log[1].Password)

	s.goOn(24 * time.Hour)
	s.refuse = map[string]bool{}
	s.goOn(30 * time.Minute)
	require.Equal(t, []string{"deactivate uid-bob", "erase uid-carol", "deactivate uid-carol"}, s.asks())
	require.Empty(t, s.p.mustInactiveState(t).Tried)
	require.Len(t, s.told, 2)
	require.Contains(t, s.told[1], "2 accounts were deactivated")
	require.True(t, s.status().Log[1].Password, "it was erased, if on another day")
}

// Mattermost makes the change first and signs the account out after, so it
// can fail with the change made. What is recorded is what is so.
func TestAnErrorAfterTheChangeWasMade(t *testing.T) {
	s := newInactiveScene(t)
	s.person("uid-bob", "bob", 90)
	s.person("uid-carol", "carol", 80)
	s.fail["erase uid-bob"], s.fail["deactivate uid-carol"] = true, true
	s.goOn(24 * time.Hour)
	require.Equal(t, []string{"erase uid-bob", "deactivate uid-bob", "erase uid-carol", "deactivate uid-carol"}, s.asks())
	require.Contains(t, s.told[0], "2 accounts were deactivated")
	for _, entry := range s.status().Log {
		require.True(t, entry.Password)
		require.Empty(t, entry.Error)
	}
	require.Empty(t, s.p.mustInactiveState(t).Tried)

	// And when it cannot be asked what is so, it says that.
	s = newInactiveScene(t)
	s.person("uid-bob", "bob", 90)
	s.refuse["erase uid-bob"] = true
	reads := 0
	s.onRead = func(id string) {
		if id != "" {
			if reads++; reads == 2 {
				s.edit(id, func(*fakeInactivePerson) { s.readErr = errors.New("no connection") })
			}
		}
	}
	s.goOn(24 * time.Hour)
	require.Equal(t, []string{"erase uid-bob"}, s.asks())
	require.Contains(t, s.told[0], "- @bob: Whether its password was erased is not known. fake: erase was refused")
}

// Mattermost checks an account's whole profile before it deactivates it, and
// has nothing against one it would refuse losing its password.
func TestAnAccountMattermostRefusesToDeactivateLosesItsPassword(t *testing.T) {
	s := newInactiveScene(t)
	s.person("uid-bob", "bob", 90).Email = "<bob@example.com>"
	s.person("uid-carol", "carol", 80)
	s.refuse["read uid-carol"] = true
	s.goOn(24 * time.Hour)
	require.Equal(t, []string{"erase uid-bob", "erase uid-carol"}, s.asks())
	require.Empty(t, s.of("uid-bob").Password)
	log := s.status().Log
	require.Len(t, log, 2)
	require.Equal(t, "Mattermost refuses to deactivate it, because of something in its profile (model.user.is_valid.email.app_error).", log[1].Error)
	require.Contains(t, log[0].Error, "read was refused")
	require.Contains(t, s.told[0], "- @bob: its password was erased. Mattermost refuses to deactivate it")
}

// The settings are read once a look: a save that lands in the middle of one
// never makes accounts go without the day's wait.
func TestASaveInTheMiddleOfALookLetsNobodyGoEarly(t *testing.T) {
	s := newInactiveScene(t)
	s.configure(func(c *configuration) { c.InactiveDays, c.InactiveDeactivateDays = 365, 365 })
	s.person("uid-bob", "bob", 90)
	s.person("uid-carol", "carol", 400)
	s.person("uid-dave", "dave", 390)
	s.goOn(23*time.Hour + 30*time.Minute)

	// Fewer days, saved while everybody is being read.
	s.onRead = func(id string) {
		s.onRead = nil
		cfg := *s.p.getConfiguration()
		cfg.InactiveDays, cfg.InactiveDeactivateDays = 30, 30
		s.p.setConfiguration(&cfg)
	}
	s.goOn(30 * time.Minute)
	require.Empty(t, s.asks())
	s.goOn(30 * time.Minute)
	require.Empty(t, s.asks(), "the wait has started again")

	// Off and on again while carol is being read once more.
	s = newInactiveScene(t)
	s.person("uid-carol", "carol", 400)
	s.goOn(23*time.Hour + 30*time.Minute)
	s.onRead = func(id string) {
		if id == "" {
			return
		}
		s.onRead = nil
		s.configure(func(c *configuration) { c.EnableInactiveAccounts = false })
		s.jump(time.Millisecond)
		s.configure(func(c *configuration) { c.EnableInactiveAccounts = true })
		s.jump(-time.Millisecond)
	}
	s.goOn(30 * time.Minute)
	require.Empty(t, s.asks())
	require.Empty(t, s.p.mustInactiveState(t).Tried)

	// And put on the list while being read once more.
	s = newInactiveScene(t)
	s.person("uid-carol", "carol", 400)
	s.goOn(23*time.Hour + 30*time.Minute)
	s.onRead = func(id string) {
		if id != "" {
			s.onRead = nil
			s.configure(func(c *configuration) { c.InactiveKeep = "carol" })
		}
	}
	s.goOn(30 * time.Minute)
	require.Empty(t, s.asks())
	require.Empty(t, s.p.mustInactiveState(t).Tried)
}

// Each account is recorded there and then, so that none goes unrecorded when
// the plugin ends half way.
func TestALookThatEndsHalfWayHasRecordedWhoWent(t *testing.T) {
	s := newInactiveScene(t)
	s.person("uid-bob", "bob", 90)
	s.person("uid-carol", "carol", 80)
	s.goOn(23*time.Hour + 30*time.Minute)

	s.onWait = func() {
		require.Len(t, s.status().Log, 1)
		require.Len(t, s.audits, 1)
		panic("the end")
	}
	s.jump(30 * time.Minute)
	s.p.safely("looking", func() { s.p.inactiveTick(context.Background()) })
	require.Equal(t, []string{"erase uid-bob", "deactivate uid-bob"}, s.asks())
	require.Len(t, s.told, 1, "and the admins are told")

	s.onWait = nil
	s.goOn(30 * time.Minute)
	require.Equal(t, []string{"erase uid-carol", "deactivate uid-carol"}, s.asks())
	require.Len(t, s.status().Log, 2)
}

// The job waits half an hour from its last look, unless that was noted by a
// clock that was far ahead.
func TestWhenTheNextLookIs(t *testing.T) {
	now := inactiveStart
	for ago, want := range map[time.Duration]time.Duration{
		time.Hour:             0,
		inactiveJobEvery:      0,
		10 * time.Minute:      20 * time.Minute,
		0:                     30 * time.Minute,
		-5 * time.Second:      30*time.Minute + 5*time.Second,
		-365 * 24 * time.Hour: 0,
	} {
		require.Equal(t, want, inactiveNextLook(now, cluster.JobMetadata{LastFinished: now.Add(-ago)}), "%s ago", ago)
	}
	require.Zero(t, inactiveNextLook(now, cluster.JobMetadata{}))
}

// What was just written may take a moment to reach a read replica, or another
// server may have been first: it is tried again, each time after longer.
func TestAStateChangedMeanwhileIsReadAgain(t *testing.T) {
	s := newInactiveScene(t)
	var pauses []time.Duration
	s.p.inactives().pause = func(d time.Duration) { pauses = append(pauses, d) }
	tries := 0
	state, err := s.p.changeInactiveState(func(state *inactiveState) {
		if tries++; tries < 4 {
			require.Nil(t, s.p.API.KVSet(kvInactiveState, []byte(fmt.Sprintf(`{"since":%d}`, tries))))
		}
		state.Days = 9
	})
	require.NoError(t, err)
	require.Equal(t, inactiveState{Since: 3, Days: 9}, state)
	require.Equal(t, []time.Duration{50 * time.Millisecond, 100 * time.Millisecond, 200 * time.Millisecond}, pauses)
}

// The number the card gives is of the look a day from now, which is the one
// that counts, and not of now.
func TestTheCardCountsWhoGoesAtTheFirstLook(t *testing.T) {
	s := newInactiveScene(t)
	for i := range 3 {
		s.person(fmt.Sprintf("uid-%d", i), fmt.Sprintf("person%d", i), 29)
	}
	require.Equal(t, 3, s.status().Due)
	s.configure(func(c *configuration) { c.EnableInactiveAccounts = false })
	status := s.status()
	require.Equal(t, 3, status.Due)
	require.Equal(t, s.now().Add(24*time.Hour).UnixMilli(), status.Next[0].At)
	require.Zero(t, status.StartsAt)

	s.configure(func(c *configuration) { c.EnableInactiveAccounts = true })
	s.goOn(24 * time.Hour)
	require.Len(t, s.asks(), 6)
}

// The day's wait is a day in which people could come, and the admin look.
func TestTheDaysWaitLeavesOutTheTimeTheServerWasOff(t *testing.T) {
	s := newInactiveScene(t)
	s.person("uid-bob", "bob", 90)
	s.goOn(time.Hour)
	s.jump(63 * time.Hour)
	require.Equal(t, inactiveStart.Add(time.Hour).UnixMilli(), s.status().LookedAt, "the look is overdue")
	s.p.inactiveTick(context.Background())
	require.Empty(t, s.asks())
	require.Equal(t, s.now().Add(23*time.Hour).UnixMilli(), s.status().StartsAt)
	require.Zero(t, s.status().LookedAt)
	s.goOn(22*time.Hour + 30*time.Minute)
	require.Empty(t, s.asks())
	s.goOn(30 * time.Minute)
	require.Len(t, s.asks(), 2)

	// Once it is over, no later gap starts it again.
	s.person("uid-carol", "carol", 90)
	s.jump(30 * 24 * time.Hour)
	s.p.inactiveTick(context.Background())
	require.Equal(t, []string{"erase uid-carol", "deactivate uid-carol"}, s.asks())
}

// Somebody who sets a new password after such a failure is back.
func TestSomebodyBackAfterAFailedDeactivationStays(t *testing.T) {
	s := newInactiveScene(t)
	s.person("uid-bob", "bob", 90)
	s.refuse["deactivate uid-bob"] = true
	s.goOn(24 * time.Hour)
	require.Len(t, s.asks(), 2)
	s.refuse = map[string]bool{}

	s.jump(time.Hour)
	s.edit("uid-bob", func(p *fakeInactivePerson) { p.Password, p.UpdateAt = "another", s.clock.UnixMilli() })
	s.goOn(48 * time.Hour)
	require.Empty(t, s.asks())
	require.Empty(t, s.status().Log, "the card does not go on about it")
	require.Empty(t, s.p.mustInactiveState(t).Tried)

	// When it fails again much later, the admins are told again.
	s.refuse["deactivate uid-bob"] = true
	require.Len(t, s.told, 1)
	s.goOn(29 * 24 * time.Hour)
	require.Len(t, s.asks(), 2)
	require.Len(t, s.told, 2)

	// And somebody put on the list after it is not tried again.
	require.Len(t, s.status().Log, 1)
	s.configure(func(c *configuration) { c.InactiveKeep = "bob" })
	require.Empty(t, s.status().Log)
}

// Raising the days after an attempt that failed counts for that account too,
// though the only sign of it was a change that the attempt hides.
func TestMoreDaysAfterAFailedDeactivation(t *testing.T) {
	s := newInactiveScene(t)
	s.person("uid-bob", "bob", 90).UpdateAt = inactiveDaysAgo(29)
	s.refuse["deactivate uid-bob"] = true
	s.goOn(24 * time.Hour)
	require.Len(t, s.asks(), 2)
	s.configure(func(c *configuration) { c.InactiveDays, c.InactiveDeactivateDays = 40, 40 })
	s.goOn(9*24*time.Hour + 23*time.Hour + 30*time.Minute)
	require.Empty(t, s.asks())
	s.goOn(30 * time.Minute)
	require.Equal(t, []string{"deactivate uid-bob"}, s.asks())
}

// One account that fails every day does not crowd out the ones that went.
func TestAnAccountThatFailsEveryDayIsInTheLogOnce(t *testing.T) {
	s := newInactiveScene(t)
	s.person("uid-bob", "bob", 90)
	s.person("uid-odd", "odd", 80).Email = "<odd@example.com>"
	s.goOn(20 * 24 * time.Hour)
	log := s.status().Log
	require.Len(t, log, 2)
	require.Equal(t, "odd", log[0].Username)
	require.Greater(t, log[0].At, s.now().Add(-25*time.Hour).UnixMilli(), "the last time it failed")
	require.Equal(t, "bob", log[1].Username)
	kept, err := s.p.inactiveLog()
	require.NoError(t, err)
	require.Len(t, kept, 2)

	// Once it goes, its failures are history.
	s.edit("uid-odd", func(p *fakeInactivePerson) { p.Email = "odd@example.com" })
	s.goOn(25 * time.Hour)
	log = s.status().Log
	require.Len(t, log, 2)
	require.Empty(t, log[0].Error)
}

// An admin may activate an account again before the next look.
func TestAnAccountActivatedAgainAtOnceStartsAfresh(t *testing.T) {
	s := newInactiveScene(t)
	s.person("uid-bob", "bob", 90)
	s.goOn(24 * time.Hour)
	require.Len(t, s.asks(), 2)
	s.edit("uid-bob", func(p *fakeInactivePerson) { p.DeletedAt = 0 })
	s.goOn(29 * 24 * time.Hour)
	require.Empty(t, s.asks())
}

func TestNobodyGoesOnAGuess(t *testing.T) {
	for name, fault := range map[string]func(*inactiveScene, bool){
		"the database cannot be read": func(s *inactiveScene, on bool) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.readErr = nil
			if on {
				s.readErr = errors.New("no connection")
			}
		},
		"the state cannot be read": func(s *inactiveScene, on bool) {
			s.faults.lock.Lock()
			defer s.faults.lock.Unlock()
			s.faults.readFails[kvInactiveState] = on
		},
		"the state cannot be kept": func(s *inactiveScene, on bool) {
			s.faults.lock.Lock()
			defer s.faults.lock.Unlock()
			s.faults.writeFails[kvInactiveState] = on
		},
		"when the plugin last saw them cannot be read": func(s *inactiveScene, on bool) {
			s.faults.lock.Lock()
			defer s.faults.lock.Unlock()
			s.faults.readFails[kvSeenPrefix+"uid-bob"] = on
		},
		"the database is another": func(s *inactiveScene, on bool) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.database = "postgres"
			if on {
				s.database = "mysql"
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newInactiveScene(t)
			s.person("uid-bob", "bob", 90)
			s.goOn(23*time.Hour + 30*time.Minute)
			fault(s, true)
			s.goOn(time.Hour)
			require.Empty(t, s.asks())
			fault(s, false)
			s.goOn(time.Hour)
			require.Equal(t, []string{"erase uid-bob", "deactivate uid-bob"}, s.asks())
		})
	}
}

func TestALookStopsWithThePluginAndWithTheSetting(t *testing.T) {
	s := newInactiveScene(t)
	for i := range 5 {
		s.person(fmt.Sprintf("uid-%d", i), fmt.Sprintf("person%d", i), 90-i)
	}
	s.goOn(23*time.Hour + 30*time.Minute)

	ctx, cancel := context.WithCancel(context.Background())
	s.onWait = cancel
	s.jump(30 * time.Minute)
	s.p.inactiveTick(ctx)
	require.Equal(t, []string{"erase uid-0", "deactivate uid-0"}, s.asks())
	require.Len(t, s.told, 1, "whoever went is told of")

	s.onWait = func() { s.configure(func(c *configuration) { c.EnableInactiveAccounts = false }) }
	s.goOn(30 * time.Minute)
	require.Equal(t, []string{"erase uid-1", "deactivate uid-1"}, s.asks())
}

func TestALookDeactivatesSoManyAndTheNextGoesOn(t *testing.T) {
	s := newInactiveScene(t)
	for i := range inactiveMost + 3 {
		s.person(fmt.Sprintf("uid-%03d", i), fmt.Sprintf("person%03d", i), 90)
	}
	// The last three have written something, which only the card's second
	// read finds.
	for i := range 3 {
		s.person(fmt.Sprintf("uid-w%d", i), fmt.Sprintf("writer%d", i), 90).PostedAt = inactiveDaysAgo(2)
	}
	s.refuse["deactivate uid-002"] = true
	status := s.status()
	require.Equal(t, inactiveMost+3, status.Due)
	require.Equal(t, inactiveMost, status.AtOnce)
	require.Equal(t, inactiveMost+6, status.Accounts)
	require.Len(t, status.Next, inactiveDueShown)

	s.goOn(24 * time.Hour)
	require.Len(t, s.asks(), 2*inactiveMost)
	log := s.status().Log
	require.Len(t, log, inactiveLogShown+1)
	require.Equal(t, "person002", log[inactiveLogShown].Username, "a failure stays in sight while it is to be tried again")
	require.Contains(t, s.told[0], "1 inactive account could not be deactivated. This is tried again every day:\n- @person002: its password was erased. ")
	require.Contains(t, s.told[0], fmt.Sprintf("%d accounts were deactivated", inactiveMost-1))
	require.Contains(t, s.told[0], fmt.Sprintf("- and %d more\n", inactiveMost-1-inactiveMostTold))
	require.Equal(t, inactiveMostTold+2, strings.Count(s.told[0], "\n- "))
	s.goOn(30 * time.Minute)
	require.Len(t, s.asks(), 6)
}

// The plugin notes who is here while the feature is on, and shows it to
// nobody unless Show when people were last on is on as well.
func TestInactiveAccountsNotesWhoIsHereAndShowsNobody(t *testing.T) {
	s := newInactiveScene(t)
	s.p.noteSeen("uid-bob")
	require.Contains(t, s.p.lastSeen().people, "uid-bob")
	seen, appErr := s.p.newestSeen("uid-bob")
	require.Nil(t, appErr)
	require.Equal(t, inactiveStart.UnixMilli(), seen)

	recorder := httptest.NewRecorder()
	s.p.handlePeopleSeen(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/people/seen?id=uid-bob", nil), "uid-alice")
	require.Equal(t, http.StatusConflict, recorder.Code)

	s.configure(func(c *configuration) { c.EnableInactiveAccounts = false })
	s.p.flushLastSeen(true)
	require.Empty(t, s.p.lastSeen().people)
}

func TestTheInactiveCardIsForSystemAdmins(t *testing.T) {
	s := newInactiveScene(t)
	s.person("uid-bob", "bob", 90)

	ask := func(method, userID string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		s.p.handleInactive(recorder, httptest.NewRequest(method, "/api/v1/admin/inactive", nil), userID)

		return recorder
	}
	before := string(s.kv[kvInactiveState])
	s.jump(5 * time.Hour)
	refused := ask(http.MethodGet, "uid-bob")
	require.Equal(t, http.StatusForbidden, refused.Code)
	require.NotContains(t, refused.Body.String(), "bob")
	require.Equal(t, http.StatusMethodNotAllowed, ask(http.MethodPost, inactiveAdmin).Code)

	answered := ask(http.MethodGet, inactiveAdmin)
	require.Equal(t, http.StatusOK, answered.Code)
	require.Equal(t, "no-store", answered.Header().Get("Cache-Control"))
	var status inactiveStatus
	require.NoError(t, json.Unmarshal(answered.Body.Bytes(), &status))
	require.Equal(t, []string{"bob"}, inactiveNames(status))
	for _, empty := range []string{"unknown", "renamed", "programNames", "log"} {
		require.Contains(t, answered.Body.String(), `"`+empty+`":[]`)
	}
	require.Equal(t, before, string(s.kv[kvInactiveState]), "reading the card changes nothing")

	s.mu.Lock()
	s.readErr = errors.New("no connection")
	s.mu.Unlock()
	require.Equal(t, inactiveRefuseDatabase, s.status().Unread)
	require.Empty(t, s.status().Problem)
	require.True(t, s.status().On)
	s.mu.Lock()
	s.readErr, s.database = nil, "mysql"
	s.mu.Unlock()
	require.Equal(t, "This works only with PostgreSQL, and this server's database is mysql.", s.status().Problem)
}

// inactiveJobStore tells whether a read comes as a job's.
type inactiveJobStore struct {
	inactiveStore
	job bool
}

func (s *inactiveJobStore) accounts(ctx context.Context, _ string, _ int64) ([]inactiveAccount, error) {
	s.job, _ = ctx.Value(lentJob{}).(bool)

	return nil, ctx.Err()
}

// Whether a password that was being erased as the plugin stops is gone is asked
// all the same, when other reads of the database have been broken off.
func TestAnAccountIsLookedAtAgainWhileThePluginStops(t *testing.T) {
	s := newInactiveScene(t)
	store := &inactiveJobStore{}
	account, err := s.p.inactiveAgain(store, "id")
	require.NoError(t, err)
	require.Nil(t, account)
	require.True(t, store.job)
}

// Another server's look can last longer than Mattermost waits for a plugin to
// end, and the job that waits for it cannot be told to stop.
func TestTheEndDoesNotWaitForAnotherServersLook(t *testing.T) {
	p := &Plugin{}
	api := &plugintest.API{}
	api.On("LogInfo", "Not waiting any longer for the look for inactive accounts to stop").Return().Once()
	p.SetAPI(api)
	job := &fakePurgeJob{}
	r := p.inactives()
	r.schedule = func(cluster.JobPluginAPI, func()) (clipsJob, error) { return job, nil }
	p.startInactive()
	p.stopInactive()
	require.Equal(t, 1, job.closed)

	job.hangs = make(chan struct{})
	defer close(job.hangs)
	r.stopWait = time.Millisecond
	p.startInactive()
	p.stopInactive()
	api.AssertExpectations(t)
	require.Less(t, purgeStopWait+inactiveStopWait, 8*time.Second)
}
