// Levels in the panel (contract/README.md, "Levels"), checked without a
// browser. The server decides every level; the panel draws them:
//
// - "Lv N" beside a name in a post's header for everybody GET /api/v1/levels
//   lists, Lv 0 included, and Lv 0 for any other account that is not a bot's
//   or a guest's, while levels are on; nothing at all while they are off.
// - A rank card in everybody's profile popover while levels are on, read
//   from GET /api/v1/levels/person, which makes the popover show even for
//   somebody with nothing else in it.
// - A Chat tab on the Trophies card while levels are on: the server's Chat
//   board.
// - The System Console's Levels card: reset one or everybody (each on a
//   second press), set XP, Export and Import.
// - The list is read when the snapshot's word for it moves, never while the
//   snapshot says nothing of levels, and is emptied when it stops saying it.
//
// webapp/src/levelsLogic.ts imports nothing and webapp/src/levels.ts only
// the client, the clock and the snapshot store, which are stood in for here;
// both are transpiled with the project's own TypeScript and run. The
// components, the client, the lab, plugin.json and the contract's fixtures
// are read as text. Run from the project root (make check-webapp).

import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {createRequire} from 'node:module';

const require = createRequire(import.meta.url);
const ts = require('../webapp/node_modules/typescript');

const readFrom = (path) => readFileSync(new URL(`../${path}`, import.meta.url), 'utf8');
const read = (path) => readFrom(`webapp/${path}`);

const transpiled = (file) => ts.transpileModule(read(file), {
    compilerOptions: {module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2020},
    fileName: file,
}).outputText;
const dataURL = (source) => `data:text/javascript;base64,${Buffer.from(source).toString('base64')}`;
const wired = (file, standIns) => transpiled(file).replace(/from '([^']*)'/g, (_, path) => {
    assert.ok(path in standIns, `${file} imports ${path}, and there is no stand-in for it`);

    return `from '${dataURL(standIns[path])}'`;
});

let checks = 0;
async function check(name, run) {
    try {
        await run();
        checks++;
    } catch (error) {
        console.error(`check-levels: ${name}`);
        throw error;
    }
}

const logic = await import(dataURL(transpiled('src/levelsLogic.ts')));

await check('the chip and its words', () => {
    assert.equal(logic.levelChip(0), 'Lv 0');
    assert.equal(logic.levelChip(12), 'Lv 12');
    assert.equal(logic.levelLabel(3), 'Level 3');
    assert.equal(logic.xpWords(4675), '4,675 XP');
    assert.equal(logic.xpWords(1234567), '1,234,567 XP');
    assert.equal(logic.xpWords(0), '0 XP');
    assert.equal(logic.xpWords(-5), '0 XP');
});

await check('who shows a level', () => {
    const levels = {'u-alice': 0, 'u-bob': 3, 'u-guest': 2};
    const person = {roles: 'system_user'};

    // Off, or not read yet: nobody, listed or not.
    assert.equal(logic.levelShown(null, 'u-bob', person), null);

    // Listed: their level, Lv 0 included, whatever the account.
    assert.equal(logic.levelShown(levels, 'u-alice', person), 0);
    assert.equal(logic.levelShown(levels, 'u-bob', undefined), 3);
    assert.equal(logic.levelShown(levels, 'u-guest', {roles: 'system_guest'}), 2);

    // Not listed: Lv 0 for a person, nothing for a bot, a guest, or an account
    // this page knows nothing of.
    assert.equal(logic.levelShown(levels, 'u-carol', person), 0);
    assert.equal(logic.levelShown(levels, 'u-carol', {roles: 'system_user system_admin'}), 0);
    assert.equal(logic.levelShown(levels, 'u-helper', {roles: 'system_user', is_bot: true}), null);
    assert.equal(logic.levelShown(levels, 'u-erin', {roles: 'system_guest'}), null);
    assert.equal(logic.levelShown(levels, 'u-dave', undefined), null);
    assert.equal(logic.levelShown(levels, undefined, person), null);
    assert.equal(logic.levelShown({}, 'u-carol', person), 0, 'an empty list while on is still on');
});

await check('the rank card, as the server answers it', () => {
    const fixture = JSON.parse(readFrom('contract/fixtures/levels-person.json'));
    assert.deepEqual(Object.keys(fixture).sort(), ['level', 'levelXP', 'messages', 'nextXP', 'rank', 'xp']);
    assert.equal(logic.rankCardTitle(fixture), 'Level 3');
    assert.equal(logic.rankCardMeta(fixture), 'Rank 1 · 600 XP');
    assert.equal(logic.rankCardBar(fixture), '125 of 295 XP to level 4');
    assert.equal(logic.rankCardMessages(fixture), '2 messages earned XP');
    assert.equal(logic.rankCardMessages({...fixture, messages: 1}), '1 message earned XP');
    assert.ok(Math.abs(logic.rankCardFill(fixture) - (125 / 295)) < 1e-9);

    const none = logic.noRankCard(0);
    assert.deepEqual(none, {level: 0, xp: 0, levelXP: 0, nextXP: 100, rank: 0, messages: 0}, 'what the server answers for nobody');
    assert.equal(logic.rankCardMeta(none), 'No XP yet');
    assert.equal(logic.rankCardBar(none), '0 of 100 XP to level 1');
    assert.equal(logic.rankCardFill(none), 0);
    assert.equal(logic.rankCardFill({...none, levelXP: 500, nextXP: 100}), 1);
});

await check('the Chat board, as the server answers it', () => {
    const boards = JSON.parse(readFrom('contract/fixtures/boards-chat.json'));
    assert.ok(Array.isArray(boards.chat) && boards.chat.length > 0);
    const types = read('src/types.ts');
    const leader = types.slice(types.indexOf('export type ChatLeader'), types.indexOf('};', types.indexOf('export type ChatLeader')));
    for (const key of Object.keys(boards.chat[0])) {
        assert.match(leader, new RegExp(`\\b${key}\\??:`), `ChatLeader has ${key}`);
    }
    assert.equal(typeof boards.chatTotal, 'number');
    assert.equal(logic.chatBoardSub(3, boards.chat), '3 people · 735 XP between them');
    assert.equal(logic.chatBoardSub(1, [{xp: 15}]), '1 person · 15 XP between them');
    const ten = Array.from({length: 10}, () => ({xp: 912}));
    assert.equal(logic.chatBoardSub(25, ten), 'Top 10 of 25', 'fewer on the board than have XP: no sum of XP it cannot know');
    assert.equal(logic.chatBoardSub(10, ten), '10 people · 9,120 XP between them', 'everybody on the board');
    assert.equal(logic.CHAT_TAB, 'Chat');
    assert.equal(logic.CHAT_HEADING, 'Most XP');
    assert.equal(logic.CHAT_NONE, 'Nobody has XP yet. Messages in channels earn it.');

    const list = JSON.parse(readFrom('contract/fixtures/levels.json'));
    assert.equal(typeof list.version, 'string');
    assert.ok(Object.values(list.people).every((level) => Number.isInteger(level) && level >= 0));
    assert.ok(Object.values(list.people).includes(0), 'Lv 0 is listed');

    const snapshot = JSON.parse(readFrom('contract/fixtures/snapshot-levels.json'));
    assert.equal(typeof snapshot.levels.version, 'string');
    assert.equal(snapshot.chat, undefined, 'the board goes with the boards, not the snapshot');
});

// ---- The store, run with the server, the clock and the snapshot stood in for ----

const world = {now: 1000000, asked: [], answers: [], snapshot: {streams: []}, listeners: new Set()};
globalThis.villanetLevelsWorld = world;
globalThis.window = globalThis;
const settle = async () => {
    for (let i = 0; i < 5; i++) {
        await new Promise((resolve) => setImmediate(resolve));
    }
};
const levelsStore = await import(dataURL(wired('src/levels.ts', {
    './client': `
        const world = globalThis.villanetLevelsWorld;
        export const fetchLevelsIfChanged = (tag) => {
            world.asked.push(tag === '' ? '/levels (no tag)' : '/levels ' + tag);
            const answer = world.answers.shift();
            if (answer === undefined) {
                return Promise.reject(new Error('nothing in line'));
            }

            return answer instanceof Error ? Promise.reject(answer) : Promise.resolve(answer);
        };
    `,
    './clock': 'export const now = () => globalThis.villanetLevelsWorld.now;',
    './store': `
        const world = globalThis.villanetLevelsWorld;
        export const getSnapshot = () => world.snapshot;
        export const subscribe = (listener) => {
            world.listeners.add(listener);

            return () => world.listeners.delete(listener);
        };
    `,
})));
const say = (snapshot) => {
    world.snapshot = snapshot;
    world.listeners.forEach((listener) => listener());
};
const refusedOff = Object.assign(new Error('Levels are off on this server.'), {code: 'off', status: 409});

// Every later read waits a random moment of up to three seconds.
const realRandom = Math.random;
Math.random = () => 0;

await check('nothing is read while the snapshot says nothing of levels', async () => {
    const uninstall = levelsStore.installLevels();
    await settle();
    assert.deepEqual(world.asked, []);
    assert.equal(levelsStore.getLevels(), null);
    uninstall();
});

await check('the list follows the snapshot\'s word, and goes with it', async () => {
    world.asked.length = 0;
    world.snapshot = {streams: []};
    const uninstall = levelsStore.installLevels();
    let told = 0;
    const stop = levelsStore.onLevels(() => told++);

    world.answers.push({value: {version: 'v1', people: {'u-bob': 3}}, tag: '"v1"'});
    say({streams: [], levels: {version: 'v1'}});
    await settle();
    assert.deepEqual(world.asked, ['/levels (no tag)'], 'the first read at once');
    assert.deepEqual(levelsStore.getLevels(), {'u-bob': 3});
    assert.equal(told, 1);

    // The same word again: nothing.
    say({streams: [], levels: {version: 'v1'}});
    await settle();
    assert.equal(world.asked.length, 1);

    // A new word: read with the tag in hand.
    world.answers.push({value: {version: 'v2', people: {'u-bob': 4, 'u-alice': 0}}, tag: '"v2"'});
    say({streams: [], levels: {version: 'v2'}});
    await new Promise((resolve) => setTimeout(resolve, 5));
    await settle();
    assert.deepEqual(world.asked, ['/levels (no tag)', '/levels "v1"']);
    assert.deepEqual(levelsStore.getLevels(), {'u-bob': 4, 'u-alice': 0});

    // Switched off: the snapshot says nothing, and every chip goes at once.
    say({streams: []});
    assert.equal(levelsStore.getLevels(), null);
    assert.equal(world.asked.length, 2, 'nothing asked to learn it');

    // On again: read afresh, with no tag.
    world.answers.push({value: {version: 'v3', people: {}}, tag: '"v3"'});
    say({streams: [], levels: {version: 'v3'}});
    await settle();
    assert.equal(world.asked[2], '/levels (no tag)');
    assert.deepEqual(levelsStore.getLevels(), {});

    stop();
    uninstall();
    assert.equal(levelsStore.getLevels(), null, 'uninstalling empties it');
});

await check('a refusal because levels are off empties it; any other failure keeps it', async () => {
    world.asked.length = 0;
    world.answers.length = 0;
    world.snapshot = {streams: []};
    const uninstall = levelsStore.installLevels();

    world.answers.push({value: {version: 'w1', people: {'u-bob': 1}}, tag: '"w1"'});
    say({streams: [], levels: {version: 'w1'}});
    await settle();
    assert.deepEqual(levelsStore.getLevels(), {'u-bob': 1});

    world.answers.push(new Error('offline'));
    say({streams: [], levels: {version: 'w2'}});
    await new Promise((resolve) => setTimeout(resolve, 5));
    await settle();
    assert.deepEqual(levelsStore.getLevels(), {'u-bob': 1}, 'kept');

    // The missed word is not chased again for half a minute.
    say({streams: [], levels: {version: 'w2'}});
    await settle();
    assert.equal(world.asked.length, 2, JSON.stringify(world.asked));
    world.now += 30000;
    world.answers.push(refusedOff);
    say({streams: [], levels: {version: 'w2'}});
    await new Promise((resolve) => setTimeout(resolve, 5));
    await settle();
    assert.equal(world.asked.length, 3);
    assert.equal(levelsStore.getLevels(), null, 'off: emptied');

    uninstall();
});

Math.random = realRandom;

// ---- The components, the client and the lab, as text ----

const awardBadges = read('src/components/AwardBadges.tsx');
const popover = read('src/components/PopoverLive.tsx');
const levelCard = read('src/components/LevelCard.tsx');
const trophies = read('src/components/LeaderboardModal.tsx');
const admin = read('src/components/AdminLevels.tsx');
const adminSettings = read('src/adminSettings.ts');
const index = read('src/index.tsx');
const client = read('src/client.ts');
const labClient = read('lab/mocks/client.ts');
const styles = read('src/styles.ts');
const manifest = JSON.parse(readFrom('plugin.json'));

await check('the chip in a post\'s header', () => {
    const post = awardBadges.slice(awardBadges.indexOf('export const PostAwardBadges'));
    assert.match(post, /useLevels\(\)/);
    assert.match(post, /level=\{levelShown\(levels, userId, userId \? profileOf\(userId\) : undefined\)\}/);
    assert.match(awardBadges, /if \(!voice && shown\.length === 0 && level === null\) \{/, 'a chip alone is reason enough to draw');
    assert.match(awardBadges, /className='vntv-level-chip'[\s\S]*?\{levelChip\(level\)\}/);
    assert.ok(awardBadges.indexOf('vntv-level-chip') < awardBadges.indexOf('<VoiceBadge'), 'the chip goes first');
    assert.match(styles, /^\.vntv-level-chip \{/m);
});

await check('the rank card in the profile popover', () => {
    assert.match(popover, /const levels = useLevels\(\);/);
    assert.ok(popover.indexOf('useLevels()') < popover.indexOf('if (!userID)'), 'the hook before any early return');
    assert.match(popover, /const level = levelShown\(levels, userID, profileOf\(userID\)\);/);
    assert.match(popover, /recordOf\(boards, userID\)\.length === 0 && level === null\)/, 'a level alone shows the popover');
    assert.match(popover, /<LevelCard\s+userId=\{userID\}\s+level=\{level\}/);
    assert.match(levelCard, /fetchLevelPerson\(userId\)/);
    assert.match(levelCard, /\[userId, level\]/, 'read again when the level changes');
    assert.match(levelCard, /role='progressbar'/);
    assert.match(client, /export const fetchLevelPerson = \(userId: string\): Promise<LevelPerson> =>\s+requestJSON<LevelPerson>\(`\/api\/v1\/levels\/person\?id=\$\{encodeURIComponent\(userId\)\}`\);/);
    assert.match(client, /requestIfChanged<LevelsList>\('\/api\/v1\/levels', tag\)/);
});

await check('the Chat tab on the Trophies card', () => {
    assert.match(trophies, /type TabId = [^;]*'chat'/);
    assert.match(trophies, /const TAB_IDS: readonly string\[\] = \[[^\]]*'chat'/);
    assert.match(trophies, /if \(snapshot\.levels \|\| \(boards\.chat \|\| \[\]\)\.length > 0\) \{\s+tabs\.push\(\{id: 'chat', label: CHAT_TAB\}\);/);
    assert.match(trophies, /case 'chat':\s+return \(\s+<ChatTab\s+leaders=\{boards\.chat \|\| \[\]\}/);
    assert.match(trophies, /\{CHAT_NONE\}/);
    assert.ok(trophies.indexOf("tabs.push({id: 'clippers'") < trophies.indexOf("tabs.push({id: 'chat'"), 'after Clippers');
    assert.ok(trophies.indexOf("tabs.push({id: 'chat'") < trophies.indexOf("tabs.push({id: 'achievements'"), 'before Achievements');
});

await check('the System Console card', () => {
    const setting = manifest.settings_schema.sections.flatMap((section) => section.settings).find((item) => item.key === 'LevelsAdmin');
    assert.ok(setting, 'plugin.json has the LevelsAdmin setting');
    assert.equal(setting.type, 'custom');
    assert.match(adminSettings, /\{key: 'levelsadmin', component: AdminLevels, showTitle: true\}/);
    assert.match(admin, /changeLevels\(\{action: 'set', username: who, xp: /);
    assert.match(admin, /confirm\.press\('reset', /, 'one person\'s reset waits for a second press');
    assert.match(admin, /confirm\.press\('resetAll', /, 'and everybody\'s');
    assert.match(admin, /exportLevels\(\)/);
    assert.match(admin, /importLevels/);
    assert.match(admin, /setNote\(next\.message \|\| ''\)/, 'the server says what was done');
    assert.match(admin, /const savedOn = config\?\.PluginSettings\?\.Plugins\?\.\[PLUGIN_ID\]\?\.enablelevels;/, 'the saved switch, as the page holds it');
    assert.match(admin, /React\.useEffect\(load, \[load, savedOn\]\);/, 'read again when the saved switch changes');
    for (const [name, route] of [
        ['fetchLevelsAdmin', "'/api/v1/admin/levels'"],
        ['changeLevels', "'/api/v1/admin/levels', {method: 'POST'"],
        ['exportLevels', "downloadJSON('/api/v1/admin/levels/export', 'matty-levels.json')"],
        ['importLevels', "'/api/v1/admin/levels/import', {method: 'POST'"],
    ]) {
        const at = client.indexOf(`export const ${name} =`);
        assert.ok(at >= 0, `client.ts has ${name}`);
        assert.ok(client.slice(at, at + 300).includes(route), `${name} asks ${route}`);
    }
});

await check('the store is installed, and the lab answers every new call', () => {
    assert.match(index, /this\.uninstallLevels = installLevels\(\);/);
    assert.match(index, /this\.uninstallLevels\?\.\(\);/);
    for (const name of ['fetchLevelsIfChanged', 'fetchLevelPerson', 'fetchLevelsAdmin', 'changeLevels', 'exportLevels', 'importLevels']) {
        assert.match(client, new RegExp(`export const ${name} =`));
        assert.match(labClient, new RegExp(`export const ${name} =`), `the lab's client has ${name}`);
    }
});

console.log(`check-levels: ${checks} checks passed`);
