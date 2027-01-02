package main

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// chatScene is the access scene with as much of Mattermost as a chat uses: its
// channels, posts and reactions in memory, and the events it was given to send.
type chatScene struct {
	*accessScene

	lock      sync.Mutex
	tick      int64
	channels  map[string]*model.Channel
	posts     map[string]*model.Post
	order     []string
	reactions map[string][]*model.Reaction
	told      []chatTold
	refuse    map[string]bool
	posting   func() // While Mattermost saves a message, a change or a reaction.
	removed   []chatRoom
	calls     map[string]int
}

type chatTold struct {
	to   string
	what map[string]any
}

func chatMissing(where string) *model.AppError {
	return model.NewAppError(where, "missing", nil, "", http.StatusNotFound)
}

func chatRefused(where string) *model.AppError {
	return model.NewAppError(where, "refused", nil, "injected failure", http.StatusInternalServerError)
}

func newChatScene(t *testing.T) *chatScene {
	t.Helper()

	return newChatSceneOn(t, newAccessScene(t))
}

func newChatSceneOn(t *testing.T, access *accessScene) *chatScene {
	t.Helper()

	c := &chatScene{
		accessScene: access,
		channels:    map[string]*model.Channel{},
		posts:       map[string]*model.Post{},
		reactions:   map[string][]*model.Reaction{},
		refuse:      map[string]bool{},
		calls:       map[string]int{},
	}
	c.p.botUserID = "bbbbbbbbbbbbbbbbbbbbbbbbbb"
	c.p.getConfiguration().EnableStreamChat = true
	c.p.chats().now = c.p.accessCache().now
	c.p.startStreamChats()
	t.Cleanup(c.p.stopStreamChats)
	c.p.chats().removal.remove = func(_ context.Context, room chatRoom) error {
		c.lock.Lock()
		defer c.lock.Unlock()
		if c.refuse["remove"] {
			return errors.New("injected failure")
		}
		c.removed = append(c.removed, room)

		return nil
	}

	api := c.api
	failing := func(where string) *model.AppError {
		c.calls[where]++
		if c.refuse[where] {
			return chatRefused(where)
		}

		return nil
	}
	meanwhile := func() {
		if c.posting != nil {
			c.lock.Unlock()
			c.posting()
			c.lock.Lock()
		}
	}
	api.On("GetChannelByName", mock.Anything, mock.Anything, mock.Anything).Return(func(teamID, name string, _ bool) (*model.Channel, *model.AppError) {
		c.lock.Lock()
		defer c.lock.Unlock()
		for _, channel := range c.channels {
			if channel.TeamId == teamID && channel.Name == name {
				return channel.DeepCopy(), nil
			}
		}

		return nil, chatMissing("GetChannelByName")
	}).Maybe()
	api.On("CreateChannel", mock.Anything).Return(func(channel *model.Channel) (*model.Channel, *model.AppError) {
		c.lock.Lock()
		defer c.lock.Unlock()
		if err := failing("CreateChannel"); err != nil {
			return nil, err
		}
		made := channel.DeepCopy()
		made.Id = model.NewId()
		c.channels[made.Id] = made

		return made.DeepCopy(), nil
	}).Maybe()
	api.On("CreatePost", mock.Anything).Return(func(post *model.Post) (*model.Post, *model.AppError) {
		c.lock.Lock()
		defer c.lock.Unlock()
		if err := failing("CreatePost"); err != nil {
			return nil, err
		}
		if channel := c.channels[post.ChannelId]; channel == nil || channel.DeleteAt != 0 {
			return nil, chatRefused("CreatePost")
		}
		meanwhile()
		c.tick++
		made := post.Clone()
		made.Id, made.CreateAt, made.UpdateAt = model.NewId(), c.tick, c.tick
		c.posts[made.Id] = made
		c.order = append(c.order, made.Id)

		return made.Clone(), nil
	}).Maybe()
	api.On("GetPost", mock.Anything).Return(func(id string) (*model.Post, *model.AppError) {
		c.lock.Lock()
		defer c.lock.Unlock()
		if post := c.posts[id]; post != nil && post.DeleteAt == 0 {
			return post.Clone(), nil
		}

		return nil, chatMissing("GetPost")
	}).Maybe()
	api.On("UpdatePost", mock.Anything).Return(func(post *model.Post) (*model.Post, *model.AppError) {
		c.lock.Lock()
		defer c.lock.Unlock()
		meanwhile()
		c.tick++
		kept := c.posts[post.Id]
		kept.Message, kept.EditAt, kept.UpdateAt = post.Message, c.tick, c.tick

		return kept.Clone(), nil
	}).Maybe()
	api.On("DeletePost", mock.Anything).Return(func(id string) *model.AppError {
		c.lock.Lock()
		defer c.lock.Unlock()
		c.posts[id].DeleteAt = 1

		return nil
	}).Maybe()
	api.On("GetPostsForChannel", mock.Anything, mock.Anything, mock.Anything).Return(func(channelID string, _, most int) (*model.PostList, *model.AppError) {
		c.lock.Lock()
		defer c.lock.Unlock()
		if err := failing("GetPostsForChannel"); err != nil {
			return nil, err
		}
		list := model.NewPostList()
		for i := len(c.order) - 1; i >= 0 && len(list.Order) < most; i-- {
			if post := c.posts[c.order[i]]; post.ChannelId == channelID && post.DeleteAt == 0 {
				list.AddPost(post.Clone())
				list.AddOrder(post.Id)
			}
		}

		return list, nil
	}).Maybe()
	api.On("AddReaction", mock.Anything).Return(func(reaction *model.Reaction) (*model.Reaction, *model.AppError) {
		c.lock.Lock()
		defer c.lock.Unlock()
		if err := failing("AddReaction"); err != nil {
			return nil, err
		}
		meanwhile()
		c.tick++
		reaction.CreateAt = c.tick
		c.reactions[reaction.PostId] = append(c.reactions[reaction.PostId], reaction)
		c.posts[reaction.PostId].HasReactions, c.posts[reaction.PostId].UpdateAt = true, c.tick

		return reaction, nil
	}).Maybe()
	api.On("RemoveReaction", mock.Anything).Return(func(reaction *model.Reaction) *model.AppError {
		c.lock.Lock()
		defer c.lock.Unlock()
		c.tick++
		kept := []*model.Reaction{}
		for _, one := range c.reactions[reaction.PostId] {
			if one.UserId != reaction.UserId || one.EmojiName != reaction.EmojiName {
				kept = append(kept, one)
			}
		}
		c.reactions[reaction.PostId] = kept
		c.posts[reaction.PostId].HasReactions, c.posts[reaction.PostId].UpdateAt = len(kept) > 0, c.tick

		return nil
	}).Maybe()
	api.On("GetReactions", mock.Anything).Return(func(postID string) ([]*model.Reaction, *model.AppError) {
		c.lock.Lock()
		defer c.lock.Unlock()
		c.calls["GetReactions"]++

		return append([]*model.Reaction(nil), c.reactions[postID]...), nil
	}).Maybe()

	// Before whatever the scene already expects of this call.
	heard := api.On("PublishWebSocketEvent", wsEventStreamChat, mock.Anything, mock.Anything).Run(func(args mock.Arguments) {
		c.lock.Lock()
		defer c.lock.Unlock()
		what := map[string]any{}
		for key, value := range args.Get(1).(map[string]any) {
			what[key] = value
		}
		c.told = append(c.told, chatTold{to: args.Get(2).(*model.WebsocketBroadcast).UserId, what: what})
	}).Return().Maybe()
	api.ExpectedCalls = append([]*mock.Call{heard}, api.ExpectedCalls...)
	api.On("PublishWebSocketEvent", mock.Anything, mock.Anything, mock.Anything).Return().Maybe()

	// The first look at the list, with nothing on the air since before it.
	c.p.followChats(nil, c.now, true, true)

	return c
}

func (c *chatScene) handle(key string) string { return c.p.streamHandle(key) }

// watch has somebody open a stream, as handleWHEP notes it.
func (c *chatScene) watch(userID, key string) {
	c.p.noteClipViewer(model.NewId(), userID, c.handle(key), c.now)
}

// serve asks as a client does.
func (c *chatScene) serve(method, target, userID, body string, header map[string]string) *httptest.ResponseRecorder {
	asked := map[string]string{"X-Requested-With": "XMLHttpRequest"}
	maps.Copy(asked, header)

	return c.accessScene.serve(method, target, userID, body, asked)
}

func (c *chatScene) ask(t *testing.T, method, path, userID string, body any, want int) []byte {
	t.Helper()

	text := ""
	if body != nil {
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		text = string(raw)
	}
	answer := c.serve(method, path, userID, text, nil)
	require.Equal(t, want, answer.Code, answer.Body.String())

	return answer.Body.Bytes()
}

func (c *chatScene) say(t *testing.T, userID, key, message string) chatPost {
	t.Helper()

	var post chatPost
	require.NoError(t, json.Unmarshal(c.ask(t, http.MethodPost, "/api/v1/stream-chat", userID, chatSendRequest{Handle: c.handle(key), Message: message, PendingID: "p1"}, http.StatusCreated), &post))

	return post
}

func (c *chatScene) chatOf(t *testing.T, userID, key string) chatResponse {
	t.Helper()

	var answer chatResponse
	require.NoError(t, json.Unmarshal(c.ask(t, http.MethodGet, "/api/v1/stream-chat?handle="+c.handle(key), userID, nil, http.StatusOK), &answer))

	return answer
}

func (c *chatScene) code(t *testing.T, raw []byte) string {
	t.Helper()

	var refusal errorResponse
	require.NoError(t, json.Unmarshal(raw, &refusal))

	return refusal.Code
}

func (c *chatScene) hear() []chatTold {
	c.lock.Lock()
	defer c.lock.Unlock()
	told := c.told
	c.told = nil

	return told
}

func (c *chatScene) doc(t *testing.T) *chatDoc {
	t.Helper()

	doc, err := c.p.chatDocument(0)
	require.NoError(t, err)

	return doc
}

// poll has the poller look at the list, with these streams on it.
func (c *chatScene) poll(whole bool, keys ...string) {
	streams := []apiStream{}
	for _, stream := range c.p.getSnapshot().Streams {
		for _, key := range keys {
			if stream.StreamKey == key {
				streams = append(streams, stream)
			}
		}
	}
	c.p.followChats(streams, c.p.chats().now(), true, whole)
}

// settle waits for a pass over the ended chats.
func (c *chatScene) settle() {
	s := c.p.chats()
	s.lock.Lock()
	pass := s.removal.pass
	s.lock.Unlock()
	if pass != nil {
		<-pass
	}
}

// Nobody is ever in the channel, its name is random, and it is made by what is
// written first.
func TestAStreamsChatIsAChannelNobodyIsIn(t *testing.T) {
	c := newChatScene(t)
	c.watch(sceneLetIn, "videokey-dave")

	require.Empty(t, c.chatOf(t, sceneLetIn, "videokey-dave").Room)
	require.Empty(t, c.channels, "nothing is made for a stream nobody writes at")

	first := c.say(t, sceneLetIn, "videokey-dave", "  hello  ")
	require.Equal(t, "hello", first.Message)
	require.Equal(t, "p1", first.PendingID)
	require.Equal(t, "Erin", first.Who)
	c.say(t, sceneLinked, "videokey-dave", "hi, Erin")

	require.Len(t, c.channels, 1)
	for _, channel := range c.channels {
		require.Equal(t, model.ChannelTypePrivate, channel.Type)
		require.Empty(t, channel.TeamId, "a team's admins may do much in any channel of it")
		require.Regexp(t, `^stream-chat-[a-z0-9]{26}$`, channel.Name)
		require.NotContains(t, channel.Name+channel.DisplayName+channel.Purpose, "dave")
	}
	for _, post := range c.posts {
		require.Equal(t, chatPostType, post.Type)
		require.True(t, post.HasSilentNotification(), "nobody is notified")
		require.True(t, post.HasUnsafeLinks(), "Mattermost opens no address in it, and keeps none")
	}
	c.api.AssertNotCalled(t, "AddChannelMember", mock.Anything, mock.Anything)

	chat := c.chatOf(t, sceneLetIn, "videokey-dave")
	require.NotEmpty(t, chat.Room)
	require.False(t, chat.Moderate)
	require.Len(t, chat.Posts, 2)
	require.Equal(t, []string{"hello", "hi, Erin"}, []string{chat.Posts[0].Message, chat.Posts[1].Message}, "oldest first")
	require.True(t, c.chatOf(t, sceneLinked, "videokey-dave").Moderate, "the streamer's own")
	require.True(t, c.chatOf(t, sceneLinkedAdmin, "videokey-dave").Moderate, "a system admin")
}

// Another chat on the same stream, straight after one, has another name.
func TestTwoChatsInARowHaveDifferentNames(t *testing.T) {
	c := newChatScene(t)
	c.say(t, sceneLinked, "videokey-dave", "one")
	before := c.doc(t).Rooms[c.handle("videokey-dave")]
	require.NoError(t, c.p.endChat(before))
	c.say(t, sceneLinked, "videokey-dave", "two")
	after := c.doc(t).Rooms[c.handle("videokey-dave")]

	require.NotEqual(t, before.Name, after.Name)
	require.NotEqual(t, before.ChannelID, after.ChannelID)
	require.NotEqual(t, before.Word, after.Word)
	chat := c.chatOf(t, sceneLinked, "videokey-dave")
	require.Len(t, chat.Posts, 1)
	require.Equal(t, "two", chat.Posts[0].Message)
}

func TestOnlyWhoWatchesCanWrite(t *testing.T) {
	c := newChatScene(t)
	body := func(key string) chatSendRequest {
		return chatSendRequest{Handle: c.handle(key), Message: "hello"}
	}

	require.Equal(t, accessCodeLocked, c.code(t, c.ask(t, http.MethodPost, "/api/v1/stream-chat", sceneLocked, body("videokey-dave"), http.StatusForbidden)))
	require.Equal(t, chatCodeNotWatching, c.code(t, c.ask(t, http.MethodPost, "/api/v1/stream-chat", sceneLetIn, body("videokey-dave"), http.StatusForbidden)))

	c.watch(sceneLetIn, "videokey-dave")
	post := c.say(t, sceneLetIn, "videokey-dave", "hello")
	require.Equal(t, chatCodeNotWatching, c.code(t, c.ask(t, http.MethodPost, "/api/v1/stream-chat", sceneLetIn, body("videokey-dan"), http.StatusForbidden)), "another stream")

	require.Equal(t, whepCodeNotLive, c.code(t, c.ask(t, http.MethodPost, "/api/v1/stream-chat", sceneLetIn, chatSendRequest{Handle: "nope", Message: "x"}, http.StatusNotFound)))

	// Once they have left: no new words by way of an old message, which they can
	// still delete.
	c.advance(time.Hour)
	change := chatEditRequest{Handle: c.handle("videokey-dave"), ID: post.ID, Message: "and another thing"}
	require.Equal(t, chatCodeNotWatching, c.code(t, c.ask(t, http.MethodPut, "/api/v1/stream-chat", sceneLetIn, change, http.StatusForbidden)))
	c.ask(t, http.MethodDelete, "/api/v1/stream-chat?handle="+change.Handle+"&id="+post.ID, sceneLetIn, nil, http.StatusOK)

	// A stream that was on the air before this node started: who opened it is
	// not known, so whoever may watch may write.
	s := c.p.chats()
	s.lock.Lock()
	s.before[c.handle("videokey-dan")] = true
	s.lock.Unlock()
	c.ask(t, http.MethodPost, "/api/v1/stream-chat", sceneLetIn, body("videokey-dan"), http.StatusCreated)
}

func TestWhatCanBeWritten(t *testing.T) {
	c := newChatScene(t)
	send := func(message string, want int) []byte {
		c.advance(time.Minute)
		return c.ask(t, http.MethodPost, "/api/v1/stream-chat", sceneLinked, chatSendRequest{Handle: c.handle("videokey-dave"), Message: message}, want)
	}

	send("", http.StatusBadRequest)
	send(" \n ", http.StatusBadRequest)
	send(strings.Repeat("é", maxChatMessage), http.StatusCreated)
	send(strings.Repeat("é", maxChatMessage+1), http.StatusBadRequest)
	require.Len(t, c.posts, 1)

	// The database takes a NUL in no text: it is left out, and a message of
	// nothing else is none.
	send("\x00 \x00", http.StatusBadRequest)
	var sent chatPost
	require.NoError(t, json.Unmarshal(send("he\x00llo", http.StatusCreated), &sent))
	require.Equal(t, "hello", sent.Message)

	// As fast as somebody can write, and no faster.
	for range 10 {
		c.ask(t, http.MethodPost, "/api/v1/stream-chat", sceneLinkedAdmin, chatSendRequest{Handle: "nope", Message: "x"}, http.StatusNotFound)
	}
	require.Equal(t, codeRateLimited, c.code(t, c.ask(t, http.MethodPost, "/api/v1/stream-chat", sceneLinkedAdmin, chatSendRequest{Handle: "nope", Message: "x"}, http.StatusTooManyRequests)))
}

// What changes reaches the people who are looking, and nobody else.
func TestOnlyWhoLooksIsTold(t *testing.T) {
	c := newChatScene(t)
	c.watch(sceneLetIn, "videokey-dave")
	c.chatOf(t, sceneLetIn, "videokey-dave")
	c.chatOf(t, sceneLinkedAdmin, "videokey-dan")

	post := c.say(t, sceneLinked, "videokey-dave", "hello")
	told := c.hear()
	require.Len(t, told, 2)
	require.Equal(t, []string{sceneLinked, sceneLetIn}, []string{told[0].to, told[1].to}, "the writer's other windows too")
	require.Equal(t, c.handle("videokey-dave"), told[1].what["handle"])
	var shown chatPost
	require.NoError(t, json.Unmarshal([]byte(told[1].what["post"].(string)), &shown))
	require.Equal(t, post, shown)

	// Somebody who was let out since is told nothing more.
	c.faults.lock.Lock()
	c.store[kvLetIn] = []byte(`{"version":1,"people":{}}`)
	c.faults.lock.Unlock()
	require.NoError(t, c.p.refreshLetIn(c.now))
	c.p.accessForget(sceneLetIn)
	c.say(t, sceneLinked, "videokey-dave", "still here?")
	told = c.hear()
	require.Len(t, told, 1)
	require.Equal(t, sceneLinked, told[0].to)

	// Nor somebody who has not asked for a while.
	c.advance(chatLookingFor)
	require.Empty(t, c.p.chats().lookers(c.handle("videokey-dave"), c.p.chats().now()))
}

func TestChangingAndDeletingAMessage(t *testing.T) {
	c := newChatScene(t)
	c.watch(sceneLetIn, "videokey-dave")
	handle := c.handle("videokey-dave")
	erins, daves := c.say(t, sceneLetIn, "videokey-dave", "helo"), c.say(t, sceneLinked, "videokey-dave", "hi")
	c.hear()

	var changed chatPost
	require.NoError(t, json.Unmarshal(c.ask(t, http.MethodPut, "/api/v1/stream-chat", sceneLetIn, chatEditRequest{Handle: handle, ID: erins.ID, Message: "hello"}, http.StatusOK), &changed))
	require.Equal(t, "hello", changed.Message)
	require.NotZero(t, changed.EditAt)
	require.Len(t, c.hear(), 2)
	require.Equal(t, chatCodeNotYours, c.code(t, c.ask(t, http.MethodPut, "/api/v1/stream-chat", sceneLinked, chatEditRequest{Handle: handle, ID: erins.ID, Message: "no"}, http.StatusForbidden)), "not even the streamer")

	remove := func(userID, id string, want int) []byte {
		return c.ask(t, http.MethodDelete, "/api/v1/stream-chat?handle="+handle+"&id="+url.QueryEscape(id), userID, nil, want)
	}
	require.Equal(t, chatCodeNotYours, c.code(t, remove(sceneLetIn, daves.ID, http.StatusForbidden)))
	remove(sceneLinked, erins.ID, http.StatusOK)
	told := c.hear()
	require.Len(t, told, 2)
	require.Equal(t, erins.ID, told[0].what["deleted"])
	require.Equal(t, chatCodeGone, c.code(t, remove(sceneLinked, erins.ID, http.StatusNotFound)))
	remove(sceneLinkedAdmin, daves.ID, http.StatusOK)
	require.Empty(t, c.chatOf(t, sceneLinked, "videokey-dave").Posts)
}

// No route reaches a message that is not of the chat of the stream named: not
// one of Mattermost's channels, and not one of another stream's.
func TestNoOtherMessageCanBeReached(t *testing.T) {
	c := newChatScene(t)
	c.say(t, sceneLinked, "videokey-dave", "hello")
	elsewhere := &model.Post{Id: model.NewId(), ChannelId: model.NewId(), UserId: sceneLinked, Message: "in a channel"}
	odd := &model.Post{Id: model.NewId(), UserId: sceneLinked, Message: "of another type", ChannelId: c.doc(t).Rooms[c.handle("videokey-dave")].ChannelID}
	c.posts[elsewhere.Id], c.posts[odd.Id] = elsewhere, odd

	room := c.doc(t).Rooms[c.handle("videokey-dave")]
	for _, id := range []string{room.shownID(elsewhere.Id), room.shownID(odd.Id), elsewhere.Id, odd.Id, c.order[0], "", "../x"} {
		c.advance(time.Minute)
		handle := c.handle("videokey-dave")
		c.ask(t, http.MethodPut, "/api/v1/stream-chat", sceneLinked, chatEditRequest{Handle: handle, ID: id, Message: "changed"}, http.StatusNotFound)
		c.ask(t, http.MethodDelete, "/api/v1/stream-chat?handle="+handle+"&id="+url.QueryEscape(id), sceneLinked, nil, http.StatusNotFound)
		c.ask(t, http.MethodPost, "/api/v1/stream-chat/reaction", sceneLinked, chatReactionRequest{Handle: handle, ID: id, EmojiName: "tada", On: true}, http.StatusNotFound)
	}
	require.Equal(t, "in a channel", c.posts[elsewhere.Id].Message)
	require.Zero(t, c.posts[elsewhere.Id].DeleteAt)
}

// What a client knows a message by is not the id Mattermost has it under, which a
// team admin could ask Mattermost about the channel with.
func TestNoClientGetsAPostsOwnID(t *testing.T) {
	c := newChatScene(t)
	post := c.say(t, sceneLinked, "videokey-dave", "hello")
	handle := c.handle("videokey-dave")
	c.ask(t, http.MethodPost, "/api/v1/stream-chat/reaction", sceneLinked, chatReactionRequest{Handle: handle, ID: post.ID, EmojiName: "tada", On: true}, http.StatusOK)
	read := c.ask(t, http.MethodGet, "/api/v1/stream-chat?handle="+handle, sceneLinked, nil, http.StatusOK)
	gone := c.ask(t, http.MethodDelete, "/api/v1/stream-chat?handle="+handle+"&id="+post.ID, sceneLinked, nil, http.StatusOK)
	require.JSONEq(t, `{"deleted":"`+post.ID+`"}`, string(gone))

	own, room := c.order[0], c.doc(t).Rooms[handle]
	said := [][]byte{read, gone}
	for _, told := range c.hear() {
		raw, err := json.Marshal(told.what)
		require.NoError(t, err)
		said = append(said, raw)
	}
	require.Len(t, said, 5, "with the events of the message, its reaction and its deletion")
	for _, said := range said {
		for _, secret := range []string{own, room.ChannelID, room.Name} {
			require.NotContains(t, string(said), secret)
		}
	}
	require.True(t, model.IsValidId(post.ID), "of the shape of an id")
	require.NotEqual(t, own, post.ID)
	require.Equal(t, own, room.postID(post.ID))

	// Another chat knows the same post by another id.
	other := room
	other.Name = chatNamePrefix + model.NewId()
	require.NotEqual(t, post.ID, other.shownID(own))
	require.Empty(t, room.shownID("not an id"))
	require.Empty(t, room.postID(strings.ToUpper(post.ID)))
}

func TestReactionsInAChat(t *testing.T) {
	c := newChatScene(t)
	post := c.say(t, sceneLinked, "videokey-dave", "hello")
	react := func(emoji string, on bool, want int) chatPost {
		var shown chatPost
		_ = json.Unmarshal(c.ask(t, http.MethodPost, "/api/v1/stream-chat/reaction", sceneLinked, chatReactionRequest{Handle: c.handle("videokey-dave"), ID: post.ID, EmojiName: emoji, On: on}, want), &shown)

		return shown
	}

	require.Equal(t, "tada", react("tada", true, http.StatusOK).Metadata.Reactions[0].EmojiName)
	react("a b", true, http.StatusBadRequest)
	c.refuse["AddReaction"] = true
	react("nosuchemoji", true, http.StatusBadRequest)

	read := c.calls["GetReactions"]
	require.Len(t, c.chatOf(t, sceneLinked, "videokey-dave").Posts[0].Metadata.Reactions, 1)
	require.Equal(t, read, c.calls["GetReactions"], "read once for each change")

	require.Empty(t, react("tada", false, http.StatusOK).Metadata.Reactions)
}

// A chat that has not changed is not sent again.
func TestAChatThatHasNotChanged(t *testing.T) {
	c := newChatScene(t)
	c.say(t, sceneLinked, "videokey-dave", "hello")
	path := "/api/v1/stream-chat?handle=" + c.handle("videokey-dave")
	first := c.serve(http.MethodGet, path, sceneLinked, "", nil)
	tag := first.Header().Get("ETag")
	require.NotEmpty(t, tag)
	// A proxy that compresses the answer makes the tag a weak one on its way out.
	for _, sent := range []string{tag, "W/" + tag, `"another", ` + tag} {
		require.Equal(t, http.StatusNotModified, c.serve(http.MethodGet, path, sceneLinked, "", map[string]string{"If-None-Match": sent}).Code, sent)
	}
	c.say(t, sceneLinked, "videokey-dave", "more")
	require.Equal(t, http.StatusOK, c.serve(http.MethodGet, path, sceneLinked, "", map[string]string{"If-None-Match": tag}).Code)
}

// A stream that only goes by the name of its key is nobody's own: anybody can take
// that name.
func TestANameIsNoProofOfAStream(t *testing.T) {
	c := newChatScene(t)
	c.watch(sceneLinkedAdmin, "videokey-dave")
	post := c.say(t, sceneLinkedAdmin, "videokey-dave", "hello")
	c.advance(time.Hour)
	handle := c.handle("videokey-dave")
	named := func(source string) {
		current := *c.p.getSnapshot()
		current.Streams = append([]apiStream(nil), current.Streams...)
		for i := range current.Streams {
			if current.Streams[i].Handle == handle {
				current.Streams[i].LinkSource = source
			}
		}
		c.p.setSnapshot(&current)
	}
	named(linkSourceUsername)
	path := "/api/v1/stream-chat?handle=" + handle
	require.False(t, c.chatOf(t, sceneLinked, "videokey-dave").Moderate)
	require.Equal(t, chatCodeNotYours, c.code(t, c.ask(t, http.MethodDelete, path+"&id="+post.ID, sceneLinked, nil, http.StatusForbidden)))
	send := chatSendRequest{Handle: handle, Message: "as if it were mine"}
	require.Equal(t, chatCodeNotWatching, c.code(t, c.ask(t, http.MethodPost, "/api/v1/stream-chat", sceneLinked, send, http.StatusForbidden)))
	c.ask(t, http.MethodPut, "/api/v1/me/stream-chat", sceneLinked, map[string]bool{"on": false}, http.StatusOK)
	require.Len(t, c.chatOf(t, sceneLinkedAdmin, "videokey-dave").Posts, 1, "nor does their switch count for it")

	named(linkSourceManual)
	c.ask(t, http.MethodPut, "/api/v1/me/stream-chat", sceneLinked, map[string]bool{"on": true}, http.StatusOK)
	require.True(t, c.chatOf(t, sceneLinked, "videokey-dave").Moderate)
	c.ask(t, http.MethodDelete, path+"&id="+post.ID, sceneLinked, nil, http.StatusOK)
}

// A read is for who asked for it. A picture in a post is fetched by everybody who
// sees it, with their own session.
func TestAPictureIsNoReadOfAChat(t *testing.T) {
	c := newChatScene(t)
	path := "/api/v1/stream-chat?handle=" + c.handle("videokey-dave")
	for range 70 {
		require.Equal(t, http.StatusForbidden, c.accessScene.serve(http.MethodGet, path, sceneLinked, "", nil).Code)
	}
	require.Empty(t, c.p.chats().looking)
	c.ask(t, http.MethodGet, path, sceneLinked, nil, http.StatusOK)
}

// A message that was on its way when the streamer turned the chat off reaches
// nobody.
func TestNobodyIsToldOnceTheChatIsOff(t *testing.T) {
	c := newChatScene(t)
	c.chatOf(t, sceneLinkedAdmin, "videokey-dave")
	c.posting = func() {
		c.posting = nil
		c.ask(t, http.MethodPut, "/api/v1/me/stream-chat", sceneLinked, map[string]bool{"on": false}, http.StatusOK)
	}
	c.say(t, sceneLinked, "videokey-dave", "too late")
	require.Empty(t, c.hear())
}

// The streamer's switch: on until they turn it off, for their streams alone.
func TestTheStreamersSwitch(t *testing.T) {
	c := newChatScene(t)
	shows := func() map[string]bool {
		current := *c.p.getSnapshot()
		c.p.addStreamChats(&current, c.p.getConfiguration())
		chats := map[string]bool{}
		for _, stream := range current.Streams {
			chats[stream.StreamKey] = stream.Chat
		}

		return chats
	}
	word := func(userID string) *streamChatWord {
		var me meResponse
		require.NoError(t, json.Unmarshal(c.ask(t, http.MethodGet, "/api/v1/me", userID, nil, http.StatusOK), &me))

		return me.StreamChat
	}

	require.Equal(t, map[string]bool{"videokey-dave": true, "videokey-dan": true, "videokey-watts": true}, shows())
	require.Equal(t, &streamChatWord{On: true}, word(sceneLinked))
	require.Nil(t, word(sceneLetIn), "somebody without a stream has no switch")
	c.say(t, sceneLinked, "videokey-dave", "hello")

	c.ask(t, http.MethodPut, "/api/v1/me/stream-chat", sceneLetIn, map[string]bool{"on": false}, http.StatusForbidden)
	c.ask(t, http.MethodPut, "/api/v1/me/stream-chat", sceneLinked, map[string]string{}, http.StatusBadRequest)
	c.ask(t, http.MethodPut, "/api/v1/me/stream-chat", sceneLinked, map[string]bool{"on": false}, http.StatusOK)
	require.Equal(t, map[string]bool{"videokey-dave": false, "videokey-dan": true, "videokey-watts": true}, shows())
	c.p.chats().forget()
	require.False(t, shows()["videokey-dave"], "not for a moment, while it is read again")
	require.Equal(t, &streamChatWord{On: false}, word(sceneLinked))
	require.Equal(t, chatCodeOff, c.code(t, c.ask(t, http.MethodGet, "/api/v1/stream-chat?handle="+c.handle("videokey-dave"), sceneLinked, nil, http.StatusConflict)))
	require.Equal(t, chatCodeOff, c.code(t, c.ask(t, http.MethodPost, "/api/v1/stream-chat", sceneLinked, chatSendRequest{Handle: c.handle("videokey-dave"), Message: "x"}, http.StatusConflict)))

	c.ask(t, http.MethodPut, "/api/v1/me/stream-chat", sceneLinked, map[string]bool{"on": true}, http.StatusOK)
	require.Len(t, c.chatOf(t, sceneLinked, "videokey-dave").Posts, 1, "what was written before is there again")

	// The setting, for everybody.
	c.p.getConfiguration().EnableStreamChat = false
	require.Equal(t, map[string]bool{"videokey-dave": false, "videokey-dan": false, "videokey-watts": false}, shows())
	require.Nil(t, word(sceneLinked))
	c.ask(t, http.MethodPut, "/api/v1/me/stream-chat", sceneLinked, map[string]bool{"on": true}, http.StatusConflict)

	// Twitch's streams have Twitch's own.
	c.p.getConfiguration().EnableStreamChat = true
	require.False(t, c.p.chatShows(&apiStream{Source: "twitch"}, c.p.getConfiguration()))
}

// A chat that was begun on one node is there on every other at once: its readers were
// told of it, and would take an answer without it for the end of it.
func TestAChatIsThereOnEveryNodeFromItsFirstMessage(t *testing.T) {
	c := newChatScene(t)
	c.poll(true, "videokey-dave")
	c.watch(sceneLinked, "videokey-dave")
	others := []*chatScene{}
	for range 2 {
		other := newChatSceneOn(t, newAccessSceneOn(t, c.store, c.faults))
		other.poll(true, "videokey-dave")
		require.Empty(t, other.chatOf(t, sceneLinked, "videokey-dave").Room)
		others = append(others, other)
	}

	first := c.say(t, sceneLinked, "videokey-dave", "hello")
	for _, other := range others {
		other.channels, other.posts, other.reactions, other.order = c.channels, c.posts, c.reactions, c.order
	}
	there := others[0].chatOf(t, sceneLinked, "videokey-dave")
	require.Equal(t, c.chatOf(t, sceneLinked, "videokey-dave").Room, there.Room)
	require.Len(t, there.Posts, 1)
	others[1].ask(t, http.MethodPut, "/api/v1/stream-chat", sceneLinked,
		map[string]string{"handle": c.handle("videokey-dave"), "id": first.ID, "message": "hello, all"}, http.StatusOK)
}

// Wherever a streamer turns their chat off, nobody gets it after that, whoever asks
// first and whatever else happens to the document meanwhile.
func TestAChatThatIsOffIsOffForWhoeverAsksFirst(t *testing.T) {
	key := "videokey-dave"
	turn := func(c *chatScene, on bool) int {
		raw, err := json.Marshal(map[string]bool{"on": on})
		require.NoError(t, err)

		return c.serve(http.MethodPut, "/api/v1/me/stream-chat", sceneLinked, string(raw), nil).Code
	}
	for how, off := range map[string]func(c *chatScene){
		"on another node": func(c *chatScene) {
			require.Equal(t, http.StatusOK, turn(newChatSceneOn(t, newAccessSceneOn(t, c.store, c.faults)), false))
			c.advance(chatReadTTL)
		},
		"another change meanwhile": func(c *chatScene) {
			reads := 0
			c.faults.setOnRead(func(key string) {
				if key == kvStreamChats {
					if reads++; reads == 2 {
						c.p.chats().forget()
					}
				}
			})
			require.Equal(t, http.StatusOK, turn(c, false))
			c.faults.setOnRead(nil)
			require.False(t, c.p.chatShows(&c.p.decorate([]bbStream{rawLive(key)}, c.p.getConfiguration())[0], c.p.getConfiguration()))
		},
		"written, and then not read": func(c *chatScene) {
			reads := 0
			c.faults.setOnRead(func(key string) {
				if key == kvStreamChats {
					reads++
					c.faults.readFails[key] = reads == 2
				}
			})
			require.Equal(t, http.StatusServiceUnavailable, turn(c, false))
			c.faults.setOnRead(nil)
			c.faults.healRead(kvStreamChats)
		},
	} {
		for _, writes := range []bool{false, true} {
			c := newChatScene(t)
			c.say(t, sceneLinked, key, "hello")
			c.chatOf(t, sceneLetIn, key)
			off(c)
			if writes {
				c.ask(t, http.MethodPost, "/api/v1/stream-chat", sceneLinked, chatSendRequest{Handle: c.handle(key), Message: "x"}, http.StatusConflict)
			} else {
				c.ask(t, http.MethodGet, "/api/v1/stream-chat?handle="+c.handle(key), sceneLetIn, nil, http.StatusConflict)
			}
			require.Len(t, c.posts, 1, how)
		}
	}
}

// A stream that drops for a moment keeps its chat; one that is gone for three
// minutes has ended, and its chat is removed.
func TestAChatEndsWithItsStream(t *testing.T) {
	c := newChatScene(t)
	c.say(t, sceneLinked, "videokey-dave", "hello")
	room := c.doc(t).Rooms[c.handle("videokey-dave")]
	c.poll(true, "videokey-dave")

	wait := func(total time.Duration, whole bool, keys ...string) {
		for passed := time.Duration(0); passed < total; passed += 10 * time.Second {
			c.advance(10 * time.Second)
			c.poll(whole, keys...)
		}
		c.settle()
	}

	wait(150*time.Second, true)
	require.Contains(t, c.doc(t).Rooms, room.Handle, "gone for two and a half minutes")
	wait(10*time.Second, true, "videokey-dave")
	wait(150*time.Second, true)
	require.Equal(t, room.Word, c.doc(t).Rooms[room.Handle].Word, "back, and gone again: the count starts afresh")

	// An outage is nobody's end, nor is the first list after one.
	wait(10*time.Second, true, "videokey-dave")
	wait(20*time.Minute, false)
	c.advance(20 * time.Minute)
	c.poll(true)
	require.Contains(t, c.doc(t).Rooms, room.Handle)
	require.Empty(t, c.removed)
	wait(10*time.Second, true, "videokey-dave")

	wait(200*time.Second, true)
	require.Empty(t, c.doc(t).Rooms)
	wait(20*time.Second, true)
	require.Len(t, c.removed, 1)
	require.Equal(t, room.ChannelID, c.removed[0].ChannelID)
	require.Equal(t, room.Name, c.removed[0].Name)
	require.Empty(t, c.doc(t).Ended, "nothing of it is kept")
	wait(time.Minute, true)
	require.Len(t, c.removed, 1, "once")
}

// While nothing can be read, a day.
func TestAChatEndsWhenNothingIsHeardForADay(t *testing.T) {
	c := newChatScene(t)
	c.say(t, sceneLinked, "videokey-dave", "hello")
	for range 23 * 60 {
		c.advance(time.Minute)
		c.poll(false)
	}
	require.Len(t, c.doc(t).Rooms, 1)
	for range 62 {
		c.advance(time.Minute)
		c.poll(false)
	}
	require.Empty(t, c.doc(t).Rooms)
}

// A 24/7 channel never ends, so its chat goes when nobody is watching it.
func TestAChannelsChatEndsWithItsAudience(t *testing.T) {
	c := newChatScene(t)
	c.watch(sceneLinked, "videokey-watts")
	c.say(t, sceneLinked, "videokey-watts", "nice music")
	channel := apiStream{Handle: c.handle("videokey-watts"), AlwaysOn: true, Viewers: 1}
	look := func(viewers int, minutes int) {
		channel.Viewers = viewers
		for range minutes {
			c.advance(time.Minute)
			c.p.followChats([]apiStream{channel}, c.p.chats().now(), true, true)
		}
	}
	look(1, 60)
	require.Len(t, c.doc(t).Rooms, 1)
	look(0, 5)
	require.Empty(t, c.doc(t).Rooms)
}

// A removal that failed is tried again, later and later, after a restart too.
func TestARemovalIsTriedAgain(t *testing.T) {
	c := newChatScene(t)
	c.say(t, sceneLinked, "videokey-dave", "hello")
	require.NoError(t, c.p.endChat(c.doc(t).Rooms[c.handle("videokey-dave")]))
	c.advance(chatRemoveAfter)
	c.refuse["remove"] = true
	look := func() {
		c.poll(true)
		c.settle()
	}
	look()
	require.Len(t, c.doc(t).Ended, 1)

	c.lock.Lock()
	c.refuse["remove"] = false
	c.lock.Unlock()
	look()
	require.Empty(t, c.removed, "not at once")
	c.advance(chatRetryFirst)
	look()
	require.Len(t, c.removed, 1)
	require.Empty(t, c.doc(t).Ended)

	// Another node, or this one after a restart, finds it in the document.
	c.say(t, sceneLinked, "videokey-dave", "again")
	require.NoError(t, c.p.endChat(c.doc(t).Rooms[c.handle("videokey-dave")]))
	c.advance(chatRemoveAfter)
	next := newChatSceneOn(t, newAccessSceneOn(t, c.store, c.faults))
	next.settle()
	next.now = c.now
	next.poll(true)
	next.settle()
	require.Len(t, next.removed, 1)
}

// A channel written down and not made, or made and its id not written down, is
// neither lost nor made twice.
func TestAChatThatWasInterruptedWhileBeingMade(t *testing.T) {
	c := newChatScene(t)
	handle := c.handle("videokey-dave")
	name := chatNamePrefix + model.NewId()
	c.faults.lock.Lock()
	c.store[kvStreamChats] = []byte(`{"v":1,"rooms":{"` + handle + `":{"handle":"` + handle + `","word":"w","name":"` + name + `","creatorId":"` + c.p.getBotUserID() + `","at":1}}}`)
	c.faults.lock.Unlock()
	c.p.chats().forget()
	made := &model.Channel{Id: model.NewId(), Name: name, Type: model.ChannelTypePrivate}
	c.channels[made.Id] = made

	c.say(t, sceneLinked, "videokey-dave", "hello")
	require.Len(t, c.channels, 1)
	require.Equal(t, made.Id, c.doc(t).Rooms[handle].ChannelID)

	// Mattermost refuses to make one: what was written down is put away, and
	// the next message starts afresh.
	c.refuse["CreateChannel"] = true
	c.watch(sceneLinkedAdmin, "videokey-dan")
	send := chatSendRequest{Handle: c.handle("videokey-dan"), Message: "x"}
	require.Equal(t, accessCodeStore, c.code(t, c.ask(t, http.MethodPost, "/api/v1/stream-chat", sceneLinkedAdmin, send, http.StatusServiceUnavailable)))
	require.NotContains(t, c.doc(t).Rooms, send.Handle)
	require.Len(t, c.doc(t).Ended, 2, "it is tried once more before the writer is told")
	c.refuse["CreateChannel"] = false
	c.ask(t, http.MethodPost, "/api/v1/stream-chat", sceneLinkedAdmin, send, http.StatusCreated)
}

// What is removed is the channel that was made, and no other, whatever the
// document says.
func TestOnlyTheChannelThatWasMadeIsRemoved(t *testing.T) {
	c := newChatScene(t)
	c.p.chats().removal.remove = nil
	room := chatRoom{Handle: "h", Word: "w", ChannelID: model.NewId(), Name: chatNamePrefix + model.NewId(), CreatorID: c.p.getBotUserID(), EndedAt: 1}
	ours := model.Channel{Id: room.ChannelID, Name: room.Name, Type: model.ChannelTypePrivate, CreatorId: room.CreatorID}

	current := ours
	c.api.On("GetChannel", mock.Anything).Return(func(string) (*model.Channel, *model.AppError) {
		if current.Id == "" {
			return nil, chatMissing("GetChannel")
		}

		return current.DeepCopy(), nil
	})
	archived := 0
	c.api.On("DeleteChannel", mock.Anything).Return(func(id string) *model.AppError {
		require.Equal(t, room.ChannelID, id)
		archived++

		return nil
	})

	for name, change := range map[string]func(*model.Channel){
		"another name":    func(channel *model.Channel) { channel.Name = "town-square" },
		"a message":       func(channel *model.Channel) { channel.Type = model.ChannelTypeDirect },
		"somebody else's": func(channel *model.Channel) { channel.CreatorId = sceneLinked },
		"another id":      func(channel *model.Channel) { channel.Id = model.NewId() },
	} {
		current = ours
		change(&current)
		require.ErrorIs(t, c.p.removeChat(t.Context(), room), errChatNotOurs, name)
	}
	require.Zero(t, archived, "not even archived")

	// The right one is archived first. This plugin has no database here.
	current = ours
	require.ErrorIs(t, c.p.removeChat(t.Context(), room), errNoDriver)
	require.Equal(t, 1, archived)
	// So is one that an admin made public meanwhile.
	current.Type = model.ChannelTypeOpen
	require.ErrorIs(t, c.p.removeChat(t.Context(), room), errNoDriver)
	require.Equal(t, 2, archived)
	current = ours

	// One that was never made is nothing to remove.
	unmade := room
	unmade.ChannelID = ""
	require.NoError(t, c.p.removeChat(t.Context(), unmade))

	// And one that turns out to be something else is left as it is, and looked at
	// again later: its name may be given back.
	current.Name = "town-square"
	require.NoError(t, c.p.changeChats(func(doc *chatDoc) (bool, error) {
		doc.Ended = append(doc.Ended, room)
		return true, nil
	}))
	c.p.removeChats(t.Context(), c.now)
	require.Len(t, c.doc(t).Ended, 1)
	require.Equal(t, 2, archived)
	require.Equal(t, c.now.Add(chatRetryMost), c.p.chats().removal.again[room.Word])
}

// A message that Mattermost is still saving when its chat is to be removed is in
// it by then, and goes with it.
func TestAChatIsNotRemovedWhileSomethingIsWrittenInIt(t *testing.T) {
	c := newChatScene(t)
	look := func() int {
		c.advance(chatRemoveAfter)
		c.poll(true)
		c.settle()
		c.lock.Lock()
		defer c.lock.Unlock()

		return len(c.removed)
	}
	c.posting = func() {
		c.posting = nil
		require.NoError(t, c.p.endChat(c.doc(t).Rooms[c.handle("videokey-dave")]))
		require.Zero(t, look())
	}
	c.say(t, sceneLinked, "videokey-dave", "a moment before the end")
	require.Equal(t, 1, look())
	require.Empty(t, c.p.chats().busy)
}

// A stream that began anew while nobody was looking is another one, and has
// nothing of what was said in the last.
func TestTheNextStreamHasNothingOfTheLast(t *testing.T) {
	c := newChatScene(t)
	handle := c.handle("videokey-dave")
	begun := func(at time.Time) []apiStream {
		return []apiStream{{Handle: handle, StreamStart: at.UTC().Format(time.RFC3339Nano)}}
	}
	has := func() bool {
		_, found := c.doc(t).Rooms[handle]
		return found
	}
	// As after a start of the plugin: nothing is known but what is written down.
	restart := func() {
		s := c.p.chats()
		s.lock.Lock()
		defer s.lock.Unlock()
		s.away, s.polled = map[string]chatAway{}, false
	}

	// An hour of quiet, a drop of a minute, and then the plugin is off for long.
	c.say(t, sceneLinked, "videokey-dave", "hello")
	first := c.now.Add(-time.Hour)
	for range 60 {
		c.advance(time.Minute)
		c.p.followChats(begun(first), c.now, true, true)
	}
	c.advance(time.Minute)
	c.p.followChats(begun(c.now), c.now, true, true)
	require.True(t, has())
	second := c.now
	restart()
	c.advance(10 * time.Hour)
	c.p.followChats(begun(second), c.now, true, true)
	require.True(t, has(), "the same stream as before, however long the plugin was off")

	// Broadcast Box and the plugin start again together, and nobody has written
	// for hours. Broadcast Box's clock is ahead.
	restart()
	c.advance(2 * time.Minute)
	c.p.followChats(begun(c.now.Add(time.Hour)), c.now, true, true)
	require.True(t, has())

	// Lists that break off, but have the stream each time, say that it is there.
	last := c.now.Add(time.Hour)
	for range 30 {
		c.advance(time.Minute)
		c.p.followChats(begun(last), c.now, true, false)
	}
	c.p.followChats(begun(c.now), c.now, true, true)
	require.True(t, has())

	// The evening after, and the store fails at the first look.
	restart()
	c.advance(20 * time.Hour)
	third := c.now.Add(-time.Minute)
	c.faults.failWrite(kvStreamChats)
	c.p.followChats(begun(third), c.now, true, true)
	require.True(t, has())
	c.faults.healWrite(kvStreamChats)
	c.advance(10 * time.Second)
	c.p.followChats(begun(third), c.now, true, true)
	require.False(t, has())
	require.Len(t, c.doc(t).Ended, 1)

	// The same while Broadcast Box did not answer, and the plugin was there.
	c.say(t, sceneLinked, "videokey-dave", "hello again")
	c.p.followChats(begun(c.now), c.now, true, true)
	for range 30 {
		c.advance(time.Minute)
		c.p.followChats(nil, c.now, true, false)
	}
	c.p.followChats(begun(c.now.Add(-5*time.Minute)), c.now, true, true)
	require.False(t, has())
}

// A list that is read seldom has seen a stream later than is written down.
func TestAShortDropKeepsTheChatHoweverSeldomTheListIsRead(t *testing.T) {
	for _, every := range []time.Duration{15 * time.Second, 45 * time.Second, 2 * time.Minute, 5 * time.Minute} {
		c := newChatScene(t)
		c.p.getConfiguration().PollIntervalSeconds = int(every / time.Second)
		handle := c.handle("videokey-dave")
		c.say(t, sceneLinked, "videokey-dave", "hello")
		start := c.now.Add(-time.Hour)
		for _, gone := range []time.Duration{5 * time.Second, 2*time.Minute + 30*time.Second} {
			for range 7 {
				c.advance(every)
				c.p.followChats([]apiStream{{Handle: handle, StreamStart: start.UTC().Format(time.RFC3339Nano)}}, c.now, true, true)
			}
			// It goes just before a look, and is back right after another.
			back := c.now.Add(every - time.Second + gone)
			for c.now.Before(back) {
				c.advance(every)
				if c.now.Before(back) {
					c.p.followChats(nil, c.now, true, true)
				}
			}
			start = back
			c.p.followChats([]apiStream{{Handle: handle, StreamStart: start.UTC().Format(time.RFC3339Nano)}}, c.now, true, true)
			require.Len(t, c.doc(t).Rooms, 1, "%s and %s", every, gone)
		}
	}
}

// A 24/7 channel's goes as soon as the list can say it, also when that is seldom read.
func TestAChannelsChatEndsInTimeHoweverSeldomTheListIsRead(t *testing.T) {
	c := newChatScene(t)
	c.p.getConfiguration().PollIntervalSeconds = 300
	handle := c.handle("videokey-dave")
	c.say(t, sceneLinked, "videokey-dave", "hello")
	for i, viewers := range []int{1, 1, 0, 0} {
		require.Len(t, c.doc(t).Rooms, 1, i)
		c.advance(5 * time.Minute)
		c.p.followChats([]apiStream{{Handle: handle, AlwaysOn: true, Viewers: viewers}}, c.now, true, true)
	}
	require.Empty(t, c.doc(t).Rooms)
}

// The last stream's chat may still be there when the next one's people come: before
// the first look at the list, and after one that the store did not answer.
func TestNobodyGetsTheLastStreamsChatMeanwhile(t *testing.T) {
	for _, always := range []bool{false, true} {
		c := newChatScene(t)
		key := "videokey-dave"
		old := c.say(t, sceneLinked, key, "yesterday")
		c.p.followChats([]apiStream{{Handle: c.handle(key), StreamStart: c.now.Add(-time.Hour).UTC().Format(time.RFC3339Nano), AlwaysOn: always, Viewers: 1}}, c.now, true, true)
		c.advance(20 * time.Hour)

		current := *c.p.getSnapshot()
		current.Streams = slices.Clone(current.Streams)
		var stream *apiStream
		for i := range current.Streams {
			if current.Streams[i].StreamKey == key {
				stream = &current.Streams[i]
			}
		}
		stream.AlwaysOn, stream.StreamStart = always, c.now.Add(-time.Minute).UTC().Format(time.RFC3339Nano)
		if always {
			stream.StreamStart = ""
		}
		c.p.setSnapshot(&current)

		require.Empty(t, c.chatOf(t, sceneLetIn, key).Posts)
		c.ask(t, http.MethodPut, "/api/v1/stream-chat", sceneLinked, chatEditRequest{Handle: c.handle(key), ID: old.ID, Message: "today"}, http.StatusNotFound)
		if always {
			// Nobody has come yet at the first look.
			c.p.followChats(current.Streams, c.now, true, true)
			require.Empty(t, c.doc(t).Rooms)
		}
		c.say(t, sceneLinked, key, "today")
		c.p.followChats(current.Streams, c.now, true, true)
		chat := c.chatOf(t, sceneLetIn, key)
		require.Len(t, chat.Posts, 1)
		require.Equal(t, "today", chat.Posts[0].Message)
		require.Len(t, c.doc(t).Ended, 1)
	}
}

// A 24/7 channel goes on while the plugin is off, and nobody knows who watches.
func TestAChannelsChatEndsWhileThePluginIsOff(t *testing.T) {
	c := newChatScene(t)
	handle := c.handle("videokey-dave")
	c.say(t, sceneLinked, "videokey-dave", "hello")
	start := c.now.Add(-time.Hour).UTC().Format(time.RFC3339Nano)
	watched := []apiStream{{Handle: handle, StreamStart: start, AlwaysOn: true, Viewers: 1}}

	for range 90 {
		c.advance(time.Minute)
		c.p.followChats(watched, c.now, true, true)
	}
	c.advance(10 * time.Minute)
	c.p.followChats(watched, c.now, true, true)
	require.Len(t, c.doc(t).Rooms, 1)

	c.advance(20 * time.Hour)
	c.p.followChats(watched, c.now, true, true)
	require.Empty(t, c.doc(t).Rooms)
}

// channelScene is a chat scene whose 24/7 channel has its chat deleted every 24
// hours, at three in the morning. It is eight in the evening there.
func channelScene(t *testing.T) (*chatScene, func(time.Duration, int)) {
	t.Helper()

	c := newChatScene(t)
	cfg := c.p.getConfiguration()
	cfg.AlwaysOnChatDaily, cfg.HistoryHour, cfg.HistoryZone = true, 3, "UTC"
	c.watch(sceneLetIn, "videokey-watts")

	// The list as it is read for this long, with so many people watching.
	return c, func(total time.Duration, viewers int) {
		for passed := time.Duration(0); passed < total; passed += time.Minute {
			c.advance(time.Minute)
			c.p.followChats([]apiStream{{Handle: c.handle("videokey-watts"), AlwaysOn: true, Viewers: viewers}}, c.p.chats().now(), true, true)
		}
		c.settle()
	}
}

// Where an admin has it so, the chat of a 24/7 channel stays while nobody watches,
// and is deleted once a day whoever does.
func TestAChannelsChatIsDeletedEveryDay(t *testing.T) {
	const key = "videokey-watts"
	c, look := channelScene(t)
	c.say(t, sceneLetIn, key, "nice music")
	room := c.doc(t).Rooms[c.handle(key)]

	look(3*time.Hour, 0)
	look(4*time.Hour-time.Minute, 2)
	require.Equal(t, room.Word, c.doc(t).Rooms[c.handle(key)].Word, "a minute to three")
	require.Empty(t, c.removed)
	chat := c.chatOf(t, sceneLetIn, key)
	require.Len(t, chat.Posts, 1)
	require.Equal(t, time.Date(2026, 10, 6, 3, 0, 0, 0, time.UTC).UnixMilli(), chat.Clears)
	c.hear()

	look(time.Minute, 2)
	require.Empty(t, c.doc(t).Rooms)
	require.Equal(t, []chatTold{{to: sceneLetIn, what: map[string]any{
		"handle": c.handle(key), "room": "", "deleted": room.Word, "clears": time.Date(2026, 10, 7, 3, 0, 0, 0, time.UTC).UnixMilli(),
	}}}, c.hear(), "whoever looks is told at once")
	chat = c.chatOf(t, sceneLetIn, key)
	require.Empty(t, chat.Room)
	require.Empty(t, chat.Posts)
	require.Equal(t, time.Date(2026, 10, 7, 3, 0, 0, 0, time.UTC).UnixMilli(), chat.Clears)

	look(time.Minute, 2)
	require.Len(t, c.removed, 1)
	require.Equal(t, room.ChannelID, c.removed[0].ChannelID)
	require.Empty(t, c.doc(t).Ended)

	// And so the next day, with what is written from now on.
	c.watch(sceneLetIn, key)
	c.say(t, sceneLetIn, key, "good morning")
	require.NotEqual(t, room.ChannelID, c.doc(t).Rooms[c.handle(key)].ChannelID)
	look(23*time.Hour+50*time.Minute, 1)
	require.Len(t, c.removed, 1)
	look(9*time.Minute, 1)
	require.Empty(t, c.doc(t).Rooms)
	look(time.Minute, 1)
	require.Len(t, c.removed, 2)
}

// From three o'clock on nobody gets yesterday's chat, also before the next look at
// the list, which may be minutes away.
func TestNobodyGetsYesterdaysChatOfAChannel(t *testing.T) {
	const key = "videokey-watts"
	c, look := channelScene(t)
	old := c.say(t, sceneLetIn, key, "yesterday")
	c.ask(t, http.MethodPost, "/api/v1/stream-chat/reaction", sceneLetIn, chatReactionRequest{Handle: c.handle(key), ID: old.ID, EmojiName: "tada", On: true}, http.StatusOK)
	c.advance(7*time.Hour - time.Second)
	c.watch(sceneLetIn, key)
	require.Len(t, c.chatOf(t, sceneLetIn, key).Posts, 1)
	c.advance(time.Second)

	require.Empty(t, c.chatOf(t, sceneLetIn, key).Posts)
	c.ask(t, http.MethodPut, "/api/v1/stream-chat", sceneLetIn, chatEditRequest{Handle: c.handle(key), ID: old.ID, Message: "x"}, http.StatusNotFound)
	c.ask(t, http.MethodPost, "/api/v1/stream-chat/reaction", sceneLetIn, chatReactionRequest{Handle: c.handle(key), ID: old.ID, EmojiName: "tada", On: true}, http.StatusNotFound)
	c.say(t, sceneLetIn, key, "today")
	look(2*time.Minute, 1)
	chat := c.chatOf(t, sceneLetIn, key)
	require.Len(t, chat.Posts, 1)
	require.Equal(t, "today", chat.Posts[0].Message)
	require.Len(t, c.removed, 1)
}

// What was on its way at three goes with the day before, and nobody is told of it
// as if it stayed. A new message is in the new chat.
func TestWhatIsWrittenAcrossTheHour(t *testing.T) {
	const key = "videokey-watts"
	across := func() (*chatScene, func(time.Duration, int), chatPost, chatRoom) {
		c, look := channelScene(t)
		old := c.say(t, sceneLetIn, key, "yesterday")
		room := c.doc(t).Rooms[c.handle(key)]
		look(7*time.Hour-time.Minute, 1)
		c.watch(sceneLetIn, key)
		c.chatOf(t, sceneLetIn, key)
		c.hear()
		c.posting = func() {
			c.posting = nil
			look(time.Minute, 1)
		}

		return c, look, old, room
	}

	c, look, _, room := across()
	said := c.say(t, sceneLetIn, key, "good morning")
	chat := c.chatOf(t, sceneLetIn, key)
	require.Len(t, chat.Posts, 1)
	require.Equal(t, said.ID, chat.Posts[0].ID)
	require.NotEqual(t, room.Word, chat.Room)
	told := c.hear()
	require.Len(t, told, 2)
	require.Equal(t, room.Word, told[0].what["deleted"])
	require.Equal(t, chat.Room, told[1].what["room"])
	look(2*time.Minute, 1)
	require.Len(t, c.removed, 1)
	require.Equal(t, room.ChannelID, c.removed[0].ChannelID)

	c, _, old, _ := across()
	c.ask(t, http.MethodPut, "/api/v1/stream-chat", sceneLetIn, chatEditRequest{Handle: c.handle(key), ID: old.ID, Message: "changed"}, http.StatusNotFound)
	require.Len(t, c.hear(), 1, "that the chat is gone, and no more")
	c, _, old, _ = across()
	c.ask(t, http.MethodPost, "/api/v1/stream-chat/reaction", sceneLetIn, chatReactionRequest{Handle: c.handle(key), ID: old.ID, EmojiName: "tada", On: true}, http.StatusNotFound)
	require.Len(t, c.hear(), 1)

	// Somebody begins the next chat before the next look at the list. They hear that the
	// last one is over first, and no more of it from that look.
	c, look, _, room = across()
	c.posting = nil
	c.advance(time.Minute)
	stale, err := c.p.chatDocument(0)
	require.NoError(t, err)
	c.say(t, sceneLetIn, key, "good morning")
	told = c.hear()
	require.Len(t, told, 2)
	require.Equal(t, []any{"", room.Word}, []any{told[0].what["room"], told[0].what["deleted"]})
	require.NotZero(t, told[0].what["clears"])
	require.NotNil(t, told[1].what["post"])
	s := c.p.chats()
	s.lock.Lock()
	s.doc, s.read = stale, s.now()
	s.lock.Unlock()
	c.advance(-time.Minute)
	look(time.Minute, 1)
	require.Empty(t, c.hear())
	require.Len(t, c.chatOf(t, sceneLetIn, key).Posts, 1)

	// Somebody who writes while that look is at it waits until everybody has been told.
	c, look, _, room = across()
	c.posting = nil
	s = c.p.chats()
	wrote, now := make(chan struct{}), s.now
	var begun atomic.Bool
	s.now = func() time.Time {
		// The list was written just now, without the old chat, and nobody has been told.
		s.lock.Lock()
		written := s.doc == nil
		s.lock.Unlock()
		if written && begun.CompareAndSwap(false, true) {
			go func() {
				defer close(wrote)
				c.say(t, sceneLetIn, key, "good morning")
			}()
			select {
			case <-wrote:
			case <-time.After(200 * time.Millisecond):
			}
		}

		return now()
	}
	look(time.Minute, 1)
	<-wrote
	told = c.hear()
	require.Len(t, told, 2)
	require.Equal(t, room.Word, told[0].what["deleted"])
	require.NotNil(t, told[1].what["post"])
}

// The switch is for 24/7 channels alone, and it moves nothing else.
func TestDeletingEveryDayIsForChannelsOnly(t *testing.T) {
	c, look := channelScene(t)
	c.say(t, sceneLinked, "videokey-dave", "hello")
	require.Zero(t, c.chatOf(t, sceneLinked, "videokey-dave").Clears)
	for range 12 * 60 {
		c.advance(time.Minute)
		c.p.followChats([]apiStream{{Handle: c.handle("videokey-dave")}}, c.now, true, true)
	}
	require.Len(t, c.doc(t).Rooms, 1)
	require.Len(t, c.chatOf(t, sceneLinked, "videokey-dave").Posts, 1)
	c.poll(true)
	c.advance(4 * time.Minute)
	for range 4 {
		c.advance(time.Minute)
		c.poll(true)
	}
	require.Empty(t, c.doc(t).Rooms)

	// A channel that is off the air has ended like any other stream.
	c.watch(sceneLetIn, "videokey-watts")
	c.say(t, sceneLetIn, "videokey-watts", "hello")
	look(time.Minute, 1)
	for range 4 {
		c.advance(time.Minute)
		c.poll(true)
	}
	require.Empty(t, c.doc(t).Rooms)

	// Switched off, the chat goes with its audience again.
	c.watch(sceneLetIn, "videokey-watts")
	c.say(t, sceneLetIn, "videokey-watts", "hello")
	look(30*time.Minute, 0)
	require.Len(t, c.doc(t).Rooms, 1)
	c.p.getConfiguration().AlwaysOnChatDaily = false
	require.Zero(t, c.chatOf(t, sceneLetIn, "videokey-watts").Clears)
	look(2*time.Minute, 0)
	require.Len(t, c.doc(t).Rooms, 1)
	look(2*time.Minute, 0)
	require.Empty(t, c.doc(t).Rooms)
}

// A stop of the plugin is no reason to delete it either, unless three o'clock went by.
func TestAChannelsChatOutlivesAStopUntilTheNight(t *testing.T) {
	const key = "videokey-watts"
	for off, left := range map[time.Duration]int{6 * time.Hour: 1, 7 * time.Hour: 0, 50 * time.Hour: 0} {
		c, look := channelScene(t)
		c.say(t, sceneLetIn, key, "hello")
		look(time.Minute, 0)
		c.advance(off - 2*time.Minute)
		look(time.Minute, 0)
		require.Len(t, c.doc(t).Rooms, left, off)
	}

	// Switched on, it takes at once what is older than last night.
	c, look := channelScene(t)
	c.p.getConfiguration().AlwaysOnChatDaily = false
	c.say(t, sceneLetIn, key, "hello")
	look(20*time.Hour, 1)
	require.Len(t, c.doc(t).Rooms, 1)
	c.p.getConfiguration().AlwaysOnChatDaily = true
	look(time.Minute, 1)
	require.Empty(t, c.doc(t).Rooms)

	// One that was made by a clock that was ahead goes the next night all the same.
	for _, ahead := range []time.Duration{20 * time.Hour, 72 * time.Hour} {
		c, look = channelScene(t)
		c.advance(ahead)
		c.watch(sceneLetIn, key)
		c.say(t, sceneLetIn, key, "hello")
		c.advance(-ahead)
		look(7*time.Hour-time.Minute, 1)
		require.Len(t, c.doc(t).Rooms, 1)
		look(time.Minute, 1)
		require.Empty(t, c.doc(t).Rooms, ahead)
	}
}

// That the chat stays does not say that anybody watches: who was there when the
// plugin started is as little known as before, and only until the channel was alone.
func TestAChannelNobodyWatchesTakesNoWordsFromOutside(t *testing.T) {
	const key = "videokey-watts"
	for _, daily := range []bool{false, true} {
		for viewers, want := range map[int]int{1: http.StatusCreated, 0: http.StatusForbidden} {
			c, look := channelScene(t)
			c.p.getConfiguration().AlwaysOnChatDaily = daily
			s := c.p.chats()
			s.polled = false
			look(time.Minute, viewers)
			c.ask(t, http.MethodPost, "/api/v1/stream-chat", sceneLinkedAdmin, chatSendRequest{Handle: c.handle(key), Message: "x"}, want)
			look(time.Minute, 0)
			c.ask(t, http.MethodPost, "/api/v1/stream-chat", sceneLinkedAdmin, chatSendRequest{Handle: c.handle(key), Message: "x"}, http.StatusForbidden)
		}
	}
}

func TestTheNightsAroundNow(t *testing.T) {
	for _, one := range []struct {
		zone            string
		hour            int
		now, last, next string
	}{
		{"UTC", 3, "2026-10-05T20:00:00Z", "2026-10-05T03:00:00Z", "2026-10-06T03:00:00Z"},
		{"UTC", 3, "2026-10-06T02:59:59Z", "2026-10-05T03:00:00Z", "2026-10-06T03:00:00Z"},
		{"UTC", 3, "2026-10-06T03:00:00Z", "2026-10-06T03:00:00Z", "2026-10-07T03:00:00Z"},
		{"UTC", 0, "2026-12-31T23:59:59Z", "2026-12-31T00:00:00Z", "2027-01-01T00:00:00Z"},
		{"UTC", 99, "2026-10-05T20:00:00Z", "2026-10-05T03:00:00Z", "2026-10-06T03:00:00Z"},
		{"America/Chicago", 3, "2026-10-06T02:00:00Z", "2026-10-05T08:00:00Z", "2026-10-06T08:00:00Z"},
		{"Asia/Tokyo", 3, "2026-10-05T20:00:00Z", "2026-10-05T18:00:00Z", "2026-10-06T18:00:00Z"},
		// The nights with an hour less and one more.
		{"Europe/Berlin", 3, "2026-03-28T12:00:00Z", "2026-03-28T02:00:00Z", "2026-03-29T01:00:00Z"},
		{"Europe/Berlin", 3, "2026-10-24T12:00:00Z", "2026-10-24T01:00:00Z", "2026-10-25T02:00:00Z"},
		// A midnight that isn't there: the clocks go from 23:59 to 01:00.
		{"Atlantic/Azores", 0, "2026-03-29T00:30:00Z", "2026-03-29T00:00:00Z", "2026-03-30T00:00:00Z"},
		{"America/Havana", 0, "2026-03-08T04:30:00Z", "2026-03-08T04:00:00Z", "2026-03-09T04:00:00Z"},
	} {
		cfg := &configuration{HistoryHour: one.hour, HistoryZone: one.zone}
		now, err := time.Parse(time.RFC3339, one.now)
		require.NoError(t, err)
		last, next := cfg.nightsAround(now)
		require.Equal(t, one.last, last.UTC().Format(time.RFC3339), one)
		require.Equal(t, one.next, next.UTC().Format(time.RFC3339), one)
	}

	// Whatever the zone does to its clocks, they never lie more than a day and an
	// hour apart, and now is between them.
	for _, zone := range []string{"America/New_York", "Europe/London", "Australia/Lord_Howe", "America/Sao_Paulo", "Atlantic/Azores", "America/Havana", "America/Santiago"} {
		for hour := range 24 {
			cfg := &configuration{HistoryHour: hour, HistoryZone: zone}
			for now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC); now.Year() == 2026; now = now.Add(41 * time.Minute) {
				last, next := cfg.nightsAround(now)
				require.False(t, last.After(now), "%s %d %s", zone, hour, now)
				require.True(t, next.After(now), "%s %d %s", zone, hour, now)
				require.LessOrEqual(t, next.Sub(last), 25*time.Hour, "%s %d %s", zone, hour, now)
				require.GreaterOrEqual(t, next.Sub(last), 23*time.Hour, "%s %d %s", zone, hour, now)
			}
		}
	}
}

// What is written down of when a stream was there costs one write a minute.
func TestThatAStreamIsThereIsWrittenDownOnceAMinute(t *testing.T) {
	c := newChatScene(t)
	c.say(t, sceneLinked, "videokey-dave", "hello")
	on := []apiStream{{Handle: c.handle("videokey-dave"), StreamStart: c.doc(t).Rooms[c.handle("videokey-dave")].Start}}
	writes, kept := 0, c.doc(t).Rooms[c.handle("videokey-dave")].Seen
	for range 120 {
		c.advance(5 * time.Second)
		c.p.followChats(on, c.now, true, true)
		if seen := c.doc(t).Rooms[c.handle("videokey-dave")].Seen; seen != kept {
			writes, kept = writes+1, seen
		}
	}
	require.Equal(t, 10, writes)
	require.Equal(t, c.now.UnixMilli(), kept)

	// A clock that was far ahead and is right again.
	c.advance(-5 * time.Hour)
	c.p.followChats(on, c.now, true, true)
	require.Equal(t, c.now.UnixMilli(), c.doc(t).Rooms[c.handle("videokey-dave")].Seen)
}

// A list of chats that can't be read is kept: it names what is to be removed.
func TestAListOfChatsThatCannotBeReadIsKept(t *testing.T) {
	c := newChatScene(t)
	c.say(t, sceneLinked, "videokey-dave", "hello")
	c.faults.lock.Lock()
	kept := c.store[kvStreamChats]
	c.store[kvStreamChats] = []byte(`{"v":99}`)
	c.faults.lock.Unlock()
	c.p.chats().forget()

	path := "/api/v1/stream-chat?handle=" + c.handle("videokey-dave")
	require.Equal(t, accessCodeStore, c.code(t, c.ask(t, http.MethodGet, path, sceneLinked, nil, http.StatusServiceUnavailable)))
	send := chatSendRequest{Handle: c.handle("videokey-dave"), Message: "x"}
	c.ask(t, http.MethodPost, "/api/v1/stream-chat", sceneLinked, send, http.StatusServiceUnavailable)
	c.faults.lock.Lock()
	require.Equal(t, `{"v":99}`, string(c.store[kvStreamChats]))
	c.store[kvStreamChats] = kept
	c.faults.lock.Unlock()
	require.Len(t, c.chatOf(t, sceneLinked, "videokey-dave").Posts, 1)
}

// The statements that remove begin with the channel's own row, by everything
// that is known of it, and reach only what hangs on that.
func TestTheStatementsThatRemoveAChat(t *testing.T) {
	store := &purgeSQL{have: map[string]bool{"Reactions": true, "ChannelMembers": true, "PropertyValues": true}}
	room := chatRoom{ChannelID: "cccccccccccccccccccccccccc", Name: "stream-chat-nnnnnnnnnnnnnnnnnnnnnnnnnn", CreatorID: "bbbbbbbbbbbbbbbbbbbbbbbbbb"}

	require.Equal(t, `WITH chat AS MATERIALIZED (
	SELECT c.Id FROM Channels c
	WHERE c.Id = 'cccccccccccccccccccccccccc' AND c.Name = 'stream-chat-nnnnnnnnnnnnnnnnnnnnnnnnnn'
	AND c.Type IN ('P', 'O') AND c.CreatorId = 'bbbbbbbbbbbbbbbbbbbbbbbbbb' AND c.DeleteAt > 0
	FOR UPDATE OF c
), may AS MATERIALIZED (
	SELECT p.Id FROM Posts p WHERE p.ChannelId IN (SELECT Id FROM chat)
	LIMIT 500
	FOR UPDATE OF p
), hanging2 AS (
	DELETE FROM Reactions WHERE PostId IN (SELECT Id FROM may)
), hanging9 AS (
	DELETE FROM PropertyValues WHERE TargetId IN (SELECT Id FROM may) AND TargetType = 'post'
), records AS (
	UPDATE FileInfo SET DeleteAt = 1 WHERE PostId IN (SELECT Id FROM may)
)
DELETE FROM Posts p WHERE p.Id IN (SELECT Id FROM may) AND p.ChannelId IN (SELECT Id FROM chat)`, store.chatPostsSQL(room))

	require.Contains(t, store.chatChannelSQL(room), `), may AS MATERIALIZED (
	SELECT Id FROM chat WHERE NOT EXISTS (SELECT 1 FROM Posts p WHERE p.ChannelId = chat.Id)
), hanging0 AS (
	DELETE FROM ChannelMembers WHERE ChannelId IN (SELECT Id FROM may)
), hanging14 AS (
	DELETE FROM PropertyValues WHERE TargetId IN (SELECT Id FROM may) AND TargetType = 'channel'
), records AS (
	UPDATE FileInfo SET DeleteAt = 1 WHERE ChannelId IN (SELECT Id FROM may) AND COALESCE(PostId, '') = ''
)
DELETE FROM Channels c WHERE c.Id IN (SELECT Id FROM may)`)

	for _, bad := range []chatRoom{
		{},
		{ChannelID: room.ChannelID, Name: room.Name},
		{ChannelID: room.ChannelID, Name: "town-square", CreatorID: room.CreatorID},
		{ChannelID: "' OR '1'='1", Name: room.Name, CreatorID: room.CreatorID},
		{ChannelID: room.ChannelID, Name: "stream-chat-' OR '1'='1' --", CreatorID: room.CreatorID},
	} {
		require.ErrorIs(t, store.removeChat(t.Context(), bad), errChatBadRoom)
	}
}

// Mattermost's configuration is a big thing to ask for: once for each answer, and
// only where there is a picture.
func TestTheProxyIsAskedForOnce(t *testing.T) {
	asked := 0
	proxy := sync.OnceValue(func() string { asked++; return "https://chat.example.com" })
	require.Equal(t, "no picture", proxiedPictures("no picture", proxy))
	require.Zero(t, asked)
	for range 3 {
		require.Contains(t, proxiedPictures("![a](https://media.example.net/a.gif)", proxy), "https://chat.example.com/api/v4/image?url=")
	}
	require.Equal(t, 1, asked)
	require.Equal(t, "![a](b)", proxiedPictures("![a](b)", func() string { return "" }))
}

// A message with pictures is made ready once for each of its changes, and comes
// with what its writer wrote, also when Mattermost has made it ready itself.
func TestAMessageKeepsWhatItsWriterWrote(t *testing.T) {
	const wrote, site = "![a](https://media.example.net/a.gif)", "https://chat.example.com"
	c := newChatScene(t)
	yes, home := true, site
	cfg := &model.Config{}
	cfg.ImageProxySettings.Enable, cfg.ServiceSettings.SiteURL = &yes, &home
	c.api.ExpectedCalls = append([]*mock.Call{c.api.On("GetConfig").Return(cfg)}, c.api.ExpectedCalls...)
	key := "videokey-dave"
	shown := "![a](" + proxiedPicture(site, "https://media.example.net/a.gif") + ")"

	said := c.say(t, sceneLinked, key, wrote)
	read := c.chatOf(t, sceneLinked, key).Posts[0]
	for _, post := range []chatPost{said, read} {
		require.Equal(t, shown, post.Message)
		require.Equal(t, wrote, post.MessageSource)
	}
	words := c.p.chats().words
	require.Len(t, words, 1)
	require.Equal(t, len(shown), c.p.chats().wordsSize)
	for id, kept := range words {
		kept.words = "kept!" + strings.Repeat("x", len(shown)-5)
		words[id] = kept
	}
	require.Contains(t, c.chatOf(t, sceneLinked, key).Posts[0].Message, "kept!")

	made := &model.Post{Id: model.NewId(), UserId: sceneLinked, Message: shown, MessageSource: wrote}
	post := c.p.chatPost(chatRoom{Name: "x"}, made, c.p.newChatLook())
	require.Equal(t, shown, post.Message)
	require.Equal(t, wrote, post.MessageSource)
	require.Len(t, words, 1)

	// One that the proxy changes nothing about takes up nothing.
	own := &model.Post{Id: model.NewId(), UserId: sceneLinked, Message: "![a](" + site + "/b.png)"}
	for range 2 {
		require.Equal(t, own.Message, c.p.proxiedWords(chatRoom{}, own, c.p.pictureProxy))
	}
	require.Len(t, words, 2)
	require.Equal(t, len(shown), c.p.chats().wordsSize)

	// They go with the chat.
	c.poll(true)
	c.advance(time.Hour)
	require.NoError(t, c.p.endChat(c.doc(t).Rooms[c.handle(key)]))
	c.advance(chatRemoveAfter)
	c.p.removeEndedChats(c.now)
	c.settle()
	require.Empty(t, c.doc(t).Ended)
	require.Len(t, words, 1)
	require.Zero(t, c.p.chats().wordsSize)
}

// While it can't be read whose stream it is, nobody knows whether its streamer
// wants a chat.
func TestNoChatWhileAStreamsOwnerCannotBeRead(t *testing.T) {
	c := newChatScene(t)
	cfg := c.p.getConfiguration()
	for _, unread := range []string{kvLinkByKeyPrefix + "videokey-dave", kvLinkByUserPrefix + sceneLinked} {
		c.faults.failRead(unread)
		require.False(t, c.p.chatShows(&c.p.decorate([]bbStream{rawLive("videokey-dave")}, cfg)[0], cfg), unread)
		c.faults.healRead(unread)
		require.True(t, c.p.chatShows(&c.p.decorate([]bbStream{rawLive("videokey-dave")}, cfg)[0], cfg), unread)
	}

	// Nor before it was read once who turned theirs off.
	s := c.p.chats()
	s.lock.Lock()
	off := s.off
	s.off = nil
	s.lock.Unlock()
	require.NotNil(t, off)
	require.False(t, c.p.chatShows(&c.p.decorate([]bbStream{rawLive("videokey-dave")}, cfg)[0], cfg))
	c.doc(t)
	require.True(t, c.p.chatShows(&c.p.decorate([]bbStream{rawLive("videokey-dave")}, cfg)[0], cfg))

	// An account that is gone for good wants nothing any more.
	c.accessScene.lock.Lock()
	delete(c.users, sceneLinked)
	c.accessScene.lock.Unlock()
	require.True(t, c.p.chatShows(&c.p.decorate([]bbStream{rawLive("videokey-dave")}, cfg)[0], cfg))
}

// A picture goes through Mattermost's image proxy when its own messages' do.
func TestPicturesInAChatGoThroughTheProxy(t *testing.T) {
	const site = "https://chat.example.com"
	for address, want := range map[string]string{
		"https://media.example.net/a.gif?x=1&y=2": site + "/api/v4/image?url=https%3A%2F%2Fmedia.example.net%2Fa.gif%3Fx%3D1%26y%3D2",
		"//media.example.net/a.gif":               site + "/api/v4/image?url=https%3A%2F%2Fmedia.example.net%2Fa.gif",
		"/api/v4/files/x":                         site + "/api/v4/files/x",
		site + "/api/v4/files/x":                  site + "/api/v4/files/x",
		"data:image/png;base64,AAAA":              "data:image/png;base64,AAAA",
		"mailto:a@example.net":                    site,
	} {
		require.Equal(t, want, proxiedPicture(site, address), address)
	}
}
