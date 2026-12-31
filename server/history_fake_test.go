package main

import (
	"context"
	"sort"
	"strings"
	"sync"
)

// fakeHistoryTable is Mattermost's Posts, Channels, Teams and FileInfo tables
// in memory, read the way history_store.go's SQL reads them, and changed the
// way Mattermost's DeletePost changes them. The tests run the cleanup over
// it; history_e2e_test.go holds the SQL to the same answers on a real
// database.
type fakeHistoryTable struct {
	mu sync.Mutex

	chans  []historyChannel
	posts  []*historyPost
	stored []*fakeHistoryFile

	// beforeRecheck, when set, runs right before a post is read again: what
	// somebody does between the read of a page and the delete.
	beforeRecheck func(step historyStep)

	// authors are the posts' authors by post id; a post not named here is
	// Alice's.
	authors map[string]string

	// inUseFails, when set, is the error every pathsInUse read answers: a
	// read of the file table that times out.
	inUseFails error

	// rechecks, deletes and inUseReads count the calls.
	rechecks   int
	deletes    []string
	inUseReads int
}

type fakeHistoryFile struct {
	historyFile
	DeleteAt int64
}

func (f *fakeHistoryTable) channel(id, team, name, kind string) *fakeHistoryTable {
	f.chans = append(f.chans, historyChannel{ID: id, Type: kind, Name: name, DisplayName: name, TeamName: team})
	sort.Slice(f.chans, func(i, j int) bool { return f.chans[i].ID < f.chans[j].ID })

	return f
}

func (f *fakeHistoryTable) post(post historyPost) *fakeHistoryTable {
	f.mu.Lock()
	defer f.mu.Unlock()

	copied := post
	f.posts = append(f.posts, &copied)

	return f
}

func (f *fakeHistoryTable) file(file historyFile) *fakeHistoryTable {
	f.stored = append(f.stored, &fakeHistoryFile{historyFile: file})

	return f
}

func (f *fakeHistoryTable) find(id string) *historyPost {
	for _, post := range f.posts {
		if post.ID == id {
			return post
		}
	}

	return nil
}

// pin pins or unpins a post.
func (f *fakeHistoryTable) pin(id string, pinned bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.find(id).Pinned = pinned
}

// live is whether a post is there and not deleted.
func (f *fakeHistoryTable) live(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	post := f.find(id)

	return post != nil && post.DeleteAt == 0
}

// deletePost is Mattermost's delete: the post, and every reply when it is a
// root, and the deleted posts' file rows, soft.
func (f *fakeHistoryTable) deletePost(id string, at int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.deletes = append(f.deletes, id)
	gone := map[string]bool{}
	for _, post := range f.posts {
		if post.DeleteAt == 0 && (post.ID == id || post.RootID == id) {
			post.DeleteAt = at
			gone[post.ID] = true
		}
	}
	// Mattermost soft-deletes the file rows of the post it was asked to
	// delete; its replies' rows stay as they are.
	for _, file := range f.stored {
		if file.PostID == id {
			file.DeleteAt = at
		}
	}

	return nil
}

func (f *fakeHistoryTable) channels(context.Context) ([]historyChannel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]historyChannel{}, f.chans...), nil
}

func (f *fakeHistoryTable) resolveLine(_ context.Context, team, channel string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	var ids []string
	for _, c := range f.chans {
		if c.TeamName != "" && c.TeamDeleteAt == 0 && strings.EqualFold(c.TeamName, team) && strings.EqualFold(c.Name, channel) {
			ids = append(ids, c.ID)
		}
	}

	return ids, nil
}

func (f *fakeHistoryTable) oldPosts(_ context.Context, channelID string, cutoff int64, after historyCursor, limit int) ([]historyPost, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	var posts []historyPost
	for _, post := range f.posts {
		if post.ChannelID != channelID || post.DeleteAt != 0 || post.Pinned || post.CreateAt >= cutoff {
			continue
		}
		if post.CreateAt < after.CreateAt || (post.CreateAt == after.CreateAt && post.ID <= after.PostID) {
			continue
		}
		posts = append(posts, historyPost{ID: post.ID, ChannelID: channelID, RootID: post.RootID, CreateAt: post.CreateAt})
	}
	sort.Slice(posts, func(i, j int) bool {
		if posts[i].CreateAt != posts[j].CreateAt {
			return posts[i].CreateAt < posts[j].CreateAt
		}

		return posts[i].ID < posts[j].ID
	})
	if len(posts) > limit {
		posts = posts[:limit]
	}

	return posts, nil
}

func (f *fakeHistoryTable) threadRows(_ context.Context, channelID string, cutoff int64, threads []string) ([]historyPost, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	wanted := map[string]bool{}
	for _, thread := range threads {
		wanted[thread] = true
	}

	var rows []historyPost
	newer := map[string]historyPost{}
	for _, post := range f.posts {
		if post.ChannelID != channelID || post.DeleteAt != 0 || !(wanted[post.ID] || wanted[post.RootID]) {
			continue
		}
		if post.CreateAt < cutoff || post.Pinned {
			rows = append(rows, *post)
			continue
		}
		// One newer post a thread, the one with the smallest id, as the
		// SQL's DISTINCT ON picks.
		if kept, found := newer[post.thread()]; !found || post.ID < kept.ID {
			newer[post.thread()] = *post
		}
	}
	for _, post := range newer {
		rows = append(rows, post)
	}

	return rows, nil
}

func (f *fakeHistoryTable) oldCount(_ context.Context, channelID string, cutoff int64) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	count := 0
	for _, post := range f.posts {
		if post.ChannelID == channelID && post.DeleteAt == 0 && !post.Pinned && post.CreateAt < cutoff {
			count++
		}
	}

	return count, nil
}

// author is who wrote a post.
func (f *fakeHistoryTable) author(id string) string {
	if author, found := f.authors[id]; found {
		return author
	}

	return "uid-alice"
}

func (f *fakeHistoryTable) newestPost(_ context.Context, except string, until int64) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	newest := int64(0)
	for _, post := range f.posts {
		if post.DeleteAt == 0 && f.author(post.ID) != except && post.CreateAt <= until && post.CreateAt > newest {
			newest = post.CreateAt
		}
	}

	return newest, nil
}

func (f *fakeHistoryTable) recheck(_ context.Context, step historyStep, cutoff int64) (historyRecheck, error) {
	if f.beforeRecheck != nil {
		f.beforeRecheck(step)
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	f.rechecks++
	var now historyRecheck
	post := f.find(step.PostID)
	if post == nil {
		return now, nil
	}
	now = historyRecheck{Found: true, DeleteAt: post.DeleteAt, Pinned: post.Pinned, CreateAt: post.CreateAt}
	for _, other := range f.posts {
		if other.DeleteAt != 0 {
			continue
		}
		if other.RootID == step.PostID && (other.CreateAt >= cutoff || other.Pinned) {
			now.RepliesBlock = true
		}
		if (other.ID == step.Thread || other.RootID == step.Thread) && other.Pinned {
			now.ThreadPinned = true
		}
	}

	return now, nil
}

func (f *fakeHistoryTable) files(_ context.Context, postIDs []string) ([]historyFile, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	wanted := map[string]bool{}
	for _, id := range postIDs {
		wanted[id] = true
	}

	var files []historyFile
	for _, file := range f.stored {
		if file.DeleteAt == 0 && wanted[file.PostID] {
			files = append(files, file.historyFile)
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].ID < files[j].ID })

	return files, nil
}

func (f *fakeHistoryTable) pathsInUse(_ context.Context, paths []string, own []string) (map[string]bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.inUseReads++
	if f.inUseFails != nil {
		return nil, f.inUseFails
	}

	mine := map[string]bool{}
	for _, id := range own {
		mine[id] = true
	}

	used := map[string]bool{}
	for _, path := range paths {
		for _, file := range f.stored {
			if mine[file.ID] || (file.Path != path && file.Thumbnail != path && file.Preview != path) {
				continue
			}
			if file.PostID == "" {
				if file.DeleteAt == 0 {
					used[path] = true
				}

				continue
			}
			if post := f.find(file.PostID); post != nil && post.DeleteAt == 0 {
				used[path] = true
			}
		}
	}

	return used, nil
}
