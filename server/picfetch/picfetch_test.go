package picfetch

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/net/dns/dnsmessage"
)

const (
	gifBytes  = "GIF89a\x01\x00\x01\x00\x80\x00\x00\x00\x00\x00\xff\xff\xff!\xf9\x04\x01\x00\x00\x00\x00,\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02\x02D\x01\x00;"
	pngBytes  = "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"
	jpegBytes = "\xff\xd8\xff\xe0\x00\x10JFIF\x00"
	webpBytes = "RIFF\x24\x00\x00\x00WEBPVP8 "
)

// web is every site there is, on this machine: by name and path, over http
// and https alike.
type web struct {
	t     *testing.T
	pages map[string]http.HandlerFunc
	http  *httptest.Server
	https *httptest.Server

	lock  sync.Mutex
	asked []*http.Request
}

func newWeb(t *testing.T) *web {
	t.Helper()

	w := &web{t: t, pages: map[string]http.HandlerFunc{}}
	handler := http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		w.lock.Lock()
		w.asked = append(w.asked, r.Clone(context.Background()))
		page := w.pages[r.Host+r.URL.Path]
		w.lock.Unlock()

		if page == nil {
			http.NotFound(out, r)
			return
		}
		page(out, r)
	})
	w.http, w.https = httptest.NewServer(handler), httptest.NewUnstartedServer(handler)
	w.https.StartTLS()
	t.Cleanup(w.http.Close)
	t.Cleanup(w.https.Close)

	return w
}

func (w *web) count() int {
	w.lock.Lock()
	defer w.lock.Unlock()

	return len(w.asked)
}

// client reaches the web whatever a site is called. Its certificate is for
// example.com and what is under it.
func (w *web) client(options Options) *Client {
	pool := x509.NewCertPool()
	pool.AddCert(w.https.Certificate())
	options.rootCAs = pool
	options.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		at := w.http.Listener.Addr().String()
		if strings.HasSuffix(address, ":443") {
			at = w.https.Listener.Addr().String()
		}

		return (&net.Dialer{}).DialContext(ctx, network, at)
	}
	if options.own == nil {
		options.own = noOwnPlaces()
	}
	if options.MaxBytes == 0 {
		options.MaxBytes = 1 << 20
	}

	return New(options)
}

func noOwnPlaces() *ownPlaces {
	return &ownPlaces{ifaces: func() ([]net.Addr, error) { return nil, nil }, now: time.Now}
}

func body(kind, text string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", kind)
		_, _ = io.WriteString(w, text)
	}
}

func to(address string, status int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", address)
		w.WriteHeader(status)
	}
}

func parsed(t *testing.T, raw string) Address {
	t.Helper()
	address, err := ParseAddress(raw)
	require.NoError(t, err, raw)

	return address
}

func fetch(t *testing.T, c *Client, raw string) (Picture, string, error) {
	t.Helper()
	var into bytes.Buffer
	picture, err := c.Fetch(context.Background(), parsed(t, raw), Asking{}, &into)

	return picture, into.String(), err
}

func TestAPictureIsCopiedAsItIs(t *testing.T) {
	w := newWeb(t)
	w.pages["example.com/a.gif"] = func(out http.ResponseWriter, _ *http.Request) {
		out.Header().Set("ETag", `"one"`)
		out.Header().Set("Last-Modified", "Mon, 28 Dec 2026 12:00:00 GMT")
		out.Header().Set("Cache-Control", "public, max-age=600")
		_, _ = io.WriteString(out, gifBytes)
	}
	c := w.client(Options{})

	for _, scheme := range []string{"http", "https"} {
		picture, got, err := fetch(t, c, scheme+"://example.com/a.gif")
		require.NoError(t, err, scheme)
		require.Equal(t, gifBytes, got)
		require.Equal(t, Picture{
			Type: "image/gif", Bytes: int64(len(gifBytes)), Sum: sha256.Sum256([]byte(gifBytes)),
			ETag: `"one"`, Modified: "Mon, 28 Dec 2026 12:00:00 GMT", Fresh: 10 * time.Minute, HasFresh: true,
			Reached: []netip.Addr{netip.MustParseAddr("127.0.0.1")},
		}, picture)
	}
}

func TestARequestSaysNothingOfWhoAskedOrFromWhere(t *testing.T) {
	w := newWeb(t)
	w.pages["example.com/a.gif"] = func(out http.ResponseWriter, r *http.Request) {
		http.SetCookie(out, &http.Cookie{Name: "seen", Value: "you", Domain: "example.com", Path: "/"})
		to("https://b.example.com/a.gif", http.StatusFound)(out, r)
	}
	w.pages["b.example.com/a.gif"] = body("image/gif", gifBytes)
	c := w.client(Options{})

	for range 2 {
		_, _, err := fetch(t, c, "https://example.com/a.gif")
		require.NoError(t, err)
	}

	require.Len(t, w.asked, 4)
	for _, r := range w.asked {
		require.Equal(t, http.MethodGet, r.Method)
		names := []string{}
		for name := range r.Header {
			names = append(names, name)
		}
		require.ElementsMatch(t, []string{"User-Agent", "Accept", "Accept-Encoding", "Connection"}, names)
		require.Equal(t, userAgent, r.UserAgent())
		require.Equal(t, "identity", r.Header.Get("Accept-Encoding"))
	}
}

func TestNoProxyFromTheEnvironmentIsUsed(t *testing.T) {
	require.Nil(t, New(Options{}).http.Transport.(*http.Transport).Proxy)
	require.Nil(t, New(Options{}).http.Jar)
}

func TestOnlyWhatIsAPictureByItsBytesIsTaken(t *testing.T) {
	w := newWeb(t)
	c := w.client(Options{})

	for text, kind := range map[string]string{gifBytes: "image/gif", pngBytes: "image/png", jpegBytes: "image/jpeg", webpBytes: "image/webp"} {
		w.pages["example.com/x"] = body("text/html", text)
		picture, got, err := fetch(t, c, "https://example.com/x")
		require.NoError(t, err)
		require.Equal(t, kind, picture.Type)
		require.Equal(t, text, got)
	}

	for name, text := range map[string]string{
		"nothing":     "",
		"a page":      "<html><script>alert(1)</script></html>",
		"an svg":      `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`,
		"an xml svg":  `<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg"/>`,
		"an icon":     "\x00\x00\x01\x00\x01\x00",
		"a bitmap":    "BM\x00\x00\x00\x00",
		"a video":     "\x00\x00\x00\x18ftypmp42",
		"a pdf":       "%PDF-1.7",
		"half a name": "GIF8",
	} {
		w.pages["example.com/x"] = body("image/gif", text)
		_, got, err := fetch(t, c, "https://example.com/x")
		require.ErrorIs(t, err, ErrNotPicture, name)
		require.Empty(t, got, "nothing of it is passed on")
	}

	// Packed, it is not what its first bytes would say, and could unpack to
	// anything.
	var packed bytes.Buffer
	zipper := gzip.NewWriter(&packed)
	_, _ = zipper.Write([]byte(gifBytes))
	_ = zipper.Close()
	w.pages["example.com/x"] = func(out http.ResponseWriter, _ *http.Request) {
		out.Header().Set("Content-Encoding", "gzip")
		_, _ = out.Write(packed.Bytes())
	}
	_, _, err := fetch(t, c, "https://example.com/x")
	require.ErrorIs(t, err, ErrNotPicture)
}

func TestAPicturePastTheLimitIsLeft(t *testing.T) {
	w := newWeb(t)
	c := w.client(Options{MaxBytes: 1000})
	exact := gifBytes + strings.Repeat("x", 1000-len(gifBytes))

	w.pages["example.com/fits"] = body("image/gif", exact)
	_, got, err := fetch(t, c, "https://example.com/fits")
	require.NoError(t, err)
	require.Equal(t, exact, got)

	// Said up front, nothing is read.
	w.pages["example.com/says"] = body("image/gif", exact+"x")
	_, got, err = fetch(t, c, "https://example.com/says")
	require.ErrorIs(t, err, ErrTooLarge)
	require.Empty(t, got)

	// Not said, and without an end: no more than one byte past the limit.
	w.pages["example.com/endless"] = func(out http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(out, gifBytes)
		for r.Context().Err() == nil {
			if _, err := io.WriteString(out, strings.Repeat("x", 4096)); err != nil {
				return
			}
			out.(http.Flusher).Flush()
		}
	}
	_, got, err = fetch(t, c, "https://example.com/endless")
	require.ErrorIs(t, err, ErrTooLarge)
	require.LessOrEqual(t, len(got), 1001)
}

// A picture of a million bytes sent a byte at a time, each with a long note
// beside it, is hundreds of times that on the way.
func TestWhatComesOverTheNetworkIsBoundedToo(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()
	var sent atomic.Int64
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = conn.Read(make([]byte, 4096))
		_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n")
		pieces := ""
		for i := range len(gifBytes) {
			pieces += "1;" + strings.Repeat("x", 1000) + "\r\n" + gifBytes[i:i+1] + "\r\n"
		}
		for range 5000 {
			n, err := io.WriteString(conn, pieces)
			sent.Add(int64(n))
			if err != nil {
				return
			}
		}
	}()

	c := newWeb(t).client(Options{MaxBytes: 1 << 20, dial: nil})
	c.http.Transport.(*http.Transport).DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, listener.Addr().String())
		return &meteredConn{Conn: conn, on: ctx.Value(tripKey{}).(*trip), most: 2 << 20}, err
	}
	_, _, err = fetch(t, c, "http://example.com/a.gif")
	require.Error(t, err)
	require.Less(t, sent.Load(), int64(16<<20), "with what was still on its way")

	// And it is there without a test's help.
	ctx := context.WithValue(context.Background(), tripKey{}, &trip{own: &ownNow{}})
	w := newWeb(t)
	conn, err := w.client(Options{MaxBytes: 100}).http.Transport.(*http.Transport).DialContext(ctx, "tcp", "example.com:80")
	require.NoError(t, err)
	defer conn.Close()
	require.EqualValues(t, 125+wrapping, conn.(*meteredConn).most)
}

func TestAnAnswerCutShortIsNoPicture(t *testing.T) {
	w := newWeb(t)
	w.pages["example.com/cut"] = func(out http.ResponseWriter, _ *http.Request) {
		out.Header().Set("Content-Length", "5000")
		_, _ = io.WriteString(out, gifBytes)
	}

	_, _, err := fetch(t, w.client(Options{}), "https://example.com/cut")
	require.ErrorIs(t, err, ErrUnavailable)
}

func TestASlowAnswerIsGivenUp(t *testing.T) {
	w := newWeb(t)
	w.pages["example.com/slow"] = func(out http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(out, gifBytes)
		for range 200 {
			_, _ = io.WriteString(out, "x")
			out.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}

	for name, options := range map[string]Options{
		"in all":                   {timeout: 200 * time.Millisecond},
		"by its pace, long before": {timeout: time.Minute, pace: 200 * time.Millisecond},
	} {
		began := time.Now()
		_, _, err := fetch(t, w.client(options), "https://example.com/slow")
		require.ErrorIs(t, err, ErrUnavailable, name)
		require.Less(t, time.Since(began), 2*time.Second, name)
	}

	// A large picture on a slow line comes through.
	w.pages["example.com/large"] = func(out http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(out, gifBytes)
		for range 10 {
			_, _ = io.WriteString(out, strings.Repeat("x", paceBytes))
			out.(http.Flusher).Flush()
			time.Sleep(50 * time.Millisecond)
		}
	}
	_, got, err := fetch(t, w.client(Options{timeout: time.Minute, pace: 100 * time.Millisecond}), "https://example.com/large")
	require.NoError(t, err)
	require.Len(t, got, len(gifBytes)+10*paceBytes)
}

func TestWhatAnAnswerMeans(t *testing.T) {
	w := newWeb(t)
	c := w.client(Options{})

	for status, want := range map[int]error{
		404: ErrGone, 410: ErrGone, 451: ErrGone,
		401: ErrGone, 403: ErrGone,
		204: ErrUnavailable, 206: ErrUnavailable, 304: ErrUnavailable,
		429: ErrUnavailable, 500: ErrUnavailable, 503: ErrUnavailable,
	} {
		w.pages["example.com/x"] = func(out http.ResponseWriter, _ *http.Request) {
			out.WriteHeader(status)
			if status != 204 && status != 304 {
				_, _ = io.WriteString(out, gifBytes)
			}
		}
		_, got, err := fetch(t, c, "https://example.com/x")
		require.ErrorIs(t, err, want, status)
		require.Empty(t, got)
	}

	// Nothing an error says could tell anybody what was asked or found.
	w.pages["example.com/x"] = nil
	_, _, err := fetch(t, c, "https://unknown.test/x?token=secret")
	require.Equal(t, ErrUnavailable, err)
}

func TestTheSiteIsAskedWhetherThePictureStillStands(t *testing.T) {
	w := newWeb(t)
	w.pages["example.com/a.gif"] = func(out http.ResponseWriter, r *http.Request) {
		out.Header().Set("ETag", `"one"`)
		out.Header().Set("Cache-Control", "max-age=60")
		if r.Header.Get("If-None-Match") == `"one"` {
			out.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = io.WriteString(out, gifBytes)
	}
	c := w.client(Options{})

	var into bytes.Buffer
	picture, err := c.Fetch(context.Background(), parsed(t, "https://example.com/a.gif"), Asking{ETag: `"one"`, Modified: "then"}, &into)
	require.NoError(t, err)
	require.True(t, picture.Same)
	require.Equal(t, time.Minute, picture.Fresh)
	require.Zero(t, into.Len())
	require.Equal(t, "then", w.asked[0].Header.Get("If-Modified-Since"))

	picture, err = c.Fetch(context.Background(), parsed(t, "https://example.com/a.gif"), Asking{ETag: `"two"`}, &into)
	require.NoError(t, err)
	require.False(t, picture.Same)
	require.Equal(t, gifBytes, into.String())
}

func TestASiteThatWantsNoCopyIsNotCopied(t *testing.T) {
	w := newWeb(t)
	c := w.client(Options{})

	for _, header := range []string{"no-store", "private, max-age=600", "max-age=1, No-Store"} {
		w.pages["example.com/x"] = func(out http.ResponseWriter, r *http.Request) {
			out.Header().Set("Cache-Control", header)
			if r.Header.Get("If-None-Match") != "" {
				out.WriteHeader(http.StatusNotModified)
				return
			}
			_, _ = io.WriteString(out, gifBytes)
		}
		_, got, err := fetch(t, c, "https://example.com/x")
		require.ErrorIs(t, err, ErrNotForKeeping, header)
		require.Empty(t, got)

		_, err = c.Fetch(context.Background(), parsed(t, "https://example.com/x"), Asking{ETag: `"one"`}, io.Discard)
		require.ErrorIs(t, err, ErrNotForKeeping, header)
	}
}

func TestHowLongASiteSaysAPictureHolds(t *testing.T) {
	for _, c := range []struct {
		headers []string
		refused bool
		fresh   time.Duration
		said    bool
	}{
		{nil, false, 0, false},
		{[]string{"public"}, false, 0, false},
		{[]string{"max-age=60"}, false, time.Minute, true},
		{[]string{"public", "Max-Age=\"60\""}, false, time.Minute, true},
		{[]string{"max-age=60, s-maxage=120"}, false, 2 * time.Minute, true},
		{[]string{"s-maxage=120, max-age=60"}, false, 2 * time.Minute, true},
		{[]string{"no-cache"}, false, 0, true},
		{[]string{"max-age=-1"}, false, 0, false},
		{[]string{"max-age=x"}, false, 0, false},
		{[]string{"max-age=9223372036854775807"}, false, 366 * 24 * time.Hour, true},
		{[]string{"max-age=92233720368547758070"}, false, 0, false},
		{[]string{"private"}, true, 0, false},
	} {
		refused, fresh, said := keeping(c.headers)
		require.Equal(t, c.refused, refused, c.headers)
		require.Equal(t, c.fresh, fresh, c.headers)
		require.Equal(t, c.said, said, c.headers)
	}
}

func TestAValidatorIsOnlySentBackWhenItIsPlain(t *testing.T) {
	require.Equal(t, `W/"abc"`, validator(`W/"abc"`))
	require.Empty(t, validator("a\nb"))
	require.Empty(t, validator("ü"))
	require.Empty(t, validator(strings.Repeat("a", maxValidator+1)))
}

func TestARedirectKeepsToTheRules(t *testing.T) {
	w := newWeb(t)
	except, _ := ParseHosts("left.example.com")
	c := w.client(Options{Except: except, Own: []string{"own.example.com"}})
	w.pages["b.example.com/a.gif"] = body("image/gif", gifBytes)

	for _, status := range []int{301, 302, 303, 307, 308} {
		w.pages["example.com/x"] = to("https://b.example.com/a.gif", status)
		_, got, err := fetch(t, c, "https://example.com/x")
		require.NoError(t, err)
		require.Equal(t, gifBytes, got)
	}

	// From http to https is a step up, and followed.
	_, _, err := fetch(t, c, "http://example.com/x")
	require.NoError(t, err)

	for _, address := range []string{
		"http://b.example.com/a.gif", // down from https
		"https://left.example.com/a.gif",
		"https://own.example.com/a.gif",
		"https://127.0.0.1/a.gif",
		"https://[::1]/a.gif",
		"https://localhost/a.gif",
		"https://b.example.com:8443/a.gif",
		"https://user@b.example.com/a.gif",
		"file:///etc/passwd",
		"ftp://b.example.com/a.gif",
		"gopher://b.example.com/",
	} {
		w.pages["example.com/x"] = to(address, http.StatusFound)
		before := w.count()
		_, _, err := fetch(t, c, "https://example.com/x")
		require.ErrorIs(t, err, ErrUnavailable, address)
		require.Equal(t, before+1, w.count(), "nothing is asked there: %s", address)
	}
}

func TestRedirectsEnd(t *testing.T) {
	w := newWeb(t)
	c := w.client(Options{})

	w.pages["example.com/a"] = body("image/gif", gifBytes)
	for i := range 6 {
		next := "https://example.com/" + strings.Repeat("a", i+1)
		w.pages["example.com/"+strings.Repeat("a", i+2)] = to(next, http.StatusFound)
	}

	_, _, err := fetch(t, c, "https://example.com/aaaaaa")
	require.NoError(t, err, "five")
	_, _, err = fetch(t, c, "https://example.com/aaaaaaa")
	require.ErrorIs(t, err, ErrUnavailable, "six")

	w.pages["example.com/round"] = to("https://example.com/round", http.StatusFound)
	_, _, err = fetch(t, c, "https://example.com/round")
	require.ErrorIs(t, err, ErrUnavailable)
}

func TestSitesLeftAloneAndItsOwnNamesAreNeverAsked(t *testing.T) {
	w := newWeb(t)
	except, _ := ParseHosts("giphy.com")
	c := w.client(Options{Except: except, Own: []string{"chat.example.com", "10.0.0.7"}})

	for _, address := range []string{
		"https://media0.giphy.com/a.gif", "https://giphy.com/a.gif", "https://CHAT.example.com/a.gif", "https://chat.example.com./a.gif",
	} {
		_, _, err := fetch(t, c, address)
		require.ErrorIs(t, err, ErrAddress, address)
	}
	require.Zero(t, w.count())
	require.False(t, c.Asks(Address{}))

	// Under its own name is somebody else's, as far as the name goes.
	require.True(t, c.Asks(parsed(t, "https://pictures.chat.example.com/a.gif")))
}

func TestACertificateHasToBeTheSites(t *testing.T) {
	w := newWeb(t)
	w.pages["elsewhere.test/a.gif"] = body("image/gif", gifBytes)

	_, _, err := fetch(t, w.client(Options{}), "https://elsewhere.test/a.gif")
	require.ErrorIs(t, err, ErrUnavailable)
	require.Zero(t, w.count())
}

// names is a resolver that answers with whatever answer gives for a name at
// the time, as a hostile name server would. None is a name that doesn't
// exist.
func names(answer func(name string) []string) *net.Resolver {
	return &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			for {
				var length [2]byte
				if _, err := io.ReadFull(server, length[:]); err != nil {
					return
				}
				query := make([]byte, binary.BigEndian.Uint16(length[:]))
				if _, err := io.ReadFull(server, query); err != nil {
					return
				}
				var parser dnsmessage.Parser
				header, err := parser.Start(query)
				if err != nil {
					return
				}
				question, err := parser.Question()
				if err != nil {
					return
				}

				addrs := answer(strings.TrimSuffix(question.Name.String(), "."))
				reply := dnsmessage.Header{ID: header.ID, Response: true, Authoritative: true}
				if len(addrs) == 0 {
					reply.RCode = dnsmessage.RCodeNameError
				}
				builder := dnsmessage.NewBuilder(nil, reply)
				_ = builder.StartQuestions()
				_ = builder.Question(question)
				_ = builder.StartAnswers()
				record := dnsmessage.ResourceHeader{Name: question.Name, Class: dnsmessage.ClassINET, TTL: 1}
				for _, text := range addrs {
					addr := netip.MustParseAddr(text)
					switch {
					case question.Type == dnsmessage.TypeA && addr.Is4():
						_ = builder.AResource(record, dnsmessage.AResource{A: addr.As4()})
					case question.Type == dnsmessage.TypeAAAA && addr.Is6():
						_ = builder.AAAAResource(record, dnsmessage.AAAAResource{AAAA: addr.As16()})
					}
				}
				packed, err := builder.Finish()
				if err != nil {
					return
				}
				binary.BigEndian.PutUint16(length[:], uint16(len(packed)))
				if _, err := server.Write(append(length[:], packed...)); err != nil {
					return
				}
			}
		}()

		return client, nil
	}}
}

// The whole way: a name resolved by a hostile name server, and the connection
// stopped before it is made. Nothing here overrides the rules.
func TestANameThatLeadsInsideIsStoppedAtTheConnection(t *testing.T) {
	six, err := net.Listen("tcp6", "[::1]:0")
	hasSix := err == nil
	if hasSix {
		_ = six.Close()
	}

	for _, addr := range []string{
		"127.0.0.1", "10.0.0.7", "172.16.3.4", "192.168.1.1", "169.254.169.254", "100.64.0.1", "0.0.0.0", "255.255.255.255",
		"::1", "fe80::1", "fd00::1", "::ffff:127.0.0.1", "64:ff9b::7f00:1", "2002:7f00:1::1",
	} {
		c := New(Options{MaxBytes: 1000, resolver: names(func(string) []string { return []string{addr} }), timeout: 5 * time.Second})

		// The rule itself, only watched.
		var stopped atomic.Int32
		rule := c.options.allowed
		c.options.allowed = func(at netip.Addr) bool {
			allowed := rule(at)
			if !allowed {
				stopped.Add(1)
			}

			return allowed
		}

		_, got, err := fetch(t, c, "http://inside.example.com/a.gif")
		require.ErrorIs(t, err, ErrUnavailable, addr)
		require.Empty(t, got)
		if hasSix || netip.MustParseAddr(addr).Unmap().Is4() {
			require.EqualValues(t, 1, stopped.Load(), "by the rule, not for want of an answer: %s", addr)
		}
	}
}

// Two answers in a row that differ are what a check of the name alone would
// miss: the address that is checked is the one that is connected to.
func TestANameThatChangesItsMindIsCheckedWhereItLeads(t *testing.T) {
	var asked atomic.Int32
	c := New(Options{MaxBytes: 1000, timeout: 5 * time.Second, resolver: names(func(name string) []string {
		if name == "chat.example.com" || asked.Add(1) <= 2 { // once for each family
			return []string{"93.184.216.34"}
		}

		return []string{"127.0.0.1"}
	}), Own: []string{"chat.example.com"}})

	var checked []string
	rule := c.options.allowed
	c.options.allowed = func(at netip.Addr) bool {
		checked = append(checked, at.String())
		return rule(at)
	}

	for range 2 {
		_, _, err := fetch(t, c, "http://rebind.example.net/a.gif")
		require.ErrorIs(t, err, ErrUnavailable)
	}
	require.Equal(t, []string{"93.184.216.34", "127.0.0.1"}, checked)
}

func TestEveryConnectionIsChecked(t *testing.T) {
	c := New(Options{})
	own := &ownNow{six: true, places: []netip.Prefix{netip.MustParsePrefix("93.184.216.34/32"), netip.MustParsePrefix("2606:4700:1::/48")}}

	for address, allowed := range map[string]bool{
		"93.184.216.35:443":      true,
		"93.184.216.35:80":       true,
		"[2606:4700:2::1]:443":   true,
		"93.184.216.35:22":       false,
		"93.184.216.35:8080":     false,
		"93.184.216.34:443":      false, // one of its own
		"[2606:4700:1::1]:443":   false,
		"127.0.0.1:80":           false,
		"[::ffff:10.0.0.1]:80":   false,
		"[fe80::1%eth0]:80":      false,
		"169.254.169.254:80":     false,
		"[2606:4700:1::1%x]:443": false,
		"nonsense":               false,
	} {
		network := "tcp4"
		if strings.HasPrefix(address, "[") {
			network = "tcp6"
		}
		ctx := context.WithValue(context.Background(), tripKey{}, &trip{own: own})
		err := c.control(ctx, network, address, nil)
		require.Equal(t, allowed, err == nil, address)
	}

	require.Error(t, c.control(context.WithValue(context.Background(), tripKey{}, &trip{own: own}), "udp4", "93.184.216.35:443", nil))
	require.Error(t, c.control(context.Background(), "tcp4", "93.184.216.35:443", nil), "never without the places")
}

func TestWhereItsOwnNamesLeadIsNeverAsked(t *testing.T) {
	var lookups atomic.Int32
	failing := false
	now := time.Now()
	home := &net.IPNet{IP: net.ParseIP("203.0.113.9").To4(), Mask: net.CIDRMask(24, 32)}
	six := &net.IPNet{IP: net.ParseIP("2a01:db8:1:2::3"), Mask: net.CIDRMask(64, 128)}

	own := &ownPlaces{
		names: []string{"chat.example.com", "missing.example.com"},
		lookup: func(_ context.Context, _, host string) ([]netip.Addr, error) {
			lookups.Add(1)
			switch {
			case host == "missing.example.com":
				return nil, &net.DNSError{Err: "no such host", IsNotFound: true}
			case failing:
				return nil, &net.DNSError{Err: "server misbehaving", IsTemporary: true}
			}

			return []netip.Addr{netip.MustParseAddr("::ffff:93.184.216.34"), netip.MustParseAddr("2606:4700:1:2::3")}, nil
		},
		ifaces: func() ([]net.Addr, error) { return []net.Addr{home, six, &net.UnixAddr{}}, nil },
		now:    func() time.Time { return now },
	}

	found, err := own.list(context.Background())
	require.NoError(t, err)
	require.True(t, found.six)
	require.ElementsMatch(t, []netip.Prefix{
		netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("2a01:db8:1::/48"),
		netip.MustParsePrefix("93.184.216.34/32"), netip.MustParsePrefix("2606:4700:1::/48"),
	}, found.places)
	require.EqualValues(t, 2, lookups.Load())

	// Remembered for a while, then asked again, and never guessed: a name
	// server that can't answer stops every fetch.
	_, err = own.list(context.Background())
	require.NoError(t, err)
	require.EqualValues(t, 2, lookups.Load())

	failing = true
	now = now.Add(ownFor)
	_, err = own.list(context.Background())
	require.Error(t, err)

	w := newWeb(t)
	w.pages["example.com/a.gif"] = body("image/gif", gifBytes)
	_, _, err = fetch(t, w.client(Options{own: own}), "https://example.com/a.gif")
	require.ErrorIs(t, err, ErrUnavailable)
	require.Zero(t, w.count())

	failing = false
	_, _, err = fetch(t, w.client(Options{own: own}), "https://example.com/a.gif")
	require.NoError(t, err)
}

// At home the names may lead to the house's own network as seen from here, and
// in a container the way out over IPv6 may be the host's: neither says which
// public addresses are its own.
func TestWhenItsOwnAddressIsNotToBeSeen(t *testing.T) {
	container := &net.IPNet{IP: net.ParseIP("172.18.0.2").To4(), Mask: net.CIDRMask(16, 32)}
	local := &net.IPNet{IP: net.ParseIP("fd00:18::2"), Mask: net.CIDRMask(64, 128)}
	told := 0
	seen := []string{"192.168.1.10"}
	place := func(listed ...netip.Prefix) *ownPlaces {
		return &ownPlaces{
			names: []string{"chat.example.com"}, listed: listed, now: time.Now, unsure: func() { told++ },
			ifaces: func() ([]net.Addr, error) { return []net.Addr{container, local}, nil },
			lookup: func(context.Context, string, string) (addrs []netip.Addr, _ error) {
				for _, text := range seen {
					addrs = append(addrs, netip.MustParseAddr(text))
				}

				return addrs, nil
			},
		}
	}
	refused := func(own *ownPlaces, address string) bool {
		found, err := own.list(context.Background())
		require.NoError(t, err)
		network := "tcp4"
		if strings.HasPrefix(address, "[") {
			network = "tcp6"
		}

		return New(Options{}).control(context.WithValue(context.Background(), tripKey{}, &trip{own: found}), network, address, nil) != nil
	}

	require.False(t, refused(place(), "81.2.69.142:80"), "nothing says that it is this house's")
	require.Equal(t, 1, told, "which is told")
	listed, bad := ParseExcept("81.2.69.142")
	require.Zero(t, bad)
	require.True(t, refused(place(listed.Networks...), "81.2.69.142:80"))
	require.False(t, refused(place(listed.Networks...), "81.2.69.143:80"))
	require.Equal(t, 1, told, "and no longer once it is listed")

	// Nor does a name that leads to somebody in front of it say that this
	// machine is on the IPv6 internet itself.
	seen = []string{"104.21.3.4", "2606:4700:1:2::3"}
	require.True(t, refused(place(), "[2a01:4b00:8d1:7700::1]:80"))
	require.Equal(t, 1, told)

	// An address among the names, as the one for voice often is, is itself.
	c := New(Options{Own: []string{"81.2.69.142"}})
	c.places.ifaces = place().ifaces
	found, err := c.places.list(context.Background())
	require.NoError(t, err)
	require.True(t, found.has(netip.MustParseAddr("81.2.69.142")))
	require.False(t, found.has(netip.MustParseAddr("81.2.69.143")))
}

func TestANameWithManyAddressesIsNotAWayToKnockOnAll(t *testing.T) {
	c := New(Options{})
	ctx := context.WithValue(context.Background(), tripKey{}, &trip{own: &ownNow{six: true}})
	tried := 0
	for i := range 400 {
		for network, address := range map[string]string{
			"tcp4": netip.AddrPortFrom(netip.AddrFrom4([4]byte{93, 184, byte(i / 200), byte(i%200 + 1)}), 80).String(),
			"tcp6": netip.AddrPortFrom(netip.MustParseAddr("2606:4700:1::1").Next(), 443).String(),
		} {
			if c.control(ctx, network, address, nil) == nil {
				tried++
			}
		}
	}
	require.Equal(t, 2*maxDials, tried)

	// A redirect is a new site, with tries of its own.
	on := &trip{own: &ownNow{}}
	for range maxDials {
		require.True(t, on.mayDial(netip.MustParseAddr("93.184.216.34")))
	}
	require.False(t, on.mayDial(netip.MustParseAddr("93.184.216.35")))
	require.True(t, on.mayDial(netip.MustParseAddr("2606:4700:1::1")), "counted apart")
	require.True(t, on.sentOn("b.example.com", nil))
	require.True(t, on.mayDial(netip.MustParseAddr("93.184.216.35")))
}

func TestWhatARedirectSaysOfKeeping(t *testing.T) {
	w := newWeb(t)
	w.pages["b.example.com/a.gif"] = func(out http.ResponseWriter, _ *http.Request) {
		out.Header().Set("Cache-Control", "max-age=31536000")
		_, _ = io.WriteString(out, gifBytes)
	}
	c := w.client(Options{})
	on := func(address, says string) http.HandlerFunc {
		return func(out http.ResponseWriter, r *http.Request) {
			if says != "" {
				out.Header().Set("Cache-Control", says)
			}
			to(address, http.StatusFound)(out, r)
		}
	}

	// An address given out for the moment only: not asked any further.
	for _, says := range []string{"no-store", "private", "private, max-age=600"} {
		w.pages["example.com/share"] = on("https://b.example.com/a.gif", says)
		before := w.count()
		_, _, err := fetch(t, c, "https://example.com/share")
		require.ErrorIs(t, err, ErrNotForKeeping, says)
		require.Equal(t, before+1, w.count())
	}

	// Two on the way: the shorter holds, and both are told.
	w.pages["example.com/latest"] = on("https://c.example.com/latest", "max-age=600")
	w.pages["c.example.com/latest"] = on("https://b.example.com/a.gif", "max-age=60")
	picture, _, err := fetch(t, c, "https://example.com/latest")
	require.NoError(t, err)
	require.Equal(t, []string{"c.example.com", "b.example.com"}, picture.Via)
	require.True(t, picture.HasViaFresh)
	require.Equal(t, time.Minute, picture.ViaFresh)
	require.Equal(t, 365*24*time.Hour, picture.Fresh)

	w.pages["example.com/latest"] = on("https://b.example.com/a.gif", "")
	picture, _, err = fetch(t, c, "https://example.com/latest")
	require.NoError(t, err)
	require.False(t, picture.HasViaFresh)
	require.Equal(t, []string{"b.example.com"}, picture.Via)
}

func TestAWriteThatFailsEndsTheFetch(t *testing.T) {
	w := newWeb(t)
	w.pages["example.com/a.gif"] = body("image/gif", gifBytes)

	_, err := w.client(Options{}).Fetch(context.Background(), parsed(t, "https://example.com/a.gif"), Asking{}, brokenWriter{})
	require.Equal(t, ErrUnavailable, err)
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }
