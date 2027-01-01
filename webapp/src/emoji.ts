import {fetchEmojiNamed} from './client';
import {emoticonProvider, keepEmoji, recentEmojiNames} from './mattermost';
import type {EmoticonItem} from './mattermost';
import {SUGGESTED_EMOJI} from './soundLogic';
import type {SoundEmoji} from './types';

// Choosing a sound's emoji (design/3.2.0.md 7.13 step 3): Mattermost's own
// emoji search, which plugins may use though they cannot open its picker
// (M7), and the reader's recent emoji from Mattermost's store (M8). Whatever
// is chosen goes to the server by kind and name only; the server looks it up
// itself and keeps its own answer (7.8).

export const emojiKey = (emoji: SoundEmoji): string => (emoji.kind === 'system' ? `s:${emoji.unified}` : `c:${emoji.id}`);

function fromItem(item: EmoticonItem): SoundEmoji | null {
    if (item.emoji.unified) {
        return {kind: 'system', name: item.name, unified: item.emoji.unified.toLowerCase()};
    }
    if (item.emoji.id) {
        return {kind: 'custom', name: item.name, id: item.emoji.id};
    }

    return null;
}

const suggested = (): SoundEmoji[] => SUGGESTED_EMOJI.map(({name, unified}) => ({kind: 'system', name, unified}));

// The forty suggested for sounds, as emoji.
export const SUGGESTED: SoundEmoji[] = suggested();

// What a search finds, through the provider; answer is called once. Without
// the provider (a Mattermost that dropped it), the suggested list filtered by
// name. Fewer than two letters asks nothing, as the provider would not either.
export function searchEmoji(query: string, answer: (found: SoundEmoji[]) => void): void {
    const words = query.trim().toLowerCase().replace(/^:|:$/g, '');
    const Provider = emoticonProvider();
    if (!Provider) {
        answer(SUGGESTED.filter((emoji) => emoji.name.includes(words)));

        return;
    }
    if (words.length < 2) {
        answer([]);

        return;
    }

    let answered = false;
    const once = (found: SoundEmoji[]) => {
        if (!answered) {
            answered = true;
            answer(found);
        }
    };

    try {
        const asked = new Provider().handlePretextChanged(`:${words}`, (results) => {
            const items = (results.groups || []).flatMap((group) => group.items || []);
            once(items.map(fromItem).filter((emoji): emoji is SoundEmoji => emoji !== null));
        });
        if (!asked) {
            once([]);
        }
    } catch {
        once(SUGGESTED.filter((emoji) => emoji.name.includes(words)));
    }
}

// The server's own emoji that a message names and Mattermost has not drawn: it
// draws the ones its store has, and loads them for the posts it knows, which
// what the plugin shows is not. What is found goes into the store, and every
// picture of that emoji on the page follows.
//
// A message can name a thousand, and everybody who looks at it asks. So only the
// first few of each are asked for, all together as Mattermost asks for those of
// its posts, at most once a second, and no name again that was answered.
const NAMES_OF_ONE = 20;
const NAMES_AT_ONCE = 200;
const NAMES_KEPT = 2000;
const ASK_MS = 1000;

const wanted = new Set<string>();
const due: string[] = [];
let asking = false;

function askForEmoji(): void {
    const names = due.splice(0, NAMES_AT_ONCE);
    fetchEmojiNamed(names).then(keepEmoji).catch(() => {
        // They stay words until the next message that names them is drawn.
        names.forEach((name) => wanted.delete(name));
    });
    window.setTimeout(() => {
        asking = false;
        if (due.length > 0) {
            asking = true;
            askForEmoji();
        }
    }, ASK_MS);
}

export function wantEmojiIn(texts: string[]): void {
    // Their names are in small letters, however somebody writes them.
    const names = new Set(texts.flatMap((text) => Array.from(text.matchAll(/:([a-zA-Z0-9_+-]{2,64}):/g), ([, name]) => name.toLowerCase())));
    for (const name of Array.from(names).slice(0, NAMES_OF_ONE)) {
        if (!wanted.has(name) && due.length < NAMES_KEPT) {
            if (wanted.size >= NAMES_KEPT) {
                wanted.clear();
            }
            wanted.add(name);
            due.push(name);
        }
    }
    if (due.length > 0 && !asking) {
        // After the other messages that are drawn with this one.
        asking = true;
        window.setTimeout(askForEmoji, 50);
    }
}

// The reader's recent emoji, resolved through the same search, one exact
// match each, at most eight.
export function recentEmoji(answer: (recent: SoundEmoji[]) => void): void {
    const names = recentEmojiNames().slice(0, 8);
    if (names.length === 0) {
        answer([]);

        return;
    }

    const resolved: Array<SoundEmoji | null> = names.map(() => null);
    let waiting = names.length;
    names.forEach((name, index) => searchEmoji(name, (list) => {
        resolved[index] = list.find((emoji) => emoji.name === name) || null;
        waiting -= 1;
        if (waiting === 0) {
            answer(resolved.filter((emoji): emoji is SoundEmoji => emoji !== null));
        }
    }));
}
