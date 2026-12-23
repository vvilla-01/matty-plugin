package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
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
