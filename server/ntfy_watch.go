package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/vvilla-01/matty-plugin/server/release"
)

// What the plugin tells ntfy of by itself: that something has been wrong for a
// while and that it is right again, that a newer version is out or runs since
// this start, and that unused accounts were deactivated. None of it names a
// person, and nothing of what somebody wrote goes along: whoever runs the ntfy
// server can read it.

const (
	kvNtfyWatch = "ntfy_watch"

	// ntfyWrongFor is how long something is wrong before it is told, so that
	// a restart next door is not.
	ntfyWrongFor = 5 * time.Minute

	// A server that sees some trouble says so in the store this often. When
	// it has not for ntfyWatchGone, another server that sees it takes over.
	ntfyWatchEvery = 10 * time.Minute
	ntfyWatchGone  = 30 * time.Minute

	// ntfyDiskEvery is how often the disk is looked at. It is nearly full
	// with a twentieth of it left, or ntfyDiskLeft if that is less.
	ntfyDiskEvery = 5 * time.Minute
	ntfyDiskPart  = 20
	ntfyDiskLeft  = 10 << 30
)

// ntfyWatched is what the servers have told ntfy of, kept so that it is told
// once.
type ntfyWatched struct {
	// The versions that ran when somebody last looked, and the newest of the
	// plugin that was told to be out.
	Plugin     string `json:"plugin,omitempty"`
	Mattermost string `json:"mattermost,omitempty"`
	Offered    string `json:"offered,omitempty"`

	// Troubles are what is wrong now, by the name of what.
	Troubles map[string]ntfyOpenTrouble `json:"troubles,omitempty"`
}

// ntfyOpenTrouble is trouble somebody was told of: since when, which server
// told of it, and when that server last still saw it.
type ntfyOpenTrouble struct {
	Since  int64  `json:"since"`
	Seen   int64  `json:"seen"`
	Server string `json:"server"`
}

// ntfyWatching is what this server sees. Only the loop touches it.
type ntfyWatching struct {
	// read is whether open holds what an earlier run of this server left.
	read bool

	// since is since when each thing is wrong, and open which this server has
	// told of, with when it last said in the store that it still is.
	since map[string]time.Time
	open  map[string]time.Time

	diskAt  time.Time
	diskNow ntfyFinding
}

// ntfyFinding is how one thing is.
type ntfyFinding struct {
	// used is whether this server uses it at all, and can tell.
	used  bool
	wrong bool

	// words are for the notice, when it is wrong.
	words string
}

// ntfyWatchedThings are the things looked at every minute.
var ntfyWatchedThings = []struct {
	key         string
	wrong, over string
	look        func(p *Plugin, cfg *configuration, w *ntfyWatching) ntfyFinding
}{
	{"streams", "Broadcast Box does not answer", "Broadcast Box answers again", (*Plugin).ntfyLookAtStreams},
	{"voice", "No connection to the voice server", "Connected to the voice server again", (*Plugin).ntfyLookAtVoice},
	{"disk", "The disk is nearly full", "There is room on the disk again", (*Plugin).ntfyLookAtDisk},
	{"files", "The plugin's files were changed", "The plugin's files are as released again", (*Plugin).ntfyLookAtFiles},
}

func (p *Plugin) ntfyLookAtStreams(cfg *configuration, _ *ntfyWatching) ntfyFinding {
	p.pollFailLock.Lock()
	defer p.pollFailLock.Unlock()

	return ntfyFinding{
		used:  cfg.validate() == nil,
		wrong: p.pollFails > 0,
		words: "The list of streams could not be read for %s. The panel tells system admins why.",
	}
}

func (p *Plugin) ntfyLookAtVoice(cfg *configuration, _ *ntfyWatching) ntfyFinding {
	return ntfyFinding{
		used:  cfg.needsMumble(),
		wrong: !p.getVoice().connected,
		words: "There has been no connection to Mumble for %s. The panel tells system admins why.",
	}
}

// ntfyLookAtDisk is the disk Mattermost keeps its files on, when that is one
// of this machine's.
func (p *Plugin) ntfyLookAtDisk(_ *configuration, w *ntfyWatching) ntfyFinding {
	now := p.ntfys().now()
	if !w.diskAt.IsZero() && now.Sub(w.diskAt) < ntfyDiskEvery {
		return w.diskNow
	}

	w.diskAt, w.diskNow = now, ntfyFinding{}
	server := p.API.GetConfig()
	if server == nil || server.FileSettings.Directory == nil || server.FileSettings.DriverName == nil || *server.FileSettings.DriverName != "local" {
		return w.diskNow
	}
	free, total, ok := p.ntfys().freeSpace(*server.FileSettings.Directory)
	if !ok || total == 0 {
		return w.diskNow
	}

	least := min(total/ntfyDiskPart, ntfyDiskLeft)
	if _, told := w.open["disk"]; told {
		// A little more before it counts as right again, or it would go to
		// and fro.
		least += least / 4
	}
	w.diskNow = ntfyFinding{
		used:  true,
		wrong: free < least,
		words: fmt.Sprintf("%s of %s are left where Mattermost keeps its files.", gigabytes(free), gigabytes(total)),
	}

	return w.diskNow
}

func (p *Plugin) ntfyLookAtFiles(*configuration, *ntfyWatching) ntfyFinding {
	return ntfyFinding{
		used:  p.ownRelease().State != release.Unsigned,
		wrong: p.ownRelease().State == release.Altered,
		words: "What Mattermost runs as this plugin is not what was released. The panel tells system admins which file it is.",
	}
}

func gigabytes(bytes uint64) string {
	return strconv.FormatFloat(float64(bytes)/(1<<30), 'f', 1, 64) + " GB"
}

// minutesWords is a time in words, to the minute.
func minutesWords(d time.Duration) string {
	minutes := int(d.Round(time.Minute) / time.Minute)
	switch {
	case minutes < 1:
		return "less than a minute"
	case minutes < 120:
		return historyPlural(minutes, "minute", "minutes")
	case minutes < 48*60:
		return historyPlural(minutes/60, "hour", "hours")
	default:
		return historyPlural(minutes/(24*60), "day", "days")
	}
}

// ntfyLook is the minute's look at everything that can go wrong.
func (p *Plugin) ntfyLook() {
	cfg, r := p.getConfiguration(), p.ntfys()
	w := &r.watch
	if !cfg.ntfyTells(ntfyKindTrouble) {
		*w = ntfyWatching{}
		return
	}

	here := ntfyThisServer()
	if !w.read {
		watched, err := readNtfyDoc[ntfyWatched](p, kvNtfyWatch)
		if err != nil {
			return
		}
		*w = ntfyWatching{read: true, since: map[string]time.Time{}, open: map[string]time.Time{}}
		for key, trouble := range watched.Troubles {
			if trouble.Server == here {
				w.open[key] = time.UnixMilli(trouble.Seen)
				w.since[key] = time.UnixMilli(trouble.Since)
			}
		}
	}

	now := r.now()
	for _, thing := range ntfyWatchedThings {
		found := thing.look(p, cfg, w)
		seen, open := w.open[thing.key]
		since, wrong := w.since[thing.key]
		if found.used && found.wrong {
			if !wrong {
				since = now
				w.since[thing.key] = now
			}
			if (!open && now.Sub(since) >= ntfyWrongFor) || (open && now.Sub(seen) >= ntfyWatchEvery) {
				mine, news := p.ntfyTroubleOpen(thing.key, here, since, now)
				if mine {
					w.open[thing.key] = now
				}
				if news {
					words := found.words
					if thing.key == "streams" || thing.key == "voice" {
						words = fmt.Sprintf(words, minutesWords(now.Sub(since)))
					}
					p.ntfySend(ntfyNotice{Kind: ntfyKindTrouble, Title: thing.wrong, Message: words, Replaces: p.ntfyName(thing.key)})
				}
			}
			continue
		}

		delete(w.since, thing.key)
		if !open || !p.ntfyTroubleOver(thing.key, here) {
			continue
		}
		delete(w.open, thing.key)
		// Something that is not used any more is not right again either.
		if found.used {
			p.ntfySend(ntfyNotice{
				Kind: ntfyKindTrouble, Title: thing.over, Message: "It took " + minutesWords(now.Sub(since)) + ".",
				Priority: 3, Tags: []string{"white_check_mark"}, Replaces: p.ntfyName(thing.key),
			})
		}
	}
}

// ntfyTroubleOpen keeps that something is wrong: whether this server is the
// one that tells of it, and whether nobody has been told yet.
func (p *Plugin) ntfyTroubleOpen(key, here string, since, now time.Time) (mine, news bool) {
	_, err := changeNtfyDoc(p, kvNtfyWatch, func(watched *ntfyWatched) bool {
		mine, news = true, false
		open, known := watched.Troubles[key]
		switch {
		case !known || (open.Server != here && now.Sub(time.UnixMilli(open.Seen)) >= ntfyWatchGone):
			news = true
			open = ntfyOpenTrouble{Since: since.UnixMilli(), Server: here}
		case open.Server != here:
			mine = false
			return false
		}
		open.Seen = now.UnixMilli()
		if watched.Troubles == nil {
			watched.Troubles = map[string]ntfyOpenTrouble{}
		}
		watched.Troubles[key] = open

		return true
	})
	if err != nil {
		p.API.LogWarn("Could not keep that ntfy is told of trouble; it is tried again", "error", err.Error())
		return false, false
	}

	return mine, news
}

// ntfyTroubleOver forgets some trouble, and is whether it is forgotten.
func (p *Plugin) ntfyTroubleOver(key, here string) bool {
	_, err := changeNtfyDoc(p, kvNtfyWatch, func(watched *ntfyWatched) bool {
		if open, known := watched.Troubles[key]; !known || open.Server != here {
			return false
		}
		delete(watched.Troubles, key)

		return true
	})
	if err != nil {
		p.API.LogWarn("Could not keep that some trouble is over; it is tried again", "error", err.Error())
	}

	return err == nil
}

// ntfyThisServer tells the servers of a cluster apart, also after a restart.
func ntfyThisServer() string {
	name, err := os.Hostname()
	if err != nil {
		return ""
	}

	return name
}

// ntfyName is a name for what a notice is about, of this Mattermost's own:
// another one may send to the same topic.
func (p *Plugin) ntfyName(about string) string {
	sum := sha256.Sum256([]byte(p.siteURL()))

	return "matty-" + hex.EncodeToString(sum[:4]) + "-" + about
}

// ntfyStarted is what a start may have to tell.
func (p *Plugin) ntfyStarted() {
	if !p.getConfiguration().EnableNtfy {
		return
	}

	p.ntfyVersions(true)
	p.ntfySend(ntfyNotice{
		Kind: ntfyKindStarts, Title: p.brandName() + " has started",
		Message: "Version " + runningVersion() + ", on Mattermost " + p.API.GetServerVersion() + ". It starts with Mattermost, when it is updated or switched on, and after it has crashed.",
	})
}

// ntfyVersions notes which versions run, and tells of one that is another than
// the last time. When ntfy has only just been switched on there is nothing to
// tell.
func (p *Plugin) ntfyVersions(tell bool) {
	plugin, mattermost := runningVersion(), p.API.GetServerVersion()
	var before ntfyWatched
	_, err := changeNtfyDoc(p, kvNtfyWatch, func(watched *ntfyWatched) bool {
		before = *watched
		watched.Plugin, watched.Mattermost = plugin, mattermost

		return before.Plugin != plugin || before.Mattermost != mattermost
	})
	if err != nil {
		p.API.LogWarn("Could not note which versions run, to tell ntfy of a change", "error", err.Error())
		return
	}

	if tell && before.Plugin != "" && before.Plugin != plugin {
		notice := ntfyNotice{Kind: ntfyKindUpdates, Title: updateProduct + " " + plugin + " is running", Message: "It was " + before.Plugin + " before."}
		if newerVersion(plugin, before.Plugin) {
			notice.Message += " [What is new](" + p.updates().page(plugin) + ")"
		}
		p.ntfySend(notice)
	}
	if tell && before.Mattermost != "" && before.Mattermost != mattermost {
		p.ntfySend(ntfyNotice{Kind: ntfyKindUpdates, Title: "Mattermost " + mattermost + " is running", Message: "It was " + before.Mattermost + " before."})
	}
}

// ntfyTellUpdate tells of a newer version of the plugin, once for the whole
// server.
func (p *Plugin) ntfyTellUpdate(version, page string) {
	if !p.getConfiguration().ntfyTells(ntfyKindUpdates) {
		return
	}

	news := false
	_, err := changeNtfyDoc(p, kvNtfyWatch, func(watched *ntfyWatched) bool {
		news = watched.Offered != version
		watched.Offered = version

		return news
	})
	if err != nil {
		p.API.LogWarn("Could not note that ntfy is told of a newer version; the next look tries again", "error", err.Error())
		return
	}
	if news {
		p.ntfySend(ntfyNotice{
			Kind: ntfyKindUpdates, Title: updateProduct + " " + version + " is out",
			Message: "Install it in System Console > Plugins > Matty > Updates. [What is new](" + page + ")",
		})
	}
}

// ntfyInactiveNotice is what a look for inactive accounts did, in numbers and
// with no names, and whether there is anything to tell.
func ntfyInactiveNotice(entries []inactiveEntry) (ntfyNotice, bool) {
	gone, failed, days := 0, 0, 0
	for _, entry := range entries {
		switch {
		case entry.Error == "":
			gone, days = gone+1, entry.Days
		case !entry.again:
			failed++
		}
	}

	notice := ntfyNotice{Kind: ntfyKindInactive}
	const who = "Who, and how to let somebody back in: System Console > Plugins > Matty > Inactive accounts."
	switch {
	case gone > 0:
		notice.Title = historyPlural(gone, "inactive account", "inactive accounts") + " deactivated"
		notice.Message = fmt.Sprintf("After %d days without activity. ", days)
		if failed > 0 {
			notice.Message += historyPlural(failed, "other", "others") + " could not be deactivated. "
		}
		notice.Message += who
	case failed > 0:
		notice.Title = historyPlural(failed, "inactive account", "inactive accounts") + " could not be deactivated"
		notice.Message = "It is tried again every day. " + who
	default:
		return notice, false
	}

	return notice, true
}
