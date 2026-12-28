package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/vvilla-01/matty-plugin/server/gifwebp"
)

// Large GIFs among the kept pictures (keep_pictures.go), made into an animated
// WebP that looks the same and takes a fraction of the room: a test, off unless
// an admin switches it on. It is the one place where a stranger's picture is
// decoded on this server, and gifwebp says at its top how that is confined.
//
// It happens behind the answers, one GIF at a time: a large GIF is put in the
// queue as its copy is made, and whoever looks at it is given it as it is. Once
// there is a WebP it takes the GIF's place, and everybody after that is given it,
// at the same address. Whoever has the GIF already goes on using that. What the
// site sent is remembered by its hash, so that asking the site again goes on as
// before.
//
// Which GIF is worked on, and when, goes by the fetches and by the clock, and
// never by who looks at a copy that is there: everybody can see whether a copy
// is a GIF or a WebP, and that must not say that somebody else has just looked.
//
// Nothing depends on it: a GIF that can't be made smaller, or isn't yet, is
// served as it is.

const (
	// minGIFMadeSmaller is the smallest GIF worth the work.
	minGIFMadeSmaller = 512 << 10

	// What it may cost, in seconds of a processor in any hour: in all, and for
	// the GIFs that were fetched for one person. The last one may go over it.
	smallerSecondsAnHour       = 900
	smallerSecondsAnHourPerson = 300

	// How many GIFs may wait for their turn, in all and for one person.
	smallerQueue       = 100
	smallerQueuePerson = 25

	// How long a GIF that nothing came of is left in peace. Its copy is checked
	// against its site more often than that, but is the same then.
	smallerAgain = 7 * 24 * time.Hour
	smallerTried = 5000

	pictureGIF     = "image/gif"
	pictureSmaller = "image/webp"
)

// keptPictureWas is what a site sent of a copy that this server has made
// smaller.
type keptPictureWas struct {
	Bytes int64  `json:"bytes"`
	Sum   string `json:"sha256"`
}

// pictureShrinker is the GIFs waiting for that, and what it has cost.
type pictureShrinker struct {
	lock    sync.Mutex
	waiting []smallerWanted
	known   map[string]bool // by mark, waiting or under way
	people  map[string]int
	busy    bool
	none    bool // no more until the settings change: stop

	made, left int // since the log was last told, and what came of them
	from, into int64
	took       time.Duration

	tried *memoryCache[bool]
	spent *rateLimiter
	each  *rateLimiter

	// A test's to replace.
	make func(ctx context.Context, gif io.Reader) (gifwebp.Made, error)
}

// smallerWanted is one GIF: the copy as it was when it was put in the queue, and
// whose share it takes from, "" for what sweepSmaller finds.
type smallerWanted struct {
	client pictureFetcher
	dir    string
	person string
	header keptPictureHeader
}

// mark names the picture itself, wherever and under whichever settings.
func (w *smallerWanted) mark() string { return w.header.Key + "/" + w.header.Sum }

func newPictureShrinker() *pictureShrinker {
	return &pictureShrinker{
		known: map[string]bool{}, people: map[string]int{},
		tried: newMemoryCache[bool](smallerTried, 0, nil),
		// Half of it at once and half over the hour: never more in any one.
		spent: newRateLimiter(smallerSecondsAnHour/2, time.Hour),
		each:  newRateLimiter(smallerSecondsAnHourPerson/2, time.Hour),
		make:  gifwebp.Make,
	}
}

// configured forgets what waits: the settings it was wanted under are gone.
func (s *pictureShrinker) configured() {
	s.lock.Lock()
	defer s.lock.Unlock()

	for _, wanted := range s.waiting {
		s.forget(wanted)
	}
	s.waiting, s.none = nil, false
}

// forget is one GIF fewer, under s.lock.
func (s *pictureShrinker) forget(wanted smallerWanted) {
	delete(s.known, wanted.mark())
	if s.people[wanted.person]--; s.people[wanted.person] <= 0 {
		delete(s.people, wanted.person)
	}
}

// hasShare is whether there is time left for a GIF of person's.
func (s *pictureShrinker) hasShare(person string, now time.Time) bool {
	return s.spent.wait("", now) == 0 && s.each.wait(person, now) == 0
}

// want puts a GIF in the queue, and is true when nobody is working on it yet.
func (s *pictureShrinker) want(wanted smallerWanted, now time.Time) (start bool) {
	mark := wanted.mark()
	if _, tried := s.tried.get(mark); tried || !s.hasShare(wanted.person, now) {
		return false
	}

	s.lock.Lock()
	defer s.lock.Unlock()

	if s.none || s.known[mark] || len(s.waiting) >= smallerQueue || s.people[wanted.person] >= smallerQueuePerson {
		return false
	}
	s.known[mark] = true
	s.people[wanted.person]++
	s.waiting = append(s.waiting, wanted)
	start, s.busy = !s.busy, true

	return start
}

// next is the GIF whose turn it is, or false when none waits, and nobody works
// on them any more.
func (s *pictureShrinker) next() (smallerWanted, bool) {
	s.lock.Lock()
	defer s.lock.Unlock()

	if len(s.waiting) == 0 {
		s.waiting, s.busy = nil, false
		return smallerWanted{}, false
	}
	wanted := s.waiting[0]
	s.waiting = s.waiting[1:]

	return wanted, true
}

// done is the end of one.
func (s *pictureShrinker) done(wanted smallerWanted) {
	s.lock.Lock()
	defer s.lock.Unlock()

	s.forget(wanted)
}

// wantSmaller has the GIF that was just fetched for person made smaller, if it
// is one that should be.
func (p *Plugin) wantSmaller(client pictureFetcher, dir, person string, header keptPictureHeader) {
	k := p.pictureKeeper()
	if header.Type != pictureGIF || header.Bytes < minGIFMadeSmaller || !k.makesSmaller(client) {
		return
	}
	if !k.smaller.want(smallerWanted{client: client, dir: dir, person: person, header: header}, k.now()) {
		return
	}

	ctx, running := k.begin()
	if !running {
		// Nothing is served any more either: the next start begins anew.
		k.smaller.configured()
		k.smaller.next()

		return
	}
	go func() {
		defer k.pending.Done()

		for {
			wanted, some := k.smaller.next()
			if !some {
				return
			}
			p.safely("making a kept GIF smaller", func() {
				defer k.smaller.done(wanted)
				p.makeSmaller(ctx, wanted)
			})
		}
	}()
}

// makesSmaller is whether client is still the one for the settings as they are,
// and those want GIFs smaller.
func (k *pictureKeeper) makesSmaller(client pictureFetcher) bool {
	k.lock.Lock()
	defer k.lock.Unlock()

	return k.client != nil && k.client == client && k.rulesNow.smaller
}

// makeSmaller is the turn of one GIF.
func (p *Plugin) makeSmaller(ctx context.Context, wanted smallerWanted) {
	k, s := p.pictureKeeper(), p.pictureKeeper().smaller
	if ctx.Err() != nil || !k.makesSmaller(wanted.client) || s.stopped() || !s.hasShare(wanted.person, k.now()) {
		return
	}

	file, header := openKeptPicture(wanted.dir, wanted.header.Key)
	if file == nil {
		return
	}
	defer file.Close()
	if header.Sum != wanted.header.Sum || header.Type != pictureGIF || !header.usable(k.now()) {
		// Another by now, or about to go.
		return
	}

	made, err := s.make(ctx, io.LimitReader(file, header.Bytes))
	now := k.now()
	s.spent.spend("", made.Took.Seconds(), now)
	s.each.spend(wanted.person, made.Took.Seconds(), now)

	s.lock.Lock()
	s.took += made.Took
	s.lock.Unlock()

	again := smallerAgain
	switch {
	case ctx.Err() != nil:
		return
	case errors.Is(err, gifwebp.ErrNoLock):
		s.stop()
		p.API.LogWarn("GIFs from other sites are kept as they are: this machine can't confine the process that would make them smaller",
			"reason", err.Error())

		return
	case errors.Is(err, gifwebp.ErrStopped):
		// It should never be. This one isn't read again, and no other before an
		// admin has been here.
		s.tried.put(wanted.mark(), true, smallerAgain)
		s.stop()
		p.API.LogWarn("The process that reads GIFs was ended because one made it try something it may not. Nothing came of it, and "+
			"no more GIFs are made smaller until the settings for these pictures change or the plugin starts again. Please report this",
			"site", header.Site, "sha256", header.Sum)

		return
	case errors.Is(err, gifwebp.ErrNotNow):
		again = keptPictureAgain
		p.warnMediaOnce("kept-pictures-smaller-not-now", "A GIF from another site could not be made smaller for now",
			"reason", err.Error())
	case err == nil:
		err = k.landSmaller(wanted, *header, made.WebP)
		if err == nil {
			s.lock.Lock()
			s.made, s.from, s.into = s.made+1, s.from+header.Bytes, s.into+int64(len(made.WebP))
			s.lock.Unlock()

			return
		}
		// The copy was renewed or went meanwhile, or the disk took no write: not
		// the same work again at once.
		again = keptPictureAgain
		if !errors.Is(err, errKeepingBusy) {
			p.warnKeptPicture(err)
		}
	}

	s.tried.put(wanted.mark(), true, again)
	if again != smallerAgain {
		return
	}
	s.lock.Lock()
	s.left++
	s.lock.Unlock()
}

// stop is the end of it until the settings change.
func (s *pictureShrinker) stop() {
	s.lock.Lock()
	defer s.lock.Unlock()

	s.none = true
}

func (s *pictureShrinker) stopped() bool {
	s.lock.Lock()
	defer s.lock.Unlock()

	return s.none
}

// sweepSmaller puts large GIFs in the queue that missed their turn, or were
// there before this was switched on. In the order of their names, which are
// hashes, and not of when anybody looked at them, and from anywhere on, so that
// two servers on one disk don't do the same ones. A copy past its time has its
// turn too: that it is asked for again only when somebody looks at it must not
// show.
func (p *Plugin) sweepSmaller() {
	k := p.pictureKeeper()

	k.lock.Lock()
	client, dir := k.client, k.path
	k.lock.Unlock()
	if client == nil || !k.makesSmaller(client) || k.smaller.stopped() {
		return
	}

	pictures, err := scanPictures(dir)
	if err != nil {
		return
	}
	begin := rand.IntN(len(pictures) + 1)
	for _, picture := range slices.Concat(pictures[begin:], pictures[:begin]) {
		if !k.smaller.hasShare("", k.now()) {
			return
		}
		if picture.size < keptPictureHead+minGIFMadeSmaller {
			continue
		}
		if header, err := keptHeaderAt(filepath.Join(dir, picture.name), picture.name); err == nil && header.usable(k.now()) {
			p.wantSmaller(client, dir, "", *header)
		}
	}
}

// landSmaller puts webp in the place of the copy that has header.
func (k *pictureKeeper) landSmaller(wanted smallerWanted, header keptPictureHeader, webp []byte) error {
	temp, path, err := createClipTemp(wanted.dir, "kept", mediaDiskExt)
	if err != nil {
		return err
	}
	landed := false
	defer func() {
		_ = temp.Close()
		if !landed {
			_ = os.Remove(path)
		}
	}()
	if _, err := temp.WriteAt(webp, keptPictureHead); err != nil {
		return err
	}

	over, sum := header, sha256.Sum256(webp)
	header.Was = &keptPictureWas{Bytes: header.Bytes, Sum: header.Sum}
	header.Type, header.Bytes, header.Sum = pictureSmaller, int64(len(webp)), hex.EncodeToString(sum[:])
	if err := k.land(wanted.client, wanted.dir, temp, path, header, &over); err != nil {
		return err
	}
	landed = true

	return nil
}

// tellSmaller says once an hour in the log what became of the GIFs since, while
// there is something to say: this is a test, and that is what it is for.
func (p *Plugin) tellSmaller() {
	s := p.pictureKeeper().smaller

	s.lock.Lock()
	made, left, from, into, took := s.made, s.left, s.from, s.into, s.took
	s.made, s.left, s.from, s.into, s.took = 0, 0, 0, 0, 0
	s.lock.Unlock()

	if made+left > 0 {
		p.API.LogInfo("Kept GIFs were made smaller", "gifs", made, "left_as_they_were", left,
			"kilobytes_before", from>>10, "kilobytes_after", into>>10,
			"processor_seconds", int(took.Round(time.Second)/time.Second))
	}
}
