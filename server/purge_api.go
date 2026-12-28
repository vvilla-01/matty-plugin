package main

import (
	"context"
	"net/http"
)

// The card of Database cleanup in the System Console
// (docs/database-cleanup.md): what waits with the settings as saved, and what
// the last runs removed. It only reads; the settings above it decide, and the
// nightly run does it.

const (
	purgeRefuseAdmin    = "Only a system admin can see what is removed from the database."
	purgeRefuseDatabase = "The database could not be read just now. Try again."

	// purgeShown is how many runs the card shows.
	purgeShown = 10
)

// purgeStatus is the card's view.
type purgeStatus struct {
	On bool `json:"on"`

	// Problem is why this cannot work here, and Unread why what waits could
	// not be read just now.
	Problem string `json:"problem,omitempty"`
	Unread  string `json:"unread,omitempty"`

	Days int `json:"days"`

	// Files is what History cleanup's Files of deleted messages says, "remove"
	// or "keep", and FilesLocal whether Mattermost's storage is the Local file
	// system, the only one files are removed from. FilesRefused is that it is,
	// but the plugin could not write to it when it last looked, or Mattermost
	// was still using another.
	Files        string `json:"files"`
	FilesLocal   bool   `json:"filesLocal"`
	FilesRefused bool   `json:"filesRefused,omitempty"`

	// NextRun is when the next run may start, or would if it were switched on
	// now. FirstWait is whether it is, or would be, the first after the day's
	// wait. Running is when the run under way started.
	NextRun   int64 `json:"nextRun,omitempty"`
	FirstWait bool  `json:"firstWait"`
	Running   int64 `json:"running,omitempty"`

	// Deleted are all messages marked deleted in the database, and Due the
	// ones that go in the next run. Kept stay: for a pinned message, Pinned of
	// which are pinned themselves, for one under review, or for a reply under
	// them that still stands.
	Deleted int `json:"deleted"`
	Due     int `json:"due"`
	Kept    int `json:"kept"`
	Pinned  int `json:"pinned"`

	Runs []purgeRecord `json:"runs"`
	Now  int64         `json:"now"`
}

// handlePurge answers GET /api/v1/admin/purge, for system admins, token or
// not, like every other route under /api/v1/admin.
func (p *Plugin) handlePurge(w http.ResponseWriter, r *http.Request, userID string) {
	if !p.isSystemAdmin(userID) {
		writeError(w, http.StatusForbidden, purgeRefuseAdmin)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed.")
		return
	}

	writeJSON(w, http.StatusOK, p.purgeStatusNow(r.Context()))
}

func (p *Plugin) purgeStatusNow(ctx context.Context) purgeStatus {
	r := p.purges()
	cfg := p.getConfiguration()
	now := r.now()
	settings := purgeSettingsOf(cfg)

	_, rootErr := r.root(p)
	status := purgeStatus{
		On:         settings.On,
		Problem:    p.purgeDatabaseProblem(),
		Days:       settings.Days,
		Files:      settings.Files,
		FilesLocal: rootErr == nil,
		Runs:       []purgeRecord{},
		Now:        now.UnixMilli(),
	}
	if runs, err := p.purgeRuns(); err == nil && len(runs) > 0 {
		status.Runs = runs[:min(len(runs), purgeShown)]
	}
	if status.Problem != "" {
		return status
	}

	// The state as the next look will find it, or as it would be if it were
	// switched on now.
	state, err := p.purgeStateNow()
	if err != nil {
		p.API.LogWarn("Could not read since when deleted messages are removed", "error", err.Error())
		status.Unread = purgeRefuseDatabase
		return status
	}
	sight, err := p.purgeSightNow(cfg, true)
	if err != nil {
		p.API.LogWarn("Could not read since when deleted messages are removed", "error", err.Error())
		status.Unread = purgeRefuseDatabase
		return status
	}
	if run := state.Run; run != nil && now.UnixMilli()-run.Start < historyWindowLength.Milliseconds() {
		status.Running = run.Start
	}
	status.FilesRefused = sight.Files == purgeFilesRefused
	sight.On = true
	state.look(sight, now.UnixMilli())
	loc, _ := cfg.historyZone()
	next := purgeNext(&state, now.Add(r.holds()), loc, cfg.historyHour()).Start
	status.NextRun, status.FirstWait = next.UnixMilli(), state.starts() > now.UnixMilli()

	store, err := r.store(p)
	var outlook purgeOutlook
	if err == nil {
		outlook, err = store.outlook(ctx, purgeCutoff(next, settings.Days))
	}
	if err != nil {
		p.API.LogWarn("Could not read which deleted messages wait to be removed", "error", err.Error())
		status.Unread = purgeRefuseDatabase
		return status
	}
	status.Deleted, status.Due, status.Kept, status.Pinned = outlook.Deleted, outlook.Due, outlook.Kept, outlook.Pinned

	return status
}
