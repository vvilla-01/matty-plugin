package picclean

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
)

// A PNG is chunks, each with its length, its kind and a checksum (W3C, Portable
// Network Graphics, third edition). Kept are those that draw the picture or its
// animation, and say what its colors are: each once, in the place and the length
// in which programs look at it. Text of every kind, EXIF but for which way up it
// is, the time, every chunk that isn't known or has no use, and what comes behind
// the end go.

const pngSignature = "\x89PNG\r\n\x1a\n"

// pngSmall is the chunks that are kept whole, and how long each is in a picture
// of a color type. One of another length is no such chunk to any program that
// shows pictures, and nor is a second one, or one behind the picture's beginning.
var pngSmall = map[string]func(colors byte) (least, most uint32){
	"PLTE": func(colors byte) (uint32, uint32) {
		if colors == pngPalette {
			return 3, 768
		}

		return 0, 0 // a hint for screens of few colors
	},
	"tRNS": func(colors byte) (uint32, uint32) {
		switch colors {
		case pngGray:
			return 2, 2
		case pngColor:
			return 6, 6
		case pngPalette:
			return 1, 256
		}

		return 0, 0
	},
	"bKGD": func(colors byte) (uint32, uint32) {
		switch colors {
		case pngPalette:
			return 1, 1
		case pngGray, pngGrayAlpha:
			return 2, 2
		}

		return 6, 6
	},
	"sBIT": func(colors byte) (uint32, uint32) {
		long := map[byte]uint32{pngGray: 1, pngGrayAlpha: 2, pngColor: 3, pngPalette: 3, pngColorAlpha: 4}[colors]

		return long, long
	},
	"gAMA": exactly(4),
	"cHRM": exactly(32),
	"sRGB": exactly(1),
	"cICP": exactly(4),
	"mDCV": exactly(24),
	"cLLI": exactly(8),
	"pHYs": exactly(9),
	"acTL": exactly(8),
}

func exactly(length uint32) func(byte) (uint32, uint32) {
	return func(byte) (uint32, uint32) { return length, length }
}

// The color types a PNG can have.
const (
	pngGray       = 0
	pngColor      = 2
	pngPalette    = 3
	pngGrayAlpha  = 4
	pngColorAlpha = 6
)

type pngCleaner struct {
	in  *source
	out *sink

	colors byte
	depth  byte            // how many bits each of its numbers has
	drawn  bool            // the picture has begun
	had    map[string]bool // which chunks there were that there can be one of

	// Of an animation: how many frames are still to come, by what it says of
	// itself, the header of the next one, and that one without the picture's own
	// data has begun.
	frames uint32
	frame  bool
	timing []byte
}

func cleanPNG(in *source, out *sink) error {
	c := &pngCleaner{in: in, out: out, had: map[string]bool{}}
	err := c.clean()
	if errors.Is(err, errEnded) && c.drawn {
		// As much of it as there is.
		return nil
	}

	return err
}

func (c *pngCleaner) clean() error {
	signature, err := c.in.bytes(len(pngSignature))
	if err != nil {
		return err
	}
	if string(signature) != pngSignature {
		return ErrNotFollowed
	}
	if err := c.out.put(signature); err != nil {
		return err
	}

	for first := true; ; first = false {
		var head [8]byte
		if err := c.in.fill(head[:]); err != nil {
			return err
		}
		length, kind := binary.BigEndian.Uint32(head[:]), string(head[4:])
		if length > 1<<31-1 || !letters(kind) || first != (kind == "IHDR") {
			return ErrNotFollowed
		}
		if kind == "IEND" {
			if !c.drawn {
				return ErrNotFollowed
			}

			return c.put(kind, nil)
		}
		if err := c.one(kind, length); err != nil {
			return err
		}
	}
}

// one takes a chunk's data and checksum.
func (c *pngCleaner) one(kind string, length uint32) error {
	if small, found := pngSmall[kind]; found {
		least, most := small(c.colors)
		fits := most > 0 && length >= least && length <= most && (kind != "PLTE" || length%3 == 0)
		if c.colors == pngPalette && (kind == "tRNS" || kind == "bKGD") {
			// They are about the colors, and nothing before there are any.
			fits = fits && c.had["PLTE"]
		}
		switch {
		case fits && !c.drawn && !c.had[kind]:
			return c.small(kind, length)
		case kind == "PLTE" && c.colors == pngPalette && !c.had[kind]:
			// Without its colors there is no picture.
			return ErrNotFollowed
		}

		return c.skip(length)
	}

	switch {
	case kind == "IHDR":
		return c.header(length)

	case kind == "IDAT":
		if !c.drawn {
			c.drawn = true
			if c.frames == 0 {
				c.timing = nil // it is no animation
			}
			if err := c.putTiming(); err != nil {
				return err
			}
		}

		return c.copy(kind, length)

	case kind == "fcTL" && length == 26:
		// Held back until there is a frame for it.
		data, err := c.data(kind, length)
		if data != nil {
			c.timing = data
		}
		if c.drawn && c.frames == 0 {
			// Programs have stopped by now.
			c.timing, c.frame = nil, false
		}

		return err

	case kind == "fdAT" && c.drawn && (c.frame || c.timing != nil):
		c.frame = true
		if err := c.putTiming(); err != nil {
			return err
		}

		return c.copy(kind, length)

	case kind == "iCCP" && length <= maxProfile && !c.drawn && !c.had[kind]:
		data, err := c.data(kind, length)
		if err != nil || data == nil {
			return err
		}
		// The first counts, also when it is no good. Many would take long.
		c.had[kind] = true
		if packed := cleanPackedProfile(data, c.spaces()...); packed != nil {
			return c.put(kind, packed)
		}

		return nil

	case kind == "eXIf" && length <= maxExif && !c.had[kind]:
		data, err := c.data(kind, length)
		if err != nil || data == nil {
			return err
		}
		c.had[kind] = true
		if orientation := orientationOf(data); orientation != upright {
			return c.put(kind, orientationOnly(orientation))
		}

		return nil

	case kind[0] >= 'A' && kind[0] <= 'Z':
		// One the picture can't be shown without, by its name.
		return ErrNotFollowed
	}

	return c.skip(length)
}

// spaces is what a color profile of this picture can be for. Programs take one
// for colors for a gray picture too.
func (c *pngCleaner) spaces() []string {
	if c.colors == pngGray || c.colors == pngGrayAlpha {
		return []string{"GRAY", "RGB "}
	}

	return []string{"RGB "}
}

func (c *pngCleaner) header(length uint32) error {
	if length != 13 {
		return ErrNotFollowed
	}
	data, err := c.data("IHDR", length)
	if err != nil {
		return err
	}
	if data == nil {
		return ErrNotFollowed
	}
	c.depth, c.colors = data[8], data[9]
	switch c.colors {
	case pngGray, pngColor, pngPalette, pngGrayAlpha, pngColorAlpha:
		return c.put("IHDR", data)
	}

	return ErrNotFollowed
}

func (c *pngCleaner) small(kind string, length uint32) error {
	data, err := c.data(kind, length)
	if err != nil {
		return err
	}
	if data == nil {
		if kind == "PLTE" {
			return ErrNotFollowed
		}

		return nil
	}
	c.had[kind] = true
	switch kind {
	case "acTL":
		if c.frames = binary.BigEndian.Uint32(data); c.frames == 0 {
			return nil
		}
	case "PLTE":
		clear(data[min(len(data), 3*c.nameable()):])
	case "tRNS":
		if c.colors == pngPalette {
			clear(data[min(len(data), c.nameable()):])
		}
	}

	return c.put(kind, data)
}

// nameable is how many colors of a palette the picture's numbers can name. What
// is said of others is of no use, and zeros take its place. Its length stays: some
// programs show no picture that says of more colors than it has how clear they
// are, and with fewer colors it could come to that.
func (c *pngCleaner) nameable() int { return 1 << min(c.depth, 8) }

func (c *pngCleaner) putTiming() error {
	if c.timing == nil {
		return nil
	}
	timing := c.timing
	c.timing = nil
	c.frames--

	return c.put("fcTL", timing)
}

func (c *pngCleaner) skip(length uint32) error {
	return c.in.skip(int64(length) + 4)
}

// copy puts a chunk as it is, with the checksum it has.
func (c *pngCleaner) copy(kind string, length uint32) error {
	if err := c.out.put(binary.BigEndian.AppendUint32(nil, length), []byte(kind)); err != nil {
		return err
	}

	return c.out.copy(c.in, int64(length)+4)
}

func letters(kind string) bool {
	for i := range len(kind) {
		if c := kind[i] | 0x20; c < 'a' || c > 'z' {
			return false
		}
	}

	return true
}

// data is a chunk's data, or nil when its checksum is wrong and nobody would use
// it.
func (c *pngCleaner) data(kind string, length uint32) ([]byte, error) {
	data, err := c.in.bytes(int(length) + 4)
	if err != nil {
		return nil, err
	}
	data, said := data[:length], binary.BigEndian.Uint32(data[length:])
	if pngSum(kind, data) != said {
		return nil, nil
	}

	return data, nil
}

func (c *pngCleaner) put(kind string, data []byte) error {
	head := binary.BigEndian.AppendUint32(nil, uint32(len(data))) //nolint:gosec // never past maxProfile
	head = append(head, kind...)

	return c.out.put(head, data, binary.BigEndian.AppendUint32(nil, pngSum(kind, data)))
}

func pngSum(kind string, data []byte) uint32 {
	return crc32.Update(crc32.ChecksumIEEE([]byte(kind)), crc32.IEEETable, data)
}

// cleanPackedProfile is what an iCCP chunk may hold of what this one does, or
// nothing.
func cleanPackedProfile(data []byte, spaces ...string) []byte {
	defer aloneWithProfile()()

	profile := rebuiltProfile(unpackedProfile(data), spaces)
	if profile == nil {
		return nil
	}

	return packedProfile(profile)
}

// unpackedProfile is the color profile in an iCCP chunk, or nothing: its name,
// up to 79 letters, a zero, how it is packed (0), and the profile.
func unpackedProfile(data []byte) []byte {
	name, packed, found := bytes.Cut(data, []byte{0})
	if !found || len(name) > 79 || len(packed) < 1 || packed[0] != 0 {
		return nil
	}
	reader, err := zlib.NewReader(bytes.NewReader(packed[1:]))
	if err != nil {
		return nil
	}
	// What colors are doesn't pack to a hundredth. A row of zeros does, and a few
	// bytes of it could ask for much work.
	most := min(maxProfile, 64<<10+100*len(packed))
	profile, err := io.ReadAll(io.LimitReader(reader, int64(most)+1))
	if err != nil || len(profile) > most {
		return nil
	}

	return profile
}

func packedProfile(profile []byte) []byte {
	packed := bytes.NewBufferString("ICC Profile\x00\x00")
	writer := zlib.NewWriter(packed)
	_, _ = writer.Write(profile) // nothing in memory can fail
	_ = writer.Close()

	return packed.Bytes()
}
