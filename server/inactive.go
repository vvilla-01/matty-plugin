package main

import (
	"sort"
	"strings"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
)

// Inactive accounts (docs/inactive.md): an account nobody has used for a
// number of days has its password erased, and after more days without use is
// deactivated. Its owner is warned some days before each. Off until an admin
// switches it on.
//
// This file holds the settings as the feature reads them, what counts as
// using an account, and how long it has been. All of it is pure: the database
// reads are in inactive_store.go, the job in inactive_run.go, the warnings in
// inactive_warn.go and the System Console's route in inactive_api.go.

const (
	inactiveDefaultDays           = 30
	inactiveDefaultDeactivateDays = 60
	inactiveMinDays               = 7
	inactiveMaxDays               = 36500

	// inactiveWait is how long after it is switched on, the days are lowered,
	// the warnings are switched off or somebody is taken off the list the
	// first account may be touched, or its owner warned: time to read the
	// card, and to put somebody on the list.
	inactiveWait = 24 * time.Hour

	// inactiveAway is how long the job may go without a look before the
	// time between is one the plugin, or the server, was not running.
	inactiveAway = 2 * time.Hour

	// inactiveMostGaps is how many of those are kept.
	inactiveMostGaps = 100

	// inactiveRetry is how long an account whose password could not be
	// erased, or that could not be deactivated, is left before it is tried
	// again.
	inactiveRetry = 24 * time.Hour

	// inactiveMargin is how long after an attempt begins a change of the
	// account is still taken to be the attempt's own.
	inactiveMargin = time.Minute
)

// inactiveDays is after how many days without activity an account's password
// is erased.
func (c *configuration) inactiveDays() int {
	return inactiveDaysOf(c.InactiveDays, inactiveDefaultDays)
}

// inactiveDeactivateDays is after how many it is deactivated: never before its
// password is erased, whatever the settings say. So a server that had more
// days than the default before there were two settings goes on as it did.
func (c *configuration) inactiveDeactivateDays() int {
	return max(c.inactiveDays(), inactiveDaysOf(c.InactiveDeactivateDays, inactiveDefaultDeactivateDays))
}

// inactiveDaysOf is a number of days as it counts: at least seven, so that a
// slip of the keyboard cannot lock out everybody who had the weekend off.
func inactiveDaysOf(days, usual int) int {
	if days <= 0 {
		return usual
	}

	return min(max(days, inactiveMinDays), inactiveMaxDays)
}

// inactiveLimits are the numbers of days in milliseconds: until the password is
// erased, until the account is deactivated, and how long before either its
// owner is warned, 0 for not at all.
type inactiveLimits struct {
	Password   int64
	Deactivate int64
	Warn       int64
}

func (c *configuration) inactiveLimits() inactiveLimits {
	day := (24 * time.Hour).Milliseconds()

	return inactiveLimits{
		Password:   int64(c.inactiveDays()) * day,
		Deactivate: int64(c.inactiveDeactivateDays()) * day,
		Warn:       int64(c.inactiveWarnDays()) * day,
	}
}

// unwarned are the same days with nobody warned.
func (l inactiveLimits) unwarned() inactiveLimits {
	l.Warn = 0

	return l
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

// inactiveAccount is an active account of this server, with every time that
// Mattermost keeps on it and that says it was used. All are in milliseconds, 0
// for never.
type inactiveAccount struct {
	ID          string
	Username    string
	Roles       string
	AuthService string

	Bot bool

	// Password is whether it has a password here, never which.
	Password bool

	// Token and App are whether a program may be using it: it has a personal
	// access token that is good, or an app is connected to it (OAuth).
	Token bool
	App   bool

	// AppAt is until when the sign-in of an app connected to it was good, now
	// at the latest. It is good for a month or so at a time, and the app may
	// sign in again only when it next has something to do.
	AppAt int64

	CreateAt int64
	UpdateAt int64 // its profile, password, or being active or not, was last changed
	LoginAt  int64
	StatusAt int64 // the last activity its status knows of

	// SessionAt is the last time any session it still has connected, opened a
	// channel, wrote, or read who is who. Mattermost notes no other request.
	SessionAt int64
}

// systemAdmin is an account that is always left alone, so that nobody is
// locked out of their own server.
func (a inactiveAccount) systemAdmin() bool {
	return model.IsInRole(a.Roles, model.SystemAdminRoleId)
}

// ownPassword is whether the account signs in with a password Mattermost
// keeps, rather than through GitLab, LDAP, SAML or the like, and has one:
// after it was erased there is none until its owner or an admin sets another.
func (a inactiveAccount) ownPassword() bool {
	return a.AuthService == "" && a.Password
}

// fromLDAP is an account the company's directory decides over. Mattermost lets
// no admin activate one, so this deactivates none.
func (a inactiveAccount) fromLDAP() bool {
	return a.AuthService == model.UserAuthServiceLdap
}

// usedByProgram is an account that may be in daily use without a sign of it:
// Mattermost keeps no time for most of what a token or a connected app does.
func (a inactiveAccount) usedByProgram() bool {
	return a.Token || a.App
}

// lastUsed is the newest sign that the account was used. A change of the
// account counts, so that one an admin has just activated again, or given a
// new password, starts afresh; except the change this feature made itself by
// erasing the password. When the account had last been used by then is
// remembered, since its sessions went with the password.
func (a inactiveAccount) lastUsed(tried inactiveAttempt) int64 {
	last := max(a.CreateAt, a.LoginAt, a.SessionAt, tried.Last)
	if a.UpdateAt > tried.At || a.passwordSince(tried) {
		last = max(last, a.UpdateAt)
	}
	if !a.shut(tried) {
		last = max(last, a.StatusAt)
	}

	return last
}

// noPassword is whether the account would need a password to sign in and has
// none, since it was erased.
func (a inactiveAccount) noPassword() bool {
	return a.AuthService == "" && !a.Password
}

// shut is whether nobody can have used the account since something was last
// done to it: it has no password any more, and no session. A tab that had
// stood open for weeks closes with its session, and Mattermost writes that down
// as activity, which it is not.
func (a inactiveAccount) shut(tried inactiveAttempt) bool {
	return tried.At != 0 && a.noPassword() && a.SessionAt == 0
}

// passwordSince is whether somebody has set a new password since this feature
// erased the old one, however soon after.
func (a inactiveAccount) passwordSince(tried inactiveAttempt) bool {
	return tried.Reset && a.Password
}

// inactiveAttempt is the last thing done to an account that is active still:
// until when a change of the account is taken to be this feature's own, and
// when the account had last been used.
type inactiveAttempt struct {
	At   int64 `json:"at"`
	Last int64 `json:"last"`

	// Reset is that its password was erased, as was to be, and nothing has
	// failed since. Without it, it is tried again in a day.
	Reset bool `json:"reset,omitempty"`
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
	// Since is when the wait before anybody is touched began, 0 while
	// switched off. Days and DeactivateDays are what the days were at the
	// last look; 4.12.0 had only the first, and deactivated after those.
	// WarnDays is how many days ahead people were warned then, 0 for not at
	// all.
	Since          int64 `json:"since,omitempty"`
	Days           int   `json:"days,omitempty"`
	DeactivateDays int   `json:"deactivateDays,omitempty"`
	WarnDays       int   `json:"warnDays,omitempty"`

	// Looked is when the last look was, and Gaps the times without one.
	Looked int64         `json:"looked,omitempty"`
	Gaps   []inactiveGap `json:"gaps,omitempty"`

	// Tried is the last thing done to each account that is active still: its
	// password erased, or an attempt that has not gone through.
	Tried map[string]inactiveAttempt `json:"tried,omitempty"`

	// Warned is the last warning of each account that is active still and has
	// not been used since.
	Warned map[string]inactiveWarning `json:"warned,omitempty"`

	// Kept is the accounts the list protects, by id, with the name each has
	// on it. So one that changes its username stays protected, and one taken
	// off the list is noticed.
	Kept map[string]string `json:"kept,omitempty"`

	// Programs is when a look last found that a program may be using an
	// account. One whose token is replaced or runs out has its days from
	// then: until that moment nobody could tell whether it was in use.
	Programs map[string]int64 `json:"programs,omitempty"`
}

// lastUsed is the newest sign that an account was used, and of one that a
// program may have been using, until when.
func (s *inactiveState) lastUsed(account inactiveAccount) int64 {
	last := account.lastUsed(s.Tried[account.ID])
	if !account.usedByProgram() {
		last = max(last, account.AppAt, s.Programs[account.ID])
	}

	return last
}

// leavesAlone is whether an account is never touched as it is now.
func (s *inactiveState) leavesAlone(account inactiveAccount) bool {
	return account.Bot || account.systemAdmin() || account.fromLDAP() || account.usedByProgram() || s.Kept[account.ID] != ""
}

// look brings the state up to now.
func (s *inactiveState) look(on bool, days, deactivateDays, warnDays int, now int64) {
	if !on {
		s.Since, s.Days, s.DeactivateDays, s.WarnDays, s.Looked = 0, 0, 0, 0, 0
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

	if s.Since == 0 || s.Since > now || days < s.Days || deactivateDays < max(s.Days, s.DeactivateDays) || (warnDays == 0 && s.WarnDays > 0) {
		s.Since = now
	}
	s.Days, s.DeactivateDays, s.WarnDays = days, deactivateDays, warnDays

	if s.Looked != 0 && now-s.Looked > inactiveAway.Milliseconds() {
		s.Gaps = append(s.Gaps, inactiveGap{From: s.Looked, To: now})
		if len(s.Gaps) > inactiveMostGaps {
			s.Gaps = s.Gaps[len(s.Gaps)-inactiveMostGaps:]
		}
	}
	s.Looked = now
}

// inactiveRename is somebody on the list whose username is another by now.
type inactiveRename struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// keep brings what is remembered of single accounts up to now. Kept is the
// accounts the list names. One whose username has changed since stays under
// the name it has on the list, also while it is deactivated, and is returned.
// The names no active account has are returned too. When somebody is taken off
// the list, the wait starts again.
func (s *inactiveState) keep(accounts []inactiveAccount, names []string, now int64) (renamed []inactiveRename, unknown []string) {
	byID, byName := make(map[string]inactiveAccount, len(accounts)), make(map[string]inactiveAccount, len(accounts))
	for _, account := range accounts {
		byID[account.ID] = account
		byName[strings.ToLower(account.Username)] = account
	}

	kept, listed := map[string]string{}, map[string]bool{}
	for _, name := range names {
		listed[name] = true
		if account, ok := byName[name]; ok && !account.Bot {
			kept[account.ID] = name
		}
	}

	moved := map[string]bool{}
	for id, name := range s.Kept {
		account, active := byID[id]
		switch {
		case kept[id] != "":
		case listed[name]:
			kept[id] = name
			if active {
				moved[name] = true
				renamed = append(renamed, inactiveRename{From: name, To: account.Username})
			}
		case !active:
		case !account.systemAdmin() && !account.fromLDAP():
			s.Since = now
		}
	}
	sort.Slice(renamed, func(i, j int) bool { return renamed[i].From < renamed[j].From })

	for _, name := range names {
		if _, ok := byName[name]; !ok && !moved[name] {
			unknown = append(unknown, name)
		}
	}
	s.Kept = kept
	s.remember(byID, now)

	return renamed, unknown
}

// remember brings Programs, Tried and Warned up to now. What was done to an
// account is forgotten when it is not active any more, is left alone by now, or
// has been used since, so that it starts afresh and a failure long after is a
// new one. So is the warning its owner had, when it was used or is not active.
func (s *inactiveState) remember(accounts map[string]inactiveAccount, now int64) {
	for id, tried := range s.Tried {
		account, active := accounts[id]
		tried.At = min(tried.At, now+inactiveMargin.Milliseconds())
		if !active || s.leavesAlone(account) || s.lastUsed(account) > tried.At || account.passwordSince(tried) {
			delete(s.Tried, id)
		} else {
			s.Tried[id] = tried
		}
	}

	programs := map[string]int64{}
	for id, account := range accounts {
		at := min(s.Programs[id], now)
		if account.usedByProgram() && !account.Bot {
			at = now
		}
		if at > account.lastUsed(s.Tried[id]) {
			programs[id] = at
		}
	}
	s.Programs = programs

	// Being left alone for a while takes back nothing of what a warning said.
	for id, warning := range s.Warned {
		if account, active := accounts[id]; !active || s.lastUsed(account) > warning.Last {
			delete(s.Warned, id)
		}
	}
}

// starts is when the first account may go: a day of running after Since.
func (s *inactiveState) starts() int64 {
	starts := s.Since + inactiveWait.Milliseconds()
	for _, gap := range s.Gaps {
		if gap.From < starts && gap.To > s.Since {
			starts += gap.To - max(gap.From, s.Since)
		}
	}

	return starts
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
// used and what becomes of it if it is not used again: when its password is
// erased, 0 when it has none here, and when it is deactivated.
type inactiveRow struct {
	inactiveAccount
	Last         int64
	PasswordAt   int64
	DeactivateAt int64

	// WarnAt is when its owner is warned next, 0 for not again. Warning is
	// the last one that still holds.
	WarnAt  int64
	Warning inactiveWarning

	// again is whether a new warning repeats one because of a long outage.
	again bool
}

func inactiveRowOf(account inactiveAccount, last int64, limits inactiveLimits, state *inactiveState, now int64) inactiveRow {
	idle := inactiveIdle(last, now, state.Gaps)
	row := inactiveRow{inactiveAccount: account, Last: last, DeactivateAt: now + limits.Deactivate - idle}
	if account.ownPassword() {
		row.PasswordAt = now + limits.Password - idle
	}
	row.warnFirst(limits.Warn, state, now)

	earliest := now
	if tried, ok := state.Tried[account.ID]; ok && !tried.Reset {
		earliest = max(now, tried.At+inactiveRetry.Milliseconds())
	}
	if row.PasswordAt != 0 {
		row.PasswordAt = max(row.PasswordAt, earliest)
	}
	row.DeactivateAt = max(row.DeactivateAt, row.PasswordAt, earliest)

	return row
}

// next is when something is done to the account first.
func (r inactiveRow) next() int64 {
	if r.PasswordAt != 0 {
		return min(r.PasswordAt, r.DeactivateAt)
	}

	return r.DeactivateAt
}

// due is whether something is to be done to the account by then, or its owner
// warned.
func (r inactiveRow) due(by int64) bool {
	return r.next() <= by || r.warnDue(by)
}

func (r inactiveRow) warnDue(by int64) bool {
	return r.WarnAt != 0 && r.WarnAt <= by
}

// inactiveCensus is every account looked at, and what became of it.
type inactiveCensus struct {
	// Rows may be deactivated, the ones to do something to first first.
	// Programs would be among them, and are left alone because a program may
	// be using them, so that nobody is warned.
	Rows     []inactiveRow
	Programs []inactiveRow

	// Admins, Kept and LDAP are how many are left alone as system admins, as
	// named on the list and because the directory decides over them.
	Admins int
	Kept   int
	LDAP   int
}

// inactiveCensusOf goes by a state brought up to now, Kept included.
func inactiveCensusOf(accounts []inactiveAccount, limits inactiveLimits, state *inactiveState, now int64) inactiveCensus {
	var census inactiveCensus
	for _, account := range accounts {
		row := inactiveRowOf(account, state.lastUsed(account), limits, state, now)
		switch {
		case account.Bot:
		case account.systemAdmin():
			census.Admins++
		case state.Kept[account.ID] != "":
			census.Kept++
		case account.fromLDAP():
			census.LDAP++
		case account.usedByProgram():
			census.Programs = append(census.Programs, inactiveRowOf(account, row.Last, limits.unwarned(), state, now))
		default:
			census.Rows = append(census.Rows, row)
		}
	}
	sortInactive(census.Rows)
	sortInactive(census.Programs)

	return census
}

// sortInactive puts the accounts to do something to first first, and of those
// the ones longest unused.
func sortInactive(rows []inactiveRow) {
	sort.SliceStable(rows, func(i, j int) bool {
		if a, b := rows[i].next(), rows[j].next(); a != b {
			return a < b
		}
		if rows[i].Last != rows[j].Last {
			return rows[i].Last < rows[j].Last
		}

		return rows[i].Username < rows[j].Username
	})
}
