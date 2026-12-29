package picclean

import (
	"encoding/binary"
	"errors"
)

// A GIF is a screen, and then frames and extensions, each a row of blocks of up
// to 255 bytes that ends with an empty one (CompuServe, GIF89a). Kept are the
// frames with their colors, their timing, and how often it plays. Comments, plain
// text, which no program shows, what else programs left (XMP is one), and what
// comes behind the end go.

const (
	gifExtension = 0x21
	gifFrame     = 0x2C
	gifEnd       = 0x3B

	gifTiming  = 0xF9
	gifProgram = 0xFF
)

func cleanGIF(in *source, out *sink) error {
	frames := 0
	whole, err := cleanBlocks(in, out, &frames)
	if errors.Is(err, errEnded) && frames > 0 {
		err = nil
	}
	if err != nil || !whole {
		return err
	}

	return out.put([]byte{gifEnd})
}

// cleanBlocks is whether the file came to an end between two blocks, and not in
// the middle of a frame.
func cleanBlocks(in *source, out *sink, frames *int) (whole bool, err error) {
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
			err := gifCopyFrame(in, out)
			if out.written > before {
				*frames++
			}
			if err != nil {
				return out.written == before, err
			}
		case gifExtension:
			if err := gifExtended(in, out); err != nil {
				return true, err
			}
		default:
			// The end, or something that is no block: the programs that show
			// it stop here too.
			if *frames == 0 {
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

func gifCopyFrame(in *source, out *sink) error {
	place, err := in.bytes(9)
	if err != nil {
		return err
	}
	if err := out.put([]byte{gifFrame}, place); err != nil {
		return err
	}
	// The colors, and the size its codes begin with.
	if err := out.copy(in, gifColors(place[8])+1); err != nil {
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

// gifExtended writes a frame's timing and how often it all plays anew, from what
// they say, and passes over every other extension.
func gifExtended(in *source, out *sink) error {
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
		return out.put([]byte{gifExtension, gifTiming, 4}, first[:4], []byte{0})
	case kind == gifProgram && looped && (string(first) == "NETSCAPE2.0" || string(first) == "ANIMEXTS1.0"):
		return out.put([]byte{gifExtension, gifProgram, 11}, []byte("NETSCAPE2.0"),
			[]byte{3, 1, byte(loops), byte(loops >> 8), 0})
	}

	return nil
}
