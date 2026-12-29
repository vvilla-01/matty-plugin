// The card of Inactive accounts in the System Console, checked without a
// browser: the lines it shows for what the server sends (off, waiting out the
// first day, on, a database it cannot work with, a read that failed, no look
// for hours, somebody on the list renamed or not there, accounts a program
// may be using, a server that sends no emails), who is next, when they are
// warned, when their password is reset and when they are deactivated, what was
// done last and what could not be, and reading the server
// again when the saved settings change. And that the settings' help says what
// the server does.
//
// webapp/src/inactiveAdmin.ts imports nothing, so it is transpiled with the
// project's own TypeScript, imported from a data URL and run here; the card
// is read as text, to hold that it takes its words from there. Run from the
// project root (make check-webapp).

import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';

import * as ts from './typescript.mjs';

const read = (path) => readFileSync(new URL(`../${path}`, import.meta.url), 'utf8');
const SOURCE = read('webapp/src/inactiveAdmin.ts');
const CARD = read('webapp/src/components/AdminInactive.tsx');
const SETTINGS = read('webapp/src/adminSettings.ts');
const RULES = read('server/inactive.go');
const API = read('server/inactive_api.go');
const RUN = read('server/inactive_run.go');
const WARN = read('server/inactive_warn.go');
const SECTION = JSON.parse(read('plugin.json')).settings_schema.sections.find((s) => s.key === 'inactive');

const out = ts.transpileModule(SOURCE, {
    compilerOptions: {module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2020},
    fileName: 'inactiveAdmin.ts',
});
const inactive = await import(`data:text/javascript;base64,${Buffer.from(out.outputText).toString('base64')}`);

let checks = 0;
function check(name, run) {
    try {
        run();
        checks++;
    } catch (error) {
        console.error(`check-inactive: ${name}`);
        throw error;
    }
}

const NOW = Date.UTC(2026, 11, 28, 12, 0);
const DAY = 24 * 60 * 60 * 1000;
const status = (more) => ({
    on: true, passwordDays: 30, days: 60, warnDays: 0, accounts: 0, admins: 0, kept: 0, ldap: 0, renamed: [], unknown: [],
    programs: 0, programNames: [], due: 0, passwordsDue: 0, warningsDue: 0, atOnce: 200, next: [], log: [], now: NOW, ...more,
});
const texts = (s) => inactive.inactiveLines(s).map((line) => line.text);
const tone = (s, start) => inactive.inactiveLines(s).find((line) => line.text.startsWith(start))?.tone;
const setting = (key) => SECTION.settings.find((s) => s.key === key);

check('inactiveAdmin.ts imports nothing, so it can be run on its own', () => {
    assert.deepEqual(SOURCE.match(/^import .*$/gm) || [], []);
});

check('the card is registered under its setting, and plugin.json lists that setting as custom', () => {
    assert.match(SETTINGS, /\{key: 'inactiveaccounts', component: AdminInactive\}/);
    assert.equal(setting('InactiveAccounts').type, 'custom');
});

check('the card takes its words from inactiveAdmin.ts, and only reads', () => {
    for (const name of ['inactiveHead', 'inactiveLines', 'inactiveNextTitle', 'inactiveNextLine', 'inactiveLogs', 'inactiveLogLine', 'inactiveSavedKey']) {
        assert.match(CARD, new RegExp(`\\b${name}\\(`), `the card calls ${name}`);
    }
    assert.doesNotMatch(CARD, /unused accounts|Deactivated last|Left alone|last used|onChange\(/);
});

check('off: nothing is done, and it says what would be', () => {
    const off = (more) => texts(status({on: false, ...more}));
    assert.equal(inactive.inactiveHead(status({on: false})), 'Nothing is done to unused accounts.');
    assert.deepEqual(off(), ['This is off. If you switched it on now, nothing would happen to any account tomorrow.']);
    assert.deepEqual(off({due: 1}), ['This is off. If you switched it on now, 1 account would be deactivated tomorrow, if not used before then.']);
    assert.deepEqual(off({passwordsDue: 1}), ['This is off. If you switched it on now, the password of 1 account would be reset tomorrow, if not used before then.']);
    assert.deepEqual(off({due: 2, passwordsDue: 3}), ['This is off. If you switched it on now, 2 accounts would be deactivated and the passwords of 3 others would be reset tomorrow, if not used before then.']);
});

check('the first day after it is switched on: nothing yet', () => {
    const s = status({startsAt: NOW + DAY, due: 2});
    assert.equal(inactive.inactiveHead(s), 'Nothing is done to unused accounts yet.');
    const [line] = texts(s);
    assert.ok(line.startsWith(`Nothing is done to any account before ${inactive.inactiveMoment(NOW + DAY)}, a day after `), line);
    assert.ok(line.endsWith(' Then 2 accounts are deactivated, if not used before.'), line);
    assert.ok(texts({...s, due: 0})[0].endsWith(' Nobody is due by then.'));
    assert.ok(texts({...s, due: 0, passwordsDue: 4})[0].endsWith(' Then the passwords of 4 accounts are reset, if not used before.'));
    assert.ok(texts({...s, due: 300, passwordsDue: 1})[0].endsWith(' Then 300 accounts are deactivated and the password of 1 other is reset, if not used before, 200 accounts every half hour.'));
});

check('on: what is done at the next look, if anything', () => {
    assert.equal(inactive.inactiveHead(status()), 'Unused accounts lose their password after 30 days and are deactivated after 60.');
    assert.equal(inactive.inactiveHead(status({passwordDays: 90, days: 90})), 'Unused accounts lose their password and are deactivated after 90 days.');
    assert.deepEqual(texts(status()), []);
    assert.deepEqual(texts(status({due: 1})), ['At the next look, within half an hour, 1 account is deactivated.']);
    assert.deepEqual(texts(status({due: 100, passwordsDue: 100})), ['At the next look, within half an hour, 100 accounts are deactivated and the passwords of 100 others are reset.']);
    assert.deepEqual(texts(status({due: 100, passwordsDue: 101})), ['At the next look, within half an hour, 100 accounts are deactivated and the passwords of 101 others are reset, 200 accounts every half hour.']);
    assert.match(RUN, /inactiveJobEvery = 30 \* time\.Minute/, 'the job looks every half hour');
});

check('the warnings: how many days before, and whose come at the next look', () => {
    assert.equal(inactive.inactiveHead(status({warnDays: 7})), 'Unused accounts lose their password after 30 days and are deactivated after 60. Their owners are warned 7 days before.');
    assert.equal(inactive.inactiveHead(status({warnDays: 1, passwordDays: 90, days: 90})), 'Unused accounts lose their password and are deactivated after 90 days. Their owners are warned 1 day before.');
    assert.deepEqual(texts(status({warningsDue: 1})), ['At the next look, within half an hour, the owner of 1 account is warned.']);
    assert.deepEqual(texts(status({passwordsDue: 1, warningsDue: 2})), ['At the next look, within half an hour, the password of 1 account is reset and the owners of 2 others are warned.']);
    assert.deepEqual(texts(status({due: 2, passwordsDue: 1, warningsDue: 198})), ['At the next look, within half an hour, 2 accounts are deactivated, the password of 1 other is reset and the owners of 198 others are warned, 200 accounts every half hour.']);
    assert.deepEqual(texts(status({on: false, warningsDue: 3})), ['This is off. If you switched it on now, the owners of 3 accounts would be warned tomorrow, if not used before then.']);
    assert.ok(texts(status({startsAt: NOW + DAY, warningsDue: 1}))[0].endsWith(' Then the owner of 1 account is warned, if not used before.'));
});

check('a server that sends no emails about messages is a warning', () => {
    for (const [mailOff, why] of [['notifications', ' "Enable Email Notifications" is off in System Console > Site Configuration > Notifications.'], ['server', ' No mail server is set up in System Console > Environment > SMTP.']]) {
        const s = status({warnDays: 7, mailOff});
        assert.equal(texts(s).length, 1);
        assert.equal(tone(s, 'Mattermost sends no emails about messages on this server, '), 'warning');
        assert.ok(texts(s)[0].endsWith(why));
    }
});

check('fewer days until an account is deactivated than until its password is reset: it says what is done', () => {
    assert.deepEqual(texts(status({passwordDays: 90, days: 90, daysSet: 60})), ['The setting says to deactivate after 60 days, but that is never done before the password is reset. So both are done after 90 days.']);
});

check('a database it cannot work with is the server’s words, as an error, and nothing else', () => {
    const problem = 'This works only with PostgreSQL, and this server\'s database is mysql.';
    const s = status({problem, admins: 2, unknown: ['x']});
    assert.deepEqual(inactive.inactiveLines(s), [{text: problem, tone: 'error'}]);
    assert.equal(inactive.inactiveHead(s), 'Nothing is done to unused accounts.');
});

check('a read that failed says nothing of what the server does', () => {
    const unread = 'The database could not be read just now. Try again.';
    assert.equal(inactive.inactiveHead(status({unread})), 'Who is next could not be read.');
    assert.deepEqual(texts(status({unread})), [unread, 'This is switched on, so passwords may be reset and accounts deactivated all the same.']);
    assert.equal(inactive.inactiveHead(status({unread, on: false})), 'Nothing is done to unused accounts.');
    assert.deepEqual(texts(status({unread, on: false})), [unread]);
});

check('no look for hours, a renamed account on the list, and a name on it that nobody has are warnings', () => {
    const late = status({lookedAt: NOW - (DAY / 4)});
    assert.equal(texts(late).length, 1);
    assert.equal(tone(late, `The last look was on ${inactive.inactiveMoment(NOW - (DAY / 4))}, `), 'warning');

    const renamed = status({renamed: [{from: 'bob', to: 'robert'}]});
    assert.deepEqual(texts(renamed), ['@bob on the list is called @robert now, and is still left alone. Put the new name on the list.']);
    assert.equal(tone(renamed, '@bob'), 'warning');

    const unknown = status({unknown: ['bobb', 'carol']});
    assert.deepEqual(texts(unknown), ['No active account is called @bobb, @carol. Check the list above.']);
    assert.equal(tone(unknown, 'No active account'), 'warning');
});

check('the ones a program may be using are named', () => {
    const [line] = texts(status({programs: 2, programNames: ['deploy', 'oncall']}));
    assert.ok(line.endsWith(': @deploy, @oncall.'), line);
    assert.ok(texts(status({programs: 12, programNames: ['deploy', 'oncall']}))[0].endsWith(': @deploy, @oncall and 10 more.'));
});

check('who is left alone', () => {
    assert.deepEqual(texts(status({admins: 1})), ['Left alone: 1 system admin.']);
    assert.deepEqual(texts(status({kept: 3})), ['Left alone: 3 on the list.']);
    assert.deepEqual(texts(status({admins: 2, kept: 1})), ['Left alone: 2 system admins and 1 on the list.']);
    assert.deepEqual(texts(status({admins: 2, kept: 1, ldap: 40})), ['Left alone: 2 system admins, 1 on the list and 40 from LDAP.']);
    assert.equal(tone(status({admins: 1}), 'Left alone'), 'quiet');
});

check('who is next: when they were last here, and what becomes of them when', () => {
    const last = NOW - (29 * DAY);
    const bob = {userId: 'u1', username: 'bob', last, passwordAt: NOW + DAY, at: NOW + (31 * DAY)};
    const day = inactive.inactiveDay;
    const line = (more) => inactive.inactiveNextLine({...bob, ...more}, status());
    assert.equal(line(), `@bob: last used ${day(last)}, password reset on ${day(NOW + DAY)}, deactivated on ${day(NOW + (31 * DAY))}.`);
    assert.equal(line({passwordAt: NOW}), `@bob: last used ${day(last)}, password reset at the next look, deactivated on ${day(NOW + (31 * DAY))}.`);
    assert.equal(line({passwordAt: NOW, at: NOW}), `@bob: last used ${day(last)}, password reset and account deactivated at the next look.`);
    assert.equal(line({passwordAt: undefined, reset: true}), `@bob: last used ${day(last)}, password was reset, deactivated on ${day(NOW + (31 * DAY))}.`);
    assert.equal(line({passwordAt: undefined}), `@bob: last used ${day(last)}, deactivated on ${day(NOW + (31 * DAY))}.`);

    assert.equal(line({warnAt: NOW}), `@bob: last used ${day(last)}, warned at the next look, password reset on ${day(NOW + DAY)}, deactivated on ${day(NOW + (31 * DAY))}.`);
    assert.equal(line({warnedAt: NOW - DAY}), `@bob: last used ${day(last)}, was warned on ${day(NOW - DAY)}, password reset on ${day(NOW + DAY)}, deactivated on ${day(NOW + (31 * DAY))}.`);
    assert.equal(line({warnAt: NOW + DAY, warnFailed: true}), `@bob: last used ${day(last)}, could not be warned yet, password reset on ${day(NOW + DAY)}, deactivated on ${day(NOW + (31 * DAY))}.`);
    assert.equal(line({warnedAt: NOW - DAY, passwordAt: NOW, at: NOW}), `@bob: last used ${day(last)}, was warned on ${day(NOW - DAY)}, password reset and account deactivated at the next look.`);
    assert.equal(line({passwordAt: undefined, reset: true, warnAt: NOW + (24 * DAY)}), `@bob: last used ${day(last)}, password was reset, warned on ${day(NOW + (24 * DAY))}, deactivated on ${day(NOW + (31 * DAY))}.`);

    assert.equal(inactive.inactiveNextTitle(status({accounts: 1, next: [bob]})), 'If they are not used before then:');
    assert.equal(inactive.inactiveNextTitle(status({accounts: 40, next: [bob]})), 'First of 40 accounts, if they are not used before then:');
    assert.equal(inactive.inactiveNextTitle(status({on: false, accounts: 1, next: [bob]})), 'If this were on and they are not used before then:');
});

check('what was done last, and what could not be', () => {
    const last = NOW - (61 * DAY);
    const entry = {at: NOW, userId: 'u1', username: 'bob', last, days: 60, password: true};
    const reset = {...entry, days: 30, passwordOnly: true};
    const day = inactive.inactiveDay;
    assert.equal(inactive.inactiveLogLine(entry, status()), `${day(NOW)}: @bob, last used ${day(last)}.`);
    assert.equal(inactive.inactiveLogLine({...entry, error: 'It broke.'}, status()), `${day(NOW)}: @bob could not be deactivated. This is tried again every day. Its password was erased. It broke.`);
    assert.equal(inactive.inactiveLogLine({...entry, password: false, error: 'It broke.'}, status()), `${day(NOW)}: @bob could not be deactivated. This is tried again every day. It broke.`);
    assert.equal(inactive.inactiveLogLine({...entry, error: 'It broke.'}, status({on: false})), `${day(NOW)}: @bob could not be deactivated. Its password was erased. It broke.`);
    assert.equal(inactive.inactiveLogLine(reset, status()), `${day(NOW)}: @bob, last used ${day(last)}.`);
    assert.equal(inactive.inactiveLogLine({...reset, password: false, error: 'It broke.'}, status()), `${day(NOW)}: the password of @bob could not be reset. This is tried again every day. It broke.`);
    assert.match(RULES, /inactiveRetry = 24 \* time\.Hour/, 'the server tries again in a day');

    assert.deepEqual(inactive.inactiveLogs(status()), []);
    assert.deepEqual(inactive.inactiveLogs(status({log: [reset]})), [{title: 'Passwords reset last:', entries: [reset]}]);
    assert.deepEqual(inactive.inactiveLogs(status({log: [reset, entry]})).map(({title}) => title), ['Deactivated last:', 'Passwords reset last:']);
});

check('a save that changes one of the settings reads the server again', () => {
    const saved = {enableinactiveaccounts: true, inactivedays: 30, inactivedeactivatedays: 60, inactivewarn: true, inactivewarndays: 7, inactivekeep: 'bob'};
    const key = inactive.inactiveSavedKey(saved);
    assert.equal(inactive.inactiveSavedKey({...saved, name: 'other'}), key);
    for (const change of [{enableinactiveaccounts: false}, {inactivedays: 31}, {inactivedeactivatedays: 61}, {inactivewarn: false}, {inactivewarndays: 8}, {inactivekeep: ''}]) {
        assert.notEqual(inactive.inactiveSavedKey({...saved, ...change}), key);
    }
    assert.equal(inactive.inactiveSavedKey(undefined), inactive.inactiveSavedKey({}));

    // Every setting of the section with a value is among them.
    for (const {key: name, type} of SECTION.settings) {
        assert.equal(SOURCE.includes(`'${name.toLowerCase()}'`), type !== 'custom', name);
    }
});

check('the card knows every field the server sends', () => {
    for (const block of ['inactiveStatus', 'inactiveNext', 'inactiveRename']) {
        const [, body] = `${API}\n${RULES}`.match(new RegExp(`type ${block} struct \\{([\\s\\S]*?)\\n\\}`));
        for (const [, field] of body.matchAll(/`json:"(\w+)/g)) {
            assert.match(SOURCE, new RegExp(`\\b${field}\\??: `), `${block}.${field}`);
        }
    }
    const [, entry] = RUN.match(/type inactiveEntry struct \{([\s\S]*?)\n\}/);
    for (const [, field] of entry.matchAll(/`json:"(\w+)/g)) {
        assert.match(SOURCE, new RegExp(`\\b${field}\\??: `), `inactiveEntry.${field}`);
    }
});

check('off by default, 30 and 60 days with a warning 7 days before each, and the help says what the server does with a small number', () => {
    assert.equal(setting('EnableInactiveAccounts').default, false);
    assert.equal(setting('InactiveDays').default, 30);
    assert.match(RULES, /inactiveDefaultDays\s+= 30\n/);
    assert.equal(setting('InactiveDeactivateDays').default, 60);
    assert.match(RULES, /inactiveDefaultDeactivateDays = 60\n/);
    assert.match(RULES, /inactiveMinDays\s+= 7\n/);
    assert.equal(setting('InactiveWarn').default, true);
    assert.equal(setting('InactiveWarnDays').default, 7);
    assert.match(WARN, /inactiveDefaultWarnDays = 7\n/);
    assert.match(WARN, /min\(days, c\.inactiveDays\(\)\/2\)/);
    assert.match(setting('InactiveWarnDays').help_text, /At most half of the days until the reset\. Blank or 0 is the default, 7\./);
    assert.match(setting('InactiveDays').help_text, /From 1 to 6 is taken as 7; blank or 0 is the default, 30\./);
    assert.match(setting('InactiveDeactivateDays').help_text, /From 1 to 6 is taken as 7; blank or 0 is the default, 60\./);
});

console.log(`check-inactive: ${checks} checks passed`);
