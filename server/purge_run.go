package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/pluginapi/cluster"
)

// The nightly run that removes deleted messages from the database for good
// (docs/database-cleanup.md).
//
// A cluster job looks every ten minutes. A run starts in the same two hours of
// the night as History cleanup's, a day after the feature was switched on at
// the earliest, and on one server of a cluster. It goes through the deleted
// replies, then the other deleted messages, then what is left of edited ones
// and of files, 200 rows at a time, oldest deletion first, each batch one
// transaction (purge_store.go). At the end it sweeps up what older removals
// left behind. It stops between two batches at the end of the two hours, when
// the settings change or when the plugin stops, and the next night finds what
// is left.

const (
	purgeJob = "database_cleanup"

	purgeJobEvery = 10 * time.Minute

	// purgeAtOnce is how many rows one transaction removes at most, and
	// purgePace the wait after it, for everybody else's turn.
	purgeAtOnce = 200
	purgePace   = 200 * time.Millisecond

	// purgeMostErrors is how many removals may fail in a row before a run
	// stops, and how many reasons it keeps.
	purgeMostErrors = 20

	purgeKeptRuns = 100

	kvPurgeState = "purge_state"
	kvPurgeRuns  = "purge_runs"
)

const (
	purgeStopErrors   = "too many removals failed in a row"
	purgeStopDatabase = "the database could not be read"

	purgeNotPostgres = "Deleted messages can be removed only from PostgreSQL, and this server's database is %s."
)

// purgeTally is what a run removed.
type purgeTally struct {
	// Messages were marked deleted, Replies of them replies. Versions are
	// older versions of edited messages, and Leftovers rows about messages
	// that had been removed without them.
	Messages  int `json:"messages"`
	Replies   int `json:"replies"`
	Versions  int `json:"versions"`
	Leftovers int `json:"leftovers"`

	// Records are the file records, Files the files taken off the disk and
	// Bytes the space that freed.
	Records int   `json:"records"`
	Files   int   `json:"files"`
	Bytes   int64 `json:"bytes"`
}

func (t *purgeTally) add(b purgeBatch) {
	t.Messages += b.Messages
	t.Replies += b.Replies
	t.Versions += b.Versions
	t.Records += b.Records
	t.Files += b.Files
	t.Bytes += b.Bytes
}

// purgeEnd is how a run ended. Failed is how many messages and file records
// could not be removed, and Errors the first reasons.
type purgeEnd struct {
	Finished bool     `json:"finished"`
	Stopped  string   `json:"stopped,omitempty"`
	Failed   int      `json:"failed,omitempty"`
	Errors   []string `json:"errors,omitempty"`
}

func (e *purgeEnd) note(reason string) {
	if len(e.Errors) < purgeMostErrors {
		e.Errors = append(e.Errors, reason)
	}
}

// failing is whether something went wrong, rather than the night being over.
func (e *purgeEnd) failing() bool {
	return e.Failed > 0 || len(e.Errors) > 0
}

// purgeRecord is one night's run, as the log keeps it.
type purgeRecord struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"`
	Days  int   `json:"days"`

	// FilesToo is whether files were removed as well.
	FilesToo bool `json:"filesToo"`

	purgeTally
	purgeEnd

	// Kept are the deleted messages left alone for a pinned one, Pinned of
	// which are pinned themselves, or for one under review.
	Kept   int `json:"kept"`
	Pinned int `json:"pinned"`
}

// purgePass is one go through everything that may be removed.
type purgePass struct {
	store  purgeStore
	cutoff int64

	// drop takes a file off the disk; nil leaves files and their records.
	drop purgeDrop

	// stop is why to stop now, or "", and pace waits after a batch.
	stop func() string
	pace func()

	tally  purgeTally
	end    purgeEnd
	inARow int
}

func (r *purgePass) run(ctx context.Context) {
	for _, kind := range []purgeKind{purgeReplies, purgeRoots, purgeVersions, purgeFiles} {
		if kind == purgeFiles && r.drop == nil {
			continue
		}
		if !r.through(ctx, kind) {
			return
		}
	}
	for table := range purgeByPost {
		if !r.sweep(ctx, table) {
			return
		}
	}
	r.end.Finished = true
}

// stopped is whether the run is to stop.
func (r *purgePass) stopped() bool {
	if r.end.Stopped == "" {
		r.end.Stopped = r.stop()
	}

	return r.end.Stopped != ""
}

// through goes through the rows of one kind, and is whether the run goes on.
func (r *purgePass) through(ctx context.Context, kind purgeKind) bool {
	after := purgeRow{}
	for !r.stopped() {
		page, err := r.store.page(ctx, kind, r.cutoff, after, purgeAtOnce)
		if err != nil {
			if !r.stopped() {
				r.end.note(err.Error())
				r.end.Stopped = purgeStopDatabase
			}

			return false
		}
		if len(page) > 0 {
			after = page[len(page)-1]
			ids := make([]string, len(page))
			for i, row := range page {
				ids[i] = row.ID
			}
			if !r.remove(ctx, kind, ids) {
				return false
			}
		}
		if len(page) < purgeAtOnce {
			return true
		}
	}

	return false
}

// remove removes a page of rows at once, or one by one when that fails, so that
// one row that cannot go holds up no other. It is whether the run goes on.
func (r *purgePass) remove(ctx context.Context, kind purgeKind, ids []string) bool {
	batch, err := r.store.remove(ctx, kind, r.cutoff, ids, r.drop)
	r.took(batch)
	if err == nil {
		return true
	}
	if r.stopped() {
		return false
	}
	if len(ids) > 1 {
		for _, id := range ids {
			if r.stopped() || !r.remove(ctx, kind, []string{id}) {
				return false
			}
		}

		return true
	}

	r.end.Failed++
	r.end.note(err.Error())
	if r.inARow++; r.inARow >= purgeMostErrors {
		r.end.Stopped = purgeStopErrors
	}

	return r.end.Stopped == ""
}

// took adds what one transaction removed.
func (r *purgePass) took(batch purgeBatch) {
	r.tally.add(batch)
	r.end.Failed += len(batch.Stuck)
	for _, reason := range batch.Stuck {
		r.end.note(reason)
	}
	if batch.Messages+batch.Versions+batch.Records > 0 {
		r.inARow = 0
		r.pace()
	}
}

// sweep removes the rows of one table whose message is gone, and is whether the
// run goes on. A table that will not be read or changed is noted and passed.
func (r *purgePass) sweep(ctx context.Context, table int) bool {
	for !r.stopped() {
		gone, err := r.store.leftovers(ctx, table)
		if err != nil {
			if r.stopped() {
				return false
			}
			r.end.note(err.Error())

			return true
		}
		r.tally.Leftovers += gone
		if gone < purgeLeftoversAtOnce {
			return true
		}
		r.pace()
	}

	return false
}

// purgeReason is an error of the file system without the path, which is long
// and says nothing to anybody.
func purgeReason(err error) string {
	var path *fs.PathError
	if errors.As(err, &path) {
		return path.Err.Error()
	}

	return err.Error()
}

// removePurgedFile removes a stored file under root (removeHistoryFile says
// what it will not remove), and the folders that leaves empty. It is how many
// bytes that freed, and whether the file was there.
func removePurgedFile(root, path string, now time.Time) (int64, bool, error) {
	full, ok := historyFilePath(root, path)
	if !ok {
		return 0, false, errHistoryOutside
	}
	info, missing := os.Lstat(full)
	if err := removeHistoryFile(root, path); err != nil {
		return 0, false, err
	}
	removeEmptyDays(root, path, now)
	if missing != nil {
		return 0, false, nil
	}

	return info.Size(), true, nil
}

// removeEmptyDays removes the folders a file was in, from the inside out, for
// as long as they are empty and only when they are of a day that is over.
// Mattermost keeps an upload under the date it came (20261228/teams/…), so
// nothing new is put into them.
func removeEmptyDays(root, path string, now time.Time) {
	day, _, nested := strings.Cut(filepath.ToSlash(path), "/")
	date, err := time.ParseInLocation("20060102", day, time.UTC)
	if err != nil || !nested || len(day) != len("20060102") || now.Sub(date) < 48*time.Hour {
		return
	}
	for dir := filepath.Dir(filepath.Clean(path)); dir != "." && dir != string(filepath.Separator); dir = filepath.Dir(dir) {
		full, ok := historyFilePath(root, dir)
		if !ok {
			return
		}
		info, err := os.Lstat(full)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		// Remove takes a folder only when it is empty.
		if err != nil || !info.IsDir() || os.Remove(full) != nil {
			return
		}
	}
}

// purgeRuntime is this node's part.
type purgeRuntime struct {
	mu     sync.Mutex
	job    clipsJob
	cancel context.CancelFunc

	// What tests replace.
	schedule func(api cluster.JobPluginAPI, run func()) (clipsJob, error)
	now      func() time.Time
	wait     func(ctx context.Context, d time.Duration) bool
	pause    func(d time.Duration)
	store    func(p *Plugin) (purgeStore, error)
	root     func(p *Plugin) (string, error)
	send     func(p *Plugin, notice ntfyNotice)
}

func (p *Plugin) purges() *purgeRuntime {
	p.purgeOnce.Do(func() {
		p.purgeRuntimeState = &purgeRuntime{
			schedule: func(api cluster.JobPluginAPI, run func()) (clipsJob, error) {
				job, err := cluster.Schedule(api, purgeJob, purgeNextLook, run)
				if err != nil {
					return nil, err
				}

				return job, nil
			},
			now: time.Now,
			wait: func(ctx context.Context, d time.Duration) bool {
				timer := time.NewTimer(d)
				defer timer.Stop()
				select {
				case <-ctx.Done():
					return false
				case <-timer.C:
					return true
				}
			},
			pause: time.Sleep,
			store: func(p *Plugin) (purgeStore, error) { return p.purgeSQLStore() },
			root:  func(p *Plugin) (string, error) { return p.historyFilesRoot() },
			send:  func(p *Plugin, notice ntfyNotice) { p.ntfySend(notice) },
		}
	})

	return p.purgeRuntimeState
}

// purgeNextLook is how long the job waits. A last look further ahead than the
// next one should be was noted by a clock that has been set right since.
func purgeNextLook(now time.Time, metadata cluster.JobMetadata) time.Duration {
	if metadata.LastFinished.Sub(now) > purgeJobEvery {
		return 0
	}

	return cluster.MakeWaitForInterval(purgeJobEvery)(now, metadata)
}

// startPurge schedules the job, from OnActivate, whatever the setting says:
// each look checks it.
func (p *Plugin) startPurge() {
	p.stopPurge()

	r := p.purges()
	ctx, cancel := context.WithCancel(context.Background())
	job, err := r.schedule(p.API, func() { p.safely("removing deleted messages from the database", func() { p.purgeTick(ctx) }) })
	if err != nil {
		cancel()
		p.API.LogWarn("Could not schedule the removal of deleted messages", "error", err.Error())
		return
	}

	r.mu.Lock()
	r.job, r.cancel = job, cancel
	r.mu.Unlock()
}

// stopPurge is OnDeactivate's: a run under way stops after its batch and is
// waited for.
func (p *Plugin) stopPurge() {
	r := p.purges()
	r.mu.Lock()
	job, cancel := r.job, r.cancel
	r.job, r.cancel = nil, nil
	r.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if job != nil {
		_ = job.Close()
	}
}

func (p *Plugin) purgeStateNow() (purgeState, error) {
	var state purgeState
	raw, appErr := p.API.KVGet(kvPurgeState)
	if appErr != nil {
		return state, appErr
	}
	if len(raw) == 0 {
		return state, nil
	}

	return state, json.Unmarshal(raw, &state)
}

func (p *Plugin) changePurgeState(change func(*purgeState)) (purgeState, error) {
	return changeStored(p, kvPurgeState, p.purges().pause, change)
}

// purgeLooked brings the state up to now under the settings in force.
func (p *Plugin) purgeLooked(cfg *configuration) (purgeState, error) {
	now := p.purges().now().UnixMilli()

	return p.changePurgeState(func(state *purgeState) { state.look(purgeSettingsOf(cfg), now) })
}

// purgeConfigured is a save of the settings, so that switching it off and on
// starts the day's wait there and then.
func (p *Plugin) purgeConfigured() {
	if _, err := p.purgeLooked(p.getConfiguration()); err != nil {
		p.API.LogWarn("Could not keep since when deleted messages are removed; the next look tries again", "error", err.Error())
	}
}

// purgeDatabaseProblem is why it cannot work on this database, or "".
func (p *Plugin) purgeDatabaseProblem() string {
	name, postgres := p.databaseName()
	if postgres {
		return ""
	}

	return fmt.Sprintf(purgeNotPostgres, name)
}

// purgeTick is the job's look.
func (p *Plugin) purgeTick(ctx context.Context) {
	cfg := p.getConfiguration()
	state, err := p.purgeLooked(cfg)
	if err != nil {
		p.API.LogWarn("Could not look whether deleted messages are to be removed; it is tried again later", "error", err.Error())
		return
	}
	if cfg.EnableDatabaseCleanup && p.purgeDatabaseProblem() == "" {
		p.purgeNight(ctx, cfg, state)
	}
	p.reportCleanups()
}

// purgeNight is a run, when one may start now.
func (p *Plugin) purgeNight(ctx context.Context, cfg *configuration, state purgeState) {
	r := p.purges()
	start := r.now()
	loc, _ := cfg.historyZone()
	window := purgeNext(&state, start, loc, cfg.historyHour())
	if start.Before(window.Start) {
		return
	}

	store, err := r.store(p)
	if err != nil {
		p.API.LogWarn("Could not open the database to remove deleted messages", "error", err.Error())
		return
	}

	claimed := false
	if _, err := p.changePurgeState(func(now *purgeState) {
		if claimed = now.Since == state.Since && now.RanAt == state.RanAt; claimed {
			now.RanAt, now.Running = start.UnixMilli(), start.UnixMilli()
		}
	}); err != nil || !claimed {
		return
	}

	settings := purgeSettingsOf(cfg)
	pass := &purgePass{
		store:  store,
		cutoff: purgeCutoff(start, settings.Days),
		stop: func() string {
			switch {
			case ctx.Err() != nil:
				return historyStopPlugin
			case !r.now().Before(window.End):
				return historyStopWindow
			case purgeSettingsOf(p.getConfiguration()) != settings:
				return historyStopSettings
			}

			return ""
		},
		pace: func() { r.wait(ctx, purgePace) },
	}
	if root, err := r.root(p); err == nil && settings.Files == historyFilesRemove {
		pass.drop = func(path string) (int64, bool, error) { return removePurgedFile(root, path, start) }
	}
	pass.run(ctx)

	record := purgeRecord{Start: start.UnixMilli(), Days: settings.Days, FilesToo: pass.drop != nil, purgeTally: pass.tally, purgeEnd: pass.end}
	if outlook, err := store.outlook(ctx, pass.cutoff); err == nil {
		record.Kept, record.Pinned = outlook.Kept, outlook.Pinned
	}
	record.End = r.now().UnixMilli()
	p.recordPurge(record)

	if _, err := p.changePurgeState(func(now *purgeState) {
		if now.Running == start.UnixMilli() {
			now.Running = 0
		}
	}); err != nil {
		p.API.LogWarn("Could not note that the removal of deleted messages is over", "error", err.Error())
	}
}

func (p *Plugin) purgeRuns() ([]purgeRecord, error) {
	var runs []purgeRecord
	_, err := p.readHistoryJSON(kvPurgeRuns, &runs)

	return runs, err
}

// recordPurge keeps a run in the log, notes it in the server log and in
// Mattermost's audit log, and tells the system admins when something went
// wrong, once until a run goes well.
func (p *Plugin) recordPurge(record purgeRecord) {
	runs, err := p.purgeRuns()
	if err != nil {
		runs = nil
	}
	again := len(runs) > 0 && runs[0].failing()
	runs = append([]purgeRecord{record}, runs...)
	if len(runs) > purgeKeptRuns {
		runs = runs[:purgeKeptRuns]
	}
	if err := p.writeHistoryJSON(kvPurgeRuns, runs); err != nil {
		p.API.LogWarn("Could not keep the removal of deleted messages in its log", "error", err.Error())
	}

	p.API.LogInfo("Deleted messages were removed from the database",
		"days", record.Days, "messages", record.Messages, "replies", record.Replies, "versions", record.Versions,
		"file_records", record.Records, "files", record.Files, "file_bytes", record.Bytes, "leftovers", record.Leftovers,
		"kept", record.Kept, "kept_pinned", record.Pinned,
		"finished", record.Finished, "stopped", record.Stopped, "failed", record.Failed, "errors", len(record.Errors))
	for _, reason := range record.Errors {
		p.API.LogWarn("Something could not be removed from the database", "reason", reason)
	}

	audit := &model.AuditRecord{
		EventName: "mattyDatabaseCleanup",
		Status:    model.AuditStatusSuccess,
		EventData: model.AuditEventData{
			ObjectType: "post",
			Parameters: map[string]any{"days": record.Days, "files": record.FilesToo},
			ResultState: map[string]any{
				"messages": record.Messages, "replies": record.Replies, "versions": record.Versions,
				"fileRecords": record.Records, "files": record.Files, "leftovers": record.Leftovers,
				"finished": record.Finished, "stopped": record.Stopped, "failed": record.Failed,
			},
		},
		Meta: map[string]any{"plugin": manifestID},
	}
	if record.failing() {
		audit.Status = model.AuditStatusFail
	}
	p.API.LogAuditRec(audit)

	if record.failing() && !again {
		p.tellAdmins(purgeTrouble(record))
	}
}
