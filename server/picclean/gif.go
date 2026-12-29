package picclean

import (
	"encoding/binary"
	"errors"
)

// A GIF is a screen, and then frames and extensions, each a row of blocks of up
// to 255 bytes that ends with an empty one (CompuServe, GIF89a). Kept are the
// frames with their colors, the timing of each, and how often it plays. Comments,
// plain text, which no program shows, what else programs left (XMP is one), a
// timing without a frame, and what comes behind the end go.

const (
	gifExtension = 0x21
	gifFrame     = 0x2C
	gifEnd       = 0x3B

	gifTiming  = 0xF9
	gifProgram = 0xFF
)

type gifCleaner struct {
	in  *source
	out *sink

	frames int
	timing []byte // of the frame that comes

	// How often it plays: where that was written, once it was. Of several, the
	// last counts.
	loops, first uint16
	loopsAt      int64
}

func cleanGIF(in *source, out *sink) error {
	c := &gifCleaner{in: in, out: out}
	whole, err := c.clean()
	if errors.Is(err, errEnded) && c.frames > 0 {
		err = nil
	}
	if err == nil && whole {
		err = out.put([]byte{gifEnd})
	}
	if err == nil && c.loops != c.first {
		err = out.fix(c.loopsAt, binary.LittleEndian.AppendUint16(nil, c.loops))
	}

	return err
}

// clean is whether the file came to an end between two blocks, and not in the
// middle of a frame.
func (c *gifCleaner) clean() (whole bool, err error) {
	in, out := c.in, c.out
	screen, err := in.bytes(13)
	if err != nil {
		return false, err
	}
	if signature := string(screen[:6]); signature != "GIF87a" && signature != "GIF89a" {
		return false, ErrNotFollowed
	}
	if err := out.put(screen); err != nil {
		return false, err
	}
	if err := out.copy(in, gifColors(screen[10])); err != nil {
		return false, err
	}

	for {
		kind, err := in.byte()
		if err != nil {
			return true, err
		}
		switch kind {
		case gifFrame:
			before := out.written
			err := c.frame()
			if out.written > before {
				c.frames++
			}
			if err != nil {
				return out.written == before, err
			}
		case gifExtension:
			if err := c.extension(); err != nil {
				return true, err
			}
		default:
			// The end, or something that is no block: the programs that show
			// it stop here too.
			if c.frames == 0 {
				return false, ErrNotFollowed
			}

			return true, nil
		}
	}
}

// gifColors is how many bytes of colors follow, by the byte that says so.
func gifColors(packed byte) int64 {
	if packed&0x80 == 0 {
		return 0
	}

	return 3 << (packed&7 + 1)
}

func (c *gifCleaner) frame() error {
	in, out := c.in, c.out
	place, err := in.bytes(9)
	if err != nil {
		return err
	}
	colors := gifColors(place[8])
	if colors == 0 {
		place[8] &= 0x40 // whether its lines are in order: the rest is about its colors
	}
	place[8] &^= 0x18 // for later
	if err := out.put(c.timing, []byte{gifFrame}, place); err != nil {
		return err
	}
	c.timing = nil
	// The colors, and the size its codes begin with.
	if err := out.copy(in, colors+1); err != nil {
		return err
	}
	for {
		size, err := in.byte()
		if err != nil {
			return err
		}
		if err := out.putByte(size); err != nil {
			return err
		}
		if size == 0 {
			return nil
		}
		if err := out.copy(in, int64(size)); err != nil {
			return err
		}
	}
}

// extension holds back a frame's timing until the frame comes, and writes how
// often it all plays: both anew, from what they say. It passes over every other
// extension.
func (c *gifCleaner) extension() error {
	in := c.in
	kind, err := in.byte()
	if err != nil {
		return err
	}

	var first []byte
	loops, looped := uint16(0), false
	for at := 0; ; at++ {
		size, err := in.byte()
		if err != nil {
			return err
		}
		if size == 0 {
			break
		}
		block, err := in.bytes(int(size))
		if err != nil {
			return err
		}
		if at == 0 {
			first = block
		} else if !looped && len(block) >= 3 && block[0] == 1 {
			loops, looped = binary.LittleEndian.Uint16(block[1:]), true
		}
	}

	switch {
	case kind == gifTiming && len(first) >= 4:
		// Three bits of the first byte are for later, and say nothing yet.
		c.timing = []byte{gifExtension, gifTiming, 4, first[0] & 0x1F, first[1], first[2], first[3], 0}
		if first[0]&1 == 0 {
			c.timing[6] = 0 // which color is transparent, and none is
		}
	case kind == gifProgram && looped && (string(first) == "NETSCAPE2.0" || string(first) == "ANIMEXTS1.0"):
		c.loops = loops
		if c.loopsAt != 0 {
			return nil
		}
		c.first, c.loopsAt = loops, c.out.written+16

		return c.out.put([]byte{gifExtension, gifProgram, 11}, []byte("NETSCAPE2.0"),
			[]byte{3, 1, byte(loops), byte(loops >> 8), 0})
	}

	return nil
}
