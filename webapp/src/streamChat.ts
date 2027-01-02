import React from 'react';

import {ClipRequestError, deleteStreamChat, editStreamChat, fetchStreamChat, reactStreamChat, sendStreamChat} from './client';
import {PLUGIN_ID} from './manifest';
import {NO_CHAT, chatEvent, nothingMeanwhile, withPage, withPost, withoutPost} from './streamChatLogic';
import type {Chat, Waiting} from './streamChatLogic';
import type {ChatPost} from './types';

// The chat of the stream being watched, while the panel shows it
// (components/StreamChat.tsx). One at a time, held in this window's memory
// only: the server deletes all of it when the stream is over, so nothing here
// may outlive that either. It has no channel the reader is in, so Mattermost's
// own store never hears of it, and everything goes through the plugin.
//
// Asking is also how the server knows that somebody is looking, and only they
// are told what changes: so it is asked as the chat comes into view, every
// thirty seconds while it is there, and when the connection is back.

export const STREAM_CHAT_EVENT = `custom_${PLUGIN_ID}_stream_chat`;

const BEAT_MS = 30000;

type Listener = () => void;

const listeners = new Set<Listener>();

let handle = '';
let chat: Chat = NO_CHAT;
let meanwhile = nothingMeanwhile();

// What was deleted for as long as this chat is in hand, messages and whole chats of this
// stream's: an answer that was on its way for longer does not bring it back.
const gone = new Set<string>();

// How many whole chats the server said are over.
let days = 0;

// Of the last answer, while the chat in hand is that answer and nothing else,
// and '' otherwise. A message can come and go while only its coming is told of.
// With the tag of the answer before it the server would say that nothing has
// changed, and the message would stay on the page.
let tag = '';

// Whether something may have changed that nobody told of: then the next answer
// stands for the whole chat, and not for its latest part alone.
let missed = false;

// A read on its way, and whether another is wanted once it is back.
let asking = false;
let again = false;
let viewers = 0;
let timer = 0;
let sent = 0;

// What is kept of a stream's chat while a thread covers the panel or another
// stream's is shown, and no longer than that chat can be there: what was being
// written, what messages were being changed to, by their ids, and the messages
// without an answer or with a refusal. room is the chat they are for, '' while that
// had no message yet. daily is whether that one is deleted every day, and goes on for
// the same people in the next.
type Kept = {room: string; daily: boolean; text: string; changes: Record<string, string>; waiting: Waiting[]};
const kept = new Map<string, Kept>();

// The streams that were on the panel's screen: when each began, when it was there
// last, and since when it is missing. And the one written to last.
const known = new Map<string, {start: string; seen: number; missing: number}>();
let wroteTo = '';

// As long as the server keeps the chat of a stream that is gone.
const AWAY_MS = 3 * 60 * 1000;

// The last change of each message that is on its way, with its number.
const changing = new Map<string, {number: number; message: string}>();

// The message that is open to be changed, and those that are being deleted from here:
// nobody wants the words of a change to those back.
let opened = '';
const unwanted = new Set<string>();

const shown = (): boolean => viewers > 0 && handle !== '' && (typeof document === 'undefined' || document.visibilityState !== 'hidden');

function set(next: Chat): void {
    if (next !== chat) {
        chat = next;
        listeners.forEach((listener) => listener());
    }
}

const isDaily = (stream: string): boolean => (stream === handle && chat.loaded ? chat.clears > 0 : Boolean(kept.get(stream)?.daily));

function keep(stream: string, change: Partial<Kept>): void {
    const before = kept.get(stream) || {room: '', daily: false, text: '', changes: {}, waiting: []};
    const now = {...before, ...change, room: (stream === handle && chat.room) || before.room, daily: isDaily(stream)};
    if (now.text === '' && now.waiting.length === 0 && Object.keys(now.changes).length === 0) {
        kept.delete(stream);
    } else {
        kept.set(stream, now);
    }
}

// room is the chat that the stream has now. What was refused in the one before it is
// of no use in this one, unless it is the same stream's next day (Chat.clears). The
// text that was being written is the box's own to clear (draftIsOld).
function nowIn(room: string, daily: boolean): void {
    const before = kept.get(handle);
    const last = chat.room || before?.room || '';
    if (last === '' || last === room) {
        return;
    }
    if (daily) {
        // As if each of its messages had been deleted by itself.
        [...Object.keys(before?.changes || {}), opened].filter(Boolean).forEach((id) => {
            gone.add(id);
            if (!changing.has(id)) {
                changeAlone(id, Date.now());
            }
        });

        // What is left is for the chat of today, once no change is on its way any more. The one
        // that is open is the text field's to take over.
        const left = kept.get(handle);
        if (left && Object.keys(left.changes).every((id) => id === opened)) {
            kept.set(handle, {...left, room});
        }

        return;
    }
    if (before) {
        kept.set(handle, {...before, changes: {}, waiting: []});
    }

    // A message that is still on its way may be the one that began this chat.
    chat = {...chat, waiting: chat.loaded ? chat.waiting.filter((one) => one.error === '') : []};
}

// The chat in hand is over while its stream goes on. The next message begins another.
function emptied(clears: number): void {
    nowIn('', clears > 0);
    set({...NO_CHAT, loaded: true, moderate: chat.moderate, clears, waiting: chat.waiting});
}

// Whether what is kept is for a chat of which nobody knows yet if it is still there.
export const isUnsure = (stream: string): boolean => stream === handle && !chat.loaded && Boolean(kept.get(stream)?.room);

// The server's own sentence for a refusal, or one for no answer at all.
export function chatTrouble(reason: unknown): string {
    if (reason instanceof ClipRequestError && reason.serverText !== '') {
        return reason.serverText;
    }

    return 'The server did not answer. Try again in a moment.';
}

function ask(): void {
    if (!shown()) {
        return;
    }
    if (asking) {
        again = true;

        return;
    }

    const asked = handle;
    const {room} = chat;
    const whole = missed;
    missed = false;
    asking = true;
    again = false;
    meanwhile = nothingMeanwhile();
    fetchStreamChat(asked, whole ? '' : tag).then((answer) => {
        const now = answer?.value.room || '';
        if (asked === handle && answer && (gone.has(now) || (chat.loaded && chat.room !== room && chat.room !== now))) {
            // From before that chat was over, or the one in hand began. What told of it asked again.
            missed = true;
        } else if (asked === handle && answer) {
            nowIn(answer.value.room, Number(answer.value.clears) > 0);

            // One of these may have been held for a message of the chat before.
            (answer.value.posts || []).filter((one) => !meanwhile.deleted.has(one.id)).forEach((one) => gone.delete(one.id));
            tag = meanwhile.told.size + meanwhile.deleted.size > 0 ? '' : answer.tag;
            set(withPage(chat, answer.value, meanwhile, whole));
        } else if (asked === handle && chat.problem !== '') {
            set({...chat, problem: ''});
        }
    }).catch((reason) => {
        // After a while without a read that worked, the server stops telling.
        missed = missed || asked === handle;

        // What is here already stays, and the next beat asks again.
        if (asked === handle && !chat.loaded) {
            set({...chat, problem: chatTrouble(reason)});
        }
    }).finally(() => {
        asking = false;
        if (again || asked !== handle) {
            ask();
        }
    });
}

function follow(next: string): void {
    if (next !== handle) {
        if (handle !== '') {
            keep(handle, {waiting: chat.waiting});
        }
        handle = next;
        tag = '';
        missed = false;
        meanwhile = nothingMeanwhile();
        gone.clear();
        const waiting = kept.get(next)?.waiting || [];
        set(waiting.length === 0 ? NO_CHAT : {...NO_CHAT, waiting});
    }
}

// Forgets everything: nobody is signed in, or the plugin is being switched
// off.
export function forgetStreamChat(): void {
    follow('');
    kept.clear();
    known.clear();
    changing.clear();
    unwanted.clear();
    wroteTo = '';
}

function put(post: ChatPost): void {
    if (!gone.has(post.id)) {
        tag = '';
        meanwhile.told.add(post.id);
        set(withPost(chat, post));
    }
}

function drop(id: string): void {
    tag = '';
    meanwhile.deleted.add(id);
    gone.add(id);
    set(withoutPost(chat, id));
    if (!changing.has(id)) {
        changeAlone(id, Date.now());
    }
}

// The event, from the page's own connection to Mattermost.
export function streamChatHeard(data: unknown): void {
    const event = chatEvent(data);
    if (!event || event.handle !== handle || viewers === 0) {
        return;
    }
    if (event.room === '' && event.deleted) {
        // All of it. Another chat may have begun by now, and that one stays.
        gone.add(event.deleted);
        days += 1;
        if (chat.loaded && event.deleted === chat.room) {
            emptied(event.clears || chat.clears);
        } else if (!chat.loaded) {
            // What came before the first answer may be of either, and that answer is still to come.
            set({...chat, posts: []});
        }
        tag = '';
        ask();

        return;
    }
    if (gone.has(event.room)) {
        return;
    }
    if (event.room !== chat.room) {
        // The first message of a chat that had none, or a chat that ended, and
        // may have begun again.
        if (chat.loaded) {
            nowIn(event.room, chat.clears > 0);
            set({...NO_CHAT, loaded: true, room: event.room, moderate: chat.moderate, clears: chat.clears, waiting: chat.waiting});
        }
        tag = '';
        ask();
    }
    if (event.deleted !== undefined) {
        drop(event.deleted);
    } else if (event.post) {
        put(event.post);
    }
}

// The connection to Mattermost is back: nobody told what changed meanwhile.
export function streamChatReconnected(): void {
    missed = true;
    ask();
}

// The page is in front again, or no longer: while it was not, nothing was asked,
// and the server stopped telling.
function turned(): void {
    missed = true;
    ask();
}

// The chat of one stream, for as long as the component that shows it does; ''
// for none.
export function useStreamChat(stream: string): Chat {
    const [, render] = React.useReducer((count: number) => count + 1, 0);

    React.useEffect(() => {
        if (stream === '') {
            return undefined;
        }

        listeners.add(render);
        viewers += 1;
        follow(stream);
        ask();
        window.clearInterval(timer);
        timer = window.setInterval(ask, BEAT_MS);
        document.addEventListener('visibilitychange', turned);

        return () => {
            listeners.delete(render);
            viewers -= 1;
            document.removeEventListener('visibilitychange', turned);
            if (viewers === 0) {
                window.clearInterval(timer);
                follow('');
            }
        };
    }, [stream]);

    return stream === handle ? chat : NO_CHAT;
}

function letGo(stream: string): void {
    kept.delete(stream);
    if (stream === handle) {
        set({...chat, waiting: chat.waiting.filter((one) => one.error === '')});
    }
}

// The panel is on the screen again. What was missing when it was covered may have been
// back for long, so that time does not count.
export function chatPanelShown(): void {
    known.forEach((one) => {
        one.missing = 0;
    });
}

// The streams on the panel's screen. What is kept goes once a stream was away for so
// long that its chat is gone as well. One that only lost its connection begins again
// and has the same chat. Where somebody had written, the chat says itself whether it is
// another (nowIn, draftIsOld).
export function chatStreams(streams: Array<{handle: string; streamStart?: string}>, now = Date.now()): void {
    const here = new Map(streams.map((one) => [one.handle, one.streamStart || '']));
    here.forEach((start, stream) => {
        const before = known.get(stream);
        const room = (stream === handle && chat.room) || kept.get(stream)?.room || '';
        if (before && before.start !== start && now - before.seen > AWAY_MS && room === '' && !isDaily(stream)) {
            letGo(stream);
        }
        known.set(stream, {start, seen: now, missing: 0});
    });
    known.forEach((one, stream) => {
        if (!here.has(stream)) {
            // The first look after the panel was covered may come before all are there.
            one.missing = one.missing || now;
            if (now - one.missing > AWAY_MS) {
                letGo(stream);
                known.delete(stream);
            }
        }
    });
}

// What a message was being changed to, or null. It is kept until the server has taken
// it, for whoever opens the message again.
export const changeOf = (stream: string, id: string): string | null => kept.get(stream)?.changes[id] ?? null;

export function keepChange(stream: string, id: string, text: string | null): void {
    const changes = {...kept.get(stream)?.changes};
    if (text === null) {
        delete changes[id];
    } else {
        changes[id] = text;
    }
    keep(stream, {changes});
}

export const isChanging = (id: string): boolean => changing.has(id);

// Somebody is done changing a message. What is on its way still comes back if it is
// refused, and nothing that was written after it.
export const endChange = (stream: string, id: string): void => keepChange(stream, id, changing.get(id)?.message ?? null);

// Which message is open to be changed, or ''. Its words are in the text field.
export function openedInChat(id: string): void {
    opened = id;
}

// A message that was deleted before the server took a change of it. What it was being
// changed to waits below the others, to be sent as a new one or given up.
export function changeAlone(id: string, now: number): boolean {
    const message = changeOf(handle, id);
    if (message === null || !gone.has(id) || id === opened || unwanted.has(id)) {
        return false;
    }
    keepChange(handle, id, null);
    sent += 1;
    const error = 'The message you were changing was deleted. This would be a new one.';
    set({...chat, waiting: [...chat.waiting, {key: `web-${now}-${sent}`, message, at: now, error}]});

    return true;
}

export const draftOf = (stream: string): string => kept.get(stream)?.text || '';

export function keepDraft(stream: string, text: string): void {
    keep(stream, {text});
    wroteTo = stream;
}

// The stream that words are waiting for, or ''.
export const draftFor = (): string => (draftOf(wroteTo) === '' ? '' : wroteTo);

// Whether what was being written is from a chat of this stream's that is over.
export const draftIsOld = (stream: string, now: Chat): boolean => {
    const one = kept.get(stream);

    return one !== undefined && one.text !== '' && one.room !== '' && now.loaded && now.clears === 0 && now.room !== one.room;
};

export const wasDeleted = (id: string): boolean => gone.has(id);

function post(stream: string, key: string, message: string): void {
    const day = days;
    const settle = (change: (waiting: Waiting[]) => Waiting[]) => {
        if (stream === handle) {
            set({...chat, waiting: change(chat.waiting)});
        } else if (kept.has(stream)) {
            keep(stream, {waiting: change(kept.get(stream)?.waiting || [])});
        }
    };
    sendStreamChat(stream, message, key).then((answer) => {
        settle((waiting) => waiting.filter((one) => one.key !== key));
        if (stream === handle && day !== days) {
            // It may be in the chat that is over, or in the one after it.
            ask();
        } else if (stream === handle) {
            put(answer);
        }
    }).catch((reason) => settle((waiting) => waiting.map((one) => (one.key === key ? {...one, error: chatTrouble(reason)} : one))));
}

// Sends a message, which shows at once and is there once: the event with it
// is often faster than the answer, and both carry its key.
export function sayInChat(message: string, now: number): void {
    sent += 1;
    const key = `web-${now}-${sent}`;
    set({...chat, waiting: [...chat.waiting, {key, message, at: now, error: ''}]});
    post(handle, key, message);
}

// A message that was refused, sent again or given up.
export function settleWaiting(key: string, retry: boolean): void {
    const one = chat.waiting.find((waiting) => waiting.key === key);
    if (!one || one.error === '' || (retry && isUnsure(handle))) {
        return;
    }
    if (retry) {
        set({...chat, waiting: chat.waiting.map((waiting) => (waiting.key === key ? {...waiting, error: ''} : waiting))});
        post(handle, key, one.message);
    } else {
        set({...chat, waiting: chat.waiting.filter((waiting) => waiting.key !== key)});
    }
}

// The answer to what is asked now, about a message of the chat there is now. Nobody wants
// it in another one.
const taking = (stream: string) => {
    const {room} = chat;
    const day = days;

    return (answer: ChatPost) => {
        const over = day !== days || (room !== '' && chat.room !== '' && room !== chat.room);
        if (stream === handle && !over) {
            put(answer);
        }
    };
};

// Where nobody told that the message was deleted, the refusal does.
const refused = (stream: string, id: string) => (reason: unknown) => {
    if (stream === handle && reason instanceof ClipRequestError && reason.code === 'gone') {
        drop(id);
    }
    throw reason;
};

// These three are refused with the server's reason.
export const editInChat = (id: string, message: string): Promise<void> => {
    const stream = handle;
    sent += 1;
    const number = sent;
    const take = taking(stream);
    changing.set(id, {number, message});
    keepChange(stream, id, message);

    return editStreamChat(stream, id, message).then((answer) => {
        if (changeOf(stream, id) === message) {
            keepChange(stream, id, null);
        }
        take(answer);
    }).catch(refused(stream, id)).finally(() => {
        if (changing.get(id)?.number === number) {
            changing.delete(id);
        }
    });
};

export const reactInChat = (id: string, name: string, on: boolean): Promise<void> => {
    const stream = handle;

    return reactStreamChat(stream, id, name, on).then(taking(stream)).catch(refused(stream, id));
};

export const deleteInChat = (id: string): Promise<void> => {
    const stream = handle;
    unwanted.add(id);

    return deleteStreamChat(stream, id).then(() => {
        keepChange(stream, id, null);
        if (stream === handle) {
            drop(id);
        }
    }).catch(refused(stream, id)).catch((reason) => {
        unwanted.delete(id);
        throw reason;
    });
};
