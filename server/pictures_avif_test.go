package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// handMaker is an encoder that makes what it is told to, when it is told to.
type handMaker struct {
	made   func(data []byte) ([]byte, error)
	turn   chan struct{}
	closed chan struct{}
}

func (h *handMaker) make(ctx context.Context, data []byte) ([]byte, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-h.turn:
		return h.made(data)
	}
}

func (h *handMaker) close() { close(h.closed) }

// avifScene is a plugin with the test on, one stream live, and an encoder by
// hand that makes half of every picture.
func avifScene(t *testing.T) (*Plugin, *handMaker, string) {
	t.Helper()

	maker := &handMaker{
		made:   func(data []byte) ([]byte, error) { return append([]byte("avif"), data[:len(data)/2]...), nil },
		turn:   make(chan struct{}, 64),
		closed: make(chan struct{}),
	}
	p := stillsPlugin(t)
	p.avifState = &avifTest{start: func(context.Context) (avifMaker, error) { return maker, nil }}
	switchAVIF(p, true)
	t.Cleanup(p.stopAVIFTest)

	return p, maker, p.streamHandle("videokey-dave")
}

// switchAVIF is an admin's save.
func switchAVIF(p *Plugin, on bool) {
	cfg := *p.getConfiguration()
	cfg.TryAVIF = on
	p.setConfiguration(&cfg)
	p.followAVIFTest()
}

func askStill(t *testing.T, p *Plugin, handle, accept, has string) (int, http.Header, []byte) {
	t.Helper()

	response := stillRequestWith(t, p, http.MethodGet, "/api/v1/stills?handle="+handle, nil, "uid-b", map[string]string{
		"Accept": accept, "If-None-Match": has,
	})

	return response.Code, response.Header(), response.Body.Bytes()
}

const browserAccept = "image/avif,image/webp,image/apng,image/svg+xml,image/*,*/*;q=0.8"

func TestTheAVIFTestSendsItsCopies(t *testing.T) {
	p, maker, dave := avifScene(t)
	still := stillWebP(t, 480, 270)
	shareStill(t, p, dave, "uid-a", still)

	// Not made yet: the picture as it is, to everybody.
	code, header, body := askStill(t, p, dave, browserAccept, "")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, pictureWebP, header.Get("Content-Type"))
	require.Equal(t, "Accept", header.Get("Vary"))
	require.Equal(t, still, body)
	webpTag := header.Get("ETag")
	require.Equal(t, 1, p.avifTest().view().Waiting, "asked for once, by the upload")

	maker.turn <- struct{}{}
	require.Eventually(t, func() bool { return p.avifTest().view().Made == 1 }, 5*time.Second, time.Millisecond)

	code, header, body = askStill(t, p, dave, browserAccept, "")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, pictureAVIF, header.Get("Content-Type"))
	require.Equal(t, "Accept", header.Get("Vary"))
	require.Equal(t, "private, no-cache", header.Get("Cache-Control"))
	require.Equal(t, "nosniff", header.Get("X-Content-Type-Options"))
	require.Equal(t, append([]byte("avif"), still[:len(still)/2]...), body)
	avifTag := header.Get("ETag")
	require.NotEqual(t, webpTag, avifTag)

	// Whoever has it in either form has it.
	for _, tag := range []string{webpTag, avifTag} {
		code, header, _ = askStill(t, p, dave, browserAccept, tag)
		require.Equal(t, http.StatusNotModified, code)
		require.Equal(t, tag, header.Get("ETag"))
	}

	// Whoever does not say it can show one gets the picture, also with the
	// copy's tag in hand.
	for _, accept := range []string{"", "*/*", "image/webp,*/*", "image/avif;q=0, image/webp"} {
		code, header, body = askStill(t, p, dave, accept, avifTag)
		require.Equal(t, http.StatusOK, code, accept)
		require.Equal(t, pictureWebP, header.Get("Content-Type"), accept)
		require.Equal(t, still, body, accept)
	}

	counts := p.avifTest().view()
	require.Equal(t, 1, counts.Kept)
	require.Zero(t, counts.Failed+counts.Waiting)
	require.EqualValues(t, len(still), counts.BeforeBytes)
	require.EqualValues(t, len(still)/2+4, counts.AVIFBytes)
	require.EqualValues(t, 1, counts.Served, "a 304 is not a copy sent")

	// Off: nothing of it is left, and the worker is gone.
	switchAVIF(p, false)
	<-maker.closed
	require.Equal(t, avifCounts{}, p.avifTest().view())
	code, header, body = askStill(t, p, dave, browserAccept, "")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, pictureWebP, header.Get("Content-Type"))
	require.Empty(t, header.Get("Vary"))
	require.Equal(t, still, body)
}

func TestAnAVIFNoSmallerIsNotKept(t *testing.T) {
	p, maker, dave := avifScene(t)
	maker.made = func(data []byte) ([]byte, error) { return data, nil }
	still := stillWebP(t, 480, 270)
	shareStill(t, p, dave, "uid-a", still)

	maker.turn <- struct{}{}
	require.Eventually(t, func() bool { return p.avifTest().view().Made == 1 }, 5*time.Second, time.Millisecond)

	_, header, body := askStill(t, p, dave, browserAccept, "")
	require.Equal(t, pictureWebP, header.Get("Content-Type"))
	require.Equal(t, still, body)
	counts := p.avifTest().view()
	require.Zero(t, counts.Kept+counts.Waiting, "nor asked for again")
	require.Zero(t, counts.BeforeBytes+counts.AVIFBytes+counts.Served)
}

func TestAnAVIFThatFailsIsSentAsItWas(t *testing.T) {
	p, maker, dave := avifScene(t)
	maker.made = func([]byte) ([]byte, error) { return nil, errors.New("no") }
	p.avifState.start = func(context.Context) (avifMaker, error) { return maker, nil }
	still := stillWebP(t, 480, 270)
	shareStill(t, p, dave, "uid-a", still)

	maker.turn <- struct{}{}
	require.Eventually(t, func() bool { return p.avifTest().view().Failed == 1 }, 5*time.Second, time.Millisecond)
	_, header, _ := askStill(t, p, dave, browserAccept, "")
	require.Equal(t, pictureWebP, header.Get("Content-Type"))
	require.Zero(t, p.avifTest().view().Waiting)
}

func TestAnEncoderThatCannotStartIsAskedOnce(t *testing.T) {
	p := stillsPlugin(t)
	starts := 0
	p.avifState = &avifTest{start: func(context.Context) (avifMaker, error) {
		starts++
		return nil, errors.New("this machine lets nothing write code")
	}}
	switchAVIF(p, true)

	p.avifTest().want("a", []byte("one"))
	p.avifTest().want("b", []byte("two"))
	require.Eventually(t, func() bool { return p.avifTest().view().Failed == 2 }, 5*time.Second, time.Millisecond)
	p.stopAVIFTest()
	require.Equal(t, 1, starts)
}

// However many pictures are asked for, only so many wait and so much is held.
func TestTheAVIFTestIsBounded(t *testing.T) {
	p, maker, _ := avifScene(t)
	test := p.avifTest()

	for i := range 100 {
		test.want(string(rune('a'+i)), make([]byte, 100))
	}
	require.LessOrEqual(t, test.view().Waiting, maxAVIFWaiting+1, "and the one being made")

	// One at a time, so that none is turned away.
	maker.made = func(data []byte) ([]byte, error) { return data[:len(data)-1], nil }
	close(maker.turn)
	require.Eventually(t, func() bool { return test.view().Waiting == 0 }, 5*time.Second, time.Millisecond)
	for i := range 12 {
		test.want(strings.Repeat("n", i+1), make([]byte, 1<<20))
		require.Eventually(t, func() bool { return test.view().Waiting == 0 }, 5*time.Second, time.Millisecond)
	}
	test.lock.Lock()
	defer test.lock.Unlock()
	require.LessOrEqual(t, test.bytes, maxAVIFBytes)
	require.Contains(t, test.copies, strings.Repeat("n", 12), "the newest stays")
	require.NotContains(t, test.copies, "n")
	held := 0
	for _, one := range test.copies {
		held += len(one.data)
	}
	require.Equal(t, held, test.bytes)
}

// A picture still being made when the test ends, and is begun again, is
// neither counted nor kept by the new one.
func TestAnEndedAVIFTestKeepsNothing(t *testing.T) {
	p, maker, dave := avifScene(t)
	began := make(chan struct{})
	goOn := make(chan struct{})
	maker.made = func(data []byte) ([]byte, error) {
		close(began)
		<-goOn
		return data[:4], nil
	}
	shareStill(t, p, dave, "uid-a", stillWebP(t, 480, 270))
	maker.turn <- struct{}{}
	<-began

	switchAVIF(p, false)
	next := &handMaker{turn: make(chan struct{}), closed: make(chan struct{})}
	p.avifState.lock.Lock()
	p.avifState.start = func(context.Context) (avifMaker, error) { return next, nil }
	p.avifState.lock.Unlock()
	switchAVIF(p, true)
	close(goOn)
	<-maker.closed

	counts := p.avifTest().view()
	require.True(t, counts.On)
	require.Zero(t, counts.Made+counts.Kept+counts.Failed+counts.Waiting)
}

func TestAdminPictures(t *testing.T) {
	p, _ := stillsAdminPlugin(t, map[string][]byte{})
	p.avifState = &avifTest{start: func(context.Context) (avifMaker, error) { return nil, errors.New("not asked to") }}
	switchAVIF(p, true)
	t.Cleanup(p.stopAVIFTest)

	require.Equal(t, http.StatusForbidden, stillRequest(t, p, http.MethodGet, "/api/v1/admin/pictures", nil, "uid-user").Code)
	require.Equal(t, http.StatusMethodNotAllowed, stillRequest(t, p, http.MethodPost, "/api/v1/admin/pictures", nil, "uid-admin").Code)

	response := stillRequest(t, p, http.MethodGet, "/api/v1/admin/pictures", nil, "uid-admin")
	require.Equal(t, http.StatusOK, response.Code)
	require.Equal(t, "no-store", response.Header().Get("Cache-Control"))
	var view avifCounts
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &view))
	require.True(t, view.On)
	since, err := time.Parse(time.RFC3339, view.Since)
	require.NoError(t, err)
	require.WithinDuration(t, time.Now(), since, time.Minute)

	switchAVIF(p, false)
	response = stillRequest(t, p, http.MethodGet, "/api/v1/admin/pictures", nil, "uid-admin")
	require.JSONEq(t, `{"on": false}`, response.Body.String())
}

func TestTheSnapshotSaysWhatPicturesMayBe(t *testing.T) {
	p, _, _ := avifScene(t)

	word := func() string {
		said, err := json.Marshal(p.picturesWord())
		require.NoError(t, err)
		return string(said)
	}
	require.JSONEq(t, `{"types": ["image/webp"], "avif": true}`, word())
	switchAVIF(p, false)
	require.JSONEq(t, `{"types": ["image/webp"]}`, word())
}

// The library itself, on this machine.
func TestLibAVIFMakesAClipPicture(t *testing.T) {
	maker, err := startLibAVIF(t.Context())
	require.NoError(t, err)
	defer maker.close()

	made, err := maker.make(t.Context(), stillJPEG(t, 640, 360))
	require.NoError(t, err)
	require.Equal(t, "ftypavif", string(made[4:12]))

	made, err = maker.make(t.Context(), stillWebP(t, 480, 270))
	require.NoError(t, err)
	require.Equal(t, "ftypavif", string(made[4:12]))

	_, err = maker.make(t.Context(), stillJPEG(t, 2560, 1440))
	require.ErrorIs(t, err, errPictureTooLarge)
	_, err = maker.make(t.Context(), []byte("not a picture"))
	require.Error(t, err)
}
