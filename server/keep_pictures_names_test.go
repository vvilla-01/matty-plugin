package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/vvilla-01/matty-plugin/server/picclean"
	"github.com/vvilla-01/matty-plugin/server/picfetch"
)

func TestANameIsOf128BitsThatOnlyTheSecretGives(t *testing.T) {
	names, others := namesForTest(t, "one secret"), namesForTest(t, "another")
	key := keptKeyOf(t, somePic)

	require.Regexp(t, `^[0-9a-f]{32}\.pic$`, names.file(key))
	require.Regexp(t, mediaDiskNamePattern, names.file(key))
	require.Equal(t, names.file(key), namesForTest(t, "one secret").file(key), "the same whenever it is worked out")
	require.NotEqual(t, names.file(key), others.file(key))
	require.NotEqual(t, names.save(key, "image/gif"), others.save(key, "image/gif"))
	for kind, ending := range map[string]string{"image/gif": "gif", "image/png": "png", "image/jpeg": "jpg", "image/webp": "webp"} {
		saved := names.save(key, kind)
		require.Regexp(t, `^[0-9a-f]{32}\.`+ending+`$`, saved)
		require.NotEqual(t, names.file(key)[:32], saved[:32], "one doesn't lead to the other")
	}

	// Every bit of them turns for about half of the addresses.
	const many = 4000
	turned := [128]int{}
	seen := map[string]bool{}
	for i := range many {
		name := names.file(keptKeyOf(t, numbered(i)))
		require.False(t, seen[name])
		seen[name] = true
		raw, err := hex.DecodeString(name[:32])
		require.NoError(t, err)
		for bit := range turned {
			turned[bit] += int(raw[bit/8] >> (bit % 8) & 1)
		}
	}
	for bit, times := range turned {
		require.InDelta(t, many/2, times, 200, "bit %d", bit)
	}
}

// What somebody has who gets the files, a backup for one, and knows or guesses
// what was posted.
func TestTheFilesDontTellWhatTheyAreCopiesOf(t *testing.T) {
	s := newKeeperScene(t)
	address := "https://media.example.com/private/a.gif?token=secret"
	s.web.set(address, outsideAnswer{body: keptGIF, picture: picfetch.Picture{
		ETag: `"site-etag"`, Modified: "Mon, 28 Dec 2026 12:00:00 GMT", Via: []string{"cdn.example.net"},
	}})
	response := s.ask(address, nil)
	require.Equal(t, http.StatusOK, response.Code)

	parsed, err := picfetch.ParseAddress(address)
	require.NoError(t, err)
	files := filesIn(t, s.dir)
	require.Len(t, files, 1)
	raw, err := os.ReadFile(filepath.Join(s.dir, files[0]))
	require.NoError(t, err)
	require.Len(t, raw, keptPictureHead+len(keptGIF))

	known := []string{"example", "media", "site-etag", "Dec 2026", "image/gif", "{", parsed.Key(), parsed.Key()[:32]}
	for _, use := range parsed.Uses() {
		known = append(known, use.String(), use.String()[:16])
	}
	plain := sha256.Sum256([]byte(address))
	known = append(known, hex.EncodeToString(plain[:16]))
	for _, text := range known {
		require.NotContains(t, files[0], text)
		if text != "{" {
			require.NotContains(t, string(raw), text)
		}
		require.NotContains(t, response.Header().Get("Content-Disposition"), text)
		if half, err := hex.DecodeString(text); err == nil {
			require.False(t, bytes.Contains(raw, half))
		}
	}
	require.NotContains(t, response.Header().Get("Content-Disposition"), strings.TrimSuffix(files[0], mediaDiskExt))

	// And the server reads it all the same.
	header, err := keptHeaderAt(s.place().names, filepath.Join(s.dir, files[0]), files[0])
	require.NoError(t, err)
	require.Equal(t, parsed.Key(), header.Key)
	require.Equal(t, "media.example.com", header.Site)
	require.Equal(t, []string{"cdn.example.net"}, header.Via)
}

// A picture is given the same name whenever and to whomever it is given, and
// one that says nothing of its address.
func TestAPictureIsSavedUnderANameThatSaysNothing(t *testing.T) {
	s := newKeeperScene(t)
	address := "https://media.example.com/holiday-in-Vienna.gif"
	s.web.set(address, outsideAnswer{body: keptGIF})

	names := map[string]bool{}
	for _, userID := range sceneCallers {
		response := s.askAs(userID, address, nil)
		require.Equal(t, http.StatusOK, response.Code)
		names[response.Header().Get("Content-Disposition")] = true
	}
	require.Len(t, names, 1)
	for name := range names {
		require.Regexp(t, `^inline; filename="[0-9a-f]{32}\.gif"$`, name)
	}
	unchanged := s.ask(address, map[string]string{"If-None-Match": s.ask(address, nil).Header().Get("ETag")})
	require.Equal(t, http.StatusNotModified, unchanged.Code)
	require.True(t, names[unchanged.Header().Get("Content-Disposition")], "for a browser that has it without a name")
}

func TestTheSecretIsMadeOnceForEverybody(t *testing.T) {
	s := newKeeperScene(t)
	secret := s.kv(kvKeptPicturesSecret)
	require.Len(t, secret, 32)
	s.web.set(somePic, outsideAnswer{body: keptGIF})
	require.Equal(t, http.StatusOK, s.ask(somePic, nil).Code)

	// Another node, or this one after a restart, finds the copy.
	k := s.p.pictureKeeper()
	k.names, k.namesAgain = nil, time.Time{}
	s.p.stopKeptPictures()
	s.start(s.p)
	require.Equal(t, http.StatusOK, s.ask(somePic, nil).Code)
	require.Equal(t, 1, s.web.count())
	require.Equal(t, secret, s.kv(kvKeptPicturesSecret))
}

// Two nodes that both found none: whoever is second takes what the first wrote.
func TestTheSecondNodeTakesTheFirstOnesSecret(t *testing.T) {
	s := newKeeperScene(t)
	first := bytes.Repeat([]byte{7}, 32)
	s.setKV(kvKeptPicturesSecret, nil)
	s.faults.interfere = func(key string, store map[string][]byte) {
		if key == kvKeptPicturesSecret {
			store[key] = first
		}
	}

	secret, err := s.p.keptPicturesSecret()
	require.NoError(t, err)
	require.Equal(t, first, secret)
	require.Equal(t, first, s.kv(kvKeptPicturesSecret))
}

// A database that doesn't answer is no reason for another secret, nor for the
// copies to go.
func TestASecretThatCantBeReadIsNotMadeAnew(t *testing.T) {
	s := newKeeperScene(t)
	s.web.set(somePic, outsideAnswer{body: keptGIF})
	require.Equal(t, http.StatusOK, s.ask(somePic, nil).Code)
	secret := s.kv(kvKeptPicturesSecret)
	k := s.p.pictureKeeper()
	kept := filesIn(t, s.dir)

	// And one from a site that comes on the list while the plugin is stopped.
	moved := "https://media.example.com/by-way-of-another.gif"
	s.web.set(moved, outsideAnswer{body: keptGIF, picture: picfetch.Picture{Via: []string{"cdn.example.net"}}})
	require.Equal(t, http.StatusOK, s.ask(moved, nil).Code)
	require.Len(t, filesIn(t, s.dir), 2)

	s.faults.failRead(kvKeptPicturesSecret)
	s.p.stopKeptPictures()
	k.names, k.namesAgain = nil, time.Time{}
	cfg := s.p.getConfiguration().Clone()
	cfg.KeepPicturesExcept = "cdn.example.net"
	s.p.setConfiguration(cfg)
	s.start(s.p)
	for range 3 {
		s.requireNone(s.ask(somePic, nil))
		require.Nil(t, s.p.picturesWordNow())
		s.tidy()
		dropped, err := s.p.dropUnusedPictures(t.Context())
		require.NoError(t, err)
		require.Zero(t, dropped)
	}
	require.Len(t, filesIn(t, s.dir), 2, "they stay")
	require.Equal(t, secret, s.kv(kvKeptPicturesSecret))
	require.Equal(t, 1, warningsAbout(s.p, "can't be kept"), "said once")
	require.Equal(t, 2, s.web.count())

	s.faults.healRead(kvKeptPicturesSecret)
	require.Nil(t, s.p.picturesWordNow(), "not at once")
	s.clock.advance(keptPicturesLookAgain)
	require.Equal(t, http.StatusOK, s.ask(somePic, nil).Code)
	require.Equal(t, 2, s.web.count(), "the copy that was there")
	s.settle()
	require.Equal(t, kept, filesIn(t, s.dir), "what the start had to leave is removed now")

	// One that can't be written down is not used either: the copies would be of
	// no use to the next start.
	s.setKV(kvKeptPicturesSecret, nil)
	s.faults.failWrite(kvKeptPicturesSecret)
	_, err := s.p.keptPicturesSecret()
	require.Error(t, err)
	s.faults.healWrite(kvKeptPicturesSecret)

	// What is there and is no secret is written over.
	s.setKV(kvKeptPicturesSecret, []byte("short"))
	made, err := s.p.keptPicturesSecret()
	require.NoError(t, err)
	require.Len(t, made, 32)
	require.Equal(t, made, s.kv(kvKeptPicturesSecret))
}

// The log says each of two reasons in a row for not keeping any.
func TestWhatIsInTheWayBehindTheSecretIsSaidToo(t *testing.T) {
	s := newKeeperScene(t)
	s.p.stopKeptPictures()
	k := s.p.pictureKeeper()
	k.names, k.namesAgain = nil, time.Time{}
	s.faults.failRead(kvKeptPicturesSecret)
	s.start(s.p)
	s.web.set(somePic, outsideAnswer{body: keptGIF})
	s.requireNone(s.ask(somePic, nil))
	require.Equal(t, 1, warningsAbout(s.p, "can't be kept"))

	require.NoError(t, os.MkdirAll(filepath.Dir(s.dir), 0o700))
	require.NoError(t, os.WriteFile(s.dir, nil, 0o600))
	s.faults.healRead(kvKeptPicturesSecret)
	for range 3 {
		s.clock.advance(keptPicturesLookAgain)
		s.requireNone(s.ask(somePic, nil))
	}
	require.Equal(t, 2, warningsAbout(s.p, "can't be kept"))
	require.Equal(t, 1, warningsAbout(s.p, "will not take a write"))
}

func TestNoSecretIsMadeWhileTheSettingIsOff(t *testing.T) {
	s := newKeeperScene(t)
	k := s.p.pictureKeeper()
	s.change(func(cfg *configuration) { cfg.KeepPictures = false })
	s.setKV(kvKeptPicturesSecret, nil)
	k.names, k.namesAgain = nil, time.Time{}
	s.requireNone(s.ask(somePic, nil))
	s.tidy()
	require.Nil(t, s.kv(kvKeptPicturesSecret))
}

// Those of 4.12.0 were kept as their sites sent them, under a hash of the
// address.
func TestCopiesMadeBeforeTheyWereCleanedAreFetchedAgain(t *testing.T) {
	s := newKeeperScene(t)
	require.NotNil(t, s.p.picturesWordNow())
	key := keptKeyOf(t, somePic)
	old := func() string {
		header, err := json.Marshal(keptPictureHeader{
			Key: key, Uses: []string{strings.Repeat("ab", 24)}, Site: "media.example.com", Type: "image/gif", At: s.clock.now().UnixMilli(),
			Until: s.clock.now().Add(time.Hour).UnixMilli(), Bytes: int64(len(keptGIF)), Sum: strings.Repeat("cd", 32),
		})
		require.NoError(t, err)
		block := append([]byte("VNKEPT1\n"), header...)
		block = append(append(block, bytes.Repeat([]byte{' '}, keptPictureHead-len(block))...), keptGIF...)
		path := filepath.Join(s.dir, key[:32]+".pic")
		require.NoError(t, os.WriteFile(path, block, 0o600))
		require.NoError(t, os.Chtimes(path, s.clock.now(), s.clock.now()))

		return path
	}

	path := old()
	s.p.stopKeptPictures()
	s.start(s.p)
	require.NoFileExists(t, path, "the first thing the new version does")

	// Also as what the copy of another address would be called.
	path = old()
	require.NoError(t, os.Rename(path, filepath.Join(s.dir, s.place().names.file(key))))
	s.web.set(somePic, outsideAnswer{body: keptGIF2})
	require.Equal(t, keptGIF2, s.ask(somePic, nil).Body.String())
	require.Len(t, filesIn(t, s.dir), 1)
}

// A picture whose lengths are put right once the rest is written, behind the
// room for the header.
func TestAPictureIsCleanedOnItsWayToTheDisk(t *testing.T) {
	s := newKeeperScene(t)
	moving, err := os.ReadFile(filepath.Join("picclean", "testdata", "anim.webp"))
	require.NoError(t, err)
	require.Contains(t, string(moving), "Secret")
	s.p.pictureKeeper().client = &cleaningFetcher{moving}

	response := s.ask(somePic, nil)
	require.Equal(t, http.StatusOK, response.Code)
	require.Equal(t, "image/webp", response.Header().Get("Content-Type"))
	served := response.Body.Bytes()
	require.NotContains(t, string(served), "Secret")
	require.EqualValues(t, len(served)-8, binary.LittleEndian.Uint32(served[4:]))

	raw, err := os.ReadFile(filepath.Join(s.dir, filesIn(t, s.dir)[0]))
	require.NoError(t, err)
	require.Equal(t, served, raw[keptPictureHead:])
}

type cleaningFetcher struct{ body []byte }

func (*cleaningFetcher) Asks(picfetch.Address) bool { return true }

func (c *cleaningFetcher) Fetch(_ context.Context, _ picfetch.Address, _ picfetch.Asking, into picclean.File) (picfetch.Picture, error) {
	kind, _ := picfetch.TypeOf(c.body)
	cleaned, err := picclean.Clean(into, bytes.NewReader(c.body), kind)

	return picfetch.Picture{Read: int64(len(c.body)), Type: kind, Cleaned: cleaned}, err
}
