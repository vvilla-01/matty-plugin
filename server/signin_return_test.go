package main

import (
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// A sign-in Matty Plasma starts in the person's own browser, from 4.16.0.

const returnBody = `{"returnTo":"ceo.villa.mattyplasma"}`

var returnHeaders = map[string]string{"X-Requested-With": "XMLHttpRequest"}

// startReturn is app-connect asking for the browser, answered: the state.
func (s *accountsScene) startReturn(t *testing.T, prov *accountProvider, userID string) (string, *url.URL) {
	t.Helper()

	response := s.serve(http.MethodPost, appPath(prov, "connect"), userID, matty(userID), returnBody, returnHeaders)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())

	var answer map[string]any
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &answer))
	require.Len(t, answer, 4)
	require.Equal(t, accountReturnPlasma, answer["returnTo"])

	location, err := url.Parse(answer["url"].(string))
	require.NoError(t, err)

	states := s.keysWith(prov.id + "_state_")
	require.Len(t, states, 1)
	state := strings.TrimPrefix(states[0], prov.id+"_state_")

	var record accountState
	require.NoError(t, json.Unmarshal(s.kv(states[0]), &record))
	require.Equal(t, accountModeApp, record.Mode)
	require.Equal(t, matty(userID), record.Session)
	require.Equal(t, accountReturnPlasma, record.ReturnTo)

	return state, location
}

// finishAt is the callback of a service on this scene's site.
func (s *accountsScene) finishAt(prov *accountProvider) string {
	callback, _, _ := strings.Cut(s.steamCallbackFor(""), "?")

	return strings.Replace(callback, "/steam/", "/"+prov.id+"/", 1)
}

// answerFor is what the service sends the browser back with.
func (s *accountsScene) answerFor(t *testing.T, prov *accountProvider, state string, location *url.URL) string {
	t.Helper()

	if prov.id == accountSteam {
		return steamReturn(state, s.steamAssertion(s.steamCallbackFor(state), daveSteamID))
	}
	s.grantHytale(t, location, "code-r", hytaleGrant{})

	return "code=code-r&state=" + state
}

var openPattern = regexp.MustCompile(`<a id="open" href="([^"]*)">Open Matty</a>`)

// handedTo is the address the page opens Matty with, checking the page.
func handedTo(t *testing.T, response *httptest.ResponseRecorder, service string) string {
	t.Helper()

	requirePage(t, response, http.StatusOK, "Back to Matty")
	page := response.Body.String()
	require.Contains(t, page, "Matty finishes connecting "+service)
	require.Contains(t, page, "Did you not press Connect "+service+" in Matty yourself?")
	require.Equal(t, 1, strings.Count(page, "<script"))
	require.Contains(t, page, "<script>"+accountReturnScript+"</script>")
	require.Equal(t, "default-src 'none'; style-src 'unsafe-inline'; script-src 'sha256-"+accountReturnScriptHash+
		"'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'", response.Header().Get("Content-Security-Policy"))
	require.Equal(t, "no-store", response.Header().Get("Cache-Control"))
	require.Equal(t, "no-referrer", response.Header().Get("Referrer-Policy"))

	found := openPattern.FindStringSubmatch(page)
	require.NotNil(t, found, page)

	return html.UnescapeString(found[1])
}

// handedQuery is what Matty sends to app-finish: the address without the
// parameter that names this server, which has to be the first and right.
func handedQuery(t *testing.T, address, service, finishAt string) string {
	t.Helper()

	query, found := strings.CutPrefix(address, "ceo.villa.mattyplasma:/"+service+"?from="+url.QueryEscape(finishAt)+"&")
	require.True(t, found, address)

	return query
}

func TestABrowserHandsTheSignInBackToMatty(t *testing.T) {
	for _, prov := range accountProviders {
		// Whoever the browser is signed in to Mattermost as, or nobody.
		for _, caller := range []string{"", acDave, acErin} {
			t.Run(prov.id+" "+caller, func(t *testing.T) {
				s := newAccountsScene(t)
				state, location := s.startReturn(t, prov, acDave)
				query := s.answerFor(t, prov, state, location)

				session := ""
				if caller != "" {
					session = web(caller)
				}
				address := handedTo(t, s.callback(prov, caller, session, query), prov.name)
				require.Equal(t, query, handedQuery(t, address, prov.id, s.finishAt(prov)))

				require.NotNil(t, s.kv(prov.id+"_state_"+state), "Matty spends it")
				require.Empty(t, s.fake.requests(), "no outside request")
				require.Empty(t, s.links(t, prov).Users, "nothing linked")

				// A page that is loaded again hands over the same.
				require.Equal(t, address, handedTo(t, s.callback(prov, caller, session, query), prov.name))

				response := s.appFinish(prov, acDave, matty(acDave), query)
				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				require.Contains(t, s.links(t, prov).Users, acDave)
				require.Nil(t, s.kv(prov.id+"_state_"+state), "spent")

				// Afterwards the address is worth nothing, here and there.
				requirePage(t, s.callback(prov, caller, session, query), http.StatusBadRequest, "This link has run out")
				requireRefused(t, s.appFinish(prov, acDave, matty(acDave), query), http.StatusBadRequest, accountCodeExpired, "twice")
				for _, line := range s.logged() {
					require.NotContains(t, line, state)
				}
			})
		}
	}
}

// Dave starts one and has Erin open its address and approve it. Erin's
// browser hands it to Erin's Matty, whose session cannot finish it.
func TestASignInHandedToSomebodyElsesMattyConnectsNobody(t *testing.T) {
	for _, prov := range accountProviders {
		s := newAccountsScene(t)
		state, location := s.startReturn(t, prov, acDave)
		query := s.answerFor(t, prov, state, location)
		handedTo(t, s.callback(prov, acErin, web(acErin), query), prov.name)

		requireRefused(t, s.appFinish(prov, acErin, matty(acErin), query), http.StatusForbidden, accountCodeOtherSession, "erin")
		require.Empty(t, s.links(t, prov).Users)
		require.Empty(t, s.fake.requests())
	}
}

func TestOnlyMattyPlasmasSchemeIsHandedTo(t *testing.T) {
	for _, prov := range accountProviders {
		s := newAccountsScene(t)
		for _, body := range []string{
			`{"returnTo":"https"}`, `{"returnTo":"javascript"}`, `{"returnTo":"CEO.villa.mattyplasma"}`,
			`{"returnTo":"ceo.villa.mattyplasma:"}`, `{"returnTo":7}`, `[]`, `{`,
		} {
			response := s.serve(http.MethodPost, appPath(prov, "connect"), acDave, matty(acDave), body, returnHeaders)
			requireRefused(t, response, http.StatusBadRequest, accountCodeBadRequest, body)
		}
		require.Empty(t, s.keysWith(prov.id+"_state_"))

		// What an app with a window of its own sends, and none of these counted.
		for _, body := range []string{"", "{}", `{"returnTo":""}`} {
			response := s.serve(http.MethodPost, appPath(prov, "connect"), acDave, matty(acDave), body, returnHeaders)
			require.Equal(t, http.StatusOK, response.Code, body)
			require.NotContains(t, response.Body.String(), "returnTo")
		}
	}

	for _, query := range []string{
		"", "state=a b", "state=a\"b", "state=a<b", "state=a\nb", "state=\xc3\xa9", "state=" + strings.Repeat("a", maxAccountReturnQuery),
	} {
		require.Empty(t, accountReturnAddress(accountReturnPlasma, accountSteam, "https://a.example/c", query), "%.40q", query)
	}
	require.Empty(t, accountReturnAddress("https", accountSteam, "https://a.example/c", "state=a"))
	require.Empty(t, accountReturnAddress("", accountSteam, "https://a.example/c", "state=a"))
	require.Empty(t, accountReturnAddress(accountReturnPlasma, accountSteam, "", "state=a"), "no name of its own")
	require.Equal(t, "ceo.villa.mattyplasma:/steam?from=https%3A%2F%2Fa.example%2Fc&state=a&from=b",
		accountReturnAddress(accountReturnPlasma, accountSteam, "https://a.example/c?state=a", "state=a&from=b"), "its own comes first")
}

// An address that is too long, or too old, is not handed over, and the state
// goes the way it always went.
func TestAStateTheBrowserCannotHandOverIsSpent(t *testing.T) {
	for _, prov := range accountProviders {
		s := newAccountsScene(t)
		state, _ := s.startReturn(t, prov, acDave)
		requirePage(t, s.callback(prov, "", "", "state="+state+"&x="+strings.Repeat("a", maxAccountReturnQuery)), http.StatusBadRequest, "Finish in Matty")
		require.Nil(t, s.kv(prov.id+"_state_"+state))

		state, _ = s.startReturn(t, prov, acDave)
		requirePage(t, s.callback(prov, "", "", "state="+state+"&state="+state), http.StatusBadRequest, "This link has run out")
		require.NotNil(t, s.kv(prov.id+"_state_"+state))
		s.setKV(prov.id+"_state_"+state, []byte(strings.Replace(string(s.kv(prov.id+"_state_"+state)), `"at":`, `"at":1,"x":`, 1)))
		requirePage(t, s.callback(prov, "", "", "state="+state), http.StatusBadRequest, "This link has run out")
		require.Nil(t, s.kv(prov.id+"_state_"+state))
	}
}

// handheldBrowsers are the User-Agents of browsers that say they are on a phone
// or a tablet, in capitals or not. desktopBrowsers are those of others, one that
// says nothing among them.
var (
	handheldBrowsers = []string{
		"Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/149.0.0.0 Mobile Safari/537.36",
		"Mozilla/5.0 (Android 16; Tablet; rv:152.0) Gecko/152.0 Firefox/152.0",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 18_7 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.0 Mobile/15E148 Safari/604.1",
		"Mozilla/5.0 (iPad; CPU OS 18_7 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.0 Mobile/15E148 Safari/604.1",
		"Mozilla/5.0 (iPod touch; CPU OS 15_8 like Mac OS X) AppleWebKit/605.1.15",
		"a browser on ANDROID", "a browser on an iphone",
	}
	desktopBrowsers = []string{
		"Mozilla/5.0 (X11; Linux x86_64; rv:152.0) Gecko/20100101 Firefox/152.0",
		"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/149.0.0.0 Safari/537.36",
		"",
	}
)

// Matty Plasma runs on desktop computers only: a phone's or a tablet's browser
// is handed nothing, and the state goes the way it always went.
func TestAPhonesOrTabletsBrowserHandsNoSignInBack(t *testing.T) {
	for _, prov := range accountProviders {
		scene := func() (s *accountsScene, state, query string, arrive func(agent string) *httptest.ResponseRecorder) {
			s = newAccountsScene(t)
			state, location := s.startReturn(t, prov, acDave)
			query = s.answerFor(t, prov, state, location)

			return s, state, query, func(agent string) *httptest.ResponseRecorder {
				return s.serve(http.MethodGet, prov.callbackPath+"?"+query, "", "", "", map[string]string{"User-Agent": agent})
			}
		}

		for _, agent := range handheldBrowsers {
			s, state, query, arrive := scene()
			page := arrive(agent)
			requirePage(t, page, http.StatusBadRequest, "Finish in Matty", agent)
			require.NotContains(t, page.Body.String(), accountReturnPlasma, agent)
			require.Nil(t, s.kv(prov.id+"_state_"+state), agent)
			requireRefused(t, s.appFinish(prov, acDave, matty(acDave), query), http.StatusBadRequest, accountCodeExpired, agent)
			require.Empty(t, s.links(t, prov).Users, agent)
			require.Empty(t, s.fake.requests(), agent)
		}

		s, _, query, arrive := scene()
		for _, agent := range desktopBrowsers {
			require.Equal(t, query, handedQuery(t, handedTo(t, arrive(agent), prov.name), prov.id, s.finishAt(prov)), agent)
		}
	}
}

func TestCancellingInTheBrowserIsToldToMatty(t *testing.T) {
	s := newAccountsScene(t)
	state, _ := s.startReturn(t, hytaleProvider, acDave)
	query := "error=access_denied&error_description=no&state=" + state
	handedTo(t, s.callback(hytaleProvider, "", "", query), "Hytale")
	requireRefused(t, s.appFinish(hytaleProvider, acDave, matty(acDave), query), http.StatusBadRequest, accountCodeCancelled, "cancelled")
}

func TestTwitchIsHandedBackToMattyToo(t *testing.T) {
	s := newTwitchScene(t)
	start := func(body string) *httptest.ResponseRecorder {
		return s.serve(http.MethodPost, twitchAppConnectPath, twDave, matty(twDave), body, returnHeaders)
	}
	requireRefused(t, start(`{"returnTo":"https"}`), http.StatusBadRequest, accountCodeBadRequest, "another scheme")

	response := start(returnBody)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var answer struct {
		URL      string `json:"url"`
		FinishAt string `json:"finishAt"`
		ReturnTo string `json:"returnTo"`
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &answer))
	require.Equal(t, accountReturnPlasma, answer.ReturnTo)
	location, err := url.Parse(answer.URL)
	require.NoError(t, err)
	state := location.Query().Get("state")

	masked := strings.Replace(response.Body.String(), twitchIDBase, "https://id.twitch.tv", 1)
	for _, name := range []string{"state", "nonce"} {
		masked = strings.ReplaceAll(masked, location.Query().Get(name), strings.Repeat("0", 64))
	}
	contractFixture(t, "twitch-app-connect-browser.json", []byte(masked))

	s.fake.grant("the-code", fakeGrant{sub: daveTwitch.ID, nonce: location.Query().Get("nonce"), who: daveTwitch})
	query := "code=the-code&scope=openid&state=" + state
	page := s.callback("", "", query)
	require.Equal(t, query, handedQuery(t, handedTo(t, page, "Twitch"), "twitch", answer.FinishAt))
	require.Empty(t, s.fake.requests())
	require.NotNil(t, s.kv(kvTwitchStatePrefix+state))
	if out := os.Getenv("VILLANET_PAGES_OUT"); out != "" {
		require.NoError(t, os.WriteFile(filepath.Join(out, "back-to-matty.html"), page.Body.Bytes(), 0o600))
	}

	// Another session, and then the state is gone for its own as well.
	finished := s.appFinish(twDave, matty(twDave), query)
	require.Equal(t, http.StatusOK, finished.Code, finished.Body.String())
	require.Equal(t, "1001", s.links(t).Users[twDave].ID)
	requirePage(t, s.callback("", "", query), http.StatusBadRequest, "This link has run out")

	// A phone's or a tablet's browser hands none over, as for Steam and Hytale.
	for _, agent := range handheldBrowsers {
		s := newTwitchScene(t)
		response := s.serve(http.MethodPost, twitchAppConnectPath, twDave, matty(twDave), returnBody, returnHeaders)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		states := s.keysWith(kvTwitchStatePrefix)
		require.Len(t, states, 1)

		query := "code=x&state=" + strings.TrimPrefix(states[0], kvTwitchStatePrefix)
		page := s.serve(http.MethodGet, twitchCallbackPath+"?"+query, "", "", "", map[string]string{"User-Agent": agent})
		requirePage(t, page, http.StatusBadRequest, "Finish in Matty", agent)
		require.NotContains(t, page.Body.String(), accountReturnPlasma, agent)
		require.Nil(t, s.kv(states[0]), agent)
	}

	// A sign-in of Matty for Android's stays one no browser can hand over.
	state, _ = s.appStart(t, twDave)
	requirePage(t, s.callback("", "", "code=x&state="+state), http.StatusBadRequest, "Finish in Matty")
	require.Nil(t, s.kv(kvTwitchStatePrefix+state))
}
