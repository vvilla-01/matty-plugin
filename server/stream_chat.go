package main

import (
	"crypto/aes"
	"crypto/sha256"
	"encoding/base32"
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
// (stream_chat_end.go). A 24/7 channel never ends: its chat goes when nobody watches
// it, or message by message where an admin chose that (stream_chat_expire.go).
//
// The messages are Mattermost's own: posts in a private channel made for that
// one stream, under a random name. Nobody is ever a member of that channel,
// the streamer and the plugin's bot included, and that is what hides it. No app of
// Mattermost's lists a channel, finds its messages or is told of a new one
// for somebody who is not in it, and there is no setting that would hide a
// channel from its members. So everything a client knows of the chat it has
// from here, and everything anybody writes goes through here.
//
// Nor is the channel in a team. Where somebody is not in a channel, Mattermost
// goes by what they may do in its team, and a team admin may do much there: join
// it, make it public, delete what others wrote. In a direct message it goes by
// what they may do on the server, which is nothing, and so it does here.
//
// A client never gets a post's own id either (shownID), so that no route of
// Mattermost's can be asked about one.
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

	// What a chat's channel is named and called. No list of Mattermost's has
	// it: this is for whoever comes upon it in the database.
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

	// The most messages whose proxied pictures are remembered, and the most
	// characters of theirs: one message can take up some forty thousand.
	maxChatWords     = 20 * chatPage
	maxChatWordsSize = 32 << 20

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
	CreatorID string `json:"creatorId"`

	// When its stream began, as the list last had it, and when that was, in
	// milliseconds and to the minute (begunAnew).
	Start string `json:"start,omitempty"`
	Seen  int64  `json:"seen"`

	// Always is whether that was a 24/7 channel. Off the air, nothing else says so.
	Always bool `json:"always,omitempty"`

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

	// Lasts is how long after it was sent each message is deleted, in milliseconds:
	// on a 24/7 channel, where an admin has that done. Otherwise 0, and they go with
	// the chat.
	Lasts int64 `json:"lasts,omitempty"`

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
	room      string
	sent      int64
	updateAt  int64
	reactions []chatReaction
}

// chatProxied are a post's words with its pictures going through the image proxy of
// this site, as they were when it was last changed, or "" where that changes nothing.
type chatProxied struct {
	room     string
	sent     int64
	updateAt int64
	site     string
	words    string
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
	// is being read again, so that no chat shows for a moment in between. nil
	// until it was read once.
	off map[string]int64

	// Who is looking at which stream's chat, by handle and user id, and when
	// they last asked for it.
	looking map[string]map[string]time.Time

	// By post id.
	reactions map[string]chatReactions
	words     map[string]chatProxied
	wordsSize int

	// The streams that were on the air already when this node started. Who
	// watches those is not known here: who opened a stream is in memory only.
	before map[string]bool
	polled bool

	// Streams with a chat that the last polls did not find, by handle, and
	// when the last tick was (stream_chat_end.go).
	away   map[string]chatAway
	ticked time.Time

	// How much is being written in a chat right now, by its word. Until that is
	// done the chat is not removed.
	busy map[string]int

	// Whether it was said that the document can't be read.
	unread bool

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
			words:     map[string]chatProxied{},
			before:    map[string]bool{},
			away:      map[string]chatAway{},
			busy:      map[string]int{},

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
	// One that changed while it was read is read once more, for what this node
	// remembers of it (off) is to be as it is now.
	doc, current, err := p.readChats(oldest)
	if err == nil && !current {
		doc, _, err = p.readChats(oldest)
	}

	return doc, err
}

// readChats is chatDocument's one try, and whether nothing changed meanwhile.
func (p *Plugin) readChats(oldest time.Duration) (*chatDoc, bool, error) {
	s := p.chats()

	s.lock.Lock()
	doc, read, gen := s.doc, s.read, s.gen
	s.lock.Unlock()

	now := s.now()
	if doc != nil && !now.Before(read) && now.Sub(read) < oldest {
		return doc, true, nil
	}

	raw, appErr := p.API.KVGet(kvStreamChats)
	if appErr != nil {
		p.API.LogWarn("Could not read the stream chats", "error", appErr.Error())

		return nil, false, errStore
	}

	// It names the channels that are still to be removed, so it is never set
	// aside for an empty one, as other documents are: nobody would know of them
	// any more. Until it can be read again there are no chats.
	fresh, err := decodeChats(raw)
	s.lock.Lock()
	say := err != nil && !s.unread
	s.unread = err != nil
	s.lock.Unlock()
	if say {
		p.API.LogError("The list of the streams' chats could not be read, so there are none, and none is removed until it can be", "key", kvStreamChats)
	}
	if err != nil {
		return nil, false, errStore
	}

	s.lock.Lock()
	defer s.lock.Unlock()
	current := s.gen == gen
	if current {
		s.doc, s.read, s.off = fresh, now, fresh.Off
	}

	return fresh, current, nil
}

// changeChats writes the document, changed. change answers whether there is
// anything to write, and may be asked more than once.
func (p *Plugin) changeChats(change func(doc *chatDoc) (bool, error)) error {
	written := false
	err := p.casUpdate(kvStreamChats, func(raw []byte) ([]byte, error) {
		written = false

		doc, err := decodeChats(raw)
		if err != nil {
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

// ownedBy is whether somebody linked the key of this stream, and nothing less.
// With "Match stream keys to usernames" on, a stream also goes by the name of its
// key, and that name is free to take.
func (stream *apiStream) ownedBy(userID string) bool {
	return userID != "" && stream.UserID == userID && stream.LinkSource == linkSourceManual
}

// chatShows is whether a stream has a chat: the plugin's setting, then its
// streamer's own. Twitch's streams have Twitch's chat. While it can't be read whose
// stream it is, or who turned theirs off, it has none, for its streamer may have.
func (p *Plugin) chatShows(stream *apiStream, cfg *configuration) bool {
	if !cfg.EnableStreamChat || stream.Source != "" || stream.ownerUnread {
		return false
	}

	s := p.chats()
	s.lock.Lock()
	defer s.lock.Unlock()
	if s.off == nil {
		return false
	}
	_, off := s.off[stream.UserID]

	return !off || !stream.ownedBy(stream.UserID)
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
// refusal already written. sorry is what to say when nobody can tell.
func (p *Plugin) chatStream(w http.ResponseWriter, handle, sorry string) (*apiStream, bool) {
	if handle != "" {
		for _, stream := range p.getSnapshot().Streams {
			if stream.Handle != handle || stream.Source != "" {
				continue
			}
			// Who turned theirs off is in the document, and it may have been on
			// another node. Whoever asks first is not to have the chat still.
			if _, err := p.chatDocument(chatReadTTL); err != nil {
				writeCodedError(w, http.StatusServiceUnavailable, sorry, accessCodeStore)
				return nil, false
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
	if stream.ownedBy(userID) || p.clips().viewers.watching(userID, stream.Handle, now) {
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

// chatRoomNow is the chat of a stream, or one without a channel if it has none yet.
// Another node may have made it a moment ago, and whoever asks was told so by then. So
// that there is none is only said of the document as it is now.
func (p *Plugin) chatRoomNow(stream *apiStream) (chatRoom, error) {
	for _, oldest := range []time.Duration{chatReadTTL, 0} {
		doc, err := p.chatDocument(oldest)
		if err != nil {
			return chatRoom{}, err
		}
		if room, found := p.chatRoomIn(doc, stream); found && room.ChannelID != "" {
			return room, nil
		}
	}

	return chatRoom{}, nil
}

// chatRoomOf is the chat of a stream, made if it has none yet.
func (p *Plugin) chatRoomOf(stream *apiStream) (chatRoom, error) {
	s := p.chats()
	s.making.Lock()
	defer s.making.Unlock()

	doc, err := p.chatDocument(chatReadTTL)
	if err != nil {
		return chatRoom{}, err
	}
	if room, found := p.chatRoomIn(doc, stream); found && room.ChannelID != "" {
		return room, nil
	} else if old, there := doc.Rooms[stream.Handle]; there && !found {
		if err := p.endChat(old); err != nil {
			return chatRoom{}, err
		}
	}

	botID := p.getBotUserID()
	if botID == "" {
		return chatRoom{}, errors.New("the plugin has no bot")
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
			CreatorID: botID,
			Start:     stream.StreamStart,
			Always:    stream.AlwaysOn,
			Seen:      s.now().UnixMilli(),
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
	channel, appErr := p.API.GetChannelByName("", room.Name, true)
	if appErr != nil || channel == nil {
		channel, appErr = p.API.CreateChannel(&model.Channel{
			Type:        model.ChannelTypePrivate,
			Name:        room.Name,
			DisplayName: chatDisplayName,
			Purpose:     chatPurpose,
			CreatorId:   room.CreatorID,
		})
	}
	if appErr != nil || channel == nil {
		// Another node was faster, with the same name.
		if made, _ := p.API.GetChannelByName("", room.Name, true); made != nil {
			channel, appErr = made, nil
		}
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

// ---- Messages ----

// chatIDs is how Mattermost writes 16 random bytes as an id.
var chatIDs = base32.NewEncoding("ybndrfg8ejkmcpqxot1uwisza345h769").WithPadding(base32.NoPadding)

// shownID is what clients know a post of this chat by: of the same shape as its
// own id, and of no use to anybody who asks Mattermost for it. It is the id
// encrypted with the channel's random name, which no client gets. "" is for an id
// that is not one of Mattermost's.
func (room chatRoom) shownID(postID string) string {
	return room.turnID(postID, true)
}

// postID is the id of the post that clients know by this one.
func (room chatRoom) postID(shown string) string {
	return room.turnID(shown, false)
}

func (room chatRoom) turnID(id string, hide bool) string {
	raw, err := chatIDs.DecodeString(id)
	if err != nil || len(raw) != aes.BlockSize {
		return ""
	}
	key := sha256.Sum256([]byte("the ids of a stream's chat\x00" + room.Name))
	// Of one block, and no id comes twice: nothing more is needed.
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return ""
	}
	if hide {
		block.Encrypt(raw, raw)
	} else {
		block.Decrypt(raw, raw)
	}

	return chatIDs.EncodeToString(raw)
}

// chatLook is what the messages of one answer are shown with, each thing asked of
// Mattermost once: who wrote them, and the site whose image proxy their pictures
// go through. Mattermost hands out its whole configuration every time it is asked.
type chatLook struct {
	people map[string]*model.User
	proxy  func() string
}

func (p *Plugin) newChatLook() chatLook {
	return chatLook{people: map[string]*model.User{}, proxy: sync.OnceValue(p.pictureProxy)}
}

func (p *Plugin) chatPost(room chatRoom, post *model.Post, look chatLook) chatPost {
	user, known := look.people[post.UserId]
	if !known {
		user, _ = p.API.GetUser(post.UserId)
		look.people[post.UserId] = user
	}

	shown := chatPost{
		ID:       room.shownID(post.Id),
		CreateAt: post.CreateAt,
		UpdateAt: post.UpdateAt,
		EditAt:   post.EditAt,
		UserID:   post.UserId,
		Message:  post.Message,
	}
	if user != nil {
		shown.Username, shown.Who = user.Username, displayNameOf(user)
	}
	if post.MessageSource != "" {
		// What Mattermost answers to a post that was made or changed has it done.
		shown.MessageSource = post.MessageSource
	} else if proxied := p.proxiedWords(room, post, look.proxy); proxied != post.Message {
		shown.Message, shown.MessageSource = proxied, post.Message
	}
	if post.HasReactions {
		shown.Metadata.Reactions = p.chatReactionsOf(room, post)
	}

	return shown
}

// pictureProxy is the address of this site while Mattermost's own image proxy is
// on, and "" while it is not.
func (p *Plugin) pictureProxy() string {
	cfg := p.API.GetConfig()
	if cfg == nil || cfg.ImageProxySettings.Enable == nil || !*cfg.ImageProxySettings.Enable || cfg.ServiceSettings.SiteURL == nil {
		return ""
	}

	return strings.TrimRight(*cfg.ServiceSettings.SiteURL, "/")
}

// proxiedWords are a post's, with its pictures going through the image proxy. They
// are made once for each change of a message: everybody who looks reads two hundred
// of them every half minute, and some take the parser long.
func (p *Plugin) proxiedWords(room chatRoom, post *model.Post, proxy func() string) string {
	if !strings.Contains(post.Message, "![") || proxy() == "" {
		return post.Message
	}
	s := p.chats()
	s.lock.Lock()
	kept, found := s.words[post.Id]
	s.lock.Unlock()
	if found && kept.updateAt == post.UpdateAt && kept.site == proxy() {
		if kept.words == "" {
			return post.Message
		}

		return kept.words
	}

	words := proxiedPictures(post.Message, proxy)
	fresh := chatProxied{room: room.Word, sent: post.CreateAt, updateAt: post.UpdateAt, site: proxy()}
	if words != post.Message {
		fresh.words = words
	}
	s.lock.Lock()
	defer s.lock.Unlock()
	s.dropWords(post.Id)
	if len(s.words) >= maxChatWords || s.wordsSize+len(fresh.words) > maxChatWordsSize {
		clear(s.words)
		s.wordsSize = 0
	}
	s.words[post.Id] = fresh
	s.wordsSize += len(fresh.words)

	return words
}

// dropWords forgets a post's, with the lock held.
func (s *streamChats) dropWords(id string) {
	s.wordsSize -= len(s.words[id].words)
	delete(s.words, id)
}

// forgetPosts forgets what is held of a chat's messages that were sent by then, with
// the lock held.
func (s *streamChats) forgetPosts(room string, sent int64) {
	for id, kept := range s.words {
		if kept.room == room && kept.sent <= sent {
			s.dropWords(id)
		}
	}
	for id, kept := range s.reactions {
		if kept.room == room && kept.sent <= sent {
			delete(s.reactions, id)
		}
	}
}

// proxiedPictures is a message with its pictures going through Mattermost's own
// image proxy while that is on, as Mattermost hands a message to its clients.
func proxiedPictures(message string, proxy func() string) string {
	if !strings.Contains(message, "![") {
		return message
	}
	site := proxy()
	if site == "" {
		return message
	}

	return model.RewriteImageURLs(message, func(address string) string {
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
func (p *Plugin) chatReactionsOf(room chatRoom, post *model.Post) []chatReaction {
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
	s.reactions[post.Id] = chatReactions{room: room.Word, sent: post.CreateAt, updateAt: post.UpdateAt, reactions: reactions}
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

// writing does something that writes into a chat, and has it noted meanwhile that
// something is on its way there.
func (s *streamChats) writing(room chatRoom, write func()) {
	s.lock.Lock()
	s.busy[room.Word]++
	s.lock.Unlock()
	defer func() {
		s.lock.Lock()
		defer s.lock.Unlock()
		if s.busy[room.Word]--; s.busy[room.Word] <= 0 {
			delete(s.busy, room.Word)
		}
	}()

	write()
}

// chatGoesOn is whether a stream still has a chat. Its streamer may have turned it
// off while a message was on its way.
func (p *Plugin) chatGoesOn(handle string) bool {
	for _, stream := range p.getSnapshot().Streams {
		if stream.Handle == handle && stream.Source == "" {
			return p.chatShows(&stream, p.getConfiguration())
		}
	}

	return false
}

// tellChat sends what changed to everybody who is looking at the chat and may
// still watch. Plain values, because the event crosses the plugin RPC by gob.
func (p *Plugin) tellChat(room chatRoom, what map[string]any) {
	if !p.chatGoesOn(room.Handle) {
		return
	}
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

// handleChatRead is the chat as it is now, for a request a client made
// (madeByScript), which is asked before the meter: sixty pictures in one post
// would use up the reads of everybody who scrolls past, and have them taken for
// somebody who looks at the chat.
func (p *Plugin) handleChatRead(w http.ResponseWriter, r *http.Request, userID string) {
	if !madeByScript(r) {
		writeError(w, http.StatusForbidden, "Ask from the panel.")
		return
	}
	s := p.chats()
	now := s.now()
	if !s.reads.allowAt(userID, now) {
		writeTooMany(w, chatReadsText, s.reads, userID, now)
		return
	}
	stream, ok := p.chatStream(w, r.URL.Query().Get("handle"), chatReadText)
	if !ok {
		return
	}
	s.look(stream.Handle, userID, now)

	answer := chatResponse{
		Handle:   stream.Handle,
		Moderate: stream.ownedBy(userID) || p.isSystemAdmin(userID),
		Posts:    []chatPost{},
	}
	oneByOne := p.chatTerms().oneByOne(stream)
	if oneByOne {
		answer.Lasts = chatLasts.Milliseconds()
	}
	room, err := p.chatRoomNow(stream)
	if err != nil {
		writeCodedError(w, http.StatusServiceUnavailable, chatReadText, accessCodeStore)
		return
	}
	if room.ChannelID != "" {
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
		look := p.newChatLook()
		for _, id := range slices.Backward(list.Order) {
			if post := list.Posts[id]; post != nil && post.DeleteAt == 0 && post.Type == chatPostType && !(oneByOne && chatExpired(post, now)) {
				answer.Posts = append(answer.Posts, p.chatPost(room, post, look))
			}
		}
	}

	body, err := json.Marshal(answer)
	if err != nil {
		writeCodedError(w, http.StatusInternalServerError, chatReadText, codeFailed)
		return
	}
	sum := sha256.Sum256(body)
	w.Header().Set("Cache-Control", "private, no-cache")
	if unchangedSince(w, r, hex.EncodeToString(sum[:12])) {
		return
	}
	writeListRaw(w, r, body)
}

// chatWords is what somebody wrote, ready to be posted, or the refusal. What
// the database takes in no text, a NUL among it, is left out.
func (p *Plugin) chatWords(userID, message string) (string, string) {
	message = strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(message, ""), "\x00", ""))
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
	stream, ok := p.chatStream(w, request.Handle, chatSendText)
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

	shown := p.chatPost(room, post, p.newChatLook())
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
			// Mattermost opens no link or picture in it for a preview, which
			// nobody would see: it keeps the addresses in a table of their own
			// (LinkMetadata), where they would outlive the chat. A link to one of
			// its own messages is the exception, and only while an admin has the
			// previews of those off.
			post.AddProp(model.PostPropsUnsafeLinks, "true")
			var made *model.Post
			var appErr *model.AppError
			p.chats().writing(room, func() { made, appErr = p.API.CreatePost(post) })
			if appErr == nil && made != nil {
				return room, made, nil
			}
			if err = errors.New("Mattermost made no post"); appErr != nil {
				err = appErr
			}
		}
		if again || errors.Is(err, errStore) || errors.Is(err, errChatsFull) {
			return chatRoom{}, nil, err
		}
		p.chats().forget()
	}
}

// chatMessage is a message of a stream's chat, by the id clients know it by, or a
// refusal already written. Only ever one of the chat that goes with that stream now.
func (p *Plugin) chatMessage(w http.ResponseWriter, stream *apiStream, id string) (chatRoom, *model.Post, bool) {
	room, err := p.chatRoomNow(stream)
	if err != nil {
		writeCodedError(w, http.StatusServiceUnavailable, chatChangeText, accessCodeStore)
		return chatRoom{}, nil, false
	}
	if id = room.postID(id); room.ChannelID != "" && id != "" {
		post, appErr := p.API.GetPost(id)
		if appErr == nil && post != nil && post.ChannelId == room.ChannelID && post.Type == chatPostType && post.DeleteAt == 0 &&
			!(p.chatTerms().oneByOne(stream) && chatExpired(post, p.chats().now())) {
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
	stream, ok := p.chatStream(w, request.Handle, chatChangeText)
	if !ok {
		return
	}
	// New words in front of everybody, as a new message is.
	if !p.mayChat(userID, stream, now) {
		writeCodedError(w, http.StatusForbidden, chatNotWatchingText, chatCodeNotWatching)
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
		var changed *model.Post
		var appErr *model.AppError
		s.writing(room, func() { changed, appErr = p.API.UpdatePost(post) })
		if appErr != nil || changed == nil {
			if appErr != nil {
				p.API.LogWarn("Could not change a message in a stream's chat", "error", appErr.Error())
			}
			writeCodedError(w, http.StatusServiceUnavailable, chatChangeText, accessCodeStore)
			return
		}
		post = changed
	}

	shown := p.chatPost(room, post, p.newChatLook())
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
	stream, ok := p.chatStream(w, r.URL.Query().Get("handle"), chatChangeText)
	if !ok {
		return
	}
	room, post, ok := p.chatMessage(w, stream, r.URL.Query().Get("id"))
	if !ok {
		return
	}
	if post.UserId != userID && !stream.ownedBy(userID) && !p.isSystemAdmin(userID) {
		writeCodedError(w, http.StatusForbidden, chatNotYoursText, chatCodeNotYours)
		return
	}
	if appErr := p.API.DeletePost(post.Id); appErr != nil {
		p.API.LogWarn("Could not delete a message in a stream's chat", "error", appErr.Error())
		writeCodedError(w, http.StatusServiceUnavailable, chatChangeText, accessCodeStore)
		return
	}

	s.lock.Lock()
	s.dropWords(post.Id)
	delete(s.reactions, post.Id)
	s.lock.Unlock()

	shown := room.shownID(post.Id)
	p.tellChat(room, map[string]any{"deleted": shown})
	writeJSON(w, http.StatusOK, map[string]string{"deleted": shown})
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
	stream, ok := p.chatStream(w, request.Handle, chatChangeText)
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
		var appErr *model.AppError
		s.writing(room, func() { _, appErr = p.API.AddReaction(reaction) })
		if appErr != nil {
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
	shown := p.chatPost(room, post, p.newChatLook())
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
