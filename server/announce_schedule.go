package main

import (
	"errors"
	"strconv"
	"strings"
	"time"
)

// When an announcement posts (announce.go). Four kinds, each at a time of
// day in a time zone of its own: once, on a date; every N days from a first
// date; weekly, on chosen weekdays from a first date; and monthly, on the
// weekday of the month the first date is, such as the second Tuesday. The
// three that repeat may have a last date. A time is worked out on each day with time.Date in
// the zone, so 09:00 stays 09:00 on the clock across summer time; a time the
// clock skips that day (02:30 when it jumps from 02:00 to 03:00) posts when
// the clock reads an hour on (03:30), and a time it passes twice (01:30 when
// it goes back from 02:00 to 01:00) posts the first time, in every zone.

const (
	announceOnce    = "once"
	announceDays    = "days"
	announceWeekly  = "weekly"
	announceMonthly = "monthly"

	// announceMostEvery is the longest gap "every N days" takes.
	announceMostEvery = 365

	// announceMostBetween bounds how many times between returns, so a
	// schedule of every day over a long gap costs a bounded amount.
	announceMostBetween = 64
)

// The editor's words for a schedule it cannot use, which the server says too.
const (
	announceZoneText       = "Choose a time zone, such as Europe/London."
	announceDateText       = "Choose the date it starts on."
	announceTimeText       = "Choose a time of day, such as 09:00."
	announceKindText       = "Choose once, every few days, weekly or monthly."
	announceEveryText      = "Every so many days takes a number from 1 to 365."
	announceWeekdaysText   = "Choose at least one day of the week."
	announceEndText        = "The last day can’t be before the first."
	announcePastText       = "That date and time has passed. Choose a time from now on."
	announceNoTimeLeftText = "That schedule has no time left to post: its last day has passed."
)

// announceSchedule is when an announcement posts, as the editor sends it.
type announceSchedule struct {
	Kind string `json:"kind"`

	// An IANA name; the editor starts it at the admin's own Mattermost
	// time zone.
	Zone string `json:"zone"`

	// YYYY-MM-DD: the day it posts (once), or the first day it may (the
	// others). For monthly it is also which weekday of the month it posts
	// on. The fifth one is the last, which every month has.
	Date string `json:"date"`

	// HH:MM, on a 24 hour clock.
	Time string `json:"time"`

	// For every N days: N.
	Every int `json:"every,omitempty"`

	// For weekly: the days, 0 for Sunday to 6 for Saturday.
	Weekdays []int `json:"weekdays,omitempty"`

	// YYYY-MM-DD, the last day it may post, or "" for no end. Not for once.
	End string `json:"end,omitempty"`
}

// civilDay is a day on the calendar, counted from 1970-01-01.
type civilDay int64

func dayOf(year int, month time.Month, day int) civilDay {
	return civilDay(time.Date(year, month, day, 0, 0, 0, 0, time.UTC).Unix() / 86400)
}

func (d civilDay) date() (int, time.Month, int) {
	return time.Unix(int64(d)*86400, 0).UTC().Date()
}

func dayOfTime(t time.Time) civilDay {
	return dayOf(t.Date())
}

func parseDay(text string) (civilDay, bool) {
	parsed, err := time.Parse("2006-01-02", strings.TrimSpace(text))
	if err != nil {
		return 0, false
	}

	return dayOfTime(parsed), true
}

func parseClock(text string) (hour, minute int, ok bool) {
	hh, mm, found := strings.Cut(strings.TrimSpace(text), ":")
	if !found || len(hh) != 2 || len(mm) != 2 {
		return 0, 0, false
	}
	hour, errHour := strconv.Atoi(hh)
	minute, errMinute := strconv.Atoi(mm)
	if errHour != nil || errMinute != nil || hour < 0 || hour > 23 || minute < 0 || minute > 59 {
		return 0, 0, false
	}

	return hour, minute, true
}

// announceZone is the zone by its IANA name. "Local" is the machine's, which
// differs between the nodes of a cluster, so it is not one.
func announceZone(name string) (*time.Location, bool) {
	name = strings.TrimSpace(name)
	if name == "" || strings.EqualFold(name, "Local") {
		return nil, false
	}

	location, err := time.LoadLocation(name)
	if err != nil {
		return nil, false
	}

	return location, true
}

// schedulePlan is a schedule read and checked, ready to answer when.
type schedulePlan struct {
	kind     string
	zone     *time.Location
	first    civilDay
	last     civilDay
	hasLast  bool
	hour     int
	minute   int
	every    int
	weekdays [7]bool
}

// plan reads the schedule, or says in the editor's words what is wrong.
func (s announceSchedule) plan() (schedulePlan, error) {
	var plan schedulePlan

	switch s.Kind {
	case announceOnce, announceDays, announceWeekly, announceMonthly:
		plan.kind = s.Kind
	default:
		return plan, errors.New(announceKindText)
	}

	zone, ok := announceZone(s.Zone)
	if !ok {
		return plan, errors.New(announceZoneText)
	}
	plan.zone = zone

	first, ok := parseDay(s.Date)
	if !ok {
		return plan, errors.New(announceDateText)
	}
	plan.first = first

	plan.hour, plan.minute, ok = parseClock(s.Time)
	if !ok {
		return plan, errors.New(announceTimeText)
	}

	if s.Kind == announceDays {
		if s.Every < 1 || s.Every > announceMostEvery {
			return plan, errors.New(announceEveryText)
		}
		plan.every = s.Every
	}

	if s.Kind == announceWeekly {
		for _, day := range s.Weekdays {
			if day < 0 || day > 6 {
				return plan, errors.New(announceWeekdaysText)
			}
			plan.weekdays[day] = true
		}
		if len(s.Weekdays) == 0 {
			return plan, errors.New(announceWeekdaysText)
		}
	}

	if s.Kind != announceOnce && strings.TrimSpace(s.End) != "" {
		last, ok := parseDay(s.End)
		if !ok || last < first {
			return plan, errors.New(announceEndText)
		}
		plan.last, plan.hasLast = last, true
	}

	return plan, nil
}

// at is the moment of the time of day on day, in the zone.
func (p schedulePlan) at(day civilDay) time.Time {
	year, month, date := day.date()
	at := time.Date(year, month, date, p.hour, p.minute, 0, 0, p.zone)

	// Near a change of the clock, the time read with the offset from before
	// the change, three hours before the moment time.Date gives. A time the
	// clock skips has no moment, and this is the time the clock reads as far
	// on as it jumped; a time the clock passes twice has two, and this is the
	// first.
	wall := time.Date(year, month, date, p.hour, p.minute, 0, 0, time.UTC)
	_, before := at.Add(-3 * time.Hour).Zone()
	first := wall.Add(-time.Duration(before) * time.Second).In(p.zone)
	if at.Hour() != p.hour || at.Minute() != p.minute || sameClock(first, at) {
		return first
	}

	return at
}

// sameClock is whether a and b read the same date and time of day.
func sameClock(a, b time.Time) bool {
	return a.Year() == b.Year() && a.YearDay() == b.YearDay() && a.Hour() == b.Hour() && a.Minute() == b.Minute()
}

// postsOn is whether day is one the schedule posts on.
func (p schedulePlan) postsOn(day civilDay) bool {
	if day < p.first || (p.hasLast && day > p.last) {
		return false
	}

	switch p.kind {
	case announceOnce:
		return day == p.first
	case announceDays:
		return int64(day-p.first)%int64(p.every) == 0
	case announceMonthly:
		return int64(day-p.first)%7 == 0 && sameWeekOfMonth(p.first, day)
	default:
		return p.weekdays[time.Unix(int64(day)*86400, 0).UTC().Weekday()]
	}
}

// sameWeekOfMonth is whether day is as far in its month as first is in its
// own: in the first seven days, the second, the third or the fourth, or in the
// last seven when first is after the 28th.
func sameWeekOfMonth(first, day civilDay) bool {
	_, _, of := first.date()
	if of > 28 {
		_, month, _ := day.date()
		_, later, _ := (day + 7).date()

		return month != later
	}
	_, _, date := day.date()

	return (date-1)/7 == (of-1)/7
}

// candidate is the first day at or after day that could be one it posts on,
// and false when there is none.
func (p schedulePlan) candidate(day civilDay) (civilDay, bool) {
	if day < p.first {
		day = p.first
	}

	switch p.kind {
	case announceOnce:
		if day > p.first {
			return 0, false
		}
	case announceDays:
		gap := int64(day - p.first)
		every := int64(p.every)
		day = p.first + civilDay((gap+every-1)/every*every)
	case announceMonthly:
		// At most five weeks lie between two of them.
		for i := 0; i < 35 && !p.postsOn(day); i++ {
			day++
		}
	default:
		for i := 0; i < 7 && !p.postsOn(day); i++ {
			day++
		}
	}

	if p.hasLast && day > p.last {
		return 0, false
	}

	return day, p.postsOn(day)
}

// next is the first time it posts at or after from, and false when it never
// does again.
func (p schedulePlan) next(from time.Time) (time.Time, bool) {
	// A day early, so a zone well behind UTC is not skipped past.
	day := dayOfTime(from.In(p.zone)) - 1

	for tries := 0; tries < 16; tries++ {
		found, ok := p.candidate(day)
		if !ok {
			return time.Time{}, false
		}
		if at := p.at(found); !at.Before(from) {
			return at, true
		}
		day = found + 1
	}

	return time.Time{}, false
}

// between is every time it posts from from to to, both included, oldest
// first, at most announceMostBetween of the newest.
func (p schedulePlan) between(from, to time.Time) []time.Time {
	var times []time.Time

	for cursor := from; !cursor.After(to); {
		at, ok := p.next(cursor)
		if !ok || at.After(to) {
			break
		}
		times = append(times, at)
		if len(times) > announceMostBetween {
			times = times[1:]
		}
		cursor = at.Add(time.Second)
	}

	return times
}
