package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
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
// replies, then the other deleted messages, then what is left of edited ones,
// 200 rows at a time, oldest deletion first, each batch whole or not at all
// (purge_store.go). Then come the files of all that is gone, and at the end what
// older removals left behind. It stops at the end of the two hours, when the
// settings change or when the plugin stops, and the next night finds what is
// left.

const (
	purgeJob = "database_cleanup"

	purgeJobEvery = 10 * time.Minute

	// purgeAtOnce is how many rows one step removes at most, and
	// purgePace the wait after it, for everybody else's turn.
	purgeAtOnce = 200
	purgePace   = 200 * time.Millisecond

	// purgeBusyPace is the wait after a step that found somebody else at work on
	// the same rows, or on the whole table.
	purgeBusyPace = 5 * time.Second

	// purgeMostErrors is how many removals from the database may fail in a row
	// before a run stops, and how many reasons it keeps. Files that will not
	// go stop none: the messages without files are still worth the night.
	purgeMostErrors = 20

	// purgeNoteEvery is how often a run says how far it has come, for the case
	// that it is cut off.
	purgeNoteEvery = 10 * time.Second

	// purgeStopWait is how long the plugin's end waits for the step under way.
	// Mattermost gives all of that end ten seconds.
	purgeStopWait = 4 * time.Second

	// purgeLastStep is how long the last step of a run that is to stop may
	// take: the records of the files that are off the disk go.
	purgeLastStep = 2 * time.Second

	// purgeLookEvery is after how many files a run looks again whether it is
	// to stop. The plugin's end stops it before the next one.
	purgeLookEvery = 20

	purgeKeptRuns = 100

	kvPurgeState = "purge_state"
	kvPurgeRuns  = "purge_runs"
)

const (
	purgeStopErrors   = "too many removals failed in a row"
	purgeStopBusy     = "something else was at work on the same tables for too long"
	purgeStopDatabase = historyStopDatabase
	purgeStopStorage  = "the file storage directory is not the same any more"
	purgeStopClock    = "the server's clock was set back"
	purgeStopCut      = "the server or the plugin was stopped in the middle of it"

	purgeStorageRefuses = "Files could not be removed, because the plugin cannot write to the file storage directory, or Mattermost uses another one until it is restarted."

	// purgeMark is the file in the plugin's own directory of the file storage
	// that says which storage it is (purgeStorage).
	purgeMark = "database-cleanup-storage"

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

	// stop is why to stop now, or "", pace waits after a batch, and noted
	// hears how far the run has come.
	stop  func() string
	pace  func(time.Duration)
	noted func(purgeTally)

	tally  purgeTally
	end    purgeEnd
	inARow int
}

func (r *purgePass) run(ctx context.Context) {
	// The files come after the messages, those of the ones just removed among
	// them, and so do the versions.
	for _, kind := range []purgeKind{purgeReplies, purgeRoots, purgeFiles, purgeVersions} {
		do := r.remove
		if kind == purgeFiles {
			if do = r.dropFiles; r.drop == nil {
				continue
			}
		}
		if !r.through(ctx, kind, do) {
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
		if r.end.Stopped = r.stop(); r.end.Stopped == purgeStopStorage {
			r.end.note("The run stopped because " + purgeStopStorage + ".")
		}
	}

	return r.end.Stopped != ""
}

// through hands the rows of one kind to do, a page at a time, and is whether
// the run goes on.
func (r *purgePass) through(ctx context.Context, kind purgeKind, do func(ctx context.Context, kind purgeKind, ids []string) bool) bool {
	after := purgeRow{}
	for !r.stopped() {
		page, err := r.store.page(ctx, kind, r.before(kind), after, purgeAtOnce)
		if purgeBusy(err) && !r.stopped() {
			r.failed(0, err)
			continue
		}
		if err != nil {
			return r.unread(err)
		}
		if len(page) > 0 {
			after = page[len(page)-1]
			ids := make([]string, len(page))
			for i, row := range page {
				ids[i] = row.ID
			}
			tally, failed := r.tally, r.end.Failed
			if !do(ctx, kind, ids) {
				return false
			}
			if r.tally != tally || r.end.Failed != failed {
				r.pace(purgePace)
			}
		}
		if len(page) < purgeAtOnce {
			return true
		}
	}

	return false
}

// before is the time before which rows of a kind must have been deleted.
func (r *purgePass) before(kind purgeKind) int64 {
	if kind == purgeVersions {
		return purgeAnyTime
	}

	return r.cutoff
}

// unread is the end of a run that the database gives no answer.
func (r *purgePass) unread(err error) bool {
	if !r.stopped() {
		r.end.note(err.Error())
		r.end.Stopped = purgeStopDatabase
	}

	return false
}

// remove removes a page of messages at once, or one by one when that fails, so
// that one that cannot go holds up no other. It is whether the run goes on.
func (r *purgePass) remove(ctx context.Context, kind purgeKind, ids []string) bool {
	batch, err := r.store.remove(ctx, kind, r.before(kind), ids)
	if len(ids) > 1 && purgeBusy(err) && !r.stopped() {
		r.pace(purgeBusyPace)
		batch, err = r.store.remove(ctx, kind, r.before(kind), ids)
	}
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

	r.failed(1, err)

	return r.end.Stopped == ""
}

// failed notes that the database would not remove so many rows. What somebody
// else is at work on is no failure: it is left for another night, and the run
// waits a little, as a whole table may be locked just now.
func (r *purgePass) failed(rows int, err error) {
	r.inARow++
	stop := r.inARow >= purgeMostErrors
	if purgeBusy(err) {
		if stop {
			r.end.Stopped = purgeStopBusy
		} else {
			r.pace(purgeBusyPace)
		}

		return
	}

	r.end.Failed += rows
	r.end.note(err.Error())
	if stop {
		r.end.Stopped = purgeStopErrors
	}
}

// dropFiles takes the files of a page of records off the disk, and then the
// records out of the database. A record with a file that will not go stays, or
// nothing would know of that file any more. So does, for another night, one
// whose file is gone when the plugin ends in between: a file that is not there
// counts as gone, as long as the storage is the one it was. It is whether the
// run goes on.
func (r *purgePass) dropFiles(ctx context.Context, _ purgeKind, ids []string) bool {
	files, err := r.store.filesOf(ctx, r.cutoff, ids)
	if purgeBusy(err) && !r.stopped() {
		r.failed(0, err)
		return r.end.Stopped == ""
	}
	if err != nil {
		return r.unread(err)
	}

	var batch purgeBatch
	// Of the records in done, the files are gone, and of those in seen, they were
	// there until now.
	var done, seen []string
	type fate struct {
		there bool
		err   error
	}
	tried := map[string]fate{}
	for i, f := range files {
		if ctx.Err() != nil || (i%purgeLookEvery == 0 && r.stopped()) {
			break
		}
		gone, there := true, true
		for j, path := range f.paths() {
			// A file goes once, however many records name it.
			file, before := tried[path]
			if !before {
				var freed int64
				freed, file.there, file.err = r.drop(path)
				tried[path] = file
				batch.Bytes += freed
				if file.there && j == 0 && f.Path != "" {
					batch.Files++
				}
			}
			there = there && file.there
			if file.err != nil {
				gone = false
				r.end.Failed++
				r.end.note(fmt.Sprintf("The file %s could not be removed: %s", f.ID, purgeReason(file.err)))
				break
			}
		}
		if gone {
			done = append(done, f.ID)
		}
		if gone && there {
			seen = append(seen, f.ID)
		}
	}
	// The disk may have gone away since the last look.
	if r.stopped() && r.end.Stopped == purgeStopStorage {
		done = seen
	}

	last, cancel := context.WithTimeout(context.WithoutCancel(ctx), purgeLastStep)
	defer cancel()
	if ctx.Err() == nil {
		last = ctx
	}
	batch.Records, err = r.store.forget(last, r.cutoff, done)
	r.took(batch)
	if err != nil && !r.stopped() {
		r.failed(len(done), err)
	}

	return !r.stopped()
}

// took adds what one step removed.
func (r *purgePass) took(batch purgeBatch) {
	r.tally.add(batch)
	if batch.Messages+batch.Versions+batch.Records > 0 {
		r.inARow = 0
	}
	if r.noted != nil {
		r.noted(r.tally)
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
			if !purgeBusy(err) {
				r.end.note(err.Error())
			}

			return true
		}
		r.tally.Leftovers += gone
		if gone > 0 && r.noted != nil {
			r.noted(r.tally)
		}
		if gone < purgeLeftoversAtOnce {
			return true
		}
		r.pace(purgePace)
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

// purgeFolder is the folder a stored file under root is in, with every link on
// the way followed, or "" when it is not there. A link that leads out of root
// is an error, and so is one that leads nowhere: what it leads to may be a disk
// that is not there just now, and then the file is not gone.
func purgeFolder(root, path string) (string, error) {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}

	folder := realRoot
	for _, part := range strings.Split(filepath.ToSlash(filepath.Dir(filepath.Clean(path))), "/") {
		if part == "." {
			continue
		}
		next := filepath.Join(folder, part)
		info, err := os.Lstat(next)
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		if err == nil && info.Mode()&fs.ModeSymlink != 0 {
			if next, err = filepath.EvalSymlinks(next); err == nil {
				info, err = os.Stat(next)
			}
		}
		if err != nil {
			return "", err
		}
		if _, inside := historyFilePath(realRoot, mustRel(realRoot, next)); !inside || !info.IsDir() {
			return "", errHistoryOutside
		}
		folder = next
	}

	return folder, nil
}

// removePurgedFile removes a stored file under root, a plain file only, never a
// link or a folder, and the folders that leaves empty. It is how many bytes
// that freed, and whether the file was there: one already gone is no error.
func removePurgedFile(root, path string, now time.Time) (int64, bool, error) {
	if _, ok := historyFilePath(root, path); !ok {
		return 0, false, errHistoryOutside
	}
	folder, err := purgeFolder(root, path)
	if err != nil {
		return 0, false, err
	}

	size, there := int64(0), false
	if folder != "" {
		full := filepath.Join(folder, filepath.Base(filepath.Clean(path)))
		info, err := os.Lstat(full)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return 0, false, err
		case !info.Mode().IsRegular():
			return 0, false, errHistoryOutside
		default:
			if err := os.Remove(full); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return 0, false, err
			}
			size, there = info.Size(), true
		}
	}
	removeEmptyDays(root, path, now)

	return size, there, nil
}

// removeEmptyDays removes the folders a file was in, from the inside out, for
// as long as they are empty, only when they are of a day that is over, and
// never through a link. Mattermost keeps an upload under the date it came
// (20261228/teams/…). Only an import of old messages puts something new into
// one of those later: should it do so in the very moment between making a
// folder and filling it, it says that this file could not be imported.
func removeEmptyDays(root, path string, now time.Time) {
	day, _, nested := strings.Cut(filepath.ToSlash(path), "/")
	date, err := time.ParseInLocation("20060102", day, time.UTC)
	if err != nil || !nested || len(day) != len("20060102") || now.Sub(date) < 48*time.Hour {
		return
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return
	}
	for dir := filepath.Dir(filepath.Clean(path)); dir != "." && dir != string(filepath.Separator); dir = filepath.Dir(dir) {
		full, ok := historyFilePath(realRoot, dir)
		if !ok {
			return
		}
		real, err := filepath.EvalSymlinks(full)
		if errors.Is(err, fs.ErrNotExist) {
			if _, err := os.Lstat(full); errors.Is(err, fs.ErrNotExist) {
				continue
			}

			return
		}
		// Remove takes a folder only when it is empty.
		if err != nil || real != full || os.Remove(full) != nil {
			return
		}
	}
}

// purgeMarked is the mark in the file storage, or "" when there is none that
// can be read.
func purgeMarked(root string) string {
	raw, err := os.ReadFile(filepath.Join(root, manifestID, purgeMark))
	if err != nil {
		return ""
	}

	return strings.TrimSpace(string(raw))
}

// purgeStorage is the mark of the file storage, and whether it has only just
// been put there, or an error when that cannot be written to.
//
// A file that is not where its record says is taken for gone, and its record
// goes. That holds only in the storage Mattermost has been using. When the disk
// is not mounted, or an admin has just saved another directory, every file
// looks gone, and once the disk is back nothing would know of them any more. So
// the storage is marked, and one without the mark in the state counts as new:
// it is given one, and the first day's wait starts again. After each run the
// mark is another one (renewPurgeMark), so that an old copy of the storage,
// such as what lies under the mount point since the move to a new disk, does
// not have it.
func purgeStorage(root, known string) (mark string, moved bool, err error) {
	if mark = purgeMarked(root); mark != "" && mark == known {
		return mark, false, nil
	}

	// A directory that is not there at all is not made.
	if _, err = os.Stat(root); err != nil {
		return "", false, err
	}
	if err = os.MkdirAll(filepath.Join(root, manifestID), 0o750); err != nil {
		return "", false, err
	}
	mark = model.NewId()
	if err = markPurgeStorage(root, mark); err != nil {
		return "", false, err
	}

	return mark, true, nil
}

// markPurgeStorage puts a mark there. Where that fails, the one before stays.
func markPurgeStorage(root, mark string) error {
	file := filepath.Join(root, manifestID, purgeMark)
	err := os.WriteFile(file+".new", []byte(mark+"\n"), 0o600)
	if err == nil {
		err = os.Rename(file+".new", file)
	}
	if err != nil {
		_ = os.Remove(file + ".new")
	}

	return err
}

// renewPurgeMark gives the file storage and the state another mark, if both
// still have this one. The state comes first, as the store is the likelier to
// fail. Should only one of the two get it, a day's wait is all that comes of it.
func (p *Plugin) renewPurgeMark(root, known string) {
	if known == "" || purgeMarked(root) != known {
		return
	}
	mark := model.NewId()
	state, err := p.changePurgeState(func(state *purgeState) {
		if state.Storage == known {
			state.Storage = mark
		}
	})
	if err != nil || state.Storage != mark {
		return
	}
	if err := markPurgeStorage(root, mark); err != nil {
		_, _ = p.changePurgeState(func(state *purgeState) {
			if state.Storage == mark {
				state.Storage = known
			}
		})
	}
}

var errPurgeElsewhere = errors.New("Mattermost does not use that directory until it is restarted")

// purgeRuntime is this node's part.
type purgeRuntime struct {
	mu     sync.Mutex
	job    clipsJob
	cancel context.CancelFunc

	// started is when the plugin did, and switchedOn when a save switched the
	// feature on that the state may not know of yet.
	started    time.Time
	switchedOn int64

	// waits is whether a look of this server began the wait, and waitsFrom
	// when, by elapsed.
	waits     bool
	waitsFrom time.Duration

	// over is a run that is over but could not be put into the log yet.
	over *purgeRecord

	// What tests replace.
	schedule func(api cluster.JobPluginAPI, run func()) (clipsJob, error)
	now      func() time.Time
	up       func() time.Duration
	elapsed  func() time.Duration
	wait     func(ctx context.Context, d time.Duration) bool
	stopWait time.Duration
	pause    func(d time.Duration)
	store    func(p *Plugin) (purgeStore, error)
	root     func(p *Plugin) (string, error)
	marked   func(p *Plugin) (string, error)
	send     func(p *Plugin, notice ntfyNotice)
}

func (p *Plugin) purges() *purgeRuntime {
	p.purgeOnce.Do(func() {
		r := &purgeRuntime{
			stopWait: purgeStopWait,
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
			marked: func(p *Plugin) (string, error) {
				raw, appErr := p.API.ReadFile(manifestID + "/" + purgeMark)
				if appErr != nil {
					return "", appErr
				}

				return strings.TrimSpace(string(raw)), nil
			},
			send: func(p *Plugin, notice ntfyNotice) { p.ntfySend(notice) },
		}
		// Both by a clock that nobody sets.
		r.up = func() time.Duration {
			r.mu.Lock()
			defer r.mu.Unlock()

			return time.Since(r.started)
		}
		first := time.Now()
		r.elapsed = func() time.Duration { return time.Since(first) }
		p.purgeRuntimeState = r
	})

	return p.purgeRuntimeState
}

// holds is how long no run may start for, whatever the server's clock says: for a
// while after the plugin's start, and for all of the wait when it began here,
// because the clock may have been wrong just then.
func (r *purgeRuntime) holds() time.Duration {
	hold := purgeSettle - r.up()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.waits {
		hold = max(hold, r.waitsFrom+purgeWait-r.elapsed())
	}

	return max(0, hold)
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
	r.mu.Lock()
	r.started = time.Now()
	r.mu.Unlock()
	ctx, cancel := context.WithCancel(duringJob(context.Background()))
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

// stopPurge is OnDeactivate's: a run under way stops, with the database asked to
// break off the step it is at (lentDB.do), and is waited for, but not for
// long. There is more to end than this, the job may be waiting for another
// server's run, and a disk may hang. One that is cut off all the same leaves
// nothing half removed.
func (p *Plugin) stopPurge() {
	r := p.purges()
	r.mu.Lock()
	job, cancel := r.job, r.cancel
	r.job, r.cancel = nil, nil
	r.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if job != nil && !closeInTime(job, r.stopWait) {
		p.API.LogInfo("Not waiting any longer for the removal of deleted messages to stop")
	}
}

// closeInTime closes a job of the cluster and waits at most so long for it: a
// job that waits for another server's run cannot be told to stop waiting. It
// is whether the job was over by then.
func closeInTime(job clipsJob, wait time.Duration) bool {
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = job.Close()
	}()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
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

// purgeSwitchedOn is a save, before purgeConfigured: one that switches the
// feature on notes when here and now, so that no run starts too soon should the
// state not hear of the switch, or never have heard that it was off.
func (p *Plugin) purgeSwitchedOn(previous, cfg *configuration) {
	if previous == nil || previous.EnableDatabaseCleanup || !cfg.EnableDatabaseCleanup {
		return
	}

	r := p.purges()
	r.mu.Lock()
	r.switchedOn = r.now().UnixMilli()
	r.mu.Unlock()
}

// purgeSightNow is what a look has to go by. Unless it is only to say what a
// look would find, it marks the file storage.
func (p *Plugin) purgeSightNow(cfg *configuration, only bool) (purgeSight, error) {
	r := p.purges()
	r.mu.Lock()
	sight := purgeSight{purgeSettings: purgeSettingsOf(cfg), SwitchedOn: r.switchedOn}
	r.mu.Unlock()
	if !sight.On || sight.Files != historyFilesRemove {
		return sight, nil
	}
	root, err := r.root(p)
	if err != nil {
		sight.Files = historyFilesKeep
		return sight, nil
	}
	state, err := p.purgeStateNow()
	if err != nil {
		return sight, err
	}
	if only {
		if sight.Moved = purgeMarked(root) != state.Storage; state.Files == purgeFilesRefused {
			sight.Files, sight.Moved = purgeFilesRefused, false
		}

		return sight, nil
	}

	sight.Storage, sight.Moved, err = purgeStorage(root, state.Storage)
	if err == nil {
		// The settings may name another directory than the one in use:
		// Mattermost goes by them when it starts.
		mark, unread := r.marked(p)
		if err = unread; err == nil && mark != sight.Storage {
			err = errPurgeElsewhere
		}
	}
	switch {
	case err != nil:
		sight.Files, sight.Storage, sight.Moved = purgeFilesRefused, "", false
		if state.Files != purgeFilesRefused {
			p.API.LogWarn("The files of deleted messages stay for now: the file storage directory in the settings cannot be written to, or is not the one Mattermost uses", "error", err.Error())
		}
	case sight.Moved && state.Storage != "":
		p.API.LogInfo("The file storage directory is not the one that files of deleted messages were last removed from, so nothing is removed for a day", "directory", root)
	}

	return sight, nil
}

// purgeLooked brings the state up to now under the settings in force.
func (p *Plugin) purgeLooked(cfg *configuration) (purgeState, error) {
	r := p.purges()
	sight, err := p.purgeSightNow(cfg, false)
	if err != nil {
		return purgeState{}, err
	}
	now := r.now().UnixMilli()
	began := false
	state, err := p.changePurgeState(func(state *purgeState) {
		since := state.Since
		state.look(sight, now)
		began = state.Since != since
	})
	if err == nil && sight.On {
		elapsed := r.elapsed()
		r.mu.Lock()
		if r.switchedOn == sight.SwitchedOn {
			r.switchedOn = 0
		}
		if began {
			r.waits, r.waitsFrom = true, elapsed
		}
		r.mu.Unlock()
	}

	return state, err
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
	if state.Run != nil {
		r := p.purges()
		record := *state.Run
		record.End, record.Stopped = r.now().UnixMilli(), purgeStopCut
		r.mu.Lock()
		if r.over != nil && r.over.Start == record.Start {
			record = *r.over
		}
		r.mu.Unlock()
		p.purgeOver(record)
	}
	if cfg.EnableDatabaseCleanup && p.purgeDatabaseProblem() == "" {
		p.purgeNight(ctx, cfg, state)
	}
	p.reportCleanups(ctx)
}

// purgeNight is a run, when one may start now.
func (p *Plugin) purgeNight(ctx context.Context, cfg *configuration, state purgeState) {
	r := p.purges()
	start := r.now()
	loc, _ := cfg.historyZone()
	window := purgeNext(&state, start, loc, cfg.historyHour())
	if start.Before(window.Start) || r.holds() > 0 {
		return
	}

	store, err := r.store(p)
	if err != nil {
		p.API.LogWarn("Could not open the database to remove deleted messages", "error", err.Error())
		return
	}

	settings := purgeSettingsOf(cfg)
	pass := &purgePass{
		store:  store,
		cutoff: purgeCutoff(start, settings.Days),
		pace:   func(d time.Duration) { r.wait(ctx, d) },
	}
	root, rootErr := r.root(p)
	switch {
	case state.Files == purgeFilesRefused:
		pass.end.note(purgeStorageRefuses)
	case state.Files == historyFilesRemove && rootErr == nil:
		pass.drop = func(path string) (int64, bool, error) { return removePurgedFile(root, path, start) }
	}
	pass.stop = func() string {
		switch {
		// First, because the files that a run found gone were not (dropFiles).
		case pass.drop != nil && purgeMarked(root) != state.Storage:
			return purgeStopStorage
		case ctx.Err() != nil:
			return historyStopPlugin
		case !r.now().Before(window.End):
			return historyStopWindow
		// In milliseconds, as the server's clock has it: compared as they are,
		// two times go by the clock that nobody sets.
		case r.now().UnixMilli() < start.Add(-time.Minute).UnixMilli():
			return purgeStopClock
		case purgeSettingsOf(p.getConfiguration()) != settings || p.purgeSwitched(state.Since):
			return historyStopSettings
		}

		return ""
	}

	record := purgeRecord{Start: start.UnixMilli(), Days: settings.Days, FilesToo: pass.drop != nil}
	claimed := false
	if _, err := p.changePurgeState(func(now *purgeState) {
		if claimed = now.Since == state.Since && now.RanAt == state.RanAt; claimed {
			now.RanAt, now.Run = record.Start, &record
		}
	}); err != nil || !claimed {
		return
	}
	last := start
	pass.noted = func(tally purgeTally) {
		if now := r.now(); now.Sub(last) >= purgeNoteEvery {
			last = now
			_, _ = p.changePurgeState(func(state *purgeState) {
				if state.Run != nil && state.Run.Start == record.Start {
					state.Run.purgeTally = tally
				}
			})
		}
	}
	pass.run(ctx)

	record.purgeTally, record.purgeEnd = pass.tally, pass.end
	if outlook, err := store.outlook(ctx, pass.cutoff); err == nil {
		record.Kept, record.Pinned = outlook.Kept, outlook.Pinned
	}
	record.End = r.now().UnixMilli()
	p.purgeOver(record)
	if pass.drop != nil {
		p.renewPurgeMark(root, state.Storage)
	}
}

// purgeSwitched is whether the feature has been switched off and on again, or
// changed to remove more, since a run began under a state of that time.
func (p *Plugin) purgeSwitched(since int64) bool {
	r := p.purges()
	r.mu.Lock()
	on := r.switchedOn != 0
	r.mu.Unlock()
	if on {
		return true
	}
	state, err := p.purgeStateNow()

	return err == nil && state.Since != since
}

// purgeOver is the end of a run. When it cannot be kept, as when the database is
// away, which is also the likeliest end of a run, the next look tries again.
func (p *Plugin) purgeOver(record purgeRecord) {
	r := p.purges()
	err := p.recordPurge(record)
	if err == nil {
		_, err = p.changePurgeState(func(state *purgeState) {
			if state.Run != nil && state.Run.Start == record.Start {
				state.Run = nil
			}
		})
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.over = nil
	if err != nil {
		r.over = &record
		p.API.LogWarn("Could not keep how the removal of deleted messages ended; the next look tries again", "error", err.Error())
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
func (p *Plugin) recordPurge(record purgeRecord) error {
	known, again := false, false
	if _, err := changeStored(p, kvPurgeRuns, p.purges().pause, func(runs *[]purgeRecord) {
		at := slices.IndexFunc(*runs, func(run purgeRecord) bool { return run.Start == record.Start })
		// The end of a run that could not be noted in the state looks like one
		// that was cut off. And one that another server took for cut off, when
		// this one had lost its hold on the job, may have gone on to its end.
		known = at >= 0 && (record.Stopped == purgeStopCut || (*runs)[at].Stopped != purgeStopCut)
		if known {
			return
		}
		if at >= 0 {
			(*runs)[at] = record
		} else {
			at, *runs = 0, append([]purgeRecord{record}, *runs...)
			*runs = (*runs)[:min(len(*runs), purgeKeptRuns)]
		}
		again = at+1 < len(*runs) && (*runs)[at+1].failing()
	}); err != nil {
		return err
	}
	if known {
		return nil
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

	return nil
}
