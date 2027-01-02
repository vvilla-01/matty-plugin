package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

const (
	announceAdmin   = "uid-victor"
	announceBob     = "uid-bob"
	announceBot     = "uid-bot"
	announceTown    = "chan-town-square"
	announceNews    = "chan-news"
	announceDM      = "chan-dm-victor-bot"
	announceSiteURL = "https://chat.example.test"
)

// announceWorld is one Mattermost: one store, its channels and posts, and a
// clock, which every node made over it shares.
type announceWorld struct {
	lock sync.Mutex

	store  map[string][]byte
	faults *kvFaults

	now      time.Time
	channels map[string]*model.Channel
	posts    map[string]*model.Post
	order    []string
	deleted  []string
	updated  []*model.Post
	joined   map[string]bool

	// Mattermost refuses to put the bot in a channel, or on the team.
	refuseJoin bool
	offTeam    bool

	// CreatePost in this channel panics, as a node stopping mid-pass.
	dieIn string

	// GetPost answers 500 for these posts, as a Mattermost that is not
	// answering.
	brokenPosts map[string]bool
}

func newAnnounceWorld() *announceWorld {
	return &announceWorld{
		store:  map[string][]byte{},
		faults: newKVFaults(),
		// Monday 4 January 2027, 08:00 in London (and in UTC).
		now: time.Date(2027, 1, 4, 8, 0, 0, 0, time.UTC),
		channels: map[string]*model.Channel{
			announceTown: {Id: announceTown, TeamId: "team-villa", Name: "town-square", DisplayName: "Town Square", Type: model.ChannelTypeOpen},
			announceNews: {Id: announceNews, TeamId: "team-villa", Name: "news", DisplayName: "News", Type: model.ChannelTypePrivate},
			"chan-old":   {Id: "chan-old", TeamId: "team-villa", Name: "old", DisplayName: "Old", Type: model.ChannelTypeOpen, DeleteAt: 1},
			"chan-group": {Id: "chan-group", Name: "group", Type: model.ChannelTypeGroup},
		},
		posts:  map[string]*model.Post{},
		joined: map[string]bool{},
	}
}

func (w *announceWorld) clock() time.Time {
	w.lock.Lock()
	defer w.lock.Unlock()

	return w.now
}

func (w *announceWorld) setClock(at time.Time) {
	w.lock.Lock()
	w.now = at
	w.lock.Unlock()
}

// copiesIn is the live posts in a channel, oldest first.
func (w *announceWorld) copiesIn(channelID string) []*model.Post {
	w.lock.Lock()
	defer w.lock.Unlock()

	var found []*model.Post
	for _, id := range w.order {
		post := w.posts[id]
		if post.ChannelId == channelID && post.RootId == "" && post.DeleteAt == 0 {
			found = append(found, post.Clone())
		}
	}

	return found
}

func (w *announceWorld) reply(rootID, userID string) {
	w.lock.Lock()
	defer w.lock.Unlock()

	id := model.NewId()
	w.posts[id] = &model.Post{Id: id, RootId: rootID, UserId: userID, ChannelId: w.posts[rootID].ChannelId, Message: "Thanks!"}
	w.order = append(w.order, id)
}

// node is one plugin over the world, with Post announcements as asked and
// the bot made.
func (w *announceWorld) node(t *testing.T, on bool) *Plugin {
	t.Helper()

	p, _, _ := kvBackedPluginWithFaultsOn(w.store, w.faults)
	api, ok := p.API.(*plugintest.API)
	require.True(t, ok)

	cfg := &configuration{EnableAnnouncements: on}
	p.setConfiguration(cfg)
	p.botUserID = announceBot
	p.announcer().now = w.clock

	api.On("HasPermissionTo", mock.Anything, mock.Anything).Return(func(userID string, _ *model.Permission) bool {
		return userID == announceAdmin
	})
	api.On("GetUser", mock.Anything).Return(func(userID string) (*model.User, *model.AppError) {
		return &model.User{Id: userID, Username: "victor", Timezone: model.StringMap{"useAutomaticTimezone": "false", "manualTimezone": "Europe/London"}}, nil
	}).Maybe()
	api.On("GetConfig").Return(func() *model.Config {
		site := announceSiteURL
		cfg := &model.Config{}
		cfg.ServiceSettings.SiteURL = &site

		return cfg
	}).Maybe()
	api.On("GetTeam", mock.Anything).Return(&model.Team{Id: "team-villa", Name: "town", DisplayName: "Villa"}, nil).Maybe()
	api.On("GetChannel", mock.Anything).Return(func(channelID string) (*model.Channel, *model.AppError) {
		w.lock.Lock()
		defer w.lock.Unlock()

		if channel, known := w.channels[channelID]; known {
			copied := *channel
			return &copied, nil
		}

		return nil, model.NewAppError("GetChannel", "app.channel.missing", nil, "", http.StatusNotFound)
	}).Maybe()
	api.On("GetTeamMember", mock.Anything, mock.Anything).Return(func(_, _ string) (*model.TeamMember, *model.AppError) {
		w.lock.Lock()
		defer w.lock.Unlock()

		if w.offTeam {
			return nil, model.NewAppError("GetTeamMember", "app.team.member.missing", nil, "", http.StatusNotFound)
		}

		return &model.TeamMember{}, nil
	}).Maybe()
	api.On("CreateTeamMember", mock.Anything, mock.Anything).Return(nil, model.NewAppError("CreateTeamMember", "app.team.join.refused", nil, "", http.StatusForbidden)).Maybe()
	api.On("GetChannelMember", mock.Anything, mock.Anything).Return(func(channelID, _ string) (*model.ChannelMember, *model.AppError) {
		w.lock.Lock()
		defer w.lock.Unlock()

		if w.joined[channelID] {
			return &model.ChannelMember{}, nil
		}

		return nil, model.NewAppError("GetChannelMember", "app.channel.member.missing", nil, "", http.StatusNotFound)
	}).Maybe()
	api.On("AddChannelMember", mock.Anything, mock.Anything).Return(func(channelID, _ string) (*model.ChannelMember, *model.AppError) {
		w.lock.Lock()
		defer w.lock.Unlock()

		if w.refuseJoin {
			return nil, model.NewAppError("AddChannelMember", "app.channel.join.refused", nil, "", http.StatusForbidden)
		}
		w.joined[channelID] = true

		return &model.ChannelMember{}, nil
	}).Maybe()
	api.On("GetDirectChannel", announceAdmin, announceBot).Return(&model.Channel{Id: announceDM, Type: model.ChannelTypeDirect}, nil).Maybe()
	api.On("CreatePost", mock.Anything).Return(func(post *model.Post) (*model.Post, *model.AppError) {
		w.lock.Lock()
		defer w.lock.Unlock()

		if w.dieIn != "" && post.ChannelId == w.dieIn {
			panic("the node stopped")
		}

		created := post.Clone()
		created.Id = model.NewId()
		created.CreateAt = w.now.UnixMilli()
		w.posts[created.Id] = created
		w.order = append(w.order, created.Id)

		return created.Clone(), nil
	}).Maybe()
	api.On("GetPost", mock.Anything).Return(func(postID string) (*model.Post, *model.AppError) {
		w.lock.Lock()
		defer w.lock.Unlock()

		if w.brokenPosts[postID] {
			return nil, model.NewAppError("GetPost", "app.post.broken", nil, "", http.StatusInternalServerError)
		}
		if post, known := w.posts[postID]; known {
			return post.Clone(), nil
		}

		return nil, model.NewAppError("GetPost", "app.post.missing", nil, "", http.StatusNotFound)
	}).Maybe()
	api.On("UpdatePost", mock.Anything).Return(func(post *model.Post) (*model.Post, *model.AppError) {
		w.lock.Lock()
		defer w.lock.Unlock()

		w.posts[post.Id] = post.Clone()
		w.updated = append(w.updated, post.Clone())

		return post.Clone(), nil
	}).Maybe()
	api.On("GetPostThread", mock.Anything).Return(func(postID string) (*model.PostList, *model.AppError) {
		w.lock.Lock()
		defer w.lock.Unlock()

		root, known := w.posts[postID]
		if !known || root.DeleteAt != 0 {
			return nil, model.NewAppError("GetPostThread", "app.post.missing", nil, "", http.StatusNotFound)
		}
		list := model.NewPostList()
		list.AddPost(root.Clone())
		for _, post := range w.posts {
			if post.RootId == postID {
				list.AddPost(post.Clone())
			}
		}

		return list, nil
	}).Maybe()
	api.On("KVList", mock.Anything, mock.Anything).Return(func(page, perPage int) ([]string, *model.AppError) {
		w.faults.lock.Lock()
		defer w.faults.lock.Unlock()

		keys := make([]string, 0, len(w.store))
		for key := range w.store {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		if page*perPage >= len(keys) {
			return []string{}, nil
		}

		return keys[page*perPage : min(len(keys), (page+1)*perPage)], nil
	}).Maybe()
	api.On("DeletePost", mock.Anything).Return(func(postID string) *model.AppError {
		w.lock.Lock()
		defer w.lock.Unlock()

		w.deleted = append(w.deleted, postID)
		for _, post := range w.posts {
			if post.Id == postID || post.RootId == postID {
				post.DeleteAt = 1
			}
		}

		return nil
	}).Maybe()

	return p
}

func announceCall(t *testing.T, handler func(http.ResponseWriter, *http.Request, string), method, target, userID string, body any) *httptest.ResponseRecorder {
	t.Helper()

	var reader *strings.Reader
	switch typed := body.(type) {
	case nil:
		reader = strings.NewReader("")
	case []byte:
		reader = strings.NewReader(string(typed))
	default:
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		reader = strings.NewReader(string(raw))
	}

	recorder := httptest.NewRecorder()
	handler(recorder, httptest.NewRequest(method, target, reader), userID)

	return recorder
}

// saveAnnouncement makes or changes one through the console's route.
func saveAnnouncement(t *testing.T, p *Plugin, method string, a announcement, editLast bool) announceSaved {
	t.Helper()

	recorder := announceCall(t, p.handleAnnouncements, method, "/api/v1/admin/announcements", announceAdmin, announceSaveRequest{Announcement: a, EditLast: editLast})
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())

	var saved announceSaved
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &saved))

	return saved
}

func announceRefusal(t *testing.T, recorder *httptest.ResponseRecorder) string {
	t.Helper()

	var answer errorResponse
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &answer), recorder.Body.String())

	return answer.Error
}

// mollyNotice is the owner's example: a weekly reminder on Mondays at 09:00
// in London, with a card.
func mollyNotice() announcement {
	return announcement{
		Name:     "Molly reminder",
		Channels: []string{announceTown},
		Message:  "Time to check for updates.",
		Card: announceCard{
			Color:      "#1c58d9",
			AuthorName: "Server news",
			AuthorIcon: "https://example.com/icon.png",
			Title:      "Get Molly from Obtainium",
			TitleLink:  "https://example.com/molly",
			Text:       "1. Open Obtainium.\n2. Add the app.",
			Fields:     []announceField{{Title: "Needs", Value: "Android 8 or newer", Short: true}},
			Thumb:      "https://example.com/molly.png",
			Footer:     "Asked by Alice",
		},
		Schedule: announceSchedule{Kind: announceWeekly, Zone: "Europe/London", Date: "2027-01-01", Time: "09:00", Weekdays: []int{1}},
	}
}

func historyOf(t *testing.T, p *Plugin, id string) []announceCopy {
	t.Helper()

	copies, err := p.announceHistory(id)
	require.NoError(t, err)

	return copies
}

// Each time it is due posts once, with two nodes over one store passing at
// the same moment, and again and again after.
func TestAnAnnouncementPostsOnceAcrossNodes(t *testing.T) {
	w := newAnnounceWorld()
	first := w.node(t, true)
	second := w.node(t, true)

	saved := saveAnnouncement(t, first, http.MethodPost, mollyNotice(), false)

	w.setClock(time.Date(2027, 1, 4, 9, 0, 2, 0, time.UTC))
	for round := 0; round < 3; round++ {
		var wg sync.WaitGroup
		for _, p := range []*Plugin{first, second, first, second} {
			wg.Add(1)
			go func(p *Plugin) {
				defer wg.Done()
				p.announceTick(w.clock())
			}(p)
		}
		wg.Wait()
	}

	copies := w.copiesIn(announceTown)
	require.Len(t, copies, 1, "one copy, whichever node won")
	require.Equal(t, announceBot, copies[0].UserId)
	require.Equal(t, saved.Announcement.ID, copies[0].GetProp(announceProp))

	// A fresh node, as after a restart, finds it claimed too.
	w.node(t, true).announceTick(w.clock())
	require.Len(t, w.copiesIn(announceTown), 1)

	history := historyOf(t, first, saved.Announcement.ID)
	require.Len(t, history, 1)
	require.Equal(t, copyPosted, history[0].State)
	require.Equal(t, copyScheduled, history[0].How)

	w.setClock(time.Date(2027, 1, 11, 9, 0, 2, 0, time.UTC))
	second.announceTick(w.clock())
	first.announceTick(w.clock())
	require.Len(t, w.copiesIn(announceTown), 2, "next Monday's")
}

// The three ways a time already past could post at once, and none does.
func TestANewAnnouncementPostsNothingForATimeAlreadyPast(t *testing.T) {
	w := newAnnounceWorld()
	p := w.node(t, true)

	// Made at 10:00 on a Monday, for Mondays at 09:00.
	w.setClock(time.Date(2027, 1, 4, 10, 0, 0, 0, time.UTC))
	saveAnnouncement(t, p, http.MethodPost, mollyNotice(), false)

	w.setClock(time.Date(2027, 1, 4, 10, 1, 2, 0, time.UTC))
	p.announceTick(w.clock())
	require.Empty(t, w.copiesIn(announceTown))

	w.setClock(time.Date(2027, 1, 11, 9, 0, 2, 0, time.UTC))
	p.announceTick(w.clock())
	require.Len(t, w.copiesIn(announceTown), 1, "from its next time on")
}

func TestMovingTheTimeAfterTodaysCopyPostsNoSecond(t *testing.T) {
	w := newAnnounceWorld()
	p := w.node(t, true)

	saved := saveAnnouncement(t, p, http.MethodPost, mollyNotice(), false)
	w.setClock(time.Date(2027, 1, 4, 9, 0, 2, 0, time.UTC))
	p.announceTick(w.clock())
	require.Len(t, w.copiesIn(announceTown), 1)

	// At 10:00, moved to 09:30: a time today that has passed, and a key of
	// its own that nobody has claimed.
	w.setClock(time.Date(2027, 1, 4, 10, 0, 0, 0, time.UTC))
	moved := saved.Announcement.announcement
	moved.Schedule.Time = "09:30"
	saveAnnouncement(t, p, http.MethodPut, moved, false)

	w.setClock(time.Date(2027, 1, 4, 10, 1, 2, 0, time.UTC))
	p.announceTick(w.clock())
	w.node(t, true).announceTick(w.clock())
	require.Len(t, w.copiesIn(announceTown), 1)

	w.setClock(time.Date(2027, 1, 11, 9, 30, 2, 0, time.UTC))
	p.announceTick(w.clock())
	require.Len(t, w.copiesIn(announceTown), 2, "at the new time next week")

	// Changing anything but the schedule leaves when it is due alone.
	before, err := p.loadAnnouncement(saved.Announcement.ID)
	require.NoError(t, err)
	renamed := *before
	renamed.Name = "Molly, weekly"
	w.setClock(time.Date(2027, 1, 12, 9, 0, 0, 0, time.UTC))
	saveAnnouncement(t, p, http.MethodPut, renamed, false)
	after, err := p.loadAnnouncement(saved.Announcement.ID)
	require.NoError(t, err)
	require.Equal(t, before.DueFrom, after.DueFrom)
}

// The store takes a NUL in no key and answers as if it were down, so it is not
// asked: an id with one in it is no announcement's.
func TestAnIDWithANULIsNoAnnouncements(t *testing.T) {
	w := newAnnounceWorld()
	p := w.node(t, true)
	const id = "a\x00"
	w.faults.failRead(announceDocKey(id))
	w.faults.failRead(announceHistoryKey(id))

	body := map[string]any{"id": id, "paused": true}
	require.Equal(t, http.StatusNotFound, announceCall(t, p.handleAnnouncementPause, http.MethodPost, "/api/v1/admin/announcements/pause", announceAdmin, body).Code)
	require.Equal(t, http.StatusNotFound, announceCall(t, p.handleAnnouncementNow, http.MethodPost, "/api/v1/admin/announcements/now", announceAdmin, body).Code)
	require.Equal(t, http.StatusBadRequest, announceCall(t, p.handleAnnouncementHistory, http.MethodGet, "/api/v1/admin/announcements/history?id=a%00", announceAdmin, nil).Code)
	require.Equal(t, http.StatusBadRequest, announceCall(t, p.handleAnnouncements, http.MethodDelete, "/api/v1/admin/announcements?id=a%00", announceAdmin, nil).Code)
}

func TestResumingPostsNothingForTheTimePaused(t *testing.T) {
	w := newAnnounceWorld()
	p := w.node(t, true)
	saved := saveAnnouncement(t, p, http.MethodPost, mollyNotice(), false)

	pause := func(paused bool) {
		recorder := announceCall(t, p.handleAnnouncementPause, http.MethodPost, "/api/v1/admin/announcements/pause", announceAdmin,
			map[string]any{"id": saved.Announcement.ID, "paused": paused})
		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	}

	w.setClock(time.Date(2027, 1, 4, 8, 30, 0, 0, time.UTC))
	pause(true)
	w.setClock(time.Date(2027, 1, 4, 9, 0, 2, 0, time.UTC))
	p.announceTick(w.clock())
	require.Empty(t, w.copiesIn(announceTown), "paused")

	w.setClock(time.Date(2027, 1, 4, 10, 0, 0, 0, time.UTC))
	pause(false)
	w.setClock(time.Date(2027, 1, 4, 10, 1, 2, 0, time.UTC))
	p.announceTick(w.clock())
	require.Empty(t, w.copiesIn(announceTown), "resumed, nothing for 09:00")

	w.setClock(time.Date(2027, 1, 11, 9, 0, 2, 0, time.UTC))
	p.announceTick(w.clock())
	require.Len(t, w.copiesIn(announceTown), 1)
}

// hookedAnnounceNode is a node whose settings come through the real
// OnConfigurationChange of an active plugin, with Post announcements off.
// Changing the map and calling the hook again is a Save.
func hookedAnnounceNode(t *testing.T, w *announceWorld) (*Plugin, map[string]any) {
	t.Helper()

	p := w.node(t, false)
	api, ok := p.API.(*plugintest.API)
	require.True(t, ok)

	saved := map[string]any{"enableannouncements": false, "broadcastboxurl": ""}
	api.On("LoadPluginConfiguration", mock.Anything).Run(func(args mock.Arguments) {
		loadAsMattermost(t, args.Get(0), saved)
	}).Return(nil)
	api.On("PublishWebSocketEvent", mock.Anything, mock.Anything, mock.Anything).Return().Maybe()

	require.NoError(t, p.OnConfigurationChange())
	p.activatedLock.Lock()
	p.activated = true
	p.activatedLock.Unlock()
	t.Cleanup(p.stopPoller)
	require.NoError(t, p.OnConfigurationChange())

	return p, saved
}

func TestSwitchingAnnouncementsOnPostsNothingFromWhileTheyWereOff(t *testing.T) {
	w := newAnnounceWorld()
	p, saved := hookedAnnounceNode(t, w)
	saveAnnouncement(t, p, http.MethodPost, mollyNotice(), false)

	w.setClock(time.Date(2027, 1, 4, 9, 0, 2, 0, time.UTC))
	p.announceTick(w.clock())
	require.Empty(t, w.copiesIn(announceTown), "off")

	w.setClock(time.Date(2027, 1, 4, 10, 0, 0, 0, time.UTC))
	saved["enableannouncements"] = true
	require.NoError(t, p.OnConfigurationChange())

	w.setClock(time.Date(2027, 1, 4, 10, 1, 2, 0, time.UTC))
	p.announceTick(w.clock())
	require.Empty(t, w.copiesIn(announceTown), "09:00 was while they were off")

	w.setClock(time.Date(2027, 1, 11, 9, 0, 2, 0, time.UTC))
	p.announceTick(w.clock())
	require.Len(t, w.copiesIn(announceTown), 1)
}

// A pass that runs while the Save that switches announcements on is still
// in the hook (here while it waits for the poller to stop) posts nothing
// from while they were off.
func TestAPassDuringTheSaveThatSwitchesAnnouncementsOnPostsNothingFromBefore(t *testing.T) {
	w := newAnnounceWorld()
	p, saved := hookedAnnounceNode(t, w)
	saveAnnouncement(t, p, http.MethodPost, mollyNotice(), false)

	w.setClock(time.Date(2027, 1, 4, 9, 0, 2, 0, time.UTC))
	p.announceTick(w.clock())
	require.Empty(t, w.copiesIn(announceTown), "off at 09:00")

	// A poller that is running: the hook stops it and waits for it to
	// finish, and the 10:00:02 pass runs while it waits.
	stopping := make(chan struct{})
	stopped := make(chan struct{})
	p.pollerLock.Lock()
	cancel := p.pollerCancel
	p.pollerCancel = func() {
		if cancel != nil {
			cancel()
		}
		close(stopping)
	}
	running := p.pollerDone
	p.pollerDone = stopped
	p.pollerLock.Unlock()

	w.setClock(time.Date(2027, 1, 4, 10, 0, 1, 0, time.UTC))
	saved["enableannouncements"] = true
	hooked := make(chan error, 1)
	go func() { hooked <- p.OnConfigurationChange() }()

	<-stopping
	require.True(t, p.getConfiguration().EnableAnnouncements)
	w.setClock(time.Date(2027, 1, 4, 10, 0, 2, 0, time.UTC))
	p.announceTick(w.clock())
	if running != nil {
		<-running
	}
	close(stopped)
	require.NoError(t, <-hooked)

	require.Empty(t, w.copiesIn(announceTown), "09:00 was while announcements were off")
}

// A claim the store does not answer leaves the time for the next pass, which
// posts it once the store answers again, with one warning in the log for
// each stretch of failures.
func TestATimeWhoseClaimTheStoreDidNotAnswerIsTriedAgain(t *testing.T) {
	w := newAnnounceWorld()
	p := w.node(t, true)
	saved := saveAnnouncement(t, p, http.MethodPost, mollyNotice(), false)
	id := saved.Announcement.ID

	warnings := func() int {
		count := 0
		for _, call := range p.API.(*plugintest.API).Calls {
			if call.Method == "LogWarn" && strings.HasPrefix(call.Arguments.String(0), "Could not claim an announcement's time") {
				count++
			}
		}

		return count
	}

	key := announceSentKey(id, time.Date(2027, 1, 4, 9, 0, 0, 0, time.UTC))
	w.faults.failWrite(key)
	for _, at := range []time.Time{time.Date(2027, 1, 4, 9, 0, 2, 0, time.UTC), time.Date(2027, 1, 4, 9, 1, 2, 0, time.UTC)} {
		w.setClock(at)
		p.announceTick(w.clock())
	}
	require.Empty(t, w.copiesIn(announceTown))
	require.Empty(t, historyOf(t, p, id))
	require.Equal(t, 1, warnings())

	w.faults.healWrite(key)
	w.setClock(time.Date(2027, 1, 4, 9, 2, 2, 0, time.UTC))
	p.announceTick(w.clock())
	require.Len(t, w.copiesIn(announceTown), 1)
	history := historyOf(t, p, id)
	require.Len(t, history, 1)
	require.Equal(t, time.Date(2027, 1, 4, 9, 0, 0, 0, time.UTC).UnixMilli(), history[0].For)

	// The store answered, so a new failure the next Monday warns again.
	next := announceSentKey(id, time.Date(2027, 1, 11, 9, 0, 0, 0, time.UTC))
	w.faults.failWrite(next)
	w.setClock(time.Date(2027, 1, 11, 9, 0, 2, 0, time.UTC))
	p.announceTick(w.clock())
	require.Len(t, w.copiesIn(announceTown), 1)
	require.Equal(t, 2, warnings())
}

// An older time whose claim the store did not answer holds back the newer
// ones, so the next pass still records the older one.
func TestAnOlderTimeWhoseClaimFailedHoldsBackTheNewerOne(t *testing.T) {
	w := newAnnounceWorld()
	p := w.node(t, true)
	daily := mollyNotice()
	daily.Schedule = announceSchedule{Kind: announceDays, Zone: "Europe/London", Date: "2027-01-01", Time: "09:00", Every: 1}
	saved := saveAnnouncement(t, p, http.MethodPost, daily, false)
	id := saved.Announcement.ID

	// Down from before 09:00 on Monday to 10:00 on Tuesday, and Monday's
	// claim meets a store that does not answer.
	monday := announceSentKey(id, time.Date(2027, 1, 4, 9, 0, 0, 0, time.UTC))
	tuesday := announceSentKey(id, time.Date(2027, 1, 5, 9, 0, 0, 0, time.UTC))
	w.faults.failWrite(monday)
	w.setClock(time.Date(2027, 1, 5, 10, 0, 0, 0, time.UTC))
	p.announceTick(w.clock())
	require.Empty(t, w.copiesIn(announceTown))
	require.Empty(t, historyOf(t, p, id))
	w.faults.lock.Lock()
	_, claimed := w.store[tuesday]
	w.faults.lock.Unlock()
	require.False(t, claimed, "Tuesday is not claimed in that pass")

	w.faults.healWrite(monday)
	w.setClock(time.Date(2027, 1, 5, 10, 1, 0, 0, time.UTC))
	p.announceTick(w.clock())
	require.Len(t, w.copiesIn(announceTown), 1, "Tuesday's, an hour late")
	history := historyOf(t, p, id)
	require.Len(t, history, 2)
	require.Equal(t, copyPosted, history[0].State)
	require.Equal(t, time.Date(2027, 1, 5, 9, 0, 0, 0, time.UTC).UnixMilli(), history[0].For)
	require.Equal(t, copyMissed, history[1].State)
	require.Equal(t, time.Date(2027, 1, 4, 9, 0, 0, 0, time.UTC).UnixMilli(), history[1].For)
}

// While the server was down: under 6 hours late it posts, later it is
// recorded as missed, and of several times missed only the newest can post.
func TestATimeMissedPostsLateUnderSixHoursAndIsRecordedAfter(t *testing.T) {
	t.Run("late", func(t *testing.T) {
		w := newAnnounceWorld()
		p := w.node(t, true)
		saved := saveAnnouncement(t, p, http.MethodPost, mollyNotice(), false)

		w.setClock(time.Date(2027, 1, 4, 14, 59, 0, 0, time.UTC))
		p.announceTick(w.clock())
		require.Len(t, w.copiesIn(announceTown), 1)
		history := historyOf(t, p, saved.Announcement.ID)
		require.Equal(t, copyLate, history[0].How)
		require.Equal(t, time.Date(2027, 1, 4, 9, 0, 0, 0, time.UTC).UnixMilli(), history[0].For)
	})

	t.Run("missed", func(t *testing.T) {
		w := newAnnounceWorld()
		p := w.node(t, true)
		saved := saveAnnouncement(t, p, http.MethodPost, mollyNotice(), false)

		w.setClock(time.Date(2027, 1, 4, 15, 0, 0, 0, time.UTC))
		p.announceTick(w.clock())
		w.node(t, true).announceTick(w.clock())
		require.Empty(t, w.copiesIn(announceTown))

		history := historyOf(t, p, saved.Announcement.ID)
		require.Len(t, history, 1, "recorded once")
		require.Equal(t, copyMissed, history[0].State)
		require.Equal(t, copyMissedText, history[0].Note)
	})

	t.Run("several", func(t *testing.T) {
		w := newAnnounceWorld()
		p := w.node(t, true)
		daily := mollyNotice()
		daily.Schedule = announceSchedule{Kind: announceDays, Zone: "Europe/London", Date: "2027-01-01", Time: "09:00", Every: 1}
		saved := saveAnnouncement(t, p, http.MethodPost, daily, false)

		// Down from before 09:00 on Monday to 10:00 on Thursday.
		w.setClock(time.Date(2027, 1, 7, 10, 0, 0, 0, time.UTC))
		p.announceTick(w.clock())
		require.Len(t, w.copiesIn(announceTown), 1, "Thursday's, an hour late")

		history := historyOf(t, p, saved.Announcement.ID)
		require.Len(t, history, 4)
		require.Equal(t, copyPosted, history[0].State)
		for _, line := range history[1:] {
			require.Equal(t, copyMissed, line.State, "Monday's, Tuesday's and Wednesday's")
		}
	})
}

// Removing the previous copy never takes members' replies with it.
func TestRemovingThePreviousCopyKeepsOneSomebodyRepliedTo(t *testing.T) {
	w := newAnnounceWorld()
	p := w.node(t, true)
	notice := mollyNotice()
	notice.RemovePrevious = true
	saved := saveAnnouncement(t, p, http.MethodPost, notice, false)

	tick := func(day int) {
		w.setClock(time.Date(2027, 1, day, 9, 0, 2, 0, time.UTC))
		p.announceTick(w.clock())
	}

	tick(4)
	first := w.copiesIn(announceTown)[0]
	w.reply(first.Id, announceBob)

	tick(11)
	require.Len(t, w.copiesIn(announceTown), 2, "the first is kept: Bob replied to it")
	require.Empty(t, w.deleted)
	history := historyOf(t, p, saved.Announcement.ID)
	require.Equal(t, announceKeptRepliesText, history[1].Note)
	require.Equal(t, copyPosted, history[1].State)

	// A reply by the bot alone does not keep one.
	second := w.copiesIn(announceTown)[1]
	w.reply(second.Id, announceBot)

	tick(18)
	require.Equal(t, []string{second.Id}, w.deleted)
	live := w.copiesIn(announceTown)
	require.Len(t, live, 2)
	require.Equal(t, first.Id, live[0].Id)

	history = historyOf(t, p, saved.Announcement.ID)
	require.Equal(t, copyRemoved, history[1].State)
	require.Equal(t, copyPosted, history[0].State)
}

func TestPinningTheNewestTakesThePinOffTheOneBefore(t *testing.T) {
	w := newAnnounceWorld()
	p := w.node(t, true)
	notice := mollyNotice()
	notice.PinNewest = true
	saved := saveAnnouncement(t, p, http.MethodPost, notice, false)

	w.setClock(time.Date(2027, 1, 4, 9, 0, 2, 0, time.UTC))
	p.announceTick(w.clock())
	w.setClock(time.Date(2027, 1, 11, 9, 0, 2, 0, time.UTC))
	p.announceTick(w.clock())

	copies := w.copiesIn(announceTown)
	require.Len(t, copies, 2)
	require.False(t, copies[0].IsPinned)
	require.True(t, copies[1].IsPinned)

	history := historyOf(t, p, saved.Announcement.ID)
	require.True(t, history[0].Pinned)
	require.False(t, history[1].Pinned)
}

func TestEditingTheLastCopyChangesItInPlace(t *testing.T) {
	w := newAnnounceWorld()
	p := w.node(t, true)
	saved := saveAnnouncement(t, p, http.MethodPost, mollyNotice(), false)

	w.setClock(time.Date(2027, 1, 4, 9, 0, 2, 0, time.UTC))
	p.announceTick(w.clock())

	changed := saved.Announcement.announcement
	changed.Message = "Updated: time to check for updates."
	answer := saveAnnouncement(t, p, http.MethodPut, changed, true)
	require.Equal(t, 1, answer.Edited)

	copies := w.copiesIn(announceTown)
	require.Len(t, copies, 1, "edited, not posted again")
	require.Equal(t, "Updated: time to check for updates.", copies[0].Message)
	require.NotZero(t, historyOf(t, p, saved.Announcement.ID)[0].Edited)

	// Without asking, a saved change leaves the copy alone.
	changed.Message = "Again."
	saveAnnouncement(t, p, http.MethodPut, changed, false)
	require.Equal(t, "Updated: time to check for updates.", w.copiesIn(announceTown)[0].Message)
}

// A copy is a message with one message attachment, as Mattermost's apps and
// Matty draw it, by the bot, marked with the announcement's id; @here or
// @channel is chosen and goes first, and the bot is put in the channel so it
// notifies.
func TestACopyIsAMessageWithACardThatNotifiesAsChosen(t *testing.T) {
	w := newAnnounceWorld()
	p := w.node(t, true)
	notice := mollyNotice()
	notice.Notify = announceNotifyChannel
	notice.Channels = []string{announceTown, announceNews}
	saved := saveAnnouncement(t, p, http.MethodPost, notice, false)

	recorder := announceCall(t, p.handleAnnouncementNow, http.MethodPost, "/api/v1/admin/announcements/now", announceAdmin, map[string]string{"id": saved.Announcement.ID})
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())

	for _, channelID := range []string{announceTown, announceNews} {
		copies := w.copiesIn(channelID)
		require.Len(t, copies, 1, channelID)
		post := copies[0]
		require.Equal(t, "@channel\nTime to check for updates.", post.Message)
		require.Equal(t, model.PostTypeMessageAttachment, post.Type)

		attachments := post.Attachments()
		require.Len(t, attachments, 1)
		card := attachments[0]
		require.Equal(t, "Get Molly from Obtainium", card.Title)
		require.Equal(t, "https://example.com/molly", card.TitleLink)
		require.Equal(t, "Server news", card.AuthorName)
		require.Equal(t, "https://example.com/icon.png", card.AuthorIcon)
		require.Equal(t, "https://example.com/molly.png", card.ThumbURL)
		require.Equal(t, "Get Molly from Obtainium", card.Fallback, "previews and pushes have words")
		require.Len(t, card.Fields, 1)
		// Checked as Mattermost checks a post, with the ids it would have.
		checked := post.Clone()
		checked.UserId, checked.ChannelId, checked.UpdateAt = model.NewId(), model.NewId(), checked.CreateAt
		require.Nil(t, checked.IsValid(100000), "Mattermost would take it")
		require.True(t, w.joined[channelID], "the bot is in the channel, so its @channel notifies")
	}

	history := historyOf(t, p, saved.Announcement.ID)
	require.Len(t, history, 2)
	require.Equal(t, copyNow, history[0].How)
}

func TestATestGoesToTheAdminAloneAndNotifiesNobody(t *testing.T) {
	w := newAnnounceWorld()
	p := w.node(t, false)
	draft := mollyNotice()
	draft.Notify = announceNotifyHere
	draft.Channels = nil

	recorder := announceCall(t, p.handleAnnouncementTest, http.MethodPost, "/api/v1/admin/announcements/test", announceAdmin, announceSaveRequest{Announcement: draft})
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())

	copies := w.copiesIn(announceDM)
	require.Len(t, copies, 1, "while announcements are off, too")
	require.Equal(t, "Time to check for updates.", copies[0].Message, "no @here")
	require.Empty(t, w.copiesIn(announceTown))

	for i := 0; i < 9; i++ {
		announceCall(t, p.handleAnnouncementTest, http.MethodPost, "/api/v1/admin/announcements/test", announceAdmin, announceSaveRequest{Announcement: draft})
	}
	recorder = announceCall(t, p.handleAnnouncementTest, http.MethodPost, "/api/v1/admin/announcements/test", announceAdmin, announceSaveRequest{Announcement: draft})
	require.Equal(t, http.StatusTooManyRequests, recorder.Code, "ten a minute")
}

func TestPostNowWaitsForAnnouncementsToBeOn(t *testing.T) {
	w := newAnnounceWorld()
	p := w.node(t, false)
	saved := saveAnnouncement(t, p, http.MethodPost, mollyNotice(), false)

	recorder := announceCall(t, p.handleAnnouncementNow, http.MethodPost, "/api/v1/admin/announcements/now", announceAdmin, map[string]string{"id": saved.Announcement.ID})
	require.Equal(t, http.StatusConflict, recorder.Code)
	require.Equal(t, announceOffText, announceRefusal(t, recorder))
	require.Empty(t, w.copiesIn(announceTown))
}

func TestOnlyASystemAdminManagesAnnouncements(t *testing.T) {
	w := newAnnounceWorld()
	p := w.node(t, true)

	routes := []struct {
		handler func(http.ResponseWriter, *http.Request, string)
		method  string
	}{
		{p.handleAnnouncements, http.MethodGet},
		{p.handleAnnouncements, http.MethodPost},
		{p.handleAnnouncements, http.MethodPut},
		{p.handleAnnouncements, http.MethodDelete},
		{p.handleAnnouncementPause, http.MethodPost},
		{p.handleAnnouncementTest, http.MethodPost},
		{p.handleAnnouncementNow, http.MethodPost},
		{p.handleAnnouncementHistory, http.MethodGet},
		{p.handleAnnouncementImage, http.MethodPost},
		{p.handleAnnouncementChannels, http.MethodGet},
	}
	for _, route := range routes {
		recorder := announceCall(t, route.handler, route.method, "/api/v1/admin/announcements?id=x&q=town", announceBob, mollyNotice())
		require.Equal(t, http.StatusForbidden, recorder.Code)
		require.Equal(t, announceAdminText, announceRefusal(t, recorder))
	}
	require.Empty(t, w.store)
}

func TestWhatCannotBeSavedIsRefusedInTheEditorsWords(t *testing.T) {
	w := newAnnounceWorld()
	p := w.node(t, true)

	cases := []struct {
		change func(a *announcement)
		want   string
	}{
		{func(a *announcement) { a.Name = " " }, announceNameText},
		{func(a *announcement) { a.Channels = nil }, announceChannelsText},
		{func(a *announcement) { a.Channels = []string{"chan-gone"} }, announceChannelText},
		{func(a *announcement) { a.Channels = []string{"chan-old"} }, announceArchivedText},
		{func(a *announcement) { a.Channels = []string{"chan-group"} }, announceChannelKind},
		{func(a *announcement) { a.Message, a.Card = "", announceCard{} }, announceEmptyText},
		{func(a *announcement) { a.Message = "Hello @channel" }, announceMentionText},
		{func(a *announcement) { a.Card.Text = "@here look" }, announceMentionText},
		{func(a *announcement) { a.Card.Fields[0].Value = "(@ALL)" }, announceMentionText},
		// Mattermost trims these marks off a word, so each still notifies.
		{func(a *announcement) { a.Message = "Reminder for _@channel_: update Molly" }, announceMentionText},
		{func(a *announcement) { a.Card.Pretext = "Reminder -@here" }, announceMentionText},
		{func(a *announcement) { a.Card.Text = "See .@all" }, announceMentionText},
		// Mattermost also trims these marks off the end of a word.
		{func(a *announcement) { a.Message = "Update @channel: now" }, announceMentionText},
		{func(a *announcement) { a.Message = "Thanks @all." }, announceMentionText},
		{func(a *announcement) { a.Message = "Hi @here-" }, announceMentionText},
		{func(a *announcement) { a.Message = "Hi @channel, look" }, announceMentionText},
		{func(a *announcement) { a.Message = "Anyone @here?" }, announceMentionText},
		{func(a *announcement) { a.Message = "Hi @ALL!" }, announceMentionText},
		{func(a *announcement) { a.Notify = "everybody" }, announceNotifyText},
		{func(a *announcement) { a.Card.Thumb = "http://example.com/molly.png" }, announcePictureText},
		{func(a *announcement) { a.Card.Image = "https://user:secret@example.com/a.png" }, announcePictureText},
		{func(a *announcement) { a.Card.AuthorIcon = "/plugins/ceo.villa.matty/static/announce/0123456789abcdef" }, announcePictureText},
		{func(a *announcement) { a.Card.TitleLink = "obtainium://add/example.com" }, announceCardLinkText},
		{func(a *announcement) { a.Card.Title = "" }, announceTitleLinkText},
		{func(a *announcement) { a.Card.AuthorLink = "https://example.com"; a.Card.AuthorName = "" }, announceAuthorLinkText},
		{func(a *announcement) { a.Card.Color = "blue" }, announceColorText},
		{func(a *announcement) { a.Card.Title = strings.Repeat("x", 257) }, announceCardLongText},
		{func(a *announcement) {
			for len(a.Card.Fields) <= announceMostFields {
				a.Card.Fields = append(a.Card.Fields, announceField{Title: "x", Value: "y"})
			}
		}, announceFieldsText},
		{func(a *announcement) {
			a.Schedule = announceSchedule{Kind: announceOnce, Zone: "Europe/London", Date: "2027-01-04", Time: "07:59"}
		}, announcePastText},
		{func(a *announcement) { a.Schedule.End = "2027-01-03" }, announceNoTimeLeftText},
		{func(a *announcement) { a.Schedule.Zone = "" }, announceZoneText},
	}

	for _, c := range cases {
		a := mollyNotice()
		a.Card.Fields = append([]announceField(nil), a.Card.Fields...)
		c.change(&a)
		recorder := announceCall(t, p.handleAnnouncements, http.MethodPost, "/api/v1/admin/announcements", announceAdmin, announceSaveRequest{Announcement: a})
		require.Equal(t, http.StatusBadRequest, recorder.Code, c.want)
		require.Equal(t, c.want, announceRefusal(t, recorder))
	}

	ids, err := p.announceIDs()
	require.NoError(t, err)
	require.Empty(t, ids, "nothing was saved")

	// What can: a picture uploaded here, at this server's own address, an
	// @name and an email address, a one-time date to come.
	a := mollyNotice()
	a.Card.Image = announceSiteURL + "/plugins/ceo.villa.matty/static/announce/0123456789abcdef"
	a.Message = "Ask @alice, or mail news@channel.example.com."
	a.Schedule = announceSchedule{Kind: announceOnce, Zone: "Europe/London", Date: "2027-01-04", Time: "08:01"}
	saved := saveAnnouncement(t, p, http.MethodPost, a, false)
	require.Empty(t, saved.Warnings)
}

// A link an app opens is saved, with a warning that says what to do.
func TestALinkAnAppOpensIsWarnedOf(t *testing.T) {
	w := newAnnounceWorld()
	p := w.node(t, true)

	a := mollyNotice()
	a.Message = "[Add Molly](obtainium://add/example.com/molly) or visit https://example.com, mailto:news@example.com."
	a.Card.Text = "Or tap fdroid://repo"
	saved := saveAnnouncement(t, p, http.MethodPost, a, false)

	require.Equal(t, []string{
		strings.Replace(announceAppLinkText, "%s", "fdroid", 1),
		strings.Replace(announceAppLinkText, "%s", "obtainium", 1) + " " + announceObtainiumText,
	}, saved.Warnings)

	require.Empty(t, announceLinkWarnings("[a](https://example.com) <mailto:a@example.com> http://example.com"))

	// The https link that opens Obtainium is what the warning asks for.
	require.Empty(t, announceLinkWarnings("[Add it](https://apps.example.com/redirect.html?r=obtainium://add/https://example.com/molly)"))
	require.Len(t, announceLinkWarnings("https://example.com/?r=fdroid://repo obtainium://add/example.com"), 1)
	require.Len(t, announceLinkWarnings("[https://example.com](tel:+1234)"), 1, "one whose words are a web link")
}

// Pictures uploaded here are served with no session, and only pictures are
// taken.
func TestAnUploadedPictureIsServedToAnybody(t *testing.T) {
	w := newAnnounceWorld()
	p := w.node(t, true)

	recorder := announceCall(t, p.handleAnnouncementImage, http.MethodPost, "/api/v1/admin/announcements/image", announceAdmin, pngBytes)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())

	var answer struct {
		URL string `json:"url"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &answer))
	require.True(t, strings.HasPrefix(answer.URL, announceSiteURL+"/plugins/ceo.villa.matty/static/announce/"), answer.URL)
	require.True(t, announcePictureOK(answer.URL, announceSiteURL))

	served := httptest.NewRecorder()
	p.serveStatic(served, httptest.NewRequest(http.MethodGet, "/static/announce/"+answer.URL[strings.LastIndex(answer.URL, "/")+1:], nil))
	require.Equal(t, http.StatusOK, served.Code)
	require.Equal(t, "image/png", served.Header().Get("Content-Type"))
	require.Equal(t, pngBytes, served.Body.Bytes())

	for name, body := range map[string][]byte{
		"an SVG":  []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`),
		"a page":  []byte("<html><script>alert(1)</script></html>"),
		"too big": append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, maxAnnounceImageBytes)...),
	} {
		recorder := announceCall(t, p.handleAnnouncementImage, http.MethodPost, "/api/v1/admin/announcements/image", announceAdmin, body)
		require.NotEqual(t, http.StatusOK, recorder.Code, name)
	}

	missing := httptest.NewRecorder()
	p.serveStatic(missing, httptest.NewRequest(http.MethodGet, "/static/announce/ffffffffffffffff", nil))
	require.Equal(t, http.StatusNotFound, missing.Code)
}

// uploadAnnouncePicture uploads a picture as the console does, and is its
// address.
func uploadAnnouncePicture(t *testing.T, p *Plugin) string {
	t.Helper()

	recorder := announceCall(t, p.handleAnnouncementImage, http.MethodPost, "/api/v1/admin/announcements/image", announceAdmin, pngBytes)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var answer struct {
		URL string `json:"url"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &answer))

	return answer.URL
}

func pictureKept(w *announceWorld, address string) bool {
	w.faults.lock.Lock()
	defer w.faults.lock.Unlock()

	_, kept := w.store[kvAnnounceImagePrefix+address[len(address)-16:]]

	return kept
}

func (w *announceWorld) deletePost(postID string) {
	w.lock.Lock()
	w.posts[postID].DeleteAt = 1
	w.lock.Unlock()
}

// A picture stays while an announcement uses it or a copy showing it
// stands, deleted announcements' copies included; a deleted copy does not
// count; an upload nothing ever used goes after 24 hours.
func TestAnAnnouncementPictureStaysWhileAnythingUsesIt(t *testing.T) {
	w := newAnnounceWorld()
	p := w.node(t, true)

	// Uploaded on Monday at 08:00.
	shared, own, stray := uploadAnnouncePicture(t, p), uploadAnnouncePicture(t, p), uploadAnnouncePicture(t, p)

	first := mollyNotice()
	first.Card.Image = own
	second := mollyNotice()
	second.Card.Thumb = shared

	gone := saveAnnouncement(t, p, http.MethodPost, first, false)
	kept := saveAnnouncement(t, p, http.MethodPost, second, false)
	w.setClock(time.Date(2027, 1, 4, 9, 0, 2, 0, time.UTC))
	p.announceTick(w.clock())
	require.Len(t, w.copiesIn(announceTown), 2)
	firstCopy := historyOf(t, p, gone.Announcement.ID)[0].Post
	secondCopy := historyOf(t, p, kept.Announcement.ID)[0].Post

	recorder := announceCall(t, p.handleAnnouncements, http.MethodDelete, "/api/v1/admin/announcements?id="+gone.Announcement.ID, announceAdmin, nil)
	require.Equal(t, http.StatusOK, recorder.Code)
	ids, err := p.announceIDs()
	require.NoError(t, err)
	require.Equal(t, []string{kept.Announcement.ID}, ids)
	require.NotContains(t, w.store, announceDocKey(gone.Announcement.ID))
	require.NotContains(t, w.store, announceHistoryKey(gone.Announcement.ID))
	require.Len(t, w.copiesIn(announceTown), 2, "copies already posted stay")

	// Tuesday: one uploaded an hour ago, not saved yet.
	w.setClock(time.Date(2027, 1, 5, 8, 0, 0, 0, time.UTC))
	fresh := uploadAnnouncePicture(t, p)
	w.setClock(time.Date(2027, 1, 5, 9, 0, 0, 0, time.UTC))
	p.sweepAnnounceImages(w.clock())
	require.True(t, pictureKept(w, own), "the deleted announcement's copy still shows it")
	require.True(t, pictureKept(w, shared), "the other announcement uses it")
	require.False(t, pictureKept(w, stray), "nothing ever used it, and it is a day old")
	require.True(t, pictureKept(w, fresh), "under 24 hours old")

	// The second changes its picture, and its copy still shows the old one.
	changed := kept.Announcement.announcement
	changed.Card.Thumb = fresh
	saveAnnouncement(t, p, http.MethodPut, changed, false)
	p.sweepAnnounceImages(w.clock())
	require.True(t, pictureKept(w, shared), "a copy in the history still shows it")

	// Copies deleted in Mattermost no longer count.
	w.deletePost(firstCopy)
	w.deletePost(secondCopy)
	p.sweepAnnounceImages(w.clock())
	require.False(t, pictureKept(w, own))
	require.False(t, pictureKept(w, shared))
	require.True(t, pictureKept(w, fresh), "the announcement uses it now")
	require.NotContains(t, w.store, kvAnnounceKeptPosts, "the deleted copy is no longer noted")
}

// The sweep runs once a day, on one node, from the loop's pass.
func TestThePictureSweepRunsOnceADay(t *testing.T) {
	w := newAnnounceWorld()
	first := w.node(t, true)
	second := w.node(t, true)

	w.setClock(time.Date(2027, 1, 3, 8, 0, 0, 0, time.UTC))
	stray := uploadAnnouncePicture(t, first)

	sweepClaims := func(p *Plugin) int {
		count := 0
		for _, call := range p.API.(*plugintest.API).Calls {
			if call.Method == "KVSetWithOptions" && strings.HasPrefix(call.Arguments.String(0), kvAnnounceSweepPrefix) {
				count++
			}
		}

		return count
	}

	w.setClock(time.Date(2027, 1, 4, 9, 0, 2, 0, time.UTC))
	first.announcePass(w.clock())
	require.False(t, pictureKept(w, stray), "Monday's sweep")
	first.announcePass(w.clock())
	require.Equal(t, 1, sweepClaims(first), "a node asks the store once a day")

	// One more from Sunday, after Monday's sweep.
	w.setClock(time.Date(2027, 1, 3, 8, 0, 0, 0, time.UTC))
	late := uploadAnnouncePicture(t, first)
	w.setClock(time.Date(2027, 1, 4, 9, 1, 2, 0, time.UTC))
	first.announcePass(w.clock())
	second.announcePass(w.clock())
	require.True(t, pictureKept(w, late), "once a day, on one node")

	w.setClock(time.Date(2027, 1, 5, 0, 0, 2, 0, time.UTC))
	second.announcePass(w.clock())
	require.False(t, pictureKept(w, late), "Tuesday's")
}

func TestTheHistoryKeepsTheNewestFifty(t *testing.T) {
	w := newAnnounceWorld()
	p := w.node(t, true)

	for i := 0; i < announceMostHistory+5; i++ {
		require.NoError(t, p.changeHistory("someid", func(copies []announceCopy) []announceCopy {
			return append([]announceCopy{{At: int64(i), State: copyPosted}}, copies...)
		}))
	}

	history := historyOf(t, p, "someid")
	require.Len(t, history, announceMostHistory)
	require.Equal(t, int64(announceMostHistory+4), history[0].At)
}

// The console's list: each with its next time, its last copy and its
// channels' names, and the admin's own time zone for a new one.
func TestTheListSaysWhatIsNextAndWhatWasLast(t *testing.T) {
	w := newAnnounceWorld()
	p := w.node(t, true)
	saved := saveAnnouncement(t, p, http.MethodPost, mollyNotice(), false)
	require.Equal(t, time.Date(2027, 1, 4, 9, 0, 0, 0, time.UTC).UnixMilli(), saved.Announcement.Next)

	w.setClock(time.Date(2027, 1, 4, 9, 0, 2, 0, time.UTC))
	p.announceTick(w.clock())

	recorder := announceCall(t, p.handleAnnouncements, http.MethodGet, "/api/v1/admin/announcements", announceAdmin, nil)
	require.Equal(t, http.StatusOK, recorder.Code)

	var list announceList
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &list))
	require.True(t, list.On)
	require.Equal(t, "Europe/London", list.Zone)
	require.Len(t, list.Announcements, 1)

	view := list.Announcements[0]
	require.Equal(t, time.Date(2027, 1, 11, 9, 0, 0, 0, time.UTC).UnixMilli(), view.Next)
	require.NotNil(t, view.Last)
	require.Equal(t, copyPosted, view.Last.State)
	require.Equal(t, "Villa / Town Square", view.ChannelNames[announceTown])
}

// The message is measured as it is posted, with @channel or @here in front.
func TestTheMessageLimitCountsWhoIsNotified(t *testing.T) {
	w := newAnnounceWorld()
	p := w.node(t, true)

	a := mollyNotice()
	a.Message = strings.Repeat("x", announceMostMessage-5)
	saveAnnouncement(t, p, http.MethodPost, a, false)

	a.Notify = announceNotifyChannel
	recorder := announceCall(t, p.handleAnnouncements, http.MethodPost, "/api/v1/admin/announcements", announceAdmin, announceSaveRequest{Announcement: a})
	require.Equal(t, http.StatusBadRequest, recorder.Code)
	require.Equal(t, announceMessageLong, announceRefusal(t, recorder))

	a.Message = strings.Repeat("x", announceMostMessage-len("@channel\n"))
	saveAnnouncement(t, p, http.MethodPost, a, false)
}

// A copy in a channel the bot could not join is still posted, but nobody is
// notified by it, and its history says so.
func TestACopyTheBotCouldNotJoinForSaysSo(t *testing.T) {
	for _, c := range []struct {
		name   string
		fault  func(w *announceWorld)
		notify string
		want   string
	}{
		{"the channel refuses it, with @channel", func(w *announceWorld) { w.refuseJoin = true }, announceNotifyChannel, copyNotJoinedNotifyText},
		{"the channel refuses it, notifying nobody", func(w *announceWorld) { w.refuseJoin = true }, "", copyNotJoinedText},
		{"the team refuses it, with @here", func(w *announceWorld) { w.offTeam = true }, announceNotifyHere, copyNotJoinedNotifyText},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newAnnounceWorld()
			c.fault(w)
			p := w.node(t, true)
			notice := mollyNotice()
			notice.Notify = c.notify
			notice.Channels = []string{announceNews}
			saved := saveAnnouncement(t, p, http.MethodPost, notice, false)

			recorder := announceCall(t, p.handleAnnouncementNow, http.MethodPost, "/api/v1/admin/announcements/now", announceAdmin, map[string]string{"id": saved.Announcement.ID})
			require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())

			require.Len(t, w.copiesIn(announceNews), 1, "posted all the same")
			require.False(t, w.joined[announceNews])
			history := historyOf(t, p, saved.Announcement.ID)
			require.Len(t, history, 1)
			require.Equal(t, copyPosted, history[0].State)
			require.Equal(t, c.want, history[0].Note)
		})
	}

	// Joined, there is nothing to say.
	w := newAnnounceWorld()
	p := w.node(t, true)
	notice := mollyNotice()
	notice.Notify = announceNotifyChannel
	saved := saveAnnouncement(t, p, http.MethodPost, notice, false)
	announceCall(t, p.handleAnnouncementNow, http.MethodPost, "/api/v1/admin/announcements/now", announceAdmin, map[string]string{"id": saved.Announcement.ID})
	require.Empty(t, historyOf(t, p, saved.Announcement.ID)[0].Note)
}

// A node that stops between its claim and a copy leaves a claimed line,
// which a later pass records as missed, while the claim still keeps the
// time from being posted twice.
func TestACopyClaimedByANodeThatStoppedIsRecordedAsMissed(t *testing.T) {
	w := newAnnounceWorld()
	p := w.node(t, true)
	notice := mollyNotice()
	notice.Channels = []string{announceTown, announceNews}
	saved := saveAnnouncement(t, p, http.MethodPost, notice, false)
	due := time.Date(2027, 1, 4, 9, 0, 0, 0, time.UTC).UnixMilli()

	w.lock.Lock()
	w.dieIn = announceNews
	w.lock.Unlock()
	w.setClock(time.Date(2027, 1, 4, 9, 0, 2, 0, time.UTC))
	func() {
		defer func() { require.NotNil(t, recover(), "the node stopped") }()
		p.announceTick(w.clock())
	}()
	w.lock.Lock()
	w.dieIn = ""
	w.lock.Unlock()

	require.Len(t, w.copiesIn(announceTown), 1)
	require.Empty(t, w.copiesIn(announceNews))
	history := historyOf(t, p, saved.Announcement.ID)
	require.Len(t, history, 2)
	require.Equal(t, announceNews, history[0].Channel)
	require.Equal(t, copyClaimed, history[0].State, "claimed and not posted")
	require.Equal(t, copyPosted, history[1].State, "filled in")

	// A minute on, another node may still be posting it: left alone.
	w.setClock(time.Date(2027, 1, 4, 9, 1, 2, 0, time.UTC))
	w.node(t, true).announceTick(w.clock())
	require.Empty(t, w.copiesIn(announceNews), "the claim holds")
	require.Equal(t, copyClaimed, historyOf(t, p, saved.Announcement.ID)[0].State)

	w.setClock(time.Date(2027, 1, 4, 9, 10, 2, 0, time.UTC))
	w.node(t, true).announceTick(w.clock())
	history = historyOf(t, p, saved.Announcement.ID)
	require.Len(t, history, 2)
	require.Equal(t, copyMissed, history[0].State)
	require.Equal(t, copyStoppedText, history[0].Note)
	require.Equal(t, due, history[0].For)
	require.Equal(t, announceNews, history[0].Channel)
	require.Equal(t, copyPosted, history[1].State)
	require.Empty(t, w.copiesIn(announceNews))
}

// A picture an announcement uses stays before it ever posts, whether in a
// picture field of its card or by address in its Markdown, and one a copy
// shows in its Markdown stays while the copy stands.
func TestAPictureAnAnnouncementUsesStaysBeforeItPosts(t *testing.T) {
	w := newAnnounceWorld()
	p := w.node(t, true)

	thumb := uploadAnnouncePicture(t, p)
	inMessage, inPretext, inText, inField := uploadAnnouncePicture(t, p), uploadAnnouncePicture(t, p), uploadAnnouncePicture(t, p), uploadAnnouncePicture(t, p)
	notice := mollyNotice()
	notice.Card.Thumb = thumb
	notice.Message = "Time to check for updates. ![](" + inMessage + ")"
	notice.Card.Pretext = "Before you start ![](" + inPretext + ")"
	notice.Card.Text = "1. Open Obtainium.\n![step](" + inText + ")"
	notice.Card.Fields = []announceField{{Title: "Looks like", Value: "![](" + inField + ")"}}
	notice.Schedule = announceSchedule{Kind: announceOnce, Zone: "Europe/London", Date: "2027-02-01", Time: "09:00"}
	saved := saveAnnouncement(t, p, http.MethodPost, notice, false)
	inMarkdown := map[string]string{"message": inMessage, "pretext": inPretext, "card text": inText, "field value": inField}

	// Wednesday, two days on, and nothing posted yet.
	w.setClock(time.Date(2027, 1, 6, 9, 0, 0, 0, time.UTC))
	p.sweepAnnounceImages(w.clock())
	require.True(t, pictureKept(w, thumb), "thumbnail")
	for place, picture := range inMarkdown {
		require.True(t, pictureKept(w, picture), place)
	}

	// Posted, then the message, the pretext, the card's text and the field
	// change: the copy still shows the old pictures in each place.
	recorder := announceCall(t, p.handleAnnouncementNow, http.MethodPost, "/api/v1/admin/announcements/now", announceAdmin, map[string]string{"id": saved.Announcement.ID})
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	changed := saved.Announcement.announcement
	changed.Message = "Time to check for updates."
	changed.Card.Pretext = "Before you start"
	changed.Card.Text = "1. Open Obtainium."
	changed.Card.Fields = []announceField{{Title: "Looks like", Value: "The app list"}}
	saveAnnouncement(t, p, http.MethodPut, changed, false)
	p.sweepAnnounceImages(w.clock())
	for place, picture := range inMarkdown {
		require.True(t, pictureKept(w, picture), "the copy shows it in its "+place)
	}

	w.deletePost(historyOf(t, p, saved.Announcement.ID)[0].Post)
	p.sweepAnnounceImages(w.clock())
	for place, picture := range inMarkdown {
		require.False(t, pictureKept(w, picture), place)
	}
	require.True(t, pictureKept(w, thumb), "the card still uses it")
}

// When the store or Mattermost does not answer, the sweep removes nothing
// and keeps its list of deleted announcements' copies.
func TestThePictureSweepRemovesNothingWhenItCannotKnow(t *testing.T) {
	for _, c := range []struct {
		name string
		// fault breaks something, given the standing announcement's id,
		// its copy and the deleted announcement's copy.
		fault func(w *announceWorld, standing, shownCopy, keptCopy string)
	}{
		{"a copy in a history", func(w *announceWorld, _, shownCopy, _ string) { w.brokenPosts = map[string]bool{shownCopy: true} }},
		{"a deleted announcement's copy", func(w *announceWorld, _, _, keptCopy string) { w.brokenPosts = map[string]bool{keptCopy: true} }},
		{"the list of announcements", func(w *announceWorld, _, _, _ string) { w.faults.failRead(kvAnnounceIndex) }},
		{"an announcement", func(w *announceWorld, standing, _, _ string) { w.faults.failRead(announceDocKey(standing)) }},
		{"a history", func(w *announceWorld, standing, _, _ string) { w.faults.failRead(announceHistoryKey(standing)) }},
		{"the deleted announcements' copies", func(w *announceWorld, _, _, _ string) { w.faults.failRead(kvAnnounceKeptPosts) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newAnnounceWorld()
			p := w.node(t, true)

			shownPicture, keptPicture, stray := uploadAnnouncePicture(t, p), uploadAnnouncePicture(t, p), uploadAnnouncePicture(t, p)
			standing := mollyNotice()
			standing.Card.Thumb = shownPicture
			gone := mollyNotice()
			gone.Card.Thumb = keptPicture
			shown := saveAnnouncement(t, p, http.MethodPost, standing, false)
			deleted := saveAnnouncement(t, p, http.MethodPost, gone, false)
			w.setClock(time.Date(2027, 1, 4, 9, 0, 2, 0, time.UTC))
			p.announceTick(w.clock())
			keptCopy := historyOf(t, p, deleted.Announcement.ID)[0].Post
			shownCopy := historyOf(t, p, shown.Announcement.ID)[0].Post
			recorder := announceCall(t, p.handleAnnouncements, http.MethodDelete, "/api/v1/admin/announcements?id="+deleted.Announcement.ID, announceAdmin, nil)
			require.Equal(t, http.StatusOK, recorder.Code)

			// The standing one's card no longer uses its picture, so only
			// its copy keeps it.
			changed := shown.Announcement.announcement
			changed.Card.Thumb = ""
			saveAnnouncement(t, p, http.MethodPut, changed, false)
			keptBefore := append([]byte(nil), w.store[kvAnnounceKeptPosts]...)

			w.lock.Lock()
			c.fault(w, shown.Announcement.ID, shownCopy, keptCopy)
			w.lock.Unlock()

			w.setClock(time.Date(2027, 1, 6, 9, 0, 0, 0, time.UTC))
			p.sweepAnnounceImages(w.clock())
			for _, picture := range []string{shownPicture, keptPicture, stray} {
				require.True(t, pictureKept(w, picture), picture)
			}
			require.Equal(t, keptBefore, w.store[kvAnnounceKeptPosts])

			// Answered again, the stray goes and the rest stay.
			w.lock.Lock()
			w.brokenPosts = nil
			w.lock.Unlock()
			for _, key := range []string{kvAnnounceIndex, announceDocKey(shown.Announcement.ID), announceHistoryKey(shown.Announcement.ID), kvAnnounceKeptPosts} {
				w.faults.healRead(key)
			}
			p.sweepAnnounceImages(w.clock())
			require.False(t, pictureKept(w, stray))
			require.True(t, pictureKept(w, shownPicture))
			require.True(t, pictureKept(w, keptPicture))
		})
	}
}

// Delete refuses, and keeps the announcement, when its copies cannot be
// noted, so their pictures are never left unnoted.
func TestDeletingRefusesWhenItsCopiesCannotBeNoted(t *testing.T) {
	w := newAnnounceWorld()
	p := w.node(t, true)
	saved := saveAnnouncement(t, p, http.MethodPost, mollyNotice(), false)
	announceCall(t, p.handleAnnouncementNow, http.MethodPost, "/api/v1/admin/announcements/now", announceAdmin, map[string]string{"id": saved.Announcement.ID})

	w.faults.failWrite(kvAnnounceKeptPosts)
	recorder := announceCall(t, p.handleAnnouncements, http.MethodDelete, "/api/v1/admin/announcements?id="+saved.Announcement.ID, announceAdmin, nil)
	require.Equal(t, http.StatusServiceUnavailable, recorder.Code)
	require.Equal(t, announceStoreText, announceRefusal(t, recorder))

	ids, err := p.announceIDs()
	require.NoError(t, err)
	require.Equal(t, []string{saved.Announcement.ID}, ids)
	require.Contains(t, w.store, announceDocKey(saved.Announcement.ID))
	require.Len(t, historyOf(t, p, saved.Announcement.ID), 1)
}

// A deleted announcement's copy that shows no picture uploaded here is
// dropped from the list at the next sweep, though it still stands.
func TestAKeptCopyWithNoPictureLeavesTheList(t *testing.T) {
	w := newAnnounceWorld()
	p := w.node(t, true)
	withPicture := mollyNotice()
	withPicture.Card.Thumb = uploadAnnouncePicture(t, p)
	pictured := saveAnnouncement(t, p, http.MethodPost, withPicture, false)
	plain := saveAnnouncement(t, p, http.MethodPost, mollyNotice(), false)
	w.setClock(time.Date(2027, 1, 4, 9, 0, 2, 0, time.UTC))
	p.announceTick(w.clock())
	picturedCopy := historyOf(t, p, pictured.Announcement.ID)[0].Post
	plainCopy := historyOf(t, p, plain.Announcement.ID)[0].Post

	for _, id := range []string{pictured.Announcement.ID, plain.Announcement.ID} {
		recorder := announceCall(t, p.handleAnnouncements, http.MethodDelete, "/api/v1/admin/announcements?id="+id, announceAdmin, nil)
		require.Equal(t, http.StatusOK, recorder.Code)
	}
	kept, err := p.announceKeptPosts()
	require.NoError(t, err)
	require.ElementsMatch(t, []string{picturedCopy, plainCopy}, kept)

	p.sweepAnnounceImages(w.clock())
	require.Len(t, w.copiesIn(announceTown), 2, "both stand")
	kept, err = p.announceKeptPosts()
	require.NoError(t, err)
	require.Equal(t, []string{picturedCopy}, kept)
}

// A node slow enough that its copy was taken as stopped still fills in its
// line when it posts, so the history has one line for the copy, posted.
func TestASlowNodeFillsInALineRecordedAsStopped(t *testing.T) {
	w := newAnnounceWorld()
	p := w.node(t, true)
	saved := saveAnnouncement(t, p, http.MethodPost, mollyNotice(), false)
	a := saved.Announcement.announcement
	due := time.Date(2027, 1, 4, 9, 0, 0, 0, time.UTC).UnixMilli()
	at := time.Date(2027, 1, 4, 9, 0, 2, 0, time.UTC).UnixMilli()

	require.NoError(t, p.changeHistory(a.ID, func(copies []announceCopy) []announceCopy {
		return append([]announceCopy{{At: at, For: due, How: copyScheduled, Channel: announceTown, State: copyMissed, Note: copyStoppedText}}, copies...)
	}))
	p.recordCopy(&a, announceCopy{At: at, For: due, How: copyScheduled, Channel: announceTown, State: copyPosted, Post: "post-slow"}, announceBot)

	history := historyOf(t, p, a.ID)
	require.Len(t, history, 1)
	require.Equal(t, copyPosted, history[0].State)
	require.Equal(t, "post-slow", history[0].Post)
	require.Empty(t, history[0].Note)
}

// A copy a stopped node left claimed is recorded as missed even when its
// announcement is paused, or Post announcements is off, by then.
func TestAStoppedCopyIsRecordedWhilePausedOrOff(t *testing.T) {
	for _, c := range []struct {
		name  string
		after func(t *testing.T, w *announceWorld, p *Plugin, id string) *Plugin
	}{
		{"paused", func(t *testing.T, w *announceWorld, p *Plugin, id string) *Plugin {
			recorder := announceCall(t, p.handleAnnouncementPause, http.MethodPost, "/api/v1/admin/announcements/pause", announceAdmin, map[string]any{"id": id, "paused": true})
			require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())

			return w.node(t, true)
		}},
		{"announcements off", func(t *testing.T, w *announceWorld, _ *Plugin, _ string) *Plugin {
			return w.node(t, false)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newAnnounceWorld()
			p := w.node(t, true)
			saved := saveAnnouncement(t, p, http.MethodPost, mollyNotice(), false)

			w.lock.Lock()
			w.dieIn = announceTown
			w.lock.Unlock()
			w.setClock(time.Date(2027, 1, 4, 9, 0, 2, 0, time.UTC))
			func() {
				defer func() { require.NotNil(t, recover(), "the node stopped") }()
				p.announceTick(w.clock())
			}()
			w.lock.Lock()
			w.dieIn = ""
			w.lock.Unlock()
			require.Equal(t, copyClaimed, historyOf(t, p, saved.Announcement.ID)[0].State)

			other := c.after(t, w, p, saved.Announcement.ID)
			w.setClock(time.Date(2027, 1, 4, 9, 10, 2, 0, time.UTC))
			other.announcePass(w.clock())
			history := historyOf(t, p, saved.Announcement.ID)
			require.Len(t, history, 1)
			require.Equal(t, copyMissed, history[0].State)
			require.Equal(t, copyStoppedText, history[0].Note)
		})
	}
}

// A bot removed from a channel after a copy is put back in it for the next.
func TestTheBotJoinsAgainAfterItWasRemoved(t *testing.T) {
	w := newAnnounceWorld()
	p := w.node(t, true)
	notice := mollyNotice()
	notice.Notify = announceNotifyChannel
	notice.Channels = []string{announceNews}
	saved := saveAnnouncement(t, p, http.MethodPost, notice, false)

	now := func() {
		recorder := announceCall(t, p.handleAnnouncementNow, http.MethodPost, "/api/v1/admin/announcements/now", announceAdmin, map[string]string{"id": saved.Announcement.ID})
		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	}
	now()
	require.True(t, w.joined[announceNews])

	w.lock.Lock()
	w.joined[announceNews] = false
	w.lock.Unlock()
	now()
	require.True(t, w.joined[announceNews], "in the channel again")
	history := historyOf(t, p, saved.Announcement.ID)
	require.Len(t, history, 2)
	require.Equal(t, copyPosted, history[0].State)
	require.Empty(t, history[0].Note)
}
