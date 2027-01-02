package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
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
// is what was made: a channel of that exact random name, created by the
// plugin's bot, and archived unless the chat goes on (chatRowHeld). That is part of each statement that
// removes anything (chatRow), not a look taken before it. A row that is
// anything else stays, and so does all that hangs on it. Whether the channel is
// private is not asked: made public by an admin it is the same one, and what is in
// it is to go all the more.
//
// A stream has ended when Broadcast Box's list, read to its end, has been
// without it for chatEndAfter. A streaming program that lost its connection is
// back long before that, and finds the chat as it was. So has one that began
// anew while nobody was looking, as the plugin or Broadcast Box was off: for that
// the plugin writes down when it last saw the stream (begunAnew).
//
// The chat of a 24/7 channel goes on instead where an admin has its messages deleted
// one by one (stream_chat_expire.go).

const (
	// chatEndAfter is how long a stream is gone before its chat is removed.
	chatEndAfter = 3 * time.Minute

	// chatEndUnseen is the same while nothing can be said of who is on the
	// air, as Broadcast Box does not answer. Nobody can watch then either.
	chatEndUnseen = 24 * time.Hour

	// chatSeenEvery is how often it is written down that a chat's stream is there.
	chatSeenEvery = time.Minute

	// chatEndUnwatched is how long a 24/7 channel's chat is kept without a word of
	// anybody who watches: after a stop of the plugin nobody knows who did.
	chatEndUnwatched = time.Hour

	// chatTickMost is the most that one look at the list counts for, unless they
	// are further apart (PollIntervalSeconds).
	chatTickMost = time.Minute

	// chatRemoveAfter is how long a chat that has ended is left alone, and longer
	// while something is being written in it here (writing), so that a message
	// that was under way is in it, and goes with it. By then the other nodes of a
	// cluster have read that it has ended.
	chatRemoveAfter = 2 * chatReadTTL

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

	// The chats whose messages go one by one (stream_chat_expire.go), by their word:
	// when each is gone through next, and how often that failed since it last worked.
	next   map[string]time.Time
	failed map[string]int

	// The database as that sees it, for the tests. nil is Mattermost's own.
	store func() (chatStore, error)
}

func (p *Plugin) startStreamChats() {
	s := p.chats()
	s.lock.Lock()
	defer s.lock.Unlock()

	s.removal.ctx, s.removal.cancel = context.WithCancel(duringJob(context.Background()))
	s.removal.tries, s.removal.again = map[string]int{}, map[string]time.Time{}
	s.removal.next, s.removal.failed = map[string]time.Time{}, map[string]int{}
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
// so its chat ends when nobody has watched it for as long, unless its messages go
// one by one: then it goes on, also while the channel is off the air, until the last
// of them has gone.
func (p *Plugin) followChats(streams []apiStream, now time.Time, ticked, whole bool) {
	doc, err := p.chatDocument(chatReadTTL)
	if err != nil {
		return
	}
	s := p.chats()
	terms := p.chatTerms()

	// Which streams somebody may be watching, whose chats go on, and whose end.
	here, stays, ending := map[string]bool{}, map[string]bool{}, map[string]bool{}
	listed, there := map[string]*apiStream{}, map[string]*apiStream{}
	var over []chatRoom
	for i := range streams {
		stream := &streams[i]
		if stream.Source != "" || stream.unread {
			continue
		}
		listed[stream.Handle] = stream
		room, found := doc.Rooms[stream.Handle]
		if found && room.begunAnew(stream, now, terms) {
			over, ending[stream.Handle] = append(over, room), true
		}
		here[stream.Handle] = !stream.AlwaysOn || stream.Viewers > 0
		stays[stream.Handle] = here[stream.Handle] || terms.oneByOne(stream)
		if found && stays[stream.Handle] && !ending[stream.Handle] && room.toNote(stream, now) {
			there[stream.Handle] = stream
		}
	}
	var lasting []chatRoom
	for handle, room := range doc.Rooms {
		stream := listed[handle]
		if ending[handle] || (stream != nil && !terms.oneByOne(stream)) || (stream == nil && !(terms.expires && room.Always)) {
			continue
		}
		stays[handle] = stream != nil || now.Sub(time.UnixMilli(room.Seen)).Abs() < chatLasts+terms.slack
		if room.ChannelID != "" {
			lasting = append(lasting, room)
		}
	}
	p.noteChats(doc, there, now)

	s.lock.Lock()
	if whole {
		for handle := range s.before {
			if !here[handle] {
				delete(s.before, handle)
			}
		}
		if !s.polled {
			s.polled = true
			for handle, watched := range here {
				if watched {
					s.before[handle] = true
				}
			}
		}
	}
	for handle := range s.away {
		if _, found := doc.Rooms[handle]; !found || stays[handle] || ending[handle] {
			delete(s.away, handle)
		}
	}
	if ticked {
		step := min(max(now.Sub(s.ticked), 0), max(chatTickMost, time.Duration(p.getConfiguration().PollIntervalSeconds)*time.Second))
		s.ticked = now
		for handle, room := range doc.Rooms {
			if stays[handle] {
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
	due := s.removal.due(lasting, now)
	s.lock.Unlock()

	for _, room := range over {
		if err := p.endChat(room); err != nil {
			p.API.LogWarn("Could not end the chat of a stream that is over; trying again", "error", err.Error())
		}
	}
	if len(over) > 0 || len(doc.Ended) > 0 || len(due) > 0 {
		p.removeFromChats(now, due)
	}
}

// begunAnew is whether a stream that is on the air is another one than that of this
// chat: it began longer after the chat's own was last there than that may be gone.
// A 24/7 channel's may have gone on all the while, so there it is enough that
// nobody is known to have watched for far longer. Where the messages of its chat go
// one by one it is the same one, whatever was in between, unless the chat is that of
// an ordinary stream from before.
func (room chatRoom) begunAnew(stream *apiStream, now time.Time, terms chatTerms) bool {
	if terms.oneByOne(stream) && room.Always {
		return false
	}
	last := time.UnixMilli(room.Seen)
	if stream.AlwaysOn && now.Sub(last) >= chatEndUnwatched {
		return true
	}
	began, err := time.Parse(time.RFC3339Nano, stream.StreamStart)
	if err != nil || room.Start == "" || stream.StreamStart == room.Start {
		return false
	}
	// Broadcast Box's clock may be ahead of this one.
	if began.After(now) {
		began = now
	}

	return began.Sub(last) >= chatEndAfter+terms.slack
}

// chatTerms is what the settings say of when a chat ends.
type chatTerms struct {
	// slack is how much longer ago than really a stream can have been seen last by
	// what is written down: that is done once a minute, and at the next look only.
	slack time.Duration

	// expires is whether the messages of 24/7 channels' chats go one by one.
	expires bool
}

func (p *Plugin) chatTerms() chatTerms {
	cfg := p.getConfiguration()

	return chatTerms{
		slack:   chatSeenEvery + time.Duration(cfg.PollIntervalSeconds)*time.Second,
		expires: cfg.AlwaysOnChatExpires,
	}
}

// oneByOne is whether the messages of this stream's chat go one by one.
func (terms chatTerms) oneByOne(stream *apiStream) bool {
	return terms.expires && stream.AlwaysOn
}

// chatRoomIn is the chat of a stream that is on the air, if it has one. Not that of
// the stream before it, which may still stand there when this is asked before the
// first look at the list, or after one that could write nothing down.
func (p *Plugin) chatRoomIn(doc *chatDoc, stream *apiStream) (chatRoom, bool) {
	room, found := doc.Rooms[stream.Handle]
	if !found || room.begunAnew(stream, p.chats().now(), p.chatTerms()) {
		return chatRoom{}, false
	}

	return room, true
}

// toNote is whether it is time to write down that the chat's stream is there. A
// clock that was ahead and is right again is one more reason.
func (room chatRoom) toNote(stream *apiStream, now time.Time) bool {
	return (stream.StreamStart != "" && stream.StreamStart != room.Start) || stream.AlwaysOn != room.Always ||
		now.Sub(time.UnixMilli(room.Seen)).Abs() >= chatSeenEvery
}

// noteChats writes down that the streams of these chats are there, and when each
// began: one that lost its connection begins again.
func (p *Plugin) noteChats(doc *chatDoc, there map[string]*apiStream, now time.Time) {
	if len(there) == 0 {
		return
	}
	err := p.changeChats(func(held *chatDoc) (bool, error) {
		changed := false
		for handle, stream := range there {
			room, found := held.Rooms[handle]
			if !found || room.Word != doc.Rooms[handle].Word || !room.toNote(stream, now) {
				continue
			}
			room.Seen, room.Always = now.UnixMilli(), stream.AlwaysOn
			if stream.StreamStart != "" {
				room.Start = stream.StreamStart
			}
			held.Rooms[handle], changed = room, true
		}

		return changed, nil
	})
	if err != nil {
		p.API.LogWarn("Could not note that a stream with a chat is on the air; trying again", "error", err.Error())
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

// removeFromChats starts a pass over the chats that are to be removed, and over the
// given ones, with messages that may be, unless one is under way.
func (p *Plugin) removeFromChats(now time.Time, due []chatRoom) {
	s := p.chats()
	s.lock.Lock()
	defer s.lock.Unlock()

	if s.removal.ctx == nil || s.removal.pass != nil {
		return
	}
	ctx, pass := s.removal.ctx, make(chan struct{})
	s.removal.pass = pass
	p.goSafely("removing what is over of the chats of streams", func() {
		defer func() {
			s.lock.Lock()
			s.removal.pass = nil
			s.lock.Unlock()
			close(pass)
		}()
		p.removeChats(ctx, now)
		p.expireChats(ctx, now, due)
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
		wait := s.busy[room.Word] > 0 || now.Before(s.removal.again[room.Word]) || now.Sub(time.UnixMilli(room.EndedAt)).Abs() < chatRemoveAfter
		s.lock.Unlock()
		if wait {
			continue
		}

		err := remove(ctx, room)
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			if forgot := p.forgetChat(room); forgot != nil {
				continue
			}
			s.lock.Lock()
			delete(s.removal.tries, room.Word)
			delete(s.removal.again, room.Word)
			s.forgetPosts(room.Word, math.MaxInt64)
			s.lock.Unlock()

			continue
		}

		s.lock.Lock()
		tries := s.removal.tries[room.Word]
		s.removal.tries[room.Word] = tries + 1
		pause := chatRetryIn(tries, err)
		s.removal.again[room.Word] = now.Add(pause)
		s.lock.Unlock()
		if errors.Is(err, errChatNotOurs) {
			if tries == 0 {
				p.API.LogError("The channel written down for a stream's chat is not as it was made, so nothing of it is removed. An admin may have renamed it. Delete it, or call it what it was called", "channel_id", room.ChannelID, "name", room.Name)
			}

			continue
		}
		p.API.LogWarn("Could not remove the chat of a stream that is over; trying again", "again_in", pause.String(), "error", err.Error())
	}
}

// chatRetryIn is how long after a try that failed, as so many did before it, the next
// one is made.
func chatRetryIn(tries int, err error) time.Duration {
	if errors.Is(err, errChatNotOurs) {
		// It is not let go of: somebody may give it its name back.
		return chatRetryMost
	}

	return min(chatRetryFirst<<min(tries, 10), chatRetryMost)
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
	return channel.Id == room.ChannelID && channel.Name == room.Name && channel.CreatorId == room.CreatorID &&
		(channel.Type == model.ChannelTypePrivate || channel.Type == model.ChannelTypeOpen)
}

// removeChat removes one chat. Archiving the channel first has Mattermost refuse
// edits, reactions and people in it, though no post of a plugin's (writing), and
// forget what it holds of it in memory; the rest is done in the database, for
// which the plugin API has no call.
func (p *Plugin) removeChat(ctx context.Context, room chatRoom) error {
	ctx, cancel := context.WithTimeout(ctx, chatRemoveTime)
	defer cancel()

	if room.ChannelID == "" {
		// Written down and perhaps not made.
		channel, appErr := p.API.GetChannelByName("", room.Name, true)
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

// chatRow is the chat's own row of Channels: what every statement about one begins
// with. rest is what else is asked of it, and how it is held for as long as the
// statement takes.
func chatRow(room chatRoom, rest string) string {
	return `WITH chat AS MATERIALIZED (
	SELECT c.Id FROM Channels c
	WHERE c.Id = ` + purgeList([]string{room.ChannelID}) + ` AND c.Name = ` + purgeList([]string{room.Name}) + `
	AND c.Type IN ('P', 'O') AND c.CreatorId = ` + purgeList([]string{room.CreatorID}) + rest + `
)`
}

// chatRowEnded is the rest for a chat that has ended.
const chatRowEnded = ` AND c.DeleteAt > 0
	FOR UPDATE OF c`

// inChat asks of a row that it is this chat's, and that the chat is as it was made.
// The channel's id is there in so many words: with "in what the other part found", the
// database can't tell how few rows it has to look through, and may take them all.
func inChat(alias string, room chatRoom) string {
	return alias + `.ChannelId = ` + purgeList([]string{room.ChannelID}) + ` AND EXISTS (SELECT 1 FROM chat)`
}

// chatPostsSQL removes some of a chat's messages, their older versions among
// them, with all that hangs on them, and answers with a row for each. No message
// of Matty's has a file there; the records of one that an admin put in by other
// means are marked as removeSQL marks them, and Database cleanup takes the file.
//
// rest is what else is asked of the chat (chatRow), and only of a message.
func (s *purgeSQL) chatPostsSQL(room chatRoom, rest, only string) string {
	return chatRow(room, rest) + `, may AS MATERIALIZED (
	SELECT p.Id FROM Posts p WHERE ` + inChat("p", room) + only + `
	LIMIT ` + strconv.Itoa(chatPostsAtOnce) + `
	FOR UPDATE OF p
` + s.hangingSQL(purgeByPost) + `), records AS (
	UPDATE FileInfo SET DeleteAt = ` + strconv.Itoa(purgeMessageGone) + ` WHERE PostId IN (SELECT Id FROM may)
)
DELETE FROM Posts p WHERE p.Id IN (SELECT Id FROM may) AND p.ChannelId IN (SELECT Id FROM chat)`
}

// chatChannelSQL removes the channel, once none of its messages is left. A file
// that was put into it and is in no message, such as a bookmark's, is marked too.
func (s *purgeSQL) chatChannelSQL(room chatRoom) string {
	return chatRow(room, chatRowEnded) + `, may AS MATERIALIZED (
	SELECT Id FROM chat WHERE NOT EXISTS (SELECT 1 FROM Posts p WHERE p.ChannelId = chat.Id)
` + s.hangingSQL(chatByChannel) + `), records AS (
	UPDATE FileInfo SET DeleteAt = ` + strconv.Itoa(purgeMessageGone) + ` WHERE ChannelId IN (SELECT Id FROM may) AND COALESCE(PostId, '') = ''
)
DELETE FROM Channels c WHERE c.Id IN (SELECT Id FROM may)`
}

var (
	errChatBadRoom = errors.New("what was written down for the chat is not a channel's")
	errChatLeft    = errors.New("the chat's channel is still there")
)

// named is an error unless what a statement would name the chat by is a channel's.
func (room chatRoom) named() error {
	if !model.IsValidId(room.ChannelID) || !model.IsValidId(room.CreatorID) || !chatNameRule.MatchString(room.Name) {
		return errChatBadRoom
	}

	return nil
}

// removeChat removes a chat's messages and then its channel, and answers nil
// once the channel is gone.
func (s *purgeSQL) removeChat(ctx context.Context, room chatRoom) error {
	if err := room.named(); err != nil {
		return err
	}
	if err := s.tables(ctx); err != nil {
		return err
	}

	for {
		gone, err := s.change(ctx, s.chatPostsSQL(room, chatRowEnded, ""))
		if err != nil {
			return fmt.Errorf("the chat's messages: %w", err)
		}
		if gone == 0 {
			break
		}
	}
	if err := s.removeChatReactions(ctx, room, chatRowEnded); err != nil {
		return err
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

// chatReactionsSQL removes the reactions in a chat whose message is gone. They go
// with it, except one that was being written just then.
func chatReactionsSQL(room chatRoom, rest string) string {
	return chatRow(room, rest) + `
DELETE FROM Reactions r WHERE ` + inChat("r", room) + ` AND NOT EXISTS (SELECT 1 FROM Posts p WHERE p.Id = r.PostId)`
}

func (s *purgeSQL) removeChatReactions(ctx context.Context, room chatRoom, rest string) error {
	if !s.have["Reactions"] {
		return nil
	}
	if _, err := s.change(ctx, chatReactionsSQL(room, rest)); err != nil {
		return fmt.Errorf("the reactions to what is gone: %w", err)
	}

	return nil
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
