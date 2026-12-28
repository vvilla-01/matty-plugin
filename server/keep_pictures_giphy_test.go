package main

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/vvilla-01/matty-plugin/server/picfetch"
)

const (
	giphyGIF  = "https://media4.giphy.com/media/v1.Y2lk/x/200.gif?cid=1&rid=200.gif"
	giphyWebP = "https://media4.giphy.com/media/v1.Y2lk/x/200.webp?cid=1&rid=200.gif"

	giphyMoving = "RIFF\x20\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00\x02 GIPHY's own"
	giphyStill  = "RIFF\x20\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00\x00 one picture"
)

func newGIPHYScene(t *testing.T) *keeperScene {
	t.Helper()

	s := newKeeperScene(t)
	s.change(func(cfg *configuration) { cfg.KeepPicturesExcept = "" })

	return s
}

// requireAsked is which addresses were asked, in turn, and with what was held.
func (s *keeperScene) requireAsked(addresses []string, asking []picfetch.Asking) {
	s.t.Helper()

	s.web.lock.Lock()
	defer s.web.lock.Unlock()

	want := []picfetch.Address{}
	for _, raw := range addresses {
		address, err := picfetch.ParseAddress(raw)
		require.NoError(s.t, err)
		want = append(want, address)
	}
	require.Equal(s.t, want, s.web.at)
	require.Equal(s.t, asking, s.web.asking)
}

func TestGIPHYsGIFsAreKeptAsItsOwnWebP(t *testing.T) {
	s := newGIPHYScene(t)
	s.web.set(giphyGIF, outsideAnswer{body: keptGIF, picture: picfetch.Picture{ETag: `"gif"`}})
	s.web.set(giphyWebP, outsideAnswer{body: giphyMoving, picture: picfetch.Picture{ETag: `"webp"`, Modified: "then"}})

	for _, userID := range sceneCallers {
		response := s.askAs(userID, giphyGIF, nil)
		require.Equal(t, http.StatusOK, response.Code)
		require.Equal(t, "image/webp", response.Header().Get("Content-Type"))
		require.Equal(t, "copy", response.Header().Get("X-Matty-Picture"))
		require.Equal(t, giphyMoving, response.Body.String())
	}
	require.Len(t, filesIn(t, s.dir), 1)

	// Its site is asked about the one that is kept.
	s.clock.advance(keptPictureUnsaid + time.Minute)
	require.Equal(t, giphyMoving, s.ask(giphyGIF, nil).Body.String())
	s.settle()
	require.Equal(t, giphyMoving, s.ask(giphyGIF, nil).Body.String())
	s.requireAsked([]string{giphyWebP, giphyWebP}, []picfetch.Asking{{}, {ETag: `"webp"`, Modified: "then"}})

	// And when that is gone, for the GIF.
	s.p.pictureKeeper().misses.clear()
	s.web.set(giphyWebP, outsideAnswer{err: picfetch.ErrGone})
	s.clock.advance(keptPictureUnsaid + time.Minute)
	require.Equal(t, giphyMoving, s.ask(giphyGIF, nil).Body.String())
	s.settle()
	require.Equal(t, keptGIF, s.ask(giphyGIF, nil).Body.String())
	s.requireAsked([]string{giphyWebP, giphyWebP, giphyWebP, giphyGIF},
		[]picfetch.Asking{{}, {ETag: `"webp"`, Modified: "then"}, {ETag: `"webp"`, Modified: "then"}, {}})
}

func TestGIPHYsGIFIsKeptWhereItsWebPWontDo(t *testing.T) {
	long := strings.Repeat("longer than the GIF ", 10)
	for name, answer := range map[string]outsideAnswer{
		"none":               {err: picfetch.ErrGone},
		"no picture":         {err: picfetch.ErrNotPicture},
		"too large":          {err: picfetch.ErrTooLarge, body: giphyMoving + long},
		"not to be kept":     {err: picfetch.ErrNotForKeeping},
		"an odd answer":      {err: picfetch.ErrOddAnswer},
		"one that is still":  {body: giphyStill + long},
		"a GIF all the same": {body: keptGIF2 + long},
	} {
		t.Run(name, func(t *testing.T) {
			s := newGIPHYScene(t)
			s.web.set(giphyWebP, answer)
			s.web.set(giphyGIF, outsideAnswer{body: keptGIF, picture: picfetch.Picture{ETag: `"gif"`}})

			for range 2 {
				response := s.ask(giphyGIF, nil)
				require.Equal(t, "image/gif", response.Header().Get("Content-Type"))
				require.Equal(t, keptGIF, response.Body.String())
			}
			require.EqualValues(t, keptPictureHead+len(keptGIF), s.p.pictureKeeper().bytes, "nothing is left of the other")

			// A WebP that has come since takes its place.
			s.clock.advance(keptPictureUnsaid + time.Minute)
			s.ask(giphyGIF, nil)
			s.settle()
			require.Equal(t, keptGIF, s.ask(giphyGIF, nil).Body.String())
			s.requireAsked([]string{giphyWebP, giphyGIF, giphyWebP, giphyGIF}, []picfetch.Asking{{}, {}, {}, {ETag: `"gif"`}})

			s.p.pictureKeeper().misses.clear()
			s.web.set(giphyWebP, outsideAnswer{body: giphyMoving})
			s.clock.advance(keptPictureUnsaid + time.Minute)
			s.ask(giphyGIF, nil)
			s.settle()
			require.Equal(t, giphyMoving, s.ask(giphyGIF, nil).Body.String())
		})
	}
}

func TestGIPHYIsNotAskedTwiceWhenItDoesNotAnswer(t *testing.T) {
	s := newGIPHYScene(t)
	s.web.set(giphyWebP, outsideAnswer{err: picfetch.ErrUnavailable, body: giphyMoving})
	s.web.set(giphyGIF, outsideAnswer{body: keptGIF})

	s.requireNone(s.ask(giphyGIF, nil))
	require.Equal(t, 1, s.web.count())
	require.Empty(t, filesIn(t, s.dir))
}

func TestBothFetchesAreWhosePictureItIs(t *testing.T) {
	s := newGIPHYScene(t)
	s.web.set(giphyWebP, outsideAnswer{err: picfetch.ErrTooLarge, picture: picfetch.Picture{Read: 100 << 20}, body: giphyMoving})
	s.web.set(giphyGIF, outsideAnswer{body: keptGIF, picture: picfetch.Picture{Read: 200 << 20}})
	k := s.p.pictureKeeper()
	k.hourly = newRateLimiter(1000, time.Hour)

	require.Equal(t, http.StatusOK, s.ask(giphyGIF, nil).Code)
	k.hourly.lock.Lock()
	defer k.hourly.lock.Unlock()
	require.InDelta(t, 700, k.hourly.buckets[sceneLocked].tokens, 1)
}

// The copy that is held is the WebP, so what GIPHY says of that one counts.
func TestAWebPThatGIPHYWithdrawsGoes(t *testing.T) {
	for name, test := range map[string]struct {
		webp, gif error
		stays     bool
	}{
		"gone, and no answer for the GIF":           {picfetch.ErrGone, picfetch.ErrUnavailable, false},
		"gone, and a GIF that is too large":         {picfetch.ErrGone, picfetch.ErrTooLarge, false},
		"not to be kept, and no answer for the GIF": {picfetch.ErrNotForKeeping, picfetch.ErrUnavailable, false},
		"not to be kept, and no GIF":                {picfetch.ErrNotForKeeping, picfetch.ErrNotPicture, false},
		"an odd answer, and no GIF":                 {picfetch.ErrOddAnswer, picfetch.ErrGone, false},
		"an odd answer for both":                    {picfetch.ErrOddAnswer, picfetch.ErrOddAnswer, true},
		"no answer":                                 {picfetch.ErrUnavailable, nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			s := newGIPHYScene(t)
			s.web.set(giphyWebP, outsideAnswer{body: giphyMoving})
			require.Equal(t, http.StatusOK, s.ask(giphyGIF, nil).Code)

			s.web.set(giphyWebP, outsideAnswer{err: test.webp})
			s.web.set(giphyGIF, outsideAnswer{err: test.gif, body: keptGIF})
			s.clock.advance(keptPictureUnsaid + time.Minute)
			s.ask(giphyGIF, nil)
			s.settle()
			if test.stays {
				require.Equal(t, giphyMoving, s.ask(giphyGIF, nil).Body.String())
				return
			}
			s.requireNone(s.ask(giphyGIF, nil))
			require.Empty(t, filesIn(t, s.dir))
		})
	}
}

func TestTheGIFIsNotAskedForUnderSettingsThatHaveChanged(t *testing.T) {
	for name, change := range map[string]func(*configuration){
		"left alone":   func(cfg *configuration) { cfg.KeepPicturesExcept = "giphy.com" },
		"switched off": func(cfg *configuration) { cfg.KeepPictures = false },
	} {
		t.Run(name, func(t *testing.T) {
			s := newGIPHYScene(t)
			s.web.set(giphyWebP, outsideAnswer{err: picfetch.ErrGone})
			s.web.set(giphyGIF, outsideAnswer{body: keptGIF})
			s.web.hold = make(chan struct{})

			done := make(chan int)
			go func() { done <- s.ask(giphyGIF, nil).Code }()
			require.Eventually(t, func() bool { return s.web.count() == 1 }, time.Second, time.Millisecond)
			cfg := s.p.getConfiguration().Clone()
			change(cfg)
			s.p.setConfiguration(cfg)
			s.p.keptPicturesConfigured(cfg)
			close(s.web.hold)

			require.NotEqual(t, http.StatusOK, <-done)
			s.settle()
			require.Equal(t, 1, s.web.count())
			require.Empty(t, filesIn(t, s.dir))
		})
	}
}

// The address in the message is the GIF's, and that is what the copy is known by.
func TestGIPHYsWebPStaysWhileAMessageShowsTheGIF(t *testing.T) {
	for name, text := range map[string]string{
		"its address": "![cat](" + giphyGIF + ")",
		"its page":    "https://giphy.com/gifs/cat-3o7TKSjRrfIPjeiVyM",
	} {
		t.Run(name, func(t *testing.T) {
			gif := giphyGIF
			if name == "its page" {
				gif = "https://media4.giphy.com/media/v1.Y2lk/3o7TKSjRrfIPjeiVyM/200.gif?cid=1&rid=200.gif"
			}
			s := newShownScene(t)
			s.change(func(cfg *configuration) { cfg.KeepPicturesExcept = "" })
			s.web.set(strings.Replace(gif, "200.gif", "200.webp", 1), outsideAnswer{body: giphyMoving})
			require.Equal(t, giphyMoving, s.ask(gif, nil).Body.String())
			s.clock.advance(7 * time.Hour)

			s.shown.standing = []string{text}
			require.Zero(t, s.drop())
			require.Len(t, filesIn(t, s.dir), 1)

			s.shown.standing = []string{"nothing"}
			require.Equal(t, 1, s.drop().Pictures)
			require.Empty(t, filesIn(t, s.dir))
		})
	}
}
