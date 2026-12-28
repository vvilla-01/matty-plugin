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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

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
	for _, level := range []string{"LogInfo", "LogWarn", "LogError"} {
		for pairs := range 7 {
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

func (s *ntfyScene) pass(p *Plugin) { p.ntfyPass(context.Background()) }

func (s *ntfyScene) titles() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	titles := []string{}
	for _, message := range s.got {
		title, _ := message["title"].(string)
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

func (s *ntfyScene) nothingSecretIsLogged() {
	s.t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, line := range s.logged {
		for _, secret := range []string{ntfyTestToken, ntfyRotatedToken, "deleted 12"} {
			require.NotContains(s.t, line, secret)
		}
	}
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
		"click": "https://chat.example.com/admin_console/plugins/plugin_ceo.villa.matty",
	}, s.got[0])
	require.Empty(t, s.box().Items)
	require.Equal(t, ntfyState{SentAt: ntfyStart.UnixMilli(), Log: []ntfyLine{{
		ID: id.(string), Kind: "cleanup", Topic: "Server", Title: "Our server: history cleanup", Priority: 2, At: ntfyStart.UnixMilli(),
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
	require.Equal(t, "The ntfy server answered with an error (502).", s.state().Trouble.Words)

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
	require.Equal(t, []string{"Our server: history cleanup", "Our server: second"}, s.titles())
	require.Equal(t, "deleted 12 messages\n\n_Written at 14:05 UTC on 28 December. It could not be sent sooner._", s.got[0]["message"])
	require.Nil(t, s.state().Trouble)
	require.Equal(t, ntfyOutbox{Tried: s.box().Tried}, s.box())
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
	require.Nil(t, s.state().Trouble)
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
	require.Nil(t, s.state().Trouble, "stopping is not ntfy's trouble")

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
	require.Equal(t, "ntfy does not know this access token, or user name and password.", s.state().Trouble.Words)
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
	require.Equal(t, "The token file is not there.", s.state().Trouble.Words)
	s.nothingSecretIsLogged()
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

func TestSwitchedOffWhatWaitsIsThrownAway(t *testing.T) {
	s := newNtfyScene(t)
	s.down()
	s.p.ntfySend(ntfyReport)
	s.pass(s.p)
	s.save(s.p, func(cfg *configuration) { cfg.EnableNtfy = false })
	require.Eventually(t, func() bool { return len(s.box().Items) == 0 && s.state().Trouble == nil }, 5*time.Second, time.Millisecond)

	s.answer = nil
	s.pass(s.p)
	require.Equal(t, 1, s.asked)
}

func TestOneTopicRefusedDoesNotHoldUpTheOther(t *testing.T) {
	s := newNtfyScene(t)
	s.save(s.p, func(cfg *configuration) { cfg.NtfyAnnounceTopic = "Members" })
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

	s.answer = nil
	s.later(time.Minute)
	s.pass(s.p)
	require.Equal(t, "for everybody", s.titles()[1], "an announcement keeps its own title")
	require.Equal(t, "Members", s.got[1]["topic"])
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

func TestTwoServersTellOfTroubleOnce(t *testing.T) {
	s := newNtfyScene(t)
	s.kv[kvNtfyWatch] = []byte(`{"troubles":{"voice":{"since":1,"seen":0,"server":"another"}}}`)
	s.save(s.p, func(cfg *configuration) { cfg.EnableVoice, cfg.MumbleServer = true, "voice.example.com" })

	seen := func(at time.Time) {
		_, err := changeNtfyDoc(s.p, kvNtfyWatch, func(watched *ntfyWatched) bool {
			watched.Troubles["voice"] = ntfyOpenTrouble{Since: 1, Seen: at.UnixMilli(), Server: "another"}
			return true
		})
		require.NoError(t, err)
	}
	seen(ntfyStart)
	s.minutes(s.p, 29)
	require.Empty(t, s.titles(), "the other server told of it, and still sees it")
	s.minutes(s.p, 3)
	require.Len(t, s.titles(), 1, "until that one is gone")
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
		"A topic has 1 to 64 letters, digits, dashes and underscores, and nothing else.": func(cfg *configuration) { cfg.NtfyAnnounceTopic = "all of us" },
		"The token file is not there.": func(cfg *configuration) { cfg.NtfyTokenFile = "/nonexistent/ntfy-token" },
	} {
		cfg := *s.cfg
		change(&cfg)
		s.p.setConfiguration(&cfg)
		_, body := s.ask(http.MethodGet, "", "uid-admin", nil)
		require.Contains(t, body, `"problem":"`+problem+`"`)
	}
}

func TestATestGoesToBothTopics(t *testing.T) {
	s := newNtfyScene(t)
	code, body := s.ask(http.MethodPost, "/test", "uid-admin", nil)
	require.Equal(t, http.StatusOK, code)
	require.JSONEq(t, `{"results":[{"topic":"Server"}]}`, body)

	s.save(s.p, func(cfg *configuration) { cfg.NtfyAnnounceTopic = "Members" })
	s.token = ntfyRotatedToken
	_, body = s.ask(http.MethodPost, "/test", "uid-admin", nil)
	const unknown = "ntfy does not know this access token, or user name and password."
	require.JSONEq(t, `{"results":[{"topic":"Server","error":"`+unknown+`"},{"topic":"Members","error":"`+unknown+`"}]}`, body)
	require.Nil(t, s.state().Trouble, "nothing waits because of it")

	s.save(s.p, func(cfg *configuration) { cfg.EnableNtfy = false })
	asked := s.asked
	code, body = s.ask(http.MethodPost, "/test", "uid-admin", nil)
	require.Equal(t, http.StatusConflict, code)
	require.Contains(t, body, "ntfy is off.")
	require.Equal(t, asked, s.asked)
}

func TestATestThatWorksSetsTheRestGoing(t *testing.T) {
	s := newNtfyScene(t)
	s.down()
	s.p.ntfySend(ntfyReport)
	s.pass(s.p)
	s.answer = nil
	s.ask(http.MethodPost, "/test", "uid-admin", nil)
	s.pass(s.p)
	require.Equal(t, []string{"Our server: a test", "Our server: history cleanup"}, s.titles())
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
		"at": at.UnixMilli(), "email": "ann@example.com", "call": "+15551234567",
	})
	require.Equal(t, http.StatusOK, code, body)
	id := s.got[0]["sequence_id"].(string)
	require.Equal(t, map[string]any{
		"topic": "Server", "title": "Maintenance tonight", "message": "Back **soon**.", "markdown": true, "priority": 5.0,
		"tags": []any{"tools", "server"}, "click": "https://status.example.com", "icon": "https://example.com/i.png",
		"attach": "https://example.com/a.pdf", "filename": "plan.pdf", "delay": "1798470300", "email": "ann@example.com", "call": "+15551234567",
		"sequence_id": id,
		"actions": []any{
			map[string]any{"action": "view", "label": "Status", "url": "https://status.example.com"},
			map[string]any{"action": "http", "label": "Postpone", "url": "http://10.0.0.7/x", "method": "PUT", "headers": map[string]any{"X-Key": "1"}, "body": "b", "clear": true},
			map[string]any{"action": "copy", "label": "Code", "value": "1234"},
		},
	}, s.got[0])

	_, body = s.ask(http.MethodGet, "", "uid-admin", nil)
	require.Contains(t, body, `"byName":"ann"`)
	require.Contains(t, body, `"due":1798470300000`)

	code, body = s.ask(http.MethodPost, "/retract", "uid-admin", map[string]any{"id": id})
	require.Equal(t, http.StatusOK, code, body)
	require.Equal(t, []string{"/Server/" + id}, s.taken)
	require.Equal(t, ntfyStart.UnixMilli(), s.state().Log[0].Back)

	code, body = s.ask(http.MethodPost, "/retract", "uid-admin", map[string]any{"id": "another"})
	require.Equal(t, http.StatusNotFound, code)
	require.Contains(t, body, ntfyGoneText)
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
		"too long as JSON":    {map[string]any{"message": strings.Repeat("\"", 4000), "title": "x"}, ntfyLongText},
		"a comma":             {map[string]any{"title": "x", "tags": []string{"a,b"}}, ntfyTagsText},
		"many tags":           {map[string]any{"title": "x", "tags": strings.Split("abcdefghijk", "")}, ntfyTagsText},
		"a script":            {map[string]any{"title": "x", "click": "JavaScript:alert(1)"}, ntfyClickText},
		"no address":          {map[string]any{"title": "x", "click": "example.com"}, ntfyClickText},
		"an icon on disk":     {map[string]any{"title": "x", "icon": "file:///etc/passwd"}, ntfyPictureText},
		"a file with a login": {map[string]any{"title": "x", "attach": "https://a:b@example.com/x"}, ntfyPictureText},
		"a name of nothing":   {map[string]any{"title": "x", "filename": "a.txt"}, ntfyNameText},
		"too soon":            {map[string]any{"title": "x", "at": ntfyStart.Add(9 * time.Second).UnixMilli()}, ntfyWhenText},
		"too late":            {map[string]any{"title": "x", "at": ntfyStart.Add(73 * time.Hour).UnixMilli()}, ntfyWhenText},
		"an email":            {map[string]any{"title": "x", "email": "Ann <ann@example.com>"}, ntfyEmailText},
		"a call":              {map[string]any{"title": "x", "call": "yes"}, ntfyCallText},
		"four buttons": {map[string]any{"title": "x", "actions": []any{
			map[string]any{"action": "copy", "label": "a", "value": "a"}, map[string]any{"action": "copy", "label": "a", "value": "a"},
			map[string]any{"action": "copy", "label": "a", "value": "a"}, map[string]any{"action": "copy", "label": "a", "value": "a"},
		}}, ntfyButtonText},
		"no label":     {button(map[string]any{"action": "view", "url": "https://example.com"}), ntfyButtonText},
		"no value":     {button(map[string]any{"action": "copy", "label": "a"}), ntfyButtonText},
		"another kind": {button(map[string]any{"action": "broadcast", "label": "a"}), ntfyButtonText},
		"a method":     {button(map[string]any{"action": "http", "label": "a", "url": "https://example.com", "method": "CONNECT"}), ntfyButtonText},
		"a header":     {button(map[string]any{"action": "http", "label": "a", "url": "https://example.com", "headers": map[string]string{"A": "b\r\nC: d"}}), ntfyButtonText},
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
	require.Equal(t, announceSiteURL+"/_redirect/pl/"+w.copiesIn(announceTown)[1].Id, waiting()[0].Click)

	require.Nil(t, p.API.KVSet(kvNtfyOutbox, []byte("{}")))
	w.channels[announceTown].DeleteAt = 1
	now(saved.ID)
	w.channels[announceTown].DeleteAt = 0
	require.Len(t, waiting(), 1)
	item := waiting()[0]
	require.Equal(t, "Moving", item.Title)
	require.Equal(t, "The **server** moves tonight.\n\nBack by noon.\n\n**When**\n22:00", item.Message, "and no @channel")
	require.Equal(t, announceSiteURL+"/_redirect/pl/"+w.copiesIn(announceNews)[2].Id, item.Click, "the first that was posted")
	require.Equal(t, "https://example.com/a.png", item.Attach)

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
