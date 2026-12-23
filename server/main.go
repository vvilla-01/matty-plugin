package main

import (
	"context"
	"net/http"

	"github.com/mattermost/mattermost/server/public/plugin"
)

func main() {
	plugin.ClientMain(&served{&Plugin{}})
}

// served is the plugin as Mattermost calls it. It differs in one thing: a
// request's context never ends.
//
// It never did, until a Mattermost and a plugin library that end it once
// whoever asked has gone. The work goes on as it always has: the handlers are
// written to finish what they begin (an account being connected, a move in
// voice, an update's bundle), and some of it answers other people too (a
// stream's picture is fetched once for everybody waiting on it).
type served struct{ *Plugin }

func (s *served) ServeHTTP(c *plugin.Context, w http.ResponseWriter, r *http.Request) {
	s.Plugin.ServeHTTP(c, w, r.WithContext(context.WithoutCancel(r.Context())))
}
