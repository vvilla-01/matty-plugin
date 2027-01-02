package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// What Broadcast Box says of a stream is partly what its streamer wrote there.
// The plugin holds it to a length: whatever one stream's entry carries costs a
// poll next to nothing, and never touches the other streams.

// longNamed is a plugin where Villa, whose stream key is key, has the longest
// name Mattermost lets anybody have.
func longNamed(t *testing.T, key string) (p *Plugin, name string) {
	t.Helper()

	name = strings.Repeat("🎮", 64)
	api := &plugintest.API{}
	api.On("KVGet", kvLinkByKeyPrefix+key).Return([]byte("uid-villa"), nil)
	api.On("KVGet", kvLinkByUserPrefix+"uid-villa").Return([]byte(key), nil)
	api.On("KVGet", mock.Anything).Return(nil, nil)
	api.On("GetUser", "uid-villa").Return(&model.User{Id: "uid-villa", Username: "villa", Nickname: name}, nil)
	api.On("GetConfig").Return(&model.Config{}).Maybe()

	p = &Plugin{handleSecret: testHandleSecret}
	p.SetAPI(api)

	return p, name
}

func liveWithNote(key, note string) []bbStream {
	stream := rawLive(key)
	stream.MOTD = note

	return []bbStream{stream}
}

// A note far longer than any the panel saves counts as no note, before any
// work is done on it, and the admin's own for that stream shows as it does for
// any other without one.
func TestANoteFarTooLongIsNoNoteAndCostsAPollNothing(t *testing.T) {
	p, _ := longNamed(t, "vil")
	cfg := &configuration{StreamNotes: "vil = Every evening from eight."}
	cfg.normalize()
	raw := liveWithNote("vil", strings.Repeat("vil", 1<<20/3))

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	streams := p.decorate(raw, cfg)
	runtime.ReadMemStats(&after)

	require.Len(t, streams, 1)
	require.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(16<<20), "bytes allocated by one poll of a 1 MiB note")
	require.Equal(t, "Every evening from eight.", streams[0].MOTD)
}

// Every note the panel can save is far under that, however its characters are
// written, and so is anything somebody would write in Broadcast Box itself:
// it is shown as before, cut to what a card has room for.
func TestANoteLongerThanACardIsStillCutToIt(t *testing.T) {
	p, name := longNamed(t, "videokey-villa")
	cfg := &configuration{}
	cfg.normalize()

	for note, shown := range map[string]string{
		"Arma tonight":                    "Arma tonight",
		strings.Repeat("🎮", 200):          strings.Repeat("🎮", 200),
		strings.Repeat("🎮", 1000):         strings.Repeat("🎮", 200),
		strings.Repeat("a", 4096):         strings.Repeat("a", 200),
		"Come and see videokey-villa now": "Come and see " + name + " now",
	} {
		streams := p.decorate(liveWithNote("videokey-villa", note), cfg)
		require.Len(t, streams, 1)
		require.Equal(t, shown, streams[0].MOTD, "a note of %d bytes", len(note))
	}
}

// polledBroadcastBox is a plugin polling a Broadcast Box that answers GET
// /api/status with status.
func polledBroadcastBox(t *testing.T, status http.HandlerFunc) *Plugin {
	t.Helper()

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/status" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		status(w, r)
	}))
	t.Cleanup(origin.Close)

	p := stillsPlugin(t)
	p.httpClient = origin.Client()
	api, ok := p.API.(*plugintest.API)
	require.True(t, ok)
	api.On("KVList", mock.Anything, mock.Anything).Return([]string{}, nil)
	api.On("PublishWebSocketEvent", mock.Anything, mock.Anything, mock.Anything).Return()

	cfg := &configuration{BroadcastBoxURL: origin.URL}
	cfg.normalize()
	p.setConfiguration(cfg)

	return p
}

// listedStream is one entry of Broadcast Box's list, on the air.
func listedStream(key, note string) string {
	return `{"streamKey":"` + key + `","isPublic":true,"motd":"` + note + `","streamStart":"2026-09-01T18:46:53.421749032Z",` +
		`"audioTracks":[],"videoTracks":[{"rid":"Video","bitrate":1000}],"sessions":[]}`
}

func listedKeys(p *Plugin) []string {
	keys := []string{}
	for _, stream := range p.getSnapshot().Streams {
		keys = append(keys, stream.StreamKey)
	}
	sort.Strings(keys)

	return keys
}

// A long note takes no room from the other streams: everybody live is listed,
// that streamer too, on every poll, and nobody is told Broadcast Box is down.
func TestALongNoteTakesNoRoomFromTheOtherStreams(t *testing.T) {
	note := strings.Repeat("a", 5<<20)
	p := polledBroadcastBox(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "["+listedStream("videokey-dave", note)+","+listedStream("videokey-bob", "Arma tonight")+"]\n")
	})

	for range pollFailuresBeforeEmpty + 1 {
		p.pollOnce(t.Context(), true)
		require.Empty(t, p.getSnapshot().Error)
		require.Equal(t, []string{"videokey-bob", "videokey-dave"}, listedKeys(p))
	}
	for _, stream := range p.getSnapshot().Streams {
		require.Equal(t, map[string]string{"videokey-dave": "", "videokey-bob": "Arma tonight"}[stream.StreamKey], stream.MOTD)
	}
}

// When a stream began goes to every client as Broadcast Box wrote it, so it is
// a time or it is nothing.
func TestWhenAStreamBeganIsATimeOrNothing(t *testing.T) {
	p, _ := longNamed(t, "videokey-villa")
	cfg := &configuration{}
	cfg.normalize()

	for start, shown := range map[string]string{
		"2026-09-01T18:46:53.421749032Z":      "2026-09-01T18:46:53.421749032Z",
		"2026-09-01T18:46:53Z":                "2026-09-01T18:46:53Z",
		"2026-09-01T18:46:53.421749032+02:00": "2026-09-01T18:46:53.421749032+02:00",
		"":                                    "",
		"yesterday":                           "",
		strings.Repeat("9", 1<<20):            "",
		"2026-09-01T18:46:53." + strings.Repeat("0", 1<<20) + "Z": "",
	} {
		raw := liveWithNote("videokey-villa", "")
		raw[0].StreamStart = start
		streams := p.decorate(raw, cfg)
		require.Len(t, streams, 1)
		require.Equal(t, shown, streams[0].StreamStart, "a start of %d bytes", len(start))
	}
}

// Reading the list leaves an ordinary answer exactly as Broadcast Box wrote
// it, byte for byte: only a text over the limit is left empty, whatever is in
// it, and everything after it is still read for what it is.
func TestReadingTheListOnlyLeavesOutTextsOverTheLimit(t *testing.T) {
	read := func(answer string) string {
		// A byte at a time, so that no quote or backslash is only read
		// rightly for where a chunk happened to end.
		body, err := readStatus(iotest.OneByteReader(strings.NewReader(answer)), maxStatusBytes, maxStatusRead)
		require.NoError(t, err)
		whole, err := readStatus(strings.NewReader(answer), maxStatusBytes, maxStatusRead)
		require.NoError(t, err)
		require.Equal(t, string(whole), string(body))

		return string(body)
	}

	atLimit := strings.Repeat("a", maxOriginText)
	for _, answer := range []string{
		liveStatusJSON,
		"null",
		"[]\n",
		`[{"motd":"\"quoted\" and a backslash \\"},{"motd":"\\"}]`,
		`[{"motd":"` + atLimit + `"},{"motd":"` + atLimit[2:] + `\""}]`,
		"not json at all",
	} {
		require.Equal(t, answer, read(answer))
	}

	for _, long := range []string{
		atLimit + "a",
		atLimit + `\"`,
		atLimit[1:] + `\"`,
		atLimit + `\\`,
		strings.Repeat(`\"`, maxOriginText),
		strings.Repeat(`\\`, maxOriginText),
		strings.Repeat(`},{\"motd\":\"mine`, maxOriginText),
	} {
		require.True(t, json.Valid([]byte(`"`+long+`"`)))
		require.Equal(t, `[{"motd":"","paused":true},{"motd":"b"}]`, read(`[{"motd":"`+long+`","paused":true},{"motd":"b"}]`))
	}
}

// A list longer than the plugin keeps, or reads, still shows every stream up
// to there. The panel says that the list goes on, and so does the log, without
// naming a key. A list none of which could be read is a poll that failed.
func TestAListLongerThanThePluginReadsShowsWhatWasRead(t *testing.T) {
	first := listedStream("videokey-dave", "Arma tonight") + "," + listedStream("videokey-bob", "")
	filler := `,{"streamKey":"videokey-erin","sessions":[` + strings.Repeat(`{"id":"cb74c661-4c6e-4f34-87dd-e6c03397d22d"},`, maxStatusBytes/40) + `{}]}]`
	p := polledBroadcastBox(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "["+first+filler)
	})
	p.setSnapshot(&snapshot{Streams: []apiStream{}})
	p.pollOnce(t.Context(), true)
	require.Equal(t, listUnfinished, p.getSnapshot().Error)
	require.Equal(t, []string{"videokey-bob", "videokey-dave"}, listedKeys(p))

	api, ok := p.API.(*plugintest.API)
	require.True(t, ok)
	said := logged(api, "LogWarn", "Could not read the Broadcast Box status")
	require.Len(t, said, 1)
	require.Contains(t, fmt.Sprint(said), "2 streams read")
	require.Contains(t, fmt.Sprint(said), "longer than the plugin reads")
	require.NotContains(t, fmt.Sprint(said), "videokey")

	none := polledBroadcastBox(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "["+filler[1:])
	})
	streams, err := none.fetchStatus(t.Context(), none.getConfiguration())
	require.ErrorIs(t, err, errStatusTooLong)
	require.Empty(t, streams)

	// However much of it is left out, only so much is read.
	body, err := readStatus(strings.NewReader("["+first+","+listedStream("videokey-erin", strings.Repeat("a", 1<<20))+"]"), maxStatusBytes, 1<<19)
	require.ErrorIs(t, err, errStatusTooLong)
	require.Less(t, len(body), 2048)
	require.Len(t, wholeStreams(body), 2)
}

// A status that cannot be read is said in the log once, however many polls find
// it so, and again after a while, after a settings save, or when something else
// is wrong with it. A list that breaks off is the same trouble however much of
// it was read. Once it can be read again, the log says so, if it had said
// anything.
func TestTheLogSaysOnceThatTheStatusCannotBeRead(t *testing.T) {
	answer := ""
	p := polledBroadcastBox(t, func(w http.ResponseWriter, _ *http.Request) {
		if answer == "" {
			http.Error(w, "busy", http.StatusBadGateway)
			return
		}
		if !strings.HasSuffix(answer, "]") {
			w.Header().Set("Content-Length", "100000")
		}
		_, _ = io.WriteString(w, answer)
	})
	p.setSnapshot(&snapshot{Streams: []apiStream{}})
	api, ok := p.API.(*plugintest.API)
	require.True(t, ok)
	api.On("LogInfo", "The Broadcast Box status can be read again").Return()

	polls := func(want, again int) {
		t.Helper()

		for range 6 {
			p.pollOnce(t.Context(), true)
		}
		require.Len(t, logged(api, "LogWarn", "Could not read the Broadcast Box status"), want)
		require.Len(t, logged(api, "LogInfo", "The Broadcast Box status can be read again"), again)
	}

	polls(1, 0)

	// Broken off, with another number of streams in it each time.
	answer = "[" + listedStream("videokey-dave", "") + ","
	polls(2, 0)
	answer += listedStream("videokey-bob", "") + ","
	polls(2, 0)

	whole := strings.TrimSuffix(answer, ",") + "]"
	answer = whole
	polls(2, 1)

	// Gone again within the while, which is said once it is over.
	answer = ""
	polls(2, 1)
	answer = whole
	polls(2, 1)
	answer = ""
	for wrong, last := range p.pollFailSaid {
		p.pollFailSaid[wrong] = last.Add(-statusWarnEvery)
	}
	polls(3, 1)

	cfg := p.getConfiguration().Clone()
	cfg.PollIntervalSeconds = 3600
	p.setConfiguration(cfg)
	p.pollerTickedAt.Store(nowMillis())
	p.restartPoller()
	require.Eventually(t, func() bool {
		p.pollFailLock.Lock()
		defer p.pollFailLock.Unlock()

		return len(p.pollFailSaid) == 1
	}, 10*time.Second, 2*time.Millisecond)
	p.stopPoller()
	polls(4, 1)
}

// A list that breaks off by itself says nothing about who has stopped: what was
// live stays, as it does through any hiccup.
func TestAListThatBreaksOffTakesNobodyDown(t *testing.T) {
	broken := false
	p := polledBroadcastBox(t, func(w http.ResponseWriter, _ *http.Request) {
		answer := "[" + listedStream("videokey-dave", "") + "," + listedStream("videokey-bob", "") + "]"
		if broken {
			w.Header().Set("Content-Length", strconv.Itoa(len(answer)))
			answer = answer[:len(answer)-20]
		}
		_, _ = io.WriteString(w, answer)
	})
	p.pollOnce(t.Context(), true)
	require.Equal(t, []string{"videokey-bob", "videokey-dave"}, listedKeys(p))

	broken = true
	p.pollOnce(t.Context(), true)
	require.NotEmpty(t, p.getSnapshot().Error)
	require.Equal(t, []string{"videokey-bob", "videokey-dave"}, listedKeys(p))
}

// listedNow is one entry of Broadcast Box's list, on the air for the last
// hour, its key written as JSON writes it.
func listedNow(t *testing.T, key string) string {
	t.Helper()

	return listedSince(t, key, time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano))
}

func listedSince(t *testing.T, key, start string) string {
	t.Helper()

	written, err := json.Marshal(key)
	require.NoError(t, err)

	return `{"streamKey":` + string(written) + `,"streamStart":"` + start + `","videoTracks":[{"rid":"Video","bitrate":1000}]}`
}

// A stream whose key is over the limit is left out before anything is done with
// it: it is not shown, and nothing of it is kept in the airtime tables.
func TestAStreamKeyTooLongIsNeitherShownNorKept(t *testing.T) {
	long := strings.Repeat("a", maxListedKeyRunes+1)
	p := polledBroadcastBox(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "["+listedNow(t, long)+","+listedNow(t, "videokey-bob")+"]\n")
	})
	cfg := p.getConfiguration().Clone()
	cfg.EnableLeaderboard = true
	p.setConfiguration(cfg)

	p.pollOnce(t.Context(), true)
	require.Empty(t, p.getSnapshot().Error)
	require.Equal(t, []string{"videokey-bob"}, listedKeys(p))

	for _, table := range []string{kvStatsTotals, monthBucket(time.Now())} {
		kept, err := p.loadStats(table)
		require.NoError(t, err)
		require.Contains(t, kept, "videokey-bob", table)
		require.NotContains(t, kept, long, table)
	}
	marks, err := p.loadSessions()
	require.NoError(t, err)
	require.Contains(t, marks, "videokey-bob")
	require.NotContains(t, marks, long)
}

// A key an admin made long, so that nobody guesses it, is longer than any that
// can be linked, and its stream has its name and its place among the 24/7
// channels all the same.
func TestAStreamUnderALongKeyIsShownAsTheAdminSetIt(t *testing.T) {
	long := strings.Repeat("5d0c7e2a", 16)
	require.False(t, validStreamKey(long))
	p := polledBroadcastBox(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "["+listedNow(t, long)+","+listedNow(t, "videokey-bob")+"]\n")
	})
	cfg := p.getConfiguration().Clone()
	cfg.AlwaysOnStreamKeys = long
	cfg.StreamNameOverrides = long + " = Lo-fi radio"
	p.setConfiguration(cfg)

	p.pollOnce(t.Context(), true)
	require.Equal(t, []string{long, "videokey-bob"}, listedKeys(p))
	channel := p.getSnapshot().Streams[1]
	require.True(t, channel.AlwaysOn)
	require.Equal(t, "Lo-fi radio", channel.Title)
}

// Every key somebody can link, or streams under today without being linked, is
// taken exactly as Broadcast Box wrote it, whatever its case, script or
// punctuation. One over the limit is left out, and so is one with a control
// character, with a space of any kind at either end, or with a "Bearer " in
// front. The log says so without naming the key, and not on every poll.
func TestEveryStreamKeyIsHeldToOneRule(t *testing.T) {
	taken := []string{
		"videokey-bob", "Bob_1980", "bob.tv", "Bob Turner", "bob/evening", "bob's den", "B",
		"Jürgen", "İstanbul", "配信 部屋", "नमस्ते", "🎮bob", "5d0c7e2a-41f6-4b8e-9a3c-7f1e2d9b6c40",
		strings.Repeat("a", maxListedKeyRunes), strings.Repeat("界", maxListedKeyRunes), "Bearer", "Bearers of news",
	}
	refused := []string{
		"", " ", "lo-fi\x00radio", "\x00", "lo-fi radio\n", "\tlo-fi radio", "lo-fi\x1bradio", "lo-fi radio\x7f", "lo-fi\u0085radio",
		"lo-fi radio\u00a0", "\u2003lo-fi radio", "lo-fi radio\u3000", "Bearer \u00a0lo-fi radio", "Bearer lo-fi radio\u00a0",
		"lo-fi radio ", " lo-fi radio", "Bearer lo-fi radio", " bearer  lo-fi radio ", "Bearer Bearer lo-fi radio",
		strings.Repeat("a", maxListedKeyRunes+1), strings.Repeat("界", maxListedKeyRunes+1),
	}

	entries := []string{}
	for _, key := range append(append([]string{}, refused...), taken...) {
		entries = append(entries, listedNow(t, key))
	}
	p := polledBroadcastBox(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "["+strings.Join(entries, ",")+"]")
	})

	for range 3 {
		listed, err := p.fetchStatus(t.Context(), p.getConfiguration())
		require.NoError(t, err)
		keys := []string{}
		for _, stream := range listed {
			keys = append(keys, stream.StreamKey)
		}
		require.Equal(t, taken, keys)
	}

	api, ok := p.API.(*plugintest.API)
	require.True(t, ok)
	said := logged(api, "LogWarn", "Leaving out a stream that Broadcast Box lists: its stream key is too long, has a character in it that no stream key has, begins or ends in a space, or begins with \"Bearer \"")
	require.Len(t, said, 1)
	require.NotContains(t, fmt.Sprint(said), "radio")
	require.NotContains(t, fmt.Sprint(said), "aaaa")

	// Every key that can be linked is one that is taken.
	for _, key := range append(append([]string{}, refused...), taken...) {
		if validStreamKey(key) {
			require.Contains(t, taken, key)
		}
	}
}

// A stream is listed, credited with airtime and shown as a 24/7 channel under
// its exact name alone. One whose name is that but for a space at an end, or a
// "Bearer " in front, is another stream: with it in the list, wherever it
// stands there, the other's card and hours are what they are without it.
func TestAStreamIsKnownByItsExactNameAlone(t *testing.T) {
	const person, channel = "videokey-bob", "videokey-watts"
	since := time.Now().Add(-30 * time.Minute).UTC().Format(time.RFC3339Nano)

	for _, name := range []string{"%s ", " %s", "Bearer %s", "bearer  %s"} {
		others := []string{listedNow(t, fmt.Sprintf(name, person)), listedNow(t, fmt.Sprintf(name, channel))}
		own := []string{listedSince(t, person, since), listedSince(t, channel, since)}

		for order, entries := range map[string][]string{
			"by themselves": others,
			"first":         append(append([]string{}, others...), own...),
			"last":          append(append([]string{}, own...), others...),
		} {
			about := fmt.Sprintf("%q, %s", name, order)
			p := polledBroadcastBox(t, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, "["+strings.Join(entries, ",")+"]")
			})
			cfg := p.getConfiguration().Clone()
			cfg.EnableLeaderboard = true
			cfg.AlwaysOnStreamKeys = channel
			p.setConfiguration(cfg)
			p.setSnapshot(&snapshot{Streams: []apiStream{}})
			p.pollOnce(t.Context(), true)

			totals, err := p.loadStats(kvStatsTotals)
			require.NoError(t, err)
			if order == "by themselves" {
				require.Empty(t, listedKeys(p), about)
				require.Empty(t, totals, about)

				continue
			}

			require.Equal(t, []string{person, channel}, listedKeys(p), about)
			for _, stream := range p.getSnapshot().Streams {
				require.Equal(t, since, stream.StreamStart, about)
			}
			require.Len(t, totals, 1, about)
			require.Less(t, totals[person].Seconds, int64(45*60), "the half hour it has been live: %s", about)
		}
	}
}

// The handle secret signs more than stream keys. Each other thing it signs
// begins with a word and a NUL that nothing else has.
func TestEverythingTheHandleSecretSignsBeginsInItsOwnWay(t *testing.T) {
	seen := map[string]bool{}
	for _, begins := range []string{
		twitchHandleDomain, twitchWatchDomain, clipsTagDomain, clipAddressDomain, clipsVersionDomain, boardsVersionDomain, channelAchievementDomain,
	} {
		require.Equal(t, len(begins)-1, strings.IndexByte(begins, 0), "%q", begins)
		require.False(t, usableStreamKey(begins), "%q", begins)
		require.False(t, seen[begins], "%q", begins)
		seen[begins] = true
	}
}

// Rows an earlier version kept under a key longer than the plugin now reads at
// all go with the next write of the table, and are missed by nobody: no other
// row goes, however odd its key, and the backup does not count them as hours
// that were lost.
func TestRowsUnderKeysTooLongToReadAreLeftBehind(t *testing.T) {
	p, store, _ := kvBackedPluginWithFaults(map[string][]byte{})
	cfg := leaderboardConfig()
	long := strings.Repeat("a", maxOriginText+1)
	odd := strings.Repeat("b", maxListedKeyRunes+1)
	inherited := statTable{
		long:           {Seconds: 500, Title: "Stream abcdef"},
		odd:            {Seconds: 300, Title: "Stream 012345"},
		"videokey-bob": {Seconds: 200, Title: "Bob"},
	}
	seedTotals(t, store, inherited)
	backup, err := json.Marshal(statsBackup{SavedAt: 1, Seconds: 1000, Entries: inherited})
	require.NoError(t, err)
	store[kvStatsBackup] = backup

	missing, held := p.backupAhead()
	require.Zero(t, missing)
	require.Equal(t, int64(500), held.Seconds)

	now := time.Now().UTC()
	p.recordStreamTime([]apiStream{live("videokey-bob", "Bob", now.Add(-time.Hour).Format(time.RFC3339Nano))}, cfg, now)

	var kept statTable
	require.NoError(t, json.Unmarshal(store[kvStatsTotals], &kept))
	require.Equal(t, statTable{odd: {Seconds: 300, Title: "Stream 012345"}, "videokey-bob": {Seconds: 200 + 3600, Title: "Bob"}}, kept)

	// The table of a month that has ended is written by nothing but an import.
	// Until then such a row is left out of whatever is read.
	ended := kvStatsMonthPrefix + "2026-08"
	require.NoError(t, p.saveStats(ended, inherited))
	was := store[ended]
	require.Equal(t, statTable{odd: inherited[odd], "videokey-bob": inherited["videokey-bob"]}, mustLoad(t, p, ended))
	require.Equal(t, was, store[ended])
	_, err = p.applyTable(ended, statTable{"videokey-bob": {Seconds: 200}}, "merge")
	require.NoError(t, err)
	require.NotContains(t, string(store[ended]), long)
}
