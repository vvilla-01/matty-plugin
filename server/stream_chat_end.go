package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
)

// The end of a stream's chat: everything written goes for good, and the channel
// with it, from Mattermost's database too.
//
// What may be removed is only what the plugin made for it. The channel's id
// comes from the plugin's own document, which nothing but chatRoomOf writes it
// to, and the database is asked to remove it only if the row with that id still
// is what was made: a private channel of that exact random name, created by
// the plugin's bot, and archived. That is part of each statement that
// removes anything (chatRow), not a look taken before it. A row that is
// anything else stays, and so does all that hangs on it.
//
// A stream has ended when Broadcast Box's list, read to its end, has been
// without it for chatEndAfter. A streaming program that lost its connection is
// back long before that, and finds the chat as it was.

const (
	// chatEndAfter is how long a stream is gone before its chat is removed.
	chatEndAfter = 3 * time.Minute

	// chatEndUnseen is the same while nothing can be said of who is on the
	// air, as Broadcast Box does not answer. Nobody can watch then either.
	chatEndUnseen = 24 * time.Hour

	// chatTickMost is the most that one look at the list counts for.
	chatTickMost = time.Minute

	// chatRemoveAfter is how long a chat that has ended is left alone, so that
	// a message that was under way is in it, and goes with it.
	chatRemoveAfter = 10 * time.Second

	// chatPostsAtOnce is how many messages one statement removes.
	chatPostsAtOnce = 500

	// chatRemoveTime is how long the removal of one chat may take. What is left
	// by then is removed on the next try.
	chatRemoveTime = 5 * time.Minute

	// How long after a removal that failed it is tried again, at first and at
	// most.
	chatRetryFirst = time.Minute
	chatRetryMost  = time.Hour

	// chatStopWait is how long the plugin's end waits for a removal.
	chatStopWait = 5 * time.Second
)

// chatAway is how long a stream that has a chat has not been found: by lists
// without it, and because nothing could be read. What the list says after an
// outage is not taken for all the time of the outage.
type chatAway struct {
	gone   time.Duration
	unseen time.Duration
}

// chatRemoval is the work that removes ended chats, one pass at a time.
type chatRemoval struct {
	// Set between the plugin's start and its end.
	ctx    context.Context
	cancel context.CancelFunc

	// The pass under way, closed when it is over; nil when there is none.
	pass chan struct{}

	// By the chat's word: how often its removal failed, and when it is tried
	// again.
	tries map[string]int
	again map[string]time.Time

	// What removes one, for the tests. nil is removeChat.
	remove func(ctx context.Context, room chatRoom) error
}

func (p *Plugin) startStreamChats() {
	s := p.chats()
	s.lock.Lock()
	defer s.lock.Unlock()

	s.removal.ctx, s.removal.cancel = context.WithCancel(duringJob(context.Background()))
	s.removal.tries, s.removal.again = map[string]int{}, map[string]time.Time{}
}

func (p *Plugin) stopStreamChats() {
	s := p.chats()
	s.lock.Lock()
	cancel, pass := s.removal.cancel, s.removal.pass
	s.removal.ctx, s.removal.cancel = nil, nil
	s.lock.Unlock()

	if cancel == nil {
		return
	}
	cancel()
	if pass == nil {
		return
	}
	select {
	case <-pass:
	case <-time.After(chatStopWait):
	}
}

// followChats is the poller's, after every read of Broadcast Box's list: which
// chats have lost their stream. Only a tick's whole list says that a stream is
// gone, as everywhere; whole is whether this one was. A 24/7 channel never goes,
// so its chat ends when nobody has watched it for as long.
func (p *Plugin) followChats(streams []apiStream, now time.Time, ticked, whole bool) {
	doc, err := p.chatDocument(chatReadTTL)
	if err != nil {
		return
	}
	s := p.chats()

	here := map[string]bool{}
	for i := range streams {
		if stream := &streams[i]; stream.Source == "" && !stream.unread && (!stream.AlwaysOn || stream.Viewers > 0) {
			here[stream.Handle] = true
		}
	}

	var over []chatRoom
	s.lock.Lock()
	if whole {
		for handle := range s.before {
			if !here[handle] {
				delete(s.before, handle)
			}
		}
		if !s.polled {
			s.polled = true
			for handle := range here {
				s.before[handle] = true
			}
		}
	}
	for handle := range s.away {
		if _, found := doc.Rooms[handle]; !found || here[handle] {
			delete(s.away, handle)
		}
	}
	if ticked {
		step := min(max(now.Sub(s.ticked), 0), chatTickMost)
		s.ticked = now
		for handle, room := range doc.Rooms {
			if here[handle] {
				continue
			}
			away, found := s.away[handle]
			switch {
			case !found:
			case whole:
				away.gone += step
			default:
				away.unseen += step
			}
			s.away[handle] = away
			if away.gone >= chatEndAfter || away.unseen >= chatEndUnseen {
				over = append(over, room)
				delete(s.away, handle)
			}
		}
	}
	for handle, people := range s.looking {
		for userID, at := range people {
			if now.Sub(at) >= chatLookingFor {
				delete(people, userID)
			}
		}
		if len(people) == 0 {
			delete(s.looking, handle)
		}
	}
	s.lock.Unlock()

	for _, room := range over {
		if err := p.endChat(room); err != nil {
			p.API.LogWarn("Could not end the chat of a stream that is over; trying again", "error", err.Error())
		}
	}
	if len(over) > 0 || len(doc.Ended) > 0 {
		p.removeEndedChats(now)
	}
}

// endChat puts a chat among those to be removed. From here on nobody can reach
// it: the next message on that stream is in a chat of its own.
func (p *Plugin) endChat(room chatRoom) error {
	s := p.chats()

	return p.changeChats(func(doc *chatDoc) (bool, error) {
		kept, found := doc.Rooms[room.Handle]
		if !found || kept.Word != room.Word {
			return false, nil
		}
		delete(doc.Rooms, room.Handle)
		kept.EndedAt = s.now().UnixMilli()
		doc.Ended = append(doc.Ended, kept)

		return true, nil
	})
}

// removeEndedChats starts a pass over the chats that are to be removed, unless
// one is under way.
func (p *Plugin) removeEndedChats(now time.Time) {
	s := p.chats()
	s.lock.Lock()
	defer s.lock.Unlock()

	if s.removal.ctx == nil || s.removal.pass != nil {
		return
	}
	ctx, pass := s.removal.ctx, make(chan struct{})
	s.removal.pass = pass
	p.goSafely("removing the chats of streams that are over", func() {
		defer func() {
			s.lock.Lock()
			s.removal.pass = nil
			s.lock.Unlock()
			close(pass)
		}()
		p.removeChats(ctx, now)
	})
}

func (p *Plugin) removeChats(ctx context.Context, now time.Time) {
	s := p.chats()
	doc, err := p.chatDocument(0)
	if err != nil {
		return
	}
	remove := s.removal.remove
	if remove == nil {
		remove = p.removeChat
	}

	for _, room := range doc.Ended {
		if ctx.Err() != nil {
			return
		}
		s.lock.Lock()
		wait := now.Before(s.removal.again[room.Word]) || now.Sub(time.UnixMilli(room.EndedAt)) < chatRemoveAfter
		s.lock.Unlock()
		if wait {
			continue
		}

		err := remove(ctx, room)
		if ctx.Err() != nil {
			return
		}
		if err == nil || errors.Is(err, errChatNotOurs) {
			if err != nil {
				p.API.LogError("The channel written down for a stream's chat is not the one that was made for it, so nothing was removed", "channel_id", room.ChannelID)
			}
			if forgot := p.forgetChat(room); forgot != nil {
				continue
			}
			s.lock.Lock()
			delete(s.removal.tries, room.Word)
			delete(s.removal.again, room.Word)
			s.lock.Unlock()

			continue
		}

		s.lock.Lock()
		tries := s.removal.tries[room.Word]
		s.removal.tries[room.Word] = tries + 1
		pause := min(chatRetryFirst<<min(tries, 10), chatRetryMost)
		s.removal.again[room.Word] = now.Add(pause)
		s.lock.Unlock()
		p.API.LogWarn("Could not remove the chat of a stream that is over; trying again", "again_in", pause.String(), "error", err.Error())
	}
}

// forgetChat takes a chat that is gone off the document.
func (p *Plugin) forgetChat(room chatRoom) error {
	return p.changeChats(func(doc *chatDoc) (bool, error) {
		for i := range doc.Ended {
			if doc.Ended[i].Word == room.Word {
				doc.Ended = append(doc.Ended[:i:i], doc.Ended[i+1:]...)
				return true, nil
			}
		}

		return false, nil
	})
}

var errChatNotOurs = errors.New("the channel is not the one that was made")

// ours is whether a channel is the one that was made for this chat.
func (room chatRoom) ours(channel *model.Channel) bool {
	return channel.Id == room.ChannelID && channel.Name == room.Name &&
		channel.Type == model.ChannelTypePrivate && channel.CreatorId == room.CreatorID
}

// removeChat removes one chat. Archiving the channel first is what has
// Mattermost refuse anything more in it, and forget what it holds of it in
// memory; the rest is done in the database, for which the plugin API has no call.
func (p *Plugin) removeChat(ctx context.Context, room chatRoom) error {
	ctx, cancel := context.WithTimeout(ctx, chatRemoveTime)
	defer cancel()

	if room.ChannelID == "" {
		// Written down and perhaps not made.
		channel, appErr := p.API.GetChannelByName(room.TeamID, room.Name, true)
		if appErr != nil {
			if appErr.StatusCode == http.StatusNotFound {
				return nil
			}

			return appErr
		}
		room.ChannelID = channel.Id
	}

	channel, appErr := p.API.GetChannel(room.ChannelID)
	switch {
	case appErr != nil && appErr.StatusCode != http.StatusNotFound:
		return appErr
	case appErr == nil && channel != nil && !room.ours(channel):
		return errChatNotOurs
	case appErr == nil && channel != nil && channel.DeleteAt == 0:
		if appErr := p.API.DeleteChannel(room.ChannelID); appErr != nil {
			return appErr
		}
	}

	db, err := p.mattermostDB()
	if err != nil {
		return err
	}

	return (&purgeSQL{db: db}).removeChat(ctx, room)
}

// chatByChannel are the tables with rows about a channel, beside its messages.
// Nobody is in a chat's channel, so most never have one.
var chatByChannel = []purgeTable{
	{Name: "ChannelMembers", Column: "ChannelId"},
	{Name: "ChannelMemberHistory", Column: "ChannelId"},
	{Name: "SidebarChannels", Column: "ChannelId"},
	{Name: "Drafts", Column: "ChannelId"},
	{Name: "ScheduledPosts", Column: "ChannelId"},
	{Name: "ChannelBookmarks", Column: "ChannelId"},
	{Name: "ChannelJoinRequests", Column: "ChannelId"},
	{Name: "ChannelGuards", Column: "ChannelId"},
	{Name: "RetentionPoliciesChannels", Column: "ChannelId"},
	{Name: "PostDeliveryTrackingChannels", Column: "ChannelId"},
	{Name: "RecapChannels", Column: "ChannelId"},
	{Name: "Views", Column: "ChannelId"},
	{Name: "IncomingWebhooks", Column: "ChannelId"},
	{Name: "OutgoingWebhooks", Column: "ChannelId"},
	{Name: "PropertyValues", Column: "TargetId", Only: "TargetType = 'channel'"},
	{Name: "PublicChannels", Column: "Id"},
}

var chatNameRule = regexp.MustCompile(`^[a-z0-9-]{20,64}$`)

// chatRow is the chat's own row of Channels, held for as long as the statement
// takes: what every statement that removes anything begins with.
func chatRow(room chatRoom) string {
	return `WITH chat AS MATERIALIZED (
	SELECT c.Id FROM Channels c
	WHERE c.Id = ` + purgeList([]string{room.ChannelID}) + ` AND c.Name = ` + purgeList([]string{room.Name}) + `
	AND c.Type = 'P' AND c.CreatorId = ` + purgeList([]string{room.CreatorID}) + ` AND c.DeleteAt > 0
	FOR UPDATE OF c
)`
}

// chatPostsSQL removes some of a chat's messages, their older versions among
// them, with all that hangs on them, and answers with a row for each.
func (s *purgeSQL) chatPostsSQL(room chatRoom) string {
	return chatRow(room) + `, may AS MATERIALIZED (
	SELECT p.Id FROM Posts p WHERE p.ChannelId IN (SELECT Id FROM chat)
	LIMIT ` + strconv.Itoa(chatPostsAtOnce) + `
	FOR UPDATE OF p
` + s.hangingSQL(purgeByPost) + `)
DELETE FROM Posts p WHERE p.Id IN (SELECT Id FROM may) AND p.ChannelId IN (SELECT Id FROM chat)`
}

// chatChannelSQL removes the channel, once none of its messages is left.
func (s *purgeSQL) chatChannelSQL(room chatRoom) string {
	return chatRow(room) + `, may AS MATERIALIZED (
	SELECT Id FROM chat WHERE NOT EXISTS (SELECT 1 FROM Posts p WHERE p.ChannelId = chat.Id)
` + s.hangingSQL(chatByChannel) + `)
DELETE FROM Channels c WHERE c.Id IN (SELECT Id FROM may)`
}

var (
	errChatBadRoom = errors.New("what was written down for the chat is not a channel's")
	errChatLeft    = errors.New("the chat's channel is still there")
)

// removeChat removes a chat's messages and then its channel, and answers nil
// once the channel is gone.
func (s *purgeSQL) removeChat(ctx context.Context, room chatRoom) error {
	if !model.IsValidId(room.ChannelID) || !model.IsValidId(room.CreatorID) || !chatNameRule.MatchString(room.Name) {
		return errChatBadRoom
	}
	if err := s.tables(ctx); err != nil {
		return err
	}

	for {
		gone, err := s.change(ctx, s.chatPostsSQL(room))
		if err != nil {
			return fmt.Errorf("the chat's messages: %w", err)
		}
		if gone == 0 {
			break
		}
	}
	if _, err := s.change(ctx, s.chatChannelSQL(room)); err != nil {
		return fmt.Errorf("the chat's channel: %w", err)
	}

	left, err := s.chatLeft(ctx, room)
	if err == nil && left {
		err = errChatLeft
	}

	return err
}

// chatLeft is whether the chat's channel is still there.
func (s *purgeSQL) chatLeft(ctx context.Context, room chatRoom) (bool, error) {
	left := false
	err := s.read(ctx, `SELECT 1 FROM Channels WHERE Id = `+purgeList([]string{room.ChannelID}), func(rows *sql.Rows) error {
		var one int
		left = true

		return rows.Scan(&one)
	})

	return left, err
}
