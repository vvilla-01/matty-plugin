package main

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"math"
	"net/http"

	libwebp "github.com/gen2brain/webp"
	"golang.org/x/image/webp"
)

// What the small pictures of streams and clips are made of. From 4.12.0 that
// is WebP, which takes a tenth to a third less than the JPEG before it and looks the
// same: the panel sends it, and the server makes it. JPEG is still taken, from
// a browser that can make no WebP (Safari) and from every client older than
// this, and every picture already kept stays what it is.
//
// The library that reads WebP is the Go project's own. The one that makes it is
// libwebp, in Go (third_party/webp), and is only ever handed pixels this server
// already has.

const (
	pictureJPEG = "image/jpeg"
	pictureWebP = "image/webp"

	// How good a WebP is made, for the same look as JPEG at 85, and the lower
	// ones for a picture that would be over its limit.
	pictureWebPQuality = 86
)

// errPictureTooLarge is a picture with more pixels than it may have here.
var errPictureTooLarge = errors.New("the picture has too many pixels")

// picturesTaken is what the snapshot says the uploads of pictures take beside
// what they always did; see picturesWord.
var picturesTaken = []string{pictureWebP}

// pictureTypeOf is what a picture is, by its first bytes and nothing it was
// said to be: a JPEG, a WebP, or "" for anything else.
func pictureTypeOf(data []byte) string {
	switch kind := http.DetectContentType(data); kind {
	case pictureJPEG, pictureWebP:
		return kind
	}

	return ""
}

// webpAnimated reports whether a WebP says it moves: the second bit of the
// flags of its extended header (RFC 9649, 2.7). The library reads such a one's
// size and then not its picture.
func webpAnimated(data []byte) bool {
	return len(data) > 20 && bytes.Equal(data[12:16], []byte("VP8X")) && data[20]&0x02 != 0
}

// pictureShape is how large a JPEG or a still WebP is, from its header, and
// which of the two it is.
func pictureShape(data []byte) (kind string, shape image.Config, err error) {
	switch kind = pictureTypeOf(data); kind {
	case pictureJPEG:
		shape, err = jpeg.DecodeConfig(bytes.NewReader(data))
	case pictureWebP:
		if webpAnimated(data) {
			return "", image.Config{}, errors.New("a WebP that moves")
		}
		shape, err = webp.DecodeConfig(bytes.NewReader(data))
	default:
		err = errors.New("neither a JPEG nor a WebP")
	}

	return kind, shape, err
}

// decodePicture is the pixels of a JPEG or a still WebP. Its size has been
// looked at (checkStill) before it comes here. A fault in reading it is an
// error, for the picture is somebody else's.
func decodePicture(data []byte) (picture image.Image, err error) {
	defer func() {
		if fault := recover(); fault != nil {
			picture, err = nil, fmt.Errorf("the picture could not be read: %v", fault)
		}
	}()

	switch pictureTypeOf(data) {
	case pictureJPEG:
		if tooManyScans(data) {
			return nil, errors.New("the picture has too many scans")
		}

		return jpeg.Decode(bytes.NewReader(data))
	case pictureWebP:
		if webpAnimated(data) {
			return nil, errors.New("a WebP that moves")
		}
		picture, err = webp.Decode(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}

		return fullRange(picture), nil
	}

	return nil, errors.New("neither a JPEG nor a WebP")
}

// fullRange is a WebP's pixels as this server's other pictures have theirs. A
// lossy WebP keeps its brightness from 16 to 235 and its colours from 16 to
// 240, as video does, and the library hands those over as they are, in the type
// Go uses for a JPEG, where they are from 0 to 255. Read so, black is a dark
// grey and everything is washed out. One that can be seen through is laid on
// black, as a JPEG made of it would be.
func fullRange(picture image.Image) image.Image {
	switch p := picture.(type) {
	case *image.YCbCr:
		return stretched(p)
	case *image.NYCbCrA:
		picture = &image.NYCbCrA{YCbCr: *stretched(&p.YCbCr), A: p.A, AStride: p.AStride}
	}

	laid := image.NewRGBA(picture.Bounds())
	draw.Draw(laid, laid.Rect, image.Black, image.Point{}, draw.Src)
	draw.Draw(laid, laid.Rect, picture, laid.Rect.Min, draw.Over)

	return laid
}

// The two ways a value is taken from video's range to the whole of a byte.
var brightnessStretched, colourStretched = stretchTable(16, 219, 0), stretchTable(128, 224, 128)

// stretchTable is every value counted from one point over a reach, counted
// from another over a whole byte.
func stretchTable(from, reach, to float64) (table [256]uint8) {
	for value := range table {
		table[value] = uint8(min(max(math.Round((float64(value)-from)*255/reach+to), 0), 255))
	}

	return table
}

// stretched is planes in video's range as a JPEG has them.
func stretched(planes *image.YCbCr) *image.YCbCr {
	through := func(plane []uint8, table *[256]uint8) []uint8 {
		wide := make([]uint8, len(plane))
		for i, value := range plane {
			wide[i] = table[value]
		}

		return wide
	}

	wide := *planes
	wide.Y = through(planes.Y, &brightnessStretched)
	wide.Cb = through(planes.Cb, &colourStretched)
	wide.Cr = through(planes.Cr, &colourStretched)

	return &wide
}

// makePicture is a picture as a WebP of at most limit bytes, or an error when
// it cannot be made that small.
func makePicture(picture image.Image, limit int) (data []byte, err error) {
	defer func() {
		if fault := recover(); fault != nil {
			data, err = nil, fmt.Errorf("the picture could not be made: %v", fault)
		}
	}()

	for _, quality := range []int{pictureWebPQuality, 74, 60} {
		data, err = libwebp.Encode(picture, quality)
		if err != nil {
			return nil, err
		}
		if len(data) <= limit {
			return data, nil
		}
	}

	return nil, fmt.Errorf("the picture is %d bytes and more than %d is too much", len(data), limit)
}
