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
	"strings"
	"time"

	"github.com/vvilla-01/matty-plugin/server/picfetch"
)

// The copies of pictures from other sites, as they lie on the disk:
//
//	<FileSettings.Directory>/ceo.villa.matty/kept-pictures/<32 hex>.pic
//
// The rules are media_disk.go's, and so are some of the functions: a name of one
// form, one file with its header inside, a write put aside and renamed into place,
// and nothing opened that is not a regular file. Two things differ. A picture
// here may be large, so it goes from the site to the disk and from the disk to
// whoever asks in pieces, and is never whole in memory; its header is therefore a
// block of one size, written once the rest is known. And neither the name nor the
// file says where the picture is from, but to this server: the name is made with
// a secret, and the header sealed with it (keep_pictures_names.go). The address is
// not even in there, only its hash and the site's name, as it can hold a token
// that opens the picture.

const (
	keptPicturesDir = "kept-pictures"

	// The first bytes name the layout, and what was done to the picture before it
	// was kept. Another of either is another name, and what has none of today's is
	// removed and fetched again: with 1, pictures were kept as their sites sent
	// them, and their headers could be read.
	keptPictureMagic = "VNKEPT2\n"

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
	Uses     []string     `json:"uses"`              // and how a message names it (picfetch.Address.Uses)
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

// uses is Uses, read.
func (h *keptPictureHeader) uses() []picfetch.Use {
	uses := []picfetch.Use{}
	for _, text := range h.Uses {
		if use, ok := picfetch.ParseUse(text); ok {
			uses = append(uses, use)
		}
	}

	return uses
}

// etag names the copy by what is in it.
func (h *keptPictureHeader) etag() string {
	return `"` + h.Sum[:32] + `"`
}

// encodeKeptHeader is header as it stands at the beginning of its file.
func encodeKeptHeader(names *keptNames, header keptPictureHeader) ([]byte, error) {
	room := keptPictureHead - len(keptPictureMagic) - names.sealedMore()

	encoded, err := json.Marshal(header)
	if err == nil && len(encoded) > room {
		// Only what its site calls the picture can be this long, and that is
		// a convenience: without it, the whole picture is asked for again.
		header.ETag, header.Modified = "", ""
		encoded, err = json.Marshal(header)
	}
	if err != nil {
		return nil, err
	}
	if len(encoded) > room {
		return nil, errKeptPictureTorn
	}

	// Of one length, whatever it says.
	padded := bytes.Repeat([]byte{' '}, room)
	copy(padded, encoded)

	return append([]byte(keptPictureMagic), names.seal(padded, names.file(header.Key))...), nil
}

// decodeKeptHeader reads a header as if a stranger wrote it: name and size are
// the file's.
func decodeKeptHeader(names *keptNames, block []byte, name string, size int64) (*keptPictureHeader, error) {
	sealed, found := bytes.CutPrefix(block, []byte(keptPictureMagic))
	if !found || len(block) != keptPictureHead {
		return nil, errKeptPictureTorn
	}
	encoded, err := names.open(sealed, name)
	if err != nil {
		return nil, errKeptPictureTorn
	}

	header := &keptPictureHeader{}
	if err := json.Unmarshal(encoded, header); err != nil {
		return nil, errKeptPictureTorn
	}

	for _, sum := range []string{header.Key, header.Sum} {
		if raw, err := hex.DecodeString(sum); err != nil || len(raw) != 32 {
			return nil, errKeptPictureTorn
		}
	}
	if names.file(header.Key) != name || len(header.uses()) == 0 || header.Bytes <= 0 || header.Bytes > maxKeptPictureBytes ||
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
func openKeptPicture(at keptPlace, key string) (*os.File, *keptPictureHeader) {
	name := at.names.file(key)
	path := filepath.Join(at.dir, name)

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

	header, err := readKeptHeader(at.names, file, name, info.Size())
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
func readKeptHeader(names *keptNames, file *os.File, name string, size int64) (*keptPictureHeader, error) {
	block := make([]byte, keptPictureHead)
	if _, err := io.ReadFull(file, block); err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
			return nil, errKeptPictureTorn
		}

		return nil, err
	}

	header, err := decodeKeptHeader(names, block, name, size)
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
func dropKeptPicture(at keptPlace, key string) {
	path := filepath.Join(at.dir, at.names.file(key))
	if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
		_ = os.Remove(path)
	}
}

// tidyKeptPictures removes the copies that are past use, broken, or from a
// place that is now left alone, and what stands past the limits, least recently
// used first. It answers how much is left. A copy that nobody looks at is not
// asked about again, and so is past use in its time.
func tidyKeptPictures(at keptPlace, now time.Time, except picfetch.Except, maxBytes int64, maxEntries int) (left int, bytes int64, err error) {
	pictures, err := scanPictures(at.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, err
	}

	kept := pictures[:0]
	for _, picture := range pictures {
		path := filepath.Join(at.dir, picture.name)

		stays := true
		header, err := keptHeaderAt(at.names, path, picture.name)
		switch {
		case errors.Is(err, errKeptPictureTorn):
			stays = false
		case err != nil:
			// Gone meanwhile, or not to be read just now.
		default:
			stays = header.usable(now) && !header.from(except)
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
		if removedOrGone(filepath.Join(at.dir, picture.name)) {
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
func keptHeaderAt(names *keptNames, path, name string) (*keptPictureHeader, error) {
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

	return readKeptHeader(names, file, name, info.Size())
}

// clearKeptPictures removes every copy and every write that was left behind,
// for the setting going off. The directory goes too once it is empty. It can be a
// link to one of the admin's own, where every hour comes past here: what isn't
// called what the plugin calls its files is left alone.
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
		ours := mediaDiskNamePattern.MatchString(entry.Name()) || strings.HasPrefix(entry.Name(), clipTempPrefix)
		if !entry.Type().IsRegular() || !ours {
			continue
		}
		if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) && first == nil {
			first = err
		}
	}
	if itself, err := os.Lstat(dir); err == nil && itself.IsDir() {
		// Not a link that leads to another disk: that is the admin's.
		_ = os.Remove(dir)
	}

	return first
}
