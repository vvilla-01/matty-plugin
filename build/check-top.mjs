// The three most upvoted clips, kept past the retention while Keep the 3
// most upvoted clips is on (server/clips_top.go), as the panel shows them,
// checked without a browser. A kept clip comes with expiresAt 0 and its rank
// in top, 1 to 3; the snapshot's clips say keepTop while the setting is on.
//
// - A kept clip never reads as going: "Kept while in the top 3" where its
//   time to go shows on the System Console's line, nothing in that place on
//   the viewer's line, no "GOES IN" tag on its picture, and it never counts
//   as the oldest to go.
// - Its picture carries "Top 1" to "Top 3" with a trophy, in the grid and on
//   a shared clip's card, and the card's name says it too.
// - Top orders by upvotes, then by rank, then newest first, then id.
// - A shared clip's card with the server's card in hand goes by that card:
//   expiresAt 0 is never expired. With no card in hand, while keepTop is
//   true, nothing is called expired by arithmetic: the server's gone mark
//   says it. A card with no expiresAt (an older server) keeps the arithmetic.
// - While keepTop is true the list says so under its New and Top.
// - The lab's world has the setting and a kept clip.
//
// webapp/src/clipLogic.ts imports nothing, so it is transpiled with the
// project's own TypeScript, imported from a data URL and run here; the
// components, the types, the stylesheet and the lab are read as text. Run
// from the project root (make check-webapp).

import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {createRequire} from 'node:module';

const require = createRequire(import.meta.url);
const ts = require('../webapp/node_modules/typescript');

const read = (path) => readFileSync(new URL(`../webapp/${path}`, import.meta.url), 'utf8');

async function load(file) {
    const out = ts.transpileModule(read(file), {
        compilerOptions: {module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2020},
        fileName: file,
    });

    return import(`data:text/javascript;base64,${Buffer.from(out.outputText).toString('base64')}`);
}

const clips = await load('src/clipLogic.ts');
const styles = read('src/styles.ts');
const types = read('src/types.ts');
const card = read('src/components/ClipCard.tsx');
const post = read('src/components/ClipPostCard.tsx');
const list = read('src/components/ClipsModal.tsx');
const admin = read('src/components/AdminClips.tsx');
const viewer = read('src/components/ClipViewer.tsx');
const world = read('lab/world.ts');
const labClient = read('lab/mocks/client.ts');
const labPage = read('lab/index.tsx');

let checks = 0;
function check(name, run) {
    try {
        run();
        checks++;
    } catch (error) {
        console.error(`check-top: ${name}`);
        throw error;
    }
}

const DAY = 86400000;
const now = new Date(2026, 11, 7, 12, 0).getTime();

check('the words, as the design gives them', () => {
    assert.equal(clips.TOP_KEPT, 'Kept while in the top 3');
    assert.equal(clips.TOP_KEPT_LIST, 'The 3 most upvoted clips are kept.');
    assert.equal(clips.topBadge(1), 'Top 1');
    assert.equal(clips.topBadge(2), 'Top 2');
    assert.equal(clips.topBadge(3), 'Top 3');
    for (const none of [undefined, 0, -1, 4, 1.5, NaN]) {
        assert.equal(clips.topBadge(none), '', `no badge for ${none}`);
    }
});

check('expiresAt 0 is never: no time to go, no tag, never the oldest', () => {
    assert.equal(clips.goesWords(0, now), 'Kept while in the top 3');
    assert.equal(clips.goesWords(now + (5 * 3600000), now), 'goes in 5 hours', 'a time still reads as one');
    assert.equal(clips.goesWords(now + 30000, now), 'goes in a moment');
    assert.equal(clips.expiryTag(0, now), null);
    assert.equal(clips.expiryTag(now + (19 * 3600000), now), 'GOES IN 19H', 'a clip that goes soon is still tagged');
    assert.equal(clips.oldestGoesAt([{expiresAt: 0}, {expiresAt: now + (2 * DAY)}, {expiresAt: now + DAY}, {expiresAt: 0}]), now + DAY);
    assert.equal(clips.oldestGoesAt([{expiresAt: 0}]), 0, 'only kept clips: nothing goes');
    assert.equal(clips.oldestGoesAt([]), 0);
});

const bob = {userId: 'u-bob', name: 'Bob'};
const dave = {userId: 'u-dave', name: 'Dave'};

check('the System Console’s line says a kept clip is kept', () => {
    const line = clips.adminClipLine({clipper: {displayName: 'Bob', username: 'bob', name: 'Bob', userId: 'u-bob'}, streamer: dave,
        durationMs: 45000, createdAt: now - (40 * DAY), expiresAt: 0, bytes: 38 * 1000 * 1000, upvotes: 20}, now);
    assert.match(line.before, / · 40 days ago · Kept while in the top 3 · /);
    assert.match(admin, /oldestGoesAt\(clips\)/, 'AdminClips works out the oldest with oldestGoesAt');
    assert.doesNotMatch(admin, /clip\.expiresAt < soonest/, 'and not with its own arithmetic');
});

check('the viewer’s line leaves a kept clip’s time to go out, and says nothing in its place', () => {
    assert.match(viewer, /viewerMetaLine\(clip, now\)/, 'the viewer’s line is viewerMetaLine');
    assert.doesNotMatch(viewer, /goesWords\(/, 'and nothing else of the viewer words a time to go');
    const kept = clips.viewerMetaLine({durationMs: 45000, createdAt: now - (3 * DAY), expiresAt: 0}, now);
    assert.equal(kept, '0:45 · 3 days ago');
    assert.doesNotMatch(kept, /Kept while in the top 3/);
    assert.equal(clips.viewerMetaLine({durationMs: 45000, createdAt: now - (3 * DAY), expiresAt: now + (5 * 3600000)}, now),
        '0:45 · 3 days ago · goes in 5 hours', 'a clip that goes still says when');
});

check('Top orders by upvotes, then by rank, then newest, then id; New ignores the rank', () => {
    const clip = (id, upvotes, createdAt, top) => ({id, upvotes, createdAt, ...(top ? {top} : {})});
    const all = [
        clip('a', 5, 100, 0),
        clip('b', 5, 300, 0),
        clip('c', 5, 50, 2),
        clip('d', 5, 40, 1),
        clip('e', 9, 10, 3),
        clip('f', 1, 900, 0),
    ];
    assert.deepEqual(clips.orderClips(all, 'top').map((item) => item.id), ['e', 'd', 'c', 'b', 'a', 'f']);
    assert.deepEqual(clips.orderClips(all, 'new').map((item) => item.id), ['f', 'b', 'a', 'c', 'd', 'e']);
    assert.deepEqual(clips.orderClips([clip('y', 1, 1), clip('x', 1, 1)], 'top').map((item) => item.id), ['x', 'y']);
});

check('a card’s name says its rank, and only a kept card’s does', () => {
    const base = {clipper: bob, streamer: dave, durationMs: 45000, createdAt: now - (3 * DAY), upvotes: 14};
    assert.equal(clips.clipCardLabel({...base, top: 1}, 'that jump', now),
        'Play that jump — clipped by Bob from Dave’s stream, 45 seconds, 3 days ago, 14 upvotes, Top 1');
    assert.equal(clips.clipCardLabel(base, 'that jump', now),
        'Play that jump — clipped by Bob from Dave’s stream, 45 seconds, 3 days ago, 14 upvotes');
    assert.equal(clips.clipCardLabel({...base, top: 7}, 'that jump', now),
        'Play that jump — clipped by Bob from Dave’s stream, 45 seconds, 3 days ago, 14 upvotes');
});

// A shared clip's post, made forty days ago with a thirty day retention.
const postOf = (extra = {}) => ({
    type: 'custom_villanet_clip',
    message: 'Bob shared a clip.',
    props: {
        villanet_clip_id: '3f9a0c2e7b1d4a55', villanet_clip_title: 'that jump', villanet_clip_created_at: now - (40 * DAY),
        villanet_clip_duration_ms: 45000, villanet_clip_clipper: 'Bob', villanet_clip_clipper_id: 'u-bob',
        villanet_clip_streamer: 'Dave', villanet_clip_streamer_id: 'u-dave', ...extra,
    },
});
const cardOf = (extra = {}) => ({title: 'that jump', createdAt: now - (40 * DAY), durationMs: 45000, clipper: bob, streamer: dave, upvotes: 20, voted: false,
    canVote: true, ...extra});
const view = (input) => clips.cardView({post: postOf(), mayWatch: true, retentionDays: 30, now, fetch: {status: 'idle'}, name: 'Matty', ...input});

check('the props this check builds are a real shared clip', () => {
    assert.notEqual(view({}).state, 'fallback');
});

check('a card in hand with expiresAt 0 is live, with its rank', () => {
    const kept = view({fetch: {status: 'ok', card: cardOf({expiresAt: 0, top: 2})}, keepTop: true});
    assert.equal(kept.state, 'live');
    assert.equal(kept.top, 2);
    assert.match(kept.label, /, Top 2$/);

    const keptSettingOff = view({fetch: {status: 'ok', card: cardOf({expiresAt: 0})}});
    assert.equal(keptSettingOff.state, 'live', 'expiresAt 0 is never, whatever keepTop says');
    assert.equal(keptSettingOff.top, undefined);
});

check('a card in hand with a time goes by that time', () => {
    assert.equal(view({fetch: {status: 'ok', card: cardOf({expiresAt: now - 1000})}, keepTop: true}).state, 'gone-expired');
    assert.equal(view({fetch: {status: 'ok', card: cardOf({expiresAt: now + DAY})}}).state, 'live');
});

check('a card from an older server, with no expiresAt, keeps the arithmetic', () => {
    assert.equal(view({fetch: {status: 'ok', card: cardOf()}}).state, 'gone-expired');
});

check('with no card in hand, keepTop stops the arithmetic; the gone mark still counts', () => {
    assert.equal(view({mayWatch: false}).state, 'gone-expired', 'the setting off: today’s arithmetic');
    assert.equal(view({mayWatch: false, keepTop: false}).state, 'gone-expired');
    assert.equal(view({mayWatch: false, keepTop: true}).state, 'locked');
    assert.equal(view({mayWatch: undefined, keepTop: true}).state, 'unknown');
    assert.equal(view({keepTop: true}).state, 'loading', 'a linked reader asks the server');
    assert.equal(clips.cardView({post: postOf({villanet_clip_gone: 'expired'}), mayWatch: false, retentionDays: 30, now, fetch: {status: 'idle'}, name: 'Matty', keepTop: true}).state,
        'gone-expired');
});

check('the types carry top and keepTop', () => {
    const block = (name) => {
        const found = types.match(new RegExp(`export type ${name} = \\{([\\s\\S]*?)\\n\\};`));
        assert.ok(found, `the type ${name}`);

        return found[1];
    };
    assert.match(block('Clip'), /\n {4}top\?: number;/);
    assert.match(block('ClipCard'), /\n {4}top\?: number;/);
    assert.match(block('ClipsInfo'), /\n {4}keepTop\?: boolean;/);
});

check('the grid’s card: the badge with a trophy on the picture, where the expiry tag would be', () => {
    assert.match(card, /const top = topBadge\(clip\.top\);/);
    assert.match(card, /\{top \? \(\n\s+<span className='vntv-clipcard-top'>\n\s+<TrophyIcon size=\{12\}\/>\n\s+\{top\}\n\s+<\/span>\n\s+\) : null\}/);
    assert.ok(card.indexOf('vntv-clipcard-top') < card.indexOf("className='vntv-clipcard-title'"), 'inside the picture');
    assert.match(card, /aria-label=\{clipCardLabel\(clip, shown, now, tagTitleOf\(clip\.tag\)\)\}/, 'the card’s name, which says the rank');
});

check('a shared clip’s card: the same badge from the card’s top, and keepTop passed in', () => {
    assert.match(post, /const keepTop = snapshot\.clips\?\.keepTop === true;/);
    assert.equal((post.match(/cardView\(\{post, mayWatch: watch, retentionDays, keepTop, now, fetch/g) || []).length, 2);
    assert.match(post, /\{view\.top \? \(\n\s+<span className='vntv-postclip-top'>\n\s+<TrophyIcon size=\{11\}\/>\n\s+\{topBadge\(view\.top\)\}\n\s+<\/span>\n\s+\) : null\}/);
});

check('the badges are styled, a trophy and the words on the picture', () => {
    for (const selector of ['.vntv-clipcard-top', '.vntv-postclip-top']) {
        const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
        const found = styles.match(new RegExp(`\\n${escaped} \\{([^}]*)\\}`));
        assert.ok(found, `a rule for ${selector}`);
        assert.match(found[1], /position: absolute;/);
        assert.match(found[1], /display: inline-flex;/);
    }
});

check('the list says the 3 are kept under its New and Top, only while keepTop is true', () => {
    assert.match(list, /\{info\?\.keepTop === true \? <p className='vntv-clips-topnote'>\{TOP_KEPT_LIST\}<\/p> : null\}/);
    assert.ok(list.indexOf('vntv-clips-topnote') > list.indexOf("aria-label='Order'"), 'under the order');
    assert.match(styles, /\n\.vntv-clips-topnote \{/);
});

check('the lab: the setting, a kept clip at expiresAt 0 with its rank, keepTop and the version', () => {
    assert.match(world, /\n {4}keepTopClips: boolean;/);
    assert.match(world, /expiresAt: rank > 0 \? 0 : clipExpiresAt\(entry, current\),/);
    assert.match(world, /\.\.\.\(rank > 0 \? \{top: rank\} : \{\}\),/);
    assert.match(world, /\.\.\.\(current\.keepTopClips \? \{keepTop: true\} : \{\}\),/);
    assert.match(world, /\|top\|\$\{labTopRankOf\(current, entry\.id\)\}/);
    assert.match(labClient, /labTopRankOf/, 'the cards route carries the rank too');
    assert.match(labPage, /<Row label='Top clips'>/);
});

console.log(`check-top: ${checks} checks passed`);
