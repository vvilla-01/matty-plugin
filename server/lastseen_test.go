package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// Last seen (lastseen.go): what counts, what is written and when, and who may
// ask. Everything goes through the hooks and ServeHTTP as Mattermost calls
// them, on the access scene's store, with a clock that only moves when a
// test moves it.

// People with ids as Mattermost makes them, which is what /people/seen takes.
const (
	seenAlice = "seenalice00000000000000001"
	seenBob   = "seenbob0000000000000000001"
	seenCarol = "seencarol00000000000000001" // a guest
	seenErin  = "seenerin00000000000000001x" // deactivated
	seenBot   = "seenbot0000000000000000001"
)

type seenScene struct {
	*accessScene

	sessionsLock sync.Mutex
	sessions     map[string]*model.Session
	sessionReads map[string]int
}

func newSeenScene(t *testing.T, on bool) *seenScene {
	t.Helper()

	s := &seenScene{accessScene: newAccessScene(t), sessions: map[string]*model.Session{}, sessionReads: map[string]int{}}

	s.lock.Lock()
	s.users[seenAlice] = &model.User{Id: seenAlice, Username: "alice", Roles: model.SystemUserRoleId}
	s.users[seenBob] = &model.User{Id: seenBob, Username: "bob2", Roles: model.SystemUserRoleId}
	s.users[seenCarol] = &model.User{Id: seenCarol, Username: "carol", Roles: model.SystemGuestRoleId}
	s.users[seenErin] = &model.User{Id: seenErin, Username: "erin2", Roles: model.SystemUserRoleId, DeleteAt: 1}
	s.users[seenBot] = &model.User{Id: seenBot, Username: "seenbot", IsBot: true, Roles: model.SystemUserRoleId}
	s.lock.Unlock()

	s.api.On("GetSession", mock.Anything).Return(func(id string) (*model.Session, *model.AppError) {
		s.sessionsLock.Lock()
		defer s.sessionsLock.Unlock()

		s.sessionReads[id]++
		session, known := s.sessions[id]
		if !known {
			return nil, model.NewAppError("GetSession", "app.session.missing", nil, "", http.StatusNotFound)
		}
		copied := *session

		return &copied, nil
	}).Maybe()
	s.api.On("LogWarn", mock.Anything, mock.Anything, mock.Anything).Return().Maybe()

	cfg := s.p.getConfiguration().Clone()
	cfg.LastSeen = on
	s.p.setConfiguration(cfg)

	s.p.lastSeen().now = func() time.Time {
		s.lock.Lock()
		defer s.lock.Unlock()

		return s.now
	}

	return s
}

func (s *seenScene) session(id, userID string, props map[string]string) {
	s.sessionsLock.Lock()
	defer s.sessionsLock.Unlock()

	s.sessions[id] = &model.Session{Id: id, UserId: userID, Props: props}
}

func (s *seenScene) clock() time.Time {
	s.lock.Lock()
	defer s.lock.Unlock()

	return s.now
}

func (s *seenScene) setOn(on bool) {
	cfg := s.p.getConfiguration().Clone()
	cfg.LastSeen = on
	s.p.setConfiguration(cfg)
}

// stored is what the store holds for somebody, 0 for nothing.
func (s *seenScene) stored(t *testing.T, userID string) int64 {
	t.Helper()

	raw := s.kv(kvSeenPrefix + userID)
	if len(raw) == 0 {
		return 0
	}
	at, err := strconv.ParseInt(string(raw), 10, 64)
	require.NoError(t, err)

	return at
}

func (s *seenScene) writesOf(userID string) int {
	s.faults.lock.Lock()
	defer s.faults.lock.Unlock()

	return s.faults.writes[kvSeenPrefix+userID]
}

// asked is /people/seen as the caller asks it.
func (s *seenScene) asked(caller, id string) *httptest.ResponseRecorder {
	return s.serve(http.MethodGet, "/api/v1/people/seen?id="+id, caller, "", nil)
}

func (s *seenScene) seenOf(t *testing.T, id string) int64 {
	t.Helper()

	response := s.asked(sceneLocked, id)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Equal(t, "no-store", response.Header().Get("Cache-Control"))

	var answer seenResponse
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &answer))
	require.Equal(t, id, answer.ID)

	return answer.Seen
}

func (s *seenScene) flush(all bool) {
	s.p.flushLastSeen(all)
}

func minuteOf(at time.Time) int64 {
	return at.UnixMilli() / 60000 * 60000
}

func seenPost(userID string) *model.Post {
	return &model.Post{Id: model.NewId(), UserId: userID, ChannelId: "chan-1", Message: "hello"}
}

// Off, which it is until an admin turns it on: nothing is noted by anything
// that would count, nothing is written, /access says nothing, and the route
// refuses with its sentence.
func TestLastSeenIsOffUntilAnAdminTurnsItOn(t *testing.T) {
	require.False(t, manifestDefaults(t)["LastSeen"].(bool))

	s := newSeenScene(t, false)
	s.session("sess-alice", seenAlice, nil)

	s.p.OnWebSocketConnect("conn-1", seenAlice)
	s.p.MessageHasBeenPosted(&plugin.Context{SessionId: "sess-alice"}, seenPost(seenAlice))
	s.p.ReactionHasBeenAdded(&plugin.Context{SessionId: "sess-alice"}, &model.Reaction{UserId: seenAlice, PostId: "p1", EmojiName: "smile"})
	s.p.UserHasLoggedIn(&plugin.Context{}, &model.User{Id: seenAlice})
	request := httptest.NewRequest(http.MethodGet, "/api/v1/access", nil)
	request.Header.Set("Mattermost-User-Id", seenAlice)
	s.p.ServeHTTP(&plugin.Context{SessionId: "sess-alice"}, httptest.NewRecorder(), request)
	s.flush(true)

	require.Zero(t, s.writesOf(seenAlice))
	require.Empty(t, s.kv(kvSeenPrefix+seenAlice))
	require.Empty(t, s.p.lastSeen().people)
	require.Zero(t, s.sessionReads["sess-alice"], "not even a session is looked up")

	access := s.serve(http.MethodGet, "/api/v1/access", sceneLocked, "", nil)
	require.NotContains(t, access.Body.String(), "lastSeen")

	refused := s.asked(sceneLocked, seenAlice)
	requireRefused(t, refused, http.StatusConflict, codeConflict, "off")
	require.Equal(t, "Last seen is off on this server.", codedError(t, refused).Error)
	require.Equal(t, "no-store", refused.Header().Get("Cache-Control"))

	// On: /access says so.
	s.setOn(true)
	access = s.serve(http.MethodGet, "/api/v1/access", sceneLocked, "", nil)
	require.Contains(t, access.Body.String(), `"lastSeen":true`)

	// Turned off again, what this node held goes and nothing is written;
	// what the store kept stays, unanswered.
	s.p.MessageHasBeenPosted(&plugin.Context{SessionId: "sess-alice"}, seenPost(seenAlice))
	s.flush(true)
	kept := s.stored(t, seenAlice)
	require.Positive(t, kept)
	s.p.MessageHasBeenPosted(&plugin.Context{SessionId: "sess-alice"}, seenPost(seenAlice))
	s.setOn(false)
	s.flush(true)
	require.Empty(t, s.p.lastSeen().people)
	require.Equal(t, kept, s.stored(t, seenAlice))
	requireRefused(t, s.asked(sceneLocked, seenAlice), http.StatusConflict, codeConflict, "off again")
}

// Every signal that counts updates this node's memory only; the poll writes
// what changed, at most once every five minutes a person, and a flush on
// stopping writes whatever is left. No hook writes the store.
func TestLastSeenIsWrittenByThePollAtMostEveryFiveMinutes(t *testing.T) {
	s := newSeenScene(t, true)
	s.session("sess-alice", seenAlice, nil)
	start := s.clock()

	s.p.MessageHasBeenPosted(&plugin.Context{SessionId: "sess-alice"}, seenPost(seenAlice))
	require.Zero(t, s.writesOf(seenAlice), "a post never writes the store")
	require.Equal(t, minuteOf(start), s.seenOf(t, seenAlice), "from this node's memory, to the minute")

	s.flush(false)
	require.Equal(t, 1, s.writesOf(seenAlice))
	require.Equal(t, minuteOf(start), s.stored(t, seenAlice))

	// Each of these counts, a minute apart, and none writes.
	signals := []func(){
		func() {
			s.p.ReactionHasBeenAdded(&plugin.Context{SessionId: "sess-alice"}, &model.Reaction{UserId: seenAlice, PostId: "p1", EmojiName: "smile"})
		},
		func() { s.p.UserHasLoggedIn(&plugin.Context{}, &model.User{Id: seenAlice}) },
		func() {
			request := httptest.NewRequest(http.MethodGet, "/api/v1/access", nil)
			request.Header.Set("Mattermost-User-Id", seenAlice)
			s.p.ServeHTTP(&plugin.Context{SessionId: "sess-alice"}, httptest.NewRecorder(), request)
		},
		func() {
			s.p.OnWebSocketConnect("conn-1", seenAlice)
			s.p.OnWebSocketDisconnect("conn-1", seenAlice)
		},
	}
	for i, signal := range signals {
		s.advance(time.Minute)
		signal()
		require.Equal(t, minuteOf(s.clock()), s.seenOf(t, seenAlice), "signal %d", i)
		s.flush(false)
		require.Equal(t, 1, s.writesOf(seenAlice), "within five minutes of the last write: signal %d", i)
	}

	// Five minutes after the first write, the poll writes the newest.
	s.advance(time.Minute)
	s.flush(false)
	require.Equal(t, 2, s.writesOf(seenAlice))
	require.Equal(t, minuteOf(start.Add(4*time.Minute)), s.stored(t, seenAlice))

	// Nothing new: nothing written, however often the poll runs.
	for i := 0; i < 30; i++ {
		s.advance(time.Minute)
		s.flush(false)
	}
	require.Equal(t, 2, s.writesOf(seenAlice))

	// What is still unwritten when the plugin stops is written then.
	s.p.MessageHasBeenPosted(&plugin.Context{SessionId: "sess-alice"}, seenPost(seenAlice))
	s.advance(time.Minute)
	s.p.MessageHasBeenPosted(&plugin.Context{SessionId: "sess-alice"}, seenPost(seenAlice))
	s.flush(false)
	require.Equal(t, 3, s.writesOf(seenAlice))
	s.advance(time.Minute)
	s.p.MessageHasBeenPosted(&plugin.Context{SessionId: "sess-alice"}, seenPost(seenAlice))
	s.flush(true)
	require.Equal(t, 4, s.writesOf(seenAlice))
	require.Equal(t, minuteOf(s.clock()), s.stored(t, seenAlice))

	// And the stop's flush is what OnDeactivate runs.
	source, err := os.ReadFile("plugin.go")
	require.NoError(t, err)
	stop := string(source)[strings.Index(string(source), "func (p *Plugin) stopUsual()"):]
	require.Contains(t, stop[:strings.Index(stop, "\n}\n")], "p.flushLastSeen(true)")
	tick, err := os.ReadFile("poller.go")
	require.NoError(t, err)
	at := strings.Index(string(tick), "func (p *Plugin) tick(")
	require.Contains(t, string(tick)[at:at+400], "p.flushLastSeen(false)")
}

// Somebody with a connection open is seen now, however long ago it opened,
// and the poll keeps writing that while it stays open; a disconnect notes
// its own time. Two connections need two disconnects, and a disconnect
// never takes the count below none.
func TestAnOpenConnectionIsSeenNow(t *testing.T) {
	s := newSeenScene(t, true)
	opened := s.clock()

	s.p.OnWebSocketConnect("conn-1", seenAlice)
	s.p.OnWebSocketConnect("conn-2", seenAlice)
	s.flush(false)
	require.Equal(t, minuteOf(opened), s.stored(t, seenAlice))

	s.advance(72 * time.Hour)
	require.Equal(t, minuteOf(s.clock()), s.seenOf(t, seenAlice), "three days later, still connected: now")
	s.flush(false)
	require.Equal(t, minuteOf(s.clock()), s.stored(t, seenAlice), "and the poll writes it for the other nodes")

	s.advance(10 * time.Minute)
	s.p.OnWebSocketDisconnect("conn-1", seenAlice)
	s.advance(10 * time.Minute)
	require.Equal(t, minuteOf(s.clock()), s.seenOf(t, seenAlice), "one connection is still open")

	s.p.OnWebSocketDisconnect("conn-2", seenAlice)
	closed := s.clock()
	s.advance(2 * time.Hour)
	require.Equal(t, minuteOf(closed), s.seenOf(t, seenAlice), "the last one closed then")

	s.p.OnWebSocketDisconnect("conn-3", seenAlice)
	s.p.OnWebSocketDisconnect("conn-4", seenAlice)
	s.p.OnWebSocketConnect("conn-5", seenAlice)
	s.advance(time.Hour)
	require.Equal(t, minuteOf(s.clock()), s.seenOf(t, seenAlice), "never below none: one connect is open again")
}

// Integrations are not the person: a post with no session, from a webhook or
// marked as a bot's, and a request from a personal access token or an OAuth
// app, count for nothing. Whether a session is interactive is asked once.
func TestOnlyThePersonThemselvesCounts(t *testing.T) {
	s := newSeenScene(t, true)
	s.session("sess-alice", seenAlice, nil)
	s.session("sess-token", seenBob, map[string]string{model.SessionPropType: model.SessionTypeUserAccessToken})
	s.session("sess-oauth", seenBob, nil)
	s.sessions["sess-oauth"].IsOAuth = true

	s.p.MessageHasBeenPosted(&plugin.Context{}, seenPost(seenBob))
	s.p.MessageHasBeenPosted(nil, seenPost(seenBob))
	webhook := seenPost(seenBob)
	webhook.AddProp(model.PostPropsFromWebhook, "true")
	s.p.MessageHasBeenPosted(&plugin.Context{SessionId: "sess-alice"}, webhook)
	bot := seenPost(seenBob)
	bot.AddProp(model.PostPropsFromBot, "true")
	s.p.MessageHasBeenPosted(&plugin.Context{SessionId: "sess-alice"}, bot)
	s.p.ReactionHasBeenAdded(&plugin.Context{}, &model.Reaction{UserId: seenBob, PostId: "p1", EmojiName: "smile"})
	s.p.UserHasLoggedIn(&plugin.Context{}, &model.User{Id: seenBot, IsBot: true})

	for _, session := range []string{"sess-token", "sess-oauth", "sess-token", "sess-unknown"} {
		request := httptest.NewRequest(http.MethodGet, "/api/v1/access", nil)
		request.Header.Set("Mattermost-User-Id", seenBob)
		s.p.ServeHTTP(&plugin.Context{SessionId: session}, httptest.NewRecorder(), request)
	}
	require.Zero(t, s.seenOf(t, seenBob))
	require.Zero(t, s.seenOf(t, seenBot))
	require.Equal(t, 1, s.sessionReads["sess-token"], "asked once a session")

	// A session that is somebody else's is not the caller's.
	request := httptest.NewRequest(http.MethodGet, "/api/v1/access", nil)
	request.Header.Set("Mattermost-User-Id", seenBob)
	s.p.ServeHTTP(&plugin.Context{SessionId: "sess-alice"}, httptest.NewRecorder(), request)
	require.Zero(t, s.seenOf(t, seenBob))

	for i := 0; i < 3; i++ {
		request := httptest.NewRequest(http.MethodGet, "/api/v1/access", nil)
		request.Header.Set("Mattermost-User-Id", seenAlice)
		s.p.ServeHTTP(&plugin.Context{SessionId: "sess-alice"}, httptest.NewRecorder(), request)
	}
	require.Equal(t, minuteOf(s.clock()), s.seenOf(t, seenAlice))
	require.Equal(t, 1, s.sessionReads["sess-alice"])
}

// Bots are found out once each, when the poll would write them, and dropped
// there: never written, never answered.
func TestBotsAreNeverNoted(t *testing.T) {
	s := newSeenScene(t, true)

	s.p.OnWebSocketConnect("conn-bot", seenBot)
	s.p.OnWebSocketConnect("conn-alice", seenAlice)
	s.flush(false)
	require.Empty(t, s.kv(kvSeenPrefix+seenBot))
	require.Positive(t, s.stored(t, seenAlice))
	require.NotContains(t, s.p.lastSeen().people, seenBot)

	s.p.OnWebSocketDisconnect("conn-bot", seenBot)
	s.p.OnWebSocketConnect("conn-bot", seenBot)
	s.advance(10 * time.Minute)
	s.flush(false)
	require.Empty(t, s.kv(kvSeenPrefix+seenBot))

	asked := 0
	for _, call := range s.api.Calls {
		if call.Method == "GetUser" && call.Arguments[0] == seenBot {
			asked++
		}
	}
	require.Equal(t, 1, asked, "whether somebody is a bot is asked once")

	// Asked about, a bot is never seen, whatever the store says.
	s.setKV(kvSeenPrefix+seenBot, []byte("1790000000000"))
	require.Zero(t, s.seenOf(t, seenBot))
}

// Newest wins: a node never writes over a newer time another node wrote,
// also when the other node's write lands between this one's read and write.
func TestTheNewestSeenTimeWins(t *testing.T) {
	s := newSeenScene(t, true)
	now := s.clock()
	later := minuteOf(now.Add(time.Hour))

	s.setKV(kvSeenPrefix+seenAlice, []byte(strconv.FormatInt(later, 10)))
	s.p.OnWebSocketConnect("conn-1", seenAlice)
	s.p.OnWebSocketDisconnect("conn-1", seenAlice)
	s.flush(false)
	require.Equal(t, later, s.stored(t, seenAlice), "the other node's newer time stays")
	require.Equal(t, later, s.seenOf(t, seenAlice), "and is the answer")

	// Another node writes a newer time in the moment between this node's
	// read and its write: this node reads again and leaves it.
	s.setKV(kvSeenPrefix+seenBob, []byte(strconv.FormatInt(minuteOf(now.Add(-time.Hour)), 10)))
	s.faults.lock.Lock()
	s.faults.interfere = func(key string, store map[string][]byte) {
		if key == kvSeenPrefix+seenBob {
			store[key] = []byte(strconv.FormatInt(later, 10))
		}
	}
	s.faults.lock.Unlock()
	s.p.OnWebSocketConnect("conn-2", seenBob)
	s.p.OnWebSocketDisconnect("conn-2", seenBob)
	s.flush(false)
	require.Equal(t, later, s.stored(t, seenBob))

	// An older one is written over.
	s.faults.lock.Lock()
	s.faults.interfere = nil
	s.faults.lock.Unlock()
	s.advance(2 * time.Hour)
	s.p.OnWebSocketConnect("conn-3", seenBob)
	s.p.OnWebSocketDisconnect("conn-3", seenBob)
	s.flush(true)
	require.Equal(t, minuteOf(s.clock()), s.stored(t, seenBob))
}

// Who may ask, and about whom: anybody signed in who is not a guest; an id
// that is not one is refused; a deactivated account and a bot are never
// seen; and deactivating somebody forgets what was kept.
func TestWhoMayAskWhenSomebodyWasSeen(t *testing.T) {
	s := newSeenScene(t, true)

	requireRefused(t, s.asked(seenCarol, seenAlice), http.StatusForbidden, codeForbidden, "a guest")
	requireRefused(t, s.asked(sceneLocked, "not-an-id"), http.StatusBadRequest, codeBadRequest, "not an id")
	requireRefused(t, s.asked(sceneLocked, ""), http.StatusBadRequest, codeBadRequest, "no id")
	require.Equal(t, http.StatusMethodNotAllowed, s.serve(http.MethodPost, "/api/v1/people/seen?id="+seenAlice, sceneLinked, "", nil).Code)

	// Somebody never seen since it was on, and somebody nobody has.
	require.Zero(t, s.seenOf(t, seenAlice))
	require.Zero(t, s.seenOf(t, model.NewId()))

	// The locked, the let-in and the linked may all ask: it is open.
	for _, caller := range sceneCallers {
		require.Equal(t, http.StatusOK, s.asked(caller, seenAlice).Code, caller)
	}

	// A deactivated account: nothing, and deactivating deletes the key.
	s.setKV(kvSeenPrefix+seenErin, []byte("1790000000000"))
	require.Zero(t, s.seenOf(t, seenErin))
	s.p.OnWebSocketConnect("conn-1", seenAlice)
	s.flush(true)
	require.Positive(t, s.stored(t, seenAlice))
	s.p.UserHasBeenDeactivated(&plugin.Context{}, &model.User{Id: seenAlice})
	require.Empty(t, s.kv(kvSeenPrefix+seenAlice))
	require.NotContains(t, s.p.lastSeen().people, seenAlice)

	// Deleting works whatever the setting says.
	s.setOn(false)
	s.setKV(kvSeenPrefix+seenBob, []byte("1790000000000"))
	s.p.UserHasBeenDeactivated(&plugin.Context{}, &model.User{Id: seenBob})
	require.Empty(t, s.kv(kvSeenPrefix+seenBob))
}

// otherNode is a second node over the same store and the same Mattermost:
// it reads the scene's people and clock.
func (s *seenScene) otherNode(t *testing.T) *seenScene {
	t.Helper()

	other := &seenScene{accessScene: newAccessSceneOn(t, s.store, s.faults), sessions: s.sessions, sessionReads: map[string]int{}}

	s.lock.Lock()
	users := make(map[string]*model.User, len(s.users))
	for id, user := range s.users {
		users[id] = user
	}
	s.lock.Unlock()
	other.lock.Lock()
	other.users = users
	other.lock.Unlock()

	other.api.On("GetSession", mock.Anything).Return(nil, model.NewAppError("GetSession", "app.session.missing", nil, "", http.StatusNotFound)).Maybe()
	other.api.On("LogWarn", mock.Anything, mock.Anything, mock.Anything).Return().Maybe()
	other.setOn(s.p.getConfiguration().LastSeen)
	other.p.lastSeen().now = s.clock

	return other
}

// deactivate is Mattermost deactivating somebody, as every node's GetUser
// then answers it, and the hook as it runs on this node.
func (s *seenScene) deactivate(userID string, nodes ...*seenScene) {
	for _, node := range append([]*seenScene{s}, nodes...) {
		node.lock.Lock()
		copied := *node.users[userID]
		copied.DeleteAt = 1
		node.users[userID] = &copied
		node.lock.Unlock()
	}

	s.p.UserHasBeenDeactivated(&plugin.Context{}, &model.User{Id: userID, DeleteAt: 1})
}

func (s *seenScene) userReads(userID string) int {
	asked := 0
	for _, call := range s.api.Calls {
		if call.Method == "GetUser" && call.Arguments[0] == userID {
			asked++
		}
	}

	return asked
}

// Deactivating somebody deletes their time for good: nothing that this
// node or another one still holds about them, and nothing that comes in
// after the hook (their socket closing, a request in flight), writes it
// back. Each write asks Mattermost who the person is, before and after, so
// twice every five minutes a person on each node.
func TestDeactivatingSomebodyIsNeverWrittenBack(t *testing.T) {
	s := newSeenScene(t, true)
	other := s.otherNode(t)
	s.session("sess-alice", seenAlice, nil)

	s.p.OnWebSocketConnect("conn-1", seenAlice)
	other.p.OnWebSocketConnect("conn-2", seenAlice)
	s.p.MessageHasBeenPosted(&plugin.Context{SessionId: "sess-alice"}, seenPost(seenAlice))
	s.flush(false)
	other.flush(false)
	require.Equal(t, minuteOf(s.clock()), s.stored(t, seenAlice))

	s.advance(time.Minute)
	s.deactivate(seenAlice, other)
	require.Empty(t, s.kv(kvSeenPrefix+seenAlice))
	require.NotContains(t, s.p.lastSeen().people, seenAlice)

	// After the hook: her socket here closes, a request from her session
	// lands, and the other node still has her connection open.
	s.advance(time.Minute)
	s.p.OnWebSocketDisconnect("conn-1", seenAlice)
	s.p.MessageHasBeenPosted(&plugin.Context{SessionId: "sess-alice"}, seenPost(seenAlice))
	for i := 0; i < 4; i++ {
		s.advance(6 * time.Minute)
		s.flush(false)
		other.flush(false)
		require.Empty(t, s.kv(kvSeenPrefix+seenAlice), "written back after %d polls", i+1)
	}
	s.flush(true)
	other.flush(true)
	require.Empty(t, s.kv(kvSeenPrefix+seenAlice), "written back on stopping")
	require.NotContains(t, s.p.lastSeen().people, seenAlice)
	require.NotContains(t, other.p.lastSeen().people, seenAlice)
	require.Zero(t, s.seenOf(t, seenAlice))

	// Somebody connected for an hour, polled every minute: Mattermost is
	// asked who they are twice a write, which is once every five minutes.
	before := other.userReads(seenBob)
	other.p.OnWebSocketConnect("conn-3", seenBob)
	for i := 0; i < 60; i++ {
		s.advance(time.Minute)
		other.flush(false)
	}
	writes := other.writesOf(seenBob)
	require.Equal(t, 12, writes)
	require.Equal(t, 2*writes, other.userReads(seenBob)-before)
}

// saveLastSeen is an admin saving the settings with the switch as given,
// through OnConfigurationChange as Mattermost calls it.
func (s *seenScene) saveLastSeen(t *testing.T, on bool) {
	t.Helper()
	restoreNameRule(t)

	s.api.On("GetUnsanitizedConfig").Return(&model.Config{PluginSettings: model.PluginSettings{Plugins: map[string]map[string]any{
		manifestID: {"lastseen": true},
	}}}).Maybe()
	s.api.On("LoadPluginConfiguration", mock.Anything).Unset()
	s.api.On("LoadPluginConfiguration", mock.Anything).Run(func(args mock.Arguments) {
		cfg, ok := args.Get(0).(*configuration)
		require.True(t, ok)
		cfg.LastSeen = on
	}).Return(nil)

	require.NoError(t, s.p.OnConfigurationChange())
	require.Equal(t, on, s.p.getConfiguration().LastSeen)
}

// Connections are counted by their id: one seen opening twice is open once,
// one closing that this node never saw open changes nothing, and turning the
// setting off lets go of this node's memory at once, so switching it off and
// on again before a poll never leaves a connection counted that has closed.
func TestEachConnectionIsCountedOnce(t *testing.T) {
	s := newSeenScene(t, true)

	// Opened twice, closed once: closed.
	s.p.OnWebSocketConnect("conn-1", seenAlice)
	s.p.OnWebSocketConnect("conn-1", seenAlice)
	s.advance(time.Minute)
	s.p.OnWebSocketDisconnect("conn-1", seenAlice)
	closed := s.clock()
	s.advance(time.Hour)
	require.Equal(t, minuteOf(closed), s.seenOf(t, seenAlice))

	// Closing what this node never saw open: nothing.
	s.p.OnWebSocketDisconnect("conn-9", seenBob)
	require.NotContains(t, s.p.lastSeen().people, seenBob)
	require.Zero(t, s.seenOf(t, seenBob))
	s.p.OnWebSocketConnect("conn-2", seenBob)
	s.p.OnWebSocketDisconnect("conn-1", seenBob)
	s.advance(time.Hour)
	require.Equal(t, minuteOf(s.clock()), s.seenOf(t, seenBob), "another connection's id does not close conn-2")
	s.p.OnWebSocketDisconnect("conn-2", seenBob)

	// Off and on again within one poll: the connection that closed while
	// it was off is not counted.
	s.p.OnWebSocketConnect("conn-3", seenAlice)
	s.saveLastSeen(t, false)
	require.Empty(t, s.p.lastSeen().people, "let go of at once, not at the next poll")
	s.p.OnWebSocketDisconnect("conn-3", seenAlice)
	s.saveLastSeen(t, true)
	s.advance(48 * time.Hour)
	s.flush(false)
	require.NotEqual(t, minuteOf(s.clock()), s.seenOf(t, seenAlice), "closed two days ago, never now")
	require.NotContains(t, s.p.lastSeen().people, seenAlice)
}

// /access says lastSeen only to somebody GET /people/seen answers: never to
// a guest, whom it refuses, and never while the setting is off.
func TestAccessSaysLastSeenOnlyToThoseItAnswers(t *testing.T) {
	s := newSeenScene(t, true)

	for _, caller := range append([]string{seenAlice}, sceneCallers...) {
		access := s.serve(http.MethodGet, "/api/v1/access", caller, "", nil)
		require.Equal(t, http.StatusOK, access.Code, caller)
		require.Contains(t, access.Body.String(), `"lastSeen":true`, caller)
		require.Equal(t, http.StatusOK, s.asked(caller, seenBob).Code, caller)
	}

	access := s.serve(http.MethodGet, "/api/v1/access", seenCarol, "", nil)
	require.Equal(t, http.StatusOK, access.Code)
	require.NotContains(t, access.Body.String(), "lastSeen", "a guest is refused by /people/seen")
	requireRefused(t, s.asked(seenCarol, seenBob), http.StatusForbidden, codeForbidden, "a guest")

	// Who the reader is could not be read: nothing promised.
	s.lock.Lock()
	s.userFails[seenAlice] = true
	s.lock.Unlock()
	access = s.serve(http.MethodGet, "/api/v1/access", seenAlice, "", nil)
	require.Equal(t, http.StatusOK, access.Code)
	require.NotContains(t, access.Body.String(), "lastSeen")
}

// deactivateAfterNextCheck makes Mattermost deactivate somebody, and the
// hook run on this node, right after the next GetUser for them has answered
// that they are active: between a flush's check and its write.
func (s *seenScene) deactivateAfterNextCheck(t *testing.T, userID string) {
	t.Helper()

	var asked func(string) (*model.User, *model.AppError)
	for _, call := range s.api.ExpectedCalls {
		if call.Method == "GetUser" {
			answer, ok := call.ReturnArguments.Get(0).(func(string) (*model.User, *model.AppError))
			require.True(t, ok)
			asked = answer
		}
	}
	require.NotNil(t, asked)

	var once sync.Once
	s.api.On("GetUser", mock.Anything).Unset()
	s.api.On("GetUser", mock.Anything).Return(func(id string) (*model.User, *model.AppError) {
		user, appErr := asked(id)
		if id == userID {
			once.Do(func() { s.deactivate(userID) })
		}

		return user, appErr
	})
}

// A deactivation committed while a flush is between asking who somebody is
// and writing their time leaves nothing kept: the flush asks again after
// writing and deletes what it wrote.
func TestADeactivationDuringAWriteLeavesNothingKept(t *testing.T) {
	s := newSeenScene(t, true)

	s.p.OnWebSocketConnect("conn-1", seenAlice)
	s.deactivateAfterNextCheck(t, seenAlice)
	s.flush(false)
	require.Empty(t, s.kv(kvSeenPrefix+seenAlice), "kept after the hook's delete")
	require.NotContains(t, s.p.lastSeen().people, seenAlice)

	s.advance(6 * time.Minute)
	s.flush(false)
	s.flush(true)
	require.Empty(t, s.kv(kvSeenPrefix+seenAlice))
	require.Zero(t, s.seenOf(t, seenAlice))

	// Somebody who stays active is written as before.
	s.p.OnWebSocketConnect("conn-2", seenBob)
	s.flush(false)
	require.Equal(t, minuteOf(s.clock()), s.stored(t, seenBob))
}

func (s *seenScene) warned(message string) int {
	warned := 0
	for _, call := range s.api.Calls {
		if call.Method == "LogWarn" && call.Arguments[0] == message {
			warned++
		}
	}

	return warned
}

// An account Mattermost cannot read just now is not written, on a poll or
// on stopping; it stays in memory with a log line, and is tried again at the
// next write five minutes on.
func TestAnUnreadableAccountIsNotWritten(t *testing.T) {
	s := newSeenScene(t, true)
	const retried = "Could not keep when somebody was last on; it is tried again later"

	s.failUser(seenAlice, true)
	s.p.OnWebSocketConnect("conn-1", seenAlice)
	s.flush(false)
	require.Empty(t, s.kv(kvSeenPrefix+seenAlice))
	require.Zero(t, s.writesOf(seenAlice))
	require.Equal(t, 1, s.warned(retried))
	require.Contains(t, s.p.lastSeen().people, seenAlice)

	s.advance(time.Minute)
	s.flush(false)
	require.Equal(t, 1, s.warned(retried), "not asked again within five minutes")
	s.flush(true)
	s.advance(6 * time.Minute)
	s.flush(false)
	require.Empty(t, s.kv(kvSeenPrefix+seenAlice))
	require.Zero(t, s.writesOf(seenAlice))
	require.Equal(t, 3, s.warned(retried))

	s.failUser(seenAlice, false)
	s.advance(6 * time.Minute)
	s.flush(false)
	require.Equal(t, minuteOf(s.clock()), s.stored(t, seenAlice))
}

// failSecondCheck makes Mattermost answer the next check for somebody as it
// would, then run then (when given), and fail the check after it: a flush's
// check before a write answers, its check after the write fails.
func (s *seenScene) failSecondCheck(t *testing.T, userID string, then func()) {
	t.Helper()

	var asked func(string) (*model.User, *model.AppError)
	for _, call := range s.api.ExpectedCalls {
		if call.Method == "GetUser" {
			answer, ok := call.ReturnArguments.Get(0).(func(string) (*model.User, *model.AppError))
			require.True(t, ok)
			asked = answer
		}
	}
	require.NotNil(t, asked)

	var lock sync.Mutex
	checks := 0
	s.api.On("GetUser", mock.Anything).Unset()
	s.api.On("GetUser", mock.Anything).Return(func(id string) (*model.User, *model.AppError) {
		if id == userID {
			lock.Lock()
			checks++
			n := checks
			lock.Unlock()

			switch n {
			case 1:
				user, appErr := asked(id)
				if then != nil {
					then()
				}

				return user, appErr
			case 2:
				return nil, model.NewAppError("GetUser", "app.user.get.app_error", nil, "injected failure", http.StatusInternalServerError)
			}
		}

		return asked(id)
	})
}

// A write whose check afterwards cannot read the account is checked again at
// the next poll: a time written as the account was deactivated is deleted
// then, and an active person's time stays, written no more often than before.
func TestAWriteThatCouldNotBeCheckedIsCheckedAtTheNextPoll(t *testing.T) {
	s := newSeenScene(t, true)

	s.p.OnWebSocketConnect("conn-1", seenAlice)
	s.failSecondCheck(t, seenAlice, func() { s.deactivate(seenAlice) })
	s.flush(false)

	s.advance(time.Minute)
	s.flush(false)
	require.Empty(t, s.kv(kvSeenPrefix+seenAlice), "kept after the next poll")
	require.NotContains(t, s.p.lastSeen().people, seenAlice)

	s.p.OnWebSocketDisconnect("conn-1", seenAlice)
	s.advance(6 * time.Minute)
	s.flush(false)
	s.flush(true)
	require.Empty(t, s.kv(kvSeenPrefix+seenAlice))
	require.Zero(t, s.seenOf(t, seenAlice))

	// Bob stays active: his time stays, nothing is deleted, and the next
	// write is five minutes on, as for anybody.
	s.p.OnWebSocketConnect("conn-2", seenBob)
	s.failSecondCheck(t, seenBob, nil)
	s.flush(false)
	written := minuteOf(s.clock())
	require.Equal(t, written, s.stored(t, seenBob))
	for i := 0; i < 4; i++ {
		s.advance(time.Minute)
		s.flush(false)
	}
	require.Equal(t, written, s.stored(t, seenBob))
	require.Equal(t, 1, s.writesOf(seenBob))
	s.advance(time.Minute)
	s.flush(false)
	require.Equal(t, minuteOf(s.clock()), s.stored(t, seenBob))
	for _, call := range s.api.Calls {
		if call.Method == "KVDelete" {
			require.NotEqual(t, kvSeenPrefix+seenBob, call.Arguments[0])
		}
	}
}

// On a cluster, a node whose account cache still says active after another
// node deactivated somebody writes their time; once its cache says
// deactivated, it deletes that time: at its next write of them, or when it
// asks once more before letting them go.
func TestAFlushThatFindsSomebodyDeactivatedDeletesTheirTime(t *testing.T) {
	for _, closesAfter := range []time.Duration{0, time.Minute} {
		s := newSeenScene(t, true)
		other := s.otherNode(t)
		other.p.OnWebSocketConnect("conn-b", seenAlice)

		s.deactivate(seenAlice) // the other node's cache still says active
		other.flush(false)
		require.NotZero(t, s.stored(t, seenAlice), "written while the other node's cache said active")

		other.lock.Lock()
		copied := *other.users[seenAlice]
		copied.DeleteAt = 1
		other.users[seenAlice] = &copied
		other.lock.Unlock()

		s.advance(closesAfter)
		other.p.OnWebSocketDisconnect("conn-b", seenAlice)
		s.advance(6 * time.Minute)
		other.flush(false)
		require.Empty(t, s.kv(kvSeenPrefix+seenAlice), "kept after the other node found her deactivated, closed after %v", closesAfter)
		require.NotContains(t, other.p.lastSeen().people, seenAlice)
	}

	// An account Mattermost no longer knows is the same.
	s := newSeenScene(t, true)
	s.p.OnWebSocketConnect("conn-c", seenBob)
	s.flush(false)
	require.NotZero(t, s.stored(t, seenBob))
	s.lock.Lock()
	delete(s.users, seenBob)
	s.lock.Unlock()
	s.advance(6 * time.Minute)
	s.flush(false)
	require.Empty(t, s.kv(kvSeenPrefix+seenBob))
	require.NotContains(t, s.p.lastSeen().people, seenBob)

	// Somebody active who closed and went quiet is let go after one more
	// check, and their time stays.
	s.p.OnWebSocketConnect("conn-d", seenAlice)
	s.flush(false)
	s.p.OnWebSocketDisconnect("conn-d", seenAlice)
	before := s.userReads(seenAlice)
	s.advance(6 * time.Minute)
	s.flush(false)
	require.Equal(t, 1, s.userReads(seenAlice)-before)
	require.NotContains(t, s.p.lastSeen().people, seenAlice)
	require.NotZero(t, s.stored(t, seenAlice))
}

// signedIn is a connection that opened without a session signing in on its
// socket, as Mattermost reports it: the challenge, with the user it found.
func (s *seenScene) signedIn(connID, userID string) {
	s.p.WebSocketMessageHasBeenPosted(connID, userID, &model.WebSocketRequest{
		Seq:    1,
		Action: string(model.WebsocketAuthenticationChallenge),
		Data:   map[string]any{"token": "placeholder-token"},
	})
}

// A connection that opens without a session, which Mattermost reports with
// nobody, counts from when it signs in on its socket: open while it is open,
// and closed at its close. One already counted at its opening is counted
// once.
func TestAConnectionThatSignsInAfterOpeningIsCounted(t *testing.T) {
	s := newSeenScene(t, true)

	s.p.OnWebSocketConnect("conn-1", "")
	require.Empty(t, s.p.lastSeen().people, "nobody yet")
	s.advance(time.Minute)
	s.signedIn("conn-1", seenAlice)
	require.True(t, s.p.lastSeen().people[seenAlice].conns["conn-1"])
	s.advance(72 * time.Hour)
	require.Equal(t, minuteOf(s.clock()), s.seenOf(t, seenAlice), "signed in and still open: now")

	s.p.OnWebSocketDisconnect("conn-1", seenAlice)
	closed := s.clock()
	s.advance(2 * time.Hour)
	require.Equal(t, minuteOf(closed), s.seenOf(t, seenAlice), "closed then")
	s.flush(false)
	require.Equal(t, minuteOf(closed), s.stored(t, seenAlice))

	// Counted as it opened, then a challenge on it all the same: once.
	s.p.OnWebSocketConnect("conn-2", seenBob)
	s.signedIn("conn-2", seenBob)
	s.signedIn("conn-2", seenBob)
	require.Len(t, s.p.lastSeen().people[seenBob].conns, 1)
	s.advance(time.Minute)
	s.p.OnWebSocketDisconnect("conn-2", seenBob)
	closed = s.clock()
	s.advance(time.Hour)
	require.Equal(t, minuteOf(closed), s.seenOf(t, seenBob), "one close closes it")
}

// Only the challenge with somebody counts: every other message, and one with
// nobody, notes nothing, and returns before it waits on anything, since the
// hook runs for every message any client sends on its socket.
func TestOnlyTheSignInOnASocketCounts(t *testing.T) {
	s := newSeenScene(t, true)

	for _, action := range []string{"user_typing", "get_statuses", "get_statuses_by_ids", "presence", ""} {
		s.p.WebSocketMessageHasBeenPosted("conn-1", seenAlice, &model.WebSocketRequest{Seq: 2, Action: action})
	}
	s.p.WebSocketMessageHasBeenPosted("conn-1", seenAlice, nil)
	s.signedIn("conn-1", "")
	require.Empty(t, s.p.lastSeen().people)
	require.Zero(t, s.seenOf(t, seenAlice))

	// Last seen's memory and the configuration both held: another message
	// still returns at once.
	store := s.p.lastSeen()
	store.lock.Lock()
	s.p.configurationLock.Lock()
	done := make(chan struct{})
	go func() {
		s.p.WebSocketMessageHasBeenPosted("conn-1", seenAlice, &model.WebSocketRequest{Seq: 3, Action: "user_typing"})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Error("another message waited on a lock")
	}
	s.p.configurationLock.Unlock()
	store.lock.Unlock()
	<-done
}

// The sign-in on a socket follows the same rules as a connection opening:
// nothing while the setting is off, never a bot, and never written for a
// deactivated account.
func TestTheSignInOnASocketFollowsTheRules(t *testing.T) {
	s := newSeenScene(t, false)
	s.signedIn("conn-1", seenAlice)
	require.Empty(t, s.p.lastSeen().people, "off: nothing noted")

	s.setOn(true)
	s.signedIn("conn-bot", seenBot)
	s.signedIn("conn-erin", seenErin)
	s.flush(false)
	require.Empty(t, s.kv(kvSeenPrefix+seenBot))
	require.Empty(t, s.kv(kvSeenPrefix+seenErin))
	require.NotContains(t, s.p.lastSeen().people, seenBot)
	require.NotContains(t, s.p.lastSeen().people, seenErin)

	s.signedIn("conn-bot-2", seenBot)
	require.NotContains(t, s.p.lastSeen().people, seenBot, "a bot once found out is skipped")
	s.advance(10 * time.Minute)
	s.flush(false)
	require.Empty(t, s.kv(kvSeenPrefix+seenBot))
	require.Zero(t, s.seenOf(t, seenBot))
	require.Zero(t, s.seenOf(t, seenErin))
}
