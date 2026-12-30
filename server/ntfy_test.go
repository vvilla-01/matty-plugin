package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/vvilla-01/matty-plugin/server/ntfy"
	"github.com/vvilla-01/matty-plugin/server/release"
)

// Notices to ntfy: what goes out and when, what is kept of one that did not,
// the token file, what the plugin tells by itself, and the card's routes. The
// ntfy server is a stand-in here; ntfy_e2e_test.go holds the same to a real
// one.

const (
	ntfyTestToken    = "tk_AAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	ntfyRotatedToken = "tk_BBBBBBBBBBBBBBBBBBBBBBBBBBBBB"
)

var ntfyStart = time.Date(2026, 12, 28, 14, 5, 0, 0, time.UTC)

type ntfyScene struct {
	t      *testing.T
	p      *Plugin
	cfg    *configuration
	kv     map[string][]byte
	faults *kvFaults

	mu      sync.Mutex
	clock   time.Time
	version string
	free    uint64
	cluster bool

	// The stand-in ntfy server: whom it knows, and what it answers instead.
	origin *httptest.Server
	token  string
	answer func(w http.ResponseWriter, r *http.Request) bool
	asked  int
	got    []map[string]any
	taken  []string

	told   []string
	logged []string
}

func newNtfyScene(t *testing.T) *ntfyScene {
	t.Helper()

	kv := map[string][]byte{}
	faults := &kvFaults{readFails: map[string]bool{}, writeFails: map[string]bool{}, writes: map[string]int{}}
	s := &ntfyScene{t: t, kv: kv, faults: faults, clock: ntfyStart, version: "12.2.1", free: 50 << 30, token: ntfyTestToken}
	s.origin = httptest.NewServer(http.HandlerFunc(s.ntfy))
	t.Cleanup(s.origin.Close)

	s.cfg = &configuration{
		EnableNtfy: true, NtfyServer: s.origin.URL, NtfyTopic: "Server", NtfyToken: ntfyTestToken,
		NtfyUpdates: true, NtfyTrouble: true, NtfyCleanup: true, NtfyInactive: true,
	}
	s.p = s.server()

	return s
}

// server is a Mattermost server with the plugin, on the scene's store: the
// one before or after a restart, or another of the same cluster.
func (s *ntfyScene) server() *Plugin {
	p, _, _ := kvBackedPluginWithFaultsOn(s.kv, s.faults)
	api, ok := p.API.(*plugintest.API)
	require.True(s.t, ok)

	api.On("GetConfig").Return(func() *model.Config {
		name, site, driver, directory := "Our  server", "https://chat.example.com/", "local", "/data"
		cfg := &model.Config{}
		cfg.TeamSettings.SiteName, cfg.ServiceSettings.SiteURL = &name, &site
		cfg.FileSettings.DriverName, cfg.FileSettings.Directory = &driver, &directory
		cfg.ClusterSettings.Enable = &s.cluster

		return cfg
	}).Maybe()
	api.On("GetServerVersion").Return(func() string { return s.version }).Maybe()
	api.On("HasPermissionTo", mock.Anything, model.PermissionManageSystem).Return(func(userID string, _ *model.Permission) bool {
		return userID == "uid-admin"
	}).Maybe()
	api.On("GetUser", "uid-admin").Return(&model.User{Id: "uid-admin", Username: "ann"}, nil).Maybe()
	api.On("GetUsers", mock.Anything).Return([]*model.User{{Id: "uid-admin", Username: "ann", Roles: "system_user system_admin"}}, nil).Maybe()
	api.On("GetDirectChannel", "uid-bot", "uid-admin").Return(&model.Channel{Id: "dm"}, nil).Maybe()
	api.On("CreatePost", mock.Anything).Return(func(post *model.Post) *model.Post {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.told = append(s.told, post.Message)

		return post
	}, nil).Maybe()
	// In place of the ones that note nothing, of which testify would take the
	// first.
	api.ExpectedCalls = slices.DeleteFunc(api.ExpectedCalls, func(call *mock.Call) bool { return strings.HasPrefix(call.Method, "Log") })
	for _, level := range []string{"LogDebug", "LogInfo", "LogWarn", "LogError"} {
		for pairs := range 9 {
			args := make([]any, 1+2*pairs)
			for i := range args {
				args[i] = mock.Anything
			}
			api.On(level, args...).Run(func(args mock.Arguments) {
				s.mu.Lock()
				defer s.mu.Unlock()
				line := level
				for _, arg := range args {
					raw, _ := json.Marshal(arg)
					line += " " + string(raw)
				}
				s.logged = append(s.logged, line)
			}).Return().Maybe()
		}
	}

	p.bridgeLock.Lock()
	p.botUserID = "uid-bot"
	p.bridgeLock.Unlock()
	p.setConfiguration(s.cfg)
	p.releaseFound.Store(&release.Finding{State: release.Signed})

	r := p.ntfys()
	r.now = func() time.Time {
		s.mu.Lock()
		defer s.mu.Unlock()

		return s.clock
	}
	r.pause = func(time.Duration) {}
	r.freeSpace = func(string) (uint64, uint64, bool) { return s.free, 100 << 30, true }

	return p
}

// ntfy is the stand-in server.
func (s *ntfyScene) ntfy(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked++
	if s.answer != nil && s.answer(w, r) {
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+s.token {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"code":40101,"http":401,"error":"unauthorized"}`)
		return
	}
	if r.Method == http.MethodDelete {
		s.taken = append(s.taken, r.URL.Path)
		_, _ = io.WriteString(w, `{"id":"x","event":"message_delete"}`)
		return
	}
	var message map[string]any
	_ = json.NewDecoder(r.Body).Decode(&message)
	s.got = append(s.got, message)
	_, _ = io.WriteString(w, `{"id":"abc","event":"message"}`)
}

func (s *ntfyScene) down() {
	s.answer = func(w http.ResponseWriter, _ *http.Request) bool {
		w.WriteHeader(http.StatusBadGateway)
		return true
	}
}

func (s *ntfyScene) later(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clock = s.clock.Add(d)
}

// save is a save of the settings, once everything it sets going is done.
func (s *ntfyScene) save(p *Plugin, change func(cfg *configuration)) {
	previous := *p.getConfiguration()
	next := previous
	change(&next)
	s.cfg = &next
	p.setConfiguration(s.cfg)

	done := make(chan struct{})
	go func() {
		defer close(done)
		p.ntfyChanged(&previous, s.cfg)
	}()
	<-done
}

// start has the settings be these from before the plugin was up. A save has
// what waits tried again on a goroutine of its own, which may run late: after
// the first pass of a test that counts the tries.
func (s *ntfyScene) start(change func(cfg *configuration)) {
	next := *s.p.getConfiguration()
	change(&next)
	s.cfg = &next
	s.p.setConfiguration(s.cfg)
}

func (s *ntfyScene) pass(p *Plugin) { p.ntfyPass(context.Background()) }

func (s *ntfyScene) titles() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	titles := []string{}
	for _, message := range s.got {
		// One with nothing but a title goes as a message without one.
		title, titled := message["title"].(string)
		if !titled {
			title, _ = message["message"].(string)
		}
		titles = append(titles, title)
	}

	return titles
}

func (s *ntfyScene) state() ntfyState {
	state, err := readNtfyDoc[ntfyState](s.p, kvNtfyState)
	require.NoError(s.t, err)

	return state
}

func (s *ntfyScene) box() ntfyOutbox {
	box, err := readNtfyDoc[ntfyOutbox](s.p, kvNtfyOutbox)
	require.NoError(s.t, err)

	return box
}

// nothingSecretIsLogged is that no token is in the log, in the store or in what
// the bot told, and nothing a notice says in the log.
func (s *ntfyScene) nothingSecretIsLogged() {
	s.t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, line := range append(slices.Clone(s.logged), s.told...) {
		for _, secret := range []string{ntfyTestToken, ntfyRotatedToken, "deleted 12"} {
			require.NotContains(s.t, line, secret)
		}
	}
	for key, kept := range s.kv {
		require.NotContains(s.t, string(kept), ntfyTestToken, key)
		require.NotContains(s.t, string(kept), ntfyRotatedToken, key)
	}
}

func TestTheSceneNotesWhatIsLogged(t *testing.T) {
	s := newNtfyScene(t)
	s.p.API.LogWarn("something", "error", "a reason")
	require.Equal(t, []string{`LogWarn "something" "error" "a reason"`}, s.logged)
}

var ntfyReport = ntfyNotice{Kind: ntfyKindCleanup, Title: "history cleanup", Message: "deleted 12 messages"}

func TestANoticeGoesOut(t *testing.T) {
	s := newNtfyScene(t)
	s.p.ntfySend(ntfyReport)
	require.Len(t, s.box().Items, 1, "kept before it is sent")
	require.Zero(t, s.asked, "and not sent by whoever hands it over")
	s.pass(s.p)

	require.Len(t, s.got, 1)
	id := s.got[0]["sequence_id"]
	require.Len(t, id, 26)
	require.Equal(t, map[string]any{
		"topic": "Server", "title": "Our server: history cleanup", "message": "deleted 12 messages", "markdown": true,
		"priority": 2.0, "tags": []any{"broom"}, "sequence_id": id,
		"click": "https://chat.example.com/admin_console/plugins/plugin_ceo.villa.matty#history",
	}, s.got[0])
	require.Empty(t, s.box().Items)
	require.Equal(t, ntfyState{SentAt: ntfyStart.UnixMilli(), Log: []ntfyLine{{
		ID: id.(string), Kind: "cleanup", Server: strings.TrimPrefix(s.origin.URL, "http://"), Topic: "Server", Title: "Our server: history cleanup", Priority: 2, At: ntfyStart.UnixMilli(),
	}}}, s.state())
	s.nothingSecretIsLogged()
}

func TestWhatIsSwitchedOffGoesNowhere(t *testing.T) {
	s := newNtfyScene(t)
	for _, off := range []func(*configuration){
		func(cfg *configuration) { cfg.EnableNtfy = false },
		func(cfg *configuration) { cfg.NtfyCleanup = false },
	} {
		cfg := *s.cfg
		off(&cfg)
		s.p.setConfiguration(&cfg)
		s.p.ntfySend(ntfyReport)
	}
	s.p.setConfiguration(s.cfg)
	s.p.ntfySend(ntfyNotice{Kind: "something else", Title: "x"})
	s.pass(s.p)

	require.Zero(t, s.asked)
	require.Empty(t, s.kv, "and nothing is kept")
}

func TestANoticeWaitsForNtfyToComeBack(t *testing.T) {
	s := newNtfyScene(t)
	s.down()
	s.p.ntfySend(ntfyReport)
	s.p.ntfySend(ntfyNotice{Kind: ntfyKindInactive, Title: "second"})
	s.pass(s.p)
	require.Equal(t, 1, s.asked, "one failure stands for all of them")
	require.Equal(t, "The ntfy server answered with an error (502).", s.box().Trouble.Words)

	s.pass(s.p)
	require.Equal(t, 1, s.asked, "not before the wait is over")
	for i, wait := range []time.Duration{1, 2, 5, 10, 15, 15} {
		s.later(wait*time.Minute - time.Second)
		s.pass(s.p)
		require.Equal(t, 1+i, s.asked)
		s.later(time.Second)
		s.pass(s.p)
		require.Equal(t, 2+i, s.asked)
	}
	require.Empty(t, s.told)

	s.answer = nil
	s.later(15 * time.Minute)
	s.pass(s.p)
	require.Equal(t, []string{"Our server: second", "Our server: history cleanup"}, s.titles(), "the one tried less often first")
	require.Equal(t, "deleted 12 messages\n\n_Written at 14:05 UTC on 28 December. It could not be sent sooner._", s.got[1]["message"])
	require.Equal(t, ntfyOutbox{}, s.box(), "and nothing is left of the trouble")
	s.nothingSecretIsLogged()
}

func TestTheAdminsAreToldOnceThatNothingGoesOut(t *testing.T) {
	s := newNtfyScene(t)
	s.down()
	s.p.ntfySend(ntfyReport)
	for range 59 {
		s.pass(s.p)
		s.later(time.Minute)
	}
	require.Empty(t, s.told)
	for range 120 {
		s.later(time.Minute)
		s.pass(s.p)
	}
	require.Equal(t, []string{"Notices to ntfy have not gone out for an hour. The ntfy server answered with an error (502). They are tried again for a day. How it stands: System Console > Plugins > Matty > ntfy."}, s.told)
}

func TestANoticeIsGivenUpAfterADay(t *testing.T) {
	s := newNtfyScene(t)
	s.down()
	s.p.ntfySend(ntfyReport)
	s.pass(s.p)
	s.later(24 * time.Hour)
	s.pass(s.p)

	require.Equal(t, 1, s.asked)
	require.Empty(t, s.box().Items)
	require.Equal(t, "ntfy did not take it for a day.", s.state().Log[0].Error)
}

func TestANoticeNtfyWillNeverTakeIsNotTriedAgain(t *testing.T) {
	s := newNtfyScene(t)
	s.answer = func(w http.ResponseWriter, _ *http.Request) bool {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"code":40099,"error":"no such luck"}`)
		return true
	}
	s.p.ntfySend(ntfyReport)
	s.pass(s.p)
	s.later(time.Hour)
	s.pass(s.p)

	require.Equal(t, 1, s.asked)
	require.Empty(t, s.box().Items)
	require.Equal(t, "ntfy refused it: no such luck", s.state().Log[0].Error)
	require.Nil(t, s.box().Trouble)
}

func TestARestartLosesNothing(t *testing.T) {
	s := newNtfyScene(t)
	s.p.ntfySend(ntfyReport) // before it has started
	s.p.startNtfy()
	require.Eventually(t, func() bool { return len(s.titles()) == 1 }, 5*time.Second, 5*time.Millisecond)

	// Cut short while ntfy takes its time.
	arrived, release := make(chan struct{}), make(chan struct{})
	s.mu.Lock()
	s.answer = func(w http.ResponseWriter, r *http.Request) bool {
		s.mu.Unlock()
		close(arrived)
		select {
		case <-release:
		case <-r.Context().Done():
		}
		s.mu.Lock()
		w.WriteHeader(http.StatusBadGateway)
		return true
	}
	s.mu.Unlock()
	s.p.ntfySend(ntfyNotice{Kind: ntfyKindInactive, Title: "cut short"})
	<-arrived
	s.p.ntfySend(ntfyNotice{Kind: ntfyKindInactive, Title: "handed over meanwhile"})
	s.p.stopNtfy()
	close(release)
	s.p.ntfySend(ntfyNotice{Kind: ntfyKindInactive, Title: "while it stops"})
	require.Len(t, s.box().Items, 3)
	require.Nil(t, s.box().Trouble, "stopping is not ntfy's trouble")

	s.mu.Lock()
	s.answer = nil
	s.mu.Unlock()
	next := s.server()
	next.startNtfy()
	defer next.stopNtfy()
	require.Eventually(t, func() bool { return len(s.titles()) == 4 }, 5*time.Second, 5*time.Millisecond)
	require.Equal(t, []string{"Our server: cut short", "Our server: handed over meanwhile", "Our server: while it stops"}, s.titles()[1:])
}

func TestAStoreThatFailsLosesNothing(t *testing.T) {
	s := newNtfyScene(t)
	s.faults.writeFails[kvNtfyOutbox] = true
	s.p.ntfySend(ntfyReport)
	s.pass(s.p)
	require.Zero(t, s.asked)

	s.faults.writeFails[kvNtfyOutbox] = false
	s.pass(s.p)
	require.Len(t, s.titles(), 1)
}

func TestTwoServersSendANoticeOnce(t *testing.T) {
	s := newNtfyScene(t)
	other := s.server()
	var during []string
	s.answer = func(http.ResponseWriter, *http.Request) bool {
		// While the first is at it, the second looks.
		if s.asked == 1 {
			s.mu.Unlock()
			s.pass(other)
			s.mu.Lock()
			during = append(during, "looked")
		}
		return false
	}
	s.p.ntfySend(ntfyReport)
	s.pass(s.p)
	require.Equal(t, []string{"looked"}, during)
	require.Len(t, s.titles(), 1)
}

func TestANoticeTakesThePlaceOfTheOneItReplaces(t *testing.T) {
	s := newNtfyScene(t)
	s.p.ntfySend(ntfyNotice{Kind: ntfyKindTrouble, Title: "away", Replaces: "matty-1"})
	s.later(time.Second)
	s.p.ntfySend(ntfyNotice{Kind: ntfyKindTrouble, Title: "back", Replaces: "matty-1"})
	s.pass(s.p)
	require.Equal(t, []string{"Our server: back"}, s.titles())
	require.Equal(t, "matty-1", s.got[0]["sequence_id"])
}

func TestTooManyWaiting(t *testing.T) {
	s := newNtfyScene(t)
	s.down()
	for range ntfyMostWaiting + 5 {
		s.p.ntfySend(ntfyReport)
	}
	s.pass(s.p)
	require.Len(t, s.box().Items, ntfyMostWaiting)
	require.Len(t, s.state().Log, 5)
	require.Equal(t, "Too many other notices were waiting.", s.state().Log[0].Error)
}

func TestALongNoticeIsCut(t *testing.T) {
	s := newNtfyScene(t)
	s.p.ntfySend(ntfyNotice{Kind: ntfyKindTrouble, Title: strings.Repeat("t", 3000), Message: strings.Repeat("ä\n", 5000)})
	s.later(time.Hour)
	s.pass(s.p)
	require.Len(t, s.got, 1)
	require.Contains(t, s.got[0]["message"], "…")
	require.Contains(t, s.got[0]["message"], "It could not be sent sooner")
	require.Len(t, s.box().Items, 0)
}

// ---------------------------------------------------------------- the token

func TestANewTokenInTheFileCountsAtOnce(t *testing.T) {
	s := newNtfyScene(t)
	path := filepath.Join(t.TempDir(), "ntfy-token")
	require.NoError(t, os.WriteFile(path, []byte(ntfyTestToken+"\n"), 0o600))
	s.save(s.p, func(cfg *configuration) { cfg.NtfyToken, cfg.NtfyTokenFile = "tk_of-the-setting", path })
	s.p.ntfySend(ntfyReport)
	s.pass(s.p)
	require.Len(t, s.titles(), 1)

	// The script: ntfy has the new token a moment before the file does.
	s.token = ntfyRotatedToken
	s.p.ntfySend(ntfyReport)
	s.pass(s.p)
	require.Len(t, s.titles(), 1)
	require.Equal(t, "ntfy does not know this access token, or user name and password.", s.box().Trouble.Words)
	require.NoError(t, os.WriteFile(path, []byte("NTFY_TOKEN="+ntfyRotatedToken), 0o600))
	s.later(time.Minute)
	s.pass(s.p)
	require.Len(t, s.titles(), 2, "with no save and no restart")

	// A file that is not there is not made up for by the setting.
	require.NoError(t, os.Remove(path))
	asked := s.asked
	s.p.ntfySend(ntfyReport)
	s.pass(s.p)
	require.Equal(t, asked, s.asked)
	require.Equal(t, "The token file is not there.", s.box().Trouble.Words)
	s.nothingSecretIsLogged()
}

// The path the setting has to begin with says nothing until there is a file.
func TestTheStandardTokenFileMayBeMissing(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "ntfy")
	require.NoError(t, os.Mkdir(folder, 0o700))
	standard := filepath.Join(folder, "credentials.conf")
	signIn := func(cfg configuration, wantHow string, want ntfy.Auth, wantErr error) {
		t.Helper()
		auth, how, err := cfg.ntfySignIn(standard)
		require.Equal(t, wantErr, err)
		require.Equal(t, wantHow, how)
		require.Equal(t, want, auth)
	}
	typed := configuration{NtfyTokenFile: standard, NtfyToken: ntfyTestToken}
	password := configuration{NtfyTokenFile: standard, NtfyUsername: "ann", NtfyToken: "pass"}

	signIn(configuration{NtfyTokenFile: standard}, "none", ntfy.Auth{}, nil)
	signIn(typed, "token", ntfy.Auth{Secret: ntfyTestToken}, nil)
	signIn(password, "password", ntfy.Auth{User: "ann", Secret: "pass"}, nil)
	signIn(configuration{NtfyTokenFile: folder + "/other.conf", NtfyToken: ntfyTestToken}, "file", ntfy.Auth{}, ntfy.ErrTokenMissing)

	require.NoError(t, os.WriteFile(standard, []byte("NTFY_TOKEN=\""+ntfyRotatedToken+"\"\n"), 0o600))
	for _, cfg := range []configuration{{NtfyTokenFile: standard}, typed, password} {
		signIn(cfg, "file", ntfy.Auth{Secret: ntfyRotatedToken}, nil)
	}
	signIn(configuration{NtfyToken: ntfyTestToken}, "token", ntfy.Auth{Secret: ntfyTestToken}, nil)

	require.NoError(t, os.WriteFile(standard, []byte("NTFY_TOKEN=\n"), 0o600))
	signIn(typed, "file", ntfy.Auth{}, ntfy.ErrTokenNone)

	require.Equal(t, ntfy.StandardTokenFile, manifestDefaults(t)["NtfyTokenFile"])
}

func TestASaveTriesWhatWaits(t *testing.T) {
	s := newNtfyScene(t)
	s.token = ntfyRotatedToken
	s.p.ntfySend(ntfyReport)
	s.pass(s.p)
	require.Equal(t, 1, s.asked)

	s.save(s.p, func(cfg *configuration) { cfg.NtfyToken = ntfyRotatedToken })
	require.Eventually(t, func() bool { return s.box().Hold == 0 }, 5*time.Second, time.Millisecond)
	s.pass(s.p)
	require.Len(t, s.titles(), 1)
}

// A notice for a topic that is none waits by itself, and only for a minute.
func TestASaveTriesWhatWaitsForItsTopicAtOnce(t *testing.T) {
	s := newNtfyScene(t)
	s.start(func(cfg *configuration) { cfg.NtfyTopic = "" })
	s.p.ntfySend(ntfyReport)
	s.pass(s.p)
	require.Zero(t, s.asked)
	require.Greater(t, s.box().Items[0].Next, s.clock.UnixMilli())

	s.save(s.p, func(cfg *configuration) { cfg.NtfyTopic = "Server" })
	require.Eventually(t, func() bool { return s.box().Items[0].Next == 0 }, 5*time.Second, time.Millisecond)
	s.pass(s.p)
	require.Len(t, s.titles(), 1)

	// But one that is on its way just now is left to it.
	s.p.ntfySend(ntfyReport)
	s.p.ntfyKeepFresh()
	item, _, claimed := s.p.ntfyClaim()
	require.True(t, claimed)
	s.p.ntfyTryNow(true)
	require.Equal(t, item.Next, s.box().Items[0].Next)
	s.pass(s.server())
	require.Len(t, s.titles(), 1)

	s.later(ntfyHeld)
	s.pass(s.p)
	require.Len(t, s.titles(), 2, "unless whoever sent it was stopped")
	require.Equal(t, ntfyOutbox{}, s.box())
}

func TestSwitchedOffWhatWaitsIsThrownAway(t *testing.T) {
	s := newNtfyScene(t)
	s.down()
	s.p.ntfySend(ntfyReport)
	s.pass(s.p)
	s.save(s.p, func(cfg *configuration) { cfg.EnableNtfy = false })
	require.Eventually(t, func() bool { return len(s.box().Items) == 0 && s.box().Trouble == nil }, 5*time.Second, time.Millisecond)

	s.answer = nil
	s.pass(s.p)
	require.Equal(t, 1, s.asked)
}

func TestOneTopicRefusedDoesNotHoldUpTheOther(t *testing.T) {
	s := newNtfyScene(t)
	s.start(func(cfg *configuration) { cfg.NtfyAnnounceTopic = "Members" })
	s.answer = func(w http.ResponseWriter, r *http.Request) bool {
		raw, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(raw))
		if !strings.Contains(string(raw), `"Members"`) {
			return false
		}
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"code":40301,"error":"forbidden"}`)
		return true
	}
	s.p.ntfySend(ntfyNotice{Kind: ntfyKindAnnouncement, Title: "for everybody"})
	s.p.ntfySend(ntfyReport)
	s.pass(s.p)
	require.Equal(t, []string{"Our server: history cleanup"}, s.titles())
	require.Len(t, s.box().Items, 1)
	require.Nil(t, s.box().Trouble)
	require.Equal(t, "ntfy does not let this account publish to this topic.", s.box().Topics[ntfyForEveryone].Words)

	s.answer = nil
	s.later(time.Minute)
	s.pass(s.p)
	require.Equal(t, "for everybody", s.titles()[1], "an announcement keeps its own title")
	require.Equal(t, "Members", s.got[1]["topic"])
	require.Equal(t, ntfyOutbox{}, s.box())
}

func TestATopicThatIsNoneHoldsUpOnlyItsOwn(t *testing.T) {
	for name, test := range map[string]struct {
		change func(cfg *configuration)
		goes   string
		whose  string
		told   string
	}{
		"the announcements'": {
			func(cfg *configuration) { cfg.NtfyAnnounceTopic = "Team News" }, "Our server: history cleanup", ntfyForEveryone,
			"Announcements for ntfy have not gone out for an hour. The topic for announcements has to have 1 to 64 letters, digits, dashes and underscores, and nothing else. They are tried",
		},
		"the admins'": {
			func(cfg *configuration) { cfg.NtfyTopic, cfg.NtfyAnnounceTopic = "", "Members" }, "for everybody", ntfyForAdmins,
			"Notices to the admins' ntfy topic have not gone out for an hour. Enter a topic. They are tried",
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newNtfyScene(t)
			s.start(test.change)
			s.p.ntfySend(ntfyNotice{Kind: ntfyKindAnnouncement, Title: "for everybody"})
			s.p.ntfySend(ntfyReport)
			s.p.ntfySend(ntfyNotice{Kind: ntfyKindAnnouncement, Title: "again"})
			for range 90 {
				s.pass(s.p)
				s.later(time.Minute)
			}
			require.Contains(t, s.titles(), test.goes)
			require.NotNil(t, s.box().Topics[test.whose])
			require.Nil(t, s.box().Trouble)
			require.Len(t, s.told, 1, "once")
			require.Contains(t, s.told[0], test.told)

			s.save(s.p, func(cfg *configuration) { cfg.NtfyTopic, cfg.NtfyAnnounceTopic = "Server", "Members" })
			require.Eventually(t, func() bool { return s.box().Items[0].Next == 0 }, 5*time.Second, time.Millisecond)
			s.pass(s.p)
			require.Len(t, s.titles(), 3)
			require.Equal(t, ntfyOutbox{}, s.box())
		})
	}
}

// A topic the account may not write to is told once, however often notices go
// out to the other, and however rarely.
func TestTheBotTellsOfOneTopicOnce(t *testing.T) {
	for _, every := range []int{30, 120} {
		s := newNtfyScene(t)
		s.start(func(cfg *configuration) { cfg.NtfyAnnounceTopic = "Members" })
		s.answer = func(w http.ResponseWriter, r *http.Request) bool {
			raw, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(raw))
			if strings.Contains(string(raw), `"Members"`) {
				w.WriteHeader(http.StatusForbidden)
				_, _ = io.WriteString(w, `{"code":40301,"error":"forbidden"}`)
				return true
			}
			return false
		}
		s.p.ntfySend(ntfyNotice{Kind: ntfyKindAnnouncement, Title: "for everybody"})
		for minute := range 23 * 60 {
			if minute%every == 0 {
				s.p.ntfySend(ntfyReport)
			}
			s.pass(s.p)
			s.later(time.Minute)
		}
		require.Len(t, s.titles(), (23*60+every-1)/every)
		require.Len(t, s.told, 1)
		require.Contains(t, s.told[0], "Announcements for ntfy have not gone out for an hour. ntfy does not let this account publish to this topic.")
	}
}

// Both topics may be in trouble, each for a reason of its own.
func TestARefusedTopicHidesNoOtherTrouble(t *testing.T) {
	s := newNtfyScene(t)
	s.start(func(cfg *configuration) { cfg.NtfyAnnounceTopic = "Members" })
	full := true
	s.answer = func(w http.ResponseWriter, r *http.Request) bool {
		raw, _ := io.ReadAll(r.Body)
		if full && strings.Contains(string(raw), `"Server"`) {
			w.WriteHeader(http.StatusInternalServerError)
			return true
		}
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"code":40301,"error":"forbidden"}`)
		return true
	}
	s.p.ntfySend(ntfyNotice{Kind: ntfyKindAnnouncement, Title: "for everybody"})
	s.p.ntfySend(ntfyReport)
	for range 5 * 60 {
		s.pass(s.p)
		s.later(time.Minute)
	}
	require.Len(t, s.told, 2)
	require.Contains(t, strings.Join(s.told, "\n"), "Notices to ntfy have not gone out for an hour.")
	require.Contains(t, strings.Join(s.told, "\n"), "Announcements for ntfy have not gone out for an hour.")
	require.Equal(t, ntfyStart.UnixMilli(), s.box().Trouble.Since)
	require.Less(t, s.asked, 60, "the waits do not begin anew")

	full = false
	for range 60 {
		s.pass(s.p)
		s.later(time.Minute)
	}
	require.Nil(t, s.box().Trouble, "once ntfy has answered for both topics")
	require.Len(t, s.box().Topics, 2)
}

// Something in front of ntfy may refuse one notice for what is in it. The
// others are not to wait for that one.
func TestOneNoticeThatNeverPassesHoldsUpNoOther(t *testing.T) {
	for _, status := range []int{http.StatusNotAcceptable, http.StatusBadRequest, http.StatusInternalServerError} {
		s := newNtfyScene(t)
		s.answer = func(w http.ResponseWriter, r *http.Request) bool {
			raw, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(raw))
			if !strings.Contains(string(raw), "DROP TABLE") {
				return false
			}
			w.WriteHeader(status)
			_, _ = io.WriteString(w, "<html>No.</html>")
			return true
		}
		s.p.ntfySend(ntfyNotice{Kind: ntfyKindInactive, Title: "DROP TABLE"})
		s.p.ntfySend(ntfyReport)
		s.p.ntfySend(ntfyNotice{Kind: ntfyKindInactive, Title: "third"})
		s.pass(s.p)
		require.Empty(t, s.titles())
		s.later(time.Minute)
		s.pass(s.p)
		require.Equal(t, []string{"Our server: history cleanup", "Our server: third"}, s.titles())
		require.Len(t, s.box().Items, 1)

		// By now it is tried every quarter of an hour.
		for tried := s.asked; ; tried = s.asked {
			s.pass(s.p)
			if s.box().Failures > len(ntfyWaits) && s.asked > tried {
				break
			}
			s.later(time.Minute)
		}
		s.later(30 * time.Second)
		s.p.ntfySend(ntfyNotice{Kind: ntfyKindInactive, Title: "fourth"})
		s.pass(s.p)
		require.Len(t, s.titles(), 2, "not within a minute of the last time")
		s.later(30 * time.Second)
		s.pass(s.p)
		require.Equal(t, []string{"Our server: fourth"}, s.titles()[2:])
	}
}

func TestAnOutageKeepsTheOrder(t *testing.T) {
	s := newNtfyScene(t)
	s.token = ntfyRotatedToken
	for _, title := range []string{"one", "two", "three"} {
		s.p.ntfySend(ntfyNotice{Kind: ntfyKindInactive, Title: title})
	}
	for range 40 {
		s.pass(s.p)
		s.later(time.Minute)
	}
	s.token = ntfyTestToken
	s.later(time.Hour)
	s.pass(s.p)
	require.Equal(t, []string{"Our server: one", "Our server: two", "Our server: three"}, s.titles())
}

// A virtual machine may start with its clock ahead, and have a try fail before
// it is put right.
func TestAClockThatWasAheadHoldsNothingUp(t *testing.T) {
	s := newNtfyScene(t)
	s.later(8 * time.Hour)
	s.down()
	s.p.ntfySend(ntfyReport)
	s.pass(s.p)
	s.later(-8 * time.Hour)
	s.pass(s.p)
	require.Equal(t, 2, s.asked)
	require.Equal(t, ntfyStart.UnixMilli(), s.box().Trouble.Since)

	s.answer = nil
	s.later(2 * time.Minute)
	s.pass(s.p)
	require.Len(t, s.titles(), 1)
}

// What is left of an outage must not have a later hiccup told as an hour's
// trouble, nor a later outage pass in silence.
func TestTroubleEndsWithWhatWaited(t *testing.T) {
	s := newNtfyScene(t)
	for _, end := range []func(){
		func() { s.later(24 * time.Hour); s.pass(s.p) },
		func() {
			s.answer = func(w http.ResponseWriter, _ *http.Request) bool {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"code":40099,"error":"no such luck"}`)
				return true
			}
			s.later(20 * time.Minute)
			s.pass(s.p)
		},
		func() {
			s.save(s.p, func(cfg *configuration) { cfg.NtfyInactive = false })
			s.pass(s.p)
			s.save(s.p, func(cfg *configuration) { cfg.NtfyInactive = true })
		},
	} {
		s.told = nil
		s.down()
		s.p.ntfySend(ntfyNotice{Kind: ntfyKindInactive, Title: "x"})
		for range 70 {
			s.pass(s.p)
			s.later(time.Minute)
		}
		require.Len(t, s.told, 1, "each outage is told")
		end()
		require.Equal(t, ntfyOutbox{}, s.box())

		s.later(10 * 24 * time.Hour)
		s.down()
		s.p.ntfySend(ntfyNotice{Kind: ntfyKindInactive, Title: "x"})
		s.pass(s.p)
		s.later(time.Minute)
		s.pass(s.p)
		require.Len(t, s.told, 1, "and a hiccup is not")
		s.answer = nil
		s.later(time.Hour)
		s.pass(s.p)
		require.Equal(t, ntfyOutbox{}, s.box())
	}
}

func TestTheBotTellsOnlyWhatIsKeptAsTold(t *testing.T) {
	s := newNtfyScene(t)
	s.down()
	s.p.ntfySend(ntfyReport)
	s.pass(s.p)
	s.later(time.Hour)
	s.faults.writeFails[kvNtfyOutbox] = true
	for range 5 {
		s.p.ntfyTellTrouble()
	}
	require.Empty(t, s.told)
	s.faults.writeFails[kvNtfyOutbox] = false
	s.p.ntfyTellTrouble()
	s.p.ntfyTellTrouble()
	require.Len(t, s.told, 1)
}

func TestAnAnswerThatRepeatsTheTokenLeavesNoTrace(t *testing.T) {
	s := newNtfyScene(t)
	for _, answer := range []func(w http.ResponseWriter, r *http.Request){
		func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"code":40000,"error":"bad header `+r.Header.Get("Authorization")+`"}`)
		},
		func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "https://"+strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")+".example.com/")
			w.WriteHeader(http.StatusFound)
		},
	} {
		s.answer = func(w http.ResponseWriter, r *http.Request) bool {
			answer(w, r)
			return true
		}
		s.p.ntfySend(ntfyReport)
		for range 70 {
			s.pass(s.p)
			s.later(time.Minute)
		}
		for path, body := range map[string]any{"/test": nil, "/send": map[string]any{"title": "x"}} {
			_, said := s.ask(http.MethodPost, path, "uid-admin", body)
			require.NotContains(t, strings.ToLower(said), strings.ToLower(ntfyTestToken))
		}
		_, said := s.ask(http.MethodGet, "", "uid-admin", nil)
		require.NotContains(t, strings.ToLower(said), strings.ToLower(ntfyTestToken))
	}
	require.NotEmpty(t, s.logged)
	require.Len(t, s.told, 1)
	for _, line := range append(s.logged, s.told...) {
		require.NotContains(t, strings.ToLower(line), strings.ToLower(ntfyTestToken))
	}
	s.nothingSecretIsLogged()
}

func TestNtfySettingsAreTidied(t *testing.T) {
	cfg := &configuration{
		NtfyServer: " https://ntfy.example.com// ", NtfyTopic: " /Server ", NtfyAnnounceTopic: "Members/", NtfyToken: " bearer " + ntfyTestToken + "\n",
		NtfyUsername: " ann ", NtfyTokenFile: " /etc/matty/ntfy-token ",
	}
	cfg.normalize()
	require.Equal(t, "https://ntfy.example.com", cfg.NtfyServer)
	require.Equal(t, "Server", cfg.NtfyTopic)
	require.Equal(t, "Members", cfg.NtfyAnnounceTopic)
	require.Equal(t, ntfyTestToken, cfg.NtfyToken)
	require.Equal(t, "ann", cfg.NtfyUsername)
	require.Equal(t, "/etc/matty/ntfy-token", cfg.NtfyTokenFile)

	cfg = &configuration{NtfyToken: redactedSetting}
	cfg.normalize()
	require.Empty(t, cfg.NtfyToken)
}

// ---------------------------------------------------------------- what it tells by itself

// minutes lets time go by, a look each minute.
func (s *ntfyScene) minutes(p *Plugin, n int) {
	for range n {
		s.later(time.Minute)
		p.ntfyLook()
		s.pass(p)
	}
}

func TestTroubleIsToldOnceItLasts(t *testing.T) {
	s := newNtfyScene(t)
	s.save(s.p, func(cfg *configuration) { cfg.BroadcastBoxURL = "http://10.0.0.7:8080" })
	s.minutes(s.p, 3)

	s.p.countPollFailure(true)
	s.minutes(s.p, 4)
	s.p.resetPollFailures()
	s.minutes(s.p, 1)
	require.Empty(t, s.titles(), "a restart next door is not told")

	s.p.countPollFailure(true)
	s.minutes(s.p, 5)
	require.Empty(t, s.titles())
	s.minutes(s.p, 40)
	require.Equal(t, []string{"Our server: Broadcast Box does not answer"}, s.titles())
	require.Equal(t, "The list of streams could not be read for 5 minutes. The panel tells system admins why.", s.got[0]["message"])
	require.Equal(t, 4.0, s.got[0]["priority"])

	// Also after a restart, which begins with the trouble as it was.
	next := s.server()
	next.countPollFailure(true)
	s.minutes(next, 10)
	require.Len(t, s.titles(), 1)
	next.resetPollFailures()
	s.minutes(next, 3)
	require.Equal(t, "Our server: Broadcast Box answers again", s.titles()[1])
	require.Equal(t, "It took 55 minutes.", s.got[1]["message"])
	require.Equal(t, 3.0, s.got[1]["priority"])
	require.Equal(t, s.got[0]["sequence_id"], s.got[1]["sequence_id"], "it takes the first one's place")
}

func TestVoiceTheDiskAndTheFilesAreWatched(t *testing.T) {
	s := newNtfyScene(t)
	s.save(s.p, func(cfg *configuration) { cfg.EnableVoice, cfg.MumbleServer = true, "voice.example.com" })
	s.free = 4 << 30
	s.p.releaseFound.Store(&release.Finding{State: release.Altered})
	s.minutes(s.p, 20)
	require.ElementsMatch(t, []string{
		"Our server: No connection to the voice server", "Our server: The disk is nearly full", "Our server: The plugin's files were changed",
	}, s.titles())
	require.Equal(t, "4.0 GB of 100.0 GB are left where Mattermost keeps its files.", s.got[1]["message"])

	// A little more room is not enough, and what is not used any more is
	// not right again.
	s.free = 11 << 29
	s.save(s.p, func(cfg *configuration) { cfg.EnableVoice = false })
	s.minutes(s.p, 10)
	require.Len(t, s.titles(), 3)
	s.free = 7 << 30
	s.minutes(s.p, 10)
	require.Equal(t, []string{"Our server: There is room on the disk again"}, s.titles()[3:])
}

// connected is whether a server has the plugin's place on the Mumble server.
func connected(p *Plugin, is bool) {
	p.voiceLock.Lock()
	defer p.voiceLock.Unlock()
	p.voice.connected = is
}

// In a cluster only one server can hold the plugin's name on Mumble, so the
// others are never connected.
func TestAClusterIsConnectedWhenOneOfItsServersIs(t *testing.T) {
	s := newNtfyScene(t)
	s.cluster = true
	s.save(s.p, func(cfg *configuration) { cfg.EnableVoice, cfg.MumbleServer = true, "voice.example.com" })
	other := s.server()
	both := func(minutes int) {
		for range minutes {
			s.later(time.Minute)
			other.ntfyLook()
			s.p.ntfyLook()
			s.pass(s.p)
		}
	}

	connected(s.p, true)
	both(120)
	require.Empty(t, s.titles(), "nothing is wrong")

	connected(s.p, false)
	both(4)
	connected(s.p, true)
	both(60)
	require.Empty(t, s.titles(), "not for long enough, though the other never had it")

	connected(s.p, false)
	both(10)
	require.Equal(t, []string{"Our server: No connection to the voice server"}, s.titles(), "told by one of them")
	require.Contains(t, s.got[0]["message"], " for 5 minutes.", "not since that one started")
	both(50)
	connected(other, true)
	both(60)
	require.Equal(t, []string{"Our server: Connected to the voice server again"}, s.titles()[1:], "whichever has it now")
	require.Contains(t, []any{"It took 58 minutes.", "It took 59 minutes.", "It took 60 minutes."}, s.got[1]["message"])
	connected(s.p, true)
	connected(other, false)
	both(60)
	require.Len(t, s.titles(), 2, "and nothing when it changes hands")
}

func TestEachServerOfAClusterHasItsOwnDisk(t *testing.T) {
	s := newNtfyScene(t)
	s.cluster = true
	seen := func(at time.Time) {
		_, err := changeNtfyDoc(s.p, kvNtfyWatch, func(watched *ntfyWatched) bool {
			watched.Troubles = map[string]ntfyOpenTrouble{"disk": {Since: 1, Seen: at.UnixMilli(), Server: "another"}}
			return true
		})
		require.NoError(t, err)
	}
	seen(ntfyStart)
	s.minutes(s.p, 29)
	require.Empty(t, s.titles(), "this disk having room says nothing of the other's")
	s.minutes(s.p, 3)
	require.Equal(t, []string{"Our server: There is room on the disk again"}, s.titles(), "until that server is gone")
	require.Equal(t, "How long it took is not known.", s.got[0]["message"])

	seen(s.clock)
	s.free = 6 << 30
	s.minutes(s.p, 32)
	require.Equal(t, []string{"Our server: There is room on the disk again"}, s.titles()[1:], "this one is not full because the other was")
	s.got = s.got[:1]

	s.free = 1 << 30
	seen(s.clock)
	s.minutes(s.p, 29)
	require.Len(t, s.titles(), 1, "the other told of it, and still sees it")
	s.minutes(s.p, 3)
	require.Equal(t, []string{"Our server: The disk is nearly full"}, s.titles()[1:])
}

// A container that is made anew has another host name.
func TestTroubleIsOverForTheNextServerToo(t *testing.T) {
	s := newNtfyScene(t)
	s.free = 1 << 30
	s.minutes(s.p, 6)
	require.Len(t, s.titles(), 1)
	_, err := changeNtfyDoc(s.p, kvNtfyWatch, func(watched *ntfyWatched) bool {
		open := watched.Troubles["disk"]
		open.Server = "3f9a1c"
		watched.Troubles["disk"] = open
		return true
	})
	require.NoError(t, err)

	next := s.server()
	s.minutes(next, 20)
	require.Len(t, s.titles(), 1, "not told a second time")
	s.free = 50 << 30
	s.minutes(next, 6)
	require.Equal(t, []string{"Our server: There is room on the disk again"}, s.titles()[1:])
	require.Contains(t, s.got[1]["message"], "It took 2")
}

// Trouble whose notice never went out is told once ntfy is back, if it is
// still so. So is a newer version.
func TestWhatWasThrownAwayIsToldAgain(t *testing.T) {
	for name, lost := range map[string]func(s *ntfyScene){
		"given up": func(s *ntfyScene) { s.minutes(s.p, 25*60) },
		"switched off": func(s *ntfyScene) {
			s.save(s.p, func(cfg *configuration) { cfg.EnableNtfy = false })
			require.Eventually(t, func() bool { return len(s.box().Items) == 0 }, 5*time.Second, time.Millisecond)
			s.minutes(s.p, 5)
			s.save(s.p, func(cfg *configuration) { cfg.EnableNtfy = true })
		},
		"their kinds switched off": func(s *ntfyScene) {
			s.save(s.p, func(cfg *configuration) { cfg.NtfyTrouble, cfg.NtfyUpdates = false, false })
			s.minutes(s.p, 5)
			s.save(s.p, func(cfg *configuration) { cfg.NtfyTrouble, cfg.NtfyUpdates = true, true })
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newNtfyScene(t)
			s.down()
			s.free = 1 << 30
			s.minutes(s.p, 10)
			s.p.ntfyTellUpdate("4.99.0", "https://example.com/v4.99.0")
			s.pass(s.p)
			require.Len(t, s.box().Items, 2)

			lost(s)
			s.answer = nil
			require.Eventually(t, func() bool {
				watched, err := readNtfyDoc[ntfyWatched](s.p, kvNtfyWatch)
				return err == nil && watched.Offered == ""
			}, 5*time.Second, time.Millisecond)
			s.p.ntfyTellUpdate("4.99.0", "https://example.com/v4.99.0")
			s.minutes(s.p, 30)
			require.ElementsMatch(t, []string{"Our server: The disk is nearly full", "Our server: Matty Plugin 4.99.0 is out"}, s.titles())

			s.p.ntfyTellUpdate("4.99.0", "https://example.com/v4.99.0")
			s.minutes(s.p, 60)
			require.Len(t, s.titles(), 2, "and only once")
		})
	}
}

// What began or ended while telling of trouble was off is not mixed up with
// what was told before.
func TestSwitchedOffTroubleIsForgotten(t *testing.T) {
	s := newNtfyScene(t)
	s.free = 1 << 30
	s.minutes(s.p, 10)
	require.Len(t, s.titles(), 1)

	s.save(s.p, func(cfg *configuration) { cfg.NtfyTrouble = false })
	s.minutes(s.p, 5)
	s.free = 50 << 30
	s.later(7 * 24 * time.Hour)
	s.minutes(s.p, 5)
	s.save(s.p, func(cfg *configuration) { cfg.NtfyTrouble = true })
	s.minutes(s.p, 10)
	require.Len(t, s.titles(), 1, "no end of what nobody was told of")

	s.free = 1 << 30
	s.minutes(s.p, 20)
	require.Equal(t, []string{"Our server: The disk is nearly full"}, s.titles()[1:])
}

// A network drive whose server is away may never answer.
func TestADiskThatNeverAnswersHoldsUpNothing(t *testing.T) {
	s := newNtfyScene(t)
	s.free = 1 << 30
	s.minutes(s.p, 10)
	require.Len(t, s.titles(), 1)

	answer, asked := make(chan struct{}), atomic.Int32{}
	s.p.ntfys().diskWait = 10 * time.Millisecond
	s.p.ntfys().freeSpace = func(string) (uint64, uint64, bool) {
		asked.Add(1)
		<-answer
		return 50 << 30, 100 << 30, true
	}
	s.minutes(s.p, 6)
	require.EqualValues(t, 1, asked.Load(), "one question at a time")
	s.p.ntfySend(ntfyReport)
	s.pass(s.p)
	require.Equal(t, []string{"Our server: history cleanup"}, s.titles()[1:], "not over either, as nobody knows")

	close(answer)
	s.p.ntfys().diskWait = ntfyDiskWait
	s.minutes(s.p, 1)
	require.Equal(t, []string{"Our server: There is room on the disk again"}, s.titles()[2:])
}

func TestNewVersionsAreTold(t *testing.T) {
	s := newNtfyScene(t)
	s.p.ntfyStarted()
	s.pass(s.p)
	require.Empty(t, s.titles(), "nothing to compare with yet")

	s.version = "12.3.0"
	next := s.server()
	next.ntfyStarted()
	next.ntfyTellUpdate("4.99.0", "https://example.com/v4.99.0")
	next.ntfyTellUpdate("4.99.0", "https://example.com/v4.99.0")
	s.pass(next)
	require.Equal(t, []string{"Our server: Mattermost 12.3.0 is running", "Our server: Matty Plugin 4.99.0 is out"}, s.titles())
	require.Equal(t, "It was 12.2.1 before.", s.got[0]["message"])

	_, err := changeNtfyDoc(s.p, kvNtfyWatch, func(watched *ntfyWatched) bool {
		watched.Plugin = "4.0.0"
		return true
	})
	require.NoError(t, err)
	s.save(next, func(cfg *configuration) { cfg.NtfyStarts = true })
	next.ntfyStarted()
	s.pass(next)
	require.Equal(t, []string{"Our server: Matty Plugin " + runningVersion() + " is running", "Our server: Matty has started"}, s.titles()[2:])
	require.Contains(t, s.got[2]["message"], "It was 4.0.0 before. [What is new](https://github.com/")
}

func TestDeactivatedAccountsAreCountedNotNamed(t *testing.T) {
	_, any := ntfyInactiveNotice([]inactiveEntry{{Username: "zoe", Error: "no", again: true}})
	require.False(t, any)

	notice, any := ntfyInactiveNotice([]inactiveEntry{{Username: "zoe", Days: 30}, {Username: "yan", Days: 30}, {Username: "xi", Error: "zoe said no"}})
	require.True(t, any)
	require.Equal(t, "2 inactive accounts deactivated", notice.Title)
	require.Equal(t, "After 30 days without activity. 1 other could not be deactivated. Who, and how to let somebody back in: System Console > Plugins > Matty > Inactive accounts.", notice.Message)

	reset := func(names ...string) []inactiveEntry {
		var entries []inactiveEntry
		for _, name := range names {
			entries = append(entries, inactiveEntry{Username: name, Days: 30, PasswordOnly: true, deactivateDays: 60})
		}
		return entries
	}
	notice, any = ntfyInactiveNotice(append(reset("yan", "xi"), inactiveEntry{Username: "zoe", Days: 60}, inactiveEntry{Username: "wes", PasswordOnly: true, Error: "zoe said no"}))
	require.True(t, any)
	require.Equal(t, "1 inactive account deactivated", notice.Title)
	require.Equal(t, "After 60 days without activity. The passwords of 2 others were reset, after 30 days. The password of 1 other could not be reset. Who, and how to let somebody back in: System Console > Plugins > Matty > Inactive accounts.", notice.Message)

	notice, any = ntfyInactiveNotice(reset("yan"))
	require.True(t, any)
	require.Equal(t, "Password of 1 inactive account reset", notice.Title)
	require.Equal(t, "After 30 days without activity. An account nobody uses for 60 days is deactivated. Who, and how to let somebody back in: System Console > Plugins > Matty > Inactive accounts.", notice.Message)
	notice, _ = ntfyInactiveNotice([]inactiveEntry{{Username: "xi", PasswordOnly: true, Error: "zoe said no"}})
	require.Equal(t, "Password of 1 inactive account could not be reset", notice.Title)

	notice, _ = ntfyInactiveNotice([]inactiveEntry{{Username: "xi", Error: "zoe said no"}})
	require.Equal(t, "1 inactive account could not be deactivated", notice.Title)
	require.NotContains(t, notice.Message, "zoe")
}

// ---------------------------------------------------------------- the card

func (s *ntfyScene) ask(method, path, userID string, body any) (int, string) {
	raw, err := json.Marshal(body)
	require.NoError(s.t, err)
	r := httptest.NewRequest(method, "/api/v1/admin/ntfy"+path, bytes.NewReader(raw))
	w := httptest.NewRecorder()
	switch path {
	case "":
		s.p.handleNtfy(w, r, userID)
	case "/test":
		s.p.handleNtfyTest(w, r, userID)
	case "/send":
		s.p.handleNtfySend(w, r, userID)
	case "/retract":
		s.p.handleNtfyRetract(w, r, userID)
	}

	return w.Code, w.Body.String()
}

func TestOnlyASystemAdminMaySeeOrSend(t *testing.T) {
	s := newNtfyScene(t)
	for path, method := range map[string]string{"": http.MethodGet, "/test": http.MethodPost, "/send": http.MethodPost, "/retract": http.MethodPost} {
		code, body := s.ask(method, path, "uid-somebody", map[string]any{"title": "x"})
		require.Equal(t, http.StatusForbidden, code)
		require.Contains(t, body, ntfyAdminText)
		code, _ = s.ask(http.MethodPut, path, "uid-admin", nil)
		require.Equal(t, http.StatusMethodNotAllowed, code)
	}
	require.Zero(t, s.asked)
}

func TestTheCardSaysHowItStands(t *testing.T) {
	s := newNtfyScene(t)
	s.save(s.p, func(cfg *configuration) { cfg.NtfyServer = strings.Replace(s.origin.URL, "127.0.0.1", "10.0.0.7", 1) })
	code, body := s.ask(http.MethodGet, "", "uid-admin", nil)
	require.Equal(t, http.StatusOK, code)
	require.NotContains(t, body, ntfyTestToken)
	var status ntfyStatus
	require.NoError(t, json.Unmarshal([]byte(body), &status))
	require.Equal(t, ntfyStatus{
		On: true, Host: strings.TrimPrefix(s.cfg.NtfyServer, "http://"), Plain: true, SignIn: "token", Topic: "Server",
		Waiting: []ntfyWaiting{}, Log: []ntfyShown{}, Now: ntfyStart.UnixMilli(),
	}, status)

	for problem, change := range map[string]func(cfg *configuration){
		"Enter the address of the ntfy server.": func(cfg *configuration) { cfg.NtfyServer = "" },
		"Enter a topic.":                        func(cfg *configuration) { cfg.NtfyTopic = "" },
		"A topic has 1 to 64 letters, digits, dashes and underscores, and nothing else.": func(cfg *configuration) { cfg.NtfyTopic, cfg.NtfyAnnounceTopic = "a b", "all of us" },
		"The token file is not there.": func(cfg *configuration) { cfg.NtfyTokenFile = "/nonexistent/ntfy-token" },
	} {
		cfg := *s.cfg
		change(&cfg)
		s.p.setConfiguration(&cfg)
		_, body := s.ask(http.MethodGet, "", "uid-admin", nil)
		require.Contains(t, body, `"problem":"`+problem+`"`)
	}

	// With one of two topics wrong, the rest goes out.
	for field, change := range map[string]func(cfg *configuration){
		"announceProblem": func(cfg *configuration) { cfg.NtfyAnnounceTopic = "all of us" },
		"adminsProblem":   func(cfg *configuration) { cfg.NtfyTopic, cfg.NtfyAnnounceTopic = "", "Members" },
	} {
		cfg := *s.cfg
		change(&cfg)
		s.p.setConfiguration(&cfg)
		_, body := s.ask(http.MethodGet, "", "uid-admin", nil)
		require.Contains(t, body, `"`+field+`":"`)
		require.NotContains(t, body, `"problem":`)
	}
}

// tested asks for a test, with changes that are not saved, as an admin.
func (s *ntfyScene) tested(changes map[string]any) ntfyTested {
	s.t.Helper()
	code, body := s.ask(http.MethodPost, "/test", "uid-admin", map[string]any{"changes": changes})
	require.Equal(s.t, http.StatusOK, code, body)
	var tested ntfyTested
	require.NoError(s.t, json.Unmarshal([]byte(body), &tested))

	return tested
}

const (
	ntfyTakenOne = "ntfy has taken the test for Server. It should be on your phone now, if the ntfy app there follows that topic."
	ntfyTakenTwo = "ntfy has taken the test for Server and Members. It should be on your phone now, if the ntfy app there follows those topics."
	ntfyStranger = "ntfy does not know this access token, or user name and password."
)

func TestATestSaysWhichTopicIsNone(t *testing.T) {
	s := newNtfyScene(t)
	s.save(s.p, func(cfg *configuration) { cfg.NtfyAnnounceTopic = "all of us" })
	require.Equal(t, ntfyTested{
		Results: []ntfySent{{Topic: "Server"}, {Error: string(errNtfyAnnounceShape)}},
		Done:    ntfyTakenOne, Failed: string(errNtfyAnnounceShape),
	}, s.tested(nil))

	s.save(s.p, func(cfg *configuration) { cfg.NtfyTopic, cfg.NtfyAnnounceTopic = "", "" })
	require.Equal(t, ntfyTested{Results: []ntfySent{{Error: "Enter a topic."}}, Failed: "Enter a topic."}, s.tested(nil))
}

func TestATestGoesToBothTopics(t *testing.T) {
	s := newNtfyScene(t)
	require.Equal(t, ntfyTested{Results: []ntfySent{{Topic: "Server"}}, Done: ntfyTakenOne}, s.tested(nil))

	s.save(s.p, func(cfg *configuration) { cfg.NtfyAnnounceTopic = "Members" })
	require.Equal(t, ntfyTested{Results: []ntfySent{{Topic: "Server"}, {Topic: "Members"}}, Done: ntfyTakenTwo}, s.tested(nil))

	s.token = ntfyRotatedToken
	require.Equal(t, ntfyTested{
		Results: []ntfySent{{Topic: "Server", Error: ntfyStranger}, {Topic: "Members", Error: ntfyStranger}},
		Failed:  "Server and Members: " + ntfyStranger,
	}, s.tested(nil))
	require.Nil(t, s.box().Trouble, "nothing waits because of it")
}

func TestATestThatWorksSetsTheRestGoing(t *testing.T) {
	s := newNtfyScene(t)
	s.down()
	s.p.ntfySend(ntfyReport)
	s.pass(s.p)
	s.answer = nil
	s.tested(nil)
	s.pass(s.p)
	require.Equal(t, []string{"Our server: a test", "Our server: history cleanup"}, s.titles())
}

// What is on the page is tried before it is saved, and nothing of it is kept.
func TestATestTriesSettingsThatAreNotSaved(t *testing.T) {
	s := newNtfyScene(t)
	s.save(s.p, func(cfg *configuration) { cfg.NtfyServer, cfg.NtfyToken = "https://ntfy.invalid", ntfyRotatedToken })
	before := *s.p.getConfiguration()

	tested := s.tested(map[string]any{
		"NtfyServer": " " + s.origin.URL + "/ ", "NtfyAnnounceTopic": "Members", "NtfyToken": "Bearer " + ntfyTestToken, "NtfyUpdates": false, "BrandName": 7,
	})
	require.Equal(t, ntfyTested{
		Results: []ntfySent{{Topic: "Server"}, {Topic: "Members"}}, Done: ntfyTakenTwo + " Save to have notices go out this way.",
	}, tested)
	require.Equal(t, before, *s.p.getConfiguration())

	state := s.state()
	require.Len(t, state.Log, 2)
	require.Equal(t, strings.TrimPrefix(s.origin.URL, "http://"), state.Log[0].Server, "only that one can take it back")
	require.Contains(t, strings.Join(s.logged, "\n"), `"host" "`+state.Log[0].Server+`" "as_saved" false`)
	s.nothingSecretIsLogged()
}

func TestATestOfOtherSettingsSaysNothingOfTheSavedOnes(t *testing.T) {
	s := newNtfyScene(t)
	s.start(func(cfg *configuration) { cfg.NtfyToken = ntfyRotatedToken })
	s.p.ntfySend(ntfyReport)
	s.pass(s.p)
	before := s.box()
	require.NotNil(t, before.Trouble)
	require.NotEmpty(t, s.tested(map[string]any{"NtfyToken": ntfyTestToken}).Done)
	require.Equal(t, before, s.box(), "what waits still does")
	require.Len(t, s.state().Log, 1)
	require.Zero(t, s.state().SentAt, "or the card said that notices go out")
	s.token = ntfyRotatedToken
	require.NotEmpty(t, s.tested(nil).Done)
	require.NotZero(t, s.state().SentAt)
}

// A server that does not answer takes the client's whole time, and the browser
// or app that asked waits for about as long as two of those.
func TestATestToTwoTopicsWaitsOnce(t *testing.T) {
	s := newNtfyScene(t)
	var both sync.WaitGroup
	both.Add(2)
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		both.Done()
		both.Wait()
		_, _ = io.WriteString(w, `{"id":"abc","event":"message"}`)
	}))
	defer slow.Close()
	require.Equal(t, []ntfySent{{Topic: "Server"}, {Topic: "Members"}}, s.tested(map[string]any{"NtfyServer": slow.URL, "NtfyAnnounceTopic": "Members"}).Results)
}

func TestATestSaysThatHTTPIsPlain(t *testing.T) {
	s := newNtfyScene(t)
	s.tested(nil)
	require.NotContains(t, strings.Join(s.logged, "\n"), ntfyPlainWarning, "on the same machine")
	s.tested(map[string]any{"NtfyServer": "http://ntfy.invalid"})
	require.Contains(t, strings.Join(s.logged, "\n"), `LogWarn "`+ntfyPlainWarning+`" "host" "ntfy.invalid"`)

	cfg := *s.cfg
	cfg.NtfyServer = "http://10.0.0.7:8080"
	tested := ntfyTested{Results: []ntfySent{{Topic: "Server"}}}
	tested.inWords(&cfg, &cfg)
	require.Equal(t, ntfyTakenOne+" The address is http://, so the access token and the notices travel unencrypted to 10.0.0.7:8080.", tested.Done)
}

func TestATestWorksWhileNtfyIsOff(t *testing.T) {
	s := newNtfyScene(t)
	s.save(s.p, func(cfg *configuration) { cfg.EnableNtfy = false })
	require.Equal(t, ntfyTakenOne+" Nothing else goes out until Send notices to ntfy is on and saved.", s.tested(nil).Done)
	require.Equal(t, ntfyTakenOne+" Save to have notices go out this way.", s.tested(map[string]any{"EnableNtfy": true}).Done)
	require.Zero(t, s.state().SentAt)
	s.save(s.p, func(cfg *configuration) { cfg.EnableNtfy = true })
	require.Equal(t, ntfyTakenOne, s.tested(map[string]any{"EnableNtfy": false}).Done)
}

// The secret as a browser has it is the saved one, and "" is none.
func TestATestWithTheSavedToken(t *testing.T) {
	s := newNtfyScene(t)
	require.NotEmpty(t, s.tested(map[string]any{"NtfyToken": redactedSetting, "NtfyTopic": "Server"}).Done)
	require.Equal(t, "Server: "+ntfyStranger, s.tested(map[string]any{"NtfyToken": ""}).Failed)
}

func TestATestSaysWhereARefusedTokenCameFrom(t *testing.T) {
	s := newNtfyScene(t)
	path := filepath.Join(t.TempDir(), "ntfy-token")
	require.NoError(t, os.WriteFile(path, []byte(ntfyRotatedToken), 0o600))
	from := " The access token came from the file " + path
	require.Equal(t, "Server: "+ntfyStranger+from+", and the one entered was not used.", s.tested(map[string]any{"NtfyTokenFile": path}).Failed)
	require.Equal(t, "Server: "+ntfyStranger+from+".", s.tested(map[string]any{"NtfyTokenFile": path, "NtfyToken": ""}).Failed)

	s.token = ntfyRotatedToken
	require.Equal(t, ntfyTakenOne+" Save to have notices go out this way."+from+", and the one entered was not used.",
		s.tested(map[string]any{"NtfyTokenFile": path, "NtfyToken": "tk_wrong"}).Done, "or a wrong one would pass for tried")
	require.NotContains(t, s.tested(map[string]any{"NtfyTokenFile": path, "NtfyToken": ""}).Done, path)
	require.NotContains(t, s.tested(map[string]any{"NtfyTokenFile": path, "NtfyToken": "", "NtfyUsername": "matty"}).Done, path, "no token is entered")

	s.answer = func(w http.ResponseWriter, _ *http.Request) bool {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, "<h1>Forbidden</h1>")
		return true
	}
	require.NotContains(t, s.tested(map[string]any{"NtfyTokenFile": path, "NtfyToken": ""}).Failed, path, "a proxy in front knows nothing of tokens")
	s.down()
	require.NotContains(t, s.tested(map[string]any{"NtfyTokenFile": path}).Failed, path, "the token is not what is wrong")
}

func TestATestEndsWhatNtfySays(t *testing.T) {
	tested := ntfyTested{Results: []ntfySent{{Topic: "docs", Error: "ntfy refused it: topic name is not allowed"}, {Topic: "Members", Error: ntfyStranger}}}
	tested.inWords(&configuration{}, &configuration{})
	require.Equal(t, "docs: ntfy refused it: topic name is not allowed. Members: "+ntfyStranger, tested.Failed)
}

// What a client that draws the settings form reads: here one topic takes the
// test, and the other does not.
func TestContractNtfyTest(t *testing.T) {
	s := newNtfyScene(t)
	s.save(s.p, func(cfg *configuration) { cfg.NtfyAnnounceTopic = "Members" })
	s.answer = func(w http.ResponseWriter, r *http.Request) bool {
		raw, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(raw))
		members := bytes.Contains(raw, []byte(`"Members"`))
		if members {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"code":40301,"http":403,"error":"forbidden"}`)
		}
		return members
	}
	code, body := s.ask(http.MethodPost, "/test", "uid-admin", map[string]any{"changes": map[string]any{"NtfyUsername": ""}})
	require.Equal(t, http.StatusOK, code)
	contractFixture(t, "admin-ntfy-test.json", []byte(body))
}

func TestATestThatCannotGoOut(t *testing.T) {
	s := newNtfyScene(t)
	for words, changes := range map[string]any{
		"Enter the address of the ntfy server.": map[string]any{"NtfyServer": ""},
		"The token file is not there.":          map[string]any{"NtfyTokenFile": "/nonexistent/ntfy-token"},
	} {
		code, body := s.ask(http.MethodPost, "/test", "uid-admin", map[string]any{"changes": changes})
		require.Equal(t, http.StatusConflict, code)
		require.Contains(t, body, words)
	}
	for _, changes := range []any{map[string]any{"NtfyServer": 7}, "all of them", []string{"NtfyServer"}} {
		code, body := s.ask(http.MethodPost, "/test", "uid-admin", map[string]any{"changes": changes})
		require.Equal(t, http.StatusBadRequest, code)
		require.Contains(t, body, ntfyBadRequest)
	}
	require.Zero(t, s.asked)

	// As the card of 4.12.0 asks, with nothing at all.
	w := httptest.NewRecorder()
	s.p.handleNtfyTest(w, httptest.NewRequest(http.MethodPost, "/api/v1/admin/ntfy/test", nil), "uid-admin")
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, 1, s.asked)
}

func TestAnAdminWritesANotice(t *testing.T) {
	s := newNtfyScene(t)
	at := ntfyStart.Add(time.Hour)
	code, body := s.ask(http.MethodPost, "/send", "uid-admin", map[string]any{
		"title": " Maintenance\n tonight ", "message": "Back **soon**.", "priority": 5, "tags": []string{"tools", " ", "server"},
		"click": "https://status.example.com", "icon": "https://example.com/i.png", "attach": "https://example.com/a.pdf", "filename": "plan.pdf",
		"actions": []map[string]any{
			{"action": "view", "label": "Status", "url": "https://status.example.com", "body": "left out"},
			{"action": "http", "label": "Postpone", "url": "http://10.0.0.7/x", "method": "PUT", "headers": map[string]string{"X-Key": "1"}, "body": "b", "clear": true},
			{"action": "copy", "label": "Code", "value": "1234"},
		},
		"email": "ann@example.com", "call": "+15551234567", "id": "abcdefghijklmnopqrstuvwxyz",
	})
	require.Equal(t, http.StatusOK, code, body)
	const id = "abcdefghijklmnopqrstuvwxyz"
	require.Equal(t, map[string]any{
		"topic": "Server", "title": "Maintenance tonight", "message": "Back **soon**.", "markdown": true, "priority": 5.0,
		"tags": []any{"tools", "server"}, "click": "https://status.example.com", "icon": "https://example.com/i.png",
		"attach": "https://example.com/a.pdf", "filename": "plan.pdf", "email": "ann@example.com", "call": "+15551234567",
		"sequence_id": id,
		"actions": []any{
			map[string]any{"action": "view", "label": "Status", "url": "https://status.example.com"},
			map[string]any{"action": "http", "label": "Postpone", "url": "http://10.0.0.7/x", "method": "PUT", "headers": map[string]any{"X-Key": "1"}, "body": "b", "clear": true},
			map[string]any{"action": "copy", "label": "Code", "value": "1234"},
		},
	}, s.got[0])

	_, body = s.ask(http.MethodGet, "", "uid-admin", nil)
	require.Contains(t, body, `"byName":"ann"`)

	code, body = s.ask(http.MethodPost, "/send", "uid-admin", map[string]any{"title": "Tonight", "at": at.UnixMilli(), "id": "../../else"})
	require.Equal(t, http.StatusOK, code, body)
	require.Equal(t, "1798470300", s.got[1]["delay"])
	require.Len(t, s.got[1]["sequence_id"], 26, "one of its own for an ID that is none")
	_, body = s.ask(http.MethodGet, "", "uid-admin", nil)
	require.Contains(t, body, `"due":1798470300000`)

	code, body = s.ask(http.MethodPost, "/retract", "uid-admin", map[string]any{"id": id})
	require.Equal(t, http.StatusOK, code, body)
	require.Equal(t, []string{"/Server/" + id}, s.taken)
	require.Equal(t, ntfyStart.UnixMilli(), s.state().Log[1].Back)

	code, body = s.ask(http.MethodPost, "/retract", "uid-admin", map[string]any{"id": "another"})
	require.Equal(t, http.StatusNotFound, code)
	require.Contains(t, body, ntfyGoneText)
	require.NotContains(t, strings.Join(s.logged, "\n"), `"Server"`, "a topic's name may be all that keeps others out")
}

func TestOnlyTheServerThatTookANoticeTakesItBack(t *testing.T) {
	s := newNtfyScene(t)
	_, body := s.ask(http.MethodPost, "/send", "uid-admin", map[string]any{"title": "x"})
	id := s.state().Log[0].ID
	require.Contains(t, body, id)

	first := s.cfg.NtfyServer
	s.save(s.p, func(cfg *configuration) { cfg.NtfyServer = strings.Replace(first, "127.0.0.1", "localhost", 1) })
	code, body := s.ask(http.MethodPost, "/retract", "uid-admin", map[string]any{"id": id})
	require.Equal(t, http.StatusConflict, code)
	require.Contains(t, body, ntfyElsewhereText)
	require.Empty(t, s.taken)
	require.Zero(t, s.state().Log[0].Back)

	s.save(s.p, func(cfg *configuration) { cfg.NtfyServer = first })
	code, _ = s.ask(http.MethodPost, "/retract", "uid-admin", map[string]any{"id": id})
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, []string{"/Server/" + id}, s.taken)
}

// An announcement that is sent again keeps its ID, whatever was saved since.
func TestOneIDInTwoPlacesIsTakenBackInOne(t *testing.T) {
	const id = "abcdefghijklmnopqrstuvwxyz"
	s := newNtfyScene(t)
	send := func(topic string) {
		code, body := s.ask(http.MethodPost, "/send", "uid-admin", map[string]any{"title": "x", "topic": topic, "id": id})
		require.Equal(t, http.StatusOK, code, body)
	}
	takeBack := func(topic string) {
		code, body := s.ask(http.MethodPost, "/retract", "uid-admin", map[string]any{"id": id, "topic": topic})
		require.Equal(t, http.StatusOK, code, body)
	}
	backs := func() []bool {
		backs := []bool{}
		for _, line := range s.state().Log {
			backs = append(backs, line.Back != 0)
		}
		return backs
	}

	send("Server")
	first := s.cfg.NtfyServer
	s.save(s.p, func(cfg *configuration) { cfg.NtfyServer = strings.Replace(first, "127.0.0.1", "localhost", 1) })
	send("Server")
	send("Members")
	require.Len(t, s.state().Log, 3)

	takeBack("Server")
	require.Equal(t, []string{"/Server/" + id}, s.taken)
	require.Equal(t, []bool{false, true, false}, backs(), "neither the other topic's nor the other server's")
	takeBack("")
	require.Equal(t, []string{"/Server/" + id, "/Members/" + id}, s.taken)
	require.Equal(t, []bool{true, true, false}, backs())

	s.save(s.p, func(cfg *configuration) { cfg.NtfyServer = first })
	takeBack("Server")
	require.Equal(t, []bool{true, true, true}, backs(), "the first server still can")
}

// The answer to a notice may be lost on the way.
func TestALostAnswerIsSaidToBeOne(t *testing.T) {
	s := newNtfyScene(t)
	s.answer = func(w http.ResponseWriter, r *http.Request) bool {
		_, _ = io.ReadAll(r.Body)
		connection, _, _ := w.(http.Hijacker).Hijack()
		_ = connection.Close()
		return true
	}
	code, body := s.ask(http.MethodPost, "/send", "uid-admin", map[string]any{"title": "x"})
	require.Equal(t, http.StatusConflict, code)
	require.Contains(t, body, "The ntfy server could not be reached. "+ntfyPerhapsText)
}

func TestANoticeThatFailsIsNotKept(t *testing.T) {
	s := newNtfyScene(t)
	s.down()
	code, body := s.ask(http.MethodPost, "/send", "uid-admin", map[string]any{"title": "x", "topic": "Other"})
	require.Equal(t, http.StatusConflict, code)
	require.Contains(t, body, "The ntfy server answered with an error (502).")
	require.Empty(t, s.kv, "the admin is there to try again")
}

func TestWhatAnAdminMayNotWrite(t *testing.T) {
	button := func(button map[string]any) map[string]any {
		return map[string]any{"title": "x", "actions": []any{button}}
	}
	for name, test := range map[string]struct {
		body map[string]any
		want string
	}{
		"nothing":             {map[string]any{"priority": 3}, ntfyEmptyText},
		"another topic":       {map[string]any{"title": "x", "topic": "a/b"}, string(errNtfyTopicShape)},
		"a priority":          {map[string]any{"title": "x", "priority": 6}, ntfyBadRequest},
		"too long":            {map[string]any{"message": strings.Repeat("ä", 2001)}, ntfyLongText},
		"too long as JSON":    {map[string]any{"message": strings.Repeat("\"", 4000), "title": "x"}, ntfyAllLongText},
		"a comma":             {map[string]any{"title": "x", "tags": []string{"a,b"}}, ntfyTagsText},
		"many tags":           {map[string]any{"title": "x", "tags": strings.Split("abcdefghijk", "")}, ntfyTagsText},
		"a script":            {map[string]any{"title": "x", "click": "JavaScript:alert(1)"}, ntfyClickText},
		"no address":          {map[string]any{"title": "x", "click": "example.com"}, ntfyClickText},
		"an icon on disk":     {map[string]any{"title": "x", "icon": "file:///etc/passwd"}, ntfyPictureText},
		"a file with a login": {map[string]any{"title": "x", "attach": "https://a:b@example.com/x"}, ntfyPictureText},
		"a name of nothing":   {map[string]any{"title": "x", "filename": "a.txt"}, ntfyNameText},
		"too soon":            {map[string]any{"title": "x", "at": ntfyStart.Add(9 * time.Second).UnixMilli()}, ntfyWhenText},
		"too late":            {map[string]any{"title": "x", "at": ntfyStart.Add(73 * time.Hour).UnixMilli()}, ntfyWhenText},
		"a time and an email": {map[string]any{"title": "x", "at": ntfyStart.Add(time.Hour).UnixMilli(), "email": "ann@example.com"}, ntfyLaterText},
		"a time and a call":   {map[string]any{"title": "x", "at": ntfyStart.Add(time.Hour).UnixMilli(), "call": "+15551234567"}, ntfyLaterText},
		"a time, not kept":    {map[string]any{"title": "x", "at": ntfyStart.Add(time.Hour).UnixMilli(), "notKept": true}, ntfyLaterText},
		"an email":            {map[string]any{"title": "x", "email": "Ann <ann@example.com>"}, ntfyEmailText},
		"a call":              {map[string]any{"title": "x", "call": "yes"}, ntfyCallText},
		"four buttons": {map[string]any{"title": "x", "actions": []any{
			map[string]any{"action": "copy", "label": "a", "value": "a"}, map[string]any{"action": "copy", "label": "a", "value": "a"},
			map[string]any{"action": "copy", "label": "a", "value": "a"}, map[string]any{"action": "copy", "label": "a", "value": "a"},
		}}, ntfyButtonsText},
		"no label":         {button(map[string]any{"action": "view", "url": "https://example.com"}), ntfyLabelText},
		"half an address":  {button(map[string]any{"action": "view", "label": "a", "url": "example.com"}), ntfyOpensText},
		"no value":         {button(map[string]any{"action": "copy", "label": "a"}), ntfyCopiesText},
		"another kind":     {button(map[string]any{"action": "broadcast", "label": "a"}), ntfyBadRequest},
		"a method":         {button(map[string]any{"action": "http", "label": "a", "url": "https://example.com", "method": "CONNECT"}), ntfyBadRequest},
		"a login":          {button(map[string]any{"action": "http", "label": "a", "url": "https://a:b@example.com"}), ntfyAsksText},
		"a long body":      {button(map[string]any{"action": "http", "label": "a", "url": "https://example.com", "body": strings.Repeat("b", 1001)}), ntfyBodyText},
		"a header":         {button(map[string]any{"action": "http", "label": "a", "url": "https://example.com", "headers": map[string]string{"A": "b\r\nC: d"}}), ntfyHeadersText},
		"a header's name":  {button(map[string]any{"action": "http", "label": "a", "url": "https://example.com", "headers": map[string]string{"A b": "c"}}), ntfyHeadersText},
		"much in a button": {map[string]any{"message": strings.Repeat("a", 3000), "click": "https://example.com/" + strings.Repeat("a", 1900), "icon": "https://example.com/" + strings.Repeat("a", 1900), "attach": "https://example.com/" + strings.Repeat("a", 1900)}, ntfyAllLongText},
	} {
		t.Run(name, func(t *testing.T) {
			s := newNtfyScene(t)
			code, body := s.ask(http.MethodPost, "/send", "uid-admin", test.body)
			require.Equal(t, http.StatusBadRequest, code, body)
			var refusal errorResponse
			require.NoError(t, json.Unmarshal([]byte(body), &refusal))
			require.Equal(t, test.want, refusal.Error)
			require.Zero(t, s.asked)
		})
	}
	_, problem := ntfyButton(ntfy.Action{Action: "http", Label: "a", URL: "https://example.com", Headers: map[string]string{"X_Key": "a  b"}})
	require.Empty(t, problem)
	for _, opens := range []string{"https://example.com", "mailto:ann@example.com", "geo:47.1,8.2", "ntfy://ntfy.sh/Server", "TEL:+1555"} {
		require.True(t, ntfyOpens(opens), opens)
	}
}

func TestEveryKindOfNoticeHasASwitchThatWorks(t *testing.T) {
	cfg := &configuration{EnableNtfy: true}
	for kind := range ntfyKinds {
		require.Equal(t, kind == ntfyKindAnnouncement, cfg.ntfyTells(kind), kind)
	}
	cfg.NtfyUpdates, cfg.NtfyTrouble, cfg.NtfyCleanup, cfg.NtfyInactive, cfg.NtfyStarts = true, true, true, true, true
	for kind := range ntfyKinds {
		require.True(t, cfg.ntfyTells(kind), kind)
	}
	cfg.EnableNtfy = false
	for kind := range ntfyKinds {
		require.False(t, cfg.ntfyTells(kind), kind)
	}
}

func TestATapOnANoticeOpensASectionThereIs(t *testing.T) {
	raw, err := os.ReadFile("../plugin.json")
	require.NoError(t, err)
	for kind, its := range ntfyKinds {
		if its.section != "" {
			require.Regexp(t, `"key": "`+its.section+`",\s+"title": `, string(raw), kind)
		}
	}
	report := cleanupNotice([]purgeRecord{{}}, nil, keptPicturesDropped{}, nil)
	require.Regexp(t, `"key": "`+report.Section+`",\s+"title": `, string(raw))
	require.Empty(t, cleanupNotice(nil, []historyRunRecord{{}}, keptPicturesDropped{}, nil).Section, "the kind's own")
}

// ---------------------------------------------------------------- announcements

func TestAnAnnouncementMarkedForItGoesToNtfyOnce(t *testing.T) {
	w := newAnnounceWorld()
	p := w.node(t, true)
	cfg := *p.getConfiguration()
	cfg.EnableNtfy = true
	p.setConfiguration(&cfg)
	now := func(id string) {
		recorder := announceCall(t, p.handleAnnouncementNow, http.MethodPost, "/api/v1/admin/announcements/now", announceAdmin, map[string]string{"id": id})
		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	}
	waiting := func() []ntfyItem {
		box, err := readNtfyDoc[ntfyOutbox](p, kvNtfyOutbox)
		require.NoError(t, err)
		return box.Items
	}

	notice := mollyNotice()
	notice.Channels = []string{announceTown, announceNews}
	notice.Notify = announceNotifyChannel
	notice.Message = "The **server** moves tonight."
	notice.Card = announceCard{Title: "Moving", Text: "Back by noon.", Fields: []announceField{{Title: "When", Value: "22:00"}}, Image: "https://example.com/a.png"}
	saved := saveAnnouncement(t, p, http.MethodPost, notice, false).Announcement.announcement
	now(saved.ID)
	require.Empty(t, waiting(), "only one that is marked")

	yes, no := true, false
	saved.Ntfy = &yes
	saved = saveAnnouncement(t, p, http.MethodPut, saved, false).Announcement.announcement
	require.True(t, *saved.Ntfy)
	now(saved.ID)
	require.Len(t, waiting(), 1, "once, not for each channel")
	require.Equal(t, announceSiteURL+"/town/pl/"+w.copiesIn(announceTown)[1].Id, waiting()[0].Click)

	require.Nil(t, p.API.KVSet(kvNtfyOutbox, []byte("{}")))
	w.channels[announceTown].DeleteAt = 1
	now(saved.ID)
	w.channels[announceTown].DeleteAt = 0
	require.Len(t, waiting(), 1)
	item := waiting()[0]
	require.Equal(t, "Moving", item.Title)
	require.Equal(t, "The **server** moves tonight.\n\nBack by noon.\n\n**When**\n22:00", item.Message, "and no @channel")
	require.Equal(t, announceSiteURL+"/town/pl/"+w.copiesIn(announceNews)[2].Id, item.Click, "the first that was posted")
	require.Equal(t, "https://example.com/a.png", item.Attach)

	// A field may have no name, and a card nothing but who it is from.
	require.Nil(t, p.API.KVSet(kvNtfyOutbox, []byte("{}")))
	whole := saved.Card
	saved.Card = announceCard{Fields: []announceField{{Value: "22:00"}}}
	saved = saveAnnouncement(t, p, http.MethodPut, saved, false).Announcement.announcement
	now(saved.ID)
	require.Equal(t, "The **server** moves tonight.\n\n22:00", waiting()[0].Message)
	words := saved.Message
	saved.Message, saved.Card = "", announceCard{AuthorName: "Molly"}
	saved = saveAnnouncement(t, p, http.MethodPut, saved, false).Announcement.announcement
	now(saved.ID)
	require.Equal(t, "Molly", waiting()[1].Message)
	saved.Message, saved.Card = words, whole
	saved = saveAnnouncement(t, p, http.MethodPut, saved, false).Announcement.announcement
	require.Nil(t, p.API.KVSet(kvNtfyOutbox, []byte(`{"items":[{"id":"x","kind":"announcement","at":1}]}`)))

	// An editor from before says nothing of it, and one that knows can take
	// the mark away.
	saved.Ntfy = nil
	saved = saveAnnouncement(t, p, http.MethodPut, saved, false).Announcement.announcement
	require.True(t, *saved.Ntfy)
	saved.Ntfy = &no
	saved = saveAnnouncement(t, p, http.MethodPut, saved, false).Announcement.announcement
	require.Nil(t, saved.Ntfy)

	// Nothing goes out when no copy was posted.
	saved.Ntfy, saved.Channels = &yes, []string{announceTown}
	saved = saveAnnouncement(t, p, http.MethodPut, saved, false).Announcement.announcement
	w.channels[announceTown].DeleteAt = 1
	now(saved.ID)
	require.Len(t, waiting(), 1)
}
