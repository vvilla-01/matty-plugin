// Prove that minifying the web panel does not change what its code does.
//
// The other checks run the panel's source, so none of them sees a fault the
// minifier makes. The one webpack has of its own made one in 5.114.5:
// TypeScript writes `ref.current?.bad` with a variable in between, the
// minifier dropped what fills it and went on asking it, and parts of the panel
// threw. So webpack.config.js names terser.
//
// This builds webapp/lab/minify-fixture.ts twice with the plugin's own webpack
// config, minified and not, runs both, and fails where they differ. Run it
// after every change of webpack or the minifier, which make check does.

import assert from 'node:assert/strict';
import {mkdtempSync, readFileSync, rmSync} from 'node:fs';
import {createRequire} from 'node:module';
import {tmpdir} from 'node:os';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import vm from 'node:vm';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const webapp = path.join(root, 'webapp');
const require = createRequire(path.join(webapp, 'package.json'));
const webpack = require('webpack');
const config = require('./webpack.config.js');

const out = mkdtempSync(path.join(tmpdir(), 'check-minify-'));

function build(name, minimize) {
    return new Promise((resolve, reject) => {
        webpack({
            ...config,
            context: webapp,
            entry: './lab/minify-fixture.ts',
            output: {path: out, filename: name, library: {name: 'fixture', type: 'var'}},
            optimization: {...config.optimization, minimize},
        }, (error, stats) => {
            if (error || stats.hasErrors()) {
                reject(error || new Error(stats.toString({all: false, errors: true})));
                return;
            }
            const code = readFileSync(path.join(out, name), 'utf8');
            resolve({code, fixture: vm.runInNewContext(`${code};fixture`)});
        });
    });
}

// Every call the fixture makes and what it gives back, or how it failed.
function run({branches, field, escape, chain, label}) {
    const seen = [];
    const call = (name, f) => {
        const said = [];
        let result;
        try {
            result = f((...what) => said.push(...what));
        } catch (error) {
            result = `threw ${error.message}`;
        }
        seen.push({name, said: JSON.stringify(said), result});
    };
    const node = (bad, has, say) => ({bad, cancel: () => say('cancel'), has: () => has});
    for (const exact of [undefined, [], [{ok: false}], [{ok: false}, {ok: true}]]) {
        call('branches', (say) => branches({exact}, say));
    }
    for (const current of [null, node(false), node(true)]) {
        call('field', (say) => field({disabled: false}, {current}, say));
        call('field', (say) => field({disabled: true}, {current}, say));
    }
    for (const has of [null, false, true]) {
        call('escape', (say) => escape({state: 'x'}, {current: has === null ? null : node(false, has, say)}, () => say('close')));
    }
    for (const draft of [{}, {exact: []}, {voice: {in: false}}, {voice: {in: true}}]) {
        call('chain', (say) => chain({list: [7]}, draft, (list) => say(list)));
    }
    for (const step of ['idle', 'fetching', 'handing']) {
        call('label', () => label({step}, '1.0', '2.0'));
        call('label', () => label({step}, '', '2.0'));
    }

    return seen;
}

try {
    const [plain, small] = await Promise.all([build('plain.js', false), build('small.js', true)]);
    assert.ok(small.code.length < plain.code.length / 2, 'the minified build is not minified');
    const want = run(plain.fixture);
    assert.ok(want.length > 20 && !want.some(({result}) => String(result).startsWith('threw')), 'the fixture itself fails');
    assert.deepEqual(run(small.fixture), want);
    console.log(`check-minify: ${want.length} calls do the same minified, with webpack ${webpack.version}`);
} catch (error) {
    console.error(`check-minify: ${error.message}`);
    process.exitCode = 1;
} finally {
    rmSync(out, {recursive: true, force: true});
}
