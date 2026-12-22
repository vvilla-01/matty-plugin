import {fetchLooksIfChanged} from './client';
import type {LookEntry, LookList} from './lookLogic';
import {getSnapshot, subscribe as onSnapshot} from './store';

// Everybody's profile look (contract/README.md, "Profile looks"), as the
// server last told this page: GET /api/v1/looks, read when the snapshot's word
// for them, looks.version, is not the version in hand, a random moment later
// so that every open window does not ask at once, and with the tag of the copy
// in hand. While the snapshot says nothing of looks, they are off, and the
// page holds none. Module-level, like boards.ts; useLooks.ts is the hook.

type Listener = () => void;

const listeners = new Set<Listener>();

const NOTHING: LookList = {version: '', people: {}};

let looks: LookList = NOTHING;
let looksTag = '';
let reading: Promise<void> | null = null;
let generation = 0;
let chased = '';
let followTimer = 0;

// The most a read waits after the word moves.
export const LOOKS_SPREAD_MS = 3000;

export function getLooks(): LookList {
    return looks;
}

export function onLooks(listener: Listener): () => void {
    listeners.add(listener);

    return () => {
        listeners.delete(listener);
    };
}

function notify(): void {
    Array.from(listeners).forEach((listener) => listener());
}

// Reads the looks again, saying which copy is in hand; one read at a time. A
// read that fails keeps what there is, and the word is chased again when the
// snapshot next says it.
export function loadLooks(): Promise<void> {
    if (reading) {
        return reading;
    }

    const asked = generation;
    const request: Promise<void> = fetchLooksIfChanged(looks === NOTHING ? '' : looksTag).then((fresh) => {
        if (asked !== generation || !fresh) {
            return;
        }

        looks = {version: fresh.value.version || '', people: fresh.value.people || {}};
        looksTag = fresh.tag;
        notify();
    }).catch(() => {
        chased = '';
    }).then(() => {
        if (reading === request) {
            reading = null;
        }
    });
    reading = request;

    return request;
}

// The reader's own look as the server answered a change of it, held at once,
// before the snapshot says so.
export function holdOwnLook(userId: string, entry: LookEntry | null): void {
    const people = {...looks.people};
    if (entry && Object.keys(entry).length > 0) {
        people[userId] = entry;
    } else {
        delete people[userId];
    }
    looks = {...looks, people};
    notify();
}

function followSnapshot(): void {
    const wanted = getSnapshot().looks?.version || '';
    if (wanted === '') {
        if (looks !== NOTHING) {
            generation++;
            looks = NOTHING;
            looksTag = '';
            chased = '';
            notify();
        }

        return;
    }
    if (wanted === looks.version || wanted === chased) {
        return;
    }
    chased = wanted;

    window.clearTimeout(followTimer);
    followTimer = window.setTimeout(() => {
        followTimer = 0;
        void loadLooks();
    }, looks === NOTHING ? 0 : Math.random() * LOOKS_SPREAD_MS);
}

// Wires the store to the snapshot for one window; returns what undoes it,
// which also empties the store.
export function installLooks(): () => void {
    const unfollow = onSnapshot(followSnapshot);
    followSnapshot();

    return () => {
        unfollow();
        window.clearTimeout(followTimer);
        followTimer = 0;
        generation++;
        reading = null;
        looks = NOTHING;
        looksTag = '';
        chased = '';
        notify();
    };
}
