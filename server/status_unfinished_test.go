package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/stretchr/testify/require"
)

// Broadcast Box's list of streams is read as far as it can be. What was read
// counts as it does in a whole list, and of a stream that was not read nothing
// is known: it is treated as every stream is by a poll that fails.

// readableList is a Broadcast Box whose list is whole, or reads as far as its
// last entry here and no further.
type readableList struct {
	mu      sync.Mutex
	entries []string
	why     error // what reading on after the entries comes to; nil when the list is whole
}

func (l *readableList) client() *http.Client {
	return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/api/status" {
			return &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody, Request: r}, nil
		}

		l.mu.Lock()
		defer l.mu.Unlock()

		list := "[" + strings.Join(l.entries, ",")
		var body io.Reader = strings.NewReader(list + "]\n")
		if l.why != nil {
			if len(l.entries) > 0 {
				list += ","
			}
			body = io.MultiReader(strings.NewReader(list+`{"streamKey":"videokey-`), iotest.ErrReader(l.why))
		}

		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(body), Request: r}, nil
	})}
}

// whole and upTo say how the next polls find the list, its streams by key.
func (l *readableList) whole(keys ...string)           { l.set(nil, keys) }
func (l *readableList) upTo(why error, keys ...string) { l.set(why, keys) }

func (l *readableList) set(why error, keys []string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.why, l.entries = why, nil
	for _, key := range keys {
		l.entries = append(l.entries, listedStream(key, ""))
	}
}

// newUnfinishedWorld is Dave streaming with everything on that a stream's end
// takes from him (graceWorld), beside Bob, on a Broadcast Box whose list may
// not be readable to its end.
func newUnfinishedWorld(t *testing.T) (*graceWorld, *readableList) {
	t.Helper()

	g, list := newGraceWorld(t), &readableList{}
	g.p.httpClient = list.client()

	return g, list
}

const listUnfinished = "Broadcast Box's list of who is live could not be read to its end, so somebody who is live may be missing here. Ask an admin to check the server."

// A stream that a list was not read as far as keeps its last known card, and
// all it has, for as many ticks as a failed poll keeps everybody's, however the
// list came to end. Those that were read stay for as long as they are, and the
// panel says all the while that the list was not whole.
func TestAStreamThatWasNotReadIsNotTakenForOneThatEnded(t *testing.T) {
	for name, why := range map[string]error{
		"out of time": context.DeadlineExceeded,
		"broken off":  io.ErrUnexpectedEOF,
		"too long":    errStatusTooLong,
	} {
		t.Run(name, func(t *testing.T) {
			g, list := newUnfinishedWorld(t)
			dave, bob := g.handle("videokey-dave"), g.handle("videokey-bob")

			list.whole("videokey-bob", "videokey-dave")
			g.tick(t)
			g.requireOnAir(t)
			require.Empty(t, g.p.getSnapshot().Error)
			card := cardFor(t, g.p.getSnapshot().Streams, dave)

			list.upTo(why, "videokey-bob")
			for tick := 1; tick <= pollFailuresBeforeEmpty; tick++ {
				g.tick(t)
				g.refresh(t)
				g.refresh(t)

				shown := g.p.getSnapshot()
				require.Equal(t, listUnfinished, shown.Error)
				require.Len(t, shown.Streams, 2, "tick %d", tick)
				require.JSONEq(t, string(mustJSON(t, card)), string(mustJSON(t, cardFor(t, shown.Streams, dave))))
				g.requireKept(t, "the list was not read as far as him")
			}

			// Then the card goes. The recording and What's on? still have no
			// evidence that he has stopped, and Bob was read all along.
			for range 2 * pollFailuresBeforeEmpty {
				g.tick(t)

				shown := g.p.getSnapshot()
				require.Equal(t, listUnfinished, shown.Error)
				require.False(t, hasCard(shown.Streams, dave))
				require.True(t, hasCard(shown.Streams, bob))
			}
			require.Zero(t, g.recorder(t, "videokey-dave").look().stops)
			require.Contains(t, g.whatsOn(t), "uid-dave")

			// Read again, he is as he was, in the same recording; and gone from
			// a whole list, he has ended.
			list.upTo(why, "videokey-dave")
			g.tick(t)
			require.True(t, hasCard(g.p.getSnapshot().Streams, dave))
			g.requireKept(t, "he was read again")
			require.Equal(t, 1, g.madeFor("videokey-dave"))

			list.whole("videokey-bob")
			g.tick(t)
			require.Empty(t, g.p.getSnapshot().Error)
			require.False(t, hasCard(g.p.getSnapshot().Streams, dave))
			g.requireKept(t, "one missed tick is inside the grace")
			g.tick(t)
			g.requireGone(t)
		})
	}
}

// One poll may read a list further than the next, or in another order. Every
// stream that is read again within the ticks of grace stays shown throughout,
// and polls that read nothing at all count towards the same grace.
func TestEachStreamHasItsOwnTicksOfGrace(t *testing.T) {
	g, list := newUnfinishedWorld(t)
	dave, bob := g.handle("videokey-dave"), g.handle("videokey-bob")

	list.whole("videokey-bob", "videokey-dave")
	g.tick(t)
	for range 3 {
		list.upTo(io.ErrUnexpectedEOF, "videokey-bob")
		for range pollFailuresBeforeEmpty {
			g.tick(t)
			require.Len(t, g.p.getSnapshot().Streams, 2)
		}
		list.upTo(io.ErrUnexpectedEOF, "videokey-dave")
		g.tick(t)
		require.Len(t, g.p.getSnapshot().Streams, 2)
	}

	// Bob was not read on the last tick, and now nobody is.
	list.upTo(io.ErrUnexpectedEOF)
	for tick := 2; tick <= pollFailuresBeforeEmpty; tick++ {
		g.tick(t)
		require.True(t, hasCard(g.p.getSnapshot().Streams, bob), "tick %d", tick)
	}
	g.tick(t)
	require.False(t, hasCard(g.p.getSnapshot().Streams, bob))
	require.True(t, hasCard(g.p.getSnapshot().Streams, dave))
	g.tick(t)
	require.Empty(t, g.p.getSnapshot().Streams)
	require.Equal(t, listUnfinished, g.p.getSnapshot().Error, "an empty list says why")
	require.Zero(t, g.recorder(t, "videokey-dave").look().stops)
}

// A stream that was read, and is not on the air, has ended whatever the rest of
// the list says.
func TestAStreamReadAsOffTheAirKeepsNoCard(t *testing.T) {
	g, list := newUnfinishedWorld(t)
	list.whole("videokey-bob", "videokey-dave")
	g.tick(t)

	list.mu.Lock()
	list.why, list.entries = io.ErrUnexpectedEOF, []string{`{"streamKey":"videokey-dave","videoTracks":[]}`}
	list.mu.Unlock()
	g.tick(t)

	require.False(t, hasCard(g.p.getSnapshot().Streams, g.handle("videokey-dave")))
	require.True(t, hasCard(g.p.getSnapshot().Streams, g.handle("videokey-bob")))
}

// Nothing is said of a stream that was not read: a choice in What's on? is not
// marked as aired by its last known card, no recording starts from it, and a
// stream whose recording its streamer has switched off still says so.
func TestALastKnownCardIsNoNewsOfItsStream(t *testing.T) {
	g, list := newUnfinishedWorld(t)
	dave := g.handle("videokey-dave")
	require.Equal(t, http.StatusOK, g.switchClipping(t, "uid-dave", false).Code)

	list.whole("videokey-bob", "videokey-dave")
	g.tick(t)
	require.Equal(t, clipStateOff, cardFor(t, g.p.getSnapshot().Streams, dave).Clip)

	g.kvSet(kvNowPlaying, mustJSON(t, nowPlayingDoc{Version: nowPlayingVersion, Entries: map[string]nowPlayingEntry{
		"uid-dave": {Category: categoryGame, Title: "Arma Reforger", SetAt: time.Now().UnixMilli()},
	}}))
	list.upTo(io.ErrUnexpectedEOF, "videokey-bob")
	g.tick(t)
	require.False(t, g.whatsOn(t)["uid-dave"].Aired)
	require.Equal(t, clipStateOff, cardFor(t, g.p.getSnapshot().Streams, dave).Clip)

	require.Equal(t, http.StatusOK, g.switchClipping(t, "uid-dave", true).Code)
	g.tick(t)
	require.True(t, hasCard(g.p.getSnapshot().Streams, dave))
	require.Zero(t, g.madeFor("videokey-dave"))
}

// Who is watching a stream that was not read, what they may clip and the
// stream's picture are remembered as they were, however long ago they were last
// heard of. For a stream that was read, a session it no longer lists has closed.
func TestWhatIsKnownOfAStreamThatWasNotReadIsKept(t *testing.T) {
	g, list := newUnfinishedWorld(t)
	dave, bob := g.handle("videokey-dave"), g.handle("videokey-bob")
	cfg := g.p.getConfiguration().Clone()
	cfg.ShowWatchers, cfg.LivePreviews = true, true
	g.p.setConfiguration(cfg)

	watched := func(key, session string) string {
		return strings.Replace(listedStream(key, ""), `"sessions":[]`, `"sessions":[{"id":"`+session+`"}]`, 1)
	}
	opened := time.Now().Add(-2 * watcherSessionMemory)
	for session, handle := range map[string]string{"session-on-daves": dave, "session-on-bobs": bob} {
		g.p.watchers().record(session, "uid-dave", handle, opened)
		g.p.noteClipViewer(session, "uid-dave", handle, opened)
	}
	list.mu.Lock()
	list.entries = []string{watched("videokey-bob", "session-on-bobs"), watched("videokey-dave", "session-on-daves")}
	list.mu.Unlock()
	g.tick(t)
	require.Len(t, cardFor(t, g.p.getSnapshot().Streams, dave).Watchers, 1)

	// All of it long ago.
	g.p.watchers().lock.Lock()
	for _, session := range g.p.watchers().sessions {
		session.seen = opened
	}
	g.p.watchers().lock.Unlock()
	g.p.stills().lock.Lock()
	for _, handle := range []string{dave, bob} {
		g.p.stills().entries[handle] = &stillEntry{
			picture:  &stillPicture{data: []byte("jpeg"), version: "v1", at: time.Now()},
			lastLive: time.Now().Add(-2 * stillOffAirGrace),
		}
	}
	g.p.stills().bytes = 2 * len("jpeg")
	g.p.stills().lock.Unlock()

	list.upTo(io.ErrUnexpectedEOF, "videokey-bob")
	for range pollFailuresBeforeEmpty {
		g.tick(t)
		require.Len(t, cardFor(t, g.p.getSnapshot().Streams, dave).Watchers, 1)
		require.Empty(t, cardFor(t, g.p.getSnapshot().Streams, bob).Watchers)
		require.NotNil(t, g.p.stills().current(dave, true, time.Now()))
	}
	require.Equal(t, map[string]string{"session-on-daves": "uid-dave"}, rememberedSessions(g.p.watchers()))
	require.True(t, g.p.clips().viewers.watching("uid-dave", dave, time.Now()))
	require.False(t, g.p.clips().viewers.watching("uid-dave", bob, time.Now()))

	// Faces switched off come off the last known cards too.
	list.whole("videokey-bob", "videokey-dave")
	g.tick(t)
	faceless := cfg.Clone()
	faceless.ShowWatchers = false
	held := *g.p.getSnapshot()
	held.Streams = slices.Clone(held.Streams)
	for i := range held.Streams {
		held.Streams[i].Watchers, held.Streams[i].Others = []apiWatcher{{UserID: "uid-dave", Who: "Dave"}}, 1
	}
	g.p.setSnapshot(&held)
	g.p.setConfiguration(faceless)
	list.upTo(io.ErrUnexpectedEOF, "videokey-bob")
	g.tick(t)
	require.Empty(t, cardFor(t, g.p.getSnapshot().Streams, dave).Watchers)
	require.Zero(t, cardFor(t, g.p.getSnapshot().Streams, dave).Others)
}

// Airtime is credited to a stream only on a poll that read it, and then for all
// of it: polls that read a list only so far are no time watched of the streams
// after that, whether those were on before or came on since.
func TestAStreamThatWasNotReadIsPaidOnceItIs(t *testing.T) {
	p, store := kvBackedPlugin()
	cfg := leaderboardConfig()
	at := atUTC(9, 18, 10)
	minutes := func(n int) time.Time { return at.Add(time.Duration(n) * time.Minute) }

	bob := live("videokey-bob", "Bob", at.Format(time.RFC3339Nano))
	dave := live("videokey-dave", "Dave", at.Format(time.RFC3339Nano))
	erin := live("videokey-erin", "Erin", minutes(10).Format(time.RFC3339Nano))

	p.recordStreamTime([]apiStream{bob, dave}, cfg, minutes(5))

	// Longer than a mark is kept for a stream that is off the air.
	last := 5 + 2*int(sessionRetentionMS/time.Minute.Milliseconds())
	for minute := 6; minute <= last; minute++ {
		p.creditStreamTime([]apiStream{bob}, cfg, minutes(minute), false)

		totals := mustLoad(t, p, kvStatsTotals)
		require.Equal(t, int64(minute*60), totals["videokey-bob"].Seconds)
		require.Equal(t, int64(5*60), totals["videokey-dave"].Seconds, "nobody saw it")
	}

	// The plugin starting again in between changes nothing.
	p, _ = kvBackedPluginOn(store)
	p.creditStreamTime([]apiStream{bob}, cfg, minutes(last), false)

	p.recordStreamTime([]apiStream{bob, dave, erin}, cfg, minutes(last+1))
	totals := mustLoad(t, p, kvStatsTotals)
	require.Equal(t, int64((last+1)*60), totals["videokey-bob"].Seconds)
	require.Equal(t, int64((last+1)*60), totals["videokey-dave"].Seconds)
	require.Equal(t, int64((last+1-10)*60), totals["videokey-erin"].Seconds)
}

// However many streams come and go while the lists are not whole, nobody is
// paid twice for the same time.
func TestNoTimeIsCreditedTwiceWhileTheListIsNotWhole(t *testing.T) {
	p, _ := kvBackedPlugin()
	cfg := leaderboardConfig()
	at := atUTC(9, 18, 10)
	minutes := func(n int) time.Time { return at.Add(time.Duration(n) * time.Minute) }

	p.recordStreamTime(nil, cfg, at)
	bob := live("videokey-bob", "Bob", minutes(1).Format(time.RFC3339Nano))
	for minute := 2; minute <= 61; minute++ {
		streams := []apiStream{}
		if minute%2 == 1 {
			streams = append(streams, bob)
		}
		for i := range maxStreams - 1 {
			streams = append(streams, live(fmt.Sprintf("videokey-%d-%d", minute%3, i), "", minutes(1).Format(time.RFC3339Nano)))
		}
		p.creditStreamTime(streams, cfg, minutes(minute), false)

		marks, err := p.loadSessions()
		require.NoError(t, err)
		require.LessOrEqual(t, len(marks), maxTrackedStreamers)
	}
	paid := hours(p, kvStatsTotals, "videokey-bob")
	require.LessOrEqual(t, paid, int64(3600))
	require.Greater(t, paid, int64(1800), "nearly all of it")

	// Nor after a restart, with only the store to go by.
	p.lastPollAt = 0
	marks, err := p.loadSessions()
	require.NoError(t, err)
	delete(marks, "videokey-bob")
	require.NoError(t, p.saveSessionMarks(kvStatsSessions, marks))
	p.recordStreamTime([]apiStream{bob}, cfg, minutes(62))
	require.LessOrEqual(t, hours(p, kvStatsTotals, "videokey-bob"), paid+60)
}

// In a full table a stream keeps its row while it is live, and for as long
// after as it has a mark: through a list that was not read as far as it, one it
// was missing from, an import and a restored backup. What made room is not
// taken for hours that went missing.
func TestAFullTableKeepsWhoeverWasLiveAMomentAgo(t *testing.T) {
	p, store := kvBackedPlugin()
	cfg := leaderboardConfig()
	p.setConfiguration(cfg)
	at := atUTC(9, 18, 10)
	minutes := func(n int) time.Time { return at.Add(time.Duration(n) * time.Minute) }
	full := statTable{}
	for i := range maxTrackedStreamers {
		full[fmt.Sprintf("videokey-%d", i)] = statEntry{Seconds: int64(36000 + i)}
	}
	seedTotals(t, store, full)
	p.backupStats("4.11.1")
	nothingMissing := func() {
		t.Helper()
		require.Len(t, mustLoad(t, p, kvStatsTotals), maxTrackedStreamers)
		missing, _ := p.backupAhead()
		require.Zero(t, missing)
	}

	erin := live("videokey-erin", "Erin", at.Format(time.RFC3339Nano))
	p.recordStreamTime([]apiStream{erin}, cfg, minutes(60))
	nothingMissing()
	for i, whole := range []bool{false, true} {
		other := live(fmt.Sprintf("videokey-new-%d", i), "", minutes(60).Format(time.RFC3339Nano))
		p.creditStreamTime([]apiStream{other}, cfg, minutes(61+i), whole)
		require.Equal(t, int64(3600), hours(p, kvStatsTotals, "videokey-erin"))
		nothingMissing()
	}

	_, err := p.applyTable(kvStatsTotals, statTable{"videokey-imported": {Seconds: 50000}}, "merge")
	require.NoError(t, err)
	require.Equal(t, int64(3600), hours(p, kvStatsTotals, "videokey-erin"))
	require.Equal(t, int64(50000), hours(p, kvStatsTotals, "videokey-imported"))
	nothingMissing()

	// The copy has the streams that made room; they are the ones to make it again.
	restored, err := p.restoreBackup()
	require.NoError(t, err)
	require.Zero(t, restored)
	require.Equal(t, int64(3600), hours(p, kvStatsTotals, "videokey-erin"))
	nothingMissing()

	p.backupStats("4.11.2")
	require.Equal(t, "4.11.2", p.loadBackup().PluginVersion)
	nothingMissing()

	// Hours gone from a stream that is there are missing, full or not.
	table := mustLoad(t, p, kvStatsTotals)
	table["videokey-900"] = statEntry{Seconds: 900}
	require.NoError(t, p.saveStats(kvStatsTotals, table))
	missing, _ := p.backupAhead()
	require.Equal(t, int64(36000), missing)

	// Lists that were not whole for longer than a mark lasts, and then a whole one
	// without her.
	frank := live("videokey-frank", "Frank", minutes(180).Format(time.RFC3339Nano))
	p.recordStreamTime([]apiStream{frank}, cfg, minutes(181))
	for minute := 182; minute <= 220; minute++ {
		p.creditStreamTime([]apiStream{frank}, cfg, minutes(minute), false)
	}
	p.recordStreamTime([]apiStream{live("videokey-newer", "", minutes(220).Format(time.RFC3339Nano))}, cfg, minutes(221))
	require.Equal(t, int64(40*60), hours(p, kvStatsTotals, "videokey-frank"))
}

// A stream that made room and is back starts from nothing in the table. The copy
// keeps its hours from before, also once the others have streamed for longer than
// it is short of.
func TestTheBackupKeepsTheHoursOfAStreamThatIsBack(t *testing.T) {
	p, store := kvBackedPlugin()
	cfg := leaderboardConfig()
	p.setConfiguration(cfg)
	full := statTable{}
	for i := range maxTrackedStreamers {
		full[fmt.Sprintf("videokey-%d", i)] = statEntry{Seconds: int64(36000 + i)}
	}
	seedTotals(t, store, full)
	p.backupStats("4.11.1")

	table := mustLoad(t, p, kvStatsTotals)
	table["videokey-0"] = statEntry{Seconds: 3600}
	table["videokey-900"] = statEntry{Seconds: 90000}
	require.NoError(t, p.saveStats(kvStatsTotals, table))

	p.backupStats("4.11.2")
	backup := p.loadBackup()
	require.Equal(t, "4.11.2", backup.PluginVersion)
	require.EqualValues(t, 36000, backup.Entries["videokey-0"].Seconds)
	require.EqualValues(t, 90000, backup.Entries["videokey-900"].Seconds)
	require.Equal(t, totalSeconds(backup.Entries), backup.Seconds)
	missing, _ := p.backupAhead()
	require.EqualValues(t, 36000-3600, missing)

	restored, err := p.restoreBackup()
	require.NoError(t, err)
	require.Equal(t, 1, restored)
	require.EqualValues(t, 36000, hours(p, kvStatsTotals, "videokey-0"))
	missing, _ = p.backupAhead()
	require.Zero(t, missing)
}

// However many new streams come one after another, they take each other's places
// in a full table and no more of the others' than can be live at once, and the
// backup has whatever made room.
func TestManyNewStreamsTakeEachOthersPlaces(t *testing.T) {
	p, store := kvBackedPlugin()
	cfg := leaderboardConfig()
	cfg.StreamNameOverrides = "videokey-radio = Radio"
	p.setConfiguration(cfg)
	linkForTest(store, "uid-dave", "videokey-dave")
	at := atUTC(9, 18, 10)
	full := statTable{"videokey-dave": {Seconds: 700}, "videokey-radio": {Seconds: 800}}
	for i := range maxTrackedStreamers - len(full) {
		full[fmt.Sprintf("videokey-%d", i)] = statEntry{Seconds: int64(36000 + i)}
	}
	seedTotals(t, store, full)
	p.backupStats("4.11.1")

	for round := 1; round <= 3; round++ {
		streams := []apiStream{}
		for i := range maxStreams {
			streams = append(streams, live(fmt.Sprintf("videokey-%d-%d", round, i), "", at.Format(time.RFC3339Nano)))
		}
		p.recordStreamTime(streams, cfg, at.Add(time.Duration(round)*5*time.Minute))
	}
	stayed := func() int {
		table, n := mustLoad(t, p, kvStatsTotals), 0
		for key, row := range full {
			if table[key] == row {
				n++
			}
		}

		return n
	}
	require.Equal(t, maxTrackedStreamers-maxStreams, stayed())
	missing, _ := p.backupAhead()
	require.Zero(t, missing)

	// A start later the copy still has them all, and a restore brings them back.
	p.backupStats("4.11.2")
	backup := p.loadBackup()
	require.Equal(t, "4.11.2", backup.PluginVersion)
	require.Equal(t, totalSeconds(backup.Entries), backup.Seconds)
	require.LessOrEqual(t, len(backup.Entries), 2*maxTrackedStreamers)
	missing, _ = p.backupAhead()
	require.Zero(t, missing)
	require.NoError(t, p.saveSessionMarks(kvStatsSessions, sessionMarks{}))
	restored, err := p.restoreBackup()
	require.NoError(t, err)
	require.Equal(t, maxStreams, restored)
	require.Equal(t, maxTrackedStreamers, stayed())

	// Nobody linked or named makes room, so without theirs hours are missing.
	for _, key := range []string{"videokey-dave", "videokey-radio"} {
		table := mustLoad(t, p, kvStatsTotals)
		delete(table, key)
		table["videokey-instead"] = statEntry{Seconds: 1}
		require.NoError(t, p.saveStats(kvStatsTotals, table))
		missing, _ = p.backupAhead()
		require.Equal(t, full[key].Seconds-1, missing, key)
		p.backupStats("4.11.3")
		require.Equal(t, "4.11.2", p.loadBackup().PluginVersion)
		table[key] = full[key]
		delete(table, "videokey-instead")
		require.NoError(t, p.saveStats(kvStatsTotals, table))
	}
}

// Of too many session marks the ones to go are those of the streams read
// longest ago, whether or not the lists were whole, and never one read now.
func TestTheMarksReadLongestAgoGoFirst(t *testing.T) {
	at := atUTC(9, 18, 10)
	marks, present := sessionMarks{}, map[string]bool{}
	for i := range maxTrackedStreamers + 2 {
		marks[fmt.Sprintf("videokey-%04d", i)] = sessionMark{Start: at.Format(time.RFC3339Nano), Credited: int64(maxTrackedStreamers + 2 - i)}
	}
	last := fmt.Sprintf("videokey-%04d", maxTrackedStreamers+1)
	present[last] = true
	require.True(t, dropOldestMarks(marks, present))
	require.Len(t, marks, maxTrackedStreamers)
	require.Contains(t, marks, "videokey-0000")
	require.Contains(t, marks, last)
	require.NotContains(t, marks, fmt.Sprintf("videokey-%04d", maxTrackedStreamers))
	require.NotContains(t, marks, fmt.Sprintf("videokey-%04d", maxTrackedStreamers-1))
}

// The poll itself credits time from the streams it read, never from a last
// known card, and somebody watching a stream that was not read is not taken for
// watching it either.
func TestNoTimeIsCreditedFromALastKnownCard(t *testing.T) {
	g, list := newUnfinishedWorld(t)
	cfg := g.p.getConfiguration().Clone()
	cfg.EnableLeaderboard, cfg.TopWatchers = true, true
	g.p.setConfiguration(cfg)

	began := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)
	since := func(key string) string {
		return strings.Replace(listedStream(key, ""), "2026-09-01T18:46:53.421749032Z", began, 1)
	}
	card := g.recordingWorld.onAir("videokey-erin", 1, time.Now().Add(-time.Hour))
	g.p.setSnapshot(&snapshot{Streams: []apiStream{card}, Configured: true})
	g.p.watchers().record("session-on-erins", "uid-dave", card.Handle, time.Now().Add(-time.Minute))
	g.p.watchPollAt = time.Now().Add(-time.Minute).UnixMilli()

	list.mu.Lock()
	list.why, list.entries = io.ErrUnexpectedEOF, []string{since("videokey-bob")}
	list.mu.Unlock()
	g.tick(t)

	require.True(t, hasCard(g.p.getSnapshot().Streams, card.Handle))
	totals := mustLoad(t, g.p, kvStatsTotals)
	require.GreaterOrEqual(t, totals["videokey-bob"].Seconds, int64(3600))
	require.NotContains(t, totals, "videokey-erin")
	require.Empty(t, mustLoad(t, g.p, kvWatchTotals))
}

// The last known cards count towards the most streams the panel shows.
func TestLastKnownCardsStayWithinTheMostStreamsShown(t *testing.T) {
	g, list := newUnfinishedWorld(t)
	keys := func(name string, n int) (keys []string) {
		for i := range n {
			keys = append(keys, "videokey-"+name+"-"+strconv.Itoa(i))
		}
		return keys
	}

	list.whole(keys("before", maxStreams)...)
	g.tick(t)
	list.upTo(io.ErrUnexpectedEOF, keys("now", maxStreams/2)...)
	g.tick(t)

	shown := g.p.getSnapshot().Streams
	require.Len(t, shown, maxStreams)
	for _, key := range keys("now", maxStreams/2) {
		require.True(t, hasCard(shown, g.handle(key)), key)
	}
}

// A poll that is called off while it reads, for a settings save or the plugin
// stopping, publishes nothing, however much of the list it had read.
func TestAPollCalledOffWhileItReadsPublishesNothing(t *testing.T) {
	g, list := newUnfinishedWorld(t)
	list.whole("videokey-bob", "videokey-dave")
	g.tick(t)
	before := g.p.getSnapshot()

	ctx, cancel := context.WithCancel(t.Context())
	list.upTo(context.Canceled, "videokey-bob")
	reading := g.p.httpClient.Transport
	g.p.httpClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		cancel()
		return reading.RoundTrip(r)
	})}
	g.p.pollOnce(ctx, true)

	require.Same(t, before, g.p.getSnapshot())
}

// fetchStatus hands over what it read with the reason it read no further, and
// never a key in it.
func TestAnUnfinishedListIsReturnedWithItsReason(t *testing.T) {
	g, list := newUnfinishedWorld(t)

	why := errors.New("the line went quiet")
	list.upTo(why, "videokey-bob", "videokey-dave")
	streams, err := g.p.fetchStatus(t.Context(), g.p.getConfiguration())
	require.Len(t, streams, 2)
	require.ErrorIs(t, err, errStatusUnfinished)
	require.ErrorIs(t, err, why)
	require.NotContains(t, err.Error(), "videokey")

	list.whole("videokey-bob", "videokey-dave")
	streams, err = g.p.fetchStatus(t.Context(), g.p.getConfiguration())
	require.Len(t, streams, 2)
	require.NoError(t, err)
}
