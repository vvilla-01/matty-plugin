package main

import (
	"context"
	"net/http"
	"time"
)

// The card of Inactive accounts in the System Console (docs/inactive.md): who
// goes next with the settings as saved, and who went. It only reads; the
// settings above it decide, and the job does it.

const (
	inactiveRefuseAdmin    = "Only a system admin can see which accounts are inactive."
	inactiveRefuseDatabase = "The database could not be read just now. Try again."

	// inactiveSettledShown is how many accounts, those that go first, are
	// held against everything a look holds them against. The card names every
	// one of them that is due, and always the first inactiveShown; and of the
	// log the newest inactiveLogShown.
	inactiveSettledShown = 200
	inactiveShown        = 10
	inactiveLogShown     = 10
)

// inactiveStatus is the card's view.
type inactiveStatus struct {
	On      bool   `json:"on"`
	Problem string `json:"problem,omitempty"`
	Days    int    `json:"days"`

	// StartsAt is when the first account may go, in milliseconds, while
	// that is still to come.
	StartsAt int64 `json:"startsAt,omitempty"`

	// Accounts is how many may be deactivated, Admins and Kept how many are
	// left alone as system admins and as named on the list, and Unknown the
	// names on the list that no active account has.
	Accounts int      `json:"accounts"`
	Admins   int      `json:"admins"`
	Kept     int      `json:"kept"`
	Unknown  []string `json:"unknown"`

	// Due is how many go at the next look, or would if it were on, and Next
	// the ones that go first.
	Due  int            `json:"due"`
	Next []inactiveNext `json:"next"`

	Log []inactiveEntry `json:"log"`
	Now int64           `json:"now"`
}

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
	now := p.inactives().now().UnixMilli()

	status := inactiveStatus{
		On:      cfg.EnableInactiveAccounts,
		Problem: p.inactiveDatabaseProblem(),
		Days:    cfg.inactiveDays(),
		Unknown: []string{},
		Next:    []inactiveNext{},
		Log:     []inactiveEntry{},
		Now:     now,
	}
	if log, err := p.inactiveLog(); err == nil {
		status.Log = log[:min(len(log), inactiveLogShown)]
	}
	if status.Problem != "" {
		return status
	}

	// As the next look would find it, without keeping anything.
	state, _, err := p.inactiveStateNow()
	if err == nil {
		state.look(true, cfg.inactiveDays(), now)
		if status.On && state.starts() > now {
			status.StartsAt = state.starts()
		}
		err = p.inactiveOutlook(ctx, cfg, &state, now, &status)
	}
	if err != nil {
		p.API.LogWarn("Could not read who has used their account", "error", err.Error())
		status.Problem = inactiveRefuseDatabase
	}

	return status
}

// inactiveOutlook is who goes next.
func (p *Plugin) inactiveOutlook(ctx context.Context, cfg *configuration, state *inactiveState, now int64, status *inactiveStatus) error {
	store, err := p.inactives().store(p)
	if err != nil {
		return err
	}
	accounts, err := store.accounts(ctx, "")
	if err != nil {
		return err
	}

	census := inactiveCensusOf(accounts, cfg, state, now)
	first := min(len(census.Rows), inactiveSettledShown)
	settled, err := p.inactiveSettled(ctx, store, census.Rows[:first], cfg.inactiveLimit(), state, now)
	if err != nil {
		return err
	}
	rows := append(settled, census.Rows[first:]...)
	sortInactive(rows)

	status.Accounts, status.Admins, status.Kept = len(rows), census.Admins, census.Kept
	if census.Unknown != nil {
		status.Unknown = census.Unknown
	}
	for i, row := range rows {
		if row.Due <= now {
			status.Due++
		}
		if i < inactiveShown || (row.Due <= now && i < inactiveSettledShown) {
			status.Next = append(status.Next, inactiveNext{UserID: row.ID, Username: row.Username, Last: row.Last, At: max(row.Due, status.StartsAt)})
		}
	}

	return nil
}
