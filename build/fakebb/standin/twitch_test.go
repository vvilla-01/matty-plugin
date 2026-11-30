package standin

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// twitchServer is the stand-in on a port of its own, and a client that does
// not follow where an approval sends it.
func twitchServer(t *testing.T, channels ...string) (*Twitch, *httptest.Server, *http.Client) {
	t.Helper()

	twitch := NewTwitch(channels...)
	server := httptest.NewServer(twitch)
	t.Cleanup(server.Close)

	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	return twitch, server, client
}

func twitchForm(t *testing.T, client *http.Client, address string, form url.Values) (int, map[string]any) {
	t.Helper()

	response, err := client.PostForm(address, form)
	require.NoError(t, err)
	defer response.Body.Close()

	var answer map[string]any
	body, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	if len(body) > 0 {
		require.NoError(t, json.Unmarshal(body, &answer), string(body))
	}

	return response.StatusCode, answer
}

func helixGet(t *testing.T, client *http.Client, address, clientID, token string) (int, []map[string]any) {
	t.Helper()

	request, err := http.NewRequest(http.MethodGet, address, nil)
	require.NoError(t, err)
	request.Header.Set("Client-Id", clientID)
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := client.Do(request)
	require.NoError(t, err)
	defer response.Body.Close()

	var answer struct {
		Data []map[string]any `json:"data"`
	}
	if response.StatusCode == http.StatusOK {
		require.NoError(t, json.NewDecoder(response.Body).Decode(&answer))
		require.NotEmpty(t, response.Header.Get("Ratelimit-Remaining"))
	}

	return response.StatusCode, answer.Data
}

func appToken(t *testing.T, client *http.Client, server *httptest.Server, clientID string) string {
	t.Helper()

	status, answer := twitchForm(t, client, server.URL+"/oauth2/token", url.Values{
		"client_id": {clientID}, "client_secret": {"a secret"}, "grant_type": {"client_credentials"},
	})
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, "bearer", answer["token_type"])
	require.Positive(t, answer["expires_in"])

	return answer["access_token"].(string)
}

func authorizeAddress(server *httptest.Server, extra url.Values) string {
	query := url.Values{
		"response_type": {"code"}, "client_id": {"app"}, "redirect_uri": {"https://chat.example.com/plugins/x/callback"},
		"scope": {"openid"}, "state": {"the-state"}, "nonce": {"the-nonce"}, "force_verify": {"true"},
	}
	for name, values := range extra {
		query[name] = values
	}

	return server.URL + "/oauth2/authorize?" + query.Encode()
}

// An application's token, as Twitch hands one out for a Client ID and a
// Client Secret, is good for Helix and for /oauth2/validate, names its
// application, and is no longer good once revoked.
func TestStandInTwitchHandsOutAnApplicationsToken(t *testing.T) {
	_, server, client := twitchServer(t)

	status, answer := twitchForm(t, client, server.URL+"/oauth2/token", url.Values{"client_secret": {"s"}, "grant_type": {"client_credentials"}})
	require.Equal(t, http.StatusBadRequest, status, "no Client ID")
	require.Equal(t, "invalid client", answer["message"])
	status, _ = twitchForm(t, client, server.URL+"/oauth2/token", url.Values{"client_id": {"app"}, "grant_type": {"client_credentials"}})
	require.Equal(t, http.StatusForbidden, status, "no secret")

	token := appToken(t, client, server, "app")

	request, err := http.NewRequest(http.MethodGet, server.URL+"/oauth2/validate", nil)
	require.NoError(t, err)
	request.Header.Set("Authorization", "OAuth "+token)
	response, err := client.Do(request)
	require.NoError(t, err)
	var validated map[string]any
	require.NoError(t, json.NewDecoder(response.Body).Decode(&validated))
	_ = response.Body.Close()
	require.Equal(t, http.StatusOK, response.StatusCode)
	require.Equal(t, "app", validated["client_id"])

	status, _ = helixGet(t, client, server.URL+"/helix/streams?type=live&user_id=1", "another app", token)
	require.Equal(t, http.StatusUnauthorized, status, "a token is its own application's")
	status, _ = helixGet(t, client, server.URL+"/helix/streams?type=live&user_id=1", "app", "made up")
	require.Equal(t, http.StatusUnauthorized, status)

	status, _ = twitchForm(t, client, server.URL+"/oauth2/revoke", url.Values{"client_id": {"app"}, "token": {token}})
	require.Equal(t, http.StatusOK, status)
	status, _ = helixGet(t, client, server.URL+"/helix/streams?type=live&user_id=1", "app", token)
	require.Equal(t, http.StatusUnauthorized, status)
}

// Connecting: the approval sends the browser back with a code, which is
// exchanged once, for the address it was issued for, for a token and an ID
// token that name the channel, the application and the nonce; the token says
// whose it is. Cancel goes back with access_denied.
func TestStandInTwitchConnectsAChannel(t *testing.T) {
	twitch, server, client := twitchServer(t)
	twitch.Now = func() time.Time { return time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC) }

	// The page, when nobody was picked in the address.
	page, err := client.Get(authorizeAddress(server, nil))
	require.NoError(t, err)
	body, err := io.ReadAll(page.Body)
	require.NoError(t, err)
	_ = page.Body.Close()
	require.Equal(t, http.StatusOK, page.StatusCode)
	require.Contains(t, string(body), `name="state" value="the-state"`)
	require.Contains(t, string(body), `name="as"`)

	for name, extra := range map[string]url.Values{
		"a token, not a code": {"response_type": {"token"}},
		"no openid":           {"scope": {"user:read:email"}},
		"no client":           {"client_id": {""}},
		"no address":          {"redirect_uri": {"chat.example.com"}},
		"a bad login":         {"as": {"Alice Smith"}},
	} {
		response, err := client.Get(authorizeAddress(server, extra))
		require.NoError(t, err)
		_ = response.Body.Close()
		require.Equal(t, http.StatusBadRequest, response.StatusCode, name)
	}

	cancelled, err := client.Get(authorizeAddress(server, url.Values{"cancel": {"1"}}))
	require.NoError(t, err)
	_ = cancelled.Body.Close()
	back, err := url.Parse(cancelled.Header.Get("Location"))
	require.NoError(t, err)
	require.Equal(t, "access_denied", back.Query().Get("error"))
	require.Equal(t, "the-state", back.Query().Get("state"))

	approved, err := client.Get(authorizeAddress(server, url.Values{"as": {"alice"}}))
	require.NoError(t, err)
	_ = approved.Body.Close()
	require.Equal(t, http.StatusFound, approved.StatusCode)
	back, err = url.Parse(approved.Header.Get("Location"))
	require.NoError(t, err)
	require.Equal(t, "chat.example.com", back.Host)
	require.Equal(t, "the-state", back.Query().Get("state"))
	code := back.Query().Get("code")
	require.NotEmpty(t, code)

	exchange := url.Values{
		"client_id": {"app"}, "client_secret": {"s"}, "grant_type": {"authorization_code"},
		"code": {code}, "redirect_uri": {"https://chat.example.com/plugins/x/elsewhere"},
	}
	status, _ := twitchForm(t, client, server.URL+"/oauth2/token", exchange)
	require.Equal(t, http.StatusBadRequest, status, "another address")

	// That spent it: a code is good once, however it was used.
	exchange.Set("redirect_uri", "https://chat.example.com/plugins/x/callback")
	status, _ = twitchForm(t, client, server.URL+"/oauth2/token", exchange)
	require.Equal(t, http.StatusBadRequest, status, "spent")

	approved, err = client.Get(authorizeAddress(server, url.Values{"as": {"alice"}}))
	require.NoError(t, err)
	_ = approved.Body.Close()
	back, err = url.Parse(approved.Header.Get("Location"))
	require.NoError(t, err)
	exchange.Set("code", back.Query().Get("code"))
	status, answer := twitchForm(t, client, server.URL+"/oauth2/token", exchange)
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, "bearer", answer["token_type"])

	parts := strings.Split(answer["id_token"].(string), ".")
	require.Len(t, parts, 3)
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	require.NoError(t, err)
	var claims map[string]any
	require.NoError(t, json.Unmarshal(payload, &claims))
	require.Equal(t, "https://id.twitch.tv/oauth2", claims["iss"])
	require.Equal(t, "app", claims["aud"])
	require.Equal(t, "the-nonce", claims["nonce"])
	require.Equal(t, TwitchID("alice"), claims["sub"])
	require.EqualValues(t, twitch.Now().Add(15*time.Minute).Unix(), claims["exp"])

	status, users := helixGet(t, client, server.URL+"/helix/users", "app", answer["access_token"].(string))
	require.Equal(t, http.StatusOK, status)
	require.Len(t, users, 1)
	require.Equal(t, "alice", users[0]["login"])
	require.Equal(t, "Alice", users[0]["display_name"])
	require.Equal(t, TwitchID("alice"), users[0]["id"])

	// An application's token cannot ask whose it is.
	status, _ = helixGet(t, client, server.URL+"/helix/users", "app", appToken(t, client, server, "app"))
	require.Equal(t, http.StatusBadRequest, status)
}

// Get Users and Get Streams answer for the channels asked about, in Twitch's
// shapes; a channel is steered live and off, in a category, with a title and
// viewers; its picture is a JPEG of the size asked, and a channel that is
// not live is sent to the placeholder. Helix can be told to refuse.
func TestStandInTwitchListsWhoIsLive(t *testing.T) {
	twitch, server, client := twitchServer(t, "alice=Factorio", "bob")
	token := appToken(t, client, server, "app")

	status, users := helixGet(t, client, server.URL+"/helix/users?id="+TwitchID("bob")+"&login=alice&id=999", "app", token)
	require.Equal(t, http.StatusOK, status)
	require.Len(t, users, 2)
	require.Equal(t, "alice", users[0]["login"])
	require.Equal(t, "bob", users[1]["login"])

	streamsOf := func(ids ...string) []map[string]any {
		address := server.URL + "/helix/streams?type=live&first=100"
		for _, id := range ids {
			address += "&user_id=" + id
		}
		status, streams := helixGet(t, client, address, "app", token)
		require.Equal(t, http.StatusOK, status)

		return streams
	}

	live := streamsOf(TwitchID("alice"), TwitchID("bob"))
	require.Len(t, live, 1, "alice is live from the start, bob is not")
	require.Equal(t, "alice", live[0]["user_login"])
	require.Equal(t, TwitchID("alice"), live[0]["user_id"])
	require.Equal(t, "Factorio", live[0]["game_name"])
	require.Equal(t, "live", live[0]["type"])
	require.Equal(t, server.URL+"/previews-ttv/live_user_alice-{width}x{height}.jpg", live[0]["thumbnail_url"])
	_, err := time.Parse(time.RFC3339, live[0]["started_at"].(string))
	require.NoError(t, err)
	require.Empty(t, streamsOf(TwitchID("bob")), "only the channels asked about")

	steer := func(query string) {
		response, err := client.Post(server.URL+"/fake/twitch?"+query, "", nil)
		require.NoError(t, err)
		_ = response.Body.Close()
		require.Equal(t, http.StatusOK, response.StatusCode, query)
	}
	steer("login=bob&live=true&game=Hades&title=Speedrun&viewers=42")
	live = streamsOf(TwitchID("alice"), TwitchID("bob"))
	require.Len(t, live, 2)
	require.Equal(t, "Speedrun", live[1]["title"])
	require.EqualValues(t, 42, live[1]["viewer_count"])
	require.Equal(t, 3, twitch.Calls())

	steer("login=alice&live=false")
	require.Len(t, streamsOf(TwitchID("alice"), TwitchID("bob")), 1)
	channel, known := twitch.Channel("alice")
	require.True(t, known)
	require.False(t, channel.Live)

	// Pictures.
	picture, err := client.Get(server.URL + "/previews-ttv/live_user_bob-640x360.jpg")
	require.NoError(t, err)
	data, err := io.ReadAll(picture.Body)
	require.NoError(t, err)
	_ = picture.Body.Close()
	require.Equal(t, http.StatusOK, picture.StatusCode)
	require.Equal(t, "image/jpeg", picture.Header.Get("Content-Type"))
	decoded, err := jpeg.DecodeConfig(bytes.NewReader(data))
	require.NoError(t, err)
	require.Equal(t, 640, decoded.Width)
	require.Equal(t, 360, decoded.Height)

	offline, err := client.Get(server.URL + "/previews-ttv/live_user_alice-640x360.jpg")
	require.NoError(t, err)
	_ = offline.Body.Close()
	require.Equal(t, http.StatusFound, offline.StatusCode)
	require.Equal(t, "/ttv-static/404_preview-640x360.jpg", offline.Header.Get("Location"))

	// Helix refuses while told to.
	steer("api=429")
	status, _ = helixGet(t, client, server.URL+"/helix/streams?type=live&user_id=1", "app", token)
	require.Equal(t, http.StatusTooManyRequests, status)
	steer("api=200")
	status, _ = helixGet(t, client, server.URL+"/helix/streams?type=live&user_id=1", "app", token)
	require.Equal(t, http.StatusOK, status)

	// Steering it wrongly says so.
	for _, query := range []string{"login=Alice%20Smith&live=true", "api=99", "login=bob&viewers=-1"} {
		response, err := client.Post(server.URL+"/fake/twitch?"+query, "", nil)
		require.NoError(t, err)
		_ = response.Body.Close()
		require.Equal(t, http.StatusBadRequest, response.StatusCode, query)
	}

	// The same login is the same channel, every time.
	require.Equal(t, TwitchID("alice"), TwitchID("alice"))
	require.NotEqual(t, TwitchID("alice"), TwitchID("bob"))
	require.Regexp(t, `^[0-9]{9}$`, TwitchID("alice"))
}
