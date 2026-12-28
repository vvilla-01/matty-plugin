// The card of Database cleanup in the System Console, checked without a
// browser: the lines it shows for what the server sends (off, waiting out the
// first day, on, at work, a database it cannot work with, a read that failed,
// files that stay, pinned messages marked deleted), the lines of the last runs,
// and reading the server again when the saved settings change. And that the
// settings' help says what the server does.
//
// webapp/src/purgeAdmin.ts imports nothing, so it is transpiled with the
// project's own TypeScript, imported from a data URL and run here; the card
// is read as text, to hold that it takes its words from there. Run from the
// project root (make check-webapp).

import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';

import * as ts from './typescript.mjs';

const read = (path) => readFileSync(new URL(`../${path}`, import.meta.url), 'utf8');
const SOURCE = read('webapp/src/purgeAdmin.ts');
const CARD = read('webapp/src/components/AdminPurge.tsx');
const SETTINGS = read('webapp/src/adminSettings.ts');
const RULES = read('server/purge.go');
const API = read('server/purge_api.go');
const SECTIONS = JSON.parse(read('plugin.json')).settings_schema.sections;
const SECTION = SECTIONS.find((s) => s.key === 'purge');

const out = ts.transpileModule(SOURCE, {
    compilerOptions: {module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2020},
    fileName: 'purgeAdmin.ts',
});
const purge = await import(`data:text/javascript;base64,${Buffer.from(out.outputText).toString('base64')}`);

let checks = 0;
function check(name, run) {
    try {
        run();
        checks++;
    } catch (error) {
        console.error(`check-purge: ${name}`);
        throw error;
    }
}

const NOW = Date.UTC(2026, 11, 28, 12, 0);
const NEXT = Date.UTC(2026, 11, 29, 3, 0);
const status = (more) => ({
    on: true, days: 7, files: 'remove', filesLocal: true, nextRun: NEXT, firstWait: false,
    deleted: 0, due: 0, kept: 0, pinned: 0, runs: [], now: NOW, ...more,
});
const run = (more) => ({
    start: NOW, end: NOW + 1000, days: 7, filesToo: true, messages: 0, replies: 0, versions: 0, leftovers: 0,
    records: 0, files: 0, bytes: 0, finished: true, kept: 0, pinned: 0, ...more,
});
const texts = (s) => purge.purgeLines(s).map((line) => line.text);
const tone = (s, start) => purge.purgeLines(s).find((line) => line.text.startsWith(start))?.tone;
const line = (more) => purge.purgeRunLine(run(more)).replace(`${purge.purgeMoment(NOW)}: `, '');

check('purgeAdmin.ts imports nothing, so it can be run on its own', () => {
    assert.deepEqual(SOURCE.match(/^import .*$/gm) || [], []);
});

check('the card is registered under its setting, and plugin.json lists that setting as custom', () => {
    assert.match(SETTINGS, /\{key: 'databasecleanup', component: AdminPurge\}/);
    assert.equal(SECTION.settings.find((s) => s.key === 'DatabaseCleanup').type, 'custom');
});

check('the card takes its words from purgeAdmin.ts and only reads', () => {
    for (const name of ['purgeHead', 'purgeLines', 'purgeRunLine', 'purgeSavedKey']) {
        assert.match(CARD, new RegExp(`${name}\\(`));
    }
    assert.doesNotMatch(CARD, /onChange\(|useCardConfirm|method: 'POST'/);
});

check('the section comes right after History cleanup, whose files, hour and zone it goes by, and its switch is off and first', () => {
    const keys = SECTIONS.map((s) => s.key);
    assert.equal(keys.indexOf('purge'), keys.indexOf('history') + 1);
    assert.equal(SECTION.settings[0].key, 'EnableDatabaseCleanup');
    assert.equal(SECTION.settings[0].default, false);
    const history = SECTIONS.find((s) => s.key === 'history').settings;
    for (const key of ['HistoryFiles', 'HistoryHour', 'HistoryZone']) {
        assert.match(history.find((s) => s.key === key).help_text, /Database cleanup/, key);
    }
});

check('what each setting does fits in its first line, and no blank line follows, which the System Console swallows', () => {
    for (const setting of SECTION.settings) {
        assert.ok(setting.help_text.split('\n')[0].length < 200, setting.key);
        assert.ok(!setting.help_text.includes('\n\n'), setting.key);
    }
});

check('the help says the days the server keeps, and that a pinned message never goes', () => {
    const days = SECTION.settings.find((s) => s.key === 'DatabaseCleanupDays');
    assert.equal(days.default, 7);
    assert.match(RULES, /purgeDefaultDays = 7\n\s*purgeMinDays\s*= 1\n/);
    assert.match(days.help_text, /At least 1; blank or 0 is the default, 7\./);
    assert.match(SECTION.settings[0].help_text, /^[^\n]*Never a pinned message/);
    assert.match(RULES, /purgeWait = 24 \* time\.Hour/);
    assert.match(SECTION.settings[0].help_text, /^[^\n]*first 24 hours/);
    assert.match(SECTION.subtitle, /^[^.]*a day after you switch it on; there is no undo\./);
});

check('off, the card says what switching it on would do', () => {
    const off = status({on: false, firstWait: true, due: 1200, deleted: 1300});
    assert.equal(purge.purgeHead(off), 'Nothing is removed.');
    assert.equal(texts(off)[0], `This is off. If you switched it on now, the first run would be on ${purge.purgeMoment(NEXT)} and remove ${new Intl.NumberFormat().format(1200)} deleted messages.`);
    assert.match(texts(status({on: false, firstWait: true}))[0], /remove nothing\.$/);
});

check('on, the card says when the next run is and what goes, and whether it is the first', () => {
    const waiting = status({firstWait: true, due: 1, deleted: 1});
    assert.equal(purge.purgeHead(waiting), 'Nothing is removed yet.');
    assert.equal(texts(waiting)[0], `The first run is on ${purge.purgeMoment(NEXT)}, at least a day after this was switched on or changed to remove more. It removes 1 deleted message, deleted at least 7 days before.`);
    assert.equal(purge.purgeHead(status({})), 'Deleted messages are removed every night.');
    assert.equal(texts(status({days: 1}))[0], `The next run is on ${purge.purgeMoment(NEXT)}. No message will have been deleted for 1 day by then.`);
});

check('while a run is under way the card says so, and not when the next one is', () => {
    const going = status({running: NOW, due: 5, deleted: 5});
    assert.equal(purge.purgeHead(going), 'Deleted messages are being removed.');
    assert.ok(!texts(going).some((text) => text.includes('next run')));

    // Switched off, it is at its last batch, and what counts is that it is off.
    const off = status({on: false, running: NOW, due: 5, deleted: 5});
    assert.equal(purge.purgeHead(off), 'Nothing is removed.');
    assert.match(texts(off)[0], /^This is off\./);
});

check('a database it cannot work with, or that could not be read, is an error, and nothing else is claimed', () => {
    assert.deepEqual(purge.purgeLines(status({problem: 'No.'})), [{text: 'No.', tone: 'error'}]);
    assert.equal(purge.purgeHead(status({problem: 'No.'})), 'Nothing is removed.');
    assert.equal(tone(status({unread: 'Later.'}), 'Later.'), 'error');
    assert.equal(purge.purgeLines(status({unread: 'Later.'})).length, 2);
    assert.equal(purge.purgeLines(status({on: false, unread: 'Later.'})).length, 1);
    assert.match(API, /purgeRefuseDatabase = "/);
});

check('files that stay are said to stay, and why', () => {
    assert.ok(!texts(status({})).some((text) => text.startsWith('Files stay')));
    assert.match(texts(status({files: 'keep'})).find((text) => text.startsWith('Files stay')), /Leave on disk/);
    assert.match(texts(status({filesLocal: false})).find((text) => text.startsWith('Files stay')), /local file system/);
    assert.match(texts(status({filesRefused: true})).find((text) => text.startsWith('Files stay')), /cannot write/);
});

check('pinned messages marked deleted are named, and the counts add up', () => {
    assert.ok(texts(status({deleted: 3, kept: 3, pinned: 1})).includes('1 pinned message is marked deleted. It stays in the database, with what is marked deleted in its thread.'));
    assert.ok(texts(status({deleted: 5, kept: 5, pinned: 2})).includes('2 pinned messages are marked deleted. They stay in the database, with what is marked deleted in their threads.'));
    assert.ok(texts(status({deleted: 20, due: 12, kept: 3, pinned: 1})).includes('20 deleted messages in the database now, 5 not deleted for long enough yet, 3 left alone.'));
    assert.equal(tone(status({deleted: 20, due: 20}), '20 deleted'), 'quiet');
});

check('a run says what went, what was freed, why it stopped and what failed', () => {
    assert.equal(line({}), 'nothing to remove.');
    assert.equal(line({messages: 1, versions: 2, records: 3, leftovers: 1, files: 3, bytes: 2_345_678}), '1 message, 2 older versions, 3 file records, 1 leftover removed. 3 files taken off the disk, 2.3 MB freed.');
    assert.equal(line({messages: 2, finished: false, stopped: 'the two hours were up'}), '2 messages removed. It stopped because the two hours were up.');
    assert.equal(line({finished: false, stopped: 'the plugin stopped'}), 'nothing removed. It stopped because the plugin stopped.');
    assert.equal(line({failed: 2}), 'nothing removed. 2 removals failed.');
    assert.ok(purge.purgeRunFailed(run({errors: ['x']})) && !purge.purgeRunFailed(run({finished: false, stopped: 'x'})));
});

check('sizes', () => {
    assert.deepEqual([0, 1, 999, 1000, 999_949, 999_950, 1_500_000_000].map(purge.purgeSize), ['0 bytes', '1 byte', '999 bytes', '1.0 kB', '999.9 kB', '1.0 MB', '1.5 GB']);
});

check('a Save of a setting it goes by reads the server again', () => {
    const before = purge.purgeSavedKey({enabledatabasecleanup: false, databasecleanupdays: 7});
    for (const changed of [{enabledatabasecleanup: true}, {databasecleanupdays: 1}, {historyfiles: 'keep'}, {historyhour: 4}, {historyzone: 'UTC'}]) {
        assert.notEqual(purge.purgeSavedKey({enabledatabasecleanup: false, databasecleanupdays: 7, ...changed}), before);
    }
    assert.equal(purge.purgeSavedKey(undefined), purge.purgeSavedKey({}));
});

console.log(`check-purge: ${checks} checks passed`);
