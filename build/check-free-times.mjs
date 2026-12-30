// When everyone's free, and the hours behind it, in the panel, checked
// without a browser (contract/README.md, "Work hours and free times"): that
// the contract's words are said to the letter, with its own fixture and with
// the cases the fixture has no room for; which day of the calendar is which,
// and where the arrow keys go; what the editor starts with, changes and
// sends; and when the server is asked, whose answer is taken, and what is
// left when it gives none.
//
// webapp/src/freeTimesLogic.ts and hoursLogic.ts import only time.ts, so
// they are transpiled with the project's own TypeScript, imported from a
// data URL and run here, as check-people.mjs does with planLogic.ts;
// freeTimes.ts, the store, is handed a stand-in for the server as well. Run
// from the project root (make check-webapp).

import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';

import * as ts from './typescript.mjs';

// The words are read in one language whatever this machine speaks: the panel
// says dates in the reader's, by leaving the language out.
const RealFormat = Intl.DateTimeFormat;
Intl.DateTimeFormat = function DateTimeFormat(locale, options) {
    return new RealFormat(locale || 'en-GB', options);
};

const read = (path) => readFileSync(new URL(`../${path}`, import.meta.url), 'utf8');
const sourceOf = (path) => read(`webapp/${path}`);
const fixture = (name) => JSON.parse(read(`contract/fixtures/${name}`));

function transpile(file) {
    return ts.transpileModule(sourceOf(`src/${file}`), {
        compilerOptions: {module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2020},
        fileName: file,
    }).outputText;
}

const dataURL = (code) => `data:text/javascript;base64,${Buffer.from(code).toString('base64')}`;

async function loadWith(file, standIns = {}) {
    const swapped = transpile(file).replace(/from '(\.[^']*)'/g, (_, path) => {
        assert.ok(path in standIns, `${file} imports ${path}, and there is no stand-in for it`);

        return `from '${dataURL(standIns[path])}'`;
    });

    return import(dataURL(swapped));
}

const time = transpile('time.ts');
const {dateOf} = await import(dataURL(time));
const words = await loadWith('freeTimesLogic.ts', {'./time': time});
const hours = await loadWith('hoursLogic.ts', {'./time': time});

let checks = 0;
async function check(name, run) {
    try {
        await run();
        checks++;
    } catch (error) {
        console.error(`check-free-times: ${name}`);
        throw error;
    }
}

const HOUR = 3600000;
const at = (text) => Date.parse(text);
const crewOf = (names, me = '') => ({people: names.map((who) => ({userId: `u-${who.toLowerCase()}`, who})), me});
const ids = (...names) => names.map((name) => `u-${name.toLowerCase()}`);

// The fixture's reader is Dave, in Chicago; the other two are in London and
// in New York.
const view = fixture('free-times.json');
const CHICAGO = 'America/Chicago';
const DAVE = {people: view.people, me: 'uid-dave'};
const dayOf = (date) => view.days.find((day) => day.date === date);

// ---- The words ----

await check('nobody out, one, two, and more', () => {
    const crew = crewOf(['Bob', 'Carol', 'Dave', 'Erin', 'Frank'], 'u-dave');
    const say = (...out) => words.freeWords({out: ids(...out)}, crew);
    assert.equal(say(), 'Everyone’s free');
    assert.equal(say('Bob'), 'All but Bob');
    assert.equal(say('Bob', 'Erin'), 'All but Bob and Erin');
    assert.equal(say('Dave'), 'All but you');
    assert.equal(say('Dave', 'Erin'), 'All but Erin and you', 'the reader is last');
    assert.equal(say('Bob', 'Carol', 'Erin'), '2 of 5 free');
});

await check('the time in the form: nobody out, one, two, more, and all of them', () => {
    const crew = crewOf(['Bob', 'Carol', 'Dave', 'Erin'], 'u-dave');
    const say = (...out) => words.askedWords({out: ids(...out)}, crew);
    assert.equal(say(), 'Everyone’s free then');
    assert.equal(say('Bob'), 'Bob isn’t free then');
    assert.equal(say('Dave'), 'You aren’t free then');
    assert.equal(say('Bob', 'Carol'), 'Bob and Carol aren’t free then');
    assert.equal(say('Dave', 'Bob'), 'Bob and you aren’t free then');
    assert.equal(say('Bob', 'Carol', 'Erin'), '3 of 4 aren’t free then');
    assert.equal(say('Bob', 'Carol', 'Dave', 'Erin'), 'Nobody’s free then');
    assert.equal(words.askedWords({out: ids('Bob', 'Carol')}, crewOf(['Bob', 'Carol'])), 'Nobody’s free then', 'two of two is nobody');
    assert.equal(words.askedWords({out: ids('bob')}, crewOf(['bob', 'Carol'])), 'bob isn’t free then', 'a name keeps the letters it is written with');
});

await check('the time in the form while the ones who are out are on holiday: said once', () => {
    const crew = crewOf(['Bob', 'Carol', 'Dave', 'Erin'], 'u-dave');
    const say = (out, holiday) => {
        const asked = {start: at('2026-01-02T20:00:00Z'), out: ids(...out), holiday: ids(...holiday), clocks: [{userId: 'u-erin', offset: 60}]};

        return [words.askedWords(asked, crew), words.askedQuiet(asked, crew, 'UTC')];
    };
    assert.deepEqual(say(['Bob'], ['Bob']), ['Bob is on holiday then', '21:00 for Erin']);
    assert.deepEqual(say(['Dave'], ['Dave']), ['You’re on holiday then', '21:00 for Erin']);
    assert.deepEqual(say(['Bob', 'Dave'], ['Bob', 'Dave']), ['Bob and you are on holiday then', '21:00 for Erin']);
    assert.deepEqual(say(['Bob', 'Carol'], ['Bob']), ['Bob and Carol aren’t free then', 'Bob is on holiday · 21:00 for Erin']);
    assert.deepEqual(say(['Bob', 'Carol', 'Dave'], ['Bob', 'Carol', 'Dave']), ['3 of 4 aren’t free then', '3 people are on holiday · 21:00 for Erin']);
    assert.deepEqual(say(['Bob', 'Carol', 'Dave', 'Erin'], ['Bob']), ['Nobody’s free then', 'Bob is on holiday · 21:00 for Erin']);

    const pair = {start: 0, out: ids('Bob', 'Dave'), holiday: ids('Bob', 'Dave')};
    const two = crewOf(['Bob', 'Dave'], 'u-dave');
    assert.deepEqual([words.askedWords(pair, two), words.askedQuiet(pair, two, 'UTC')], ['Nobody’s free then', 'Bob and you are on holiday'], 'all of them out is nobody free, first');
});

await check('holidays: one, the reader, two, more, and nobody', () => {
    const crew = crewOf(['Bob', 'Carol', 'Dave', 'Erin'], 'u-dave');
    const say = (...holiday) => words.holidayWords({out: [], holiday: ids(...holiday)}, crew);
    assert.equal(say('Bob'), 'Bob is on holiday');
    assert.equal(say('Dave'), 'You’re on holiday');
    assert.equal(say('Bob', 'Erin'), 'Bob and Erin are on holiday');
    assert.equal(say('Dave', 'Erin'), 'Erin and you are on holiday');
    assert.equal(say('Bob', 'Carol', 'Erin'), '3 people are on holiday');
    assert.equal(words.holidayWords({out: []}, crew), '');
});

await check('clocks: the earliest first, one for each reading, the weekday where it is another day, three at most', () => {
    const crew = crewOf(['Bob', 'Carol', 'Dave', 'Erin', 'Frank', 'Gail'], 'u-dave');
    const start = at('2026-01-02T20:00:00Z');
    const say = (...clocks) => words.clocksWords({out: [], clocks: clocks.map(([who, offset]) => ({userId: `u-${who}`, offset}))}, start, crew, 'UTC');

    assert.equal(say(), '');
    assert.equal(say(['bob', -540], ['carol', -540]), '11:00 for Bob and Carol');
    assert.equal(say(['erin', 360]), '02:00 Sat for Erin', 'tomorrow there');
    assert.equal(say(['erin', 360], ['bob', -540]), '11:00 for Bob · 02:00 Sat for Erin', 'the earliest is by the day as well');
    assert.equal(words.clocksWords({out: [], clocks: [{userId: 'u-bob', offset: -600}]}, at('2026-01-02T08:00:00Z'), crew, 'UTC'), '22:00 Thu for Bob', 'yesterday there');
    assert.equal(say(['bob', 330]), '01:30 Sat for Bob', 'half an hour out');
    assert.equal(say(['bob', 60], ['carol', 60], ['erin', 60]), '21:00 for 3 people');
    assert.equal(say(['bob', 60], ['carol', 120], ['erin', 180]), '21:00 for Bob · 22:00 for Carol · 23:00 for Erin');
    assert.equal(say(['gail', 240], ['bob', 60], ['carol', 120], ['frank', -60], ['erin', 180]),
        '19:00 for Frank · 21:00 for Bob · 22:00 for Carol · and 2 more');
});

await check('the fixture, as its reader reads it', () => {
    const say = (date) => {
        const {best} = dayOf(date);

        return [words.startWords(best, CHICAGO), words.freeWords(best, DAVE), words.stretchWords(best, CHICAGO), words.quietWords(best, best.start, DAVE, CHICAGO)];
    };

    assert.deepEqual(say('2026-10-05'), ['Mon 5 Oct, 17:30', 'Everyone’s free', '17:00 to 20:30', '18:30 for Carol · 23:30 for Bob']);
    assert.deepEqual(say('2026-10-07'), ['Wed 7 Oct, 22:00', 'All but Bob', '22:00 to 00:00', '23:00 for Carol · 04:00 Thu for Bob']);
    assert.deepEqual(say('2026-10-17'), ['Sat 17 Oct, 17:00', 'All but Carol', '08:00 to 20:30', 'Carol is on holiday · 23:00 for Bob']);

    const asked = words.askedOf(view, view.asked.start);
    assert.equal(words.askedWords(asked, DAVE), 'Bob and Carol aren’t free then');
    assert.equal(words.quietWords(asked, asked.start, DAVE, CHICAGO), '21:00 for Carol · 02:00 Thu for Bob');
    assert.equal(words.betterWords(asked.better, DAVE, CHICAGO, at('2026-10-03T12:00:00Z')), 'Tue 18:30 · Everyone’s free');
    assert.equal(words.betterWords(asked.better, DAVE, CHICAGO, at('2026-10-05T12:00:00Z')), 'Tomorrow 18:30 · Everyone’s free');
    assert.equal(words.betterWords(asked.better, DAVE, CHICAGO, at('2026-10-06T12:00:00Z')), 'Today 18:30 · Everyone’s free');

    assert.equal(words.askedOf(view, view.asked.start + 300000), null, 'an answer about another time says nothing');
    assert.equal(words.askedOf(null, 0), null);
    assert.equal(words.askedOf({...view, people: view.people.slice(0, 1)}, view.asked.start), null, 'one person’s hours are nobody to be free with');
});

await check('nobody to find a time with, and no time to be found', () => {
    const bob = {userId: 'u-bob', who: 'Bob'};
    const none = [{date: '2026-10-05'}, {date: '2026-10-06'}];
    assert.equal(words.insteadWords({people: [], days: none}, 'u-dave'), 'Add your work hours to see when everyone’s free.');
    assert.equal(words.insteadWords({people: [{userId: 'u-dave', who: 'Dave'}], days: none}, 'u-dave'), 'Only you have added your hours so far.');
    assert.equal(words.insteadWords({people: [bob], days: none}, 'u-dave'), 'Only Bob has added their hours so far.');
    assert.equal(words.insteadWords({people: [bob, {userId: 'u-dave', who: 'Dave'}], days: none}, 'u-dave'), 'No time in the next two weeks suits enough people.');
    assert.equal(words.insteadWords(view, 'uid-dave'), '');
});

// ---- The calendar ----

await check('a cell: everybody, some of them, nobody, and what it is called', () => {
    assert.equal(words.cellState(dayOf('2026-10-05')), 'all');
    assert.equal(words.cellState(dayOf('2026-10-07')), 'some');
    assert.equal(words.cellState({date: '2026-10-07'}), 'none');

    assert.equal(words.cellName(dayOf('2026-10-05'), DAVE, CHICAGO), 'Monday 5 October, 17:30, everyone’s free');
    assert.equal(words.cellName(dayOf('2026-10-07'), DAVE, CHICAGO), 'Wednesday 7 October, 22:00, all but Bob');
    assert.equal(words.cellName({date: '2026-10-07'}, DAVE, CHICAGO), 'Wednesday 7 October, no good time');
    assert.equal(words.cellName({date: '2026-10-07'}, DAVE, 'Pacific/Kiritimati'), 'Wednesday 7 October, no good time', 'a day is the same day in every zone');
});

await check('the day chosen: the one asked for, or the server’s, or the first there is', () => {
    const gap = {...view, days: view.days.map((day) => (day.date === '2026-10-08' ? {date: day.date} : day))};
    assert.equal(words.chosenDay(gap, '').date, view.pick);
    assert.equal(words.chosenDay(gap, '2026-10-07').date, '2026-10-07');
    assert.equal(words.chosenDay(gap, '2026-10-08').date, view.pick, 'no good time that day');
    assert.equal(words.chosenDay(gap, '2027-01-01').date, view.pick, 'further off than the calendar');
    assert.equal(words.chosenDay({...gap, pick: undefined, days: gap.days.slice(3)}, '').date, '2026-10-09');
    assert.equal(words.chosenDay({people: [], days: [{date: '2026-10-05'}]}, ''), undefined);
});

await check('the arrow keys, in two rows of seven, never off the ends', () => {
    const go = (from, key) => words.stepCell(from, key, 14);
    assert.deepEqual([go(0, 'ArrowRight'), go(6, 'ArrowRight'), go(13, 'ArrowRight')], [1, 7, 13]);
    assert.deepEqual([go(7, 'ArrowLeft'), go(0, 'ArrowLeft')], [6, 0]);
    assert.deepEqual([go(3, 'ArrowDown'), go(10, 'ArrowDown'), go(10, 'ArrowUp'), go(3, 'ArrowUp')], [10, 10, 3, 3]);
    assert.deepEqual([go(3, 'Home'), go(3, 'End'), go(9, 'Home'), go(9, 'End')], [0, 6, 7, 13]);
});

// ---- The hours ----

const saved = fixture('hours.json');
const unset = fixture('hours-none.json');

await check('the editor opens with what is saved, or a working week nobody has saved yet', () => {
    const first = hours.draftOf(unset, 'Europe/London');
    assert.deepEqual(first, {zone: 'Europe/London', shifts: [{days: [1, 2, 3, 4, 5], from: '09:00', to: '17:00'}], off: []});
    assert.equal(hours.maySave(unset, first), true, 'it is not saved, so it can be');

    const draft = hours.draftOf(saved, 'Europe/London');
    assert.equal(draft.zone, 'America/Chicago', 'their own zone, wherever they are now');
    assert.equal(hours.changedFrom(saved, draft), false);
    assert.equal(hours.maySave(saved, draft), false, 'nothing to save');

    const {set: _set, savedAt: _savedAt, ...sent} = saved;
    assert.deepEqual(hours.bodyOf(draft), sent, 'what is sent is what the contract takes');
});

await check('days on and off, in order, and Save waits for a block with none', () => {
    const draft = hours.draftOf(saved, CHICAGO);
    const [week, night] = draft.shifts;
    assert.deepEqual(hours.withDay(week, 0).days, [0, 1, 2, 3, 4, 5]);
    assert.deepEqual(hours.withDay(week, 3).days, [1, 2, 4, 5]);
    assert.equal(hours.changedFrom(saved, {...draft, shifts: [hours.withDay(hours.withDay(week, 3), 3), night]}), false, 'off and on again is no change');

    const bare = {...draft, shifts: [week, hours.withDay(night, 6)]};
    assert.equal(hours.changedFrom(saved, bare), true);
    assert.equal(hours.maySave(saved, bare), false);
    assert.equal(hours.maySave(saved, {...draft, shifts: []}), true, 'no fixed hours is an answer');

    assert.equal(hours.endsNextDay(week), false);
    assert.equal(hours.endsNextDay(night), true);
    assert.equal(hours.endsNextDay({days: [1], from: '08:00', to: '08:00'}), true, 'the same time twice is 24 hours');

    assert.deepEqual(hours.anotherShift(draft.shifts).days, [0], 'the days no other block has');
    assert.deepEqual(hours.anotherShift([]).days, [1, 2, 3, 4, 5]);
    assert.deepEqual(hours.weekOrder(1), [1, 2, 3, 4, 5, 6, 0]);
    assert.deepEqual(hours.weekOrder(0), [0, 1, 2, 3, 4, 5, 6]);
});

await check('a holiday: tomorrow, moved, bounded, read, and sent with its zone only where it is another', () => {
    const now = at('2026-10-07T17:10:00Z');
    const off = hours.newHoliday(now, 'Europe/London');
    assert.deepEqual(off, {first: '2026-10-08', last: '2026-10-08', away: false});
    assert.equal(hours.newHoliday(now, 'Asia/Tokyo').first, '2026-10-09', 'tomorrow where they are');

    assert.equal(hours.holidayDates(off), '8 Oct');
    assert.equal(hours.holidayDates(saved.off[1]), '24 Dec – 2 Jan');

    assert.deepEqual(hours.withFirst({...off, last: '2026-10-12'}, '2026-10-10'), {first: '2026-10-10', last: '2026-10-12', away: false});
    assert.deepEqual(hours.withFirst({...off, last: '2026-10-12'}, '2026-11-01'), {first: '2026-11-01', last: '2026-11-01', away: false});
    assert.deepEqual(hours.holidayBounds(off, 'first', now, 'Europe/London').from, '2026-10-07');
    assert.deepEqual(hours.holidayBounds({...off, first: '2026-10-01'}, 'first', now, 'Europe/London').from, '2026-10-01', 'one already begun may stay as it is');
    assert.deepEqual(hours.holidayBounds(off, 'last', now, 'Europe/London'), {from: '2026-10-08', to: '2027-10-08'}, 'a year at most');

    const body = hours.bodyOf({zone: 'Europe/London', shifts: [], off: [{...off, zone: 'Europe/London'}, {...off, zone: 'Asia/Tokyo'}]});
    assert.deepEqual(body.off.map((item) => item.zone), [undefined, 'Asia/Tokyo']);
    assert.equal('zone' in body.off[0], false);

    const draft = hours.draftOf(saved, CHICAGO);
    assert.equal(hours.changedFrom(saved, {...draft, off: draft.off.slice().reverse()}), false, 'the server puts them in order');
    assert.equal(hours.changedFrom(saved, {...draft, off: [{...draft.off[0], away: true}, draft.off[1]]}), true);
});

await check('time zones: the device’s first, the names people look for, and a search by any word', () => {
    const known = ['America/Argentina/Buenos_Aires', 'America/New_York', 'Asia/Calcutta', 'Asia/Tokyo', 'Europe/London', 'America/Sao_Paulo', 'Australia/Sydney', 'America/North_Dakota/New_Salem'];
    const list = hours.zoneList(known, 'Europe/London');
    assert.deepEqual(list, ['Europe/London', 'America/Argentina/Buenos_Aires', 'Asia/Calcutta', 'America/North_Dakota/New_Salem', 'America/New_York', 'America/Sao_Paulo', 'Australia/Sydney', 'Asia/Tokyo', 'UTC']);
    assert.equal(hours.zoneList(known, 'Asia/Kolkata').filter((zone) => hours.sameZone(zone, 'Asia/Kolkata')).length, 1, 'one place, once');

    assert.deepEqual(hours.zoneWords('Asia/Calcutta'), {city: 'Kolkata', region: 'Asia'});
    assert.deepEqual(hours.zoneWords('America/Argentina/Buenos_Aires'), {city: 'Buenos Aires', region: 'America/Argentina'});
    assert.deepEqual(hours.zoneWords('UTC'), {city: 'UTC', region: ''});

    assert.deepEqual(hours.searchZones(list, 'new'), ['America/North_Dakota/New_Salem', 'America/New_York']);
    assert.deepEqual(hours.searchZones(list, 'new y'), ['America/New_York']);
    assert.deepEqual(hours.searchZones(list, 'calcutta'), ['Asia/Calcutta']);
    assert.deepEqual(hours.searchZones(list, 'Kolkata'), ['Asia/Calcutta']);
    assert.deepEqual(hours.searchZones(list, 'são'), ['America/Sao_Paulo']);
    assert.deepEqual(hours.searchZones(list, 'asia'), ['Asia/Calcutta', 'Asia/Tokyo']);
    assert.deepEqual(hours.searchZones(list, '  '), list);
    assert.deepEqual(hours.searchZones(list, 'atlantis'), []);
});

// ---- The store ----

// The server, as each check plays it: a question waits until it is answered,
// and the clock is this file's own.
const world = {asked: [], timers: new Map(), next: 1};
globalThis.villanetFreeWorld = world;
globalThis.window = {
    setTimeout: (run, ms) => {
        world.timers.set(world.next, {run, ms});

        return world.next++;
    },
    clearTimeout: (id) => world.timers.delete(id),
};
const store = await loadWith('freeTimes.ts', {
    './time': time,
    './client': `
        export class RequestError extends Error {
            constructor(message, status) { super(message); this.status = status; }
        }
        globalThis.villanetFreeWorld.RequestError = RequestError;
        export const fetchFreeTimes = (zone, at, plan) => new Promise((resolve, reject) => {
            globalThis.villanetFreeWorld.asked.push({zone, at, plan, resolve, reject});
        });
    `,
});
const settled = () => new Promise((resolve) => setImmediate(resolve));
const rested = () => {
    const due = Array.from(world.timers.values());
    world.timers.clear();
    due.forEach(({run}) => run());

    return due.map(({ms}) => ms);
};

// Today's two weeks, so that an opening keeps them.
const today = dateOf(Date.now(), undefined);
const answer = (more = {}) => ({people: view.people, days: [{date: today}], ...more});

await check('opening asks at once, with the time in the form and the plan it would move', async () => {
    void store.openFreeTimes(1000, 'plan-1');
    assert.equal(world.asked.length, 1);
    assert.deepEqual([world.asked[0].at, world.asked[0].plan], [1000, 'plan-1']);
    assert.equal(world.asked[0].zone, new RealFormat().resolvedOptions().timeZone);
    assert.equal(store.getFreeTimes(), null, 'nothing until it is answered');

    world.asked[0].resolve(answer());
    await settled();
    assert.equal(store.getFreeTimes().people.length, 3);
});

await check('a time is asked about once it has rested, and only the last one', async () => {
    world.asked.length = 0;
    store.askFreeTimes(2000);
    store.askFreeTimes(3000);
    store.askFreeTimes(4000, 'plan-1');
    assert.equal(world.asked.length, 0);
    assert.deepEqual(rested(), [store.FREE_REST_MS]);
    assert.equal(store.FREE_REST_MS, 300);
    assert.deepEqual(world.asked.map((question) => question.at), [4000]);
});

await check('an answer about a time no longer chosen is dropped, whenever it comes', async () => {
    const [late] = world.asked;
    store.askFreeTimes(5000);
    late.resolve(answer({asked: {start: 4000, out: []}}));
    await settled();
    assert.equal(store.getFreeTimes().asked, undefined, 'another time is chosen already');

    rested();
    const [, first] = world.asked;
    void store.readFreeTimes();
    const [,, second] = world.asked;
    assert.equal(second.at, 5000, 'hours that moved are read with the time as it stands');
    second.resolve(answer({asked: {start: 5000, out: ['uid-bob']}}));
    await settled();
    first.resolve(answer({asked: {start: 5000, out: []}}));
    await settled();
    assert.deepEqual(store.getFreeTimes().asked.out, ['uid-bob'], 'the newest question’s answer wins');
});

await check('a read that fails leaves what is there, and a refusal for access empties it', async () => {
    const held = store.getFreeTimes();
    world.asked.length = 0;
    void store.readFreeTimes();
    world.asked[0].reject(new world.RequestError('The free times could not be worked out just now.', 503));
    await settled();
    assert.equal(store.getFreeTimes(), held);

    void store.readFreeTimes();
    world.asked[1].reject(new world.RequestError('Link your stream first.', 403));
    await settled();
    assert.equal(store.getFreeTimes(), null);
});

await check('closed, it takes nothing more; opened again, it has its days and no word on another time; signed out, nothing', async () => {
    world.asked.length = 0;
    void store.openFreeTimes(6000);
    world.asked[0].resolve(answer({asked: {start: 6000, out: []}}));
    await settled();

    store.askFreeTimes(7000);
    store.closeFreeTimes();
    assert.deepEqual(rested(), [], 'nothing is asked after it has closed');

    let told = 0;
    const stop = store.onFreeTimes(() => told++);
    void store.openFreeTimes(8000);
    assert.equal(store.getFreeTimes().days[0].date, today);
    assert.equal(store.getFreeTimes().asked, undefined);
    assert.ok(told > 0);

    const [, pending] = world.asked;
    store.clearFreeTimes();
    assert.equal(store.getFreeTimes(), null);
    pending.resolve(answer());
    await settled();
    assert.equal(store.getFreeTimes(), null, 'the answer to somebody who has left is nobody’s');
    stop();

    // Yesterday's two weeks are not shown while today's are on their way.
    void store.openFreeTimes(9000);
    world.asked[2].resolve(answer({days: [{date: '2020-01-01'}]}));
    await settled();
    void store.openFreeTimes(9000);
    assert.equal(store.getFreeTimes(), null);
});

// ---- The rest of the panel ----

await check('the snapshot says whether there is any of it, and it is gone with whoever was reading', () => {
    for (const name of ['snapshot.json', 'snapshot-quiet.json', 'snapshot-levels.json']) {
        assert.equal(typeof fixture(name).freeTimes.version, 'string', name);
    }

    const index = sourceOf('src/index.tsx');
    assert.equal(index.match(/clearFreeTimes\(\);/g).length, 2, 'on signing out, and as the plugin stops');
    assert.match(sourceOf('src/components/Sidebar.tsx'), /mayJoinPlans\(access, reader\) \? freeNews\(/, 'only for whoever may join plans');
});

await check('the lab answers every call the panel makes', () => {
    const client = sourceOf('src/client.ts');
    const lab = sourceOf('lab/mocks/client.ts');
    for (const name of ['fetchFreeTimes', 'fetchMyHours', 'saveMyHours', 'removeMyHours']) {
        assert.match(client, new RegExp(`export const ${name} =`));
        assert.match(lab, new RegExp(`export const ${name} =`), `the lab's client has ${name}`);
    }
});

console.log(`check-free-times: ${checks} checks passed`);
