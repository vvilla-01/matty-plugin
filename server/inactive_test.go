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
	Password  string
	Bot       bool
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
	calls    []string // what was asked of Mattermost, in order
	refuse   map[string]bool
	told     []string
	audits   []*model.AuditRecord
	onWait   func()
}

func newInactiveScene(t *testing.T) *inactiveScene {
	t.Helper()

	kv := map[string][]byte{}
	p, _, faults := kvBackedPluginWithFaultsOn(kv, &kvFaults{readFails: map[string]bool{}, writeFails: map[string]bool{}, writes: map[string]int{}})
	api, ok := p.API.(*plugintest.API)
	require.True(t, ok)

	s := &inactiveScene{t: t, p: p, api: api, kv: kv, faults: faults, clock: inactiveStart, database: "postgres", people: map[string]*fakeInactivePerson{}, refuse: map[string]bool{}}

	api.On("GetConfig").Return(func() *model.Config {
		s.mu.Lock()
		defer s.mu.Unlock()
		database := s.database
		cfg := &model.Config{}
		cfg.SqlSettings.DriverName = &database

		return cfg
	}).Maybe()
	api.On("HasPermissionTo", mock.Anything, model.PermissionManageSystem).Return(func(userID string, _ *model.Permission) bool {
		return userID == inactiveAdmin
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
	api.On("GetDirectChannel", "uid-bot", inactiveAdmin).Return(&model.Channel{Id: "dm-bot-victor"}, (*model.AppError)(nil)).Maybe()
	api.On("CreatePost", mock.Anything).Return(func(post *model.Post) *model.Post {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.told = append(s.told, post.Message)

		return post
	}, (*model.AppError)(nil)).Maybe()
	api.On("LogAuditRec", mock.Anything).Run(func(args mock.Arguments) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.audits = append(s.audits, args.Get(0).(*model.AuditRecord))
	}).Return().Maybe()
	for _, level := range []string{"LogInfo", "LogWarn"} {
		for pairs := 0; pairs <= 6; pairs++ {
			args := []any{mock.Anything}
			for i := 0; i < pairs*2; i++ {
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
	r.store = func(*Plugin) (inactiveStore, error) { return s, nil }
	r.schedule = func(cluster.JobPluginAPI, func()) (clipsJob, error) { return nil, nil }
	p.lastSeen().now = s.now

	p.setConfiguration(&configuration{EnableInactiveAccounts: true, InactiveDays: 30})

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

	return nil
}

func (s *inactiveScene) accounts(_ context.Context, id string) ([]inactiveAccount, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.readErr != nil {
		return nil, s.readErr
	}
	var accounts []inactiveAccount
	for _, person := range s.people {
		if person.DeletedAt == 0 && !person.Bot && !person.Remote && (id == "" || person.ID == id) {
			accounts = append(accounts, person.inactiveAccount)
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
	require.Equal(t, false, sectionDefaults["EnableInactiveAccounts"])
	require.Equal(t, 30, sectionDefaults["InactiveDays"])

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

// Every sign Mattermost or the plugin keeps of somebody having been here
// counts, whichever is the newest.
func TestAnythingSomebodyDidKeepsTheirAccount(t *testing.T) {
	recent := inactiveDaysAgo(3)
	for name, change := range map[string]func(*inactiveScene, *fakeInactivePerson){
		"signing in":               func(_ *inactiveScene, p *fakeInactivePerson) { p.LoginAt = recent },
		"their status":             func(_ *inactiveScene, p *fakeInactivePerson) { p.StatusAt = recent },
		"a session's last request": func(_ *inactiveScene, p *fakeInactivePerson) { p.SessionAt = recent },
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

	// While bob's is under way, carol signs in and dave is put on the list.
	s.onWait = func() {
		s.edit("uid-carol", func(p *fakeInactivePerson) { p.LoginAt = s.clock.UnixMilli() })
		cfg := *s.p.getConfiguration()
		cfg.InactiveKeep = "dave"
		s.p.setConfiguration(&cfg)
	}
	s.goOn(30 * time.Minute)
	require.Equal(t, []string{"erase uid-bob", "deactivate uid-bob"}, s.asks())
}

func TestTheListOfAccountsNeverDeactivated(t *testing.T) {
	require.Equal(t, []string{"alice", "bob", "carol", "dave"}, inactiveKept("@Alice\r\n# not: erin\nbob, carol\n\n  dave ;bob\n"))
	require.Empty(t, inactiveKept(" \n#\n"))

	s := newInactiveScene(t)
	s.person("uid-bob", "bob", 90)
	s.person("uid-carol", "carol", 90)
	s.configure(func(c *configuration) { c.InactiveKeep = "@Bob\nnobody" })
	status := s.status()
	require.Equal(t, 1, status.Kept)
	require.Equal(t, []string{"nobody"}, status.Unknown)
	s.goOn(25 * time.Hour)
	require.Equal(t, []string{"erase uid-carol", "deactivate uid-carol"}, s.asks())
}

func TestTheDaysHaveAFloor(t *testing.T) {
	for days, want := range map[int]int{-1: 30, 0: 30, 1: 7, 6: 7, 7: 7, 45: 45, 99999: 36500} {
		require.Equal(t, want, (&configuration{InactiveDays: days}).inactiveDays(), "%d", days)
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
	require.Equal(t, []string{"erase uid-bob", "deactivate uid-bob"}, s.asks())
}

// Switching it off and on again, or lowering the days, gives a day to look at
// the card first; raising the days does not.
func TestTheDaysWaitStartsAgainWhenMoreAccountsWouldGo(t *testing.T) {
	s := newInactiveScene(t)
	s.goOn(48 * time.Hour)
	s.person("uid-bob", "bob", 20)

	s.configure(func(c *configuration) { c.InactiveDays = 10 })
	require.Equal(t, s.now().Add(24*time.Hour).UnixMilli(), s.status().StartsAt)
	s.goOn(23*time.Hour + 30*time.Minute)
	require.Empty(t, s.asks())

	s.configure(func(c *configuration) { c.EnableInactiveAccounts = false })
	s.configure(func(c *configuration) { c.EnableInactiveAccounts = true })
	s.goOn(23*time.Hour + 30*time.Minute)
	require.Empty(t, s.asks())
	s.configure(func(c *configuration) { c.InactiveDays = 12 })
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
		state.look(true, 30, int64(i+1)*3*time.Hour.Milliseconds())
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
	require.Empty(t, s.told, "nobody was deactivated, so there is nobody to name")
	status := s.status()
	require.Equal(t, "carol", status.Log[0].Username)
	require.Contains(t, status.Log[0].Error, "erase was refused")
	require.False(t, status.Log[0].Password)
	require.True(t, status.Log[1].Password)
	require.Zero(t, status.Due)
	require.Greater(t, status.Next[0].At, s.now().Add(23*time.Hour).UnixMilli())

	s.goOn(24 * time.Hour)
	require.Empty(t, s.asks())
	s.refuse = map[string]bool{}
	s.goOn(30 * time.Minute)
	require.Equal(t, []string{"erase uid-bob", "deactivate uid-bob", "erase uid-carol", "deactivate uid-carol"}, s.asks())
	require.Empty(t, s.p.mustInactiveState(t).Tried)
	require.Len(t, s.told, 1)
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
	s.edit("uid-bob", func(p *fakeInactivePerson) { p.UpdateAt = s.clock.UnixMilli() })
	s.goOn(48 * time.Hour)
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
	s.goOn(24 * time.Hour)
	require.Len(t, s.asks(), 2*inactiveMost)
	require.Contains(t, s.told[0], fmt.Sprintf("%d accounts were deactivated", inactiveMost))
	require.Contains(t, s.told[0], fmt.Sprintf("- and %d more\n", inactiveMost-inactiveMostTold))
	require.Equal(t, inactiveMostTold+1, strings.Count(s.told[0], "\n- "))
	s.goOn(30 * time.Minute)
	require.Len(t, s.asks(), 6)
	require.Len(t, s.status().Log, inactiveLogShown)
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
	require.Contains(t, answered.Body.String(), `"unknown":[]`)
	require.Contains(t, answered.Body.String(), `"log":[]`)
	require.Equal(t, before, string(s.kv[kvInactiveState]), "reading the card changes nothing")

	s.mu.Lock()
	s.readErr = errors.New("no connection")
	s.mu.Unlock()
	require.Equal(t, inactiveRefuseDatabase, s.status().Problem)
	s.mu.Lock()
	s.readErr, s.database = nil, "mysql"
	s.mu.Unlock()
	require.Equal(t, "This works only with PostgreSQL, and this server's database is mysql.", s.status().Problem)
}
