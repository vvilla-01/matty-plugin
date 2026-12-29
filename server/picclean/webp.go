package picclean

import (
	"encoding/binary"
	"errors"
)

// A WebP is a RIFF file: chunks, each with its kind and its length (RFC 9649).
// Kept are the picture and its transparency, or the frames and how they play, each
// where it is looked for. EXIF but for which way up it is, XMP, every chunk that
// isn't known or has no use, in a frame too, and what comes behind the end go.

const (
	webpHead  = 12 // RIFF, the length of the rest, WEBP
	webpPlays = 6  // what an ANIM says: the color behind it all, and how often it plays

	webpProfile   = 0x20
	webpAlpha     = 0x10
	webpExif      = 0x08
	webpAnimation = 0x02
)

type webpCleaner struct {
	in   *source
	out  *sink
	left int64 // of the file, by the length it says

	extended, drawn bool
	colored, turned bool // it says that it has a color profile, or EXIF: without, programs use none
	flags           byte
	had             map[string]bool // which chunks there were that there can be one of

	// odd is that the chunk being read has the byte behind it that makes its
	// length even.
	odd bool
}

func cleanWebP(in *source, out *sink) error {
	head, err := in.bytes(webpHead)
	if err != nil {
		return err
	}
	if string(head[:4]) != "RIFF" || string(head[8:]) != "WEBP" {
		return ErrNotFollowed
	}
	if err := out.put(head[:4], make([]byte, 4), head[8:]); err != nil {
		return err
	}

	c := &webpCleaner{in: in, out: out, had: map[string]bool{}, left: int64(binary.LittleEndian.Uint32(head[4:])) - 4}
	for first := true; ; first = false {
		more, err := c.one(first)
		if errors.Is(err, errEnded) && c.drawn {
			// The picture was there, and what comes behind it is no loss.
			more, err = false, nil
		}
		if err != nil {
			return err
		}
		if !more {
			break
		}
	}
	if !c.drawn {
		return ErrNotFollowed
	}

	if c.extended {
		if err := out.fix(webpHead+8, []byte{c.flags}); err != nil {
			return err
		}
	}

	return out.fix(4, webpLength(out.written-8))
}

func webpLength(n int64) []byte {
	return binary.LittleEndian.AppendUint32(nil, uint32(n)) //nolint:gosec // never past what a fetch may bring
}

// one takes the next chunk, and is whether there can be another.
func (c *webpCleaner) one(first bool) (more bool, err error) {
	if c.left < 8 {
		return false, nil
	}
	kind, length, err := c.head(&c.left)
	if err != nil {
		return false, err
	}
	if first && kind != "VP8X" && kind != "VP8 " && kind != "VP8L" {
		return false, ErrNotFollowed
	}

	switch {
	case kind == "VP8X" && first:
		return true, c.extend(length)

	case kind == "VP8L" && c.had["ALPH"] && !c.moves() && !c.drawn:
		// Its transparency is within it. Few programs show this.
		return false, ErrNotFollowed

	case (kind == "VP8 " || kind == "VP8L") && !c.moves() && !c.drawn:
		// Without the extended header, the picture is all there is.
		return c.extended, c.picture(kind, length)

	case kind == "ALPH" && !c.moves() && !c.drawn && c.flags&webpAlpha != 0 && c.first(kind):
		return true, c.copy(kind, length)

	case kind == "ANIM" && c.moves() && !c.drawn && length >= webpPlays && c.first(kind):
		plays, err := c.in.bytes(webpPlays)
		if err != nil {
			return false, err
		}
		if err := c.skip(length - webpPlays); err != nil {
			return false, err
		}

		return true, c.put(kind, plays)

	case kind == "ANMF" && c.moves():
		if !c.had["ANIM"] {
			// No program shows it.
			return false, ErrNotFollowed
		}

		return true, c.frame(length)

	case kind == "ICCP" && c.colored && length <= maxProfile && c.first(kind):
		raw, err := c.data(length)
		if err != nil {
			return false, err
		}
		profile := cleanProfile(raw, "RGB ")
		if profile == nil {
			return true, nil
		}
		c.flags |= webpProfile

		return true, c.put("ICCP", profile)

	case kind == "EXIF" && length <= maxExif && c.first(kind):
		exif, err := c.data(length)
		if err != nil {
			return false, err
		}
		// Some programs put the word there that JPEG has.
		if len(exif) >= 6 && string(exif[:6]) == string(jpegExif) {
			exif = exif[6:]
		}
		orientation := orientationOf(exif)
		if orientation == upright {
			return true, nil
		}
		if c.turned {
			c.flags |= webpExif
		}

		return true, c.put("EXIF", orientationOnly(orientation))
	}

	return true, c.skip(length)
}

// moves is whether it is an animation: its picture is in its frames then, and
// nowhere else.
func (c *webpCleaner) moves() bool { return c.flags&webpAnimation != 0 }

// first is whether this is the first chunk of its kind.
func (c *webpCleaner) first(kind string) bool {
	had := c.had[kind]
	c.had[kind] = true

	return !had
}

// head reads the head of a chunk that is within left, and takes the whole of it
// from left. The last chunk may do without the byte that makes it even.
func (c *webpCleaner) head(left *int64) (kind string, length int64, err error) {
	var head [8]byte
	if err := c.in.fill(head[:]); err != nil {
		return "", 0, err
	}
	length = int64(binary.LittleEndian.Uint32(head[4:]))

	*left -= 8
	if length > *left {
		return "", 0, errEnded
	}
	*left -= length
	if c.odd = length&1 != 0 && *left > 0; c.odd {
		*left--
	}

	return string(head[:4]), length, nil
}

// extend takes the extended header. What of its flags is so is only known at
// the end.
func (c *webpCleaner) extend(length int64) error {
	if length != 10 {
		return ErrNotFollowed
	}
	header, err := c.data(length)
	if err != nil {
		return err
	}
	c.extended, c.flags = true, header[0]&(webpAlpha|webpAnimation)
	c.colored, c.turned = header[0]&webpProfile != 0, header[0]&webpExif != 0

	return c.put("VP8X", append(make([]byte, 4), header[4:]...))
}

// data is a chunk in memory: the caller holds length to a bound of its own.
func (c *webpCleaner) data(length int64) ([]byte, error) {
	data, err := c.in.bytes(int(length))
	if err != nil {
		return nil, err
	}

	return data, c.skip(0)
}

// skip passes over the next n bytes, and what makes the chunk that ends there
// even.
func (c *webpCleaner) skip(n int64) error {
	if err := c.in.skip(n); err != nil || !c.odd {
		return err
	}
	c.odd = false
	if err := c.in.skip(1); err != nil && !errors.Is(err, errEnded) {
		return err
	}

	return nil
}

func (c *webpCleaner) put(kind string, data []byte) error {
	if err := c.out.put([]byte(kind), webpLength(int64(len(data))), data); err != nil {
		return err
	}

	return c.out.put(make([]byte, len(data)&1))
}

func (c *webpCleaner) copy(kind string, length int64) error {
	if err := c.out.put([]byte(kind), webpLength(length)); err != nil {
		return err
	}
	if err := c.out.copy(c.in, length); err != nil {
		if errors.Is(err, errEnded) {
			// Half a picture: what is written says that there is more.
			return ErrNotFollowed
		}

		return err
	}
	if err := c.skip(0); err != nil {
		return err
	}

	return c.out.put(make([]byte, length&1))
}

func (c *webpCleaner) picture(kind string, length int64) error {
	if err := c.copy(kind, length); err != nil {
		return err
	}
	c.drawn = true

	return nil
}

// frame takes one of an animation: where it goes and for how long, and then
// chunks as in a file, of which the picture's stay.
func (c *webpCleaner) frame(length int64) error {
	const head = 16
	if length < head {
		return ErrNotFollowed
	}
	place, err := c.in.bytes(head)
	if err != nil {
		return notHalf(err)
	}
	place[head-1] &= 0x03 // six bits of the last are for later, and say nothing yet
	begins := c.out.written
	if err := c.out.put([]byte("ANMF"), webpLength(length), place); err != nil {
		return err
	}

	// The frame's own, while the chunks in it have theirs.
	odd := c.odd
	left := length - head
	drawn, sheer := false, false
	for left >= 8 {
		kind, inner, err := c.head(&left)
		if err != nil {
			return notHalf(err)
		}
		if drawn || kind != "VP8 " && kind != "VP8L" && (kind != "ALPH" || sheer) {
			if err := c.skip(inner); err != nil {
				return notHalf(err)
			}

			continue
		}
		if kind == "VP8L" && sheer {
			return ErrNotFollowed
		}
		if err := c.copy(kind, inner); err != nil {
			return err
		}
		if drawn = kind != "ALPH"; !drawn {
			// Programs use it even where the file says that nothing is
			// transparent, and get the colors wrong.
			sheer = true
			c.flags |= webpAlpha
		}
	}
	c.odd = odd
	if err := c.skip(left); err != nil {
		return notHalf(err)
	}
	if !drawn {
		return ErrNotFollowed
	}

	c.drawn = true
	if now := c.out.written - begins - 8; now != length {
		return c.out.fix(begins+4, webpLength(now))
	}

	return nil
}

// notHalf is err, but that a frame which breaks off is no frame.
func notHalf(err error) error {
	if errors.Is(err, errEnded) {
		return ErrNotFollowed
	}

	return err
}
