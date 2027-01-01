package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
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
	removed   []chatRoom
	calls     map[string]int
}

type chatTold struct {
	to   string
	what map[string]any
}

const chatTeamID = "tttttttttttttttttttttttttt"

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
	api.On("GetTeams").Return(func() ([]*model.Team, *model.AppError) {
		return []*model.Team{{Id: "nnnnnnnnnnnnnnnnnnnnnnnnnn", CreateAt: 9}, {Id: "gggggggggggggggggggggggggg", CreateAt: 1, DeleteAt: 2}, {Id: chatTeamID, CreateAt: 3}}, nil
	}).Maybe()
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
		require.Equal(t, chatTeamID, channel.TeamId, "the oldest team that is there")
		require.Regexp(t, `^stream-chat-[a-z0-9]{26}$`, channel.Name)
		require.NotContains(t, channel.Name+channel.DisplayName+channel.Purpose, "dave")
	}
	for _, post := range c.posts {
		require.Equal(t, chatPostType, post.Type)
		require.True(t, post.HasSilentNotification(), "nobody is notified")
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
	c.ask(t, http.MethodPost, "/api/v1/stream-chat", sceneLetIn, body("videokey-dave"), http.StatusCreated)
	require.Equal(t, chatCodeNotWatching, c.code(t, c.ask(t, http.MethodPost, "/api/v1/stream-chat", sceneLetIn, body("videokey-dan"), http.StatusForbidden)), "another stream")

	require.Equal(t, whepCodeNotLive, c.code(t, c.ask(t, http.MethodPost, "/api/v1/stream-chat", sceneLetIn, chatSendRequest{Handle: "nope", Message: "x"}, http.StatusNotFound)))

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

	for _, id := range []string{elsewhere.Id, odd.Id, "", "../x"} {
		c.advance(time.Minute)
		handle := c.handle("videokey-dave")
		c.ask(t, http.MethodPut, "/api/v1/stream-chat", sceneLinked, chatEditRequest{Handle: handle, ID: id, Message: "changed"}, http.StatusNotFound)
		c.ask(t, http.MethodDelete, "/api/v1/stream-chat?handle="+handle+"&id="+url.QueryEscape(id), sceneLinked, nil, http.StatusNotFound)
		c.ask(t, http.MethodPost, "/api/v1/stream-chat/reaction", sceneLinked, chatReactionRequest{Handle: handle, ID: id, EmojiName: "tada", On: true}, http.StatusNotFound)
	}
	require.Equal(t, "in a channel", c.posts[elsewhere.Id].Message)
	require.Zero(t, c.posts[elsewhere.Id].DeleteAt)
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
	require.Equal(t, http.StatusNotModified, c.serve(http.MethodGet, path, sceneLinked, "", map[string]string{"If-None-Match": tag}).Code)
	c.say(t, sceneLinked, "videokey-dave", "more")
	require.Equal(t, http.StatusOK, c.serve(http.MethodGet, path, sceneLinked, "", map[string]string{"If-None-Match": tag}).Code)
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
	require.Equal(t, room, c.doc(t).Rooms[room.Handle], "back, and gone again: the count starts afresh")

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
	c.store[kvStreamChats] = []byte(`{"v":1,"rooms":{"` + handle + `":{"handle":"` + handle + `","word":"w","name":"` + name + `","teamId":"` + chatTeamID + `","creatorId":"` + c.p.getBotUserID() + `","at":1}}}`)
	c.faults.lock.Unlock()
	c.p.chats().forget()
	made := &model.Channel{Id: model.NewId(), TeamId: chatTeamID, Name: name, Type: model.ChannelTypePrivate}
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
	room := chatRoom{Handle: "h", Word: "w", ChannelID: model.NewId(), Name: chatNamePrefix + model.NewId(), TeamID: chatTeamID, CreatorID: c.p.getBotUserID(), EndedAt: 1}
	ours := model.Channel{Id: room.ChannelID, TeamId: chatTeamID, Name: room.Name, Type: model.ChannelTypePrivate, CreatorId: room.CreatorID}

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
		"public":          func(channel *model.Channel) { channel.Type = model.ChannelTypeOpen },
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

	// One that was never made is nothing to remove.
	unmade := room
	unmade.ChannelID = ""
	require.NoError(t, c.p.removeChat(t.Context(), unmade))

	// And one that turns out to be something else is let go of, untouched.
	current.Name = "town-square"
	require.NoError(t, c.p.changeChats(func(doc *chatDoc) (bool, error) {
		doc.Ended = append(doc.Ended, room)
		return true, nil
	}))
	c.p.removeChats(t.Context(), c.now)
	require.Empty(t, c.doc(t).Ended)
	require.Equal(t, 1, archived)
}

// The statements that remove begin with the channel's own row, by everything
// that is known of it, and reach only what hangs on that.
func TestTheStatementsThatRemoveAChat(t *testing.T) {
	store := &purgeSQL{have: map[string]bool{"Reactions": true, "ChannelMembers": true, "PropertyValues": true}}
	room := chatRoom{ChannelID: "cccccccccccccccccccccccccc", Name: "stream-chat-nnnnnnnnnnnnnnnnnnnnnnnnnn", CreatorID: "bbbbbbbbbbbbbbbbbbbbbbbbbb"}

	require.Equal(t, `WITH chat AS MATERIALIZED (
	SELECT c.Id FROM Channels c
	WHERE c.Id = 'cccccccccccccccccccccccccc' AND c.Name = 'stream-chat-nnnnnnnnnnnnnnnnnnnnnnnnnn'
	AND c.Type = 'P' AND c.CreatorId = 'bbbbbbbbbbbbbbbbbbbbbbbbbb' AND c.DeleteAt > 0
	FOR UPDATE OF c
), may AS MATERIALIZED (
	SELECT p.Id FROM Posts p WHERE p.ChannelId IN (SELECT Id FROM chat)
	LIMIT 500
	FOR UPDATE OF p
), hanging2 AS (
	DELETE FROM Reactions WHERE PostId IN (SELECT Id FROM may)
), hanging9 AS (
	DELETE FROM PropertyValues WHERE TargetId IN (SELECT Id FROM may) AND TargetType = 'post'
)
DELETE FROM Posts p WHERE p.Id IN (SELECT Id FROM may) AND p.ChannelId IN (SELECT Id FROM chat)`, store.chatPostsSQL(room))

	require.Contains(t, store.chatChannelSQL(room), `), may AS MATERIALIZED (
	SELECT Id FROM chat WHERE NOT EXISTS (SELECT 1 FROM Posts p WHERE p.ChannelId = chat.Id)
), hanging0 AS (
	DELETE FROM ChannelMembers WHERE ChannelId IN (SELECT Id FROM may)
), hanging14 AS (
	DELETE FROM PropertyValues WHERE TargetId IN (SELECT Id FROM may) AND TargetType = 'channel'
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
