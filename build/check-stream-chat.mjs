// The chat of a stream in the panel (webapp/src/streamChatLogic.ts and streamChat.ts), against the
// contract's own answers: what a read, an event and the reader's own message do to the list,
// whichever comes first, and what is asked of the server. Run as written, with the server, the
// page and React played from here.
//
//   node build/check-stream-chat.mjs

import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';

import * as ts from './typescript.mjs';

let checks = 0;
async function check(name, body) {
    try {
        await body();
        checks++;
    } catch (error) {
        console.error(`FAILED: ${name}`);
        throw error;
    }
}

const dataURL = (source) => `data:text/javascript;base64,${Buffer.from(source).toString('base64')}`;
const transpiled = (file) => ts.transpileModule(readFileSync(new URL(`../webapp/src/${file}`, import.meta.url), 'utf8'), {
    compilerOptions: {module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022},
    fileName: file,
}).outputText;
const fixture = (name) => JSON.parse(readFileSync(new URL(`../contract/fixtures/${name}.json`, import.meta.url), 'utf8'));

const LOGIC = dataURL(transpiled('streamChatLogic.ts'));
const logic = await import(LOGIC);
const {NO_CHAT, CHAT_KEPT, CHAT_MOST, CHAT_PAGE, chatEvent, chatHandle, follows, nothingMeanwhile, reactedOf, reactedWords, tooLong, withPage, withPost, withoutPost} = logic;

const PAGE = fixture('stream-chat');
const {handle: HANDLE, room: ROOM} = PAGE;
const post = (id, message = 'hi', at = 10, more = {}) => ({
    id, message, create_at: at, update_at: at, edit_at: 0, user_id: 'u-dave', username: 'dave', who: 'Dave', metadata: {}, ...more,
});
const said = (chat) => chat.posts.map((one) => one.message);
const page = (posts, more = {}) => ({handle: HANDLE, room: ROOM, moderate: false, posts, ...more});
const read = (posts, chat = NO_CHAT, meanwhile = nothingMeanwhile()) => withPage(chat, page(posts), meanwhile);

await check("the contract's own answer and event are read", () => {
    const chat = withPage(NO_CHAT, PAGE, nothingMeanwhile());
    assert.equal(chat.posts.length, PAGE.posts.length);
    assert.equal(chat.loaded, true);
    const event = chatEvent(fixture('event-stream-chat'));
    assert.equal(event.handle, HANDLE);
    assert.equal(event.room, ROOM);
    assert.ok(event.post.id);
    const reacted = PAGE.posts.flatMap((one) => reactedOf(one, 'nobody'));
    assert.ok(reacted.length > 0 && reacted.every((one) => one.name && one.people.length && !one.mine));
});

await check('a later look at a message wins, whichever way it came', () => {
    let chat = read([post('a', 'one', 1), post('b', 'two', 2)]);
    chat = withPost(chat, post('a', 'changed', 1, {update_at: 9}));
    assert.deepEqual(said(chat), ['changed', 'two']);
    assert.equal(withPost(chat, post('a', 'one', 1)), chat);
    assert.deepEqual(said(read([post('a', 'one', 1), post('b', 'two', 2)], chat)), ['changed', 'two']);
});

await check('a read has the last word about what is gone, but for what came meanwhile', () => {
    const chat = read([post('a', 'one', 1), post('b', 'two', 2), post('c', 'three', 3)]);
    const meanwhile = {told: new Set(['c']), deleted: new Set(['b'])};
    assert.deepEqual(said(read([post('b', 'two', 2)], chat, meanwhile)), ['three']);
});

await check('further up stays when the server hands over the latest only', () => {
    const many = Array.from({length: CHAT_PAGE + 20}, (_, at) => post(`p${at}`, String(at), 100 + at));
    let chat = read(many.slice(0, CHAT_PAGE));
    chat = read(many.slice(20), chat);
    assert.equal(chat.posts.length, CHAT_PAGE + 20);
    for (let at = CHAT_PAGE + 20; at <= CHAT_KEPT; at++) {
        chat = withPost(chat, post(`p${at}`, String(at), 100 + at));
    }
    assert.equal(chat.posts.length, CHAT_KEPT);
    assert.equal(said(chat)[0], '1');
});

await check('another room is another chat', () => {
    const chat = withPage(read([post('a')]), page([post('n', 'new')], {room: 'other'}), nothingMeanwhile());
    assert.deepEqual([chat.room, said(chat)], ['other', ['new']]);
});

await check('what is not a message is left out', () => {
    for (const odd of [null, 3, [], {}, {id: 'x'}, {...post('x'), message: 1}, {...post('x'), create_at: 'soon'}]) {
        assert.equal(withPost(NO_CHAT, odd), NO_CHAT);
        assert.equal(chatEvent({handle: HANDLE, room: ROOM, post: JSON.stringify(odd)}), null);
    }
    assert.deepEqual(said(read([null, post('a', 'fine'), {id: 4}])), ['fine']);
    for (const odd of [null, undefined, 'x', {}, {handle: HANDLE}, {handle: HANDLE, room: ROOM}, {handle: HANDLE, room: ROOM, post: '{'}]) {
        assert.equal(chatEvent(odd), null);
    }
    assert.equal(withPage(NO_CHAT, {handle: HANDLE}, nothingMeanwhile()).posts.length, 0);
});

await check('reactions, names and lengths', () => {
    const one = post('a', 'hi', 1, {metadata: {reactions: [
        {user_id: 'x', emoji_name: 'tada'}, {user_id: 'me', emoji_name: 'heart'}, {user_id: 'me', emoji_name: 'tada'}, {}, null,
    ]}});
    assert.deepEqual(reactedOf(one, 'me'), [
        {name: 'tada', people: ['x', 'me'], mine: true}, {name: 'heart', people: ['me'], mine: true},
    ]);
    assert.deepEqual(reactedOf(post('b', '', 1, {metadata: undefined}), 'me'), []);
    assert.equal(reactedWords(['Ann']), 'Ann');
    assert.equal(reactedWords(['Ann', 'Ben', 'Cas']), 'Ann, Ben and Cas');
    assert.equal(reactedWords(['a', 'b', 'c', 'd', 'e'], 3), 'a, b and 3 others');
    assert.equal(tooLong('😀'.repeat(CHAT_MOST)), '');
    assert.match(tooLong('x'.repeat(CHAT_MOST + 1)), /4,000 characters\. This one has 4,001\./);
    assert.equal(follows(post('a', '', 1000), post('b', '', 2000)), true);
    assert.equal(follows(post('a', '', 1000), post('b', '', 2000, {user_id: 'other'})), false);
    assert.equal(follows(post('a', '', 1000), post('b', '', 1000 + (6 * 60000))), false);
    assert.equal(follows(undefined, post('b')), false);
});

await check('which stream it is of', () => {
    assert.equal(chatHandle([], 'a', 'a'), '');
    assert.equal(chatHandle(['a', 'b'], 'b', 'a'), 'b');
    assert.equal(chatHandle(['a', 'b'], 'gone', 'b'), 'b');
    assert.equal(chatHandle(['a', 'b'], '', null), 'a');
});

// ---- The chat in hand (streamChat.ts) ----

// The server as each check plays it, a page that can be hidden, and as much of
// React as one component's hook needs.
const world = {asked: [], effects: [], timers: new Map(), pageListeners: new Set(), hidden: false};
globalThis.mattyChatWorld = world;
globalThis.window = {
    setInterval: (tick) => {
        const id = world.timers.size + 1;
        world.timers.set(id, tick);

        return id;
    },
    clearInterval: (id) => world.timers.delete(id),
};
globalThis.document = {
    get visibilityState() {
        return world.hidden ? 'hidden' : 'visible';
    },
    addEventListener: (_, listener) => world.pageListeners.add(listener),
    removeEventListener: (_, listener) => world.pageListeners.delete(listener),
};
const REACT = dataURL(`
const world = globalThis.mattyChatWorld;
export default {useReducer: () => [0, () => world.renders++], useEffect: (effect) => world.effects.push(effect)};
`);
const CLIENT = dataURL(`
const world = globalThis.mattyChatWorld;
const call = (...what) => new Promise((resolve, reject) => world.asked.push({what, resolve, reject}));
export class ClipRequestError extends Error { constructor(status, code, serverText = '') { super(serverText); Object.assign(this, {status, code, serverText}); } }
export const fetchStreamChat = (...of) => call('read', ...of);
export const sendStreamChat = (...of) => call('send', ...of);
export const editStreamChat = (...of) => call('edit', ...of);
export const deleteStreamChat = (...of) => call('delete', ...of);
export const reactStreamChat = (...of) => call('react', ...of);
`);
const STAND_INS = {react: REACT, './client': CLIENT, './manifest': dataURL("export const PLUGIN_ID = 'ceo.villa.matty';"), './streamChatLogic': LOGIC};
const wired = transpiled('streamChat.ts').replace(/from '([^']*)'/g, (_, path) => {
    assert.ok(path in STAND_INS, `streamChat.ts imports ${path}, and there is no stand-in for it`);

    return `from '${STAND_INS[path]}'`;
});
const held = await import(dataURL(wired));
const {ClipRequestError} = await import(CLIENT);
const settle = () => new Promise((resolve) => setImmediate(resolve));

const show = (handle) => {
    held.useStreamChat(handle);
    const undo = world.effects.pop()();

    return {chat: () => {
        const chat = held.useStreamChat(handle);
        world.effects.pop();

        return chat;
    }, hide: undo || (() => {})};
};
const answer = async (what, value, tag = '"1"') => {
    const call = world.asked.shift();
    assert.ok(call, `nothing was asked, and ${what} was expected`);
    assert.equal(call.what[0], what);
    if (value instanceof Error) {
        call.reject(value);
    } else {
        call.resolve(what === 'read' && value !== null ? {value, tag} : value);
    }
    await settle();

    return call.what;
};
const beat = () => [...world.timers.values()].forEach((tick) => tick());
const heard = (more, handle = HANDLE, room = ROOM) => held.streamChatHeard({handle, room, ...more});
const told = (one) => heard({post: JSON.stringify(one)});

await check('it is asked while it shows, with the tag in hand, and not otherwise', async () => {
    assert.equal(held.STREAM_CHAT_EVENT, 'custom_ceo.villa.matty_stream_chat');
    const view = show(HANDLE);
    assert.deepEqual(await answer('read', PAGE), ['read', HANDLE, '']);
    assert.equal(view.chat().posts.length, PAGE.posts.length);
    beat();
    assert.deepEqual(await answer('read', null), ['read', HANDLE, '"1"']);
    assert.equal(view.chat().posts.length, PAGE.posts.length);
    world.hidden = true;
    beat();
    assert.equal(world.asked.length, 0);
    world.hidden = false;
    world.pageListeners.forEach((listener) => listener());
    await answer('read', null);
    view.hide();
    assert.equal(world.timers.size + world.pageListeners.size, 0);
    told(post('c'));
    held.streamChatReconnected();
    assert.equal(world.asked.length, 0);
    assert.equal(view.chat().posts.length, 0);
});

await check("the reader's own message is there once, with the event before the answer or after", async () => {
    for (const first of ['event', 'answer']) {
        const view = show(HANDLE);
        await answer('read', page([]));
        held.sayInChat('Good evening', 1000);
        assert.deepEqual(view.chat().waiting.map((one) => one.message), ['Good evening']);
        const [, , message, key] = world.asked[0].what;
        assert.equal(message, 'Good evening');
        assert.ok(key.length <= 64);
        const mine = post('m', message, 20, {pending_post_id: key});
        if (first === 'event') {
            told(mine);
            assert.equal(view.chat().waiting.length, 0);
        }
        await answer('send', mine);
        told(mine);
        assert.deepEqual([said(view.chat()), view.chat().waiting.length], [['Good evening'], 0]);
        view.hide();
    }
});

await check('a refused message says why, and is sent again or given up', async () => {
    const view = show(HANDLE);
    await answer('read', page([]));
    held.sayInChat('one', 1000);
    const refusal = fixture('refusal-not-watching');
    await answer('send', new ClipRequestError(403, refusal.code, refusal.error));
    const [waiting] = view.chat().waiting;
    assert.equal(waiting.error, refusal.error);
    held.settleWaiting(waiting.key, true);
    assert.equal(view.chat().waiting[0].error, '');
    held.settleWaiting(waiting.key, false);
    assert.equal(view.chat().waiting.length, 1, 'one on its way is not given up');
    await answer('send', new ClipRequestError(0, 'network'));
    assert.match(view.chat().waiting[0].error, /did not answer/);
    held.settleWaiting(waiting.key, false);
    assert.equal(view.chat().waiting.length, 0);
    view.hide();
});

await check('what changes while a read is on its way is not lost', async () => {
    const view = show(HANDLE);
    await answer('read', page([post('a', 'one', 1), post('b', 'two', 2)]));
    beat();
    beat();
    told(post('c', 'three', 3));
    heard({deleted: 'a'});
    await answer('read', page([post('a', 'one', 1), post('b', 'two', 2)]));
    assert.deepEqual(said(view.chat()), ['two', 'three']);
    await answer('read', null);
    told(post('x', 'elsewhere', 4));
    held.streamChatHeard({handle: 'other', room: ROOM, deleted: 'b'});
    assert.deepEqual(said(view.chat()), ['two', 'three', 'elsewhere']);
    view.hide();
});

await check('a chat that began, or began again, is read anew', async () => {
    const view = show(HANDLE);
    await answer('read', page([], {room: ''}));
    told(post('a', 'first', 1));
    assert.deepEqual(said(view.chat()), ['first']);
    assert.deepEqual(await answer('read', page([post('a', 'first', 1)])), ['read', HANDLE, '']);
    heard({post: JSON.stringify(post('n', 'new', 2))}, HANDLE, 'next');
    assert.deepEqual(said(view.chat()), ['new']);
    await answer('read', page([post('n', 'new', 2)], {room: 'next'}));
    assert.deepEqual(said(view.chat()), ['new']);
    view.hide();
});

await check('another stream has nothing of the one before, nor its late answers', async () => {
    const view = show(HANDLE);
    await answer('read', PAGE);
    held.keepDraft(HANDLE, 'half a sent');
    held.sayInChat('late', 1000);
    beat();
    view.hide();
    const other = show('other');
    assert.equal(held.draftOf('other'), '');
    assert.equal(held.draftOf(HANDLE), 'half a sent');
    await answer('send', post('m', 'late'));
    await answer('read', PAGE);
    assert.deepEqual([other.chat().loaded, other.chat().posts.length], [false, 0]);
    assert.deepEqual(await answer('read', {...page([post('o', 'other')]), handle: 'other'}), ['read', 'other', '']);
    assert.deepEqual(said(other.chat()), ['other']);
    held.forgetStreamChat();
    assert.equal(held.draftOf(HANDLE), '');
    other.hide();
});

await check('changing, deleting and reacting take the answer, and a failure is the caller\'s to say', async () => {
    const view = show(HANDLE);
    await answer('read', page([post('a', 'one', 1)]));
    const edit = held.editInChat('a', 'two');
    assert.deepEqual(await answer('edit', post('a', 'two', 1, {update_at: 5, edit_at: 5})), ['edit', HANDLE, 'a', 'two']);
    await edit;
    assert.deepEqual(said(view.chat()), ['two']);
    const react = held.reactInChat('a', 'tada', true);
    await answer('react', post('a', 'two', 1, {update_at: 6, metadata: {reactions: [{user_id: 'me', emoji_name: 'tada'}]}}));
    await react;
    assert.equal(reactedOf(view.chat().posts[0], 'me')[0].mine, true);
    const refused = held.deleteInChat('a').catch((reason) => held.chatTrouble(reason));
    await answer('delete', new ClipRequestError(403, 'not_yours', 'That is somebody else’s.'));
    assert.equal(await refused, 'That is somebody else’s.');
    const gone = held.deleteInChat('a');
    await answer('delete', {deleted: 'a'});
    await gone;
    told(post('a', 'two', 1, {update_at: 7}));
    assert.equal(view.chat().posts.length, 0);
    view.hide();
});

await check('a failed read says so only while there is nothing', async () => {
    const view = show(HANDLE);
    await answer('read', new ClipRequestError(503, 'store', 'Mattermost did not answer.'));
    assert.equal(view.chat().problem, 'Mattermost did not answer.');
    beat();
    await answer('read', PAGE);
    beat();
    await answer('read', new ClipRequestError(503, 'store', 'Mattermost did not answer.'));
    assert.deepEqual([view.chat().problem, view.chat().posts.length], ['', PAGE.posts.length]);
    view.hide();
    assert.equal(world.asked.length, 0);
});

console.log(`The stream chat: ${checks} checks passed.`);
