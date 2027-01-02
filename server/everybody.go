package main

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/mattermost/mattermost/server/public/model"

	"github.com/vvilla-01/matty-plugin/server/ntfy"
)

// Let everybody in (LetEverybodyIn), the WHIP address (WhipURL) and how the
// server names people (displayNameOf).
//
// While Let everybody in is on, every active account that is neither a guest
// nor a bot, and has not linked a stream, is a member (accessMember): the
// panel and Matty open for them without a token. A member watches, upvotes
// clips and joins plans, and sees and chooses their own awards; their
// watching counts on Top Snoopers, biggest fans and the watching
// achievements as a linked person's does. What's on?, clipping, planning,
// preview pictures and connecting Twitch stay for linked people, and the
// server refuses them to members. A linked person is linked whatever the
// setting says, and a guest is let in only by the let-in list.
//
// /access and /me say "letIn" for a member, as for somebody on the list, so
// an app that knows only those words lets them watch; everybody and can say
// the rest.

const (
	// How long whether somebody is a member is taken as the answer. An
	// account that is deactivated loses its sessions anyway, and one made a
	// guest or a bot is rare.
	memberTTL = time.Minute

	// The words /access and /me list in can for a member.
	canVote   = "vote"
	canJoin   = "join"
	canAwards = "awards"
)

// memberSeen is what one lookup of an account found, and when.
type memberSeen struct {
	member bool
	at     time.Time
}

// memberOf is whether somebody is an active account that is neither a guest
// nor a bot, from a one-minute memory of the answer. An account Mattermost no
// longer has is not one. Any other failure is the store not answering: never
// remembered, and never a yes or a no.
func (p *Plugin) memberOf(userID string) (bool, error) {
	if userID == "" {
		return false, nil
	}

	c := p.accessCache()
	now := c.now()

	c.lock.Lock()
	seen, found := c.members[userID]
	epoch := c.epoch
	c.lock.Unlock()

	if found && !now.Before(seen.at) && now.Sub(seen.at) < memberTTL {
		return seen.member, nil
	}

	user, appErr := p.API.GetUser(userID)
	member := false
	switch {
	case appErr != nil && appErr.StatusCode == http.StatusNotFound:
	case appErr != nil:
		return false, errors.New(appErr.Error())
	case user == nil:
		return false, errors.New("no account came back")
	default:
		member = user.DeleteAt == 0 && !user.IsBot && !user.IsGuest()
	}

	c.lock.Lock()
	defer c.lock.Unlock()

	if epoch == c.epoch {
		if c.members == nil {
			c.members = map[string]memberSeen{}
		}
		if len(c.members) >= maxClipPeople {
			for other, old := range c.members {
				if now.Sub(old.at) >= memberTTL || now.Before(old.at) {
					delete(c.members, other)
				}
			}
		}
		c.members[userID] = memberSeen{member: member, at: now}
	}

	return member, nil
}

// memberNow is whether somebody not linked is a member right now: the
// setting on and their account one that counts. An account that cannot be
// read is not one, for the views that only word what may be pressed: the
// routes behind them ask again.
func (p *Plugin) memberNow(userID string) bool {
	if !p.getConfiguration().LetEverybodyIn {
		return false
	}

	member, err := p.memberOf(userID)

	return err == nil && member
}

// countsAsPerson is whether somebody's watching and votes count: linked, both
// link entries agreeing, or a member while Let everybody in is on. A link
// that cannot be read counts as none.
func (p *Plugin) countsAsPerson(userID string) bool {
	return p.hasLink(userID) || p.memberNow(userID)
}

// countsForSure is countsAsPerson with a read that fails as an error, never a
// no: for what is said of everybody at once, and for what is thrown away once
// somebody counts no longer.
func (p *Plugin) countsForSure(userID string) (bool, error) {
	key, err := p.linkOf(userID)
	if err != nil || key != "" || !p.getConfiguration().LetEverybodyIn {
		return key != "", err
	}

	return p.memberOf(userID)
}

// forgetAll drops every answer this node remembers and moves the epoch, for
// a change that is everybody's at once: Let everybody in switched.
func (c *accessStore) forgetAll() {
	c.lock.Lock()
	defer c.lock.Unlock()

	c.epoch++
	c.seen = map[string]accessSeen{}
	c.refused = map[string]accessRefusal{}
	c.members = map[string]memberSeen{}
}

// forgetAllLinks drops whether anybody counts, as forgetLink does for one
// person, so every vote is looked at again.
func (s *clipsStore) forgetAllLinks() {
	s.peopleLock.Lock()
	defer s.peopleLock.Unlock()

	s.linkEpoch++

	for userID, facts := range s.people {
		facts.linkKnown, facts.linked, facts.linkAt = false, false, time.Time{}
		facts.failedAt = time.Time{}
		s.people[userID] = facts
	}
}

// everybodyChanged is Let everybody in switched on or off: whatever this node
// remembers about anybody's access goes, members' votes are counted or not
// from now on, with Best Clipper and the kept clips worked out again, and
// every open client asks who it is again.
func (p *Plugin) everybodyChanged() {
	p.accessCache().forgetAll()
	p.clips().forgetAllLinks()
	p.recomputeBestClipperSoon()
	p.tellEverybodyMe()
}

// accessCan is what /access and /me add for a member: everybody, and what
// they may do beyond watching. Nothing for anybody else.
func accessCan(level access) (bool, []string) {
	if level != accessMember {
		return false, nil
	}

	return true, []string{canVote, canJoin, canAwards}
}

// whipFor is the WHIP address for somebody who may open the panel, linked or
// let in, while an admin has set one. Never for somebody locked.
func whipFor(level access, cfg *configuration) string {
	if level == accessLinked || level.letIn() {
		return cfg.WhipURL
	}

	return ""
}

// cleanWhipURL is the WHIP address as it is shown: spaces and a trailing
// slash trimmed, the scheme and host in lower case and the rest as typed (a
// Unicode host stays Unicode, so the copied address still resolves), and only
// an https address with a host and no user name, password, query or fragment,
// since everybody who can open the panel is shown it (a token pasted into it
// would be shown to them all). Anything else is "".
func cleanWhipURL(raw string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" || strings.ContainsAny(trimmed, " \t\r\n#?@") {
		return ""
	}

	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.Hostname() == "" ||
		parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || parsed.Opaque != "" {
		return ""
	}

	const scheme = "https://"
	if len(trimmed) < len(scheme) || !strings.EqualFold(trimmed[:len(scheme)], scheme) {
		return ""
	}
	host, path := trimmed[len(scheme):], ""
	if slash := strings.IndexByte(host, '/'); slash >= 0 {
		host, path = host[:slash], host[slash:]
	}

	return scheme + strings.ToLower(host) + path
}

// whipRefusedText is the log's one warning about a WHIP address that is not
// shown.
const whipRefusedText = "The WHIP address for streaming software is not shown: it must be an https address with a host, and no user name, password, query or fragment"

// peopleConfigured follows the settings of this file after a save: the name
// rule from Mattermost's own settings, one warning for a WHIP address that is
// not shown (once until it changes), and with the plugin running, every open
// client told when Let everybody in or the WHIP address changed, or whether
// people can set up streaming here (publishkeys.go). rawWhip is
// the WHIP address as saved, before it was cleaned.
func (p *Plugin) peopleConfigured(previous, cfg *configuration, rawWhip string, activated bool) {
	if mattermost := p.API.GetConfig(); mattermost != nil {
		setNameDisplay(mattermost.TeamSettings.TeammateNameDisplay)
	}

	rawWhip = strings.TrimSpace(rawWhip)
	if rawWhip != "" && cfg.WhipURL == "" && whipWarnedOf.Swap(rawWhip) != rawWhip {
		p.API.LogWarn(whipRefusedText)
	}
	if cfg.WhipURL != "" || rawWhip == "" {
		whipWarnedOf.Store("")
	}

	if !activated || previous == nil {
		return
	}

	if previous.LetEverybodyIn != cfg.LetEverybodyIn {
		p.everybodyChanged()
		if !cfg.LetEverybodyIn {
			p.goSafely("removing members' choices of awards", p.dropMemberAwardChoices)
		}
	} else if previous.WhipURL != cfg.WhipURL || previous.makesPublishKeys() != cfg.makesPublishKeys() {
		p.tellEverybodyMe()
	}
}

// whipWarnedOf is the WHIP address last warned of, so that a save of
// something else does not warn again.
var whipWarnedOf atomic.Value

func init() {
	whipWarnedOf.Store("")
	nameDisplay.Store("")
}

// nameDisplay is Mattermost's Teammate Name Display (Site Configuration,
// Users and Teams), which displayNameOf follows, so the faces, boards and
// medals name people the way posts do: "username", "nickname_full_name" or
// "full_name". Set on every save of the settings, which Mattermost makes for
// its own settings too. "" while it has not been read, and for a server that
// does not say, which names people by nickname, then full name, then
// username.
var nameDisplay atomic.Value

func setNameDisplay(rule *string) {
	if rule == nil {
		nameDisplay.Store("")
		return
	}

	nameDisplay.Store(*rule)
}

// maxDisplayName is how long a name can be: Mattermost takes a first and a last
// name of 64 characters each.
const maxDisplayName = model.UserFirstNameMaxRunes + 1 + model.UserLastNameMaxRunes

// displayNameOf is a person's name as Mattermost writes it beside their
// posts, by the server's Teammate Name Display; the username whenever the
// rule's own name is blank. It is always one line: Mattermost keeps the line
// breaks in a name, and this one goes onto cards, into lists and into what the
// plugin's bot says.
func displayNameOf(user *model.User) string {
	nickname := clampRunes(ntfy.PlainLine(user.Nickname), maxDisplayName)
	full := clampRunes(ntfy.PlainLine(user.FirstName+" "+user.LastName), maxDisplayName)

	rule, _ := nameDisplay.Load().(string)
	switch rule {
	case model.ShowUsername:
		return user.Username
	case model.ShowFullName:
		if full != "" {
			return full
		}

		return user.Username
	default:
		if nickname != "" {
			return nickname
		}
		if full != "" {
			return full
		}

		return user.Username
	}
}
