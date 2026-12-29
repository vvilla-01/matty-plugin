package picclean

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
)

// A JPEG is segments, each with its length, and the packed data of its scans,
// which ends at the next marker (ITU T.81, annex B). Kept are the frame, the
// scans, and of the tables those that a scan uses: each only when it is exactly
// as long as what it holds, and held back until its use comes. Written anew are
// the pixel density, Adobe's note of how colors are stored, the color profile and
// which way up the picture is. Everything else goes: EXIF, XMP, IPTC, comments,
// thumbnails, the picture's origin and signatures, tables nothing uses, and all
// that comes behind the end, such as the video of a motion photo.

const (
	jpegSOF0  = 0xC0
	jpegSOF3  = 0xC3
	jpegDHT   = 0xC4
	jpegSOF9  = 0xC9 // from here on with arithmetic coding
	jpegSOF11 = 0xCB
	jpegDAC   = 0xCC
	jpegRST0  = 0xD0
	jpegRST7  = 0xD7
	jpegSOI   = 0xD8
	jpegEOI   = 0xD9
	jpegSOS   = 0xDA
	jpegDQT   = 0xDB
	jpegDNL   = 0xDC
	jpegDRI   = 0xDD
	jpegAPP0  = 0xE0
	jpegAPP1  = 0xE1
	jpegAPP2  = 0xE2
	jpegAPPE  = 0xEE
	jpegAPPF  = 0xEF
	jpegCOM   = 0xFE
	jpegTEM   = 0x01

	// jpegProfilePart is how much of a color profile one segment takes.
	jpegProfilePart = 0xFFFF - 2 - 14

	// jpegMostParts is how many colors a frame can have, and how many tables of
	// a kind there are.
	jpegMostParts = 4
)

var (
	jpegJFIF    = []byte("JFIF\x00")
	jpegExif    = []byte("Exif\x00\x00")
	jpegProfile = []byte("ICC_PROFILE\x00")
	jpegAdobe   = []byte("Adobe")
)

type jpegCleaner struct {
	in  *source
	out *sink

	density, turned bool
	scans           int
	profile         jpegProfileParts
	adobe           jpegTable
	segment         [0xFFFF]byte

	// The frame: how it is packed, and which quantization table each of its
	// colors has. Zero before there is one.
	frame      byte
	quantized  []byte
	heightless bool

	quantize [jpegMostParts]jpegTable
	huffman  [2 * jpegMostParts]jpegTable // those of the first coefficient, then those of the others
	arrange  [2 * jpegMostParts]jpegTable // the same for arithmetic coding
	restart  jpegTable
}

// jpegTable is something that holds for what comes after it until there is
// another. It is written once it is used, if that is not what was written last.
type jpegTable struct {
	held, written []byte
}

func (t *jpegTable) hold(table []byte) { t.held = bytes.Clone(table) }

// use is the table if it has to be written now.
func (t *jpegTable) use() []byte {
	if t.held == nil || bytes.Equal(t.held, t.written) {
		return nil
	}
	t.written = t.held

	return t.held
}

func cleanJPEG(in *source, out *sink) error {
	c := &jpegCleaner{in: in, out: out}

	err := c.clean()
	if errors.Is(err, errEnded) && c.scans > 0 {
		err = nil
	}
	if err != nil {
		return err
	}

	return out.put([]byte{0xFF, jpegEOI})
}

func (c *jpegCleaner) clean() error {
	start, err := c.in.bytes(2)
	if err != nil {
		return err
	}
	if start[0] != 0xFF || start[1] != jpegSOI {
		return ErrNotFollowed
	}
	if err := c.out.put(start); err != nil {
		return err
	}

	marker, err := c.marker()
	for err == nil {
		switch {
		case marker == jpegEOI:
			if c.scans == 0 {
				return ErrNotFollowed
			}

			return nil
		case marker == jpegSOI:
			return ErrNotFollowed
		case marker >= jpegRST0 && marker <= jpegRST7, marker == jpegTEM:
			// Without a length, and nothing outside a scan.
			marker, err = c.marker()
		default:
			marker, err = c.one(marker)
		}
	}

	return err
}

// one takes the segment that begins with marker, and with a scan what it
// begins. It answers the marker behind it.
func (c *jpegCleaner) one(marker byte) (byte, error) {
	var length [2]byte
	if err := c.in.fill(length[:]); err != nil {
		return 0, err
	}
	n := int(binary.BigEndian.Uint16(length[:])) - 2
	if n < 0 {
		return 0, ErrNotFollowed
	}
	segment := c.segment[:n]
	if err := c.in.fill(segment); err != nil {
		return 0, err
	}

	var err error
	switch {
	case marker == jpegAPP0:
		err = c.jfif(segment)
	case marker == jpegAPP1:
		err = c.exif(segment)
	case marker == jpegAPP2:
		c.profile.take(segment)
	case marker == jpegAPPE:
		c.colors(segment)
	case marker > jpegAPP2 && marker <= jpegAPPF, marker == jpegCOM:
	case marker == jpegDQT, marker == jpegDHT, marker == jpegDAC, marker == jpegDRI:
		if !c.table(marker, segment) {
			err = ErrNotFollowed
		}
	case marker == jpegDNL:
		// How high the picture is, behind the first scan of one that didn't say.
		if len(segment) != 2 {
			err = ErrNotFollowed
		} else if c.heightless && c.scans == 1 {
			c.heightless = false
			err = c.put(marker, segment)
		}
	case marker == jpegSOS:
		return c.scan(segment)
	case marker >= jpegSOF0 && marker <= jpegSOF3, marker >= jpegSOF9 && marker <= jpegSOF11:
		err = c.begin(marker, segment)
	default:
		// Among them the frames of pictures in several sizes at once, which no
		// program shows.
		err = ErrNotFollowed
	}
	if err != nil {
		return 0, err
	}

	return c.marker()
}

// table holds back the tables in segment, and is whether they are as long as
// what they say they hold.
func (c *jpegCleaner) table(marker byte, segment []byte) bool {
	if marker == jpegDRI {
		c.restart.hold(segment)

		return len(segment) == 2
	}

	for len(segment) > 0 {
		kind, number := int(segment[0]>>4), int(segment[0]&0x0F)
		if kind > 1 || number >= jpegMostParts {
			return false
		}

		size := 0
		var tables []jpegTable
		switch marker {
		case jpegDQT: // 64 numbers of a byte, or of two
			size, tables = 1+64*(1+kind), c.quantize[number:]
		case jpegDAC:
			size, tables = 2, c.arrange[kind*jpegMostParts+number:]
		case jpegDHT: // how many codes there are of each length, and what they are for
			if len(segment) < 17 {
				return false
			}
			codes := 0
			for _, some := range segment[1:17] {
				codes += int(some)
			}
			if codes > 256 {
				return false
			}
			size, tables = 17+codes, c.huffman[kind*jpegMostParts+number:]
		}
		if size > len(segment) {
			return false
		}
		tables[0].hold(segment[:size])
		segment = segment[size:]
	}

	return true
}

// begin takes the frame's header: how large the picture is, and its colors.
func (c *jpegCleaner) begin(marker byte, header []byte) error {
	if c.frame != 0 || len(header) < 6 {
		return ErrNotFollowed
	}
	parts := int(header[5])
	if parts < 1 || parts > jpegMostParts || len(header) != 6+3*parts {
		return ErrNotFollowed
	}
	for part := header[6:]; len(part) > 0; part = part[3:] {
		if part[2] >= jpegMostParts {
			return ErrNotFollowed
		}
		c.quantized = append(c.quantized, part[2])
	}
	c.frame, c.heightless = marker, header[1] == 0 && header[2] == 0

	// Some programs look for these no further than here.
	if err := c.putColors(); err != nil {
		return err
	}
	if err := c.putQuantization(); err != nil {
		return err
	}

	return c.put(marker, header)
}

func (c *jpegCleaner) putQuantization() error {
	tables := [][]byte{}
	for number := range c.quantize {
		if bytes.IndexByte(c.quantized, byte(number)) >= 0 { //nolint:gosec // one of four
			tables = append(tables, c.quantize[number].use())
		}
	}

	return c.putTables(jpegDQT, tables)
}

// putCodes writes the tables a scan with header is unpacked with, and leaves no
// others named in header.
func (c *jpegCleaner) putCodes(header []byte) error {
	parts, begins, ends := header[1:len(header)-3], header[len(header)-3], header[len(header)-2]
	again := header[len(header)-1]>>4 != 0
	first, others := true, true
	switch c.frame & 3 {
	case 2: // progressive: some of the coefficients at a time
		// More of the first one is single bits, without codes.
		first, others = begins == 0 && !again, ends != 0
	case 3: // lossless: there are no others
		others = false
	}

	marker, from := byte(jpegDHT), &c.huffman
	if c.frame >= jpegSOF9 {
		marker, from = jpegDAC, &c.arrange
	}
	needed := [2 * jpegMostParts]bool{}
	for ; len(parts) > 0; parts = parts[2:] {
		one, other := int(parts[1]>>4), int(parts[1]&0x0F)
		if one >= jpegMostParts || other >= jpegMostParts {
			return ErrNotFollowed
		}
		needed[one] = needed[one] || first
		needed[jpegMostParts+other] = needed[jpegMostParts+other] || others

		// A table it has no use for isn't there, and some programs look for
		// each that is named. They have a first one of their own.
		if !first {
			parts[1] &= 0x0F
		}
		if !others {
			parts[1] &= 0xF0
		}
	}

	tables := [][]byte{}
	for number := range jpegMostParts {
		for _, at := range []int{number, jpegMostParts + number} {
			if needed[at] {
				tables = append(tables, from[at].use())
			}
		}
	}

	return c.putTables(marker, tables)
}

// putTables writes tables, some of which may be nothing, as one segment.
func (c *jpegCleaner) putTables(marker byte, tables [][]byte) error {
	for _, table := range tables {
		if table != nil {
			return c.put(marker, tables...)
		}
	}

	return nil
}

// put writes one segment.
func (c *jpegCleaner) put(marker byte, parts ...[]byte) error {
	n := 2
	for _, part := range parts {
		n += len(part)
	}

	return c.out.put(append([][]byte{{0xFF, marker, byte(n >> 8), byte(n)}}, parts...)...)
}

// marker reads as far as the next marker, past what doesn't belong there, as
// the programs do that show the picture.
func (c *jpegCleaner) marker() (byte, error) {
	for {
		b, err := c.in.byte()
		if err != nil {
			return 0, err
		}
		if b != 0xFF {
			continue
		}
		for b == 0xFF {
			if b, err = c.in.byte(); err != nil {
				return 0, err
			}
		}
		if b != 0 {
			return b, nil
		}
	}
}

// scan takes a scan's header, and copies its data up to the marker that ends
// it, which it answers.
func (c *jpegCleaner) scan(header []byte) (byte, error) {
	if c.frame == 0 || len(header) < 6 || header[0] > jpegMostParts || len(header) != 4+2*int(header[0]) {
		return 0, ErrNotFollowed
	}
	if err := c.putAhead(header); err != nil {
		return 0, err
	}
	if err := c.put(jpegSOS, header); err != nil {
		return 0, err
	}
	c.scans++

	for {
		part, err := c.in.buffer.ReadSlice(0xFF)
		if errors.Is(err, bufio.ErrBufferFull) {
			err = nil
		}
		data, marked := bytes.CutSuffix(part, []byte{0xFF})
		if err := c.out.put(data); err != nil {
			return 0, err
		}
		if err != nil {
			return 0, c.in.ended(err)
		}
		if !marked {
			continue
		}

		b := byte(0xFF)
		for b == 0xFF {
			if b, err = c.in.byte(); err != nil {
				return 0, err
			}
		}
		switch {
		case b == 0, b >= jpegRST0 && b <= jpegRST7:
		case b < jpegSOF0:
			// Broken data, and not the scan's end: there can be more of the
			// picture behind it.
			return 0, ErrNotFollowed
		default:
			return b, nil
		}
		if err := c.out.put([]byte{0xFF, b}); err != nil {
			return 0, err
		}
	}
}

// putAhead writes what the scan with header has to have before it, and puts header
// right.
func (c *jpegCleaner) putAhead(header []byte) error {
	if c.scans == 0 {
		// The last place for them, if they weren't whole before the frame.
		if err := c.putColors(); err != nil {
			return err
		}
		c.profile = jpegProfileParts{done: true}
	}
	if err := c.putQuantization(); err != nil {
		return err
	}
	if err := c.putCodes(header); err != nil {
		return err
	}

	return c.putTables(jpegDRI, [][]byte{c.restart.use()})
}

// jfif keeps the pixel density, and no thumbnail.
func (c *jpegCleaner) jfif(segment []byte) error {
	if c.density || len(segment) < 14 || !bytes.HasPrefix(segment, jpegJFIF) {
		return nil
	}
	c.density = true

	return c.put(jpegAPP0, segment[:12], []byte{0, 0})
}

func (c *jpegCleaner) exif(segment []byte) error {
	if c.turned || c.scans > 0 || len(segment) < len(jpegExif) || !bytes.HasPrefix(segment, jpegExif[:5]) {
		return nil
	}
	c.turned = true

	orientation := orientationOf(segment[len(jpegExif):])
	if orientation == upright {
		return nil
	}

	return c.put(jpegAPP1, jpegExif, orientationOnly(orientation))
}

// colors keeps how the colors are stored, by Adobe's note, which can't be told
// otherwise, and not what wrote them.
func (c *jpegCleaner) colors(segment []byte) {
	if c.scans == 0 && len(segment) >= 12 && bytes.HasPrefix(segment, jpegAdobe) {
		c.adobe.hold(append([]byte("Adobe\x00\x64\x00\x00\x00\x00"), segment[11]))
	}
}

// putColors writes Adobe's note, and the color profile once it is whole.
func (c *jpegCleaner) putColors() error {
	if err := c.putTables(jpegAPPE, [][]byte{c.adobe.use()}); err != nil {
		return err
	}

	whole := c.profile.whole()
	if whole == nil {
		return nil
	}
	c.profile = jpegProfileParts{done: true}

	spaces := map[int][]string{1: {"GRAY", "RGB "}, 3: {"RGB "}, 4: {"CMYK"}}[len(c.quantized)]
	profile := cleanProfile(whole, spaces...)
	count := (len(profile) + jpegProfilePart - 1) / jpegProfilePart
	if count > 0xFF {
		return nil
	}
	for i := range count {
		part := profile[i*jpegProfilePart:]
		part = part[:min(len(part), jpegProfilePart)]
		if err := c.put(jpegAPP2, jpegProfile, []byte{byte(i + 1), byte(count)}, part); err != nil {
			return err
		}
	}

	return nil
}

// jpegProfileParts is a color profile as it comes, in up to 255 segments.
type jpegProfileParts struct {
	count int
	parts map[byte][]byte
	bytes int
	done  bool // written, or no profile that can be
}

func (p *jpegProfileParts) take(segment []byte) {
	rest, found := bytes.CutPrefix(segment, jpegProfile)
	if !found || p.done || len(rest) < 2 || p.count != 0 && len(p.parts) == p.count {
		// Of two profiles, programs take the first that is whole.
		return
	}
	number, count, part := rest[0], int(rest[1]), rest[2:]

	_, twice := p.parts[number]
	p.bytes += len(part)
	if number == 0 || int(number) > count || p.count != 0 && p.count != count || twice || p.bytes > maxProfile {
		*p = jpegProfileParts{done: true}
		return
	}
	if p.parts == nil {
		p.count, p.parts = count, map[byte][]byte{}
	}
	p.parts[number] = bytes.Clone(part)
}

// whole is the profile, or nothing while a part of it is missing.
func (p *jpegProfileParts) whole() []byte {
	if len(p.parts) == 0 || len(p.parts) != p.count {
		return nil
	}

	profile := make([]byte, 0, p.bytes)
	for i := range p.count {
		profile = append(profile, p.parts[byte(i+1)]...)
	}

	return profile
}
