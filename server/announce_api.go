package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
)

// The System Console's routes for announcements (announce.go), for system
// admins only, whatever the lock says. contract/README.md, "For system
// admins", describes them for a client that has pages of its own for them.
//
//	GET    /api/v1/admin/announcements             the list
//	POST   /api/v1/admin/announcements             make one
//	PUT    /api/v1/admin/announcements             change one ({"announcement", "editLast"})
//	DELETE /api/v1/admin/announcements?id=         delete one
//	POST   /api/v1/admin/announcements/pause       {"id", "paused"}
//	POST   /api/v1/admin/announcements/test        a draft, to the admin's messages with the bot
//	POST   /api/v1/admin/announcements/now         {"id"}: post it now
//	GET    /api/v1/admin/announcements/history?id= its last 50 copies
//	POST   /api/v1/admin/announcements/image       a picture for a card, the body itself
//	GET    /api/v1/admin/announcements/channels?q= channels to post in
//
// A picture uploaded here is served with no session at
// /plugins/ceo.villa.matty/static/announce/<id>, so everybody who sees a
// copy can load it.

const (
	// maxAnnounceRequestBytes bounds an announcement as sent: a message of
	// 16,383 characters, four bytes each at worst, and a full card.
	maxAnnounceRequestBytes = 512 << 10

	// maxAnnounceImageBytes bounds a picture for a card.
	maxAnnounceImageBytes = 2 << 20

	announceAdminText      = "Only a system admin can manage announcements."
	announceIDText         = "Say which announcement."
	announceBadRequest     = "That announcement could not be read."
	announceTestsText      = "That’s a lot of tests. Wait a minute and try again."
	announceImageText      = "That isn’t a picture Matty takes: PNG, JPEG, GIF or WebP."
	announceImageBigText   = "That picture is too large; 2 MB is the limit."
	announceSiteURLText    = "Set the Site URL under Environment > Web Server first, so a picture uploaded here has an address."
	announceDMText         = "The test could not be sent to your messages with the bot."
	announceNoChannelsText = "No channels match. For a private channel, type team/channel, the names in its address."
)

var announceImageIDRE = regexp.MustCompile(`^[0-9a-f]{16}$`)

// announceImageTextRE finds the pictures uploaded here shown by address in
// Markdown, as in ![](https://chat.example.test/plugins/ceo.villa.matty/static/announce/<id>).
var announceImageTextRE = regexp.MustCompile(`/static/announce/([0-9a-f]{16})`)

// announceView is one announcement as the console's list shows it.
type announceView struct {
	announcement

	// The next time it posts (milliseconds; 0 for none), and whether it
	// never will again.
	Next     int64 `json:"next,omitempty"`
	Finished bool  `json:"finished,omitempty"`

	// Its newest copy.
	Last *announceCopy `json:"last,omitempty"`

	// Whether it is the one the plugin came with, unchanged.
	ReadyMade bool `json:"readyMade,omitempty"`

	// Each channel's "Team / Channel", by id.
	ChannelNames map[string]string `json:"channelNames"`
}

type announceList struct {
	On   bool   `json:"on"`
	Zone string `json:"zone"`

	// Ntfy is whether notices to ntfy are on, for one to go there too.
	Ntfy bool `json:"ntfy,omitempty"`

	Announcements []announceView `json:"announcements"`
}

type announceSaveRequest struct {
	Announcement announcement `json:"announcement"`
	EditLast     bool         `json:"editLast,omitempty"`
}

type announceSaved struct {
	Announcement announceView `json:"announcement"`
	Warnings     []string     `json:"warnings"`
	Edited       int          `json:"edited,omitempty"`
}

type announceChannel struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Private bool   `json:"private,omitempty"`
}

// channelNamer names channels as "Team / Channel", asking Mattermost once
// per channel and team.
type channelNamer struct {
	p     *Plugin
	teams map[string]string
	names map[string]string
}

func (p *Plugin) newChannelNamer() *channelNamer {
	return &channelNamer{p: p, teams: map[string]string{}, names: map[string]string{}}
}

func (n *channelNamer) name(channelID string) string {
	if name, known := n.names[channelID]; known {
		return name
	}

	name := ""
	if channel, appErr := n.p.API.GetChannel(channelID); appErr == nil && channel != nil {
		name = n.label(channel)
	}
	n.names[channelID] = name

	return name
}

func (n *channelNamer) label(channel *model.Channel) string {
	team, known := n.teams[channel.TeamId]
	if !known {
		if found, appErr := n.p.API.GetTeam(channel.TeamId); appErr == nil && found != nil {
			team = found.DisplayName
		}
		n.teams[channel.TeamId] = team
	}

	words := channel.DisplayName
	if words == "" {
		words = channel.Name
	}
	if channel.DeleteAt != 0 {
		words += " (archived)"
	}
	if team == "" {
		return words
	}

	return team + " / " + words
}

// view is how the list shows a, now.
func (p *Plugin) announceViewOf(a *announcement, namer *channelNamer, now time.Time) announceView {
	view := announceView{announcement: *a, ReadyMade: a.readyMade(), ChannelNames: map[string]string{}}

	if plan, err := a.Schedule.plan(); err == nil {
		from := now
		if due := time.UnixMilli(a.DueFrom); a.DueFrom > 0 && due.After(from) {
			from = due
		}
		if next, ok := plan.next(from); ok {
			view.Next = next.UnixMilli()
		} else {
			view.Finished = true
		}
	}

	if copies, err := p.announceHistory(a.ID); err == nil && len(copies) > 0 {
		last := copies[0]
		view.Last = &last
	}

	for _, channelID := range a.Channels {
		view.ChannelNames[channelID] = namer.name(channelID)
	}

	return view
}

// adminZone is the admin's own Mattermost time zone, which a new
// announcement starts in, or "".
func (p *Plugin) adminZone(userID string) string {
	user, appErr := p.API.GetUser(userID)
	if appErr != nil || user == nil {
		return ""
	}

	zone := user.GetPreferredTimezone()
	if _, ok := announceZone(zone); !ok {
		return ""
	}

	return zone
}

// checkAnnounceChannels is whether every channel can take an announcement:
// it exists, is public or private, and is not archived.
func (p *Plugin) checkAnnounceChannels(channelIDs []string) error {
	for _, channelID := range channelIDs {
		channel, appErr := p.API.GetChannel(channelID)
		switch {
		case appErr != nil || channel == nil:
			return errors.New(announceChannelText)
		case channel.Type != model.ChannelTypeOpen && channel.Type != model.ChannelTypePrivate:
			return errors.New(announceChannelKind)
		case channel.DeleteAt != 0:
			return errors.New(announceArchivedText)
		}
	}

	return nil
}

// checkTimeLeft refuses a schedule that would never post from now on: a
// one-time date in the past, or a last day gone by.
func checkTimeLeft(s announceSchedule, now time.Time) error {
	plan, err := s.plan()
	if err != nil {
		return err
	}
	if _, ok := plan.next(now); ok {
		return nil
	}
	if s.Kind == announceOnce {
		return errors.New(announcePastText)
	}

	return errors.New(announceNoTimeLeftText)
}

func readAnnounceJSON(w http.ResponseWriter, r *http.Request, into any) bool {
	if json.NewDecoder(io.LimitReader(r.Body, maxAnnounceRequestBytes)).Decode(into) != nil {
		writeError(w, http.StatusBadRequest, announceBadRequest)
		return false
	}

	return true
}

func writeAnnounceError(w http.ResponseWriter, err error) {
	switch err.Error() {
	case announceStoreText:
		writeError(w, http.StatusServiceUnavailable, err.Error())
	case announceMissingText:
		writeError(w, http.StatusNotFound, err.Error())
	default:
		writeError(w, http.StatusBadRequest, err.Error())
	}
}

// handleAnnouncements is the list, and making, changing and deleting one.
func (p *Plugin) handleAnnouncements(w http.ResponseWriter, r *http.Request, userID string) {
	if !p.isSystemAdmin(userID) {
		writeError(w, http.StatusForbidden, announceAdminText)
		return
	}

	now := p.announcer().now()

	switch r.Method {
	case http.MethodGet:
		ids, err := p.announceIDs()
		if err != nil {
			writeAnnounceError(w, err)
			return
		}

		namer := p.newChannelNamer()
		list := announceList{On: p.getConfiguration().EnableAnnouncements, Zone: p.adminZone(userID), Ntfy: p.getConfiguration().EnableNtfy, Announcements: []announceView{}}
		for _, id := range ids {
			a, err := p.loadAnnouncement(id)
			if err != nil {
				writeAnnounceError(w, err)
				return
			}
			if a != nil {
				list.Announcements = append(list.Announcements, p.announceViewOf(a, namer, now))
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, list)

	case http.MethodPost:
		var request announceSaveRequest
		if !readAnnounceJSON(w, r, &request) {
			return
		}
		p.createAnnouncement(w, request.Announcement, userID, now)

	case http.MethodPut:
		var request announceSaveRequest
		if !readAnnounceJSON(w, r, &request) {
			return
		}
		p.updateAnnouncement(w, request, userID, now)

	case http.MethodDelete:
		p.deleteAnnouncement(w, strings.TrimSpace(r.URL.Query().Get("id")), userID)

	default:
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed.")
	}
}

func (p *Plugin) createAnnouncement(w http.ResponseWriter, a announcement, userID string, now time.Time) {
	a.tidy()
	warnings, err := a.check(p.siteURL())
	if err == nil {
		err = checkTimeLeft(a.Schedule, now)
	}
	if err == nil {
		err = p.checkAnnounceChannels(a.Channels)
	}
	if err != nil {
		writeAnnounceError(w, err)
		return
	}

	ids, err := p.announceIDs()
	if err != nil {
		writeAnnounceError(w, err)
		return
	}
	if len(ids) >= announceMostAnnouncements {
		writeError(w, http.StatusConflict, announceTooManyText)
		return
	}

	a.ID = model.NewId()
	a.Paused = false
	a.setNtfy(a.Ntfy)
	a.DueFrom = now.UnixMilli()
	a.MadeBy, a.MadeAt = userID, now.UnixMilli()
	a.ChangedBy, a.ChangedAt = userID, now.UnixMilli()

	stored, err := json.Marshal(a)
	if err != nil {
		writeAnnounceError(w, errAnnounceStore)
		return
	}
	if written, appErr := p.API.KVSetWithOptions(announceDocKey(a.ID), stored, model.PluginKVSetOptions{Atomic: true}); appErr != nil || !written {
		writeAnnounceError(w, errAnnounceStore)
		return
	}

	if err := p.announceKVChange(kvAnnounceIndex, func(old []byte) ([]byte, error) {
		var ids []string
		if len(old) > 0 && json.Unmarshal(old, &ids) != nil {
			return nil, errAnnounceStore
		}

		return json.Marshal(append(ids, a.ID))
	}); err != nil {
		_ = p.API.KVDelete(announceDocKey(a.ID))
		writeAnnounceError(w, err)

		return
	}

	p.API.LogInfo("A system admin made an announcement", "user_id", userID, "announcement", a.ID)
	writeJSON(w, http.StatusOK, announceSaved{Announcement: p.announceViewOf(&a, p.newChannelNamer(), now), Warnings: nonNil(warnings)})
}

func (p *Plugin) updateAnnouncement(w http.ResponseWriter, request announceSaveRequest, userID string, now time.Time) {
	draft := request.Announcement
	draft.tidy()
	if draft.ID == "" {
		writeError(w, http.StatusBadRequest, announceIDText)
		return
	}

	warnings, err := draft.check(p.siteURL())
	if err == nil {
		err = p.checkAnnounceChannels(draft.Channels)
	}
	if err != nil {
		writeAnnounceError(w, err)
		return
	}

	saved, err := p.changeAnnouncement(draft.ID, func(a *announcement) error {
		if !sameSchedule(a.Schedule, draft.Schedule) {
			if err := checkTimeLeft(draft.Schedule, now); err != nil {
				return err
			}
			a.DueFrom = now.UnixMilli()
		}

		a.Name, a.Channels, a.Message, a.Card = draft.Name, draft.Channels, draft.Message, draft.Card
		a.Notify, a.Schedule = draft.Notify, draft.Schedule
		a.RemovePrevious, a.PinNewest = draft.RemovePrevious, draft.PinNewest
		a.setNtfy(draft.Ntfy)
		a.ChangedBy, a.ChangedAt = userID, now.UnixMilli()

		return nil
	})
	if err != nil {
		writeAnnounceError(w, err)
		return
	}

	answer := announceSaved{Warnings: nonNil(warnings)}
	if request.EditLast {
		answer.Edited = p.editLastCopies(saved, now)
	}
	answer.Announcement = p.announceViewOf(saved, p.newChannelNamer(), now)

	writeJSON(w, http.StatusOK, answer)
}

func sameSchedule(a, b announceSchedule) bool {
	left, _ := json.Marshal(a)
	right, _ := json.Marshal(b)

	return string(left) == string(right)
}

func nonNil(words []string) []string {
	if words == nil {
		return []string{}
	}

	return words
}

// deleteAnnouncement takes one away with its history. Copies already posted
// stay where they are, and are noted in announce_kept_posts so that the
// pictures they show stay while they stand (sweepAnnounceImages).
func (p *Plugin) deleteAnnouncement(w http.ResponseWriter, id, userID string) {
	if noAnnouncementID(id) {
		writeError(w, http.StatusBadRequest, announceIDText)
		return
	}

	copies, err := p.announceHistory(id)
	if err != nil {
		writeAnnounceError(w, err)
		return
	}
	var posted []string
	for _, c := range copies {
		if c.State == copyPosted && c.Post != "" {
			posted = append(posted, c.Post)
		}
	}
	if len(posted) > 0 {
		if err := p.announceKVChange(kvAnnounceKeptPosts, func(old []byte) ([]byte, error) {
			var kept []string
			if len(old) > 0 && json.Unmarshal(old, &kept) != nil {
				return nil, errAnnounceStore
			}

			return json.Marshal(mergeIDs(kept, posted))
		}); err != nil {
			writeAnnounceError(w, err)
			return
		}
	}

	if err := p.announceKVChange(kvAnnounceIndex, func(old []byte) ([]byte, error) {
		var ids []string
		if len(old) > 0 && json.Unmarshal(old, &ids) != nil {
			return nil, errAnnounceStore
		}

		kept := make([]string, 0, len(ids))
		for _, other := range ids {
			if other != id {
				kept = append(kept, other)
			}
		}

		return json.Marshal(kept)
	}); err != nil {
		writeAnnounceError(w, err)
		return
	}

	_ = p.API.KVDelete(announceDocKey(id))
	_ = p.API.KVDelete(announceHistoryKey(id))

	p.API.LogInfo("A system admin deleted an announcement", "user_id", userID, "announcement", id)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// announceImageIDs is the pictures uploaded here that a uses, in the card's
// picture fields or by address in its Markdown.
func announceImageIDs(a *announcement) []string {
	texts := []string{a.Message, a.Card.Pretext, a.Card.Text}
	for _, field := range a.Card.Fields {
		texts = append(texts, field.Value)
	}

	return append(announceImageIDsIn(a.Card.AuthorIcon, a.Card.Image, a.Card.Thumb, a.Card.FooterIcon), announceImageIDsInText(texts...)...)
}

// announceImageIDsInText is the pictures uploaded here named in Markdown.
func announceImageIDsInText(texts ...string) []string {
	var ids []string
	for _, text := range texts {
		for _, found := range announceImageTextRE.FindAllStringSubmatch(text, -1) {
			ids = append(ids, found[1])
		}
	}

	return ids
}

// announceImageIDsIn is the pictures uploaded here among addresses.
func announceImageIDsIn(addresses ...string) []string {
	var ids []string
	for _, address := range addresses {
		parsed, err := url.Parse(address)
		if err != nil {
			continue
		}
		at := strings.LastIndex(parsed.Path, "/static/announce/")
		if at < 0 {
			continue
		}
		if id := parsed.Path[at+len("/static/announce/"):]; announceImageIDRE.MatchString(id) {
			ids = append(ids, id)
		}
	}

	return ids
}

// mergeIDs is kept with each of more not in it already added at the end.
func mergeIDs(kept, more []string) []string {
	seen := map[string]bool{}
	for _, id := range kept {
		seen[id] = true
	}
	for _, id := range more {
		if !seen[id] {
			seen[id] = true
			kept = append(kept, id)
		}
	}

	return kept
}

// handleAnnouncementPause pauses one, or resumes it. Resumed, it posts from
// its next time on, never for a time that passed while it was paused.
func (p *Plugin) handleAnnouncementPause(w http.ResponseWriter, r *http.Request, userID string) {
	if !p.isSystemAdmin(userID) {
		writeError(w, http.StatusForbidden, announceAdminText)
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed.")
		return
	}

	var request struct {
		ID     string `json:"id"`
		Paused bool   `json:"paused"`
	}
	if !readAnnounceJSON(w, r, &request) {
		return
	}

	now := p.announcer().now()
	saved, err := p.changeAnnouncement(strings.TrimSpace(request.ID), func(a *announcement) error {
		if a.Paused && !request.Paused {
			a.DueFrom = now.UnixMilli()
		}
		a.Paused = request.Paused
		a.ChangedBy, a.ChangedAt = userID, now.UnixMilli()

		return nil
	})
	if err != nil {
		writeAnnounceError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, announceSaved{Announcement: p.announceViewOf(saved, p.newChannelNamer(), now), Warnings: []string{}})
}

// handleAnnouncementTest posts a draft to the admin's own messages with the
// bot, notifying nobody, so it can be seen as people will see it. It is not
// in any history, and works while Post announcements is off.
func (p *Plugin) handleAnnouncementTest(w http.ResponseWriter, r *http.Request, userID string) {
	if !p.isSystemAdmin(userID) {
		writeError(w, http.StatusForbidden, announceAdminText)
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed.")
		return
	}

	var request announceSaveRequest
	if !readAnnounceJSON(w, r, &request) {
		return
	}

	draft := request.Announcement
	draft.tidy()
	warnings, err := draft.checkContent(p.siteURL())
	if err != nil {
		writeAnnounceError(w, err)
		return
	}

	r2 := p.announcer()
	now := r2.now()
	if !r2.tests.allowAt(userID, now) {
		writeTooMany(w, announceTestsText, r2.tests, userID, now)
		return
	}

	botID := p.getBotUserID()
	if botID == "" {
		writeError(w, http.StatusServiceUnavailable, announceNoBotText)
		return
	}

	channel, appErr := p.API.GetDirectChannel(userID, botID)
	if appErr != nil || channel == nil {
		writeError(w, http.StatusServiceUnavailable, announceDMText)
		return
	}

	if draft.ID == "" {
		draft.ID = "test"
	}
	if _, appErr := p.API.CreatePost(draft.buildPost(botID, channel.Id, true)); appErr != nil {
		p.API.LogWarn("Could not post an announcement’s test", "error", appErr.Error())
		writeError(w, http.StatusServiceUnavailable, announceDMText)

		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "warnings": nonNil(warnings)})
}

// handleAnnouncementNow posts a saved announcement now, in every channel,
// whether or not it is paused, as it would post on its schedule.
func (p *Plugin) handleAnnouncementNow(w http.ResponseWriter, r *http.Request, userID string) {
	if !p.isSystemAdmin(userID) {
		writeError(w, http.StatusForbidden, announceAdminText)
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed.")
		return
	}

	var request struct {
		ID string `json:"id"`
	}
	if !readAnnounceJSON(w, r, &request) {
		return
	}

	if !p.getConfiguration().EnableAnnouncements {
		writeError(w, http.StatusConflict, announceOffText)
		return
	}

	a, err := p.loadAnnouncement(strings.TrimSpace(request.ID))
	if err == nil && a == nil {
		err = errors.New(announceMissingText)
	}
	if err != nil {
		writeAnnounceError(w, err)
		return
	}

	if p.getBotUserID() == "" {
		writeError(w, http.StatusServiceUnavailable, announceNoBotText)
		return
	}

	now := p.announcer().now()
	copies := p.postAnnouncement(a, time.Time{}, copyNow, now)
	p.API.LogInfo("A system admin posted an announcement now", "user_id", userID, "announcement", a.ID)

	writeJSON(w, http.StatusOK, map[string]any{"copies": copies})
}

// handleAnnouncementHistory is one announcement's last 50 copies.
func (p *Plugin) handleAnnouncementHistory(w http.ResponseWriter, r *http.Request, userID string) {
	if !p.isSystemAdmin(userID) {
		writeError(w, http.StatusForbidden, announceAdminText)
		return
	}
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed.")
		return
	}

	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if noAnnouncementID(id) {
		writeError(w, http.StatusBadRequest, announceIDText)
		return
	}

	copies, err := p.announceHistory(id)
	if err != nil {
		writeAnnounceError(w, err)
		return
	}
	if copies == nil {
		copies = []announceCopy{}
	}

	namer := p.newChannelNamer()
	names := map[string]string{}
	for _, c := range copies {
		if c.Channel != "" {
			names[c.Channel] = namer.name(c.Channel)
		}
	}

	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"copies": copies, "channelNames": names})
}

// handleAnnouncementImage keeps a picture for a card and answers its
// address. PNG, JPEG, GIF or WebP, told by its bytes; never SVG, which a
// client would not draw in a card.
func (p *Plugin) handleAnnouncementImage(w http.ResponseWriter, r *http.Request, userID string) {
	if !p.isSystemAdmin(userID) {
		writeError(w, http.StatusForbidden, announceAdminText)
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed.")
		return
	}

	site := strings.TrimRight(p.siteURL(), "/")
	if parsed, err := url.Parse(site); site == "" || err != nil || parsed.Host == "" {
		writeError(w, http.StatusConflict, announceSiteURLText)
		return
	}

	image, err := io.ReadAll(io.LimitReader(r.Body, maxAnnounceImageBytes+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, announceImageText)
		return
	}
	if len(image) > maxAnnounceImageBytes {
		writeError(w, http.StatusRequestEntityTooLarge, announceImageBigText)
		return
	}

	contentType := announceImageType(image)
	if contentType == "" {
		writeError(w, http.StatusBadRequest, announceImageText)
		return
	}

	id := newID()
	stored, err := json.Marshal(announceImage{ContentType: contentType, Data: image, At: p.announcer().now().UnixMilli()})
	if id == "" || err != nil {
		writeAnnounceError(w, errAnnounceStore)
		return
	}
	if appErr := p.API.KVSet(kvAnnounceImagePrefix+id, stored); appErr != nil {
		writeAnnounceError(w, errAnnounceStore)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"url": site + "/plugins/" + manifestID + "/static/announce/" + id})
}

// announceImageType is a picture's type from its bytes, or "" for one a
// card does not take.
func announceImageType(data []byte) string {
	switch sniffed := http.DetectContentType(data); sniffed {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return sniffed
	default:
		return ""
	}
}

// serveAnnounceImage answers /static/announce/<id> with no session, as the
// artwork is: whoever can see a copy can load its pictures, uploaded or built
// in (announce_apps.go). A picture's address never changes what it holds, so
// a client may keep it for long.
func (p *Plugin) serveAnnounceImage(w http.ResponseWriter, r *http.Request, id string) {
	if !announceImageIDRE.MatchString(id) {
		writeError(w, http.StatusNotFound, "Not found.")
		return
	}

	const cacheControl = "public, max-age=31536000, immutable"
	if builtIn := builtInAnnouncePicture(id); builtIn != nil {
		writeImage(w, r, builtIn.ContentType, builtIn.Data, cacheControl)
		return
	}

	key := kvAnnounceImagePrefix + id
	load := func() (*storedBrand, bool, error) {
		done, err := p.publicPictures().takeTurn()
		if err != nil {
			return nil, false, err
		}
		defer done()

		raw, appErr := p.API.KVGet(key)
		if appErr != nil || len(raw) == 0 {
			return nil, false, nil
		}
		var stored storedBrand
		if json.Unmarshal(raw, &stored) != nil || len(stored.Data) == 0 || stored.ContentType == "" {
			return nil, true, nil
		}

		return &stored, true, nil
	}

	if !p.servePublicPicture(w, r, key, cacheControl, load) {
		writeError(w, http.StatusNotFound, "Not found.")
	}
}

// handleAnnouncementChannels is channels an announcement can go to: the
// public ones on every team whose names match, or the one channel named
// team/channel, public or private, as in its address.
func (p *Plugin) handleAnnouncementChannels(w http.ResponseWriter, r *http.Request, userID string) {
	if !p.isSystemAdmin(userID) {
		writeError(w, http.StatusForbidden, announceAdminText)
		return
	}
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed.")
		return
	}

	query := strings.TrimSpace(r.URL.Query().Get("q"))
	found := []announceChannel{}
	namer := p.newChannelNamer()

	add := func(channel *model.Channel) {
		if channel == nil || channel.DeleteAt != 0 || (channel.Type != model.ChannelTypeOpen && channel.Type != model.ChannelTypePrivate) {
			return
		}
		for _, already := range found {
			if already.ID == channel.Id {
				return
			}
		}
		found = append(found, announceChannel{ID: channel.Id, Name: namer.label(channel), Private: channel.Type == model.ChannelTypePrivate})
	}

	if team, channel, named := strings.Cut(query, "/"); named {
		if resolved, appErr := p.API.GetChannelByNameForTeamName(strings.TrimSpace(team), strings.TrimSpace(channel), false); appErr == nil {
			add(resolved)
		}
	} else if query != "" {
		teams, appErr := p.API.GetTeams()
		if appErr == nil {
			for _, team := range teams {
				channels, appErr := p.API.SearchChannels(team.Id, query)
				if appErr != nil {
					continue
				}
				for _, channel := range channels {
					add(channel)
				}
			}
		}
	}

	sort.SliceStable(found, func(i, j int) bool { return strings.ToLower(found[i].Name) < strings.ToLower(found[j].Name) })
	if len(found) > 20 {
		found = found[:20]
	}

	answer := map[string]any{"channels": found}
	if query != "" && len(found) == 0 {
		answer["note"] = announceNoChannelsText
	}
	writeJSON(w, http.StatusOK, answer)
}
