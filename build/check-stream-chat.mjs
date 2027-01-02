// The chat of a stream in the panel (webapp/src/streamChatLogic.ts, streamChat.ts and the emoji of
// its messages in emoji.ts), against the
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
const {NO_CHAT, CHAT_KEPT, CHAT_MOST, CHAT_PAGE, chatEvent, chatHandle, follows, isGone, nothingMeanwhile, reactedOf, reactedWords, tooLong, withPage, withPost, withoutPost} = logic;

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

await check('nothing further up stays when all of the chat was asked for', () => {
    const latest = Array.from({length: CHAT_PAGE}, (_, i) => post(`p${i}`, 'x', 100 + i));
    const held = withPost(read(latest), post('old', 'deleted long since', 1));
    assert.equal(withPage(held, page(latest), nothingMeanwhile()).posts.length, CHAT_PAGE + 1);
    assert.equal(withPage(held, page(latest), nothingMeanwhile(), true).posts.length, CHAT_PAGE);
    const told = {told: new Set(['old']), deleted: new Set()};
    assert.equal(withPage(held, page(latest), told, true).posts.length, CHAT_PAGE + 1);
});

await check('a message that only left the page is not called deleted', () => {
    const latest = Array.from({length: CHAT_PAGE}, (_, i) => post(`p${i}`, 'x', 100 + i));
    const old = post('old', 'helo', 1);
    let chat = withPost(read(latest), old);
    assert.equal(isGone(chat, old, false), false);
    chat = withPage(chat, page(latest), nothingMeanwhile(), true);
    assert.equal(isGone(chat, old, false), false, 'it may still be there');
    assert.equal(isGone(chat, old, true), true, 'unless it was told');
    chat = withoutPost(chat, 'p7');
    assert.equal(isGone(chat, latest[7], false), true);
    assert.equal(isGone(chat, old, false), false, 'one less is no smaller chat');
    chat = withPage(chat, page(latest.slice(3)), nothingMeanwhile(), true);
    assert.equal(isGone(chat, old, false), true, 'this is all there is');
    for (let at = 0; at <= CHAT_KEPT; at++) {
        chat = withPost(chat, post(`n${at}`, '', 1000 + at));
    }
    assert.equal(isGone(chat, latest[9], false), false, 'cut off here');
    assert.equal(isGone(NO_CHAT, old, false), false, 'nothing is known yet');
    assert.equal(isGone(withPage(chat, page([], {room: 'other'}), nothingMeanwhile()), old, false), true);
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

await check('a message whose deletion was not told of does not stay', async () => {
    const view = show(HANDLE);
    const as = [post('a', 'one', 1)];
    await answer('read', page(as));
    told(post('b', 'came and went', 2));
    beat();
    assert.deepEqual(await answer('read', page(as)), ['read', HANDLE, ''], 'what is here is no longer that answer');
    assert.deepEqual(said(view.chat()), ['one']);
    beat();
    told(post('c', 'while it was asked', 3));
    assert.deepEqual(await answer('read', page(as)), ['read', HANDLE, '"1"']);
    assert.deepEqual(said(view.chat()), ['one', 'while it was asked']);
    beat();
    assert.deepEqual(await answer('read', page(as)), ['read', HANDLE, '']);
    assert.deepEqual(said(view.chat()), ['one']);
    for (const change of [
        ['edit', () => held.editInChat('a', 'two'), post('a', 'two', 1, {update_at: 5})],
        ['react', () => held.reactInChat('a', 'tada', true), post('a', 'two', 1, {update_at: 6})],
        ['send', () => held.sayInChat('three', 1000), post('d', 'three', 7)],
        ['delete', () => held.deleteInChat('a'), {deleted: 'a'}],
    ]) {
        change[1]();
        await answer(change[0], change[2]);
        beat();
        assert.deepEqual(await answer('read', page(as)), ['read', HANDLE, ''], change[0]);
    }
    for (const away of [() => held.streamChatReconnected(), () => world.pageListeners.forEach((listener) => listener())]) {
        away();
        assert.deepEqual(await answer('read', page(as)), ['read', HANDLE, '']);
    }
    held.streamChatReconnected();
    await answer('read', new ClipRequestError(0, 'network'));
    beat();
    assert.deepEqual(await answer('read', page(as)), ['read', HANDLE, ''], 'made up for, once there is an answer');
    view.hide();
});

await check('an answer that was late brings no deleted message back', async () => {
    const view = show(HANDLE);
    await answer('read', page([post('a', 'one', 1)]));
    held.reactInChat('a', 'tada', true);
    const late = world.asked.shift();
    heard({deleted: 'a'});
    assert.equal(held.wasDeleted('a'), true);
    beat();
    await answer('read', page([]));
    late.resolve(post('a', 'one', 1, {update_at: 5}));
    await settle();
    assert.equal(view.chat().posts.length, 0);
    view.hide();
    assert.equal(held.wasDeleted('a'), false, 'nothing of it is kept');
});

await check('what was being written goes with the chat it was for', async () => {
    let view = show(HANDLE);
    await answer('read', page([], {room: ''}));
    held.keepDraft(HANDLE, 'the first');
    assert.equal(held.draftIsOld(HANDLE, view.chat()), false);
    told(post('a', 'hi', 1));
    await answer('read', page([post('a', 'hi', 1)]));
    assert.equal(held.draftIsOld(HANDLE, view.chat()), false, 'somebody else was first');
    held.keepDraft(HANDLE, 'my secret');
    view.hide();
    view = show(HANDLE);
    assert.equal(held.draftIsOld(HANDLE, view.chat()), false, 'not known yet');
    held.keepDraft(HANDLE, 'my secret is');
    await answer('read', page([], {room: 'next'}));
    assert.equal(held.draftIsOld(HANDLE, view.chat()), true);
    held.keepDraft(HANDLE, '');
    assert.deepEqual([held.draftIsOld(HANDLE, view.chat()), held.draftOf(HANDLE)], [false, '']);
    view.hide();
});

await check('what was being written goes with the stream it was for', async () => {
    const [a, b] = [{handle: 'a', streamStart: '1'}, {handle: 'b', streamStart: '1'}];
    const [again, next] = [{...a, streamStart: '2'}, {...a, streamStart: '3'}];
    const MINUTE = 60000;
    let now = Date.now();
    const look = (streams, minutes = 0) => held.chatStreams(streams, now += minutes * MINUTE);
    const drafts = () => [held.draftOf('a'), held.draftOf('b'), held.draftFor()];
    look([a, b]);
    held.keepDraft('a', 'for a');
    held.keepDraft('b', 'for b');
    assert.deepEqual(drafts(), ['for a', 'for b', 'b'], 'each stream has its own');
    look([a]);
    look([a], 2);
    assert.deepEqual(drafts(), ['for a', 'for b', 'b'], 'as long as the server keeps its chat');
    look([a], 2);
    assert.deepEqual(drafts(), ['for a', '', '']);
    look([again]);
    assert.equal(held.draftOf('a'), 'for a', 'only its connection was lost');
    look([], 60);
    look([again]);
    assert.equal(held.draftOf('a'), 'for a', 'a panel that is shown again has not heard of its streams yet');
    look([]);
    look([again], 1);
    look([]);
    held.chatPanelShown();
    look([], 60);
    look([again]);
    assert.equal(held.draftOf('a'), 'for a', 'nor whether one that was missing before is back');
    look([next], 60);
    assert.equal(held.draftOf('a'), '', 'another stream of the same streamer, in whose chat nobody wrote');

    // Where somebody had written, the chat tells them apart.
    const view = show('a');
    await answer('read', page([post('x')]));
    held.keepDraft('a', 'for a');
    look([a], 60);
    assert.equal(held.draftOf('a'), 'for a');
    view.hide();
    look([]);
    look([], 4);
    assert.equal(held.draftOf('a'), '');
});

await check('nothing for the last chat goes into the next one', async () => {
    const waits = (view) => view.chat().waiting.map(({message, error}) => [message, error !== '']);
    const refuse = () => answer('send', new ClipRequestError(0, 'network'));
    held.chatStreams([{handle: HANDLE, streamStart: '1'}], 1);
    let view = show(HANDLE);
    await answer('read', page([post('a')]));
    held.sayInChat('yesterday', 1000);
    await refuse();
    held.keepDraft(HANDLE, 'my words');
    view.hide();

    // Until it has been read, nobody knows which chat it is.
    view = show(HANDLE);
    assert.equal(held.isUnsure(HANDLE), true);
    held.settleWaiting(view.chat().waiting[0].key, true);
    assert.deepEqual(waits(view), [['yesterday', true]]);
    await answer('read', page([post('a')]));
    assert.equal(held.isUnsure(HANDLE), false);
    assert.equal(world.asked.length, 0);

    // The page slept, and the next stream is on.
    held.streamChatReconnected();
    await answer('read', page([post('n')], {room: 'next'}));
    assert.deepEqual(waits(view), []);

    // The same as an event, while the message that began the chat is on its way.
    held.sayInChat('refused', 1001);
    await refuse();
    held.sayInChat('the first', 1002);
    heard({post: JSON.stringify(post('m', 'hi'))}, HANDLE, 'third');
    assert.deepEqual(waits(view), [['the first', false]]);
    await answer('send', post('o', 'the first', 30));
    await answer('read', page([post('m', 'hi')], {room: 'third'}));
    assert.deepEqual([waits(view), said(view.chat())], [[], ['hi', 'the first']]);

    // Nobody had written, and its stream began anew after a while.
    held.forgetStreamChat();
    view.hide();
    held.chatStreams([{handle: HANDLE, streamStart: '1'}], 1);
    view = show(HANDLE);
    await answer('read', page([], {room: ''}));
    held.sayInChat('into nowhere', 1003);
    await refuse();
    held.chatStreams([{handle: HANDLE, streamStart: '2'}], 3600000);
    assert.deepEqual(waits(view), []);
    view.hide();
});

await check('what a message was being changed to is there until the server has it', async () => {
    held.chatStreams([{handle: HANDLE, streamStart: '1'}], 1);
    let view = show(HANDLE);
    await answer('read', page([post('a', 'one', 1), post('b', 'two', 2)]));
    held.keepChange(HANDLE, 'a', 'one m');
    view.hide();
    view = show(HANDLE);
    await answer('read', page([post('a', 'one', 1), post('b', 'two', 2)]));
    assert.deepEqual([held.changeOf(HANDLE, 'a'), held.changeOf(HANDLE, 'b')], ['one m', null], 'a thread was over the panel');

    const [first, second] = [held.editInChat('a', 'one more'), held.editInChat('b', 'two more')];
    assert.deepEqual([held.isChanging('a'), held.changeOf(HANDLE, 'a')], [true, 'one more']);
    const refused = assert.rejects(first);
    await answer('edit', new ClipRequestError(0, 'network'));
    await refused;
    await answer('edit', post('b', 'two more', 2, {update_at: 9}));
    await second;
    assert.deepEqual([held.isChanging('a'), held.changeOf(HANDLE, 'a'), held.changeOf(HANDLE, 'b')], [false, 'one more', null]);
    assert.deepEqual(said(view.chat()), ['one', 'two more']);
    held.keepChange(HANDLE, 'a', null);

    // Opened again while it was on its way, and changed further.
    const third = held.editInChat('a', 'one mor');
    held.keepChange(HANDLE, 'a', 'one more!');
    await answer('edit', post('a', 'one mor', 1, {update_at: 10}));
    await third;
    assert.equal(held.changeOf(HANDLE, 'a'), 'one more!');
    held.streamChatReconnected();
    await answer('read', page([], {room: 'next'}));
    assert.equal(held.changeOf(HANDLE, 'a'), null);
    view.hide();
});

await check('what was thought better of does not come back with a change', async () => {
    held.chatStreams([{handle: HANDLE, streamStart: '1'}], 1);
    const view = show(HANDLE);
    await answer('read', page([post('a', 'one', 1)]));
    const first = held.editInChat('a', 'one more');
    held.keepChange(HANDLE, 'a', 'one more secret');
    held.endChange(HANDLE, 'a');
    assert.equal(held.changeOf(HANDLE, 'a'), 'one more', 'it may still be refused');
    await answer('edit', post('a', 'one more', 1, {update_at: 9}));
    await first;
    assert.equal(held.changeOf(HANDLE, 'a'), null);
    held.keepChange(HANDLE, 'a', 'one more secret');
    held.endChange(HANDLE, 'a');
    assert.equal(held.changeOf(HANDLE, 'a'), null);
    view.hide();
});

await check('a change of a message that is gone by then waits as a message of its own', async () => {
    held.chatStreams([{handle: HANDLE, streamStart: '1'}], 1);
    const view = show(HANDLE);
    await answer('read', page([post('a', 'one', 1), post('b', 'two', 2)]));
    const first = assert.rejects(held.editInChat('a', 'a long correction'));
    assert.equal(held.changeAlone('a', 1000), false, 'the message is still there');

    // Nobody told that it was deleted, but for the refusal.
    await answer('edit', new ClipRequestError(404, 'gone', 'That message is no longer there.'));
    await first;
    assert.deepEqual([said(view.chat()), held.wasDeleted('a')], [['two'], true]);
    assert.equal(held.changeAlone('a', 1000), true);
    assert.equal(held.changeAlone('a', 1000), false, 'once');
    assert.equal(held.changeOf(HANDLE, 'a'), null);
    const [one] = view.chat().waiting;
    assert.deepEqual([one.message, one.error !== ''], ['a long correction', true]);
    held.settleWaiting(one.key, true);
    await answer('send', post('c', 'a long correction', 3));
    assert.deepEqual([said(view.chat()), view.chat().waiting], [['two', 'a long correction'], []]);

    // The same when it is deleted after the refusal, but not while it is open, where its words are in the
    // text field, nor when it was deleted from here.
    const waits = () => view.chat().waiting.map((each) => each.message);
    held.keepChange(HANDLE, 'b', 'two more');
    held.openedInChat('b');
    heard({deleted: 'b'});
    assert.deepEqual([said(view.chat()), waits(), held.changeOf(HANDLE, 'b')], [['a long correction'], [], 'two more']);
    held.openedInChat('');
    heard({post: JSON.stringify(post('d', 'three', 4))});
    held.keepChange(HANDLE, 'd', 'three more');
    heard({deleted: 'd'});
    assert.deepEqual([waits(), held.changeOf(HANDLE, 'd')], [['three more'], null]);
    held.settleWaiting(view.chat().waiting[0].key, false);
    held.keepChange(HANDLE, 'c', 'longer still');
    const failed = assert.rejects(held.deleteInChat('c'));
    await answer('delete', new ClipRequestError(0, 'network'));
    await failed;
    assert.equal(held.changeOf(HANDLE, 'c'), 'longer still');
    const last = held.deleteInChat('c');
    heard({deleted: 'c'});
    await answer('delete', {deleted: 'c'});
    await last;
    assert.deepEqual([said(view.chat()), waits(), held.changeOf(HANDLE, 'c')], [[], [], null]);
    view.hide();
});

await check('a message without an answer waits for its writer to come back', async () => {
    const waits = (view) => view.chat().waiting.map(({message, error}) => [message, error !== '']);
    held.chatStreams([{handle: HANDLE, streamStart: '1'}], 1);
    let view = show(HANDLE);
    await answer('read', page([post('a')]));
    held.sayInChat('one', 1000);
    held.sayInChat('two', 1001);
    held.sayInChat('three', 1002);
    view.hide();
    await answer('send', new ClipRequestError(0, 'network'));
    await answer('send', post('b', 'two', 20));
    view = show(HANDLE);
    assert.deepEqual(waits(view), [['one', true], ['three', false]]);
    await answer('send', new ClipRequestError(0, 'network'));
    await answer('read', page([post('a'), post('b', 'two', 20)]));
    assert.deepEqual(waits(view), [['one', true], ['three', true]]);
    view.hide();

    view = show(HANDLE);
    await answer('read', page([post('n')], {room: 'next'}));
    assert.deepEqual(waits(view), [], 'not in the chat of another stream');
    held.sayInChat('four', 1003);
    await answer('send', new ClipRequestError(0, 'network'));
    view.hide();
    held.chatStreams([], 2);
    held.chatStreams([], 300000);
    view = show(HANDLE);
    assert.deepEqual(waits(view), [], 'nor once the stream is over');
    await answer('read', page([]));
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

await check('a chat that is deleted every day takes nothing of what its readers were writing', async () => {
    const DAILY = fixture('stream-chat-daily');
    const over = fixture('event-stream-chat-over');
    const of = DAILY.handle;
    const waits = (view) => view.chat().waiting.map(({message, error}) => [message, error !== '']);
    for (const how of ['told', 'read']) {
        const view = show(of);
        await answer('read', DAILY);
        assert.deepEqual([view.chat().clears, view.chat().room, view.chat().posts.length], [DAILY.clears, over.deleted, DAILY.posts.length]);
        held.keepDraft(of, 'half a sent');
        held.sayInChat('refused', 1000);
        await answer('send', new ClipRequestError(0, 'network'));

        // One change was refused before, and one is on its way.
        const [{id}] = DAILY.posts;
        const change = held.editInChat(id, 'better words').catch(() => '');
        await answer('edit', new ClipRequestError(0, 'network'));
        await change;
        const late = held.editInChat('of a page before', 'later').catch(() => '');

        const next = {...DAILY, room: '', posts: [], clears: DAILY.clears + 86400000};
        if (how === 'told') {
            held.streamChatHeard(over);
            assert.deepEqual([view.chat().loaded, view.chat().room, said(view.chat()), view.chat().clears], [true, '', [], over.clears]);
        } else {
            beat();
        }
        await answer('edit', new ClipRequestError(404, 'gone', 'That message is gone.'));
        await late;
        assert.deepEqual(await answer('read', next), ['read', of, how === 'told' ? '' : '"1"']);
        assert.deepEqual([said(view.chat()), view.chat().clears, waits(view)], [[], next.clears, [['refused', true], ['better words', true], ['later', true]]]);
        assert.equal(isGone(view.chat(), DAILY.posts[0], false), true);
        assert.deepEqual([held.draftOf(of), held.draftIsOld(of, view.chat())], ['half a sent', false]);

        // And once somebody has written in the next one.
        held.streamChatHeard({handle: of, room: 'next', post: JSON.stringify(post('n', 'good morning', 20))});
        assert.deepEqual([said(view.chat()), held.draftIsOld(of, view.chat()), waits(view).length], [['good morning'], false, 3]);
        await answer('read', {...next, room: 'next', posts: [post('n', 'good morning', 20)]});
        view.hide();
        assert.equal(held.draftOf(of), 'half a sent');
        held.forgetStreamChat();
    }
    assert.equal(withPage(NO_CHAT, {...DAILY, clears: 'x'}, nothingMeanwhile()).clears, 0);
    assert.equal(withPage(NO_CHAT, PAGE, nothingMeanwhile()).clears, 0);
});

await check('a chat whose day is over stays away, and the next one stays', async () => {
    const DAILY = fixture('stream-chat-daily');
    const over = fixture('event-stream-chat-over');
    const of = DAILY.handle;
    const next = {...DAILY, room: '', posts: [], clears: over.clears};
    const today = {...next, room: 'next', posts: [post('n', 'good morning', 20)]};
    const old = {handle: of, room: over.deleted, post: JSON.stringify(post('o', 'yesterday', 9))};
    const state = (view) => [view.chat().room, said(view.chat()), held.draftOf(of), held.draftIsOld(of, view.chat())];

    // It was switched on while the page was there: nothing but the event says so.
    let view = show(of);
    await answer('read', {...DAILY, clears: undefined});
    held.keepDraft(of, 'half a sent');
    held.sayInChat('refused', 1000);
    await answer('send', new ClipRequestError(0, 'network'));
    held.streamChatHeard(over);
    assert.deepEqual([...state(view), view.chat().clears, view.chat().waiting.length], ['', [], 'half a sent', false, over.clears, 1]);
    await answer('read', next);
    assert.deepEqual([...state(view), view.chat().waiting.length], ['', [], 'half a sent', false, 1]);

    // And off again, before anybody wrote.
    beat();
    await answer('read', {...next, clears: undefined});
    assert.deepEqual(state(view), ['', [], 'half a sent', false]);
    view.hide();
    held.forgetStreamChat();

    // What was asked before comes after it: a read, a reaction, a change, a message and an event.
    view = show(of);
    await answer('read', DAILY);
    beat();
    void held.reactInChat(DAILY.posts[0].id, 'tada', true);
    const change = held.editInChat(DAILY.posts[0].id, 'changed');
    held.sayInChat('across', 1000);
    held.streamChatHeard(over);
    held.streamChatHeard(old);
    await answer('read', DAILY);
    await answer('react', {...DAILY.posts[0], update_at: DAILY.posts[0].update_at + 1});
    await answer('edit', {...DAILY.posts[0], message: 'changed', update_at: DAILY.posts[0].update_at + 2});
    await change;
    assert.deepEqual(state(view), ['', [], '', false]);
    const [, , , key] = world.asked[0].what;
    const mine = post('m', 'across', 21, {pending_post_id: key});
    await answer('send', mine);
    assert.deepEqual(await answer('read', {...today, posts: [mine]}), ['read', of, '']);
    await answer('read', {...today, posts: [mine]});
    assert.deepEqual([...state(view), view.chat().waiting.length], ['next', ['across'], '', false, 0]);

    // A read that was asked before somebody began a chat knows nothing of it.
    held.keepDraft(of, 'half a sent');
    held.streamChatHeard({handle: of, room: '', deleted: 'next', clears: over.clears});
    beat();
    held.streamChatHeard({handle: of, room: 'third', post: JSON.stringify(post('t', 'first', 22))});
    await answer('read', {...next, clears: undefined});
    assert.deepEqual(state(view), ['third', ['first'], 'half a sent', false]);
    const third = {...today, room: 'third', posts: [post('t', 'first', 22)]};
    assert.deepEqual(await answer('read', third), ['read', of, '']);
    held.keepDraft(of, '');

    // The word that it is over may come after the first message of the next one.
    held.streamChatHeard(over);
    held.streamChatHeard(old);
    assert.deepEqual(state(view), ['third', ['first'], '', false]);
    await answer('read', null);
    view.hide();
    held.forgetStreamChat();

    // Between the hour and the server's next look nobody has been told that the day is over, and
    // once somebody has begun the next chat nobody is. What I write then begins it, and is a
    // message like any other, also when I am at it already.
    for (const before of [DAILY, next]) {
        for (const first of ['answer', 'event']) {
            view = show(of);
            await answer('read', before);
            held.sayInChat('first', 1000);
            const [, , , mykey] = world.asked[0].what;
            const mine1 = post('f', 'first', 30, {user_id: 'me', pending_post_id: mykey});
            const tell = (one) => held.streamChatHeard({handle: of, room: 'today', post: JSON.stringify(one)});
            if (first === 'event') {
                tell(mine1);
            }
            await answer('send', mine1);
            held.openedInChat('f');
            if (first === 'answer') {
                tell(mine1);
            }
            held.openedInChat('');
            while (world.asked.length > 0) {
                await answer('read', {...today, room: 'today', posts: [mine1]});
            }
            assert.deepEqual([said(view.chat()), held.wasDeleted('f'), view.chat().waiting.length], [['first'], false, 0]);
            tell({...mine1, message: 'changed', update_at: 31});
            assert.deepEqual(said(view.chat()), ['changed']);
            const mine2 = held.editInChat('f', 'by me');
            await answer('edit', {...mine1, message: 'by me', update_at: 32});
            await mine2;
            assert.deepEqual(said(view.chat()), ['by me']);
            view.hide();
            held.forgetStreamChat();
        }
    }

    // A message that began its chat, and whose answer, or that to a reaction, comes when that one is over.
    view = show(of);
    await answer('read', next);
    held.sayInChat('good night', 1000);
    const late = post('l', 'good night', 30, {user_id: 'me', pending_post_id: world.asked[0].what[3]});
    held.streamChatHeard({handle: of, room: 'brief', post: JSON.stringify(late)});
    held.streamChatHeard({handle: of, room: '', deleted: 'brief', clears: over.clears});
    assert.deepEqual(said(view.chat()), []);
    await answer('send', late);
    assert.deepEqual([said(view.chat()), view.chat().waiting.length], [[], 0]);
    while (world.asked.length > 0) {
        await answer('read', next);
    }
    assert.deepEqual(said(view.chat()), []);
    view.hide();
    held.forgetStreamChat();

    // And what was told of before anything could be read.
    view = show(of);
    held.streamChatHeard(old);
    held.streamChatHeard(over);
    assert.deepEqual(said(view.chat()), []);
    held.streamChatHeard({handle: of, room: 'next', post: JSON.stringify(today.posts[0])});
    assert.deepEqual(said(view.chat()), ['good morning']);
    while (world.asked.length > 0) {
        await answer('read', today);
    }
    assert.deepEqual(said(view.chat()), ['good morning']);
    view.hide();
    held.forgetStreamChat();

    // The channel's stream can begin anew in the quiet after it. It is the same channel.
    for (const hidden of [false, true]) {
        view = show(of);
        await answer('read', DAILY);
        held.keepDraft(of, 'half a sent');
        let now = Date.now();
        held.chatStreams([{handle: of, streamStart: '1'}], now);
        held.streamChatHeard(over);
        await answer('read', next);
        if (hidden) {
            view.hide();
        }
        held.chatStreams([{handle: of, streamStart: '2'}], now += 3600000);
        assert.equal(held.draftOf(of), 'half a sent');
        if (!hidden) {
            view.hide();
        }
        held.forgetStreamChat();
    }

    // A message that was only opened is gone too, though many new ones came without a word.
    view = show(of);
    await answer('read', DAILY);
    held.openedInChat(DAILY.posts[0].id);
    held.streamChatReconnected();
    await answer('read', {...today, posts: Array.from({length: CHAT_PAGE}, (_, i) => post(`n${i}`, 'hi', DAILY.posts[0].create_at + 1 + i))});
    assert.equal(isGone(view.chat(), DAILY.posts[0], held.wasDeleted(DAILY.posts[0].id)), true);
    held.openedInChat('');
    view.hide();
    held.forgetStreamChat();
});

await check('a chat that is folded and shown again takes the answer that was on its way', async () => {
    let view = show(HANDLE);
    await answer('read', page([post('a', 'one', 1)]));
    beat();
    view.hide();
    view = show(HANDLE);
    await answer('read', page([post('a', 'one', 1)]));
    assert.deepEqual([view.chat().loaded, said(view.chat())], [true, ['one']]);
    await answer('read', null);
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

    // The server may have stopped telling meanwhile, so the next read is a whole one.
    beat();
    assert.equal(world.asked.at(-1).what[2], '');
    await answer('read', {value: PAGE, tag: 'again'});
    view.hide();
    assert.equal(world.asked.length, 0);
});

// ---- The emoji in its messages (emoji.ts) ----

const waits = [];
Object.assign(world, {named: [], kept: []});
window.setTimeout = (run, ms) => waits.push({run, ms});
const pass = async () => {
    for (const {run} of waits.splice(0)) {
        run();
    }
    await settle();
};
const EMOJI_STAND_INS = {
    './client': dataURL('export const fetchEmojiNamed = async (names) => { const world = globalThis.mattyChatWorld; world.named.push(names); if (world.broken) { throw new Error(); } return names.map((name) => ({name})); };'),
    './mattermost': dataURL('export const emoticonProvider = () => undefined; export const recentEmojiNames = () => []; export const keepEmoji = (found) => globalThis.mattyChatWorld.kept.push(...found);'),
    './soundLogic': dataURL('export const SUGGESTED_EMOJI = [];'),
};
const {wantEmojiIn} = await import(dataURL(transpiled('emoji.ts').replace(/from '([^']*)'/g, (_, path) => {
    assert.ok(path in EMOJI_STAND_INS, `emoji.ts imports ${path}, and there is no stand-in for it`);

    return `from '${EMOJI_STAND_INS[path]}'`;
})));

await check('the emoji of all messages are asked for together, and a few of each', async () => {
    wantEmojiIn(['hello :parrot: and :parrot:', 'no name here: 10:30']);
    wantEmojiIn([':blob_wave::parrot:']);
    assert.equal(world.named.length, 0);
    await pass();
    assert.deepEqual(world.named, [['parrot', 'blob_wave']]);
    assert.deepEqual(world.kept, [{name: 'parrot'}, {name: 'blob_wave'}]);
    wantEmojiIn([':parrot:']);
    await pass();
    await pass();
    assert.equal(world.named.length, 1, 'no name twice');

    // Two hundred messages of a thousand names each.
    world.named.length = 0;
    for (let i = 0; i < 200; i++) {
        wantEmojiIn([Array.from({length: 1000}, (_, n) => `:m${i}_${n}:`).join('')]);
    }
    for (let i = 0; i < 20; i++) {
        await pass();
    }
    assert.deepEqual(world.named.map((names) => names.length), Array(10).fill(200));
    assert.ok(waits.every(({ms}) => ms > 0));
});

await check('a name is found however it is written, and one that could not be asked for is asked for again', async () => {
    world.named.length = 0;
    wantEmojiIn([':PartyCat:'.repeat(30) + ':kek:']);
    await pass();
    await pass();
    assert.deepEqual(world.named, [['partycat', 'kek']]);

    world.broken = true;
    wantEmojiIn([':villalogo:']);
    await pass();
    await pass();
    world.broken = false;
    wantEmojiIn([':villalogo:', ':kek:']);
    await pass();
    assert.deepEqual(world.named.slice(1), [['villalogo'], ['villalogo']]);
});

console.log(`The stream chat: ${checks} checks passed.`);
