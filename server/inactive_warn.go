package main

import (
	"errors"
	"fmt"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
)

// Warnings (docs/inactive.md, "The warning"): some days before an account's
// password is erased, and again before it is deactivated, the plugin's bot
// writes to its owner what becomes of it on which day, and how to keep it.
//
// Somebody who stays away does not see the message in the app, and somebody
// who opens the app is back. So what counts is that Mattermost sends an email
// about it, and a push notification to a phone, as about any direct message.
//
// The days a warning names are kept, and nothing is done before them. So an
// account that is overdue when all this is switched on has its days from the
// warning. A message that could not be sent is tried again every day, and holds
// nothing up.

const (
	inactiveDefaultWarnDays = 7

	// inactiveWarnSlack is how much later than the warning said something may
	// be done without another warning, when a higher number of days or a long
	// outage makes it later. Short outages make it later too, in all by as
	// much as they add up to, and that needs none.
	inactiveWarnSlack = 24 * time.Hour

	// After an outage longer than inactiveWarnLong nothing of what was warned
	// of before it is done for inactiveWarnBack: people may have been unable
	// to come.
	inactiveWarnLong = 24 * time.Hour
	inactiveWarnBack = 12 * time.Hour

	// inactiveWarnAhead is how far ahead the clock of the server that sent a
	// warning may have been. A warning from further ahead than that was dated
	// by a clock that has been set right since.
	inactiveWarnAhead = time.Hour
)

// inactiveWarnDays is how many days before the password is erased, and before
// the account is deactivated, its owner is warned: 0 for not at all, and at most
// half of the days until the first, so that nobody is warned of being away who
// has only just left.
func (c *configuration) inactiveWarnDays() int {
	if !c.InactiveWarn {
		return 0
	}
	days := c.InactiveWarnDays
	if days <= 0 {
		days = inactiveDefaultWarnDays
	}

	return min(days, c.inactiveDays()/2)
}

// inactiveWarning is the last warning of an account's owner.
type inactiveWarning struct {
	// At is when it was sent, or last tried, and Last when the account had
	// last been used by then.
	At   int64 `json:"at"`
	Last int64 `json:"last"`

	// Password and Deactivate are when it said the password is erased and the
	// account deactivated, 0 for what it did not warn of.
	Password   int64 `json:"password,omitempty"`
	Deactivate int64 `json:"deactivate,omitempty"`

	// Again is that it repeats another one because of a long outage. That is
	// done once: a server that is off every weekend would warn for ever.
	Again bool `json:"again,omitempty"`

	// Sent is whether the message went out. Without it, it is tried again a
	// day after At.
	Sent bool `json:"sent,omitempty"`
}

// about is whether a warning is about the time an account has now gone unused.
func (w inactiveWarning) about(last, now int64) bool {
	return w.Last >= last && w.At <= now+inactiveWarnAhead.Milliseconds()
}

// warnFirst puts what is done to an account off until its owner has been warned
// of it, and until the day the warning named, or for a while after a long outage
// since. A warning does not hold any more for a day that was over when the wait
// last began, or when what it warned of comes a good deal later by now. For one
// that already repeats another, a long outage does not make it later.
func (r *inactiveRow) warnFirst(warn int64, state *inactiveState, now int64) {
	warning := state.Warned[r.ID]
	if !warning.about(r.Last, now) {
		warning = inactiveWarning{}
	}

	from := max(now, state.starts())
	outages, back := state.outagesSince(warning.At, now)
	if back != 0 {
		back += inactiveWarnBack.Milliseconds()
	}
	step := func(at, named int64) int64 {
		if named != 0 {
			later := at - outages - named
			at = max(at, named, back)
			if named >= state.Since && later <= inactiveWarnSlack.Milliseconds() {
				if warning.Again || back-named <= inactiveWarnSlack.Milliseconds() {
					r.Warning, r.again = warning, r.again || warning.Again
					return at
				}
				r.again = true
			}
		}
		if warn == 0 {
			return at
		}
		warnAt := max(from, at-warn)
		r.warnBy(warnAt)

		return warnAt + warn
	}
	if r.PasswordAt != 0 {
		r.PasswordAt = step(r.PasswordAt, warning.Password)
	}
	r.DeactivateAt = step(r.DeactivateAt, warning.Deactivate)

	if warn != 0 && r.Warning.At != 0 && !r.Warning.Sent {
		r.warnBy(warning.At + inactiveRetry.Milliseconds())
	}
}

// outagesSince is how much the outages since a warning add up to, and when the
// last long one ended, 0 without one.
func (s *inactiveState) outagesSince(warned, now int64) (all, back int64) {
	for _, gap := range s.Gaps {
		away := min(gap.To, now) - max(gap.From, warned)
		all += max(away, 0)
		if away > inactiveWarnLong.Milliseconds() {
			back = max(back, gap.To)
		}
	}

	return all, back
}

func (r *inactiveRow) warnBy(at int64) {
	if r.WarnAt == 0 || at < r.WarnAt {
		r.WarnAt = at
	}
}

// warning is the one to send now. It warns of both steps when the warning of
// the second would have to go out before the first is done.
func (r inactiveRow) warning(warn, now int64) inactiveWarning {
	warning := inactiveWarning{At: now, Last: r.Last, Password: r.PasswordAt, Again: r.again}
	if r.PasswordAt == 0 || r.DeactivateAt-warn <= r.PasswordAt {
		warning.Deactivate = r.DeactivateAt
	}

	return warning
}

// warnInactive warns an account's owner. As with what is done to an account,
// it is noted first, and it does not begin when that is not possible or the
// account is not to be touched any more.
func (p *Plugin) warnInactive(row inactiveRow, limits inactiveLimits, look *inactiveState) bool {
	warning := row.warning(limits.Warn, p.inactives().now().UnixMilli())
	note := func(state *inactiveState) {
		if state.Warned == nil {
			state.Warned = map[string]inactiveWarning{}
		}
		state.Warned[row.ID] = warning
	}
	if !p.beginInactive(row.ID, look, note) {
		return false
	}

	if err := p.sendInactiveWarning(row, warning); err != nil {
		p.API.LogWarn("Could not warn the owner of an inactive account; it is tried again in a day", "user_id", row.ID, "error", err.Error())
		return true
	}
	p.API.LogInfo("Warned the owner of an inactive account", "user_id", row.ID, "last_used", row.Last, "password_erased_at", warning.Password, "deactivated_at", warning.Deactivate)

	// Whether or not the note is read back: a read replica may not have it yet.
	warning.Sent = true
	if _, err := p.changeInactiveState(note); err != nil {
		p.API.LogWarn("Could not keep that the owner of an inactive account was warned, so they are warned again in a day", "user_id", row.ID, "error", err.Error())
	}

	return true
}

// sendInactiveWarning is the direct message.
func (p *Plugin) sendInactiveWarning(row inactiveRow, warning inactiveWarning) error {
	botID := p.getBotUserID()
	if botID == "" {
		return errors.New("there is no bot")
	}
	user, appErr := p.API.GetUser(row.ID)
	if appErr != nil {
		return appErr
	}
	channel, appErr := p.API.GetDirectChannel(botID, row.ID)
	if appErr != nil {
		return appErr
	}

	zone := time.Local
	if name := user.GetPreferredTimezone(); name != "" {
		if location, err := time.LoadLocation(name); err == nil {
			zone = location
		}
	}
	if _, appErr = p.API.CreatePost(&model.Post{UserId: botID, ChannelId: channel.Id, Message: inactiveWarningText(row, warning, zone)}); appErr != nil {
		return appErr
	}

	return nil
}

// inactiveWarningText is what an account's owner reads, in the chat or in an
// email. The days are theirs. Whatever is done is done in the course of the day
// named, so "before" it is always in time.
func inactiveWarningText(row inactiveRow, warning inactiveWarning, zone *time.Location) string {
	day := func(at int64) string { return time.UnixMilli(at).In(zone).Format(inactiveDateLayout) }
	const (
		back = "and then only an admin can let you back in"
		come = "**To keep your account as it is, open the chat before then**, in any app or in the browser. If you are reading this in the chat and not in an email, you have just done that."
	)

	unused := fmt.Sprintf("Hi @%s,\n\nNobody has used your account here since %s", row.Username, day(row.Last))
	switch {
	case row.noPassword():
		return fmt.Sprintf("%s, and its password has been reset. If you do not come back, **your account is deactivated on %s**, %s.\n\n**To keep it, choose a new password before then** with \"Forgot your password?\" on the sign-in page, and sign in.", unused, day(warning.Deactivate), back)
	case warning.Password == 0 || (warning.Deactivate != 0 && day(warning.Password) == day(warning.Deactivate)):
		return fmt.Sprintf("%s. If that stays so, **your account is deactivated on %s**, %s.\n\n%s", unused, day(warning.Deactivate), back, come)
	}

	later := "If nobody uses the account by %s, it is deactivated, %s."
	if warning.Deactivate != 0 {
		later = "If nobody uses the account before then, **it is deactivated on %s**, %s."
	}

	return fmt.Sprintf("%s. If that stays so, **your password is reset on %s** and you are signed out everywhere.\n\n%s\n\nAfter the reset, you choose a new password with \"Forgot your password?\" on the sign-in page. "+later,
		unused, day(warning.Password), come, day(row.DeactivateAt), back)
}
