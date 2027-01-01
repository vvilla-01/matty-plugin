package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/mattermost/mattermost/server/public/model"
)

// The chat of a stream (contract/README.md, "Chatting with a stream"): while
// somebody streams, the people watching can write beside the picture, and
// when the stream ends all of it is removed, from Mattermost's database too
// (stream_chat_end.go).
//
// The messages are Mattermost's own: posts in a private channel made for that
// one stream, under a random name. Nobody is ever a member of that channel,
// the streamer and the plugin's bot included, and that is what hides it. No app of
// Mattermost's lists a channel, finds its messages or is told of a new one
// for somebody who is not in it, and there is no setting that would hide a
// channel from its members. So everything a client knows of the chat it has
// from here, and everything anybody writes goes through here.
//
//	GET    /api/v1/stream-chat?handle=   the chat as it is now
//	POST   /api/v1/stream-chat           write
//	PUT    /api/v1/stream-chat           change a message of your own
//	DELETE /api/v1/stream-chat?handle=&id=
//	POST   /api/v1/stream-chat/reaction  add one, or take one back
//	PUT    /api/v1/me/stream-chat        the streamer's own switch
//
// The channel is made with the first message, so a stream nobody writes at
// leaves nothing anywhere.

const (
	kvStreamChats = "stream_chats"

	// The document's format.
	chatFormat = 1

	// How long the document as last read is believed. A change on this node
	// forgets it at once; this is for the other nodes of a cluster.
	chatReadTTL = 10 * time.Second

	// wsEventStreamChat reaches a client as custom_ceo.villa.matty_stream_chat,
	// and only the clients of the people looking at that chat: one message as
	// it is now, or the id of one that is gone.
	wsEventStreamChat = "stream_chat"

	// chatPostType is the type of a chat's posts: one of the plugin's own, so
	// that nothing else takes one for an ordinary message. Mattermost tells
	// nobody that they were mentioned in it, levels give nothing for it, and the
	// voice bridge passes it by.
	chatPostType = model.PostCustomTypePrefix + "matty_stream_chat"

	// What a chat's channel is named and called. Only a system admin can come
	// upon it, in the System Console's list of channels.
	chatNamePrefix  = "stream-chat-"
	chatDisplayName = "Stream chat (temporary)"
	chatPurpose     = "Made by Matty for one stream. It is removed, with everything in it, when the stream ends."

	// The latest messages a reader is given.
	chatPage = 200

	// The longest message, in characters.
	maxChatMessage = 4000

	// The longest id a client may give a message it is sending.
	maxChatPending = 64

	// How many chats there can be at once: as many as there are streams to show.
	maxChatRooms = maxStreams

	// The most people the switch is remembered for.
	maxChatOff = 1000

	// chatLookingFor is how long somebody who asked for the chat is taken to
	// be looking at it. A client asks again every half minute.
	chatLookingFor = 90 * time.Second

	// The most reactions' posts remembered, so that a reader does not cost a
	// read of the database for each message that has any.
	maxChatReactions = 2000

	chatCodeOff         = "chat_off"
	chatCodeNotWatching = "not_watching"
	chatCodeGone        = "gone"
	chatCodeNotYours    = "not_yours"

	chatNotLiveText     = "That stream is not live right now."
	chatOffText         = "The chat of this stream is off."
	chatNotWatchingText = "You can chat while you watch the stream."
	chatEmptyText       = "Write something first."
	chatLongText        = "That message is too long. 4,000 characters is the most."
	chatUnreadableText  = "Your message did not get through. Try again."
	chatTooManyText     = "You are writing too fast. Wait a moment, then try again."
	chatReadsText       = "Too many requests. Wait a moment, then try again."
	chatSendText        = "Your message could not be sent just now. Try again in a moment."
	chatReadText        = "The chat could not be read just now. Try again in a moment."
	chatChangeText      = "That could not be changed just now. Try again in a moment."
	chatGoneText        = "That message is no longer there."
	chatNotYoursText    = "You can only change your own messages."
	chatReactionText    = "That reaction could not be added."
	chatSwitchText      = "That could not be saved just now. Try again in a moment."
)

// chatEmojiRule is what the name of an emoji can be; whether there is one is
// Mattermost's to say.
var chatEmojiRule = regexp.MustCompile(`^[a-zA-Z0-9_+-]{1,64}$`)

var (
	errChatOver  = errors.New("the chat ended meanwhile")
	errChatsFull = errors.New("no room for another chat")
	errNoTeam    = errors.New("there is no team to make the chat's channel in")
)

// chatRoom is the chat of one stream, as the plugin wrote it down when it made
// it. What is removed when the stream ends is what stands here and nothing
// else.
type chatRoom struct {
	Handle string `json:"handle"`

	// Word is what clients know the chat by, random, so that one that comes
	// after another on the same stream is told from it.
	Word string `json:"word"`

	// The channel. It is written down by its name before it is made, and by
	// its id after, so that one made just before the plugin was stopped is
	// still found.
	ChannelID string `json:"channelId,omitempty"`
	Name      string `json:"name"`
	TeamID    string `json:"teamId"`
	CreatorID string `json:"creatorId"`

	// When it was made, and when its stream ended, in milliseconds.
	At      int64 `json:"at"`
	EndedAt int64 `json:"endedAt,omitempty"`
}

// chatDoc is the KV document.
type chatDoc struct {
	Version int `json:"v"`

	// The chats of the streams on the air, by handle.
	Rooms map[string]chatRoom `json:"rooms,omitempty"`

	// The chats whose stream has ended and which are still to be removed.
	Ended []chatRoom `json:"ended,omitempty"`

	// The streamers who switched the chat of their streams off, and when.
	Off map[string]int64 `json:"off,omitempty"`
}

// streamChatWord is, on /me, whether the chat shows with the caller's own
// streams, which they can switch.
type streamChatWord struct {
	On bool `json:"on"`
}

// chatReaction and chatPost are a message as a client gets it: in the shape of
// Mattermost's own posts, which is what clients already read, with the name of
// who wrote it beside it.
type chatReaction struct {
	UserID    string `json:"user_id"`
	EmojiName string `json:"emoji_name"`
	CreateAt  int64  `json:"create_at"`
}

type chatPostMetadata struct {
	Reactions []chatReaction `json:"reactions,omitempty"`
}

type chatPost struct {
	ID       string `json:"id"`
	CreateAt int64  `json:"create_at"`
	UpdateAt int64  `json:"update_at"`
	EditAt   int64  `json:"edit_at"`
	UserID   string `json:"user_id"`
	Username string `json:"username"`
	Who      string `json:"who"`
	Message  string `json:"message"`

	// The message as it was written, when Message has the addresses of its
	// pictures changed to go through Mattermost's image proxy.
	MessageSource string `json:"message_source,omitempty"`

	// The id the writer's client gave it, for that client to know it by.
	PendingID string `json:"pending_post_id,omitempty"`

	Metadata chatPostMetadata `json:"metadata"`
}

// chatResponse is GET /api/v1/stream-chat.
type chatResponse struct {
	Handle string `json:"handle"`

	// Room is the chat's word, "" while nobody has written anything.
	Room string `json:"room"`

	// Moderate is whether the caller may delete anybody's message: the stream
	// is theirs, or they are a system admin.
	Moderate bool `json:"moderate"`

	// Posts are the latest messages, oldest first.
	Posts []chatPost `json:"posts"`
}

type chatSendRequest struct {
	Handle    string `json:"handle"`
	Message   string `json:"message"`
	PendingID string `json:"pending_post_id"`
}

type chatEditRequest struct {
	Handle  string `json:"handle"`
	ID      string `json:"id"`
	Message string `json:"message"`
}

type chatReactionRequest struct {
	Handle    string `json:"handle"`
	ID        string `json:"id"`
	EmojiName string `json:"emoji_name"`
	On        bool   `json:"on"`
}

// chatReactions are a post's, as they were when it was last changed.
type chatReactions struct {
	updateAt  int64
	reactions []chatReaction
}

// streamChats is this node's memory of the chats.
type streamChats struct {
	lock sync.Mutex

	// The document as last read, and when; gen moves with every forget, so
	// a read which began before a change on this node is not kept after it.
	doc  *chatDoc
	read time.Time
	gen  uint64

	// The streamers who switched it off, as last read: kept while the document
	// is being read again, so that no chat shows for a moment in between.
	off map[string]int64

	// Who is looking at which stream's chat, by handle and user id, and when
	// they last asked for it.
	looking map[string]map[string]time.Time

	// By post id.
	reactions map[string]chatReactions

	// The streams that were on the air already when this node started. Who
	// watches those is not known here: who opened a stream is in memory only.
	before map[string]bool
	polled bool

	// Streams with a chat that the last polls did not find, by handle, and
	// when the last tick was (stream_chat_end.go).
	away   map[string]chatAway
	ticked time.Time

	// One chat is made at a time.
	making sync.Mutex

	sends    *rateLimiter
	marks    *rateLimiter
	reads    *rateLimiter
	switches *rateLimiter
	now      func() time.Time

	removal chatRemoval
}

func (p *Plugin) chats() *streamChats {
	p.chatsOnce.Do(func() {
		p.chatsState = &streamChats{
			looking:   map[string]map[string]time.Time{},
			reactions: map[string]chatReactions{},
			before:    map[string]bool{},
			away:      map[string]chatAway{},

			// Ten lines at once, then one a second.
			sends: newRateLimiter(10, 10*time.Second),
			// Edits, deletions and reactions, together.
			marks: newRateLimiter(30, 30*time.Second),
			// A client asks twice a minute, and once for every stream opened.
			reads:    newRateLimiter(60, time.Minute),
			switches: newRateLimiter(20, time.Minute),
			now:      time.Now,
		}
	})

	return p.chatsState
}

// ---- The document ----

func decodeChats(raw []byte) (*chatDoc, error) {
	doc := &chatDoc{Version: chatFormat}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, doc); err != nil || doc.Version > chatFormat {
			return nil, errors.New("the stream chats could not be read")
		}
	}
	if doc.Rooms == nil {
		doc.Rooms = map[string]chatRoom{}
	}
	if doc.Off == nil {
		doc.Off = map[string]int64{}
	}

	return doc, nil
}

func (s *streamChats) forget() {
	s.lock.Lock()
	defer s.lock.Unlock()

	s.doc, s.read = nil, time.Time{}
	s.gen++
}

// chatDocument is the document: as last read, while that is less than oldest
// ago, or read again. It is only ever read, never changed in place.
func (p *Plugin) chatDocument(oldest time.Duration) (*chatDoc, error) {
	s := p.chats()

	s.lock.Lock()
	doc, read, gen := s.doc, s.read, s.gen
	s.lock.Unlock()

	now := s.now()
	if doc != nil && !now.Before(read) && now.Sub(read) < oldest {
		return doc, nil
	}

	raw, appErr := p.API.KVGet(kvStreamChats)
	if appErr != nil {
		p.API.LogWarn("Could not read the stream chats", "error", appErr.Error())

		return nil, errStore
	}

	fresh, err := decodeChats(raw)
	if err != nil {
		p.setAside(kvStreamChats, raw, "The stream chats could not be read and have been set aside")
		fresh, _ = decodeChats(nil)
	}

	s.lock.Lock()
	if s.gen == gen {
		s.doc, s.read, s.off = fresh, now, fresh.Off
	}
	s.lock.Unlock()

	return fresh, nil
}

// changeChats writes the document, changed. change answers whether there is
// anything to write, and may be asked more than once.
func (p *Plugin) changeChats(change func(doc *chatDoc) (bool, error)) error {
	written := false
	err := p.casUpdate(kvStreamChats, func(raw []byte) ([]byte, error) {
		written = false

		doc, err := decodeChats(raw)
		if err != nil {
			// The next read sets it aside.
			return nil, errStore
		}
		changed, err := change(doc)
		if err != nil || !changed {
			return nil, err
		}
		doc.Version = chatFormat
		written = true

		return json.Marshal(doc)
	})
	if written || err != nil {
		p.chats().forget()
	}

	return err
}

// ---- Which streams have one ----

// chatShows is whether a stream has a chat: the plugin's setting, then its
// streamer's own. Twitch's streams have Twitch's chat.
func (p *Plugin) chatShows(stream *apiStream, cfg *configuration) bool {
	if !cfg.EnableStreamChat || stream.Source != "" {
		return false
	}

	s := p.chats()
	s.lock.Lock()
	defer s.lock.Unlock()
	_, off := s.off[stream.UserID]

	return !off
}

// addStreamChats says on each stream's card whether it has a chat. From this
// node's memory of the document, which every poll reads again.
func (p *Plugin) addStreamChats(current *snapshot, cfg *configuration) {
	if len(current.Streams) == 0 {
		return
	}

	// A copy of the list: the snapshot may be a copy of one that is being read.
	streams := make([]apiStream, len(current.Streams))
	copy(streams, current.Streams)
	for i := range streams {
		streams[i].Chat = p.chatShows(&streams[i], cfg)
	}
	current.Streams = streams
}

// streamChatWordFor is what /me says to somebody who has a stream.
func (p *Plugin) streamChatWordFor(userID string, cfg *configuration) *streamChatWord {
	if !cfg.EnableStreamChat {
		return nil
	}
	doc, err := p.chatDocument(chatReadTTL)
	if err != nil {
		// No switch is better than one that may be in the wrong place.
		return nil
	}
	_, off := doc.Off[userID]

	return &streamChatWord{On: !off}
}

// chatStream is the stream on the air with this handle, if it has a chat, or a
// refusal already written.
func (p *Plugin) chatStream(w http.ResponseWriter, handle string) (*apiStream, bool) {
	if handle != "" {
		for _, stream := range p.getSnapshot().Streams {
			if stream.Handle != handle || stream.Source != "" {
				continue
			}
			if !p.chatShows(&stream, p.getConfiguration()) {
				writeCodedError(w, http.StatusConflict, chatOffText, chatCodeOff)
				return nil, false
			}

			return &stream, true
		}
	}
	writeCodedError(w, http.StatusNotFound, chatNotLiveText, whepCodeNotLive)

	return nil, false
}

// mayChat is whether somebody may write: it is their stream, or they are
// watching it. Who is watching is known where the stream was opened, in memory:
// for a stream that was on the air before this node started, and on a server of
// several nodes, whoever may watch may write.
func (p *Plugin) mayChat(userID string, stream *apiStream, now time.Time) bool {
	if stream.UserID == userID || p.clips().viewers.watching(userID, stream.Handle, now) {
		return true
	}

	s := p.chats()
	s.lock.Lock()
	before := !s.polled || s.before[stream.Handle]
	s.lock.Unlock()
	if before {
		return true
	}

	cluster := p.API.GetConfig()

	return cluster != nil && cluster.ClusterSettings.Enable != nil && *cluster.ClusterSettings.Enable
}

// ---- The channel ----

// chatRoomOf is the chat of a stream, made if it has none yet.
func (p *Plugin) chatRoomOf(stream *apiStream) (chatRoom, error) {
	s := p.chats()
	s.making.Lock()
	defer s.making.Unlock()

	doc, err := p.chatDocument(chatReadTTL)
	if err != nil {
		return chatRoom{}, err
	}
	if room, found := doc.Rooms[stream.Handle]; found && room.ChannelID != "" {
		return room, nil
	}

	botID, teamID := p.getBotUserID(), ""
	if botID == "" {
		return chatRoom{}, errors.New("the plugin has no bot")
	}
	if teamID, err = p.chatTeam(); err != nil {
		return chatRoom{}, err
	}

	// Written down first, and only then made.
	var room chatRoom
	err = p.changeChats(func(doc *chatDoc) (bool, error) {
		if kept, found := doc.Rooms[stream.Handle]; found {
			room = kept
			return false, nil
		}
		if len(doc.Rooms) >= maxChatRooms {
			return false, errChatsFull
		}
		room = chatRoom{
			Handle:    stream.Handle,
			Word:      newID(),
			Name:      chatNamePrefix + model.NewId(),
			TeamID:    teamID,
			CreatorID: botID,
			At:        s.now().UnixMilli(),
		}
		doc.Rooms[stream.Handle] = room

		return true, nil
	})
	if err != nil || room.ChannelID != "" {
		return room, err
	}

	// One that was written down and not made, or made and its id not written
	// down, is carried on with.
	channel, appErr := p.API.GetChannelByName(room.TeamID, room.Name, true)
	if appErr != nil || channel == nil {
		channel, appErr = p.API.CreateChannel(&model.Channel{
			TeamId:      room.TeamID,
			Type:        model.ChannelTypePrivate,
			Name:        room.Name,
			DisplayName: chatDisplayName,
			Purpose:     chatPurpose,
			CreatorId:   room.CreatorID,
		})
	}
	if appErr != nil || channel == nil {
		// Its name goes to the ones to be removed, where it is looked for once
		// more: another is made next time, and none is left behind.
		if err := p.endChat(room); err != nil {
			p.API.LogWarn("Could not put away a stream's chat that was not made", "error", err.Error())
		}
		if appErr != nil {
			return chatRoom{}, appErr
		}

		return chatRoom{}, errors.New("Mattermost made no channel")
	}

	// Mattermost may have given it another name (anonymous URLs).
	room.ChannelID, room.Name = channel.Id, channel.Name
	err = p.changeChats(func(doc *chatDoc) (bool, error) {
		if kept, found := doc.Rooms[stream.Handle]; found && kept.Word == room.Word {
			doc.Rooms[stream.Handle] = room
			return true, nil
		}
		for i := range doc.Ended {
			if doc.Ended[i].Word == room.Word {
				doc.Ended[i].ChannelID, doc.Ended[i].Name = room.ChannelID, room.Name
				return true, nil
			}
		}

		return false, errChatOver
	})

	return room, err
}

// chatTeam is the team a chat's channel is made in. A channel has to be in one,
// and as nobody is a member, which one shows nowhere: the oldest.
func (p *Plugin) chatTeam() (string, error) {
	teams, appErr := p.API.GetTeams()
	if appErr != nil {
		return "", appErr
	}
	var oldest *model.Team
	for _, team := range teams {
		if team != nil && team.DeleteAt == 0 && (oldest == nil || team.CreateAt < oldest.CreateAt) {
			oldest = team
		}
	}
	if oldest == nil {
		return "", errNoTeam
	}

	return oldest.Id, nil
}

// ---- Messages ----

// chatPeople are the names of who wrote, looked up once for each answer.
type chatPeople map[string]*model.User

func (p *Plugin) chatPost(post *model.Post, people chatPeople) chatPost {
	user, known := people[post.UserId]
	if !known {
		user, _ = p.API.GetUser(post.UserId)
		people[post.UserId] = user
	}

	shown := chatPost{
		ID:       post.Id,
		CreateAt: post.CreateAt,
		UpdateAt: post.UpdateAt,
		EditAt:   post.EditAt,
		UserID:   post.UserId,
		Message:  post.Message,
	}
	if user != nil {
		shown.Username, shown.Who = user.Username, displayNameOf(user)
	}
	if proxied := p.proxiedPictures(post); proxied != post.Message {
		shown.Message, shown.MessageSource = proxied, post.Message
	}
	if post.HasReactions {
		shown.Metadata.Reactions = p.chatReactionsOf(post)
	}

	return shown
}

// proxiedPictures is a message with its pictures going through Mattermost's own
// image proxy while that is on, as Mattermost hands a message to its clients.
func (p *Plugin) proxiedPictures(post *model.Post) string {
	if !strings.Contains(post.Message, "![") {
		return post.Message
	}
	cfg := p.API.GetConfig()
	if cfg == nil || cfg.ImageProxySettings.Enable == nil || !*cfg.ImageProxySettings.Enable || cfg.ServiceSettings.SiteURL == nil {
		return post.Message
	}
	site := strings.TrimRight(*cfg.ServiceSettings.SiteURL, "/")

	return model.RewriteImageURLs(post.Message, func(address string) string {
		return proxiedPicture(site, address)
	})
}

// proxiedPicture is a picture's address on Mattermost's image proxy, by the
// rules of Mattermost's own (imageproxy.go, GetProxiedImageURL).
func proxiedPicture(site, address string) string {
	home, err := url.Parse(site)
	if err != nil || address == "" || strings.HasPrefix(strings.ToLower(address), "data:image/") {
		return address
	}
	picture, err := url.Parse(address)
	if err != nil || picture.Opaque != "" {
		return site
	}
	if picture.Host == home.Host {
		return picture.String()
	}
	if picture.Scheme == "" {
		picture.Scheme = home.Scheme
	}
	if picture.Host == "" {
		picture.Host = home.Host
		return picture.String()
	}

	return site + "/api/v4/image?url=" + url.QueryEscape(picture.String())
}

// chatReactionsOf are the reactions to a post that has any. They change its
// UpdateAt, so they are read once for each.
func (p *Plugin) chatReactionsOf(post *model.Post) []chatReaction {
	s := p.chats()
	s.lock.Lock()
	kept, found := s.reactions[post.Id]
	s.lock.Unlock()
	if found && kept.updateAt == post.UpdateAt {
		return kept.reactions
	}

	given, appErr := p.API.GetReactions(post.Id)
	if appErr != nil {
		p.API.LogWarn("Could not read the reactions to a message in a stream's chat", "error", appErr.Error())

		return kept.reactions
	}
	reactions := make([]chatReaction, 0, len(given))
	for _, one := range given {
		if one != nil && one.DeleteAt == 0 {
			reactions = append(reactions, chatReaction{UserID: one.UserId, EmojiName: one.EmojiName, CreateAt: one.CreateAt})
		}
	}
	slices.SortStableFunc(reactions, func(a, b chatReaction) int { return int(a.CreateAt - b.CreateAt) })

	s.lock.Lock()
	if len(s.reactions) >= maxChatReactions {
		clear(s.reactions)
	}
	s.reactions[post.Id] = chatReactions{updateAt: post.UpdateAt, reactions: reactions}
	s.lock.Unlock()

	return reactions
}

// look notes that somebody is looking at a stream's chat.
func (s *streamChats) look(handle, userID string, now time.Time) {
	s.lock.Lock()
	defer s.lock.Unlock()

	people := s.looking[handle]
	if people == nil {
		people = map[string]time.Time{}
		s.looking[handle] = people
	}
	people[userID] = now
}

// lookers are the people looking at a stream's chat.
func (s *streamChats) lookers(handle string, now time.Time) []string {
	s.lock.Lock()
	defer s.lock.Unlock()

	people := make([]string, 0, len(s.looking[handle]))
	for userID, at := range s.looking[handle] {
		if now.Sub(at) >= chatLookingFor {
			delete(s.looking[handle], userID)
			continue
		}
		people = append(people, userID)
	}
	slices.Sort(people)

	return people
}

// tellChat sends what changed to everybody who is looking at the chat and may
// still watch. Plain values, because the event crosses the plugin RPC by gob.
func (p *Plugin) tellChat(room chatRoom, what map[string]any) {
	s := p.chats()
	what["handle"], what["room"] = room.Handle, room.Word

	for _, userID := range s.lookers(room.Handle, s.now()) {
		if level, _, err := p.accessSeenOf(userID); err != nil || level == accessLocked {
			continue
		}
		p.API.PublishWebSocketEvent(wsEventStreamChat, what, &model.WebsocketBroadcast{UserId: userID})
	}
}

// tellChatPost sends a message as it is now.
func (p *Plugin) tellChatPost(room chatRoom, shown chatPost) {
	payload, err := json.Marshal(shown)
	if err != nil {
		return
	}
	p.tellChat(room, map[string]any{"post": string(payload)})
}

// ---- The routes ----

func (p *Plugin) handleStreamChat(w http.ResponseWriter, r *http.Request, userID string) {
	w.Header().Set("Cache-Control", "no-store")

	switch r.Method {
	case http.MethodGet:
		p.handleChatRead(w, r, userID)
	case http.MethodPost:
		p.handleChatSend(w, r, userID)
	case http.MethodPut:
		p.handleChatEdit(w, r, userID)
	case http.MethodDelete:
		p.handleChatDelete(w, r, userID)
	default:
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed.")
	}
}

func (p *Plugin) handleChatRead(w http.ResponseWriter, r *http.Request, userID string) {
	s := p.chats()
	now := s.now()
	if !s.reads.allowAt(userID, now) {
		writeTooMany(w, chatReadsText, s.reads, userID, now)
		return
	}
	stream, ok := p.chatStream(w, r.URL.Query().Get("handle"))
	if !ok {
		return
	}
	s.look(stream.Handle, userID, now)

	answer := chatResponse{
		Handle:   stream.Handle,
		Moderate: stream.UserID == userID || p.isSystemAdmin(userID),
		Posts:    []chatPost{},
	}
	doc, err := p.chatDocument(chatReadTTL)
	if err != nil {
		writeCodedError(w, http.StatusServiceUnavailable, chatReadText, accessCodeStore)
		return
	}
	if room, found := doc.Rooms[stream.Handle]; found && room.ChannelID != "" {
		list, appErr := p.API.GetPostsForChannel(room.ChannelID, 0, chatPage)
		if appErr != nil || list == nil {
			if appErr != nil {
				p.API.LogWarn("Could not read a stream's chat", "error", appErr.Error())
			}
			s.forget()
			writeCodedError(w, http.StatusServiceUnavailable, chatReadText, accessCodeStore)
			return
		}
		answer.Room = room.Word
		people := chatPeople{}
		for _, id := range slices.Backward(list.Order) {
			if post := list.Posts[id]; post != nil && post.DeleteAt == 0 && post.Type == chatPostType {
				answer.Posts = append(answer.Posts, p.chatPost(post, people))
			}
		}
	}

	body, err := json.Marshal(answer)
	if err != nil {
		writeCodedError(w, http.StatusInternalServerError, chatReadText, codeFailed)
		return
	}
	sum := sha256.Sum256(body)
	tag := `"` + hex.EncodeToString(sum[:12]) + `"`
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("ETag", tag)
	if r.Header.Get("If-None-Match") == tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// chatWords is what somebody wrote, ready to be posted, or the refusal.
func (p *Plugin) chatWords(userID, message string) (string, string) {
	message = strings.TrimSpace(strings.ToValidUTF8(message, ""))
	switch {
	case message == "":
		return "", chatEmptyText
	case utf8.RuneCountInString(message) > maxChatMessage:
		return "", chatLongText
	}
	// The same guard as for any message: a bearer token pasted into the wrong
	// box goes to nobody (tokenguard.go).
	return message, p.tokenPostRefusal(&model.Post{UserId: userID, Message: message})
}

func (p *Plugin) handleChatSend(w http.ResponseWriter, r *http.Request, userID string) {
	s := p.chats()
	now := s.now()
	if !s.sends.allowAt(userID, now) {
		writeTooMany(w, chatTooManyText, s.sends, userID, now)
		return
	}

	var request chatSendRequest
	if !decodeChatBody(w, r, &request) || len(request.PendingID) > maxChatPending {
		writeCodedError(w, http.StatusBadRequest, chatUnreadableText, codeBadRequest)
		return
	}
	stream, ok := p.chatStream(w, request.Handle)
	if !ok {
		return
	}
	if !p.mayChat(userID, stream, now) {
		writeCodedError(w, http.StatusForbidden, chatNotWatchingText, chatCodeNotWatching)
		return
	}
	message, refusal := p.chatWords(userID, request.Message)
	if refusal != "" {
		writeCodedError(w, http.StatusBadRequest, refusal, codeBadRequest)
		return
	}
	s.look(stream.Handle, userID, now)

	room, post, err := p.sendToChat(stream, userID, message)
	if err != nil {
		p.API.LogWarn("Could not post to a stream's chat", "error", err.Error())
		writeCodedError(w, http.StatusServiceUnavailable, chatSendText, accessCodeStore)
		return
	}

	shown := p.chatPost(post, chatPeople{})
	shown.PendingID = request.PendingID
	p.tellChatPost(room, shown)
	writeJSON(w, http.StatusCreated, shown)
}

// sendToChat posts a message, as the person who wrote it. Once more in a new
// chat when the one there was ended in between.
func (p *Plugin) sendToChat(stream *apiStream, userID, message string) (chatRoom, *model.Post, error) {
	for again := false; ; again = true {
		room, err := p.chatRoomOf(stream)
		if err == nil {
			post := &model.Post{UserId: userID, ChannelId: room.ChannelID, Type: chatPostType, Message: message}
			// Nobody is told that they are mentioned, and the writer is not
			// told that somebody they mention is not in the channel.
			post.AddProp(model.PostPropsSilentNotification, true)
			made, appErr := p.API.CreatePost(post)
			if appErr == nil && made != nil {
				return room, made, nil
			}
			if err = errors.New("Mattermost made no post"); appErr != nil {
				err = appErr
			}
		}
		if again || errors.Is(err, errStore) || errors.Is(err, errChatsFull) || errors.Is(err, errNoTeam) {
			return chatRoom{}, nil, err
		}
		p.chats().forget()
	}
}

// chatMessage is a message of a stream's chat, by its id, or a refusal already
// written. Only ever one of the chat that goes with that stream now.
func (p *Plugin) chatMessage(w http.ResponseWriter, stream *apiStream, id string) (chatRoom, *model.Post, bool) {
	doc, err := p.chatDocument(chatReadTTL)
	if err != nil {
		writeCodedError(w, http.StatusServiceUnavailable, chatChangeText, accessCodeStore)
		return chatRoom{}, nil, false
	}
	room, found := doc.Rooms[stream.Handle]
	if found && room.ChannelID != "" && model.IsValidId(id) {
		post, appErr := p.API.GetPost(id)
		if appErr == nil && post != nil && post.ChannelId == room.ChannelID && post.Type == chatPostType && post.DeleteAt == 0 {
			return room, post, true
		}
		if appErr != nil && appErr.StatusCode != http.StatusNotFound {
			writeCodedError(w, http.StatusServiceUnavailable, chatChangeText, accessCodeStore)
			return chatRoom{}, nil, false
		}
	}
	writeCodedError(w, http.StatusNotFound, chatGoneText, chatCodeGone)

	return chatRoom{}, nil, false
}

func (p *Plugin) handleChatEdit(w http.ResponseWriter, r *http.Request, userID string) {
	s := p.chats()
	now := s.now()
	if !s.marks.allowAt(userID, now) {
		writeTooMany(w, chatTooManyText, s.marks, userID, now)
		return
	}

	var request chatEditRequest
	if !decodeChatBody(w, r, &request) {
		writeCodedError(w, http.StatusBadRequest, chatUnreadableText, codeBadRequest)
		return
	}
	stream, ok := p.chatStream(w, request.Handle)
	if !ok {
		return
	}
	message, refusal := p.chatWords(userID, request.Message)
	if refusal != "" {
		writeCodedError(w, http.StatusBadRequest, refusal, codeBadRequest)
		return
	}
	room, post, ok := p.chatMessage(w, stream, request.ID)
	if !ok {
		return
	}
	if post.UserId != userID {
		writeCodedError(w, http.StatusForbidden, chatNotYoursText, chatCodeNotYours)
		return
	}

	if post.Message != message {
		post.Message = message
		changed, appErr := p.API.UpdatePost(post)
		if appErr != nil || changed == nil {
			if appErr != nil {
				p.API.LogWarn("Could not change a message in a stream's chat", "error", appErr.Error())
			}
			writeCodedError(w, http.StatusServiceUnavailable, chatChangeText, accessCodeStore)
			return
		}
		post = changed
	}

	shown := p.chatPost(post, chatPeople{})
	p.tellChatPost(room, shown)
	writeJSON(w, http.StatusOK, shown)
}

func (p *Plugin) handleChatDelete(w http.ResponseWriter, r *http.Request, userID string) {
	s := p.chats()
	now := s.now()
	if !s.marks.allowAt(userID, now) {
		writeTooMany(w, chatTooManyText, s.marks, userID, now)
		return
	}
	stream, ok := p.chatStream(w, r.URL.Query().Get("handle"))
	if !ok {
		return
	}
	room, post, ok := p.chatMessage(w, stream, r.URL.Query().Get("id"))
	if !ok {
		return
	}
	if post.UserId != userID && stream.UserID != userID && !p.isSystemAdmin(userID) {
		writeCodedError(w, http.StatusForbidden, chatNotYoursText, chatCodeNotYours)
		return
	}
	if appErr := p.API.DeletePost(post.Id); appErr != nil {
		p.API.LogWarn("Could not delete a message in a stream's chat", "error", appErr.Error())
		writeCodedError(w, http.StatusServiceUnavailable, chatChangeText, accessCodeStore)
		return
	}

	p.tellChat(room, map[string]any{"deleted": post.Id})
	writeJSON(w, http.StatusOK, map[string]string{"deleted": post.Id})
}

// handleChatReaction puts a reaction of the caller's own on a message, or takes
// it back.
func (p *Plugin) handleChatReaction(w http.ResponseWriter, r *http.Request, userID string) {
	w.Header().Set("Cache-Control", "no-store")

	s := p.chats()
	now := s.now()
	if !s.marks.allowAt(userID, now) {
		writeTooMany(w, chatTooManyText, s.marks, userID, now)
		return
	}
	var request chatReactionRequest
	if !decodeChatBody(w, r, &request) || !chatEmojiRule.MatchString(request.EmojiName) {
		writeCodedError(w, http.StatusBadRequest, chatReactionText, codeBadRequest)
		return
	}
	stream, ok := p.chatStream(w, request.Handle)
	if !ok {
		return
	}
	if request.On && !p.mayChat(userID, stream, now) {
		writeCodedError(w, http.StatusForbidden, chatNotWatchingText, chatCodeNotWatching)
		return
	}
	room, post, ok := p.chatMessage(w, stream, request.ID)
	if !ok {
		return
	}

	reaction := &model.Reaction{UserId: userID, PostId: post.Id, EmojiName: request.EmojiName, ChannelId: post.ChannelId}
	if request.On {
		if _, appErr := p.API.AddReaction(reaction); appErr != nil {
			writeCodedError(w, http.StatusBadRequest, chatReactionText, codeBadRequest)
			return
		}
	} else if appErr := p.API.RemoveReaction(reaction); appErr != nil && appErr.StatusCode != http.StatusNotFound {
		p.API.LogWarn("Could not take back a reaction in a stream's chat", "error", appErr.Error())
		writeCodedError(w, http.StatusServiceUnavailable, chatChangeText, accessCodeStore)
		return
	}

	_, post, ok = p.chatMessage(w, stream, request.ID)
	if !ok {
		return
	}
	shown := p.chatPost(post, chatPeople{})
	p.tellChatPost(room, shown)
	writeJSON(w, http.StatusOK, shown)
}

// handleMyStreamChat is the streamer's switch: whether the chat shows with
// their streams. It is on until they turn it off. Off, a chat that is under
// way goes out of sight at once, and what was written is there again when they
// turn it on while the stream is still on the air.
func (p *Plugin) handleMyStreamChat(w http.ResponseWriter, r *http.Request, userID string) {
	w.Header().Set("Cache-Control", "no-store")

	if r.Method != http.MethodPut {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed.")
		return
	}
	s := p.chats()
	now := s.now()
	if !s.switches.allowAt(userID, now) {
		writeTooMany(w, "Too many changes. Wait a moment and try again.", s.switches, userID, now)
		return
	}
	if !p.getConfiguration().EnableStreamChat {
		writeCodedError(w, http.StatusConflict, "Stream chat is off on this server.", chatCodeOff)
		return
	}
	var request struct {
		On *bool `json:"on"`
	}
	if !decodeChatBody(w, r, &request) || request.On == nil {
		writeCodedError(w, http.StatusBadRequest, "That did not get through. Try again.", codeBadRequest)
		return
	}

	err := p.changeChats(func(doc *chatDoc) (bool, error) {
		_, off := doc.Off[userID]
		if off == !*request.On {
			return false, nil
		}
		if *request.On {
			delete(doc.Off, userID)
			return true, nil
		}
		if len(doc.Off) >= maxChatOff {
			return false, errChatsFull
		}
		doc.Off[userID] = now.UnixMilli()

		return true, nil
	})
	if err == nil {
		// Read at once, for the cards below.
		_, err = p.chatDocument(0)
	}
	if err != nil {
		writeCodedError(w, http.StatusServiceUnavailable, chatSwitchText, accessCodeStore)
		return
	}

	p.publishRosterSoon()
	p.tellMe(userID)
	writeJSON(w, http.StatusOK, streamChatWord{On: *request.On})
}

// decodeChatBody reads a request's JSON: a message of the greatest length with
// every character escaped, and the rest of it, at most.
func decodeChatBody(w http.ResponseWriter, r *http.Request, into any) bool {
	return json.NewDecoder(http.MaxBytesReader(w, r.Body, maxChatMessage*12+4096)).Decode(into) == nil
}
