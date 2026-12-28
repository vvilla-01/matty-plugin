// Package webpanim makes a WebP that moves, frame by frame, with libwebp, Google's own encoder, compiled
// to WebAssembly and from that to Go (libwebp.go): no C, nothing to install or load, and every access
// to its memory checked, with nothing that gets round it. README.md says how it is made.
package webpanim

import (
	"errors"
	"fmt"
	"math"
)

var (
	// ErrMemory is a picture with no room for it in the encoder's 256 MB.
	ErrMemory = errors.New("webpanim: a picture too large for the encoder")

	// ErrEncode is anything else the encoder made nothing of.
	ErrEncode = errors.New("webpanim: the encoder made nothing")
)

// MaxSide is the most pixels a WebP may have on a side.
const MaxSide = 16383

// Maker makes one picture, and is then used up. Not for more than one goroutine.
type Maker struct {
	module *module
	pixels int32
	length int
}

// New starts a picture of width by height that plays loops times, 0 for ever. Quality is 1 to 100 and
// method, how hard it tries, 0 to 6.
func New(width, height, loops, quality, method int) (maker *Maker, err error) {
	defer fault(&err)

	if width <= 0 || height <= 0 || width > MaxSide || height > MaxSide || loops < 0 || loops > 65535 {
		return nil, ErrEncode
	}

	m := newModule(nowhere{})
	m.X_initialize()
	pixels := m.Xbegin(int32(width), int32(height), int32(loops), int32(quality), int32(method))
	if pixels == 0 {
		return nil, ErrMemory
	}

	return &Maker{module: m, pixels: pixels, length: width * height * 4}, nil
}

// Add adds a frame that is shown from the moment at, in milliseconds, the first at 0 and each later than
// the one before. Pixels has four bytes for each: blue, green, red and how solid it is.
func (m *Maker) Add(pixels []byte, at int) (err error) {
	defer fault(&err)

	if len(pixels) != m.length || at < 0 || at > math.MaxInt32 {
		return ErrEncode
	}
	copy(m.module.memory[uint32(m.pixels):][:m.length], pixels)
	if m.module.Xadd(int32(at)) == 0 {
		return ErrEncode
	}

	return nil
}

// Finish is the whole picture, whose last frame is shown until the moment at.
func (m *Maker) Finish(at int) (made []byte, err error) {
	defer fault(&err)

	if at < 0 || at > math.MaxInt32 {
		return nil, ErrEncode
	}
	from := m.module.Xfinish(int32(at))
	size := m.module.Xsize()
	if from == 0 || size <= 0 {
		return nil, ErrEncode
	}

	// Not a copy: the memory it lies in goes when it does.
	return m.module.memory[uint32(from):][:size:size], nil
}

// fault turns what stops the module, such as a look outside its memory, into an error.
func fault(err *error) {
	if fault := recover(); fault != nil {
		*err = fmt.Errorf("%w: %v", ErrEncode, fault)
	}
}

// nowhere is what the module may ask of the outside, which it never needs: its C library would write a
// complaint there.
type nowhere struct{}

const errBadFile = 8

func (nowhere) Xfd_close(int32) int32                     { return errBadFile }
func (nowhere) Xfd_seek(int32, int64, int32, int32) int32 { return errBadFile }
func (nowhere) Xfd_write(_, _, _, _ int32) int32          { return errBadFile }
