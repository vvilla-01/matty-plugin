package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/vvilla-01/matty-plugin/server/picfetch"
)

// shownFake is the database in memory. The e2e test holds the SQL to the same.
type shownFake struct {
	links    [][2]string
	standing []string
	deleted  []string
	other    []string
	late     []string

	// failing is the read that fails, and during what happens while the
	// messages are read.
	failing string
	during  func()
	reads   int
}

func (f *shownFake) read(ctx context.Context, what string) error {
	f.reads++
	if what == "messages" && f.during != nil {
		f.during()
	}
	if f.failing == what {
		return errors.New("no connection")
	}

	return ctx.Err()
}

func (f *shownFake) previews(ctx context.Context, each func(page, preview string)) error {
	for _, link := range f.links {
		each(link[0], `{"images": [{"url": "`+link[1]+`"}]}`)
	}

	return f.read(ctx, "previews")
}

func (f *shownFake) messages(ctx context.Context, each func(text string, stands bool)) error {
	for _, text := range f.standing {
		each(text, true)
	}
	for _, text := range f.deleted {
		each(text, false)
	}

	return f.read(ctx, "messages")
}

func (f *shownFake) others(ctx context.Context, each func(text string)) error {
	for _, text := range f.other {
		each(text)
	}

	return f.read(ctx, "others")
}

func (f *shownFake) written(ctx context.Context, _ time.Time, each func(text string)) error {
	for _, text := range f.late {
		each(text)
	}

	return f.read(ctx, "written")
}

// shownScene is a keeper over a database in memory.
type shownScene struct {
	*keeperScene

	shown *shownFake
}

func newShownScene(t *testing.T) *shownScene {
	t.Helper()

	s := &shownScene{keeperScene: newKeeperScene(t), shown: &shownFake{}}
	s.p.API.GetConfig().SqlSettings.DriverName = model.NewPointer(model.DatabaseDriverPostgres)
	s.p.pictureKeeper().shown = func(*Plugin) (shownTexts, error) { return s.shown, nil }

	return s
}

// keep has the pictures fetched for one person.
func (s *shownScene) keep(addresses ...string) {
	s.t.Helper()
	for _, address := range addresses {
		s.web.set(address, outsideAnswer{body: keptGIF})
		require.Equal(s.t, http.StatusOK, s.ask(address, nil).Code, address)
	}
}

// kept is which of the pictures there still is a copy of.
func (s *shownScene) kept(addresses ...string) []string {
	s.t.Helper()
	left := []string{}
	for _, address := range addresses {
		before := s.web.count()
		s.web.set(address, outsideAnswer{err: errors.New("asked again")})
		if response := s.ask(address, nil); response.Code == http.StatusOK && s.web.count() == before {
			left = append(left, address)
		}
	}

	return left
}

func (s *shownScene) drop() keptPicturesDropped {
	s.t.Helper()
	dropped, err := s.p.dropUnusedPictures(context.Background())
	require.NoError(s.t, err)

	return dropped
}

func TestACopyGoesWithTheLastMessageThatShowsIt(t *testing.T) {
	s := newShownScene(t)
	const both, one, page, card, never = "https://a.example.com/both.gif", "https://a.example.com/one.gif", "https://a.example.com/page.gif", "https://a.example.com/card.gif", "https://a.example.com/never.gif"
	s.keep(both, one, page, card, never)

	s.shown.links = [][2]string{{"https://blog.example.com/cats", page}, {"https://blog.example.com/dogs", page}}
	s.shown.standing = []string{"![](" + both + ")", "see https://blog.example.com/cats", `{"attachments": [{"image_url": "` + card + `"}]}`}
	s.shown.deleted = []string{"![](" + both + ")", "![](" + one + ") again"}
	require.Equal(t, keptPicturesDropped{Pictures: 1, Bytes: int64(keptPictureHead + len(keptGIF))}, s.drop())
	require.Equal(t, 4, s.p.pictureKeeper().entries)
	require.Equal(t, 4*int64(keptPictureHead+len(keptGIF)), s.p.pictureKeeper().bytes)
	require.Len(t, filesIn(t, s.dir), 4)

	// The last messages go, and with one of them a link that isn't the last.
	s.shown.standing = []string{"https://blog.example.com/dogs", "https://blog.example.com/cats/2"}
	s.shown.deleted = []string{"https://blog.example.com/cats", "![](" + both + ")"}
	require.Equal(t, 1, s.drop().Pictures)
	require.Equal(t, []string{page, card, never}, s.kept(both, one, page, card, never))

	s.shown.standing = nil
	s.shown.deleted = append(s.shown.deleted, "https://blog.example.com/dogs")
	s.drop()
	require.Equal(t, []string{card, never}, s.kept(both, one, page, card, never))
}

// A copy that nothing is known to show may be in a message that is being
// written.
func TestACopyThatNothingShowsStaysForADay(t *testing.T) {
	s := newShownScene(t)
	const picture = "https://a.example.com/a.gif"
	s.keep(picture)
	s.clock.advance(23 * time.Hour)
	require.Zero(t, s.drop())
	require.Equal(t, http.StatusOK, s.askAs(sceneLinked, picture, nil).Code, "somebody else looks at it")
	s.clock.advance(23 * time.Hour)
	require.Zero(t, s.drop())
	s.clock.advance(time.Hour)
	require.Equal(t, 1, s.drop().Pictures)
	require.Empty(t, filesIn(t, s.dir))
	require.Zero(t, s.p.pictureKeeper().entries)
	require.Zero(t, s.p.pictureKeeper().bytes)
	s.keep(picture)
}

func TestWhatIsNoMessageShowsPicturesToo(t *testing.T) {
	s := newShownScene(t)
	const header, late, still = "https://a.example.com/header.gif", "https://a.example.com/late.gif", "https://i.ytimg.com/vi/dQw4w9WgXcQ/hqdefault.jpg"
	s.keep(header, late, still)
	s.clock.advance(48 * time.Hour)
	s.shown.other = []string{"Welcome ![](" + header + ")", "https://youtu.be/dQw4w9WgXcQ"}
	s.shown.deleted = []string{late}
	s.shown.late = []string{late}
	require.Zero(t, s.drop())
}

// What could not be read may be what still shows a picture.
func TestNothingGoesWhenNotEverythingCouldBeRead(t *testing.T) {
	for _, what := range []string{"previews", "messages", "others", "written"} {
		s := newShownScene(t)
		s.api.On("LogWarn", "Could not look whether messages still show the kept pictures from other sites; none is removed until that works", "error", "no connection").Return().Once()
		s.keep(somePic)
		s.shown.deleted = []string{somePic}
		s.shown.failing = what
		dropped, err := s.p.dropUnusedPictures(context.Background())
		require.ErrorContains(t, err, "no connection", what)
		require.Zero(t, dropped, what)
		require.Len(t, filesIn(t, s.dir), 1, what)

		// Nor when the plugin stops meanwhile, which is no trouble.
		s.shown.failing = ""
		ctx, cancel := context.WithCancel(context.Background())
		s.shown.during = cancel
		_, err = s.p.dropUnusedPictures(ctx)
		require.ErrorIs(t, err, context.Canceled, what)
		require.Len(t, filesIn(t, s.dir), 1, what)
	}
}

func TestACopyThatChangedMeanwhileStays(t *testing.T) {
	for name, during := range map[string]func(s *shownScene){
		"looked at": func(s *shownScene) {
			s.clock.advance(time.Minute)
			require.Equal(s.t, http.StatusOK, s.askAs(sceneLinked, somePic, nil).Code)
		},
		"another one": func(s *shownScene) {
			require.NoError(s.t, os.RemoveAll(s.dir))
			s.clock.advance(2 * time.Minute)
			s.ask(somePic, nil)
			require.Equal(s.t, http.StatusOK, s.ask(somePic, nil).Code)
		},
		"other settings": func(s *shownScene) { s.change(func(cfg *configuration) { cfg.KeepPicturesGB = 2 }) },
	} {
		s := newShownScene(t)
		s.api.On("LogWarn", mock.Anything, mock.Anything, mock.Anything).Return().Maybe()
		s.keep(somePic)
		s.shown.deleted = []string{somePic}
		s.shown.during = func() { during(s) }
		require.Zero(t, s.drop(), name)
		require.Len(t, filesIn(t, s.dir), 1, name)
		s.shown.during = nil
		require.Equal(t, 1, s.drop().Pictures, name)
	}
}

func TestTheMessagesAreGoneThroughOnceADay(t *testing.T) {
	s := newShownScene(t)
	s.keep(somePic)
	s.shown.standing = []string{somePic}

	passes := func(hours int) int {
		before := s.shown.reads
		for range hours {
			s.clock.advance(time.Hour)
			s.tidy()
		}

		return (s.shown.reads - before) / 4
	}
	require.Equal(t, 1, passes(1), "an hour after the start")
	require.Equal(t, 0, passes(24))
	require.Equal(t, 1, passes(1))

	// The night's cleanups come before that, where there are any.
	for range 3 {
		require.Equal(t, 0, passes(24))
		s.drop()
	}
	require.Equal(t, 1, passes(25))
}

func TestNothingIsReadForNoCopies(t *testing.T) {
	s := newShownScene(t)
	require.Zero(t, s.drop(), "none are kept yet")

	s.keep(somePic)
	s.shown.deleted = []string{somePic}
	s.p.API.GetConfig().SqlSettings.DriverName = model.NewPointer("mysql")
	require.Zero(t, s.drop())
	s.p.API.GetConfig().SqlSettings.DriverName = model.NewPointer(model.DatabaseDriverPostgres)

	s.change(func(cfg *configuration) { cfg.KeepPictures = false })
	require.Zero(t, s.drop())
	require.Zero(t, s.shown.reads)

	s.p.stopKeptPictures()
	require.Zero(t, s.drop())
	require.Zero(t, s.shown.reads)
}

func TestOnePassWaitsForAnother(t *testing.T) {
	s := newShownScene(t)
	s.keep(somePic)
	k := s.p.pictureKeeper()
	k.looking <- struct{}{}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := s.p.dropUnusedPictures(ctx)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Zero(t, s.shown.reads)
	<-k.looking
	s.shown.deleted = []string{somePic}
	require.Equal(t, 1, s.drop().Pictures)
}

// The night's cleanups are followed by this, and the report comes after it.
func TestTheNightEndsWithThePictures(t *testing.T) {
	s := newPurgeScene(t)
	dir := t.TempDir()
	address, err := picfetch.ParseAddress(somePic)
	require.NoError(t, err)
	header, err := encodeKeptHeader(keptPictureHeader{
		Key: address.Key(), Uses: []string{address.Uses()[0].String()}, Site: address.Host(), Type: "image/gif",
		At: purgeStart.UnixMilli(), Until: purgeStart.AddDate(0, 0, 30).UnixMilli(), Bytes: int64(len(keptGIF)), Sum: strings.Repeat("ab", 32),
	})
	require.NoError(t, err)
	file := filepath.Join(dir, keptPictureName(address.Key()))
	require.NoError(t, os.WriteFile(file, append(header, keptGIF...), 0o600))

	shown := &shownFake{deleted: []string{somePic}, failing: "messages"}
	k := s.p.pictureKeeper()
	k.started, k.client, k.path, k.now = true, &outsideClient{}, dir, s.now
	k.shown = func(*Plugin) (shownTexts, error) { return shown, nil }
	s.p.API.GetConfig().SqlSettings.DriverName = model.NewPointer(model.DatabaseDriverPostgres)

	s.look(night(2))
	require.Len(t, s.sent, 1)
	require.Equal(t, "The message cleanup had problems", s.sent[0].Title)
	require.FileExists(t, file)

	shown.failing = ""
	s.look(night(3))
	require.Len(t, s.sent, 2)
	require.Equal(t, "Message cleanup: 1 item removed", s.sent[1].Title)
	require.Contains(t, s.sent[1].Message, "- **Kept pictures from other sites removed:** 1, 4.1 kB freed")
	require.NoFileExists(t, file)

	// One that is broken off is reported by the plugin's next start.
	require.NoError(t, os.WriteFile(file, append(header, keptGIF...), 0o600))
	ctx, cancel := context.WithCancel(context.Background())
	shown.during = cancel
	s.at(night(4))
	s.p.purgeTick(ctx)
	require.Len(t, s.sent, 2)
	shown.during = nil
	s.look(night(4).Add(10 * time.Minute))
	require.Len(t, s.sent, 3)
	require.NoFileExists(t, file)
}

func TestTheReportSaysWhatWentWithTheMessages(t *testing.T) {
	quiet := cleanupNotice([]purgeRecord{{purgeEnd: purgeEnd{Finished: true}}}, nil, keptPicturesDropped{Pictures: 2, Bytes: 3_000_000}, nil)
	require.Equal(t, "Message cleanup: 2 items removed", quiet.Title)
	require.True(t, strings.HasSuffix(quiet.Message, "\n- **Kept pictures from other sites removed:** 2, 3.0 MB freed"), quiet.Message)

	failed := cleanupNotice([]purgeRecord{{purgeEnd: purgeEnd{Finished: true}}}, nil, keptPicturesDropped{}, errors.New("secret"))
	require.Equal(t, "The message cleanup had problems", failed.Title)
	require.Equal(t, 4, failed.Priority)
	require.True(t, strings.HasSuffix(failed.Message, "\n\nCould not look whether messages still show the kept pictures from other sites, so none was removed. The server log says why."), failed.Message)
}
