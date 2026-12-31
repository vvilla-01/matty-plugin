package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
)

// History cleanup's card in the System Console (docs/history.md): what the
// settings in force would do, Count, Confirm, Pause and the run log. Every
// route is for system admins only, token or not, like every other route under
// /api/v1/admin. None of them deletes anything: only the nightly run does.

// The cleanup's refusals, the only words for them.
const (
	historyRefuseAdmin      = "Only a system admin can count, confirm or pause history cleanup."
	historyRefuseOff        = "Switch on Delete old messages and save the page first."
	historyRefuseDatabase   = "The database could not be read just now. Try again."
	historyRefuseCounting   = "A count is already running."
	historyRefuseNoCount    = "Count first, and confirm when the count is done."
	historyRefuseOtherCount = "The count changed since this page showed it. Look at the new count and confirm that."
	historyRefuseOldCount   = "This count is more than a day old. Count again."
	historyRefuseChanged    = "The settings changed since the count. Count again."
)

// historyCountStuck is how long a count may say it is running before another
// may start: one a node stopped in the middle of never finishes.
const historyCountStuck = time.Hour

// historyStatus is the card's view.
type historyStatus struct {
	On              bool   `json:"on"`
	DatabaseProblem string `json:"databaseProblem,omitempty"`

	// FilesLocal is Mattermost's Local file system storage, the only
	// storage files are removed from.
	FilesLocal bool `json:"filesLocal"`

	Values      historyValues `json:"values"`
	LineProblem string        `json:"lineProblem,omitempty"`
	Zone        string        `json:"zone"`
	ZoneKnown   bool          `json:"zoneKnown"`
	Hour        int           `json:"hour"`

	// Count is the last count, and CountMatches whether it was made with
	// the settings in force.
	Count        *historyCount `json:"count,omitempty"`
	CountMatches bool          `json:"countMatches"`

	Confirmation *historyConfirmationView `json:"confirmation,omitempty"`
	Voided       *historyVoided           `json:"voided,omitempty"`

	// NextRun is when the next run starts, in milliseconds, while there is
	// one to come; before now while one may start in the window it is in.
	NextRun int64 `json:"nextRun,omitempty"`

	Paused  bool               `json:"paused"`
	Running *historyRunRecord  `json:"running,omitempty"`
	Runs    []historyRunRecord `json:"runs"`
	Now     int64              `json:"now"`
}

type historyConfirmationView struct {
	historyConfirmation
	ByName string `json:"byName"`
}

// historyStatusRuns is how many runs the card shows; the download has all.
const historyStatusRuns = 10

func (p *Plugin) adminForHistory(w http.ResponseWriter, userID string) bool {
	if !p.isSystemAdmin(userID) {
		writeError(w, http.StatusForbidden, historyRefuseAdmin)
		return false
	}
	w.Header().Set("Cache-Control", "no-store")

	return true
}

func (p *Plugin) handleHistoryStatus(w http.ResponseWriter, r *http.Request, userID string) {
	if !p.adminForHistory(w, userID) {
		return
	}
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed.")
		return
	}

	writeJSON(w, http.StatusOK, p.historyStatusNow())
}

// historyStatusNow is the card's view, read now. A confirmation the settings
// in force widen is voided here as at a run.
func (p *Plugin) historyStatusNow() historyStatus {
	h := p.historyState()
	cfg := p.getConfiguration()
	now := h.now()
	loc, known := cfg.historyZone()

	status := historyStatus{
		On:              cfg.EnableHistoryCleanup,
		DatabaseProblem: p.historyDatabaseProblem(),
		Values:          historyValuesOf(cfg, nil),
		Zone:            loc.String(),
		ZoneKnown:       known,
		Hour:            cfg.historyHour(),
		Paused:          p.historyPaused(),
		Runs:            []historyRunRecord{},
		Now:             now.UnixMilli(),
	}
	_, rootErr := h.root(p)
	status.FilesLocal = rootErr == nil

	if status.DatabaseProblem == "" {
		if store, err := h.store(p); err != nil {
			status.DatabaseProblem = historyRefuseDatabase
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			current, _, problem, err := p.historyCurrent(ctx, store, cfg)
			cancel()
			if err != nil {
				p.API.LogWarn("History cleanup could not read the channel list", "error", err.Error())
				status.DatabaseProblem = historyRefuseDatabase
			} else {
				status.Values, status.LineProblem = current, problem
			}
		}
	}

	var count historyCount
	if found, err := p.readHistoryJSON(kvHistoryCount, &count); err == nil && found {
		status.Count = &count
		status.CountMatches = status.DatabaseProblem == "" && status.LineProblem == "" && sameHistoryValues(count.Values, status.Values)
	}

	confirmation, _ := p.historyConfirmationNow()
	if confirmation != nil && status.DatabaseProblem == "" && status.LineProblem == "" {
		if !cfg.EnableHistoryCleanup {
			if p.voidHistory(historyVoidOff) {
				confirmation = nil
			}
		} else if since, err := p.historySwitchedOnSince(confirmation); err == nil && since {
			// While its void cannot be written, the night's job holds it:
			// the card shows it voided, with no next run.
			if !p.voidSwitchedOn() {
				at, _ := p.historySwitchedOnAt()
				status.Voided = &historyVoided{Reason: historyVoidOff, At: at}
			}
			confirmation = nil
		} else if reasons := historyWidenings(confirmation.Values, status.Values); len(reasons) > 0 {
			if p.voidHistory(joinHistoryReasons(reasons)) {
				confirmation = nil
			}
		}
	}
	if confirmation != nil {
		view := historyConfirmationView{historyConfirmation: *confirmation}
		if user, appErr := p.API.GetUser(confirmation.By); appErr == nil && user != nil {
			view.ByName = user.Username
		}
		status.Confirmation = &view

		var claimed []byte
		claimed, _ = p.API.KVGet(kvHistoryNight)
		if next := historyNextRun(now, loc, cfg.historyHour(), confirmation.At, string(claimed), p.historyRunsFrom(now)); !next.IsZero() {
			status.NextRun = next.UnixMilli()
		}
	} else if status.Voided == nil {
		var voided historyVoided
		if found, err := p.readHistoryJSON(kvHistoryVoided, &voided); err == nil && found {
			status.Voided = &voided
		}
	}

	var running historyRunRecord
	if found, err := p.readHistoryJSON(kvHistoryRunning, &running); err == nil && found && !historyRunStale(running, now) {
		status.Running = &running
	}

	var runs []historyRunRecord
	if found, err := p.readHistoryJSON(kvHistoryRuns, &runs); err == nil && found {
		if len(runs) > historyStatusRuns {
			runs = runs[:historyStatusRuns]
		}
		status.Runs = runs
	}

	return status
}

func joinHistoryReasons(reasons []string) string {
	joined := ""
	for i, reason := range reasons {
		switch {
		case i == 0:
			joined = reason
		case i == len(reasons)-1:
			joined += ", and " + reason
		default:
			joined += ", " + reason
		}
	}

	return joined
}

// historyReady is the cleanup switched on, on PostgreSQL, with the store and
// the settings in force read; or the refusal, already written.
func (p *Plugin) historyReady(w http.ResponseWriter) (historyStore, historyValues, bool) {
	cfg := p.getConfiguration()
	if !cfg.EnableHistoryCleanup {
		writeError(w, http.StatusConflict, historyRefuseOff)
		return nil, historyValues{}, false
	}
	if problem := p.historyDatabaseProblem(); problem != "" {
		writeError(w, http.StatusConflict, problem)
		return nil, historyValues{}, false
	}

	store, err := p.historyState().store(p)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, historyRefuseDatabase)
		return nil, historyValues{}, false
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	current, _, problem, err := p.historyCurrent(ctx, store, cfg)
	if err != nil {
		p.API.LogWarn("History cleanup could not read the channel list", "error", err.Error())
		writeError(w, http.StatusServiceUnavailable, historyRefuseDatabase)
		return nil, historyValues{}, false
	}
	if problem != "" {
		writeError(w, http.StatusConflict, problem)
		return nil, historyValues{}, false
	}

	return store, current, true
}

func (p *Plugin) handleHistoryCount(w http.ResponseWriter, r *http.Request, userID string) {
	if !p.adminForHistory(w, userID) {
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed.")
		return
	}

	h := p.historyState()
	now := h.now()

	var last historyCount
	if found, err := p.readHistoryJSON(kvHistoryCount, &last); err == nil && found &&
		last.State == historyCounting && now.Sub(time.UnixMilli(last.StartedAt)) < historyCountStuck {
		writeError(w, http.StatusConflict, historyRefuseCounting)
		return
	}

	store, values, ok := p.historyReady(w)
	if !ok {
		return
	}

	count := historyCount{State: historyCounting, By: userID, StartedAt: now.UnixMilli(), Values: values}
	if err := p.writeHistoryJSON(kvHistoryCount, count); err != nil {
		writeError(w, http.StatusServiceUnavailable, historyRefuseDatabase)
		return
	}

	started := h.spawn(p, "counting for history cleanup", func(ctx context.Context) {
		pass := &historyPass{
			store:  store,
			values: values,
			rules:  historyRules{Cutoff: now.AddDate(0, 0, -values.Days).UnixMilli(), KeepPinnedThreads: values.KeepPinnedThreads},
			stop: func() string {
				if ctx.Err() != nil {
					return historyStopPlugin
				}

				return ""
			},
		}
		tally, end := pass.run(ctx)
		tally.trimChannels()

		count.EndedAt = h.now().UnixMilli()
		if end.Finished {
			count.State, count.Tally = historyCountDone, &tally
		} else {
			count.State, count.Error = historyCountFailed, end.Stopped
			if len(end.Errors) > 0 {
				p.API.LogWarn("History cleanup's count failed", "error", end.Errors[0])
			}
		}
		if err := p.writeHistoryJSON(kvHistoryCount, count); err != nil {
			p.API.LogWarn("Could not keep history cleanup's count", "error", err.Error())
		}
	})
	if !started {
		count.State, count.Error, count.EndedAt = historyCountFailed, historyStopPlugin, now.UnixMilli()
		_ = p.writeHistoryJSON(kvHistoryCount, count)
	}

	writeJSON(w, http.StatusAccepted, p.historyStatusNow())
}

type historyConfirmRequest struct {
	StartedAt int64 `json:"startedAt"`
}

func (p *Plugin) handleHistoryConfirm(w http.ResponseWriter, r *http.Request, userID string) {
	if !p.adminForHistory(w, userID) {
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed.")
		return
	}

	var request historyConfirmRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, "That request could not be read.")
		return
	}

	_, values, ok := p.historyReady(w)
	if !ok {
		return
	}

	var count historyCount
	found, err := p.readHistoryJSON(kvHistoryCount, &count)
	switch {
	case err != nil:
		writeError(w, http.StatusServiceUnavailable, historyRefuseDatabase)
		return
	case !found || count.State != historyCountDone || count.Tally == nil:
		writeError(w, http.StatusConflict, historyRefuseNoCount)
		return
	case count.StartedAt != request.StartedAt:
		writeError(w, http.StatusConflict, historyRefuseOtherCount)
		return
	}

	// A voided confirmation takes the count it was made from with it: only
	// a count started after the void may be confirmed.
	var voided historyVoided
	found, err = p.readHistoryJSON(kvHistoryVoided, &voided)
	switch {
	case err != nil:
		writeError(w, http.StatusServiceUnavailable, historyRefuseDatabase)
		return
	case found && count.StartedAt <= voided.At:
		writeError(w, http.StatusConflict, historyRefuseNoCount)
		return
	}

	now := p.historyState().now()
	if now.Sub(time.UnixMilli(count.EndedAt)).Abs() > historyCountFresh {
		writeError(w, http.StatusConflict, historyRefuseOldCount)
		return
	}
	if !sameHistoryValues(count.Values, values) {
		writeError(w, http.StatusConflict, historyRefuseChanged)
		return
	}

	confirmation := historyConfirmation{
		Values:   count.Values,
		By:       userID,
		At:       now.UnixMilli(),
		CountAt:  count.StartedAt,
		Messages: count.Tally.Messages,
	}
	if err := p.writeHistoryJSON(kvHistoryConfirm, confirmation); err != nil {
		writeError(w, http.StatusServiceUnavailable, historyRefuseDatabase)
		return
	}
	_ = p.API.KVDelete(kvHistoryVoided)

	p.API.LogInfo("History cleanup was confirmed", "user_id", userID, "days", values.Days, "scope", values.Scope, "messages", confirmation.Messages)
	p.API.LogAuditRec(&model.AuditRecord{
		EventName: "mattyHistoryCleanupConfirm",
		Status:    model.AuditStatusSuccess,
		Actor:     model.AuditEventActor{UserId: userID},
		EventData: model.AuditEventData{
			ObjectType: "post",
			Parameters: map[string]any{
				"days": values.Days, "scope": values.Scope, "channels": len(values.Channels), "dms": values.DMs,
				"keepPinnedThreads": values.KeepPinnedThreads, "files": values.Files, "messages": confirmation.Messages,
			},
		},
		Meta: map[string]any{"plugin": manifestID},
	})

	writeJSON(w, http.StatusOK, p.historyStatusNow())
}

// historyPausedBy is who paused the cleanup, and when.
type historyPausedBy struct {
	By string `json:"by"`
	At int64  `json:"at"`
}

type historyPauseRequest struct {
	Paused bool `json:"paused"`
}

func (p *Plugin) handleHistoryPause(w http.ResponseWriter, r *http.Request, userID string) {
	if !p.adminForHistory(w, userID) {
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed.")
		return
	}

	var request historyPauseRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, "That request could not be read.")
		return
	}

	var appErr *model.AppError
	if request.Paused {
		stamp, _ := json.Marshal(historyPausedBy{By: userID, At: p.historyState().now().UnixMilli()})
		appErr = p.API.KVSet(kvHistoryPaused, stamp)
	} else {
		appErr = p.API.KVDelete(kvHistoryPaused)
	}
	if appErr != nil {
		writeError(w, http.StatusServiceUnavailable, historyRefuseDatabase)
		return
	}

	p.API.LogInfo("History cleanup was paused or resumed", "user_id", userID, "paused", request.Paused)
	writeJSON(w, http.StatusOK, p.historyStatusNow())
}

func (p *Plugin) handleHistoryRuns(w http.ResponseWriter, r *http.Request, userID string) {
	if !p.adminForHistory(w, userID) {
		return
	}
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed.")
		return
	}

	runs := []historyRunRecord{}
	if _, err := p.readHistoryJSON(kvHistoryRuns, &runs); err != nil {
		writeError(w, http.StatusServiceUnavailable, historyRefuseDatabase)
		return
	}
	if runs == nil {
		runs = []historyRunRecord{}
	}

	w.Header().Set("Content-Disposition", `attachment; filename="matty-history-runs.json"`)
	writeJSON(w, http.StatusOK, runs)
}
