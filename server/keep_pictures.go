package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vvilla-01/matty-plugin/server/picclean"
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
//     each site, and for the server (keptPicturesPerPerson and on, below), and
//     what a person has left is looked at before whether there is a copy, so
//     that somebody with nothing left can't ask what others have looked at;
//   - what is kept is bounded in bytes and number, is served with headers that
//     let it be nothing but a picture, and is never decoded here;
//   - what is kept is the picture alone, without what else its file said of who
//     made it, where and when (picclean), under a name that says nothing either,
//     and a browser saves it under another such name (keep_pictures_names.go);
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
	// before it asks whether that still stands. Always the same: what is left
	// of a copy's time would say when it was first looked at.
	keptPictureInBrowser = time.Hour

	// keptPictureWait is how long a request waits for a picture that is
	// being fetched. The fetch goes on, for whoever asks next.
	keptPictureWait = 8 * time.Second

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
	keptPicturesLookAgain = time.Minute
	keptPicturesStopWait  = 2 * time.Second
)

// What fetching may cost. Giving a person again what they were given before
// costs no more than one of Mattermost's own files, and is not metered.
const (
	// Pictures new to one person that they may ask for in a minute, whether or
	// not there is a copy, and mebibytes fetched for them in an hour.
	keptPicturesPerPerson   = 240
	keptPicturesMiBAnHour   = 512
	keptPicturesMiBLeast    = 0.25 // what one counts as, however small
	keptPicturesFromOneSite = 300  // in a minute, everybody together, by who owns the site's name

	// Fetches at one time: in all, for one person, from one site. One person
	// can hold neither all of a site's nor all of the server's.
	keptPicturesAtOnce        = 32
	keptPicturesAtOncePerson  = 6
	keptPicturesAtOncePerSite = 8

	// How many may wait for their turn, and how long one does: long enough
	// that what one person asked for is fetched, however slow the others of
	// theirs are, but for GIFs of GIPHY's that take two requests each
	// (fetchSmallest). And how many one person may have asked for and not got.
	keptPicturesQueue         = 512
	keptPicturesQueueWait     = 2 * time.Minute
	keptPicturesPendingPerson = 24
)

const (
	keptPictureNoneText = "There is no copy of that picture here."
	keptPictureBusyText = "Too many pictures are being fetched right now."

	keptPicturesUnsureText = "None of the names in the settings leads to a public address, as seen from this server, " +
		"so its own can't be told from anybody else's. If it has one, add that address to Sites to leave alone: " +
		"see \"Pictures from other sites\" in docs/security.md"
	keptPicturesStuckText = "No pictures are being fetched from other sites, because one of this server's own names can't be looked up"
	keptPicturesBadText   = "Some of Sites to leave alone is neither a site nor an address and is not used"

	// How much of what could not be read there the log quotes.
	keptPicturesUnreadTold   = 10
	keptPicturesUnreadQuoted = 60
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
	Fetch(ctx context.Context, address picfetch.Address, held picfetch.Asking, into picclean.File) (picfetch.Picture, error)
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
	lookAt  time.Time // not before then is a directory tried again that took no write
	ctx     context.Context
	cancel  context.CancelFunc
	job     clipsJob

	// What the copies are called, once the secret for it has been read: why it
	// could not be, and not before when that is tried again.
	names        *keptNames
	namesProblem string
	namesAgain   time.Time

	// From the settings: what fetches, nil while the setting is off, the
	// sites left alone, the room there is, and which settings that was for.
	client   pictureFetcher
	except   picfetch.Except
	maxBytes int64
	rules    string

	// What of the list of sites could not be read, and what of that the log has
	// said.
	unread, unreadTold string

	// What the directory held when it was last counted, and what was added
	// since. Another node's additions are only seen by the next count.
	counted bool
	entries int
	bytes   int64

	// Whose turn it is to go through the messages for what still shows a copy
	// (keep_pictures_unused.go).
	looking chan struct{}

	// One rename, tidy or clearing at a time.
	writes  sync.Mutex
	pending sync.WaitGroup

	flights flightGroup
	misses  *memoryCache[bool]
	given   *givenPictures // what each person was given
	fetched *givenPictures // and what was fetched for them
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
	shown      func(*Plugin) (shownTexts, error)
}

func (p *Plugin) pictureKeeper() *pictureKeeper {
	p.keeperOnce.Do(func() {
		p.keeperState = &pictureKeeper{
			misses:     newMemoryCache[bool](keptPictureMisses, 0, nil),
			given:      newGivenPictures(keptPicturesGiven),
			fetched:    newGivenPictures(keptPicturesGiven),
			gate:       newPictureGate(keptPicturesAtOnce, keptPicturesAtOncePerson, keptPicturesAtOncePerSite, keptPicturesQueue, keptPicturesPendingPerson),
			people:     newRateLimiter(keptPicturesPerPerson, time.Minute),
			hourly:     newRateLimiter(keptPicturesMiBAnHour, time.Hour),
			sites:      newRateLimiter(keptPicturesFromOneSite, time.Minute),
			looking:    make(chan struct{}, 1),
			maxEntries: maxKeptPictures,
			now:        time.Now,
			freeSpace:  freeBytes,
			every:      everyClipsInterval,
			newClient:  func(options picfetch.Options) pictureFetcher { return picfetch.New(options) },
			shown:      (*Plugin).shownSQL,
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
	k.started, k.path, k.problem, k.ready, k.told, k.lookAt = true, path, problem, false, false, time.Time{}
	k.ctx, k.cancel = ctx, cancel
	k.client, k.rules, k.counted = nil, "", false
	k.lock.Unlock()

	p.keptPicturesConfigured(p.getConfiguration())

	job := k.every(keptPicturesTidyEvery, func() {
		p.safely("tidying the kept pictures", func() { p.tidyPictureKeeper() })
		p.safely("looking for kept pictures that nothing shows", func() { p.keptPicturesUnusedDue(ctx) })
	})
	k.lock.Lock()
	k.job = job
	k.lock.Unlock()
}

// stopKeptPictures ends the job and the fetches under way, and waits a moment for
// them to put away what they were writing.
func (p *Plugin) stopKeptPictures() {
	k := p.pictureKeeper()

	k.lock.Lock()
	job, cancel := k.job, k.cancel
	k.started, k.job, k.cancel, k.client = false, nil, nil, nil
	k.lock.Unlock()

	if cancel != nil {
		cancel()
	}

	// The job can be waiting for the database, which may never answer.
	done := make(chan struct{})
	go func() {
		defer close(done)
		if job != nil {
			_ = job.Close()
		}
		k.pending.Wait()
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
// change.
//
// Switched off, every copy goes. A site added to the list has its copies
// removed too, and less room is made to be enough.
func (p *Plugin) keptPicturesConfigured(cfg *configuration) {
	k := p.pictureKeeper()

	except, _ := picfetch.ParseExcept(cfg.KeepPicturesExcept)
	own := p.ownHosts(cfg)
	rules := strings.Join([]string{
		strconv.FormatBool(cfg.KeepPictures), strconv.FormatInt(cfg.keptPicturesBytes(), 10),
		except.String(), "", strings.Join(own, " "),
	}, "\n")

	k.lock.Lock()
	if !k.started {
		k.lock.Unlock()
		return
	}
	unread := ""
	if cfg.KeepPictures {
		unread = k.unread
	}
	tell := unread != "" && unread != k.unreadTold
	k.unreadTold = unread
	changed := rules != k.rules
	if changed {
		k.rules, k.except, k.maxBytes, k.client = rules, except, cfg.keptPicturesBytes(), nil
		if cfg.KeepPictures {
			k.client = k.newClient(picfetch.Options{
				Except: except.Sites, Networks: except.Networks, Own: own, MaxBytes: maxKeptPictureBytes,
				Unsure: sync.OnceFunc(func() { p.API.LogWarn(keptPicturesUnsureText) }),
				Stuck:  func(name string) { p.warnMediaOnce("kept-pictures-stuck "+name, keptPicturesStuckText, "name", name) },
			})
		}
		k.pending.Add(1)
	}
	k.lock.Unlock()

	if tell {
		p.API.LogWarn(keptPicturesBadText, "typed", unread)
	}
	if changed {
		// Here, and not only once somebody asks: whoever asks meanwhile is told
		// that there are no copies.
		p.readKeptNames()

		// What failed under the old rules may not under the new.
		k.misses.clear()
		go func() {
			defer k.pending.Done()
			p.safely("tidying the kept pictures", p.tidyPictureKeeper)
		}()
	}
}

// noteUnread keeps what of the list of sites could not be read, for the log of
// the next keptPicturesConfigured: by name, because a line that is left out is a
// place that is not kept away from.
func (k *pictureKeeper) noteUnread(typed []string) {
	quoted := []string{}
	for _, text := range typed[:min(len(typed), keptPicturesUnreadTold)] {
		if short := []rune(text); len(short) > keptPicturesUnreadQuoted {
			text = string(short[:keptPicturesUnreadQuoted]) + "…"
		}
		quoted = append(quoted, strconv.Quote(text))
	}
	if more := len(typed) - len(quoted); more > 0 {
		quoted = append(quoted, "and "+strconv.Itoa(more)+" more")
	}

	k.lock.Lock()
	defer k.lock.Unlock()
	k.unread = strings.Join(quoted, ", ")
}

// ownHosts is every name this server and what stands beside it is known by.
// Nothing at them, or where they lead, is fetched as somebody's picture, and a
// push server that is not listed is held to port 443 where they lead
// (pushRulesNow). The voice addresses matter most where the others lead to a
// service in front of this server: voice can't go through one, so they are the
// server's own.
func (p *Plugin) ownHosts(cfg *configuration) []string {
	addresses := []string{cfg.BroadcastBoxURL, cfg.PublicSiteURL, cfg.WhipURL}
	if server := p.API.GetConfig(); server != nil {
		for _, address := range []*string{server.ServiceSettings.SiteURL, server.ServiceSettings.WebsocketURL} {
			if address != nil {
				addresses = append(addresses, *address)
			}
		}
	}

	hosts := []string{}
	for _, address := range addresses {
		if parsed, err := url.Parse(strings.TrimSpace(address)); err == nil && parsed.Hostname() != "" {
			hosts = append(hosts, strings.ToLower(parsed.Hostname()))
		}
	}
	for _, address := range append(cfg.voiceTalkAddresses(), cfg.voiceServerName()) {
		if host, _, err := net.SplitHostPort(address); err == nil {
			address = host
		}
		if address != "" {
			hosts = append(hosts, strings.ToLower(address))
		}
	}
	slices.Sort(hosts)

	return slices.Compact(hosts)
}

// tidyPictureKeeper removes what may no longer be kept, or everything while
// the setting is off.
func (p *Plugin) tidyPictureKeeper() {
	k := p.pictureKeeper()
	p.readKeptNames()

	k.writes.Lock()
	defer k.writes.Unlock()

	k.lock.Lock()
	dir, on, except, maxBytes := k.path, k.client != nil, k.except, k.maxBytes
	started, names := k.started, k.names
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
	if names == nil {
		// Which file is a copy, and of what, can't be told.
		return
	}
	entries, bytes, err := tidyKeptPictures(keptPlace{dir: dir, names: names}, now, except, maxBytes, k.maxEntries)
	k.count(entries, bytes, err)
}

// count takes what a tidy found. One that could not look has found nothing
// out, and nothing is added until one can.
func (k *pictureKeeper) count(entries int, bytes int64, err error) {
	k.lock.Lock()
	defer k.lock.Unlock()

	k.counted, k.entries, k.bytes = err == nil, entries, bytes
}

// keptPicturesInUse is what fetches and where to, or nil while there is nothing to be had:
// the setting is off, or there is no directory that takes a write or no secret to
// name the copies with, which the log then says once.
func (p *Plugin) keptPicturesInUse() (pictureFetcher, keptPlace) {
	k := p.pictureKeeper()
	p.readKeptNames()

	client, at, problem, tell := k.prepare()
	if tell {
		p.API.LogWarn("Copies of pictures from other sites are switched on but can't be kept", "reason", problem)
	}
	if problem != "" {
		return nil, keptPlace{}
	}

	return client, at
}

func (k *pictureKeeper) prepare() (client pictureFetcher, at keptPlace, problem string, tell bool) {
	k.lock.Lock()
	defer k.lock.Unlock()

	if !k.started || k.client == nil || k.names == nil && k.namesProblem == "" {
		return nil, keptPlace{}, "", false
	}
	problem = k.problem
	if problem == "" {
		problem = k.namesProblem
	}
	if problem == "" && !k.ready {
		// Tried again after a while: it can be a disk that was full, or the
		// clearing of the copies as the setting went off and on.
		now := k.now()
		if now.Before(k.lookAt) {
			return nil, keptPlace{}, "the directory took no write a moment ago", false
		}
		if err := prepareMediaDir(k.path); err != nil {
			problem, k.lookAt = k.path+" will not take a write: "+err.Error(), now.Add(keptPicturesLookAgain)
		} else {
			k.ready = true
		}
	}
	tell = problem != "" && !k.told
	k.told = k.told || tell

	return k.client, keptPlace{dir: k.path, names: k.names}, problem, tell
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

	return &picturesWord{Except: append([]string{}, k.except.Sites...)}
}

// handleKeptPicture answers GET /api/v1/picture?url=.
func (p *Plugin) handleKeptPicture(w http.ResponseWriter, r *http.Request, userID string) {
	client, at := p.keptPicturesInUse()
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

	k := p.pictureKeeper()
	address, err := picfetch.ParseAddress(r.URL.Query().Get("url"))
	if err != nil || k.leavesAlone(address) {
		refuseKeptPicture(w, nil)
		return
	}
	key := address.Key()

	// What this person may still ask for, before anything that is nobody's to
	// know: whether the name is one of this server's own, whether somebody else
	// has asked for the same, whether that failed, and how long any of it takes
	// to find.
	var place *pendingPicture
	seen := k.given.has(userID, key)
	if !seen {
		if place = k.admit(userID); place == nil {
			refuseKeptPicture(w, errKeepingBusy)
			return
		}
	}
	if !client.Asks(address) {
		place.leave()
		refuseKeptPicture(w, nil)
		return
	}

	file, header := k.held(at, key)
	if file != nil && !k.fetched.has(userID, key) {
		markKeptPictureUsed(file, k.now())
	}
	switch {
	case file == nil:
		if _, missed := k.misses.get(key); missed {
			place.leave()
			refuseKeptPicture(w, nil)
			return
		}
		if place == nil {
			if place = k.admit(userID); place == nil {
				refuseKeptPicture(w, errKeepingBusy)
				return
			}
		}
		if err := p.fetchFor(r.Context(), client, at, address, userID, place); err != nil {
			refuseKeptPicture(w, err)
			return
		}
		if file, header = k.held(at, key); file == nil {
			refuseKeptPicture(w, nil)
			return
		}

	case !header.fresh(k.now()):
		// Served as it is, and its site asked behind it.
		p.askAgain(client, at, address, userID, *header)
	}
	defer file.Close()

	place.leave()
	k.given.put(userID, key)
	writeKeptPicture(w, r, file, header, at.names.save(key, header.Type))
}

// fetchFor fetches a picture there is no copy of, for person. The fetch can
// outlast the wait for it, and place goes with it.
func (p *Plugin) fetchFor(ctx context.Context, client pictureFetcher, at keptPlace, address picfetch.Address, person string, place *pendingPicture) error {
	ctx, cancel := context.WithTimeout(ctx, keptPictureWait)
	defer cancel()

	// The place is the fetch's or this request's to give back, whichever is
	// first to say so. A request that was gone before its fetch began has
	// taken the fetch with it.
	var whose atomic.Int32
	const fetches, request = 1, 2
	_, err := p.pictureKeeper().flights.doDetached(ctx, p.API, "fetching a picture to keep", person+"/"+address.Key(), func() (any, error) {
		if !whose.CompareAndSwap(0, fetches) {
			return nil, errKeepingBusy
		}
		defer place.leave()

		return nil, p.fetchKeptPicture(client, at, address, person, nil)
	})
	if whose.CompareAndSwap(0, request) {
		place.leave()
	}

	return err
}

// admit is a place for one more picture that is new to person, or that has to
// be fetched for them, or nil when they have asked for enough.
func (k *pictureKeeper) admit(person string) *pendingPicture {
	place := k.gate.knock(person)
	if place != nil && !k.mayAsk(person) {
		place.leave()
		return nil
	}

	return place
}

// leavesAlone is whether address is at a site on the list, which is no secret:
// /access tells it to everybody.
func (k *pictureKeeper) leavesAlone(address picfetch.Address) bool {
	k.lock.Lock()
	defer k.lock.Unlock()

	return k.except.Sites.Has(address.Host())
}

// uses is whether client is still the one for the settings as they are.
func (k *pictureKeeper) uses(client pictureFetcher) bool {
	k.lock.Lock()
	defer k.lock.Unlock()

	return k.client == client
}

// mayAsk takes one picture from what person may ask for just now, or is false
// when nothing is left of it.
func (k *pictureKeeper) mayAsk(person string) bool {
	now := k.now()

	return k.hourly.wait(person, now) == 0 && k.people.allowAt(person, now)
}

// askAgain asks a picture's site in the background whether the copy still
// stands, once in keptPictureAgain however many people are looking, for person,
// whose allowance it takes from. Somebody with none left leaves it to the next.
func (p *Plugin) askAgain(client pictureFetcher, at keptPlace, address picfetch.Address, person string, known keptPictureHeader) {
	k := p.pictureKeeper()

	mark := "again/" + address.Key()
	if _, asked := k.misses.get(mark); asked || !k.mayAsk(person) {
		return
	}
	k.misses.put(mark, true, keptPictureAgain)

	_, running := k.begin()
	if !running {
		return
	}
	go func() {
		defer k.pending.Done()

		p.safely("asking whether a kept picture still stands", func() {
			if err := p.fetchKeptPicture(client, at, address, person, &known); errors.Is(err, errKeepingBusy) {
				k.misses.put(mark, true, keptPictureRetry)
			}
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

// held is a copy that may be served, opened, or nil.
func (k *pictureKeeper) held(at keptPlace, key string) (*os.File, *keptPictureHeader) {
	file, header := openKeptPicture(at, key)
	if file == nil {
		return nil, nil
	}

	now := k.now()
	if !header.usable(now) {
		_ = file.Close()
		return nil, nil
	}

	return file, header
}

// writeKeptPicture sends a copy as what it is and nothing else: its kind is
// the one its bytes have, a browser is told not to guess, to run nothing, and
// to give it to no other site's page. And to save it as name, if it does.
func writeKeptPicture(w http.ResponseWriter, r *http.Request, file *os.File, header *keptPictureHeader, name string) {
	h := w.Header()
	h.Set("ETag", header.etag())
	h.Set("Cache-Control", "private, max-age="+strconv.Itoa(int(keptPictureInBrowser/time.Second)))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")

	// For whoever wants to see where a picture came from (docs/pictures.md).
	h.Set("X-Matty-Picture", "copy")

	// Also where nothing changed: a browser can have it from before there were
	// such names.
	h.Set("Content-Disposition", `inline; filename="`+name+`"`)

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

// fetchKeptPicture fetches one picture and puts its copy in place, or, with
// known, asks its site whether the copy that is held still stands: for person,
// who mayAsk, whose turn it waits for, and whose bytes they are. Somebody else
// who asks for the same waits for a turn of their own, so nobody waits for that
// of a person who has asked for much. Whoever's comes first fetches it for all
// of them, in one place.
func (p *Plugin) fetchKeptPicture(client pictureFetcher, at keptPlace, address picfetch.Address, person string, known *keptPictureHeader) error {
	k := p.pictureKeeper()

	ctx, running := k.begin()
	if !running {
		return errKeepingBusy
	}
	defer k.pending.Done()

	wait := keptPicturesQueueWait
	if known != nil {
		wait = 0
	}
	fetch, mine := k.gate.enter(ctx, person, address.Owner(), address.Key(), wait)
	if fetch == nil {
		return errKeepingBusy
	}
	if !mine {
		<-fetch.done
		return fetch.err
	}

	// What the others are told however this ends.
	fetch.err = errMediaPanicked
	defer k.gate.leave(fetch)

	// The settings can have changed while it waited.
	if !k.uses(client) {
		fetch.err = errKeepingBusy
		return fetch.err
	}
	fetch.err = p.fetchKeptPictureNow(ctx, client, at, address, person, known)

	return fetch.err
}

// fetchKeptPictureNow is fetchKeptPicture once it has its turn. A failure is
// remembered for a while.
func (p *Plugin) fetchKeptPictureNow(ctx context.Context, client pictureFetcher, at keptPlace, address picfetch.Address, person string, known *keptPictureHeader) error {
	k := p.pictureKeeper()
	key := address.Key()

	if known == nil {
		// Another node, or somebody whose turn came first.
		if file, _ := k.held(at, key); file != nil {
			return file.Close()
		}
		if _, missed := k.misses.get(key); missed {
			return picfetch.ErrUnavailable
		}
	}

	if !k.sites.allowAt(address.Owner(), k.now()) {
		return errKeepingBusy
	}
	if !k.roomToFetch(at.dir) {
		p.warnMediaOnce("kept-pictures-full",
			"No more pictures from other sites are being kept because the disk is nearly full", "directory", at.dir)

		return errKeepingBusy
	}

	temp, path, err := createClipTemp(at.dir, "kept", mediaDiskExt)
	if err != nil {
		// Such as when somebody has removed the directory: made anew for the
		// next one.
		k.lock.Lock()
		k.ready = false
		k.lock.Unlock()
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

	// What it costs is what came over the network, or, for one that is still
	// the same, what is copied on the disk for its new dates.
	picture, err := k.fetchSmallest(ctx, client, address, known, temp)
	cost := picture.Read
	if picture.Same && known != nil {
		cost = max(cost, known.Bytes)
	}
	k.hourly.spend(person, max(float64(cost)/(1<<20), keptPicturesMiBLeast), k.now())
	if err != nil {
		if ctx.Err() == nil && !errors.Is(err, errKeepingBusy) {
			k.missed(at, key, err, known != nil)
		}

		return err
	}

	now := k.now()
	uses := []string{}
	for _, use := range address.Uses() {
		uses = append(uses, use.String())
	}
	header := keptPictureHeader{
		Key: key, Uses: uses, Site: address.Host(), Via: picture.Via, Reached: picture.Reached, Type: picture.Type,
		At: now.UnixMilli(), Until: now.Add(keptPictureFresh(picture)).UnixMilli(),
		Bytes: picture.Bytes, Sum: hex.EncodeToString(picture.Sum[:]),
		ETag: picture.ETag, Modified: picture.Modified,
	}
	if picture.Same {
		if err := k.sameAgain(at, temp, &header, known); err != nil {
			return errKeepingBusy
		}
	}

	// Before anybody can see the copy: their own next look is not another's.
	if known == nil {
		k.fetched.put(person, key)
	}
	if err := k.land(client, at, temp, path, header); err != nil {
		if !errors.Is(err, errKeepingBusy) {
			p.warnKeptPicture(err)
		}

		return errKeepingBusy
	}
	landed = true

	return nil
}

// fetchSmallest fetches the picture at address into temp, behind the room for
// its header: from where its site has it as a WebP that moves, if that is known,
// and from address itself when there is none after all. A site that can't be
// reached is not asked twice, and a WebP that is held is not given up for the
// GIF before its site says that it has to go.
func (k *pictureKeeper) fetchSmallest(ctx context.Context, client pictureFetcher, address picfetch.Address, known *keptPictureHeader, temp *os.File) (picfetch.Picture, error) {
	webp, has := address.WebP()
	if !has {
		return client.Fetch(ctx, address, askingFor(known, ""), io.NewOffsetWriter(temp, keptPictureHead))
	}

	held := known != nil && known.Type == "image/webp"
	picture, err := client.Fetch(ctx, webp, askingFor(known, "image/webp"), io.NewOffsetWriter(temp, keptPictureHead))
	if err == nil && (picture.Same || picture.Moves) {
		return picture, nil
	}
	if errors.Is(err, picfetch.ErrUnavailable) && (held || !errors.Is(err, picfetch.ErrOddAnswer)) {
		return picture, err
	}

	// The settings can have changed in the meantime.
	read, withdrawn := picture.Read, errors.Is(err, picfetch.ErrGone) || errors.Is(err, picfetch.ErrNotForKeeping)
	if !k.uses(client) {
		return picfetch.Picture{Read: read}, errKeepingBusy
	}
	if err := temp.Truncate(keptPictureHead); err != nil {
		return picfetch.Picture{Read: read}, errKeepingBusy
	}
	second, secondErr := client.Fetch(ctx, address, askingFor(known, "image/gif"), io.NewOffsetWriter(temp, keptPictureHead))
	second.Read += read
	if secondErr != nil && withdrawn && held {
		// What its site says of the one that is held, which has to go.
		return second, err
	}

	return second, secondErr
}

// askingFor is what is held of a picture, for its site to say "that one still",
// if that is of kind, "" for any.
func askingFor(known *keptPictureHeader, kind string) picfetch.Asking {
	if known == nil || kind != "" && known.Type != kind {
		return picfetch.Asking{}
	}

	return picfetch.Asking{ETag: known.ETag, Modified: known.Modified}
}

func (p *Plugin) warnKeptPicture(err error) {
	p.warnMediaOnce("kept-pictures", "A copy of a picture from another site could not be kept", "error", err.Error())
}

// keptPictureFresh is how long a picture just fetched is believed: as its site
// says, and no longer than what led there does. One that may have been cut short
// is asked for again as soon as any.
func keptPictureFresh(picture picfetch.Picture) time.Duration {
	if picture.NoEnd {
		return keptPictureShortest
	}

	fresh := keptPictureUnsaid
	if picture.HasFresh {
		fresh = picture.Fresh
	}
	if picture.HasViaFresh {
		fresh = min(fresh, picture.ViaFresh)
	}

	return min(max(fresh, keptPictureShortest), keptPictureLongest)
}

// missed remembers a fetch that failed. The copy of a picture that its site no
// longer has, or no longer wants kept, goes.
func (k *pictureKeeper) missed(at keptPlace, key string, err error, held bool) {
	gone := errors.Is(err, picfetch.ErrGone)
	unwanted := errors.Is(err, picfetch.ErrNotForKeeping)

	if held {
		if !gone && !unwanted {
			return
		}
		k.writes.Lock()
		dropKeptPicture(at, key)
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
func (k *pictureKeeper) sameAgain(at keptPlace, temp *os.File, header, known *keptPictureHeader) error {
	file, held := openKeptPicture(at, header.Key)
	if file == nil {
		return errKeptPictureTorn
	}
	defer file.Close()

	if held.Sum != known.Sum {
		return errKeptPictureTorn
	}
	copied, err := io.Copy(io.NewOffsetWriter(temp, keptPictureHead), io.LimitReader(file, held.Bytes))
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
func (k *pictureKeeper) land(client pictureFetcher, at keptPlace, temp *os.File, path string, header keptPictureHeader) error {
	block, err := encodeKeptHeader(at.names, header)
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

	k.writes.Lock()
	defer k.writes.Unlock()

	if !k.uses(client) {
		return errKeepingBusy
	}

	// The time it was last looked at: that of the copy it takes the place of,
	// or a while ago (markKeptPictureUsed).
	now := k.now()
	used := now.Add(-keptPictureProbation)

	target := filepath.Join(at.dir, at.names.file(header.Key))
	size, replaced := keptPictureHead+header.Bytes, int64(-1)
	if info, err := os.Lstat(target); err == nil {
		replaced, used = info.Size(), info.ModTime()
	}
	// One that has grown needs room like a new one, and is one.
	if replaced >= 0 && size > replaced {
		if err := os.Remove(target); err != nil {
			return err
		}
		k.lock.Lock()
		k.entries--
		k.bytes -= replaced
		k.lock.Unlock()
		replaced = -1
	}
	if replaced < 0 && !k.makeRoom(at, size, now) {
		return errKeepingBusy
	}
	if err := os.Rename(path, target); err != nil {
		return err
	}
	// Only now: with an old time on it, another node's tidy would take the
	// unfinished file for one that was left behind.
	_ = os.Chtimes(target, used, used)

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
func (k *pictureKeeper) makeRoom(at keptPlace, size int64, now time.Time) bool {
	k.lock.Lock()
	counted, entries, bytes := k.counted, k.entries, k.bytes
	except, maxBytes := k.except, k.maxBytes
	k.lock.Unlock()

	fits := func() bool { return entries+1 <= k.maxEntries && bytes+size <= maxBytes }
	if counted && fits() {
		return true
	}

	entries, bytes, err := tidyKeptPictures(at, now, except,
		max(maxBytes-maxBytes/20-size, 0), max(k.maxEntries-k.maxEntries/20-1, 0))
	k.count(entries, bytes, err)

	return err == nil && fits()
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

// givenPictures is which pictures each person was given lately, or had fetched,
// in hashes and in memory alone: who looked at what is not written down. In two halves: when one is full it
// takes the other's place, and what neither has asked about since is forgotten.
type givenPictures struct {
	lock        sync.Mutex
	most        int
	now, before map[[16]byte]struct{}
}

// keptPicturesGiven is how many one half holds.
const keptPicturesGiven = 30000

func newGivenPictures(most int) *givenPictures {
	return &givenPictures{most: most, now: map[[16]byte]struct{}{}}
}

func givenName(person, key string) (name [16]byte) {
	sum := sha256.Sum256([]byte(person + "\x00" + key))
	copy(name[:], sum[:])

	return name
}

func (g *givenPictures) has(person, key string) bool {
	name := givenName(person, key)

	g.lock.Lock()
	defer g.lock.Unlock()

	if _, found := g.now[name]; found {
		return true
	}
	_, found := g.before[name]

	return found
}

func (g *givenPictures) put(person, key string) {
	name := givenName(person, key)

	g.lock.Lock()
	defer g.lock.Unlock()

	if _, found := g.now[name]; found {
		return
	}
	if len(g.now) >= g.most {
		g.now, g.before = map[[16]byte]struct{}{}, g.now
	}
	g.now[name] = struct{}{}
}

// pictureGate is which fetches are under way, and how many: in all, for each
// person and from each site. The rest wait their turn, and nobody has more than
// pending of them. A picture is fetched once at a time and takes one place,
// however many people wait for it.
type pictureGate struct {
	lock sync.Mutex

	inAll, perPerson, perSite, queue, pending int

	all     int
	waiting int
	people  map[string]int
	sites   map[string]int
	asking  map[string]int
	fetches map[string]*pictureFetch

	// moved is closed, and replaced, whenever a fetch begins or ends.
	moved chan struct{}
}

// pictureFetch is one of them. done is closed once it is over, and err is how
// it went.
type pictureFetch struct {
	person, site, key string

	done chan struct{}
	err  error
}

func newPictureGate(inAll, perPerson, perSite, queue, pending int) *pictureGate {
	return &pictureGate{
		inAll: inAll, perPerson: perPerson, perSite: perSite, queue: queue, pending: pending,
		people: map[string]int{}, sites: map[string]int{}, asking: map[string]int{},
		fetches: map[string]*pictureFetch{}, moved: make(chan struct{}),
	}
}

// pendingPicture is one place among those a person has asked for and not got.
type pendingPicture struct {
	gate   *pictureGate
	person string
	left   sync.Once
}

// leave gives it up, once however often it is called.
func (p *pendingPicture) leave() {
	if p == nil {
		return
	}
	p.left.Do(func() {
		p.gate.lock.Lock()
		defer p.gate.lock.Unlock()

		if p.gate.asking[p.person]--; p.gate.asking[p.person] <= 0 {
			delete(p.gate.asking, p.person)
		}
	})
}

// knock is a place for one more picture person asks for, or nil when they are
// still waiting for as many as anybody may.
func (g *pictureGate) knock(person string) *pendingPicture {
	g.lock.Lock()
	defer g.lock.Unlock()

	if g.asking[person] >= g.pending {
		return nil
	}
	g.asking[person]++

	return &pendingPicture{gate: g, person: person}
}

// enter is the fetch of the picture key: person's to make, once there is a
// place for it, and then to leave; or somebody else's, who came first. It is
// nil when neither comes within wait.
func (g *pictureGate) enter(ctx context.Context, person, site, key string, wait time.Duration) (fetch *pictureFetch, mine bool) {
	g.lock.Lock()
	defer g.lock.Unlock()

	if fetch, mine = g.take(person, site, key); fetch != nil {
		return fetch, mine
	}
	if wait <= 0 || g.waiting >= g.queue {
		return nil, false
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
			return nil, false
		}
		if fetch, mine = g.take(person, site, key); fetch != nil {
			return fetch, mine
		}
	}
}

func (g *pictureGate) take(person, site, key string) (fetch *pictureFetch, mine bool) {
	if fetch = g.fetches[key]; fetch != nil {
		return fetch, false
	}
	// Once half of it is taken there is a place only for whoever has none, so
	// that it takes many with slow pictures to fill it.
	most := g.perPerson
	if g.all >= g.inAll/2 {
		most = 1
	}
	if g.all >= g.inAll || g.people[person] >= most || g.sites[site] >= g.perSite {
		return nil, false
	}
	g.all++
	g.people[person]++
	g.sites[site]++
	fetch = &pictureFetch{person: person, site: site, key: key, done: make(chan struct{})}
	g.fetches[key] = fetch
	g.wake()

	return fetch, true
}

// leave ends a fetch that was the caller's to make.
func (g *pictureGate) leave(fetch *pictureFetch) {
	g.lock.Lock()
	defer g.lock.Unlock()

	g.all--
	if g.people[fetch.person]--; g.people[fetch.person] <= 0 {
		delete(g.people, fetch.person)
	}
	if g.sites[fetch.site]--; g.sites[fetch.site] <= 0 {
		delete(g.sites, fetch.site)
	}
	delete(g.fetches, fetch.key)
	close(fetch.done)
	g.wake()
}

// wake has everybody who is waiting look again.
func (g *pictureGate) wake() {
	if g.waiting > 0 {
		close(g.moved)
		g.moved = make(chan struct{})
	}
}

func (g *pictureGate) inside() int {
	g.lock.Lock()
	defer g.lock.Unlock()

	return g.all
}
