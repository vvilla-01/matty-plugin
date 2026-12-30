// Where Mattermost's GIF picker asks (webapp/src/gifPicker.ts): this server until "me" says
// nothing of gifSearch, and GIPHY then. The picker's library reads window.GIPHY_API_URL once, as it
// loads, so all there is to hold to is what stands there. The module is run here as it is
// written, with "me" and the browser's window played from here.
//
//   node build/check-gifs.mjs

import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';

import * as ts from './typescript.mjs';

const dataURL = (source) => `data:text/javascript;base64,${Buffer.from(source).toString('base64')}`;
const standIns = {
    './identity': 'const world = globalThis.gifsWorld; export const getIdentity = () => world.me; export const onIdentityChange = (told) => {world.told.add(told); return () => world.told.delete(told);};',
    './manifest': 'export const PLUGIN_BASE = "/chat/plugins/ceo.villa.matty";',
};
const world = {me: null, told: new Set()};
globalThis.gifsWorld = world;
globalThis.window = {location: {origin: 'https://chat.example.com'}};

const source = ts.transpileModule(readFileSync(new URL('../webapp/src/gifPicker.ts', import.meta.url), 'utf8'), {
    compilerOptions: {module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2020},
    fileName: 'gifPicker.ts',
}).outputText.replace(/from '([^']*)'/g, (_, path) => {
    assert.ok(path in standIns, `gifPicker.ts imports ${path}, and there is no stand-in for it`);

    return `from '${dataURL(standIns[path])}'`;
});
const {installGifPicker} = await import(dataURL(source));

const HERE = 'https://chat.example.com/chat/plugins/ceo.villa.matty/api/v1/';
const says = (me) => {
    world.me = me;
    world.told.forEach((told) => told());
};

// Nothing is known yet, then it is off, then on, then unknown, then on again.
let uninstall = installGifPicker();
assert.equal(window.GIPHY_API_URL, HERE, 'this server until it says that it does not');
says({access: 'locked'});
assert.ok(!('GIPHY_API_URL' in window), 'a server that says nothing of it');
says({access: 'locked', gifSearch: true});
assert.equal(window.GIPHY_API_URL, HERE);
// What the library makes of it for a search.
assert.equal(new URL(`${window.GIPHY_API_URL}gifs/search?q=cat`).pathname, '/chat/plugins/ceo.villa.matty/api/v1/gifs/search');
says({access: 'locked', gifSearch: false});
assert.ok(!('GIPHY_API_URL' in window), 'switched off');
says(null);
assert.equal(window.GIPHY_API_URL, HERE, 'unknown again');
says({access: 'linked', gifSearch: true});
assert.equal(window.GIPHY_API_URL, HERE);

// The plugin goes.
uninstall();
assert.ok(!('GIPHY_API_URL' in window), 'nothing is left behind');
assert.equal(world.told.size, 0);

// It was known already as the plugin came.
uninstall = installGifPicker();
assert.equal(window.GIPHY_API_URL, HERE);
uninstall();

// Somebody else has set it: theirs stays, on, off and gone.
window.GIPHY_API_URL = 'https://gifs.example.org/';
uninstall = installGifPicker();
says({access: 'linked'});
says({access: 'linked', gifSearch: true});
uninstall();
assert.equal(window.GIPHY_API_URL, 'https://gifs.example.org/');

console.log('check-gifs: the GIF picker asks where it is told to');
