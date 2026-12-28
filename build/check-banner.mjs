// A profile banner from the web panel, checked without a browser: the section
// "Profile banner" in the relink key's sheet, whatever its head reads, for
// anybody who may set a banner (not a guest, not a bot: Matty's rule); a still
// picture cut in the browser to three wide by one high and sent at 1500 by 500
// at most, as Matty sends it, as a WebP, or as a JPEG to a server that takes
// none (build/check-pictures.mjs holds which); a GIF never re-encoded, sent whole
// with the part chosen as its crop, and Adjust changing the part of a GIF
// already set, starting on the part already chosen; the server's limits and
// refusals shown in its own words; and, after a refusal that says the banner
// changed (409 or 404), the banner the server has now read again.
//
// webapp/src/bannerLogic.ts imports nothing, and the client's banner requests
// are run here as written against a fetch played from here; the components are
// read as text. Run from the project root (make check-webapp).

import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';

import * as ts from './typescript.mjs';

const read = (path) => readFileSync(new URL(`../${path}`, import.meta.url), 'utf8');
const transpiled = (file) => ts.transpileModule(read(`webapp/src/${file}`), {
    compilerOptions: {module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2020},
    fileName: file,
}).outputText;
const dataURL = (source) => `data:text/javascript;base64,${Buffer.from(source).toString('base64')}`;

const LOGIC = read('webapp/src/bannerLogic.ts');
const banner = await import(dataURL(transpiled('bannerLogic.ts')));

const PLUGIN_ID = JSON.parse(read('plugin.json')).id;
const standIns = {
    './bannerLogic': transpiled('bannerLogic.ts'),
    './manifest': `export const PLUGIN_BASE = '/plugins/${PLUGIN_ID}';`,
    './updateAdmin': 'export const bundleProblem = () => "";',
};
const client = await import(dataURL(transpiled('client.ts').replace(/from '([^']*)'/g, (_, path) => {
    assert.ok(path in standIns, `client.ts imports ${path}, and there is no stand-in for it`);

    return `from '${dataURL(standIns[path])}'`;
})));

const SERVER = read('server/banners.go');
const SIDEBAR = read('webapp/src/components/Sidebar.tsx');
const SHEET = read('webapp/src/components/AccountSheet.tsx');
const CROPPER = read('webapp/src/components/ImageCropper.tsx');
const REVEAL = read('webapp/src/components/Reveal.tsx');
const STYLES = read('webapp/src/styles.ts');
const LAB = read('webapp/lab/mocks/client.ts');

let checks = 0;
async function check(name, run) {
    try {
        await run();
        checks++;
    } catch (error) {
        console.error(`check-banner: ${name}`);
        throw error;
    }
}

await check('bannerLogic.ts imports nothing, so it can be run on its own', () => {
    assert.deepEqual(LOGIC.match(/^import .*$/gm) || [], []);
});

await check('the server’s limits, and its sentences for a picture that is not one or too large', () => {
    const said = (name) => {
        const found = SERVER.match(new RegExp(`\\b${name}\\s+= "([^"]+)"`));
        assert.ok(found, `server/banners.go names ${name}`);

        return found[1];
    };
    assert.equal(banner.BANNER_NOT_A_PICTURE, said('bannerBadImageText'));
    assert.equal(banner.BANNER_TOO_LARGE, said('bannerTooLargeText'));
    assert.match(SERVER, /maxBannerBytes\s+= 2 << 20/);
    assert.match(SERVER, /maxBannerGIFBytes = 8 << 20/);
    assert.equal(banner.BANNER_MAX_BYTES, 2 << 20);
    assert.equal(banner.BANNER_GIF_MAX_BYTES, 8 << 20);
});

await check('what may be chosen: a WebP, a JPEG, a PNG or an AVIF is cut here, a GIF is sent whole, nothing else', () => {
    assert.equal(banner.BANNER_ACCEPT, 'image/webp,image/jpeg,image/png,image/avif,image/gif');
    for (const type of ['image/webp', 'image/jpeg', 'image/png', 'image/avif']) {
        assert.equal(banner.bannerKindOf(type), 'still', type);
    }
    assert.equal(banner.bannerKindOf('image/gif'), 'gif');
    for (const type of ['image/svg+xml', 'image/heic', '', 'video/mp4']) {
        assert.equal(banner.bannerKindOf(type), '', type);
    }
});

await check('a still is sent at most 1500 by 500, three by one, never under 64 high (Matty’s bannerCut)', () => {
    assert.deepEqual(banner.bannerOut(3000, 1000), {w: 1500, h: 500});
    assert.deepEqual(banner.bannerOut(1500.4, 500.1), {w: 1500, h: 500});
    assert.deepEqual(banner.bannerOut(900, 300), {w: 900, h: 300});
    assert.deepEqual(banner.bannerOut(150, 50), {w: 192, h: 64});
});

await check('a crop in the contract’s numbers: four places at most, no trailing zeros, from 0 to 1', () => {
    assert.equal(banner.cropNumber(0.5), '0.5');
    assert.equal(banner.cropNumber(1 / 3), '0.3333');
    assert.equal(banner.cropNumber(2 / 3), '0.6667');
    assert.equal(banner.cropNumber(0), '0');
    assert.equal(banner.cropNumber(1), '1');
    assert.equal(banner.cropNumber(1.00004), '1');
    assert.equal(banner.cropNumber(-0.01), '0');
    assert.equal(banner.cropNumber(1e-9), '0');
    assert.equal(banner.cropQuery([0, 1 / 3, 1, 1 / 3]), '0,0.3333,1,0.3333');
});

await check('the part chosen in the 3:1 frame, as fractions of the picture', () => {
    // 600 by 600, covering 264 by 88 at zoom 1, in the middle: its whole width, its middle third.
    const region = banner.regionOf({stageW: 264, stageH: 88, imageW: 600, imageH: 600, scale: 0.44, x: 0, y: -88});
    assert.deepEqual(region.map(banner.cropNumber), ['0', '0.3333', '1', '0.3333']);
    // Zoomed in twice, moved to the top left corner.
    const corner = banner.regionOf({stageW: 264, stageH: 88, imageW: 600, imageH: 600, scale: 0.88, x: 0, y: 0});
    assert.deepEqual(corner.map(banner.cropNumber), ['0', '0', '0.5', '0.1667']);
    // Three wide by one high in the picture's own pixels, whatever its shape.
    const wide = banner.regionOf({stageW: 264, stageH: 88, imageW: 1000, imageH: 200, scale: 0.44, x: -50, y: 0});
    assert.ok(Math.abs((wide[2] * 1000) / (wide[3] * 200) - 3) < 1e-9);
});

await check('a crop from the list is used only when it is one, and drawn so that it fills the band', () => {
    assert.deepEqual(banner.usableCrop([0, 0.3333, 1, 0.3333]), [0, 0.3333, 1, 0.3333]);
    assert.deepEqual(banner.usableCrop([0, 0.6667, 1, 0.3334]), [0, 0.6667, 1, 0.3334], 'up to 1.0001');
    for (const bad of [undefined, null, [], [0, 0, 1], [0, 0, 1, 0.04], [0.5, 0, 0.6, 0.2], [0, 0, 1, '0.3'], [-0.1, 0, 1, 0.3], [0, 0, Infinity, 0.3]]) {
        assert.equal(banner.usableCrop(bad), null, JSON.stringify(bad));
    }
    assert.deepEqual(banner.bannerLook(null), {size: 'cover', position: '50% 50%'});
    assert.deepEqual(banner.bannerLook([0, 1 / 3, 1, 1 / 3]), {size: '100% auto', position: '0% 50%'});
    assert.deepEqual(banner.bannerLook([0.25, 0, 0.5, 0.25]), {size: '200% auto', position: '50% 0%'});
});

await check('what is refused before anything is sent: a picture of another type, a GIF over 8 MB; a still of any size is cut here', () => {
    assert.equal(banner.chosenProblem({type: 'image/gif', size: 8 << 20}), '');
    assert.equal(banner.chosenProblem({type: 'image/gif', size: (8 << 20) + 1}), banner.BANNER_TOO_LARGE);
    assert.equal(banner.chosenProblem({type: 'image/jpeg', size: 20 << 20}), '', 'a still is cut and sent small');
    assert.equal(banner.chosenProblem({type: 'image/png', size: 20 << 20}), '');
    assert.equal(banner.chosenProblem({type: 'image/webp', size: 20 << 20}), '');
    assert.equal(banner.chosenProblem({type: 'image/avif', size: 20 << 20}), '');
    assert.equal(banner.chosenProblem({type: 'image/svg+xml', size: 10}), banner.BANNER_NOT_A_PICTURE);
    assert.equal(banner.chosenProblem({type: '', size: 10}), banner.BANNER_NOT_A_PICTURE);
});

await check('the reader’s own banner in the list, or none', () => {
    const entry = {v: '0123456789abcdef', type: 'image/gif', crop: [0, 0, 1, 0.3333]};
    assert.equal(banner.bannerOf({version: '1', people: {'u-alice': entry}}, 'u-alice'), entry);
    assert.equal(banner.bannerOf({version: '1', people: {'u-alice': entry}}, 'u-bob'), null);
    assert.equal(banner.bannerOf({version: '1', people: {}}, 'u-alice'), null);
    assert.equal(banner.bannerOf({version: '1'}, 'u-alice'), null);
});

await check('the cropper starts on the part already chosen: its zoom and place give that part back', () => {
    const near = (got, want, what) => want.forEach((value, at) => assert.ok(Math.abs(got[at] - value) < 1e-9, `${what}: ${got} for ${want}`));
    const frame = {stageW: 264, stageH: 88};
    const parts = [
        [{imageW: 600, imageH: 600}, [0, 1 / 3, 1, 1 / 3]],
        [{imageW: 600, imageH: 600}, [0.25, 0.5, 0.5, 1 / 6]],
        [{imageW: 600, imageH: 600}, [0.5, 0.75, 0.5, 1 / 6]],
        [{imageW: 1000, imageH: 200}, [0.2, 0, 0.6, 1]],
        [{imageW: 1000, imageH: 200}, [0.4, 0.25, 0.3, 0.5]],
        [{imageW: 480, imageH: 270}, [0.1, 0.2, 0.5, 80 / 270]],
    ];
    for (const [image, crop] of parts) {
        const cover = Math.max(frame.stageW / image.imageW, frame.stageH / image.imageH);
        const start = banner.cropperStart({...frame, ...image, crop, maxZoom: 4});
        assert.ok(start.zoom >= 1 && start.zoom <= 4, `zoom ${start.zoom}`);
        const back = banner.regionOf({...frame, ...image, scale: cover * start.zoom, x: start.x, y: start.y});
        near(back, crop, JSON.stringify(image));
    }

    // More than the zoom allows: as near as it goes, the part's top left kept.
    const tiny = banner.cropperStart({...frame, imageW: 600, imageH: 600, crop: [0.5, 0.5, 0.05, 0.05 / 3], maxZoom: 4});
    assert.equal(tiny.zoom, 4);
    const tinyBack = banner.regionOf({...frame, imageW: 600, imageH: 600, scale: 0.44 * 4, x: tiny.x, y: tiny.y});
    near(tinyBack.slice(0, 2), [0.5, 0.5], 'the top left of a part too small to show whole');

    // A part past the picture's edge: the picture still covers the frame.
    const past = banner.cropperStart({...frame, imageW: 600, imageH: 600, crop: [0.6, 0.9, 0.5, 1 / 6], maxZoom: 4});
    assert.ok(past.x <= 0 && past.y <= 0, 'no edge inside the frame at the top left');
    assert.ok(past.x >= frame.stageW - 600 * 0.44 * past.zoom - 1e-9 && past.y >= frame.stageH - 600 * 0.44 * past.zoom - 1e-9, 'nor at the bottom right');
});

await check('a GIF is zoomed only as far as the server takes its part: a tall one at the slider’s end, and Adjust on a small part', () => {
    const frameOf = (shape) => {
        const found = CROPPER.match(new RegExp(`${shape}: \\{stageW: (\\d+), stageH: (\\d+),`));
        assert.ok(found, `ImageCropper.tsx has the ${shape} frame`);

        return {stageW: Number(found[1]), stageH: Number(found[2])};
    };
    const maxZoom = Number(CROPPER.match(/const MAX_ZOOM = ([\d.]+);/)[1]);
    const frame = frameOf('banner');
    const sent = (region) => region.map((n) => Number(banner.cropNumber(n)));
    // 1200 by 64 is wide enough that the part across, not down, sets the ceiling.
    for (const [imageW, imageH] of [[360, 640], [480, 480], [640, 360], [100, 640], [640, 64], [1200, 64]]) {
        const image = {imageW, imageH};
        const top = banner.gifMaxZoom({...frame, ...image, maxZoom});
        assert.ok(top >= 1 && top <= maxZoom, `${imageW}x${imageH}: zoom ${top}`);
        const scale = Math.max(frame.stageW / imageW, frame.stageH / imageH) * top;
        const x = (frame.stageW - (imageW * scale)) / 2;
        const y = (frame.stageH - (imageH * scale)) / 2;
        const part = sent(banner.regionOf({...frame, ...image, scale, x, y}));
        assert.ok(part[2] >= 0.05 && part[3] >= 0.05, `${imageW}x${imageH} at the slider’s end: ${part}`);
        assert.notEqual(banner.usableCrop(part), null, `${imageW}x${imageH} at the slider’s end: ${part}`);

        const start = banner.cropperStart({...frame, ...image, crop: [0.4, 0.4, 0.05, 0.05 / 3], maxZoom: top});
        const adjusted = sent(banner.regionOf({...frame, ...image, scale: (scale / top) * start.zoom, x: start.x, y: start.y}));
        assert.notEqual(banner.usableCrop(adjusted), null, `${imageW}x${imageH} on Adjust: ${adjusted}`);
    }
    assert.equal(banner.gifMaxZoom({...frame, imageW: 1500, imageH: 500, maxZoom}), maxZoom, 'a big GIF zooms as far as a still');
    assert.equal(banner.gifMaxZoom({...frame, imageW: 64, imageH: 2400, maxZoom}), 1, 'a GIF with no part the server takes still zooms from 1 to 1');
    assert.equal(banner.GIF_CROP_MIN_PART, 0.0502);
});

await check('a GIF too tall to have a part the server takes as a banner is said so at once, in the server’s words, and is not sent', () => {
    const found = CROPPER.match(/banner: \{stageW: (\d+), stageH: (\d+),/);
    const frame = {stageW: Number(found[1]), stageH: Number(found[2])};
    const sentence = SERVER.match(/\bbannerTooTallText\s+= "([^"]+)"/);
    assert.ok(sentence, 'server/banners.go names bannerTooTallText');
    assert.equal(banner.BANNER_GIF_TOO_TALL, sentence[1]);

    assert.equal(banner.gifTooTall({...frame, imageW: 64, imageH: 640}), true, '64 by 640');
    assert.equal(banner.gifTooTall({...frame, imageW: 95, imageH: 640}), true, '95 by 640: its whole width is 0.0495 of it down');
    assert.equal(banner.gifTooTall({...frame, imageW: 96, imageH: 640}), false, '96 by 640: 0.05 down');
    assert.equal(banner.gifTooTall({...frame, imageW: 100, imageH: 640}), false, '100 by 640');
    assert.equal(banner.gifTooTall({...frame, imageW: 2400, imageH: 64}), false, '2400 by 64');

    // Over the sizes the server keeps: too tall exactly when the part at
    // zoom 1, as it is sent, is no crop, and always when the server has no
    // part of it at all (two and a half by one over a twentieth of it down).
    const [low, lowOf] = SERVER.match(/low:\s+\[2\]int64\{(\d+), (\d+)\}/).slice(1).map(Number);
    for (let imageW = 64; imageW <= 2400; imageW += 3) {
        for (let imageH = 64; imageH <= 2400; imageH += 16) {
            const image = {imageW, imageH};
            const tall = banner.gifTooTall({...frame, ...image});
            const cover = Math.max(frame.stageW / imageW, frame.stageH / imageH);
            const x = (frame.stageW - (imageW * cover)) / 2;
            const y = (frame.stageH - (imageH * cover)) / 2;
            const part = banner.regionOf({...frame, ...image, scale: cover, x, y}).map((n) => Number(banner.cropNumber(n)));
            assert.equal(tall, banner.usableCrop(part) === null, `${imageW}x${imageH}: ${part}`);
            if (10000 * imageW * lowOf < low * 500 * imageH) {
                assert.ok(tall, `${imageW}x${imageH} has no part the server keeps`);
            }
        }
    }

    assert.match(CROPPER, /const tooTall = gif && size !== null && gifTooTall\(\{stageW, stageH, imageW: size\.w, imageH: size\.h\}\);/);
    assert.match(CROPPER, /\{tooTall && <p className='vntv-admin-line vntv-notice-error'>\{shape === 'row' \? LOOK_PICTURE_TOO_TALL : BANNER_GIF_TOO_TALL\}<\/p>\}/);
    assert.match(CROPPER, /off=\{!size \|\| tooTall\}/, 'Use this stays off');
});

await check('after a refusal that says the banner changed (409, 404), the list is read again; never after another', async () => {
    globalThis.document = {cookie: 'MMCSRF=token-1'};
    const refusing = (status, text) => async () => new Response(JSON.stringify({error: text}), {status, headers: {'Content-Type': 'application/json'}});

    globalThis.fetch = refusing(409, 'Your banner has changed since you chose that part. Adjust the new one instead.');
    const stale = await client.setBannerCrop([0, 0, 1, 1 / 3], '0123456789abcdef').catch((reason) => reason);
    assert.equal(stale.status, 409);
    assert.equal(banner.rereadsBanner(stale), true, 'Adjust refused as stale');

    globalThis.fetch = refusing(404, 'You have no banner.');
    assert.equal(banner.rereadsBanner(await client.setBannerCrop([0, 0, 1, 1 / 3], '0123456789abcdef').catch((reason) => reason)), true, 'Adjust with the banner gone');
    assert.equal(banner.rereadsBanner(await client.uploadBanner(new Blob(['GIF89a'], {type: 'image/gif'}), [0, 0, 1, 1 / 3]).catch((reason) => reason)), true, 'a new picture');

    globalThis.fetch = refusing(404, 'There is no such banner.');
    const gone = await client.fetchBannerPicture('u-alice', '0123456789abcdef').catch((reason) => reason);
    assert.equal(gone.message, 'There is no such banner.');
    assert.equal(banner.rereadsBanner(gone), true, 'Adjust asking for a picture that is no longer the banner');

    globalThis.fetch = refusing(429, 'Too many banners in a short time. Wait a few minutes, then try again.');
    assert.equal(banner.rereadsBanner(await client.uploadBanner(new Blob(['jpeg'], {type: 'image/jpeg'})).catch((reason) => reason)), false);
    globalThis.fetch = refusing(400, banner.BANNER_NOT_A_PICTURE);
    assert.equal(banner.rereadsBanner(await client.uploadBanner(new Blob(['jpeg'], {type: 'image/jpeg'})).catch((reason) => reason)), false);
    for (const other of [new Error('x'), new TypeError('Failed to fetch'), undefined, null, 'refused', {status: '409'}]) {
        assert.equal(banner.rereadsBanner(other), false, String(other));
    }
});

await check('who may set one: anybody but a guest or a bot, as in Matty', () => {
    assert.equal(banner.mayHaveBanner({id: 'u-alice', roles: 'system_user'}), true);
    assert.equal(banner.mayHaveBanner({id: 'u-alice', roles: 'system_admin system_user'}), true);
    assert.equal(banner.mayHaveBanner({id: 'u-bob', roles: 'system_guest'}), false);
    assert.equal(banner.mayHaveBanner({id: 'u-bot', roles: 'system_user', is_bot: true}), false);
    assert.equal(banner.mayHaveBanner(undefined), true, 'not known yet: the server decides');
});

await check('the requests: the picture as the body under its type, a GIF with ?crop=, Adjust as a PUT naming the picture', async () => {
    const asked = [];
    globalThis.document = {cookie: 'MMCSRF=token-1'};
    globalThis.fetch = async (url, init = {}) => {
        asked.push({url, method: init.method || 'GET', headers: init.headers || {}, body: init.body});

        return new Response(JSON.stringify({v: '0123456789abcdef', type: 'image/gif', crop: [0, 0.25, 1, 0.3333]}), {status: 201, headers: {'Content-Type': 'application/json'}});
    };
    const base = `/plugins/${PLUGIN_ID}/api/v1`;

    const gif = new Blob(['GIF89a'], {type: 'image/gif'});
    await client.uploadBanner(gif, [0, 0.25, 1, 1 / 3]);
    assert.equal(asked[0].url, `${base}/me/banner?crop=0,0.25,1,0.3333`);
    assert.equal(asked[0].method, 'POST');
    assert.equal(asked[0].headers['Content-Type'], 'image/gif');
    assert.equal(asked[0].headers['X-CSRF-Token'], 'token-1');
    assert.equal(asked[0].body, gif, 'the GIF’s own bytes, untouched');

    const webp = new Blob(['webp'], {type: 'image/webp'});
    await client.uploadBanner(webp);
    assert.equal(asked[1].url, `${base}/me/banner`, 'a still is cut already: no crop');
    assert.equal(asked[1].headers['Content-Type'], 'image/webp');

    await client.setBannerCrop([0, 0.5, 1, 1 / 3], '0123456789abcdef');
    assert.equal(asked[2].url, `${base}/me/banner/crop`);
    assert.equal(asked[2].method, 'PUT');
    assert.equal(asked[2].body, '{"crop":[0,0.5,1,0.3333],"v":"0123456789abcdef"}', 'the contract’s numbers, and the picture they were chosen for');

    await client.removeBanner();
    assert.deepEqual([asked[3].url, asked[3].method], [`${base}/me/banner`, 'DELETE']);

    await client.fetchBanners();
    assert.deepEqual([asked[4].url, asked[4].method], [`${base}/banners`, 'GET']);
    assert.equal(client.bannerPictureURL('u-alice', '0123456789abcdef'), `${base}/banner?user=u-alice&v=0123456789abcdef`);

    globalThis.fetch = async () => new Response(JSON.stringify({error: 'Too many banners in a short time. Wait a few minutes, then try again.', code: 'rate_limited'}), {status: 429});
    await assert.rejects(client.uploadBanner(webp), {message: 'Too many banners in a short time. Wait a few minutes, then try again.'}, 'the server’s own sentence');
});

await check('the section sits in the relink key’s sheet whatever its head reads, for whoever may set a banner', () => {
    const fragment = SIDEBAR.slice(SIDEBAR.indexOf("{accountFlow === '' ? ("), SIDEBAR.indexOf('<Reveal\n                            show={soundsOpen}'));
    assert.match(fragment, /\{mayHaveBanner\(profileOf\(me\.userId\)\) \? \(\n\s+<ProfileBannerSection userId=\{me\.userId\}\/>\n\s+\) : null\}/);
    const rows = fragment.slice(fragment.indexOf('{relinkWithRows ? ('), fragment.indexOf(') : null}', fragment.indexOf('{relinkWithRows ? (')));
    assert.doesNotMatch(rows, /ProfileBannerSection/, 'not only with account rows');
    assert.match(SHEET, /export const ProfileBannerSection: React\.FC<\{userId: string\}>/);
    assert.match(SHEET, /<p className='vntv-accounts-heading'>\{BANNER_HEADING\}<\/p>/);
    assert.equal(banner.BANNER_HEADING, 'Profile banner');
    assert.equal(banner.BANNER_CHOOSE, 'Choose a picture');
    assert.equal(banner.BANNER_REMOVE, 'Remove');
    assert.equal(banner.BANNER_ADJUST, 'Adjust');
});

await check('the section: a still cut in the 3:1 frame, a GIF sent with its part, Adjust only for a GIF, refusals in the server’s words', () => {
    assert.match(SHEET, /accept=\{BANNER_ACCEPT\}/);
    assert.match(SHEET, /shape='banner'/);
    assert.match(SHEET, /onCrop=\{\(cut\) => send\(cut\)\}/, 'a still: the picture the cropper made');
    assert.match(SHEET, /onRegion=\{picked\.kind === 'gif' \? \(crop\) => \(picked\.adjust \? adjust\(crop\) : send\(picked\.file, crop\)\) : undefined\}/, 'a GIF: its own bytes and the part');
    assert.match(SHEET, /mine\?\.type === 'image\/gif' \?/, 'Adjust for a GIF only');
    assert.match(SHEET, /setProblem\(errorText\(reason\)\)/);
    assert.match(SHEET, /initial=\{picked\.adjust \? usableCrop\(mine\?\.crop\) : null\}/, 'Adjust starts at the part already set');
    assert.match(SHEET, /setBannerCrop\(crop, mine\.v\)\.then/, 'Adjust names the picture its part was chosen for');
    assert.match(SHEET, /const refused = chosenProblem\(file\);\n\s+if \(refused !== ''\) \{\n\s+setProblem\(refused\);\n\s+return;\n\s+\}\n\n\s+setPicked\(\{file, kind: bannerKindOf\(file\.type\) === 'gif' \? 'gif' : 'still', adjust: false\}\);/,
        'a picture refused here is never sent');
});

await check('the cropper’s pills show one face at a time in the panel too, outside the System Console', () => {
    // AdminPill draws its words at rest, armed and working as faces in one grid
    // cell; the section's cropper is in the panel, under no .vntv-admin.
    const useThis = CROPPER.indexOf(">{'Use this'}</AdminPill>");
    assert.ok(useThis > 0, 'the cropper has a Use this pill');
    const pill = CROPPER.slice(CROPPER.lastIndexOf('<AdminPill', useThis), useThis);
    assert.ok(pill.includes("workingWords='Saving…'"), 'Use this says Saving… while it saves');
    assert.match(STYLES, /\n\.vntv-pill-faces \{\n\s+display: grid;\n\s+min-width: 0;\n\}/, 'the faces share one cell, wherever the pill is');
    assert.match(STYLES, /\n\.vntv-pill-face \{\n\s+grid-area: 1 \/ 1;\n\s+min-width: 0;\n\}/);
    assert.match(STYLES, /\n\.vntv-pill-face:not\(\[data-shown="true"\]\) \{\n\s+visibility: hidden;\n\}/, 'only the shown face is seen and named');
    assert.doesNotMatch(STYLES, /\S[^\S\n]+\.vntv-pill-face/, 'no face rule needs a scope the panel lacks');
});

await check('the section’s file input is never drawn: hidden as the admin pickers are, not by the hidden attribute', () => {
    // Mattermost's input[type="file"]{display:block} is more specific than [hidden].
    const opening = SHEET.slice(SHEET.indexOf('export const ProfileBannerSection'));
    const at = opening.indexOf("type='file'");
    assert.ok(at > 0, 'the section has a file input');
    const tag = opening.slice(opening.lastIndexOf('<input', at), opening.indexOf('/>', at));
    assert.match(tag, /className='vntv-admin-file'/);
    assert.match(tag, /tabIndex=\{-1\}/, 'no stop of its own for the keyboard');
    assert.doesNotMatch(tag, /\bhidden=/);
    assert.match(read('webapp/src/styles.ts'), /\n\.vntv-admin-file \{\n\s+position: absolute;\n\s+width: 1px;\n\s+height: 1px;\n\s+overflow: hidden;\n\s+clip-path: inset\(50%\);/,
        'the class stands on its own, outside the admin pages too');
});

await check('the band shows the banner the server has, as the section opens and after a refusal that says it changed', () => {
    const opening = SHEET.slice(SHEET.indexOf('export const ProfileBannerSection'));
    assert.match(opening, /React\.useEffect\(\(\) => \{\n\s+fetchBanners\(\)\.then\(\(list\) => \{\n\s+if \(alive\.current\) \{\n\s+setMine\(bannerOf\(list, userId\)\);/);
    assert.match(opening, /const reread = \(\) => \{\n\s+fetchBanners\(\)\.then\(\(list\) => \{\n\s+if \(alive\.current\) \{\n\s+setMine\(bannerOf\(list, userId\)\);\n\s+setPicked\(\(current\) => \(current\?\.adjust \? null : current\)\);/,
        'the band, Adjust and Remove follow the banner now, and a part being chosen for the picture that went is put away');
    assert.match(opening, /const failed = \(reason: unknown\) => \{\n\s+if \(!alive\.current\) \{\n\s+return;\n\s+\}\n\n\s+setBusy\(false\);\n\s+setProblem\(errorText\(reason\)\);\n\s+if \(rereadsBanner\(reason\)\) \{\n\s+reread\(\);\n\s+\}\n\s+\};/);
    for (const call of ['uploadBanner(picture, crop)', 'setBannerCrop(crop, mine.v)', 'removeBanner()']) {
        const at = opening.indexOf(call);
        assert.ok(at > 0, call);
        assert.match(opening.slice(at, opening.indexOf(';', at)), /\.catch\(failed\)$/, `${call} ends in failed`);
    }
    assert.match(opening, /fetchBannerPicture\(userId, mine\.v\)\.then\(\(picture\) => \{\n(?:.*\n)*?\s{8}\}\)\.catch\(failed\);/, 'Adjust’s picture ends in failed');
});

await check('how far the sheet moves to show a sentence or the cropper whole: as little as it can, its top first', () => {
    const view = {top: 100, bottom: 400};
    assert.equal(banner.scrollToShow(view, {top: 150, bottom: 200}), 0, 'already in view');
    assert.equal(banner.scrollToShow(view, {top: 100, bottom: 400}), 0, 'exactly in view');
    assert.equal(banner.scrollToShow(view, {top: 420, bottom: 440}), 40, 'below: down until its foot shows');
    assert.equal(banner.scrollToShow(view, {top: 380, bottom: 420}), 20);
    assert.equal(banner.scrollToShow(view, {top: 60, bottom: 90}), -40, 'above: up until its top shows');
    assert.equal(banner.scrollToShow(view, {top: 300, bottom: 700}), 200, 'taller than the view: its top at the top');
    assert.equal(banner.scrollToShow(view, {top: 50, bottom: 500}), -50, 'taller and above: its top at the top');
});

await check('a sentence said in the section, and the cropper as it opens, are brought into view in the sheet alone', () => {
    const opening = SHEET.slice(SHEET.indexOf('export const ProfileBannerSection'));
    assert.match(SHEET, /const showInSheet = \(element: HTMLElement \| null\) => \{\n\s+const sheet = element\?\.closest<HTMLElement>\('\.vntv-sheet'\);/);
    assert.match(SHEET, /scrollToShow\(\{top, bottom: top \+ sheet\.clientHeight\}, element\.getBoundingClientRect\(\)\)/);
    assert.match(SHEET, /sheet\.scrollTop \+= by;/, 'only the sheet scrolls: never the panel, the page or sideways');
    assert.doesNotMatch(opening, /scrollIntoView/);
    assert.match(opening, /React\.useEffect\(\(\) => \{\n\s+if \(note !== ''\) \{\n\s+showInSheet\(noteRef\.current\);\n\s+\}\n\s+\}, \[note\]\);/);
    assert.match(opening, /React\.useEffect\(\(\) => \{\n\s+if \(problem !== ''\) \{\n\s+showInSheet\(problemRef\.current\);\n\s+\}\n\s+\}, \[problem\]\);/);
    assert.match(opening, /React\.useEffect\(\(\) => \{\n\s+if \(picked\) \{\n\s+showInSheet\(sectionRef\.current\?\.querySelector<HTMLElement>\('\.vntv-crop'\) \|\| null\);\n\s+\}\n\s+\}, \[picked\]\);/);
    assert.match(opening, /ref=\{noteRef\}\n\s+className='vntv-hint'\n\s+role='status'/);
    assert.match(opening, /ref=\{problemRef\}\n\s+className='vntv-hint vntv-notice-error'\n\s+role='alert'/);
    assert.match(opening, /<section\n\s+ref=\{sectionRef\}\n\s+className='vntv-accounts-under vntv-banner-edit'/);
    assert.match(CROPPER, /<div className='vntv-crop'>/);
});

await check('an open dock sheet taller than the panel shrinks and scrolls inside it, under the bar, once it has opened', () => {
    const rule = (selector) => {
        const at = STYLES.indexOf(`\n${selector} {\n`);
        assert.ok(at >= 0, `styles.ts has the rule ${selector}`);

        return STYLES.slice(at, STYLES.indexOf('\n}', at));
    };
    assert.match(rule('.vntv-panel'), /overflow: clip;/, 'the panel still never scrolls, sideways or at all');
    assert.match(rule('.vntv-body'), /flex: 1 1 0;\n\s+min-height: 0;/, 'the body gives up its room first');
    assert.match(rule('.vntv-footer'), /flex: 0 1 auto;\n\s+min-height: 0;/, 'the footer shrinks only past the panel');
    assert.match(rule('.vntv-dock'), /flex: 0 1 auto;\n\s+min-height: 0;/);
    assert.match(rule('.vntv-dock > .vntv-reveal'), /order: -1;\n\s+flex: 0 1 auto;\n\s+min-height: 0;/);
    assert.match(rule('.vntv-bar'), /height: 98px;/, 'the bar keeps its height, so it stays');
    assert.match(rule('.vntv-dock > .vntv-reveal[data-open="true"] > .vntv-reveal-inner'), /overflow: clip;\n\s+overflow-clip-margin: 24px;/,
        'while it opens, as before: clipped, its shadow let out');
    assert.match(rule('.vntv-dock > .vntv-reveal[data-open="true"][data-settled="true"]'), /display: flex;\n\s+flex-direction: column;/);
    assert.match(rule('.vntv-dock > .vntv-reveal[data-open="true"][data-settled="true"] > .vntv-reveal-inner'), /display: flex;\n\s+flex-direction: column;\n\s+flex: 0 1 auto;\n\s+min-height: 0;/);
    assert.match(rule('.vntv-dock > .vntv-reveal[data-open="true"][data-settled="true"] > .vntv-reveal-inner > .vntv-sheet'),
        /flex: 0 1 auto;\n\s+min-height: 0;\n\s+overflow-x: hidden;\n\s+overflow-y: auto;\n\s+overscroll-behavior: contain;/);
    assert.match(rule('.vntv-dock > .vntv-reveal[data-open="true"][data-settled="true"] > .vntv-reveal-inner > .vntv-sheet > *'), /flex-shrink: 0;/,
        'what is in a sheet keeps its height and scrolls');
});

await check('a reveal is settled once it has finished opening, never while it opens or closes', () => {
    assert.match(REVEAL, /const \[settled, setSettled\] = React\.useState\(show\);/, 'open on the first paint: settled at once');
    assert.match(REVEAL, /if \(show\) \{\n\s+setLingering\(true\);\n\s+const opened = window\.setTimeout\(\(\) => setSettled\(true\), CLOSE_MS\);\n\n\s+return \(\) => window\.clearTimeout\(opened\);\n\s+\}\n\n\s+setSettled\(false\);/);
    assert.match(REVEAL, /data-settled=\{show && settled \? 'true' : undefined\}/);
});

await check('the cropper has the banner’s frame, three by one, and gives a GIF’s part rather than a picture', () => {
    assert.match(CROPPER, /banner: \{stageW: 264, stageH: 88, outW: 1500, outH: 500\},/);
    assert.match(CROPPER, /onRegion\?: \(crop: number\[\]\) => void;/);
    assert.match(CROPPER, /const coverFor = React\.useCallback\(\(dims: \{w: number; h: number\}\): number => Math\.max\(stageW \/ dims\.w, stageH \/ dims\.h\), \[stageW, stageH\]\);/,
        'the scale cropperStart starts from');
    assert.match(CROPPER, /if \(initial && initial\.length === 4 && initial\[2\] > 0\) \{\n\s+const start = cropperStart\(\{stageW, stageH, imageW: w, imageH: h, crop: initial, maxZoom: maxZoomFor\(\{w, h\}\)\}\);\n\s+setZoom\(start\.zoom\);\n\s+setOffset\(\{x: start\.x, y: start\.y\}\);/,
        'the part chosen before, as cropperStart has it');
    assert.match(CROPPER, /const gif = Boolean\(onRegion\);\n\s+const maxZoomFor = React\.useCallback\(\(dims: \{w: number; h: number\}\): number => \(gif \? gifMaxZoom\(\{stageW, stageH, imageW: dims\.w, imageH: dims\.h, maxZoom: MAX_ZOOM\}\) : MAX_ZOOM\), \[gif, stageW, stageH\]\);/,
        'a GIF’s zoom stops where the server still takes its part');
    assert.match(CROPPER, /const target = Math\.min\(maxZoomFor\(dims\), Math\.max\(1, next\)\);/, 'the slider, the wheel and + and - all zoom through zoomTo');
    assert.match(CROPPER, /max=\{size \? maxZoomFor\(size\) : MAX_ZOOM\}/, 'the slider ends there');
    assert.match(CROPPER, /zoomTo\(zoom \+ 0\.2\);/);
    assert.match(CROPPER, /onRegion\(regionOf\(\{stageW, stageH, imageW: size\.w, imageH: size\.h, scale, x: offset\.x, y: offset\.y\}\)\);/);
    assert.match(CROPPER, /const out = shape === 'banner' \? bannerOut\(stageW \/ scale, stageH \/ scale\) : \{w: outW, h: outH\};/);
    assert.match(CROPPER, /const laid = shape === 'banner' \|\| shape === 'row';/);
    assert.match(CROPPER, /seeThrough: !laid && file\.type !== 'image\/jpeg',/, 'a still banner is a WebP or a JPEG, never a PNG');
    assert.match(CROPPER, /ground: laid \? '#2e2e2e' : '#000000',/, 'a see-through part is laid on Matty’s dark grey');
    assert.match(SHEET, /const takes = useSnapshot\(\)\.pictures\?\.types;/, 'a WebP only for a server that says it takes one');
    assert.match(SHEET, /takes=\{takes\}\n\s+shape='banner'/);
});

await check('the lab answers every banner request the panel makes', () => {
    for (const name of ['fetchBanners', 'bannerPictureURL', 'fetchBannerPicture', 'uploadBanner', 'setBannerCrop', 'removeBanner']) {
        assert.match(LAB, new RegExp(`\\nexport const ${name} = `), name);
    }
});

console.log(`check-banner: ${checks} checks passed`);
