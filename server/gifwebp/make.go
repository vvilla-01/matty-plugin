package gifwebp

import (
	"errors"
	"io"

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

		// How often it plays stands before its first frame, if anywhere.
		if maker == nil {
			if maker, err = webpanim.New(r.width, r.height, r.loops, quality, method); err != nil {
				return nil, fromEncoder(err)
			}
		}
		if err := maker.Add(r.canvas, at); err != nil {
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
	if !worthIt(len(gif), len(made)) {
		return nil, ErrNoSmaller
	}

	return made, nil
}

func fromEncoder(err error) error {
	if errors.Is(err, webpanim.ErrMemory) {
		return ErrTooMuch
	}

	return ErrFailed
}

// worthIt is whether a WebP of so many bytes is worth taking the place of a GIF of so many.
func worthIt(gif, webp int) bool { return webp <= gif/worthOf*worth }
