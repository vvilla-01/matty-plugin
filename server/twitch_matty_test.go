package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/plugin"
	"github.com/stretchr/testify/require"
)

// Connect Twitch from Matty's own sign-in window, from 4.10.0: app-connect and
// app-finish, which are Steam's and Hytale's (accounts_test.go) for Twitch.

// What Matty is told when it starts, exactly, and what the server keeps.
func TestTwitchAppConnectSaysWhereMattyGoesAndWhereToStop(t *testing.T) {
	s := newTwitchScene(t)

	response := s.appConnect(twDave, matty(twDave))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Equal(t, "no-store", response.Header().Get("Cache-Control"))
	require.Empty(t, response.Header().Get("Location"), "an answer, never a redirect")

	var answer map[string]any
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &answer))
	require.Len(t, answer, 3)
	require.EqualValues(t, 600, answer["expiresIn"])

	callback := "https://chat.example.com/mm/plugins/ceo.villa.matty/api/v1/twitch/callback"
	require.Equal(t, callback, answer["finishAt"], "the address registered with Twitch")

	location, err := url.Parse(answer["url"].(string))
	require.NoError(t, err)
	state, nonce := location.Query().Get("state"), location.Query().Get("nonce")
	require.Regexp(t, hex64, state)
	require.Regexp(t, hex64, nonce)
	require.Equal(t, twitchAuthorizeURL(testTwitchClientID, callback, state, nonce), answer["url"], "the panel's own address, its approval asked for every time")

	var record twitchState
	require.NoError(t, json.Unmarshal(s.kv(kvTwitchStatePrefix+state), &record))
	require.Equal(t, twitchState{
		User: twDave, At: s.now().UnixMilli(), Redirect: callback, Nonce: nonce,
		Mode: accountModeApp, Session: matty(twDave),
	}, record)
	require.EqualValues(t, 600, s.expiryOf(kvTwitchStatePrefix+state))

	require.Empty(t, s.keysWith(kvTwitchTicketPrefix), "no ticket")
	require.Empty(t, s.fake.requests(), "the server asks Twitch nothing yet")
}

func TestTwitchAppFinishConnectsAndRevokes(t *testing.T) {
	s := newTwitchScene(t)

	state, nonce := s.appStart(t, twDave)
	s.fake.grant("the-code", fakeGrant{sub: daveTwitch.ID, nonce: nonce, who: daveTwitch})
	query := "code=the-code&scope=openid&state=" + state

	response := s.appFinish(twDave, matty(twDave), query)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Equal(t, "no-store", response.Header().Get("Cache-Control"))
	require.Equal(t, "application/json", response.Header().Get("Content-Type"))

	// The account is what /me says under twitch, to the letter.
	var answer struct {
		OK      bool            `json:"ok"`
		Account json.RawMessage `json:"account"`
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &answer))
	require.True(t, answer.OK)
	shown, err := json.Marshal(s.me(t, twDave).Twitch)
	require.NoError(t, err)
	require.JSONEq(t, string(shown), string(answer.Account))
	require.JSONEq(t, `{"available":true,"login":"dave_tv","displayName":"Dave_TV"}`, string(answer.Account))

	var paths []string
	for _, seen := range s.fake.requests() {
		paths = append(paths, seen.path)
	}
	require.Equal(t, []string{"/oauth2/token", "/helix/users", "/oauth2/revoke"}, paths, "exchange, whose, revoke, as in the panel's window")

	link := s.links(t).Users[twDave]
	require.Equal(t, twitchLink{ID: "1001", Login: "dave_tv", Name: "Dave_TV", At: s.now().UnixMilli(), Checked: s.now().UnixMilli()}, link)
	require.Equal(t, []string{twDave}, s.twitchEvents(t))

	// Used twice.
	requireRefused(t, s.appFinish(twDave, matty(twDave), query), http.StatusBadRequest, accountCodeExpired, "a second time")
	require.Equal(t, 1, s.requestsTo("/oauth2/token"))

	// Nothing of the sign-in is kept, answered or logged.
	secrets := []string{"the-code", "utok-the-code", "rtok-the-code", nonce, state}
	s.faults.lock.Lock()
	for key, value := range s.store {
		for _, secret := range secrets {
			require.NotContains(t, string(value), secret, key)
			require.NotContains(t, key, secret)
		}
	}
	s.faults.lock.Unlock()
	for _, line := range append(s.logged(), response.Body.String()) {
		for _, secret := range secrets {
			require.NotContains(t, line, secret)
		}
	}
}

// A verified proof wins here as it does in the panel, and the person who lost
// the account is told.
func TestTwitchAppFinishTakesTheAccountOver(t *testing.T) {
	s := newTwitchScene(t)
	s.connectAs(t, twDave, daveTwitch)

	state, nonce := s.appStart(t, twErin)
	s.fake.grant("taken", fakeGrant{sub: daveTwitch.ID, nonce: nonce, who: daveTwitch})
	response := s.appFinish(twErin, matty(twErin), "code=taken&state="+state)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())

	doc := s.links(t)
	require.NotContains(t, doc.Users, twDave)
	require.Equal(t, "1001", doc.Users[twErin].ID)
	require.Equal(t, []string{twDave, twErin, twDave}, s.twitchEvents(t))
}

func TestABrowserNeverFinishesWhatMattyStartedOnTwitch(t *testing.T) {
	// Somebody's browser arrives with it: Dave's own, somebody else's, or one
	// signed in to nothing.
	for _, caller := range []string{twDave, twErin, ""} {
		s := newTwitchScene(t)
		state, nonce := s.appStart(t, twDave)
		s.fake.grant("the-code", fakeGrant{sub: daveTwitch.ID, nonce: nonce, who: daveTwitch})
		query := "code=the-code&state=" + state

		session := ""
		if caller != "" {
			session = web(caller)
		}
		response := s.callback(caller, session, query)
		requirePage(t, response, http.StatusBadRequest, "Finish in Matty", caller)
		require.Contains(t, response.Body.String(), "started in the Matty app")
		require.NotContains(t, response.Body.String(), "<script", "no close script: the person is not done")

		require.Nil(t, s.kv(kvTwitchStatePrefix+state), "spent")
		require.Empty(t, s.fake.requests(), "no outside request")
		require.Empty(t, s.links(t).Users, "nothing linked")

		// Matty finds nothing left to finish.
		requireRefused(t, s.appFinish(twDave, matty(twDave), query), http.StatusBadRequest, accountCodeExpired, "spent by the browser")
	}
}

func TestTwitchAppFinishNeedsTheSameSessionAndAnAppState(t *testing.T) {
	t.Run("another person's state", func(t *testing.T) {
		s := newTwitchScene(t)
		state, nonce := s.appStart(t, twDave)
		s.fake.grant("the-code", fakeGrant{sub: daveTwitch.ID, nonce: nonce, who: daveTwitch})
		query := "code=the-code&state=" + state

		requireRefused(t, s.appFinish(twErin, matty(twErin), query), http.StatusForbidden, accountCodeOtherSession, "erin")
		require.Nil(t, s.kv(kvTwitchStatePrefix+state), "spent")
		requireRefused(t, s.appFinish(twDave, matty(twDave), query), http.StatusBadRequest, accountCodeExpired, "dave, afterwards")
		require.Empty(t, s.fake.requests())
		require.Empty(t, s.links(t).Users)
	})

	t.Run("another session's state", func(t *testing.T) {
		s := newTwitchScene(t)
		state, _ := s.appStart(t, twDave)

		requireRefused(t, s.appFinish(twDave, "tab-"+twDave, "code=the-code&state="+state), http.StatusForbidden, accountCodeOtherSession, "a second session")
		require.Nil(t, s.kv(kvTwitchStatePrefix+state))
		require.Empty(t, s.fake.requests())
		require.Empty(t, s.links(t).Users)
	})

	t.Run("a state the panel started", func(t *testing.T) {
		s := newTwitchScene(t)
		state, _ := s.startConnect(t, twDave)

		requireRefused(t, s.appFinish(twDave, web(twDave), "code=the-code&state="+state), http.StatusForbidden, accountCodeOtherSession, "a web state")
		require.Nil(t, s.kv(kvTwitchStatePrefix+state))
		require.Empty(t, s.fake.requests())
		require.Empty(t, s.links(t).Users)
	})

	t.Run("an integration session", func(t *testing.T) {
		s := newTwitchScene(t)
		state, _ := s.appStart(t, twDave)

		for _, session := range []string{"pat-" + twDave, "bot-" + twDave, "app-" + twDave, ""} {
			started := s.appConnect(twDave, session)
			requireRefused(t, started, http.StatusForbidden, accountCodeInteractiveOnly, "app-connect "+session)
			require.Contains(t, started.Body.String(), "Connect Twitch while signed in with your password or single sign-on, not a personal access token.")
			requireRefused(t, s.appFinish(twDave, session, "code=the-code&state="+state), http.StatusForbidden, accountCodeInteractiveOnly, "app-finish "+session)
		}
		require.Equal(t, []string{kvTwitchStatePrefix + state}, s.keysWith(kvTwitchStatePrefix), "the real one is not spent, and there is no other")
	})

	t.Run("a body that cannot be read", func(t *testing.T) {
		s := newTwitchScene(t)
		state, _ := s.appStart(t, twDave)

		// Over the limit by its length alone: a query that names a real state.
		long := `{"query":"state=` + state + `&pad=` + strings.Repeat("a", maxAccountAppFinishBytes) + `"}`
		for _, body := range []string{"", "not json", `{"query":"%zz"}`, long} {
			response := s.serve(http.MethodPost, twitchAppFinishPath, twDave, matty(twDave), body, nil)
			requireRefused(t, response, http.StatusBadRequest, accountCodeBadRequest, body[:min(len(body), 20)])
			require.Equal(t, "no-store", response.Header().Get("Cache-Control"))
		}
		require.NotNil(t, s.kv(kvTwitchStatePrefix+state), "nothing was read, so nothing was spent")

		for _, query := range []string{"", "state=nope", "state=" + strings.Repeat("0", 64)} {
			requireRefused(t, s.appFinish(twDave, matty(twDave), query), http.StatusBadRequest, accountCodeExpired, query)
		}
		require.Empty(t, s.fake.requests())
	})
}

func TestAnExpiredTwitchAppStateIsRefused(t *testing.T) {
	s := newTwitchScene(t)
	state, _ := s.appStart(t, twDave)

	// A compare-and-delete does not look at expiry, so the age is read from
	// the record itself.
	s.clock.advance(11 * time.Minute)

	requireRefused(t, s.appFinish(twDave, matty(twDave), "code=late&state="+state), http.StatusBadRequest, accountCodeExpired, "11 minutes later")
	require.Nil(t, s.kv(kvTwitchStatePrefix+state), "and deleted")
	require.Empty(t, s.fake.requests())
}

// Linked when Matty started, and not when it finishes.
func TestAccessLostInsideATwitchAppStateStopsTheConnection(t *testing.T) {
	s := newTwitchScene(t)
	state, _ := s.appStart(t, twDave)

	s.setKV(kvLinkByUserPrefix+twDave, nil)
	requireRefused(t, s.appFinish(twDave, matty(twDave), "code=x&state="+state), http.StatusForbidden, accessCodeLocked, "unlinked")
	require.NotNil(t, s.kv(kvTwitchStatePrefix+state), "the gate said so before the state was looked at")

	// And the handler asks for itself, for a change that lands after the gate
	// has let the request in.
	direct := func(userID, state string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, twitchAppFinishPath, strings.NewReader(`{"query":"code=x&state=`+state+`"}`))
		recorder := httptest.NewRecorder()
		s.p.handleTwitchAppFinish(&plugin.Context{SessionId: matty(userID)}, recorder, request, userID)

		return recorder
	}
	requireRefused(t, direct(twDave, state), http.StatusForbidden, accessCodeLocked, "unlinked behind the gate")
	require.Nil(t, s.kv(kvTwitchStatePrefix+state), "spent")

	// Somebody unlinked who is still let in to watch is told that instead.
	state, _ = s.appStart(t, twErin)
	s.setKV(kvLinkByUserPrefix+twErin, nil)
	_, err := s.p.letIn(twErin, twBoss, s.now())
	require.NoError(t, err)
	requireRefused(t, direct(twErin, state), http.StatusForbidden, accessCodeWatchOnly, "let in, and no longer linked")

	require.Empty(t, s.fake.requests())
	require.Empty(t, s.links(t).Users)

	// Never for somebody who only watches, or is locked out.
	for caller, code := range map[string]string{twDan: accessCodeLocked, twLetIn: accessCodeWatchOnly} {
		requireRefused(t, s.appConnect(caller, matty(caller)), http.StatusForbidden, code, caller)
		requireRefused(t, s.appFinish(caller, matty(caller), "state="+strings.Repeat("0", 64)), http.StatusForbidden, code, caller)
	}
}

// Everything the server can say no to at app-connect, each with its code and
// sentence, and with nothing written.
func TestTwitchAppConnectRefusals(t *testing.T) {
	configured := func(change func(cfg *configuration)) func(t *testing.T, s *twitchScene) {
		return func(_ *testing.T, s *twitchScene) {
			cfg := s.p.getConfiguration().Clone()
			change(cfg)
			s.p.setConfiguration(cfg)
		}
	}

	for _, tried := range []struct {
		name    string
		user    string
		prepare func(t *testing.T, s *twitchScene)
		status  int
		code    string
		says    string
	}{
		{name: "off", user: twDave, prepare: configured(func(cfg *configuration) { cfg.EnableTwitchLive = false }),
			status: http.StatusNotFound, code: accountCodeOff, says: twitchSwitchedOff},
		{name: "no Site URL", user: twDave, prepare: func(_ *testing.T, s *twitchScene) { s.setSite("") },
			status: http.StatusServiceUnavailable, code: accountCodeSetup, says: twitchNeedsSetup},
		{name: "no Site URL, to an admin", user: twBoss, prepare: func(_ *testing.T, s *twitchScene) { s.setSite("") },
			status: http.StatusServiceUnavailable, code: accountCodeSetup, says: "Site URL is not set"},
		{name: "blocked", user: twDave, prepare: func(t *testing.T, s *twitchScene) {
			s.putLinks(t, &twitchLinks{Users: map[string]twitchLink{}, Blocked: map[string]int64{twDave: 1}})
		}, status: http.StatusForbidden, code: accountCodeBlocked, says: twitchBlockedText},
		{name: "full", user: twDave, prepare: func(t *testing.T, s *twitchScene) {
			doc := &twitchLinks{Users: map[string]twitchLink{}}
			for i := range maxTwitchLinks {
				doc.Users[fmt.Sprintf("someone%019d", i)] = twitchLink{ID: fmt.Sprint(5000 + i), Login: fmt.Sprintf("someone%d", i)}
			}
			s.putLinks(t, doc)
		}, status: http.StatusConflict, code: accountCodeFull, says: "500 Twitch accounts"},
		{name: "a store failure", user: twDave, prepare: func(_ *testing.T, s *twitchScene) { s.faults.failRead(kvTwitchLinks) },
			status: http.StatusServiceUnavailable, code: accountCodeStore, says: "Try again in a moment."},
	} {
		t.Run(tried.name, func(t *testing.T) {
			s := newTwitchScene(t)
			tried.prepare(t, s)

			response := s.appConnect(tried.user, matty(tried.user))
			requireRefused(t, response, tried.status, tried.code, tried.name)
			require.Contains(t, response.Body.String(), tried.says)
			require.Equal(t, "no-store", response.Header().Get("Cache-Control"))
			s.noStates(t)
			require.Empty(t, s.fake.requests())
		})
	}

	// Only a POST, either of them.
	s := newTwitchScene(t)
	for _, path := range []string{twitchAppConnectPath, twitchAppFinishPath} {
		require.Equal(t, http.StatusMethodNotAllowed, s.serve(http.MethodGet, path, twDave, matty(twDave), "", nil).Code)
	}

	// Five tries a quarter of an hour, at the panel's ticket and at
	// app-connect together.
	for range 3 {
		s.ticket(t, twBob)
	}
	for range 2 {
		require.Equal(t, http.StatusOK, s.appConnect(twBob, matty(twBob)).Code)
	}
	tooMany := s.appConnect(twBob, matty(twBob))
	requireRefused(t, tooMany, http.StatusTooManyRequests, accountCodeRateLimited, "the sixth")
	require.Positive(t, codedError(t, tooMany).RetryAfterMs)
	require.Equal(t, http.StatusTooManyRequests, s.serve(http.MethodPost, twitchConnectTicketPath, twBob, web(twBob), "", nil).Code)
}

// What Twitch, and what changed meanwhile, can say no to at app-finish.
func TestTwitchAppFinishRefusals(t *testing.T) {
	for _, tried := range []struct {
		name    string
		query   string // the state is added
		prepare func(t *testing.T, s *twitchScene, nonce string)
		status  int
		code    string
		says    string
		asked   int // token exchanges
	}{
		{name: "cancelled on Twitch", query: "error=access_denied&error_description=The+user+denied",
			status: http.StatusBadRequest, code: accountCodeCancelled, says: "You cancelled on Twitch, so nothing was connected."},
		{name: "another error of Twitch's", query: "error=server_error",
			status: http.StatusBadGateway, code: accountCodeProviderError, says: "Twitch did not confirm the account just now."},
		{name: "no code", query: "scope=openid",
			status: http.StatusBadRequest, code: accountCodeExpired, says: "Start again."},
		{name: "a code from somebody else's sign-in", query: "code=victims", prepare: func(_ *testing.T, s *twitchScene, _ string) {
			s.fake.grant("victims", fakeGrant{sub: erinTwitch.ID, nonce: strings.Repeat("9", 64), who: erinTwitch})
		}, status: http.StatusBadGateway, code: accountCodeProviderError, says: "Twitch did not confirm", asked: 1},
		{name: "switched off meanwhile", query: "code=x", prepare: func(_ *testing.T, s *twitchScene, _ string) {
			cfg := s.p.getConfiguration().Clone()
			cfg.EnableTwitchLive = false
			s.p.setConfiguration(cfg)
		}, status: http.StatusNotFound, code: accountCodeOff, says: twitchSwitchedOff},
		{name: "blocked meanwhile", query: "code=x", prepare: func(t *testing.T, s *twitchScene, _ string) {
			s.putLinks(t, &twitchLinks{Users: map[string]twitchLink{}, Blocked: map[string]int64{twErin: 1}})
		}, status: http.StatusForbidden, code: accountCodeBlocked, says: twitchBlockedText},
		{name: "a channel still being removed", query: "code=purging", prepare: func(t *testing.T, s *twitchScene, nonce string) {
			s.p.twitchLive().purgeOff = true
			s.putLinks(t, &twitchLinks{Users: map[string]twitchLink{}, Purge: map[string]twitchPurgeEntry{"1002": {User: twBob, At: 1}}})
			s.fake.grant("purging", fakeGrant{sub: erinTwitch.ID, nonce: nonce, who: erinTwitch})
		}, status: http.StatusConflict, code: accountCodePurging, says: "That Twitch channel's hours are still being removed", asked: 1},
		{name: "a store failure", query: "code=x", prepare: func(_ *testing.T, s *twitchScene, _ string) { s.faults.failRead(kvTwitchLinks) },
			status: http.StatusServiceUnavailable, code: accountCodeStore, says: "Try again in a moment."},
	} {
		t.Run(tried.name, func(t *testing.T) {
			s := newTwitchScene(t)
			state, nonce := s.appStart(t, twErin)
			if tried.prepare != nil {
				tried.prepare(t, s, nonce)
			}

			response := s.appFinish(twErin, matty(twErin), tried.query+"&state="+state)
			requireRefused(t, response, tried.status, tried.code, tried.name)
			require.Contains(t, response.Body.String(), tried.says)
			require.Equal(t, "no-store", response.Header().Get("Cache-Control"))

			require.Nil(t, s.kv(kvTwitchStatePrefix+state), "spent whatever happened")
			require.Equal(t, tried.asked, s.requestsTo("/oauth2/token"))
			require.Equal(t, tried.asked, s.requestsTo("/oauth2/revoke"), "and every token it bought is revoked")
			if tried.code != accountCodeStore {
				require.Empty(t, s.links(t).Users)
			}
		})
	}
}

// Every page finishTwitch and the steps before it can refuse with has a code
// for Matty, every code a status and a sentence of its own, and no sentence
// falls through to the store's.
func TestEveryTwitchRefusalHasACodeForMatty(t *testing.T) {
	store := accountCodeText(twitchWords, accountCodeStore, productName)
	for page, code := range twitchPageCodes {
		require.Contains(t, twitchPageWords(productName), page)
		require.Contains(t, accountCodeStatus, code)
		if code != accountCodeStore {
			require.NotEqual(t, store, accountCodeText(twitchWords, code, productName), code)
		}
	}
	require.Equal(t, http.StatusConflict, accountCodeStatus[accountCodePurging])
}

// Both answers as Matty decodes them. The state and the nonce are random, so
// the file holds zeros of their length, and the address is Twitch's own
// where the scene's stands in for it (TestAReleaseAsksOnlyTwitch holds that one).
func TestContractTwitchApp(t *testing.T) {
	s := newTwitchScene(t)

	response := s.appConnect(twDave, matty(twDave))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Contains(t, response.Body.String(), twitchIDBase+"/oauth2/authorize?")
	masked := strings.Replace(response.Body.String(), twitchIDBase, "https://id.twitch.tv", 1)
	for _, name := range []string{"state", "nonce"} {
		found := regexp.MustCompile(name + `=([0-9a-f]{64})`).FindStringSubmatch(masked)
		require.NotNil(t, found, masked)
		masked = strings.ReplaceAll(masked, found[1], strings.Repeat("0", len(found[1])))
	}
	contractFixture(t, "twitch-app-connect.json", []byte(masked))

	state, nonce := s.appStart(t, twDave)
	s.fake.grant("the-code", fakeGrant{sub: daveTwitch.ID, nonce: nonce, who: daveTwitch})
	finished := s.appFinish(twDave, matty(twDave), "code=the-code&state="+state)
	require.Equal(t, http.StatusOK, finished.Code, finished.Body.String())
	contractFixture(t, "twitch-app-finish.json", finished.Body.Bytes())
}
