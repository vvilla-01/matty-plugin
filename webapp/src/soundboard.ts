// Who may play a sound when, as the server has told it: until when a sound
// plays, from the sound event it sends to the people matched in the voice
// roster as one starts and as it ends (design/3.2.0.md 2.3, 7.10), and from
// the board; and the reader's own sound and wait, from the answer to a press.
// The event names no sound and no person, but tells each reader until when
// they wait themselves, so the sheet need not ask. One from 4.12.0 or older
// does not: then GET /sounds is asked for again when the event says that
// something the sheet was told is not so.
//
// Every time here is by the server's clock (soundLogic.ts's clockAhead).
//
// Dropped on sign-out and when the plugin goes, with everything else told in
// the reader's own name (ownAnswers.ts). No React here, so check-away.mjs can
// load it.

import {clockAhead, NO_WAITS, toldBusy, toldPlay, toldWait} from './soundLogic';
import type {Waits} from './soundLogic';
import type {SoundBoard, SoundPlay} from './types';

type Listener = () => void;

let waits: Waits = NO_WAITS;
let ahead: number | null = null;
let stale = 0;
const listeners = new Set<Listener>();

export const getWaits = (): Waits => waits;

// What the server's clock says when this device's says at.
export const serverTime = (at: number): number => at + (ahead ?? 0);

// Goes up when what the board said last is no longer so.
export const getStale = (): number => stale;

function tell(next: Waits): void {
    waits = next;
    Array.from(listeners).forEach((listener) => listener());
}

// What an answer or an event says the server's clock is. What was told before
// that clock was known, or before it was set back, would count as later than
// what is told now, so it goes; the board brings what is still so.
function hear(now: unknown, at: number, askedAt?: number): void {
    const before = ahead;
    ahead = clockAhead(ahead, now, at, askedAt);
    if (ahead !== null && (before === null || ahead < before - 1000)) {
        waits = NO_WAITS;
    }
}

const saidOf = (now: unknown, at: number): number => (typeof now === 'number' && now > 0 ? now : serverTime(at));

// The sound event's data, {"busyUntil": ms, "cooldownUntil": ms, "now": ms},
// all by the server's clock; or the same as a JSON string under "payload", the
// way the streams event carries the snapshot.
type SoundEvent = {busyUntil?: unknown; cooldownUntil?: unknown; now?: unknown; payload?: unknown};

function soundEventOf(data: unknown): SoundEvent {
    if (typeof data !== 'object' || data === null) {
        return {};
    }

    const fields = data as SoundEvent;
    if (typeof fields.payload === 'string') {
        try {
            return soundEventOf(JSON.parse(fields.payload));
        } catch {
            return {};
        }
    }

    return fields;
}

const isTime = (value: unknown): value is number => typeof value === 'number' && Number.isFinite(value) && value >= 0;

export function heardSound(data: unknown, at: number): void {
    const {busyUntil: until, cooldownUntil: wait, now} = soundEventOf(data);
    if (!isTime(until)) {
        return;
    }

    hear(now, at);
    const said = saidOf(now, at);
    const next = toldBusy(waits, until, said);
    if (isTime(wait)) {
        tell(toldWait(next, wait, said));
        return;
    }
    if (next === waits) {
        return;
    }

    // Over already, or the reader's own stopped early: what the wait is now
    // is the server's to say.
    if (until <= serverTime(at) || next.own !== waits.own) {
        stale += 1;
    }
    tell(next);
}

// The board, asked for and answered at these moments of this device's clock.
export function toldBoard(board: SoundBoard, askedAt: number, at: number): void {
    hear(board.now, at, askedAt);
    const said = saidOf(board.now, askedAt);
    tell(toldWait(toldBusy(waits, board.busyUntil, said), board.cooldownUntil, said));
}

// A press answered. A server that does not say what time it has (4.12.0 and
// older) started the sound a few milliseconds before it answered.
export function toldPress(id: string, play: SoundPlay, askedAt: number, at: number): void {
    const now = play.now ?? play.startedAt;
    hear(now, at, askedAt);
    const {startedAt, endsAt, cooldownUntil} = play;
    tell(toldPlay(waits, {id, startedAt, endsAt, cooldownUntil}, now));
}

// A press refused for a wait the page did not know of: the tiles wait for it
// too, as the server will.
export function toldRefusal(code: string, retryAfterMs: number, at: number): void {
    const now = serverTime(at);
    if (retryAfterMs > 0 && code === 'cooldown') {
        tell(toldWait(waits, now + retryAfterMs, now));
    } else if (retryAfterMs > 0 && code === 'busy') {
        tell(toldBusy(waits, now + retryAfterMs, now));
    }
}

export function onSounds(listener: Listener): () => void {
    listeners.add(listener);

    return () => {
        listeners.delete(listener);
    };
}

export function forgetSoundboard(): void {
    ahead = null;
    tell(NO_WAITS);
}
