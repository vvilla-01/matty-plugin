package picclean

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
)

// A JPEG is segments, each with its length, and the packed data of its scans,
// which ends at the next marker (ITU T.81, annex B). Kept are the tables, the
// frame and the scans, each only when it is exactly as long as what it holds; and,
// written anew, the pixel density, Adobe's note of how colors are stored, the
// color profile and which way up the picture is. Everything else goes: EXIF,
// XMP, IPTC, comments, thumbnails, the picture's origin and signatures, and all
// that comes behind the end, such as the video of a motion photo.

const (
	jpegSOF0 = 0xC0
	jpegDHT  = 0xC4
	jpegJPG  = 0xC8
	jpegDAC  = 0xCC
	jpegRST0 = 0xD0
	jpegRST7 = 0xD7
	jpegSOI  = 0xD8
	jpegEOI  = 0xD9
	jpegSOS  = 0xDA
	jpegDQT  = 0xDB
	jpegDNL  = 0xDC
	jpegDRI  = 0xDD
	jpegDHP  = 0xDE
	jpegEXP  = 0xDF
	jpegAPP0 = 0xE0
	jpegAPP1 = 0xE1
	jpegAPP2 = 0xE2
	jpegAPPE = 0xEE
	jpegAPPF = 0xEF
	jpegCOM  = 0xFE
	jpegTEM  = 0x01

	// jpegProfilePart is how much of a color profile one segment takes.
	jpegProfilePart = 0xFFFF - 2 - 14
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

	density, turned, frame bool
	scans                  int
	profile                jpegProfileParts
	segment                [0xFFFF]byte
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
		err = c.adobe(segment)
	case marker > jpegAPP2 && marker <= jpegAPPF, marker == jpegCOM:
	case marker == jpegDHT && n == 0, marker == jpegDQT && n == 0:
		// Some programs write these.
	case marker == jpegSOS:
		return c.scan(segment)
	case marker >= jpegSOF0 && marker <= jpegEXP && marker != jpegJPG:
		if !jpegFits(marker, segment) {
			return 0, ErrNotFollowed
		}
		switch marker {
		case jpegDHT, jpegDAC, jpegDQT, jpegDNL, jpegDRI, jpegDHP, jpegEXP:
		default:
			// Some programs look for the profile no further than here.
			c.frame = true
			err = c.putProfile()
		}
		if err == nil {
			err = c.put(marker, segment)
		}
	default:
		err = ErrNotFollowed
	}
	if err != nil {
		return 0, err
	}

	return c.marker()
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
	if !c.frame || !jpegFits(jpegSOS, header) {
		return 0, ErrNotFollowed
	}
	if c.scans == 0 {
		// The last place for it, if it was not whole before the frame.
		if err := c.putProfile(); err != nil {
			return 0, err
		}
	}
	if err := c.put(jpegSOS, header); err != nil {
		return 0, err
	}
	c.scans++
	c.profile = jpegProfileParts{done: true}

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
		if b != 0 && (b < jpegRST0 || b > jpegRST7) {
			return b, nil
		}
		if err := c.out.put([]byte{0xFF, b}); err != nil {
			return 0, err
		}
	}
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

// adobe keeps how the colors are stored, which can't be told otherwise, and not
// what wrote them.
func (c *jpegCleaner) adobe(segment []byte) error {
	if len(segment) < 12 || !bytes.HasPrefix(segment, jpegAdobe) {
		return nil
	}

	return c.put(jpegAPPE, jpegAdobe, []byte{0, 100, 0, 0, 0, 0, segment[11]})
}

// putProfile writes the color profile, once it is whole, and only once.
func (c *jpegCleaner) putProfile() error {
	whole := c.profile.whole()
	if whole == nil {
		return nil
	}
	c.profile = jpegProfileParts{done: true}

	profile := cleanProfile(whole)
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
	if !found || p.done || len(rest) < 2 {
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

// jpegFits is whether a table, a frame or a scan's header is as long as what it
// says it holds, so that nothing else can travel in it.
func jpegFits(marker byte, segment []byte) bool {
	if len(segment) == 0 {
		return marker == jpegDAC
	}

	switch marker {
	case jpegDQT:
		for len(segment) > 0 {
			wide := segment[0] >> 4
			size := 1 + 64*(1+int(wide))
			if wide > 1 || size > len(segment) {
				return false
			}
			segment = segment[size:]
		}

		return true
	case jpegDHT:
		for len(segment) > 0 {
			size := 17
			if size > len(segment) {
				return false
			}
			for _, codes := range segment[1:17] {
				size += int(codes)
			}
			if size > len(segment) {
				return false
			}
			segment = segment[size:]
		}

		return true
	case jpegDAC:
		return len(segment)%2 == 0
	case jpegDRI, jpegDNL:
		return len(segment) == 2
	case jpegEXP:
		return len(segment) == 1
	case jpegSOS:
		return segment[0] >= 1 && segment[0] <= 4 && len(segment) == 4+2*int(segment[0])
	default: // a frame, or the first of several
		return len(segment) >= 9 && len(segment) == 6+3*int(segment[5])
	}
}
