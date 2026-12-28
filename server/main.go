package main

import (
	"context"
	"net/http"

	"github.com/mattermost/mattermost/server/public/plugin"

	"github.com/vvilla-01/matty-plugin/server/gifwebp"
)

func main() {
	// The plugin starts itself once more to read a GIF, and that process is never the plugin.
	gifwebp.Child()

	plugin.ClientMain(&served{&Plugin{}})
}

// served is the plugin as Mattermost calls it. It differs in two things, both
// about whoever asked leaving before the answer is ready: a request's context
// never ends, and there is always an answer to write to (see answer).
//
// The context never did end, until a Mattermost and a plugin library that end
// it once whoever asked has gone. The work goes on as it always has: the
// handlers are written to finish what they begin (an account being connected,
// a move in voice, an update's bundle), and some of it answers other people
// too (a stream's picture is fetched once for everybody waiting on it).
type served struct{ *Plugin }

func (s *served) ServeHTTP(c *plugin.Context, w http.ResponseWriter, r *http.Request) {
	s.Plugin.ServeHTTP(c, &answer{ResponseWriter: w}, r.WithContext(context.WithoutCancel(r.Context())))
}

// answer is where a request's answer goes. Its headers can always be set.
//
// Mattermost's own has none, a nil map, when whoever asked has gone before
// they were first looked at: that is a question to Mattermost, which has hung
// up. Setting a header then panics, the refusal that should answer the panic
// does too, and that ends the plugin for everybody.
type answer struct {
	http.ResponseWriter
	header http.Header
}

func (a *answer) Header() http.Header {
	if a.header == nil {
		a.header = a.ResponseWriter.Header()
	}
	if a.header == nil {
		a.header = http.Header{}
	}

	return a.header
}
