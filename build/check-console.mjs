// The settings page, System Console > Plugins > Matty, checked without a
// browser: that plugin.json and what is said about it in
// webapp/src/console/layout.ts fit together (every section on exactly one
// tab, every setting named there a setting of that section and of the right
// kind, a card for each "custom" setting and none without one), that the
// texts of plugin.json are written the way the page shows them, and that the
// rules of the page answer as they should: what a setting is worth, what is
// folded, what shows only when, what a feature still needs, what a search
// finds, and how a help text is cut up.
//
// layout.ts imports nothing, so it is transpiled with the project's own
// TypeScript, imported from a data URL and run here. Run from the project
// root (make check-webapp).

import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {createRequire} from 'node:module';

import * as ts from './typescript.mjs';

const read = (path) => readFileSync(new URL(`../${path}`, import.meta.url), 'utf8');
const schema = JSON.parse(read('plugin.json')).settings_schema;
const {sections} = schema;

const out = ts.transpileModule(read('webapp/src/console/layout.ts'), {
    compilerOptions: {module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022},
    fileName: 'layout.ts',
});
const page = await import(`data:text/javascript;base64,${Buffer.from(out.outputText).toString('base64')}`);

let checks = 0;
function check(name, run) {
    try {
        run();
        checks++;
    } catch (error) {
        console.error(`check-console: ${name}`);
        throw error;
    }
}

const sectionOf = (key) => sections.find((section) => section.key === key);
const settingIn = (section, key) => sectionOf(section)?.settings.find((setting) => setting.key === key);
const home = new Map(sections.flatMap((section) => section.settings.map((setting) => [setting.key, section.key])));
const setting = (key) => settingIn(home.get(key), key);

// The values of a page nobody has changed, but for the ones given.
const values = (given = {}) => (key) => (home.has(key) ? page.valueOf(setting(key), given[key]) : undefined);

check('every section is on one tab, and every tab names sections that are there', () => {
    const placed = page.TABS.flatMap((tab) => tab.sections);
    assert.deepEqual([...placed].sort(), sections.map((section) => section.key).sort(),
        'put a new section on a tab in webapp/src/console/layout.ts (TABS)');
    assert.equal(new Set(page.TABS.map((tab) => tab.key)).size, page.TABS.length);
    assert.equal(page.TABS[0].key, page.OVERVIEW);

    // An address with a tab's name in it opens that tab, so a section of the
    // same name has to be on it.
    for (const tab of page.TABS) {
        if (sectionOf(tab.key)) {
            assert.equal(page.tabOf(tab.key), tab.key);
        }
    }
});

check('plugin.json has the sections in the order of the tabs, which Matty and Mattermost\'s own form follow', () => {
    assert.deepEqual(sections.map((section) => section.key), page.TABS.flatMap((tab) => tab.sections));
});

check('a section that is on no tab is shown on the last one', () => {
    const last = page.TABS.at(-1).key;
    assert.equal(page.tabOf('brand-new'), last);
    assert.deepEqual(page.sectionsOf(last, ['updates', 'brand-new']), ['updates', 'brand-new']);
    assert.deepEqual(page.sectionsOf('clips', ['updates', 'brand-new']), []);
    assert.deepEqual(page.sectionsOf('nowhere', ['updates']), []);
});

check('every section is the plugin\'s to draw, and Mattermost\'s while the plugin is off', () => {
    for (const section of sections) {
        assert.equal(section.custom, true, `${section.key} needs "custom": true`);
        assert.equal(section.fallback, true, `${section.key} needs "fallback": true`);
        assert.equal(section.header, undefined, `${section.key}: the page shows no header`);
        assert.equal(section.footer, undefined, `${section.key}: the page shows no footer`);
        assert.ok(section.title, section.key);
        assert.ok(section.subtitle, section.key);
    }
    assert.equal(schema.header, undefined, 'the page shows no header');
    assert.equal(schema.footer, undefined, 'the page shows no footer');
    assert.equal(schema.settings, undefined, 'every setting belongs in a section');
});

check('the settings named in layout.ts are there, in their section and of the right kind', () => {
    for (const [section, key] of Object.entries(page.MASTERS)) {
        assert.equal(settingIn(section, key)?.type, 'bool', `MASTERS ${section}: ${key}`);
        assert.equal(sectionOf(section).settings[0].key, key, `MASTERS ${section}: the switch comes first in its section`);
    }
    for (const feature of page.FEATURES) {
        assert.equal(settingIn(feature.section, feature.setting)?.type, 'bool', `FEATURES ${feature.section}: ${feature.setting}`);
        for (const key of feature.needs || []) {
            assert.ok(setting(key), `FEATURES ${feature.section} needs ${key}`);
            assert.notEqual(setting(key).type, 'custom', `FEATURES ${feature.section}: whether a card is filled in is not known`);
        }
    }
    assert.equal(new Set(page.FEATURES.map((feature) => feature.section)).size, page.FEATURES.length);
    for (const [section, keys] of Object.entries(page.ADVANCED)) {
        for (const key of keys) {
            assert.ok(settingIn(section, key), `ADVANCED ${section}: ${key}`);
            assert.notEqual(page.MASTERS[section], key, `ADVANCED ${section}: its switch is not advanced`);
        }
        assert.ok(keys.length < sectionOf(section).settings.length, `ADVANCED ${section}: not all of it`);
    }
    for (const [key, condition] of Object.entries(page.CONDITIONS)) {
        const on = settingIn(home.get(key), condition.setting);
        assert.ok(home.has(key), `CONDITIONS ${key}`);
        assert.ok(on, `CONDITIONS ${key}: ${condition.setting} is in the same section`);
        assert.notEqual(on.type, 'custom');
        for (const value of condition.values || []) {
            assert.ok(on.options.some((option) => option.value === value), `CONDITIONS ${key}: ${condition.setting} is never ${value}`);
        }
    }
});

check('every feature with a switch is on the Overview', () => {
    for (const [section, key] of Object.entries(page.MASTERS)) {
        if (section !== 'formats') {
            assert.ok(page.FEATURES.some((feature) => feature.section === section && feature.setting === key),
                `add ${section} to FEATURES in webapp/src/console/layout.ts`);
        }
    }
});

check('every "custom" setting has a card, and every card its setting', () => {
    const cards = [...read('webapp/src/adminSettings.ts').matchAll(/\{key: '([a-z0-9]+)', component: \w+\}/g)].map((match) => match[1]);
    const custom = sections.flatMap((section) => section.settings).filter((candidate) => candidate.type === 'custom').map((candidate) => candidate.key.toLowerCase());
    assert.ok(custom.length > 20);
    assert.deepEqual(cards.sort(), custom.sort());
});

check('every setting is of a kind the page draws', () => {
    for (const [key] of home) {
        const {type, options} = setting(key);
        assert.ok(['bool', 'number', 'text', 'longtext', 'dropdown', 'custom'].includes(type), `${key} is a ${type}`);
        if (type === 'dropdown') {
            assert.ok(options.length > 1, key);
        }
    }
});

check('every help text opens with a short line of its own', () => {
    for (const [key] of home) {
        const {help_text: help = '', display_name: name, type} = setting(key);
        assert.ok(name, key);
        if (help === '' && type === 'custom') {
            continue;
        }
        assert.ok(help, `${key} has no help_text`);
        assert.ok(!help.includes('\n\n'), `${key}: one line break between lines, or Mattermost's own form runs them together`);
        const {lead} = page.helpOf(help);
        const plain = page.piecesOf(lead).map((piece) => piece.text).join('');
        assert.ok(plain.length <= 200, `${key}: the first line of its help is ${plain.length} characters; put a line break after the first sentence or two`);
        assert.match(lead, /[.!?:)]"?$/, `${key}: the first line of its help stops in the middle: ${lead}`);

        // Only the Markdown the page draws.
        for (const line of help.split('\n')) {
            const words = page.piecesOf(line).filter((piece) => piece.kind === 'text').map((piece) => piece.text).join('');
            assert.ok(!(/\*\*|`|\]\(|^\s*([-*#]|\d+\.)\s/).test(words), `${key}: ${line}`);
        }
    }
});

check('the bundle carries the keys of plugin.json, in its order', () => {
    const {CONSOLE_KEYS} = {CONSOLE_KEYS: createRequire(import.meta.url)('./console-keys.js')};
    assert.deepEqual(JSON.parse(CONSOLE_KEYS), sections.map((section) => [section.key, section.settings.map((candidate) => candidate.key)]));
    for (const config of ['webapp/webpack.config.js', 'webapp/lab/webpack.config.js']) {
        assert.match(read(config), /DefinePlugin\(\{\s*CONSOLE_KEYS: require\('[./]+build\/console-keys\.js'\)/, config);
    }
});

check('the page says on <body> that it is open, and the empty places of its sections go by that', () => {
    const source = read('webapp/src/console/ConsolePage.tsx');
    assert.match(source, /const OPEN_CLASS = 'vntv-console-open';/);
    assert.match(source, /React\.useLayoutEffect\(\(\) => \{\s*document\.body\.classList\.add\(OPEN_CLASS\);\s*return \(\) => document\.body\.classList\.remove\(OPEN_CLASS\);\s*\}, \[\]\);/);
    assert.match(read('webapp/src/styles.ts'), /\n\.vntv-console-open \.admin-console__schema-sections > div:empty \{\n    display: none;\n\}/);
});

check('a setting nobody saved is worth its default, in its own type', () => {
    const bool = {key: 'A', type: 'bool', default: true};
    assert.equal(page.valueOf(bool, undefined), true);
    assert.equal(page.valueOf(bool, null), true);
    assert.equal(page.valueOf(bool, false), false);
    assert.equal(page.valueOf(bool, 'true'), true);
    assert.equal(page.valueOf(bool, 'false'), false);
    assert.equal(page.valueOf({key: 'A', type: 'bool'}, undefined), false);

    const number = {key: 'B', type: 'number', default: 15};
    assert.equal(page.valueOf(number, undefined), 15);
    assert.equal(page.valueOf(number, 0), 0);
    assert.equal(page.valueOf(number, '20'), 20);
    assert.equal(page.valueOf(number, ''), 0);

    const choice = {key: 'C', type: 'dropdown', options: [{display_name: 'One', value: 'one'}, {display_name: 'Two', value: 'two'}]};
    assert.equal(page.valueOf(choice, undefined), 'one');
    assert.equal(page.valueOf({...choice, default: 'two'}, undefined), 'two');
    assert.equal(page.valueOf(choice, 'gone'), 'gone');

    const text = {key: 'D', type: 'text', default: 'Matty'};
    assert.equal(page.valueOf(text, undefined), 'Matty');
    assert.equal(page.valueOf(text, ''), '');
});

check('a section whose switch is off is its switch, until it is opened', () => {
    const clips = sectionOf('clips');
    const off = page.viewOf(clips, values({EnableClips: false}), false);
    assert.deepEqual(off.plain, ['EnableClips']);
    assert.equal(off.folded.length, clips.settings.length - 1);

    const opened = page.viewOf(clips, values({EnableClips: false}), true);
    assert.deepEqual(opened, page.viewOf(clips, values({EnableClips: true}), false));
    assert.deepEqual(opened.folded, []);

    const levels = page.viewOf(sectionOf('levels'), values({EnableLevels: true}), false);
    assert.deepEqual(levels.advanced, page.ADVANCED.levels);
    assert.ok(!levels.plain.includes('LevelAnnounceChannel'));

    // The voice card also reports on the Mumble connection, which works
    // without talking: in view with it.
    const talk = sectionOf('voicetalk');
    assert.deepEqual(page.viewOf(talk, values(), false).plain, ['EnableVoiceTalk']);
    assert.deepEqual(page.viewOf(talk, values({EnableVoice: true}), false).plain, ['EnableVoiceTalk', 'VoiceTalkStatus']);
    for (const [key, others] of Object.entries(page.KEPT)) {
        assert.ok(home.has(key) && others.every((other) => home.has(other)), `KEPT names ${key} and ${others}`);
    }

    // The hour that the chats of 24/7 streams are deleted at is History cleanup's.
    const cleanup = sectionOf('history');
    assert.ok(!page.viewOf(cleanup, values(), false).plain.includes('HistoryHour'));
    for (const on of ['EnableDatabaseCleanup', 'AlwaysOnChatDaily']) {
        const {plain} = page.viewOf(cleanup, values({[on]: true}), false);
        assert.ok(plain.includes('HistoryHour') && plain.includes('HistoryZone'), on);
        assert.equal(plain.includes('HistoryFiles'), on === 'EnableDatabaseCleanup');
    }

    // A section without a switch folds nothing.
    assert.deepEqual(page.viewOf(sectionOf('panel'), values(), false).folded, []);
});

check('a setting that depends on another shows with it', () => {
    assert.equal(page.applies('BannerColor', values()), false);
    assert.equal(page.applies('BannerColor', values({BannerText: '  '})), false);
    assert.equal(page.applies('BannerColor', values({BannerText: 'Members only'})), true);
    assert.equal(page.applies('AppCheckOthers', values({AppCheck: 'show'})), false);
    assert.equal(page.applies('AppCheckOthers', values({AppCheck: 'require'})), true);
    assert.equal(page.applies('BannerText', values()), true);

    // The theme can be pasted in and put on everybody with its switch off.
    assert.deepEqual(page.viewOf(sectionOf('theme'), values(), false).plain.filter((key) => key.startsWith('Theme')), ['Theme', 'ThemeTools']);

    // One whose other setting this plugin.json does not have is shown.
    assert.equal(page.applies('BannerColor', () => undefined), true);
});

check('a feature that is on says what it still needs', () => {
    const steam = page.FEATURES.find((feature) => feature.section === 'steam');
    assert.deepEqual(page.missing(steam, values()), []);
    assert.deepEqual(page.missing(steam, values({EnableSteam: true})), ['SteamWebAPIKey']);
    assert.deepEqual(page.missing(steam, values({EnableSteam: true, SteamWebAPIKey: '*'.repeat(32)})), []);

    const sounds = page.FEATURES.find((feature) => feature.section === 'soundboard');
    assert.deepEqual(page.missing(sounds, values({EnableSoundboard: true})), ['EnableVoice', 'MumbleServer']);
    assert.deepEqual(page.missing(sounds, values({EnableSoundboard: true, EnableVoice: true, MumbleServer: 'mumble.example.com'})), []);
    assert.deepEqual(page.missing(undefined, values()), []);
});

check('help is a first line and the rest', () => {
    assert.deepEqual(page.helpOf('One.\nTwo.\n\nThree.'), {lead: 'One.', rest: ['Two.', 'Three.']});
    assert.deepEqual(page.helpOf(undefined), {lead: '', rest: []});
    assert.deepEqual(page.piecesOf('Type `a**b` in **Settings `x`**, see [the page](https://example.com/a_b).'), [
        {kind: 'text', text: 'Type '},
        {kind: 'code', text: 'a**b'},
        {kind: 'text', text: ' in '},
        {kind: 'strong', text: 'Settings x'},
        {kind: 'text', text: ', see '},
        {kind: 'link', text: 'the page', href: 'https://example.com/a_b'},
        {kind: 'text', text: '.'},
    ]);
    assert.deepEqual(page.piecesOf('[no](javascript:alert)'), [{kind: 'text', text: '[no](javascript:alert)'}]);
    assert.equal(page.firstSentence('Up to 4.5 GB. More.'), 'Up to 4.5 GB.');
    assert.equal(page.firstSentence('No full stop'), 'No full stop');
});

check('a search finds settings by their name, help, choices and section', () => {
    const all = (query) => [...page.search(sections, query).values()].flat();
    assert.deepEqual(page.search(sections, 'steam').get('steam'), sectionOf('steam').settings.map((candidate) => candidate.key));
    assert.ok(all('BANNER colour').includes('BannerColor'));
    assert.ok(all('24/7').includes('AlwaysOnStreamKeys'));
    assert.ok(all('mumbleserver').includes('MumbleServer'));
    assert.ok(all('no computer passes').includes('DesktopAppCheck'));
    assert.deepEqual(all('   '), []);
    assert.deepEqual(all('zzzz'), []);

    // The words behind More only count when nothing else has them.
    const two = [{key: 'a', title: 'One', settings: [
        {key: 'X', type: 'text', display_name: 'Voice port', help_text: 'Open it.\nIn the firewall, as a rule.'},
        {key: 'Y', type: 'text', display_name: 'Rule', help_text: 'Any.'},
    ]}];
    assert.deepEqual([...page.search(two, 'rule')], [['a', ['Y']]]);
    assert.deepEqual([...page.search(two, 'firewall')], [['a', ['X']]]);
    for (const [key] of home) {
        assert.ok(all(setting(key).display_name).includes(key), key);
    }
});

console.log(`check-console: ${checks} checks passed, ${home.size} settings in ${sections.length} sections on ${page.TABS.length} tabs`);
