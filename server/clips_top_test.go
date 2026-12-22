package main

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// Keeping the three most upvoted clips (KeepTopClips): who is ranked and in
// what order, the expiry that gives, what readers are told, and what turning
// the setting off does.

const clipE = "00000000000000e5"

// keepTopOn sets Keep the 3 most upvoted clips.
func keepTopOn(w *clipsWorld, on bool) {
	cfg := w.p.getConfiguration().Clone()
	cfg.KeepTopClips = on
	w.p.setConfiguration(cfg)
}

func topIDsOf(doc *clipsDoc) []string {
	ids := []string{}
	for _, mark := range doc.Top {
		ids = append(ids, mark.ID)
	}

	return ids
}

// readerViews is the list as a reader is given it, by clip id.
func readerViews(t *testing.T, w *clipsWorld, at time.Time) map[string]clipView {
	t.Helper()

	reading, err := w.p.readClips(at, w.p.clipNamesNow(at))
	require.NoError(t, err)

	views := map[string]clipView{}
	for _, view := range reading.clipViewsOf(clipViewer{UserID: "uid-alice"}) {
		views[view.ID] = view
	}

	return views
}

// Five clips of Bob's, two hours old: three, two, one, one and no upvotes.
func seedFiveClips(t *testing.T, w *clipsWorld) {
	t.Helper()

	published := clipsNow.Add(-2 * time.Hour)
	w.seed(t, &clipsDoc{V: 1, Rev: 1, Clips: []clipEntry{
		testClip(clipA, "uid-bob", published, votesAt(clipsNow.Add(-100*time.Minute), "uid-alice", "uid-carol", "uid-dave")),
		testClip(clipB, "uid-bob", published, votesAt(clipsNow.Add(-100*time.Minute), "uid-alice", "uid-carol")),
		testClip(clipC, "uid-bob", published, votesAt(clipsNow.Add(-90*time.Minute), "uid-carol")),
		testClip(clipD, "uid-bob", published, votesAt(clipsNow.Add(-60*time.Minute), "uid-erin")),
		testClip(clipE, "uid-bob", published, nil),
	}, Retention: retentionRecord{Days: 30}})
}

var topPeople = []string{"uid-alice", "uid-bob", "uid-carol", "uid-dave", "uid-erin"}

// The three clips with the most upvotes are ranked, stay past the retention,
// and read as kept; the others go at their usual time. A recompute that
// changes nothing writes nothing.
func TestTheThreeMostUpvotedClipsOutliveTheRetention(t *testing.T) {
	w := newClipsWorld(t, topPeople...)
	seedFiveClips(t, w)
	keepTopOn(w, true)

	w.recompute(t, clipsNow)
	doc := w.stored(t)
	require.Equal(t, []string{clipA, clipB, clipC}, topIDsOf(doc), "one upvote each: Carol's came before Erin's")
	for _, mark := range doc.Top {
		require.Equal(t, clipsNow.UnixMilli(), mark.Since)
	}

	w.recompute(t, clipsNow.Add(time.Minute))
	require.Equal(t, doc.Rev, w.stored(t).Rev, "the same three, in the same order: nothing written")
	require.Equal(t, clipsNow.UnixMilli(), w.stored(t).Top[0].Since, "Since is when it came in")

	views := readerViews(t, w, clipsNow)
	require.Equal(t, 1, views[clipA].Top)
	require.Equal(t, 2, views[clipB].Top)
	require.Equal(t, 3, views[clipC].Top)
	require.Zero(t, views[clipD].Top)
	require.Zero(t, views[clipA].ExpiresAt, "kept: no time to go")
	require.Equal(t, clipsNow.Add(-2*time.Hour+30*24*time.Hour).UnixMilli(), views[clipD].ExpiresAt)

	// A month on, the sweep takes the two that were not kept.
	later := clipsNow.Add(31 * 24 * time.Hour)
	outcome, err := w.p.expireClips(later)
	require.NoError(t, err)
	gone := []string{}
	for _, settled := range outcome.Settled {
		require.Equal(t, clipGoneExpired, settled.Reason)
		gone = append(gone, settled.ID)
	}
	require.ElementsMatch(t, []string{clipD, clipE}, gone)

	views = readerViews(t, w, later)
	require.Len(t, views, 3)
	require.Equal(t, 1, views[clipA].Top)
	require.Zero(t, views[clipC].ExpiresAt)

	// Votes still land on a kept clip past its usual time.
	_, voted, err := w.p.voteClip(clipC, "uid-erin", true, later)
	require.NoError(t, err)
	require.True(t, voted)

	// With the setting off, the readers are told no rank, but a clip in Top
	// is not past its time until the recompute has let it go.
	keepTopOn(w, false)
	views = readerViews(t, w, later)
	require.Len(t, views, 3)
	require.Zero(t, views[clipA].Top)
	require.Zero(t, views[clipA].ExpiresAt)
}

// A clip outvoted, or whose votes are taken back, leaves the top and goes 24
// hours later or at its usual time, whichever is last; one that comes back
// within those hours is kept again.
func TestAClipThatLeavesTheTopGoesADayLater(t *testing.T) {
	w := newClipsWorld(t, topPeople...)
	seedFiveClips(t, w)
	keepTopOn(w, true)
	w.recompute(t, clipsNow)

	later := clipsNow.Add(31 * 24 * time.Hour)
	_, err := w.p.expireClips(later)
	require.NoError(t, err)

	// Carol takes her vote back: C has none left, and leaves.
	_, _, err = w.p.voteClip(clipC, "uid-carol", false, later)
	require.NoError(t, err)
	doc := w.stored(t)
	require.Equal(t, []string{clipA, clipB}, topIDsOf(doc))
	require.Equal(t, later.UnixMilli(), doc.clip(clipC).TopLeft)
	require.Zero(t, doc.clip(clipA).TopLeft)
	require.Equal(t, later.Add(24*time.Hour).UnixMilli(), readerViews(t, w, later)[clipC].ExpiresAt)

	// Back within the day: kept again, its leaving forgotten.
	back := later.Add(time.Hour)
	_, _, err = w.p.voteClip(clipC, "uid-carol", true, back)
	require.NoError(t, err)
	doc = w.stored(t)
	require.Equal(t, []string{clipA, clipB, clipC}, topIDsOf(doc))
	require.Zero(t, doc.clip(clipC).TopLeft)
	require.Equal(t, back.UnixMilli(), doc.Top[2].Since)

	// Out again, and the sweep takes it once the day is up, banking its
	// upvotes as any expiry does.
	gone := back.Add(time.Hour)
	_, _, err = w.p.voteClip(clipC, "uid-carol", false, gone)
	require.NoError(t, err)
	require.Equal(t, gone.UnixMilli(), w.stored(t).clip(clipC).TopLeft)

	outcome, err := w.p.expireClips(gone.Add(23 * time.Hour))
	require.NoError(t, err)
	require.Empty(t, outcome.Settled)

	outcome, err = w.p.expireClips(gone.Add(24 * time.Hour))
	require.NoError(t, err)
	require.Len(t, outcome.Settled, 1)
	require.Equal(t, clipC, outcome.Settled[0].ID)
	require.Equal(t, clipGoneExpired, outcome.Settled[0].Reason)

	// Outvoted rather than unvoted: a fourth clip with more upvotes pushes
	// the third out, and the clip that left stays until its usual time when
	// that is later.
	w2 := newClipsWorld(t, topPeople...)
	w2.seed(t, &clipsDoc{V: 1, Rev: 1, Clips: []clipEntry{
		testClip(clipA, "uid-bob", clipsNow.Add(-time.Hour), votesAt(clipsNow.Add(-time.Hour), "uid-alice", "uid-carol")),
		testClip(clipB, "uid-bob", clipsNow.Add(-time.Hour), votesAt(clipsNow.Add(-time.Hour), "uid-alice", "uid-carol")),
		testClip(clipC, "uid-bob", clipsNow.Add(-time.Hour), votesAt(clipsNow.Add(-time.Hour), "uid-alice")),
	}, Retention: retentionRecord{Days: 30}})
	keepTopOn(w2, true)
	w2.recompute(t, clipsNow)
	fresh := testClip(clipD, "uid-bob", clipsNow, votesAt(clipsNow, "uid-alice", "uid-carol", "uid-dave", "uid-erin"))
	_, err = w2.p.clipsCAS(clipsNow, func(doc *clipsDoc, _ *clipsWrite) (bool, error) {
		return doc.addClip(fresh)
	}, "uid-bob")
	require.NoError(t, err)
	doc = w2.stored(t)
	require.Equal(t, []string{clipD, clipA, clipB}, topIDsOf(doc))
	require.Equal(t, clipsNow.UnixMilli(), doc.clip(clipC).TopLeft)
	require.Equal(t, clipsNow.Add(-time.Hour+30*24*time.Hour).UnixMilli(), readerViews(t, w2, clipsNow)[clipC].ExpiresAt, "its usual time is later than a day")
}

// The order, rule by rule: the count people see; among equals, the clips
// already kept, in their order; then whoever reached the count first; then
// the older clip; then the smaller id. Reports change nothing, and a clip
// past its time is never ranked.
func TestTheTopRankingAndItsTies(t *testing.T) {
	everybody := clipVerdicts{people: map[string]clipVerdict{}}
	for _, person := range append(topPeople, "uid-v1", "uid-v2", "uid-v3", "uid-v4") {
		everybody.people[person] = clipVerdict{eligible: true, known: true}
	}
	rec := retentionRecord{Days: 30}
	now := clipsNow.UnixMilli()
	at := func(minutes int) time.Time { return clipsNow.Add(-time.Duration(minutes) * time.Minute) }
	published := clipsNow.Add(-3 * time.Hour)

	// Kept clips level with a newcomer keep their places, in their order.
	doc := &clipsDoc{V: 1, Clips: []clipEntry{
		testClip(clipA, "uid-bob", published, votesAt(at(10), "uid-alice", "uid-carol")),
		testClip(clipB, "uid-bob", published, votesAt(at(20), "uid-alice", "uid-carol")),
		testClip(clipC, "uid-bob", published, votesAt(at(90), "uid-alice", "uid-carol")),
		testClip(clipD, "uid-bob", published, votesAt(at(5), "uid-alice")),
	}, Top: []topMark{{ID: clipB, Since: 1}, {ID: clipA, Since: 2}, {ID: clipD, Since: 3}}}
	doc.Clips[1].Reports = map[string]int64{"uid-erin": now}
	require.True(t, recomputeTop(doc, true, everybody, rec, now))
	require.Equal(t, []topMark{{ID: clipB, Since: 1}, {ID: clipA, Since: 2}, {ID: clipC, Since: now}}, doc.Top)
	require.Equal(t, now, doc.clip(clipD).TopLeft, "outvoted")
	require.False(t, recomputeTop(doc, true, everybody, rec, now+1), "nothing moves")

	// Among newcomers: the earliest to reach the count, then the older, then
	// the smaller id. A vote of the clipper's own does not count.
	doc = &clipsDoc{V: 1, Clips: []clipEntry{
		testClip(clipA, "uid-bob", published, votesAt(at(5), "uid-alice")),
		testClip(clipB, "uid-bob", published.Add(time.Minute), votesAt(at(30), "uid-alice")),
		testClip(clipC, "uid-bob", published, votesAt(at(30), "uid-alice")),
		testClip(clipD, "uid-bob", published, votesAt(at(30), "uid-alice")),
		testClip(clipE, "uid-bob", published, votesAt(at(60), "uid-bob")),
	}}
	require.True(t, recomputeTop(doc, true, everybody, rec, now))
	require.Equal(t, []string{clipC, clipD, clipB}, topIDsOf(doc))

	// A clip whose voters do not count now has nothing to be ranked by, and
	// nor does one with no upvotes.
	someone := clipVerdicts{people: map[string]clipVerdict{
		"uid-bob":   {eligible: true, known: true},
		"uid-alice": {eligible: false, known: true},
		"uid-carol": {eligible: true, known: true},
	}}
	doc = &clipsDoc{V: 1, Clips: []clipEntry{
		testClip(clipA, "uid-bob", published, votesAt(at(5), "uid-alice")),
		testClip(clipB, "uid-bob", published, votesAt(at(5), "uid-carol")),
		testClip(clipC, "uid-bob", published, nil),
	}}
	require.True(t, recomputeTop(doc, true, someone, rec, now))
	require.Equal(t, []string{clipB}, topIDsOf(doc))

	// Past its time and not kept: never ranked, however upvoted. A clip in
	// its day after leaving still is.
	old := clipsNow.Add(-40 * 24 * time.Hour)
	doc = &clipsDoc{V: 1, Clips: []clipEntry{
		testClip(clipA, "uid-bob", old, votesAt(at(5), "uid-alice", "uid-carol", "uid-dave")),
		testClip(clipB, "uid-bob", old, votesAt(at(5), "uid-alice", "uid-carol")),
		testClip(clipC, "uid-bob", published, votesAt(at(5), "uid-alice")),
	}}
	doc.Clips[1].TopLeft = now - time.Hour.Milliseconds()
	require.True(t, recomputeTop(doc, true, everybody, rec, now))
	require.Equal(t, []string{clipB, clipC}, topIDsOf(doc))
	require.Zero(t, doc.clip(clipB).TopLeft, "back in: its leaving is forgotten")
}

// While anybody in the document is unknown the ranking stands, but an id no
// longer among the clips goes from it at once, the others closing up. Off,
// nobody is waited for.
func TestTheTopWaitsForEverybodyButDropsWhatHasGone(t *testing.T) {
	unknown := clipVerdicts{people: map[string]clipVerdict{
		"uid-bob":   {eligible: true, known: true},
		"uid-alice": {eligible: true, known: true},
		"uid-carol": {known: false},
	}}
	rec := retentionRecord{Days: 30}
	now := clipsNow.UnixMilli()
	published := clipsNow.Add(-time.Hour)

	doc := &clipsDoc{V: 1, Clips: []clipEntry{
		testClip(clipA, "uid-bob", published, votesAt(published, "uid-alice", "uid-carol")),
		testClip(clipC, "uid-bob", published, votesAt(published, "uid-alice")),
		testClip(clipD, "uid-bob", published, votesAt(published, "uid-alice", "uid-carol")),
	}, Top: []topMark{{ID: clipA, Since: 1}, {ID: clipB, Since: 2}, {ID: clipC, Since: 3}}}

	require.True(t, recomputeTop(doc, true, unknown, rec, now))
	require.Equal(t, []topMark{{ID: clipA, Since: 1}, {ID: clipC, Since: 3}}, doc.Top, "D waits for Carol to be known")
	require.False(t, recomputeTop(doc, true, unknown, rec, now))

	require.True(t, recomputeTop(doc, false, unknown, rec, now))
	require.Empty(t, doc.Top)
	require.Equal(t, now, doc.clip(clipA).TopLeft)
	require.Equal(t, now, doc.clip(clipC).TopLeft)
	require.Zero(t, doc.clip(clipD).TopLeft, "never kept")
	require.False(t, recomputeTop(doc, false, unknown, rec, now+1), "off and empty: nothing to do")
}

// Turned off, every kept clip gets its day, even when the sweep is the first
// write to know: the sweep lets them go before it decides what has expired.
func TestTurningKeepTopOffGivesEveryKeptClipADay(t *testing.T) {
	w := newClipsWorld(t, topPeople...)
	seedFiveClips(t, w)
	keepTopOn(w, true)
	w.recompute(t, clipsNow)

	later := clipsNow.Add(31 * 24 * time.Hour)
	_, err := w.p.expireClips(later)
	require.NoError(t, err)
	require.Len(t, w.stored(t).Clips, 3)

	keepTopOn(w, false)
	w.failUser("uid-carol", true)
	off := later.Add(clipPeopleTTL + time.Minute)
	outcome, err := w.p.expireClips(off)
	require.NoError(t, err)
	require.Empty(t, outcome.Settled)
	doc := w.stored(t)
	require.Empty(t, doc.Top)
	for _, id := range []string{clipA, clipB, clipC} {
		require.Equal(t, off.UnixMilli(), doc.clip(id).TopLeft)
	}
	w.failUser("uid-carol", false)

	outcome, err = w.p.expireClips(off.Add(24*time.Hour - time.Minute))
	require.NoError(t, err)
	require.Empty(t, outcome.Settled)

	outcome, err = w.p.expireClips(off.Add(24 * time.Hour))
	require.NoError(t, err)
	require.Len(t, outcome.Settled, 3)
	require.Equal(t, 1+3+2+1, w.stored(t).Banked["uid-bob"].Up, "banked as any expiry is, after D's one")
}

// Saving the setting changed starts the recompute on its own, without
// waiting for a write.
func TestSavingKeepTopRanksAtOnce(t *testing.T) {
	restoreNameRule(t)
	w, _ := startedClipsWorld(t, topPeople...)
	seedFiveClips(t, w)
	require.NoError(t, w.p.recomputeBestClipper(clipsNow))
	require.Empty(t, w.stored(t).Top)

	saved := map[string]any{"enableclips": true, "keeptopclips": false, "broadcastboxurl": ""}
	w.api.On("GetUnsanitizedConfig").Return(&model.Config{PluginSettings: model.PluginSettings{
		Plugins: map[string]map[string]any{manifestID: saved},
	}})
	w.api.On("LoadPluginConfiguration", mock.Anything).Run(func(args mock.Arguments) {
		encoded, err := json.Marshal(saved)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(encoded, args.Get(0)))
	}).Return(nil)
	w.api.On("GetConfig").Return(&model.Config{}).Maybe()
	w.api.On("PublishWebSocketEvent", mock.Anything, mock.Anything, mock.Anything).Return().Maybe()
	w.api.On("KVList", mock.Anything, mock.Anything).Return([]string{}, nil).Maybe()

	require.NoError(t, w.p.OnConfigurationChange())
	w.p.activatedLock.Lock()
	w.p.activated = true
	w.p.activatedLock.Unlock()
	t.Cleanup(w.p.stopPoller)

	require.NoError(t, w.p.OnConfigurationChange())
	require.Empty(t, w.stored(t).Top, "saved with it still off")

	saved["keeptopclips"] = true
	require.NoError(t, w.p.OnConfigurationChange())
	require.Eventually(t, func() bool { return len(w.stored(t).Top) == 3 }, 5*time.Second, 10*time.Millisecond)

	saved["keeptopclips"] = false
	require.NoError(t, w.p.OnConfigurationChange())
	require.Eventually(t, func() bool { return len(w.stored(t).Top) == 0 }, 5*time.Second, 10*time.Millisecond)
	require.Equal(t, clipsNow.UnixMilli(), w.stored(t).clip(clipA).TopLeft)
}

// A kept clip can still be deleted by its clipper or an admin, and its
// upvotes then stop counting, even past its usual time: the top keeps it, so
// its time has not come. Readers see its rank.
func TestDeletingAKeptClip(t *testing.T) {
	for _, deleter := range []string{"uid-bob", "uid-erin"} {
		t.Run(deleter, func(t *testing.T) {
			w, _ := startedClipsWorld(t, topPeople...)
			clipsAdmins(w.api, "uid-erin")
			keepTopOn(w, true)
			publishFixtureClip(t, w.p, testClip(clipA, "uid-bob", clipsNow.Add(-time.Hour), votesAt(clipsNow.Add(-time.Minute), "uid-carol", "uid-dave")), false)
			require.Equal(t, []string{clipA}, topIDsOf(w.stored(t)))

			later := clipsNow.Add(31 * 24 * time.Hour)
			setClipsClock(w.p, later)

			clip := w.call(t, "uid-carol", clipCall{method: http.MethodGet, target: clipsPath + "/clip?id=" + clipA})
			require.Equal(t, http.StatusOK, clip.Code, clip.Body.String())
			require.Contains(t, clip.Body.String(), `"expiresAt":0,`)
			require.Contains(t, clip.Body.String(), `"top":1`)

			cards := w.call(t, "uid-carol", clipCall{method: http.MethodGet, target: clipsPath + "/cards?ids=" + clipA})
			require.Equal(t, http.StatusOK, cards.Code, cards.Body.String())
			require.Contains(t, cards.Body.String(), `"expiresAt":0,`)
			require.Contains(t, cards.Body.String(), `"top":1`)

			response := w.call(t, deleter, clipCall{method: http.MethodDelete, target: clipsPath + "/clip?id=" + clipA})
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			doc := w.stored(t)
			require.Empty(t, doc.Clips)
			require.Empty(t, doc.Top)
			require.Zero(t, doc.Banked["uid-bob"].Up, "a delete voids the upvotes of a clip whose time has not come")
			require.Zero(t, doc.Banked["uid-bob"].Clips)
		})
	}
}

// A clip that left the top is kept for a day after it left. Deleted by its
// clipper or an admin within that day, past its usual time, its upvotes stop
// counting. Once the day is over its time has come, and a delete that gets
// there before the sweep banks its upvotes, as the sweep would have.
func TestDeletingAClipInItsDayAfterTheTop(t *testing.T) {
	leftAt := clipsNow.Add(30*24*time.Hour - 2*time.Hour)
	inTheDay := clipsNow.Add(30 * 24 * time.Hour)
	dayOver := leftAt.Add(25 * time.Hour)

	world := func(t *testing.T) *clipsWorld {
		t.Helper()

		w, _ := startedClipsWorld(t, topPeople...)
		clipsAdmins(w.api, "uid-erin")
		keepTopOn(w, true)
		publishFixtureClip(t, w.p, testClip(clipA, "uid-bob", clipsNow.Add(-time.Hour), votesAt(clipsNow.Add(-time.Minute), "uid-carol", "uid-dave")), false)
		require.Equal(t, []string{clipA}, topIDsOf(w.stored(t)))

		keepTopOn(w, false)
		w.recompute(t, leftAt)
		doc := w.stored(t)
		require.Empty(t, doc.Top)
		require.Equal(t, leftAt.UnixMilli(), doc.clip(clipA).TopLeft)

		return w
	}

	for _, deleter := range []string{"uid-bob", "uid-erin"} {
		t.Run("in the day, "+deleter, func(t *testing.T) {
			w := world(t)
			setClipsClock(w.p, inTheDay)
			require.Greater(t, inTheDay.UnixMilli(), clipRetentionExpiresAt(w.stored(t).clip(clipA).CreatedAt, retentionRecord{Days: 30}), "past its usual time")

			response := w.call(t, deleter, clipCall{method: http.MethodDelete, target: clipsPath + "/clip?id=" + clipA})
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			doc := w.stored(t)
			require.Empty(t, doc.Clips)
			require.Zero(t, doc.Banked["uid-bob"].Up)
		})
	}

	for _, reason := range []string{clipGoneClipper, clipGoneAdmin} {
		t.Run("day over, "+reason, func(t *testing.T) {
			w := world(t)

			outcome, err := w.p.settleClips(map[string]string{clipA: reason}, dayOver)
			require.NoError(t, err)
			require.Len(t, outcome.Settled, 1)
			require.Equal(t, clipGoneExpired, outcome.Settled[0].Reason)
			require.Equal(t, 2, outcome.Settled[0].Banked)
			require.Equal(t, 2, w.stored(t).Banked["uid-bob"].Up)
		})
	}
}

// The System Console's count of clips a lowered retention still holds leaves
// out the kept clips, and those whose day after leaving holds them longer.
func TestPendingRemovalsLeaveKeptClipsOut(t *testing.T) {
	t0 := clipsNow.UnixMilli()
	rec := retentionRecord{Days: 3, PrevDays: 30, ChangedAt: t0}
	tenDaysOld := clipsNow.Add(-10 * 24 * time.Hour)

	doc := &clipsDoc{V: 1, Clips: []clipEntry{
		testClip(clipA, "uid-bob", tenDaysOld, nil),
		testClip(clipB, "uid-bob", tenDaysOld, nil),
		testClip(clipC, "uid-bob", tenDaysOld, nil),
		testClip(clipD, "uid-bob", tenDaysOld, nil),
	}, Top: []topMark{{ID: clipB, Since: 1}}}
	doc.Clips[2].TopLeft = t0 + time.Hour.Milliseconds()
	doc.Clips[3].TopLeft = t0 - 23*time.Hour.Milliseconds()

	clock := clipClock{rec: rec, top: topRanks(doc)}
	pending, end := clipsKeptPending(doc, clock, t0+time.Hour.Milliseconds())
	require.Equal(t, 2, pending, "A by the grace, D whose day ends before the grace does")
	require.Equal(t, t0+retentionGraceMs, end)
}

// The snapshot says the setting is on, and the version moves with the ranks
// while it is; with the setting off and nothing kept, the version is what it
// always was.
func TestTheClipsVersionMovesWithTheRanks(t *testing.T) {
	w := newClipsWorld(t, topPeople...)
	seedFiveClips(t, w)
	now := clipsNow.UnixMilli()
	viewOf := func(doc *clipsDoc, cfg *configuration) *clipsView {
		return clipsViewOf(doc, cfg, true, now, w.p.clips().verdictsFor(clipPeopleOf(doc), doc.Blocked).eligible, w.p.handleSecret)
	}

	w.recompute(t, clipsNow)
	off := w.p.getConfiguration()
	before := viewOf(w.stored(t), off)
	require.Empty(t, w.stored(t).Top, "off: nothing ranked")
	require.False(t, before.KeepTop)

	keepTopOn(w, true)
	on := w.p.getConfiguration()
	require.True(t, viewOf(w.stored(t), on).KeepTop)

	w.recompute(t, clipsNow)
	ranked := w.stored(t)
	view := viewOf(ranked, on)
	require.NotEqual(t, before.Version, view.Version)

	swapped := w.stored(t)
	swapped.Top[0], swapped.Top[1] = swapped.Top[1], swapped.Top[0]
	require.NotEqual(t, view.Version, viewOf(swapped, on).Version, "the same clips kept, ranked otherwise")

	// Off, with nothing kept any more, as it was before.
	keepTopOn(w, false)
	emptied := w.stored(t)
	emptied.Top = nil
	require.Equal(t, before.Version, viewOf(emptied, w.p.getConfiguration()).Version)
}
