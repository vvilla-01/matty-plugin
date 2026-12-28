package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// barredJPEG is a busy picture of the size given with black round it, showing
// only within inside.
func barredJPEG(t *testing.T, width, height int, inside image.Rectangle) []byte {
	t.Helper()

	picture := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(picture, picture.Rect, image.Black, image.Point{}, draw.Src)
	for y := inside.Min.Y; y < inside.Max.Y; y++ {
		for x := inside.Min.X; x < inside.Max.X; x++ {
			picture.Set(x, y, color.RGBA{R: uint8(80 + x%160), G: uint8(90 + y%120), B: 140, A: 255})
		}
	}

	var out bytes.Buffer
	require.NoError(t, jpeg.Encode(&out, picture, &jpeg.Options{Quality: 72}))

	return out.Bytes()
}

// withScanMarkers is a JPEG with a comment added to it, which a decoder passes
// over, that holds the marker a scan starts with as often as asked.
func withScanMarkers(picture []byte, markers int) []byte {
	comment := bytes.Repeat([]byte{0xff, 0xda}, markers)
	header := binary.BigEndian.AppendUint16([]byte{0xff, 0xfe}, uint16(len(comment)+2))

	return slices.Concat(picture[:2], header, comment, picture[2:])
}

// picturedClip is a clip of a stream of its own, so that several can be made at
// one moment.
func picturedClip(id string, made time.Time) clipEntry {
	entry := testClip(id, "uid-bob", made, nil)
	entry.Handle = id + id

	return entry
}

// webpSize is how large a picture is that this server made, which is a WebP.
func webpSize(t *testing.T, data []byte) (int, int) {
	t.Helper()

	kind, shape, err := pictureShape(data)
	require.NoError(t, err)
	require.Equal(t, pictureWebP, kind)

	return shape.Width, shape.Height
}

func TestFitClipPictureCropsBars(t *testing.T) {
	for name, one := range map[string]struct {
		width, height int
		inside        image.Rectangle
	}{
		"21:9 as the old editor drew it": {480, 270, image.Rect(0, 34, 480, 237)},
		"32:9":                           {480, 270, image.Rect(0, 67, 480, 202)},
		"21:9 inside a 16:9 stream":      {640, 360, image.Rect(0, 46, 640, 314)},
		"4:3":                            {480, 270, image.Rect(60, 0, 420, 270)},
		"bars all round":                 {640, 360, image.Rect(80, 45, 560, 315)},
	} {
		t.Run(name, func(t *testing.T) {
			fitted, black, err := fitClipPicture(barredJPEG(t, one.width, one.height, one.inside))
			require.NoError(t, err)
			require.False(t, black)

			width, height := webpSize(t, fitted)
			require.InDelta(t, 16.0/9, float64(width)/float64(height), 0.02)
			require.LessOrEqual(t, width, one.inside.Dx())
			require.LessOrEqual(t, height, one.inside.Dy())
			require.True(t, width >= one.inside.Dx()-4 || height >= one.inside.Dy()-4, "no more cropped than it takes: %d × %d", width, height)

			picture, err := decodePicture(fitted)
			require.NoError(t, err)
			for _, corner := range []image.Point{{0, 0}, {width - 1, 0}, {0, height - 1}, {width - 1, height - 1}} {
				luma := color.GrayModel.Convert(picture.At(corner.X, corner.Y)).(color.Gray).Y
				require.Greater(t, luma, uint8(pictureBlackLuma), "black left at %v", corner)
			}

			again, _, err := fitClipPicture(fitted)
			require.NoError(t, err)
			require.Equal(t, fitted, again, "nothing more to crop")
		})
	}
}

func TestFitClipPictureLeavesTheRest(t *testing.T) {
	for name, data := range map[string][]byte{
		"edge to edge":             barredJPEG(t, 480, 270, image.Rect(0, 0, 480, 270)),
		"dark above only":          barredJPEG(t, 480, 270, image.Rect(0, 100, 480, 270)),
		"dark on one side":         barredJPEG(t, 480, 270, image.Rect(150, 0, 480, 270)),
		"a small light in a cave":  barredJPEG(t, 480, 270, image.Rect(200, 110, 280, 160)),
		"a portrait, too narrow":   barredJPEG(t, 480, 270, image.Rect(164, 0, 316, 270)),
		"one line of black at top": barredJPEG(t, 480, 270, image.Rect(0, 1, 480, 269)),
	} {
		fitted, black, err := fitClipPicture(data)
		require.NoError(t, err, name)
		require.False(t, black, name)
		require.Equal(t, data, fitted, name)
	}

	_, black, err := fitClipPicture(barredJPEG(t, 480, 270, image.Rectangle{}))
	require.NoError(t, err)
	require.True(t, black)

	_, _, err = fitClipPicture([]byte("not a picture"))
	require.Error(t, err)
}

// A picture may have up to maxPictureScans scans. They are counted by the
// marker each starts with, wherever that is in the file.
func TestAPictureOfTooManyScansIsRefused(t *testing.T) {
	// Drawn in one scan, which is counted with the markers added.
	picture := barredJPEG(t, 480, 270, image.Rect(0, 0, 480, 270))

	for _, scans := range []int{1, 10, maxPictureScans} {
		data := withScanMarkers(picture, scans-1)
		fitted, black, err := fitClipPicture(data)
		require.NoError(t, err, "%d scans", scans)
		require.False(t, black)
		require.Equal(t, data, fitted)
	}

	_, _, err := fitClipPicture(withScanMarkers(picture, maxPictureScans))
	require.EqualError(t, err, "the picture has too many scans")
}

// Only so many pictures are decoded at one moment, whoever sent them; the
// next one waits its turn, and is then fitted as ever.
func TestPicturesAreDecodedAFewAtATime(t *testing.T) {
	for range pictureDecodes {
		pictureSlots <- struct{}{}
	}

	done := make(chan error, 1)
	go func() {
		_, _, err := fitClipPicture(barredJPEG(t, 480, 270, image.Rect(0, 0, 480, 270)))
		done <- err
	}()
	select {
	case <-done:
		t.Fatal("a picture was decoded with every place taken")
	case <-time.After(100 * time.Millisecond):
	}

	for range pictureDecodes {
		<-pictureSlots
	}
	require.NoError(t, <-done)
	require.Empty(t, pictureSlots, "every place is given back")
}

// putClipPictureFile replaces a published clip's picture on the disk, and the
// version its clip carries, as a server from before pictures were fitted left
// them.
func putClipPictureFile(t *testing.T, p *Plugin, clipID string, data []byte) {
	t.Helper()

	path := filepath.Join(p.clips().writableRoot(), clipsFilesDir, clipID+clipThumbExt)
	require.NoError(t, os.WriteFile(path, data, clipsFileMode))
	_, err := p.clipsCAS(clipsNow, func(doc *clipsDoc, _ *clipsWrite) (bool, error) {
		doc.clip(clipID).Thumb = clipThumbVersion(data)
		return true, nil
	})
	require.NoError(t, err)
}

// The sweep crops the pictures of clips already published, takes a black one
// and one whose file has gone off their clips, and then leaves them all be.
func TestSweepFitsClipPictures(t *testing.T) {
	w, h := startedClipsWorld(t, "uid-bob", "uid-dave")
	made := clipsNow.Add(-time.Hour)
	for _, id := range []string{clipA, clipB, clipC, clipD} {
		publishFixtureClip(t, w.p, picturedClip(id, made), true)
	}
	file := func(id string) string { return filepath.Join(h.root, clipsFilesDir, id+clipThumbExt) }

	barred := barredJPEG(t, 480, 270, image.Rect(0, 34, 480, 237))
	plain := barredJPEG(t, 480, 270, image.Rect(0, 0, 480, 270))
	putClipPictureFile(t, w.p, clipA, barred)
	putClipPictureFile(t, w.p, clipB, barredJPEG(t, 480, 270, image.Rectangle{}))
	putClipPictureFile(t, w.p, clipC, plain)
	require.NoError(t, os.Remove(file(clipD)))

	report := w.p.sweepClipsAt(context.Background(), clipsNow)
	require.Equal(t, 3, report.Pictures)

	doc := w.stored(t)
	cropped, err := os.ReadFile(file(clipA))
	require.NoError(t, err)
	require.NotEqual(t, barred, cropped)
	require.Equal(t, clipThumbVersion(cropped), doc.clip(clipA).Thumb)
	require.Empty(t, doc.clip(clipB).Thumb, "all black")
	require.False(t, exists(file(clipB)))
	require.Equal(t, clipThumbVersion(plain), doc.clip(clipC).Thumb)
	require.Empty(t, doc.clip(clipD).Thumb, "its file had gone")

	before := w.kvGet(kvClips)
	require.Zero(t, w.p.sweepClipsAt(context.Background(), clipsNow).Pictures)
	require.Equal(t, before, w.kvGet(kvClips), "each is looked at once")
}

// A clip with no picture can be given one by its clipper and by an admin, and
// by nobody else; one that has a picture keeps it; and one whose picture an
// admin took down stays without.
func TestClipPictureRoute(t *testing.T) {
	w, h := startedClipsWorld(t, "uid-bob", "uid-dave", "uid-boss")
	clipsAdmins(w.api, "uid-boss")
	made := clipsNow.Add(-time.Hour)
	publishFixtureClip(t, w.p, picturedClip(clipA, made), false)
	publishFixtureClip(t, w.p, picturedClip(clipB, made), false)
	publishFixtureClip(t, w.p, picturedClip(clipC, made), true)

	picture := barredJPEG(t, 640, 360, image.Rect(0, 0, 640, 360))
	put := func(userID, id string, data []byte) (int, string) {
		response := w.call(t, userID, clipCall{
			method: http.MethodPut, target: clipsPath + "/picture?id=" + id, body: string(data),
			header: map[string]string{"Content-Type": "image/jpeg"},
		})

		return response.Code, response.Body.String()
	}
	wants := func(userID string) map[string]bool {
		wanted := map[string]bool{}
		for _, clip := range decodeClipList(t, w.call(t, userID, clipCall{method: http.MethodGet, target: clipsPath})) {
			if clip.WantsPicture {
				wanted[clip.ID] = true
			}
		}

		return wanted
	}

	require.Equal(t, map[string]bool{clipA: true, clipB: true}, wants("uid-bob"))
	require.Equal(t, map[string]bool{clipA: true, clipB: true}, wants("uid-boss"))
	require.Empty(t, wants("uid-dave"))

	code, _ := put("uid-dave", clipA, picture)
	require.Equal(t, http.StatusForbidden, code, "neither the clipper nor an admin")
	code, _ = put("uid-bob", clipA, barredJPEG(t, 640, 360, image.Rectangle{}))
	require.Equal(t, http.StatusBadRequest, code, "all black")
	code, _ = put("uid-bob", clipA, []byte("nonsense"))
	require.Equal(t, http.StatusBadRequest, code)
	require.Empty(t, w.stored(t).clip(clipA).Thumb)

	code, body := put("uid-bob", clipA, picture)
	require.Equal(t, http.StatusOK, code, body)
	require.Equal(t, clipThumbVersion(picture), w.stored(t).clip(clipA).Thumb)
	response := w.call(t, "uid-dave", clipCall{method: http.MethodGet, target: clipsPath + "/thumb?id=" + clipA})
	require.Equal(t, picture, response.Body.Bytes())

	code, body = put("uid-boss", clipB, barredJPEG(t, 640, 360, image.Rect(0, 46, 640, 314)))
	require.Equal(t, http.StatusOK, code, body)
	kept, err := os.ReadFile(filepath.Join(h.root, clipsFilesDir, clipB+clipThumbExt))
	require.NoError(t, err)
	width, height := webpSize(t, kept)
	require.Less(t, height, 270, "its bars were cropped away")
	require.Less(t, width, 480)

	// It has one now: kept, and no error.
	code, _ = put("uid-boss", clipA, barredJPEG(t, 640, 360, image.Rect(0, 0, 640, 300)))
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, clipThumbVersion(picture), w.stored(t).clip(clipA).Thumb)

	response = w.call(t, "uid-boss", clipCall{method: http.MethodDelete, target: adminClipsPath + "/thumb?id=" + clipA})
	require.Equal(t, http.StatusOK, response.Code)
	require.Empty(t, wants("uid-bob"), "an admin took it down")
	code, _ = put("uid-bob", clipA, picture)
	require.Equal(t, http.StatusForbidden, code)
	require.False(t, exists(filepath.Join(h.root, clipsFilesDir, clipA+clipThumbExt)))
}

// unreadBody is a request's body that must not be read.
type unreadBody struct{ t *testing.T }

func (b unreadBody) Read([]byte) (int, error) {
	b.t.Error("the body was read")
	return 0, io.EOF
}

// A picture that would be turned down whatever it shows is turned down before
// it is read, with the answer a good one would get.
func TestAPictureNobodyAskedForIsNotRead(t *testing.T) {
	w, _ := startedClipsWorld(t, "uid-bob", "uid-dave", "uid-boss")
	clipsAdmins(w.api, "uid-boss")
	made := clipsNow.Add(-time.Hour)
	publishFixtureClip(t, w.p, picturedClip(clipA, made), false)
	publishFixtureClip(t, w.p, picturedClip(clipB, made), true)
	publishFixtureClip(t, w.p, picturedClip(clipC, made), false)
	_, err := w.p.clipsCAS(clipsNow, func(doc *clipsDoc, _ *clipsWrite) (bool, error) {
		doc.clip(clipC).ThumbRemoved = true
		return true, nil
	})
	require.NoError(t, err)

	put := func(userID, id string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPut, clipsPath+"/picture?id="+id, unreadBody{t})
		request.Header.Set("Mattermost-User-Id", userID)
		response := httptest.NewRecorder()
		w.p.ServeHTTP(nil, response, request)

		return response
	}

	requireClipError(t, put("uid-bob", someClipID), http.StatusGone, clipErrClipGone, "a clip there is not")
	requireClipError(t, put("uid-dave", clipA), http.StatusForbidden, clipErrNotAllowed, "somebody else's clip")
	requireClipError(t, put("uid-bob", clipC), http.StatusForbidden, clipErrNotAllowed, "an admin took its picture down")
	require.Equal(t, http.StatusOK, put("uid-bob", clipB).Code, "it has a picture, which it keeps")
	require.Equal(t, http.StatusOK, put("uid-boss", clipB).Code)

	_, err = w.p.clipsCAS(clipsNow, func(doc *clipsDoc, _ *clipsWrite) (bool, error) {
		doc.Blocked = map[string]clipMark{"uid-bob": {}}
		return true, nil
	})
	require.NoError(t, err)
	requireClipError(t, put("uid-bob", clipA), http.StatusForbidden, clipErrBlocked, "somebody blocked from clips")
}
