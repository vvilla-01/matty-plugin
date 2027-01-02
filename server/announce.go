package main

import (
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mattermost/mattermost/server/public/model"
)

// Announcements: posts a system admin writes once and the bot posts for them,
// once at a date and time or again and again (announce_schedule.go), into
// chosen channels. Made in System Console > Plugins > Matty > Announcements
// (webapp/src/components/AdminAnnouncements.tsx), through the admin routes
// in announce_api.go.
//
// A post is a message in Markdown and, below it, one card: Mattermost's
// message attachment, which Mattermost's web and mobile apps and Matty all
// draw. The card's author line (a picture and a name) and its small picture
// at the top right are how an announcement wears a face of its own, since
// Mattermost strips a per-post name and picture from anything a plugin
// posts. Links are Markdown links and the card's title link.
//
// Nothing posts while Post announcements (EnableAnnouncements) is off; the
// list stays. Each time an announcement is due is posted once across every
// node of a cluster: a node claims it with an atomic write before posting,
// and a node that loses the claim posts nothing (announce_run.go).
//
// Kept in the plugin's store, never in the configuration, so a settings
// backup does not carry them:
//
//	announce_index       the ids, in the order they were made
//	announce_doc_<id>    one announcement
//	announce_hist_<id>   its last 50 copies, newest first
//	announce_sent_<id>_<unix>  the claim on one time it was due (30 days)
//	announce_img_<id>    a picture uploaded for a card, with when
//	announce_kept_posts  copies of deleted announcements whose pictures
//	                     stay while the copies stand
//	announce_sweep_<day> the claim on one day's sweep of pictures (2 days)
//	announce_on_since    when Post announcements was last switched on
//	announce_apps        that the list was given the ready-made announcement
//	                     (announce_apps.go)

const (
	kvAnnounceIndex         = "announce_index"
	kvAnnounceDocPrefix     = "announce_doc_"
	kvAnnounceHistoryPrefix = "announce_hist_"
	kvAnnounceSentPrefix    = "announce_sent_"
	kvAnnounceImagePrefix   = "announce_img_"
	kvAnnounceKeptPosts     = "announce_kept_posts"
	kvAnnounceSweepPrefix   = "announce_sweep_"
	kvAnnounceOnSince       = "announce_on_since"

	// announceProp marks a post as an announcement's copy, with its id. Any
	// member can set props, so a client trusts it only on the bot's posts.
	announceProp = "matty_announcement"

	announceMostAnnouncements = 100
	announceMostChannels      = 20
	announceMostHistory       = 50
	announceMostFields        = 25

	announceMostName     = 80
	announceMostMessage  = model.PostMessageMaxRunesV2
	announceMostLong     = 4096
	announceMostTitle    = 256
	announceMostFooter   = 2048
	announceMostValue    = 1024
	announceMostFallback = 300

	announceNotifyHere    = "here"
	announceNotifyChannel = "channel"
)

// What a copy in the history is.
const (
	copyPosted  = "posted"
	copyFailed  = "failed"
	copyMissed  = "missed"
	copyRemoved = "removed"

	// Claimed and being posted: written before a copy is posted and
	// replaced by what happened.
	copyClaimed = "claimed"

	// How it came to be posted.
	copyScheduled = "scheduled"
	copyLate      = "late"
	copyNow       = "now"
)

// The editor's words for what it cannot save, which the server says too.
const (
	announceNameText        = "Give it a name."
	announceNameLongText    = "The name is longer than 80 characters."
	announceEmptyText       = "Write a message or fill in the card."
	announceChannelsText    = "Choose at least one channel to post in."
	announceManyChannels    = "Choose at most 20 channels."
	announceChannelText     = "One of the channels can’t be found. Choose it again."
	announceArchivedText    = "One of the channels is archived. Choose another."
	announceChannelKind     = "Announcements go to public or private channels, not to direct or group messages."
	announceMessageLong     = "The message is longer than Mattermost takes in one post."
	announceCardLongText    = "Part of the card is too long: titles and names take 256 characters, a field’s value 1,024, the footer 2,048 and the text 4,096."
	announceFieldsText      = "A card takes at most 25 fields."
	announceColorText       = "The colour must look like #1c58d9."
	announceNotifyText      = "Notify is nobody, @here or @channel."
	announceMentionText     = "Choose who is notified under Notify rather than typing @here, @channel or @all."
	announcePictureText     = "A picture must be an https address or a picture uploaded here."
	announceCardLinkText    = "The card’s links must start https:// or http://. To open an app, link to an https page that opens it."
	announceTitleLinkText   = "Give the card a title for its link."
	announceAuthorLinkText  = "Give the card an author name for its link."
	announceTooManyText     = "There are 100 announcements already. Delete one first."
	announceStoreText       = "The announcements could not be read or saved just now. Try again in a moment."
	announceMissingText     = "That announcement is gone. It may have been deleted in another window."
	announceOffText         = "Announcements are off. Switch on Post announcements and save first."
	announceNoBotText       = "The bot isn’t ready yet, so nothing can be posted. Look at Bot account."
	announceAppLinkText     = "Links that start %s:// open only where an app takes them, and Matty opens only https, http and email links. Link to an https page that opens the app instead."
	announceObtainiumText   = "For Obtainium, use the https link Obtainium’s own site gives for adding an app, which opens Obtainium from the browser."
	announceKeptRepliesText = "kept: it has replies"
	announceKeptUnreadText  = "kept: its replies could not be read"
	announceKeptRefusedText = "kept: Mattermost refused to remove it"
)

// The history's words for a copy that did not go out as planned.
const (
	copyNoChannelText = "The channel can’t be found."
	copyArchivedText  = "The channel is archived."
	copyRefusedText   = "Mattermost refused the post."
	copyNoBotText     = "The bot wasn’t ready."
	copyMissedText    = "Missed: the server was down at the time, and it would have been over 6 hours late."
	copyGoneText      = "It was already gone."
	copyStoppedText   = "The server stopped before this copy was posted."

	// A copy posted in a channel the bot is not a member of: Mattermost
	// takes the post, but its @here or @channel notifies nobody.
	copyNotJoinedText       = "Posted, but the bot could not join the channel."
	copyNotJoinedNotifyText = "Posted, but the bot could not join the channel, so nobody was notified."
)

var errAnnounceStore = errors.New(announceStoreText)

// announcement is one, as stored and as the editor sends it.
type announcement struct {
	ID       string           `json:"id"`
	Name     string           `json:"name"`
	Paused   bool             `json:"paused"`
	Channels []string         `json:"channels"`
	Message  string           `json:"message"`
	Card     announceCard     `json:"card"`
	Notify   string           `json:"notify"`
	Schedule announceSchedule `json:"schedule"`

	// Remove the previous copy in a channel when a new one is posted there,
	// unless anybody but the bot has replied to it; and pin the newest copy,
	// taking the pin off the one before.
	RemovePrevious bool `json:"removePrevious"`
	PinNewest      bool `json:"pinNewest"`

	// Ntfy is whether it also goes to the ntfy topic for announcements
	// (ntfy.go). Kept as true or not at all; an editor that does not know it
	// says nothing of it, and leaves it as it is.
	Ntfy *bool `json:"ntfy,omitempty"`

	// DueFrom, in milliseconds: only times at or after it are due. Set when
	// it is made, when its schedule is changed and when it is resumed, so
	// none of those posts at once for a time already past.
	DueFrom int64 `json:"dueFrom"`

	MadeBy    string `json:"madeBy,omitempty"`
	MadeAt    int64  `json:"madeAt,omitempty"`
	ChangedBy string `json:"changedBy,omitempty"`
	ChangedAt int64  `json:"changedAt,omitempty"`
}

// announceCard is the card under the message: a message attachment.
type announceCard struct {
	Color      string          `json:"color,omitempty"`
	Pretext    string          `json:"pretext,omitempty"`
	AuthorName string          `json:"authorName,omitempty"`
	AuthorIcon string          `json:"authorIcon,omitempty"`
	AuthorLink string          `json:"authorLink,omitempty"`
	Title      string          `json:"title,omitempty"`
	TitleLink  string          `json:"titleLink,omitempty"`
	Text       string          `json:"text,omitempty"`
	Fields     []announceField `json:"fields,omitempty"`
	Image      string          `json:"image,omitempty"`
	Thumb      string          `json:"thumb,omitempty"`
	Footer     string          `json:"footer,omitempty"`
	FooterIcon string          `json:"footerIcon,omitempty"`
}

type announceField struct {
	Title string `json:"title"`
	Value string `json:"value"`
	Short bool   `json:"short,omitempty"`
}

// announceCopy is one line of an announcement's history.
type announceCopy struct {
	// When it was posted or tried, and the time it was due (0 for Post now).
	At  int64 `json:"at"`
	For int64 `json:"for,omitempty"`

	How     string `json:"how,omitempty"`
	State   string `json:"state"`
	Channel string `json:"channel,omitempty"`
	Post    string `json:"post,omitempty"`
	Note    string `json:"note,omitempty"`
	Edited  int64  `json:"edited,omitempty"`
	Pinned  bool   `json:"pinned,omitempty"`
}

func (c announceCard) empty() bool {
	return c.Pretext == "" && c.AuthorName == "" && c.AuthorIcon == "" && c.Title == "" &&
		c.Text == "" && len(c.Fields) == 0 && c.Image == "" && c.Thumb == "" && c.Footer == ""
}

// tidy trims what an admin typed and drops fields with nothing in them.
func (a *announcement) tidy() {
	a.Name = strings.TrimSpace(a.Name)
	a.Notify = strings.TrimSpace(a.Notify)
	a.Message = strings.TrimRight(a.Message, " \t\r\n")

	c := &a.Card
	for _, field := range []*string{&c.Color, &c.AuthorName, &c.AuthorIcon, &c.AuthorLink, &c.Title, &c.TitleLink, &c.Image, &c.Thumb, &c.Footer, &c.FooterIcon} {
		*field = strings.TrimSpace(*field)
	}
	c.Pretext = strings.TrimRight(c.Pretext, " \t\r\n")
	c.Text = strings.TrimRight(c.Text, " \t\r\n")

	fields := c.Fields[:0:0]
	for _, field := range c.Fields {
		field.Title = strings.TrimSpace(field.Title)
		field.Value = strings.TrimRight(field.Value, " \t\r\n")
		if field.Title != "" || field.Value != "" {
			fields = append(fields, field)
		}
	}
	c.Fields = fields

	channels := make([]string, 0, len(a.Channels))
	seen := map[string]bool{}
	for _, channel := range a.Channels {
		channel = strings.TrimSpace(channel)
		if channel != "" && !seen[channel] {
			seen[channel] = true
			channels = append(channels, channel)
		}
	}
	a.Channels = channels
}

// setNtfy takes what an editor says of Ntfy, nil for nothing.
func (a *announcement) setNtfy(said *bool) {
	switch {
	case said == nil:
	case *said:
		a.Ntfy = said
	default:
		a.Ntfy = nil
	}
}

var (
	announceColorRE = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

	// Mattermost still reads @here, @channel or @all in a word once it trims
	// marks such as _ . - and : off the word's ends, so only a letter or a
	// digit on either side lets one stand.
	announceMentionRE = regexp.MustCompile(`(?i)(^|[^\p{L}\p{N}])@(here|channel|all)($|[^\p{L}\p{N}])`)

	// A scheme at the start of a Markdown link's target, or before :// in
	// bare text.
	announceLinkSchemeRE = regexp.MustCompile(`\]\(\s*<?([A-Za-z][A-Za-z0-9+.-]*):|(?:^|[^A-Za-z0-9+.-])([A-Za-z][A-Za-z0-9+.-]*)://`)

	// A whole https link, with what is before it.
	announceWebLinkRE = regexp.MustCompile(`(?i)(^|[^A-Za-z0-9+.-])https?://[^\s<>()\[\]]*`)

	announceImagePathRE = regexp.MustCompile(`^/plugins/` + regexp.QuoteMeta(manifestID) + `/static/announce/[0-9a-f]{16}$`)
)

// check is whether the announcement can be saved, in the editor's words,
// with warnings it can be saved despite. siteURL is Mattermost's Site URL,
// whose own uploaded pictures are taken whatever its scheme. The channels
// are checked against Mattermost apart (checkAnnounceChannels).
func (a *announcement) check(siteURL string) (warnings []string, err error) {
	if a.Name == "" {
		return nil, errors.New(announceNameText)
	}
	if utf8.RuneCountInString(a.Name) > announceMostName {
		return nil, errors.New(announceNameLongText)
	}
	if len(a.Channels) == 0 {
		return nil, errors.New(announceChannelsText)
	}
	if len(a.Channels) > announceMostChannels {
		return nil, errors.New(announceManyChannels)
	}
	switch a.Notify {
	case "", announceNotifyHere, announceNotifyChannel:
	default:
		return nil, errors.New(announceNotifyText)
	}
	if _, err := a.Schedule.plan(); err != nil {
		return nil, err
	}

	return a.checkContent(siteURL)
}

// checkContent is check for what is posted alone: the message and the card.
// A test of a draft needs no more.
func (a *announcement) checkContent(siteURL string) (warnings []string, err error) {
	if a.Message == "" && a.Card.empty() {
		return nil, errors.New(announceEmptyText)
	}
	// Measured as posted, with who is notified in front.
	if utf8.RuneCountInString(a.message(false)) > announceMostMessage {
		return nil, errors.New(announceMessageLong)
	}

	c := a.Card
	if c.Color != "" && !announceColorRE.MatchString(c.Color) {
		return nil, errors.New(announceColorText)
	}
	if len(c.Fields) > announceMostFields {
		return nil, errors.New(announceFieldsText)
	}

	long := []struct {
		text string
		most int
	}{
		{c.Pretext, announceMostLong}, {c.Text, announceMostLong}, {c.AuthorName, announceMostTitle},
		{c.Title, announceMostTitle}, {c.Footer, announceMostFooter},
	}
	for _, field := range c.Fields {
		long = append(long, struct {
			text string
			most int
		}{field.Title, announceMostTitle}, struct {
			text string
			most int
		}{field.Value, announceMostValue})
	}
	for _, part := range long {
		if utf8.RuneCountInString(part.text) > part.most {
			return nil, errors.New(announceCardLongText)
		}
	}

	// Who is notified is chosen, never typed: typed, @channel would notify
	// the whole channel from a field nobody looks at as a mention.
	marked := []string{a.Message, c.Pretext, c.Text}
	for _, field := range c.Fields {
		marked = append(marked, field.Value)
	}
	for _, text := range marked {
		if announceMentionRE.MatchString(text) {
			return nil, errors.New(announceMentionText)
		}
	}

	for _, picture := range []string{c.AuthorIcon, c.Image, c.Thumb, c.FooterIcon} {
		if picture != "" && !announcePictureOK(picture, siteURL) {
			return nil, errors.New(announcePictureText)
		}
	}

	if c.TitleLink != "" && c.Title == "" {
		return nil, errors.New(announceTitleLinkText)
	}
	if c.AuthorLink != "" && c.AuthorName == "" {
		return nil, errors.New(announceAuthorLinkText)
	}
	for _, link := range []string{c.AuthorLink, c.TitleLink} {
		if link != "" && !model.IsValidHTTPURL(link) {
			return nil, errors.New(announceCardLinkText)
		}
	}

	attachment := a.attachment()
	if attachment != nil {
		if err := attachment.IsValid(); err != nil {
			return nil, errors.New(announceCardLinkText)
		}
	}

	texts := []string{a.Message, c.Pretext, c.Text}
	for _, field := range c.Fields {
		texts = append(texts, field.Value)
	}

	return announceLinkWarnings(texts...), nil
}

// announcePictureOK is whether a card's picture is one every client can
// load: https, with a host and no user name in it, or a picture uploaded
// here, at this server's own address.
func announcePictureOK(address, siteURL string) bool {
	parsed, err := url.Parse(address)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" {
		return false
	}
	if parsed.Scheme == "https" {
		return true
	}

	site, err := url.Parse(strings.TrimRight(siteURL, "/"))
	if err != nil || site.Host == "" {
		return false
	}

	return parsed.Scheme == site.Scheme && strings.EqualFold(parsed.Host, site.Host) &&
		parsed.RawQuery == "" && announceImagePathRE.MatchString(strings.TrimPrefix(parsed.Path, site.Path))
}

// announceLinkWarnings is a sentence for each kind of link, other than
// https, http and email, that the texts hold: such a link opens only where
// an app takes it, and never from Matty. One inside an https link, as in the
// link Obtainium's own site gives, is that page's to open.
func announceLinkWarnings(texts ...string) []string {
	schemes := map[string]bool{}
	for _, text := range texts {
		text = announceWebLinkRE.ReplaceAllString(text, "$1 ")
		for _, match := range announceLinkSchemeRE.FindAllStringSubmatch(text, -1) {
			scheme := strings.ToLower(match[1] + match[2])
			switch scheme {
			case "http", "https", "mailto":
			default:
				schemes[scheme] = true
			}
		}
	}

	names := make([]string, 0, len(schemes))
	for scheme := range schemes {
		names = append(names, scheme)
	}
	sort.Strings(names)

	warnings := make([]string, 0, len(names))
	for _, scheme := range names {
		warning := strings.Replace(announceAppLinkText, "%s", scheme, 1)
		if scheme == "obtainium" {
			warning += " " + announceObtainiumText
		}
		warnings = append(warnings, warning)
	}

	return warnings
}

// message is the post's own words: who is notified first, then the message.
// A test goes to the admin alone, and notifies nobody.
func (a *announcement) message(test bool) string {
	mention := ""
	if !test {
		switch a.Notify {
		case announceNotifyHere:
			mention = "@here"
		case announceNotifyChannel:
			mention = "@channel"
		}
	}

	switch {
	case mention == "":
		return a.Message
	case a.Message == "":
		return mention
	default:
		return mention + "\n" + a.Message
	}
}

// attachment is the card as Mattermost takes it, or nil for none.
func (a *announcement) attachment() *model.MessageAttachment {
	c := a.Card
	if c.empty() {
		return nil
	}

	fields := make([]*model.MessageAttachmentField, 0, len(c.Fields))
	for _, field := range c.Fields {
		fields = append(fields, &model.MessageAttachmentField{Title: field.Title, Value: field.Value, Short: model.SlackCompatibleBool(field.Short)})
	}

	fallback := ""
	for _, words := range []string{c.Title, c.Pretext, c.Text, c.AuthorName, a.Message, a.Name} {
		if words = strings.TrimSpace(words); words != "" {
			fallback = words
			break
		}
	}
	if utf8.RuneCountInString(fallback) > announceMostFallback {
		fallback = string([]rune(fallback)[:announceMostFallback])
	}

	return &model.MessageAttachment{
		Fallback:   fallback,
		Color:      c.Color,
		Pretext:    c.Pretext,
		AuthorName: c.AuthorName,
		AuthorIcon: c.AuthorIcon,
		AuthorLink: c.AuthorLink,
		Title:      c.Title,
		TitleLink:  c.TitleLink,
		Text:       c.Text,
		Fields:     fields,
		ImageURL:   c.Image,
		ThumbURL:   c.Thumb,
		Footer:     c.Footer,
		FooterIcon: c.FooterIcon,
	}
}

// buildPost is one copy, by the bot, in a channel.
func (a *announcement) buildPost(botID, channelID string, test bool) *model.Post {
	post := &model.Post{UserId: botID, ChannelId: channelID, Message: a.message(test)}
	if attachment := a.attachment(); attachment != nil {
		model.ParseMessageAttachment(post, []*model.MessageAttachment{attachment})
	}
	post.AddProp(announceProp, a.ID)

	return post
}

// ---------------------------------------------------------------- the store

func announceDocKey(id string) string     { return kvAnnounceDocPrefix + id }
func announceHistoryKey(id string) string { return kvAnnounceHistoryPrefix + id }

// announceKVChange changes one key by compare-and-set, trying again while
// somebody else wrote it in between. change gets what is stored (nil for
// nothing) and gives what to store (nil to delete), or an error to stop.
func (p *Plugin) announceKVChange(key string, change func(old []byte) ([]byte, error)) error {
	for attempt := 0; attempt < 8; attempt++ {
		old, appErr := p.API.KVGet(key)
		if appErr != nil {
			return errAnnounceStore
		}

		next, err := change(old)
		if err != nil {
			return err
		}

		var written bool
		switch {
		case next == nil && old == nil:
			return nil
		case next == nil:
			written, appErr = p.API.KVCompareAndDelete(key, old)
		default:
			written, appErr = p.API.KVCompareAndSet(key, old, next)
		}
		if appErr != nil {
			return errAnnounceStore
		}
		if written {
			return nil
		}
	}

	return errAnnounceStore
}

// announceIDs is every announcement's id, oldest first.
func (p *Plugin) announceIDs() ([]string, error) {
	raw, appErr := p.API.KVGet(kvAnnounceIndex)
	if appErr != nil {
		return nil, errAnnounceStore
	}

	var ids []string
	if len(raw) > 0 && json.Unmarshal(raw, &ids) != nil {
		return nil, errAnnounceStore
	}

	return ids, nil
}

// noAnnouncementID is whether id can be no announcement's. The store takes a
// NUL in no key, and answers as if it were down.
func noAnnouncementID(id string) bool {
	return id == "" || strings.ContainsRune(id, 0)
}

// loadAnnouncement is one, nil when there is none.
func (p *Plugin) loadAnnouncement(id string) (*announcement, error) {
	if noAnnouncementID(id) {
		return nil, nil
	}

	raw, appErr := p.API.KVGet(announceDocKey(id))
	if appErr != nil {
		return nil, errAnnounceStore
	}
	if len(raw) == 0 {
		return nil, nil
	}

	var a announcement
	if json.Unmarshal(raw, &a) != nil {
		return nil, errAnnounceStore
	}
	p.builtInPicturesHere(&a)

	return &a, nil
}

// changeAnnouncement changes a stored one, or says it is gone.
func (p *Plugin) changeAnnouncement(id string, change func(a *announcement) error) (*announcement, error) {
	if noAnnouncementID(id) {
		return nil, errors.New(announceMissingText)
	}

	var changed *announcement

	err := p.announceKVChange(announceDocKey(id), func(old []byte) ([]byte, error) {
		if len(old) == 0 {
			return nil, errors.New(announceMissingText)
		}

		var a announcement
		if json.Unmarshal(old, &a) != nil {
			return nil, errAnnounceStore
		}
		p.builtInPicturesHere(&a)
		if err := change(&a); err != nil {
			return nil, err
		}
		changed = &a

		return json.Marshal(a)
	})

	return changed, err
}

// announceHistory is an announcement's copies, newest first.
func (p *Plugin) announceHistory(id string) ([]announceCopy, error) {
	raw, appErr := p.API.KVGet(announceHistoryKey(id))
	if appErr != nil {
		return nil, errAnnounceStore
	}

	var copies []announceCopy
	if len(raw) > 0 && json.Unmarshal(raw, &copies) != nil {
		return nil, errAnnounceStore
	}

	return copies, nil
}

// changeHistory changes an announcement's history; at most the newest 50
// lines are kept.
func (p *Plugin) changeHistory(id string, change func(copies []announceCopy) []announceCopy) error {
	return p.announceKVChange(announceHistoryKey(id), func(old []byte) ([]byte, error) {
		var copies []announceCopy
		if len(old) > 0 && json.Unmarshal(old, &copies) != nil {
			copies = nil
		}

		copies = change(copies)
		if len(copies) > announceMostHistory {
			copies = copies[:announceMostHistory]
		}

		return json.Marshal(copies)
	})
}

// liveCopy is the newest copy still posted in a channel, other than skip.
func liveCopy(copies []announceCopy, channelID, skip string) (announceCopy, bool) {
	for _, c := range copies {
		if c.Channel == channelID && c.State == copyPosted && c.Post != "" && c.Post != skip {
			return c, true
		}
	}

	return announceCopy{}, false
}

// ---------------------------------------------------------------- posting

// joinAnnounceChannel puts the bot in a channel it posts an announcement in,
// so that its @here and @channel notify (see joinBot), and is whether the
// bot is a member afterwards, as Mattermost says.
func (p *Plugin) joinAnnounceChannel(channel *model.Channel, botID string) bool {
	p.joinBot(channel.TeamId, channel.Id)

	member, appErr := p.API.GetChannelMember(channel.Id, botID)

	return appErr == nil && member != nil
}

// postAnnouncement posts a copy in each of its channels and records each in
// its history. due is the time it was due (zero for Post now). A claimed
// line for each channel goes into the history first, and each is replaced
// by what happened there; one a stopped node leaves behind is recorded as
// missed later (recordStoppedCopies).
func (p *Plugin) postAnnouncement(a *announcement, due time.Time, how string, now time.Time) []announceCopy {
	botID := p.getBotUserID()

	var dueMs int64
	if !due.IsZero() {
		dueMs = due.UnixMilli()
	}

	claimed := make([]announceCopy, 0, len(a.Channels))
	for i := len(a.Channels) - 1; i >= 0; i-- {
		claimed = append(claimed, announceCopy{At: now.UnixMilli(), For: dueMs, How: how, Channel: a.Channels[i], State: copyClaimed})
	}
	if err := p.changeHistory(a.ID, func(copies []announceCopy) []announceCopy {
		return append(append([]announceCopy(nil), claimed...), copies...)
	}); err != nil {
		p.API.LogWarn("Could not record an announcement’s claimed copies", "announcement", a.ID)
	}

	posted := make([]announceCopy, 0, len(a.Channels))
	for _, channelID := range a.Channels {
		line := announceCopy{At: now.UnixMilli(), For: dueMs, How: how, Channel: channelID, State: copyFailed}

		channel, appErr := p.API.GetChannel(channelID)
		switch {
		case botID == "":
			line.Note = copyNoBotText
		case appErr != nil || channel == nil:
			line.Note = copyNoChannelText
		case channel.DeleteAt != 0:
			line.Note = copyArchivedText
		default:
			joined := p.joinAnnounceChannel(channel, botID)

			post := a.buildPost(botID, channelID, false)
			post.IsPinned = a.PinNewest

			created, appErr := p.API.CreatePost(post)
			if appErr != nil || created == nil {
				line.Note = copyRefusedText
				if appErr != nil {
					p.API.LogWarn("Could not post an announcement", "announcement", a.ID, "channel_id", channelID, "error", appErr.Error())
				}

				break
			}

			line.State, line.Post = copyPosted, created.Id
			line.Pinned = a.PinNewest && p.pinCopy(created, true)
			switch {
			case joined:
			case a.Notify != "":
				line.Note = copyNotJoinedNotifyText
			default:
				line.Note = copyNotJoinedText
			}
		}

		p.recordCopy(a, line, botID)
		posted = append(posted, line)
	}
	p.announceToNtfy(a, posted)

	return posted
}

// announceToNtfy sends an announcement that has just been posted to ntfy as
// well, once however many channels it went to, if it is marked for that. A
// tap opens the first copy.
func (p *Plugin) announceToNtfy(a *announcement, posted []announceCopy) {
	if a.Ntfy == nil || !*a.Ntfy {
		return
	}
	i := slices.IndexFunc(posted, func(line announceCopy) bool { return line.State == copyPosted })
	if i < 0 {
		return
	}

	parts := []string{a.Message, a.Card.Pretext, a.Card.Text}
	for _, field := range a.Card.Fields {
		if field.Title != "" {
			field.Value = strings.TrimSpace("**" + field.Title + "**\n" + field.Value)
		}
		parts = append(parts, field.Value)
	}
	parts = append(parts, a.Card.Footer)
	parts = slices.DeleteFunc(parts, func(part string) bool { return strings.TrimSpace(part) == "" })
	if len(parts) == 0 && a.Card.Title == "" {
		parts = append(parts, a.Card.AuthorName)
	}

	site := strings.TrimRight(strings.TrimSpace(p.siteURL()), "/")
	notice := ntfyNotice{Kind: ntfyKindAnnouncement, Title: a.Card.Title, Message: strings.Join(parts, "\n\n"), Attach: a.Card.Image}
	if site != "" {
		notice.Click = site + "/" + p.teamInLinks(posted[i].Channel) + "/pl/" + posted[i].Post
	}
	if a.RemovePrevious {
		notice.Replaces = p.ntfyName(a.ID)
	}
	p.ntfySend(notice)
}

// teamInLinks is what a link to a message in the channel has before "/pl/": the
// team's name, or _redirect where there is none, which leads to the team the
// person looked at last.
func (p *Plugin) teamInLinks(channelID string) string {
	if channel, appErr := p.API.GetChannel(channelID); appErr == nil && channel != nil && channel.TeamId != "" {
		if team, appErr := p.API.GetTeam(channel.TeamId); appErr == nil && team != nil && team.Name != "" {
			return team.Name
		}
	}

	return "_redirect"
}

// recordCopy fills in the copy's claimed line in the history, or puts the
// copy first when it has none, then deals with the one it follows in the
// same channel: removed (only while nobody but the bot has replied to it)
// or, with pin the newest, unpinned.
func (p *Plugin) recordCopy(a *announcement, line announceCopy, botID string) {
	copies, err := p.announceHistory(a.ID)
	if err != nil {
		p.API.LogWarn("Could not read an announcement’s history", "announcement", a.ID)
	}

	before, hadBefore := announceCopy{}, false
	if line.State == copyPosted {
		before, hadBefore = liveCopy(copies, line.Channel, line.Post)
	}

	follow := announceCopy{}
	switch {
	case !hadBefore:
	case a.RemovePrevious:
		follow = p.removeCopy(before, botID)
	case before.Pinned && a.PinNewest:
		follow = before
		if p.pinCopyByID(before.Post, false) {
			follow.Pinned = false
		}
	}

	if err := p.changeHistory(a.ID, func(copies []announceCopy) []announceCopy {
		if follow.Post != "" {
			for i := range copies {
				if copies[i].Post == follow.Post {
					copies[i].State, copies[i].Note, copies[i].Pinned = follow.State, follow.Note, follow.Pinned
				}
			}
		}

		for i := range copies {
			if claimedFor(copies[i], line) {
				copies[i] = line
				return copies
			}
		}

		return append([]announceCopy{line}, copies...)
	}); err != nil {
		p.API.LogWarn("Could not record an announcement’s copy", "announcement", a.ID)
	}
}

// claimedFor is whether c is the claimed line that line fills in: the same
// channel and time, still claimed, or already recorded as stopped.
func claimedFor(c, line announceCopy) bool {
	return c.At == line.At && c.For == line.For && c.Channel == line.Channel &&
		(c.State == copyClaimed || (c.State == copyMissed && c.Note == copyStoppedText))
}

// removeCopy removes a previous copy, unless anybody but the bot has
// replied to it: deleting a post deletes its whole thread, and members'
// replies are theirs. It is the copy as it is afterwards.
func (p *Plugin) removeCopy(c announceCopy, botID string) announceCopy {
	thread, appErr := p.API.GetPostThread(c.Post)
	if appErr != nil || thread == nil {
		if appErr != nil && appErr.StatusCode == 404 {
			c.State, c.Note, c.Pinned = copyRemoved, copyGoneText, false
			return c
		}
		c.Note = announceKeptUnreadText

		return c
	}

	for id, post := range thread.Posts {
		if id != c.Post && post != nil && post.DeleteAt == 0 && post.UserId != botID {
			c.Note = announceKeptRepliesText
			if c.Pinned && p.pinCopyByID(c.Post, false) {
				c.Pinned = false
			}

			return c
		}
	}

	if appErr := p.API.DeletePost(c.Post); appErr != nil {
		p.API.LogWarn("Could not remove an announcement’s previous copy", "post_id", c.Post, "error", appErr.Error())
		c.Note = announceKeptRefusedText

		return c
	}

	c.State, c.Note, c.Pinned = copyRemoved, "", false

	return c
}

// pinCopy pins or unpins a copy, and is whether it is pinned as asked.
func (p *Plugin) pinCopy(post *model.Post, pinned bool) bool {
	if post.IsPinned == pinned {
		return true
	}

	changed := post.Clone()
	changed.IsPinned = pinned

	updated, appErr := p.API.UpdatePost(changed)
	if appErr != nil || updated == nil {
		return false
	}

	return updated.IsPinned == pinned
}

func (p *Plugin) pinCopyByID(postID string, pinned bool) bool {
	post, appErr := p.API.GetPost(postID)
	if appErr != nil || post == nil {
		return false
	}

	return p.pinCopy(post, pinned)
}

// editLastCopies puts the announcement as it is now into the newest copy
// still posted in each channel, and is how many were edited.
func (p *Plugin) editLastCopies(a *announcement, now time.Time) int {
	copies, err := p.announceHistory(a.ID)
	if err != nil {
		return 0
	}

	botID := p.getBotUserID()
	edited := map[string]bool{}
	seen := map[string]bool{}
	for _, c := range copies {
		if seen[c.Channel] || c.State != copyPosted || c.Post == "" {
			continue
		}
		seen[c.Channel] = true

		post, appErr := p.API.GetPost(c.Post)
		if appErr != nil || post == nil || post.DeleteAt != 0 || post.UserId != botID {
			continue
		}

		fresh := a.buildPost(botID, post.ChannelId, false)
		changed := post.Clone()
		changed.Message = fresh.Message
		changed.Type = fresh.Type
		changed.SetProps(fresh.GetProps())

		if _, appErr := p.API.UpdatePost(changed); appErr != nil {
			p.API.LogWarn("Could not edit an announcement’s copy", "post_id", c.Post, "error", appErr.Error())
			continue
		}
		edited[c.Post] = true
	}

	if len(edited) > 0 {
		_ = p.changeHistory(a.ID, func(copies []announceCopy) []announceCopy {
			for i := range copies {
				if edited[copies[i].Post] {
					copies[i].Edited = now.UnixMilli()
				}
			}

			return copies
		})
	}

	return len(edited)
}
