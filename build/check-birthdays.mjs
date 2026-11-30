// The birthday list's card in the System Console, checked without a browser:
// which rows the server skips and why, worked out in the browser from the
// list as typed by the same rules as the server's parseBirthdays, said in
// plain words that name no field; a row's kind, an account or a
// child, as its own state taken from the stored row; the parents field, which
// keeps what is typed and stores the names in it; and the complaint for a row
// that is neither, which waits until the page is saved; a row just added,
// which says nothing until it has been filled in and left or the page saved;
// and the card's rows as they are kept beside the list (choose, add, edit,
// leave, remove, save, a change from outside the card), run here step by step.
//
// webapp/src/birthdayLogic.ts imports nothing, so it is transpiled with the
// project's own TypeScript, imported from a data URL and run here; the card
// is read as text, to hold that it calls these rules and keeps none of its
// own. Run from the project root (make check-webapp).

import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {createRequire} from 'node:module';

const require = createRequire(import.meta.url);
const ts = require('../webapp/node_modules/typescript');

const SOURCE = readFileSync(new URL('../webapp/src/birthdayLogic.ts', import.meta.url), 'utf8');
const CARD = readFileSync(new URL('../webapp/src/components/AdminBirthdays.tsx', import.meta.url), 'utf8');
const SERVER = readFileSync(new URL('../server/birthdays.go', import.meta.url), 'utf8');

const out = ts.transpileModule(SOURCE, {
    compilerOptions: {module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2020},
    fileName: 'birthdayLogic.ts',
});
const birthdays = await import(`data:text/javascript;base64,${Buffer.from(out.outputText).toString('base64')}`);

let checks = 0;
function check(name, run) {
    try {
        run();
        checks++;
    } catch (error) {
        console.error(`check-birthdays: ${name}`);
        throw error;
    }
}

const row = (fields) => ({name: 'Alice Cole', birthday: '04-01', birth_year: 1993, username: 'alice', ...fields});

// A row's state for skippedRows: saved, or changed since the last save.
const saved = () => ({kind: 'account', waiting: false});

check('birthdayLogic.ts imports nothing, so it can be run on its own', () => {
    assert.deepEqual(SOURCE.match(/^import .*$/gm) || [], []);
});

check('a row is skipped for the server’s three reasons, said in plain words that name no field', () => {
    for (const name of ['birthdaySkipNoName', 'birthdaySkipBadDate', 'birthdaySkipNobody']) {
        assert.match(SERVER, new RegExp(`\\b${name}\\s+= "`), `server/birthdays.go has the reason ${name}`);
    }
    assert.deepEqual(birthdays.BIRTHDAY_SKIP, {
        name: 'it has no name',
        date: 'its birthday is not a real date',
        nobody: 'it names no account and no parent',
    });
    for (const why of Object.values(birthdays.BIRTHDAY_SKIP)) {
        assert.doesNotMatch(why, /_|username|MM-DD/, why);
    }
});

check('which rows are skipped: no name, then no MM-DD date, then neither a username nor a parent', () => {
    const skip = birthdays.skipReason;
    assert.equal(skip(row({})), '');
    assert.equal(skip(row({name: '  '})), 'name');
    assert.equal(skip(row({name: undefined, birthday: 'x'})), 'name', 'the first reason only');
    for (const date of ['4-01', '04/01', '13-01', '00-10', '02-30', '04-31', '', undefined, '04-01 ']) {
        assert.equal(skip(row({birthday: date})), 'date', String(date));
    }
    for (const date of ['02-29', '12-31', '01-01']) {
        assert.equal(skip(row({birthday: date})), '', date);
    }
    assert.equal(skip(row({username: ''})), 'nobody');
    assert.equal(skip(row({username: undefined, parent_username: []})), 'nobody');
    assert.equal(skip(row({username: '', parent_username: ['', '  ']})), 'nobody');
    assert.equal(skip(row({username: '', parent_username: ' '})), 'nobody');
    assert.equal(skip(row({username: '', parent_username: 'bob'})), '');
    assert.equal(skip(row({username: '', parent_username: ['', 'bob']})), '');
});

check('the card’s list of skipped rows: the row’s place counted from 1, its name, and why', () => {
    const list = [
        row({}),
        row({name: ''}),
        row({name: 'Bob Turner', birthday: '4-1'}),
        row({name: 'Carol Fisher', username: ''}),
        row({name: 'Dave Jones', username: '', parent_username: ['erin']}),
    ];
    assert.deepEqual(birthdays.skippedRows(list, saved), [
        {row: 2, name: '', why: 'it has no name'},
        {row: 3, name: 'Bob Turner', why: 'its birthday is not a real date'},
        {row: 4, name: 'Carol Fisher', why: 'it names no account and no parent'},
    ]);
    assert.deepEqual(birthdays.skipLine({row: 2, name: '', why: 'it has no name'}), 'Row 2: it has no name');
    assert.deepEqual(birthdays.skipLine({row: 4, name: 'Carol Fisher', why: 'it names no account and no parent'}),
        'Row 4, Carol Fisher: it names no account and no parent');
    assert.equal(birthdays.skippedHead(1), 'One row is skipped. Every other birthday on the list is still posted.');
    assert.equal(birthdays.skippedHead(3), '3 rows are skipped. Every other birthday on the list is still posted.');
});

check('a row that is neither, changed since the last save, says nothing until the page is saved', () => {
    const list = [row({name: 'Carol Fisher', username: ''}), row({name: '', username: ''})];
    const changed = (index) => ({kind: 'account', waiting: index === 0});
    assert.deepEqual(birthdays.skippedRows(list, changed).map((skip) => skip.row), [2], 'the changed row is left out, until a save');
    assert.equal(birthdays.complaint(list[0], true), '', 'nothing while it waits for a save');
    assert.equal(birthdays.complaint(list[0], false), 'Pick an account, or name a parent for somebody who has none.');
    assert.equal(birthdays.complaint(list[1], true), 'This one needs a name.', 'a missing name is said at once, as before');
    assert.equal(birthdays.complaint(row({birthday: '99-99'}), true), 'This one needs a date.');
    assert.equal(birthdays.complaint(row({}), false), '');
});

check('a row’s kind is taken from the stored row: one with parent_username is a child', () => {
    assert.equal(birthdays.kindOf(row({})), 'account');
    assert.equal(birthdays.kindOf(row({username: '', parent_username: []})), 'child', 'an empty list of parents is still a child');
    assert.equal(birthdays.kindOf(row({username: '', parent_username: ['']})), 'child');
    assert.equal(birthdays.kindOf(row({username: '', parent_username: 'bob'})), 'child');
    assert.equal(birthdays.kindOf(row({username: '', parent_username: null})), 'account');
});

check('the parents field: the names in what is typed, and what is typed kept while it says the same', () => {
    const parse = birthdays.parseParents;
    assert.deepEqual(parse(''), []);
    assert.deepEqual(parse('alice,'), ['alice'], 'a comma just typed waits for the next name');
    assert.deepEqual(parse(' @alice ,  bob , '), ['alice', 'bob']);
    assert.deepEqual(parse(',,'), []);
    const shown = birthdays.shownParents;
    assert.equal(shown('alice, ', ['alice']), 'alice, ', 'the comma and the space stay as typed');
    assert.equal(shown('alice,bob', ['alice', 'bob']), 'alice,bob');
    assert.equal(shown('carol', ['alice', 'bob']), 'alice, bob', 'another row’s list, after a row above it went: the stored names');
    assert.equal(shown('', []), '');
    assert.deepEqual(birthdays.parentsOf(row({parent_username: ' bob '})), ['bob']);
    assert.deepEqual(birthdays.parentsOf(row({parent_username: ['', 'bob', ' erin ']})), ['bob', 'erin']);
    assert.deepEqual(birthdays.parentsOf(row({})), []);
});

check('the rows’ state as the page opens: each row’s kind from the stored row, nothing waiting', () => {
    const list = [row({}), row({username: '', parent_username: []}), row({username: '', parent_username: null})];
    assert.deepEqual(birthdays.openingRows(list), [
        {kind: 'account', waiting: false},
        {kind: 'child', waiting: false},
        {kind: 'account', waiting: false},
    ]);
    assert.deepEqual(birthdays.openingRows([]), []);
});

check('a row the state does not have yet, after a change from outside the card, takes its kind from its value', () => {
    const list = [row({}), row({username: '', parent_username: ['bob']})];
    assert.deepEqual(birthdays.rowStateAt([], list, 1), {kind: 'child', waiting: false});
    assert.deepEqual(birthdays.rowStateAt([{kind: 'child', waiting: true}], list, 0), {kind: 'child', waiting: true},
        'a row the state has keeps its own kind, whatever its value says');
});

check('choosing a kind: the row takes it and waits for a save; the other rows stay as they were', () => {
    const list = [row({}), row({name: 'Bob Turner', username: 'bob'})];
    const rows = [{kind: 'account', waiting: false}, {kind: 'account', waiting: false}];
    Object.freeze(rows);
    rows.forEach(Object.freeze);
    assert.deepEqual(birthdays.nextRows(rows, {type: 'choose', entries: list, index: 0, kind: 'child'}), [
        {kind: 'child', waiting: true},
        {kind: 'account', waiting: false},
    ]);
    assert.deepEqual(birthdays.nextRows(rows, {type: 'choose', entries: list, index: 1, kind: 'account'}), [
        {kind: 'account', waiting: false},
        {kind: 'account', waiting: true},
    ], 'choosing the kind a row has still waits: its value may have changed');
    const grown = [row({}), row({username: '', parent_username: ['erin']})];
    assert.deepEqual(birthdays.nextRows([{kind: 'account', waiting: false}], {type: 'choose', entries: grown, index: 0, kind: 'child'}), [
        {kind: 'child', waiting: true},
        {kind: 'child', waiting: false},
    ], 'a row added from outside the card comes along, with the kind of its value');
});

check('what choosing changes in the row’s value: A child keeps the parents it had, Has an account the username', () => {
    assert.deepEqual(birthdays.chosenEntry(row({}), 'child'), {username: undefined, parent_username: []});
    assert.deepEqual(birthdays.chosenEntry(row({username: '', parent_username: [' bob ', '']}), 'child'), {username: undefined, parent_username: ['bob']});
    assert.deepEqual(birthdays.chosenEntry(row({username: undefined, parent_username: ['bob']}), 'account'), {parent_username: undefined, username: ''});
    assert.deepEqual(birthdays.chosenEntry(row({}), 'account'), {parent_username: undefined, username: 'alice'});
});

check('adding a row: an account, just added, waiting for a save; removing one takes its state with it', () => {
    const list = [row({}), row({name: 'Bob Turner', username: '', parent_username: ['carol']})];
    const rows = [{kind: 'account', waiting: false}, {kind: 'child', waiting: true}];
    assert.deepEqual(birthdays.nextRows(rows, {type: 'add', entries: list}), [
        {kind: 'account', waiting: false},
        {kind: 'child', waiting: true},
        {kind: 'account', waiting: true, added: 'blank'},
    ]);
    assert.deepEqual(birthdays.nextRows([], {type: 'add', entries: list}), [
        {kind: 'account', waiting: false},
        {kind: 'child', waiting: false},
        {kind: 'account', waiting: true, added: 'blank'},
    ], 'rows the state did not have yet come first, from their values');
    const three = [row({}), row({name: 'Bob Turner', username: '', parent_username: []}), row({name: 'Carol Fisher', username: 'carol'})];
    const before = [{kind: 'account', waiting: false}, {kind: 'child', waiting: true}, {kind: 'account', waiting: false}];
    assert.deepEqual(birthdays.nextRows(before, {type: 'remove', entries: three, index: 1}), [
        {kind: 'account', waiting: false},
        {kind: 'account', waiting: false},
    ]);
    assert.deepEqual(before[1], {kind: 'child', waiting: true}, 'the state given is never changed');
});

check('a row just added says nothing and is not counted, whatever it lacks, until it is filled in and left or the page saved', () => {
    const blank = {name: '', birthday: '04-01', birth_year: 1990, username: ''};
    const list = [row({}), blank];
    let rows = birthdays.nextRows(birthdays.openingRows([row({})]), {type: 'add', entries: [row({})]});
    assert.deepEqual(rows[1], {kind: 'account', waiting: true, added: 'blank'});
    const skippedNow = () => birthdays.skippedRows(list, (index) => birthdays.rowStateAt(rows, list, index)).map((skip) => skip.row);
    const wrongNow = () => birthdays.rowShown(list[1], birthdays.rowStateAt(rows, list, 1)).wrong;
    assert.deepEqual(skippedNow(), [], 'no name yet: not counted');
    assert.equal(wrongNow(), '', 'and nothing under it');

    rows = birthdays.nextRows(rows, {type: 'leave', index: 1});
    assert.deepEqual([skippedNow(), wrongNow()], [[], ''], 'left before anything is typed: still quiet');

    rows = birthdays.nextRows(rows, {type: 'edit', index: 1});
    assert.deepEqual(rows[1], {kind: 'account', waiting: true, added: 'filled'});
    assert.deepEqual([skippedNow(), wrongNow()], [[], ''], 'typed in, not yet left: quiet');
    rows = birthdays.nextRows(rows, {type: 'leave', index: 0});
    assert.deepEqual([skippedNow(), wrongNow()], [[], ''], 'another row left: quiet');

    rows = birthdays.nextRows(rows, {type: 'leave', index: 1});
    assert.deepEqual(rows[1], {kind: 'account', waiting: true}, 'filled in and left: an ordinary row changed since the save');
    assert.deepEqual([skippedNow(), wrongNow()], [[2], 'This one needs a name.']);

    const named = [row({}), {...blank, name: 'Erin Cole'}];
    assert.deepEqual(birthdays.skippedRows(named, (index) => birthdays.rowStateAt(rows, named, index)), [],
        'with a name and nobody named, it waits for a save as A child does');

    let saving = birthdays.nextRows(birthdays.openingRows([row({})]), {type: 'add', entries: [row({})]});
    saving = birthdays.nextRows(saving, {type: 'save'});
    assert.deepEqual(saving[1], {kind: 'account', waiting: false}, 'a save ends the quiet, filled in or not');
    assert.deepEqual(birthdays.skippedRows(list, (index) => birthdays.rowStateAt(saving, list, index)).map((skip) => skip.row), [2]);

    const kept = [{kind: 'account', waiting: false}, {kind: 'child', waiting: true}];
    Object.freeze(kept);
    kept.forEach(Object.freeze);
    const twoRows = [row({}), row({name: 'Bob Turner', username: '', parent_username: []})];
    assert.deepEqual(birthdays.nextRows(kept, {type: 'edit', index: 1}), kept, 'editing a row not just added changes nothing');
    assert.deepEqual(birthdays.nextRows(kept, {type: 'leave', index: 1}), kept, 'nor leaving it');
    const chosen = birthdays.nextRows([{kind: 'account', waiting: false}, {kind: 'account', waiting: true, added: 'blank'}],
        {type: 'choose', entries: twoRows, index: 1, kind: 'child'});
    assert.deepEqual(chosen[1], {kind: 'child', waiting: true, added: 'filled'}, 'choosing A child on a new row fills it in');
});

check('saving the page ends every row’s waiting, and keeps every kind', () => {
    assert.deepEqual(birthdays.nextRows([{kind: 'child', waiting: true}, {kind: 'account', waiting: false}, {kind: 'account', waiting: true}], {type: 'save'}), [
        {kind: 'child', waiting: false},
        {kind: 'account', waiting: false},
        {kind: 'account', waiting: false},
    ]);
});

check('a row as the card shows it: its kind from its state, its complaint only once it no longer waits', () => {
    const child = row({name: 'Dave Jones', username: undefined, parent_username: []});
    assert.deepEqual(birthdays.rowShown(child, {kind: 'child', waiting: true}), {hasAccount: false, wrong: ''},
        'an empty child row stays a child, and says nothing before a save');
    assert.deepEqual(birthdays.rowShown(child, {kind: 'child', waiting: false}),
        {hasAccount: false, wrong: 'Pick an account, or name a parent for somebody who has none.'});
    assert.deepEqual(birthdays.rowShown(row({username: ''}), {kind: 'account', waiting: true}), {hasAccount: true, wrong: ''});
    assert.deepEqual(birthdays.rowShown(row({name: ''}), {kind: 'account', waiting: true}), {hasAccount: true, wrong: 'This one needs a name.'});
});

check('the card’s rows from start to save: A child on an account says nothing, then is listed as skipped once saved', () => {
    let list = [row({}), row({name: 'Bob Turner', username: 'bob'})];
    let rows = birthdays.openingRows(list);
    const skippedNow = () => birthdays.skippedRows(list, (index) => birthdays.rowStateAt(rows, list, index)).map((skip) => skip.row);

    rows = birthdays.nextRows(rows, {type: 'choose', entries: list, index: 1, kind: 'child'});
    list = list.map((entry, at) => (at === 1 ? {...entry, ...birthdays.chosenEntry(entry, 'child')} : entry));
    assert.deepEqual(skippedNow(), [], 'Bob is a child with no parents yet: not a mistake before a save');
    assert.equal(birthdays.rowShown(list[1], birthdays.rowStateAt(rows, list, 1)).hasAccount, false);

    rows = birthdays.nextRows(rows, {type: 'add', entries: list});
    list = list.concat({name: '', birthday: '04-01', birth_year: 1990, username: ''});
    assert.deepEqual(skippedNow(), [], 'a new row with no name says nothing yet');

    rows = birthdays.nextRows(rows, {type: 'save'});
    assert.deepEqual(skippedNow(), [2, 3]);
    assert.equal(birthdays.rowShown(list[1], birthdays.rowStateAt(rows, list, 1)).wrong, 'Pick an account, or name a parent for somebody who has none.');
});

check('how long until a birthday: whole calendar days from today’s date, at any hour, across a change of the clocks', () => {
    // A zone with summer time, read as the browser's own: the clocks go
    // forward on 29 March 2026 and back on 25 October 2026.
    const zone = process.env.TZ;
    process.env.TZ = 'Europe/London';
    try {
        const until = (birthday, at) => {
            const next = birthdays.untilBirthday({...row({}), birthday, birth_year: 1990}, new Date(at));

            return next && [next.days, next.turning, next.when];
        };
        assert.deepEqual(until('11-30', '2026-11-30T08:00:00'), [0, 36, 'today'], 'today, in the morning');
        assert.deepEqual(until('11-30', '2026-11-30T20:35:00'), [0, 36, 'today'], 'today, in the evening');
        assert.deepEqual(until('11-30', '2026-11-30T23:59:59'), [0, 36, 'today'], 'today, just before midnight');
        assert.deepEqual(until('12-01', '2026-11-30T08:00:00'), [1, 36, 'in 1 day'], 'tomorrow, in the morning');
        assert.deepEqual(until('12-01', '2026-11-30T20:35:00'), [1, 36, 'in 1 day'], 'tomorrow, in the evening');
        assert.deepEqual(until('12-02', '2026-11-30T20:35:00'), [2, 36, 'in 2 days']);
        assert.deepEqual(until('11-29', '2026-11-30T20:35:00'), [364, 37, 'in 364 days'], 'yesterday: next year');
        assert.deepEqual(until('01-01', '2026-12-31T22:00:00'), [1, 37, 'in 1 day'], 'over the new year');
        assert.deepEqual(until('03-30', '2026-03-28T20:00:00'), [2, 36, 'in 2 days'], 'across the clocks going forward');
        assert.deepEqual(until('10-26', '2026-10-24T23:30:00'), [2, 36, 'in 2 days'], 'across the clocks going back');
        assert.deepEqual(until('03-29', '2026-03-29T23:30:00'), [0, 36, 'today'], 'on the short day itself');
        assert.equal(birthdays.untilBirthday({...row({}), birth_year: undefined}, new Date('2026-04-01T20:00:00')).turning, 0, 'no year: no age');
        assert.equal(birthdays.untilBirthday({...row({}), birthday: 'x'}, new Date()), null);
    } finally {
        if (zone === undefined) {
            delete process.env.TZ;
        } else {
            process.env.TZ = zone;
        }
    }
});

check('the card counts the days to a birthday with untilBirthday, and keeps no count of its own', () => {
    assert.match(CARD, /untilBirthday\(entry, new Date\(\)\)/);
    assert.doesNotMatch(CARD, /86400000|getTime\(\)|Math\.round/);
});

check('the card keeps no rules of its own: it calls these for its rows, and shows the skipped rows', () => {
    assert.match(CARD, /from '\.\.\/birthdayLogic';/);
    assert.doesNotMatch(CARD, /const hasAccount = /, 'the kind shown is rowShown’s');
    assert.doesNotMatch(CARD, /waiting: (true|false)/, 'every row state is made in birthdayLogic.ts');
    assert.doesNotMatch(CARD, /complaint\(/, 'the complaint is rowShown’s');
    assert.match(CARD, /const \[rows, setRows\] = React\.useState<RowState\[\]>\(\(\) => openingRows\(entries\)\);/,
        'each row’s kind as the page opens, from the stored row');
    assert.match(CARD, /const rowAt = \(index: number\): RowState => rowStateAt\(rows, entries, index\);/);
    assert.match(CARD, /registerSaveAction\(saved\);/);
    assert.match(CARD, /unRegisterSaveAction\(saved\);/);
    assert.match(CARD, /const saved = \(\) => \{\n\s+setRows\(\(current\) => nextRows\(current, \{type: 'save'\}\)\);\n\n\s+return Promise\.resolve\(\{\}\);/,
        'a save ends the waiting, and never stops the save');
    assert.match(CARD, /const choose = \(index: number, kind: BirthdayKind\) => \{\n\s+setRows\(\(current\) => nextRows\(current, \{type: 'choose', entries, index, kind\}\)\);\n\s+edit\(index, chosenEntry\(entries\[index\], kind\)\);\n\s+\};/);
    assert.match(CARD, /onClick=\{\(\) => choose\(index, 'account'\)\}/);
    assert.match(CARD, /onClick=\{\(\) => choose\(index, 'child'\)\}/);
    assert.match(CARD, /setRows\(\(current\) => nextRows\(current, \{type: 'add', entries\}\)\);\n\s+commit\(entries\.concat\(/);
    assert.match(CARD, /setRows\(\(current\) => nextRows\(current, \{type: 'remove', entries, index\}\)\);\n\s+commit\(entries\.filter\(\(_, at\) => at !== index\)\);/);
    assert.match(CARD, /const state = rowAt\(index\);\n\s+const \{hasAccount, wrong\} = rowShown\(entry, state\);/);
    assert.match(CARD, /value=\{shownParents\(raw, parents\)\}/);
    assert.match(CARD, /onParents\(parseParents\(event\.target\.value\)\);/);
    assert.match(CARD, /const skipped = skippedRows\(entries, rowAt\);/);
    assert.match(CARD, /const edit = \(index: number, change: Partial<Entry>\) => \{\n\s+setRows\(\(current\) => nextRows\(current, \{type: 'edit', index\}\)\);\n\s+commit\(/,
        'every change to a row fills it in');
    assert.match(CARD, /className='vntv-bd-card'\n\s+onBlur=\{\(event\) => \{\n\s+if \(leftRow\(event\)\) \{\n\s+setRows\(\(current\) => nextRows\(current, \{type: 'leave', index\}\)\);/,
        'focus going out of a row leaves it');
    assert.match(CARD, /\n\s+\{skipped\.length > 0 && \(\n\s+<div className='vntv-bd-skips'>\n\s+<p className='vntv-admin-line vntv-notice-error'>\{skippedHead\(skipped\.length\)\}<\/p>\n\s+<ul className='vntv-bd-skiplist'>\n\s+\{skipped\.map\(\(skip\) => \(\n\s+<li key=\{skip\.row\}>\{skipLine\(skip\)\}<\/li>/,
        'the skipped rows, folded or open');
});

console.log(`check-birthdays: ${checks} checks passed`);
