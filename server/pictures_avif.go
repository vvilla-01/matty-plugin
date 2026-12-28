package main

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gen2brain/avif"
)

// The AVIF test: whether AVIF, which is smaller than WebP and takes far longer
// to make, is worth moving to. While an admin has the switch on (TryAVIF), the
// server makes an AVIF copy of every live still, and of every clip picture
// somebody asks for, beside the picture itself, and answers a browser or app
// that says it can show one with the copy. What came of it, how much smaller
// and how much slower, is counted for the System Console.
//
// It is a test, so it leaves nothing behind. The copies are in memory only, a
// picture that is no smaller as AVIF keeps no copy, the picture that was sent
// is always kept and still answers everybody else, and switching the test off
// drops the lot. Nobody can send an AVIF to these routes: this server has no
// way to read one, and never has a picture only some can see.
//
// Making one takes a second or so of one processor and about 130 MB while it
// does, so one is made at a time, by one worker, and a queue that is full
// takes no more: those pictures are simply sent as they are.

const (
	pictureAVIF = "image/avif"

	// About as good as our WebP looks, made from the same original (SSIMULACRA
	// 2): for that a live still needs 60 or so and a clip picture 66, and comes
	// out a tenth and a quarter smaller. The copies here are made from the
	// picture as it was sent, which is no original any more, so they look a
	// little softer than that; their size is what counts. A speed of 6 saves 7%
	// more and takes four times as long.
	avifQuality = 63
	avifSpeed   = 8

	// What is held at once, in bytes and in pictures looked at, and how many
	// may wait their turn.
	maxAVIFBytes   = 8 << 20
	maxAVIFCopies  = 1024
	maxAVIFWaiting = 16

	// A picture larger than this has no business here; both kinds are
	// smaller. And the longest one may take.
	maxAVIFPixels = 1920 * 1080
	avifPatience  = 30 * time.Second
)

// avifCopy is what became of one picture: its AVIF, or nothing when it came
// out no smaller or could not be made, so that it is not tried again.
type avifCopy struct {
	data []byte
	used time.Time
}

type avifWanted struct {
	name string
	data []byte
}

// avifMaker makes an AVIF of a picture's bytes. The library, but for a test.
type avifMaker interface {
	make(ctx context.Context, data []byte) ([]byte, error)
	close()
}

// avifTest is the test's memory, empty while it is off.
type avifTest struct {
	start func(ctx context.Context) (avifMaker, error)

	lock    sync.Mutex
	stop    context.CancelFunc
	done    chan struct{}
	waiting chan avifWanted
	queued  map[string]bool
	copies  map[string]*avifCopy
	bytes   int
	counts  avifCounts
}

// avifCounts is the answer to GET /api/v1/admin/pictures: how the test goes on
// this server since it was switched on or the plugin started. Made is every
// picture that became an AVIF, and Kept those that came out smaller; the bytes
// are of the kept ones, before and as AVIF, and the milliseconds of all made.
type avifCounts struct {
	On          bool   `json:"on"`
	Since       string `json:"since,omitempty"`
	Made        int    `json:"made,omitempty"`
	Kept        int    `json:"kept,omitempty"`
	Failed      int    `json:"failed,omitempty"`
	Waiting     int    `json:"waiting,omitempty"`
	BeforeBytes int64  `json:"beforeBytes,omitempty"`
	AVIFBytes   int64  `json:"avifBytes,omitempty"`
	Millis      int64  `json:"millis,omitempty"`
	Served      int64  `json:"served,omitempty"`
}

// picturesView is what the snapshot says about pictures: which types the
// uploads of them take beside what they always did, which types photos in
// messages may be, beside what they always could (photo_previews.go), and
// whether the AVIF test is on, which is when Matty offers to send photos as
// AVIF too.
type picturesView struct {
	Types  []string `json:"types"`
	Photos []string `json:"photos,omitempty"`
	AVIF   bool     `json:"avif,omitempty"`
}

// picturesWord is the snapshot's word about pictures, under the settings in
// force.
func (p *Plugin) picturesWord() *picturesView {
	return &picturesView{Types: picturesTaken, Photos: p.photosWord(), AVIF: p.getConfiguration().TryAVIF}
}

func (p *Plugin) avifTest() *avifTest {
	p.avifOnce.Do(func() {
		if p.avifState == nil {
			p.avifState = &avifTest{start: startLibAVIF}
		}
	})

	return p.avifState
}

// followAVIFTest starts the test or ends it, as the setting in force says.
// Ending it does not wait for a picture being made: that one is dropped.
func (p *Plugin) followAVIFTest() {
	t := p.avifTest()

	t.lock.Lock()
	defer t.lock.Unlock()

	if on := p.getConfiguration().TryAVIF; on == (t.stop != nil) {
		return
	} else if !on {
		t.end()
		return
	}

	ctx, stop := context.WithCancel(context.Background())
	waiting, done := make(chan avifWanted, maxAVIFWaiting), make(chan struct{})
	t.stop, t.waiting, t.done = stop, waiting, done
	t.queued, t.copies = map[string]bool{}, map[string]*avifCopy{}
	t.counts = avifCounts{On: true, Since: time.Now().UTC().Format(time.RFC3339)}

	p.goSafely("making AVIF copies", func() {
		defer close(done)
		p.makeAVIFCopies(ctx, t, waiting)
	})
}

// end drops everything the test holds and tells its worker to stop. Under lock.
func (t *avifTest) end() {
	if t.stop == nil {
		return
	}

	t.stop()
	t.stop, t.waiting, t.queued, t.copies, t.bytes = nil, nil, nil, nil, 0
	t.counts = avifCounts{}
}

// stopAVIFTest ends the test and waits, for a moment, for its worker to go.
func (p *Plugin) stopAVIFTest() {
	t := p.avifTest()

	t.lock.Lock()
	done := t.done
	t.end()
	t.lock.Unlock()

	if done == nil {
		return
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
}

// want is the AVIF of a picture, if there is one, and asks for one to be made
// if nobody has. The name is the picture's ETag, and so its contents.
func (t *avifTest) want(name string, data []byte) []byte {
	t.lock.Lock()
	defer t.lock.Unlock()

	if t.stop == nil {
		return nil
	}
	if held := t.copies[name]; held != nil {
		held.used = time.Now()
		return held.data
	}
	if t.queued[name] {
		return nil
	}

	select {
	case t.waiting <- avifWanted{name: name, data: data}:
		t.queued[name] = true
	default:
	}

	return nil
}

// makeAVIFCopies is the worker: it makes the copies asked for, one after the
// other, until the test ends. The encoder is started with the first of them,
// which takes a few seconds, and once only: where it cannot start, every
// picture counts as failed and is sent as it is.
func (p *Plugin) makeAVIFCopies(ctx context.Context, t *avifTest, waiting <-chan avifWanted) {
	var maker avifMaker
	var refused error
	defer func() {
		if maker != nil {
			maker.close()
		}
	}()

	for {
		var wanted avifWanted
		select {
		case <-ctx.Done():
			return
		case wanted = <-waiting:
		}

		if maker == nil && refused == nil {
			if maker, refused = t.start(ctx); refused != nil {
				maker = nil
				if ctx.Err() == nil {
					p.API.LogWarn("This server cannot make AVIF pictures, so the AVIF test does nothing here", "error", refused.Error())
				}
			}
		}

		var made []byte
		err := refused
		began := time.Now()
		if err == nil {
			patience, enough := context.WithTimeout(ctx, avifPatience)
			made, err = maker.make(patience, wanted.data)
			enough()
			if err != nil && ctx.Err() == nil {
				p.API.LogDebug("A picture could not be made into an AVIF", "error", err.Error())
			}
		}
		t.keep(ctx, wanted, made, err, time.Since(began))
	}
}

// keep notes what became of a picture. A test that ended meanwhile, and one
// begun since, hears nothing of it.
func (t *avifTest) keep(ctx context.Context, wanted avifWanted, made []byte, err error, took time.Duration) {
	t.lock.Lock()
	defer t.lock.Unlock()

	if ctx.Err() != nil {
		return
	}
	delete(t.queued, wanted.name)

	result := &avifCopy{used: time.Now()}
	switch {
	case err != nil:
		t.counts.Failed++
	default:
		t.counts.Made++
		t.counts.Millis += took.Milliseconds()
		if len(made) < len(wanted.data) {
			t.counts.Kept++
			t.counts.BeforeBytes += int64(len(wanted.data))
			t.counts.AVIFBytes += int64(len(made))
			result.data = made
		}
	}
	t.copies[wanted.name] = result
	t.bytes += len(result.data)

	// The ones asked for longest ago make room.
	for len(t.copies) > maxAVIFCopies || t.bytes > maxAVIFBytes {
		oldest := ""
		for name, held := range t.copies {
			if oldest == "" || held.used.Before(t.copies[oldest].used) {
				oldest = name
			}
		}
		t.bytes -= len(t.copies[oldest].data)
		delete(t.copies, oldest)
	}
}

// sent counts a copy that went out.
func (t *avifTest) sent() {
	t.lock.Lock()
	defer t.lock.Unlock()

	if t.stop != nil {
		t.counts.Served++
	}
}

func (t *avifTest) view() avifCounts {
	t.lock.Lock()
	defer t.lock.Unlock()

	counts := t.counts
	counts.Waiting = len(t.queued)

	return counts
}

// takesAVIF reports whether a request says, by name, that it can show an AVIF.
// Every browser's own requests for pictures do that where it can. "*/*" does
// not say so, and is what everything else sends.
func takesAVIF(r *http.Request) bool {
	for _, header := range r.Header.Values("Accept") {
		for _, one := range strings.Split(header, ",") {
			kind, rest, _ := strings.Cut(one, ";")
			if !strings.EqualFold(strings.TrimSpace(kind), pictureAVIF) {
				continue
			}

			// "q=0" is how a request says it can not.
			weight := strings.ReplaceAll(strings.ToLower(rest), " ", "")

			return strings.TrimRight(weight, "0.") != "q="
		}
	}

	return false
}

// writeSmallPicture answers with a still or a clip's picture: as it was sent, or,
// while the AVIF test is on, with its AVIF copy for whoever can show one.
//
// Somebody who already has the picture in either form is told it has not
// changed. A copy is often made a moment after the picture was first shown,
// and sending it to those who have the picture would cost more than it saves.
func (p *Plugin) writeSmallPicture(w http.ResponseWriter, r *http.Request, data []byte, cacheControl string) {
	etag, kind := imageETag(data), pictureTypeOf(data)
	if kind == "" {
		// Kept by a version that looked at less of it: every one was a JPEG.
		kind = pictureJPEG
	}

	if p.getConfiguration().TryAVIF {
		w.Header().Add("Vary", "Accept")

		if takesAVIF(r) {
			has := r.Header.Get("If-None-Match")
			if copied := p.avifTest().want(etag, data); copied != nil && has != etag {
				kind, data, etag = pictureAVIF, copied, imageETag(copied)
				if has != etag {
					p.avifTest().sent()
				}
			}
		}
	}

	writeImageAs(w, r, kind, etag, data, cacheControl)
}

// handleAdminPictures answers GET /api/v1/admin/pictures: how the AVIF test
// goes on this server.
func (p *Plugin) handleAdminPictures(w http.ResponseWriter, r *http.Request, userID string) {
	if !p.isSystemAdmin(userID) {
		writeError(w, http.StatusForbidden, "Only a system admin can see how the AVIF test goes.")
		return
	}
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed.")
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, p.avifTest().view())
}

// libAVIF is the library, as the worker uses it.
type libAVIF struct {
	encoder *avif.Maker
}

func startLibAVIF(ctx context.Context) (avifMaker, error) {
	encoder, err := avif.New(ctx)
	if err != nil {
		return nil, err
	}

	return &libAVIF{encoder: encoder}, nil
}

func (l *libAVIF) make(ctx context.Context, data []byte) ([]byte, error) {
	_, shape, err := pictureShape(data)
	if err != nil {
		return nil, err
	}
	if shape.Width*shape.Height > maxAVIFPixels {
		return nil, errPictureTooLarge
	}

	picture, err := decodePicture(data)
	if err != nil {
		return nil, err
	}

	return l.encoder.Make(ctx, picture, avifQuality, avifSpeed)
}

func (l *libAVIF) close() {
	_ = l.encoder.Close(context.Background())
}
