package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

const lastingKey = "videokey-watts"

// lastingScene is the chat of a 24/7 channel whose messages go one by one, and the
// list as it is read for so long, with so many people watching: none off the air.
func lastingScene(t *testing.T) (*chatScene, func(time.Duration, int)) {
	t.Helper()

	c := newChatScene(t)
	c.timed = true
	c.p.getConfiguration().AlwaysOnChatExpires = true
	c.p.chats().removal.store = func() (chatStore, error) { return sceneStore{c}, nil }
	c.api.On("GetChannel", mock.Anything).Return(func(id string) (*model.Channel, *model.AppError) {
		c.lock.Lock()
		defer c.lock.Unlock()
		if channel := c.channels[id]; channel != nil {
			return channel.DeepCopy(), nil
		}

		return nil, chatMissing("GetChannel")
	}).Maybe()
	c.watch(sceneLetIn, lastingKey)

	return c, func(total time.Duration, viewers int) {
		for passed := time.Duration(0); passed < total; passed += time.Minute {
			c.advance(time.Minute)
			c.p.followChats(c.channel(viewers), c.p.chats().now(), true, true)
			c.settle()
		}
		if viewers > 0 {
			c.watch(sceneLetIn, lastingKey)
			c.watch(sceneLinked, lastingKey)
		}
	}
}

const offTheAir = -1

func (c *chatScene) channel(viewers int) []apiStream {
	if viewers == offTheAir {
		return nil
	}

	return []apiStream{{Handle: c.handle(lastingKey), AlwaysOn: true, Viewers: viewers}}
}

// inDatabase is how many rows of messages a chat has, with those marked deleted.
func (c *chatScene) inDatabase(room chatRoom) int {
	c.lock.Lock()
	defer c.lock.Unlock()
	rows := 0
	for _, post := range c.posts {
		if post.ChannelId == room.ChannelID {
			rows++
		}
	}

	return rows
}

func texts(chat chatResponse) []string {
	said := []string{}
	for _, post := range chat.Posts {
		said = append(said, post.Message)
	}

	return said
}

// sceneStore is the scene's database.
type sceneStore struct{ c *chatScene }

func (s sceneStore) pick(room chatRoom, may func(*model.Post) bool) []*model.Post {
	var picked []*model.Post
	for _, post := range s.c.posts {
		if post.ChannelId == room.ChannelID && may(post) {
			picked = append(picked, post)
		}
	}
	slices.SortFunc(picked, func(a, b *model.Post) int { return cmp.Compare(a.CreateAt, b.CreateAt) })

	return picked
}

func (s sceneStore) dueInChat(_ context.Context, room chatRoom, sent int64) ([]string, error) {
	s.c.lock.Lock()
	defer s.c.lock.Unlock()
	s.c.calls["due"]++
	if s.c.refuse["due"] {
		return nil, errors.New("injected failure")
	}
	var ids []string
	for _, post := range s.pick(room, func(post *model.Post) bool { return post.DeleteAt == 0 && post.CreateAt <= sent }) {
		if len(ids) < chatPostsAtOnce {
			ids = append(ids, post.Id)
		}
	}

	return ids, nil
}

func (s sceneStore) eraseInChat(_ context.Context, room chatRoom, sent int64) error {
	s.c.lock.Lock()
	defer s.c.lock.Unlock()
	if s.c.refuse["erase"] {
		return errors.New("injected failure")
	}
	for _, post := range s.pick(room, func(post *model.Post) bool { return post.DeleteAt > 0 && post.CreateAt <= sent }) {
		delete(s.c.posts, post.Id)
		s.c.order = slices.DeleteFunc(s.c.order, func(id string) bool { return id == post.Id })
	}

	return nil
}

func (s sceneStore) oldestInChat(_ context.Context, room chatRoom) (int64, error) {
	s.c.lock.Lock()
	defer s.c.lock.Unlock()
	if all := s.pick(room, func(*model.Post) bool { return true }); len(all) > 0 {
		return all[0].CreateAt, nil
	}

	return 0, nil
}

func TestEachMessageOfAChannelGoesADayAfterItWasSent(t *testing.T) {
	c, look := lastingScene(t)
	first := c.say(t, sceneLetIn, lastingKey, "good morning")
	room := c.doc(t).Rooms[c.handle(lastingKey)]
	require.True(t, room.Always)
	look(time.Hour, 1)
	c.say(t, sceneLinked, lastingKey, "hello")
	undone := c.say(t, sceneLinked, lastingKey, "oops")
	c.ask(t, http.MethodDelete, "/api/v1/stream-chat?handle="+room.Handle+"&id="+undone.ID, sceneLinked, nil, http.StatusOK)
	look(21*time.Hour, 0)
	c.watch(sceneLetIn, lastingKey)
	look(time.Hour+30*time.Minute, 1)
	c.watch(sceneLetIn, lastingKey)
	c.ask(t, http.MethodPut, "/api/v1/stream-chat", sceneLetIn, chatEditRequest{Handle: room.Handle, ID: first.ID, Message: "good morning!"}, http.StatusOK)
	look(29*time.Minute, 1)
	chat := c.chatOf(t, sceneLetIn, lastingKey)
	require.Equal(t, []string{"good morning!", "hello"}, texts(chat), "a minute before")
	require.Equal(t, int64(86_400_000), chat.Lasts)
	require.Equal(t, 4, c.inDatabase(room), "the one deleted by hand, and what the changed one said before")

	// No look at the list yet, and nobody is given it any more.
	c.hear()
	c.advance(time.Minute)
	require.Equal(t, []string{"hello"}, texts(c.chatOf(t, sceneLetIn, lastingKey)))
	require.Equal(t, 4, c.inDatabase(room))
	c.watch(sceneLetIn, lastingKey)
	for _, refused := range [][]byte{
		c.ask(t, http.MethodPut, "/api/v1/stream-chat", sceneLetIn, chatEditRequest{Handle: room.Handle, ID: first.ID, Message: "again"}, http.StatusNotFound),
		c.ask(t, http.MethodPost, "/api/v1/stream-chat/reaction", sceneLetIn, chatReactionRequest{Handle: room.Handle, ID: first.ID, EmojiName: "tada", On: true}, http.StatusNotFound),
		c.ask(t, http.MethodDelete, "/api/v1/stream-chat?handle="+room.Handle+"&id="+first.ID, sceneLetIn, nil, http.StatusNotFound),
	} {
		require.Equal(t, chatCodeGone, c.code(t, refused))
	}
	require.Empty(t, c.hear())

	look(time.Minute, 1)
	require.Equal(t, []chatTold{{to: sceneLetIn, what: map[string]any{"handle": room.Handle, "room": room.Word, "deleted": first.ID}}}, c.hear())
	require.Equal(t, 2, c.inDatabase(room), "both rows of the first are gone")
	require.Equal(t, []string{"hello"}, texts(c.chatOf(t, sceneLetIn, lastingKey)))

	// A change that was under way just then puts it back, and it goes at the next look.
	c.lock.Lock()
	back := &model.Post{Id: room.postID(first.ID), ChannelId: room.ChannelID, Type: chatPostType, Message: "again", CreateAt: first.CreateAt}
	c.posts[back.Id] = back
	c.order = append(c.order, back.Id)
	c.lock.Unlock()
	require.Equal(t, 3, c.inDatabase(room))
	require.Equal(t, []string{"hello"}, texts(c.chatOf(t, sceneLetIn, lastingKey)))
	look(time.Minute, 1)
	require.Equal(t, 2, c.inDatabase(room))

	// The other two an hour after it, by themselves, and the chat stays.
	look(57*time.Minute, 0)
	require.Equal(t, 2, c.inDatabase(room))
	look(2*time.Minute, 0)
	require.Zero(t, c.inDatabase(room))
	look(50*time.Hour, 0)
	require.Empty(t, c.chatOf(t, sceneLetIn, lastingKey).Posts)
	c.watch(sceneLetIn, lastingKey)
	c.say(t, sceneLetIn, lastingKey, "anybody here?")
	require.Equal(t, room.ChannelID, c.doc(t).Rooms[room.Handle].ChannelID)
	require.Empty(t, c.removed)
}

func TestALastingChatOutlivesAStopOfItsChannel(t *testing.T) {
	c, look := lastingScene(t)
	c.say(t, sceneLetIn, lastingKey, "see you later")
	look(5*time.Minute, 1)
	room := c.doc(t).Rooms[c.handle(lastingKey)]
	look(20*time.Hour, offTheAir)
	require.Equal(t, room.Word, c.doc(t).Rooms[room.Handle].Word)
	look(time.Minute, 0)
	require.Equal(t, []string{"see you later"}, texts(c.chatOf(t, sceneLetIn, lastingKey)))

	// Off the air its messages go all the same, and the chat once none can be left.
	look(4*time.Hour, offTheAir)
	require.Zero(t, c.inDatabase(room))
	require.Len(t, c.doc(t).Rooms, 1)
	look(19*time.Hour+50*time.Minute, offTheAir)
	require.Len(t, c.doc(t).Rooms, 1)
	look(20*time.Minute, offTheAir)
	require.Empty(t, c.doc(t).Rooms)
	require.Len(t, c.removed, 1)

	// So they do while Broadcast Box doesn't answer.
	c.watch(sceneLetIn, lastingKey)
	c.say(t, sceneLetIn, lastingKey, "hello?")
	look(time.Minute, 1)
	room = c.doc(t).Rooms[room.Handle]
	for range 24*60 - 1 {
		require.Equal(t, 1, c.inDatabase(room))
		c.advance(time.Minute)
		c.p.followChats(nil, c.p.chats().now(), true, false)
		c.settle()
	}
	require.Zero(t, c.inDatabase(room))
	require.Len(t, c.doc(t).Rooms, 1)
}

func TestALastingChatGoesOnAfterThePluginWasOff(t *testing.T) {
	for off, left := range map[time.Duration][]string{2 * time.Hour: {"one", "two"}, 23*time.Hour + 30*time.Minute: {"two"}, 50 * time.Hour: {}} {
		c, look := lastingScene(t)
		c.say(t, sceneLetIn, lastingKey, "one")
		look(time.Hour, 1)
		c.say(t, sceneLetIn, lastingKey, "two")
		room := c.doc(t).Rooms[c.handle(lastingKey)]
		c.p.stopStreamChats()
		c.advance(off)
		c.p.startStreamChats()
		look(time.Minute, 0)
		// Nobody who looks is given it, and it goes once they have been heard of again.
		require.Equal(t, left, texts(c.chatOf(t, sceneLetIn, lastingKey)), off)
		require.Equal(t, 2, c.inDatabase(room), off)
		look(time.Minute, 0)
		require.Equal(t, len(left), c.inDatabase(room), off)
		require.Equal(t, room.Word, c.doc(t).Rooms[room.Handle].Word, off)
	}
}

func TestOnlyAChannelsMessagesGoOneByOne(t *testing.T) {
	c, look := lastingScene(t)
	c.say(t, sceneLinked, "videokey-dave", "hello")
	room := c.doc(t).Rooms[c.handle("videokey-dave")]
	require.False(t, room.Always)
	for range 30 * 60 {
		c.advance(time.Minute)
		c.p.followChats([]apiStream{{Handle: room.Handle}}, c.now, true, true)
		c.settle()
	}
	chat := c.chatOf(t, sceneLinked, "videokey-dave")
	require.Equal(t, []string{"hello"}, texts(chat))
	require.Zero(t, chat.Lasts)
	for range 4 {
		c.advance(time.Minute)
		c.poll(true)
	}
	require.Empty(t, c.doc(t).Rooms, "it ends with its stream")

	// Switched off, a channel's goes with its audience again, and nothing by itself.
	c.watch(sceneLetIn, lastingKey)
	c.say(t, sceneLetIn, lastingKey, "hello")
	look(30*time.Minute, 0)
	require.Len(t, c.doc(t).Rooms, 1)
	c.p.getConfiguration().AlwaysOnChatExpires = false
	require.Zero(t, c.chatOf(t, sceneLetIn, lastingKey).Lasts)
	look(26*time.Hour, 1)
	require.Equal(t, []string{"hello"}, texts(c.chatOf(t, sceneLetIn, lastingKey)))

	// Switched on, what is older goes at once.
	c.p.getConfiguration().AlwaysOnChatExpires = true
	c.watch(sceneLetIn, lastingKey)
	c.say(t, sceneLetIn, lastingKey, "still here")
	require.Equal(t, []string{"still here"}, texts(c.chatOf(t, sceneLetIn, lastingKey)))
	look(2*time.Minute, 0)
	room = c.doc(t).Rooms[c.handle(lastingKey)]
	require.Equal(t, 1, c.inDatabase(room))

	c.p.getConfiguration().AlwaysOnChatExpires = false
	look(4*time.Minute, 0)
	require.Empty(t, c.doc(t).Rooms)
}

func TestAStreamThatBecomesAChannelIsWrittenDownAsOne(t *testing.T) {
	c, look := lastingScene(t)
	c.say(t, sceneLinked, "videokey-dave", "hello")
	handle := c.handle("videokey-dave")
	require.False(t, c.doc(t).Rooms[handle].Always)
	for _, always := range []bool{true, false, true} {
		c.advance(15 * time.Second)
		c.p.followChats([]apiStream{{Handle: handle, AlwaysOn: always}}, c.now, true, true)
		require.Equal(t, always, c.doc(t).Rooms[handle].Always)
	}
	look(10*time.Minute, offTheAir)
	require.Len(t, c.doc(t).Rooms, 1)
}

func TestDeletingOldMessagesIsTriedAgain(t *testing.T) {
	c, look := lastingScene(t)
	c.say(t, sceneLetIn, lastingKey, "one")
	c.say(t, sceneLetIn, lastingKey, "two")
	room := c.doc(t).Rooms[c.handle(lastingKey)]
	look(23*time.Hour+59*time.Minute, 0)

	c.lock.Lock()
	c.refuse["due"], c.calls["due"] = true, 0
	c.lock.Unlock()
	look(31*time.Minute, 0)
	require.Equal(t, 5, c.calls["due"], "after 1, 2, 4, 8 and 16 minutes")
	require.Equal(t, 2, c.inDatabase(room))
	require.Empty(t, c.chatOf(t, sceneLetIn, lastingKey).Posts, "nobody is given them meanwhile")

	// Nor do they stay marked deleted when only the second step fails.
	c.refuse["due"], c.refuse["erase"] = false, true
	look(time.Hour, 0)
	require.Equal(t, 2, c.inDatabase(room))
	c.refuse["erase"] = false
	look(time.Hour, 0)
	require.Zero(t, c.inDatabase(room))

	// One that Mattermost doesn't delete holds up no other, and is tried again.
	look(time.Minute, 1)
	stuck := room.postID(c.say(t, sceneLetIn, lastingKey, "three").ID)
	c.say(t, sceneLetIn, lastingKey, "four")
	c.refuse["DeletePost "+stuck] = true
	look(24*time.Hour+time.Minute, 0)
	require.Equal(t, 1, c.inDatabase(room))
	c.refuse["DeletePost "+stuck] = false
	look(2*time.Minute, 0)
	require.Zero(t, c.inDatabase(room))

	// One that another node has deleted by now is no failure.
	look(time.Minute, 1)
	post := c.say(t, sceneLetIn, lastingKey, "five")
	c.chatOf(t, sceneLetIn, lastingKey)
	c.hear()
	c.p.API.DeletePost(room.postID(post.ID))
	require.NoError(t, c.p.expirePost(room, room.postID(post.ID)))
	require.Equal(t, post.ID, c.hear()[0].what["deleted"])
}

func TestABacklogGoesInParts(t *testing.T) {
	c, look := lastingScene(t)
	c.say(t, sceneLetIn, lastingKey, "the first")
	room := c.doc(t).Rooms[c.handle(lastingKey)]
	c.lock.Lock()
	for i := range 2*chatPostsAtOnce + 99 {
		post := &model.Post{Id: model.NewId(), ChannelId: room.ChannelID, Type: chatPostType, Message: fmt.Sprint(i), CreateAt: c.tick + int64(i)}
		c.posts[post.Id] = post
		c.order = append(c.order, post.Id)
	}
	c.lock.Unlock()
	c.p.stopStreamChats()
	c.advance(25 * time.Hour)
	c.p.startStreamChats()
	look(time.Minute, 0)
	for _, left := range []int{chatPostsAtOnce + 100, 100, 0} {
		look(time.Minute, 0)
		require.Equal(t, left, c.inDatabase(room))
	}
}

// An idle chat costs next to nothing.
func TestALastingChatIsGoneThroughSeldom(t *testing.T) {
	c, look := lastingScene(t)
	c.say(t, sceneLetIn, lastingKey, "hello")
	look(10*time.Hour, 1)
	require.Equal(t, 10, c.calls["due"])
}

func TestAChatWhoseChannelWasArchivedBeginsAnew(t *testing.T) {
	for name, change := range map[string]func(*model.Channel){
		"archived": func(channel *model.Channel) { channel.DeleteAt = 1 },
		"renamed":  func(channel *model.Channel) { channel.Name = "town-square" },
	} {
		c, look := lastingScene(t)
		c.say(t, sceneLetIn, lastingKey, "hello")
		room := c.doc(t).Rooms[c.handle(lastingKey)]
		c.lock.Lock()
		change(c.channels[room.ChannelID])
		c.lock.Unlock()
		look(time.Hour, 1)
		require.Empty(t, c.doc(t).Rooms, name)
		require.Equal(t, 1, c.inDatabase(room), name)
		c.watch(sceneLetIn, lastingKey)
		c.say(t, sceneLetIn, lastingKey, "hello again")
		require.NotEqual(t, room.ChannelID, c.doc(t).Rooms[room.Handle].ChannelID, name)
	}
}

func TestTheStatementsThatRemoveOldMessages(t *testing.T) {
	store := &purgeSQL{have: map[string]bool{"Reactions": true}}
	room := chatRoom{ChannelID: "cccccccccccccccccccccccccc", Name: "stream-chat-nnnnnnnnnnnnnnnnnnnnnnnnnn", CreatorID: "bbbbbbbbbbbbbbbbbbbbbbbbbb"}
	chat := `WITH chat AS MATERIALIZED (
	SELECT c.Id FROM Channels c
	WHERE c.Id = 'cccccccccccccccccccccccccc' AND c.Name = 'stream-chat-nnnnnnnnnnnnnnnnnnnnnnnnnn'
	AND c.Type IN ('P', 'O') AND c.CreatorId = 'bbbbbbbbbbbbbbbbbbbbbbbbbb'`

	require.Equal(t, chat+`
	FOR KEY SHARE OF c
), may AS MATERIALIZED (
	SELECT p.Id FROM Posts p WHERE p.ChannelId = 'cccccccccccccccccccccccccc' AND EXISTS (SELECT 1 FROM chat) AND p.DeleteAt > 0 AND p.CreateAt <= 1234
	LIMIT 500
	FOR UPDATE OF p
), hanging2 AS (
	DELETE FROM Reactions WHERE PostId IN (SELECT Id FROM may)
), records AS (
	UPDATE FileInfo SET DeleteAt = 1 WHERE PostId IN (SELECT Id FROM may)
)
DELETE FROM Posts p WHERE p.Id IN (SELECT Id FROM may) AND p.ChannelId IN (SELECT Id FROM chat)`, store.chatEraseSQL(room, 1234))

	// A reaction that was being written as its message went stays with no message.
	require.Equal(t, chat+`
	FOR KEY SHARE OF c
)
DELETE FROM Reactions r WHERE r.ChannelId = 'cccccccccccccccccccccccccc' AND EXISTS (SELECT 1 FROM chat) AND NOT EXISTS (SELECT 1 FROM Posts p WHERE p.Id = r.PostId)`, chatReactionsSQL(room, chatRowHeld))

	// Those that only read may lock nothing.
	require.Equal(t, chat+`
)
SELECT p.Id FROM Posts p WHERE p.ChannelId = 'cccccccccccccccccccccccccc' AND EXISTS (SELECT 1 FROM chat) AND p.DeleteAt = 0 AND p.CreateAt <= 1234
ORDER BY p.CreateAt
LIMIT 500`, chatDueSQL(room, 1234))
	require.True(t, strings.HasPrefix(chatOldestSQL(room), chat+"\n)\nSELECT COALESCE(MIN(p.CreateAt), 0) FROM Posts p WHERE p.ChannelId = "))
}

// What an ordinary stream's people wrote is not handed to those of a 24/7 channel that
// runs under the same key later on.
func TestAnOrdinaryStreamsChatIsNotGivenToAChannel(t *testing.T) {
	for _, off := range []bool{false, true} {
		c, _ := lastingScene(t)
		handle, began := c.handle(lastingKey), c.now
		list := func(always bool) []apiStream {
			return []apiStream{{StreamKey: lastingKey, Handle: handle, AlwaysOn: always, Viewers: 1, StreamStart: began.Format(time.RFC3339Nano)}}
		}
		c.p.setSnapshot(&snapshot{Streams: list(false), Configured: true})
		c.p.followChats(list(false), c.now, true, true)
		c.watch(sceneLetIn, lastingKey)
		c.say(t, sceneLetIn, lastingKey, "beside the ordinary stream")
		room := c.doc(t).Rooms[handle]

		// It ends while Broadcast Box doesn't answer, or while the plugin is off.
		for range 2 * 60 {
			c.advance(time.Minute)
			if !off {
				c.p.followChats(nil, c.now, true, false)
			}
		}
		if off {
			c.p.stopStreamChats()
			c.p.startStreamChats()
		}
		began = c.now.Add(-time.Minute)
		c.p.followChats(list(true), c.now, true, true)
		c.settle()
		c.p.setSnapshot(&snapshot{Streams: list(true), Configured: true})
		chat := c.chatOf(t, sceneLetIn, lastingKey)
		require.NotEqual(t, room.Word, chat.Room, off)
		require.Empty(t, chat.Posts, off)
	}
}

// What is held in memory of a message goes with it, in a chat that never ends too,
// whoever deleted it.
func TestNothingIsHeldOfMessagesThatAreGone(t *testing.T) {
	c, look := lastingScene(t)
	for i, call := range c.api.ExpectedCalls {
		if call.Method == "GetConfig" {
			c.api.ExpectedCalls = slices.Delete(c.api.ExpectedCalls, i, i+1)
			break
		}
	}
	on, site := true, "https://chat.example.com"
	c.api.On("GetConfig").Return(&model.Config{ImageProxySettings: model.ImageProxySettings{Enable: &on}, ServiceSettings: model.ServiceSettings{SiteURL: &site}})

	var ids []string
	for _, words := range []string{"by hand", "by another node", "by itself"} {
		post := c.say(t, sceneLetIn, lastingKey, words+" ![x](https://elsewhere.example/a.png)")
		ids = append(ids, post.ID)
	}
	room := c.doc(t).Rooms[c.handle(lastingKey)]
	s := c.p.chats()
	held := func() []int {
		s.lock.Lock()
		defer s.lock.Unlock()
		return []int{len(s.words), len(s.reactions)}
	}
	for _, id := range ids {
		c.ask(t, http.MethodPost, "/api/v1/stream-chat/reaction", sceneLetIn, chatReactionRequest{Handle: room.Handle, ID: id, EmojiName: "tada", On: true}, http.StatusOK)
	}
	require.Equal(t, []int{3, 3}, held())

	c.ask(t, http.MethodDelete, "/api/v1/stream-chat?handle="+room.Handle+"&id="+ids[0], sceneLetIn, nil, http.StatusOK)
	require.Equal(t, []int{2, 2}, held())
	c.p.API.DeletePost(room.postID(ids[1]))
	look(23*time.Hour+50*time.Minute, 0)
	require.Equal(t, []int{2, 2}, held())
	look(15*time.Minute, 0)
	require.Equal(t, []int{0, 0}, held())
	require.Zero(t, s.wordsSize)
}
