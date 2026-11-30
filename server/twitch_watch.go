package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Watching a Twitch stream inside Matty. While Play Twitch streams inside
// Matty is on and Twitch's player can run on pages at the Site URL, a phone
// may open a page on the server's own origin that frames Twitch's official
// player, so the parent Twitch is told is a host the page really has. A
// WebView cannot frame the player from a page of its own making.
//
//  1. POST /api/v1/twitch/watch {"login"}, signed in, linked or let in: the
//     login must be one of the Twitch channels this server follows. The
//     answer is the page's address, a path from the plugin root carrying a
//     ticket, and the host the page names as Twitch's parent.
//  2. GET /api/v1/twitch/player?t=<ticket>, with no session (a WebView has
//     none): the ticket is the right to it. It is signed with the plugin's
//     own secret, so it needs no storage and works on any node, and it lasts
//     two minutes, for any number of loads. Every rule is checked again: the
//     switch, the Site URL, and that the channel is still followed.
//
// The page holds the player and one short script of its own that fits the
// page to the screen: nothing drawn over it, and headers that let it run only
// that script, frame only Twitch's player and be framed by nothing.

const (
	twitchWatchPath  = "/api/v1/twitch/watch"
	twitchPlayerPath = "/api/v1/twitch/player"

	// How long a ticket opens the page.
	twitchWatchTicketLife = 2 * time.Minute

	// How far ahead of this node's clock another node's may be: a ticket
	// that lapses later than that is no ticket this server made.
	twitchWatchClockSlack = 5000

	// Tickets a person may ask for in a minute.
	twitchWatchPerMinute = 30

	twitchWatchDomain = "matty-twitch-watch\x00"

	maxTwitchWatchBody = 1 << 10

	twitchWatchOff         = "Playing Twitch streams inside Matty is off on this server."
	twitchWatchBadLogin    = "That is not a Twitch channel's name."
	twitchWatchNotFollowed = "This server does not follow that Twitch channel."
	twitchWatchTooMany     = "Too many Twitch streams opened just now. Wait a moment and try again."
	twitchWatchStore       = "The Twitch player could not be opened just now. Try again in a moment."
	twitchPlayerGone       = "This Twitch player has expired. Close it and open the stream again."
)

// twitchPlayerScript fits the player page to the window. It takes the
// window's size in CSS px at scale 1 (the visual viewport's size times its
// scale) and lays the page out that wide, or wider when the window is
// narrower than 400 or shorter than 300, scaled down to fit: the player is
// never smaller than Twitch's 400 by 300 and never clipped. It runs at once
// and on every resize of the window or the visual viewport, and sets the
// viewport only when that changes. A browser that ignores the viewport tag,
// as a desktop one does, is left as it was.
const twitchPlayerScript = `(function () {
  var meta = document.querySelector('meta[name="viewport"]');
  var view = window.visualViewport;
  if (!meta || !view) return;
  var seenWidth = 0, seenHeight = 0;
  function fit() {
    var width = Math.round(view.width * view.scale * 100) / 100;
    var height = Math.round(view.height * view.scale * 100) / 100;
    if (!(width > 0 && height > 0)) return;
    if (Math.abs(width - seenWidth) < 1 && Math.abs(height - seenHeight) < 1) return;
    seenWidth = width;
    seenHeight = height;
    var laid = Math.ceil(Math.max(width, 400, 300 * width / height));
    var scale = Math.floor(width / laid * 10000) / 10000;
    var content = 'width=' + laid + ', initial-scale=' + scale + ', minimum-scale=' + scale +
      ', maximum-scale=' + scale + ', user-scalable=no';
    if (meta.getAttribute('content') !== content) meta.setAttribute('content', content);
  }
  fit();
  window.addEventListener('resize', fit);
  view.addEventListener('resize', fit);
})();`

// twitchPlayerSecurity allows the page Twitch's player, its own style and
// its one script, by that script's hash.
var twitchPlayerSecurity = func() string {
	sum := sha256.Sum256([]byte(twitchPlayerScript))

	return "default-src 'none'; frame-src https://player.twitch.tv; style-src 'unsafe-inline'; script-src 'sha256-" +
		base64.StdEncoding.EncodeToString(sum[:]) + "'; frame-ancestors 'none'"
}()

var twitchWatchTicketPattern = regexp.MustCompile(`^([a-z0-9_]{1,25})\.([0-9]{1,15})\.([0-9a-f]{32})$`)

// twitchWatchResponse is the POST's answer: url, a path from the plugin root
// (/plugins/<id>/api/v1/twitch/player?t=...) without the Site URL's subpath,
// which a client appends to its own server's base address, as it does the
// clip download ticket's; and parent, the host the page names to Twitch,
// which is the Site URL's.
type twitchWatchResponse struct {
	URL    string `json:"url"`
	Parent string `json:"parent"`
}

// twitchWatchRefusal is why the page cannot be had now, as a sentence, or ""
// when it can: the switch, then the Site URL.
func (p *Plugin) twitchWatchRefusal() string {
	if !p.getConfiguration().twitchEmbedOn() {
		return twitchWatchOff
	}

	return twitchEmbedProblem(p.siteURL())
}

// twitchFollows is whether login is one of the Twitch channels this server
// follows: somebody connected it, by the login the link document holds or
// the one Twitch's last read gave a connected channel.
func (p *Plugin) twitchFollows(login string) (bool, error) {
	s := p.twitchLive()

	links, err := s.cachedLinks()
	if err != nil {
		return false, err
	}

	connected := make(map[string]bool, len(links.Users))
	for _, link := range links.Users {
		if link.Login == login {
			return true, nil
		}
		connected[link.ID] = true
	}

	for _, stream := range s.liveNow(s.now()) {
		if stream.Login == login && connected[stream.TwitchID] {
			return true, nil
		}
	}

	return false, nil
}

// handleTwitchWatch answers POST /api/v1/twitch/watch.
func (p *Plugin) handleTwitchWatch(w http.ResponseWriter, r *http.Request, userID string) {
	w.Header().Set("Cache-Control", "no-store")

	if refusal := p.twitchWatchRefusal(); refusal != "" {
		writeError(w, http.StatusConflict, refusal)
		return
	}

	var request struct {
		Login string `json:"login"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, maxTwitchWatchBody)).Decode(&request) != nil ||
		!twitchLoginPattern.MatchString(request.Login) {
		writeError(w, http.StatusBadRequest, twitchWatchBadLogin)
		return
	}

	s := p.twitchLive()
	now := s.now()

	if !s.watchLimiter.allowAt(userID, now) {
		writeTooMany(w, twitchWatchTooMany, s.watchLimiter, userID, now)
		return
	}

	followed, err := p.twitchFollows(request.Login)
	if err != nil {
		writeCodedError(w, http.StatusServiceUnavailable, twitchWatchStore, accessCodeStore)
		return
	}
	if !followed {
		writeError(w, http.StatusNotFound, twitchWatchNotFollowed)
		return
	}

	ticket, err := p.twitchWatchTicket(request.Login, now.Add(twitchWatchTicketLife).UnixMilli())
	if err != nil {
		writeCodedError(w, http.StatusServiceUnavailable, twitchWatchStore, accessCodeStore)
		return
	}

	writeJSON(w, http.StatusOK, twitchWatchResponse{
		URL:    "/plugins/" + manifestID + twitchPlayerPath + "?t=" + ticket,
		Parent: twitchParentOf(p.siteURL()),
	})
}

// twitchParentOf is the host Twitch's player is told it runs on: the Site
// URL's, in lower case, with no port.
func twitchParentOf(siteURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(siteURL))
	if err != nil {
		return ""
	}

	return strings.ToLower(parsed.Hostname())
}

// twitchWatchTicket is a ticket: the login, when it lapses, and a signature
// of both under the plugin's own secret.
func (p *Plugin) twitchWatchTicket(login string, untilMS int64) (string, error) {
	until := strconv.FormatInt(untilMS, 10)
	signature, err := p.twitchWatchSignature(login, until)
	if err != nil {
		return "", err
	}

	return login + "." + until + "." + signature, nil
}

func (p *Plugin) twitchWatchSignature(login, until string) (string, error) {
	if len(p.handleSecret) == 0 {
		return "", fmt.Errorf("there is no secret to sign a Twitch ticket with")
	}

	mac := hmac.New(sha256.New, p.handleSecret)
	mac.Write([]byte(twitchWatchDomain + login + "\x00" + until))

	return hex.EncodeToString(mac.Sum(nil))[:32], nil
}

// readTwitchWatchTicket is the login a ticket is for, when it is one this
// server signed and it has not lapsed.
func (p *Plugin) readTwitchWatchTicket(ticket string, now time.Time) (string, bool) {
	parts := twitchWatchTicketPattern.FindStringSubmatch(ticket)
	if parts == nil {
		return "", false
	}
	login, until, signature := parts[1], parts[2], parts[3]

	untilMS, err := strconv.ParseInt(until, 10, 64)
	if err != nil || now.UnixMilli() >= untilMS || untilMS-now.UnixMilli() > twitchWatchTicketLife.Milliseconds()+twitchWatchClockSlack {
		return "", false
	}

	expected, err := p.twitchWatchSignature(login, until)
	if err != nil || !hmac.Equal([]byte(expected), []byte(signature)) {
		return "", false
	}

	return login, true
}

// serveTwitchPlayer answers GET /api/v1/twitch/player?t=: the page, for a
// good ticket while every rule still holds, and otherwise a plain sentence.
// Dispatched above the user check, since a WebView has no session: the
// ticket is the only right it needs, and it is checked before anything else.
func (p *Plugin) serveTwitchPlayer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeDownloadPage(w, http.StatusMethodNotAllowed, "Method not allowed.")
		return
	}

	tickets := r.URL.Query()["t"]
	if r.URL.Path != twitchPlayerPath || len(tickets) != 1 {
		writeDownloadPage(w, http.StatusNotFound, twitchPlayerGone)
		return
	}

	login, ok := p.readTwitchWatchTicket(tickets[0], p.twitchLive().now())
	if !ok || p.twitchWatchRefusal() != "" {
		writeDownloadPage(w, http.StatusNotFound, twitchPlayerGone)
		return
	}

	followed, err := p.twitchFollows(login)
	if err != nil || !followed {
		writeDownloadPage(w, http.StatusNotFound, twitchPlayerGone)
		return
	}

	parent := twitchParentOf(p.siteURL())
	if parent == "" {
		writeDownloadPage(w, http.StatusNotFound, twitchPlayerGone)
		return
	}

	header := w.Header()
	header.Set("Content-Type", "text/html; charset=utf-8")
	header.Set("Content-Security-Policy", twitchPlayerSecurity)
	header.Set("Referrer-Policy", "strict-origin")
	header.Set("Cache-Control", "no-store")
	header.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, twitchPlayerPage(login, parent))
}

// twitchPlayerPage is the page: Twitch's player over the whole window,
// whatever html's height, black around it. Its script lays the page out to
// the window in either orientation, and larger, scaled down to fit, where
// the window is under Twitch's smallest size (400 by 300). The frame is
// allowed autoplay but not full screen, so the player cannot go full screen:
// the page already fills the window, and Matty fills the screen with it when
// the phone is turned sideways.
func twitchPlayerPage(login, parent string) string {
	player := "https://player.twitch.tv/?channel=" + url.QueryEscape(login) +
		"&parent=" + url.QueryEscape(parent) + "&autoplay=true&muted=false"

	return `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<script>` + twitchPlayerScript + `</script>
<title>Twitch</title>
<style>html,body{margin:0;background:#000;overflow:hidden}iframe{position:fixed;inset:0;display:block;border:0;width:100%;height:100%;min-width:400px;min-height:300px;background:#000}</style>
</head>
<body><iframe src="` + html.EscapeString(player) + `" allow="autoplay" title="Twitch"></iframe></body>
</html>
`
}
