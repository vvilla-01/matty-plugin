package main

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vvilla-01/matty-plugin/server/picfetch"
)

// Copies of the pictures people post from other sites: GIFs, pictures linked
// in a message and the pictures of link previews. The first time somebody's
// client shows one, this server fetches it and keeps it; everybody after that
// is given the copy, so the site is asked once, sees only this server, and the
// picture outlives a slow or a missing site for a while.
//
//	GET /api/v1/picture?url=<the picture's address>
//
// A client learns from /access that this is on, and which sites are left alone
// (picturesWord). Any answer but 200 or 304 means "show it the way you did
// before", so nothing here can take a picture away from anybody: a refusal, a
// server that is busy and a picture that can't be kept all cost no more than
// the copy.
//
// This is the one place where what a member types decides what this server
// asks for, so it is meant to be read with that in mind:
//
//   - what may be asked, and what counts as a picture, is picfetch's, which
//     says its rules at the top;
//   - who may ask is anybody signed in, as with Mattermost's own image proxy,
//     and only from Mattermost itself, not from another site's page;
//   - how much is bounded for each person (requests, bytes, at one time), for
//     each site, and for the server (keptPictureLimits below);
//   - what is kept is bounded in bytes and number, is served with headers that
//     let it be nothing but a picture, and is never decoded here;
//   - a refusal says that there is no copy, and never why.

const (
	// maxKeptPictureBytes is the largest picture kept.
	maxKeptPictureBytes = 20 << 20

	// How long a copy is believed: what the site says, within these, or
	// keptPictureUnsaid when it says nothing. An hour at least, because the
	// point is that not every view asks again.
	keptPictureShortest = time.Hour
	keptPictureLongest  = 30 * 24 * time.Hour
	keptPictureUnsaid   = 7 * 24 * time.Hour

	// keptPictureStale is how long past that a copy is still served, while
	// its site doesn't answer.
	keptPictureStale = 30 * 24 * time.Hour

	// keptPictureInBrowser is how long a client holds what it was given
	// before it asks whether that still stands.
	keptPictureInBrowser = 24 * time.Hour

	// keptPictureWait is how long a request waits for a picture that is
	// being fetched. The fetch goes on, for whoever asks next.
	keptPictureWait = 20 * time.Second

	// How long a fetch that failed is not tried again: when the site didn't
	// answer, when it has no such picture, when what it has is not kept, and
	// for the copy of a picture that is held already.
	keptPictureRetry   = 2 * time.Minute
	keptPictureMissing = 10 * time.Minute
	keptPictureUnfit   = time.Hour
	keptPictureAgain   = time.Hour
	keptPictureMisses  = 5000

	keptPicturesDefaultGB = 2
	keptPicturesMaxGB     = 500

	keptPicturesTidyEvery = time.Hour
	keptPicturesStopWait  = 2 * time.Second
)

// keptPictureLimits is what fetching may cost. Serving a copy costs no more
// than serving one of Mattermost's own files, and is not metered.
const (
	// Fetches one person may start in a minute, and mebibytes in an hour.
	keptPicturesPerPerson   = 120
	keptPicturesMiBAnHour   = 512
	keptPicturesFromOneSite = 300 // in a minute, everybody together

	// Fetches at one time: in all, for one person, from one site. One person
	// can hold neither all of a site's nor all of the server's.
	keptPicturesAtOnce        = 32
	keptPicturesAtOncePerson  = 6
	keptPicturesAtOncePerSite = 8

	// How many may wait for their turn, and how long one does.
	keptPicturesQueue     = 256
	keptPicturesQueueWait = 5 * time.Second
)

const (
	keptPictureNoneText = "There is no copy of that picture here."
	keptPictureBusyText = "Too many pictures are being fetched right now."
)

// errKeepingBusy is a fetch that was not made, for now, for no fault of the
// picture's.
var errKeepingBusy = errors.New("not fetching that picture just now")

// picturesWord is what /access says about the copies, while there are any to
// be had.
type picturesWord struct {
	// Except is the sites left alone, each with everything under it.
	Except []string `json:"except"`
}

// pictureFetcher is what asks the sites: a picfetch.Client, but in a test.
type pictureFetcher interface {
	Asks(address picfetch.Address) bool
	Fetch(ctx context.Context, address picfetch.Address, held picfetch.Asking, into io.Writer) (picfetch.Picture, error)
}

// pictureKeeper is this node's part in keeping them.
type pictureKeeper struct {
	lock sync.Mutex

	// From activation to deactivation: where the copies go, or why nowhere,
	// and what ends the fetches under way.
	started bool
	path    string
	problem string
	ready   bool
	told    bool
	ctx     context.Context
	cancel  context.CancelFunc
	job     clipsJob

	// From the settings: what fetches, nil while the setting is off, the
	// sites left alone, the room there is, and which settings that was for.
	client   pictureFetcher
	except   picfetch.Hosts
	maxBytes int64
	rules    string
	badLines int

	// What the directory held when it was last counted, and what was added
	// since. Another node's additions are only seen by the next count.
	counted bool
	entries int
	bytes   int64

	// One rename, tidy or clearing at a time.
	writes  sync.Mutex
	pending sync.WaitGroup

	flights flightGroup
	misses  *memoryCache[bool]
	gate    *pictureGate
	people  *rateLimiter
	hourly  *rateLimiter
	sites   *rateLimiter

	// A test's to replace.
	maxEntries int
	now        func() time.Time
	freeSpace  func(path string) (free, total uint64, ok bool)
	every      func(interval time.Duration, run func()) clipsJob
	newClient  func(picfetch.Options) pictureFetcher
}

func (p *Plugin) pictureKeeper() *pictureKeeper {
	p.keeperOnce.Do(func() {
		p.keeperState = &pictureKeeper{
			misses:     newMemoryCache[bool](keptPictureMisses, 0, nil),
			gate:       newPictureGate(keptPicturesAtOnce, keptPicturesAtOncePerson, keptPicturesAtOncePerSite, keptPicturesQueue),
			people:     newRateLimiter(keptPicturesPerPerson, time.Minute),
			hourly:     newRateLimiter(keptPicturesMiBAnHour, time.Hour),
			sites:      newRateLimiter(keptPicturesFromOneSite, time.Minute),
			maxEntries: maxKeptPictures,
			now:        time.Now,
			freeSpace:  freeBytes,
			every:      everyClipsInterval,
			newClient:  func(options picfetch.Options) pictureFetcher { return picfetch.New(options) },
		}
	})

	return p.keeperState
}

// startKeptPictures works out where copies go, takes the settings, and starts
// the hour's tidy. Nothing is made on the disk while the setting is off.
func (p *Plugin) startKeptPictures() {
	k := p.pictureKeeper()
	p.stopKeptPictures()

	path, problem := "", ""
	root, err := p.resolveDataRoot()
	var unusable *dataRootError
	switch {
	case err == nil:
		path = filepath.Join(root, keptPicturesDir)
	case errors.Is(err, errDataRootNotLocal):
		problem = "Mattermost's File Storage System is not Local file system"
	case errors.As(err, &unusable):
		problem = "the file storage directory " + unusable.directory + " could not be found: " + unusable.err.Error()
	default:
		problem = "Mattermost's file storage settings could not be read"
	}

	ctx, cancel := context.WithCancel(context.Background())

	k.lock.Lock()
	k.started, k.path, k.problem, k.ready, k.told = true, path, problem, false, false
	k.ctx, k.cancel = ctx, cancel
	k.client, k.rules, k.counted = nil, "", false
	k.lock.Unlock()

	p.keptPicturesConfigured(p.getConfiguration(), 0)

	job := k.every(keptPicturesTidyEvery, func() {
		p.safely("tidying the kept pictures", func() { p.tidyPictureKeeper() })
	})
	k.lock.Lock()
	k.job = job
	k.lock.Unlock()
}

// stopKeptPictures ends the fetches under way, and waits a moment for them to
// put away what they were writing.
func (p *Plugin) stopKeptPictures() {
	k := p.pictureKeeper()

	k.lock.Lock()
	job, cancel := k.job, k.cancel
	k.started, k.job, k.cancel, k.client = false, nil, nil, nil
	k.lock.Unlock()

	if cancel != nil {
		cancel()
	}
	if job != nil {
		_ = job.Close()
	}

	done := make(chan struct{})
	go func() {
		k.pending.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(keptPicturesStopWait):
	}
}

// begin counts one piece of work that stopKeptPictures waits for, or is false
// once it has stopped. The work ends with k.pending.Done().
func (k *pictureKeeper) begin() (context.Context, bool) {
	k.lock.Lock()
	defer k.lock.Unlock()

	if !k.started {
		return nil, false
	}
	k.pending.Add(1)

	return k.ctx, true
}

// keptPicturesConfigured takes the settings, at activation and on every
// change. badLines is how many lines of the list of sites named none.
//
// Switched off, every copy goes. A site added to the list has its copies
// removed too, and less room is made to be enough.
func (p *Plugin) keptPicturesConfigured(cfg *configuration, badLines int) {
	k := p.pictureKeeper()

	except, _ := picfetch.ParseHosts(cfg.KeepPicturesExcept)
	own := p.ownHosts(cfg)
	rules := strings.Join([]string{
		strconv.FormatBool(cfg.KeepPictures), strconv.FormatInt(cfg.keptPicturesBytes(), 10),
		strings.Join(except, " "), strings.Join(own, " "),
	}, "\n")

	k.lock.Lock()
	if !k.started {
		k.lock.Unlock()
		return
	}
	tell := badLines > 0 && badLines != k.badLines
	k.badLines = badLines
	changed := rules != k.rules
	if changed {
		k.rules, k.except, k.maxBytes, k.client = rules, except, cfg.keptPicturesBytes(), nil
		if cfg.KeepPictures {
			k.client = k.newClient(picfetch.Options{Except: except, Own: own, MaxBytes: maxKeptPictureBytes})
		}
		k.pending.Add(1)
	}
	k.lock.Unlock()

	if tell {
		p.API.LogWarn("Some lines of Sites to leave alone name no site and are not used", "lines", badLines)
	}
	if changed {
		// What failed under the old rules may not under the new.
		k.misses.clear()
		go func() {
			defer k.pending.Done()
			p.safely("tidying the kept pictures", p.tidyPictureKeeper)
		}()
	}
}

// ownHosts is every name this server and what stands beside it is known by.
// Nothing at them, or where they lead, is fetched as somebody's picture.
func (p *Plugin) ownHosts(cfg *configuration) []string {
	addresses := []string{cfg.BroadcastBoxURL, cfg.PublicSiteURL, cfg.WhipURL}
	if server := p.API.GetConfig(); server != nil && server.ServiceSettings.SiteURL != nil {
		addresses = append(addresses, *server.ServiceSettings.SiteURL)
	}

	hosts := []string{}
	for _, address := range addresses {
		if parsed, err := url.Parse(strings.TrimSpace(address)); err == nil && parsed.Hostname() != "" {
			hosts = append(hosts, strings.ToLower(parsed.Hostname()))
		}
	}
	slices.Sort(hosts)

	return slices.Compact(hosts)
}

// tidyPictureKeeper removes what may no longer be kept, or everything while
// the setting is off.
func (p *Plugin) tidyPictureKeeper() {
	k := p.pictureKeeper()

	k.writes.Lock()
	defer k.writes.Unlock()

	k.lock.Lock()
	dir, on, except, maxBytes := k.path, k.client != nil, k.except, k.maxBytes
	started := k.started
	k.lock.Unlock()
	if dir == "" || !started {
		return
	}

	if !on {
		if err := clearKeptPictures(dir); err != nil {
			p.API.LogWarn("The copies of pictures from other sites could not all be removed", "directory", dir, "error", err.Error())
		}
		k.lock.Lock()
		k.ready, k.counted = false, false
		k.lock.Unlock()

		return
	}

	now := k.now()
	sweepMediaTemps(dir, now)
	entries, bytes := tidyKeptPictures(dir, now, except, maxBytes, k.maxEntries)
	k.count(entries, bytes)
}

func (k *pictureKeeper) count(entries int, bytes int64) {
	k.lock.Lock()
	defer k.lock.Unlock()

	k.counted, k.entries, k.bytes = true, entries, bytes
}

// keptPicturesInUse is what fetches and where to, or nil while there is nothing to be had:
// the setting is off, or there is no directory that takes a write, which the
// log then says once.
func (p *Plugin) keptPicturesInUse() (pictureFetcher, string) {
	k := p.pictureKeeper()

	client, dir, problem, tell := k.prepare()
	if tell {
		p.API.LogWarn("Copies of pictures from other sites are switched on but can't be kept", "reason", problem)
	}
	if problem != "" {
		return nil, ""
	}

	return client, dir
}

func (k *pictureKeeper) prepare() (client pictureFetcher, dir, problem string, tell bool) {
	k.lock.Lock()
	defer k.lock.Unlock()

	if !k.started || k.client == nil {
		return nil, "", "", false
	}
	if k.problem == "" && !k.ready {
		if err := prepareMediaDir(k.path); err != nil {
			k.problem = k.path + " will not take a write: " + err.Error()
		} else {
			k.ready = true
		}
	}
	tell = k.problem != "" && !k.told
	k.told = k.told || tell

	return k.client, k.path, k.problem, tell
}

// picturesWordNow is /access's word on the copies, nil while there are none to
// be had.
func (p *Plugin) picturesWordNow() *picturesWord {
	client, _ := p.keptPicturesInUse()
	if client == nil {
		return nil
	}

	k := p.pictureKeeper()
	k.lock.Lock()
	defer k.lock.Unlock()

	return &picturesWord{Except: append([]string{}, k.except...)}
}

// handleKeptPicture answers GET /api/v1/picture?url=.
func (p *Plugin) handleKeptPicture(w http.ResponseWriter, r *http.Request, userID string) {
	client, dir := p.keptPicturesInUse()
	if client == nil {
		refuseKeptPicture(w, nil)
		return
	}

	// A browser says which site's page wants a picture. One on another site
	// has no business with this server's copies, nor with what it can be
	// made to fetch.
	if from := r.Header.Get("Sec-Fetch-Site"); from != "" && from != "same-origin" && from != "none" {
		refuseKeptPicture(w, nil)
		return
	}

	address, err := picfetch.ParseAddress(r.URL.Query().Get("url"))
	if err != nil || !client.Asks(address) {
		refuseKeptPicture(w, nil)
		return
	}

	k := p.pictureKeeper()
	key := address.Key()

	file, header := k.held(dir, key)
	switch {
	case file == nil:
		if _, missed := k.misses.get(key); missed {
			refuseKeptPicture(w, nil)
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), keptPictureWait)
		defer cancel()

		_, err := k.flights.doDetached(ctx, p.API, "fetching a picture to keep", key, func() (any, error) {
			return nil, p.fetchKeptPicture(client, dir, address, userID, nil)
		})
		if err != nil {
			refuseKeptPicture(w, err)
			return
		}
		if file, header = k.held(dir, key); file == nil {
			refuseKeptPicture(w, nil)
			return
		}

	case !header.fresh(k.now()):
		// Served as it is, and its site asked behind it.
		p.askAgain(client, dir, address, *header)
	}
	defer file.Close()

	writeKeptPicture(w, r, file, header, k.now())
}

// askAgain asks a picture's site in the background whether the copy still
// stands, once in keptPictureAgain however many people are looking.
func (p *Plugin) askAgain(client pictureFetcher, dir string, address picfetch.Address, known keptPictureHeader) {
	k := p.pictureKeeper()

	key := address.Key()
	if _, asked := k.misses.get("again/" + key); asked {
		return
	}
	k.misses.put("again/"+key, true, keptPictureAgain)

	ctx, running := k.begin()
	if !running {
		return
	}
	go func() {
		defer k.pending.Done()

		_, _ = k.flights.doDetached(ctx, p.API, "asking whether a kept picture still stands", key, func() (any, error) {
			return nil, p.fetchKeptPicture(client, dir, address, "", &known)
		})
	}()
}

// refuseKeptPicture says that there is no copy, or that there could be one
// later, and nothing else: not which rule it was, and not what was found.
func refuseKeptPicture(w http.ResponseWriter, err error) {
	w.Header().Set("Cache-Control", "no-store")
	if errors.Is(err, errKeepingBusy) || errors.Is(err, context.DeadlineExceeded) {
		writeError(w, http.StatusServiceUnavailable, keptPictureBusyText)
		return
	}
	writeError(w, http.StatusNotFound, keptPictureNoneText)
}

// held is a copy that may be served, opened and marked used, or nil.
func (k *pictureKeeper) held(dir, key string) (*os.File, *keptPictureHeader) {
	file, header := openKeptPicture(dir, key)
	if file == nil {
		return nil, nil
	}

	now := k.now()
	if !header.usable(now) {
		_ = file.Close()
		return nil, nil
	}
	markKeptPictureUsed(file, now)

	return file, header
}

// writeKeptPicture sends a copy as what it is and nothing else: its kind is
// the one its bytes have, a browser is told not to guess, to run nothing, and
// to give it to no other site's page.
func writeKeptPicture(w http.ResponseWriter, r *http.Request, file *os.File, header *keptPictureHeader, now time.Time) {
	remaining := time.UnixMilli(header.Until).Sub(now)
	holds := min(max(remaining, 5*time.Minute), keptPictureInBrowser)

	h := w.Header()
	h.Set("ETag", header.etag())
	h.Set("Cache-Control", "private, max-age="+strconv.Itoa(int(holds/time.Second)))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")

	// For whoever wants to see where a picture came from (docs/pictures.md).
	h.Set("X-Matty-Picture", "copy")

	if r.Header.Get("If-None-Match") == header.etag() {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	h.Set("Content-Type", header.Type)
	h.Set("Content-Length", strconv.FormatInt(header.Bytes, 10))
	w.WriteHeader(http.StatusOK)

	// In pieces, so that an answer under way holds a piece and not all of it.
	_, _ = io.CopyBuffer(struct{ io.Writer }{w}, io.LimitReader(struct{ io.Reader }{file}, header.Bytes), make([]byte, imageWriteBytes))
}

// countingWriter is how much a fetch brought in, whether or not it ended well.
type countingWriter struct {
	into  io.Writer
	bytes int64
}

func (c *countingWriter) Write(piece []byte) (int, error) {
	n, err := c.into.Write(piece)
	c.bytes += int64(n)

	return n, err
}

// fetchKeptPicture fetches one picture and puts its copy in place, for person,
// or, with known, asks its site whether the copy that is held still stands,
// for nobody in particular. A failure is remembered for a while.
func (p *Plugin) fetchKeptPicture(client pictureFetcher, dir string, address picfetch.Address, person string, known *keptPictureHeader) error {
	k := p.pictureKeeper()

	ctx, running := k.begin()
	if !running {
		return errKeepingBusy
	}
	defer k.pending.Done()

	key, site := address.Key(), address.Host()

	if known == nil {
		// Another node, or a fetch that ended as this one began.
		if file, _ := k.held(dir, key); file != nil {
			return file.Close()
		}

		now := k.now()
		if k.hourly.wait(person, now) > 0 || !k.people.allowAt(person, now) {
			return errKeepingBusy
		}
	}

	wait := keptPicturesQueueWait
	if known != nil {
		wait = 0
	}
	if !k.gate.enter(ctx, person, site, wait) {
		return errKeepingBusy
	}
	defer k.gate.leave(person, site)

	if !k.sites.allowAt(site, k.now()) {
		return errKeepingBusy
	}
	if !k.roomToFetch(dir) {
		p.warnMediaOnce("kept-pictures-full",
			"No more pictures from other sites are being kept because the disk is nearly full", "directory", dir)

		return errKeepingBusy
	}

	temp, path, err := createClipTemp(dir, "kept", mediaDiskExt)
	if err != nil {
		p.warnKeptPicture(err)
		return errKeepingBusy
	}
	landed := false
	defer func() {
		_ = temp.Close()
		if !landed {
			_ = os.Remove(path)
		}
	}()
	if _, err := temp.Seek(keptPictureHead, io.SeekStart); err != nil {
		p.warnKeptPicture(err)
		return errKeepingBusy
	}

	asking := picfetch.Asking{}
	if known != nil {
		asking = picfetch.Asking{ETag: known.ETag, Modified: known.Modified}
	}

	into := &countingWriter{into: temp}
	picture, err := client.Fetch(ctx, address, asking, into)
	if person != "" {
		for range (into.bytes + 1<<20 - 1) >> 20 {
			k.hourly.allowAt(person, k.now())
		}
	}
	if err != nil {
		if ctx.Err() == nil {
			k.missed(dir, key, err, known != nil)
		}

		return err
	}

	now := k.now()
	header := keptPictureHeader{
		Key: key, Site: site, Type: picture.Type,
		At: now.UnixMilli(), Until: now.Add(keptPictureFresh(picture)).UnixMilli(),
		Bytes: picture.Bytes, Sum: hex.EncodeToString(picture.Sum[:]),
		ETag: picture.ETag, Modified: picture.Modified,
	}
	if picture.Same {
		if err := k.sameAgain(dir, temp, &header, known); err != nil {
			return errKeepingBusy
		}
	}

	if err := k.land(client, dir, temp, path, header); err != nil {
		if !errors.Is(err, errKeepingBusy) {
			p.warnKeptPicture(err)
		}

		return errKeepingBusy
	}
	landed = true

	return nil
}

func (p *Plugin) warnKeptPicture(err error) {
	p.warnMediaOnce("kept-pictures", "A copy of a picture from another site could not be kept", "error", err.Error())
}

// keptPictureFresh is how long a picture just fetched is believed.
func keptPictureFresh(picture picfetch.Picture) time.Duration {
	if !picture.HasFresh {
		return keptPictureUnsaid
	}

	return min(max(picture.Fresh, keptPictureShortest), keptPictureLongest)
}

// missed remembers a fetch that failed. The copy of a picture that its site no
// longer has, or no longer wants kept, goes.
func (k *pictureKeeper) missed(dir, key string, err error, held bool) {
	gone := errors.Is(err, picfetch.ErrGone)
	unwanted := errors.Is(err, picfetch.ErrNotForKeeping)

	if held {
		if !gone && !unwanted {
			return
		}
		k.writes.Lock()
		dropKeptPicture(dir, key)
		k.writes.Unlock()
	}

	life := keptPictureRetry
	switch {
	case gone:
		life = keptPictureMissing
	case unwanted, errors.Is(err, picfetch.ErrNotPicture), errors.Is(err, picfetch.ErrTooLarge):
		life = keptPictureUnfit
	}
	k.misses.put(key, true, life)
}

// sameAgain fills temp with the picture of the copy that is held, whose site
// says that it still stands. A copy of a copy, rather than new dates written
// into the file, so that whoever is reading it never finds it half changed.
func (k *pictureKeeper) sameAgain(dir string, temp *os.File, header, known *keptPictureHeader) error {
	file, held := openKeptPicture(dir, header.Key)
	if file == nil {
		return errKeptPictureTorn
	}
	defer file.Close()

	if held.Sum != known.Sum {
		return errKeptPictureTorn
	}
	copied, err := io.Copy(temp, io.LimitReader(file, held.Bytes))
	if err == nil && copied != held.Bytes {
		err = errKeptPictureTorn
	}

	header.Type, header.Bytes, header.Sum = held.Type, held.Bytes, held.Sum
	if header.ETag == "" {
		header.ETag = held.ETag
	}
	if header.Modified == "" {
		header.Modified = held.Modified
	}

	return err
}

// roomToFetch is whether the volume can take what every fetch under way might
// bring, above the floor Clips and the title pictures keep to.
func (k *pictureKeeper) roomToFetch(dir string) bool {
	free, total, ok := k.freeSpace(dir)
	if !ok {
		return true
	}

	coming := uint64(k.gate.inside()) * (maxKeptPictureBytes + keptPictureHead) //nolint:gosec // never negative

	return free >= clipFreeFloor(total)+coming
}

// land finishes the file and puts it in place, once there is room for it,
// unless the settings it was fetched under have changed since.
func (k *pictureKeeper) land(client pictureFetcher, dir string, temp *os.File, path string, header keptPictureHeader) error {
	block, err := encodeKeptHeader(header)
	if err != nil {
		return err
	}
	if _, err := temp.WriteAt(block, 0); err != nil {
		return err
	}
	// Synced, unlike the title pictures: the whole of a large file is not
	// read again to see whether a power cut left it with holes.
	if err := temp.Sync(); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	now := k.now()
	if err := os.Chtimes(path, now, now); err != nil {
		return err
	}

	k.writes.Lock()
	defer k.writes.Unlock()

	k.lock.Lock()
	current := k.client == client
	k.lock.Unlock()
	if !current {
		return errKeepingBusy
	}

	target := filepath.Join(dir, keptPictureName(header.Key))
	size, replaced := keptPictureHead+header.Bytes, int64(-1)
	if info, err := os.Lstat(target); err == nil {
		replaced = info.Size()
	}
	if replaced < 0 && !k.makeRoom(dir, size, now) {
		return errKeepingBusy
	}
	if err := os.Rename(path, target); err != nil {
		return err
	}

	k.lock.Lock()
	defer k.lock.Unlock()
	if replaced < 0 {
		k.entries++
		k.bytes += size
	} else {
		k.bytes += size - replaced
	}

	return nil
}

// makeRoom is whether one more copy of size fits, under k.writes. When it
// doesn't, a twentieth of the room is cleared beyond what it needs, so that a
// full directory is not gone through again for every picture.
func (k *pictureKeeper) makeRoom(dir string, size int64, now time.Time) bool {
	k.lock.Lock()
	counted, entries, bytes := k.counted, k.entries, k.bytes
	except, maxBytes := k.except, k.maxBytes
	k.lock.Unlock()

	fits := func() bool { return entries+1 <= k.maxEntries && bytes+size <= maxBytes }
	if counted && fits() {
		return true
	}

	entries, bytes = tidyKeptPictures(dir, now, except,
		max(maxBytes-maxBytes/20-size, 0), max(k.maxEntries-k.maxEntries/20-1, 0))
	k.count(entries, bytes)

	return fits()
}

// keptPicturesBytes is the room for the copies, with normalize's rule applied.
func (c *configuration) keptPicturesBytes() int64 {
	return int64(keptPicturesGB(c.KeepPicturesGB)) << 30
}

func keptPicturesGB(typed int) int {
	if typed < 1 {
		return keptPicturesDefaultGB
	}

	return min(typed, keptPicturesMaxGB)
}

// pictureGate is how many fetches are under way: in all, for each person and
// from each site. The rest wait their turn for a moment.
type pictureGate struct {
	lock sync.Mutex

	inAll, perPerson, perSite, queue int

	all     int
	waiting int
	people  map[string]int
	sites   map[string]int

	// moved is closed, and replaced, whenever somebody leaves.
	moved chan struct{}
}

func newPictureGate(inAll, perPerson, perSite, queue int) *pictureGate {
	return &pictureGate{
		inAll: inAll, perPerson: perPerson, perSite: perSite, queue: queue,
		people: map[string]int{}, sites: map[string]int{}, moved: make(chan struct{}),
	}
}

// enter is whether there is a place within wait. Whoever is given one leaves.
func (g *pictureGate) enter(ctx context.Context, person, site string, wait time.Duration) bool {
	g.lock.Lock()
	defer g.lock.Unlock()

	if g.take(person, site) {
		return true
	}
	if wait <= 0 || g.waiting >= g.queue {
		return false
	}

	g.waiting++
	defer func() { g.waiting-- }()

	timer := time.NewTimer(wait)
	defer timer.Stop()

	for {
		moved := g.moved
		g.lock.Unlock()

		over := false
		select {
		case <-moved:
		case <-timer.C:
			over = true
		case <-ctx.Done():
			over = true
		}

		g.lock.Lock()
		if over {
			return false
		}
		if g.take(person, site) {
			return true
		}
	}
}

func (g *pictureGate) take(person, site string) bool {
	if g.all >= g.inAll || g.people[person] >= g.perPerson || g.sites[site] >= g.perSite {
		return false
	}
	g.all++
	g.people[person]++
	g.sites[site]++

	return true
}

func (g *pictureGate) leave(person, site string) {
	g.lock.Lock()
	defer g.lock.Unlock()

	g.all--
	if g.people[person]--; g.people[person] <= 0 {
		delete(g.people, person)
	}
	if g.sites[site]--; g.sites[site] <= 0 {
		delete(g.sites, site)
	}
	close(g.moved)
	g.moved = make(chan struct{})
}

func (g *pictureGate) inside() int {
	g.lock.Lock()
	defer g.lock.Unlock()

	return g.all
}
