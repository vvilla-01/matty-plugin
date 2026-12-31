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
//	GET /api/v1/gifs/trending?api_key=&limit=&offset=&rating=&own=
//	GET /api/v1/gifs/search?api_key=&q=&limit=&offset=&rating=&lang=&own=
//	GET /api/v1/gifs/picture?url=<an address from one of these>
//
// The first two are GIPHY's API to the letter, because one of the clients is
// Mattermost's own picker in the browser: it is GIPHY's library, which can be
// told to ask somewhere else (webapp/src/gifPicker.ts), and nothing else about
// it can be changed. So a key comes with the request, as it does there; every
// signed-in client is given one by Mattermost. The admin's key (GiphyAPIKey)
// takes its place, except for somebody who has a key of their own, which own=1
// says. It goes to GIPHY and to nobody else: whoever is sent on to GIPHY goes with
// the key they came with. The rating is the admin's for everybody (GifRating).
//
// A client learns from /access and /me that this is on (gifSearch). While it is
// off, these send whoever still asks on to GIPHY, for the picker of a page that
// was opened before.
//
// What is kept of it for a while is gif_kept.go's. Nothing of it is written to the
// log. What may be asked, and what of an answer is handed on, is server/giphy's;
// how much is here.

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

	// gifOwnKeyWarned is what gifOwnKeyLog is known by (warnMediaOnce).
	gifOwnKeyWarned = "gif-picker-admins-key"
	gifKeyWarned    = "gif-picker-key"

	gifOwnKeyLog = "GIPHY does not take the key entered under GIF picker, GIPHY API key, so nobody finds a GIF. " +
		"Enter the key as developers.giphy.com shows it, or empty the setting to use Mattermost's own"
)

// giphySource is what asks GIPHY: a giphy.Client, but in a test.
type giphySource interface {
	Page(ctx context.Context, q giphy.Query) (giphy.Page, error)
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
	pages    *gifPages
	shelf    *gifShelf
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
			pages:    newGifPages(),
			shelf:    &gifShelf{freeSpace: freeBytes, every: everyClipsInterval},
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

// askedAsData reports whether a request for a page of GIFs can be a picker's.
// A search counts as the reader's own and asks GIPHY, so a browser gets an
// answer for a script that asks, and not for something it shows, such as a
// picture in a post, or for an address somebody opens. An app's request doesn't
// say what it is for, and is taken for a picker's.
//
// GIPHY's library asks with fetch, which a browser calls "empty", and can't be
// told to send a header of ours: so this is not madeByScript. Nor is it
// loadedIntoAPage, to which an app's request without that header is a picture's:
// Matty Plasma sends its searches so.
func askedAsData(r *http.Request) bool {
	if what := r.Header.Get("Sec-Fetch-Dest"); what != "" {
		return what == "empty"
	}

	// Over plain http a browser doesn't say it. A picture is then asked for by
	// the kinds of picture the browser can show, and a page by text/html; fetch
	// takes anything.
	accept := r.Header.Get("Accept")

	return !strings.Contains(accept, "image/") && !strings.Contains(accept, "text/html")
}

func (p *Plugin) handleGifPage(w http.ResponseWriter, r *http.Request, userID string, trending bool) {
	w.Header().Set("Cache-Control", "no-store")

	if !askedAsData(r) {
		writeError(w, http.StatusNotFound, "Unknown endpoint.")
		return
	}
	query, err := giphy.ParseQuery(trending, r.URL.Query())
	if err != nil {
		writeError(w, http.StatusBadRequest, gifQueryText)
		return
	}
	cfg := p.getConfiguration()
	if !p.gifSearchOn(cfg) {
		sendToGiphy(w, query.Direct())
		return
	}
	query, keyLog := cfg.gifQuery(query, r.URL.Query().Get("own") == "1")

	g := p.gifs()
	place := g.asking.knock(userID)
	if place == nil || !g.searches.allowAt(userID, g.now()) {
		place.leave()
		writeError(w, http.StatusServiceUnavailable, gifBusyText)
		return
	}
	defer place.leave()

	page, err := p.gifPage(r.Context(), query)
	if err != nil {
		if errors.Is(err, giphy.ErrKey) && keyLog == gifOwnKeyLog {
			p.warnMediaOnce(gifOwnKeyWarned, keyLog)
		} else if errors.Is(err, giphy.ErrKey) && keyLog != "" {
			p.warnMediaOnce(gifKeyWarned, keyLog)
		}
		p.refuseGifs(w, r, err)
		return
	}

	base := p.gifPictureBase()
	writeJSON(w, http.StatusOK, page.Shown(func(address giphy.Address) string {
		return base + url.QueryEscape(address.String())
	}))
}

// gifQuery is query as this server asks it: with the admin's key, unless own says
// that the one in it is the person's own, and up to the admin's rating. keyLog is
// what to tell the admin when GIPHY doesn't take that key.
func (c *configuration) gifQuery(query giphy.Query, own bool) (asked giphy.Query, keyLog string) {
	query = query.WithRating(c.GifRating)
	switch {
	case own:
		return query, ""
	case c.GiphyAPIKey != "":
		return query.WithKey(c.GiphyAPIKey), gifOwnKeyLog
	default:
		return query, gifKeyLog
	}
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

	name, plain := address.Plain()
	if !g.shelf.keeping() {
		name = ""
	}
	body, kind := g.kept(userID, name)
	if body == nil {
		if body, kind, name, err = g.fetch(r.Context(), userID, name, plain, address); err != nil {
			p.refuseGifs(w, r, err)
			return
		}
		if name != "" {
			if err := g.shelf.put(name, body, g.now()); err != nil {
				p.warnMediaOnce("gif-previews", gifUnkeptLog, "error", err.Error())
			}
		}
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

// kept is the preview called name, where there is one. What it returns is held
// until leave.
func (g *gifPicker) kept(person, name string) (body []byte, kind string) {
	if name == "" {
		return nil, ""
	}

	taken := 0
	defer func() { g.held.leave(person, taken-len(body)) }()

	return g.shelf.take(name, g.now(), func(size int) bool {
		if !g.held.take(person, size) {
			return false
		}
		taken = size

		return true
	})
}

// fetch fetches a preview for person: at plain when it has a name, so that it can
// be kept under that, and at address otherwise, or where GIPHY has none at plain.
// kept is the name it can be kept under, blank for none.
//
// Each request is a fetch of its own, whoever else asks for the same, in a turn
// that ends with it: whoever then takes long to read it holds up nobody.
func (g *gifPicker) fetch(ctx context.Context, person, name string, plain, address giphy.Address) (body []byte, kind, kept string, err error) {
	turn, _ := g.gate.enter(ctx, person, giphyDomain, strconv.FormatUint(g.asked.Add(1), 10), gifPicturesWait)
	if turn == nil {
		return nil, "", "", errGifsBusy
	}
	defer g.gate.leave(turn)

	// Those that waited with this one have had their share by now.
	if g.hourly.wait(person, g.now()) > 0 {
		return nil, "", "", errGifsBusy
	}

	if name != "" {
		if body, kind, err = g.fetchAt(ctx, person, plain); !errors.Is(err, giphy.ErrGone) {
			return body, kind, name, err
		}
	}
	body, kind, err = g.fetchAt(ctx, person, address)

	return body, kind, "", err
}

// fetchAt is what is at address. What it returns is held until leave.
func (g *gifPicker) fetchAt(ctx context.Context, person string, address giphy.Address) (body []byte, kind string, err error) {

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
