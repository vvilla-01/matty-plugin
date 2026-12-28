package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"testing"
	"time"

	"github.com/Eyevinn/hi264/pkg/encode"
	"github.com/Eyevinn/hi264/pkg/yuv"
	mp4codecs "github.com/bluenviron/mediacommon/v2/pkg/formats/mp4/codecs"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/pmp4"
	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
	"github.com/stretchr/testify/require"
)

const (
	// Four seconds at 1290 × 540, a keyframe each second: the first black, the
	// rest orange with green beyond the 16:9 middle. Baseline, four slices.
	clipWideFixture = "testdata/clip-wide-black-start.mp4"

	// Two seconds of nothing but black.
	clipBlackFixture = "testdata/clip-black.mp4"
)

func requireOrange(t *testing.T, data []byte) {
	t.Helper()

	require.Equal(t, pictureWebP, pictureTypeOf(data))
	picture, err := decodePicture(data)
	require.NoError(t, err)
	bounds := picture.Bounds()
	require.Equal(t, framePictureWidth, bounds.Dx())
	require.Equal(t, framePictureHeight, bounds.Dy())
	for _, x := range []int{12, bounds.Dx() / 2, bounds.Dx() - 13} {
		for _, y := range []int{12, bounds.Dy() / 2, bounds.Dy() - 13} {
			r, g, b, _ := picture.At(x, y).RGBA()
			require.InDelta(t, 0xe0, r>>8, 6, "red at %d, %d", x, y)
			require.InDelta(t, 0x80, g>>8, 6, "green at %d, %d", x, y)
			require.InDelta(t, 0x20, b>>8, 6, "blue at %d, %d", x, y)
		}
	}
}

// A picture made from the video skips a black opening, and is the frame's
// middle at 16:9 in its own colours.
func TestPictureFromClip(t *testing.T) {
	data, err := pictureFromClip(context.Background(), clipWideFixture, 0, 4000)
	require.NoError(t, err)
	requireOrange(t, data)

	// The CABAC, High profile fixture the other clip tests use.
	data, err = pictureFromClip(context.Background(), clipFixture, 0, 2000)
	require.NoError(t, err)
	width, height := webpSize(t, data)
	require.Equal(t, []int{320, 180}, []int{width, height}, "never scaled up")

	_, err = pictureFromClip(context.Background(), clipBlackFixture, 0, 2000)
	require.ErrorIs(t, err, errNoClipFrame)

	_, err = pictureFromClip(context.Background(), filepath.Join(t.TempDir(), "none.mp4"), 0, 2000)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.NotErrorIs(t, err, errNoClipFrame)
}

// flatClip is a video of the size given and nothing but keyframes of one
// colour, a second apart. It answers with the file's path.
func flatClip(t *testing.T, width, height, keyframes int, r, g, b uint8) string {
	t.Helper()

	params := encode.EncodeParams{Width: width, Height: height, DisableDeblock: 1}
	sps, err := encode.GenerateSPS(params)
	require.NoError(t, err)
	pps, err := encode.GeneratePPS(params)
	require.NoError(t, err)
	grid, colours := yuv.SolidGrid(width, height, yuv.RGBToYCbCr(r, g, b))
	frame, err := encode.GenerateIDR(params, grid, colours, 0)
	require.NoError(t, err)

	// From a start code before each unit to a length.
	payload := bytes.Clone(frame)
	binary.BigEndian.PutUint32(payload, uint32(len(frame)-4))
	track := &pmp4.Track{ID: 1, TimeScale: videoClockRate, Codec: &mp4codecs.H264{SPS: sps[4:], PPS: pps[4:]}}
	for range keyframes {
		track.Samples = append(track.Samples, &pmp4.Sample{
			Duration:    videoClockRate,
			PayloadSize: uint32(len(payload)),
			GetPayload:  func() ([]byte, error) { return payload, nil },
		})
	}
	path, _, err := writeMP4(t.TempDir(), "flat", &pmp4.Presentation{Tracks: []*pmp4.Track{track}})
	require.NoError(t, err)

	return path
}

// allocatedBy is how many bytes f allocated, and how many of them were still
// held after it, with nothing collected but what f itself has collected.
func allocatedBy(f func()) (total, left int64) {
	runtime.GC()
	defer debug.SetGCPercent(debug.SetGCPercent(-1))

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)

	return int64(after.TotalAlloc - before.TotalAlloc), int64(after.HeapAlloc) - int64(before.HeapAlloc)
}

// A frame is measured by the blocks it is coded in, and one of too many is
// refused before the decoder starts.
func TestAFrameIsMeasuredInTheBlocksItIsCodedIn(t *testing.T) {
	// No more pixels than 4096 × 2304, and one column of blocks more.
	path := flatClip(t, 4098, 2302, 1, 0xe0, 0x80, 0x20)
	total, _ := allocatedBy(func() {
		_, err := pictureFromClip(context.Background(), path, 0, 1000)
		require.ErrorIs(t, err, errNoClipFrame)
	})
	require.Less(t, total, int64(8<<20))
}

// Making pictures holds no more memory than the largest frame takes by itself,
// however many frames it goes through, and a 4K clip gets its picture within
// that.
func TestFramesAreDecodedInOneFramesMemory(t *testing.T) {
	path := flatClip(t, 3840, 2160, 1, 0xe0, 0x80, 0x20)
	total, left := allocatedBy(func() {
		for range 2 {
			data, err := pictureFromClip(context.Background(), path, 0, 1000)
			require.NoError(t, err)
			width, height := webpSize(t, data)
			require.Equal(t, []int{framePictureWidth, framePictureHeight}, []int{width, height})
		}
	})
	require.Greater(t, total, int64(250<<20), "two of some 155 MB")
	require.Less(t, left, int64(170<<20))
}

// watchedContext tells the test each time the work under it asks whether to
// stop, which making a picture does before each frame it decodes, and answers
// with what the test says.
type watchedContext struct {
	context.Context
	asked func() error
}

func (c watchedContext) Err() error { return c.asked() }

// A clip is marked as tried before its video is decoded. One that could not be
// tried after all is tried again later.
func TestAClipIsMarkedBeforeItsVideoIsDecoded(t *testing.T) {
	w, h := startedClipsWorld(t, "uid-bob")
	publishFixtureClip(t, w.p, picturedClip(clipA, clipsNow.Add(-time.Hour)), false)
	data, err := os.ReadFile(clipWideFixture)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(h.root, clipsFilesDir, clipA+clipVideoExt), data, clipsFileMode))

	var marks []int
	stop := error(nil)
	ctx := watchedContext{context.Background(), func() error {
		marks = append(marks, w.stored(t).clip(clipA).ThumbTried)
		if len(marks) > 1 {
			return stop
		}

		return nil
	}}

	// Told to stop just before the first frame.
	stop = context.Canceled
	require.Zero(t, w.p.fillClipPictures(ctx, clipsNow))
	require.Equal(t, []int{0, clipFrameMaker}, marks[:2], "before the clip is picked, and before its video is decoded")
	require.Zero(t, w.stored(t).clip(clipA).ThumbTried, "nothing was found out about it")
	require.Empty(t, w.stored(t).clip(clipA).Thumb)

	marks, stop = nil, nil
	require.Equal(t, 1, w.p.fillClipPictures(ctx, clipsNow))
	require.Equal(t, clipFrameMaker, marks[len(marks)-1])
	require.NotEmpty(t, w.stored(t).clip(clipA).Thumb)
	require.Zero(t, w.stored(t).clip(clipA).ThumbTried, "it has a picture")
}

// lostAnswers is the plugin's API with every write to one key made and then
// answered with an error, while lost is set.
type lostAnswers struct {
	plugin.API
	key  string
	lost bool
}

func (l *lostAnswers) KVCompareAndSet(key string, oldValue, newValue []byte) (bool, *model.AppError) {
	written, appErr := l.API.KVCompareAndSet(key, oldValue, newValue)
	if l.lost && key == l.key {
		return false, model.NewAppError("KVCompareAndSet", "lost", nil, "the answer was lost", http.StatusInternalServerError)
	}

	return written, appErr
}

// A clip whose video told nothing is tried again by a later pass, also when the
// store took no writes for a while and the mark could not be taken off.
func TestAClipIsTriedAgainOnceTheStoreTakesWrites(t *testing.T) {
	scene := func(t *testing.T) *clipsWorld {
		w, h := startedClipsWorld(t, "uid-bob")
		publishFixtureClip(t, w.p, picturedClip(clipA, clipsNow.Add(-time.Hour)), false)
		data, err := os.ReadFile(clipWideFixture)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(h.root, clipsFilesDir, clipA+clipVideoExt), data, clipsFileMode))

		return w
	}
	givenNow := func(t *testing.T, w *clipsWorld) {
		t.Helper()

		require.Equal(t, clipFrameMaker, w.stored(t).clip(clipA).ThumbTried, "the mark is still on it")
		require.Equal(t, 1, w.p.fillClipPictures(context.Background(), clipsNow))
		require.NotEmpty(t, w.stored(t).clip(clipA).Thumb)
		require.Zero(t, w.stored(t).clip(clipA).ThumbTried)
	}

	for name, stopped := range map[string]error{
		"the picture could not be stored": nil,
		"the video was not read":          context.Canceled,
	} {
		t.Run(name, func(t *testing.T) {
			w := scene(t)
			asked := 0
			ctx := watchedContext{context.Background(), func() error {
				// The second time is just before the first frame.
				if asked++; asked < 2 {
					return nil
				}
				w.faults.failWrite(kvClips)

				return stopped
			}}
			require.Zero(t, w.p.fillClipPictures(ctx, clipsNow))
			require.Zero(t, w.p.fillClipPictures(context.Background(), clipsNow), "the store takes no writes yet")

			w.faults.healWrite(kvClips)
			givenNow(t, w)
		})
	}

	t.Run("the mark was made and answered with an error", func(t *testing.T) {
		w := scene(t)
		answers := &lostAnswers{API: w.p.API, key: kvClips, lost: true}
		w.p.API = answers
		require.Zero(t, w.p.fillClipPictures(context.Background(), clipsNow))

		answers.lost = false
		givenNow(t, w)
	})
}

// A video damaged anywhere gives a picture or an error, never a crash.
func TestPictureFromBrokenClip(t *testing.T) {
	video, err := os.ReadFile(clipWideFixture)
	require.NoError(t, err)

	path := filepath.Join(t.TempDir(), "broken.mp4")
	for at := 0; at < len(video); at += len(video) / 150 {
		broken := bytes.Clone(video)
		for i := at; i < min(at+6, len(broken)); i++ {
			broken[i] ^= 0xa5
		}
		require.NoError(t, os.WriteFile(path, broken, 0o600))
		require.NotPanics(t, func() { _, _ = frameFromClip(context.Background(), path, 0, 4000) })
	}
}

// The server gives clips with no picture one by itself: not one an admin took
// down, not one whose video is elsewhere for now, and not over and over one
// whose video has no frame to use.
func TestClipsAreGivenPictures(t *testing.T) {
	w, h := startedClipsWorld(t, "uid-bob", "uid-dave")
	clipsAdmins(w.api, "uid-boss")
	made := clipsNow.Add(-time.Hour)
	video := func(id string) string { return filepath.Join(h.root, clipsFilesDir, id+clipVideoExt) }
	thumb := func(id string) string { return filepath.Join(h.root, clipsFilesDir, id+clipThumbExt) }
	use := func(id, fixture string) {
		data, err := os.ReadFile(fixture)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(video(id), data, clipsFileMode))
	}
	for _, id := range []string{clipA, clipB, clipC, clipD} {
		publishFixtureClip(t, w.p, picturedClip(id, made), false)
		use(id, clipWideFixture)
	}
	use(clipB, clipBlackFixture)
	require.NoError(t, os.Remove(video(clipC)))
	_, err := w.p.clipsCAS(clipsNow, func(doc *clipsDoc, _ *clipsWrite) (bool, error) {
		doc.clip(clipD).ThumbRemoved = true
		return true, nil
	})
	require.NoError(t, err)

	require.Equal(t, 1, w.p.fillClipPictures(context.Background(), clipsNow))
	require.Zero(t, frameMemory.blocks, "the memory it took was given back")

	doc := w.stored(t)
	data, err := os.ReadFile(thumb(clipA))
	require.NoError(t, err)
	requireOrange(t, data)
	require.Equal(t, clipThumbVersion(data), doc.clip(clipA).Thumb)
	require.True(t, doc.clip(clipA).ThumbFitted)
	require.Equal(t, clipFrameMaker, doc.clip(clipB).ThumbTried, "all black")
	require.Zero(t, doc.clip(clipC).ThumbTried, "its video may come back")
	for _, id := range []string{clipB, clipC, clipD} {
		require.Empty(t, doc.clip(id).Thumb)
		require.False(t, exists(thumb(id)))
	}

	before := w.kvGet(kvClips)
	require.Zero(t, w.p.fillClipPictures(context.Background(), clipsNow))
	require.Equal(t, before, w.kvGet(kvClips))

	use(clipC, clipWideFixture)
	require.Equal(t, 1, w.p.fillClipPictures(context.Background(), clipsNow))
	require.NotEmpty(t, w.stored(t).clip(clipC).Thumb)

	// One the server gave up on can still have one from a browser.
	response := w.call(t, "uid-bob", clipCall{
		method: http.MethodPut, target: clipsPath + "/picture?id=" + clipB, body: string(data),
		header: map[string]string{"Content-Type": "image/jpeg"},
	})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
}
