package main

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func mustPlan(t *testing.T, s announceSchedule) schedulePlan {
	t.Helper()

	plan, err := s.plan()
	require.NoError(t, err)

	return plan
}

func utc(text string) time.Time {
	at, err := time.Parse(time.RFC3339, text)
	if err != nil {
		panic(err)
	}

	return at
}

// The times a schedule posts at, in UTC, from from for as many as asked.
func nextTimes(t *testing.T, plan schedulePlan, from time.Time, count int) []string {
	t.Helper()

	var times []string
	for len(times) < count {
		at, ok := plan.next(from)
		if !ok {
			break
		}
		times = append(times, at.UTC().Format(time.RFC3339))
		from = at.Add(time.Second)
	}

	return times
}

// 09:00 stays 09:00 on the clock across summer time, in two zones that
// change on different days and in different directions.
func TestAnAnnouncementKeepsItsClockTimeAcrossSummerTime(t *testing.T) {
	cases := []struct {
		name     string
		schedule announceSchedule
		from     string
		want     []string
	}{
		{
			name:     "London, weekly on Mondays, into summer time on 28 March 2027",
			schedule: announceSchedule{Kind: announceWeekly, Zone: "Europe/London", Date: "2027-03-01", Time: "09:00", Weekdays: []int{1}},
			from:     "2027-03-20T00:00:00Z",
			want:     []string{"2027-03-22T09:00:00Z", "2027-03-29T08:00:00Z", "2027-04-05T08:00:00Z"},
		},
		{
			name:     "London, weekly on Sundays, out of summer time on 31 October 2027",
			schedule: announceSchedule{Kind: announceWeekly, Zone: "Europe/London", Date: "2027-10-01", Time: "09:00", Weekdays: []int{0}},
			from:     "2027-10-20T00:00:00Z",
			want:     []string{"2027-10-24T08:00:00Z", "2027-10-31T09:00:00Z", "2027-11-07T09:00:00Z"},
		},
		{
			name:     "New York, every day, into summer time on 14 March 2027",
			schedule: announceSchedule{Kind: announceDays, Zone: "America/New_York", Date: "2027-03-01", Time: "09:00", Every: 1},
			from:     "2027-03-13T00:00:00Z",
			want:     []string{"2027-03-13T14:00:00Z", "2027-03-14T13:00:00Z", "2027-03-15T13:00:00Z"},
		},
		{
			name:     "New York, every day, out of summer time on 7 November 2027",
			schedule: announceSchedule{Kind: announceDays, Zone: "America/New_York", Date: "2027-11-01", Time: "18:30", Every: 1},
			from:     "2027-11-06T00:00:00Z",
			want:     []string{"2027-11-06T22:30:00Z", "2027-11-07T23:30:00Z"},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			plan := mustPlan(t, c.schedule)
			require.Equal(t, c.want, nextTimes(t, plan, utc(c.from), len(c.want)))

			for _, at := range c.want {
				local := utc(at).In(plan.zone)
				require.Equal(t, c.schedule.Time, local.Format("15:04"), "the clock time in the zone")
			}
		})
	}
}

// A time the clock skips that day still posts that day, moved on as far as
// the clock jumped, and no day is skipped or doubled.
func TestAnAnnouncementAtATimeTheClockSkipsStillPostsThatDay(t *testing.T) {
	plan := mustPlan(t, announceSchedule{Kind: announceDays, Zone: "America/New_York", Date: "2027-03-01", Time: "02:30", Every: 1})

	times := plan.between(utc("2027-03-13T00:00:00Z"), utc("2027-03-16T00:00:00Z"))
	require.Len(t, times, 3)
	require.Equal(t, "2027-03-13", times[0].In(plan.zone).Format("2006-01-02"))
	require.Equal(t, "2027-03-14", times[1].In(plan.zone).Format("2006-01-02"))
	require.Equal(t, "03:30", times[1].In(plan.zone).Format("15:04"))
	require.Equal(t, "2027-03-15", times[2].In(plan.zone).Format("2006-01-02"))

	// The same in zones east of UTC, where the hour skipped is earlier in
	// UTC than the time asked for. A skipped time moves on as far as the
	// clock jumped; build/check-announce.mjs holds the console to the same
	// moments.
	cases := []struct {
		zone, date, time, want, clock string
	}{
		{"America/New_York", "2027-03-14", "02:30", "2027-03-14T07:30:00Z", "03:30"},
		{"Europe/London", "2027-03-28", "01:30", "2027-03-28T01:30:00Z", "02:30"},
		{"Europe/Berlin", "2027-03-28", "02:30", "2027-03-28T01:30:00Z", "03:30"},
		{"Australia/Sydney", "2027-10-03", "02:30", "2027-10-02T16:30:00Z", "03:30"},
		{"Pacific/Auckland", "2027-09-26", "02:30", "2027-09-25T14:30:00Z", "03:30"},
		// Where the clock skips two hours, the time is two hours on.
		{"Antarctica/Troll", "2027-03-28", "02:30", "2027-03-28T02:30:00Z", "04:30"},
		// An ordinary time just after the clock goes forward keeps its time.
		{"Europe/London", "2027-03-28", "03:30", "2027-03-28T02:30:00Z", "03:30"},
		{"Europe/Berlin", "2027-03-28", "04:30", "2027-03-28T02:30:00Z", "04:30"},
		{"Australia/Sydney", "2027-10-03", "04:30", "2027-10-02T17:30:00Z", "04:30"},
		{"Pacific/Auckland", "2027-09-26", "04:30", "2027-09-25T15:30:00Z", "04:30"},
	}
	for _, c := range cases {
		once := mustPlan(t, announceSchedule{Kind: announceOnce, Zone: c.zone, Date: c.date, Time: c.time})
		require.Equal(t, []string{c.want}, nextTimes(t, once, utc("2027-01-01T00:00:00Z"), 1), c.zone+" "+c.time)
		require.Equal(t, c.clock, utc(c.want).In(once.zone).Format("15:04"), c.zone+" "+c.time)
	}
}

// A time the clock passes twice that day posts once, the first time, and
// the days either side keep their time; build/check-announce.mjs holds the
// console to the same moments.
func TestAnAnnouncementAtATimeTheClockPassesTwicePostsTheFirstTime(t *testing.T) {
	plan := mustPlan(t, announceSchedule{Kind: announceDays, Zone: "Europe/London", Date: "2027-10-01", Time: "01:30", Every: 1})
	require.Equal(t, []string{"2027-10-30T00:30:00Z", "2027-10-31T00:30:00Z", "2027-11-01T01:30:00Z"},
		nextTimes(t, plan, utc("2027-10-29T12:00:00Z"), 3))

	cases := []struct {
		zone, date, time, want string
	}{
		{"America/New_York", "2027-11-07", "01:30", "2027-11-07T05:30:00Z"},
		{"Europe/London", "2027-10-31", "01:30", "2027-10-31T00:30:00Z"},
		{"Europe/Berlin", "2027-10-31", "02:30", "2027-10-31T00:30:00Z"},
		{"Australia/Sydney", "2027-04-04", "02:30", "2027-04-03T15:30:00Z"},
		{"Pacific/Auckland", "2027-04-04", "02:30", "2027-04-03T13:30:00Z"},
		// Where the clock goes back half an hour.
		{"Australia/Lord_Howe", "2027-04-04", "01:45", "2027-04-03T14:45:00Z"},
		// An ordinary time just after the clock goes back keeps its time.
		{"Europe/London", "2027-10-31", "02:30", "2027-10-31T02:30:00Z"},
		{"Europe/Berlin", "2027-10-31", "03:30", "2027-10-31T02:30:00Z"},
		{"Australia/Sydney", "2027-04-04", "03:30", "2027-04-03T17:30:00Z"},
		{"Pacific/Auckland", "2027-04-04", "03:30", "2027-04-03T15:30:00Z"},
		{"Australia/Lord_Howe", "2027-04-04", "02:30", "2027-04-03T16:00:00Z"},
	}
	for _, c := range cases {
		once := mustPlan(t, announceSchedule{Kind: announceOnce, Zone: c.zone, Date: c.date, Time: c.time})
		require.Equal(t, []string{c.want}, nextTimes(t, once, utc("2027-01-01T00:00:00Z"), 1), c.zone+" "+c.time)
		require.Equal(t, c.time, utc(c.want).In(once.zone).Format("15:04"), c.zone+" "+c.time)
	}
}

func TestEveryNDaysCountsFromTheFirstDay(t *testing.T) {
	plan := mustPlan(t, announceSchedule{Kind: announceDays, Zone: "UTC", Date: "2027-01-01", Time: "12:00", Every: 3})

	require.Equal(t, []string{"2027-01-01T12:00:00Z", "2027-01-04T12:00:00Z", "2027-01-07T12:00:00Z"},
		nextTimes(t, plan, utc("2026-12-01T00:00:00Z"), 3), "nothing before the first day")
	require.Equal(t, []string{"2027-01-10T12:00:00Z"}, nextTimes(t, plan, utc("2027-01-07T12:00:01Z"), 1))
	require.Equal(t, []string{"2027-04-01T12:00:00Z"}, nextTimes(t, plan, utc("2027-03-31T00:00:00Z"), 1), "day 90 is a third day")

	weekly := mustPlan(t, announceSchedule{Kind: announceDays, Zone: "Europe/Berlin", Date: "2027-01-04", Time: "07:15", Every: 7})
	require.Equal(t, []string{"2027-01-04T06:15:00Z", "2027-01-11T06:15:00Z"}, nextTimes(t, weekly, utc("2027-01-01T00:00:00Z"), 2))
}

func TestWeeklyPostsOnEachChosenDay(t *testing.T) {
	// Monday, Wednesday and Friday from Wednesday 6 January 2027.
	plan := mustPlan(t, announceSchedule{Kind: announceWeekly, Zone: "UTC", Date: "2027-01-06", Time: "18:00", Weekdays: []int{5, 1, 3}})

	require.Equal(t, []string{
		"2027-01-06T18:00:00Z", "2027-01-08T18:00:00Z", "2027-01-11T18:00:00Z", "2027-01-13T18:00:00Z",
	}, nextTimes(t, plan, utc("2027-01-01T00:00:00Z"), 4))

	require.Equal(t, []string{"2027-01-08T18:00:00Z"}, nextTimes(t, plan, utc("2027-01-06T18:00:01Z"), 1), "a second after one is the next")
	require.Equal(t, []string{"2027-01-06T18:00:00Z"}, nextTimes(t, plan, utc("2027-01-06T18:00:00Z"), 1), "the very moment counts")
}

func TestMonthlyPostsOnTheSameWeekdayOfEveryMonth(t *testing.T) {
	days := func(first, from string, n int, end string) []string {
		plan := mustPlan(t, announceSchedule{Kind: announceMonthly, Zone: "UTC", Date: first, Time: "12:00", End: end})
		times := nextTimes(t, plan, utc(from), n)
		for i, at := range times {
			times[i] = strings.TrimSuffix(at, "T12:00:00Z")
		}

		return times
	}

	require.Equal(t, []string{"2027-01-02", "2027-02-06", "2027-03-06", "2027-04-03", "2027-05-01", "2027-06-05"},
		days("2027-01-02", "2026-12-01T00:00:00Z", 6, ""), "the first Saturday, one a month however many a month has")
	require.Equal(t, []string{"2027-01-12", "2027-02-09", "2027-03-09"},
		days("2027-01-12", "2027-01-01T00:00:00Z", 3, ""), "the second Tuesday")
	require.Equal(t, []string{"2027-02-22", "2027-03-22", "2027-04-26"},
		days("2027-02-22", "2027-02-01T00:00:00Z", 3, ""), "the fourth Monday, which is not always the last")
	require.Equal(t, []string{"2027-01-29", "2027-02-26", "2027-03-26", "2027-04-30"},
		days("2027-01-29", "2027-01-01T00:00:00Z", 4, ""), "a fifth Friday is the last")
	require.Equal(t, []string{"2027-12-04", "2028-01-01"}, days("2027-01-02", "2027-11-07T00:00:00Z", 2, ""), "into another year")
	require.Equal(t, []string{"2027-02-06"}, days("2027-01-02", "2027-01-02T12:00:01Z", 1, ""), "a second after one is the next")
	require.Equal(t, []string{"2027-01-02", "2027-02-06"}, days("2027-01-02", "2026-12-01T00:00:00Z", 9, "2027-03-05"), "no more after its last day")

	// Noon stays noon when the clocks change.
	london := mustPlan(t, announceSchedule{Kind: announceMonthly, Zone: "Europe/London", Date: "2027-03-06", Time: "12:00"})
	require.Equal(t, []string{"2027-03-06T12:00:00Z", "2027-04-03T11:00:00Z"}, nextTimes(t, london, utc("2027-03-01T00:00:00Z"), 2))
}

func TestTheLastDayIsTheLastItPosts(t *testing.T) {
	plan := mustPlan(t, announceSchedule{Kind: announceDays, Zone: "Asia/Tokyo", Date: "2027-05-01", Time: "08:00", Every: 2, End: "2027-05-05"})
	require.Equal(t, []string{"2027-04-30T23:00:00Z", "2027-05-02T23:00:00Z", "2027-05-04T23:00:00Z"},
		nextTimes(t, plan, utc("2027-04-01T00:00:00Z"), 10), "the 1st, 3rd and 5th in Tokyo, and no more")

	_, ok := plan.next(utc("2027-05-04T23:00:01Z"))
	require.False(t, ok)

	weekly := mustPlan(t, announceSchedule{Kind: announceWeekly, Zone: "UTC", Date: "2027-01-01", Time: "10:00", Weekdays: []int{2}, End: "2027-01-11"})
	_, ok = weekly.next(utc("2027-01-06T00:00:00Z"))
	require.False(t, ok, "no Tuesday is left before the last day")
}

func TestOnceIsOnce(t *testing.T) {
	plan := mustPlan(t, announceSchedule{Kind: announceOnce, Zone: "Australia/Sydney", Date: "2027-02-01", Time: "09:00", End: "2027-12-31"})

	require.Equal(t, []string{"2027-01-31T22:00:00Z"}, nextTimes(t, plan, utc("2026-12-01T00:00:00Z"), 5), "a last day means nothing for once")

	_, ok := plan.next(utc("2027-01-31T22:00:01Z"))
	require.False(t, ok)
}

func TestBetweenIsEveryTimeInOrderAndBounded(t *testing.T) {
	plan := mustPlan(t, announceSchedule{Kind: announceDays, Zone: "UTC", Date: "2027-01-01", Time: "00:30", Every: 1})

	times := plan.between(utc("2027-01-01T00:30:00Z"), utc("2027-01-03T00:30:00Z"))
	require.Len(t, times, 3, "both ends included")
	require.True(t, times[0].Before(times[1]) && times[1].Before(times[2]))

	many := plan.between(utc("2027-01-01T00:00:00Z"), utc("2027-12-31T00:00:00Z"))
	require.Len(t, many, announceMostBetween, "bounded")
	require.Equal(t, "2027-12-30T00:30:00Z", many[len(many)-1].Format(time.RFC3339), "the newest are kept")
}

func TestASchedulesMistakesAreSaidInTheEditorsWords(t *testing.T) {
	good := announceSchedule{Kind: announceWeekly, Zone: "Europe/London", Date: "2027-01-01", Time: "09:00", Weekdays: []int{1}}
	cases := []struct {
		change func(s *announceSchedule)
		want   string
	}{
		{func(s *announceSchedule) { s.Kind = "yearly" }, announceKindText},
		{func(s *announceSchedule) { s.Zone = "" }, announceZoneText},
		{func(s *announceSchedule) { s.Zone = "Local" }, announceZoneText},
		{func(s *announceSchedule) { s.Zone = "Nowhere/Village" }, announceZoneText},
		{func(s *announceSchedule) { s.Date = "2027-02-30" }, announceDateText},
		{func(s *announceSchedule) { s.Time = "9:00" }, announceTimeText},
		{func(s *announceSchedule) { s.Time = "24:00" }, announceTimeText},
		{func(s *announceSchedule) { s.Weekdays = nil }, announceWeekdaysText},
		{func(s *announceSchedule) { s.Weekdays = []int{7} }, announceWeekdaysText},
		{func(s *announceSchedule) { s.End = "2026-12-31" }, announceEndText},
		{func(s *announceSchedule) { s.Kind, s.Every = announceDays, 0 }, announceEveryText},
		{func(s *announceSchedule) { s.Kind, s.Every = announceDays, 366 }, announceEveryText},
	}

	_, err := good.plan()
	require.NoError(t, err)

	for _, c := range cases {
		s := good
		s.Weekdays = append([]int(nil), good.Weekdays...)
		c.change(&s)
		_, err := s.plan()
		require.EqualError(t, err, c.want, "%+v", s)
	}
}
