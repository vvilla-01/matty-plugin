import {fetchLevelsIfChanged} from './client';
import {now as clockNow} from './clock';
import {getSnapshot, subscribe as onSnapshot} from './store';

// Everybody's level (contract/README.md, "Levels"), as the server last told
// this page: GET /api/v1/levels. Read when the snapshot's word for them,
// levels.version, is not the version in hand: the first time at once, and
// then a random moment later, so that every open window does not ask in the
// same instant. The snapshot says nothing of levels while they are off, and
// then this holds nothing and every chip goes.
//
// Module-level, like boards.ts, because every post header and every profile
// popover is a separate React tree. No React here; useLevels.ts is the hook.

type Listener = () => void;

const listeners = new Set<Listener>();

// null while levels are off, or on and not read yet: no chip at all, rather
// than Lv 0 for everybody for a moment.
let levels: Record<string, number> | null = null;
let version = '';
let tag = '';

let reading: Promise<void> | null = null;
let generation = 0;

// The word a read was last started for, and the word a read last missed,
// with when: asked again half a minute later at the soonest.
let chased = '';
let missed = '';
let missedAt = 0;
let followTimer = 0;

export const LEVELS_AGAIN_MS = 30000;
export const LEVELS_SPREAD_MS = 3000;

export function getLevels(): Record<string, number> | null {
    return levels;
}

export function onLevels(listener: Listener): () => void {
    listeners.add(listener);

    return () => {
        listeners.delete(listener);
    };
}

function notify(): void {
    Array.from(listeners).forEach((listener) => listener());
}

function forget(): void {
    generation++;
    reading = null;
    chased = '';
    missed = '';
    missedAt = 0;
    window.clearTimeout(followTimer);
    followTimer = 0;
    tag = '';
    version = '';
    if (levels !== null) {
        levels = null;
        notify();
    }
}

// Reads the list again, saying which copy is in hand. One request at a time;
// a read that fails keeps what there is. A refusal because levels are off
// empties it: the snapshot that says so is on its way.
export function loadLevels(): Promise<void> {
    if (reading) {
        return reading;
    }

    const asked = generation;
    const request: Promise<void> = fetchLevelsIfChanged(levels === null ? '' : tag).then((fresh) => {
        if (asked !== generation || !fresh) {
            return;
        }

        levels = fresh.value.people || {};
        version = fresh.value.version || '';
        tag = fresh.tag;
        notify();
    }).catch((reason: unknown) => {
        if (asked === generation && (reason as {code?: string})?.code === 'off' && levels !== null) {
            levels = null;
            version = '';
            tag = '';
            notify();
        }
    }).then(() => {
        if (reading === request) {
            reading = null;
        }
    });
    reading = request;

    return request;
}

// The snapshot as it now stands.
function followSnapshot(): void {
    const wanted = getSnapshot().levels?.version || '';
    if (wanted === '') {
        if (levels !== null || chased !== '') {
            forget();
        }

        return;
    }
    if (wanted === version || wanted === chased) {
        return;
    }
    if (wanted === missed && clockNow() - missedAt < LEVELS_AGAIN_MS) {
        return;
    }
    chased = wanted;

    window.clearTimeout(followTimer);
    followTimer = 0;
    if (levels === null) {
        chase(wanted);

        return;
    }

    followTimer = window.setTimeout(() => {
        followTimer = 0;
        chase(wanted);
    }, Math.random() * LEVELS_SPREAD_MS);
}

function chase(wanted: string): void {
    const asked = generation;
    const behind = () => asked === generation && chased === wanted && version !== wanted;

    const inFlight = reading;
    const read = inFlight ? inFlight.then(() => (behind() ? loadLevels() : undefined)) : loadLevels();
    void read.then(() => {
        if (behind()) {
            chased = '';
            missed = wanted;
            missedAt = clockNow();
        }
    });
}

// Wires the store to the snapshot for one window; returns what undoes it,
// which also empties the store.
export function installLevels(): () => void {
    const unfollow = onSnapshot(followSnapshot);
    followSnapshot();

    return () => {
        unfollow();
        forget();
    };
}
