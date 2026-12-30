package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vvilla-01/matty-plugin/server/giphy"
	"github.com/vvilla-01/matty-plugin/server/picfetch"
)

// The GIF picker through this server: what somebody searches for, and the
// previews they look at while they choose, so that GIPHY sees this server and
// not them. What is posted in the end is GIPHY's own address, as before, and
// the picture in the message is keep_pictures.go's.
//
//	GET /api/v1/gifs/trending?api_key=&limit=&offset=&rating=
//	GET /api/v1/gifs/search?api_key=&q=&limit=&offset=&rating=&lang=
//	GET /api/v1/gifs/picture?url=<an address from one of these>
//
// The first two are GIPHY's API to the letter, because one of the clients is
// Mattermost's own picker in the browser: it is GIPHY's library, which can be
// told to ask somewhere else (webapp/src/gifPicker.ts), and nothing else about
// it can be changed. So the key comes with the request, as it does there; every
// signed-in client is given it by Mattermost, and one can have a key of its own.
//
// A client learns from /access and /me that this is on (gifSearch). While it is
// off, these send whoever still asks on to GIPHY, for the picker of a page that
// was opened before.
//
// Nothing is kept: not a search, not a page of results, not a preview. Neither
// is written to the log. What may be asked, and what of an answer is handed on,
// is server/giphy's; how much is here.

const (
	gifTrendingPath = "/api/v1/gifs/trending"
	gifSearchPath   = "/api/v1/gifs/search"
	gifPicturePath  = "/api/v1/gifs/picture"

	// giphyDomain, on the list of sites to leave alone, is the whole picker's
	// too: an admin who put it there wants nothing of GIPHY's to go through
	// this server.
	giphyDomain = "giphy.com"
)

// How much one person, and everybody together, may have of it. A picker asks
// for a search as somebody types, and shows ten to fifty previews a page.
const (
	gifSearchesPerPerson = 120 // a minute
	gifPicturesPerPerson = 900 // a minute
	gifMiBAnHour         = 1024

	gifPicturesAtOnce        = 48
	gifPicturesAtOncePerson  = 8
	gifPicturesQueue         = 1024
	gifPicturesPendingPerson = 200
	gifPicturesWait          = 15 * time.Second

	// gifHeldPerPerson and gifHeld are how much of it is in memory, from when
	// its size is known until it has been read: whoever reads it is in no hurry,
	// and their place at the gate is given up by then.
	gifHeldPerPerson = 48 << 20
	gifHeld          = 256 << 20

	gifSearchesPending = 6

	// gifPictureInBrowser is how long a client holds a preview: long enough to
	// scroll back to it.
	gifPictureInBrowser = time.Hour
)

const (
	gifBusyText    = "Too many GIFs are being loaded right now. Try again in a moment."
	gifQueryText   = "That is not a search GIPHY can be asked."
	gifLimitedText = "GIPHY's limit for this server's key was reached. Try again in a few minutes."
	gifKeyText     = "GIPHY does not take the GIF picker's key."
	gifRefusedText = "GIPHY answered with an error."
	gifReachText   = "This server can't reach GIPHY."
	gifGoneText    = "GIPHY has no such picture."

	gifReachLog = "The GIF picker goes through this server, which can't reach GIPHY, so nobody finds a GIF. " +
		"Let it connect to api.giphy.com and *.giphy.com over https, or switch off Load the GIF picker through this server"

	// Somebody can have a key of their own, or send anything as one.
	gifKeyLog = "GIPHY did not take the key that somebody's GIF picker sent. " +
		"If nobody finds a GIF, see to the one in System Console > Integrations > GIF"
)

// giphySource is what asks GIPHY: a giphy.Client, but in a test.
type giphySource interface {
	Page(ctx context.Context, q giphy.Query, picture func(giphy.Address) string) (giphy.Page, error)
	Picture(ctx context.Context, address giphy.Address, room func(size int) bool) ([]byte, string, error)
	Close()
}

// gifPicker is this node's part in it.
type gifPicker struct {
	source   giphySource
	gate     *pictureGate // the pictures under way
	asking   *pictureGate // the searches a person has not had an answer to
	asked    atomic.Uint64
	searches *rateLimiter
	pictures *rateLimiter
	hourly   *rateLimiter
	held     heldBytes
	now      func() time.Time
}

// heldBytes counts the pictures in this process's memory, by whom they are for.
type heldBytes struct {
	lock sync.Mutex
	all  int
	by   map[string]int
}

// take notes size more of them, where there is room for that.
func (h *heldBytes) take(person string, size int) bool {
	h.lock.Lock()
	defer h.lock.Unlock()

	if h.all+size > gifHeld || h.by[person]+size > gifHeldPerPerson {
		return false
	}
	h.add(person, size)

	return true
}

// leave notes that size of them are gone.
func (h *heldBytes) leave(person string, size int) {
	h.lock.Lock()
	defer h.lock.Unlock()

	h.add(person, -size)
}

func (h *heldBytes) add(person string, size int) {
	if h.by == nil {
		h.by = map[string]int{}
	}
	h.all += size
	if h.by[person] += size; h.by[person] <= 0 {
		delete(h.by, person)
	}
}

// errGifsBusy is a preview that has to wait.
var errGifsBusy = errors.New("too many previews were asked for")

func (p *Plugin) gifs() *gifPicker {
	p.gifsOnce.Do(func() {
		p.gifsState = &gifPicker{
			source:   giphy.New(),
			gate:     newPictureGate(gifPicturesAtOnce, gifPicturesAtOncePerson, gifPicturesAtOnce, gifPicturesQueue, gifPicturesPendingPerson),
			asking:   newPictureGate(0, 0, 0, 0, gifSearchesPending),
			searches: newRateLimiter(gifSearchesPerPerson, time.Minute),
			pictures: newRateLimiter(gifPicturesPerPerson, time.Minute),
			hourly:   newRateLimiter(gifMiBAnHour, time.Hour),
			now:      time.Now,
		}
	})

	return p.gifsState
}

// gifSearchOn is /access's and /me's word on it.
func (p *Plugin) gifSearchOn(cfg *configuration) bool {
	return cfg.ProxyGifPicker && !cfg.leavesGiphyAlone()
}

// leavesGiphyAlone is whether the list of sites to leave alone has GIPHY on it,
// or a part of GIPHY.
func (c *configuration) leavesGiphyAlone() bool {
	except, _ := picfetch.ParseExcept(c.KeepPicturesExcept)

	return except.Sites.Has(giphyDomain) || slices.ContainsFunc(except.Sites, func(site string) bool {
		return strings.HasSuffix(site, "."+giphyDomain)
	})
}

// sameGifSearch is whether two configurations say the same of it.
func sameGifSearch(a, b *configuration) bool {
	return a.ProxyGifPicker == b.ProxyGifPicker && a.leavesGiphyAlone() == b.leavesGiphyAlone()
}

// serveGifs answers the three of them.
func (p *Plugin) serveGifs(w http.ResponseWriter, r *http.Request, userID string) {
	// Said by a browser of a request that another site's page makes, which has
	// no business with this server's picker.
	if from := r.Header.Get("Sec-Fetch-Site"); from != "" && from != "same-origin" && from != "none" {
		writeError(w, http.StatusNotFound, "Unknown endpoint.")
		return
	}

	if r.URL.Path == gifPicturePath {
		p.handleGifPicture(w, r, userID)
		return
	}
	p.handleGifPage(w, r, userID, r.URL.Path == gifTrendingPath)
}

func (p *Plugin) handleGifPage(w http.ResponseWriter, r *http.Request, userID string, trending bool) {
	w.Header().Set("Cache-Control", "no-store")

	query, err := giphy.ParseQuery(trending, r.URL.Query())
	if err != nil {
		writeError(w, http.StatusBadRequest, gifQueryText)
		return
	}
	if !p.gifSearchOn(p.getConfiguration()) {
		sendToGiphy(w, query.Direct())
		return
	}

	g := p.gifs()
	place := g.asking.knock(userID)
	if place == nil || !g.searches.allowAt(userID, g.now()) {
		place.leave()
		writeError(w, http.StatusServiceUnavailable, gifBusyText)
		return
	}
	defer place.leave()

	base := p.gifPictureBase()
	page, err := g.source.Page(r.Context(), query, func(address giphy.Address) string {
		return base + url.QueryEscape(address.String())
	})
	if err != nil {
		p.refuseGifs(w, r, err)
		return
	}

	writeJSON(w, http.StatusOK, page)
}

func (p *Plugin) handleGifPicture(w http.ResponseWriter, r *http.Request, userID string) {
	w.Header().Set("Cache-Control", "no-store")

	address, err := giphy.ParsePicture(r.URL.Query().Get("url"))
	if err != nil {
		writeError(w, http.StatusBadRequest, gifGoneText)
		return
	}
	if !p.gifSearchOn(p.getConfiguration()) {
		sendToGiphy(w, address.String())
		return
	}

	g := p.gifs()
	place := g.gate.knock(userID)
	if place == nil || g.hourly.wait(userID, g.now()) > 0 || !g.pictures.allowAt(userID, g.now()) {
		place.leave()
		writeError(w, http.StatusServiceUnavailable, gifBusyText)
		return
	}
	defer place.leave()

	// Each request is a fetch of its own, whoever else looks at the same: how
	// long one takes then says nothing about anybody.
	turn, _ := g.gate.enter(r.Context(), userID, giphyDomain, strconv.FormatUint(g.asked.Add(1), 10), gifPicturesWait)
	if turn == nil {
		writeError(w, http.StatusServiceUnavailable, gifBusyText)
		return
	}
	body, kind, err := g.fetch(r.Context(), turn, userID, address)
	if err != nil {
		p.refuseGifs(w, r, err)
		return
	}
	defer g.held.leave(userID, len(body))
	g.hourly.spend(userID, float64(len(body))/(1<<20), g.now())

	// As what it is and nothing else, as with a kept picture (writeKeptPicture).
	h := w.Header()
	h.Set("Cache-Control", "private, max-age="+strconv.Itoa(int(gifPictureInBrowser/time.Second)))
	h.Set("Content-Type", kind)
	h.Set("Content-Length", strconv.Itoa(len(body)))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	w.WriteHeader(http.StatusOK)

	// In pieces, each of which is copied twice on its way out.
	_, _ = io.CopyBuffer(struct{ io.Writer }{w}, struct{ io.Reader }{bytes.NewReader(body)}, make([]byte, imageWriteBytes))
}

// fetch fetches a picture in its turn, which ends with it: whoever then takes
// long to read it holds up nobody. What it returns is held until leave.
func (g *gifPicker) fetch(ctx context.Context, turn *pictureFetch, person string, address giphy.Address) (body []byte, kind string, err error) {
	defer g.gate.leave(turn)

	// Those that waited with this one have had their share by now.
	if g.hourly.wait(person, g.now()) > 0 {
		return nil, "", errGifsBusy
	}

	taken := 0
	defer func() { g.held.leave(person, taken-len(body)) }()

	return g.source.Picture(ctx, address, func(size int) bool {
		if !g.held.take(person, size) {
			return false
		}
		taken = size

		return true
	})
}

// gifPictureBase is what stands in front of a preview's address in the pages
// handed out: a path and not a whole address, so that it is right under
// whatever name somebody reaches this server. It begins with the Site URL's own
// path, for a Mattermost served from one.
func (p *Plugin) gifPictureBase() string {
	path := ""
	if server := p.API.GetConfig(); server != nil && server.ServiceSettings.SiteURL != nil {
		if site, err := url.Parse(strings.TrimSpace(*server.ServiceSettings.SiteURL)); err == nil {
			path = strings.TrimRight(site.EscapedPath(), "/")
		}
	}

	return path + "/plugins/" + manifestID + gifPicturePath + "?url="
}

// sendToGiphy sends on whoever still asks here while this is off: GIPHY answers
// them as if they had asked it, which is what off means.
func sendToGiphy(w http.ResponseWriter, address string) {
	w.Header().Set("Location", address)
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(http.StatusTemporaryRedirect)
}

// refuseGifs says why there is nothing, which is no secret: everybody here has
// the same key and the same GIPHY. A 429 is always GIPHY's, which a client can
// take as a sign to leave the key alone for a while. Whoever has left hears
// nothing, and that they did says nothing of GIPHY.
func (p *Plugin) refuseGifs(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case r.Context().Err() != nil, errors.Is(err, errGifsBusy), errors.Is(err, giphy.ErrNoRoom):
		writeError(w, http.StatusServiceUnavailable, gifBusyText)
	case errors.Is(err, giphy.ErrLimited):
		writeError(w, http.StatusTooManyRequests, gifLimitedText)
	case errors.Is(err, giphy.ErrKey):
		p.warnMediaOnce("gif-picker-key", gifKeyLog)
		writeError(w, http.StatusBadGateway, gifKeyText)
	case errors.Is(err, giphy.ErrGone):
		writeError(w, http.StatusNotFound, gifGoneText)
	case errors.Is(err, giphy.ErrUnavailable):
		p.warnMediaOnce("gif-picker-reach", gifReachLog)
		writeError(w, http.StatusBadGateway, gifReachText)
	default:
		writeError(w, http.StatusBadGateway, gifRefusedText)
	}
}
