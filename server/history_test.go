package main

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestHistorySettingsAreReadSafely(t *testing.T) {
	require.Equal(t, 30, (&configuration{}).historyDays(), "never saved")
	require.Equal(t, 7, (&configuration{HistoryDays: 3}).historyDays(), "at least seven")
	require.Equal(t, 7, (&configuration{HistoryDays: 1}).historyDays(), "from 1 to 6 is taken as 7")
	require.Equal(t, 30, (&configuration{HistoryDays: -3}).historyDays(), "blank or 0 is the default")
	require.Equal(t, 7, (&configuration{HistoryDays: 7}).historyDays())
	require.Equal(t, 45, (&configuration{HistoryDays: 45}).historyDays())

	require.Equal(t, historyScopeAll, (&configuration{}).historyScope())
	require.Equal(t, historyScopeAll, (&configuration{HistoryScope: "nonsense"}).historyScope())
	require.Equal(t, historyScopeListed, (&configuration{HistoryScope: "listed"}).historyScope())
	require.Equal(t, historyScopeExcept, (&configuration{HistoryScope: " except "}).historyScope())

	require.Equal(t, historyFilesRemove, (&configuration{}).historyFiles(), "the default removes")
	require.Equal(t, historyFilesKeep, (&configuration{HistoryFiles: "keep"}).historyFiles())

	require.Equal(t, 3, (&configuration{HistoryHour: 24}).historyHour())
	require.Equal(t, 0, (&configuration{HistoryHour: 0}).historyHour())

	zone, known := (&configuration{HistoryZone: "Europe/London"}).historyZone()
	require.True(t, known)
	require.Equal(t, "Europe/London", zone.String())
	zone, known = (&configuration{HistoryZone: "Mars/Olympus"}).historyZone()
	require.False(t, known)
	require.Equal(t, time.Local, zone)
}

func TestTheChannelLinesAreResolvedOneChannelEach(t *testing.T) {
	lines := historyChannelLines("team-a/town-square\n\n# a comment\nTEAM-A/Town-Square\n  team-a/off-topic  \nteam-b/both\nnoslash\nteam-a/gone")
	require.Equal(t, []string{"team-a/town-square", "team-a/off-topic", "team-b/both", "noslash", "team-a/gone"}, lines)

	resolve := func(team, channel string) ([]string, error) {
		switch team + "/" + channel {
		case "team-a/town-square":
			return []string{"ch-town"}, nil
		case "team-a/off-topic":
			return []string{"ch-off"}, nil
		case "team-b/both":
			return []string{"ch-1", "ch-2"}, nil
		}

		return nil, nil
	}

	resolved, problem, err := resolveHistoryLines(lines[:2], resolve)
	require.NoError(t, err)
	require.Empty(t, problem)
	require.Equal(t, []historyLine{{Line: "team-a/town-square", ID: "ch-town"}, {Line: "team-a/off-topic", ID: "ch-off"}}, resolved)

	_, problem, _ = resolveHistoryLines([]string{"team-b/both"}, resolve)
	require.Equal(t, `The line "team-b/both" names more than one channel.`, problem)

	_, problem, _ = resolveHistoryLines([]string{"team-a/gone"}, resolve)
	require.Equal(t, `The line "team-a/gone" names no channel.`, problem)

	resolved, problem, _ = resolveHistoryLines([]string{"noslash", "team-a/town-square"}, resolve)
	require.Equal(t, `The line "noslash" is not team/channel.`, problem)
	require.Equal(t, []historyLine{{Line: "team-a/town-square", ID: "ch-town"}}, resolved, "the lines that resolve are still resolved")

	_, _, err = resolveHistoryLines([]string{"team-a/town-square"}, func(string, string) ([]string, error) { return nil, errors.New("down") })
	require.Error(t, err)
}

func historyBase() historyValues {
	return historyValues{
		Days:              30,
		Scope:             historyScopeAll,
		Channels:          []historyLine{},
		DMs:               false,
		KeepPinnedThreads: true,
		Files:             historyFilesKeep,
	}
}

func TestAWideningChangeVoidsAndANarrowingOneKeeps(t *testing.T) {
	base := historyBase()
	require.Empty(t, historyWidenings(base, base))

	type change struct {
		name  string
		edit  func(*historyValues)
		widen bool
	}
	for _, c := range []change{
		{"fewer days", func(v *historyValues) { v.Days = 14 }, true},
		{"more days", func(v *historyValues) { v.Days = 60 }, false},
		{"direct messages in", func(v *historyValues) { v.DMs = true }, true},
		{"whole threads no longer kept", func(v *historyValues) { v.KeepPinnedThreads = false }, true},
		{"files removed from disk", func(v *historyValues) { v.Files = historyFilesRemove }, true},
		{"every channel to the listed ones", func(v *historyValues) {
			v.Scope, v.Channels = historyScopeListed, []historyLine{{"a/b", "ch-b"}}
		}, false},
		{"every channel to all but the listed ones", func(v *historyValues) {
			v.Scope, v.Channels = historyScopeExcept, []historyLine{{"a/b", "ch-b"}}
		}, false},
	} {
		changed := historyBase()
		c.edit(&changed)
		require.Equal(t, c.widen, len(historyWidenings(base, changed)) > 0, c.name)
	}

	// The reverse of the narrowing ones widen.
	wide := historyBase()
	wide.DMs, wide.KeepPinnedThreads, wide.Files, wide.Days = true, false, historyFilesRemove, 14
	for _, c := range []change{
		{"direct messages out", func(v *historyValues) { v.DMs = false }, false},
		{"whole threads kept", func(v *historyValues) { v.KeepPinnedThreads = true }, false},
		{"files left on disk", func(v *historyValues) { v.Files = historyFilesKeep }, false},
	} {
		changed := wide
		c.edit(&changed)
		require.Equal(t, c.widen, len(historyWidenings(wide, changed)) > 0, c.name)
	}

	reasons := historyWidenings(base, historyValues{Days: 14, Scope: historyScopeAll, DMs: true, Files: historyFilesRemove})
	require.Equal(t, []string{
		"fewer days are kept (14, confirmed with 30)",
		"direct and group messages are now included",
		"a thread is no longer kept whole for a pinned message",
		"files are now removed from disk",
	}, reasons)
}

func TestAWiderSetOfChannelsVoids(t *testing.T) {
	listed := func(ids ...string) historyValues {
		v := historyBase()
		v.Scope = historyScopeListed
		for _, id := range ids {
			v.Channels = append(v.Channels, historyLine{Line: "t/" + id, ID: id})
		}

		return v
	}
	except := func(ids ...string) historyValues {
		v := listed(ids...)
		v.Scope = historyScopeExcept

		return v
	}
	all := historyBase()

	require.False(t, historyScopeWider(listed("a", "b"), listed("a")), "a channel taken off the list")
	require.True(t, historyScopeWider(listed("a"), listed("a", "b")), "a channel added to the list")
	require.True(t, historyScopeWider(listed("a"), all), "the list to every channel")
	require.True(t, historyScopeWider(listed("a"), except("b")), "the list to all but some")

	require.False(t, historyScopeWider(except("a"), except("a", "b")), "a channel more left out")
	require.True(t, historyScopeWider(except("a", "b"), except("a")), "a channel no longer left out")
	require.True(t, historyScopeWider(except("a"), all), "nothing left out any more")
	require.False(t, historyScopeWider(except(), all), "nothing was left out")
	require.False(t, historyScopeWider(except("a"), listed("b")), "only channels that were cleaned already")
	require.True(t, historyScopeWider(except("a"), listed("a")), "a channel that was left out")

	require.False(t, historyScopeWider(all, listed("a")))
	require.False(t, historyScopeWider(all, except("a")))

	// The same lines naming other channels: the ids are what count.
	renamed := listed("a")
	renamed.Channels[0].ID = "other"
	require.True(t, historyScopeWider(listed("a"), renamed))
}

func TestARunDoesNotStartWhenAConfirmedLineMoved(t *testing.T) {
	confirmed := []historyLine{{Line: "team-a/general", ID: "ch-general"}, {Line: "team-a/random", ID: "ch-random"}}
	lines := []string{"team-a/general", "team-a/random"}

	require.Empty(t, historyLinesMoved(confirmed, confirmed, lines, ""))

	require.Equal(t, `The line "team-a/random" names a different channel than the one confirmed. Count and confirm again.`,
		historyLinesMoved(confirmed, []historyLine{confirmed[0], {Line: "team-a/random", ID: "ch-new"}}, lines, ""))

	require.Equal(t, `The line "team-a/general" names no channel now. Count and confirm again.`,
		historyLinesMoved(confirmed, confirmed[1:], lines, `The line "team-a/general" names no channel.`))

	// A line taken off the list is a change of the list, not a move.
	require.Empty(t, historyLinesMoved(confirmed, confirmed[:1], lines[:1], ""))

	// A new line that names nothing stops the run too.
	require.Equal(t, `The line "team-a/typo" names no channel.`,
		historyLinesMoved(confirmed, confirmed, append(lines, "team-a/typo"), `The line "team-a/typo" names no channel.`))
}

func TestTheNightsWindow(t *testing.T) {
	london, err := time.LoadLocation("Europe/London")
	require.NoError(t, err)

	at := func(day, clock string) time.Time {
		moment, err := time.ParseInLocation("2006-01-02 15:04", day+" "+clock, london)
		require.NoError(t, err)

		return moment
	}

	w := historyWindowAt(at("2026-12-22", "03:00"), london, 3)
	require.True(t, w.Inside)
	require.Equal(t, "2026-12-22", w.Day)
	require.Equal(t, at("2026-12-22", "05:00"), w.End)

	require.True(t, historyWindowAt(at("2026-12-22", "04:59"), london, 3).Inside)
	require.False(t, historyWindowAt(at("2026-12-22", "05:00"), london, 3).Inside, "two hours, no more")
	require.False(t, historyWindowAt(at("2026-12-22", "02:59"), london, 3).Inside)

	// From 23:00 the window reaches past midnight, and belongs to the night
	// it started on.
	w = historyWindowAt(at("2026-12-23", "00:30"), london, 23)
	require.True(t, w.Inside)
	require.Equal(t, "2026-12-22", w.Day)

	// The night the clocks go forward, 01:00 is 02:00; the window is still
	// two real hours.
	w = historyWindowAt(at("2027-03-28", "02:30"), london, 1)
	require.True(t, w.Inside)
	require.Equal(t, 2*time.Hour, w.End.Sub(w.Start))
}

func TestNeverARunOnTheDayItIsConfirmed(t *testing.T) {
	zone := time.UTC
	at := func(value string) time.Time {
		moment, err := time.Parse("2006-01-02 15:04", value)
		require.NoError(t, err)

		return moment
	}

	// Confirmed at 02:00, before the hour: still not tonight.
	confirmed := at("2026-12-22 02:00").UnixMilli()
	require.Equal(t, at("2026-12-23 03:00"), historyNextRun(at("2026-12-22 02:00"), zone, 3, confirmed, "", time.Time{}))

	// Confirmed at 03:30, inside the window: not this window.
	confirmed = at("2026-12-22 03:30").UnixMilli()
	require.Equal(t, at("2026-12-23 03:00"), historyNextRun(at("2026-12-22 03:30"), zone, 3, confirmed, "", time.Time{}))

	// The next day, inside the window that has not run yet: that window.
	require.Equal(t, at("2026-12-23 03:00"), historyNextRun(at("2026-12-23 03:20"), zone, 3, confirmed, "", time.Time{}))

	// That night already claimed: the one after.
	require.Equal(t, at("2026-12-24 03:00"), historyNextRun(at("2026-12-23 03:20"), zone, 3, confirmed, "2026-12-23", time.Time{}))

	// A night claimed ahead of the clock: none before it, the one after it.
	require.Equal(t, at("2026-12-26 03:00"), historyNextRun(at("2026-12-23 02:00"), zone, 3, confirmed, "2026-12-25", time.Time{}))

	// A year ahead: no run to show.
	require.True(t, historyNextRun(at("2026-12-23 02:00"), zone, 3, confirmed, "2027-12-23", time.Time{}).IsZero())

	// None before a time: that time when it is inside the night's window,
	// and the night after when the window is over by then.
	require.Equal(t, at("2026-12-23 04:10"), historyNextRun(at("2026-12-23 02:00"), zone, 3, confirmed, "", at("2026-12-23 04:10")))
	require.Equal(t, at("2026-12-24 03:00"), historyNextRun(at("2026-12-23 02:00"), zone, 3, confirmed, "", at("2026-12-23 05:00")))
	require.Equal(t, at("2026-12-25 03:00"), historyNextRun(at("2026-12-23 02:00"), zone, 3, confirmed, "", at("2026-12-24 05:00")))
	require.Equal(t, at("2026-12-23 03:00"), historyNextRun(at("2026-12-23 04:20"), zone, 3, confirmed, "", at("2026-12-23 04:10")))
}

func TestAStoredFileIsOnlyEverRemovedUnderTheDirectory(t *testing.T) {
	root := "/srv/mattermost/data"

	full, ok := historyFilePath(root, "20261201/teams/t/channels/c/users/u/f/a.png")
	require.True(t, ok)
	require.Equal(t, "/srv/mattermost/data/20261201/teams/t/channels/c/users/u/f/a.png", full)

	for _, path := range []string{"", "/etc/passwd", "../config/config.json", "a/../../x", ".", "a/.."} {
		_, ok := historyFilePath(root, path)
		require.False(t, ok, path)
	}

	_, ok = historyFilePath("", "a.png")
	require.False(t, ok, "no directory, no removal")
}
