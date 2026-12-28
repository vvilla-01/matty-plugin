package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/stretchr/testify/require"
)

// mainChatWorld is a draftsWorld whose server has channels and takes posts,
// with new clips shared in the main chat. Bob is in the teams Home, the
// older, and Work; Dave is in Home. Each team has a Town Square with everybody
// in it, and Home has a private channel Bob is not in and a channel for clips
// that he is in.
type mainChatWorld struct {
	*draftsWorld
	srv *shareServer
}

var (
	workSquare   = channelOf("worksquare")
	clipsChannel = channelOf("clips")
	backRoom     = channelOf("backroom")
)

func newMainChatWorld(t *testing.T) *mainChatWorld {
	t.Helper()

	m := &mainChatWorld{}
	m.draftsWorld = newDraftsWorldOn(t, func(w *clipsWorld) {
		m.srv = newShareServer(t, w)
	})

	// The files are where the shareServer's configuration puts them, which
	// is the one that is answered.
	m.h.root = m.p.clips().writableRoot()
	require.NotEmpty(t, m.h.root)

	m.srv.set(func(srv *shareServer) {
		srv.teamInfo["team-home"] = &model.Team{Id: "team-home", Name: "home", DisplayName: "Home", CreateAt: 1000}
		srv.teamInfo["team-work"] = &model.Team{Id: "team-work", Name: "work", DisplayName: "Work", CreateAt: 2000}
		srv.teams["uid-bob"] = []string{"team-work", "team-home"}
		srv.teams["uid-dave"] = []string{"team-home"}
	})
	m.srv.addChannel(&model.Channel{Id: townSquare, TeamId: "team-home", Type: model.ChannelTypeOpen, Name: "town-square", DisplayName: "The Lounge"}, "uid-bob", "uid-dave")
	m.srv.addChannel(&model.Channel{Id: workSquare, TeamId: "team-work", Type: model.ChannelTypeOpen, Name: "town-square", DisplayName: "Town Square"}, "uid-bob")
	m.srv.addChannel(&model.Channel{Id: clipsChannel, TeamId: "team-home", Type: model.ChannelTypeOpen, Name: "clips", DisplayName: "Clips"}, "uid-bob", "uid-dave")
	m.srv.addChannel(&model.Channel{Id: backRoom, TeamId: "team-home", Type: model.ChannelTypePrivate, Name: "back-room", DisplayName: "Back room"}, "uid-dave")

	m.configure(func(cfg *configuration) { cfg.ShareNewClips = true })

	return m
}

func (m *mainChatWorld) configure(change func(cfg *configuration)) {
	cfg := m.p.getConfiguration().Clone()
	change(cfg)
	m.p.setConfiguration(cfg)
}

// publishOne has Bob make a clip of Dave's stream and publish it, and answers
// what the publish said.
func (m *mainChatWorld) publishOne(t *testing.T) publishedClipView {
	t.Helper()

	draft := m.makeDraft(t, "uid-bob")
	require.Zero(t, m.srv.createCount(), "a draft is nobody else's, and is never posted")

	response := m.publish(t, "uid-bob", draft.ID, publishBody("that jump", 2000, 12000))
	require.Equal(t, http.StatusCreated, response.Code, response.Body.String())

	var view publishedClipView
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &view))
	require.Equal(t, draft.ID, view.ID)
	require.Equal(t, "that jump", view.Title)
	require.Equal(t, view.SharedTo != nil, strings.Contains(response.Body.String(), `"sharedTo"`), "absent, never null")

	return view
}

// draftOf is one of Bob's drafts, as his list of them says it.
func (m *mainChatWorld) draftOf(t *testing.T, id string) draftView {
	t.Helper()

	response := m.call(t, "uid-bob", clipCall{target: clipsPath + "/drafts"})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())

	var list draftListResponse
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &list))
	for _, draft := range list.Drafts {
		if draft.ID == id {
			return draft
		}
	}
	require.Fail(t, "the draft is not listed")

	return draftView{}
}

func (m *mainChatWorld) sharesOf(t *testing.T, clipID string) []string {
	t.Helper()

	entry := m.stored(t).clip(clipID)
	require.NotNil(t, entry, "the clip is published")

	return entry.Shares
}

// A clip is posted in the main chat as it is published: once, as whoever made
// it, as the card a press of Share would have made, and tracked like one, so
// that it says so when the clip goes. It costs its clipper no share.
func TestAPublishedClipIsSharedInTheMainChat(t *testing.T) {
	m := newMainChatWorld(t)

	view := m.publishOne(t)
	require.NotNil(t, view.SharedTo)
	require.Equal(t, townSquare, view.SharedTo.ChannelID, "the main channel of the oldest team")
	require.Equal(t, "The Lounge", view.SharedTo.ChannelName, "by the name it has now")
	require.Equal(t, "Home", view.SharedTo.TeamName, "Bob is in two teams, and each has a Town Square")
	require.False(t, view.NotShared)

	require.Equal(t, 1, m.srv.createCount())
	post := m.srv.post(view.SharedTo.PostID)
	require.NotNil(t, post)
	require.Equal(t, clipPostType, post.Type, "a card, not its plain copy")
	require.Equal(t, "uid-bob", post.UserId)
	require.Equal(t, townSquare, post.ChannelId)
	require.Empty(t, post.RootId)
	require.Equal(t, "🎬 Matty clip · 0:10\nWatch it: https://chat.example.com"+clipLinkPath+view.ID, post.Message, "nothing anybody typed")
	require.Equal(t, view.ID, propText(post.GetProps(), clipPropID))
	require.Equal(t, "that jump", propText(post.GetProps(), clipPropTitle))
	require.Empty(t, propText(post.GetProps(), clipPropNonce), "its pass is spent")
	require.Equal(t, []string{post.Id}, m.sharesOf(t, view.ID))

	_, spent := tokensLeft(m.p.clips().shareLimiter, "uid-bob")
	require.False(t, spent, "no share of theirs is used up")
	requireNoStreamKeys(t, m.clipsWorld, post.Message, string(mustJSON(t, post.GetProps())))

	// A retry of the publish finds the clip and where it was shared, as the
	// list of drafts says it, and posts nothing.
	again := m.publish(t, "uid-bob", view.ID, publishBody("that jump", 2000, 12000))
	require.Equal(t, http.StatusOK, again.Code, again.Body.String())
	var found publishedClipView
	require.NoError(t, json.Unmarshal(again.Body.Bytes(), &found))
	require.Equal(t, view.clipMainShare, found.clipMainShare)
	require.Equal(t, view.clipMainShare, m.draftOf(t, view.ID).clipMainShare)

	// Nor does pressing Share for the same channel straight after.
	pressed := decodeShare(t, m.share(t, "uid-bob", view.ID, townSquare), http.StatusOK)
	require.Equal(t, post.Id, pressed.PostID)
	require.Equal(t, 1, m.srv.createCount())

	// Somewhere else is a share like any other.
	elsewhere := decodeShare(t, m.share(t, "uid-bob", view.ID, clipsChannel), http.StatusCreated)
	require.Equal(t, []string{post.Id, elsewhere.PostID}, m.sharesOf(t, view.ID))

	// Deleted, the clip leaves nothing of itself in the main chat.
	response := m.call(t, "uid-bob", clipCall{method: http.MethodDelete, target: clipsPath + "/clip?id=" + view.ID})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Eventually(t, func() bool {
		return markedGone(m.srv.post(post.Id).GetProps(), clipMarkDeleted)
	}, 5*time.Second, 5*time.Millisecond)
}

// The minute in which Share does not post the clip a second time is counted
// from its post, however long the publish took before that.
func TestASlowPublishLeavesAWholeMinuteBeforeARepeat(t *testing.T) {
	m := newMainChatWorld(t)
	draft := m.makeDraft(t, "uid-bob")

	releaseFirst, err := acquireExportSlot(context.Background())
	require.NoError(t, err)
	releaseSecond, err := acquireExportSlot(context.Background())
	require.NoError(t, err)

	answered := m.publishWaiting(t, context.Background(), "uid-bob", draft.ID, publishBody("that jump", 2000, 12000))
	m.move(m.now().Add(14 * time.Second))
	releaseFirst()
	releaseSecond()

	response := <-answered
	require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
	var view publishedClipView
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &view))
	require.NotNil(t, view.SharedTo)

	m.move(m.now().Add(shareRepeatWindow - time.Second))
	pressed := decodeShare(t, m.share(t, "uid-bob", view.ID, townSquare), http.StatusOK)
	require.Equal(t, view.SharedTo.PostID, pressed.PostID)
	require.Equal(t, 1, m.srv.createCount())
}

// Switched off, a publish posts nothing, asks Mattermost nothing about teams
// or channels, and answers what it always did.
func TestAPublishedClipIsNotSharedWhileThatIsOff(t *testing.T) {
	m := newMainChatWorld(t)
	m.configure(func(cfg *configuration) { cfg.ShareNewClips = false })

	view := m.publishOne(t)
	require.Zero(t, view.clipMainShare, "neither shared nor failed to be")
	require.Zero(t, m.srv.createCount())
	require.Empty(t, m.sharesOf(t, view.ID))
	for _, call := range m.api.Calls {
		require.NotContains(t, []string{"GetTeamsForUser", "GetChannelByName", "GetChannelByNameForTeamName"}, call.Method)
	}
}

// Which channel that is: the one the admin named, and nowhere at all when it
// cannot be found, or else Town Square of the oldest team its clipper is in.
func TestWhichChannelNewClipsAreSharedIn(t *testing.T) {
	const missing = "Could not find the channel new clips are shared in, which is set as team/channel"

	for _, row := range []struct {
		name    string
		channel string
		setUp   func(srv *shareServer)
		want    string
		team    string
		warned  string
	}{
		{name: "named", channel: "home/clips", want: clipsChannel, team: "Home"},
		{name: "named with spaces", channel: " home / clips ", want: clipsChannel, team: "Home"},
		{name: "blank but for spaces", channel: "  ", want: townSquare, team: "Home"},
		{name: "named and not there", channel: "home/gone", warned: missing},
		{name: "named without its team", channel: "clips", warned: missing},
		{name: "named in a team that is not there", channel: "elsewhere/town-square", warned: missing},
		{name: "named and archived", channel: "home/clips", setUp: func(srv *shareServer) { srv.channels[clipsChannel].DeleteAt = 5 }, warned: missing},
		{name: "named in an archived team", channel: "home/clips", setUp: func(srv *shareServer) { srv.teamInfo["team-home"].DeleteAt = 5 }},
		{name: "named in a team they are not in", channel: "home/clips", setUp: func(srv *shareServer) { srv.teams["uid-bob"] = []string{"team-work"} }},
		{name: "in one team", setUp: func(srv *shareServer) { srv.teams["uid-bob"] = []string{"team-work"} }, want: workSquare},
		{name: "the oldest team is archived", setUp: func(srv *shareServer) { srv.teamInfo["team-home"].DeleteAt = 5 }, want: workSquare},
		{name: "teams as old as each other", setUp: func(srv *shareServer) { srv.teamInfo["team-work"].CreateAt = 1000 }, want: townSquare, team: "Home"},
		{name: "in no team", setUp: func(srv *shareServer) { srv.teams["uid-bob"] = nil }},
		{name: "teams unreadable", setUp: func(srv *shareServer) { srv.teamsFail["uid-bob"] = true }, warned: "Could not read somebody's teams to share their new clip"},
		{name: "no main channel", setUp: func(srv *shareServer) { srv.channels[townSquare].Name = "moved" }, warned: "Could not find a team's main channel to share a new clip in"},
	} {
		t.Run(row.name, func(t *testing.T) {
			m := newMainChatWorld(t)
			m.configure(func(cfg *configuration) { cfg.ClipShareChannel = row.channel })
			if row.setUp != nil {
				m.srv.set(row.setUp)
			}

			view := m.publishOne(t)
			if row.warned != "" {
				require.Len(t, logged(m.api, "LogWarn", row.warned), 1)
			}
			if row.want == "" {
				require.Nil(t, view.SharedTo)
				require.True(t, view.NotShared)
				require.Zero(t, m.srv.createCount())
				require.Empty(t, m.sharesOf(t, view.ID))

				return
			}

			require.NotNil(t, view.SharedTo)
			require.Equal(t, row.want, view.SharedTo.ChannelID)
			require.Equal(t, row.team, view.SharedTo.TeamName, "only for somebody in several")
			require.Equal(t, row.want, m.srv.post(view.SharedTo.PostID).ChannelId)
		})
	}
}

// Whatever stops the post, the clip is published and the publish says so; no
// post is left that the clip does not know of; and why is in the log.
func TestAClipThatCannotBeSharedIsStillPublished(t *testing.T) {
	forbidden := model.NewAppError("CreatePost", "app.forbidden", nil, "", http.StatusForbidden)

	for _, row := range []struct {
		name    string
		channel string
		setUp   func(m *mainChatWorld)
		reason  string
	}{
		{name: "not in the channel", channel: "home/back-room", reason: string(clipErrCannotPost)},
		{name: "may not post there", setUp: func(m *mainChatWorld) {
			m.srv.set(func(srv *shareServer) { srv.posters[townSquare]["uid-bob"] = false })
		}, reason: string(clipErrCannotPost)},
		{name: "shared with another server", setUp: func(m *mainChatWorld) {
			m.srv.set(func(srv *shareServer) { srv.channels[townSquare].Shared = model.NewPointer(true) })
		}, reason: string(clipErrCannotPost)},
		{name: "refused by Mattermost", setUp: func(m *mainChatWorld) {
			m.srv.set(func(srv *shareServer) { srv.createFail = forbidden })
		}, reason: string(clipErrCannotPost)},
		{name: "not written down", setUp: func(m *mainChatWorld) {
			m.srv.set(func(srv *shareServer) {
				srv.duringCreate = func() {
					m.faults.lock.Lock()
					defer m.faults.lock.Unlock()

					m.faults.readFails[kvClips] = true
				}
			})
		}, reason: errStore.Error()},
		{name: "a panic", setUp: func(m *mainChatWorld) {
			m.srv.set(func(srv *shareServer) {
				srv.duringCreate = func() { panic("somewhere in Mattermost") }
			})
		}},
	} {
		t.Run(row.name, func(t *testing.T) {
			m := newMainChatWorld(t)
			m.configure(func(cfg *configuration) { cfg.ClipShareChannel = row.channel })
			if row.setUp != nil {
				row.setUp(m)
			}

			view := m.publishOne(t)
			require.Nil(t, view.SharedTo)
			require.True(t, view.NotShared, "its clipper was told it would be")
			require.True(t, m.draftOf(t, view.ID).NotShared)

			m.faults.lock.Lock()
			m.faults.readFails[kvClips] = false
			m.faults.lock.Unlock()

			require.Empty(t, m.sharesOf(t, view.ID))
			m.srv.set(func(srv *shareServer) { require.Empty(t, srv.posts, "nothing is left up") })

			if row.reason == "" {
				require.Len(t, logged(m.api, "LogError", panicLogged), 1)
				return
			}
			lines := logged(m.api, "LogInfo", "A new clip was not shared in the main chat")
			require.Len(t, lines, 1)
			require.Equal(t, row.reason, lines[0][len(lines[0])-1])
			require.Empty(t, logged(m.api, "LogError", panicLogged))

			// Nothing of the attempt is in the way of Share.
			m.srv.set(func(srv *shareServer) { srv.createFail, srv.duringCreate = nil, nil })
			decodeShare(t, m.share(t, "uid-bob", view.ID, clipsChannel), http.StatusCreated)
		})
	}
}

// The snapshot says that publishing shares, so that an editor can say it
// before anybody presses Publish, and says nothing while it does not.
func TestTheSnapshotSaysNewClipsAreShared(t *testing.T) {
	on := clipsViewOf(nil, &configuration{ShareNewClips: true}, true, 0, nil, nil)
	require.Contains(t, string(mustJSON(t, on)), `"shareNew":true`)

	off := clipsViewOf(nil, &configuration{}, true, 0, nil, nil)
	require.NotContains(t, string(mustJSON(t, off)), "shareNew")
}
