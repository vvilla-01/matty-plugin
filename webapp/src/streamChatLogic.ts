import type {ChatPage, ChatPost} from './types';

// What the chat of a stream is made of, without a page, a clock or a server
// (contract/README.md, "Chatting with a stream"): how a read and what was
// told in the meantime become one list, and how that list is drawn.

// As many as the server hands over at once, and as many as it takes in one
// message, in characters as people count them.
export const CHAT_PAGE = 200;
export const CHAT_MOST = 4000;

// Kept at most, in a chat that runs all evening.
export const CHAT_KEPT = 600;

// Messages of one person this close together stand under one name.
const TOGETHER_MS = 5 * 60 * 1000;

// A message of the reader's own that the server has not answered for yet, or
// that it refused, with its reason.
export type Waiting = {key: string; message: string; at: number; error: string};

export type Chat = {
    // Which chat this is, and '' while nobody has written anything.
    room: string;
    moderate: boolean;

    // When all of it is deleted next, in milliseconds, where that is done every day and
    // the stream goes on. What is written after it is for the same people, in another
    // chat. Otherwise 0.
    clears: number;

    // Whether it has been read at all, and why not when that failed.
    loaded: boolean;
    problem: string;
    posts: ChatPost[];

    // Nothing that was written after this is missing from posts. Something
    // older may be there and not in hand.
    since: number;
    waiting: Waiting[];
};

export const NO_CHAT: Chat = {room: '', moderate: false, clears: 0, loaded: false, problem: '', posts: [], since: -Infinity, waiting: []};

const isPost = (value: unknown): value is ChatPost => {
    const post = value as ChatPost | null;

    return typeof post === 'object' && post !== null && typeof post.id === 'string' && post.id !== '' &&
        typeof post.message === 'string' && typeof post.user_id === 'string' &&
        Number.isFinite(post.create_at) && Number.isFinite(post.update_at);
};

// The oldest first, and by id where two were written in the same moment.
const inOrder = (all: ChatPost[], since: number): {posts: ChatPost[]; since: number} => {
    const posts = all.sort((a, b) => a.create_at - b.create_at || (a.id < b.id ? -1 : 1)).slice(-CHAT_KEPT);

    return {posts, since: posts.length < all.length ? Math.max(since, posts[0].create_at) : since};
};

const without = (waiting: Waiting[], posts: ChatPost[]): Waiting[] => {
    const arrived = new Set(posts.map((post) => post.pending_post_id).filter(Boolean));

    return arrived.size === 0 ? waiting : waiting.filter((one) => !arrived.has(one.key));
};

// What came by event since the read being answered was asked: messages in
// hand that the answer may not know of yet, and ones deleted that it may
// still have.
export type Meanwhile = {told: Set<string>; deleted: Set<string>};

export const nothingMeanwhile = (): Meanwhile => ({told: new Set(), deleted: new Set()});

// The chat after a read. The answer is the latest two hundred messages, so
// what is older than all of them stays, unless the answer stands for the whole
// chat: older ones may have been deleted without a word. What it lacks otherwise
// is gone, unless it was told while the read was on its way.
export function withPage(chat: Chat, page: ChatPage, meanwhile: Meanwhile, whole = false): Chat {
    const read = (Array.isArray(page.posts) ? page.posts : []).filter(isPost);
    const same = page.room === chat.room;
    const held = new Map((same ? chat.posts : []).map((post) => [post.id, post]));
    const since = read.length < CHAT_PAGE ? -Infinity : Math.min(...read.map((post) => post.create_at));
    const posts = new Map(chat.posts.
        filter((post) => same && ((!whole && post.create_at < since) || meanwhile.told.has(post.id))).
        map((post) => [post.id, post]));

    read.forEach((post) => {
        const before = held.get(post.id);
        if (!meanwhile.deleted.has(post.id)) {
            posts.set(post.id, before && before.update_at > post.update_at ? before : post);
        }
    });
    const list = inOrder([...posts.values()], same && !whole ? Math.min(chat.since, since) : since);

    return {
        room: String(page.room || ''),
        moderate: page.moderate === true,
        clears: Number(page.clears) > 0 ? Number(page.clears) : 0,
        loaded: true,
        problem: '',
        ...list,
        waiting: without(chat.waiting, list.posts),
    };
}

// The chat with one message more, or a newer look at one it has.
export function withPost(chat: Chat, post: unknown): Chat {
    if (!isPost(post)) {
        return chat;
    }

    const before = chat.posts.find((one) => one.id === post.id);
    if (before && before.update_at > post.update_at) {
        return chat;
    }

    return {
        ...chat,
        ...inOrder([...chat.posts.filter((one) => one.id !== post.id), post], chat.since),
        waiting: without(chat.waiting, [post]),
    };
}

export const withoutPost = (chat: Chat, id: string): Chat => ({...chat, posts: chat.posts.filter((post) => post.id !== id)});

// Whether a message that was in hand is no more: it was told, or it is missing where
// nothing is missing. An older one may only have left the page.
export const isGone = (chat: Chat, post: ChatPost, told: boolean): boolean => (
    chat.loaded && !chat.posts.some((one) => one.id === post.id) && (told || post.create_at > chat.since)
);

// What the event says, or null for anything else than the contract has.
// A room of '' with something deleted is a whole chat that is gone, and clears when
// the next one is.
export function chatEvent(data: unknown): {handle: string; room: string; post?: ChatPost; deleted?: string; clears?: number} | null {
    const event = data as {handle?: unknown; room?: unknown; post?: unknown; deleted?: unknown; clears?: unknown} | null | undefined;
    if (!event || typeof event.handle !== 'string' || typeof event.room !== 'string') {
        return null;
    }
    const {handle, room} = event;
    if (typeof event.deleted === 'string' && event.deleted !== '') {
        return {handle, room, deleted: event.deleted, ...(Number(event.clears) > 0 ? {clears: Number(event.clears)} : {})};
    }
    if (typeof event.post !== 'string') {
        return null;
    }
    try {
        const post: unknown = JSON.parse(event.post);

        return isPost(post) ? {handle, room, post} : null;
    } catch {
        return null;
    }
}

// Whether a message stands under the name of the one before it.
export const follows = (before: ChatPost | undefined, post: {user_id: string; create_at: number}): boolean => (
    before !== undefined && before.user_id === post.user_id && post.create_at - before.create_at < TOGETHER_MS
);

export type Reacted = {name: string; people: string[]; mine: boolean};

// A message's reactions, each emoji once, in the order they were first given.
export function reactedOf(post: ChatPost, me: string): Reacted[] {
    const all = new Map<string, Reacted>();
    (post.metadata?.reactions || []).forEach((reaction) => {
        if (typeof reaction?.emoji_name !== 'string' || typeof reaction.user_id !== 'string') {
            return;
        }
        const one = all.get(reaction.emoji_name) || {name: reaction.emoji_name, people: [], mine: false};
        one.people.push(reaction.user_id);
        one.mine = one.mine || reaction.user_id === me;
        all.set(reaction.emoji_name, one);
    });

    return [...all.values()];
}

// "Ann", "Ann and Ben", "Ann, Ben and 3 others".
export function reactedWords(names: string[], most = 8): string {
    if (names.length < 2) {
        return names.join('');
    }
    if (names.length > most) {
        const more = names.length - most + 1;

        return `${names.slice(0, most - 1).join(', ')} and ${more} others`;
    }

    return `${names.slice(0, -1).join(', ')} and ${names[names.length - 1]}`;
}

// Why a message cannot be sent, or ''. Counted as the server counts it.
export function tooLong(message: string): string {
    const length = Array.from(message).length;

    return length > CHAT_MOST ?
        `A message here can have ${CHAT_MOST.toLocaleString('en-US')} characters. This one has ${length.toLocaleString('en-US')}.` : '';
}

// Which of the streams on the panel's screen the chat is of: the one chosen,
// while it is there, and otherwise the one that is heard, or the first.
export function chatHandle(handles: string[], chosen: string, heard: string | null): string {
    if (handles.includes(chosen)) {
        return chosen;
    }

    return heard !== null && handles.includes(heard) ? heard : handles[0] || '';
}
