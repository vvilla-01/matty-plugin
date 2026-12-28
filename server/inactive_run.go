package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/pluginapi/cluster"
)

// Deactivating (docs/inactive.md).
//
// A cluster job looks every half hour. Nothing goes until a day after the
// feature is switched on, or the days are lowered. Then each account that has
// gone unused for the days is read again on the master and, if that still
// holds, has its password erased and is deactivated, both through the plugin
// API, and the system admins are told in one message.
//
// The password first. Mattermost gives a plugin no way to set one: what
// UpdateUserAuth does for an account with a password is take it away, with
// every session. No password at all then opens the account, so it is as good
// as a random one nobody knows. Whoever is let back in sets a new one through
// "Forgot your password?", or is given one by an admin. An account that signs
// in through GitLab, LDAP, SAML or the like has no password here, and only is
// deactivated.

const (
	inactiveJob = "inactive_accounts"

	inactiveJobEvery = 30 * time.Minute

	// inactiveMost is how many accounts one look deactivates. The next goes
	// on from there.
	inactiveMost = 200

	// inactivePace is the wait after each.
	inactivePace = 200 * time.Millisecond

	// inactiveMostLogged is how many accounts the log keeps, and
	// inactiveMostTold how many a message names.
	inactiveMostLogged = 500
	inactiveMostTold   = 20

	// A state another node changed meanwhile is read and changed again this
	// many times.
	inactiveStateTries = 5

	kvInactiveState = "inactive_state"
	kvInactiveLog   = "inactive_log"

	inactiveDateLayout = "2 January 2006"
)

// inactiveEntry is an account in the log: deactivated, or why it was not.
type inactiveEntry struct {
	At       int64  `json:"at"`
	UserID   string `json:"userId"`
	Username string `json:"username"`
	Last     int64  `json:"last"`
	Days     int    `json:"days"`

	// Password is whether it had a password here, which was erased.
	Password bool   `json:"password"`
	Error    string `json:"error,omitempty"`
}

// inactiveRuntime is this node's part.
type inactiveRuntime struct {
	mu     sync.Mutex
	job    clipsJob
	cancel context.CancelFunc

	// What tests replace.
	schedule func(api cluster.JobPluginAPI, run func()) (clipsJob, error)
	now      func() time.Time
	wait     func(ctx context.Context, d time.Duration) bool
	store    func(p *Plugin) (inactiveStore, error)
}

func (p *Plugin) inactives() *inactiveRuntime {
	p.inactiveOnce.Do(func() {
		p.inactiveRuntimeState = &inactiveRuntime{
			schedule: func(api cluster.JobPluginAPI, run func()) (clipsJob, error) {
				job, err := cluster.Schedule(api, inactiveJob, cluster.MakeWaitForInterval(inactiveJobEvery), run)
				if err != nil {
					return nil, err
				}

				return job, nil
			},
			now: time.Now,
			wait: func(ctx context.Context, d time.Duration) bool {
				timer := time.NewTimer(d)
				defer timer.Stop()
				select {
				case <-ctx.Done():
					return false
				case <-timer.C:
					return true
				}
			},
			store: func(p *Plugin) (inactiveStore, error) { return p.mattermostSQL() },
		}
	})

	return p.inactiveRuntimeState
}

// startInactive schedules the job, from OnActivate, whatever the setting
// says: each look checks it.
func (p *Plugin) startInactive() {
	p.stopInactive()

	r := p.inactives()
	ctx, cancel := context.WithCancel(context.Background())
	job, err := r.schedule(p.API, func() { p.safely("looking for inactive accounts", func() { p.inactiveTick(ctx) }) })
	if err != nil {
		cancel()
		p.API.LogWarn("Could not schedule the look for inactive accounts", "error", err.Error())
		return
	}

	r.mu.Lock()
	r.job, r.cancel = job, cancel
	r.mu.Unlock()
}

// stopInactive is OnDeactivate's: a look under way stops before its next
// account and is waited for.
func (p *Plugin) stopInactive() {
	r := p.inactives()
	r.mu.Lock()
	job, cancel := r.job, r.cancel
	r.job, r.cancel = nil, nil
	r.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if job != nil {
		_ = job.Close()
	}
}

// inactiveStateNow is the state as kept, and its bytes for a compare-and-set.
func (p *Plugin) inactiveStateNow() (inactiveState, []byte, error) {
	var state inactiveState
	raw, appErr := p.API.KVGet(kvInactiveState)
	if appErr != nil {
		return state, nil, appErr
	}
	if len(raw) == 0 {
		return state, nil, nil
	}

	return state, raw, json.Unmarshal(raw, &state)
}

var errInactiveState = errors.New("other servers kept changing it")

// changeInactiveState changes the state and keeps it. A state that cannot be
// read or kept is an error, and nothing is deactivated without one.
func (p *Plugin) changeInactiveState(change func(*inactiveState)) (inactiveState, error) {
	for try := 0; try < inactiveStateTries; try++ {
		state, raw, err := p.inactiveStateNow()
		if err != nil {
			return state, err
		}
		change(&state)

		next, err := json.Marshal(state)
		if err != nil {
			return state, err
		}
		if string(next) == string(raw) || (len(raw) == 0 && string(next) == "{}") {
			return state, nil
		}
		kept, appErr := p.API.KVCompareAndSet(kvInactiveState, raw, next)
		if appErr != nil {
			return state, appErr
		}
		if kept {
			return state, nil
		}
	}

	return inactiveState{}, errInactiveState
}

// inactiveLooked brings the state up to now, under the settings in force.
func (p *Plugin) inactiveLooked() (inactiveState, error) {
	cfg := p.getConfiguration()
	now := p.inactives().now().UnixMilli()

	return p.changeInactiveState(func(state *inactiveState) {
		state.look(cfg.EnableInactiveAccounts, cfg.inactiveDays(), now)
	})
}

// inactiveConfigured is a save of the settings, so that switching the feature
// off and on, or lowering the days, starts the day's wait there and then.
func (p *Plugin) inactiveConfigured() {
	if _, err := p.inactiveLooked(); err != nil {
		p.API.LogWarn("Could not keep since when inactive accounts are deactivated; the next look tries again", "error", err.Error())
	}
}

// inactiveSettled is a row with what the database's times alone do not say:
// what its owner has posted, and when this plugin last saw them.
func (p *Plugin) inactiveSettled(ctx context.Context, store inactiveStore, rows []inactiveRow, limit int64, state *inactiveState, now int64) ([]inactiveRow, error) {
	if len(rows) == 0 {
		return rows, nil
	}

	ids := make([]string, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	posted, err := store.posted(ctx, now-limit-state.away(), ids)
	if err != nil {
		return nil, err
	}

	settled := make([]inactiveRow, len(rows))
	for i, row := range rows {
		seen, appErr := p.newestSeen(row.ID)
		if appErr != nil {
			return nil, appErr
		}
		settled[i] = inactiveRowOf(row.inactiveAccount, max(row.Last, posted[row.ID], seen), limit, state, now)
	}
	sortInactive(settled)

	return settled, nil
}

// inactiveStill reads an account again, and is whether it goes now.
func (p *Plugin) inactiveStill(ctx context.Context, store inactiveStore, id string, cfg *configuration, state *inactiveState, now int64) (inactiveRow, bool, error) {
	accounts, err := store.accounts(ctx, id)
	if err != nil {
		return inactiveRow{}, false, err
	}

	rows, err := p.inactiveSettled(ctx, store, inactiveCensusOf(accounts, cfg, state, now).Rows, cfg.inactiveLimit(), state, now)
	if err != nil || len(rows) != 1 || rows[0].ID != id || rows[0].Due > now {
		return inactiveRow{}, false, err
	}

	return rows[0], true, nil
}

// inactiveTick is the job's look.
func (p *Plugin) inactiveTick(ctx context.Context) {
	r := p.inactives()

	state, err := p.inactiveLooked()
	if err != nil {
		p.API.LogWarn("Could not look for inactive accounts; it is tried again later", "error", err.Error())
		return
	}

	started := p.getConfiguration()
	now := r.now().UnixMilli()
	if !started.EnableInactiveAccounts || now < state.starts() || p.inactiveDatabaseProblem() != "" {
		return
	}

	store, err := r.store(p)
	var accounts []inactiveAccount
	if err == nil {
		accounts, err = store.accounts(ctx, "")
	}
	if err != nil {
		if ctx.Err() == nil {
			p.API.LogWarn("Could not read who has used their account; it is tried again later", "error", err.Error())
		}
		return
	}

	// Accounts tried and failed that are gone, or were deactivated by
	// somebody else, are not remembered.
	active := make(map[string]bool, len(accounts))
	for _, account := range accounts {
		active[account.ID] = true
	}

	var entries []inactiveEntry
	done := 0
	for _, row := range inactiveCensusOf(accounts, started, &state, now).Rows {
		if row.Due > now || done >= inactiveMost || ctx.Err() != nil {
			break
		}
		// Each goes by the settings as they are now, and by what the
		// database says now.
		cfg := p.getConfiguration()
		if !cfg.EnableInactiveAccounts || cfg.inactiveDays() != started.inactiveDays() {
			break
		}
		still, goes, err := p.inactiveStill(ctx, store, row.ID, cfg, &state, r.now().UnixMilli())
		if err != nil {
			if ctx.Err() == nil {
				p.API.LogWarn("Could not read whether somebody has used their account; it is tried again later", "user_id", row.ID, "error", err.Error())
			}
			break
		}
		if !goes {
			continue
		}

		entry, kept := p.deactivateInactive(still, cfg.inactiveDays())
		if !kept {
			break
		}
		if entry.Error == "" {
			delete(active, row.ID)
		}
		entries = append(entries, entry)
		done++
		if !r.wait(ctx, inactivePace) {
			break
		}
	}

	if len(state.Tried) > 0 || len(entries) > 0 {
		if _, err := p.changeInactiveState(func(state *inactiveState) {
			for id := range state.Tried {
				if !active[id] {
					delete(state.Tried, id)
				}
			}
		}); err != nil {
			p.API.LogWarn("Could not tidy what is remembered of inactive accounts", "error", err.Error())
		}
	}
	p.recordInactive(entries)
}

// deactivateInactive erases an account's password and deactivates it. The
// attempt is noted first, and is whether it could be: a deactivation that
// fails after the password is gone is then tried again in a day, and the
// password's going is not taken for its owner coming back.
func (p *Plugin) deactivateInactive(row inactiveRow, days int) (inactiveEntry, bool) {
	r := p.inactives()
	at := r.now()
	if _, err := p.changeInactiveState(func(state *inactiveState) {
		if state.Tried == nil {
			state.Tried = map[string]int64{}
		}
		state.Tried[row.ID] = at.Add(inactiveMargin).UnixMilli()
	}); err != nil {
		p.API.LogWarn("Could not note that an inactive account is being deactivated, so it was not", "user_id", row.ID, "error", err.Error())
		return inactiveEntry{}, false
	}

	entry := inactiveEntry{At: at.UnixMilli(), UserID: row.ID, Username: row.Username, Last: row.Last, Days: days}

	var appErr *model.AppError
	if row.ownPassword() {
		_, appErr = p.API.UpdateUserAuth(row.ID, &model.UserAuth{})
		entry.Password = appErr == nil
	}
	if appErr == nil {
		appErr = p.API.UpdateUserActive(row.ID, false)
	}
	if appErr != nil {
		entry.Error = appErr.Error()
	}

	return entry, true
}

// recordInactive keeps what a look did in the log, the server's log and
// Mattermost's audit log, and tells the system admins who was deactivated.
func (p *Plugin) recordInactive(entries []inactiveEntry) {
	if len(entries) == 0 {
		return
	}

	for _, entry := range entries {
		audit := &model.AuditRecord{
			EventName: "mattyDeactivateInactive",
			Status:    model.AuditStatusSuccess,
			EventData: model.AuditEventData{
				ObjectType: "user",
				Parameters: map[string]any{"user_id": entry.UserID, "days": entry.Days},
				ResultState: map[string]any{
					"last_used": entry.Last, "password_erased": entry.Password, "deactivated": entry.Error == "",
				},
			},
			Meta: map[string]any{"plugin": manifestID},
		}
		if entry.Error == "" {
			p.API.LogInfo("Deactivated an inactive account", "user_id", entry.UserID, "days", entry.Days, "last_used", entry.Last, "password_erased", entry.Password)
		} else {
			audit.Status = model.AuditStatusFail
			p.API.LogWarn("Could not deactivate an inactive account; it is tried again in a day", "user_id", entry.UserID, "password_erased", entry.Password, "error", entry.Error)
		}
		p.API.LogAuditRec(audit)
	}

	log, err := p.inactiveLog()
	if err == nil {
		for _, entry := range entries {
			log = append([]inactiveEntry{entry}, log...)
		}
		err = p.writeHistoryJSON(kvInactiveLog, log[:min(len(log), inactiveMostLogged)])
	}
	if err != nil {
		p.API.LogWarn("Could not keep which inactive accounts were deactivated", "error", err.Error())
	}

	if message := inactiveMessage(entries); message != "" {
		p.tellAdmins(message)
	}
}

// inactiveLog is the accounts deactivated, the newest first.
func (p *Plugin) inactiveLog() ([]inactiveEntry, error) {
	log := []inactiveEntry{}
	_, err := p.readHistoryJSON(kvInactiveLog, &log)

	return log, err
}

// inactiveMessage is what the system admins are told, or "" when nobody was
// deactivated.
func inactiveMessage(entries []inactiveEntry) string {
	var gone []inactiveEntry
	passwords := false
	for _, entry := range entries {
		if entry.Error == "" {
			gone = append(gone, entry)
			passwords = passwords || entry.Password
		}
	}
	if len(gone) == 0 {
		return ""
	}

	lines := []string{fmt.Sprintf("%s deactivated after %d days without activity:", historyPlural(len(gone), "account was", "accounts were"), gone[0].Days)}
	for _, entry := range gone[:min(len(gone), inactiveMostTold)] {
		lines = append(lines, fmt.Sprintf("- @%s, last used on %s", entry.Username, time.UnixMilli(entry.Last).Format(inactiveDateLayout)))
	}
	if more := len(gone) - inactiveMostTold; more > 0 {
		lines = append(lines, fmt.Sprintf("- and %d more", more))
	}

	back := "To let somebody back in, activate the account in **System Console > Users**."
	if passwords {
		back += " Their old password no longer works: they choose a new one with **Forgot your password?**, or you set one there."
	}

	return strings.Join(append(lines, "", back), "\n")
}
