package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/stretchr/testify/require"

	"github.com/vvilla-01/matty-plugin/server/giphy"
)

// keptGifScene is the GIF picker with everything kept, as it is by default, on a
// disk of its own.
type keptGifScene struct {
	*gifScene

	dir  string
	tidy func()
}

func newKeptGifScene(t *testing.T) *keptGifScene {
	t.Helper()

	files := t.TempDir()
	s := &keptGifScene{gifScene: newGifScene(t), dir: filepath.Join(files, manifestID, gifPreviewsDir)}
	s.giphy.body, s.giphy.stock = "RIFF\x10\x00\x00\x00WEBPVP8 rest", 500
	configuredAs(s.accessScene, localFiles(files))
	s.p.gifs().shelf.freeSpace = plentyOfRoom
	s.p.gifs().shelf.every = func(_ time.Duration, run func()) clipsJob {
		s.tidy = run
		return &fakeClipsJob{run: run}
	}
	s.set(func(cfg *configuration) { cfg.KeepGifs, cfg.KeepGifsMB = true, 100 })
	s.p.startGifs()
	s.p.gifs().shelf.pending.Wait()
	t.Cleanup(s.p.stopGifs)

	return s
}

func localFiles(directory string) *model.Config {
	return &model.Config{FileSettings: model.FileSettings{DriverName: model.NewPointer(model.ImageDriverLocal), Directory: model.NewPointer(directory)}}
}

// set changes the settings as a save does.
func (s *keptGifScene) set(change func(cfg *configuration)) {
	s.change(change)
	s.p.gifsConfigured(s.p.getConfiguration())
	s.p.gifs().shelf.pending.Wait()
}

// page is what a picker gets for target, by the GIFs' ids.
func (s *keptGifScene) page(target string) (ids []string, page giphy.Page) {
	s.t.Helper()
	answer := s.ask(target)
	require.Equal(s.t, http.StatusOK, answer.Code, answer.Body.String())
	require.NoError(s.t, json.Unmarshal(answer.Body.Bytes(), &page))
	for _, gif := range page.Data {
		ids = append(ids, gif.ID)
	}

	return ids, page
}

func (s *keptGifScene) files() []string {
	entries, _ := os.ReadDir(s.dir)
	names := []string{}
	for _, entry := range entries {
		names = append(names, entry.Name())
	}

	return names
}

func searchFor(words string, offset, limit int) string {
	return fmt.Sprintf("/api/v1/gifs/search?api_key=Key1&q=%s&limit=%d&offset=%d&rating=g", url.QueryEscape(words), limit, offset)
}

func numberedGifs(from, to int) []string {
	ids := []string{}
	for i := from; i < to; i++ {
		ids = append(ids, fmt.Sprint("gif", i))
	}

	return ids
}

// The web's picker asks for ten at a time, which is ten times the key's limit for
// a hundred GIFs. GIPHY is asked twice.
func TestScrollingAsksGiphyForFiftyAtATime(t *testing.T) {
	s := newKeptGifScene(t)
	for from := 0; from < 100; from += 10 {
		ids, page := s.page(searchFor("cat", from, 10))
		require.Equal(t, numberedGifs(from, from+10), ids)
		require.Equal(t, giphy.Pagination{Total: model.NewPointer(500), Count: 10, Offset: from}, page.Pagination)
		require.True(t, strings.HasPrefix(page.Data[0].Images["fixed_width"].WebP, "/plugins/ceo.villa.matty/api/v1/gifs/picture?url="))
		require.True(t, strings.HasPrefix(page.Data[0].Images["fixed_height"].URL, "https://media2.giphy.com/"), "what is posted is GIPHY's own")
	}
	require.Equal(t, []string{
		"https://api.giphy.com/v1/gifs/search?api_key=Key1&limit=50&offset=0&q=cat&rating=g",
		"https://api.giphy.com/v1/gifs/search?api_key=Key1&limit=50&offset=50&q=cat&rating=g",
	}, s.giphy.asked)

	// To the last one.
	s.giphy.stock = 53
	ids, page := s.page(searchFor("dog", 50, 10))
	require.Equal(t, numberedGifs(50, 53), ids)
	require.Equal(t, 53, page.Pagination.Offset+page.Pagination.Count, "by which the picker knows that this is all")
}

func TestASearchIsKeptForWhoeverComesNext(t *testing.T) {
	s := newKeptGifScene(t)
	first, _ := s.page(searchFor("happy cat", 0, 50))
	again, _ := s.page(searchFor(" Happy  CAT ", 0, 50))
	require.Equal(t, first, again)
	require.Equal(t, http.StatusOK, s.serve(http.MethodGet, searchFor("happy cat", 0, 50), sceneLetIn, "", nil).Code)
	require.Len(t, s.giphy.asked, 1)

	// Another key, rating or language is another answer.
	for i, other := range []string{"&lang=de", "&own=1"} {
		target := searchFor("happy cat", 0, 50) + other
		if other == "&own=1" {
			target = strings.Replace(target, "Key1", "Key7", 1)
		}
		s.page(target)
		require.Len(t, s.giphy.asked, i+2)
	}
	s.set(func(cfg *configuration) { cfg.GifRating = "r" })
	s.page(searchFor("happy cat", 0, 50))
	require.Len(t, s.giphy.asked, 4)
	require.Contains(t, s.giphy.asked[3], "rating=r")
}

func TestAKeptSearchGetsOld(t *testing.T) {
	s := newKeptGifScene(t)
	const trending = "/api/v1/gifs/trending?api_key=Key1&limit=10"
	asked := func() int { pages, _ := s.giphy.counts(); return pages }

	s.page(trending)
	s.page(searchFor("cat", 0, 10))
	s.clock.advance(gifTrendingFresh)
	s.page(trending)
	s.page(searchFor("cat", 0, 10))
	require.Equal(t, 3, asked(), "what is trending is asked for again")
	s.clock.advance(gifSearchFresh)
	s.page(searchFor("cat", 0, 10))
	require.Equal(t, 4, asked())

	// It stands in while there is no other to be had, but not for a key that
	// GIPHY doesn't take: nobody would learn of it.
	s.clock.advance(gifSearchFresh)
	for err, want := range map[error]int{giphy.ErrLimited: http.StatusOK, giphy.ErrUnavailable: http.StatusOK, giphy.ErrKey: http.StatusBadGateway, giphy.ErrRefused: http.StatusBadGateway} {
		s.giphy.err = err
		require.Equal(t, want, s.ask(searchFor("cat", 0, 10)).Code, err)
	}
	s.giphy.err = giphy.ErrLimited
	require.Equal(t, http.StatusTooManyRequests, s.ask(searchFor("something else", 0, 10)).Code)
	s.giphy.err = nil
	s.page(searchFor("something else", 0, 10))
	require.Contains(t, s.giphy.asked[len(s.giphy.asked)-1], "something", "a refusal is not kept")
}

func TestAPageAcrossTwoBlocks(t *testing.T) {
	s := newKeptGifScene(t)
	ids, page := s.page(searchFor("cat", 47, 50))
	require.Equal(t, numberedGifs(47, 97), ids)
	require.Equal(t, 50, page.Pagination.Count)
	require.Len(t, s.giphy.asked, 2)

	// Where the second can't be had, the first has some.
	s.page(searchFor("dog", 0, 10))
	s.giphy.err = giphy.ErrLimited
	ids, page = s.page(searchFor("dog", 47, 50))
	require.Equal(t, numberedGifs(47, 50), ids)
	require.Equal(t, 3, page.Pagination.Count)
}

// GIPHY answers with fewer than it was asked for: its library would stop at a page
// without one.
func TestAShortBlockIsNotTheEnd(t *testing.T) {
	s := newKeptGifScene(t)
	s.giphy.short = 38
	ids, page := s.page(searchFor("cat", 30, 10))
	require.Equal(t, numberedGifs(30, 38), ids)
	require.Equal(t, 10, page.Pagination.Count)
	ids, page = s.page(searchFor("cat", 40, 10))
	require.Equal(t, numberedGifs(50, 60), ids)
	require.Equal(t, giphy.Pagination{Total: model.NewPointer(500), Count: 20, Offset: 40}, page.Pagination, "on to 60")
	require.Len(t, s.giphy.asked, 2)

	// Not on and on.
	s.giphy.short = 1
	ids, _ = s.page(searchFor("dog", 10, 10))
	require.Equal(t, numberedGifs(50, 51), ids)
	require.Len(t, s.giphy.asked, 4)
}

// GIPHY goes on being asked for whoever has left, who keeps their place meanwhile.
func TestLeavingASearchDoesNotMakeRoomForAnother(t *testing.T) {
	s := newKeptGifScene(t)
	s.giphy.holdPages = make(chan struct{})

	var all sync.WaitGroup
	for i := range 3 * gifSearchesPending {
		ctx, cancel := context.WithCancel(context.Background())
		request := httptest.NewRequest(http.MethodGet, searchFor(fmt.Sprint("cat ", i), 0, 10), nil).WithContext(ctx)
		request.Header.Set("Mattermost-User-Id", sceneLocked)
		all.Add(1)
		go func() {
			defer all.Done()
			s.p.ServeHTTP(nil, httptest.NewRecorder(), request)
		}()
		time.Sleep(5 * time.Millisecond)
		cancel()
	}
	pages, _ := s.giphy.counts()
	require.Equal(t, gifSearchesPending, pages)
	close(s.giphy.holdPages)
	all.Wait()

	// And what came is there for the next.
	s.page(searchFor("cat 0", 0, 10))
	pages, _ = s.giphy.counts()
	require.Equal(t, gifSearchesPending, pages)
}

func TestEveryKeyThatIsNoneIsSaid(t *testing.T) {
	s := newKeptGifScene(t)
	s.giphy.err = giphy.ErrKey
	said := func() (lines int) {
		for _, call := range s.api.Calls {
			if call.Method == "LogWarn" && call.Arguments[0] == gifOwnKeyLog {
				lines++
			}
		}
		return lines
	}
	s.ask(searchFor("cat", 0, 10))
	require.Zero(t, said(), "Mattermost's")
	for i, key := range []string{"typo", "another"} {
		s.set(func(cfg *configuration) { cfg.GiphyAPIKey = key })
		for range 3 {
			require.Equal(t, http.StatusBadGateway, s.ask(searchFor("cat", 0, 10)).Code)
		}
		require.Equal(t, i+1, said(), "once for each")
	}
}

func TestTheSameSearchAtTheSameTimeIsOne(t *testing.T) {
	s := newKeptGifScene(t)
	s.giphy.holdPages = make(chan struct{})

	var all sync.WaitGroup
	codes := make(chan int, 10)
	for i := range 10 {
		all.Add(1)
		go func() {
			defer all.Done()
			codes <- s.serve(http.MethodGet, searchFor("cat", i%5*10, 10), []string{sceneLocked, sceneLetIn}[i%2], "", nil).Code
		}()
	}
	require.Eventually(t, func() bool { pages, _ := s.giphy.counts(); return pages == 1 }, 5*time.Second, time.Millisecond)
	time.Sleep(20 * time.Millisecond)
	close(s.giphy.holdPages)
	all.Wait()
	close(codes)
	for code := range codes {
		require.Equal(t, http.StatusOK, code)
	}
	require.Len(t, s.giphy.asked, 1)
}

// The admin's key takes the place of Mattermost's, in what GIPHY is asked and
// nowhere else.
func TestTheAdminsKeyStaysHere(t *testing.T) {
	for name, keep := range map[string]bool{"kept": true, "not kept": false} {
		s := newKeptGifScene(t)
		s.set(func(cfg *configuration) { cfg.GiphyAPIKey, cfg.GifRating, cfg.KeepGifs = "AdminsKey", "any", keep })
		keyOf := func() (key, rating string) {
			asked, err := url.Parse(s.giphy.asked[len(s.giphy.asked)-1])
			require.NoError(t, err)
			return asked.Query().Get("api_key"), asked.Query().Get("rating")
		}

		answers := []*httptest.ResponseRecorder{}
		for target, want := range map[string]string{
			searchFor("cat", 0, 10): "AdminsKey", "/api/v1/gifs/trending?api_key=Key1&rating=g": "AdminsKey", searchFor("cat", 0, 10) + "&own=0": "AdminsKey",
			searchFor("cat", 50, 10) + "&own=1": "Key1", "/api/v1/gifs/trending?api_key=Key1&rating=r&own=1": "Key1",
		} {
			s.set(func(cfg *configuration) { cfg.KeepGifs = !keep })
			s.set(func(cfg *configuration) { cfg.KeepGifs = keep })
			answer := s.ask(target)
			require.Equal(t, http.StatusOK, answer.Code)
			answers = append(answers, answer)
			key, rating := keyOf()
			require.Equal(t, want, key, "%s, %s", target, name)
			require.Empty(t, rating, "the admin's word counts for everybody")
		}

		// Refused, sent on, and what everybody is told.
		s.giphy.err = giphy.ErrKey
		answers = append(answers, s.ask(searchFor("dog", 0, 10)), s.ask(searchFor("dog", 0, 10)+"&own=1"))
		require.Equal(t, http.StatusBadGateway, answers[len(answers)-2].Code)
		s.set(func(cfg *configuration) { cfg.ProxyGifPicker = false })
		sent := s.ask(searchFor("cat", 0, 10))
		require.Equal(t, http.StatusTemporaryRedirect, sent.Code)
		require.Equal(t, "https://api.giphy.com/v1/gifs/search?api_key=Key1&limit=10&offset=0&q=cat&rating=g", sent.Header().Get("Location"), "as they asked")
		for _, target := range []string{"/api/v1/access", "/api/v1/me"} {
			answers = append(answers, s.serve(http.MethodGet, target, sceneLetIn, "", nil))
		}
		for _, answer := range append(answers, sent) {
			require.NotContains(t, answer.Body.String()+fmt.Sprint(answer.Header()), "AdminsKey")
		}

		warned := []string{}
		for _, call := range s.api.Calls {
			if strings.HasPrefix(call.Method, "Log") {
				encoded, _ := json.Marshal(call.Arguments)
				require.NotContains(t, string(encoded), "AdminsKey")
				if call.Method == "LogWarn" {
					warned = append(warned, call.Arguments[0].(string))
				}
			}
		}
		require.Equal(t, []string{gifOwnKeyLog}, warned, "of the admin's key, and not of somebody's own")
	}
}

func TestAPreviewIsFetchedOnce(t *testing.T) {
	s := newKeptGifScene(t)
	const plain = "https://media.giphy.com/media/JIX9t2j0ZTN9S/200w.webp"
	get := func(address, who string) *httptest.ResponseRecorder {
		answer := s.serve(http.MethodGet, pictureOf(address), who, "", nil)
		require.Equal(t, http.StatusOK, answer.Code, answer.Body.String())
		require.Equal(t, s.giphy.body, answer.Body.String())
		require.Equal(t, "image/webp", answer.Header().Get("Content-Type"))
		require.Equal(t, "nosniff", answer.Header().Get("X-Content-Type-Options"))

		return answer
	}

	first := get(gifOfTest, sceneLocked)
	second := get(strings.Replace(gifOfTest, "v1.Y2lkPTc5", "v1.other", 1), sceneLetIn)
	require.Equal(t, first.Header(), second.Header())
	require.Equal(t, []string{plain}, s.giphy.pictures, "at an address nobody can have made up")
	require.Len(t, s.files(), 1)
	require.Regexp(t, mediaDiskNamePattern, s.files()[0])
	require.Zero(t, s.p.gifs().held.all)
	require.Zero(t, s.p.gifs().gate.inside())

	// Also after a restart.
	s.p.stopGifs()
	s.p.startGifs()
	s.p.gifs().shelf.pending.Wait()
	get(gifOfTest, sceneLocked)
	require.Len(t, s.giphy.pictures, 1)

	// One that a power cut broke, or that is another GIF's, is fetched again.
	path := filepath.Join(s.dir, s.files()[0])
	whole, err := os.ReadFile(path)
	require.NoError(t, err)
	for i, broken := range [][]byte{whole[:len(whole)-1], append(whole[:len(whole)-1:len(whole)-1], 0), {}, whole[:32], append(gifPreviewSum("another/200w.webp", []byte(s.giphy.body)), s.giphy.body...)} {
		require.NoError(t, os.WriteFile(path, broken, 0o600))
		get(gifOfTest, sceneLocked)
		require.Len(t, s.giphy.pictures, i+2)
	}
	get(gifOfTest, sceneLocked)
	require.Len(t, s.giphy.pictures, 6)
	require.Zero(t, s.p.gifs().held.all)
}

// GIPHY may have a picture only where its answer says, which is then handed on and
// not kept: anybody can ask for such an address.
func TestAPreviewWithoutAPlainAddress(t *testing.T) {
	s := newKeptGifScene(t)
	s.giphy.gone = "https://media.giphy.com/media/"
	for _, address := range []string{gifOfTest, "https://i.giphy.com/JIX9t2j0ZTN9S.webp"} {
		require.Equal(t, http.StatusOK, s.ask(pictureOf(address)).Code)
		require.Equal(t, address, s.giphy.pictures[len(s.giphy.pictures)-1])
	}
	require.Empty(t, s.files())

	s.giphy.gone = "https://"
	require.Equal(t, http.StatusNotFound, s.ask(pictureOf(gifOfTest)).Code)
	require.Zero(t, s.p.gifs().held.all)
}

func previewOf(number int) string {
	return fmt.Sprintf("https://media2.giphy.com/media/v1.Y2lkPTc5/gif%d/200w.webp", number)
}

func TestTheOldestPreviewsMakeRoom(t *testing.T) {
	s := newKeptGifScene(t)
	s.set(func(cfg *configuration) { cfg.KeepGifsMB = 10 })
	s.giphy.body += strings.Repeat("a", 1<<20)
	fetched := func(number int) bool {
		before := len(s.giphy.pictures)
		require.Equal(t, http.StatusOK, s.ask(pictureOf(previewOf(number))).Code)
		return len(s.giphy.pictures) > before
	}
	size := func() (all int64) {
		for _, name := range s.files() {
			info, err := os.Stat(filepath.Join(s.dir, name))
			require.NoError(t, err)
			all += info.Size()
		}
		return all
	}

	for i := range 9 {
		s.clock.advance(time.Minute)
		require.True(t, fetched(i))
	}
	require.Len(t, s.files(), 9)

	// The first one is looked at again, so the second one is the oldest now.
	s.clock.advance(gifPreviewSeenEvery)
	require.False(t, fetched(0))
	require.True(t, fetched(9))
	require.LessOrEqual(t, size(), int64(10<<20))
	require.Less(t, len(s.files()), 10)
	require.False(t, fetched(0))
	require.False(t, fetched(9))
	require.True(t, fetched(1))

	for i := range 40 {
		require.True(t, fetched(100+i))
		require.LessOrEqual(t, size(), int64(10<<20))
	}

	// One that would take most of it is not kept.
	s.giphy.body += strings.Repeat("a", 1<<19)
	require.True(t, fetched(200))
	require.True(t, fetched(200))

	// Less room than there is, and more of it again.
	s.set(func(cfg *configuration) { cfg.KeepGifsMB = 100 })
	require.True(t, fetched(200))
	require.False(t, fetched(200))
}

func TestWhatNobodyLooksAtGoes(t *testing.T) {
	s := newKeptGifScene(t)
	require.Equal(t, http.StatusOK, s.ask(pictureOf(previewOf(1))).Code)
	s.clock.advance(gifPreviewUnseen / 2)
	require.Equal(t, http.StatusOK, s.ask(pictureOf(previewOf(2))).Code)
	require.NoError(t, os.WriteFile(filepath.Join(s.dir, "somebody-elses.txt"), nil, 0o600))
	s.clock.advance(gifPreviewUnseen / 2)
	s.tidy()
	require.ElementsMatch(t, []string{gifPreviewFile("gif2/200w.webp"), "somebody-elses.txt"}, s.files())
}

func TestSwitchedOffNothingIsKept(t *testing.T) {
	for name, off := range map[string]func(cfg *configuration){
		"the switch":          func(cfg *configuration) { cfg.KeepGifs = false },
		"the whole of it":     func(cfg *configuration) { cfg.ProxyGifPicker = false },
		"GIPHY is left alone": func(cfg *configuration) { cfg.KeepPicturesExcept = "giphy.com" },
	} {
		s := newKeptGifScene(t)
		s.page(searchFor("cat", 0, 10))
		require.Equal(t, http.StatusOK, s.ask(pictureOf(gifOfTest)).Code)
		require.Len(t, s.files(), 1)

		s.set(off)
		require.NoDirExists(t, s.dir, name)
		require.Empty(t, s.p.gifs().pages.kept.entries, name)

		s.set(func(cfg *configuration) { cfg.ProxyGifPicker, cfg.KeepGifs, cfg.KeepPicturesExcept = true, true, "" })
		s.set(func(cfg *configuration) { cfg.KeepGifs = false })
		s.giphy.asked, s.giphy.pictures = nil, nil
		for range 2 {
			ids, _ := s.page(searchFor("cat", 10, 10))
			require.Equal(t, numberedGifs(10, 20), ids)
			require.Equal(t, http.StatusOK, s.ask(pictureOf(gifOfTest)).Code)
		}
		require.Equal(t, []string{"https://api.giphy.com/v1/gifs/search?api_key=Key1&limit=10&offset=10&q=cat&rating=g", "https://api.giphy.com/v1/gifs/search?api_key=Key1&limit=10&offset=10&q=cat&rating=g"},
			s.giphy.asked, "as they ask")
		require.Equal(t, []string{gifOfTest, gifOfTest}, s.giphy.pictures)
		require.NoDirExists(t, s.dir)
	}
}

// A disk that takes nothing, or none at all, costs the copies and nothing else.
func TestThePickerNeedsNoDisk(t *testing.T) {
	works := func(s *keptGifScene, name string) {
		for range 2 {
			require.Equal(t, http.StatusOK, s.ask(pictureOf(gifOfTest)).Code, name)
			s.page(searchFor("cat", 0, 10))
		}
		require.Len(t, s.giphy.pictures, 2, name)
		require.Len(t, s.giphy.asked, 1, "searches are still kept: %s", name)
	}

	s := newKeptGifScene(t)
	configuredAs(s.accessScene, &model.Config{FileSettings: model.FileSettings{DriverName: model.NewPointer(model.ImageDriverS3), Directory: model.NewPointer("")}})
	s.p.startGifs()
	works(s, "files somewhere else")
	s.api.AssertCalled(t, "LogInfo", gifNoDiskLog, "reason", gifNotLocal)

	s = newKeptGifScene(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(s.dir), 0o750))
	require.NoError(t, os.WriteFile(s.dir, nil, 0o600))
	works(s, "a file in its place")

	s = newKeptGifScene(t)
	s.p.gifs().shelf.freeSpace = func(string) (uint64, uint64, bool) { return 1 << 20, 100 << 30, true }
	works(s, "a disk that is full")
	require.Empty(t, s.files())
}

func TestTheGifSettings(t *testing.T) {
	for typed, want := range map[int]int{-1: 10, 0: 100, 1: 10, 40: 40, 99999: 5000} {
		cfg := &configuration{KeepGifsMB: typed}
		cfg.normalize()
		require.Equal(t, want, cfg.KeepGifsMB)
	}
	for typed, want := range map[string]string{"": "g", "g": "g", "pg-13": "pg-13", "r": "r", "any": "any", "nc-17": "g"} {
		cfg := &configuration{GifRating: typed}
		cfg.normalize()
		require.Equal(t, want, cfg.GifRating)
	}
	for typed, want := range map[string]string{" Key1\n": "Key1", redactedSetting: ""} {
		cfg := &configuration{GiphyAPIKey: typed}
		cfg.normalize()
		require.Equal(t, want, cfg.GiphyAPIKey)
	}
	defaults := manifestDefaults(t)
	require.Equal(t, true, defaults["KeepGifs"])
	require.EqualValues(t, keepGifsDefaultMB, defaults["KeepGifsMB"])
	require.Equal(t, "g", defaults["GifRating"])
}
