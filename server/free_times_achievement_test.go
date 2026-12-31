package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// seedHours seeds the store with somebody's hours each, as an editor saved
// them.
func seedHours(t *testing.T, store map[string][]byte, rev string, people ...string) {
	t.Helper()

	doc := hoursDoc{Version: hoursFormat, Rev: rev, People: map[string]workHours{}}
	for _, userID := range people {
		doc.People[userID] = workHours{
			Zone:   "Asia/Kathmandu",
			Shifts: []workShift{{Days: []int{2}, From: "09:07", To: "17:13"}},
			Off:    []daysOff{{First: "2031-10-09", Last: "2031-10-10"}},
			At:     1_790_000_000_000,
		}
	}
	encoded, err := json.Marshal(doc)
	require.NoError(t, err)
	store[kvHours] = encoded
}

// Whoever has their free times in Plans has the achievement, from before it
// was new too, and nobody has it once they are removed. It says that they are
// there, and nothing of what they are.
func TestAddingFreeTimesIsAnAchievement(t *testing.T) {
	p, store, _ := achievementWorld(t, []string{"uid-bob", "uid-dave", "uid-gone"}, "uid-gone")
	seedTable(t, store, kvStatsTotals, statTable{"videokey-bob": {Seconds: 20 * hour}})
	seedHours(t, store, "first", "uid-bob", "uid-dave", "uid-gone", "uid-nobody")

	current := refreshAchievements(p, time.Now())
	require.Contains(t, current.AchievementKinds, achievementKind{ID: achFreeTimes, Name: "Free times", Unit: unitOnce, Tiers: []int64{1}})
	require.Equal(t, "Added free times", stepName(freeTimesAchievement, 1))
	require.Equal(t, map[string]map[string]int{
		"uid-bob":  {achStreamed: 1, achFreeTimes: 1},
		"uid-dave": {achFreeTimes: 1},
	}, tiersOf(current), "and nobody who is unlinked or has no account")

	encoded, err := json.Marshal(current)
	require.NoError(t, err)
	for _, secret := range []string{"Kathmandu", "09:07", "17:13", "2031", "1790000000000", "first"} {
		require.NotContains(t, string(encoded), secret)
	}

	mine := func(userID string) achievementProgress {
		recorder := httptest.NewRecorder()
		p.handleAchievementsMine(recorder, userID)
		var answer achievementsMineResponse
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &answer))
		for _, progress := range answer.Progress {
			if progress.ID == achFreeTimes {
				return progress
			}
		}

		return achievementProgress{}
	}
	require.Equal(t, achievementProgress{ID: achFreeTimes, Value: 1}, mine("uid-dave"))
	require.Equal(t, achievementProgress{ID: achFreeTimes, Next: 1}, mine("uid-erin"))
	require.True(t, p.achievementFamilyIDs(p.getConfiguration())[achFreeTimes], "it may go beside a name")

	// Dave removes theirs. Their own list knows at once, the boards from the
	// next refresh, which a change asks for.
	require.NoError(t, p.clearHours("uid-dave"))
	require.Equal(t, achievementProgress{ID: achFreeTimes, Next: 1}, mine("uid-dave"))
	require.Equal(t, map[string]map[string]int{"uid-bob": {achStreamed: 1, achFreeTimes: 1}}, tiersOf(refreshAchievements(p, time.Now())))

	cfg := p.getConfiguration().Clone()
	cfg.EnableAchievements = false
	p.setConfiguration(cfg)
	require.Nil(t, refreshAchievements(p, time.Now()).Achievements)
	require.Equal(t, achievementProgress{}, mine("uid-bob"))
}

// Entered and saved through the route, it is there with the next refresh, for
// a member while everybody is let in as well.
func TestTheFreeTimesAchievementComesWithASave(t *testing.T) {
	s := hoursScene(t)
	cfg := s.p.getConfiguration().Clone()
	cfg.EnableAchievements, cfg.LetEverybodyIn = true, true
	s.p.setConfiguration(cfg)
	s.p.accessCache().forgetAll()
	require.Empty(t, tiersOf(refreshAchievements(s.p, s.now)))

	require.Equal(t, http.StatusOK, putHours(s, sceneLinked, nineToFive).Code)
	require.Equal(t, http.StatusOK, putHours(s, sceneLocked, nineToFive).Code)
	require.Equal(t, map[string]map[string]int{sceneLinked: {achFreeTimes: 1}, sceneLocked: {achFreeTimes: 1}}, tiersOf(refreshAchievements(s.p, s.now)))

	require.Equal(t, http.StatusOK, s.serve(http.MethodDelete, "/api/v1/me/hours", sceneLinked, "", nil).Code)
	require.Equal(t, map[string]map[string]int{sceneLocked: {achFreeTimes: 1}}, tiersOf(refreshAchievements(s.p, s.now)))
}

// While Broadcast Box cannot be reached, whoever has added theirs since is put
// on the last figures, and a store that will not answer takes nobody off.
func TestTheFreeTimesAchievementShowsDuringAnOutage(t *testing.T) {
	p, store, faults := achievementWorld(t, []string{"uid-bob", "uid-dave"})
	seedTable(t, store, kvStatsTotals, statTable{"videokey-bob": {Seconds: 20 * hour}})
	require.Equal(t, map[string]map[string]int{"uid-bob": {achStreamed: 1}}, tiersOf(refreshAchievements(p, time.Now())))
	before := p.achievementFacts

	during := func() map[string]map[string]int {
		cfg := p.getConfiguration()
		p.noteOnceHolders(cfg, p.newPollPeople())
		current := &snapshot{}
		p.addAchievements(current, cfg)

		return tiersOf(current)
	}
	want := map[string]map[string]int{"uid-bob": {achStreamed: 1, achFreeTimes: 1}, "uid-dave": {achFreeTimes: 1}}

	seedHours(t, store, "second", "uid-bob", "uid-dave")
	p.hours().forget()
	require.Equal(t, want, during())
	require.NotContains(t, before.linked, "uid-dave", "a reader's copy is left as it was")

	p.hours().forget()
	faults.lock.Lock()
	faults.readFails = map[string]bool{kvHours: true}
	faults.lock.Unlock()
	require.Equal(t, want, during())
	require.Equal(t, want, tiersOf(refreshAchievements(p, time.Now())))
}

// On a server with more people than the boards take, those with their free
// times in Plans keep a place before those with nothing but an app.
func TestFreeTimesComeBeforeAppsOnFullBoards(t *testing.T) {
	names := []string{"uid-zoe"}
	apps := map[string]int64{}
	for i := range maxAchievementHolders + 5 {
		userID := fmt.Sprintf("uid-%04d", i)
		names, apps[userID] = append(names, userID), 1
	}
	p, store, _ := achievementWorld(t, names)
	raw, err := json.Marshal(appAchievementsDoc{Version: 1, Families: map[string]map[string]int64{achAndroid: apps}})
	require.NoError(t, err)
	store[kvAppAchievements] = raw
	p.refreshAwardDocs(true)
	seedHours(t, store, "third", "uid-zoe")

	tiers := tiersOf(refreshAchievements(p, time.Now()))
	require.Len(t, tiers, maxAchievementHolders)
	require.Equal(t, map[string]int{achFreeTimes: 1}, tiers["uid-zoe"])
}
