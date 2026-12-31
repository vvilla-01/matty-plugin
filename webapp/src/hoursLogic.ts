// What the reader says of when they are free, as the editor behind "Your free
// times" holds it (contract/README.md, "Work hours and free times"): what a
// first opening starts with, what a press changes, whether there is anything
// to save, and how the time zones and the holidays read. The week itself is
// freeWeek.ts's. Worked out without a browser.
//
// Imports only time.ts and freeWeek.ts, so build/check-free-times.mjs can
// transpile them and run them.

import {everFree, hoursOf, NEVER, press, sameWeek, timesOf, weekOf, weekOfTimes} from './freeWeek';
import type {Part, Week} from './freeWeek';
import {dateOf, dayMonth, noonOf} from './time';
import type {DaysOff, WorkHours, WorkShift} from './types';

// The server's own limits, so that what it would refuse is never offered.
export const MOST_SHIFTS = 14;
export const MOST_HOLIDAYS = 20;

// A holiday is up to a year long, and ends within two years.
const LONGEST_DAYS = 366;
const AHEAD_DAYS = 2 * 366;
const DAY_MS = 86400000;

// What the editor holds. shifts is what a save sends, when they are not free;
// exact is when they are, while the exact times are open instead of the week,
// and shifts follows it.
export type Draft = {zone: string; shifts: WorkShift[]; off: DaysOff[]; exact?: WorkShift[]};

// ---- Time zones ----

// Browsers list some cities under the name the time zone database gave up
// years ago. The new name is the one people look for, so it is the one shown
// and searched for; the one saved is the browser's own.
const RENAMED: Record<string, string> = {
    'Africa/Asmera': 'Africa/Asmara',
    'America/Buenos_Aires': 'America/Argentina/Buenos_Aires',
    'America/Catamarca': 'America/Argentina/Catamarca',
    'America/Coral_Harbour': 'America/Atikokan',
    'America/Cordoba': 'America/Argentina/Cordoba',
    'America/Godthab': 'America/Nuuk',
    'America/Indianapolis': 'America/Indiana/Indianapolis',
    'America/Jujuy': 'America/Argentina/Jujuy',
    'America/Louisville': 'America/Kentucky/Louisville',
    'America/Mendoza': 'America/Argentina/Mendoza',
    'Asia/Calcutta': 'Asia/Kolkata',
    'Asia/Katmandu': 'Asia/Kathmandu',
    'Asia/Rangoon': 'Asia/Yangon',
    'Asia/Saigon': 'Asia/Ho_Chi_Minh',
    'Atlantic/Faeroe': 'Atlantic/Faroe',
    'Etc/UTC': 'UTC',
    'Europe/Kiev': 'Europe/Kyiv',
    'Pacific/Enderbury': 'Pacific/Kanton',
    'Pacific/Ponape': 'Pacific/Pohnpei',
    'Pacific/Truk': 'Pacific/Chuuk',
};

export function currentName(zone: string): string {
    return RENAMED[zone] || zone;
}

export function sameZone(a: string, b: string): boolean {
    return currentName(a) === currentName(b);
}

// A zone as it is read: "Chicago", and "America" in quieter words after it.
export function zoneWords(zone: string): {city: string; region: string} {
    const parts = currentName(zone).replace(/_/g, ' ').split('/');

    return {city: parts[parts.length - 1], region: parts.slice(0, -1).join('/')};
}

// Every zone the browser knows, by city, with the device's own first. UTC is
// one the browser may leave out.
export function zoneList(known: string[], device: string): string[] {
    const names = new Set([currentName(device)]);
    const others = known.concat('UTC').filter((zone) => {
        const name = currentName(zone);

        return names.has(name) ? false : Boolean(names.add(name));
    });
    const city = new Map(others.map((zone) => [zone, zoneWords(zone).city]));
    others.sort((a, b) => (city.get(a) || '').localeCompare(city.get(b) || '', 'en') || a.localeCompare(b, 'en'));

    return [device, ...others];
}

const plain = (text: string) => text.normalize('NFD').replace(/[\u0300-\u036f]/g, '').replace(/[_/,]+/g, ' ').toLowerCase().trim();

// The zones a search finds: every word of it is somewhere in the name, the
// old name included. The cities that begin with it come first.
export function searchZones(zones: string[], query: string): string[] {
    const words = plain(query).split(/\s+/).filter(Boolean);
    if (words.length === 0) {
        return zones;
    }

    const found = zones.filter((zone) => {
        const name = plain(`${currentName(zone)} ${zone}`);

        return words.every((word) => name.includes(word));
    });
    const begins = (zone: string) => plain(zoneWords(zone).city).startsWith(words.join(' '));

    return found.filter(begins).concat(found.filter((zone) => !begins(zone)));
}

// ---- The hours ----

// The days of the week in the reader's own order, from the first of them.
export function weekOrder(first: number): number[] {
    return Array.from({length: 7}, (_, index) => (first + index) % 7);
}

// The names of the days, Sunday first, short enough for a column of the
// narrowest panel. Some languages' short names are the whole word: in Latin
// letters its first three do, as in Portuguese's seg, ter and qua, and any
// other script has one letter for each.
export function shortDays(locale?: string): string[] {
    // 7 January 2024 was a Sunday.
    const names = (weekday: 'short' | 'narrow') => {
        const format = new Intl.DateTimeFormat(locale, {weekday, timeZone: 'UTC'});

        return Array.from({length: 7}, (_, day) => format.format(Date.UTC(2024, 0, 7 + day, 12)));
    };
    const short = names('short');
    if (short.every((name) => name.length <= 5)) {
        return short;
    }

    const cut = short.map((name) => name.slice(0, 3));

    return (/^[A-Za-zÀ-ɏ.]+$/).test(cut.join('')) && new Set(cut).size === 7 ? cut : names('narrow');
}

// Whether a row of times ends on the day after it starts.
export function endsNextDay(row: WorkShift): boolean {
    return row.to <= row.from;
}

// What the editor opens with: what is saved, or a week with nothing chosen
// for somebody who has not said anything, on the clock of their device.
export function draftOf(saved: WorkHours, device: string): Draft {
    if (!saved.set) {
        return {zone: device, shifts: NEVER, off: []};
    }

    return {
        zone: saved.zone || device,
        shifts: saved.shifts || [],
        off: saved.off || [],
    };
}

export const weekIn = (draft: Draft): Week => weekOf(draft.shifts);

// Parts of the week pressed: one, a whole day, or one part of every day.
export function pressed(draft: Draft, cells: Array<{day: number; part: Part}>): Draft {
    return {...draft, shifts: hoursOf(press(weekIn(draft), cells))};
}

export function withDay(row: WorkShift, day: number): WorkShift {
    const days = row.days.includes(day) ? row.days.filter((other) => other !== day) : row.days.concat(day).sort((a, b) => a - b);

    return {...row, days};
}

// The exact times of the week as it is, open to be changed; and the week
// again, with what was changed in them.
export function withExact(draft: Draft): Draft {
    const exact = timesOf(weekIn(draft));

    return {...draft, exact: exact.length > 0 ? exact : [anotherRow()]};
}

export function withoutExact(draft: Draft): Draft {
    const {exact: _, ...rest} = draft;

    return rest;
}

export function withRows(draft: Draft, exact: WorkShift[]): Draft {
    return {...draft, exact, shifts: hoursOf(weekOfTimes(exact))};
}

// Another row of exact times: an evening, on no day until one is chosen.
export function anotherRow(): WorkShift {
    return {days: [], from: '18:00', to: '23:00'};
}

// ---- The holidays ----

const dateAfter = (date: string, days: number) => dateOf(noonOf(date) + (days * DAY_MS), 'UTC');

// A new holiday: tomorrow, one day long, and away.
export function newHoliday(now: number, zone: string): DaysOff {
    const tomorrow = dateAfter(dateOf(now, zone), 1);

    return {first: tomorrow, last: tomorrow, away: true};
}

// Its first day moved: it keeps its last one while that is still after it
// and no more than a year on.
export function withFirst(off: DaysOff, first: string): DaysOff {
    if (off.last < first) {
        return {...off, first, last: first};
    }

    const longest = dateAfter(first, LONGEST_DAYS - 1);

    return {...off, first, last: off.last > longest ? longest : off.last};
}

// The days either end may be: from today, or from the day it already starts
// on when that has been, to as far ahead as the server takes.
export function holidayBounds(off: DaysOff, end: 'first' | 'last', now: number, zone: string): {from: string; to: string} {
    const today = dateOf(now, elsewhere(off, zone) ? off.zone : zone);
    const furthest = dateAfter(today, AHEAD_DAYS);
    if (end === 'first') {
        return {from: off.first < today ? off.first : today, to: furthest};
    }

    const longest = dateAfter(off.first, LONGEST_DAYS - 1);

    return {from: off.first, to: longest < furthest ? longest : furthest};
}

// "24 Dec – 2 Jan", or "24 Dec" for one day.
export function holidayDates(off: DaysOff): string {
    const day = (date: string) => dayMonth(noonOf(date), 'UTC');

    return off.first === off.last ? day(off.first) : `${day(off.first)} – ${day(off.last)}`;
}

// Whether a holiday is spent on another clock than the hours'. One they are
// away on never is: nobody waits for them. The zone chosen before Away was is
// kept in the draft, for Free to come back to.
export function elsewhere(off: DaysOff, zone: string): boolean {
    return !off.away && Boolean(off.zone) && !sameZone(off.zone || '', zone);
}

// ---- Saving ----

// What a save sends: a holiday's zone only where it is another.
export function bodyOf(draft: Draft): Omit<Draft, 'exact'> {
    return {
        zone: draft.zone,
        shifts: draft.shifts.map(({days, from, to}) => ({days, from, to})),
        off: draft.off.map((off) => ({
            first: off.first,
            last: off.last,
            away: off.away,
            ...(elsewhere(off, draft.zone) ? {zone: off.zone} : {}),
        })),
    };
}

// Whether the editor would send anything else than it opened with, or holds
// exact times that only want a day yet. A week is compared by when they are
// free in it, however its hours are written, and the server keeps the holidays
// in the order they start.
export function changedFrom(opened: Draft, draft: Draft): boolean {
    const fresh = anotherRow();
    if (draft.exact?.some((row) => row.days.length === 0 && (row.from !== fresh.from || row.to !== fresh.to))) {
        return true;
    }

    const words = (hours: Draft) => {
        const body = bodyOf(hours);
        const off = body.off.map((item) => JSON.stringify([item.first, item.last, item.away, item.zone ? currentName(item.zone) : '']));

        return JSON.stringify([currentName(body.zone), off.sort()]);
    };

    return words(opened) !== words(draft) || !sameWeek(weekIn(opened), weekIn(draft));
}

// What a save has to wait for, in words; '' for nothing.
export const NEEDS_TIMES = 'Pick at least one time you’re free.';
export const NEEDS_DAYS = 'Choose at least one day for each of your times.';
export const TOO_MANY = 'That’s more different times than there’s room for. Use the same times on more days.';

export function needs(draft: Draft): string {
    if (draft.exact?.some((row) => row.days.length === 0)) {
        return NEEDS_DAYS;
    }
    if (draft.shifts.length > MOST_SHIFTS) {
        return TOO_MANY;
    }

    return everFree(weekIn(draft)) ? '' : NEEDS_TIMES;
}

export function maySave(saved: WorkHours, opened: Draft, draft: Draft): boolean {
    return (!saved.set || changedFrom(opened, draft)) && needs(draft) === '';
}
