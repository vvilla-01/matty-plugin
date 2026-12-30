package main

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/stretchr/testify/require"
)

// Who has connected Twitch, in GET /api/v1/accounts, for the icons beside a
// person's name: from memory, for readers who may watch, and with the accounts
// event whenever it is no longer what it was.

// twitchView is GET /api/v1/accounts as somebody sees it, decoded.
func (s *twitchScene) twitchView(t *testing.T, userID string) accountsView {
	t.Helper()

	response := s.serve(http.MethodGet, "/api/v1/accounts", userID, web(userID), "", nil)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())

	var view accountsView
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &view))

	return view
}

// channels is each person's Twitch login in the view.
func (v accountsView) channels() map[string]string {
	channels := map[string]string{}
	for userID, person := range v.People {
		if person.Twitch != nil {
			channels[userID] = person.Twitch.Login
		}
	}

	return channels
}

// accountsEvents is how many accounts events went out.
func (s *twitchScene) accountsEvents() int {
	count := 0
	for _, call := range s.api.Calls {
		if call.Method == "PublishWebSocketEvent" && call.Arguments[0] == wsEventAccounts {
			count++
		}
	}

	return count
}

func TestAccountsSayWhoConnectedTwitch(t *testing.T) {
	s := newTwitchScene(t)
	s.p.twitchLive().purgeOff = true

	view := s.twitchView(t, twErin)
	require.True(t, view.Twitch.On)
	require.Empty(t, view.People)

	// Connected: in the answer at once, live there or not, and every panel is
	// told to read again.
	s.connectAs(t, twDave, daveTwitch)
	require.Equal(t, 1, s.accountsEvents())

	view = s.twitchView(t, twErin)
	require.Equal(t, map[string]accountsViewPerson{twDave: {Twitch: &accountsViewTwitchPerson{Login: daveTwitch.Login, Name: daveTwitch.DisplayName}}}, view.People)

	// Nothing here is for somebody who may not watch.
	require.Equal(t, http.StatusForbidden, s.serve(http.MethodGet, "/api/v1/accounts", twDan, web(twDan), "", nil).Code)

	// The loop reading the same list again is no change; Twitch's name for
	// the channel moving is one.
	s.clock.advance(time.Minute)
	s.step(t)
	require.Equal(t, 1, s.accountsEvents())

	renamed := s.links(t)
	link := renamed.Users[twDave]
	link.Login, link.Name = "dave_plays", "Dave_Plays"
	renamed.Users[twDave] = link
	s.putLinks(t, renamed)
	require.Equal(t, 2, s.accountsEvents())
	require.Equal(t, map[string]string{twDave: "dave_plays"}, s.twitchView(t, twErin).channels())

	// Disconnected: gone with the answer to the button.
	s.clock.advance(time.Minute)
	require.Equal(t, http.StatusOK, s.serve(http.MethodDelete, twitchLinkPath, twDave, web(twDave), "", nil).Code)
	require.Empty(t, s.twitchView(t, twErin).People)
	require.Equal(t, 3, s.accountsEvents())
}

func TestAccountsForgetEveryChannelWithTheTwitchData(t *testing.T) {
	s := newTwitchScene(t)
	s.connected(t, map[string]twitchUser{twDave: daveTwitch, twErin: erinTwitch})
	require.Len(t, s.twitchView(t, twBob).channels(), 2)
	require.Equal(t, 1, s.accountsEvents())

	s.clock.advance(time.Minute)
	require.NoError(t, s.p.deleteAllTwitchData(s.now()))
	require.Empty(t, s.twitchView(t, twBob).People)
	require.Equal(t, 2, s.accountsEvents())
}

func TestAccountsLeaveOutChannelsWhileTwitchIsOff(t *testing.T) {
	s := newTwitchScene(t)
	s.connected(t, map[string]twitchUser{twDave: daveTwitch, twErin: erinTwitch})

	// Somebody an admin turned Connect Twitch off for is not shown for a
	// channel, whatever the document still says.
	doc := s.links(t)
	doc.Blocked = map[string]int64{twErin: 1}
	s.putLinks(t, doc)
	require.Equal(t, map[string]string{twDave: daveTwitch.Login}, s.twitchView(t, twBob).channels())

	cfg := s.p.getConfiguration().Clone()
	cfg.EnableTwitchLive = false
	s.p.setConfiguration(cfg)
	view := s.twitchView(t, twBob)
	require.False(t, view.Twitch.On)
	require.Empty(t, view.People)

	// Bytes that will not decode name nobody.
	on := cfg.Clone()
	on.EnableTwitchLive = true
	s.p.setConfiguration(on)
	require.Len(t, s.twitchView(t, twBob).channels(), 1)
	s.setKV(kvTwitchLinks, []byte("not a document"))
	s.clock.advance(time.Minute)
	s.step(t)
	require.Empty(t, s.twitchView(t, twBob).People)
}

// Reading /accounts never reads the store: until somebody has read the list it
// says nobody, and that first read is announced.
func TestAccountsHearOfTheFirstReadOfTheTwitchList(t *testing.T) {
	s := newTwitchScene(t)
	s.connected(t, map[string]twitchUser{twDave: daveTwitch})

	fresh := s.p.twitchLive()
	fresh.lock.Lock()
	fresh.links = nil
	fresh.lock.Unlock()
	s.clock.advance(time.Minute)
	s.p.twitchPeopleChanged()
	require.Empty(t, s.twitchView(t, twBob).People)

	told := s.accountsEvents()
	s.clock.advance(time.Minute)
	_, err := fresh.cachedLinks()
	require.NoError(t, err)
	require.Equal(t, map[string]string{twDave: daveTwitch.Login}, s.twitchView(t, twBob).channels())
	require.Equal(t, told+1, s.accountsEvents())
}

// With Twitch alone on, the accounts loop still looks people up in Mattermost,
// so that somebody deactivated has no channel shown either, and asks Steam
// nothing.
func TestADeactivatedPersonHasNoChannel(t *testing.T) {
	cfg := accountsConfig()
	cfg.EnableSteam, cfg.EnableHytale = false, false
	cfg.EnableTwitchLive, cfg.TwitchClientID, cfg.TwitchClientSecret = true, testTwitchClientID, testTwitchClientSecret
	require.True(t, cfg.accountsLoopOn())

	s := newAccountsSceneWith(t, cfg)
	s.p.twitchLive().noteLinks(&twitchLinks{V: twitchLinksVersion, Users: map[string]twitchLink{
		acDave: {ID: "1001", Login: "dave_tv", Name: "Dave_TV"},
		acBob:  {ID: "1002", Login: "bob_tv", Name: "Bob_TV"},
	}})
	require.Equal(t, map[string]string{acDave: "dave_tv", acBob: "bob_tv"}, s.steamView(t, acErin).channels())

	// At once when the server is told, and at the loop's next look when the
	// plugin was not running then.
	s.deactivate(acDave)
	s.p.UserHasBeenDeactivated(nil, &model.User{Id: acDave, DeleteAt: 1})
	require.Equal(t, map[string]string{acBob: "bob_tv"}, s.steamView(t, acErin).channels())

	s.deactivate(acBob)
	s.step(t)
	require.Empty(t, s.steamView(t, acErin).People)

	s.reactivate(acDave)
	s.step(t)
	require.Equal(t, map[string]string{acDave: "dave_tv"}, s.steamView(t, acErin).channels())
	require.Empty(t, s.steamQueries())

	// The list read only after a step, as when the plugin has just started:
	// the next one, which looks these people up, comes soon.
	store := s.p.accounts()
	s.p.twitchLive().noteLinks(&twitchLinks{V: twitchLinksVersion, Users: map[string]twitchLink{
		acErin: {ID: "1003", Login: "erin_tv", Name: "Erin_TV"},
	}})
	store.lock.Lock()
	defer store.lock.Unlock()
	require.Equal(t, store.lastStep.Add(steamKickGap), store.nextAt)
	require.Len(t, store.kickCh, 1)
}
