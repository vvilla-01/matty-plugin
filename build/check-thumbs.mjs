// The clips' thumbs up, checked without a browser: the grid card's and the
// viewer's button (ClipCard.tsx UpvotePill) and the shared clip card's
// (ClipPostCard.tsx CardThumb). Each is at least 32 px high with an 18 px
// hand and a 14 px count, drawn at rest in a soft tint of the accent so it
// reads as a button, filled with the accent once the reader gave one, with
// a ring for the keyboard; named for a screen reader with its clip and its
// count, its state in aria-pressed, and "Thumbs up" as its tooltip. On the
// reader's own clip it stays a quiet count. On the grid it sits on the
// picture, where it is seen first, and the card does not grow for it.
//
// webapp/src/clipLogic.ts imports nothing, so it is transpiled with the
// project's own TypeScript, imported from a data URL and run here; the
// components and the stylesheet are read as text. Run from the project root
// (make check-webapp).

import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {createRequire} from 'node:module';

const require = createRequire(import.meta.url);
const ts = require('../webapp/node_modules/typescript');

const read = (path) => readFileSync(new URL(`../webapp/src/${path}`, import.meta.url), 'utf8');

async function load(file) {
    const out = ts.transpileModule(read(file), {
        compilerOptions: {module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2020},
        fileName: file,
    });

    return import(`data:text/javascript;base64,${Buffer.from(out.outputText).toString('base64')}`);
}

const clips = await load('clipLogic.ts');
const styles = read('styles.ts');
const card = read('components/ClipCard.tsx');
const viewer = read('components/ClipViewer.tsx');
const post = read('components/ClipPostCard.tsx');

let checks = 0;
function check(name, run) {
    try {
        run();
        checks++;
    } catch (error) {
        console.error(`check-thumbs: ${name}`);
        throw error;
    }
}

// The declarations of the one rule written exactly so, or a failure.
function rule(selector) {
    const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
    const found = styles.match(new RegExp(`\\n${escaped} \\{([^}]*)\\}`));
    assert.ok(found, `a rule for ${selector}`);

    return found[1];
}

const px = (declarations, property) => {
    const found = declarations.match(new RegExp(`(?:^|\\n)\\s*${property}: (\\d+)px;`));

    return found ? Number(found[1]) : NaN;
};

const dave = {userId: 'u-dave', name: 'Dave'};

check('the button is named with its clip and its count; the tooltip is "Thumbs up"', () => {
    assert.equal(clips.THUMBS_UP, 'Thumbs up');
    assert.equal(clips.upvoteLabel({title: 'that jump', streamer: dave, upvotes: 14}), 'Thumbs up, “that jump”, 14');
    assert.equal(clips.upvoteLabel({title: '', streamer: dave, upvotes: 1}), 'Thumbs up, Dave’s clip, 1');
    assert.equal(clips.upvoteLabel({title: '', streamer: {name: 'Stream 3f9a0c'}, upvotes: 0}), 'Thumbs up, this clip, 0');
    assert.equal(clips.upvoteLabel({title: 'x', streamer: dave, upvotes: -2}), 'Thumbs up, “x”, 0');
});

check('the grid’s and the viewer’s button: the label, aria-pressed, the tooltip and an 18 px hand', () => {
    const button = card.slice(card.indexOf("className='vntv-upvote'"));
    assert.match(button, /^className='vntv-upvote'\n\s+aria-pressed=\{clip\.voted\}\n\s+aria-label=\{upvoteLabel\(clip\)\}\n\s+title=\{THUMBS_UP\}/);
    assert.match(button, /<ThumbsUpIcon size=\{18\}\/>\n\s+<span>\{clip\.upvotes\}<\/span>\n\s+<\/button>/);
});

check('the reader’s own clip stays a quiet count, no button', () => {
    const own = card.slice(card.indexOf('if (clip.mine || !clip.canVote) {'), card.indexOf("<span className='vntv-upvote-wrap'>"));
    assert.match(own, /className='vntv-upvote vntv-upvote-static'/);
    assert.doesNotMatch(own, /<button/);
    const quiet = rule('.vntv-upvote-static');
    assert.match(quiet, /border-style: dashed;/);
    assert.match(quiet, /color: var\(--vntv-second\);/);
    assert.match(quiet, /background: var\(--vntv-bg\);/, 'no tint: it is not a button');
});

check('the pill: at least 32 px high, a 14 px count; at rest the accent on a faint wash of it', () => {
    const pill = rule('.vntv-upvote');
    assert.ok(px(pill, 'min-height') >= 32, 'at least 32 px high');
    assert.equal(px(pill, 'font-size'), 14);
    const rest = rule('button.vntv-upvote');
    assert.match(rest, /border-color: rgba\(var\(--vntv-accent-rgb\), 0\.\d+\);/);
    assert.match(rest, /color: var\(--vntv-accent\);/);
    assert.match(rest, /background: linear-gradient\(rgba\(var\(--vntv-accent-rgb\), 0\.\d+\), rgba\(var\(--vntv-accent-rgb\), 0\.\d+\)\), var\(--vntv-bg\);/,
        'a faint wash over the panel, so it reads on a picture too');
    const hover = rule('button.vntv-upvote:hover');
    assert.match(hover, /border-color: var\(--vntv-accent\);/);
    assert.match(rule('.vntv-upvote:focus-visible'), /box-shadow: 0 0 0 2px var\(--vntv-bg\), 0 0 0 4px var\(--vntv-focus\);/, 'a ring the keyboard sees on any ground');
    const given = rule('.vntv-upvote[aria-pressed="true"]');
    assert.match(given, /background: var\(--vntv-accent\);/, 'filled once given');
    assert.match(given, /color: var\(--vntv-on-accent\);/);
    assert.match(rule('.vntv-upvote[aria-pressed="true"] svg'), /fill: currentColor;/);
});

check('on the grid it sits on the picture’s top right, where it is seen first, and the card keeps its size', () => {
    const placed = rule('.vntv-clipcard .vntv-upvote');
    assert.match(placed, /grid-row: 1;/);
    assert.match(placed, /align-self: start;/);
    assert.match(placed, /margin: 6px 6px 0 0;/);
    assert.doesNotMatch(placed, /margin-bottom/);
    assert.equal(card.indexOf('<UpvotePill clip={clip}/>') > card.indexOf("className='vntv-clipcard-play'"), true, 'after the card’s own button, never inside it');
    const meta = rule('.vntv-clipcard-meta');
    assert.match(meta, /padding: 0 2px;/, 'the clipper’s line no longer keeps room for it');
    assert.doesNotMatch(styles, /\n\.vntv-clipcard-dur \{[^}]*top:/, 'the length stays at the bottom, clear of it');
});

check('in the viewer it sits beside the title, the first thing to press, never in a menu', () => {
    const head = viewer.slice(viewer.indexOf("<div className='vntv-clipview-head'>"));
    assert.match(head, /^<div className='vntv-clipview-head'>\n\s+<h3[\s\S]*?<\/h3>\n\s+<UpvotePill clip=\{clip\}\/>\n\s+<\/div>/);
    assert.ok(viewer.indexOf('<UpvotePill clip={clip}/>') < viewer.indexOf("className='vntv-clipview-actions'"), 'before Share, Report and Delete');
});

check('the shared clip card’s thumb: the same size and states, in Mattermost’s button colour', () => {
    const button = post.slice(post.indexOf("className='vntv-postclip-up'"));
    assert.match(button, /^className='vntv-postclip-up'\n\s+aria-pressed=\{votes\.voted\}\n\s+aria-label=\{`Thumbs up, \$\{votes\.count\}`\}\n\s+title=\{THUMBS_UP\}/);
    assert.match(button, /<ThumbsUpIcon size=\{18\}\/>/);
    const pill = rule('.vntv-postclip-up');
    assert.ok(px(pill, 'height') >= 32, 'at least 32 px high');
    assert.equal(px(pill, 'font-size'), 14);
    const rest = rule('button.vntv-postclip-up');
    assert.match(rest, /border-color: rgba\(var\(--button-bg-rgb, 28, 88, 217\), 0\.\d+\);/);
    assert.match(rest, /background: rgba\(var\(--button-bg-rgb, 28, 88, 217\), 0\.\d+\);/);
    assert.match(rest, /color: var\(--button-bg, #1c58d9\);/);
    const given = rule('.vntv-postclip-up[aria-pressed="true"]');
    assert.match(given, /background: var\(--button-bg, #1c58d9\);/);
    assert.match(given, /color: var\(--button-color, #ffffff\);/);
    const own = post.slice(post.indexOf('if (!votes.canVote) {'), post.indexOf('return (\n        <button'));
    assert.match(own, /className='vntv-postclip-up vntv-postclip-up-static'/, 'a quiet count when it cannot be given');
});

console.log(`check-thumbs: ${checks} checks passed`);
