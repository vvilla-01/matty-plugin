package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mattermost/mattermost/server/public/model"

	"github.com/vvilla-01/matty-plugin/server/ntfy"
)

// Notices to ntfy (docs/ntfy.md), the setting EnableNtfy: off by default, and
// then nothing is asked of any ntfy server and nothing is kept, except for a
// test that an admin sends.
//
// What the plugin has to say to the admins goes to a topic of the ntfy server
// they entered: ntfySend, with a switch for each kind of notice. ntfy_watch.go
// sees the trouble and the updates, the features themselves say the rest, and
// ntfy_api.go is what an admin writes by hand.
//
// A notice is kept in the plugin's store before it is sent and until ntfy has
// taken it. So one that ntfy could not take, or that the plugin's end cut
// short, is tried again for a day, by whichever server of a cluster gets to it
// first. The account is read afresh every time: replacing the token, in its
// file or in the setting, sets everything going again by itself.
//
// Nothing here writes the token, the password or what a notice says to the
// log.

// ntfyNotice is one notice for the server's ntfy topic.
type ntfyNotice struct {
	// Kind is what it is about, and which switch lets it out.
	Kind string

	// Title is plain text; Message is Markdown.
	Title, Message string

	// Priority is ntfy's, 1 (min) to 5 (max); 0 is the kind's own.
	Priority int

	// Tags are ntfy's: the names of emoji, or any other word. None is the
	// kind's own.
	Tags []string

	// Click is what opens when it is tapped; "" is the plugin's settings, at
	// Section, a key of plugin.json, or at the one this kind is about.
	Click, Section string

	// Attach is the address of a picture to show with it.
	Attach string

	// Replaces, when it is set, is a name for what the notice is about: a
	// later one with the same name takes its place on the phone.
	Replaces string
}

// The kinds of notice.
const (
	// ntfyKindCleanup is the report of a night's cleanup of old messages.
	ntfyKindCleanup = "cleanup"

	// ntfyKindUpdates is a new version, of the plugin or Mattermost: out, or
	// running since now.
	ntfyKindUpdates = "updates"

	// ntfyKindInactive is that unused accounts were deactivated.
	ntfyKindInactive = "inactive"

	// ntfyKindTrouble is that something is wrong, or right again.
	ntfyKindTrouble = "trouble"

	// ntfyKindStarts is that the plugin has started.
	ntfyKindStarts = "starts"

	// ntfyKindAnnouncement is an announcement marked to go to ntfy too. It
	// goes to the topic for announcements.
	ntfyKindAnnouncement = "announcement"

	// The two an admin sends from the card, which are never kept to be tried
	// again: the admin is there to see what came of them.
	ntfyKindTest  = "test"
	ntfyKindAdmin = "admin"
)

const (
	kvNtfyOutbox = "ntfy_outbox"
	kvNtfyState  = "ntfy_state"

	// ntfyKept is how long a notice is tried, and ntfyLate how old one is
	// that says when it was written.
	ntfyKept = 24 * time.Hour
	ntfyLate = 10 * time.Minute

	// ntfyMostWaiting is how many wait at most, the oldest going first, and
	// ntfyMostLogged how many the card lists of those that are done with.
	ntfyMostWaiting = 50
	ntfyMostLogged  = 30

	// ntfyEvery is how often a server looks for one that is due, and ntfyHeld
	// how long one is left to the server that is sending it.
	ntfyEvery = time.Minute
	ntfyHeld  = 2 * time.Minute

	// ntfyLongest is above every wait there is, the hour ntfy may ask for the
	// longest. A time further ahead was written by a clock that was wrong.
	ntfyLongest = time.Hour + 5*time.Minute

	// ntfyTellAfter is how long nothing has gone through before the bot tells
	// the system admins.
	ntfyTellAfter = time.Hour

	// A document another server changed meanwhile is read and changed again
	// this many times, after a pause that doubles.
	ntfyStoreTries = 6
	ntfyStorePause = 50 * time.Millisecond

	ntfyConsolePage = "/admin_console/plugins/plugin_" + manifestID

	ntfyPlainWarning = "The ntfy server's address is plain http:// to another machine, so its access token and the notices travel unencrypted to that host. Use https:// for it, or keep the path between the two servers on a network you trust."
	ntfyTroubleTold  = "%s have not gone out for an hour. %s They are tried again for a day. How it stands: System Console > Plugins > Matty > ntfy."
)

// The topics there are, by whose notices go there: the admins' own, and the
// announcements' where they have one.
const (
	ntfyForAdmins   = "admins"
	ntfyForEveryone = "announcements"
)

// ntfyWhose are the notices for each, at the start of a sentence.
var ntfyWhose = map[string]string{
	ntfyForAdmins:   "Notices to the admins' ntfy topic",
	ntfyForEveryone: "Announcements for ntfy",
}

// ntfyWaits is how long nothing is tried after so many failures in a row.
var ntfyWaits = []time.Duration{time.Minute, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute, 15 * time.Minute}

func ntfyWait(failures int) time.Duration {
	return ntfyWaits[max(0, min(failures, len(ntfyWaits))-1)]
}

// ntfyKinds is each kind's switch, and what its notices have unless they say
// otherwise. Priority 0 is ntfy's own, 3; at 2 a phone makes no sound. A tap
// opens the settings page at section, a key of plugin.json, or at its top.
var ntfyKinds = map[string]struct {
	on       func(*configuration) bool
	priority int
	tag      string
	section  string
}{
	ntfyKindCleanup:      {func(c *configuration) bool { return c.NtfyCleanup }, 2, "broom", "history"},
	ntfyKindUpdates:      {func(c *configuration) bool { return c.NtfyUpdates }, 0, "package", "updates"},
	ntfyKindInactive:     {func(c *configuration) bool { return c.NtfyInactive }, 0, "bust_in_silhouette", "inactive"},
	ntfyKindTrouble:      {func(c *configuration) bool { return c.NtfyTrouble }, 4, "warning", ""},
	ntfyKindStarts:       {func(c *configuration) bool { return c.NtfyStarts }, 2, "arrows_counterclockwise", ""},
	ntfyKindAnnouncement: {func(*configuration) bool { return true }, 0, "loudspeaker", ""},
}

// ---------------------------------------------------------------- the settings

// ntfyWay is where notices go and as whom. file is the token file, where the
// token came from one.
type ntfyWay struct {
	server ntfy.Server
	auth   ntfy.Auth
	file   string
}

// ntfyWayNow reads the settings and the token file.
func (c *configuration) ntfyWayNow() (ntfyWay, error) {
	server, err := ntfy.ParseServer(c.NtfyServer)
	if err != nil {
		return ntfyWay{}, err
	}
	auth, how, err := c.ntfySignIn(ntfy.StandardTokenFile)
	if err != nil {
		return ntfyWay{}, err
	}
	way := ntfyWay{server: server, auth: auth}
	if how == "file" {
		way.file = c.NtfyTokenFile
	}

	return way, nil
}

// ntfySignIn is who notices go out as, and how, in the words of ntfyStatus.
//
// With a token file it is the file or nothing: a token left in the setting
// would hide that the file is not read. The standard one is in the setting
// without anybody having put it there, so it alone may be missing.
func (c *configuration) ntfySignIn(standard string) (auth ntfy.Auth, how string, err error) {
	if c.NtfyTokenFile != "" && (c.NtfyTokenFile != standard || ntfy.TokenFileThere(standard)) {
		token, err := ntfy.ReadTokenFile(c.NtfyTokenFile)

		return ntfy.Auth{Secret: token}, "file", err
	}

	auth = ntfy.Auth{User: c.NtfyUsername, Secret: c.NtfyToken}
	switch {
	case auth.User != "":
		return auth, "password", nil
	case auth.Secret != "":
		return auth, "token", nil
	default:
		return auth, "none", nil
	}
}

const (
	errNtfyNoTopic       = ntfy.Problem("Enter a topic.")
	errNtfyTopicShape    = ntfy.Problem("A topic has 1 to 64 letters, digits, dashes and underscores, and nothing else.")
	errNtfyAnnounceShape = ntfy.Problem("The topic for announcements has to have 1 to 64 letters, digits, dashes and underscores, and nothing else.")
	errNtfyOff           = ntfy.Problem("ntfy is off. Switch on Send notices to ntfy and save first.")
)

// ntfyFor is whose topic a kind of notice goes to.
func (c *configuration) ntfyFor(kind string) string {
	if kind == ntfyKindAnnouncement && c.NtfyAnnounceTopic != "" {
		return ntfyForEveryone
	}

	return ntfyForAdmins
}

// ntfyTopicOf is the topic for a kind of notice.
func (c *configuration) ntfyTopicOf(kind string) (string, error) {
	switch {
	case c.ntfyFor(kind) == ntfyForEveryone:
		if !ntfy.ValidTopic(c.NtfyAnnounceTopic) {
			return "", errNtfyAnnounceShape
		}

		return c.NtfyAnnounceTopic, nil
	case c.NtfyTopic == "":
		return "", errNtfyNoTopic
	case !ntfy.ValidTopic(c.NtfyTopic):
		return "", errNtfyTopicShape
	}

	return c.NtfyTopic, nil
}

// ntfyTells is whether notices of a kind go out.
func (c *configuration) ntfyTells(kind string) bool {
	known, ok := ntfyKinds[kind]

	return c.EnableNtfy && ok && known.on(c)
}

// normalizeNtfy tidies what is typed and pasted. The secret gets the same
// guard as the others: asterisks are a hidden secret, never the secret itself.
func (c *configuration) normalizeNtfy() {
	c.NtfyServer = strings.TrimRight(strings.TrimSpace(c.NtfyServer), "/")
	c.NtfyTopic = strings.Trim(strings.TrimSpace(c.NtfyTopic), "/")
	c.NtfyAnnounceTopic = strings.Trim(strings.TrimSpace(c.NtfyAnnounceTopic), "/")
	c.NtfyUsername = strings.TrimSpace(c.NtfyUsername)
	c.NtfyTokenFile = strings.TrimSpace(c.NtfyTokenFile)

	c.NtfyToken = strings.TrimSpace(c.NtfyToken)
	if len(c.NtfyToken) > len("Bearer ") && strings.EqualFold(c.NtfyToken[:len("Bearer ")], "Bearer ") {
		c.NtfyToken = strings.TrimSpace(c.NtfyToken[len("Bearer "):])
	}
	if c.NtfyToken == redactedSetting {
		c.NtfyToken = ""
	}
}

// sameNtfyWay is whether two saves of the settings send the same way.
func sameNtfyWay(a, b *configuration) bool {
	return a.EnableNtfy == b.EnableNtfy && a.NtfyServer == b.NtfyServer && a.NtfyTopic == b.NtfyTopic &&
		a.NtfyAnnounceTopic == b.NtfyAnnounceTopic && a.NtfyToken == b.NtfyToken && a.NtfyUsername == b.NtfyUsername &&
		a.NtfyTokenFile == b.NtfyTokenFile
}

// ---------------------------------------------------------------- what is kept

// ntfyItem is a notice until ntfy has taken it.
type ntfyItem struct {
	// ID is also what ntfy knows it by (its sequence ID), so that one it had
	// taken all the same takes its own place when it comes again.
	ID       string   `json:"id"`
	Kind     string   `json:"kind"`
	Title    string   `json:"title,omitempty"`
	Message  string   `json:"message,omitempty"`
	Priority int      `json:"priority,omitempty"`
	Tags     []string `json:"tags,omitempty"`
	Click    string   `json:"click,omitempty"`
	Attach   string   `json:"attach,omitempty"`

	// At is when it was written, Next when it is due again, both in ms, and
	// Tries how often ntfy has not let it through.
	At    int64 `json:"at"`
	Next  int64 `json:"next,omitempty"`
	Tries int   `json:"tries,omitempty"`

	// Sending is that a server is at it. The mark of one that was stopped
	// meanwhile stays, and does no harm: Next says when it is due all the same.
	Sending bool `json:"sending,omitempty"`
}

// ntfyOutbox is what waits, the oldest first, and why. After a failure that
// every notice would meet, none is tried before Hold.
type ntfyOutbox struct {
	Items    []ntfyItem `json:"items,omitempty"`
	Failures int        `json:"failures,omitempty"`
	Tried    int64      `json:"tried,omitempty"`
	Hold     int64      `json:"hold,omitempty"`

	// Trouble is why nothing goes out, and Topics why only the notices for one
	// topic do not, by whose it is.
	Trouble *ntfyTrouble            `json:"trouble,omitempty"`
	Topics  map[string]*ntfyTrouble `json:"topics,omitempty"`
}

// ntfyTrouble is that nothing has gone through since Since.
type ntfyTrouble struct {
	Since int64  `json:"since"`
	At    int64  `json:"at"`
	Words string `json:"words"`
	Told  bool   `json:"told,omitempty"`
}

// failing is the trouble after one more failure, and whether that is news.
func (t *ntfyTrouble) failing(words string, now time.Time) (*ntfyTrouble, bool) {
	if t == nil {
		return &ntfyTrouble{Since: now.UnixMilli(), At: now.UnixMilli(), Words: words}, true
	}
	changed := t.Words != words
	t.At, t.Words = now.UnixMilli(), words

	return t, changed
}

// settled leaves only the trouble that something still waits because of.
func (b *ntfyOutbox) settled(cfg *configuration) {
	if len(b.Items) == 0 {
		*b = ntfyOutbox{}
		return
	}
	for whose := range b.Topics {
		if !slices.ContainsFunc(b.Items, func(item ntfyItem) bool { return cfg.ntfyFor(item.Kind) == whose }) {
			delete(b.Topics, whose)
		}
	}
}

// rightly puts right what a clock that was ahead for a while has left, such as
// that of a virtual machine that has only just started, and is whether there
// was anything. Otherwise nothing would go out until the time it wrote.
func (b *ntfyOutbox) rightly(now time.Time) bool {
	wrong, latest := false, now.Add(ntfyLongest).UnixMilli()
	if b.Hold > latest {
		b.Hold, wrong = 0, true
	}
	if b.Tried > now.UnixMilli() {
		b.Tried, wrong = 0, true
	}
	for i := range b.Items {
		if b.Items[i].Next > latest {
			b.Items[i].Next, wrong = 0, true
		}
	}
	for _, trouble := range append(slices.Collect(maps.Values(b.Topics)), b.Trouble) {
		if trouble != nil && trouble.Since > now.UnixMilli() {
			trouble.Since, wrong = now.UnixMilli(), true
		}
	}

	return wrong
}

// ntfyLine is a notice that is done with, as the card lists it.
type ntfyLine struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Topic    string `json:"topic,omitempty"`
	Title    string `json:"title"`
	Priority int    `json:"priority,omitempty"`

	// Server is the ntfy server that took it, which alone can take it back.
	Server string `json:"server,omitempty"`

	// At is when ntfy took it or it was given up, and Error then why. Due is
	// when ntfy sends out one with a time of its own.
	At    int64  `json:"at"`
	Due   int64  `json:"due,omitempty"`
	Error string `json:"error,omitempty"`

	// By is the admin who wrote it, and Back when it was taken back.
	By   string `json:"by,omitempty"`
	Back int64  `json:"back,omitempty"`
}

// ntfyState is what has been sent, for the card.
type ntfyState struct {
	SentAt int64      `json:"sentAt,omitempty"`
	Log    []ntfyLine `json:"log,omitempty"`
}

func (s *ntfyState) note(line ntfyLine) {
	line.Title = ntfy.Cut(line.Title, 200)
	s.Log = append([]ntfyLine{line}, s.Log...)
	s.Log = s.Log[:min(len(s.Log), ntfyMostLogged)]
}

var errNtfyStore = errors.New("the plugin's store did not keep it")

// changeNtfyDoc changes one of the documents by compare-and-set. change says
// whether there is anything to keep; what cannot be read is started afresh.
func changeNtfyDoc[T any](p *Plugin, key string, change func(doc *T) bool) (T, error) {
	var doc T
	for try := range ntfyStoreTries {
		if try > 0 {
			p.ntfys().pause(ntfyStorePause << (try - 1))
		}
		raw, appErr := p.API.KVGet(key)
		if appErr != nil {
			return doc, appErr
		}
		doc = *new(T)
		if len(raw) > 0 && json.Unmarshal(raw, &doc) != nil {
			p.API.LogWarn("What was kept about ntfy could not be read, and is started afresh", "key", key)
			doc = *new(T)
		}
		if !change(&doc) {
			return doc, nil
		}

		next, err := json.Marshal(doc)
		if err != nil {
			return doc, err
		}
		kept, appErr := p.API.KVCompareAndSet(key, raw, next)
		if appErr != nil {
			return doc, appErr
		}
		if kept {
			return doc, nil
		}
	}

	return doc, errNtfyStore
}

func readNtfyDoc[T any](p *Plugin, key string) (T, error) {
	return changeNtfyDoc(p, key, func(*T) bool { return false })
}

// changeNtfyState changes what has been sent. That is only told on the card, so
// a store that fails here holds up nothing.
func (p *Plugin) changeNtfyState(change func(state *ntfyState) bool) {
	if _, err := changeNtfyDoc(p, kvNtfyState, change); err != nil {
		p.API.LogWarn("Could not keep which notices ntfy has taken", "error", err.Error())
	}
}

// ---------------------------------------------------------------- the runtime

// ntfyRuntime is this server's part.
type ntfyRuntime struct {
	client  *ntfy.Client
	limiter *rateLimiter

	mu      sync.Mutex
	running bool
	cancel  context.CancelFunc
	done    chan struct{}
	fresh   []ntfyItem // handed over, and not kept yet
	wake    chan struct{}

	watch ntfyWatching
	disk  ntfyDisk

	// What tests replace.
	now       func() time.Time
	pause     func(time.Duration)
	every     time.Duration
	freeSpace func(path string) (free, total uint64, ok bool)
	diskWait  time.Duration
}

func (p *Plugin) ntfys() *ntfyRuntime {
	p.ntfyOnce.Do(func() {
		p.ntfyRuntimeState = &ntfyRuntime{
			client:    ntfy.NewClient(ntfy.Options{}),
			limiter:   newRateLimiter(30, time.Minute),
			wake:      make(chan struct{}, 1),
			now:       time.Now,
			pause:     time.Sleep,
			every:     ntfyEvery,
			freeSpace: freeBytes,
			diskWait:  ntfyDiskWait,
		}
	})

	return p.ntfyRuntimeState
}

func (r *ntfyRuntime) awake() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// startNtfy starts the loop, from OnActivate, whatever the settings say: each
// pass checks them.
func (p *Plugin) startNtfy() {
	p.stopNtfy()

	r := p.ntfys()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	r.mu.Lock()
	r.running, r.cancel, r.done = true, cancel, done
	r.mu.Unlock()

	go func() {
		defer close(done)
		p.ntfyLoop(ctx)
	}()
}

// stopNtfy is OnDeactivate's, after everything that may still send one. A
// request under way is cut short, and what has not gone out is kept for the
// next start.
func (p *Plugin) stopNtfy() {
	r := p.ntfys()
	r.mu.Lock()
	cancel, done := r.cancel, r.done
	r.running, r.cancel, r.done = false, nil, nil
	r.mu.Unlock()
	if cancel == nil {
		return
	}

	cancel()
	<-done
	r.client.Close()
	p.ntfyKeepFresh()
}

func (p *Plugin) ntfyLoop(ctx context.Context) {
	r := p.ntfys()
	p.safely("noting which versions run", p.ntfyStarted)

	ticker := time.NewTicker(r.every)
	defer ticker.Stop()
	for {
		passSafely(ctx, p.API, "sending notices to ntfy", loopPanicPause, func() { p.ntfyPass(ctx) })
		select {
		case <-ctx.Done():
			return
		case <-r.wake:
		case <-ticker.C:
			p.safely("looking for trouble to tell ntfy of", p.ntfyLook)
		}
	}
}

// ntfyChanged is a save of the settings. Switched off, what waits is thrown
// away; sent another way than before, it is tried at once.
func (p *Plugin) ntfyChanged(previous, cfg *configuration) {
	if previous == nil || sameNtfyWay(previous, cfg) {
		return
	}
	p.goSafely("changing how notices go to ntfy", func() {
		if !cfg.EnableNtfy {
			var thrown []ntfyItem
			_, err := changeNtfyDoc(p, kvNtfyOutbox, func(box *ntfyOutbox) bool {
				thrown = box.Items
				kept := len(box.Items) > 0 || box.Hold != 0
				*box = ntfyOutbox{}

				return kept
			})
			if err != nil {
				p.API.LogWarn("Could not throw away the notices that waited for ntfy", "error", err.Error())
				return
			}
			p.ntfyUnsaid(thrown)
			return
		}
		if !previous.EnableNtfy {
			p.ntfyVersions(false)
		}
		p.ntfyTryNow(false)
	})
}

// ntfyWarnPlain logs, at a start and when the address changes, that the token
// travels unencrypted.
func (p *Plugin) ntfyWarnPlain(previous, cfg *configuration) {
	if !cfg.EnableNtfy || (previous != nil && previous.EnableNtfy && previous.NtfyServer == cfg.NtfyServer) {
		return
	}
	if host, plain := plainHTTPElsewhere(cfg.NtfyServer); plain {
		p.API.LogWarn(ntfyPlainWarning, "host", host)
	}
}

// ntfyTryNow has everything that waits tried now, since what held it up may be
// over: the settings are others, or ntfy has just taken a notice.
func (p *Plugin) ntfyTryNow(works bool) {
	box, err := changeNtfyDoc(p, kvNtfyOutbox, func(box *ntfyOutbox) bool {
		if len(box.Items) == 0 && box.Hold == 0 {
			return false
		}
		box.Hold, box.Failures = 0, 0
		if works {
			box.Trouble = nil
		}
		for i := range box.Items {
			if !box.Items[i].Sending {
				box.Items[i].Next = 0
			}
		}

		return true
	})
	if err != nil {
		p.API.LogWarn("Could not set the notices waiting for ntfy going again", "error", err.Error())
	}
	if len(box.Items) > 0 {
		p.ntfys().awake()
	}
}

// ---------------------------------------------------------------- sending

// ntfySend sends a notice to the ntfy topic the admin set, if they have
// switched ntfy and its kind on. It returns at once and says nothing of what
// came of it: the notice is tried for a day, and the card and the log say how
// that stands.
func (p *Plugin) ntfySend(notice ntfyNotice) {
	if !p.getConfiguration().ntfyTells(notice.Kind) {
		return
	}
	item := p.ntfyItemOf(notice)

	r := p.ntfys()
	r.mu.Lock()
	running := r.running
	r.fresh = append(r.fresh, item)
	r.fresh = r.fresh[max(0, len(r.fresh)-ntfyMostWaiting):]
	r.mu.Unlock()

	if running {
		r.awake()
		return
	}
	// Before the loop runs or after it has ended, for the next one.
	p.ntfyKeepFresh()
}

// ntfyItemOf is a notice as it is kept, with its kind's own where it says
// nothing. A topic is often shared with other things on the same network, so
// the title begins with this server's name.
func (p *Plugin) ntfyItemOf(notice ntfyNotice) ntfyItem {
	kind := ntfyKinds[notice.Kind]
	item := ntfyItem{
		ID: notice.Replaces, Kind: notice.Kind, Title: ntfy.PlainLine(notice.Title), Message: strings.TrimSpace(notice.Message),
		Priority: notice.Priority, Tags: notice.Tags, Click: notice.Click, Attach: notice.Attach, At: p.ntfys().now().UnixMilli(),
	}
	if item.ID == "" || !ntfy.ValidTopic(item.ID) {
		item.ID = model.NewId()
	}
	if item.Priority == 0 {
		item.Priority = kind.priority
	}
	if len(item.Tags) == 0 && kind.tag != "" {
		item.Tags = []string{kind.tag}
	}

	name, site := "Mattermost", ""
	if server := p.API.GetConfig(); server != nil {
		if server.TeamSettings.SiteName != nil && ntfy.PlainLine(*server.TeamSettings.SiteName) != "" {
			name = ntfy.Cut(ntfy.PlainLine(*server.TeamSettings.SiteName), 100)
		}
		if server.ServiceSettings.SiteURL != nil {
			site = strings.TrimRight(strings.TrimSpace(*server.ServiceSettings.SiteURL), "/")
		}
	}
	switch {
	case item.Title == "":
		item.Title = name
	case item.Kind != ntfyKindAnnouncement:
		item.Title = name + ": " + item.Title
	}
	if item.Click == "" && site != "" {
		item.Click = site + ntfyConsolePage
		if section := cmp.Or(notice.Section, kind.section); section != "" {
			item.Click += "#" + section
		}
	}

	short := ntfy.Message{Title: item.Title, Message: item.Message}.Shortened()
	item.Title, item.Message = short.Title, short.Message

	return item
}

// ntfyKeepFresh puts the notices handed over into the outbox. When the store
// does not take them they stay here, and the next pass tries again.
func (p *Plugin) ntfyKeepFresh() {
	r := p.ntfys()
	r.mu.Lock()
	fresh := r.fresh
	r.fresh = nil
	r.mu.Unlock()
	if len(fresh) == 0 {
		return
	}

	var dropped []ntfyItem
	_, err := changeNtfyDoc(p, kvNtfyOutbox, func(box *ntfyOutbox) bool {
		for _, item := range fresh {
			box.Items = slices.DeleteFunc(box.Items, func(older ntfyItem) bool { return older.ID == item.ID })
			box.Items = append(box.Items, item)
		}
		over := max(0, len(box.Items)-ntfyMostWaiting)
		dropped = slices.Clone(box.Items[:over])
		box.Items = box.Items[over:]

		// Something new is a reason to try again, but not within a minute of
		// the last time.
		box.rightly(r.now())
		box.Hold = min(box.Hold, time.UnixMilli(box.Tried).Add(ntfyWaits[0]).UnixMilli())

		return true
	})
	if err != nil {
		p.API.LogWarn("Could not keep notices for ntfy until they are sent; it is tried again", "notices", len(fresh), "error", err.Error())
		r.mu.Lock()
		r.fresh = append(fresh, r.fresh...)
		r.fresh = r.fresh[max(0, len(r.fresh)-ntfyMostWaiting):]
		r.mu.Unlock()
		return
	}
	p.ntfyGaveUp(dropped, "Too many other notices were waiting.")
}

// ntfyGaveUp notes notices that will not go out any more.
func (p *Plugin) ntfyGaveUp(items []ntfyItem, words string) {
	if len(items) == 0 {
		return
	}
	now := p.ntfys().now().UnixMilli()
	p.changeNtfyState(func(state *ntfyState) bool {
		for _, item := range items {
			state.note(ntfyLine{ID: item.ID, Kind: item.Kind, Title: item.Title, Priority: item.Priority, At: now, Error: words})
		}

		return true
	})
	p.API.LogWarn("Notices to ntfy were given up", "notices", len(items), "reason", words)
	p.ntfyUnsaid(items)
}

// ntfyPass sends everything that is due.
func (p *Plugin) ntfyPass(ctx context.Context) {
	p.ntfyKeepFresh()
	for ctx.Err() == nil && p.getConfiguration().EnableNtfy {
		item, waiting, claimed := p.ntfyClaim()
		if !claimed {
			if waiting {
				p.ntfyTellTrouble()
			}
			return
		}

		tried := p.ntfyTry(ctx, item)
		if ctx.Err() != nil && tried.outcome.Result != ntfy.Done {
			p.ntfyLetGo(item)
			return
		}
		p.ntfySettle(item, tried)
	}
}

// ntfyClaim takes a notice that is due, so that no other server of a cluster
// sends it meanwhile, and is whether any still wait. It is the oldest, except
// that one ntfy's answer may be the fault of lets the others go first.
func (p *Plugin) ntfyClaim() (item ntfyItem, waiting, claimed bool) {
	cfg, now := p.getConfiguration(), p.ntfys().now()
	var expired, unwanted []ntfyItem
	box, err := changeNtfyDoc(p, kvNtfyOutbox, func(box *ntfyOutbox) bool {
		claimed, expired, unwanted = false, nil, nil
		changed := box.rightly(now)
		box.Items = slices.DeleteFunc(box.Items, func(item ntfyItem) bool {
			switch {
			case now.Sub(time.UnixMilli(item.At)) >= ntfyKept:
				expired = append(expired, item)
			case !cfg.ntfyTells(item.Kind):
				unwanted = append(unwanted, item)
			default:
				return false
			}
			changed = true

			return true
		})
		box.settled(cfg)

		first := -1
		for i := range box.Items {
			if box.Items[i].Next <= now.UnixMilli() && (first < 0 || box.Items[i].Tries < box.Items[first].Tries) {
				first = i
			}
		}
		if box.Hold <= now.UnixMilli() && first >= 0 {
			box.Items[first].Next, box.Items[first].Sending = now.Add(ntfyHeld).UnixMilli(), true
			item, claimed = box.Items[first], true
		}

		return claimed || changed
	})
	if err != nil {
		p.API.LogWarn("Could not read which notices wait for ntfy; it is tried again", "error", err.Error())
		return ntfyItem{}, false, false
	}
	p.ntfyGaveUp(expired, "ntfy did not take it for a day.")
	p.ntfyUnsaid(unwanted)

	return item, len(box.Items) > 0, claimed
}

// ntfyTried is what came of one try.
type ntfyTried struct {
	outcome ntfy.Outcome

	// server and topic are where it went, and alone is whether only notices
	// for this topic would fare the same.
	server, topic string
	alone         bool
}

func (p *Plugin) ntfyTry(ctx context.Context, item ntfyItem) ntfyTried {
	cfg := p.getConfiguration()
	way, err := cfg.ntfyWayNow()
	if err != nil {
		return ntfyTried{outcome: ntfy.Outcome{Result: ntfy.Refused, Words: err.Error()}}
	}
	topic, err := cfg.ntfyTopicOf(item.Kind)
	if err != nil {
		return ntfyTried{outcome: ntfy.Outcome{Result: ntfy.Refused, Words: err.Error()}, alone: true}
	}

	message := ntfy.Message{
		Topic: topic, Title: item.Title, Message: item.Message, Markdown: true,
		Priority: item.Priority, Tags: item.Tags, Click: item.Click, Attach: item.Attach, SequenceID: item.ID,
	}
	if written := time.UnixMilli(item.At).UTC(); p.ntfys().now().Sub(written) >= ntfyLate {
		late := "\n\n_Written at " + written.Format("15:04 UTC on 2 January") + ". It could not be sent sooner._"
		message.Message = strings.TrimSpace(ntfy.Cut(message.Message, ntfy.MaxMessage-len(late)) + late)
	}
	outcome := p.ntfys().client.Publish(ctx, way.server, way.auth, message.Shortened())

	return ntfyTried{outcome: outcome, server: way.server.Host(), topic: topic, alone: outcome.Status == http.StatusForbidden}
}

// ntfyLetGo gives back a notice whose sending was cut short.
func (p *Plugin) ntfyLetGo(item ntfyItem) {
	if _, err := changeNtfyDoc(p, kvNtfyOutbox, func(box *ntfyOutbox) bool {
		for i := range box.Items {
			if box.Items[i].ID == item.ID && box.Items[i].At == item.At {
				box.Items[i].Next, box.Items[i].Sending = 0, false
				return true
			}
		}

		return false
	}); err != nil {
		p.API.LogWarn("Could not give back a notice for ntfy; it is tried again in a few minutes", "error", err.Error())
	}
}

// ntfySettle keeps what came of a try.
func (p *Plugin) ntfySettle(item ntfyItem, tried ntfyTried) {
	cfg, now, outcome := p.getConfiguration(), p.ntfys().now(), tried.outcome
	over, whose := outcome.Result == ntfy.Done || outcome.Result == ntfy.Never, cfg.ntfyFor(item.Kind)
	news, back := false, false
	if _, err := changeNtfyDoc(p, kvNtfyOutbox, func(box *ntfyOutbox) bool {
		news, back = false, false
		// ntfy has answered for this account, so nothing holds up the rest. A
		// refusal of one topic says that only where no notice waits for another
		// one: what is wrong with that may go on.
		others := slices.ContainsFunc(box.Items, func(kept ntfyItem) bool {
			other := cfg.ntfyFor(kept.Kind)

			return other != whose && box.Topics[other] == nil
		})
		if over || (outcome.Status == http.StatusForbidden && !others) {
			back = box.Trouble != nil
			box.Failures, box.Hold, box.Trouble = 0, 0, nil
		}

		// One with the same ID that has come since is another notice.
		i := slices.IndexFunc(box.Items, func(kept ntfyItem) bool { return kept.ID == item.ID && kept.At == item.At })
		if i >= 0 {
			box.Items[i].Sending = false
		}
		switch {
		case over:
			back = back || box.Topics[whose] != nil
			delete(box.Topics, whose)
			if i >= 0 {
				box.Items = slices.Delete(box.Items, i, i+1)
			}
		case tried.alone:
			var trouble *ntfyTrouble
			trouble, news = box.Topics[whose].failing(outcome.Words, now)
			if box.Topics == nil {
				box.Topics = map[string]*ntfyTrouble{}
			}
			box.Topics[whose] = trouble
			if i >= 0 {
				box.Items[i].Tries++
				box.Items[i].Next = now.Add(ntfyWait(box.Items[i].Tries)).UnixMilli()
			}
		default:
			box.Trouble, news = box.Trouble.failing(outcome.Words, now)
			box.Failures++
			box.Tried, box.Hold = now.UnixMilli(), now.Add(max(outcome.RetryAfter, ntfyWait(box.Failures))).UnixMilli()
			if i >= 0 {
				box.Items[i].Next = 0
				if ntfyMayBlame(outcome) {
					box.Items[i].Tries++
				}
			}
		}
		box.settled(cfg)

		return true
	}); err != nil {
		p.API.LogWarn("Could not keep whether ntfy took a notice; it may come twice", "error", err.Error())
	}

	switch {
	case over:
		p.ntfyNote(ntfyLine{ID: item.ID, Kind: item.Kind, Server: tried.server, Topic: tried.topic, Title: item.Title, Priority: item.Priority}, outcome, true)
		if back {
			p.API.LogInfo("ntfy takes notices again")
		}
	case news:
		p.API.LogWarn("A notice did not reach ntfy; it is tried again for a day", "kind", item.Kind, "status", outcome.Status, "reason", outcome.Words)
	}
}

// ntfyMayBlame is whether a failure may be this one notice's fault, such as an
// error or no answer at all to what is in it. The others then go before it, so
// that it does not hold them up for a day.
func ntfyMayBlame(outcome ntfy.Outcome) bool {
	if outcome.Status == 0 {
		return outcome.Perhaps
	}
	account := outcome.Status == http.StatusUnauthorized || outcome.Status == http.StatusTooManyRequests

	return !account
}

// ntfyNote lists a notice that is done with. asSaved is whether it went the way
// the saved settings say: only then does it show that notices go out.
func (p *Plugin) ntfyNote(line ntfyLine, outcome ntfy.Outcome, asSaved bool) {
	line.At = p.ntfys().now().UnixMilli()
	if outcome.Result != ntfy.Done {
		line.Error = outcome.Words
		p.API.LogWarn("ntfy will not take a notice", "kind", line.Kind, "status", outcome.Status, "reason", outcome.Words)
	}
	p.changeNtfyState(func(state *ntfyState) bool {
		if outcome.Result == ntfy.Done && asSaved {
			state.SentAt = line.At
		}
		state.note(line)

		return true
	})
}

// ntfyTellTrouble has the bot tell the system admins, once, when notices have
// waited for an hour: what tells them of trouble is in trouble itself.
func (p *Plugin) ntfyTellTrouble() {
	now, words := p.ntfys().now(), ""
	_, err := changeNtfyDoc(p, kvNtfyOutbox, func(box *ntfyOutbox) bool {
		words = ""
		for _, trouble := range []struct {
			what string
			*ntfyTrouble
		}{
			{"Notices to ntfy", box.Trouble},
			{ntfyWhose[ntfyForAdmins], box.Topics[ntfyForAdmins]},
			{ntfyWhose[ntfyForEveryone], box.Topics[ntfyForEveryone]},
		} {
			if trouble.ntfyTrouble != nil && !trouble.Told && now.Sub(time.UnixMilli(trouble.Since)) >= ntfyTellAfter {
				trouble.Told, words = true, fmt.Sprintf(ntfyTroubleTold, trouble.what, trouble.Words)
				return true
			}
		}

		return false
	})
	if err != nil {
		p.API.LogWarn("Could not keep that the admins are told of trouble with ntfy; it is tried again", "error", err.Error())
		return
	}
	if words != "" {
		p.tellAdmins(words)
	}
}
