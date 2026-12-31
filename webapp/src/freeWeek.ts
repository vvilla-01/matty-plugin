// The week somebody is usually free in, as Your free times shows it
// (contract/README.md, "Work hours and free times"): three parts of every
// day to press, or exact times. The server keeps the other side of it, the
// hours somebody is not free, so everything here goes from those and back to
// them, and an app from before 4.16.0 still reads what it finds.
//
// Imports nothing, so build/check-free-times.mjs can transpile it and run it,
// against the contract's fixtures/free-weeks.json.

// What the server keeps: days are 0 for Sunday to 6 for Saturday, times are
// HH:MM, and a time to at or before from is on the day after.
export type Hours = {days: number[]; from: string; to: string};

export const PARTS = ['morning', 'afternoon', 'evening'] as const;
export type Part = typeof PARTS[number];

const HOUR = 60;
const DAY = 24 * HOUR;
const WEEK = 7 * DAY;

// A day begins at two in the morning: what somebody does after midnight is
// the end of their evening. Between then and six nobody is asked, and the
// server suggests nothing.
const DAY_STARTS = 2 * HOUR;
const MORNING = 6 * HOUR;
const BOUNDS: Record<Part, [number, number]> = {
    morning: [MORNING, 12 * HOUR],
    afternoon: [12 * HOUR, 18 * HOUR],
    evening: [18 * HOUR, DAY + DAY_STARTS],
};

// Monday first, which is the order rows and hours come in.
const DAYS = [1, 2, 3, 4, 5, 6, 0];

// A week by the minute, from Sunday's midnight: 1 is free.
export type Week = Uint8Array;

const minuteOf = (time: string) => (Number(time.slice(0, 2)) * HOUR) + Number(time.slice(3, 5));
const timeOf = (minute: number) => {
    const on = ((minute % DAY) + DAY) % DAY;

    return `${String(Math.floor(on / HOUR)).padStart(2, '0')}:${String(on % HOUR).padStart(2, '0')}`;
};
const at = (minute: number) => ((minute % WEEK) + WEEK) % WEEK;
const dayOf = (minute: number) => Math.floor(at(minute) / DAY);

function fill(week: Week, from: number, to: number, value: number): void {
    for (let minute = from; minute < to; minute++) {
        week[at(minute)] = value;
    }
}

// A week that is one thing but for the hours, which are the other.
function weekBut(hours: Hours[], inside: number): Week {
    const week = new Uint8Array(WEEK).fill(1 - inside);
    hours.forEach(({days, from, to}) => {
        const [starts, ends] = [minuteOf(from), minuteOf(to)];
        days.forEach((day) => fill(week, (day * DAY) + starts, (day * DAY) + ends + (ends <= starts ? DAY : 0), inside));
    });

    return week;
}

// The week behind what the server keeps, and behind exact times.
export const weekOf = (busy: Hours[]): Week => weekBut(busy, 0);
export const weekOfTimes = (free: Hours[]): Week => weekBut(free, 1);

// What a save sends for somebody free at no time at all, which is where
// somebody who has said nothing starts.
export const NEVER: Hours[] = [{days: [0, 1, 2, 3, 4, 5, 6], from: timeOf(DAY_STARTS), to: timeOf(DAY_STARTS)}];

type Run = {from: number; to: number};

// The stretches of one value between two minutes, neither past the ends.
function runs(week: Week, from: number, to: number, value: number): Run[] {
    const found: Run[] = [];
    for (let minute = from; minute < to; minute++) {
        if (week[at(minute)] === value) {
            const last = found[found.length - 1];
            if (last && last.to === minute) {
                last.to = minute + 1;
            } else {
                found.push({from: minute, to: minute + 1});
            }
        }
    }

    return found;
}

// Stretches as rows: those of different days at the same times are one.
function grouped(found: Run[]): Hours[] {
    const rows: Hours[] = [];
    found.forEach(({from, to}) => {
        const [day, starts, ends] = [dayOf(from), timeOf(from), timeOf(to)];
        const row = rows.find((other) => other.from === starts && other.to === ends && !other.days.includes(day));
        if (row) {
            row.days = row.days.concat(day).sort((a, b) => a - b);
        } else {
            rows.push({days: [day], from: starts, to: ends});
        }
    });

    return rows;
}

// A week as the server keeps it: when somebody is not free, day by day.
export function hoursOf(week: Week): Hours[] {
    return grouped(DAYS.flatMap((day) => runs(week, (day * DAY) + DAY_STARTS, ((day + 1) * DAY) + DAY_STARTS, 0)));
}

// Whether a stretch is what somebody typed, night and all: one that begins or
// ends at midnight, as a whole day does, or that is shorter than half a day.
// One from two in the morning is what is left of a day taken back, and any
// other that goes through a night is an evening and the morning after it.
const atMidnight = ({from, to}: Run) => at(from) % DAY === 0 || at(to) % DAY === 0;
const asTyped = (run: Run) => atMidnight(run) || (run.to - run.from < 12 * HOUR && at(run.from) % DAY !== DAY_STARTS);

// A stretch cut where a day has gone by, or at each midnight.
function cut(run: Run): Run[] {
    const pieces: Run[] = [];
    for (let {from} = run; from < run.to;) {
        const to = Math.min(run.to, atMidnight(run) ? (Math.floor(from / DAY) + 1) * DAY : from + DAY);
        pieces.push({from, to});
        from = to;
    }

    return pieces;
}

// A week as exact times: when somebody is free. The hours of the night, which
// nobody was asked about, are left out of a stretch that nobody typed.
export function timesOf(week: Week): Hours[] {
    // From a minute that is not free, so that no stretch is cut in two; there
    // is none in a week that is free throughout, and then nobody typed it.
    const busy = week.indexOf(0);
    const whole = busy < 0 ? [] : runs(week, busy, busy + WEEK, 1).filter(asTyped);
    const said = week.slice();
    DAYS.forEach((day) => {
        const [from, to] = [(day * DAY) + DAY_STARTS, (day * DAY) + MORNING];
        if (runs(week, from, to, 0).length === 0) {
            fill(said, from, to, 0);
        }
    });
    whole.forEach(({from, to}) => fill(said, from, to, 1));

    const start = said.indexOf(0);
    if (start < 0) {
        return [];
    }

    const found = runs(said, start, start + WEEK, 1).flatMap(cut);
    found.sort((a, b) => DAYS.indexOf(dayOf(a.from)) - DAYS.indexOf(dayOf(b.from)) || at(a.from) - at(b.from));

    return grouped(found);
}

// A part of a day: free for all of it, for none, or for some, with the
// stretches of it as shares of the whole, and what to say of them.
export type Cell = {
    state: 'all' | 'some' | 'none';
    spans: Array<[number, number]>;

    // For some: free until a time, from one, or neither.
    until?: string;
    since?: string;
};

export function cellOf(week: Week, day: number, part: Part): Cell {
    const [from, to] = BOUNDS[part].map((minute) => (day * DAY) + minute);
    const free = runs(week, from, to, 1);
    const spans = free.map((run): [number, number] => [(run.from - from) / (to - from), (run.to - from) / (to - from)]);
    if (free.length === 0) {
        return {state: 'none', spans};
    }

    const [first] = free;
    if (first.from === from && first.to === to) {
        return {state: 'all', spans};
    }

    return {
        state: 'some',
        spans,
        ...(free.length === 1 && first.from === from ? {until: timeOf(first.to)} : {}),
        ...(free.length === 1 && first.to === to ? {since: timeOf(first.from)} : {}),
    };
}

// Those parts free, or not. A press on one that is free for some of it makes
// it free for all of it; and on several at once, frees them all unless they
// all are.
export function press(week: Week, cells: Array<{day: number; part: Part}>): Week {
    const next = week.slice();
    const free = cells.every(({day, part}) => cellOf(week, day, part).state === 'all') ? 0 : 1;
    cells.forEach(({day, part}) => fill(next, (day * DAY) + BOUNDS[part][0], (day * DAY) + BOUNDS[part][1], free));

    return next;
}

// Whether there is any time at all they are free, of those they are asked of.
export function everFree(week: Week): boolean {
    return DAYS.some((day) => PARTS.some((part) => cellOf(week, day, part).state !== 'none'));
}

export function sameWeek(a: Week, b: Week): boolean {
    return a.every((value, minute) => value === b[minute]);
}

// When a part begins and ends; an evening's end is when people go to bed, and
// is not said.
export function partTimes(part: Part): {from: string; to: string} {
    const [from, to] = BOUNDS[part];

    return {from: timeOf(from), to: timeOf(to)};
}
