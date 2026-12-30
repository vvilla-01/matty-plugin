package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/stretchr/testify/require"
)

func freeTimesOf(t *testing.T, s *accessScene, userID, query string) freeTimesView {
	t.Helper()

	response := s.serve(http.MethodGet, "/api/v1/free-times?"+query, userID, "", consoleHeader)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Equal(t, "no-store", response.Header().Get("Cache-Control"))

	var view freeTimesView
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &view))

	return view
}

// worker is one of a made-up crew.
func worker(t *testing.T, name, zone string, shifts []workShift, off ...daysOff) freePerson {
	t.Helper()

	plan, err := workHours{Zone: zone, Shifts: shifts, Off: off}.plan()
	require.NoError(t, err)

	return freePerson{UserID: name, Who: name, hours: plan}
}

func weekdays(from, to string) []workShift {
	return []workShift{{Days: []int{1, 2, 3, 4, 5}, From: from, To: to}}
}

func everyday(from, to string) []workShift {
	return []workShift{{Days: []int{0, 1, 2, 3, 4, 5, 6}, From: from, To: to}}
}

func in(t *testing.T, zone string) *time.Location {
	t.Helper()

	location, err := time.LoadLocation(zone)
	require.NoError(t, err)

	return location
}

// said is a start as "Mon 5 20:00 (17:00 to 00:00) without bob".
func said(start *freeStart, zone *time.Location) string {
	if start == nil {
		return "none"
	}

	at := func(ms int64) time.Time { return time.UnixMilli(ms).In(zone) }
	text := at(start.Start).Format("Mon 2 15:04") + " (" + at(start.From).Format("15:04") + " to " + at(start.To).Format("15:04") + ")"
	for i, out := range start.Out {
		if i == 0 {
			text += " without"
		}
		text += " " + out
	}

	return text
}

func bests(view *freeTimesView, zone *time.Location) []string {
	texts := make([]string, 0, len(view.Days))
	for _, day := range view.Days {
		texts = append(texts, said(day.Best, zone))
	}

	return texts
}

// Monday 5 October 2026, 15:00 in Chicago.
var freeNow = time.Date(2026, 10, 5, 20, 0, 0, 0, time.UTC)

// Two people with office hours in one place: every evening at eight, free from
// five on a working day and from eight in the morning on a weekend. The first
// day is what is left of today, and there are fourteen of them.
func TestFreeTimesOfTwoWithOfficeHours(t *testing.T) {
	chicago := in(t, "America/Chicago")
	crew := []freePerson{worker(t, "alice", "America/Chicago", weekdays("09:00", "17:00")), worker(t, "bob", "America/Chicago", weekdays("08:00", "16:30"))}

	view := freeTimes(crew, nil, "", chicago, freeNow, time.Time{})
	require.Len(t, view.Days, freeDays)
	require.Equal(t, "2026-10-05", view.Days[0].Date)
	require.Equal(t, "2026-10-18", view.Days[13].Date)
	require.Equal(t, "2026-10-05", view.Pick, "the soonest of the days everybody is free on")
	require.Nil(t, view.Asked)
	require.Equal(t, []string{
		"Mon 5 20:00 (17:00 to 00:00)", "Tue 6 20:00 (17:00 to 00:00)", "Wed 7 20:00 (17:00 to 00:00)",
		"Thu 8 20:00 (17:00 to 00:00)", "Fri 9 20:00 (17:00 to 00:00)", "Sat 10 20:00 (08:00 to 00:00)", "Sun 11 20:00 (08:00 to 00:00)",
	}, bests(view, chicago)[:7])

	// Late in the evening there is only the end of today, and then nothing.
	view = freeTimes(crew, nil, "", chicago, time.Date(2026, 10, 6, 3, 40, 0, 0, time.UTC), time.Time{})
	require.Equal(t, "Mon 5 23:30 (23:30 to 01:30)", said(view.Days[0].Best, chicago), "22:40 there, half an hour's notice, and room for all of a stream")
	view = freeTimes(crew, nil, "", chicago, time.Date(2026, 10, 6, 4, 10, 0, 0, time.UTC), time.Time{})
	require.Equal(t, "none", said(view.Days[0].Best, chicago))
	require.Equal(t, "2026-10-06", view.Pick)
}

// Hours are on each person's own clock, and so are nights: what suits Chicago
// and London both is London's evening.
func TestFreeTimesAcrossTimeZones(t *testing.T) {
	chicago, london := in(t, "America/Chicago"), in(t, "Europe/London")
	crew := []freePerson{
		worker(t, "alice", "America/Chicago", weekdays("06:00", "14:00")),
		worker(t, "erin", "Europe/London", weekdays("09:00", "17:30")),
	}

	view := freeTimes(crew, nil, "", chicago, freeNow, time.Time{})
	require.Equal(t, []freeClock{{UserID: "erin", Offset: 60}}, view.Days[1].Best.Clocks, "an hour ahead of UTC in October")
	require.Equal(t, "Tue 6 17:00 (14:00 to 20:30)", said(view.Days[1].Best, chicago), "eleven at night in London, three hours from eight for both")
	require.Empty(t, freeTimes(crew, nil, "erin", chicago, freeNow, time.Time{}).Days[1].Best.Clocks, "nobody is told their own time")
	view = freeTimes(crew, nil, "", london, freeNow, time.Time{})
	require.Equal(t, "Tue 6 23:00 (20:00 to 01:00)", said(view.Days[1].Best, london), "the same moment on the other's calendar")
}

func TestFreeTimesOfAShiftPastMidnight(t *testing.T) {
	utc := time.UTC
	crew := []freePerson{
		worker(t, "alice", "UTC", nil),
		// Starts on Tuesday and Wednesday evening, and one day off it.
		worker(t, "bob", "UTC", []workShift{{Days: []int{2, 3}, From: "19:00", To: "03:00"}}, daysOff{First: "2026-10-14", Last: "2026-10-14"}),
	}

	view := freeTimes(crew, nil, "", utc, freeNow, time.Time{})
	require.Equal(t, []string{
		"Mon 5 20:30 (20:30 to 00:00)", "Tue 6 17:00 (08:00 to 19:00)", "Wed 7 17:00 (08:00 to 19:00)",
		"Thu 8 20:00 (08:00 to 00:00)",
	}, bests(view, utc)[:4])
	require.Equal(t, "Wed 14 20:00 (08:00 to 00:00)", said(view.Days[9].Best, utc), "off that evening")

	// The night from Wednesday to Thursday is his until three, although his
	// shift began the day before.
	early := time.Date(2026, 10, 8, 0, 30, 0, 0, utc)
	count := newFreeCount(crew, nil, "", utc, freeNow, freeNow.AddDate(0, 0, 14))
	require.Equal(t, freeWho{Out: []string{"bob"}}, count.who(early, count.out(early)))

	// The same time twice is a day and a night.
	round := []freePerson{worker(t, "alice", "UTC", nil), worker(t, "carol", "UTC", []workShift{{Days: []int{2}, From: "08:00", To: "08:00"}})}
	view = freeTimes(round, nil, "", utc, freeNow, time.Time{})
	require.Equal(t, []string{"none", "Wed 7 20:00 (08:00 to 00:00)"}, bests(view, utc)[1:3])
}

// The day a clock jumps has 23 hours and the day it falls back 25, and work
// is at the same time of day on both sides.
func TestFreeTimesAcrossSummerTime(t *testing.T) {
	chicago := in(t, "America/Chicago")
	crew := []freePerson{worker(t, "alice", "America/Chicago", everyday("09:00", "18:00")), worker(t, "bob", "America/Chicago", everyday("01:30", "18:00"))}

	for _, change := range []time.Time{time.Date(2026, 10, 30, 12, 0, 0, 0, chicago), time.Date(2027, 3, 12, 12, 0, 0, 0, chicago)} {
		view := freeTimes(crew, nil, "", chicago, change, time.Time{})
		require.Len(t, view.Days, freeDays)
		for i, day := range view.Days {
			at := change.AddDate(0, 0, i)
			require.Equal(t, at.Format("2006-01-02"), day.Date)
			require.Equal(t, at.Format("Mon 2")+" 20:00 (18:00 to 00:00)", said(day.Best, chicago))
		}
	}
}

// Fewest out first, and a day on which fewer than half of everybody is free
// has nothing to suggest.
func TestFreeTimesWithoutEverybody(t *testing.T) {
	utc := time.UTC
	crew := []freePerson{
		worker(t, "alice", "UTC", []workShift{{Days: []int{2}, From: "08:00", To: "01:00"}}),
		worker(t, "bob", "UTC", []workShift{{Days: []int{2, 3}, From: "08:00", To: "01:00"}}),
		worker(t, "carol", "UTC", []workShift{{Days: []int{2, 3}, From: "18:00", To: "01:00"}}),
		worker(t, "dave", "UTC", []workShift{{Days: []int{2}, From: "12:00", To: "01:00"}}),
	}

	view := freeTimes(crew, nil, "", utc, freeNow, time.Time{})
	require.Equal(t, []string{
		"Mon 5 20:30 (20:30 to 00:00)",
		"Tue 6 10:00 (08:00 to 12:00) without alice bob",
		"Wed 7 16:00 (08:00 to 18:00) without bob",
	}, bests(view, utc)[:3])
	require.Equal(t, "2026-10-05", view.Pick)

	three := crew[1:]
	view = freeTimes(three, nil, "", utc, freeNow, time.Time{})
	require.Equal(t, "Tue 6 10:00 (08:00 to 12:00) without bob", said(view.Days[1].Best, utc))
	require.Equal(t, "Wed 7 16:00 (08:00 to 18:00) without bob", said(view.Days[2].Best, utc))

	// One person, or two who never meet, is nobody to suggest anything to.
	for _, few := range [][]freePerson{{}, crew[:1], {worker(t, "alice", "UTC", everyday("08:00", "20:00")), worker(t, "bob", "UTC", everyday("20:00", "08:00"))}} {
		view = freeTimes(few, nil, "", utc, freeNow, time.Time{})
		require.Empty(t, view.Pick)
		require.NotNil(t, view.People)
		for _, day := range view.Days {
			require.Nil(t, day.Best)
		}
	}
}

// A holiday is off work and free, or away and not; and wherever it is spent,
// that place's days and nights count.
func TestFreeTimesOnHoliday(t *testing.T) {
	chicago := in(t, "America/Chicago")
	crew := []freePerson{
		worker(t, "alice", "America/Chicago", weekdays("09:00", "17:00"), daysOff{First: "2026-10-07", Last: "2026-10-07"}),
		worker(t, "bob", "America/Chicago", weekdays("06:00", "17:00"), daysOff{First: "2026-10-08", Last: "2026-10-09", Away: true}),
		worker(t, "carol", "America/Chicago", weekdays("09:00", "16:00"),
			daysOff{First: "2026-10-12", Last: "2026-10-14", Zone: "Europe/London"},
			daysOff{First: "2026-10-16", Last: "2026-10-17", Away: true}),
	}

	view := freeTimes(crew, nil, "", chicago, freeNow, time.Time{})
	require.Equal(t, []string{
		"Wed 7 20:00 (17:00 to 00:00)", "Thu 8 20:00 (17:00 to 00:00) without bob", "Fri 9 20:00 (17:00 to 00:00) without bob", "Sat 10 20:00 (08:00 to 00:00)",
	}, bests(view, chicago)[2:6])
	require.Equal(t, []string{"bob"}, view.Days[3].Best.Holiday)
	require.Empty(t, view.Days[2].Best.Holiday, "off work is nothing anybody is told")
	require.Empty(t, view.Days[2].Best.Clocks)

	// In London for three days, where it is six hours later: eight in the
	// evening here is the middle of the night there.
	require.Equal(t, "Mon 12 18:00 (17:00 to 20:30)", said(view.Days[7].Best, chicago))
	require.Equal(t, []freeClock{{UserID: "carol", Offset: 60}}, view.Days[7].Best.Clocks)
	require.Equal(t, "Thu 15 20:00 (17:00 to 00:00)", said(view.Days[10].Best, chicago), "home again for one evening")
	asked := func(day, hour int) freeWho {
		return freeTimes(crew, nil, "", chicago, freeNow, time.Date(2026, 10, day, hour, 0, 0, 0, chicago)).Asked.freeWho
	}
	require.Equal(t, freeWho{Out: []string{"alice", "bob", "carol"}, Holiday: []string{"carol"}}, asked(16, 10), "no clock: where somebody is away to is not told")
	require.Equal(t, freeWho{Out: []string{"carol"}, Holiday: []string{"carol"}}, asked(17, 20))
	require.Equal(t, freeWho{Out: []string{}}, asked(18, 10))
}

// A holiday elsewhere has that place's days, and so has the work around it:
// the last evening in New York is the next morning at work in Sydney, and the
// evening before the first is a morning somebody still worked.
func TestAHolidayFarFromWork(t *testing.T) {
	york := in(t, "America/New_York")
	crew := []freePerson{
		worker(t, "alice", "America/New_York", weekdays("09:00", "17:00")),
		worker(t, "bob", "Australia/Sydney", weekdays("09:00", "17:00"), daysOff{First: "2026-10-12", Last: "2026-10-14", Zone: "America/New_York"}),
	}
	out := func(day int) []string {
		return freeTimes(crew, nil, "", york, freeNow, time.Date(2026, 10, day, 19, 0, 0, 0, york)).Asked.Out
	}

	require.Equal(t, []string{"bob"}, out(11), "Monday has begun at work, and the holiday has not")
	require.Empty(t, out(12))
	require.Empty(t, out(14), "Thursday has begun at work, and it is still the holiday")
	require.Equal(t, []string{"bob"}, out(15))
}

// Being in on a plan is being taken for as long as it is on the list, but not
// by the plan that is being moved.
func TestAPlanKeepsSomebodyFromAnother(t *testing.T) {
	utc := time.UTC
	crew := []freePerson{worker(t, "alice", "UTC", nil), worker(t, "bob", "UTC", nil), worker(t, "carol", "UTC", nil)}
	at := time.Date(2026, 10, 6, 20, 0, 0, 0, utc)
	plans := []scheduleItem{{ID: "plan", UserID: "alice", StartsAt: at.UnixMilli(), Joined: []scheduleJoiner{{UserID: "bob"}}}}

	view := freeTimes(crew, takenBy(plans, ""), "", utc, freeNow, at.Add(time.Hour))
	require.Equal(t, []string{"alice", "bob"}, view.Asked.Out)
	require.Equal(t, "Tue 6 23:00 (23:00 to 01:00)", said(view.Asked.Better, utc))
	require.Equal(t, "Tue 6 18:00 (08:00 to 20:00)", said(view.Days[1].Best, utc))

	view = freeTimes(crew, takenBy(plans, "plan"), "", utc, freeNow, at.Add(time.Hour))
	require.Empty(t, view.Asked.Out)
	require.NotNil(t, view.Asked.Out, "[] and never null")
	require.Nil(t, view.Asked.Better)
	require.Equal(t, "Tue 6 20:00 (08:00 to 00:00)", said(view.Days[1].Best, utc))
}

// A better time is one fewer people are out for: the nearest the same day, or
// the same time of day on the nearest day.
func TestABetterTime(t *testing.T) {
	utc := time.UTC
	crew := []freePerson{
		worker(t, "alice", "UTC", weekdays("09:00", "17:00")),
		worker(t, "bob", "UTC", append(weekdays("09:00", "15:00"), workShift{Days: []int{4}, From: "15:00", To: "01:00"})),
	}
	better := func(day, hour, minute int) (string, string) {
		at := time.Date(2026, 10, day, hour, minute, 0, 0, utc)
		view := freeTimes(crew, nil, "", utc, freeNow, at)
		require.Equal(t, at.UnixMilli(), view.Asked.Start)

		return fmt.Sprint(view.Asked.Out), said(view.Asked.Better, utc)
	}

	for _, asked := range []struct {
		day, hour, minute int
		out, better       string
	}{
		{7, 20, 0, "[]", "none"},
		{7, 14, 0, "[alice bob]", "Wed 7 17:00 (17:00 to 00:00)"},
		{7, 15, 10, "[alice]", "Wed 7 17:00 (17:00 to 00:00)"},
		{8, 20, 0, "[bob]", "Fri 9 20:00 (17:00 to 00:00)"},
		{8, 21, 15, "[bob]", "Fri 9 21:00 (17:00 to 00:00)"},
		{10, 4, 0, "[alice bob]", "Sat 10 08:00 (08:00 to 00:00)"},
		{8, 1, 0, "[alice bob]", "Wed 7 23:30 (17:00 to 01:30)"},
	} {
		out, instead := better(asked.day, asked.hour, asked.minute)
		require.Equal(t, asked.out, out, asked)
		require.Equal(t, asked.better, instead, asked)
	}

	// Never one that has passed.
	view := freeTimes(crew, nil, "", utc, time.Date(2026, 10, 10, 13, 50, 0, 0, utc), time.Date(2026, 10, 11, 4, 0, 0, 0, utc))
	require.Equal(t, "Sun 11 08:00 (08:00 to 00:00)", said(view.Asked.Better, utc))
	view = freeTimes(crew, nil, "", utc, time.Date(2026, 10, 8, 20, 10, 0, 0, utc), time.Date(2026, 10, 8, 20, 20, 0, 0, utc))
	require.Equal(t, "Fri 9 20:30 (17:00 to 00:00)", said(view.Asked.Better, utc), "last night would have been as near")
}

// Over the network: who is named, what is refused, and what is just not
// answered.
func TestFreeTimesOverTheNetwork(t *testing.T) {
	s := hoursScene(t)
	require.Equal(t, http.StatusOK, putHours(s, sceneLinked, nineToFive).Code)
	require.Equal(t, http.StatusOK, putHours(s, sceneLinkedAdmin, nineToFive).Code)

	view := freeTimesOf(t, s, sceneLinked, "zone=America/Chicago")
	require.Equal(t, []freePerson{{UserID: sceneLinkedAdmin, Who: "Bob"}, {UserID: sceneLinked, Who: "Dave"}}, view.People)
	require.Equal(t, "2026-10-05", view.Pick)

	for _, wrong := range []string{"", "zone=", "zone=Local", "zone=Nowhere", "zone=UTC&at=soon", "zone=UTC&at=1e9"} {
		require.Equal(t, http.StatusBadRequest, s.serve(http.MethodGet, "/api/v1/free-times?"+wrong, sceneLinked, "", consoleHeader).Code, wrong)
	}
	for _, at := range []int64{0, -1, s.now.UnixMilli(), s.now.UnixMilli() + scheduleHorizonMS + 1} {
		require.Nil(t, freeTimesOf(t, s, sceneLinked, fmt.Sprintf("zone=UTC&at=%d", at)).Asked, at)
	}
	require.NotNil(t, freeTimesOf(t, s, sceneLinked, fmt.Sprintf("zone=UTC&at=%d", s.now.UnixMilli()+scheduleHorizonMS)).Asked)

	// A picture in a post is fetched with every reader's session, and asks
	// nothing for them.
	for range int(freeTimesReads) + 1 {
		require.Equal(t, http.StatusForbidden, s.serve(http.MethodGet, "/api/v1/free-times?zone=UTC", sceneLinked, "", nil).Code)
	}
	require.Len(t, freeTimesOf(t, s, sceneLinked, "zone=UTC").People, 2)

	// A link that cannot be read is not somebody who doesn't count.
	s.advance(2 * hoursReadTTL)
	s.faults.lock.Lock()
	s.faults.readFails[kvLinkByUserPrefix+sceneLinkedAdmin] = true
	s.faults.lock.Unlock()
	require.Equal(t, http.StatusServiceUnavailable, s.serve(http.MethodGet, "/api/v1/free-times?zone=UTC", sceneLinked, "", consoleHeader).Code)
	s.faults.lock.Lock()
	delete(s.faults.readFails, kvLinkByUserPrefix+sceneLinkedAdmin)
	s.faults.lock.Unlock()

	// Somebody deactivated is not waited for, and a name that cannot be read
	// is not somebody who is free.
	s.advance(2 * hoursReadTTL)
	s.lock.Lock()
	s.users[sceneLinkedAdmin].DeleteAt = 1
	s.lock.Unlock()
	require.Len(t, freeTimesOf(t, s, sceneLinked, "zone=UTC").People, 1)
	s.advance(2 * hoursReadTTL)
	s.failUser(sceneLinkedAdmin, true)
	require.Equal(t, http.StatusServiceUnavailable, s.serve(http.MethodGet, "/api/v1/free-times?zone=UTC", sceneLinked, "", consoleHeader).Code)
	s.failUser(sceneLinkedAdmin, false)

	// A minute's worth of questions, and then a refusal.
	s.advance(time.Hour)
	for range int(freeTimesReads) {
		require.Equal(t, http.StatusOK, s.serve(http.MethodGet, "/api/v1/free-times?zone=UTC", sceneLinked, "", consoleHeader).Code)
	}
	require.Equal(t, http.StatusTooManyRequests, s.serve(http.MethodGet, "/api/v1/free-times?zone=UTC", sceneLinked, "", consoleHeader).Code)
}

// A full house for two weeks is still an answer worth waiting for.
func BenchmarkFreeTimes(b *testing.B) {
	plan, err := workHours{Zone: "America/Chicago", Shifts: weekdays("09:00", "17:00")}.plan()
	require.NoError(b, err)
	crew := make([]freePerson, maxHoursPeople)
	for i := range crew {
		crew[i] = freePerson{UserID: fmt.Sprint(i), Who: fmt.Sprint(i), hours: plan}
	}

	for b.Loop() {
		freeTimes(crew, nil, "", time.UTC, freeNow, freeNow.AddDate(0, 0, 3))
	}
}

// From 4.14.0: what PUT and GET /me/hours answer, with hours and without, and
// GET /free-times for a crew of three with a time asked about.
func TestContractWorkHours(t *testing.T) {
	s := hoursScene(t)
	s.lock.Lock()
	s.users["uid-carol"] = &model.User{Id: "uid-carol", Username: "carol", FirstName: "Carol"}
	s.lock.Unlock()
	s.faults.lock.Lock()
	linkForTest(s.store, "uid-carol", "videokey-carol")
	s.faults.lock.Unlock()

	contractFixture(t, "hours-none.json", s.serve(http.MethodGet, "/api/v1/me/hours", sceneLinked, "", nil).Body.Bytes())

	saved := putHours(s, sceneLinked, `{"zone":"America/Chicago","shifts":[{"days":[1,2,3,4,5],"from":"09:00","to":"17:00"},{"days":[6],"from":"22:00","to":"06:00"}],"off":[{"first":"2026-10-12","last":"2026-10-14"},{"first":"2026-12-24","last":"2027-01-02","away":true},{"first":"2027-02-12","last":"2027-02-21","zone":"Asia/Tokyo"}]}`)
	require.Equal(t, http.StatusOK, saved.Code, saved.Body.String())
	require.JSONEq(t, saved.Body.String(), s.serve(http.MethodGet, "/api/v1/me/hours", sceneLinked, "", nil).Body.String())
	contractFixture(t, "hours.json", saved.Body.Bytes())

	require.Equal(t, http.StatusOK, putHours(s, sceneLinkedAdmin, `{"zone":"Europe/London","shifts":[{"days":[1,2,3,4,5],"from":"09:00","to":"17:30"}]}`).Code)
	require.Equal(t, http.StatusOK, putHours(s, "uid-carol", `{"zone":"America/New_York","shifts":[{"days":[3,4],"from":"15:00","to":"23:00"}],"off":[{"first":"2026-10-17","last":"2026-10-18","away":true}]}`).Code)

	at := time.Date(2026, 10, 7, 20, 0, 0, 0, in(t, "America/Chicago")).UnixMilli()
	response := s.serve(http.MethodGet, fmt.Sprintf("/api/v1/free-times?zone=America/Chicago&at=%d", at), sceneLinked, "", consoleHeader)
	require.Equal(t, http.StatusOK, response.Code)
	contractFixture(t, "free-times.json", response.Body.Bytes())

	refused := putHours(s, sceneLinked, `{"zone":"America/Chicago","shifts":[{"days":[],"from":"09:00","to":"17:00"}]}`)
	require.Equal(t, http.StatusBadRequest, refused.Code)
	contractFixture(t, "refusal-hours-days.json", refused.Body.Bytes())
}
