// Package ntfy publishes notices to an ntfy server (https://ntfy.sh, or an
// admin's own) and takes them back.
//
// The server is one a system admin typed, so it may be on their own network
// and over plain http. What bounds a request all the same: it goes to that
// server's root and nowhere else, follows no redirect, uses no proxy from the
// environment, never connects to a link-local, multicast or cloud metadata
// address whatever a name leads to, and reads at most 64 KiB of the answer.
//
// An Outcome says what came of it in words an admin can act on. Neither it
// nor an error of this package holds the token or the password, whatever the
// other side answers. A redirect is named only when it leads to another
// address of the same server, and the reason ntfy gives with a refusal is
// passed on in its own words.
package ntfy

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/vvilla-01/matty-plugin/server/pushsend"
)

const (
	// UserAgent is what a request says it is from: no version and no address.
	UserAgent = "MattyPlugin"

	// MaxMessage is the longest message sent, in bytes. ntfy takes 4,096
	// unless its admin says otherwise; a longer one becomes an attachment on
	// a new server and an error on an old one.
	MaxMessage = 4000

	// MaxTitle is the longest title, in bytes, and MaxTags how long all tags
	// together may be.
	MaxTitle = 1000
	MaxTags  = 500

	// MaxActions is how many buttons a notice may have, by ntfy's rule.
	MaxActions = 3

	// maxBody is the longest request. ntfy reads twice its message limit
	// (8,192 bytes) of a notice sent as JSON.
	maxBody = 8000

	maxAnswer        = 64 << 10
	maxAnswerHeaders = 16 << 10
	maxServerWords   = 200
	maxRetryAfter    = time.Hour

	dialTimeout    = 5 * time.Second
	tlsTimeout     = 5 * time.Second
	requestTimeout = 15 * time.Second
	idleTimeout    = 30 * time.Second
)

// Message is one notice, as ntfy's JSON has it. Zero values are left out, and
// ntfy then uses its own defaults.
type Message struct {
	Topic    string   `json:"topic"`
	Title    string   `json:"title,omitempty"`
	Message  string   `json:"message,omitempty"`
	Priority int      `json:"priority,omitempty"`
	Tags     []string `json:"tags,omitempty"`

	// Markdown is whether Message is Markdown.
	Markdown bool `json:"markdown,omitempty"`

	// Click is what opens when the notice is tapped, Icon the picture beside
	// it, and Attach a file at an address, shown as Filename.
	Click    string `json:"click,omitempty"`
	Icon     string `json:"icon,omitempty"`
	Attach   string `json:"attach,omitempty"`
	Filename string `json:"filename,omitempty"`

	Actions []Action `json:"actions,omitempty"`

	// Delay is when it goes out, as a Unix time in seconds; "" is now.
	Delay string `json:"delay,omitempty"`

	// Email and Call are where ntfy also sends it, where it is set up to.
	Email string `json:"email,omitempty"`
	Call  string `json:"call,omitempty"`

	// SequenceID ties notices together: one with the ID of an earlier one
	// takes its place, and Retract takes it back. Servers before 2.16 don't
	// know it, and show each.
	SequenceID string `json:"sequence_id,omitempty"`

	// NotKept has ntfy not keep it for phones that are away just now, and
	// NoFirebase not pass it to Google's push service.
	NotKept    bool `json:"-"`
	NoFirebase bool `json:"-"`
}

// Action is a button.
type Action struct {
	// Action is "view" (opens URL), "http" (the phone asks URL) or "copy"
	// (puts Value on the clipboard).
	Action string `json:"action"`
	Label  string `json:"label"`

	URL     string            `json:"url,omitempty"`
	Method  string            `json:"method,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    string            `json:"body,omitempty"`
	Value   string            `json:"value,omitempty"`

	// Clear is whether pressing it also clears the notice.
	Clear bool `json:"clear,omitempty"`
}

// ---------------------------------------------------------------- the server

// Server is an ntfy server's address, checked.
type Server struct {
	root string
	host string
}

// Problem is something for an admin to put right, in a whole sentence.
type Problem string

func (p Problem) Error() string { return string(p) }

// Why an address is not one of an ntfy server.
const (
	ErrNoServer     = Problem("Enter the address of the ntfy server.")
	ErrServerScheme = Problem("The address of the ntfy server has to start with https:// or http://.")
	ErrServerPath   = Problem("Enter only the address of the ntfy server, such as https://ntfy.example.com. The topic goes below.")
	ErrServerUser   = Problem("Leave the user name and password out of the ntfy server's address. They have settings of their own.")
)

// ParseServer reads the address of an ntfy server: http or https, a host, and
// nothing after it. ntfy itself runs only at the root of its address.
func ParseServer(text string) (Server, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return Server{}, ErrNoServer
	}

	parsed, err := url.Parse(text)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" || parsed.Opaque != "" {
		return Server{}, ErrServerScheme
	}
	if parsed.User != nil {
		return Server{}, ErrServerUser
	}
	if strings.Trim(parsed.Path, "/") != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return Server{}, ErrServerPath
	}

	host := strings.ToLower(parsed.Host)

	return Server{root: parsed.Scheme + "://" + host, host: host}, nil
}

// Host is the server's host, with its port when the address has one.
func (s Server) Host() string { return s.host }

// URL is the server's address, without a slash at the end.
func (s Server) URL() string { return s.root }

var topicRE = regexp.MustCompile(`^[-_A-Za-z0-9]{1,64}$`)

// ValidTopic is whether ntfy takes text as a topic, or as a SequenceID.
func ValidTopic(text string) bool { return topicRE.MatchString(text) }

// ---------------------------------------------------------------- the account

// Auth is who publishes: an access token, or a user name and a password.
// Empty is nobody, for a topic anybody may write to.
type Auth struct {
	User   string
	Secret string
}

// ErrSecretShape is a token that cannot travel in a request.
const ErrSecretShape = Problem("The access token holds a character no token has.")

func (a Auth) set(request *http.Request) error {
	switch {
	case a.User != "":
		request.SetBasicAuth(a.User, a.Secret)
	case a.Secret == "":
	case strings.ContainsFunc(a.Secret, func(r rune) bool { return r <= ' ' || r > '~' }):
		return ErrSecretShape
	default:
		request.Header.Set("Authorization", "Bearer "+a.Secret)
	}

	return nil
}

// ---------------------------------------------------------------- the outcome

// Result is what came of a request.
type Result int

const (
	// Done: ntfy took it.
	Done Result = iota + 1

	// Later: ntfy could not be reached, or cannot just now. The same goes for
	// every notice.
	Later

	// Refused: ntfy does not know the account, does not let it publish
	// there, or is not what answers. It goes through once somebody has put
	// that right.
	Refused

	// Never: this notice will not go through as it is.
	Never
)

// Outcome is what came of a request, and Words is why, for an admin.
type Outcome struct {
	Result Result
	Words  string

	// Status is ntfy's HTTP status, 0 without an answer.
	Status int

	// RetryAfter is how long ntfy asked to be left alone, an hour at most.
	RetryAfter time.Duration

	// ID is the notice's own, once ntfy has taken it.
	ID string

	// Perhaps is, without an answer, that the whole request had been sent: ntfy
	// may have taken the notice all the same.
	Perhaps bool

	// Account is that ntfy itself turned the account away, or found that it may
	// not publish to the topic: another token or right would help.
	Account bool
}

const (
	wordsTimeout     = "The ntfy server did not answer in time."
	wordsName        = "The name of the ntfy server could not be looked up."
	wordsConnection  = "The ntfy server could not be reached."
	wordsCertificate = "The certificate of the ntfy server did not pass its check."
	wordsAddress     = "The ntfy server's name leads to an address this plugin never connects to."
	wordsStopped     = "It was stopped before ntfy answered."
	wordsNotNtfy     = "What answers at the ntfy server's address is not ntfy."
	wordsInFront     = "Something in front of the ntfy server refused the notice, not ntfy itself."
	wordsUnknown     = "ntfy does not know this access token, or user name and password."
	wordsNotAllowed  = "ntfy does not let this account publish to this topic."
	wordsNobody      = "ntfy lets nobody publish to this topic without an access token."
	wordsBusy        = "ntfy takes no more notices from this server for now."
	wordsTooLong     = "This notice is too long for ntfy."
	wordsRefused     = "ntfy refused it."
	wordsNoRetract   = "This ntfy server cannot take notices back. Version 2.16 and newer can."
)

// ---------------------------------------------------------------- the client

// Client sends notices. It is safe for use by several goroutines.
type Client struct {
	http      *http.Client
	transport *http.Transport
}

// Options set up a Client. The zero value is what is used outside tests.
type Options struct {
	// RootCAs are the certificates TLS trusts; nil is the system's.
	RootCAs *x509.CertPool

	// Timeout is for a whole request; 0 is 15 seconds.
	Timeout time.Duration
}

var errAddressRefused = errors.New("not an address of an ntfy server")

// NewClient is a Client under options.
func NewClient(options Options) *Client {
	if options.Timeout <= 0 {
		options.Timeout = requestTimeout
	}

	dialer := &net.Dialer{
		Timeout:   dialTimeout,
		KeepAlive: 30 * time.Second,
		// Once the name is resolved, for every address it leads to.
		Control: func(_, address string, _ syscall.RawConn) error {
			at, err := netip.ParseAddrPort(address)
			if err != nil || !pushsend.AdminAddress(at.Addr()) {
				return errAddressRefused
			}

			return nil
		},
	}
	transport := &http.Transport{
		Proxy:                  nil,
		DialContext:            dialer.DialContext,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: options.RootCAs},
		TLSHandshakeTimeout:    tlsTimeout,
		MaxIdleConnsPerHost:    1,
		MaxConnsPerHost:        4,
		IdleConnTimeout:        idleTimeout,
		MaxResponseHeaderBytes: maxAnswerHeaders,
		ForceAttemptHTTP2:      true,
	}

	return &Client{
		transport: transport,
		http: &http.Client{
			Transport: transport,
			Timeout:   options.Timeout,
			// A redirect would take the token along, or turn the notice into
			// a GET that ntfy answers with its web page.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// Close lets idle connections go.
func (c *Client) Close() { c.transport.CloseIdleConnections() }

// encoded is the notice as ntfy is sent it. One with only a title goes as a
// message without one, which looks the same: ntfy puts the word "triggered"
// where a message is missing.
func (m Message) encoded() ([]byte, error) {
	if m.Message == "" && m.Title != "" {
		m.Title, m.Message, m.Markdown = "", m.Title, false
	}

	var body bytes.Buffer
	encoder := json.NewEncoder(&body)
	// "<" as six characters would only use up the length ntfy takes.
	encoder.SetEscapeHTML(false)
	err := encoder.Encode(m)

	return body.Bytes(), err
}

// Fits is whether the notice is short enough to be sent.
func (m Message) Fits() bool {
	body, err := m.encoded()

	return err == nil && len(body) <= maxBody && len(m.Message) <= MaxMessage && len(m.Title) <= MaxTitle
}

// Shortened is the notice with its title and message cut to what fits.
func (m Message) Shortened() Message {
	m.Title = Cut(m.Title, MaxTitle)
	for limit := MaxMessage; ; limit -= 250 {
		m.Message = Cut(m.Message, limit)
		if m.Fits() || limit <= 250 {
			return m
		}
	}
}

// Publish sends message to server.
func (c *Client) Publish(ctx context.Context, server Server, auth Auth, message Message) Outcome {
	body, err := message.encoded()
	if err != nil || len(body) > maxBody {
		return Outcome{Result: Never, Words: wordsTooLong}
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodPost, server.root+"/", bytes.NewReader(body))
	if err != nil {
		return Outcome{Result: Never, Words: ErrServerScheme.Error()}
	}
	request.Header.Set("Content-Type", "application/json")
	if message.NotKept {
		request.Header.Set("X-Cache", "no")
	}
	if message.NoFirebase {
		request.Header.Set("X-Firebase", "no")
	}

	outcome, answer := c.do(request, auth)
	if outcome.Result != Done {
		return outcome
	}

	return confirmed(outcome, answer)
}

// confirmed is a yes that says what ntfy's says. A web server that is not ntfy
// may well answer anything with a yes.
func confirmed(outcome Outcome, answer []byte) Outcome {
	var taken struct {
		ID    string `json:"id"`
		Event string `json:"event"`
	}
	if json.Unmarshal(answer, &taken) != nil || taken.ID == "" || taken.Event == "" {
		return Outcome{Result: Refused, Status: outcome.Status, Words: wordsNotNtfy}
	}
	outcome.ID = taken.ID

	return outcome
}

// Retract takes back the notices sent to topic as sequenceID, also one that
// is still waiting for its time.
func (c *Client) Retract(ctx context.Context, server Server, auth Auth, topic, sequenceID string) Outcome {
	if !ValidTopic(topic) || !ValidTopic(sequenceID) {
		return Outcome{Result: Never, Words: wordsNoRetract}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodDelete, server.root+"/"+topic+"/"+sequenceID, nil)
	if err != nil {
		return Outcome{Result: Never, Words: ErrServerScheme.Error()}
	}

	outcome, answer := c.do(request, auth)
	switch {
	case outcome.Status == http.StatusNotFound || outcome.Status == http.StatusMethodNotAllowed:
		outcome.Words = wordsNoRetract
	case outcome.Result == Done:
		return confirmed(outcome, answer)
	}

	return outcome
}

// do is one request, and the body of an answer that says yes.
func (c *Client) do(request *http.Request, auth Auth) (Outcome, []byte) {
	request.Header.Set("User-Agent", UserAgent)
	if err := auth.set(request); err != nil {
		return Outcome{Result: Refused, Words: err.Error()}, nil
	}

	var sent atomic.Bool
	request = request.WithContext(httptrace.WithClientTrace(request.Context(), &httptrace.ClientTrace{
		WroteRequest: func(wrote httptrace.WroteRequestInfo) { sent.Store(wrote.Err == nil) },
	}))
	response, err := c.http.Do(request)
	if err != nil {
		outcome := failed(request.Context(), err)
		outcome.Perhaps = sent.Load()

		return outcome, nil
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode < http.StatusOK {
		// "Switching Protocols": what follows is no answer but the connection
		// itself, which no timeout ends. ntfy never says so to these requests.
		return Outcome{Result: Refused, Status: response.StatusCode, Words: wordsNotNtfy}, nil
	}
	answer, err := io.ReadAll(io.LimitReader(response.Body, maxAnswer))
	if err != nil && response.StatusCode < http.StatusMultipleChoices {
		// Sent again under the same SequenceID, it takes its own place.
		outcome := failed(request.Context(), err)
		outcome.Perhaps = true

		return outcome, nil
	}

	return answered(response, answer, auth), answer
}

// failed is a request that got no answer.
func failed(ctx context.Context, err error) Outcome {
	var (
		name        *net.DNSError
		certificate *tls.CertificateVerificationError
		hostname    x509.HostnameError
		authority   x509.UnknownAuthorityError
		timeout     interface{ Timeout() bool }
	)
	outcome := Outcome{Result: Later, Words: wordsConnection}

	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		outcome.Words = wordsStopped
	case errors.Is(err, errAddressRefused):
		outcome.Words = wordsAddress
	case errors.As(err, &certificate), errors.As(err, &hostname), errors.As(err, &authority):
		outcome.Words = wordsCertificate
	case errors.As(err, &name):
		outcome.Words = wordsName
	case errors.As(err, &timeout) && timeout.Timeout():
		outcome.Words = wordsTimeout
	}

	return outcome
}

// answered is what an answer means.
func answered(response *http.Response, answer []byte, auth Auth) Outcome {
	status := response.StatusCode
	outcome := Outcome{Status: status}
	fromNtfy, said := serverWords(answer, auth)

	switch {
	case status >= 200 && status <= 299:
		outcome.Result = Done
	case status >= 300 && status <= 399:
		outcome.Result, outcome.Words = Refused, redirectWords(response)
	case (status == http.StatusUnauthorized || status == http.StatusForbidden) && !fromNtfy:
		outcome.Result, outcome.Words = Refused, wordsInFront
	case status == http.StatusUnauthorized:
		outcome.Result, outcome.Words, outcome.Account = Refused, wordsUnknown, true
	case status == http.StatusForbidden && auth == (Auth{}):
		outcome.Result, outcome.Words, outcome.Account = Refused, wordsNobody, true
	case status == http.StatusForbidden:
		outcome.Result, outcome.Words, outcome.Account = Refused, wordsNotAllowed, true
	case status == http.StatusTooManyRequests:
		outcome.Result, outcome.Words = Later, wordsBusy
		outcome.RetryAfter = retryAfter(response.Header.Get("Retry-After"))
	case status == http.StatusRequestTimeout || status >= 500:
		outcome.Result, outcome.Words = Later, "The ntfy server answered with an error ("+strconv.Itoa(status)+")."
		outcome.RetryAfter = retryAfter(response.Header.Get("Retry-After"))
	case status == http.StatusRequestEntityTooLarge:
		outcome.Result, outcome.Words = Never, wordsTooLong
	case !fromNtfy:
		outcome.Result, outcome.Words = Refused, wordsNotNtfy
	case said == "":
		outcome.Result, outcome.Words = Never, wordsRefused
	default:
		outcome.Result, outcome.Words = Never, "ntfy refused it: "+said
	}

	return outcome
}

// serverWords is whether an answer is one of ntfy's, and the reason it gives
// with a refusal. A reason that repeats some of the token or password is left
// out: it goes to the log and to browsers, where those never go.
func serverWords(answer []byte, auth Auth) (fromNtfy bool, reason string) {
	var refusal struct {
		Code  int    `json:"code"`
		Error string `json:"error"`
	}
	if json.Unmarshal(answer, &refusal) != nil || refusal.Code == 0 {
		return false, ""
	}
	if auth.givenAwayBy(refusal.Error) || auth.givenAwayBy(PlainLine(refusal.Error)) {
		return true, ""
	}

	return true, Cut(PlainLine(refusal.Error), maxServerWords)
}

// givenAwayBy is whether text holds the token or the password, or eight
// characters in a row of it, in any case, as it is or as a request carries it.
func (a Auth) givenAwayBy(text string) bool {
	if a.Secret == "" {
		return false
	}

	const part = 8
	text = strings.ToLower(text)
	for _, secret := range []string{a.Secret, base64.StdEncoding.EncodeToString([]byte(a.User + ":" + a.Secret))} {
		secret = strings.ToLower(secret)
		for i := 0; i == 0 || i+part <= len(secret); i++ {
			if strings.Contains(text, secret[i:min(i+part, len(secret))]) {
				return true
			}
		}
	}

	return false
}

// redirectWords names the address to enter instead, when that is the same
// server's: with https:// for http://, with or without "www.", or on another
// port. Any other is what answers saying where the notices and the token
// should go, and an admin who reads it here would take it for the plugin's
// advice.
func redirectWords(response *http.Response) string {
	const at = "The ntfy server answers at another address"
	location, err := response.Location()
	if err != nil {
		return at + "."
	}
	server, err := ParseServer(location.Scheme + "://" + location.Host)
	if err != nil {
		return at + "."
	}
	asked, bare := response.Request.URL, func(host string) string { return strings.TrimPrefix(strings.ToLower(host), "www.") }
	if bare(location.Hostname()) != bare(asked.Hostname()) || (asked.Scheme == "https" && location.Scheme != "https") {
		return at + "."
	}
	if server.root == asked.Scheme+"://"+strings.ToLower(asked.Host) {
		// Its own web page, or a page to sign in on.
		return wordsNotNtfy
	}

	return at + ". Enter " + server.root + " instead."
}

func retryAfter(header string) time.Duration {
	seconds, err := strconv.Atoi(strings.TrimSpace(header))
	if err != nil || seconds <= 0 {
		return 0
	}

	return min(time.Duration(min(seconds, int(maxRetryAfter/time.Second)))*time.Second, maxRetryAfter)
}

// ---------------------------------------------------------------- text

// PlainLine is text on one line, without what would hide or reorder it.
func PlainLine(text string) string {
	text = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.IsControl(r), unicode.Is(unicode.Bidi_Control, r), r == utf8.RuneError:
			return -1
		}

		return r
	}, text)

	return strings.Join(strings.Fields(text), " ")
}

// Cut is text of at most limit bytes, ending in "…" when some is left out,
// and never in the middle of a character.
func Cut(text string, limit int) string {
	if len(text) <= limit {
		return text
	}

	end := max(0, limit-len("…"))
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}

	return strings.TrimRightFunc(text[:end], unicode.IsSpace) + "…"
}
