// The Announcements card in the System Console, checked without a browser:
// the editor's sentences are the server's own, word for word; the preview
// is the message and the card exactly as the server posts them (who is
// notified first, nobody for a test, what is typed trimmed as the server
// trims it, the card's fallback taken in the server's order); the warning
// for a link only an app opens; what the editor refuses before Save, in the
// server's order; the moment a date and time is in a zone, across summer
// time, and a one-time time already gone; the words for a schedule, for
// each line of the history and for what Post now and Resume did; the Delete
// confirmation; the preview's order, field titles and line breaks; and the
// editor's boxes for the text and a field's value, which take a line break.
//
// webapp/src/announceLogic.ts imports nothing, so it is transpiled with the
// project's own TypeScript, imported from a data URL and run here; the
// preview and the editor are drawn with the panel's React; the server's
// files, the card and the styles are read as text. Run from the project
// root (make check-webapp).

import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {createRequire} from 'node:module';

import * as ts from './typescript.mjs';

const require = createRequire(import.meta.url);

const read = (path) => readFileSync(new URL(path, import.meta.url), 'utf8');
const SOURCE = read('../webapp/src/announceLogic.ts');
const EDITOR = read('../webapp/src/components/AnnounceEditor.tsx');
const PREVIEW = read('../webapp/src/components/AnnouncePreview.tsx');
const ADMIN = read('../webapp/src/components/AdminAnnouncements.tsx');
const SERVER = read('../server/announce.go') + read('../server/announce_schedule.go') + read('../server/announce_api.go');
const SETTINGS = read('../webapp/src/adminSettings.ts');

const out = ts.transpileModule(SOURCE, {
    compilerOptions: {module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2020},
    fileName: 'announceLogic.ts',
});
const LOGIC_URL = `data:text/javascript;base64,${Buffer.from(out.outputText).toString('base64')}`;
const logic = await import(LOGIC_URL);
const STYLES = read('../webapp/src/styles.ts');

// The preview itself, drawn to HTML with the panel's own React: its imports
// point at announceLogic.ts above and at the project's React.
const React = require('../webapp/node_modules/react');
const {renderToStaticMarkup} = require('../webapp/node_modules/react-dom/server');
const previewOut = ts.transpileModule(PREVIEW, {
    compilerOptions: {module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2020, jsx: ts.JsxEmit.React},
    fileName: 'AnnouncePreview.tsx',
});
const previewSource = previewOut.outputText.
    replace(/from '\.\.\/announceLogic'/, `from '${LOGIC_URL}'`).
    replace(/from 'react'/, `from '${new URL('../webapp/node_modules/react/index.js', import.meta.url).href}'`);
const {AnnouncePreview} = await import(`data:text/javascript;base64,${Buffer.from(previewSource).toString('base64')}`);
globalThis.window = globalThis.window || {};
const drawPreview = (announcement) => renderToStaticMarkup(React.createElement(AnnouncePreview, {announcement, botName: 'Matty', origin: 'https://chat.example.test'}));

let checks = 0;
function check(name, run) {
    try {
        run();
        checks++;
    } catch (error) {
        console.error(`check-announce: ${name}`);
        throw error;
    }
}

// A Go string constant's value.
function goText(name) {
    const found = SERVER.match(new RegExp(`\\b${name}\\s*=\\s*"((?:[^"\\\\]|\\\\.)*)"`));
    assert.ok(found, `the server has ${name}`);

    return JSON.parse(`"${found[1]}"`);
}

const draft = (fields = {}) => ({
    ...logic.blankAnnouncement('Europe/London', '2027-01-11'),
    name: 'Weekly reminder',
    channels: ['c1'],
    message: 'Update Matty this week.',
    ...fields,
});

check('announceLogic.ts imports nothing, so it can be run on its own', () => {
    assert.deepEqual(SOURCE.match(/^import .*$/gm) || [], []);
});

check('the card is registered as the Announcements setting', () => {
    assert.match(SETTINGS, /\{key: 'announcements', component: AdminAnnouncements\}/);
    const manifest = JSON.parse(read('../plugin.json'));
    const section = manifest.settings_schema.sections.find((s) => s.key === 'announcements');
    assert.ok(section, 'plugin.json has the Announcements section');
    assert.deepEqual(section.settings.map((s) => [s.key, s.type]), [['EnableAnnouncements', 'bool'], ['Announcements', 'custom']]);
    assert.equal(section.settings[0].default, false);
});

check('every sentence the editor says before Save is the server’s, word for word', () => {
    const pairs = {
        name: 'announceNameText',
        nameLong: 'announceNameLongText',
        empty: 'announceEmptyText',
        channels: 'announceChannelsText',
        manyChannels: 'announceManyChannels',
        mention: 'announceMentionText',
        color: 'announceColorText',
        titleLink: 'announceTitleLinkText',
        authorLink: 'announceAuthorLinkText',
        cardLink: 'announceCardLinkText',
        picture: 'announcePictureText',
        fields: 'announceFieldsText',
        zone: 'announceZoneText',
        date: 'announceDateText',
        time: 'announceTimeText',
        every: 'announceEveryText',
        weekdays: 'announceWeekdaysText',
        end: 'announceEndText',
        past: 'announcePastText',
        noTimeLeft: 'announceNoTimeLeftText',
        appLink: 'announceAppLinkText',
        obtainium: 'announceObtainiumText',
        keptReplies: 'announceKeptRepliesText',
    };
    assert.deepEqual(Object.keys(logic.ANNOUNCE_TEXT).sort(), Object.keys(pairs).sort());
    for (const [key, name] of Object.entries(pairs)) {
        assert.equal(logic.ANNOUNCE_TEXT[key], goText(name), key);
    }
});

check('the message notifies as chosen, first, and a test notifies nobody', () => {
    assert.equal(logic.messageOf(draft()), 'Update Matty this week.');
    assert.equal(logic.messageOf(draft({notify: 'here'})), '@here\nUpdate Matty this week.');
    assert.equal(logic.messageOf(draft({notify: 'channel'})), '@channel\nUpdate Matty this week.');
    assert.equal(logic.messageOf(draft({notify: 'channel'}), true), 'Update Matty this week.');
    assert.equal(logic.messageOf(draft({notify: 'here', message: '  \n'})), '@here');
    assert.equal(logic.messageOf(draft({message: 'Hello  \n\n'})), 'Hello');

    // The server's own rule, read from it, so the two cannot drift.
    assert.match(SERVER, /mention = "@here"/);
    assert.match(SERVER, /mention = "@channel"/);
    assert.match(SERVER, /return mention \+ "\\n" \+ a\.Message/);
});

check('the card is the message attachment the server posts, trimmed as it trims', () => {
    assert.equal(logic.attachmentOf(draft()), null, 'no card, none');
    const card = logic.attachmentOf(draft({
        message: '',
        card: {
            color: ' #1c58d9 ',
            authorName: ' Alice ',
            authorIcon: 'https://example.com/alice.png',
            title: '  ',
            text: 'Read **this**.  \n',
            fields: [{title: ' When ', value: 'Monday', short: true}, {title: ' ', value: ' \n'}],
            thumb: 'https://example.com/thumb.png',
        },
    }));
    assert.deepEqual(card, {
        fallback: 'Read **this**.',
        color: '#1c58d9',
        pretext: '',
        author_name: 'Alice',
        author_icon: 'https://example.com/alice.png',
        author_link: '',
        title: '',
        title_link: '',
        text: 'Read **this**.',
        fields: [{title: 'When', value: 'Monday', short: true}],
        image_url: '',
        thumb_url: 'https://example.com/thumb.png',
        footer: '',
        footer_icon: '',
    });

    // The fallback in the server's order: title, pretext, text, author,
    // message, name; at most 300 characters.
    assert.match(SERVER, /\[\]string\{c\.Title, c\.Pretext, c\.Text, c\.AuthorName, a\.Message, a\.Name\}/);
    assert.equal(logic.attachmentOf(draft({card: {footer: 'Vic Admin'}})).fallback, 'Update Matty this week.');
    assert.equal(logic.attachmentOf(draft({message: '', card: {footer: 'Vic Admin'}})).fallback, 'Weekly reminder');
    assert.equal(logic.attachmentOf(draft({card: {title: 'T', pretext: 'P'}})).fallback, 'T');
    assert.equal(Array.from(logic.attachmentOf(draft({card: {title: 'é'.repeat(400)}})).fallback).length, 300);

    // A field with a title and no value, or the other way round, is kept;
    // one with neither is dropped, as the server's tidy drops it.
    assert.match(SERVER, /if field\.Title != "" \|\| field\.Value != ""/);
});

check('a link only an app opens is warned of in the server’s words, Obtainium with its own advice', () => {
    assert.deepEqual(logic.linkWarnings('See [docs](https://example.com), [mail](mailto:erin@example.com) and http://example.com'), []);
    assert.deepEqual(logic.linkWarnings('[Add](https://apps.example.com/redirect.html?r=obtainium://add/https://example.com/app)'), [],
        'the https link that opens Obtainium is what the warning asks for');
    assert.equal(logic.linkWarnings('https://example.com/?r=fdroid://repo obtainium://add/example.com').length, 1);
    assert.equal(logic.linkWarnings('[https://example.com](tel:+1234)').length, 1, 'one whose words are a web link');
    assert.deepEqual(logic.linkWarnings('[Add](obtainium://add/https://example.com/app)'), [
        `${goText('announceAppLinkText').replace('%s', 'obtainium')} ${goText('announceObtainiumText')}`,
    ]);
    assert.deepEqual(logic.linkWarnings('Open steam://run/1 or [x](Zoommtg:join)', 'and steam://again'), [
        goText('announceAppLinkText').replace('%s', 'steam'),
        goText('announceAppLinkText').replace('%s', 'zoommtg'),
    ]);
    assert.deepEqual(logic.markedTexts(draft({card: {pretext: 'p', text: 't', fields: [{title: 'f', value: 'v'}]}})),
        ['Update Matty this week.', 'p', 't', 'v']);

    // The same pattern as the server's.
    // A slash in a JavaScript pattern is written \/, which is the same.
    const unslash = (pattern) => pattern.replace(/\\\//g, '/');
    const goPattern = SERVER.match(/announceLinkSchemeRE = regexp\.MustCompile\(`([^`]*)`\)/)[1];
    assert.equal(unslash(SOURCE.match(/^const SCHEME = \/(.*)\/g;$/m)[1]), goPattern, 'the same link pattern');
    const goMention = SERVER.match(/announceMentionRE = regexp\.MustCompile\(`\(\?i\)([^`]*)`\)/)[1];
    assert.equal(unslash(SOURCE.match(/^const MENTION = \/(.*)\/iu;$/m)[1]), goMention, 'the same mention pattern');
});

check('what the editor refuses before Save, in the server’s order and words', () => {
    const T = logic.ANNOUNCE_TEXT;
    const problem = (fields) => logic.draftProblem(draft(fields));
    assert.equal(problem({}), '');
    assert.equal(problem({name: '  '}), T.name);
    assert.equal(problem({name: 'x'.repeat(81)}), T.nameLong);
    assert.equal(problem({channels: []}), T.channels);
    assert.equal(problem({channels: Array.from({length: 21}, (_, i) => `c${i}`)}), T.manyChannels);
    assert.equal(problem({message: ' \n'}), T.empty);
    assert.equal(problem({message: 'Hi @here'}), T.mention);
    assert.equal(problem({message: 'Hi @ALL!'}), T.mention);
    assert.equal(problem({message: 'Mail vic@here.example.com'}), '');
    // Mattermost trims these marks off a word, so each still notifies.
    assert.equal(problem({message: 'Reminder for _@channel_: update'}), T.mention);
    assert.equal(problem({message: 'Reminder -@here update'}), T.mention);
    assert.equal(problem({card: {text: 'See .@all'}}), T.mention);
    // Mattermost also trims these marks off the end of a word.
    assert.equal(problem({message: 'Update @channel: now'}), T.mention);
    assert.equal(problem({message: 'Thanks @all.'}), T.mention);
    assert.equal(problem({message: 'Hi @here-'}), T.mention);
    assert.equal(problem({message: 'Hi @channel, look'}), T.mention);
    assert.equal(problem({message: 'Anyone @here?'}), T.mention);
    assert.equal(problem({message: '(@ALL)'}), T.mention);
    assert.equal(problem({card: {text: '@channel look'}}), T.mention);
    assert.equal(problem({card: {color: 'blue'}}), T.color);
    assert.equal(problem({card: {fields: Array.from({length: 26}, () => ({title: 'a', value: 'b'}))}}), T.fields);
    assert.equal(problem({card: {titleLink: 'https://example.com'}}), T.titleLink);
    assert.equal(problem({card: {authorLink: 'https://example.com'}}), T.authorLink);
    assert.equal(problem({card: {title: 'Get it', titleLink: 'obtainium://add/x'}}), T.cardLink);
    assert.equal(problem({card: {title: 'Get it', titleLink: 'http://example.com'}}), '');

    const when = (schedule) => problem({schedule: {...draft().schedule, ...schedule}});
    assert.equal(when({zone: ''}), T.zone);
    assert.equal(when({zone: 'local'}), T.zone);
    assert.equal(when({date: '2027-1-1'}), T.date);
    assert.equal(when({time: '9:00'}), T.time);
    assert.equal(when({time: '24:00'}), T.time);
    assert.equal(when({kind: 'days', every: 0}), T.every);
    assert.equal(when({kind: 'days', every: 366}), T.every);
    assert.equal(when({kind: 'days', every: 365}), '');
    assert.equal(when({kind: 'weekly', weekdays: []}), T.weekdays);
    assert.equal(when({kind: 'weekly', end: '2027-01-10'}), T.end);
    assert.equal(when({kind: 'weekly', end: 'soon'}), T.end);
    assert.equal(when({kind: 'once', end: '2027-01-10'}), '', 'a one-time announcement has no last day');

    // The test button needs the message and the card alone.
    assert.equal(logic.contentProblem(draft({name: ''})), '');
});

check('a date and time is a moment in its zone, across summer time, a skipped time moved on, a repeated time the first', () => {
    const at = (date, time, zone) => new Date(logic.zonedMoment(date, time, zone)).toISOString();
    assert.equal(at('2027-01-11', '09:00', 'Europe/London'), '2027-01-11T09:00:00.000Z');
    assert.equal(at('2027-07-11', '09:00', 'Europe/London'), '2027-07-11T08:00:00.000Z');
    assert.equal(at('2027-03-14', '09:00', 'America/New_York'), '2027-03-14T13:00:00.000Z');
    assert.equal(at('2027-03-13', '09:00', 'America/New_York'), '2027-03-13T14:00:00.000Z');
    // A time the clock skips moves on as far as the clock jumped, west and
    // east of UTC, the same moments the server takes
    // (TestAnAnnouncementAtATimeTheClockSkipsStillPostsThatDay).
    assert.equal(at('2027-03-14', '02:30', 'America/New_York'), '2027-03-14T07:30:00.000Z');
    assert.equal(at('2027-03-28', '01:30', 'Europe/London'), '2027-03-28T01:30:00.000Z');
    assert.equal(at('2027-03-28', '02:30', 'Europe/Berlin'), '2027-03-28T01:30:00.000Z');
    assert.equal(at('2027-10-03', '02:30', 'Australia/Sydney'), '2027-10-02T16:30:00.000Z');
    assert.equal(at('2027-09-26', '02:30', 'Pacific/Auckland'), '2027-09-25T14:30:00.000Z');
    // Where the clock skips two hours, the time is two hours on.
    assert.equal(at('2027-03-28', '02:30', 'Antarctica/Troll'), '2027-03-28T02:30:00.000Z');
    // An ordinary time just after the clock goes forward keeps its time.
    assert.equal(at('2027-03-28', '03:30', 'Europe/London'), '2027-03-28T02:30:00.000Z');
    assert.equal(at('2027-03-28', '04:30', 'Europe/Berlin'), '2027-03-28T02:30:00.000Z');
    assert.equal(at('2027-10-03', '04:30', 'Australia/Sydney'), '2027-10-02T17:30:00.000Z');
    assert.equal(at('2027-09-26', '04:30', 'Pacific/Auckland'), '2027-09-25T15:30:00.000Z');
    // A time that comes twice on the day they go back is the first, as the
    // server takes it (TestAnAnnouncementAtATimeTheClockPassesTwicePostsTheFirstTime).
    assert.equal(at('2027-11-07', '01:30', 'America/New_York'), '2027-11-07T05:30:00.000Z');
    assert.equal(at('2027-10-31', '01:30', 'Europe/London'), '2027-10-31T00:30:00.000Z');
    assert.equal(at('2027-10-31', '02:30', 'Europe/Berlin'), '2027-10-31T00:30:00.000Z');
    assert.equal(at('2027-04-04', '02:30', 'Australia/Sydney'), '2027-04-03T15:30:00.000Z');
    assert.equal(at('2027-04-04', '02:30', 'Pacific/Auckland'), '2027-04-03T13:30:00.000Z');
    // Where the clock goes back half an hour.
    assert.equal(at('2027-04-04', '01:45', 'Australia/Lord_Howe'), '2027-04-03T14:45:00.000Z');
    // An ordinary time just after the clock goes back keeps its time.
    assert.equal(at('2027-10-31', '02:30', 'Europe/London'), '2027-10-31T02:30:00.000Z');
    assert.equal(at('2027-10-31', '03:30', 'Europe/Berlin'), '2027-10-31T02:30:00.000Z');
    assert.equal(at('2027-04-04', '03:30', 'Australia/Sydney'), '2027-04-03T17:30:00.000Z');
    assert.equal(at('2027-04-04', '03:30', 'Pacific/Auckland'), '2027-04-03T15:30:00.000Z');
    assert.equal(at('2027-04-04', '02:30', 'Australia/Lord_Howe'), '2027-04-03T16:00:00.000Z');
    assert.ok(Number.isNaN(logic.zonedMoment('2027-01-11', '09:00', 'Nowhere/Atall')));
});

check('a schedule whose times are all gone is said before Save, for new ones and changed schedules', () => {
    const now = Date.parse('2027-01-11T12:00:00Z');
    const once = {kind: 'once', zone: 'Europe/London', date: '2027-01-11', time: '11:59'};
    assert.equal(logic.timeProblem(once, now), logic.ANNOUNCE_TEXT.past);
    assert.equal(logic.timeProblem({...once, time: '12:00'}, now), '');
    assert.equal(logic.timeProblem({...once, zone: 'America/New_York'}, now), '', 'New York is five hours behind');
    const weekly = {kind: 'weekly', zone: 'Europe/London', date: '2027-01-01', time: '09:00', weekdays: [1], end: '2027-01-10'};
    assert.equal(logic.timeProblem(weekly, now), logic.ANNOUNCE_TEXT.noTimeLeft);
    assert.equal(logic.timeProblem({...weekly, end: ''}, now), '');
    assert.match(EDITOR, /const scheduleChanged = draft\.id === '' \|\| JSON\.stringify\(draft\.schedule\) !== JSON\.stringify\(initial\.schedule\);/);
    assert.match(EDITOR, /draftProblem\(draft\) \|\| \(scheduleChanged \? timeProblem\(draft\.schedule, Date\.now\(\)\) : ''\)/);
});

check('a new one starts today at 09:00 in the admin’s zone, weekly on today; a duplicate is new', () => {
    const blank = logic.blankAnnouncement('America/New_York', '2027-01-13');
    assert.deepEqual(blank.schedule, {kind: 'weekly', zone: 'America/New_York', date: '2027-01-13', time: '09:00', every: 7, weekdays: [3]});
    assert.equal(blank.notify, '', '@here and @channel are off');
    assert.equal(blank.removePrevious, false);
    assert.equal(blank.pinNewest, false);
    assert.equal(blank.ntfy, false, 'it goes to ntfy only when an admin says so');
    const copy = logic.duplicateOf({...draft(), id: 'abc', paused: true, dueFrom: 5});
    assert.equal(copy.id, '');
    assert.equal(copy.paused, false);
    assert.equal(copy.dueFrom, undefined);
    assert.equal(copy.name, 'Weekly reminder (copy)');
});

check('a schedule and a history line in plain words', () => {
    assert.equal(logic.scheduleWords({kind: 'weekly', zone: 'Europe/London', date: '2027-01-01', time: '09:00', weekdays: [4, 1], end: '2027-03-01'}),
        'Every Monday and Thursday at 09:00, Europe/London, until 2027-03-01');
    assert.equal(logic.scheduleWords({kind: 'days', zone: 'Europe/London', date: '2027-01-01', time: '18:30', every: 1}),
        'Every day at 18:30 from 2027-01-01, Europe/London');
    assert.equal(logic.scheduleWords({kind: 'days', zone: 'UTC', date: '2027-01-01', time: '18:30', every: 3}),
        'Every 3 days at 18:30 from 2027-01-01, UTC');
    assert.equal(logic.scheduleWords({kind: 'days', zone: 'Europe/London', date: '2027-01-09', time: '12:00', every: 14}),
        'Every 2 weeks on Saturday at 12:00 from 2027-01-09, Europe/London');
    assert.equal(logic.scheduleWords({kind: 'days', zone: 'UTC', date: '2027-01-01', time: '18:30', every: 7, end: '2027-02-01'}),
        'Every Friday at 18:30 from 2027-01-01, UTC, until 2027-02-01');
    assert.equal(logic.scheduleWords({kind: 'days', zone: 'UTC', date: '', time: '18:30', every: 14}),
        'Every 14 days at 18:30 from , UTC', 'a day not chosen yet names no weekday');
    const month = (date) => logic.scheduleWords({kind: 'monthly', zone: 'Europe/London', date, time: '12:00'});
    assert.equal(month('2027-02-06'), 'Every month on the first Saturday at 12:00 from 2027-02-06, Europe/London');
    assert.equal(month('2027-02-09'), 'Every month on the second Tuesday at 12:00 from 2027-02-09, Europe/London');
    assert.equal(month('2027-02-22'), 'Every month on the fourth Monday at 12:00 from 2027-02-22, Europe/London');
    assert.equal(month('2027-01-29'), 'Every month on the last Friday at 12:00 from 2027-01-29, Europe/London');
    assert.equal(month(''), 'Every month at 12:00 from , Europe/London', 'a day not chosen yet names no weekday');
    assert.equal(logic.scheduleWords({kind: 'once', zone: 'UTC', date: '2027-01-01', time: '18:30', end: '2027-02-01'}),
        'Once, on 2027-01-01 at 18:30, UTC');

    const at = Date.parse('2027-01-11T09:00:00Z');
    const line = (copy) => logic.copyWords({at, ...copy}, 'Villa / Town Square', 'Europe/London');
    assert.equal(line({state: 'posted', how: 'scheduled'}), 'Mon 11 Jan, 09:00: posted in Villa / Town Square.');
    assert.equal(line({state: 'posted', how: 'late', pinned: true, note: goText('announceKeptRepliesText')}),
        'Mon 11 Jan, 09:00: posted in Villa / Town Square (late); pinned; kept: it has replies.');
    assert.equal(line({state: 'posted', how: 'now', edited: at}), 'Mon 11 Jan, 09:00: posted in Villa / Town Square (Post now); edited.');
    assert.equal(line({state: 'removed'}), 'Mon 11 Jan, 09:00: posted in Villa / Town Square, removed when the next copy was posted.');
    assert.equal(line({state: 'failed', note: goText('copyArchivedText')}), 'Mon 11 Jan, 09:00: not posted in Villa / Town Square. The channel is archived.');
    assert.equal(logic.copyWords({at: at + 7 * 3600000, for: at, state: 'missed', note: goText('copyMissedText')}, '', 'Europe/London'),
        `Mon 11 Jan, 09:00: ${goText('copyMissedText')}`);

    // A copy the bot could not join for: the server's whole sentence after the line.
    assert.equal(line({state: 'posted', how: 'now', note: goText('copyNotJoinedNotifyText')}),
        'Mon 11 Jan, 09:00: posted in Villa / Town Square (Post now). Posted, but the bot could not join the channel, so nobody was notified.');
    assert.equal(line({state: 'posted', how: 'scheduled', pinned: true, note: goText('copyNotJoinedText')}),
        'Mon 11 Jan, 09:00: posted in Villa / Town Square; pinned. Posted, but the bot could not join the channel.');

    // A copy claimed and not posted yet, and one a stopped server left.
    assert.equal(line({state: 'claimed', how: 'scheduled'}), 'Mon 11 Jan, 09:00: being posted in Villa / Town Square.');
    assert.equal(line({state: 'missed', for: at, note: goText('copyStoppedText')}),
        'Mon 11 Jan, 09:00: not posted in Villa / Town Square. The server stopped before this copy was posted.');

    // The server's states and ways, which the lines are keyed on.
    for (const [name, value] of [['copyPosted', 'posted'], ['copyFailed', 'failed'], ['copyMissed', 'missed'], ['copyRemoved', 'removed'], ['copyClaimed', 'claimed']]) {
        assert.equal(goText(name), value);
    }
});

check('Post now says what it posted, and Delete that posted copies keep their pictures', () => {
    const posted = {at: 1, state: 'posted'};
    const archived = {at: 1, state: 'failed', note: goText('copyArchivedText')};
    const refused = {at: 1, state: 'failed', note: goText('copyRefusedText')};
    assert.equal(logic.postNowWords('Molly reminder', [posted, posted]), 'Posted “Molly reminder”. Its history says where.');
    assert.equal(logic.postNowWords('Molly reminder', [archived, refused]), 'Not posted: The channel is archived.');
    assert.equal(logic.postNowWords('Molly reminder', [posted, refused, archived]),
        'Posted “Molly reminder” in 1 of 3 channels. Its history says why not in the others.');
    assert.equal(logic.postNowWords('Molly reminder', [{...posted, note: goText('copyNotJoinedText')}]), 'Posted “Molly reminder”. Its history says where.');
    assert.match(ADMIN, /postAnnouncementNow\(view\.id\), \(answer\) => postNowWords\(view\.name, answer\.copies\)\)/);
    assert.ok(ADMIN.includes('Press Delete again to delete it. Copies already posted stay, and keep their pictures while they stand.'));
});

check('the preview shows only https pictures and ones uploaded here, and draws Mattermost’s Markdown when it can', () => {
    assert.ok(logic.previewablePicture('https://example.com/a.png', 'https://chat.example.test'));
    assert.ok(!logic.previewablePicture('http://example.com/a.png', 'https://chat.example.test'));
    assert.ok(!logic.previewablePicture('javascript:alert(1)', 'https://chat.example.test'));
    assert.ok(logic.previewablePicture('https://chat.example.test/plugins/ceo.villa.matty/static/announce/0123456789abcdef', 'https://chat.example.test'));
    assert.match(PREVIEW, /window as unknown as \{PostUtils\?: PostUtils\}/);
    assert.match(PREVIEW, /const card = attachmentOf\(announcement\);/);
    assert.match(PREVIEW, /const message = messageOf\(announcement\);/);
});

check('the preview draws the card in Mattermost’s order, with a colon after each field title', () => {
    const html = drawPreview(draft({
        card: {
            ...draft().card,
            authorName: 'Matty team',
            title: 'Update Molly',
            text: 'Open Obtainium.',
            image: 'https://example.com/picture.png',
            fields: [{title: 'App', value: 'Molly', short: true}, {title: 'Where', value: 'Obtainium', short: true}, {title: '', value: 'Alone', short: false}],
            footer: 'Sent every Tuesday',
        },
    }));
    const order = ['vntv-announce-author', 'vntv-announce-title', 'vntv-announce-text', 'vntv-announce-image', 'vntv-announce-fields', 'vntv-announce-footer'];
    const at = order.map((name) => html.indexOf(`class="${name}`));
    assert.ok(at.every((index) => index >= 0), 'every part is drawn');
    assert.deepEqual([...at].sort((a, b) => a - b), at, `${order.join(', ')} in that order`);
    assert.deepEqual([...html.matchAll(/<div class="vntv-announce-field-title">([^<]*)<\/div>/g)].map((found) => found[1]), ['App:', 'Where:', '']);
});

check('the preview keeps single line breaks in the message, the pretext, the card text and the field values', () => {
    // Mattermost's Markdown keeps a single line break inside the paragraph,
    // and its posts show it in the message and in an attachment's pretext,
    // text and field values; so does the preview's style for each of them.
    globalThis.window.PostUtils = {
        formatText: (text) => `<p>${text}</p>`,
        messageHtmlToComponent: (html) => React.createElement('div', {dangerouslySetInnerHTML: {__html: html}}),
    };
    let html;
    try {
        html = drawPreview(draft({
            notify: 'channel',
            message: 'Time to update.',
            card: {
                ...draft().card,
                pretext: 'pre one\npre two',
                text: 'Open Obtainium.\nPress Update all.',
                fields: [{title: 'F', value: 'val one\nval two', short: false}],
            },
        }));
    } finally {
        delete globalThis.window.PostUtils;
    }
    const kept = STYLES.match(/\n((?:\.vntv-announce-[a-z-]+ p,\n)*\.vntv-announce-[a-z-]+ p) \{\n {4}white-space: pre-wrap;\n\}/);
    assert.ok(kept, 'one rule keeps the line breaks of the preview’s paragraphs');
    const selectors = kept[1].split(',\n');
    for (const [part, paragraph] of [
        ['vntv-announce-message', '@channel\nTime to update.'],
        ['vntv-announce-pretext', 'pre one\npre two'],
        ['vntv-announce-text', 'Open Obtainium.\nPress Update all.'],
        ['vntv-announce-field-value', 'val one\nval two'],
    ]) {
        assert.ok(html.includes(`<div class="${part}"><div><p>${paragraph}</p></div></div>`), `${part} is drawn with its line break`);
        assert.ok(selectors.includes(`.${part} p`), `${part} keeps its line break`);
    }
    assert.match(STYLES, /\.vntv-announce-post \[data-plain="true"\] \{\n {4}white-space: pre-wrap;\n\}/, 'and as typed, without Mattermost’s Markdown');
});

// The editor itself, drawn to HTML with the panel's React. What it reaches
// for only when it runs in a browser (the portal, the server, the focus trap,
// the two-press Cancel) is stood in for; its logic and its preview are the
// real ones above.
const stand = (code) => `data:text/javascript;base64,${Buffer.from(code).toString('base64')}`;
const REACT_URL = new URL('../webapp/node_modules/react/index.js', import.meta.url).href;
const editorOut = ts.transpileModule(EDITOR, {
    compilerOptions: {module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2020, jsx: ts.JsxEmit.React},
    fileName: 'AnnounceEditor.tsx',
});
const editorSource = editorOut.outputText.
    replace(/from 'react'/, `from '${REACT_URL}'`).
    replace(/from 'react-dom'/, `from '${stand('export const createPortal = (child) => child;')}'`).
    replace(/from '\.\.\/announceClient'/, `from '${stand('const never = () => new Promise(() => {}); export const searchAnnouncementChannels = never, saveAnnouncement = never, testAnnouncement = never, uploadAnnouncementImage = never;')}'`).
    replace(/from '\.\.\/announceLogic'/, `from '${LOGIC_URL}'`).
    replace(/from '\.\.\/focusTrap'/, `from '${stand('export const trapTab = () => {};')}'`).
    replace(/from '\.\.\/pictureMake'/, `from '${stand('export const pickedToSend = () => new Promise(() => {});')}'`).
    replace(/from '\.\.\/twoClicks'/, `from '${stand('export const useTwoClicks = () => ({armed: \'\', press: () => false});')}'`).
    replace(/from '\.\/AnnouncePreview'/, `from 'data:text/javascript;base64,${Buffer.from(previewSource).toString('base64')}'`);
const {AnnounceEditor} = await import(stand(editorSource));
const drawEditor = (announcement) => {
    globalThis.window.location = {origin: 'https://chat.example.test'};
    globalThis.document = {body: null};
    try {
        return renderToStaticMarkup(React.createElement(AnnounceEditor, {initial: announcement, names: {c1: 'Town Square'}, hasCopies: false, botName: 'Matty', onClose: () => {}}));
    } finally {
        delete globalThis.window.location;
        delete globalThis.document;
    }
};

check('a field’s value is a box of two lines to start that keeps a line break, as the text is', () => {
    const html = drawEditor(draft({card: {...draft().card, text: 'Open Obtainium.', fields: [{title: 'Where', value: 'val one\nval two', short: false}]}}));
    const box = (label) => {
        const id = html.match(new RegExp(`<label class="vntv-announce-label" for="([^"]+)">${label}</label>`));
        assert.ok(id, `the editor has a box labelled ${label}`);
        const found = html.match(new RegExp(`<(textarea|input) id="${id[1]}"[^>]*>`));
        assert.ok(found, `${label} has its box`);

        return {tag: found[1], rows: (found[0].match(/ rows="(\d+)"/) || [])[1], after: html.slice(found.index + found[0].length)};
    };
    const text = box('Text');
    assert.equal(text.tag, 'textarea');
    assert.equal(text.rows, '4');
    assert.ok(text.after.startsWith('Open Obtainium.</textarea>'));
    const value = box('Field 1 value');
    assert.equal(value.tag, 'textarea', 'Enter in a field’s value adds a line break');
    assert.equal(value.rows, '2');
    assert.ok(value.after.startsWith('val one\nval two</textarea>'), 'a stored line break shows in the box');
    assert.equal(box('Field 1 title').tag, 'input');
});

check('Resume says when the announcement has no time left to post', () => {
    assert.equal(logic.pauseWords('Throwaway', {paused: false, finished: true}), 'Resumed “Throwaway”. It has no time left to post.');
    assert.equal(logic.pauseWords('Throwaway', {paused: false}), 'Resumed “Throwaway”: it posts from its next time on.');
    assert.equal(logic.pauseWords('Throwaway', {paused: true, finished: true}), 'Paused “Throwaway”.');
    assert.match(ADMIN, /pauseAnnouncement\(view\.id, !view\.paused\),\s*\(answer\) => pauseWords\(view\.name, answer\.announcement\)\)/);
});

console.log(`check-announce: ${checks} checks passed`);
