package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/stretchr/testify/require"
)

const (
	allDayToken = "33333333-3333-4333-8333-333333333333"
	erinsToken  = "44444444-4444-4444-8444-444444444444"

	takeOverPath = "/api/v1/admin/publish-keys/take-over"
	resetPath    = "/api/v1/admin/publish-keys/reset"
)

// byHand is a stream an admin reserved on Broadcast Box, and whose token its
// owner linked.
func (s *keyScene) byHand(t *testing.T, userID, key, token string) {
	t.Helper()

	s.box.add(key, token)
	require.Equal(t, http.StatusOK, s.link(userID, token).Code)
}

func (s *keyScene) people(t *testing.T) publishKeysResponse {
	t.Helper()

	answer := s.serve(http.MethodGet, "/api/v1/admin/publish-keys", sceneLockedAdmin, "", map[string]string{"X-Requested-With": "XMLHttpRequest"})
	require.Equal(t, http.StatusOK, answer.Code, answer.Body.String())
	require.NotRegexp(t, regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-4`), answer.Body.String(), "a bearer token")
	var listed publishKeysResponse
	require.NoError(t, json.Unmarshal(answer.Body.Bytes(), &listed))

	return listed
}

func (s *keyScene) take(t *testing.T, body string) takenPublishKeys {
	t.Helper()

	response := s.serve(http.MethodPost, takeOverPath, sceneLockedAdmin, body, nil)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Equal(t, "no-store", response.Header().Get("Cache-Control"))
	var answer takenPublishKeys
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &answer))
	require.True(t, answer.OK)
	require.NotNil(t, answer.Failed)

	return answer
}

func one(userID string) string { return `{"userId":"` + userID + `"}` }

// A stream made by hand is looked after like one made here once it is taken
// over, with its name and its token as they were.
func TestTakingOverAStreamMadeByHand(t *testing.T) {
	for _, old := range []bool{true, false} {
		t.Run(fmt.Sprintf("old=%v", old), func(t *testing.T) {
			s := newKeyScene(t, old)
			s.set(func(cfg *configuration) { cfg.AlwaysOnStreamKeys = "tv-allday" })
			s.box.add("tv-allday", allDayToken)
			s.byHand(t, sceneLocked, "tv-dan", dansToken)
			require.Nil(t, s.word(t, sceneLocked))
			require.Contains(t, s.people(t).People, publishKeyPerson{UserID: sceneLocked, Username: "dan", Name: "Dan", State: "active", StreamKey: "tv-dan", CanTake: true})

			s.box.askedFor()
			require.Equal(t, takenPublishKeys{OK: true, Taken: 1, Failed: []publishKeyFailed{}}, s.take(t, one(sceneLocked)))
			require.Equal(t, []string{"GET " + adminProfilesPath}, s.box.askedFor(), "nothing changes on Broadcast Box")
			require.Equal(t, &publishKeyWord{Made: true}, s.word(t, sceneLocked))
			require.Contains(t, s.accessEvents(t), sceneLocked)
			listed := s.people(t)
			require.Equal(t, 1, listed.Made)
			require.Contains(t, listed.People, publishKeyPerson{UserID: sceneLocked, Username: "dan", Name: "Dan", State: "active", StreamKey: "tv-dan", Made: true, CanReset: true})
			require.Equal(t, 1, s.take(t, one(sceneLocked)).Taken, "again")

			// The token stays, whatever the look does, and is theirs to see.
			s.looks(t)
			require.Equal(t, dansToken, s.token(t, sceneLocked, "/show"))
			require.Equal(t, "tv-dan", s.setUp(t, sceneLocked))

			// An admin's reset, their own, and a new password.
			require.JSONEq(t, `{"ok":true}`, s.serve(http.MethodPost, resetPath, sceneLockedAdmin, one(sceneLocked), nil).Body.String())
			require.Equal(t, &publishKeyWord{Made: true, Replaced: true}, s.word(t, sceneLocked))
			tokens := []string{dansToken, s.token(t, sceneLocked, "/show")}
			tokens = append(tokens, s.token(t, sceneLocked, "/new"))
			s.newPassword(sceneLocked)
			s.looks(t)
			require.Equal(t, &publishKeyWord{Made: true, Replaced: true}, s.word(t, sceneLocked))
			tokens = append(tokens, s.token(t, sceneLocked, "/show"))

			// An admin's Unlink, and the same stream again.
			require.Contains(t, s.unlinkAsAdmin("dan"), `"made":true,"member":false,"ok":true,"replaced":true`)
			profile, _ := s.box.profile("tv-dan")
			require.False(t, profile.public)
			require.NotContains(t, s.people(t).People, sceneLocked)
			s.allowAgain(t, sceneLocked)
			require.Equal(t, "tv-dan", s.setUp(t, sceneLocked))
			tokens = append(tokens, s.token(t, sceneLocked, "/show"))
			for i, token := range tokens {
				require.NotContains(t, tokens[i+1:], token)
			}

			// It is only ever theirs.
			require.Equal(t, http.StatusOK, s.unlink(sceneLocked).Code)
			requireRefused(t, s.link(sceneLetIn, tokens[len(tokens)-1]), http.StatusForbidden, "not_yours", "passed on")

			allDay, _ := s.box.profile("tv-allday")
			require.Equal(t, allDayToken, allDay.token())
			require.ElementsMatch(t, []string{"tv-allday", "tv-dan"}, s.box.names())
			s.nothingLogged(t)
		})
	}
}

// All at once: every stream that can be, and no other.
func TestTakingOverEverybodysStreams(t *testing.T) {
	s := newKeyScene(t, false)
	s.set(func(cfg *configuration) { cfg.AlwaysOnStreamKeys = "TV-Allday" })
	require.Equal(t, http.StatusOK, s.unlink(sceneLinkedAdmin).Code)
	s.byHand(t, sceneLocked, "tv-dan", dansToken)
	s.byHand(t, sceneLetIn, "tv-erin", erinsToken)
	s.byHand(t, sceneLockedAdmin, "tv-allday", allDayToken)
	s.byHand(t, sceneLinked, "tv_dave", davesToken)
	s.byHand(t, "uid-guest", "tv-guest", "55555555-5555-4555-8555-555555555555")
	s.byHand(t, sceneLetInAdmin, "tv-chief", "66666666-6666-4666-8666-666666666666")
	_, err := s.p.blockPublishKey(sceneLetInAdmin, sceneLockedAdmin)
	require.NoError(t, err)
	s.users["uid-gone"] = &model.User{Id: "uid-gone", Username: "zoe", DeleteAt: 1}
	linkForTest(s.store, "uid-gone", "tv-zoe")
	s.users["uid-ann"] = &model.User{Id: "uid-ann", Username: "ann"}
	made := s.setUp(t, "uid-ann")
	before := s.box.files

	why := map[string]string{}
	take := []string{}
	names := []string{}
	for _, person := range s.people(t).People {
		names = append(names, person.Username)
		why[person.StreamKey] = person.Why
		if person.CanTake {
			take = append(take, person.StreamKey)
		}
		require.Equal(t, person.StreamKey == made, person.Made)
		require.Equal(t, person.StreamKey == made, person.CanReset)
	}
	require.Equal(t, []string{"ann", "boss", "chief", "dan", "dave", "erin", "guest", "zoe"}, names)
	require.Equal(t, []string{"tv-dan", "tv-erin"}, take)
	require.Equal(t, map[string]string{
		"tv-dan": "", "tv-erin": "", made: "", "tv-zoe": "",
		"tv-allday": takeKeyAlwaysOnText, "tv_dave": takeKeyNameText, "tv-guest": takeKeyGuestText, "tv-chief": takeKeyBlockedText,
	}, why)

	require.Equal(t, takenPublishKeys{OK: true, Taken: 2, Failed: []publishKeyFailed{}}, s.take(t, `{"all":true}`))
	require.Equal(t, takenPublishKeys{OK: true, Failed: []publishKeyFailed{}}, s.take(t, `{"all":true}`), "again")
	s.looks(t)
	for _, file := range before {
		after, there := s.box.profile(file.key())
		require.True(t, there)
		require.Equal(t, file.token(), after.token(), file.key())
	}

	// Asked for by name, each of the others says why.
	for userID, words := range map[string]string{
		sceneLockedAdmin: takeKeyAlwaysOnText, sceneLinked: takeKeyNameText, "uid-guest": takeKeyGuestText, "uid-gone": takeKeyGuestText,
		sceneLetInAdmin: takeKeyBlockedText, "uid-nobody": takeKeyGuestText, sceneLinkedAdmin: takeKeyUnlinkedText,
	} {
		answer := s.take(t, one(userID))
		require.Zero(t, answer.Taken, userID)
		require.Len(t, answer.Failed, 1, userID)
		require.Equal(t, words, answer.Failed[0].Error, userID)
	}
	require.Equal(t, "boss", s.take(t, one(sceneLockedAdmin)).Failed[0].Username)
	s.nothingLogged(t)
}

// A stream they can't be proved to have any more is not handed to them.
func TestAStreamThatIsNotTheirsAnyMoreIsNotTakenOver(t *testing.T) {
	s := newKeyScene(t, false)
	failed := func(userID string) string {
		t.Helper()
		answer := s.take(t, one(userID))
		require.Zero(t, answer.Taken)
		require.Len(t, answer.Failed, 1)
		require.Empty(t, s.record(t, userID).Key)
		require.Empty(t, s.kv(kvPublishKeyName+"tv-dan"), "and nothing is reserved")

		return answer.Failed[0].Error
	}
	require.Equal(t, takeKeyUnlinkedText, failed(sceneLocked))

	// An admin gave the stream's name to somebody else, with a new token.
	s.byHand(t, sceneLocked, "tv-dan", dansToken)
	s.box.files[0].file = "tv-dan_" + erinsToken
	require.Equal(t, takeKeyStaleText, failed(sceneLocked))
	s.setKV(kvLinkTokenPrefix+sceneLocked, nil)
	require.Equal(t, takeKeyStaleText, failed(sceneLocked))
	s.box.files = nil
	require.Equal(t, takeKeyGoneText, failed(sceneLocked))

	// Broadcast Box could take another one for it.
	s.box.add("tv-dan", dansToken)
	s.box.add("TV-Dan", erinsToken)
	require.Equal(t, takeKeyTwiceText, failed(sceneLocked))
	s.box.files = s.box.files[:1]

	// It was somebody else's here before.
	s.setKV(kvPublishKeyName+"tv-dan", []byte(sceneLetIn))
	s.setKV(kvLinkTokenPrefix+sceneLocked, []byte(dansToken))
	answer := s.take(t, one(sceneLocked))
	require.Equal(t, takeKeyTakenText, answer.Failed[0].Error)
	require.Equal(t, sceneLetIn, string(s.kv(kvPublishKeyName+"tv-dan")))
	s.setKV(kvPublishKeyName+"tv-dan", nil)

	// The store did not answer.
	s.faults.failRead(kvPublishKeyUser + sceneLocked)
	require.Equal(t, publishKeyStoreText, s.take(t, one(sceneLocked)).Failed[0].Error)
	s.faults.healRead(kvPublishKeyUser + sceneLocked)

	// Broadcast Box takes a token in any case.
	s.setKV(kvLinkTokenPrefix+sceneLocked, []byte(strings.ToUpper(dansToken)))
	s.box.files[0].file = "tv-dan_abcdef00-0000-4000-8000-000000000001"
	s.setKV(kvLinkTokenPrefix+sceneLocked, []byte("ABCDEF00-0000-4000-8000-000000000001"))
	require.Equal(t, 1, s.take(t, one(sceneLocked)).Taken)
	require.Equal(t, "abcdef00-0000-4000-8000-000000000001", s.token(t, sceneLocked, "/show"))
	s.nothingLogged(t)
}

// Somebody pressed Set up streaming, then linked the old stream again: that one
// is taken over, and the one made here is worth nothing.
func TestTakingOverWithOneMadeHereBefore(t *testing.T) {
	s := newKeyScene(t, false)
	made := s.setUp(t, sceneLocked)
	first := s.token(t, sceneLocked, "/show")
	s.byHand(t, sceneLocked, "tv-dan", dansToken)
	require.Contains(t, s.people(t).People, publishKeyPerson{UserID: sceneLocked, Username: "dan", Name: "Dan", State: "active", StreamKey: "tv-dan", CanTake: true})
	requireRefused(t, s.serve(http.MethodPost, resetPath, sceneLockedAdmin, one(sceneLocked), nil), http.StatusConflict, "not_made", "it is not what they stream with")

	// Broadcast Box gives its list and no more: nothing changed hands.
	s.box.refuseWith(func(r *http.Request) int {
		if r.Method == http.MethodPost {
			return http.StatusInternalServerError
		}

		return 0
	})
	answer := s.take(t, one(sceneLocked))
	require.Zero(t, answer.Taken)
	require.Equal(t, takeKeyBoxText, answer.Failed[0].Error)
	require.Equal(t, made, s.record(t, sceneLocked).Key)
	require.Empty(t, s.kv(kvPublishKeyName+"tv-dan"))
	s.box.refuseWith(nil)

	require.Equal(t, 1, s.take(t, one(sceneLocked)).Taken)
	require.Equal(t, "tv-dan", s.record(t, sceneLocked).Key)
	require.Equal(t, sceneLocked, string(s.kv(kvPublishKeyName+made)), "a name is never used again")
	closed, _ := s.box.profile(made)
	require.NotEqual(t, first, closed.token())
	require.False(t, closed.public)
	require.Equal(t, &publishKeyWord{Made: true}, s.word(t, sceneLocked))
	require.Equal(t, dansToken, s.token(t, sceneLocked, "/show"))
	s.newPassword(sceneLocked)
	s.looks(t)
	still, _ := s.box.profile(made)
	require.Equal(t, closed, still)

	// With the one made here gone from Broadcast Box, there is nothing to end.
	s.setUp(t, sceneLetIn)
	s.byHand(t, sceneLetIn, "tv-erin", erinsToken)
	s.box.files = s.box.files[:0]
	s.box.add("tv-erin", erinsToken)
	require.Equal(t, 1, s.take(t, one(sceneLetIn)).Taken)
	require.Equal(t, erinsToken, s.token(t, sceneLetIn, "/show"))
	s.nothingLogged(t)
}

// Another token for somebody, on an admin's word.
func TestAnAdminResetsAToken(t *testing.T) {
	s := newKeyScene(t, false)
	reset := func(userID string) (int, string) {
		response := s.serve(http.MethodPost, resetPath, sceneLockedAdmin, one(userID), nil)
		require.Equal(t, "no-store", response.Header().Get("Cache-Control"))
		var answer struct{ Error, Code string }
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &answer))

		return response.Code, answer.Error
	}
	refused := func(userID, words string) {
		t.Helper()
		status, said := reset(userID)
		require.Equal(t, http.StatusConflict, status)
		require.Equal(t, words, said)
	}

	s.byHand(t, sceneLinked, "tv-dave", davesToken)
	refused(sceneLinked, resetKeyNoneText)
	refused("uid-guest", takeKeyGuestText)
	refused("uid-nobody", takeKeyGuestText)

	key := s.setUp(t, sceneLocked)
	old := s.token(t, sceneLocked, "/show")
	before := len(s.accessEvents(t))
	status, _ := reset(sceneLocked)
	require.Equal(t, http.StatusOK, status)
	require.Greater(t, len(s.accessEvents(t)), before, "their panel is told")
	require.Equal(t, &publishKeyWord{Made: true, Replaced: true}, s.word(t, sceneLocked))
	answer := s.answer(t, sceneLocked, "/show")
	require.NotEqual(t, old, answer.Token)
	require.True(t, answer.Replaced)
	profile, _ := s.box.profile(key)
	require.Equal(t, answer.Token, profile.token())
	require.True(t, profile.public)
	s.looks(t)
	require.Equal(t, answer.Token, s.token(t, sceneLocked, "/show"), "once")

	// Broadcast Box is down: it is owed, and the look does it.
	s.box.refuseWith(func(*http.Request) int { return http.StatusBadGateway })
	status, said := reset(sceneLocked)
	require.Equal(t, http.StatusBadGateway, status)
	require.Equal(t, takeKeyBoxText+resetKeyLaterText, said)
	s.box.refuseWith(func(*http.Request) int { return http.StatusUnauthorized })
	_, said = reset(sceneLocked)
	require.Contains(t, said, "did not take the admin token")
	s.box.refuseWith(nil)
	s.looks(t)
	require.Equal(t, &publishKeyWord{Made: true, Replaced: true}, s.word(t, sceneLocked))
	next := s.token(t, sceneLocked, "/show")
	require.NotEqual(t, answer.Token, next)

	// Whoever unlinked it themselves may still stream with it.
	require.Equal(t, http.StatusOK, s.unlink(sceneLocked).Code)
	require.Contains(t, s.people(t).People, publishKeyPerson{UserID: sceneLocked, Username: "dan", Name: "Dan", State: "active", StreamKey: key, Made: true, CanReset: true})
	status, _ = reset(sceneLocked)
	require.Equal(t, http.StatusOK, status)
	profile, _ = s.box.profile(key)
	require.NotEqual(t, next, profile.token())
	require.Equal(t, key, s.setUp(t, sceneLocked))
	require.Equal(t, &publishKeyWord{Made: true, Replaced: true}, s.word(t, sceneLocked))
	require.Equal(t, profile.token(), s.token(t, sceneLocked, "/show"))

	// The profile is not there: replaced once it is.
	files := s.box.files
	s.box.files = nil
	refused(sceneLocked, resetKeyGoneText)
	s.box.files = files
	s.looks(t)
	renewed, _ := s.box.profile(key)
	require.NotEqual(t, profile.token(), renewed.token())

	s.unlinkAsAdmin("dan")
	refused(sceneLocked, resetKeyBlockedText)

	// Off for a while, and back: nobody has seen the token it was closed with.
	s.allowAgain(t, sceneLocked)
	status, _ = reset(sceneLocked)
	require.Equal(t, http.StatusOK, status)
	profile, _ = s.box.profile(key)
	require.True(t, profile.public)
	require.False(t, s.record(t, sceneLocked).Closed)

	hands, _ := s.box.profile("tv-dave")
	require.Equal(t, davesToken, hands.token())
	s.nothingLogged(t)
}

// Who may ask, and for what.
func TestTakingOverAndResettingAreForAdmins(t *testing.T) {
	s := newKeyScene(t, false)
	s.byHand(t, sceneLinked, "tv-dave", davesToken)
	s.box.askedFor()
	for _, path := range []string{takeOverPath, resetPath} {
		requireRefused(t, s.serve(http.MethodPost, path, sceneLinked, one(sceneLinked), nil), http.StatusForbidden, "forbidden", path)
		require.Equal(t, http.StatusMethodNotAllowed, s.serve(http.MethodPut, path, sceneLockedAdmin, one(sceneLinked), nil).Code)
		for _, body := range []string{``, `{}`, `[]`, `{"userId":"uid-dave","all":true}`} {
			requireRefused(t, s.serve(http.MethodPost, path, sceneLockedAdmin, body, nil), http.StatusBadRequest, codeBadRequest, path+body)
		}
	}
	requireRefused(t, s.serve(http.MethodPost, resetPath, sceneLockedAdmin, `{"all":true}`, nil), http.StatusBadRequest, codeBadRequest, "never everybody's")
	require.Empty(t, s.box.askedFor())

	s.box.refuseWith(func(*http.Request) int { return http.StatusUnauthorized })
	response := s.serve(http.MethodPost, takeOverPath, sceneLockedAdmin, `{"all":true}`, nil)
	requireRefused(t, response, http.StatusBadGateway, codeUnreachable, "the wrong admin token")
	require.Contains(t, response.Body.String(), "did not take the admin token")
	s.box.refuseWith(nil)

	s.set(func(cfg *configuration) { cfg.BroadcastBoxAdminToken = "" })
	for _, path := range []string{takeOverPath, resetPath} {
		requireRefused(t, s.serve(http.MethodPost, path, sceneLockedAdmin, one(sceneLinked), nil), http.StatusServiceUnavailable, "off", path)
	}
	listed := s.people(t)
	require.False(t, listed.On)
	require.Empty(t, listed.People)
	require.NotNil(t, listed.People)
}

// The fixtures: the admins' list of everybody's streams, and what taking them
// over answers.
func TestContractAdminPublishKeys(t *testing.T) {
	s := newKeyScene(t, false)
	s.set(func(cfg *configuration) { cfg.AlwaysOnStreamKeys = "tv-allday" })
	s.byHand(t, sceneLocked, "tv-dan", dansToken)
	s.byHand(t, sceneLetInAdmin, "tv-allday", allDayToken)
	s.byHand(t, sceneLinked, "tv-dave", davesToken)
	s.byHand(t, sceneLinkedAdmin, "tv-gone", erinsToken)
	require.Equal(t, 1, s.take(t, one(sceneLinked)).Taken)
	s.p.API.KVSet(kvPublishKeyUser+sceneLetIn, []byte(`{"v":1,"blockedAt":1767139200000,"blockedBy":"`+sceneLockedAdmin+`"}`))

	fixture := func(name, method, path, body string) {
		t.Helper()
		response := s.serve(method, path, sceneLockedAdmin, body, map[string]string{"X-Requested-With": "XMLHttpRequest"})
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		contractFixture(t, name, response.Body.Bytes())
	}
	fixture("admin-publish-keys.json", http.MethodGet, "/api/v1/admin/publish-keys", "")
	s.box.files = s.box.files[:len(s.box.files)-1]
	fixture("admin-publish-keys-taken.json", http.MethodPost, takeOverPath, `{"all":true}`)

	refused := s.serve(http.MethodPost, resetPath, sceneLockedAdmin, one(sceneLetInAdmin), nil)
	require.Equal(t, http.StatusConflict, refused.Code)
	contractFixture(t, "refusal-publish-key-reset.json", refused.Body.Bytes())
}
