// History cleanup's card in the System Console, checked without a browser:
// the lines it shows for what the server sends (switched off, a database it
// cannot read, a line of the channel list that names no channel, files that
// stay with another storage, paused, a voided confirmation, a count under
// way, done or failed, and one made with settings since changed), the
// heading, the notes after Count, Confirm, Pause and Resume and when they go,
// reading the server again when the saved settings change, when Confirm has
// something to confirm, what its second press says, and each run of the log
// in a line.
//
// webapp/src/historyAdmin.ts imports nothing, so it is transpiled with the
// project's own TypeScript, imported from a data URL and run here; the card
// is read as text, to hold that it takes its words from there. Run from the
// project root (make check-webapp).

import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';

import * as ts from './typescript.mjs';

const SOURCE = readFileSync(new URL('../webapp/src/historyAdmin.ts', import.meta.url), 'utf8');
const CARD = readFileSync(new URL('../webapp/src/components/AdminHistory.tsx', import.meta.url), 'utf8');
const SETTINGS = readFileSync(new URL('../webapp/src/adminSettings.ts', import.meta.url), 'utf8');
const SERVER = readFileSync(new URL('../server/history_run.go', import.meta.url), 'utf8');
const MANIFEST = JSON.parse(readFileSync(new URL('../plugin.json', import.meta.url), 'utf8'));

const out = ts.transpileModule(SOURCE, {
    compilerOptions: {module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2020},
    fileName: 'historyAdmin.ts',
});
const history = await import(`data:text/javascript;base64,${Buffer.from(out.outputText).toString('base64')}`);

let checks = 0;
function check(name, run) {
    try {
        run();
        checks++;
    } catch (error) {
        console.error(`check-history: ${name}`);
        throw error;
    }
}

const values = (more) => ({days: 30, scope: 'all', channels: [], dms: false, keepPinnedThreads: true, files: 'remove', ...more});
const tally = (more) => ({
    messages: 120, replies: 40, files: 3, fileBytes: 3 * 1024 * 1024,
    keptPinned: 2, keptNewer: 1, archived: 1, archivedMessages: 9,
    channels: [{id: 'ch-town', name: 'team-a/town-square', messages: 100}, {id: 'ch-off', name: 'team-a/off-topic', messages: 20}],
    ...more,
});
const status = (more) => ({
    on: true, filesLocal: true, values: values(), zone: 'UTC', zoneKnown: true, hour: 3,
    countMatches: true, paused: false, runs: [], now: Date.UTC(2026, 11, 21, 12, 0),
    ...more,
});
const counted = (more) => ({state: 'done', by: 'uid-victor', startedAt: Date.UTC(2026, 11, 21, 11, 0), values: values(), tally: tally(), ...more});
const texts = (s) => history.historyCardLines(s).map((line) => line.text);
const tones = (s) => Object.fromEntries(history.historyCardLines(s).map((line) => [line.text, line.tone]));

check('historyAdmin.ts imports nothing, so it can be run on its own', () => {
    assert.deepEqual(SOURCE.match(/^import .*$/gm) || [], []);
});

check('the card is registered under its setting, and plugin.json lists that setting as custom', () => {
    assert.match(SETTINGS, /\{key: 'historycleanup', component: AdminHistory\}/);
    const section = MANIFEST.settings_schema.sections.find((s) => s.key === 'history');
    assert.ok(section, 'the History cleanup section');
    const setting = section.settings.find((s) => s.key === 'HistoryCleanup');
    assert.equal(setting.type, 'custom');
});

check('the card takes its lines, the confirm hint and the run lines from historyAdmin.ts', () => {
    for (const name of ['historyCardLines', 'historyCanConfirm', 'historyConfirmHint', 'historyRunLine', 'historyBusy', 'historyHead', 'historyNote', 'historySavedKey']) {
        assert.match(CARD, new RegExp(`\\b${name}\\(`), `the card calls ${name}`);
    }
    assert.doesNotMatch(CARD, /Not confirmed|was voided|would be deleted|deleted each night|Resumed\.|Confirmed\.|Counting\. The card/, 'no line of its own');
});

check('switched off, nothing is deleted, and it says so', () => {
    assert.deepEqual(texts(status({on: false})), ['History cleanup is off. Nothing is deleted.']);
});

check('on, with nothing counted or confirmed', () => {
    assert.deepEqual(texts(status()), ['Not confirmed. Nothing is deleted until you count and confirm.']);
});

check('a database it cannot read and a line that names no channel are the server’s words, as problems', () => {
    const s = status({
        databaseProblem: 'History cleanup works only with PostgreSQL, and this server\'s database is mysql.',
        lineProblem: 'The line "team-a/nowhere" names no channel.',
    });
    assert.equal(tones(s)['History cleanup works only with PostgreSQL, and this server\'s database is mysql.'], 'error');
    assert.equal(tones(s)['The line "team-a/nowhere" names no channel.'], 'error');
    assert.equal(history.historyCanConfirm({...s, count: counted()}), false);
});

check('files that stay with another storage, an unknown zone and a pause are warnings', () => {
    const s = status({filesLocal: false, zoneKnown: false, paused: true});
    assert.equal(tones(s)['Files of deleted messages stay where they are: Mattermost’s file storage is not the Local file system.'], 'warning');
    assert.equal(tones(s)['The time zone is not known, so the server’s own time zone is used.'], 'warning');
    assert.equal(tones(s)['Paused. No run starts until you press Resume.'], 'warning');

    // Set to leave files on disk, there is nothing to warn of.
    assert.ok(!texts(status({filesLocal: false, values: values({files: 'keep'})})).some((t) => t.startsWith('Files of deleted')));
});

check('a count: what goes, what stays and why', () => {
    const lines = texts(status({count: counted()}));
    assert.ok(lines.some((t) => t.endsWith(': 120 messages (40 of them replies) would be deleted in 2 channels, with 3 files (3 MB).')), lines.join('\n'));
    assert.ok(lines.includes('2 old messages stay for a pinned message, 1 stays under a newer reply and 1 archived channel is left alone (9 old messages).'), lines.join('\n'));

    assert.equal(history.historyGoes(tally({messages: 0, replies: 0, files: 0, channels: []})), 'Nothing would be deleted.');
    assert.equal(history.historyStays(tally({keptPinned: 0, keptNewer: 0, archived: 0})), '');
    assert.equal(history.historyGoes(tally({messages: 1, replies: 0, files: 0, channels: [{id: 'x', name: 'a/b', messages: 1}]})), '1 message would be deleted in 1 channel.');
});

check('a count over more channels than its list names says how many there are', () => {
    const rows = Array.from({length: 50}, (_, i) => ({id: `ch-${i}`, name: `team-a/c${i}`, messages: 1}));
    assert.equal(history.historyGoes(tally({messages: 60, replies: 0, files: 0, channelCount: 60, channels: rows})),
        '60 messages would be deleted in 60 channels.');
    assert.match(SERVER, /ChannelCount int +`json:"channelCount"`/, 'the server sends the number');
});

check('the days setting’s help says what the server does with a small number', () => {
    const section = MANIFEST.settings_schema.sections.find((s) => s.key === 'history');
    const days = section.settings.find((s) => s.key === 'HistoryDays');
    assert.match(days.help_text, /From 1 to 6 is taken as 7; blank or 0 is the default, 30\./);
});

check('a count under way, and one that failed', () => {
    const counting = status({count: counted({state: 'counting', tally: undefined})});
    assert.ok(texts(counting).includes('Counting…'));
    assert.equal(history.historyBusy(counting), true);
    assert.equal(history.historyCanConfirm(counting), false);

    const failed = status({count: counted({state: 'failed', tally: undefined, error: 'the database could not be read'})});
    assert.ok(texts(failed).includes('The count did not finish because the database could not be read. Count again.'));
    assert.match(SERVER, /historyStopDatabase = "the database could not be read"/, 'the reason is the server’s');
});

check('Confirm has something to confirm only for a finished count made with the settings in force', () => {
    assert.equal(history.historyCanConfirm(status({count: counted()})), true);
    assert.equal(history.historyCanConfirm(status({count: counted(), countMatches: false})), false);
    assert.ok(texts(status({count: counted(), countMatches: false})).includes('The settings changed since this count. Count again before you confirm.'));
    assert.equal(history.historyCanConfirm(status({on: false, count: counted()})), false);

    // Confirmed already, that count has nothing more to confirm; a newer
    // count does.
    const confirmation = {values: values(), by: 'uid-victor', byName: 'victor', at: Date.UTC(2026, 11, 21, 11, 30), countAt: Date.UTC(2026, 11, 21, 11, 0), messages: 120};
    assert.equal(history.historyCanConfirm(status({count: counted(), confirmation})), false);
    assert.equal(history.historyCanConfirm(status({count: counted({startedAt: Date.UTC(2026, 11, 21, 11, 45)}), confirmation})), true);
});

check('a voided confirmation takes its count with it: Confirm waits for a count started after the void', () => {
    const voided = {reason: 'history cleanup was switched off', at: Date.UTC(2026, 11, 21, 11, 30)};
    assert.equal(history.historyCanConfirm(status({count: counted(), voided})), false);
    assert.equal(history.historyCanConfirm(status({count: counted({startedAt: voided.at}), voided})), false);
    assert.equal(history.historyCanConfirm(status({count: counted({startedAt: Date.UTC(2026, 11, 21, 11, 45)}), voided})), true);
});

check('a count more than a day old is not offered to Confirm, as the server refuses it', () => {
    const API = readFileSync(new URL('../server/history_api.go', import.meta.url), 'utf8');
    assert.match(SERVER, /historyCountFresh = 24 \* time\.Hour/, 'the server keeps a count a day');
    assert.equal(history.historyCountFreshMs, 24 * 60 * 60 * 1000);
    assert.ok(API.includes(`historyRefuseOldCount   = "${history.historyCountStaleText}"`), 'the card says what the server answers');

    const hour = 60 * 60 * 1000;
    const now = Date.UTC(2026, 11, 21, 12, 0);
    const old = counted({startedAt: now - 25 * hour - 60000, endedAt: now - 25 * hour});
    assert.equal(history.historyCanConfirm(status({count: old})), false);
    assert.ok(texts(status({count: old})).includes(history.historyCountStaleText));
    const recent = counted({startedAt: now - 23 * hour - 60000, endedAt: now - 23 * hour});
    assert.equal(history.historyCanConfirm(status({count: recent})), true);
    assert.ok(!texts(status({count: recent})).includes(history.historyCountStaleText));

    // Nor is one that lies as far ahead, from before the clock was put right.
    assert.equal(history.historyCanConfirm(status({count: counted({startedAt: now + 25 * hour, endedAt: now + 25 * hour})})), false);

    // After a void, a count made since but more than a day old needs a new one.
    const voided = {reason: 'history cleanup was switched off', at: now - 26 * hour};
    assert.equal(history.historyCanConfirm(status({count: old, voided})), false);
    assert.ok(texts(status({count: old, voided})).includes('The confirmation was voided because history cleanup was switched off. Count and confirm again.'));
});

check('while a count made after the void is under way, the voided line asks for nothing', () => {
    const voided = {reason: 'history cleanup was switched off', at: Date.UTC(2026, 11, 21, 11, 30)};
    const counting = counted({state: 'counting', tally: undefined, startedAt: Date.UTC(2026, 11, 21, 11, 45)});
    assert.ok(texts(status({count: counting, voided})).includes('The confirmation was voided because history cleanup was switched off.'));
    const before = counted({state: 'counting', tally: undefined, startedAt: Date.UTC(2026, 11, 21, 11, 0)});
    assert.ok(texts(status({count: before, voided})).includes('The confirmation was voided because history cleanup was switched off. Count and confirm again.'));
});

check('the card reads the server again when any of the cleanup’s saved settings changes', () => {
    const saved = {enablehistorycleanup: true, historydays: 30, historyscope: 'listed', historychannels: 'team-a/games', historydms: false,
        historykeeppinnedthreads: true, historyfiles: 'remove', historyhour: 3, historyzone: 'UTC'};
    const key = history.historySavedKey(saved);
    const changed = {enablehistorycleanup: false, historydays: 25, historyscope: 'all', historychannels: '', historydms: true,
        historykeeppinnedthreads: false, historyfiles: 'keep', historyhour: 4, historyzone: 'Europe/Paris'};
    for (const [name, value] of Object.entries(changed)) {
        assert.notEqual(history.historySavedKey({...saved, [name]: value}), key, name);
    }
    assert.equal(history.historySavedKey({...saved, botdisplayname: 'Matty'}), key, 'another setting changes nothing');
    const section = MANIFEST.settings_schema.sections.find((s) => s.key === 'history');
    for (const setting of section.settings.filter((s) => s.type !== 'custom')) {
        assert.ok(setting.key.toLowerCase() in saved, `${setting.key} is read`);
    }
    assert.match(CARD, /const saved = historySavedKey\(config\?\.PluginSettings\?\.Plugins\?\.\[PLUGIN_ID\]\);/);
    assert.match(CARD, /React\.useEffect\(\(\) => \{\n\s+load\(\);\n[\s\S]*?\}, \[load, saved\]\);/, 'a change of the saved settings loads again');
});

check('the note after Count goes once the count is shown', () => {
    const note = history.historyCountingNote;
    assert.equal(note, 'Counting. The card shows the count when it is done.');
    assert.equal(history.historyNote(note, status({count: counted({state: 'counting', tally: undefined})})), note);
    assert.equal(history.historyNote(note, status({count: counted()})), '');
    assert.equal(history.historyNote(note, status({count: counted({state: 'failed', tally: undefined, error: 'x'})})), '');
    assert.equal(history.historyNote('Downloaded the run log.', status({count: counted()})), 'Downloaded the run log.');
    assert.match(CARD, /act\('count', countHistory, historyCountingNote\)/);
    assert.match(CARD, /note=\{confirm\.hint \|\| historyNote\(note, status\)\}/);
});

check('a note after Confirm, Pause or Resume goes once the server’s view says otherwise', () => {
    const confirmation = {values: values(), by: 'uid-victor', byName: 'victor', at: Date.UTC(2026, 11, 21, 11, 30), countAt: Date.UTC(2026, 11, 21, 11, 0), messages: 120};
    const voided = {reason: 'history cleanup was switched off', at: Date.UTC(2026, 11, 21, 11, 40)};
    const confirmed = history.historyConfirmedNote;
    assert.equal(confirmed, 'Confirmed. Runs start from the next night on.');
    assert.match(CARD, /act\('confirm', \(\) => confirmHistory\(startedAt\), historyConfirmedNote\)/);

    // Confirm, then a void.
    assert.equal(history.historyNote(confirmed, status({count: counted(), confirmation})), confirmed);
    assert.equal(history.historyNote(confirmed, status({count: counted(), voided})), '');

    // Resume, then a void.
    const resumed = history.historyPauseNote(status({confirmation}));
    assert.equal(history.historyNote(resumed, status({confirmation})), resumed);
    assert.equal(history.historyNote(resumed, status({count: counted(), countMatches: false, voided: {reason: 'fewer days are kept (25, confirmed with 30)', at: 1}})), '');
    assert.equal(history.historyNote(resumed, status({confirmation, paused: true})), '');

    // Pause, then Resume from elsewhere; Resume with nothing confirmed, then a confirmation.
    const paused = history.historyPauseNote(status({confirmation, paused: true}));
    assert.equal(history.historyNote(paused, status({confirmation, paused: true})), paused);
    assert.equal(history.historyNote(paused, status({confirmation})), '');
    const unconfirmed = history.historyPauseNote(status());
    assert.equal(history.historyNote(unconfirmed, status()), unconfirmed);
    assert.equal(history.historyNote(unconfirmed, status({confirmation})), '');
});

check('a Save drops the note after Confirm, Pause or Resume, and keeps the others', () => {
    const confirmation = {values: values(), by: 'uid-victor', byName: 'victor', at: Date.UTC(2026, 11, 21, 11, 30), countAt: 1, messages: 120};
    for (const note of [history.historyConfirmedNote, history.historyPauseNote(status({confirmation, paused: true})),
        history.historyPauseNote(status({confirmation})), history.historyPauseNote(status())]) {
        assert.equal(history.historyNoteAfterSave(note), '', note);
    }
    assert.equal(history.historyNoteAfterSave(history.historyCountingNote), history.historyCountingNote);
    assert.equal(history.historyNoteAfterSave('Downloaded the run log.'), 'Downloaded the run log.');
    assert.match(CARD, /React\.useEffect\(\(\) => \{\n\s+load\(\);\n\s+setNote\(historyNoteAfterSave\);\n[\s\S]*?\}, \[load, saved\]\);/, 'a change of the saved settings drops the note');
});

check('the heading says runs are paused while paused', () => {
    const confirmation = {values: values(), by: 'uid-victor', byName: 'victor', at: Date.UTC(2026, 11, 21, 11, 30), countAt: 1, messages: 120};
    assert.equal(history.historyHead(status({confirmation})), 'Old messages are deleted each night.');
    assert.equal(history.historyHead(status({confirmation, paused: true})), 'Runs are paused.');
    assert.equal(history.historyHead(status()), 'Nothing is deleted.');
    assert.equal(history.historyHead(status({paused: true})), 'Nothing is deleted.');
});

check('Resume says nothing runs while nothing is confirmed', () => {
    const confirmation = {values: values(), by: 'uid-victor', byName: 'victor', at: Date.UTC(2026, 11, 21, 11, 30), countAt: 1, messages: 120};
    assert.equal(history.historyPauseNote(status({confirmation, paused: true})), 'Paused. A run under way stops now.');
    assert.equal(history.historyPauseNote(status({confirmation})), 'Resumed. Runs start again from the next night on.');
    assert.equal(history.historyPauseNote(status()), 'Resumed. Nothing runs until a count is confirmed.');
    assert.equal(history.historyPauseNote(status({voided: {reason: 'history cleanup was switched off', at: 1}})), 'Resumed. Nothing runs until a count is confirmed.');
    assert.match(CARD, /act\('pause', \(\) => pauseHistory\(pausing\), historyPauseNote\)/);
});

check('Count again before you confirm shows only while no confirmation stands', () => {
    const line = 'The settings changed since this count. Count again before you confirm.';
    const confirmation = {values: values(), by: 'uid-victor', byName: 'victor', at: Date.UTC(2026, 11, 21, 11, 30), countAt: Date.UTC(2026, 11, 21, 11, 0), messages: 120};
    assert.ok(!texts(status({count: counted(), countMatches: false, confirmation})).includes(line));
    assert.ok(texts(status({count: counted(), countMatches: false})).includes(line));
    assert.ok(texts(status({count: counted(), countMatches: false, voided: {reason: 'fewer days are kept (25, confirmed with 30)', at: 1}})).includes(line));
});

check('the second press of Confirm says what it lets start, and that there is no undo', () => {
    assert.equal(history.historyConfirmHint(status({count: counted()})),
        'Click again to confirm. From the next night on, each night deletes messages older than 30 days, about 120 messages now. There is no undo.');
});

check('a confirmation, the next run, and a voided one', () => {
    const confirmation = {values: values(), by: 'uid-victor', byName: 'victor', at: Date.UTC(2026, 11, 21, 11, 30), countAt: 1, messages: 120};
    const lines = texts(status({confirmation, nextRun: Date.UTC(2026, 11, 22, 3, 0)}));
    assert.ok(lines.some((t) => t.startsWith('Confirmed by @victor on ') && t.endsWith(', when about 120 messages were to go.')), lines.join('\n'));
    assert.ok(lines.some((t) => t.startsWith('The next run starts ') && t.includes('03:00')), lines.join('\n'));

    // Paused, no next run is promised.
    assert.ok(!texts(status({confirmation, nextRun: Date.UTC(2026, 11, 22, 3, 0), paused: true})).some((t) => t.startsWith('The next run')));

    const voided = texts(status({voided: {reason: 'fewer days are kept (14, confirmed with 30)', at: 1}}));
    assert.ok(voided.includes('The confirmation was voided because fewer days are kept (14, confirmed with 30). Count and confirm again.'));

    // A count made after the void can be confirmed, and the card says so.
    const off = {reason: 'history cleanup was switched off', at: Date.UTC(2026, 11, 21, 11, 30)};
    const fresh = texts(status({count: counted({startedAt: Date.UTC(2026, 11, 21, 11, 45)}), voided: off}));
    assert.ok(fresh.includes('The confirmation was voided because history cleanup was switched off. The new count can be confirmed.'), fresh.join('\n'));
    assert.ok(!fresh.some((t) => t.includes('Count and confirm again.')), fresh.join('\n'));
    const old = texts(status({count: counted(), voided: off}));
    assert.ok(old.includes('The confirmation was voided because history cleanup was switched off. Count and confirm again.'), old.join('\n'));
    const changed = texts(status({count: counted({startedAt: Date.UTC(2026, 11, 21, 11, 45)}), countMatches: false, voided: off}));
    assert.ok(changed.includes('The confirmation was voided because history cleanup was switched off. Count and confirm again.'), changed.join('\n'));
    assert.match(SERVER, /historyVoidOff = "history cleanup was switched off"/, 'a reason finishes the card’s sentence');
    const gap = 'the server or the plugin was off for more than a week, or the server\'s clock was changed by as much';
    assert.ok(texts(status({voided: {reason: gap, at: 1}})).includes(`The confirmation was voided because ${gap}. Count and confirm again.`));
    assert.ok(SERVER.includes(`historyVoidGap = "${gap}"`), 'and so does this one');
});

check('each run of the log in a line', () => {
    const run = {night: '2026-12-22', start: 1, end: 2, confirmedBy: 'uid-victor', values: values(), tally: tally({messages: 120, files: 8}), finished: true};
    assert.equal(history.historyRunLine(run), '2026-12-22: 120 messages deleted, 8 files removed. Finished.');
    assert.equal(history.historyRunLine({...run, values: values({files: 'keep'}), finished: false, stopped: 'the two hours were up', errors: ['x']}),
        '2026-12-22: 120 messages deleted. Stopped because the two hours were up. 1 delete failed.');
    assert.equal(history.historyRunLine({...run, notStarted: 'The line "team-a/games" names no channel now. Count and confirm again.'}),
        '2026-12-22: did not start. The line "team-a/games" names no channel now. Count and confirm again.');
    const gap = 'The server or the plugin was off for more than a day, or the server\'s clock was changed by as much. No run starts until a day later. Check the server\'s clock.';
    assert.equal(history.historyRunLine({...run, notStarted: gap}), `2026-12-22: did not start. ${gap}`);
    assert.ok(SERVER.includes(`= "${gap}"`), 'the words are the server’s');
    assert.equal(history.historyRunLine({...run, finished: false, stopped: 'the settings changed'}),
        '2026-12-22: 120 messages deleted, 8 files removed. Stopped because the settings changed.');
    assert.match(SERVER, /historyStopSettings = "the settings changed"/, 'the reason is the server’s');
    assert.equal(history.historyRunLine({...run, finished: false, stopped: 'the server\'s clock was set back to before the run'}),
        '2026-12-22: 120 messages deleted, 8 files removed. Stopped because the server\'s clock was set back to before the run.');
    assert.match(SERVER, /historyStopClock += "the server's clock was set back to before the run"/, 'and so is this one');
    assert.equal(history.historyBusy(status({running: run})), true);
});

check('sizes', () => {
    assert.equal(history.historySize(512), '512 bytes');
    assert.equal(history.historySize(80 * 1024), '80 KB');
    assert.equal(history.historySize(1.5 * 1024 * 1024), '1.5 MB');
    assert.equal(history.historySize(70 * 1024 * 1024 * 1024), '70 GB');
});

console.log(`check-history: ${checks} checks passed`);
