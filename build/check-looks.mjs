// Profile looks in the panel (contract/README.md, "Profile looks"): which of the colours the
// server gave is drawn where (lookLogic.ts, run as written, against the contract's own
// fixture), the looks read only while the snapshot says they are on and again when its word
// moves (looks.ts, run with the server played from here), the server's words and figures said
// the same here, and the places the panel draws them: the editor in the link key's sheet and in
// the let-in footer's sheet for somebody let in by Let everybody in, the cropper's row frame and
// its live preview, and people's name colours on the cards, the boards and the popover.
//
//   node build/check-looks.mjs

import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';

import * as ts from './typescript.mjs';

const read = (path) => readFileSync(new URL(`../${path}`, import.meta.url), 'utf8');
const transpiled = (file) => ts.transpileModule(read(`webapp/src/${file}`), {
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
        console.error(`FAILED: ${name}`);
        throw error;
    }
}

const LOGIC_SOURCE = read('webapp/src/lookLogic.ts');
const logic = await import(dataURL(transpiled('lookLogic.ts')));
const bannerLogic = await import(dataURL(transpiled('bannerLogic.ts')));
const SERVER = read('server/looks.go');
const COLOR = read('server/looks_color.go');
const FIXTURE = JSON.parse(read('contract/fixtures/looks.json'));
const SIDEBAR = read('webapp/src/components/Sidebar.tsx');
const SHEET = read('webapp/src/components/LookSheet.tsx');
const CROPPER = read('webapp/src/components/ImageCropper.tsx');
const CLIENT = read('webapp/src/client.ts');
const LAB = read('webapp/lab/mocks/client.ts');
const MATTERMOST = read('webapp/src/mattermost.ts');

await check('the rules are a module that imports nothing, so they run here as written', () => {
    assert.deepEqual(LOGIC_SOURCE.match(/^import .*$/gm) || [], []);
});

await check('the server’s words for a picture it will not take, and its figures, are said the same here', () => {
    const serverText = (name) => {
        const found = SERVER.match(new RegExp(`\\b${name}\\s+= "([^"]+)"`));
        assert.ok(found, name);

        return found[1];
    };
    assert.equal(logic.LOOK_PICTURE_NOT_A_PICTURE, serverText('lookPictureBadImageText'));
    assert.equal(logic.LOOK_PICTURE_TOO_LARGE, serverText('lookPictureTooLargeText'));
    assert.match(SERVER, /maxLookStillBytes\s+= 256 << 10/);
    assert.equal(logic.LOOK_PICTURE_MAX_BYTES, 256 << 10);
    assert.match(SERVER, /maxLookGIFBytes\s+= 1 << 20/);
    assert.equal(logic.LOOK_PICTURE_GIF_MAX_BYTES, 1 << 20);
    assert.match(COLOR, /lookScrim = 0\.7\b/);
    assert.equal(logic.LOOK_SCRIM, 0.7);
    assert.equal(logic.LOOK_BLUR_PX, 1, 'a standard deviation of 1 px');
    assert.match(COLOR, /lookDarkBelow = 0\.18\b/);
});

await check('a surface is dark under a relative luminance of 0.18, from "#rrggbb" or a theme’s "r, g, b"', () => {
    assert.equal(logic.isDarkSurface('#000000'), true);
    assert.equal(logic.isDarkSurface('#ffffff'), false);
    assert.equal(logic.isDarkSurface('#757575'), true, 'luminance 0.178');
    assert.equal(logic.isDarkSurface('#777777'), false, 'luminance 0.184');
    assert.equal(logic.isDarkSurface(' 30, 32, 37'), true, 'Mattermost’s dark theme, as --center-channel-bg-rgb');
    assert.equal(logic.isDarkSurface('255, 255, 255'), false);
    assert.equal(logic.isDarkSurface(''), false, 'unread: light, as the default theme');
    assert.ok(Math.abs(logic.luminanceOf('#808080') - 0.2158605) < 1e-6);
});

await check('on the panel’s own surfaces a name takes its colour for the theme, only for a reader with colorful names on', () => {
    const alice = FIXTURE.people.alicelook00000000000000000;
    assert.equal(logic.nameColorFor(alice, true, true), alice.nameOnDark);
    assert.equal(logic.nameColorFor(alice, true, false), alice.nameOnLight);
    assert.equal(logic.nameColorFor(alice, false, true), '', 'colorful names off: the theme’s colour');
    assert.equal(logic.nameColorFor(null, true, true), '');
    assert.equal(logic.nameColorFor({background: '#1d2b4f', text: '#ffffff'}, true, true), '', 'a background alone has no name colour');
});

await check('a row with a background: every word in the server’s text colour, the name by the background’s surface', () => {
    const bob = FIXTURE.people.boblook0000000000000000000;
    for (const themeDark of [true, false]) {
        assert.deepEqual(logic.rowColors(bob, true, themeDark), {background: bob.background, scrim: '', name: bob.nameOnDark, text: bob.text}, 'the background is dark whatever the theme');
        assert.deepEqual(logic.rowColors(bob, false, themeDark), {background: bob.background, scrim: '', name: bob.text, text: bob.text}, 'colorful names off: the name in text');
    }
    const light = {name: '#2f6fdb', nameOnDark: '#4e90ff', nameOnLight: '#2665d1', background: '#f2c14e', text: '#111114'};
    assert.equal(logic.rowColors(light, true, true).name, light.nameOnLight, 'a light background takes nameOnLight on a dark theme');
});

await check('a row with a picture: under the scrim in the background, or black without one, and the name by the scrim', () => {
    const dave = FIXTURE.people.davelook000000000000000000;
    assert.deepEqual(logic.rowColors(dave, true, false), {background: '', scrim: '#000000', name: dave.nameOnDark, text: dave.text});
    assert.deepEqual(logic.rowColors(dave, false, false), {background: '', scrim: '#000000', name: dave.text, text: dave.text});
    const over = {...dave, background: '#f3f3f3', text: '#111114'};
    assert.deepEqual(logic.rowColors(over, true, true), {background: '', scrim: '#f3f3f3', name: dave.nameOnLight, text: '#111114'});
});

await check('a picture chosen with none saved is previewed under the background’s scrim, every word reading over it, on both themes', () => {
    const composites = (ground) => {
        const surface = [1, 3, 5].map((at) => parseInt(ground.slice(at, at + 2), 16));

        return [0, 255].map((under) => surface.map((value) => (0.7 * value) + (0.3 * under)).join(','));
    };
    const contrast = (color, surface) => {
        const [high, low] = [logic.luminanceOf(color), logic.luminanceOf(surface)].sort((a, b) => b - a);

        return (high + 0.05) / (low + 0.05);
    };
    const alice = FIXTURE.people.alicelook00000000000000000;
    const bob = FIXTURE.people.boblook0000000000000000000;
    const pale = {name: '#2f6fdb', nameOnDark: '#4e90ff', nameOnLight: '#2665d1', background: '#f0f0f0', text: '#111114'};
    const teal = {background: '#01566c', text: '#ffffff'};
    const grey = {background: '#7d7d7d', chosenBackground: '#7a7a7a', text: '#111114'};
    for (const [saved, ground] of [[alice, '#000000'], [bob, bob.background], [pale, pale.background], [teal, '#014657'], [grey, '#b1b1b1'], [null, '#000000']]) {
        const entry = logic.withChosenPicture(saved);
        for (const themeDark of [true, false]) {
            const colors = logic.rowColors(entry, true, themeDark);
            const about = `${saved?.background || 'no background'}, ${themeDark ? 'dark' : 'light'} theme`;
            assert.equal(colors.scrim, ground, `${about}: the scrim is the background as the server will draw it, or black`);
            assert.equal(colors.background, '', about);
            for (const [word, color] of [['name', colors.name], ['text', colors.text]]) {
                for (const surface of composites(ground)) {
                    assert.ok(contrast(color, surface) >= 4.5, `${about}: the ${word} ${color} reads ${contrast(color, surface).toFixed(2)}:1 on ${surface}`);
                }
            }
        }
    }
    assert.equal(logic.rowColors(logic.withChosenPicture(alice), true, false).text, '#ffffff', 'white over a black scrim, whatever the theme');
    assert.equal(logic.rowColors(logic.withChosenPicture(pale), true, true).text, '#111114', 'dark words over a pale scrim, whatever the theme');
    const reads = {name: '#ffd24a', nameOnDark: '#ffd24a', nameOnLight: '#8a6a00'};
    assert.equal(logic.rowColors(logic.withChosenPicture(reads), true, false).name, '#ffd24a', 'a name colour that reads over the black scrim is kept');
    const dave = FIXTURE.people.davelook000000000000000000;
    assert.equal(logic.withChosenPicture(dave), dave, 'a look with a picture is drawn as the server gave it');
    assert.match(SHEET, /const entry = picture \? withChosenPicture\(shown\) : shown;/);
});

await check('a background in the middle is previewed as the shade the server draws it, by the server’s own table, and is never refused', () => {
    const table = [...read('server/looks_test.go').matchAll(/\{"(#[0-9a-f]{6})", "(#[0-9a-f]{6})", (lookTextLight|lookTextDark), (true|false)\},/g)];
    assert.ok(table.length >= 16, 'TestABackgroundInTheMiddleIsMovedUntilTextReads');
    for (const [, chosen, drawn, text, picture] of table) {
        assert.deepEqual(logic.readableRow(chosen, picture === 'true'), {ground: drawn, text: text === 'lookTextLight' ? '#ffffff' : '#111114'}, `${chosen}, picture ${picture}`);
    }
    const moved = JSON.parse(read('contract/fixtures/look-moved.json'));
    assert.deepEqual(logic.readableRow(moved.chosenBackground, true), {ground: moved.background, text: moved.text}, 'the contract’s own');
    assert.equal(logic.rowColors(moved, true, false).scrim, moved.background, 'the scrim is drawn in the shade it was moved to');
    assert.equal(logic.chosenBackground(moved), moved.chosenBackground, 'and the picker stands at the colour chosen');
    assert.equal(logic.chosenBackground({background: '#1d2b4f'}), '#1d2b4f');
    assert.equal(logic.chosenBackground(null), '');
    assert.match(SHEET, /draft\.value : chosenBackground\(mine\)\}/);
    assert.match(SHEET, /const under = Boolean\(mine\?\.picture\);\n    const dragged = draft\?\.field === 'background' \? readableRow\(draft\.value, under\) : null;/, 'one being dragged too');
    assert.match(SHEET, /readsOnRow\(color, dragged\.ground, under\)/, 'and the name keeps its colour only where it reads on it');
});

await check('a look of colours alone draws no row of its own, only the name, by the theme', () => {
    const alice = FIXTURE.people.alicelook00000000000000000;
    assert.equal(logic.hasRow(alice), false);
    assert.deepEqual(logic.rowColors(alice, true, true), {background: '', scrim: '', name: alice.nameOnDark, text: ''});
    assert.deepEqual(logic.rowColors(alice, true, false), {background: '', scrim: '', name: alice.nameOnLight, text: ''});
    assert.deepEqual(logic.rowColors(alice, false, false), {background: '', scrim: '', name: '', text: ''});
});

await check('a still behind a name is sent six by one, at most 600 by 100, never under 16 high', () => {
    assert.deepEqual(logic.rowOut(1200, 200), {w: 600, h: 100});
    assert.deepEqual(logic.rowOut(600, 100), {w: 600, h: 100});
    assert.deepEqual(logic.rowOut(300, 50), {w: 300, h: 50});
    assert.deepEqual(logic.rowOut(60, 10), {w: 96, h: 16});
    for (let w = 40; w <= 2000; w += 37) {
        const out = logic.rowOut(w, w / 6);
        assert.ok(out.w <= 600 && out.h <= 100 && out.h >= 16 && out.w >= 80, `${w}: ${JSON.stringify(out)}`);
        assert.ok(out.w / out.h >= 5 && out.w / out.h <= 7.5, `${w}: the server’s shape`);
    }
});

await check('a picture is said to be wrong before it is sent, in the server’s words', () => {
    assert.equal(logic.chosenPictureProblem({type: 'image/jpeg', size: 5 << 20}), '', 'a still is cut here, whatever its size');
    assert.equal(logic.chosenPictureProblem({type: 'image/png', size: 10}), '');
    assert.equal(logic.chosenPictureProblem({type: 'image/gif', size: 1 << 20}), '');
    assert.equal(logic.chosenPictureProblem({type: 'image/gif', size: (1 << 20) + 1}), logic.LOOK_PICTURE_TOO_LARGE);
    assert.equal(logic.chosenPictureProblem({type: 'image/webp', size: 5 << 20}), '');
    assert.equal(logic.chosenPictureProblem({type: 'image/avif', size: 5 << 20}), '', 'cut here and sent as something the server takes');
    assert.equal(logic.chosenPictureProblem({type: 'image/svg+xml', size: 10}), logic.LOOK_PICTURE_NOT_A_PICTURE);
    assert.equal(logic.LOOK_PICTURE_ACCEPT, 'image/webp,image/jpeg,image/png,image/avif,image/gif');
});

await check('a colour is sent as "#rrggbb" in small letters, and None as null', () => {
    assert.deepEqual(logic.lookChange('name', '#2F6FDB'), {name: '#2f6fdb'});
    assert.deepEqual(logic.lookChange('background', ''), {background: null});
    assert.deepEqual(logic.lookChange('accent', 'red'), {accent: null});
    assert.equal(logic.inputColor(undefined), '#808080');
    assert.equal(logic.inputColor('#AABBCC'), '#aabbcc');
});

// ---- The store, with the server and the snapshot played from here ----

const world = {asked: [], answers: [], snapshot: {streams: []}, listeners: new Set()};
globalThis.villanetLooksWorld = world;
globalThis.window = globalThis.window || {setTimeout, clearTimeout};
const looks = await import(dataURL(wired('looks.ts', {
    './client': `
        const world = globalThis.villanetLooksWorld;
        export const fetchLooksIfChanged = (tag) => {
            world.asked.push(tag === '' ? '(no tag)' : tag);
            const answer = world.answers.shift();
            return answer instanceof Error ? Promise.reject(answer) : Promise.resolve(answer ?? null);
        };
    `,
    './store': `
        const world = globalThis.villanetLooksWorld;
        export const getSnapshot = () => world.snapshot;
        export const subscribe = (listener) => { world.listeners.add(listener); return () => world.listeners.delete(listener); };
    `,
})));
const say = (version) => {
    world.snapshot = version === '' ? {streams: []} : {streams: [], looks: {version}};
    Array.from(world.listeners).forEach((listener) => listener());
};
const pause = (ms = 0) => new Promise((resolve) => setTimeout(resolve, ms));

await check('while the snapshot says nothing of looks, nothing is read and nobody has one', async () => {
    const uninstall = looks.installLooks();
    say('');
    await pause(10);
    assert.deepEqual(world.asked, []);
    assert.deepEqual(looks.getLooks(), {version: '', people: {}});
    uninstall();
});

await check('the looks are read once the snapshot says they are on, again when its word moves, with the tag in hand', async () => {
    world.asked.length = 0;
    const uninstall = looks.installLooks();
    world.answers.push({value: FIXTURE, tag: '"t1"'});
    say(FIXTURE.version);
    await pause(10);
    assert.deepEqual(world.asked, ['(no tag)'], 'the first read at once');
    assert.equal(looks.getLooks().people.alicelook00000000000000000.nameOnDark, '#4e90ff');

    say(FIXTURE.version);
    await pause(10);
    assert.deepEqual(world.asked, ['(no tag)'], 'the same word reads nothing');

    world.answers.push(null);
    say('v2');
    await pause(3100);
    assert.deepEqual(world.asked, ['(no tag)', '"t1"'], 'a moved word: one read, saying which copy is in hand');
    assert.equal(looks.getLooks().version, FIXTURE.version, '"that one still" takes nothing away');

    say('');
    assert.deepEqual(looks.getLooks(), {version: '', people: {}}, 'looks switched off: nobody has one');
    uninstall();
});

await check('the reader’s own look, as the server answered a change, is held at once', async () => {
    const uninstall = looks.installLooks();
    looks.holdOwnLook('u-erin', {name: '#2f6fdb', nameOnDark: '#4e90ff', nameOnLight: '#2665d1'});
    assert.equal(looks.getLooks().people['u-erin'].nameOnLight, '#2665d1');
    looks.holdOwnLook('u-erin', null);
    assert.equal(looks.getLooks().people['u-erin'], undefined);
    uninstall();
});

// ---- Where the panel draws and sets them ----

await check('the editor is in the link key’s sheet under the banner, while looks are on, for whoever may set a banner', () => {
    const fragment = SIDEBAR.slice(SIDEBAR.indexOf("{accountFlow === '' ? ("), SIDEBAR.indexOf('<Reveal\n                            show={soundsOpen}'));
    assert.match(fragment, /<ProfileBannerSection userId=\{me\.userId\}\/>\n\s+\) : null\}\n\n(?:.*\n)*?\s+\{snapshot\.looks && mayHaveBanner\(profileOf\(me\.userId\)\) \? \(\n\s+<ProfileLookSection\n\s+userId=\{me\.userId\}\n\s+pictures=\{picturesOn\(snapshot\.looks\)\}\n\s+\/>/);
});

await check('and in the let-in footer’s sheet, with the banner’s, for somebody let in by Let everybody in', () => {
    const footer = SIDEBAR.slice(SIDEBAR.indexOf("className='vntv-bar vntv-bar-watchonly'"));
    const sheet = footer.slice(footer.indexOf('id={footerIds.link}'), footer.indexOf('</Reveal>'));
    assert.match(sheet, /\{isMember\(me\) && mayHaveBanner\(profileOf\(me\.userId\)\) \? \(\n\s+<>\n\s+<ProfileBannerSection userId=\{me\.userId\}\/>\n\s+\{snapshot\.looks \? \(\n\s+<ProfileLookSection\n\s+userId=\{me\.userId\}\n\s+pictures=\{picturesOn\(snapshot\.looks\)\}\n\s+\/>\n\s+\) : null\}/);
    assert.match(SIDEBAR, /import \{isMember, [^}]*\} from '\.\.\/memberLogic';/);
});

await check('the picture’s part of the editor shows only while the snapshot says pictures behind names are on', () => {
    assert.equal(logic.picturesOn({version: 'v', pictures: true}), true);
    assert.equal(logic.picturesOn({version: 'v'}), false, 'absent: off');
    assert.equal(logic.picturesOn(undefined), false, 'no looks: off');
    assert.equal(logic.picturesOn({version: 'v', pictures: 'yes'}), false, 'only true is on');
    const full = JSON.parse(read('contract/fixtures/snapshot.json'));
    assert.equal(logic.picturesOn(full.looks), true, 'the contract’s snapshot with both settings on');
    assert.equal(JSON.parse(read('contract/fixtures/snapshot-quiet.json')).looks, undefined, 'and with every feature off');

    const section = SHEET.slice(SHEET.indexOf('    return (\n        <section'));
    const start = section.indexOf('            {pictures ? (\n                <>\n');
    const end = section.indexOf('                </>\n            ) : null}', start);
    assert.ok(start > 0 && end > start, 'one block for the picture');
    const inside = section.slice(start, end);
    const outside = section.slice(0, start) + section.slice(end);
    for (const part of ['LOOK_PICTURE_HEADING', '<ImageCropper', 'LOOK_PICTURE_CHOOSE', 'LOOK_PICTURE_ADJUST', 'LOOK_PICTURE_REMOVE', "type='file'", 'LOOK_PICTURE_HINT']) {
        assert.ok(inside.includes(part), `${part} is in the block`);
        assert.ok(!outside.includes(part), `${part} is nowhere else`);
    }
    assert.match(SHEET, /\{picked && pictures \? null : rows\(saved\)\}/, 'the preview stays while a choice is hidden');
});

await check('the cropper has the row’s frame, six by one, sent as a WebP or a JPEG and never as a PNG, and draws the preview while the part is chosen', () => {
    assert.match(CROPPER, /row: \{stageW: 288, stageH: 48, outW: 600, outH: 100\},/);
    assert.match(CROPPER, /if \(shape === 'row'\) \{\n\s+Object\.assign\(out, rowOut\(stageW \/ scale, stageH \/ scale\)\);/);
    assert.match(CROPPER, /const laid = shape === 'banner' \|\| shape === 'row';/);
    assert.match(CROPPER, /seeThrough: !laid && file\.type !== 'image\/jpeg',/);
    assert.match(SHEET, /const takes = useSnapshot\(\)\.pictures\?\.types;/, 'a WebP only for a server that says it takes one');
    assert.match(SHEET, /takes=\{takes\}\n\s+shape='row'/);
    assert.match(CROPPER, /\{preview && size && url !== '' \? preview\(url, regionOf\(/);
    assert.match(SHEET, /shape='row'/);
    assert.match(SHEET, /preview=\{\(url, crop\) => rows\(\{url, crop\}\)\}/);
});

await check('a GIF behind a name is zoomed only as far as the server takes its part, so the slider’s end and Adjust send a part it takes', () => {
    const found = CROPPER.match(/row: \{stageW: (\d+), stageH: (\d+),/);
    const frame = {stageW: Number(found[1]), stageH: Number(found[2])};
    const maxZoom = Number(CROPPER.match(/const MAX_ZOOM = ([\d.]+);/)[1]);
    const sent = (region) => region.map((n) => Number(bannerLogic.cropNumber(n)));
    // 640 by 16 is wide enough that the part across, not down, sets the ceiling.
    for (const [imageW, imageH] of [[480, 480], [360, 640], [640, 360], [640, 106], [200, 640], [640, 16]]) {
        const image = {imageW, imageH};
        const top = bannerLogic.gifMaxZoom({...frame, ...image, maxZoom});
        assert.ok(top >= 1 && top <= maxZoom, `${imageW}x${imageH}: zoom ${top}`);
        const cover = Math.max(frame.stageW / imageW, frame.stageH / imageH);
        const scale = cover * top;
        const x = (frame.stageW - (imageW * scale)) / 2;
        const y = (frame.stageH - (imageH * scale)) / 2;
        const part = sent(bannerLogic.regionOf({...frame, ...image, scale, x, y}));
        assert.ok(part[2] >= 0.05 && part[3] >= 0.05, `${imageW}x${imageH} at the slider’s end: ${part}`);
        assert.notEqual(bannerLogic.usableCrop(part), null, `${imageW}x${imageH} at the slider’s end: ${part}`);

        const start = bannerLogic.cropperStart({...frame, ...image, crop: [0.4, 0.4, 0.05, 0.05 / 6], maxZoom: top});
        const adjusted = sent(bannerLogic.regionOf({...frame, ...image, scale: cover * start.zoom, x: start.x, y: start.y}));
        assert.notEqual(bannerLogic.usableCrop(adjusted), null, `${imageW}x${imageH} on Adjust: ${adjusted}`);
    }
    assert.equal(bannerLogic.gifMaxZoom({...frame, imageW: 100, imageH: 640, maxZoom}), 1, 'a GIF with no part the server takes still zooms from 1 to 1');
    assert.match(CROPPER, /const target = Math\.min\(maxZoomFor\(dims\), Math\.max\(1, next\)\);/);
    assert.match(CROPPER, /max=\{size \? maxZoomFor\(size\) : MAX_ZOOM\}/);
    assert.match(CROPPER, /crop: initial, maxZoom: maxZoomFor\(\{w, h\}\)\}\);/);
    assert.match(CROPPER, /\(gif \? gifMaxZoom\(\{stageW, stageH, imageW: dims\.w, imageH: dims\.h, maxZoom: MAX_ZOOM\}\) : MAX_ZOOM\)/);
    assert.match(SHEET, /onRegion=\{picked\.kind === 'gif' \?/, 'only a GIF is cropped as a part');
});

await check('a GIF too tall to have a part the server takes behind a name is said so at once, in the server’s words, and is not sent', () => {
    const found = CROPPER.match(/row: \{stageW: (\d+), stageH: (\d+),/);
    const frame = {stageW: Number(found[1]), stageH: Number(found[2])};
    const sentence = SERVER.match(/\blookPictureTooTallText\s+= "([^"]+)"/);
    assert.ok(sentence, 'server/looks.go names lookPictureTooTallText');
    assert.equal(logic.LOOK_PICTURE_TOO_TALL, sentence[1]);

    assert.equal(bannerLogic.gifTooTall({...frame, imageW: 100, imageH: 640}), true, '100 by 640');
    assert.equal(bannerLogic.gifTooTall({...frame, imageW: 191, imageH: 640}), true, '191 by 640: its whole width is 0.0497 of it down');
    assert.equal(bannerLogic.gifTooTall({...frame, imageW: 192, imageH: 640}), false, '192 by 640: 0.05 down');
    assert.equal(bannerLogic.gifTooTall({...frame, imageW: 640, imageH: 16}), false, '640 by 16');

    // Over every size the server keeps: too tall exactly when the part at
    // zoom 1, as it is sent, is no crop, and always when the server has no
    // part of it at all (five by one over a twentieth of it down).
    const [low, lowOf] = SERVER.match(/low:\s+\[2\]int64\{(\d+), (\d+)\}/).slice(1).map(Number);
    for (let imageW = 16; imageW <= 640; imageW++) {
        for (let imageH = 16; imageH <= 640; imageH += 8) {
            const image = {imageW, imageH};
            const tall = bannerLogic.gifTooTall({...frame, ...image});
            const cover = Math.max(frame.stageW / imageW, frame.stageH / imageH);
            const x = (frame.stageW - (imageW * cover)) / 2;
            const y = (frame.stageH - (imageH * cover)) / 2;
            const part = bannerLogic.regionOf({...frame, ...image, scale: cover, x, y}).map((n) => Number(bannerLogic.cropNumber(n)));
            assert.equal(tall, bannerLogic.usableCrop(part) === null, `${imageW}x${imageH}: ${part}`);
            if (10000 * imageW * lowOf < low * 500 * imageH) {
                assert.ok(tall, `${imageW}x${imageH} has no part the server keeps`);
            }
        }
    }

    assert.match(CROPPER, /const tooTall = gif && size !== null && gifTooTall\(\{stageW, stageH, imageW: size\.w, imageH: size\.h\}\);/);
    assert.match(CROPPER, /\{tooTall && <p className='vntv-admin-line vntv-notice-error'>\{shape === 'row' \? LOOK_PICTURE_TOO_TALL : BANNER_GIF_TOO_TALL\}<\/p>\}/);
    assert.match(CROPPER, /off=\{!size \|\| tooTall\}/, 'Use this stays off');
});

await check('the picture’s hint says a GIF stays animated, not that it keeps playing: Matty plays it only while the row shows', () => {
    assert.match(logic.LOOK_PICTURE_HINT, /only a GIF stays animated\.$/, 'a WebP or an AVIF that moves is cut here, and stops');
    assert.doesNotMatch(logic.LOOK_PICTURE_HINT, /keeps playing/);
});

await check('the preview is a row on a dark and on a light theme, the picture softened by 1 px under the scrim at 0.7', () => {
    assert.match(SHEET, /const colors = rowColors\(entry, true, dark\);/);
    assert.match(SHEET, /filter: `blur\(\$\{LOOK_BLUR_PX\}px\)`/);
    assert.match(SHEET, /style=\{\{background: colors\.scrim \|\| '#000000', opacity: LOOK_SCRIM\}\}/);
    assert.match(SHEET, /<LookRow\n\s+entry=\{entry\}\n\s+dark=\{true\}/);
    assert.match(SHEET, /<LookRow\n\s+entry=\{entry\}\n\s+dark=\{false\}/);
});

await check('a colour is saved as the picker is let go, not at each step of a drag, and every refusal is the server’s', () => {
    assert.match(SHEET, /element\.addEventListener\('change', changed\);/);
    assert.match(SHEET, /onChange=\{\(event\) => onDraft\(event\.target\.value\)\}/);
    assert.match(SHEET, /saveLook\(lookChange\(field, value\)\)\.then\(/);
    assert.match(SHEET, /setProblem\(errorText\(reason\)\);/);
    for (const call of ['saveLook(', 'removeLook()', 'uploadLookPicture(', 'setLookPictureCrop(', 'removeLookPicture()', 'fetchLookPicture(']) {
        assert.ok(SHEET.includes(call), call);
    }
});

await check('the requests go to the contract’s routes, and the lab has each of them', () => {
    for (const route of ["'/api/v1/looks'", "'/api/v1/me/look', {method: 'PUT'", "'/api/v1/me/look', {method: 'DELETE'}", '/api/v1/me/look/picture${query}', "'/api/v1/me/look/picture/crop'", "'/api/v1/me/look/picture', {method: 'DELETE'}", '/api/v1/look/picture?user=']) {
        assert.ok(CLIENT.includes(route), route);
    }
    for (const name of ['fetchLooksIfChanged', 'saveLook', 'removeLook', 'lookPictureURL', 'uploadLookPicture', 'setLookPictureCrop', 'removeLookPicture', 'fetchLookPicture']) {
        assert.match(CLIENT, new RegExp(`\\nexport (?:const|async function) ${name}\\b`), name);
        assert.match(LAB, new RegExp(`\\nexport const ${name} = `), name);
    }
});

await check('names on the cards, the boards and the popover are drawn in their colour, for a reader with colorful names on', () => {
    assert.match(MATTERMOST, /return preference\('display_settings', 'colorize_usernames'\)\?\.value !== 'false';/);
    const hook = read('webapp/src/useLooks.ts');
    assert.match(hook, /nameColorFor\(list\.people\[userId\], colorfulNames\(\), surfaceDark \?\? themeIsDark\(\)\)/);
    const card = read('webapp/src/components/LiveCard.tsx');
    assert.match(card, /const nameColor = useNameColor\(stream\.userId, true\);/);
    assert.match(card, /className='vntv-live-name'\n\s+title=\{stream\.title\}\n\s+style=\{nameColor \? \{color: nameColor\} : undefined\}/);
    const boards = read('webapp/src/components/LeaderboardModal.tsx');
    assert.equal((boards.match(/<LookName\b/g) || []).length, 6, 'every name on the boards, the Chat board\'s included');
    assert.match(boards, /<LookName\n\s+userId=\{leader\.userId\}\n\s+title=\{leader\.username \? `@\$\{leader\.username\}` : leader\.title\}\n\s+>\{leader\.title\}<\/LookName>\n\s+<span\n\s+className='vntv-level-chip'/, 'the Chat board\'s names, beside their level');
    assert.equal((boards.match(/className='vntv-lb-name'\n/g) || []).length, 0, 'no name on a board drawn without its colour');
    const popover = read('webapp/src/components/PopoverLive.tsx');
    assert.match(popover, /<FanName\n\s+userId=\{fan\.fanId\}/);
    assert.match(popover, /const color = useNameColor\(userId, dark\);/);
    assert.match(read('webapp/src/index.tsx'), /this\.uninstallLooks = installLooks\(\);/);
});

await check('each helper for the looks sits under its own comment, above the comment of the code it joins', () => {
    assert.match(read('webapp/src/components/LeaderboardModal.tsx'), /the binoculars on the all-time board's first place\.\nconst Board: /, 'Board keeps its comment');
    assert.match(read('webapp/src/components/PopoverLive.tsx'), /\n\};\n\n\/\/ Rendered inside the profile popover, under the standard user attributes\./, 'PopoverLive keeps its comment');
    assert.match(SIDEBAR, /\n\}\n\n\/\/ The keys of a sheet with a bearer token bar in it/, 'linkSheetKeys keeps its comment');
    assert.match(SIDEBAR, /goes into the bar\.\nfunction linkSheetKeys\(/);
});

console.log(`check-looks: ${checks} checks passed`);
