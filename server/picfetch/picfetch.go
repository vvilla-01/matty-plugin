// Package picfetch fetches pictures from the addresses people post, and is the
// only way the plugin asks an address found in a message. Anybody who can post
// decides what is asked, so it confines every request:
//
//   - an address has a host given by a name that can be public, no user name
//     and no port of its own, and is asked over https whatever it says
//     (ParseAddress); a redirect leads only to another https address, and five
//     times at most;
//   - every connection is checked once the name is resolved, address by address
//     and again for each redirect, so that no DNS answer can lead it elsewhere:
//     it must be globally reachable (pushsend.PublicAddress), and neither one
//     of this server's own networks nor where one of its own names leads nor
//     an address an admin has listed (ownPlaces). A name with many addresses is
//     tried at a few of them;
//   - a request carries nothing of whoever asked or of this server: no cookie,
//     no sign-in, no referrer, no version. It is a GET with no body, uses no
//     proxy from the environment, and its connection is used once;
//   - an answer is a picture by what its first bytes are, whatever it says it
//     is: a GIF, a PNG, a JPEG or a WebP. Never an SVG, which is a document that
//     can hold a script. It is not decoded, only copied, and only what draws
//     it: nothing else that is in the file is written (picclean). It comes
//     unpacked; what it may take in bytes and in time is bounded; and what it
//     took over the network is told, whatever came of it;
//   - an outcome is one of a few plain errors, none of which says an address or
//     what was found at it.
//
// Who may ask, how often, how many at once and what is kept is the caller's.
package picfetch

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/vvilla-01/matty-plugin/server/picclean"
	"github.com/vvilla-01/matty-plugin/server/pushsend"
)

const (
	// userAgent is what every request goes with: what asks and where it is
	// published, which some sites want to know before they answer. No
	// version, and nothing that says which server this is.
	userAgent = "MattyPlugin (pictures; +https://github.com/vvilla-01/matty-plugin)"

	// accept is what a picture may be, for a site that has it as several.
	accept = "image/gif, image/webp, image/png, image/jpeg"

	maxRedirects = 5

	// maxDials is how many of a name's addresses are tried, of each family:
	// a name can be given thousands, and be a way to knock on all of them.
	maxDials = 4

	dialTimeout    = 5 * time.Second
	tlsTimeout     = 5 * time.Second
	headerTimeout  = 10 * time.Second
	requestTimeout = 30 * time.Second

	// A site has to bring paceBytes in every paceEvery, unless that is all
	// there is: one that brings a byte now and then would hold a place among
	// the fetches for as long as it is let.
	paceEvery = 8 * time.Second
	paceBytes = 64 << 10

	maxHeaderBytes = 32 << 10

	// wrapping is what a fetch may take over the network beyond the picture
	// and a quarter of it: headers, encryption, and the pieces it is sent in,
	// which can be a byte each.
	wrapping = 1 << 20

	// sniffBytes is how much of an answer says what it is.
	sniffBytes = 512

	// maxValidator is the longest ETag or date that is kept.
	maxValidator = 256
)

var (
	// ErrAddress is an address that is never asked.
	ErrAddress = errors.New("not an address pictures are fetched from")

	// ErrGone is a picture its site no longer has, or gives to nobody it
	// doesn't know.
	ErrGone = errors.New("the picture is gone")

	// ErrNotPicture is an answer that is no picture, or no kind that is taken,
	// or one that can't be told from what else is in its file.
	ErrNotPicture = errors.New("the answer is no picture")

	// ErrTooLarge is a picture past the limit.
	ErrTooLarge = errors.New("the picture is too large")

	// ErrNotForKeeping is a site that says its answer is for nobody but
	// whoever asked, or for no copy at all. Found out before the picture is
	// read.
	ErrNotForKeeping = errors.New("the site does not want its picture kept")

	// ErrUnavailable is everything else: no answer, one that came too slowly,
	// or an address the rules stop at the connection.
	ErrUnavailable = errors.New("the picture could not be fetched")

	// ErrOddAnswer is the ErrUnavailable of a site that did answer, with
	// something else than a picture or that there is none. It may do better for
	// another address, unlike one that is asked too much.
	ErrOddAnswer = fmt.Errorf("%w: its site answered with an error", ErrUnavailable)
)

// Options are a Client's rules. The fields that are not exported are a test's.
type Options struct {
	// Except is the sites never asked, not by a redirect either.
	Except Hosts

	// Own is this server's own names, and those of what stands beside it.
	// They are never asked, and neither is anything where they lead.
	Own []string

	// Networks are more places never asked, whatever name leads there.
	Networks []netip.Prefix

	// Unsure, when set, is told that nothing says which public address is
	// this server's own. Stuck is told of a name among Own that can't be
	// looked up: nothing is fetched until it can.
	Unsure func()
	Stuck  func(name string)

	// MaxBytes is the most a picture may take.
	MaxBytes int64

	rootCAs  *x509.CertPool
	dial     func(ctx context.Context, network, address string) (net.Conn, error)
	resolver *net.Resolver
	allowed  func(addr netip.Addr) bool
	own      *ownPlaces
	timeout  time.Duration
	pace     time.Duration
}

// Client fetches pictures under one set of rules.
type Client struct {
	options Options
	own     Hosts
	places  *ownPlaces
	http    *http.Client
}

// Asking is what is already held of a picture, for the site to say "that one
// still": both blank when nothing is.
type Asking struct {
	ETag     string
	Modified string
}

// Picture is what a fetch found. When Same is set the site said that what is
// held still holds, and nothing was written.
type Picture struct {
	// Read is what came over the network for it, wrapping and redirects
	// included: also when nothing else came of the fetch.
	Read int64

	Same bool

	// NoEnd is an answer that ended with its connection, and doesn't say
	// whether that was all: there is then no ETag either, so that the whole
	// picture is asked for the next time.
	NoEnd bool

	Type string

	// Cleaned is what was written: the picture without what else was in its
	// file.
	picclean.Cleaned

	// Moves is a WebP that says it is an animation.
	Moves bool

	ETag     string
	Modified string

	// Fresh is how long the site says the picture holds, and HasFresh whether
	// it says so at all.
	Fresh    time.Duration
	HasFresh bool

	// Via is the sites the fetch was sent on to, the last of which has the
	// picture. ViaFresh is how long the sending on holds, and HasViaFresh
	// whether any of them says.
	Via         []string
	ViaFresh    time.Duration
	HasViaFresh bool

	// Reached is the addresses that were connected to.
	Reached []netip.Addr
}

// New makes a Client.
func New(options Options) *Client {
	c := &Client{options: options}

	for _, name := range options.Own {
		if host, err := pushsend.CanonicalHost(name); err == nil {
			c.own = append(c.own, host)
		}
	}

	resolver := options.resolver
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	c.places = options.own
	if c.places == nil {
		c.places = &ownPlaces{
			names:  c.own,
			listed: options.Networks,
			lookup: func(ctx context.Context, network, host string) ([]netip.Addr, error) {
				// The name as it stands. Tried under this machine's own domains
				// as well, "no such host" there would stand in for a name
				// server that couldn't say.
				if strings.Contains(host, ".") {
					host += "."
				}

				return resolver.LookupNetIP(ctx, network, host)
			},
			ifaces: net.InterfaceAddrs,
			now:    time.Now,
			unsure: options.Unsure,
			stuck:  options.Stuck,
		}
	}
	if c.options.allowed == nil {
		c.options.allowed = pushsend.PublicAddress
	}
	if c.options.timeout <= 0 {
		c.options.timeout = requestTimeout
	}
	if c.options.pace <= 0 {
		c.options.pace = paceEvery
	}

	dial := options.dial
	if dial == nil {
		dial = (&net.Dialer{Timeout: dialTimeout, KeepAlive: -1, Resolver: resolver, ControlContext: c.control}).DialContext
	}

	c.http = &http.Client{
		Transport: &http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				conn, err := dial(ctx, network, address)
				on, known := ctx.Value(tripKey{}).(*trip)
				if err != nil || !known {
					return conn, err
				}
				on.arrived(conn.RemoteAddr())

				return &meteredConn{Conn: conn, on: on}, nil
			},
			TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: options.rootCAs},
			TLSHandshakeTimeout:    tlsTimeout,
			ResponseHeaderTimeout:  headerTimeout,
			MaxResponseHeaderBytes: maxHeaderBytes,

			// Bytes as the site sends them, so that a small answer can't
			// unpack into a large one.
			DisableCompression: true,

			// Every request makes its connection, and so has it checked.
			DisableKeepAlives: true,
		},
		CheckRedirect: c.redirect,
	}

	return c
}

type tripKey struct{}

// trip is one fetch under way: what its connections are held to, and what was
// met between the address that was asked and the picture.
type trip struct {
	own *ownNow

	// Two connections can be tried at once, one of each family, and one can
	// still come to be after its request was given up.
	lock           sync.Mutex
	dials4, dials6 int
	reached        []netip.Addr

	// read is what came over the network, on every connection, and brought
	// how much of it was the picture. wasteful is that the first ran away
	// from the second.
	read, brought atomic.Int64
	wasteful      atomic.Bool

	via      []string
	fresh    time.Duration
	hasFresh bool
	unwanted bool
}

// meteredConn ends a trip that takes far more to bring a picture than the
// picture has, as soon as it does.
type meteredConn struct {
	net.Conn

	on *trip
}

func (m *meteredConn) Read(into []byte) (int, error) {
	n, err := m.Conn.Read(into)
	if m.on.read.Add(int64(n)) > m.on.brought.Load()*5/4+wrapping {
		m.on.wasteful.Store(true)
		return 0, ErrTooLarge
	}

	return n, err
}

// broughtBody is an answer's body, as what was brought.
type broughtBody struct {
	body io.Reader
	on   *trip
}

func (b *broughtBody) Read(into []byte) (int, error) {
	n, err := b.body.Read(into)
	b.on.brought.Add(int64(n))

	return n, err
}

// failed is what to say of a trip that broke off.
func (t *trip) failed() error {
	if t.wasteful.Load() {
		return ErrTooLarge
	}

	return ErrUnavailable
}

// mayDial counts one connection to addr, or is false once there have been
// enough at this site.
func (t *trip) mayDial(addr netip.Addr) bool {
	t.lock.Lock()
	defer t.lock.Unlock()

	dials := &t.dials4
	if addr.Is6() {
		dials = &t.dials6
	}
	*dials++

	return *dials <= maxDials
}

// arrived notes where a connection went.
func (t *trip) arrived(remote net.Addr) {
	at, ok := remote.(*net.TCPAddr)
	if !ok {
		return
	}
	addr := at.AddrPort().Addr().WithZone("").Unmap()

	t.lock.Lock()
	defer t.lock.Unlock()
	if !slices.Contains(t.reached, addr) {
		t.reached = append(t.reached, addr)
	}
}

func (t *trip) arrivals() []netip.Addr {
	t.lock.Lock()
	defer t.lock.Unlock()

	return slices.Clone(t.reached)
}

// sentOn notes a redirect to host, and what the answer that sent it there says
// of being kept.
func (t *trip) sentOn(host string, by *http.Response) {
	t.lock.Lock()
	t.dials4, t.dials6 = 0, 0
	t.lock.Unlock()

	t.via = append(t.via, host)
	if by == nil {
		return
	}
	refused, fresh, said := keeping(by.Header.Values("Cache-Control"))
	if said && (!t.hasFresh || fresh < t.fresh) {
		t.fresh, t.hasFresh = fresh, true
	}
	t.unwanted = t.unwanted || refused
}

// control is asked about every connection, once the name has become an
// address and before anything is sent there. Only the port of https: whoever
// answers has to have a certificate for the name before they are asked for
// anything, so no name of a stranger's gets a request to a machine that isn't
// theirs, should the rules below ever not know that machine for this server's.
func (c *Client) control(ctx context.Context, network, address string, _ syscall.RawConn) error {
	on, known := ctx.Value(tripKey{}).(*trip)
	if !known || network != "tcp4" && network != "tcp6" {
		return ErrAddress
	}

	at, err := netip.ParseAddrPort(address)
	if err != nil || at.Port() != 443 {
		return ErrAddress
	}

	addr := at.Addr().WithZone("").Unmap()
	if !c.options.allowed(addr) || addr.Is6() && !on.own.six || on.own.has(addr) || !on.mayDial(addr) {
		return ErrAddress
	}

	return nil
}

// Asks is whether address is one this client asks at all: neither a site it
// is told to leave alone nor one of its own.
func (c *Client) Asks(address Address) bool {
	if address.text == "" || c.options.Except.Has(address.host) {
		return false
	}

	// Its own names alone and not what is under them: a server at example.com
	// does not own pictures.example.com, whose address is checked anyway.
	for _, own := range c.own {
		if address.host == own {
			return false
		}
	}

	return true
}

func (c *Client) redirect(next *http.Request, via []*http.Request) error {
	if len(via) > maxRedirects {
		return ErrUnavailable
	}

	to, err := ParseAddress(next.URL.String())
	if err != nil || !c.Asks(to) || next.URL.Scheme != "https" {
		return ErrAddress
	}

	on, known := next.Context().Value(tripKey{}).(*trip)
	if !known {
		return ErrAddress
	}
	on.sentOn(to.host, next.Response)

	// Go tells the next site where it was sent from.
	next.Header.Del("Referer")

	return nil
}

// Fetch asks for the picture at address and writes it to into, as it comes, but
// for what in its file is not the picture. What was written before an error is
// no picture, and nothing but Read is then set in what it answers.
func (c *Client) Fetch(ctx context.Context, address Address, held Asking, into picclean.File) (Picture, error) {
	on := &trip{}
	picture, err := c.fetch(ctx, on, address, held, into)
	picture.Read = on.read.Load()

	return picture, err
}

func (c *Client) fetch(ctx context.Context, on *trip, address Address, held Asking, into picclean.File) (Picture, error) {
	if !c.Asks(address) {
		return Picture{}, ErrAddress
	}

	ctx, cancel := context.WithTimeout(ctx, c.options.timeout)
	defer cancel()

	own, err := c.places.list(ctx)
	if err != nil {
		return Picture{}, ErrUnavailable
	}
	on.own = own
	for wait, least := c.options.pace, int64(paceBytes); wait < c.options.timeout; wait, least = wait+c.options.pace, least+paceBytes {
		check := time.AfterFunc(wait, func() {
			if on.read.Load() < least {
				cancel()
			}
		})
		defer check.Stop()
	}

	request, err := http.NewRequestWithContext(context.WithValue(ctx, tripKey{}, on), http.MethodGet, address.text, nil)
	if err != nil {
		return Picture{}, ErrAddress
	}
	request.Header.Set("User-Agent", userAgent)
	request.Header.Set("Accept", accept)
	request.Header.Set("Accept-Encoding", "identity")
	if held.ETag != "" {
		request.Header.Set("If-None-Match", held.ETag)
	}
	if held.Modified != "" {
		request.Header.Set("If-Modified-Since", held.Modified)
	}

	// The error spells out the address, and what stood there: neither goes on.
	response, err := c.http.Do(request)
	if err != nil {
		err = on.failed()
		if response != nil && errors.Is(err, ErrUnavailable) {
			// The site did answer: with a redirect that the rules refuse.
			err = ErrOddAnswer
		}

		return Picture{}, err
	}
	defer response.Body.Close()

	picture := Picture{
		ETag:     validator(response.Header.Get("ETag")),
		Modified: validator(response.Header.Get("Last-Modified")),
		Via:      on.via, ViaFresh: on.fresh, HasViaFresh: on.hasFresh,
		Reached: on.arrivals(),
	}
	var refused bool
	refused, picture.Fresh, picture.HasFresh = keeping(response.Header.Values("Cache-Control"))

	// A site that gives an address out for the moment, and says so, does not
	// want what is there kept, whatever the next one says of it.
	refused = refused || on.unwanted

	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusNotModified:
		if held == (Asking{}) {
			return Picture{}, ErrOddAnswer
		}
		if refused {
			return Picture{}, ErrNotForKeeping
		}
		picture.Same = true

		return picture, nil
	case http.StatusNotFound, http.StatusGone, http.StatusUnavailableForLegalReasons,
		http.StatusUnauthorized, http.StatusForbidden:
		return Picture{}, ErrGone
	case http.StatusTooManyRequests, http.StatusServiceUnavailable:
		return Picture{}, ErrUnavailable
	default:
		return Picture{}, ErrOddAnswer
	}

	if packed := response.Header.Get("Content-Encoding"); packed != "" && !strings.EqualFold(packed, "identity") {
		return Picture{}, ErrNotPicture
	}
	if response.ContentLength > c.options.MaxBytes {
		return Picture{}, ErrTooLarge
	}

	brings := &broughtBody{body: response.Body, on: on}
	head := make([]byte, sniffBytes)
	n, err := io.ReadFull(brings, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return Picture{}, on.failed()
	}
	head = head[:n]

	kind, ok := TypeOf(head)
	if !ok {
		return Picture{}, ErrNotPicture
	}
	picture.Type, picture.Moves = kind, MovingWebP(head)

	// Only of a picture: a page that asks whether a person is there says so of
	// itself, not of the picture that stood there before and will again.
	if refused {
		return Picture{}, ErrNotForKeeping
	}
	if response.ContentLength < 0 && len(response.TransferEncoding) == 0 {
		picture.NoEnd, picture.ETag, picture.Modified = true, "", ""
	}

	// One byte past the limit tells a picture that is too large from one that
	// ends there.
	body := &io.LimitedReader{R: io.MultiReader(bytes.NewReader(head), brings), N: c.options.MaxBytes + 1}
	picture.Cleaned, err = picclean.Clean(into, body, kind)
	switch {
	case body.N <= 0, picture.Bytes > c.options.MaxBytes:
		return Picture{}, ErrTooLarge
	case ctx.Err() != nil:
		// Out of time, an answer can look as if it had come to its end.
		return Picture{}, on.failed()
	case errors.Is(err, picclean.ErrNotFollowed):
		return Picture{}, ErrNotPicture
	case err != nil:
		return Picture{}, on.failed()
	}

	return picture, nil
}

// TypeOf is which kind of picture begins with head, of the four that are
// taken, and whether it is one.
func TypeOf(head []byte) (string, bool) {
	switch kind := http.DetectContentType(head); kind {
	case "image/gif", "image/png", "image/jpeg", "image/webp":
		return kind, true
	}

	return "", false
}

// MovingWebP is whether head begins a WebP that says there is an animation in it
// (RFC 9649, 2.7).
func MovingWebP(head []byte) bool {
	return len(head) > 20 && string(head[:4]) == "RIFF" && string(head[8:16]) == "WEBPVP8X" && head[20]&2 != 0
}

// validator is an ETag or a date as it may be kept and sent back: printable
// and of a sane length, or nothing.
func validator(value string) string {
	if len(value) > maxValidator {
		return ""
	}
	for i := range len(value) {
		if value[i] < ' ' || value[i] > '~' {
			return ""
		}
	}

	return value
}

// keeping is what Cache-Control says to a copy shared between people: whether
// it refuses one, and how long it holds.
func keeping(headers []string) (refused bool, fresh time.Duration, said bool) {
	shared := false

	for _, header := range headers {
		for part := range strings.SplitSeq(header, ",") {
			name, value, _ := strings.Cut(strings.TrimSpace(part), "=")
			switch strings.ToLower(strings.TrimSpace(name)) {
			case "no-store", "private":
				refused = true
			case "no-cache":
				if !shared {
					fresh, said = 0, true
				}
			case "max-age", "s-maxage":
				seconds, err := strconv.ParseInt(strings.Trim(strings.TrimSpace(value), `"`), 10, 64)
				if err != nil || seconds < 0 || shared {
					continue
				}
				// Past a year it makes no difference, and never too much for
				// a Duration.
				fresh, said = time.Duration(min(seconds, 366*24*60*60))*time.Second, true
				shared = strings.EqualFold(strings.TrimSpace(name), "s-maxage")
			}
		}
	}

	return refused, fresh, said
}
