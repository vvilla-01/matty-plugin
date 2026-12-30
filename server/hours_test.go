package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/stretchr/testify/require"
)

// hoursScene is the access scene with its clock for the work hours too:
// Monday 5 October 2026, 20:00 UTC, which is 15:00 in Chicago and 21:00 in
// London.
func hoursScene(t *testing.T) *accessScene {
	t.Helper()

	s := newAccessScene(t)
	s.p.hours().now = func() time.Time {
		s.lock.Lock()
		defer s.lock.Unlock()

		return s.now
	}

	return s
}

func putHours(s *accessScene, userID, body string) *httptest.ResponseRecorder {
	return s.serve(http.MethodPut, "/api/v1/me/hours", userID, body, nil)
}

func getHours(t *testing.T, s *accessScene, userID string) myHours {
	t.Helper()

	response := s.serve(http.MethodGet, "/api/v1/me/hours", userID, "", nil)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Equal(t, "no-store", response.Header().Get("Cache-Control"))

	var mine myHours
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &mine))

	return mine
}

const (
	nineToFive  = `{"zone":"America/Chicago","shifts":[{"days":[1,2,3,4,5],"from":"09:00","to":"17:00"}],"off":[]}`
	nightShifts = `{"zone":"Europe/London","shifts":[{"days":[0,1],"from":"22:00","to":"06:00"}]}`
)

func TestWorkHoursAreSavedReadAndRemoved(t *testing.T) {
	s := hoursScene(t)

	none := getHours(t, s, sceneLinked)
	require.Equal(t, myHours{Shifts: []workShift{}, Off: []daysOff{}}, none)

	saved := putHours(s, sceneLinked, `{"zone":" America/Chicago ","shifts":[{"days":[5,1,1,3],"from":"09:00","to":"17:00"},{"days":[6],"from":"22:00","to":"06:00"}],
		"off":[{"first":"2026-12-24","last":"2027-01-02","zone":"Europe/London"},{"first":"2026-11-20","last":"2026-11-21","away":true,"zone":"Asia/Tokyo"},{"first":"2026-10-12","last":"2026-10-12","zone":"America/Chicago"},{"first":"2026-01-01","last":"2026-01-02"}]}`)
	require.Equal(t, http.StatusOK, saved.Code, saved.Body.String())

	want := myHours{
		Set:     true,
		Zone:    "America/Chicago",
		Shifts:  []workShift{{Days: []int{1, 3, 5}, From: "09:00", To: "17:00"}, {Days: []int{6}, From: "22:00", To: "06:00"}},
		Off:     []daysOff{{First: "2026-10-12", Last: "2026-10-12"}, {First: "2026-11-20", Last: "2026-11-21", Away: true}, {First: "2026-12-24", Last: "2027-01-02", Zone: "Europe/London"}},
		SavedAt: s.now.UnixMilli(),
	}
	var answered myHours
	require.NoError(t, json.Unmarshal(saved.Body.Bytes(), &answered))
	require.Equal(t, want, answered, "in order, each day once, without the holiday that is over, no zone said twice, and none of where somebody is away to")
	require.Equal(t, want, getHours(t, s, sceneLinked))

	// The same again is no change, whenever it is sent.
	word := s.p.freeTimesWord().Version
	s.advance(time.Hour)
	again, err := json.Marshal(answered)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, putHours(s, sceneLinked, string(again)).Code)
	require.Equal(t, want, getHours(t, s, sceneLinked))
	require.Equal(t, word, s.p.freeTimesWord().Version)

	// No rows is an answer too: no fixed hours.
	free := putHours(s, sceneLinked, `{"zone":"America/Chicago","shifts":[]}`)
	require.Equal(t, http.StatusOK, free.Code, free.Body.String())
	require.Contains(t, free.Body.String(), `"set":true`)
	require.Contains(t, free.Body.String(), `"shifts":[],"off":[]`)

	require.Equal(t, http.StatusOK, s.serve(http.MethodDelete, "/api/v1/me/hours", sceneLinked, "", nil).Code)
	require.Equal(t, none, getHours(t, s, sceneLinked))

	writes := s.faults.writes[kvHours]
	require.Equal(t, http.StatusOK, s.serve(http.MethodDelete, "/api/v1/me/hours", sceneLinked, "", nil).Code)
	require.Equal(t, writes, s.faults.writes[kvHours], "nothing to remove writes nothing")
}

// Whoever Plans counts may enter hours and see when everybody is free, and
// nobody else; reading and removing one's own is open.
func TestWhoMayEnterWorkHours(t *testing.T) {
	s := hoursScene(t)

	for _, caller := range sceneCallers {
		counts := caller == sceneLinked || caller == sceneLinkedAdmin
		want := http.StatusForbidden
		if counts {
			want = http.StatusOK
		}

		require.Equal(t, want, putHours(s, caller, nineToFive).Code, caller)
		require.Equal(t, want, s.serve(http.MethodGet, "/api/v1/free-times?zone=UTC", caller, "", consoleHeader).Code, caller)
		require.Equal(t, counts, getHours(t, s, caller).Set, caller)
		require.Equal(t, http.StatusOK, s.serve(http.MethodDelete, "/api/v1/me/hours", caller, "", nil).Code, caller)
	}

	// A member while everybody is let in counts, and counts no longer after.
	cfg := s.p.getConfiguration().Clone()
	cfg.LetEverybodyIn = true
	s.p.setConfiguration(cfg)
	s.p.accessCache().forgetAll()
	require.Equal(t, http.StatusOK, putHours(s, sceneLocked, nineToFive).Code)
	require.Len(t, freeTimesOf(t, s, sceneLinked, "zone=UTC").People, 1)

	cfg = cfg.Clone()
	cfg.LetEverybodyIn = false
	s.p.setConfiguration(cfg)
	s.p.accessCache().forgetAll()
	s.advance(2 * hoursReadTTL)
	require.Empty(t, freeTimesOf(t, s, sceneLinked, "zone=UTC").People)
	require.True(t, getHours(t, s, sceneLocked).Set, "kept, and still theirs to read and remove")
	require.Equal(t, http.StatusMethodNotAllowed, s.serve(http.MethodPost, "/api/v1/free-times?zone=UTC", sceneLinked, "", consoleHeader).Code)
}

// What somebody entered is answered to them and to nobody else, a system
// admin included, and the snapshot, which everybody is sent, says only that
// something changed.
func TestNobodyElseIsToldSomebodysWorkHours(t *testing.T) {
	s := hoursScene(t)
	require.Equal(t, http.StatusOK, putHours(s, sceneLinked, `{"zone":"Asia/Kathmandu","shifts":[{"days":[2],"from":"09:07","to":"17:13"}],"off":[{"first":"2026-10-09","last":"2026-10-10"}]}`).Code)
	require.Equal(t, http.StatusOK, putHours(s, sceneLinkedAdmin, nineToFive).Code)

	secrets := []string{"Kathmandu", "09:07", "17:13", "2026-10-09\",\"last", "shifts", "zone", "Chicago"}
	mine := s.serve(http.MethodGet, "/api/v1/me/hours", sceneLinkedAdmin, "", nil).Body.String()
	require.NotContains(t, mine, "Kathmandu")

	others := []string{
		s.serve(http.MethodGet, "/api/v1/free-times?zone=UTC", sceneLinkedAdmin, "", consoleHeader).Body.String(),
		s.serve(http.MethodGet, fmt.Sprintf("/api/v1/free-times?zone=UTC&at=%d", s.now.Add(36*time.Hour).UnixMilli()), sceneLinkedAdmin, "", consoleHeader).Body.String(),
		s.serve(http.MethodGet, "/api/v1/streams", sceneLinkedAdmin, "", nil).Body.String(),
		s.serve(http.MethodGet, "/api/v1/me", sceneLinkedAdmin, "", nil).Body.String(),
	}
	var built snapshot
	s.p.addCommunity(&built)
	snapshotNow, err := json.Marshal(built)
	require.NoError(t, err)
	others = append(others, string(snapshotNow))
	require.Contains(t, string(snapshotNow), `"freeTimes":{"version":"`+s.p.freeTimesWord().Version+`"}`)

	for _, body := range others {
		for _, secret := range secrets {
			if secret == "zone" || secret == "shifts" {
				secret = `"` + secret + `"`
			}
			require.NotContains(t, body, secret)
		}
	}
}

func TestWhatIsNotWorkHours(t *testing.T) {
	s := hoursScene(t)

	shift := `{"days":[1],"from":"09:00","to":"17:00"}`
	off := `{"first":"2026-12-24","last":"2026-12-26"}`
	with := func(zone, shifts, off string) string {
		return `{"zone":"` + zone + `","shifts":[` + shifts + `],"off":[` + off + `]}`
	}
	times := func(n int, what string) string { return strings.TrimSuffix(strings.Repeat(what+",", n), ",") }

	for _, wrong := range []struct{ body, says string }{
		{`nonsense`, hoursUnreadableText},
		{`{"zone":"UTC","shifts":[{"days":["Monday"],"from":"09:00","to":"17:00"}]}`, hoursUnreadableText},
		{`{"zone":"UTC","shifts":[],"padding":"` + strings.Repeat("x", maxCommunityBody) + `"}`, hoursUnreadableText},
		{with("", shift, ""), hoursZoneText},
		{with("Local", shift, ""), hoursZoneText},
		{with("Mars/Olympus", shift, ""), hoursZoneText},
		{with("../../etc/passwd", shift, ""), hoursZoneText},
		{with(strings.Repeat("A", 200), shift, ""), hoursZoneText},
		{with("UTC", `{"days":[],"from":"09:00","to":"17:00"}`, ""), hoursDaysText},
		{with("UTC", `{"days":[7],"from":"09:00","to":"17:00"}`, ""), hoursDaysText},
		{with("UTC", `{"days":[-1],"from":"09:00","to":"17:00"}`, ""), hoursDaysText},
		{with("UTC", `{"days":[1],"from":"9:00","to":"17:00"}`, ""), hoursTimeText},
		{with("UTC", `{"days":[1],"from":"09:00","to":"24:00"}`, ""), hoursTimeText},
		{with("UTC", times(maxShifts+1, shift), ""), hoursManyText},
		{with("UTC", shift, `{"first":"2026-12-24","last":""}`), hoursOffDateText},
		{with("UTC", shift, `{"first":"2026-02-30","last":"2026-12-01"}`), hoursOffDateText},
		{with("UTC", shift, `{"first":"2026-12-24","last":"2026-12-23"}`), hoursOffText},
		{with("UTC", shift, `{"first":"2026-12-24","last":"2028-01-01"}`), hoursOffLongText},
		{with("UTC", shift, `{"first":"2030-12-24","last":"2030-12-25"}`), hoursOffLongText},
		{with("UTC", shift, times(maxDaysOff+1, off)), hoursOffManyText},
		{with("UTC", shift, `{"first":"2026-12-24","last":"2026-12-26","zone":"The Moon"}`), hoursZoneText},
	} {
		s.advance(time.Minute)
		refused := putHours(s, sceneLinked, wrong.body)
		require.Equal(t, http.StatusBadRequest, refused.Code, wrong.body)

		var said errorResponse
		require.NoError(t, json.Unmarshal(refused.Body.Bytes(), &said))
		require.Equal(t, errorResponse{Error: wrong.says, Code: codeBadRequest}, said, wrong.body)
	}
	require.Empty(t, s.kv(kvHours), "nothing of it was kept")

	s.advance(time.Hour)
	require.Equal(t, http.StatusOK, putHours(s, sceneLinked, with("UTC", times(maxShifts, shift), times(maxDaysOff, off))).Code, "as much as there is room for")
}

func TestWorkHoursAreMetered(t *testing.T) {
	s := hoursScene(t)
	for range int(hoursChanges) {
		require.Equal(t, http.StatusOK, putHours(s, sceneLinked, nineToFive).Code)
	}
	require.Equal(t, http.StatusTooManyRequests, putHours(s, sceneLinked, nineToFive).Code)
	require.Equal(t, http.StatusOK, putHours(s, sceneLinkedAdmin, nineToFive).Code, "somebody else's meter is their own")
	require.Equal(t, http.StatusOK, s.serve(http.MethodDelete, "/api/v1/me/hours", sceneLinked, "", nil).Code, "removing is never metered")
}

// Unlinking takes the hours along, by the person or by an admin, unless they
// count without a stream of their own.
func TestUnlinkingRemovesWorkHours(t *testing.T) {
	s := hoursScene(t)
	s.api.On("LogInfo", "A system admin unlinked somebody's stream", "user_id", sceneLockedAdmin, "unlinked_user_id", sceneLinkedAdmin).Maybe()

	require.Equal(t, http.StatusOK, putHours(s, sceneLinked, nineToFive).Code)
	require.Equal(t, http.StatusOK, putHours(s, sceneLinkedAdmin, nineToFive).Code)

	require.Equal(t, http.StatusOK, s.unlink(sceneLinked).Code)
	require.False(t, getHours(t, s, sceneLinked).Set)
	require.True(t, getHours(t, s, sceneLinkedAdmin).Set)

	unlinked := s.serve(http.MethodPost, "/api/v1/admin/unlink", sceneLockedAdmin, `{"username":"bob"}`, nil)
	require.Equal(t, http.StatusOK, unlinked.Code, unlinked.Body.String())
	require.False(t, getHours(t, s, sceneLinkedAdmin).Set)

	member := hoursScene(t)
	cfg := member.p.getConfiguration().Clone()
	cfg.LetEverybodyIn = true
	member.p.setConfiguration(cfg)
	require.Equal(t, http.StatusOK, putHours(member, sceneLinked, nineToFive).Code)
	require.Equal(t, http.StatusOK, member.unlink(sceneLinked).Code)
	require.True(t, getHours(t, member, sceneLinked).Set, "a member goes on counting")

	// An account that could not be read is not one that counts no longer.
	unsure := hoursScene(t)
	cfg = unsure.p.getConfiguration().Clone()
	cfg.LetEverybodyIn = true
	unsure.p.setConfiguration(cfg)
	require.Equal(t, http.StatusOK, putHours(unsure, sceneLinked, nineToFive).Code)
	unsure.faults.lock.Lock()
	delete(unsure.store, kvLinkByUserPrefix+sceneLinked)
	unsure.faults.lock.Unlock()
	unsure.failUser(sceneLinked, true)
	unsure.p.accessCache().forgetAll()
	unsure.p.hoursAfterUnlink(sceneLinked)
	unsure.failUser(sceneLinked, false)
	require.True(t, getHours(t, unsure, sceneLinked).Set, "nothing goes on an answer that did not come")
}

// Somebody who proves another person's key takes the stream over, which for
// that person is an unlink.
func TestAStreamTakenOverTakesTheHoursAlong(t *testing.T) {
	s := hoursScene(t)
	require.Equal(t, http.StatusOK, putHours(s, sceneLinked, nineToFive).Code)

	key, err := s.p.linkedKey(sceneLinked)
	require.NoError(t, err)
	require.NoError(t, s.p.setLink(sceneLocked, key, "token"))
	require.False(t, getHours(t, s, sceneLinked).Set)
}

// A word that moved sends every client to ask, and the node it asks may not
// have heard yet: it looks.
func TestWorkHoursSavedOnAnotherNodeAreAnsweredAtOnce(t *testing.T) {
	here := hoursScene(t)
	there := newAccessSceneOn(t, here.store, here.faults)
	there.p.hours().now = here.p.hours().now

	require.False(t, getHours(t, there, sceneLinked).Set)
	require.Empty(t, freeTimesOf(t, there, sceneLinked, "zone=UTC").People)
	require.Equal(t, http.StatusOK, putHours(here, sceneLinked, nineToFive).Code)
	require.True(t, getHours(t, there, sceneLinked).Set)
	require.Len(t, freeTimesOf(t, there, sceneLinked, "zone=UTC").People, 1)
}

func TestWorkHoursWhenTheStoreDoesNotAnswer(t *testing.T) {
	s := hoursScene(t)
	require.Equal(t, http.StatusOK, putHours(s, sceneLinked, nineToFive).Code)
	word := s.p.freeTimesWord()
	s.p.setSnapshot(&snapshot{FreeTimes: word})
	s.advance(2 * hoursReadTTL)

	s.faults.lock.Lock()
	s.faults.readFails[kvHours] = true
	s.faults.lock.Unlock()

	for _, asked := range [][3]string{
		{http.MethodGet, "/api/v1/me/hours", ""}, {http.MethodPut, "/api/v1/me/hours", nightShifts},
		{http.MethodDelete, "/api/v1/me/hours", ""}, {http.MethodGet, "/api/v1/free-times?zone=UTC", ""},
	} {
		response := s.serve(asked[0], asked[1], sceneLinked, asked[2], consoleHeader)
		require.Equal(t, http.StatusServiceUnavailable, response.Code, asked)
		require.Contains(t, response.Body.String(), `"code":"store"`, asked)
	}
	require.Equal(t, word, s.p.freeTimesWord(), "the word stays, so that nobody asks for nothing")
}

func TestWorkHoursThatCannotBeReadAreSetAside(t *testing.T) {
	s := hoursScene(t)
	s.setKV(kvHours, []byte(`{"v":1,"people":`))

	require.False(t, getHours(t, s, sceneLinked).Set)
	require.Equal(t, http.StatusOK, putHours(s, sceneLinked, nineToFive).Code)
	require.True(t, getHours(t, s, sceneLinked).Set)

	kept := 0
	s.faults.lock.Lock()
	for key, value := range s.store {
		if key != kvHours && string(value) == `{"v":1,"people":` {
			kept++
		}
	}
	s.faults.lock.Unlock()
	require.Equal(t, 1, kept, "a copy is kept")
}

// Two people who save at once are both kept, and so is everybody who was
// there.
func TestWorkHoursSavedAtOnceAreAllKept(t *testing.T) {
	s := hoursScene(t)

	var together sync.WaitGroup
	for _, userID := range []string{sceneLinked, sceneLinkedAdmin} {
		together.Add(1)
		go func() {
			defer together.Done()
			putHours(s, userID, nineToFive)
		}()
	}
	together.Wait()

	require.True(t, getHours(t, s, sceneLinked).Set)
	require.True(t, getHours(t, s, sceneLinkedAdmin).Set)
}

func TestThereIsRoomForAHundredPeoplesWorkHours(t *testing.T) {
	s := hoursScene(t)

	doc := hoursDoc{Version: hoursFormat, Rev: "old", People: map[string]workHours{}}
	s.lock.Lock()
	for i := range maxHoursPeople {
		userID := fmt.Sprintf("uid-crowd-%03d", i)
		doc.People[userID] = workHours{Zone: "UTC", Shifts: []workShift{}}
		s.users[userID] = &model.User{Id: userID, Username: userID, DeleteAt: 1}
	}
	s.lock.Unlock()
	raw, err := json.Marshal(doc)
	require.NoError(t, err)
	s.setKV(kvHours, raw)

	full := putHours(s, sceneLinked, nineToFive)
	require.Equal(t, http.StatusConflict, full.Code)
	require.JSONEq(t, `{"error":"`+hoursFullText+`","code":"full"}`, full.Body.String())

	// An account that is gone for good makes room; one only deactivated may
	// come back.
	s.lock.Lock()
	delete(s.users, "uid-crowd-042")
	s.lock.Unlock()
	require.Equal(t, http.StatusOK, putHours(s, sceneLinked, nineToFive).Code)

	kept, err := decodeHours(s.kv(kvHours))
	require.NoError(t, err)
	require.Len(t, kept.People, maxHoursPeople)
	require.NotContains(t, kept.People, "uid-crowd-042")
}

// The word is a new one every time, and says nothing about the hours: the
// same hours twice are not the same word.
func TestTheWordOfTheFreeTimesIsRandom(t *testing.T) {
	s := hoursScene(t)
	require.Equal(t, noHoursVersion, s.p.freeTimesWord().Version)

	seen := map[string]bool{noHoursVersion: true}
	for range 4 {
		require.Equal(t, http.StatusOK, putHours(s, sceneLinked, nineToFive).Code)
		word := s.p.freeTimesWord().Version
		require.False(t, seen[word])
		seen[word] = true

		require.Equal(t, http.StatusOK, s.serve(http.MethodDelete, "/api/v1/me/hours", sceneLinked, "", nil).Code)
		word = s.p.freeTimesWord().Version
		require.False(t, seen[word])
		seen[word] = true
	}
}
