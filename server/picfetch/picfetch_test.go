package picfetch

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/tls"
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
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/net/dns/dnsmessage"

	"github.com/vvilla-01/matty-plugin/server/picclean"
)

const (
	gifBytes  = "GIF89a\x01\x00\x01\x00\x80\x00\x00\x00\x00\x00\xff\xff\xff!\xf9\x04\x01\x00\x00\x00\x00,\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02\x02D\x01\x00;"
	pngBytes  = "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x00\x00\x00\x00:~\x9bU\x00\x00\x00\x00IDAT5\xaf\x06\x1e\x00\x00\x00\x00IEND\xaeB`\x82"
	jpegBytes = "\xff\xd8\xff\xc0\x00\x0b\x08\x00\x01\x00\x01\x01\x01\x11\x00\xff\xda\x00\x08\x01\x01\x00\x00\x3f\x00picture\xff\xd9"
	webpBytes = "RIFF\x14\x00\x00\x00WEBPVP8 \x07\x00\x00\x00picture\x00"

	// webpMoves says that there is an animation in it, of one frame.
	webpMoves = "RIFF\x48\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00\x02\x00\x00\x00\x00\x00\x00\x00\x00\x00" +
		"ANIM\x06\x00\x00\x00\x00\x00\x00\x00\x00\x00ANMF\x1c\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00VP8 \x04\x00\x00\x00data"
)

// gifOpen is a GIF up to where its picture begins, and gifOf one of size bytes.
var gifOpen = gifBytes[:len(gifBytes)-5]

func gifOf(size int) string {
	return gifOpen + gifBlocks(size-len(gifOpen)-2) + "\x00;"
}

// gifBlocks is n bytes of a GIF's picture, two at the least.
func gifBlocks(n int) string {
	blocks := strings.Builder{}
	for n > 0 {
		block := min(n, 256)
		if n-block == 1 {
			block--
		}
		blocks.WriteString(string([]byte{byte(block - 1)}) + strings.Repeat("x", block-1)) //nolint:gosec // never past 255
		n -= block
	}

	return blocks.String()
}

// kept is where a test has a picture put.
type kept struct{ bytes.Buffer }

func (k *kept) WriteAt(with []byte, at int64) (int, error) { return copy(k.Bytes()[at:], with), nil }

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
	var into kept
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
			Type: "image/gif", Cleaned: picclean.Cleaned{Bytes: int64(len(gifBytes)), Sum: sha256.Sum256([]byte(gifBytes))},
			ETag: `"one"`, Modified: "Mon, 28 Dec 2026 12:00:00 GMT", Fresh: 10 * time.Minute, HasFresh: true,
			Reached: []netip.Addr{netip.MustParseAddr("127.0.0.1")}, Read: picture.Read,
		}, picture)
		require.Greater(t, picture.Read, int64(len(gifBytes)), "with all that was around it")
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
		require.False(t, picture.Moves)
	}
	w.pages["example.com/x"] = body("image/webp", webpMoves)
	moving, got, err := fetch(t, c, "https://example.com/x")
	require.NoError(t, err)
	require.Equal(t, webpMoves, got)
	require.True(t, moving.Moves)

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
	_, _, err = fetch(t, c, "https://example.com/x")
	require.ErrorIs(t, err, ErrNotPicture)
}

// What else is in a picture's file is picclean's to know. Here it is that it
// goes no further, and what is told of the picture is of what is left.
func TestOnlyThePictureIsWritten(t *testing.T) {
	w := newWeb(t)
	c := w.client(Options{})
	exif := "\xff\xe1\x00\x0eExif\x00\x00Secret"
	w.pages["example.com/photo"] = body("image/jpeg", jpegBytes[:2]+exif+jpegBytes[2:]+"SecretVideo")
	picture, got, err := fetch(t, c, "https://example.com/photo")
	require.NoError(t, err)
	require.Equal(t, jpegBytes, got)
	require.EqualValues(t, len(jpegBytes), picture.Bytes)
	require.Equal(t, sha256.Sum256([]byte(jpegBytes)), picture.Sum)
	require.Greater(t, picture.Read, int64(len(jpegBytes)+len(exif)), "and what it cost is what came")

	// Where it can't be told from the picture, there is none.
	for _, text := range []string{jpegBytes[:12], pngBytes[:30], webpBytes[:18], "GIF89a\x01\x00\x01\x00\x00\x00\x00;", jpegBytes[:2] + "\xff\xf5\x00\x08Secret" + jpegBytes[2:]} {
		w.pages["example.com/photo"] = body("image/jpeg", text)
		_, _, err = fetch(t, c, "https://example.com/photo")
		require.Equal(t, ErrNotPicture, err, "%q", text)
	}
}

// A picture that has come to its end is not waited for any longer.
func TestWhatComesBehindAPictureIsNotReadToItsEnd(t *testing.T) {
	w := newWeb(t)
	w.pages["example.com/photo"] = func(out http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(out, jpegBytes+strings.Repeat("x", sniffBytes))
		out.(http.Flusher).Flush()
		<-r.Context().Done()
	}
	_, got, err := fetch(t, w.client(Options{}), "https://example.com/photo")
	require.NoError(t, err)
	require.Equal(t, jpegBytes, got)
}

func TestAPicturePastTheLimitIsLeft(t *testing.T) {
	w := newWeb(t)
	c := w.client(Options{MaxBytes: 1000})
	exact := gifOf(1000)
	require.Len(t, exact, 1000)

	w.pages["example.com/fits"] = body("image/gif", exact)
	_, got, err := fetch(t, c, "https://example.com/fits")
	require.NoError(t, err)
	require.Equal(t, exact, got)

	// Said up front, nothing is read.
	w.pages["example.com/says"] = body("image/gif", gifOf(1001))
	_, got, err = fetch(t, c, "https://example.com/says")
	require.ErrorIs(t, err, ErrTooLarge)
	require.Empty(t, got)

	// Not said, and without an end: no more than one byte past the limit.
	w.pages["example.com/endless"] = func(out http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(out, gifOpen)
		for r.Context().Err() == nil {
			if _, err := io.WriteString(out, gifBlocks(4096)); err != nil {
				return
			}
			out.(http.Flusher).Flush()
		}
	}
	_, got, err = fetch(t, c, "https://example.com/endless")
	require.ErrorIs(t, err, ErrTooLarge)
	require.LessOrEqual(t, len(got), 1001)
}

// A picture sent a byte at a time, each byte in a wrapping of its own, is many
// times its size on the way.
func TestWhatComesOverTheNetworkIsBoundedToo(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()
	w := newWeb(t)
	site := w.https.TLS
	var sent atomic.Int64
	large := gifOf(1 << 20)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		conn = tls.Server(conn, site)
		_, _ = conn.Read(make([]byte, 4096))
		_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n")
		for i := range large {
			if _, err := io.WriteString(conn, "1\r\n"+large[i:i+1]+"\r\n"); err != nil {
				return
			}
			sent.Add(1)
		}
	}()

	c := w.client(Options{MaxBytes: 20 << 20})
	c.http.Transport.(*http.Transport).DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, listener.Addr().String())
		return &meteredConn{Conn: conn, on: ctx.Value(tripKey{}).(*trip)}, err
	}
	picture, _, err := fetch(t, c, "https://example.com/a.gif")
	require.ErrorIs(t, err, ErrTooLarge)
	require.Less(t, sent.Load(), int64(512<<10), "with what was still on its way")

	// Stopped once it has run a mebibyte ahead of the picture, and told.
	require.Greater(t, picture.Read, int64(wrapping))
	require.Less(t, picture.Read, int64(wrapping+wrapping/4))

	// And it is there without a test's help.
	ctx := context.WithValue(context.Background(), tripKey{}, &trip{own: &ownNow{}})
	conn, err := w.client(Options{}).http.Transport.(*http.Transport).DialContext(ctx, "tcp", "example.com:443")
	require.NoError(t, err)
	defer conn.Close()
	require.IsType(t, &meteredConn{}, conn)
}

// What a fetch cost is told whatever came of it.
func TestWhatComesOverTheNetworkIsTold(t *testing.T) {
	w := newWeb(t)
	large := strings.Repeat("x", 300<<10)
	w.pages["example.com/page"] = body("text/html", large)
	w.pages["example.com/large"] = body("image/gif", gifOf(len(large)+1000))
	w.pages["example.com/there"] = to("https://example.com/large", http.StatusFound)
	c := w.client(Options{MaxBytes: 1 << 20})

	for address, least := range map[string]int{
		"https://example.com/large": len(large), "https://example.com/there": len(large) + 1000, "https://example.com/page": 1000, "https://example.com/none": 1000,
	} {
		picture, _, _ := fetch(t, c, address)
		require.Greater(t, picture.Read, int64(least), address)
	}
	picture, _, err := fetch(t, w.client(Options{MaxBytes: 1 << 20, Except: Hosts{"example.com"}}), "https://example.com/large")
	require.ErrorIs(t, err, ErrAddress)
	require.Zero(t, picture)
}

func TestAnAnswerCutShortIsNoPicture(t *testing.T) {
	w := newWeb(t)
	w.pages["example.com/cut"] = func(out http.ResponseWriter, _ *http.Request) {
		out.Header().Set("Content-Length", "5000")
		_, _ = io.WriteString(out, gifOf(5000)[:3000])
	}

	_, _, err := fetch(t, w.client(Options{}), "https://example.com/cut")
	require.ErrorIs(t, err, ErrUnavailable)
}

// An answer that ends with its connection could have been cut off there, by
// anybody on the way.
func TestAnAnswerWithoutAnEndIsNotTrustedLong(t *testing.T) {
	w := newWeb(t)
	w.pages["example.com/open"] = func(out http.ResponseWriter, _ *http.Request) {
		conn, _, err := out.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\nETag: \"one\"\r\nLast-Modified: Mon, 28 Dec 2026 12:00:00 GMT\r\n\r\n"+gifBytes)
	}
	w.pages["example.com/said"] = body("image/gif", gifBytes)
	w.pages["example.com/pieces"] = func(out http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(out, gifBytes[:20])
		out.(http.Flusher).Flush()
		_, _ = io.WriteString(out, gifBytes[20:])
	}
	c := w.client(Options{})

	for address, open := range map[string]bool{"open": true, "said": false, "pieces": false} {
		picture, got, err := fetch(t, c, "https://example.com/"+address)
		require.NoError(t, err)
		require.Equal(t, gifBytes, got)
		require.Equal(t, open, picture.NoEnd, address)
		if open {
			require.Empty(t, picture.ETag+picture.Modified, "or the site could say that it is still the same")
		}
	}
}

func TestASlowAnswerIsGivenUp(t *testing.T) {
	w := newWeb(t)
	w.pages["example.com/slow"] = func(out http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(out, gifOpen)
		for range 200 {
			_, _ = io.WriteString(out, gifBlocks(2))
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
		_, _ = io.WriteString(out, gifOpen)
		for range 10 {
			_, _ = io.WriteString(out, gifBlocks(paceBytes))
			out.(http.Flusher).Flush()
			time.Sleep(50 * time.Millisecond)
		}
		_, _ = io.WriteString(out, "\x00;")
	}
	_, got, err := fetch(t, w.client(Options{timeout: time.Minute, pace: 100 * time.Millisecond}), "https://example.com/large")
	require.NoError(t, err)
	require.Len(t, got, len(gifOpen)+10*paceBytes+2)
}

func TestWhatAnAnswerMeans(t *testing.T) {
	w := newWeb(t)
	c := w.client(Options{})

	for status, want := range map[int]error{
		404: ErrGone, 410: ErrGone, 451: ErrGone,
		401: ErrGone, 403: ErrGone,
		204: ErrOddAnswer, 206: ErrOddAnswer, 304: ErrOddAnswer,
		429: ErrUnavailable, 500: ErrOddAnswer, 503: ErrUnavailable,
	} {
		w.pages["example.com/x"] = func(out http.ResponseWriter, _ *http.Request) {
			out.WriteHeader(status)
			if status != 204 && status != 304 {
				_, _ = io.WriteString(out, gifBytes)
			}
		}
		_, got, err := fetch(t, c, "https://example.com/x")
		require.Equal(t, want, err, status)
		require.ErrorIs(t, ErrOddAnswer, ErrUnavailable)
		require.Empty(t, got)
	}

	// Nothing an error says could tell anybody what was asked or found.
	w.pages["example.com/x"] = nil
	_, _, err := fetch(t, c, "https://unknown.example.net/x?token=secret")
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

	var into kept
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

		_, err = c.Fetch(context.Background(), parsed(t, "https://example.com/x"), Asking{ETag: `"one"`}, &kept{})
		require.ErrorIs(t, err, ErrNotForKeeping, header)

		// A page that stands there for the moment says it of itself.
		w.pages["example.com/x"] = func(out http.ResponseWriter, _ *http.Request) {
			out.Header().Set("Cache-Control", header)
			_, _ = io.WriteString(out, "<html>Are you a person?")
		}
		_, _, err = fetch(t, c, "https://example.com/x")
		require.ErrorIs(t, err, ErrNotPicture, header)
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
		require.Equal(t, ErrOddAnswer, err, "the first site did answer: %s", address)
		require.Equal(t, before+1, w.count(), "nothing is asked there: %s", address)
	}

	w.pages["example.com/x"] = to("https://unknown.example.net/a.gif", http.StatusFound)
	_, _, err := fetch(t, c, "https://example.com/x")
	require.Equal(t, ErrUnavailable, err, "the second site did not")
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
	require.Equal(t, ErrOddAnswer, err, "six")

	w.pages["example.com/round"] = to("https://example.com/round", http.StatusFound)
	_, _, err = fetch(t, c, "https://example.com/round")
	require.Equal(t, ErrOddAnswer, err)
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
	w.pages["elsewhere.example.net/a.gif"] = body("image/gif", gifBytes)

	_, _, err := fetch(t, w.client(Options{}), "https://elsewhere.example.net/a.gif")
	require.ErrorIs(t, err, ErrUnavailable)
	require.Zero(t, w.count())
}

// names is a resolver that answers with whatever answer gives for a name at
// the time, as a hostile name server would. None is a name that doesn't
// exist.
func names(answer func(name string) []string) *net.Resolver {
	return nameServer(func(name string, _ dnsmessage.Type) (dnsmessage.RCode, []string) {
		addrs := answer(name)
		if len(addrs) == 0 {
			return dnsmessage.RCodeNameError, nil
		}

		return dnsmessage.RCodeSuccess, addrs
	})
}

// nameServer is names, with a say of its own for each family.
func nameServer(answer func(name string, family dnsmessage.Type) (dnsmessage.RCode, []string)) *net.Resolver {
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

				code, addrs := answer(strings.TrimSuffix(question.Name.String(), "."), question.Type)
				reply := dnsmessage.Header{ID: header.ID, Response: true, Authoritative: true, RCode: code}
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
		"93.184.216.35:80":       false,
		"[2606:4700:2::1]:443":   true,
		"93.184.216.35:22":       false,
		"93.184.216.35:8080":     false,
		"93.184.216.34:443":      false, // one of its own
		"[2606:4700:1::1]:443":   false,
		"127.0.0.1:443":          false,
		"[::ffff:10.0.0.1]:443":  false,
		"[fe80::1%eth0]:443":     false,
		"169.254.169.254:443":    false,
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
	require.EqualValues(t, 4, lookups.Load(), "each family by itself")

	// Remembered for a while, then asked again, and never guessed: a name
	// server that can't answer stops every fetch.
	_, err = own.list(context.Background())
	require.NoError(t, err)
	require.EqualValues(t, 4, lookups.Load())

	failing = true
	now = now.Add(ownFor)
	_, err = own.list(context.Background())
	require.Error(t, err)

	w := newWeb(t)
	w.pages["example.com/a.gif"] = body("image/gif", gifBytes)
	_, _, err = fetch(t, w.client(Options{own: own}), "https://example.com/a.gif")
	require.ErrorIs(t, err, ErrUnavailable)
	require.Zero(t, w.count())

	// Nobody waits for it again for a moment, nor for longer.
	failing = false
	asked := lookups.Load()
	_, _, err = fetch(t, w.client(Options{own: own}), "https://example.com/a.gif")
	require.ErrorIs(t, err, ErrUnavailable)
	require.Equal(t, asked, lookups.Load())
	now = now.Add(ownStuck)
	_, _, err = fetch(t, w.client(Options{own: own}), "https://example.com/a.gif")
	require.NoError(t, err)
}

// What a name server says of one family must not hide that it could not say of
// the other: the address left out would be this server's own.
func TestAnOwnNameHalfLookedUpIsNotLookedUp(t *testing.T) {
	six := &net.IPNet{IP: net.ParseIP("2a01:db8:1:2::3"), Mask: net.CIDRMask(64, 128)}
	const (
		ok      = dnsmessage.RCodeSuccess
		missing = dnsmessage.RCodeNameError
		failing = dnsmessage.RCodeServerFailure
		refused = dnsmessage.RCodeRefused
	)

	for name, c := range map[string]struct {
		a, aaaa   dnsmessage.RCode
		addrs     []string
		withSix   bool
		stuck     bool
		has, hasn string
	}{
		"both":                           {a: ok, aaaa: ok, addrs: []string{"81.2.69.142", "2a01:4b00:1::1"}, withSix: true, has: "81.2.69.142"},
		"no such name":                   {a: missing, aaaa: missing, withSix: true, hasn: "81.2.69.142"},
		"no IPv6":                        {a: ok, aaaa: ok, addrs: []string{"81.2.69.142"}, withSix: true, has: "81.2.69.142"},
		"IPv4 fails, there is an IPv6":   {a: failing, aaaa: ok, addrs: []string{"2a01:4b00:1::1"}, withSix: true, stuck: true},
		"IPv4 fails, there is no IPv6":   {a: failing, aaaa: ok, withSix: true, stuck: true},
		"IPv4 refused, there is no IPv6": {a: refused, aaaa: ok, withSix: true, stuck: true},
		"IPv4 fails, asked for alone":    {a: failing, aaaa: ok, addrs: []string{"2a01:4b00:1::1"}, stuck: true},
		"IPv6 fails":                     {a: ok, aaaa: failing, addrs: []string{"81.2.69.142"}, withSix: true, stuck: true},
		"IPv6 fails where nobody asks":   {a: ok, aaaa: failing, addrs: []string{"81.2.69.142"}, has: "81.2.69.142"},
	} {
		told := []string{}
		client := New(Options{
			Own: []string{"chat.example.com"}, Stuck: func(name string) { told = append(told, name) },
			resolver: nameServer(func(name string, family dnsmessage.Type) (dnsmessage.RCode, []string) {
				switch {
				case name != "chat.example.com":
					return missing, nil
				case family == dnsmessage.TypeA:
					return c.a, c.addrs
				}

				return c.aaaa, c.addrs
			}),
		})
		client.places.ifaces = func() ([]net.Addr, error) {
			if c.withSix {
				return []net.Addr{six}, nil
			}

			return nil, nil
		}

		for range 5 {
			client.places.known, client.places.failed, told = nil, time.Time{}, nil
			found, err := client.places.list(context.Background())
			if c.stuck {
				require.Error(t, err, name)
				require.Equal(t, []string{"chat.example.com"}, told, name)
				continue
			}
			require.NoError(t, err, name)
			require.Empty(t, told, name)
			if c.has != "" {
				require.True(t, found.has(netip.MustParseAddr(c.has)), name)
			}
			if c.hasn != "" {
				require.False(t, found.has(netip.MustParseAddr(c.hasn)), name)
			}
		}
	}
}

// Names that no name server is asked for: one this machine knows by itself, and
// an address.
func TestOwnNamesThisMachineKnows(t *testing.T) {
	six := &net.IPNet{IP: net.ParseIP("2a01:db8:1:2::3"), Mask: net.CIDRMask(64, 128)}
	c := New(Options{Own: []string{"81.2.69.142", "2a01:4b00:1::1", "localhost"}, resolver: names(func(string) []string { return nil })})
	c.places.ifaces = func() ([]net.Addr, error) { return []net.Addr{six}, nil }

	found, err := c.places.list(context.Background())
	require.NoError(t, err)
	for _, addr := range []string{"81.2.69.142", "2a01:4b00:1:9::1", "127.0.0.1"} {
		require.True(t, found.has(netip.MustParseAddr(addr)), addr)
	}

	// Of the other family only, as a name in the hosts file can be.
	require.True(t, noneThere(&net.AddrError{Err: "no suitable address found"}))
	require.False(t, noneThere(context.DeadlineExceeded))
	require.False(t, noneThere(&net.DNSError{IsTimeout: true}))
}

// An address of the house that was given up, or is on its way to being known,
// stays the house's for a day.
func TestAnOwnAddressIsNotForgottenAtOnce(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	leads := "81.2.69.142"
	c := New(Options{Own: []string{"chat.example.com"}, resolver: names(func(string) []string {
		if leads == "" {
			return nil
		}

		return []string{leads}
	})})
	c.places.ifaces = func() ([]net.Addr, error) { return nil, nil }
	c.places.now = func() time.Time { return now }
	has := func(addr string) bool {
		found, err := c.places.list(context.Background())
		require.NoError(t, err)

		return found.has(netip.MustParseAddr(addr))
	}
	require.True(t, has("81.2.69.142"))

	leads = "81.2.69.143"
	now = now.Add(ownFor)
	require.True(t, has("81.2.69.143"), "known within a minute")
	require.True(t, has("81.2.69.142"))

	leads = ""
	now = now.Add(ownKept - ownFor)
	require.False(t, has("81.2.69.142"), "a day later")
	require.True(t, has("81.2.69.143"))
	now = now.Add(ownKept)
	require.False(t, has("81.2.69.143"))
}

// What can't wait for a name server goes by what is known without it: this
// machine's own networks, where the other names lead, and where all of them led
// before.
func TestOwnPlacesAreKnownWithoutAName(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stuck := map[string]bool{"voice.example.com": true}
		lookups, unread := atomic.Int32{}, error(nil)
		own := NewOwnPlaces([]string{"Chat.example.com", "voice.example.com", "not a name"})
		own.places.ifaces = func() ([]net.Addr, error) {
			if unread != nil {
				return nil, unread
			}

			return []net.Addr{&net.IPNet{IP: net.ParseIP("81.2.69.10").To4(), Mask: net.CIDRMask(32, 32)}}, nil
		}
		own.places.lookup = func(_ context.Context, family, host string) ([]netip.Addr, error) {
			lookups.Add(1)
			switch {
			case stuck[host]:
				return nil, &net.DNSError{Err: "server misbehaving", IsTemporary: true}
			case host == "chat.example.com" && family == "ip4":
				return []netip.Addr{netip.MustParseAddr("81.2.69.142")}, nil
			case host == "chat.example.com":
				return []netip.Addr{netip.MustParseAddr("2a01:4b00:8d1:1::20")}, nil
			case family == "ip4":
				return []netip.Addr{netip.MustParseAddr("81.2.69.143")}, nil
			}

			return nil, nil
		}
		// What is started beside it has ended with it.
		requireKnown := func(about string, want map[string]bool) {
			t.Helper()
			known := own.Known(context.Background())
			for addr, is := range want {
				require.Equal(t, is, known(netip.MustParseAddr(addr)), "%s: %s", about, addr)
			}
			synctest.Wait()
		}

		// The IPv6 address too, on a machine that has none of its own.
		requireKnown("one name stuck", map[string]bool{
			"81.2.69.10": true, "81.2.69.142": true, "2a01:4b00:8d1:2::1": true, "81.2.69.143": false, "93.184.216.34": false,
		})
		asked := lookups.Load()
		requireKnown("and not looked up again for a moment", map[string]bool{"81.2.69.10": true, "81.2.69.142": true})
		require.Equal(t, asked, lookups.Load())
		_, err := own.places.list(context.Background())
		require.Error(t, err, "which a picture waits for")

		delete(stuck, "voice.example.com")
		time.Sleep(ownStuck)
		requireKnown("no longer, and looked up beside this", map[string]bool{"81.2.69.10": true, "81.2.69.142": true, "81.2.69.143": false})
		requireKnown("no longer", map[string]bool{"81.2.69.10": true, "81.2.69.142": true, "81.2.69.143": true})
		_, err = own.places.list(context.Background())
		require.NoError(t, err)

		stuck["chat.example.com"], stuck["voice.example.com"] = true, true
		time.Sleep(ownFor)
		requireKnown("every name stuck", map[string]bool{"81.2.69.10": true, "81.2.69.142": true, "81.2.69.143": true, "81.2.69.144": false})

		// Nor is this machine's word needed for what the names say. What was
		// found a day ago is nothing to go by.
		delete(stuck, "chat.example.com")
		unread = errors.New("not permitted")
		time.Sleep(ownKept)
		requireKnown("own networks not to be read", map[string]bool{"81.2.69.10": false, "81.2.69.142": true, "81.2.69.143": false})
	})
}

// A name whose lookup never ends is waited for once. While pushes keep coming,
// each goes by what the last lookup found, and one lookup at a time runs beside
// them.
func TestAStuckOwnNameIsWaitedForOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var lookups atomic.Int32
		var answers atomic.Bool
		own := NewOwnPlaces([]string{"voice.example.com"})
		own.places.ifaces = func() ([]net.Addr, error) {
			return []net.Addr{&net.IPNet{IP: net.ParseIP("81.2.69.10").To4(), Mask: net.CIDRMask(32, 32)}}, nil
		}
		own.places.lookup = func(ctx context.Context, family, _ string) ([]netip.Addr, error) {
			if family != "ip4" {
				return nil, nil
			}
			lookups.Add(1)
			if !answers.Load() {
				<-ctx.Done()
				return nil, ctx.Err()
			}

			return []netip.Addr{netip.MustParseAddr("81.2.69.143")}, nil
		}
		waited := func(addr string, is bool) time.Duration {
			t.Helper()
			began := time.Now()
			require.Equal(t, is, own.Known(context.Background())(netip.MustParseAddr(addr)), addr)

			return time.Since(began)
		}

		// A caller who had enough leaves nothing for the next to go by.
		ended, end := context.WithCancel(context.Background())
		end()
		own.Known(ended)

		require.Equal(t, ownTimeout, waited("81.2.69.10", true), "nothing is known yet")
		lookups.Store(0)
		for range 3 {
			time.Sleep(ownStuck)
			for range 4 {
				require.Zero(t, waited("81.2.69.10", true))
				time.Sleep(time.Second)
			}
			time.Sleep(ownTimeout)
		}
		require.EqualValues(t, 3, lookups.Load(), "one beside all who asked meanwhile")

		// What it finds is for those who come after it.
		answers.Store(true)
		time.Sleep(ownStuck)
		require.Zero(t, waited("81.2.69.143", false))
		synctest.Wait()
		require.Zero(t, waited("81.2.69.143", true))

		// What was found longer ago than ownFor is nothing to go by.
		answers.Store(false)
		time.Sleep(ownFor)
		require.Equal(t, ownTimeout, waited("81.2.69.143", true))
		time.Sleep(ownFor)
		require.Equal(t, ownTimeout, waited("81.2.69.143", true))
	})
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

	require.False(t, refused(place(), "81.2.69.142:443"), "nothing says that it is this house's")
	require.Equal(t, 1, told, "which is told")
	listed, bad := ParseExcept("81.2.69.142")
	require.Zero(t, bad)
	require.True(t, refused(place(listed.Networks...), "81.2.69.142:443"))
	require.False(t, refused(place(listed.Networks...), "81.2.69.143:443"))
	require.Equal(t, 1, told, "and no longer once it is listed")
	require.False(t, refused(place(netip.MustParsePrefix("203.0.113.0/24")), "81.2.69.142:443"))
	require.Equal(t, 2, told, "though a whole network is not this server")
	told = 1

	// Nor does a name that leads to somebody in front of it say that this
	// machine is on the IPv6 internet itself.
	seen = []string{"104.21.3.4", "2606:4700:1:2::3"}
	require.True(t, refused(place(), "[2a01:4b00:8d1:7700::1]:443"))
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
			"tcp4": netip.AddrPortFrom(netip.AddrFrom4([4]byte{93, 184, byte(i / 200), byte(i%200 + 1)}), 443).String(),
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
	on.sentOn("b.example.com", nil)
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

	// An address given out for the moment only, if there is a picture at it.
	w.pages["b.example.com/check"] = body("text/html", "<html>Are you a person?")
	for _, says := range []string{"no-store", "private", "private, max-age=600"} {
		w.pages["example.com/share"] = on("https://b.example.com/a.gif", says)
		_, got, err := fetch(t, c, "https://example.com/share")
		require.ErrorIs(t, err, ErrNotForKeeping, says)
		require.Empty(t, got)

		w.pages["example.com/share"] = on("https://b.example.com/check", says)
		_, _, err = fetch(t, c, "https://example.com/share")
		require.ErrorIs(t, err, ErrNotPicture, says)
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

func (brokenWriter) Write([]byte) (int, error)          { return 0, errors.New("disk full") }
func (brokenWriter) WriteAt([]byte, int64) (int, error) { return 0, errors.New("disk full") }
