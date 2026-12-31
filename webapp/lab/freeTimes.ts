import {dateOf, noonOf} from '../src/time';
import type {DaysOff, FreeStart, FreeTimes, FreeWho, ScheduleItem, WorkHours, WorkShift} from '../src/types';

// The lab's stand-in for the server's free times (server/free_times.go) and
// for what it takes of somebody's hours (server/hours.go), by the same rules:
// a stream is two hours, a plan keeps somebody for three, one to eight in the
// morning is night where they are, and a best has at least two people free
// and half of everybody. Looked at half hour by half hour, which is all the
// lab's own hours need; the server counts to the millisecond.

const MINUTE = 60000;
const HALF = 30 * MINUTE;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;
const STREAM = 2 * HOUR;
const PLAN = 3 * HOUR;

export type LabHours = {who: string; userId: string; hours: WorkHours};

type Local = {date: string; day: number; minutes: number};

const clocks = new Map<string, Intl.DateTimeFormat>();

// What a clock in a zone reads.
function localOf(at: number, zone: string): Local {
    let clock = clocks.get(zone);
    if (!clock) {
        clock = new Intl.DateTimeFormat('en', {timeZone: zone, hourCycle: 'h23', year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit'});
        clocks.set(zone, clock);
    }

    const parts = Object.fromEntries(clock.formatToParts(at).map((part) => [part.type, part.value]));
    const date = `${parts.year}-${parts.month}-${parts.day}`;

    return {date, day: new Date(noonOf(date)).getUTCDay(), minutes: (Number(parts.hour) * 60) + Number(parts.minute)};
}

function offsetOf(at: number, zone: string): number {
    const local = localOf(at, zone);

    return Math.round((noonOf(local.date) - (12 * HOUR) + (local.minutes * MINUTE) - at) / MINUTE);
}

// The instant a day begins on in a zone.
function midnightOf(date: string, zone: string): number {
    const guess = noonOf(date) - (12 * HOUR);
    const first = guess - (offsetOf(guess, zone) * MINUTE);

    return guess - (offsetOf(first, zone) * MINUTE);
}

const dayAfter = (date: string, days: number) => dateOf(noonOf(date) + (days * DAY), 'UTC');
const minutesOf = (time: string) => (Number(time.slice(0, 2)) * 60) + Number(time.slice(3, 5));

function offAt(hours: WorkHours, at: number): DaysOff | undefined {
    return hours.off.find((off) => {
        const {date} = localOf(at, off.zone || hours.zone || 'UTC');

        return date >= off.first && date <= off.last;
    });
}

const zoneAt = (hours: WorkHours, at: number) => offAt(hours, at)?.zone || hours.zone || 'UTC';

function worksAt(hours: WorkHours, at: number): boolean {
    const {day, minutes} = localOf(at, hours.zone || 'UTC');

    // No shift starts on a holiday, whose days are where it is spent.
    const began = (ago: number) => !offAt(hours, at - (ago * MINUTE));

    return hours.shifts.some((shift) => {
        const from = minutesOf(shift.from);
        const to = minutesOf(shift.to);
        const over = to <= from;
        const today = shift.days.includes(day) && minutes >= from && (over || minutes < to) && began(minutes - from);
        const lastNight = over && shift.days.includes((day + 6) % 7) && minutes < to && began((minutes + 1440) - from);

        return today || lastNight;
    });
}

const during = (start: number, test: (at: number) => boolean) => [0, 1, 2, 3].some((half) => test(start + (half * HALF)));

export function labFreeTimes(crew: LabHours[], plans: ScheduleItem[], me: string, zone: string, now: number, at?: number, except?: string): FreeTimes {
    const people = crew.slice().sort((a, b) => a.who.localeCompare(b.who));
    const awayAt = (hours: WorkHours, start: number) => during(start, (half) => Boolean(offAt(hours, half)?.away));
    const taken = (userId: string, start: number) => plans.some((plan) => plan.id !== except &&
        (plan.userId === userId || (plan.joined || []).some((person) => person.userId === userId)) &&
        plan.startsAt < start + STREAM && plan.startsAt + PLAN > start);

    const outAt = (start: number) => people.filter(({userId, hours}) => {
        const {minutes} = localOf(start, zoneAt(hours, start));

        return (minutes >= 60 && minutes < 480) || awayAt(hours, start) || during(start, (half) => worksAt(hours, half)) || taken(userId, start);
    }).map(({userId}) => userId);

    const whoAt = (start: number, out: string[]): FreeWho => {
        const holiday = people.filter(({userId, hours}) => out.includes(userId) && awayAt(hours, start)).map(({userId}) => userId);
        const here = offsetOf(start, zone);
        const others = people.filter(({userId}) => userId !== me && !holiday.includes(userId)).
            map(({userId, hours}) => ({userId, offset: offsetOf(start, zoneAt(hours, start))})).
            filter(({offset}) => offset !== here);

        return {out, ...(holiday.length > 0 ? {holiday} : {}), ...(others.length > 0 ? {clocks: others} : {})};
    };

    const enough = (out: string[]) => people.length - out.length >= 2 && (people.length - out.length) * 2 >= people.length;
    const slotsOf = (date: string) => {
        const ends = midnightOf(dayAfter(date, 1), zone);
        const slots: Array<{at: number; out: string[]}> = [];
        for (let start = midnightOf(date, zone) + (8 * HOUR); start < ends; start += HALF) {
            if (start >= now + HALF) {
                slots.push({at: start, out: outAt(start)});
            }
        }

        return {slots, ends};
    };
    const around = ({slots, ends}: ReturnType<typeof slotsOf>, index: number): FreeStart => {
        const same = (other: number) => slots[other]?.out.every((userId) => slots[index].out.includes(userId));
        let first = index;
        let last = index;
        while (first > 0 && same(first - 1)) {
            first--;
        }
        while (last < slots.length - 1 && same(last + 1)) {
            last++;
        }

        return {
            start: slots[index].at,
            from: slots[first].at,
            to: Math.max(Math.min(slots[last].at + STREAM, ends), slots[index].at + STREAM),
            ...whoAt(slots[index].at, slots[index].out),
        };
    };

    // The best of a day: the fewest out, and of those the one weighed least.
    const bestOf = (day: ReturnType<typeof slotsOf>, weigh: (start: number, out: string[]) => number, fewerThan = Infinity) => {
        let found = -1;
        day.slots.forEach(({at: start, out}, index) => {
            const before = day.slots[found];
            if (enough(out) && out.length < fewerThan && (!before || out.length < before.out.length ||
                (out.length === before.out.length && weigh(start, out) < weigh(before.at, before.out)))) {
                found = index;
            }
        });

        return found < 0 ? undefined : around(day, found);
    };
    const offEvening = (start: number, out: string[]) => people.filter(({userId}) => !out.includes(userId)).reduce((sum, {hours}) => {
        const {minutes} = localOf(start, zoneAt(hours, start));
        const off = ((minutes < 60 ? minutes + 1440 : minutes) / 30) - 40;

        return sum + (off * off);
    }, 0);

    const today = localOf(now, zone).date;
    const days = Array.from({length: 14}, (_, index) => {
        const date = dayAfter(today, index);
        const best = bestOf(slotsOf(date), offEvening);

        return {date, ...(best ? {best} : {})};
    });
    const pick = days.reduce<typeof days[number] | undefined>((best, day) => (
        day.best && (!best?.best || day.best.out.length < best.best.out.length) ? day : best), undefined)?.date;

    const view: FreeTimes = {people: people.map(({userId, who}) => ({userId, who})), days, ...(pick ? {pick} : {})};
    if (at !== undefined && at > now && at <= now + (90 * DAY)) {
        const out = outAt(at);

        // The small hours count with the evening before them.
        const local = localOf(at, zone);
        const small = local.minutes < 240;
        const day = small ? dayAfter(local.date, -1) : local.date;
        const near = (start: number) => Math.abs(localOf(start, zone).minutes - local.minutes - (small ? 1440 : 0));
        let better: FreeStart | undefined;
        [0, 1, -1, 2, -2, 3, -3].forEach((ahead) => {
            better = bestOf(slotsOf(dayAfter(day, ahead)), near, better ? better.out.length : out.length) || better;
        });
        view.asked = {start: at, ...whoAt(at, out), ...(better ? {better} : {})};
    }

    return view;
}

// What the server keeps of a save, or its refusal, in its words.
export function labHoursKept(sent: Pick<WorkHours, 'zone' | 'shifts' | 'off'>, now: number): WorkHours {
    const zone = sent.zone || '';
    try {
        localOf(now, zone);
    } catch {
        throw new Error('Choose a time zone, such as Europe/London.');
    }
    if (sent.shifts.some((shift) => shift.days.length === 0)) {
        throw new Error('Choose at least one day of the week for each of your times.');
    }
    if (sent.off.some((off) => off.last < off.first)) {
        throw new Error('The last day of a holiday can’t be before the first.');
    }

    const yesterday = dayAfter(localOf(now, zone).date, -1);

    return {
        set: true,
        zone,
        shifts: sent.shifts.map((shift) => ({...shift, days: shift.days.slice().sort((a, b) => a - b)})),
        off: sent.off.filter((off) => off.last >= yesterday).map(({zone: there, ...off}) => (
            off.away || !there || there === zone ? off : {...off, zone: there})).sort((a, b) => (a.first < b.first ? -1 : Number(a.first > b.first))),
        savedAt: now,
    };
}

const shift = (days: number[], from: string, to: string): WorkShift => ({days, from, to});
const WEEK = [1, 2, 3, 4, 5];

// The lab's people: Bob in Chicago, nine to five; Carol in Berlin with late
// shifts and one night a week; Dave with no fixed hours, on this device's
// clock; and Erin in London, away for a week from the day after tomorrow, or,
// one of the scenes, off work and up for plans in Tokyo.
export function labCrew(now: number, erinAway = true): Record<string, WorkHours> {
    const today = localOf(now, 'Europe/London').date;
    const zone = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
    const kept = (hours: Pick<WorkHours, 'zone' | 'shifts' | 'off'>): WorkHours => ({set: true, savedAt: now, ...hours});

    return {
        'u-bob': kept({zone: 'America/Chicago', shifts: [shift(WEEK, '09:00', '17:00')], off: []}),
        'u-carol': kept({zone: 'Europe/Berlin', shifts: [shift([1, 2, 4], '09:30', '18:00'), shift([5], '20:00', '04:00')], off: []}),
        'u-dave': kept({zone, shifts: [], off: []}),
        'u-erin': kept({
            zone: 'Europe/London',
            shifts: [shift(WEEK, '09:00', '17:30')],
            off: [{first: dayAfter(today, 2), last: dayAfter(today, 8), away: erinAway, ...(erinAway ? {} : {zone: 'Asia/Tokyo'})}],
        }),
    };
}

// The reader's own, for the scenes in which he has some.
export function labMyHours(now: number): WorkHours {
    const today = localOf(now, 'Europe/London').date;

    return {
        set: true,
        zone: 'America/New_York',
        shifts: [shift(WEEK, '09:00', '17:00'), shift([6], '22:00', '06:00')],
        off: [
            {first: dayAfter(today, 3), last: dayAfter(today, 12), away: false, zone: 'Asia/Tokyo'},
            {first: dayAfter(today, 40), last: dayAfter(today, 40), away: true},
        ],
        savedAt: now,
    };
}
