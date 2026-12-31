// When everybody is free, in words, and which cell of the two weeks is which
// (contract/README.md, "Work hours and free times"), worked out without a
// browser. Every client says these words, so they are the contract's to the
// letter; the server works out who is free, and nothing here second-guesses
// it.
//
// Imports only time.ts, so build/check-free-times.mjs can transpile the two
// and run them.

import {clockTime, dateOf, dayDate, noonOf, spokenDay, weekdayShort, weekdayWord} from './time';
import type {FreeAsked, FreeDay, FreePerson, FreeStart, FreeTimes, FreeWho} from './types';

// Who is reading: the names, and which of them is "you".
export type Crew = {people: FreePerson[]; me: string};

// This many of the clocks are said, and the rest counted.
const CLOCKS_SAID = 3;

// "Bob", "Bob and Erin", "Bob, Carol and Erin".
function listed(names: string[]): string {
    return names.length < 2 ? names.join('') : `${names.slice(0, -1).join(', ')} and ${names[names.length - 1]}`;
}

// The names of some of the people, in the order the answer has them, the
// reader last. Somebody the answer does not name is "Somebody".
function namesOf(ids: string[], {people, me}: Crew): string[] {
    const others = ids.filter((id) => id !== me).map((id) => people.find((person) => person.userId === id)?.who || 'Somebody');

    return ids.includes(me) ? others.concat('you') : others;
}

// "bob is", "You are", "bob and you are": who, with the verb that goes with
// them, joined to it for "you're" and "isn't". A name keeps the letters it is
// written with; only "you" begins a sentence with a capital.
function whoIs(names: string[], one: string, more: string, you: string): string {
    if (names.length > 1) {
        return `${listed(names)}${more}`;
    }

    return names[0] === 'you' ? `You${you}` : `${names[0]}${one}`;
}

// What a day's best start says of everybody.
export function freeWords(who: FreeWho, crew: Crew): string {
    const out = who.out.length;
    if (out === 0) {
        return 'Everyone’s free';
    }
    if (out <= 2) {
        return `All but ${listed(namesOf(who.out, crew))}`;
    }

    return `${crew.people.length - out} of ${crew.people.length} free`;
}

// What the time in the form says of everybody.
export function askedWords(who: FreeWho, crew: Crew): string {
    const out = who.out.length;
    if (out === 0) {
        return 'Everyone’s free then';
    }
    if (out >= crew.people.length) {
        return 'Nobody’s free then';
    }
    if (onlyAway(who, crew)) {
        return `${whoIs(namesOf(who.out, crew), ' is', ' are', '’re')} on holiday then`;
    }
    if (out <= 2) {
        return `${whoIs(namesOf(who.out, crew), ' isn’t', ' aren’t', ' aren’t')} free then`;
    }

    return `${out} of ${crew.people.length} aren’t free then`;
}

// Whether the one or two who aren't free are on holiday, all of them: then
// that is what is said of them, and once.
function onlyAway(who: FreeWho, crew: Crew): boolean {
    const out = who.out.length;

    return out > 0 && out <= 2 && out < crew.people.length && (who.holiday || []).length === out;
}

// Who is away on holiday then; '' when nobody is.
export function holidayWords(who: FreeWho, crew: Crew): string {
    const away = who.holiday || [];
    if (away.length === 0) {
        return '';
    }
    if (away.length > 2) {
        return `${away.length} people are on holiday`;
    }

    return `${whoIs(namesOf(away, crew), ' is', ' are', '’re')} on holiday`;
}

// What a start reads on the clocks that say something else than the reader's:
// one for each time of day, the earliest first, with the weekday where it is
// another day there. '' when everybody's clock says the same.
export function clocksWords(who: FreeWho, start: number, crew: Crew, zone: string | undefined): string {
    const at = new Map<number, string[]>();
    (who.clocks || []).forEach(({userId, offset}) => at.set(offset, (at.get(offset) || []).concat(userId)));

    const today = dateOf(start, zone);
    const said = Array.from(at.keys()).sort((a, b) => a - b).map((offset) => {
        // Their wall clock, read as if it were UTC's.
        const there = start + (offset * 60000);
        const day = dateOf(there, 'UTC') === today ? '' : ` ${weekdayShort(there, 'UTC')}`;
        const names = namesOf(at.get(offset) || [], crew);

        return `${clockTime(there, 'UTC')}${day} for ${names.length > 2 ? `${names.length} people` : listed(names)}`;
    });
    if (said.length > CLOCKS_SAID) {
        said.splice(CLOCKS_SAID, said.length, `and ${said.length - CLOCKS_SAID} more`);
    }

    return said.join(' · ');
}

// The quiet words after a best's: the holidays and the clocks.
export function quietWords(who: FreeWho, start: number, crew: Crew, zone: string | undefined): string {
    return [holidayWords(who, crew), clocksWords(who, start, crew, zone)].filter(Boolean).join(' · ');
}

// The quiet words after askedWords.
export function askedQuiet(asked: FreeAsked, crew: Crew, zone: string | undefined): string {
    return onlyAway(asked, crew) ? clocksWords(asked, asked.start, crew, zone) : quietWords(asked, asked.start, crew, zone);
}

// The sentence in place of the calendar, while there is nothing to put in
// one; '' when there is.
export function insteadWords(view: FreeTimes, me: string): string {
    if (view.people.length === 0) {
        return 'Nobody has added their free times yet.';
    }
    if (view.people.length === 1) {
        return view.people[0].userId === me ? 'Only you have added your free times so far.' : `Only ${view.people[0].who} has added free times so far.`;
    }

    return view.days.some((day) => day.best) ? '' : 'No time in the next two weeks suits enough people.';
}

// Over the button that asks a reader for theirs: that nobody counts on them
// yet, or, while there are not two people, how many there are.
export function notCounted(view: FreeTimes, me: string): string {
    return enoughPeople(view) ? 'You’re not counted yet.' : insteadWords(view, me);
}

// Whether there is anybody to say anything about: one person's hours say
// nothing of when everybody is free.
export function enoughPeople(view: FreeTimes): boolean {
    return view.people.length >= 2;
}

// What the times on the days are, and who is counted in them: "everyone" is
// these people. '' while there is nobody to be free with.
export function countingWords(view: FreeTimes, me: string): string {
    const {people} = view;
    if (!enoughPeople(view)) {
        return '';
    }

    const who = people.length > 3 ? `${people.length} people` : listed(namesOf(people.map(({userId}) => userId), {people, me}));

    return view.days.some((day) => day.best) ? `The best time each day for ${who}` : `Added so far: ${who}`;
}

// Whether the best of a day has begun, which makes it nothing to offer.
export function bestPassed(view: FreeTimes | null, now: number): boolean {
    return Boolean(view?.days.some(({best}) => best && best.start <= now));
}

// A cell: everybody free, most of them, or no good time that day.
export function cellState(day: FreeDay): 'all' | 'some' | 'none' {
    if (!day.best) {
        return 'none';
    }

    return day.best.out.length === 0 ? 'all' : 'some';
}

// A cell's name for a screen reader, which hears what the colours say.
export function cellName(day: FreeDay, crew: Crew, zone: string | undefined): string {
    if (!day.best) {
        return `${spokenDay(noonOf(day.date), 'UTC')}, no good time`;
    }

    const words = freeWords(day.best, crew);

    return `${spokenDay(day.best.start, zone)}, ${clockTime(day.best.start, zone)}, ${words.charAt(0).toLowerCase()}${words.slice(1)}`;
}

// The day the calendar has chosen: the one asked for while it has a time to
// offer, or else the server's pick.
export function chosenDay(view: FreeTimes, wanted: string): FreeDay | undefined {
    const good = (date: string | undefined) => view.days.find((day) => day.date === date && day.best);

    return good(wanted) || good(view.pick) || view.days.find((day) => day.best);
}

// Where an arrow key goes from a cell, in rows of seven: never off the ends.
export function stepCell(from: number, key: string, count: number): number {
    const by: Record<string, number> = {ArrowLeft: -1, ArrowRight: 1, ArrowUp: -7, ArrowDown: 7};
    if (key === 'Home') {
        return from - (from % 7);
    }
    if (key === 'End') {
        return Math.min(count - 1, from - (from % 7) + 6);
    }

    const to = from + (by[key] || 0);

    return to >= 0 && to < count ? to : from;
}

// "Fri 2 Jan, 20:00", and the stretch it is in, "17:00 to 00:00".
export function startWords(start: FreeStart, zone: string | undefined): string {
    return `${dayDate(start.start, zone)}, ${clockTime(start.start, zone)}`;
}

export function stretchWords(start: FreeStart, zone: string | undefined): string {
    return `${clockTime(start.from, zone)} to ${clockTime(start.to, zone)}`;
}

// A better time close by: "Fri 20:00 · Everyone’s free".
export function betterWords(better: FreeStart, crew: Crew, zone: string | undefined, now: number): string {
    return `${weekdayWord(better.start, zone, now)} ${clockTime(better.start, zone)} · ${freeWords(better, crew)}`;
}

// What the answer says of the time in the form, and nothing while it is about
// another one, or about too few people to say anything.
export function askedOf(view: FreeTimes | null, at: number): FreeAsked | null {
    return view && enoughPeople(view) && view.asked && view.asked.start === at ? view.asked : null;
}
