package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// Let everybody in, the WHIP address and the name rule (everybody.go).

const sceneGuest = "uid-carol" // a guest account, on no list

// everybodyOn sets Let everybody in, and the WHIP address when one is given,
// on a scene's server.
func everybodyOn(s *accessScene, on bool, whip string) {
	cfg := s.p.getConfiguration().Clone()
	cfg.LetEverybodyIn = on
	cfg.WhipURL = whip
	cfg.normalize()
	s.p.setConfiguration(cfg)
}

// restoreNameRule puts the name rule back as it was when the test ends, for
// a test that saves the settings (OnConfigurationChange reads it from
// Mattermost's), so no other test finds the rule it left.
func restoreNameRule(t testing.TB) {
	was, _ := nameDisplay.Load().(string)
	t.Cleanup(func() { nameDisplay.Store(was) })
}

func withGuest(s *accessScene) {
	s.lock.Lock()
	defer s.lock.Unlock()

	s.users[sceneGuest] = &model.User{Id: sceneGuest, Username: "carol", FirstName: "Carol", Roles: model.SystemGuestRoleId}
}

func memberLookups(api *plugintest.API, userID string) int {
	count := 0
	for _, call := range api.Calls {
		if call.Method == "GetUser" && call.Arguments.String(0) == userID {
			count++
		}
	}

	return count
}

func accessOfTest(t *testing.T, s *accessScene, userID string) map[string]any {
	t.Helper()

	recorder := s.serve(http.MethodGet, "/api/v1/access", userID, "", nil)
	require.Equal(t, http.StatusOK, recorder.Code)

	var answer map[string]any
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &answer))

	return answer
}

// Off, nothing changes. On, every active account that is neither a guest nor
// a bot is a member; linked wins; a guest needs the list; the list names a
// member a member; a lookup is remembered for a minute; a store that does not
// answer is a 503, never a yes.
func TestLetEverybodyInLetsMembersIn(t *testing.T) {
	s := newAccessScene(t)
	withGuest(s)
	_, err := s.p.letIn(sceneGuest, sceneLockedAdmin, time.Now())
	require.NoError(t, err)

	levelOf := func(userID string) access {
		level, _, err := s.p.accessOf(userID)
		require.NoError(t, err, userID)

		return level
	}

	require.Equal(t, accessLocked, levelOf(sceneLocked), "off: no token, no list, locked")
	require.Zero(t, memberLookups(s.api, sceneLocked), "off: nobody's account is looked up")

	everybodyOn(s, true, "")
	require.Equal(t, accessMember, levelOf(sceneLocked))
	require.Equal(t, "letIn", accessMember.String(), "an app that knows three words lets a member watch")
	require.Equal(t, accessMember, levelOf(sceneLetIn), "on the list and not a guest: a member all the same")
	require.Equal(t, accessLinked, levelOf(sceneLinked), "linked wins")
	require.Equal(t, accessLetIn, levelOf(sceneGuest), "a guest is let in by the list alone")
	require.Equal(t, accessLocked, levelOf("uid-bot"))
	require.Equal(t, accessLocked, levelOf("uid-old"), "deactivated")
	require.Equal(t, accessLocked, levelOf("uid-nobody"), "an account that has gone")

	_, err = s.p.letOut(sceneGuest)
	require.NoError(t, err)
	require.Equal(t, accessLocked, levelOf(sceneGuest), "a guest off the list is locked")

	// Remembered for a minute.
	before := memberLookups(s.api, sceneLocked)
	require.Equal(t, accessMember, levelOf(sceneLocked))
	require.Equal(t, before, memberLookups(s.api, sceneLocked))
	s.advance(memberTTL)
	require.Equal(t, accessMember, levelOf(sceneLocked))
	require.Equal(t, before+1, memberLookups(s.api, sceneLocked))

	// A store that does not answer is the store's 503.
	s.advance(memberTTL)
	s.failUser(sceneLocked, true)
	_, _, err = s.p.accessOf(sceneLocked)
	require.Error(t, err)
	requireRefused(t, s.serve(http.MethodGet, "/api/v1/accounts", sceneLocked, "", nil),
		http.StatusServiceUnavailable, accessCodeStore, "the store did not answer")
	s.failUser(sceneLocked, false)

	// /access and /me say so, and nothing else changes for anybody else.
	member := accessOfTest(t, s, sceneLocked)
	require.Equal(t, "letIn", member["access"])
	require.Equal(t, true, member["everybody"])
	require.Equal(t, []any{"vote", "join", "awards"}, member["can"])

	me := meOf(t, s.p, sceneLocked)
	require.Equal(t, "letIn", me["access"])
	require.Equal(t, true, me["everybody"])
	require.Equal(t, []any{"vote", "join", "awards"}, me["can"])

	for _, caller := range []string{sceneLinked, sceneGuest, "uid-bot"} {
		answer := accessOfTest(t, s, caller)
		require.NotContains(t, answer, "everybody", caller)
		require.NotContains(t, answer, "can", caller)
	}

	everybodyOn(s, false, "")
	s.p.everybodyChanged()
	answer := accessOfTest(t, s, sceneLocked)
	require.Equal(t, "locked", answer["access"], "off again: locked at once")
	require.NotContains(t, answer, "everybody")
}

// What a member may do: watch, upvote and join; never what is for linked
// people. Somebody on the list still only watches.
func TestWhatAMemberMayDo(t *testing.T) {
	s := newAccessScene(t)
	everybodyOn(s, true, "")

	passes, _ := s.gate(http.MethodGet, "/api/v1/accounts", sceneLocked, nil)
	require.True(t, passes, "a member watches")
	passes, _ = s.gate(http.MethodPost, "/api/v1/whep", sceneLocked, nil)
	require.True(t, passes)

	for _, route := range [][2]string{
		{http.MethodPost, "/api/v1/nowplaying"},
		{http.MethodPost, "/api/v1/schedule"},
		{http.MethodPost, "/api/v1/stills"},
		{http.MethodPost, "/api/v1/twitch/connect-ticket"},
		{http.MethodPost, "/api/v1/twitch/app-connect"},
		{http.MethodPost, "/api/v1/twitch/app-finish"},
		{http.MethodGet, "/api/v1/watch/popout"},
	} {
		passes, recorder := s.gate(route[0], route[1], sceneLocked, nil)
		require.False(t, passes, route[1])
		requireRefused(t, recorder, http.StatusForbidden, accessCodeWatchOnly, route[1])
	}

	// Joining a plan: the handler's own rule.
	recorder := httptest.NewRecorder()
	require.True(t, s.p.requireLinkedOr(recorder, sceneLocked, joinNeedsLink, true), "a member joins")
	recorder = httptest.NewRecorder()
	require.False(t, s.p.requireLinkedStream(recorder, sceneLocked, joinNeedsLink), "but does not plan")
	requireRefused(t, recorder, http.StatusForbidden, accessCodeWatchOnly, "planning")

	everybodyOn(s, false, "")
	s.p.everybodyChanged()
	recorder = httptest.NewRecorder()
	require.False(t, s.p.requireLinkedOr(recorder, sceneLetIn, joinNeedsLink, true), "somebody on the list does not join")
	requireRefused(t, recorder, http.StatusForbidden, accessCodeWatchOnly, "on the list")

	// The upvote's class: members and linked people, never the list, and a
	// refusal remembered for a watch-only reader is still a refusal there.
	_, member := refusedFromMemory(routeMember, accessRefusal{level: accessMember})
	require.False(t, member)
	_, listed := refusedFromMemory(routeMember, accessRefusal{level: accessLetIn})
	require.True(t, listed)
}

// While on, /me tells a linked person who would be a member after unlinking
// that they would still be let in, and as a member: the panel's confirmation
// then says so and keeps their streams playing. A linked guest on no list
// would be locked, and is told so. After the unlink /me says letIn.
func TestALinkedMemberUnlinksToMember(t *testing.T) {
	s := newAccessScene(t)
	withGuest(s)
	linkForTest(s.store, sceneGuest, "videokey-carol")

	me := meOf(t, s.p, sceneLinked)
	require.Equal(t, false, me["alsoLetIn"], "off, and not on the list")
	require.NotContains(t, me, "alsoMember")

	everybodyOn(s, true, "")
	me = meOf(t, s.p, sceneLinked)
	require.Equal(t, "linked", me["access"])
	require.Equal(t, true, me["alsoLetIn"], "on: a member after unlinking")
	require.Equal(t, true, me["alsoMember"])
	require.NotContains(t, me, "everybody", "still linked, so not a member yet")

	guest := meOf(t, s.p, sceneGuest)
	require.Equal(t, "linked", guest["access"])
	require.Equal(t, false, guest["alsoLetIn"], "a guest on no list would be locked")
	require.NotContains(t, guest, "alsoMember")

	recorder := s.serve(http.MethodDelete, "/api/v1/me/link", sceneLinked, "", nil)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())

	after := meOf(t, s.p, sceneLinked)
	require.Equal(t, "letIn", after["access"])
	require.Equal(t, true, after["everybody"])
	require.NotContains(t, after, "alsoLetIn")
	require.NotContains(t, after, "alsoMember")
}

// While on, an admin's unlink of somebody who is not a guest says they are
// still a member; a guest who is on no list is locked.
func TestAnAdminUnlinkSaysAMemberStaysOne(t *testing.T) {
	s := newAccessScene(t)
	withGuest(s)
	linkForTest(s.store, sceneGuest, "videokey-carol")
	everybodyOn(s, true, "")
	s.p.everybodyChanged()

	unlink := func(username string) *httptest.ResponseRecorder {
		return s.serve(http.MethodPost, "/api/v1/admin/unlink", sceneLockedAdmin, `{"username":"`+username+`"}`, nil)
	}

	response := unlink("dave")
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.JSONEq(t, `{"ok":true,"wasLinked":true,"letIn":true,"member":true}`, response.Body.String())
	require.Equal(t, true, meOf(t, s.p, sceneLinked)["everybody"], "a member at once")

	response = unlink("carol")
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.JSONEq(t, `{"ok":true,"wasLinked":true,"letIn":false,"member":false}`, response.Body.String(), "a guest is never a member")
}

// While on, a member's upvote counts as a linked person's: on the clip, for
// Best Clipper and for the three kept clips. Off, it stops counting, and the
// three are worked out again.
func TestMembersVotesCountOnlyWhileOn(t *testing.T) {
	w := newClipsWorld(t, "uid-bob", "uid-alice")
	setClipsClock(w.p, clipsNow)
	clipsAdmins(w.api)
	for _, member := range []string{"uid-carol", "uid-dave", "uid-erin"} {
		w.person(member)
	}
	setOn := func(on bool) {
		cfg := w.p.getConfiguration().Clone()
		cfg.LetEverybodyIn = on
		cfg.KeepTopClips = true
		w.p.setConfiguration(cfg)
		w.p.everybodyChanged()
		w.p.clips().background.Wait()
	}
	w.p.clips().markRunning()
	t.Cleanup(w.p.clips().stopRunning)
	vote := func(userID, clipID string) *httptest.ResponseRecorder {
		return w.call(t, userID, clipCall{method: http.MethodPost, target: clipsPath + "/vote?id=" + clipID, body: `{"up":true}`})
	}

	published := clipsNow.Add(-time.Hour)
	w.seed(t, &clipsDoc{V: 1, Rev: 1, Clips: []clipEntry{
		testClip(clipA, "uid-bob", published, votesAt(published, "uid-alice")),
		testClip(clipB, "uid-bob", published, votesAt(published.Add(time.Second), "uid-alice")),
		testClip(clipC, "uid-bob", published, nil),
		testClip(clipD, "uid-bob", published, nil),
	}, Retention: retentionRecord{Days: 30}})

	setOn(false)
	requireClipError(t, vote("uid-carol", clipC), http.StatusForbidden, clipErrLocked, "off: Carol is locked")

	setOn(true)
	for _, member := range []string{"uid-carol", "uid-dave", "uid-erin"} {
		response := vote(member, clipC)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	}
	response := vote("uid-carol", clipD)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())

	w.p.lookUpClipPeople(clipPeopleOf(w.stored(t)), clipsNow, true)
	w.recompute(t, clipsNow)
	require.True(t, w.counts(t)("uid-carol"))
	require.Equal(t, []string{clipC, clipA, clipB}, topIDsOf(w.stored(t)), "three members' upvotes put C first")

	views := readerViews(t, w, clipsNow)
	require.Equal(t, 3, views[clipC].Upvotes)
	require.Equal(t, 1, views[clipD].Upvotes)

	// Once what the gate noted is too old, or on another node, the lookup
	// asks again, and a member still counts.
	later := clipsNow.Add(clipPeopleTTL + time.Minute)
	setClipsClock(w.p, later)
	w.p.lookUpClipPeople(clipPeopleOf(w.stored(t)), later, true)
	w.recompute(t, later)
	require.True(t, w.counts(t)("uid-carol"), "asked again: a member counts")
	require.Equal(t, []string{clipC, clipA, clipB}, topIDsOf(w.stored(t)))
	setClipsClock(w.p, clipsNow)

	// A member's own view offers the upvote, and nothing else a linked
	// person has.
	reading, err := w.p.readClips(clipsNow, w.p.clipNamesNow(clipsNow))
	require.NoError(t, err)
	mine := reading.viewOf(reading.doc.clip(clipA), w.p.clipViewerOf("uid-carol", "", clipsNow))
	require.True(t, mine.CanVote)
	require.False(t, mine.CanReport)
	require.False(t, mine.CanShare)
	require.False(t, mine.CanDelete)
	require.False(t, mine.CanDownload)

	// Switching it off works the three out again by itself.
	setOn(false)
	require.Equal(t, []string{clipA, clipB}, topIDsOf(w.stored(t)), "C drops out of the three")
	require.False(t, w.counts(t)("uid-carol"), "off: her vote stops counting")
	views = readerViews(t, w, clipsNow)
	require.Zero(t, views[clipC].Upvotes)
	require.NotZero(t, views[clipC].ExpiresAt, "and goes at its time")
}

// While on, a member's watching is remembered for the board and paid, but
// never on the stream matched to them; off, it is neither.
func TestMembersWatchingCounts(t *testing.T) {
	s := newAccessScene(t)
	origin, issued := fakeWHEPOrigin(t)
	defer origin.Close()
	s.p.httpClient = origin.Client()
	cfg := s.p.getConfiguration().Clone()
	cfg.BroadcastBoxURL = origin.URL
	cfg.ShowWatchers = false
	cfg.TopWatchers = true
	cfg.LetEverybodyIn = true
	s.p.setConfiguration(cfg)

	dave := s.p.streamHandle("videokey-dave")
	dan := s.p.streamHandle("videokey-dan")
	whep := func(userID, handle string) int {
		return s.serve(http.MethodPost, "/api/v1/whep", userID, viewerOffer, map[string]string{"X-Stream-Handle": handle}).Code
	}

	require.Equal(t, http.StatusOK, whep(sceneLocked, dave))
	require.Equal(t, map[string]string{issued()[0]: sceneLocked}, rememberedSessions(s.p.watchers()), "a member is remembered for the board")
	require.True(t, s.p.linkedNow()(sceneLocked))

	s.p.watchers().record("sess-dan", sceneLocked, dan, s.now)
	raw := []bbStream{rawWatched("videokey-dave", issued()[0]), rawWatched("videokey-dan", "sess-dan")}
	paid := s.p.watchingNow(raw, s.p.getSnapshot().Streams, cfg, s.now).snoopers
	require.Contains(t, paid, sceneLocked, "a member watching Dave is paid")

	own := s.p.watchingNow([]bbStream{rawWatched("videokey-dan", "sess-dan")}, s.p.getSnapshot().Streams, cfg, s.now).snoopers
	require.NotContains(t, own, sceneLocked, "never for the stream whose user id is theirs")

	off := cfg.Clone()
	off.LetEverybodyIn = false
	s.p.setConfiguration(off)
	s.p.everybodyChanged()
	paid = s.p.watchingNow(raw, s.p.getSnapshot().Streams, off, s.now).snoopers
	require.NotContains(t, paid, sceneLocked, "off: nothing")
	require.False(t, s.p.linkedNow()(sceneLocked))
}

// Only linked people and members upvote: somebody on the let-in list does
// not, with the setting off or on, nor a guest the list lets in. The cards of
// shared clips offer the upvote to a member.
func TestOnlyMembersUpvote(t *testing.T) {
	w := newClipsWorld(t, "uid-bob")
	setClipsClock(w.p, clipsNow)
	clipsAdmins(w.api)
	for _, person := range []string{"uid-carol", "uid-dave", "uid-erin"} {
		w.person(person)
	}
	w.changeUser("uid-erin", func(user *model.User) { user.Roles = model.SystemGuestRoleId })
	for _, listed := range []string{"uid-carol", "uid-erin"} {
		_, err := w.p.letIn(listed, "uid-victor", clipsNow)
		require.NoError(t, err)
	}
	setOn := func(on bool) {
		cfg := w.p.getConfiguration().Clone()
		cfg.LetEverybodyIn = on
		w.p.setConfiguration(cfg)
		w.p.everybodyChanged()
	}
	vote := func(userID string) *httptest.ResponseRecorder {
		return w.call(t, userID, clipCall{method: http.MethodPost, target: clipsPath + "/vote?id=" + clipA, body: `{"up":true}`})
	}
	w.seed(t, &clipsDoc{V: 1, Rev: 1, Clips: []clipEntry{
		testClip(clipA, "uid-bob", clipsNow.Add(-time.Hour), nil),
	}, Retention: retentionRecord{Days: 30}})

	setOn(false)
	requireClipError(t, vote("uid-carol"), http.StatusForbidden, clipErrWatchOnly, "on the list, the setting off")
	require.False(t, cardsFor(t, w, "uid-carol", clipA)[clipA].CanVote)

	setOn(true)
	requireClipError(t, vote("uid-erin"), http.StatusForbidden, clipErrWatchOnly, "a guest the list lets in")
	require.False(t, cardsFor(t, w, "uid-erin", clipA)[clipA].CanVote)
	require.True(t, cardsFor(t, w, "uid-dave", clipA)[clipA].CanVote, "a member's card offers the upvote")
	response := vote("uid-dave")
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	response = vote("uid-carol")
	require.Equal(t, http.StatusOK, response.Code, "on the list and not a guest: a member")
}

// A member's voice is not taken away for want of a link while the setting is
// on; off, a member who is on no list is locked, and it is.
func TestAMembersVoiceStays(t *testing.T) {
	s := newAccessScene(t)
	everybodyOn(s, true, "")

	gone, answered := s.p.voiceAccessGone(sceneLocked)
	require.True(t, answered)
	require.False(t, gone, "a member")

	everybodyOn(s, false, "")
	s.p.everybodyChanged()
	gone, answered = s.p.voiceAccessGone(sceneLocked)
	require.True(t, answered)
	require.True(t, gone, "off: locked")
}

// A member sees and chooses their own awards and achievements; somebody on
// the let-in list, a guest the list lets in and anybody locked do not.
func TestAMemberHasTheirOwnAwards(t *testing.T) {
	s := newAccessScene(t)
	withGuest(s)
	_, err := s.p.letIn(sceneGuest, sceneLockedAdmin, time.Now())
	require.NoError(t, err)

	routes := [][3]string{
		{http.MethodGet, "/api/v1/awards/mine", ""},
		{http.MethodGet, "/api/v1/achievements/mine", ""},
		{http.MethodPost, "/api/v1/awards/display", `{}`},
	}
	refused := func(userID, code, about string) {
		for _, route := range routes {
			requireRefused(t, s.serve(route[0], route[1], userID, route[2], nil), http.StatusForbidden, code, about+" "+route[1])
		}
	}

	refused(sceneLetIn, accessCodeWatchOnly, "on the list, the setting off:")
	refused(sceneLocked, accessCodeLocked, "locked:")

	everybodyOn(s, true, "")
	s.p.everybodyChanged()
	for _, route := range routes {
		recorder := s.serve(route[0], route[1], sceneLocked, route[2], nil)
		require.Equal(t, http.StatusOK, recorder.Code, "a member: %s %s", route[1], recorder.Body.String())
	}
	refused(sceneGuest, accessCodeWatchOnly, "a guest the list lets in:")

	// The handler's own rule for a choice, behind the gate.
	recorder := httptest.NewRecorder()
	require.True(t, s.p.requireLinkedOr(recorder, sceneLocked, awardNeedsLink, true))

	everybodyOn(s, false, "")
	s.p.everybodyChanged()
	refused(sceneLocked, accessCodeLocked, "off again:")
}

// The name rule follows Mattermost's Teammate Name Display.
func TestDisplayNameFollowsTheNameRule(t *testing.T) {
	restoreNameRule(t)

	both := &model.User{Username: "alice", Nickname: "Ali", FirstName: "Alice", LastName: "Example"}
	bare := &model.User{Username: "bob"}
	full := &model.User{Username: "erin", FirstName: "Erin"}

	for _, row := range []struct {
		rule             *string
		both, bare, full string
	}{
		{nil, "Ali", "bob", "Erin"},
		{model.NewPointer(model.ShowNicknameFullName), "Ali", "bob", "Erin"},
		{model.NewPointer(model.ShowUsername), "alice", "bob", "erin"},
		{model.NewPointer(model.ShowFullName), "Alice Example", "bob", "Erin"},
	} {
		setNameDisplay(row.rule)
		require.Equal(t, row.both, displayNameOf(both))
		require.Equal(t, row.bare, displayNameOf(bare))
		require.Equal(t, row.full, displayNameOf(full))
	}

	// Read on every save of the settings.
	p := &Plugin{}
	api := &plugintest.API{}
	p.SetAPI(api)
	mattermost := &model.Config{}
	mattermost.TeamSettings.TeammateNameDisplay = model.NewPointer(model.ShowUsername)
	api.On("GetConfig").Return(mattermost)
	p.peopleConfigured(nil, &configuration{}, "", false)
	require.Equal(t, "alice", displayNameOf(both))
}

// A name is one line, of no more than Mattermost takes, without what would turn
// it round.
func TestADisplayNameIsOneLine(t *testing.T) {
	restoreNameRule(t)
	setNameDisplay(nil)

	for _, row := range []struct {
		user model.User
		want string
	}{
		{model.User{Nickname: " Cleo\n\n# Anna\r\n\tof  the\u2028hill "}, "Cleo # Anna of the hill"},
		{model.User{Nickname: "Cleo" + strings.Repeat("\n", 40)}, "Cleo"},
		{model.User{Nickname: "\u202eoelC\u202c\u2066 \x00\x1bB\u2069"}, "oelC B"},
		{model.User{Nickname: "\n\u202e\n", FirstName: "Cleo\n", LastName: "\nExample"}, "Cleo Example"},
		{model.User{Nickname: "\n", FirstName: "\n", LastName: "\u2029"}, "cleo"},

		// What is no line break stays as it is.
		{model.User{Nickname: "كليو · Cléo 👩‍💻"}, "كليو · Cléo 👩‍💻"},
		{model.User{FirstName: strings.Repeat("a", 64), LastName: strings.Repeat("b", 64)}, strings.Repeat("a", 64) + " " + strings.Repeat("b", 64)},
		{model.User{Nickname: strings.Repeat("é", 5000)}, strings.Repeat("é", maxDisplayName) + "…"},
	} {
		row.user.Username = "cleo"
		require.Equal(t, row.want, displayNameOf(&row.user))
	}
}

func TestTheWhipAddressIsCleaned(t *testing.T) {
	for raw, want := range map[string]string{
		"https://tv.example.com/api/whip":           "https://tv.example.com/api/whip",
		"  https://tv.example.com/api/whip/":        "https://tv.example.com/api/whip",
		"https://tv.example.com:8443/whip":          "https://tv.example.com:8443/whip",
		"HTTPS://TV.Example.COM/Api/WHIP":           "https://tv.example.com/Api/WHIP",
		"Https://tv.example.com:8443/whip/":         "https://tv.example.com:8443/whip",
		"https://tëst.example/api/whip":             "https://tëst.example/api/whip",
		"https://TËST.Example/api/whip":             "https://tëst.example/api/whip",
		"https://xn--tst-jma.example/api/whip":      "https://xn--tst-jma.example/api/whip",
		"HTTPS://XN--TST-JMA.EXAMPLE/Api/Whip":      "https://xn--tst-jma.example/Api/Whip",
		"https://tv.example.com/Wïp/Live":           "https://tv.example.com/Wïp/Live",
		"https://[2001:DB8::1]:8443/whip":           "https://[2001:db8::1]:8443/whip",
		"https://[2001:db8::1]/api/whip/":           "https://[2001:db8::1]/api/whip",
		"":                                          "",
		"http://tv.example.com/api/whip":            "",
		"https://alice:secret@tv.example.com":       "",
		"https://tv.example.com/api/whip?token=abc": "",
		"https://tv.example.com/api/whip#abc":       "",
		"https:///api/whip":                         "",
		"tv.example.com/api/whip":                   "",
		"https://tv.example.com/a b":                "",
		"ftp://tv.example.com":                      "",
	} {
		require.Equal(t, want, cleanWhipURL(raw), raw)
	}
}

// The address goes to whoever may open the panel while it is set: linked,
// let in by the list, members; never somebody locked.
func TestTheWhipAddressGoesToWhoeverMayOpenThePanel(t *testing.T) {
	s := newAccessScene(t)
	withGuest(s)

	for _, caller := range sceneCallers {
		require.NotContains(t, accessOfTest(t, s, caller), "whip", "unset: %s", caller)
	}

	everybodyOn(s, false, "https://tv.example.com/api/whip")
	want := map[string]bool{sceneLinked: true, sceneLinkedAdmin: true, sceneLetIn: true, sceneLetInAdmin: true}
	for _, caller := range append(sceneCallers, sceneGuest) {
		answer := accessOfTest(t, s, caller)
		me := meOf(t, s.p, caller)
		if want[caller] {
			require.Equal(t, "https://tv.example.com/api/whip", answer["whip"], caller)
			require.Equal(t, "https://tv.example.com/api/whip", me["whip"], caller)
		} else {
			require.NotContains(t, answer, "whip", caller)
			require.NotContains(t, me, "whip", caller)
		}
	}

	everybodyOn(s, true, "https://tv.example.com/api/whip")
	require.Equal(t, "https://tv.example.com/api/whip", accessOfTest(t, s, sceneLocked)["whip"], "a member")
	require.NotContains(t, accessOfTest(t, s, sceneGuest), "whip", "a guest on no list is locked")
}

// A WHIP address that is not shown is warned of once until it changes; a
// change of the address or of Let everybody in tells every open client.
func TestPeopleSettingsTellEverybody(t *testing.T) {
	restoreNameRule(t)
	whipWarnedOf.Store("")
	t.Cleanup(func() { whipWarnedOf.Store("") })

	p := &Plugin{}
	api := &plugintest.API{}
	p.SetAPI(api)
	api.On("GetConfig").Return(&model.Config{})
	api.On("LogWarn", whipRefusedText).Return()
	api.On("PublishWebSocketEvent", wsEventMe, mock.Anything, mock.Anything).Return()
	api.On("GetBundlePath").Return("", nil).Maybe()
	api.On("KVGet", mock.Anything).Return(nil, nil).Maybe()
	api.On("LogDebug", mock.Anything).Return().Maybe()

	bad := &configuration{WhipURL: "http://tv.example.com/api/whip"}
	bad.normalize()
	p.peopleConfigured(nil, bad, "http://tv.example.com/api/whip", false)
	p.peopleConfigured(bad, bad, "http://tv.example.com/api/whip", false)
	api.AssertNumberOfCalls(t, "LogWarn", 1)

	good := &configuration{WhipURL: "https://tv.example.com/api/whip"}
	good.normalize()
	p.peopleConfigured(bad, good, good.WhipURL, true)
	api.AssertNumberOfCalls(t, "PublishWebSocketEvent", 1)

	p.peopleConfigured(good, good, good.WhipURL, true)
	api.AssertNumberOfCalls(t, "PublishWebSocketEvent", 1) // nothing changed: nobody told

	p.peopleConfigured(good, bad, "http://tv.example.com/api/whip", true)
	api.AssertNumberOfCalls(t, "LogWarn", 2) // bad again after a good one: warned again
	api.AssertNumberOfCalls(t, "PublishWebSocketEvent", 2)
}

// The fixtures: a member's /access, and the WHIP address on /access and /me.
func TestContractEverybodyAndWhip(t *testing.T) {
	s := newAccessScene(t)

	everybodyOn(s, true, "")
	member := s.serve(http.MethodGet, "/api/v1/access", sceneLocked, "", nil)
	require.Equal(t, http.StatusOK, member.Code)
	contractFixture(t, "access-everybody.json", member.Body.Bytes())

	everybodyOn(s, false, "https://tv.example.com/api/whip")
	access := s.serve(http.MethodGet, "/api/v1/access", sceneLetIn, "", nil)
	require.Equal(t, http.StatusOK, access.Code)
	contractFixture(t, "access-whip.json", access.Body.Bytes())

	me := s.serve(http.MethodGet, "/api/v1/me", sceneLinked, "", nil)
	require.Equal(t, http.StatusOK, me.Code)
	contractFixture(t, "me-whip.json", me.Body.Bytes())
}

// fillAwardChoices adds count member accounts, from uid-member-000, and has
// each post a choice of show.
func fillAwardChoices(t *testing.T, s *accessScene, from, count int, show string) {
	t.Helper()

	s.lock.Lock()
	for i := from; i < from+count; i++ {
		id := fmt.Sprintf("uid-member-%03d", i)
		s.users[id] = &model.User{Id: id, Username: fmt.Sprintf("member%03d", i)}
	}
	s.lock.Unlock()

	for i := from; i < from+count; i++ {
		id := fmt.Sprintf("uid-member-%03d", i)
		recorder := s.serve(http.MethodPost, "/api/v1/awards/display", id, show, nil)
		require.Equal(t, http.StatusOK, recorder.Code, "%s: %s", id, recorder.Body.String())
	}
}

func storedAwardChoices(t *testing.T, s *accessScene) map[string]awardPref {
	t.Helper()

	raw, appErr := s.p.API.KVGet(kvAwardPrefs)
	require.Nil(t, appErr)
	doc, ok := decodeAwardPrefs(raw)
	require.True(t, ok)

	return doc.Entries
}

// Members never keep a linked person from choosing their awards: an empty
// choice from somebody who holds nothing takes no place in the list, and a
// full list makes room for a linked person by dropping the oldest member's
// choice, while a member is refused. With the setting off, the members'
// choices no longer count and make room for anybody.
func TestMembersNeverFillTheAwardList(t *testing.T) {
	s := newAccessScene(t)
	everybodyOn(s, true, "")
	s.p.everybodyChanged()

	fillAwardChoices(t, s, 0, maxAwardPrefs, `{"show":[]}`)
	require.Zero(t, len(storedAwardChoices(t, s)), "an empty choice from somebody who holds nothing stays Automatic")

	recorder := s.serve(http.MethodPost, "/api/v1/awards/display", sceneLinked, `{"show":["alltime"]}`, nil)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	recorder = s.serve(http.MethodPost, "/api/v1/awards/display", sceneLinked, `{"show":[]}`, nil)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	require.Equal(t, []string{}, storedAwardChoices(t, s)[sceneLinked].Show, "an empty choice over a choice is kept")

	fillAwardChoices(t, s, 0, maxAwardPrefs-1, `{"show":["alltime"]}`)
	require.Len(t, storedAwardChoices(t, s), maxAwardPrefs)

	s.lock.Lock()
	s.users["uid-member-late"] = &model.User{Id: "uid-member-late", Username: "late"}
	s.lock.Unlock()
	recorder = s.serve(http.MethodPost, "/api/v1/awards/display", "uid-member-late", `{"show":["alltime"]}`, nil)
	requireRefused(t, recorder, http.StatusServiceUnavailable, "full", "a member does not take another member's place")

	recorder = s.serve(http.MethodPost, "/api/v1/awards/display", sceneLinkedAdmin, `{"show":["alltime"]}`, nil)
	require.Equal(t, http.StatusOK, recorder.Code, "a linked person after %d choices: %s", maxAwardPrefs, recorder.Body.String())
	stored := storedAwardChoices(t, s)
	require.Len(t, stored, maxAwardPrefs)
	require.Contains(t, stored, sceneLinkedAdmin)
	require.Contains(t, stored, sceneLinked, "a linked person's choice is never dropped for another")
	require.NotContains(t, stored, "uid-member-000", "the oldest member's choice made room")

	// Off: the members' choices no longer count, and make room at once.
	everybodyOn(s, false, "")
	s.p.everybodyChanged()
	linkForTest(s.store, sceneLetIn, "videokey-erin")
	recorder = s.serve(http.MethodPost, "/api/v1/awards/display", sceneLetIn, `{"show":["alltime"]}`, nil)
	require.Equal(t, http.StatusOK, recorder.Code, "a linked person after Let everybody in is off: %s", recorder.Body.String())
	stored = storedAwardChoices(t, s)
	require.Len(t, stored, 3, "only linked people's choices are left")
	require.Contains(t, stored, sceneLetIn)
}

// An empty choice from somebody who has not chosen but holds an award is
// stored, so their awards stop showing.
func TestAnEmptyChoiceFromAHolderIsKept(t *testing.T) {
	s := newAccessScene(t)
	s.p.setSnapshot(&snapshot{AllTime: []leaderEntry{{Rank: 1, UserID: sceneLinked}}})

	recorder := s.serve(http.MethodPost, "/api/v1/awards/display", sceneLinked, `{"show":[]}`, nil)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())

	var answer awardDisplayResponse
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &answer))
	require.NotNil(t, answer.Show, "the answer says none, not Automatic")
	require.Empty(t, answer.Show)

	stored := storedAwardChoices(t, s)
	require.Contains(t, stored, sceneLinked, "a holder's empty choice is stored")
	require.Equal(t, []string{}, stored[sceneLinked].Show)
}

// While Let everybody in is on, the choice of somebody who is no longer a
// member makes room in a full list.
func TestANonMembersChoiceMakesRoomWhileEverybodyIsOn(t *testing.T) {
	s := newAccessScene(t)
	everybodyOn(s, true, "")
	s.p.everybodyChanged()

	fillAwardChoices(t, s, 0, maxAwardPrefs, `{"show":["alltime"]}`)
	require.Len(t, storedAwardChoices(t, s), maxAwardPrefs)

	s.lock.Lock()
	s.users["uid-member-007"].DeleteAt = 5
	s.users["uid-member-late"] = &model.User{Id: "uid-member-late", Username: "late"}
	s.lock.Unlock()
	s.p.accessCache().forgetAll()

	recorder := s.serve(http.MethodPost, "/api/v1/awards/display", "uid-member-late", `{"show":["alltime"]}`, nil)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	stored := storedAwardChoices(t, s)
	require.NotContains(t, stored, "uid-member-007", "a deactivated member's choice made room")
	require.Contains(t, stored, "uid-member-late")
}

// Switching Let everybody in off removes the choices of everybody not linked.
func TestMembersAwardChoicesGoWhenEverybodyIsOff(t *testing.T) {
	s := newAccessScene(t)
	on := s.p.getConfiguration().Clone()
	on.LetEverybodyIn = true
	on.normalize()
	s.p.setConfiguration(on)

	fillAwardChoices(t, s, 0, 3, `{"show":["alltime"]}`)
	recorder := s.serve(http.MethodPost, "/api/v1/awards/display", sceneLinked, `{"show":["month"]}`, nil)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	require.Len(t, storedAwardChoices(t, s), 4)

	s.p.dropMemberAwardChoices()
	require.Len(t, storedAwardChoices(t, s), 4, "nothing goes while the setting is on")

	off := on.Clone()
	off.LetEverybodyIn = false
	off.normalize()
	s.p.setConfiguration(off)
	s.p.peopleConfigured(on, off, "", true)

	require.Eventually(t, func() bool {
		stored := storedAwardChoices(t, s)

		return len(stored) == 1 && stored[sceneLinked].Show[0] == "month"
	}, 5*time.Second, 10*time.Millisecond, "only the linked person's choice is left")
}
