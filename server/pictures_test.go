package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"testing"

	libwebp "github.com/gen2brain/webp"
	"github.com/stretchr/testify/require"
)

// stillWebP is a picture as the panel sends it, whose colours are whatever its
// places are.
func stillWebP(t *testing.T, width, height int) []byte {
	t.Helper()

	picture := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			picture.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 90, A: 255})
		}
	}
	data, err := libwebp.Encode(picture, 78)
	require.NoError(t, err)

	return data
}

// extendedWebP is a WebP with the extended header, saying what flags say.
func extendedWebP(t *testing.T, width, height int, flags byte, rest ...byte) []byte {
	t.Helper()

	header := []byte{'V', 'P', '8', 'X', 10, 0, 0, 0, flags, 0, 0, 0}
	for _, side := range []int{width - 1, height - 1} {
		header = append(header, byte(side), byte(side>>8), byte(side>>16))
	}
	still := stillWebP(t, width, height)
	body := append(append([]byte("WEBP"), append(header, rest...)...), still[12:]...)

	return append(binary.LittleEndian.AppendUint32([]byte("RIFF"), uint32(len(body))), body...)
}

func movingWebP(t *testing.T, width, height int) []byte {
	return extendedWebP(t, width, height, 0x02, 'A', 'N', 'I', 'M', 6, 0, 0, 0, 0, 0, 0, 0, 0, 0)
}

func TestPictureShape(t *testing.T) {
	kind, shape, err := pictureShape(stillWebP(t, 480, 270))
	require.NoError(t, err)
	require.Equal(t, pictureWebP, kind)
	require.Equal(t, []int{480, 270}, []int{shape.Width, shape.Height})

	kind, shape, err = pictureShape(stillJPEG(t, 480, 270))
	require.NoError(t, err)
	require.Equal(t, pictureJPEG, kind)
	require.Equal(t, []int{480, 270}, []int{shape.Width, shape.Height})

	kind, _, err = pictureShape(extendedWebP(t, 480, 270, 0))
	require.NoError(t, err, "extended, and still")
	require.Equal(t, pictureWebP, kind)

	for name, data := range map[string][]byte{
		"nothing":     nil,
		"moves":       movingWebP(t, 480, 270),
		"cut short":   stillWebP(t, 480, 270)[:24],
		"an AVIF":     []byte("\x00\x00\x00\x20ftypavif\x00\x00\x00\x00avifmif1miafMA1B"),
		"not a thing": []byte("not a picture"),
	} {
		_, _, err := pictureShape(data)
		require.Error(t, err, name)
		_, err = decodePicture(data)
		require.Error(t, err, name)
	}
}

// Black, white and what is between come out of a WebP as they went in. The
// library hands over video's range, in which black is a dark grey.
func TestAWebPKeepsItsColours(t *testing.T) {
	bands := []color.RGBA{
		{A: 255}, {R: 255, G: 255, B: 255, A: 255}, {R: 128, G: 128, B: 128, A: 255},
		{R: 224, G: 128, B: 32, A: 255}, {R: 20, G: 60, B: 200, A: 255},
	}
	picture := image.NewRGBA(image.Rect(0, 0, 320, 180))
	for i, band := range bands {
		draw.Draw(picture, image.Rect(i*64, 0, i*64+64, 180), image.NewUniform(band), image.Point{}, draw.Src)
	}

	data, err := makePicture(picture, 1<<20)
	require.NoError(t, err)
	require.Equal(t, pictureWebP, pictureTypeOf(data))

	back, err := decodePicture(data)
	require.NoError(t, err)
	again, err := makePicture(back, 1<<20)
	require.NoError(t, err)
	twice, err := decodePicture(again)
	require.NoError(t, err)

	for i, band := range bands {
		for name, got := range map[string]image.Image{"once": back, "twice": twice} {
			at := color.RGBAModel.Convert(got.At(i*64+32, 90)).(color.RGBA)
			require.InDelta(t, band.R, at.R, 6, "%s, red of band %d", name, i)
			require.InDelta(t, band.G, at.G, 6, "%s, green of band %d", name, i)
			require.InDelta(t, band.B, at.B, 6, "%s, blue of band %d", name, i)
		}
	}
}

// One that can be seen through is on black, as a JPEG of it would be.
func TestAPictureSeenThroughIsOnBlack(t *testing.T) {
	planes := image.NewNYCbCrA(image.Rect(0, 0, 32, 32), image.YCbCrSubsampleRatio420)
	for i := range planes.Y {
		planes.Y[i] = 235
	}
	for i := range planes.Cb {
		planes.Cb[i], planes.Cr[i] = 128, 128
	}
	for i := range planes.A {
		if i%32 < 16 {
			planes.A[i] = 255
		}
	}

	laid := fullRange(planes)
	require.Equal(t, color.RGBA{R: 255, G: 255, B: 255, A: 255}, color.RGBAModel.Convert(laid.At(4, 4)))
	require.Equal(t, color.RGBA{A: 255}, color.RGBAModel.Convert(laid.At(28, 4)))
}

func TestMakePictureKeepsToItsLimit(t *testing.T) {
	picture := image.NewRGBA(image.Rect(0, 0, 160, 90))
	seed := uint32(1)
	for i := range picture.Pix {
		seed = seed*1664525 + 1013904223
		picture.Pix[i] = uint8(seed >> 24)
	}
	draw.Draw(picture, picture.Rect, image.NewUniform(color.RGBA{A: 90}), image.Point{}, draw.Over)

	best, err := makePicture(picture, 1<<20)
	require.NoError(t, err)
	less, err := makePicture(picture, len(best)-1)
	require.NoError(t, err)
	require.Less(t, len(less), len(best))

	_, err = makePicture(picture, 1000)
	require.Error(t, err)
	_, err = makePicture(image.NewRGBA(image.Rectangle{}), 1<<20)
	require.Error(t, err)
}

// What WebP is for: smaller than the JPEG it took the place of.
func TestAWebPIsSmallerThanTheJPEG(t *testing.T) {
	picture, err := jpeg.Decode(bytes.NewReader(barredJPEG(t, 640, 360, image.Rect(0, 0, 640, 360))))
	require.NoError(t, err)

	var before bytes.Buffer
	require.NoError(t, jpeg.Encode(&before, picture, &jpeg.Options{Quality: 85}))
	after, err := makePicture(picture, 1<<20)
	require.NoError(t, err)
	require.Less(t, len(after), before.Len())
}
