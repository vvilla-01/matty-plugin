package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Watching Twitch inside Matty (twitch_watch.go): the ticket a phone asks
// for, and the page that ticket opens, with no session at all.

func twitchWatchScene(t *testing.T) *twitchScene {
	t.Helper()

	cfg := twitchLiveConfig()
	cfg.TwitchEmbed = true
	s := newTwitchSceneWith(t, cfg)
	s.connected(t, map[string]twitchUser{twDave: daveTwitch, twErin: erinTwitch})

	return s
}

func (s *twitchScene) watch(userID, body string) *httptest.ResponseRecorder {
	return s.serve(http.MethodPost, twitchWatchPath, userID, web(userID), body, map[string]string{"X-Requested-With": "XMLHttpRequest"})
}

// watchTicket is a ticket for login, asked as Dave, and the answer it came in.
func (s *twitchScene) watchTicket(t *testing.T, login string) twitchWatchResponse {
	t.Helper()

	response := s.watch(twDave, `{"login":"`+login+`"}`)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Equal(t, "no-store", response.Header().Get("Cache-Control"))

	var answer twitchWatchResponse
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &answer))

	return answer
}

// player loads a ticket's page as a WebView does: no session, no user.
func (s *twitchScene) player(method, address string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, address, nil)
	recorder := httptest.NewRecorder()
	s.p.ServeHTTP(nil, recorder, request)

	return recorder
}

// playerAt is the page's address as ServeHTTP sees it: the plugin's prefix
// is Mattermost's to strip.
func playerAt(t *testing.T, answer twitchWatchResponse) string {
	t.Helper()

	prefix := "/plugins/" + manifestID
	require.True(t, strings.HasPrefix(answer.URL, prefix+twitchPlayerPath+"?t="), answer.URL)

	return strings.TrimPrefix(answer.URL, prefix)
}

func requireNoPlayer(t *testing.T, response *httptest.ResponseRecorder, about string) {
	t.Helper()

	require.Equal(t, http.StatusNotFound, response.Code, about)
	require.Equal(t, "text/plain; charset=utf-8", response.Header().Get("Content-Type"), about)
	require.Equal(t, "no-store", response.Header().Get("Cache-Control"), about)
	require.Equal(t, twitchPlayerGone, strings.TrimSpace(response.Body.String()), about)
	require.NotContains(t, response.Body.String(), "iframe", about)
}

// The page: Twitch's own player for that channel, named by the host the Site
// URL gives, at least Twitch's minimum size, with nothing else on it, and
// the headers that keep it that way. It loads any number of times for two
// minutes, on a ticket that needs no session and no memory.
func TestTwitchWatchOpensTwitchsOwnPlayer(t *testing.T) {
	s := twitchWatchScene(t)

	answer := s.watchTicket(t, "dave_tv")
	require.Equal(t, "chat.example.com", answer.Parent, "the Site URL's host, without its subpath")
	require.NotContains(t, answer.URL, "/mm/", "a path from the plugin root, as the clip ticket's")
	address := playerAt(t, answer)

	for load := 0; load < 3; load++ {
		page := s.player(http.MethodGet, address)
		require.Equal(t, http.StatusOK, page.Code, page.Body.String())

		header := page.Header()
		require.Equal(t, "text/html; charset=utf-8", header.Get("Content-Type"))
		body := page.Body.String()
		script := playerScript(t, body)
		sum := sha256.Sum256([]byte(script))
		require.Equal(t, "default-src 'none'; frame-src https://player.twitch.tv; style-src 'unsafe-inline'; script-src 'sha256-"+
			base64.StdEncoding.EncodeToString(sum[:])+"'; frame-ancestors 'none'", header.Get("Content-Security-Policy"),
			"the one script is allowed by its hash, and nothing else is loosened")
		require.Equal(t, "strict-origin", header.Get("Referrer-Policy"))
		require.Equal(t, "no-store", header.Get("Cache-Control"))
		require.Equal(t, "nosniff", header.Get("X-Content-Type-Options"))

		require.Contains(t, body, `<iframe src="https://player.twitch.tv/?channel=dave_tv&amp;parent=chat.example.com&amp;autoplay=true&amp;muted=false" allow="autoplay" title="Twitch">`)
		require.NotContains(t, body, "fullscreen", "Twitch's player may not go full screen: the app fills the screen when the phone is turned sideways")
		require.Contains(t, body, `<meta name="viewport" content="width=device-width, initial-scale=1">`)
		require.Contains(t, body, "position:fixed;inset:0", "the whole window, whatever html's height")
		require.Contains(t, body, "min-width:400px")
		require.Contains(t, body, "min-height:300px")
		require.Contains(t, body, "background:#000")
		require.Equal(t, 1, strings.Count(body, "<iframe"), "nothing but the player")
		require.Equal(t, 1, strings.Count(body, "<script"), "only the script that fits the page to the window")
		require.NotContains(t, script, "src")
		require.NotContains(t, body, "<a ")
	}

	// Any node: another plugin with the same secret and store opens it.
	other := twitchWatchScene(t)
	require.Equal(t, http.StatusOK, other.player(http.MethodGet, address).Code)

	// GET only.
	for _, method := range []string{http.MethodPost, http.MethodHead, http.MethodPut, http.MethodDelete} {
		require.Equal(t, http.StatusMethodNotAllowed, s.player(method, address).Code, method)
	}

	// Two minutes, then it is gone.
	s.clock.advance(twitchWatchTicketLife - time.Second)
	require.Equal(t, http.StatusOK, s.player(http.MethodGet, address).Code)
	s.clock.advance(time.Second)
	requireNoPlayer(t, s.player(http.MethodGet, address), "old")
}

// A ticket is good only as it was made: for that login, signed, in time,
// while the switch is on and the channel is still followed.
func TestTwitchWatchTicketsCannotBeMadeUp(t *testing.T) {
	s := twitchWatchScene(t)
	address := playerAt(t, s.watchTicket(t, "dave_tv"))
	ticket := strings.TrimPrefix(address, twitchPlayerPath+"?t=")
	login, rest, _ := strings.Cut(ticket, ".")
	require.Equal(t, "dave_tv", login)

	for name, made := range map[string]string{
		"no ticket":          twitchPlayerPath,
		"empty":              twitchPlayerPath + "?t=",
		"another login":      twitchPlayerPath + "?t=erin_streams." + rest,
		"another mac":        twitchPlayerPath + "?t=" + ticket[:len(ticket)-1] + "0",
		"later":              twitchPlayerPath + "?t=dave_tv.9" + rest[1:],
		"shape":              twitchPlayerPath + "?t=" + url.QueryEscape("Dave TV."+rest),
		"two tickets":        address + "&t=" + ticket,
		"another server's":   "",
		"a login in the url": twitchPlayerPath + "?t=" + ticket + "&channel=erin_streams",
	} {
		if name == "another server's" {
			other := twitchWatchScene(t)
			other.p.handleSecret = []byte("another server's secret, 32 byte")
			requireNoPlayer(t, other.player(http.MethodGet, address), name)

			continue
		}
		if name == "a login in the url" {
			page := s.player(http.MethodGet, made)
			require.Equal(t, http.StatusOK, page.Code)
			require.NotContains(t, page.Body.String(), "erin_streams")

			continue
		}
		requireNoPlayer(t, s.player(http.MethodGet, made), name)
	}

	// Somebody disconnects: their channel is not followed any more.
	s.connected(t, map[string]twitchUser{twErin: erinTwitch})
	requireNoPlayer(t, s.player(http.MethodGet, address), "not followed")

	// The switch goes off: no page, whatever ticket.
	s.connected(t, map[string]twitchUser{twDave: daveTwitch})
	require.Equal(t, http.StatusOK, s.player(http.MethodGet, address).Code)
	cfg := s.p.getConfiguration().Clone()
	cfg.TwitchEmbed = false
	s.p.setConfiguration(cfg)
	requireNoPlayer(t, s.player(http.MethodGet, address), "off")

	// Nor once the Site URL cannot embed.
	cfg = cfg.Clone()
	cfg.TwitchEmbed = true
	s.p.setConfiguration(cfg)
	s.setSite("http://chat.example.com")
	requireNoPlayer(t, s.player(http.MethodGet, address), "http")
}

// The POST's refusals, in their order: off, a Site URL Twitch's player will
// not run on, a body that is no login, too many, a channel this server does
// not follow; and who may ask at all.
func TestTwitchWatchRefusals(t *testing.T) {
	cfg := twitchLiveConfig()
	off := newTwitchSceneWith(t, cfg)
	off.connected(t, map[string]twitchUser{twDave: daveTwitch})
	refused := off.watch(twDave, `{"login":"dave_tv"}`)
	requireRefused(t, refused, http.StatusConflict, codeConflict, "off")
	require.Equal(t, twitchWatchOff, codedError(t, refused).Error)
	require.Equal(t, "no-store", refused.Header().Get("Cache-Control"))

	s := twitchWatchScene(t)
	s.setSite("https://chat.example.com:8443")
	refused = s.watch(twDave, `{"login":"dave_tv"}`)
	requireRefused(t, refused, http.StatusConflict, codeConflict, "port")
	require.Equal(t, twitchEmbedProblem("https://chat.example.com:8443"), codedError(t, refused).Error)
	s.setSite("https://chat.example.com")

	for name, body := range map[string]string{
		"not json":   `{"login":`,
		"no login":   `{}`,
		"upper case": `{"login":"Dave_TV"}`,
		"too long":   `{"login":"` + strings.Repeat("a", 26) + `"}`,
		"a path":     `{"login":"../dave"}`,
		"a number":   `{"login":7}`,
	} {
		requireRefused(t, s.watch(twDave, body), http.StatusBadRequest, codeBadRequest, name)
	}

	notFollowed := s.watch(twDave, `{"login":"somebody_else"}`)
	requireRefused(t, notFollowed, http.StatusNotFound, codeNotFound, "not followed")
	require.Equal(t, twitchWatchNotFollowed, codedError(t, notFollowed).Error)

	// Watching: linked or let in. Somebody locked is refused at the gate.
	requireRefused(t, s.watch(twDan, `{"login":"dave_tv"}`), http.StatusForbidden, accessCodeLocked, "locked")
	letIn := s.watch(twLetIn, `{"login":"dave_tv"}`)
	require.Equal(t, http.StatusOK, letIn.Code, letIn.Body.String())

	// Thirty a minute a person, counting the refusals above that got past
	// the body: the one not followed.
	for i := 0; i < twitchWatchPerMinute-1; i++ {
		require.Equal(t, http.StatusOK, s.watch(twDave, `{"login":"erin_streams"}`).Code, i)
	}
	tooMany := s.watch(twDave, `{"login":"erin_streams"}`)
	requireRefused(t, tooMany, http.StatusTooManyRequests, codeRateLimited, "too many")
	require.Positive(t, codedError(t, tooMany).RetryAfterMs)
	require.Equal(t, http.StatusOK, s.watch(twErin, `{"login":"erin_streams"}`).Code, "a meter per person")
	s.clock.advance(time.Minute)
	require.Equal(t, http.StatusOK, s.watch(twDave, `{"login":"erin_streams"}`).Code)

	// A GET to the POST's path is not the page.
	require.Equal(t, http.StatusMethodNotAllowed, s.serve(http.MethodGet, twitchWatchPath, twDave, web(twDave), "", nil).Code)
}

// On a server whose Site URL is this machine, as a developer's is, the page
// names localhost: Twitch's player accepts it there.
func TestTwitchWatchOnThisMachine(t *testing.T) {
	s := twitchWatchScene(t)
	s.setSite("http://localhost:8065")

	answer := s.watchTicket(t, "erin_streams")
	require.Equal(t, "localhost", answer.Parent)
	page := s.player(http.MethodGet, playerAt(t, answer))
	require.Equal(t, http.StatusOK, page.Code)
	require.Contains(t, page.Body.String(), "channel=erin_streams&amp;parent=localhost&amp;")
}

var playerScriptPattern = regexp.MustCompile(`(?s)<script>(.*?)</script>`)

// playerScript is the text of the player page's one script.
func playerScript(t *testing.T, body string) string {
	t.Helper()

	found := playerScriptPattern.FindStringSubmatch(body)
	require.NotNil(t, found, "the page has its script")

	return found[1]
}

// playerFit runs the player page's script under Node, in a window of the
// given size in CSS px at scale 1, as a WebView with wide viewport on
// reports it: the visual viewport's size follows the scale the page's
// viewport asks for. Each step after the first turns the window to a new
// size. It gives the viewport's content after each step, and how many times
// the script set it in all.
const playerFitHarness = `
const vm = require("vm");
const [script, steps] = [process.argv[1], JSON.parse(process.argv[2])];
let content = "width=device-width, initial-scale=1", sets = 0;
const listeners = [];
const meta = {
  getAttribute: (name) => (name === "content" ? content : null),
  setAttribute: (name, value) => { if (name === "content") { content = value; sets++; } },
};
let window = { width: steps[0][0], height: steps[0][1] };
const view = {
  scale: 1,
  get width() { return window.width / this.scale; },
  get height() { return window.height / this.scale; },
  addEventListener: (type, fn) => { if (type === "resize") listeners.push(fn); },
};
const honour = () => {
  const asked = /initial-scale=([0-9.]+)/.exec(content);
  view.scale = asked ? Number(asked[1]) : 1;
};
const fire = () => { for (let i = 0; i < 4; i++) { honour(); listeners.forEach((fn) => fn()); } };
const context = vm.createContext({
  window: { visualViewport: steps[0][2] === "none" ? undefined : view, addEventListener: (type, fn) => { if (type === "resize") listeners.push(fn); } },
  document: { querySelector: (selector) => (selector.indexOf("viewport") >= 0 ? meta : null) },
});
vm.runInContext(script, context);
const seen = [];
fire();
seen.push(content);
for (const step of steps.slice(1)) {
  window = { width: step[0], height: step[1] };
  fire();
  seen.push(content);
}
process.stdout.write(JSON.stringify({ seen, sets }));
`

func playerFit(t *testing.T, script string, steps ...[]any) ([]string, int) {
	t.Helper()

	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node is not installed here; the player page's script is not run")
	}
	encoded, err := json.Marshal(steps)
	require.NoError(t, err)
	command := exec.Command(node, "-e", playerFitHarness, script, string(encoded))
	command.Dir = t.TempDir()
	command.Env = append(os.Environ(), "NODE_OPTIONS=")
	out, err := command.Output()
	require.NoError(t, err, "%s", out)

	var answer struct {
		Seen []string `json:"seen"`
		Sets int      `json:"sets"`
	}
	require.NoError(t, json.Unmarshal(out, &answer), "%s", out)

	return answer.Seen, answer.Sets
}

func fitted(width int, scale string) string {
	return "width=" + strconv.Itoa(width) + ", initial-scale=" + scale + ", minimum-scale=" + scale +
		", maximum-scale=" + scale + ", user-scalable=no"
}

// The page follows the window in both orientations and on any width, and
// the player is never smaller than Twitch's 400 by 300 CSS px: a window
// narrower or shorter than that is laid out larger and scaled down to fit.
// The viewport is set only when it changes, so its own resize settles.
func TestThePlayerPageFitsTheWindow(t *testing.T) {
	s := twitchWatchScene(t)
	page := s.player(http.MethodGet, playerAt(t, s.watchTicket(t, "dave_tv")))
	require.Equal(t, http.StatusOK, page.Code)
	script := playerScript(t, page.Body.String())

	for name, want := range map[string]struct {
		steps [][]any
		seen  []string
	}{
		"a phone upright, then sideways": {
			[][]any{{412, 915}, {915, 412}, {412, 915}},
			[]string{fitted(412, "1"), fitted(915, "1"), fitted(412, "1")},
		},
		"narrower than 400": {
			[][]any{{360, 740}, {740, 360}},
			[]string{fitted(400, "0.9"), fitted(740, "1")},
		},
		"shorter than 300": {
			[][]any{{640, 250}},
			[]string{fitted(768, "0.8333")},
		},
		"a width that is not whole": {
			[][]any{{411.43, 890.29}},
			[]string{fitted(412, "0.9986")},
		},
		"no size yet, then a size": {
			[][]any{{412, 0}, {412, 915}},
			[]string{"width=device-width, initial-scale=1", fitted(412, "1")},
		},
		"no visual viewport, as in an old desktop browser": {
			[][]any{{1280, 720, "none"}},
			[]string{"width=device-width, initial-scale=1"},
		},
	} {
		seen, sets := playerFit(t, script, want.steps...)
		require.Equal(t, want.seen, seen, name)
		changes := 0
		last := "width=device-width, initial-scale=1"
		for _, content := range seen {
			if content != last {
				changes++
			}
			last = content
		}
		require.Equal(t, changes, sets, "%s: set only when it changes", name)
	}
}
