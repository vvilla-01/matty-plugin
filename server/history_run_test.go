package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/mattermost/mattermost/server/public/pluginapi/cluster"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

const historyAdmin = "uid-victor"

// historyScene is a plugin over an in-memory store and a fake post table,
// on a clock the test moves, with Mattermost's file storage in a temporary
// directory.
type historyScene struct {
	t      *testing.T
	p      *Plugin
	api    *plugintest.API
	kv     map[string][]byte
	faults *kvFaults
	table  *fakeHistoryTable
	root   string

	mu       sync.Mutex
	clock    time.Time
	database string
	driver   string
	told     []string
	audits   []*model.AuditRecord
}

// The scene's days: the posts are written around 2026-12-01, and the clock
// starts on 2026-12-21 at noon, UTC.
var historyStart = time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

// historyYesterday is a post of yesterday's in every scene's table.
const historyYesterday = "yesterday-elsewhere"

func daysBefore(days int) int64 {
	return historyStart.AddDate(0, 0, -days).UnixMilli()
}

func newHistoryScene(t *testing.T, table *fakeHistoryTable) *historyScene {
	t.Helper()

	return newHistorySceneOn(t, table, map[string][]byte{}, t.TempDir())
}

func newHistorySceneOn(t *testing.T, table *fakeHistoryTable, kv map[string][]byte, root string) *historyScene {
	t.Helper()

	return newHistorySceneShared(t, table, kv, &kvFaults{readFails: map[string]bool{}, writeFails: map[string]bool{}, writes: map[string]int{}}, root)
}

// newHistorySceneShared is a node over a store another node shares, under
// the same lock, as two nodes share Mattermost's.
func newHistorySceneShared(t *testing.T, table *fakeHistoryTable, kv map[string][]byte, faults *kvFaults, root string) *historyScene {
	t.Helper()

	p, _, faults := kvBackedPluginWithFaultsOn(kv, faults)
	api, ok := p.API.(*plugintest.API)
	require.True(t, ok)

	s := &historyScene{t: t, p: p, api: api, kv: kv, faults: faults, table: table, root: root, clock: historyStart, database: "postgres", driver: model.ImageDriverLocal}

	// Somebody posted yesterday, in a channel the cleanup never reads: the
	// server's clock agrees with its posts.
	if !table.live(historyYesterday) {
		table.post(historyPost{ID: historyYesterday, ChannelID: "ch-elsewhere", CreateAt: daysBefore(1)})
	}

	api.On("GetConfig").Return(func() *model.Config {
		s.mu.Lock()
		defer s.mu.Unlock()

		cfg := &model.Config{}
		database, driver, directory := s.database, s.driver, s.root
		cfg.SqlSettings.DriverName = &database
		cfg.FileSettings.DriverName = &driver
		cfg.FileSettings.Directory = &directory

		return cfg
	})
	api.On("DeletePost", mock.Anything).Return(func(id string) *model.AppError {
		_ = table.deletePost(id, s.now().UnixMilli())
		return nil
	})
	api.On("HasPermissionTo", mock.Anything, model.PermissionManageSystem).Return(func(userID string, _ *model.Permission) bool {
		return userID == historyAdmin
	})
	api.On("GetUser", historyAdmin).Return(&model.User{Id: historyAdmin, Username: "victor"}, (*model.AppError)(nil))
	api.On("GetDirectChannel", "uid-bot", mock.Anything).Return(&model.Channel{Id: "dm-bot-victor"}, (*model.AppError)(nil))
	api.On("CreatePost", mock.Anything).Return(func(post *model.Post) *model.Post {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.told = append(s.told, post.Message)

		return post
	}, (*model.AppError)(nil))
	api.On("LogAuditRec", mock.Anything).Run(func(args mock.Arguments) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.audits = append(s.audits, args.Get(0).(*model.AuditRecord))
	}).Return()
	for pairs := 9; pairs <= 20; pairs++ {
		args := []any{mock.Anything}
		for i := 0; i < pairs*2; i++ {
			args = append(args, mock.Anything)
		}
		api.On("LogInfo", args...).Return().Maybe()
	}

	p.bridgeLock.Lock()
	p.botUserID = "uid-bot"
	p.bridgeLock.Unlock()

	h := p.historyState()
	h.now = s.now
	h.up = func() time.Duration { return time.Hour }
	h.wait = func(ctx context.Context, _ time.Duration) bool { return ctx.Err() == nil }
	h.store = func(*Plugin) (historyStore, error) { return table, nil }
	h.schedule = func(cluster.JobPluginAPI, func()) (clipsJob, error) { return nil, nil }

	p.setConfiguration(&configuration{
		EnableHistoryCleanup:     true,
		HistoryDays:              30,
		HistoryScope:             historyScopeAll,
		HistoryKeepPinnedThreads: true,
		HistoryFiles:             historyFilesRemove,
		HistoryHour:              3,
		HistoryZone:              "UTC",
	})
	p.startHistory()
	t.Cleanup(p.stopHistory)

	return s
}

func (s *historyScene) now() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.clock
}

func (s *historyScene) at(clock time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.clock = clock
}

func (s *historyScene) configure(edit func(*configuration)) {
	cfg := *s.p.getConfiguration()
	edit(&cfg)
	s.p.setConfiguration(&cfg)
}

// save changes the settings as a save does: the hook notes a switch-on, then
// checks the confirmation.
func (s *historyScene) save(edit func(*configuration)) {
	previous := *s.p.getConfiguration()
	s.configure(edit)
	s.p.historySwitchedOn(&previous, s.p.getConfiguration())
	s.p.historyConfigured(s.p.getConfiguration())
}

func (s *historyScene) call(handler func(http.ResponseWriter, *http.Request, string), method, body, userID string) (*httptest.ResponseRecorder, historyStatus) {
	s.t.Helper()

	recorder := httptest.NewRecorder()
	handler(recorder, httptest.NewRequest(method, "/api/v1/admin/history", bytes.NewBufferString(body)), userID)

	var status historyStatus
	_ = json.Unmarshal(recorder.Body.Bytes(), &status)

	return recorder, status
}

// countAndConfirm presses Count, waits for it, and confirms it.
func (s *historyScene) countAndConfirm() historyStatus {
	s.t.Helper()

	recorder, _ := s.call(s.p.handleHistoryCount, http.MethodPost, "", historyAdmin)
	require.Equal(s.t, http.StatusAccepted, recorder.Code, recorder.Body.String())

	status := s.waitForCount()
	require.Equal(s.t, historyCountDone, status.Count.State)

	body, _ := json.Marshal(historyConfirmRequest{StartedAt: status.Count.StartedAt})
	recorder, status = s.call(s.p.handleHistoryConfirm, http.MethodPost, string(body), historyAdmin)
	require.Equal(s.t, http.StatusOK, recorder.Code, recorder.Body.String())
	require.NotNil(s.t, status.Confirmation)

	return status
}

func (s *historyScene) waitForCount() historyStatus {
	s.t.Helper()

	var status historyStatus
	require.Eventually(s.t, func() bool {
		status = s.p.historyStatusNow()
		return status.Count != nil && status.Count.State != historyCounting
	}, 5*time.Second, 5*time.Millisecond)

	return status
}

// runNight moves the clock to the night's hour and lets the job look, and
// waits for whatever run that starts.
func (s *historyScene) runNight(night time.Time) {
	s.t.Helper()

	s.at(night)
	s.p.historyTick()
	s.p.historyState().wg.Wait()
}

func (s *historyScene) runs() []historyRunRecord {
	var runs []historyRunRecord
	_, err := s.p.readHistoryJSON(kvHistoryRuns, &runs)
	require.NoError(s.t, err)

	return runs
}

// A town square of old and new posts, threads with pins, and a direct
// message.
func townTable() *fakeHistoryTable {
	table := &fakeHistoryTable{}
	table.channel("ch-town", "team-a", "town-square", "O").
		channel("ch-dm", "", "uid-alice__uid-bob", "D")

	old, older, recent := daysBefore(40), daysBefore(45), daysBefore(2)
	for _, post := range []historyPost{
		{ID: "p-old", ChannelID: "ch-town", CreateAt: older},
		{ID: "p-new", ChannelID: "ch-town", CreateAt: recent},
		{ID: "p-pinned", ChannelID: "ch-town", CreateAt: older, Pinned: true},

		// A thread all old: goes in one delete.
		{ID: "t1", ChannelID: "ch-town", CreateAt: older},
		{ID: "t1-r1", ChannelID: "ch-town", RootID: "t1", CreateAt: old},
		{ID: "t1-r2", ChannelID: "ch-town", RootID: "t1", CreateAt: old + 1},

		// A thread with a pinned reply: kept whole.
		{ID: "t2", ChannelID: "ch-town", CreateAt: older},
		{ID: "t2-r1", ChannelID: "ch-town", RootID: "t2", CreateAt: old},
		{ID: "t2-pin", ChannelID: "ch-town", RootID: "t2", CreateAt: old + 1, Pinned: true},

		// A thread with a newer reply: the root stays, the old reply goes.
		{ID: "t3", ChannelID: "ch-town", CreateAt: older},
		{ID: "t3-r1", ChannelID: "ch-town", RootID: "t3", CreateAt: old},
		{ID: "t3-new", ChannelID: "ch-town", RootID: "t3", CreateAt: recent},

		{ID: "dm-old", ChannelID: "ch-dm", CreateAt: older},
	} {
		table.post(post)
	}

	return table
}

func TestACountOverAFakeTableCountsWhatTheRulesSay(t *testing.T) {
	s := newHistoryScene(t, townTable())
	s.table.chans = append(s.table.chans, historyChannel{ID: "ch-zarchived", Type: "O", Name: "old-news", TeamName: "team-a", DeleteAt: 1})
	s.table.post(historyPost{ID: "arch-old", ChannelID: "ch-zarchived", CreateAt: daysBefore(90)})

	recorder, _ := s.call(s.p.handleHistoryCount, http.MethodPost, "", historyAdmin)
	require.Equal(t, http.StatusAccepted, recorder.Code)
	status := s.waitForCount()
	require.Equal(t, historyCountDone, status.Count.State)

	tally := status.Count.Tally
	// p-old, t1 with its two replies, t3-r1.
	require.Equal(t, 5, tally.Messages)
	require.Equal(t, 3, tally.Replies)
	// t2 and t2-r1 for the pinned reply; t3 under its newer reply.
	require.Equal(t, 2, tally.KeptPinned)
	require.Equal(t, 1, tally.KeptNewer)
	require.Equal(t, 1, tally.Archived, "the archived channel is skipped and counted")
	require.Equal(t, 1, tally.ArchivedMessages)
	require.Equal(t, []historyChannelTally{{ID: "ch-town", Name: "team-a/town-square", Messages: 5}}, tally.Channels, "the direct message is left alone")
	require.Empty(t, s.table.deletes, "a count deletes nothing")

	// With direct and group messages in, the direct message counts, named by
	// neither person.
	s.configure(func(c *configuration) { c.HistoryDMs = true })
	recorder, _ = s.call(s.p.handleHistoryCount, http.MethodPost, "", historyAdmin)
	require.Equal(t, http.StatusAccepted, recorder.Code)
	status = s.waitForCount()
	require.Equal(t, 6, status.Count.Tally.Messages)
	require.Contains(t, status.Count.Tally.Channels, historyChannelTally{Name: historyDirectName, Messages: 1})

	// The thread rule off: t2-r1 goes, t2 stays for its pinned reply.
	s.configure(func(c *configuration) { c.HistoryDMs, c.HistoryKeepPinnedThreads = false, false })
	recorder, _ = s.call(s.p.handleHistoryCount, http.MethodPost, "", historyAdmin)
	require.Equal(t, http.StatusAccepted, recorder.Code)
	status = s.waitForCount()
	require.Equal(t, 6, status.Count.Tally.Messages)
	require.Equal(t, 1, status.Count.Tally.KeptPinned)
}

func TestOnlyTheListedChannelsOrAllButThem(t *testing.T) {
	table := townTable()
	table.channel("ch-games", "team-a", "games", "P")
	table.post(historyPost{ID: "g-old", ChannelID: "ch-games", CreateAt: daysBefore(60)})
	s := newHistoryScene(t, table)

	s.configure(func(c *configuration) { c.HistoryScope, c.HistoryChannels = historyScopeListed, "team-a/games" })
	s.call(s.p.handleHistoryCount, http.MethodPost, "", historyAdmin)
	status := s.waitForCount()
	require.Equal(t, 1, status.Count.Tally.Messages)

	s.configure(func(c *configuration) { c.HistoryScope = historyScopeExcept })
	s.call(s.p.handleHistoryCount, http.MethodPost, "", historyAdmin)
	status = s.waitForCount()
	require.Equal(t, 5, status.Count.Tally.Messages)
}

func TestCountAndConfirmAreRefusedUntilTheyMayBeDone(t *testing.T) {
	s := newHistoryScene(t, townTable())

	recorder, _ := s.call(s.p.handleHistoryCount, http.MethodPost, "", "uid-alice")
	require.Equal(t, http.StatusForbidden, recorder.Code, "system admins only")

	s.configure(func(c *configuration) { c.EnableHistoryCleanup = false })
	recorder, _ = s.call(s.p.handleHistoryCount, http.MethodPost, "", historyAdmin)
	require.Equal(t, http.StatusConflict, recorder.Code)
	require.Contains(t, recorder.Body.String(), historyRefuseOff)
	s.configure(func(c *configuration) { c.EnableHistoryCleanup = true })

	s.mu.Lock()
	s.database = "mysql"
	s.mu.Unlock()
	recorder, _ = s.call(s.p.handleHistoryCount, http.MethodPost, "", historyAdmin)
	require.Equal(t, http.StatusConflict, recorder.Code)
	require.Contains(t, recorder.Body.String(), "History cleanup works only with PostgreSQL, and this server's database is mysql.")
	require.Equal(t, "History cleanup works only with PostgreSQL, and this server's database is mysql.", s.p.historyStatusNow().DatabaseProblem)
	s.mu.Lock()
	s.database = "postgres"
	s.mu.Unlock()

	// Confirm before any count.
	recorder, _ = s.call(s.p.handleHistoryConfirm, http.MethodPost, `{"startedAt":1}`, historyAdmin)
	require.Equal(t, http.StatusConflict, recorder.Code)
	require.Contains(t, recorder.Body.String(), historyRefuseNoCount)

	// A line that names no channel refuses Count, and Confirm.
	s.configure(func(c *configuration) { c.HistoryScope, c.HistoryChannels = historyScopeExcept, "team-a/nowhere" })
	recorder, _ = s.call(s.p.handleHistoryCount, http.MethodPost, "", historyAdmin)
	require.Equal(t, http.StatusConflict, recorder.Code)
	require.Contains(t, recorder.Body.String(), `The line \"team-a/nowhere\" names no channel.`)

	// A count, then a change of the settings: confirming that count is
	// refused.
	s.configure(func(c *configuration) { c.HistoryScope, c.HistoryChannels = historyScopeAll, "" })
	s.call(s.p.handleHistoryCount, http.MethodPost, "", historyAdmin)
	status := s.waitForCount()
	s.configure(func(c *configuration) { c.HistoryDays = 60 })
	body, _ := json.Marshal(historyConfirmRequest{StartedAt: status.Count.StartedAt})
	recorder, _ = s.call(s.p.handleHistoryConfirm, http.MethodPost, string(body), historyAdmin)
	require.Equal(t, http.StatusConflict, recorder.Code)
	require.Contains(t, recorder.Body.String(), historyRefuseChanged)
	require.False(t, s.p.historyStatusNow().CountMatches)

	// Another count than the one the page showed.
	recorder, _ = s.call(s.p.handleHistoryConfirm, http.MethodPost, `{"startedAt":5}`, historyAdmin)
	require.Equal(t, http.StatusConflict, recorder.Code)
	require.Contains(t, recorder.Body.String(), historyRefuseOtherCount)

	// A count more than a day old.
	s.call(s.p.handleHistoryCount, http.MethodPost, "", historyAdmin)
	status = s.waitForCount()
	s.at(historyStart.Add(25 * time.Hour))
	body, _ = json.Marshal(historyConfirmRequest{StartedAt: status.Count.StartedAt})
	recorder, _ = s.call(s.p.handleHistoryConfirm, http.MethodPost, string(body), historyAdmin)
	require.Equal(t, http.StatusConflict, recorder.Code)
	require.Contains(t, recorder.Body.String(), historyRefuseOldCount)
}

func TestTheConfirmationStoresTheConfirmedValues(t *testing.T) {
	table := townTable()
	table.channel("ch-games", "team-a", "games", "P")
	s := newHistoryScene(t, table)
	s.configure(func(c *configuration) { c.HistoryScope, c.HistoryChannels = historyScopeExcept, "team-a/games" })

	status := s.countAndConfirm()
	require.Equal(t, historyValues{
		Days:              30,
		Scope:             historyScopeExcept,
		Channels:          []historyLine{{Line: "team-a/games", ID: "ch-games"}},
		KeepPinnedThreads: true,
		Files:             historyFilesRemove,
	}, status.Confirmation.Values)
	require.Equal(t, historyAdmin, status.Confirmation.By)
	require.Equal(t, "victor", status.Confirmation.ByName)
	require.Equal(t, 5, status.Confirmation.Messages)
	require.Equal(t, time.Date(2026, 12, 22, 3, 0, 0, 0, time.UTC).UnixMilli(), status.NextRun, "never on the day it is confirmed")

	require.Len(t, s.audits, 1, "the confirmation is in Mattermost's audit log")
	require.Equal(t, "mattyHistoryCleanupConfirm", s.audits[0].EventName)
}

func TestANarrowingChangeKeepsTheConfirmationAndAWideningOneVoidsIt(t *testing.T) {
	s := newHistoryScene(t, townTable())
	s.countAndConfirm()

	s.configure(func(c *configuration) { c.HistoryDays = 60 })
	s.p.historyConfigured(s.p.getConfiguration())
	require.NotNil(t, s.p.historyStatusNow().Confirmation, "more days kept deletes less")

	s.configure(func(c *configuration) { c.HistoryDays = 20 })
	s.p.historyConfigured(s.p.getConfiguration())
	status := s.p.historyStatusNow()
	require.Nil(t, status.Confirmation)
	require.Equal(t, "fewer days are kept (20, confirmed with 30)", status.Voided.Reason)

	// Back to what was confirmed: voided is voided.
	s.configure(func(c *configuration) { c.HistoryDays = 30 })
	require.Nil(t, s.p.historyStatusNow().Confirmation)
}

func TestSwitchingItOffVoidsTheConfirmation(t *testing.T) {
	s := newHistoryScene(t, townTable())
	s.countAndConfirm()

	s.configure(func(c *configuration) { c.EnableHistoryCleanup = false })
	s.p.historyConfigured(s.p.getConfiguration())
	s.configure(func(c *configuration) { c.EnableHistoryCleanup = true })

	status := s.p.historyStatusNow()
	require.Nil(t, status.Confirmation, "switching it on again needs a new count and confirmation")
	require.Equal(t, historyVoidOff, status.Voided.Reason)

	s.runNight(time.Date(2026, 12, 22, 3, 5, 0, 0, time.UTC))
	require.Empty(t, s.table.deletes)
}

func TestAVoidedConfirmationNeedsANewCount(t *testing.T) {
	voids := map[string]func(s *historyScene){
		"switched off and on": func(s *historyScene) {
			s.configure(func(c *configuration) { c.EnableHistoryCleanup = false })
			s.p.historyConfigured(s.p.getConfiguration())
			s.configure(func(c *configuration) { c.EnableHistoryCleanup = true })
		},
		"a widening change, then back": func(s *historyScene) {
			s.configure(func(c *configuration) { c.HistoryDays = 20 })
			s.p.historyConfigured(s.p.getConfiguration())
			s.configure(func(c *configuration) { c.HistoryDays = 30 })
		},
		"switched off and on, seen by the card": func(s *historyScene) {
			s.configure(func(c *configuration) { c.EnableHistoryCleanup = false })
			s.p.historyStatusNow()
			s.configure(func(c *configuration) { c.EnableHistoryCleanup = true })
		},
		"switched off and on, seen by the night's job": func(s *historyScene) {
			s.configure(func(c *configuration) { c.EnableHistoryCleanup = false })
			s.p.historyTick()
			s.configure(func(c *configuration) { c.EnableHistoryCleanup = true })
		},
	}
	for name, void := range voids {
		t.Run(name, func(t *testing.T) {
			s := newHistoryScene(t, townTable())
			first := s.countAndConfirm()

			s.at(s.now().Add(time.Minute))
			void(s)
			status := s.p.historyStatusNow()
			require.Nil(t, status.Confirmation)
			require.NotNil(t, status.Voided)
			require.True(t, status.CountMatches, "the old count is still shown, made with the settings in force")

			body, _ := json.Marshal(historyConfirmRequest{StartedAt: first.Count.StartedAt})
			recorder, _ := s.call(s.p.handleHistoryConfirm, http.MethodPost, string(body), historyAdmin)
			require.Equal(t, http.StatusConflict, recorder.Code, recorder.Body.String())
			require.Contains(t, recorder.Body.String(), historyRefuseNoCount)
			require.Nil(t, s.p.historyStatusNow().Confirmation)

			s.at(s.now().Add(time.Minute))
			status = s.countAndConfirm()
			require.Greater(t, status.Confirmation.CountAt, first.Count.StartedAt)
			require.Nil(t, status.Voided)
		})
	}
}

// TestAVoidThatCannotBeWrittenKeepsTheConfirmation holds the order of a
// void: the reason is written before the confirmation goes, so a store that
// refuses the reason leaves the confirmation in place, and the old count is
// never left confirmable with no reason kept.
func TestAVoidThatCannotBeWrittenKeepsTheConfirmation(t *testing.T) {
	voids := map[string]struct {
		void, restore func(c *configuration)
		reason        string
	}{
		"switched off": {
			void:    func(c *configuration) { c.EnableHistoryCleanup = false },
			restore: func(c *configuration) { c.EnableHistoryCleanup = true },
			reason:  historyVoidOff,
		},
		"a widening change": {
			void:    func(c *configuration) { c.HistoryDays = 20 },
			restore: func(c *configuration) { c.HistoryDays = 30 },
			reason:  "fewer days are kept (20, confirmed with 30)",
		},
	}
	for name, change := range voids {
		t.Run(name, func(t *testing.T) {
			s := newHistoryScene(t, townTable())
			first := s.countAndConfirm()

			s.at(s.now().Add(time.Minute))
			s.faults.writeFails[kvHistoryVoided] = true
			s.configure(change.void)
			s.p.historyConfigured(s.p.getConfiguration())

			status := s.p.historyStatusNow()
			require.NotNil(t, status.Confirmation, "the confirmation stays while its void cannot be kept")
			require.Nil(t, status.Voided)
			s.runNight(time.Date(2026, 12, 22, 3, 5, 0, 0, time.UTC))
			require.Empty(t, s.table.deletes)
			require.NotNil(t, s.p.historyStatusNow().Confirmation)

			// The store takes writes again: the next look voids it, and
			// the old count stays spent.
			delete(s.faults.writeFails, kvHistoryVoided)
			status = s.p.historyStatusNow()
			require.Nil(t, status.Confirmation)
			require.Equal(t, change.reason, status.Voided.Reason)

			s.configure(change.restore)
			body, _ := json.Marshal(historyConfirmRequest{StartedAt: first.Count.StartedAt})
			recorder, _ := s.call(s.p.handleHistoryConfirm, http.MethodPost, string(body), historyAdmin)
			require.Equal(t, http.StatusConflict, recorder.Code, recorder.Body.String())
			require.Contains(t, recorder.Body.String(), historyRefuseNoCount)

			s.at(s.now().Add(time.Minute))
			status = s.countAndConfirm()
			require.Greater(t, status.Confirmation.CountAt, first.Count.StartedAt)
		})
	}

	off := func(c *configuration) { c.EnableHistoryCleanup = false }
	on := func(c *configuration) { c.EnableHistoryCleanup = true }
	night := time.Date(2026, 12, 22, 3, 5, 0, 0, time.UTC)

	t.Run("switched off and on again", func(t *testing.T) {
		s := newHistoryScene(t, townTable())
		s.countAndConfirm()

		// Only the void at the switch-off fails.
		s.at(s.now().Add(time.Minute))
		s.faults.writeFails[kvHistoryVoided] = true
		s.save(off)
		delete(s.faults.writeFails, kvHistoryVoided)
		s.save(on)
		_, kept := s.kv[kvHistoryConfirm]
		require.False(t, kept, "switching on voids the confirmation")

		status := s.p.historyStatusNow()
		require.Nil(t, status.Confirmation)
		require.Equal(t, historyVoidOff, status.Voided.Reason)
		s.runNight(night)
		require.Empty(t, s.table.deletes)
	})

	t.Run("switched on again while the void fails", func(t *testing.T) {
		s := newHistoryScene(t, townTable())
		first := s.countAndConfirm()

		s.at(s.now().Add(time.Minute))
		s.faults.writeFails[kvHistoryVoided] = true
		s.save(off)
		s.save(on)
		delete(s.faults.writeFails, kvHistoryVoided)

		s.runNight(night)
		require.Empty(t, s.table.deletes, "no run under the confirmation from before the switch-on")
		require.Empty(t, s.runs())
		_, kept := s.kv[kvHistoryConfirm]
		require.False(t, kept, "the night's job voids it")
		status := s.p.historyStatusNow()
		require.Nil(t, status.Confirmation)
		require.Equal(t, historyVoidOff, status.Voided.Reason)

		body, _ := json.Marshal(historyConfirmRequest{StartedAt: first.Count.StartedAt})
		recorder, _ := s.call(s.p.handleHistoryConfirm, http.MethodPost, string(body), historyAdmin)
		require.Equal(t, http.StatusConflict, recorder.Code, recorder.Body.String())

		// A new count and confirmation runs on the next night.
		s.at(s.now().Add(time.Minute))
		s.countAndConfirm()
		s.runNight(night.AddDate(0, 0, 1))
		require.NotEmpty(t, s.table.deletes)
	})

	t.Run("both voids fail", func(t *testing.T) {
		s := newHistoryScene(t, townTable())
		s.countAndConfirm()

		s.at(s.now().Add(time.Minute))
		s.faults.writeFails[kvHistoryVoided] = true
		s.save(off)
		s.save(on)

		s.runNight(night)
		require.Empty(t, s.table.deletes)
		_, kept := s.kv[kvHistoryConfirm]
		require.True(t, kept, "it stands while its void cannot be kept")

		// The plugin restarts: the store holds the switch-on time.
		restarted := newHistorySceneShared(t, s.table, s.kv, s.faults, s.root)
		restarted.runNight(night.Add(10 * time.Minute))
		require.Empty(t, s.table.deletes)

		// The store takes writes again: the card's look voids it.
		delete(s.faults.writeFails, kvHistoryVoided)
		status := restarted.p.historyStatusNow()
		require.Nil(t, status.Confirmation)
		require.Equal(t, historyVoidOff, status.Voided.Reason)
		require.Empty(t, s.kv[kvHistoryOn], "the switch-on time goes with the confirmation")
		restarted.runNight(night.Add(20 * time.Minute))
		require.Empty(t, s.table.deletes)
	})

	t.Run("the card while the void fails", func(t *testing.T) {
		s := newHistoryScene(t, townTable())
		first := s.countAndConfirm()

		s.at(s.now().Add(time.Minute))
		switchedOn := s.now().UnixMilli()
		s.faults.writeFails[kvHistoryVoided] = true
		s.save(off)
		s.save(on)

		// A look a minute later still says when it was switched on.
		s.at(s.now().Add(time.Minute))
		status := s.p.historyStatusNow()
		_, kept := s.kv[kvHistoryConfirm]
		require.True(t, kept, "the store still holds it")
		require.Nil(t, status.Confirmation, "the night's job holds it, so the card shows it voided")
		require.Zero(t, status.NextRun, "no next run is promised")
		require.Equal(t, historyVoidOff, status.Voided.Reason)
		require.Equal(t, switchedOn, status.Voided.At)
		require.Less(t, first.Count.StartedAt, status.Voided.At, "the old count is not offered again")

		// A count made after the switch-on is confirmed, and runs.
		s.at(s.now().Add(time.Minute))
		status = s.countAndConfirm()
		require.Nil(t, status.Voided)
		require.NotZero(t, status.NextRun)
		s.runNight(night)
		require.NotEmpty(t, s.table.deletes)
	})

	t.Run("the switch-on time cannot be read", func(t *testing.T) {
		s := newHistoryScene(t, townTable())
		s.countAndConfirm()

		s.faults.readFails[kvHistoryOn] = true
		s.runNight(night)
		require.Empty(t, s.table.deletes, "no run while the switch-on time cannot be read")
		require.Empty(t, s.runs())
		_, kept := s.kv[kvHistoryConfirm]
		require.True(t, kept, "the confirmation stands")

		delete(s.faults.readFails, kvHistoryOn)
		s.runNight(night.Add(10 * time.Minute))
		require.NotEmpty(t, s.table.deletes)
	})

	t.Run("every write fails", func(t *testing.T) {
		s := newHistoryScene(t, townTable())
		s.countAndConfirm()

		s.at(s.now().Add(time.Minute))
		s.faults.writeFails[kvHistoryVoided] = true
		s.faults.writeFails[kvHistoryOn] = true
		s.save(off)
		s.save(on)

		s.runNight(night)
		require.Empty(t, s.table.deletes, "this node keeps the switch-on time")
	})
}

// A save with the cleanup already on switches nothing on: another setting,
// or a change that deletes less, keeps the confirmation, and the night runs.
func TestASaveWithHistoryAlreadyOnKeepsTheConfirmation(t *testing.T) {
	s := newHistoryScene(t, townTable())
	confirmed := s.countAndConfirm()

	s.at(s.now().Add(time.Minute))
	s.save(func(c *configuration) { c.StreamNotes = "Alice streams on Fridays." })
	s.at(s.now().Add(time.Minute))
	s.save(func(c *configuration) { c.HistoryDays = 35 })

	_, kept := s.kv[kvHistoryConfirm]
	require.True(t, kept)
	status := s.p.historyStatusNow()
	require.NotNil(t, status.Confirmation)
	require.Equal(t, confirmed.Confirmation.At, status.Confirmation.At)
	require.Nil(t, status.Voided)

	s.runNight(time.Date(2026, 12, 22, 3, 5, 0, 0, time.UTC))
	require.NotEmpty(t, s.table.deletes)
	require.Len(t, s.runs(), 1)
}

// The settings hook itself: a save that switches the cleanup on voids a
// confirmation still standing from before it.
func TestASaveThatSwitchesHistoryOnVoidsAnOlderConfirmation(t *testing.T) {
	w, save := appCheckSaves(t)
	setActivation(w.p, true)
	w.p.setConfiguration(&configuration{})

	// A confirmation that the switch-off could not void.
	confirmation, err := json.Marshal(historyConfirmation{By: historyAdmin, At: time.Now().Add(-time.Hour).UnixMilli()})
	require.NoError(t, err)
	w.lock.Lock()
	w.kv[kvHistoryConfirm] = confirmation
	w.lock.Unlock()

	save(map[string]any{"enablehistorycleanup": true}, "http://localhost:8065")
	require.Eventually(t, func() bool {
		w.lock.Lock()
		defer w.lock.Unlock()
		_, kept := w.kv[kvHistoryConfirm]

		return !kept
	}, 5*time.Second, 5*time.Millisecond)
}

func TestARunDeletesWhatTheRulesSayAndKeepsTheRest(t *testing.T) {
	s := newHistoryScene(t, townTable())
	s.countAndConfirm()

	// The same day, inside the window: no run on the day it was confirmed.
	s.runNight(time.Date(2026, 12, 21, 23, 0, 0, 0, time.UTC))
	s.configure(func(c *configuration) { c.HistoryHour = 23 })
	s.runNight(time.Date(2026, 12, 21, 23, 10, 0, 0, time.UTC))
	require.Empty(t, s.table.deletes, "never on the day it is confirmed")
	s.configure(func(c *configuration) { c.HistoryHour = 3 })

	// Outside the window the next day: nothing.
	s.runNight(time.Date(2026, 12, 22, 5, 0, 0, 0, time.UTC))
	require.Empty(t, s.table.deletes)

	s.runNight(time.Date(2026, 12, 22, 3, 5, 0, 0, time.UTC))

	for _, id := range []string{"p-old", "t1", "t1-r1", "t1-r2", "t3-r1"} {
		require.False(t, s.table.live(id), "%s goes", id)
	}
	for _, id := range []string{"p-new", "p-pinned", "t2", "t2-r1", "t2-pin", "t3", "t3-new", "dm-old"} {
		require.True(t, s.table.live(id), "%s stays", id)
	}
	require.Equal(t, []string{"p-old", "t1", "t3-r1"}, s.table.deletes, "a root's delete takes its replies")

	runs := s.runs()
	require.Len(t, runs, 1)
	require.True(t, runs[0].Finished)
	require.Equal(t, 5, runs[0].Tally.Messages)
	require.Equal(t, "2026-12-22", runs[0].Night)
	require.Equal(t, historyAdmin, runs[0].ConfirmedBy)
	require.Empty(t, s.kv[kvHistoryCursor], "a finished pass leaves no cursor")
	require.Empty(t, s.kv[kvHistoryRunning])

	require.Len(t, s.told, 1)
	require.Equal(t, "History cleanup on the night of 2026-12-22: 5 messages deleted (3 of them replies). 0 files removed from disk. 3 old messages kept for pinned messages or newer replies. Everything older than 30 days that may go is gone.", s.told[0])
	require.Equal(t, "mattyHistoryCleanup", s.audits[len(s.audits)-1].EventName)

	// The same night again, on this node or another: claimed already.
	s.runNight(time.Date(2026, 12, 22, 3, 15, 0, 0, time.UTC))
	require.Len(t, s.runs(), 1)
}

func TestAPostPinnedBetweenTheReadAndTheDeleteIsKept(t *testing.T) {
	s := newHistoryScene(t, townTable())
	s.countAndConfirm()

	s.table.beforeRecheck = func(step historyStep) {
		if step.PostID == "p-old" {
			s.table.pin("p-old", true)
		}
		if step.PostID == "t1" {
			// A reply pinned in the thread, after the page was read.
			s.table.pin("t1-r2", true)
		}
	}
	s.runNight(time.Date(2026, 12, 22, 3, 5, 0, 0, time.UTC))

	require.True(t, s.table.live("p-old"))
	require.True(t, s.table.live("t1"))
	require.True(t, s.table.live("t1-r1"))
	require.Equal(t, []string{"t3-r1"}, s.table.deletes)
	require.Equal(t, 4, s.runs()[0].Tally.KeptChanged)
}

func TestAReplyPostedBetweenTheReadAndTheDeleteKeepsItsRoot(t *testing.T) {
	s := newHistoryScene(t, townTable())
	s.countAndConfirm()

	s.table.beforeRecheck = func(step historyStep) {
		if step.PostID == "t1" && s.table.live("t1") {
			s.table.post(historyPost{ID: "t1-late", ChannelID: "ch-town", RootID: "t1", CreateAt: s.now().UnixMilli()})
		}
	}
	s.runNight(time.Date(2026, 12, 22, 3, 5, 0, 0, time.UTC))

	require.True(t, s.table.live("t1"))
	require.True(t, s.table.live("t1-late"))
	require.NotContains(t, s.table.deletes, "t1")
}

func TestPauseStopsARunAndTheNextNightCarriesOnFromTheCursor(t *testing.T) {
	table := &fakeHistoryTable{}
	table.channel("ch-a", "team-a", "alpha", "O").channel("ch-b", "team-a", "beta", "O")
	for i := 0; i < 5; i++ {
		table.post(historyPost{ID: "a" + string(rune('0'+i)), ChannelID: "ch-a", CreateAt: daysBefore(50) + int64(i)})
		table.post(historyPost{ID: "b" + string(rune('0'+i)), ChannelID: "ch-b", CreateAt: daysBefore(50) + int64(i)})
	}
	s := newHistoryScene(t, table)
	s.countAndConfirm()

	// Paused by an admin after the third delete.
	deletes := 0
	table.beforeRecheck = func(historyStep) {
		deletes++
		if deletes == 3 {
			recorder, status := s.call(s.p.handleHistoryPause, http.MethodPost, `{"paused":true}`, historyAdmin)
			require.Equal(t, http.StatusOK, recorder.Code)
			require.True(t, status.Paused)
		}
	}
	s.runNight(time.Date(2026, 12, 22, 3, 5, 0, 0, time.UTC))

	require.Equal(t, []string{"a0", "a1", "a2"}, table.deletes)
	runs := s.runs()
	require.False(t, runs[0].Finished)
	require.Equal(t, historyStopPaused, runs[0].Stopped)
	require.Contains(t, s.told[0], "It stopped because it was paused. The next run carries on from there.")

	var cursor historyCursor
	found, err := s.p.readHistoryJSON(kvHistoryCursor, &cursor)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "ch-a", cursor.Channel)
	require.Equal(t, "a2", cursor.PostID)

	// Paused, the next night does not start.
	s.runNight(time.Date(2026, 12, 23, 3, 5, 0, 0, time.UTC))
	require.Len(t, s.runs(), 1)

	// Resumed, the night after carries on from the cursor: the channels before
	// it are not read again.
	s.call(s.p.handleHistoryPause, http.MethodPost, `{"paused":false}`, historyAdmin)
	table.beforeRecheck = nil
	table.chans = append(table.chans, historyChannel{ID: "ch-0first", Type: "O", Name: "first", TeamName: "team-a"})
	table.post(historyPost{ID: "first-old", ChannelID: "ch-0first", CreateAt: daysBefore(50)})
	sortChannels(table)
	s.runNight(time.Date(2026, 12, 24, 3, 5, 0, 0, time.UTC))

	require.Equal(t, []string{"a0", "a1", "a2", "a3", "a4", "b0", "b1", "b2", "b3", "b4"}, table.deletes)
	require.True(t, s.runs()[0].Finished)
	require.True(t, table.live("first-old"), "before the cursor: the next pass's")
}

func sortChannels(table *fakeHistoryTable) {
	table.mu.Lock()
	defer table.mu.Unlock()
	for i := range table.chans {
		for j := i + 1; j < len(table.chans); j++ {
			if table.chans[j].ID < table.chans[i].ID {
				table.chans[i], table.chans[j] = table.chans[j], table.chans[i]
			}
		}
	}
}

func TestARunStopsAtTheEndOfTheTwoHours(t *testing.T) {
	table := &fakeHistoryTable{}
	table.channel("ch-a", "team-a", "alpha", "O")
	for i := 0; i < 4; i++ {
		table.post(historyPost{ID: "a" + string(rune('0'+i)), ChannelID: "ch-a", CreateAt: daysBefore(50) + int64(i)})
	}
	s := newHistoryScene(t, table)
	s.countAndConfirm()

	table.beforeRecheck = func(historyStep) {
		if len(table.deletes) == 2 {
			s.at(time.Date(2026, 12, 22, 5, 0, 0, 0, time.UTC))
		}
	}
	s.runNight(time.Date(2026, 12, 22, 3, 5, 0, 0, time.UTC))

	require.Len(t, table.deletes, 3, "the delete under way finishes; none starts after the hour")
	require.Equal(t, historyStopWindow, s.runs()[0].Stopped)
}

// What is old, and when the two hours end, is by the clock at the start.
func TestARunStopsWhenTheClockIsSetBackToBeforeIt(t *testing.T) {
	night := time.Date(2026, 12, 22, 3, 0, 0, 0, time.UTC)
	setBack := func(start, to time.Time) *historyScene {
		s := newHistoryScene(t, twoChannelsOfOldPosts())
		s.countAndConfirm()
		s.table.beforeRecheck = func(historyStep) {
			if len(s.table.deletes) == 2 {
				s.at(to)
			}
		}
		s.runNight(start)

		return s
	}

	s := setBack(night.Add(5*time.Minute), night.AddDate(0, 0, -20))
	require.Len(t, s.table.deletes, 3, "the delete under way finishes; none starts after it")
	require.Equal(t, historyStopClock, s.runs()[0].Stopped)
	require.Contains(t, s.told[0], "It stopped because the server's clock was set back to before the run. The next run carries on from there.")
	var cursor historyCursor
	found, err := s.p.readHistoryJSON(kvHistoryCursor, &cursor)
	require.NoError(t, err)
	require.True(t, found, "it keeps its place")

	// Not for the little that a clock is put right by now and again, nor for
	// a time that is still in the two hours.
	require.True(t, setBack(night.Add(time.Second), night.Add(-50*time.Second)).runs()[0].Finished)
	require.True(t, setBack(night.Add(time.Hour), night).runs()[0].Finished)
}

func TestARunCutOffByACrashStopsShowingAsRunningAfterItsTwoHours(t *testing.T) {
	s := newHistoryScene(t, townTable())
	s.countAndConfirm()

	// A node claimed the night and stopped in the middle of its run: the
	// run's record stays.
	start := time.Date(2026, 12, 22, 3, 5, 0, 0, time.UTC)
	require.True(t, s.p.claimHistoryNight("2026-12-22"))
	require.NoError(t, s.p.writeHistoryJSON(kvHistoryRunning, historyRunRecord{Night: "2026-12-22", Start: start.UnixMilli(), ConfirmedBy: historyAdmin}))

	// Inside its two hours the run may still be going, up to the last
	// moment of them.
	for _, inside := range []time.Duration{time.Hour, 2*time.Hour - time.Millisecond} {
		s.runNight(start.Add(inside))
		require.NotNil(t, s.p.historyStatusNow().Running, "%s after the start", inside)
		require.NotEmpty(t, s.kv[kvHistoryRunning], "a run that may still be going keeps its record, %s after the start", inside)
	}

	// After them it cannot be: the card stops saying so, and the next look
	// deletes the record.
	s.at(start.Add(2 * time.Hour))
	require.Nil(t, s.p.historyStatusNow().Running)
	require.NotEmpty(t, s.kv[kvHistoryRunning])
	s.runNight(start.Add(2 * time.Hour))
	require.Empty(t, s.kv[kvHistoryRunning])
}

func TestClearingAStaleRunKeepsARecordAnotherNodeWroteInTheMeantime(t *testing.T) {
	s := newHistoryScene(t, townTable())
	s.countAndConfirm()

	// A run cut off by a crash on the night of the 22nd.
	start := time.Date(2026, 12, 22, 3, 5, 0, 0, time.UTC)
	require.True(t, s.p.claimHistoryNight("2026-12-22"))
	require.NoError(t, s.p.writeHistoryJSON(kvHistoryRunning, historyRunRecord{Night: "2026-12-22", Start: start.UnixMilli(), ConfirmedBy: historyAdmin}))

	// The next night, another node claims it and writes its own record
	// between this node's read of the stale one and its delete.
	next := start.AddDate(0, 0, 1)
	fresh, err := json.Marshal(historyRunRecord{Night: "2026-12-23", Start: next.UnixMilli(), ConfirmedBy: historyAdmin})
	require.NoError(t, err)
	replaced := false
	s.faults.setOnWrite(func(key string) {
		if key != kvHistoryRunning || replaced {
			return
		}
		replaced = true
		s.kv[kvHistoryNight] = []byte("2026-12-23")
		s.kv[kvHistoryRunning] = append([]byte(nil), fresh...)
	})

	s.runNight(next)
	require.True(t, replaced, "this node tried to delete the stale record")
	require.Equal(t, string(fresh), string(s.kv[kvHistoryRunning]), "the other node's record stays")
	require.Empty(t, s.table.deletes, "the night is the other node's")
}

func TestOneNodeRunsTheNight(t *testing.T) {
	table := townTable()
	first := newHistoryScene(t, table)
	first.countAndConfirm()

	// A second node: the same store, the same database.
	second := newHistorySceneShared(t, table, first.kv, first.faults, first.root)

	night := time.Date(2026, 12, 22, 3, 5, 0, 0, time.UTC)
	first.at(night)
	second.at(night)

	var wg sync.WaitGroup
	for _, s := range []*historyScene{first, second} {
		wg.Add(1)
		go func(s *historyScene) {
			defer wg.Done()
			s.p.historyTick()
		}(s)
	}
	wg.Wait()
	first.p.historyState().wg.Wait()
	second.p.historyState().wg.Wait()

	require.Equal(t, []string{"p-old", "t1", "t3-r1"}, table.deletes, "each delete once")
	require.Len(t, first.runs(), 1)

	// Ten minutes on, the other node looks again: the night is taken.
	for _, s := range []*historyScene{second, first} {
		s.runNight(night.Add(10 * time.Minute))
	}
	require.Len(t, first.runs(), 1)
}

func TestARunDoesNotStartWhenALineNamesAnotherChannelNow(t *testing.T) {
	table := townTable()
	table.channel("ch-games", "team-a", "games", "O")
	s := newHistoryScene(t, table)
	s.configure(func(c *configuration) { c.HistoryScope, c.HistoryChannels = historyScopeExcept, "team-a/games" })
	s.countAndConfirm()

	// The channel is renamed, and another takes its name.
	table.mu.Lock()
	for i := range table.chans {
		if table.chans[i].ID == "ch-games" {
			table.chans[i].Name = "games-archive"
		}
	}
	table.mu.Unlock()
	table.channel("ch-other", "team-a", "games", "O")

	s.runNight(time.Date(2026, 12, 22, 3, 5, 0, 0, time.UTC))
	require.Empty(t, table.deletes)
	runs := s.runs()
	require.Len(t, runs, 1)
	require.Equal(t, `The line "team-a/games" names a different channel than the one confirmed. Count and confirm again.`, runs[0].NotStarted)
	require.Equal(t, `History cleanup did not start on the night of 2026-12-22. The line "team-a/games" names a different channel than the one confirmed. Count and confirm again.`, s.told[0])
}

func TestFilesOfDeletedPostsAreRemovedUnlessAnotherLivePostUsesThem(t *testing.T) {
	table := townTable()
	table.post(historyPost{ID: "keeper", ChannelID: "ch-town", CreateAt: daysBefore(1)})
	table.file(historyFile{ID: "f-own", PostID: "p-old", Path: "2026/a/photo.jpg", Thumbnail: "2026/a/photo_thumb.jpg", Preview: "2026/a/photo_preview.jpg", Size: 100})
	table.file(historyFile{ID: "f-reply", PostID: "t1-r1", Path: "2026/b/notes.pdf", Size: 50})
	table.file(historyFile{ID: "f-shared", PostID: "t3-r1", Path: "2026/c/shared.png", Size: 10})
	table.file(historyFile{ID: "f-copy", PostID: "keeper", Path: "2026/c/shared.png", Size: 10})
	table.file(historyFile{ID: "f-outside", PostID: "t1", Path: "../outside.txt", Size: 1})

	s := newHistoryScene(t, table)
	top := s.root
	base := filepath.Join(top, "data")
	s.mu.Lock()
	s.root = base
	s.mu.Unlock()

	for _, path := range []string{"2026/a/photo.jpg", "2026/a/photo_thumb.jpg", "2026/a/photo_preview.jpg", "2026/b/notes.pdf", "2026/c/shared.png"} {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(base, path)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(base, path), []byte("x"), 0o600))
	}
	outside := filepath.Join(top, "outside.txt")
	require.NoError(t, os.WriteFile(outside, []byte("x"), 0o600))

	s.countAndConfirm()
	s.runNight(time.Date(2026, 12, 22, 3, 5, 0, 0, time.UTC))

	for _, gone := range []string{"2026/a/photo.jpg", "2026/a/photo_thumb.jpg", "2026/a/photo_preview.jpg", "2026/b/notes.pdf"} {
		_, err := os.Stat(filepath.Join(base, gone))
		require.True(t, os.IsNotExist(err), "%s is removed: its thumbnail and preview too, and a reply's file taken with its root", gone)
	}
	_, err := os.Stat(filepath.Join(base, "2026/c/shared.png"))
	require.NoError(t, err, "a file another live post uses stays")
	_, err = os.Stat(outside)
	require.NoError(t, err, "never a path outside the directory")

	tally := s.runs()[0].Tally
	require.Equal(t, 2, tally.Files)
	require.Equal(t, int64(150), tally.FileBytes)
	require.Equal(t, 2, tally.FilesKept)
	require.Equal(t, 3, table.inUseReads, "one read of the file table for each deleted message with files, its replies' files included")
}

func TestAFailedReadOfTheFileTableKeepsEveryFile(t *testing.T) {
	table := townTable()
	table.file(historyFile{ID: "f-own", PostID: "p-old", Path: "2026/a/photo.jpg", Thumbnail: "2026/a/photo_thumb.jpg", Preview: "2026/a/photo_preview.jpg", Size: 100})
	table.file(historyFile{ID: "f-reply", PostID: "t1-r1", Path: "2026/b/notes.pdf", Size: 50})
	table.inUseFails = errors.New("canceling statement due to statement timeout")

	s := newHistoryScene(t, table)
	paths := []string{"2026/a/photo.jpg", "2026/a/photo_thumb.jpg", "2026/a/photo_preview.jpg", "2026/b/notes.pdf"}
	for _, path := range paths {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(s.root, path)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(s.root, path), []byte("x"), 0o600))
	}

	s.countAndConfirm()
	s.runNight(time.Date(2026, 12, 22, 3, 5, 0, 0, time.UTC))

	require.False(t, table.live("p-old"), "the message goes before its files are checked")
	require.False(t, table.live("t1-r1"))
	for _, path := range paths {
		_, err := os.Stat(filepath.Join(s.root, path))
		require.NoError(t, err, "%s stays when the read that checks it fails", path)
	}

	tally := s.runs()[0].Tally
	require.Equal(t, 0, tally.Files)
	require.Equal(t, int64(0), tally.FileBytes)
	require.Equal(t, 2, tally.FilesKept)
}

func TestFilesStayWithAnotherStorageOrWhenSetToStay(t *testing.T) {
	table := townTable()
	table.file(historyFile{ID: "f-own", PostID: "p-old", Path: "2026/a/photo.jpg", Size: 100})
	s := newHistoryScene(t, table)
	path := filepath.Join(s.root, "2026/a/photo.jpg")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte("x"), 0o600))

	s.mu.Lock()
	s.driver = "amazons3"
	s.mu.Unlock()
	require.False(t, s.p.historyStatusNow().FilesLocal)

	s.countAndConfirm()
	s.runNight(time.Date(2026, 12, 22, 3, 5, 0, 0, time.UTC))
	require.False(t, s.table.live("p-old"))
	_, err := os.Stat(path)
	require.NoError(t, err, "with another storage the files stay")

	// Local storage, set to leave files on disk.
	kept := townTable()
	kept.file(historyFile{ID: "f-own", PostID: "p-old", Path: "2026/a/photo.jpg", Size: 100})
	s = newHistoryScene(t, kept)
	path = filepath.Join(s.root, "2026/a/photo.jpg")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte("x"), 0o600))
	s.configure(func(c *configuration) { c.HistoryFiles = historyFilesKeep })
	require.True(t, s.p.historyStatusNow().FilesLocal)

	s.countAndConfirm()
	s.runNight(time.Date(2026, 12, 22, 3, 5, 0, 0, time.UTC))
	require.False(t, kept.live("p-old"))
	_, err = os.Stat(path)
	require.NoError(t, err, "set to leave them, the files stay")
	require.NotContains(t, s.told[0], "removed from disk")
}

func TestOnlyAPlainFileUnderTheDirectoryIsRemoved(t *testing.T) {
	root := t.TempDir()
	elsewhere := t.TempDir()
	target := filepath.Join(elsewhere, "secret.txt")
	require.NoError(t, os.WriteFile(target, []byte("x"), 0o600))

	require.NoError(t, os.Symlink(target, filepath.Join(root, "link.txt")))
	require.Error(t, removeHistoryFile(root, "link.txt"), "never a link")

	require.NoError(t, os.Symlink(elsewhere, filepath.Join(root, "away")))
	require.Error(t, removeHistoryFile(root, "away/secret.txt"), "never through a linked directory")

	require.NoError(t, os.Mkdir(filepath.Join(root, "dir"), 0o755))
	require.Error(t, removeHistoryFile(root, "dir"), "never a directory")

	_, err := os.Stat(target)
	require.NoError(t, err)

	require.NoError(t, removeHistoryFile(root, "dir/missing.txt"), "a file already gone is no error")
}

func TestTheRunLogKeepsTheLastHundredRuns(t *testing.T) {
	s := newHistoryScene(t, townTable())
	for i := 0; i < historyKeptRuns+5; i++ {
		s.p.recordHistoryRun(historyRunRecord{Night: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, i).Format(historyDayLayout), Tally: historyTally{Channels: []historyChannelTally{}}})
	}

	runs := s.runs()
	require.Len(t, runs, historyKeptRuns)
	require.Equal(t, "2026-04-15", runs[0].Night, "newest first")
	require.Len(t, s.p.historyStatusNow().Runs, historyStatusRuns)

	recorder := httptest.NewRecorder()
	s.p.handleHistoryRuns(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/admin/history/runs", nil), historyAdmin)
	require.Equal(t, http.StatusOK, recorder.Code)
	require.Contains(t, recorder.Header().Get("Content-Disposition"), "matty-history-runs.json")
	var all []historyRunRecord
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &all))
	require.Len(t, all, historyKeptRuns)
}

// twoChannelsOfOldPosts is two channels of five posts each, 50 days old.
func twoChannelsOfOldPosts() *fakeHistoryTable {
	table := &fakeHistoryTable{}
	table.channel("ch-a", "team-a", "alpha", "O").channel("ch-b", "team-a", "beta", "O")
	for i := 0; i < 5; i++ {
		table.post(historyPost{ID: "a" + string(rune('0'+i)), ChannelID: "ch-a", CreateAt: daysBefore(50) + int64(i)})
		table.post(historyPost{ID: "b" + string(rune('0'+i)), ChannelID: "ch-b", CreateAt: daysBefore(50) + int64(i)})
	}

	return table
}

// saveDuringTheRun saves the settings as edit changes them right before the
// nth post is read again, as an admin does on the System Console while a run
// is under way.
func saveDuringTheRun(s *historyScene, n int, edit func(*configuration)) {
	seen := 0
	s.table.beforeRecheck = func(historyStep) {
		seen++
		if seen == n {
			s.configure(edit)
			s.p.historyConfigured(s.p.getConfiguration())
		}
	}
}

func TestARunStopsWhenTheSettingsChange(t *testing.T) {
	listed := func(c *configuration) {
		c.HistoryScope, c.HistoryChannels = historyScopeListed, "team-a/alpha\nteam-a/beta"
	}
	// Every save here but switching off deletes the same or less and keeps
	// the confirmation, so only the settings the run started with stop it.
	for _, c := range []struct {
		name  string
		start func(*configuration)
		edit  func(*configuration)
	}{
		{"switched off", nil, func(c *configuration) { c.EnableHistoryCleanup = false }},
		{"more days kept", nil, func(c *configuration) { c.HistoryDays = 365 }},
		{"a channel taken off the list", listed, func(c *configuration) { c.HistoryChannels = "team-a/alpha" }},
		{"all channels to all but one", func(c *configuration) { c.HistoryChannels = "team-a/beta" }, func(c *configuration) { c.HistoryScope = historyScopeExcept }},
		{"direct messages switched off", func(c *configuration) { c.HistoryDMs = true }, func(c *configuration) { c.HistoryDMs = false }},
		{"the thread rule switched on", func(c *configuration) { c.HistoryKeepPinnedThreads = false }, func(c *configuration) { c.HistoryKeepPinnedThreads = true }},
		{"files left on disk", nil, func(c *configuration) { c.HistoryFiles = historyFilesKeep }},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newHistoryScene(t, twoChannelsOfOldPosts())
			if c.start != nil {
				s.configure(c.start)
			}
			s.countAndConfirm()

			saveDuringTheRun(s, 3, c.edit)
			s.runNight(time.Date(2026, 12, 22, 3, 5, 0, 0, time.UTC))

			require.LessOrEqual(t, len(s.table.deletes), 3, "nothing goes after the save: %v", s.table.deletes)
			for _, id := range []string{"a3", "a4", "b0", "b1", "b2", "b3", "b4"} {
				require.True(t, s.table.live(id), "%s stays", id)
			}

			runs := s.runs()
			require.Len(t, runs, 1)
			require.False(t, runs[0].Finished)
			require.Equal(t, historyStopSettings, runs[0].Stopped)
			require.Contains(t, s.told[0], "It stopped because the settings changed. The next run carries on from there.")

			var cursor historyCursor
			found, err := s.p.readHistoryJSON(kvHistoryCursor, &cursor)
			require.NoError(t, err)
			require.True(t, found, "it keeps its place, as for a pause")
			require.Equal(t, "ch-a", cursor.Channel)
		})
	}
}

func TestARunStopsWhenTheConfirmationIsGoneOrNewer(t *testing.T) {
	for _, c := range []struct {
		name string
		edit func(s *historyScene)
	}{
		// Another node handled the save that voided it.
		{"voided", func(s *historyScene) { require.Nil(t, s.p.API.KVDelete(kvHistoryConfirm)) }},
		{"confirmed again", func(s *historyScene) {
			confirmation, err := s.p.historyConfirmationNow()
			require.NoError(t, err)
			confirmation.At++
			require.NoError(t, s.p.writeHistoryJSON(kvHistoryConfirm, confirmation))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newHistoryScene(t, twoChannelsOfOldPosts())
			s.countAndConfirm()

			seen := 0
			s.table.beforeRecheck = func(historyStep) {
				seen++
				if seen == 3 {
					c.edit(s)
				}
			}
			s.runNight(time.Date(2026, 12, 22, 3, 5, 0, 0, time.UTC))

			require.LessOrEqual(t, len(s.table.deletes), 3)
			require.True(t, s.table.live("b0"))
			require.Equal(t, historyStopSettings, s.runs()[0].Stopped)
		})
	}
}

func TestNoRunStartsRightAfterThePluginDoes(t *testing.T) {
	s := newHistoryScene(t, townTable())
	s.countAndConfirm()
	h := s.p.historyState()

	night := time.Date(2026, 12, 22, 3, 5, 0, 0, time.UTC)
	h.up = func() time.Duration { return time.Minute }
	s.runNight(night)
	require.Empty(t, s.table.deletes)
	require.Empty(t, s.runs(), "nothing is refused either")
	require.Equal(t, night.Add(14*time.Minute).UnixMilli(), s.p.historyStatusNow().NextRun, "the card knows")

	h.up = func() time.Duration { return historySettle }
	s.runNight(night.Add(14 * time.Minute))
	require.NotEmpty(t, s.table.deletes)

	// The time since the start is by a clock that nobody sets.
	p := &Plugin{}
	h = p.historyState()
	h.schedule = func(cluster.JobPluginAPI, func()) (clipsJob, error) { return nil, nil }
	h.now = func() time.Time { return time.Now().AddDate(1, 0, 0) }
	p.startHistory()
	defer p.stopHistory()
	require.Less(t, h.up(), historySettle)
}

func TestAClockAheadDeletesNothing(t *testing.T) {
	table := &fakeHistoryTable{}
	table.channel("ch-a", "team-a", "alpha", "O")
	table.post(historyPost{ID: "recent", ChannelID: "ch-a", CreateAt: daysBefore(2)})
	table.post(historyPost{ID: "recent2", ChannelID: "ch-a", CreateAt: daysBefore(1)})
	s := newHistoryScene(t, table)
	s.countAndConfirm()

	// The clock jumps a year forward. The plugin's own bot posted since
	// (its message about a run), which says nothing about the clock.
	ahead := time.Date(2027, 12, 22, 3, 5, 0, 0, time.UTC)
	table.post(historyPost{ID: "bot-said", ChannelID: "ch-dm-bot", CreateAt: ahead.Add(-24 * time.Hour).UnixMilli()})
	table.authors = map[string]string{"bot-said": "uid-bot"}
	s.runNight(ahead)
	s.runNight(ahead.Add(10 * time.Minute))

	require.Empty(t, table.deletes, "a two-day-old message is not taken as a year old")
	runs := s.runs()
	require.Len(t, runs, 1, "said once a night")
	require.Equal(t, historyClockAhead, runs[0].NotStarted)
	require.Equal(t, "History cleanup did not start on the night of 2027-12-22. Nobody has posted for longer than the cleanup keeps, so the server's clock is taken to be ahead. Check the server's clock.", s.told[0])
	require.Empty(t, s.kv[kvHistoryNight], "the night a year ahead is not taken")

	// The clock is put right: a day after that a night runs.
	table.post(historyPost{ID: "old-later", ChannelID: "ch-a", CreateAt: daysBefore(40)})
	s.runNight(time.Date(2026, 12, 22, 3, 5, 0, 0, time.UTC))
	require.Empty(t, table.deletes)
	require.Equal(t, historyClockGap, s.runs()[0].NotStarted)
	s.runNight(time.Date(2026, 12, 23, 3, 5, 0, 0, time.UTC))
	require.Equal(t, []string{"old-later"}, table.deletes)
	require.True(t, s.runs()[0].Finished)
}

// A message that carries a later time than the clock, from a day the clock was
// ahead, is no sign that the clock is right.
func TestAMessageDatedLaterIsNotTheNewest(t *testing.T) {
	table := townTable()
	table.post(historyPost{ID: "dated-later", ChannelID: "ch-elsewhere", CreateAt: daysBefore(-300)})
	s := newHistoryScene(t, table)
	s.countAndConfirm()

	s.runNight(time.Date(2027, 2, 10, 3, 5, 0, 0, time.UTC))
	require.Empty(t, table.deletes)
	require.Len(t, s.runs(), 1)
	require.Equal(t, historyClockAhead, s.runs()[0].NotStarted)
}

// looked lets the job look at a moment, and is the looks kept.
func (s *historyScene) looked(at time.Time) historyLooks {
	s.t.Helper()

	s.at(at)
	looks, err := s.p.historyLooked(at)
	require.NoError(s.t, err)

	return looks
}

// Nobody saw the time pass, so it may not have: the server was off, or its
// clock was changed. Then there is a day to notice.
func TestAGapBetweenLooksHoldsUpRunsForADay(t *testing.T) {
	const told = "The server or the plugin was off for more than a day, or the server's clock was changed by as much. No run starts until a day later. Check the server's clock."
	night := time.Date(2026, 12, 22, 3, 5, 0, 0, time.UTC)

	t.Run("a clock ahead by less than the days kept", func(t *testing.T) {
		table := townTable()
		s := newHistoryScene(t, table)
		s.configure(func(c *configuration) { c.HistoryDays = historyMinDays })
		s.countAndConfirm()
		s.looked(historyStart.Add(time.Hour))

		// Six days ahead, a message of two days ago looks eight days old,
		// and somebody has posted since.
		ahead := night.AddDate(0, 0, 6)
		table.post(historyPost{ID: "since", ChannelID: "ch-elsewhere", CreateAt: ahead.Add(-time.Minute).UnixMilli()})
		s.runNight(ahead)
		s.runNight(ahead.Add(10 * time.Minute))
		require.Empty(t, table.deletes)
		require.Len(t, s.runs(), 1, "said once a night")
		require.Equal(t, told, s.runs()[0].NotStarted)
		require.Equal(t, []string{"History cleanup did not start on the night of 2026-12-28. " + told}, s.told)
		require.Empty(t, s.kv[kvHistoryNight], "the night ahead is not taken")

		// Put right, it is another gap, and a day after it all goes on.
		s.runNight(night)
		require.Empty(t, table.deletes)
		require.Equal(t, time.Date(2026, 12, 23, 3, 5, 0, 0, time.UTC).UnixMilli(), s.p.historyStatusNow().NextRun, "the card knows")
		s.runNight(night.AddDate(0, 0, 1))
		require.Equal(t, []string{"p-old", "t1", "t3-r1"}, table.deletes)
		require.True(t, table.live("p-new"))
	})

	t.Run("a server that was off", func(t *testing.T) {
		s := newHistoryScene(t, townTable())
		s.countAndConfirm()
		s.looked(historyStart)

		// The first look comes in the middle of the night's two hours: what
		// is left of the next night's is enough for a run.
		s.runNight(night.AddDate(0, 0, 2).Add(time.Hour))
		require.Len(t, s.runs(), 1)
		s.runNight(night.AddDate(0, 0, 3))
		require.Empty(t, s.table.deletes)
		require.Len(t, s.runs(), 1, "a night that may still have its run is not refused")
		require.Equal(t, night.AddDate(0, 0, 3).Add(time.Hour).UnixMilli(), s.p.historyStatusNow().NextRun, "the card knows")
		s.runNight(night.AddDate(0, 0, 3).Add(time.Hour))
		require.NotEmpty(t, s.table.deletes)
	})

	t.Run("the card before the first look after a gap", func(t *testing.T) {
		s := newHistoryScene(t, townTable())
		s.countAndConfirm()
		s.looked(historyStart)
		s.at(night.AddDate(0, 0, 2))
		require.Equal(t, night.AddDate(0, 0, 3).UnixMilli(), s.p.historyStatusNow().NextRun)
	})

	t.Run("a clock set back during the wait", func(t *testing.T) {
		at := func(hours int) int64 { return historyStart.Add(time.Duration(hours) * time.Hour).UnixMilli() }
		looks := historyLooks{Looked: at(0)}
		looks.look(at(72))
		require.Equal(t, historyLooks{Looked: at(72), Since: at(72)}, looks)
		looks.look(at(60))
		require.Equal(t, historyLooks{Looked: at(60), Since: at(60)}, looks, "the wait never begins ahead of the clock")
	})

	t.Run("a server that is off no longer than a day", func(t *testing.T) {
		s := newHistoryScene(t, townTable())
		s.countAndConfirm()
		s.looked(night.Add(-24 * time.Hour))
		s.runNight(night)
		require.NotEmpty(t, s.table.deletes)
	})

	t.Run("a clock put right by a few hours", func(t *testing.T) {
		s := newHistoryScene(t, townTable())
		s.countAndConfirm()
		s.looked(night.Add(9 * time.Hour))
		s.runNight(night)
		require.NotEmpty(t, s.table.deletes)
		require.Equal(t, night.UnixMilli(), s.looked(night).Looked, "the look ahead is not kept")
	})

	t.Run("a clock put right soon after the start", func(t *testing.T) {
		s := newHistoryScene(t, townTable())
		s.countAndConfirm()
		s.looked(night.Add(-time.Hour))
		s.p.historyState().up = func() time.Duration { return time.Minute }
		s.runNight(night.AddDate(-1, 0, 0))
		s.p.historyState().up = func() time.Duration { return historySettle }
		s.runNight(night)
		require.NotEmpty(t, s.table.deletes)
	})

	t.Run("looks while the cleanup is off", func(t *testing.T) {
		s := newHistoryScene(t, townTable())
		s.configure(func(c *configuration) { c.EnableHistoryCleanup = false })
		for day := range 3 {
			s.runNight(night.AddDate(0, 0, day))
		}
		s.at(night.AddDate(0, 0, 2).Add(time.Hour))
		s.configure(func(c *configuration) { c.EnableHistoryCleanup = true })
		s.countAndConfirm()
		s.runNight(night.AddDate(0, 0, 3))
		require.NotEmpty(t, s.table.deletes, "being switched off is no gap")
	})

	t.Run("a look is written once an hour", func(t *testing.T) {
		s := newHistoryScene(t, townTable())
		for minutes := range 7 {
			s.looked(historyStart.Add(time.Duration(minutes) * 10 * time.Minute))
		}
		require.Equal(t, 2, s.faults.writes[kvHistoryLooks])
	})

	t.Run("a store that does not answer", func(t *testing.T) {
		s := newHistoryScene(t, townTable())
		s.countAndConfirm()
		for _, fails := range []map[string]bool{s.faults.readFails, s.faults.writeFails} {
			fails[kvHistoryLooks] = true
			s.runNight(night)
			require.Empty(t, s.table.deletes)
			require.Empty(t, s.runs())
			delete(fails, kvHistoryLooks)
		}
		s.runNight(night)
		require.NotEmpty(t, s.table.deletes)
	})
}

// A day is not enough for a gap of more than a week: a clock that far ahead
// may stay so for days, and then every message looks old.
func TestALongGapBetweenLooksVoidsTheConfirmation(t *testing.T) {
	const reason = "the server or the plugin was off for more than a week, or the server's clock was changed by as much"
	night := time.Date(2026, 12, 22, 3, 5, 0, 0, time.UTC)
	confirmed := func(t *testing.T) (*historyScene, historyStatus) {
		s := newHistoryScene(t, townTable())
		status := s.countAndConfirm()
		s.looked(historyStart.Add(time.Hour))

		return s, status
	}

	t.Run("a clock a year ahead for days", func(t *testing.T) {
		s, first := confirmed(t)
		for day := range 4 {
			ahead := night.AddDate(1, 0, day)
			s.table.post(historyPost{ID: fmt.Sprintf("since-%d", day), ChannelID: "ch-elsewhere", CreateAt: ahead.Add(-time.Minute).UnixMilli()})
			s.runNight(ahead)
		}
		require.Empty(t, s.table.deletes)
		require.Empty(t, s.runs())
		require.Equal(t, []string{"History cleanup's confirmation was voided because " + reason + ". Check the server's clock. Nothing is deleted until you count and confirm again."}, s.told)

		status := s.p.historyStatusNow()
		require.Nil(t, status.Confirmation)
		require.Equal(t, reason, status.Voided.Reason)
		require.Zero(t, status.NextRun)
		body, _ := json.Marshal(historyConfirmRequest{StartedAt: first.Count.StartedAt})
		recorder, _ := s.call(s.p.handleHistoryConfirm, http.MethodPost, string(body), historyAdmin)
		require.Equal(t, http.StatusConflict, recorder.Code, recorder.Body.String())

		// Put right and confirmed anew, it goes on after a day.
		s.runNight(night)
		s.at(night.Add(time.Hour))
		s.countAndConfirm()
		s.runNight(night.AddDate(0, 0, 1))
		require.Equal(t, []string{"p-old", "t1", "t3-r1"}, s.table.deletes)
	})

	t.Run("a confirmation made while the clock was ahead", func(t *testing.T) {
		s := newHistoryScene(t, townTable())
		s.looked(night.AddDate(1, 0, 0))
		s.countAndConfirm()
		s.runNight(night)
		status := s.p.historyStatusNow()
		require.Nil(t, status.Confirmation)
		require.Equal(t, reason, status.Voided.Reason)

		body, _ := json.Marshal(historyConfirmRequest{StartedAt: status.Count.StartedAt})
		recorder, _ := s.call(s.p.handleHistoryConfirm, http.MethodPost, string(body), historyAdmin)
		require.Equal(t, http.StatusConflict, recorder.Code, "its count goes with it")
		require.Contains(t, recorder.Body.String(), historyRefuseOldCount)
		s.at(night.Add(time.Hour))
		s.countAndConfirm()
	})

	t.Run("a week is not more than a week", func(t *testing.T) {
		s, _ := confirmed(t)
		s.runNight(historyStart.Add(time.Hour).AddDate(0, 0, historyMinDays))
		require.NotNil(t, s.p.historyStatusNow().Confirmation)
	})

	// The confirmation is dated within a week of the clock then.
	t.Run("a clock put right after more than a week ahead", func(t *testing.T) {
		s := newHistoryScene(t, townTable())
		ahead := night.AddDate(0, 0, 8)
		s.looked(ahead)
		s.countAndConfirm()
		for day := range 6 {
			s.looked(ahead.AddDate(0, 0, day+1))
		}
		s.runNight(ahead.AddDate(0, 0, 6-12))
		status := s.p.historyStatusNow()
		require.Nil(t, status.Confirmation)
		require.Equal(t, reason, status.Voided.Reason)
		require.Len(t, s.told, 1)
	})

	t.Run("a confirmation made after the last look that was written", func(t *testing.T) {
		s := newHistoryScene(t, townTable())
		s.looked(historyStart)
		s.at(historyStart.Add(30 * time.Minute))
		first := s.countAndConfirm()
		s.runNight(historyStart.AddDate(0, 0, historyMinDays).Add(10 * time.Minute))
		require.Nil(t, s.p.historyStatusNow().Confirmation)

		s.at(historyStart.Add(2 * time.Hour))
		body, _ := json.Marshal(historyConfirmRequest{StartedAt: first.Count.StartedAt})
		recorder, _ := s.call(s.p.handleHistoryConfirm, http.MethodPost, string(body), historyAdmin)
		require.Equal(t, http.StatusConflict, recorder.Code, "its count goes with it")
	})

	t.Run("a confirmation made since stands", func(t *testing.T) {
		s, _ := confirmed(t)
		s.at(night.AddDate(0, 0, 10).Add(-time.Hour))
		again := s.countAndConfirm()
		s.runNight(night.AddDate(0, 0, 10))
		status := s.p.historyStatusNow()
		require.NotNil(t, status.Confirmation)
		require.Equal(t, again.Confirmation.At, status.Confirmation.At)
		require.Empty(t, s.table.deletes)
		s.runNight(night.AddDate(0, 0, 11))
		require.NotEmpty(t, s.table.deletes)
	})

	t.Run("a void that cannot be written", func(t *testing.T) {
		s, _ := confirmed(t)
		s.faults.writeFails[kvHistoryVoided] = true
		for day := range 3 {
			s.runNight(night.AddDate(1, 0, day))
		}
		require.Empty(t, s.table.deletes)
		require.Empty(t, s.told)
		require.NotNil(t, s.p.historyStatusNow().Confirmation)

		delete(s.faults.writeFails, kvHistoryVoided)
		s.runNight(night.AddDate(1, 0, 3))
		require.Nil(t, s.p.historyStatusNow().Confirmation)
		require.Len(t, s.told, 1)
	})
}

func TestQuietNightsInARowTellTheAdminOnce(t *testing.T) {
	table := &fakeHistoryTable{}
	table.channel("ch-a", "team-a", "alpha", "O")
	table.channel("ch-games", "team-a", "games", "O")
	table.post(historyPost{ID: "old", ChannelID: "ch-a", CreateAt: daysBefore(40)})
	s := newHistoryScene(t, table)
	s.configure(func(c *configuration) { c.HistoryScope, c.HistoryChannels = historyScopeExcept, "team-a/games" })
	s.countAndConfirm()

	quiet := time.Date(2027, 12, 22, 3, 5, 0, 0, time.UTC)
	for night := 0; night < 3; night++ {
		s.runNight(quiet.AddDate(0, 0, night))
	}
	runs := s.runs()
	require.Len(t, runs, 3, "each quiet night is recorded")
	for _, run := range runs {
		require.Equal(t, historyClockAhead, run.NotStarted)
	}
	require.Len(t, s.told, 1, "the admin is told on the first")
	require.Contains(t, s.told[0], "the night of 2027-12-22")

	// A night that runs, because somebody has posted, ends the stretch; the
	// next quiet night, with that message gone again, is told.
	table.post(historyPost{ID: "awake", ChannelID: "ch-elsewhere", CreateAt: quiet.AddDate(0, 0, 2).UnixMilli()})
	s.runNight(quiet.AddDate(0, 0, 3))
	require.True(t, s.runs()[0].Finished)
	require.Len(t, s.told, 2)
	require.NoError(t, table.deletePost("awake", s.now().UnixMilli()))
	s.runNight(quiet.AddDate(0, 0, 4))
	require.Len(t, s.runs(), 5)
	require.Len(t, s.told, 3)
	require.Equal(t, "History cleanup did not start on the night of 2027-12-26. "+historyClockAhead, s.told[2])

	// A new confirmation, by Bob and then by Bob again, starts a new
	// stretch: its first quiet night is told to the admin who confirmed.
	confirmAgain := func(by string, at time.Time) {
		confirmation, err := s.p.historyConfirmationNow()
		require.NoError(t, err)
		require.NotNil(t, confirmation)
		confirmation.By, confirmation.At = by, at.UnixMilli()
		require.NoError(t, s.p.writeHistoryJSON(kvHistoryConfirm, confirmation))
	}
	confirmAgain("uid-bob", quiet.AddDate(0, 0, 4).Add(time.Hour))
	s.runNight(quiet.AddDate(0, 0, 5))
	s.runNight(quiet.AddDate(0, 0, 6))
	require.Len(t, s.told, 4, "Bob is told once")
	require.Equal(t, "uid-bob", s.runs()[1].ConfirmedBy)
	require.Equal(t, "History cleanup did not start on the night of 2027-12-27. "+historyClockAhead, s.told[3])
	again := quiet.AddDate(0, 0, 6).Add(time.Hour)
	confirmAgain("uid-bob", again)
	s.runNight(quiet.AddDate(0, 0, 7))
	s.runNight(quiet.AddDate(0, 0, 8))
	require.Len(t, s.told, 5, "Bob's second confirmation is told once")
	require.Equal(t, "uid-bob", s.runs()[1].ConfirmedBy)
	require.Equal(t, "History cleanup did not start on the night of 2027-12-29. "+historyClockAhead, s.told[4])

	// A night refused for another reason ends the stretch too.
	rename := func(name string) {
		table.mu.Lock()
		defer table.mu.Unlock()
		for i := range table.chans {
			if table.chans[i].ID == "ch-games" {
				table.chans[i].Name = name
			}
		}
	}
	rename("games-archive")
	s.runNight(quiet.AddDate(0, 0, 9))
	require.Len(t, s.told, 6)
	require.NotEqual(t, historyClockAhead, s.runs()[0].NotStarted)
	require.Equal(t, again.UnixMilli(), s.runs()[0].ConfirmedAt, "every night's record keeps when its confirmation was made")
	require.Contains(t, s.told[5], `The line "team-a/games"`)
	rename("games")
	s.runNight(quiet.AddDate(0, 0, 10))
	require.Len(t, s.runs(), 11)
	require.Len(t, s.told, 7, "the quiet night after it is told")
	require.Equal(t, "History cleanup did not start on the night of 2028-01-01. "+historyClockAhead, s.told[6])
}

func TestAClockSetBackStartsNoRunAndSaysSo(t *testing.T) {
	s := newHistoryScene(t, townTable())
	s.countAndConfirm()

	// A run under a clock a year ahead took the night of 2027-12-22.
	s.kv[kvHistoryNight] = []byte("2027-12-22")

	s.at(time.Date(2026, 12, 22, 2, 0, 0, 0, time.UTC))
	require.Zero(t, s.p.historyStatusNow().NextRun, "no run is promised before the night taken")

	s.runNight(time.Date(2026, 12, 22, 3, 5, 0, 0, time.UTC))
	s.runNight(time.Date(2026, 12, 22, 3, 15, 0, 0, time.UTC))
	s.runNight(time.Date(2026, 12, 23, 3, 5, 0, 0, time.UTC))

	require.Empty(t, s.table.deletes)
	runs := s.runs()
	require.Len(t, runs, 1, "said once for the night taken")
	require.Equal(t, "The night of 2027-12-22 already had its run, and this night is earlier: the server's clock, or the cleanup's hour or zone, changed. No run starts until that night is over.", runs[0].NotStarted)
	require.Equal(t, "2026-12-22", runs[0].Night)
	require.Equal(t, "2027-12-22", string(s.kv[kvHistoryNight]))
}

func TestAClockSetBackBeforeTheLastRunStartsNoRun(t *testing.T) {
	s := newHistoryScene(t, townTable())
	s.countAndConfirm()

	// The last run started on the night of the 23rd; the clock now reads
	// the 22nd, and the night stored is older still.
	s.p.recordHistoryRun(historyRunRecord{Night: "2026-12-23", Start: time.Date(2026, 12, 23, 3, 5, 0, 0, time.UTC).UnixMilli(), Finished: true, Tally: historyTally{Channels: []historyChannelTally{}}})
	s.told = nil

	s.runNight(time.Date(2026, 12, 22, 3, 5, 0, 0, time.UTC))

	require.Empty(t, s.table.deletes)
	runs := s.runs()
	require.Len(t, runs, 2)
	require.Equal(t, "The server's clock reads earlier than the start of the last run, on the night of 2026-12-23. No run starts until the clock is past it. Check the server's clock.", runs[0].NotStarted)
}

func TestALookNotedAheadOfTheClockHoldsUpNoLook(t *testing.T) {
	now := historyStart
	require.Zero(t, historyNextLook(now, cluster.JobMetadata{LastFinished: now.AddDate(1, 0, 0)}))
	require.Equal(t, 9*time.Minute, historyNextLook(now, cluster.JobMetadata{LastFinished: now.Add(-time.Minute)}))
	require.Equal(t, 11*time.Minute, historyNextLook(now, cluster.JobMetadata{LastFinished: now.Add(time.Minute)}))

	// The job itself goes by it.
	p, kv := kvBackedPlugin()
	last, err := json.Marshal(cluster.JobMetadata{LastFinished: time.Now().AddDate(1, 0, 0)})
	require.NoError(t, err)
	kv["cron_"+historyJob] = last
	looked := make(chan struct{}, 1)
	job, err := newHistoryRuntime().schedule(p.API, func() { looked <- struct{}{} })
	require.NoError(t, err)
	select {
	case <-looked:
	case <-time.After(5 * time.Second):
		t.Error("the job does not look")
	}
	require.NoError(t, job.Close())
}

func TestTheCountSaysHowManyChannelsLoseMessages(t *testing.T) {
	table := &fakeHistoryTable{}
	for i := 0; i < 60; i++ {
		id := fmt.Sprintf("ch-%02d", i)
		table.channel(id, "team-a", fmt.Sprintf("c%02d", i), "O")
		table.post(historyPost{ID: "p-" + id, ChannelID: id, CreateAt: daysBefore(50)})
	}
	// Two direct messages: one line of the list, two channels.
	table.channel("dm-1", "", "uid-alice__uid-bob", "D").channel("dm-2", "", "uid-carol__uid-dave", "D")
	table.post(historyPost{ID: "dm-old-1", ChannelID: "dm-1", CreateAt: daysBefore(50)})
	table.post(historyPost{ID: "dm-old-2", ChannelID: "dm-2", CreateAt: daysBefore(50)})
	// Several old threads in a channel count it once.
	for i := 1; i < 5; i++ {
		table.post(historyPost{ID: fmt.Sprintf("p-ch-00-%d", i), ChannelID: "ch-00", CreateAt: daysBefore(50) + int64(i)})
	}
	table.post(historyPost{ID: "p-ch-01-1", ChannelID: "ch-01", CreateAt: daysBefore(49)})
	table.post(historyPost{ID: "dm-old-1b", ChannelID: "dm-1", CreateAt: daysBefore(49)})
	s := newHistoryScene(t, table)
	s.configure(func(c *configuration) { c.HistoryDMs = true })

	status := s.countAndConfirm()
	require.Equal(t, 68, status.Count.Tally.Messages)
	require.Equal(t, 62, status.Count.Tally.ChannelCount)
	require.Len(t, status.Count.Tally.Channels, historyMostChannels, "the list names the 50 with the most")

	s.runNight(time.Date(2026, 12, 22, 3, 5, 0, 0, time.UTC))
	require.Equal(t, 62, s.runs()[0].Tally.ChannelCount)
}
