// The card of ntfy in the System Console, checked without a browser: the
// lines it shows for what the server sends (off, nothing sent yet, sending, a
// token that does not work, notices waiting, an address over http), the last
// notices and which of them can be taken back, what is wrong with a notice
// before it is sent, and the request it becomes. And that the names both
// sides use for kinds, fields and settings are the same.
//
// webapp/src/ntfyAdmin.ts imports nothing, so it is transpiled with the
// project's own TypeScript, imported from a data URL and run here; the card
// is read as text, to hold that it takes its words from there. Run from the
// project root (make check-webapp).

import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';

import * as ts from './typescript.mjs';

const read = (path) => readFileSync(new URL(`../${path}`, import.meta.url), 'utf8');
const SOURCE = read('webapp/src/ntfyAdmin.ts');
const CARD = read('webapp/src/components/AdminNtfy.tsx');
const TEST = read('webapp/src/components/AdminNtfyTest.tsx');
const EDITOR = read('webapp/src/components/AnnounceEditor.tsx');
const SETTINGS = read('webapp/src/adminSettings.ts');
const RULES = read('server/ntfy.go');
const API = read('server/ntfy_api.go');
const PACKAGE = read('server/ntfy/ntfy.go');
const SECTION = JSON.parse(read('plugin.json')).settings_schema.sections.find((s) => s.key === 'ntfy');

const out = ts.transpileModule(SOURCE, {
    compilerOptions: {module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2020},
    fileName: 'ntfyAdmin.ts',
});
const ntfy = await import(`data:text/javascript;base64,${Buffer.from(out.outputText).toString('base64')}`);

let checks = 0;
function check(name, run) {
    try {
        run();
        checks++;
    } catch (error) {
        console.error(`check-ntfy: ${name}`);
        throw error;
    }
}

const NOW = Date.UTC(2026, 11, 28, 12, 0);
const HOUR = 60 * 60 * 1000;
const status = (more) => ({
    on: true, host: 'ntfy.example.com', signIn: 'token', topic: 'Server', announceTopic: 'Members', sentAt: NOW - HOUR, waiting: [], log: [], now: NOW, ...more,
});
const texts = (s) => ntfy.ntfyLines(s).map((line) => line.text);
const draft = (more) => ({...ntfy.blankNtfyDraft(), title: 'Hello', ...more});

// The names of a Go struct's JSON fields.
const fieldsOf = (source, name) => {
    const body = source.match(new RegExp(`type ${name} struct \\{([\\s\\S]*?)\\n\\}`))[1];

    return Array.from(body.matchAll(/`json:"([A-Za-z_]+)/g), (match) => match[1]);
};

check('ntfyAdmin.ts imports nothing, so it can be run on its own', () => {
    assert.deepEqual(SOURCE.match(/^import .*$/gm) || [], []);
});

check('the card is registered under its setting, and plugin.json lists that setting as custom', () => {
    assert.match(SETTINGS, /\{key: 'ntfynotices', component: AdminNtfy\}/);
    assert.equal(SECTION.settings.find((s) => s.key === 'NtfyNotices').type, 'custom');
    assert.equal(SECTION.settings[0].key, 'EnableNtfy');
    assert.equal(SECTION.settings[0].type, 'bool');
    assert.match(CARD, /from '\.\.\/ntfyAdmin'/);
});

check('the card reads the fields the server sends, and sends the ones it reads', () => {
    const typed = (name) => Array.from(SOURCE.match(new RegExp(`export type ${name} = \\{([\\s\\S]*?)\\n\\};`))[1].matchAll(/^ {4}([A-Za-z]+)\??:/gm), (match) => match[1]);
    assert.deepEqual(typed('NtfyStatus').sort(), fieldsOf(API, 'ntfyStatus').sort());
    assert.deepEqual(Object.keys(ntfy.ntfyRequest(draft())).sort(), fieldsOf(API, 'ntfyWritten').sort());
    const buttons = ['view', 'http', 'copy'].map((action) => ({...ntfy.blankNtfyButton(), action, label: 'Go', target: 'x', headers: 'A: b', body: 'c'}));
    const known = fieldsOf(PACKAGE, 'Action');
    for (const action of ntfy.ntfyRequest(draft({buttons})).actions) {
        for (const field of Object.keys(action)) {
            assert.ok(known.includes(field), field);
        }
    }
});

check('every kind of notice the server sends has words, and there are no others', () => {
    const kinds = Array.from(RULES.matchAll(/^\tntfyKind[A-Za-z]+ += "([a-z]+)"$/gm), (match) => match[1]);
    assert.ok(kinds.length >= 8, `kinds read from server/ntfy.go: ${kinds}`);
    const worded = Array.from(SOURCE.match(/const KINDS[^{]*\{([\s\S]*?)\n\};/)[1].matchAll(/^ {4}([a-z]+):/gm), (match) => match[1]);
    assert.deepEqual(worded.sort(), kinds.sort());
});

check('off, it says how to switch it on and nothing else', () => {
    const off = status({on: false, problem: 'x'});
    assert.equal(ntfy.ntfyHead(off), 'No notices are sent.');
    assert.deepEqual(texts(off), ['Switch on Send notices to ntfy above, and save.']);
    assert.equal(SECTION.settings[0].display_name, 'Send notices to ntfy');
});

check('on, it says where notices go and with which sign-in, never the token', () => {
    assert.equal(ntfy.ntfyHead(status()), 'Notices go to ntfy.');
    assert.deepEqual(texts(status()), ['To the topic Server, announcements to Members, on ntfy.example.com. The access token comes from the setting.']);
    assert.deepEqual(texts(status({announceTopic: 'Server', signIn: 'file'})), ['To the topic Server, on ntfy.example.com. The access token comes from the file under Advanced.']);
    assert.ok(!fieldsOf(API, 'ntfyStatus').some((field) => /token|password|secret/i.test(field)));
});

check('before the first notice it asks for a test, which is above it', () => {
    const fresh = status({sentAt: undefined});
    assert.equal(ntfy.ntfyHead(fresh), 'Nothing has been sent yet.');
    assert.equal(texts(fresh).at(-1), 'Press Send a test above to see whether one arrives on your phone.');
    const early = status({sentAt: undefined, log: [{id: 'a', kind: 'test', server: 'ntfy.example.com', topic: 'Server', title: 'a test', at: NOW}]});
    assert.equal(ntfy.ntfyHead(early), 'Only a test has been sent yet.', 'one from before the settings were saved');
    assert.ok(!texts(early).some((text) => text.includes('Send a test')));
    for (const more of [{error: 'No.'}, {server: 'ntfy.sh'}, {topic: 'other'}]) {
        const never = status({sentAt: undefined, log: [{...early.log[0], ...more}]});
        assert.equal(ntfy.ntfyHead(never), 'Nothing has been sent yet.', JSON.stringify(more));
        assert.ok(texts(never).some((text) => text.includes('Send a test')));
    }
    const keys = SECTION.settings.map((s) => s.key);
    assert.ok(keys.indexOf('NtfyTest') < keys.indexOf('NtfyNotices'));
    assert.match(TEST, />\{'Send a test'\}</);
});

check('a problem and trouble come first, as errors, with the server’s own words', () => {
    const wrong = ntfy.ntfyLines(status({problem: 'There is no ntfy server.', host: undefined}));
    assert.deepEqual(wrong[0], {text: 'There is no ntfy server.', tone: 'error'});
    assert.equal(wrong.length, 1);
    const trouble = status({trouble: {since: NOW - HOUR, at: NOW, words: 'ntfy does not know this access token.', told: false}, waiting: [{id: 'a', kind: 'updates', title: 'x', at: NOW}]});
    assert.equal(ntfy.ntfyHead(trouble), 'Notices do not get through just now.');
    assert.match(texts(trouble)[0], /^Since .*: ntfy does not know this access token\.$/);
    assert.equal(ntfy.ntfyLines(trouble)[0].tone, 'error');
    assert.equal(texts(trouble)[1], '1 notice waits, and is tried again for a day.');
    assert.equal(texts(status({waiting: [1, 2].map((id) => ({id: String(id), kind: 'updates', title: 'x', at: NOW}))}))[0], '2 notices wait, and are tried again for a day.');
});

check('what holds up one topic is said of that topic, and the rest goes on', () => {
    const typed = status({announceProblem: 'No such topic.'});
    assert.equal(ntfy.ntfyHead(typed), 'Some notices do not get through.');
    assert.deepEqual(ntfy.ntfyLines(typed)[0], {text: 'Announcements cannot go out: No such topic.', tone: 'error'});
    const refused = status({sentAt: undefined, adminsTrouble: {since: NOW, at: NOW, words: 'Not allowed.'}});
    assert.match(texts(refused)[0], /^Notices for the admins have not got through since .*: Not allowed\.$/);
    assert.ok(!texts(refused).some((text) => text.includes('Send a test')));
    assert.equal(ntfy.ntfyLines(status({announceProblem: 'a', announceTrouble: {since: NOW, at: NOW, words: 'a'}})).filter((line) => line.tone === 'error').length, 1, 'not twice');
});

check('while something waits the card looks again', () => {
    const waiting = [{id: 'a', kind: 'updates', title: 'x', at: NOW}];
    assert.equal(ntfy.ntfyMayChange(status()), false);
    assert.equal(ntfy.ntfyMayChange(status({waiting})), true);
    assert.equal(ntfy.ntfyMayChange(status({waiting, on: false})), false);
});

check('an address over http to another machine is a warning', () => {
    const line = ntfy.ntfyLines(status({plain: true})).find((l) => l.tone === 'warning');
    assert.match(line.text, /unencrypted to ntfy\.example\.com/);
    assert.match(line.text, /^An http:\/\/ address works/, 'nobody is to think that it does not');
    const troubled = ntfy.ntfyLines(status({plain: true, trouble: {since: 1, words: 'The ntfy server cannot be reached.'}}));
    assert.ok(troubled.some((l) => l.tone === 'warning' && l.text.startsWith('The address is http://')));
    assert.ok(!troubled.some((l) => l.text.includes('works')), 'that it works is not said beside an error');
    const tone = (host) => ntfy.ntfyLines(status({plain: true, host})).find((l) => l.text.includes('unencrypted')).tone;
    for (const host of ['10.0.0.7', '172.16.4.2:2586', '172.31.4.2', '192.168.1.20:2586', '[fd00::7]:2586']) {
        assert.equal(tone(host), 'quiet', `${host} is on their own network`);
    }
    for (const host of ['172.32.4.2', '192.169.1.20', '203.0.113.7:80', '10.example.com', '10.0.0.7.example.com', '[2001:db8::7]']) {
        assert.equal(tone(host), 'warning', host);
    }
});

check('the last notices: where, who, what came of them, and which can be taken back', () => {
    const entry = {id: 'a', kind: 'admin', server: 'ntfy.example.com', topic: 'Server', title: 'x', at: NOW, byName: 'anna'};
    const canTakeBack = (more) => ntfy.ntfyCanTakeBack({...entry, ...more}, status());
    assert.match(ntfy.ntfyEntryLine(entry), / \u00b7 Written here \u00b7 Server \u00b7 @anna$/);
    assert.equal(ntfy.ntfyEntryNote(entry, NOW), '');
    assert.equal(canTakeBack({}), true);
    assert.equal(canTakeBack({server: 'ntfy.sh'}), false, 'only the server that took it can');
    assert.match(ntfy.ntfyEntryNote({...entry, due: NOW + HOUR}, NOW), /^Goes out on /);
    assert.equal(ntfy.ntfyEntryNote({...entry, due: NOW - HOUR}, NOW), '');
    assert.match(ntfy.ntfyEntryNote({...entry, back: NOW}, NOW), /^Taken back on /);
    assert.equal(canTakeBack({back: NOW}), false);
    assert.equal(ntfy.ntfyEntryNote({...entry, error: 'No.'}, NOW), 'Not sent: No.');
    assert.equal(canTakeBack({error: 'No.'}), false);
    assert.match(CARD, /key=\{rowKey\(entry\)\}/, 'a row stays the same one when another comes above it');
    assert.match(CARD, /retractNtfy\(entry\.id, entry\.topic\)/);
    assert.equal(ntfy.ntfyTopicHint(status()), 'Empty is Server. Announcements go to Members.');
    assert.equal(ntfy.ntfyTopicHint(status({announceTopic: 'Server'})), 'Empty is Server.');
    assert.equal(ntfy.ntfyTopicHint(status({topic: '', adminsProblem: 'Enter a topic.'})), 'Enter one: the topic for the admins is missing or not valid. Announcements go to Members.');
});

check('the test is beside the settings it tests, and sends the ones that are not saved', () => {
    assert.match(SETTINGS, /\{key: 'ntfytest', component: AdminNtfyTest\}/);
    const keys = SECTION.settings.map((s) => s.key);
    const tried = Array.from(API.match(/\tway := struct \{([\s\S]*?)\n\t\}\{/)[1].matchAll(/^\t\t([A-Za-z]+) +\*/gm), (match) => match[1]);
    assert.deepEqual(keys.slice(0, keys.indexOf('NtfyTest')), tried, 'every setting above it is one the server tests with');
    assert.match(TEST, /const changes = useUnsaved\('ntfy'\);/);
    assert.match(TEST, /testNtfy\(changes\)/);
    // No unsaved changes before an edit and none after its save look the same,
    // so what is compared is whether anything changed since, not with what.
    assert.match(TEST, /const now = JSON\.stringify\(changes\);\s+React\.useEffect\(\(\) => \{\s+page\.current\+\+;\s+setTested\(\{\}\);\s+\}, \[now\]\);/);
    assert.match(TEST, /if \(page\.current === sent\) \{\s+setTested\(answer\);/);
});

check('what a test came to is said in the server’s words, and the last notices are read again', () => {
    const fields = Array.from(SOURCE.match(/export type NtfyTested = \{(.*)\};/)[1].matchAll(/([a-z]+)\?:/g), (match) => match[1]);
    assert.deepEqual(fields, ['done', 'failed']);
    assert.deepEqual(fields.filter((field) => !fieldsOf(API, 'ntfyTested').includes(field)), []);
    let told = 0;
    const stop = ntfy.onNtfyTested(() => told++);
    ntfy.ntfyWasTested();
    stop();
    ntfy.ntfyWasTested();
    assert.equal(told, 1);
    assert.match(TEST, /ntfyWasTested\(\)/);
    assert.match(CARD, /onNtfyTested\(load\)/);
});

check('what is wrong with a notice is said before it is sent', () => {
    const wrong = (more) => ntfy.ntfyDraftProblem(draft(more), NOW);
    assert.equal(wrong({}), '');
    assert.equal(wrong({title: '', message: 'Only words'}), '');
    assert.equal(wrong({title: ' ', message: ''}), 'Write a title or a message.');
    assert.equal(wrong({message: 'é'.repeat(2000)}), '');
    assert.equal(wrong({message: 'é'.repeat(2001)}), 'The message is too long.', 'counted in bytes, as the server does');
    assert.match(PACKAGE, new RegExp(`MaxMessage += ${ntfy.NTFY_MOST_BYTES}\\b`));
    assert.match(PACKAGE, new RegExp(`MaxActions += ${ntfy.NTFY_MOST_BUTTONS}\\b`));
    const local = (ms) => new Date(ms - new Date(ms).getTimezoneOffset() * 60000).toISOString().slice(0, 16);
    assert.equal(wrong({at: local(NOW + HOUR)}), '');
    assert.match(wrong({at: local(NOW - HOUR)}), /^ntfy sends a notice later only/);
    assert.match(wrong({at: local(NOW + 73 * HOUR)}), /^ntfy sends a notice later only/);
    assert.match(wrong({at: local(NOW + HOUR), email: 'a@example.com'}), /neither by email nor by phone call/);
    assert.match(wrong({at: local(NOW + HOUR), notKept: true}), /always keeps it/);
    assert.ok(API.includes(wrong({at: local(NOW + HOUR), call: '+15551234567'})), 'in the words of the server');
    const button = (more) => wrong({buttons: [{...ntfy.blankNtfyButton(), label: 'Go', target: 'https://example.com', ...more}]});
    assert.equal(button({}), '');
    assert.equal(button({label: ''}), 'Give every button a label and an address.');
    assert.equal(button({action: 'copy', target: ''}), 'Give every button a label and the text it copies.');
    assert.equal(button({action: 'http', headers: 'A: b\n\nC: d'}), '');
    assert.equal(button({action: 'http', headers: 'A b'}), 'Write each header on a line of its own, as Name: value.');
});

check('a long message says how much room is left', () => {
    assert.equal(ntfy.ntfyRoom('x'.repeat(3200)), '');
    assert.equal(ntfy.ntfyRoom('x'.repeat(3999)), 'Room for 1 more byte.');
    assert.equal(ntfy.ntfyRoom('x'.repeat(4002)), 'Too long by 2 bytes.');
});

check('a draft becomes the request the server reads', () => {
    const request = ntfy.ntfyRequest(draft({
        topic: ' Members ',
        tags: 'tada, , server ',
        buttons: [
            {...ntfy.blankNtfyButton(), label: ' Go ', target: ' https://example.com ', headers: 'A: b', body: 'left behind'},
            {...ntfy.blankNtfyButton(), action: 'copy', label: 'Code', target: ' 12 34 '},
            {...ntfy.blankNtfyButton(), action: 'http', label: 'Do', target: 'https://example.com', headers: 'A: b: c\nD:e', body: '{}', method: 'PUT', clear: true},
        ],
    }));
    assert.match(request.id, /^[a-z0-9]{26}$/);
    assert.notEqual(request.id, ntfy.ntfyRequest(draft()).id, 'each draft has its own');
    assert.equal(request.topic, 'Members');
    assert.equal(request.at, 0);
    assert.equal(request.priority, 3);
    assert.deepEqual(request.tags, ['tada', 'server']);
    assert.deepEqual(request.actions, [
        {action: 'view', label: 'Go', clear: false, url: 'https://example.com'},
        {action: 'copy', label: 'Code', clear: false, value: ' 12 34 '},
        {action: 'http', label: 'Do', clear: true, url: 'https://example.com', method: 'PUT', headers: {A: 'b: c', D: 'e'}, body: '{}'},
    ]);
});

check('a draft with anything in it is not thrown away at one press', () => {
    assert.equal(ntfy.ntfyWritten(ntfy.blankNtfyDraft()), false);
    for (const more of [{}, {title: '', message: 'x'}, {title: '', priority: 5}, {title: '', buttons: [ntfy.blankNtfyButton()]}, {title: '', email: 'a'}]) {
        assert.equal(ntfy.ntfyWritten(draft(more)), true);
    }
    assert.match(CARD, /confirm\.press\('cancel'/);
});

check('Send does not become Write a notice under a key that is still down', () => {
    const pills = CARD.slice(CARD.indexOf("<div className='vntv-admin-actions'>"), CARD.indexOf('<AdminStatus'));
    assert.deepEqual(Array.from(pills.matchAll(/<AdminPill\s+key='([a-z]+)'/g), (match) => match[1]), ['send', 'cancel', 'write', 'refresh']);
    assert.equal(pills.match(/<AdminPill/g).length, 4);
});

check('half a date and time is not taken for now', () => {
    assert.match(CARD, /when\.current\?\.validity\.badInput/);
    assert.match(CARD, /type='datetime-local'\s+inputRef=\{whenRef\}/);
});

check('the card reads the server again when the saved settings change', () => {
    const settings = {enablentfy: true, ntfyserver: 'https://ntfy.example.com', ntfytopic: 'Server', ntfyannouncetopic: '', ntfytoken: '', ntfyusername: '', ntfytokenfile: ''};
    const before = ntfy.ntfySavedKey(settings);
    for (const key of Object.keys(settings)) {
        assert.notEqual(ntfy.ntfySavedKey({...settings, [key]: 'other'}), before, key);
        assert.ok(SECTION.settings.some((s) => s.key.toLowerCase() === key), key);
    }
    assert.equal(ntfy.ntfySavedKey({...settings, enableclips: true}), before);
    assert.equal(typeof ntfy.ntfySavedKey(undefined), 'string');
});

check('an announcement can be sent to ntfy too, and says what it needs while ntfy is off', () => {
    assert.match(EDITOR, /label='Also send it to ntfy'/);
    assert.match(EDITOR, /Needs Send notices to ntfy, in the ntfy section of these settings\./);
    assert.match(read('webapp/src/components/AdminAnnouncements.tsx'), /ntfy=\{Boolean\(settings \? settings\.enablentfy : list\.ntfy\)\}/);
});

console.log(`check-ntfy: ${checks} checks passed`);
