package main

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The one port serves Broadcast Box, the stand-in Steam, the stand-in Twitch
// and the stand-in push server, each at its own addresses.
func TestTheOnePortServesEveryStandIn(t *testing.T) {
	b := &box{streams: map[string]*stream{}, sessions: map[string]*session{}, inH264: map[string]bool{}}
	server := httptest.NewServer(b.routes([]string{"alice"}, []string{"alice=Factorio"}, ""))
	defer server.Close()

	for _, address := range []string{"/api/status", "/fake/steam", "/fake/twitch", "/fake/push", "/previews-ttv/live_user_alice-64x36.jpg"} {
		response, err := http.Get(server.URL + address)
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Errorf("GET %s: %d", address, response.StatusCode)
		}
	}

	// A message to an endpoint reaches the push server, which wants it encrypted.
	response, err := http.Post(server.URL+"/push/abc", "application/octet-stream", strings.NewReader("x"))
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusBadRequest {
		t.Errorf("POST /push/abc without Content-Encoding: %d", response.StatusCode)
	}
}

// A token is a stream's own name, as the plugin sends it (in base64) or as it
// is typed into curl, for a stream there is already and for one there is not.
func TestATokenIsItsStreamsName(t *testing.T) {
	for _, name := range []string{"victor", "alice", "bob", "carol", "a", "stream_2.b-c", "Ünïcode"} {
		if got := keyUnder(base64.StdEncoding.EncodeToString([]byte(name))); got != name {
			t.Errorf("%q in base64 is the stream %q", name, got)
		}
		if keyUnder(name) != name {
			t.Errorf("%q as it is typed is the stream %q", name, keyUnder(name))
		}
	}

	// What is not base64 of a name is its own name: a real token's shape, and
	// base64 of something no stream is called.
	for _, token := range []string{
		"11111111-1111-4111-8111-111111111111",
		base64.StdEncoding.EncodeToString([]byte("not a name!")),
		base64.StdEncoding.EncodeToString([]byte{0xff, 0x00}),
		"",
	} {
		if got := keyUnder(token); got != token {
			t.Errorf("%q is the stream %q", token, got)
		}
	}
}

// A stream made through the admin API has a token of its own, which only the
// list shows, and no longer answers to its name. Replaced, the old one is
// nobody's.
func TestAStreamMadeThroughTheAdminAPI(t *testing.T) {
	b := &box{adminToken: "Secret", streams: map[string]*stream{}, sessions: map[string]*session{}, inH264: map[string]bool{}}
	routes := b.routes(nil, nil, "")
	ask := func(method, path, token, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+base64.StdEncoding.EncodeToString([]byte(token)))
		recorder := httptest.NewRecorder()
		routes.ServeHTTP(recorder, request)

		return recorder
	}
	const profiles = "/api/admin/profiles"
	tokenOf := func(key string) string {
		var listed []struct{ StreamKey, Token string }
		if err := json.Unmarshal(ask(http.MethodGet, profiles, "secret", "").Body.Bytes(), &listed); err != nil {
			t.Fatal(err)
		}
		for _, one := range listed {
			if one.StreamKey == key {
				return one.Token
			}
		}

		return ""
	}
	nameOf := func(token string) string {
		var profile struct{ StreamKey string }
		_ = json.Unmarshal(ask(http.MethodGet, "/api/whip/profile", token, "").Body.Bytes(), &profile)

		return profile.StreamKey
	}

	if code := ask(http.MethodGet, profiles, "wrong", "").Code; code != http.StatusUnauthorized {
		t.Errorf("a wrong admin token: %d", code)
	}
	if code := ask(http.MethodPost, profiles+"/reset-token", "secret", `{"streamKey":"bob-x4k2m"}`).Code; code != http.StatusBadRequest {
		t.Errorf("a new token for no stream: %d", code)
	}
	if code := ask(http.MethodPost, profiles+"/add-profile", "secret", `{"streamKey":"bob-x4k2m"}`).Code; code != http.StatusOK {
		t.Errorf("making a stream: %d", code)
	}
	if code := ask(http.MethodPost, profiles+"/add-profile", "secret", `{"streamKey":"bob-x4k2m"}`).Code; code != http.StatusBadRequest {
		t.Errorf("making it twice: %d", code)
	}
	first := tokenOf("bob-x4k2m")
	if nameOf(first) != "bob-x4k2m" || nameOf("bob-x4k2m") != "" {
		t.Errorf("the token is %q's, and its name %q's", nameOf(first), nameOf("bob-x4k2m"))
	}
	if code := ask(http.MethodPost, profiles+"/reset-token", "secret", `{"streamKey":"bob-x4k2m"}`).Code; code != http.StatusOK {
		t.Errorf("a new token: %d", code)
	}
	if second := tokenOf("bob-x4k2m"); second == first || nameOf(second) != "bob-x4k2m" || nameOf(first) == "bob-x4k2m" {
		t.Errorf("replaced: %q and %q", first, second)
	}
}
