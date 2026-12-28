package main

// ntfyNotice is one notice for the server's ntfy topic.
type ntfyNotice struct {
	// Kind is what it is about, and which switch lets it out.
	Kind string

	// Title is plain text; Message is Markdown.
	Title, Message string

	// Priority is ntfy's, 1 (min) to 5 (max); 0 is the kind's own.
	Priority int

	// Tags are ntfy's: the names of emoji, or any other word.
	Tags []string
}

// The kinds of notice.
const (
	// ntfyKindCleanup is the report of a night's cleanup of old messages.
	ntfyKindCleanup = "cleanup"
)

// ntfySend sends a notice to the ntfy topic the admin set. It returns at once.
func (p *Plugin) ntfySend(_ ntfyNotice) {}
