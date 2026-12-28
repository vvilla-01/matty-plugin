package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"
	"time"

	"github.com/Eyevinn/hi264/pkg/decoder"
	"github.com/Eyevinn/hi264/pkg/frame"
	"github.com/Eyevinn/mp4ff/avc"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/mp4/codecs"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/pmp4"
)

// Pictures for clips that have none, made here from the clip's own video.
//
// A browser takes a clip's picture as it is published, and when it cannot (no
// H.264, a slow connection, a page closed too soon) the clip had none until
// somebody who may give it one opened Clips. The server does it itself now,
// within a minute or so, for new clips and old ones alike.
//
// It decodes keyframes only, which is all a picture needs and a small part of
// a decoder. The decoder is Go, with no C in it, so the worst a broken video
// can do is panic, and that is caught here.

const (
	// The largest frame decoded, in the 16 × 16 blocks H.264 codes it in:
	// 4096 × 2304. One this large takes about 175 MB until it is a picture,
	// 4K about 155 MB and 1080p about 40 MB. See frameMemory.
	maxFrameBlocks = 256 * 144

	// The largest keyframe read into memory.
	maxKeyframeBytes = 16 << 20

	// What the browser sends, too (webapp/src/clipPicture.ts).
	framePictureWidth  = 640
	framePictureHeight = 360

	// A frame at least this bright on average is taken as it comes; a darker
	// one only if none of the others is brighter.
	frameBrightEnough = 24

	// Which way of making pictures this is. One that manages videos this
	// one cannot is to be the next number, and tries those clips again.
	clipFrameMaker = 1

	// How many clips are given a picture in one pass, so that a server with
	// hundreds without one does not decode them all at once.
	clipPicturesPerPass = 10
)

// frameMemory is held while a frame is decoded and made into a picture, one at
// a time, and counts the blocks of those decoded since the memory they took was
// last given back. It is given back here, rather than when Go would next
// collect it, as soon as one more frame would come to more than the largest one
// allowed takes by itself. That much, and the keyframe as it is in the file, is
// the most that making pictures ever holds.
var frameMemory struct {
	sync.Mutex
	blocks int
}

// giveBackFrameMemory collects what decoding frames has left behind. Callers
// hold frameMemory.
func giveBackFrameMemory() {
	if frameMemory.blocks > 0 {
		debug.FreeOSMemory()
		frameMemory.blocks = 0
	}
}

// errNoClipFrame is a video no picture can be had from, now or later.
var errNoClipFrame = errors.New("no frame of the clip can be used")

// fillClipPictures gives a picture to clips that have none, a few at a time.
// A clip whose video has no usable frame is marked and left alone from then
// on, though a browser may still give it one; one whose file cannot be read
// just now, or is not on this node, is tried again on a later pass.
//
// The mark goes on before the video is decoded and comes off again if nothing
// was found out about it, so a video is tried once unless it could not be read
// or its picture could not be stored. A mark the store does not let go of then
// is taken off before anything else in a later pass.
func (p *Plugin) fillClipPictures(ctx context.Context, now time.Time) int {
	s := p.clips()
	root := s.writableRoot()
	if halted, _ := s.halt.state(); halted || root == "" {
		return 0
	}
	if !p.unmarkPictures(now) {
		// The store takes no pictures either just now.
		return 0
	}

	doc, err := p.clipsDocument(now)
	if err != nil {
		return 0
	}

	defer func() {
		frameMemory.Lock()
		defer frameMemory.Unlock()
		giveBackFrameMemory()
	}()

	nowMS := now.UnixMilli()
	kept := clipClockOf(doc, p.getConfiguration().clipRetentionDays(), nowMS)
	tried, given := 0, 0
	for i := range doc.Clips {
		entry := &doc.Clips[i]
		if ctx.Err() != nil || tried >= clipPicturesPerPass {
			break
		}
		if !entry.lacksPicture() || doc.liveClip(entry.ID, kept, nowMS) == nil {
			continue
		}

		path := filepath.Join(root, clipsFilesDir, entry.ID+clipVideoExt)
		if _, err := os.Stat(path); err != nil {
			continue
		}
		tried++
		if !p.markPictureTried(entry.ID, now) {
			continue
		}

		data, err := pictureFromClip(ctx, path, entry.LeadMs, entry.DurationMs)
		if errors.Is(err, errNoClipFrame) {
			p.API.LogInfo("A clip has no frame its picture could be made from", "clip_id", entry.ID, "reason", err.Error())

			continue
		}
		if err != nil {
			p.unmarkPictures(now, entry.ID)
			if ctx.Err() == nil {
				p.API.LogWarn("Could not read a clip to make its picture", "clip_id", entry.ID, "error", err.Error())
			}

			continue
		}

		err = p.placeClipPicture(entry.ID, data, now, func(_ *clipsDoc, entry *clipEntry) error {
			switch {
			case entry == nil:
				return refuseClip(http.StatusGone, clipErrClipGone)
			case entry.Thumb != "" || entry.ThumbRemoved:
				return errClipPictured
			}

			return nil
		})
		switch {
		case err == nil:
			given++
		case !errors.Is(err, errClipPictured):
			p.unmarkPictures(now, entry.ID)
			p.API.LogWarn("Could not give a clip the picture made from its video", "clip_id", entry.ID, "error", err.Error())
		}
	}

	if given > 0 {
		p.API.LogInfo("Clips were given pictures from their own videos", "clips", given)
	}

	return given
}

// lacksPicture reports whether the server is to make a clip's picture: it has
// none, no admin took it down, and it has not been tried yet.
func (e *clipEntry) lacksPicture() bool {
	return e.Thumb == "" && !e.ThumbRemoved && e.ThumbTried < clipFrameMaker && validClipID(e.ID)
}

// markPictureTried marks a clip whose video is about to be tried for a
// picture. It reports whether it did: a clip that has a picture by now, or that
// another node is trying, is left as it is.
func (p *Plugin) markPictureTried(clipID string, now time.Time) bool {
	done := false
	err := p.notePicturesTried(now, func(doc *clipsDoc) bool {
		entry := doc.clip(clipID)
		if done = entry != nil && entry.lacksPicture(); done {
			entry.ThumbTried = clipFrameMaker
		}

		return done
	})
	if err != nil {
		// A write that ends in an error may have been made all the same.
		p.clips().untried[clipID] = true

		return false
	}

	return done
}

// unmarkPictures takes that mark off again, from the clips given and from
// those it could not be taken off before. It reports whether none is left.
func (p *Plugin) unmarkPictures(now time.Time, clipIDs ...string) bool {
	untried := p.clips().untried
	for _, clipID := range clipIDs {
		untried[clipID] = true
	}
	if len(untried) == 0 {
		return true
	}

	err := p.notePicturesTried(now, func(doc *clipsDoc) bool {
		changed := false
		for clipID := range untried {
			if entry := doc.clip(clipID); entry != nil && entry.Thumb == "" && entry.ThumbTried == clipFrameMaker {
				entry.ThumbTried = 0
				changed = true
			}
		}

		return changed
	})
	if err != nil {
		return false
	}
	clear(untried)

	return true
}

// notePicturesTried is the write for both. change says whether it changed any
// clip.
func (p *Plugin) notePicturesTried(now time.Time, change func(*clipsDoc) bool) error {
	_, err := p.clipsCAS(now, func(doc *clipsDoc, write *clipsWrite) (bool, error) {
		write.unseen = true

		return change(doc), nil
	})
	if err != nil && !errors.Is(err, errClipsHalted) {
		p.API.LogWarn("Could not note whether a clip's video was tried for a picture", "error", err.Error())
	}

	return err
}

// pictureFromClip makes a clip's picture from the keyframes of its file: the
// first bright enough of those nearest the times the browser would try, or the
// brightest. errNoClipFrame when none will ever do; any other error is the
// file's reading.
func pictureFromClip(ctx context.Context, path string, leadMs, durationMs int64) ([]byte, error) {
	best, err := frameFromClip(ctx, path, leadMs, durationMs)
	if err != nil {
		return nil, err
	}

	made, err := makePicture(best, maxClipThumbBytes)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errNoClipFrame, err)
	}

	return made, nil
}

// frameFromClip is the frame pictureFromClip makes its picture of, without the
// bars around it.
func frameFromClip(ctx context.Context, path string, leadMs, durationMs int64) (_ image.Image, err error) {
	defer func() {
		if value := recover(); value != nil {
			err = fmt.Errorf("%w: the decoder panicked: %v", errNoClipFrame, value)
		}
	}()

	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	var clip pmp4.Presentation
	if err := clip.Unmarshal(file); err != nil {
		var broken *fs.PathError
		if errors.As(err, &broken) {
			return nil, err
		}

		return nil, fmt.Errorf("%w: %v", errNoClipFrame, err)
	}

	var track *pmp4.Track
	var codec *codecs.H264
	for _, candidate := range clip.Tracks {
		if found, ok := candidate.Codec.(*codecs.H264); ok {
			track, codec = candidate, found
			break
		}
	}
	if track == nil {
		return nil, fmt.Errorf("%w: it has no H.264 video", errNoClipFrame)
	}
	width, height, ok := spsSize(codec.SPS)
	blocks := frameBlocks(codec.SPS)
	if !ok || width <= 0 || height <= 0 || blocks <= 0 || blocks > maxFrameBlocks {
		return nil, fmt.Errorf("%w: a frame of %d × %d", errNoClipFrame, width, height)
	}

	var best image.Image
	brightest := -1
	reason := errors.New("it has no keyframe")
	for _, index := range pictureKeyframes(track, leadMs, durationMs) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		sample := track.Samples[index]
		if sample.PayloadSize > maxKeyframeBytes {
			continue
		}
		payload, err := sample.GetPayload()
		if err != nil {
			return nil, err
		}

		picture, light, err := keyframePicture(codec, payload, blocks, width, height)
		if err != nil {
			reason = err
			continue
		}
		inside, black := fitPicture(picture)
		if black {
			reason = errors.New("its frames are black")
			continue
		}
		if light > brightest {
			best, brightest = partOf(picture, inside), light
		}
		if light >= frameBrightEnough {
			break
		}
	}
	if best == nil {
		return nil, fmt.Errorf("%w: %v", errNoClipFrame, reason)
	}

	return best, nil
}

// pictureKeyframes is which samples to try, in order, each once: for half a
// second into the clip, and a quarter, half and three quarters through it, the
// nearest keyframe that is inside the clip; and last the one the file opens
// on, which may be from just before the clip's own start.
func pictureKeyframes(track *pmp4.Track, leadMs, durationMs int64) []int {
	type keyframe struct {
		index int
		at    int64
	}
	keys, ticks := []keyframe{}, int64(0)
	for i, sample := range track.Samples {
		if !sample.IsNonSyncSample {
			keys = append(keys, keyframe{index: i, at: ticksToMs(ticks, track.TimeScale)})
		}
		ticks += int64(sample.Duration)
	}

	order, seen := []int{}, map[int]bool{}
	add := func(index int) {
		if !seen[index] {
			seen[index] = true
			order = append(order, index)
		}
	}
	for _, into := range []int64{min(500, durationMs/2), durationMs / 4, durationMs / 2, durationMs * 3 / 4} {
		nearest, distance := -1, int64(0)
		for _, key := range keys {
			if key.at < leadMs {
				continue
			}
			away := key.at - (leadMs + into)
			if away < 0 {
				away = -away
			}
			if nearest < 0 || away < distance {
				nearest, distance = key.index, away
			}
		}
		if nearest >= 0 {
			add(nearest)
		}
	}
	if len(keys) > 0 {
		add(keys[0].index)
	}

	return order
}

// frameBlocks is how many blocks each frame of a video is coded in, or 0 when
// its parameter set cannot be read. It is read with the decoder's own parser,
// so the two never disagree.
func frameBlocks(sps []byte) int {
	parsed, err := avc.ParseSPSNALUnit(sps, true)
	if err != nil {
		return 0
	}

	return int((parsed.Width+15)/16) * int((parsed.Height+15)/16)
}

// keyframePicture makes a clip's picture of one keyframe, and says how bright
// it is, within the memory frameMemory allows.
func keyframePicture(codec *codecs.H264, payload []byte, blocks, width, height int) (image.Image, int, error) {
	frameMemory.Lock()
	defer frameMemory.Unlock()

	if frameMemory.blocks+blocks > maxFrameBlocks {
		giveBackFrameMemory()
	}
	frameMemory.blocks += blocks

	decoded, err := decodeKeyframe(codec, payload)
	if err != nil {
		return nil, 0, err
	}

	return framePicture(decoded, width, height)
}

// decodeKeyframe decodes one keyframe, with the parameter sets the file
// carries and none the frame might.
func decodeKeyframe(codec *codecs.H264, payload []byte) (*frame.Frame, error) {
	var units h264.AVCC
	if err := units.Unmarshal(payload); err != nil {
		return nil, err
	}

	nalus := [][]byte{codec.SPS, codec.PPS}
	for _, unit := range units {
		if len(unit) > 0 && h264.NALUType(unit[0]&0x1f) == h264.NALUTypeIDR {
			nalus = append(nalus, unit)
		}
	}
	if len(nalus) == 2 {
		return nil, errors.New("it is no keyframe")
	}

	return decoder.New().DecodeNALUs(nalus)
}

// framePicture is a decoded frame as a clip's picture: its middle, cropped to
// 16:9 and scaled down; and how bright it is on average.
func framePicture(decoded *frame.Frame, width, height int) (image.Image, int, error) {
	width, height = min(width, decoded.Width), min(height, decoded.Height)
	crop := widescreenWithin(image.Rect(0, 0, width, height))
	outWidth, outHeight := min(framePictureWidth, crop.Dx()), min(framePictureHeight, crop.Dy())
	if outWidth < minStillWidth || outHeight < minStillHeight {
		return nil, 0, fmt.Errorf("a frame of %d × %d", width, height)
	}

	convert := frameColours(decoded, height)
	picture := image.NewRGBA(image.Rect(0, 0, outWidth, outHeight))
	total := 0
	for y := range outHeight {
		top, bottom := crop.Min.Y+y*crop.Dy()/outHeight, crop.Min.Y+(y+1)*crop.Dy()/outHeight
		for x := range outWidth {
			left, right := crop.Min.X+x*crop.Dx()/outWidth, crop.Min.X+(x+1)*crop.Dx()/outWidth

			// The average of the pixels this one stands for.
			luma := planeAverage(decoded.Y, decoded.StrideY, left, top, right, bottom)
			cb := planeAverage(decoded.Cb, decoded.StrideC, left/2, top/2, (right+1)/2, (bottom+1)/2)
			cr := planeAverage(decoded.Cr, decoded.StrideC, left/2, top/2, (right+1)/2, (bottom+1)/2)

			pixel := convert(luma, cb, cr)
			picture.SetRGBA(x, y, pixel)
			total += (299*int(pixel.R) + 587*int(pixel.G) + 114*int(pixel.B)) / 1000
		}
	}

	return picture, total / (outWidth * outHeight), nil
}

func planeAverage(plane []uint8, stride, left, top, right, bottom int) int {
	total, count := 0, 0
	for y := top; y < bottom; y++ {
		for _, value := range plane[y*stride+left : y*stride+right] {
			total += int(value)
			count++
		}
	}

	return (total + count/2) / max(1, count)
}

// frameColours is how a frame's samples become red, green and blue: by the
// matrix and range its video names, or, when it names none, BT.709 for HD and
// BT.601 below it, in the limited range, as players take it.
func frameColours(decoded *frame.Frame, height int) func(luma, cb, cr int) color.RGBA {
	kr, kb := 0.2126, 0.0722
	matrix := decoded.MatrixCoefficients
	if !decoded.ColorDescriptionValid {
		matrix = 0
	}
	switch {
	case matrix == 5 || matrix == 6 || (matrix != 1 && matrix != 9 && height < 720):
		kr, kb = 0.299, 0.114
	case matrix == 9:
		kr, kb = 0.2627, 0.0593
	}
	kg := 1 - kr - kb

	black, lumaRange, chromaRange := 16.0, 219.0, 224.0
	if decoded.VideoFullRangeFlag {
		black, lumaRange, chromaRange = 0, 255, 255
	}

	return func(luma, cb, cr int) color.RGBA {
		y := (float64(luma) - black) / lumaRange
		blue, red := (float64(cb)-128)/chromaRange, (float64(cr)-128)/chromaRange
		r := y + 2*(1-kr)*red
		b := y + 2*(1-kb)*blue
		g := (y - kr*r - kb*b) / kg

		return color.RGBA{R: toByte(r), G: toByte(g), B: toByte(b), A: 255}
	}
}

func toByte(value float64) uint8 {
	return uint8(min(255, max(0, value*255+0.5)))
}
