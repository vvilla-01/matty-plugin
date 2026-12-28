package gifwebp

import (
	"encoding/binary"
	"errors"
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

// takeOver brings shown, the picture that the encoder was given last, up to now, but for the squares that
// it would leave as they were anyway.
//
// It compares a frame with the one it was given before, and not with what its WebP shows by then. In a
// slow fade every step is too small for it, so all of them would be left out, and bright squares stand in
// a picture that has long gone dark. Like this the steps add up until they are large enough.
func takeOver(shown, now []byte, width, height int) {
	for top := 0; top < height; top += blockSide {
		for left := 0; left < width; left += blockSide {
			rows, bytes := min(blockSide, height-top), min(blockSide, width-left)*4
			for y := range rows {
				at := ((top+y)*width + left) * 4
				if !alike(shown[at:at+bytes], now[at:at+bytes]) {
					for y := range rows {
						at := ((top+y)*width + left) * 4
						copy(shown[at:at+bytes], now[at:at+bytes])
					}
					break
				}
			}
		}
	}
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
