package ntfy

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const testToken = "tk_AAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

func TestTheAddressIsTheRootOfAnNtfyServer(t *testing.T) {
	for text, want := range map[string]string{
		"https://ntfy.sh":                  "https://ntfy.sh",
		" https://NTFY.example.com/ ":      "https://ntfy.example.com",
		"http://10.0.0.7:8080":             "http://10.0.0.7:8080",
		"http://[fd00::7]:8080":            "http://[fd00::7]:8080",
		"":                                 string(ErrNoServer),
		"   ":                              string(ErrNoServer),
		"ntfy.example.com":                 string(ErrServerScheme),
		"ntfy.example.com:8080":            string(ErrServerScheme),
		"ftp://ntfy.example.com":           string(ErrServerScheme),
		"file:///etc/passwd":               string(ErrServerScheme),
		"http://":                          string(ErrServerScheme),
		"https://me:secret@ntfy.example":   string(ErrServerUser),
		"https://ntfy.sh/Server":           string(ErrServerPath),
		"https://ntfy.sh/?auth=x":          string(ErrServerPath),
		"https://ntfy.sh#x":                string(ErrServerPath),
		"https://ntfy.example.com/a%2f../": string(ErrServerPath),
	} {
		server, err := ParseServer(text)
		if err != nil {
			require.Equal(t, want, err.Error(), text)
			continue
		}
		require.Equal(t, want, server.URL(), text)
	}
}

// ask runs one ntfy server that answers with answer, publishes message to it
// and gives back the outcome and the request it got.
func ask(t *testing.T, auth Auth, message Message, answer http.HandlerFunc) (Outcome, *http.Request, string) {
	t.Helper()

	var got *http.Request
	var body string
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		got, body = r, string(raw)
		answer(w, r)
	}))
	defer origin.Close()

	server, err := ParseServer(origin.URL)
	require.NoError(t, err)
	client := NewClient(Options{})
	defer client.Close()

	return client.Publish(context.Background(), server, auth, message), got, body
}

func says(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

const taken = `{"id":"abc123","time":1,"event":"message","topic":"Server"}`

func TestANoticeIsPostedAsJSONToTheRoot(t *testing.T) {
	outcome, request, body := ask(t, Auth{Secret: testToken}, Message{
		Topic: "Server", Title: "Ä <b> & c", Message: "**hello**", Markdown: true, Priority: 4, Tags: []string{"warning"},
		SequenceID: "one", NotKept: true, NoFirebase: true,
		Actions: []Action{{Action: "view", Label: "Open", URL: "https://example.com/?a=1&b=2"}},
	}, says(200, taken))

	require.Equal(t, Outcome{Result: Done, Status: 200, ID: "abc123"}, outcome)
	require.Equal(t, http.MethodPost, request.Method)
	require.Equal(t, "/", request.URL.Path)
	require.Equal(t, "Bearer "+testToken, request.Header.Get("Authorization"))
	require.Equal(t, UserAgent, request.Header.Get("User-Agent"))
	require.Equal(t, "no", request.Header.Get("X-Cache"))
	require.Equal(t, "no", request.Header.Get("X-Firebase"))
	require.Contains(t, body, "Ä <b> & c", "not spelled out as \\u003c, which would only use up the length")

	var sent map[string]any
	require.NoError(t, json.Unmarshal([]byte(body), &sent))
	require.Equal(t, map[string]any{
		"topic": "Server", "title": "Ä <b> & c", "message": "**hello**", "markdown": true, "priority": 4.0,
		"tags": []any{"warning"}, "sequence_id": "one",
		"actions": []any{map[string]any{"action": "view", "label": "Open", "url": "https://example.com/?a=1&b=2"}},
	}, sent)
}

func TestWhoPublishes(t *testing.T) {
	_, request, _ := ask(t, Auth{}, Message{Topic: "a"}, says(200, taken))
	require.Empty(t, request.Header.Get("Authorization"))

	_, request, _ = ask(t, Auth{User: "ann", Secret: "p w ä"}, Message{Topic: "a"}, says(200, taken))
	user, password, ok := request.BasicAuth()
	require.True(t, ok)
	require.Equal(t, []string{"ann", "p w ä"}, []string{user, password})

	outcome, request, _ := ask(t, Auth{Secret: "tk_a\r\nX-Evil: 1"}, Message{Topic: "a"}, says(200, taken))
	require.Nil(t, request, "nothing was asked")
	require.Equal(t, Outcome{Result: Refused, Words: string(ErrSecretShape)}, outcome)
}

func TestWhatAnAnswerMeans(t *testing.T) {
	account := Auth{Secret: testToken}
	for name, test := range map[string]struct {
		auth   Auth
		status int
		body   string
		header [2]string
		want   Outcome
	}{
		"an unknown token": {account, 401, `{"code":40101,"http":401,"error":"unauthorized"}`, [2]string{}, Outcome{Result: Refused, Words: wordsUnknown, Account: true}},
		"another topic":    {account, 403, `{"code":40301,"http":403,"error":"forbidden"}`, [2]string{}, Outcome{Result: Refused, Words: wordsNotAllowed, Account: true}},
		"nobody":           {Auth{}, 403, `{"code":40301,"http":403,"error":"forbidden"}`, [2]string{}, Outcome{Result: Refused, Words: wordsNobody, Account: true}},
		"a proxy's no":     {account, 403, `<html>Forbidden</html>`, [2]string{}, Outcome{Result: Refused, Words: wordsInFront}},
		"too many":         {account, 429, `{"code":42901,"error":"limit reached"}`, [2]string{"Retry-After", "90"}, Outcome{Result: Later, Words: wordsBusy, RetryAfter: 90 * time.Second}},
		"a silly wait":     {account, 429, ``, [2]string{"Retry-After", "99999999999"}, Outcome{Result: Later, Words: wordsBusy, RetryAfter: time.Hour}},
		"a proxy alone":    {account, 502, `<html>Bad gateway</html>`, [2]string{}, Outcome{Result: Later, Words: "The ntfy server answered with an error (502)."}},
		"too long":         {account, 413, ``, [2]string{}, Outcome{Result: Never, Words: wordsTooLong}},
		"a bad notice":     {account, 400, `{"code":40018,"error":"invalid request: actions invalid"}`, [2]string{}, Outcome{Result: Never, Words: "ntfy refused it: invalid request: actions invalid"}},
		"not ntfy's no":    {account, 404, `<html>Not found</html>`, [2]string{}, Outcome{Result: Refused, Words: wordsNotNtfy}},
		"not ntfy's yes":   {account, 200, `<html>Welcome</html>`, [2]string{}, Outcome{Result: Refused, Words: wordsNotNtfy}},
		"another yes":      {account, 200, `{"ok":true}`, [2]string{}, Outcome{Result: Refused, Words: wordsNotNtfy}},
		"a no, no reason":  {account, 400, `{"code":40018}`, [2]string{}, Outcome{Result: Never, Words: wordsRefused}},
		"elsewhere":        {account, 301, ``, [2]string{"Location", "https://127.0.0.1/"}, Outcome{Result: Refused, Words: "The ntfy server answers at another address. Enter https://127.0.0.1 instead."}},
		"another server":   {account, 301, ``, [2]string{"Location", "https://ntfy.example.com/"}, Outcome{Result: Refused, Words: "The ntfy server answers at another address."}},
		"elsewhere, odd":   {account, 302, ``, [2]string{"Location", "javascript:alert(1)"}, Outcome{Result: Refused, Words: "The ntfy server answers at another address."}},
		"a sign-in page":   {account, 302, ``, [2]string{"Location", "/login"}, Outcome{Result: Refused, Words: wordsNotNtfy}},
	} {
		t.Run(name, func(t *testing.T) {
			outcome, _, _ := ask(t, test.auth, Message{Topic: "Server", Message: "x"}, func(w http.ResponseWriter, r *http.Request) {
				if test.header[0] != "" {
					w.Header().Set(test.header[0], test.header[1])
				}
				says(test.status, test.body)(w, r)
			})
			test.want.Status = test.status
			require.Equal(t, test.want, outcome)
		})
	}
}

func TestARedirectIsNotFollowed(t *testing.T) {
	asked := 0
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked++ }))
	defer elsewhere.Close()

	ask(t, Auth{Secret: testToken}, Message{Topic: "a"}, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL, http.StatusTemporaryRedirect)
	})
	require.Zero(t, asked, "the token went to no other server")
}

func TestWhatTheServerSaysIsCleaned(t *testing.T) {
	outcome, _, _ := ask(t, Auth{}, Message{Topic: "a"}, says(400, `{"code":40000,"error":"a\nb\u202ec`+strings.Repeat("d", 5000)+`"}`))
	require.LessOrEqual(t, len(outcome.Words), 250)
	require.Contains(t, outcome.Words, "ntfy refused it: a bcddd")
}

func TestWhichOtherAddressIsNamed(t *testing.T) {
	for _, test := range [][3]string{
		{"http://ntfy.example.com", "https://ntfy.example.com/", "https://ntfy.example.com"},
		{"http://ntfy.example.com:8080", "https://NTFY.example.com:8443/x", "https://ntfy.example.com:8443"},
		{"https://example.com", "https://www.example.com/", "https://www.example.com"},
		{"https://www.example.com", "https://example.com/", "https://example.com"},

		// Never one that would send the token out in the clear, and never
		// another server.
		{"https://ntfy.example.com", "http://ntfy.example.com/", ""},
		{"https://ntfy.example.com", "https://ntfy-login.evil.example/", ""},
		{"https://ntfy.example.com", "https://ntfy.example.com.evil.example/", ""},
		{"https://ntfy.example.com", "https://a)**b**.evil.example/", ""},
	} {
		asked, err := url.Parse(test[0])
		require.NoError(t, err)
		words := redirectWords(&http.Response{Request: &http.Request{URL: asked}, Header: http.Header{"Location": {test[1]}}})
		want := "The ntfy server answers at another address."
		if test[2] != "" {
			want += " Enter " + test[2] + " instead."
		}
		require.Equal(t, want, words, test)
	}
}

func TestAnAnswerNeverCarriesTheSecret(t *testing.T) {
	const password = "correct horse"
	basic := base64.StdEncoding.EncodeToString([]byte("ann:" + password))
	for name, test := range map[string]struct {
		auth   Auth
		error  string
		hidden bool
	}{
		"the header":             {Auth{Secret: testToken}, "bad header Bearer " + testToken, true},
		"in capitals":            {Auth{Secret: testToken}, strings.ToUpper(testToken), true},
		"cut short":              {Auth{Secret: testToken}, "unknown token " + testToken[:12] + "…", true},
		"pulled apart":           {Auth{Secret: testToken}, testToken[:5] + `\u0007` + testToken[5:9], true},
		"the password":           {Auth{User: "ann", Secret: password}, "no such password: " + password, true},
		"as a request has it":    {Auth{User: "ann", Secret: password}, "Basic " + basic, true},
		"a short one":            {Auth{User: "ann", Secret: "p7!"}, "wrong: p7!", true},
		"nothing of it":          {Auth{Secret: testToken}, "invalid request: topic invalid", false},
		"nobody, and so nothing": {Auth{}, "invalid request: topic invalid", false},
	} {
		t.Run(name, func(t *testing.T) {
			outcome, _, _ := ask(t, test.auth, Message{Topic: "a", Message: "x"}, says(400, `{"code":40000,"error":"`+test.error+`"}`))
			want := wordsRefused
			if !test.hidden {
				want = "ntfy refused it: " + test.error
			}
			require.Equal(t, Outcome{Result: Never, Status: 400, Words: want}, outcome)
		})
	}

	outcome, _, _ := ask(t, Auth{Secret: testToken}, Message{Topic: "a", Message: "x"}, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "https://"+strings.ReplaceAll(testToken, "_", "-")+".example.com/")
		w.WriteHeader(http.StatusFound)
	})
	require.Equal(t, "The ntfy server answers at another address.", outcome.Words)
}

// What follows "Switching Protocols" is the connection itself, which no timeout
// and no context ends.
func TestAnAnswerThatNeverEnds(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = listener.Close() }()
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			_, _ = http.ReadRequest(bufio.NewReader(connection))
			_, _ = io.WriteString(connection, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: x\r\n\r\n")
			// And holds it.
		}
	}()

	server, err := ParseServer("http://" + listener.Addr().String())
	require.NoError(t, err)
	client := NewClient(Options{})
	defer client.Close()
	came := make(chan Outcome, 2)
	go func() {
		came <- client.Publish(context.Background(), server, Auth{}, Message{Topic: "a", Message: "x"})
		came <- client.Retract(context.Background(), server, Auth{}, "a", "x")
	}()
	for range 2 {
		select {
		case outcome := <-came:
			require.Equal(t, Outcome{Result: Refused, Status: http.StatusSwitchingProtocols, Words: wordsNotNtfy}, outcome)
		case <-time.After(5 * time.Second):
			t.Fatal("still waiting")
		}
	}
}

func TestANoticeWithOnlyATitle(t *testing.T) {
	_, _, body := ask(t, Auth{}, Message{Topic: "a", Title: "Maintenance *tonight*", Markdown: true}, says(200, taken))
	require.JSONEq(t, `{"topic":"a","message":"Maintenance *tonight*"}`, body, "ntfy would say \"triggered\" under it")
}

func TestNoAnswer(t *testing.T) {
	client := NewClient(Options{})
	defer client.Close()
	hurried := NewClient(Options{Timeout: 200 * time.Millisecond})
	defer hurried.Close()
	tryWith := func(client *Client, address string) Outcome {
		server, err := ParseServer(address)
		require.NoError(t, err)
		return client.Publish(context.Background(), server, Auth{Secret: testToken}, Message{Topic: "a"})
	}
	try := func(address string) Outcome { return tryWith(client, address) }

	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	require.Equal(t, Outcome{Result: Later, Words: wordsConnection}, try(closed.URL))

	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	require.Equal(t, Outcome{Result: Later, Words: wordsTimeout, Perhaps: true}, tryWith(hurried, slow.URL))
	close(release)
	slow.Close()

	hangsUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		connection, _, _ := w.(http.Hijacker).Hijack()
		_ = connection.Close()
	}))
	require.Equal(t, Outcome{Result: Later, Words: wordsConnection, Perhaps: true}, try(hangsUp.URL))
	hangsUp.Close()

	secure := httptest.NewTLSServer(says(200, taken))
	require.Equal(t, Outcome{Result: Later, Words: wordsCertificate}, try(secure.URL))
	secure.Close()

	for _, never := range []string{"http://169.254.169.254", "http://224.0.0.1", "http://0.0.0.0", "http://100.100.100.200", "http://[::ffff:169.254.169.254]"} {
		require.Equal(t, Outcome{Result: Later, Words: wordsAddress}, try(never), never)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	server, _ := ParseServer(closed.URL)
	require.Equal(t, wordsStopped, client.Publish(ctx, server, Auth{}, Message{Topic: "a"}).Words)
}

func TestANoticeTooLongIsNotSent(t *testing.T) {
	outcome, request, _ := ask(t, Auth{}, Message{Topic: "a", Message: strings.Repeat("a", maxBody)}, says(200, taken))
	require.Nil(t, request)
	require.Equal(t, Outcome{Result: Never, Words: wordsTooLong}, outcome)
}

func TestShortening(t *testing.T) {
	short := Message{Topic: "a", Title: "b", Message: "c"}
	require.Equal(t, short, short.Shortened())

	for _, text := range []string{"a", "\n", "\"", "ä", "\x01"} {
		long := Message{Topic: "a", Title: strings.Repeat("t", 5000), Message: "x" + strings.Repeat(text, 9000)}
		require.False(t, long.Fits())
		cut := long.Shortened()
		require.True(t, cut.Fits(), "%q", text)
		require.True(t, strings.HasSuffix(cut.Message, "…"))
	}
}

func TestTakingANoticeBack(t *testing.T) {
	var got *http.Request
	status, body := http.StatusOK, `{"id":"x","event":"message_delete"}`
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	defer origin.Close()
	server, _ := ParseServer(origin.URL)
	client := NewClient(Options{})
	defer client.Close()

	require.Equal(t, Done, client.Retract(context.Background(), server, Auth{Secret: testToken}, "Server", "one").Result)
	require.Equal(t, "DELETE /Server/one", got.Method+" "+got.URL.Path)
	require.Equal(t, "Bearer "+testToken, got.Header.Get("Authorization"))

	body = `<html>Welcome</html>`
	require.Equal(t, Outcome{Result: Refused, Status: 200, Words: wordsNotNtfy}, client.Retract(context.Background(), server, Auth{}, "Server", "one"))

	status = http.StatusNotFound
	require.Equal(t, wordsNoRetract, client.Retract(context.Background(), server, Auth{}, "Server", "one").Words)

	got = nil
	require.Equal(t, Never, client.Retract(context.Background(), server, Auth{}, "Server/../x", "one").Result)
	require.Nil(t, got)
}

func TestCutting(t *testing.T) {
	require.Equal(t, "abc", Cut("abc", 3))
	require.Equal(t, "…", Cut("abcd", 3))
	require.Equal(t, "ab…", Cut("abcdef", 5))
	require.Equal(t, "ä…", Cut("äöü", 5), "never half a character")
	require.Equal(t, "ab…", Cut("ab      cd", 7))
	require.Equal(t, "a b c", PlainLine("  a\n\tb\u202e\x00  c\u200f "))
	require.True(t, ValidTopic("Server_1-a"))
	for _, bad := range []string{"", "a/b", "a b", "ä", strings.Repeat("a", 65), "a\n"} {
		require.False(t, ValidTopic(bad), bad)
	}
}
