package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"golang.org/x/image/webp"
)

// The previews of WebP photos in messages, put right.
//
// Mattermost makes two JPEGs of every picture that is uploaded, a preview and
// a thumbnail, and its website and its own apps show those in a conversation.
// It reads a WebP with the Go project's library and takes the pixels as they
// come, which for a lossy WebP is the fault fullRange describes: black comes
// out as a dark grey and the whole photo washed out. The file itself is right,
// and so is what opens at full size.
//
// So when a message with such a photo is posted, or edited to have one, and
// before anybody else sees it, the two JPEGs are made again here, from the
// photo, the size Mattermost made them, and put in their places. A WebP that
// is lossless comes out right as it is, and nothing but a still WebP is looked
// at. The snapshot says whether this server does it (pictures.photos), and
// Matty sends its photos as WebP only then, as JPEG otherwise. The tiny blurred
// picture Mattermost shows while a preview loads is in its database, and stays
// pale.
//
// The files are Mattermost's own, in its own directory, and only the local
// file system can be written to from here (dataroot.go). What is written there
// is only ever a JPEG in the place of a JPEG that Mattermost made, for a file
// that belongs to whoever is posting and is in no message yet.

const (
	// As good as Mattermost makes its own.
	photoPreviewQuality = 90

	// A photo of more than this stays as it is. Mattermost takes none of more
	// than 33 million pixels, unless an admin has raised that.
	maxPhotoPixels = 40_000_000
	maxPhotoBytes  = 64 << 20

	// Most files a message can have, in Mattermost.
	maxPhotosPerPost = 10

	// How many are worked on at once, how many may be waiting on the whole
	// server, and how long a message waits for its own. One that takes longer
	// is finished all the same, a moment after the message.
	photoPreviewWorkers = 2
	maxPhotosWaiting    = 40
	photoPatience       = 6 * time.Second
)

// photosTaken is what the snapshot says photos in messages may be, beside what
// they always could.
var photosTaken = []string{pictureWebP}

var errPhotoLeftAlone = errors.New("the photo is left as it is")

// photoPreviews is what the previews need: whether this server can put them
// right at all, worked out once at the start, how long a message waits, and the
// places in the queue.
type photoPreviews struct {
	able     bool
	patience time.Duration
	waiting  chan struct{}
	working  chan struct{}
}

func newPhotoPreviews(able bool) *photoPreviews {
	return &photoPreviews{
		able:     able,
		patience: photoPatience,
		waiting:  make(chan struct{}, maxPhotosWaiting),
		working:  make(chan struct{}, photoPreviewWorkers),
	}
}

// startPhotoPreviews works out whether Mattermost's files can be reached.
func (p *Plugin) startPhotoPreviews() {
	_, err := p.resolveDataRoot()
	p.photoPreviews.Store(newPhotoPreviews(err == nil))
}

// photosWord is the snapshot's word about photos in messages: nothing where
// their previews would stay pale.
func (p *Plugin) photosWord() []string {
	if previews := p.photoPreviews.Load(); previews == nil || !previews.able {
		return nil
	}

	return photosTaken
}

// rightPhotoPreviews puts the previews of the WebP photos right that author is
// putting in a message now. It runs for every message on the server, so it is
// a length check for one without files, and it never keeps one from being
// posted: whatever goes wrong leaves Mattermost's own previews.
func (p *Plugin) rightPhotoPreviews(author string, files []string) {
	previews := p.photoPreviews.Load()
	if previews == nil || !previews.able || len(files) == 0 {
		return
	}

	var photos []*model.FileInfo
	for _, id := range files[:min(len(files), maxPhotosPerPost)] {
		if info, appErr := p.API.GetFileInfo(id); appErr == nil && photoToRight(info, author) {
			photos = append(photos, info)
		}
	}
	if len(photos) == 0 {
		return
	}

	root, err := p.resolveDataRoot()
	if err != nil {
		return
	}
	directory := filepath.Dir(root)

	done := make(chan struct{}, len(photos))
	started := 0
	for _, photo := range photos {
		select {
		case previews.waiting <- struct{}{}:
		default:
			// The whole server is busy with others.
			continue
		}

		started++
		p.goSafely("the previews of a photo", func() {
			defer func() {
				<-previews.waiting
				done <- struct{}{}
			}()

			previews.working <- struct{}{}
			defer func() { <-previews.working }()

			if err := rightPhotoPreview(directory, photo); err != nil && !errors.Is(err, errPhotoLeftAlone) {
				p.API.LogWarn("The previews of a WebP photo could not be put right, so they look pale", "file_id", photo.Id, "error", err.Error())
			}
		})
	}

	patience := time.NewTimer(previews.patience)
	defer patience.Stop()
	for ; started > 0; started-- {
		select {
		case <-done:
		case <-patience.C:
			return
		}
	}
}

// addedFiles is the files an edit puts in a message.
func addedFiles(newPost, oldPost *model.Post) []string {
	var added []string
	for _, id := range newPost.FileIds {
		if !slices.Contains(oldPost.FileIds, id) {
			added = append(added, id)
		}
	}

	return added
}

// photoToRight reports whether a file is a WebP Mattermost has made previews
// of, uploaded by whoever is posting it now, and in no message so far.
func photoToRight(info *model.FileInfo, author string) bool {
	return info != nil && info.MimeType == pictureWebP && info.CreatorId == author && info.PostId == "" && info.DeleteAt == 0 &&
		info.Path != "" && info.PreviewPath != "" && info.ThumbnailPath != "" && info.Size > 0 && info.Size <= maxPhotoBytes
}

// rightPhotoPreview makes the preview and the thumbnail of one photo again.
func rightPhotoPreview(directory string, info *model.FileInfo) error {
	// Nothing outside the directory is opened, whatever a path or a link says.
	files, err := os.OpenRoot(directory)
	if err != nil {
		return err
	}
	defer files.Close()

	data, err := readPhoto(files, filepath.FromSlash(info.Path), maxPhotoBytes)
	if err != nil {
		return err
	}
	photo, err := decodePhoto(data)
	if err != nil {
		return err
	}

	// The thumbnail is made of the preview, which is much the smaller.
	preview, err := replaceJPEG(files, filepath.FromSlash(info.PreviewPath), photo)
	if err != nil {
		return err
	}
	_, err = replaceJPEG(files, filepath.FromSlash(info.ThumbnailPath), preview)

	return err
}

func readPhoto(files *os.Root, name string, limit int64) ([]byte, error) {
	file, err := files.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errPhotoLeftAlone
	}

	return io.ReadAll(io.LimitReader(file, limit))
}

// decodePhoto is the pixels of a lossy WebP as the library has them, in
// video's range, or errPhotoLeftAlone for one that needs nothing done, or that
// would not come out as Mattermost had it: one with see-through parts, and one
// that may say which way up it goes, which Mattermost follows and Matty's own
// photos never say. All of that is known before anything is decoded, which is
// what takes the time.
func decodePhoto(data []byte) (photo *image.YCbCr, err error) {
	defer func() {
		if fault := recover(); fault != nil {
			photo, err = nil, fmt.Errorf("the photo could not be read: %v", fault)
		}
	}()

	if pictureTypeOf(data) != pictureWebP || webpAnimated(data) || webpHasEXIF(data) || !webpPlainLossy(data) {
		return nil, errPhotoLeftAlone
	}
	shape, err := webp.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if shape.Width*shape.Height > maxPhotoPixels {
		return nil, errPhotoLeftAlone
	}

	picture, err := webp.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	photo, lossy := picture.(*image.YCbCr)
	if !lossy || photo.SubsampleRatio != image.YCbCrSubsampleRatio420 || photo.Rect.Min != (image.Point{}) {
		return nil, errPhotoLeftAlone
	}

	return photo, nil
}

// webpHasEXIF reports whether an extended WebP says it carries a camera's
// notes: the fourth bit of its flags (RFC 9649, 2.7).
func webpHasEXIF(data []byte) bool {
	return len(data) > 20 && bytes.Equal(data[12:16], []byte("VP8X")) && data[20]&0x08 != 0
}

// webpPlainLossy reports whether the picture in a still WebP is a lossy one
// with no see-through parts, by the names of the chunks up to it (RFC 9649,
// 2.3). The library's DecodeConfig takes a lossless picture that has a colour
// profile for a lossy one.
func webpPlainLossy(data []byte) bool {
	for at := 12; len(data)-at >= 8; {
		switch string(data[at : at+4]) {
		case "VP8 ":
			return true
		case "VP8L", "ALPH":
			return false
		}

		// A chunk of an odd length is followed by a byte of nothing.
		length := int64(binary.LittleEndian.Uint32(data[at+4 : at+8]))
		length += length % 2
		if length > int64(len(data)-at-8) {
			return false
		}
		at += 8 + int(length)
	}

	return false
}

// replaceJPEG puts a photo in the place of a JPEG Mattermost made of it, the
// size that one is and with its colours right, and answers with the photo at
// that size, its colours as they came. Whoever opens the file meanwhile gets
// the one or the other, whole.
func replaceJPEG(files *os.Root, name string, photo *image.YCbCr) (*image.YCbCr, error) {
	old, err := files.Open(name)
	if err != nil {
		return nil, err
	}
	shape, err := jpeg.DecodeConfig(old)
	info, statErr := old.Stat()
	old.Close()
	if err != nil {
		return nil, err
	}
	if statErr != nil {
		return nil, statErr
	}
	if !info.Mode().IsRegular() || !sameProportions(photo.Rect.Size(), image.Pt(shape.Width, shape.Height)) {
		return nil, errPhotoLeftAlone
	}

	made := scaledDown(photo, shape.Width, shape.Height)
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, stretched(made), &jpeg.Options{Quality: photoPreviewQuality}); err != nil {
		return nil, err
	}

	aside := name + ".matty"
	if err := files.WriteFile(aside, encoded.Bytes(), info.Mode().Perm()); err != nil {
		_ = files.Remove(aside)
		return nil, err
	}
	if err := files.Rename(aside, name); err != nil {
		_ = files.Remove(aside)
		return nil, err
	}

	return made, nil
}

// sameProportions reports whether a picture could have been made into a
// smaller one of that size, give or take the pixel that rounding costs.
func sameProportions(from, to image.Point) bool {
	if to.X < 1 || to.Y < 1 || to.X > from.X || to.Y > from.Y {
		return false
	}
	scale := math.Max(float64(to.X)/float64(from.X), float64(to.Y)/float64(from.Y))

	return math.Abs(float64(from.X)*scale-float64(to.X)) <= 1.5 && math.Abs(float64(from.Y)*scale-float64(to.Y)) <= 1.5
}

// scaledDown is a photo made smaller, each of its three planes by itself. The
// Go project's own does the same by way of red, green and blue, in ten times as
// long, and somebody is waiting to see their message go.
func scaledDown(from *image.YCbCr, width, height int) *image.YCbCr {
	size := from.Rect.Size()
	if size.X == width && size.Y == height {
		return from
	}

	to := image.NewYCbCr(image.Rect(0, 0, width, height), image.YCbCrSubsampleRatio420)
	half := func(n int) int { return (n + 1) / 2 }
	across, down := float64(size.X)/float64(width), float64(size.Y)/float64(height)

	columns, rows := weigh(size.X, width, across), weigh(size.Y, height, down)
	scalePlane(to.Y, to.YStride, from.Y, from.YStride, columns, rows)
	columns, rows = weigh(half(size.X), half(width), across), weigh(half(size.Y), half(height), down)
	scalePlane(to.Cb, to.CStride, from.Cb, from.CStride, columns, rows)
	scalePlane(to.Cr, to.CStride, from.Cr, from.CStride, columns, rows)

	return to
}

// weighed is which values one of a smaller picture is made of, from the first
// one on, and how much each counts, of weighedWhole altogether.
type weighed struct {
	first   int
	weights []int32
}

const weighedWhole = 1 << 14

// weigh works those out for a row or a column, a step being how many values
// there are to each new one: the Catmull-Rom curve, as wide as the step.
func weigh(from, to int, step float64) []weighed {
	curve := func(t float64) float64 {
		switch t = math.Abs(t); {
		case t < 1:
			return (1.5*t-2.5)*t*t + 1
		case t < 2:
			return ((-0.5*t+2.5)*t-4)*t + 2
		}

		return 0
	}
	wide := math.Max(step, 1)

	all := make([]weighed, to)
	for i := range all {
		middle := (float64(i)+0.5)*step - 0.5
		first := min(max(int(math.Ceil(middle-2*wide)), 0), from-1)
		last := max(min(int(math.Floor(middle+2*wide)), from-1), first)

		sum := 0.0
		for at := first; at <= last; at++ {
			sum += curve((float64(at) - middle) / wide)
		}
		weights, left := make([]int32, last-first+1), int32(weighedWhole)
		for at := range weights {
			weights[at] = int32(math.Round(curve((float64(first+at)-middle)/wide) / sum * weighedWhole))
			left -= weights[at]
		}
		// What rounding left over, where it shows least.
		weights[min(max(int(math.Round(middle))-first, 0), len(weights)-1)] += left
		all[i] = weighed{first: first, weights: weights}
	}

	return all
}

// scalePlane makes one plane smaller, across and then down.
func scalePlane(to []uint8, toStride int, from []uint8, fromStride int, columns, rows []weighed) {
	round := func(sum int32) uint8 {
		return uint8(min(max((sum+weighedWhole/2)/weighedWhole, 0), 255))
	}

	width, tall := len(columns), rows[len(rows)-1].first+len(rows[len(rows)-1].weights)
	narrow := make([]uint8, width*tall)
	for y := range tall {
		line, made := from[y*fromStride:], narrow[y*width:(y+1)*width]
		for x, column := range columns {
			sum, values := int32(0), line[column.first:column.first+len(column.weights)]
			for i, weight := range column.weights {
				sum += weight * int32(values[i])
			}
			made[x] = round(sum)
		}
	}

	sums := make([]int32, width)
	for y, row := range rows {
		clear(sums)
		for i, weight := range row.weights {
			for x, value := range narrow[(row.first+i)*width : (row.first+i+1)*width] {
				sums[x] += weight * int32(value)
			}
		}
		made := to[y*toStride : y*toStride+width]
		for x, sum := range sums {
			made[x] = round(sum)
		}
	}
}
