package main

import (
	"time"
)

// Database cleanup (docs/database-cleanup.md): removing deleted messages for
// good. Mattermost keeps the row of every deleted message, marked deleted.
// While this is on, a message that has been deleted for a number of days is
// really removed, every night: its row, its edit history, its files, and what
// else hangs on it. Off until an admin switches it on.
//
// It has nothing to do with how old a message is, or with who or what deleted
// it, and it never touches a message that still stands. A pinned message is
// never removed either: marked deleted as well, it stays, and its thread with
// it.
//
// This file holds the settings, since when the feature is on and when it runs,
// all of it pure. The database is in purge_store.go, the nightly run in
// purge_run.go, the card's route in purge_api.go and the report in
// purge_report.go.

const (
	purgeDefaultDays = 7
	purgeMinDays     = 1
	purgeMaxDays     = 36500

	// purgeWait is how long after it is switched on, the days are lowered or
	// files are to be removed as well the first run may start: time to read
	// the card and to change one's mind.
	purgeWait = 24 * time.Hour

	// purgeAway is how long the job may go without a look before the wait
	// starts again. The server was off for that long, or its clock has jumped
	// ahead, and then a message deleted yesterday looks long gone.
	purgeAway = 24 * time.Hour

	// purgeApart is the least time between the starts of two runs, so that a
	// change of the hour or the zone does not give a night two.
	purgeApart = 12 * time.Hour

	// purgeLookNoted is how far the last look may lag in the store.
	purgeLookNoted = time.Hour
)

// purgeDays is how many days a deleted message is kept: at least one, because
// an app that was offline learns of a deletion from the deleted message.
func (c *configuration) purgeDays() int {
	switch {
	case c.DatabaseCleanupDays <= 0:
		return purgeDefaultDays
	case c.DatabaseCleanupDays < purgeMinDays:
		return purgeMinDays
	case c.DatabaseCleanupDays > purgeMaxDays:
		return purgeMaxDays
	default:
		return c.DatabaseCleanupDays
	}
}

// purgeSettings are the saved settings that decide what a run removes: a run
// stops when any of them changes.
type purgeSettings struct {
	On    bool
	Days  int
	Files string
}

func purgeSettingsOf(c *configuration) purgeSettings {
	return purgeSettings{On: c.EnableDatabaseCleanup, Days: c.purgeDays(), Files: c.historyFiles()}
}

// purgeCutoff is the time before which a message must have been deleted.
func purgeCutoff(now time.Time, days int) int64 {
	return now.Add(-time.Duration(days) * 24 * time.Hour).UnixMilli()
}

// purgeState is what the servers of a cluster agree on. All times are in
// milliseconds.
type purgeState struct {
	// Since is when it was switched on, or last changed to remove more, 0
	// while it is off; Days and Files are what it was then on with.
	Since int64  `json:"since,omitempty"`
	Days  int    `json:"days,omitempty"`
	Files string `json:"files,omitempty"`

	// Looked is the last look of the job, give or take purgeLookNoted.
	Looked int64 `json:"looked,omitempty"`

	// RanAt is when the last run started, and Running the same while it goes
	// on.
	RanAt   int64 `json:"ranAt,omitempty"`
	Running int64 `json:"running,omitempty"`

	// Reported is until when runs have been reported through ntfy.
	Reported int64 `json:"reported,omitempty"`
}

// look brings the state up to now under these settings.
func (s *purgeState) look(settings purgeSettings, now int64) {
	// A time that is still to come was noted by a clock that has been set
	// right since.
	if s.RanAt > now {
		s.RanAt = 0
	}
	if s.Running > now || now-s.Running >= historyWindowLength.Milliseconds() {
		s.Running = 0
	}
	if s.Reported == 0 || s.Reported > now {
		s.Reported = now
	}

	away := s.Looked != 0 && now-s.Looked > purgeAway.Milliseconds()
	if s.Looked > now || now-s.Looked >= purgeLookNoted.Milliseconds() {
		s.Looked = now
	}

	if !settings.On {
		s.Since, s.Days, s.Files = 0, 0, ""
		return
	}
	filesToo := s.Files != historyFilesRemove && settings.Files == historyFilesRemove
	if s.Since == 0 || s.Since > now || settings.Days < s.Days || filesToo || away {
		s.Since = now
	}
	s.Days, s.Files = settings.Days, settings.Files
}

// starts is when the first run may start, while it is on.
func (s *purgeState) starts() int64 {
	return s.Since + purgeWait.Milliseconds()
}

// purgeWindow is a run that may start: from when, and until when it may go on.
type purgeWindow struct {
	Start time.Time
	End   time.Time
}

// purgeNext is the next time a run may start, now or later: in the night's two
// hours, from the hour in the zone, after the wait and well after the last run.
// The state is as look left it, with the feature on.
func purgeNext(state *purgeState, now time.Time, loc *time.Location, hour int) purgeWindow {
	from := now
	if starts := time.UnixMilli(state.starts()); starts.After(from) {
		from = starts
	}
	if state.RanAt != 0 {
		if apart := time.UnixMilli(state.RanAt).Add(purgeApart); apart.After(from) {
			from = apart
		}
	}

	local := from.In(loc)
	for ahead := -1; ; ahead++ {
		start := time.Date(local.Year(), local.Month(), local.Day()+ahead, hour, 0, 0, 0, loc)
		end := start.Add(historyWindowLength)
		if !from.Before(end) {
			continue
		}
		if from.After(start) {
			start = from
		}

		return purgeWindow{Start: start, End: end}
	}
}
