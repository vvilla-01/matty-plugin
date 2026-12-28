package main

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"
	"sync"
)

// Mattermost's tables in memory, with the rules of what may be removed written
// out once more in Go. purge_test.go runs whole nights over them, and
// purge_e2e_test.go holds the SQL to the same end on a real database.

type fakePurgePost struct {
	ID         string
	RootID     string
	OriginalID string
	DeleteAt   int64
	Pinned     bool

	// Flagged is a message under review.
	Flagged bool
}

type fakePurgeFile struct {
	historyFile
	DeleteAt int64

	// Bookmarked is a file a channel's bookmark shows.
	Bookmarked bool
}

// fakePurgeRef is a row about a message in one of the tables of purgeByPost.
type fakePurgeRef struct {
	Table int
	Post  string
}

type fakePurgeTable struct {
	mu    sync.Mutex
	posts []fakePurgePost
	files []fakePurgeFile
	refs  []fakePurgeRef

	// What goes wrong: a read of a page, any removal, and one with this
	// message in it; and what happens as a batch begins.
	pageErr   error
	removeErr error
	forgetErr error
	stuck     map[string]bool
	stuckErr  error
	onRemove  func(ids []string)
	batches   int
}

// post puts in a message and everything that Mattermost would keep of it.
func (f *fakePurgeTable) post(post fakePurgePost) *fakePurgeTable {
	f.posts = append(f.posts, post)
	if post.OriginalID == "" {
		for table := range purgeByPost {
			f.refs = append(f.refs, fakePurgeRef{Table: table, Post: post.ID})
		}
	}

	return f
}

func (f *fakePurgeTable) file(id, post, path string, deleteAt int64) *fakePurgeTable {
	f.files = append(f.files, fakePurgeFile{historyFile: historyFile{ID: id, PostID: post, Path: path}, DeleteAt: deleteAt})

	return f
}

func (f *fakePurgeTable) of(id string) *fakePurgePost {
	for i := range f.posts {
		if f.posts[i].ID == id {
			return &f.posts[i]
		}
	}

	return nil
}

// left is everything still in the tables, in words, sorted.
func (f *fakePurgeTable) left() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	left := []string{}
	for _, post := range f.posts {
		left = append(left, "post "+post.ID)
	}
	for _, file := range f.files {
		left = append(left, "file "+file.ID)
	}
	for _, ref := range f.refs {
		left = append(left, purgeByPost[ref.Table].Name+" "+ref.Post)
	}
	sort.Strings(left)

	return left
}

// ids are the messages still there, sorted.
func (f *fakePurgeTable) ids() string {
	f.mu.Lock()
	defer f.mu.Unlock()

	var ids []string
	for _, post := range f.posts {
		ids = append(ids, post.ID)
	}
	sort.Strings(ids)

	return strings.Join(ids, " ")
}

func (f *fakePurgeTable) fileIDs() string {
	f.mu.Lock()
	defer f.mu.Unlock()

	var ids []string
	for _, file := range f.files {
		ids = append(ids, file.ID)
	}
	sort.Strings(ids)

	return strings.Join(ids, " ")
}

func (p fakePurgePost) thread() string {
	if p.RootID == "" {
		return p.ID
	}

	return p.RootID
}

// held is whether something in the thread keeps all of it.
func (f *fakePurgeTable) held(thread string) bool {
	return slices.ContainsFunc(f.posts, func(q fakePurgePost) bool {
		return q.OriginalID == "" && q.thread() == thread && q.DeleteAt > 0 && (q.Pinned || q.Flagged)
	})
}

func (f *fakePurgeTable) kindOf(post fakePurgePost) purgeKind {
	switch {
	case post.OriginalID != "":
		return purgeVersions
	case post.RootID != "":
		return purgeReplies
	default:
		return purgeRoots
	}
}

func (f *fakePurgeTable) postMayGo(post fakePurgePost, kind purgeKind, cutoff int64) bool {
	if f.kindOf(post) != kind || post.DeleteAt == 0 || post.DeleteAt >= cutoff {
		return false
	}
	if kind == purgeVersions {
		return f.of(post.OriginalID) == nil
	}
	if post.Pinned || f.held(post.thread()) {
		return false
	}

	return kind == purgeReplies || !slices.ContainsFunc(f.posts, func(q fakePurgePost) bool {
		return q.OriginalID == "" && q.RootID == post.ID
	})
}

func (f *fakePurgeTable) page(_ context.Context, kind purgeKind, cutoff int64, after purgeRow, limit int) ([]purgeRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.pageErr != nil {
		return nil, f.pageErr
	}
	var rows []purgeRow
	if kind == purgeFiles {
		for _, file := range f.files {
			rows = append(rows, purgeRow{DeleteAt: file.DeleteAt, ID: file.ID})
		}
	}
	for _, post := range f.posts {
		if f.kindOf(post) == kind {
			rows = append(rows, purgeRow{DeleteAt: post.DeleteAt, ID: post.ID})
		}
	}
	rows = slices.DeleteFunc(rows, func(row purgeRow) bool {
		return row.DeleteAt == 0 || row.DeleteAt >= cutoff || row.DeleteAt < after.DeleteAt || (row.DeleteAt == after.DeleteAt && row.ID <= after.ID)
	})
	sort.Slice(rows, func(i, j int) bool {
		return rows[i].DeleteAt < rows[j].DeleteAt || (rows[i].DeleteAt == rows[j].DeleteAt && rows[i].ID < rows[j].ID)
	})

	return rows[:min(limit, len(rows))], nil
}

func (f *fakePurgeTable) remove(_ context.Context, kind purgeKind, cutoff int64, ids []string) (purgeBatch, error) {
	if f.onRemove != nil {
		f.onRemove(ids)
	}
	f.mu.Lock()
	defer f.mu.Unlock()

	f.batches++
	var batch purgeBatch
	if f.removeErr != nil {
		return batch, f.removeErr
	}

	goes := map[string]bool{}
	for _, post := range f.posts {
		if slices.Contains(ids, post.ID) && f.postMayGo(post, kind, cutoff) {
			goes[post.ID] = true
		}
	}
	for id := range goes {
		if f.stuck[id] {
			if f.stuckErr != nil {
				return purgeBatch{}, f.stuckErr
			}
			return purgeBatch{}, errors.New("no removing " + id)
		}
	}

	f.posts = slices.DeleteFunc(f.posts, func(post fakePurgePost) bool {
		switch {
		case goes[post.ID] && kind == purgeVersions:
			batch.Versions++
		case goes[post.ID]:
			batch.Messages++
			if kind == purgeReplies {
				batch.Replies++
			}
		default:
			return false
		}

		return true
	})
	f.refs = slices.DeleteFunc(f.refs, func(ref fakePurgeRef) bool { return goes[ref.Post] })
	for i := range f.files {
		if file := &f.files[i]; goes[file.PostID] {
			file.DeleteAt = purgeMessageGone
		}
	}

	return batch, nil
}

func (f *fakePurgeTable) fileMayGo(file fakePurgeFile, cutoff int64, ids []string) bool {
	return slices.Contains(ids, file.ID) && file.DeleteAt > 0 && file.DeleteAt < cutoff && f.of(file.PostID) == nil && !file.Bookmarked
}

func (f *fakePurgeTable) filesOf(_ context.Context, cutoff int64, ids []string) ([]historyFile, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	used := map[string]bool{}
	for _, file := range f.files {
		if !f.fileMayGo(file, cutoff, ids) {
			for _, path := range file.paths() {
				used[path] = true
			}
		}
	}
	var files []historyFile
	for _, file := range f.files {
		if !f.fileMayGo(file, cutoff, ids) {
			continue
		}
		one := historyFile{ID: file.ID, Path: file.Path, Thumbnail: file.Thumbnail, Preview: file.Preview}
		for _, path := range []*string{&one.Path, &one.Thumbnail, &one.Preview} {
			if used[*path] {
				*path = ""
			}
		}
		files = append(files, one)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].ID < files[j].ID })

	return files, nil
}

func (f *fakePurgeTable) forget(ctx context.Context, cutoff int64, ids []string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if f.forgetErr != nil {
		return 0, f.forgetErr
	}
	before := len(f.files)
	f.files = slices.DeleteFunc(f.files, func(file fakePurgeFile) bool { return f.fileMayGo(file, cutoff, ids) })

	return before - len(f.files), nil
}

func (f *fakePurgeTable) leftovers(_ context.Context, table int) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	before := len(f.refs)
	f.refs = slices.DeleteFunc(f.refs, func(ref fakePurgeRef) bool {
		return ref.Table == table && !purgeByPost[table].Leave && f.of(ref.Post) == nil
	})

	return before - len(f.refs), nil
}

func (f *fakePurgeTable) outlook(_ context.Context, cutoff int64) (purgeOutlook, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	var out purgeOutlook
	if f.pageErr != nil {
		return out, f.pageErr
	}
	for _, post := range f.posts {
		if post.OriginalID != "" || post.DeleteAt == 0 {
			continue
		}
		out.Deleted++
		if post.Pinned {
			out.Pinned++
		}
		// Under a first message, one that stands, or is to stay for now.
		stands, stays := false, false
		for _, reply := range f.posts {
			if reply.RootID == post.ID && reply.OriginalID == "" {
				stands = stands || reply.DeleteAt == 0
				stays = stays || reply.DeleteAt == 0 || reply.DeleteAt >= cutoff
			}
		}
		if f.held(post.thread()) || stands {
			out.Kept++
		} else if post.DeleteAt < cutoff && !stays {
			out.Due++
		}
	}

	return out, nil
}
