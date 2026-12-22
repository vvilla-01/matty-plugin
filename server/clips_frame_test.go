package main

import (
	"bytes"
	"context"
	"image/jpeg"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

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

	picture, err := jpeg.Decode(bytes.NewReader(data))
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
	width, height := jpegSize(t, data)
	require.Equal(t, []int{320, 180}, []int{width, height}, "never scaled up")

	_, err = pictureFromClip(context.Background(), clipBlackFixture, 0, 2000)
	require.ErrorIs(t, err, errNoClipFrame)

	_, err = pictureFromClip(context.Background(), filepath.Join(t.TempDir(), "none.mp4"), 0, 2000)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.NotErrorIs(t, err, errNoClipFrame)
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
		require.NotPanics(t, func() { _, _ = pictureFromClip(context.Background(), path, 0, 4000) })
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
