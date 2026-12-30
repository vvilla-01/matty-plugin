package main

import (
	"bytes"
	"encoding/json"
	"image"
	_ "image/png"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	_ "golang.org/x/image/webp"
)

// appsServer is what the ready-made announcement looks at on a Mattermost:
// its address, its teams and its people.
type appsServer struct {
	site  string
	teams []*model.Team
	users []*model.User
}

func newAppsServer() *appsServer {
	return &appsServer{
		site: announceSiteURL,
		teams: []*model.Team{
			{Id: "team-newer", CreateAt: 50},
			{Id: "team-gone", CreateAt: 1, DeleteAt: 2},
			{Id: "team-villa", CreateAt: 10},
		},
		users: []*model.User{
			{Id: "uid-later", Roles: "system_admin system_user", CreateAt: 9, Timezone: model.StringMap{"useAutomaticTimezone": "false", "manualTimezone": "Asia/Tokyo"}},
			{Id: announceAdmin, Roles: "system_admin system_user", CreateAt: 5, Timezone: model.StringMap{"useAutomaticTimezone": "true", "automaticTimezone": "Europe/London"}},
			{Id: "uid-first", Roles: "system_admin system_user", CreateAt: 1},
		},
	}
}

// appsNode is a node over the world, on that server.
func appsNode(t *testing.T, w *announceWorld, s *appsServer, on bool) *Plugin {
	t.Helper()

	p := w.node(t, on)
	api, ok := p.API.(*plugintest.API)
	require.True(t, ok)

	// These answer in place of the world's own.
	calls := api.ExpectedCalls[:0]
	for _, call := range api.ExpectedCalls {
		if call.Method != "GetConfig" && call.Method != "GetUser" {
			calls = append(calls, call)
		}
	}
	api.ExpectedCalls = calls

	api.On("GetConfig").Return(func() *model.Config {
		cfg := &model.Config{}
		cfg.ServiceSettings.SiteURL = &s.site

		return cfg
	}).Maybe()
	api.On("GetTeams").Return(func() ([]*model.Team, *model.AppError) { return s.teams, nil }).Maybe()
	api.On("GetUsers", mock.Anything).Return(func(*model.UserGetOptions) ([]*model.User, *model.AppError) { return s.users, nil }).Maybe()
	api.On("GetUser", mock.Anything).Return(func(id string) (*model.User, *model.AppError) {
		for _, user := range s.users {
			if user.Id == id {
				return user, nil
			}
		}

		return nil, model.NewAppError("GetUser", "app.user.missing", nil, "", http.StatusNotFound)
	}).Maybe()
	api.On("GetChannelByName", "team-villa", model.DefaultChannelName, false).Return(w.channels[announceTown], nil).Maybe()

	return p
}

func listedAnnouncements(t *testing.T, p *Plugin) []announceView {
	t.Helper()

	recorder := announceCall(t, p.handleAnnouncements, http.MethodGet, "/api/v1/admin/announcements", announceAdmin, nil)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())

	var list announceList
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &list))

	return list.Announcements
}

// Every list starts with one announcement of the apps: the first
// Saturday of every month at noon in the oldest admin's time zone, in Town Square of the oldest team,
// told to nobody, one copy at a time.
func TestTheListStartsWithAnAnnouncementOfTheApps(t *testing.T) {
	w := newAnnounceWorld()
	p := appsNode(t, w, newAppsServer(), false)
	p.addAppsAnnouncement(w.clock())

	list := listedAnnouncements(t, p)
	require.Len(t, list, 1)

	view := list[0]
	require.True(t, view.ReadyMade)
	require.False(t, view.Paused)
	require.Equal(t, []string{announceTown}, view.Channels)
	require.Equal(t, "Villa / Town Square", view.ChannelNames[announceTown])
	require.Empty(t, view.Notify)
	require.Nil(t, view.Ntfy)
	require.False(t, view.PinNewest)
	require.True(t, view.RemovePrevious)
	require.Equal(t, announceSchedule{Kind: announceMonthly, Zone: "Europe/London", Date: "2027-02-06", Time: "12:00"}, view.Schedule)
	require.Equal(t, time.Date(2027, 2, 6, 12, 0, 0, 0, time.UTC).UnixMilli(), view.Next)
}

// With announcements on it posts by itself, on the first Saturday of every
// month, and takes its previous copy away. With them off it posts nothing.
func TestTheAnnouncementOfTheAppsPostsOnceAMonth(t *testing.T) {
	saturday := time.Date(2027, 2, 6, 12, 0, 2, 0, time.UTC)

	off := newAnnounceWorld()
	p := appsNode(t, off, newAppsServer(), false)
	p.addAppsAnnouncement(off.clock())
	off.setClock(saturday)
	p.announceTick(off.clock())
	require.Empty(t, off.copiesIn(announceTown))

	w := newAnnounceWorld()
	p = appsNode(t, w, newAppsServer(), true)
	p.addAppsAnnouncement(w.clock())
	tick := func(at time.Time) []*model.Post {
		w.setClock(at)
		p.announceTick(at)

		return w.copiesIn(announceTown)
	}

	require.Empty(t, tick(saturday.Add(-time.Minute)))
	first := tick(saturday)
	require.Len(t, first, 1)
	require.Empty(t, first[0].Message)
	cards := first[0].Attachments()
	require.Len(t, cards, 1)
	require.Equal(t, "Get the official Matty apps", cards[0].Title)

	for week := 1; week < 4; week++ {
		require.Equal(t, first[0].Id, tick(saturday.AddDate(0, 0, 7*week))[0].Id, "nothing on the Saturdays between")
	}

	second := tick(time.Date(2027, 3, 6, 12, 0, 2, 0, time.UTC))
	require.Len(t, second, 1)
	require.NotEqual(t, first[0].Id, second[0].Id)

	// May 2027 has five Saturdays, and one copy all the same.
	may := tick(time.Date(2027, 5, 1, 12, 0, 2, 0, time.UTC))
	require.Equal(t, may[0].Id, tick(time.Date(2027, 5, 29, 12, 0, 2, 0, time.UTC))[0].Id)
}

// Its first Saturday leaves a day to say no to it, on the clock of its own
// time zone.
func TestTheFirstSaturdayLeavesADay(t *testing.T) {
	london, err := time.LoadLocation("Europe/London")
	require.NoError(t, err)
	auckland, err := time.LoadLocation("Pacific/Auckland")
	require.NoError(t, err)
	honolulu, err := time.LoadLocation("Pacific/Honolulu")
	require.NoError(t, err)

	for _, tc := range []struct {
		zone *time.Location
		now  time.Time
		want string
	}{
		{london, time.Date(2027, 1, 1, 11, 59, 0, 0, time.UTC), "2027-01-02"},
		{london, time.Date(2027, 1, 1, 12, 1, 0, 0, time.UTC), "2027-02-06"},
		{london, time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC), "2027-02-06"},
		{london, time.Date(2027, 1, 20, 12, 0, 0, 0, time.UTC), "2027-02-06"},
		// Friday 11:30 in London, half an hour earlier than noon by its summer
		// clock.
		{london, time.Date(2027, 7, 2, 10, 30, 0, 0, time.UTC), "2027-07-03"},
		{london, time.Date(2027, 7, 2, 11, 30, 0, 0, time.UTC), "2027-08-07"},
		// Already past Friday noon in Auckland, still Thursday in Honolulu.
		{auckland, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), "2027-02-06"},
		{honolulu, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), "2027-01-02"},
	} {
		first := firstAppsSaturday(tc.zone, tc.now)
		require.Equal(t, tc.want, first, "%s from %s", tc.zone, tc.now)

		a := appsAnnouncement(announceSiteURL, announceTown, tc.zone, tc.now)
		plan, err := a.Schedule.plan()
		require.NoError(t, err)
		at, found := plan.next(tc.now)
		require.True(t, found)
		require.Equal(t, time.Saturday, at.In(tc.zone).Weekday())
		require.Equal(t, 12, at.In(tc.zone).Hour())
		require.GreaterOrEqual(t, at.Sub(tc.now), announceAppsNotice)
	}
}

// It is an announcement like any other from then on: what an admin does with
// it stands, and deleting it is for good, on every node and after a restart.
func TestTheAnnouncementOfTheAppsIsAddedOnce(t *testing.T) {
	w := newAnnounceWorld()
	s := newAppsServer()
	one, two := appsNode(t, w, s, true), appsNode(t, w, s, true)
	one.addAppsAnnouncement(w.clock())
	two.addAppsAnnouncement(w.clock())
	require.Len(t, listedAnnouncements(t, two), 1)

	changed := listedAnnouncements(t, one)[0].announcement
	changed.Name = "Our apps"
	saveAnnouncement(t, one, http.MethodPut, changed, false)
	appsNode(t, w, s, true).addAppsAnnouncement(w.clock())
	list := listedAnnouncements(t, one)
	require.Len(t, list, 1)
	require.Equal(t, "Our apps", list[0].Name)
	require.False(t, list[0].ReadyMade, "it is the admin's own once changed")

	recorder := announceCall(t, one.handleAnnouncements, http.MethodDelete, "/api/v1/admin/announcements?id="+announceAppsID, announceAdmin, nil)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	for _, p := range []*Plugin{one, two, appsNode(t, w, s, true)} {
		p.addAppsAnnouncement(w.clock().Add(time.Hour))
		require.Empty(t, listedAnnouncements(t, p))
	}
}

// Two nodes starting at once, or one that stopped with the announcement
// written and not listed, leave one.
func TestTheAnnouncementOfTheAppsStartedTwiceIsOne(t *testing.T) {
	w := newAnnounceWorld()
	s := newAppsServer()
	half := appsAnnouncement(s.site, announceTown, time.UTC, w.clock())
	stored, err := json.Marshal(half)
	require.NoError(t, err)
	w.store[announceDocKey(half.ID)] = stored

	one, two := appsNode(t, w, s, true), appsNode(t, w, s, true)
	require.True(t, one.makeAppsAnnouncement(w.clock()))
	require.True(t, two.makeAppsAnnouncement(w.clock()))

	list := listedAnnouncements(t, one)
	require.Len(t, list, 1)
	require.Equal(t, "UTC", list[0].Schedule.Zone, "the one already written stays")
}

// Until the server has an address and a team it waits, minute by minute.
func TestTheAnnouncementOfTheAppsWaitsForASiteAndATeam(t *testing.T) {
	w := newAnnounceWorld()
	s := newAppsServer()
	teams := s.teams
	s.site, s.teams = "", nil
	p := appsNode(t, w, s, true)

	p.addAppsAnnouncement(w.clock())
	require.Empty(t, listedAnnouncements(t, p))

	s.site = announceSiteURL + "/"
	p.addAppsAnnouncement(w.clock())
	require.Empty(t, listedAnnouncements(t, p))

	s.teams = teams
	p.addAppsAnnouncement(w.clock())
	require.Len(t, listedAnnouncements(t, p), 1)
}

// A list that is full gets none, then or later.
func TestAFullListGetsNoAnnouncementOfTheApps(t *testing.T) {
	w := newAnnounceWorld()
	p := appsNode(t, w, newAppsServer(), true)
	ids := make([]string, announceMostAnnouncements)
	for i := range ids {
		ids[i] = model.NewId()
	}
	index, err := json.Marshal(ids)
	require.NoError(t, err)
	w.store[kvAnnounceIndex] = index

	p.addAppsAnnouncement(w.clock())
	require.NotContains(t, w.store, announceDocKey(announceAppsID))
	require.Contains(t, w.store, kvAnnounceApps)
}

// Its noon is in the time zone set for birthdays, the longest admin's, or
// UTC, in that order.
func TestTheAnnouncementOfTheAppsKnowsWhoseNoon(t *testing.T) {
	s := newAppsServer()
	p := appsNode(t, newAnnounceWorld(), s, true)
	require.Equal(t, "Europe/London", p.announceAppsZone().String())

	p.setConfiguration(&configuration{EnableAnnouncements: true, BirthdayZone: "America/New_York"})
	require.Equal(t, "America/New_York", p.announceAppsZone().String())

	p.setConfiguration(&configuration{EnableAnnouncements: true})
	s.users = s.users[2:]
	require.Equal(t, "UTC", p.announceAppsZone().String())
}

// On any address a server can have, it is an announcement the editor takes
// as it is, with every picture served by the plugin itself and every link an
// https one the apps open.
func TestTheAnnouncementOfTheAppsCanBeSavedAsItIs(t *testing.T) {
	address := regexp.MustCompile(`https?://[^\s()]+`)

	for _, site := range []string{announceSiteURL, "http://localhost:8065", "https://example.test/chat"} {
		a := appsAnnouncement(site, announceTown, time.UTC, time.Date(2027, 1, 4, 8, 0, 0, 0, time.UTC))
		tidied := a
		tidied.Card.Fields = append([]announceField(nil), a.Card.Fields...)
		warnings, err := tidied.check(site)
		require.NoError(t, err, site)
		require.Empty(t, warnings, site)
		require.Equal(t, a, tidied, "nothing about it is tidied away")

		stored, err := json.Marshal(a.Card)
		require.NoError(t, err)
		own := 0
		for _, found := range address.FindAllString(strings.ReplaceAll(string(stored), `"`, " "), -1) {
			found = strings.TrimRight(found, ",")
			if after, mine := strings.CutPrefix(found, site+"/plugins/"+manifestID+"/static/announce/"); mine {
				require.NotNil(t, builtInAnnouncePicture(after), found)
				own++

				continue
			}
			require.True(t, strings.HasPrefix(found, "https://"), found)
		}
		require.Equal(t, 5, own, "the big picture, two buttons and the icon twice")
	}
}

// It is added at the plugin's first start, when the Site URL can still be the
// one of the setup. Its pictures follow to the address people use later, in
// the list, in the editor and in the copies.
func TestTheAnnouncementOfTheAppsFollowsTheSiteURL(t *testing.T) {
	w := newAnnounceWorld()
	s := newAppsServer()
	s.site = "http://192.168.1.5:8065"
	p := appsNode(t, w, s, true)
	p.addAppsAnnouncement(w.clock())
	require.Contains(t, listedAnnouncements(t, p)[0].Card.Text, s.site+"/plugins/")

	before := s.site
	s.site = "https://chat.example.com/$1/"
	listed := listedAnnouncements(t, p)[0]
	stored, err := json.Marshal(listed.Card)
	require.NoError(t, err)
	require.NotContains(t, string(stored), before)
	require.Equal(t, 5, strings.Count(string(stored), "https://chat.example.com/$1/plugins/"+manifestID+"/static/announce/6d6174747900000"))
	require.Equal(t, appsAnnouncement(s.site, announceTown, time.UTC, w.clock()).Card, listed.Card)
	require.True(t, listed.ReadyMade)

	// The editor saves it as it is, also after a pause.
	for _, paused := range []bool{true, false} {
		answer := announceCall(t, p.handleAnnouncementPause, http.MethodPost, "/api/v1/admin/announcements/pause", announceAdmin,
			map[string]any{"id": listed.ID, "paused": paused})
		require.Equal(t, http.StatusOK, answer.Code, answer.Body.String())
		require.NotContains(t, answer.Body.String(), before)
	}
	saveAnnouncement(t, p, http.MethodPut, listed.announcement, false)

	posted := announceCall(t, p.handleAnnouncementNow, http.MethodPost, "/api/v1/admin/announcements/now", announceAdmin, map[string]any{"id": listed.ID})
	require.Equal(t, http.StatusOK, posted.Code, posted.Body.String())
	copies := w.copiesIn(announceTown)
	require.Len(t, copies, 1)
	card, err := json.Marshal(copies[0].Props)
	require.NoError(t, err)
	require.NotContains(t, string(card), before)
}

// Its pictures come with the plugin and are served to anybody, whether or
// not the store answers.
func TestTheBuiltInPicturesAreServed(t *testing.T) {
	p := &Plugin{}
	p.SetAPI(&plugintest.API{})
	sizes := map[string]image.Point{
		appsHeroPicture:    {X: 1968, Y: 1107},
		appsAndroidPicture: {X: 640, Y: 176},
		appsLinuxPicture:   {X: 640, Y: 176},
		appsIconPicture:    {X: 96, Y: 96},
	}
	require.Len(t, sizes, len(builtInAnnouncePictures))

	for id, picture := range builtInAnnouncePictures {
		served := httptest.NewRecorder()
		p.serveStatic(served, httptest.NewRequest(http.MethodGet, "/static/announce/"+id, nil))
		require.Equal(t, http.StatusOK, served.Code, picture.file)
		require.Equal(t, picture.contentType, served.Header().Get("Content-Type"))

		data, err := fs.ReadFile(staticFiles, picture.file)
		require.NoError(t, err)
		require.Equal(t, data, served.Body.Bytes())
		require.Less(t, len(data), 200<<10, picture.file)
		require.Equal(t, picture.contentType, announceImageType(data))

		decoded, _, err := image.DecodeConfig(bytes.NewReader(data))
		require.NoError(t, err, picture.file)
		require.Equal(t, sizes[id], image.Point{X: decoded.Width, Y: decoded.Height}, picture.file)
	}
}

// The link for Obtainium goes through Obtainium's own site, which hands the
// app in it on, and says all Obtainium shows of Matty.
func TestTheObtainiumLinkCarriesMattyAndItsDescription(t *testing.T) {
	link, err := url.Parse(appsObtainiumLink)
	require.NoError(t, err)
	require.Equal(t, "https://apps.obtainium.imranr.dev/redirect", "https://"+link.Host+link.Path)

	packed, found := strings.CutPrefix(link.Query().Get("r"), "obtainium://app/")
	require.True(t, found)

	var app struct{ ID, URL, Author, Name, AdditionalSettings string }
	require.NoError(t, json.Unmarshal([]byte(packed), &app))
	require.Equal(t, "ceo.villa.matty", app.ID)
	require.Equal(t, "https://github.com/vvilla-01/matty", app.URL)
	require.Equal(t, "vvilla-01", app.Author)
	require.Equal(t, "Matty", app.Name)

	var settings struct{ About string }
	require.NoError(t, json.Unmarshal([]byte(app.AdditionalSettings), &settings))
	require.Contains(t, settings.About, "Mattermost")

	// Nothing in it ends a Markdown link early, and the editor has nothing to
	// say about the address inside it.
	require.NotRegexp(t, `[\s()<>"\\\x60*_|]`, appsObtainiumLink)
	require.Empty(t, announceLinkWarnings("[Add it]("+appsObtainiumLink+")"))
}
