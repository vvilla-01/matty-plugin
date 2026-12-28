package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/vvilla-01/matty-plugin/server/gifwebp"
	"github.com/vvilla-01/matty-plugin/server/picfetch"
)

// aLargeGIF is one that is worth the work, told apart by name.
func aLargeGIF(name string) string {
	return "GIF89a" + name + strings.Repeat(".", minGIFMadeSmaller)
}

const madeWebP = "RIFF\x20\x00\x00\x00WEBPVP8X what was made of it"

// shrinkScene is a keeperScene with large GIFs made smaller, by a stand-in for
// gifwebp.
type shrinkScene struct {
	*keeperScene

	lock  sync.Mutex
	given []string
	make  func(ctx context.Context, gif string) (gifwebp.Made, error)
}

func newShrinkScene(t *testing.T) *shrinkScene {
	t.Helper()

	s := &shrinkScene{keeperScene: newKeeperScene(t)}
	s.make = func(context.Context, string) (gifwebp.Made, error) {
		return gifwebp.Made{WebP: []byte(madeWebP), Took: time.Second}, nil
	}
	s.p.pictureKeeper().smaller.make = func(ctx context.Context, gif io.Reader) (gifwebp.Made, error) {
		data, err := io.ReadAll(gif)
		require.NoError(t, err)

		s.lock.Lock()
		s.given = append(s.given, string(data))
		do := s.make
		s.lock.Unlock()

		return do(ctx, string(data))
	}
	s.change(func(cfg *configuration) { cfg.KeepPicturesSmaller = true })

	return s
}

func (s *shrinkScene) worked() int {
	s.lock.Lock()
	defer s.lock.Unlock()

	return len(s.given)
}

func TestALargeGIFIsMadeSmallerBehindTheAnswer(t *testing.T) {
	s := newShrinkScene(t)
	gif := aLargeGIF("one")
	s.web.set(somePic, outsideAnswer{body: gif, picture: picfetch.Picture{ETag: `"theirs"`}})

	first := s.ask(somePic, nil)
	require.Equal(t, http.StatusOK, first.Code)
	require.Equal(t, "image/gif", first.Header().Get("Content-Type"))
	require.Equal(t, gif, first.Body.String(), "nobody waits for it")
	s.settle()
	require.Equal(t, []string{gif}, s.given)

	then := s.askAs(sceneLetIn, somePic, nil)
	require.Equal(t, http.StatusOK, then.Code)
	require.Equal(t, "image/webp", then.Header().Get("Content-Type"))
	require.Equal(t, "copy", then.Header().Get("X-Matty-Picture"))
	require.Equal(t, madeWebP, then.Body.String())
	require.NotEqual(t, first.Header().Get("ETag"), then.Header().Get("ETag"))

	// Either is what whoever has it goes on using.
	for _, has := range []string{first.Header().Get("ETag"), then.Header().Get("ETag")} {
		again := s.ask(somePic, map[string]string{"If-None-Match": has})
		require.Equal(t, http.StatusNotModified, again.Code)
		require.Equal(t, has, again.Header().Get("ETag"))
		require.Zero(t, again.Body.Len())
	}

	s.settle()
	require.Equal(t, 1, s.worked(), "once")
	require.Equal(t, 1, s.web.count())
	k := s.p.pictureKeeper()
	require.Equal(t, 1, k.entries)
	require.EqualValues(t, keptPictureHead+len(madeWebP), k.bytes)

	// Its site is asked about what it sent, and says that this still stands.
	s.clock.advance(8 * 24 * time.Hour)
	require.Equal(t, madeWebP, s.ask(somePic, nil).Body.String())
	s.settle()
	require.Equal(t, 2, s.web.count())
	require.Equal(t, `"theirs"`, s.web.asking[1].ETag)
	require.Equal(t, "image/webp", s.ask(somePic, nil).Header().Get("Content-Type"))
	s.settle()
	require.Equal(t, 1, s.worked())
	require.Equal(t, 2, s.web.count(), "believed again")
}

func TestASiteThatSendsTheWholeGIFAgain(t *testing.T) {
	s := newShrinkScene(t)
	gif := aLargeGIF("one")
	s.web.set(somePic, outsideAnswer{body: gif})
	require.Equal(t, http.StatusOK, s.ask(somePic, nil).Code)
	s.settle()

	// The same one: what was made of it stays.
	s.clock.advance(8 * 24 * time.Hour)
	require.Equal(t, madeWebP, s.ask(somePic, nil).Body.String())
	s.settle()
	require.Equal(t, 2, s.web.count())
	require.Equal(t, madeWebP, s.ask(somePic, nil).Body.String())
	s.settle()
	require.Equal(t, 1, s.worked())
	require.Equal(t, 2, s.web.count())

	// Another: that one now, and it is made smaller in its turn.
	other := aLargeGIF("two")
	s.web.set(somePic, outsideAnswer{body: other})
	s.clock.advance(8 * 24 * time.Hour)
	s.p.pictureKeeper().misses.clear() // It goes by the real clock.
	require.Equal(t, madeWebP, s.ask(somePic, nil).Body.String())
	s.settle()
	require.Equal(t, []string{gif, other}, s.given)
	require.Equal(t, madeWebP, s.ask(somePic, nil).Body.String())
}

func TestWhatIsLeftAsItIs(t *testing.T) {
	s := newShrinkScene(t)
	for name, body := range map[string]string{
		"small": keptGIF, "png": keptPNG + strings.Repeat(".", minGIFMadeSmaller), "webp": madeWebP + strings.Repeat(".", minGIFMadeSmaller),
	} {
		address := "https://media.example.com/" + name
		s.web.set(address, outsideAnswer{body: body})
		require.Equal(t, body, s.ask(address, nil).Body.String())
		s.settle()
		require.Equal(t, body, s.ask(address, nil).Body.String())
	}
	require.Zero(t, s.worked())
}

func TestAGIFNothingComesOfStaysAndIsLeftInPeace(t *testing.T) {
	for _, err := range []error{gifwebp.ErrBroken, gifwebp.ErrStill, gifwebp.ErrTooMuch, gifwebp.ErrNoSmaller, gifwebp.ErrFailed, gifwebp.ErrNotNow} {
		t.Run(err.Error(), func(t *testing.T) {
			s := newShrinkScene(t)
			s.api.On("LogWarn", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return().Maybe()
			s.make = func(context.Context, string) (gifwebp.Made, error) { return gifwebp.Made{Took: time.Second}, err }
			gif := aLargeGIF("one")
			s.web.set(somePic, outsideAnswer{body: gif})

			for range 3 {
				require.Equal(t, gif, s.ask(somePic, nil).Body.String())
				s.settle()
				s.p.sweepSmaller()
				s.settle()
			}
			require.Equal(t, 1, s.worked())

			// The next one has its turn all the same.
			s.web.set(somePic+"2", outsideAnswer{body: aLargeGIF("two")})
			s.ask(somePic+"2", nil)
			s.settle()
			require.Equal(t, 2, s.worked())
		})
	}
}

func TestNothingMoreIsReadWhereItIsNotConfined(t *testing.T) {
	for _, err := range []error{gifwebp.ErrNoLock, gifwebp.ErrStopped} {
		t.Run(err.Error(), func(t *testing.T) {
			s := newShrinkScene(t)
			s.make = func(context.Context, string) (gifwebp.Made, error) {
				return gifwebp.Made{}, fmt.Errorf("%w (step 5)", err)
			}
			for _, name := range []string{"one", "two", "three"} {
				address := "https://media.example.com/" + name
				s.web.set(address, outsideAnswer{body: aLargeGIF(name)})
				require.Equal(t, aLargeGIF(name), s.ask(address, nil).Body.String())
				s.settle()
				s.p.sweepSmaller()
				s.settle()
			}
			require.Equal(t, 1, s.worked())

			// Until somebody has seen to it.
			s.change(func(cfg *configuration) { cfg.KeepPicturesSmaller = false })
			s.change(func(cfg *configuration) { cfg.KeepPicturesSmaller = true })
			require.Equal(t, 2, s.worked())
			told := 0
			for _, call := range s.api.Calls {
				if call.Method == "LogWarn" {
					told++
				}
			}
			require.Equal(t, 2, told)
			if errors.Is(err, gifwebp.ErrStopped) {
				require.NotEqual(t, s.given[0], s.given[1], "that one isn't read again")
			}
		})
	}
}

// Everybody sees whether a copy is a GIF or a WebP. That must not be a way to see
// that somebody else has just looked at it.
func TestLookingAtACopyChangesNothingAboutIt(t *testing.T) {
	s := newShrinkScene(t)
	s.change(func(cfg *configuration) { cfg.KeepPicturesSmaller = false })
	gif := aLargeGIF("one")
	s.web.set(somePic, outsideAnswer{body: gif})
	s.ask(somePic, nil)
	s.settle()

	cfg := s.p.getConfiguration().Clone()
	cfg.KeepPicturesSmaller = true
	s.p.pictureKeeper().smaller.spent.spend("", 10*smallerSecondsAnHour, s.clock.now())
	s.p.setConfiguration(cfg)
	s.p.keptPicturesConfigured(cfg)
	s.settle()
	require.Zero(t, s.worked(), "there is no time left for the sweep")

	s.clock.advance(24 * time.Hour)
	for _, person := range sceneCallers {
		require.Equal(t, gif, s.askAs(person, somePic, nil).Body.String())
		s.settle()
	}
	require.Zero(t, s.worked())

	// The clock does.
	s.tidy()
	s.settle()
	require.Equal(t, 1, s.worked())
	require.Equal(t, madeWebP, s.ask(somePic, nil).Body.String())
}

func TestCopiesFromBeforeAreMadeSmaller(t *testing.T) {
	s := newShrinkScene(t)
	s.change(func(cfg *configuration) { cfg.KeepPicturesSmaller = false })
	for i := range 5 {
		address := fmt.Sprint("https://media.example.com/", i)
		s.web.set(address, outsideAnswer{body: aLargeGIF(fmt.Sprint(i))})
		s.ask(address, nil)
	}
	s.web.set(somePic, outsideAnswer{body: keptGIF})
	s.ask(somePic, nil)
	s.settle()
	require.Zero(t, s.worked())

	s.change(func(cfg *configuration) { cfg.KeepPicturesSmaller = true })
	require.Equal(t, 5, s.worked())
	for i := range 5 {
		require.Equal(t, madeWebP, s.ask(fmt.Sprint("https://media.example.com/", i), nil).Body.String())
	}
	require.Equal(t, keptGIF, s.ask(somePic, nil).Body.String())
}

// Nor does a copy past its time, whose site is asked again only when somebody
// looks at it.
func TestACopyPastItsTimeHasItsTurnByTheClock(t *testing.T) {
	for what, etag := range map[string]string{"the site knows it": `"theirs"`, "the site sends it again": ""} {
		t.Run(what, func(t *testing.T) {
			s := newShrinkScene(t)
			s.change(func(cfg *configuration) { cfg.KeepPicturesSmaller = false })
			looked, left := "https://media.example.com/looked", "https://media.example.com/left"
			for _, address := range []string{looked, left} {
				s.web.set(address, outsideAnswer{body: aLargeGIF(address), picture: picfetch.Picture{ETag: etag}})
				s.ask(address, nil)
				s.settle()
			}
			s.clock.advance(8 * 24 * time.Hour)

			s.p.pictureKeeper().smaller.spent.spend("", 10*smallerSecondsAnHour, s.clock.now())
			s.change(func(cfg *configuration) { cfg.KeepPicturesSmaller = true })
			s.p.pictureKeeper().smaller.spent = newRateLimiter(smallerSecondsAnHour/2, time.Hour)
			s.ask(looked, nil)
			s.settle()
			require.Equal(t, 3, s.web.count())
			require.Zero(t, s.worked(), "not because somebody looked")

			s.tidy()
			s.settle()
			require.ElementsMatch(t, []string{aLargeGIF(looked), aLargeGIF(left)}, s.given)
			for _, address := range []string{looked, left} {
				require.Equal(t, madeWebP, s.ask(address, nil).Body.String())
				s.settle()
				require.Equal(t, madeWebP, s.ask(address, nil).Body.String())
			}
			require.Equal(t, 2, s.worked())
			require.Equal(t, 4, s.web.count())
		})
	}
}

func TestSwitchedOffNoneComesBackByWayOfItsSite(t *testing.T) {
	s := newShrinkScene(t)
	s.web.set(somePic, outsideAnswer{body: aLargeGIF("one"), picture: picfetch.Picture{ETag: `"theirs"`}})
	s.ask(somePic, nil)
	s.settle()
	k := s.p.pictureKeeper()
	address, err := picfetch.ParseAddress(somePic)
	require.NoError(t, err)
	file, held := openKeptPicture(s.dir, address.Key())
	require.NoError(t, file.Close())
	require.NotNil(t, held.Was)

	k.writes.Lock() // So that the tidy hasn't come by yet.
	cfg := s.p.getConfiguration().Clone()
	cfg.KeepPicturesSmaller = false
	s.p.setConfiguration(cfg)
	s.p.keptPicturesConfigured(cfg)
	client, dir := s.p.keptPicturesInUse()
	came := make(chan error)
	go func() { came <- s.p.fetchKeptPicture(client, dir, address, sceneLetIn, held) }()
	require.Eventually(t, func() bool { return s.web.count() == 2 }, 5*time.Second, time.Millisecond)
	k.writes.Unlock()
	require.ErrorIs(t, <-came, errKeepingBusy)
	s.settle()
	file, _ = openKeptPicture(s.dir, address.Key())
	require.Nil(t, file)
}

func TestSwitchedOffWhatWasMadeGoes(t *testing.T) {
	s := newShrinkScene(t)
	gif := aLargeGIF("one")
	s.web.set(somePic, outsideAnswer{body: gif})
	s.web.set("https://media.example.com/b.png", outsideAnswer{body: keptPNG})
	s.ask(somePic, nil)
	s.ask("https://media.example.com/b.png", nil)
	s.settle()
	require.Equal(t, madeWebP, s.ask(somePic, nil).Body.String())

	s.change(func(cfg *configuration) { cfg.KeepPicturesSmaller = false })
	require.Equal(t, gif, s.ask(somePic, nil).Body.String(), "fetched anew")
	require.Equal(t, keptPNG, s.ask("https://media.example.com/b.png", nil).Body.String())
	s.settle()
	require.Equal(t, 3, s.web.count(), "the rest stays")
	require.Equal(t, gif, s.ask(somePic, nil).Body.String())
	require.Equal(t, 1, s.worked())
}

func TestACopyThatChangesMeanwhileIsNotWrittenOver(t *testing.T) {
	for why, change := range map[string]func(s *shrinkScene){
		"gone at its site": func(s *shrinkScene) {
			address, _ := picfetch.ParseAddress(somePic)
			s.p.pictureKeeper().missed(s.dir, address.Key(), picfetch.ErrGone, true)
		},
		"switched off": func(s *shrinkScene) {
			cfg := s.p.getConfiguration().Clone()
			cfg.KeepPicturesSmaller = false
			s.p.setConfiguration(cfg)
			s.p.keptPicturesConfigured(cfg)
		},
	} {
		t.Run(why, func(t *testing.T) {
			s := newShrinkScene(t)
			begun, on := make(chan struct{}), make(chan struct{})
			s.make = func(context.Context, string) (gifwebp.Made, error) {
				close(begun)
				<-on
				return gifwebp.Made{WebP: []byte(madeWebP)}, nil
			}
			s.web.set(somePic, outsideAnswer{body: aLargeGIF("one")})
			require.Equal(t, http.StatusOK, s.ask(somePic, nil).Code)
			<-begun
			change(s)
			close(on)
			s.settle()

			s.web.set(somePic, outsideAnswer{err: picfetch.ErrGone})
			require.NotEqual(t, madeWebP, s.ask(somePic, nil).Body.String())
			entries, err := os.ReadDir(s.dir)
			require.NoError(t, err)
			for _, entry := range entries {
				require.False(t, strings.HasPrefix(entry.Name(), clipTempPrefix), "nothing is left behind")
			}
		})
	}
}

func TestTheWorkIsBoundedByTimeAndNumber(t *testing.T) {
	s := newShrinkScene(t)
	s.make = func(context.Context, string) (gifwebp.Made, error) {
		return gifwebp.Made{Took: 60 * time.Second}, gifwebp.ErrNoSmaller
	}
	look := func(person, name string) {
		address := "https://media.example.com/" + name
		s.web.set(address, outsideAnswer{body: aLargeGIF(name)})
		require.Equal(t, http.StatusOK, s.askAs(person, address, nil).Code)
		s.settle()
	}

	for i := range 8 {
		look(sceneLetIn, fmt.Sprint("a", i))
	}
	const person = (smallerSecondsAnHourPerson/2 + 59) / 60
	require.Equal(t, person, s.worked(), "one person's share")

	for _, person := range []string{sceneLocked, "somebody", "else", "and", "another"} {
		for i := range 8 {
			look(person, fmt.Sprint(person, i))
		}
	}
	const all = (smallerSecondsAnHour/2 + 59) / 60
	require.Equal(t, all, s.worked(), "everybody's")

	s.clock.advance(time.Hour)
	look(sceneLetIn, "later")
	require.Equal(t, all+1, s.worked())
}

func TestNoHourTakesMoreThanItsShare(t *testing.T) {
	for _, one := range []struct {
		most   int
		person func(i int) string
	}{
		{smallerSecondsAnHour, func(i int) string { return fmt.Sprint(i) }},
		{smallerSecondsAnHourPerson, func(int) string { return "one" }},
	} {
		s, now := newPictureShrinker(), time.Now()
		for hour := range 3 {
			took := 0
			for i := range 3600 {
				if now = now.Add(time.Second); s.hasShare(one.person(i), now) {
					took++
					s.spent.spend("", 1, now)
					s.each.spend(one.person(i), 1, now)
				}
			}
			require.LessOrEqual(t, took, one.most, "hour %d", hour)
			require.GreaterOrEqual(t, took, one.most/2-1, "hour %d", hour)
		}
	}
}

// All of somebody's GIFs are in the queue before the first has cost anything.
func TestAShareHoldsForWhatIsAlreadyInTheQueue(t *testing.T) {
	s := newShrinkScene(t)
	begun, on := make(chan struct{}, 100), make(chan struct{})
	s.make = func(context.Context, string) (gifwebp.Made, error) {
		begun <- struct{}{}
		<-on
		return gifwebp.Made{Took: 60 * time.Second}, gifwebp.ErrNoSmaller
	}
	look := func(person string, n int) {
		for i := range n {
			address := fmt.Sprint("https://media.example.com/", person, i)
			s.web.set(address, outsideAnswer{body: aLargeGIF(fmt.Sprint(person, i))})
			require.Equal(t, http.StatusOK, s.askAs(person, address, nil).Code)
		}
	}
	look(sceneLetIn, 12)
	<-begun
	look(sceneLocked, 1)
	close(on)
	s.settle()
	require.Equal(t, (smallerSecondsAnHourPerson/2+59)/60+1, s.worked(), "and the other person's one")
}

func TestTheQueueIsBounded(t *testing.T) {
	s := newPictureShrinker()
	now := time.Now()
	wanted := func(person string, i int) smallerWanted {
		return smallerWanted{person: person, header: keptPictureHeader{Key: person, Sum: fmt.Sprint(i)}}
	}

	require.True(t, s.want(wanted("0", 0), now), "the first starts the work")
	require.False(t, s.want(wanted("0", 0), now))
	for i := range 2 * smallerQueuePerson {
		require.False(t, s.want(wanted("0", i), now), "and no other")
	}
	require.Len(t, s.waiting, smallerQueuePerson)
	for person := range 10 {
		for i := range smallerQueuePerson {
			s.want(wanted(fmt.Sprint(person), i), now)
		}
	}
	require.Len(t, s.waiting, smallerQueue)

	for {
		next, some := s.next()
		if !some {
			break
		}
		s.done(next)
	}
	require.Empty(t, s.known)
	require.Empty(t, s.people)
	require.True(t, s.want(wanted("0", 0), now), "and once more")
	s.configured()
	require.Empty(t, s.known)
	require.Empty(t, s.people)
}

func TestTheLogSaysWhatCameOfIt(t *testing.T) {
	s := newShrinkScene(t)
	s.web.set(somePic, outsideAnswer{body: aLargeGIF("one")})
	s.ask(somePic, nil)
	s.settle()
	s.make = func(context.Context, string) (gifwebp.Made, error) {
		return gifwebp.Made{Took: time.Minute}, gifwebp.ErrTooMuch
	}
	s.web.set(somePic+"2", outsideAnswer{body: aLargeGIF("two")})
	s.ask(somePic+"2", nil)
	s.settle()

	// No memory for it now says nothing about the GIF.
	s.make = func(context.Context, string) (gifwebp.Made, error) { return gifwebp.Made{}, gifwebp.ErrNotNow }
	s.web.set(somePic+"3", outsideAnswer{body: aLargeGIF("three")})
	s.ask(somePic+"3", nil)
	s.settle()

	told := func() (said []mock.Arguments) {
		for _, call := range s.api.Calls {
			if call.Method == "LogInfo" && call.Arguments.String(0) == "Kept GIFs were made smaller" {
				said = append(said, call.Arguments[1:])
			}
		}
		return said
	}
	s.tidy()
	s.tidy()
	require.Equal(t, []mock.Arguments{{
		"gifs", 1, "left_as_they_were", 1,
		"kilobytes_before", int64(minGIFMadeSmaller >> 10), "kilobytes_after", int64(0), "processor_seconds", 61,
	}}, told())
}

func TestAHeaderSaysWhatWasThere(t *testing.T) {
	header := keptPictureHeader{
		Key: strings.Repeat("ab", 32), Site: "example.com", Type: "image/webp", At: 1000, Until: 2000, Bytes: 10,
		Sum: strings.Repeat("cd", 32), Was: &keptPictureWas{Bytes: 20, Sum: strings.Repeat("ef", 32)},
	}
	block, err := encodeKeptHeader(header)
	require.NoError(t, err)
	read, err := decodeKeptHeader(block, keptPictureName(header.Key), keptPictureHead+10)
	require.NoError(t, err)
	require.Equal(t, header, *read)

	header.Was.Sum = "x"
	block, err = encodeKeptHeader(header)
	require.NoError(t, err)
	_, err = decodeKeptHeader(block, keptPictureName(header.Key), keptPictureHead+10)
	require.True(t, errors.Is(err, errKeptPictureTorn))
}
