package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strconv"
	"strings"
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

	// While something is wrong, that is kept in the store afresh this often.
	// When it has not been for ntfyWatchGone, nobody was looking.
	ntfyWatchEvery = 10 * time.Minute
	ntfyWatchGone  = 30 * time.Minute

	// ntfyRightEvery is how often a server of a cluster keeps that it sees
	// something right that they share.
	ntfyRightEvery = 2 * time.Minute

	// ntfyDiskEvery is how often the disk is looked at. It is nearly full
	// with a twentieth of it left, or ntfyDiskLeft if that is less.
	ntfyDiskEvery = 5 * time.Minute
	ntfyDiskPart  = 20
	ntfyDiskLeft  = 10 << 30

	// ntfyDiskWait is how long a look waits for the answer. A network drive
	// whose server is away may never give one.
	ntfyDiskWait = 2 * time.Second
)

// ntfyWatched is what the servers have told ntfy of, kept so that it is told
// once.
type ntfyWatched struct {
	// The versions that ran when somebody last looked, and the newest of the
	// plugin that was told to be out.
	Plugin     string `json:"plugin,omitempty"`
	Mattermost string `json:"mattermost,omitempty"`
	Offered    string `json:"offered,omitempty"`

	// Troubles are what is wrong now and was told, by the name of what.
	Troubles map[string]ntfyOpenTrouble `json:"troubles,omitempty"`

	// Right is when a server of the cluster last saw something right that they
	// share, by the name of what.
	Right map[string]int64 `json:"right,omitempty"`
}

// ntfyOpenTrouble is trouble somebody was told of: since when, which server
// told of it, and when it was last seen still to be so.
type ntfyOpenTrouble struct {
	Since  int64  `json:"since"`
	Seen   int64  `json:"seen"`
	Server string `json:"server"`
}

// watched is whether somebody was looking all the while.
func (t ntfyOpenTrouble) watched(now time.Time) bool {
	return ntfyWithin(now, t.Seen, ntfyWatchGone)
}

// ntfyWithin is whether at, in ms, is less than d from now. One further ahead
// was written by a clock that was wrong.
func ntfyWithin(now time.Time, at int64, d time.Duration) bool {
	return now.Sub(time.UnixMilli(at)).Abs() < d
}

// ntfyWatching is what this server sees. Only the loop touches it.
type ntfyWatching struct {
	// forgotten is whether the troubles in the store were taken out since
	// telling of them was switched off.
	forgotten bool

	// wrong is since when each thing is wrong, and right when this server last
	// kept that it is right.
	wrong, right map[string]time.Time
}

// ntfyFinding is how one thing is.
type ntfyFinding struct {
	// used is whether this server uses it at all, and unsure that it cannot
	// tell just now.
	used, unsure bool
	wrong        bool

	// words are for the notice, when it is wrong. A %s in them is for how long.
	words string
}

// ntfyWatchedThings are the things looked at every minute. What is shared is one
// and the same for every server of a cluster, and wrong only when no server
// sees it right: only one of them can be connected to Mumble.
var ntfyWatchedThings = []struct {
	key         string
	shared      bool
	wrong, over string

	// look says how it is. told is whether it was told to be wrong.
	look func(p *Plugin, cfg *configuration, told bool) ntfyFinding
}{
	{"streams", true, "Broadcast Box does not answer", "Broadcast Box answers again", (*Plugin).ntfyLookAtStreams},
	{"voice", true, "No connection to the voice server", "Connected to the voice server again", (*Plugin).ntfyLookAtVoice},
	{"disk", false, "The disk is nearly full", "There is room on the disk again", (*Plugin).ntfyLookAtDisk},
	{"files", false, "The plugin's files were changed", "The plugin's files are as released again", (*Plugin).ntfyLookAtFiles},
}

func (p *Plugin) ntfyLookAtStreams(cfg *configuration, _ bool) ntfyFinding {
	p.pollFailLock.Lock()
	defer p.pollFailLock.Unlock()

	return ntfyFinding{
		used:  cfg.validate() == nil,
		wrong: p.pollFails > 0,
		words: "The list of streams could not be read for %s. The panel tells system admins why.",
	}
}

func (p *Plugin) ntfyLookAtVoice(cfg *configuration, _ bool) ntfyFinding {
	return ntfyFinding{
		used:  cfg.needsMumble(),
		wrong: !p.getVoice().connected,
		words: "There has been no connection to Mumble for %s. The panel tells system admins why.",
	}
}

// ntfyDisk is the last look at the disk. Only the loop touches it.
type ntfyDisk struct {
	at    time.Time
	found ntfyFinding

	// asked is where the answer comes, while one is waited for.
	asked chan ntfyRoom
}

type ntfyRoom struct {
	free, total uint64
	ok          bool
}

// ntfyLookAtDisk is the disk Mattermost keeps its files on, when that is one
// of this machine's.
func (p *Plugin) ntfyLookAtDisk(_ *configuration, told bool) ntfyFinding {
	r := p.ntfys()
	d, now := &r.disk, r.now()
	if d.asked == nil {
		if !d.at.IsZero() && now.Sub(d.at).Abs() < ntfyDiskEvery {
			return d.found
		}
		d.at, d.found = now, ntfyFinding{}
		server := p.API.GetConfig()
		if server == nil || server.FileSettings.Directory == nil || server.FileSettings.DriverName == nil || *server.FileSettings.DriverName != "local" {
			return d.found
		}

		// On its own, so that a drive that never answers holds up no notice,
		// and never twice at a time.
		asked, directory := make(chan ntfyRoom, 1), *server.FileSettings.Directory
		d.asked = asked
		p.goSafely("asking how full the disk is", func() {
			defer close(asked)
			free, total, ok := r.freeSpace(directory)
			asked <- ntfyRoom{free: free, total: total, ok: ok}
		})
	}

	timer := time.NewTimer(r.diskWait)
	defer timer.Stop()
	select {
	case room := <-d.asked:
		d.asked, d.found = nil, room.finding(told)
	case <-timer.C:
		d.found = ntfyFinding{unsure: true}
	}

	return d.found
}

// finding is what the room left means. After it was told, it takes a little
// more before it counts as right again, or it would go to and fro.
func (r ntfyRoom) finding(told bool) ntfyFinding {
	if !r.ok || r.total == 0 {
		return ntfyFinding{unsure: true}
	}
	least := min(r.total/ntfyDiskPart, ntfyDiskLeft)
	if told {
		least += least / 4
	}

	return ntfyFinding{
		used:  true,
		wrong: r.free < least,
		words: fmt.Sprintf("%s of %s are left where Mattermost keeps its files.", gigabytes(r.free), gigabytes(r.total)),
	}
}

func (p *Plugin) ntfyLookAtFiles(*configuration, bool) ntfyFinding {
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

// ntfyLook is the minute's look at everything that can go wrong. What was told
// is in the store alone, for every server and over a restart.
func (p *Plugin) ntfyLook() {
	cfg, r := p.getConfiguration(), p.ntfys()
	w := &r.watch
	if !cfg.ntfyTells(ntfyKindTrouble) {
		// Trouble that begins or ends meanwhile is not told, so what was told
		// before would be wrong once it is switched on again.
		if !w.forgotten {
			*w = ntfyWatching{forgotten: p.ntfyForgetTroubles()}
		}
		return
	}
	if w.wrong == nil {
		*w = ntfyWatching{wrong: map[string]time.Time{}, right: map[string]time.Time{}}
	}
	watched, err := readNtfyDoc[ntfyWatched](p, kvNtfyWatch)
	if err != nil {
		return
	}

	now, here, cluster := r.now(), ntfyThisServer(), p.ntfyInCluster()
	for _, thing := range ntfyWatchedThings {
		open, told := watched.Troubles[thing.key]
		// Whether this server speaks of the same thing as the one that told: a
		// server of a cluster has its own disk. For another's it speaks once
		// that server is gone.
		same := thing.shared || !cluster || open.Server == here
		mine := same || !open.watched(now)
		found := thing.look(p, cfg, told && same)
		if found.unsure {
			continue
		}

		switch {
		case !found.used:
			// Something that is not used any more is not right again either.
			delete(w.wrong, thing.key)
			if told && mine {
				p.ntfyTroubleOver(thing.key, open, now)
			}

		case found.wrong:
			since, already := w.wrong[thing.key]
			if !already {
				since = now
				w.wrong[thing.key] = now
			}
			if right := time.UnixMilli(watched.Right[thing.key]); thing.shared && cluster && !right.After(now) && since.Before(right.Add(ntfyRightEvery)) {
				// This server may never have been the one with the connection.
				// Another had it until then, so it was wrong only since.
				since = right.Add(ntfyRightEvery)
			}
			if told && open.watched(now) {
				if mine && !ntfyWithin(now, open.Seen, ntfyWatchEvery) {
					p.ntfyTroubleStill(thing.key, now)
				}
				continue
			}
			if now.Sub(since) < ntfyWrongFor || !p.ntfyTroubleOpen(thing.key, here, since, now) {
				continue
			}
			p.ntfySend(ntfyNotice{
				Kind: ntfyKindTrouble, Title: thing.wrong, Message: strings.Replace(found.words, "%s", minutesWords(now.Sub(since)), 1),
				Replaces: p.ntfyName(thing.key),
			})

		default:
			delete(w.wrong, thing.key)
			if thing.shared && cluster && now.Sub(w.right[thing.key]).Abs() >= ntfyRightEvery && p.ntfyStillRight(thing.key, now) {
				w.right[thing.key] = now
			}
			if !told || !mine || !p.ntfyTroubleOver(thing.key, open, now) {
				continue
			}
			took := "It took " + minutesWords(now.Sub(time.UnixMilli(open.Since))) + "."
			if !open.watched(now) {
				took = "How long it took is not known."
			}
			p.ntfySend(ntfyNotice{
				Kind: ntfyKindTrouble, Title: thing.over, Message: took,
				Priority: 3, Tags: []string{"white_check_mark"}, Replaces: p.ntfyName(thing.key),
			})
		}
	}
}

func (p *Plugin) ntfyInCluster() bool {
	server := p.API.GetConfig()

	return server != nil && server.ClusterSettings.Enable != nil && *server.ClusterSettings.Enable
}

// changeNtfyWatched changes what was told, and is whether it was changed and
// kept. When it is not, the next look tries again.
func (p *Plugin) changeNtfyWatched(change func(watched *ntfyWatched) bool) bool {
	changed := false
	_, err := changeNtfyDoc(p, kvNtfyWatch, func(watched *ntfyWatched) bool {
		changed = change(watched)

		return changed
	})
	if err != nil {
		p.API.LogWarn("Could not keep what ntfy is told of; it is tried again", "error", err.Error())
		return false
	}

	return changed
}

// ntfyTroubleOpen keeps that something is wrong, and is whether this server is
// to tell of it: nobody has, and no server sees it right.
func (p *Plugin) ntfyTroubleOpen(key, here string, since, now time.Time) bool {
	return p.changeNtfyWatched(func(watched *ntfyWatched) bool {
		if open, told := watched.Troubles[key]; told && open.watched(now) {
			return false
		}
		if right, seen := watched.Right[key]; seen && ntfyWithin(now, right, ntfyWrongFor) {
			return false
		}
		if watched.Troubles == nil {
			watched.Troubles = map[string]ntfyOpenTrouble{}
		}
		watched.Troubles[key] = ntfyOpenTrouble{Since: since.UnixMilli(), Seen: now.UnixMilli(), Server: here}

		return true
	})
}

// ntfyTroubleStill keeps that some trouble goes on.
func (p *Plugin) ntfyTroubleStill(key string, now time.Time) {
	p.changeNtfyWatched(func(watched *ntfyWatched) bool {
		open, told := watched.Troubles[key]
		if told {
			open.Seen = now.UnixMilli()
			watched.Troubles[key] = open
		}

		return told
	})
}

// ntfyTroubleOver forgets some trouble, and is whether this server was the one
// that did.
func (p *Plugin) ntfyTroubleOver(key string, was ntfyOpenTrouble, now time.Time) bool {
	return p.changeNtfyWatched(func(watched *ntfyWatched) bool {
		if open, told := watched.Troubles[key]; !told || open.Since != was.Since {
			return false
		}
		delete(watched.Troubles, key)
		watched.seenRight(key, now)

		return true
	})
}

// ntfyStillRight keeps that this server sees something right.
func (p *Plugin) ntfyStillRight(key string, now time.Time) bool {
	return p.changeNtfyWatched(func(watched *ntfyWatched) bool {
		watched.seenRight(key, now)

		return true
	})
}

func (w *ntfyWatched) seenRight(key string, now time.Time) {
	if w.Right == nil {
		w.Right = map[string]int64{}
	}
	w.Right[key] = now.UnixMilli()
}

// ntfyForgetTroubles forgets all trouble that was told, and is whether none is
// left.
func (p *Plugin) ntfyForgetTroubles() bool {
	_, err := changeNtfyDoc(p, kvNtfyWatch, func(watched *ntfyWatched) bool {
		had := len(watched.Troubles) > 0
		watched.Troubles, watched.Right = nil, nil

		return had
	})

	return err == nil
}

// ntfyUnsaid forgets that something was told when its notice will not go out
// after all. If it is still so, the next look tells it again.
func (p *Plugin) ntfyUnsaid(items []ntfyItem) {
	names := map[string]bool{}
	for _, item := range items {
		if item.Kind == ntfyKindTrouble || item.Kind == ntfyKindUpdates {
			names[item.ID] = true
		}
	}
	if len(names) == 0 {
		return
	}

	p.changeNtfyWatched(func(watched *ntfyWatched) bool {
		changed := false
		for key := range watched.Troubles {
			if names[p.ntfyName(key)] {
				delete(watched.Troubles, key)
				changed = true
			}
		}
		if watched.Offered != "" && names[p.ntfyName(ntfyNameOut)] {
			watched.Offered, changed = "", true
		}

		return changed
	})
}

// ntfyThisServer tells the servers of a cluster apart, also after a restart.
func ntfyThisServer() string {
	name, err := os.Hostname()
	if err != nil {
		return ""
	}

	return name
}

// ntfyNameOut is the name for that a newer version is out.
const ntfyNameOut = "out"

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
			Message:  "Install it in System Console > Plugins > Matty > Updates. [What is new](" + page + ")",
			Replaces: p.ntfyName(ntfyNameOut),
		})
	}
}

// ntfyInactiveNotice is what a look for inactive accounts did, in numbers and
// with no names, and whether there is anything to tell.
func ntfyInactiveNotice(entries []inactiveEntry) (ntfyNotice, bool) {
	o := inactiveOutcomeOf(entries)
	gone, reset, notGone, notReset := len(o.Gone), len(o.Reset), len(o.NotGone), len(o.NotReset)

	notice := ntfyNotice{Kind: ntfyKindInactive}
	const who = "Who, and how to let somebody back in: System Console > Plugins > Matty > Inactive accounts."
	switch {
	case gone > 0:
		notice.Title = historyPlural(gone, "inactive account", "inactive accounts") + " deactivated"
		notice.Message = fmt.Sprintf("After %d days without activity. ", o.Gone[0].Days)
		if reset > 0 {
			notice.Message += fmt.Sprintf("%s reset, after %d days. ", inactivePasswords(reset, "other was", "others were"), o.Reset[0].Days)
		}
	case reset > 0:
		notice.Title = inactivePasswordOf(reset) + historyPlural(reset, "inactive account", "inactive accounts") + " reset"
		notice.Message = fmt.Sprintf("After %d days without activity. An account nobody uses for %d days is deactivated. ", o.Reset[0].Days, o.Reset[0].deactivateDays)
	case notGone > 0:
		notice.Title = historyPlural(notGone, "inactive account", "inactive accounts") + " could not be deactivated"
		notice.Message = "It is tried again every day. "
		notGone = 0
	case notReset > 0:
		notice.Title = inactivePasswordOf(notReset) + historyPlural(notReset, "inactive account", "inactive accounts") + " could not be reset"
		notice.Message = "It is tried again every day. "
		notReset = 0
	default:
		return notice, false
	}
	if notGone > 0 {
		notice.Message += historyPlural(notGone, "other", "others") + " could not be deactivated. "
	}
	if notReset > 0 {
		notice.Message += inactivePasswords(notReset, "other", "others") + " could not be reset. "
	}
	notice.Message += who

	return notice, true
}

// inactivePasswordOf begins a title with "Password of " or "Passwords of ".
func inactivePasswordOf(n int) string {
	if n == 1 {
		return "Password of "
	}

	return "Passwords of "
}
