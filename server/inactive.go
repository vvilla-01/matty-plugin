package main

import (
	"sort"
	"strings"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
)

// Inactive accounts (docs/inactive.md): an account nobody has used for a
// number of days has its password erased and is deactivated. Off until an
// admin switches it on.
//
// This file holds the settings as the feature reads them, what counts as
// using an account, and how long it has been. All of it is pure: the database
// reads are in inactive_store.go, the job in inactive_run.go and the System
// Console's route in inactive_api.go.

const (
	inactiveDefaultDays = 30
	inactiveMinDays     = 7
	inactiveMaxDays     = 36500

	// inactiveWait is how long after it is switched on, or the days are
	// lowered, the first account may go: time to read the card, and to put
	// somebody on the list.
	inactiveWait = 24 * time.Hour

	// inactiveAway is how long the job may go without a look before the
	// time between is one the plugin, or the server, was not running.
	inactiveAway = 2 * time.Hour

	// inactiveMostGaps is how many of those are kept.
	inactiveMostGaps = 100

	// inactiveRetry is how long an account that could not be deactivated is
	// left before it is tried again.
	inactiveRetry = 24 * time.Hour

	// inactiveMargin is how long after an attempt begins a change of the
	// account is still taken to be the attempt's own.
	inactiveMargin = time.Minute
)

// inactiveDays is how many days without activity an account is kept: at
// least seven, so that a slip of the keyboard cannot lock out everybody who
// had the weekend off.
func (c *configuration) inactiveDays() int {
	switch {
	case c.InactiveDays <= 0:
		return inactiveDefaultDays
	case c.InactiveDays < inactiveMinDays:
		return inactiveMinDays
	case c.InactiveDays > inactiveMaxDays:
		return inactiveMaxDays
	default:
		return c.InactiveDays
	}
}

func (c *configuration) inactiveLimit() int64 {
	return (time.Duration(c.inactiveDays()) * 24 * time.Hour).Milliseconds()
}

// notesLastSeen is whether this server notes when people were last on
// (lastseen.go): to show it, or to know who has not been.
func (c *configuration) notesLastSeen() bool {
	return c.LastSeen || c.EnableInactiveAccounts
}

// inactiveKept are the usernames on the list of accounts never deactivated,
// as Mattermost writes them: one a line, or with commas or spaces between,
// with or without the @. A line starting with # is a comment.
func inactiveKept(setting string) []string {
	var names []string
	seen := map[string]bool{}
	for _, line := range strings.Split(setting, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") {
			continue
		}
		for _, name := range strings.FieldsFunc(line, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\t' }) {
			name = strings.ToLower(strings.TrimPrefix(name, "@"))
			if name == "" || seen[name] {
				continue
			}
			seen[name] = true
			names = append(names, name)
		}
	}

	return names
}

// inactiveAccount is an active account that is a person's and signs in here,
// with every time Mattermost keeps that says it was used. All are in
// milliseconds, 0 for never.
type inactiveAccount struct {
	ID          string
	Username    string
	Roles       string
	AuthService string

	CreateAt  int64
	UpdateAt  int64 // its profile, password, or being active or not, was last changed
	LoginAt   int64
	StatusAt  int64 // the last activity its status knows of
	SessionAt int64 // the last request made with any session it still has
}

// systemAdmin is an account that is always left alone, so that nobody is
// locked out of their own server.
func (a inactiveAccount) systemAdmin() bool {
	return model.IsInRole(a.Roles, model.SystemAdminRoleId)
}

// ownPassword is whether the account signs in with a password Mattermost
// keeps, rather than through GitLab, LDAP, SAML or the like.
func (a inactiveAccount) ownPassword() bool {
	return a.AuthService == ""
}

// lastUsed is the newest sign that the account was used. A change of the
// account counts, so that one an admin has just activated again, or given a
// new password, starts afresh; except the change this feature made itself by
// erasing the password, when the deactivation after it did not go through.
func (a inactiveAccount) lastUsed(tried int64) int64 {
	last := max(a.CreateAt, a.LoginAt, a.StatusAt, a.SessionAt)
	if a.UpdateAt > tried {
		last = max(last, a.UpdateAt)
	}

	return last
}

// inactiveGap is a time the plugin was not running, which counts against
// nobody: they may have been unable to come.
type inactiveGap struct {
	From int64 `json:"from"`
	To   int64 `json:"to"`
}

// inactiveIdle is how long an account last used then has gone unused, without
// the times the plugin was not running.
func inactiveIdle(last, now int64, gaps []inactiveGap) int64 {
	idle := now - last
	for _, gap := range gaps {
		if from, to := max(gap.From, last), min(gap.To, now); to > from {
			idle -= to - from
		}
	}

	return idle
}

// inactiveState is what the feature remembers between looks, one document
// for the whole server.
type inactiveState struct {
	// Since is when the wait before the first deactivation began, 0 while
	// switched off, and Days what the days were at the last look.
	Since int64 `json:"since,omitempty"`
	Days  int   `json:"days,omitempty"`

	// Looked is when the last look was, and Gaps the times without one.
	Looked int64         `json:"looked,omitempty"`
	Gaps   []inactiveGap `json:"gaps,omitempty"`

	// Tried is when each account whose deactivation has not gone through was
	// last tried.
	Tried map[string]int64 `json:"tried,omitempty"`
}

// look brings the state up to now.
func (s *inactiveState) look(on bool, days int, now int64) {
	if !on {
		s.Since, s.Days, s.Looked = 0, 0, 0
		return
	}

	// The clock was ahead, and has been set back: a time that is not over
	// yet ends here.
	gaps := s.Gaps[:0]
	for _, gap := range s.Gaps {
		gap.To = min(gap.To, now)
		if gap.To > gap.From {
			gaps = append(gaps, gap)
		}
	}
	s.Gaps = gaps

	if s.Since == 0 || s.Since > now || days < s.Days {
		s.Since = now
	}
	s.Days = days

	if s.Looked != 0 && now-s.Looked > inactiveAway.Milliseconds() {
		s.Gaps = append(s.Gaps, inactiveGap{From: s.Looked, To: now})
		if len(s.Gaps) > inactiveMostGaps {
			s.Gaps = s.Gaps[len(s.Gaps)-inactiveMostGaps:]
		}
	}
	s.Looked = now
}

// starts is when the first account may go.
func (s *inactiveState) starts() int64 {
	return s.Since + inactiveWait.Milliseconds()
}

// away is the time without a look, all together.
func (s *inactiveState) away() int64 {
	total := int64(0)
	for _, gap := range s.Gaps {
		total += gap.To - gap.From
	}

	return total
}

// inactiveRow is an account the feature may deactivate, with when it was last
// used and when it goes if it is not used again.
type inactiveRow struct {
	inactiveAccount
	Last int64
	Due  int64
}

func inactiveRowOf(account inactiveAccount, last int64, limit int64, state *inactiveState, now int64) inactiveRow {
	due := max(now, now+limit-inactiveIdle(last, now, state.Gaps))
	if tried := state.Tried[account.ID]; tried != 0 {
		due = max(due, tried+inactiveRetry.Milliseconds())
	}

	return inactiveRow{inactiveAccount: account, Last: last, Due: due}
}

// inactiveCensus is every account looked at, and what became of it.
type inactiveCensus struct {
	// Rows may be deactivated, the ones that go first first.
	Rows []inactiveRow

	// Admins and Kept are how many are left alone as system admins and as
	// named on the list, and Unknown the names on the list that no active
	// account has.
	Admins  int
	Kept    int
	Unknown []string
}

func inactiveCensusOf(accounts []inactiveAccount, cfg *configuration, state *inactiveState, now int64) inactiveCensus {
	names := inactiveKept(cfg.InactiveKeep)
	kept := make(map[string]bool, len(names))
	for _, name := range names {
		kept[name] = true
	}

	var census inactiveCensus
	known := map[string]bool{}
	limit := cfg.inactiveLimit()
	for _, account := range accounts {
		name := strings.ToLower(account.Username)
		known[name] = true
		switch {
		case account.systemAdmin():
			census.Admins++
		case kept[name]:
			census.Kept++
		default:
			census.Rows = append(census.Rows, inactiveRowOf(account, account.lastUsed(state.Tried[account.ID]), limit, state, now))
		}
	}
	for _, name := range names {
		if !known[name] {
			census.Unknown = append(census.Unknown, name)
		}
	}
	sortInactive(census.Rows)

	return census
}

// sortInactive puts the accounts that go first first, and of those the ones
// longest unused.
func sortInactive(rows []inactiveRow) {
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Due != rows[j].Due {
			return rows[i].Due < rows[j].Due
		}
		if rows[i].Last != rows[j].Last {
			return rows[i].Last < rows[j].Last
		}

		return rows[i].Username < rows[j].Username
	})
}
