package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
	"github.com/stretchr/testify/require"
)

// Withdrawing, purging, and keeping names right (design/twitch-live.md §4.6,
// §4.7, §11.1).

func TestDisconnectIsIdempotent(t *testing.T) {
	s := newTwitchScene(t)
	s.p.twitchLive().purgeOff = true
	s.connectAs(t, twDave, daveTwitch)

	first := s.serve(http.MethodDelete, twitchLinkPath, twDave, web(twDave), "", nil)
	require.Equal(t, http.StatusOK, first.Code)
	require.JSONEq(t, `{"ok":true}`, first.Body.String())
	require.Equal(t, "no-store", first.Header().Get("Cache-Control"))

	doc := s.links(t)
	require.NotContains(t, doc.Users, twDave)
	require.Equal(t, twitchPurgeEntry{User: twDave, At: s.now().UnixMilli(), Login: "dave_tv"}, doc.Purge["1001"])

	writes := s.faults.writesTo(kvTwitchLinks)
	again := s.serve(http.MethodDelete, twitchLinkPath, twDave, web(twDave), "", nil)
	require.Equal(t, http.StatusOK, again.Code)
	require.Equal(t, writes, s.faults.writesTo(kvTwitchLinks), "nothing to take, nothing written")

	// Open to everybody, the locked included, whether or not they have
	// anything connected.
	require.Equal(t, http.StatusOK, s.serve(http.MethodDelete, twitchLinkPath, twDan, web(twDan), "", nil).Code)

	// The admin's Disconnect is the same.
	for i := 0; i < 2; i++ {
		response := s.serve(http.MethodDelete, adminTwitchPath+"?user="+twErin, twBoss, web(twBoss), "", nil)
		require.Equal(t, http.StatusOK, response.Code)
	}
	require.Equal(t, writes, s.faults.writesTo(kvTwitchLinks))
}

func TestDisconnectDropsTheCardOnTheNextPoll(t *testing.T) {
	s := newTwitchScene(t)
	s.p.twitchLive().purgeOff = true
	s.connected(t, map[string]twitchUser{twDave: daveTwitch})
	s.fake.goLive(daveTwitch, "Live", "Chess", 4, s.now().Add(-time.Minute))
	s.step(t)

	cfg := s.p.getConfiguration()
	require.Len(t, s.p.twitchStreams(cfg, s.now()), 1)

	require.Equal(t, http.StatusOK, s.serve(http.MethodDelete, twitchLinkPath, twDave, web(twDave), "", nil).Code)
	require.Empty(t, s.p.twitchStreams(cfg, s.now()), "gone before Twitch is asked again")
	require.Equal(t, []string{twDave}, s.twitchEvents(t))
}

func TestPurgeIsRetriedAfterAKVError(t *testing.T) {
	s := newTwitchScene(t)
	s.seedTable(t, kvTwitchAirTotals, statTable{"1001": {Seconds: 600}, "1002": {Seconds: 60}})
	s.seedTable(t, twitchMonthBucket(s.now()), statTable{"1001": {Seconds: 600}})
	s.putLinks(t, &twitchLinks{Users: map[string]twitchLink{}, Purge: map[string]twitchPurgeEntry{"1001": {User: twDave, At: 1}}})

	month := twitchMonthBucket(s.now())
	s.faults.failRead(month)

	waits := make(chan time.Duration, 1)
	retry := make(chan time.Time)
	s.p.twitchLive().after = func(d time.Duration) <-chan time.Time {
		waits <- d
		return retry
	}

	s.p.startTwitchPurges()
	require.Equal(t, twitchPurgeRetry, <-waits, "a store error waits a minute")
	require.Contains(t, s.links(t).Purge, "1001", "still queued")
	require.Contains(t, s.table(t, kvTwitchAirTotals), "1001", "and nothing half done that matters")

	s.faults.healRead(month)
	retry <- time.Time{}
	s.waitForPurges()

	require.Empty(t, s.links(t).Purge)
	require.NotContains(t, s.table(t, kvTwitchAirTotals), "1001")
	require.Contains(t, s.table(t, kvTwitchAirTotals), "1002", "nobody else's")
	require.NotContains(t, s.table(t, month), "1001")
}

func TestPurgeWaitsWhileTheLedgerIsHalted(t *testing.T) {
	s := newTwitchScene(t)
	s.seedTable(t, kvTwitchAirTotals, statTable{"1001": {Seconds: 600}})
	s.connected(t, map[string]twitchUser{twDave: daveTwitch})
	s.p.twitchAirHalt.stop("a Twitch table could not be read")

	require.Equal(t, http.StatusOK, s.serve(http.MethodDelete, twitchLinkPath, twDave, web(twDave), "", nil).Code)
	s.waitForPurges()

	require.NotContains(t, s.links(t).Users, twDave, "the link goes at once")
	require.Contains(t, s.links(t).Purge, "1001", "the purge waits")
	require.Contains(t, s.table(t, kvTwitchAirTotals), "1001")

	// A restart clears the halt, and its activation purges.
	s.p.twitchAirHalt.clear()
	s.p.startTwitchPurges()
	s.waitForPurges()
	require.Empty(t, s.links(t).Purge)
	require.NotContains(t, s.table(t, kvTwitchAirTotals), "1001")
}

func TestNamesAreRefreshedDaily(t *testing.T) {
	s := newTwitchScene(t)

	stale := s.now().Add(-25 * time.Hour).UnixMilli()
	fresh := s.now().Add(-time.Hour).UnixMilli()
	s.putLinks(t, &twitchLinks{Users: map[string]twitchLink{
		twDave: {ID: "1001", Login: "dave_tv", Name: "Dave_TV", At: stale, Checked: stale},
		twErin: {ID: "1002", Login: "erin_streams", Name: "Erin_Streams", At: fresh, Checked: fresh},
	}})
	s.fake.setAccount(twitchUser{ID: "1001", Login: "dave_renamed", DisplayName: "Dave_Renamed"})
	s.fake.setAccount(erinTwitch)

	s.step(t)

	users := s.fake.requests()
	asked := 0
	for _, seen := range users {
		if seen.path == "/helix/users" {
			asked++
			require.Equal(t, []string{"1001"}, seen.query["id"], "only the stale one")
			require.Equal(t, "Bearer app-token", seen.auth)
		}
	}
	require.Equal(t, 1, asked)

	dave := s.links(t).Users[twDave]
	require.Equal(t, "dave_renamed", dave.Login)
	require.Equal(t, "Dave_Renamed", dave.Name)
	require.Equal(t, s.now().UnixMilli(), dave.Checked)

	// Not again for a day.
	s.clock.advance(2 * time.Minute)
	s.step(t)
	require.Equal(t, 1, s.requestsTo("/helix/users"))
}

func TestAnAccountGoneTwiceIsDisconnected(t *testing.T) {
	s := newTwitchScene(t)
	s.p.twitchLive().purgeOff = true

	stale := s.now().Add(-25 * time.Hour).UnixMilli()
	s.putLinks(t, &twitchLinks{Users: map[string]twitchLink{twDave: {ID: "1001", Login: "dave_tv", Name: "Dave_TV", At: stale, Checked: stale}}})

	s.step(t)
	dave := s.links(t).Users[twDave]
	require.Equal(t, 1, dave.Gone, "one miss is not enough: Twitch may only be hiding a suspended account")
	require.Equal(t, s.now().UnixMilli(), dave.Checked)

	s.clock.advance(25 * time.Hour)
	s.step(t)
	doc := s.links(t)
	require.NotContains(t, doc.Users, twDave)
	require.Contains(t, doc.Purge, "1001")
	require.Equal(t, []string{twDave}, s.twitchEvents(t))
	require.Contains(t, strings.Join(s.logged(), "\n"), "no longer exists on Twitch")
}

func TestDeleteAllTwitchData(t *testing.T) {
	s := newTwitchScene(t)
	s.connected(t, map[string]twitchUser{twDave: daveTwitch})
	doc := s.links(t)
	doc.Blocked[twDan] = 5
	doc.Purge["1002"] = twitchPurgeEntry{User: twErin, At: 1}
	doc.Lost[twBob] = twitchLost{Login: "x", At: s.now().UnixMilli()}
	s.putLinks(t, doc)
	s.p.twitchLive().purgeOff = true

	s.seedTable(t, kvTwitchAirTotals, statTable{"1001": {Seconds: 5}})
	s.seedTable(t, kvTwitchAirMonthPrefix+"2026-05", statTable{"1001": {Seconds: 5}})
	s.seedTable(t, twitchMonthBucket(s.now()), statTable{"1001": {Seconds: 5}})
	s.setKV(kvTwitchAirSessions, []byte(`{}`))
	s.setKV(kvTwitchAirPaid, []byte(`{}`))
	for _, key := range []string{kvTwitchLinks, kvTwitchAirTotals, kvTwitchAirSessions, kvTwitchAirPaid, kvTwitchAirMonthPrefix + "2026-05"} {
		s.setKV(kvQuarantinePrefix+key, []byte("damaged"))
	}
	s.setKV(kvTwitchStatePrefix+strings.Repeat("a", 64), []byte("{}"))
	s.setKV(kvTwitchTicketPrefix+twErin, []byte("{}"))
	s.seedTable(t, kvStatsTotals, statTable{"videokey-dave": {Seconds: 999}})
	s.seedTable(t, monthBucket(s.now()), statTable{"videokey-dave": {Seconds: 99}})

	require.True(t, s.p.adminTwitchStatus().Hours.Quarantined)

	response := s.serve(http.MethodDelete, adminTwitchPath+"?all=1", twBoss, web(twBoss), "", nil)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())

	remaining := s.keysWith("twitch")
	require.Equal(t, []string{kvTwitchLinks}, remaining, "every Twitch key but the fresh document")
	require.Empty(t, s.keysWith(kvQuarantinePrefix+"twitch"), "and every set-aside copy")

	after := s.links(t)
	require.Empty(t, after.Users)
	require.Empty(t, after.Purge)
	require.Empty(t, after.Lost)
	require.Equal(t, map[string]int64{twDan: 5}, after.Blocked, "the block list holds only Mattermost ids, and stays")

	require.EqualValues(t, 999, s.table(t, kvStatsTotals)["videokey-dave"].Seconds, "Broadcast Box hours untouched")
	require.EqualValues(t, 99, s.table(t, monthBucket(s.now()))["videokey-dave"].Seconds)

	require.Equal(t, []string{""}, s.twitchEvents(t), "everybody's panels told")
	require.False(t, s.p.adminTwitchStatus().Hours.Quarantined)
}

// Blocking is the admin's only way to keep a channel out of Live now, so
// Delete all must never lose the block list quietly: not when the store will
// not read it, and not when another admin blocks somebody at the same moment.
func TestDeleteAllNeverLosesTheBlockList(t *testing.T) {
	t.Run("a read the store refuses writes nothing, and the second press finishes", func(t *testing.T) {
		s := newTwitchScene(t)
		s.p.twitchLive().purgeOff = true
		s.connected(t, map[string]twitchUser{twDave: daveTwitch})
		doc := s.links(t)
		doc.Blocked[twDan] = 5
		s.putLinks(t, doc)

		s.faults.failRead(kvTwitchLinks)
		first := s.serve(http.MethodDelete, adminTwitchPath+"?all=1", twBoss, web(twBoss), "", nil)
		require.Equal(t, http.StatusServiceUnavailable, first.Code)
		require.Contains(t, first.Body.String(), "Press Delete all Twitch data again.")
		s.faults.healRead(kvTwitchLinks)

		kept := s.links(t)
		require.Equal(t, map[string]int64{twDan: 5}, kept.Blocked, "the document was left exactly as it was")
		require.Contains(t, kept.Users, twDave)

		again := s.serve(http.MethodDelete, adminTwitchPath+"?all=1", twBoss, web(twBoss), "", nil)
		require.Equal(t, http.StatusOK, again.Code, again.Body.String())

		after := s.links(t)
		require.Empty(t, after.Users)
		require.Equal(t, map[string]int64{twDan: 5}, after.Blocked)
	})

	t.Run("a block saved while Delete all runs is kept", func(t *testing.T) {
		s := newTwitchScene(t)
		s.p.twitchLive().purgeOff = true
		s.connected(t, map[string]twitchUser{twDave: daveTwitch})
		doc := s.links(t)
		doc.Blocked[twDan] = 5
		s.putLinks(t, doc)

		// Another admin's block lands between Delete all reading the
		// document and writing it back.
		landed := false
		s.faults.setInterfere(func(key string, store map[string][]byte) {
			if key != kvTwitchLinks || landed {
				return
			}
			landed = true

			current, err := decodeTwitchLinks(store[key])
			require.NoError(t, err)
			current.Blocked[twBob] = 7
			encoded, err := json.Marshal(current)
			require.NoError(t, err)
			store[key] = encoded
		})

		response := s.serve(http.MethodDelete, adminTwitchPath+"?all=1", twBoss, web(twBoss), "", nil)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.True(t, landed)

		after := s.links(t)
		require.Empty(t, after.Users)
		require.Equal(t, map[string]int64{twDan: 5, twBob: 7}, after.Blocked, "both blocks, the one that raced it included")
	})
}

// Dave's connection has spent its state, so Delete all cannot take that away,
// and Twitch is still being asked who he is when an admin deletes all Twitch
// data, or switches Twitch off, or both. When Twitch answers, the connection is
// refused and nothing of it is written: in the browser and in Matty.
func TestDeleteAllAndTheSwitchStopATwitchConnectionAlreadyOnItsWay(t *testing.T) {
	for _, how := range []string{"browser", "Matty"} {
		for _, then := range []struct {
			name                 string
			switchOff, deleteAll bool
		}{
			{name: "everything deleted", deleteAll: true},
			{name: "switched off", switchOff: true},
			{name: "switched off, then everything deleted", switchOff: true, deleteAll: true},
		} {
			t.Run(how+", "+then.name, func(t *testing.T) {
				s := newTwitchScene(t)
				s.putLinks(t, &twitchLinks{Users: map[string]twitchLink{}, Blocked: map[string]int64{twDan: 5}})

				start, finish := s.startConnect, s.callback
				session := web(twDave)
				if how == "Matty" {
					start, finish, session = s.appStart, s.appFinish, matty(twDave)
				}

				state, nonce := start(t, twDave)
				s.fake.grant("the-code", fakeGrant{sub: daveTwitch.ID, nonce: nonce, who: daveTwitch})
				arrived, release := s.fake.holdWhose()
				t.Cleanup(release)

				finished := make(chan *httptest.ResponseRecorder, 1)
				go func() { finished <- finish(twDave, session, "code=the-code&scope=openid&state="+state) }()
				<-arrived
				require.Nil(t, s.kv(kvTwitchStatePrefix+state), "the state is spent already")

				if then.switchOff {
					cfg := s.p.getConfiguration().Clone()
					cfg.EnableTwitchLive = false
					s.p.setConfiguration(cfg)
					s.p.restartTwitchLive()
				}
				if then.deleteAll {
					response := s.serve(http.MethodDelete, adminTwitchPath+"?all=1", twBoss, web(twBoss), "", nil)
					require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				}
				release()
				response := <-finished

				switch {
				case how == "Matty" && then.switchOff:
					requireRefused(t, response, http.StatusNotFound, accountCodeOff, then.name)
				case how == "Matty":
					requireRefused(t, response, http.StatusBadRequest, accountCodeExpired, then.name)
				case then.switchOff:
					requirePage(t, response, http.StatusNotFound, "Twitch is switched off")
				default:
					requirePage(t, response, http.StatusBadRequest, "This link has run out")
				}

				doc := s.links(t)
				require.Empty(t, doc.Users, "nothing is written once Twitch has answered")
				require.Equal(t, map[string]int64{twDan: 5}, doc.Blocked)
				for _, gone := range []string{daveTwitch.ID, daveTwitch.Login, daveTwitch.DisplayName, twDave} {
					require.NotContains(t, string(s.kv(kvTwitchLinks)), gone)
				}
				require.Equal(t, 1, s.requestsTo("/oauth2/revoke"), "and Twitch's token is revoked all the same")
			})
		}
	}
}

// Delete all is not a block: whoever starts again afterwards connects, and the
// time everything was deleted stays in the document through that write.
func TestATwitchConnectionStartedAfterDeleteAllGoesThrough(t *testing.T) {
	s := newTwitchScene(t)
	s.connectAs(t, twDave, daveTwitch)
	deleted := s.now().UnixMilli()
	require.NoError(t, s.p.deleteAllTwitchData(s.now()))
	require.JSONEq(t, fmt.Sprintf(`{"v":1,"users":{},"cleared":%d}`, deleted), string(s.kv(kvTwitchLinks)))

	s.clock.advance(time.Millisecond)
	s.connectAs(t, twDave, daveTwitch)
	require.Equal(t, "1001", s.links(t).Users[twDave].ID)
	require.Equal(t, deleted, s.links(t).Cleared)
}

func TestWithdrawalWorksWithTheSwitchOff(t *testing.T) {
	for _, off := range []struct {
		name   string
		change func(cfg *configuration)
	}{
		{"switched off", func(cfg *configuration) { cfg.EnableTwitchLive = false }},
		{"credentials cleared", func(cfg *configuration) { cfg.TwitchClientID, cfg.TwitchClientSecret = "", "" }},
	} {
		t.Run(off.name, func(t *testing.T) {
			s := newTwitchScene(t)
			s.p.twitchLive().purgeOff = true
			s.seedTable(t, kvTwitchAirTotals, statTable{"1001": {Seconds: 600}, "1002": {Seconds: 60}})
			s.connected(t, map[string]twitchUser{twDave: daveTwitch, twErin: erinTwitch})

			cfg := s.p.getConfiguration().Clone()
			off.change(cfg)
			s.p.setConfiguration(cfg)

			me := s.me(t, twDave)
			require.NotNil(t, me.Twitch)
			require.Equal(t, meTwitch{Available: false, Login: "dave_tv", DisplayName: "Dave_TV"}, *me.Twitch)
			require.Nil(t, s.me(t, twBob).Twitch, "nothing for somebody with nothing to withdraw")

			require.Equal(t, http.StatusOK, s.serve(http.MethodDelete, twitchLinkPath, twDave, web(twDave), "", nil).Code)
			require.Equal(t, http.StatusOK, s.serve(http.MethodDelete, adminTwitchPath+"?user="+twErin, twBoss, web(twBoss), "", nil).Code)
			require.Empty(t, s.links(t).Users)

			// What OnActivate does for Twitch, whatever the switch says:
			// the loop, which stays stopped, and the purges, which run.
			s.p.restartTwitchLive()
			s.p.startTwitchPurges()
			s.waitForPurges()

			require.Empty(t, s.links(t).Purge)
			require.Empty(t, s.table(t, kvTwitchAirTotals))
			require.Empty(t, s.fake.requests(), "not one request to Twitch")
		})
	}
}

func TestAPurgeKeepsOtherPayersSpans(t *testing.T) {
	s := newTwitchScene(t)
	s.putLinks(t, &twitchLinks{
		Users: map[string]twitchLink{twDave: {ID: "1009", Login: "somebody_else"}},
		Purge: map[string]twitchPurgeEntry{"1001": {User: twDave, At: 1}},
	})

	paid := paidSpans{
		twDave: {{From: 0, To: 100}, {From: 100, To: 200, Tw: "1001"}, {From: 200, To: 300, Tw: "1009"}},
		twErin: {{From: 0, To: 50, Tw: "1002"}},
	}
	require.NoError(t, s.p.saveTwitchPaid(paid))

	more, err := s.p.purgeStep(t.Context(), s.now())
	require.NoError(t, err)
	require.True(t, more)

	after, err := s.p.loadTwitchPaid()
	require.NoError(t, err)
	require.Equal(t, paidSpans{
		twDave: {{From: 0, To: 100}, {From: 200, To: 300, Tw: "1009"}},
		twErin: {{From: 0, To: 50, Tw: "1002"}},
	}, after, "Broadcast Box's span and the newer account's stay")
}

func TestARenameWhoseWriteFailsNeverMisdirectsThePlayer(t *testing.T) {
	s := newTwitchScene(t)
	s.connected(t, map[string]twitchUser{twDave: daveTwitch, twErin: erinTwitch})

	renamed := twitchUser{ID: "1001", Login: "dave_new", DisplayName: "Dave_New"}
	s.fake.goLive(renamed, "Same channel, new name", "Chess", 2, s.now().Add(-time.Minute))
	s.fake.goLive(twitchUser{ID: "1002", Login: "Erin Streams!", DisplayName: "x"}, "Unchecked login", "Art", 2, s.now().Add(-time.Minute))
	s.faults.failWrite(kvTwitchLinks)

	s.step(t)

	streams := s.p.twitchStreams(s.p.getConfiguration(), s.now())
	require.Len(t, streams, 1, "a login that fails its check leaves the stream out of the read")
	require.Equal(t, "dave_new", streams[0].TwitchLogin, "from the read, not the document")

	doc := s.links(t)
	require.Equal(t, "dave_tv", doc.Users[twDave].Login, "the stored one is unchanged")
	require.Equal(t, "erin_streams", doc.Users[twErin].Login, "and nothing unchecked is ever written")

	s.faults.healWrite(kvTwitchLinks)
	s.clock.advance(time.Minute)
	s.step(t)
	require.Equal(t, "dave_new", s.links(t).Users[twDave].Login, "written once the store takes it")
	require.Equal(t, "erin_streams", s.links(t).Users[twErin].Login)
}

// Dave presses Disconnect while the loop is reading the list of connections,
// and his hours are deleted before the loop goes on. The list the loop read
// still has him, and is dropped: he is paid nothing more, and has no card.
func TestADisconnectDuringTheLoopsReadLeavesNoTwitchHours(t *testing.T) {
	s := newTwitchScene(t)
	s.connected(t, map[string]twitchUser{twDave: daveTwitch, twErin: erinTwitch})
	s.fake.goLive(daveTwitch, "Live", "Chess", 1, s.now())
	s.fake.goLive(erinTwitch, "Live", "Art", 1, s.now())
	s.clock.advance(time.Minute)
	s.step(t)
	require.EqualValues(t, 60, s.seconds(t, kvTwitchAirTotals, daveTwitch.ID))

	s.clock.advance(time.Minute)
	disconnected := errors.New("the loop never read the list")
	hookRead(t, s.p, kvTwitchLinks, func() {
		disconnected = s.p.disconnectTwitch(twDave, false, s.now().UnixMilli())
		s.waitForPurges()
	})
	s.step(t)
	require.NoError(t, disconnected)

	require.NotContains(t, s.links(t).Users, twDave)
	require.Empty(t, s.links(t).Purge, "his hours were deleted")
	require.NotContains(t, s.table(t, kvTwitchAirTotals), daveTwitch.ID, "and stay deleted")
	require.NotContains(t, s.table(t, twitchMonthBucket(s.now())), daveTwitch.ID)
	marks, err := s.p.loadSessionMarks(kvTwitchAirSessions)
	require.NoError(t, err)
	require.NotContains(t, marks, daveTwitch.ID)
	paid, err := s.p.loadTwitchPaid()
	require.NoError(t, err)
	require.NotContains(t, paid, twDave)

	streams := s.p.twitchStreams(s.p.getConfiguration(), s.now())
	require.Len(t, streams, 1, "nobody but Erin has a card")
	require.Equal(t, twErin, streams[0].UserID)
	require.EqualValues(t, 120, s.seconds(t, kvTwitchAirTotals, erinTwitch.ID), "and hers goes on counting")
}

// savedButFailed answers the first compare-and-set of key with an error though
// it was saved, as a store does whose answer is lost on the way.
type savedButFailed struct {
	plugin.API

	key   string
	fired atomic.Bool
}

func (h *savedButFailed) KVCompareAndSet(key string, oldValue, newValue []byte) (bool, *model.AppError) {
	written, appErr := h.API.KVCompareAndSet(key, oldValue, newValue)
	if written && appErr == nil && key == h.key && h.fired.CompareAndSwap(false, true) {
		return false, model.NewAppError("KVCompareAndSet", "kv.write", nil, "the answer was lost", http.StatusInternalServerError)
	}

	return written, appErr
}

// The store saves Dave's Disconnect and says that it failed, so he is told to
// try again. His hours go whether or not he does, and once he has, he has no
// card either.
func TestADisconnectTheStoreSavedAndCalledFailedIsFinished(t *testing.T) {
	scene := func(t *testing.T) *twitchScene {
		t.Helper()

		s := newTwitchScene(t)
		s.connected(t, map[string]twitchUser{twDave: daveTwitch, twErin: erinTwitch})
		s.fake.goLive(daveTwitch, "Live", "Chess", 1, s.now())
		s.fake.goLive(erinTwitch, "Live", "Art", 1, s.now())
		s.clock.advance(time.Minute)
		s.step(t)
		require.EqualValues(t, 60, s.seconds(t, kvTwitchAirTotals, daveTwitch.ID))

		original := s.p.API
		s.p.API = &savedButFailed{API: original, key: kvTwitchLinks}
		t.Cleanup(func() { s.p.API = original })

		return s
	}
	press := func(s *twitchScene) int {
		return s.serve(http.MethodDelete, twitchLinkPath, twDave, web(twDave), "", nil).Code
	}

	t.Run("pressed once", func(t *testing.T) {
		s := scene(t)
		require.Equal(t, http.StatusServiceUnavailable, press(s))
		s.waitForPurges()

		require.NotContains(t, s.links(t).Users, twDave)
		require.Empty(t, s.links(t).Purge)
		require.NotContains(t, s.table(t, kvTwitchAirTotals), daveTwitch.ID)
		require.NotContains(t, s.table(t, twitchMonthBucket(s.now())), daveTwitch.ID)
		require.Contains(t, s.table(t, kvTwitchAirTotals), erinTwitch.ID, "nobody else's")
	})

	t.Run("pressed again", func(t *testing.T) {
		// Without the worker, which would bring the list up to date as well.
		s := scene(t)
		s.p.twitchLive().purgeOff = true
		require.Equal(t, http.StatusServiceUnavailable, press(s))
		require.Equal(t, http.StatusOK, press(s))

		streams := s.p.twitchStreams(s.p.getConfiguration(), s.now())
		require.Len(t, streams, 1, "nobody but Erin has a card")
		require.Equal(t, twErin, streams[0].UserID)
	})
}

// Whoever reads the list of connections and finds a purge waiting in it starts
// the worker, so hours that are to go never wait for a press or a restart.
func TestAQueuedPurgeIsStartedByWhoeverReadsTheList(t *testing.T) {
	for _, reader := range []struct {
		name string
		read func(t *testing.T, s *twitchScene)
	}{
		{"the loop", func(t *testing.T, s *twitchScene) { s.step(t) }},
		{"the first poll after a start", func(t *testing.T, s *twitchScene) {
			s.p.twitchLive().clearLive(true)
			_, err := s.p.twitchLive().owners(s.p.getConfiguration())
			require.NoError(t, err)
		}},
		{"somebody's panel, with Twitch switched off", func(t *testing.T, s *twitchScene) {
			cfg := s.p.getConfiguration().Clone()
			cfg.EnableTwitchLive = false
			s.p.setConfiguration(cfg)
			s.me(t, twBob)
		}},
		{"the System Console", func(t *testing.T, s *twitchScene) {
			require.Equal(t, 1, s.p.adminTwitchStatus().Hours.Purging)
		}},
		{"a Disconnect with nothing to take", func(t *testing.T, s *twitchScene) {
			require.NoError(t, s.p.disconnectTwitch(twDan, false, s.now().UnixMilli()))
		}},
	} {
		t.Run(reader.name, func(t *testing.T) {
			s := newTwitchScene(t)
			s.seedTable(t, kvTwitchAirTotals, statTable{"1001": {Seconds: 600}, "1002": {Seconds: 60}})
			s.putLinks(t, &twitchLinks{
				Users: map[string]twitchLink{},
				Purge: map[string]twitchPurgeEntry{"1001": {User: twDave, At: 1}},
			})

			reader.read(t, s)
			s.waitForPurges()

			require.Empty(t, s.links(t).Purge)
			require.NotContains(t, s.table(t, kvTwitchAirTotals), "1001")
			require.Contains(t, s.table(t, kvTwitchAirTotals), "1002", "nobody else's")
		})
	}
}

// nthReadHook runs afterRead once, right after the nth read of key from now
// has been answered.
type nthReadHook struct {
	plugin.API

	key       string
	left      atomic.Int32
	afterRead func()
}

func (h *nthReadHook) KVGet(key string) ([]byte, *model.AppError) {
	raw, appErr := h.API.KVGet(key)
	if key == h.key && h.left.Add(-1) == 0 {
		h.afterRead()
	}

	return raw, appErr
}

// The purge worker is already at work when Dave's Disconnect is saved, and the
// loop goes to pay people before that Disconnect has been cached. Whichever of
// the two is first, nothing pays him once his hours are gone.
func TestNothingPaysAChannelWhoseHoursAreGone(t *testing.T) {
	s := newTwitchScene(t)
	s.connected(t, map[string]twitchUser{twDave: daveTwitch})
	s.p.twitchLive().purgeOff = true // the purge is driven by hand here
	start := s.now()
	pay := func() error { s.tw(s.now(), twOf(daveTwitch, start)); return nil }
	s.clock.advance(time.Minute)
	require.NoError(t, pay())
	require.EqualValues(t, 60, s.seconds(t, kvTwitchAirTotals, daveTwitch.ID))
	s.clock.advance(time.Minute)

	var purged, paid chan error
	hookWrite(t, s.p, kvTwitchLinks, func() {
		purged = meanwhile(func() error {
			_, err := s.p.purgeStep(t.Context(), s.now())
			return err
		})
		paid = meanwhile(pay)
	})
	require.NoError(t, s.p.disconnectTwitch(twDave, false, s.now().UnixMilli()))
	require.NoError(t, <-purged)
	require.NoError(t, <-paid)

	require.Empty(t, s.links(t).Purge)
	require.NotContains(t, s.table(t, kvTwitchAirTotals), daveTwitch.ID)
	require.NotContains(t, s.table(t, twitchMonthBucket(s.now())), daveTwitch.ID)
}

// Dave's Disconnect was saved without this node caching it, as when another node
// saved it, so the list in memory here still has him. The worker brings that
// list up to date as it reads its queue, and the loop pays by the stored one, so
// nothing pays him once his hours are gone.
func TestNothingPaysAChannelWhoseHoursWereQueuedElsewhere(t *testing.T) {
	s := newTwitchScene(t)
	s.connected(t, map[string]twitchUser{twDave: daveTwitch})
	s.p.twitchLive().purgeOff = true // the purge is driven by hand here
	start := s.now()
	pay := func() error { s.tw(s.now(), twOf(daveTwitch, start)); return nil }
	s.clock.advance(time.Minute)
	require.NoError(t, pay())
	require.EqualValues(t, 60, s.seconds(t, kvTwitchAirTotals, daveTwitch.ID))
	s.clock.advance(time.Minute)

	saved, err := json.Marshal(&twitchLinks{
		V:     twitchLinksVersion,
		Users: map[string]twitchLink{},
		Purge: map[string]twitchPurgeEntry{daveTwitch.ID: {User: twDave, At: s.now().UnixMilli(), Login: daveTwitch.Login}},
	})
	require.NoError(t, err)
	s.setKV(kvTwitchLinks, saved)

	// The worker's read of its queue, and its next, for taking the finished
	// purge off the list: the hours are gone by then.
	var paid chan error
	original := s.p.API
	reads := &nthReadHook{API: original, key: kvTwitchLinks, afterRead: func() { paid = meanwhile(pay) }}
	reads.left.Store(2)
	s.p.API = reads
	t.Cleanup(func() { s.p.API = original })

	_, err = s.p.purgeStep(t.Context(), s.now())
	require.NoError(t, err)
	require.NotNil(t, paid, "the loop paid as the purge finished")
	require.NoError(t, <-paid)

	require.Empty(t, s.links(t).Purge)
	require.NotContains(t, s.table(t, kvTwitchAirTotals), daveTwitch.ID)
	require.NotContains(t, s.table(t, twitchMonthBucket(s.now())), daveTwitch.ID)
}

// The loop has read the list, with Dave on it, and has yet to ask Twitch, when
// another server of a cluster finishes his Disconnect and deletes his hours.
// Whom to pay is read again once Twitch has answered, so he is paid nothing, and
// the read is good for the cards too.
func TestAPassPaysWhoIsConnectedOnceTwitchHasAnswered(t *testing.T) {
	s := newTwitchScene(t)
	s.connected(t, map[string]twitchUser{twDave: daveTwitch, twErin: erinTwitch})
	s.fake.goLive(daveTwitch, "Live", "Chess", 1, s.now())
	s.fake.goLive(erinTwitch, "Live", "Art", 1, s.now())
	s.clock.advance(time.Minute)
	s.step(t)
	require.EqualValues(t, 60, s.seconds(t, kvTwitchAirTotals, daveTwitch.ID))

	without := s.links(t)
	delete(without.Users, twDave)
	saved, err := json.Marshal(without)
	require.NoError(t, err)

	s.clock.advance(time.Minute)
	deleted := errors.New("the loop never read the list")
	hookRead(t, s.p, kvTwitchLinks, func() {
		s.setKV(kvTwitchLinks, saved)
		deleted = s.p.purgeTwitchHours(t.Context(), daveTwitch.ID, s.now())
	})
	s.step(t)
	require.NoError(t, deleted)

	for _, table := range []string{kvTwitchAirTotals, twitchMonthBucket(s.now())} {
		require.NotContains(t, s.table(t, table), daveTwitch.ID)
		require.EqualValues(t, 120, s.seconds(t, table, erinTwitch.ID), "and hers goes on counting")
	}
	streams := s.p.twitchStreams(s.p.getConfiguration(), s.now())
	require.Len(t, streams, 1, "nobody but Erin has a card")
	require.Equal(t, twErin, streams[0].UserID)
}

// A pass that cannot read whom to pay pays nobody, and the next one pays for its
// time too, that of a stream it was the first to see included.
func TestAPassThatCannotReadWhomToPayLosesNothing(t *testing.T) {
	s := newTwitchScene(t)
	s.connected(t, map[string]twitchUser{twDave: daveTwitch, twErin: erinTwitch})
	s.fake.goLive(daveTwitch, "Live", "Chess", 1, s.now())
	s.clock.advance(time.Minute)
	s.step(t)
	require.EqualValues(t, 60, s.seconds(t, kvTwitchAirTotals, daveTwitch.ID))

	s.fake.goLive(erinTwitch, "Live", "Art", 1, s.now())
	s.clock.advance(time.Minute)
	hookRead(t, s.p, kvTwitchLinks, func() { s.faults.failRead(kvTwitchLinks) })
	s.step(t)
	require.EqualValues(t, 60, s.seconds(t, kvTwitchAirTotals, daveTwitch.ID))
	require.Zero(t, s.seconds(t, kvTwitchAirTotals, erinTwitch.ID))

	s.faults.healRead(kvTwitchLinks)
	s.clock.advance(time.Minute)
	s.step(t)
	require.EqualValues(t, 180, s.seconds(t, kvTwitchAirTotals, daveTwitch.ID))
	require.EqualValues(t, 120, s.seconds(t, kvTwitchAirTotals, erinTwitch.ID))
}

// Twitch's list of connections is cached in the order it was saved in, as
// Steam's and Hytale's are, and never goes back to an older one.
func TestTwitchLinkWritesAreCachedInTheOrderTheyWereSaved(t *testing.T) {
	scene := func(t *testing.T) *twitchScene {
		t.Helper()

		s := newTwitchScene(t)
		s.p.twitchLive().purgeOff = true
		s.connected(t, map[string]twitchUser{twDave: daveTwitch, twErin: erinTwitch})

		return s
	}
	cached := func(t *testing.T, s *twitchScene) map[string]twitchLink {
		t.Helper()

		links, err := s.p.twitchLive().cachedLinks()
		require.NoError(t, err)

		return links.Users
	}

	t.Run("two Disconnects at once", func(t *testing.T) {
		// Erin presses Disconnect just after Dave's has been saved, before it
		// has been cached. Hers waits for his to be cached.
		s := scene(t)

		var erins chan error
		hookWrite(t, s.p, kvTwitchLinks, func() {
			erins = meanwhile(func() error { return s.p.disconnectTwitch(twErin, false, s.now().UnixMilli()) })
		})
		require.NoError(t, s.p.disconnectTwitch(twDave, false, s.now().UnixMilli()))
		require.NoError(t, <-erins)

		require.Empty(t, s.links(t).Users)
		require.Empty(t, cached(t, s))
	})

	t.Run("a Disconnect that changes nothing", func(t *testing.T) {
		// Dan has nothing to take. His Disconnect reads the list while it
		// still has Dave, whose own lands before Dan's goes on.
		s := scene(t)

		var daves chan error
		hookRead(t, s.p, kvTwitchLinks, func() {
			daves = meanwhile(func() error { return s.p.disconnectTwitch(twDave, false, s.now().UnixMilli()) })
		})
		require.NoError(t, s.p.disconnectTwitch(twDan, false, s.now().UnixMilli()))
		require.NoError(t, <-daves)

		require.NotContains(t, cached(t, s), twDave)
		require.Contains(t, cached(t, s), twErin)
	})

	t.Run("a first read overtaken by Delete all", func(t *testing.T) {
		// Nothing is cached yet, as just after a start, so a poll reads the
		// list itself, and everything is deleted before the poll goes on.
		s := scene(t)
		s.p.twitchLive().clearLive(true)

		deleted := errors.New("the poll never read the list")
		hookRead(t, s.p, kvTwitchLinks, func() { deleted = s.p.deleteAllTwitchData(s.now()) })
		require.Empty(t, cached(t, s))
		require.NoError(t, deleted)
		require.Empty(t, cached(t, s), "and nothing older was kept")
	})

	t.Run("a block saved as everything is deleted", func(t *testing.T) {
		// The block is saved, with everybody still connected, and Delete all
		// lands before it has been cached.
		s := scene(t)

		var deleted chan error
		hookWrite(t, s.p, kvTwitchLinks, func() {
			deleted = meanwhile(func() error { return s.p.deleteAllTwitchData(s.now()) })
		})
		require.NoError(t, s.p.disconnectTwitch(twDan, true, s.now().UnixMilli()))
		require.NoError(t, <-deleted)

		require.Empty(t, cached(t, s))
		require.Contains(t, s.links(t).Blocked, twDan)
	})
}

// The worker and the loop can each be stopped while they are inside a store
// read, by Delete all and by a settings save: each finishes the read it is in,
// notices it was cancelled, and goes, and whoever stopped it returns.
func TestStoppingDuringAPurgeDoesNotDeadlock(t *testing.T) {
	t.Run("Delete all, with the purge worker mid-purge", func(t *testing.T) {
		s := newTwitchScene(t)
		s.putLinks(t, &twitchLinks{Users: map[string]twitchLink{}, Purge: map[string]twitchPurgeEntry{"1001": {User: twDave, At: 1}}})
		live := s.p.twitchLive()

		held := newGate(t)
		month := kvTwitchAirMonthPrefix + "2023-01"
		s.faults.setOnRead(func(key string) {
			if key == month {
				held.Hold()
			}
		})

		s.p.startTwitchPurges()
		<-held.entered

		cancelled := make(chan struct{})
		live.purgeLock.Lock()
		cancel := live.purgeCancel
		live.purgeCancel = func() { cancel(); close(cancelled) }
		live.purgeLock.Unlock()

		finished := make(chan error, 1)
		go func() { finished <- s.p.deleteAllTwitchData(s.now()) }()

		// The hook holds the store's lock while it waits, so it is
		// released before anything else touches the store.
		<-cancelled
		held.Release()
		require.NoError(t, <-finished)
		s.faults.setOnRead(nil)
		require.Empty(t, s.links(t).Purge)
	})

	t.Run("a settings save, with the loop inside recordTwitchTime", func(t *testing.T) {
		s := newTwitchScene(t)
		s.connected(t, map[string]twitchUser{twDave: daveTwitch})
		s.fake.goLive(daveTwitch, "Live", "Chess", 1, s.now().Add(-time.Minute))
		live := s.p.twitchLive()

		held := newGate(t)
		s.faults.setOnRead(func(key string) {
			if key == kvTwitchAirTotals {
				held.Hold()
			}
		})

		s.p.restartTwitchLive()
		<-held.entered

		cancelled := make(chan struct{})
		live.runLock.Lock()
		cancel := live.cancel
		live.cancel = func() { cancel(); close(cancelled) }
		live.runLock.Unlock()

		cfg := s.p.getConfiguration().Clone()
		cfg.EnableTwitchLive = false
		s.p.setConfiguration(cfg)

		finished := make(chan struct{})
		go func() {
			s.p.restartTwitchLive()
			close(finished)
		}()

		<-cancelled
		held.Release()
		<-finished
		s.faults.setOnRead(nil)

		live.runLock.Lock()
		require.Nil(t, live.cancel, "the loop is gone and nothing replaced it")
		live.runLock.Unlock()
	})
}

// A Twitch connection never unlocks anything (the lock's T7).
func TestATwitchConnectionUnlocksNothing(t *testing.T) {
	s := newTwitchScene(t)
	s.connected(t, map[string]twitchUser{twDan: daveTwitch})

	level, _, err := s.p.accessOf(twDan)
	require.NoError(t, err)
	require.Equal(t, accessLocked, level)

	me := s.me(t, twDan)
	require.Equal(t, "locked", me.Access)
	require.Equal(t, "dave_tv", me.Twitch.Login, "and they can still see, and withdraw, their connection")

	response := s.serve(http.MethodGet, "/api/v1/nowplaying", twDan, web(twDan), "", nil)
	require.Equal(t, http.StatusForbidden, response.Code)
}

// The panel learns of every change through one empty event.
func TestTheTwitchEventIsEmptyAndPersonal(t *testing.T) {
	s := newTwitchScene(t)
	s.connectAs(t, twDave, daveTwitch)

	for _, call := range s.api.Calls {
		if call.Method != "PublishWebSocketEvent" || call.Arguments[0] != wsEventMe {
			continue
		}
		broadcast, ok := call.Arguments[2].(*model.WebsocketBroadcast)
		require.True(t, ok)
		require.Equal(t, twDave, broadcast.UserId)

		encoded, err := json.Marshal(call.Arguments[1])
		require.NoError(t, err)
		require.Equal(t, `{"artwork":{"emblem":false,"ghost":false},"name":"Matty"}`, string(encoded), "nothing about anybody")
	}
}
