package main

import (
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
)

// Last seen: while the admin setting Show when people were last on is on,
// this server notes when each person was last connected to Mattermost, from
// any app, and Matty shows it on their profile as "Last online", also for
// people who set themselves to appear offline, whose own status Mattermost
// stops updating. Off until an admin turns it on; while it is off
// GET /api/v1/people/seen refuses. Turning it off forgets nothing the store
// kept, and stops answering.
//
// The same is noted while Deactivate inactive accounts is on (inactive.go),
// which has to know who has been here, and shown to nobody unless this
// setting is on too. With both off nothing is noted and nothing is written.
//
// What counts, only while either is on: a WebSocket connection signing in,
// as it opens or just after on its socket, or closing when this node saw it
// signed in, a post or a reaction made with a session (never one from a
// webhook or marked as a bot's), signing in, and a request to this plugin
// from somebody's own interactive session (not a personal access token or an
// OAuth app). Bots are never noted. It counts from when the setting is
// turned on, or the plugin starts: somebody already connected then is noted
// at their next connection, post, or use of the panel or Matty.
//
// Events only touch this node's memory. Each node keeps the ids of the
// connections each person has signed in on it: one reported twice counts
// once, and one closing that this node never saw signed in changes nothing.
// While somebody has one open, their time is now. Turning the setting off lets go
// of this node's memory at once.
//
// The poll (tick) writes what changed, and "now" for people with a
// connection open, at most once every five minutes a person, newest wins;
// stopping writes what is left. Nothing else writes the store, so a post,
// which runs this for every post on the server, costs a map update.
//
// Kept in the store as seen_<user id>: the time in Unix milliseconds,
// rounded down to the minute, as decimal digits. Deactivating somebody
// deletes theirs, and every write asks Mattermost whether the account is
// still active, before writing and again after, deleting what it wrote when
// it is not. When the check after a write cannot
// read the account, the next poll asks again, and a node asks once more
// before it lets go of somebody. A flush that finds an account deactivated
// or gone deletes its time too.

const (
	kvSeenPrefix = "seen_"

	// The store is written at most this often for one person, by one node.
	seenWriteEvery = 5 * time.Minute

	// Sessions remembered as interactive or not; past this the memory starts
	// again, and costs a GetSession per session once more.
	maxSeenSessions = 4096

	// A compare-and-set lost to another node is tried again this many times.
	seenWriteTries = 3

	seenOffText   = "Last seen is off on this server."
	seenGuestText = "Guest accounts cannot see when people were last on."
	seenIDText    = "That is not somebody's id."
	seenStoreText = "Mattermost did not answer just now. Try again in a moment."
)

// seenEntry is one person on this node.
type seenEntry struct {
	at        int64           // the newest moment noted, ms, rounded down to the minute
	conns     map[string]bool // ids of the WebSocket connections open on this node
	dirty     bool            // at is newer than what this node last wrote
	unsure    bool            // written, and the account could not be read after
	writtenAt time.Time       // when this node last wrote it; zero: never
}

// seenStore is last seen's memory on this node. Nothing in it outlives the
// plugin but what flush writes.
type seenStore struct {
	now func() time.Time // time.Now; tests replace it

	lock     sync.Mutex
	people   map[string]*seenEntry
	bots     map[string]bool   // user ids found to be bots; nobody else is remembered
	sessions map[string]string // session id: its user while interactive, "" when not
}

func (p *Plugin) lastSeen() *seenStore {
	p.lastSeenOnce.Do(func() {
		p.lastSeenState = &seenStore{
			now:      time.Now,
			people:   map[string]*seenEntry{},
			bots:     map[string]bool{},
			sessions: map[string]string{},
		}
	})

	return p.lastSeenState
}

func seenMinute(at time.Time) int64 {
	ms := at.UnixMilli()

	return ms - ms%60000
}

// entryLocked is somebody's entry, made when there is none.
func (s *seenStore) entryLocked(userID string) *seenEntry {
	entry := s.people[userID]
	if entry == nil {
		entry = &seenEntry{}
		s.people[userID] = entry
	}

	return entry
}

// noteLocked moves somebody's time to now, when that is newer.
func (s *seenStore) noteLocked(userID string, now time.Time) {
	entry := s.entryLocked(userID)
	if at := seenMinute(now); at > entry.at {
		entry.at = at
		entry.dirty = true
	}
}

// noteSeen notes that somebody was here now, while either setting is on.
func (p *Plugin) noteSeen(userID string) {
	if userID == "" || !p.getConfiguration().notesLastSeen() {
		return
	}

	s := p.lastSeen()
	s.lock.Lock()
	defer s.lock.Unlock()

	if s.bots[userID] {
		return
	}
	s.noteLocked(userID, s.now())
}

// OnWebSocketConnect counts a connection that opened signed in. Mattermost
// reports one that opened without a session with nobody; it is counted when
// it signs in on its socket.
func (p *Plugin) OnWebSocketConnect(connID, userID string) {
	p.countConnection(connID, userID)
}

// WebSocketMessageHasBeenPosted counts a connection that signed in on its
// socket after it opened (authentication_challenge). Mattermost calls it for
// every message any client sends on its socket, so every other message
// returns at once, before any lock.
func (p *Plugin) WebSocketMessageHasBeenPosted(connID, userID string, req *model.WebSocketRequest) {
	if req == nil || req.Action != string(model.WebsocketAuthenticationChallenge) || userID == "" {
		return
	}

	p.countConnection(connID, userID)
}

// countConnection notes somebody's connection as open on this node, once
// whatever the number of times it is reported.
func (p *Plugin) countConnection(connID, userID string) {
	if userID == "" || !p.getConfiguration().notesLastSeen() {
		return
	}

	s := p.lastSeen()
	s.lock.Lock()
	defer s.lock.Unlock()

	if s.bots[userID] {
		return
	}
	entry := s.entryLocked(userID)
	if connID != "" {
		if entry.conns == nil {
			entry.conns = map[string]bool{}
		}
		entry.conns[connID] = true
	}
	s.noteLocked(userID, s.now())
}

// OnWebSocketDisconnect counts a connection that closed, and notes its time,
// when it is one this node saw signed in.
func (p *Plugin) OnWebSocketDisconnect(connID, userID string) {
	if userID == "" || !p.getConfiguration().notesLastSeen() {
		return
	}

	s := p.lastSeen()
	s.lock.Lock()
	defer s.lock.Unlock()

	if s.bots[userID] {
		return
	}
	entry := s.people[userID]
	if entry == nil || !entry.conns[connID] {
		return
	}
	delete(entry.conns, connID)
	s.noteLocked(userID, s.now())
}

// ReactionHasBeenAdded notes the person who reacted, when they did it
// themselves, with a session.
func (p *Plugin) ReactionHasBeenAdded(c *plugin.Context, reaction *model.Reaction) {
	if c == nil || c.SessionId == "" || reaction == nil {
		return
	}

	p.noteSeen(reaction.UserId)
}

// noteSeenPost notes a post's author, when they wrote it themselves, with a
// session: never a post from a webhook or one marked as a bot's.
func (p *Plugin) noteSeenPost(c *plugin.Context, post *model.Post) {
	if c == nil || c.SessionId == "" || post == nil {
		return
	}
	if propSaysTrue(post.GetProp(model.PostPropsFromWebhook)) || propSaysTrue(post.GetProp(model.PostPropsFromBot)) {
		return
	}

	p.noteSeen(post.UserId)
}

func propSaysTrue(value any) bool {
	switch v := value.(type) {
	case string:
		return v == "true"
	case bool:
		return v
	default:
		return false
	}
}

// noteSeenRequest notes somebody who asked this plugin something from their
// own interactive session. Whether a session is one is asked of Mattermost
// once per session, and only while either setting is on.
func (p *Plugin) noteSeenRequest(c *plugin.Context, userID string) {
	if c == nil || c.SessionId == "" || userID == "" || !p.getConfiguration().notesLastSeen() {
		return
	}

	s := p.lastSeen()
	s.lock.Lock()
	owner, known := s.sessions[c.SessionId]
	s.lock.Unlock()

	if !known {
		owner = p.interactiveOwner(c.SessionId)

		s.lock.Lock()
		if len(s.sessions) >= maxSeenSessions {
			s.sessions = map[string]string{}
		}
		s.sessions[c.SessionId] = owner
		s.lock.Unlock()
	}

	if owner != "" && owner == userID {
		p.noteSeen(userID)
	}
}

// interactiveOwner is whose a session is, while it is somebody's own web,
// desktop or phone session, and "" for an integration (a bot, a personal
// access token or an OAuth app) or a session Mattermost does not know.
func (p *Plugin) interactiveOwner(sessionID string) string {
	session, appErr := p.API.GetSession(sessionID)
	if appErr != nil || session == nil || session.IsIntegration() {
		return ""
	}

	return session.UserId
}

// forgetSeen deletes what was kept about somebody who was deactivated,
// whatever the setting says, and lets go of everything this node holds
// about them. Another node may still hold them in memory; its flush asks
// Mattermost before it writes, and writes nothing for a deactivated account.
func (p *Plugin) forgetSeen(userID string) {
	if userID == "" {
		return
	}

	s := p.lastSeen()
	s.lock.Lock()
	delete(s.people, userID)
	delete(s.bots, userID)
	for sessionID, owner := range s.sessions {
		if owner == userID {
			delete(s.sessions, sessionID)
		}
	}
	s.lock.Unlock()

	p.deleteSeen(userID)
}

// letGoOfLastSeen drops what this node holds in memory, written or not,
// connections included: both settings are off. The store keeps what it has.
func (p *Plugin) letGoOfLastSeen() {
	s := p.lastSeen()
	s.lock.Lock()
	s.people = map[string]*seenEntry{}
	s.sessions = map[string]string{}
	s.lock.Unlock()
}

// seenDue is an entry the flush writes, or only checks.
type seenDue struct {
	userID    string
	at        int64
	checkOnly bool
	letGo     bool // checked, then let go of while still quiet
}

// flushLastSeen writes what changed: from the poll, at most once every five
// minutes a person; with all, when the plugin stops, whatever is left. People
// with a connection open are written as now. Before each write Mattermost is
// asked who the person is: a bot (remembered, so the hooks skip it from then
// on) or a deactivated or unknown account is dropped and never written, and
// what the store holds for it is deleted. After each write it is asked
// again, and a time written for an account deactivated in between is
// deleted. When that second answer does not come, the account is asked about
// again at the next poll, without writing. Somebody written, closed and quiet
// for five minutes is let go after one more check. With both settings off
// this node's memory is let go and nothing is written.
func (p *Plugin) flushLastSeen(all bool) {
	s := p.lastSeen()

	if !p.getConfiguration().notesLastSeen() {
		p.letGoOfLastSeen()

		return
	}

	now := s.now()
	var due []seenDue

	s.lock.Lock()
	for userID, entry := range s.people {
		if len(entry.conns) > 0 {
			s.noteLocked(userID, now)
		}

		recent := !entry.writtenAt.IsZero() && now.Sub(entry.writtenAt) < seenWriteEvery
		quiet := !entry.dirty && len(entry.conns) == 0 && !recent
		switch {
		case entry.dirty && (all || !recent):
			due = append(due, seenDue{userID: userID, at: entry.at})
		case entry.unsure || quiet:
			// Written, closed and quiet: the store has it, and it is let go
			// once Mattermost says the account is still active.
			due = append(due, seenDue{userID: userID, checkOnly: true, letGo: quiet})
		}
	}
	s.lock.Unlock()

	for _, d := range due {
		drop, unread := p.seenNotAPerson(d.userID)
		if drop {
			continue
		}

		if d.checkOnly {
			if unread == nil {
				s.lock.Lock()
				if entry := s.people[d.userID]; entry != nil {
					entry.unsure = false
					if d.letGo && !entry.dirty && len(entry.conns) == 0 {
						delete(s.people, d.userID)
					}
				}
				s.lock.Unlock()
			} else {
				p.API.LogWarn(seenUncheckedLog, "error", unread.Error())
			}

			continue
		}

		var err, unchecked error
		if unread == nil {
			err = p.writeSeen(d.userID, d.at)
			if err == nil {
				var gone bool
				gone, unchecked = p.seenGoneSinceWritten(d.userID)
				if gone {
					continue
				}
			}
		} else {
			err = unread
		}

		s.lock.Lock()
		entry := s.people[d.userID]
		if entry == nil && unchecked != nil {
			// A hook let go of the entry in between: it is kept for the check.
			entry = s.entryLocked(d.userID)
			entry.at = d.at
		}
		if entry != nil {
			entry.writtenAt = now
			entry.unsure = unchecked != nil
			if err == nil && entry.at <= d.at {
				entry.dirty = false
			}
		}
		s.lock.Unlock()

		if err != nil {
			p.API.LogWarn("Could not keep when somebody was last on; it is tried again later", "error", err.Error())
		}
		if unchecked != nil {
			p.API.LogWarn(seenUncheckedLog, "error", unchecked.Error())
		}
	}
}

// seenUncheckedLog is logged when whether somebody's account is still
// active could not be read after their time was written.
const seenUncheckedLog = "Could not check whether somebody last on is still active; it is checked again at the next poll"

// seenNotAPerson is whether somebody's entry is dropped rather than written:
// a bot, found out once and remembered, or an account deactivated or gone,
// asked of Mattermost at every write, so that a deactivation on any node is
// never undone by what this node still holds. What the store holds for an
// account Mattermost answers is deactivated, gone or a bot is deleted, as the
// hook deletes it, in case a node wrote it while its account cache still
// said active. An account that could not be read is kept, unwritten, for a
// later flush, with the reason.
func (p *Plugin) seenNotAPerson(userID string) (drop bool, unread error) {
	s := p.lastSeen()

	s.lock.Lock()
	bot := s.bots[userID]
	s.lock.Unlock()

	if !bot {
		user, appErr := p.API.GetUser(userID)
		switch {
		case appErr != nil && appErr.StatusCode == http.StatusNotFound:
			drop = true
		case appErr != nil:
			return false, appErr
		case user == nil:
			return false, errors.New("no account came back for a person last seen")
		default:
			drop = user.IsBot || user.DeleteAt != 0

			if user.IsBot {
				s.lock.Lock()
				if len(s.bots) >= maxSeenSessions {
					s.bots = map[string]bool{}
				}
				s.bots[userID] = true
				s.lock.Unlock()
			}
		}
	}

	if drop {
		s.lock.Lock()
		delete(s.people, userID)
		s.lock.Unlock()

		if !bot {
			p.deleteSeen(userID)
		}
	}

	return drop, nil
}

// seenGoneSinceWritten asks Mattermost once more, after a write, whether
// the account is still a person's. A deactivation that lands between the
// check and the write runs its hook's delete before the write; the time just
// written is then deleted, by seenNotAPerson, and the entry let go. When the
// account cannot be read, unchecked says why, and the next poll asks again.
func (p *Plugin) seenGoneSinceWritten(userID string) (gone bool, unchecked error) {
	drop, unread := p.seenNotAPerson(userID)
	if unread != nil {
		return false, unread
	}

	return drop, nil
}

// deleteSeen deletes what the store holds for somebody.
func (p *Plugin) deleteSeen(userID string) {
	if appErr := p.API.KVDelete(kvSeenPrefix + userID); appErr != nil {
		p.API.LogWarn("Could not delete when a deactivated person was last on", "error", appErr.Error())
	}
}

// storedSeen is what the store holds for somebody: 0 for nothing, and the
// bytes as read, for a compare-and-set.
func (p *Plugin) storedSeen(userID string) (int64, []byte, *model.AppError) {
	raw, appErr := p.API.KVGet(kvSeenPrefix + userID)
	if appErr != nil {
		return 0, nil, appErr
	}
	if len(raw) == 0 {
		return 0, nil, nil
	}

	at, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil || at < 0 {
		return 0, raw, nil
	}

	return at, raw, nil
}

// writeSeen keeps at for somebody, unless the store already holds a time as
// new or newer: whichever node wrote the newest wins.
func (p *Plugin) writeSeen(userID string, at int64) error {
	for try := 0; try < seenWriteTries; try++ {
		stored, raw, appErr := p.storedSeen(userID)
		if appErr != nil {
			return appErr
		}
		if stored >= at {
			return nil
		}

		written, appErr := p.API.KVCompareAndSet(kvSeenPrefix+userID, raw, []byte(strconv.FormatInt(at, 10)))
		if appErr != nil {
			return appErr
		}
		if written {
			return nil
		}
	}

	return nil
}

// seenResponse is GET /api/v1/people/seen's answer: somebody's id, and when
// they were last on, in Unix milliseconds rounded down to the minute; 0 when
// they have not been seen since the setting was turned on, or are a bot or a
// deactivated account.
type seenResponse struct {
	ID   string `json:"id"`
	Seen int64  `json:"seen"`
}

// seenAnswers is whether GET /api/v1/people/seen answers somebody, as
// /access tells them: not to a guest, and not when who they are could not be
// read just now.
func (p *Plugin) seenAnswers(userID string) bool {
	user, appErr := p.API.GetUser(userID)

	return appErr == nil && user != nil && !user.IsGuest()
}

// handlePeopleSeen answers GET /api/v1/people/seen?id=: for anybody signed in
// who is not a guest, while the setting is on.
func (p *Plugin) handlePeopleSeen(w http.ResponseWriter, r *http.Request, callerID string) {
	w.Header().Set("Cache-Control", "no-store")

	if !p.getConfiguration().LastSeen {
		writeError(w, http.StatusConflict, seenOffText)
		return
	}

	caller, appErr := p.API.GetUser(callerID)
	if appErr != nil || caller == nil {
		writeCodedError(w, http.StatusServiceUnavailable, seenStoreText, accessCodeStore)
		return
	}
	if caller.IsGuest() {
		writeError(w, http.StatusForbidden, seenGuestText)
		return
	}

	id := r.URL.Query().Get("id")
	if !model.IsValidId(id) {
		writeError(w, http.StatusBadRequest, seenIDText)
		return
	}

	answer := seenResponse{ID: id}

	user, appErr := p.API.GetUser(id)
	switch {
	case appErr != nil && appErr.StatusCode == http.StatusNotFound:
		writeJSON(w, http.StatusOK, answer)
		return
	case appErr != nil || user == nil:
		writeCodedError(w, http.StatusServiceUnavailable, seenStoreText, accessCodeStore)
		return
	case user.IsBot || user.DeleteAt != 0:
		writeJSON(w, http.StatusOK, answer)
		return
	}

	if answer.Seen, appErr = p.newestSeen(id); appErr != nil {
		writeCodedError(w, http.StatusServiceUnavailable, seenStoreText, accessCodeStore)
		return
	}
	writeJSON(w, http.StatusOK, answer)
}

// newestSeen is when somebody was last seen, as far as the store and this
// node know: now while a connection of theirs is open here, 0 for never.
func (p *Plugin) newestSeen(userID string) (int64, *model.AppError) {
	seen, _, appErr := p.storedSeen(userID)
	if appErr != nil {
		return 0, appErr
	}

	s := p.lastSeen()
	s.lock.Lock()
	defer s.lock.Unlock()

	if entry := s.people[userID]; entry != nil {
		seen = max(seen, entry.at)
		if len(entry.conns) > 0 {
			seen = max(seen, seenMinute(s.now()))
		}
	}

	return seen, nil
}
