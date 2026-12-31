package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/pluginapi/cluster"
)

// The nightly run, and the count an admin confirms (docs/history.md).
//
// A cluster job looks every ten minutes. A run starts only when all of these
// hold: the cleanup is on, a count has been confirmed and nothing since
// widens what goes, it is not paused, the database is PostgreSQL, it is
// inside the night's two hours from the hour in the zone, the night is after
// the day of the confirmation, every listed line still names the channel it
// named at the confirmation, neither the server's clock nor the night is
// earlier than at the last run (historyClockBehind; a night is earlier when
// the clock was set back, and also when the hour or zone changed), the plugin
// has been running for a while (historySettle), the job's looks have come
// without a long gap for a day (historyLooks), somebody other than the
// plugin's bot has posted since the cutoff, and this node wins the night with
// a compare-and-set (as the birthdays do), so one node runs it.
//
// The run goes through the channels in the order of their ids, and through
// each channel's old posts oldest first, 200 at a time; it re-reads each post
// on the master right before deleting it (historyRecheckPasses), deletes it
// with the plugin API's DeletePost, removes its files from disk when the
// settings say so, and waits a fifth of a second. It stops at the end of the
// two hours, when the clock is set back to before them, when paused, when the
// settings it started with change or the confirmation it started with is gone
// or replaced, or when the plugin stops, and keeps where it was in the store,
// so the next night carries on from there.

const (
	historyJob = "history_cleanup"

	historyJobEvery = 10 * time.Minute

	// historyPageSize is how many posts are read at a time.
	historyPageSize = 200

	// historyPace is the wait after each delete: at most 5 a second.
	historyPace = 200 * time.Millisecond

	// historyMostErrors is how many deletes may fail in one run before it
	// stops, and how many of their reasons are kept.
	historyMostErrors = 20

	// historySetBack is how far before its two hours the clock may read
	// while a run goes on: a clock is put right by a little now and again.
	historySetBack = time.Minute

	// historySettle is how long after its start a plugin starts no run: a
	// server that has just started may have its clock ahead.
	historySettle = 15 * time.Minute

	// historyKeptRuns is how many runs the audit keeps.
	historyKeptRuns = 100

	// historyMostChannels is how many channels a run's record names.
	historyMostChannels = 50

	// historyCountFresh is how old a count may be and still be confirmed, and
	// how far ahead: one from further ahead was made before the clock was put
	// right.
	historyCountFresh = 24 * time.Hour

	kvHistoryConfirm = "history_confirm"
	kvHistoryCount   = "history_count"
	kvHistoryPaused  = "history_paused"
	kvHistoryCursor  = "history_cursor"
	kvHistoryNight   = "history_night"
	kvHistoryRuns    = "history_runs"
	kvHistoryRunning = "history_running"
	kvHistoryVoided  = "history_voided"
	kvHistoryLooks   = "history_looks"

	// kvHistoryClock is the last word on the server's clock that was
	// recorded, so that it is recorded once.
	kvHistoryClock = "history_clock"

	// kvHistoryOn is when Delete old messages was switched on, kept while a
	// confirmation from before it could not be voided.
	kvHistoryOn = "history_on"
)

// Why a run stopped, as the card, the log and the admin's message finish
// "It stopped because …".
const (
	historyStopWindow   = "the two hours were up"
	historyStopPaused   = "it was paused"
	historyStopPlugin   = "the plugin stopped"
	historyStopErrors   = "too many deletes failed"
	historyStopDatabase = "the database could not be read"
	historyStopSettings = "the settings changed"
	historyStopClock    = "the server's clock was set back to before the run"
)

// Why a run does not start when the server's clock looks wrong, or when the
// hour or zone puts this night before one that already had its run.
const (
	historyClockBehindNight = "The night of %s already had its run, and this night is earlier: the server's clock, or the cleanup's hour or zone, changed. No run starts until that night is over."
	historyClockBehindRun   = "The server's clock reads earlier than the start of the last run, on the night of %s. No run starts until the clock is past it. Check the server's clock."
	historyClockGap         = "The server or the plugin was off for more than a day, or the server's clock was changed by as much. No run starts until a day later. Check the server's clock."
	historyClockAhead       = "Nobody has posted for longer than the cleanup keeps, so the server's clock is taken to be ahead. Check the server's clock."
)

// Why a confirmation is voided without a widening change.
const (
	historyVoidOff = "history cleanup was switched off"
	historyVoidGap = "the server or the plugin was off for more than a week, or the server's clock was changed by as much"
)

// The cleanup's refusal on a database it does not read.
const historyNotPostgres = "History cleanup works only with PostgreSQL, and this server's database is %s."

// historyTally is what a count found, or what a run did.
type historyTally struct {
	// Messages are the posts that go (or went), replies included.
	Messages int `json:"messages"`
	Replies  int `json:"replies"`

	// Files are the attachments of those posts (a count), or the ones
	// removed from disk (a run), and their size. FilesKept are the ones a
	// run left on disk because another post uses the same file.
	Files     int   `json:"files"`
	FileBytes int64 `json:"fileBytes"`
	FilesKept int   `json:"filesKept,omitempty"`

	// Old posts that stay: for a pinned message, under a newer reply, and
	// (a run) found changed when read again right before the delete.
	KeptPinned  int `json:"keptPinned"`
	KeptNewer   int `json:"keptNewer"`
	KeptChanged int `json:"keptChanged,omitempty"`

	// Archived channels in scope, skipped, and their old posts.
	Archived         int `json:"archived"`
	ArchivedMessages int `json:"archivedMessages"`

	// ChannelCount is how many channels lose messages, each direct or group
	// message on its own. Channels names at most 50 of them.
	ChannelCount int                   `json:"channelCount"`
	Channels     []historyChannelTally `json:"channels"`

	// counted are the ids of the channels ChannelCount counts.
	counted map[string]bool
}

// historyChannelTally is one channel's share. Direct and group messages are
// one line, named by neither person.
type historyChannelTally struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Messages int    `json:"messages"`
}

// historyDirectName is the line all direct and group messages share.
const historyDirectName = "Direct and group messages"

func historyChannelName(c historyChannel) string {
	if c.direct() {
		return historyDirectName
	}
	if c.TeamName == "" {
		return c.Name
	}

	return c.TeamName + "/" + c.Name
}

func (t *historyTally) addChannel(c historyChannel, messages int) {
	if messages == 0 {
		return
	}

	if !t.counted[c.ID] {
		if t.counted == nil {
			t.counted = map[string]bool{}
		}
		t.counted[c.ID] = true
		t.ChannelCount++
	}

	id, name := c.ID, historyChannelName(c)
	if c.direct() {
		id = ""
	}
	for i := range t.Channels {
		if t.Channels[i].ID == id && t.Channels[i].Name == name {
			t.Channels[i].Messages += messages
			return
		}
	}
	t.Channels = append(t.Channels, historyChannelTally{ID: id, Name: name, Messages: messages})
}

// trimChannels keeps the channels with the most messages.
func (t *historyTally) trimChannels() {
	sort.SliceStable(t.Channels, func(i, j int) bool { return t.Channels[i].Messages > t.Channels[j].Messages })
	if len(t.Channels) > historyMostChannels {
		t.Channels = t.Channels[:historyMostChannels]
	}
}

// historyPass is one go through every channel in scope: a count, which
// deletes nothing, or a run.
type historyPass struct {
	store  historyStore
	values historyValues
	rules  historyRules

	// deleting is a run; otherwise a count.
	deleting bool

	// cursor is where an earlier run stopped, if anywhere.
	cursor historyCursor

	// stop is why to stop now, or "".
	stop func() string

	// deletePost is the plugin API's delete.
	deletePost func(id string) error

	// pace waits after a delete, and is false when the run is to stop.
	pace func() bool

	// removeFile removes a file of a deleted post, by its path under the
	// storage directory; nil leaves files on disk.
	removeFile func(path string) error

	// saveCursor keeps where the run is.
	saveCursor func(historyCursor)
}

// historyPassEnd is how a pass ended.
type historyPassEnd struct {
	Finished bool
	Stopped  string
	Errors   []string
}

func (h *historyPass) noteError(end *historyPassEnd, err error) {
	if len(end.Errors) < historyMostErrors {
		end.Errors = append(end.Errors, err.Error())
	}
}

// run goes through every channel in scope from the cursor on.
func (h *historyPass) run(ctx context.Context) (historyTally, historyPassEnd) {
	tally := historyTally{Channels: []historyChannelTally{}}
	end := historyPassEnd{}
	failures := 0

	channels, err := h.store.channels(ctx)
	if err != nil {
		h.noteError(&end, err)
		end.Stopped = historyStopDatabase

		return tally, end
	}

	for _, channel := range channels {
		if !historyInScope(channel, h.values) || channel.ID < h.cursor.Channel {
			continue
		}

		after := historyCursor{Started: h.cursor.Started, Channel: channel.ID}
		if channel.ID == h.cursor.Channel {
			after = h.cursor
		}

		if channel.archived() {
			old, err := h.store.oldCount(ctx, channel.ID, h.rules.Cutoff)
			if err != nil {
				h.noteError(&end, err)
				end.Stopped = historyStopDatabase

				return tally, end
			}
			tally.Archived++
			tally.ArchivedMessages += old

			continue
		}

		for {
			if why := h.stop(); why != "" {
				end.Stopped = why

				return tally, end
			}

			page, err := h.store.oldPosts(ctx, channel.ID, h.rules.Cutoff, after, historyPageSize)
			if err == nil && len(page) == 0 {
				break
			}

			var rows []historyPost
			if err == nil {
				rows, err = h.store.threadRows(ctx, channel.ID, h.rules.Cutoff, historyThreadsOf(page))
			}
			if err != nil {
				h.noteError(&end, err)
				end.Stopped = historyStopDatabase

				return tally, end
			}

			ids := make([]string, len(page))
			at := map[string]int{}
			for i, post := range page {
				ids[i] = post.ID
				at[post.ID] = i
			}
			steps, kept := planHistoryPage(ids, rows, h.rules)
			tally.KeptPinned += kept.Pinned
			tally.KeptNewer += kept.Newer

			if !h.deleting {
				if err := h.countFiles(ctx, steps, &tally); err != nil {
					h.noteError(&end, err)
					end.Stopped = historyStopDatabase

					return tally, end
				}
				for _, step := range steps {
					tally.Messages += 1 + len(step.Takes)
					tally.Replies += historyRepliesOf(step)
					tally.addChannel(channel, 1+len(step.Takes))
				}
			}

			for _, step := range steps {
				if !h.deleting {
					break
				}

				// Where the run is, should it stop here: the post before
				// this step's, in the page.
				here := after
				if i := at[step.PostID]; i > 0 {
					here = historyCursor{Started: after.Started, Channel: channel.ID, CreateAt: page[i-1].CreateAt, PostID: page[i-1].ID}
				}

				if why := h.stop(); why != "" {
					h.saveCursor(here)
					end.Stopped = why

					return tally, end
				}

				gone, err := h.deleteStep(ctx, step, &tally)
				if err != nil {
					failures++
					h.noteError(&end, err)
					if failures >= historyMostErrors {
						h.saveCursor(here)
						end.Stopped = historyStopErrors

						return tally, end
					}

					continue
				}
				if gone > 0 {
					tally.addChannel(channel, gone)
					if !h.pace() {
						last := page[at[step.PostID]]
						h.saveCursor(historyCursor{Started: after.Started, Channel: channel.ID, CreateAt: last.CreateAt, PostID: last.ID})
						end.Stopped = h.stop()
						if end.Stopped == "" {
							end.Stopped = historyStopPlugin
						}

						return tally, end
					}
				}
			}

			last := page[len(page)-1]
			after = historyCursor{Started: after.Started, Channel: channel.ID, CreateAt: last.CreateAt, PostID: last.ID}
			if h.deleting {
				h.saveCursor(after)
			}
			if len(page) < historyPageSize {
				break
			}
		}
	}

	end.Finished = true

	return tally, end
}

func historyThreadsOf(page []historyPost) []string {
	seen := map[string]bool{}
	var threads []string
	for _, post := range page {
		if thread := post.thread(); !seen[thread] {
			seen[thread] = true
			threads = append(threads, thread)
		}
	}

	return threads
}

// historyRepliesOf is how many replies a step deletes: a root's takes, or
// the reply itself.
func historyRepliesOf(step historyStep) int {
	if step.Root {
		return len(step.Takes)
	}

	return 1
}

func historyPostsOf(step historyStep) []string {
	return append([]string{step.PostID}, step.Takes...)
}

// countFiles adds the attachments of a count's steps.
func (h *historyPass) countFiles(ctx context.Context, steps []historyStep, tally *historyTally) error {
	var ids []string
	for _, step := range steps {
		ids = append(ids, historyPostsOf(step)...)
	}

	for len(ids) > 0 {
		batch := ids
		if len(batch) > historyPageSize {
			batch = batch[:historyPageSize]
		}
		ids = ids[len(batch):]

		files, err := h.store.files(ctx, batch)
		if err != nil {
			return err
		}
		for _, f := range files {
			tally.Files++
			tally.FileBytes += f.Size
		}
	}

	return nil
}

// deleteStep reads the post again, deletes it if it may still go, and
// removes its files; it is how many messages went (0 when the post stays).
func (h *historyPass) deleteStep(ctx context.Context, step historyStep, tally *historyTally) (int, error) {
	now, err := h.store.recheck(ctx, step, h.rules.Cutoff)
	if err != nil {
		return 0, err
	}
	if !historyRecheckPasses(step, now, h.rules) {
		tally.KeptChanged += 1 + len(step.Takes)

		return 0, nil
	}

	var files []historyFile
	if h.removeFile != nil {
		files, err = h.store.files(ctx, historyPostsOf(step))
		if err != nil {
			return 0, err
		}
	}

	if err := h.deletePost(step.PostID); err != nil {
		return 0, err
	}

	tally.Messages += 1 + len(step.Takes)
	tally.Replies += historyRepliesOf(step)
	h.removeFiles(ctx, files, tally)

	return 1 + len(step.Takes), nil
}

// removeFiles takes a deleted post's files off the disk: each path (the file,
// its thumbnail and its preview) that no other live post uses. The check is
// one read for each deleted message: every path of the message and its
// replies at once.
func (h *historyPass) removeFiles(ctx context.Context, files []historyFile, tally *historyTally) {
	own := make([]string, 0, len(files))
	var paths []string
	for _, f := range files {
		own = append(own, f.ID)
		for _, path := range []string{f.Path, f.Thumbnail, f.Preview} {
			if path != "" {
				paths = append(paths, path)
			}
		}
	}
	if len(paths) == 0 {
		return
	}

	inUse, readErr := h.store.pathsInUse(ctx, paths, own)

	for _, f := range files {
		for i, path := range []string{f.Path, f.Thumbnail, f.Preview} {
			if path == "" {
				continue
			}

			used, err := inUse[path], readErr
			if err == nil && !used {
				err = h.removeFile(path)
			}
			if i > 0 {
				continue
			}
			if err != nil || used {
				tally.FilesKept++
				continue
			}
			tally.Files++
			tally.FileBytes += f.Size
		}
	}
}

// historyFilePath is where a stored file is on disk, under root, and whether
// it is under root at all: never an absolute path, never one that climbs out.
func historyFilePath(root, path string) (string, bool) {
	if root == "" || path == "" || filepath.IsAbs(path) || strings.HasPrefix(path, `\`) {
		return "", false
	}

	full := filepath.Join(root, path)
	rel, err := filepath.Rel(root, full)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}

	return full, true
}

var errHistoryOutside = errors.New("the file is not under the storage directory")

// removeHistoryFile removes a stored file under root: a plain file only (never
// a link or a directory), and only when the directory it is in is under
// root with every link followed. A file already gone is no error.
func removeHistoryFile(root, path string) error {
	full, ok := historyFilePath(root, path)
	if !ok {
		return errHistoryOutside
	}

	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	realDir, err := filepath.EvalSymlinks(filepath.Dir(full))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, inside := historyFilePath(realRoot, mustRel(realRoot, realDir)); !inside && realDir != realRoot {
		return errHistoryOutside
	}

	info, err := os.Lstat(full)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errHistoryOutside
	}

	return os.Remove(full)
}

// mustRel is target relative to base, or the target itself (absolute, so
// never taken as under base) when it cannot be made relative.
func mustRel(base, target string) string {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return target
	}

	return rel
}

// historyRuntime is this node's part: the job, and a run or a count.
type historyRuntime struct {
	mu       sync.Mutex
	started  bool
	ctx      context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup
	job      clipsJob
	running  bool
	counting bool

	// startedAt is when this node's part started.
	startedAt time.Time

	// switchedOn is when a save on this node switched the cleanup on, while
	// a confirmation from before it may stand, or 0.
	switchedOn int64

	// What tests replace.
	schedule func(api cluster.JobPluginAPI, run func()) (clipsJob, error)
	now      func() time.Time
	up       func() time.Duration
	wait     func(ctx context.Context, d time.Duration) bool
	store    func(p *Plugin) (historyStore, error)
	root     func(p *Plugin) (string, error)
}

func newHistoryRuntime() *historyRuntime {
	h := &historyRuntime{
		schedule: func(api cluster.JobPluginAPI, run func()) (clipsJob, error) {
			job, err := cluster.Schedule(api, historyJob, historyNextLook, run)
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
		store: func(p *Plugin) (historyStore, error) { return p.historySQLStore() },
		root:  func(p *Plugin) (string, error) { return p.historyFilesRoot() },
	}
	// By a clock that nobody sets.
	h.up = func() time.Duration {
		h.mu.Lock()
		defer h.mu.Unlock()

		return time.Since(h.startedAt)
	}

	return h
}

func (p *Plugin) historyState() *historyRuntime {
	p.historyOnce.Do(func() { p.historyRuntimeState = newHistoryRuntime() })

	return p.historyRuntimeState
}

// historyNextLook is how long the job waits. A last look further ahead than
// the next one should be was noted by a clock that has been set right since,
// and would hold up every look until then.
func historyNextLook(now time.Time, metadata cluster.JobMetadata) time.Duration {
	if metadata.LastFinished.Sub(now) > historyJobEvery {
		return 0
	}

	return cluster.MakeWaitForInterval(historyJobEvery)(now, metadata)
}

// startHistory schedules the job, from OnActivate. It deletes nothing by
// itself: each look checks everything a run needs.
func (p *Plugin) startHistory() {
	p.stopHistory()

	h := p.historyState()
	ctx, cancel := context.WithCancel(duringJob(context.Background()))
	h.mu.Lock()
	h.started, h.ctx, h.cancel = true, ctx, cancel
	h.startedAt = time.Now()
	h.mu.Unlock()

	job, err := h.schedule(p.API, func() { p.safely("looking for a history cleanup run", p.historyTick) })
	if err != nil {
		p.API.LogWarn("Could not schedule history cleanup", "error", err.Error())
		return
	}

	h.mu.Lock()
	h.job = job
	h.mu.Unlock()
}

// stopHistory is OnDeactivate's: the job ends, and a run or a count under way
// stops where it is and is waited for.
func (p *Plugin) stopHistory() {
	h := p.historyState()

	h.mu.Lock()
	job, cancel := h.job, h.cancel
	h.job, h.cancel, h.started = nil, nil, false
	h.mu.Unlock()

	if job != nil {
		_ = job.Close()
	}
	if cancel != nil {
		cancel()
	}
	h.wg.Wait()
}

// spawn runs f on a goroutine stopHistory waits for, unless this node's part
// has stopped.
func (h *historyRuntime) spawn(p *Plugin, where string, f func(ctx context.Context)) bool {
	h.mu.Lock()
	defer h.mu.Unlock()

	if !h.started {
		return false
	}

	ctx := h.ctx
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		p.safely(where, func() { f(ctx) })
	}()

	return true
}

// historyFilesRoot is Mattermost's file storage directory, made absolute, or
// why there is none: only the Local file system will do.
func (p *Plugin) historyFilesRoot() (string, error) {
	own, err := p.resolveDataRoot()
	if err != nil {
		return "", err
	}

	return filepath.Dir(own), nil
}

// databaseName is what Mattermost says its database is, and whether that is
// PostgreSQL.
func (p *Plugin) databaseName() (string, bool) {
	cfg := p.API.GetConfig()
	name := ""
	if cfg != nil && cfg.SqlSettings.DriverName != nil {
		name = strings.TrimSpace(*cfg.SqlSettings.DriverName)
	}
	if name == "" {
		return "not known", false
	}

	return name, name == model.DatabaseDriverPostgres
}

// historyDatabaseProblem is why the cleanup cannot read this database, or "".
func (p *Plugin) historyDatabaseProblem() string {
	name, postgres := p.databaseName()
	if postgres {
		return ""
	}

	return fmt.Sprintf(historyNotPostgres, name)
}

// historyConfirmation is a confirmed count: the values it counted with, who
// confirmed it and when, and how many messages it counted.
type historyConfirmation struct {
	Values   historyValues `json:"values"`
	By       string        `json:"by"`
	At       int64         `json:"at"`
	CountAt  int64         `json:"countAt"`
	Messages int           `json:"messages"`
}

// historyCount is the last count: under way, done or failed.
type historyCount struct {
	State     string        `json:"state"`
	By        string        `json:"by"`
	StartedAt int64         `json:"startedAt"`
	EndedAt   int64         `json:"endedAt,omitempty"`
	Values    historyValues `json:"values"`
	Tally     *historyTally `json:"tally,omitempty"`
	Error     string        `json:"error,omitempty"`
}

const (
	historyCounting    = "counting"
	historyCountDone   = "done"
	historyCountFailed = "failed"
)

// historyVoided is why the last confirmation was voided, for the card.
type historyVoided struct {
	Reason string `json:"reason"`
	At     int64  `json:"at"`
}

// historyRunRecord is one night's run, as the audit keeps it, with who made
// the confirmation it ran under and when.
type historyRunRecord struct {
	Night       string        `json:"night"`
	Start       int64         `json:"start"`
	End         int64         `json:"end"`
	ConfirmedBy string        `json:"confirmedBy"`
	ConfirmedAt int64         `json:"confirmedAt,omitempty"`
	Values      historyValues `json:"values"`
	Tally       historyTally  `json:"tally"`
	Finished    bool          `json:"finished"`
	Stopped     string        `json:"stopped,omitempty"`
	NotStarted  string        `json:"notStarted,omitempty"`
	Errors      []string      `json:"errors,omitempty"`
}

// readHistoryJSON reads a document into into, and is whether there was one.
func (p *Plugin) readHistoryJSON(key string, into any) (bool, error) {
	raw, appErr := p.API.KVGet(key)
	if appErr != nil {
		return false, appErr
	}
	if len(raw) == 0 {
		return false, nil
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return false, err
	}

	return true, nil
}

func (p *Plugin) writeHistoryJSON(key string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if appErr := p.API.KVSet(key, raw); appErr != nil {
		return appErr
	}

	return nil
}

func (p *Plugin) historyConfirmationNow() (*historyConfirmation, error) {
	var confirmation historyConfirmation
	found, err := p.readHistoryJSON(kvHistoryConfirm, &confirmation)
	if err != nil || !found {
		return nil, err
	}

	return &confirmation, nil
}

// historyPaused is whether an admin has paused the cleanup. A store that
// cannot be read counts as paused: nothing is deleted on a guess.
func (p *Plugin) historyPaused() bool {
	raw, appErr := p.API.KVGet(kvHistoryPaused)

	return appErr != nil || len(raw) > 0
}

// voidHistory throws the confirmation away, if there is one, and keeps why
// and when: the card says why, and Confirm then takes only a count started
// after it. The reason is written first: when it cannot be written, the
// confirmation stays and the next save, look or tick voids it again. It is
// whether the confirmation is gone.
func (p *Plugin) voidHistory(reason string) bool {
	return p.voidHistoryAt(reason, p.historyState().now().UnixMilli())
}

// voidHistoryAt is voidHistory for a void that counts from another time than
// now.
func (p *Plugin) voidHistoryAt(reason string, at int64) bool {
	confirmation, err := p.historyConfirmationNow()
	if err != nil {
		return false
	}
	if confirmation == nil {
		return true
	}

	if err := p.writeHistoryJSON(kvHistoryVoided, historyVoided{Reason: reason, At: at}); err != nil {
		p.API.LogWarn("Could not void history cleanup's confirmation", "error", err.Error())
		return false
	}
	if appErr := p.API.KVDelete(kvHistoryConfirm); appErr != nil {
		p.API.LogWarn("Could not void history cleanup's confirmation", "error", appErr.Error())
		return false
	}
	p.API.LogInfo("History cleanup's confirmation was voided", "reason", reason)

	return true
}

// historySwitchedOn is a save, before historyConfigured: one that switches
// the cleanup on notes when, so that no run starts under a confirmation from
// before it.
func (p *Plugin) historySwitchedOn(previous, cfg *configuration) {
	if previous == nil || previous.EnableHistoryCleanup || !cfg.EnableHistoryCleanup {
		return
	}

	h := p.historyState()
	h.mu.Lock()
	h.switchedOn = h.now().UnixMilli()
	h.mu.Unlock()
}

// historySwitchedOnAt is when the cleanup was last switched on: by a save on
// this node, or as the store keeps it. It is 0 when neither knows.
func (p *Plugin) historySwitchedOnAt() (int64, error) {
	h := p.historyState()
	h.mu.Lock()
	at := h.switchedOn
	h.mu.Unlock()

	var stored int64
	if _, err := p.readHistoryJSON(kvHistoryOn, &stored); err != nil {
		return 0, err
	}

	return max(at, stored), nil
}

// historySwitchedOnSince is whether the cleanup was switched on after this
// confirmation was made.
func (p *Plugin) historySwitchedOnSince(confirmation *historyConfirmation) (bool, error) {
	at, err := p.historySwitchedOnAt()
	if err != nil {
		return false, err
	}

	return confirmation.At < at, nil
}

// voidSwitchedOn voids a confirmation made before the cleanup was switched
// on, as one switched off, and is whether it is gone. While the void cannot
// be written, the switch-on time is kept in the store as well, so that no
// run starts under the old confirmation after the plugin restarts.
func (p *Plugin) voidSwitchedOn() bool {
	h := p.historyState()
	if p.voidHistory(historyVoidOff) {
		h.mu.Lock()
		h.switchedOn = 0
		h.mu.Unlock()
		if appErr := p.API.KVDelete(kvHistoryOn); appErr != nil {
			p.API.LogWarn("Could not forget when history cleanup was switched on", "error", appErr.Error())
		}

		return true
	}

	h.mu.Lock()
	at := h.switchedOn
	h.mu.Unlock()
	var stored int64
	if _, err := p.readHistoryJSON(kvHistoryOn, &stored); err == nil && at > stored {
		if err := p.writeHistoryJSON(kvHistoryOn, at); err != nil {
			p.API.LogWarn("Could not keep when history cleanup was switched on", "error", err.Error())
		}
	}

	return false
}

// historyCurrent is the settings in force with the lines resolved: the
// values, the lines as typed, and the first line that cannot be used.
func (p *Plugin) historyCurrent(ctx context.Context, store historyStore, cfg *configuration) (historyValues, []string, string, error) {
	var lines []string
	var resolved []historyLine
	problem := ""

	if cfg.historyScope() != historyScopeAll {
		lines = historyChannelLines(cfg.HistoryChannels)
		var err error
		resolved, problem, err = resolveHistoryLines(lines, func(team, channel string) ([]string, error) {
			return store.resolveLine(ctx, team, channel)
		})
		if err != nil {
			return historyValues{}, nil, "", err
		}
	}

	return historyValuesOf(cfg, resolved), lines, problem, nil
}

// historyConfigured is a save of the settings: switched off voids the
// confirmation, and so does switching on again or a change that would delete
// more.
func (p *Plugin) historyConfigured(cfg *configuration) {
	if !cfg.EnableHistoryCleanup {
		p.voidHistory(historyVoidOff)
		return
	}

	confirmation, err := p.historyConfirmationNow()
	if err != nil {
		return
	}
	if confirmation == nil {
		h := p.historyState()
		h.mu.Lock()
		h.switchedOn = 0
		h.mu.Unlock()

		return
	}
	if since, err := p.historySwitchedOnSince(confirmation); err == nil && since {
		p.voidSwitchedOn()
		return
	}
	if p.historyDatabaseProblem() != "" {
		return
	}

	store, err := p.historyState().store(p)
	if err != nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	current, _, problem, err := p.historyCurrent(ctx, store, cfg)
	if err != nil || problem != "" {
		// A line that cannot be used stops the run, and the card names it;
		// it voids nothing by itself.
		return
	}

	if reasons := historyWidenings(confirmation.Values, current); len(reasons) > 0 {
		p.voidHistory(joinHistoryReasons(reasons))
	}
}

// claimHistoryNight writes the night's date, and is whether this node wrote
// it: of several nodes, one runs.
func (p *Plugin) claimHistoryNight(night string) bool {
	stored, appErr := p.API.KVGet(kvHistoryNight)
	if appErr != nil || string(stored) >= night {
		return false
	}

	written, appErr := p.API.KVCompareAndSet(kvHistoryNight, stored, []byte(night))

	return appErr == nil && written
}

// historyClockBehind is why no run starts for a night or a clock earlier
// than before, or "": the night stored is later than tonight's (the clock set
// back, or the hour or zone changed), or the newest run that started started
// after now.
func (p *Plugin) historyClockBehind(now time.Time, night string) string {
	stored, appErr := p.API.KVGet(kvHistoryNight)
	if appErr == nil && string(stored) > night {
		return fmt.Sprintf(historyClockBehindNight, stored)
	}

	var runs []historyRunRecord
	if _, err := p.readHistoryJSON(kvHistoryRuns, &runs); err != nil {
		return ""
	}
	for _, run := range runs {
		if run.NotStarted != "" {
			continue
		}
		if now.UnixMilli() < run.Start {
			return fmt.Sprintf(historyClockBehindRun, run.Night)
		}

		break
	}

	return ""
}

// noteHistoryClock records a run that did not start for the server's clock,
// once for each word: of several nodes, the one whose compare-and-set wins.
func (p *Plugin) noteHistoryClock(word string, record historyRunRecord) {
	stored, appErr := p.API.KVGet(kvHistoryClock)
	if appErr != nil || string(stored) == word {
		return
	}
	if written, appErr := p.API.KVCompareAndSet(kvHistoryClock, stored, []byte(word)); appErr != nil || !written {
		return
	}

	p.recordHistoryRun(record)
}

// historyRunStale is whether a running record is from a run that cannot
// still be going: its start and the whole window after it are past. A node
// that stopped in the middle of a run leaves such a record behind.
func historyRunStale(running historyRunRecord, now time.Time) bool {
	return !time.UnixMilli(running.Start).Add(historyWindowLength).After(now)
}

// clearStaleHistoryRun deletes a stale running record, unless another run
// wrote its own in the meantime.
func (p *Plugin) clearStaleHistoryRun(now time.Time) {
	raw, appErr := p.API.KVGet(kvHistoryRunning)
	if appErr != nil || len(raw) == 0 {
		return
	}

	var running historyRunRecord
	if err := json.Unmarshal(raw, &running); err == nil && !historyRunStale(running, now) {
		return
	}
	_, _ = p.API.KVCompareAndDelete(kvHistoryRunning, raw)
}

// voidHistoryGap voids the confirmation after more than historyAwayLong since
// the last look, and tells the admin who made it: nothing else would. One made
// within historyAway of now is taken as made since, because the job looks
// within minutes after a gap. It is whether none from before is left.
func (p *Plugin) voidHistoryGap(now time.Time, looked int64) bool {
	confirmation, err := p.historyConfirmationNow()
	if err != nil {
		return false
	}
	if confirmation == nil || now.Sub(time.UnixMilli(confirmation.At)).Abs() <= historyAway {
		return true
	}
	// It counts as voided at the last sign of life before the gap. The clock
	// may be ahead just now, and once it is put right, a count made then has
	// to be later than the void.
	if !p.voidHistoryAt(historyVoidGap, min(now.UnixMilli(), max(looked, confirmation.CountAt))) {
		return false
	}
	p.tellHistory(confirmation.By, "History cleanup's confirmation was voided because "+historyVoidGap+". Check the server's clock. Nothing is deleted until you count and confirm again.")

	return true
}

var errHistoryVoid = errors.New("the confirmation from before a long gap could not be voided")

// historyLooked keeps a look of the job, and is the looks with it. One after a
// long gap is kept once the confirmation is voided, so that a void that cannot
// be written is tried again at the next.
func (p *Plugin) historyLooked(now time.Time) (historyLooks, error) {
	var looks historyLooks
	if _, err := p.readHistoryJSON(kvHistoryLooks, &looks); err != nil {
		return looks, err
	}

	if looks.apart(now.UnixMilli()) > historyAwayLong && !p.voidHistoryGap(now, looks.Looked) {
		return looks, errHistoryVoid
	}

	before := looks
	looks.look(now.UnixMilli())
	if looks == before {
		return looks, nil
	}

	return looks, p.writeHistoryJSON(kvHistoryLooks, looks)
}

// historyRunsFrom is from when a run may start by the clock, for the card, or
// now: with the looks as the next one will find them.
func (p *Plugin) historyRunsFrom(now time.Time) time.Time {
	from := now.Add(max(0, historySettle-p.historyState().up()))

	var looks historyLooks
	if _, err := p.readHistoryJSON(kvHistoryLooks, &looks); err == nil {
		looks.look(from.UnixMilli())
		if wait := looks.runsFrom(); wait.After(from) {
			from = wait
		}
	}

	return from
}

// historyTick is the job's look: whether a run starts now, on this node.
func (p *Plugin) historyTick() {
	h := p.historyState()
	cfg := p.getConfiguration()
	now := h.now()

	p.clearStaleHistoryRun(now)

	// Looks are kept whatever the settings say, or the cleanup being off would
	// be taken for the server being off. The first ones after the start are
	// not: the clock may still be put right.
	settled := h.up() >= historySettle
	var looks historyLooks
	if settled {
		var err error
		if looks, err = p.historyLooked(now); err != nil {
			p.API.LogWarn("Could not keep when History cleanup looked, so no run starts; the next look tries again", "error", err.Error())
			settled = false
		}
	}

	if !cfg.EnableHistoryCleanup {
		p.voidHistory(historyVoidOff)
		return
	}

	h.mu.Lock()
	busy := h.running
	h.mu.Unlock()
	if busy {
		return
	}

	confirmation, err := p.historyConfirmationNow()
	if err != nil || confirmation == nil || p.historyPaused() {
		return
	}

	// A confirmation from before the cleanup was switched on never runs:
	// voided here, or held while the void cannot be written.
	if since, err := p.historySwitchedOnSince(confirmation); err != nil || since {
		if err == nil {
			p.voidSwitchedOn()
		}

		return
	}

	if !settled {
		return
	}

	loc, _ := cfg.historyZone()
	window := historyWindowAt(now, loc, cfg.historyHour())
	if !window.Inside {
		return
	}
	if behind := p.historyClockBehind(now, window.Day); behind != "" {
		p.noteHistoryClock(behind, historyRunRecord{
			Night: window.Day, Start: now.UnixMilli(), End: now.UnixMilli(),
			ConfirmedBy: confirmation.By, ConfirmedAt: confirmation.At, Values: confirmation.Values, NotStarted: behind,
			Tally: historyTally{Channels: []historyChannelTally{}},
		})

		return
	}
	if window.Day <= historyDayOf(confirmation.At, loc) {
		return
	}
	if from := looks.runsFrom(); now.Before(from) {
		// A wait that ends inside the two hours leaves some of the night.
		if !from.Before(window.End) {
			p.noteHistoryClock(window.Day+" "+historyClockGap, historyRunRecord{
				Night: window.Day, Start: now.UnixMilli(), End: now.UnixMilli(),
				ConfirmedBy: confirmation.By, ConfirmedAt: confirmation.At, Values: confirmation.Values, NotStarted: historyClockGap,
				Tally: historyTally{Channels: []historyChannelTally{}},
			})
		}

		return
	}

	if p.historyDatabaseProblem() != "" {
		return
	}
	store, err := h.store(p)
	if err != nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	current, lines, problem, err := p.historyCurrent(ctx, store, cfg)
	cancel()
	if err != nil {
		p.API.LogWarn("History cleanup could not read the channel list", "error", err.Error())
		return
	}

	if moved := historyLinesMoved(confirmation.Values.Channels, current.Channels, lines, problem); moved != "" {
		if p.claimHistoryNight(window.Day) {
			p.recordHistoryRun(historyRunRecord{
				Night: window.Day, Start: now.UnixMilli(), End: now.UnixMilli(),
				ConfirmedBy: confirmation.By, ConfirmedAt: confirmation.At, Values: current, NotStarted: moved,
				Tally: historyTally{Channels: []historyChannelTally{}},
			})
		}

		return
	}

	if reasons := historyWidenings(confirmation.Values, current); len(reasons) > 0 {
		p.voidHistory(joinHistoryReasons(reasons))
		return
	}

	// Nobody but the plugin's bot has posted since the cutoff: the clock is
	// taken to be ahead, and a run would take recent messages for old ones.
	// A post dated later than now says nothing of the clock as it is.
	ctx, cancel = context.WithTimeout(context.Background(), time.Minute)
	newest, err := store.newestPost(ctx, p.getBotUserID(), now.UnixMilli())
	cancel()
	if err != nil {
		p.API.LogWarn("History cleanup could not read the newest message", "error", err.Error())
		return
	}
	if newest < now.AddDate(0, 0, -current.Days).UnixMilli() {
		p.noteHistoryClock(window.Day+" "+historyClockAhead, historyRunRecord{
			Night: window.Day, Start: now.UnixMilli(), End: now.UnixMilli(),
			ConfirmedBy: confirmation.By, ConfirmedAt: confirmation.At, Values: current, NotStarted: historyClockAhead,
			Tally: historyTally{Channels: []historyChannelTally{}},
		})

		return
	}

	if !p.claimHistoryNight(window.Day) {
		return
	}

	h.mu.Lock()
	h.running = true
	h.mu.Unlock()

	if !h.spawn(p, "running history cleanup", func(ctx context.Context) {
		defer func() {
			h.mu.Lock()
			h.running = false
			h.mu.Unlock()
		}()
		p.runHistory(ctx, store, cfg, confirmation, current, window)
	}) {
		h.mu.Lock()
		h.running = false
		h.mu.Unlock()
	}
}

// historySettings are the saved settings that decide what a run deletes, as
// typed: a run stops when any of them changes.
type historySettings struct {
	On                bool
	Days              int
	Scope             string
	Channels          string
	DMs               bool
	KeepPinnedThreads bool
	Files             string
}

func historySettingsOf(c *configuration) historySettings {
	return historySettings{
		On:                c.EnableHistoryCleanup,
		Days:              c.historyDays(),
		Scope:             c.historyScope(),
		Channels:          c.HistoryChannels,
		DMs:               c.HistoryDMs,
		KeepPinnedThreads: c.HistoryKeepPinnedThreads,
		Files:             c.historyFiles(),
	}
}

// historyRunMoved is whether what a run started with has changed: the
// settings saved on this node, or the confirmation, which a save on another
// node voids and a new Confirm replaces. A store that cannot be read counts
// as changed: nothing is deleted on a guess.
func (p *Plugin) historyRunMoved(started historySettings, confirmedAt int64) bool {
	if historySettingsOf(p.getConfiguration()) != started {
		return true
	}

	confirmation, err := p.historyConfirmationNow()

	return err != nil || confirmation == nil || confirmation.At != confirmedAt
}

// runHistory is one night's run.
func (p *Plugin) runHistory(ctx context.Context, store historyStore, cfg *configuration, confirmation *historyConfirmation, values historyValues, window historyWindow) {
	h := p.historyState()
	start := h.now()
	settings := historySettingsOf(cfg)

	var cursor historyCursor
	if found, err := p.readHistoryJSON(kvHistoryCursor, &cursor); err != nil || !found {
		cursor = historyCursor{Started: start.UnixMilli()}
	}

	pass := &historyPass{
		store:    store,
		values:   values,
		rules:    historyRules{Cutoff: start.AddDate(0, 0, -values.Days).UnixMilli(), KeepPinnedThreads: values.KeepPinnedThreads},
		deleting: true,
		cursor:   cursor,
		stop: func() string {
			switch {
			case ctx.Err() != nil:
				return historyStopPlugin
			case !h.now().Before(window.End):
				return historyStopWindow
			case h.now().Before(window.Start.Add(-historySetBack)):
				return historyStopClock
			case p.historyPaused():
				return historyStopPaused
			case p.historyRunMoved(settings, confirmation.At):
				return historyStopSettings
			}

			return ""
		},
		deletePost: func(id string) error {
			if appErr := p.API.DeletePost(id); appErr != nil {
				return appErr
			}

			return nil
		},
		pace: func() bool { return h.wait(ctx, historyPace) },
		saveCursor: func(at historyCursor) {
			if err := p.writeHistoryJSON(kvHistoryCursor, at); err != nil {
				p.API.LogWarn("Could not keep where history cleanup is", "error", err.Error())
			}
		},
	}

	if values.Files == historyFilesRemove {
		if root, err := h.root(p); err == nil {
			pass.removeFile = func(path string) error { return removeHistoryFile(root, path) }
		}
	}

	_ = p.writeHistoryJSON(kvHistoryRunning, historyRunRecord{Night: window.Day, Start: start.UnixMilli(), ConfirmedBy: confirmation.By, Values: values})
	tally, end := pass.run(ctx)
	tally.trimChannels()

	if end.Finished {
		if appErr := p.API.KVDelete(kvHistoryCursor); appErr != nil {
			p.API.LogWarn("Could not clear where history cleanup was", "error", appErr.Error())
		}
	}
	_ = p.API.KVDelete(kvHistoryRunning)

	p.recordHistoryRun(historyRunRecord{
		Night:       window.Day,
		Start:       start.UnixMilli(),
		End:         h.now().UnixMilli(),
		ConfirmedBy: confirmation.By,
		ConfirmedAt: confirmation.At,
		Values:      values,
		Tally:       tally,
		Finished:    end.Finished,
		Stopped:     end.Stopped,
		Errors:      end.Errors,
	})
}

// recordHistoryRun keeps a run in the audit (the last 100 in the store), logs
// it, writes Mattermost's audit record and tells the admin who confirmed,
// except of a night refused for a clock ahead right after another refused
// for it under the same confirmation.
func (p *Plugin) recordHistoryRun(record historyRunRecord) {
	var runs []historyRunRecord
	if _, err := p.readHistoryJSON(kvHistoryRuns, &runs); err != nil {
		runs = nil
	}
	// Of nights in a row that nobody posted before, under one confirmation,
	// the first is told.
	quietAgain := record.NotStarted == historyClockAhead && len(runs) > 0 && runs[0].NotStarted == historyClockAhead &&
		runs[0].ConfirmedBy == record.ConfirmedBy && runs[0].ConfirmedAt == record.ConfirmedAt
	runs = append([]historyRunRecord{record}, runs...)
	if len(runs) > historyKeptRuns {
		runs = runs[:historyKeptRuns]
	}
	if err := p.writeHistoryJSON(kvHistoryRuns, runs); err != nil {
		p.API.LogWarn("Could not keep history cleanup's run in its log", "error", err.Error())
	}

	t := record.Tally
	p.API.LogInfo("History cleanup ran",
		"night", record.Night,
		"deleted", t.Messages, "replies", t.Replies,
		"files_removed", t.Files, "file_bytes", t.FileBytes, "files_kept", t.FilesKept,
		"kept_pinned", t.KeptPinned, "kept_newer", t.KeptNewer, "kept_changed", t.KeptChanged,
		"archived_skipped", t.Archived,
		"finished", record.Finished, "stopped", record.Stopped, "not_started", record.NotStarted,
		"errors", len(record.Errors))

	audit := &model.AuditRecord{
		EventName: "mattyHistoryCleanup",
		Status:    model.AuditStatusSuccess,
		Actor:     model.AuditEventActor{UserId: record.ConfirmedBy},
		EventData: model.AuditEventData{
			ObjectType: "post",
			Parameters: map[string]any{
				"night": record.Night, "days": record.Values.Days, "scope": record.Values.Scope,
				"channels": len(record.Values.Channels), "dms": record.Values.DMs,
				"keepPinnedThreads": record.Values.KeepPinnedThreads, "files": record.Values.Files,
			},
			ResultState: map[string]any{
				"deleted": t.Messages, "replies": t.Replies, "filesRemoved": t.Files,
				"keptPinned": t.KeptPinned, "keptNewer": t.KeptNewer, "keptChanged": t.KeptChanged,
				"archivedSkipped": t.Archived, "finished": record.Finished,
				"stopped": record.Stopped, "notStarted": record.NotStarted,
			},
		},
		Meta: map[string]any{"plugin": manifestID},
	}
	if record.NotStarted != "" || len(record.Errors) > 0 {
		audit.Status = model.AuditStatusFail
	}
	p.API.LogAuditRec(audit)

	if !quietAgain {
		p.tellHistoryAdmin(record)
	}
}

func historyPlural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}

	return fmt.Sprintf("%d %s", n, many)
}

// historyRunMessage is what the admin who confirmed is told after a run.
func historyRunMessage(record historyRunRecord) string {
	if record.NotStarted != "" {
		return fmt.Sprintf("History cleanup did not start on the night of %s. %s", record.Night, record.NotStarted)
	}

	t := record.Tally
	replies := ""
	if t.Replies > 0 {
		replies = fmt.Sprintf(" (%d of them replies)", t.Replies)
	}
	lines := []string{fmt.Sprintf("History cleanup on the night of %s: %s deleted%s.",
		record.Night, historyPlural(t.Messages, "message", "messages"), replies)}

	if record.Values.Files == historyFilesRemove {
		lines = append(lines, fmt.Sprintf("%s removed from disk.", historyPlural(t.Files, "file", "files")))
	}
	if kept := t.KeptPinned + t.KeptNewer + t.KeptChanged; kept > 0 {
		lines = append(lines, fmt.Sprintf("%s kept for pinned messages or newer replies.", historyPlural(kept, "old message", "old messages")))
	}
	if t.Archived > 0 {
		lines = append(lines, fmt.Sprintf("%s left alone.", historyPlural(t.Archived, "archived channel", "archived channels")))
	}
	if record.Finished {
		lines = append(lines, fmt.Sprintf("Everything older than %d days that may go is gone.", record.Values.Days))
	} else {
		lines = append(lines, fmt.Sprintf("It stopped because %s. The next run carries on from there.", record.Stopped))
	}
	if len(record.Errors) > 0 {
		lines = append(lines, fmt.Sprintf("%s failed; the run log on the card says why.", historyPlural(len(record.Errors), "delete", "deletes")))
	}

	return strings.Join(lines, " ")
}

// tellHistoryAdmin sends the run's totals to the admin who confirmed.
func (p *Plugin) tellHistoryAdmin(record historyRunRecord) {
	p.tellHistory(record.ConfirmedBy, historyRunMessage(record))
}

// tellHistory sends a message from the bot to the admin who confirmed, in
// their direct messages with the bot.
func (p *Plugin) tellHistory(admin, message string) {
	botID := p.getBotUserID()
	if botID == "" || admin == "" {
		return
	}

	channel, appErr := p.API.GetDirectChannel(botID, admin)
	if appErr != nil || channel == nil {
		p.API.LogWarn("Could not open a direct message to tell an admin about history cleanup", "user_id", admin)
		return
	}
	if _, appErr := p.API.CreatePost(&model.Post{UserId: botID, ChannelId: channel.Id, Message: message}); appErr != nil {
		p.API.LogWarn("Could not tell an admin about history cleanup", "user_id", admin, "error", appErr.Error())
	}
}
