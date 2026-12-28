package gifwebp

import (
	"compress/lzw"
	"errors"
	"io"
)

// A GIF read frame by frame, each as the whole picture that is seen then: the library's own reader holds
// every frame at once, of which a small file can have as many as it likes.
//
// It takes what the format says and what every browser makes of a file that ends early between two
// frames. Whatever else is wrong with one is ErrBroken, and never guessed at.

// gifReader is a GIF part way through.
type gifReader struct {
	rest          []byte
	width, height int

	// loops is as a WebP says it: how often it plays, 0 for ever. A GIF says how often it is repeated, or
	// nothing for once, and may say so as late as after its last frame.
	loops int

	palette []byte // three bytes a colour, for the frames that have none of their own
	canvas  []byte // four bytes a pixel: blue, green, red and 255, or nothing at all
	indexes []byte
	before  []byte // the canvas as it was, for a frame that is taken away again

	last  gifFrame // the one on the canvas
	frame gifFrame // what is known of the next
}

type gifFrame struct {
	x, y, width, height int

	// leaves is what becomes of it: 2 its place is emptied, 3 what was there comes back.
	leaves      byte
	stays       int // in milliseconds
	transparent int // the index of the colour that isn't there, or -1
}

// gifSize is how large a GIF says it is, from its first bytes.
func gifSize(data []byte) (width, height int, err error) {
	if len(data) < 13 || string(data[:6]) != "GIF87a" && string(data[:6]) != "GIF89a" {
		return 0, 0, ErrBroken
	}
	width, height = little16(data[6:]), little16(data[8:])
	if width == 0 || height == 0 {
		return 0, 0, ErrBroken
	}
	if width*height > MaxPixels {
		return 0, 0, ErrTooMuch
	}

	return width, height, nil
}

func little16(data []byte) int { return int(data[0]) | int(data[1])<<8 }

func newGIFReader(data []byte) (*gifReader, error) {
	width, height, err := gifSize(data)
	if err != nil {
		return nil, err
	}

	r := &gifReader{width: width, height: height, loops: 1, canvas: make([]byte, width*height*4)}
	flags := data[10]
	r.rest = data[13:]
	if r.palette, err = r.colours(flags); err != nil {
		return nil, err
	}

	return r, nil
}

// take is the next n bytes.
func (r *gifReader) take(n int) ([]byte, error) {
	if len(r.rest) < n {
		return nil, ErrBroken
	}
	taken := r.rest[:n]
	r.rest = r.rest[n:]

	return taken, nil
}

// colours is the palette that follows, if flags say that one does.
func (r *gifReader) colours(flags byte) ([]byte, error) {
	if flags&0x80 == 0 {
		return nil, nil
	}

	return r.take(3 << (flags&7 + 1))
}

// next puts the next frame on the canvas and answers how long it is shown, in milliseconds. The end is
// io.EOF.
func (r *gifReader) next() (stays int, err error) {
	r.frame = gifFrame{transparent: -1}

	for {
		kind, err := r.take(1)
		if err != nil {
			return 0, io.EOF
		}
		switch kind[0] {
		case '!':
			err = r.extension()
		case ',':
			if err = r.image(); err == nil {
				r.last = r.frame
				return r.last.stays, nil
			}
		default:
			// ';', or something no browser reads past either.
			return 0, io.EOF
		}
		if err != nil {
			return 0, err
		}
	}
}

// extension reads what is said about the next frame, or about the whole, and leaves out the rest.
func (r *gifReader) extension() error {
	label, err := r.take(1)
	if err != nil {
		return err
	}

	first, err := r.block()
	if err != nil {
		return err
	}
	second := first
	if len(first) > 0 {
		if second, err = r.block(); err != nil {
			return err
		}
	}

	switch {
	case label[0] == 0xf9 && len(first) >= 4:
		r.frame.leaves = first[0] >> 2 & 7
		if r.frame.leaves == 4 {
			// Some old programs write 3 like this, and every browser takes it for that.
			r.frame.leaves = 3
		}
		r.frame.stays = little16(first[1:]) * 10
		r.frame.transparent = -1
		if first[0]&1 != 0 {
			r.frame.transparent = int(first[3])
		}
	case label[0] == 0xff && len(second) >= 3 && second[0] == 1 &&
		(string(first) == "NETSCAPE2.0" || string(first) == "ANIMEXTS1.0"):
		if r.loops = little16(second[1:]); r.loops > 0 {
			r.loops = min(r.loops+1, 65535)
		}
	}

	for len(second) > 0 {
		if second, err = r.block(); err != nil {
			return err
		}
	}

	return nil
}

// block is the next of the pieces data comes in, empty for the end of it.
func (r *gifReader) block() ([]byte, error) {
	size, err := r.take(1)
	if err != nil {
		return nil, err
	}

	return r.take(int(size[0]))
}

func (r *gifReader) image() error {
	head, err := r.take(9)
	if err != nil {
		return err
	}
	f := &r.frame
	f.x, f.y, f.width, f.height = little16(head), little16(head[2:]), little16(head[4:]), little16(head[6:])
	if f.width == 0 || f.height == 0 || f.x+f.width > r.width || f.y+f.height > r.height {
		return ErrBroken
	}
	flags := head[8]
	palette, err := r.colours(flags)
	if err != nil {
		return err
	}
	if palette == nil {
		palette = r.palette
	}

	if err := r.unpack(f.width * f.height); err != nil {
		return err
	}
	colours := len(palette) / 3
	for _, index := range r.indexes {
		if int(index) >= colours && int(index) != f.transparent {
			return ErrBroken
		}
	}

	// What every browser does with a frame that says it is there for no time at all.
	if f.stays <= 10 {
		f.stays = 100
	}

	r.takeAway()
	if f.leaves == 3 {
		r.before = append(r.before[:0], r.canvas...)
	}
	r.draw(palette, flags&0x40 != 0)

	return nil
}

// unpack reads the n indexes of a frame.
func (r *gifReader) unpack(n int) error {
	width, err := r.take(1)
	if err != nil {
		return err
	}
	if width[0] < 2 || width[0] > 8 {
		return ErrBroken
	}

	if cap(r.indexes) < n {
		r.indexes = make([]byte, n)
	}
	r.indexes = r.indexes[:n]

	packed := &gifPacked{gif: r}
	unpacked := lzw.NewReader(packed, lzw.LSB, int(width[0]))
	defer unpacked.Close()
	if _, err := io.ReadFull(unpacked, r.indexes); err != nil {
		return ErrBroken
	}

	// Whatever is left of it.
	for !packed.over {
		if err := packed.more(); err != nil && !errors.Is(err, io.EOF) {
			return err
		}
	}

	return nil
}

// gifPacked is a frame's data, as one.
type gifPacked struct {
	gif  *gifReader
	left []byte
	over bool
}

func (p *gifPacked) more() (err error) {
	if p.over {
		return io.EOF
	}
	if p.left, err = p.gif.block(); err == nil && len(p.left) == 0 {
		p.over, err = true, io.EOF
	}

	return err
}

func (p *gifPacked) ReadByte() (byte, error) {
	if len(p.left) == 0 {
		if err := p.more(); err != nil {
			return 0, err
		}
	}
	next := p.left[0]
	p.left = p.left[1:]

	return next, nil
}

func (p *gifPacked) Read(into []byte) (int, error) {
	if len(p.left) == 0 {
		if err := p.more(); err != nil {
			return 0, err
		}
	}
	n := copy(into, p.left)
	p.left = p.left[n:]

	return n, nil
}

// takeAway leaves the canvas as the frame on it says.
func (r *gifReader) takeAway() {
	switch r.last.leaves {
	case 2:
		for y := r.last.y; y < r.last.y+r.last.height; y++ {
			clear(r.canvas[(y*r.width+r.last.x)*4:][:r.last.width*4])
		}
	case 3:
		copy(r.canvas, r.before)
	}
}

// The rows of a frame in the order they come when it is interlaced: from where, and how far apart.
var gifPasses = [4][2]int{{0, 8}, {4, 8}, {2, 4}, {1, 2}}

func (r *gifReader) draw(palette []byte, interlaced bool) {
	var colours [256][4]byte
	for i := range min(len(palette)/3, 256) {
		if i != r.frame.transparent {
			colours[i] = [4]byte{palette[i*3+2], palette[i*3+1], palette[i*3], 255}
		}
	}

	f, from := &r.frame, r.indexes
	row := func(y int) {
		to := r.canvas[((f.y+y)*r.width+f.x)*4:][:f.width*4]
		for x, index := range from[:f.width] {
			if colour := &colours[index]; colour[3] != 0 {
				copy(to[x*4:x*4+4], colour[:])
			}
		}
		from = from[f.width:]
	}

	if !interlaced {
		for y := range f.height {
			row(y)
		}
		return
	}
	for _, pass := range gifPasses {
		for y := pass[0]; y < f.height; y += pass[1] {
			row(y)
		}
	}
}
