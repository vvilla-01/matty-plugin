package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// withServices turns the three services on for a plugin whose loops don't run.
func withServices(p *Plugin) *configuration {
	// Twitch's list read for the first time says that it is no longer empty.
	if api, ok := p.API.(*plugintest.API); ok {
		api.On("PublishWebSocketEvent", wsEventAccounts, mock.Anything, mock.Anything).Return().Maybe()
	}

	cfg := p.getConfiguration().Clone()
	cfg.EnableAchievements = true
	cfg.EnableSteam, cfg.SteamWebAPIKey = true, testSteamKey
	cfg.EnableHytale, cfg.HytaleClientID, cfg.HytaleClientSecret = true, testHytaleClientID, testHytaleSecret
	cfg.EnableTwitchLive, cfg.TwitchClientID, cfg.TwitchClientSecret = true, testTwitchClientID, testTwitchClientSecret
	cfg.normalize()
	p.setConfiguration(cfg)

	return cfg
}

// seedConnected seeds the store with who has connected a service, as the
// sign-ins left it.
func seedConnected(t *testing.T, store map[string][]byte, service string, people ...string) {
	t.Helper()

	var doc any
	key := service + "_links"
	if service == achTwitch {
		links := &twitchLinks{V: twitchLinksVersion, Users: map[string]twitchLink{}}
		for i, userID := range people {
			name := fmt.Sprintf("channel_%d", i)
			links.Users[userID] = twitchLink{ID: fmt.Sprint(900100 + i), Login: name, Name: name, At: 1_790_000_000_000}
		}
		doc = links
	} else {
		links := &accountLinks{V: accountLinksVersion, Users: map[string]accountLink{}}
		for i, userID := range people {
			links.Users[userID] = accountLink{ID: fmt.Sprintf("%s-account-%d", service, i), Name: service + "-name", At: 1_790_000_000_000}
		}
		doc = links
	}

	encoded, err := json.Marshal(doc)
	require.NoError(t, err)
	store[key] = encoded
}

func progressOf(t *testing.T, p *Plugin, userID, family string) achievementProgress {
	t.Helper()

	recorder := httptest.NewRecorder()
	p.handleAchievementsMine(recorder, userID)
	var answer achievementsMineResponse
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &answer))
	for _, progress := range answer.Progress {
		if progress.ID == family {
			return progress
		}
	}

	return achievementProgress{}
}

// Each service has an achievement of its own, held by whoever has it connected,
// from before it was new too, and it says nothing of which account that is.
func TestEachConnectedAccountIsAnAchievement(t *testing.T) {
	p, store, _ := achievementWorld(t, []string{"uid-bob", "uid-dave", "uid-erin", "uid-gone"}, "uid-gone")
	withServices(p)
	seedTable(t, store, kvStatsTotals, statTable{"videokey-bob": {Seconds: 20 * hour}})
	seedConnected(t, store, achSteam, "uid-bob", "uid-dave", "uid-gone", "uid-nobody")
	seedConnected(t, store, achTwitch, "uid-dave")
	seedConnected(t, store, achHytale, "uid-dave", "uid-gone")

	current := refreshAchievements(p, time.Now())
	require.Equal(t, map[string]map[string]int{
		"uid-bob":  {achStreamed: 1, achSteam: 1},
		"uid-dave": {achSteam: 1, achTwitch: 1, achHytale: 1},
	}, tiersOf(current), "and nobody who is unlinked or has no account")

	for name, family := range map[string]string{"Connected Steam": achSteam, "Connected Twitch": achTwitch, "Connected Hytale": achHytale} {
		found := false
		for _, kind := range boardsKindsOf(current.AchievementKinds) {
			if kind.ID == family {
				found = true
				require.Equal(t, unitAccount, kind.Unit)
				require.Equal(t, []int64{1}, kind.Tiers)
				require.Equal(t, []string{name}, kind.Names)
			}
		}
		require.True(t, found, name)
		require.True(t, p.achievementFamilyIDs(&configuration{})[family], "it may go beside a name, whatever the switches say")
		require.Equal(t, achievementProgress{ID: family, Value: 1}, progressOf(t, p, "uid-dave", family))
		require.Equal(t, achievementProgress{ID: family, Next: 1}, progressOf(t, p, "uid-erin", family))
	}

	encoded, err := json.Marshal(current)
	require.NoError(t, err)
	for _, secret := range []string{"-account-", "-name", "channel_", "900100", "1790000000000"} {
		require.NotContains(t, string(encoded), secret)
	}

	// A service that is switched off, or not set up, has none.
	for family, off := range map[string]func(cfg *configuration){
		achSteam:  func(cfg *configuration) { cfg.SteamWebAPIKey = "" },
		achTwitch: func(cfg *configuration) { cfg.EnableTwitchLive = false },
		achHytale: func(cfg *configuration) { cfg.EnableHytale = false },
	} {
		cfg := withServices(p).Clone()
		off(cfg)
		p.setConfiguration(cfg)
		current := refreshAchievements(p, time.Now())
		for _, kind := range current.AchievementKinds {
			require.NotEqual(t, family, kind.ID)
		}
		require.NotContains(t, tiersOf(current)["uid-dave"], family)
		require.Len(t, tiersOf(current)["uid-dave"], 2, "the other two stay")
		require.Equal(t, achievementProgress{}, progressOf(t, p, "uid-dave", family))
	}

	// Back on, nothing was lost, since nothing was kept.
	withServices(p)
	require.Len(t, tiersOf(refreshAchievements(p, time.Now()))["uid-dave"], 3)

	cfg := p.getConfiguration().Clone()
	cfg.EnableAchievements = false
	p.setConfiguration(cfg)
	require.Nil(t, refreshAchievements(p, time.Now()).AchievementKinds)
}

// Connected through the sign-in, it is there with the next refresh, which that
// asks for. It goes with the button that disconnects, with an admin's, and to
// somebody else with the account.
func TestTheAchievementForAnAccountFollowsTheConnection(t *testing.T) {
	s := newAccountsScene(t)
	s.configure(func(cfg *configuration) { cfg.EnableAchievements = true })
	s.p.refreshCh = make(chan struct{}, 1)
	refreshed := func() map[string]map[string]int {
		t.Helper()

		select {
		case <-s.p.refreshCh:
		default:
			require.Fail(t, "no poll was asked for")
		}

		return tiersOf(refreshAchievements(s.p, s.now()))
	}
	require.Empty(t, tiersOf(refreshAchievements(s.p, s.now())))

	s.connectedSteam(t)
	require.Equal(t, map[string]map[string]int{acDave: {achSteam: 1}}, refreshed())
	s.connectHytale(t, acDave, daveHytaleUUID, "Steve_Hytale")
	require.Equal(t, map[string]map[string]int{acDave: {achSteam: 1, achHytale: 1}}, refreshed())

	// Erin proves that Dave's Steam account is theirs.
	s.clock.advance(time.Minute)
	s.connectSteam(t, acErin, daveSteamID)
	require.Equal(t, map[string]map[string]int{acDave: {achHytale: 1}, acErin: {achSteam: 1}}, refreshed())

	require.Equal(t, http.StatusOK, s.serve(http.MethodDelete, "/api/v1/hytale/link", acDave, web(acDave), "", nil).Code)
	require.Equal(t, achievementProgress{ID: achHytale, Next: 1}, progressOf(t, s.p, acDave, achHytale), "their own list knows at once")
	require.Equal(t, map[string]map[string]int{acErin: {achSteam: 1}}, refreshed())

	s.adminDo(t, http.MethodDelete, "/api/v1/admin/steam?user="+acErin+"&block=1", acBoss, "")
	require.Empty(t, refreshed())
}

// A list that is read for somebody blocked, or that will not decode, gives
// nothing.
func TestNoAchievementForAnAccountThatIsNotShown(t *testing.T) {
	p, store, _ := achievementWorld(t, []string{"uid-bob", "uid-dave"})
	withServices(p)
	seedConnected(t, store, achHytale, "uid-dave")
	store[kvSteamLinks] = []byte(`{"v":1,"users":{"uid-bob":{"id":"1","name":"Bob","at":1},"uid-dave":{"id":"2","name":"Dave","at":1}},"blocked":{"uid-bob":1}}`)
	store[kvTwitchLinks] = []byte("not a document")
	require.Equal(t, map[string]map[string]int{"uid-dave": {achSteam: 1, achHytale: 1}}, tiersOf(refreshAchievements(p, time.Now())))

	store[kvSteamLinks] = []byte("nor is this")
	require.Equal(t, map[string]map[string]int{"uid-dave": {achHytale: 1}}, tiersOf(refreshAchievements(p, time.Now())))
}

// A store that will not answer takes nobody off, and somebody who has connected
// one while Broadcast Box cannot be reached is put on the last figures.
func TestTheAchievementForAnAccountOutlastsAnOutage(t *testing.T) {
	p, store, faults := achievementWorld(t, []string{"uid-bob", "uid-dave"})
	cfg := withServices(p)
	seedTable(t, store, kvStatsTotals, statTable{"videokey-bob": {Seconds: 20 * hour}})
	seedConnected(t, store, achSteam, "uid-bob")
	require.Equal(t, map[string]map[string]int{"uid-bob": {achStreamed: 1, achSteam: 1}}, tiersOf(refreshAchievements(p, time.Now())))
	before := p.achievementFacts

	seedConnected(t, store, achHytale, "uid-dave")
	want := map[string]map[string]int{"uid-bob": {achStreamed: 1, achSteam: 1}, "uid-dave": {achHytale: 1}}
	p.noteOnceHolders(cfg, p.newPollPeople())
	current := &snapshot{}
	p.addAchievements(current, cfg)
	require.Equal(t, want, tiersOf(current))
	require.NotContains(t, before.linked, "uid-dave", "a reader's copy is left as it was")
	require.Empty(t, before.connected[achHytale])

	faults.lock.Lock()
	faults.readFails = map[string]bool{kvSteamLinks: true, kvHytaleLinks: true}
	faults.lock.Unlock()
	require.Equal(t, want, tiersOf(refreshAchievements(p, time.Now())))
	require.Equal(t, achievementProgress{ID: achHytale, Value: 1}, progressOf(t, p, "uid-dave", achHytale))
}

// Who has connected what is for whoever may open the panel. The boards are
// open to everybody signed in, so a locked reader is sent them without it, but
// with the same version, which is what the snapshot tells them to read by.
func TestLockedReadersAreNotToldOfConnectedAccounts(t *testing.T) {
	s := newAccountsScene(t)
	s.configure(func(cfg *configuration) { cfg.EnableAchievements = true })
	s.connectedSteam(t)
	s.connectHytale(t, acDave, daveHytaleUUID, "Steve_Hytale")
	s.connectSteam(t, acErin, erinSteamID)
	s.setKV(kvAppAchievements, []byte(`{"v":1,"families":{"android":{"`+acDave+`":1790000000000}}}`))
	s.p.refreshAwardDocs(true)

	publish := func() *snapshot {
		current := refreshAchievements(s.p, s.now())
		current.FetchedAt = s.now().UnixMilli()
		s.p.publish(current)

		return s.p.getSnapshot()
	}
	read := func(userID, tag string) (*boardsView, string) {
		t.Helper()

		response := s.serve(http.MethodGet, "/api/v1/boards", userID, web(userID), "", map[string]string{"If-None-Match": tag})
		require.Equal(t, "private, no-cache", response.Header().Get("Cache-Control"))
		if response.Code == http.StatusNotModified {
			return nil, tag
		}
		require.Equal(t, http.StatusOK, response.Code)
		var view boardsView
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &view))

		return &view, response.Header().Get("ETag")
	}
	ids := func(view *boardsView) (kinds []string) {
		for _, kind := range view.AchievementKinds {
			kinds = append(kinds, kind.ID)
		}

		return kinds
	}
	stepsOf := func(view *boardsView, userID string) (steps []string) {
		for _, row := range view.People[userID].Rows {
			for _, step := range row.Steps {
				steps = append(steps, step.Name)
			}
		}

		return steps
	}

	version := publish().Boards.Version
	require.Len(t, version, 16)
	for _, reader := range []string{acDave, acBob, acLetIn} {
		view, tag := read(reader, "")
		require.Equal(t, version, view.Version)
		require.Equal(t, []string{achFreeTimes, achSteam, achHytale, achAndroid, achPlasma}, ids(view), reader)
		require.Equal(t, []string{"Connected Steam", "Connected Hytale", "Official Matty for Android"}, stepsOf(view, acDave), reader)
		require.Equal(t, []string{"Connected Steam"}, stepsOf(view, acErin), reader)
		require.Len(t, view.Achievements, 2)

		again, _ := read(reader, tag)
		require.Nil(t, again, "the copy in hand stands")
	}

	view, lockedTag := read(acDan, "")
	require.Equal(t, version, view.Version)
	require.Equal(t, []string{achFreeTimes, achAndroid, achPlasma}, ids(view))
	require.Equal(t, []string{"Official Matty for Android"}, stepsOf(view, acDave))
	require.NotContains(t, view.People, acErin, "who holds nothing else is not named")
	require.Equal(t, []achievementHolder{{UserID: acDave, DisplayName: "Dave", Username: "dave", Have: []achievementStep{{ID: achAndroid, Tier: 1}}}}, view.Achievements)
	response := s.serve(http.MethodGet, "/api/v1/boards", acDan, web(acDan), "", nil)
	for _, word := range []string{"steam", "hytale", "Steam", "Hytale"} {
		require.NotContains(t, response.Body.String(), word)
	}
	again, _ := read(acDan, lockedTag)
	require.Nil(t, again)

	// Unlocked, their next look has the rest, though nothing else has moved.
	s.faults.lock.Lock()
	linkForTest(s.store, acDan, "videokey-dan")
	s.faults.lock.Unlock()
	s.p.accessForget(acDan)
	view, _ = read(acDan, lockedTag)
	require.NotNil(t, view)
	require.Contains(t, view.People, acErin)

	// A store that will not say who the reader is: they keep the copy they
	// hold, and with none are sent what anybody may see.
	_, fullTag := read(acBob, "")
	s.p.accessForget(acBob)
	s.faults.lock.Lock()
	s.faults.readFails = map[string]bool{kvLinkByUserPrefix + acBob: true}
	s.faults.lock.Unlock()
	for _, tag := range []string{fullTag, `"another"`} {
		response = s.serve(http.MethodGet, "/api/v1/boards", acBob, web(acBob), "", map[string]string{"If-None-Match": tag})
		require.Equal(t, http.StatusServiceUnavailable, response.Code)
		require.Equal(t, accessCodeStore, codedError(t, response).Code)
		require.Equal(t, "no-store", response.Header().Get("Cache-Control"))
	}
	view, _ = read(acBob, "")
	require.NotContains(t, view.People, acErin)

	// Beside a name it is for everybody, because its owner put it there.
	require.NoError(t, s.p.setAwardChoice(acDave, []string{awardAchPrefix + achSteam}, nowMillis()))
	s.clock.advance(time.Second)
	current := refreshAchievements(s.p, s.now())
	s.p.addAwardChoices(current)
	current.FetchedAt = s.now().UnixMilli()
	s.p.publish(current)
	require.Equal(t, "Connected Steam", s.p.getSnapshot().People[acDave].Awards[0].Label)
	require.NotContains(t, s.p.getSnapshot().People, acErin)

	// Without the services there is one document, and nobody is asked about.
	s.configure(func(cfg *configuration) { cfg.EnableSteam, cfg.EnableHytale = false, false })
	s.clock.advance(time.Second)
	publish()
	require.Equal(t, s.p.boardsTag, s.p.boardsLockedTag)
	require.Equal(t, s.p.boardsJSON, s.p.boardsLockedJSON)
}

// The version says that the boards moved and nothing of what is in them: made
// from them alone, a locked reader could check guesses at who has connected
// what against it.
func TestTheBoardsVersionIsKeyed(t *testing.T) {
	p, store, _ := achievementWorld(t, []string{"uid-bob"})
	withServices(p)
	seedConnected(t, store, achSteam, "uid-bob")

	p.API.(*plugintest.API).On("PublishWebSocketEvent", wsEventStreams, mock.Anything, mock.Anything).Return()
	current := refreshAchievements(p, time.Now())
	published := func(secret string) string {
		p.handleSecret = []byte(secret)
		p.publish(current)

		var view boardsView
		require.NoError(t, json.Unmarshal(p.boardsJSON, &view))
		require.Equal(t, view.Version, p.getSnapshot().Boards.Version)
		var open boardsView
		require.NoError(t, json.Unmarshal(p.boardsLockedJSON, &open))
		require.Equal(t, view.Version, open.Version)

		return view.Version
	}

	one := published("one secret")
	require.Len(t, one, 16)
	require.Equal(t, one, published("one secret"))
	require.NotEqual(t, one, published("another secret"))
	require.NotEqual(t, boardsVersion(decideAwards(current)), one)
	require.Empty(t, published(""), "no version rather than one that can be checked")
}

// On a server with more people than the boards take, those with a connected
// account keep a place before those with nothing but an app.
func TestConnectedAccountsComeBeforeAppsOnFullBoards(t *testing.T) {
	names := []string{"uid-zoe"}
	apps := map[string]int64{}
	for i := range maxAchievementHolders + 5 {
		userID := fmt.Sprintf("uid-%04d", i)
		names, apps[userID] = append(names, userID), 1
	}
	p, store, _ := achievementWorld(t, names)
	withServices(p)
	raw, err := json.Marshal(appAchievementsDoc{Version: 1, Families: map[string]map[string]int64{achAndroid: apps}})
	require.NoError(t, err)
	store[kvAppAchievements] = raw
	p.refreshAwardDocs(true)
	seedConnected(t, store, achTwitch, "uid-zoe")

	tiers := tiersOf(refreshAchievements(p, time.Now()))
	require.Len(t, tiers, maxAchievementHolders)
	require.Equal(t, map[string]int{achTwitch: 1}, tiers["uid-zoe"])
}
