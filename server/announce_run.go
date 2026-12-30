package main

import (
	"context"
	"strconv"
	"sync"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
)

// When announcements post (announce.go). Every node runs one loop, from
// activation to deactivation, that wakes a couple of seconds after each
// minute begins and, while Post announcements is on, looks at every
// announcement that is not paused:
//
//   - The times it was due are those from the latest of its dueFrom, the
//     moment Post announcements was last switched on, and a week ago, up to
//     now.
//   - Each is claimed before anything is done with it, with an atomic write
//     of announce_sent_<id>_<unix> that only the first writer wins, so of
//     several nodes, or a node and its own next minute, only one acts on it.
//   - The newest, while under 6 hours late, is posted; any other, or one 6
//     hours late or more, is recorded as missed.
//
// Every minute, whether Post announcements is on or off, each copy claimed
// over 10 minutes ago and still not posted, because the node posting it
// stopped, is recorded as missed, with a note saying so, paused
// announcements' included.
//
// A post that fails is recorded in the history and not tried again: at most
// once, as birthdays are. Once a day the loop also removes the pictures
// uploaded for cards that nothing uses any more (announce_images.go).

const (
	// announceLateMost is how late a time may be and still post.
	announceLateMost = 6 * time.Hour

	// announceLookBack is how far back a pass looks for times it missed.
	announceLookBack = 7 * 24 * time.Hour

	// announceClaimKept is how long a claim is kept: longer than the look
	// back, so a time is never claimed twice.
	announceClaimKept = 30 * 24 * time.Hour

	// announceLateFrom is how late a copy is before the history calls it late.
	announceLateFrom = 2 * time.Minute

	// announceWakeAfter is how far into each minute the loop wakes.
	announceWakeAfter = 2 * time.Second

	// announceClaimStale is how long a copy may stay claimed before a pass
	// takes the node that claimed it to have stopped. Longer than any pass
	// takes, so a copy another node is still posting is left alone.
	announceClaimStale = 10 * time.Minute
)

type announceRuntime struct {
	mu sync.Mutex

	// The loop, while it runs.
	cancel context.CancelFunc
	done   chan struct{}

	// handled is, per announcement, the newest time this node is done with
	// (posted, missed, or claimed elsewhere), so a pass does not claim it
	// again.
	handled map[string]int64

	// unanswered is, per announcement, whether a claim met a store that did
	// not answer and nothing has answered since, so the warning is logged
	// once.
	unanswered map[string]bool

	// swept is the UTC day this node last looked at sweeping the pictures.
	swept string

	// appsSettled is whether the list has had the ready-made announcement
	// (announce_apps.go), so that it is not looked for every minute.
	appsSettled bool

	// What tests replace.
	now func() time.Time

	// Test posts, per admin.
	tests *rateLimiter
}

func (p *Plugin) announcer() *announceRuntime {
	p.announceOnce.Do(func() {
		p.announceState = &announceRuntime{
			handled:    map[string]int64{},
			unanswered: map[string]bool{},
			now:        time.Now,
			tests:      newRateLimiter(10, time.Minute),
		}
	})

	return p.announceState
}

// startAnnouncements starts this node's loop, from OnActivate.
func (p *Plugin) startAnnouncements() {
	r := p.announcer()

	r.mu.Lock()
	if r.cancel != nil {
		r.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	r.cancel, r.done = cancel, done
	r.mu.Unlock()

	p.goSafely("posting announcements", func() {
		defer close(done)
		p.announceLoop(ctx)
	})
}

// stopAnnouncements ends the loop, waiting a while for a pass under way.
func (p *Plugin) stopAnnouncements() {
	r := p.announcer()

	r.mu.Lock()
	cancel, done := r.cancel, r.done
	r.cancel, r.done = nil, nil
	r.mu.Unlock()

	if cancel == nil {
		return
	}
	cancel()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
	}
}

func (p *Plugin) announceLoop(ctx context.Context) {
	r := p.announcer()

	// Before the first minute is over, so that the list has it from the start.
	passSafely(ctx, p.API, "adding the announcement of the Matty apps", 0, func() {
		p.addAppsAnnouncement(r.now())
	})

	for {
		now := r.now()
		wait := now.Truncate(time.Minute).Add(time.Minute + announceWakeAfter).Sub(now)

		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}

		passSafely(ctx, p.API, "posting announcements", loopPanicPause, func() {
			p.addAppsAnnouncement(r.now())
			p.announcePass(r.now())
		})
	}
}

// announcePass is one minute's work: posting what is due and, once a day,
// sweeping the pictures nothing uses (announce_images.go).
func (p *Plugin) announcePass(now time.Time) {
	p.announceTick(now)
	if p.announceSweepDue(now) {
		p.sweepAnnounceImages(now)
	}
}

// announcementsChanged notes when Post announcements is switched on, so a
// time that passed while it was off is never posted late.
func (p *Plugin) announcementsChanged(previous, cfg *configuration) {
	if previous == nil || previous.EnableAnnouncements || !cfg.EnableAnnouncements {
		return
	}

	now := p.announcer().now()
	if appErr := p.API.KVSet(kvAnnounceOnSince, []byte(strconv.FormatInt(now.UnixMilli(), 10))); appErr != nil {
		p.API.LogWarn("Could not note when announcements were switched on", "error", appErr.Error())
	}
}

// announceOnSince is when Post announcements was last switched on, in
// milliseconds, or 0, and false when the store did not answer.
func (p *Plugin) announceOnSince() (int64, bool) {
	raw, appErr := p.API.KVGet(kvAnnounceOnSince)
	if appErr != nil {
		return 0, false
	}
	if len(raw) == 0 {
		return 0, true
	}

	since, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil {
		return 0, true
	}

	return since, true
}

// announceSentKey is the claim on one time an announcement was due.
func announceSentKey(id string, due time.Time) string {
	return kvAnnounceSentPrefix + id + "_" + strconv.FormatInt(due.Unix(), 10)
}

// claimAnnouncement is whether this node won the time due, through an
// atomic write that only succeeds while nobody has made it, and whether the
// store answered at all.
func (p *Plugin) claimAnnouncement(id string, due time.Time) (won, answered bool) {
	written, appErr := p.API.KVSetWithOptions(announceSentKey(id, due), []byte("1"), model.PluginKVSetOptions{
		Atomic:          true,
		OldValue:        nil,
		ExpireInSeconds: int64(announceClaimKept / time.Second),
	})

	return appErr == nil && written, appErr == nil
}

// announceDue is the times a pass looks at for a, oldest first.
func announceDue(a *announcement, onSince int64, now time.Time) []time.Time {
	plan, err := a.Schedule.plan()
	if err != nil {
		return nil
	}

	from := now.Add(-announceLookBack)
	for _, ms := range []int64{a.DueFrom, onSince} {
		if at := time.UnixMilli(ms); ms > 0 && at.After(from) {
			from = at
		}
	}

	return plan.between(from, now)
}

// announceTick is one pass of the loop.
func (p *Plugin) announceTick(now time.Time) {
	ids, err := p.announceIDs()
	if err != nil {
		return
	}

	// Copies a stopped node left claimed are recorded whether announcements
	// are on or off, and whether each is paused or not.
	for _, id := range ids {
		p.recordStoppedCopies(id, now)
	}

	if !p.getConfiguration().EnableAnnouncements {
		return
	}
	onSince, ok := p.announceOnSince()
	if !ok {
		return
	}

	r := p.announcer()
	for _, id := range ids {
		a, err := p.loadAnnouncement(id)
		if err != nil || a == nil || a.Paused {
			continue
		}

		r.mu.Lock()
		handled := r.handled[id]
		r.mu.Unlock()

		times := announceDue(a, onSince, now)
		for i, due := range times {
			if due.UnixMilli() <= handled {
				continue
			}

			// A store that does not answer leaves this time for the next
			// pass to claim.
			won, answered := p.claimAnnouncement(id, due)
			r.mu.Lock()
			warn := !answered && !r.unanswered[id]
			if answered {
				delete(r.unanswered, id)
			} else {
				r.unanswered[id] = true
			}
			r.mu.Unlock()
			if warn {
				p.API.LogWarn("Could not claim an announcement's time, so it is tried again next minute", "announcement", id, "due", due.UTC().Format(time.RFC3339))
			}
			if !answered {
				break
			}

			if won {
				late := now.Sub(due)
				switch {
				case i == len(times)-1 && late < announceLateMost:
					how := copyScheduled
					if late >= announceLateFrom {
						how = copyLate
					}
					p.postAnnouncement(a, due, how, now)
				default:
					p.recordMissed(a, due, now)
				}
			}

			handled = due.UnixMilli()
		}

		r.mu.Lock()
		if handled > r.handled[id] {
			r.handled[id] = handled
		}
		r.mu.Unlock()
	}
}

// recordMissed puts a time that was not posted in the history.
func (p *Plugin) recordMissed(a *announcement, due, now time.Time) {
	line := announceCopy{At: now.UnixMilli(), For: due.UnixMilli(), State: copyMissed, Note: copyMissedText}

	if err := p.changeHistory(a.ID, func(copies []announceCopy) []announceCopy {
		return append([]announceCopy{line}, copies...)
	}); err != nil {
		p.API.LogWarn("Could not record a missed announcement", "announcement", a.ID)
	}
	p.API.LogWarn("An announcement was not posted, because it was over 6 hours late", "announcement", a.ID, "due", due.UTC().Format(time.RFC3339))
}

// stoppedCopy is whether c was claimed long enough ago that the node posting
// it must have stopped.
func stoppedCopy(c announceCopy, now time.Time) bool {
	return c.State == copyClaimed && now.Sub(time.UnixMilli(c.At)) >= announceClaimStale
}

// recordStoppedCopies records as missed each copy of id claimed and never
// posted, so the history shows what a node that stopped mid-pass left.
func (p *Plugin) recordStoppedCopies(id string, now time.Time) {
	copies, err := p.announceHistory(id)
	if err != nil {
		return
	}

	stopped := false
	for _, c := range copies {
		stopped = stopped || stoppedCopy(c, now)
	}
	if !stopped {
		return
	}

	if err := p.changeHistory(id, func(copies []announceCopy) []announceCopy {
		for i := range copies {
			if stoppedCopy(copies[i], now) {
				copies[i].State, copies[i].Note = copyMissed, copyStoppedText
			}
		}

		return copies
	}); err != nil {
		p.API.LogWarn("Could not record an announcement’s stopped copies", "announcement", id)
		return
	}
	p.API.LogWarn("An announcement’s copy was claimed but never posted, because the server stopped", "announcement", id)
}
