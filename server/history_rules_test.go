package main

import (
	"sort"
	"testing"

	"github.com/stretchr/testify/require"
)

// The rules for which message goes, over a fake post table. The cutoff is
// 1000: 500 is old, 1500 is newer than the cutoff.
const (
	ruleCutoff = 1000
	ruleOld    = 500
	ruleNew    = 1500
)

func rulePost(id, root string, at int64, pinned bool) historyPost {
	return historyPost{ID: id, ChannelID: "ch-town", RootID: root, CreateAt: at, Pinned: pinned}
}

// ruleOutcome is what becomes of every post: the ids deleted by a delete of
// their own, the ids that go with their root, and the ids kept for a pin and
// under a newer reply.
type ruleOutcome struct {
	deleted    []string
	withRoot   []string
	keptPinned []string
	keptNewer  []string
}

func outcomeOf(rows []historyPost, keepThreads bool) ruleOutcome {
	fates, steps := historyFates(rows, historyRules{Cutoff: ruleCutoff, KeepPinnedThreads: keepThreads})

	out := ruleOutcome{}
	for id, fate := range fates {
		switch fate {
		case fateDelete:
			out.deleted = append(out.deleted, id)
			if steps[id].Root {
				out.withRoot = append(out.withRoot, steps[id].Takes...)
			}
		case fateKeptPinned:
			out.keptPinned = append(out.keptPinned, id)
		case fateKeptNewer:
			out.keptNewer = append(out.keptNewer, id)
		}
	}
	for _, list := range [][]string{out.deleted, out.withRoot, out.keptPinned, out.keptNewer} {
		sort.Strings(list)
	}

	return out
}

func TestTheRulesOverAFakePostTable(t *testing.T) {
	type rulesCase struct {
		name        string
		rows        []historyPost
		keepThreads bool
		want        ruleOutcome
	}

	cases := []rulesCase{
		{
			name:        "an old message on its own goes; a newer one stays",
			rows:        []historyPost{rulePost("old", "", ruleOld, false), rulePost("new", "", ruleNew, false)},
			keepThreads: true,
			want:        ruleOutcome{deleted: []string{"old"}},
		},
		{
			name:        "an old pinned message stays, and is not counted as kept: it never was going",
			rows:        []historyPost{rulePost("pin", "", ruleOld, true)},
			keepThreads: true,
			want:        ruleOutcome{},
		},
		{
			name: "an old root whose replies are all old and unpinned goes in one delete, taking them",
			rows: []historyPost{
				rulePost("root", "", ruleOld, false),
				rulePost("r1", "root", ruleOld+1, false),
				rulePost("r2", "root", ruleOld+2, false),
			},
			keepThreads: true,
			want:        ruleOutcome{deleted: []string{"root"}, withRoot: []string{"r1", "r2"}},
		},
		{
			name: "a pinned root keeps its whole thread with the thread rule on",
			rows: []historyPost{
				rulePost("root", "", ruleOld, true),
				rulePost("r1", "root", ruleOld+1, false),
				rulePost("r2", "root", ruleOld+2, false),
			},
			keepThreads: true,
			want:        ruleOutcome{keptPinned: []string{"r1", "r2"}},
		},
		{
			name: "a pinned root stays with the thread rule off, and its old replies go one by one",
			rows: []historyPost{
				rulePost("root", "", ruleOld, true),
				rulePost("r1", "root", ruleOld+1, false),
				rulePost("r2", "root", ruleOld+2, false),
			},
			keepThreads: false,
			want:        ruleOutcome{deleted: []string{"r1", "r2"}},
		},
		{
			name: "a pinned reply under an old root keeps every old sibling and the root, with the thread rule on",
			rows: []historyPost{
				rulePost("root", "", ruleOld, false),
				rulePost("r1", "root", ruleOld+1, false),
				rulePost("pinned", "root", ruleOld+2, true),
				rulePost("r3", "root", ruleOld+3, false),
			},
			keepThreads: true,
			want:        ruleOutcome{keptPinned: []string{"r1", "r3", "root"}},
		},
		{
			name: "a pinned reply under an old root keeps the root, with the thread rule off; the other old replies go",
			rows: []historyPost{
				rulePost("root", "", ruleOld, false),
				rulePost("r1", "root", ruleOld+1, false),
				rulePost("pinned", "root", ruleOld+2, true),
				rulePost("r3", "root", ruleOld+3, false),
			},
			keepThreads: false,
			want:        ruleOutcome{deleted: []string{"r1", "r3"}, keptPinned: []string{"root"}},
		},
		{
			name: "a newer reply under an old root keeps the root; the old replies go",
			rows: []historyPost{
				rulePost("root", "", ruleOld, false),
				rulePost("r1", "root", ruleOld+1, false),
				rulePost("fresh", "root", ruleNew, false),
			},
			keepThreads: true,
			want:        ruleOutcome{deleted: []string{"r1"}, keptNewer: []string{"root"}},
		},
		{
			name: "a newer pinned reply keeps the whole thread with the thread rule on",
			rows: []historyPost{
				rulePost("root", "", ruleOld, false),
				rulePost("r1", "root", ruleOld+1, false),
				rulePost("fresh", "root", ruleNew, true),
			},
			keepThreads: true,
			want:        ruleOutcome{keptPinned: []string{"r1", "root"}},
		},
		{
			name: "a deleted pinned reply keeps nothing",
			rows: []historyPost{
				rulePost("root", "", ruleOld, false),
				rulePost("r1", "root", ruleOld+1, false),
				{ID: "gone", ChannelID: "ch-town", RootID: "root", CreateAt: ruleOld + 2, Pinned: true, DeleteAt: 9},
			},
			keepThreads: true,
			want:        ruleOutcome{deleted: []string{"root"}, withRoot: []string{"r1"}},
		},
		{
			name: "an old reply under a newer root goes on its own",
			rows: []historyPost{
				rulePost("root", "", ruleNew, false),
				rulePost("r1", "root", ruleOld, false),
			},
			keepThreads: true,
			want:        ruleOutcome{deleted: []string{"r1"}},
		},
		{
			name: "a reply whose root is already gone goes on its own",
			rows: []historyPost{
				rulePost("r1", "gone-root", ruleOld, false),
			},
			keepThreads: true,
			want:        ruleOutcome{deleted: []string{"r1"}},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			require.Equal(t, c.want, outcomeOf(c.rows, c.keepThreads))
		})
	}
}

// A root's delete counts its replies with it, once, whichever page each is
// read in: the replies read in a later page add nothing.
func TestARootAndItsRepliesAreCountedOnceAcrossPages(t *testing.T) {
	rows := []historyPost{
		rulePost("root", "", ruleOld, false),
		rulePost("r1", "root", ruleOld+1, false),
		rulePost("r2", "root", ruleOld+2, false),
	}
	rules := historyRules{Cutoff: ruleCutoff, KeepPinnedThreads: true}

	first, kept := planHistoryPage([]string{"root"}, rows, rules)
	require.Equal(t, []historyStep{{PostID: "root", Thread: "root", Root: true, Takes: []string{"r1", "r2"}}}, first)
	require.Equal(t, historyKept{}, kept)

	second, kept := planHistoryPage([]string{"r1", "r2"}, rows, rules)
	require.Empty(t, second)
	require.Equal(t, historyKept{}, kept)
}

func TestAPageCountsWhatStaysOnce(t *testing.T) {
	rows := []historyPost{
		rulePost("root", "", ruleOld, false),
		rulePost("r1", "root", ruleOld+1, false),
		rulePost("fresh", "root", ruleNew, false),
		rulePost("lone", "", ruleOld, false),
	}

	steps, kept := planHistoryPage([]string{"root", "r1", "lone"}, rows, historyRules{Cutoff: ruleCutoff, KeepPinnedThreads: true})
	require.Equal(t, []historyStep{{PostID: "r1", Thread: "root"}, {PostID: "lone", Thread: "lone", Root: true, Takes: []string{}}}, steps)
	require.Equal(t, historyKept{Newer: 1}, kept)
}

// Right before each delete the post is read again; it goes only if it still
// may.
func TestTheRecheckBeforeEachDelete(t *testing.T) {
	root := historyStep{PostID: "root", Thread: "root", Root: true}
	reply := historyStep{PostID: "r1", Thread: "root"}
	fine := historyRecheck{Found: true, CreateAt: ruleOld}
	on := historyRules{Cutoff: ruleCutoff, KeepPinnedThreads: true}
	off := historyRules{Cutoff: ruleCutoff, KeepPinnedThreads: false}

	require.True(t, historyRecheckPasses(root, fine, on))
	require.True(t, historyRecheckPasses(reply, fine, on))

	gone := fine
	gone.Found = false
	require.False(t, historyRecheckPasses(reply, gone, on), "a post no longer there")

	deleted := fine
	deleted.DeleteAt = 7
	require.False(t, historyRecheckPasses(reply, deleted, on), "deleted already")

	pinned := fine
	pinned.Pinned = true
	require.False(t, historyRecheckPasses(reply, pinned, off), "pinned since the read")
	require.False(t, historyRecheckPasses(root, pinned, off))

	edited := fine
	edited.CreateAt = ruleNew
	require.False(t, historyRecheckPasses(reply, edited, on), "not older than the cutoff")

	blocked := fine
	blocked.RepliesBlock = true
	require.False(t, historyRecheckPasses(root, blocked, off), "a root with a newer or pinned reply")
	require.True(t, historyRecheckPasses(reply, blocked, off), "only a root's delete takes replies")

	threadPinned := fine
	threadPinned.ThreadPinned = true
	require.False(t, historyRecheckPasses(reply, threadPinned, on), "something pinned in the thread, the thread rule on")
	require.True(t, historyRecheckPasses(reply, threadPinned, off), "the thread rule off")
}
