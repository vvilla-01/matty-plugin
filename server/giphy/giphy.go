// Package giphy asks GIPHY for what a GIF picker shows, so that GIPHY sees this
// server and not the people who are looking:
//
//   - a page of a search, or of what is trending (Client.Page), made anew from
//     what of GIPHY's answer a picker draws and posts. What GIPHY's own library
//     would report back with (who saw which GIF, whose GIF it is) is left out,
//     and so are the addresses of its advertisers;
//   - one of the pictures in such a page (Client.Picture).
//
// Unlike picfetch, nothing a member types decides which server is asked: it is
// api.giphy.com or one of GIPHY's hosts for pictures, over https with its
// certificate checked, and a redirect leads nowhere else. A request carries the
// key it was given and what is searched for, and nothing about who asked: no
// cookie, no referrer, no address and no id of a reader.
//
// Nothing is kept. Who may ask, how often and how many at once is the caller's.
package giphy

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	apiRoot = "https://api.giphy.com/v1/gifs/"

	// userAgent says what asks, and nothing that tells which server this is.
	userAgent = "MattyPlugin (gifs; +https://github.com/vvilla-01/matty-plugin)"

	// GIPHY's own limits: how many GIFs a page may have for a key that is not
	// approved, and how far a search goes.
	MaxPage     = 50
	defaultPage = 25
	maxOffset   = 4999

	// maxText is the longest search that is passed on, in characters. GIPHY
	// takes 50.
	maxText = 200

	// maxAddress is the longest address of a picture. They have about 250
	// characters.
	maxAddress = 2048

	// maxAnswer is the most a page may take, unpacked: 50 GIFs in all the sizes
	// GIPHY lists are under half of a megabyte.
	maxAnswer = 4 << 20

	// MaxPicture is the most a picture may take. The sizes a picker shows are a
	// tenth of a megabyte to one.
	MaxPicture = 6 << 20

	pageTimeout    = 15 * time.Second
	pictureTimeout = 20 * time.Second

	maxRedirects = 3
)

var (
	// ErrQuery is a search that can't be passed on as it is.
	ErrQuery = errors.New("not a search GIPHY can be asked")

	// ErrAddress is an address that is none of GIPHY's pictures.
	ErrAddress = errors.New("not the address of one of GIPHY's pictures")

	// ErrLimited is GIPHY's limit for the key.
	ErrLimited = errors.New("GIPHY's limit for this key was reached")

	// ErrKey is a key GIPHY doesn't take.
	ErrKey = errors.New("GIPHY does not take this key")

	// ErrRefused is any other answer than what was asked for.
	ErrRefused = errors.New("GIPHY answered with an error")

	// ErrGone is a picture GIPHY doesn't have, or no longer.
	ErrGone = errors.New("GIPHY has no such picture")

	// ErrNoRoom is a picture there is no room for now.
	ErrNoRoom = errors.New("no room for another picture")

	// ErrUnavailable is no answer at all, or one that broke off.
	ErrUnavailable = errors.New("GIPHY could not be reached")
)

var (
	keyShape      = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	languageShape = regexp.MustCompile(`^[A-Za-z]{2}(?:-[A-Za-z]{2,4})?$`)
	pictureHost   = regexp.MustCompile(`^(?:media[0-9]{0,3}|i)\.giphy\.com$`)
)

// Query is one page of a search, or of what is trending when Trending is set.
type Query struct {
	Trending bool

	values url.Values
}

// ParseQuery reads a request for a page as GIPHY's API has it: api_key, q for a
// search, limit, offset, rating and lang. Whatever else stands there, such as
// the id GIPHY's library has for a browser, is not passed on.
func ParseQuery(trending bool, from url.Values) (Query, error) {
	key := from.Get("api_key")
	if !keyShape.MatchString(key) {
		return Query{}, ErrQuery
	}
	values := url.Values{"api_key": {key}, "rating": {"g"}}

	if !trending {
		text := from.Get("q")
		if strings.TrimSpace(text) == "" || !utf8.ValidString(text) || utf8.RuneCountInString(text) > maxText {
			return Query{}, ErrQuery
		}
		values.Set("q", text)
		if language := from.Get("lang"); languageShape.MatchString(language) {
			values.Set("lang", language)
		}
	}

	for name, limits := range map[string][3]int{"limit": {defaultPage, 1, MaxPage}, "offset": {0, 0, maxOffset}} {
		number := limits[0]
		if text := from.Get(name); text != "" {
			var err error
			if number, err = strconv.Atoi(text); err != nil {
				return Query{}, ErrQuery
			}
		}
		values.Set(name, strconv.Itoa(min(max(number, limits[1]), limits[2])))
	}

	switch rating := from.Get("rating"); rating {
	case "g", "pg", "pg-13", "r":
		values.Set("rating", rating)
	}

	return Query{Trending: trending, values: values}, nil
}

// Direct is the address at which GIPHY itself answers q. It holds the key.
func (q Query) Direct() string {
	kind := "search"
	if q.Trending {
		kind = "trending"
	}

	return apiRoot + kind + "?" + q.values.Encode()
}

// Address is the address of one of GIPHY's pictures, as ParsePicture found it to be.
type Address struct {
	text string
}

// ParsePicture reads the address of a GIF or a WebP at one of GIPHY's hosts for
// pictures.
func ParsePicture(text string) (Address, error) {
	if len(text) > maxAddress {
		return Address{}, ErrAddress
	}
	at, err := url.Parse(text)
	if err != nil || at.Scheme != "https" || at.User != nil || at.Opaque != "" || at.Fragment != "" || !pictureHost.MatchString(at.Host) {
		return Address{}, ErrAddress
	}
	if !strings.HasSuffix(at.Path, ".gif") && !strings.HasSuffix(at.Path, ".webp") {
		return Address{}, ErrAddress
	}

	return Address{text: at.String()}, nil
}

func (a Address) String() string { return a.text }

// Page is one page of GIFs in the form of GIPHY's own answer, so that what reads
// that reads this, GIPHY's library for the web included.
type Page struct {
	Data       []GIF      `json:"data"`
	Pagination Pagination `json:"pagination"`
	Meta       Meta       `json:"meta"`
}

// GIF is what of one a picker draws and posts. URL is its page at GIPHY.
type GIF struct {
	Type    string           `json:"type"`
	ID      string           `json:"id"`
	URL     string           `json:"url,omitempty"`
	Title   string           `json:"title"`
	AltText string           `json:"alt_text,omitempty"`
	Images  map[string]Image `json:"images"`
}

// Image is one size of it, with its addresses as a GIF and as a WebP.
type Image struct {
	Width  number `json:"width"`
	Height number `json:"height"`
	URL    string `json:"url"`
	WebP   string `json:"webp,omitempty"`
}

// Pagination is where the page stands, by GIPHY's own count. The total is not
// there when GIPHY doesn't say.
type Pagination struct {
	Total  *int `json:"total_count,omitempty"`
	Count  int  `json:"count"`
	Offset int  `json:"offset"`
}

// Meta is GIPHY's word on its answer. Its library takes one without an id for
// something made up.
type Meta struct {
	Status   int    `json:"status"`
	Message  string `json:"msg"`
	Response string `json:"response_id"`
}

// Posted is the size that is posted: its address as a GIF is what goes into the
// message, so it is always GIPHY's own.
const Posted = "fixed_height"

// shown is the sizes a picker shows. GIPHY's library for the web goes by the
// shape of the original, and shows it where it is the one that fits.
var shown = []string{"original", Posted, "fixed_width", "fixed_height_small", "fixed_width_small"}

// number is a number GIPHY writes as a text, and might write as a number.
type number string

func (n *number) UnmarshalJSON(raw []byte) error {
	text := strings.Trim(string(raw), `"`)
	if _, err := strconv.ParseUint(text, 10, 31); err != nil {
		text = "0"
	}
	*n = number(text)

	return nil
}

// Client asks GIPHY. The zero value does not work: see New.
type Client struct {
	http *http.Client
}

// New makes a Client. Its connections are kept and used again, since they all
// lead to GIPHY: a page of previews would otherwise begin with fifty handshakes.
func New() *Client { return newClient(newTransport()) }

var dialer = &net.Dialer{Timeout: 5 * time.Second}

func newTransport() *http.Transport {
	return &http.Transport{
		Proxy: http.ProxyFromEnvironment,

		// An attempt goes on when whoever wanted it has left, so it has an end
		// of its own: behind a firewall that says nothing they would pile up.
		DialContext: dialer.DialContext,

		// Everything to one of GIPHY's hosts goes through one connection. One
		// that died without a word would take all there is to it, for minutes:
		// so it is asked whether it is there when it has been silent.
		HTTP2: &http.HTTP2Config{SendPingTimeout: 5 * time.Second, PingTimeout: 5 * time.Second},

		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
		ForceAttemptHTTP2:      true,
		TLSHandshakeTimeout:    5 * time.Second,
		ResponseHeaderTimeout:  10 * time.Second,
		MaxIdleConns:           32,
		MaxIdleConnsPerHost:    8,
		IdleConnTimeout:        time.Minute,
		MaxResponseHeaderBytes: 64 << 10,
	}
}

func newClient(transport http.RoundTripper) *Client {
	return &Client{http: &http.Client{
		Transport: transport,
		CheckRedirect: func(next *http.Request, via []*http.Request) error {
			// GIPHY's API has no reason to send anybody elsewhere, and the key
			// would go along.
			if _, err := ParsePicture(via[0].URL.String()); err != nil || len(via) > maxRedirects {
				return ErrRefused
			}
			if _, err := ParsePicture(next.URL.String()); err != nil {
				return ErrRefused
			}
			next.Header.Del("Referer")

			return nil
		},
	}}
}

// Close lets go of the connections nothing is using.
func (c *Client) Close() { c.http.CloseIdleConnections() }

// get asks for address and has read take the answer. No error it returns says
// the address, which can hold a key and what somebody searched for.
func (c *Client) get(ctx context.Context, timeout time.Duration, address, accept string, read func(*http.Response) error) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return ErrRefused
	}
	request.Header.Set("User-Agent", userAgent)
	request.Header.Set("Accept", accept)

	response, err := c.http.Do(request)
	if err != nil {
		if errors.Is(err, ErrRefused) {
			return ErrRefused
		}

		return ErrUnavailable
	}
	defer response.Body.Close()

	return read(response)
}

// Page is the page q asks for. Every address of a picture in it is what picture
// makes of GIPHY's, but for that of the size that is posted, as a GIF. An
// address that is none of GIPHY's pictures is left blank. A GIF that could not
// be posted is left out, and so is one without a WebP of the size that is
// posted: GIPHY's library shows the GIF then, whose address is GIPHY's own.
func (c *Client) Page(ctx context.Context, q Query, picture func(Address) string) (Page, error) {
	page := Page{Data: []GIF{}}

	err := c.get(ctx, pageTimeout, q.Direct(), "application/json", func(response *http.Response) error {
		switch response.StatusCode {
		case http.StatusOK:
		case http.StatusTooManyRequests:
			return ErrLimited
		case http.StatusUnauthorized, http.StatusForbidden:
			return ErrKey
		default:
			return ErrRefused
		}

		var answer struct {
			Data       []json.RawMessage `json:"data"`
			Pagination Pagination        `json:"pagination"`
			Meta       Meta              `json:"meta"`
		}
		body := &io.LimitedReader{R: response.Body, N: maxAnswer + 1}
		if err := json.NewDecoder(body).Decode(&answer); err != nil {
			var syntax *json.SyntaxError
			var kind *json.UnmarshalTypeError
			if body.N <= 0 || errors.As(err, &syntax) || errors.As(err, &kind) {
				return ErrRefused
			}

			return ErrUnavailable
		}

		for _, raw := range answer.Data {
			var gif GIF
			if json.Unmarshal(raw, &gif) != nil || gif.ID == "" {
				continue
			}
			if gif = gif.rewritten(picture); gif.Images[Posted].URL != "" && gif.Images[Posted].WebP != "" {
				page.Data = append(page.Data, gif)
			}
		}
		page.Pagination, page.Meta = answer.Pagination, answer.Meta
		if page.Meta.Response == "" {
			page.Meta.Response = "none"
		}

		return nil
	})
	if err != nil {
		return Page{}, err
	}

	return page, nil
}

func (g GIF) rewritten(picture func(Address) string) GIF {
	images := map[string]Image{}
	for _, size := range shown {
		image, known := g.Images[size]
		if !known {
			continue
		}
		at := func(text string) string {
			address, err := ParsePicture(text)
			if err != nil {
				return ""
			}

			return picture(address)
		}
		if size != Posted {
			image.URL = at(image.URL)
		} else if _, err := ParsePicture(image.URL); err != nil {
			image.URL = ""
		}
		image.WebP = at(image.WebP)
		images[size] = image
	}
	g.Images = images

	// A link, so nothing but one to GIPHY.
	if at, err := url.Parse(g.URL); err != nil || at.Scheme != "https" || at.Host != "giphy.com" && !strings.HasSuffix(at.Host, ".giphy.com") {
		g.URL = ""
	}

	return g
}

// Picture is one of GIPHY's pictures, whole, and what kind it is by its first
// bytes: a GIF or a WebP. Before any of it is read, room is asked whether there
// is room for its size, or for the largest there can be where GIPHY doesn't say.
func (c *Client) Picture(ctx context.Context, address Address, room func(size int) bool) (body []byte, kind string, err error) {
	err = c.get(ctx, pictureTimeout, address.text, "image/webp, image/gif", func(response *http.Response) error {
		switch response.StatusCode {
		case http.StatusOK:
		case http.StatusNotFound, http.StatusGone, http.StatusForbidden, http.StatusUnavailableForLegalReasons:
			return ErrGone
		default:
			return ErrRefused
		}
		if response.ContentLength > MaxPicture {
			return ErrRefused
		}

		size := MaxPicture
		if response.ContentLength >= 0 {
			size = int(response.ContentLength)
		}
		if !room(size) {
			return ErrNoRoom
		}

		// In one piece of the right size, so that it takes no more than that.
		var whole bytes.Buffer
		if response.ContentLength >= 0 {
			whole.Grow(size + bytes.MinRead)
		}
		if _, err := whole.ReadFrom(io.LimitReader(response.Body, int64(size)+1)); err != nil {
			return ErrUnavailable
		}
		body = whole.Bytes()
		if kind = http.DetectContentType(body); len(body) > size || kind != "image/gif" && kind != "image/webp" {
			return ErrRefused
		}

		return nil
	})
	if err != nil {
		return nil, "", err
	}

	return body, kind, nil
}
