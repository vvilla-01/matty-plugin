// Package picclean copies a picture without what else is in its file: where and
// when it was taken and with what, its thumbnail, comments, the words an editor
// left, the video of a motion photo, the name of somebody's monitor in a color
// profile, and whatever stands behind the picture's end.
//
// What draws the picture is copied as it is. Nothing is decoded and nothing is
// drawn again, so it looks exactly as it did, and a picture made to break a
// decoder finds none here: a file is walked block by block, by the lengths it
// says, and what is not known to draw is left out. It goes from one end to the
// other once, in pieces, so that what is left out is never written anywhere and
// a large picture is never whole in memory.
//
// The rules are those Matty for Android has for the pictures people send
// (its data/media: JpegCleaner, PngCleaner, GifCleaner and WebpCleaner), and
// stricter with color profiles, a GIF's plain text and an animated WebP's
// frames. It is not a search for what somebody hid in the picture itself: in its
// colors, or in the packed data that draws it.
package picclean

import (
	"bufio"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"hash"
	"io"
)

// ErrNotFollowed is a file that breaks its format's rules where they have to be
// followed to tell the picture from the rest.
var ErrNotFollowed = errors.New("the picture's file could not be followed")

// errEnded is the end of the file where there should be more of it.
var errEnded = errors.New("the picture's file ends early")

const (
	// pieceBytes is how much of a picture is held at one time.
	pieceBytes = 32 << 10

	// maxExif is the largest EXIF block that is looked through for which way up
	// the picture is.
	maxExif = 256 << 10
)

// File is where a cleaned picture goes. Some of what a WebP says of itself comes
// before what it says it of, such as a length, and is put right once that is
// known: at counts from where the picture begins. So is how often a GIF plays.
type File interface {
	io.Writer
	io.WriterAt
}

// Cleaned is what was written.
type Cleaned struct {
	Bytes int64

	// Sum names what is in it: the same for the same picture. It is the SHA-256
	// of everything in the order it was written, and so not that of the file
	// where something was put right.
	Sum [sha256.Size]byte
}

// Clean copies the picture in from, which is of kind, to into. It reads no
// further than the picture's end. An error of from's or into's is answered as it
// is, and what was written before any error is no picture.
//
// A JPEG, a PNG or a GIF that breaks off within the picture stays one that does:
// programs show as much of it as there is.
func Clean(into File, from io.Reader, kind string) (Cleaned, error) {
	watched := &watchedReader{from: from}
	in := &source{from: watched, buffer: bufio.NewReaderSize(watched, pieceBytes)}
	sum := sha256.New()
	out := &sink{into: into, buffer: bufio.NewWriterSize(io.MultiWriter(into, sum), pieceBytes), sum: sum}

	var err error
	switch kind {
	case "image/jpeg":
		err = cleanJPEG(in, out)
	case "image/png":
		err = cleanPNG(in, out)
	case "image/gif":
		err = cleanGIF(in, out)
	case "image/webp":
		err = cleanWebP(in, out)
	default:
		err = ErrNotFollowed
	}
	if errors.Is(err, errEnded) {
		err = ErrNotFollowed
	}
	if err == nil {
		err = out.buffer.Flush()
	}
	if err != nil {
		return Cleaned{}, err
	}

	cleaned := Cleaned{Bytes: out.written}
	sum.Sum(cleaned.Sum[:0])

	return cleaned, nil
}

// watchedReader remembers how from ended: a connection that broke off can say
// so with the same error that a short read has.
type watchedReader struct {
	from io.Reader
	err  error
}

func (w *watchedReader) Read(into []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}
	n, err := w.from.Read(into)
	w.err = err

	return n, err
}

// source is the file being read.
type source struct {
	from   *watchedReader
	buffer *bufio.Reader
}

// ended is what to say of a read that got less than it asked for.
func (s *source) ended(err error) error {
	if err == nil {
		return nil
	}
	if s.from.err == nil || errors.Is(s.from.err, io.EOF) {
		return errEnded
	}

	return s.from.err
}

func (s *source) byte() (byte, error) {
	b, err := s.buffer.ReadByte()

	return b, s.ended(err)
}

func (s *source) fill(into []byte) error {
	_, err := io.ReadFull(s.buffer, into)

	return s.ended(err)
}

// bytes reads n bytes into memory: the caller holds n to a bound of its own. Room
// is made as they come, not for all that a file says will.
func (s *source) bytes(n int) ([]byte, error) {
	read := make([]byte, min(n, pieceBytes))
	if err := s.fill(read); err != nil {
		return nil, err
	}
	for had := len(read); had < n; had = len(read) {
		more := make([]byte, min(n, 32*had))
		copy(more, read)
		if err := s.fill(more[had:]); err != nil {
			return nil, err
		}
		read = more
	}

	return read, nil
}

func (s *source) skip(n int64) error {
	_, err := io.CopyN(io.Discard, s.buffer, n)

	return s.ended(err)
}

// sink is the file being written.
type sink struct {
	into    File
	buffer  *bufio.Writer // of into and sum
	sum     hash.Hash
	written int64
}

func (s *sink) put(parts ...[]byte) error {
	for _, part := range parts {
		n, err := s.buffer.Write(part)
		s.written += int64(n)
		if err != nil {
			return err
		}
	}

	return nil
}

func (s *sink) putByte(b byte) error {
	s.written++

	return s.buffer.WriteByte(b)
}

// fix writes over what was put at one place.
func (s *sink) fix(at int64, with []byte) error {
	if err := s.buffer.Flush(); err != nil {
		return err
	}
	s.sum.Write(with)
	_, err := s.into.WriteAt(with, at)

	return err
}

// copy puts the next n bytes of in as they are, or as many as there are and
// errEnded.
func (s *sink) copy(in *source, n int64) error {
	for n > 0 {
		if _, err := in.buffer.Peek(1); err != nil {
			return in.ended(err)
		}
		part, _ := in.buffer.Peek(int(min(n, int64(in.buffer.Buffered()))))
		if err := s.put(part); err != nil {
			return err
		}
		_, _ = in.buffer.Discard(len(part)) // it is there
		n -= int64(len(part))
	}

	return nil
}

// upright is the orientation of a picture that is shown as it is stored.
const upright = 1

// orientationOf is which way up the picture is (1 to 8), by the EXIF block tiff,
// without the word "Exif" some formats put before it. Upright when it doesn't
// say, or says it wrong.
func orientationOf(tiff []byte) byte {
	if len(tiff) < 8 {
		return upright
	}
	var order binary.ByteOrder
	switch string(tiff[:4]) {
	case "II*\x00":
		order = binary.LittleEndian
	case "MM\x00*":
		order = binary.BigEndian
	default:
		return upright
	}

	at := int64(order.Uint32(tiff[4:]))
	if at < 8 || at+2 > int64(len(tiff)) {
		return upright
	}
	entries := tiff[at+2:]
	for range order.Uint16(tiff[at:]) {
		if len(entries) < 12 {
			break
		}
		entry := entries[:12]
		entries = entries[12:]
		if order.Uint16(entry) != 0x0112 {
			continue
		}
		// One short number, which stands in the entry itself.
		value := order.Uint16(entry[8:])
		if order.Uint16(entry[2:]) != 3 || order.Uint32(entry[4:]) != 1 || value < 1 || value > 8 {
			return upright
		}

		return byte(value)
	}

	return upright
}

// orientationOnly is an EXIF block that says which way up the picture is, and
// nothing else. A camera stores what its sensor saw and notes the turn there:
// without the note, the photo lies on its side.
func orientationOnly(orientation byte) []byte {
	return []byte{
		'M', 'M', 0, 42, 0, 0, 0, 8, // the largest byte first, one directory at 8
		0, 1, // of one entry
		0x01, 0x12, 0, 3, 0, 0, 0, 1, 0, orientation, 0, 0,
		0, 0, 0, 0, // and no other
	}
}
