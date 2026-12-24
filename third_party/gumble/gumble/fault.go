package gumble

import (
	"errors"
	"fmt"
	"runtime/debug"
)

// This file is not gumble's own: it was added in Matty Plugin's copy, with
// what ends a connection over what the server sent.

// ErrStateTooLarge is a server that described more users and channels, or more
// about them, than the client keeps (maxState). It ends the connection.
var ErrStateTooLarge = errors.New("gumble: the server described more users and channels than the client keeps")

// PanicError is a panic while a message from the server was handled. It ends
// the connection, and nothing else.
type PanicError struct {
	// The message's type.
	Message uint16
	// What the panic said, and where it happened.
	Value interface{}
	Stack []byte
}

// Error implements error.
func (e *PanicError) Error() string {
	return fmt.Sprintf("gumble: panic while handling a message of type %d: %v", e.Message, e.Value)
}

// handle handles one message from the server. An error is one that ends the
// connection: a message the client cannot use is ignored.
func (c *Client) handle(pType uint16, data []byte) (err error) {
	defer func() {
		if value := recover(); value != nil {
			err = &PanicError{Message: pType, Value: value, Stack: debug.Stack()}
		}
	}()

	if int(pType) >= len(handlers) {
		return nil
	}
	if list, ok := listMessages[pType]; ok && !c.asked[list].Load() {
		return nil
	}
	handlers[pType](c, data)
	if c.rejected != nil {
		return c.rejected
	}

	if stateMessages[pType] {
		return c.hold(len(data))
	}
	return nil
}

// change runs f, which changes the client's data, with that data locked. The
// lock is let go of however f ends.
func (c *Client) change(f func() error) error {
	c.volatile.Lock()
	defer c.volatile.Unlock()

	return f()
}

// The lists a server sends only when it is asked for them. One nobody asked
// for is not read: each entry takes far more memory than it does on the wire.
const (
	listACL = iota
	listBans
	listUsers

	listCount
)

var listMessages = map[uint16]int{
	10: listBans,
	13: listACL,
	14: listACL,
	18: listUsers,
}

// The messages that add to what the client keeps: channels, users, context
// actions and users' stats.
var stateMessages = map[uint16]bool{7: true, 9: true, 16: true, 22: true}

const (
	// maxState is how much the client keeps of what the server has told it,
	// in bytes: many times what the largest server has to tell, since long
	// comments, descriptions and pictures come only when asked for.
	maxState = 32 * 1024 * 1024

	// What a user, a channel or a context action takes besides its text, and
	// what one entry of a channel's links does.
	entrySize = 1024
	linkSize  = 64
)

// hold counts a message that added to what the client keeps, by the most it
// can have added. What is kept is measured only once the count reaches
// maxState, and may then be half of it, so that measuring stays rare.
func (c *Client) hold(size int) error {
	c.held += entrySize + linkSize*size
	if c.held <= maxState {
		return nil
	}

	c.held = c.stateSize()
	if c.held > maxState/2 {
		return ErrStateTooLarge
	}
	return nil
}

// stateSize is about how much memory the users, channels and context actions
// take. A user or channel that has gone counts for as long as another still
// points to it. It is called by the read routine alone, the only one that
// changes any of them.
func (c *Client) stateSize() int {
	size := 0
	users, channels := make(map[*User]bool), make(map[*Channel]bool)
	var waiting []*Channel

	addChannel := func(channel *Channel) {
		if channel == nil || channels[channel] {
			return
		}
		channels[channel] = true
		waiting = append(waiting, channel)
		size += entrySize + len(channel.Name) + len(channel.Description) + len(channel.DescriptionHash) + linkSize*len(channel.Links)
	}
	addUser := func(user *User) {
		if user == nil || users[user] {
			return
		}
		users[user] = true
		size += entrySize + len(user.Name) + len(user.Comment) + len(user.CommentHash) + len(user.Hash) + len(user.Texture) + len(user.TextureHash)
		if stats := user.Stats; stats != nil {
			size += entrySize + len(stats.Version.Release) + len(stats.Version.OS) + len(stats.Version.OSVersion) + len(stats.IP) + 4*len(stats.CELTVersions)
			for _, certificate := range stats.Certificates {
				size += entrySize + 4*len(certificate.Raw)
			}
		}
		addChannel(user.Channel)
	}

	addUser(c.Self)
	for _, user := range c.Users {
		addUser(user)
	}
	for _, channel := range c.Channels {
		addChannel(channel)
	}
	for len(waiting) > 0 {
		channel := waiting[len(waiting)-1]
		waiting = waiting[:len(waiting)-1]

		addChannel(channel.Parent)
		for _, child := range channel.Children {
			addChannel(child)
		}
		for _, link := range channel.Links {
			addChannel(link)
		}
		for _, user := range channel.Users {
			addUser(user)
		}
	}

	for _, action := range c.ContextActions {
		size += entrySize + len(action.Name) + len(action.Label)
	}

	return size
}
