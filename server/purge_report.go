package main

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// The report of a night: one notice through ntfy (ntfy.go) for what History
// cleanup deleted and what was removed from the database, sent when both are
// done and the pictures that only those messages showed are gone as well. It
// holds numbers only: a topic may be read by others.

// purgeSize is a number of bytes for people.
func purgeSize(bytes int64) string {
	if bytes < 1000 {
		return historyPlural(int(bytes), "byte", "bytes")
	}

	size := float64(bytes)
	unit := ""
	for _, unit = range []string{"kB", "MB", "GB", "TB"} {
		if size /= 1000; size < 999.95 {
			break
		}
	}

	return fmt.Sprintf("%.1f %s", size, unit)
}

// purgeReportFor is how long after its end a run may still be reported.
const purgeReportFor = 48 * time.Hour

// purgeCard is where to look for more.
const purgeCard = "System Console > Plugins > Matty > Database cleanup"

// purgeTrouble is what the system admins are told when something went wrong.
func purgeTrouble(record purgeRecord) string {
	text := "Not everything that was deleted could be removed from the database last night."
	if record.Failed > 0 {
		text += " " + historyPlural(record.Failed, "removal", "removals") + " failed."
	}
	if record.Stopped != "" {
		text += " It stopped because " + record.Stopped + "."
	}

	return text + " It is tried again every night. The card in " + purgeCard + " says why. You are told again only after a night without trouble."
}

// historyRunToCome is whether History cleanup is at work, or may still start
// tonight.
func (p *Plugin) historyRunToCome(now time.Time) bool {
	var running historyRunRecord
	if found, err := p.readHistoryJSON(kvHistoryRunning, &running); err == nil && found && !historyRunStale(running, now) {
		return true
	}

	cfg := p.getConfiguration()
	loc, _ := cfg.historyZone()
	window := historyWindowAt(now, loc, cfg.historyHour())
	if !window.Inside || !cfg.EnableHistoryCleanup || p.historyPaused() {
		return false
	}
	confirmation, err := p.historyConfirmationNow()
	if err != nil || confirmation == nil || window.Day <= historyDayOf(confirmation.At, loc) {
		return false
	}
	claimed, appErr := p.API.KVGet(kvHistoryNight)

	return appErr == nil && string(claimed) < window.Day
}

// reportCleanups sends the notice of the runs that ended since the last one,
// unless tonight's other run is still to come. Of a cluster, one server does.
func (p *Plugin) reportCleanups(ctx context.Context) {
	now := p.purges().now()
	state, err := p.purgeStateNow()
	if err != nil || state.Reported == 0 {
		return
	}

	var purges []purgeRecord
	var cleanups []historyRunRecord
	until := state.Reported
	// A log that cannot be read just now holds up the report. The next look is
	// ten minutes away.
	purged, err := p.purgeRuns()
	if err != nil {
		return
	}
	// Runs of nights long past are ones that were reported, before the clock
	// was wrong for a while.
	due := func(end int64) bool {
		if end <= state.Reported || end > now.UnixMilli() {
			return false
		}
		until = max(until, end)

		return end > now.Add(-purgeReportFor).UnixMilli()
	}
	for _, run := range purged {
		if due(run.End) {
			purges = append(purges, run)
		}
	}
	var cleaned []historyRunRecord
	if _, err := p.readHistoryJSON(kvHistoryRuns, &cleaned); err != nil {
		return
	}
	for _, run := range cleaned {
		if due(run.End) {
			cleanups = append(cleanups, run)
		}
	}
	if until == state.Reported || p.historyRunToCome(now) {
		return
	}

	var pictures keptPicturesDropped
	var picturesErr error
	if len(purges)+len(cleanups) > 0 {
		if pictures, picturesErr = p.dropUnusedPictures(ctx); ctx.Err() != nil {
			return // The plugin is stopping; the next start reports it.
		}
	}

	claimed := false
	if _, err := p.changePurgeState(func(kept *purgeState) {
		if claimed = kept.Reported == state.Reported; claimed {
			kept.Reported = until
		}
	}); err != nil || !claimed || len(purges)+len(cleanups) == 0 {
		return
	}
	p.purges().send(p, cleanupNotice(purges, cleanups, pictures, picturesErr))
}

// cleanupStopped is why a run stopped, and whether the next night goes on with
// it. After a change of the settings that depends on the change, and History
// cleanup waits until the clock is past the night of the run it was set back in.
func cleanupStopped(what, why string) string {
	switch text := what + " stopped because " + why + "."; why {
	case historyStopSettings, historyStopPaused, historyStopClock:
		return text
	case purgeStopCut:
		return text + " The numbers may be too low. The next night carries on."
	default:
		return text + " The next night carries on."
	}
}

// cleanupNotice is the notice of these runs, usually one of either, and of the
// kept pictures that went after them.
func cleanupNotice(purges []purgeRecord, cleanups []historyRunRecord, pictures keptPicturesDropped, picturesErr error) ntfyNotice {
	var gone purgeTally
	deleted, files, bytes := 0, 0, int64(0)
	pinned := 0
	var notes []string
	trouble, whole := false, true

	for _, run := range cleanups {
		deleted += run.Tally.Messages
		files += run.Tally.Files
		bytes += run.Tally.FileBytes
		switch {
		case run.NotStarted != "":
			notes = append(notes, "The nightly delete of old messages did not start.")
		case !run.Finished:
			notes = append(notes, cleanupStopped("The nightly delete of old messages", run.Stopped))
		}
		if len(run.Errors) > 0 {
			notes = append(notes, "The nightly delete of old messages ran into problems.")
		}
		trouble = trouble || run.NotStarted != "" || len(run.Errors) > 0
		whole = whole && run.Finished
	}
	for i, run := range purges {
		gone.add(purgeBatch{Messages: run.Messages, Versions: run.Versions, Records: run.Records, Files: run.Files, Bytes: run.Bytes})
		gone.Leftovers += run.Leftovers
		if i == 0 {
			pinned = run.Pinned
		}
		if !run.Finished {
			notes = append(notes, cleanupStopped("The removal from the database", run.Stopped))
		}
		if run.Failed > 0 {
			notes = append(notes, historyPlural(run.Failed, "removal", "removals")+" from the database failed.")
		} else if run.failing() {
			notes = append(notes, "The removal from the database ran into a problem.")
		}
		trouble = trouble || run.failing()
		whole = whole && run.Finished
	}

	if trouble {
		notes = append(notes, "The cards of History cleanup and Database cleanup in System Console > Plugins > Matty say more.")
	}
	if picturesErr != nil {
		notes = append(notes, "Could not look whether messages still show the kept pictures from other sites, so none was removed. The server log says why.")
		trouble = true
	}

	var lines []string
	if len(cleanups) > 0 {
		lines = append(lines, "- **Old messages deleted:** "+fmt.Sprint(deleted))
	}
	if len(purges) > 0 {
		lines = append(lines, "- **Deleted messages removed from the database:** "+fmt.Sprint(gone.Messages))
		if gone.Versions > 0 {
			lines = append(lines, "- **Older versions of edited messages removed:** "+fmt.Sprint(gone.Versions))
		}
		if gone.Records > 0 {
			lines = append(lines, "- **File records removed:** "+fmt.Sprint(gone.Records))
		}
		if gone.Leftovers > 0 {
			lines = append(lines, "- **Leftovers of removed messages:** "+fmt.Sprint(gone.Leftovers))
		}
	}
	if files += gone.Files; files > 0 {
		lines = append(lines, "- **Files removed from disk:** "+fmt.Sprint(files)+", "+purgeSize(bytes+gone.Bytes)+" freed")
	}
	if pictures.Pictures > 0 {
		lines = append(lines, "- **Kept pictures from other sites removed:** "+fmt.Sprint(pictures.Pictures)+", "+purgeSize(pictures.Bytes)+" freed")
	}
	if pinned > 0 {
		lines = append(lines, "- **Pinned messages left alone:** "+fmt.Sprint(pinned))
	}

	total := deleted + gone.Messages + gone.Versions + gone.Records + gone.Leftovers + files + pictures.Pictures
	notice := ntfyNotice{Kind: ntfyKindCleanup}
	if len(purges) > 0 {
		notice.Section = "purge"
	}
	switch {
	case trouble:
		notice.Title, notice.Priority, notice.Tags = "The message cleanup had problems", 4, []string{"warning"}
	case total == 0 && !whole:
		// Nothing went, but there may have been something to remove: another job
		// at the same hour can hold the tables every night.
		notice.Title, notice.Priority, notice.Tags = "The message cleanup did not finish", 3, []string{"hourglass"}
	case total == 0:
		notice.Title, notice.Priority, notice.Tags = "Message cleanup: all clean", 1, []string{"white_check_mark"}
	default:
		notice.Title, notice.Priority, notice.Tags = "Message cleanup: "+historyPlural(total, "item", "items")+" removed", 2, []string{"wastebasket"}
		if total >= 50 {
			notice.Priority = 3
		}
	}

	notice.Message = strings.Join(lines, "\n")
	if len(notes) > 0 {
		notice.Message += "\n\n" + strings.Join(notes, "\n\n")
	}

	return notice
}
