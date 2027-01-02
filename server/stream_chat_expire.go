package main

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
)

// The messages of a 24/7 channel's chat, where an admin has them deleted one by one
// (AlwaysOnChatExpires): each goes a day after it was sent, and the chat itself goes on
// for as long as its channel does.
//
// From that moment on no reader is given it and nothing can be done with it
// (chatExpired). What follows, about a minute later at most, is that it goes for
// good. Mattermost deletes it first, as if somebody had, so that it forgets what it
// holds of it in memory, and whoever looks at the chat is told. That leaves the
// message in the database, marked deleted, and the next step takes out every message
// of this chat that is marked so and as old: also those that people deleted
// themselves, and what messages said before they were changed.
//
// What may be removed is held to the same as at the end of a chat (stream_chat_end.go):
// each statement asks for the channel's id, its random name and who made it, and
// passes by everything else.

const (
	// chatLasts is how long a message stays.
	chatLasts = 24 * time.Hour

	// The least and the most time between two looks for what is over in one chat. The
	// next message's hour is known, so most looks find one; the last says what there
	// might still be, such as the older version of a message that was changed in its
	// last moment.
	chatExpireLeast = time.Minute
	chatExpireMost  = time.Hour
)

// chatExpired is whether a message that goes by itself is over. Changing it later
// gives it no more time.
func chatExpired(post *model.Post, now time.Time) bool {
	return post.CreateAt <= now.Add(-chatLasts).UnixMilli()
}

// chatStore is the database, for the messages that go one by one.
type chatStore interface {
	// dueInChat are the ids of messages that were sent by then and that nobody has
	// deleted, oldest first, chatPostsAtOnce at most.
	dueInChat(ctx context.Context, room chatRoom, sent int64) ([]string, error)

	// eraseInChat removes the messages that were sent by then and are deleted.
	eraseInChat(ctx context.Context, room chatRoom, sent int64) error

	// oldestInChat is when the oldest message that is still in the database was sent,
	// or 0.
	oldestInChat(ctx context.Context, room chatRoom) (int64, error)
}

// due are those of these chats that are to be gone through now, with the lock held. The
// others are forgotten.
func (r *chatRemoval) due(lasting []chatRoom, now time.Time) []chatRoom {
	var due []chatRoom
	words := map[string]bool{}
	for _, room := range lasting {
		words[room.Word] = true
		next, known := r.next[room.Word]
		if !known {
			// After a start of the plugin whoever looks at it is heard of again first, and
			// so is told what goes.
			next = now.Add(chatExpireLeast)
			r.next[room.Word] = next
		}
		// What a clock that was ahead has noted is due as well.
		if left := next.Sub(now); left <= 0 || left > chatExpireMost {
			due = append(due, room)
		}
	}
	for word := range r.next {
		if !words[word] {
			delete(r.next, word)
			delete(r.failed, word)
		}
	}

	return due
}

// expireChats goes through these chats for messages that are over.
func (p *Plugin) expireChats(ctx context.Context, now time.Time, rooms []chatRoom) {
	s := p.chats()
	for _, room := range rooms {
		if ctx.Err() != nil {
			return
		}
		next, err := p.expireChat(ctx, room, now)
		if ctx.Err() != nil {
			return
		}

		s.lock.Lock()
		if err == nil {
			delete(s.removal.failed, room.Word)
		} else {
			failed := s.removal.failed[room.Word]
			next = now.Add(chatRetryIn(failed, err))
			s.removal.failed[room.Word] = failed + 1
		}
		s.removal.next[room.Word] = next
		s.lock.Unlock()
		if err != nil {
			p.API.LogWarn("Could not delete the old messages of a 24/7 stream's chat; trying again", "again_in", next.Sub(now).String(), "error", err.Error())
		}
	}
}

// expireChat removes what is over in one chat, and is when to look again.
func (p *Plugin) expireChat(ctx context.Context, room chatRoom, now time.Time) (time.Time, error) {
	ctx, cancel := context.WithTimeout(ctx, chatRemoveTime)
	defer cancel()

	channel, appErr := p.API.GetChannel(room.ChannelID)
	if appErr != nil && appErr.StatusCode != http.StatusNotFound {
		return time.Time{}, appErr
	}
	if appErr != nil || channel == nil || channel.DeleteAt != 0 || !room.ours(channel) {
		// An admin archived it, or did something else to it. Nobody can write in it any
		// more, or what is in it can't be removed, so it ends, and the next message is
		// in another one.
		return now.Add(chatExpireMost), p.endChat(room)
	}
	store, err := p.chatStore()
	if err != nil {
		return time.Time{}, err
	}

	sent := now.Add(-chatLasts).UnixMilli()
	ids, err := store.dueInChat(ctx, room, sent)
	if err != nil {
		return time.Time{}, fmt.Errorf("finding them: %w", err)
	}
	var left error
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return time.Time{}, err
		}
		if err := p.expirePost(room, id); err != nil {
			left = err
		}
	}
	if err := store.eraseInChat(ctx, room, sent); err != nil {
		return time.Time{}, fmt.Errorf("removing them from the database: %w", err)
	}
	if left != nil {
		return time.Time{}, left
	}
	s := p.chats()
	s.lock.Lock()
	s.forgetPosts(room.Word, sent)
	s.lock.Unlock()

	oldest, err := store.oldestInChat(ctx, room)
	if err != nil {
		return time.Time{}, fmt.Errorf("finding the next one: %w", err)
	}
	wait := chatExpireMost
	switch {
	case len(ids) > 0:
		// A change that was under way just then may have put one of them back.
		wait = chatExpireLeast
	case oldest > 0:
		wait = time.UnixMilli(oldest).Add(chatLasts).Sub(now)
	}

	return now.Add(min(max(wait, chatExpireLeast), chatExpireMost)), nil
}

// expirePost has Mattermost delete one message, and says so to whoever looks.
func (p *Plugin) expirePost(room chatRoom, id string) error {
	if appErr := p.API.DeletePost(id); appErr != nil {
		// Another node, or its writer, may have been faster.
		if _, gone := p.API.GetPost(id); gone == nil || gone.StatusCode != http.StatusNotFound {
			return appErr
		}
	}
	p.tellChat(room, map[string]any{"deleted": room.shownID(id)})

	return nil
}

func (p *Plugin) chatStore() (chatStore, error) {
	if store := p.chats().removal.store; store != nil {
		return store()
	}
	db, err := p.mattermostDB()
	if err != nil {
		return nil, err
	}

	return &purgeSQL{db: db}, nil
}

// chatRowHeld is the rest of chatRow for a chat that goes on: nobody can rename or
// remove its channel meanwhile, and messages can still be written in it.
const chatRowHeld = `
	FOR KEY SHARE OF c`

func chatDueSQL(room chatRoom, sent int64) string {
	return chatRow(room, "") + `
SELECT p.Id FROM Posts p WHERE ` + inChat("p", room) + ` AND p.DeleteAt = 0 AND p.CreateAt <= ` + strconv.FormatInt(sent, 10) + `
ORDER BY p.CreateAt
LIMIT ` + strconv.Itoa(chatPostsAtOnce)
}

// chatEraseSQL is chatPostsSQL for some of the messages.
func (s *purgeSQL) chatEraseSQL(room chatRoom, sent int64) string {
	return s.chatPostsSQL(room, chatRowHeld, ` AND p.DeleteAt > 0 AND p.CreateAt <= `+strconv.FormatInt(sent, 10))
}

func chatOldestSQL(room chatRoom) string {
	return chatRow(room, "") + `
SELECT COALESCE(MIN(p.CreateAt), 0) FROM Posts p WHERE ` + inChat("p", room)
}

func (s *purgeSQL) dueInChat(ctx context.Context, room chatRoom, sent int64) ([]string, error) {
	if err := room.named(); err != nil {
		return nil, err
	}
	var ids []string
	err := s.read(ctx, chatDueSQL(room, sent), func(rows *sql.Rows) error {
		var id string
		err := rows.Scan(&id)
		ids = append(ids, id)

		return err
	})

	return ids, err
}

func (s *purgeSQL) eraseInChat(ctx context.Context, room chatRoom, sent int64) error {
	if err := room.named(); err != nil {
		return err
	}
	if err := s.tables(ctx); err != nil {
		return err
	}
	for {
		gone, err := s.change(ctx, s.chatEraseSQL(room, sent))
		if err != nil {
			return err
		}
		if gone == 0 {
			return s.removeChatReactions(ctx, room, chatRowHeld)
		}
	}
}

func (s *purgeSQL) oldestInChat(ctx context.Context, room chatRoom) (int64, error) {
	if err := room.named(); err != nil {
		return 0, err
	}
	oldest := int64(0)
	err := s.read(ctx, chatOldestSQL(room), func(rows *sql.Rows) error { return rows.Scan(&oldest) })

	return oldest, err
}
