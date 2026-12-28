// The pictures the panel makes and sends, checked without a browser: which
// type is tried and in what order (webapp/src/pictureMake.ts, run as written
// with the canvas played from here), a WebP only for a server whose snapshot
// says it takes one, a browser that answers a request for a WebP with a PNG
// (Safari) asked once and never again; the files sent as they are picked,
// which become a WebP only where nothing is lost and it is clearly smaller;
// the uploads' headers, which name what the bytes are; and the words of the
// System Console's card on the AVIF test (webapp/src/pictureAdmin.ts).
//
//   node build/check-pictures.mjs

import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';

import * as ts from './typescript.mjs';

const read = (path) => readFileSync(new URL(`../${path}`, import.meta.url), 'utf8');
const transpiled = (file) => ts.transpileModule(read(`webapp/src/${file}`), {
    compilerOptions: {module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2020},
    fileName: file,
}).outputText;
const dataURL = (source) => `data:text/javascript;base64,${Buffer.from(source).toString('base64')}`;

let checks = 0;
async function check(name, run) {
    try {
        await run();
        checks++;
    } catch (error) {
        console.error(`check-pictures: ${name}`);
        throw error;
    }
}

const MAKE = read('webapp/src/pictureMake.ts');

// The module as a page that has just loaded has it: what a browser could not
// make is remembered for the page's life, so every browser gets its own.
let pages = 0;
const page = () => import(dataURL(`${transpiled('pictureMake.ts')}\n// page ${++pages}`));

// A picture's bytes, as a browser would have made it: its type, and how big.
const blobOf = (type, size, lossless = false) => {
    const bytes = new Uint8Array(size);
    if (type === 'image/webp') {
        bytes.set(Buffer.from(lossless ? 'RIFF....WEBPVP8L' : 'RIFF....WEBPVP8 '));
    }

    return new Blob([bytes], {type});
};

// A canvas in a browser that makes these types, each at this size, and a PNG
// for any other, as every browser does; a WebP asked for at quality 1 is a
// lossless one where the browser makes those. asked is what it was asked for.
const canvasIn = (sizes, asked = [], ground, lossless = true) => ({
    toBlob(done, type, quality) {
        asked.push({type, quality, ground});
        const made = type in sizes ? type : 'image/png';
        done(sizes[made] === null ? null : blobOf(made, sizes[made], lossless && quality === 1));
    },
});
const CHROME = {'image/webp': 700, 'image/png': 5000, 'image/jpeg': 1000};
const SAFARI = {'image/png': 5000, 'image/jpeg': 1000};

await check('pictureMake.ts imports nothing, so it can be run on its own, and never asks a canvas for an AVIF', async () => {
    assert.deepEqual(MAKE.match(/^import .*$/gm) || [], []);
    const {pictureOrder} = await page();
    assert.deepEqual(pictureOrder(['image/webp', 'image/avif']), ['image/webp', 'image/jpeg']);
    assert.deepEqual(pictureOrder(['image/avif'], true), ['image/png', 'image/jpeg']);
});

await check('the order: a WebP first where the server takes one, a PNG where the picture may be see-through, a JPEG last', async () => {
    const {pictureOrder} = await page();
    assert.deepEqual(pictureOrder(['image/webp']), ['image/webp', 'image/jpeg']);
    assert.deepEqual(pictureOrder(['image/webp'], true), ['image/webp', 'image/png', 'image/jpeg']);
    assert.deepEqual(pictureOrder(undefined), ['image/jpeg'], 'a snapshot with no pictures: a plugin from before it took a WebP');
    assert.deepEqual(pictureOrder(undefined, true), ['image/png', 'image/jpeg']);
    assert.deepEqual(pictureOrder([]), ['image/jpeg']);
});

await check('a picture is only what it was asked to be: a PNG in answer to a request for a WebP is none, and is asked for once', async () => {
    const {encodeAs, pictureOrder} = await page();
    const asked = [];
    assert.equal((await encodeAs(canvasIn(CHROME), 'image/webp', 0.78)).type, 'image/webp');

    const safari = canvasIn(SAFARI, asked);
    assert.equal(await encodeAs(safari, 'image/webp', 0.78), null);
    assert.equal(asked.length, 1);
    assert.equal(await encodeAs(safari, 'image/webp', 0.78), null);
    assert.equal(asked.length, 1, 'remembered: no second PNG is made for nothing');
    assert.deepEqual(pictureOrder(['image/webp']), ['image/jpeg'], 'and not drawn for');
    assert.equal((await encodeAs(safari, 'image/jpeg', 0.72)).type, 'image/jpeg');
});

await check('a canvas that gives nothing, or will not be read, says nothing of what the browser can make', async () => {
    const {encodeAs, pictureOrder} = await page();
    assert.equal(await encodeAs(canvasIn({...CHROME, 'image/webp': null}), 'image/webp', 0.78), null);
    assert.equal(await encodeAs({toBlob() {
        throw new Error('The canvas has been tainted by cross-origin data.');
    }}, 'image/webp', 0.78), null);
    assert.deepEqual(pictureOrder(['image/webp']), ['image/webp', 'image/jpeg']);
});

// What a picture is made as in a browser, for a server that takes these.
const made = async (sizes, ask, make = page()) => {
    const asked = [];
    const {makePicture} = await make;
    const blob = await makePicture((ground) => canvasIn(sizes, asked, ground), {webp: 0.78, jpeg: 0.72, ...ask});

    return {type: blob && blob.type, asked};
};

await check('a still: a WebP at its own quality for a server that takes one, and the JPEG it always was for one that does not', async () => {
    const now = await made(CHROME, {takes: ['image/webp']});
    assert.equal(now.type, 'image/webp');
    assert.deepEqual(now.asked, [{type: 'image/webp', quality: 0.78, ground: undefined}], 'and no JPEG beside it');

    const before = await made(CHROME, {takes: undefined});
    assert.equal(before.type, 'image/jpeg');
    assert.deepEqual(before.asked, [{type: 'image/jpeg', quality: 0.72, ground: undefined}]);
});

await check('in Safari a still is a JPEG, with one PNG made for nothing in the page’s whole life', async () => {
    const safari = page();
    const first = await made(SAFARI, {takes: ['image/webp']}, safari);
    assert.equal(first.type, 'image/jpeg');
    assert.deepEqual(first.asked.map((one) => one.type), ['image/webp', 'image/jpeg']);
    const second = await made(SAFARI, {takes: ['image/webp']}, safari);
    assert.equal(second.type, 'image/jpeg');
    assert.deepEqual(second.asked.map((one) => one.type), ['image/jpeg']);
});

await check('a banner and a row are laid on their ground whatever the type, and are never a PNG', async () => {
    const webp = await made(CHROME, {takes: ['image/webp'], ground: '#2e2e2e'});
    assert.deepEqual(webp.asked.map((one) => [one.type, one.ground]), [['image/webp', '#2e2e2e']]);
    const safari = await made(SAFARI, {takes: ['image/webp'], ground: '#2e2e2e'});
    assert.deepEqual(safari.asked.map((one) => [one.type, one.ground]), [['image/webp', '#2e2e2e'], ['image/jpeg', '#2e2e2e']]);
});

await check('a channel’s picture keeps what is see-through, as the smaller of a WebP and a PNG, and is a JPEG on black only over the limit', async () => {
    const ask = {takes: ['image/webp'], seeThrough: true, ground: '#000000', maxBytes: 4000};
    const photo = await made(CHROME, ask);
    assert.equal(photo.type, 'image/webp');
    assert.deepEqual(photo.asked.map((one) => [one.type, one.ground]), [['image/webp', undefined], ['image/png', undefined]]);
    const icon = await made({...CHROME, 'image/png': 300}, ask);
    assert.equal(icon.type, 'image/png', 'a small icon in a few flat colours');

    // As before there was a WebP: a PNG, or a JPEG on black for one too large.
    assert.equal((await made({...SAFARI, 'image/png': 3000}, ask)).type, 'image/png');
    const large = await made(SAFARI, ask);
    assert.equal(large.type, 'image/jpeg');
    assert.deepEqual(large.asked.at(-1), {type: 'image/jpeg', quality: 0.72, ground: '#000000'});

    // Nothing fits: the smallest is given back, for the caller to refuse.
    assert.equal((await made(CHROME, {...ask, maxBytes: 10})).type, 'image/webp');
    assert.equal((await made({'image/png': null, 'image/jpeg': null}, ask)).type, null, 'a browser that made nothing');
});

await check('who asks for what: the stills, the clip pictures and the cropper, each with its two qualities', () => {
    const stills = read('webapp/src/stills.ts');
    assert.match(stills, /STILL_WEBP_QUALITY = 0\.78;/);
    assert.match(stills, /STILL_JPEG_QUALITY = 0\.72;/);
    assert.match(stills, /makePicture\(\(\) => canvas, \{takes: getSnapshot\(\)\.pictures\?\.types, webp: STILL_WEBP_QUALITY, jpeg: STILL_JPEG_QUALITY\}\)/);
    const clip = read('webapp/src/clipPicture.ts');
    assert.match(clip, /WEBP_QUALITY = 0\.82;/);
    assert.match(clip, /JPEG_QUALITY = 0\.8;/);
    assert.match(clip, /makePicture\(\(\) => canvas, \{takes: getSnapshot\(\)\.pictures\?\.types, webp: WEBP_QUALITY, jpeg: JPEG_QUALITY\}\)/);
    const cropper = read('webapp/src/components/ImageCropper.tsx');
    assert.match(cropper, /WEBP_QUALITY = 0\.9;\nconst JPEG_QUALITY = 0\.9;/);
    assert.match(cropper, /new File\(\[blob\], `\$\{base\}\.\$\{ENDINGS\[blob\.type\]\}`, \{type: blob\.type\}\)/, 'named and labelled for what it is');

    const channels = read('webapp/src/components/AdminChannelPictures.tsx');
    assert.match(channels, /const TAKES = \['image\/webp'\];/, 'this route took a WebP long before the snapshot said so');
    assert.match(channels, /takes=\{TAKES\}/);
    assert.match(channels, /accept='image\/png,image\/jpeg,image\/gif,image\/webp,image\/avif,image\/svg\+xml'/);
    const bot = read('webapp/src/components/AdminBotAvatar.tsx');
    assert.doesNotMatch(bot, /takes=/, 'the bot’s picture goes to Mattermost: a PNG or a JPEG');
    assert.match(bot, /accept='image\/png,image\/jpeg,image\/gif,image\/webp,image\/avif'/);

    // No other canvas makes a picture to send.
    for (const file of ['stills.ts', 'clipPicture.ts', 'components/ImageCropper.tsx']) {
        assert.doesNotMatch(read(`webapp/src/${file}`), /\.toBlob\(/, file);
    }
});

await check('an upload says what its bytes are', async () => {
    const {id} = JSON.parse(read('plugin.json'));
    const standIns = {
        './bannerLogic': transpiled('bannerLogic.ts'),
        './manifest': `export const PLUGIN_BASE = '/plugins/${id}';`,
        './updateAdmin': 'export const bundleProblem = () => "";',
    };
    const client = await import(dataURL(transpiled('client.ts').replace(/from '([^']*)'/g, (_, path) => {
        assert.ok(path in standIns, `client.ts imports ${path}, and there is no stand-in for it`);

        return `from '${dataURL(standIns[path])}'`;
    })));

    const sent = [];
    globalThis.document = {cookie: ''};
    globalThis.fetch = async (url, options) => {
        sent.push({url, type: options.headers['Content-Type'], body: options.body});

        return new Response('{"ok":true}', {status: 200});
    };
    try {
        for (const type of ['image/webp', 'image/jpeg']) {
            const picture = blobOf(type, 32);
            await client.uploadStill('alice', 'lease-1', picture);
            await client.uploadDraftThumb('0123456789abcdef', picture);
            await client.uploadClipPicture('0123456789abcdef', picture);
            await client.uploadLookPicture(picture);
            const last = sent.splice(0);
            assert.equal(last.length, 4);
            assert.deepEqual(last.map((one) => one.type), Array(4).fill(type));
            assert.ok(last.every((one) => one.body === picture), 'the bytes themselves');
        }
        await client.fetchAdminPictures();
        assert.equal(sent[0].url, `/plugins/${id}/api/v1/admin/pictures`);
    } finally {
        delete globalThis.document;
        delete globalThis.fetch;
    }
});

// ---- Files sent as they are picked ----

const u16 = (n) => [n >> 8, n & 255];
const u32 = (n) => [...u16(Math.floor(n / 65536)), ...u16(n % 65536)];
const text = (words) => [...Buffer.from(words, 'latin1')];
const chunk = (name, body) => [...u32(body.length), ...text(name), ...body, 0, 0, 0, 0];
const png = ({width = 40, height = 30, depth = 8, extra = []} = {}) => new Uint8Array([
    0x89, ...text('PNG\r\n\x1a\n'),
    ...chunk('IHDR', [...u32(width), ...u32(height), depth, 6, 0, 0, 0]),
    ...extra,
    ...chunk('IDAT', [0]),
    ...chunk('IEND', []),
]);
const segment = (marker, body) => [0xff, marker, ...u16(body.length + 2), ...body];
const jpeg = ({width = 40, height = 30, components = 3, extra = []} = {}) => new Uint8Array([
    0xff, 0xd8,
    ...segment(0xe0, text('JFIF\0\x01\x01\0\0\x01\0\x01\0\0')),
    ...extra,
    ...segment(0xc0, [8, ...u16(height), ...u16(width), components, ...Array(components * 3).fill(0)]),
    ...segment(0xda, [1, 0, 0, 0, 0, 0]),
    1, 2, 3, 0xff, 0xd9,
]);

// A colour profile with this name, in one byte to a letter or in two.
const icc = (name, wide) => {
    const letters = wide ? text(name).flatMap((letter) => [0, letter]) : text(name);
    const desc = [...text(wide ? 'mluc' : 'desc'), 0, 0, 0, 0, ...letters, 0];

    // Its table: the red's place, then the name's.
    return [...Array(128).fill(0), ...u32(2), ...text('rXYZ'), ...u32(156 + desc.length), ...u32(8), ...text('desc'), ...u32(156), ...u32(desc.length), ...desc, ...text('XYZ P3 \0')];
};
const profile = (name, wide = false) => segment(0xe2, [...text('ICC_PROFILE\0'), 1, 1, ...icc(name, wide)]);
const avif = (brands) => new Uint8Array([...u32(8 + brands.length), ...text('ftyp'), ...text(brands), 0, 0, 0, 0]);
const AVIF = avif('avif\0\0\0\0avifmif1miaf');

await check('a file is told by its bytes: what of it a canvas would keep, and nothing for a type that goes as picked', async () => {
    const {headOf} = await page();
    assert.deepEqual(headOf(png({width: 70000, height: 300})), {type: 'image/png', width: 70000, height: 300, plain: true});
    assert.deepEqual(headOf(jpeg({width: 4000, height: 3000})), {type: 'image/jpeg', width: 4000, height: 3000, plain: true});

    const plain = (bytes) => headOf(bytes).plain;
    assert.equal(plain(png({depth: 1})), true, 'a few flat colours');
    assert.equal(plain(png({depth: 16})), false, 'more than 8 bits a colour');
    assert.equal(plain(png({extra: chunk('acTL', [0, 0, 0, 3, 0, 0, 0, 0])})), false, 'a PNG that moves');
    assert.equal(plain(png({extra: chunk('iCCP', text('Display P3\0\0zipped'))})), false, 'colours beyond sRGB');
    assert.equal(plain(png({extra: chunk('iCCP', text('ICC Profile\0\0zipped'))})), false, 'or a profile that does not say');
    assert.equal(plain(png({extra: chunk('iCCP', text('sRGB IEC61966-2.1\0\0zipped'))})), true);
    assert.equal(plain(png({extra: chunk('cICP', [9, 16, 0, 1])})), false, 'an HDR screenshot');
    assert.equal(plain(png({extra: chunk('cICP', [1, 13, 0, 1])})), true, 'sRGB, said another way');

    assert.equal(plain(jpeg({extra: profile('sRGB IEC61966-2.1')})), true);
    assert.equal(plain(jpeg({extra: profile('sRGB', true)})), true, 'a newer profile, two bytes to a letter');
    assert.equal(plain(jpeg({extra: profile('Display P3', true)})), false, 'an iPhone’s photo');
    assert.equal(plain(jpeg({extra: profile('Display P3 Gamut with sRGB Transfer')})), false);
    assert.equal(plain(jpeg({extra: profile('Adobe RGB (1998)')})), false);
    assert.equal(plain(jpeg({components: 4})), false, 'inks, not colours');
    assert.equal(plain(jpeg({extra: segment(0xe1, text('http://ns.adobe.com/xap/1.0/\0<x hdrgm:Version="1.0"/>'))})), false, 'an HDR photo');

    assert.equal(headOf(AVIF).type, 'image/avif');
    assert.equal(headOf(avif('avis\0\0\0\0avifavis')).type, 'image/avif', 'a moving one, which becomes a still');
    for (const other of [avif('heic\0\0\0\0mif1heic'), text('GIF89a'), text('RIFF....WEBPVP8 '), text('<svg xmlns="http://www.w3.org/2000/svg"/>'), text(''), png().slice(0, 40), jpeg().slice(0, 30)]) {
        assert.equal(headOf(new Uint8Array(other)), null);
    }
});

// A browser to pick a file in: what it makes a canvas into, the size it opens
// the file at (or null for one it cannot open), and whether its canvases give
// back what was drawn. drawn is what was drawn on a canvas as big as the file.
async function pick(bytes, {name = 'art.png', type = 'image/png', size, makes, opens = {width: 40, height: 30}, honest = true, lossless = true, maxBytes = 512 * 1024, make = page()} = {}) {
    const asked = [];
    const drawn = [];
    const grounds = [];
    let openings = 0;
    const file = new File([bytes, new Uint8Array(Math.max(0, size - bytes.length))], name, {type});
    const revoked = [];
    const real = {createObjectURL: URL.createObjectURL, revokeObjectURL: URL.revokeObjectURL};
    URL.createObjectURL = () => 'blob:picked';
    URL.revokeObjectURL = (address) => revoked.push(address);
    globalThis.Image = class {
        set src(address) {
            openings++;
            this.naturalWidth = opens?.width;
            this.naturalHeight = opens?.height;
            queueMicrotask(() => (opens ? this.onload() : this.onerror()));
        }
    };
    globalThis.document = {createElement: () => {
        const pixels = [];

        return {
            getContext: () => ({
                fillRect(x, y, width) {
                    if (width > 1) {
                        grounds.push(this.fillStyle);

                        return;
                    }
                    pixels[x] = this.fillStyle.match(/\d+/g).map(Number);
                },
                getImageData: () => ({data: pixels.flatMap((pixel) => [...(honest ? pixel : [255, 255, 255]), 255])}),
                drawImage: (_, x, y, width, height) => drawn.push([x, y, width, height]),
            }),
            toBlob: canvasIn(makes, asked, undefined, lossless).toBlob,
        };
    }};
    try {
        const {pickedToSend} = await make;
        const sent = await pickedToSend(file, maxBytes);

        return {sent, same: sent === file, asked, drawn, grounds, openings};
    } finally {
        assert.equal(revoked.length, openings, 'the file is let go of');
        Object.assign(URL, real);
        delete globalThis.Image;
        delete globalThis.document;
    }
}

await check('a PNG goes as a lossless WebP of the same pixels when that is at most seven eighths of it, and as picked otherwise', async () => {
    const smaller = await pick(png(), {size: 800, makes: {'image/webp': 700}});
    assert.deepEqual([smaller.sent.type, smaller.sent.name, smaller.sent.size], ['image/webp', 'art.webp', 700]);
    assert.deepEqual(smaller.asked, [{type: 'image/webp', quality: 1, ground: undefined}], 'quality 1 is what makes it lossless');
    assert.deepEqual(smaller.drawn, [[0, 0, 40, 30]], 'every pixel, and no more');

    assert.ok((await pick(png(), {size: 800, makes: {'image/webp': 701}})).same, 'not clearly smaller');
    assert.ok((await pick(png(), {size: 800, makes: {'image/webp': 100}, lossless: false})).same, 'a browser whose WebP is lossy whatever it is asked');
    assert.ok((await pick(png({depth: 16}), {size: 800, makes: {'image/webp': 100}})).same);
    assert.ok((await pick(png({width: 80, height: 60}), {size: 800, makes: {'image/webp': 100}})).same, 'opened at another size than its own');
    assert.ok((await pick(png(), {size: 800, makes: {'image/webp': 100}, opens: null})).same, 'a file it cannot open is for the server to refuse');
    assert.ok((await pick(png(), {size: 800, makes: {'image/webp': 100}, honest: false})).same, 'a browser whose canvases give back noise');
    const big = {width: 5000, height: 4000};
    const huge = await pick(png(big), {size: 800, makes: {'image/webp': 100}, opens: big});
    assert.ok(huge.same && huge.drawn.length === 0, 'over the pixels drawn');
    const long = {width: 16384, height: 20};
    assert.ok((await pick(png(long), {size: 800, makes: {'image/webp': 100}, opens: long})).same, 'longer than a WebP can be');
});

await check('a JPEG goes as a WebP at 0.9 when that is clearly smaller, turned as its EXIF says', async () => {
    const photo = {name: 'photo.JPG', type: 'image/jpeg', size: 8000};
    const turned = await pick(jpeg(), {...photo, makes: {'image/webp': 6000}, opens: {width: 30, height: 40}});
    assert.deepEqual([turned.sent.type, turned.sent.name], ['image/webp', 'photo.webp']);
    assert.deepEqual(turned.asked, [{type: 'image/webp', quality: 0.9, ground: undefined}]);
    assert.deepEqual(turned.drawn, [[0, 0, 30, 40]]);
    assert.ok((await pick(jpeg(), {...photo, makes: {'image/webp': 7500}})).same);
    assert.ok((await pick(jpeg({extra: profile('Display P3', true)}), {...photo, makes: {'image/webp': 100}})).same, 'its colours would not all be kept');
});

await check('in Safari a PNG or a JPEG goes as picked, and after the first is not even opened', async () => {
    const make = page();
    const first = await pick(png(), {size: 8000, makes: SAFARI, make});
    assert.ok(first.same);
    const second = await pick(jpeg(), {size: 8000, name: 'photo.jpg', type: 'image/jpeg', makes: SAFARI, make});
    assert.ok(second.same);
    assert.equal(second.openings, 0);
});

await check('an AVIF is made something the server takes, whatever it weighs: a WebP, or in Safari a PNG, or a JPEG where that is over the limit; or a sentence says why not', async () => {
    const file = {name: 'art.avif', type: 'image/avif', size: 500};
    const chrome = await pick(AVIF, {...file, makes: CHROME});
    assert.deepEqual([chrome.sent.type, chrome.sent.name], ['image/webp', 'art.webp']);
    const safari = await pick(AVIF, {...file, makes: SAFARI});
    assert.deepEqual([safari.sent.type, safari.sent.name], ['image/png', 'art.png']);

    // A photo is far over the route's limit as a PNG, and goes as a JPEG.
    const photo = await pick(AVIF, {...file, makes: SAFARI, maxBytes: 4000});
    assert.deepEqual([photo.sent.type, photo.sent.name, photo.sent.size], ['image/jpeg', 'art.jpg', 1000]);
    assert.deepEqual(photo.asked, [
        {type: 'image/webp', quality: 0.9, ground: undefined},
        {type: 'image/png', quality: 0.9, ground: undefined},
        {type: 'image/jpeg', quality: 0.9, ground: undefined},
    ]);
    assert.deepEqual(photo.grounds, ['#000000'], 'on black, since a JPEG has nothing see-through');

    const {PICKED_NOT_OPENED, PICKED_TOO_BIG, PICKED_NOT_MADE} = await page();
    await assert.rejects(pick(AVIF, {...file, makes: CHROME, opens: null}), {message: PICKED_NOT_OPENED});
    await assert.rejects(pick(AVIF, {...file, makes: CHROME, opens: {width: 5000, height: 4000}}), {message: PICKED_TOO_BIG});
    await assert.rejects(pick(AVIF, {...file, makes: CHROME, honest: false}), {message: PICKED_NOT_MADE});
    assert.equal(4096 * 4096, 16777216, 'the 16 million pixels it says');
});

await check('an SVG, a GIF and a WebP go as picked, unopened', async () => {
    for (const [bytes, type] of [['<svg xmlns="http://www.w3.org/2000/svg"/>', 'image/svg+xml'], ['GIF89a', 'image/gif'], ['RIFF....WEBPVP8X', 'image/webp']]) {
        const picked = await pick(new Uint8Array(text(bytes)), {size: 900, type, makes: {'image/webp': 10}});
        assert.ok(picked.same && picked.openings === 0, type);
    }
});

await check('the artwork and an announcement’s pictures go by pickedToSend, and take an AVIF', () => {
    const brand = read('webapp/src/components/AdminBrand.tsx');
    assert.match(brand, /pickedToSend\(file, MAX_BYTES\)\.then\(\(picture\) => uploadBrand\(which, picture\)\)/);
    assert.match(brand, /accept='image\/svg\+xml,image\/png,image\/jpeg,image\/gif,image\/webp,image\/avif'/);
    const announce = read('webapp/src/components/AnnounceEditor.tsx');
    assert.match(announce, /pickedToSend\(file, MAX_PICTURE_BYTES\)\.then\(uploadAnnouncementImage\)/);
    assert.match(announce, /accept='image\/png,image\/jpeg,image\/gif,image\/webp,image\/avif'/);
});

// ---- The AVIF test's card ----

const words = await import(dataURL(transpiled('pictureAdmin.ts')));
const when = (at) => new Date(at).toISOString();
const said = (view) => words.pictureLines(view).map((line) => line.text);
const GOING = {on: true, since: '2026-12-28T12:00:00Z', made: 124, kept: 118, failed: 0, waiting: 1, beforeBytes: 3100000, avifBytes: 2500000, millis: 210000, served: 900};

await check('the card while the AVIF test is off: what the switch does, and that nothing is measured', () => {
    assert.equal(words.pictureHead({on: false}, when), 'The AVIF test is off.');
    assert.deepEqual(said({on: false}), ['The switch above has the server keep an AVIF copy of each live still and clip picture beside the WebP or JPEG one, and send it to whatever can show it. Nothing is measured while it is off.']);
});

await check('the card while it is on: how much smaller, how long one takes, what is not worth keeping, and what is covered', () => {
    assert.equal(words.pictureHead(GOING, when), 'The AVIF test is on, counted since 2026-12-28T12:00:00.000Z.');
    assert.equal(words.pictureHead({on: true}, when), 'The AVIF test is on.');
    assert.deepEqual(said(GOING), [
        '118 pictures: 3.1 MB as WebP or JPEG, 2.5 MB as AVIF, 19% smaller. Making one took the server 1.7 seconds on average.',
        '6 more came out no smaller, so they were not kept. An AVIF copy was sent 900 times.',
        '1 picture is waiting for a copy.',
        'Only live stills and clip pictures are covered. While the test is on, Matty’s apps also show a switch for sending photos as AVIF.',
    ]);
    assert.deepEqual(said({...GOING, made: 1, kept: 1, waiting: 0, beforeBytes: 20000, avifBytes: 16000, millis: 40, served: 0}).slice(0, 2), [
        '1 picture: 20 KB as WebP or JPEG, 16 KB as AVIF, 20% smaller. Making one took the server 0.1 seconds on average.',
        'No AVIF copy has been sent yet.',
    ]);
});

await check('the card with nothing made, nothing smaller, or some that failed', () => {
    const none = {...GOING, made: 0, kept: 0, waiting: 2, beforeBytes: 0, avifBytes: 0, millis: 0, served: 0};
    assert.deepEqual(said(none).slice(0, 2), ['No copy made yet: the next live still or clip picture shown gets the first.', '2 pictures are waiting for a copy.']);
    assert.equal(said({...none, failed: 5})[0], 'No copy could be made so far. If this server cannot make AVIF at all, its log says so.');
    assert.equal(said({...none, made: 3, millis: 36000})[0], 'No picture came out smaller as AVIF. Making one took the server 12 seconds on average.');
    const failed = words.pictureLines({...GOING, failed: 2}).find((line) => line.tone === 'error');
    assert.equal(failed.text, '2 pictures could not be made into AVIF, and are sent as before.');
    assert.equal(words.pictureLines(GOING).some((line) => line.tone === 'error'), false);
    assert.deepEqual([900, 12345, 999499, 999500, 3149999].map(words.pictureSize), ['1 KB', '12 KB', '999 KB', '1 MB', '3.1 MB']);
});

await check('the card is one of the plugin’s settings, and reads its numbers as it opens and when Refresh is pressed', () => {
    assert.match(read('webapp/src/adminSettings.ts'), /\{key: 'pictureformats', component: AdminPictureFormats, showTitle: true\},/);
    const settings = JSON.parse(read('plugin.json')).settings_schema.sections.flatMap((section) => section.settings);
    const at = settings.findIndex((setting) => setting.key === 'PictureFormats');
    assert.equal(settings[at]?.type, 'custom');
    assert.equal(settings[at - 1].type, 'bool', 'its switch is the setting above it, as the card says');
    const card = read('webapp/src/components/AdminPictureFormats.tsx');
    assert.match(card, /React\.useEffect\(load, \[load\]\);/);
    assert.match(card, /onPress=\{load\}\n\s+>\{'Refresh'\}<\/AdminPill>/);
    assert.match(read('webapp/lab/mocks/client.ts'), /\nexport const fetchAdminPictures = /);
});

console.log(`check-pictures: ${checks} checks passed`);
