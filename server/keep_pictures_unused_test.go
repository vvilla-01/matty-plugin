package main

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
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
	other    []string
	late     []string

	// failing is the read that fails, with why, and during what happens while the
	// messages are read.
	failing string
	why     error
	during  func()
	reads   int
}

func (f *shownFake) read(ctx context.Context, what string) error {
	f.reads++
	if what == "messages" && f.during != nil {
		f.during()
	}
	if f.failing == what {
		return cmp.Or(f.why, errors.New("no connection"))
	}

	return ctx.Err()
}

func (f *shownFake) previews(ctx context.Context, each func(page, pictures string)) error {
	for _, link := range f.links {
		each(link[0], `[{"url": "`+link[1]+`"}]`)
	}

	return f.read(ctx, "previews")
}

func (f *shownFake) messages(ctx context.Context, each func(text string)) error {
	for _, text := range f.standing {
		each(text)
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
	const both, one, page, card, two = "https://a.example.com/both.gif", "https://a.example.com/one.gif", "https://a.example.com/page.gif", "https://a.example.com/card.gif", "https://a.example.com/two.gif"
	all := []string{both, one, page, card, two}
	s.keep(all...)
	s.clock.advance(7 * time.Hour)

	s.shown.links = [][2]string{{"https://blog.example.com/cats", page}, {"https://blog.example.com/dogs", page}, {"https://blog.example.com/dogs", two}}
	s.shown.standing = []string{"![](" + both + ")", "see https://blog.example.com/cats", `{"attachments": [{"image_url": "` + card + `"}]}`, two}
	require.Equal(t, keptPicturesDropped{Pictures: 1, Bytes: int64(keptPictureHead + len(keptGIF))}, s.drop())
	require.Equal(t, 4, s.p.pictureKeeper().entries)
	require.Equal(t, 4*int64(keptPictureHead+len(keptGIF)), s.p.pictureKeeper().bytes)
	require.Len(t, filesIn(t, s.dir), 4)

	// The last messages go, and with one of them a link that isn't the last.
	s.shown.standing = []string{"https://blog.example.com/dogs", "https://blog.example.com/cats/2"}
	require.Equal(t, 2, s.drop().Pictures)
	require.Equal(t, []string{page, two}, s.kept(all...))

	s.shown.standing = nil
	s.clock.advance(7 * time.Hour)
	require.Equal(t, 2, s.drop().Pictures)
	require.Empty(t, filesIn(t, s.dir))
	require.Zero(t, s.p.pictureKeeper().entries)
	require.Zero(t, s.p.pictureKeeper().bytes)
}

// A copy that nothing is known to show may be in a message that is being
// written.
func TestACopyThatNothingShowsStaysForAWhile(t *testing.T) {
	s := newShownScene(t)
	s.keep(somePic)
	s.clock.advance(5 * time.Hour)
	require.Zero(t, s.drop())
	require.Equal(t, http.StatusOK, s.askAs(sceneLinked, somePic, nil).Code, "somebody else looks at it")
	s.clock.advance(5 * time.Hour)
	require.Zero(t, s.drop())
	s.clock.advance(time.Hour)
	require.Equal(t, 1, s.drop().Pictures)
	require.Empty(t, filesIn(t, s.dir))
	s.keep(somePic)
}

func TestWhatIsNoMessageShowsPicturesToo(t *testing.T) {
	s := newShownScene(t)
	const header, late, still, banner = "https://a.example.com/header.gif", "https://a.example.com/late.gif", "https://i.ytimg.com/vi/dQw4w9WgXcQ/hqdefault.jpg", "https://a.example.com/banner.gif"
	s.keep(header, late, still, banner)
	s.clock.advance(48 * time.Hour)
	s.shown.other = []string{"Welcome ![](" + header + ")", "https://youtu.be/dQw4w9WgXcQ"}
	s.shown.late = []string{late}
	s.p.API.GetConfig().AnnouncementSettings.BannerText = model.NewPointer("New ![](" + banner + ")")
	require.Zero(t, s.drop())
}

// What could not be read may be what still shows a picture.
func TestNothingGoesWhenNotEverythingCouldBeRead(t *testing.T) {
	for _, what := range []string{"previews", "messages", "others", "written"} {
		s := newShownScene(t)
		warned := s.api.On("LogWarn", "Could not look whether messages still show the kept pictures from other sites; none is removed until that works", "error", "no connection").Return()
		s.keep(somePic)
		s.clock.advance(7 * time.Hour)
		s.shown.failing = what
		dropped, err := s.p.dropUnusedPictures(context.Background())
		require.ErrorContains(t, err, "no connection", what)
		require.Zero(t, dropped, what)
		require.Len(t, filesIn(t, s.dir), 1, what)
		warned.Unset()

		// Nor when the plugin stops meanwhile, which is no trouble, whichever
		// notices first.
		for _, why := range []error{errLentOver, context.Canceled} {
			s.shown.why = why
			_, err = s.p.dropUnusedPictures(context.Background())
			require.ErrorIs(t, err, why, what)
		}
		s.shown.failing = ""
		ctx, cancel := context.WithCancel(context.Background())
		s.shown.during = cancel
		_, err = s.p.dropUnusedPictures(ctx)
		require.ErrorIs(t, err, context.Canceled, what)
		require.Len(t, filesIn(t, s.dir), 1, what)

		s.shown.during = nil
		require.Equal(t, 1, s.drop().Pictures, "and the next one makes up for it")
	}
}

func TestACopyThatChangedMeanwhileStays(t *testing.T) {
	for name, during := range map[string]func(s *shownScene){
		"looked at": func(s *shownScene) {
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
		s.clock.advance(7 * time.Hour)
		s.shown.during = func() { during(s) }
		require.Zero(t, s.drop(), name)
		require.Len(t, filesIn(t, s.dir), 1, name)
		s.shown.during = nil
		s.clock.advance(7 * time.Hour)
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

	// And a restart, on this server or another, begins no other.
	s.p.stopKeptPictures()
	s.start(s.p)
	require.Equal(t, 0, passes(24))
	require.Equal(t, 1, passes(1))

	// A pass noted by a clock that was ahead holds nothing up.
	require.NoError(t, s.p.writeHistoryJSON(kvPicturesPass, picturesPass{Began: s.clock.now().AddDate(1, 0, 0).UnixMilli()}))
	require.Equal(t, 1, passes(1))
}

// A pass that brought the plugin down is not begun again at once.
func TestAPassThatNeverEndedWaitsForTheNextDay(t *testing.T) {
	s := newShownScene(t)
	s.api.On("LogWarn", "Could not look whether messages still show the kept pictures from other sites; none is removed until that works", "error", errPicturesPassCut.Error()).Return()
	s.keep(somePic)
	s.clock.advance(7 * time.Hour)
	s.shown.during = func() { panic("killed") }
	require.Panics(t, func() { s.drop() })
	s.shown.during = nil

	reads := s.shown.reads
	for range 20 {
		_, err := s.p.dropUnusedPictures(context.Background())
		require.ErrorIs(t, err, errPicturesPassCut)
		s.tidy()
		s.clock.advance(time.Hour)
	}
	require.Equal(t, reads, s.shown.reads)
	require.Equal(t, 1, s.drop().Pictures, "the next night")
}

// A database that never answers must not hold up the plugin's end.
func TestTheEndDoesNotWaitForTheMessages(t *testing.T) {
	s := newShownScene(t)
	s.keep(somePic)
	k := s.p.pictureKeeper()
	answer, reading := make(chan struct{}), make(chan struct{})
	s.shown.during = func() {
		close(reading)
		<-answer
	}
	ended := make(chan struct{})
	k.job = waitingJob(ended)
	go func() {
		defer close(ended)
		s.tidy()
	}()
	<-reading

	began := time.Now()
	s.p.stopKeptPictures()
	require.Less(t, time.Since(began), keptPicturesStopWait+5*time.Second)
	close(answer)
	<-ended
	require.Len(t, filesIn(t, s.dir), 1)
	last, err := s.p.lastPicturesPass()
	require.NoError(t, err)
	require.Equal(t, picturesPass{Ended: true}, last, "the next start makes up for it")
}

// waitingJob is a job whose Close waits for what runs, as the real one does.
type waitingJob chan struct{}

func (w waitingJob) Close() error {
	<-w

	return nil
}

func TestNothingIsReadForNoCopies(t *testing.T) {
	s := newShownScene(t)
	require.Zero(t, s.drop(), "none are kept yet")

	s.keep(somePic)
	s.clock.advance(7 * time.Hour)
	s.p.API.GetConfig().SqlSettings.DriverName = model.NewPointer("mysql")
	require.Zero(t, s.drop())
	s.p.API.GetConfig().SqlSettings.DriverName = model.NewPointer(model.DatabaseDriverPostgres)

	s.change(func(cfg *configuration) { cfg.KeepPictures = false })
	require.Zero(t, s.drop())
	s.tidy()
	require.Zero(t, s.shown.reads)

	s.p.stopKeptPictures()
	require.Zero(t, s.drop())
	require.Zero(t, s.shown.reads)
}

func TestOnePassWaitsForAnother(t *testing.T) {
	s := newShownScene(t)
	s.keep(somePic)
	s.clock.advance(7 * time.Hour)
	k := s.p.pictureKeeper()
	k.looking <- struct{}{}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := s.p.dropUnusedPictures(ctx)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Zero(t, s.shown.reads)
	<-k.looking
	require.Equal(t, 1, s.drop().Pictures)
}

// However many copies share a name, and however often a text or a preview has
// it, each is looked at once.
func TestManyCopiesOfOneNameCostNoMore(t *testing.T) {
	copies := newShownCopies()
	for i := range maxKeptPictures {
		address, err := picfetch.ParseAddress("https://a.example.com/" + strings.Repeat("-", 1+i%4000) + strings.Repeat("_", 1+i/4000))
		require.NoError(t, err)
		copies.add(&shownCopy{name: strconv.Itoa(i)}, address.Uses())
	}
	require.Len(t, copies.pictures, 1)

	start := time.Now()
	long := strings.Repeat("//a.example.com/,", shownPreview/len("//a.example.com/,"))
	for i := range 40 {
		copies.preview("https://b.example.com/"+strconv.Itoa(i), long)
	}
	for range 40 {
		copies.text(long)
	}
	require.Less(t, time.Since(start), time.Minute)
	require.Len(t, copies.pages, 40)
	copies.text("https://b.example.com/7")
	copies.settle()
	for _, one := range copies.all {
		require.True(t, one.shown())
	}
}

// What there is no room to note stays.
func TestThePagesThatAreNotedAreBounded(t *testing.T) {
	copies := newShownCopies()
	uses := func(raw string) []picfetch.Use {
		address, err := picfetch.ParseAddress(raw)
		require.NoError(t, err)

		return address.Uses()
	}
	var urls []string
	for i := range shownByPage + 2 {
		urls = append(urls, "https://a.example.com/"+strconv.Itoa(i)+".gif")
		copies.add(&shownCopy{name: strconv.Itoa(i)}, uses(urls[i]))
	}
	copies.preview("https://b.example.com/", strings.Join(urls, " "))
	copies.settle()
	for i, one := range copies.all {
		require.Equal(t, i >= shownByPage, one.shown(), i)
	}

	for i := range shownPages {
		copies.preview("https://c.example.com/"+strconv.Itoa(i), urls[0])
	}
	require.Len(t, copies.pages, shownPages)
	require.True(t, copies.all[0].shown())
	require.False(t, copies.all[1].shown())

	// Longer than any preview is.
	copies.preview("https://b.example.com/", urls[1]+strings.Repeat(" ", shownPreview))
	copies.text("https://c.example.com/")
	copies.settle()
	require.False(t, copies.all[1].shown())

	// And what was found is not looked for any more.
	for _, url := range urls {
		copies.text(url + " https://b.example.com/")
	}
	for i := range shownPages {
		copies.text("https://c.example.com/" + strconv.Itoa(i))
	}
	require.Empty(t, copies.wanted)
}

// The night's cleanups are followed by this, and the report comes after it.
func TestTheNightEndsWithThePictures(t *testing.T) {
	s := newPurgeScene(t)
	dir := t.TempDir()
	address, err := picfetch.ParseAddress(somePic)
	require.NoError(t, err)
	names := namesForTest(t, "secret")
	header, err := encodeKeptHeader(names, keptPictureHeader{
		Key: address.Key(), Uses: []string{address.Uses()[0].String()}, Site: address.Host(), Type: "image/gif",
		At: purgeStart.UnixMilli(), Until: purgeStart.AddDate(0, 0, 30).UnixMilli(), Bytes: int64(len(keptGIF)), Sum: strings.Repeat("ab", 32),
	})
	require.NoError(t, err)
	file := filepath.Join(dir, names.file(address.Key()))
	keep := func() {
		require.NoError(t, os.WriteFile(file, append(header, keptGIF...), 0o600))
		require.NoError(t, os.Chtimes(file, purgeStart, purgeStart))
	}
	keep()

	shown := &shownFake{failing: "messages"}
	k := s.p.pictureKeeper()
	k.started, k.client, k.path, k.names, k.now = true, &outsideClient{}, dir, names, s.now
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
	keep()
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
