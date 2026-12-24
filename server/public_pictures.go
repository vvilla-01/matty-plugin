package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The pictures anybody may ask for: the artwork (brand.go) and the pictures on
// announcements' cards (announce_api.go). A stylesheet, the App Bar and every
// Mattermost app draw them, so they are served with no session.
//
// A picture is read whole from the store once and then answered from memory,
// for keptPictureTTL or keptAnnouncePicTTL. The memory they take together is
// bounded, and past it the one used least recently goes. Its ETag is kept
// beside it, and for many more pictures than fit, so that "not modified" needs
// no picture in hand. Everybody who asks for a picture while it is being read
// shares that read. An address with no picture behind it is a read that finds
// nothing, and nothing is kept for it.
//
// No more than maxPictureReads pictures of announcements are read at once. The
// next ones wait their turn, maxPicturesWaiting of them at most and none for
// longer than pictureReadWait, and one whose turn does not come is answered 503
// (errPicturesBusy). The artwork, of which there are three pieces, takes no
// turns, so it never waits for an announcement's picture.
//
// A change shows on every node as soon as the store has it, because every
// answer first looks at one small value there, the revision, which an upload
// or a removal writes anew. What was kept under the last revision is never
// used under the next.

const (
	// kvPicturesRevision holds what the last change was: a random id and, for
	// a piece of artwork, its key and its new ETag. Written over, never deleted.
	kvPicturesRevision = "pictures_revision"

	// How long a piece of artwork and an announcement's picture are answered
	// from memory before they are read again. Only for a change that did not
	// reach the revision: one that did shows at once. What is at an
	// announcement's address never changes, only goes.
	keptPictureTTL     = brandArtworkTTL
	keptAnnouncePicTTL = 24 * time.Hour

	// How long a piece of artwork is kept when it is not what the revision says
	// the last change left (see keepFor).
	unsettledPictureTTL = time.Second

	// What all the kept pictures may take, and how many of them there may be.
	keptPictureBytes = 16 << 20
	keptPictureItems = 256

	// How many pictures' ETags are kept, a few hundred bytes each.
	keptPictureETags = 4096

	// How many announcements' pictures are read from the store at once, how
	// many more may wait for their turn, and for how long.
	maxPictureReads    = 4
	maxPicturesWaiting = 100
	pictureReadWait    = 2 * time.Second
)

// errPicturesBusy is an announcement's picture whose turn to be read did not
// come.
var errPicturesBusy = errors.New("too many pictures are being read")

// publicPicture is one kept picture. One with no data stands for a value in
// the store that is not a picture, so that it is not read again for every
// request either.
type publicPicture struct {
	storedBrand
	etag string
}

// publicPictures is what this node keeps of them.
type publicPictures struct {
	kept    *memoryCache[*publicPicture]
	etags   *memoryCache[string]
	flights flightGroup

	// The turns of announcements' pictures: a place for each being read, and
	// one for each waiting, which it does for readWait.
	reading  chan struct{}
	waiting  chan struct{}
	readWait time.Duration

	// changes counts the changes made on this node, so that each shows here at
	// once even when the revision could not be written.
	changes atomic.Int64

	lock    sync.Mutex
	next    *revisionLook // whoever asks now waits for this one
	looking sync.Mutex    // held while the revision is read
}

// picturesAt is the state of the pictures one answer is for.
type picturesAt struct {
	name    string // what everything kept is kept under, before its key
	changed string // the key of the artwork the last change was to, if it was one
	etag    string // and its ETag since, "" for one removed
}

// revisionLook is one read of the revision, and everybody waiting for it.
type revisionLook struct {
	done chan struct{}
	at   picturesAt
	ok   bool
}

func (p *Plugin) publicPictures() *publicPictures {
	p.publicPicturesOnce.Do(func() {
		p.publicPicturesState = &publicPictures{
			kept: newMemoryCache(keptPictureItems, keptPictureBytes, func(picture *publicPicture) int {
				return len(picture.Data)
			}),
			etags:    newMemoryCache[string](keptPictureETags, 0, nil),
			reading:  make(chan struct{}, maxPictureReads),
			waiting:  make(chan struct{}, maxPicturesWaiting),
			readWait: pictureReadWait,
		}
	})

	return p.publicPicturesState
}

// takeTurn waits until one more announcement's picture may be read, and
// answers with what to call when it has been. errPicturesBusy when as many
// wait as may, or when it has waited for readWait.
func (s *publicPictures) takeTurn() (done func(), err error) {
	done = func() { <-s.reading }

	select {
	case s.reading <- struct{}{}:
		return done, nil
	default:
	}

	select {
	case s.waiting <- struct{}{}:
		defer func() { <-s.waiting }()
	default:
		return nil, errPicturesBusy
	}

	timer := time.NewTimer(s.readWait)
	defer timer.Stop()
	select {
	case s.reading <- struct{}{}:
		return done, nil
	case <-timer.C:
		return nil, errPicturesBusy
	}
}

// picturesNow is the state of the pictures in the store. ok is false when the
// store does not answer.
//
// One look runs at a time however many ask, and whoever comes while it runs
// waits for the next one, which they all share: an answer from a look that
// began before they asked could miss a change they have been told of.
func (p *Plugin) picturesNow() (picturesAt, bool) {
	s := p.publicPictures()

	s.lock.Lock()
	look := s.next
	if look != nil {
		s.lock.Unlock()
		<-look.done

		return look.at, look.ok
	}
	look = &revisionLook{done: make(chan struct{})}
	s.next = look
	s.lock.Unlock()

	// Released however the look ends, so nobody waits for ever.
	defer close(look.done)
	s.looking.Lock()
	defer s.looking.Unlock()

	s.lock.Lock()
	s.next = nil
	s.lock.Unlock()

	changes := s.changes.Load()
	revision, appErr := p.API.KVGet(kvPicturesRevision)
	if appErr != nil {
		return look.at, false
	}

	look.at = picturesAt{name: fmt.Sprintf("%d %s ", changes, revision)}
	if change := strings.Fields(string(revision)); len(change) > 1 {
		look.at.changed = change[1]
		if len(change) > 2 {
			look.at.etag = change[2]
		}
	}
	look.ok = true

	return look.at, true
}

// publicPicturesChanged forgets every picture kept here, and has every other
// node of a cluster do the same at its next answer. Called once the store holds
// the change. For a piece of artwork, key is where it is kept and etag its new
// ETag, "" when it was removed; for anything else both are "".
func (p *Plugin) publicPicturesChanged(key, etag string) {
	s := p.publicPictures()
	s.changes.Add(1)
	s.kept.clear()
	s.etags.clear()

	revision := strings.TrimSpace(newID() + " " + key + " " + etag)
	if appErr := p.API.KVSet(kvPicturesRevision, []byte(revision)); appErr != nil {
		p.API.LogWarn("Could not note that a picture changed; the other nodes of a cluster follow when they next read it: within a minute for the artwork, a day for an announcement's",
			"error", appErr.Error())
	}
}

// pictureLoader reads one picture from the store. found is whether there is
// anything there, and stored is nil when that is no picture. An error is a
// picture that was not read, for want of a turn.
type pictureLoader func() (stored *storedBrand, found bool, err error)

// publicPicture is the picture stored under key, or nil when there is none.
func (p *Plugin) publicPicture(key string, load pictureLoader) *publicPicture {
	at, ok := p.picturesNow()
	if !ok {
		return nil
	}
	picture, _ := p.publicPictureAt(context.Background(), at, key, load)

	return picture
}

// publicPictureAt is publicPicture for a state of the pictures already looked
// up. An error is a picture that was not read, or an asker who is gone.
func (p *Plugin) publicPictureAt(ctx context.Context, at picturesAt, key string, load pictureLoader) (*publicPicture, error) {
	s := p.publicPictures()
	name := at.name + key

	picture, held := s.kept.get(name)
	if !held {
		// On its own, so that one asker who goes takes the picture from none of
		// the others.
		read, err := s.flights.doDetached(ctx, p.API, "a picture anybody may ask for", name, func() (any, error) {
			if picture, held := s.kept.get(name); held {
				return picture, nil
			}

			stored, found, err := load()
			if err != nil || !found {
				return nil, err
			}
			picture := &publicPicture{}
			if stored != nil {
				picture.storedBrand, picture.etag = *stored, imageETag(stored.Data)
			}

			s.keepPicture(at, key, picture)

			return picture, nil
		})
		if err != nil {
			return nil, err
		}
		picture, _ = read.(*publicPicture)
	}

	if picture == nil || len(picture.Data) == 0 {
		return nil, nil
	}

	return picture, nil
}

// keepPicture keeps what was just read under key.
func (s *publicPictures) keepPicture(at picturesAt, key string, picture *publicPicture) {
	ttl := at.keepFor(key, picture.etag)
	s.kept.put(at.name+key, picture, ttl)
	s.etags.put(at.name+key, picture.etag, ttl)
}

// keepFor is how long what was just read under key holds, etag being its ETag,
// or "" for no picture.
//
// Mattermost may read a copy of its database that is a moment behind the one it
// writes to. So artwork that is not what the last change left is the answer for
// now, and is read again a second later. No sooner, because it stays so when
// the change after that one went unnoted, as an older version's would.
func (at picturesAt) keepFor(key, etag string) time.Duration {
	if key == at.changed && etag != at.etag {
		return unsettledPictureTTL
	}
	if strings.HasPrefix(key, kvAnnounceImagePrefix) {
		return keptAnnouncePicTTL
	}

	return keptPictureTTL
}

// servePublicPicture answers with the picture stored under key, or with 503
// when it was not read. When there is none it answers nothing and returns
// false, for the caller to say what then.
func (p *Plugin) servePublicPicture(w http.ResponseWriter, r *http.Request, key, cacheControl string, load pictureLoader) bool {
	at, ok := p.picturesNow()
	if !ok {
		return false
	}

	// The ETag alone is enough to say that nothing has changed.
	if etag, held := p.publicPictures().etags.get(at.name + key); held && etag != "" && r.Header.Get("If-None-Match") == etag {
		writeImageAs(w, r, "", etag, nil, cacheControl)
		return true
	}

	picture, err := p.publicPictureAt(r.Context(), at, key, load)
	if err != nil {
		// Only true now, so nobody keeps it.
		w.Header().Set("Cache-Control", "no-store")
		writeError(w, http.StatusServiceUnavailable, "This picture can't be shown right now. Try again in a moment.")

		return true
	}
	if picture == nil {
		return false
	}
	writeImageAs(w, r, picture.ContentType, picture.etag, picture.Data, cacheControl)

	return true
}
