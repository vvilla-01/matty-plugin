package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"sync"
	"time"
)

// Profile looks (contract/README.md, "Profile looks"): the colour somebody's
// name is drawn in, a background colour behind it in the member list, an
// accent for their profile, and a picture behind their name in the member
// list, blurred and under a scrim, so that the words on it can always be read.
//
// What each person chose is one KV document, looks, written by compare and
// set. The pictures are files, kept exactly as banners are (banners.go), in a
// directory of their own with their own limits: lookPictures. What a client
// draws is worked out from both on this server (looks_color.go), so every
// client draws the same colours, and a choice that cannot be drawn readably
// is refused with a sentence that says what to change.
//
// Off until an admin turns it on: EnableProfileLooks for the colours, and
// LookPictures, which needs it, for the pictures, since a picture is
// something to moderate and a colour is not. Taking one's own look or picture
// away works whatever the settings say, and so does a system admin's taking
// anybody's away.

const (
	kvLooks = "looks"

	// The document's format.
	looksFormat = 1

	// How long the document as last read is believed. A write on this node
	// forgets it at once; this is for the other nodes of a cluster.
	looksReadTTL = 30 * time.Second

	// Thirty changes in ten minutes a person, as for a banner's crop: room
	// to try colours, and not a way to keep every client reading the list.
	lookChanges      = 30
	lookChangeWindow = 10 * time.Minute

	// The most a change's body may be: three colours and their names, with
	// room for spaces.
	maxLookBody = 1 << 10

	// The pictures behind names.
	lookPicturesDir = "looks"

	// A still is cut by the client to the row's shape and sent small, since
	// it is drawn blurred; a GIF is sent whole, smaller than a banner's,
	// since a member list may hold many of them.
	maxLookStillBytes = 256 << 10
	maxLookGIFBytes   = 1 << 20
	maxLookStillW     = 600
	maxLookStillH     = 100
	minLookStillW     = 80
	minLookStillH     = 16
	minLookGIFSide    = 16
	maxLookGIFSide    = 640
	maxLookGIFFrames  = 150
	maxLookGIFPixels  = maxLookGIFFrames * maxLookGIFSide * maxLookGIFSide

	// Six uploads and thirty changes of the part that shows in ten minutes,
	// as for banners.
	lookPictureUploads = 6
	lookPictureCrops   = 30

	codeBadLook = "bad_look"

	looksOffText          = "Profile looks are off on this server."
	lookPicturesOffText   = "Pictures behind names are off on this server."
	lookBadBodyText       = "Colours are written as #rrggbb."
	lookNotYoursText      = "Guest accounts and bots cannot choose colours."
	lookTooManyText       = "Too many changes in a short time. Wait a few minutes, then try again."
	lookStoreText         = "Your colours could not be saved just now. Try again in a moment."
	lookTakeText          = "Your colours could not be taken away just now. Try again in a moment."
	lookListText          = "The colours could not be read just now. Try again in a moment."
	lookWhoseText         = "Say whose look to take away."
	lookAdminText         = "Only a system admin can take somebody's look away."
	lookBackgroundText    = "No text can be read on that background. Choose a darker or a lighter background."
	lookBackgroundPicText = "No text can be read on that background over a picture. Choose a darker or a lighter background."
	lookNameText          = "That name colour cannot be read on that background. Choose a darker or a lighter background."

	lookPictureBadImageText = "A picture behind your name must be a JPEG cut to the row, at most 600 by 100 pixels, or a GIF of at most 640 by 640 pixels and 150 frames."
	lookPictureTooLargeText = "That picture is too large. A JPEG can be up to 256 KB, and a GIF up to 1 MB."
	lookPictureNotYoursText = "Guest accounts and bots cannot have a picture behind their name."
	lookPictureTooManyText  = "Too many pictures in a short time. Wait a few minutes, then try again."
	lookPictureStoreText    = "Your picture could not be saved just now. Try again in a moment."
	lookPictureTakeText     = "That picture could not be taken away just now. Try again in a moment."
	lookPictureListText     = "The pictures could not be read just now. Try again in a moment."
	lookPictureNotFoundText = "There is no such picture."
	lookPictureBadCropText  = "That part of the picture cannot go behind a name. Choose a part inside the picture, about six times as wide as it is high."
	lookPictureTooTallText  = "This GIF is too tall to go behind a name. Choose a wider one."
	lookPictureCropManyText = "Too many changes in a short time. Wait a few minutes, then try again."
	lookPictureNoneText     = "You have no picture to adjust."
	lookPictureStaleText    = "Your picture has changed since you chose that part. Adjust the new one instead."
)

// lookPictureKind is the picture behind a name: a JPEG cut to the row, from
// five to seven and a half times as wide as it is high, or a GIF with the part
// of it to show.
var lookPictureKind = &pictureKind{
	dir: lookPicturesDir,
	limits: map[string]pictureLimit{
		bannerTypeJPEG: {bytes: maxLookStillBytes, minW: minLookStillW, minH: minLookStillH, maxW: maxLookStillW, maxH: maxLookStillH},
		bannerTypeGIF:  {bytes: maxLookGIFBytes, minW: minLookGIFSide, minH: minLookGIFSide, maxW: maxLookGIFSide, maxH: maxLookGIFSide},
	},
	gifFrames:   maxLookGIFFrames,
	gifPixels:   maxLookGIFPixels,
	low:         [2]int64{5, 1},
	high:        [2]int64{15, 2},
	stillShaped: true,
	uploads:     lookPictureUploads,
	crops:       lookPictureCrops,
	what:        "row picture",
	whats:       "Row pictures",
	texts: pictureTexts{
		badImage: lookPictureBadImageText,
		tooLarge: lookPictureTooLargeText,
		notYours: lookPictureNotYoursText,
		tooMany:  lookPictureTooManyText,
		store:    lookPictureStoreText,
		take:     lookPictureTakeText,
		list:     lookPictureListText,
		notFound: lookPictureNotFoundText,
		whose:    lookWhoseText,
		admin:    lookAdminText,
		badCrop:  lookPictureBadCropText,
		tooTall:  lookPictureTooTallText,
		cropMany: lookPictureCropManyText,
		none:     lookPictureNoneText,
		stale:    lookPictureStaleText,
	},
}

// lookTypes is a kept picture's type as GET /looks writes it.
var lookTypes = map[string]string{
	bannerTypeJPEG: "jpeg",
	bannerTypeGIF:  "gif",
}

// lookSentences are the refusals of a choice that cannot be drawn readably.
var lookSentences = map[error]string{
	errLookBackground:        lookBackgroundText,
	errLookBackgroundPicture: lookBackgroundPicText,
	errLookName:              lookNameText,
}

func (p *Plugin) lookPictures() *pictureStore {
	p.lookPicturesOnce.Do(func() {
		p.lookPicturesState = newPictureStore(lookPictureKind)
	})

	return p.lookPicturesState
}

// looksDoc is the KV document: what each person chose, by user id.
type looksDoc struct {
	Version int                   `json:"version"`
	People  map[string]lookChoice `json:"people"`
}

// lookPicture is somebody's picture as GET /looks says it.
type lookPicture struct {
	V    string      `json:"v"`
	Type string      `json:"type"`
	Crop *bannerCrop `json:"crop,omitempty"`
}

// lookEntry is somebody's look as a client draws it.
type lookEntry struct {
	lookColors

	Picture *lookPicture `json:"picture,omitempty"`
}

// looksView is GET /api/v1/looks.
type looksView struct {
	// The same word the snapshot carries in looks.version.
	Version string `json:"version"`

	// Everybody with a look, by user id. Always there, {} when nobody has
	// one.
	People map[string]lookEntry `json:"people"`
}

// looksRef is what the snapshot says of the looks while they are on: when to
// read them again, and whether pictures behind names are on as well.
type looksRef struct {
	Version  string `json:"version"`
	Pictures bool   `json:"pictures,omitempty"`
}

// looksStore is this node's memory of the looks.
type looksStore struct {
	lock sync.Mutex

	// The document as last read, and when; gen moves with every forget, so
	// a read which began before a write on this node is not kept after it.
	doc  *looksDoc
	read time.Time
	gen  uint64

	// The view as last built, and what it was built from.
	view    *looksView
	viewKey string

	// Colours already worked out, by what they were worked out from.
	derived map[lookMemo]lookDerived

	limiter *rateLimiter
	now     func() time.Time
}

type lookMemo struct {
	choice  lookChoice
	picture bool
}

type lookDerived struct {
	colors lookColors
	err    error
}

// The most worked-out colours kept before they are forgotten all at once.
const maxLookMemo = 4096

func (p *Plugin) looks() *looksStore {
	p.looksOnce.Do(func() {
		p.looksState = &looksStore{
			derived: map[lookMemo]lookDerived{},
			limiter: newRateLimiter(lookChanges, lookChangeWindow),
			now:     time.Now,
		}
	})

	return p.looksState
}

// forget drops the document as last read, after a write on this node.
func (s *looksStore) forget() {
	s.lock.Lock()
	defer s.lock.Unlock()

	s.doc, s.read = nil, time.Time{}
	s.gen++
}

// derive is deriveLook, remembered.
func (s *looksStore) derive(choice lookChoice, picture bool) (lookColors, error) {
	key := lookMemo{choice: choice, picture: picture}

	s.lock.Lock()
	found, known := s.derived[key]
	s.lock.Unlock()
	if known {
		return found.colors, found.err
	}

	colors, err := deriveLook(choice, picture)

	s.lock.Lock()
	if len(s.derived) >= maxLookMemo {
		s.derived = map[lookMemo]lookDerived{}
	}
	s.derived[key] = lookDerived{colors: colors, err: err}
	s.lock.Unlock()

	return colors, err
}

// decodeLooks is the document from its bytes, or a fresh one for none.
func decodeLooks(raw []byte) (*looksDoc, error) {
	doc := &looksDoc{Version: looksFormat, People: map[string]lookChoice{}}
	if len(raw) == 0 {
		return doc, nil
	}

	if err := json.Unmarshal(raw, doc); err != nil || doc.Version > looksFormat {
		return nil, errors.New("the looks document could not be read")
	}
	if doc.People == nil {
		doc.People = map[string]lookChoice{}
	}

	return doc, nil
}

// looksDocument is the document: as last read, while that is recent, or read
// again. One that cannot be read is set aside, a copy kept, and nobody has a
// look until somebody chooses one again.
func (p *Plugin) looksDocument() (*looksDoc, error) {
	store := p.looks()

	store.lock.Lock()
	doc, read, gen := store.doc, store.read, store.gen
	store.lock.Unlock()

	now := store.now()
	if doc != nil && !now.Before(read) && now.Sub(read) < looksReadTTL {
		return doc, nil
	}

	raw, appErr := p.API.KVGet(kvLooks)
	if appErr != nil {
		p.API.LogWarn("Could not read the looks", "error", appErr.Error())

		return nil, errStore
	}

	fresh, err := decodeLooks(raw)
	if err != nil {
		p.setAside(kvLooks, raw, "The looks could not be read and have been set aside")
		fresh, _ = decodeLooks(nil)
	}

	store.lock.Lock()
	if store.gen == gen {
		store.doc, store.read = fresh, now
	}
	store.lock.Unlock()

	return fresh, nil
}

// looksNow is GET /looks as it stands, built again only when what it is built
// from has changed.
func (p *Plugin) looksNow() (*looksView, error) {
	cfg := p.getConfiguration()

	doc, err := p.looksDocument()
	if err != nil {
		return nil, err
	}

	pictures := emptyBanners()
	if cfg.LookPictures {
		if list, listErr := p.lookPictures().current(); listErr == nil {
			pictures = list
		} else {
			p.API.LogWarn("Could not read the pictures behind names", "error", listErr.Error())
		}
	}

	raw, err := json.Marshal(doc.People)
	if err != nil {
		return nil, err
	}
	key := shortSum(raw) + " " + pictures.Version

	store := p.looks()
	store.lock.Lock()
	if store.view != nil && store.viewKey == key {
		view := store.view
		store.lock.Unlock()

		return view, nil
	}
	store.lock.Unlock()

	view := p.buildLooks(doc, pictures)

	store.lock.Lock()
	store.view, store.viewKey = view, key
	store.lock.Unlock()

	return view, nil
}

// buildLooks is the view of a document and the pictures beside it.
func (p *Plugin) buildLooks(doc *looksDoc, pictures *bannersView) *looksView {
	ids := make([]string, 0, len(doc.People)+len(pictures.People))
	for userID := range doc.People {
		ids = append(ids, userID)
	}
	for userID := range pictures.People {
		if _, chosen := doc.People[userID]; !chosen {
			ids = append(ids, userID)
		}
	}
	sort.Strings(ids)

	people := make(map[string]lookEntry, len(ids))
	for _, userID := range ids {
		if entry, ok := p.lookOf(doc.People[userID], pictures, userID); ok {
			people[userID] = entry
		}
	}

	return &looksView{Version: looksVersion(people), People: people}
}

// lookOf is somebody's look as drawn, and whether they have one. A picture
// that the colours cannot be read over, which a write on another node at the
// same moment could leave, is not drawn: the colours are, without it.
func (p *Plugin) lookOf(choice lookChoice, pictures *bannersView, userID string) (lookEntry, bool) {
	var picture *lookPicture
	if kept, has := pictures.People[userID]; has {
		if word, known := lookTypes[kept.Type]; known {
			picture = &lookPicture{V: kept.V, Type: word, Crop: kept.Crop}
		}
	}

	colors, err := p.looks().derive(choice, picture != nil)
	if err != nil && picture != nil {
		picture = nil
		colors, err = p.looks().derive(choice, false)
	}
	if err != nil || (choice.empty() && picture == nil) {
		return lookEntry{}, false
	}

	return lookEntry{lookColors: colors, Picture: picture}, true
}

// looksVersion is a fingerprint of the looks, which moves whenever anybody's
// does.
func looksVersion(people map[string]lookEntry) string {
	raw, err := json.Marshal(people)
	if err != nil {
		return ""
	}

	return shortSum(raw)
}

// looksWord is what the snapshot says of the looks: nothing while they are
// off, and pictures only while those are on too. Never an error: a document
// that cannot be read is said as the last view there was, or as nobody's.
func (p *Plugin) looksWord() *looksRef {
	cfg := p.getConfiguration()
	if !cfg.EnableProfileLooks {
		return nil
	}

	view, err := p.looksNow()
	if err != nil {
		store := p.looks()
		store.lock.Lock()
		view = store.view
		store.lock.Unlock()
	}
	if view == nil {
		view = &looksView{Version: looksVersion(map[string]lookEntry{})}
	}

	return &looksRef{Version: view.Version, Pictures: cfg.LookPictures}
}

// hasLookPicture is whether somebody's picture would be drawn behind their
// name now.
func (p *Plugin) hasLookPicture(userID string) bool {
	if !p.getConfiguration().LookPictures {
		return false
	}

	list, err := p.lookPictures().current()
	if err != nil {
		return false
	}
	_, has := list.People[userID]

	return has
}

// handleLooks answers GET /api/v1/looks: everybody's look, by user id.
// Conditional, like the banners.
func (p *Plugin) handleLooks(w http.ResponseWriter, r *http.Request) {
	if !p.getConfiguration().EnableProfileLooks {
		w.Header().Set("Cache-Control", "no-store")
		writeCodedError(w, http.StatusConflict, looksOffText, codeConflict)

		return
	}

	view, err := p.looksNow()
	if err != nil {
		w.Header().Set("Cache-Control", "no-store")
		writeCodedError(w, http.StatusServiceUnavailable, lookListText, accessCodeStore)

		return
	}

	w.Header().Set("Cache-Control", "private, no-cache")

	if unchangedSince(w, r, view.Version) {
		return
	}

	writeJSON(w, http.StatusOK, view)
}

// handleMyLook is PUT and DELETE /api/v1/me/look: choosing your colours, and
// taking them away.
func (p *Plugin) handleMyLook(w http.ResponseWriter, r *http.Request, userID string) {
	w.Header().Set("Cache-Control", "no-store")

	switch r.Method {
	case http.MethodPut:
		p.setMyLook(w, r, userID)
	case http.MethodDelete:
		if err := p.clearLook(userID); err != nil {
			writeCodedError(w, http.StatusServiceUnavailable, lookTakeText, accessCodeStore)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	default:
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed.")
	}
}

// lookChange is a body of PUT /me/look: for each colour, whether the body
// names it, and the colour, "" to clear it.
type lookChange struct {
	name, background, accent    string
	hasName, hasBack, hasAccent bool
}

// lookChangeOf reads a body: an object with at most name, background and
// accent, each "#rrggbb" or null, each once, and nothing after it.
func lookChangeOf(raw []byte) (lookChange, bool) {
	var fields map[string]json.RawMessage
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if err := decoder.Decode(&fields); err != nil || fields == nil {
		return lookChange{}, false
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return lookChange{}, false
	}
	if duplicateKeys(raw) {
		return lookChange{}, false
	}

	var change lookChange
	for key, value := range fields {
		var color string
		if string(bytes.TrimSpace(value)) != "null" {
			var text string
			if err := json.Unmarshal(value, &text); err != nil {
				return lookChange{}, false
			}
			_, normal, ok := parseLookColor(text)
			if !ok {
				return lookChange{}, false
			}
			color = normal
		}

		switch key {
		case "name":
			change.name, change.hasName = color, true
		case "background":
			change.background, change.hasBack = color, true
		case "accent":
			change.accent, change.hasAccent = color, true
		default:
			return lookChange{}, false
		}
	}

	return change, true
}

// duplicateKeys is whether an object names a key twice at its top level.
func duplicateKeys(raw []byte) bool {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return true
	}

	seen := map[string]bool{}
	for decoder.More() {
		token, err := decoder.Token()
		key, isKey := token.(string)
		if err != nil || !isKey || seen[key] {
			return true
		}
		seen[key] = true

		var skip json.RawMessage
		if err := decoder.Decode(&skip); err != nil {
			return true
		}
	}

	return false
}

// applied is a choice with the change made to it.
func (change lookChange) applied(choice lookChoice) lookChoice {
	if change.hasName {
		choice.Name = change.name
	}
	if change.hasBack {
		choice.Background = change.background
	}
	if change.hasAccent {
		choice.Accent = change.accent
	}

	return choice
}

// mayHaveLook is whether the caller may choose colours, and when not, says
// why: a regular member's, as for a banner.
func (p *Plugin) mayHaveLook(w http.ResponseWriter, userID string) bool {
	user, appErr := p.API.GetUser(userID)
	if appErr != nil || user == nil {
		if appErr != nil {
			p.API.LogWarn("Could not look somebody up to set their look", "error", appErr.Error())
		}
		writeCodedError(w, http.StatusServiceUnavailable, lookStoreText, accessCodeStore)

		return false
	}
	if user.IsBot || user.IsGuest() || !validBannerUser(user.Id) {
		writeCodedError(w, http.StatusForbidden, lookNotYoursText, codeForbidden)
		return false
	}

	return true
}

// refuseLook says why a choice cannot be drawn readably.
func refuseLook(w http.ResponseWriter, err error) {
	sentence, known := lookSentences[err]
	if !known {
		sentence = lookNameText
	}

	writeCodedError(w, http.StatusBadRequest, sentence, codeBadLook)
}

// setMyLook is PUT /me/look: the colours named in the body set or cleared,
// the rest kept, checked against the picture the caller has now, and the look
// as it will be drawn sent back.
func (p *Plugin) setMyLook(w http.ResponseWriter, r *http.Request, userID string) {
	if !p.getConfiguration().EnableProfileLooks {
		writeCodedError(w, http.StatusConflict, looksOffText, codeConflict)
		return
	}

	if !p.mayHaveLook(w, userID) {
		return
	}

	store := p.looks()
	now := store.now()
	if !store.limiter.allowAt(userID, now) {
		writeTooMany(w, lookTooManyText, store.limiter, userID, now)
		return
	}

	if r.ContentLength > maxLookBody {
		writeCodedError(w, http.StatusBadRequest, lookBadBodyText, codeBadRequest)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxLookBody+1))
	if err != nil || len(body) > maxLookBody {
		writeCodedError(w, http.StatusBadRequest, lookBadBodyText, codeBadRequest)
		return
	}

	change, ok := lookChangeOf(body)
	if !ok {
		writeCodedError(w, http.StatusBadRequest, lookBadBodyText, codeBadRequest)
		return
	}

	picture := p.hasLookPicture(userID)

	var saved lookChoice
	var refused error
	err = p.casUpdate(kvLooks, func(raw []byte) ([]byte, error) {
		doc, decodeErr := decodeLooks(raw)
		if decodeErr != nil {
			return nil, errStore
		}

		before := doc.People[userID]
		saved = change.applied(before)
		if _, refused = store.derive(saved, picture); refused != nil {
			return nil, nil
		}
		if saved == before {
			return nil, nil
		}

		if saved.empty() {
			delete(doc.People, userID)
		} else {
			doc.People[userID] = saved
		}

		return json.Marshal(doc)
	})
	switch {
	case refused != nil:
		refuseLook(w, refused)
		return
	case err != nil:
		p.API.LogWarn("Could not save a look", "user_id", userID, "error", err.Error())
		writeCodedError(w, http.StatusServiceUnavailable, lookStoreText, accessCodeStore)

		return
	}

	store.forget()
	p.publishRosterSoon()

	entry := lookEntry{}
	if view, viewErr := p.looksNow(); viewErr == nil {
		entry = view.People[userID]
	} else if colors, deriveErr := store.derive(saved, picture); deriveErr == nil {
		entry.lookColors = colors
	}

	writeJSON(w, http.StatusOK, entry)
}

// clearLook takes somebody's colours away; nothing is written when they had
// none.
func (p *Plugin) clearLook(userID string) error {
	removed := false
	err := p.casUpdate(kvLooks, func(raw []byte) ([]byte, error) {
		doc, decodeErr := decodeLooks(raw)
		if decodeErr != nil {
			return nil, errStore
		}

		_, removed = doc.People[userID]
		if !removed {
			return nil, nil
		}
		delete(doc.People, userID)

		return json.Marshal(doc)
	})
	if err != nil {
		p.API.LogWarn("Could not take a look away", "user_id", userID, "error", err.Error())
		return err
	}

	if removed {
		p.looks().forget()
		p.publishRosterSoon()
	}

	return nil
}

// picturesOn says, when pictures behind names are off, that they are, and is
// whether they are on.
func (p *Plugin) picturesOn(w http.ResponseWriter) bool {
	cfg := p.getConfiguration()
	if !cfg.EnableProfileLooks || !cfg.LookPictures {
		writeCodedError(w, http.StatusConflict, lookPicturesOffText, codeConflict)
		return false
	}

	return true
}

// handleMyLookPicture is POST and DELETE /api/v1/me/look/picture: setting the
// picture behind your name, and taking it away. A picture is set only when
// the colours chosen can be read over any picture.
func (p *Plugin) handleMyLookPicture(w http.ResponseWriter, r *http.Request, userID string) {
	w.Header().Set("Cache-Control", "no-store")

	switch r.Method {
	case http.MethodPost:
		if !p.picturesOn(w) {
			return
		}

		doc, err := p.looksDocument()
		if err != nil {
			writeCodedError(w, http.StatusServiceUnavailable, lookPictureStoreText, accessCodeStore)
			return
		}
		if _, refused := p.looks().derive(doc.People[userID], true); refused != nil {
			refuseLook(w, refused)
			return
		}

		p.setMyPicture(p.lookPictures(), w, r, userID)
	case http.MethodDelete:
		if _, err := p.takePicture(p.lookPictures(), userID, ""); err != nil {
			writeCodedError(w, http.StatusServiceUnavailable, lookPictureTakeText, accessCodeStore)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	default:
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed.")
	}
}

// handleMyLookPictureCrop is PUT /api/v1/me/look/picture/crop: the part of
// the picture behind your name that shows, as a banner's.
func (p *Plugin) handleMyLookPictureCrop(w http.ResponseWriter, r *http.Request, userID string) {
	w.Header().Set("Cache-Control", "no-store")

	if r.Method != http.MethodPut {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed.")
		return
	}
	if !p.picturesOn(w) {
		return
	}

	p.setMyPictureCrop(p.lookPictures(), w, r, userID)
}

// handleLookPicture answers GET /api/v1/look/picture?user=…&v=…: the picture
// behind somebody's name, as it was sent, as a banner is.
func (p *Plugin) handleLookPicture(w http.ResponseWriter, r *http.Request) {
	if !p.picturesOn(w) {
		return
	}

	p.servePicture(p.lookPictures(), w, r)
}

// handleAdminLook is DELETE /api/v1/admin/look?user=…: a system admin taking
// anybody's colours and picture away, whatever the settings say.
func (p *Plugin) handleAdminLook(w http.ResponseWriter, r *http.Request, adminID string) {
	w.Header().Set("Cache-Control", "no-store")

	if !p.isSystemAdmin(adminID) {
		writeCodedError(w, http.StatusForbidden, lookAdminText, codeForbidden)
		return
	}

	if r.Method != http.MethodDelete {
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed.")
		return
	}

	userID := r.URL.Query().Get("user")
	if !validBannerUser(userID) {
		writeCodedError(w, http.StatusBadRequest, lookWhoseText, codeBadRequest)
		return
	}

	if err := p.clearLook(userID); err != nil {
		writeCodedError(w, http.StatusServiceUnavailable, lookTakeText, accessCodeStore)
		return
	}
	if _, err := p.takePicture(p.lookPictures(), userID, adminID); err != nil {
		writeCodedError(w, http.StatusServiceUnavailable, lookPictureTakeText, accessCodeStore)
		return
	}

	p.API.LogInfo("A system admin took a look away", "user_id", adminID, "look_user_id", userID)

	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
