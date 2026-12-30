import {fetchFreeTimes, RequestError} from './client';
import {dateOf, viewerZone} from './time';
import type {FreeTimes} from './types';

// When everybody is free, as the server last told this page: GET
// /api/v1/free-times, for the planning sheet (contract/README.md, "Work hours
// and free times"). Kept between openings, so that a sheet opened again has
// its calendar at once and only the news changes in it.
//
// It is read as the sheet opens, when the snapshot says somebody's hours or
// the plans have moved while it is open, once a time it offers has begun, and
// as a time is chosen, once the choice has rested for a moment; the newest
// question's answer wins, and one about a time no longer chosen is dropped. A
// read that fails leaves what is there. Nothing polls. A 403, signing out and
// the plugin stopping all empty it.
//
// No React here, so check-free-times.mjs can load it; useFreeTimes.ts is the
// hook.

type Listener = () => void;

const listeners = new Set<Listener>();

let view: FreeTimes | null = null;

// Why the last read failed, in the server's words; '' from an opening or an
// answer on.
let failure = '';

// The zone the view's days are counted in.
let viewZone = '';

// The time in the form, and the plan being changed, when one is.
let question: {at?: number; plan?: string} = {};

// The newest question's number: only its answer is taken.
let asked = 0;
let timer = 0;

// How long a chosen time rests before it is asked about, so that a hand
// turning the dial asks once, where it stops.
export const FREE_REST_MS = 300;

const zoneNow = (): string => viewerZone() || 'UTC';

export function getFreeTimes(): FreeTimes | null {
    return view;
}

export function getFreeFailure(): string {
    return failure;
}

export function onFreeTimes(listener: Listener): () => void {
    listeners.add(listener);

    return () => {
        listeners.delete(listener);
    };
}

function take(next: FreeTimes | null, why = ''): void {
    if (next !== view || why !== failure) {
        view = next;
        failure = why;
        Array.from(listeners).forEach((listener) => listener());
    }
}

// Asks now, with the question as it stands: the sheet opening, somebody's
// hours or a plan having moved, and the reader's own hours just saved.
export function readFreeTimes(): Promise<void> {
    window.clearTimeout(timer);
    asked++;
    const ticket = asked;
    const zone = zoneNow();

    return fetchFreeTimes(zone, question.at, question.plan).then((answer) => {
        if (ticket === asked) {
            viewZone = zone;

            // Both are always lists on the wire; a server that ever sent null
            // must not leave the sheet reading a property of nothing.
            take({...answer, people: answer.people || [], days: answer.days || []});
        }
    }, (reason: unknown) => {
        if (ticket === asked) {
            const refused = reason instanceof RequestError && reason.status === 403;
            take(refused ? null : view, reason instanceof Error ? reason.message : String(reason));
        }
    });
}

// The sheet opening, on a time or on none. The days read the last time show
// meanwhile, unless they are another day's or another zone's.
export function openFreeTimes(at?: number, plan?: string): Promise<void> {
    question = {at, plan};
    const stale = !view || viewZone !== zoneNow() || view.days[0]?.date !== dateOf(Date.now(), viewZone);
    take(view && !stale ? {...view, asked: undefined} : null);

    return readFreeTimes();
}

// Another time chosen. Whatever is on its way is about the time before it.
export function askFreeTimes(at?: number, plan?: string): void {
    question = {at, plan};
    asked++;
    window.clearTimeout(timer);
    timer = window.setTimeout(() => void readFreeTimes(), FREE_REST_MS);
}

// The sheet closing: nothing more is asked, and nothing on its way is taken.
export function closeFreeTimes(): void {
    asked++;
    window.clearTimeout(timer);
}

// Signing out, and the plugin stopping: nobody's name is left behind.
export function clearFreeTimes(): void {
    closeFreeTimes();
    question = {};
    take(null);
}
