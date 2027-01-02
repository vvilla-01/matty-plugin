package main

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"layeh.com/gumble/gumble"
)

// Who is in voice comes from Mumble and a plan from the plugin's own store, so
// neither waits for Broadcast Box, which may take httpTimeout to answer. The
// running poller, in a test's own time.

// heldWorld is the golden scene with its poller running, and a Broadcast Box
// that answers only while it is not held.
type heldWorld struct {
	*goldenScene
	client *gumble.Client
	epoch  uint64

	lock   sync.Mutex
	pushed int
	asked  int
	held   chan struct{} // closed to let what waits go on, or nil
	panic  bool
}

func newHeldWorld(t *testing.T) *heldWorld {
	t.Helper()
	newMediaFake(t)

	w := &heldWorld{goldenScene: newGoldenScene(t, voiceConfig())}

	// Before what the scene already expects of this call.
	push := w.api.On("PublishWebSocketEvent", wsEventStreams, mock.Anything, mock.Anything).Run(func(mock.Arguments) {
		w.lock.Lock()
		defer w.lock.Unlock()
		w.pushed++
	}).Return().Maybe()
	w.api.ExpectedCalls = append([]*mock.Call{push}, w.api.ExpectedCalls...)

	// Answered here and not over the network, which has no part in a test's
	// own time.
	w.p.httpClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		w.lock.Lock()
		w.asked++
		held, panics := w.held, w.panic
		w.lock.Unlock()

		if panics {
			panic("the read")
		}
		if held != nil {
			select {
			case <-held:
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
		}

		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("[" + listedStream("videokey-dave", "Dave") + "]"))}, nil
	})}

	w.client = &gumble.Client{Users: gumble.Users{1: {Name: "Victor"}, 2: {Name: "Dave"}}}
	w.epoch = w.p.beginVoiceEpoch()
	w.p.publishVoice(w.client, w.p.getConfiguration(), w.epoch)

	return w
}

// run starts the poller, which ticks once an hour, and returns what stops it.
// What the poller waits on is made here: only what is made inside a test's own
// time lets that time go on.
func (w *heldWorld) run() func() {
	w.p.refreshCh = make(chan struct{}, 1)
	w.p.rosterCh = make(chan struct{}, 1)

	return w.runAgain()
}

// runAgain is run with what the poller before it waited on, as after a settings
// save.
func (w *heldWorld) runAgain() func() {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go w.p.runPoller(ctx, done, time.Hour)
	synctest.Wait()

	return func() {
		cancel()
		<-done
	}
}

func (w *heldWorld) hold() {
	w.lock.Lock()
	defer w.lock.Unlock()

	w.held = make(chan struct{})
}

func (w *heldWorld) release() {
	w.lock.Lock()
	close(w.held)
	w.held = nil
	w.lock.Unlock()
	synctest.Wait()
}

func (w *heldWorld) reads() int {
	w.lock.Lock()
	defer w.lock.Unlock()

	return w.asked
}

// mute has Victor mute or unmute in Mumble.
func (w *heldWorld) mute(muted bool) {
	w.client.Users[1].SelfMuted = muted
	w.p.publishVoice(w.client, w.p.getConfiguration(), w.epoch)
	synctest.Wait()
}

func (w *heldWorld) shownMuted(t *testing.T) bool {
	t.Helper()

	voice := w.p.getSnapshot().Voice
	require.NotNil(t, voice)
	require.Len(t, voice.People, 2)
	require.Equal(t, "Victor", voice.People[1].Name)

	return voice.People[1].Muted
}

// click saves Dave's only plan, and asks for the poll a click asks for.
func (w *heldWorld) click(t *testing.T, title string) {
	t.Helper()

	w.plan(t, title)
	w.p.refreshSoon()
	synctest.Wait()
}

// plan is click without the asking.
func (w *heldWorld) plan(t *testing.T, title string) {
	t.Helper()

	plans := mustJSON(t, scheduleDoc{Version: communityVersion, Entries: []scheduleEntry{{
		ID: "plan", UserID: "u-dave", Title: title, StartsAt: time.Now().Add(time.Hour).UnixMilli(),
	}}})
	w.faults.lock.Lock()
	defer w.faults.lock.Unlock()

	w.store[kvSchedule] = plans
}

func (w *heldWorld) pushes() int {
	w.lock.Lock()
	defer w.lock.Unlock()

	return w.pushed
}

// A Broadcast Box that takes a request and does not answer holds up who is
// live, and nothing else. However many clicks come meanwhile, one poll follows.
func TestVoiceAndPlansGoOutWhileBroadcastBoxIsRead(t *testing.T) {
	w := newHeldWorld(t)
	synctest.Test(t, func(t *testing.T) {
		stop := w.run()
		defer stop()
		dave := w.p.streamHandle("videokey-dave")
		require.Equal(t, 1, w.reads())
		require.True(t, hasCard(w.p.getSnapshot().Streams, dave))
		polled := w.p.getSnapshot().FetchedAt

		w.hold()
		time.Sleep(time.Second)
		began := time.Now()
		w.click(t, "First")
		require.Equal(t, 2, w.reads())
		require.Equal(t, "First", w.p.getSnapshot().Schedule[0].Title, "the click that asked for the poll")

		require.Zero(t, time.Since(began), "at once")

		time.Sleep(time.Second)
		began = time.Now()
		w.click(t, "Second")
		require.Equal(t, "Second", w.p.getSnapshot().Schedule[0].Title, "a click while it waits")
		require.Zero(t, time.Since(began), "at once")
		w.click(t, "Third")
		time.Sleep(rosterSettle)
		synctest.Wait()
		require.Equal(t, "Third", w.p.getSnapshot().Schedule[0].Title, "and one right after it")

		w.mute(true)
		time.Sleep(rosterSettle)
		synctest.Wait()
		require.True(t, w.shownMuted(t))

		// All of it beside what was live, which only the answer can change.
		require.Equal(t, 2, w.reads())
		require.Equal(t, polled, w.p.getSnapshot().FetchedAt)
		require.Empty(t, w.p.getSnapshot().Error)
		require.True(t, hasCard(w.p.getSnapshot().Streams, dave))

		w.release()
		require.Equal(t, 3, w.reads(), "one more poll for the clicks")
		require.Greater(t, w.p.getSnapshot().FetchedAt, polled)
		require.Equal(t, "Third", w.p.getSnapshot().Schedule[0].Title)
		require.True(t, w.shownMuted(t))

		time.Sleep(time.Minute)
		synctest.Wait()
		require.Equal(t, 3, w.reads(), "and no more than that")
	})
}

// Clicks that come fast while Broadcast Box is being read are not a push each:
// the first is there at once, and the rest go together, the last one too.
func TestFastClicksWhileBroadcastBoxIsReadGoTogether(t *testing.T) {
	w := newHeldWorld(t)
	synctest.Test(t, func(t *testing.T) {
		stop := w.run()
		defer stop()
		w.hold()
		time.Sleep(time.Second)

		pushed := w.pushes()
		for i := range 31 {
			w.click(t, "Plan "+strconv.Itoa(i))
			if i == 0 {
				require.Equal(t, pushed+1, w.pushes())
			}
			time.Sleep(11 * time.Millisecond)
		}
		require.Equal(t, pushed+3, w.pushes(), "the first, and one for each time that is up")
		time.Sleep(rosterSettle)
		synctest.Wait()
		require.Equal(t, pushed+4, w.pushes())
		require.Equal(t, "Plan 30", w.p.getSnapshot().Schedule[0].Title)
		require.Equal(t, 2, w.reads())

		w.release()
		require.Equal(t, 3, w.reads())
		require.Equal(t, "Plan 30", w.p.getSnapshot().Schedule[0].Title)
	})
}

// A read that is never answered ends at httpTimeout and is a poll that failed,
// and so is one that panics: what was live stays, with the error beside it,
// and the next poll is as any other.
func TestABroadcastBoxThatNeverAnswersIsAFailedPoll(t *testing.T) {
	w := newHeldWorld(t)
	w.api.On("LogError", panicLogged, "where", "reading the Broadcast Box status", "panic", "the read", "stack", mock.Anything).Return().Once()
	synctest.Test(t, func(t *testing.T) {
		stop := w.run()
		defer stop()
		dave := w.p.streamHandle("videokey-dave")

		w.hold()
		w.p.refreshSoon()
		time.Sleep(httpTimeout - time.Millisecond)
		synctest.Wait()
		require.Empty(t, w.p.getSnapshot().Error)
		time.Sleep(time.Millisecond)
		synctest.Wait()
		require.Equal(t, clientSafeError(context.DeadlineExceeded), w.p.getSnapshot().Error)
		require.True(t, hasCard(w.p.getSnapshot().Streams, dave))

		w.release()
		w.p.refreshSoon()
		synctest.Wait()
		require.Empty(t, w.p.getSnapshot().Error)

		w.lock.Lock()
		w.panic = true
		w.lock.Unlock()
		w.p.refreshSoon()
		synctest.Wait()
		require.Equal(t, clientSafeError(errStatusReadStopped), w.p.getSnapshot().Error)
		require.True(t, hasCard(w.p.getSnapshot().Streams, dave))
	})
	require.Len(t, logged(w.api, "LogError", panicLogged), 1)
}

// Stopping the plugin, or a settings save, waits for no answer, and one that
// comes after that changes nothing.
func TestThePollerStopsWhileBroadcastBoxIsRead(t *testing.T) {
	w := newHeldWorld(t)
	synctest.Test(t, func(t *testing.T) {
		stop := w.run()
		w.hold()
		w.p.refreshSoon()
		synctest.Wait()
		require.Equal(t, 2, w.reads())

		began, shown, pushed := time.Now(), w.p.getSnapshot(), w.pushes()
		stop()
		require.Zero(t, time.Since(began))

		w.release()
		w.mute(true)
		time.Sleep(time.Minute)
		synctest.Wait()
		require.Same(t, shown, w.p.getSnapshot())
		require.Equal(t, pushed, w.pushes())
	})
}

// A change to who is in voice that waits when a settings save stops the poller
// is sent by the next one, which waits for Broadcast Box no more than any other.
func TestAChangeInVoiceOutlivesASettingsSave(t *testing.T) {
	w := newHeldWorld(t)
	synctest.Test(t, func(t *testing.T) {
		stop := w.run()
		time.Sleep(time.Minute)
		w.hold()
		w.p.refreshSoon()
		synctest.Wait()

		w.mute(true)
		time.Sleep(rosterSettle / 2)
		stop()
		require.False(t, w.shownMuted(t))

		stop = w.runAgain()
		defer stop()
		time.Sleep(rosterSettle)
		synctest.Wait()
		require.True(t, w.shownMuted(t))
		w.release()
	})
}

// What a start shows before its first poll has nobody live on it, because
// nobody has asked yet. It is never pushed: that would stop what every open
// panel is playing. The first poll carries the roster, the plans and the clips.
func TestNothingIsPushedBeforeTheFirstPoll(t *testing.T) {
	w := newHeldWorld(t)
	synctest.Test(t, func(t *testing.T) {
		w.p.publishFirstSnapshot()
		w.hold()
		stop := w.run()
		defer stop()
		w.p.clips().markRunning()

		w.mute(true)
		w.click(t, "Early")
		w.p.republishClips()
		time.Sleep(5 * time.Second)
		synctest.Wait()
		require.Zero(t, w.pushes())

		w.release()
		require.Equal(t, 1, w.pushes())
		require.True(t, hasCard(w.p.getSnapshot().Streams, w.p.streamHandle("videokey-dave")))
		require.True(t, w.shownMuted(t))
		require.Equal(t, "Early", w.p.getSnapshot().Schedule[0].Title)
	})
}

// A change to who is in voice after a quiet while goes out as soon as the ones
// that come with it have; a run of them is one push every republishEvery at
// the most, whenever it begins.
func TestARosterChangeWaitsOnlyForTheOneBefore(t *testing.T) {
	w := newHeldWorld(t)
	synctest.Test(t, func(t *testing.T) {
		stop := w.run()
		defer stop()
		muted := false
		pushed := w.pushes()

		for _, quiet := range []time.Duration{2 * time.Second, 2700 * time.Millisecond, 3900 * time.Millisecond} {
			time.Sleep(quiet)
			muted = !muted
			w.mute(muted)
			time.Sleep(rosterSettle - time.Millisecond)
			synctest.Wait()
			require.Equal(t, pushed, w.pushes(), "what comes with it is waited for")
			time.Sleep(time.Millisecond)
			synctest.Wait()
			pushed++
			require.Equal(t, pushed, w.pushes())
			require.Equal(t, muted, w.shownMuted(t))
		}

		// Victor using mute as push-to-talk, a press every half second.
		time.Sleep(republishEvery)
		began, last := time.Now(), time.Time{}
		for time.Since(began) < 10*time.Second {
			muted = !muted
			w.mute(muted)
			for range 25 {
				time.Sleep(10 * time.Millisecond)
				synctest.Wait()
				if now := w.pushes(); now > pushed {
					require.Equal(t, pushed+1, now)
					if !last.IsZero() {
						require.GreaterOrEqual(t, time.Since(last), republishEvery)
					}
					pushed, last = now, time.Now()
				}
			}
		}
		require.False(t, last.IsZero())
		time.Sleep(republishEvery)
		synctest.Wait()
		require.Equal(t, muted, w.shownMuted(t), "the last change is shown too")
	})
}

// A clip change that has copied what was last published, and is a moment late
// in publishing the copy, does not take back a plan that came in between. In
// the clock's own time: one of the two waits at a lock.
func TestAClipChangeTakesNoPlanBack(t *testing.T) {
	w := newHeldWorld(t)
	w.p.pollOnce(context.Background(), true)
	w.plan(t, "New")

	// The clips read their clock between the two.
	s := w.p.clips()
	s.markRunning()
	copied, goOn := make(chan struct{}), make(chan struct{})
	var first sync.Once
	s.now = func() time.Time {
		first.Do(func() {
			close(copied)
			<-goOn
		})

		return time.Now()
	}

	var both sync.WaitGroup
	both.Go(w.p.republishClipsNow)
	<-copied
	sent := make(chan struct{})
	both.Go(func() {
		defer close(sent)
		w.p.publishPlansNow()
	})

	// Time for the plan to go out meanwhile, if nothing holds it.
	select {
	case <-sent:
	case <-time.After(200 * time.Millisecond):
	}
	close(goOn)
	both.Wait()

	require.Len(t, w.p.getSnapshot().Schedule, 1)
	require.Equal(t, "New", w.p.getSnapshot().Schedule[0].Title)
}
