package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
	"github.com/mattermost/mattermost/server/public/pluginapi/cluster"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

const boxAdminToken = "Kq7ZpT4mWv9XcB2nLr8Y"

// boxProfile is one file of a Broadcast Box's folder of profiles, whose name is
// the stream's and the token with an underscore between them.
type boxProfile struct {
	file   string
	motd   string
	public bool
	broken bool
}

func (f boxProfile) key() string   { return f.file[:strings.LastIndex(f.file, "_")] }
func (f boxProfile) token() string { return f.file[strings.LastIndex(f.file, "_")+1:] }

// adminBox is a Broadcast Box as far as its profiles go: the admin API and the
// profile of a token, as its source has them. With old it reads a name the way
// 2.0.2 does, otherwise the way 2.1.1 does.
type adminBox struct {
	server *httptest.Server
	old    bool

	lock     sync.Mutex
	files    []boxProfile
	folder   bool // whether the folder is there, which a new one has not made
	made     int
	asked    []string
	refuse   func(r *http.Request) int // a status to answer with instead, or 0
	afterAdd func()                    // what happens as a profile has just been added
}

func newAdminBox(t *testing.T, old bool) *adminBox {
	t.Helper()

	b := &adminBox{old: old, folder: true}
	b.server = httptest.NewServer(http.HandlerFunc(b.serve))
	t.Cleanup(b.server.Close)

	return b
}

func (b *adminBox) add(key, token string) {
	b.lock.Lock()
	defer b.lock.Unlock()

	b.files = append(b.files, boxProfile{file: key + "_" + token, motd: "Welcome to " + key + "!", public: true})
}

func (b *adminBox) nextToken() string {
	b.made++

	return fmt.Sprintf("aaaaaaaa-0000-4000-8000-%012d", b.made)
}

func (b *adminBox) byName(key string) int {
	return slices.IndexFunc(b.files, func(f boxProfile) bool {
		name := f.key()
		if b.old {
			name, _, _ = strings.Cut(f.file, "_")
		}

		return strings.EqualFold(name, key)
	})
}

func (b *adminBox) profile(key string) (boxProfile, bool) {
	b.lock.Lock()
	defer b.lock.Unlock()

	at := slices.IndexFunc(b.files, func(f boxProfile) bool { return f.key() == key })
	if at < 0 {
		return boxProfile{}, false
	}

	return b.files[at], true
}

func (b *adminBox) names() []string {
	b.lock.Lock()
	defer b.lock.Unlock()

	names := []string{}
	for _, f := range b.files {
		names = append(names, f.key())
	}

	return names
}

func (b *adminBox) askedFor() []string {
	b.lock.Lock()
	defer b.lock.Unlock()

	asked := b.asked
	b.asked = nil

	return asked
}

func (b *adminBox) refuseWith(refuse func(r *http.Request) int) {
	b.lock.Lock()
	defer b.lock.Unlock()

	b.refuse = refuse
}

func (b *adminBox) serve(w http.ResponseWriter, r *http.Request) {
	b.lock.Lock()
	defer b.lock.Unlock()

	b.asked = append(b.asked, r.Method+" "+r.URL.Path)
	if b.refuse != nil {
		if status := b.refuse(r); status != 0 {
			http.Error(w, "refused", status)
			return
		}
	}

	bearer, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	raw, err := base64.StdEncoding.DecodeString(bearer)
	if err != nil {
		http.Error(w, "not in base64", http.StatusTeapot)
		return
	}
	token := string(raw)

	if r.URL.Path == "/api/whip/profile" {
		b.folder = true
		at := slices.IndexFunc(b.files, func(f boxProfile) bool { return strings.EqualFold(f.token(), token) })
		if at < 0 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method == http.MethodPost {
			var change profileRequest
			_ = json.NewDecoder(r.Body).Decode(&change)
			b.files[at].motd, b.files[at].public = change.MOTD, change.IsPublic
			return
		}
		_ = json.NewEncoder(w).Encode(bbProfile{StreamKey: b.files[at].key(), MOTD: b.files[at].motd, IsPublic: b.files[at].public})
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/api/admin/") {
		http.NotFound(w, r)
		return
	}
	if !strings.EqualFold(token, boxAdminToken) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	var asked struct {
		StreamKey string `json:"streamKey"`
	}
	if r.Method == http.MethodPost {
		_ = json.NewDecoder(r.Body).Decode(&asked)
	}
	switch r.Method + " " + r.URL.Path {
	case "GET " + adminProfilesPath:
		if !b.folder {
			return
		}
		listed := []bbAdminProfile(nil)
		for _, f := range b.files {
			if f.broken {
				listed = append(listed, bbAdminProfile{StreamKey: f.file, MOTD: "Invalid JSON in file" + f.file})
				continue
			}
			listed = append(listed, bbAdminProfile{StreamKey: f.key(), Token: f.token(), IsPublic: f.public, MOTD: f.motd})
		}
		_ = json.NewEncoder(w).Encode(listed)
	case "POST " + adminProfilesPath + "/add-profile":
		b.folder = true
		if slices.ContainsFunc(b.files, func(f boxProfile) bool {
			return b.old && strings.HasPrefix(f.file, asked.StreamKey+"_") || f.key() == asked.StreamKey
		}) {
			http.Error(w, "A profile with the stream key "+asked.StreamKey+" already exists", http.StatusBadRequest)
			return
		}
		b.files = append(b.files, boxProfile{file: asked.StreamKey + "_" + b.nextToken(), motd: "Welcome to " + asked.StreamKey + "!", public: true})
		if b.afterAdd != nil {
			b.afterAdd()
		}
	case "POST " + adminProfilesPath + "/reset-token":
		at := b.byName(asked.StreamKey)
		if at < 0 {
			http.Error(w, "Error updating token", http.StatusBadRequest)
			return
		}
		b.files[at].file = asked.StreamKey + "_" + b.nextToken()
	default:
		http.Error(w, "never asked for by the plugin", http.StatusTeapot)
	}
}

// keyScene is the access tests' cast with a Broadcast Box that makes tokens,
// and a session of their own for each of them.
type keyScene struct {
	*accessScene
	box *adminBox

	// When every session began, and whether Mattermost ends those from before a
	// new password.
	signedIn     int64
	endsSessions bool
}

// scenePasswordAt is when everybody in the scene last changed their password.
const scenePasswordAt = 1767139200000

func newKeyScene(t *testing.T, old bool) *keyScene {
	t.Helper()

	s := &keyScene{accessScene: newAccessScene(t), box: newAdminBox(t, old), signedIn: nowMillis()}
	s.api.ExpectedCalls = slices.DeleteFunc(s.api.ExpectedCalls, func(call *mock.Call) bool { return call.Method == "GetConfig" })
	s.api.On("GetConfig").Return(func() *model.Config {
		return &model.Config{ServiceSettings: model.ServiceSettings{TerminateSessionsOnPasswordChange: &s.endsSessions}}
	}).Maybe()
	s.p.httpClient = s.box.server.Client()
	s.set(func(cfg *configuration) {
		cfg.BroadcastBoxURL = s.box.server.URL
		cfg.BroadcastBoxAdminToken = boxAdminToken
		cfg.WhipURL = "https://tv.example.com/api/whip"
	})
	s.users["uid-guest"] = &model.User{Id: "uid-guest", Username: "guest", Roles: model.SystemGuestRoleId}
	for userID := range s.users {
		// As in Mattermost, where it is never 0: a record without it would have
		// the look replace the token.
		s.account(userID, func(user *model.User) { user.LastPasswordUpdate = scenePasswordAt })
	}
	s.api.On("GetSession", mock.Anything).Return(func(id string) (*model.Session, *model.AppError) {
		owner, pat := strings.CutPrefix(id, "pat-")
		if !pat {
			owner = strings.TrimPrefix(id, "session-")
		}
		session := &model.Session{Id: id, UserId: owner, CreateAt: s.signedIn, Props: model.StringMap{}}
		if pat {
			session.Props[model.SessionPropType] = model.SessionTypeUserAccessToken
		}

		return session, nil
	}).Maybe()

	return s
}

func (s *keyScene) set(change func(cfg *configuration)) {
	cfg := s.p.getConfiguration().Clone()
	change(cfg)
	cfg.normalize()
	s.p.setConfiguration(cfg)
}

// press is one of the three buttons, from a session of the person's own.
func (s *keyScene) press(userID, which string) *httptest.ResponseRecorder {
	return s.pressIn("session-"+userID, userID, which)
}

func (s *keyScene) pressIn(session, userID, which string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, publishKeysPath+which, nil)
	request.Header.Set("Mattermost-User-Id", userID)
	recorder := httptest.NewRecorder()
	s.p.ServeHTTP(&plugin.Context{SessionId: session}, recorder, request)

	return recorder
}

// account changes somebody's account in Mattermost.
func (s *keyScene) account(userID string, change func(user *model.User)) {
	s.lock.Lock()
	defer s.lock.Unlock()

	user := *s.users[userID]
	change(&user)
	s.users[userID] = &user
}

// setUp is a press of Set up streaming that works, and the stream's name.
func (s *keyScene) setUp(t *testing.T, userID string) string {
	t.Helper()

	response := s.press(userID, "")
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var answer linkResponse
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &answer))
	require.Equal(t, "linked", answer.Access)

	return answer.StreamKey
}

func (s *keyScene) token(t *testing.T, userID, which string) string {
	t.Helper()

	return s.answer(t, userID, which).Token
}

func (s *keyScene) answer(t *testing.T, userID, which string) publishKeyAnswer {
	t.Helper()

	response := s.press(userID, which)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Equal(t, "no-store", response.Header().Get("Cache-Control"))
	var answer publishKeyAnswer
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &answer))
	require.Equal(t, "https://tv.example.com/api/whip", answer.Whip)

	return answer
}

// unlinkAsAdmin is a press of Unlink on the Access card.
func (s *keyScene) unlinkAsAdmin(username string) string {
	return s.serve(http.MethodPost, "/api/v1/admin/unlink", sceneLockedAdmin, `{"username":"`+username+`"}`, nil).Body.String()
}

func (s *keyScene) allowAgain(t *testing.T, userID string) {
	t.Helper()

	require.Equal(t, http.StatusOK, s.serve(http.MethodDelete, "/api/v1/admin/publish-keys?userId="+userID, sceneLockedAdmin, "", nil).Code)
}

// looks is what a few minutes of the look come to.
func (s *keyScene) looks(t *testing.T) {
	t.Helper()

	for range 3 {
		s.p.checkPublishKeys(t.Context())
	}
}

func (s *keyScene) newPassword(userID string) {
	s.account(userID, func(user *model.User) { user.LastPasswordUpdate++ })
}

func (s *keyScene) record(t *testing.T, userID string) publishKeyRecord {
	t.Helper()

	record, err := s.p.publishKeyOf(userID)
	require.NoError(t, err)

	return record
}

// word is publishKey as /access and /me both give it.
func (s *keyScene) word(t *testing.T, userID string) *publishKeyWord {
	t.Helper()

	var access accessResponse
	require.NoError(t, json.Unmarshal(s.serve(http.MethodGet, "/api/v1/access", userID, "", nil).Body.Bytes(), &access))
	var me meResponse
	require.NoError(t, json.Unmarshal(s.serve(http.MethodGet, "/api/v1/me", userID, "", nil).Body.Bytes(), &me))
	require.Equal(t, access.PublishKey, me.PublishKey)

	return access.PublishKey
}

// nothingLogged holds every log line to having no token in it, nor a stream's
// name.
func (s *keyScene) nothingLogged(t *testing.T) {
	t.Helper()

	secrets := []string{boxAdminToken}
	for _, f := range s.box.files {
		secrets = append(secrets, f.token(), f.key())
	}
	for i := 1; i <= s.box.made; i++ {
		secrets = append(secrets, fmt.Sprintf("aaaaaaaa-0000-4000-8000-%012d", i))
	}
	for _, call := range s.api.Calls {
		if !strings.HasPrefix(call.Method, "Log") {
			continue
		}
		for _, secret := range secrets {
			require.NotContains(t, fmt.Sprint(call.Arguments...), secret, call.Method)
		}
	}
}

// One press links a stream of their own, a second one changes nothing, and the
// token is theirs to see and to replace.
func TestSettingUpStreaming(t *testing.T) {
	for _, old := range []bool{true, false} {
		t.Run(fmt.Sprintf("old=%v", old), func(t *testing.T) {
			s := newKeyScene(t, old)
			s.box.add("mary_ann", davesToken)

			require.Equal(t, &publishKeyWord{CanMake: true}, s.word(t, sceneLocked))
			key := s.setUp(t, sceneLocked)
			require.Regexp(t, regexp.MustCompile(`^dan-[2-9b-z]{5}$`), key)
			require.True(t, validStreamKey(key))
			require.ElementsMatch(t, []string{"mary_ann", key}, s.box.names())
			level, linked, err := s.p.accessOf(sceneLocked)
			require.NoError(t, err)
			require.Equal(t, accessLinked, level)
			require.Equal(t, key, linked)
			require.Contains(t, s.accessEvents(t), sceneLocked)
			require.Equal(t, &publishKeyWord{Made: true}, s.word(t, sceneLocked))

			s.box.askedFor()
			require.Equal(t, key, s.setUp(t, sceneLocked), "again")
			require.Empty(t, s.box.askedFor(), "nothing is asked for what is there")

			profile, _ := s.box.profile(key)
			token := s.token(t, sceneLocked, "/show")
			require.Equal(t, profile.token(), token)
			require.Equal(t, token, string(s.kv(kvLinkTokenPrefix+sceneLocked)))

			renewed := s.token(t, sceneLocked, "/new")
			require.NotEqual(t, token, renewed)
			require.Equal(t, renewed, s.token(t, sceneLocked, "/show"))
			require.Equal(t, renewed, string(s.kv(kvLinkTokenPrefix+sceneLocked)))
			require.ElementsMatch(t, []string{"mary_ann", key}, s.box.names(), "nobody else's changed")
			untouched, _ := s.box.profile("mary_ann")
			require.Equal(t, davesToken, untouched.token())

			// Their own unlink leaves the name, and setting up again finds it.
			require.Equal(t, http.StatusOK, s.unlink(sceneLocked).Code)
			require.Equal(t, &publishKeyWord{CanMake: true}, s.word(t, sceneLocked))
			require.Equal(t, key, s.setUp(t, sceneLocked))
			require.Equal(t, renewed, s.token(t, sceneLocked, "/show"))

			for _, answer := range []string{"/api/v1/me", "/api/v1/access"} {
				require.NotContains(t, s.serve(http.MethodGet, answer, sceneLocked, "", nil).Body.String(), renewed)
			}
			s.nothingLogged(t)
		})
	}
}

// Whoever has a stream by hand keeps it, and only a token made here is shown.
func TestAStreamLinkedByHandStaysAsItIs(t *testing.T) {
	s := newKeyScene(t, false)
	s.setKV(kvLinkTokenPrefix+sceneLinked, []byte(davesToken))

	require.Nil(t, s.word(t, sceneLinked))
	requireRefused(t, s.press(sceneLinked, ""), http.StatusConflict, "linked", "linked by hand")
	for _, which := range []string{"/show", "/new"} {
		response := s.press(sceneLinked, which)
		requireRefused(t, response, http.StatusConflict, "not_made", which)
		require.NotContains(t, response.Body.String(), davesToken)
	}

	// Neither does one made here count while another one is linked.
	key := s.setUp(t, sceneLocked)
	s.box.add("videokey-dan", dansToken)
	require.Equal(t, http.StatusOK, s.link(sceneLocked, dansToken).Code)
	require.Nil(t, s.word(t, sceneLocked))
	requireRefused(t, s.press(sceneLocked, "/show"), http.StatusConflict, "not_made", "linked by hand since")
	require.Equal(t, http.StatusOK, s.unlink(sceneLocked).Code)
	require.Equal(t, key, s.setUp(t, sceneLocked))
}

// Not for guests, bots, accounts that are off, integrations or a server with no
// admin token, and none of them costs Broadcast Box anything.
func TestWhoCannotSetUpStreaming(t *testing.T) {
	s := newKeyScene(t, false)

	for _, userID := range []string{"uid-guest", "uid-bot", "uid-old"} {
		require.Nil(t, s.word(t, userID), userID)
		for _, which := range []string{"", "/show", "/new"} {
			requireRefused(t, s.press(userID, which), http.StatusForbidden, "guest", userID+which)
		}
	}
	for _, session := range []string{"", "pat-" + sceneLocked, "session-" + sceneLinked} {
		requireRefused(t, s.pressIn(session, sceneLocked, ""), http.StatusForbidden, "session", session)
	}
	require.Equal(t, http.StatusMethodNotAllowed, s.serve(http.MethodGet, publishKeysPath, sceneLinked, "", nil).Code)

	s.failUser(sceneLocked, true)
	requireRefused(t, s.press(sceneLocked, ""), http.StatusServiceUnavailable, accessCodeStore, "an account that can't be read")
	s.failUser(sceneLocked, false)

	s.set(func(cfg *configuration) { cfg.BroadcastBoxAdminToken = " " })
	require.Nil(t, s.word(t, sceneLocked))
	for _, which := range []string{"", "/show", "/new"} {
		requireRefused(t, s.press(sceneLocked, which), http.StatusServiceUnavailable, "off", which)
	}
	require.Empty(t, s.box.askedFor())
	require.Empty(t, s.p.kvKeysWithPrefix(kvPublishKeyUser, kvPublishKeyName))
}

// An app signed in with a personal access token is offered nothing, as every
// press from there is refused.
func TestAnAccessTokenIsOfferedNoStream(t *testing.T) {
	s := newKeyScene(t, false)
	told := func(session, path string) *publishKeyWord {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.Header.Set("Mattermost-User-Id", sceneLocked)
		recorder := httptest.NewRecorder()
		s.p.ServeHTTP(&plugin.Context{SessionId: session}, recorder, request)
		require.Equal(t, http.StatusOK, recorder.Code)
		var answer struct {
			Access     string          `json:"access"`
			PublishKey *publishKeyWord `json:"publishKey"`
		}
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &answer))
		require.NotEqual(t, accessUnknown, answer.Access)

		return answer.PublishKey
	}

	for _, wanted := range []*publishKeyWord{{CanMake: true}, {Made: true}} {
		if wanted.Made {
			s.setUp(t, sceneLocked)
		}
		for _, path := range []string{"/api/v1/access", "/api/v1/me", "/api/v1/me?key=no"} {
			require.Equal(t, wanted, told("session-"+sceneLocked, path), path)
			require.Nil(t, told("pat-"+sceneLocked, path), path)
		}
		require.Equal(t, http.StatusForbidden, s.pressIn("pat-"+sceneLocked, sceneLocked, "").Code)
	}
}

func TestSettingUpStreamingIsMetered(t *testing.T) {
	s := newKeyScene(t, false)
	s.setUp(t, sceneLocked)
	for range 9 {
		s.token(t, sceneLocked, "/show")
	}
	requireRefused(t, s.press(sceneLocked, "/show"), http.StatusTooManyRequests, codeRateLimited, "the eleventh")
	s.setUp(t, sceneLockedAdmin)
}

// A try that broke off is finished by the next, under the same name.
func TestSettingUpAgainAfterItBrokeOff(t *testing.T) {
	s := newKeyScene(t, false)
	fail := func(path string, after bool) {
		s.box.refuseWith(func(r *http.Request) int {
			if r.URL.Path == path && (!after || len(s.box.files) > 0) {
				return http.StatusInternalServerError
			}

			return 0
		})
	}

	// The list can't be read: nothing is written down yet.
	fail(adminProfilesPath, false)
	requireRefused(t, s.press(sceneLocked, ""), http.StatusBadGateway, codeUnreachable, "no list")
	require.Empty(t, s.record(t, sceneLocked).Key)

	// The profile can't be made.
	fail(adminProfilesPath+"/add-profile", false)
	requireRefused(t, s.press(sceneLocked, ""), http.StatusBadGateway, codeUnreachable, "no profile")
	key := s.record(t, sceneLocked).Key
	require.NotEmpty(t, key)
	require.Empty(t, s.box.names())

	// It was made, and the list then fails, so nobody knows its token.
	fail(adminProfilesPath, true)
	requireRefused(t, s.press(sceneLocked, ""), http.StatusBadGateway, codeUnreachable, "made, and not read")
	require.Equal(t, []string{key}, s.box.names())
	level, _, err := s.p.accessOf(sceneLocked)
	require.NoError(t, err)
	require.Equal(t, accessLocked, level)

	// The link can't be saved.
	s.box.refuseWith(nil)
	s.faults.failWrite(kvLinkByUserPrefix + sceneLocked)
	requireRefused(t, s.press(sceneLocked, ""), http.StatusServiceUnavailable, accessCodeStore, "not linked")
	s.faults.healWrite(kvLinkByUserPrefix + sceneLocked)

	require.Equal(t, key, s.setUp(t, sceneLocked))
	require.Equal(t, []string{key}, s.box.names(), "one profile, however many tries")
	s.nothingLogged(t)
}

// A Broadcast Box nobody has used has no folder of profiles yet, and answers
// for its list with nothing at all.
func TestTheFirstStreamOfANewBroadcastBox(t *testing.T) {
	s := newKeyScene(t, false)
	s.box.folder = false
	key := s.setUp(t, sceneLocked)
	require.Equal(t, []string{key}, s.box.names())

	// One that never lists anything is not taken for an empty one.
	s = newKeyScene(t, false)
	s.p.httpClient = &http.Client{Transport: emptyLists{s.box.server.Client().Transport}}
	requireRefused(t, s.press(sceneLocked, ""), http.StatusBadGateway, codeUnreachable, "never a list")
	require.Empty(t, s.box.names())
}

type emptyLists struct{ http.RoundTripper }

func (e emptyLists) RoundTrip(r *http.Request) (*http.Response, error) {
	response, err := e.RoundTripper.RoundTrip(r)
	if err == nil && r.URL.Path == adminProfilesPath {
		_ = response.Body.Close()
		response.Body = io.NopCloser(strings.NewReader(""))
	}

	return response, err
}

// The names of accounts become names Broadcast Box reads right in every
// version, and never the same one twice.
func TestPublishKeyNames(t *testing.T) {
	for username, begins := range map[string]string{
		"mary":                  "mary-",
		"mary_ann":              "mary-ann-",
		"dave.b":                "dave-b-",
		"Dave":                  "dave-",
		"--x--":                 "x-",
		"_._":                   "stream-",
		"":                      "stream-",
		"élan":                  "lan-",
		strings.Repeat("a", 64): strings.Repeat("a", 40) + "-",
	} {
		name, err := publishKeyName(username)
		require.NoError(t, err)
		require.True(t, strings.HasPrefix(name, begins), "%q: %s", username, name)
		require.Len(t, name, len(begins)+publishKeyTail)
		require.Regexp(t, regexp.MustCompile(`^[a-z0-9-]+$`), name)
	}

	// Taken, for either version's way of reading a name.
	listed := []bbAdminProfile{{StreamKey: "Mary-22222"}, {StreamKey: "dan-33333_two"}}
	for name, taken := range map[string]bool{"mary-22222": true, "dan-33333": true, "dan-33333_two": true, "mary": false, "dan": false, "dan-3333": false} {
		require.Equal(t, taken, anyProfileLike(listed, name), name)
	}

	// The one meant, or none, or not known which.
	for _, c := range []struct {
		listed []string
		found  bool
		err    error
	}{
		{nil, false, nil},
		{[]string{"dan"}, false, nil},
		{[]string{"dan", "dan-33333"}, true, nil},
		{[]string{"DAN-33333"}, false, errProfileTwice},
		{[]string{"dan-33333", "Dan-33333"}, false, errProfileTwice},
		{[]string{"dan-33333", "dan-33333_two"}, false, errProfileTwice},
		{[]string{"dan-33333", "dan-33333"}, false, errProfileTwice},
	} {
		profiles := []bbAdminProfile{}
		for _, name := range c.listed {
			profiles = append(profiles, bbAdminProfile{StreamKey: name, Token: "t"})
		}
		profile, err := profileNamed(profiles, "dan-33333")
		require.ErrorIs(t, err, c.err, "%v", c.listed)
		require.Equal(t, c.found, profile != nil, "%v", c.listed)
	}
}

// Nothing is replaced while another stream there could be taken for theirs.
func TestATokenIsNotReplacedWhenItIsNotKnownWhose(t *testing.T) {
	s := newKeyScene(t, true)
	key := s.setUp(t, sceneLocked)
	token := s.token(t, sceneLocked, "/show")
	s.box.add(key+"_two", davesToken)

	requireRefused(t, s.press(sceneLocked, "/new"), http.StatusBadGateway, codeUnreachable, "two")
	profile, _ := s.box.profile(key)
	require.Equal(t, token, profile.token())
	require.NotContains(t, s.box.askedFor(), "POST "+adminProfilesPath+"/reset-token")
}

// An entry of the list that names a file, not a stream, holds a token: it is
// neither used nor logged.
func TestAProfileBroadcastBoxCannotReadIsLeftOut(t *testing.T) {
	s := newKeyScene(t, false)
	s.box.add("dan-22222", davesToken)
	s.box.files[0].broken = true
	listed, err := s.p.listProfiles(t.Context(), s.p.getConfiguration())
	require.NoError(t, err)
	require.Empty(t, listed)
	s.setUp(t, sceneLocked)
	s.nothingLogged(t)
}

// A profile that went from Broadcast Box is made again under the same name, but
// only as a new token is asked for.
func TestAProfileThatIsGone(t *testing.T) {
	s := newKeyScene(t, false)
	key := s.setUp(t, sceneLocked)
	old := s.token(t, sceneLocked, "/show")
	s.box.lock.Lock()
	s.box.files = nil
	s.box.lock.Unlock()

	requireRefused(t, s.press(sceneLocked, "/show"), http.StatusConflict, "gone", "nothing to show")
	require.Empty(t, s.box.names())
	require.NotEqual(t, old, s.token(t, sceneLocked, "/new"))
	require.Equal(t, []string{key}, s.box.names())
}

// While Broadcast Box is down, the token kept with the link is shown.
func TestTheTokenIsShownWhileBroadcastBoxIsDown(t *testing.T) {
	s := newKeyScene(t, false)
	s.setUp(t, sceneLocked)
	token := s.token(t, sceneLocked, "/show")
	s.box.refuseWith(func(*http.Request) int { return http.StatusBadGateway })
	require.Equal(t, token, s.token(t, sceneLocked, "/show"))
	requireRefused(t, s.press(sceneLocked, "/new"), http.StatusBadGateway, codeUnreachable, "nothing is replaced")
	require.Equal(t, token, string(s.kv(kvLinkTokenPrefix+sceneLocked)))

	// An admin replaced it in Broadcast Box itself.
	s.box.refuseWith(nil)
	s.box.lock.Lock()
	s.box.files[0].file = s.box.files[0].key() + "_" + davesToken
	s.box.lock.Unlock()
	require.Equal(t, davesToken, s.token(t, sceneLocked, "/show"))
	require.Equal(t, davesToken, string(s.kv(kvLinkTokenPrefix+sceneLocked)))
}

// An admin's Unlink takes the stream and keeps them from setting it up again,
// until it is allowed again.
func TestAnAdminsUnlinkOfAStreamMadeHere(t *testing.T) {
	s := newKeyScene(t, false)
	key := s.setUp(t, sceneLocked)
	old := s.token(t, sceneLocked, "/show")

	response := s.serve(http.MethodPost, "/api/v1/admin/unlink", sceneLockedAdmin, `{"username":"dan"}`, nil)
	require.JSONEq(t, `{"ok":true,"wasLinked":true,"letIn":false,"member":false,"blocked":true,"made":true,"replaced":true}`, response.Body.String())
	profile, _ := s.box.profile(key)
	require.NotEqual(t, old, profile.token())
	require.False(t, profile.public, "a running stream leaves the panel")
	require.Empty(t, s.kv(kvLinkTokenPrefix+sceneLocked))
	require.Nil(t, s.word(t, sceneLocked))
	for _, which := range []string{"", "/show", "/new"} {
		requireRefused(t, s.press(sceneLocked, which), http.StatusForbidden, "blocked", which)
	}
	requireRefused(t, s.link(sceneLocked, profile.token()), http.StatusForbidden, "blocked", "nor by pasting it")

	// The Access card.
	var listed publishKeysResponse
	answer := s.serve(http.MethodGet, "/api/v1/admin/publish-keys", sceneLockedAdmin, "", map[string]string{"X-Requested-With": "XMLHttpRequest"})
	require.Equal(t, http.StatusOK, answer.Code, answer.Body.String())
	require.NoError(t, json.Unmarshal(answer.Body.Bytes(), &listed))
	require.True(t, listed.On)
	require.Equal(t, 1, listed.Made)
	require.Len(t, listed.Blocked, 1)
	require.Equal(t, publishKeyBlocked{UserID: sceneLocked, Username: "dan", Name: "Dan", ByUsername: "boss", State: "active", At: listed.Blocked[0].At}, listed.Blocked[0])
	require.NotContains(t, answer.Body.String(), key)

	require.Equal(t, http.StatusForbidden, s.serve(http.MethodDelete, "/api/v1/admin/publish-keys?userId="+sceneLocked, sceneLocked, "", nil).Code)
	require.Equal(t, http.StatusBadRequest, s.serve(http.MethodDelete, "/api/v1/admin/publish-keys", sceneLockedAdmin, "", nil).Code)
	require.JSONEq(t, `{"ok":true,"allowed":true}`, s.serve(http.MethodDelete, "/api/v1/admin/publish-keys?userId="+sceneLocked, sceneLockedAdmin, "", nil).Body.String())
	require.JSONEq(t, `{"ok":true,"allowed":false}`, s.serve(http.MethodDelete, "/api/v1/admin/publish-keys?userId="+sceneLocked, sceneLockedAdmin, "", nil).Body.String())
	require.Equal(t, &publishKeyWord{CanMake: true}, s.word(t, sceneLocked))

	require.Equal(t, key, s.setUp(t, sceneLocked))
	require.Equal(t, &publishKeyWord{Made: true, Replaced: true}, s.word(t, sceneLocked), "their streaming software has the old one")
	require.Equal(t, profile.token(), s.token(t, sceneLocked, "/show"))
	require.Equal(t, &publishKeyWord{Made: true}, s.word(t, sceneLocked))
	profile, _ = s.box.profile(key)
	require.True(t, profile.public)
	s.nothingLogged(t)
}

// Somebody with a stream made by hand, or with none, is kept from setting one
// up as well: otherwise one press would undo the Unlink. Without the setting,
// nothing is kept about anybody.
func TestAnAdminsUnlinkOfAnybodyElse(t *testing.T) {
	s := newKeyScene(t, false)
	s.set(func(cfg *configuration) { cfg.BroadcastBoxAdminToken = "" })
	unlink := func(username string) string {
		return s.serve(http.MethodPost, "/api/v1/admin/unlink", sceneLockedAdmin, `{"username":"`+username+`"}`, nil).Body.String()
	}
	require.JSONEq(t, `{"ok":true,"wasLinked":true,"letIn":false,"member":false}`, unlink("bob"))
	require.Empty(t, s.p.kvKeysWithPrefix(kvPublishKeyUser))

	s.set(func(cfg *configuration) { cfg.BroadcastBoxAdminToken = boxAdminToken })
	require.JSONEq(t, `{"ok":true,"wasLinked":true,"letIn":false,"member":false,"blocked":true,"made":false,"replaced":false}`, unlink("dave"))
	requireRefused(t, s.press(sceneLinked, ""), http.StatusForbidden, "blocked", "dave")
	require.JSONEq(t, `{"ok":true,"wasLinked":false,"letIn":false,"member":false,"blocked":true,"made":false,"replaced":false}`, unlink("dan"))
	require.Empty(t, s.box.names())

	// A stream made by hand can still be linked, as the card says.
	s.box.add("videokey-dave", davesToken)
	require.Equal(t, http.StatusOK, s.link(sceneLinked, davesToken).Code)

	// Also by somebody who had one made here before, and it is still good: the
	// admin is not told that it is worth nothing. The other one is.
	s.box.add("videokey-dan", dansToken)
	s.allowAgain(t, sceneLocked)
	made := s.setUp(t, sceneLocked)
	before, _ := s.box.profile(made)
	require.Equal(t, http.StatusOK, s.link(sceneLocked, dansToken).Code)
	require.JSONEq(t, `{"ok":true,"wasLinked":true,"letIn":false,"member":false,"blocked":true,"made":false,"replaced":false}`, unlink("dan"))
	after, _ := s.box.profile(made)
	require.NotEqual(t, before.token(), after.token())

	// Nor while no admin token is entered: none is replaced then.
	s.allowAgain(t, sceneLocked)
	s.setUp(t, sceneLocked)
	s.set(func(cfg *configuration) { cfg.BroadcastBoxAdminToken = "" })
	require.JSONEq(t, `{"ok":true,"wasLinked":true,"letIn":false,"member":false,"blocked":true,"made":false,"replaced":false}`, unlink("dan"))
	s.set(func(cfg *configuration) { cfg.BroadcastBoxAdminToken = boxAdminToken })

	// The block comes first: where it can't be kept, nothing is unlinked.
	key := s.setUp(t, sceneLockedAdmin)
	s.faults.failRead(kvPublishKeyUser + sceneLockedAdmin)
	response := s.serve(http.MethodPost, "/api/v1/admin/unlink", sceneLetInAdmin, `{"username":"boss"}`, nil)
	requireRefused(t, response, http.StatusServiceUnavailable, accessCodeStore, "not unlinked")
	s.faults.healRead(kvPublishKeyUser + sceneLockedAdmin)
	level, linked, err := s.p.accessOf(sceneLockedAdmin)
	require.NoError(t, err)
	require.Equal(t, accessLinked, level)
	require.Equal(t, key, linked)
}

// Broadcast Box didn't answer as somebody was unlinked: the next look
// replaces the token.
func TestTheLookFinishesAnUnlink(t *testing.T) {
	s := newKeyScene(t, false)
	key := s.setUp(t, sceneLocked)
	old := s.token(t, sceneLocked, "/show")
	s.box.refuseWith(func(*http.Request) int { return http.StatusBadGateway })
	require.Contains(t, s.serve(http.MethodPost, "/api/v1/admin/unlink", sceneLockedAdmin, `{"username":"dan"}`, nil).Body.String(), `"replaced":false`)
	s.p.checkPublishKeys(t.Context())
	require.False(t, s.record(t, sceneLocked).Closed)

	s.box.refuseWith(nil)
	s.p.checkPublishKeys(t.Context())
	profile, _ := s.box.profile(key)
	require.NotEqual(t, old, profile.token())
	require.False(t, profile.public)
	require.True(t, s.record(t, sceneLocked).Closed)

	s.box.askedFor()
	s.p.checkPublishKeys(t.Context())
	require.Empty(t, s.box.askedFor(), "nothing is asked while all is as it should be")
}

// A deactivated account's token is replaced and its stream hidden at once, and
// both are theirs again once they are back; a guest is unlinked as well.
func TestAnAccountThatGoesOffAndComesBack(t *testing.T) {
	s := newKeyScene(t, false)
	key := s.setUp(t, sceneLocked)
	old := s.token(t, sceneLocked, "/show")
	account := func(change func(user *model.User)) { s.account(sceneLocked, change) }

	account(func(user *model.User) { user.DeleteAt = 1 })
	s.p.publishKeyChanged(sceneLocked)
	require.Eventually(t, func() bool { return s.record(t, sceneLocked).Closed }, 5*time.Second, 5*time.Millisecond)
	profile, _ := s.box.profile(key)
	require.NotEqual(t, old, profile.token())
	require.False(t, profile.public)
	require.Equal(t, key, s.p.getLinkedKey(sceneLocked), "the link stays, as every deactivated person's does")
	require.Equal(t, profile.token(), s.p.getLinkedToken(sceneLocked))

	account(func(user *model.User) { user.DeleteAt = 0 })
	s.advance(memberTTL)
	require.Equal(t, &publishKeyWord{Made: true, Replaced: true}, s.word(t, sceneLocked))
	s.p.checkPublishKeys(t.Context())
	profile, _ = s.box.profile(key)
	require.True(t, profile.public)
	require.Equal(t, &publishKeyWord{Made: true, Replaced: true}, s.word(t, sceneLocked), "still not shown")
	require.Equal(t, profile.token(), s.token(t, sceneLocked, "/show"))

	account(func(user *model.User) { user.Roles = model.SystemGuestRoleId })
	s.p.checkPublishKeys(t.Context())
	require.Empty(t, s.p.getLinkedKey(sceneLocked))
	hidden, _ := s.box.profile(key)
	require.NotEqual(t, profile.token(), hidden.token())
	require.False(t, hidden.public)
	requireRefused(t, s.link(sceneLocked, hidden.token()), http.StatusForbidden, "guest", "nor by pasting it")

	account(func(user *model.User) { user.Roles = model.SystemUserRoleId })
	s.advance(memberTTL)
	require.Equal(t, key, s.setUp(t, sceneLocked))
	profile, _ = s.box.profile(key)
	require.True(t, profile.public)
	s.nothingLogged(t)
}

// A password that changed, whoever changed it, takes the token with it: the
// old one is worth nothing from then on, and its owner is told of the new one.
func TestANewPasswordReplacesTheToken(t *testing.T) {
	for _, old := range []bool{true, false} {
		s := newKeyScene(t, old)
		changed := int64(1000)
		change := func() {
			changed++
			s.account(sceneLocked, func(user *model.User) { user.LastPasswordUpdate = changed })
		}
		change()
		key := s.setUp(t, sceneLocked)
		first := s.token(t, sceneLocked, "/show")
		s.p.checkPublishKeys(t.Context())
		s.box.askedFor()
		s.p.checkPublishKeys(t.Context())
		require.Empty(t, s.box.askedFor(), "nothing changed")

		// By an admin, say: the next look sees it.
		change()
		s.p.checkPublishKeys(t.Context())
		profile, _ := s.box.profile(key)
		second := profile.token()
		require.NotEqual(t, first, second)
		require.True(t, profile.public, "a stream that is running stays in the panel")
		require.Equal(t, second, s.p.getLinkedToken(sceneLocked), "titles are saved with it")
		require.Equal(t, key, s.p.getLinkedKey(sceneLocked), "and they stay linked")
		require.Equal(t, &publishKeyWord{Made: true, Replaced: true}, s.word(t, sceneLocked))
		require.Equal(t, http.StatusForbidden, s.link(sceneLetIn, first).Code, "the old one is nobody's")
		require.Equal(t, second, s.token(t, sceneLocked, "/show"), "and once only")
		require.Equal(t, &publishKeyWord{Made: true}, s.word(t, sceneLocked))

		// By a link in an email: signing in with it is enough.
		change()
		s.p.UserHasLoggedIn(nil, s.users[sceneLocked])
		require.Eventually(t, func() bool { return s.record(t, sceneLocked).Password == changed }, 5*time.Second, 5*time.Millisecond)
		profile, _ = s.box.profile(key)
		third := profile.token()
		require.NotEqual(t, second, third)

		// And before anything looked, the old one is not shown any more, nor
		// while Broadcast Box can't be asked for another.
		change()
		s.box.refuseWith(func(*http.Request) int { return http.StatusInternalServerError })
		requireRefused(t, s.press(sceneLocked, "/show"), http.StatusBadGateway, codeUnreachable, "down")
		s.box.refuseWith(nil)
		answer := s.answer(t, sceneLocked, "/show")
		require.NotEqual(t, third, answer.Token)
		require.True(t, answer.Replaced, "nothing else says that the old one is worth nothing")
		require.False(t, s.answer(t, sceneLocked, "/show").Replaced)
		require.False(t, s.answer(t, sceneLocked, "/new").Replaced, "as they asked for it")
		require.Equal(t, changed, s.record(t, sceneLocked).Password)

		// Somebody who unlinked it: it goes all the same, by the look, or as they
		// set up streaming again.
		require.Equal(t, http.StatusOK, s.unlink(sceneLocked).Code)
		profile, _ = s.box.profile(key)
		fourth := profile.token()
		change()
		s.p.checkPublishKeys(t.Context())
		profile, _ = s.box.profile(key)
		fifth := profile.token()
		require.NotEqual(t, fourth, fifth)
		require.Empty(t, s.p.getLinkedToken(sceneLocked))
		change()
		require.Equal(t, key, s.setUp(t, sceneLocked))
		profile, _ = s.box.profile(key)
		require.NotEqual(t, fifth, profile.token())
		require.Equal(t, profile.token(), s.token(t, sceneLocked, "/show"))
		s.box.askedFor()
		s.p.checkPublishKeys(t.Context())
		require.Empty(t, s.box.askedFor())
		s.nothingLogged(t)
	}
}

// With Broadcast Box down nothing is forgotten, and it is said once, not every
// minute.
func TestANewPasswordWhileBroadcastBoxIsDown(t *testing.T) {
	s := newKeyScene(t, false)
	key := s.setUp(t, sceneLocked)
	old := s.token(t, sceneLocked, "/show")
	s.account(sceneLocked, func(user *model.User) { user.LastPasswordUpdate = 5 })

	s.box.refuseWith(func(*http.Request) int { return http.StatusInternalServerError })
	for range 3 {
		s.p.checkPublishKeys(t.Context())
	}
	require.Len(t, logged(s.api, "LogWarn", "Could not bring every bearer token made here up to date; it is tried again every minute"), 1)
	require.EqualValues(t, scenePasswordAt, s.record(t, sceneLocked).Password, "as the old token was made")

	// Reset, and then the answer is lost: another one is made, never none.
	resets := 0
	s.box.refuseWith(func(r *http.Request) int {
		if strings.HasSuffix(r.URL.Path, "/reset-token") {
			resets++
		} else if resets == 1 {
			resets++
			return http.StatusInternalServerError
		}

		return 0
	})
	s.p.checkPublishKeys(t.Context())
	require.EqualValues(t, scenePasswordAt, s.record(t, sceneLocked).Password, "as the old token was made")
	s.p.checkPublishKeys(t.Context())
	require.EqualValues(t, 5, s.record(t, sceneLocked).Password)
	profile, _ := s.box.profile(key)
	require.NotEqual(t, old, profile.token())
	require.Equal(t, profile.token(), s.p.getLinkedToken(sceneLocked))
}

// Somebody asks for a new token, Broadcast Box makes it, and its answer is
// lost. The old one is refused by then, so they get another one, and are told.
func TestANewTokenWhoseAnswerIsLost(t *testing.T) {
	s := newKeyScene(t, false)
	key := s.setUp(t, sceneLocked)
	old := s.token(t, sceneLocked, "/show")

	reset := false
	s.box.refuseWith(func(r *http.Request) int {
		if strings.HasSuffix(r.URL.Path, "/reset-token") {
			reset = true
		} else if reset {
			return http.StatusInternalServerError
		}

		return 0
	})
	require.Equal(t, http.StatusBadGateway, s.press(sceneLocked, "/new").Code)
	lost, _ := s.box.profile(key)
	require.NotEqual(t, old, lost.token())

	s.box.refuseWith(nil)
	s.looks(t)
	profile, _ := s.box.profile(key)
	require.NotEqual(t, old, profile.token())
	require.Equal(t, profile.token(), s.p.getLinkedToken(sceneLocked))
	require.Equal(t, &publishKeyWord{Made: true, Replaced: true}, s.word(t, sceneLocked))
	require.Equal(t, profile.token(), s.token(t, sceneLocked, "/show"))
	require.Equal(t, &publishKeyWord{Made: true}, s.word(t, sceneLocked))

	s.box.askedFor()
	s.looks(t)
	require.Empty(t, s.box.askedFor(), "it is owed no longer")
}

// Broadcast Box doesn't have somebody's profile for a while: its folder is not
// there, or the file can't be read. What is due is done once it has, since the
// old token is back with it.
func TestAProfileThatIsAwayForAWhile(t *testing.T) {
	for _, unread := range []bool{true, false} {
		s := newKeyScene(t, false)
		key := s.setUp(t, sceneLocked)
		var folder []boxProfile
		away := func() {
			s.box.lock.Lock()
			defer s.box.lock.Unlock()
			if unread {
				s.box.files[0].broken = true
				return
			}
			folder, s.box.files = s.box.files, nil
		}
		back := func() {
			s.box.lock.Lock()
			defer s.box.lock.Unlock()
			if unread {
				s.box.files[0].broken = false
				return
			}
			s.box.files = folder
		}
		s.looks(t)

		first := s.token(t, sceneLocked, "/show")
		away()
		s.newPassword(sceneLocked)
		s.looks(t)
		require.Equal(t, &publishKeyWord{Made: true}, s.word(t, sceneLocked), "nothing was replaced")
		require.Empty(t, logged(s.api, "LogWarn", "Could not bring every bearer token made here up to date; it is tried again every minute"), "an admin may have removed it")
		back()
		s.looks(t)
		profile, _ := s.box.profile(key)
		second := profile.token()
		require.NotEqual(t, first, second)
		require.Equal(t, &publishKeyWord{Made: true, Replaced: true}, s.word(t, sceneLocked))

		away()
		require.Contains(t, s.unlinkAsAdmin("dan"), `"replaced":false`)
		s.looks(t)
		require.False(t, s.record(t, sceneLocked).Closed)
		back()
		s.looks(t)
		profile, _ = s.box.profile(key)
		require.NotEqual(t, second, profile.token())
		require.False(t, profile.public)

		away()
		s.allowAgain(t, sceneLocked)
		s.looks(t)
		back()
		s.looks(t)
		opened, _ := s.box.profile(key)
		require.True(t, opened.public)
		require.Equal(t, profile.token(), opened.token())
		s.nothingLogged(t)
	}
}

// Whose token was to be replaced and who may have one again before Broadcast
// Box answered still gets another one.
func TestAReplacementIsOwedUntilItIsDone(t *testing.T) {
	for name, change := range map[string]struct{ off, on func(s *keyScene) }{
		"an admin's Unlink": {
			func(s *keyScene) {
				require.Contains(t, s.unlinkAsAdmin("dan"), `"made":true,"member":false,"ok":true,"replaced":false`)
			},
			func(s *keyScene) { s.allowAgain(t, sceneLocked) },
		},
		"a deactivation": {
			func(s *keyScene) {
				s.account(sceneLocked, func(user *model.User) { user.DeleteAt = 1 })
				s.looks(t)
			},
			func(s *keyScene) { s.account(sceneLocked, func(user *model.User) { user.DeleteAt = 0 }) },
		},
	} {
		s := newKeyScene(t, false)
		key := s.setUp(t, sceneLocked)
		old := s.token(t, sceneLocked, "/show")
		s.box.refuseWith(func(*http.Request) int { return http.StatusBadGateway })
		change.off(s)
		change.on(s)
		s.looks(t)
		s.box.refuseWith(nil)
		s.looks(t)
		profile, _ := s.box.profile(key)
		require.NotEqual(t, old, profile.token(), name)
		require.True(t, profile.public, name)
		require.True(t, s.record(t, sceneLocked).Unseen, name)

		s.box.askedFor()
		s.looks(t)
		require.Empty(t, s.box.askedFor(), name)
	}

	// Or as they set up streaming again, before a look.
	s := newKeyScene(t, false)
	s.setUp(t, sceneLocked)
	old := s.token(t, sceneLocked, "/show")
	s.box.refuseWith(func(*http.Request) int { return http.StatusBadGateway })
	s.unlinkAsAdmin("dan")
	s.allowAgain(t, sceneLocked)
	s.box.refuseWith(nil)
	s.setUp(t, sceneLocked)
	require.Equal(t, &publishKeyWord{Made: true, Replaced: true}, s.word(t, sceneLocked))
	require.NotEqual(t, old, s.token(t, sceneLocked, "/show"))
}

// Somebody set up streaming through another server of the cluster, or was
// missing from a list that broke off: the next look has them.
func TestEveryLookListsWhoHasAStream(t *testing.T) {
	s := newKeyScene(t, false)
	s.looks(t)
	other := &keyScene{accessScene: newAccessSceneOn(t, s.store, s.faults), box: s.box}
	other.p.setConfiguration(s.p.getConfiguration())
	other.p.httpClient = s.box.server.Client()
	key, err := other.p.makePublishKey(t.Context(), s.p.getConfiguration(), s.users[sceneLocked])
	require.NoError(t, err)
	before, _ := s.box.profile(key)
	s.newPassword(sceneLocked)
	s.p.checkPublishKeys(t.Context())
	after, _ := s.box.profile(key)
	require.NotEqual(t, before.token(), after.token())
}

// What Broadcast Box can't do for three people is no reason to leave out the
// others.
func TestOnePersonsFaultStopsNobodyElse(t *testing.T) {
	s := newKeyScene(t, false)
	var wanted string
	for i, userID := range []string{"uid-a", "uid-b", "uid-c", "uid-d"} {
		s.users[userID] = &model.User{Id: userID, Username: "somebody" + string(rune('a'+i)), Roles: model.SystemUserRoleId}
		wanted = s.setUp(t, userID)
	}
	before, _ := s.box.profile(wanted)
	for _, userID := range []string{"uid-a", "uid-b", "uid-c"} {
		s.account(userID, func(user *model.User) { user.DeleteAt = 1 })
	}
	s.newPassword("uid-d")
	s.box.refuseWith(func(r *http.Request) int {
		if r.Method == http.MethodPost && r.URL.Path == "/api/whip/profile" {
			return http.StatusInternalServerError
		}

		return 0
	})
	s.p.checkPublishKeys(t.Context())
	after, _ := s.box.profile(wanted)
	require.NotEqual(t, before.token(), after.token())
}

// However an admin's Unlink and a link crossed, nobody stays linked who is
// blocked.
func TestABlockedPersonIsUnlinkedByTheLook(t *testing.T) {
	s := newKeyScene(t, false)
	key := s.setUp(t, sceneLocked)
	s.unlinkAsAdmin("dan")
	profile, _ := s.box.profile(key)
	require.NoError(t, s.p.setLink(sceneLocked, key, profile.token()))
	s.p.checkPublishKeys(t.Context())
	level, _, err := s.p.accessOf(sceneLocked)
	require.NoError(t, err)
	require.Equal(t, accessLocked, level)
}

// Anybody with a token can save a title of any length straight on Broadcast
// Box, which must keep nobody's from being replaced. Replacing theirs empties it.
func TestAHugeTitleStopsNothing(t *testing.T) {
	s := newKeyScene(t, false)
	theirs, key := s.setUp(t, sceneLetIn), s.setUp(t, sceneLocked)
	old := s.token(t, sceneLocked, "/show")
	s.box.lock.Lock()
	s.box.files[0].motd = strings.Repeat("<", 1_500_000)
	s.box.lock.Unlock()
	s.newPassword(sceneLocked)
	s.p.checkPublishKeys(t.Context())
	profile, _ := s.box.profile(key)
	require.NotEqual(t, old, profile.token())

	s.unlinkAsAdmin(s.users[sceneLetIn].Username)
	profile, _ = s.box.profile(theirs)
	require.False(t, profile.public)
	require.Empty(t, profile.motd)
}

// Where Mattermost doesn't end sessions with a new password, one from before it
// may be whoever it was changed against, and is not handed the new token.
func TestASessionFromBeforeTheNewPassword(t *testing.T) {
	s := newKeyScene(t, false)
	s.setUp(t, sceneLocked)
	s.token(t, sceneLocked, "/show")
	s.account(sceneLocked, func(user *model.User) { user.LastPasswordUpdate = s.signedIn + 1 })
	s.p.checkPublishKeys(t.Context())
	for _, which := range []string{"/show", "/new"} {
		response := s.press(sceneLocked, which)
		requireRefused(t, response, http.StatusForbidden, "session", which)
		require.Contains(t, response.Body.String(), publishKeySignInText)
	}
	require.Equal(t, &publishKeyWord{Made: true, Replaced: true}, s.word(t, sceneLocked), "so that its owner is still told")

	// Where it does, the one session left is the one it was changed in.
	s.endsSessions = true
	s.token(t, sceneLocked, "/show")
	s.endsSessions, s.signedIn = false, s.signedIn+2
	s.token(t, sceneLocked, "/new")
}

// An admin unlinks somebody while Broadcast Box is making their token.
func TestAnUnlinkWhileStreamingIsBeingSetUp(t *testing.T) {
	s := newKeyScene(t, false)
	s.box.afterAdd = func() {
		blocked, err := s.p.blockPublishKey(sceneLocked, sceneLockedAdmin)
		require.True(t, blocked)
		require.NoError(t, err)
	}
	requireRefused(t, s.press(sceneLocked, ""), http.StatusForbidden, "blocked", "unlinked meanwhile")
	level, _, err := s.p.accessOf(sceneLocked)
	require.NoError(t, err)
	require.Equal(t, accessLocked, level)
	require.Empty(t, s.kv(kvLinkTokenPrefix+sceneLocked))

	s.p.checkPublishKeys(t.Context())
	require.True(t, s.record(t, sceneLocked).Closed)
}

// A token made here is good for one account, whoever pastes it.
func TestATokenMadeHereCannotBeTakenByPastingIt(t *testing.T) {
	s := newKeyScene(t, false)
	key := s.setUp(t, sceneLocked)
	token := s.token(t, sceneLocked, "/show")

	response := s.link(sceneLetIn, token)
	requireRefused(t, response, http.StatusForbidden, "not_yours", "somebody else")
	level, linked, err := s.p.accessOf(sceneLocked)
	require.NoError(t, err)
	require.Equal(t, accessLinked, level)
	require.Equal(t, key, linked)

	// Not even after its owner unlinked it, nor with the setting off; they
	// themselves can.
	s.set(func(cfg *configuration) { cfg.BroadcastBoxAdminToken = "" })
	require.Equal(t, http.StatusOK, s.unlink(sceneLocked).Code)
	requireRefused(t, s.link(sceneLetIn, token), http.StatusForbidden, "not_yours", "unlinked")
	require.Equal(t, http.StatusOK, s.link(sceneLocked, token).Code)
}

// Two servers of a cluster, pressed at the same moment, make one stream.
func TestTwoServersMakeOneStream(t *testing.T) {
	s := newKeyScene(t, false)
	other := &keyScene{accessScene: newAccessSceneOn(t, s.store, s.faults), box: s.box}
	other.p.setConfiguration(s.p.getConfiguration())
	other.p.httpClient = s.box.server.Client()

	// The other server's press lands between this one's list and its record.
	listed, err := s.p.listProfiles(t.Context(), s.p.getConfiguration())
	require.NoError(t, err)
	theirs, err := other.p.makePublishKey(t.Context(), s.p.getConfiguration(), s.users[sceneLocked])
	require.NoError(t, err)
	record, err := s.p.reservePublishKey(s.users[sceneLocked], listed)
	require.NoError(t, err)
	require.Equal(t, theirs, record.Key)
	require.Len(t, s.p.kvKeysWithPrefix(kvPublishKeyName), 1, "the name nobody uses is free again")
	require.Equal(t, theirs, s.setUp(t, sceneLocked))
	require.Equal(t, []string{theirs}, s.box.names())
}

// One change at a time, and nobody waits for ever.
func TestOnePublishKeyAtATime(t *testing.T) {
	s := newKeyScene(t, false)
	s.p.publishKeys().wait = 20 * time.Millisecond
	release, err := s.p.publishKeys().hold(t.Context())
	require.NoError(t, err)
	requireRefused(t, s.press(sceneLocked, ""), http.StatusServiceUnavailable, "busy", "held")
	release()
	s.setUp(t, sceneLocked)
}

// A record that can't be read keeps them out rather than letting them in.
func TestAPublishKeyRecordThatCannotBeRead(t *testing.T) {
	s := newKeyScene(t, false)
	for _, raw := range []string{"{", `{"v":2,"blockedAt":5}`} {
		s.setKV(kvPublishKeyUser+sceneLocked, []byte(raw))
		require.Nil(t, s.word(t, sceneLocked))
		requireRefused(t, s.press(sceneLocked, ""), http.StatusServiceUnavailable, accessCodeStore, raw)
		require.Equal(t, raw, string(s.kv(kvPublishKeyUser+sceneLocked)))
	}
}

func TestPublishKeysJob(t *testing.T) {
	s := newKeyScene(t, false)
	closed := make(chan struct{}, 1)
	var run func()
	s.p.publishKeys().schedule = func(_ cluster.JobPluginAPI, f func()) (clipsJob, error) {
		run = f

		return closer(func() error { closed <- struct{}{}; return nil }), nil
	}
	s.p.startPublishKeys()
	key := s.setUp(t, sceneLocked)
	_, err := s.p.blockPublishKey(sceneLocked, sceneLockedAdmin)
	require.NoError(t, err)
	run()
	profile, _ := s.box.profile(key)
	require.False(t, profile.public)

	s.p.stopPublishKeys()
	require.Len(t, closed, 1)
	_, err = s.p.changePublishKey(sceneLocked, func(record *publishKeyRecord) error { record.Closed = false; return nil })
	require.NoError(t, err)
	s.box.askedFor()
	run()
	require.Empty(t, s.box.askedFor(), "ended")

	s.p.publishKeys().schedule = func(cluster.JobPluginAPI, func()) (clipsJob, error) { return nil, errors.New("no") }
	s.p.startPublishKeys()
	s.p.stopPublishKeys()
}

type closer func() error

func (c closer) Close() error { return c() }

// The test of the admin token, with what is entered and not saved.
func TestTheAdminTokenIsTested(t *testing.T) {
	s := newKeyScene(t, false)
	s.box.add("videokey-dave", davesToken)
	try := func(changes string) string {
		response := s.serve(http.MethodPost, "/api/v1/admin/publish-keys/test", sceneLockedAdmin, `{"changes":`+changes+`}`, nil)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		var answer struct{ Done, Failed string }
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &answer))
		require.True(t, (answer.Done == "") != (answer.Failed == ""), response.Body.String())
		require.NotContains(t, response.Body.String(), davesToken)

		return answer.Done + answer.Failed
	}

	require.Equal(t, "Broadcast Box took the admin token. It has 1 reserved stream now.", try(`{}`))
	require.Equal(t, "Broadcast Box took the admin token. It has 1 reserved stream now.", try(`{"BroadcastBoxAdminToken":"`+redactedSetting+`"}`))
	require.Contains(t, try(`{"BroadcastBoxAdminToken":"wrong"}`), "did not take the admin token")
	require.Contains(t, try(`{"BroadcastBoxAdminToken":""}`), "Enter the admin token first")
	require.Contains(t, try(`{"BroadcastBoxURL":""}`), "Enter the address of Broadcast Box first")
	require.Contains(t, try(`{"BroadcastBoxURL":"http://127.0.0.1:1"}`), "did not answer")

	s.set(func(cfg *configuration) { cfg.BroadcastBoxAdminToken = "" })
	s.box.add("two", dansToken)
	require.Equal(t, "Broadcast Box took the admin token. It has 2 reserved streams now.", try(`{"BroadcastBoxAdminToken":" `+boxAdminToken+` "}`), "before it is saved")
	s.set(func(cfg *configuration) { cfg.BroadcastBoxAdminToken = boxAdminToken })
	for _, status := range []int{http.StatusForbidden, http.StatusNotFound, http.StatusFound, http.StatusMethodNotAllowed} {
		s.box.refuseWith(func(*http.Request) int { return status })
		require.Contains(t, try(`{}`), "keeps its admin address closed", fmt.Sprint(status))
	}
	s.box.refuseWith(nil)
	s.p.httpClient = &http.Client{Transport: emptyLists{s.box.server.Client().Transport}}
	require.Contains(t, try(`{}`), "could not list its reserved streams")

	requireRefused(t, s.serve(http.MethodPost, "/api/v1/admin/publish-keys/test", sceneLinked, `{}`, nil), http.StatusForbidden, "forbidden", "not an admin")
	require.Equal(t, http.StatusMethodNotAllowed, s.serve(http.MethodPut, "/api/v1/admin/publish-keys/test", sceneLockedAdmin, "", nil).Code)
	s.nothingLogged(t)
}

// Every open client asks again once streaming can be set up, or no longer.
func TestTheAdminTokenIsToldOf(t *testing.T) {
	s := newKeyScene(t, false)
	told := func() int {
		count := 0
		for _, call := range s.api.Calls {
			if call.Method == "PublishWebSocketEvent" && call.Arguments[0] == wsEventMe {
				count++
			}
		}

		return count
	}
	on := s.p.getConfiguration()
	off := on.Clone()
	off.BroadcastBoxAdminToken = ""
	before := told()
	s.p.peopleConfigured(on, off, off.WhipURL, true)
	require.Equal(t, before+1, told())
	s.p.peopleConfigured(off, off, off.WhipURL, true)
	require.Equal(t, before+1, told())
}

// The fixtures: what /access and /me say about setting up streaming, before
// and after, the answers of the buttons, and the refusals an app acts on.
func TestContractPublishKeys(t *testing.T) {
	s := newKeyScene(t, false)

	fixture := func(name, method, path, userID string) {
		t.Helper()
		response := s.serve(method, path, userID, "", nil)
		require.Equal(t, http.StatusOK, response.Code, name)
		contractFixture(t, name, response.Body.Bytes())
	}

	fixture("access-can-set-up.json", http.MethodGet, "/api/v1/access", sceneLocked)

	set := s.press(sceneLocked, "")
	require.Equal(t, http.StatusOK, set.Code)
	record, err := s.p.publishKeyOf(sceneLocked)
	require.NoError(t, err)
	contractFixture(t, "publish-key-set-up.json", []byte(strings.ReplaceAll(set.Body.String(), record.Key, "dan-x4k2m")))

	fixture("access-set-up.json", http.MethodGet, "/api/v1/access", sceneLocked)

	shown := s.press(sceneLocked, "/show")
	require.Equal(t, http.StatusOK, shown.Code)
	contractFixture(t, "publish-key-shown.json", shown.Body.Bytes())

	// Their account was off for a while and is back: the token in their OBS is
	// the one from before.
	_, err = s.p.changePublishKey(sceneLocked, func(record *publishKeyRecord) error {
		record.Unseen = true
		return nil
	})
	require.NoError(t, err)
	fixture("access-token-replaced.json", http.MethodGet, "/api/v1/access", sceneLocked)

	guest := s.press("uid-guest", "")
	require.Equal(t, http.StatusForbidden, guest.Code)
	contractFixture(t, "refusal-publish-key-guest.json", guest.Body.Bytes())
}
