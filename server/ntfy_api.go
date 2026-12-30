package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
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
	ntfyPerhapsText = "The notice may have arrived all the same."
	ntfyEmptyText   = "Write a title or a message."
	ntfyLongText    = "The title or the message is too long for ntfy. A message may have 4,000 bytes: fewer characters with accents or emoji in it."
	ntfyAllLongText = "With its buttons, addresses and special characters the notice is too long for ntfy. It takes 8,000 bytes in all."
	ntfyTagsText    = "Tags are 10 at most, separated by commas, and 500 characters together."
	ntfyClickText   = "What opens on a tap has to be a whole address, such as https://example.com."
	ntfyPictureText = "A picture or file has to be at an https:// or http:// address."
	ntfyNameText    = "A file's name has 200 characters at most, and needs the file's address."
	ntfyWhenText    = "ntfy sends a notice later only from 10 seconds to 3 days ahead."
	ntfyLaterText   = "ntfy sends a notice with a time of its own neither by email nor by phone call, and always keeps it. Leave out the time or the rest."
	ntfyEmailText   = "That is not an email address."
	ntfyCallText    = "A phone number has to begin with + and the country's code."
	ntfyButtonsText = "A notice can have three buttons."
	ntfyLabelText   = "A button needs a label, of 100 characters at most."
	ntfyOpensText   = "A button that opens something needs a whole address, such as https://example.com."
	ntfyAsksText    = "A button that sends a request needs an https:// or http:// address, without a user name in it."
	ntfyCopiesText  = "A button that copies needs the text it copies, of 1,000 bytes at most."
	ntfyBodyText    = "The body of a button's request may have 1,000 bytes."
	ntfyHeadersText = "The headers of a button's request are 10 at most. A name has letters, digits, dashes and underscores, and a value is one line of 1,000 bytes at most."

	ntfyElsewhereText = "That notice went to another ntfy server than the one entered now, and only that one can take it back."
)

// ntfyStatus is how it stands.
type ntfyStatus struct {
	On bool `json:"on"`

	// Problem is what keeps any notice from going out, for an admin to put
	// right, and Host the server they go to. AdminsProblem and AnnounceProblem
	// are what keeps only the notices for one topic from it.
	Problem         string `json:"problem,omitempty"`
	AdminsProblem   string `json:"adminsProblem,omitempty"`
	AnnounceProblem string `json:"announceProblem,omitempty"`
	Host            string `json:"host,omitempty"`

	// Plain is whether the token travels unencrypted to another machine.
	Plain bool `json:"plain,omitempty"`

	// SignIn is how: "file", "token", "password" or "none".
	SignIn string `json:"signIn"`

	Topic         string `json:"topic"`
	AnnounceTopic string `json:"announceTopic"`

	SentAt int64 `json:"sentAt,omitempty"`

	// Trouble is why nothing that waits gets through, and the two after it why
	// what waits for one topic does not.
	Trouble         *ntfyTrouble `json:"trouble,omitempty"`
	AdminsTrouble   *ntfyTrouble `json:"adminsTrouble,omitempty"`
	AnnounceTrouble *ntfyTrouble `json:"announceTrouble,omitempty"`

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
	// ID is the draft's own. When the answer to it was lost and it is sent
	// again, it takes its own place and does not come twice.
	ID string `json:"id"`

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

// ntfySent is what came of a test in one topic, or without one why there is
// none.
type ntfySent struct {
	Topic string `json:"topic,omitempty"`
	Error string `json:"error,omitempty"`
}

// ntfyTested is what came of a test: by topic, and in words, what ntfy took
// and what it did not. A client that draws the settings form shows the words
// as they are.
type ntfyTested struct {
	Results []ntfySent `json:"results"`
	Done    string     `json:"done,omitempty"`
	Failed  string     `json:"failed,omitempty"`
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
	cfg := p.getConfiguration()
	if !cfg.EnableNtfy {
		writeError(w, http.StatusConflict, errNtfyOff.Error())
		return ntfyWay{}, false
	}

	return p.ntfyMayTry(w, cfg, userID)
}

// ntfyMayTry is the same by the settings in cfg, whether ntfy is on or not.
func (p *Plugin) ntfyMayTry(w http.ResponseWriter, cfg *configuration, userID string) (ntfyWay, bool) {
	way, err := cfg.ntfyWayNow()
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return ntfyWay{}, false
	}
	r := p.ntfys()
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
		On: cfg.EnableNtfy, Topic: cfg.NtfyTopic, AnnounceTopic: cfg.NtfyAnnounceTopic,
		Waiting: []ntfyWaiting{}, Log: []ntfyShown{}, Now: p.ntfys().now().UnixMilli(),
	}
	_, status.SignIn, _ = cfg.ntfySignIn(ntfy.StandardTokenFile)
	if server, err := ntfy.ParseServer(cfg.NtfyServer); err == nil {
		status.Host = server.Host()
		_, status.Plain = plainHTTPElsewhere(server.URL())
	}
	if status.On {
		_, way := cfg.ntfyWayNow()
		_, admins := cfg.ntfyTopicOf(ntfyKindTest)
		_, announce := cfg.ntfyTopicOf(ntfyKindAnnouncement)
		switch {
		case way != nil:
			status.Problem = way.Error()
		case admins != nil && announce != nil:
			status.Problem = admins.Error()
		case admins != nil:
			status.AdminsProblem = admins.Error()
		case announce != nil:
			status.AnnounceProblem = announce.Error()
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
	status.SentAt, status.Trouble = state.SentAt, box.Trouble
	status.AdminsTrouble, status.AnnounceTrouble = box.Topics[ntfyForAdmins], box.Topics[ntfyForEveryone]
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

// ntfyWith is the settings with changes made to them that nobody has saved:
// an object with settings by their key, as PUT /admin/settings/form takes
// them, of which only where and how notices go counts.
func (c *configuration) ntfyWith(changes json.RawMessage) (*configuration, error) {
	next := *c
	way := struct {
		EnableNtfy        *bool
		NtfyServer        *string
		NtfyTopic         *string
		NtfyAnnounceTopic *string
		NtfyToken         *string
		NtfyUsername      *string
		NtfyTokenFile     *string
	}{&next.EnableNtfy, &next.NtfyServer, &next.NtfyTopic, &next.NtfyAnnounceTopic, &next.NtfyToken, &next.NtfyUsername, &next.NtfyTokenFile}
	if len(changes) > 0 {
		if err := json.Unmarshal(changes, &way); err != nil {
			return nil, err
		}
	}
	if next.NtfyToken == redactedSetting {
		// What a saved one looks like to a browser.
		next.NtfyToken = c.NtfyToken
	}
	next.normalizeNtfy()

	return &next, nil
}

// handleNtfyTest answers POST /api/v1/admin/ntfy/test: a notice to each topic,
// so that the admin sees on their phone that they arrive. It goes the way the
// settings say with the request's changes made to them, so that they can be
// tried before they are saved, and before ntfy is switched on.
func (p *Plugin) handleNtfyTest(w http.ResponseWriter, r *http.Request, userID string) {
	if !p.ntfyAdmin(w, r, userID, http.MethodPost) {
		return
	}
	var request struct {
		Changes json.RawMessage `json:"changes"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, ntfyMaxRequest)).Decode(&request); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, ntfyBadRequest)
		return
	}
	saved := p.getConfiguration()
	cfg, err := saved.ntfyWith(request.Changes)
	if err != nil {
		writeError(w, http.StatusBadRequest, ntfyBadRequest)
		return
	}
	way, ok := p.ntfyMayTry(w, cfg, userID)
	if !ok {
		return
	}

	// Whose settings these were is in the log: a saved token may just have gone
	// to an address that is in no settings.
	asSaved := sameNtfyWay(saved, cfg)
	p.API.LogInfo("A system admin sends a test to ntfy", "user_id", userID, "host", way.server.Host(), "as_saved", asSaved)
	if host, plain := plainHTTPElsewhere(cfg.NtfyServer); plain && (!saved.EnableNtfy || saved.NtfyServer != cfg.NtfyServer) {
		// Nothing has said so of this address yet.
		p.API.LogWarn(ntfyPlainWarning, "host", host)
	}

	tests := []ntfyTest{}
	for _, kind := range []string{ntfyKindTest, ntfyKindAnnouncement} {
		if kind == ntfyKindAnnouncement && (cfg.ntfyFor(kind) == ntfyForAdmins || cfg.NtfyAnnounceTopic == cfg.NtfyTopic) {
			break
		}
		topic, err := cfg.ntfyTopicOf(kind)
		if err != nil {
			tests = append(tests, ntfyTest{outcome: ntfy.Outcome{Result: ntfy.Never, Words: err.Error()}})
			continue
		}
		item := p.ntfyItemOf(ntfyNotice{
			Kind: ntfyKindTest, Title: "a test", Tags: []string{"wave"},
			Message: "Notices from **" + p.brandName() + "** arrive in this topic.",
		})
		tests = append(tests, ntfyTest{message: ntfy.Message{
			Topic: topic, Title: item.Title, Message: item.Message, Markdown: true, Tags: item.Tags, Click: item.Click, SequenceID: item.ID,
		}})
	}
	// Both at once: a server that does not answer takes the client's whole time
	// for each, and the admin's own client does not wait for two of them.
	var sending sync.WaitGroup
	for i := range tests {
		if test := &tests[i]; test.message.Topic != "" {
			sending.Go(func() { test.outcome = p.ntfys().client.Publish(r.Context(), way.server, way.auth, test.message) })
		}
	}
	sending.Wait()

	tested, account := ntfyTested{Results: []ntfySent{}}, false
	for _, test := range tests {
		result := ntfySent{Topic: test.message.Topic}
		if test.outcome.Result == ntfy.Done {
			p.ntfySentNow(way, test.message, ntfyLine{Kind: ntfyKindTest, By: userID}, test.outcome, asSaved && cfg.EnableNtfy)
		} else {
			result.Error = ntfyFailedWords(test.outcome)
			account = account || test.outcome.Account
		}
		tested.Results = append(tested.Results, result)
	}
	tested.inWords(saved, cfg)
	if entered := cfg.NtfyToken != ""; way.file != "" && (account || entered) {
		// One that is entered beside the file was not tried, which matters as much
		// when the test went well.
		from := " The access token came from the file " + way.file
		if entered {
			from += ", and the one entered was not used"
		}
		if account {
			tested.Failed += from + "."
		} else if tested.Done != "" {
			tested.Done += from + "."
		}
	}
	if tested.Done != "" && cfg.EnableNtfy && asSaved {
		p.ntfyTryNow(true)
	}
	writeJSON(w, http.StatusOK, tested)
}

// ntfyTest is a test to one topic, and what came of it. One without a topic
// could not be sent.
type ntfyTest struct {
	message ntfy.Message
	outcome ntfy.Outcome
}

// inWords fills in the words for a test with cfg, while saved is in force.
func (t *ntfyTested) inWords(saved, cfg *configuration) {
	var taken, reasons []string
	// Two topics that failed for the same reason say it once.
	refused := map[string][]string{}
	for _, result := range t.Results {
		if result.Error == "" {
			taken = append(taken, result.Topic)
			continue
		}
		if !slices.Contains(reasons, result.Error) {
			reasons = append(reasons, result.Error)
		}
		if result.Topic != "" {
			refused[result.Error] = append(refused[result.Error], result.Topic)
		}
	}
	for i, reason := range reasons {
		if topics := refused[reason]; len(topics) > 0 {
			reasons[i] = strings.Join(topics, " and ") + ": " + reason
		}
		if !strings.HasSuffix(reason, ".") && !strings.HasSuffix(reason, "…") {
			// ntfy's own words, and another sentence may follow.
			reasons[i] += "."
		}
	}

	t.Failed = strings.Join(reasons, " ")
	if len(taken) == 0 {
		return
	}
	those := "that topic"
	if len(taken) > 1 {
		those = "those topics"
	}
	t.Done = "ntfy has taken the test for " + strings.Join(taken, " and ") + ". It should be on your phone now, if the ntfy app there follows " + those + "."
	switch {
	case !cfg.EnableNtfy && !saved.EnableNtfy:
		t.Done += " Nothing else goes out until Send notices to ntfy is on and saved."
	case len(reasons) == 0 && cfg.EnableNtfy && !sameNtfyWay(saved, cfg):
		t.Done += " Save to have notices go out this way."
	}
	if host, plain := plainHTTPElsewhere(cfg.NtfyServer); plain {
		t.Done += " The address is http://, so the access token and the notices travel unencrypted to " + host + "."
	}
}

// ntfyNow sends a notice there and then, for an admin who waits for the
// answer.
func (p *Plugin) ntfyNow(ctx context.Context, way ntfyWay, message ntfy.Message, line ntfyLine) ntfy.Outcome {
	outcome := p.ntfys().client.Publish(ctx, way.server, way.auth, message)
	if outcome.Result == ntfy.Done {
		p.ntfySentNow(way, message, line, outcome, true)
	}

	return outcome
}

// ntfySentNow lists a notice that ntfy has just taken.
func (p *Plugin) ntfySentNow(way ntfyWay, message ntfy.Message, line ntfyLine, outcome ntfy.Outcome, asSaved bool) {
	line.ID, line.Server, line.Topic, line.Title, line.Priority = message.SequenceID, way.server.Host(), message.Topic, message.Title, message.Priority
	if line.Title == "" {
		line.Title = ntfy.PlainLine(message.Message)
	}
	p.ntfyNote(line, outcome, asSaved)
}

// ntfyFailedWords is why something an admin asked for did not go through, and
// that it may have all the same, when ntfy's answer never came.
func ntfyFailedWords(outcome ntfy.Outcome) string {
	if outcome.Perhaps {
		return outcome.Words + " " + ntfyPerhapsText
	}

	return outcome.Words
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
		writeError(w, http.StatusConflict, ntfyFailedWords(outcome))
		return
	}
	// ntfy takes notices, so whatever else waits is tried too.
	p.ntfyTryNow(true)
	// Without the topic: on some servers its name is all that keeps others out.
	p.API.LogInfo("A system admin sent a notice to ntfy", "user_id", userID, "id", message.SequenceID)
	writeJSON(w, http.StatusOK, map[string]any{"id": message.SequenceID})
}

// handleNtfyRetract answers POST /api/v1/admin/ntfy/retract: a notice of the
// list goes from the phones, or does not go out at its time.
func (p *Plugin) handleNtfyRetract(w http.ResponseWriter, r *http.Request, userID string) {
	if !p.ntfyAdmin(w, r, userID, http.MethodPost) {
		return
	}
	var request struct {
		ID    string `json:"id"`
		Topic string `json:"topic"`
	}
	if !readNtfyJSON(w, r, &request) {
		return
	}
	state, err := readNtfyDoc[ntfyState](p, kvNtfyState)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, ntfyStoreText)
		return
	}
	way, ok := p.ntfyMaySend(w, userID)
	if !ok {
		return
	}

	// An ID may be there more than once: an announcement keeps its own when it
	// is sent again, and by then to another topic or server.
	var sent ntfyLine
	for _, line := range state.Log {
		if line.ID == "" || line.ID != request.ID || line.Error != "" || (request.Topic != "" && line.Topic != request.Topic) {
			continue
		}
		here := line.Server == way.server.Host() && line.Back == 0
		if here || sent.ID == "" {
			sent = line
		}
		if here {
			break
		}
	}
	if sent.Topic == "" {
		writeError(w, http.StatusNotFound, ntfyGoneText)
		return
	}
	if sent.Server != way.server.Host() {
		// The present one would say yes, and the notice would stay.
		writeError(w, http.StatusConflict, ntfyElsewhereText)
		return
	}

	outcome := p.ntfys().client.Retract(r.Context(), way.server, way.auth, sent.Topic, sent.ID)
	if outcome.Result != ntfy.Done {
		writeError(w, http.StatusConflict, outcome.Words)
		return
	}
	now := p.ntfys().now().UnixMilli()
	p.changeNtfyState(func(state *ntfyState) bool {
		changed := false
		for i := range state.Log {
			line := &state.Log[i]
			if line.ID == sent.ID && line.Server == sent.Server && line.Topic == sent.Topic && line.Error == "" && line.Back == 0 {
				line.Back, changed = now, true
			}
		}

		return changed
	})
	p.API.LogInfo("A system admin took back a notice to ntfy", "user_id", userID, "id", sent.ID)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---------------------------------------------------------------- what an admin writes

var (
	ntfyPhoneRE  = regexp.MustCompile(`^\+[0-9]{5,15}$`)
	ntfyHeaderRE = regexp.MustCompile(`^[-_A-Za-z0-9]{1,100}$`)

	// ntfySchemeRE is the scheme of an address an app opens.
	ntfySchemeRE = regexp.MustCompile(`^[a-z][a-z0-9+.-]{1,30}$`)
)

// message is the notice as ntfy takes it, or what is wrong with it.
func (n ntfyWritten) message(now time.Time) (ntfy.Message, error) {
	message := ntfy.Message{
		Topic: n.Topic, Title: ntfy.PlainLine(n.Title), Message: strings.TrimSpace(n.Message), Markdown: true, Priority: n.Priority,
		Click: strings.TrimSpace(n.Click), Icon: strings.TrimSpace(n.Icon), Attach: strings.TrimSpace(n.Attach), Filename: ntfy.PlainLine(n.Filename),
		Email: strings.TrimSpace(n.Email), Call: strings.TrimSpace(n.Call),
		NotKept: n.NotKept, NoFirebase: n.NoFirebase, SequenceID: n.ID,
	}
	if len(message.SequenceID) != len(model.NewId()) || !ntfy.ValidTopic(message.SequenceID) {
		message.SequenceID = model.NewId()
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
		if message.Email != "" || message.Call != "" || message.NotKept {
			return message, ntfy.Problem(ntfyLaterText)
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
		return message, ntfy.Problem(ntfyButtonsText)
	}
	for _, action := range n.Actions {
		action, problem := ntfyButton(action)
		if problem != "" {
			return message, problem
		}
		message.Actions = append(message.Actions, action)
	}

	switch {
	case message.Fits():
		return message, nil
	case len(message.Title) > ntfy.MaxTitle || len(message.Message) > ntfy.MaxMessage:
		return message, ntfy.Problem(ntfyLongText)
	default:
		return message, ntfy.Problem(ntfyAllLongText)
	}
}

// ntfyButton is a button with only what its kind has, and what is wrong with
// it.
func ntfyButton(from ntfy.Action) (ntfy.Action, ntfy.Problem) {
	button := ntfy.Action{Action: from.Action, Label: ntfy.PlainLine(from.Label), Clear: from.Clear}
	if button.Label == "" || utf8.RuneCountInString(button.Label) > ntfyMaxLabel {
		return button, ntfyLabelText
	}

	switch from.Action {
	case "view":
		if button.URL = strings.TrimSpace(from.URL); !ntfyOpens(button.URL) {
			return button, ntfyOpensText
		}
	case "copy":
		if button.Value = from.Value; button.Value == "" || len(button.Value) > ntfyMaxValue {
			return button, ntfyCopiesText
		}
	case "http":
		button.URL, button.Method, button.Body, button.Headers = strings.TrimSpace(from.URL), from.Method, from.Body, from.Headers
		switch button.Method {
		case "", http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		default:
			return button, ntfyBadRequest
		}
		if !ntfyWebAddress(button.URL) {
			return button, ntfyAsksText
		}
		if len(button.Body) > ntfyMaxValue {
			return button, ntfyBodyText
		}
		if len(button.Headers) > ntfyMaxHeaders {
			return button, ntfyHeadersText
		}
		for name, value := range button.Headers {
			if !ntfyHeaderRE.MatchString(name) || len(value) > ntfyMaxValue || strings.ContainsFunc(value, unicode.IsControl) {
				return button, ntfyHeadersText
			}
		}
	default:
		return button, ntfyBadRequest
	}

	return button, ""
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
