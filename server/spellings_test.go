package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// What an earlier version kept of a stream under another spelling of its name
// is found again from the first activation on, by whom it belongs to, and is
// nobody else's.

// spellingScene is a server as 4.11.0 left it, with Dan linked to İstanbul,
// two of whose clips Dave made, and a 24/7 channel İzmir. was is how that
// version spelled a key in the store.
type spellingScene struct {
	*accessScene

	month string
}

func was(key string) string { return strings.ToLower(key) }

func newSpellingScene(t *testing.T) *spellingScene {
	t.Helper()

	s := &spellingScene{accessScene: newAccessScene(t), month: kvStatsMonthPrefix + "2026-09"}
	cfg := s.p.getConfiguration().Clone()
	cfg.AlwaysOnStreamKeys = "İzmir, videokey-watts"
	s.p.setConfiguration(cfg)

	s.setKV(kvLinkByUserPrefix+sceneLocked, []byte("İstanbul"))
	s.setKV(kvLinkByKeyPrefix+was("İstanbul"), []byte(sceneLocked))
	s.setKV(kvLinkTokenPrefix+sceneLocked, []byte(dansToken))

	totals := statTable{was("İstanbul"): {Seconds: 900, Title: "Dan"}, "videokey-dave": {Seconds: 300, Title: "Dave"}}
	s.keep(t, kvStatsTotals, totals)
	s.keep(t, kvStatsBackup, statsBackup{SavedAt: 1, PluginVersion: "4.11.0", Seconds: 1200, Entries: totals})
	s.keep(t, s.month, statTable{was("İstanbul"): {Seconds: 600, Title: "Dan"}})
	s.keep(t, kvChanwatchTotals, statTable{chanwatchKey(was("İzmir"), sceneLinked): {Seconds: 7200}, chanwatchKey("videokey-watts", sceneLinked): {Seconds: 60}})
	s.keep(t, channelPictureKey(was("İzmir")), storedBrand{ContentType: "image/png", Data: []byte("picture")})
	s.keep(t, channelThumbKey(was("İzmir")), storedBrand{ContentType: "image/png", Data: []byte("thumb")})
	s.keep(t, kvClips, clipsDoc{V: clipsDocVersion, Rev: 7, Clips: []clipEntry{
		{ID: strings.Repeat("a", 26), ClipperID: sceneLinked, StreamTag: s.p.streamTag(was("İstanbul"))},
		{ID: strings.Repeat("b", 26), ClipperID: sceneLinked, StreamTag: s.p.streamTag("videokey-bob")},
		{ID: strings.Repeat("c", 26), ClipperID: sceneLinked, StreamTag: s.p.streamTag(was("İstanbul"))},
	}, OptOut: map[string]clipMark{
		s.p.streamTag(was("İstanbul")): {By: sceneLocked, At: 1},
	}, NoDownloads: map[string]clipMark{
		s.p.streamTag(was("İstanbul")): {By: sceneLinkedAdmin, At: 2},
	}})

	return s
}

func (s *spellingScene) keep(t *testing.T, key string, value any) {
	t.Helper()

	data, err := json.Marshal(value)
	require.NoError(t, err)
	s.setKV(key, data)
}

func (s *spellingScene) clipsKept(t *testing.T) *clipsDoc {
	t.Helper()

	doc, err := decodeClipsDoc(s.kv(kvClips))
	require.NoError(t, err)

	return doc
}

// whose is who a live stream's card names.
func (s *spellingScene) whose(t *testing.T, key string) string {
	t.Helper()

	streams := s.p.decorate([]bbStream{rawLive(key)}, s.p.getConfiguration())
	require.Len(t, streams, 1)

	return streams[0].UserID
}

// requireDansAsBefore is that Dan has all of it, once.
func (s *spellingScene) requireDansAsBefore(t *testing.T) {
	t.Helper()

	level, key, err := s.p.accessOf(sceneLocked)
	require.NoError(t, err)
	require.Equal(t, accessLinked, level)
	require.Equal(t, "İstanbul", key)
	require.Equal(t, sceneLocked, s.whose(t, "İstanbul"))

	board := boardOf(s.p, mustLoad(t, s.p, kvStatsTotals), s.p.getConfiguration())
	require.Equal(t, sceneLocked, board[0].UserID)
	require.EqualValues(t, 900, board[0].Seconds)
	require.Equal(t, statTable{"İstanbul": {Seconds: 600, Title: "Dan"}}, mustLoad(t, s.p, s.month))
	require.Equal(t, &statsBackup{SavedAt: 1, PluginVersion: "4.11.0", Seconds: 1200, Entries: statTable{
		"İstanbul": {Seconds: 900, Title: "Dan"}, "videokey-dave": {Seconds: 300, Title: "Dave"},
	}}, s.p.loadBackup())

	doc := s.clipsKept(t)
	for i, dans := range []bool{true, false, true} {
		streamer, err := s.p.streamerOf(sceneLocked, doc.Clips[i].StreamTag)
		require.NoError(t, err)
		require.Equal(t, dans, streamer, "clip %d", i)
	}
	require.Equal(t, clipMark{By: sceneLocked, At: 1}, doc.OptOut[s.p.streamTag("İstanbul")])
	require.Equal(t, clipMark{By: sceneLinkedAdmin, At: 2}, doc.NoDownloads[s.p.streamTag("İstanbul")])
}

func TestWhatAnEarlierVersionKeptOfAStreamIsStillItsStreamers(t *testing.T) {
	s := newSpellingScene(t)
	s.p.carryOldSpellings()
	s.requireDansAsBefore(t)

	// The channel has its two pictures and its hours, and no other channel's
	// hours moved.
	for kind, data := range map[string]string{channelPictureKind: "picture", channelThumbKind: "thumb"} {
		image, custom := s.p.channelImage(kind, "İzmir")
		require.True(t, custom, kind)
		require.Equal(t, data, string(image.Data))
	}
	watched, err := s.p.loadLedger(kvChanwatchTotals)
	require.NoError(t, err)
	require.Equal(t, statTable{chanwatchKey("İzmir", sceneLinked): {Seconds: 7200}, chanwatchKey("videokey-watts", sceneLinked): {Seconds: 60}}, watched)

	// The stream of the old spelling is another one, and has nothing of it: a
	// switch is on there only where somebody other than Dan set it.
	require.Empty(t, s.whose(t, "istanbul"))
	require.NotContains(t, mustLoad(t, s.p, kvStatsTotals), "istanbul")
	doc := s.clipsKept(t)
	require.NotContains(t, doc.OptOut, s.p.streamTag("istanbul"))
	require.Contains(t, doc.NoDownloads, s.p.streamTag("istanbul"))

	// Whoever links that one takes nothing from Dan, and every activation
	// after the first leaves both as they are.
	require.NoError(t, s.p.setLink(sceneLetIn, "istanbul", "44444444-4444-4444-8444-444444444444"))
	s.keep(t, kvStatsTotals, statTable{"İstanbul": {Seconds: 900, Title: "Dan"}, "istanbul": {Seconds: 60, Title: "Erin"}})
	kept := len(s.store)
	s.p.carryOldSpellings()
	require.Equal(t, kept, len(s.store), "entries in the store")
	s.requireDansAsBefore(t)
	require.Equal(t, sceneLetIn, s.whose(t, "istanbul"))
	require.EqualValues(t, 60, hours(s.p, kvStatsTotals, "istanbul"))
}

// Nothing is moved to somebody whom the entry under the old spelling does not
// name: they were not linked then either.
func TestAnotherPersonsStreamIsNotMoved(t *testing.T) {
	s := newSpellingScene(t)
	s.setKV(kvLinkByUserPrefix+sceneLetIn, []byte("istanbul"))
	s.setKV(kvLinkByKeyPrefix+"istanbul", []byte(sceneLetIn))
	before := map[string]string{}
	for _, key := range []string{kvStatsTotals, s.month, kvClips, kvLinkByKeyPrefix + "istanbul", kvLinkByUserPrefix + sceneLetIn} {
		before[key] = string(s.kv(key))
	}

	s.p.carryOldSpellings()
	for key, kept := range before {
		require.Equal(t, kept, string(s.kv(key)), key)
	}
	require.Equal(t, sceneLetIn, s.whose(t, "istanbul"))
	require.Empty(t, s.whose(t, "İstanbul"))
}

// A store that does not answer leaves the rest for the next activation, which
// moves it and counts nothing twice.
func TestWhatCouldNotBeMovedIsMovedAtTheNextActivation(t *testing.T) {
	for name, failing := range map[string]func(s *spellingScene) string{
		"the link":  func(*spellingScene) string { return kvLinkByKeyPrefix + "İstanbul" },
		"the hours": func(*spellingScene) string { return kvStatsTotals },
		"a month":   func(s *spellingScene) string { return s.month },
		"the clips": func(*spellingScene) string { return kvClips },
	} {
		t.Run(name, func(t *testing.T) {
			s := newSpellingScene(t)
			key := failing(s)

			s.faults.failWrite(key)
			s.p.carryOldSpellings()
			require.NotEmpty(t, s.kv(kvLinkByKeyPrefix+"istanbul"), "there is still something to move")
			if key == kvStatsTotals || key == s.month {
				require.Equal(t, s.p.streamTag("İstanbul"), s.clipsKept(t).Clips[0].StreamTag, "the clips do not wait for the hours")
			}
			s.faults.healWrite(key)

			s.p.carryOldSpellings()
			require.Empty(t, s.kv(kvLinkByKeyPrefix+"istanbul"))
			s.requireDansAsBefore(t)
		})
	}
}

func TestTheOlderSpellingsAreMovedBeforeAnythingAsksForThem(t *testing.T) {
	names := []string{}
	for _, s := range (&Plugin{}).usualStarters() {
		names = append(names, s.name)
	}

	moved := slices.Index(names, "the older spellings")
	require.Greater(t, moved, slices.Index(names, "the handle secret"))
	require.Greater(t, moved, slices.Index(names, "the airtime format"))
	for _, later := range []string{"the airtime backup", "clips", "the poller"} {
		require.Less(t, moved, slices.Index(names, later), later)
	}
}
