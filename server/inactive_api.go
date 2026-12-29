package main

import (
	"context"
	"net/http"
	"sort"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
)

// The card of Inactive accounts in the System Console (docs/inactive.md): who
// goes next with the settings as saved, and who went. It only reads; the
// settings above it decide, and the job does it.

const (
	inactiveRefuseAdmin    = "Only a system admin can see which accounts are inactive."
	inactiveRefuseDatabase = "The database could not be read just now. Try again."

	// inactiveSettledAtOnce is how many accounts are held against the posts
	// and the channels read in one go. The card does so for the first of
	// those that come first, and for every one that is due, up to
	// inactiveSettledMost: past that its number may be a little high.
	inactiveSettledAtOnce = 200
	inactiveSettledMost   = 2000

	// The card names this many of the ones that come first and of the ones a
	// program may be using, and everybody who is due or has been warned, up to
	// so many. Of the log it shows the newest who went, the newest whose
	// password was erased, and every failure that still stands.
	inactiveShown    = 10
	inactiveDueShown = 200
	inactiveLogShown = 10

	// Why Mattermost sends no emails about messages: its switch is off, or it
	// has no mail server.
	inactiveMailNotifications = "notifications"
	inactiveMailServer        = "server"
)

// inactiveStatus is the card's view.
type inactiveStatus struct {
	On bool `json:"on"`

	// Problem is why this cannot work here, and Unread why it could not be
	// read just now, which says nothing of what the job does.
	Problem string `json:"problem,omitempty"`
	Unread  string `json:"unread,omitempty"`

	// PasswordDays is after how many days the password is erased, and Days
	// after how many the account is deactivated. DaysSet is what the setting
	// says of that when it is sooner than the password goes, which it is not
	// followed in.
	PasswordDays int `json:"passwordDays"`
	Days         int `json:"days"`
	DaysSet      int `json:"daysSet,omitempty"`

	// WarnDays is how many days before either their owners are warned, 0 for
	// not at all. MailOff is why Mattermost sends no emails about messages,
	// one of the inactiveMail words, so that somebody who stays away sees the
	// warning only on a phone.
	WarnDays int    `json:"warnDays"`
	MailOff  string `json:"mailOff,omitempty"`

	// StartsAt is when the first account may be touched, in milliseconds,
	// while that is still to come.
	StartsAt int64 `json:"startsAt,omitempty"`

	// LookedAt is when the last look was, while it is on and there should
	// have been another since.
	LookedAt int64 `json:"lookedAt,omitempty"`

	// Accounts is how many may be deactivated. Admins, Kept and LDAP are how
	// many are left alone as system admins, as named on the list and because
	// the directory decides over them.
	Accounts int `json:"accounts"`
	Admins   int `json:"admins"`
	Kept     int `json:"kept"`
	LDAP     int `json:"ldap"`

	// Renamed are the ones on the list under a username that is another by
	// now, and Unknown the names on it that no active account has.
	Renamed []inactiveRename `json:"renamed"`
	Unknown []string         `json:"unknown"`

	// Programs is how many would be due but are left alone because a program
	// may be using them, and ProgramNames the first of their usernames.
	Programs     int      `json:"programs"`
	ProgramNames []string `json:"programNames"`

	// Due is how many are deactivated at the first look that touches anybody:
	// the next one, the first after the wait, or, while off, the one a day
	// from now. PasswordsDue is how many only have their password erased
	// then, and WarningsDue how many of the others have their owner warned.
	// AtOnce is the most accounts that one look touches.
	Due          int            `json:"due"`
	PasswordsDue int            `json:"passwordsDue"`
	WarningsDue  int            `json:"warningsDue"`
	AtOnce       int            `json:"atOnce"`
	Next         []inactiveNext `json:"next"`

	Log []inactiveEntry `json:"log"`
	Now int64           `json:"now"`
}

// inactiveNext is an account something is done to, if it is not used before
// then.
type inactiveNext struct {
	UserID   string `json:"userId"`
	Username string `json:"username"`
	Last     int64  `json:"last"`

	// PasswordAt is when its password is erased, when it has one here, and
	// Reset whether that is done. At is when it is deactivated.
	PasswordAt int64 `json:"passwordAt,omitempty"`
	Reset      bool  `json:"reset,omitempty"`
	At         int64 `json:"at"`

	// WarnedAt is when its owner was warned of what comes next. Before that,
	// WarnAt is when they are, and WarnFailed that it was tried and did not
	// work.
	WarnedAt   int64 `json:"warnedAt,omitempty"`
	WarnAt     int64 `json:"warnAt,omitempty"`
	WarnFailed bool  `json:"warnFailed,omitempty"`
}

// handleInactive answers GET /api/v1/admin/inactive, for system admins, token
// or not, like every other route under /api/v1/admin.
func (p *Plugin) handleInactive(w http.ResponseWriter, r *http.Request, userID string) {
	if !p.isSystemAdmin(userID) {
		writeError(w, http.StatusForbidden, inactiveRefuseAdmin)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed.")
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	writeJSON(w, http.StatusOK, p.inactiveStatusNow(ctx))
}

func (p *Plugin) inactiveStatusNow(ctx context.Context) inactiveStatus {
	cfg := p.getConfiguration()

	status := inactiveStatus{
		On:           cfg.EnableInactiveAccounts,
		Problem:      p.inactiveDatabaseProblem(),
		PasswordDays: cfg.inactiveDays(),
		Days:         cfg.inactiveDeactivateDays(),
		WarnDays:     cfg.inactiveWarnDays(),
		Renamed:      []inactiveRename{},
		Unknown:      []string{},
		ProgramNames: []string{},
		AtOnce:       inactiveMost,
		Next:         []inactiveNext{},
		Log:          []inactiveEntry{},
		Now:          p.inactives().now().UnixMilli(),
	}
	if set := inactiveDaysOf(cfg.InactiveDeactivateDays, inactiveDefaultDeactivateDays); set < status.Days {
		status.DaysSet = set
	}
	if server := p.API.GetConfig(); status.WarnDays > 0 && server != nil {
		status.MailOff = inactiveMailOff(&server.EmailSettings)
	}
	state, _, err := p.inactiveStateNow()
	if status.Problem == "" {
		if err == nil {
			err = p.inactiveOutlook(ctx, cfg, &state, &status)
		}
		if err != nil {
			p.API.LogWarn("Could not read who has used their account", "error", err.Error())
			status.Unread = inactiveRefuseDatabase
		}
	}

	// By the state as it is now, so that a failure is not shown of somebody
	// who is back, or who has been put on the list since.
	if log, err := p.inactiveLog(); err == nil {
		status.Log = inactiveLogOf(log, state.Tried)
	}

	return status
}

// inactiveMailOff is why Mattermost sends no emails about messages, "" when it
// should. One whose mail server is still the one Mattermost fills in has none:
// Mattermost says the same of itself when it cannot send an invitation.
func inactiveMailOff(settings *model.EmailSettings) string {
	server, port := settings.SMTPServer, settings.SMTPPort
	switch {
	case !inactiveSetting(settings.SendEmailNotifications):
		return inactiveMailNotifications
	case server == nil || *server == "" || (*server == model.EmailSMTPDefaultServer && port != nil && *port == model.EmailSMTPDefaultPort):
		return inactiveMailServer
	}

	return ""
}

// inactiveLogOf is what the card shows of the log: the newest who went, the
// newest whose password was erased, and the last failure of every account it
// still stands of.
func inactiveLogOf(log []inactiveEntry, tried map[string]inactiveAttempt) []inactiveEntry {
	shown := []inactiveEntry{}
	done, newer := map[bool]int{}, map[string]bool{}
	for _, entry := range log {
		attempt, known := tried[entry.UserID]
		switch {
		case entry.Error == "":
			if done[entry.PasswordOnly]++; done[entry.PasswordOnly] <= inactiveLogShown {
				shown = append(shown, entry)
			}
		case known && !attempt.Reset && !newer[entry.UserID]:
			shown = append(shown, entry)
		}
		newer[entry.UserID] = true
	}

	return shown
}

// inactiveOutlook is who comes next, as the next look would find it, without
// keeping anything.
func (p *Plugin) inactiveOutlook(ctx context.Context, cfg *configuration, state *inactiveState, status *inactiveStatus) error {
	store, err := p.inactives().store(p)
	if err != nil {
		return err
	}
	accounts, err := p.inactiveAccountsNow(ctx, store, "")
	if err != nil {
		return err
	}

	now, limits := status.Now, cfg.inactiveLimits()
	if status.On && state.Looked != 0 && now-state.Looked > inactiveAway.Milliseconds() {
		status.LookedAt = state.Looked
	}
	if !status.On {
		state.look(false, 0, 0, 0, now)
	}
	state.look(true, status.PasswordDays, status.Days, status.WarnDays, now)
	renamed, unknown := state.keep(accounts, inactiveKept(cfg.InactiveKeep), now)
	status.Renamed = append(status.Renamed, renamed...)
	status.Unknown = append(status.Unknown, unknown...)

	// The first look that touches anybody.
	first := max(now, state.starts())
	if status.On && first > now {
		status.StartsAt = first
	}

	census := inactiveCensusOf(accounts, limits, state, now)
	rows, err := p.inactiveFirst(ctx, store, census.Rows, limits, state, now, first)
	if err != nil {
		return err
	}
	programs, err := p.inactiveFirst(ctx, store, census.Programs, limits.unwarned(), state, now, first)
	if err != nil {
		return err
	}

	status.Accounts, status.Admins, status.Kept, status.LDAP = len(rows), census.Admins, census.Kept, census.LDAP
	for i, row := range rows {
		switch {
		case row.DeactivateAt <= first:
			status.Due++
		case row.next() <= first:
			status.PasswordsDue++
		case row.warnDue(first):
			status.WarningsDue++
		}
		if i < inactiveShown || ((row.due(first) || row.Warning.At != 0) && i < inactiveDueShown) {
			status.Next = append(status.Next, inactiveNextOf(row, first))
		}
	}
	for _, row := range programs {
		if row.next() <= first {
			status.Programs++
			if len(status.ProgramNames) < inactiveShown {
				status.ProgramNames = append(status.ProgramNames, row.Username)
			}
		}
	}

	return nil
}

// inactiveNextOf is a row as the card shows it. Nothing is done before first.
func inactiveNextOf(row inactiveRow, first int64) inactiveNext {
	next := inactiveNext{UserID: row.ID, Username: row.Username, Last: row.Last, Reset: row.noPassword(), At: max(row.DeactivateAt, first)}
	if row.PasswordAt != 0 {
		next.PasswordAt = max(row.PasswordAt, first)
	}
	switch {
	case row.Warning.Sent:
		next.WarnedAt = row.Warning.At
	case row.WarnAt != 0:
		next.WarnAt, next.WarnFailed = max(row.WarnAt, first), row.Warning.At != 0
	}

	return next
}

// inactiveFirst settles the rows that come first: some more than the card
// shows, and all that are due by then, or whose owner is to be warned: what
// they are warned of comes that much later.
func (p *Plugin) inactiveFirst(ctx context.Context, store inactiveStore, rows []inactiveRow, limits inactiveLimits, state *inactiveState, now, by int64) ([]inactiveRow, error) {
	due := sort.Search(len(rows), func(i int) bool { return rows[i].next() > by+limits.Warn })
	n := min(max(due, inactiveSettledAtOnce), inactiveSettledMost, len(rows))
	settled, err := p.inactiveSettled(ctx, store, rows[:n], limits, state, now)
	if err != nil {
		return nil, err
	}
	settled = append(settled, rows[n:]...)
	sortInactive(settled)

	return settled, nil
}
