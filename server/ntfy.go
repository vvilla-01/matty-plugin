package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mattermost/mattermost/server/public/model"

	"github.com/vvilla-01/matty-plugin/server/ntfy"
)

// Notices to ntfy (docs/ntfy.md), the setting EnableNtfy: off by default, and
// then nothing is asked of any ntfy server and nothing is kept.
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

	// Click is what opens when it is tapped; "" is the plugin's settings.
	Click string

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

	// ntfyTellAfter is how long nothing has gone through before the bot tells
	// the system admins.
	ntfyTellAfter = time.Hour

	// A document another server changed meanwhile is read and changed again
	// this many times, after a pause that doubles.
	ntfyStoreTries = 6
	ntfyStorePause = 50 * time.Millisecond

	ntfyConsolePage = "/admin_console/plugins/plugin_" + manifestID

	ntfyPlainWarning = "The ntfy server's address is plain http:// to another machine, so its access token and the notices travel unencrypted to that host. Use https:// for it, or keep the path between the two servers on a network you trust."
	ntfyTroubleTold  = "Notices to ntfy have not gone out for an hour. %s They are tried again for a day. How it stands: System Console > Plugins > Matty > ntfy."
)

// ntfyWaits is how long nothing is tried after so many failures in a row.
var ntfyWaits = []time.Duration{time.Minute, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute, 15 * time.Minute}

func ntfyWait(failures int) time.Duration {
	return ntfyWaits[max(0, min(failures, len(ntfyWaits))-1)]
}

// ntfyKinds is each kind's switch, and what its notices have unless they say
// otherwise. Priority 0 is ntfy's own, 3; at 2 a phone makes no sound.
var ntfyKinds = map[string]struct {
	on       func(*configuration) bool
	priority int
	tag      string
}{
	ntfyKindCleanup:      {func(c *configuration) bool { return c.NtfyCleanup }, 2, "broom"},
	ntfyKindUpdates:      {func(c *configuration) bool { return c.NtfyUpdates }, 0, "package"},
	ntfyKindInactive:     {func(c *configuration) bool { return c.NtfyInactive }, 0, "bust_in_silhouette"},
	ntfyKindTrouble:      {func(c *configuration) bool { return c.NtfyTrouble }, 4, "warning"},
	ntfyKindStarts:       {func(c *configuration) bool { return c.NtfyStarts }, 2, "arrows_counterclockwise"},
	ntfyKindAnnouncement: {func(*configuration) bool { return true }, 0, "loudspeaker"},
}

// ---------------------------------------------------------------- the settings

// ntfyWay is where notices go and as whom.
type ntfyWay struct {
	server ntfy.Server
	auth   ntfy.Auth
}

// ntfyWayNow reads the settings and the token file.
func (c *configuration) ntfyWayNow() (ntfyWay, error) {
	server, err := ntfy.ParseServer(c.NtfyServer)
	if err != nil {
		return ntfyWay{}, err
	}
	way := ntfyWay{server: server, auth: ntfy.Auth{User: c.NtfyUsername, Secret: c.NtfyToken}}
	if c.NtfyTokenFile != "" {
		// The file or nothing: a token left in the setting would hide that
		// the file is not read.
		token, err := ntfy.ReadTokenFile(c.NtfyTokenFile)
		if err != nil {
			return ntfyWay{}, err
		}
		way.auth = ntfy.Auth{Secret: token}
	}

	return way, nil
}

const (
	errNtfyNoTopic    = ntfy.Problem("Enter a topic.")
	errNtfyTopicShape = ntfy.Problem("A topic has 1 to 64 letters, digits, dashes and underscores, and nothing else.")
	errNtfyOff        = ntfy.Problem("ntfy is off. Switch on Send notices to ntfy and save first.")
)

// ntfyTopicOf is the topic for a kind of notice.
func (c *configuration) ntfyTopicOf(kind string) (string, error) {
	topic := c.NtfyTopic
	if kind == ntfyKindAnnouncement && c.NtfyAnnounceTopic != "" {
		topic = c.NtfyAnnounceTopic
	}
	switch {
	case topic == "":
		return "", errNtfyNoTopic
	case !ntfy.ValidTopic(topic):
		return "", errNtfyTopicShape
	}

	return topic, nil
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
}

// ntfyOutbox is what waits, the oldest first. After a failure that every
// notice would meet, none is tried before Hold.
type ntfyOutbox struct {
	Items    []ntfyItem `json:"items,omitempty"`
	Failures int        `json:"failures,omitempty"`
	Tried    int64      `json:"tried,omitempty"`
	Hold     int64      `json:"hold,omitempty"`
}

// ntfyLine is a notice that is done with, as the card lists it.
type ntfyLine struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Topic    string `json:"topic,omitempty"`
	Title    string `json:"title"`
	Priority int    `json:"priority,omitempty"`

	// At is when ntfy took it or it was given up, and Error then why. Due is
	// when ntfy sends out one with a time of its own.
	At    int64  `json:"at"`
	Due   int64  `json:"due,omitempty"`
	Error string `json:"error,omitempty"`

	// By is the admin who wrote it, and Back when it was taken back.
	By   string `json:"by,omitempty"`
	Back int64  `json:"back,omitempty"`
}

// ntfyTrouble is that nothing has gone through since Since.
type ntfyTrouble struct {
	Since int64  `json:"since"`
	At    int64  `json:"at"`
	Words string `json:"words"`
	Told  bool   `json:"told,omitempty"`
}

// ntfyState is how it stands, for the card.
type ntfyState struct {
	SentAt  int64        `json:"sentAt,omitempty"`
	Trouble *ntfyTrouble `json:"trouble,omitempty"`
	Log     []ntfyLine   `json:"log,omitempty"`
}

func (s *ntfyState) note(line ntfyLine) {
	line.Title = ntfy.Cut(line.Title, 200)
	s.Log = append([]ntfyLine{line}, s.Log...)
	s.Log = s.Log[:min(len(s.Log), ntfyMostLogged)]
}

// failing notes a failure, and is whether it is a new one.
func (s *ntfyState) failing(words string, now int64) bool {
	if s.Trouble == nil {
		s.Trouble = &ntfyTrouble{Since: now, At: now, Words: words}
		return true
	}
	changed := s.Trouble.Words != words
	s.Trouble.At, s.Trouble.Words = now, words

	return changed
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

// changeNtfyState changes how it stands. It is only told on the card, so a
// store that fails here holds up nothing.
func (p *Plugin) changeNtfyState(change func(state *ntfyState) bool) {
	if _, err := changeNtfyDoc(p, kvNtfyState, change); err != nil {
		p.API.LogWarn("Could not keep how notices to ntfy stand", "error", err.Error())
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

	// What tests replace.
	now       func() time.Time
	pause     func(time.Duration)
	every     time.Duration
	freeSpace func(path string) (free, total uint64, ok bool)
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
			_, err := changeNtfyDoc(p, kvNtfyOutbox, func(box *ntfyOutbox) bool {
				kept := len(box.Items) > 0 || box.Hold != 0
				*box = ntfyOutbox{}

				return kept
			})
			if err != nil {
				p.API.LogWarn("Could not throw away the notices that waited for ntfy", "error", err.Error())
			}
			p.changeNtfyState(func(state *ntfyState) bool {
				had := state.Trouble != nil
				state.Trouble = nil

				return had
			})
			return
		}
		if !previous.EnableNtfy {
			p.ntfyVersions(false)
		}
		p.ntfyTryNow()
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
// over.
func (p *Plugin) ntfyTryNow() {
	box, err := changeNtfyDoc(p, kvNtfyOutbox, func(box *ntfyOutbox) bool {
		if len(box.Items) == 0 && box.Hold == 0 {
			return false
		}
		now := p.ntfys().now()
		box.Hold, box.Failures = 0, 0
		for i := range box.Items {
			// One that is being sent just now is left to it.
			if box.Items[i].Next > now.Add(ntfyHeld).UnixMilli() {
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

		// Something new is a reason to try again, but not all the time.
		if now := r.now(); box.Hold != 0 && now.Sub(time.UnixMilli(box.Tried)) >= ntfyWaits[0] {
			box.Hold = 0
		}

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

		topic, outcome := p.ntfyTry(ctx, item)
		if ctx.Err() != nil && outcome.Result != ntfy.Done {
			p.ntfyLetGo(item)
			return
		}
		p.ntfySettle(item, topic, outcome)
	}
}

// ntfyClaim takes the first notice that is due, so that no other server of a
// cluster sends it meanwhile, and is whether any still wait.
func (p *Plugin) ntfyClaim() (item ntfyItem, waiting, claimed bool) {
	cfg, now := p.getConfiguration(), p.ntfys().now()
	var expired []ntfyItem
	box, err := changeNtfyDoc(p, kvNtfyOutbox, func(box *ntfyOutbox) bool {
		claimed, expired = false, nil
		before := len(box.Items)
		box.Items = slices.DeleteFunc(box.Items, func(item ntfyItem) bool {
			if now.Sub(time.UnixMilli(item.At)) >= ntfyKept {
				expired = append(expired, item)
				return true
			}

			return !cfg.ntfyTells(item.Kind)
		})
		if box.Hold <= now.UnixMilli() {
			for i := range box.Items {
				if box.Items[i].Next <= now.UnixMilli() {
					box.Items[i].Next = now.Add(ntfyHeld).UnixMilli()
					item, claimed = box.Items[i], true
					break
				}
			}
		}

		return claimed || len(box.Items) != before
	})
	if err != nil {
		p.API.LogWarn("Could not read which notices wait for ntfy; it is tried again", "error", err.Error())
		return ntfyItem{}, false, false
	}
	p.ntfyGaveUp(expired, "ntfy did not take it for a day.")

	return item, len(box.Items) > 0, claimed
}

// ntfyTry sends one, and is the topic it went to.
func (p *Plugin) ntfyTry(ctx context.Context, item ntfyItem) (string, ntfy.Outcome) {
	cfg := p.getConfiguration()
	topic, err := cfg.ntfyTopicOf(item.Kind)
	if err != nil {
		return "", ntfy.Outcome{Result: ntfy.Refused, Words: err.Error()}
	}
	way, err := cfg.ntfyWayNow()
	if err != nil {
		return "", ntfy.Outcome{Result: ntfy.Refused, Words: err.Error()}
	}

	message := ntfy.Message{
		Topic: topic, Title: item.Title, Message: item.Message, Markdown: true,
		Priority: item.Priority, Tags: item.Tags, Click: item.Click, Attach: item.Attach, SequenceID: item.ID,
	}
	if written := time.UnixMilli(item.At).UTC(); p.ntfys().now().Sub(written) >= ntfyLate {
		late := "\n\n_Written at " + written.Format("15:04 UTC on 2 January") + ". It could not be sent sooner._"
		message.Message = strings.TrimSpace(ntfy.Cut(message.Message, ntfy.MaxMessage-len(late)) + late)
	}

	return topic, p.ntfys().client.Publish(ctx, way.server, way.auth, message.Shortened())
}

// ntfyLetGo gives back a notice whose sending was cut short.
func (p *Plugin) ntfyLetGo(item ntfyItem) {
	if _, err := changeNtfyDoc(p, kvNtfyOutbox, func(box *ntfyOutbox) bool {
		for i := range box.Items {
			if box.Items[i].ID == item.ID && box.Items[i].At == item.At {
				box.Items[i].Next = 0
				return true
			}
		}

		return false
	}); err != nil {
		p.API.LogWarn("Could not give back a notice for ntfy; it is tried again in a few minutes", "error", err.Error())
	}
}

// ntfySettle keeps what came of a try.
func (p *Plugin) ntfySettle(item ntfyItem, topic string, outcome ntfy.Outcome) {
	now := p.ntfys().now()
	over := outcome.Result == ntfy.Done || outcome.Result == ntfy.Never
	if _, err := changeNtfyDoc(p, kvNtfyOutbox, func(box *ntfyOutbox) bool {
		// One with the same ID that has come since is another notice.
		same := func(kept ntfyItem) bool { return kept.ID == item.ID && kept.At == item.At }
		if over {
			box.Items = slices.DeleteFunc(box.Items, same)
			box.Failures, box.Hold = 0, 0
			return true
		}

		box.Tried = now.UnixMilli()
		i := slices.IndexFunc(box.Items, same)
		if outcome.Status == http.StatusForbidden && i >= 0 {
			// Only this topic, which the others may not go to.
			box.Items[i].Tries++
			box.Items[i].Next = now.Add(ntfyWait(box.Items[i].Tries)).UnixMilli()
			return true
		}
		box.Failures++
		box.Hold = now.Add(max(outcome.RetryAfter, ntfyWait(box.Failures))).UnixMilli()
		if i >= 0 {
			box.Items[i].Next = 0
		}

		return true
	}); err != nil {
		p.API.LogWarn("Could not keep whether ntfy took a notice; it may come twice", "error", err.Error())
	}

	p.ntfyNote(ntfyLine{ID: item.ID, Kind: item.Kind, Topic: topic, Title: item.Title, Priority: item.Priority}, outcome)
}

// ntfyNote keeps how it stands after a try, for the card and the log. A line
// is added when the notice is done with.
func (p *Plugin) ntfyNote(line ntfyLine, outcome ntfy.Outcome) {
	line.At = p.ntfys().now().UnixMilli()
	news, back := false, false
	p.changeNtfyState(func(state *ntfyState) bool {
		news, back = false, false
		switch outcome.Result {
		case ntfy.Done:
			back = state.Trouble != nil
			state.Trouble, state.SentAt = nil, line.At
			state.note(line)
		case ntfy.Never:
			line.Error = outcome.Words
			state.note(line)
		default:
			news = state.failing(outcome.Words, line.At)
		}

		return true
	})

	switch {
	case back:
		p.API.LogInfo("ntfy takes notices again")
	case news:
		p.API.LogWarn("A notice did not reach ntfy; it is tried again for a day", "kind", line.Kind, "status", outcome.Status, "reason", outcome.Words)
	case outcome.Result == ntfy.Never:
		p.API.LogWarn("ntfy will not take a notice", "kind", line.Kind, "status", outcome.Status, "reason", outcome.Words)
	}
}

// ntfyTellTrouble has the bot tell the system admins, once, when notices have
// waited for an hour: what tells them of trouble is in trouble itself.
func (p *Plugin) ntfyTellTrouble() {
	due := func(state *ntfyState) bool {
		return state.Trouble != nil && !state.Trouble.Told && p.ntfys().now().Sub(time.UnixMilli(state.Trouble.Since)) >= ntfyTellAfter
	}
	words, tell := "", false
	p.changeNtfyState(func(state *ntfyState) bool {
		if tell = due(state); tell {
			state.Trouble.Told, words = true, state.Trouble.Words
		}

		return tell
	})
	if tell {
		p.tellAdmins(strings.Replace(ntfyTroubleTold, "%s", words, 1))
	}
}
