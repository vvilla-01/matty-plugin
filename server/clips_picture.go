package main

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/draw"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// Clip pictures without black: the bars round an ultrawide or a 4:3 game
// cropped away, and a picture that is all black treated as none.
//
// The bars are looked for here rather than in the browser that takes the
// picture, because they can be part of the video itself (an ultrawide game
// captured on a 16:9 canvas), and because the pictures of clips already
// published have them too. Every client covers a 16:9 box with the picture,
// so what is left between the bars is cropped to 16:9 from the middle.
//
// A picture goes through this once: a new one as it is uploaded, and one from
// before this existed at the next sweep (fitClipPictures). A clip left with no
// picture is given one from its own video by the server (clips_frame.go), or by
// its clipper's browser, or an admin's, where that is first (handleClipPicture).

const (
	// A pixel is black up to this luma: true black, and the noise a video
	// and a small picture leave on it.
	pictureBlackLuma = 24

	// How many pixels in a thousand of a bar's line, or of a black picture,
	// may be brighter than that.
	pictureBlackStray = 5

	// The least of a side a bar must cover to be one, and the least of the
	// side that must be left between two, both in hundredths. 32:9 in 16:9
	// leaves half.
	pictureBarMin  = 2
	pictureKeepMin = 40

	// How far the two bars may differ, in hundredths of the side. Bars are
	// centred; a night sky over a lit street is not.
	pictureBarSkew = 2

	// The most scans a JPEG is decoded with. Browsers and phones make
	// pictures of one scan, and a progressive picture, which comes sharp in
	// steps, has about ten.
	maxPictureScans = 64

	// How many pictures are decoded at one moment, whoever sent them.
	pictureDecodes = 2
)

// pictureSlots is the places for decoding a picture. A picture that finds none
// free waits its turn.
var pictureSlots = make(chan struct{}, pictureDecodes)

// tooManyScans reports whether a JPEG has more than maxPictureScans.
//
// It counts the marker that starts a scan, wherever it is in the file. Every
// scan starts with one, and compressed pixels never look like one. One that is
// part of something else, a small preview inside the picture say, is counted
// too, which the room above an ordinary picture is for.
func tooManyScans(data []byte) bool {
	return bytes.Count(data, []byte{0xff, 0xda}) > maxPictureScans
}

// fitClipPicture is a clip's picture with its black bars cropped away, the
// same bytes when it has none, and whether it is all black instead. What is
// left of a cropped one is made anew, as a WebP.
func fitClipPicture(data []byte) (fitted []byte, black bool, err error) {
	if _, problem := checkStill(data); problem != "" {
		return nil, false, errors.New(problem)
	}

	pictureSlots <- struct{}{}
	defer func() { <-pictureSlots }()

	picture, err := decodePicture(data)
	if err != nil {
		return nil, false, err
	}

	inside, black := fitPicture(picture)
	if black || inside == picture.Bounds() {
		return data, black, nil
	}

	fitted, err = makePicture(partOf(picture, inside), maxClipThumbBytes)
	if err != nil {
		// As it came, bars and all, rather than none.
		return data, false, nil
	}

	return fitted, false, nil
}

// fitPicture is the part of a picture that is worth showing, between its black
// bars, and whether it is all black instead.
func fitPicture(picture image.Image) (inside image.Rectangle, black bool) {
	luma := lumaOf(picture)
	whole := luma.Bounds()
	if blackWithin(luma, whole) {
		return whole, true
	}

	inside = withinBars(luma)
	if inside == whole {
		return whole, false
	}

	inside = widescreenWithin(inside)
	if inside.Dx() < minStillWidth || inside.Dy() < minStillHeight {
		// Too little between the bars to be worth showing larger.
		return whole, false
	}

	return inside, false
}

// partOf is a part of a picture, without copying it where it can be had so.
func partOf(picture image.Image, part image.Rectangle) image.Image {
	if whole, ok := picture.(interface {
		SubImage(image.Rectangle) image.Image
	}); ok {
		return whole.SubImage(part)
	}

	copied := image.NewRGBA(part)
	draw.Draw(copied, part, picture, part.Min, draw.Src)

	return copied
}

// lumaOf is a picture's brightness alone. A JPEG's own is used as it is.
func lumaOf(picture image.Image) *image.Gray {
	switch p := picture.(type) {
	case *image.Gray:
		return p
	case *image.YCbCr:
		return &image.Gray{Pix: p.Y, Stride: p.YStride, Rect: p.Rect}
	}

	gray := image.NewGray(picture.Bounds())
	draw.Draw(gray, gray.Rect, picture, gray.Rect.Min, draw.Src)

	return gray
}

// blackWithin reports whether r of a picture is black, but for a stray pixel.
func blackWithin(luma *image.Gray, r image.Rectangle) bool {
	allowed := r.Dx() * r.Dy() * pictureBlackStray / 1000
	for y := r.Min.Y; y < r.Max.Y; y++ {
		line := luma.Pix[luma.PixOffset(r.Min.X, y):][:r.Dx()]
		for _, value := range line {
			if value <= pictureBlackLuma {
				continue
			}
			if allowed--; allowed < 0 {
				return false
			}
		}
	}

	return true
}

// withinBars is what is left of a picture between its bars: above and below
// first, and then at the sides of what that leaves.
func withinBars(luma *image.Gray) image.Rectangle {
	r := luma.Bounds()

	top, bottom := barsOf(r.Dy(), func(i int) bool {
		return blackWithin(luma, image.Rect(r.Min.X, r.Min.Y+i, r.Max.X, r.Min.Y+i+1))
	})
	r.Min.Y, r.Max.Y = r.Min.Y+top, r.Max.Y-bottom

	left, right := barsOf(r.Dx(), func(i int) bool {
		return blackWithin(luma, image.Rect(r.Min.X+i, r.Min.Y, r.Min.X+i+1, r.Max.Y))
	})
	r.Min.X, r.Max.X = r.Min.X+left, r.Max.X-right

	return r
}

// barsOf is how many lines to take off each end of a side of the length
// given, where black says whether a line is: both bars, and one line more for
// the edge the scaling blurred into each; or nothing off either end when they
// are not a pair of bars.
func barsOf(length int, black func(int) bool) (int, int) {
	first := 0
	for first < length && black(first) {
		first++
	}
	last := 0
	for last < length-first && black(length-1-last) {
		last++
	}

	skew := first - last
	if skew < 0 {
		skew = -skew
	}
	least := max(1, length*pictureBarMin/100)
	if first < least || last < least || skew > max(2, length*pictureBarSkew/100) ||
		(length-first-last)*100 < length*pictureKeepMin {
		return 0, 0
	}

	return first + 1, last + 1
}

// widescreenWithin is the largest 16:9 in the middle of r.
func widescreenWithin(r image.Rectangle) image.Rectangle {
	width, height := r.Dx(), r.Dy()
	if width*9 > height*16 {
		width = height * 16 / 9
	} else {
		height = width * 9 / 16
	}

	x, y := r.Min.X+(r.Dx()-width)/2, r.Min.Y+(r.Dy()-height)/2

	return image.Rect(x, y, x+width, y+height)
}

// writeClipPicture puts a published clip's picture in place, through a
// temporary file, and answers with how much more room it takes than what was
// there. Callers hold pictureLock.
func writeClipPicture(root, clipID string, data []byte) (int64, error) {
	dir := filepath.Join(root, clipsFilesDir)
	file, temp, err := createClipTemp(dir, clipID, clipThumbExt)
	if err != nil {
		return 0, err
	}
	_, err = file.Write(data)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}

	path, before := filepath.Join(dir, clipID+clipThumbExt), int64(0)
	if err == nil {
		if info, statErr := os.Stat(path); statErr == nil {
			before = info.Size()
		}
		err = os.Rename(temp, path)
	}
	if err != nil {
		_ = os.Remove(temp)
		return 0, err
	}

	return int64(len(data)) - before, nil
}

// fittedPicture is what fitting one published clip's picture came to: the
// version the document held, and the one it is to hold, "" for no picture.
type fittedPicture struct {
	was, now string
}

// fitClipPictures fits the pictures of clips published before pictures were
// fitted at all. Each clip is marked once it has been looked at, so this does
// nothing on every later sweep. A picture that is all black, or whose file has
// gone from beside its video, is taken off its clip, which can then be given
// another; one that cannot be read just now is left for the next sweep.
//
// The file goes first and the document after it. A crash in between leaves a
// fitted picture under its old version, which the next sweep finds nothing to
// crop from and marks.
func (p *Plugin) fitClipPictures(ctx context.Context, root string, doc *clipsDoc, now time.Time) int {
	if doc == nil || root == "" {
		return 0
	}

	s := p.clips()
	s.pictureLock.Lock()
	defer s.pictureLock.Unlock()

	done := map[string]fittedPicture{}
	for i := range doc.Clips {
		entry := &doc.Clips[i]
		if ctx.Err() != nil {
			break
		}
		if entry.Thumb == "" || entry.ThumbFitted || !validClipID(entry.ID) {
			continue
		}

		version, ok := p.fitStoredPicture(root, entry)
		if ok {
			done[entry.ID] = fittedPicture{was: entry.Thumb, now: version}
		}
	}
	if len(done) == 0 {
		return 0
	}

	var dropped map[string]string
	changed := 0
	_, err := p.clipsCAS(now, func(doc *clipsDoc, _ *clipsWrite) (bool, error) {
		dropped, changed = map[string]string{}, 0
		marked := false
		for id, fitted := range done {
			entry := doc.clip(id)
			if entry == nil || entry.Thumb != fitted.was || entry.ThumbFitted {
				continue
			}

			marked = true
			if fitted.now != fitted.was {
				changed++
			}
			entry.Thumb, entry.ThumbFitted = fitted.now, fitted.now != ""
			if fitted.now == "" {
				dropped[id] = entry.ClipperID
			}
		}

		return marked, nil
	})
	if err != nil {
		if !errors.Is(err, errClipsHalted) {
			p.API.LogWarn("Could not note the clip pictures that were fitted", "error", err.Error())
		}

		return 0
	}

	for id, clipperID := range dropped {
		s.removeClipThumb(id, clipperID)
	}

	return changed
}

// fitStoredPicture fits one clip's picture on the disk, and answers with its
// version from now on, "" for none; or false when nothing can be said yet.
func (p *Plugin) fitStoredPicture(root string, entry *clipEntry) (string, bool) {
	dir := filepath.Join(root, clipsFilesDir)

	data, err := readClipThumb(filepath.Join(dir, entry.ID+clipThumbExt))
	if errors.Is(err, fs.ErrNotExist) {
		// Only with the video there: a disk that is not mounted has
		// neither, and says nothing about the picture.
		_, err = os.Stat(filepath.Join(dir, entry.ID+clipVideoExt))
		return "", err == nil
	}
	if err != nil {
		return "", false
	}

	fitted, black, err := fitClipPicture(data)
	switch {
	case err != nil:
		// Not a picture this can read; shown as it always was.
		return entry.Thumb, true
	case black:
		return "", true
	case bytes.Equal(fitted, data):
		return clipThumbVersion(data), true
	}

	grown, err := writeClipPicture(root, entry.ID, fitted)
	if err != nil {
		p.API.LogWarn("Could not keep a fitted clip picture", "clip_id", entry.ID, "error", err.Error())
		return "", false
	}
	p.clips().addUsage(entry.ClipperID, grown)

	return clipThumbVersion(fitted), true
}

// wantsPicture reports whether a clip has no picture and may be given one by
// userID: its clipper, as they gave it one when they published it, or a
// system admin. Never once an admin has taken its picture down.
func (e *clipEntry) wantsPicture(userID string, admin bool) bool {
	return e.Thumb == "" && !e.ThumbRemoved && (admin || e.ClipperID == userID)
}

// readClipPicture reads an uploaded picture and fits it, or answers the
// request itself with why not.
func (p *Plugin) readClipPicture(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	data, err := io.ReadAll(io.LimitReader(r.Body, maxClipThumbBytes+1))
	if err == nil && len(data) > maxClipThumbBytes {
		p.writeClipError(w, http.StatusRequestEntityTooLarge, clipErrBadThumb)
		return nil, false
	}

	black := false
	if err == nil {
		data, black, err = fitClipPicture(data)
	}
	if err != nil || black {
		p.writeClipError(w, http.StatusBadRequest, clipErrBadThumb)
		return nil, false
	}

	return data, true
}

// PUT /api/v1/clips/picture?id=: a picture for a published clip that has
// none, as a browser made it from a frame of the clip's video. For its clipper
// and system admins. A clip that has one by now keeps it, and that is a 200.
func (p *Plugin) handleClipPicture(w http.ResponseWriter, r *http.Request, userID, _ string) {
	clipID := r.URL.Query().Get("id")
	if !validClipID(clipID) {
		p.writeClipError(w, http.StatusBadRequest, clipErrBadRequest)
		return
	}

	s := p.clips()
	now := s.now()
	if !s.writeLimiter.allowAt(userID, now) {
		writeClipTooMany(w, s.writeLimiter, userID, now)
		return
	}

	// Asked before the body is read, and again when the picture is stored.
	may := p.mayPictureClip(userID)
	err := p.askClipPicture(clipID, now, may)
	if errors.Is(err, errClipPictured) {
		writeJSON(w, http.StatusOK, clipOKResponse{OK: true})
		return
	}
	if err != nil {
		refundClipToken(s.writeLimiter, userID, err)
		p.writeClipRefusal(w, err)

		return
	}

	data, ok := p.readClipPicture(w, r)
	if !ok {
		return
	}

	if err := p.giveClipPicture(clipID, userID, data, now, may); err != nil {
		refundClipToken(s.writeLimiter, userID, err)
		p.writeClipRefusal(w, err)

		return
	}

	writeJSON(w, http.StatusOK, clipOKResponse{OK: true})
}

// pictureRule decides whether a clip, nil for one there is not, is to have a
// picture, on the document as stored: nil when it is, and errClipPictured when
// it needs none.
type pictureRule func(*clipsDoc, *clipEntry) error

// mayPictureClip is the rule for a picture from userID's browser.
func (p *Plugin) mayPictureClip(userID string) pictureRule {
	admin := p.isSystemAdmin(userID)

	return func(doc *clipsDoc, entry *clipEntry) error {
		_, blocked := doc.Blocked[userID]
		switch {
		case entry == nil:
			return refuseClip(http.StatusGone, clipErrClipGone)
		case !admin && entry.ClipperID != userID:
			return refuseClip(http.StatusForbidden, clipErrNotAllowed)
		case blocked:
			return refuseClip(http.StatusForbidden, clipErrBlocked)
		case entry.Thumb != "":
			return errClipPictured
		case !entry.wantsPicture(userID, admin):
			return refuseClip(http.StatusForbidden, clipErrNotAllowed)
		}

		return nil
	}
}

// giveClipPicture puts a picture from userID's browser on a clip that has
// none. One that has a picture by now keeps it.
func (p *Plugin) giveClipPicture(clipID, userID string, data []byte, now time.Time, may pictureRule) error {
	err := p.placeClipPicture(clipID, data, now, may)
	if errors.Is(err, errClipPictured) {
		return nil
	}
	if err != nil {
		return err
	}

	p.API.LogInfo("A clip was given a picture", "user_id", userID, "clip_id", clipID, "bytes", len(data))

	return nil
}

// askClipPicture is what placeClipPicture would say to a picture for a clip
// just now, without one. The document is read afresh, because another node may
// have published the clip a moment ago.
func (p *Plugin) askClipPicture(clipID string, now time.Time, may pictureRule) error {
	if p.clips().writableRoot() == "" {
		return refuseClip(http.StatusServiceUnavailable, clipErrStorageUnavailable)
	}

	doc, err := p.readClipsFresh(now)
	if err != nil {
		return err
	}
	nowMS := now.UnixMilli()
	kept := clipClockOf(doc, p.getConfiguration().clipRetentionDays(), nowMS)

	return may(doc, doc.liveClip(clipID, kept, nowMS))
}

// placeClipPicture writes a picture for a published clip and names it in the
// document. may decides whether the clip is to have it, before the file is
// written and again in the write; its errClipPictured is answered with as it
// is.
func (p *Plugin) placeClipPicture(clipID string, data []byte, now time.Time, may pictureRule) error {
	s := p.clips()

	root := s.writableRoot()
	if root == "" {
		return refuseClip(http.StatusServiceUnavailable, clipErrStorageUnavailable)
	}

	s.pictureLock.Lock()
	defer s.pictureLock.Unlock()

	doc, err := p.readClipsFresh(now)
	if err != nil {
		return err
	}
	nowMS := now.UnixMilli()
	kept := clipClockOf(doc, p.getConfiguration().clipRetentionDays(), nowMS)
	entry := doc.liveClip(clipID, kept, nowMS)
	if err := may(doc, entry); err != nil {
		return err
	}
	clipperID := entry.ClipperID

	grown, err := writeClipPicture(root, clipID, data)
	if err != nil {
		p.API.LogWarn("Could not keep a clip picture", "clip_id", clipID, "error", err.Error())
		return errStore
	}
	s.addUsage(clipperID, grown)

	_, err = p.clipsCAS(now, func(doc *clipsDoc, write *clipsWrite) (bool, error) {
		entry := doc.liveClip(clipID, write.kept, write.now)
		if err := may(doc, entry); err != nil {
			return false, err
		}
		entry.Thumb, entry.ThumbFitted, entry.ThumbTried = clipThumbVersion(data), true, 0

		return true, nil
	})
	if errors.Is(err, errClipPictured) {
		// Another node gave it one in between, in the same file.
		return err
	}
	if err != nil {
		s.removeClipThumb(clipID, clipperID)
	}

	return err
}

// errClipPictured is a clip that already has a picture: nothing to do.
var errClipPictured = errors.New("the clip has a picture")
