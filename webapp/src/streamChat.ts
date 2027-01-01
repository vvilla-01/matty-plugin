import React from 'react';

import {ClipRequestError, deleteStreamChat, editStreamChat, fetchStreamChat, reactStreamChat, sendStreamChat} from './client';
import {PLUGIN_ID} from './manifest';
import {NO_CHAT, chatEvent, nothingMeanwhile, withPage, withPost, withoutPost} from './streamChatLogic';
import type {Chat} from './streamChatLogic';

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
let tag = '';
let meanwhile = nothingMeanwhile();

// A read on its way, and whether another is wanted once it is back.
let asking = false;
let again = false;
let viewers = 0;
let timer = 0;
let sent = 0;

// What was being written, kept while a thread covers the panel.
let draft = {handle: '', text: ''};

const shown = (): boolean => viewers > 0 && handle !== '' && (typeof document === 'undefined' || document.visibilityState !== 'hidden');

function set(next: Chat): void {
    if (next !== chat) {
        chat = next;
        listeners.forEach((listener) => listener());
    }
}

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
    asking = true;
    again = false;
    meanwhile = nothingMeanwhile();
    fetchStreamChat(asked, tag).then((answer) => {
        if (asked === handle && answer) {
            tag = answer.tag;
            set(withPage(chat, answer.value, meanwhile));
        } else if (asked === handle && chat.problem !== '') {
            set({...chat, problem: ''});
        }
    }).catch((reason) => {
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
        handle = next;
        tag = '';
        meanwhile = nothingMeanwhile();
        set(NO_CHAT);
    }
}

// Forgets everything: nobody is signed in, or the plugin is being switched
// off.
export function forgetStreamChat(): void {
    draft = {handle: '', text: ''};
    follow('');
}

// The event, from the page's own connection to Mattermost.
export function streamChatHeard(data: unknown): void {
    const event = chatEvent(data);
    if (!event || event.handle !== handle || viewers === 0) {
        return;
    }
    if (event.room !== chat.room) {
        // The first message of a chat that had none, or a chat that ended and
        // began again.
        if (chat.loaded) {
            set({...NO_CHAT, loaded: true, room: event.room, moderate: chat.moderate, waiting: chat.waiting});
        }
        tag = '';
        ask();
    }
    if (event.deleted !== undefined) {
        meanwhile.deleted.add(event.deleted);
        set(withoutPost(chat, event.deleted));
    } else if (event.post && !meanwhile.deleted.has(event.post.id)) {
        meanwhile.told.add(event.post.id);
        set(withPost(chat, event.post));
    }
}

// The connection to Mattermost is back: nobody told what changed meanwhile.
export function streamChatReconnected(): void {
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
        document.addEventListener('visibilitychange', ask);

        return () => {
            listeners.delete(render);
            viewers -= 1;
            document.removeEventListener('visibilitychange', ask);
            if (viewers === 0) {
                window.clearInterval(timer);
                follow('');
            }
        };
    }, [stream]);

    return stream === handle ? chat : NO_CHAT;
}

export const draftOf = (stream: string): string => (draft.handle === stream ? draft.text : '');

export function keepDraft(stream: string, text: string): void {
    draft = {handle: stream, text};
}

function post(stream: string, key: string, message: string): void {
    sendStreamChat(stream, message, key).then((answer) => {
        if (stream === handle) {
            set(withPost({...chat, waiting: chat.waiting.filter((one) => one.key !== key)}, answer));
        }
    }).catch((reason) => {
        if (stream === handle) {
            set({...chat, waiting: chat.waiting.map((one) => (one.key === key ? {...one, error: chatTrouble(reason)} : one))});
        }
    });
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
    if (!one || one.error === '') {
        return;
    }
    if (retry) {
        set({...chat, waiting: chat.waiting.map((waiting) => (waiting.key === key ? {...waiting, error: ''} : waiting))});
        post(handle, key, one.message);
    } else {
        set({...chat, waiting: chat.waiting.filter((waiting) => waiting.key !== key)});
    }
}

const taking = (stream: string) => (answer: unknown) => {
    if (stream === handle) {
        set(withPost(chat, answer));
    }
};

// These three are refused with the server's reason.
export const editInChat = (id: string, message: string): Promise<void> => {
    const stream = handle;

    return editStreamChat(stream, id, message).then(taking(stream));
};

export const reactInChat = (id: string, name: string, on: boolean): Promise<void> => {
    const stream = handle;

    return reactStreamChat(stream, id, name, on).then(taking(stream));
};

export const deleteInChat = (id: string): Promise<void> => {
    const stream = handle;

    return deleteStreamChat(stream, id).then(() => {
        if (stream === handle) {
            meanwhile.deleted.add(id);
            set(withoutPost(chat, id));
        }
    });
};
