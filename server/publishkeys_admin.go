package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/mattermost/mattermost/server/public/model"
)

// Everybody's streams, for the admins: taking over the ones that were made by
// hand, and giving somebody another bearer token.
//
// A stream made by hand is one an admin reserved on Broadcast Box, and whose
// token its owner linked here. Taken over, it is theirs as one made here is:
// publishKeyRecord names it, so the token is shown to them, replaced when their
// password changes, and closed when an admin unlinks them or their account
// goes. Nothing on Broadcast Box changes for it. The name, the token in their
// streaming software and their hours all stay.
//
// One stream each: if another one of theirs was looked after here before, its
// token is worth nothing afterwards. Their row names that one, and it is not
// taken over with everybody's.
//
// No answer here holds a token, and no admin is shown one: a new one is for its
// owner to look at.

// What an admin is told when a stream can't be taken over, or its token not be
// replaced.
const (
	takeKeyGuestText    = "Guests, bots and deactivated accounts can’t have a bearer token of their own."
	takeKeyBlockedText  = "They can’t set up streaming, because an admin unlinked them. Allow them again first."
	takeKeyUnlinkedText = "They have no stream linked."
	takeKeyAlwaysOnText = "It is one of the 24/7 stream keys, so its token stays as it is."
	takeKeyNameText     = "Broadcast Box can’t reliably replace the token of a stream with an underscore in its name."
	takeKeyStaleText    = "The token they linked no longer works on Broadcast Box. Ask them to link the one they stream with."
	takeKeyTakenText    = "This stream was given to somebody else before, so it can’t be theirs."
	takeKeyGoneText     = "Broadcast Box has no reserved stream with this name."
	takeKeyTwiceText    = "Broadcast Box has more than one reserved stream it could take for this one."
	takeKeyBoxText      = "Broadcast Box is not answering as it should. Try again later."
	takeKeyWhoText      = "Say whose stream."

	resetKeyBlockedText = "An admin unlinked them, which replaced their token already."
	resetKeyNoneText    = "Their bearer token was made by hand. Take the stream over first."
	resetKeyGoneText    = "Broadcast Box has no reserved stream with this name right now. The token is replaced once it is back."
	resetKeyLaterText   = " It is tried again every minute."
)

var (
	errTakeKeyUnlinked = errors.New("no stream of theirs is linked")
	errTakeKeyAlwaysOn = errors.New("the stream runs around the clock")
	errTakeKeyName     = errors.New("a name with an underscore")
	errTakeKeyStale    = errors.New("the token kept with their link is not the stream's")
	errTakeKeyTaken    = errors.New("the name was reserved here for somebody else")
)

// publishKeyPerson is somebody who has a stream, as the admins see them.
type publishKeyPerson struct {
	UserID    string `json:"userId"`
	Username  string `json:"username"`
	Name      string `json:"name"`
	State     string `json:"state"`     // "active", "deactivated" or "gone"
	StreamKey string `json:"streamKey"` // the stream's name on Broadcast Box

	Made     bool   `json:"made"`     // its token is looked after here
	CanTake  bool   `json:"canTake"`  // made by hand, and it can be taken over
	CanReset bool   `json:"canReset"` // its token can be replaced from here
	Why      string `json:"why"`      // why it can't be taken over, in words, or ""
	Ends     string `json:"ends"`     // another stream of theirs that taking this one over ends, or ""
}

// endsWith is the stream whose token somebody loses when the one they have
// linked is taken over, or "": a record names one stream, so nobody would look
// after the other's token any more. A 24/7 stream is left as it is.
func (r publishKeyRecord) endsWith(cfg *configuration, streamKey string) string {
	if r.Key == "" || r.Closed || r.names(streamKey) || cfg.alwaysOnSet()[normalizeKey(r.Key)] {
		return ""
	}

	return r.Key
}

// takeKeyRefusal is why somebody's stream can't be taken over, of what can be
// said without asking Broadcast Box, or nil.
func takeKeyRefusal(cfg *configuration, record publishKeyRecord, streamKey string, may bool) error {
	switch {
	case streamKey == "":
		return errTakeKeyUnlinked
	case !may:
		return errPublishKeyGuest
	case cfg.alwaysOnSet()[normalizeKey(streamKey)]:
		return errTakeKeyAlwaysOn
	case strings.Contains(streamKey, "_"):
		// Broadcast Box 2.0.2 reads a name up to its first underscore when it
		// replaces a token, so it would refuse to, or do it to another stream.
		return errTakeKeyName
	case record.blocked():
		return errPublishKeyBlocked
	}

	return nil
}

// takeKeyWords is what an admin is told of a stream that was not taken over.
func takeKeyWords(err error) string {
	switch {
	case errors.Is(err, errTakeKeyUnlinked):
		return takeKeyUnlinkedText
	case errors.Is(err, errPublishKeyGuest):
		return takeKeyGuestText
	case errors.Is(err, errTakeKeyAlwaysOn):
		return takeKeyAlwaysOnText
	case errors.Is(err, errTakeKeyName):
		return takeKeyNameText
	case errors.Is(err, errPublishKeyBlocked):
		return takeKeyBlockedText
	case errors.Is(err, errTakeKeyStale):
		return takeKeyStaleText
	case errors.Is(err, errTakeKeyTaken):
		return takeKeyTakenText
	case errors.Is(err, errPublishKeyGone):
		return takeKeyGoneText
	case errors.Is(err, errProfileTwice):
		return takeKeyTwiceText
	case errors.Is(err, errPublishKeyBusy):
		return publishKeyBusyText
	case errors.Is(err, errStore):
		return publishKeyStoreText
	}
	if words := boxFault(err); words != "" {
		return words
	}

	return takeKeyBoxText
}

// boxFault is what to tell an admin about an error of Broadcast Box's admin
// API that they can do something about, or "".
func boxFault(err error) string {
	switch {
	case errors.Is(err, errAdminToken):
		return "Broadcast Box did not take the admin token. It is the value of FRONTEND_ADMIN_TOKEN there, and Broadcast Box reads it only as it starts."
	case errors.Is(err, errAdminClosed):
		return "Something in front of Broadcast Box keeps its admin address closed, as a proxy should. Enter Broadcast Box’s own address on your network as the Broadcast Box URL."
	case errors.Is(err, errProfilesUnread):
		return "Broadcast Box took the admin token but could not list its reserved streams. Look at the folder it keeps its stream profiles in: it holds only their files, and has to be writable."
	}

	return ""
}

// listStreams is everybody who has linked a stream or had one made here, by
// username. It asks Broadcast Box nothing.
func (p *Plugin) listStreams(cfg *configuration) []publishKeyPerson {
	people := []publishKeyPerson{}
	seen := map[string]bool{}
	for _, entry := range p.kvKeysWithPrefix(kvPublishKeyUser, kvLinkByUserPrefix) {
		userID := strings.TrimPrefix(strings.TrimPrefix(entry, kvPublishKeyUser), kvLinkByUserPrefix)
		if seen[userID] {
			continue
		}
		seen[userID] = true
		if person, ok := p.streamPerson(cfg, userID); ok {
			people = append(people, person)
		}
	}
	slices.SortStableFunc(people, func(a, b publishKeyPerson) int {
		return strings.Compare(a.Username, b.Username)
	})

	return people
}

// streamPerson is somebody's row, and whether they have one.
func (p *Plugin) streamPerson(cfg *configuration, userID string) (publishKeyPerson, bool) {
	record, err := p.publishKeyOf(userID)
	if err != nil {
		return publishKeyPerson{}, false
	}
	linked, err := p.linkOf(userID)
	if err != nil {
		return publishKeyPerson{}, false
	}

	// Whoever unlinked the stream made here can still stream with its token.
	// Whom an admin unlinked can't, and is in the list of the blocked.
	person := publishKeyPerson{UserID: userID, State: "active", StreamKey: linked}
	if linked == "" && !record.blocked() {
		person.StreamKey = record.Key
	}
	if person.StreamKey == "" {
		return publishKeyPerson{}, false
	}
	person.Made = record.names(person.StreamKey)

	user, may, err := p.mayHavePublishKey(userID)
	switch {
	case err != nil:
		return person, true
	case user == nil:
		person.State = "gone"
		return person, true
	case user.DeleteAt != 0:
		person.State = "deactivated"
	}
	person.Username = user.Username
	if name := displayNameOf(user); name != user.Username {
		person.Name = name
	}
	if person.Made {
		person.CanReset = may && !record.blocked()
		return person, true
	}
	if refused := takeKeyRefusal(cfg, record, linked, may); refused == nil {
		person.CanTake = true
		person.Ends = record.endsWith(cfg, linked)
	} else if person.State == "active" {
		person.Why = takeKeyWords(refused)
	}

	return person, true
}

// takePublishKey takes somebody's stream over, which was made by hand and
// which they have linked. listed is Broadcast Box's list as just read.
//
// The token has to be the one they proved: a stream an admin has since given to
// somebody else, with a new token, must not be handed back to them, nor that
// token shown to them.
func (p *Plugin) takePublishKey(ctx context.Context, cfg *configuration, user *model.User, may bool, listed []bbAdminProfile) error {
	linked, err := p.linkOf(user.Id)
	if err != nil {
		return errStore
	}
	record, err := p.publishKeyOf(user.Id)
	if err != nil {
		return err
	}
	if record.names(linked) {
		return nil
	}
	if err := takeKeyRefusal(cfg, record, linked, may); err != nil {
		return err
	}
	profile, err := profileThere(listed, linked)
	if err != nil {
		return err
	}
	if err := p.provesStream(ctx, cfg, p.getLinkedToken(user.Id), profile); err != nil {
		return err
	}

	// Only ever one person's, like a name made here.
	name := kvPublishKeyName + normalizeKey(linked)
	reserved, appErr := p.API.KVCompareAndSet(name, nil, []byte(user.Id))
	if appErr != nil {
		return errStore
	}
	if !reserved {
		if owner, err := p.publishKeyOwner(linked); err != nil {
			return err
		} else if owner != user.Id {
			return errTakeKeyTaken
		}
	}

	// It was theirs here before, and taken off the list as that ended.
	if !reserved && !profile.IsPublic {
		err = p.saveProfile(ctx, cfg, profile.Token, profile.MOTD, true)
	}
	if ends := record.endsWith(cfg, linked); err == nil && ends != "" {
		err = p.endPublishKey(ctx, cfg, user.Id, ends)
	}
	if err == nil {
		_, err = p.changePublishKey(user.Id, func(now *publishKeyRecord) error {
			switch {
			case now.blocked():
				return errPublishKeyBlocked
			case now.names(linked):
				// Another server of the cluster was asked as well, and was first.
				return nil
			case now.Key != record.Key:
				return errPublishKeyBusy
			}
			// Of the password as it is now: the token stays until that changes.
			*now = publishKeyRecord{Version: publishKeyVersion, Key: linked, At: nowMillis(), Password: user.LastPasswordUpdate}

			return nil
		})
	}
	if err != nil {
		if now, unread := p.publishKeyOf(user.Id); reserved && unread == nil && !now.names(linked) {
			_ = p.API.KVDelete(name)
		}

		return err
	}
	p.tellMe(user.Id)

	return nil
}

// endPublishKey makes the token of a stream somebody no longer streams with
// worth nothing, before their record names another. Written down first: if
// Broadcast Box replaces the token and its answer is lost, the look does it
// again, and they are told once they are back with that stream. One that isn't
// on Broadcast Box has no token.
func (p *Plugin) endPublishKey(ctx context.Context, cfg *configuration, userID, streamKey string) error {
	if _, err := p.changePublishKey(userID, func(now *publishKeyRecord) error {
		if !now.names(streamKey) {
			return errPublishKeyBusy
		}
		now.owe()

		return nil
	}); err != nil {
		return err
	}
	if err := p.closePublishKey(ctx, cfg, userID, streamKey); err != nil && !errors.Is(err, errPublishKeyGone) {
		return err
	}

	return nil
}

// provesStream is whether a token kept with a link is still the profile's.
// Broadcast Box takes one in any case, so it is asked about one that is
// written differently.
func (p *Plugin) provesStream(ctx context.Context, cfg *configuration, token string, profile *bbAdminProfile) error {
	switch token {
	case profile.Token:
		return nil
	case "":
		return errTakeKeyStale
	}
	proved, err := p.fetchProfileByToken(ctx, cfg, token)
	if err != nil {
		return err
	}
	if proved == nil || proved.StreamKey != profile.StreamKey {
		return errTakeKeyStale
	}

	return nil
}

// resetPublishKey gives somebody another token, as an admin asked, and is
// whether the panel tells them: it does while they are linked, and not whoever
// unlinked the stream themselves, until they set it up again. When Broadcast
// Box doesn't answer, the look does it.
func (p *Plugin) resetPublishKey(ctx context.Context, cfg *configuration, user *model.User) (bool, error) {
	record, err := p.publishKeyOf(user.Id)
	switch {
	case err != nil:
		return false, err
	case record.blocked():
		return false, errPublishKeyBlocked
	case record.Key == "":
		return false, errPublishKeyNone
	}
	linked, err := p.linkOf(user.Id)
	if err != nil {
		return false, errStore
	}
	if linked != "" && !record.names(linked) {
		return false, errPublishKeyNone
	}
	told := record.names(linked)
	if record.Closed {
		// Their account is back, and the look hasn't opened the stream again:
		// its token was replaced as it was closed, and nobody has seen it.
		return told, p.openPublishKey(ctx, cfg, record, user)
	}
	if err := p.owePublishKey(user.Id); err != nil {
		return false, err
	}

	return told, p.replaceAfterPassword(ctx, cfg, record, user)
}

type takenPublishKeys struct {
	OK     bool               `json:"ok"`
	Taken  int                `json:"taken"`
	Failed []publishKeyFailed `json:"failed"`
}

type publishKeyFailed struct {
	UserID   string `json:"userId"`
	Username string `json:"username"`
	Error    string `json:"error"`
}

// readStreamPerson is what the two routes below have in common: a system admin
// who asks with POST about somebody, or about everybody, while an admin token
// is entered. False when it has answered.
func (p *Plugin) readStreamPerson(w http.ResponseWriter, r *http.Request, adminID string) (userID string, all bool, ok bool) {
	w.Header().Set("Cache-Control", "no-store")

	if !p.isSystemAdmin(adminID) {
		writeCodedError(w, http.StatusForbidden, letInForbidden, "forbidden")
		return "", false, false
	}
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed.")
		return "", false, false
	}
	var request struct {
		UserID string `json:"userId"`
		All    bool   `json:"all"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxLetInRequestBytes)).Decode(&request); err != nil {
		writeCodedError(w, http.StatusBadRequest, letInBadRequest, codeBadRequest)
		return "", false, false
	}
	userID = cleanClipUserID(request.UserID)
	if (userID == "") != request.All {
		writeCodedError(w, http.StatusBadRequest, takeKeyWhoText, codeBadRequest)
		return "", false, false
	}
	if !p.getConfiguration().makesPublishKeys() {
		writeCodedError(w, http.StatusServiceUnavailable, "Enter Broadcast Box’s admin token first.", "off")
		return "", false, false
	}

	return userID, request.All, true
}

// handleTakePublishKeys answers POST /api/v1/admin/publish-keys/take-over with
// {"userId":…}, or {"all":true} for every stream that can be taken over with
// nothing ending. Who wasn't is in the answer, with why.
func (p *Plugin) handleTakePublishKeys(w http.ResponseWriter, r *http.Request, adminID string) {
	userID, all, ok := p.readStreamPerson(w, r, adminID)
	if !ok {
		return
	}
	cfg := p.getConfiguration()
	people := []string{userID}
	if all {
		people = nil
		for _, person := range p.listStreams(cfg) {
			if person.CanTake && person.Ends == "" {
				people = append(people, person.UserID)
			}
		}
	}

	// Finished though whoever pressed has gone.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), publishKeyTime)
	defer cancel()
	release, err := p.publishKeys().hold(ctx)
	var listed []bbAdminProfile
	if err == nil {
		defer release()
		listed, err = p.listProfiles(ctx, cfg)
	}
	if err != nil {
		p.streamRefuse(w, userID, err, takeKeyWords(err))
		return
	}

	answer := takenPublishKeys{OK: true, Failed: []publishKeyFailed{}}
	for _, userID := range people {
		failed := publishKeyFailed{UserID: userID}
		user, may, err := p.mayHavePublishKey(userID)
		if err == nil && user == nil {
			err = errPublishKeyGuest
		}
		if err == nil {
			failed.Username = user.Username
			err = p.takePublishKey(ctx, cfg, user, may, listed)
		}
		if err != nil {
			p.API.LogWarn("Could not take over a stream made by hand", "user_id", adminID, "stream_of", userID, "error", err.Error())
			failed.Error = takeKeyWords(err)
			answer.Failed = append(answer.Failed, failed)
			continue
		}
		p.API.LogInfo("A system admin had the plugin take over a stream made by hand", "user_id", adminID, "stream_of", userID)
		answer.Taken++
	}
	writeJSON(w, http.StatusOK, answer)
}

// handleResetPublishKey answers POST /api/v1/admin/publish-keys/reset
// {"userId":…}: another token for somebody whose token is looked after here.
func (p *Plugin) handleResetPublishKey(w http.ResponseWriter, r *http.Request, adminID string) {
	userID, all, ok := p.readStreamPerson(w, r, adminID)
	if !ok {
		return
	}
	if all {
		writeCodedError(w, http.StatusBadRequest, takeKeyWhoText, codeBadRequest)
		return
	}
	cfg := p.getConfiguration()

	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), publishKeyTime)
	defer cancel()
	told := false
	user, may, err := p.mayHavePublishKey(userID)
	if err == nil && !may {
		err = errPublishKeyGuest
	}
	if err == nil {
		var release func()
		if release, err = p.publishKeys().hold(ctx); err == nil {
			defer release()
			told, err = p.resetPublishKey(ctx, cfg, user)
		}
	}
	if err != nil {
		words := takeKeyWords(err)
		switch {
		case errors.Is(err, errPublishKeyNone):
			words = resetKeyNoneText
		case errors.Is(err, errPublishKeyBlocked):
			words = resetKeyBlockedText
		case errors.Is(err, errPublishKeyGone):
			words = resetKeyGoneText
		case p.owesPublishKey(userID):
			words += resetKeyLaterText
		}
		p.streamRefuse(w, userID, err, words)

		return
	}

	p.API.LogInfo("A system admin had somebody's bearer token replaced", "user_id", adminID, "stream_of", userID)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true, "told": told})
}

// owesPublishKey is whether the look is going to replace somebody's token.
func (p *Plugin) owesPublishKey(userID string) bool {
	record, err := p.publishKeyOf(userID)

	return err == nil && record.Key != "" && record.Password == publishKeyOwed
}

// streamRefuse is publishKeyRefuse with words for an admin.
func (p *Plugin) streamRefuse(w http.ResponseWriter, userID string, err error, words string) {
	switch {
	case errors.Is(err, errPublishKeyBlocked):
		writeCodedError(w, http.StatusConflict, words, "blocked")
	case errors.Is(err, errPublishKeyGuest):
		writeCodedError(w, http.StatusConflict, words, "guest")
	case errors.Is(err, errPublishKeyNone):
		writeCodedError(w, http.StatusConflict, words, "not_made")
	case errors.Is(err, errPublishKeyGone):
		writeCodedError(w, http.StatusConflict, words, "gone")
	case errors.Is(err, errPublishKeyBusy):
		writeCodedError(w, http.StatusServiceUnavailable, words, "busy")
	case errors.Is(err, errStore):
		writeCodedError(w, http.StatusServiceUnavailable, words, accessCodeStore)
	default:
		p.API.LogWarn("Broadcast Box did not do what an admin asked of a bearer token", "stream_of", userID, "error", err.Error())
		writeCodedError(w, http.StatusBadGateway, words, codeUnreachable)
	}
}
