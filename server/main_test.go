package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/mattermost/mattermost/server/public/plugin"
	"github.com/stretchr/testify/require"
)

// Whoever asked first for a stream's picture has gone: it is fetched all the
// same, for everybody else waiting on it.
func TestServedFinishesWhatItBeganThoughWhoeverAskedHasGone(t *testing.T) {
	s, dave := previewScene(t)

	gone, leave := context.WithCancel(context.Background())
	leave()
	request := httptest.NewRequestWithContext(gone, http.MethodGet, twitchPreviewRoute+"?handle="+dave.Handle+"&v="+dave.PreviewVersion, nil)
	request.Header.Set("Mattermost-User-Id", twErin)
	response := httptest.NewRecorder()
	(&served{s.p}).ServeHTTP(nil, response, request)

	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Equal(t, jpegBytes, response.Body.Bytes())
}

// hungUp is Mattermost's answer once whoever asked has gone: no headers, and
// nothing written arrives.
type hungUp struct{}

func (hungUp) Header() http.Header       { return nil }
func (hungUp) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }
func (hungUp) WriteHeader(int)           {}

// A phone that loses its connection must not end the plugin: not on a route
// that answers, not on one that refuses, and not on one that panics.
func TestServedOutlivesWhoeverAskedLeaving(t *testing.T) {
	s, dave := previewScene(t)
	ask := func(w http.ResponseWriter, method, target string) {
		request := httptest.NewRequest(method, target, strings.NewReader(`{"a":`))
		request.Header.Set("Mattermost-User-Id", twErin)
		(&served{s.p}).ServeHTTP(nil, w, request)
	}

	for _, target := range []string{
		"GET " + twitchPreviewRoute + "?handle=" + dave.Handle + "&v=" + dave.PreviewVersion,
		"POST /api/v1/me/link",
		"GET /api/v1/nothing",
	} {
		method, route, _ := strings.Cut(target, " ")
		require.NotPanics(t, func() { ask(hungUp{}, method, route) }, target)
	}

	require.NotPanics(t, func() {
		w := &answer{ResponseWriter: hungUp{}}
		defer s.p.recoverRequest(w, httptest.NewRequest(http.MethodGet, "/api/v1/live", nil))
		panic("a fault")
	})
}

// Headers set on an answer are the ones that are sent.
func TestAnswerSendsItsHeaders(t *testing.T) {
	sent := httptest.NewRecorder()
	writeError(&answer{ResponseWriter: sent}, http.StatusTeapot, "No.")

	require.Equal(t, http.StatusTeapot, sent.Code)
	require.Equal(t, "application/json", sent.Result().Header.Get("Content-Type"))
}

// Mattermost finds a plugin's hooks by their methods, so every one of the
// plugin's has to be there on what it is given.
func TestServedHasThePluginsHooks(t *testing.T) {
	hooks := reflect.TypeFor[plugin.Hooks]()
	found := 0
	for i := range hooks.NumMethod() {
		name := hooks.Method(i).Name
		_, has := reflect.TypeFor[*Plugin]().MethodByName(name)
		_, still := reflect.TypeFor[*served]().MethodByName(name)
		require.Equal(t, has, still, name)
		if has {
			found++
		}
	}
	require.NotZero(t, found)
}
