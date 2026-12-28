package main

import (
	"context"
	"net/http"
	"sort"
	"time"
)

// The card of Inactive accounts in the System Console (docs/inactive.md): who
// goes next with the settings as saved, and who went. It only reads; the
// settings above it decide, and the job does it.

const (
	inactiveRefuseAdmin    = "Only a system admin can see which accounts are inactive."
	inactiveRefuseDatabase = "The database could not be read just now. Try again."

	// inactiveSettledAtOnce is how many accounts are held against the posts
	// and the channels read in one go. The card does so for the first of
	// those that go first, and for every one that is due, up to
	// inactiveSettledMost: past that its number may be a little high.
	inactiveSettledAtOnce = 200
	inactiveSettledMost   = 2000

	// The card names this many of the ones that go first and of the ones a
	// program may be using, and everybody who is due, up to so many. Of the
	// log it shows the newest who went, and every failure that still stands.
	inactiveShown    = 10
	inactiveDueShown = 200
	inactiveLogShown = 10
)

// inactiveStatus is the card's view.
type inactiveStatus struct {
	On bool `json:"on"`

	// Problem is why this cannot work here, and Unread why it could not be
	// read just now, which says nothing of what the job does.
	Problem string `json:"problem,omitempty"`
	Unread  string `json:"unread,omitempty"`

	Days int `json:"days"`

	// StartsAt is when the first account may go, in milliseconds, while
	// that is still to come.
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

	// Programs is how many would go but are left alone because a program
	// may be using them, and ProgramNames the first of their usernames.
	Programs     int      `json:"programs"`
	ProgramNames []string `json:"programNames"`

	// Due is how many go at the first look that deactivates anybody: the
	// next one, the first after the wait, or, while off, the one a day from
	// now. AtOnce is the most that one look deactivates.
	Due    int            `json:"due"`
	AtOnce int            `json:"atOnce"`
	Next   []inactiveNext `json:"next"`

	Log []inactiveEntry `json:"log"`
	Now int64           `json:"now"`
}

// inactiveNext is an account that goes.
type inactiveNext struct {
	UserID   string `json:"userId"`
	Username string `json:"username"`
	Last     int64  `json:"last"`

	// At is when it goes if it is not used before then.
	At int64 `json:"at"`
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
		Days:         cfg.inactiveDays(),
		Renamed:      []inactiveRename{},
		Unknown:      []string{},
		ProgramNames: []string{},
		AtOnce:       inactiveMost,
		Next:         []inactiveNext{},
		Log:          []inactiveEntry{},
		Now:          p.inactives().now().UnixMilli(),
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

// inactiveLogOf is what the card shows of the log: the newest who went, and the
// last failure of every account that could not be deactivated and still is to
// be.
func inactiveLogOf(log []inactiveEntry, tried map[string]inactiveAttempt) []inactiveEntry {
	shown := []inactiveEntry{}
	went, newer := 0, map[string]bool{}
	for _, entry := range log {
		_, waits := tried[entry.UserID]
		switch {
		case entry.Error == "":
			if went++; went <= inactiveLogShown {
				shown = append(shown, entry)
			}
		case waits && !newer[entry.UserID]:
			shown = append(shown, entry)
		}
		newer[entry.UserID] = true
	}

	return shown
}

// inactiveOutlook is who goes next, as the next look would find it, without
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

	now, limit := status.Now, cfg.inactiveLimit()
	if status.On && state.Looked != 0 && now-state.Looked > inactiveAway.Milliseconds() {
		status.LookedAt = state.Looked
	}
	if !status.On {
		state.look(false, 0, now)
	}
	state.look(true, cfg.inactiveDays(), now)
	renamed, unknown := state.keep(accounts, inactiveKept(cfg.InactiveKeep), now)
	status.Renamed = append(status.Renamed, renamed...)
	status.Unknown = append(status.Unknown, unknown...)

	// The first look that deactivates anybody.
	first := max(now, state.starts())
	if status.On && first > now {
		status.StartsAt = first
	}

	census := inactiveCensusOf(accounts, limit, state, now)
	rows, err := p.inactiveFirst(ctx, store, census.Rows, limit, state, now, first)
	if err != nil {
		return err
	}
	programs, err := p.inactiveFirst(ctx, store, census.Programs, limit, state, now, first)
	if err != nil {
		return err
	}

	status.Accounts, status.Admins, status.Kept, status.LDAP = len(rows), census.Admins, census.Kept, census.LDAP
	for i, row := range rows {
		due := row.Due <= first
		if due {
			status.Due++
		}
		if i < inactiveShown || (due && i < inactiveDueShown) {
			status.Next = append(status.Next, inactiveNext{UserID: row.ID, Username: row.Username, Last: row.Last, At: max(row.Due, first)})
		}
	}
	for _, row := range programs {
		if row.Due <= first {
			status.Programs++
			if len(status.ProgramNames) < inactiveShown {
				status.ProgramNames = append(status.ProgramNames, row.Username)
			}
		}
	}

	return nil
}

// inactiveFirst settles the rows that go first: some more than the card
// shows, and all that are due by then.
func (p *Plugin) inactiveFirst(ctx context.Context, store inactiveStore, rows []inactiveRow, limit int64, state *inactiveState, now, by int64) ([]inactiveRow, error) {
	due := sort.Search(len(rows), func(i int) bool { return rows[i].Due > by })
	n := min(max(due, inactiveSettledAtOnce), inactiveSettledMost, len(rows))
	settled, err := p.inactiveSettled(ctx, store, rows[:n], limit, state, now)
	if err != nil {
		return nil, err
	}
	settled = append(settled, rows[n:]...)
	sortInactive(settled)

	return settled, nil
}
