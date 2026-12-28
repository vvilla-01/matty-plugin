package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mattermost/mattermost/server/public/model"

	"github.com/vvilla-01/matty-plugin/server/ntfy"
)

// ntfy's card in the System Console: how it stands, a test, a notice an admin
// writes, and taking one back. For system admins only.

const (
	ntfyMaxRequest = 32 << 10
	ntfyMaxTags    = 10
	ntfyMaxAddress = 2000
	ntfyMaxLabel   = 100
	ntfyMaxValue   = 1000
	ntfyMaxHeaders = 10

	// ntfy takes a time from ten seconds to three days ahead.
	ntfySoonest = 10 * time.Second
	ntfyLatest  = 3 * 24 * time.Hour

	ntfyAdminText   = "Only a system admin can see and send notices to ntfy."
	ntfyBadRequest  = "That request could not be read."
	ntfyTooMany     = "That was a lot of notices. Wait a moment."
	ntfyStoreText   = "This server could not read how notices to ntfy stand just now. Try again in a moment."
	ntfyGoneText    = "That notice is not in the list any more, so it cannot be taken back from here."
	ntfyEmptyText   = "Write a title or a message."
	ntfyLongText    = "The title or the message is too long for ntfy. A message may have 4,000 bytes: fewer characters with accents or emoji in it."
	ntfyTagsText    = "Tags are 10 at most, separated by commas, and 500 characters together."
	ntfyClickText   = "What opens on a tap has to be a whole address, such as https://example.com."
	ntfyPictureText = "A picture or file has to be at an https:// or http:// address."
	ntfyNameText    = "A file's name has 200 characters at most, and needs the file's address."
	ntfyWhenText    = "ntfy sends a notice later only from 10 seconds to 3 days ahead."
	ntfyEmailText   = "That is not an email address."
	ntfyCallText    = "A phone number has to begin with + and the country's code."
	ntfyButtonText  = "A button needs a label, and an address or the text it copies. There can be three."
)

// ntfyStatus is how it stands.
type ntfyStatus struct {
	On bool `json:"on"`

	// Problem is what keeps any notice from going out, for an admin to put
	// right, and Host the server they go to.
	Problem string `json:"problem,omitempty"`
	Host    string `json:"host,omitempty"`

	// Plain is whether the token travels unencrypted to another machine.
	Plain bool `json:"plain,omitempty"`

	// SignIn is how: "file", "token", "password" or "none".
	SignIn string `json:"signIn"`

	Topic         string `json:"topic"`
	AnnounceTopic string `json:"announceTopic"`

	SentAt  int64         `json:"sentAt,omitempty"`
	Trouble *ntfyTrouble  `json:"trouble,omitempty"`
	Waiting []ntfyWaiting `json:"waiting"`
	Log     []ntfyShown   `json:"log"`

	Now int64 `json:"now"`
}

// ntfyWaiting is a notice that has not gone out yet.
type ntfyWaiting struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Title string `json:"title"`
	At    int64  `json:"at"`
}

// ntfyShown is a notice that is done with, and the username of who wrote it.
type ntfyShown struct {
	ntfyLine
	ByName string `json:"byName,omitempty"`
}

// ntfyWritten is a notice as an admin writes it.
type ntfyWritten struct {
	// Topic is where it goes; "" is the topic for the admins' notices.
	Topic    string `json:"topic"`
	Title    string `json:"title"`
	Message  string `json:"message"`
	Priority int    `json:"priority"`

	Tags     []string `json:"tags"`
	Click    string   `json:"click"`
	Icon     string   `json:"icon"`
	Attach   string   `json:"attach"`
	Filename string   `json:"filename"`

	Actions []ntfy.Action `json:"actions"`

	// At is when it goes out (ms); 0 is now.
	At int64 `json:"at"`

	Email string `json:"email"`
	Call  string `json:"call"`

	NotKept    bool `json:"notKept"`
	NoFirebase bool `json:"noFirebase"`
}

// ntfySent is what came of a test in one topic.
type ntfySent struct {
	Topic string `json:"topic"`
	Error string `json:"error,omitempty"`
}

// ntfyAdmin is whether the request may go on: from a system admin, by the
// right method. It answers the ones that may not.
func (p *Plugin) ntfyAdmin(w http.ResponseWriter, r *http.Request, userID, method string) bool {
	if !p.isSystemAdmin(userID) {
		writeError(w, http.StatusForbidden, ntfyAdminText)
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != method {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed.")
		return false
	}

	return true
}

// ntfyMaySend is whether this admin may have something sent now: a way to
// send it, with the token as it is now, and not too often.
func (p *Plugin) ntfyMaySend(w http.ResponseWriter, userID string) (ntfyWay, bool) {
	cfg, r := p.getConfiguration(), p.ntfys()
	if !cfg.EnableNtfy {
		writeError(w, http.StatusConflict, errNtfyOff.Error())
		return ntfyWay{}, false
	}
	way, err := cfg.ntfyWayNow()
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return ntfyWay{}, false
	}
	if now := r.now(); !r.limiter.allowAt(userID, now) {
		writeTooMany(w, ntfyTooMany, r.limiter, userID, now)
		return ntfyWay{}, false
	}

	return way, true
}

func readNtfyJSON(w http.ResponseWriter, r *http.Request, into any) bool {
	if json.NewDecoder(io.LimitReader(r.Body, ntfyMaxRequest)).Decode(into) != nil {
		writeError(w, http.StatusBadRequest, ntfyBadRequest)
		return false
	}

	return true
}

// handleNtfy answers GET /api/v1/admin/ntfy.
func (p *Plugin) handleNtfy(w http.ResponseWriter, r *http.Request, userID string) {
	if !p.ntfyAdmin(w, r, userID, http.MethodGet) {
		return
	}

	status, err := p.ntfyStatusNow()
	if err != nil {
		p.API.LogWarn("Could not read how notices to ntfy stand", "error", err.Error())
		writeError(w, http.StatusServiceUnavailable, ntfyStoreText)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (p *Plugin) ntfyStatusNow() (ntfyStatus, error) {
	cfg := p.getConfiguration()
	status := ntfyStatus{
		On: cfg.EnableNtfy, SignIn: "none", Topic: cfg.NtfyTopic, AnnounceTopic: cfg.NtfyAnnounceTopic,
		Waiting: []ntfyWaiting{}, Log: []ntfyShown{}, Now: p.ntfys().now().UnixMilli(),
	}
	switch {
	case cfg.NtfyTokenFile != "":
		status.SignIn = "file"
	case cfg.NtfyUsername != "":
		status.SignIn = "password"
	case cfg.NtfyToken != "":
		status.SignIn = "token"
	}
	if server, err := ntfy.ParseServer(cfg.NtfyServer); err == nil {
		status.Host = server.Host()
		_, status.Plain = plainHTTPElsewhere(server.URL())
	}
	if status.On {
		_, err := cfg.ntfyWayNow()
		if err == nil {
			_, err = cfg.ntfyTopicOf(ntfyKindTest)
		}
		if err == nil {
			_, err = cfg.ntfyTopicOf(ntfyKindAnnouncement)
		}
		if err != nil {
			status.Problem = err.Error()
		}
	}

	state, err := readNtfyDoc[ntfyState](p, kvNtfyState)
	if err != nil {
		return status, err
	}
	box, err := readNtfyDoc[ntfyOutbox](p, kvNtfyOutbox)
	if err != nil {
		return status, err
	}
	status.SentAt, status.Trouble = state.SentAt, state.Trouble
	for _, item := range box.Items {
		status.Waiting = append(status.Waiting, ntfyWaiting{ID: item.ID, Kind: item.Kind, Title: item.Title, At: item.At})
	}
	names := map[string]string{}
	for _, line := range state.Log {
		if _, asked := names[line.By]; line.By != "" && !asked {
			names[line.By] = ""
			if user, appErr := p.API.GetUser(line.By); appErr == nil && user != nil {
				names[line.By] = user.Username
			}
		}
		status.Log = append(status.Log, ntfyShown{ntfyLine: line, ByName: names[line.By]})
	}

	return status, nil
}

// handleNtfyTest answers POST /api/v1/admin/ntfy/test: a notice to each topic,
// so that the admin sees on their phone that they arrive.
func (p *Plugin) handleNtfyTest(w http.ResponseWriter, r *http.Request, userID string) {
	if !p.ntfyAdmin(w, r, userID, http.MethodPost) {
		return
	}
	way, ok := p.ntfyMaySend(w, userID)
	if !ok {
		return
	}

	cfg := p.getConfiguration()
	results := []ntfySent{}
	for _, kind := range []string{ntfyKindTest, ntfyKindAnnouncement} {
		topic, err := cfg.ntfyTopicOf(kind)
		if err != nil {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		if len(results) > 0 && results[0].Topic == topic {
			break
		}
		item := p.ntfyItemOf(ntfyNotice{
			Kind: ntfyKindTest, Title: "a test", Tags: []string{"wave"},
			Message: "Notices from **" + p.brandName() + "** arrive in this topic.",
		})
		outcome := p.ntfyNow(r.Context(), way, ntfy.Message{
			Topic: topic, Title: item.Title, Message: item.Message, Markdown: true, Tags: item.Tags, Click: item.Click, SequenceID: item.ID,
		}, ntfyLine{Kind: ntfyKindTest, By: userID})
		result := ntfySent{Topic: topic}
		if outcome.Result != ntfy.Done {
			result.Error = outcome.Words
		}
		results = append(results, result)
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

// ntfyNow sends a notice there and then, for an admin who waits for the
// answer. Once ntfy has taken it, whatever else waits is tried too.
func (p *Plugin) ntfyNow(ctx context.Context, way ntfyWay, message ntfy.Message, line ntfyLine) ntfy.Outcome {
	outcome := p.ntfys().client.Publish(ctx, way.server, way.auth, message)
	if outcome.Result != ntfy.Done {
		return outcome
	}

	line.ID, line.Topic, line.Title, line.Priority = message.SequenceID, message.Topic, message.Title, message.Priority
	if line.Title == "" {
		line.Title = ntfy.PlainLine(message.Message)
	}
	p.ntfyNote(line, outcome)
	p.ntfyTryNow()

	return outcome
}

// handleNtfySend answers POST /api/v1/admin/ntfy/send.
func (p *Plugin) handleNtfySend(w http.ResponseWriter, r *http.Request, userID string) {
	if !p.ntfyAdmin(w, r, userID, http.MethodPost) {
		return
	}
	var written ntfyWritten
	if !readNtfyJSON(w, r, &written) {
		return
	}
	if written.Topic = strings.TrimSpace(written.Topic); written.Topic == "" {
		written.Topic = p.getConfiguration().NtfyTopic
	}
	message, err := written.message(p.ntfys().now())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	way, ok := p.ntfyMaySend(w, userID)
	if !ok {
		return
	}

	outcome := p.ntfyNow(r.Context(), way, message, ntfyLine{Kind: ntfyKindAdmin, By: userID, Due: written.At})
	if outcome.Result != ntfy.Done {
		// Not a 502, which some proxies replace with a page of their own.
		writeError(w, http.StatusConflict, outcome.Words)
		return
	}
	p.API.LogInfo("A system admin sent a notice to ntfy", "user_id", userID, "topic", message.Topic, "id", message.SequenceID)
	writeJSON(w, http.StatusOK, map[string]any{"id": message.SequenceID})
}

// handleNtfyRetract answers POST /api/v1/admin/ntfy/retract: a notice of the
// list goes from the phones, or does not go out at its time.
func (p *Plugin) handleNtfyRetract(w http.ResponseWriter, r *http.Request, userID string) {
	if !p.ntfyAdmin(w, r, userID, http.MethodPost) {
		return
	}
	var request struct {
		ID string `json:"id"`
	}
	if !readNtfyJSON(w, r, &request) {
		return
	}
	state, err := readNtfyDoc[ntfyState](p, kvNtfyState)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, ntfyStoreText)
		return
	}
	topic := ""
	for _, line := range state.Log {
		if line.ID == request.ID && line.ID != "" && line.Error == "" {
			topic = line.Topic
			break
		}
	}
	if topic == "" {
		writeError(w, http.StatusNotFound, ntfyGoneText)
		return
	}
	way, ok := p.ntfyMaySend(w, userID)
	if !ok {
		return
	}

	outcome := p.ntfys().client.Retract(r.Context(), way.server, way.auth, topic, request.ID)
	if outcome.Result != ntfy.Done {
		writeError(w, http.StatusConflict, outcome.Words)
		return
	}
	now := p.ntfys().now().UnixMilli()
	p.changeNtfyState(func(state *ntfyState) bool {
		changed := false
		for i := range state.Log {
			if state.Log[i].ID == request.ID && state.Log[i].Error == "" {
				state.Log[i].Back, changed = now, true
			}
		}

		return changed
	})
	p.API.LogInfo("A system admin took back a notice to ntfy", "user_id", userID, "topic", topic, "id", request.ID)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---------------------------------------------------------------- what an admin writes

var (
	ntfyPhoneRE  = regexp.MustCompile(`^\+[0-9]{5,15}$`)
	ntfyHeaderRE = regexp.MustCompile(`^[-A-Za-z0-9]{1,100}$`)

	// ntfySchemeRE is the scheme of an address an app opens.
	ntfySchemeRE = regexp.MustCompile(`^[a-z][a-z0-9+.-]{1,30}$`)
)

// message is the notice as ntfy takes it, or what is wrong with it.
func (n ntfyWritten) message(now time.Time) (ntfy.Message, error) {
	message := ntfy.Message{
		Topic: n.Topic, Title: ntfy.PlainLine(n.Title), Message: strings.TrimSpace(n.Message), Markdown: true, Priority: n.Priority,
		Click: strings.TrimSpace(n.Click), Icon: strings.TrimSpace(n.Icon), Attach: strings.TrimSpace(n.Attach), Filename: ntfy.PlainLine(n.Filename),
		Email: strings.TrimSpace(n.Email), Call: strings.TrimSpace(n.Call),
		NotKept: n.NotKept, NoFirebase: n.NoFirebase, SequenceID: model.NewId(),
	}

	switch {
	case message.Topic == "":
		return message, errNtfyNoTopic
	case !ntfy.ValidTopic(message.Topic):
		return message, errNtfyTopicShape
	case message.Title == "" && message.Message == "":
		return message, ntfy.Problem(ntfyEmptyText)
	case n.Priority < 0 || n.Priority > 5 || !utf8.ValidString(n.Title+n.Message):
		return message, ntfy.Problem(ntfyBadRequest)
	case message.Click != "" && !ntfyOpens(message.Click):
		return message, ntfy.Problem(ntfyClickText)
	case (message.Icon != "" && !ntfyWebAddress(message.Icon)) || (message.Attach != "" && !ntfyWebAddress(message.Attach)):
		return message, ntfy.Problem(ntfyPictureText)
	case message.Filename != "" && (message.Attach == "" || len(message.Filename) > 200):
		return message, ntfy.Problem(ntfyNameText)
	case message.Call != "" && !ntfyPhoneRE.MatchString(message.Call):
		return message, ntfy.Problem(ntfyCallText)
	}
	if message.Email != "" {
		if address, err := mail.ParseAddress(message.Email); err != nil || address.Address != message.Email {
			return message, ntfy.Problem(ntfyEmailText)
		}
	}
	if n.At != 0 {
		at := time.UnixMilli(n.At)
		if at.Before(now.Add(ntfySoonest)) || at.After(now.Add(ntfyLatest)) {
			return message, ntfy.Problem(ntfyWhenText)
		}
		message.Delay = strconv.FormatInt(at.Unix(), 10)
	}

	all := 0
	for _, tag := range n.Tags {
		if tag = ntfy.PlainLine(tag); tag == "" {
			continue
		}
		all += len(tag)
		message.Tags = append(message.Tags, tag)
		if strings.Contains(tag, ",") {
			return message, ntfy.Problem(ntfyTagsText)
		}
	}
	if len(message.Tags) > ntfyMaxTags || all > ntfy.MaxTags {
		return message, ntfy.Problem(ntfyTagsText)
	}

	if len(n.Actions) > ntfy.MaxActions {
		return message, ntfy.Problem(ntfyButtonText)
	}
	for _, action := range n.Actions {
		action, ok := ntfyButton(action)
		if !ok {
			return message, ntfy.Problem(ntfyButtonText)
		}
		message.Actions = append(message.Actions, action)
	}

	if !message.Fits() {
		return message, ntfy.Problem(ntfyLongText)
	}

	return message, nil
}

// ntfyButton is a button with only what its kind has, and whether it is one.
func ntfyButton(from ntfy.Action) (ntfy.Action, bool) {
	button := ntfy.Action{Action: from.Action, Label: ntfy.PlainLine(from.Label), Clear: from.Clear}
	if button.Label == "" || utf8.RuneCountInString(button.Label) > ntfyMaxLabel {
		return button, false
	}

	switch from.Action {
	case "view":
		button.URL = strings.TrimSpace(from.URL)

		return button, ntfyOpens(button.URL)
	case "copy":
		button.Value = from.Value

		return button, button.Value != "" && len(button.Value) <= ntfyMaxValue
	case "http":
		button.URL, button.Method, button.Body = strings.TrimSpace(from.URL), from.Method, from.Body
		switch button.Method {
		case "", http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		default:
			return button, false
		}
		for name, value := range from.Headers {
			if !ntfyHeaderRE.MatchString(name) || len(value) > ntfyMaxValue || ntfy.PlainLine(value) != value {
				return button, false
			}
		}
		button.Headers = from.Headers

		return button, ntfyWebAddress(button.URL) && len(button.Body) <= ntfyMaxValue && len(button.Headers) <= ntfyMaxHeaders
	default:
		return button, false
	}
}

// ntfyWebAddress is whether text is an address on the web.
func ntfyWebAddress(text string) bool {
	parsed, err := url.Parse(text)

	return err == nil && len(text) <= ntfyMaxAddress && (parsed.Scheme == "https" || parsed.Scheme == "http") && parsed.Hostname() != "" && parsed.User == nil
}

// ntfyOpens is whether text is an address a phone can open: on the web, or an
// app's own (mailto:, geo:, ntfy://). Not one that is a program or a file.
func ntfyOpens(text string) bool {
	scheme, rest, found := strings.Cut(text, ":")
	scheme = strings.ToLower(scheme)
	switch scheme {
	case "http", "https":
		return ntfyWebAddress(text)
	case "javascript", "vbscript", "data", "file", "blob", "about", "content", "intent":
		return false
	}

	return found && ntfySchemeRE.MatchString(scheme) && rest != "" && len(text) <= ntfyMaxAddress && ntfy.PlainLine(text) == text
}
