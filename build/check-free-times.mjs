// When everyone's free, and the hours behind it, in the panel, checked
// without a browser (contract/README.md, "Work hours and free times"): that
// the contract's words are said to the letter, with its own fixture and with
// the cases the fixture has no room for; which day of the calendar is which,
// and where the arrow keys go; that a week of free times and the hours the
// server keeps are two sides of one thing, by every case of the contract's
// free-weeks.json; what the editor starts with, changes and sends; when the
// server is asked, whose answer is taken, and what is left when it gives
// none; and how the editor, its clock and its list are drawn.
//
// webapp/src/freeWeek.ts imports nothing, freeTimesLogic.ts only time.ts and
// hoursLogic.ts only those two, so they are transpiled with the project's own
// TypeScript, imported from a data URL and run here, as check-people.mjs does
// with planLogic.ts; freeTimes.ts, the store, is handed a stand-in for the
// server as well. The
// components are drawn to HTML with the panel's own React, as
// check-announce.mjs draws its editor. Run from the project root (make
// check-webapp).

import assert from 'node:assert/strict';
import {existsSync, readFileSync} from 'node:fs';
import {createRequire} from 'node:module';
import {posix} from 'node:path';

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
        compilerOptions: {module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2020, jsx: ts.JsxEmit.React},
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
const freeWeek = transpile('freeWeek.ts');
const week = await import(dataURL(freeWeek));
const hours = await loadWith('hoursLogic.ts', {'./freeWeek': freeWeek, './time': time});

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

await check('whose times they are: up to three by name, the reader last, and nobody until there are two', () => {
    const days = [{date: '2026-10-05', best: {start: 0, from: 0, to: 0, out: []}}, {date: '2026-10-06'}];
    const say = (...names) => words.countingWords({...crewOf(names), days}, 'u-dave');
    assert.equal(say(), '');
    assert.equal(say('Dave'), '');
    assert.equal(say('Bob', 'Dave'), 'The best time each day for Bob and you');
    assert.equal(say('Bob', 'Carol', 'Dave'), 'The best time each day for Bob, Carol and you');
    assert.equal(say('Bob', 'Carol', 'Erin'), 'The best time each day for Bob, Carol and Erin', 'the reader has added nothing');
    assert.equal(say('Bob', 'Carol', 'Dave', 'Erin'), 'The best time each day for 4 people');
    assert.equal(words.countingWords(view, 'uid-dave'), 'The best time each day for Bob, Carol and you');
    assert.equal(words.countingWords({...crewOf(['Bob', 'Dave']), days: days.slice(1)}, 'u-dave'), 'Added so far: Bob and you', 'no best to speak of');
});

await check('nobody to find a time with, and no time to be found', () => {
    const bob = {userId: 'u-bob', who: 'Bob'};
    const none = [{date: '2026-10-05'}, {date: '2026-10-06'}];
    assert.equal(words.insteadWords({people: [], days: none}, 'u-dave'), 'Nobody has added their free times yet.');
    assert.equal(words.insteadWords({people: [{userId: 'u-dave', who: 'Dave'}], days: none}, 'u-dave'), 'Only you have added your free times so far.');
    assert.equal(words.insteadWords({people: [bob], days: none}, 'u-dave'), 'Only Bob has added free times so far.');
    assert.equal(words.insteadWords({people: [bob, {userId: 'u-dave', who: 'Dave'}], days: none}, 'u-dave'), 'No time in the next two weeks suits enough people.');
    assert.equal(words.insteadWords(view, 'uid-dave'), '');

    // Over the button that asks for the reader's own.
    assert.equal(words.notCounted({people: [], days: none}, 'u-dave'), 'Nobody has added their free times yet.');
    assert.equal(words.notCounted({people: [bob], days: none}, 'u-dave'), 'Only Bob has added free times so far.');
    assert.equal(words.notCounted({people: [bob, {userId: 'u-erin', who: 'Erin'}], days: none}, 'u-dave'), 'You’re not counted yet.');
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

await check('a best that has begun is nothing to offer', () => {
    const {best} = dayOf('2026-10-05');
    assert.equal(words.bestPassed(view, best.start - 1), false);
    assert.equal(words.bestPassed(view, best.start), true);
    assert.equal(words.bestPassed({...view, days: [{date: '2026-10-05'}]}, best.start), false);
    assert.equal(words.bestPassed(null, best.start), false);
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

const DAYS = [0, 1, 2, 3, 4, 5, 6];
const NEVER = [{days: DAYS, from: '02:00', to: '02:00'}];
const EVENINGS = [{day: 1, part: 'evening'}, {day: 3, part: 'evening'}];
const weeks = fixture('free-weeks.json');
const partSays = ({state, since, until}) => (state === 'some' ? (since && `from ${since}`) || (until && `until ${until}`) || 'partly' : state);

await check('the week of the contract: its parts, what each says, its exact times and what is saved', () => {
    assert.deepEqual(Object.fromEntries(week.PARTS.map((part) => [part, week.partTimes(part)])), weeks.parts);
    assert.ok(weeks.weeks.length > 0);
    for (const {what, shifts, week: said, times, saved: kept} of weeks.weeks) {
        const read = week.weekOf(shifts);
        assert.deepEqual(Object.fromEntries(DAYS.map((day) => [day, week.PARTS.map((part) => partSays(week.cellOf(read, day, part)))])), said, what);
        assert.deepEqual(week.timesOf(read), times, what);
        assert.deepEqual(week.hoursOf(read), kept, what);
        assert.deepEqual(week.hoursOf(week.weekOf(kept)), kept, `${what}: saved and read again, it stays`);
        assert.deepEqual(week.timesOf(week.weekOfTimes(times)), times, `${what}: and so do the exact times`);
        assert.ok(week.sameWeek(read, week.weekOf(kept)), what);
    }
});

await check('the presses of the contract, as the editor takes them', () => {
    assert.ok(weeks.presses.length > 0);
    for (const {what, shifts, presses, saved: kept} of weeks.presses) {
        const draft = presses.reduce((was, cells) => hours.pressed(was, cells.map(([day, part]) => ({day, part}))), {zone: 'Europe/London', shifts, off: []});
        assert.deepEqual(draft.shifts, kept, what);
        assert.ok(draft.shifts.length <= hours.MOST_SHIFTS, what);
    }
});

await check('how much of a part is free, for it to be filled that far', () => {
    const read = week.weekOf([{days: [1], from: '09:00', to: '15:00'}]);
    assert.deepEqual(week.cellOf(read, 1, 'morning'), {state: 'some', spans: [[0, 0.5]], until: '09:00'});
    assert.deepEqual(week.cellOf(read, 1, 'afternoon'), {state: 'some', spans: [[0.5, 1]], since: '15:00'});
    assert.deepEqual(week.cellOf(read, 1, 'evening'), {state: 'all', spans: [[0, 1]]});
    assert.deepEqual(week.cellOf(week.weekOf(NEVER), 1, 'evening'), {state: 'none', spans: []});
});

await check('exact times come back as they were typed, a whole day and a night through included', () => {
    for (const typed of [
        [{days: [6], from: '00:00', to: '00:00'}],
        [{days: [0, 6], from: '00:00', to: '00:00'}],
        [{days: [6], from: '00:00', to: '23:00'}],
        [{days: [1, 2, 3, 4, 5], from: '18:00', to: '22:00'}, {days: [0, 6], from: '00:00', to: '00:00'}],
        [{days: [5, 6], from: '22:00', to: '07:00'}],
        [{days: [0, 1, 2, 3, 4, 5, 6], from: '20:00', to: '00:00'}],
    ]) {
        assert.deepEqual(week.timesOf(week.weekOfTimes(typed)), typed);
    }
    assert.deepEqual(week.timesOf(week.weekOf([])), [{days: [0, 1, 2, 3, 4, 5, 6], from: '06:00', to: '02:00'}], 'free all week, which nobody typed');
});

await check('any week pressed together is never more rows than the server takes', () => {
    // Every pattern a day can have, all seven days different.
    for (let first = 0; first < 8; first++) {
        let draft = {zone: 'UTC', shifts: NEVER, off: []};
        DAYS.forEach((day) => week.PARTS.forEach((part, index) => {
            if (((first + day) >> index) & 1) {
                draft = hours.pressed(draft, [{day, part}]);
            }
        }));
        assert.ok(draft.shifts.length <= hours.MOST_SHIFTS, `${first}: ${draft.shifts.length}`);
    }
});

await check('the editor opens with what is saved, or with nothing chosen, which cannot be saved', () => {
    const first = hours.draftOf(unset, 'Europe/London');
    assert.deepEqual(first, {zone: 'Europe/London', shifts: NEVER, off: []});
    assert.equal(hours.changedFrom(first, first), false, 'leaving it as it is loses nothing');
    assert.equal(hours.needs(first), 'Pick at least one time you’re free.');
    assert.equal(hours.maySave(unset, first, first), false);

    const pressed = hours.pressed(first, [{day: 1, part: 'evening'}]);
    assert.equal(hours.needs(pressed), '');
    assert.equal(hours.changedFrom(first, pressed), true);
    assert.equal(hours.maySave(unset, first, pressed), true);
    assert.equal(hours.changedFrom(first, hours.pressed(pressed, [{day: 1, part: 'evening'}])), false, 'pressed and taken back is no change');

    const draft = hours.draftOf(saved, 'Europe/London');
    assert.equal(draft.zone, 'America/Chicago', 'their own zone, wherever they are now');
    assert.equal(hours.changedFrom(draft, draft), false);
    assert.equal(hours.maySave(saved, draft, draft), false, 'nothing to save');

    const {set: _set, savedAt: _savedAt, ...sent} = saved;
    assert.deepEqual(hours.bodyOf(draft), sent, 'what is sent is what the contract takes');
});

await check('the same free minutes are no change, however the hours are written', () => {
    const draft = hours.draftOf(saved, CHICAGO);
    const split = {...draft, shifts: [{days: [1, 2, 3, 4, 5], from: '09:00', to: '12:00'}, {days: [1, 2, 3, 4, 5], from: '11:30', to: '17:00'}, draft.shifts[1]]};
    assert.equal(hours.changedFrom(draft, split), false);
    assert.equal(hours.changedFrom(draft, {...draft, shifts: [draft.shifts[1], draft.shifts[0]]}), false);
    assert.equal(hours.changedFrom(draft, {...draft, zone: 'Europe/London'}), true);
});

await check('exact times are when they are free, open with the week as it is, and Save waits for a day', () => {
    const draft = hours.pressed(hours.draftOf(unset, 'Europe/London'), EVENINGS);
    const exact = hours.withExact(draft);
    assert.deepEqual(exact.exact, [{days: [1, 3], from: '18:00', to: '02:00'}]);
    assert.equal(hours.changedFrom(draft, exact), false, 'looking changes nothing');
    assert.deepEqual('exact' in hours.bodyOf(exact), false);

    const [evening] = exact.exact;
    const later = hours.withRows(exact, [{...evening, from: '19:30', to: '23:00'}]);
    assert.deepEqual(later.shifts, [
        {days: [1, 3], from: '02:00', to: '19:30'},
        {days: [1, 3], from: '23:00', to: '02:00'},
        {days: [0, 2, 4, 5, 6], from: '02:00', to: '02:00'},
    ]);
    assert.equal(partSays(week.cellOf(hours.weekIn(hours.withoutExact(later)), 1, 'evening')), 'partly', 'and the week shows it');

    const another = hours.withRows(exact, exact.exact.concat(hours.anotherRow()));
    assert.deepEqual(another.exact[1], {days: [], from: '18:00', to: '23:00'});
    assert.equal(hours.needs(another), 'Choose at least one day for each of your times.');
    assert.equal(hours.maySave(unset, draft, another), false);
    assert.equal(hours.needs(hours.withRows(exact, [evening, hours.withDay(hours.anotherRow(), 6)])), '');

    const empty = hours.draftOf(unset, 'Europe/London');
    assert.deepEqual(hours.withExact(empty).exact, [hours.anotherRow()], 'nothing chosen yet: one row to fill in');
    assert.equal(hours.changedFrom(empty, hours.withExact(empty)), false);
    assert.equal(hours.changedFrom(empty, hours.withRows(empty, [{...hours.anotherRow(), to: '22:00'}])), true, 'times that only want a day are not thrown away without a word');

    // Fifteen different times are more than the server keeps.
    const many = hours.withRows(exact, DAYS.flatMap((day) => [0, 1].map((half) => ({days: [day], from: `0${7 + half}:${10 + day}`, to: `0${7 + half}:${30 + day}`}))));
    assert.ok(many.shifts.length > hours.MOST_SHIFTS);
    assert.equal(hours.needs(many), 'That’s more different times than there’s room for. Use the same times on more days.');
});

await check('days on and off, in order, and a time on the day after', () => {
    const [work, night] = saved.shifts;
    assert.deepEqual(hours.withDay(work, 0).days, [0, 1, 2, 3, 4, 5]);
    assert.deepEqual(hours.withDay(work, 3).days, [1, 2, 4, 5]);
    assert.equal(hours.endsNextDay(work), false);
    assert.equal(hours.endsNextDay(night), true);
    assert.equal(hours.endsNextDay({days: [1], from: '08:00', to: '08:00'}), true, 'the same time twice is 24 hours');
    assert.deepEqual(hours.weekOrder(1), [1, 2, 3, 4, 5, 6, 0]);
    assert.deepEqual(hours.weekOrder(0), [0, 1, 2, 3, 4, 5, 6]);
});

await check('a holiday: tomorrow, moved, bounded, read, and sent with its zone only where it is another', () => {
    const now = at('2026-10-07T17:10:00Z');
    const off = hours.newHoliday(now, 'Europe/London');
    assert.deepEqual(off, {first: '2026-10-08', last: '2026-10-08', away: true}, 'away, which is what most holidays are');
    assert.equal(hours.newHoliday(now, 'Asia/Tokyo').first, '2026-10-09', 'tomorrow where they are');

    assert.equal(hours.holidayDates(off), '8 Oct');
    assert.equal(hours.holidayDates(saved.off[1]), '24 Dec – 2 Jan');

    assert.deepEqual(hours.withFirst({...off, last: '2026-10-12'}, '2026-10-10'), {first: '2026-10-10', last: '2026-10-12', away: true});
    assert.deepEqual(hours.withFirst({...off, last: '2026-10-12'}, '2026-11-01'), {first: '2026-11-01', last: '2026-11-01', away: true});
    assert.deepEqual(hours.holidayBounds(off, 'first', now, 'Europe/London').from, '2026-10-07');
    assert.deepEqual(hours.holidayBounds({...off, first: '2026-10-01'}, 'first', now, 'Europe/London').from, '2026-10-01', 'one already begun may stay as it is');
    assert.deepEqual(hours.holidayBounds(off, 'last', now, 'Europe/London'), {from: '2026-10-08', to: '2027-10-08'}, 'a year at most');

    const body = hours.bodyOf({zone: 'Europe/London', shifts: [], off: [{...off, away: false, zone: 'Europe/London'}, {...off, away: false, zone: 'Asia/Tokyo'}]});
    assert.deepEqual(body.off.map((item) => item.zone), [undefined, 'Asia/Tokyo']);
    assert.equal('zone' in body.off[0], false);

    const draft = hours.draftOf(saved, CHICAGO);
    const [work, away, tokyo] = draft.off;
    assert.equal(hours.changedFrom(draft, {...draft, off: draft.off.slice().reverse()}), false, 'the server puts them in order');
    assert.equal(hours.changedFrom(draft, {...draft, off: [{...work, away: true}, away, tokyo]}), true);
});

await check('a holiday away has no time zone, and keeps the one chosen while it was free', () => {
    const draft = hours.draftOf(saved, CHICAGO);
    const [work, away, tokyo] = draft.off;
    assert.equal(hours.elsewhere(tokyo, CHICAGO), true);

    const gone = {...tokyo, away: true};
    assert.equal(gone.zone, 'Asia/Tokyo', 'what Free comes back to');
    assert.equal(hours.elsewhere(gone, CHICAGO), false);
    assert.deepEqual(hours.bodyOf({...draft, off: [gone]}).off, [{first: tokyo.first, last: tokyo.last, away: true}]);
    assert.equal(hours.changedFrom({...draft, off: [work, {...away, zone: 'Asia/Tokyo'}, tokyo]}, draft), false, 'compared as it would be sent');

    const evening = at('2026-10-07T20:00:00Z');
    assert.equal(hours.holidayBounds(tokyo, 'first', evening, CHICAGO).from, '2026-10-08', 'today is Tokyo’s');
    assert.equal(hours.holidayBounds(gone, 'first', evening, CHICAGO).from, '2026-10-07', 'today is that of the hours');
});

await check('time zones: the device’s first, the names people look for, and a search by any word', () => {
    const known = ['America/Argentina/Buenos_Aires', 'America/New_York', 'Asia/Calcutta', 'Asia/Tokyo', 'Europe/London', 'America/Sao_Paulo', 'Australia/Sydney', 'America/North_Dakota/New_Salem'];
    const list = hours.zoneList(known, 'Europe/London');
    assert.deepEqual(list, ['Europe/London', 'America/Argentina/Buenos_Aires', 'Asia/Calcutta', 'America/North_Dakota/New_Salem', 'America/New_York', 'America/Sao_Paulo', 'Australia/Sydney', 'Asia/Tokyo', 'UTC']);
    assert.equal(hours.zoneList(known, 'Asia/Kolkata').filter((zone) => hours.sameZone(zone, 'Asia/Kolkata')).length, 1, 'one place, once');

    assert.deepEqual(hours.zoneWords('Asia/Calcutta'), {city: 'Kolkata', region: 'Asia'});
    assert.deepEqual(hours.zoneWords('America/Argentina/Buenos_Aires'), {city: 'Buenos Aires', region: 'America/Argentina'});
    assert.deepEqual(hours.zoneWords('UTC'), {city: 'UTC', region: ''});
    assert.equal(hours.sameZone('America/Indianapolis', 'America/Indiana/Indianapolis'), true, 'the browser’s name, and a phone’s');
    assert.equal(hours.sameZone('America/Indianapolis', 'America/Indiana/Knox'), false);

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

await check('why there is nothing is kept, in the server’s words, until there is an answer', async () => {
    assert.equal(store.getFreeFailure(), 'Link your stream first.');

    let told = 0;
    const stop = store.onFreeTimes(() => told++);
    world.asked.length = 0;
    void store.openFreeTimes();
    assert.equal(store.getFreeFailure(), '', 'an opening is a new question');
    world.asked[0].reject(new world.RequestError('The free times could not be worked out just now.', 503));
    await settled();
    assert.deepEqual([store.getFreeTimes(), store.getFreeFailure()], [null, 'The free times could not be worked out just now.']);
    assert.equal(told, 2, 'whoever shows it hears of both');

    void store.readFreeTimes();
    world.asked[1].resolve(answer());
    await settled();
    assert.equal(store.getFreeFailure(), '');
    assert.equal(store.getFreeTimes().people.length, 3);
    stop();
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

// ---- As it is drawn ----

// A component with everything it imports, but for what is stood in for here:
// the server, which a drawing never asks.
const react = new URL('../webapp/node_modules/react/index.js', import.meta.url).href;
const {renderToStaticMarkup} = createRequire(import.meta.url)('../webapp/node_modules/react-dom/server');
const React = (await import(react)).default;
const built = new Map([['client.ts', dataURL('export const removeMyHours = null, saveMyHours = null;')]]);
function componentURL(file) {
    if (!built.has(file)) {
        built.set(file, dataURL(transpile(file).replace(/from 'react'/, `from '${react}'`).replace(/from '(\.[^']*)'/g, (_, path) => {
            const found = posix.join(posix.dirname(file), path);

            return `from '${componentURL(['.ts', '.tsx'].map((end) => found + end).find((name) => existsSync(new URL(`../webapp/src/${name}`, import.meta.url))))}'`;
        })));
    }

    return built.get(file);
}
const load = (name) => import(componentURL(`components/${name}.tsx`));
const {HoursEditor, HOURS_ASK, HOURS_NOTE} = await load('HoursEditor');
const {cellWords} = await load('FreeWeek');
const {ZonePicker} = await load('ZonePicker');
const {WhenPicker} = await load('WhenPicker');
const {FreeAdd, FreeCalendar, HoursButton} = await load('FreeTimes');
const draw = (component, props) => renderToStaticMarkup(React.createElement(component, props));
const drawHours = (more = {}) => draw(HoursEditor, {id: 'sheet', saved: {...saved, ...more}, held: {current: ''}, onSaved: () => {}});

// What is read of a drawing: its words, without the marks.
const textOf = (html) => html.replace(/<[^>]+>/g, ' ').replace(/&#x27;/g, '\'').replace(/\s+/g, ' ').trim();

await check('the words round the week are the contract’s', () => {
    const contract = read('contract/README.md').split('\n').filter((line) => line.startsWith('| ')).join('\n');
    const editor = sourceOf('src/components/HoursEditor.tsx');
    const sheet = sourceOf('src/components/PlanSheet.tsx');
    const calendar = sourceOf('src/components/FreeTimes.tsx');
    for (const said of [HOURS_ASK, HOURS_NOTE, hours.NEEDS_TIMES, hours.NEEDS_DAYS, hours.TOO_MANY]) {
        assert.ok(contract.includes(`| ${said} |`), said);
    }
    for (const [source, ...said] of [
        [editor, 'Add other times', 'Set exact times', 'Back to the week', 'Going away?', 'Add a holiday', 'Holidays', 'Away', 'Free all day', 'Change', 'Remove my free times', 'Remove your free times?'],
        [sheet, 'Saved. You’re counted now.'],
        [calendar, 'Add your free times', 'Your free times', 'Everyone’s free', 'Some can’t', 'Pick a day to use its time'],
        [sourceOf('src/freeTimesLogic.ts'), 'You’re not counted yet.', 'Nobody has added their free times yet.', 'Only you have added your free times so far.', 'No time in the next two weeks suits enough people.'],
    ]) {
        said.forEach((line) => assert.ok(contract.includes(line) && source.includes(`'${line}'`), line));
    }
    assert.deepEqual([{state: 'all'}, {state: 'none'}, {state: 'some', until: '09:00'}, {state: 'some', since: '17:00'}, {state: 'some'}].map(cellWords),
        ['Free', '', 'until 09:00', 'from 17:00', 'Partly']);
    assert.ok(contract.includes('| Free · until 09:00 · from 17:00 · Partly |'));

    const html = draw(ZonePicker, {zones: [], chosen: '', now: 0, onPick: () => {}});
    const [, box, none] = html.match(/placeholder="([^"]+)".*<p class="vntv-zones-none">([^<]+)<\/p>/);
    assert.ok(contract.includes(`| ${box} · ${none} |`));
});

await check('nobody is asked when they work, or told that they are busy', () => {
    for (const file of ['components/FreeWeek.tsx', 'components/HoursEditor.tsx', 'components/FreeTimes.tsx', 'components/PlanSheet.tsx', 'components/ZonePicker.tsx', 'freeTimesLogic.ts', 'hoursLogic.ts']) {
        const said = Array.from(sourceOf(`src/${file}`).replace(/^\s*\/\/.*$/gm, '').matchAll(/'((?:[^'\n\\]|\\.)*)'|`([^`]*)`/g), ([, plain, filled]) => plain ?? filled);
        said.filter((line) => !line.includes('vntv-') && (line.includes(' ') || /^[A-Z]/.test(line))).forEach((line) => assert.doesNotMatch(line, /\bwork(ing)?\b|\bbusy\b|\bhours\b/i, `${file}: ${line}`));
    }
});

await check('the week as it is drawn: a row for every day, in words, each part a box to tick, one way in for Tab', () => {
    const html = drawHours();
    assert.match(html, /role="grid" aria-label="Pick when you’re usually free/);
    const boxes = Array.from(html.matchAll(/role="checkbox"[^>]*data-state="(\w+)" aria-checked="(\w+)" aria-label="([^"]+)"[^>]*>([^<]*)</g), ([, state, checked, name, said]) => [state, checked, name, said]);
    assert.equal(boxes.length, 21);
    // By name: which day comes first is this machine's to say.
    const boxOf = (day) => boxes.filter(([,, name]) => name.startsWith(day));
    assert.deepEqual(boxOf('Monday'), [
        ['some', 'mixed', 'Monday morning, until 09:00', 'until 09:00'],
        ['some', 'mixed', 'Monday afternoon, from 17:00', 'from 17:00'],
        ['all', 'true', 'Monday evening', 'Free'],
    ]);
    assert.deepEqual(boxOf('Saturday')[2], ['some', 'mixed', 'Saturday evening, until 22:00', 'until 22:00']);
    assert.deepEqual(Array.from(html.matchAll(/data-at="([^"]+)" tabindex="0"/g), ([, at]) => at), ['1 1']);

    // The names say what they are of, the hours included, and whether all of it is free already.
    for (const [name, all] of [['All of Monday', 'mixed'], ['All of Sunday', 'true'], ['Every morning, 6:00–12:00', 'mixed'], ['Every afternoon, 12:00–18:00', 'mixed'], ['Every evening, from 18:00', 'mixed']]) {
        assert.ok(html.includes(`aria-label="${name}" aria-pressed="${all}"`), name);
    }
    const evenings = drawHours({shifts: [{days: DAYS, from: '02:00', to: '18:00'}]});
    assert.ok(evenings.includes('aria-label="Every evening, from 18:00" aria-pressed="true"'));
    assert.ok(evenings.includes('aria-label="Every morning, 6:00–12:00" aria-pressed="false"'));

    const fresh = drawHours({...unset, off: []});
    assert.equal(fresh.match(/data-state="none" aria-checked="false"/g).length, 21, 'nothing is chosen for them');
    assert.match(fresh, /class="vntv-sheet-primary" disabled="" aria-describedby="sheet-missing"/);
    assert.match(fresh, /<p id="sheet-missing" class="vntv-hours-hint">Pick at least one time you’re free\.<\/p>/);
    assert.equal(fresh.includes('Remove my free times'), false, 'there is nothing to remove');
    assert.equal(html.includes('sheet-missing'), false);

    // Whoever has taken all of it back may still remove it.
    const none = drawHours({shifts: week.NEVER, off: []});
    assert.match(none, /<p id="sheet-missing" class="vntv-hours-hint">Pick at least one time/);
    assert.ok(none.includes('Remove my free times'));
});

await check('the days’ short names fit their column in every language', () => {
    assert.deepEqual(hours.shortDays('en-GB'), ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat']);
    assert.deepEqual(hours.shortDays('de'), ['So', 'Mo', 'Di', 'Mi', 'Do', 'Fr', 'Sa']);
    assert.deepEqual(hours.shortDays('pt-PT'), ['dom', 'seg', 'ter', 'qua', 'qui', 'sex', 'sáb'], 'not the whole word');
    for (const locale of ['ar', 'th', 'pl', 'hi', 'vi', 'sw', 'he']) {
        assert.ok(hours.shortDays(locale).every((name) => name.length <= 5), locale);
    }
});

await check('the editor: another time zone only for a holiday they are free on, and which clock it is all on', () => {
    const html = drawHours();
    assert.equal(html.match(/vntv-hours-dates"/g).length, 3);
    assert.deepEqual(Array.from(html.matchAll(/class="vntv-hours-where">([^<]+)</g), ([, said]) => said), ['Another time zone', 'in Tokyo']);
    const zone = new RealFormat().resolvedOptions().timeZone;
    assert.ok(textOf(html).includes(`These are Chicago times, and this device is in ${hours.zoneWords(zone).city}.`));
    assert.match(textOf(html), /In Chicago time, \d\d:\d\d now Change/);
    assert.equal(drawHours({zone}).includes('this device is in'), false);
});

await check('the way in: a line that says why over a button, for whoever is not counted', () => {
    const add = draw(FreeAdd, {view, me: 'uid-erin', children: React.createElement(HoursButton, {set: false, busy: false, onPress: () => {}})});
    assert.equal(textOf(add), 'You’re not counted yet. Add your free times');
    assert.match(add, /class="vntv-sheet-primary vntv-free-hours"/);
    assert.match(draw(HoursButton, {set: true, busy: false, onPress: () => {}}), /class="vntv-pill vntv-pill-muted vntv-free-hours"[^>]*>Your free times</);

    const alone = {people: [], days: [{date: '2026-10-05'}]};
    assert.equal(draw(FreeCalendar, {view: alone, me: 'uid-dave', asking: true}), '', 'the line over the button says it already');
    assert.equal(textOf(draw(FreeCalendar, {view: alone, me: 'uid-dave'})), 'Nobody has added their free times yet.');
});

await check('the clock has no 60 for a time a phone set, and a holiday’s months are never disabled', () => {
    const [from, to] = [new Date(2024, 0, 10).getTime(), new Date(2024, 0, 10, 23, 59).getTime()];
    const dial = (hour, minute) => draw(WhenPicker, {only: 'time', value: new Date(2024, 0, 10, hour, minute).getTime(), earliest: from, latest: to}).
        match(/aria-valuetext="([^"]+)"/)[1];
    assert.deepEqual([dial(17, 58), dial(23, 59), dial(9, 7), dial(9, 0)], ['17:55', '23:55', '09:05', '09:00']);

    const month = draw(WhenPicker, {only: 'day', value: from, earliest: from, latest: to});
    assert.match(month, /aria-label="Previous month" aria-disabled="true"/);
    assert.match(month, /aria-label="Next month" aria-disabled="true"/);
});

await check('the zone chosen is marked under either of its names', () => {
    const marked = (chosen, more = {}) => Array.from(draw(ZonePicker, {zones: ['Asia/Calcutta', 'Europe/Kiev'], chosen, now: 0, onPick: () => {}, ...more}).
        matchAll(/aria-selected="true"[^>]*><span class="vntv-zone-name">([^<]+)/g), ([, city]) => city);
    assert.deepEqual(marked('Asia/Kolkata'), ['Kolkata']);
    assert.deepEqual(marked('Asia/Calcutta'), ['Kolkata']);
    assert.deepEqual(marked('', {same: true}), ['Same as your free times']);
});

await check('a day says who is missing to whoever points at it, as to a screen reader', () => {
    const html = draw(FreeCalendar, {view, me: 'uid-dave'});
    const days = Array.from(html.matchAll(/class="vntv-free-day"[^>]*aria-label="([^"]+)" title="([^"]+)"/g));
    assert.equal(days.length, 14);
    days.forEach(([, label, title]) => assert.equal(title, label));
    assert.deepEqual(Array.from(html.matchAll(/class="vntv-free-name"[^>]*>([^<]+)</g), ([, name]) => name), ['Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat', 'Sun']);
    assert.match(textOf(html), /Everyone’s free Some can’t/);
    assert.equal(html.includes('Pick a day'), false, 'with no form there is nothing for a day to go into');
    assert.ok(draw(FreeCalendar, {view, me: 'uid-dave', at: 0, onTake: () => {}}).includes('Pick a day to use its time'));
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
