// Members let in by Let everybody in, and the WHIP address, in the panel,
// checked without a browser (server/everybody.go says who they are): the
// let-in footer's word, Join on plans for a member whose "me" says they may,
// and the one quiet "Stream to" line, only for a reader who may open the
// panel and never on the lock screen; that the server's own answer for a
// member reads as one by the rules the let-in sheet goes by; the admin
// card's line after Unlink somebody; Set up streaming, with the bearer
// token it makes, by the server's own answers; and the admins' list of
// everybody's streams, with taking one over and resetting a token.
//
// webapp/src/memberLogic.ts, ownTokenLogic.ts and streamsLogic.ts import nothing, so they are
// transpiled with the project's own TypeScript, imported from a data URL and run here, as
// check-twitch.mjs does with twitchLogic.ts; planLogic.ts is handed time.ts
// in place of './time', as check-awards.mjs does. Run from the project root
// (make check-webapp).

import assert from 'node:assert/strict';
import {readFileSync, readdirSync} from 'node:fs';

import * as ts from './typescript.mjs';

const sourceOf = (path) => readFileSync(new URL(`../webapp/${path}`, import.meta.url), 'utf8');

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

const members = await loadWith('memberLogic.ts');
const locks = await loadWith('lockLogic.ts');
const tokens = await loadWith('ownTokenLogic.ts');
const streams = await loadWith('streamsLogic.ts');
const plans = await loadWith('planLogic.ts', {'./time': transpile('time.ts')});

let checks = 0;
function check(name, run) {
    try {
        run();
        checks++;
    } catch (error) {
        console.error(`check-people: ${name}`);
        throw error;
    }
}

const member = {everybody: true, can: ['vote', 'join']};
const listed = {};

// ---- Members ----

check('letInWord: Member for a member, Watch only for somebody on the let-in list or an old server', () => {
    assert.equal(members.letInWord(member), 'Member');
    assert.equal(members.letInWord(listed), 'Watch only');
    assert.equal(members.letInWord({everybody: false}), 'Watch only');
    assert.equal(members.letInWord(null), 'Watch only');
    assert.equal(members.letInWord(undefined), 'Watch only');
});

check('memberCan and mayJoinPlans: only what "me" says, and linked people join whatever it says', () => {
    assert.equal(members.memberCan(member, 'vote'), true);
    assert.equal(members.memberCan(member, 'join'), true);
    assert.equal(members.memberCan({everybody: true, can: ['vote']}, 'join'), false);
    assert.equal(members.memberCan({can: ['vote', 'join']}, 'join'), false, 'can without everybody is nothing');
    assert.equal(members.memberCan({everybody: true}, 'join'), false);
    assert.equal(members.memberCan(null, 'join'), false);

    assert.equal(members.mayJoinPlans('linked', null), true);
    assert.equal(members.mayJoinPlans('letIn', member), true);
    assert.equal(members.mayJoinPlans('letIn', listed), false, 'somebody on the let-in list does not join');
    assert.equal(members.mayJoinPlans('locked', member), false, 'a locked reader never');
    assert.equal(members.mayJoinPlans('unknown', member), false);
});

check('a shared plan’s card offers Join to a member who may join, and to nobody else let in', () => {
    const HOUR = 3600000;
    const NOW = Date.UTC(2026, 9, 12, 17, 0);
    const ID = '0123456789abcdef';
    const twelve = Array.from({length: 12}, (_, i) => ({userId: `u-${i}`, who: `Erin ${i}`}));
    const view = (fields) => plans.planCardView({
        post: {type: 'custom_villanet_plan', message: '📅 Matty plan', props: {villanet_plan_id: ID, villanet_plan_starts_at: NOW + (2 * HOUR)}},
        schedule: [{id: ID, title: 'Arma co-op', startsAt: NOW + (2 * HOUR), userId: 'u-m', who: 'Dave', category: 'game'}],
        liveHandles: {},
        reader: 'letIn',
        meUserId: 'u-v',
        now: NOW,
        zone: 'UTC',
        name: 'Matty',
        ...fields,
    });

    assert.equal(view({canJoin: true}).join.kind, 'join');
    assert.equal(view({canJoin: true}).join.label, 'Join Dave on Arma co-op');
    assert.equal(view({}).join, undefined, 'let in by the list: nothing to press');
    assert.equal(view({canJoin: false}).join, undefined);
    assert.equal(view({reader: 'locked', canJoin: true}).join, undefined, 'never for a locked reader');
    const full = view({canJoin: true, schedule: [{id: ID, title: 'Arma co-op', startsAt: NOW + (2 * HOUR), userId: 'u-m', who: 'Dave', category: 'game', joined: twelve}]});
    assert.equal(full.join.kind, 'full');
});

check('the panel words the let-in footer and offers Join by memberLogic', () => {
    const sidebar = sourceOf('src/components/Sidebar.tsx');
    assert.match(sidebar, /aria-label=\{letInWord\(me\)\}/, 'the footer’s name');
    assert.match(sidebar, /<span className='vntv-watchonly-word'>\{letInWord\(me\)\}<\/span>/, 'the footer’s word');
    assert.doesNotMatch(sidebar, /\{'Watch only'\}/, 'no Watch only of its own');
    assert.match(sidebar, /canJoin=\{mayJoinPlans\(access, me\)\}/, 'Up next’s Join');
    const card = sourceOf('src/components/PlanPostCard.tsx');
    assert.match(card, /canJoin: mayJoinPlans\(access, me\),/, 'a shared plan’s Join');
});

check('mayChooseAwards: the You tab for linked readers, and for a member whose "me" says awards', () => {
    assert.equal(members.mayChooseAwards('linked', null), true);
    assert.equal(members.mayChooseAwards('letIn', {everybody: true, can: ['vote', 'join', 'awards']}), true);
    assert.equal(members.mayChooseAwards('letIn', member), false, 'a member whose server does not say awards');
    assert.equal(members.mayChooseAwards('letIn', listed), false, 'somebody on the let-in list');
    assert.equal(members.mayChooseAwards('letIn', {can: ['awards']}), false, 'can without everybody is nothing');
    assert.equal(members.mayChooseAwards('locked', {everybody: true, can: ['awards']}), false);
    assert.equal(members.mayChooseAwards('unknown', {everybody: true, can: ['awards']}), false);
});

check('the Trophies card offers You, and asks for the reader’s awards, by mayChooseAwards', () => {
    const modal = sourceOf('src/components/LeaderboardModal.tsx');
    assert.match(modal, /const ownAwards = mayChooseAwards\(access, getIdentity\(\)\);/);
    assert.match(modal, /if \(ownAwards && meUserId\) \{\n\s+readyAwardsMine\(/);
    assert.match(modal, /if \(ownAwards && meUserId\) \{\n\s+tabs\.push\(\{id: 'you', label: 'You'\}\);/);
    assert.doesNotMatch(modal, /access === 'linked'/);
});

check('upvotes follow the server’s canVote for every clip, a member’s included: the panel has no rule of its own', () => {
    const cardSource = sourceOf('src/components/ClipCard.tsx');
    assert.match(cardSource, /clip\.canVote/);
    assert.doesNotMatch(cardSource, /access === 'linked'/);
});

check('unlinkConfirmWords: a member stays a member, the let-in list watches only, anybody else is locked', () => {
    assert.equal(members.unlinkConfirmWords({alsoLetIn: true, alsoMember: true}, 'Matty'),
        'Unlink? You stay a member: you can still watch, upvote clips and join plans.');
    assert.equal(members.unlinkConfirmWords({alsoLetIn: true}, 'Matty'),
        'Unlink? You will be able to watch only, until you enter your bearer token again.');
    assert.equal(members.unlinkConfirmWords({alsoLetIn: false}, 'Matty'),
        'Unlink? Matty locks for you until you enter your bearer token again.');
    assert.equal(members.unlinkConfirmWords(null, 'Matty'),
        'Unlink? Matty locks for you until you enter your bearer token again.');

    // One made here comes back with one press.
    const publishKey = {made: true};
    assert.equal(members.unlinkConfirmWords({publishKey, alsoLetIn: true, alsoMember: true}, 'Matty'),
        'Unlink? You stay a member: you can still watch, upvote clips and join plans.');
    assert.equal(members.unlinkConfirmWords({publishKey, alsoLetIn: true}, 'Matty'),
        'Unlink? You will be able to watch only, until you set up streaming again or enter a bearer token.');
    assert.equal(members.unlinkConfirmWords({publishKey}, 'Matty'),
        'Unlink? Matty locks for you until you set up streaming again or enter a bearer token.');
    assert.equal(members.unlinkConfirmWords({publishKey: {canMake: true}}, 'Matty'),
        'Unlink? Matty locks for you until you enter your bearer token again.');
});

check('accessAfterUnlink: a member stays let in as a member, so the streams play on; the lock only for nobody let in', () => {
    assert.deepEqual(members.accessAfterUnlink({alsoLetIn: true, alsoMember: true}), {access: 'letIn', everybody: true});
    assert.deepEqual(members.accessAfterUnlink({alsoLetIn: true}), {access: 'letIn'});
    assert.deepEqual(members.accessAfterUnlink({alsoLetIn: false}), {access: 'locked'});
    assert.deepEqual(members.accessAfterUnlink(undefined), {access: 'locked'});
});

check('the panel words Unlink and follows it by memberLogic, and "me" carries alsoMember', () => {
    const sidebar = sourceOf('src/components/Sidebar.tsx');
    assert.match(sidebar, /return unlinkConfirmWords\(me, name\);/);
    assert.match(sidebar, /setIdentity\(\{\.\.\.base, streamKey: '', \.\.\.accessAfterUnlink\(base\), clipsStreamer: undefined, publishKey: undefined\}\);/);
    assert.doesNotMatch(sidebar, /alsoLetIn/, 'no unlink rule of its own');
    assert.match(sourceOf('src/types.ts'), /alsoLetIn\?: boolean;\n\s+alsoMember\?: boolean;/);
});

check('adminUnlinkNote: the admin card says a member is still a member, offers Remove only for the let-in list, and a lock otherwise', () => {
    assert.deepEqual(members.adminUnlinkNote({wasLinked: true, letIn: true, member: true}, 'alice', 'Matty'),
        {text: 'Unlinked. @alice is still a member.'});
    assert.deepEqual(members.adminUnlinkNote({wasLinked: true, letIn: true, member: false}, 'alice', 'Matty'),
        {text: 'Unlinked. @alice is still let in to watch.', stillLetIn: 'alice'});
    assert.deepEqual(members.adminUnlinkNote({wasLinked: true, letIn: true}, 'alice', 'Matty'),
        {text: 'Unlinked. @alice is still let in to watch.', stillLetIn: 'alice'}, 'an answer with no member flag');
    assert.deepEqual(members.adminUnlinkNote({wasLinked: true, letIn: false, member: false}, 'alice', 'Matty'),
        {text: 'Unlinked. Matty is locked for @alice.'});
    assert.deepEqual(members.adminUnlinkNote({wasLinked: false, letIn: true, member: true}, 'alice', 'Matty'),
        {text: '@alice had no linked stream.'});

    // On a server that makes bearer tokens, what became of theirs.
    const said = (answer) => members.adminUnlinkNote({member: false, letIn: false, blocked: true, ...answer}, 'alice', 'Matty').text;
    assert.equal(said({wasLinked: true, made: true, replaced: true}),
        'Unlinked. Matty is locked for @alice. Their bearer token no longer works, and they can’t set up streaming again until you allow it.');
    assert.equal(said({wasLinked: true, made: true, replaced: false}),
        'Unlinked. Matty is locked for @alice. Their bearer token stops working once Broadcast Box answers, and they can’t set up streaming again until you allow it.');
    assert.equal(said({wasLinked: true, made: false, replaced: false}),
        'Unlinked. Matty is locked for @alice. They can’t set up streaming until you allow it. Their own bearer token still works on Broadcast Box, so remove it there.');
    assert.equal(said({wasLinked: false, made: false, replaced: false}),
        '@alice had no linked stream. They can’t set up streaming until you allow it.');
    assert.deepEqual(members.adminUnlinkNote({wasLinked: true, letIn: true, member: false, blocked: true, made: true, replaced: true}, 'alice', 'Matty').stillLetIn, 'alice');

    const card = sourceOf('src/components/AdminAccess.tsx');
    assert.match(card, /const said = adminUnlinkNote\(answer, username, PRODUCT_NAME\);\n\s+setNote\(said\.text, said\.stillLetIn\);/);
    assert.doesNotMatch(card, /answer\.letIn/, 'no unlink sentence of its own');
    assert.match(sourceOf('src/client.ts'), /adminUnlink = \(username: string\): Promise<\{ok: boolean\} & AdminUnlinkAnswer>/);
});

check('letInWords: a member let in by Let everybody in hears the member words, somebody let in by name the watch-only words', () => {
    assert.equal(locks.letInWords(true), 'An admin let you in as a member.');
    assert.equal(locks.letInWords(false), 'An admin let you in to watch.');
    assert.equal(locks.letInWords(members.isMember({everybody: true, can: ['vote', 'join']})), 'An admin let you in as a member.');
    assert.equal(locks.letInWords(members.isMember(listed)), 'An admin let you in to watch.');
});

check('PanelGate says the let-in words by letInWords and isMember, as the footer words Member', () => {
    const gate = sourceOf('src/components/PanelGate.tsx');
    assert.match(gate, /access === 'letIn' \? letInWords\(isMember\(me\)\) : UNLOCKED_WORDS;/);
    assert.doesNotMatch(gate, /\bLET_IN_WORDS\b/, 'no let-in words of its own');
});

check('unlinkedWords: a member who unlinks hears the member words, somebody let in by name the watch-only words, from PanelGate and docs/unlocking.md', () => {
    assert.equal(locks.unlinkedWords(true), 'Unlinked. You are still a member.');
    assert.equal(locks.unlinkedWords(false), 'Unlinked. You can still watch.');
    assert.equal(locks.unlinkedWords(members.isMember(members.accessAfterUnlink({alsoMember: true}))), 'Unlinked. You are still a member.');
    assert.equal(locks.unlinkedWords(members.isMember(members.accessAfterUnlink({alsoLetIn: true}))), 'Unlinked. You can still watch.');

    const gate = sourceOf('src/components/PanelGate.tsx');
    assert.match(gate, /before === 'linked' && access === 'letIn'\) \{\n\s+say\(unlinkedWords\(isMember\(me\)\)\);/);
    assert.doesNotMatch(gate, /\bWATCH_ONLY_WORDS\b/, 'no watch-only words of its own');

    const doc = readFileSync(new URL('../docs/unlocking.md', import.meta.url), 'utf8').replace(/\s+/g, ' ');
    assert.match(doc, /Somebody let in by name gets the watch-only panel, and a screen reader hears "Unlinked\. You can still watch\." A member, while \[Let everybody in\]\(#let-everybody-in\) is on, gets the member's panel, and a screen reader hears "Unlinked\. You are still a member\."/);
    assert.doesNotMatch(doc, /the panel comes back watch only/);
});

check('the Snoopers board’s line says who is counted: linked people, and every member while an admin lets everybody in', () => {
    const modal = sourceOf('src/components/LeaderboardModal.tsx');
    assert.match(modal, /\{'Time spent watching other people’s streams here, by people who have linked their stream and, while an admin lets everybody in, by every member\. Several at once count once; your own stream and 24\/7 channels never count\.'\}/);
    assert.doesNotMatch(modal, /for people who have linked their stream\. Several/, 'not linked people alone');
});

check('docs/awards.md and docs/install.md say members are counted on Top Snoopers while Let everybody in is on', () => {
    const doc = (name) => readFileSync(new URL(`../docs/${name}`, import.meta.url), 'utf8').replace(/\s+/g, ' ');
    const awards = doc('awards.md');
    assert.doesNotMatch(awards, /Only people who have linked their account with their bearer token are counted/);
    assert.match(awards, /People who have linked their account with their bearer token are counted, and while \[Let everybody in\]\(unlocking\.md#let-everybody-in\) is on so is every member: every other active account that is not a guest or a bot, people on the let-in list included\. Nobody else is counted: not somebody let in only by the let-in list, and never a guest who has not linked\./);
    const install = doc('install.md');
    assert.doesNotMatch(install, /Only people who have linked their stream are counted\./);
    assert.match(install, /People who have linked their stream are counted, and every member while \*\*Let everybody in\*\* is on\./);
    assert.doesNotMatch(readFileSync(new URL('../plugin.json', import.meta.url), 'utf8'), /Only people with a linked stream are counted/);
});

// ---- The WHIP address ----

check('whipShown: an https address, to a reader who may open the panel, and nothing otherwise', () => {
    const whip = 'https://tv.example.com/api/whip';
    assert.equal(members.whipShown({whip}, 'linked'), whip);
    assert.equal(members.whipShown({whip}, 'letIn'), whip);
    assert.equal(members.whipShown({whip: ` ${whip} `}, 'letIn'), whip);
    assert.equal(members.whipShown({whip: 'HTTPS://TV.example.com/api/whip'}, 'linked'), 'HTTPS://TV.example.com/api/whip', 'the scheme in any case');
    assert.equal(members.whipShown({whip}, 'locked'), '', 'never to a locked reader');
    assert.equal(members.whipShown({whip}, 'unknown'), '');
    assert.equal(members.whipShown({}, 'linked'), '', 'none set');
    assert.equal(members.whipShown(null, 'linked'), '');
    for (const odd of ['http://tv.example.com/api/whip', 'https://dave:secret@tv.example.com/api/whip', 'https://tv.example.com/api/whip?token=x', 'https://tv.example.com/api/whip#x', 'javascript:alert(1)', 'https://', 'https://tv.example.com/a b']) {
        assert.equal(members.whipShown({whip: odd}, 'linked'), '', odd);
    }
});

check('WhipLine: Stream to, the address, and a small copy button with its name, Copied for a screen reader', () => {
    assert.equal(members.STREAM_TO, 'Stream to');
    assert.equal(members.COPY_WHIP, 'Copy the WHIP address');
    assert.equal(members.WHIP_COPIED, 'Copied');
    const line = sourceOf('src/components/WhipLine.tsx');
    assert.match(line, /if \(address === ''\) \{\n\s+return null;/, 'nothing at all without one');
    assert.match(line, /aria-label=\{COPY_WHIP\}/);
    assert.match(line, /navigator\.clipboard\.writeText\(address\)/);
    assert.match(line, /role='status'/);
});

check('the WHIP line is under the link key sheet’s head and above the let-in sheet’s token bar, and nowhere else', () => {
    const sidebar = sourceOf('src/components/Sidebar.tsx');
    assert.match(sidebar, /headingRef=\{linkHeadingRef\}\n\s+\/>\n\s+<WhipLine address=\{whipShown\(me, access\)\}\/>/, 'under the relink sheet’s head');
    assert.match(sidebar, /<WhipLine address=\{whipShown\(me, access\)\}\/>\n\s+<TokenBar/, 'in the let-in footer’s link sheet');
    assert.equal((sidebar.match(/<WhipLine /g) || []).length, 2);
    const components = new URL('../webapp/src/components/', import.meta.url);
    const drawing = readdirSync(components).filter((file) => /\.tsx$/.test(file) && readFileSync(new URL(file, components), 'utf8').includes('<WhipLine'));
    assert.deepEqual(drawing, ['Sidebar.tsx'], 'never the lock screen');
});

check('"me" carries everybody, can and whip', () => {
    const types = sourceOf('src/types.ts');
    assert.match(types, /everybody\?: boolean;\n\s+can\?: string\[\];\n\s+whip\?: string;/);
});

check('the server’s own answer for a member (contract/fixtures/access-everybody.json) is a member by isMember, with the footer’s word and the banner and colours in its sheet', () => {
    const answer = JSON.parse(readFileSync(new URL('../contract/fixtures/access-everybody.json', import.meta.url), 'utf8'));
    assert.equal(answer.access, 'letIn');
    assert.equal(members.isMember(answer), true);
    assert.equal(members.letInWord(answer), 'Member');
    assert.equal(members.mayJoinPlans(answer.access, answer), true);
    assert.equal(members.mayChooseAwards(answer.access, answer), true);
    assert.equal(members.isMember({...answer, everybody: undefined}), false, 'somebody on the let-in list is not a member');
    assert.equal(members.isMember(null), false);

    const sidebar = sourceOf('src/components/Sidebar.tsx');
    assert.match(sidebar, /\{isMember\(me\) && mayHaveBanner\(profileOf\(me\.userId\)\) \? \(/, 'the let-in sheet’s banner and colours go by isMember');
    assert.doesNotMatch(sidebar, /\.everybody\b/, 'the sheet reads everybody only through memberLogic');
});

// ---- Bearer tokens the server makes (server/publishkeys.go) ----

const answerOf = (name) => JSON.parse(readFileSync(new URL(`../contract/fixtures/${name}.json`, import.meta.url), 'utf8'));

check('the server’s own answers: Set up streaming for one who may have a token made, the token for one who has one, and never both', () => {
    const may = answerOf('access-can-set-up');
    assert.equal(tokens.maySetUp(may, may.access), true);
    assert.equal(tokens.hasOwnToken(may, may.access), false);

    const has = answerOf('access-set-up');
    assert.equal(tokens.maySetUp(has, has.access), false);
    assert.equal(tokens.hasOwnToken(has, has.access), true);
    assert.equal(tokens.tokenWasReplaced(has, has.access), false);

    const replaced = answerOf('access-token-replaced');
    assert.equal(tokens.hasOwnToken(replaced, replaced.access), true);
    assert.equal(tokens.tokenWasReplaced(replaced, replaced.access), true);
});

check('nothing of it for a server that makes none, an unread “me”, or an odd answer', () => {
    for (const me of [null, undefined, {}, {publishKey: undefined}, {publishKey: {}}, {publishKey: {canMake: 'yes', made: 1, replaced: 1}}]) {
        for (const access of ['linked', 'letIn', 'locked', 'unknown']) {
            assert.equal(tokens.maySetUp(me, access), false);
            assert.equal(tokens.hasOwnToken(me, access), false);
            assert.equal(tokens.tokenWasReplaced(me, access), false);
        }
    }
    assert.equal(tokens.maySetUp({publishKey: {canMake: true}}, 'linked'), false, 'never to somebody linked');
    assert.equal(tokens.hasOwnToken({publishKey: {made: true}}, 'letIn'), false, 'never to somebody not linked');
    assert.equal(tokens.tokenWasReplaced({publishKey: {replaced: true}}, 'linked'), false, 'only one made here');
});

check('its words: the button, the token by OBS’s name for it, and where it goes', () => {
    assert.equal(tokens.SET_UP, 'Set up streaming');
    assert.equal(tokens.OWN_TOKEN, 'Bearer token');
    assert.equal(tokens.OTHER_TOKEN, 'Another bearer token');
    assert.equal(tokens.OWN_TOKEN_HEAD, 'Your stream');
    assert.equal(tokens.setUpHint('Movie Night Club'), 'No bearer token yet? Movie Night Club can make one for you, for OBS or anything else that streams with WHIP.');
    assert.equal(tokens.whereItGoes('https://tv.example.com/api/whip'), 'In OBS, under Settings → Stream: choose WHIP, then enter the address and this token.');
    assert.equal(tokens.whereItGoes(''), 'In OBS, under Settings → Stream: choose WHIP, then enter this token.');
});

check('the token is asked for on a press and kept in its own component alone, which only the link key’s sheet draws', () => {
    const components = new URL('../webapp/src/components/', import.meta.url);
    const using = (text) => readdirSync(components).filter((file) => /\.tsx$/.test(file) && readFileSync(new URL(file, components), 'utf8').includes(text));
    assert.deepEqual(using('<OwnToken\n'), ['Sidebar.tsx']);
    assert.deepEqual(using('showOwnToken'), ['OwnToken.tsx']);
    assert.deepEqual(using('newOwnToken'), ['OwnToken.tsx']);

    const own = sourceOf('src/components/OwnToken.tsx');
    assert.doesNotMatch(own, /useEffect\(\(\) => \{[^}]*(show|new)OwnToken/, 'never by itself');
    assert.doesNotMatch(own, /localStorage|sessionStorage|console\./);
    assert.match(own, /window\.setTimeout\(hide, SHOWN_MS\)/, 'hidden again after a while');
    assert.match(own, /document\.visibilityState === 'hidden'\) \{\n\s+hide\(\);/, 'and out of sight');
    assert.doesNotMatch(sourceOf('src/ownToken.ts'), /token\s*[:=]\s*string/, 'what opens the sheet holds no token');
});

check('Set up streaming is on the lock and in the let-in footer’s sheet, by maySetUp, and the sheet that shows the token opens after it', () => {
    const lock = sourceOf('src/components/LockScreen.tsx');
    assert.match(lock, /if \(!opening && accessNow !== 'linked'\) \{\n\s+setUpAsOpened\.current = maySetUp\(me, accessNow\);/);
    assert.match(lock, /if \(saved\?\.streamKey\) \{\n\s+requestOwnToken\(\);/);
    const sidebar = sourceOf('src/components/Sidebar.tsx');
    assert.match(sidebar, /setUp=\{maySetUp\(me, access\)\}/);
    assert.match(sidebar, /if \(ownTokenAsked && ownTokenThere && takeOwnTokenRequest\(\)\) \{\n[^}]*linkFocusElsewhere\.current = [^}]*openLink\(linkKeyRef\.current\);/);
    assert.match(sidebar, /ownTokenNews !== '' && !editingLink \? \(/, 'a replaced one is said over the bar');
    assert.match(sidebar, /ownTokenNews = ownTokenThere \? tokenNews\(tokenWasReplaced\(me, access\), ownTokenUnseen\) : '';/);
});

check('a new token is said until the reader has seen it, also once the server counts it as seen', () => {
    assert.equal(tokens.tokenNews(false, ''), '');
    assert.equal(tokens.tokenNews(true, ''), tokens.TOKEN_REPLACED);
    assert.equal(tokens.tokenNews(true, 'unsure'), tokens.TOKEN_REPLACED, 'the server knows');
    assert.equal(tokens.tokenNews(false, 'replaced'), tokens.TOKEN_REPLACED);
    assert.equal(tokens.tokenNews(false, 'made'), 'You have a new bearer token. The old one no longer works, so put the new one into OBS.');
    assert.equal(tokens.tokenNews(false, 'unsure'), 'Your bearer token may have been replaced. Check that OBS has the one you have now.');
    assert.equal(tokens.TOKEN_REPLACED, `${tokens.TOKEN_MADE} This happens when your password or your account changes, or when an admin resets it.`);

    const own = sourceOf('src/components/OwnToken.tsx');
    assert.equal(own.match(/\bseen\(/g).length, 4, 'shown, made, copied, or there to be copied');
    assert.match(own, /setToken\(answer\);\n\s+seen\(false\);/);
    assert.match(own, /setToken\(answer\);\n\s+seen\(true\);/);
});

check('a press of Set up streaming is with the server as a token is, and its refusal is not the bar’s', () => {
    const typed = locks.tokenReducer(locks.TOKEN_START, {type: 'type', value: 'half a tok'});
    const making = locks.tokenReducer(typed, {type: 'make'});
    assert.deepEqual(making, {phase: 'checking', token: 'half a tok', code: '', text: '', making: true}, 'what was typed stays');
    assert.equal(locks.tokenStatus(making, 'Matty').text, locks.TOKEN_MAKING);
    assert.equal(locks.tokenReducer(making, {type: 'make'}), making, 'once');
    assert.equal(locks.tokenReducer(making, {type: 'submit'}), making);
    const refused = locks.tokenReducer(making, {type: 'refused', code: 'guest', text: 'Guests can’t set up streaming here.'});
    assert.equal(refused.making, true);
    assert.deepEqual(locks.tokenStatus(refused, 'Matty'), {text: 'Guests can’t set up streaming here.', error: true});
    assert.equal(locks.tokenReducer(refused, {type: 'submit'}).making, undefined, 'the bar’s own turn');
    assert.equal(locks.tokenReducer(refused, {type: 'escape'}).making, undefined);
});

check('everybody’s streams by the server’s own answer: who looks after the token, and why one can’t be taken over', () => {
    const {people} = answerOf('admin-publish-keys');
    const [bob, boss, chief, dan, dave] = people;
    assert.deepEqual(people.map((person) => [person.canTake, person.canReset]), [[true, false], [true, false], [false, false], [true, false], [false, true]]);
    assert.equal(streams.streamMeta(dan, 'Matty'), 'tv-dan · Token set up by hand');
    assert.equal(streams.streamMeta(dave, 'Matty'), 'tv-dave · Token looked after by Matty');
    assert.equal(streams.streamMeta(chief, 'Matty'), 'tv-allday · Token set up by hand. It is one of the 24/7 stream keys, so its token stays as it is.');

    assert.equal(streams.streamMeta(boss, 'Matty'), 'tv-boss-two · Token set up by hand. Taking it over ends their other stream, tv-boss.');

    assert.deepEqual([bob, boss, chief, dan, dave].map(streams.takenWithAll), [true, false, false, true, false]);
    assert.equal(streams.takeQuestion(dan, 'Matty'), 'Click again to let Matty look after @dan’s stream. It keeps its name, its hours and its token, and stays theirs for good.');
    assert.equal(streams.takeQuestion({...dan, username: ''}, 'Matty'), 'Click again to let Matty look after their stream. It keeps its name, its hours and its token, and stays theirs for good.');
    assert.equal(streams.takeQuestion(boss, 'Matty'), 'Click again to let Matty look after @boss’s stream. It keeps its name, its hours and its token, and stays theirs for good. Their other stream, tv-boss, stops working.');
    assert.equal(streams.takeAllWords(7), 'Take over all 7');
    assert.equal(streams.takeAllQuestion(7, 'Matty'), 'Click again to let Matty look after 7 streams. They keep their names, their hours and their tokens, and stay for good with whoever has them linked now.');
    assert.equal(streams.resetQuestion(dave), 'Click again to give @dave a new bearer token. The one in their OBS stops working.');
    assert.equal(streams.resetNote({ok: true, told: true}, dave, 'Matty'), '@dave has a new bearer token. Matty tells them to put it into OBS.');
    assert.equal(streams.resetNote({ok: true, told: true}, {...dave, username: ''}, 'Matty'), 'They have a new bearer token. Matty tells them to put it into OBS.');
    assert.equal(streams.resetNote({ok: true, told: false}, dave, 'Matty'), '@dave has a new bearer token. They have unlinked their stream, so Matty can’t tell them until they set up streaming again.');

    const taken = answerOf('admin-publish-keys-taken');
    assert.deepEqual(streams.takenNote(taken, null, 'Matty'), {
        note: 'Matty took over 1 stream. Nothing changes in anybody’s OBS.',
        error: '@bob: Broadcast Box has no reserved stream with this name.',
    });
    assert.deepEqual(streams.takenNote({ok: true, taken: 0, failed: taken.failed}, bob, 'Matty'), {note: '', error: 'Broadcast Box has no reserved stream with this name.'});
    assert.deepEqual(streams.takenNote({ok: true, taken: 1, failed: []}, dan, 'Matty'), {note: 'Matty looks after @dan’s stream now. Nothing changes in their OBS.', error: ''});
    assert.deepEqual(streams.takenNote({ok: true, taken: 1, failed: []}, boss, 'Matty'), {note: 'Matty looks after @boss’s stream now. Their other one, tv-boss, no longer works.', error: ''});
    assert.deepEqual(streams.takenNote({ok: true, taken: 0, failed: []}, null, 'Matty'), {note: 'There was no stream to take over.', error: ''});
});

check('the Access card takes over and resets on a second press only, and an older server’s answer lists nobody', () => {
    const card = sourceOf('src/components/AdminAccess.tsx');
    for (const [press, call] of [['take', 'takePublishKeys('], ['reset', 'resetPublishKey(']]) {
        const [, body] = card.split(`const ${press} = (`);
        assert.match(body.slice(0, body.indexOf(call)), /if \(!confirm\.press\([^\n]+\) \{\n\s+return;\n/, call);
        assert.equal(card.split(call).length, 2, 'from one place');
    }
    assert.match(card, /const streamers = \(keys\?\.on && keys\.people\) \|\| \[\];/);
    assert.match(card, /\{streamers\.length > 0 \|\| streamsSay \? \(\n\s+<AdminStreams/, 'and what was said stays, though the list is empty by then');
});

console.log(`check-people: ${checks} checks passed`);
