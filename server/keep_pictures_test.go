package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/vvilla-01/matty-plugin/server/picclean"
	"github.com/vvilla-01/matty-plugin/server/picfetch"
)

const (
	keptGIF  = "GIF89a one picture"
	keptGIF2 = "GIF89a another picture, longer"
	keptPNG  = "\x89PNG\r\n\x1a\n a picture"
	somePic  = "https://media.example.com/a.gif"
)

// outsideWeb stands in for picfetch, whose own tests hold it to its rules:
// what each address answers, how often it was asked, and with what.
type outsideWeb struct {
	lock    sync.Mutex
	pages   map[string]outsideAnswer
	asked   []string
	at      []picfetch.Address
	asking  []picfetch.Asking
	options []picfetch.Options

	// hold, when set, is waited for by every fetch.
	hold chan struct{}
}

type outsideAnswer struct {
	body    string
	picture picfetch.Picture
	err     error
}

type outsideClient struct {
	web     *outsideWeb
	options picfetch.Options
}

func (c *outsideClient) Asks(address picfetch.Address) bool {
	return !c.options.Except.Has(address.Host())
}

func (c *outsideClient) Fetch(ctx context.Context, address picfetch.Address, held picfetch.Asking, into picclean.File) (picfetch.Picture, error) {
	w := c.web

	w.lock.Lock()
	hold := w.hold
	w.asked, w.at = append(w.asked, address.Host()), append(w.at, address)
	w.asking = append(w.asking, held)
	answer, known := outsideAnswer{}, false
	for raw, page := range w.pages {
		if parsed, _ := picfetch.ParseAddress(raw); parsed == address {
			answer, known = page, true
		}
	}
	w.lock.Unlock()

	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return picfetch.Picture{}, picfetch.ErrUnavailable
		}
	}
	if !known {
		return picfetch.Picture{}, picfetch.ErrGone
	}
	read := answer.picture.Read
	if answer.err == nil && answer.picture.ETag != "" && answer.picture.ETag == held.ETag {
		same := answer.picture
		same.Same = true

		return same, nil
	}
	if read == 0 {
		read = int64(len(answer.body))
	}
	if _, err := io.WriteString(into, answer.body); err != nil {
		return picfetch.Picture{Read: read}, picfetch.ErrUnavailable
	}
	if answer.err != nil {
		return picfetch.Picture{Read: read}, answer.err
	}
	answer.picture.Read = read
	answer.picture.Type, _ = picfetch.TypeOf([]byte(answer.body))
	answer.picture.Moves = picfetch.MovingWebP([]byte(answer.body))
	answer.picture.Bytes = int64(len(answer.body))
	answer.picture.Sum = sha256.Sum256([]byte(answer.body))

	return answer.picture, nil
}

func (w *outsideWeb) set(address string, answer outsideAnswer) {
	w.lock.Lock()
	defer w.lock.Unlock()

	w.pages[address] = answer
}

func (w *outsideWeb) count() int {
	w.lock.Lock()
	defer w.lock.Unlock()

	return len(w.asked)
}

// keeperScene is the access scene with copies on, over an outside of its own.
type keeperScene struct {
	*accessScene

	t     *testing.T
	web   *outsideWeb
	dir   string
	clock *fakeClock
	tidy  func()
}

func newKeeperScene(t *testing.T) *keeperScene {
	t.Helper()

	s := &keeperScene{
		accessScene: newAccessScene(t), t: t,
		web:   &outsideWeb{pages: map[string]outsideAnswer{}},
		clock: &fakeClock{at: time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)},
	}
	files := t.TempDir()
	s.dir = filepath.Join(files, manifestID, keptPicturesDir)

	server := clipsStorageConfig(files, model.ImageDriverLocal)
	server.ServiceSettings.SiteURL = model.NewPointer("https://chat.example.com/mm")
	server.ServiceSettings.WebsocketURL = model.NewPointer("wss://Socket.example.com:8443")
	configuredAs(s.accessScene, server)

	s.start(s.p)
	s.change(func(cfg *configuration) {
		cfg.KeepPictures, cfg.KeepPicturesGB, cfg.KeepPicturesExcept = true, 1, "giphy.com"
	})

	return s
}

// configuredAs is Mattermost with server as its settings.
func configuredAs(s *accessScene, server *model.Config) {
	s.api.ExpectedCalls = slices.DeleteFunc(s.api.ExpectedCalls, func(call *mock.Call) bool { return call.Method == "GetConfig" })
	s.api.On("GetConfig").Return(server)
}

// start wires p's keeper to the scene and activates it.
func (s *keeperScene) start(p *Plugin) {
	k := p.pictureKeeper()
	k.now = s.clock.now
	k.freeSpace = plentyOfRoom
	k.every = func(_ time.Duration, run func()) clipsJob {
		s.tidy = run
		return &fakeClipsJob{run: run}
	}
	k.newClient = func(options picfetch.Options) pictureFetcher {
		s.web.lock.Lock()
		defer s.web.lock.Unlock()
		s.web.options = append(s.web.options, options)

		return &outsideClient{web: s.web, options: options}
	}
	p.startKeptPictures()
	k.pending.Wait()
	s.t.Cleanup(p.stopKeptPictures)
}

func (s *keeperScene) change(set func(cfg *configuration)) {
	cfg := s.p.getConfiguration().Clone()
	set(cfg)
	s.p.setConfiguration(cfg)
	s.p.keptPicturesConfigured(cfg)
	s.p.pictureKeeper().pending.Wait()
}

func (s *keeperScene) ask(address string, headers map[string]string) *httptest.ResponseRecorder {
	return s.askAs(sceneLocked, address, headers)
}

func (s *keeperScene) askAs(userID, address string, headers map[string]string) *httptest.ResponseRecorder {
	return s.serve(http.MethodGet, "/api/v1/picture?url="+url.QueryEscape(address), userID, "", headers)
}

func (s *keeperScene) requireNone(response *httptest.ResponseRecorder, why ...any) {
	s.t.Helper()
	require.Equal(s.t, http.StatusNotFound, response.Code, why...)
	require.Equal(s.t, "no-store", response.Header().Get("Cache-Control"))
	require.JSONEq(s.t, `{"error":"There is no copy of that picture here.","code":"not_found"}`, response.Body.String(), "never why")
}

// place is where the copies are.
func (s *keeperScene) place() keptPlace {
	return keptPlace{dir: s.dir, names: s.p.pictureKeeper().names}
}

// keptKeyOf is the key of an address.
func keptKeyOf(t *testing.T, raw string) string {
	t.Helper()
	address, err := picfetch.ParseAddress(raw)
	require.NoError(t, err)

	return address.Key()
}

func namesForTest(t *testing.T, secret string) *keptNames {
	t.Helper()
	names, err := newKeptNames([]byte(secret))
	require.NoError(t, err)

	return names
}

// settle waits for what goes on behind an answer.
func (s *keeperScene) settle() { s.p.pictureKeeper().pending.Wait() }

func TestAPictureIsFetchedOnceForEverybody(t *testing.T) {
	s := newKeeperScene(t)
	s.web.set(somePic, outsideAnswer{body: keptGIF})

	for _, userID := range sceneCallers {
		response := s.askAs(userID, somePic, nil)
		require.Equal(t, http.StatusOK, response.Code, userID)
		require.Equal(t, keptGIF, response.Body.String())
	}
	require.Equal(t, 1, s.web.count())

	// Spelled another way, it is the same picture.
	require.Equal(t, http.StatusOK, s.ask("HTTPS://MEDIA.example.com:443/a.gif#x", nil).Code)
	require.Equal(t, 1, s.web.count())

	// And it outlives a restart.
	s.p.stopKeptPictures()
	s.start(s.p)
	require.Equal(t, keptGIF, s.ask(somePic, nil).Body.String())
	require.Equal(t, 1, s.web.count())
}

func TestACopyCanBeNothingButAPicture(t *testing.T) {
	s := newKeeperScene(t)
	s.web.set(somePic, outsideAnswer{body: keptPNG})

	response := s.ask(somePic, nil)
	require.Equal(t, http.StatusOK, response.Code)

	h := response.Header()
	require.Equal(t, "image/png", h.Get("Content-Type"), "what it is, whatever its address says")
	require.Equal(t, "nosniff", h.Get("X-Content-Type-Options"))
	require.Equal(t, "default-src 'none'; style-src 'unsafe-inline'; sandbox", h.Get("Content-Security-Policy"))
	require.Equal(t, "same-origin", h.Get("Cross-Origin-Resource-Policy"))
	require.Equal(t, "private, max-age=3600", h.Get("Cache-Control"))
	require.Equal(t, "copy", h.Get("X-Matty-Picture"))
	require.Regexp(t, `^inline; filename="[0-9a-f]{32}\.png"$`, h.Get("Content-Disposition"))
	require.Len(t, h, 9, "with its length and its name, nothing else: %v", h)

	// The same later on, to the word: what is left of the copy's time would
	// say when somebody first looked at it.
	s.clock.advance(5 * 24 * time.Hour)
	again := s.ask(somePic, map[string]string{"If-None-Match": h.Get("ETag")})
	require.Equal(t, http.StatusNotModified, again.Code)
	require.Empty(t, again.Body.String())
	require.Equal(t, "private, max-age=3600", again.Header().Get("Cache-Control"))
}

func TestOnlyMattermostsOwnPagesAreAnswered(t *testing.T) {
	s := newKeeperScene(t)
	s.web.set(somePic, outsideAnswer{body: keptGIF})

	for _, from := range []string{"cross-site", "same-site", "anything"} {
		s.requireNone(s.ask(somePic, map[string]string{"Sec-Fetch-Site": from}), from)
	}
	require.Zero(t, s.web.count())
	for _, from := range []string{"same-origin", "none"} {
		require.Equal(t, http.StatusOK, s.ask(somePic, map[string]string{"Sec-Fetch-Site": from}).Code, from)
	}

	require.Equal(t, http.StatusUnauthorized, s.askAs("", somePic, nil).Code)
	require.Equal(t, http.StatusMethodNotAllowed, s.serve(http.MethodPost, "/api/v1/picture?url="+url.QueryEscape(somePic), sceneLinked, "", nil).Code)
}

func TestARefusalSaysNothingOfItsReason(t *testing.T) {
	s := newKeeperScene(t)
	s.web.set("https://media.giphy.com/a.gif", outsideAnswer{body: keptGIF})
	s.web.set("https://media.example.com/page", outsideAnswer{err: picfetch.ErrNotPicture})
	s.web.set("https://media.example.com/large", outsideAnswer{err: picfetch.ErrTooLarge, body: keptGIF})
	s.web.set("https://media.example.com/down", outsideAnswer{err: picfetch.ErrUnavailable, body: keptGIF})
	s.web.set("https://media.example.com/mine", outsideAnswer{err: picfetch.ErrNotForKeeping})

	for _, address := range []string{"", "nonsense", "http://127.0.0.1/a.gif", "http://router/a.gif", "https://media.example.com:8080/a.gif", "https://media.giphy.com/a.gif"} {
		s.requireNone(s.ask(address, nil), address)
	}
	require.Zero(t, s.web.count(), "not even asked")

	for _, address := range []string{"page", "large", "down", "mine", "missing"} {
		s.requireNone(s.ask("https://media.example.com/"+address, nil), address)
	}
	require.Empty(t, filesIn(t, s.dir), "and nothing is left of them")
}

func TestAFailureIsNotTriedAgainAtOnce(t *testing.T) {
	s := newKeeperScene(t)
	misses := s.p.pictureKeeper().misses

	for err, life := range map[error]time.Duration{
		picfetch.ErrUnavailable: keptPictureRetry, picfetch.ErrGone: keptPictureMissing,
		picfetch.ErrNotPicture: keptPictureUnfit, picfetch.ErrTooLarge: keptPictureUnfit, picfetch.ErrNotForKeeping: keptPictureUnfit,
	} {
		misses.clear()
		s.web.set(somePic, outsideAnswer{err: err})
		before := s.web.count()
		for range 3 {
			s.requireNone(s.ask(somePic, nil), err)
		}
		require.Equal(t, before+1, s.web.count(), err)

		require.Len(t, misses.entries, 1)
		for _, entry := range misses.entries {
			require.WithinDuration(t, time.Now().Add(life), entry.expires, time.Minute, err)
		}
	}
}

func TestHowLongACopyIsBelieved(t *testing.T) {
	for _, c := range []struct {
		picture picfetch.Picture
		want    time.Duration
	}{
		{picfetch.Picture{}, keptPictureUnsaid},
		{picfetch.Picture{HasFresh: true}, time.Hour},
		{picfetch.Picture{HasFresh: true, Fresh: time.Minute}, time.Hour},
		{picfetch.Picture{HasFresh: true, Fresh: 48 * time.Hour}, 48 * time.Hour},
		{picfetch.Picture{HasFresh: true, Fresh: 366 * 24 * time.Hour}, 30 * 24 * time.Hour},
		{picfetch.Picture{HasFresh: true, Fresh: 48 * time.Hour, NoEnd: true}, time.Hour},
		{picfetch.Picture{HasFresh: true, Fresh: 48 * time.Hour, HasViaFresh: true, ViaFresh: 24 * time.Hour}, 24 * time.Hour},
		{picfetch.Picture{HasFresh: true, Fresh: 48 * time.Hour, HasViaFresh: true, ViaFresh: 72 * time.Hour}, 48 * time.Hour},
		{picfetch.Picture{HasViaFresh: true}, time.Hour},
		{picfetch.Picture{HasViaFresh: true, ViaFresh: 366 * 24 * time.Hour}, keptPictureUnsaid},
	} {
		require.Equal(t, c.want, keptPictureFresh(c.picture))
	}
}

func TestAnOldCopyIsServedWhileItsSiteIsAsked(t *testing.T) {
	s := newKeeperScene(t)
	s.web.set(somePic, outsideAnswer{body: keptGIF, picture: picfetch.Picture{ETag: `"one"`, Modified: "then"}})
	require.Equal(t, http.StatusOK, s.ask(somePic, nil).Code)

	// Still the same: believed again for as long as at first.
	s.clock.advance(keptPictureUnsaid + time.Minute)
	response := s.ask(somePic, nil)
	require.Equal(t, keptGIF, response.Body.String())
	require.Equal(t, "private, max-age=3600", response.Header().Get("Cache-Control"))
	s.settle()
	require.Equal(t, 2, s.web.count())
	require.Equal(t, picfetch.Asking{ETag: `"one"`, Modified: "then"}, s.web.asking[1])

	response = s.ask(somePic, nil)
	require.Equal(t, keptGIF, response.Body.String())
	require.Equal(t, 2, s.web.count())
	require.Len(t, filesIn(t, s.dir), 1)

	// Another by now: the old one once more, then the new one.
	s.p.pictureKeeper().misses.clear()
	s.web.set(somePic, outsideAnswer{body: keptGIF2, picture: picfetch.Picture{ETag: `"two"`}})
	s.clock.advance(keptPictureUnsaid + time.Minute)
	require.Equal(t, keptGIF, s.ask(somePic, nil).Body.String())
	s.settle()
	require.Equal(t, keptGIF2, s.ask(somePic, nil).Body.String())
	require.Equal(t, 3, s.web.count())
	require.Len(t, filesIn(t, s.dir), 1)
}

func TestACopyOutlivesItsSiteForAWhile(t *testing.T) {
	s := newKeeperScene(t)
	s.web.set(somePic, outsideAnswer{body: keptGIF})
	require.Equal(t, http.StatusOK, s.ask(somePic, nil).Code)

	s.web.set(somePic, outsideAnswer{err: picfetch.ErrUnavailable})
	s.clock.advance(keptPictureUnsaid + time.Hour)
	for range 5 {
		require.Equal(t, keptGIF, s.ask(somePic, nil).Body.String())
		s.settle()
	}
	require.Equal(t, 2, s.web.count(), "asked once in a while, not every time")

	s.clock.advance(keptPictureStale)
	s.requireNone(s.ask(somePic, nil))
	s.tidy()
	require.Empty(t, filesIn(t, s.dir))
}

func TestACopyGoesWithThePicture(t *testing.T) {
	for _, gone := range []error{picfetch.ErrGone, picfetch.ErrNotForKeeping} {
		s := newKeeperScene(t)
		s.web.set(somePic, outsideAnswer{body: keptGIF})
		require.Equal(t, http.StatusOK, s.ask(somePic, nil).Code)

		s.web.set(somePic, outsideAnswer{err: gone})
		s.clock.advance(keptPictureUnsaid + time.Hour)
		require.Equal(t, http.StatusOK, s.ask(somePic, nil).Code)
		s.settle()
		s.requireNone(s.ask(somePic, nil), gone)
		require.Empty(t, filesIn(t, s.dir))
	}
}

func TestEverybodyAskingAtOnceIsOneFetch(t *testing.T) {
	s := newKeeperScene(t)
	s.web.set(somePic, outsideAnswer{body: keptGIF})
	s.web.hold = make(chan struct{})

	var group sync.WaitGroup
	codes := make(chan int, 40)
	for i := range 40 {
		group.Add(1)
		go func() {
			defer group.Done()
			codes <- s.askAs(sceneCallers[i%len(sceneCallers)], somePic, nil).Code
		}()
	}
	require.Eventually(t, func() bool { return s.web.count() == 1 }, 5*time.Second, time.Millisecond)
	close(s.web.hold)
	group.Wait()
	close(codes)

	for code := range codes {
		require.Equal(t, http.StatusOK, code)
	}
	require.Equal(t, 1, s.web.count())
}

func (s *keeperScene) requireBusy(response *httptest.ResponseRecorder, why ...any) {
	s.t.Helper()
	require.Equal(s.t, http.StatusServiceUnavailable, response.Code, why...)
	require.Equal(s.t, "no-store", response.Header().Get("Cache-Control"))
	require.JSONEq(s.t, `{"error":"Too many pictures are being fetched right now.","code":"unavailable"}`, response.Body.String())
}

func numbered(i int) string { return somePic + "?" + strings.Repeat("x", i) }

func TestOnePersonCannotFetchWithoutEnd(t *testing.T) {
	s := newKeeperScene(t)
	s.p.pictureKeeper().sites = newRateLimiter(1e6, time.Minute)
	s.web.set(numbered(0), outsideAnswer{body: keptGIF})

	require.Equal(t, http.StatusOK, s.ask(numbered(0), nil).Code)
	for i := range keptPicturesPerPerson - 1 {
		s.requireNone(s.ask(numbered(i+1), nil))
	}
	require.Equal(t, keptPicturesPerPerson, s.web.count())

	s.requireBusy(s.ask(numbered(keptPicturesPerPerson), nil))
	require.Equal(t, keptPicturesPerPerson, s.web.count())

	// Nobody else is held up, and being told so is not a failure of the
	// picture's.
	s.web.set(numbered(keptPicturesPerPerson), outsideAnswer{body: keptGIF})
	require.Equal(t, http.StatusOK, s.askAs(sceneLinked, numbered(keptPicturesPerPerson), nil).Code)

	// What somebody was given before is not metered.
	for range 3 * keptPicturesPerPerson {
		require.Equal(t, http.StatusOK, s.ask(numbered(0), nil).Code)
	}

	s.clock.advance(time.Minute)
	require.Equal(t, http.StatusOK, s.ask(numbered(keptPicturesPerPerson), nil).Code)
}

// Whoever has nothing left to ask with gets one answer, whether somebody else
// has looked at the picture, tried to in vain, or never did: it would
// otherwise be a way to ask just that, without a trace and as often as wanted.
func TestNobodyIsToldWhatOthersHaveLookedAt(t *testing.T) {
	looked, failed, never := "https://a.example.org/looked", "https://a.example.org/failed", "https://a.example.org/never"

	for name, spend := range map[string]func(s *keeperScene){
		"the minute's pictures": func(s *keeperScene) {
			k := s.p.pictureKeeper()
			for k.people.allowAt(sceneLocked, s.clock.now()) {
			}
		},
		"the hour's bytes": func(s *keeperScene) {
			k := s.p.pictureKeeper()
			for k.hourly.allowAt(sceneLocked, s.clock.now()) {
			}
		},
		"as many as may wait": func(s *keeperScene) {
			s.web.hold = make(chan struct{})
			t.Cleanup(func() { close(s.web.hold) })
			asked := s.web.count()
			for i := range keptPicturesPendingPerson {
				go s.ask(numbered(i+1), nil)
			}
			g := s.p.pictureKeeper().gate
			require.Eventually(t, func() bool {
				g.lock.Lock()
				defer g.lock.Unlock()

				return s.web.count() == asked+keptPicturesAtOncePerson && g.waiting == keptPicturesPendingPerson-keptPicturesAtOncePerson
			}, 5*time.Second, time.Millisecond)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newKeeperScene(t)
			s.web.set(looked, outsideAnswer{body: keptGIF})
			s.web.set(somePic, outsideAnswer{body: keptGIF})
			require.Equal(t, http.StatusOK, s.ask(somePic, nil).Code)
			require.Equal(t, http.StatusOK, s.askAs(sceneLinked, looked, nil).Code)
			s.requireNone(s.askAs(sceneLinked, failed, nil))

			spend(s)
			before := s.web.count()
			for range 3 {
				for _, address := range []string{looked, failed, never} {
					s.requireBusy(s.ask(address, nil), address)
				}
			}
			require.Equal(t, before, s.web.count())
			require.Equal(t, http.StatusOK, s.ask(somePic, nil).Code, "what they were given before is theirs to look at")
			require.Equal(t, http.StatusOK, s.askAs(sceneLinked, looked, nil).Code)
		})
	}
}

// A person's own slow pictures hold up neither the copies they look at nor
// what somebody else asks for, even when it is the same.
func TestSlowPicturesHoldUpNobodyElse(t *testing.T) {
	s := newKeeperScene(t)
	wanted := "https://other.example.org/a.gif"
	s.web.set(wanted, outsideAnswer{body: keptGIF})
	require.Equal(t, http.StatusOK, s.askAs(sceneLinked, wanted, nil).Code)
	s.web.set(wanted+"?2", outsideAnswer{body: keptGIF})

	hold := make(chan struct{})
	s.web.hold = hold
	for i := range keptPicturesAtOncePerson {
		go s.ask(numbered(i), nil)
	}
	require.Eventually(t, func() bool { return s.web.count() == 1+keptPicturesAtOncePerson }, 5*time.Second, time.Millisecond)
	require.Equal(t, http.StatusOK, s.ask(wanted, nil).Code, "a copy, new to them")

	got := make(chan int, 1)
	go func() { got <- s.ask(wanted+"?2", nil).Code }()
	g := s.p.pictureKeeper().gate
	require.Eventually(t, func() bool {
		g.lock.Lock()
		defer g.lock.Unlock()

		return g.waiting == 1
	}, 5*time.Second, time.Millisecond)

	s.web.lock.Lock()
	s.web.hold = nil
	s.web.lock.Unlock()
	require.Equal(t, http.StatusOK, s.askAs(sceneLinked, wanted+"?2", nil).Code)

	close(hold)
	require.Equal(t, http.StatusOK, <-got)
	require.Equal(t, 2+keptPicturesAtOncePerson, s.web.count(), "fetched once for both")
	require.Eventually(t, func() bool {
		g.lock.Lock()
		defer g.lock.Unlock()

		return len(g.asking) == 0 && g.all == 0
	}, 5*time.Second, time.Millisecond, "and every place is given back")
}

// Copies past their time are asked about on somebody's account.
func TestAskingAgainTakesFromWhoeverLooks(t *testing.T) {
	s := newKeeperScene(t)
	k := s.p.pictureKeeper()
	for i := range 5 {
		s.web.set(numbered(i), outsideAnswer{body: keptGIF + strings.Repeat("x", 1<<20)})
		require.Equal(t, http.StatusOK, s.ask(numbered(i), nil).Code)
	}
	s.clock.advance(keptPictureUnsaid + time.Minute)
	k.hourly = newRateLimiter(3, time.Hour)

	for range 3 {
		for i := range 5 {
			require.Equal(t, http.StatusOK, s.ask(numbered(i), nil).Code, "served all the same")
			s.settle()
		}
	}
	require.Equal(t, 5+2, s.web.count(), "two of a mebibyte and a bit, and less than one is left")

	// Which keeps nobody else from having them asked about.
	k.hourly.lock.Lock()
	k.hourly.burst = 100
	k.hourly.lock.Unlock()
	for i := range 5 {
		require.Equal(t, http.StatusOK, s.askAs(sceneLinked, numbered(i), nil).Code)
		s.settle()
	}
	require.Equal(t, 5+5, s.web.count())
}

func TestWhatSomebodyWasGivenIsRememberedForAWhile(t *testing.T) {
	g := newGivenPictures(3)
	require.False(t, g.has("ann", "a"))
	for _, key := range []string{"a", "b", "c", "a"} {
		g.put("ann", key)
	}
	require.True(t, g.has("ann", "a"))
	require.False(t, g.has("ben", "a"))
	for _, key := range []string{"d", "e", "f"} {
		g.put("ann", key)
	}
	require.True(t, g.has("ann", "b"), "in the other half")
	g.put("ann", "g")
	require.False(t, g.has("ann", "b"))
	require.LessOrEqual(t, len(g.now)+len(g.before), 6)
}

func TestBytesCountWhetherOrNotAPictureCameOfThem(t *testing.T) {
	s := newKeeperScene(t)
	k := s.p.pictureKeeper()
	k.hourly = newRateLimiter(3, time.Hour)

	s.web.set(somePic, outsideAnswer{body: keptGIF + strings.Repeat("x", 2<<20), err: picfetch.ErrTooLarge})
	s.requireNone(s.ask(somePic, nil))

	s.web.set(somePic+"?2", outsideAnswer{body: keptGIF})
	require.Equal(t, http.StatusServiceUnavailable, s.ask(somePic+"?2", nil).Code)
	require.Equal(t, http.StatusOK, s.askAs(sceneLinked, somePic+"?2", nil).Code)

	// It is what came over the network that counts, with all around it.
	k.hourly = newRateLimiter(3, time.Hour)
	s.web.set(somePic+"?3", outsideAnswer{err: picfetch.ErrNotPicture, picture: picfetch.Picture{Read: 2<<20 + 1}})
	s.requireNone(s.ask(somePic+"?3", nil))
	s.requireBusy(s.ask(somePic+"?4", nil))
}

// A site that says "still the same" in two words has the whole copy written
// again, which is what it costs.
func TestACopyThatStillStandsCostsWhatIsWritten(t *testing.T) {
	s := newKeeperScene(t)
	k := s.p.pictureKeeper()
	s.web.set(somePic, outsideAnswer{body: keptGIF + strings.Repeat("x", 2<<20), picture: picfetch.Picture{ETag: `"one"`}})
	require.Equal(t, http.StatusOK, s.ask(somePic, nil).Code)

	s.clock.advance(keptPictureUnsaid + time.Minute)
	k.hourly = newRateLimiter(3, time.Hour)
	require.Equal(t, http.StatusOK, s.ask(somePic, nil).Code)
	s.settle()
	require.Equal(t, 2, s.web.count())
	s.requireBusy(s.ask(somePic+"?2", nil))
}

func TestOneSiteIsNotAskedWithoutEnd(t *testing.T) {
	s := newKeeperScene(t)
	s.p.pictureKeeper().sites = newRateLimiter(2, time.Minute)

	s.requireNone(s.ask(somePic+"?1", nil))
	s.requireNone(s.askAs(sceneLinked, somePic+"?2", nil))
	s.requireBusy(s.askAs(sceneLetIn, somePic+"?3", nil))
	s.requireBusy(s.askAs(sceneLetIn, "https://other.example.com/a.gif", nil), "another name of the same owner's")
	s.requireNone(s.askAs(sceneLetIn, "https://other.example.org/a.gif", nil))
	require.Equal(t, 3, s.web.count())
}

func TestTheGateSharesOutItsPlaces(t *testing.T) {
	g := newPictureGate(4, 2, 3, 1, 2)
	ctx := context.Background()

	// enter asks for a picture nobody else is asking for.
	pictures := 0
	enter := func(person, site string, wait time.Duration) *pictureFetch {
		g.lock.Lock()
		pictures++
		key := strconv.Itoa(pictures)
		g.lock.Unlock()
		fetch, mine := g.enter(ctx, person, site, key, wait)
		require.Equal(t, fetch != nil, mine)

		return fetch
	}
	waiting := func(how int) {
		t.Helper()
		require.Eventually(t, func() bool {
			g.lock.Lock()
			defer g.lock.Unlock()

			return g.waiting == how
		}, 5*time.Second, time.Millisecond)
	}

	annA, annB := enter("ann", "a.example", 0), enter("ann", "b.example", 0)
	require.NotNil(t, annA)
	require.NotNil(t, annB)
	require.Nil(t, enter("ann", "c.example", 0), "her share")
	ben, cat := enter("ben", "a.example", 0), enter("cat", "a.example", 0)
	require.NotNil(t, ben)
	require.NotNil(t, cat)
	require.Equal(t, 4, g.inside())
	g.leave(annB)
	require.Nil(t, enter("dan", "a.example", 0), "the site's share")
	dan := enter("dan", "c.example", 0)
	require.NotNil(t, dan)
	require.Nil(t, enter("eve", "d.example", 0), "all there is")

	// One waits, and is let in when somebody leaves; a second is turned
	// away at once, since only one may wait.
	let := make(chan *pictureFetch)
	go func() { let <- enter("eve", "d.example", 10*time.Second) }()
	waiting(1)
	require.Nil(t, enter("fay", "d.example", 10*time.Second))
	g.leave(dan)
	eve := <-let
	require.NotNil(t, eve)

	// A picture that is being fetched takes no second place, whoever wants
	// it, nor any of the queue.
	for _, person := range []string{"ann", "fay", "gus"} {
		same, mine := g.enter(ctx, person, "d.example", eve.key, 0)
		require.Same(t, eve, same, person)
		require.False(t, mine, person)
	}
	require.Equal(t, 4, g.inside())

	// Nobody waits for ever.
	require.Nil(t, enter("fay", "d.example", 10*time.Millisecond))
	ended, cancel := context.WithCancel(ctx)
	cancel()
	fetch, _ := g.enter(ended, "fay", "d.example", "another", time.Minute)
	require.Nil(t, fetch)

	for _, fetch := range []*pictureFetch{annA, ben, cat, eve} {
		g.leave(fetch)
	}
	require.Zero(t, g.inside())
	require.Empty(t, g.people)
	require.Empty(t, g.sites)
	require.Empty(t, g.fetches)
	require.Zero(t, g.waiting)
}

// One place a picture, or a few slow ones with everybody looking at them would
// hold them all.
func TestAFewWithSlowPicturesLeaveRoomForWhoeverHasNone(t *testing.T) {
	g := newPictureGate(keptPicturesAtOnce, keptPicturesAtOncePerson, keptPicturesAtOncePerSite, 0, 1)
	pictures := 0
	enter := func(person string) *pictureFetch {
		pictures++
		fetch, _ := g.enter(context.Background(), person, strconv.Itoa(pictures)+".example", strconv.Itoa(pictures), 0)

		return fetch
	}
	require.NotNil(t, enter("ann"))
	require.NotNil(t, enter("ann"))

	// As many as their first ones let in, and all they want of the rest.
	for i := range keptPicturesAtOnce / 2 {
		for range keptPicturesAtOnce {
			enter("greedy " + strconv.Itoa(i))
		}
	}
	require.Less(t, g.inside(), keptPicturesAtOnce)
	for i := g.inside(); i < keptPicturesAtOnce; i++ {
		require.NotNil(t, enter("somebody else "+strconv.Itoa(i)))
	}
	require.Nil(t, enter("one too many"))
}

func TestAPictureTakesOnePlaceHoweverManyWantIt(t *testing.T) {
	g := newPictureGate(3, 1, 3, 5, 2)
	ctx := context.Background()

	slow, mine := g.enter(ctx, "ann", "a.example", "slow", 0)
	require.True(t, mine)

	// Ann waits for her turn, and Ben comes to have the same fetched.
	type entered struct {
		fetch *pictureFetch
		mine  bool
	}
	let := make(chan entered)
	go func() {
		fetch, mine := g.enter(ctx, "ann", "b.example", "wanted", 10*time.Second)
		let <- entered{fetch, mine}
	}()
	require.Eventually(t, func() bool {
		g.lock.Lock()
		defer g.lock.Unlock()

		return g.waiting == 1
	}, 5*time.Second, time.Millisecond)
	wanted, mine := g.enter(ctx, "ben", "b.example", "wanted", 0)
	require.True(t, mine)
	require.Equal(t, entered{wanted, false}, <-let)
	require.Equal(t, 2, g.inside())

	wanted.err = picfetch.ErrGone
	g.leave(wanted)
	<-wanted.done
	require.Equal(t, 1, g.inside())
	g.leave(slow)

	// The same of the whole of it.
	s := newKeeperScene(t)
	s.web.set(somePic, outsideAnswer{body: keptGIF})
	s.web.set(numbered(1), outsideAnswer{body: keptGIF})
	hold := make(chan struct{})
	s.web.hold = hold
	codes := make(chan int, 2*len(sceneCallers))
	for _, person := range sceneCallers {
		for _, address := range []string{somePic, numbered(1)} {
			go func() { codes <- s.askAs(person, address, nil).Code }()
		}
	}
	gate := s.p.pictureKeeper().gate
	require.Eventually(t, func() bool {
		gate.lock.Lock()
		defer gate.lock.Unlock()

		return len(gate.asking) == len(sceneCallers) && gate.all == 2 && s.web.count() == 2
	}, 5*time.Second, time.Millisecond)
	time.Sleep(20 * time.Millisecond)
	require.Equal(t, 2, gate.inside())
	close(hold)
	for range 2 * len(sceneCallers) {
		require.Equal(t, http.StatusOK, <-codes)
	}
	require.Equal(t, 2, s.web.count())
}

func TestADiskThatIsNearlyFullTakesNoMore(t *testing.T) {
	s := newKeeperScene(t)
	s.web.set(somePic, outsideAnswer{body: keptGIF})
	require.Equal(t, http.StatusOK, s.ask(somePic, nil).Code)

	s.p.pictureKeeper().freeSpace = func(string) (uint64, uint64, bool) { return freeFloorBytes + 1<<20, 10 << 30, true }
	s.web.set(somePic+"?2", outsideAnswer{body: keptGIF})
	require.Equal(t, http.StatusServiceUnavailable, s.ask(somePic+"?2", nil).Code)
	require.Equal(t, http.StatusOK, s.ask(somePic, nil).Code, "what is there is still served")
	require.Equal(t, 1, s.web.count())
}

func TestTheLeastLookedAtMakeRoom(t *testing.T) {
	s := newKeeperScene(t)
	k := s.p.pictureKeeper()
	k.maxEntries = 3

	address := func(i int) string { return somePic + "?" + strings.Repeat("x", i) }
	for i := range 3 {
		s.web.set(address(i), outsideAnswer{body: keptGIF})
		require.Equal(t, http.StatusOK, s.ask(address(i), nil).Code)
		s.clock.advance(2 * time.Hour)
	}
	require.Equal(t, http.StatusOK, s.askAs(sceneLinked, address(0), nil).Code, "somebody else looks")
	s.clock.advance(2 * time.Hour)

	s.web.set(address(3), outsideAnswer{body: keptGIF})
	require.Equal(t, http.StatusOK, s.ask(address(3), nil).Code)
	require.Len(t, filesIn(t, s.dir), 3)

	before := s.web.count()
	require.Equal(t, http.StatusOK, s.ask(address(0), nil).Code)
	require.Equal(t, before, s.web.count(), "kept, since it was looked at")
	require.Equal(t, http.StatusOK, s.ask(address(1), nil).Code)
	require.Equal(t, before+1, s.web.count(), "this one had made room")
}

// What one person has the server fetch, however much and however often they
// look at it, does not push out what others look at.
func TestOnePersonCannotTurnTheCopiesOver(t *testing.T) {
	s := newKeeperScene(t)
	k := s.p.pictureKeeper()
	k.maxEntries = 10

	others := func(i int) string { return "https://other.example.org/a.gif?" + strings.Repeat("x", i+1) }
	for i := range 5 {
		s.web.set(others(i), outsideAnswer{body: keptGIF})
		require.Equal(t, http.StatusOK, s.askAs(sceneLinked, others(i), nil).Code)
		require.Equal(t, http.StatusOK, s.askAs(sceneLetIn, others(i), nil).Code)
	}
	s.clock.advance(3 * 24 * time.Hour)
	for i := range 50 {
		s.web.set(numbered(i+1), outsideAnswer{body: keptGIF})
		for range 3 {
			require.Equal(t, http.StatusOK, s.ask(numbered(i+1), nil).Code)
			s.clock.advance(20 * time.Minute)
		}
	}
	before := s.web.count()
	for i := range 5 {
		require.Equal(t, http.StatusOK, s.askAs(sceneLockedAdmin, others(i), nil).Code)
	}
	require.Equal(t, before, s.web.count())

	// Nor does theirs last by their looking alone, but by anybody else's,
	// also of somebody who has looked at it before.
	mine := numbered(50)
	info := func() os.FileInfo {
		found, err := os.Stat(filepath.Join(s.dir, s.place().names.file(keptKeyOf(t, mine))))
		require.NoError(t, err)

		return found
	}
	s.clock.advance(24 * time.Hour)
	require.Equal(t, http.StatusOK, s.ask(mine, nil).Code)
	require.True(t, info().ModTime().Before(s.clock.now().Add(-24*time.Hour)))
	for range 2 {
		require.Equal(t, http.StatusOK, s.askAs(sceneLinked, mine, nil).Code)
		require.True(t, info().ModTime().Equal(s.clock.now()))
		s.clock.advance(24 * time.Hour)
	}
}

func TestACopyThatGrowsNeedsRoomToo(t *testing.T) {
	s := newKeeperScene(t)
	k := s.p.pictureKeeper()
	for i := range 10 {
		s.web.set(numbered(i), outsideAnswer{body: keptGIF})
		require.Equal(t, http.StatusOK, s.ask(numbered(i), nil).Code)
		s.web.set(numbered(i), outsideAnswer{body: keptGIF + strings.Repeat("x", 100<<10)})
	}
	k.lock.Lock()
	k.maxBytes = 300 << 10
	k.lock.Unlock()

	s.clock.advance(keptPictureUnsaid + time.Minute)
	for i := range 10 {
		s.ask(numbered(i), nil)
		s.settle()

		pictures, err := scanPictures(s.dir)
		require.NoError(t, err)
		total := int64(0)
		for _, picture := range pictures {
			total += picture.size
		}
		require.LessOrEqual(t, total, k.maxBytes)
		require.Equal(t, total, k.bytes)
		require.Equal(t, len(pictures), k.entries)
	}
}

func TestTheHoursBytesHoldOnAverage(t *testing.T) {
	s := newKeeperScene(t)
	k := s.p.pictureKeeper()
	now := s.clock.now()
	k.hourly.spend(sceneLocked, 500, now)
	require.Zero(t, k.hourly.wait(sceneLocked, now))

	// Many at once, all let in while there was some left: paid back before
	// the next.
	k.hourly.spend(sceneLocked, 24*20, now)
	require.InDelta(t, (24*20-12+1)/512.0*3600, k.hourly.wait(sceneLocked, now).Seconds(), 1)
	s.requireBusy(s.ask(somePic, nil))
	s.clock.advance(50 * time.Minute)
	s.requireBusy(s.ask(somePic, nil))
	s.clock.advance(6 * time.Minute)
	s.requireNone(s.ask(somePic, nil))
	require.Zero(t, s.p.pictureKeeper().hourly.wait(sceneLinked, now), "nobody else pays")
}

func TestADirectoryThatCannotBeReadIsNotAnEmptyOne(t *testing.T) {
	s := newKeeperScene(t)
	k := s.p.pictureKeeper()
	s.web.set(somePic, outsideAnswer{body: keptGIF})
	require.Equal(t, http.StatusOK, s.ask(somePic, nil).Code)

	elsewhere := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(elsewhere, nil, 0o600))
	_, _, err := tidyKeptPictures(keptPlace{filepath.Join(elsewhere, "under"), k.names}, s.clock.now(), picfetch.Except{}, 1, 1)
	require.Error(t, err)
	k.count(0, 0, err)
	require.False(t, k.counted)
	_, _, err = tidyKeptPictures(keptPlace{filepath.Join(t.TempDir(), "missing"), k.names}, s.clock.now(), picfetch.Except{}, 1, 1)
	require.NoError(t, err)

	require.True(t, k.makeRoom(s.place(), 10, s.clock.now()))
	require.Equal(t, 1, k.entries, "counted again first")
	require.False(t, k.makeRoom(keptPlace{filepath.Join(elsewhere, "under"), k.names}, 10, s.clock.now()) && !k.counted)
}

// A write that fails as the setting goes off and on, or on a disk that is full
// for the moment, does not leave the copies off until a restart.
func TestADirectoryThatTakesNoWriteIsTriedAgain(t *testing.T) {
	s := newKeeperScene(t)
	s.web.set(somePic, outsideAnswer{body: keptGIF})
	k := s.p.pictureKeeper()
	path := k.path

	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	k.path, k.ready = filepath.Join(file, "under"), false
	for range 3 {
		s.requireNone(s.ask(somePic, nil))
	}
	require.Equal(t, 1, warningsAbout(s.p, "can't be kept"), "said once")

	k.path = path
	require.Nil(t, s.p.picturesWordNow(), "not at once")
	s.clock.advance(keptPicturesLookAgain)
	require.NotNil(t, s.p.picturesWordNow())
	require.Equal(t, http.StatusOK, s.ask(somePic, nil).Code)
}

func TestTheRoomIsKeptToInBytes(t *testing.T) {
	s := newKeeperScene(t)
	k := s.p.pictureKeeper()
	k.lock.Lock()
	k.maxBytes = 5 * (keptPictureHead + 1000)
	k.lock.Unlock()

	for i := range 12 {
		address := somePic + "?" + strings.Repeat("x", i)
		s.web.set(address, outsideAnswer{body: keptGIF + strings.Repeat("x", 1000-len(keptGIF))})
		require.Equal(t, http.StatusOK, s.ask(address, nil).Code)
		s.clock.advance(time.Second)

		pictures, err := scanPictures(s.dir)
		require.NoError(t, err)
		total := int64(0)
		for _, picture := range pictures {
			total += picture.size
		}
		require.LessOrEqual(t, total, k.maxBytes)
		require.Equal(t, total, k.bytes, "and what is counted is what is there")
		require.Equal(t, len(pictures), k.entries)
	}
}

func TestTheHoursTidy(t *testing.T) {
	s := newKeeperScene(t)
	s.web.set(somePic, outsideAnswer{body: keptGIF, picture: picfetch.Picture{HasFresh: true, Fresh: 30 * 24 * time.Hour}})
	require.Equal(t, http.StatusOK, s.ask(somePic, nil).Code)

	whole := filesIn(t, s.dir)
	require.Len(t, whole, 1)
	raw, err := os.ReadFile(filepath.Join(s.dir, whole[0]))
	require.NoError(t, err)

	broken := strings.Repeat("a", 32) + mediaDiskExt
	require.NoError(t, os.WriteFile(filepath.Join(s.dir, broken), raw, 0o600), "whole, but another's name")
	short := strings.Repeat("b", 32) + mediaDiskExt
	require.NoError(t, os.WriteFile(filepath.Join(s.dir, short), raw[:100], 0o600))
	left := filepath.Join(s.dir, clipTempPrefix+"kept-00000000"+mediaDiskExt)
	require.NoError(t, os.WriteFile(left, raw, 0o600))
	require.NoError(t, os.Chtimes(left, s.clock.now().Add(-2*time.Hour), s.clock.now().Add(-2*time.Hour)))
	require.NoError(t, os.WriteFile(filepath.Join(s.dir, "somebody-elses.txt"), raw, 0o600))

	s.tidy()
	require.ElementsMatch(t, []string{whole[0], "somebody-elses.txt"}, filesIn(t, s.dir))

	// Nobody looks, so nobody asks its site again: that is when it goes.
	s.clock.advance(keptPictureLongest + keptPictureStale - 3*time.Hour)
	s.tidy()
	require.Len(t, filesIn(t, s.dir), 2)
	s.clock.advance(3 * time.Hour)
	s.tidy()
	require.Equal(t, []string{"somebody-elses.txt"}, filesIn(t, s.dir))
}

func TestASiteThatIsLeftAloneLosesItsCopies(t *testing.T) {
	s := newKeeperScene(t)
	s.web.set(somePic, outsideAnswer{body: keptGIF})
	s.web.set("https://other.example.org/a.gif", outsideAnswer{body: keptGIF})
	require.Equal(t, http.StatusOK, s.ask(somePic, nil).Code)
	require.Equal(t, http.StatusOK, s.ask("https://other.example.org/a.gif", nil).Code)

	s.change(func(cfg *configuration) { cfg.KeepPicturesExcept = "giphy.com\nexample.com" })
	require.Len(t, filesIn(t, s.dir), 1)
	s.requireNone(s.ask(somePic, nil))
	require.Equal(t, http.StatusOK, s.ask("https://other.example.org/a.gif", nil).Code)
	require.Equal(t, 2, s.web.count())

	// Also what was only sent on to it.
	s.web.set("https://short.example.org/a", outsideAnswer{body: keptGIF, picture: picfetch.Picture{Via: []string{"www.example.net", "media.example.net"}}})
	require.Equal(t, http.StatusOK, s.ask("https://short.example.org/a", nil).Code)
	require.Len(t, filesIn(t, s.dir), 2)
	s.change(func(cfg *configuration) { cfg.KeepPicturesExcept = "media.example.net" })
	require.Len(t, filesIn(t, s.dir), 1)

	// And what was at an address on it, whatever it was called.
	at := func(addrs ...string) (reached []netip.Addr) {
		for _, addr := range addrs {
			reached = append(reached, netip.MustParseAddr(addr))
		}

		return reached
	}
	s.web.set("https://one.example.org/a", outsideAnswer{body: keptGIF, picture: picfetch.Picture{Reached: at("203.0.113.7", "198.51.100.1")}})
	s.web.set("https://two.example.org/a", outsideAnswer{body: keptGIF, picture: picfetch.Picture{Reached: at("2a01:4b00::1")}})
	s.web.set("https://three.example.org/a", outsideAnswer{body: keptGIF, picture: picfetch.Picture{Reached: at("203.0.113.8")}})
	for _, address := range []string{"https://one.example.org/a", "https://two.example.org/a", "https://three.example.org/a"} {
		require.Equal(t, http.StatusOK, s.ask(address, nil).Code)
	}
	require.Len(t, filesIn(t, s.dir), 4)
	s.change(func(cfg *configuration) { cfg.KeepPicturesExcept = "203.0.113.7\n2a01:4b00::9" })
	require.Len(t, filesIn(t, s.dir), 2)
	require.Equal(t, http.StatusOK, s.ask("https://three.example.org/a", nil).Code)
}

func TestSwitchedOffEveryCopyGoes(t *testing.T) {
	s := newKeeperScene(t)
	s.web.set(somePic, outsideAnswer{body: keptGIF})
	require.Equal(t, http.StatusOK, s.ask(somePic, nil).Code)

	s.change(func(cfg *configuration) { cfg.KeepPictures = false })
	_, err := os.Stat(s.dir)
	require.ErrorIs(t, err, os.ErrNotExist)
	s.requireNone(s.ask(somePic, nil))
	require.Nil(t, s.p.picturesWordNow())
	s.tidy()
	_, err = os.Stat(s.dir)
	require.ErrorIs(t, err, os.ErrNotExist)

	s.change(func(cfg *configuration) { cfg.KeepPictures = true })
	require.Equal(t, http.StatusOK, s.ask(somePic, nil).Code)
	require.Equal(t, 2, s.web.count())
}

// The admin can have put them on another disk, by a link.
func TestSwitchedOffALinkToAnotherDiskStays(t *testing.T) {
	s := newKeeperScene(t)
	elsewhere := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Dir(s.dir), 0o700))
	require.NoError(t, os.Symlink(elsewhere, s.dir))
	s.web.set(somePic, outsideAnswer{body: keptGIF})
	require.Equal(t, http.StatusOK, s.ask(somePic, nil).Code)
	require.Len(t, filesIn(t, elsewhere), 1)
	theirs := []string{"holiday.txt", "holiday.pic"}
	for _, name := range theirs {
		require.NoError(t, os.WriteFile(filepath.Join(elsewhere, name), nil, 0o600))
	}
	require.NoError(t, os.WriteFile(filepath.Join(elsewhere, clipTempPrefix+"left"), nil, 0o600))

	s.change(func(cfg *configuration) { cfg.KeepPictures = false })
	for range 3 {
		s.tidy()
	}
	left, err := os.ReadDir(elsewhere)
	require.NoError(t, err)
	require.Len(t, left, len(theirs), "what isn't the plugin's stays")
	for _, name := range theirs {
		require.FileExists(t, filepath.Join(elsewhere, name))
	}
	leads, err := os.Readlink(s.dir)
	require.NoError(t, err)
	require.Equal(t, elsewhere, leads)
}

func TestWhatWasFetchedUnderOtherSettingsIsNotKept(t *testing.T) {
	s := newKeeperScene(t)
	s.web.set(somePic, outsideAnswer{body: keptGIF})
	s.web.hold = make(chan struct{})

	got := make(chan int)
	go func() { got <- s.ask(somePic, nil).Code }()
	require.Eventually(t, func() bool { return s.web.count() == 1 }, 5*time.Second, time.Millisecond)

	cfg := s.p.getConfiguration().Clone()
	cfg.KeepPicturesExcept = "example.com"
	s.p.setConfiguration(cfg)
	s.p.keptPicturesConfigured(cfg)
	close(s.web.hold)

	require.Equal(t, http.StatusServiceUnavailable, <-got)
	s.p.pictureKeeper().pending.Wait()
	require.Empty(t, filesIn(t, s.dir))
}

// A fetch that waited for its turn while the settings changed does not begin
// under the old ones.
func TestAFetchThatWaitedGoesByTheSettingsAsTheyAre(t *testing.T) {
	s := newKeeperScene(t)
	k := s.p.pictureKeeper()
	for i := range keptPicturesAtOncePerson + 1 {
		s.web.set(numbered(i), outsideAnswer{body: keptGIF})
	}
	hold := make(chan struct{})
	s.web.hold = hold
	codes := make(chan int, keptPicturesAtOncePerson+1)
	for i := range keptPicturesAtOncePerson + 1 {
		go func() { codes <- s.ask(numbered(i), nil).Code }()
	}
	require.Eventually(t, func() bool {
		k.gate.lock.Lock()
		defer k.gate.lock.Unlock()

		return k.gate.waiting == 1 && s.web.count() == keptPicturesAtOncePerson
	}, 5*time.Second, time.Millisecond)

	cfg := s.p.getConfiguration().Clone()
	cfg.KeepPicturesExcept = "example.com"
	s.p.setConfiguration(cfg)
	s.p.keptPicturesConfigured(cfg)
	close(hold)
	for range keptPicturesAtOncePerson + 1 {
		require.Equal(t, http.StatusServiceUnavailable, <-codes)
	}
	require.Equal(t, keptPicturesAtOncePerson, s.web.count())
}

// The names of this server are nobody's to ask for without end.
func TestAskingForItsOwnNamesCounts(t *testing.T) {
	s := newKeeperScene(t)
	s.p.pictureKeeper().client = &ownNameFetcher{outsideClient{web: s.web}}

	for i := range keptPicturesPerPerson {
		s.requireNone(s.ask("https://name"+strconv.Itoa(i)+".house.example.com/a.gif", nil))
	}
	s.requireBusy(s.ask("https://name.house.example.com/a.gif", nil))
	s.requireNone(s.ask("https://media.giphy.com/a.gif", nil), "this one is told to everybody")
	require.Zero(t, s.web.count())
	require.Empty(t, s.p.pictureKeeper().gate.asking)

	// Also what somebody was given before it was one.
	address, err := picfetch.ParseAddress("https://chat.house.example.com/a.gif")
	require.NoError(t, err)
	s.p.pictureKeeper().given.put(sceneLinked, address.Key())
	s.requireNone(s.askAs(sceneLinked, "https://chat.house.example.com/a.gif", nil))
}

type ownNameFetcher struct{ outsideClient }

func (*ownNameFetcher) Asks(address picfetch.Address) bool {
	return !strings.HasSuffix(address.Host(), ".house.example.com")
}

// Everybody who gave up has given their place back, whether or not their fetch
// had begun.
func TestAPlaceIsGivenBackOnce(t *testing.T) {
	s := newKeeperScene(t)
	k := s.p.pictureKeeper()
	client, at := s.p.keptPicturesInUse()
	s.web.set(somePic, outsideAnswer{body: keptGIF})
	address, err := picfetch.ParseAddress(somePic)
	require.NoError(t, err)

	gone, cancel := context.WithCancel(context.Background())
	cancel()
	for range 200 {
		place := k.gate.knock(sceneLocked)
		require.NotNil(t, place)
		_ = s.p.fetchFor(gone, client, at, address, sceneLocked, place)
	}
	s.settle()
	require.Eventually(t, func() bool {
		k.gate.lock.Lock()
		defer k.gate.lock.Unlock()

		return len(k.gate.asking) == 0 && k.gate.all == 0
	}, 5*time.Second, time.Millisecond)
}

func TestStoppingEndsTheFetches(t *testing.T) {
	s := newKeeperScene(t)
	s.web.set(somePic, outsideAnswer{body: keptGIF})
	s.web.hold = make(chan struct{})

	got := make(chan int)
	go func() { got <- s.ask(somePic, nil).Code }()
	require.Eventually(t, func() bool { return s.web.count() == 1 }, 5*time.Second, time.Millisecond)

	began := time.Now()
	s.p.stopKeptPictures()
	require.Less(t, time.Since(began), keptPicturesStopWait)
	require.NotEqual(t, http.StatusOK, <-got)
	require.Empty(t, filesIn(t, s.dir))
	s.requireNone(s.ask(somePic, nil))
}

func TestWhatIsAskedOfPicfetch(t *testing.T) {
	s := newKeeperScene(t)
	s.change(func(cfg *configuration) {
		cfg.BroadcastBoxURL, cfg.PublicSiteURL, cfg.WhipURL = "http://box.internal:8080", "https://Watch.example.com/", "https://whip.example.com/api/whip"
	})

	options := s.web.options[len(s.web.options)-1]
	require.Equal(t, []string{"box.internal", "chat.example.com", "socket.example.com", "watch.example.com", "whip.example.com"}, options.Own)
	require.Equal(t, picfetch.Hosts{"giphy.com"}, options.Except)
	require.Empty(t, options.Networks)
	require.EqualValues(t, maxKeptPictureBytes, options.MaxBytes)

	// Where voice goes is this server's too, whatever stands in front of the
	// rest.
	s.change(func(cfg *configuration) {
		cfg.VoiceTalkAddress, cfg.MumbleServer = "81.2.69.142:64738\nvoice.example.com", "Mumble.example.com:64739"
	})
	require.Equal(t, []string{
		"81.2.69.142", "box.internal", "chat.example.com", "mumble.example.com", "socket.example.com", "voice.example.com", "watch.example.com", "whip.example.com",
	}, s.web.options[len(s.web.options)-1].Own)

	// That nothing says which address is this server's is told once.
	for range 3 {
		options.Unsure()
	}
	require.Equal(t, 1, warningsAbout(s.p, "add that address to Sites to leave alone"))

	// And so is each of its names that can't be looked up.
	for range 3 {
		options.Stuck("watch.example.com")
		options.Stuck("whip.example.com")
	}
	require.Equal(t, 2, warningsAbout(s.p, "can't be looked up"))

	// A change of something else makes no new one.
	made := len(s.web.options)
	s.change(func(cfg *configuration) { cfg.BannerText = "hello" })
	require.Len(t, s.web.options, made)

	// An address on the list is left alone, and is nobody's to know.
	s.change(func(cfg *configuration) { cfg.KeepPicturesExcept = "giphy.com\n203.0.113.7" })
	options = s.web.options[len(s.web.options)-1]
	require.Equal(t, picfetch.Hosts{"giphy.com"}, options.Except)
	require.Equal(t, []netip.Prefix{netip.MustParsePrefix("203.0.113.7/32")}, options.Networks)
	require.Equal(t, []string{"giphy.com"}, s.p.picturesWordNow().Except)
}

func TestNothingIsKeptWithoutLocalStorage(t *testing.T) {
	s := newAccessScene(t)
	configuredAs(s, clipsStorageConfig("bucket", model.ImageDriverS3))

	cfg := s.p.getConfiguration().Clone()
	cfg.KeepPictures = true
	s.p.setConfiguration(cfg)
	s.p.startKeptPictures()
	t.Cleanup(s.p.stopKeptPictures)

	for range 3 {
		require.Nil(t, s.p.picturesWordNow())
		require.Equal(t, http.StatusNotFound, s.serve(http.MethodGet, "/api/v1/picture?url="+url.QueryEscape(somePic), sceneLinked, "", nil).Code)
	}
	require.Equal(t, 1, warningsAbout(s.p, "can't be kept"), "said once")
}

func TestABrokenCopyIsFetchedAgain(t *testing.T) {
	s := newKeeperScene(t)
	s.web.set(somePic, outsideAnswer{body: keptGIF})
	require.Equal(t, http.StatusOK, s.ask(somePic, nil).Code)
	path := filepath.Join(s.dir, filesIn(t, s.dir)[0])
	raw, err := os.ReadFile(path)
	require.NoError(t, err)

	page := append([]byte{}, raw...)
	copy(page[keptPictureHead:], "<html><script>")

	asked := 1
	for name, content := range map[string][]byte{
		"empty": {}, "cut": raw[:len(raw)-1], "longer": append(append([]byte{}, raw...), 'x'), "no header": raw[keptPictureHead:], "a page": page,
	} {
		require.NoError(t, os.WriteFile(path, content, 0o600))
		require.Equal(t, keptGIF, s.ask(somePic, nil).Body.String(), name)
		asked++
		require.Equal(t, asked, s.web.count(), name)
	}

	// Nor is a link followed, wherever it leads.
	secret := filepath.Join(t.TempDir(), "secret")
	require.NoError(t, os.WriteFile(secret, raw, 0o600))
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.Symlink(secret, path))
	file, _ := openKeptPicture(s.place(), keptKeyOf(t, somePic))
	require.Nil(t, file)
}

func TestAHeaderIsReadAsIfAStrangerWroteIt(t *testing.T) {
	good := keptPictureHeader{
		Key: strings.Repeat("ab", 32), Uses: []string{strings.Repeat("ab", 24)}, Site: "example.com", Type: "image/gif", At: 1000, Until: 2000, Bytes: 10,
		Sum: strings.Repeat("cd", 32), ETag: `"one"`,
	}
	names := namesForTest(t, "secret")
	name := names.file(good.Key)

	block, err := encodeKeptHeader(names, good)
	require.NoError(t, err)
	require.Len(t, block, keptPictureHead)
	read, err := decodeKeptHeader(names, block, name, keptPictureHead+10)
	require.NoError(t, err)
	require.Equal(t, good, *read)

	for why, spoil := range map[string]func(h *keptPictureHeader){
		"another's key":     func(h *keptPictureHeader) { h.Key = strings.Repeat("ef", 32) },
		"a key that is not": func(h *keptPictureHeader) { h.Key = "../../../../etc/passwd" },
		"a sum that is not": func(h *keptPictureHeader) { h.Sum = "x" },
		"no use":            func(h *keptPictureHeader) { h.Uses = nil },
		"a use that is not": func(h *keptPictureHeader) { h.Uses = []string{"x"} },
		"too many bytes":    func(h *keptPictureHeader) { h.Bytes = maxKeptPictureBytes + 1 },
		"no bytes":          func(h *keptPictureHeader) { h.Bytes = 0 },
		"other bytes":       func(h *keptPictureHeader) { h.Bytes = 11 },
		"no date":           func(h *keptPictureHeader) { h.At = 0 },
		"before it began":   func(h *keptPictureHeader) { h.Until = 1 },
	} {
		bad := good
		spoil(&bad)
		block, err := encodeKeptHeader(names, bad)
		require.NoError(t, err)
		_, err = decodeKeptHeader(names, block, name, keptPictureHead+10)
		require.ErrorIs(t, err, errKeptPictureTorn, why)
	}

	// Changed by a bit, under another name, or sealed with another secret.
	for i := range block {
		changed := append([]byte{}, block...)
		changed[i] ^= 1
		_, err = decodeKeptHeader(names, changed, name, keptPictureHead+10)
		require.ErrorIs(t, err, errKeptPictureTorn, i)
	}
	_, err = decodeKeptHeader(names, block, names.file("another"), keptPictureHead+10)
	require.ErrorIs(t, err, errKeptPictureTorn)
	_, err = decodeKeptHeader(namesForTest(t, "another secret"), block, name, keptPictureHead+10)
	require.ErrorIs(t, err, errKeptPictureTorn)
	_, err = decodeKeptHeader(names, block[:20], name, keptPictureHead+10)
	require.ErrorIs(t, err, errKeptPictureTorn)

	forever := good
	forever.Until = 1 << 60
	block, err = encodeKeptHeader(names, forever)
	require.NoError(t, err)
	read, err = decodeKeptHeader(names, block, name, keptPictureHead+10)
	require.NoError(t, err)
	require.Equal(t, good.At+keptPictureLongest.Milliseconds(), read.Until)

	// What a site calls its picture can be long, and in characters JSON
	// spells out: it is let go of rather than the picture.
	long := good
	long.Site = strings.Repeat("a", 253)
	long.Via = []string{long.Site, long.Site, long.Site, long.Site, long.Site}
	long.ETag, long.Modified = strings.Repeat("<", 256), strings.Repeat(">", 256)
	block, err = encodeKeptHeader(names, long)
	require.NoError(t, err)
	require.Len(t, block, keptPictureHead)
	_, err = decodeKeptHeader(names, block, name, keptPictureHead+10)
	require.NoError(t, err)
}

func TestTheAddressIsNotWrittenDown(t *testing.T) {
	s := newKeeperScene(t)
	address := "https://media.example.com/private/a.gif?token=secret"
	s.web.set(address, outsideAnswer{body: keptGIF})
	require.Equal(t, http.StatusOK, s.ask(address, nil).Code)

	names := filesIn(t, s.dir)
	require.Len(t, names, 1)
	require.Regexp(t, mediaDiskNamePattern, names[0])
	raw, err := os.ReadFile(filepath.Join(s.dir, names[0]))
	require.NoError(t, err)
	require.NotContains(t, string(raw), "secret")
	require.NotContains(t, string(raw), "private/a.gif")

	info, err := os.Stat(filepath.Join(s.dir, names[0]))
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	for _, call := range s.api.Calls {
		if strings.HasPrefix(call.Method, "Log") {
			encoded, _ := json.Marshal(call.Arguments)
			require.NotContains(t, string(encoded), "secret")
		}
	}
}

func TestThePictureSettings(t *testing.T) {
	for typed, want := range map[int]int{-1: 2, 0: 2, 1: 1, 40: 40, 9999: keptPicturesMaxGB} {
		cfg := &configuration{KeepPicturesGB: typed, KeepPicturesExcept: "203.0.113.7 https://Media.Giphy.com/x, nonsense"}
		cfg.normalize()
		require.Equal(t, want, cfg.KeepPicturesGB)
		require.Equal(t, "media.giphy.com\n203.0.113.7", cfg.KeepPicturesExcept)
	}
	require.EqualValues(t, 2<<30, (&configuration{}).keptPicturesBytes())
	require.False(t, manifestDefaults(t)["KeepPictures"].(bool))
}

// What of the list can't be read is a place that is not kept away from, so an
// admin is told which it is: at every start, and when it changes.
func TestWhatOfTheListIsNotUsedIsTold(t *testing.T) {
	s := newKeeperScene(t)
	k := s.p.pictureKeeper()
	told := func() (texts []string) {
		for _, call := range s.api.Calls {
			if call.Method == "LogWarn" && call.Arguments[0] == keptPicturesBadText {
				texts = append(texts, call.Arguments[2].(string))
			}
		}

		return texts
	}
	note := func(typed string) {
		_, unread := picfetch.ParseExcept(typed)
		k.noteUnread(unread)
		s.change(func(cfg *configuration) { cfg.BannerText += "x" })
	}

	note("giphy.com 203.0.113.7")
	require.Empty(t, told())
	for range 3 {
		note("203.0.113.7-9 giphy.com nonsense")
	}
	require.Equal(t, []string{`"203.0.113.7-9", "nonsense"`}, told())
	note("203.0.113.7-8 giphy.com nonsense")
	require.Len(t, told(), 2, "as many as before, and others")

	// A start of the plugin.
	s.p.stopKeptPictures()
	s.p.keeperOnce = sync.Once{}
	k = s.p.pictureKeeper()
	k.noteUnread([]string{"nonsense\nand more", strings.Repeat("é", 100)})
	s.p.keptPicturesConfigured(s.p.getConfiguration())
	require.Len(t, told(), 2, "not before it runs")
	s.start(s.p)
	require.Equal(t, `"nonsense\nand more", "`+strings.Repeat("é", 60)+`…"`, told()[2])

	k.noteUnread(strings.Fields(strings.Repeat("x ", 200)))
	s.p.keptPicturesConfigured(s.p.getConfiguration())
	require.Equal(t, strings.Repeat(`"x", `, 10)+"and 190 more", told()[3])

	s.change(func(cfg *configuration) { cfg.KeepPictures = false })
	note("other nonsense")
	require.Len(t, told(), 4, "nor while there are no copies")
}

func TestAFetchThatPanicsHoldsNobodyUp(t *testing.T) {
	s := newKeeperScene(t)
	s.api.On("LogError", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return()
	k := s.p.pictureKeeper()
	k.lock.Lock()
	k.client = panickyFetcher{}
	k.lock.Unlock()

	for range keptPicturesAtOncePerson + 2 {
		s.requireNone(s.ask(somePic, nil))
	}
	require.Zero(t, k.gate.inside())
	require.Empty(t, filesIn(t, s.dir))
}

type panickyFetcher struct{}

func (panickyFetcher) Asks(picfetch.Address) bool { return true }

func (panickyFetcher) Fetch(context.Context, picfetch.Address, picfetch.Asking, picclean.File) (picfetch.Picture, error) {
	panic(errors.New("nobody saw this coming"))
}
