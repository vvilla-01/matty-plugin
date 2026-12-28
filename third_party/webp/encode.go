// Package webp makes WebP pictures with libwebp, Google's own encoder, compiled to WebAssembly and
// from that to Go (libwebp.go), so that nothing outside the program is needed or loaded.
//
// It is a part of github.com/gen2brain/webp; README.md says which, and what is changed.
package webp

import (
	"errors"
	"image"
	"image/draw"
)

// Errors of Encode.
var (
	ErrMemory = errors.New("webp: a picture too large for the encoder")
	ErrEncode = errors.New("webp: the encoder made nothing")
)

// MaxSide is the most pixels a WebP may have on a side.
const MaxSide = 16383

// The effort of the encoder, 0 to 6: libwebp's own default.
const method = 4

// Encode is a picture as a lossy WebP, with its transparency when it has any. Quality is 1 to 100.
func Encode(picture image.Image, quality int) ([]byte, error) {
	bounds := picture.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if width <= 0 || height <= 0 || width > MaxSide || height > MaxSide {
		return nil, ErrMemory
	}

	// The encoder is handed the rows one after another with nothing between them, which a part of a
	// larger picture (SubImage) is not.
	pixels, packed := picture.(*image.NRGBA)
	if !packed || pixels.Stride != width*4 || len(pixels.Pix) != width*height*4 {
		pixels = image.NewNRGBA(image.Rect(0, 0, width, height))
		draw.Draw(pixels, pixels.Rect, picture, bounds.Min, draw.Src)
	}

	m := newModule()

	in := m.Xmalloc(int32(len(pixels.Pix)))
	if in == 0 || !m.write(in, pixels.Pix) {
		return nil, ErrMemory
	}
	size := m.Xmalloc(8)
	if size == 0 {
		return nil, ErrMemory
	}

	// Colours as they are (0), lossy, and what is under full transparency left to the encoder.
	out := m.Xencode(in, int32(width), int32(height), size, 0, int32(min(max(quality, 1), 100)), method, 0, 0)
	length := load32(m.memory[size:])
	if out == 0 || length == 0 {
		return nil, ErrEncode
	}

	data, ok := m.read(out, length)
	if !ok {
		return nil, ErrEncode
	}

	// The memory the picture was made in goes with this call; the picture is a copy.
	return append([]byte(nil), data...), nil
}

func (m *module) write(at int32, data []byte) bool {
	if at < 0 || int64(at)+int64(len(data)) > int64(len(m.memory)) {
		return false
	}
	copy(m.memory[at:], data)

	return true
}

func (m *module) read(at int32, length uint32) ([]byte, bool) {
	if at < 0 || int64(at)+int64(length) > int64(len(m.memory)) {
		return nil, false
	}

	return m.memory[at:][:length], true
}

func newModule() *module {
	m := newModuleRaw(&host{})
	m.X_initialize()

	return m
}

// host is what the module may ask of the outside: to write a complaint, which nobody reads.
type host struct {
	module *module
}

func (h *host) Init(m any) { h.module = m.(*module) }

func (h *host) Xfd_close(int32) int32 { return 0 }

func (h *host) Xfd_write(_, vectors, count, writtenAt int32) int32 {
	written := uint32(0)
	for i := range count {
		written += load32(h.module.memory[vectors+i*8+4:])
	}
	store32(h.module.memory[writtenAt:], written)

	return 0
}
