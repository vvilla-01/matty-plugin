package gifwebp

import (
	"encoding/binary"
	"errors"
	"image"
	"io"
	"math"

	"github.com/vvilla-01/matty-plugin/third_party/webpanim"
)

// makeWebP is the work itself: a GIF as a WebP that shows the same for as long and as often. In the
// process that is made for it (child.go), and otherwise only in a test.
func makeWebP(gif []byte) ([]byte, error) {
	r, err := newGIFReader(gif)
	if err != nil {
		return nil, err
	}

	var maker *webpanim.Maker
	var shown []byte
	frames, at := 0, 0
	for {
		stays, err := r.next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if frames++; frames > maxFrames {
			return nil, ErrTooMuch
		}

		if maker == nil {
			shown = make([]byte, len(r.canvas))
			if maker, err = webpanim.New(r.width, r.height, r.loops, quality, method); err != nil {
				return nil, fromEncoder(err)
			}
		}
		takeOver(shown, r.canvas, r.width, r.height)
		if err := maker.Add(shown, at); err != nil {
			return nil, fromEncoder(err)
		}
		if at += stays; at > longestPlay {
			return nil, ErrTooMuch
		}
	}
	switch frames {
	case 0:
		return nil, ErrBroken
	case 1:
		return nil, ErrStill
	}

	made, err := maker.Finish(at)
	if err != nil {
		return nil, fromEncoder(err)
	}
	setLoops(made, r.loops)
	if !worthIt(len(gif), len(made)) {
		return nil, ErrNoSmaller
	}

	return made, nil
}

// blockSide is the side of the squares libwebp looks at, one by one, for what has changed.
const blockSide = 8

// unseen is how much each colour of each pixel in such a square may differ from the frame before for
// libwebp to leave the square as it was (QualityToMaxDiff in its anim_encode.c).
var unseen = func() int {
	good := math.Sqrt(quality / 100.0)

	return int(31*(1-good) + good + 0.5)
}()

// takeOver brings shown, the picture that the encoder was given last, up to now, but for what it would
// leave as it was anyway: everything outside the box around all changes, and in there the squares without
// any.
//
// It compares a frame with the one it was given before, and not with what its WebP shows by then. In a
// slow fade every step is too small for it, so all of them would be left out, and bright squares stand in
// a picture that has long gone dark. Like this the steps add up until they are large enough.
func takeOver(shown, now []byte, width, height int) {
	box := changes(shown, now, width, height)
	for top := box.Min.Y / blockSide * blockSide; top < box.Max.Y; top += blockSide {
		for left := box.Min.X / blockSide * blockSide; left < box.Max.X; left += blockSide {
			square := image.Rect(left, top, left+blockSide, top+blockSide).Intersect(box)
			for y := square.Min.Y; y < square.Max.Y; y++ {
				from, to := (y*width+square.Min.X)*4, (y*width+square.Max.X)*4
				if !alike(shown[from:to], now[from:to]) {
					for y := square.Min.Y; y < square.Max.Y; y++ {
						from, to := (y*width+square.Min.X)*4, (y*width+square.Max.X)*4
						copy(shown[from:to], now[from:to])
					}
					break
				}
			}
		}
	}
}

// changes is the box around every pixel that isn't alike, which begins at an even place, as a frame of a
// WebP has to.
func changes(shown, now []byte, width, height int) image.Rectangle {
	var box image.Rectangle
	for y := range height {
		shown, now := shown[y*width*4:(y+1)*width*4], now[y*width*4:(y+1)*width*4]
		if alike(shown, now) {
			continue
		}
		left, right := 0, width
		for alike(shown[left*4:left*4+4], now[left*4:left*4+4]) {
			left++
		}
		for alike(shown[right*4-4:right*4], now[right*4-4:right*4]) {
			right--
		}
		box = box.Union(image.Rect(left, y, right, y+1))
	}
	box.Min.X &^= 1
	box.Min.Y &^= 1

	return box
}

func alike(a, b []byte) bool {
	for i, value := range a {
		if difference := int(value) - int(b[i]); difference > unseen || difference < -unseen {
			return false
		}
	}

	return true
}

// setLoops writes how often it plays into a WebP that moves (RFC 9649): the encoder had to be told before
// the GIF said so for the last time.
func setLoops(webp []byte, loops int) {
	const about, at = 12 + 18, 12 + 18 + 8 + 4
	if len(webp) >= at+2 && string(webp[about:about+4]) == "ANIM" {
		binary.LittleEndian.PutUint16(webp[at:], uint16(loops)) //nolint:gosec // 65535 at most
	}
}

func fromEncoder(err error) error {
	if errors.Is(err, webpanim.ErrMemory) {
		return ErrTooMuch
	}

	return ErrFailed
}

// worthIt is whether a WebP of so many bytes is worth taking the place of a GIF of so many.
func worthIt(gif, webp int) bool { return webp <= gif/worthOf*worth }
