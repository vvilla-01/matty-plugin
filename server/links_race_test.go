package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
	"github.com/stretchr/testify/require"
)

// A link is two entries that name each other, and one person's requests can
// arrive together. Whatever order they are worked out in, nothing is left
// naming somebody that an unlink would not find.

// midwayAPI runs midway once, just before one of the changes a request makes
// to the entries of a link: the first, or as many later as after says.
type midwayAPI struct {
	plugin.API

	after   int32
	changes atomic.Int32
	midway  func()
}

func (a *midwayAPI) before(key string) {
	if !strings.HasPrefix(key, kvLinkByKeyPrefix) && !strings.HasPrefix(key, kvLinkByUserPrefix) {
		return
	}
	if a.changes.Add(1) == a.after+1 {
		a.midway()
	}
}

func (a *midwayAPI) KVSet(key string, value []byte) *model.AppError {
	a.before(key)

	return a.API.KVSet(key, value)
}

func (a *midwayAPI) KVDelete(key string) *model.AppError {
	a.before(key)

	return a.API.KVDelete(key)
}

// together makes both requests, the second as far as it can get while the
// first is part way through its changes: to its end, unless it has to wait
// for the first. False when the first made too few changes for that, and the
// second was never made.
func (s *accessScene) together(t *testing.T, after int32, first, second func() *httptest.ResponseRecorder) bool {
	t.Helper()

	var answered chan *httptest.ResponseRecorder
	s.p.SetAPI(&midwayAPI{API: s.api, after: after, midway: func() {
		answered = make(chan *httptest.ResponseRecorder, 1)
		ended := make(chan struct{})
		go func() {
			defer close(ended)
			answered <- second()
		}()
		select {
		case <-ended:
		case <-time.After(50 * time.Millisecond):
		}
	}})
	defer s.p.SetAPI(s.api)

	response := first()
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	if answered == nil {
		return false
	}

	select {
	case response = <-answered:
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	case <-time.After(10 * time.Second):
		require.Fail(t, "the second request never ended")
	}

	return true
}

// keysNaming is every stream key whose entry names somebody.
func (s *accessScene) keysNaming(userID string) []string {
	s.faults.lock.Lock()
	defer s.faults.lock.Unlock()

	keys := []string{}
	for key, value := range s.store {
		if strings.HasPrefix(key, kvLinkByKeyPrefix) && string(value) == userID {
			keys = append(keys, strings.TrimPrefix(key, kvLinkByKeyPrefix))
		}
	}

	return keys
}

func TestTwoLinkRequestsAtOnceLeaveOneLink(t *testing.T) {
	const dansOtherToken = "33333333-3333-4333-8333-333333333333"

	for name, requests := range map[string]func(s *accessScene) (first, second func() *httptest.ResponseRecorder){
		"two links to two streams": func(s *accessScene) (first, second func() *httptest.ResponseRecorder) {
			return func() *httptest.ResponseRecorder { return s.link(sceneLocked, dansToken) },
				func() *httptest.ResponseRecorder { return s.link(sceneLocked, dansOtherToken) }
		},
		"an unlink, and a link to the same stream": func(s *accessScene) (first, second func() *httptest.ResponseRecorder) {
			require.Equal(t, http.StatusOK, s.link(sceneLocked, dansToken).Code)

			return func() *httptest.ResponseRecorder { return s.unlink(sceneLocked) },
				func() *httptest.ResponseRecorder { return s.link(sceneLocked, dansToken) }
		},
		"an unlink, and a link to another stream": func(s *accessScene) (first, second func() *httptest.ResponseRecorder) {
			require.Equal(t, http.StatusOK, s.link(sceneLocked, dansToken).Code)

			return func() *httptest.ResponseRecorder { return s.unlink(sceneLocked) },
				func() *httptest.ResponseRecorder { return s.link(sceneLocked, dansOtherToken) }
		},
		"a link, and an unlink": func(s *accessScene) (first, second func() *httptest.ResponseRecorder) {
			require.Equal(t, http.StatusOK, s.link(sceneLocked, dansToken).Code)

			return func() *httptest.ResponseRecorder { return s.link(sceneLocked, dansOtherToken) },
				func() *httptest.ResponseRecorder { return s.unlink(sceneLocked) }
		},
	} {
		t.Run(name, func(t *testing.T) {
			for after := int32(0); ; after++ {
				s := newAccessScene(t)
				s.pointedAt(newFakeBroadcastBox(t, map[string]string{dansToken: "videokey-dan", dansOtherToken: "videokey-dan-too"}))
				first, second := requests(s)
				if !s.together(t, after, first, second) {
					require.Positive(t, after)
					return
				}

				// Whichever was last, what is left is a whole link or none.
				key, err := s.p.linkOf(sceneLocked)
				require.NoError(t, err)
				if key == "" {
					require.Empty(t, s.keysNaming(sceneLocked), "after %d changes", after)
				} else {
					require.Equal(t, []string{key}, s.keysNaming(sceneLocked), "after %d changes", after)
				}

				// And an unlink after it leaves nothing at all.
				require.Equal(t, http.StatusOK, s.unlink(sceneLocked).Code)
				require.Empty(t, s.keysNaming(sceneLocked), "after %d changes", after)
			}
		})
	}
}

// Two nodes can write at once, and an entry can then be left by itself. A stream
// is somebody's only while their own entry names it too, however its case was
// written, on the card and on the boards alike.
func TestAStreamIsOnlyTheirsWhileBothEntriesAgree(t *testing.T) {
	s := newAccessScene(t)
	cfg := s.p.getConfiguration()
	credited := func(key string) string {
		t.Helper()

		streams := s.p.decorate([]bbStream{rawLive(key)}, cfg)
		require.Len(t, streams, 1)
		user := newIdentityResolver(s.p).user(normalizeKey(key))
		if user == nil {
			require.Empty(t, streams[0].UserID, "the card and the boards agree")
			return ""
		}
		require.Equal(t, user.Id, streams[0].UserID, "the card and the boards agree")

		return user.Id
	}

	require.Equal(t, sceneLinked, credited("videokey-dave"))
	require.Equal(t, sceneLinked, credited("VideoKey-Dave"))
	s.setKV(kvLinkByUserPrefix+sceneLinked, []byte("VIDEOKEY-Dave"))
	require.Equal(t, sceneLinked, credited("videokey-dave"), "as Broadcast Box wrote it when they linked")

	// Left behind beside a link of theirs to another stream.
	s.setKV(kvLinkByKeyPrefix+"videokey-was-daves", []byte(sceneLinked))
	require.Empty(t, credited("videokey-was-daves"))
	require.Equal(t, sceneLinked, credited("videokey-dave"))

	// Left behind by an unlink.
	s.setKV(kvLinkByUserPrefix+sceneLinked, nil)
	require.Empty(t, credited("videokey-dave"))

	// Nor does it keep the stream from whoever proves it, or from somebody of
	// that name while names are matched.
	s.setKV(kvLinkByKeyPrefix+"dan", []byte(sceneLinked))
	streams := s.p.decorate([]bbStream{rawLive("dan")}, cfg)
	require.Equal(t, sceneLocked, streams[0].UserID)
	require.Equal(t, linkSourceUsername, streams[0].LinkSource)
	require.NoError(t, s.p.setLink(sceneLocked, "videokey-dave", dansToken))
	require.Equal(t, sceneLocked, credited("videokey-dave"))
}

// Broadcast Box compares names with strings.EqualFold, and so does the plugin,
// letter by letter and in any script. Two names that it tells apart can be
// linked by two people, and each is credited with their own.
func TestNamesBroadcastBoxTellsApartAreToldApartHere(t *testing.T) {
	for r := rune(1); r <= unicode.MaxRune; r++ {
		if name := "a" + string(r) + "b"; !strings.EqualFold(name, normalizeKey(name)) {
			require.Fail(t, "another name", "%q becomes %q", name, normalizeKey(name))
		}
	}
	require.Equal(t, "videokey-jürgen", normalizeKey("VideoKey-JÜRGEN"))

	s := newAccessScene(t)
	cfg := s.p.getConfiguration().Clone()
	cfg.StreamNameOverrides = "İstanbul = The city"
	require.Equal(t, "The city", s.p.decorate([]bbStream{rawLive("İstanbul")}, cfg)[0].Title)

	require.NoError(t, s.p.setLink(sceneLocked, "İSTANBUL", dansToken))
	require.NoError(t, s.p.setLink(sceneLetIn, "istanbul", "44444444-4444-4444-8444-444444444444"))
	for key, owner := range map[string]string{"İstanbul": sceneLocked, "istanbul": sceneLetIn, "ISTANBUL": sceneLetIn} {
		streams := s.p.decorate([]bbStream{rawLive(key)}, cfg)
		require.Len(t, streams, 1)
		require.Equal(t, owner, streams[0].UserID, key)
	}
}

// oneAccountAPI finds one account, whatever name it is asked for.
type oneAccountAPI struct {
	plugin.API

	found *model.User
}

func (a oneAccountAPI) GetUserByUsername(string) (*model.User, *model.AppError) {
	return a.found, nil
}

// While stream keys are matched to usernames, a stream is only somebody's when
// its name is their username, in whatever case and otherwise letter for letter.
// The plugin sees to that itself, whatever account Mattermost finds.
func TestAStreamIsMatchedOnlyToTheAccountOfItsName(t *testing.T) {
	s := newAccessScene(t)
	s.p.SetAPI(oneAccountAPI{API: s.api, found: s.users[sceneLocked]})
	cfg := s.p.getConfiguration()
	require.True(t, cfg.AutoLinkByUsername)

	for key, matched := range map[string]string{
		"dan": sceneLocked, "Dan": sceneLocked, "DAN": sceneLocked, "dán": "", "dan-too": "", "radio": "",
	} {
		userID, source, err := s.p.resolveUser(key, cfg)
		require.NoError(t, err)
		require.Equal(t, matched, userID, key)
		require.Equal(t, matched != "", source == linkSourceUsername, key)
	}
}

// While a link cannot be read, whose stream it is counts as nobody's, on its
// card and on the boards, and what its owner may do is not guessed at.
func TestAStreamIsNobodysWhileItsLinkCannotBeRead(t *testing.T) {
	for _, unread := range []string{kvLinkByKeyPrefix + "videokey-dave", kvLinkByUserPrefix + sceneLinked} {
		s := newAccessScene(t)
		cfg := s.p.getConfiguration()
		s.faults.failRead(unread)
		require.Empty(t, s.p.decorate([]bbStream{rawLive("videokey-dave")}, cfg)[0].UserID, unread)
		require.Nil(t, newIdentityResolver(s.p).user("videokey-dave"), unread)
		require.Equal(t, http.StatusServiceUnavailable, s.serve(http.MethodGet, "/api/v1/watch/popout", sceneLinked, "", nil).Code, unread)

		s.faults.healRead(unread)
		require.Equal(t, sceneLinked, s.p.decorate([]bbStream{rawLive("videokey-dave")}, cfg)[0].UserID, unread)
	}
}
