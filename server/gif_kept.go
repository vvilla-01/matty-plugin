package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/vvilla-01/matty-plugin/server/giphy"
)

// What the GIF picker keeps for a while (KeepGifs), so that the next person who
// looks for the same doesn't wait for GIPHY, and so that a key with a limit goes
// further: it counts searches and not previews.
//
//   - Pages of results, in this process's memory and nowhere else, because they
//     say what was searched for. Never by whom. GIPHY is asked for a whole block
//     of 50 where a picker wants ten, and once where several people want the same
//     block at the same time. A page that has gone stale still stands in when
//     GIPHY refuses for the key's limit, or can't be reached.
//   - Previews, on the disk:
//
//	<FileSettings.Directory>/ceo.villa.matty/gif-previews/<32 hex>.pic
//
// One file to a GIF and size, named by a hash of the two, and in it a checksum
// and the picture. It is fetched at an address made of nothing but the GIF's id
// and size (giphy.Address.Plain), so nobody can have it hold anything else than
// GIPHY has under that name. Its modification time is when it was last looked at.
// When the space is full, the ones that were looked at longest ago make room.
//
// Several nodes may share the directory: a file is written under another name and
// renamed, and one that is gone is fetched again. Where Mattermost's files are not
// on this server's own disk, no preview is kept, only pages.
//
// Switched off, or with the GIF picker no longer going through this server, all
// of it is deleted.

const (
	gifPreviewsDir = "gif-previews"

	keepGifsDefaultMB = 100
	keepGifsMinMB     = 10
	keepGifsMaxMB     = 5000

	// gifTrendingFresh and gifSearchFresh are how long a page is handed out
	// without asking GIPHY again, and gifPageKept how long it is there at all.
	gifTrendingFresh = time.Hour
	gifSearchFresh   = 6 * time.Hour
	gifPageKept      = 24 * time.Hour

	// A page takes about 10 KB, packed.
	gifPagesKept      = 1000
	gifPagesKeptBytes = 8 << 20

	// gifBlocksAPage is how many blocks one page is put together from at most: it
	// begins in one and can end in the next, or in the one after where GIPHY had
	// nothing to show in between.
	gifBlocksAPage = 3

	// gifPreviewUnseen is how long a preview that nobody looks at is kept, and
	// gifPreviewSeenEvery how often, at most, that somebody did is noted.
	gifPreviewUnseen    = 7 * 24 * time.Hour
	gifPreviewSeenEvery = 10 * time.Minute

	gifTidyEvery = time.Hour
	gifLookAgain = 10 * time.Minute

	// A directory full to the brim is not gone through again for every new
	// preview: a tenth of the space is cleared at a time.
	gifClearedPart = 10
)

const (
	gifNoDiskLog  = "The GIF picker's previews can't be kept on this server's disk, so they are fetched from GIPHY each time"
	gifUnkeptLog  = "A preview of the GIF picker could not be kept"
	gifUntidyLog  = "The GIF picker's previews could not all be removed"
	gifNotLocal   = "Mattermost's File Storage System is not Local file system"
	gifNoSettings = "Mattermost's file storage settings could not be read"
)

// keptGifPage is GIPHY's answer to one block, packed, and when it came.
type keptGifPage struct {
	packed []byte
	at     time.Time
}

func packGifPage(page giphy.Page) ([]byte, error) {
	var packed bytes.Buffer
	zip := gzip.NewWriter(&packed)
	if err := json.NewEncoder(zip).Encode(page); err != nil {
		return nil, err
	}
	if err := zip.Close(); err != nil {
		return nil, err
	}

	return packed.Bytes(), nil
}

func (k keptGifPage) page() (page giphy.Page, err error) {
	zip, err := gzip.NewReader(bytes.NewReader(k.packed))
	if err != nil {
		return giphy.Page{}, err
	}
	defer zip.Close()

	return page, json.NewDecoder(zip).Decode(&page)
}

// gifPages is the pages kept, while on, under the key and rating of the settings.
type gifPages struct {
	lock    sync.Mutex
	on      bool
	rules   string
	kept    *memoryCache[keptGifPage]
	flights flightGroup
}

func newGifPages() *gifPages {
	return &gifPages{kept: newMemoryCache(gifPagesKept, gifPagesKeptBytes, func(page keptGifPage) int { return len(page.packed) })}
}

func (g *gifPages) keeping() bool {
	g.lock.Lock()
	defer g.lock.Unlock()

	return g.on
}

// set switches them on or off. What there is goes when that changes, or the rules,
// and changed is whether either did.
func (g *gifPages) set(on bool, rules string) (changed bool) {
	g.lock.Lock()
	defer g.lock.Unlock()

	if on == g.on && rules == g.rules {
		return false
	}
	g.on, g.rules = on, rules
	g.kept.clear()

	return true
}

func (g *gifPages) put(key string, page keptGifPage) {
	g.lock.Lock()
	defer g.lock.Unlock()

	if g.on {
		g.kept.put(key, page, gifPageKept)
	}
}

// gifPage is the page query asks for, out of the blocks that are kept while they
// are, and otherwise as GIPHY has it now.
func (p *Plugin) gifPage(ctx context.Context, query giphy.Query) (giphy.Page, error) {
	g := p.gifs()
	if !g.pages.keeping() {
		return g.source.Page(ctx, query)
	}

	asked, block := query, query.Block()
	whole, err := p.gifBlock(ctx, block)
	if err != nil {
		return giphy.Page{}, err
	}
	page, more := whole.Part(block, asked)

	for blocks := 1; more; {
		// GIPHY's library takes a page without a GIF for the end of the list.
		wants := false
		if asked, wants = query.Rest(page.Pagination.Count, slices.ContainsFunc(page.Data, giphy.GIF.Usable)); !wants {
			break
		}
		if next := asked.Block(); next.Direct() != block.Direct() {
			if blocks++; blocks > gifBlocksAPage {
				break
			}
			// Without it, what there is so far is a page too, if a short one.
			block = next
			if whole, err = p.gifBlock(ctx, block); err != nil {
				break
			}
		}
		var part giphy.Page
		part, more = whole.Part(block, asked)
		page = page.Joined(part)
	}

	return page, nil
}

// gifBlock is a whole block, kept or asked for now. GIPHY is asked to the end even
// when whoever wanted it has left, for the next one: the key was charged for it.
// Until then this doesn't return, so that they keep their place (gifSearchesPending).
func (p *Plugin) gifBlock(ctx context.Context, block giphy.Query) (giphy.Page, error) {
	g := p.gifs()
	key := block.Direct()

	kept, found := g.pages.kept.get(key)
	fresh := gifSearchFresh
	if block.Trending {
		fresh = gifTrendingFresh
	}
	if found && g.now().Sub(kept.at) < fresh {
		return kept.page()
	}

	ctx = context.WithoutCancel(ctx)
	answer, err := g.pages.flights.doDetached(ctx, p.API, "asking GIPHY for a page", key, func() (any, error) {
		page, err := g.source.Page(ctx, block)
		if err != nil {
			return nil, err
		}
		if packed, err := packGifPage(page); err == nil {
			g.pages.put(key, keptGifPage{packed: packed, at: g.now()})
		}

		return page, nil
	})
	if err == nil {
		return answer.(giphy.Page), nil
	}
	if found && (errors.Is(err, giphy.ErrLimited) || errors.Is(err, giphy.ErrUnavailable)) {
		return kept.page()
	}

	return giphy.Page{}, err
}

// gifShelf is where this node keeps previews.
type gifShelf struct {
	lock sync.Mutex

	// path is the directory, blank before activation and where there is none to
	// be had. most is how many bytes it may take, none while nothing is kept.
	path string
	most int64

	// ready is the directory made and shown to take a write, and lookAt when
	// that is tried again after it didn't. bytes is what is in it, once counted.
	ready   bool
	lookAt  time.Time
	counted bool
	bytes   int64

	// writes is one file put in place, or one tidy, at a time.
	writes sync.Mutex

	job       clipsJob
	pending   sync.WaitGroup
	freeSpace func(path string) (free, total uint64, ok bool)
	every     func(interval time.Duration, run func()) clipsJob
}

func gifPreviewFile(name string) string {
	sum := sha256.Sum256([]byte("villanet-gif-preview\x00" + name))

	return hex.EncodeToString(sum[:16]) + mediaDiskExt
}

// gifPreviewSum stands in front of the picture in its file: a write that a power
// cut broke off is told by it.
func gifPreviewSum(name string, body []byte) []byte {
	sum := sha256.New()
	_, _ = io.WriteString(sum, name+"\x00")
	_, _ = sum.Write(body)

	return sum.Sum(nil)
}

func (s *gifShelf) place() (path string, most int64) {
	s.lock.Lock()
	defer s.lock.Unlock()

	return s.path, s.most
}

// keeping is whether previews are kept.
func (s *gifShelf) keeping() bool {
	path, most := s.place()

	return path != "" && most > 0
}

// take is the preview called name, where it is kept and room says there is room
// for its size.
func (s *gifShelf) take(name string, now time.Time, room func(size int) bool) (body []byte, kind string) {
	path, most := s.place()
	if path == "" || most <= 0 {
		return nil, ""
	}
	path = filepath.Join(path, gifPreviewFile(name))

	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= sha256.Size || info.Size() > giphy.MaxPicture+sha256.Size {
		return nil, ""
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, ""
	}
	defer file.Close()

	size := int(info.Size()) - sha256.Size
	if !room(size) {
		return nil, ""
	}
	whole := make([]byte, info.Size())
	if _, err := io.ReadFull(file, whole); err != nil {
		return nil, ""
	}
	body = whole[sha256.Size:]
	kind = http.DetectContentType(body)
	if !bytes.Equal(whole[:sha256.Size], gifPreviewSum(name, body)) || kind != "image/gif" && kind != "image/webp" {
		return nil, ""
	}
	if now.Sub(info.ModTime()) >= gifPreviewSeenEvery {
		_ = os.Chtimes(path, now, now)
	}

	return body, kind
}

// put keeps the preview called name, unless one alone would take an eighth of the
// space, or the disk is about to be full.
func (s *gifShelf) put(name string, body []byte, now time.Time) error {
	path, most := s.place()
	size := int64(len(body)) + sha256.Size
	if path == "" || size > most/8 {
		return nil
	}

	s.writes.Lock()
	defer s.writes.Unlock()

	if ready, err := s.prepare(now); !ready {
		return err
	}
	if free, total, known := s.freeSpace(path); known && free < clipFreeFloor(total)+uint64(size) { //nolint:gosec // never negative
		return nil
	}

	temp, from, err := createClipTemp(path, "gif", ".tmp")
	if err != nil {
		return s.lost(err, now)
	}
	defer os.Remove(from)
	_, err = temp.Write(append(gifPreviewSum(name, body), body...))
	if closed := temp.Close(); err == nil {
		err = closed
	}
	if err != nil {
		return s.lost(err, now)
	}
	if err := os.Chtimes(from, now, now); err != nil {
		return err
	}

	// Switched off, or given less space, since it was asked for.
	s.lock.Lock()
	most = s.most
	fits := s.counted && s.bytes+size <= most
	s.lock.Unlock()
	if most <= 0 {
		return nil
	}
	if !fits {
		if err := s.clearUp(path, most, size, now); err != nil {
			return err
		}
	}
	target := filepath.Join(path, gifPreviewFile(name))
	if info, err := os.Lstat(target); err == nil {
		size -= info.Size()
	}
	if err := os.Rename(from, target); err != nil {
		return err
	}

	s.lock.Lock()
	defer s.lock.Unlock()
	s.bytes += size

	return nil
}

// prepare makes the directory the first time, under writes.
func (s *gifShelf) prepare(now time.Time) (bool, error) {
	s.lock.Lock()
	path, ready, wait := s.path, s.ready, now.Before(s.lookAt)
	s.lock.Unlock()
	if ready || wait {
		return ready, nil
	}
	if err := prepareMediaDir(path); err != nil {
		return false, s.lost(err, now)
	}

	s.lock.Lock()
	defer s.lock.Unlock()
	s.ready = true

	return true, nil
}

// lost notes that the directory takes no write, for a while.
func (s *gifShelf) lost(err error, now time.Time) error {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.ready, s.lookAt = false, now.Add(gifLookAgain)

	return err
}

// tidy removes what may no longer be there: all of it while nothing is kept.
func (s *gifShelf) tidy(now time.Time) error {
	s.writes.Lock()
	defer s.writes.Unlock()

	path, most := s.place()
	if path == "" {
		return nil
	}
	if most > 0 {
		return s.clearUp(path, most, 0, now)
	}

	err := clearKeptPictures(path)
	s.lock.Lock()
	defer s.lock.Unlock()
	s.ready, s.counted, s.bytes = false, false, 0

	return err
}

// clearUp removes the previews nobody has looked at for a week, and the ones that
// were looked at longest ago until coming more bytes fit into most, and counts
// what is left. Under writes.
func (s *gifShelf) clearUp(path string, most, coming int64, now time.Time) error {
	sweepMediaTemps(path, now)

	entries, err := os.ReadDir(path)
	if errors.Is(err, fs.ErrNotExist) {
		entries, err = nil, nil
	}
	if err != nil {
		return err
	}

	all := int64(0)
	previews := []fs.FileInfo{}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !mediaDiskNamePattern.MatchString(entry.Name()) {
			continue
		}
		if info, err := entry.Info(); err == nil {
			previews = append(previews, info)
			all += info.Size()
		}
	}
	slices.SortFunc(previews, func(a, b fs.FileInfo) int { return a.ModTime().Compare(b.ModTime()) })

	aim := most - coming
	if all > aim {
		aim -= most / gifClearedPart
	}
	var first error
	for _, preview := range previews {
		unseen := now.Sub(preview.ModTime())
		if all <= aim && unseen < gifPreviewUnseen && unseen > -mediaDiskClockSlack {
			continue
		}
		if err := os.Remove(filepath.Join(path, preview.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			if first == nil {
				first = err
			}
			continue
		}
		all -= preview.Size()
	}

	s.lock.Lock()
	defer s.lock.Unlock()
	s.counted, s.bytes = true, all

	return first
}

// startGifs works out where previews go, takes the settings and starts the hour's
// tidy, from OnActivate.
func (p *Plugin) startGifs() {
	p.stopGifs()
	g := p.gifs()

	path, problem := "", ""
	root, err := p.resolveDataRoot()
	switch {
	case err == nil:
		path = filepath.Join(root, gifPreviewsDir)
	case errors.Is(err, errDataRootNotLocal):
		problem = gifNotLocal
	default:
		problem = gifNoSettings
	}
	if cfg := p.getConfiguration(); problem != "" && cfg.KeepGifs && p.gifSearchOn(cfg) {
		p.API.LogInfo(gifNoDiskLog, "reason", problem)
	}

	g.shelf.lock.Lock()
	g.shelf.path, g.shelf.ready, g.shelf.counted, g.shelf.lookAt = path, false, false, time.Time{}
	g.shelf.lock.Unlock()
	p.gifsConfigured(p.getConfiguration())

	job := g.shelf.every(gifTidyEvery, func() { p.safely("tidying the GIF picker's previews", p.tidyGifs) })
	g.shelf.lock.Lock()
	g.shelf.job = job
	g.shelf.lock.Unlock()
}

// stopGifs ends it, and the connections to GIPHY that no request is using.
func (p *Plugin) stopGifs() {
	g := p.gifs()

	g.shelf.lock.Lock()
	job := g.shelf.job
	g.shelf.job, g.shelf.path = nil, ""
	g.shelf.lock.Unlock()

	done := make(chan struct{})
	go func() {
		defer close(done)
		if job != nil {
			_ = job.Close()
		}
		g.shelf.pending.Wait()
	}()
	select {
	case <-done:
	case <-time.After(mediaDiskStopWait):
	}
	g.source.Close()
}

// gifsConfigured takes the settings, at activation and on every change.
func (p *Plugin) gifsConfigured(cfg *configuration) {
	g := p.gifs()

	most := int64(0)
	if cfg.KeepGifs && p.gifSearchOn(cfg) {
		most = int64(keptGifsMB(cfg.KeepGifsMB)) << 20
	}
	if g.pages.set(most > 0, cfg.GiphyAPIKey+"\n"+cfg.GifRating) {
		// Another key is another reason to be told that GIPHY doesn't take it.
		p.warnMediaAgain(gifOwnKeyWarned)
	}

	g.shelf.lock.Lock()
	g.shelf.most = most
	started := g.shelf.path != ""
	if started {
		g.shelf.pending.Add(1)
	}
	g.shelf.lock.Unlock()

	if started {
		go func() {
			defer g.shelf.pending.Done()
			p.safely("tidying the GIF picker's previews", p.tidyGifs)
		}()
	}
}

// tidyGifs removes the pages and previews whose time is over.
func (p *Plugin) tidyGifs() {
	g := p.gifs()
	g.pages.kept.sweep()
	if err := g.shelf.tidy(g.now()); err != nil {
		p.warnMediaOnce("gif-previews-tidy", gifUntidyLog, "error", err.Error())
	}
}

// keptGifsMB is the space for previews, for what was typed. Nothing is what a
// number that was never saved loads as.
func keptGifsMB(typed int) int {
	if typed == 0 {
		return keepGifsDefaultMB
	}

	return min(max(typed, keepGifsMinMB), keepGifsMaxMB)
}
