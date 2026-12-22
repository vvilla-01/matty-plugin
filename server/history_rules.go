package main

import "sort"

// Which message goes, as pure functions over rows of the Posts table, so
// that every rule is tested without a database (history_rules_test.go) and
// the SQL only has to hand over the right rows (history_store.go).
//
// Mattermost's delete hides a message from everybody, and deleting a root
// deletes every reply under it with it. So:
//
//   - A message older than the cutoff goes, unless it is pinned.
//   - With "keep a thread whole" on (the default), nothing in a thread goes
//     while its root or any reply in it is pinned.
//   - A root goes only when every reply under it is older than the cutoff and
//     not pinned, since its delete takes them all. Otherwise it stays, and
//     its old replies go one by one.

// historyPost is a row of the Posts table, as far as the rules need it.
type historyPost struct {
	ID        string
	ChannelID string
	RootID    string
	CreateAt  int64
	DeleteAt  int64
	Pinned    bool
}

// thread is the id of the post's thread: its root's id, or its own for a
// root.
func (p historyPost) thread() string {
	if p.RootID == "" {
		return p.ID
	}

	return p.RootID
}

// historyRules are the two things a post's fate depends on besides the
// posts: the cutoff, in milliseconds (older than it is old), and whether a
// pinned message keeps its whole thread.
type historyRules struct {
	Cutoff            int64
	KeepPinnedThreads bool
}

// historyFate is what becomes of an old message that is not pinned.
type historyFate int

const (
	// fateStays is a message the rules never look at: newer than the cutoff,
	// pinned, or deleted already.
	fateStays historyFate = iota

	// fateDelete goes by a delete of its own.
	fateDelete

	// fateWithRoot goes with its root's delete.
	fateWithRoot

	// fateKeptPinned stays because of a pinned message: its thread's, or,
	// for a root, a pinned reply its delete would take.
	fateKeptPinned

	// fateKeptNewer is a root that stays because a reply under it is newer
	// than the cutoff.
	fateKeptNewer
)

// historyStep is one delete: a post, and for a root, the replies its delete
// takes with it.
type historyStep struct {
	PostID string
	Thread string
	Root   bool
	Takes  []string
}

// historyFates is the fate of every live post in rows, and the step of each
// that goes by a delete of its own.
func historyFates(rows []historyPost, rules historyRules) (map[string]historyFate, map[string]historyStep) {
	threads := map[string][]historyPost{}
	for _, row := range rows {
		if row.DeleteAt != 0 {
			continue
		}
		threads[row.thread()] = append(threads[row.thread()], row)
	}

	fates := map[string]historyFate{}
	steps := map[string]historyStep{}
	old := func(row historyPost) bool { return row.CreateAt < rules.Cutoff }

	for thread, posts := range threads {
		var root *historyPost
		var replies []historyPost
		pinned := false
		blocked := false
		for i := range posts {
			post := posts[i]
			pinned = pinned || post.Pinned
			if post.RootID == "" && post.ID == thread {
				root = &posts[i]
				continue
			}
			replies = append(replies, post)
			blocked = blocked || post.Pinned || !old(post)
		}

		for _, post := range posts {
			fates[post.ID] = fateStays
		}

		if rules.KeepPinnedThreads && pinned {
			for _, post := range posts {
				if old(post) && !post.Pinned {
					fates[post.ID] = fateKeptPinned
				}
			}

			continue
		}

		if root != nil && old(*root) && !root.Pinned {
			if !blocked {
				takes := make([]string, 0, len(replies))
				for _, reply := range replies {
					takes = append(takes, reply.ID)
					fates[reply.ID] = fateWithRoot
				}
				sort.Strings(takes)
				fates[root.ID] = fateDelete
				steps[root.ID] = historyStep{PostID: root.ID, Thread: thread, Root: true, Takes: takes}

				continue
			}

			fates[root.ID] = fateKeptNewer
			for _, reply := range replies {
				if reply.Pinned {
					fates[root.ID] = fateKeptPinned
				}
			}
		}

		for _, reply := range replies {
			if old(reply) && !reply.Pinned {
				fates[reply.ID] = fateDelete
				steps[reply.ID] = historyStep{PostID: reply.ID, Thread: thread}
			}
		}
	}

	return fates, steps
}

// historyKept counts the old messages that stay, by why.
type historyKept struct {
	Pinned int `json:"pinned"`
	Newer  int `json:"newer"`
}

// planHistoryPage is what becomes of the posts of one page, in the page's
// order: the deletes, and how many stay and why. rows are the posts of the
// page's threads that the rules need (history_store.go says which). A post
// that goes with its root is counted with its root's step, whichever page
// that is in, so every message is counted once over a whole pass.
func planHistoryPage(page []string, rows []historyPost, rules historyRules) ([]historyStep, historyKept) {
	fates, steps := historyFates(rows, rules)

	var planned []historyStep
	var kept historyKept
	for _, id := range page {
		switch fates[id] {
		case fateDelete:
			planned = append(planned, steps[id])
		case fateKeptPinned:
			kept.Pinned++
		case fateKeptNewer:
			kept.Newer++
		}
	}

	return planned, kept
}

// historyRecheck is a post as it is right before its delete, read again from
// the master.
type historyRecheck struct {
	Found    bool
	DeleteAt int64
	Pinned   bool
	CreateAt int64

	// RepliesBlock is a live reply under the post newer than the cutoff, or
	// pinned: for a root, a reason to stay.
	RepliesBlock bool

	// ThreadPinned is the post's thread's root, or any live reply in it,
	// pinned.
	ThreadPinned bool
}

// historyRecheckPasses is whether a step may still go: not deleted, not
// pinned and older than the cutoff; for a root, no reply newer than the
// cutoff or pinned; with whole threads kept, nothing pinned in its thread.
func historyRecheckPasses(step historyStep, now historyRecheck, rules historyRules) bool {
	if !now.Found || now.DeleteAt != 0 || now.Pinned || now.CreateAt >= rules.Cutoff {
		return false
	}
	if step.Root && now.RepliesBlock {
		return false
	}

	return !(rules.KeepPinnedThreads && now.ThreadPinned)
}
