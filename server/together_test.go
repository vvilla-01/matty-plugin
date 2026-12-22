package main

import (
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// Where the features meet: a member let in by Let everybody in earns XP and
// chooses a look like anybody else; the bot's announcements earn nothing and
// count nowhere; a history cleanup's deletes are too old for the levels to
// look at; and bots and guests are left out the same way by each.

// togetherScene is the levels' scene with Let everybody in and profile looks
// on as well.
func togetherScene(t *testing.T) *levelScene {
	t.Helper()

	s := newLevelScene(t, true)
	s.p.lookPictures().setDir(filepath.Join(t.TempDir(), lookPicturesDir), "")
	s.p.rosterCh = make(chan struct{}, 1)
	s.api.On("LogInfo", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return().Maybe()
	s.api.On("LogWarn", mock.Anything, mock.Anything, mock.Anything).Return().Maybe()
	s.configure(func(cfg *configuration) {
		cfg.LetEverybodyIn = true
		cfg.EnableProfileLooks = true
	})

	return s
}

func TestAMemberEarnsLevelsAndChoosesALookLikeAnybody(t *testing.T) {
	s := togetherScene(t)

	level, _, err := s.p.accessOf(lvAlice)
	require.NoError(t, err)
	require.Equal(t, accessMember, level, "Alice has no token and is on no list: a member")

	s.post(lvAlice, lvTown, "good morning everybody")
	list, _ := s.list(t)
	require.Contains(t, list.People, lvAlice, "a member is on the levels")
	require.Positive(t, s.person(t, lvAlice).XP)

	require.Equal(t, http.StatusOK, putLook(s.accessScene, lvAlice, `{"name":"#3366cc"}`).Code)
	require.Contains(t, lookList(t, s.accessScene).People, lvAlice, "and in the looks")
}

func TestBotsAndGuestsAreLeftOutTheSameWayEverywhere(t *testing.T) {
	s := togetherScene(t)

	for _, userID := range []string{lvCarol, lvBot} {
		level, _, err := s.p.accessOf(userID)
		require.NoError(t, err, userID)
		require.NotEqual(t, accessMember, level, "%s is never a member", userID)

		s.post(userID, lvTown, "good morning everybody")
		require.Zero(t, s.person(t, userID).XP, "%s earns nothing", userID)

		refused := putLook(s.accessScene, userID, `{"name":"#3366cc"}`)
		requireRefused(t, refused, http.StatusForbidden, codeForbidden, userID)
	}

	list, _ := s.list(t)
	require.NotContains(t, list.People, lvCarol)
	require.NotContains(t, list.People, lvBot)
}

// An announcement is posted by the plugin's bot with no session: it earns
// nothing and nobody is seen by it. Even a copy that came with a session
// earns nothing, and the bot is on no level.
func TestAnAnnouncementEarnsNothingAndCountsNowhere(t *testing.T) {
	s := togetherScene(t)
	s.configure(func(cfg *configuration) { cfg.LastSeen = true })

	a := &announcement{ID: "ann1", Name: "Molly", Message: "Get Molly from Obtainium, step by step.", Notify: announceNotifyChannel}
	for _, session := range []string{"", "sess-bot"} {
		post := a.buildPost(s.p.getBotUserID(), lvTown, false)
		post.Id = model.NewId()
		post.CreateAt = s.clock().UnixMilli()
		s.p.MessageHasBeenPosted(&plugin.Context{SessionId: session}, post)

		if session == "" {
			seen := s.p.lastSeen()
			seen.lock.Lock()
			require.Empty(t, seen.people, "nobody is seen by a post the plugin made")
			seen.lock.Unlock()
		}
		s.advance(2 * time.Minute)
	}

	list, _ := s.list(t)
	require.Empty(t, list.People, "nobody has XP, the bot included")
	require.Zero(t, s.writes(), "nothing was written")
}

// A history cleanup deletes nothing younger than historyMinDays, and the
// levels take XP back only for a delete within levelTakeBackFor, so every
// delete of a cleanup returns at once from the levels' hook, without its lock.
func TestAHistoryCleanupDeleteCostsTheLevelsNothing(t *testing.T) {
	require.Greater(t, time.Duration(historyMinDays)*24*time.Hour, levelTakeBackFor)

	s := togetherScene(t)
	s.post(lvAlice, lvTown, "good morning everybody")
	before := s.person(t, lvAlice).XP
	require.Positive(t, before)

	levels := s.p.levels()
	levels.lock.Lock()
	done := make(chan struct{})
	go func() {
		youngest := s.clock().Add(-time.Duration(historyMinDays) * 24 * time.Hour)
		s.p.MessageHasBeenDeleted(nil, &model.Post{Id: model.NewId(), UserId: lvAlice, ChannelId: lvTown, CreateAt: youngest.UnixMilli()})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a cleanup's delete waited for the levels' lock")
	}
	levels.lock.Unlock()

	require.Equal(t, before, s.person(t, lvAlice).XP)
}
