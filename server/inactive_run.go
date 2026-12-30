package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/pluginapi/cluster"
)

// Erasing passwords and deactivating (docs/inactive.md).
//
// A cluster job looks every half hour. Nobody is touched until a day after the
// feature is switched on, the days are lowered, the warnings are switched off or
// somebody is taken off the list. Then the owners of the accounts whose turn
// comes in some days are warned (inactive_warn.go), and each account that has
// gone unused for the first number of days is
// read again on the master and, if that still holds, has its password erased;
// one that has gone unused for the second number is deactivated as well. Both
// go through the plugin API. Each is recorded there and then, and the system
// admins are told of all in one message at the end.
//
// Mattermost gives a plugin no way to set a password: what UpdateUserAuth does
// for an account with one is take it away, with every session. No password at
// all then opens the account, so it is as good as a random one nobody knows.
// Its owner sets a new one through "Forgot your password?", or is given one by
// an admin, and that counts as coming back. An account that signs in through
// GitLab, LDAP, SAML or the like has no password here, and only is deactivated.

const (
	inactiveJob = "inactive_accounts"

	inactiveJobEvery = 30 * time.Minute

	// inactiveMost is how many accounts one look does something to, a warning
	// included. The next goes on from there.
	inactiveMost = 200

	// inactivePace is the wait after each.
	inactivePace = 200 * time.Millisecond

	// inactiveStopWait is how long the plugin's end waits for the look under way.
	// With purgeStopWait it has to stay well below the ten seconds Mattermost
	// gives a plugin to end.
	inactiveStopWait = 3 * time.Second

	// inactiveMostLogged is how many accounts the log keeps, and
	// inactiveMostTold how many a message names.
	inactiveMostLogged = 500
	inactiveMostTold   = 20

	// A state another node changed meanwhile is read and changed again this
	// many times, after a pause that doubles from inactiveStatePause: a read
	// replica may be a moment behind what was just written.
	inactiveStateTries = 6
	inactiveStatePause = 50 * time.Millisecond

	kvInactiveState = "inactive_state"
	kvInactiveLog   = "inactive_log"

	inactiveDateLayout = "2 January 2006"

	inactiveNotValid = "Mattermost refuses to deactivate it, because of something in its profile (%s)."
	inactiveNotKnown = "Whether its password was erased is not known. "
)

// inactiveEntry is an account in the log: what was done to it, or why it could
// not be.
type inactiveEntry struct {
	At       int64  `json:"at"`
	UserID   string `json:"userId"`
	Username string `json:"username"`
	Last     int64  `json:"last"`
	Days     int    `json:"days"`

	// PasswordOnly is that only its password was to be erased, and it stays
	// active. Otherwise it was to be deactivated.
	PasswordOnly bool `json:"passwordOnly,omitempty"`

	// Password is whether it had a password here, which was erased, now or
	// before.
	Password bool   `json:"password"`
	Error    string `json:"error,omitempty"`

	// again is whether it had failed before, so that the admins are told of
	// a failure once.
	again bool

	// deactivateDays is, of one that stays active, after how many days it is
	// deactivated.
	deactivateDays int
}

// inactivePasswords is "The password of 1 account was" or "The passwords of 3
// accounts were".
func inactivePasswords(n int, one, many string) string {
	if n == 1 {
		return "The password of 1 " + one
	}

	return fmt.Sprintf("The passwords of %d %s", n, many)
}

// inactiveRuntime is this node's part.
type inactiveRuntime struct {
	mu     sync.Mutex
	job    clipsJob
	cancel context.CancelFunc

	// What tests replace.
	schedule func(api cluster.JobPluginAPI, run func()) (clipsJob, error)
	stopWait time.Duration
	now      func() time.Time
	wait     func(ctx context.Context, d time.Duration) bool
	pause    func(d time.Duration)
	store    func(p *Plugin) (inactiveStore, error)
}

func (p *Plugin) inactives() *inactiveRuntime {
	p.inactiveOnce.Do(func() {
		p.inactiveRuntimeState = &inactiveRuntime{
			stopWait: inactiveStopWait,
			schedule: func(api cluster.JobPluginAPI, run func()) (clipsJob, error) {
				job, err := cluster.Schedule(api, inactiveJob, inactiveNextLook, run)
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
			pause: time.Sleep,
			store: func(p *Plugin) (inactiveStore, error) { return p.mattermostSQL() },
		}
	})

	return p.inactiveRuntimeState
}

// inactiveNextLook is how long the job waits. A last look further ahead than
// the next one should be was noted by a clock that has been set right since,
// and would hold up every look until then.
func inactiveNextLook(now time.Time, metadata cluster.JobMetadata) time.Duration {
	if metadata.LastFinished.Sub(now) > inactiveJobEvery {
		return 0
	}

	return cluster.MakeWaitForInterval(inactiveJobEvery)(now, metadata)
}

// startInactive schedules the job, from OnActivate, whatever the setting
// says: each look checks it.
func (p *Plugin) startInactive() {
	p.stopInactive()

	r := p.inactives()
	ctx, cancel := context.WithCancel(duringJob(context.Background()))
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
// account and is waited for, but not for long, as the job may be waiting for
// another server's look.
func (p *Plugin) stopInactive() {
	r := p.inactives()
	r.mu.Lock()
	job, cancel := r.job, r.cancel
	r.job, r.cancel = nil, nil
	r.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if job != nil && !closeInTime(job, r.stopWait) {
		p.API.LogInfo("Not waiting any longer for the look for inactive accounts to stop")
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
	return changeStored(p, kvInactiveState, p.inactives().pause, change)
}

// changeStored changes a value kept in the store as JSON and keeps it, whatever
// the other servers of a cluster do to it meanwhile. change may run more than
// once, each time on what is kept by then.
func changeStored[T any](p *Plugin, key string, pause func(time.Duration), change func(*T)) (T, error) {
	var none T
	for try := 0; try < inactiveStateTries; try++ {
		if try > 0 {
			pause(inactiveStatePause << (try - 1))
		}
		var value T
		raw, appErr := p.API.KVGet(key)
		if appErr != nil {
			return none, appErr
		}
		if len(raw) == 0 {
			raw = nil
		} else if err := json.Unmarshal(raw, &value); err != nil {
			return value, err
		}
		change(&value)

		next, err := json.Marshal(value)
		if err != nil {
			return value, err
		}
		if string(next) == string(raw) || (len(raw) == 0 && string(next) == "{}") {
			return value, nil
		}
		kept, appErr := p.API.KVCompareAndSet(key, raw, next)
		if appErr != nil {
			return value, appErr
		}
		if kept {
			return value, nil
		}
	}

	return none, errInactiveState
}

// inactiveAccountsNow reads the accounts, everybody's or one. A personal
// access token counts only where the server takes them.
func (p *Plugin) inactiveAccountsNow(ctx context.Context, store inactiveStore, id string) ([]inactiveAccount, error) {
	accounts, err := store.accounts(ctx, id, p.inactives().now().UnixMilli())
	if cfg := p.API.GetConfig(); cfg != nil && !inactiveSetting(cfg.ServiceSettings.EnableUserAccessTokens) {
		for i := range accounts {
			accounts[i].Token = false
		}
	}

	return accounts, err
}

// inactiveSetting is a switch of Mattermost's own settings. One that is off
// comes to a plugin as nil: gob sends no pointer to a false.
func inactiveSetting(on *bool) bool {
	return on != nil && *on
}

// inactiveLooked reads everybody's account and brings the state up to now
// with them, under these settings.
func (p *Plugin) inactiveLooked(ctx context.Context, cfg *configuration) (inactiveState, []inactiveAccount, error) {
	r := p.inactives()

	var accounts []inactiveAccount
	var readErr error
	read := cfg.EnableInactiveAccounts && p.inactiveDatabaseProblem() == ""
	if read {
		var store inactiveStore
		if store, readErr = r.store(p); readErr == nil {
			accounts, readErr = p.inactiveAccountsNow(ctx, store, "")
		}
	}

	now := r.now().UnixMilli()
	state, err := p.changeInactiveState(func(state *inactiveState) {
		state.look(cfg.EnableInactiveAccounts, cfg.inactiveDays(), cfg.inactiveDeactivateDays(), cfg.inactiveWarnDays(), now)
		if read && readErr == nil {
			state.keep(accounts, inactiveKept(cfg.InactiveKeep), now)
		}
	})
	if err == nil {
		err = readErr
	}

	return state, accounts, err
}

// inactiveConfigured is a save of the settings, so that switching the feature
// off and on, lowering the days, switching the warnings off or taking somebody
// off the list starts the day's wait there and then.
func (p *Plugin) inactiveConfigured() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if _, _, err := p.inactiveLooked(ctx, p.getConfiguration()); err != nil {
		p.API.LogWarn("Could not keep since when inactive accounts are dealt with; the next look tries again", "error", err.Error())
	}
}

// sameInactive is whether two saves of the settings say the same here.
func sameInactive(a, b *configuration) bool {
	return a.EnableInactiveAccounts == b.EnableInactiveAccounts && a.inactiveLimits() == b.inactiveLimits() && a.InactiveKeep == b.InactiveKeep
}

// inactiveSettled is a row with what one read of the accounts does not say:
// what its owner has written and read, and when this plugin last saw them.
func (p *Plugin) inactiveSettled(ctx context.Context, store inactiveStore, rows []inactiveRow, limits inactiveLimits, state *inactiveState, now int64) ([]inactiveRow, error) {
	settled := make([]inactiveRow, 0, len(rows))
	for first := 0; first < len(rows); first += inactiveSettledAtOnce {
		some := rows[first:min(first+inactiveSettledAtOnce, len(rows))]
		ids := make([]string, len(some))
		for i, row := range some {
			ids[i] = row.ID
		}
		posted, err := store.posted(ctx, now-limits.Deactivate-state.away(), ids)
		if err != nil {
			return nil, err
		}
		viewed, err := store.viewed(ctx, ids)
		if err != nil {
			return nil, err
		}
		for _, row := range some {
			seen, appErr := p.newestSeen(row.ID)
			if appErr != nil {
				return nil, appErr
			}
			settled = append(settled, inactiveRowOf(row.inactiveAccount, max(row.Last, posted[row.ID], viewed[row.ID], seen), limits, state, now))
		}
	}
	sortInactive(settled)

	return settled, nil
}

// inactiveStill reads an account again, and is whether something is to be done
// to it now, or its owner warned.
func (p *Plugin) inactiveStill(ctx context.Context, store inactiveStore, id string, limits inactiveLimits, state *inactiveState) (inactiveRow, bool, error) {
	now := p.inactives().now().UnixMilli()
	accounts, err := p.inactiveAccountsNow(ctx, store, id)
	if err != nil {
		return inactiveRow{}, false, err
	}

	rows, err := p.inactiveSettled(ctx, store, inactiveCensusOf(accounts, limits, state, now).Rows, limits, state, now)
	if err != nil || len(rows) != 1 || rows[0].ID != id || !rows[0].due(now) {
		return inactiveRow{}, false, err
	}

	return rows[0], true, nil
}

// inactiveTick is the job's look. It goes by one reading of the settings, and
// stops when they are saved with others.
func (p *Plugin) inactiveTick(ctx context.Context) {
	r := p.inactives()

	cfg := p.getConfiguration()
	state, accounts, err := p.inactiveLooked(ctx, cfg)
	var store inactiveStore
	if err == nil {
		store, err = r.store(p)
	}
	if err != nil {
		if ctx.Err() == nil {
			p.API.LogWarn("Could not look for inactive accounts; it is tried again later", "error", err.Error())
		}
		return
	}

	now := r.now().UnixMilli()
	if !cfg.EnableInactiveAccounts || p.inactiveDatabaseProblem() != "" || now < state.starts() {
		return
	}

	// The admins are told of what was done however the look ends.
	var entries []inactiveEntry
	defer func() { p.tellInactive(entries) }()

	var gone, reset []string
	warned := 0
	journal := &inactiveJournal{}
	for _, row := range inactiveCensusOf(accounts, cfg.inactiveLimits(), &state, now).Rows {
		if !row.due(now) {
			continue
		}
		if len(entries)+warned >= inactiveMost || ctx.Err() != nil || !sameInactive(cfg, p.getConfiguration()) {
			break
		}
		still, goes, err := p.inactiveStill(ctx, store, row.ID, cfg.inactiveLimits(), &state)
		if err != nil {
			if ctx.Err() == nil {
				p.API.LogWarn("Could not read whether somebody has used their account; it is tried again later", "user_id", row.ID, "error", err.Error())
			}
			break
		}
		if !goes {
			continue
		}
		if still.next() > r.now().UnixMilli() {
			if warned++; !p.warnInactive(still, cfg.inactiveLimits(), &state) || !r.wait(ctx, inactivePace) {
				break
			}
			continue
		}

		entry, begun := p.dealWithInactive(store, still, cfg, &state)
		if !begun {
			break
		}
		switch {
		case entry.Error != "":
		case entry.PasswordOnly:
			reset = append(reset, row.ID)
		default:
			gone = append(gone, row.ID)
		}
		entries = append(entries, entry)
		p.noteInactive(journal, entry)
		if !r.wait(ctx, inactivePace) {
			break
		}
	}

	// A deactivation is forgotten at once, so that the account starts afresh
	// when an admin activates it again right away. An erased password is
	// remembered until the account is used or deactivated.
	if len(gone)+len(reset) == 0 {
		return
	}
	if _, err := p.changeInactiveState(func(state *inactiveState) {
		for _, id := range gone {
			delete(state.Tried, id)
			delete(state.Warned, id)
		}
		for _, id := range reset {
			if tried, ok := state.Tried[id]; ok {
				tried.Reset = true
				state.Tried[id] = tried
			}
		}
	}); err != nil {
		p.API.LogWarn("Could not tidy what is remembered of inactive accounts", "error", err.Error())
	}
}

// beginInactive notes in the state that something is about to be done to an
// account. It must not be when that cannot be noted, or when since the look
// began the wait has started again or the account has been put on the list.
func (p *Plugin) beginInactive(id string, look *inactiveState, note func(*inactiveState)) bool {
	stale := false
	_, err := p.changeInactiveState(func(state *inactiveState) {
		if stale = state.Since != look.Since || state.Kept[id] != ""; !stale {
			note(state)
		}
	})
	if err != nil {
		p.API.LogWarn("Could not note that something is being done to an inactive account, so it was not", "user_id", id, "error", err.Error())
	}

	return err == nil && !stale
}

// dealWithInactive erases an account's password and, when it is time for that
// too, deactivates it. The attempt is noted first. So one that fails is tried
// again in a day, and the password's going is not taken for its owner coming
// back.
func (p *Plugin) dealWithInactive(store inactiveStore, row inactiveRow, cfg *configuration, look *inactiveState) (inactiveEntry, bool) {
	at := p.inactives().now()
	if !p.beginInactive(row.ID, look, func(state *inactiveState) {
		if state.Tried == nil {
			state.Tried = map[string]inactiveAttempt{}
		}
		state.Tried[row.ID] = inactiveAttempt{At: at.Add(inactiveMargin).UnixMilli(), Last: row.Last}
	}) {
		return inactiveEntry{}, false
	}

	before, known := look.Tried[row.ID]
	entry := inactiveEntry{
		At: at.UnixMilli(), UserID: row.ID, Username: row.Username, Last: row.Last,
		Days: cfg.inactiveDeactivateDays(), PasswordOnly: row.DeactivateAt > at.UnixMilli(),
		again: known && !before.Reset,
	}
	if entry.PasswordOnly {
		entry.Days, entry.deactivateDays = cfg.inactiveDays(), entry.Days
	}
	entry.Password, entry.Error = p.takeInactive(store, row, !entry.PasswordOnly)
	if entry.Password {
		entry.again = false // the password that went is news
	}
	if row.noPassword() {
		entry.Password = true // some look before this one
	}

	return entry, true
}

// takeInactive is the two steps: whether the password was erased, and why what
// was to be done could not be, or "". Either can fail when the change itself is
// made already and only signing the account out was not, so after a failure the
// account is read again.
func (p *Plugin) takeInactive(store inactiveStore, row inactiveRow, deactivate bool) (bool, string) {
	erased := false
	if row.ownPassword() {
		if _, appErr := p.API.UpdateUserAuth(row.ID, &model.UserAuth{}); appErr != nil {
			account, err := p.inactiveAgain(store, row.ID)
			if err != nil {
				return false, inactiveNotKnown + appErr.Error()
			}
			if account == nil || account.ownPassword() {
				return false, appErr.Error()
			}
			p.API.LogWarn("Mattermost erased the password of an inactive account and failed after it", "user_id", row.ID, "error", appErr.Error())
		}
		erased = true
		p.publishKeyChanged(row.ID) // their bearer token goes with it
	}
	if !deactivate {
		return erased, ""
	}

	// Mattermost checks the whole account before it deactivates one, and one
	// from before a rule of today's may not pass.
	user, appErr := p.API.GetUser(row.ID)
	if appErr != nil {
		return erased, appErr.Error()
	}
	user.PreUpdate()
	if appErr = user.IsValid(); appErr != nil {
		return erased, fmt.Sprintf(inactiveNotValid, appErr.Id)
	}

	if appErr = p.API.UpdateUserActive(row.ID, false); appErr != nil {
		if account, err := p.inactiveAgain(store, row.ID); err != nil || account != nil {
			return erased, appErr.Error()
		}
		p.API.LogWarn("Mattermost deactivated an inactive account and failed after it", "user_id", row.ID, "error", appErr.Error())
	}

	return erased, ""
}

// inactiveAgain is an account as it is now, nil when it is not active any
// more. It is asked also while the plugin stops.
func (p *Plugin) inactiveAgain(store inactiveStore, id string) (*inactiveAccount, error) {
	ctx, cancel := context.WithTimeout(duringJob(context.Background()), 5*time.Second)
	defer cancel()
	accounts, err := p.inactiveAccountsNow(ctx, store, id)
	if err != nil || len(accounts) == 0 {
		return nil, err
	}

	return &accounts[0], nil
}

// inactiveJournal is the log while a look adds to it: read once, since a read
// replica may not have the last write yet.
type inactiveJournal struct {
	read bool
	log  []inactiveEntry
}

// noteInactive records an account as soon as it is dealt with, so that none
// goes unrecorded when the plugin ends half way: in the server's log, in
// Mattermost's audit log and in the log the card shows.
func (p *Plugin) noteInactive(journal *inactiveJournal, entry inactiveEntry) {
	event, done, failed := "mattyDeactivateInactive", "Deactivated an inactive account", "Could not deactivate an inactive account; it is tried again in a day"
	if entry.PasswordOnly {
		event, done, failed = "mattyResetInactivePassword", "Erased the password of an inactive account", "Could not erase the password of an inactive account; it is tried again in a day"
	}
	audit := &model.AuditRecord{
		EventName: event,
		Status:    model.AuditStatusSuccess,
		EventData: model.AuditEventData{
			ObjectType: "user",
			Parameters: map[string]any{"user_id": entry.UserID, "days": entry.Days},
			ResultState: map[string]any{
				"last_used": entry.Last, "password_erased": entry.Password, "deactivated": entry.Error == "" && !entry.PasswordOnly,
			},
		},
		Meta: map[string]any{"plugin": manifestID},
	}
	if entry.Error == "" {
		p.API.LogInfo(done, "user_id", entry.UserID, "days", entry.Days, "last_used", entry.Last, "password_erased", entry.Password)
	} else {
		audit.Status = model.AuditStatusFail
		p.API.LogWarn(failed, "user_id", entry.UserID, "password_erased", entry.Password, "error", entry.Error)
	}
	p.API.LogAuditRec(audit)

	var err error
	if !journal.read {
		if journal.log, err = p.inactiveLog(); err == nil {
			journal.read = true
		}
	}
	if err == nil {
		journal.log = inactiveLogWith(journal.log, entry)
		err = p.writeHistoryJSON(kvInactiveLog, journal.log)
	}
	if err != nil {
		p.API.LogWarn("Could not keep that an inactive account was dealt with", "user_id", entry.UserID, "error", err.Error())
	}
}

// inactiveLogWith is the log with one more. An account that fails every day has
// one failure in it, the last, so that those crowd out nobody who went.
func inactiveLogWith(log []inactiveEntry, entry inactiveEntry) []inactiveEntry {
	next := append(make([]inactiveEntry, 0, len(log)+1), entry)
	for _, older := range log {
		if older.UserID != entry.UserID || older.Error == "" {
			next = append(next, older)
		}
	}

	return next[:min(len(next), inactiveMostLogged)]
}

// inactiveLog is the accounts dealt with, the newest first.
func (p *Plugin) inactiveLog() ([]inactiveEntry, error) {
	log := []inactiveEntry{}
	_, err := p.readHistoryJSON(kvInactiveLog, &log)

	return log, err
}

// tellInactive tells the system admins what a look did, and ntfy how many it
// was.
func (p *Plugin) tellInactive(entries []inactiveEntry) {
	if notice, any := ntfyInactiveNotice(entries); any {
		p.ntfySend(notice)
	}
	if message := inactiveMessage(entries); message != "" {
		p.tellAdmins(message)
	}
}

// inactiveOutcome is the entries of a look, by what became of each. Failures
// the admins know of already are in none.
type inactiveOutcome struct {
	Gone, Reset, NotGone, NotReset []inactiveEntry
}

func inactiveOutcomeOf(entries []inactiveEntry) inactiveOutcome {
	var o inactiveOutcome
	for _, entry := range entries {
		switch {
		case entry.Error == "" && entry.PasswordOnly:
			o.Reset = append(o.Reset, entry)
		case entry.Error == "":
			o.Gone = append(o.Gone, entry)
		case entry.again:
		case entry.PasswordOnly:
			o.NotReset = append(o.NotReset, entry)
		default:
			o.NotGone = append(o.NotGone, entry)
		}
	}

	return o
}

// inactiveMessage is what the system admins are told, or "" when nothing was
// done and nothing has failed that they do not know of.
func inactiveMessage(entries []inactiveEntry) string {
	var lines []string
	name := func(entries []inactiveEntry, line func(inactiveEntry) string) {
		for _, entry := range entries[:min(len(entries), inactiveMostTold)] {
			lines = append(lines, "- @"+entry.Username+line(entry))
		}
		if more := len(entries) - inactiveMostTold; more > 0 {
			lines = append(lines, fmt.Sprintf("- and %d more", more))
		}
	}
	lastUsed := func(entry inactiveEntry) string {
		return ", last used on " + time.UnixMilli(entry.Last).Format(inactiveDateLayout)
	}

	o := inactiveOutcomeOf(entries)
	if n := len(o.Gone); n > 0 {
		lines = append(lines, fmt.Sprintf("%s deactivated after %d days without activity:", historyPlural(n, "account was", "accounts were"), o.Gone[0].Days))
		name(o.Gone, lastUsed)
		back := "To let somebody back in, activate the account in **System Console > Users**."
		if slices.ContainsFunc(o.Gone, func(entry inactiveEntry) bool { return entry.Password }) {
			back += " Their old password no longer works: they choose a new one with **Forgot your password?**, or you set one there."
		}
		lines = append(lines, "", back, "")
	}
	if n := len(o.Reset); n > 0 {
		lines = append(lines, fmt.Sprintf("%s reset after %d days without activity:", inactivePasswords(n, "account was", "accounts were"), o.Reset[0].Days))
		name(o.Reset, lastUsed)
		still := "The account is still active."
		if n > 1 {
			still = "The accounts are still active."
		}
		lines = append(lines, "", fmt.Sprintf("%s Whoever comes back chooses a new password with **Forgot your password?**, or you set one in **System Console > Users**. An account nobody uses for %d days is deactivated.", still, o.Reset[0].deactivateDays), "")
	}
	why := func(entry inactiveEntry) string {
		if entry.Password {
			return ": its password was erased. " + entry.Error
		}
		return ": " + entry.Error
	}
	if n := len(o.NotGone); n > 0 {
		lines = append(lines, historyPlural(n, "inactive account", "inactive accounts")+" could not be deactivated. This is tried again every day:")
		name(o.NotGone, why)
		lines = append(lines, "")
	}
	if n := len(o.NotReset); n > 0 {
		lines = append(lines, inactivePasswords(n, "inactive account", "inactive accounts")+" could not be reset. This is tried again every day:")
		name(o.NotReset, why)
		lines = append(lines, "")
	}

	return strings.TrimSuffix(strings.Join(lines, "\n"), "\n")
}
