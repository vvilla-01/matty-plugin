package standin

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Twitch stands in for what Matty Plugin asks of Twitch, on its three hosts
// at once (id.twitch.tv, api.twitch.tv and static-cdn.jtvnw.net), so that
// Twitch live can be developed on one machine:
//
//	GET  /oauth2/authorize                     the approval page Connect Twitch sends a browser to
//	POST /oauth2/token                         an application's token, and a sign-in's code exchanged
//	GET  /oauth2/validate                      whether a token is still good, and whose application's
//	POST /oauth2/revoke                        a token taken back
//	GET  /helix/users                          Get Users: by id, by login, or whose a token is
//	GET  /helix/streams                        Get Streams: which of these channels are live
//	GET  /previews-ttv/live_user_<login>-<w>x<h>.jpg   a live channel's preview picture
//
// The approval vouches for whichever channel is picked: on its page, or with
// as=<login> added to the address, which is how a script connects somebody.
// cancel=1 is somebody pressing Cancel. Any Client ID and Client Secret are
// an application's. Every check the plugin makes of an answer still runs:
// the ID token names the application, the nonce and the channel as Twitch's
// does, and a code is good once, for the address it was issued for.
//
// Channels are steered while it runs:
//
//	curl -X POST 'localhost:7788/fake/twitch?login=alice&live=true&game=Factorio'    live, in a category
//	curl -X POST 'localhost:7788/fake/twitch?login=alice&title=Ranked&viewers=42'    its title and viewers
//	curl -X POST 'localhost:7788/fake/twitch?login=alice&live=false'                 off the air
//	curl -X POST 'localhost:7788/fake/twitch?api=429'                                Helix answers 429 (or 500, 503) until api=200
//	curl 'localhost:7788/fake/twitch'                                                everything it holds
//
// A channel's Twitch id is worked out from its login, so the same login is the
// same channel after a restart, and a connection the plugin kept still finds
// it. Only a plugin built with the villanet_standin tag asks it; a release
// asks Twitch.
type Twitch struct {
	// Now is the clock tokens and streams are stamped with. time.Now unless
	// a test moves time by hand.
	Now func() time.Time

	mu       sync.Mutex
	channels map[string]*TwitchChannel // by login
	tokens   map[string]twitchToken    // by the token itself
	codes    map[string]twitchCode     // sign-ins not yet exchanged
	api      int                       // the status Helix answers with; 200 is working
	calls    int                       // Get Streams calls so far
	mux      *http.ServeMux
}

// TwitchChannel is one channel as the stand-in holds it.
type TwitchChannel struct {
	Login   string    `json:"login"`
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Live    bool      `json:"live"`
	Title   string    `json:"title"`
	Game    string    `json:"game"`
	Viewers int       `json:"viewers"`
	Started time.Time `json:"started"`
}

// twitchToken is a token handed out: an application's (no login) or a
// channel's own, after a sign-in.
type twitchToken struct {
	clientID string
	login    string
}

// twitchCode is a sign-in approved and not yet exchanged.
type twitchCode struct {
	clientID, redirectURI, nonce, login string
}

const (
	// What Twitch's ID tokens name as their issuer, wherever the stand-in
	// runs: the plugin takes nothing else.
	twitchIssuer = "https://id.twitch.tv/oauth2"

	// How long a token lasts, as Twitch says it: about two months.
	twitchTokenSeconds = 5_000_000

	// The biggest preview picture it draws.
	maxTwitchPreviewWidth, maxTwitchPreviewHeight = 1920, 1080
)

var (
	twitchLoginShape   = regexp.MustCompile(`^[a-z0-9_]{1,25}$`)
	twitchPreviewShape = regexp.MustCompile(`^/previews-ttv/live_user_([a-z0-9_]{1,25})-([0-9]{1,4})x([0-9]{1,4})\.jpg$`)
)

// NewTwitch makes a Twitch with these channels: each entry is a login, or
// login=game for a channel that is live in that category from the start.
func NewTwitch(channels ...string) *Twitch {
	s := &Twitch{
		Now:      time.Now,
		channels: map[string]*TwitchChannel{},
		tokens:   map[string]twitchToken{},
		codes:    map[string]twitchCode{},
		api:      http.StatusOK,
		mux:      http.NewServeMux(),
	}

	for _, entry := range channels {
		login, game, live := strings.Cut(strings.TrimSpace(entry), "=")
		channel := s.channelFor(login)
		if channel != nil && live {
			channel.Live, channel.Game, channel.Title = true, game, "Playing "+game
			channel.Viewers, channel.Started = 7, s.Now().Add(-25*time.Minute)
		}
	}

	s.Routes(s.mux)

	return s
}

// Routes adds Twitch's addresses, and the stand-in's own, to mux.
func (s *Twitch) Routes(mux *http.ServeMux) {
	mux.HandleFunc("/oauth2/authorize", s.authorize)
	mux.HandleFunc("/oauth2/token", s.token)
	mux.HandleFunc("/oauth2/validate", s.validate)
	mux.HandleFunc("/oauth2/revoke", s.revoke)
	mux.HandleFunc("/helix/users", s.users)
	mux.HandleFunc("/helix/streams", s.streams)
	mux.HandleFunc("/previews-ttv/", s.preview)
	mux.HandleFunc("/ttv-static/", s.placeholder)
	mux.HandleFunc("/fake/twitch", s.steer)
}

func (s *Twitch) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.mux.ServeHTTP(w, r) }

// TwitchID is the Twitch id of the channel with this login: the same digits
// for the same login, every time.
func TwitchID(login string) string {
	sum := sha256.Sum256([]byte("matty stand-in twitch channel " + login))

	return strconv.FormatUint(100000000+binary.BigEndian.Uint64(sum[:8])%800000000, 10)
}

// channelFor finds the channel with this login, and makes it when it is new:
// any login connects. nil for a login Twitch would not have. With mu held,
// or before anything is served.
func (s *Twitch) channelFor(login string) *TwitchChannel {
	login = strings.TrimSpace(login)
	if !twitchLoginShape.MatchString(login) {
		return nil
	}

	if channel, known := s.channels[login]; known {
		return channel
	}

	name := strings.ToUpper(login[:1]) + login[1:]
	channel := &TwitchChannel{Login: login, ID: TwitchID(login), Name: name}
	s.channels[login] = channel

	return channel
}

// Channel is a copy of the channel with this login, for a test to read.
func (s *Twitch) Channel(login string) (TwitchChannel, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	channel, known := s.channels[login]
	if !known {
		return TwitchChannel{}, false
	}

	return *channel, true
}

// Calls is how many Get Streams calls there have been.
func (s *Twitch) Calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.calls
}

func randomWord(n int) string {
	buffer := make([]byte, n)
	_, _ = rand.Read(buffer)

	return hex.EncodeToString(buffer)
}

// twitchError is how Twitch's id host refuses: a status and a message.
func twitchError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]any{"status": status, "message": message})
}

// ---------------------------------------------------------------- id.twitch.tv

var twitchApprovePage = template.Must(template.New("approve").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Stand-in Twitch</title>
<style>body{font:16px system-ui,sans-serif;max-width:28em;margin:3em auto;padding:0 1em}input,button{font:inherit;padding:.4em}</style>
</head><body>
<h1>Stand-in Twitch</h1>
<p>An application asks to know who you are on Twitch. Pick the channel to connect: any login works here, and nothing is checked.</p>
<form method="get" action="/oauth2/authorize">
{{range $name, $values := .Query}}{{range $values}}<input type="hidden" name="{{$name}}" value="{{.}}">{{end}}{{end}}
<p><label>Twitch login <input name="as" value="alice" pattern="[a-z0-9_]{1,25}" required></label></p>
<p><button type="submit">Authorize</button> <button type="submit" name="cancel" value="1" formnovalidate>Cancel</button></p>
</form>
</body></html>
`))

func (s *Twitch) authorize(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	query := r.URL.Query()
	redirectURI := query.Get("redirect_uri")
	back, err := url.Parse(redirectURI)
	switch {
	case query.Get("response_type") != "code":
		http.Error(w, "The stand-in Twitch only hands out codes: response_type=code is needed.", http.StatusBadRequest)
		return
	case query.Get("client_id") == "":
		http.Error(w, "The stand-in Twitch needs the application's client_id.", http.StatusBadRequest)
		return
	case err != nil || back.Host == "" || (back.Scheme != "https" && back.Scheme != "http"):
		http.Error(w, "The stand-in Twitch refuses this, as Twitch would: redirect_uri is not an address.", http.StatusBadRequest)
		return
	case !strings.Contains(" "+query.Get("scope")+" ", " openid "):
		http.Error(w, "The stand-in Twitch signs in with OpenID Connect only: scope must include openid.", http.StatusBadRequest)
		return
	}

	state := query.Get("state")

	if query.Get("cancel") != "" {
		http.Redirect(w, r, withQuery(redirectURI, url.Values{
			"error":             {"access_denied"},
			"error_description": {"The user denied you access"},
			"state":             {state},
		}), http.StatusFound)

		return
	}

	login := query.Get("as")
	if login == "" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		delete(query, "as")
		delete(query, "cancel")
		_ = twitchApprovePage.Execute(w, map[string]any{"Query": query})

		return
	}

	s.mu.Lock()
	channel := s.channelFor(login)
	code := randomWord(15)
	if channel != nil {
		s.codes[code] = twitchCode{clientID: query.Get("client_id"), redirectURI: redirectURI, nonce: query.Get("nonce"), login: channel.Login}
	}
	s.mu.Unlock()

	if channel == nil {
		http.Error(w, "Not a login the stand-in Twitch can connect: lower-case letters, digits and underscores, at most 25.", http.StatusBadRequest)
		return
	}

	http.Redirect(w, r, withQuery(redirectURI, url.Values{"code": {code}, "scope": {"openid"}, "state": {state}}), http.StatusFound)
}

func (s *Twitch) token(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		twitchError(w, http.StatusBadRequest, "invalid request")
		return
	}

	clientID, secret := r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	if clientID == "" {
		twitchError(w, http.StatusBadRequest, "invalid client")
		return
	}
	if secret == "" {
		twitchError(w, http.StatusForbidden, "invalid client secret")
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	switch r.PostForm.Get("grant_type") {
	case "client_credentials":
		token := randomWord(15)
		s.tokens[token] = twitchToken{clientID: clientID}
		writeJSON(w, http.StatusOK, map[string]any{"access_token": token, "expires_in": twitchTokenSeconds, "token_type": "bearer"})

	case "authorization_code":
		code, known := s.codes[r.PostForm.Get("code")]
		delete(s.codes, r.PostForm.Get("code"))
		if !known || code.clientID != clientID || code.redirectURI != r.PostForm.Get("redirect_uri") {
			twitchError(w, http.StatusBadRequest, "Invalid authorization code")
			return
		}

		channel := s.channels[code.login]
		token := randomWord(15)
		s.tokens[token] = twitchToken{clientID: clientID, login: channel.Login}
		writeJSON(w, http.StatusOK, map[string]any{
			"access_token":  token,
			"refresh_token": randomWord(25),
			"expires_in":    14000,
			"id_token":      s.idToken(clientID, code.nonce, channel.ID),
			"scope":         []string{"openid"},
			"token_type":    "bearer",
		})

	default:
		twitchError(w, http.StatusBadRequest, "unsupported grant type")
	}
}

// idToken is an ID token as Twitch's token endpoint hands one over, in the
// same request that exchanged the code: the plugin reads its claims and does
// not check a signature, as OpenID Connect allows there, so this one has a
// signature of nobody's. With mu held.
func (s *Twitch) idToken(clientID, nonce, sub string) string {
	now := s.Now()
	part := func(value any) string {
		encoded, _ := json.Marshal(value)
		return base64.RawURLEncoding.EncodeToString(encoded)
	}

	return part(map[string]string{"alg": "RS256", "typ": "JWT", "kid": "stand-in"}) + "." +
		part(map[string]any{
			"aud": clientID, "exp": now.Add(15 * time.Minute).Unix(), "iat": now.Unix(),
			"iss": twitchIssuer, "sub": sub, "nonce": nonce, "azp": clientID,
		}) + "." + base64.RawURLEncoding.EncodeToString([]byte("stand-in"))
}

// bearer is the token a request carries after scheme ("OAuth" or "Bearer"),
// and what it is, when it is one the stand-in handed out.
func (s *Twitch) bearer(r *http.Request, scheme string) (string, twitchToken, bool) {
	given, found := strings.CutPrefix(r.Header.Get("Authorization"), scheme+" ")
	if !found {
		return "", twitchToken{}, false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	token, known := s.tokens[given]

	return given, token, known
}

func (s *Twitch) validate(w http.ResponseWriter, r *http.Request) {
	_, token, known := s.bearer(r, "OAuth")
	if !known {
		twitchError(w, http.StatusUnauthorized, "invalid access token")
		return
	}

	answer := map[string]any{"client_id": token.clientID, "scopes": []string{}, "expires_in": twitchTokenSeconds}
	if token.login != "" {
		answer["login"], answer["user_id"] = token.login, TwitchID(token.login)
		answer["scopes"] = []string{"openid"}
	}
	writeJSON(w, http.StatusOK, answer)
}

func (s *Twitch) revoke(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil || r.PostForm.Get("client_id") == "" {
		twitchError(w, http.StatusBadRequest, "missing client id")
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	token, known := s.tokens[r.PostForm.Get("token")]
	if !known || token.clientID != r.PostForm.Get("client_id") {
		twitchError(w, http.StatusBadRequest, "Invalid token")
		return
	}
	delete(s.tokens, r.PostForm.Get("token"))
	w.WriteHeader(http.StatusOK)
}

// ---------------------------------------------------------------- api.twitch.tv

// helix checks a Helix request as Twitch does: a known token, for the Client
// ID it names, and the status Helix is steered to. It answers the request
// itself when it fails, and says whose token it was.
func (s *Twitch) helix(w http.ResponseWriter, r *http.Request) (twitchToken, bool) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return twitchToken{}, false
	}

	_, token, known := s.bearer(r, "Bearer")
	if !known || token.clientID != r.Header.Get("Client-Id") {
		twitchError(w, http.StatusUnauthorized, "Invalid OAuth token")
		return twitchToken{}, false
	}

	s.mu.Lock()
	status := s.api
	s.mu.Unlock()

	header := w.Header()
	header.Set("Ratelimit-Limit", "800")
	header.Set("Ratelimit-Remaining", "799")
	header.Set("Ratelimit-Reset", strconv.FormatInt(s.Now().Add(time.Minute).Unix(), 10))
	if status != http.StatusOK {
		twitchError(w, status, http.StatusText(status))
		return twitchToken{}, false
	}

	return token, true
}

func (s *Twitch) users(w http.ResponseWriter, r *http.Request) {
	token, ok := s.helix(w, r)
	if !ok {
		return
	}

	query := r.URL.Query()
	ids, logins := query["id"], query["login"]

	s.mu.Lock()
	defer s.mu.Unlock()

	var found []*TwitchChannel
	if len(ids) == 0 && len(logins) == 0 {
		if token.login == "" {
			twitchError(w, http.StatusBadRequest, "Missing User OAUTH Token")
			return
		}
		found = append(found, s.channels[token.login])
	}
	for _, channel := range s.sortedLocked() {
		for _, id := range ids {
			if id == channel.ID {
				found = append(found, channel)
			}
		}
		for _, login := range logins {
			if strings.EqualFold(login, channel.Login) {
				found = append(found, channel)
			}
		}
	}

	data := make([]map[string]any, 0, len(found))
	for _, channel := range found {
		data = append(data, map[string]any{
			"id": channel.ID, "login": channel.Login, "display_name": channel.Name,
			"type": "", "broadcaster_type": "", "description": "A stand-in Twitch channel.",
			"profile_image_url": "", "offline_image_url": "", "view_count": 0,
			"created_at": "2020-01-01T00:00:00Z",
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": data})
}

func (s *Twitch) streams(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.helix(w, r); !ok {
		return
	}

	query := r.URL.Query()
	wanted := map[string]bool{}
	for _, id := range query["user_id"] {
		wanted[id] = true
	}
	for _, login := range query["user_login"] {
		wanted["login:"+strings.ToLower(login)] = true
	}
	if len(wanted) > 100 {
		twitchError(w, http.StatusBadRequest, "The parameter \"user_id\" was malformed: the value must be at most 100 entries")
		return
	}

	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	pictures := scheme + "://" + r.Host + "/previews-ttv/live_user_"

	s.mu.Lock()
	defer s.mu.Unlock()

	s.calls++
	data := []map[string]any{}
	for _, channel := range s.sortedLocked() {
		if !channel.Live || (!wanted[channel.ID] && !wanted["login:"+channel.Login]) {
			continue
		}
		if query.Get("type") != "" && query.Get("type") != "all" && query.Get("type") != "live" {
			continue
		}

		data = append(data, map[string]any{
			"id":            TwitchID("stream " + channel.Login),
			"user_id":       channel.ID,
			"user_login":    channel.Login,
			"user_name":     channel.Name,
			"game_id":       "",
			"game_name":     channel.Game,
			"type":          "live",
			"title":         channel.Title,
			"viewer_count":  channel.Viewers,
			"started_at":    channel.Started.UTC().Format(time.RFC3339),
			"language":      "en",
			"thumbnail_url": pictures + channel.Login + "-{width}x{height}.jpg",
			"tag_ids":       []string{},
			"tags":          []string{},
			"is_mature":     false,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": data, "pagination": map[string]any{}})
}

// ---------------------------------------------------------------- static-cdn.jtvnw.net

// preview is a live channel's picture, as big as asked: its login's colour,
// with a band that moves with the minute. A channel that is not live is sent
// to the placeholder, as Twitch sends it.
func (s *Twitch) preview(w http.ResponseWriter, r *http.Request) {
	parts := twitchPreviewShape.FindStringSubmatch(r.URL.Path)
	if parts == nil {
		http.NotFound(w, r)
		return
	}
	width, _ := strconv.Atoi(parts[2])
	height, _ := strconv.Atoi(parts[3])

	s.mu.Lock()
	channel, known := s.channels[parts[1]]
	live := known && channel.Live
	s.mu.Unlock()

	if !live || width < 1 || height < 1 || width > maxTwitchPreviewWidth || height > maxTwitchPreviewHeight {
		http.Redirect(w, r, fmt.Sprintf("/ttv-static/404_preview-%dx%d.jpg", max(width, 1), max(height, 1)), http.StatusFound)
		return
	}

	sum := sha256.Sum256([]byte(parts[1]))
	band := (s.Now().Minute() * height / 60)
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "public, max-age=60")
	_, _ = w.Write(picture(width, height, color.RGBA{R: sum[0], G: sum[1], B: sum[2], A: 255}, band))
}

// placeholder is Twitch's picture for a channel that is not live: grey.
func (s *Twitch) placeholder(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "image/jpeg")
	_, _ = w.Write(picture(64, 36, color.RGBA{R: 100, G: 100, B: 100, A: 255}, -1))
}

func picture(width, height int, fill color.RGBA, band int) []byte {
	canvas := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		shade := fill
		if band >= 0 && y >= band && y < band+max(height/12, 1) {
			shade = color.RGBA{R: 255, G: 255, B: 255, A: 255}
		}
		for x := 0; x < width; x++ {
			canvas.SetRGBA(x, y, shade)
		}
	}

	var out bytes.Buffer
	_ = jpeg.Encode(&out, canvas, &jpeg.Options{Quality: 70})

	return out.Bytes()
}

// ---------------------------------------------------------------- the stand-in's own

func (s *Twitch) sortedLocked() []*TwitchChannel {
	channels := make([]*TwitchChannel, 0, len(s.channels))
	for _, channel := range s.channels {
		channels = append(channels, channel)
	}
	sort.Slice(channels, func(i, j int) bool { return channels[i].Login < channels[j].Login })

	return channels
}

func (s *Twitch) steer(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()

	query := r.URL.Query()

	if r.Method == http.MethodPost {
		if query.Has("api") {
			status, err := strconv.Atoi(query.Get("api"))
			if err != nil || status < 200 || status > 599 {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "api is the status Helix answers with: 200 to work, or 429, 500, 503"})
				return
			}
			s.api = status
		}

		if query.Has("login") {
			channel := s.channelFor(query.Get("login"))
			if channel == nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "login is a Twitch login: lower-case letters, digits and underscores, at most 25"})
				return
			}

			if query.Has("game") {
				channel.Game = query.Get("game")
			}
			if query.Has("title") {
				channel.Title = query.Get("title")
			}
			if query.Has("name") {
				channel.Name = query.Get("name")
			}
			if query.Has("viewers") {
				viewers, err := strconv.Atoi(query.Get("viewers"))
				if err != nil || viewers < 0 {
					writeJSON(w, http.StatusBadRequest, map[string]string{"error": "viewers is a count"})
					return
				}
				channel.Viewers = viewers
			}
			if query.Has("live") {
				live := query.Get("live") == "true"
				if live && !channel.Live {
					channel.Started = s.Now()
					if channel.Title == "" {
						channel.Title = "Live on the stand-in Twitch"
					}
				}
				channel.Live = live
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{"api": s.api, "calls": s.calls, "channels": s.sortedLocked()})
}
