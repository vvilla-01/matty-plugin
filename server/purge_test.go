package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/mattermost/mattermost/server/public/pluginapi/cluster"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// Database cleanup (purge.go): when a night's run starts, what it removes and
// what it never does, what goes wrong and who is told. The database is a table
// in memory (purge_fake_test.go); purge_e2e_test.go holds the SQL to the same
// rules.

// purgeStart is the scene's clock at the start: noon, with runs at 03:00.
var purgeStart = time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

type purgeScene struct {
	*historyScene
	purge  *fakePurgeTable
	sent   []ntfyNotice
	waited time.Duration
	waits  int

	// up is how long the plugin has been running, and elapsed the clock that
	// nobody sets: look moves it on.
	up      time.Duration
	elapsed time.Duration

	// inUse is the file storage directory Mattermost started with, when the
	// settings have named another since.
	inUse string
}

func newPurgeScene(t *testing.T) *purgeScene {
	t.Helper()

	return newPurgeSceneOn(t, &fakePurgeTable{stuck: map[string]bool{}}, map[string][]byte{}, &kvFaults{readFails: map[string]bool{}, writeFails: map[string]bool{}, writes: map[string]int{}}, t.TempDir())
}

// newPurgeSceneOn is a node over a store and a database that others may share.
func newPurgeSceneOn(t *testing.T, table *fakePurgeTable, kv map[string][]byte, faults *kvFaults, root string) *purgeScene {
	t.Helper()

	s := &purgeScene{historyScene: newHistorySceneShared(t, &fakeHistoryTable{}, kv, faults, root), purge: table, up: time.Hour}
	s.api.On("GetUsers", mock.Anything).Return([]*model.User{{Id: historyAdmin, Username: "victor", Roles: "system_user system_admin"}}, (*model.AppError)(nil)).Maybe()
	for pairs := range 5 {
		args := []any{mock.Anything}
		for range pairs * 2 {
			args = append(args, mock.Anything)
		}
		s.api.On("LogWarn", args...).Return().Maybe()
	}
	s.at(purgeStart)
	s.configure(func(c *configuration) {
		c.EnableHistoryCleanup = false
		c.EnableDatabaseCleanup = true
		c.DatabaseCleanupDays = 7
	})

	r := s.p.purges()
	r.now = s.now
	r.wait = func(ctx context.Context, d time.Duration) bool {
		s.waits++
		s.waited += d
		return ctx.Err() == nil
	}
	r.pause = func(time.Duration) {}
	r.up = func() time.Duration { return s.up }
	r.elapsed = func() time.Duration { return s.elapsed }
	r.marked = func(*Plugin) (string, error) { return purgeMarked(cmp.Or(s.inUse, s.root)), nil }
	r.store = func(*Plugin) (purgeStore, error) { return s.purge, nil }
	r.schedule = func(cluster.JobPluginAPI, func()) (clipsJob, error) { return nil, nil }
	r.send = func(_ *Plugin, notice ntfyNotice) { s.sent = append(s.sent, notice) }

	// The save that switched it on.
	s.p.purgeConfigured()

	return s
}

// ago is so many days before the scene starts.
func (s *purgeScene) ago(days int) int64 {
	return purgeStart.AddDate(0, 0, -days).UnixMilli()
}

// look is the job's look at that time, after the ones it had on the way there.
func (s *purgeScene) look(at time.Time) {
	pass := func(to time.Time) {
		s.elapsed += max(0, to.Sub(s.now()))
		s.at(to)
	}
	for next := s.now().Add(time.Hour); next.Before(at); next = next.Add(time.Hour) {
		if next.Hour() != 3 && next.Hour() != 4 {
			pass(next)
			_, err := s.p.purgeLooked(s.p.getConfiguration())
			require.NoError(s.t, err)
		}
	}
	pass(at)
	s.p.purgeTick(context.Background())
}

// night is 03:00 so many nights after the scene starts; the first is 1.
func night(n int) time.Time {
	return time.Date(2026, 12, 21+n, 3, 0, 0, 0, time.UTC)
}

func (s *purgeScene) log() []purgeRecord {
	runs, err := s.p.purgeRuns()
	require.NoError(s.t, err)

	return runs
}

func (s *purgeScene) resave(edit func(*configuration)) {
	s.configure(edit)
	s.p.purgeConfigured()
}

// save is a save of the settings, as OnConfigurationChange takes it, with the
// state not told yet.
func (s *purgeScene) save(edit func(*configuration)) {
	previous := *s.p.getConfiguration()
	cfg := previous
	edit(&cfg)
	s.p.purgeSwitchedOn(&previous, &cfg)
	s.configure(edit)
}

func (s *purgeScene) offAndOn() {
	s.save(func(c *configuration) { c.EnableDatabaseCleanup = false })
	s.save(func(c *configuration) { c.EnableDatabaseCleanup = true })
}

func (s *purgeScene) store(path, content string) {
	full := filepath.Join(s.root, path)
	require.NoError(s.t, os.MkdirAll(filepath.Dir(full), 0o750))
	require.NoError(s.t, os.WriteFile(full, []byte(content), 0o600))
}

func (s *purgeScene) stored(path string) bool {
	_, err := os.Lstat(filepath.Join(s.root, path))

	return err == nil
}

func TestNothingIsRemovedUntilADayAfterItIsSwitchedOn(t *testing.T) {
	s := newPurgeScene(t)
	s.purge.post(fakePurgePost{ID: "old", DeleteAt: s.ago(30)})

	s.look(night(1))
	require.Equal(t, "old", s.purge.ids(), "03:00 is fifteen hours after the save")
	require.Empty(t, s.log())

	s.look(night(2))
	require.Empty(t, s.purge.ids())
	require.Len(t, s.log(), 1)
	require.Equal(t, 1, s.log()[0].Messages)
}

func TestNothingIsRemovedWhileItIsOff(t *testing.T) {
	s := newPurgeScene(t)
	s.purge.post(fakePurgePost{ID: "old", DeleteAt: s.ago(30)})
	s.resave(func(c *configuration) { c.EnableDatabaseCleanup = false })
	for n := 1; n < 5; n++ {
		s.look(night(n))
	}
	require.Equal(t, "old", s.purge.ids())
	require.Empty(t, s.log())
	require.Empty(t, s.sent)

	require.False(t, (&configuration{}).EnableDatabaseCleanup)
	require.Equal(t, false, manifestDefaults(t)["EnableDatabaseCleanup"])
}

func TestAChangeThatRemovesMoreStartsTheDayAgain(t *testing.T) {
	for name, change := range map[string]func(*purgeScene){
		"off and on again": func(s *purgeScene) {
			s.resave(func(c *configuration) { c.EnableDatabaseCleanup = false })
			s.resave(func(c *configuration) { c.EnableDatabaseCleanup = true })
		},
		"fewer days":     func(s *purgeScene) { s.resave(func(c *configuration) { c.DatabaseCleanupDays = 2 }) },
		"the files, too": func(s *purgeScene) { s.resave(func(c *configuration) { c.HistoryFiles = historyFilesRemove }) },
	} {
		t.Run(name, func(t *testing.T) {
			s := newPurgeScene(t)
			s.resave(func(c *configuration) { c.HistoryFiles = historyFilesKeep })
			s.look(night(3).Add(-time.Hour))
			s.purge.post(fakePurgePost{ID: "old", DeleteAt: s.ago(30)})
			change(s)
			s.look(night(3))
			require.Equal(t, "old", s.purge.ids())
			s.look(night(4))
			require.Empty(t, s.purge.ids())
		})
	}

	// More days, or files that stay after all, remove less.
	s := newPurgeScene(t)
	s.look(night(3).Add(-time.Hour))
	s.purge.post(fakePurgePost{ID: "old", DeleteAt: s.ago(30)})
	s.resave(func(c *configuration) { c.DatabaseCleanupDays, c.HistoryFiles = 9, historyFilesKeep })
	s.look(night(3))
	require.Empty(t, s.purge.ids())
}

// A clock that jumps ahead makes every message look long deleted. So does
// nothing else than time that nobody saw pass, and then there is a day to notice.
func TestAClockThatJumpsAheadRemovesNothingForADay(t *testing.T) {
	s := newPurgeScene(t)
	s.look(night(2))
	s.purge.post(fakePurgePost{ID: "recent", DeleteAt: night(2).UnixMilli()})

	s.at(night(300))
	s.p.purgeTick(context.Background())
	require.Equal(t, "recent", s.purge.ids())
	require.Len(t, s.log(), 1)

	// Set right again, all goes on as before.
	s.look(night(3))
	require.Len(t, s.log(), 1, "a day from the look on which the clock was right again")
	s.look(night(4))
	require.Len(t, s.log(), 2)
	require.Equal(t, "recent", s.purge.ids(), "deleted two days ago")
	s.look(night(9).Add(time.Minute))
	require.Empty(t, s.purge.ids())
}

// Nor is a message removed soon after the server was off for more than a day,
// which looks the same.
func TestAServerThatWasOffWaitsForADay(t *testing.T) {
	s := newPurgeScene(t)
	s.look(night(2))
	s.purge.post(fakePurgePost{ID: "old", DeleteAt: s.ago(30)})
	s.at(night(4).Add(time.Hour))
	s.p.purgeTick(context.Background())
	require.Equal(t, "old", s.purge.ids())
	s.look(night(6))
	require.Empty(t, s.purge.ids())
}

// A server that starts with its clock behind, or a little ahead, has it set
// right soon after. Neither brings a run forward, nor gives a night two of
// them, nor two reports.
func TestAClockThatIsWrongAtTheStart(t *testing.T) {
	s := newPurgeScene(t)
	s.purge.post(fakePurgePost{ID: "old", DeleteAt: s.ago(30)})
	s.at(purgeStart.Add(-10 * time.Hour))
	s.p.purgeTick(context.Background())
	s.at(purgeStart.Add(time.Hour))
	s.p.purgeTick(context.Background())
	s.look(night(1))
	require.Equal(t, "old", s.purge.ids(), "fifteen hours after it was switched on")
	s.look(night(2))
	require.Empty(t, s.purge.ids())
	require.Len(t, s.sent, 1)

	s.at(night(2).Add(-9 * time.Hour))
	s.p.purgeTick(context.Background())
	s.at(night(2).Add(30 * time.Minute))
	s.p.purgeTick(context.Background())
	require.Len(t, s.log(), 1)
	require.Len(t, s.sent, 1)

	// Eighteen hours ahead it is 03:00, and a message deleted this morning
	// looks a day old.
	s = newPurgeScene(t)
	s.resave(func(c *configuration) { c.DatabaseCleanupDays = 1 })
	s.look(night(3).Add(6 * time.Hour))
	runs := len(s.log())
	s.purge.post(fakePurgePost{ID: "recent", DeleteAt: night(3).UnixMilli()})
	s.up = time.Minute
	s.at(night(4).Add(time.Minute))
	s.p.purgeTick(context.Background())
	require.Equal(t, "recent", s.purge.ids())
	_, status := s.status(historyAdmin)
	require.Equal(t, night(4).Add(15*time.Minute).UnixMilli(), status.NextRun, "the card knows")

	s.up = purgeSettle
	s.at(night(4).Add(15 * time.Minute))
	s.p.purgeTick(context.Background())
	require.Empty(t, s.purge.ids(), "the clock was right after all")
	require.Len(t, s.log(), runs+1)
}

// A day that begins with the clock behind is a day all the same, by the clock
// that nobody sets.
func TestAWaitThatBeginsWithTheClockBehind(t *testing.T) {
	for name, begin := range map[string]func(*purgeScene){
		"switched on": func(s *purgeScene) { s.offAndOn() },
		"another storage": func(s *purgeScene) {
			require.NoError(s.t, os.Remove(filepath.Join(s.root, manifestID, purgeMark)))
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newPurgeScene(t)
			s.look(night(3).Add(-time.Hour))
			s.purge.post(fakePurgePost{ID: "old", DeleteAt: s.ago(30)})
			s.at(s.now().Add(-13 * time.Hour))
			begin(s)
			s.p.purgeTick(context.Background())
			s.at(night(3).Add(-time.Hour))
			_, status := s.status(historyAdmin)
			require.Equal(t, night(4).UnixMilli(), status.NextRun, "the card knows")
			s.look(night(3))
			require.Equal(t, "old", s.purge.ids())
			s.elapsed += 11 * time.Hour
			s.at(night(3).Add(11 * time.Hour))
			s.resave(func(c *configuration) { c.HistoryHour = 14 })
			s.p.purgeTick(context.Background())
			require.Equal(t, "old", s.purge.ids(), "a day after it was switched on, as the clock had it")
			s.look(night(4).Add(11 * time.Hour))
			require.Empty(t, s.purge.ids())
		})
	}
}

// The end of the two hours is by the clock at the start, and so is what is due.
func TestARunEndsWhenTheClockIsSetBack(t *testing.T) {
	s := newPurgeScene(t)
	for i := range 450 {
		s.purge.post(fakePurgePost{ID: fmt.Sprintf("m%03d", i), DeleteAt: s.ago(30)})
	}
	s.look(night(2).Add(-time.Hour))
	s.purge.onRemove = func([]string) {
		s.purge.onRemove = nil
		s.at(night(2).Add(-18 * time.Hour))
	}
	s.at(night(2))
	s.p.purgeTick(context.Background())
	run := s.log()[0]
	require.Equal(t, purgeStopClock, run.Stopped)
	require.Equal(t, 200, run.Messages)

	// Not for the little that a clock is put right by now and again.
	s = newPurgeScene(t)
	s.purge.post(fakePurgePost{ID: "old", DeleteAt: s.ago(30)})
	s.look(night(2).Add(-time.Hour))
	s.purge.onRemove = func([]string) { s.at(night(2).Add(-50 * time.Second)) }
	s.at(night(2))
	s.p.purgeTick(context.Background())
	require.True(t, s.log()[0].Finished)
}

func TestTheDaysCountFromTheDelete(t *testing.T) {
	s := newPurgeScene(t)
	s.purge.
		post(fakePurgePost{ID: "seven", DeleteAt: night(2).AddDate(0, 0, -7).UnixMilli() - 1}).
		post(fakePurgePost{ID: "young", DeleteAt: night(2).AddDate(0, 0, -7).UnixMilli()})
	s.look(night(2))
	require.Equal(t, "young", s.purge.ids())
	s.look(night(3))
	require.Empty(t, s.purge.ids())

	for typed, days := range map[int]int{-3: 7, 0: 7, 1: 1, 2: 2, 40000: 36500} {
		require.Equal(t, days, (&configuration{DatabaseCleanupDays: typed}).purgeDays())
	}
	require.EqualValues(t, purgeDefaultDays, manifestDefaults(t)["DatabaseCleanupDays"])
}

func TestAMessageThatStandsNeverGoes(t *testing.T) {
	s := newPurgeScene(t)
	s.purge.
		post(fakePurgePost{ID: "live"}).
		post(fakePurgePost{ID: "live-reply", RootID: "live"}).
		post(fakePurgePost{ID: "live-reply-gone", RootID: "live", DeleteAt: s.ago(30)}).
		post(fakePurgePost{ID: "live-v1", OriginalID: "live", DeleteAt: s.ago(300)}).
		post(fakePurgePost{ID: "live-pinned", Pinned: true}).
		file("f-live", "live", "20260101/a.png", 0).
		file("f-edited-out", "live", "20260101/b.png", s.ago(300)).
		file("f-draft", "", "20260101/c.png", 0)
	s.store("20260101/a.png", "a")
	s.store("20260101/b.png", "b")
	s.store("20260101/c.png", "c")
	s.look(night(2))

	require.Equal(t, "live live-pinned live-reply live-v1", s.purge.ids(), "an older version stays with its message")
	require.Equal(t, "f-draft f-edited-out f-live", s.purge.fileIDs())
	require.True(t, s.stored("20260101/a.png") && s.stored("20260101/b.png") && s.stored("20260101/c.png"))
}

// Whatever marked it deleted: Mattermost keeps IsPinned on a deleted message.
func TestAPinnedMessageNeverGoesAndNorDoesItsThread(t *testing.T) {
	s := newPurgeScene(t)
	s.purge.
		post(fakePurgePost{ID: "pin", DeleteAt: s.ago(300), Pinned: true}).
		post(fakePurgePost{ID: "pin-reply", RootID: "pin", DeleteAt: s.ago(300)}).
		post(fakePurgePost{ID: "pin-v1", OriginalID: "pin", DeleteAt: s.ago(400)}).
		post(fakePurgePost{ID: "root", DeleteAt: s.ago(300)}).
		post(fakePurgePost{ID: "root-pin", RootID: "root", DeleteAt: s.ago(300), Pinned: true}).
		post(fakePurgePost{ID: "root-reply", RootID: "root", DeleteAt: s.ago(300)}).
		post(fakePurgePost{ID: "other", DeleteAt: s.ago(300)}).
		// Something else marked an old message deleted, and left the pinned
		// reply under it standing.
		post(fakePurgePost{ID: "torn", DeleteAt: s.ago(300)}).
		post(fakePurgePost{ID: "torn-pin", RootID: "torn", Pinned: true}).
		file("f-pin", "pin", "20260101/pin.png", s.ago(300)).
		file("f-other", "other", "20260101/pin.png", s.ago(300))
	s.store("20260101/pin.png", "pin")
	for n := 2; n < 6; n++ {
		s.look(night(n))
	}

	require.Equal(t, "pin pin-reply pin-v1 root root-pin root-reply torn torn-pin", s.purge.ids())
	require.Equal(t, "f-pin", s.purge.fileIDs())
	require.True(t, s.stored("20260101/pin.png"), "another message's file, but the pinned one's too")
	require.Equal(t, 2, s.log()[0].Pinned)
	require.Equal(t, 6, s.log()[0].Kept, "the torn thread's first message, too")
}

func TestAMessageUnderReviewStays(t *testing.T) {
	s := newPurgeScene(t)
	s.purge.
		post(fakePurgePost{ID: "flagged", DeleteAt: s.ago(300), Flagged: true}).
		post(fakePurgePost{ID: "flagged-reply", RootID: "flagged", DeleteAt: s.ago(300)})
	s.look(night(2))
	require.Equal(t, "flagged flagged-reply", s.purge.ids())
}

func TestAMessageGoesWithAllThatHangsOnIt(t *testing.T) {
	s := newPurgeScene(t)
	s.purge.
		post(fakePurgePost{ID: "root", DeleteAt: s.ago(30)}).
		post(fakePurgePost{ID: "reply", RootID: "root", DeleteAt: s.ago(30)}).
		post(fakePurgePost{ID: "reply-v1", RootID: "root", OriginalID: "reply", DeleteAt: s.ago(40)}).
		post(fakePurgePost{ID: "orphan-v1", OriginalID: "long gone", DeleteAt: s.ago(40)}).
		file("f-root", "root", "20260101/teams/x/one/photo.png", s.ago(30)).
		file("f-reply", "reply", "20260101/teams/x/two/text.txt", 0).
		file("f-orphan", "long gone", "20260101/teams/y/old.txt", s.ago(40)).
		file("f-bookmark", "", "bookmark/x.txt", s.ago(40))
	s.purge.files[0].Thumbnail, s.purge.files[0].Preview = "20260101/teams/x/one/photo_thumb.jpg", "20260101/teams/x/one/photo_preview.jpg"
	s.purge.files[3].Bookmarked = true
	s.purge.refs = append(s.purge.refs, fakePurgeRef{Table: 2, Post: "long gone"})
	s.store("20260101/teams/x/one/photo.png", "12345")
	s.store("20260101/teams/x/one/photo_thumb.jpg", "123")
	s.store("20260101/teams/x/one/photo_preview.jpg", "12")
	s.store("20260101/teams/x/two/text.txt", "1")
	s.store("20260102/other.txt", "stays")
	s.store("bookmark/x.txt", "stays")
	s.look(night(2))

	require.Equal(t, []string{"file f-bookmark"}, s.purge.left())
	run := s.log()[0]
	require.Equal(t, purgeTally{Messages: 2, Replies: 1, Versions: 2, Leftovers: 1, Records: 3, Files: 2, Bytes: 11}, run.purgeTally)
	require.True(t, run.Finished && run.FilesToo)
	require.False(t, s.stored("20260101"), "the folders are empty, and of a day long over")
	require.True(t, s.stored("20260102/other.txt") && s.stored("bookmark/x.txt"))
}

func TestFilesThatStayKeepTheirRecords(t *testing.T) {
	for name, change := range map[string]func(*purgeScene){
		"set to stay":   func(s *purgeScene) { s.resave(func(c *configuration) { c.HistoryFiles = historyFilesKeep }) },
		"other storage": func(s *purgeScene) { s.driver = model.ImageDriverS3 },
	} {
		t.Run(name, func(t *testing.T) {
			s := newPurgeScene(t)
			change(s)
			s.purge.
				post(fakePurgePost{ID: "old", DeleteAt: s.ago(30)}).
				file("f-old", "old", "20260101/a.png", 0).
				file("f-orphan", "", "20260101/b.png", s.ago(30))
			s.store("20260101/a.png", "a")
			s.store("20260101/b.png", "b")
			s.look(night(2))
			require.Empty(t, s.purge.ids())
			require.Equal(t, "f-old f-orphan", s.purge.fileIDs())
			require.True(t, s.stored("20260101/a.png") && s.stored("20260101/b.png"))
			require.False(t, s.log()[0].FilesToo)
		})
	}
}

// The message goes, and the record stays, or nothing would know of the file any
// more. It is tried again every night.
func TestAFileThatWillNotGoKeepsItsRecord(t *testing.T) {
	s := newPurgeScene(t)
	s.purge.
		post(fakePurgePost{ID: "bad", DeleteAt: s.ago(30)}).
		post(fakePurgePost{ID: "good", DeleteAt: s.ago(30)}).
		file("f-bad", "bad", "../outside.txt", s.ago(30)).
		file("f-good", "good", "20260101/a.png", s.ago(30))
	outside := filepath.Join(filepath.Dir(s.root), "outside.txt")
	require.NoError(t, os.WriteFile(outside, []byte("stays"), 0o600))
	s.store("20260101/a.png", "a")
	s.look(night(2))

	require.Equal(t, []string{"file f-bad"}, s.purge.left())
	_, err := os.Stat(outside)
	require.NoError(t, err)
	run := s.log()[0]
	require.True(t, run.Finished)
	require.Equal(t, purgeTally{Messages: 2, Records: 1, Files: 1, Bytes: 1}, run.purgeTally)
	require.Equal(t, 1, run.Failed)
	require.Equal(t, []string{"The file f-bad could not be removed: the file is not under the storage directory"}, run.Errors)

	s.purge.files[0].Path = "20260101/b.png"
	s.store("20260101/b.png", "b")
	s.look(night(3))
	require.Empty(t, s.purge.left())
	require.False(t, s.stored("20260101"))
}

// Files that will not go hold up no message, and nobody else's work.
func TestARunGoesOnPastFilesThatWillNotGo(t *testing.T) {
	s := newPurgeScene(t)
	for i := range 450 {
		id := fmt.Sprintf("m%03d", i)
		s.purge.post(fakePurgePost{ID: id, DeleteAt: s.ago(30)}).file("f"+id, id, "../"+id, 0)
	}
	s.purge.post(fakePurgePost{ID: "without", DeleteAt: s.ago(20)})
	s.look(night(2))
	run := s.log()[0]
	require.True(t, run.Finished)
	require.Equal(t, 450, run.Failed)
	require.Len(t, run.Errors, purgeMostErrors)
	require.Equal(t, 451, run.Messages)
	require.Equal(t, 6, s.waits, "after every batch, whatever came of it")
}

// In a file storage that is not the one Mattermost has been using, every file
// looks gone. That may be a disk that is not mounted.
func TestAnotherFileStorageStartsTheDayAgain(t *testing.T) {
	scene := func() *purgeScene {
		s := newPurgeScene(t)
		s.look(night(3).Add(-time.Hour))
		s.purge.post(fakePurgePost{ID: "old", DeleteAt: s.ago(30)}).file("f", "old", "20260101/a.png", s.ago(30))
		s.store("20260101/a.png", "a")

		return s
	}

	s := scene()
	disk := s.root + "-disk"
	require.NoError(t, os.Rename(s.root, disk))
	require.NoError(t, os.Mkdir(s.root, 0o750))
	_, status := s.status(historyAdmin)
	require.True(t, status.FirstWait, "the card sees it before the next look does")
	s.look(night(3))
	require.Equal(t, "old", s.purge.ids())
	_, status = s.status(historyAdmin)
	require.True(t, status.FirstWait)

	// Mounted again, it is another change, and the file goes with its message.
	require.NoError(t, os.RemoveAll(s.root))
	require.NoError(t, os.Rename(disk, s.root))
	s.look(night(4))
	require.Equal(t, "old", s.purge.ids())
	s.look(night(5))
	require.Empty(t, s.purge.ids())
	require.False(t, s.stored("20260101/a.png"))

	// Files that were elsewhere until now have been told to stay so far.
	s = scene()
	s.driver = model.ImageDriverS3
	s.look(night(3).Add(-30 * time.Minute))
	s.driver = model.ImageDriverLocal
	s.look(night(3))
	require.Equal(t, "old", s.purge.ids())

	// One that cannot be written to keeps its files, and says so.
	s = scene()
	require.NoError(t, os.RemoveAll(filepath.Join(s.root, manifestID)))
	require.NoError(t, os.WriteFile(filepath.Join(s.root, manifestID), nil, 0o600))
	s.look(night(3))
	require.Empty(t, s.purge.ids())
	require.Equal(t, "f", s.purge.fileIDs())
	require.True(t, s.stored("20260101/a.png"))
	require.Equal(t, []string{purgeStorageRefuses}, s.log()[0].Errors)
	require.False(t, s.log()[0].FilesToo)
	_, status = s.status(historyAdmin)
	require.True(t, status.FilesRefused)
	require.False(t, status.FirstWait)

	// Set right, the file is removed after a day like any other.
	require.NoError(t, os.Remove(filepath.Join(s.root, manifestID)))
	s.look(night(4))
	s.look(night(5))
	require.Empty(t, s.purge.fileIDs())
	require.False(t, s.stored("20260101/a.png"))
	_, status = s.status(historyAdmin)
	require.False(t, status.FilesRefused)
}

// Saving another directory changes nothing for Mattermost until it is
// restarted. Until then the files are in the old one, and every file looks gone
// in the new.
func TestADirectoryThatMattermostDoesNotUseYet(t *testing.T) {
	s := newPurgeScene(t)
	s.look(night(2))
	s.purge.post(fakePurgePost{ID: "old", DeleteAt: s.ago(30)}).file("f", "old", "20260101/a.png", s.ago(30))
	s.store("20260101/a.png", "a")
	s.inUse, s.root = s.root, t.TempDir()
	for n := 3; n < 6; n++ {
		s.look(night(n))
	}
	require.Equal(t, []string{"file f"}, s.purge.left())
	require.Equal(t, []string{purgeStorageRefuses}, s.log()[0].Errors)
	_, status := s.status(historyAdmin)
	require.True(t, status.FilesRefused)

	// Restarted, with the files moved.
	require.NoError(t, os.CopyFS(s.root, os.DirFS(filepath.Join(s.inUse, "20260101"))))
	require.NoError(t, os.MkdirAll(filepath.Join(s.root, "20260101"), 0o750))
	require.NoError(t, os.Rename(filepath.Join(s.root, "a.png"), filepath.Join(s.root, "20260101", "a.png")))
	s.inUse = ""
	s.look(night(6))
	require.Equal(t, []string{"file f"}, s.purge.left(), "a day's wait first")
	s.look(night(7))
	s.look(night(8))
	require.Empty(t, s.purge.left())
	require.False(t, s.stored("20260101"))
}

// When a disk took the place of a directory, a copy of the files may still lie
// under it, and shows when the disk is not mounted.
func TestAnOldCopyOfTheStorageIsNotTakenForIt(t *testing.T) {
	s := newPurgeScene(t)
	s.look(night(2).Add(-time.Hour))
	copied := s.root + "-copy"
	require.NoError(t, os.CopyFS(copied, os.DirFS(s.root)))
	s.look(night(2))
	s.purge.post(fakePurgePost{ID: "old", DeleteAt: s.ago(30)}).file("f", "old", "20260101/a.png", s.ago(30))
	s.store("20260101/a.png", "a")

	disk := s.root + "-disk"
	require.NoError(t, os.Rename(s.root, disk))
	require.NoError(t, os.Rename(copied, s.root))
	s.look(night(3))
	require.Equal(t, "f", s.purge.fileIDs())
	_, status := s.status(historyAdmin)
	require.True(t, status.FirstWait)
}

// The mark that a run leaves is another one, in the storage and in the state,
// or the old one in both.
func TestAfterARunTheStorageHasAnotherMark(t *testing.T) {
	s := newPurgeScene(t)
	marks := func() (string, string) {
		state, err := s.p.purgeStateNow()
		require.NoError(t, err)

		return purgeMarked(s.root), state.Storage
	}
	s.look(night(2).Add(-time.Hour))
	first, kept := marks()
	require.NotEmpty(t, first)
	require.Equal(t, first, kept)
	s.look(night(2))
	second, kept := marks()
	require.NotEqual(t, first, second)
	require.Equal(t, second, kept)

	// A directory in the way of the new one.
	require.NoError(t, os.MkdirAll(filepath.Join(s.root, manifestID, purgeMark+".new", "x"), 0o750))
	s.look(night(3))
	third, kept := marks()
	require.Equal(t, second, third)
	require.Equal(t, second, kept)
	require.Len(t, s.log(), 2)
	s.look(night(4))
	require.Len(t, s.log(), 3, "no wait for that")
}

// The end of the plugin leaves files for another night, and no record of one
// that is gone.
func TestFilesStopWhereTheRunDoes(t *testing.T) {
	for name, stop := range map[string]func(*purgeScene, context.CancelFunc){
		historyStopPlugin: func(_ *purgeScene, cancel context.CancelFunc) { cancel() },
		historyStopWindow: func(s *purgeScene, _ context.CancelFunc) { s.at(night(2).Add(historyWindowLength)) },
	} {
		t.Run(name, func(t *testing.T) {
			s := newPurgeScene(t)
			for i := range 50 {
				path := fmt.Sprintf("20260101/%02d.png", i)
				s.purge.file(fmt.Sprintf("f%02d", i), "", path, s.ago(30))
				s.store(path, "a")
			}
			s.look(night(2).Add(-time.Hour))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			pass := &purgePass{store: s.purge, cutoff: purgeStart.UnixMilli(), pace: func(time.Duration) {}, stop: func() string {
				if ctx.Err() != nil || !s.now().Before(night(2)) {
					return name
				}
				return ""
			}}
			dropped := 0
			pass.drop = func(path string) (int64, bool, error) {
				if dropped++; dropped == 7 {
					stop(s, cancel)
				}
				return removePurgedFile(s.root, path, s.now())
			}
			pass.run(ctx)
			require.Equal(t, name, pass.end.Stopped)
			require.False(t, pass.end.failing())
			want := map[string]int{historyStopPlugin: 7, historyStopWindow: purgeLookEvery}[name]
			require.Equal(t, purgeTally{Records: want, Files: want, Bytes: int64(want)}, pass.tally)
			for _, file := range s.purge.files {
				require.True(t, s.stored(file.Path))
			}
			require.Len(t, s.purge.files, 50-want)
		})
	}
}

// When the disk goes away between two looks, the files that were not found any
// more are not taken for gone. A file that two records name was found once.
func TestADiskThatGoesAwayDuringARun(t *testing.T) {
	s := newPurgeScene(t)
	for i := range 30 {
		path := fmt.Sprintf("20260101/%02d.png", i-i%2)
		s.purge.file(fmt.Sprintf("f%02d", i), "", path, s.ago(30))
		s.store(path, "a")
	}
	s.purge.files[5].Thumbnail = "20260101/thumb.png"
	disk, away := s.root+"-disk", false
	pass := &purgePass{store: s.purge, cutoff: purgeStart.UnixMilli(), pace: func(time.Duration) {}, stop: func() string {
		if away {
			return purgeStopStorage
		}
		return ""
	}}
	pass.drop = func(path string) (int64, bool, error) {
		if path == "20260101/thumb.png" {
			away = true
			require.NoError(t, os.Rename(s.root, disk))
			require.NoError(t, os.Mkdir(s.root, 0o750))
		}
		return removePurgedFile(s.root, path, s.now())
	}
	pass.run(context.Background())
	require.Equal(t, purgeStopStorage, pass.end.Stopped)
	require.Equal(t, purgeTally{Records: 5, Files: 3, Bytes: 3}, pass.tally)
	require.Len(t, s.purge.files, 25)
	require.Equal(t, "f05", s.purge.files[0].ID)
}

// The files and older versions of messages that a run has removed go in the next
// one, whatever the days are set to in between.
func TestWhatIsLeftOfRemovedMessagesGoesWhateverTheDays(t *testing.T) {
	s := newPurgeScene(t)
	s.purge.post(fakePurgePost{ID: "old", DeleteAt: s.ago(30)}).file("f", "old", "20260101/a.png", s.ago(30))
	s.purge.post(fakePurgePost{ID: "version", OriginalID: "old", DeleteAt: s.ago(31)})
	s.store("20260101/a.png", "a")
	s.look(night(2).Add(-time.Hour))
	s.purge.onRemove = func([]string) { s.at(night(2).Add(historyWindowLength)) }
	s.look(night(2))
	require.Equal(t, "version", s.purge.ids())
	require.Equal(t, "f", s.purge.fileIDs())

	s.purge.onRemove = nil
	s.configure(func(c *configuration) { c.DatabaseCleanupDays = purgeMaxDays })
	s.look(night(3))
	require.Empty(t, s.purge.fileIDs())
	require.Empty(t, s.purge.ids())
	require.False(t, s.stored("20260101/a.png"))
}

// What somebody else is at work on is left for another night, as no failure,
// unless a run finds nothing else.
func TestWhatIsBusyIsNoFailure(t *testing.T) {
	busy := &pq.Error{Code: "55P03", Message: "canceling statement due to lock timeout"}
	s := newPurgeScene(t)
	for i := range 3 {
		s.purge.post(fakePurgePost{ID: fmt.Sprint("m", i), DeleteAt: s.ago(30)})
	}
	s.purge.stuck, s.purge.stuckErr = map[string]bool{"m1": true}, busy
	s.look(night(2))
	run := s.log()[0]
	require.Equal(t, purgeEnd{Finished: true}, run.purgeEnd)
	require.Equal(t, 2, run.Messages)
	require.Equal(t, "m1", s.purge.ids())

	// A whole table that is locked for a while is waited for.
	s.purge.stuck = nil
	for i := range 30 {
		s.purge.post(fakePurgePost{ID: fmt.Sprint("n", i), DeleteAt: s.ago(30)})
	}
	times, waited := 0, s.waited
	s.purge.removeErr = busy
	s.purge.onRemove = func([]string) {
		if times++; times == 15 {
			s.purge.removeErr = nil
		}
	}
	s.look(night(3))
	require.Equal(t, purgeEnd{Finished: true}, s.log()[0].purgeEnd)
	require.GreaterOrEqual(t, s.waited-waited, time.Minute)
	s.look(night(4))
	require.Empty(t, s.purge.ids())

	// For ever, it is not, and nobody is told of a fault.
	for i := range 30 {
		s.purge.post(fakePurgePost{ID: fmt.Sprint("o", i), DeleteAt: s.ago(30)})
	}
	s.purge.removeErr, s.purge.onRemove = busy, nil
	waited = s.waited
	s.look(night(5))
	require.Equal(t, purgeEnd{Stopped: purgeStopBusy}, s.log()[0].purgeEnd)
	require.InDelta(t, 2*time.Minute, s.waited-waited, float64(30*time.Second))
	require.Empty(t, s.told)
	s.purge.removeErr = nil

	// So with what only reads.
	s.purge.pageErr = busy
	s.look(night(6))
	require.Equal(t, purgeEnd{Stopped: purgeStopBusy}, s.log()[0].purgeEnd)
}

// Files whose records would not go are looked for once more, and are gone.
func TestRecordsThatWillNotGoAreTriedAgain(t *testing.T) {
	s := newPurgeScene(t)
	for i := range 30 {
		path := fmt.Sprintf("20260101/%02d.png", i)
		s.purge.file(fmt.Sprintf("f%02d", i), "", path, s.ago(30))
		s.store(path, "a")
	}
	s.purge.forgetErr = errors.New("no")
	s.look(night(2))
	run := s.log()[0]
	require.True(t, run.Finished)
	require.Equal(t, 30, run.Failed)
	require.Equal(t, []string{"no"}, run.Errors)
	require.Equal(t, purgeTally{Files: 30, Bytes: 30}, run.purgeTally)

	s.purge.forgetErr = nil
	s.look(night(3))
	require.Empty(t, s.purge.left())
	require.Equal(t, purgeTally{Records: 30}, s.log()[0].purgeTally)
}

func TestFoldersGoOnlyWhenEmptyAndOfADayThatIsOver(t *testing.T) {
	s := newPurgeScene(t)
	now := purgeStart
	removed := func(path string) {
		t.Helper()
		size, there, err := removePurgedFile(s.root, path, now)
		require.NoError(t, err)
		require.True(t, there)
		require.EqualValues(t, 3, size)
	}

	s.store("20261221/a/b/today.txt", "abc")
	removed("20261221/a/b/today.txt")
	require.True(t, s.stored("20261221/a/b"), "somebody may be uploading there")

	s.store("20261201/a/b/one.txt", "abc")
	s.store("20261201/a/two.txt", "abc")
	removed("20261201/a/b/one.txt")
	require.False(t, s.stored("20261201/a/b"))
	removed("20261201/a/two.txt")
	require.False(t, s.stored("20261201"))

	s.store("emoji/x/image.txt", "abc")
	removed("emoji/x/image.txt")
	require.True(t, s.stored("emoji/x"))

	// The folders of a file that is gone already.
	require.NoError(t, os.MkdirAll(filepath.Join(s.root, "20261202/a/b"), 0o750))
	size, there, err := removePurgedFile(s.root, "20261202/a/b/gone.txt", now)
	require.NoError(t, err)
	require.False(t, there)
	require.Zero(t, size)
	require.False(t, s.stored("20261202"))

	// A link is no folder, and what it leads to is none of its business.
	s.store("20261204/keep/x.txt", "abc")
	require.NoError(t, os.Symlink(filepath.Join(s.root, "20261204"), filepath.Join(s.root, "20261203")))
	removed("20261203/keep/x.txt")
	require.True(t, s.stored("20261203"), "the link")
	_, _, err = removePurgedFile(s.root, "20261203", now)
	require.ErrorIs(t, err, errHistoryOutside)
	_, _, err = removePurgedFile(s.root, "../../etc/passwd", now)
	require.ErrorIs(t, err, errHistoryOutside)
	require.True(t, s.stored("."))

	// One that leads out of the storage is not followed, whether or not there
	// is a file at its end, and one that leads nowhere is no proof that a file
	// is gone.
	outside := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(outside, "a/b"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(outside, "x.txt"), []byte("stays"), 0o600))
	require.NoError(t, os.Symlink(outside, filepath.Join(s.root, "20261205")))
	for _, path := range []string{"20261205/x.txt", "20261205/a/b/gone.txt", "20261205/gone/gone.txt"} {
		_, _, err = removePurgedFile(s.root, path, now)
		require.ErrorIs(t, err, errHistoryOutside, path)
	}
	require.DirExists(t, filepath.Join(outside, "a/b"))
	require.FileExists(t, filepath.Join(outside, "x.txt"))
	require.NoError(t, os.Symlink(filepath.Join(outside, "not mounted"), filepath.Join(s.root, "20261206")))
	_, _, err = removePurgedFile(s.root, "20261206/a.txt", now)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.True(t, s.stored("20261206"))
}

func TestOneRowThatCannotGoHoldsUpNoOther(t *testing.T) {
	s := newPurgeScene(t)
	for i := range 450 {
		s.purge.post(fakePurgePost{ID: fmt.Sprintf("m%03d", i), DeleteAt: s.ago(30)})
	}
	s.purge.stuck["m250"] = true
	s.look(night(2))

	require.Equal(t, "m250", s.purge.ids())
	run := s.log()[0]
	require.True(t, run.Finished)
	require.Equal(t, 449, run.Messages)
	require.Equal(t, 1, run.Failed)
	require.Equal(t, []string{"no removing m250"}, run.Errors)
}

func TestARunThatOnlyFailsStops(t *testing.T) {
	s := newPurgeScene(t)
	for i := range 450 {
		s.purge.post(fakePurgePost{ID: fmt.Sprintf("m%03d", i), DeleteAt: s.ago(30)})
	}
	s.purge.removeErr = errors.New("the disk is full")
	s.look(night(2))

	run := s.log()[0]
	require.False(t, run.Finished)
	require.Equal(t, purgeStopErrors, run.Stopped)
	require.Equal(t, purgeMostErrors, run.Failed)
	require.Len(t, run.Errors, purgeMostErrors)
	require.Equal(t, 1+purgeMostErrors, s.purge.batches)

	s = newPurgeScene(t)
	s.purge.pageErr = errors.New("no connection")
	s.look(night(2))
	require.Equal(t, purgeStopDatabase, s.log()[0].Stopped)
	require.Equal(t, []string{"no connection"}, s.log()[0].Errors)
}

func TestAPurgeStopsBetweenTwoBatches(t *testing.T) {
	for name, stop := range map[string]func(*purgeScene, context.CancelFunc){
		historyStopPlugin: func(_ *purgeScene, cancel context.CancelFunc) { cancel() },
		historyStopWindow: func(s *purgeScene, _ context.CancelFunc) { s.at(night(2).Add(historyWindowLength)) },
		historyStopSettings: func(s *purgeScene, _ context.CancelFunc) {
			s.configure(func(c *configuration) { c.DatabaseCleanupDays = 8 })
		},
		historyStopSettings + ": off": func(s *purgeScene, _ context.CancelFunc) {
			s.configure(func(c *configuration) { c.EnableDatabaseCleanup = false })
		},
		historyStopSettings + ": files stay": func(s *purgeScene, _ context.CancelFunc) {
			s.configure(func(c *configuration) { c.HistoryFiles = historyFilesKeep })
		},
		historyStopSettings + ": off and on again": func(s *purgeScene, _ context.CancelFunc) { s.offAndOn() },
		purgeStopStorage: func(s *purgeScene, _ context.CancelFunc) {
			require.NoError(s.t, os.Remove(filepath.Join(s.root, manifestID, purgeMark)))
		},
		purgeStopStorage + ": as the plugin stops": func(s *purgeScene, cancel context.CancelFunc) {
			require.NoError(s.t, os.Remove(filepath.Join(s.root, manifestID, purgeMark)))
			cancel()
		},
	} {
		t.Run(name, func(t *testing.T) {
			name, _, _ = strings.Cut(name, ":")
			s := newPurgeScene(t)
			for i := range 450 {
				s.purge.post(fakePurgePost{ID: fmt.Sprintf("m%03d", i), DeleteAt: s.ago(30)})
			}
			s.look(night(2).Add(-time.Hour))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			s.purge.onRemove = func([]string) { stop(s, cancel) }
			s.at(night(2))
			s.p.purgeTick(ctx)

			run := s.log()[0]
			require.False(t, run.Finished)
			require.Equal(t, name, run.Stopped)
			require.Equal(t, 200, run.Messages)
			require.Equal(t, name == purgeStopStorage, run.failing())
			state, err := s.p.purgeStateNow()
			require.NoError(t, err)
			require.Nil(t, state.Run)

			// Another night finds what is left.
			s.purge.onRemove = nil
			s.resave(func(c *configuration) { c.EnableDatabaseCleanup = true })
			s.look(night(3))
			s.look(night(4))
			require.Empty(t, s.purge.ids())
		})
	}
}

func TestANightHasOneRunOnOneServer(t *testing.T) {
	kv, faults, table := map[string][]byte{}, &kvFaults{readFails: map[string]bool{}, writeFails: map[string]bool{}, writes: map[string]int{}}, &fakePurgeTable{}
	root := t.TempDir()
	one, two := newPurgeSceneOn(t, table, kv, faults, root), newPurgeSceneOn(t, table, kv, faults, root)
	one.look(night(2))
	two.at(night(2).Add(time.Minute))
	two.p.purgeTick(context.Background())
	require.Len(t, one.log(), 1)
	require.Len(t, one.sent, 1)
	require.Empty(t, two.sent)

	// Nor does another hour give the night a second one.
	one.resave(func(c *configuration) { c.HistoryHour = 5 })
	one.look(night(2).Add(2 * time.Hour))
	require.Len(t, one.log(), 1)
	one.look(night(3).Add(2 * time.Hour))
	require.Len(t, one.log(), 2)
}

// Another server hears of a save first, in the moment before this one starts
// its run.
func TestARunDoesNotStartOnWhatAnotherServerHasChanged(t *testing.T) {
	kv, faults, table := map[string][]byte{}, &kvFaults{readFails: map[string]bool{}, writeFails: map[string]bool{}, writes: map[string]int{}}, &fakePurgeTable{}
	root := t.TempDir()
	one, two := newPurgeSceneOn(t, table, kv, faults, root), newPurgeSceneOn(t, table, kv, faults, root)
	table.post(fakePurgePost{ID: "old", DeleteAt: one.ago(30)})
	one.p.purges().store = func(*Plugin) (purgeStore, error) {
		two.at(night(2))
		two.offAndOn()
		two.p.purgeConfigured()

		return table, nil
	}
	one.look(night(2))
	require.Equal(t, "old", table.ids())
	require.Empty(t, one.log())

	one.p.purges().store = func(*Plugin) (purgeStore, error) { return table, nil }
	one.look(night(3).Add(time.Hour))
	require.Empty(t, table.ids())

	// Or it has had the night's run already.
	one.look(night(4).Add(-time.Hour))
	one.p.purges().store = func(*Plugin) (purgeStore, error) {
		two.elapsed += 48 * time.Hour
		two.at(night(4))
		two.p.purgeTick(context.Background())

		return table, nil
	}
	one.look(night(4).Add(time.Minute))
	require.Len(t, one.log(), 2)
	require.Equal(t, night(4).UnixMilli(), one.log()[0].Start)
}

func TestAPurgeRunsOnlyInItsTwoHours(t *testing.T) {
	s := newPurgeScene(t)
	s.look(night(2).Add(historyWindowLength))
	require.Empty(t, s.log())
	s.look(night(3).Add(-time.Minute))
	require.Empty(t, s.log())
	s.look(night(3).Add(historyWindowLength - time.Minute))
	require.Len(t, s.log(), 1)
}

func TestWithoutItsStateNothingIsRemoved(t *testing.T) {
	s := newPurgeScene(t)
	s.purge.post(fakePurgePost{ID: "old", DeleteAt: s.ago(30)})
	s.look(night(2).Add(-time.Hour))
	s.faults.writeFails[kvPurgeState] = true
	s.at(night(2))
	s.p.purgeTick(context.Background())
	require.Equal(t, "old", s.purge.ids())

	s.faults.writeFails[kvPurgeState] = false
	s.database = "mysql"
	s.p.purgeTick(context.Background())
	require.Equal(t, "old", s.purge.ids())
}

// Switched off and on again starts the day anew, also when the state never
// heard of it.
func TestASwitchThatCouldNotBeNotedIsNotForgotten(t *testing.T) {
	s := newPurgeScene(t)
	s.purge.post(fakePurgePost{ID: "old", DeleteAt: s.ago(3)})
	s.look(night(9).Add(-time.Hour))
	s.faults.writeFails[kvPurgeState] = true
	s.save(func(c *configuration) { c.EnableDatabaseCleanup = false })
	s.p.purgeConfigured()
	s.save(func(c *configuration) { c.EnableDatabaseCleanup = true })
	s.p.purgeConfigured()
	s.faults.writeFails[kvPurgeState] = false
	s.look(night(9))
	require.Equal(t, "old", s.purge.ids())
	s.look(night(10))
	require.Empty(t, s.purge.ids())
}

// A run that was cut off has removed things all the same.
func TestARunThatWasCutOffIsInTheLog(t *testing.T) {
	s := newPurgeScene(t)
	for i := range 450 {
		s.purge.post(fakePurgePost{ID: fmt.Sprintf("m%03d", i), DeleteAt: s.ago(30)})
	}
	s.look(night(2).Add(-time.Hour))
	s.purge.onRemove = func([]string) {
		if s.at(s.now().Add(purgeNoteEvery)); s.purge.batches == 2 {
			panic("killed")
		}
	}
	s.at(night(2))
	require.Panics(t, func() { s.p.purgeTick(context.Background()) })
	require.Empty(t, s.log())
	_, status := s.status(historyAdmin)
	require.Equal(t, night(2).UnixMilli(), status.Running)
	s.purge.onRemove = nil

	s.at(night(2).Add(5 * time.Minute))
	s.p.purgeTick(context.Background())
	require.Len(t, s.log(), 1)
	run := s.log()[0]
	require.Equal(t, purgeRecord{Start: night(2).UnixMilli(), End: s.now().UnixMilli(), Days: 7, FilesToo: true, purgeTally: purgeTally{Messages: 400}, purgeEnd: purgeEnd{Stopped: purgeStopCut}}, run)
	require.Len(t, s.sent, 1)
	require.Equal(t, "- **Deleted messages removed from the database:** 400\n\nThe removal from the database stopped because the server or the plugin was stopped in the middle of it. The numbers may be too low. The next night carries on.", s.sent[0].Message)
	require.Len(t, strings.Fields(s.purge.ids()), 50, "one run a night")

	s.at(night(2).Add(15 * time.Minute))
	s.p.purgeTick(context.Background())
	require.Len(t, s.log(), 1)
	require.Len(t, s.sent, 1)
	s.look(night(3))
	require.Empty(t, s.purge.ids())
	require.Len(t, s.log(), 2)
}

// When the database goes away in the middle of a run, that is how the run ended,
// and neither a stop of the plugin nor a night on which all went well.
func TestARunThatLostTheDatabaseIsLoggedAsThat(t *testing.T) {
	s := newPurgeScene(t)
	for i := range 450 {
		s.purge.post(fakePurgePost{ID: fmt.Sprintf("m%03d", i), DeleteAt: s.ago(30)})
	}
	s.look(night(2).Add(-time.Hour))
	away := func(is bool) {
		for _, key := range []string{kvPurgeRuns, kvPurgeState} {
			s.faults.readFails[key], s.faults.writeFails[key] = is, is
		}
	}
	s.purge.onRemove = func([]string) {
		s.purge.pageErr = errors.New("no connection")
		away(true)
	}
	s.look(night(2))
	s.purge.onRemove, s.purge.pageErr = nil, nil
	away(false)
	require.Empty(t, s.log())
	require.Empty(t, s.told)

	s.look(night(2).Add(10 * time.Minute))
	require.Len(t, s.log(), 1)
	run := s.log()[0]
	require.Equal(t, purgeStopDatabase, run.Stopped)
	require.Equal(t, 200, run.Messages)
	require.Equal(t, []string{"no connection"}, run.Errors)
	require.Equal(t, night(2).UnixMilli(), run.End)
	require.Len(t, s.told, 1)
	require.Len(t, s.sent, 1)
	require.Equal(t, "The message cleanup had problems", s.sent[0].Title)

	s.look(night(2).Add(20 * time.Minute))
	require.Len(t, s.log(), 1)
	require.Len(t, s.told, 1)
	s.look(night(3))
	require.Empty(t, s.purge.ids())
}

// A server that lost its hold on the job goes on with its run, while another one
// takes that for cut off. What the first one says at the end counts.
func TestARunTakenForCutOffIsPutRightAtItsEnd(t *testing.T) {
	kv, faults, table := map[string][]byte{}, &kvFaults{readFails: map[string]bool{}, writeFails: map[string]bool{}, writes: map[string]int{}}, &fakePurgeTable{stuck: map[string]bool{"m250": true}}
	root := t.TempDir()
	one, two := newPurgeSceneOn(t, table, kv, faults, root), newPurgeSceneOn(t, table, kv, faults, root)
	for i := range 450 {
		table.post(fakePurgePost{ID: fmt.Sprintf("m%03d", i), DeleteAt: one.ago(30)})
	}
	table.onRemove = func([]string) {
		table.onRemove = nil
		two.at(night(2).Add(time.Minute))
		two.p.purgeTick(context.Background())
		require.Equal(t, purgeStopCut, two.log()[0].Stopped)
	}
	one.look(night(2))
	require.Len(t, one.log(), 1)
	run := one.log()[0]
	require.True(t, run.Finished)
	require.Equal(t, 449, run.Messages)
	require.Equal(t, 1, run.Failed)
	require.Len(t, one.told, 1)
	require.Empty(t, two.told)
}

// The end of a run that could not be noted is no second run.
func TestTheEndOfARunIsLoggedOnce(t *testing.T) {
	s := newPurgeScene(t)
	s.look(night(2))
	_, err := s.p.changePurgeState(func(state *purgeState) { state.Run = &purgeRecord{Start: s.log()[0].Start} })
	require.NoError(t, err)
	s.look(night(2).Add(10 * time.Minute))
	require.Len(t, s.log(), 1)
	require.True(t, s.log()[0].Finished)
	state, err := s.p.purgeStateNow()
	require.NoError(t, err)
	require.Nil(t, state.Run)
}

// A log that cannot be read for a moment is not begun anew, holds up the
// report, and gets the run it missed at the next look.
func TestALogThatCannotBeReadIsNotLost(t *testing.T) {
	s := newPurgeScene(t)
	for n := 2; n < 5; n++ {
		s.look(night(n))
	}
	require.Len(t, s.log(), 3)
	s.purge.onRemove = func([]string) { s.faults.readFails[kvPurgeRuns] = true }
	s.purge.post(fakePurgePost{ID: "old", DeleteAt: s.ago(30)})
	s.look(night(5))
	require.Len(t, s.sent, 3)
	s.faults.readFails[kvPurgeRuns] = false
	require.Len(t, s.log(), 3)
	require.Empty(t, s.purge.ids())

	s.purge.onRemove = nil
	s.look(night(6))
	require.Len(t, s.log(), 5)
	require.Equal(t, 1, s.log()[1].Messages)
	require.Len(t, s.sent, 4)
	require.Contains(t, s.sent[3].Message, "removed from the database:** 1")
	s.look(night(7))
	s.faults.readFails[kvHistoryRuns] = true
	s.look(night(8))
	require.Len(t, s.sent, 5)
	s.faults.readFails[kvHistoryRuns] = false
	s.look(night(8).Add(10 * time.Minute))
	require.Len(t, s.sent, 6)
}

func TestTheAdminsAreToldOfTroubleOnce(t *testing.T) {
	s := newPurgeScene(t)
	s.purge.post(fakePurgePost{ID: "bad", DeleteAt: s.ago(30)})
	s.look(night(2))
	require.Empty(t, s.told, "nothing went wrong")

	s.purge.post(fakePurgePost{ID: "worse", DeleteAt: s.ago(30)})
	s.purge.stuck["worse"] = true
	s.look(night(3))
	s.look(night(4))
	require.Len(t, s.told, 1)
	require.Contains(t, s.told[0], "1 removal failed.")

	s.purge.stuck["worse"] = false
	s.look(night(5))
	s.purge.post(fakePurgePost{ID: "again", DeleteAt: s.ago(30)})
	s.purge.stuck["again"] = true
	s.look(night(6))
	require.Len(t, s.told, 2)

	require.Equal(t, "mattyDatabaseCleanup", s.audits[len(s.audits)-1].EventName)
	require.Equal(t, model.AuditStatusFail, s.audits[len(s.audits)-1].Status)
	require.Equal(t, model.AuditStatusSuccess, s.audits[0].Status)
}

func TestTheReportOfANight(t *testing.T) {
	s := newPurgeScene(t)
	s.look(night(2))
	require.Len(t, s.sent, 1)
	require.Equal(t, ntfyNotice{Kind: ntfyKindCleanup, Section: "purge", Title: "Message cleanup: all clean", Message: "- **Deleted messages removed from the database:** 0", Priority: 1, Tags: []string{"white_check_mark"}}, s.sent[0])
	s.look(night(2).Add(20 * time.Minute))
	require.Len(t, s.sent, 1, "one a night")

	for i := range 60 {
		s.purge.post(fakePurgePost{ID: fmt.Sprintf("m%03d", i), DeleteAt: s.ago(30)})
	}
	s.purge.post(fakePurgePost{ID: "pin", DeleteAt: s.ago(30), Pinned: true})
	s.purge.file("f", "m001", "20260101/a.png", s.ago(30))
	s.store("20260101/a.png", strings.Repeat("a", 2500))
	s.look(night(3))
	require.Equal(t, ntfyNotice{Kind: ntfyKindCleanup, Section: "purge", Title: "Message cleanup: 62 items removed", Priority: 3, Tags: []string{"wastebasket"}, Message: "- **Deleted messages removed from the database:** 60\n- **File records removed:** 1\n- **Files removed from disk:** 1, 2.5 kB freed\n- **Pinned messages left alone:** 1"}, s.sent[1])

	s.purge.post(fakePurgePost{ID: "secret-name", DeleteAt: s.ago(30)})
	s.purge.stuck["secret-name"] = true
	s.look(night(4))
	require.Equal(t, 4, s.sent[2].Priority)
	require.Equal(t, "The message cleanup had problems", s.sent[2].Title)
	require.Contains(t, s.sent[2].Message, "1 removal from the database failed.")
	require.NotContains(t, s.sent[2].Message, "secret-name")
}

func TestWhatTheReportSaysOfARunThatStopped(t *testing.T) {
	says := func(purge purgeRecord, cleanup *historyRunRecord) string {
		var cleanups []historyRunRecord
		if cleanup != nil {
			cleanups = append(cleanups, *cleanup)
		}
		notice := cleanupNotice([]purgeRecord{purge}, cleanups, keptPicturesDropped{}, nil)

		return notice.Title + "\n" + notice.Message
	}
	require.Equal(t, "Message cleanup: all clean\n- **Deleted messages removed from the database:** 0",
		says(purgeRecord{purgeEnd: purgeEnd{Finished: true}}, nil))
	require.Equal(t, "The message cleanup did not finish\n- **Deleted messages removed from the database:** 0\n\nThe removal from the database stopped because the settings changed.",
		says(purgeRecord{purgeEnd: purgeEnd{Stopped: historyStopSettings}}, nil))
	require.Contains(t, says(purgeRecord{purgeEnd: purgeEnd{Finished: true}}, &historyRunRecord{Stopped: historyStopClock}),
		"\n\nThe nightly delete of old messages stopped because the server's clock was set back to before the run.")
	require.NotContains(t, says(purgeRecord{purgeEnd: purgeEnd{Finished: true}}, &historyRunRecord{Stopped: historyStopClock}), "carries on")
	busy := cleanupNotice([]purgeRecord{{purgeEnd: purgeEnd{Stopped: purgeStopBusy}}}, []historyRunRecord{{Finished: true}}, keptPicturesDropped{}, nil)
	require.Equal(t, "The message cleanup did not finish", busy.Title)
	require.Equal(t, 3, busy.Priority)
	require.Equal(t, "Message cleanup: 3 items removed\n- **Deleted messages removed from the database:** 0\n- **Older versions of edited messages removed:** 3\n\nThe removal from the database stopped because the two hours were up. The next night carries on.",
		says(purgeRecord{purgeTally: purgeTally{Versions: 3}, purgeEnd: purgeEnd{Stopped: historyStopWindow}}, nil))
	require.Equal(t, "The message cleanup had problems\n- **Old messages deleted:** 0\n- **Deleted messages removed from the database:** 0\n\nThe nightly delete of old messages stopped because the database could not be read. The next night carries on.\n\nThe nightly delete of old messages ran into problems.\n\nThe cards of History cleanup and Database cleanup in System Console > Plugins > Matty say more.",
		says(purgeRecord{purgeEnd: purgeEnd{Finished: true}}, &historyRunRecord{Stopped: historyStopDatabase, Errors: []string{"no connection"}}))
}

// One notice says what both cleanups of a night did, once both are done.
func TestTheReportWaitsForHistoryCleanup(t *testing.T) {
	s := newPurgeScene(t)
	s.configure(func(c *configuration) { c.EnableHistoryCleanup = true })
	s.table.post(historyPost{ID: "stale", ChannelID: "ch-town", CreateAt: purgeStart.AddDate(0, 0, -60).UnixMilli()})
	s.table.post(historyPost{ID: "awake", ChannelID: "ch-town", CreateAt: purgeStart.UnixMilli()})
	s.table.channel("ch-town", "team-a", "town-square", "O")
	s.countAndConfirm()
	s.purge.post(fakePurgePost{ID: "old", DeleteAt: s.ago(30)})

	s.look(night(2))
	require.Len(t, s.log(), 1)
	require.Empty(t, s.sent, "History cleanup may still start tonight")

	s.runNight(night(2).Add(time.Minute))
	s.look(night(2).Add(10 * time.Minute))
	require.Len(t, s.sent, 1)
	require.Equal(t, "Message cleanup: 2 items removed", s.sent[0].Title)
	require.Equal(t, "- **Old messages deleted:** 1\n- **Deleted messages removed from the database:** 1", s.sent[0].Message)

	// One that never starts holds the report up until the two hours are over.
	s.look(night(3))
	s.looked(night(3))
	require.Len(t, s.sent, 1)
	s.look(night(3).Add(historyWindowLength))
	require.Len(t, s.sent, 2)

	// And with this switched off, History cleanup's nights are reported alone.
	s.resave(func(c *configuration) { c.EnableDatabaseCleanup = false })
	s.table.post(historyPost{ID: "awake-too", ChannelID: "ch-town", CreateAt: night(3).UnixMilli()})
	s.runNight(night(4))
	s.look(night(4).Add(10 * time.Minute))
	require.Len(t, s.sent, 3)
	require.Equal(t, "- **Old messages deleted:** 0", s.sent[2].Message)
}

func TestTheReportOfOldRunsIsNotSentWhenThisIsNew(t *testing.T) {
	s := newPurgeScene(t)
	raw, err := json.Marshal([]historyRunRecord{{Night: "2026-12-20", Start: s.ago(1), End: s.ago(1), Finished: true}})
	require.NoError(t, err)
	s.kv[kvHistoryRuns] = raw
	delete(s.kv, kvPurgeState)
	s.look(purgeStart.Add(time.Hour))
	s.look(purgeStart.Add(2 * time.Hour))
	require.Empty(t, s.sent)
}

// After a clock that was days behind, the nights since then are no news.
func TestNightsThatWereReportedAreNotReportedAgain(t *testing.T) {
	s := newPurgeScene(t)
	for n := 2; n < 9; n++ {
		s.look(night(n))
	}
	require.Len(t, s.sent, 7)
	s.at(night(8).AddDate(0, 0, -5))
	s.p.purgeTick(context.Background())
	s.at(night(8).Add(3 * time.Hour))
	s.p.purgeTick(context.Background())
	require.Len(t, s.sent, 8)
	require.Equal(t, "- **Deleted messages removed from the database:** 0", s.sent[7].Message)
	s.p.purgeTick(context.Background())
	require.Len(t, s.sent, 8)

	s.at(night(8).AddDate(0, 0, 5))
	_, err := s.p.changePurgeState(func(state *purgeState) { state.Reported = night(3).UnixMilli() })
	require.NoError(t, err)
	s.p.reportCleanups(context.Background())
	require.Len(t, s.sent, 8, "all of them long past")
	state, err := s.p.purgeStateNow()
	require.NoError(t, err)
	require.Equal(t, s.log()[0].End, state.Reported)
}

func TestSizesForPeople(t *testing.T) {
	for bytes, words := range map[int64]string{0: "0 bytes", 1: "1 byte", 999: "999 bytes", 1000: "1.0 kB", 999_949: "999.9 kB", 999_950: "1.0 MB", 1_500_000_000: "1.5 GB", 5_000_000_000_000_000: "5000.0 TB"} {
		require.Equal(t, words, purgeSize(bytes))
	}
}

func (s *purgeScene) status(userID string) (int, purgeStatus) {
	recorder := httptest.NewRecorder()
	s.p.handlePurge(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/admin/purge", nil), userID)
	var status purgeStatus
	if recorder.Code == http.StatusOK {
		require.NoError(s.t, json.Unmarshal(recorder.Body.Bytes(), &status))
	}

	return recorder.Code, status
}

func TestTheCardOfDatabaseCleanup(t *testing.T) {
	s := newPurgeScene(t)
	s.purge.
		post(fakePurgePost{ID: "live"}).
		post(fakePurgePost{ID: "old", DeleteAt: s.ago(30)}).
		post(fakePurgePost{ID: "due by then", DeleteAt: s.ago(6)}).
		post(fakePurgePost{ID: "young", DeleteAt: s.ago(1)}).
		post(fakePurgePost{ID: "pin", DeleteAt: s.ago(30), Pinned: true}).
		post(fakePurgePost{ID: "pin-reply", RootID: "pin", DeleteAt: s.ago(30)}).
		// First messages with a reply that stands, and one that is to stay
		// for some days yet.
		post(fakePurgePost{ID: "torn", DeleteAt: s.ago(30)}).
		post(fakePurgePost{ID: "torn-reply", RootID: "torn"}).
		post(fakePurgePost{ID: "slow", DeleteAt: s.ago(30)}).
		post(fakePurgePost{ID: "slow-reply", RootID: "slow", DeleteAt: s.ago(1)})

	code, _ := s.status("uid-alice")
	require.Equal(t, http.StatusForbidden, code)

	code, status := s.status(historyAdmin)
	require.Equal(t, http.StatusOK, code)
	require.True(t, status.On && status.FirstWait && status.FilesLocal)
	require.Equal(t, night(2).UnixMilli(), status.NextRun)
	require.Equal(t, []int{8, 2, 3, 1}, []int{status.Deleted, status.Due, status.Kept, status.Pinned})
	require.Empty(t, status.Runs)

	// Off, it says what switching it on now would do, and keeps nothing.
	s.resave(func(c *configuration) { c.EnableDatabaseCleanup = false })
	before := string(s.kv[kvPurgeState])
	s.at(purgeStart.Add(5 * time.Hour))
	_, status = s.status(historyAdmin)
	require.False(t, status.On)
	require.Equal(t, night(2).UnixMilli(), status.NextRun)
	require.Equal(t, 2, status.Due)
	require.Equal(t, before, string(s.kv[kvPurgeState]))

	s.resave(func(c *configuration) { c.EnableDatabaseCleanup = true })
	s.look(night(3))
	_, status = s.status(historyAdmin)
	require.False(t, status.FirstWait)
	require.Equal(t, night(4).UnixMilli(), status.NextRun)
	require.Len(t, status.Runs, 1)
	require.Equal(t, 2, status.Runs[0].Messages)

	s.purge.pageErr = errors.New("no connection")
	_, status = s.status(historyAdmin)
	require.Equal(t, purgeRefuseDatabase, status.Unread)
	require.Len(t, status.Runs, 1)
	s.database = "mysql"
	_, status = s.status(historyAdmin)
	require.Contains(t, status.Problem, "mysql")
}

func TestTheNextRunOfTheDatabaseCleanup(t *testing.T) {
	at := func(value string) time.Time {
		parsed, err := time.Parse("2006-01-02 15:04", value)
		require.NoError(t, err)
		return parsed
	}
	for _, c := range []struct {
		name, now, since, ran string
		hour                  int
		start, end            string
	}{
		{"tonight", "2026-12-21 12:00", "2026-12-01 12:00", "", 3, "2026-12-22 03:00", "2026-12-22 05:00"},
		{"now", "2026-12-21 04:00", "2026-12-01 12:00", "", 3, "2026-12-21 04:00", "2026-12-21 05:00"},
		{"the window is over", "2026-12-21 05:00", "2026-12-01 12:00", "", 3, "2026-12-22 03:00", "2026-12-22 05:00"},
		{"after the wait", "2026-12-21 12:00", "2026-12-21 12:00", "", 3, "2026-12-23 03:00", "2026-12-23 05:00"},
		{"the wait ends in a window", "2026-12-21 12:00", "2026-12-21 04:00", "", 3, "2026-12-22 04:00", "2026-12-22 05:00"},
		{"has run", "2026-12-21 04:00", "2026-12-01 12:00", "2026-12-21 03:00", 3, "2026-12-22 03:00", "2026-12-22 05:00"},
		{"over midnight", "2026-12-21 00:30", "2026-12-01 12:00", "", 23, "2026-12-21 00:30", "2026-12-21 01:00"},
	} {
		state := &purgeState{Since: at(c.since).UnixMilli()}
		if c.ran != "" {
			state.RanAt = at(c.ran).UnixMilli()
		}
		window := purgeNext(state, at(c.now), time.UTC, c.hour)
		require.Equal(t, at(c.start), window.Start.UTC(), c.name)
		require.Equal(t, at(c.end), window.End.UTC(), c.name)
	}
}

func TestStartingAndStoppingTheDatabaseCleanup(t *testing.T) {
	p := &Plugin{}
	api := &plugintest.API{}
	api.On("LogWarn", mock.Anything, mock.Anything, mock.Anything).Return()
	p.SetAPI(api)
	job := &fakePurgeJob{}
	p.purges().schedule = func(cluster.JobPluginAPI, func()) (clipsJob, error) { return job, nil }
	p.startPurge()
	p.startPurge()
	require.Equal(t, 1, job.closed)
	require.Less(t, p.purges().up(), purgeSettle)
	p.stopPurge()
	p.stopPurge()
	require.Equal(t, 2, job.closed)

	// A job that will not end is not waited for.
	api.On("LogInfo", mock.Anything).Return()
	job.hangs = make(chan struct{})
	p.purges().stopWait = time.Millisecond
	p.startPurge()
	p.stopPurge()
	close(job.hangs)

	now := purgeStart
	require.Zero(t, purgeNextLook(now, cluster.JobMetadata{LastFinished: now.Add(time.Hour)}))
	require.Equal(t, 9*time.Minute, purgeNextLook(now, cluster.JobMetadata{LastFinished: now.Add(-time.Minute)}))
}

type fakePurgeJob struct {
	closed int
	hangs  chan struct{}
}

func (j *fakePurgeJob) Close() error {
	if j.hangs != nil {
		<-j.hangs
		return nil
	}
	j.closed++

	return nil
}
