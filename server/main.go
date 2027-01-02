package main

import (
	"context"
	"net/http"
	"os"

	"github.com/mattermost/mattermost/server/public/plugin"
)

func main() {
	plugin.ClientMain(&served{&Plugin{}})
}

// served is the plugin as Mattermost calls it. It differs in three things. What
// a library prints goes nowhere (see OnActivate). The other two are about
// whoever asked leaving before the answer is ready: a request's context never
// ends, and there is always an answer to write to (see answer).
//
// The context never did end, until a Mattermost and a plugin library that end
// it once whoever asked has gone. The work goes on as it always has: the
// handlers are written to finish what they begin (an account being connected,
// a move in voice, an update's bundle), and some of it answers other people
// too (a stream's picture is fetched once for everybody waiting on it).
type served struct{ *Plugin }

// printed is the standard output that OnActivate takes away. It is kept, so that
// Mattermost's end of it is never closed.
var printed *os.File

// OnActivate also takes the standard output away. Mattermost writes all that
// arrives there into its log. The plugin itself logs through p.API, so it would
// only be the lines that a library prints while it works. The trace of a crash
// goes to the standard error, which stays as it is.
//
// Not in main: Mattermost's library greets Mattermost on the standard output,
// and only then is the plugin activated.
func (s *served) OnActivate() error {
	takeStandardOutput()

	return s.Plugin.OnActivate()
}

func takeStandardOutput() {
	if printed != nil {
		return
	}
	nowhere, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		return
	}

	printed, os.Stdout = os.Stdout, nowhere
}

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
