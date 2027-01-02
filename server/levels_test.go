package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// Levels (levels.go): what earns, what is written and when, deletes, the
// routes, the System Console's card, and the contract's fixtures. Everything
// goes through the hooks and ServeHTTP as Mattermost calls them, on the
// access scene's store, with a clock that only moves when a test moves it,
// and a roll of the dice that is always the least.

// People with ids as Mattermost makes them, which is what /levels/person
// takes.
const (
	lvAlice = "lvalice0000000000000000001"
	lvBob   = "lvbob000000000000000000001"
	lvCarol = "lvcarol0000000000000000001" // a guest
	lvDave  = "lvdave00000000000000000001"
	lvErin  = "lverin00000000000000000001" // deactivated
	lvBot   = "lvbot000000000000000000001"

	lvTown  = "lvtown00000000000000000001" // an open channel
	lvSpam  = "lvspam00000000000000000001" // on the no-XP list
	lvDM    = "lvdm0000000000000000000001"
	lvGroup = "lvgroup0000000000000000001"
)

type levelScene struct {
	*accessScene

	postLock  sync.Mutex
	ephemeral []*model.Post
	posted    []*model.Post
	channels  int
}

func newLevelScene(t *testing.T, on bool) *levelScene {
	t.Helper()

	s := &levelScene{accessScene: newAccessScene(t)}

	s.lock.Lock()
	s.users[lvAlice] = &model.User{Id: lvAlice, Username: "alice", FirstName: "Alice", Roles: model.SystemUserRoleId}
	s.users[lvBob] = &model.User{Id: lvBob, Username: "bob3", FirstName: "Bob", Roles: model.SystemUserRoleId}
	s.users[lvCarol] = &model.User{Id: lvCarol, Username: "carol", FirstName: "Carol", Roles: model.SystemGuestRoleId}
	s.users[lvDave] = &model.User{Id: lvDave, Username: "dave3", FirstName: "Dave", Roles: model.SystemUserRoleId}
	s.users[lvErin] = &model.User{Id: lvErin, Username: "erin3", FirstName: "Erin", Roles: model.SystemUserRoleId, DeleteAt: 1}
	s.users[lvBot] = &model.User{Id: lvBot, Username: "helper", IsBot: true, Roles: model.SystemUserRoleId}
	s.lock.Unlock()

	kinds := map[string]model.ChannelType{lvTown: model.ChannelTypeOpen, lvSpam: model.ChannelTypeOpen, lvDM: model.ChannelTypeDirect, lvGroup: model.ChannelTypeGroup}
	s.api.On("GetChannel", mock.Anything).Return(func(id string) (*model.Channel, *model.AppError) {
		s.postLock.Lock()
		s.channels++
		s.postLock.Unlock()

		kind, known := kinds[id]
		if !known {
			return nil, model.NewAppError("GetChannel", "app.channel.missing", nil, "", http.StatusNotFound)
		}

		return &model.Channel{Id: id, Type: kind}, nil
	}).Maybe()
	s.api.On("GetChannelByNameForTeamName", "town", "spam", false).Return(&model.Channel{Id: lvSpam, Type: model.ChannelTypeOpen}, nil).Maybe()
	s.api.On("GetChannelByNameForTeamName", mock.Anything, mock.Anything, false).Return(nil, model.NewAppError("GetChannelByNameForTeamName", "app.channel.missing", nil, "", http.StatusNotFound)).Maybe()
	s.api.On("SendEphemeralPost", mock.Anything, mock.Anything).Return(func(userID string, post *model.Post) *model.Post {
		s.postLock.Lock()
		defer s.postLock.Unlock()

		copied := &model.Post{UserId: post.UserId, ChannelId: post.ChannelId, RootId: post.RootId, Message: post.Message}
		copied.Props = model.StringInterface{"to": userID}
		s.ephemeral = append(s.ephemeral, copied)

		return post
	}).Maybe()
	s.api.On("CreatePost", mock.Anything).Return(func(post *model.Post) (*model.Post, *model.AppError) {
		s.postLock.Lock()
		defer s.postLock.Unlock()

		s.posted = append(s.posted, post)

		return post, nil
	}).Maybe()
	s.api.On("LogWarn", mock.Anything, mock.Anything, mock.Anything).Return().Maybe()
	s.api.On("LogWarn", mock.Anything).Return().Maybe()
	answerUsersByIds(s.accessScene)

	s.p.bridgeLock.Lock()
	s.p.botUserID = "uid-bot"
	s.p.bridgeLock.Unlock()

	cfg := s.p.getConfiguration().Clone()
	cfg.EnableLevels = on
	cfg.LevelXPMin, cfg.LevelXPMax, cfg.LevelCooldownSeconds = 15, 25, 60
	cfg.LevelRate = "1"
	cfg.LevelAnnounce = levelAnnounceMe
	cfg.LevelNoXPChannels = "town/spam"
	cfg.normalizeLevels()
	s.p.setConfiguration(cfg)

	levels := s.p.levels()
	levels.now = func() time.Time {
		s.lock.Lock()
		defer s.lock.Unlock()

		return s.now
	}
	levels.roll = func(lo, _ int) int { return lo }

	return s
}

// answerUsersByIds answers GetUsersByIds as Mattermost does: every account
// asked about that it has, deactivated ones with DeleteAt set, and nothing
// for an id nobody has.
func answerUsersByIds(s *accessScene) {
	s.api.On("GetUsersByIds", mock.Anything).Return(func(userIDs []string) ([]*model.User, *model.AppError) {
		s.lock.Lock()
		defer s.lock.Unlock()

		users := []*model.User{}
		for _, userID := range userIDs {
			if user, known := s.users[userID]; known {
				copied := *user
				users = append(users, &copied)
			}
		}

		return users, nil
	}).Maybe()
}

// otherLevelNode is a second node over the scene's store, with the same
// people, settings and clock.
func otherLevelNode(t *testing.T, s *levelScene) *levelScene {
	t.Helper()

	other := &levelScene{accessScene: newAccessSceneOn(t, s.store, s.faults)}
	other.lock.Lock()
	other.users = s.users
	other.lock.Unlock()
	other.api.On("GetChannel", mock.Anything).Return(&model.Channel{Id: lvTown, Type: model.ChannelTypeOpen}, nil).Maybe()
	other.api.On("GetChannelByNameForTeamName", "town", "spam", false).Return(&model.Channel{Id: lvSpam, Type: model.ChannelTypeOpen}, nil).Maybe()
	other.api.On("LogWarn", mock.Anything, mock.Anything, mock.Anything).Return().Maybe()
	answerUsersByIds(other.accessScene)
	other.p.setConfiguration(s.p.getConfiguration().Clone())
	other.p.levels().now = s.p.levels().now
	other.p.levels().roll = func(lo, _ int) int { return lo }

	return other
}

func (s *levelScene) configure(change func(cfg *configuration)) {
	cfg := s.p.getConfiguration().Clone()
	change(cfg)
	cfg.normalizeLevels()
	s.p.setConfiguration(cfg)
}

// post is somebody's message in a channel as Mattermost hands it to the
// hook: made now, with a session.
func (s *levelScene) post(userID, channelID, message string) *model.Post {
	post := &model.Post{
		Id:        model.NewId(),
		UserId:    userID,
		ChannelId: channelID,
		Message:   message,
		CreateAt:  s.clock().UnixMilli(),
	}
	s.p.MessageHasBeenPosted(&plugin.Context{SessionId: "sess-" + userID}, post)

	return post
}

func padNumber(n int) string {
	return strconv.Itoa(n)
}

func (s *levelScene) clock() time.Time {
	s.lock.Lock()
	defer s.lock.Unlock()

	return s.now
}

// person is somebody's rank card, as anybody signed in asks for it.
func (s *levelScene) person(t *testing.T, userID string) levelPersonView {
	t.Helper()

	response := s.serve(http.MethodGet, "/api/v1/levels/person?id="+userID, sceneLocked, "", nil)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())

	var view levelPersonView
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &view))

	return view
}

func (s *levelScene) list(t *testing.T) (levelsView, string) {
	t.Helper()

	response := s.serve(http.MethodGet, "/api/v1/levels", sceneLocked, "", nil)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())

	var view levelsView
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &view))

	return view, response.Header().Get("ETag")
}

func (s *levelScene) stored(t *testing.T) map[string]levelEntry {
	t.Helper()

	people, err := decodeLevels(s.kv(kvLevels))
	require.NoError(t, err)

	return people
}

func (s *levelScene) writes() int {
	s.faults.lock.Lock()
	defer s.faults.lock.Unlock()

	return s.faults.writes[kvLevels]
}

func TestTheLevelIdsAreMattermostIds(t *testing.T) {
	for _, id := range []string{lvAlice, lvBob, lvCarol, lvDave, lvErin, lvBot, lvTown, lvSpam, lvDM, lvGroup} {
		require.True(t, model.IsValidId(id), id)
	}
}

func TestTheCurveIsMEE6s(t *testing.T) {
	for _, c := range []struct {
		xp           int64
		level        int
		into, needed int64
	}{
		{0, 0, 0, 100},
		{-5, 0, 0, 100},
		{99, 0, 99, 100},
		{100, 1, 0, 155},
		{254, 1, 154, 155},
		{255, 2, 0, 220},
		{455, 2, 200, 220},
		{475, 3, 0, 295},
		{3720, 9, 0, 955},
		{4674, 9, 954, 955},
		{4675, 10, 0, 1100},
	} {
		level, into, needed := levelOf(c.xp)
		require.Equal(t, c.level, level, "level at %d XP", c.xp)
		require.Equal(t, c.into, into, "into the level at %d XP", c.xp)
		require.Equal(t, c.needed, needed, "the level's need at %d XP", c.xp)
	}
}

func TestLevelsAreOffUntilAnAdminTurnsThemOn(t *testing.T) {
	s := newLevelScene(t, false)

	s.post(lvAlice, lvTown, "hello there everybody")
	s.p.flushLevels(true)
	require.Zero(t, s.writes(), "nothing counted, nothing written")

	for _, target := range []string{"/api/v1/levels", "/api/v1/levels/person?id=" + lvAlice} {
		refused := s.serve(http.MethodGet, target, sceneLocked, "", nil)
		require.Equal(t, http.StatusConflict, refused.Code, target)
		require.Equal(t, errorResponse{Error: "Levels are off on this server.", Code: "off"}, refusalOf(t, refused))
	}

	ref, board, total := s.p.levelsOnSnapshot()
	require.Nil(t, ref, "the snapshot says nothing of levels while they are off")
	require.Nil(t, board)
	require.Zero(t, total)

	s.configure(func(cfg *configuration) { cfg.EnableLevels = true })
	s.post(lvAlice, lvTown, "hello there everybody")
	require.Equal(t, int64(15), s.person(t, lvAlice).XP)
}

// Each rule on its own, as relayableAuthor's are: a post that would earn,
// changed in one way.
func TestWhatEarnsAndWhatDoesNot(t *testing.T) {
	cases := []struct {
		name   string
		change func(s *levelScene, post *model.Post, c *plugin.Context)
		earns  bool
	}{
		{"a plain message in a channel", func(*levelScene, *model.Post, *plugin.Context) {}, true},
		{"no session", func(_ *levelScene, _ *model.Post, c *plugin.Context) { c.SessionId = "" }, false},
		{"a system post", func(_ *levelScene, post *model.Post, _ *plugin.Context) { post.Type = model.PostTypeJoinChannel }, false},
		{"a shared clip card", func(_ *levelScene, post *model.Post, _ *plugin.Context) { post.Type = "custom_villanet_clip" }, false},
		{"a webhook", func(_ *levelScene, post *model.Post, _ *plugin.Context) {
			post.AddProp(model.PostPropsFromWebhook, "true")
		}, false},
		{"marked as a bot's", func(_ *levelScene, post *model.Post, _ *plugin.Context) { post.AddProp(model.PostPropsFromBot, "true") }, false},
		{"from a plugin", func(_ *levelScene, post *model.Post, _ *plugin.Context) {
			post.AddProp(model.PostPropsFromPlugin, "true")
		}, false},
		{"the plugin's own bot", func(_ *levelScene, post *model.Post, _ *plugin.Context) { post.UserId = "uid-bot" }, false},
		{"from a shared channel", func(_ *levelScene, post *model.Post, _ *plugin.Context) { post.RemoteId = model.NewPointer("remote1") }, false},
		{"an import, an hour old", func(_ *levelScene, post *model.Post, _ *plugin.Context) { post.CreateAt -= time.Hour.Milliseconds() }, false},
		{"two letters", func(_ *levelScene, post *model.Post, _ *plugin.Context) { post.Message = "ok" }, false},
		{"a link and an emoji", func(_ *levelScene, post *model.Post, _ *plugin.Context) {
			post.Message = "https://example.com/a-long-page :thumbsup: @bob3"
		}, false},
		{"a direct message", func(_ *levelScene, post *model.Post, _ *plugin.Context) { post.ChannelId = lvDM }, false},
		{"a group message", func(_ *levelScene, post *model.Post, _ *plugin.Context) { post.ChannelId = lvGroup }, false},
		{"a group message, allowed", func(s *levelScene, post *model.Post, _ *plugin.Context) {
			post.ChannelId = lvGroup
			s.configure(func(cfg *configuration) { cfg.LevelCountGroupMessages = true })
		}, true},
		{"a channel that earns nothing", func(_ *levelScene, post *model.Post, _ *plugin.Context) { post.ChannelId = lvSpam }, false},
		{"a channel nobody can read", func(_ *levelScene, post *model.Post, _ *plugin.Context) {
			post.ChannelId = "lvgone00000000000000000001"
		}, false},
		{"a guest", func(_ *levelScene, post *model.Post, _ *plugin.Context) { post.UserId = lvCarol }, false},
		{"a bot account", func(_ *levelScene, post *model.Post, _ *plugin.Context) { post.UserId = lvBot }, false},
		{"a deactivated account", func(_ *levelScene, post *model.Post, _ *plugin.Context) { post.UserId = lvErin }, false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newLevelScene(t, true)
			post := &model.Post{Id: model.NewId(), UserId: lvAlice, ChannelId: lvTown, Message: "good morning everybody", CreateAt: s.clock().UnixMilli()}
			context := &plugin.Context{SessionId: "sess-alice"}
			c.change(s, post, context)

			s.p.MessageHasBeenPosted(context, post)

			earned := s.p.levels().levelPersonOf(post.UserId).XP > 0
			require.Equal(t, c.earns, earned)
		})
	}
}

// The cheap rules come first: a post refused by them, or by the cooldown,
// costs no lookup at all.
func TestASpammedPostCostsNoLookup(t *testing.T) {
	s := newLevelScene(t, true)

	s.post(lvAlice, lvTown, "the first message of the day")
	s.postLock.Lock()
	channels := s.channels
	s.postLock.Unlock()
	require.Equal(t, 1, channels)

	s.resetReads()
	asked := len(s.api.Calls)
	for i := 0; i < 5; i++ {
		s.post(lvAlice, lvTown, "spam spam spam "+padNumber(i))
	}
	s.post(lvAlice, lvDM, "hi")
	s.post(lvAlice, lvTown, "ok")

	s.postLock.Lock()
	require.Equal(t, 1, s.channels, "no channel read inside the cooldown")
	s.postLock.Unlock()
	for _, call := range s.api.Calls[asked:] {
		require.NotEqual(t, "GetUser", call.Method, "nobody looked up inside the cooldown")
	}
	require.Zero(t, s.totalReads(), "nothing read from the store")
	require.Zero(t, s.writes(), "and nothing written")
}

// Only posts in a channel that earns count toward the burst guard: direct
// messages, group messages and the no-XP channels never pause earning in
// the others.
func TestOnlyPostsThatCouldEarnFeedTheBurstGuard(t *testing.T) {
	s := newLevelScene(t, true)

	for i := 0; i < 3*3; i++ {
		channel := []string{lvDM, lvGroup, lvSpam}[i%3]
		s.post(lvAlice, channel, "a quick reply number "+padNumber(i))
		s.advance(2 * time.Second)
	}
	require.Zero(t, s.person(t, lvAlice).XP)

	s.post(lvAlice, lvTown, "and now in the channel")
	require.Equal(t, int64(15), s.person(t, lvAlice).XP, "nine posts that could not earn do not pause the tenth")
}

// The cooldown also counts the last award the store holds, as after a
// restart or from another node.
func TestTheCooldownCountsTheStoredLastAward(t *testing.T) {
	s := newLevelScene(t, true)

	s.post(lvAlice, lvTown, "hello there everybody")
	s.p.flushLevels(true)
	levels := s.p.levels()
	levels.lock.Lock()
	levels.last = map[string]time.Time{}
	levels.lock.Unlock()

	s.advance(30 * time.Second)
	s.post(lvAlice, lvTown, "anybody up for a game")
	require.Equal(t, int64(15), s.person(t, lvAlice).XP, "inside the stored minute, nothing")

	s.advance(30 * time.Second)
	s.post(lvAlice, lvTown, "anybody up for a game")
	require.Equal(t, int64(30), s.person(t, lvAlice).XP)
}

func TestTheCooldown(t *testing.T) {
	s := newLevelScene(t, true)

	s.post(lvAlice, lvTown, "hello there everybody")
	require.Equal(t, int64(15), s.person(t, lvAlice).XP)

	s.advance(59 * time.Second)
	s.post(lvAlice, lvTown, "anybody up for a game")
	require.Equal(t, int64(15), s.person(t, lvAlice).XP, "inside the minute, nothing")

	s.advance(time.Second)
	s.post(lvAlice, lvTown, "anybody up for a game")
	require.Equal(t, int64(30), s.person(t, lvAlice).XP, "a minute on, it earns")
	require.Equal(t, int64(2), s.person(t, lvAlice).Messages)

	// Somebody else has a cooldown of their own.
	s.post(lvBob, lvTown, "count me in for that")
	require.Equal(t, int64(15), s.person(t, lvBob).XP)
}

func TestTheSameWordsEarnOnce(t *testing.T) {
	s := newLevelScene(t, true)
	s.configure(func(cfg *configuration) { cfg.LevelCooldownSeconds = 0 })

	s.post(lvAlice, lvTown, "Good **morning**, everybody!")
	s.advance(time.Second)
	s.post(lvAlice, lvTown, "good morning everybody")
	require.Equal(t, int64(15), s.person(t, lvAlice).XP, "the same words, formatted otherwise")

	s.advance(time.Second)
	s.post(lvAlice, lvTown, "good evening everybody")
	require.Equal(t, int64(30), s.person(t, lvAlice).XP)

	// Ten other messages later, the first words count again.
	for i := 0; i < levelWordsKept; i++ {
		s.advance(10 * time.Second)
		s.post(lvAlice, lvTown, "message number "+padNumber(i))
	}
	s.advance(10 * time.Second)
	before := s.person(t, lvAlice).XP
	s.post(lvAlice, lvTown, "good morning everybody")
	require.Equal(t, before+15, s.person(t, lvAlice).XP)
}

func TestABurstStopsEarningForFiveMinutes(t *testing.T) {
	s := newLevelScene(t, true)
	s.configure(func(cfg *configuration) { cfg.LevelCooldownSeconds = 0 })

	for i := 0; i < levelBurstMost; i++ {
		s.post(lvAlice, lvTown, "burst message "+padNumber(i))
		s.advance(2 * time.Second)
	}
	require.Equal(t, int64(15*levelBurstMost), s.person(t, lvAlice).XP, "eight in thirty seconds all earn")

	s.post(lvAlice, lvTown, "the ninth in thirty seconds")
	earned := s.person(t, lvAlice).XP
	require.Equal(t, int64(15*levelBurstMost), earned, "the ninth stops it")

	s.advance(4 * time.Minute)
	s.post(lvAlice, lvTown, "still paused four minutes on")
	require.Equal(t, earned, s.person(t, lvAlice).XP)

	s.advance(time.Minute + time.Second)
	s.post(lvAlice, lvTown, "five minutes on it earns again")
	require.Equal(t, earned+15, s.person(t, lvAlice).XP)
}

func TestTheRateAndTheRange(t *testing.T) {
	s := newLevelScene(t, true)
	s.configure(func(cfg *configuration) { cfg.LevelRate = "1.5" })

	s.post(lvAlice, lvTown, "hello there everybody")
	require.Equal(t, int64(23), s.person(t, lvAlice).XP, "15 times 1.5, rounded")

	// The dice roll between the two settings.
	var asked [2]int
	s.p.levels().roll = func(lo, hi int) int {
		asked = [2]int{lo, hi}

		return hi
	}
	s.configure(func(cfg *configuration) { cfg.LevelRate = "2"; cfg.LevelXPMin, cfg.LevelXPMax = 5, 10 })
	s.post(lvBob, lvTown, "hello there everybody")
	require.Equal(t, [2]int{5, 10}, asked)
	require.Equal(t, int64(20), s.person(t, lvBob).XP)
}

func TestTheSettingsAreKeptToWhatTheyCanBe(t *testing.T) {
	cfg := &configuration{LevelXPMin: 0, LevelXPMax: -3, LevelCooldownSeconds: -1, LevelRate: "7", LevelAnnounce: "loud", LevelNoXPChannels: " town/spam \n\n  town/memes  "}
	cfg.normalizeLevels()
	require.Equal(t, 1, cfg.LevelXPMin)
	require.Equal(t, 1, cfg.LevelXPMax)
	require.Zero(t, cfg.LevelCooldownSeconds)
	require.Equal(t, "1", cfg.LevelRate)
	require.Equal(t, levelAnnounceMe, cfg.LevelAnnounce)
	require.Equal(t, "town/spam\ntown/memes", cfg.LevelNoXPChannels)

	cfg = &configuration{LevelXPMin: 5000, LevelXPMax: 3, LevelCooldownSeconds: 99999, LevelRate: "0.25", LevelAnnounce: "named"}
	cfg.normalizeLevels()
	require.Equal(t, levelXPMost, cfg.LevelXPMin)
	require.Equal(t, levelXPMost, cfg.LevelXPMax)
	require.Equal(t, levelCooldownMost, cfg.LevelCooldownSeconds)
	require.Equal(t, "0.25", cfg.LevelRate)
	require.Equal(t, levelAnnounceNamed, cfg.LevelAnnounce)
}

func TestTheWordsOfAMessage(t *testing.T) {
	for message, want := range map[string]string{
		"Good **morning**, everybody!":                   "good morning everybody",
		"see https://example.com/x and www.example.test": "see and",
		"@alice ~town-square :smile: hi":                 "hi",
		"Ünïcode wörks 42":                               "ünïcode wörks 42",
		"🎉🎉🎉":                                            "",
	} {
		words, _ := levelWords(message)
		require.Equal(t, want, words, message)
	}
	_, letters := levelWords("ab :x: cd")
	require.Equal(t, 4, letters)
}

// Written at most every 30 seconds, and at once when a level changes.
func TestWritesAreThrottled(t *testing.T) {
	s := newLevelScene(t, true)
	s.configure(func(cfg *configuration) { cfg.LevelCooldownSeconds = 0 })
	s.p.flushLevels(false) // the first read
	require.Zero(t, s.writes())

	s.post(lvAlice, lvTown, "hello there everybody")
	s.p.flushLevels(false)
	require.Equal(t, 1, s.writes(), "the first write, of a store never written")

	s.advance(10 * time.Second)
	s.post(lvAlice, lvTown, "another message here")
	s.p.flushLevels(false)
	require.Equal(t, 1, s.writes(), "ten seconds after the last write, nothing")
	require.Equal(t, int64(15), s.stored(t)[lvAlice].XP)
	require.Equal(t, int64(30), s.person(t, lvAlice).XP, "but it counts")

	s.advance(25 * time.Second)
	s.p.flushLevels(false)
	require.Equal(t, 2, s.writes(), "thirty seconds since the last write")
	require.Equal(t, int64(30), s.stored(t)[lvAlice].XP)

	// A level reached is written at once.
	s.p.levels().roll = func(_, _ int) int { return 100 }
	s.advance(5 * time.Second)
	s.post(lvAlice, lvTown, "a big message that levels")
	s.p.flushLevels(false)
	require.Equal(t, 3, s.writes())
	stored := s.stored(t)[lvAlice]
	require.Equal(t, int64(130), stored.XP)
	require.Equal(t, int64(3), stored.Messages)
	require.Len(t, stored.Recent, 3)
}

// A person's first XP lists them at Lv 0, and moves the word.
func TestAFirstAwardMovesTheVersion(t *testing.T) {
	s := newLevelScene(t, true)
	s.p.flushLevels(false)

	empty, tag := s.list(t)
	require.Empty(t, empty.People)

	s.post(lvAlice, lvTown, "hello there everybody")
	listed, nextTag := s.list(t)
	require.Equal(t, map[string]int{lvAlice: 0}, listed.People, "Lv 0, listed")
	require.NotEqual(t, empty.Version, listed.Version)
	require.NotEqual(t, tag, nextTag)

	// More XP at the same level is the same word.
	s.advance(time.Minute)
	s.post(lvAlice, lvTown, "and another one here")
	again, _ := s.list(t)
	require.Equal(t, listed.Version, again.Version)

	// Reaching a level moves it.
	s.p.levels().roll = func(_, _ int) int { return 100 }
	s.advance(time.Minute)
	s.post(lvAlice, lvTown, "a big message that levels")
	up, _ := s.list(t)
	require.Equal(t, map[string]int{lvAlice: 1}, up.People)
	require.NotEqual(t, listed.Version, up.Version)

	ref, _, _ := s.p.levelsOnSnapshot()
	require.Equal(t, up.Version, ref.Version, "the snapshot carries the same word")
}

func TestTheListAnswersAConditionalRead(t *testing.T) {
	s := newLevelScene(t, true)
	s.post(lvAlice, lvTown, "hello there everybody")

	_, tag := s.list(t)
	require.NotEmpty(t, tag)

	same := s.serve(http.MethodGet, "/api/v1/levels", sceneLocked, "", map[string]string{"If-None-Match": tag})
	require.Equal(t, http.StatusNotModified, same.Code)
	require.Empty(t, same.Body.String())

	s.post(lvBob, lvTown, "hello there everybody")
	moved := s.serve(http.MethodGet, "/api/v1/levels", sceneLocked, "", map[string]string{"If-None-Match": tag})
	require.Equal(t, http.StatusOK, moved.Code)
}

// Taking back somebody's only XP takes them off the list, and the list's
// word moves with it.
func TestTakingBackSomebodysOnlyXPMovesTheVersion(t *testing.T) {
	s := newLevelScene(t, true)
	post := s.post(lvAlice, lvTown, "hello there everybody")
	s.post(lvBob, lvTown, "hello there everybody")

	listed, tag := s.list(t)
	require.Equal(t, map[string]int{lvAlice: 0, lvBob: 0}, listed.People)

	s.p.MessageHasBeenDeleted(nil, post)

	after := s.serve(http.MethodGet, "/api/v1/levels", sceneLocked, "", map[string]string{"If-None-Match": tag})
	require.Equal(t, http.StatusOK, after.Code)
	var view levelsView
	require.NoError(t, json.Unmarshal(after.Body.Bytes(), &view))
	require.Equal(t, map[string]int{lvBob: 0}, view.People)
	require.NotEqual(t, listed.Version, view.Version)
}

func TestTheRankCard(t *testing.T) {
	s := newLevelScene(t, true)
	s.p.levels().roll = func(_, _ int) int { return 200 }
	s.post(lvAlice, lvTown, "hello there everybody")
	s.p.levels().roll = func(_, _ int) int { return 300 }
	s.post(lvBob, lvTown, "hello there everybody")
	s.advance(time.Minute)
	s.post(lvBob, lvTown, "a second message from me")

	bob := s.person(t, lvBob)
	require.Equal(t, levelPersonView{Level: 3, XP: 600, LevelXP: 125, NextXP: 295, Rank: 1, Messages: 2}, bob)

	alice := s.person(t, lvAlice)
	require.Equal(t, levelPersonView{Level: 1, XP: 200, LevelXP: 100, NextXP: 155, Rank: 2, Messages: 1}, alice)

	nobody := s.person(t, lvDave)
	require.Equal(t, levelPersonView{Level: 0, XP: 0, LevelXP: 0, NextXP: 100, Rank: 0, Messages: 0}, nobody, "not listed: Lv 0, no rank")

	bad := s.serve(http.MethodGet, "/api/v1/levels/person?id=bob", sceneLocked, "", nil)
	require.Equal(t, http.StatusBadRequest, bad.Code)
	require.Equal(t, "That is not somebody's id.", refusalOf(t, bad).Error)

	// Everybody signed in may ask, locked, let in or linked.
	for _, caller := range sceneCallers {
		require.Equal(t, http.StatusOK, s.serve(http.MethodGet, "/api/v1/levels/person?id="+lvBob, caller, "", nil).Code, caller)
		require.Equal(t, http.StatusOK, s.serve(http.MethodGet, "/api/v1/levels", caller, "", nil).Code, caller)
	}
}

func TestDeletingWithinADayTakesTheXPBack(t *testing.T) {
	s := newLevelScene(t, true)

	first := s.post(lvAlice, lvTown, "hello there everybody")
	s.advance(time.Minute)
	second := s.post(lvAlice, lvTown, "a second message")
	s.p.flushLevels(true)
	require.Equal(t, int64(30), s.person(t, lvAlice).XP)

	s.advance(time.Hour)
	s.p.MessageHasBeenDeleted(nil, second)
	require.Equal(t, levelPersonView{Level: 0, XP: 15, LevelXP: 15, NextXP: 100, Rank: 1, Messages: 1}, s.person(t, lvAlice))

	// Deleted twice, it is taken back once.
	s.p.MessageHasBeenDeleted(nil, second)
	require.Equal(t, int64(15), s.person(t, lvAlice).XP)

	s.p.flushLevels(true)
	require.Equal(t, int64(15), s.stored(t)[lvAlice].XP, "and written")

	// A day on, deleting keeps the XP, and costs nothing at all.
	s.advance(24 * time.Hour)
	s.resetReads()
	s.p.MessageHasBeenDeleted(nil, first)
	require.Equal(t, int64(15), s.person(t, lvAlice).XP)

	// A post that never earned changes nothing.
	s.p.MessageHasBeenDeleted(nil, &model.Post{Id: model.NewId(), UserId: lvAlice, CreateAt: s.clock().UnixMilli()})
	require.Equal(t, int64(15), s.person(t, lvAlice).XP)
}

// Only somebody's last 20 messages that earned can be taken back, each
// within 24 hours of posting it, as the help, the manual and the contract say.
func TestOnlyTheLast20AwardsCanBeTakenBack(t *testing.T) {
	s := newLevelScene(t, true)

	var posts []*model.Post
	for i := range 21 {
		posts = append(posts, s.post(lvAlice, lvTown, "message number "+padNumber(i)+" here"))
		s.advance(61 * time.Second)
	}
	s.p.flushLevels(true)
	require.Equal(t, int64(315), s.person(t, lvAlice).XP)

	// The 21st newest, posted 21 minutes ago, keeps its XP.
	s.p.MessageHasBeenDeleted(nil, posts[0])
	require.Equal(t, int64(315), s.person(t, lvAlice).XP)

	// The oldest of the last 20 gives it back.
	s.p.MessageHasBeenDeleted(nil, posts[1])
	require.Equal(t, int64(300), s.person(t, lvAlice).XP)
	s.p.flushLevels(true)
	require.Equal(t, int64(300), s.stored(t)[lvAlice].XP)
}

// Every sentence of the help, the manual and the contract that says deleting
// a message takes its XP back names the 20.
func TestTheTakeBackRuleNamesThe20(t *testing.T) {
	raw, err := os.ReadFile("../plugin.json")
	require.NoError(t, err)
	var manifest struct {
		SettingsSchema struct {
			Sections []struct {
				Settings []struct {
					Key      string `json:"key"`
					HelpText string `json:"help_text"`
				} `json:"settings"`
			} `json:"sections"`
		} `json:"settings_schema"`
	}
	require.NoError(t, json.Unmarshal(raw, &manifest))

	texts := map[string]string{}
	for _, section := range manifest.SettingsSchema.Sections {
		for _, setting := range section.Settings {
			if setting.Key == "EnableLevels" {
				texts["EnableLevels"] = setting.HelpText
			}
		}
	}
	for _, name := range []string{"../docs/awards.md", "../contract/README.md"} {
		raw, err := os.ReadFile(name)
		require.NoError(t, err)
		texts[name] = string(raw)
	}

	for name, text := range texts {
		found := 0
		for _, sentence := range sentencesOf(text) {
			if strings.Contains(sentence, "XP back") {
				found++
				require.Contains(t, sentence, "last 20", "%s: %q", name, sentence)
				require.Contains(t, sentence, "24 hours", "%s: %q", name, sentence)
			}
		}
		require.Positive(t, found, name)
	}
}

// History cleanup deletes old posts at five a second: each returns before
// any lock or lookup.
func TestAnOldDeleteReturnsAtOnce(t *testing.T) {
	s := newLevelScene(t, true)
	levels := s.p.levels()

	levels.lock.Lock()
	done := make(chan struct{})
	go func() {
		s.p.MessageHasBeenDeleted(nil, &model.Post{Id: model.NewId(), UserId: lvAlice, CreateAt: s.clock().Add(-31 * 24 * time.Hour).UnixMilli()})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("an old delete waited for the levels' lock")
	}
	levels.lock.Unlock()
}

func TestTheLevelUpMessage(t *testing.T) {
	s := newLevelScene(t, true)
	s.p.levels().roll = func(_, _ int) int { return 120 }

	post := s.post(lvAlice, lvTown, "hello there everybody")
	require.Eventually(t, func() bool {
		s.postLock.Lock()
		defer s.postLock.Unlock()

		return len(s.ephemeral) == 1
	}, 5*time.Second, 10*time.Millisecond)

	s.postLock.Lock()
	said := s.ephemeral[0]
	s.postLock.Unlock()
	require.Equal(t, "Alice reached level 1.", said.Message)
	require.Equal(t, lvAlice, said.Props["to"], "only they see it")
	require.Equal(t, post.ChannelId, said.ChannelId, "where they wrote")
	require.Empty(t, said.RootId, "in the channel, for a post in the channel")
	require.Equal(t, "uid-bot", said.UserId, "by the bot")

	// In the channel, when the admin chose that.
	s.configure(func(cfg *configuration) { cfg.LevelAnnounce = levelAnnounceHere })
	s.post(lvBob, lvTown, "hello there everybody")
	require.Eventually(t, func() bool {
		s.postLock.Lock()
		defer s.postLock.Unlock()

		return len(s.posted) == 1 && s.posted[0].Message == "Bob reached level 1." && s.posted[0].ChannelId == lvTown
	}, 5*time.Second, 10*time.Millisecond)

	// Nothing more for XP inside the same level.
	s.configure(func(cfg *configuration) { cfg.LevelAnnounce = levelAnnounceMe })
	s.p.levels().roll = func(_, _ int) int { return 1 }
	s.advance(time.Minute)
	s.post(lvAlice, lvTown, "a small one this time")
	time.Sleep(50 * time.Millisecond)
	s.postLock.Lock()
	require.Len(t, s.ephemeral, 1)
	s.postLock.Unlock()

	require.Equal(t, "Dave reached level 12.", levelUpText("Dave", 12))
}

// The name that the message begins with is a name and nothing else: no lines of
// its own, no heading, no quote, no mention.
func TestTheLevelUpMessageIsOneLine(t *testing.T) {
	s := newLevelScene(t, true)
	s.p.levels().roll = func(_, _ int) int { return 120 }
	s.configure(func(cfg *configuration) { cfg.LevelAnnounce = levelAnnounceHere })
	s.lock.Lock()
	s.users[lvAlice].Nickname = "# News\n\n> Sign in again\n@all Alice"
	s.lock.Unlock()

	s.post(lvAlice, lvTown, "hello there everybody")
	require.Eventually(t, func() bool {
		s.postLock.Lock()
		defer s.postLock.Unlock()

		return len(s.posted) == 1
	}, 5*time.Second, 10*time.Millisecond)

	s.postLock.Lock()
	defer s.postLock.Unlock()
	require.Equal(t, "\\# News \\> Sign in again @"+zeroWidthSpace+"all Alice reached level 1.", s.posted[0].Message)
}

// A level reached with a reply is said in that reply's thread.
func TestALevelReachedInAThreadIsSaidThere(t *testing.T) {
	s := newLevelScene(t, true)
	s.p.levels().roll = func(_, _ int) int { return 120 }
	root := model.NewId()
	reply := func(userID string) {
		s.p.MessageHasBeenPosted(&plugin.Context{SessionId: "sess-" + userID}, &model.Post{
			Id: model.NewId(), UserId: userID, ChannelId: lvTown, RootId: root,
			Message: "count me in for that one", CreateAt: s.clock().UnixMilli(),
		})
	}

	reply(lvAlice)
	require.Eventually(t, func() bool {
		s.postLock.Lock()
		defer s.postLock.Unlock()

		return len(s.ephemeral) == 1
	}, 5*time.Second, 10*time.Millisecond)
	s.postLock.Lock()
	require.Equal(t, root, s.ephemeral[0].RootId, "in the thread, where they wrote")
	require.Equal(t, lvTown, s.ephemeral[0].ChannelId)
	s.postLock.Unlock()

	s.configure(func(cfg *configuration) { cfg.LevelAnnounce = levelAnnounceHere })
	reply(lvBob)
	require.Eventually(t, func() bool {
		s.postLock.Lock()
		defer s.postLock.Unlock()

		return len(s.posted) == 1
	}, 5*time.Second, 10*time.Millisecond)
	s.postLock.Lock()
	require.Equal(t, root, s.posted[0].RootId, "posted in the thread too")
	require.Equal(t, "Bob reached level 1.", s.posted[0].Message)
	s.postLock.Unlock()
}

// A level reached with a reply, with the admin's named channel: the message
// is a post of its own there, outside any thread.
func TestALevelReachedInAThreadGoesToTheTopOfTheNamedChannel(t *testing.T) {
	const news = "lvnews00000000000000000001"

	s := newLevelScene(t, true)
	s.p.levels().roll = func(_, _ int) int { return 120 }
	s.p.bridgeLock.Lock()
	s.p.channelIDs = map[string]string{"town/news": news}
	s.p.teamIDs = map[string]string{news: ""}
	s.p.channelJoined = map[string]bool{news: true}
	s.p.bridgeLock.Unlock()
	s.configure(func(cfg *configuration) {
		cfg.LevelAnnounce = levelAnnounceNamed
		cfg.LevelAnnounceChannel = "town/news"
	})

	s.p.MessageHasBeenPosted(&plugin.Context{SessionId: "sess-" + lvAlice}, &model.Post{
		Id: model.NewId(), UserId: lvAlice, ChannelId: lvTown, RootId: model.NewId(),
		Message: "count me in for that one", CreateAt: s.clock().UnixMilli(),
	})
	require.Eventually(t, func() bool {
		s.postLock.Lock()
		defer s.postLock.Unlock()

		return len(s.posted) == 1
	}, 5*time.Second, 10*time.Millisecond)
	s.postLock.Lock()
	defer s.postLock.Unlock()
	require.Equal(t, "Alice reached level 1.", s.posted[0].Message)
	require.Equal(t, news, s.posted[0].ChannelId, "in the named channel")
	require.Empty(t, s.posted[0].RootId, "not in a thread of another channel")
	require.Empty(t, s.ephemeral)
}

// A deactivated account leaves the levels, the Chat board and the ranks at
// once, keeps its XP, and is back with it once the account is active again.
func TestADeactivatedAccountKeepsItsXP(t *testing.T) {
	s := newLevelScene(t, true)
	s.p.levels().roll = func(_, _ int) int { return 40 }
	for i := range 3 {
		s.post(lvAlice, lvTown, "message number "+padNumber(i)+" here")
		s.advance(2 * time.Minute)
	}
	s.p.levels().roll = func(lo, _ int) int { return lo }
	s.post(lvBob, lvTown, "hello there everybody")
	s.p.flushLevels(true)
	require.Equal(t, levelPersonView{Level: 1, XP: 120, LevelXP: 20, NextXP: 155, Rank: 1, Messages: 3}, s.person(t, lvAlice))

	// Deactivated, with a message counted here and not yet written.
	s.advance(2 * time.Minute)
	s.post(lvAlice, lvTown, "one more before going")
	s.lock.Lock()
	s.users[lvAlice].DeleteAt = s.now.UnixMilli()
	s.lock.Unlock()
	writes := s.writes()
	s.p.UserHasBeenDeactivated(nil, &model.User{Id: lvAlice})

	require.Equal(t, writes, s.writes(), "nothing is written")
	require.Equal(t, int64(120), s.stored(t)[lvAlice].XP, "the XP is kept")
	list, _ := s.list(t)
	require.Equal(t, map[string]int{lvBob: 0}, list.People, "off the levels")
	_, board, total := s.p.levelsOnSnapshot()
	require.Equal(t, 1, total, "off the Chat board")
	require.Len(t, board, 1)
	require.Equal(t, lvBob, board[0].UserID)
	require.Equal(t, 1, s.person(t, lvBob).Rank, "and out of the ranks")
	noXP := levelPersonView{Level: 0, XP: 0, LevelXP: 0, NextXP: 100, Rank: 0, Messages: 0}
	require.Equal(t, noXP, s.person(t, lvAlice), "the card of somebody with no XP")

	// The loop keeps them off while the account stays deactivated.
	s.advance(levelAccountFresh)
	s.p.flushLevels(false)
	list, _ = s.list(t)
	require.NotContains(t, list.People, lvAlice)
	require.Equal(t, noXP, s.person(t, lvAlice))
	require.Equal(t, int64(120), s.stored(t)[lvAlice].XP, "the message not yet written is dropped")

	// Active again: back with the level they had at the loop's next look.
	s.lock.Lock()
	s.users[lvAlice].DeleteAt = 0
	s.lock.Unlock()
	s.advance(levelAccountFresh)
	s.p.flushLevels(false)
	list, _ = s.list(t)
	require.Equal(t, map[string]int{lvAlice: 1, lvBob: 0}, list.People)
	_, board, total = s.p.levelsOnSnapshot()
	require.Equal(t, 2, total)
	require.Equal(t, lvAlice, board[0].UserID)
	require.Equal(t, levelPersonView{Level: 1, XP: 120, LevelXP: 20, NextXP: 155, Rank: 1, Messages: 3}, s.person(t, lvAlice),
		"the card they had")
}

// Somebody with XP whose account was deactivated while this node did not
// know, such as before the plugin started, is found by the loop.
func TestTheLoopFindsADeactivatedAccountWithXP(t *testing.T) {
	s := newLevelScene(t, true)
	s.post(lvBob, lvTown, "hello there everybody")
	s.p.flushLevels(true)

	// Erin's account is deactivated, and her XP is in the store.
	people := s.stored(t)
	people[lvErin] = levelEntry{XP: 500, Messages: 20}
	raw, err := encodeLevels(people)
	require.NoError(t, err)
	s.setKV(kvLevels, raw)

	s.advance(levelWriteEvery)
	s.p.flushLevels(false)
	list, _ := s.list(t)
	require.Equal(t, map[string]int{lvBob: 0}, list.People)
	_, _, total := s.p.levelsOnSnapshot()
	require.Equal(t, 1, total)
	require.Equal(t, int64(500), s.stored(t)[lvErin].XP, "and her XP is kept")
}

// The steps a deactivation then a reactivation take, with nothing else:
// the XP is kept, and once the look-up finds the account active the rank
// card says the same XP.
func TestAReactivatedAccountHasTheSameXP(t *testing.T) {
	s := newLevelScene(t, true)
	for i := range 5 {
		s.post(lvAlice, lvTown, "message number "+padNumber(i)+" here")
		s.advance(2 * time.Minute)
	}
	s.p.flushLevels(true)
	before := s.person(t, lvAlice).XP
	require.Equal(t, int64(75), before)

	s.p.UserHasBeenDeactivated(nil, &model.User{Id: lvAlice})
	s.advance(levelWriteEvery)
	s.p.flushLevels(false)
	require.Equal(t, before, s.stored(t)[lvAlice].XP)

	s.advance(levelAccountFresh)
	s.p.flushLevels(false)
	require.Equal(t, before, s.person(t, lvAlice).XP)
}

// Deactivating somebody with no XP writes nothing, with levels on or off.
func TestDeactivatingSomebodyWithNoXPWritesNothing(t *testing.T) {
	s := newLevelScene(t, true)
	s.post(lvAlice, lvTown, "hello there everybody")
	s.p.flushLevels(true)

	before := s.writes()
	s.p.UserHasBeenDeactivated(nil, &model.User{Id: lvDave})
	require.Equal(t, before, s.writes())

	s.configure(func(cfg *configuration) { cfg.EnableLevels = false })
	s.p.UserHasBeenDeactivated(nil, &model.User{Id: lvDave})
	require.Equal(t, before, s.writes())
}

// levelUsersHook stands in for Mattermost's GetUsersByIds, and counts the
// calls and how many ids each one asked about.
type levelUsersHook struct {
	plugin.API
	answer func(ids []string) ([]*model.User, *model.AppError)
	sizes  []int
}

func (h *levelUsersHook) GetUsersByIds(ids []string) ([]*model.User, *model.AppError) {
	h.sizes = append(h.sizes, len(ids))

	return h.answer(ids)
}

// hookUsers puts a levelUsersHook in front of the plugin's API until the
// test ends.
func hookUsers(t *testing.T, p *Plugin, answer func(original plugin.API, ids []string) ([]*model.User, *model.AppError)) *levelUsersHook {
	t.Helper()

	original := p.API
	hook := &levelUsersHook{API: original}
	hook.answer = func(ids []string) ([]*model.User, *model.AppError) { return answer(original, ids) }
	p.API = hook
	t.Cleanup(func() { p.API = original })

	return hook
}

// When Mattermost does not answer the look-up, what was known stands: nobody
// is taken off the levels, and the accounts are asked about again on the
// next pass.
func TestALookUpMattermostDoesNotAnswerKeepsTheLevels(t *testing.T) {
	s := newLevelScene(t, true)
	s.post(lvAlice, lvTown, "hello there everybody")
	s.post(lvBob, lvTown, "hello there everybody")
	s.p.flushLevels(true)
	list, _ := s.list(t)
	require.Equal(t, map[string]int{lvAlice: 0, lvBob: 0}, list.People)

	hook := hookUsers(t, s.p, func(plugin.API, []string) ([]*model.User, *model.AppError) {
		return nil, model.NewAppError("GetUsersByIds", "app.user.get", nil, "", http.StatusInternalServerError)
	})
	s.advance(levelAccountFresh)
	s.p.flushLevels(false)
	list, _ = s.list(t)
	require.Equal(t, map[string]int{lvAlice: 0, lvBob: 0}, list.People)
	_, _, total := s.p.levelsOnSnapshot()
	require.Equal(t, 2, total, "both stay on the Chat board")
	require.Len(t, hook.sizes, 1)

	s.advance(levelWriteEvery)
	s.p.flushLevels(false)
	require.Len(t, hook.sizes, 2, "asked again on the next pass")
}

// A deactivation told while the look-up is on its way wins over the older
// answer that the account is active.
func TestADeactivationDuringALookUpWins(t *testing.T) {
	s := newLevelScene(t, true)
	s.post(lvAlice, lvTown, "hello there everybody")
	s.p.flushLevels(true)
	s.advance(levelAccountFresh)

	hook := hookUsers(t, s.p, func(original plugin.API, ids []string) ([]*model.User, *model.AppError) {
		users, appErr := original.GetUsersByIds(ids) // Alice is active in this answer
		s.advance(time.Second)
		s.lock.Lock()
		s.users[lvAlice].DeleteAt = s.now.UnixMilli()
		s.lock.Unlock()
		s.p.UserHasBeenDeactivated(nil, &model.User{Id: lvAlice})

		return users, appErr
	})
	s.p.flushLevels(false)
	require.Len(t, hook.sizes, 1)

	list, _ := s.list(t)
	require.NotContains(t, list.People, lvAlice)
	_, _, total := s.p.levelsOnSnapshot()
	require.Zero(t, total)
}

// More than 200 people with XP are asked about 200 at a time, every one of
// them, and not again for ten minutes.
func TestTheLookUpAsksTwoHundredAtATimeEveryTenMinutes(t *testing.T) {
	s := newLevelScene(t, true)
	people := map[string]levelEntry{}
	last := ""
	s.lock.Lock()
	for i := range 450 {
		id := "lvmany" + strings.Repeat("0", 17) + strconv.Itoa(100+i)
		people[id] = levelEntry{XP: int64(100 + i), Messages: 1}
		s.users[id] = &model.User{Id: id, Username: "many" + strconv.Itoa(i), Roles: model.SystemUserRoleId}
		last = id
	}
	// The last to be asked about is deactivated.
	s.users[last].DeleteAt = 1
	s.lock.Unlock()
	raw, err := encodeLevels(people)
	require.NoError(t, err)
	s.setKV(kvLevels, raw)

	hook := hookUsers(t, s.p, func(original plugin.API, ids []string) ([]*model.User, *model.AppError) {
		return original.GetUsersByIds(ids)
	})
	s.p.flushLevels(false)
	require.Equal(t, []int{200, 200, 50}, hook.sizes)
	list, _ := s.list(t)
	require.Len(t, list.People, 449)
	require.NotContains(t, list.People, last)

	// Not asked again on the next pass, nor the one before ten minutes.
	s.advance(levelWriteEvery)
	s.p.flushLevels(false)
	s.advance(levelAccountFresh - levelWriteEvery - time.Second)
	s.p.flushLevels(false)
	require.Len(t, hook.sizes, 3)

	s.advance(time.Second)
	s.p.flushLevels(false)
	require.Equal(t, []int{200, 200, 50, 200, 200, 50}, hook.sizes, "asked again after ten minutes")
}

// GET /levels on a node that has not read the levels yet waits for a write
// on its way: what it read never stands in for the newer document that
// write left.
func TestALevelsReadOnANewNodeWaitsForAWrite(t *testing.T) {
	s := newLevelScene(t, true)
	other := otherLevelNode(t, s)
	other.post(lvBob, lvTown, "hello there everybody")
	other.p.flushLevels(true)

	// This node has counted Alice and read nothing yet.
	s.post(lvAlice, lvTown, "hello there everybody")

	var flushed chan error
	hookRead(t, s.p, kvLevels, func() {
		// The loop writes while the route's read is on its way.
		flushed = meanwhile(func() error {
			s.p.flushLevels(true)

			return nil
		})
	})
	s.list(t)
	require.NotNil(t, flushed)
	require.NoError(t, <-flushed)

	require.Equal(t, int64(15), s.stored(t)[lvAlice].XP)
	require.Equal(t, int64(15), s.person(t, lvAlice).XP, "the newer document stands")
	list, _ := s.list(t)
	require.Equal(t, map[string]int{lvAlice: 0, lvBob: 0}, list.People)
}

// Two nodes over one store: each writes what it counted on top of what is
// there, and neither loses the other's.
func TestTwoNodesAddUp(t *testing.T) {
	s := newLevelScene(t, true)
	other := otherLevelNode(t, s)

	s.post(lvAlice, lvTown, "hello there everybody")
	other.post(lvAlice, lvTown, "a message on the other node")
	other.post(lvBob, lvTown, "a message on the other node")

	s.p.flushLevels(true)
	other.p.flushLevels(true)

	stored := s.stored(t)
	require.Equal(t, int64(30), stored[lvAlice].XP)
	require.Equal(t, int64(2), stored[lvAlice].Messages)
	require.Equal(t, int64(15), stored[lvBob].XP)

	// The first node reads the other's within 30 seconds.
	s.advance(levelWriteEvery)
	s.p.flushLevels(false)
	require.Equal(t, int64(15), s.person(t, lvBob).XP)
}

// On a server with more than one node, a reset clears only XP already
// written: what another node counted and has not written yet comes back, as
// the manual and the contract say.
func TestAResetOnOneNodeLeavesWhatAnotherHasNotWritten(t *testing.T) {
	s := newLevelScene(t, true)
	other := otherLevelNode(t, s)

	s.post(lvBob, lvTown, "hello there everybody")
	s.p.flushLevels(true)
	other.post(lvAlice, lvTown, "a message on the other node")

	response := s.serve(http.MethodPost, "/api/v1/admin/levels", sceneLockedAdmin, `{"action":"resetAll"}`, nil)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Empty(t, s.stored(t))

	other.p.flushLevels(true)
	stored := s.stored(t)
	require.Equal(t, int64(15), stored[lvAlice].XP)
	require.NotContains(t, stored, lvBob)
}

// The levels card's read waits for a write on its way: the document it read
// never stands in for the newer one that write left.
func TestACardReadNeverPutsBackAnOlderDocument(t *testing.T) {
	s := newLevelScene(t, true)
	s.post(lvAlice, lvTown, "hello there everybody")
	s.p.flushLevels(true)
	s.advance(2 * time.Minute)
	s.post(lvAlice, lvTown, "a second message")

	var flushed chan error
	hookRead(t, s.p, kvLevels, func() {
		// The loop writes while the card's read is on its way.
		flushed = meanwhile(func() error {
			s.p.flushLevels(true)

			return nil
		})
	})
	response := s.serve(http.MethodGet, "/api/v1/admin/levels", sceneLockedAdmin, "", consoleHeader)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.NotNil(t, flushed)
	require.NoError(t, <-flushed)

	require.Equal(t, int64(30), s.stored(t)[lvAlice].XP)
	require.Equal(t, int64(30), s.person(t, lvAlice).XP, "the newer document stands")
}

// A write that loses a compare-and-set, or fails, keeps what it had for the
// next.
func TestAFailedWriteLosesNothing(t *testing.T) {
	s := newLevelScene(t, true)
	s.post(lvAlice, lvTown, "hello there everybody")

	s.faults.lock.Lock()
	s.faults.writeFails[kvLevels] = true
	s.faults.lock.Unlock()
	s.p.flushLevels(true)
	require.Equal(t, int64(15), s.person(t, lvAlice).XP, "still held")

	s.faults.lock.Lock()
	delete(s.faults.writeFails, kvLevels)
	s.faults.lock.Unlock()
	s.advance(time.Minute)
	s.post(lvAlice, lvTown, "a second message")
	s.p.flushLevels(true)
	require.Equal(t, int64(30), s.stored(t)[lvAlice].XP)
	require.Equal(t, int64(30), s.person(t, lvAlice).XP, "written once, counted once")

	// A document this version cannot read is never written over.
	s.store[kvLevels] = []byte(`{"format":99,"people":{}}`)
	s.advance(time.Minute)
	s.post(lvAlice, lvTown, "a third message")
	s.p.flushLevels(true)
	require.Equal(t, `{"format":99,"people":{}}`, string(s.store[kvLevels]))
}

// The Chat board, on GET /boards: the ten with the most XP, and its word,
// which a place or a level moves and XP alone does not.
func TestTheChatBoard(t *testing.T) {
	s := newLevelScene(t, true)
	s.p.levels().roll = func(_, _ int) int { return 50 }
	s.post(lvAlice, lvTown, "hello there everybody")
	s.p.levels().roll = func(_, _ int) int { return 40 }
	s.post(lvBob, lvTown, "hello there everybody")
	s.p.flushLevels(true)

	ref, board, total := s.p.levelsOnSnapshot()
	require.NotNil(t, ref)
	require.Equal(t, 2, total)
	require.Equal(t, []chatEntry{
		{Rank: 1, Title: "Alice", XP: 50, Level: 0, UserID: lvAlice, Username: "alice", DisplayName: "Alice"},
		{Rank: 2, Title: "Bob", XP: 40, Level: 0, UserID: lvBob, Username: "bob3", DisplayName: "Bob"},
	}, board)

	version := func() string {
		_, board, total := s.p.levelsOnSnapshot()

		return boardsVersion(&boardsView{Chat: board, ChatTotal: total})
	}
	before := version()

	// More XP, same places: the same word.
	s.p.levels().roll = func(_, _ int) int { return 5 }
	s.advance(time.Minute)
	s.post(lvBob, lvTown, "a little more from me")
	s.p.flushLevels(true)
	_, board, _ = s.p.levelsOnSnapshot()
	require.Equal(t, int64(45), board[1].XP)
	require.Equal(t, before, version())

	// Bob goes past Alice: another word.
	s.p.levels().roll = func(_, _ int) int { return 10 }
	s.advance(time.Minute)
	s.post(lvBob, lvTown, "and a bit more again")
	s.p.flushLevels(true)
	_, board, _ = s.p.levelsOnSnapshot()
	require.Equal(t, lvBob, board[0].UserID)
	require.NotEqual(t, before, version())
}

func TestTheSnapshotAndBoardsCarryLevelsOnlyWhileOn(t *testing.T) {
	current := &snapshot{Chat: []chatEntry{{Rank: 1, Title: "Alice", XP: 50, UserID: lvAlice}}, ChatTotal: 1, Levels: &levelsRef{Version: "v"}}
	view := decideAwards(current)
	require.Equal(t, current.Chat, view.Chat)
	require.Equal(t, 1, view.ChatTotal)

	encoded, err := json.Marshal(current)
	require.NoError(t, err)
	require.Contains(t, string(encoded), `"levels":{"version":"v"}`)
	require.NotContains(t, string(encoded), `"chat"`, "the board goes with the boards")

	quiet, err := json.Marshal(decideAwards(&snapshot{}))
	require.NoError(t, err)
	require.NotContains(t, string(quiet), `"chat`)
}

// The System Console's card.
func TestTheLevelsCard(t *testing.T) {
	s := newLevelScene(t, true)
	s.post(lvAlice, lvTown, "hello there everybody")
	s.post(lvBob, lvTown, "hello there everybody")
	s.p.flushLevels(true)

	admin := func(method, target, body string) (int, levelsAdminView, string) {
		response := s.serve(method, target, sceneLockedAdmin, body, consoleHeader)
		var view levelsAdminView
		_ = json.Unmarshal(response.Body.Bytes(), &view)

		return response.Code, view, response.Body.String()
	}

	code, view, body := admin(http.MethodGet, "/api/v1/admin/levels", "")
	require.Equal(t, http.StatusOK, code, body)
	require.True(t, view.Enabled)
	require.Equal(t, 2, view.People)
	require.Equal(t, int64(30), view.XP)
	require.Len(t, view.Top, 2)

	// Set somebody's XP, by username.
	code, view, body = admin(http.MethodPost, "/api/v1/admin/levels", `{"action":"set","username":"@Alice","xp":500}`)
	require.Equal(t, http.StatusOK, code, body)
	require.Equal(t, "@alice has 500 XP now, level 3.", view.Message)
	require.Equal(t, int64(500), s.stored(t)[lvAlice].XP)
	require.Equal(t, 3, s.person(t, lvAlice).Level)

	// Reset one person.
	code, view, _ = admin(http.MethodPost, "/api/v1/admin/levels", `{"action":"reset","username":"bob3"}`)
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "@bob3 has no XP now.", view.Message)
	require.NotContains(t, s.stored(t), lvBob)

	// The refusals.
	code, _, body = admin(http.MethodPost, "/api/v1/admin/levels", `{"action":"set","username":"nobody","xp":5}`)
	require.Equal(t, http.StatusNotFound, code)
	require.Contains(t, body, "Nobody has that username.")
	for _, wrong := range []string{`-1`, `1.5`, `null`, `1000000001`} {
		code, _, body = admin(http.MethodPost, "/api/v1/admin/levels", `{"action":"set","username":"alice","xp":`+wrong+`}`)
		require.Equal(t, http.StatusBadRequest, code, wrong)
		require.Contains(t, body, "XP is a whole number from 0 to 1000000000.", wrong)
	}
	code, _, _ = admin(http.MethodPost, "/api/v1/admin/levels", `{"action":"melt"}`)
	require.Equal(t, http.StatusBadRequest, code)

	// Export, then reset everybody, then import.
	exported := s.serve(http.MethodGet, "/api/v1/admin/levels/export", sceneLockedAdmin, "", nil)
	require.Equal(t, http.StatusOK, exported.Code)
	require.Contains(t, exported.Header().Get("Content-Disposition"), "matty-levels.json")
	var file levelsExport
	require.NoError(t, json.Unmarshal(exported.Body.Bytes(), &file))
	require.Equal(t, "matty-levels", file.Kind)
	require.Equal(t, levelsExportEntry{Username: "alice", XP: 500, Messages: 1}, file.People[lvAlice])

	code, view, _ = admin(http.MethodPost, "/api/v1/admin/levels", `{"action":"resetAll"}`)
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "Everybody's XP is gone: 1 person reset.", view.Message)
	require.Empty(t, s.stored(t))
	require.Equal(t, int64(0), s.person(t, lvAlice).XP)

	code, view, body = admin(http.MethodPost, "/api/v1/admin/levels/import", exported.Body.String())
	require.Equal(t, http.StatusOK, code, body)
	require.Equal(t, "Taken in: 1 person changed.", view.Message)
	require.Equal(t, int64(500), s.person(t, lvAlice).XP)

	// Importing again changes nothing: the larger XP is kept.
	_, view, _ = admin(http.MethodPost, "/api/v1/admin/levels/import", exported.Body.String())
	require.Equal(t, "Taken in: 0 people changed.", view.Message)

	code, _, body = admin(http.MethodPost, "/api/v1/admin/levels/import", `{"kind":"matty-settings"}`)
	require.Equal(t, http.StatusBadRequest, code)
	require.Contains(t, body, "That file is not a levels export.")

	// Only for system admins.
	for _, target := range []string{"/api/v1/admin/levels", "/api/v1/admin/levels/export", "/api/v1/admin/levels/import"} {
		refused := s.serve(http.MethodGet, target, sceneLinked, "", consoleHeader)
		require.Equal(t, http.StatusForbidden, refused.Code, target)
		require.Equal(t, "Only a system admin can change the levels.", refusalOf(t, refused).Error)
	}
}

// An import that keeps the larger XP keeps what this node counted and has
// not written yet, everybody's cooldown and their recent words; one that
// replaces everything drops them.
func TestAMergeImportKeepsWhatWasNotWrittenYet(t *testing.T) {
	s := newLevelScene(t, true)
	firstAt := s.clock()
	s.post(lvAlice, lvTown, "hello there everybody")
	require.Zero(t, s.writes(), "counted, not written yet")

	file := `{"kind":"matty-levels","version":1,"people":{"` + lvBob + `":{"xp":500,"messages":4}}}`
	imported := s.serve(http.MethodPost, "/api/v1/admin/levels/import", sceneLockedAdmin, file, nil)
	require.Equal(t, http.StatusOK, imported.Code, imported.Body.String())

	require.Equal(t, int64(15), s.person(t, lvAlice).XP)
	require.Equal(t, int64(15), s.stored(t)[lvAlice].XP, "written before the import")
	require.Equal(t, int64(500), s.stored(t)[lvBob].XP)

	levels := s.p.levels()
	levels.lock.Lock()
	last, words := levels.last[lvAlice], len(levels.words[lvAlice])
	levels.lock.Unlock()
	require.True(t, firstAt.Equal(last), "this node still knows her last award")
	require.Equal(t, 1, words, "and her recent words")

	s.advance(30 * time.Second)
	s.post(lvAlice, lvTown, "anybody up for a game")
	require.Equal(t, int64(15), s.person(t, lvAlice).XP, "the cooldown goes on")

	s.advance(time.Minute)
	s.post(lvAlice, lvTown, "hello there everybody")
	require.Equal(t, int64(15), s.person(t, lvAlice).XP, "the same words still earn once")

	// Replacing everything drops what was counted since.
	s.post(lvAlice, lvTown, "one more message here")
	require.Equal(t, int64(30), s.person(t, lvAlice).XP)
	replaced := s.serve(http.MethodPost, "/api/v1/admin/levels/import", sceneLockedAdmin,
		`{"kind":"matty-levels","version":1,"mode":"replace","people":{"`+lvBob+`":{"xp":500,"messages":4}}}`, nil)
	require.Equal(t, http.StatusOK, replaced.Code, replaced.Body.String())
	s.p.flushLevels(true)
	require.Zero(t, s.person(t, lvAlice).XP)
	require.NotContains(t, s.stored(t), lvAlice)
}

// What a node counted before a reset is not written back over it.
func TestAResetDropsWhatWasNotWrittenYet(t *testing.T) {
	s := newLevelScene(t, true)
	s.post(lvAlice, lvTown, "hello there everybody")

	_, err := s.p.changeLevels(func(people map[string]levelEntry) int {
		clear(people)

		return 0
	})
	require.NoError(t, err)

	s.p.flushLevels(true)
	require.NotContains(t, s.stored(t), lvAlice)
	require.Zero(t, s.person(t, lvAlice).XP)

	// And the cooldown starts afresh.
	s.post(lvAlice, lvTown, "hello there everybody")
	require.Equal(t, int64(15), s.person(t, lvAlice).XP)
}

// ---- The contract ----

// GET /levels, GET /levels/person, the refusal while off, and the
// snapshot and the boards with levels on (contract/README.md, "Levels").
func TestContractLevels(t *testing.T) {
	s := newLevelScene(t, true)
	s.p.levels().roll = func(_, _ int) int { return 300 }
	s.post(lvBob, lvTown, "hello there everybody")
	s.advance(time.Minute)
	s.post(lvBob, lvTown, "a second message from me")
	s.p.levels().roll = func(_, _ int) int { return 120 }
	s.post(lvAlice, lvTown, "hello there everybody")
	s.p.levels().roll = func(_, _ int) int { return 15 }
	s.post(lvDave, lvTown, "hello there everybody")
	s.p.flushLevels(true)

	list := s.serve(http.MethodGet, "/api/v1/levels", sceneLocked, "", nil)
	require.Equal(t, http.StatusOK, list.Code)
	contractFixture(t, "levels.json", list.Body.Bytes())

	person := s.serve(http.MethodGet, "/api/v1/levels/person?id="+lvBob, sceneLocked, "", nil)
	require.Equal(t, http.StatusOK, person.Code)
	contractFixture(t, "levels-person.json", person.Body.Bytes())

	s.configure(func(cfg *configuration) { cfg.EnableLevels = false })
	off := s.serve(http.MethodGet, "/api/v1/levels", sceneLocked, "", nil)
	require.Equal(t, http.StatusConflict, off.Code)
	contractFixture(t, "refusal-levels-off.json", off.Body.Bytes())

	// The golden scene, with levels on and three people with XP.
	g := newGoldenScene(t, &configuration{EnableLevels: true})
	g.api.On("GetUsersByIds", mock.Anything).Return(func(userIDs []string) ([]*model.User, *model.AppError) {
		users := []*model.User{}
		for _, userID := range userIDs {
			if user, appErr := g.api.GetUser(userID); appErr == nil {
				users = append(users, user)
			}
		}

		return users, nil
	}).Maybe()
	seeded, err := encodeLevels(map[string]levelEntry{
		"u-bob":  {XP: 600, Messages: 2},
		"u-dave": {XP: 120, Messages: 1},
		"u-erin": {XP: 15, Messages: 1},
	})
	require.NoError(t, err)
	g.store[kvLevels] = seeded
	g.p.flushLevels(false)

	g.p.pollOnce(t.Context(), true)
	g.p.pollOnce(t.Context(), true)

	shown := *g.p.getSnapshot()
	shown.FetchedAt = 0
	boards := g.p.boardsNow()
	maskBoards(&shown, boards)
	require.NotNil(t, shown.Levels)

	encoded, err := json.Marshal(shown)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), `"chat"`)
	contractFixture(t, "snapshot-levels.json", encoded)

	require.Len(t, boards.Chat, 3)
	require.Equal(t, 3, boards.ChatTotal)
	encoded, err = json.Marshal(boards)
	require.NoError(t, err)
	contractFixture(t, "boards-chat.json", encoded)
}

// The levels' word in the snapshot pushes a snapshot when it moves.
func TestTheLevelsWordIsNoticeable(t *testing.T) {
	a := snapshot{Levels: &levelsRef{Version: "a"}}
	b := snapshot{Levels: &levelsRef{Version: "b"}}
	keyA, err := json.Marshal(noticeable(&a))
	require.NoError(t, err)
	keyB, err := json.Marshal(noticeable(&b))
	require.NoError(t, err)
	require.NotEqual(t, string(keyA), string(keyB))
}

// The routes are open to everybody signed in, as the boards are.
func TestTheLevelsRoutesAreOpen(t *testing.T) {
	require.Equal(t, routeOpen, routeClasses["/api/v1/levels"][http.MethodGet])
	require.Equal(t, routeOpen, routeClasses["/api/v1/levels/person"][http.MethodGet])

	s := newLevelScene(t, true)
	wrong := s.serve(http.MethodPost, "/api/v1/levels", sceneLinked, "", nil)
	require.Equal(t, http.StatusMethodNotAllowed, wrong.Code)

	recorder := httptest.NewRecorder()
	s.p.handleLevels(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/levels", nil))
	require.Equal(t, "private, no-cache", recorder.Header().Get("Cache-Control"))
}

// While a write is on its way, the XP it carries stays in sight; and a write
// that loses its compare-and-set to another node tries again on top of what
// that node wrote.
func TestXPStaysInSightWhileItIsWritten(t *testing.T) {
	s := newLevelScene(t, true)
	s.post(lvAlice, lvTown, "hello there everybody")

	var during []int64
	raced := false
	s.faults.setInterfere(func(key string, store map[string][]byte) {
		if key != kvLevels {
			return
		}
		during = append(during, s.p.levels().levelPersonOf(lvAlice).XP)
		if !raced {
			raced = true
			other, err := encodeLevels(map[string]levelEntry{lvBob: {XP: 40, Messages: 1}})
			require.NoError(t, err)
			store[kvLevels] = other
		}
	})
	s.p.flushLevels(true)
	s.faults.setInterfere(nil)

	require.Equal(t, []int64{15, 15}, during, "never 0 while on its way, lost race or not")
	stored := s.stored(t)
	require.Equal(t, int64(15), stored[lvAlice].XP)
	require.Equal(t, int64(40), stored[lvBob].XP, "the other node's write is kept")
	require.Equal(t, int64(15), s.person(t, lvAlice).XP, "and counted once")
}
