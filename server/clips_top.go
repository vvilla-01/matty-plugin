package main

import (
	"errors"
	"math"
	"slices"
	"sort"
)

// Keep the 3 most upvoted clips (KeepTopClips). The clips document holds the
// ranking itself, in Top, so that every node agrees on which clips are kept
// and a failed lookup on one node can never get a kept clip deleted. Whether
// a clip is kept is decided by the document alone: a clip whose id is in Top
// never expires, whatever the setting says now. The setting decides only what
// the recompute does: on, it ranks; off, it lets every kept clip go.

// keepTopClips is how many clips are kept. Not a setting.
const keepTopClips = 3

// topLeftGraceMs is how long a clip that leaves the top is kept at least.
const topLeftGraceMs = retentionGraceMs

// topMark is one kept clip, in rank order in clipsDoc.Top: its id, and when it
// came into the top, which stays as it is while it stays there.
type topMark struct {
	ID    string `json:"id"`
	Since int64  `json:"since"`
}

// clipClock says when each clip of one document goes: how long clips are kept
// as of now, and which clips the document keeps, by id, with their rank from
// 1. Built once per document by clipClockOf. A clock of a document with
// nothing kept, and no clip that has left the top, gives exactly the times
// the retention alone gives.
type clipClock struct {
	rec retentionRecord
	top map[string]int
}

// clipClockOf is the clock of a document as it stands, with the retention set
// to cfgDays.
func clipClockOf(doc *clipsDoc, cfgDays int, now int64) clipClock {
	return clipClock{rec: effectiveRetention(doc.Retention, cfgDays, now), top: topRanks(doc)}
}

// topRanks is the rank of each clip the document keeps, from 1.
func topRanks(doc *clipsDoc) map[string]int {
	if doc == nil || len(doc.Top) == 0 {
		return nil
	}

	ranks := make(map[string]int, len(doc.Top))
	for i, mark := range doc.Top {
		ranks[mark.ID] = i + 1
	}

	return ranks
}

// rank is the clip's place among the kept ones, or 0.
func (clock clipClock) rank(clipID string) int {
	return clock.top[clipID]
}

// clipExpiresAt is when a clip goes: never (math.MaxInt64) while the document
// keeps it; otherwise at its usual time by the retention, or a day after it
// left the top, whichever comes last.
func clipExpiresAt(entry *clipEntry, clock clipClock) int64 {
	if clock.rank(entry.ID) > 0 {
		return math.MaxInt64
	}

	expires := clipRetentionExpiresAt(entry.CreatedAt, clock.rec)
	if entry.TopLeft > 0 {
		expires = max(expires, entry.TopLeft+topLeftGraceMs)
	}

	return expires
}

// shownExpiresAt is when a clip goes as readers are told it: 0 for a clip
// that does not go by age.
func shownExpiresAt(entry *clipEntry, clock clipClock) int64 {
	expires := clipExpiresAt(entry, clock)
	if expires == math.MaxInt64 {
		return 0
	}

	return expires
}

// recomputeTop works out which clips the document keeps, and says whether
// that changed the document. It runs inside every clips write, beside Best
// Clipper.
//
// Ids no longer among the clips go from Top first, the others closing up,
// whatever else happens. Off, every kept clip leaves, nobody waited for.
// On, the clips are ranked only while everybody in the document is known, as
// Best Clipper is; until then the ranking stands.
//
// A clip that leaves gets TopLeft = now, once, at that moment; one that comes
// back gets TopLeft = 0. Since is when a clip came in, unchanged while it
// stays. Nothing is written when the ordered ids do not change.
func recomputeTop(doc *clipsDoc, on bool, counts clipVerdicts, rec retentionRecord, now int64) bool {
	changed := false

	present := doc.Top[:0:0]
	for _, mark := range doc.Top {
		if doc.clip(mark.ID) != nil {
			present = append(present, mark)
		}
	}
	if len(present) != len(doc.Top) {
		doc.Top, changed = present, true
	}
	if len(doc.Top) == 0 {
		doc.Top = nil
	}

	if !on {
		if len(doc.Top) == 0 {
			return changed
		}

		for _, mark := range doc.Top {
			doc.clip(mark.ID).TopLeft = now
		}
		doc.Top = nil

		return true
	}

	for _, userID := range clipPeopleOf(doc) {
		if !counts.known(userID) {
			return changed
		}
	}

	ranked := rankTop(doc, counts.eligible, clipClock{rec: rec, top: topRanks(doc)}, now)
	if slices.EqualFunc(ranked, doc.Top, func(id string, mark topMark) bool { return id == mark.ID }) {
		return changed
	}

	before := map[string]topMark{}
	for _, mark := range doc.Top {
		before[mark.ID] = mark
	}

	next := make([]topMark, 0, len(ranked))
	for _, id := range ranked {
		mark, stayed := before[id]
		if !stayed {
			mark = topMark{ID: id, Since: now}
			doc.clip(id).TopLeft = 0
		}
		delete(before, id)
		next = append(next, mark)
	}
	for id := range before {
		doc.clip(id).TopLeft = now
	}

	doc.Top = next
	if len(doc.Top) == 0 {
		doc.Top = nil
	}

	return true
}

// rankTop is the ids of the clips to keep, best first: of every clip not past
// its time by clock, the document as it stands before this recompute, those
// with at least one upvote people see. Most upvotes first; among equals, the
// clips already kept, in their order; then the clip whose latest upvote among
// those counted is earliest; then the older clip; then the smaller id.
// Reports play no part.
func rankTop(doc *clipsDoc, counts func(string) bool, clock clipClock, now int64) []string {
	type candidate struct {
		id        string
		up        int
		was       int
		reachedAt int64
		createdAt int64
	}

	candidates := []candidate{}
	for i := range doc.Clips {
		entry := &doc.Clips[i]
		if now >= clipExpiresAt(entry, clock) {
			continue
		}

		up, reachedAt := 0, int64(0)
		for voter, at := range entry.Voters {
			if voter != entry.ClipperID && counts(voter) {
				up++
				reachedAt = max(reachedAt, at)
			}
		}
		if up < 1 {
			continue
		}

		was := clock.rank(entry.ID)
		if was == 0 {
			was = math.MaxInt
		}

		candidates = append(candidates, candidate{id: entry.ID, up: up, was: was, reachedAt: reachedAt, createdAt: entry.CreatedAt})
	}

	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		switch {
		case a.up != b.up:
			return a.up > b.up
		case a.was != b.was:
			return a.was < b.was
		case a.reachedAt != b.reachedAt:
			return a.reachedAt < b.reachedAt
		case a.createdAt != b.createdAt:
			return a.createdAt < b.createdAt
		default:
			return a.id < b.id
		}
	})

	ids := make([]string, 0, keepTopClips)
	for _, c := range candidates[:min(len(candidates), keepTopClips)] {
		ids = append(ids, c.id)
	}

	return ids
}

// keepTopChanged is the setting saved changed: the clips document is worked
// out again now, on every node, rather than at the next write, so that the
// ranking appears, or every kept clip starts its day, at once. In the
// background, because the configuration hook holds up Save. Before
// startClips, and after stopClips, it does nothing.
func (p *Plugin) keepTopChanged() {
	s := p.clips()

	s.runLock.Lock()
	if !s.running {
		s.runLock.Unlock()

		return
	}
	s.background.Add(1)
	s.runLock.Unlock()

	p.goSafely("working out the kept clips again", func() {
		defer s.background.Done()

		if err := p.recomputeBestClipper(s.now()); err != nil && !errors.Is(err, errClipsHalted) {
			p.API.LogWarn("Could not work out the kept clips again after the setting changed", "error", err.Error())
		}
	})
}
