package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/vvilla-01/matty-plugin/server/picfetch"
)

// The copies of pictures from other sites, as they lie on the disk:
//
//	<FileSettings.Directory>/ceo.villa.matty/kept-pictures/<32 hex>.pic
//
// The rules are media_disk.go's, and so are some of the functions: a name that
// is only ever a hash, one file with its header inside, a write put aside and
// renamed into place, and nothing opened that is not a regular file. Two
// things differ. A picture here may be large, so it goes from the site to the
// disk and from the disk to whoever asks in pieces, and is never whole in
// memory; its header is therefore a block of one size, written once the rest
// is known. And the address is never written down, only its hash and the
// site's name: an address can hold a token that opens the picture.

const (
	keptPicturesDir = "kept-pictures"

	// The first bytes name the layout. Another layout is another name.
	keptPictureMagic = "VNKEPT1\n"

	// keptPictureHead is how much of the file is its header, padded out.
	keptPictureHead = 4096

	// maxKeptPictures is how many are kept, whatever room there is.
	maxKeptPictures = 20000

	// keptPictureProbation is how long ago a new copy counts as looked at,
	// until somebody looks at it for whom it was not fetched.
	keptPictureProbation = 7 * 24 * time.Hour
)

var errKeptPictureTorn = errors.New("not a whole copy as this plugin keeps one")

// keptPictureHeader is what is known of a copy.
type keptPictureHeader struct {
	Key      string       `json:"key"`               // the address, hashed (picfetch.Address.Key)
	Site     string       `json:"site"`              // the site's name, for the list of sites left alone
	Via      []string     `json:"via,omitempty"`     // and those it was sent on to
	Reached  []netip.Addr `json:"reached,omitempty"` // the addresses they were at, for the networks on it
	Type     string       `json:"type"`
	At       int64        `json:"at"`    // fetched, or said to hold still, unix ms
	Until    int64        `json:"until"` // believed until, unix ms
	Bytes    int64        `json:"bytes"`
	Sum      string       `json:"sha256"`
	ETag     string       `json:"etag,omitempty"`
	Modified string       `json:"modified,omitempty"`

	// Was is what the site sent, when what is here is that made smaller
	// (keep_pictures_smaller.go). The ETag and the date are the site's for it.
	Was *keptPictureWas `json:"was,omitempty"`
}

// keptRules is what may be kept, by the settings.
type keptRules struct {
	except  picfetch.Except // the places left alone
	smaller bool            // whether a GIF may be here as what this server made of it
}

func (r keptRules) allow(header *keptPictureHeader) bool {
	return !header.from(r.except) && (header.Was == nil || r.smaller)
}

// from is whether the picture came from, or by way of, somewhere in places.
func (h *keptPictureHeader) from(places picfetch.Except) bool {
	return places.Sites.Has(h.Site) || slices.ContainsFunc(h.Via, places.Sites.Has) ||
		slices.ContainsFunc(h.Reached, places.At)
}

// fresh is whether the copy is served without asking its site again.
func (h *keptPictureHeader) fresh(now time.Time) bool {
	return fetchedBy(time.UnixMilli(h.At), now) && now.UnixMilli() < h.Until
}

// usable is whether the copy may be served at all.
func (h *keptPictureHeader) usable(now time.Time) bool {
	return fetchedBy(time.UnixMilli(h.At), now) && now.Sub(time.UnixMilli(h.Until)) < keptPictureStale
}

// etag names the copy by what is in it.
func (h *keptPictureHeader) etag() string {
	return `"` + h.Sum[:32] + `"`
}

// wasETag is what named it before it was made smaller, or "".
func (h *keptPictureHeader) wasETag() string {
	if h.Was == nil {
		return ""
	}

	return `"` + h.Was.Sum[:32] + `"`
}

// was is whether picture is what the site sent of this copy before it was made
// smaller.
func (h *keptPictureHeader) was(picture picfetch.Picture) bool {
	return h != nil && h.Was != nil && !picture.Same && picture.Bytes == h.Was.Bytes &&
		hex.EncodeToString(picture.Sum[:]) == h.Was.Sum
}

func keptPictureName(key string) string {
	return key[:32] + mediaDiskExt
}

func encodeKeptHeader(header keptPictureHeader) ([]byte, error) {
	encoded, err := json.Marshal(header)
	if err == nil && len(keptPictureMagic)+len(encoded) > keptPictureHead {
		// Only what its site calls the picture can be this long, and that is
		// a convenience: without it, the whole picture is asked for again.
		header.ETag, header.Modified = "", ""
		encoded, err = json.Marshal(header)
	}
	if err != nil {
		return nil, err
	}
	if len(keptPictureMagic)+len(encoded) > keptPictureHead {
		return nil, errKeptPictureTorn
	}

	block := bytes.Repeat([]byte{' '}, keptPictureHead)
	copy(block, keptPictureMagic)
	copy(block[len(keptPictureMagic):], encoded)

	return block, nil
}

// decodeKeptHeader reads a header as if a stranger wrote it: name and size are
// the file's.
func decodeKeptHeader(block []byte, name string, size int64) (*keptPictureHeader, error) {
	encoded, found := bytes.CutPrefix(block, []byte(keptPictureMagic))
	if !found || len(block) != keptPictureHead {
		return nil, errKeptPictureTorn
	}

	header := &keptPictureHeader{}
	if err := json.Unmarshal(encoded, header); err != nil {
		return nil, errKeptPictureTorn
	}

	sums := []string{header.Key, header.Sum}
	if header.Was != nil {
		sums = append(sums, header.Was.Sum)
	}
	for _, sum := range sums {
		if raw, err := hex.DecodeString(sum); err != nil || len(raw) != 32 {
			return nil, errKeptPictureTorn
		}
	}
	if keptPictureName(header.Key) != name || header.Bytes <= 0 || header.Bytes > maxKeptPictureBytes ||
		size != keptPictureHead+header.Bytes || header.At <= 0 || header.Until < header.At {
		return nil, errKeptPictureTorn
	}

	// However long another node's clock or an older version meant it to hold.
	header.Until = min(header.Until, header.At+keptPictureLongest.Milliseconds())

	return header, nil
}

// openKeptPicture is a copy opened for reading, at the picture's first byte,
// or nil. The file is the caller's to close. One that is no whole copy of this
// address is removed.
func openKeptPicture(dir, key string) (*os.File, *keptPictureHeader) {
	name := keptPictureName(key)
	path := filepath.Join(dir, name)

	// Looked at first and compared once open: never a link or a pipe, and
	// never a file swapped in between.
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() {
		return nil, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, nil
	}
	info, err := file.Stat()
	if err != nil || !os.SameFile(before, info) {
		_ = file.Close()
		return nil, nil
	}

	header, err := readKeptHeader(file, name, info.Size())
	if err == nil && header.Key != key {
		err = errKeptPictureTorn
	}
	if err != nil {
		_ = file.Close()
		if errors.Is(err, errKeptPictureTorn) {
			removeIfSame(path, info)
		}

		return nil, nil
	}

	return file, header
}

// readKeptHeader reads the header and the picture's first bytes, which have to
// be of the kind the header says, and leaves file at the picture.
func readKeptHeader(file *os.File, name string, size int64) (*keptPictureHeader, error) {
	block := make([]byte, keptPictureHead)
	if _, err := io.ReadFull(file, block); err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
			return nil, errKeptPictureTorn
		}

		return nil, err
	}

	header, err := decodeKeptHeader(block, name, size)
	if err != nil {
		return nil, err
	}

	head := make([]byte, 512)
	n, err := file.ReadAt(head, keptPictureHead)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if kind, ok := picfetch.TypeOf(head[:n]); !ok || kind != header.Type {
		return nil, errKeptPictureTorn
	}

	return header, nil
}

// markKeptPictureUsed moves the time least-recently-used goes by, once an hour
// at most. A copy starts keptPictureProbation behind, so that what one person
// has the server fetch, however much, doesn't take the place of what others
// look at.
func markKeptPictureUsed(file *os.File, now time.Time) {
	if info, err := file.Stat(); err == nil && now.Sub(info.ModTime()) >= mediaDiskTouchEvery {
		_ = os.Chtimes(file.Name(), now, now)
	}
}

// dropKeptPicture removes the copy of one address.
func dropKeptPicture(dir, key string) {
	path := filepath.Join(dir, keptPictureName(key))
	if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
		_ = os.Remove(path)
	}
}

// tidyKeptPictures removes the copies that are past use, broken, or from a
// place that is now left alone, or no longer allowed for another reason, and
// what stands past the limits, least recently used first. It answers how much is left. A copy that nobody looks at is not
// asked about again, and so is past use in its time.
func tidyKeptPictures(dir string, now time.Time, rules keptRules, maxBytes int64, maxEntries int) (left int, bytes int64, err error) {
	pictures, err := scanPictures(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, err
	}

	kept := pictures[:0]
	for _, picture := range pictures {
		path := filepath.Join(dir, picture.name)

		stays := true
		header, err := keptHeaderAt(path, picture.name)
		switch {
		case errors.Is(err, errKeptPictureTorn):
			stays = false
		case err != nil:
			// Gone meanwhile, or not to be read just now.
		default:
			stays = header.usable(now) && rules.allow(header)
		}

		if !stays && removedOrGone(path) {
			continue
		}
		kept = append(kept, picture)
		bytes += picture.size
	}

	slices.SortFunc(kept, func(a, b diskPicture) int { return a.used.Compare(b.used) })
	left = len(kept)
	for _, picture := range kept {
		if left <= maxEntries && bytes <= maxBytes {
			break
		}
		if removedOrGone(filepath.Join(dir, picture.name)) {
			left--
			bytes -= picture.size
		}
	}

	return left, bytes, nil
}

func removedOrGone(path string) bool {
	err := os.Remove(path)

	return err == nil || errors.Is(err, fs.ErrNotExist)
}

// keptHeaderAt is one file's header. Only a name scanPictures gave, so a
// regular file when it looked.
func keptHeaderAt(path, name string) (*keptPictureHeader, error) {
	before, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, errKeptPictureTorn
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(before, info) {
		return nil, fs.ErrNotExist
	}

	return readKeptHeader(file, name, info.Size())
}

// clearKeptPictures removes every copy and every write that was left behind,
// for the setting going off. The directory goes too once it is empty.
func clearKeptPictures(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}

	var first error
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) && first == nil {
			first = err
		}
	}
	_ = os.Remove(dir)

	return first
}
