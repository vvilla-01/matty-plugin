package main

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// History cleanup (docs/history.md): every night, at an hour an admin
// chooses, messages older than a number of days are deleted through
// Mattermost's own delete, pinned messages kept, until an admin has counted
// what would go and confirmed that count. Off until an admin switches it on.
//
// This file holds the settings as the cleanup reads them, the values a
// confirmation stores, which change voids a confirmation, the run's window
// in the night, and the channel lines. All of it is pure: the rules for
// which message goes are in history_rules.go, the database reads in
// history_store.go, the nightly run in history_run.go and the System
// Console's routes in history_api.go.

const (
	historyScopeAll    = "all"
	historyScopeListed = "listed"
	historyScopeExcept = "except"

	historyFilesRemove = "remove"
	historyFilesKeep   = "keep"

	historyDefaultDays = 30
	historyMinDays     = 7
	historyMaxDays     = 36500

	historyDefaultHour = 3

	// historyWindowLength is how long a night's run may go on, from the
	// hour.
	historyWindowLength = 2 * time.Hour

	historyDayLayout = "2006-01-02"

	// historyAway is how far apart two looks of the job may be before runs
	// wait: the server was off for that long, or its clock was changed, and
	// then yesterday's messages may look long due.
	historyAway = 24 * time.Hour

	// historyWait is how long they wait then: time for an admin to notice.
	historyWait = 24 * time.Hour

	// historyAwayLong is how far apart two looks may be before the
	// confirmation goes as well: by a clock that is ahead by more than the
	// fewest days that can be kept, no message at all may look new.
	historyAwayLong = historyMinDays * 24 * time.Hour

	// historyLookNoted is how far the last look may lag in the store.
	historyLookNoted = time.Hour
)

// historyDays is how many days of history are kept: at least seven, so that
// a slip of the keyboard cannot delete yesterday.
func (c *configuration) historyDays() int {
	switch {
	case c.HistoryDays <= 0:
		return historyDefaultDays
	case c.HistoryDays < historyMinDays:
		return historyMinDays
	case c.HistoryDays > historyMaxDays:
		return historyMaxDays
	default:
		return c.HistoryDays
	}
}

// historyScope is which channels are cleaned: every team channel, only the
// listed ones, or all but the listed ones. Anything else is every channel,
// the setting's default.
func (c *configuration) historyScope() string {
	switch strings.TrimSpace(c.HistoryScope) {
	case historyScopeListed:
		return historyScopeListed
	case historyScopeExcept:
		return historyScopeExcept
	default:
		return historyScopeAll
	}
}

// historyFiles is whether the files of deleted messages are removed from
// disk: "remove", the default, or "keep".
func (c *configuration) historyFiles() string {
	if strings.TrimSpace(c.HistoryFiles) == historyFilesKeep {
		return historyFilesKeep
	}

	return historyFilesRemove
}

// historyHour is the hour, in the cleanup's time zone, the night's run
// starts. Out of range is the default.
func (c *configuration) historyHour() int {
	if c.HistoryHour < 0 || c.HistoryHour > 23 {
		return historyDefaultHour
	}

	return c.HistoryHour
}

// historyZone is where the hour is read, and whether the name was known.
// Blank is the server's own zone, as for birthdays; a name that is not known
// is the server's own zone too, and the card says so.
func (c *configuration) historyZone() (*time.Location, bool) {
	name := strings.TrimSpace(c.HistoryZone)
	if name == "" {
		return time.Local, true
	}

	location, err := time.LoadLocation(name)
	if err != nil {
		return time.Local, false
	}

	return location, true
}

// historyChannelLines are the lines of the channel list: trimmed, with blank
// lines and # comments left out, each line once (the same line twice,
// whatever its case, is one line).
func historyChannelLines(setting string) []string {
	var lines []string
	seen := map[string]bool{}

	for _, raw := range strings.Split(setting, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		key := strings.ToLower(line)
		if seen[key] {
			continue
		}
		seen[key] = true
		lines = append(lines, line)
	}

	return lines
}

// splitHistoryLine is a line's team and channel, by the names in the URL.
func splitHistoryLine(line string) (string, string, bool) {
	team, channel, found := strings.Cut(line, "/")
	team, channel = strings.TrimSpace(team), strings.TrimSpace(channel)
	if !found || team == "" || channel == "" || strings.Contains(channel, "/") {
		return "", "", false
	}

	return team, channel, true
}

// historyLine is a line of the channel list and the channel it names.
type historyLine struct {
	Line string `json:"line"`
	ID   string `json:"id"`
}

// historyResolver finds the channels a team name and a channel name name.
type historyResolver func(team, channel string) ([]string, error)

// The sentences for a line that cannot be used. Each names the line as it
// was typed.
const (
	historyLineNotTeamChannel = "The line %q is not team/channel."
	historyLineNoChannel      = "The line %q names no channel."
	historyLineManyChannels   = "The line %q names more than one channel."
)

// resolveHistoryLines finds the channel each line names: every line that
// names exactly one, and problem, the first line that names none or more than
// one (or is not team/channel), in words for the card. err is a database that
// could not be read.
func resolveHistoryLines(lines []string, resolve historyResolver) ([]historyLine, string, error) {
	resolved := make([]historyLine, 0, len(lines))
	problem := ""
	note := func(format, line string) {
		if problem == "" {
			problem = fmt.Sprintf(format, line)
		}
	}

	for _, line := range lines {
		team, channel, ok := splitHistoryLine(line)
		if !ok {
			note(historyLineNotTeamChannel, line)
			continue
		}

		ids, err := resolve(team, channel)
		if err != nil {
			return nil, "", err
		}

		switch len(ids) {
		case 0:
			note(historyLineNoChannel, line)
		case 1:
			resolved = append(resolved, historyLine{Line: line, ID: ids[0]})
		default:
			note(historyLineManyChannels, line)
		}
	}

	return resolved, problem, nil
}

// historyValues are the settings that decide what goes, with the channel
// lines resolved: what a count counted with, and what a confirmation stores.
type historyValues struct {
	Days              int           `json:"days"`
	Scope             string        `json:"scope"`
	Channels          []historyLine `json:"channels"`
	DMs               bool          `json:"dms"`
	KeepPinnedThreads bool          `json:"keepPinnedThreads"`
	Files             string        `json:"files"`
}

// historyValuesOf are the settings in force, with the lines as resolved.
func historyValuesOf(c *configuration, lines []historyLine) historyValues {
	channels := append([]historyLine{}, lines...)
	if c.historyScope() == historyScopeAll {
		// Every channel: the list is not read, so it is not part of what
		// was counted.
		channels = []historyLine{}
	}

	return historyValues{
		Days:              c.historyDays(),
		Scope:             c.historyScope(),
		Channels:          channels,
		DMs:               c.HistoryDMs,
		KeepPinnedThreads: c.HistoryKeepPinnedThreads,
		Files:             c.historyFiles(),
	}
}

// sameHistoryValues is whether two sets of values are the same, the
// channels as a set of lines and ids.
func sameHistoryValues(a, b historyValues) bool {
	if a.Days != b.Days || a.Scope != b.Scope || a.DMs != b.DMs || a.KeepPinnedThreads != b.KeepPinnedThreads || a.Files != b.Files {
		return false
	}

	return strings.Join(historyLineKeys(a.Channels), "\n") == strings.Join(historyLineKeys(b.Channels), "\n")
}

func historyLineKeys(lines []historyLine) []string {
	keys := make([]string, 0, len(lines))
	for _, line := range lines {
		keys = append(keys, strings.ToLower(line.Line)+"\t"+line.ID)
	}
	sort.Strings(keys)

	return keys
}

func historyIDSet(lines []historyLine) map[string]bool {
	ids := map[string]bool{}
	for _, line := range lines {
		ids[line.ID] = true
	}

	return ids
}

func historySubset(small, big map[string]bool) bool {
	for id := range small {
		if !big[id] {
			return false
		}
	}

	return true
}

func historyMeets(a, b map[string]bool) bool {
	for id := range a {
		if b[id] {
			return true
		}
	}

	return false
}

// historyScopeWider is whether the current scope can reach a channel the
// confirmed one could not.
func historyScopeWider(confirmed, current historyValues) bool {
	was, now := historyIDSet(confirmed.Channels), historyIDSet(current.Channels)

	switch confirmed.Scope {
	case historyScopeListed:
		return current.Scope != historyScopeListed || !historySubset(now, was)
	case historyScopeExcept:
		switch current.Scope {
		case historyScopeExcept:
			return !historySubset(was, now)
		case historyScopeListed:
			return historyMeets(now, was)
		default:
			return len(was) > 0
		}
	default:
		return false
	}
}

// The reasons a change voids a confirmation, as the card finishes the
// sentence "The confirmation was voided because …".
const (
	historyWiderDays    = "fewer days are kept (%d, confirmed with %d)"
	historyWiderScope   = "more channels are cleaned than were confirmed"
	historyWiderDMs     = "direct and group messages are now included"
	historyWiderThreads = "a thread is no longer kept whole for a pinned message"
	historyWiderFiles   = "files are now removed from disk"
)

// historyWidenings are the ways the current values delete more than the
// confirmed ones: nothing for a change that deletes the same or less, which
// keeps the confirmation.
func historyWidenings(confirmed, current historyValues) []string {
	var reasons []string

	if current.Days < confirmed.Days {
		reasons = append(reasons, fmt.Sprintf(historyWiderDays, current.Days, confirmed.Days))
	}
	if historyScopeWider(confirmed, current) {
		reasons = append(reasons, historyWiderScope)
	}
	if current.DMs && !confirmed.DMs {
		reasons = append(reasons, historyWiderDMs)
	}
	if confirmed.KeepPinnedThreads && !current.KeepPinnedThreads {
		reasons = append(reasons, historyWiderThreads)
	}
	if current.Files == historyFilesRemove && confirmed.Files != historyFilesRemove {
		reasons = append(reasons, historyWiderFiles)
	}

	return reasons
}

// The sentences for a run that does not start because a line names another
// channel than the one confirmed.
const (
	historyLineMovedNone  = "The line %q names no channel now. Count and confirm again."
	historyLineMovedOther = "The line %q names a different channel than the one confirmed. Count and confirm again."
)

// historyLinesMoved is the sentence for the first confirmed line, still
// listed, that names no channel now or another channel than it did; else
// problem, the first line that cannot be used; else "". current holds the
// lines that resolved, lines every line as typed.
func historyLinesMoved(confirmed, current []historyLine, lines []string, problem string) string {
	now := map[string]string{}
	for _, line := range current {
		now[strings.ToLower(line.Line)] = line.ID
	}
	typed := map[string]bool{}
	for _, line := range lines {
		typed[strings.ToLower(line)] = true
	}

	for _, line := range confirmed {
		key := strings.ToLower(line.Line)
		if !typed[key] {
			// No longer listed: a change of the list, which the widening
			// rules judge.
			continue
		}

		id, found := now[key]
		switch {
		case !found:
			return fmt.Sprintf(historyLineMovedNone, line.Line)
		case id != line.ID:
			return fmt.Sprintf(historyLineMovedOther, line.Line)
		}
	}

	return problem
}

// historyWindow is one night's run: the day it belongs to (the date of its
// start, in the zone), its start and its end.
type historyWindow struct {
	Day    string
	Start  time.Time
	End    time.Time
	Inside bool
}

// historyWindowAt is the night's window now is in, if any: today's from the
// hour, or yesterday's, which reaches past midnight from 22:00 or 23:00.
func historyWindowAt(now time.Time, loc *time.Location, hour int) historyWindow {
	local := now.In(loc)

	for _, back := range []int{0, -1} {
		day := time.Date(local.Year(), local.Month(), local.Day()+back, 0, 0, 0, 0, loc)
		start := time.Date(day.Year(), day.Month(), day.Day(), hour, 0, 0, 0, loc)
		end := start.Add(historyWindowLength)
		if !now.Before(start) && now.Before(end) {
			return historyWindow{Day: day.Format(historyDayLayout), Start: start, End: end, Inside: true}
		}
	}

	return historyWindow{}
}

// historyDayOf is the date of a moment in milliseconds, in the zone.
func historyDayOf(ms int64, loc *time.Location) string {
	return time.UnixMilli(ms).In(loc).Format(historyDayLayout)
}

// historyLooks are the looks of the job, as the servers of a cluster agree on
// them. Both times are in milliseconds.
type historyLooks struct {
	// Looked is the last look, give or take historyLookNoted.
	Looked int64 `json:"looked"`

	// Since is the look that last came further than historyAway from the one
	// before it, or 0.
	Since int64 `json:"since,omitempty"`
}

// apart is how far the clock is from the last look, either way: a look far
// ahead was noted by a clock that has been set back since. The little that a
// clock is put right by after a server's start is no gap.
func (l *historyLooks) apart(now int64) time.Duration {
	if l.Looked == 0 {
		return 0
	}

	return time.Duration(max(now-l.Looked, l.Looked-now)) * time.Millisecond
}

// look adds a look.
func (l *historyLooks) look(now int64) {
	apart := l.apart(now)
	if apart > historyAway || l.Since > now {
		l.Since = now
	}
	if l.Looked == 0 || l.Looked > now || apart >= historyLookNoted {
		l.Looked = now
	}
}

// runsFrom is from when a run may start, as far as the looks go.
func (l *historyLooks) runsFrom() time.Time {
	if l.Since == 0 {
		return time.Time{}
	}

	return time.UnixMilli(l.Since).Add(historyWait)
}

// historyNextRun is when the next run starts: the first night's window that
// has not ended, whose day is after the day of the confirmation (never a run
// on the day it was confirmed) and after the night claimed last (a night
// claimed under a clock that was ahead holds back every night up to it), and
// at from at the earliest. Inside a window that may still run, it is that
// window's start, which is before now, or from when that is later than now.
func historyNextRun(now time.Time, loc *time.Location, hour int, confirmedAt int64, claimed string, from time.Time) time.Time {
	confirmedDay := historyDayOf(confirmedAt, loc)
	local := now.In(loc)
	if from.Before(now) {
		from = now
	}

	for back := -1; back <= 3; back++ {
		day := time.Date(local.Year(), local.Month(), local.Day()+back, 0, 0, 0, 0, loc)
		start := time.Date(day.Year(), day.Month(), day.Day(), hour, 0, 0, 0, loc)
		name := day.Format(historyDayLayout)
		if !start.Add(historyWindowLength).After(from) || name <= confirmedDay || name <= claimed {
			continue
		}
		if from.After(now) && from.After(start) {
			return from
		}

		return start
	}

	return time.Time{}
}
