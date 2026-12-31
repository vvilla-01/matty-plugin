package giphy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// giphyStandIn is GIPHY, as far as a Client can tell: what answers in its place,
// and what it was asked.
type giphyStandIn struct {
	answer func(r *http.Request) (*http.Response, error)
	asked  []*http.Request
}

func (s *giphyStandIn) RoundTrip(r *http.Request) (*http.Response, error) {
	s.asked = append(s.asked, r)

	return s.answer(r)
}

func answered(status int, body string, header ...string) *http.Response {
	response := &http.Response{
		StatusCode: status, ProtoMajor: 1, ProtoMinor: 1, Header: http.Header{},
		Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body)),
	}
	for i := 0; i+1 < len(header); i += 2 {
		response.Header.Set(header[i], header[i+1])
	}

	return response
}

func always(status int, body string, header ...string) *giphyStandIn {
	return &giphyStandIn{answer: func(*http.Request) (*http.Response, error) { return answered(status, body, header...), nil }}
}

func queryOf(t *testing.T, trending bool, raw string) Query {
	t.Helper()
	values, err := url.ParseQuery(raw)
	require.NoError(t, err)
	query, err := ParseQuery(trending, values)
	require.NoError(t, err)

	return query
}

func through(address Address) string { return "/through?url=" + url.QueryEscape(address.String()) }

// shownPage is the page q asks for as it is handed out.
func shownPage(giphy http.RoundTripper, q Query) (Page, error) {
	page, err := newClient(giphy).Page(context.Background(), q)
	if err != nil {
		return page, err
	}

	return page.Shown(through), nil
}

const (
	gifBytes  = "GIF89a\x01\x00\x01\x00rest"
	webpBytes = "RIFF\x10\x00\x00\x00WEBPVP8 rest"
)

func TestOnlyWhatIsSearchedForIsPassedOn(t *testing.T) {
	for _, c := range []struct{ name, from, to string }{
		{"as the web's picker asks", "api_key=Key1&q=happy+cat&limit=10&offset=20&rating=pg&lang=pt-BR&pingback_id=me&type=gifs&sort=relevant",
			"search?api_key=Key1&lang=pt-BR&limit=10&offset=20&q=happy+cat&rating=pg"},
		{"nothing but the search", "api_key=Key1&q=cat", "search?api_key=Key1&limit=25&offset=0&q=cat&rating=g"},
		{"past the limits", "api_key=Key1&q=cat&limit=5000&offset=99999", "search?api_key=Key1&limit=50&offset=4999&q=cat&rating=g"},
		{"below them", "api_key=Key1&q=cat&limit=0&offset=-5", "search?api_key=Key1&limit=1&offset=0&q=cat&rating=g"},
		{"a rating and a language GIPHY has not", "api_key=Key1&q=cat&rating=x&lang=en%26api_key%3Dother", "search?api_key=Key1&limit=25&offset=0&q=cat&rating=g"},
		{"signs that mean something in an address", "api_key=Key1&q=a%26b%3Dc%23%2F..%3Fd", "search?api_key=Key1&limit=25&offset=0&q=a%26b%3Dc%23%2F..%3Fd&rating=g"},
	} {
		require.Equal(t, "https://api.giphy.com/v1/gifs/"+c.to, queryOf(t, false, c.from).Direct(), c.name)
	}
	require.Equal(t, "https://api.giphy.com/v1/gifs/trending?api_key=Key1&limit=10&offset=0&rating=g",
		queryOf(t, true, "api_key=Key1&limit=10&q=cat&lang=en").Direct(), "what is trending has no search")

	for name, from := range map[string]string{
		"no key": "q=cat", "a key that is none": "q=cat&api_key=a%20b", "a very long one": "q=cat&api_key=" + strings.Repeat("a", 129),
		"no search": "api_key=Key1", "an empty one": "api_key=Key1&q=+++", "a very long search": "api_key=Key1&q=" + strings.Repeat("ä", 201),
		"not text": "api_key=Key1&q=%ff", "no number": "api_key=Key1&q=cat&limit=ten", "nor here": "api_key=Key1&q=cat&offset=1e3",
	} {
		values, err := url.ParseQuery(from)
		require.NoError(t, err)
		_, err = ParseQuery(false, values)
		require.ErrorIs(t, err, ErrQuery, name)
	}
}

func TestOnlyGiphysOwnPictures(t *testing.T) {
	for _, address := range []string{
		"https://media0.giphy.com/media/v1.Y2lk.abc/xT4uQulxzV39haRFjG/200w.webp?cid=790b7611&ep=v1_gifs_search&rid=200w.webp&ct=g",
		"https://media.giphy.com/media/xT4uQulxzV39haRFjG/200.gif", "https://i.giphy.com/xT4uQulxzV39haRFjG.gif", "https://media123.giphy.com/a.webp",
	} {
		got, err := ParsePicture(address)
		require.NoError(t, err, address)
		require.Equal(t, address, got.String())
	}
	for _, address := range []string{
		"", "a", "http://media0.giphy.com/a.gif", "https://giphy.com/a.gif", "https://api.giphy.com/v1/gifs/search?q=a.gif", "https://api.giphy.com/a.gif",
		"https://media0.giphy.com.example.com/a.gif", "https://example.com/a.gif", "https://media0.giphy.com@example.com/a.gif",
		"https://user@media0.giphy.com/a.gif", "https://media0.giphy.com:8443/a.gif", "https://media0.giphy.com/a.mp4", "https://media0.giphy.com/a.gif/b",
		"https://media0.giphy.com/a?b=.gif", "https://media0.giphy.com/a.gif#b", "//media0.giphy.com/a.gif", "https:media0.giphy.com/a.gif",
		"https://127.0.0.1/a.gif", "https://[::1]/a.gif", "https://media0.giphy.com/" + strings.Repeat("a", 2048) + ".gif", "https://media0.giphy.com/\n.gif",
	} {
		_, err := ParsePicture(address)
		require.ErrorIs(t, err, ErrAddress, address)
	}
}

// testdata/search.json was put together after GIPHY's documentation of its answer
// to a search: two GIFs, a third with an address of somebody else's in it, and a
// fourth that could not be posted without leading elsewhere. page.json is what a
// client gets of it; VILLANET_UPDATE_GOLDEN=1 writes it anew.
func TestAPageLeadsBackHere(t *testing.T) {
	raw, err := os.ReadFile("testdata/search.json")
	require.NoError(t, err)
	giphy := always(http.StatusOK, string(raw))

	page, err := shownPage(giphy, queryOf(t, false, "api_key=Key1&q=cat"))
	require.NoError(t, err)

	encoded, err := json.MarshalIndent(page, "", "  ")
	require.NoError(t, err)
	if os.Getenv("VILLANET_UPDATE_GOLDEN") != "" {
		require.NoError(t, os.WriteFile("testdata/page.json", append(encoded, '\n'), 0o600))
	}
	want, err := os.ReadFile("testdata/page.json")
	require.NoError(t, err)
	require.JSONEq(t, string(want), string(encoded), string(encoded))

	text := string(encoded)
	require.NotContains(t, text, "example.com", "nothing that isn't GIPHY's")
	for _, never := range []string{"analytics", "pingback", "bottle", "tags", "username", "mp4"} {
		require.NotContains(t, text, never)
	}
	require.Len(t, page.Data, 3)
	require.Equal(t, number("0"), page.Data[2].Images["fixed_width"].Height, "a height that is no number")
	require.Empty(t, page.Data[2].Images["fixed_width"].URL)
	require.Empty(t, page.Data[2].URL)
	for _, gif := range page.Data[:2] {
		require.True(t, strings.HasPrefix(gif.Images[Posted].URL, "https://media"), "what is posted is GIPHY's own address")
		require.True(t, strings.HasPrefix(gif.Images[Posted].WebP, "/through?url="))
		for size, image := range gif.Images {
			require.NotEqual(t, number(""), image.Width, size)
			if size != Posted {
				require.True(t, strings.HasPrefix(image.URL, "/through?url="), size)
			}
		}
	}

	require.Len(t, giphy.asked, 1)
	asked := giphy.asked[0]
	require.Equal(t, http.Header{"User-Agent": {userAgent}, "Accept": {"application/json"}}, asked.Header, "nothing about who asked")
	require.Equal(t, http.MethodGet, asked.Method)
}

func TestAPageThatIsNone(t *testing.T) {
	for _, c := range []struct {
		name   string
		answer *giphyStandIn
		want   error
	}{
		{"the key's limit", always(http.StatusTooManyRequests, `{}`), ErrLimited},
		{"a key it doesn't know", always(http.StatusUnauthorized, `{}`), ErrKey},
		{"a key it has blocked", always(http.StatusForbidden, `{}`), ErrKey},
		{"broken", always(http.StatusInternalServerError, `{}`), ErrRefused},
		{"not JSON", always(http.StatusOK, `<html>`), ErrRefused},
		{"JSON of another kind", always(http.StatusOK, `{"data":"none"}`), ErrRefused},
		{"more than any page has", always(http.StatusOK, `{"data":["`+strings.Repeat("a", maxAnswer)+`"]}`), ErrRefused},
		{"cut off", always(http.StatusOK, `{"data":[{"id":"a"`), ErrUnavailable},
		{"sent elsewhere, with the key", always(http.StatusFound, "", "Location", "https://media0.giphy.com/a.gif"), ErrRefused},
		{"not there", &giphyStandIn{answer: func(*http.Request) (*http.Response, error) {
			return nil, errors.New("dial https://api.giphy.com/?api_key=Key1&q=cat")
		}}, ErrUnavailable},
	} {
		page, err := shownPage(c.answer, queryOf(t, false, "api_key=Key1&q=cat"))
		require.ErrorIs(t, err, c.want, c.name)
		require.Equal(t, c.want.Error(), err.Error(), "never the address: %s", c.name)
		require.Empty(t, page.Data)
		require.Len(t, c.answer.asked, 1, c.name)
	}
}

func TestAnEmptyPageIsAListToo(t *testing.T) {
	page, err := shownPage(always(http.StatusOK, `{"data":[null,5,{"title":"no id"}],"pagination":{"count":0,"offset":0},"meta":{"status":200,"msg":"OK"}}`),
		queryOf(t, true, "api_key=Key1"))
	require.NoError(t, err)
	encoded, err := json.Marshal(page)
	require.NoError(t, err)
	require.JSONEq(t, `{"data":[],"pagination":{"count":0,"offset":0},"meta":{"status":200,"msg":"OK","response_id":"none"}}`, string(encoded))
}

// However many GIFs come, a page is what can be asked for at the most, each in
// its place. The answer is still read to its end, where its total is.
func TestAPageHasNoMoreThanAPageCan(t *testing.T) {
	for _, came := range []int{0, 1, MaxPage - 1, MaxPage, MaxPage + 1, 4 * MaxPage} {
		entries := make([]string, came)
		for i := range entries {
			entries[i] = "null"
			if i%10 != 0 {
				entries[i] = fmt.Sprintf(`{"id":"gif%d","images":{"fixed_height":{"url":"https://media0.giphy.com/media/a/200.gif","webp":"https://media0.giphy.com/media/a/200.webp"}}}`, i)
			}
		}
		page, err := newClient(always(http.StatusOK, `{"data":[`+strings.Join(entries, ",")+`],"pagination":{"total_count":500}}`)).
			Page(context.Background(), queryOf(t, false, "api_key=Key1&q=cat&limit=50"))
		require.NoError(t, err)
		require.Len(t, page.Data, min(came, MaxPage))
		require.Equal(t, 500, *page.Pagination.Total)
		for i, gif := range page.Data {
			want := ""
			if i%10 != 0 {
				want = fmt.Sprint("gif", i)
			}
			require.Equal(t, want, gif.ID)
		}
	}
}

func addressOf(t *testing.T, text string) Address {
	t.Helper()
	address, err := ParsePicture(text)
	require.NoError(t, err)

	return address
}

func anyRoom(int) bool { return true }

func TestAPictureIsWhatItsBytesSay(t *testing.T) {
	address := addressOf(t, "https://media0.giphy.com/media/a/200w.webp?rid=200w.webp")
	for _, c := range []struct {
		name   string
		answer *giphyStandIn
		kind   string
		want   error
	}{
		{"a GIF", always(http.StatusOK, gifBytes, "Content-Type", "text/html"), "image/gif", nil},
		{"a WebP", always(http.StatusOK, webpBytes, "Content-Type", "image/webp"), "image/webp", nil},
		{"a page that says it is one", always(http.StatusOK, "<html><script>", "Content-Type", "image/gif"), "", ErrRefused},
		{"an SVG", always(http.StatusOK, "<svg xmlns='http://www.w3.org/2000/svg'/>", "Content-Type", "image/gif"), "", ErrRefused},
		{"nothing", always(http.StatusOK, ""), "", ErrRefused},
		{"too large", always(http.StatusOK, gifBytes+strings.Repeat("a", MaxPicture)), "", ErrRefused},
		{"gone", always(http.StatusNotFound, ""), "", ErrGone},
		{"a size it doesn't have", always(http.StatusForbidden, ""), "", ErrGone},
		{"broken", always(http.StatusBadGateway, ""), "", ErrRefused},
	} {
		body, kind, err := newClient(c.answer).Picture(context.Background(), address, anyRoom)
		require.ErrorIs(t, err, c.want, c.name)
		require.Equal(t, c.kind, kind, c.name)
		require.Equal(t, c.want == nil, len(body) > 0, c.name)
		require.Equal(t, http.Header{"User-Agent": {userAgent}, "Accept": {"image/webp, image/gif"}}, c.answer.asked[0].Header, c.name)
	}

	// Too large without saying so.
	unsaid := answered(http.StatusOK, gifBytes+strings.Repeat("a", MaxPicture))
	unsaid.ContentLength = -1
	_, _, err := newClient(&giphyStandIn{answer: func(*http.Request) (*http.Response, error) { return unsaid, nil }}).Picture(context.Background(), address, anyRoom)
	require.ErrorIs(t, err, ErrRefused)
}

func TestAPictureIsNeverFetchedElsewhere(t *testing.T) {
	address := addressOf(t, "https://media0.giphy.com/a.gif")
	leads := func(to ...string) *giphyStandIn {
		turn := 0

		return &giphyStandIn{answer: func(*http.Request) (*http.Response, error) {
			if turn >= len(to) {
				return answered(http.StatusOK, gifBytes), nil
			}
			turn++

			return answered(http.StatusFound, "", "Location", to[turn-1]), nil
		}}
	}

	near := leads("https://media1.giphy.com/b.webp")
	_, _, err := newClient(near).Picture(context.Background(), address, anyRoom)
	require.NoError(t, err)
	require.Len(t, near.asked, 2)
	require.Empty(t, near.asked[1].Header.Get("Referer"))

	for _, to := range []string{"https://example.com/a.gif", "http://media0.giphy.com/a.gif", "https://127.0.0.1/a.gif", "https://api.giphy.com/v1/gifs/search?q=.gif", "/a.html"} {
		away := leads(to)
		_, _, err = newClient(away).Picture(context.Background(), address, anyRoom)
		require.ErrorIs(t, err, ErrRefused, to)
		require.Len(t, away.asked, 1, to)
	}

	round := leads("/1.gif", "/2.gif", "/3.gif", "/4.gif", "/5.gif")
	_, _, err = newClient(round).Picture(context.Background(), address, anyRoom)
	require.ErrorIs(t, err, ErrRefused)
	require.Len(t, round.asked, 1+maxRedirects)
}

func TestWhoeverLeftIsNotFetchedFor(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	waits := &giphyStandIn{answer: func(r *http.Request) (*http.Response, error) {
		cancel()
		select {
		case <-r.Context().Done():
			return nil, r.Context().Err()
		case <-time.After(5 * time.Second):
			return answered(http.StatusOK, gifBytes), nil
		}
	}}
	_, _, err := newClient(waits).Picture(ctx, addressOf(t, "https://media0.giphy.com/a.gif"), anyRoom)
	require.ErrorIs(t, err, ErrUnavailable)
}

func TestAPictureIsReadOnlyWhereThereIsRoom(t *testing.T) {
	address := addressOf(t, "https://media0.giphy.com/a.gif")
	for _, c := range []struct {
		said  int64
		asked int
	}{{int64(len(gifBytes)), len(gifBytes)}, {-1, MaxPicture}} {
		answer := answered(http.StatusOK, gifBytes)
		answer.ContentLength = c.said
		read := &countedBody{Reader: strings.NewReader(gifBytes)}
		answer.Body = read
		client := newClient(&giphyStandIn{answer: func(*http.Request) (*http.Response, error) { return answer, nil }})

		var asked []int
		_, _, err := client.Picture(context.Background(), address, func(size int) bool {
			asked = append(asked, size)
			return false
		})
		require.ErrorIs(t, err, ErrNoRoom)
		require.Equal(t, []int{c.asked}, asked)
		require.Zero(t, read.took, "none of it was read")

		body, kind, err := client.Picture(context.Background(), address, anyRoom)
		require.NoError(t, err)
		require.Equal(t, "image/gif", kind)
		require.Equal(t, gifBytes, string(body))
	}
}

// countedBody is an answer that says how much of it was read.
type countedBody struct {
	io.Reader

	took int
}

func (b *countedBody) Read(raw []byte) (int, error) {
	n, err := b.Reader.Read(raw)
	b.took += n

	return n, err
}

func (b *countedBody) Close() error { return nil }

// cutLine is a connection that can go dead as one behind a firewall does:
// nothing comes any more, and nobody says so.
type cutLine struct {
	net.Conn

	dead chan struct{}
}

func (c *cutLine) Read(raw []byte) (int, error) {
	n, err := c.Conn.Read(raw)
	select {
	case <-c.dead:
		_, _ = io.Copy(io.Discard, c.Conn)
		return 0, net.ErrClosed
	default:
		return n, err
	}
}

func (c *cutLine) Write(raw []byte) (int, error) {
	select {
	case <-c.dead:
		return len(raw), nil
	default:
		return c.Conn.Write(raw)
	}
}

func TestADeadConnectionIsReplaced(t *testing.T) {
	site := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 2 {
			w.WriteHeader(http.StatusHTTPVersionNotSupported)
			return
		}
		_, _ = io.WriteString(w, gifBytes)
	}))
	site.EnableHTTP2 = true
	site.StartTLS()
	t.Cleanup(site.Close)

	transport := newTransport()
	require.Positive(t, transport.HTTP2.SendPingTimeout)
	require.LessOrEqual(t, transport.HTTP2.SendPingTimeout+transport.HTTP2.PingTimeout, pageTimeout, "whoever asks first still gets an answer")
	transport.HTTP2.SendPingTimeout, transport.HTTP2.PingTimeout = 50*time.Millisecond, 50*time.Millisecond
	transport.Proxy = nil
	transport.TLSClientConfig.InsecureSkipVerify = true //nolint:gosec // The stand-in's own certificate.
	dialled := 0
	dead := make(chan struct{})
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, site.Listener.Addr().String())
		dialled++
		if dialled == 1 && err == nil {
			conn = &cutLine{Conn: conn, dead: dead}
		}

		return conn, err
	}
	client := newClient(transport)
	t.Cleanup(client.Close)
	address := addressOf(t, "https://media0.giphy.com/a.gif")

	for range 3 {
		_, _, err := client.Picture(context.Background(), address, anyRoom)
		require.NoError(t, err)
	}
	require.Equal(t, 1, dialled)

	close(dead)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _, _ = client.Picture(ctx, address, anyRoom)
	require.NoError(t, ctx.Err(), "it is found out long before anybody has given up")
	_, _, err := client.Picture(ctx, address, anyRoom)
	require.NoError(t, err)
	require.Equal(t, 2, dialled)
}

func TestAGIFWithNothingToShowFromHereIsLeftOut(t *testing.T) {
	const posted = `"url":"https://media0.giphy.com/media/a/200.gif"`
	for images, left := range map[string]int{
		`{"fixed_height":{` + posted + `,"webp":"https://media0.giphy.com/media/a/200.webp"}}`: 1,
		`{"fixed_height":{` + posted + `}}`:                                                    0,
		`{"fixed_height":{` + posted + `,"webp":"https://example.com/a.webp"}}`:                0,
		`{"fixed_height":{"webp":"https://media0.giphy.com/media/a/200.webp"}}`:                0,
	} {
		page, err := shownPage(always(http.StatusOK, `{"data":[{"id":"a","images":`+images+`}]}`), queryOf(t, true, "api_key=Key1"))
		require.NoError(t, err)
		require.Len(t, page.Data, left, images)
	}
}

func TestTheKeyAndTheRatingOfSomebodyElse(t *testing.T) {
	asked := queryOf(t, false, "api_key=Key1&q=cat&rating=pg")
	before := asked.Direct()
	for rating, want := range map[string]string{"r": "&rating=r", "pg-13": "&rating=pg-13", AnyRating: ""} {
		require.Equal(t, "https://api.giphy.com/v1/gifs/search?api_key=Key2&limit=25&offset=0&q=cat"+want, asked.WithKey("Key2").WithRating(rating).Direct())
	}
	require.Equal(t, before, asked.Direct(), "what was asked stays as it was")

	giphy := always(http.StatusOK, `{}`)
	_, err := newClient(giphy).Page(context.Background(), asked.WithKey("two words"))
	require.ErrorIs(t, err, ErrKey)
	require.Empty(t, giphy.asked, "no key, so nothing to ask with")
}

func TestABlockIsTheSameForWhoeverSearchesForTheSame(t *testing.T) {
	const want = "https://api.giphy.com/v1/gifs/search?api_key=Key1&limit=50&offset=50&q=happy+cat&rating=g"
	for _, from := range []string{"q=happy+cat&offset=50&limit=10", "q=+Happy++CAT%09&offset=99&limit=50", "q=happy+cat&offset=60"} {
		require.Equal(t, want, queryOf(t, false, "api_key=Key1&"+from).Block().Direct(), from)
	}
	require.Equal(t, "https://api.giphy.com/v1/gifs/trending?api_key=Key1&limit=50&offset=0&rating=g", queryOf(t, true, "api_key=Key1&limit=10&offset=40").Block().Direct())
	require.NotEqual(t, want, queryOf(t, false, "api_key=Key1&q=happy+cat&offset=50&lang=de").Block().Direct())
}

// GIPHY's answer to a block, and which part of it somebody gets.
func TestAPartOfABlock(t *testing.T) {
	numbered := func(gifs, total int) Page {
		page := Page{}
		for i := range gifs {
			page.Data = append(page.Data, GIF{ID: strconv.Itoa(i)})
		}
		if total >= 0 {
			page.Pagination.Total = &total
		}

		return page
	}
	for _, c := range []struct {
		name        string
		gifs, total int
		ask         string
		first       string
		has, count  int
		more        bool
	}{
		{"the beginning", 50, 500, "offset=0&limit=10", "0", 10, 10, true},
		{"further on", 50, 500, "offset=20&limit=10", "20", 10, 10, true},
		{"past its end", 50, 500, "offset=45&limit=10", "45", 5, 5, true},
		{"where nobody says how many there are", 50, -1, "offset=45&limit=10", "45", 5, 5, true},
		{"the end of the list", 12, 12, "offset=10&limit=10", "10", 2, 2, false},
		{"after it", 12, 12, "offset=12&limit=10", "", 0, 0, false},
		{"nothing at all", 0, 0, "offset=0&limit=10", "", 0, 0, false},
		{"nothing, though there should be", 0, 900, "offset=0&limit=10", "", 0, 0, false},
		{"fewer than asked for, in the middle", 47, 500, "offset=40&limit=10", "40", 7, 10, true},
		{"where they are missing", 47, 500, "offset=47&limit=3", "", 0, 3, true},
	} {
		asked := queryOf(t, true, "api_key=Key1&"+c.ask)
		part, more := numbered(c.gifs, c.total).Part(asked.Block(), asked)
		require.Len(t, part.Data, c.has, c.name)
		if c.has > 0 {
			require.Equal(t, c.first, part.Data[0].ID, c.name)
		}
		require.Equal(t, c.count, part.Pagination.Count, c.name)
		require.Equal(t, asked.offset, part.Pagination.Offset, c.name)
		require.Equal(t, c.more, more, c.name)
	}

	rest, wants := queryOf(t, true, "api_key=Key1&offset=47&limit=50").Rest(3, true)
	require.True(t, wants)
	require.Equal(t, "https://api.giphy.com/v1/gifs/trending?api_key=Key1&limit=47&offset=50&rating=g", rest.Direct())
	rest, wants = queryOf(t, true, "api_key=Key1&offset=47&limit=3").Rest(3, false)
	require.True(t, wants, "where nothing was found")
	require.Equal(t, "https://api.giphy.com/v1/gifs/trending?api_key=Key1&limit=3&offset=50&rating=g", rest.Direct())
	for _, done := range []string{"offset=47&limit=3", "offset=4999&limit=50"} {
		_, wants = queryOf(t, true, "api_key=Key1&"+done).Rest(3, true)
		require.False(t, wants, done)
	}
}

func TestAPictureHasOneName(t *testing.T) {
	for _, address := range []string{
		"https://media0.giphy.com/media/v1.Y2lk-a_b=/xT4uQ/200w.webp?cid=790b7611&ep=v1_gifs_search&rid=200w.webp&ct=g",
		"https://media.giphy.com/media/xT4uQ/200w.webp", "https://i.giphy.com/media/xT4uQ/200w.webp",
	} {
		name, plain := addressOf(t, address).Plain()
		require.Equal(t, "xT4uQ/200w.webp", name, address)
		require.Equal(t, "https://media.giphy.com/media/xT4uQ/200w.webp", plain.String())
	}
	for _, address := range []string{
		"https://i.giphy.com/xT4uQ.gif", "https://media0.giphy.com/avatars/xT4uQ/200w.gif", "https://media0.giphy.com/media/a/b/xT4uQ/200w.webp",
		"https://media0.giphy.com/media/xT4uQ/..%2F200w.webp", "https://media0.giphy.com/media/../xT4uQ/200w.webp", "https://media0.giphy.com/x/media/xT4uQ/200w.webp",
		"https://media0.giphy.com/media/xT%34uQ/200w.webp",
	} {
		name, _ := addressOf(t, address).Plain()
		require.Empty(t, name, address)
	}
}

func TestTheClientThatIsUsed(t *testing.T) {
	transport, ok := New().http.Transport.(*http.Transport)
	require.True(t, ok)
	require.False(t, transport.TLSClientConfig.InsecureSkipVerify)
	require.Equal(t, 5*time.Second, dialer.Timeout, "an attempt nobody waits for any more ends")
	require.NotNil(t, transport.DialContext)
	require.NotNil(t, transport.Proxy, "a server that reaches the internet through a proxy reaches GIPHY too")
	require.Nil(t, New().http.Jar, "no cookies")
}
