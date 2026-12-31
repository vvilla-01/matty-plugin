package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/stretchr/testify/require"

	"github.com/vvilla-01/matty-plugin/server/giphy"
)

// giphyForTest is GIPHY in the place of a giphy.Client.
type giphyForTest struct {
	lock     sync.Mutex
	asked    []string
	pictures []string
	err      error
	body     string
	broken   bool // breaks off once it was asked for room
	hold     chan struct{}
	inside   int
	most     int

	// stock is how many GIFs each search has, numbered, where it isn't the one.
	stock int

	// holdPages holds every page until it is closed, and gone is how the
	// addresses begin at which there is no picture.
	holdPages chan struct{}
	gone      string

	// short is how many GIFs there are at most in an answer.
	short int
}

func (g *giphyForTest) Page(ctx context.Context, q giphy.Query) (giphy.Page, error) {
	g.lock.Lock()
	g.asked = append(g.asked, q.Direct())
	hold := g.holdPages
	g.lock.Unlock()
	if hold != nil {
		<-hold
	}

	g.lock.Lock()
	defer g.lock.Unlock()
	if g.err != nil {
		return giphy.Page{}, g.err
	}
	if ctx.Err() != nil {
		return giphy.Page{}, giphy.ErrUnavailable
	}
	if g.stock > 0 {
		return g.numbered(q), nil
	}
	total := 500

	return giphy.Page{
		Data:       []giphy.GIF{catForTest("JIX9t2j0ZTN9S")},
		Pagination: giphy.Pagination{Total: &total, Count: 1},
		Meta:       giphy.Meta{Status: 200, Message: "OK", Response: "b1x2"},
	}, nil
}

// numbered is what q asks for of the stock.
func (g *giphyForTest) numbered(q giphy.Query) giphy.Page {
	asked, _ := url.Parse(q.Direct())
	from, _ := strconv.Atoi(asked.Query().Get("offset"))
	limit, _ := strconv.Atoi(asked.Query().Get("limit"))
	page := giphy.Page{Data: []giphy.GIF{}, Pagination: giphy.Pagination{Total: &g.stock, Offset: from}}
	if g.short > 0 {
		limit = min(limit, g.short)
	}
	for i := from; i < min(from+limit, g.stock); i++ {
		page.Data = append(page.Data, catForTest(fmt.Sprint("gif", i)))
	}
	page.Pagination.Count = len(page.Data)

	return page
}

func catForTest(id string) giphy.GIF {
	images := map[string]giphy.Image{}
	for size, file := range map[string]string{"original": "giphy", "fixed_height": "200", "fixed_width": "200w", "fixed_height_small": "100", "fixed_width_small": "100w"} {
		address := func(kind string) string {
			return "https://media2.giphy.com/media/v1.Y2lkPTc5/" + id + "/" + file + kind + "?rid=" + file + kind
		}
		images[size] = giphy.Image{Width: "360", Height: "200", URL: address(".gif"), WebP: address(".webp")}
	}

	return giphy.GIF{Type: "gif", ID: id, URL: "https://giphy.com/gifs/cat-" + id, Title: "Cat Working GIF", AltText: "A cat at a keyboard", Images: images}
}

func (g *giphyForTest) Picture(ctx context.Context, address giphy.Address, room func(size int) bool) ([]byte, string, error) {
	g.lock.Lock()
	g.pictures = append(g.pictures, address.String())
	g.inside++
	g.most = max(g.most, g.inside)
	hold, err, body, broken := g.hold, g.err, g.body, g.broken
	if g.gone != "" && strings.HasPrefix(address.String(), g.gone) {
		err = giphy.ErrGone
	}
	g.lock.Unlock()
	defer func() {
		g.lock.Lock()
		defer g.lock.Unlock()
		g.inside--
	}()

	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return nil, "", giphy.ErrUnavailable
		}
	}
	if err != nil {
		return nil, "", err
	}
	if !room(len(body)) {
		return nil, "", giphy.ErrNoRoom
	}
	if broken {
		return nil, "", giphy.ErrUnavailable
	}

	return []byte(body), "image/webp", nil
}

func (g *giphyForTest) Close() {}

func (g *giphyForTest) counts() (pages, pictures int) {
	g.lock.Lock()
	defer g.lock.Unlock()

	return len(g.asked), len(g.pictures)
}

// gifScene is the access scene with the GIF picker on, over a GIPHY of its own.
type gifScene struct {
	*accessScene

	t     *testing.T
	giphy *giphyForTest
	clock *fakeClock
}

const (
	gifSearchOfTest = "/api/v1/gifs/search?api_key=Key1&q=secret+cat&limit=10&offset=0&rating=g&lang=en&pingback_id=me"
	gifOfTest       = "https://media2.giphy.com/media/v1.Y2lkPTc5/JIX9t2j0ZTN9S/200w.webp?cid=secret&rid=200w.webp"
)

func newGifScene(t *testing.T) *gifScene {
	t.Helper()

	s := &gifScene{accessScene: newAccessScene(t), t: t, giphy: &giphyForTest{body: "RIFF WEBP"}, clock: &fakeClock{at: time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)}}
	configuredAs(s.accessScene, &model.Config{ServiceSettings: model.ServiceSettings{SiteURL: model.NewPointer("https://chat.example.com/mm/")}})
	s.p.gifs().source, s.p.gifs().now = s.giphy, s.clock.now
	s.change(func(cfg *configuration) { cfg.ProxyGifPicker, cfg.GifRating = true, "g" })

	return s
}

func (s *gifScene) change(set func(cfg *configuration)) {
	cfg := s.p.getConfiguration().Clone()
	set(cfg)
	s.p.setConfiguration(cfg)
}

func (s *gifScene) ask(target string) *httptest.ResponseRecorder {
	return s.serve(http.MethodGet, target, sceneLocked, "", nil)
}

func pictureOf(address string) string { return gifPicturePath + "?url=" + url.QueryEscape(address) }

func TestThePickerFindsItsPreviewsHere(t *testing.T) {
	s := newGifScene(t)

	answer := s.ask(gifSearchOfTest)
	require.Equal(t, http.StatusOK, answer.Code, answer.Body.String())
	require.Equal(t, "no-store", answer.Header().Get("Cache-Control"))
	require.Equal(t, []string{"https://api.giphy.com/v1/gifs/search?api_key=Key1&lang=en&limit=10&offset=0&q=secret+cat&rating=g"}, s.giphy.asked)

	var page giphy.Page
	require.NoError(t, json.Unmarshal(answer.Body.Bytes(), &page))
	require.Len(t, page.Data, 1)
	images := page.Data[0].Images
	require.Equal(t, "https://media2.giphy.com/media/v1.Y2lkPTc5/JIX9t2j0ZTN9S/200.gif?rid=200.gif", images["fixed_height"].URL, "what is posted")

	// The address of a preview is a path under the Site URL's own, which leads
	// to the plugin; asked for there, it is the preview.
	const ours = "/mm/plugins/ceo.villa.matty"
	preview := images["fixed_width"].WebP
	require.True(t, strings.HasPrefix(preview, ours+"/api/v1/gifs/picture?url=https%3A%2F%2Fmedia2.giphy.com%2F"), preview)
	picture := s.ask(strings.TrimPrefix(preview, ours))
	require.Equal(t, http.StatusOK, picture.Code)
	require.Equal(t, "RIFF WEBP", picture.Body.String())
	require.Equal(t, []string{"https://media2.giphy.com/media/v1.Y2lkPTc5/JIX9t2j0ZTN9S/200w.webp?rid=200w.webp"}, s.giphy.pictures)
	for name, want := range map[string]string{
		"Content-Type": "image/webp", "Content-Length": "9", "Cache-Control": "private, max-age=3600", "X-Content-Type-Options": "nosniff",
		"Cross-Origin-Resource-Policy": "same-origin", "Content-Security-Policy": "default-src 'none'; style-src 'unsafe-inline'; sandbox",
	} {
		require.Equal(t, want, picture.Header().Get(name), name)
	}

	trending := s.ask("/api/v1/gifs/trending?api_key=Key1&limit=10&offset=0&rating=g")
	require.Equal(t, http.StatusOK, trending.Code)
	require.Equal(t, "https://api.giphy.com/v1/gifs/trending?api_key=Key1&limit=10&offset=0&rating=g", s.giphy.asked[1])
}

// The picker is chat's, which neither the app check nor the minimum touches:
// whoever they refuse everything else still finds GIFs.
func TestThePickerStaysOpenToWhomTheAppCheckRefuses(t *testing.T) {
	a := newAppCheckScene(t, appCheckRequire)
	source := &giphyForTest{body: "RIFF WEBP"}
	a.p.gifs().source = source
	cfg := a.p.getConfiguration().Clone()
	cfg.ProxyGifPicker, cfg.GifRating, cfg.AppCheckOthers = true, "g", true
	a.p.setConfiguration(cfg)
	a.setMinimum("0.1.32")

	for agent, refusal := range map[string]string{
		browserAgent: codeAppUnverified, "": codeAppUnverified, mattyEqual: codeAppUnverified, plasmaAgent: codeAppUnverified, mattyOlder: codeAppOutdated,
	} {
		ask := func(target string) *httptest.ResponseRecorder {
			return a.call(http.MethodGet, target, sceneLinked, davesPhone, agent, nil)
		}
		require.Equal(t, refusal, codedErrorOrEmpty(ask("/api/v1/streams")), agent)

		me := ask("/api/v1/me")
		require.Equal(t, true, decoded(t, me)["gifSearch"], agent)
		for _, target := range []string{gifSearchOfTest, "/api/v1/gifs/trending?api_key=Key1&limit=10&offset=0&rating=g", pictureOf(gifOfTest)} {
			answer := ask(target)
			require.Equal(t, http.StatusOK, answer.Code, "%s %s: %s", agent, target, answer.Body.String())
		}
	}
	require.NotEmpty(t, source.asked)
	require.NotEmpty(t, source.pictures)

	// Nobody who isn't signed in.
	require.Equal(t, http.StatusUnauthorized, a.call(http.MethodGet, gifSearchOfTest, "", "", browserAgent, nil).Code)
}

func TestThePickerIsForWhoeverIsSignedIn(t *testing.T) {
	s := newGifScene(t)
	for _, target := range []string{gifSearchOfTest, "/api/v1/gifs/trending?api_key=Key1", pictureOf(gifOfTest)} {
		require.Equal(t, http.StatusUnauthorized, s.serve(http.MethodGet, target, "", "", nil).Code, target)
		require.GreaterOrEqual(t, s.serve(http.MethodPost, target, sceneLinked, "", nil).Code, http.StatusForbidden, "only to be read: %s", target)

		// Another site's page, in somebody's browser.
		for from, want := range map[string]int{"cross-site": http.StatusNotFound, "same-site": http.StatusNotFound, "same-origin": http.StatusOK, "none": http.StatusOK} {
			require.Equal(t, want, s.serve(http.MethodGet, target, sceneLetIn, "", map[string]string{"Sec-Fetch-Site": from}).Code, "%s from %s", target, from)
		}
	}
}

// In a browser, a page of GIFs is for whoever asks for one, as GIPHY's library
// does with fetch. For something a browser shows, or an address that is opened in
// one, GIPHY isn't asked, and nobody is sent there. An app's request doesn't say
// what it is for, and is answered: Matty Plasma's search has the headers that a
// picture in an app has. The previews are pictures, and are shown as such.
func TestInABrowserASearchIsForAPickerAlone(t *testing.T) {
	const opened = "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,*/*;q=0.8"
	pickers := map[string]map[string]string{
		"a browser":           {"Accept": "*/*", "Sec-Fetch-Dest": "empty", "Sec-Fetch-Mode": "cors", "Sec-Fetch-Site": "same-origin"},
		"a browser over http": {"Accept": "*/*"},
		"Matty":               {"User-Agent": mattyEqual, "X-Requested-With": "XMLHttpRequest"},
		"Matty Plasma":        {"User-Agent": plasmaAgent},
	}
	others := map[string]map[string]string{
		"a picture":           pictureInAPost["a browser"],
		"a picture over http": pictureInAPost["a browser over http"],
		"opened":              {"Accept": opened, "Sec-Fetch-Dest": "document", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Site": "none"},
		"opened over http":    {"Accept": opened},
	}

	s := newGifScene(t)
	for _, target := range []string{gifSearchOfTest, "/api/v1/gifs/trending?api_key=Key1&limit=10&offset=0&rating=g"} {
		for who, headers := range pickers {
			require.Equal(t, http.StatusOK, s.serve(http.MethodGet, target, sceneLocked, "", headers).Code, "%s for %s", target, who)
		}
		before, _ := s.giphy.counts()
		for _, on := range []bool{true, false} {
			s.change(func(cfg *configuration) { cfg.ProxyGifPicker = on })
			for who, headers := range others {
				answer := s.serve(http.MethodGet, target+"&lang=de", sceneLocked, "", headers)
				require.Equal(t, http.StatusNotFound, answer.Code, "%s for %s", target, who)
				require.Equal(t, "no-store", answer.Header().Get("Cache-Control"), "the picker may ask for the same")
				require.Empty(t, answer.Header().Get("Location"))
			}
		}
		s.change(func(cfg *configuration) { cfg.ProxyGifPicker = true })
		after, _ := s.giphy.counts()
		require.Equal(t, before, after)
	}

	for who, headers := range pictureInAPost {
		require.Equal(t, http.StatusOK, s.serve(http.MethodGet, pictureOf(gifOfTest), sceneLocked, "", headers).Code, who)
	}
}

func TestOnlyGiphyIsAsked(t *testing.T) {
	s := newGifScene(t)
	for _, target := range []string{
		"/api/v1/gifs/search?api_key=Key1", "/api/v1/gifs/search?q=cat", gifPicturePath, pictureOf("https://example.com/a.gif"), pictureOf("http://127.0.0.1:8065/a.gif"),
		pictureOf("https://api.giphy.com/v1/gifs/trending?api_key=Key1&x=.gif"), pictureOf("https://media0.giphy.com.example.com/a.gif"),
	} {
		require.Equal(t, http.StatusBadRequest, s.ask(target).Code, target)

		// Nor is anybody sent anywhere else.
		s.change(func(cfg *configuration) { cfg.ProxyGifPicker = false })
		off := s.ask(target)
		require.Equal(t, http.StatusBadRequest, off.Code, target)
		require.Empty(t, off.Header().Get("Location"))
		s.change(func(cfg *configuration) { cfg.ProxyGifPicker = true })
	}
	pages, pictures := s.giphy.counts()
	require.Zero(t, pages+pictures)
}

func TestSwitchedOffThePickerAsksGiphy(t *testing.T) {
	s := newGifScene(t)
	says := func() []bool {
		var words []bool
		for _, target := range []string{"/api/v1/access", "/api/v1/me"} {
			answer := s.serve(http.MethodGet, target, sceneLetIn, "", nil)
			require.Equal(t, http.StatusOK, answer.Code)
			var word struct {
				GifSearch bool `json:"gifSearch"`
			}
			require.NoError(t, json.Unmarshal(answer.Body.Bytes(), &word))
			require.Equal(t, word.GifSearch, strings.Contains(answer.Body.String(), "gifSearch"), "left out, not false")
			words = append(words, word.GifSearch)
		}

		return words
	}
	require.Equal(t, []bool{true, true}, says())

	for name, off := range map[string]func(cfg *configuration){
		"the switch":       func(cfg *configuration) { cfg.ProxyGifPicker = false },
		"GIPHY left alone": func(cfg *configuration) { cfg.KeepPicturesExcept = "example.org, giphy.com" },
		"a part of GIPHY":  func(cfg *configuration) { cfg.KeepPicturesExcept = "media0.giphy.com" },
	} {
		s.change(func(cfg *configuration) {
			cfg.ProxyGifPicker, cfg.KeepPicturesExcept = true, "example.org, notgiphy.com"
		})
		require.Equal(t, []bool{true, true}, says(), name)
		s.change(off)
		require.Equal(t, []bool{false, false}, says(), name)

		// Whoever still asks here is sent there, as they asked.
		for target, want := range map[string]string{
			gifSearchOfTest:      "https://api.giphy.com/v1/gifs/search?api_key=Key1&lang=en&limit=10&offset=0&q=secret+cat&rating=g",
			pictureOf(gifOfTest): gifOfTest,
		} {
			sent := s.ask(target)
			require.Equal(t, http.StatusTemporaryRedirect, sent.Code, name)
			require.Equal(t, want, sent.Header().Get("Location"), name)
			require.Equal(t, "no-store", sent.Header().Get("Cache-Control"), "a browser that remembers would never ask here again")
			require.Equal(t, "no-referrer", sent.Header().Get("Referrer-Policy"))
		}
	}
	pages, pictures := s.giphy.counts()
	require.Zero(t, pages+pictures, "this server asks for nothing")
}

func TestEverybodyHearsOfTheSwitch(t *testing.T) {
	on := &configuration{ProxyGifPicker: true}
	off := &configuration{}
	left := &configuration{ProxyGifPicker: true, KeepPicturesExcept: "giphy.com"}
	require.True(t, sameGifSearch(on, on))
	require.False(t, sameGifSearch(on, off))
	require.False(t, sameGifSearch(on, left))
	require.True(t, sameGifSearch(on, &configuration{ProxyGifPicker: true, KeepPicturesExcept: "example.org"}))
}

func TestWhyThereAreNoGifs(t *testing.T) {
	s := newGifScene(t)
	for _, c := range []struct {
		err  error
		code int
		text string
	}{
		{giphy.ErrLimited, http.StatusTooManyRequests, gifLimitedText},
		{giphy.ErrKey, http.StatusBadGateway, gifKeyText},
		{giphy.ErrRefused, http.StatusBadGateway, gifRefusedText},
		{giphy.ErrUnavailable, http.StatusBadGateway, gifReachText},
		{giphy.ErrGone, http.StatusNotFound, gifGoneText},
	} {
		s.giphy.err = c.err
		for _, target := range []string{gifSearchOfTest, pictureOf(gifOfTest)} {
			answer := s.ask(target)
			require.Equal(t, c.code, answer.Code, c.err)
			require.Equal(t, c.text, codedError(t, answer).Error)
			require.Equal(t, "no-store", answer.Header().Get("Cache-Control"))
			require.Empty(t, answer.Header().Get("Location"), "never sent to GIPHY instead: it would then see who asks")
		}
	}

	// An admin reads of what only an admin can put right, and nobody of what
	// was searched for.
	var warned []string
	for _, call := range s.api.Calls {
		if !strings.HasPrefix(call.Method, "Log") {
			continue
		}
		encoded, _ := json.Marshal(call.Arguments)
		require.NotContains(t, string(encoded), "secret")
		require.NotContains(t, string(encoded), "Key1")
		if call.Method == "LogWarn" {
			warned = append(warned, call.Arguments[0].(string))
		}
	}
	require.Equal(t, []string{gifKeyLog, gifReachLog}, warned, "once each")
}

func TestOnePersonCannotSearchWithoutEnd(t *testing.T) {
	s := newGifScene(t)
	for range gifSearchesPerPerson {
		require.Equal(t, http.StatusOK, s.ask(gifSearchOfTest).Code)
	}
	busy := s.ask(gifSearchOfTest)
	require.Equal(t, http.StatusServiceUnavailable, busy.Code, "429 is GIPHY's own")
	require.Equal(t, gifBusyText, codedError(t, busy).Error)
	require.Equal(t, http.StatusOK, s.serve(http.MethodGet, gifSearchOfTest, sceneLetIn, "", nil).Code, "somebody else still can")
	require.Equal(t, http.StatusOK, s.ask(pictureOf(gifOfTest)).Code, "and so can the previews of it")

	s.clock.advance(time.Minute)
	require.Equal(t, http.StatusOK, s.ask(gifSearchOfTest).Code)
}

func TestOnePersonCannotLoadWithoutEnd(t *testing.T) {
	s := newGifScene(t)
	for range gifPicturesPerPerson {
		require.Equal(t, http.StatusOK, s.ask(pictureOf(gifOfTest)).Code)
	}
	require.Equal(t, http.StatusServiceUnavailable, s.ask(pictureOf(gifOfTest)).Code)
	require.Equal(t, http.StatusOK, s.serve(http.MethodGet, pictureOf(gifOfTest), sceneLetIn, "", nil).Code)

	// By the size of it, too.
	s.clock.advance(time.Hour)
	s.giphy.body = strings.Repeat("a", 4<<20)
	loaded := 0
	for ; loaded < gifMiBAnHour && s.ask(pictureOf(gifOfTest)).Code == http.StatusOK; loaded++ {
	}
	require.Equal(t, gifMiBAnHour/4, loaded)
	require.Zero(t, s.p.gifs().held.all, "none of it is still here")
}

func TestPreviewsShareTheirPlaces(t *testing.T) {
	s := newGifScene(t)
	s.giphy.hold = make(chan struct{})

	var all sync.WaitGroup
	codes := make(chan int, 60)
	for range 30 {
		for _, who := range []string{sceneLocked, sceneLetIn} {
			all.Add(1)
			go func() {
				defer all.Done()
				codes <- s.serve(http.MethodGet, pictureOf(gifOfTest), who, "", nil).Code
			}()
		}
	}
	require.Eventually(t, func() bool { return s.p.gifs().gate.inside() == 2*gifPicturesAtOncePerson }, 5*time.Second, time.Millisecond)
	close(s.giphy.hold)
	all.Wait()
	close(codes)
	for code := range codes {
		require.Equal(t, http.StatusOK, code, "whoever waits gets theirs")
	}
	require.LessOrEqual(t, s.giphy.most, 2*gifPicturesAtOncePerson)
	require.Zero(t, s.p.gifs().gate.inside())
	require.Empty(t, s.p.gifs().held.by)
}

// slowReader is somebody who doesn't take what is written to them until let.
type slowReader struct {
	*httptest.ResponseRecorder

	writing chan struct{}
	let     chan struct{}
	once    sync.Once
}

func (r *slowReader) Write(raw []byte) (int, error) {
	r.once.Do(func() { r.writing <- struct{}{} })
	<-r.let

	return r.ResponseRecorder.Write(raw)
}

func TestWhoeverReadsSlowlyFillsNoMemory(t *testing.T) {
	s := newGifScene(t)
	s.giphy.body = strings.Repeat("a", 6<<20)

	var all sync.WaitGroup
	let, writing := make(chan struct{}), make(chan struct{})
	const most = gifHeldPerPerson / (6 << 20)
	for range most {
		request := httptest.NewRequest(http.MethodGet, pictureOf(gifOfTest), nil)
		request.Header.Set("Mattermost-User-Id", sceneLocked)
		all.Add(1)
		go func() {
			defer all.Done()
			s.p.ServeHTTP(nil, &slowReader{ResponseRecorder: httptest.NewRecorder(), writing: writing, let: let}, request)
		}()
		<-writing
	}
	require.Zero(t, s.p.gifs().gate.inside(), "they hold up no fetch")
	require.Equal(t, http.StatusServiceUnavailable, s.ask(pictureOf(gifOfTest)).Code)
	require.Equal(t, gifHeldPerPerson, s.p.gifs().held.all)
	require.Equal(t, http.StatusOK, s.serve(http.MethodGet, pictureOf(gifOfTest), sceneLetIn, "", nil).Code)

	close(let)
	all.Wait()
	require.Equal(t, http.StatusOK, s.ask(pictureOf(gifOfTest)).Code)
}

func TestHeldBytesOfEverybody(t *testing.T) {
	var held heldBytes
	for i := range gifHeld / gifHeldPerPerson {
		require.True(t, held.take(fmt.Sprint("uid-", i), gifHeldPerPerson))
		require.False(t, held.take(fmt.Sprint("uid-", i), 1))
	}
	require.True(t, held.take("uid-more", gifHeld%gifHeldPerPerson))
	require.False(t, held.take("uid-nobody", 1))
	held.leave("uid-more", gifHeld%gifHeldPerPerson)
	require.True(t, held.take("uid-nobody", 1))
	require.NotContains(t, held.by, "uid-more")
}

// Its size is taken before it is fetched, so that however many are fetched at
// once, no more is in memory than may be.
func TestManyAtOnceStayWithinTheMemory(t *testing.T) {
	s := newGifScene(t)
	g := s.p.gifs()
	require.True(t, g.held.take("uid-others", gifHeldPerPerson-1))
	for i := range gifHeld/gifHeldPerPerson - 1 {
		require.True(t, g.held.take(fmt.Sprint("uid-", i), gifHeldPerPerson))
	}
	s.giphy.body, s.giphy.hold = strings.Repeat("a", 6<<20), make(chan struct{})
	room := gifHeld - g.held.all

	var all sync.WaitGroup
	codes := make(chan int, 16)
	for range 8 {
		for _, who := range []string{sceneLocked, sceneLetIn} {
			all.Add(1)
			go func() {
				defer all.Done()
				w := httptest.NewRecorder()
				request := httptest.NewRequest(http.MethodGet, pictureOf(gifOfTest), nil)
				request.Header.Set("Mattermost-User-Id", who)
				s.p.ServeHTTP(nil, &heldAtMost{ResponseRecorder: w, held: &g.held, t: t}, request)
				codes <- w.Code
			}()
		}
	}
	require.Eventually(t, func() bool { return g.gate.inside() == 16 }, 5*time.Second, time.Millisecond)
	close(s.giphy.hold)
	all.Wait()
	close(codes)
	served := 0
	for code := range codes {
		if code == http.StatusOK {
			served++
		} else {
			require.Equal(t, http.StatusServiceUnavailable, code)
		}
	}
	require.Positive(t, served)
	require.Equal(t, room, gifHeld-g.held.all, "all of it was given back")
}

// heldAtMost looks at what is held while it is written to.
type heldAtMost struct {
	*httptest.ResponseRecorder

	held *heldBytes
	t    *testing.T
}

func (r *heldAtMost) Write(raw []byte) (int, error) {
	r.held.lock.Lock()
	all := r.held.all
	r.held.lock.Unlock()
	if all > gifHeld || len(raw) > imageWriteBytes {
		r.t.Errorf("%d bytes held, %d written at once", all, len(raw))
	}

	return r.ResponseRecorder.Write(raw)
}

func TestWhoeverLeavesWarnsNobody(t *testing.T) {
	s := newGifScene(t)
	s.giphy.err = giphy.ErrUnavailable
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, target := range []string{gifSearchOfTest, pictureOf(gifOfTest)} {
		request := httptest.NewRequest(http.MethodGet, target, nil).WithContext(ctx)
		request.Header.Set("Mattermost-User-Id", sceneLocked)
		s.p.ServeHTTP(nil, httptest.NewRecorder(), request)
	}
	s.api.AssertNotCalled(t, "LogWarn", gifReachLog)
}

// Those that waited for their turn while somebody's share was used up don't
// get more than it.
func TestWhoeverWaitedIsHeldToTheirShareToo(t *testing.T) {
	s := newGifScene(t)
	s.giphy.hold = make(chan struct{})
	g := s.p.gifs()

	var all sync.WaitGroup
	codes := make(chan int, 2*gifPicturesAtOncePerson)
	for range 2 * gifPicturesAtOncePerson {
		all.Add(1)
		go func() {
			defer all.Done()
			codes <- s.ask(pictureOf(gifOfTest)).Code
		}()
	}
	require.Eventually(t, func() bool {
		_, under := s.giphy.counts()
		return under == gifPicturesAtOncePerson
	}, 5*time.Second, time.Millisecond)
	g.hourly.spend(sceneLocked, 2*gifMiBAnHour, s.clock.now())
	close(s.giphy.hold)
	all.Wait()
	close(codes)
	served := 0
	for code := range codes {
		if code == http.StatusOK {
			served++
		}
	}
	require.Equal(t, gifPicturesAtOncePerson, served)
}

func TestAPictureThatFailsIsNotHeld(t *testing.T) {
	s := newGifScene(t)
	s.giphy.err = errors.New("anything else")
	require.Equal(t, http.StatusBadGateway, s.ask(pictureOf(gifOfTest)).Code)
	s.giphy.err, s.giphy.broken = nil, true
	require.Equal(t, http.StatusBadGateway, s.ask(pictureOf(gifOfTest)).Code)
	require.Zero(t, s.p.gifs().held.all)
	require.Empty(t, s.p.gifs().held.by)
	require.Zero(t, s.p.gifs().gate.inside())
}

func TestTheAddressOfAPreviewWithoutASiteURL(t *testing.T) {
	s := newGifScene(t)
	for site, want := range map[string]string{"": "", "https://chat.example.com": "", "https://chat.example.com/": "", " https://chat.example.com/a/b/ ": "/a/b"} {
		configuredAs(s.accessScene, &model.Config{ServiceSettings: model.ServiceSettings{SiteURL: model.NewPointer(site)}})
		require.Equal(t, want+"/plugins/ceo.villa.matty/api/v1/gifs/picture?url=", s.p.gifPictureBase(), site)
	}
	configuredAs(s.accessScene, &model.Config{})
	require.Equal(t, "/plugins/ceo.villa.matty/api/v1/gifs/picture?url=", s.p.gifPictureBase())
}

// From 4.14.0: the GIF picker's searches through this server, and /access and
// /me saying so (gif_picker.go).
func TestContractGifPicker(t *testing.T) {
	s := newGifScene(t)

	access := s.serve(http.MethodGet, "/api/v1/access", sceneLetIn, "", nil)
	require.Equal(t, http.StatusOK, access.Code)
	contractFixture(t, "access-gif-search.json", access.Body.Bytes())

	page := s.ask(gifSearchOfTest)
	require.Equal(t, http.StatusOK, page.Code)
	contractFixture(t, "gifs-search.json", page.Body.Bytes())

	s.giphy.err = giphy.ErrLimited
	limited := s.ask(gifSearchOfTest)
	require.Equal(t, http.StatusTooManyRequests, limited.Code)
	contractFixture(t, "refusal-gifs-limited.json", limited.Body.Bytes())

	s.giphy.err = giphy.ErrUnavailable
	unreachable := s.ask(gifSearchOfTest)
	require.Equal(t, http.StatusBadGateway, unreachable.Code)
	contractFixture(t, "refusal-gifs-unreachable.json", unreachable.Body.Bytes())
}
