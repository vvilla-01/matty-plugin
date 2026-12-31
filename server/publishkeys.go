package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/big"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
	"github.com/mattermost/mattermost/server/public/pluginapi/cluster"
)

// Bearer tokens the plugin makes ("Set up streaming"). While an admin has
// entered Broadcast Box's admin token, anybody but guests and bots gets a
// stream of their own with one press: the plugin reserves a name for them,
// has Broadcast Box make the profile, and links it to their account. That is a
// link like any other, so it unlocks the whole panel.
//
// What is kept, besides the link's own entries (links.go):
//
//	pubkey_user_<userID> -> publishKeyRecord: the name reserved for them, and
//	                        whether an admin has kept them from having one
//	pubkey_name_<name>   -> userID, for good: a name is never used twice
//
// The record is written before Broadcast Box is asked for anything, so a try
// that broke off is finished by the next one, under the same name, and only a
// profile somebody's own record names is ever taken for theirs. It outlives an
// unlink, so setting up again gives the same stream back.
//
// A person who may no longer have one (their account was deactivated or made a
// guest, or an admin unlinked them) has it closed: Broadcast Box replaces the
// token, so theirs is worth nothing, and stops listing the stream, which takes
// a running one out of the panel at once. The hook for a deactivation does it,
// and a look every minute does what was missed, and opens it again for whoever
// is back. The profile is never removed: its name would be free for anybody.
//
// A stream an admin made by hand on Broadcast Box and somebody linked can be
// taken over (publishkeys_admin.go). From then on the record names it, and
// everything here goes for it too.
//
// Whose password changed gets another token as well, whoever changed it and
// however: by a link in an email, in the System Console, in their own settings,
// or erased for want of use (inactive_run.go). Mattermost tells a plugin
// nothing of it, but every account says when its password last changed, and the
// record holds what it said as the token was made. The look compares the two,
// and so do a sign-in and every press, so that no old token is shown after it.
//
// The token is shown to its owner alone, on a press, and never in /me.

const (
	kvPublishKeyUser = "pubkey_user_"
	kvPublishKeyName = "pubkey_name_"

	publishKeyVersion = 1

	publishKeysPath = "/api/v1/me/publish-key"

	publishKeyJob      = "publish_keys"
	publishKeyEvery    = time.Minute
	publishKeyWarn     = time.Hour // how often a look that fails says so
	publishKeyStopWait = 5 * time.Second

	// How long one press may take altogether, whoever has gone meanwhile, and
	// how long it waits for the one before it.
	publishKeyTime = 45 * time.Second
	publishKeyWait = 10 * time.Second

	// A name is the username, and after a dash this many of these characters:
	// no vowels, so that they make no word, and none that is taken for another.
	publishKeyTail    = 5
	publishKeyLetters = "23456789bcdfghjkmnpqrstvwxz"
	publishKeyBase    = 40 // runes of the username at the most

	publishKeyTries = 20

	// publishKeyOwed, as the time a token's password had last changed, is of no
	// password: the token is to be replaced whatever Mattermost says.
	publishKeyOwed = -1
)

// What is said when somebody can't have a token made or shown.
const (
	publishKeyOffText         = "This server doesn’t make bearer tokens. Ask an admin for yours."
	publishKeyBlockedText     = "An admin has switched this off for you. Ask them to allow it again."
	publishKeyGuestText       = "Guests can’t set up streaming here."
	publishKeyLinkedText      = "You have linked a stream already. Unlink it first, then set up streaming."
	publishKeyNoneText        = "Your bearer token was not made here, so it can’t be shown."
	publishKeyGoneText        = "Broadcast Box no longer has your bearer token. Make a new one."
	publishKeyUnreachableText = "Broadcast Box is not answering as it should. Try again later, or ask an admin to look at it."
	publishKeyStoreText       = "That could not be saved. Try again in a moment."
	publishKeySessionText     = "Only you can do this, from Matty itself."
	publishKeySignInText      = "Your password changed after you signed in here. Sign out and in again to see your bearer token."
	publishKeyBusyText        = "Too many people are setting up streaming at once. Try again in a moment."
	publishKeyNotYoursText    = "That token was made for somebody else, so it can’t be linked to your account."
)

var (
	errPublishKeyBlocked = errors.New("an admin has blocked it")
	errPublishKeyGuest   = errors.New("not an account that may have one")
	errPublishKeyLinked  = errors.New("another stream is linked")
	errPublishKeyNone    = errors.New("no token of theirs was made here")
	errPublishKeyGone    = errors.New("Broadcast Box has no profile under the name")
	errPublishKeyBusy    = errors.New("another one is taking too long")
)

// publishKeyRecord is what is kept about somebody's stream here.
type publishKeyRecord struct {
	Version int    `json:"v"`
	Key     string `json:"key,omitempty"` // the name reserved for them
	At      int64  `json:"at,omitempty"`  // when, in milliseconds

	// Closed is set once Broadcast Box has replaced the token and stopped
	// listing the stream. Unseen says that the token is not the one its owner
	// was last shown.
	Closed bool `json:"closed,omitempty"`
	Unseen bool `json:"unseen,omitempty"`

	// Password is when the password had last changed, as Mattermost says it, by
	// the time this token was made or taken over, or publishKeyOwed.
	Password int64 `json:"password,omitempty"`

	BlockedAt int64  `json:"blockedAt,omitempty"`
	BlockedBy string `json:"blockedBy,omitempty"`
}

func (r publishKeyRecord) blocked() bool { return r.BlockedAt != 0 }

// owe is that the token must be replaced, unless it was as the stream was
// closed.
func (r *publishKeyRecord) owe() {
	if r.Key != "" && !r.Closed {
		r.Password = publishKeyOwed
	}
}

// names is whether the record's stream is this one.
func (r publishKeyRecord) names(streamKey string) bool {
	return r.Key != "" && normalizeKey(r.Key) == normalizeKey(streamKey)
}

// publishKeyWord is what /access and /me say about it, for the reader alone:
// that they may set up streaming here, or that the token of the stream they
// have linked was made here and can be shown, and whether it is another one
// than they were last shown. Absent when there is nothing to say, and while no
// admin token is entered.
type publishKeyWord struct {
	CanMake  bool `json:"canMake,omitempty"`
	Made     bool `json:"made,omitempty"`
	Replaced bool `json:"replaced,omitempty"`
}

// publishKeyAnswer is a token, for its owner. Replaced says that it is another
// one than they were last shown, without their having asked for a new one.
type publishKeyAnswer struct {
	Token    string `json:"token"`
	Whip     string `json:"whip,omitempty"`
	Replaced bool   `json:"replaced,omitempty"`
}

// makesPublishKeys is whether people can have a bearer token made here.
func (c *configuration) makesPublishKeys() bool {
	return c.BroadcastBoxAdminToken != "" && c.validate() == nil
}

// ---- The record ------------------------------------------------------------

func readPublishKey(raw []byte) (publishKeyRecord, error) {
	record := publishKeyRecord{Version: publishKeyVersion}
	if len(raw) == 0 {
		return record, nil
	}
	if err := json.Unmarshal(raw, &record); err != nil {
		return record, err
	}
	if record.Version != publishKeyVersion {
		return record, errors.New("it was saved by a newer version")
	}

	return record, nil
}

// publishKeyOf is somebody's record, an empty one when there is none. One that
// can't be read is an error: it may be what keeps them out.
func (p *Plugin) publishKeyOf(userID string) (publishKeyRecord, error) {
	raw, appErr := p.API.KVGet(kvPublishKeyUser + userID)
	if appErr != nil {
		return publishKeyRecord{}, errStore
	}
	record, err := readPublishKey(raw)
	if err != nil {
		p.API.LogWarn("Could not read the record of a bearer token made here", "user_id", userID, "error", err.Error())
		return publishKeyRecord{}, errStore
	}

	return record, nil
}

// changePublishKey changes somebody's record by compare-and-set. change may run
// more than once.
func (p *Plugin) changePublishKey(userID string, change func(*publishKeyRecord) error) (publishKeyRecord, error) {
	var kept publishKeyRecord
	err := p.casUpdate(kvPublishKeyUser+userID, func(raw []byte) ([]byte, error) {
		record, err := readPublishKey(raw)
		if err != nil {
			p.API.LogWarn("Could not read the record of a bearer token made here", "user_id", userID, "error", err.Error())
			return nil, errStore
		}
		before := record
		if err := change(&record); err != nil {
			return nil, err
		}
		kept = record
		if record == before {
			return nil, nil
		}

		return json.Marshal(record)
	})
	if err != nil {
		return publishKeyRecord{}, err
	}

	return kept, nil
}

// publishKeyOwner is whom a stream's name was reserved for here, or "".
func (p *Plugin) publishKeyOwner(streamKey string) (string, error) {
	raw, appErr := p.API.KVGet(kvPublishKeyName + normalizeKey(streamKey))
	if appErr != nil {
		return "", errStore
	}

	return string(raw), nil
}

// mayHavePublishKey is whether somebody's account is one that may have a token
// made: active, and neither a guest nor a bot. Asked of Mattermost each time,
// and an answer that did not come is an error.
func (p *Plugin) mayHavePublishKey(userID string) (*model.User, bool, error) {
	user, appErr := p.API.GetUser(userID)
	switch {
	case appErr != nil && appErr.StatusCode == http.StatusNotFound:
		return nil, false, nil
	case appErr != nil:
		return nil, false, errStore
	case user == nil:
		return nil, false, errStore
	}

	return user, user.DeleteAt == 0 && !user.IsBot && !user.IsGuest(), nil
}

// publishKeyWordFor is what a reader is told, given their access and the key
// they have linked. What can't be read is left out. A session that is known and
// is an integration's, as when an app is signed in with an access token, is
// told nothing, since every press from it is refused (handlePublishKey).
func (p *Plugin) publishKeyWordFor(sessionID, userID string, level access, key string, cfg *configuration) *publishKeyWord {
	if !cfg.makesPublishKeys() {
		return nil
	}
	if sessionID != "" && !p.interactiveSession(&plugin.Context{SessionId: sessionID}, userID) {
		return nil
	}
	if level != accessLinked {
		if member, err := p.memberOf(userID); err != nil || !member {
			return nil
		}
	}
	record, err := p.publishKeyOf(userID)
	if err != nil || record.blocked() {
		return nil
	}
	if level != accessLinked {
		return &publishKeyWord{CanMake: true}
	}
	if !record.names(key) {
		return nil
	}

	return &publishKeyWord{Made: true, Replaced: record.Unseen}
}

// ---- One at a time ---------------------------------------------------------

// publishKeyRuntime is this node's part.
type publishKeyRuntime struct {
	// turn is held by whatever is asking Broadcast Box to change something.
	turn chan struct{}

	mu     sync.Mutex
	job    clipsJob
	cancel context.CancelFunc

	// The look's own: who has a stream made here, as every look so far has
	// listed them, and when it last said that it could not do its part.
	people   map[string]bool
	warnedAt time.Time

	// What tests replace.
	schedule func(api cluster.JobPluginAPI, run func()) (clipsJob, error)
	wait     time.Duration
}

func (p *Plugin) publishKeys() *publishKeyRuntime {
	p.publishKeyOnce.Do(func() {
		p.publishKeyState = &publishKeyRuntime{
			turn: make(chan struct{}, 1),
			wait: publishKeyWait,
			schedule: func(api cluster.JobPluginAPI, run func()) (clipsJob, error) {
				job, err := cluster.Schedule(api, publishKeyJob, cluster.MakeWaitForInterval(publishKeyEvery), run)
				if err != nil {
					return nil, err
				}

				return job, nil
			},
		}
	})

	return p.publishKeyState
}

// hold waits for this node's turn. Two servers of a cluster can still ask at
// once; the record keeps them to one name.
func (r *publishKeyRuntime) hold(ctx context.Context) (func(), error) {
	timer := time.NewTimer(r.wait)
	defer timer.Stop()

	select {
	case r.turn <- struct{}{}:
		return func() { <-r.turn }, nil
	case <-timer.C:
		return nil, errPublishKeyBusy
	case <-ctx.Done():
		return nil, errPublishKeyBusy
	}
}

// ---- Making, showing and replacing -----------------------------------------

// publishKeyName is a new name for somebody's stream. The random end keeps it
// from being guessed, and from being a name somebody's hours or clips are
// already under.
//
// Without underscores and dots: Broadcast Box 2.0.2 reads a name up to its
// first underscore when it replaces or removes a token, and refuses to play
// one with a dot.
func publishKeyName(username string) (string, error) {
	base := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}

		return '-'
	}, strings.ToLower(username))
	base = strings.Trim(cutRunes(base, publishKeyBase), "-")
	if base == "" {
		base = "stream"
	}

	tail := make([]byte, publishKeyTail)
	for i := range tail {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(publishKeyLetters))))
		if err != nil {
			return "", err
		}
		tail[i] = publishKeyLetters[n.Int64()]
	}

	return base + "-" + string(tail), nil
}

// reservePublishKey gives somebody a name, written down before Broadcast Box
// hears of it: one no profile, no link and nobody else here has or had.
func (p *Plugin) reservePublishKey(user *model.User, listed []bbAdminProfile) (publishKeyRecord, error) {
	for range publishKeyTries {
		name, err := publishKeyName(user.Username)
		if err != nil {
			return publishKeyRecord{}, err
		}
		if anyProfileLike(listed, name) {
			continue
		}
		if owner, err := p.linkedUser(name); err != nil {
			return publishKeyRecord{}, errStore
		} else if owner != "" {
			continue
		}

		free, appErr := p.API.KVCompareAndSet(kvPublishKeyName+normalizeKey(name), nil, []byte(user.Id))
		if appErr != nil {
			return publishKeyRecord{}, errStore
		}
		if !free {
			continue
		}

		record, err := p.changePublishKey(user.Id, func(record *publishKeyRecord) error {
			if record.blocked() {
				return errPublishKeyBlocked
			}
			if record.Key == "" {
				record.Key, record.At, record.Password = name, nowMillis(), user.LastPasswordUpdate
			}

			return nil
		})
		if err != nil || record.Key != name {
			// Never told to anybody, so it is nobody's.
			_ = p.API.KVDelete(kvPublishKeyName + normalizeKey(name))
		}

		return record, err
	}

	return publishKeyRecord{}, errors.New("no free name was found")
}

// profileFor is the profile under somebody's own name, made if there is none.
// listed is the list as just read.
func (p *Plugin) profileFor(ctx context.Context, cfg *configuration, key string, listed []bbAdminProfile) (*bbAdminProfile, error) {
	profile, err := profileNamed(listed, key)
	if err != nil || profile != nil {
		return profile, err
	}

	// A refusal is not the end of it: the profile may be there by now, made by
	// another server of the cluster.
	refused := p.addProfile(ctx, cfg, key)
	if listed, err = p.listProfiles(ctx, cfg); err != nil {
		return nil, err
	}
	if profile, err = profileNamed(listed, key); err != nil || profile != nil {
		return profile, err
	}
	if refused != nil {
		return nil, refused
	}

	return nil, errPublishKeyGone
}

// makePublishKey sets up streaming for somebody and is the name of their
// stream. Pressed again, it changes nothing.
func (p *Plugin) makePublishKey(ctx context.Context, cfg *configuration, user *model.User) (string, error) {
	linked, err := p.linkOf(user.Id)
	if err != nil {
		return "", errStore
	}
	record, err := p.publishKeyOf(user.Id)
	switch {
	case err != nil:
		return "", err
	case record.blocked():
		return "", errPublishKeyBlocked
	case linked != "" && record.names(linked):
		return linked, nil
	case linked != "":
		return "", errPublishKeyLinked
	}

	listed, err := p.listProfiles(ctx, cfg)
	if err != nil {
		return "", err
	}
	if record.Key == "" {
		if record, err = p.reservePublishKey(user, listed); err != nil {
			return "", err
		}
	}
	profile, err := p.profileFor(ctx, cfg, record.Key, listed)
	due := !record.Closed && record.Password != user.LastPasswordUpdate
	if err == nil && due {
		profile, err = p.renewToken(ctx, cfg, profile)
	}
	if err != nil {
		return "", err
	}
	if !profile.IsPublic {
		if err := p.saveProfile(ctx, cfg, profile.Token, profile.MOTD, true); err != nil {
			return "", err
		}
	}

	// Never by taking it from somebody, as proving a token would (setLink).
	if owner, err := p.streamOwner(record.Key); err != nil {
		return "", errStore
	} else if owner != "" && owner != user.Id {
		return "", errors.New("the name reserved for them is linked to somebody else")
	}
	if err := p.setLink(user.Id, record.Key, profile.Token); err != nil {
		p.API.LogWarn("Could not save a stream link", "user_id", user.Id, "error", err.Error())
		return "", errStore
	}

	// An admin may have unlinked them, or their account may have gone, while
	// Broadcast Box was being asked.
	_, may, err := p.mayHavePublishKey(user.Id)
	if err == nil && !may {
		err = errPublishKeyGuest
	}
	if err == nil {
		_, err = p.changePublishKey(user.Id, func(record *publishKeyRecord) error {
			if record.blocked() {
				return errPublishKeyBlocked
			}
			record.Closed, record.Password = false, user.LastPasswordUpdate
			record.Unseen = record.Unseen || due

			return nil
		})
	}
	if err != nil {
		if undo := p.clearLink(user.Id); undo != nil {
			p.API.LogWarn("Could not take back a stream link", "user_id", user.Id, "error", undo.Error())
		}
		p.accessForget(user.Id)

		return "", err
	}

	p.API.LogInfo("Somebody set up streaming", "user_id", user.Id)
	p.refreshSoon()
	p.clipsLinkChanged(user.Id)
	p.accessChanged(user.Id)

	return record.Key, nil
}

// keepPublishToken replaces the token kept with somebody's link, while that is
// the link to this stream.
func (p *Plugin) keepPublishToken(userID, key, token string) error {
	p.linkWriteLock.Lock()
	defer p.linkWriteLock.Unlock()

	linked, err := p.linkOf(userID)
	if err != nil {
		return errStore
	}
	if normalizeKey(linked) != normalizeKey(key) || p.getLinkedToken(userID) == token {
		return nil
	}
	if appErr := p.API.KVSet(kvLinkTokenPrefix+userID, []byte(token)); appErr != nil {
		return errStore
	}

	return nil
}

// renewToken has Broadcast Box replace the token of a profile, and is the
// profile with the new one.
func (p *Plugin) renewToken(ctx context.Context, cfg *configuration, profile *bbAdminProfile) (*bbAdminProfile, error) {
	refused := p.resetToken(ctx, cfg, profile.StreamKey)
	listed, err := p.listProfiles(ctx, cfg)
	if err != nil {
		return nil, err
	}
	renewed, err := profileNamed(listed, profile.StreamKey)
	switch {
	case err != nil:
		return nil, err
	case renewed == nil:
		return nil, errPublishKeyGone
	case renewed.Token == profile.Token && refused != nil:
		return nil, refused
	case renewed.Token == profile.Token:
		return nil, errors.New("Broadcast Box kept the old token")
	}

	return renewed, nil
}

// showPublishKey is somebody's token as Broadcast Box has it now, or with renew
// a new one, after which the old one is refused. It is a new one also when
// their password changed since the token was made, and nothing replaced it yet.
// The second answer is whether it is another one than they were last shown,
// though they did not ask for a new one.
func (p *Plugin) showPublishKey(ctx context.Context, cfg *configuration, user *model.User, renew bool) (string, bool, error) {
	userID := user.Id
	record, err := p.publishKeyOf(userID)
	if err != nil {
		return "", false, err
	}
	due := !record.Closed && record.Password != user.LastPasswordUpdate
	if record.blocked() {
		return "", false, errPublishKeyBlocked
	}
	linked, err := p.linkOf(userID)
	if err != nil {
		return "", false, errStore
	}
	if !record.names(linked) {
		return "", false, errPublishKeyNone
	}

	listed, err := p.listProfiles(ctx, cfg)
	if err != nil {
		// Broadcast Box is down, say: the one kept with the link is as good.
		if stored := p.getLinkedToken(userID); !renew && !due && !record.Closed && stored != "" {
			return stored, false, nil
		}

		return "", false, err
	}
	profile, err := profileNamed(listed, record.Key)
	switch {
	case err != nil:
	case profile == nil && !renew:
		err = errPublishKeyGone
	case profile == nil:
		profile, err = p.profileFor(ctx, cfg, record.Key, listed)
	case renew || due:
		// Written down first: if Broadcast Box replaces the token and its answer
		// is lost, the look makes another one, and the panel tells them.
		if err = p.owePublishKey(userID); err == nil {
			profile, err = p.renewToken(ctx, cfg, profile)
		}
	}
	if err != nil {
		return "", false, err
	}

	if record.Closed && !profile.IsPublic {
		if err := p.saveProfile(ctx, cfg, profile.Token, profile.MOTD, true); err != nil {
			return "", false, err
		}
	}
	if err := p.keepPublishToken(userID, record.Key, profile.Token); err != nil {
		return "", false, err
	}
	if _, err := p.changePublishKey(userID, func(record *publishKeyRecord) error {
		if record.blocked() {
			return errPublishKeyBlocked
		}
		record.Closed, record.Unseen, record.Password = false, false, user.LastPasswordUpdate

		return nil
	}); err != nil {
		return "", false, err
	}
	if renew || due {
		p.API.LogInfo("Somebody had their bearer token replaced", "user_id", userID)
	}
	if record.Unseen {
		p.tellMe(userID)
	}

	return profile.Token, !renew && (due || record.Unseen), nil
}

// ---- Closing and opening ---------------------------------------------------

// closePublishKey makes somebody's token worth nothing and takes their stream
// off Broadcast Box's list, which ends its card and its badge. A stream that is
// running goes on, unseen, until it stops: Broadcast Box can't end one here.
//
// While Broadcast Box doesn't have the profile it is errPublishKeyGone, here
// and below, and nothing is written down: its folder may not be there for a
// while, or the file not be readable, and then the old token is back with it.
//
// streamKey is the stream as its caller read it: with several servers in a
// cluster, the record may name another one by now, which is not to be closed.
func (p *Plugin) closePublishKey(ctx context.Context, cfg *configuration, userID, streamKey string) error {
	record, err := p.publishKeyOf(userID)
	switch {
	case err != nil || record.Key == "":
		return err
	case !record.names(streamKey):
		return errPublishKeyBusy
	case record.Closed:
		return nil
	}
	listed, err := p.listProfiles(ctx, cfg)
	if err != nil {
		return err
	}
	profile, err := profileThere(listed, record.Key)
	if err != nil {
		return err
	}
	if profile, err = p.renewToken(ctx, cfg, profile); err != nil {
		return err
	}
	if err := p.saveProfile(ctx, cfg, profile.Token, profile.MOTD, false); err != nil {
		return err
	}
	if err := p.keepPublishToken(userID, record.Key, profile.Token); err != nil {
		return err
	}
	if _, err := p.changePublishKey(userID, func(record *publishKeyRecord) error {
		if !record.names(streamKey) {
			return errPublishKeyBusy
		}
		record.Closed, record.Unseen = true, true

		return nil
	}); err != nil {
		return err
	}
	p.refreshSoon()

	return nil
}

// openPublishKey lists somebody's stream again, for an account that is back.
// Their token stays the new one, which the panel tells them, and which nobody
// has seen, whatever became of the password meanwhile.
func (p *Plugin) openPublishKey(ctx context.Context, cfg *configuration, record publishKeyRecord, user *model.User) error {
	listed, err := p.listProfiles(ctx, cfg)
	if err != nil {
		return err
	}
	profile, err := profileThere(listed, record.Key)
	if err != nil {
		return err
	}
	if !profile.IsPublic {
		if err := p.saveProfile(ctx, cfg, profile.Token, profile.MOTD, true); err != nil {
			return err
		}
	}
	_, err = p.changePublishKey(user.Id, func(record *publishKeyRecord) error {
		record.Closed, record.Password = false, user.LastPasswordUpdate

		return nil
	})

	return err
}

// replaceAfterPassword gives somebody another token, as their password changed
// since theirs was made, or as it is still owed (publishKeyOwed). Whoever knew
// the old one can't start a stream any more. One that is running goes on until
// it stops, since that may well be them: Broadcast Box can't end one here. The
// panel tells them.
func (p *Plugin) replaceAfterPassword(ctx context.Context, cfg *configuration, record publishKeyRecord, user *model.User) error {
	listed, err := p.listProfiles(ctx, cfg)
	if err != nil {
		return err
	}
	profile, err := profileThere(listed, record.Key)
	if err != nil {
		return err
	}
	if profile, err = p.renewToken(ctx, cfg, profile); err != nil {
		return err
	}
	if err := p.keepPublishToken(user.Id, record.Key, profile.Token); err != nil {
		return err
	}
	if _, err := p.changePublishKey(user.Id, func(record *publishKeyRecord) error {
		record.Unseen, record.Password = true, user.LastPasswordUpdate

		return nil
	}); err != nil {
		return err
	}
	p.API.LogInfo("Replaced somebody's bearer token, as their password or their account changed or an admin asked", "user_id", user.Id)
	p.tellMe(user.Id)

	return nil
}

// settlePublishKey closes or opens somebody's stream if what stands is not what
// should: closed for whoever is blocked or may not have one, open for everybody
// else, with another token if their password changed. A guest is unlinked as
// well, as the link was given to somebody who was not one, and so is whoever
// was blocked while a link was being made. It is an error when Broadcast Box or
// the store did not answer.
func (p *Plugin) settlePublishKey(ctx context.Context, cfg *configuration, userID string) error {
	record, err := p.publishKeyOf(userID)
	if err != nil || record.Key == "" {
		return err
	}
	user, may, err := p.mayHavePublishKey(userID)
	if err != nil {
		return err
	}

	if may && !record.blocked() {
		switch {
		case record.Closed:
			return p.openPublishKey(ctx, cfg, record, user)
		case record.Password != user.LastPasswordUpdate:
			return p.replaceAfterPassword(ctx, cfg, record, user)
		}

		return nil
	}

	if record.blocked() || user != nil && user.DeleteAt == 0 {
		if linked, err := p.linkOf(userID); err != nil {
			return errStore
		} else if record.names(linked) {
			if err := p.clearLink(userID); err != nil {
				return errStore
			}
			p.afterUnlink(userID)
		}
	}
	// Written down first, or somebody allowed one again before Broadcast Box
	// answers would keep the old token.
	if err := p.owePublishKey(userID); err != nil {
		return err
	}
	if err := p.closePublishKey(ctx, cfg, userID, record.Key); err != nil {
		return err
	}
	if !record.Closed {
		p.API.LogInfo("Replaced the bearer token of somebody who may no longer have one", "user_id", userID)
	}

	return nil
}

// owePublishKey writes down that somebody's token is to be replaced, if it was
// not yet.
func (p *Plugin) owePublishKey(userID string) error {
	_, err := p.changePublishKey(userID, func(record *publishKeyRecord) error {
		record.owe()

		return nil
	})

	return err
}

// publishKeyChanged is told that something may have changed about somebody's
// account: it was deactivated, its password was erased, or they signed in. What
// it can't do now, the look does.
func (p *Plugin) publishKeyChanged(userID string) {
	cfg := p.getConfiguration()
	if userID == "" || !cfg.makesPublishKeys() {
		return
	}
	p.goSafely("looking after a bearer token made here", func() {
		if record, err := p.publishKeyOf(userID); err != nil || record.Key == "" {
			return
		}
		if err := p.settleInTurn(context.Background(), cfg, userID); err != nil && !errors.Is(err, errPublishKeyGone) {
			p.API.LogWarn("Could not bring a bearer token made here up to date; it is tried again within a minute", "user_id", userID, "error", err.Error())
		}
	})
}

func (p *Plugin) settleInTurn(ctx context.Context, cfg *configuration, userID string) error {
	ctx, cancel := context.WithTimeout(ctx, publishKeyTime)
	defer cancel()

	release, err := p.publishKeys().hold(ctx)
	if err != nil {
		return err
	}
	defer release()

	return p.settlePublishKey(ctx, cfg, userID)
}

// publishKeyPeople is who has a stream made here, or had: listed at every look,
// since somebody may have set one up through another server of the cluster. A
// list can miss somebody (kvKeysWithPrefix), so nobody is taken out again: a
// record is never deleted.
func (p *Plugin) publishKeyPeople() []string {
	listed := p.kvKeysWithPrefix(kvPublishKeyUser)

	r := p.publishKeys()
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.people == nil {
		r.people = map[string]bool{}
	}
	for _, entry := range listed {
		r.people[strings.TrimPrefix(entry, kvPublishKeyUser)] = true
	}

	return slices.Sorted(maps.Keys(r.people))
}

// checkPublishKeys is the look, once a minute, at everybody who has a stream
// made here. It asks Broadcast Box nothing while all stands as it should.
func (p *Plugin) checkPublishKeys(ctx context.Context) {
	cfg := p.getConfiguration()
	if !cfg.makesPublishKeys() {
		return
	}

	var last error
	for _, userID := range p.publishKeyPeople() {
		if ctx.Err() != nil {
			return
		}
		err := p.settleInTurn(ctx, cfg, userID)
		// A profile that is not there is no fault, as an admin may have removed
		// it. It is asked for again at the next look.
		if err == nil || errors.Is(err, errPublishKeyGone) {
			continue
		}
		last = err
		if errors.Is(err, errProfileTwice) || errors.Is(err, errStore) {
			continue
		}
		// About this one person, or is Broadcast Box not answering? The rest
		// would only wait for it too.
		if errors.Is(err, errPublishKeyBusy) || !p.boxAnswers(ctx, cfg) {
			break
		}
	}

	r := p.publishKeys()
	r.mu.Lock()
	warn := last != nil && time.Since(r.warnedAt) >= publishKeyWarn
	if warn {
		r.warnedAt = time.Now()
	} else if last == nil {
		r.warnedAt = time.Time{}
	}
	r.mu.Unlock()
	if warn {
		p.API.LogWarn("Could not bring every bearer token made here up to date; it is tried again every minute", "error", last.Error())
	}
}

// boxAnswers is whether Broadcast Box gives its list of profiles.
func (p *Plugin) boxAnswers(ctx context.Context, cfg *configuration) bool {
	ctx, cancel := context.WithTimeout(ctx, publishKeyTime)
	defer cancel()
	_, err := p.listProfiles(ctx, cfg)

	return err == nil
}

func (p *Plugin) startPublishKeys() {
	p.stopPublishKeys()

	r := p.publishKeys()
	ctx, cancel := context.WithCancel(context.Background())
	job, err := r.schedule(p.API, func() { p.safely("looking after the bearer tokens made here", func() { p.checkPublishKeys(ctx) }) })
	if err != nil {
		cancel()
		p.API.LogWarn("Could not schedule the look after the bearer tokens made here", "error", err.Error())
		return
	}

	r.mu.Lock()
	r.job, r.cancel = job, cancel
	r.mu.Unlock()
}

func (p *Plugin) stopPublishKeys() {
	r := p.publishKeys()
	r.mu.Lock()
	job, cancel := r.job, r.cancel
	r.job, r.cancel = nil, nil
	r.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if job != nil && !closeInTime(job, publishKeyStopWait) {
		p.API.LogInfo("Not waiting any longer for the look after the bearer tokens made here to stop")
	}
}

// ---- The routes ------------------------------------------------------------

// publishKeyRefuse answers a press that came to nothing.
func (p *Plugin) publishKeyRefuse(w http.ResponseWriter, userID string, err error) {
	switch {
	case errors.Is(err, errPublishKeyBlocked):
		writeCodedError(w, http.StatusForbidden, publishKeyBlockedText, "blocked")
	case errors.Is(err, errPublishKeyGuest):
		writeCodedError(w, http.StatusForbidden, publishKeyGuestText, "guest")
	case errors.Is(err, errPublishKeyLinked):
		writeCodedError(w, http.StatusConflict, publishKeyLinkedText, "linked")
	case errors.Is(err, errPublishKeyNone):
		writeCodedError(w, http.StatusConflict, publishKeyNoneText, "not_made")
	case errors.Is(err, errPublishKeyGone):
		writeCodedError(w, http.StatusConflict, publishKeyGoneText, "gone")
	case errors.Is(err, errPublishKeyBusy), errors.Is(err, errTooBusy):
		writeCodedError(w, http.StatusServiceUnavailable, publishKeyBusyText, "busy")
	case errors.Is(err, errStore):
		p.API.LogWarn("Could not read or save what a bearer token needs", "user_id", userID)
		writeCodedError(w, http.StatusServiceUnavailable, publishKeyStoreText, accessCodeStore)
	default:
		p.API.LogWarn("Broadcast Box did not do what a bearer token needs", "user_id", userID, "error", err.Error())
		writeCodedError(w, http.StatusBadGateway, publishKeyUnreachableText, codeUnreachable)
	}
}

// handlePublishKey answers the three presses, all POST: publishKeysPath sets
// up streaming, /show answers with the caller's token and /new with a new one.
// For the person themselves in a session of their own, never an integration.
func (p *Plugin) handlePublishKey(w http.ResponseWriter, r *http.Request, c *plugin.Context, userID string) {
	w.Header().Set("Cache-Control", "no-store")

	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed.")
		return
	}
	cfg := p.getConfiguration()
	if !cfg.makesPublishKeys() {
		writeCodedError(w, http.StatusServiceUnavailable, publishKeyOffText, "off")
		return
	}
	if !p.interactiveSession(c, userID) {
		writeCodedError(w, http.StatusForbidden, publishKeySessionText, "session")
		return
	}
	user, may, err := p.mayHavePublishKey(userID)
	if err == nil && !may {
		err = errPublishKeyGuest
	}
	if err != nil {
		p.publishKeyRefuse(w, userID, err)
		return
	}
	if r.URL.Path != publishKeysPath && p.signedInBeforePassword(c.SessionId, user) {
		writeCodedError(w, http.StatusForbidden, publishKeySignInText, "session")
		return
	}
	if limiter := p.limiters().publishKey; !limiter.allow(userID) {
		writeTooMany(w, linkTooMany, limiter, userID, time.Now())
		return
	}

	// Finished though whoever pressed has gone: half of it would be left for
	// the next press.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), publishKeyTime)
	defer cancel()
	release, err := p.publishKeys().hold(ctx)
	if err != nil {
		p.publishKeyRefuse(w, userID, err)
		return
	}
	defer release()

	if r.URL.Path == publishKeysPath {
		key, err := p.makePublishKey(ctx, cfg, user)
		if err != nil {
			p.publishKeyRefuse(w, userID, err)
			return
		}
		writeJSON(w, http.StatusOK, p.linked(userID, key))

		return
	}

	token, replaced, err := p.showPublishKey(ctx, cfg, user, r.URL.Path == publishKeysPath+"/new")
	if err != nil {
		p.publishKeyRefuse(w, userID, err)
		return
	}
	writeJSON(w, http.StatusOK, publishKeyAnswer{Token: token, Whip: cfg.WhipURL, Replaced: replaced})
}

// signedInBeforePassword is whether a session is from before its owner's
// password last changed, on a server that doesn't end such sessions
// (TerminateSessionsOnPasswordChange, which is off where Mattermost was updated
// from a version without it). Whoever the password was changed against may be
// the one signed in, and would only be handed the new token. Where Mattermost
// does end them, the one that is left is the one the password was changed in.
func (p *Plugin) signedInBeforePassword(sessionID string, user *model.User) bool {
	if cfg := p.API.GetConfig(); cfg != nil && cfg.ServiceSettings.TerminateSessionsOnPasswordChange != nil &&
		*cfg.ServiceSettings.TerminateSessionsOnPasswordChange {
		return false
	}
	session, appErr := p.API.GetSession(sessionID)

	return appErr != nil || session == nil || session.CreateAt < user.LastPasswordUpdate
}

// publishKeyLinkRefusal answers a link by a pasted token whose stream was made
// here for somebody: only they can link it, and not while they may not have
// one. Otherwise a token passed on would hand over the account's stream, or a
// guest would be let in by it. True when it has answered.
func (p *Plugin) publishKeyLinkRefusal(w http.ResponseWriter, userID, streamKey string) bool {
	owner, err := p.publishKeyOwner(streamKey)
	if err == nil && owner == "" {
		return false
	}
	if err == nil && owner != userID {
		p.API.LogWarn("Somebody pasted a bearer token that was made here for somebody else", "user_id", userID, "made_for", owner)
		writeCodedError(w, http.StatusForbidden, publishKeyNotYoursText, "not_yours")

		return true
	}
	if err == nil {
		var record publishKeyRecord
		if record, err = p.publishKeyOf(userID); err == nil && record.blocked() {
			err = errPublishKeyBlocked
		}
	}
	if err == nil {
		var may bool
		if _, may, err = p.mayHavePublishKey(userID); err == nil && !may {
			err = errPublishKeyGuest
		}
	}
	if err != nil {
		p.publishKeyRefuse(w, userID, err)
	}

	return err != nil
}

// ---- The admins' side ------------------------------------------------------

// blockPublishKey keeps somebody from setting up streaming, as an admin
// unlinks them, until an admin allows it again. Whether it blocked them: with
// no admin token entered and no stream made for them there is nothing to
// block, and nothing is kept.
func (p *Plugin) blockPublishKey(userID, adminID string) (bool, error) {
	record, err := p.publishKeyOf(userID)
	if err != nil {
		return false, err
	}
	if record.Key == "" && !p.getConfiguration().makesPublishKeys() {
		return false, nil
	}
	_, err = p.changePublishKey(userID, func(record *publishKeyRecord) error {
		if !record.blocked() {
			record.BlockedAt, record.BlockedBy = nowMillis(), adminID
		}
		record.owe()

		return nil
	})

	return err == nil, err
}

// closeBlockedKey closes the stream of somebody who was just blocked, and is
// whether their old token is worth nothing now.
func (p *Plugin) closeBlockedKey(ctx context.Context, userID string) bool {
	cfg := p.getConfiguration()
	if !cfg.makesPublishKeys() {
		return false
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), publishKeyTime)
	defer cancel()

	release, err := p.publishKeys().hold(ctx)
	if err == nil {
		defer release()
		var record publishKeyRecord
		if record, err = p.publishKeyOf(userID); err == nil {
			err = p.closePublishKey(ctx, cfg, userID, record.Key)
		}
	}
	if err != nil {
		p.API.LogWarn("Could not replace the bearer token of somebody an admin unlinked; it is tried again within a minute", "user_id", userID, "error", err.Error())
	}

	return err == nil
}

type publishKeyBlocked struct {
	UserID     string `json:"userId"`
	Username   string `json:"username"`
	Name       string `json:"name"`
	At         int64  `json:"at"`
	ByUsername string `json:"byUsername"`
	State      string `json:"state"` // "active", "deactivated" or "gone"
}

type publishKeysResponse struct {
	On      bool                `json:"on"`      // an admin token is entered
	Made    int                 `json:"made"`    // how many streams are looked after here
	Blocked []publishKeyBlocked `json:"blocked"` // whom an admin has unlinked, and not allowed again
	People  []publishKeyPerson  `json:"people"`  // who has a stream, while an admin token is entered
}

// handleAdminPublishKeys answers /api/v1/admin/publish-keys for the Access
// card: GET says who has a stream and who is kept from setting one up, DELETE
// ?userId=… allows it again. The rest is in publishkeys_admin.go.
func (p *Plugin) handleAdminPublishKeys(w http.ResponseWriter, r *http.Request, adminID string) {
	w.Header().Set("Cache-Control", "no-store")

	if !p.isSystemAdmin(adminID) {
		writeCodedError(w, http.StatusForbidden, letInForbidden, "forbidden")
		return
	}

	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, p.listPublishKeys())
	case http.MethodDelete:
		target := cleanClipUserID(r.URL.Query().Get("userId"))
		if target == "" {
			writeCodedError(w, http.StatusBadRequest, "Say whom to allow again.", codeBadRequest)
			return
		}
		allowed := false
		if _, err := p.changePublishKey(target, func(record *publishKeyRecord) error {
			allowed = record.blocked()
			record.BlockedAt, record.BlockedBy = 0, ""

			return nil
		}); err != nil {
			writeCodedError(w, http.StatusServiceUnavailable, publishKeyStoreText, accessCodeStore)
			return
		}
		if allowed {
			p.API.LogInfo("A system admin lets somebody set up streaming again", "user_id", adminID, "allowed_user_id", target)
			p.accessChanged(target)
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true, "allowed": allowed})
	default:
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed.")
	}
}

func (p *Plugin) listPublishKeys() publishKeysResponse {
	cfg := p.getConfiguration()
	response := publishKeysResponse{On: cfg.makesPublishKeys(), Blocked: []publishKeyBlocked{}, People: []publishKeyPerson{}}
	if response.On {
		response.People = p.listStreams(cfg)
	}
	blockedBy := map[string]string{}
	var people []string
	for _, entry := range p.kvKeysWithPrefix(kvPublishKeyUser) {
		userID := strings.TrimPrefix(entry, kvPublishKeyUser)
		record, err := p.publishKeyOf(userID)
		if err != nil {
			continue
		}
		if record.Key != "" {
			response.Made++
		}
		if record.blocked() {
			response.Blocked = append(response.Blocked, publishKeyBlocked{UserID: userID, At: record.BlockedAt, State: "active"})
			blockedBy[userID] = record.BlockedBy
			people = append(people, userID, record.BlockedBy)
		}
	}

	// Named from the clip store's memory of people, as the let-in list is.
	s := p.clips()
	p.lookUpClipPeople(people, s.now(), false)
	for i := range response.Blocked {
		row := &response.Blocked[i]
		if facts := s.factsOf(row.UserID); facts.userKnown {
			switch {
			case facts.gone:
				row.State = "gone"
			case facts.deactivated:
				row.State = "deactivated"
			}
			if !facts.gone {
				row.Username = facts.username
				if facts.displayName != facts.username {
					row.Name = facts.displayName
				}
			}
		}
		if by := s.factsOf(blockedBy[row.UserID]); by.userKnown && !by.gone {
			row.ByUsername = by.username
		}
	}
	sort.SliceStable(response.Blocked, func(i, j int) bool { return response.Blocked[i].At > response.Blocked[j].At })

	return response
}

// handlePublishKeysTest answers POST /api/v1/admin/publish-keys/test: whether
// Broadcast Box takes the admin token, with the settings as they are entered.
// It changes nothing there.
func (p *Plugin) handlePublishKeysTest(w http.ResponseWriter, r *http.Request, adminID string) {
	w.Header().Set("Cache-Control", "no-store")

	if !p.isSystemAdmin(adminID) {
		writeCodedError(w, http.StatusForbidden, letInForbidden, "forbidden")
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed.")
		return
	}

	saved := p.getConfiguration()
	next := *saved
	var request struct {
		Changes struct {
			BroadcastBoxURL        *string
			BroadcastBoxAdminToken *string
		} `json:"changes"`
	}
	request.Changes.BroadcastBoxURL = &next.BroadcastBoxURL
	request.Changes.BroadcastBoxAdminToken = &next.BroadcastBoxAdminToken
	if err := json.NewDecoder(io.LimitReader(r.Body, maxLetInRequestBytes)).Decode(&request); err != nil && !errors.Is(err, io.EOF) {
		writeCodedError(w, http.StatusBadRequest, letInBadRequest, codeBadRequest)
		return
	}
	if next.BroadcastBoxAdminToken == redactedSetting {
		// What a saved one looks like to a browser.
		next.BroadcastBoxAdminToken = saved.BroadcastBoxAdminToken
	}
	next.normalizeBroadcastBox()

	answer := struct {
		Done   string `json:"done,omitempty"`
		Failed string `json:"failed,omitempty"`
	}{}
	if err := next.validate(); err != nil {
		answer.Failed = "Enter the address of Broadcast Box first: " + err.Error() + "."
		writeJSON(w, http.StatusOK, answer)

		return
	}
	if next.BroadcastBoxAdminToken == "" {
		answer.Failed = "Enter the admin token first."
		writeJSON(w, http.StatusOK, answer)

		return
	}

	asSaved := next.BroadcastBoxURL == saved.BroadcastBoxURL && next.BroadcastBoxAdminToken == saved.BroadcastBoxAdminToken
	p.API.LogInfo("A system admin tests Broadcast Box's admin token", "user_id", adminID, "as_saved", asSaved)
	listed, err := p.listProfiles(r.Context(), &next)
	switch {
	case err == nil:
		answer.Done = fmt.Sprintf("Broadcast Box took the admin token. It has %d reserved streams now.", len(listed))
		if len(listed) == 1 {
			answer.Done = "Broadcast Box took the admin token. It has 1 reserved stream now."
		}
	case boxFault(err) != "":
		answer.Failed = boxFault(err)
	default:
		answer.Failed = "Broadcast Box did not answer at that address."
		p.API.LogWarn("Broadcast Box did not answer a test of its admin token", "error", err.Error())
	}
	writeJSON(w, http.StatusOK, answer)
}
