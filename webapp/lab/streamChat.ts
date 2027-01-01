import type {ChatPage, ChatPost} from '../src/types';

// The chats of the lab's streams, in memory: what the server would keep in a
// channel nobody sees, and lets go of with the stream. Everybody's stream
// starts with a few lines, so there is something to look at, and a 24/7
// channel's with none.

const LINES: Array<[string, string, string]> = [
    ['u-dave', 'dave', 'Evening! What are we watching tonight?'],
    ['u-bob', 'bob', 'The last three waves went **so** badly yesterday :joy:'],
    ['u-bob', 'bob', 'Did you find the key in the end?'],
    ['u-dave', 'dave', 'Under the stairs, as always. @victor told us twice. #backrooms'],
];

let on = true;
let made = 0;
const chats = new Map<string, {room: string; posts: ChatPost[]}>();

const fresh = (userId: string, username: string, message: string, at: number, pending = ''): ChatPost => {
    made += 1;

    return {
        id: `lab-chat-${made}`,
        create_at: at,
        update_at: at,
        edit_at: 0,
        user_id: userId,
        username,
        who: username,
        message,
        pending_post_id: pending,
        metadata: {reactions: []},
    };
};

export const labChatOn = (): boolean => on;

export function setLabChatOn(next: boolean): void {
    on = next;
}

function chatOf(handle: string, quiet: boolean): {room: string; posts: ChatPost[]} {
    let chat = chats.get(handle);
    if (!chat) {
        const from = Date.now() - (20 * 60000);
        chat = {room: `lab-${handle}`, posts: quiet ? [] : LINES.map(([id, name, words], at) => fresh(id, name, words, from + (at * 90000)))};
        if (chat.posts.length > 0) {
            chat.posts[1].metadata = {reactions: [{user_id: 'u-dave', emoji_name: 'joy'}, {user_id: 'u-erin', emoji_name: 'joy'}]};
        }
        chats.set(handle, chat);
    }

    return chat;
}

export const labChatPage = (handle: string, quiet: boolean, moderate: boolean): ChatPage => {
    const chat = chatOf(handle, quiet);

    return {handle, moderate, room: chat.room, posts: chat.posts.map((post) => ({...post}))};
};

export function labChatSay(handle: string, userId: string, username: string, message: string, pending: string): ChatPost {
    const post = fresh(userId, username, message, Date.now(), pending);
    chatOf(handle, false).posts.push(post);

    return {...post};
}

// Changes one message, and answers with it; null when it is gone.
export function labChatChange(handle: string, id: string, apply: (post: ChatPost) => void): ChatPost | null {
    const post = chatOf(handle, false).posts.find((one) => one.id === id);
    if (!post) {
        return null;
    }
    apply(post);
    post.update_at = Date.now();

    return {...post};
}

export function labChatDelete(handle: string, id: string): void {
    const chat = chatOf(handle, false);
    chat.posts = chat.posts.filter((post) => post.id !== id);
}
