package main

import (
	"math/bits"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Free times (contract/README.md, "Work hours and free times"): when the
// people who entered their work hours (hours.go) are free, as Plans shows it.
// For each of the next two weeks' days the best time to start a stream, and
// for a time somebody is thinking of, who isn't free then and a better time
// close to it.
//
// What the answer says of a person at a time is whether they are free,
// whether that is because they are away on holiday, and what their clock
// reads; never that they work then, and never the hours that say so. Not free
// is any of: at work, away on holiday, in on another plan, and between one
// and eight in the morning where they are.
//
// It is worked out here and not in each client, so that all of them say the
// same, and so that nobody's hours have to be sent to anybody.

const (
	// How many days are looked at: the reader's today and thirteen more, two
	// rows of a week.
	freeDays = 14

	// Suggested starts are on the half hour, at least half an hour from now.
	freeStep = 30 * time.Minute
	freeLead = 30 * time.Minute

	// How long somebody has to be free for: a stream is taken to last two
	// hours. A plan somebody is in on keeps them for as long as it stays on
	// the list (scheduleGraceMS).
	freeStream = 2 * time.Hour

	// From one to eight in the morning, on somebody's own clock, is night. A
	// stream that starts then is not one they are free for. Nothing before
	// eight on the reader's clock is suggested to them either: half past
	// midnight on Friday's calendar is Thursday's night.
	nightFrom = 1
	nightTo   = 8

	// The hour a stream is best started at, on everybody's own clock, when
	// there is a choice.
	freeEvening = 20

	// How far either side of an asked for time a better one is looked for
	// (freeNearby), in days.
	freeBetterDays = 3

	// Before this hour a time asked about counts with the evening before.
	freeSmallHours = 4

	// The most of the time anybody waits for, a click at a time: Plans asks
	// when it opens, when something changes, and as a time is chosen.
	freeTimesReads  = 60
	freeTimesWindow = time.Minute

	freeZoneText    = "Say which time zone the days are for, such as Europe/London."
	freeAtText      = "That time could not be read."
	freeTooManyText = "Too many questions in a short time. Wait a moment, then try again."
	freeStoreText   = "The free times could not be worked out just now. Try again in a moment."
)

// freeNearby is the days a better time is looked for on, the nearest first.
var freeNearby = [2*freeBetterDays + 1]int{0, 1, -1, 2, -2, 3, -3}

// freePerson is somebody who entered their hours, as the answer names them.
type freePerson struct {
	UserID string `json:"userId"`
	Who    string `json:"who"`

	hours *hoursPlan
}

// freeWho is what a time means for everybody.
type freeWho struct {
	// Out is who isn't free, by user id, in the order of people. Always
	// there, [] when everybody is.
	Out []string `json:"out"`

	// Holiday is those of them who are away on holiday. Absent when nobody
	// is.
	Holiday []string `json:"holiday,omitempty"`

	// Clocks is everybody else whose clock does not read what the reader's
	// does then, free or not, but for those away on holiday: nobody waits for
	// them, and where they are is theirs. Absent when there is nobody like
	// that.
	Clocks []freeClock `json:"clocks,omitempty"`
}

// freeClock is what somebody's clock reads: UTC and so many minutes.
type freeClock struct {
	UserID string `json:"userId"`
	Offset int    `json:"offset"`
}

// freeStart is a time to start at.
type freeStart struct {
	Start int64 `json:"start"`

	// From and To are the stretch of the reader's day around Start in which
	// nobody else drops out. To is where the last stream would end, midnight
	// at the latest, or the end of one that starts at Start when that is later.
	From int64 `json:"from"`
	To   int64 `json:"to"`

	freeWho
}

// freeDay is one of the reader's days. Best is absent when no time that day
// suits at least two people and half of everybody.
type freeDay struct {
	Date string     `json:"date"`
	Best *freeStart `json:"best,omitempty"`
}

// freeAsked is the time the reader asked about.
type freeAsked struct {
	Start int64 `json:"start"`

	freeWho

	// Better is a start close to it which more people are free for, and
	// absent when there is none.
	Better *freeStart `json:"better,omitempty"`
}

// freeTimesView is GET /api/v1/free-times.
type freeTimesView struct {
	// Everybody who entered their hours and counts, by name. Always there.
	People []freePerson `json:"people"`

	// The reader's today and the thirteen days after it, in order.
	Days []freeDay `json:"days"`

	// Pick is the date of the best of the days: the one most people are free
	// on, and the soonest of those. Absent when no day has a best.
	Pick string `json:"pick,omitempty"`

	Asked *freeAsked `json:"asked,omitempty"`
}

// freeTimesRef is what the snapshot says of the free times: when to read them
// again. The same for everybody, and nothing about anybody.
type freeTimesRef struct {
	Version string `json:"version"`
}

// noHoursVersion is the version while nobody has ever entered anything.
const noHoursVersion = "0"

// freeTimesWord is what the snapshot carries. When the store will not answer,
// the word that was there stays, so that nobody reads again for nothing.
func (p *Plugin) freeTimesWord() *freeTimesRef {
	doc, err := p.hoursDocument(hoursReadTTL)
	switch {
	case err != nil:
		if before := p.getSnapshot(); before != nil && before.FreeTimes != nil {
			return before.FreeTimes
		}

		return &freeTimesRef{Version: noHoursVersion}
	case doc.Rev == "":
		return &freeTimesRef{Version: noHoursVersion}
	default:
		return &freeTimesRef{Version: doc.Rev}
	}
}

// handleFreeTimes answers GET /api/v1/free-times?zone=, with &at= for a time
// the reader is thinking of and &plan= for the plan it would move. Answered
// only to a request a client made (madeByScript), checked before the meter: a
// Markdown image in a post is fetched with every reader's session, and sixty
// of them would use up the questions of everybody who scrolls past.
func (p *Plugin) handleFreeTimes(w http.ResponseWriter, r *http.Request, userID string) {
	w.Header().Set("Cache-Control", "no-store")
	if !madeByScript(r) {
		writeError(w, http.StatusForbidden, "Ask from the panel.")

		return
	}

	store := p.hours()
	now := store.now()
	if !store.reads.allowAt(userID, now) {
		writeTooMany(w, freeTooManyText, store.reads, userID, now)
		return
	}

	query := r.URL.Query()
	name := query.Get("zone")
	zone, ok := announceZone(name)
	if !ok || len(name) > maxZoneName {
		writeCodedError(w, http.StatusBadRequest, freeZoneText, codeBadRequest)
		return
	}

	var asked time.Time
	if at := query.Get("at"); at != "" {
		ms, err := strconv.ParseInt(at, 10, 64)
		if err != nil {
			writeCodedError(w, http.StatusBadRequest, freeAtText, codeBadRequest)
			return
		}

		// A time that has passed, or that no plan may have, is not refused:
		// there is just nothing to say about it.
		if ms > now.UnixMilli() && ms <= now.UnixMilli()+scheduleHorizonMS {
			asked = time.UnixMilli(ms)
		}
	}

	crew, err := p.crew()
	if err != nil {
		writeCodedError(w, http.StatusServiceUnavailable, freeStoreText, accessCodeStore)
		return
	}

	// The plans as everybody is shown them: one by somebody who has gone is on
	// nobody's list, so it keeps nobody from anything.
	plans, ok := p.scheduleItems(now.UnixMilli())
	if !ok {
		writeCodedError(w, http.StatusServiceUnavailable, freeStoreText, accessCodeStore)
		return
	}

	taken := takenBy(plans, query.Get("plan"))
	writeJSON(w, http.StatusOK, freeTimes(crew, taken, userID, zone, now, asked))
}

// crew is everybody who entered their hours and counts, by name: linked, or a
// member while Let everybody in is on, with an account that is not
// deactivated. As last worked out, while that is recent and from the same
// document.
func (p *Plugin) crew() ([]freePerson, error) {
	doc, err := p.hoursDocument(0)
	if err != nil {
		return nil, err
	}

	store := p.hours()
	now := store.now()

	store.lock.Lock()
	crew, rev, read, gen := store.crew, store.crewRev, store.crewRead, store.gen
	store.lock.Unlock()
	if crew != nil && rev == doc.Rev && !now.Before(read) && now.Sub(read) < hoursReadTTL {
		return crew, nil
	}

	crew = make([]freePerson, 0, len(doc.plans))
	for userID, hours := range doc.plans {
		user, appErr := p.API.GetUser(userID)
		switch {
		case appErr != nil && appErr.StatusCode == http.StatusNotFound:
			continue
		case appErr != nil:
			// "Everybody is free" must not be said because somebody's name
			// could not be read.
			p.API.LogWarn("Could not look somebody up for the free times", "error", appErr.Error())

			return nil, errStore
		case user == nil || user.DeleteAt != 0:
			continue
		}

		counts, err := p.countsForSure(userID)
		if err != nil {
			p.API.LogWarn("Could not look up whether somebody counts for the free times", "error", err.Error())

			return nil, errStore
		}
		if !counts {
			continue
		}

		crew = append(crew, freePerson{UserID: userID, Who: displayNameOf(user), hours: hours})
	}
	slices.SortFunc(crew, func(a, b freePerson) int {
		if by := strings.Compare(strings.ToLower(a.Who), strings.ToLower(b.Who)); by != 0 {
			return by
		}

		return strings.Compare(a.UserID, b.UserID)
	})
	if len(crew) > maxHoursPeople {
		crew = crew[:maxHoursPeople]
	}

	store.lock.Lock()
	if store.gen == gen {
		store.crew, store.crewRev, store.crewRead = crew, doc.Rev, now
	}
	store.lock.Unlock()

	return crew, nil
}

// span is a stretch of time in epoch milliseconds, its end not included.
type span struct{ from, to int64 }

// touches is whether any of the time from from to to is in it.
func (s span) touches(from, to int64) bool {
	return s.from < to && s.to > from
}

// takenBy is when each person is in on a plan, their own or somebody else's,
// but for the plan with the id except.
func takenBy(plans []scheduleItem, except string) map[string][]span {
	taken := map[string][]span{}
	for _, plan := range plans {
		if plan.ID == except {
			continue
		}

		during := span{plan.StartsAt, plan.StartsAt + scheduleGraceMS}
		taken[plan.UserID] = append(taken[plan.UserID], during)
		for _, joined := range plan.Joined {
			taken[joined.UserID] = append(taken[joined.UserID], during)
		}
	}

	return taken
}

// outSet is a set of people by their place in the crew: room for 128, and the
// document holds at most maxHoursPeople.
type outSet [2]uint64

func (s *outSet) add(i int)     { s[i/64] |= 1 << (i % 64) }
func (s outSet) has(i int) bool { return s[i/64]&(1<<(i%64)) != 0 }
func (s outSet) count() int     { return bits.OnesCount64(s[0]) + bits.OnesCount64(s[1]) }

// freeCount is a question about one stretch of time: the crew, and when each
// of them is taken in it.
type freeCount struct {
	crew []freePerson
	busy [][]span

	// Who asks, and their time zone, which days are counted in.
	reader string
	zone   *time.Location
}

func newFreeCount(crew []freePerson, taken map[string][]span, reader string, zone *time.Location, from, to time.Time) *freeCount {
	count := &freeCount{crew: crew, busy: make([][]span, len(crew)), reader: reader, zone: zone}
	for i, person := range crew {
		count.busy[i] = person.hours.working(slices.Clone(taken[person.UserID]), from, to)
	}

	return count
}

// out is who isn't free for a stream that starts at start.
func (c *freeCount) out(start time.Time) outSet {
	var out outSet

	from, to := start.UnixMilli(), start.Add(freeStream).UnixMilli()
	for i, person := range c.crew {
		hour := start.In(person.hours.clock(start)).Hour()
		if (hour >= nightFrom && hour < nightTo) || person.hours.away(from, to) ||
			slices.ContainsFunc(c.busy[i], func(busy span) bool { return busy.touches(from, to) }) {
			out.add(i)
		}
	}

	return out
}

// who is what a stream that starts at start means for everybody.
func (c *freeCount) who(start time.Time, out outSet) freeWho {
	who := freeWho{Out: make([]string, 0, out.count())}

	from, to := start.UnixMilli(), start.Add(freeStream).UnixMilli()
	_, here := start.In(c.zone).Zone()
	for i, person := range c.crew {
		if out.has(i) {
			who.Out = append(who.Out, person.UserID)
			if person.hours.away(from, to) {
				who.Holiday = append(who.Holiday, person.UserID)

				continue
			}
		}
		if _, theirs := start.In(person.hours.clock(start)).Zone(); theirs != here && person.UserID != c.reader {
			who.Clocks = append(who.Clocks, freeClock{person.UserID, theirs / 60})
		}
	}

	return who
}

// enough is whether a start with this many out is worth suggesting: at least
// two people are free, and half of everybody.
func (c *freeCount) enough(out int) bool {
	free := len(c.crew) - out

	return free >= 2 && free*2 >= len(c.crew)
}

// offEvening is how far a start is from everybody's evening: for everybody
// who is free, how far from eight on their own clock, squared so that one
// person's early morning weighs more than everybody's half hour.
func (c *freeCount) offEvening(start time.Time, out outSet) int {
	sum := 0
	for i, person := range c.crew {
		if out.has(i) {
			continue
		}

		local := start.In(person.hours.clock(start))
		halves := local.Hour()*2 + local.Minute()/30
		if local.Hour() < nightFrom {
			halves += 48
		}
		off := halves - freeEvening*2
		sum += off * off
	}

	return sum
}

// freeSlot is a start that was looked at.
type freeSlot struct {
	at  time.Time
	out outSet
}

// slots is every start that may be suggested on one of the reader's days,
// none before from, and the moment the day ends.
func (c *freeCount) slots(day civilDay, from time.Time) ([]freeSlot, time.Time) {
	morning := schedulePlan{zone: c.zone, hour: nightTo}
	ends := schedulePlan{zone: c.zone}.at(day + 1)

	var slots []freeSlot
	for at := morning.at(day); at.Before(ends); at = at.Add(freeStep) {
		if !at.Before(from) {
			slots = append(slots, freeSlot{at, c.out(at)})
		}
	}

	return slots, ends
}

// around is slot i with the stretch around it in which nobody else drops out.
func (c *freeCount) around(slots []freeSlot, i int, ends time.Time) *freeStart {
	same := func(j int) bool {
		out := slots[j].out

		return out[0]&^slots[i].out[0] == 0 && out[1]&^slots[i].out[1] == 0
	}

	first, last := i, i
	for first > 0 && same(first-1) {
		first--
	}
	for last < len(slots)-1 && same(last+1) {
		last++
	}

	// To midnight at the latest, or it would run into the day after. But never
	// short of the stream that is suggested: from half past eleven to midnight
	// does not look like room for one, and there is.
	to := slots[last].at.Add(freeStream)
	if to.After(ends) {
		to = ends
	}
	if own := slots[i].at.Add(freeStream); to.Before(own) {
		to = own
	}

	return &freeStart{
		Start:   slots[i].at.UnixMilli(),
		From:    slots[first].at.UnixMilli(),
		To:      to.UnixMilli(),
		freeWho: c.who(slots[i].at, slots[i].out),
	}
}

// best is the start of a day that most people are free for, closest to their
// evenings, and nil when none is worth suggesting.
func (c *freeCount) best(day civilDay, from time.Time) *freeStart {
	slots, ends := c.slots(day, from)

	found, fewest, nearest := -1, 0, 0
	for i, slot := range slots {
		out := slot.out.count()
		if !c.enough(out) || (found >= 0 && out > fewest) {
			continue
		}

		off := c.offEvening(slot.at, slot.out)
		if found < 0 || out < fewest || off < nearest {
			found, fewest, nearest = i, out, off
		}
	}
	if found < 0 {
		return nil
	}

	return c.around(slots, found, ends)
}

// better is the start close to asked that the fewest people are out for, when
// that is fewer than are out at asked itself: of those the nearest day, and
// on it the nearest time of day. The small hours count with the evening
// before them: an hour before half past midnight is nearer than the morning.
func (c *freeCount) better(asked, from time.Time) *freeStart {
	local := asked.In(c.zone)
	on := dayOfTime(local)
	clock := local.Hour()*60 + local.Minute()
	if local.Hour() < freeSmallHours {
		on--
		clock += 24 * 60
	}

	var found *freeStart
	fewest := c.out(asked).count()
	for _, ahead := range freeNearby {
		slots, ends := c.slots(on+civilDay(ahead), from)

		best, out, off := -1, 0, 0
		for i, slot := range slots {
			slotOut := slot.out.count()
			at := slot.at.In(c.zone)
			slotOff := at.Hour()*60 + at.Minute() - clock
			slotOff = max(slotOff, -slotOff)
			if best < 0 || slotOut < out || (slotOut == out && slotOff < off) {
				best, out, off = i, slotOut, slotOff
			}
		}
		if best >= 0 && out < fewest && c.enough(out) {
			found, fewest = c.around(slots, best, ends), out
		}
	}

	return found
}

// freeTimes is the whole answer. asked is the zero time when the reader did
// not ask about one.
func freeTimes(crew []freePerson, taken map[string][]span, reader string, zone *time.Location, now, asked time.Time) *freeTimesView {
	view := &freeTimesView{People: crew, Days: make([]freeDay, 0, freeDays)}
	from := now.Add(freeLead)
	today := dayOfTime(now.In(zone))

	count := newFreeCount(crew, taken, reader, zone, now, now.AddDate(0, 0, freeDays+2))
	fewest := 0
	for day := today; day < today+freeDays; day++ {
		best := count.best(day, from)
		view.Days = append(view.Days, freeDay{Date: day.String(), Best: best})
		if best != nil && (view.Pick == "" || len(best.Out) < fewest) {
			view.Pick, fewest = day.String(), len(best.Out)
		}
	}

	if !asked.IsZero() {
		near := newFreeCount(crew, taken, reader, zone, asked.AddDate(0, 0, -freeBetterDays-2), asked.AddDate(0, 0, freeBetterDays+2))
		view.Asked = &freeAsked{
			Start:   asked.UnixMilli(),
			freeWho: near.who(asked, near.out(asked)),
			Better:  near.better(asked, from),
		}
	}

	return view
}
