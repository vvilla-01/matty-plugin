// Package picfetch fetches pictures from the addresses people post, and is the
// only way the plugin asks an address found in a message. Anybody who can post
// decides what is asked, so it confines every request:
//
//   - an address is http or https on that scheme's own port, with a host given
//     by name and no user name (ParseAddress); a redirect leads only to another
//     such address, never from https to http, and five times at most;
//   - every connection is checked once the name is resolved, address by address
//     and again for each redirect, so that no DNS answer can lead it elsewhere:
//     it must be globally reachable (pushsend.PublicAddress), and neither one
//     of this server's own networks nor where one of its own names leads
//     (ownPlaces);
//   - a request carries nothing of whoever asked or of this server: no cookie,
//     no sign-in, no referrer, no version. It is a GET with no body, uses no
//     proxy from the environment, and its connection is used once;
//   - an answer is a picture by what its first bytes are, whatever it says it
//     is: a GIF, a PNG, a JPEG or a WebP. Never an SVG, which is a document that
//     can hold a script. It is not decoded, only copied; it comes unpacked, and
//     what it may take in bytes and in time is bounded;
//   - an outcome is one of a few plain errors, none of which says an address or
//     what was found at it.
//
// Who may ask, how often, how many at once and what is kept is the caller's.
package picfetch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"syscall"
	"time"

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

	dialTimeout    = 5 * time.Second
	tlsTimeout     = 5 * time.Second
	headerTimeout  = 10 * time.Second
	requestTimeout = 30 * time.Second

	maxHeaderBytes = 32 << 10

	// sniffBytes is how much of an answer says what it is.
	sniffBytes = 512

	// maxValidator is the longest ETag or date that is kept.
	maxValidator = 256
)

var (
	// ErrAddress is an address that is never asked.
	ErrAddress = errors.New("not an address pictures are fetched from")

	// ErrGone is a picture its site no longer has.
	ErrGone = errors.New("the picture is gone")

	// ErrNotPicture is an answer that is no picture, or no kind that is taken.
	ErrNotPicture = errors.New("the answer is no picture")

	// ErrTooLarge is a picture past the limit.
	ErrTooLarge = errors.New("the picture is too large")

	// ErrNotForKeeping is a site that says its answer is for nobody but
	// whoever asked, or for no copy at all. Found out before the picture is
	// read.
	ErrNotForKeeping = errors.New("the site does not want its picture kept")

	// ErrUnavailable is everything else: no answer, one that came too slowly,
	// a refusal, or an address the rules stop at the connection.
	ErrUnavailable = errors.New("the picture could not be fetched")
)

// Options are a Client's rules. The fields that are not exported are a test's.
type Options struct {
	// Except is the sites never asked, not by a redirect either.
	Except Hosts

	// Own is this server's own names, and those of what stands beside it.
	// They are never asked, and neither is anything where they lead.
	Own []string

	// MaxBytes is the most a picture may take.
	MaxBytes int64

	rootCAs  *x509.CertPool
	dial     func(ctx context.Context, network, address string) (net.Conn, error)
	resolver *net.Resolver
	allowed  func(addr netip.Addr) bool
	own      *ownPlaces
	timeout  time.Duration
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
	Same bool

	Type  string
	Bytes int64
	Sum   [sha256.Size]byte

	ETag     string
	Modified string

	// Fresh is how long the site says the picture holds, and HasFresh whether
	// it says so at all.
	Fresh    time.Duration
	HasFresh bool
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
			lookup: resolver.LookupNetIP,
			ifaces: net.InterfaceAddrs,
			now:    time.Now,
		}
	}
	if c.options.allowed == nil {
		c.options.allowed = pushsend.PublicAddress
	}
	if c.options.timeout <= 0 {
		c.options.timeout = requestTimeout
	}

	dial := options.dial
	if dial == nil {
		dial = (&net.Dialer{Timeout: dialTimeout, KeepAlive: -1, Resolver: resolver, ControlContext: c.control}).DialContext
	}

	c.http = &http.Client{
		Transport: &http.Transport{
			Proxy:                  nil,
			DialContext:            dial,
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

type placesKey struct{}

// control is asked about every connection, once the name has become an
// address and before anything is sent there.
func (c *Client) control(ctx context.Context, network, address string, _ syscall.RawConn) error {
	places, known := ctx.Value(placesKey{}).([]netip.Prefix)
	if !known || network != "tcp4" && network != "tcp6" {
		return ErrAddress
	}

	at, err := netip.ParseAddrPort(address)
	if err != nil || at.Port() != 80 && at.Port() != 443 {
		return ErrAddress
	}

	addr := at.Addr().WithZone("").Unmap()
	if !c.options.allowed(addr) {
		return ErrAddress
	}
	for _, place := range places {
		if place.Contains(addr) {
			return ErrAddress
		}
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
	if err != nil || !c.Asks(to) || via[len(via)-1].URL.Scheme == "https" && to.scheme != "https" {
		return ErrAddress
	}

	// Go tells the next site where it was sent from.
	next.Header.Del("Referer")

	return nil
}

// Fetch asks for the picture at address and writes it to into, as it comes.
// What was written before an error is no picture.
func (c *Client) Fetch(ctx context.Context, address Address, held Asking, into io.Writer) (Picture, error) {
	if !c.Asks(address) {
		return Picture{}, ErrAddress
	}

	ctx, cancel := context.WithTimeout(ctx, c.options.timeout)
	defer cancel()

	places, err := c.places.list(ctx)
	if err != nil {
		return Picture{}, ErrUnavailable
	}

	request, err := http.NewRequestWithContext(context.WithValue(ctx, placesKey{}, places), http.MethodGet, address.text, nil)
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
		return Picture{}, ErrUnavailable
	}
	defer response.Body.Close()

	picture := Picture{
		ETag:     validator(response.Header.Get("ETag")),
		Modified: validator(response.Header.Get("Last-Modified")),
	}
	var refused bool
	refused, picture.Fresh, picture.HasFresh = keeping(response.Header.Values("Cache-Control"))

	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusNotModified:
		if held == (Asking{}) {
			return Picture{}, ErrUnavailable
		}
		if refused {
			return Picture{}, ErrNotForKeeping
		}
		picture.Same = true

		return picture, nil
	case http.StatusNotFound, http.StatusGone, http.StatusUnavailableForLegalReasons:
		return Picture{}, ErrGone
	default:
		return Picture{}, ErrUnavailable
	}

	if refused {
		return Picture{}, ErrNotForKeeping
	}
	if packed := response.Header.Get("Content-Encoding"); packed != "" && !strings.EqualFold(packed, "identity") {
		return Picture{}, ErrNotPicture
	}
	if response.ContentLength > c.options.MaxBytes {
		return Picture{}, ErrTooLarge
	}

	head := make([]byte, sniffBytes)
	n, err := io.ReadFull(response.Body, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return Picture{}, ErrUnavailable
	}
	head = head[:n]

	kind, ok := TypeOf(head)
	if !ok {
		return Picture{}, ErrNotPicture
	}
	picture.Type = kind

	sum := sha256.New()
	body := io.LimitReader(io.MultiReader(bytes.NewReader(head), response.Body), c.options.MaxBytes+1)
	written, err := io.Copy(io.MultiWriter(into, sum), body)
	switch {
	case err != nil:
		return Picture{}, ErrUnavailable
	case written > c.options.MaxBytes:
		return Picture{}, ErrTooLarge
	}
	picture.Bytes = written
	sum.Sum(picture.Sum[:0])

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
