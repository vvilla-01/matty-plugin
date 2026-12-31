package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Work hours (contract/README.md, "Work hours and free times"): what somebody
// says of when they are free, so that Plans can say when everybody is
// (free_times.go). It is kept as the other side of it, the hours they are not
// free: the first apps with this asked for those, and still read them.
//
// What somebody enters is theirs. GET /me/hours answers its own caller and
// nobody else: no other route, a system admin's included, gives anybody's
// hours or the dates of their holidays, and nothing here writes them to the
// log. What others learn is what free_times.go answers of a time: whether
// somebody is free, whether that is because they are away on holiday, and
// what their clock reads; and, from an achievement, that they entered something
// at all (freeTimesAchievement).
//
// All of it is one KV document, work_hours, written by compare and set. Hours
// are kept as they are said, a time of day on days of the week in a time zone,
// and never as instants: "nine to five in Chicago" stays that across summer
// time.

const (
	kvHours = "work_hours"

	// The document's format.
	hoursFormat = 1

	// How long the document as last read is believed for the snapshot's word,
	// which is worked out all the time. A write on this node forgets it at
	// once; this is for the other nodes of a cluster. Somebody who asks for
	// hours, or for the free times, is answered from the store itself: the
	// word tells them to ask, and they may be asking another node than the
	// one that knew.
	hoursReadTTL = 30 * time.Second

	// Thirty changes in ten minutes a person, as for a look.
	hoursChanges      = 30
	hoursChangeWindow = 10 * time.Minute

	// Fourteen rows are two for every day of the week, and twenty ranges of
	// days off are more holidays than a year has. Both bound the document.
	maxShifts   = 14
	maxDaysOff  = 20
	maxOffRange = 366
	maxOffAhead = 2 * 366

	// The most people the document holds.
	maxHoursPeople = 100

	// The longest name a time zone is taken with; the longest there is has 32.
	maxZoneName = 64

	hoursUnreadableText = "Your free times did not get through. Try again."
	hoursZoneText       = "Choose a time zone, such as Europe/London."
	hoursDaysText       = "Choose at least one day of the week for each of your times."
	hoursTimeText       = "Write each time as 09:00."
	hoursManyText       = "That is more times than there is room for. Fourteen is the most."
	hoursOffText        = "The last day of a holiday can’t be before the first."
	hoursOffDateText    = "Choose the first and the last day of each holiday."
	hoursOffLongText    = "A holiday can be up to a year long, and up to two years ahead."
	hoursOffManyText    = "That is more holidays than there is room for. Twenty is the most."
	hoursTooManyText    = "Too many changes in a short time. Wait a few minutes, then try again."
	hoursStoreText      = "Your free times could not be saved just now. Try again in a moment."
	hoursReadText       = "Your free times could not be read just now. Try again in a moment."
	hoursTakeText       = "Your free times could not be removed just now. Try again in a moment."
	hoursFullText       = "This server already keeps the free times of 100 people, which is as many as it can."
)

var errHoursFull = errors.New("no room for another person's hours")

// workShift is a time of day somebody works on days of the week.
type workShift struct {
	// 0 for Sunday to 6 for Saturday: the days it starts on, in order.
	Days []int `json:"days"`

	// HH:MM on a 24 hour clock. To at or before From is a time on the day
	// after, so 22:00 to 06:00 is a night shift, and the same time twice is
	// 24 hours.
	From string `json:"from"`
	To   string `json:"to"`
}

// daysOff is a holiday, or any other stretch of days somebody does not work,
// both included, YYYY-MM-DD: no shift starts on one.
type daysOff struct {
	First string `json:"first"`
	Last  string `json:"last"`

	// Away is whether they are not free on those days at all. Without it they
	// are off work, and free all day.
	Away bool `json:"away"`

	// Zone is the time zone they are in on those days, an IANA name, when it
	// is not the one of their hours. The days are then that zone's days. Only
	// for one they are free on: nobody waits for somebody who is away, and
	// where they are would show in when it begins.
	Zone string `json:"zone,omitempty"`
}

// workHours is what one person entered.
type workHours struct {
	// An IANA name.
	Zone string `json:"zone"`

	// None is "no fixed hours", which counts as free all day. Not having
	// entered anything is not being in the document.
	Shifts []workShift `json:"shifts"`
	Off    []daysOff   `json:"off,omitempty"`

	// When it was saved.
	At int64 `json:"at"`
}

// hoursDoc is the KV document: what each person entered, by user id.
type hoursDoc struct {
	Version int `json:"v"`

	// Rev is a new random word with every write, which the snapshot carries
	// to everybody so that a client knows when to ask for the free times
	// again. Never made from what the document holds: a word made from
	// somebody's hours could be tried against guesses at them.
	Rev string `json:"rev"`

	People map[string]workHours `json:"people"`

	// The hours read and ready to count with, by user id. Worked out once,
	// as the document is read.
	plans map[string]*hoursPlan
}

// myHours is GET /api/v1/me/hours: the caller's own, as they entered them.
type myHours struct {
	// Set is whether they have entered any. Zone and SavedAt are only there
	// when they have; the two lists always are.
	Set     bool        `json:"set"`
	Zone    string      `json:"zone,omitempty"`
	Shifts  []workShift `json:"shifts"`
	Off     []daysOff   `json:"off"`
	SavedAt int64       `json:"savedAt,omitempty"`
}

// hoursRequest is the body of PUT /api/v1/me/hours: all of it, every time.
type hoursRequest struct {
	Zone   string      `json:"zone"`
	Shifts []workShift `json:"shifts"`
	Off    []daysOff   `json:"off"`
}

// hoursStore is this node's memory of the work hours and of who counts.
type hoursStore struct {
	lock sync.Mutex

	// The document as last read, and when; gen moves with every forget, so
	// a read which began before a write on this node is not kept after it.
	doc  *hoursDoc
	read time.Time
	gen  uint64

	// Who of the people in the document counts, and their names (roster in
	// free_times.go), for the document it was worked out from.
	crew     []freePerson
	crewRev  string
	crewRead time.Time

	limiter *rateLimiter
	reads   *rateLimiter
	now     func() time.Time
}

func (p *Plugin) hours() *hoursStore {
	p.hoursOnce.Do(func() {
		p.hoursState = &hoursStore{
			limiter: newRateLimiter(hoursChanges, hoursChangeWindow),
			reads:   newRateLimiter(freeTimesReads, freeTimesWindow),
			now:     time.Now,
		}
	})

	return p.hoursState
}

// forget drops what was read, after a write on this node.
func (s *hoursStore) forget() {
	s.lock.Lock()
	defer s.lock.Unlock()

	s.doc, s.read = nil, time.Time{}
	s.crew, s.crewRev, s.crewRead = nil, "", time.Time{}
	s.gen++
}

// decodeHours is the document from its bytes, or a fresh one for none.
func decodeHours(raw []byte) (*hoursDoc, error) {
	doc := &hoursDoc{Version: hoursFormat, People: map[string]workHours{}}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, doc); err != nil || doc.Version > hoursFormat {
			return nil, errors.New("the work hours could not be read")
		}
		if doc.People == nil {
			doc.People = map[string]workHours{}
		}
	}

	return doc, nil
}

// hoursDocument is the document: as last read, while that is less than oldest
// ago, or read again. One that cannot be read is set aside, a copy kept, and
// nobody has entered anything until somebody does again.
func (p *Plugin) hoursDocument(oldest time.Duration) (*hoursDoc, error) {
	store := p.hours()

	store.lock.Lock()
	doc, read, gen := store.doc, store.read, store.gen
	store.lock.Unlock()

	now := store.now()
	if doc != nil && !now.Before(read) && now.Sub(read) < oldest {
		return doc, nil
	}

	raw, appErr := p.API.KVGet(kvHours)
	if appErr != nil {
		p.API.LogWarn("Could not read the work hours", "error", appErr.Error())

		return nil, errStore
	}

	fresh, err := decodeHours(raw)
	if err != nil {
		p.setAside(kvHours, raw, "The work hours could not be read and have been set aside")
		fresh, _ = decodeHours(nil)
	}

	// Worked out here, before anybody else can see the document, which is
	// only ever read from then on.
	fresh.plans = make(map[string]*hoursPlan, len(fresh.People))
	for userID, entered := range fresh.People {
		if plan, planErr := entered.plan(); planErr == nil {
			fresh.plans[userID] = plan
		}
	}

	store.lock.Lock()
	if store.gen == gen {
		store.doc, store.read = fresh, now
	}
	store.lock.Unlock()

	return fresh, nil
}

// plannedPeople is who has entered anything, for their achievement, and nothing
// of what they entered. before stands while the document cannot be read. The
// answer is replaced whole and never changed, so a reader may keep it.
func (p *Plugin) plannedPeople(before map[string]bool) map[string]bool {
	doc, err := p.hoursDocument(hoursReadTTL)
	if err != nil {
		return before
	}

	people := make(map[string]bool, len(doc.People))
	for userID := range doc.People {
		people[userID] = true
	}

	return people
}

// changeHours writes the document with one person's entry changed. change
// answers whether there is anything to write.
func (p *Plugin) changeHours(change func(doc *hoursDoc) (bool, error)) error {
	written := false
	err := p.casUpdate(kvHours, func(raw []byte) ([]byte, error) {
		written = false

		doc, err := decodeHours(raw)
		if err != nil {
			// The next read sets it aside, and then there is room again.
			return nil, errStore
		}

		changed, err := change(doc)
		if err != nil || !changed {
			return nil, err
		}

		doc.Version = hoursFormat
		if doc.Rev = newID(); doc.Rev == "" {
			return nil, errStore
		}
		written = true

		return json.Marshal(doc)
	})
	if err != nil {
		return err
	}

	if written {
		p.hours().forget()
		p.refreshSoon()
	}

	return nil
}

// handleMyHours is /api/v1/me/hours: reading, saving and removing the
// caller's own work hours, and nobody else's.
func (p *Plugin) handleMyHours(w http.ResponseWriter, r *http.Request, userID string) {
	w.Header().Set("Cache-Control", "no-store")

	switch r.Method {
	case http.MethodGet:
		doc, err := p.hoursDocument(0)
		if err != nil {
			writeCodedError(w, http.StatusServiceUnavailable, hoursReadText, accessCodeStore)
			return
		}

		entered, set := doc.People[userID]
		writeJSON(w, http.StatusOK, entered.mine(set))
	case http.MethodPut:
		p.saveMyHours(w, r, userID)
	case http.MethodDelete:
		if err := p.clearHours(userID); err != nil {
			writeCodedError(w, http.StatusServiceUnavailable, hoursTakeText, accessCodeStore)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	default:
		writeError(w, http.StatusMethodNotAllowed, "Method not allowed.")
	}
}

// mine is somebody's hours as they are answered to them.
func (h workHours) mine(set bool) myHours {
	answer := myHours{Set: set, Shifts: []workShift{}, Off: []daysOff{}}
	if !set {
		return answer
	}

	answer.Zone, answer.SavedAt = h.Zone, h.At
	answer.Shifts = append(answer.Shifts, h.Shifts...)
	answer.Off = append(answer.Off, h.Off...)

	return answer
}

// saveMyHours is PUT /me/hours: what the editor holds, in place of all there
// was.
func (p *Plugin) saveMyHours(w http.ResponseWriter, r *http.Request, userID string) {
	store := p.hours()
	now := store.now()
	if !store.limiter.allowAt(userID, now) {
		writeTooMany(w, hoursTooManyText, store.limiter, userID, now)
		return
	}

	var request hoursRequest
	if !decodeBody(r, &request) {
		writeCodedError(w, http.StatusBadRequest, hoursUnreadableText, codeBadRequest)
		return
	}

	entered, err := request.checked(now)
	if err != nil {
		writeCodedError(w, http.StatusBadRequest, err.Error(), codeBadRequest)
		return
	}

	err = p.changeHours(func(doc *hoursDoc) (bool, error) {
		before, known := doc.People[userID]
		if known && before.same(entered) {
			entered.At = before.At

			return false, nil
		}
		if !known && len(doc.People) >= maxHoursPeople {
			p.dropGoneHours(doc)
			if len(doc.People) >= maxHoursPeople {
				return false, errHoursFull
			}
		}
		doc.People[userID] = entered

		return true, nil
	})
	switch {
	case errors.Is(err, errHoursFull):
		writeCodedError(w, http.StatusConflict, hoursFullText, planCodeFull)
		return
	case err != nil:
		p.API.LogWarn("Could not save somebody's work hours", "user_id", userID, "error", err.Error())
		writeCodedError(w, http.StatusServiceUnavailable, hoursStoreText, accessCodeStore)

		return
	}

	writeJSON(w, http.StatusOK, entered.mine(true))
}

// clearHours removes what somebody entered; nothing is written when there was
// nothing.
func (p *Plugin) clearHours(userID string) error {
	err := p.changeHours(func(doc *hoursDoc) (bool, error) {
		if _, known := doc.People[userID]; !known {
			return false, nil
		}
		delete(doc.People, userID)

		return true, nil
	})
	if err != nil {
		p.API.LogWarn("Could not remove somebody's work hours", "user_id", userID, "error", err.Error())
	}

	return err
}

// hoursAfterUnlink removes the hours of somebody whose stream was just
// unlinked, unless they still count without it: a member while Let everybody
// in is on. Not a reason to refuse the unlink if it cannot: somebody who does
// not count is left out of the free times whatever is kept. Nothing is
// removed on an answer that did not come.
func (p *Plugin) hoursAfterUnlink(userID string) {
	if counts, err := p.countsForSure(userID); err != nil || counts {
		return
	}

	_ = p.clearHours(userID)
}

// dropGoneHours makes room by dropping the people whose account is gone for
// good. An account that is only deactivated may come back, and an answer that
// did not come says nothing.
func (p *Plugin) dropGoneHours(doc *hoursDoc) {
	for userID := range doc.People {
		if _, appErr := p.API.GetUser(userID); appErr != nil && appErr.StatusCode == http.StatusNotFound {
			delete(doc.People, userID)
		}
	}
}

// same is whether two people's hours, or one's before and after, say the same
// whenever they were saved.
func (h workHours) same(other workHours) bool {
	return h.Zone == other.Zone &&
		slices.EqualFunc(h.Shifts, other.Shifts, func(a, b workShift) bool {
			return a.From == b.From && a.To == b.To && slices.Equal(a.Days, b.Days)
		}) &&
		slices.Equal(h.Off, other.Off)
}

// checked is what the editor sent as it is kept, or what is wrong with it in
// words for the person who sent it.
func (request hoursRequest) checked(now time.Time) (workHours, error) {
	entered := workHours{Zone: strings.TrimSpace(request.Zone), Shifts: []workShift{}, At: now.UnixMilli()}

	if len(entered.Zone) > maxZoneName {
		return entered, errors.New(hoursZoneText)
	}
	zone, ok := announceZone(entered.Zone)
	if !ok {
		return entered, errors.New(hoursZoneText)
	}

	if len(request.Shifts) > maxShifts {
		return entered, errors.New(hoursManyText)
	}
	for _, sent := range request.Shifts {
		shift := workShift{From: strings.TrimSpace(sent.From), To: strings.TrimSpace(sent.To)}
		for _, day := range sent.Days {
			if day < 0 || day > 6 {
				return entered, errors.New(hoursDaysText)
			}
			if !slices.Contains(shift.Days, day) {
				shift.Days = append(shift.Days, day)
			}
		}
		if len(shift.Days) == 0 {
			return entered, errors.New(hoursDaysText)
		}
		sort.Ints(shift.Days)

		if _, _, ok := parseClock(shift.From); !ok {
			return entered, errors.New(hoursTimeText)
		}
		if _, _, ok := parseClock(shift.To); !ok {
			return entered, errors.New(hoursTimeText)
		}
		entered.Shifts = append(entered.Shifts, shift)
	}

	// Ranges that have passed are dropped before they are counted, so an
	// editor that sends last year's along with this one's is not refused for
	// it. Yesterday stays: a night shift that began then may still be on.
	for _, sent := range request.Off {
		there, name := zone, strings.TrimSpace(sent.Zone)
		if name == entered.Zone || sent.Away {
			name = ""
		}
		if name != "" {
			if there, ok = announceZone(name); !ok || len(name) > maxZoneName {
				return entered, errors.New(hoursZoneText)
			}
		}

		today := dayOfTime(now.In(there))
		first, okFirst := parseDay(sent.First)
		last, okLast := parseDay(sent.Last)
		switch {
		case !okFirst || !okLast:
			return entered, errors.New(hoursOffDateText)
		case last < first:
			return entered, errors.New(hoursOffText)
		case last-first >= maxOffRange || last > today+maxOffAhead:
			return entered, errors.New(hoursOffLongText)
		case last < today-1:
			continue
		}
		if len(entered.Off) == maxDaysOff {
			return entered, errors.New(hoursOffManyText)
		}
		entered.Off = append(entered.Off, daysOff{First: first.String(), Last: last.String(), Away: sent.Away, Zone: name})
	}
	slices.SortStableFunc(entered.Off, func(a, b daysOff) int { return strings.Compare(a.First, b.First) })

	return entered, nil
}

// String is the day as YYYY-MM-DD.
func (d civilDay) String() string {
	return time.Unix(int64(d)*86400, 0).UTC().Format("2006-01-02")
}

// hoursPlan is somebody's hours read and ready to count with.
type hoursPlan struct {
	zone   *time.Location
	shifts []shiftPlan
	off    []offPlan
}

type shiftPlan struct {
	days     [7]bool
	from, to schedulePlan

	// Over is whether it ends on the day after it starts.
	over bool
}

// offPlan is a holiday: its days, and when they begin and end where the
// person is then.
type offPlan struct {
	during span
	zone   *time.Location
	away   bool
}

// plan reads the hours as they are kept.
func (h workHours) plan() (*hoursPlan, error) {
	zone, ok := announceZone(h.Zone)
	if !ok {
		return nil, errors.New(hoursZoneText)
	}

	plan := &hoursPlan{zone: zone}
	for _, kept := range h.Shifts {
		shift := shiftPlan{from: schedulePlan{zone: zone}, to: schedulePlan{zone: zone}}
		for _, day := range kept.Days {
			if day >= 0 && day <= 6 {
				shift.days[day] = true
			}
		}

		var okFrom, okTo bool
		shift.from.hour, shift.from.minute, okFrom = parseClock(kept.From)
		shift.to.hour, shift.to.minute, okTo = parseClock(kept.To)
		if !okFrom || !okTo {
			return nil, errors.New(hoursTimeText)
		}
		shift.over = shift.to.hour*60+shift.to.minute <= shift.from.hour*60+shift.from.minute

		plan.shifts = append(plan.shifts, shift)
	}

	for _, kept := range h.Off {
		first, okFirst := parseDay(kept.First)
		last, okLast := parseDay(kept.Last)
		if !okFirst || !okLast {
			return nil, errors.New(hoursOffDateText)
		}

		off := offPlan{zone: zone, away: kept.Away}
		if kept.Zone != "" {
			if off.zone, ok = announceZone(kept.Zone); !ok {
				return nil, errors.New(hoursZoneText)
			}
		}
		midnight := schedulePlan{zone: off.zone}
		off.during = span{midnight.at(first).UnixMilli(), midnight.at(last + 1).UnixMilli()}
		plan.off = append(plan.off, off)
	}

	return plan, nil
}

// working adds to busy every shift that touches the time from from to to.
func (h *hoursPlan) working(busy []span, from, to time.Time) []span {
	if len(h.shifts) == 0 {
		return busy
	}

	// A day early, for a shift that runs past midnight, and one more for one
	// of 24 hours. A day whose shift does not reach the window is left out
	// below.
	last := dayOfTime(to.In(h.zone))
	for day := dayOfTime(from.In(h.zone)) - 2; day <= last; day++ {
		weekday := time.Unix(int64(day)*86400, 0).UTC().Weekday()
		for _, shift := range h.shifts {
			if !shift.days[weekday] {
				continue
			}

			ends := day
			if shift.over {
				ends++
			}
			starts, stops := shift.from.at(day), shift.to.at(ends)
			if starts.Before(to) && stops.After(from) && stops.After(starts) && !h.isOff(starts) {
				busy = append(busy, span{starts.UnixMilli(), stops.UnixMilli()})
			}
		}
	}

	return busy
}

// clock is the time zone they are in at a moment: a holiday's own, or the one
// of their hours.
func (h *hoursPlan) clock(at time.Time) *time.Location {
	for _, off := range h.off {
		if off.zone != h.zone && off.during.touches(at.UnixMilli(), at.UnixMilli()+1) {
			return off.zone
		}
	}

	return h.zone
}

// away is whether any of the time from from to to is in a holiday they are
// away on.
func (h *hoursPlan) away(from, to int64) bool {
	for _, off := range h.off {
		if off.away && off.during.touches(from, to) {
			return true
		}
	}

	return false
}

// isOff is whether a moment is in a holiday, on which no shift starts. Asked
// of the moment and not of its date: a holiday in another time zone has that
// place's days, and the evening of its last one is the next day at work.
func (h *hoursPlan) isOff(at time.Time) bool {
	for _, off := range h.off {
		if off.during.touches(at.UnixMilli(), at.UnixMilli()+1) {
			return true
		}
	}

	return false
}
