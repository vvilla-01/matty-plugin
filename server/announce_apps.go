package main

import (
	"cmp"
	"encoding/json"
	"io/fs"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
)

// The ready-made announcement: an advertisement for the official Matty apps,
// which every server's list of announcements starts with. It is put there
// once in the server's life (kvAnnounceApps), and from then on it is an
// announcement like any other: changed, paused or deleted as an admin likes,
// and never put back. While Post announcements is off it posts nothing, as
// everything in the list.
//
// It posts once a month, on the first Saturday at 12:00, in Town Square of the
// oldest team, notifying nobody, and takes its previous copy away, so the
// channel holds one however long it runs. Its first Saturday is at least a day
// after it was put in the list, so that an admin who does not want it has the
// time to say so.
//
// Its pictures are built in, and served at the addresses of uploaded ones
// (/static/announce/<id>), under ids of their own. An address never changes
// what it shows, since copies in channels, changed announcements and browsers
// hold on to it: a new picture takes a new id, and the old one stays.

const (
	// kvAnnounceApps says that the list was given the ready-made
	// announcement, whatever an admin has done with it since.
	kvAnnounceApps = "announce_apps"

	// announceAppsID is its id on every server, so that several nodes adding
	// it at once, or one that stopped halfway, add one.
	announceAppsID = "mattyappsreadymadeexample1"

	announceAppsTime = "12:00"

	// announceAppsNotice is how long an admin has at least before its first
	// copy.
	announceAppsNotice = 24 * time.Hour

	appsHeroPicture    = "6d61747479000001"
	appsAndroidPicture = "6d61747479000002"
	appsLinuxPicture   = "6d61747479000003"
	appsIconPicture    = "6d61747479000004"

	appsAndroidLink = "https://github.com/vvilla-01/matty/releases/latest"
	appsLinuxLink   = "https://github.com/vvilla-01/matty-plasma/blob/main/docs/guide.md#install-on-fedora-45"
	appsUpdatesLink = "https://github.com/vvilla-01/matty-plasma/blob/main/docs/updates.md"

	// appsObtainiumLink adds Matty to Obtainium with its description, which
	// Obtainium takes from nowhere but such a link. It is the one in the
	// README of Matty for Android; the app in it is JSON, percent-encoded.
	appsObtainiumLink = "https://apps.obtainium.imranr.dev/redirect?r=obtainium://app/%7B%22id%22%3A%22ceo.villa.matty%22%2C%22url%22%3A%22https%3A%2F%2Fgithub.com%2Fvvilla-01%2Fmatty%22%2C%22author%22%3A%22vvilla-01%22%2C%22name%22%3A%22Matty%22%2C%22additionalSettings%22%3A%22%7B%5C%22about%5C%22%3A%5C%22A%20native%20Android%20app%20for%20your%20own%20Mattermost%20server%3A%20its%20teams%2C%20channels%20and%20direct%20messages%2C%20and%2C%20with%20Matty%20Plugin%20on%20the%20server%2C%20live%20streams%2C%20clips%20and%20voice%20channels.%20Needs%20Android%2017.%5C%22%7D%22%7D"
)

// builtInAnnouncePictures are the pictures at /static/announce/<id> that no
// admin uploaded.
var builtInAnnouncePictures = map[string]struct{ file, contentType string }{
	appsHeroPicture:    {"static/announce/apps.webp", "image/webp"},
	appsAndroidPicture: {"static/announce/get-android.webp", "image/webp"},
	appsLinuxPicture:   {"static/announce/get-linux.webp", "image/webp"},
	appsIconPicture:    {"static/announce/icon.webp", "image/webp"},
}

// builtInAnnouncePicture is one of them, or nil.
func builtInAnnouncePicture(id string) *storedBrand {
	picture, known := builtInAnnouncePictures[id]
	if !known {
		return nil
	}
	data, err := fs.ReadFile(staticFiles, picture.file)
	if err != nil {
		return nil
	}

	return &storedBrand{ContentType: picture.contentType, Data: data}
}

// builtInPictureRE is the address of a built-in picture on whichever server.
var builtInPictureRE = regexp.MustCompile(`https?://[^\s()<>]+/plugins/` + regexp.QuoteMeta(manifestID) + `/static/announce/(` +
	strings.Join(slices.Sorted(maps.Keys(builtInAnnouncePictures)), "|") + `)\b`)

// builtInPicturesHere gives the built-in pictures in a the address they have
// on this server now. The plugin wrote the ready-made announcement's by
// itself, at its first start, when the Site URL may not have been the one
// people use yet.
func (p *Plugin) builtInPicturesHere(a *announcement) {
	site := strings.TrimRight(strings.TrimSpace(p.siteURL()), "/")
	if site == "" {
		return
	}

	texts := []*string{&a.Message, &a.Card.Pretext, &a.Card.AuthorIcon, &a.Card.Text, &a.Card.Image, &a.Card.Thumb, &a.Card.FooterIcon}
	for i := range a.Card.Fields {
		texts = append(texts, &a.Card.Fields[i].Value)
	}
	for _, text := range texts {
		*text = builtInPictureRE.ReplaceAllStringFunc(*text, func(address string) string {
			return appsPicture(site, address[strings.LastIndexByte(address, '/')+1:])
		})
	}
}

// appsPicture is the address of a built-in picture on a server at site.
func appsPicture(site, id string) string {
	return strings.TrimRight(site, "/") + "/plugins/" + manifestID + "/static/announce/" + id
}

// appsAnnouncement is the ready-made announcement as it is put in the list,
// for a server at site, posting in channelID at noon in zone.
func appsAnnouncement(site, channelID string, zone *time.Location, now time.Time) announcement {
	picture := func(id string) string { return appsPicture(site, id) }
	button := func(words, id, link string) string {
		return "[![" + words + "](" + picture(id) + " =300x83)](" + link + ")"
	}

	schedule := announceSchedule{
		Kind: announceMonthly, Zone: zone.String(), Time: announceAppsTime, Date: firstAppsSaturday(zone, now),
	}

	return announcement{
		ID:       announceAppsID,
		Name:     "Get the Matty apps",
		Channels: []string{channelID},
		Card: announceCard{
			Color:      "#3f8cff",
			AuthorName: "Matty",
			AuthorIcon: picture(appsIconPicture),
			Title:      "Get the official Matty apps",
			Text: "![Matty on a TV, a laptop and a phone](" + picture(appsHeroPicture) + ")\n\n" +
				"Chat, live streams, clips and voice, together in one native app. Free for everybody.\n\n" +
				button("Get Matty for Android", appsAndroidPicture, appsAndroidLink) + " " +
				button("Get Matty for Linux and TV", appsLinuxPicture, appsLinuxLink),
			Fields: []announceField{
				{
					Title: "On your phone",
					Value: "Android 17. True black for OLED, and notifications without Google.\n[Add it to Obtainium](" + appsObtainiumLink + ") to stay up to date.",
					Short: true,
				},
				{
					Title: "On your desk and your TV",
					Value: "Fedora 45 with KDE Plasma. Keyboard at the desk, remote on the couch.\n[Updates](" + appsUpdatesLink + ") come with Fedora’s own.",
					Short: true,
				},
			},
			Footer:     "Official builds, signed with Matty’s own keys",
			FooterIcon: picture(appsIconPicture),
		},
		Schedule:       schedule,
		RemovePrevious: true,
		DueFrom:        now.UnixMilli(),
		MadeAt:         now.UnixMilli(),
	}
}

// firstAppsSaturday is the first Saturday of the next month that has it at
// least announceAppsNotice from now, at noon in zone, as a schedule writes a
// day.
func firstAppsSaturday(zone *time.Location, now time.Time) string {
	// 1 January 2000 was a first Saturday, and a monthly plan with no last
	// day always has a next time.
	plan := schedulePlan{kind: announceMonthly, zone: zone, first: dayOf(2000, time.January, 1), hour: 12}
	at, _ := plan.next(now.Add(announceAppsNotice))

	return at.In(zone).Format("2006-01-02")
}

// readyMade is whether a is the ready-made announcement as it came.
func (a *announcement) readyMade() bool {
	return a.ID == announceAppsID && a.ChangedAt == 0
}

// addAppsAnnouncement puts the ready-made announcement in the list, once in
// the server's life. It needs the Site URL, for its pictures' addresses, and
// a team with a main channel: a server without them yet is looked at again
// with the next minute.
func (p *Plugin) addAppsAnnouncement(now time.Time) {
	r := p.announcer()
	r.mu.Lock()
	settled := r.appsSettled
	r.mu.Unlock()
	if settled {
		return
	}

	done, appErr := p.API.KVGet(kvAnnounceApps)
	if appErr != nil {
		return
	}
	if len(done) == 0 {
		if !p.makeAppsAnnouncement(now) {
			return
		}
		if appErr := p.API.KVSet(kvAnnounceApps, []byte("1")); appErr != nil {
			return
		}
	}

	r.mu.Lock()
	r.appsSettled = true
	r.mu.Unlock()
}

// makeAppsAnnouncement is addAppsAnnouncement's work, and whether it is over:
// the announcement is in the list, or the list is full.
func (p *Plugin) makeAppsAnnouncement(now time.Time) bool {
	ids, err := p.announceIDs()
	if err != nil {
		return false
	}
	if slices.Contains(ids, announceAppsID) || len(ids) >= announceMostAnnouncements {
		return true
	}

	site := strings.TrimRight(strings.TrimSpace(p.siteURL()), "/")
	if parsed, err := url.Parse(site); site == "" || err != nil || parsed.Host == "" {
		return false
	}
	channelID := p.announceMainChannel()
	if channelID == "" {
		return false
	}

	a := appsAnnouncement(site, channelID, p.announceAppsZone(), now)
	if _, err := a.check(site); err != nil {
		p.API.LogWarn("Could not add the announcement of the Matty apps to the list", "error", err.Error())
		return true
	}
	stored, err := json.Marshal(a)
	if err != nil {
		return false
	}

	// Not written when another node has just done so.
	if _, appErr := p.API.KVSetWithOptions(announceDocKey(a.ID), stored, model.PluginKVSetOptions{Atomic: true}); appErr != nil {
		return false
	}
	if err := p.announceKVChange(kvAnnounceIndex, func(old []byte) ([]byte, error) {
		var ids []string
		if len(old) > 0 && json.Unmarshal(old, &ids) != nil {
			return nil, errAnnounceStore
		}
		if slices.Contains(ids, a.ID) {
			return old, nil
		}

		return json.Marshal(append(ids, a.ID))
	}); err != nil {
		return false
	}
	p.API.LogInfo("Added the announcement of the Matty apps to the list", "announcement", a.ID, "first", a.Schedule.Date, "zone", a.Schedule.Zone)

	return true
}

// announceMainChannel is the channel everybody in the oldest team is in, Town
// Square, whatever it is called now, or "".
func (p *Plugin) announceMainChannel() string {
	teams, appErr := p.API.GetTeams()
	if appErr != nil {
		return ""
	}
	oldest := oldestTeam(teams)
	if oldest == nil {
		return ""
	}
	channel, appErr := p.API.GetChannelByName(oldest.Id, model.DefaultChannelName, false)
	if appErr != nil || channel == nil {
		return ""
	}

	return channel.Id
}

// announceAppsZone is the time zone the ready-made announcement's noon is in:
// the one set for birthdays, or else the one of the system admin who has been
// here longest, as the editor starts a new announcement in the admin's own.
// UTC when Mattermost knows of neither.
func (p *Plugin) announceAppsZone() *time.Location {
	if zone, ok := announceZone(p.getConfiguration().BirthdayZone); ok {
		return zone
	}

	var oldest *model.User
	for _, id := range p.updateAdmins() {
		user, appErr := p.API.GetUser(id)
		if appErr != nil || user == nil {
			continue
		}
		if _, ok := announceZone(user.GetPreferredTimezone()); !ok {
			continue
		}
		if oldest == nil || cmp.Or(cmp.Compare(user.CreateAt, oldest.CreateAt), cmp.Compare(user.Id, oldest.Id)) < 0 {
			oldest = user
		}
	}
	if oldest != nil {
		zone, _ := announceZone(oldest.GetPreferredTimezone())
		return zone
	}

	return time.UTC
}
