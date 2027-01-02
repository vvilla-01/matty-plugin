package main

import (
	"compress/gzip"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// unpacked is what a packed answer says, checking that it is one.
func unpacked(t *testing.T, answer *httptest.ResponseRecorder) string {
	t.Helper()

	require.Equal(t, http.StatusOK, answer.Code)
	require.Equal(t, "gzip", answer.Header().Get("Content-Encoding"))
	require.Equal(t, []string{"Accept-Encoding"}, answer.Header().Values("Vary"))
	require.Equal(t, "application/json", answer.Header().Get("Content-Type"))
	reader, err := gzip.NewReader(answer.Body)
	require.NoError(t, err)
	text, err := io.ReadAll(reader)
	require.NoError(t, err)

	return string(text)
}

// requireAsItIs checks that an answer was not packed.
func requireAsItIs(t *testing.T, answer *httptest.ResponseRecorder, about string) {
	t.Helper()

	require.Empty(t, answer.Header().Values("Content-Encoding"), about)
}

// What a browser sends of its own accord.
var browserPacking = map[string]string{"Accept-Encoding": "gzip, deflate, br, zstd"}

// A long list is packed for whoever takes gzip and for nobody else, and is the
// same list under the same tag either way: a reader who holds it is told 304
// whichever form it came in.
func TestALongListIsPackedForWhoeverTakesIt(t *testing.T) {
	s := newAccessScene(t)
	s.api.On("PublishWebSocketEvent", wsEventStreams, mock.Anything, mock.Anything).Return()
	current := &snapshot{Configured: true, FetchedAt: 1}
	for i := range 40 {
		key := "videokey-" + strconv.Itoa(i)
		current.Streams = append(current.Streams, apiStream{StreamKey: key, Handle: s.p.streamHandle(key), Title: "Stream " + strconv.Itoa(i)})
		current.AllTime = append(current.AllTime, leaderEntry{Rank: i + 1, Title: "Stream " + strconv.Itoa(i), Seconds: int64(4000 - i), UserID: key})
	}
	s.p.publish(current)

	for _, path := range []string{"/api/v1/streams", "/api/v1/boards"} {
		plain := s.serve(http.MethodGet, path, sceneLinked, "", nil)
		require.Equal(t, http.StatusOK, plain.Code, path)
		requireAsItIs(t, plain, path)
		require.Equal(t, []string{"Accept-Encoding"}, plain.Header().Values("Vary"), path)
		body, tag := plain.Body.String(), plain.Header().Get("ETag")
		require.Greater(t, len(body), packedFrom, path)

		packed := s.serve(http.MethodGet, path, sceneLinked, "", browserPacking)
		require.Less(t, packed.Body.Len(), len(body)/2, path)
		require.Equal(t, tag, packed.Header().Get("ETag"), path)
		require.Equal(t, "private, no-cache", packed.Header().Get("Cache-Control"), path)
		require.Equal(t, body, unpacked(t, packed), path)

		for _, takes := range []string{"", "identity", "br", "*", "gzip;q=0", "gzip ; q=0.0, br", "x-gzip"} {
			answer := s.serve(http.MethodGet, path, sceneLinked, "", map[string]string{"Accept-Encoding": takes})
			requireAsItIs(t, answer, takes)
			require.Equal(t, body, answer.Body.String(), takes)
		}
		for _, takes := range []string{"gzip", "GZIP;q=0.5", "br;q=1.0, gzip;q=0.8, *;q=0.1"} {
			require.Equal(t, body, unpacked(t, s.serve(http.MethodGet, path, sceneLinked, "", map[string]string{"Accept-Encoding": takes})), takes)
		}

		for _, held := range []string{tag, "W/" + tag} {
			answer := s.serve(http.MethodGet, path, sceneLinked, "", map[string]string{"Accept-Encoding": "gzip", "If-None-Match": held})
			require.Equal(t, http.StatusNotModified, answer.Code, path)
			requireAsItIs(t, answer, path)
			require.Empty(t, answer.Body.String(), path)
			require.Equal(t, tag, answer.Header().Get("ETag"), path)
			require.Equal(t, []string{"Accept-Encoding"}, answer.Header().Values("Vary"), path)
		}

		// Only the list itself: no refusal.
		refused := s.serve(http.MethodHead, path, sceneLinked, "", browserPacking)
		require.Equal(t, http.StatusMethodNotAllowed, refused.Code, path)
		requireAsItIs(t, refused, path)
	}
}

// A list that fits in one packet stays as it is, and still says that a longer
// one would not.
func TestAShortListIsNotPacked(t *testing.T) {
	s := newAccessScene(t)
	answer := s.serve(http.MethodGet, "/api/v1/banners", sceneLinked, "", browserPacking)
	require.Equal(t, http.StatusOK, answer.Code)
	require.Less(t, answer.Body.Len(), packedFrom)
	requireAsItIs(t, answer, "banners")
	require.Equal(t, []string{"Accept-Encoding"}, answer.Header().Values("Vary"))

	for size, want := range map[int]string{packedFrom - 1: "", packedFrom: "gzip"} {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/", nil)
		request.Header.Set("Accept-Encoding", "gzip")
		writeListRaw(recorder, request, []byte(strings.Repeat("1", size)))
		require.Equal(t, want, recorder.Header().Get("Content-Encoding"), "%d", size)
	}
}

// Mattermost may have put a Vary of its own on an answer before the plugin is
// asked: it stays, and what packing adds is there once.
func TestWhatMattermostSaysAnAnswerVariesByStays(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.Header.Set("If-None-Match", `"held"`)

	fresh := httptest.NewRecorder()
	fresh.Header().Set("Vary", "Origin")
	require.False(t, unchangedSince(fresh, request, "tag"))
	writeList(fresh, request, []string{"one"})
	require.Equal(t, []string{"Origin", "Accept-Encoding"}, fresh.Header().Values("Vary"))

	same := httptest.NewRecorder()
	same.Header().Set("Vary", "Origin")
	require.True(t, unchangedSince(same, request, "held"))
	require.Equal(t, []string{"Origin", "Accept-Encoding"}, same.Header().Values("Vary"))
}

// The chat of a stream, whose tag is what it says and never how it was sent.
func TestTheChatOfAStreamIsPacked(t *testing.T) {
	c := newChatScene(t)
	for i := range 3 {
		c.say(t, sceneLinked, "videokey-dave", strings.Repeat("hello ", 200)+strconv.Itoa(i))
	}
	path := "/api/v1/stream-chat?handle=" + c.handle("videokey-dave")
	plain := c.serve(http.MethodGet, path, sceneLinked, "", nil)
	requireAsItIs(t, plain, "not asked for")
	packed := c.serve(http.MethodGet, path, sceneLinked, "", browserPacking)
	require.Equal(t, plain.Header().Get("ETag"), packed.Header().Get("ETag"))
	require.Equal(t, plain.Body.String(), unpacked(t, packed))
}

// What is the reader's own can hold a stream key, a token or a code, and how
// small it gets would say something of it: /me is never packed, however long.
func TestWhatIsSomebodysOwnIsNeverPacked(t *testing.T) {
	s := newAccessScene(t)
	answer := s.serve(http.MethodGet, "/api/v1/me", sceneLinked, "", browserPacking)
	require.Equal(t, http.StatusOK, answer.Code)
	require.Contains(t, answer.Body.String(), "videokey-dave")
	requireAsItIs(t, answer, "me")
	require.Empty(t, answer.Header().Values("Vary"))

	// And these are all there is that packs: another one is a decision, for
	// which see packed.go.
	require.Equal(t, []string{
		"handleAccounts", "handleBanners", "handleBoards", "handleChatRead", "handleClipCards",
		"handleClipList", "handleLevels", "handleLooks", "handleStreams",
	}, whoCalls(t, "writeList", "writeListRaw", "packed"))
}

// whoCalls is the functions of the plugin that call one of these, but for
// those themselves.
func whoCalls(t *testing.T, names ...string) []string {
	t.Helper()

	files, err := os.ReadDir(".")
	require.NoError(t, err)

	var callers []string
	for _, file := range files {
		if !strings.HasSuffix(file.Name(), ".go") || strings.HasSuffix(file.Name(), "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), file.Name(), nil, 0)
		require.NoError(t, err)
		for _, declared := range parsed.Decls {
			function, ok := declared.(*ast.FuncDecl)
			if !ok || slices.Contains(names, function.Name.Name) {
				continue
			}
			ast.Inspect(function, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok {
					return true
				}
				if name, ok := call.Fun.(*ast.Ident); ok && slices.Contains(names, name.Name) && !slices.Contains(callers, function.Name.Name) {
					callers = append(callers, function.Name.Name)
				}

				return true
			})
		}
	}
	slices.Sort(callers)

	return callers
}
