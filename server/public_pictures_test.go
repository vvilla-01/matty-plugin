package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
	"github.com/stretchr/testify/require"
)

// kvReads is the plugin's API with every KVGet counted: how often each key is
// read, how many bytes that brought, and the most reads there ever were at
// once. pause, when set, runs inside each read, outside every lock.
type kvReads struct {
	plugin.API

	pause func(key string)

	lock  sync.Mutex
	reads map[string]int
	bytes int
	now   int
	most  int
}

func countReads(p *Plugin) *kvReads {
	counted := &kvReads{API: p.API, reads: map[string]int{}}
	p.API = counted

	return counted
}

func (c *kvReads) KVGet(key string) ([]byte, *model.AppError) {
	c.lock.Lock()
	c.reads[key]++
	c.now++
	c.most = max(c.most, c.now)
	c.lock.Unlock()

	if c.pause != nil {
		c.pause(key)
	}
	raw, appErr := c.API.KVGet(key)

	c.lock.Lock()
	c.now--
	c.bytes += len(raw)
	c.lock.Unlock()

	return raw, appErr
}

func (c *kvReads) of(key string) int {
	c.lock.Lock()
	defer c.lock.Unlock()

	return c.reads[key]
}

// askPicture asks for a picture as anybody can: with no session.
func askPicture(p *Plugin, path, ifNoneMatch string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodGet, path, nil)
	if ifNoneMatch != "" {
		request.Header.Set("If-None-Match", ifNoneMatch)
	}
	recorder := httptest.NewRecorder()
	p.ServeHTTP(nil, recorder, request)

	return recorder
}

// publicPicturesScene is a server with an emblem and a picture on an
// announcement's card, both pngBytes, on a node that has read neither yet, and
// for each the address it is served at and the key it is stored under.
func publicPicturesScene(t *testing.T) (w *announceWorld, p *Plugin, pictures map[string]string) {
	t.Helper()

	w = newAnnounceWorld()
	p = w.node(t, true)
	require.Equal(t, http.StatusOK, upload(t, p, brandLogo, pngBytes, announceAdmin).Code)
	path := announcePicturePath(uploadAnnouncePicture(t, p))

	return w, w.node(t, true), map[string]string{
		"/static/brand/logo": brandKey(brandLogo),
		path:                 kvAnnounceImagePrefix + strings.TrimPrefix(path, "/static/announce/"),
	}
}

// announcePicturePath is an uploaded picture's address within the plugin.
func announcePicturePath(address string) string {
	return address[strings.Index(address, "/static/announce/"):]
}

func removeBrand(t *testing.T, p *Plugin, which string) {
	t.Helper()

	recorder := httptest.NewRecorder()
	p.handleBrand(recorder, httptest.NewRequest(http.MethodDelete, "/api/v1/admin/brand?which="+which, nil), announceAdmin)
	require.Equal(t, http.StatusOK, recorder.Code)
}

// A picture anybody may ask for is read from the store once, however often it
// is asked for, and whether the answer is the picture or that it has not
// changed. The answers are the same every time.
func TestAPictureAnybodyMayAskForIsReadFromTheStoreOnce(t *testing.T) {
	_, p, pictures := publicPicturesScene(t)
	counted := countReads(p)

	sum := sha256.Sum256(pngBytes)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`

	for path, key := range pictures {
		first := askPicture(p, path, "")
		require.Equal(t, http.StatusOK, first.Code)
		require.Equal(t, pngBytes, first.Body.Bytes())
		require.Equal(t, "image/png", first.Header().Get("Content-Type"))
		require.Equal(t, etag, first.Header().Get("ETag"))

		unchanged := askPicture(p, path, etag)
		require.Equal(t, http.StatusNotModified, unchanged.Code)
		require.Empty(t, unchanged.Body.Bytes())
		require.Equal(t, etag, unchanged.Header().Get("ETag"))
		require.Equal(t, first.Header().Get("Cache-Control"), unchanged.Header().Get("Cache-Control"))

		for range 5 {
			require.Equal(t, http.StatusNotModified, askPicture(p, path, etag).Code)
			again := askPicture(p, path, `"another"`)
			require.Equal(t, http.StatusOK, again.Code)
			require.Equal(t, first.Header(), again.Header())
			require.Equal(t, pngBytes, again.Body.Bytes())
		}
		require.Equal(t, 1, counted.of(key), path)
	}
}

// However many ask for a picture at the same moment, one read of the store
// answers them all.
func TestSimultaneousRequestsForAPictureShareOneRead(t *testing.T) {
	_, p, pictures := publicPicturesScene(t)
	counted := countReads(p)

	release := make(chan struct{})
	counted.pause = func(key string) {
		if key == brandKey(brandLogo) || strings.HasPrefix(key, kvAnnounceImagePrefix) {
			<-release
		}
	}

	var wait sync.WaitGroup
	codes := make(chan int, 40)
	for path := range pictures {
		for range 20 {
			wait.Go(func() { codes <- askPicture(p, path, "").Code })
		}
	}
	// A moment for all of them to come to the read.
	time.Sleep(50 * time.Millisecond)
	close(release)
	waitGroupOrFail(t, &wait, "a request for a picture was never answered")

	for range 40 {
		require.Equal(t, http.StatusOK, <-codes)
	}
	for path, key := range pictures {
		require.Equal(t, 1, counted.of(key), path)
	}
}

// An upload or a removal shows at the very next request on the node that took
// it and on every other node, whatever each of them has kept.
func TestAChangedPictureShowsAtOnceOnEveryNode(t *testing.T) {
	w, first, _ := publicPicturesScene(t)
	second := w.node(t, true)
	other := []byte("GIF89a" + strings.Repeat("y", 32))

	everywhere := func(path string, code int, body []byte) {
		t.Helper()

		for _, p := range []*Plugin{first, second} {
			// The second time from memory.
			for range 2 {
				answer := askPicture(p, path, "")
				require.Equal(t, code, answer.Code)
				if body != nil {
					require.Equal(t, body, answer.Body.Bytes())
				}
			}
		}
	}

	everywhere("/static/brand/logo", http.StatusOK, pngBytes)
	require.Equal(t, http.StatusOK, upload(t, first, brandLogo, other, announceAdmin).Code)
	everywhere("/static/brand/logo", http.StatusOK, other)
	removeBrand(t, second, brandLogo)
	everywhere("/static/brand/logo", http.StatusNotFound, nil)
	require.Equal(t, http.StatusOK, upload(t, second, brandLogo, pngBytes, announceAdmin).Code)
	everywhere("/static/brand/logo", http.StatusOK, pngBytes)

	// The icon goes back to the built-in one.
	require.Equal(t, http.StatusOK, upload(t, first, brandIcon, other, announceAdmin).Code)
	everywhere("/static/brand/icon", http.StatusOK, other)
	removeBrand(t, first, brandIcon)
	icon, err := staticFiles.ReadFile(brandDefaults[brandIcon])
	require.NoError(t, err)
	everywhere("/static/brand/icon", http.StatusOK, icon)

	// The sweep takes away what no announcement uses.
	path := announcePicturePath(uploadAnnouncePicture(t, first))
	everywhere(path, http.StatusOK, pngBytes)
	w.setClock(w.clock().Add(48 * time.Hour))
	first.sweepAnnounceImages(w.clock())
	everywhere(path, http.StatusNotFound, nil)
}

// Whether there is an emblem and a ghost follows an upload or a removal at the
// very next answer too, on the node that took it and on every other. While
// nothing changes, it is one small read each time.
func TestWhichArtworkThereIsFollowsAtOnceOnEveryNode(t *testing.T) {
	w := newAnnounceWorld()
	first, second := w.node(t, true), w.node(t, true)
	counted := []*kvReads{countReads(first), countReads(second)}

	everywhere := func(art brandArtwork) {
		t.Helper()

		for i, p := range []*Plugin{first, second} {
			require.Equal(t, art, p.artwork())

			clear(counted[i].reads)
			for range 3 {
				require.Equal(t, art, p.artwork())
			}
			require.Equal(t, map[string]int{kvPicturesRevision: 3}, counted[i].reads)
		}
	}

	everywhere(brandArtwork{})
	require.Equal(t, http.StatusOK, upload(t, first, brandLogo, pngBytes, announceAdmin).Code)
	everywhere(brandArtwork{Emblem: true})
	require.Equal(t, http.StatusOK, upload(t, second, brandGhost, pngBytes, announceAdmin).Code)
	everywhere(brandArtwork{Emblem: true, Ghost: true})
	removeBrand(t, first, brandLogo)
	everywhere(brandArtwork{Ghost: true})
	removeBrand(t, second, brandGhost)
	everywhere(brandArtwork{})

	// A store that does not answer takes nothing away.
	require.Equal(t, http.StatusOK, upload(t, first, brandLogo, pngBytes, announceAdmin).Code)
	everywhere(brandArtwork{Emblem: true})
	w.faults.failRead(kvPicturesRevision)
	require.Equal(t, brandArtwork{Emblem: true}, first.artwork())
	require.Equal(t, brandArtwork{Emblem: true}, second.artwork())
}

// A picture read while another is uploaded over it is the answer to whoever
// asked before the upload was done, and to nobody after; so too when the
// store took the upload and then could not note that anything had changed.
func TestAPictureReadDuringAnUploadIsNotAnsweredAfterIt(t *testing.T) {
	for _, noted := range []bool{true, false} {
		w, p, _ := publicPicturesScene(t)
		if !noted {
			w.faults.failWrite(kvPicturesRevision)
		}

		other := []byte("GIF89a" + strings.Repeat("y", 32))
		hookRead(t, p, brandKey(brandLogo), func() {
			require.Equal(t, http.StatusOK, upload(t, p, brandLogo, other, announceAdmin).Code)
		})

		require.Equal(t, http.StatusOK, askPicture(p, "/static/brand/logo", "").Code)
		for range 2 {
			require.Equal(t, other, askPicture(p, "/static/brand/logo", "").Body.Bytes())
		}
	}
}

// Artwork that is not what the last change left, as from a copy of the
// database that is behind, is kept for a second and no longer: neither read
// for every request nor shown for a minute.
func TestArtworkTheLastChangeDidNotLeaveIsKeptOnlyForAMoment(t *testing.T) {
	w := newAnnounceWorld()
	p := w.node(t, true)
	require.Equal(t, http.StatusOK, upload(t, p, brandLogo, pngBytes, announceAdmin).Code)
	before := w.store[brandKey(brandLogo)]
	require.Equal(t, http.StatusOK, upload(t, p, brandLogo, []byte("GIF89a"+strings.Repeat("y", 32)), announceAdmin).Code)

	second := w.node(t, true)
	counted := countReads(second)
	w.store[brandKey(brandLogo)] = before

	for range 5 {
		require.Equal(t, pngBytes, askPicture(second, "/static/brand/logo", "").Body.Bytes())
	}
	require.Equal(t, 1, counted.of(brandKey(brandLogo)))
	for _, entry := range second.publicPictures().kept.entries {
		require.LessOrEqual(t, time.Until(entry.expires), unsettledPictureTTL)
	}

	// So is whether there is any: here the copy does not have the upload yet.
	third := w.node(t, true)
	delete(w.store, brandKey(brandLogo))
	require.Equal(t, brandArtwork{}, third.artwork())
	require.LessOrEqual(t, time.Until(third.artworkSeen.Load().until), unsettledPictureTTL)
}

// What is at an announcement's address never changes, so it is kept for longer
// than the artwork, and shows whatever else is being read.
func TestAnAnnouncementsPictureThatWasReadNeedsNoTurn(t *testing.T) {
	_, p, pictures := publicPicturesScene(t)
	for path := range pictures {
		require.Equal(t, http.StatusOK, askPicture(p, path, "").Code)
	}
	s := p.publicPictures()
	for name, entry := range s.kept.entries {
		if strings.Contains(name, kvAnnounceImagePrefix) {
			require.Greater(t, time.Until(entry.expires), 23*time.Hour, name)
		} else {
			require.LessOrEqual(t, time.Until(entry.expires), keptPictureTTL, name)
		}
	}

	for range maxPictureReads {
		s.reading <- struct{}{}
	}
	s.readWait = time.Millisecond
	for path := range pictures {
		require.Equal(t, http.StatusOK, askPicture(p, path, "").Code, path)
	}
}

// The pictures kept stay within their memory however many are asked for, and
// one that had to go is still known to be unchanged without being read.
func TestTheKeptPicturesStayWithinTheirMemory(t *testing.T) {
	w := newAnnounceWorld()
	p := w.node(t, true)

	big := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, maxAnnounceImageBytes-8)...)
	etags := map[string]string{}
	for range keptPictureBytes/maxAnnounceImageBytes + 2 {
		recorder := announceCall(t, p.handleAnnouncementImage, http.MethodPost, "/api/v1/admin/announcements/image", announceAdmin, big)
		require.Equal(t, http.StatusOK, recorder.Code)
		path := announcePicturePath(strings.TrimSuffix(strings.TrimSpace(recorder.Body.String()), `"}`))

		answer := askPicture(p, path, "")
		require.Equal(t, http.StatusOK, answer.Code)
		require.Len(t, answer.Body.Bytes(), len(big))
		etags[path] = answer.Header().Get("ETag")
		require.LessOrEqual(t, p.publicPictures().kept.bytes, keptPictureBytes)
	}
	require.Less(t, len(p.publicPictures().kept.entries), len(etags), "the test asks for more than fit")

	counted := countReads(p)
	for path, etag := range etags {
		require.Equal(t, http.StatusNotModified, askPicture(p, path, etag).Code)
	}
	require.Equal(t, map[string]int{kvPicturesRevision: len(etags)}, counted.reads)
}

// absentPicture is the address of an announcement's picture there is not, one
// for each number.
func absentPicture(i int) string {
	return fmt.Sprintf("/static/announce/%016x", i)
}

// A picture there is not is one small read, a few of them at once, and leaves
// nothing in memory.
func TestAPictureThereIsNotLeavesNothingInMemory(t *testing.T) {
	_, p, pictures := publicPicturesScene(t)
	p.publicPictures().readWait = time.Hour
	for path := range pictures {
		require.Equal(t, http.StatusOK, askPicture(p, path, "").Code)
	}
	kept := len(p.publicPictures().kept.entries)

	counted := countReads(p)
	counted.pause = func(string) { time.Sleep(time.Millisecond) }

	var wait sync.WaitGroup
	codes := make(chan int, maxPicturesWaiting)
	for i := range maxPicturesWaiting {
		wait.Go(func() { codes <- askPicture(p, absentPicture(i), "").Code })
	}
	waitGroupOrFail(t, &wait, "a request for a picture was never answered")

	for range maxPicturesWaiting {
		require.Equal(t, http.StatusNotFound, <-codes)
	}
	require.LessOrEqual(t, counted.most, maxPictureReads+1, "those reads, and one look at the revision")
	require.LessOrEqual(t, counted.bytes, 100*maxPicturesWaiting, "a look at the revision each, at most")
	require.Len(t, p.publicPictures().kept.entries, kept)
	require.Len(t, p.publicPictures().etags.entries, kept)
}

// holdPictureReads has as many announcements' pictures being read as may be,
// and none of those reads end before release is called.
func holdPictureReads(t *testing.T, p *Plugin) (release func()) {
	t.Helper()

	counted := countReads(p)
	// Room for every read a test makes, so that none waits to say so.
	reading, held := make(chan struct{}, 2*maxPicturesWaiting), make(chan struct{})
	counted.pause = func(key string) {
		if strings.HasPrefix(key, kvAnnounceImagePrefix) {
			reading <- struct{}{}
			<-held
		}
	}

	var wait sync.WaitGroup
	release = sync.OnceFunc(func() {
		close(held)
		waitGroupOrFail(t, &wait, "a request for a picture was never answered")
	})
	t.Cleanup(release)
	for i := range maxPictureReads {
		wait.Go(func() { askPicture(p, absentPicture(i), "") })
	}
	for range maxPictureReads {
		<-reading
	}

	return release
}

// answeredNow is what ask answers, which must not wait for anything held.
func answeredNow[V any](t *testing.T, ask func() V) (answer V) {
	t.Helper()

	var wait sync.WaitGroup
	wait.Go(func() { answer = ask() })
	waitGroupOrFail(t, &wait, "it waited")

	return answer
}

// Which artwork there is, and the artwork itself, is answered whatever is
// asked of announcements' pictures.
func TestTheArtworkWaitsForNoAnnouncementsPicture(t *testing.T) {
	_, p, _ := publicPicturesScene(t)
	p.publicPictures().readWait = time.Hour
	holdPictureReads(t, p)

	require.Equal(t, brandArtwork{Emblem: true}, answeredNow(t, p.artwork))
	for path, code := range map[string]int{
		"/static/brand/logo":  http.StatusOK,
		"/static/brand/ghost": http.StatusNotFound,
		"/static/brand/icon":  http.StatusOK,
	} {
		require.Equal(t, code, answeredNow(t, func() int { return askPicture(p, path, "").Code }), path)
	}
}

// An announcement's picture waits for its turn to be read, and is answered 503
// when that does not come in time. Nobody keeps that answer.
func TestAnAnnouncementsPictureWaitsOnlySoLong(t *testing.T) {
	w, p, _ := publicPicturesScene(t)
	path := announcePicturePath(uploadAnnouncePicture(t, w.node(t, true)))
	p.publicPictures().readWait = time.Millisecond
	release := holdPictureReads(t, p)

	busy := answeredNow(t, func() *httptest.ResponseRecorder { return askPicture(p, path, "") })
	require.Equal(t, http.StatusServiceUnavailable, busy.Code)
	require.Equal(t, "no-store", busy.Header().Get("Cache-Control"))
	require.Contains(t, busy.Body.String(), codeUnavailable)

	release()
	answer := askPicture(p, path, "")
	require.Equal(t, http.StatusOK, answer.Code)
	require.Equal(t, pngBytes, answer.Body.Bytes())
	require.Contains(t, answer.Header().Get("Cache-Control"), "immutable")
}

// Only so many announcements' pictures wait for their turn. The next one is
// answered 503 at once, and those that wait get theirs.
func TestOnlySoManyAnnouncementsPicturesWait(t *testing.T) {
	_, p, _ := publicPicturesScene(t)
	s := p.publicPictures()
	s.readWait = time.Hour
	release := holdPictureReads(t, p)

	var wait sync.WaitGroup
	codes := make(chan int, maxPicturesWaiting)
	for i := range maxPicturesWaiting {
		wait.Go(func() { codes <- askPicture(p, absentPicture(maxPictureReads+i), "").Code })
	}
	require.Eventually(t, func() bool { return len(s.waiting) == maxPicturesWaiting }, 10*time.Second, time.Millisecond)

	next := absentPicture(maxPictureReads + maxPicturesWaiting)
	require.Equal(t, http.StatusServiceUnavailable, answeredNow(t, func() int { return askPicture(p, next, "").Code }))

	release()
	waitGroupOrFail(t, &wait, "a request for a picture was never answered")
	for range maxPicturesWaiting {
		require.Equal(t, http.StatusNotFound, <-codes)
	}
	require.Empty(t, s.waiting)
	require.Empty(t, s.reading)
	require.Equal(t, http.StatusNotFound, askPicture(p, next, "").Code)
}

// Somebody who is gone waits for no picture, and takes it from nobody else who
// asked for the same one.
func TestAnAskerWhoIsGoneWaitsForNoPicture(t *testing.T) {
	w, p, _ := publicPicturesScene(t)
	path := announcePicturePath(uploadAnnouncePicture(t, w.node(t, true)))
	p.publicPictures().readWait = time.Hour
	release := holdPictureReads(t, p)

	ctx, leave := context.WithCancel(context.Background())
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		p.ServeHTTP(nil, httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil))
	}()
	require.Eventually(t, func() bool { return len(p.publicPictures().waiting) == 1 }, 10*time.Second, time.Millisecond)
	stays := make(chan *httptest.ResponseRecorder, 1)
	go func() { stays <- askPicture(p, path, "") }()

	leave()
	waitOrFail(t, gone, "somebody who was gone still waited")
	release()
	answer := <-stays
	require.Equal(t, http.StatusOK, answer.Code)
	require.Equal(t, pngBytes, answer.Body.Bytes())
}

// A store that does not answer is no picture, as it always was, and is
// forgotten the moment it answers again.
func TestAPictureIsServedAgainWhenTheStoreAnswersAgain(t *testing.T) {
	w, p, pictures := publicPicturesScene(t)

	for path, key := range pictures {
		for _, failing := range []string{key, kvPicturesRevision} {
			w.faults.failRead(failing)
			require.Equal(t, http.StatusNotFound, askPicture(p, path, "").Code)
			w.faults.healRead(failing)
		}
		require.Equal(t, http.StatusOK, askPicture(p, path, "").Code)
	}
}

// pieces is an answer that notes how much each write to it was.
type pieces struct {
	*httptest.ResponseRecorder
	most int
}

func (p *pieces) Write(data []byte) (int, error) {
	p.most = max(p.most, len(data))

	return p.ResponseRecorder.Write(data)
}

// An image goes out whole and in pieces, so that an answer under way holds a
// piece of it and not a copy of it all.
func TestAnImageIsWrittenInPieces(t *testing.T) {
	image := bytes.Repeat([]byte("0123456789"), imageWriteBytes/4)
	answer := &pieces{ResponseRecorder: httptest.NewRecorder()}
	writeImage(answer, httptest.NewRequest(http.MethodGet, "/", nil), "image/png", image, "no-cache")

	require.Equal(t, http.StatusOK, answer.Code)
	require.Equal(t, image, answer.Body.Bytes())
	require.Equal(t, imageWriteBytes, answer.most)
}
