// The mark on every picture in the chat and the GIF picker (webapp/src/pictureWay.ts): a shield on
// what this server handed out, a warning on what came straight from another site, and nothing on
// what is neither. The module is run here as it is written; the page, its pictures and what the
// browser tells of them are played from here.
//
//   node build/check-ways.mjs

import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';

import * as ts from './typescript.mjs';

const source = ts.transpileModule(readFileSync(new URL('../webapp/src/pictureWay.ts', import.meta.url), 'utf8'), {
    compilerOptions: {module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2020},
    fileName: 'pictureWay.ts',
}).outputText;
const {installPictureWays, siteWords, wasSentOn, wayOf} =
    await import(`data:text/javascript;base64,${Buffer.from(source).toString('base64')}`);

const HERE = 'https://chat.example.com';
const never = () => false;

// By its address alone.
const ways = [
    [`${HERE}/api/v4/files/abc/preview`, 'server'],
    [`${HERE}/api/v4/image?url=https%3A%2F%2Fpics.example.org%2Fa.gif`, 'server'],
    [`${HERE}/plugins/ceo.villa.matty/api/v1/gifs/picture?url=https%3A%2F%2Fmedia.giphy.com%2Fa.gif`, 'server'],
    ['https://pics.example.org/a.gif', 'site'],
    ['http://chat.example.com/api/v4/image?url=a', 'site'],
    ['https://chat.example.com:8443/api/v4/image?url=a', 'site'],
    ['https://chat.example.com.example.org/api/v4/image?url=a', 'site'],
    ['https://chat.example.com@example.org/api/v4/image?url=a', 'site'],
    ['data:image/gif;base64,R0lGODlhAQABAAAAACw=', null],
    [`blob:${HERE}/5f0c`, null],
    ['', null],
    ['about:blank', null],
];
for (const [address, way] of ways) {
    assert.equal(wayOf(address, HERE, never), way, address);
}
assert.equal(wayOf(`${HERE}/a`, HERE, () => true), 'site', 'an address here that led elsewhere');

// What a browser notes of a request.
assert.equal(wasSentOn({redirectStart: 0, responseStatus: 200, encodedBodySize: 5120}), false);
assert.equal(wasSentOn({redirectStart: 0, responseStatus: 304, encodedBodySize: 0}), false);
assert.equal(wasSentOn({redirectStart: 0, responseStatus: 0, encodedBodySize: 0}), true, 'another site that says nothing');
assert.equal(wasSentOn({redirectStart: 12.5, responseStatus: 0, encodedBodySize: 5120}), true, 'another site that lets it say');
assert.equal(wasSentOn({redirectStart: 12.5, responseStatus: 200, encodedBodySize: 5120}), false, 'a picture on this server, by way of its image proxy');
assert.equal(wasSentOn({redirectStart: 0, encodedBodySize: 0}), false, 'a browser that knows no status');

assert.equal(siteWords('https://media3.giphy.com/a.gif', HERE), 'This came straight from media3.giphy.com, not through this server.');
assert.equal(siteWords(`${HERE}/a`, HERE), 'This came straight from another site, not through this server.');

// A page, as far as the module looks at one.
class Element {
    constructor(frame) {
        Object.assign(this, {frame, attributes: {}, picture: null});
    }
    get title() { return this.attributes.title ?? ''; }
    set title(words) { this.attributes.title = words; }
    getAttribute(name) { return this.attributes[name] ?? null; }
    setAttribute(name, value) { this.attributes[name] = value; }
    removeAttribute(name) { delete this.attributes[name]; }
    matches(selector) { return selector.split(', ').includes(this.frame); }
    closest(selector) {
        const written = selector.includes('.AdvancedTextEditor');

        return (written ? this.written : !this.away && selector.includes('.post, ')) ? this : null;
    }
    querySelector() { return this.picture; }
}
class Loaded {
    constructor(frame, address, side = 200) {
        Object.assign(this, {in: frame, currentSrc: address, side, complete: false, naturalWidth: 0});
        frame.picture = this;
    }
    closest(selector) { return selector.split(', ').includes(this.in?.frame) ? this.in : null; }
    getBoundingClientRect() { return {width: this.side, height: this.side}; }
}
class HTMLImageElement extends Loaded {}
class HTMLIFrameElement extends Loaded {}

const observed = new Set();
const heard = {};
const pictures = [];
let tellSizes;
let tellRequests;
let stopped = 0;
Object.assign(globalThis, {
    HTMLImageElement,
    HTMLIFrameElement,
    ResizeObserver: class {
        constructor(told) { tellSizes = told; }
        observe(picture) { observed.add(picture); }
        unobserve(picture) { observed.delete(picture); }
        disconnect() { observed.clear(); stopped++; }
    },
    PerformanceObserver: class {
        constructor(told) { tellRequests = (...entries) => told({getEntries: () => entries}); }
        observe(what) { assert.deepEqual(what, {type: 'resource', buffered: true}); }
        disconnect() { stopped++; }
    },
    window: {location: {origin: HERE}},
    document: {
        images: pictures,
        addEventListener: (event, told, capture) => { assert.equal(capture, true); heard[event] = told; },
        removeEventListener: (event, told) => { assert.equal(heard[event], told); delete heard[event]; },
        querySelectorAll: () => pictures.map((picture) => picture.in).filter((frame) => frame?.getAttribute('data-vntv-way')),
    },
});

const add = (frame, address, side, Kind = HTMLImageElement) => {
    const picture = new Kind(new Element(frame), address, side);
    pictures.push(picture);

    return picture;
};
const settle = (...some) => tellSizes(some.map((target) => ({target})));
const load = (...some) => some.forEach((target) => {
    heard.load({target});
    if (observed.has(target)) {
        settle(target);
    }
});
const wayAt = (picture) => picture.in.getAttribute('data-vntv-way');

// There before the plugin was, and loaded; and one that has yet to load.
const early = Object.assign(add('.image-loaded-container', `${HERE}/api/v4/files/a/preview`), {complete: true, naturalWidth: 800});
const late = add('.image-loaded-container', 'https://pics.example.org/a.png');
const uninstall = installPictureWays();
assert.deepEqual([...observed], [early]);
settle(early);
assert.equal(wayAt(early), 'server');
assert.equal(early.in.title, '', 'a shield says nothing of itself');
assert.equal(wayAt(late), null, 'nothing is said of a picture that is not there yet');
load(late);
assert.equal(wayAt(late), 'site');
assert.equal(late.in.title, 'This came straight from pics.example.org, not through this server.');

// Another picture in its place, and then one that fails.
late.currentSrc = `${HERE}/api/v4/image?url=x`;
load(late);
assert.equal(wayAt(late), 'server');
assert.equal(late.in.title, '');
heard.error({target: late});
assert.equal(wayAt(late), null);
assert.ok(!observed.has(late));

// The face beside a card's author, a picture that is hidden until it has its size, and one with
// words of its own.
const icon = add('.image-loaded-container', 'https://pics.example.org/icon.png', 20);
const hidden = add('.image-loaded-container', 'https://pics.example.org/b.png', 0);
const worded = add('.image-loaded-container', 'https://pics.example.org/c.png');
worded.in.title = 'A cat';
load(icon, hidden, worded);
assert.equal(wayAt(icon), null, 'no room');
assert.equal(wayAt(hidden), null);
hidden.side = 90;
settle(hidden);
assert.equal(wayAt(hidden), 'site');
assert.equal(worded.in.title, 'A cat');

// Not in the chat, and in no frame that is known.
const header = add('.image-loaded-container', 'https://pics.example.org/d.png');
header.in.away = true;
const loose = add('.something-else', 'https://pics.example.org/e.png');
const draft = add('.image-loaded-container', 'https://pics.example.org/f.png');
draft.in.written = true;
load(header, loose, draft);
assert.equal(wayAt(header), null);
assert.equal(wayAt(draft), null, 'a draft is drawn like a message');
assert.equal(wayAt(loose), null);

// The picker shows an empty picture until it has the GIF, in the same element.
const gif = add('.giphy-gif', 'data:image/gif;base64,R0lGODlhAQABAAAAACw=');
load(gif);
assert.equal(wayAt(gif), null);
gif.currentSrc = `${HERE}/plugins/ceo.villa.matty/api/v1/gifs/picture?url=x`;
load(gif);
assert.equal(wayAt(gif), 'server');

// The browser's note comes later: the server sent it on. Then it is asked for again, and is not.
const note = (name, status, initiatorType = 'img') => ({name, initiatorType, redirectStart: 0, responseStatus: status, encodedBodySize: status});
tellRequests(note(`${HERE}/a.js`, 0, 'script'), note('https://pics.example.org/a.png', 0), note(gif.currentSrc, 0));
assert.equal(wayAt(gif), 'site');
assert.equal(wayAt(early), 'server');
tellRequests(note(gif.currentSrc, 200));
assert.equal(wayAt(gif), 'server');
assert.equal(gif.in.title, '');

// A video's still, which the page makes from this server's file; and a video from its own site.
const still = add('.MediaGallery__tile', 'data:image/jpeg;base64,x');
const video = add('.video-playing', '', 300, HTMLIFrameElement);
video.src = 'https://www.youtube.com/embed/x';
load(still, video);
assert.equal(wayAt(still), 'server');
assert.equal(wayAt(video), 'site');

// A clip that is gone by now: its picture makes way for the placeholder.
const clip = add('.vntv-postclip-pic', `${HERE}/plugins/ceo.villa.matty/api/v1/clips/x/thumb`);
load(clip);
const card = clip.in;
assert.equal(card.getAttribute('data-vntv-way'), 'server');
Object.assign(clip, {in: null});
card.picture = null;
settle(clip);
assert.equal(card.getAttribute('data-vntv-way'), null);

// The plugin goes.
uninstall();
assert.equal(stopped, 2);
assert.deepEqual(heard, {});
for (const picture of pictures.filter((one) => one.in)) {
    assert.equal(wayAt(picture), null, 'nothing is left behind');
    assert.equal(picture.in.title, picture === worded ? 'A cat' : '');
}

console.log('check-ways: a shield on what came from this server, a warning on what came from its site');
