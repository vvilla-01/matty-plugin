import React from 'react';

import {now as clockNow} from './clock';
import {fresh} from './lockLogic';
import type {TokenUnseen} from './ownTokenLogic';

// Set up streaming was pressed, on the lock or in the let-in footer, and the
// server made a token: the panel that opens next opens the sheet that shows it
// (Sidebar.tsx), so that the reader sees what to do with it. The panel is
// mounted afresh, and "me" may take a moment to say that the token is there, so
// it is asked for here and taken there.
//
// Stamped, so that a panel that never opened does not open its sheet long
// after. Only that it was asked for: never the token.

const ASKED_MS = 30000;

type Listener = () => void;

let askedAt = -Infinity;
const listeners = new Set<Listener>();

export function requestOwnToken(): void {
    askedAt = clockNow();
    listeners.forEach((listener) => listener());
}

// Whether it was waiting, and it is not any more: two panels, the main window's
// and a popped-out one, do not both open theirs.
export function takeOwnTokenRequest(): boolean {
    const waiting = fresh(askedAt, clockNow(), ASKED_MS);
    askedAt = -Infinity;

    return waiting;
}

function useListener(): void {
    const [, forceRender] = React.useState(0);

    React.useEffect(() => {
        const listener = () => forceRender((value) => value + 1);
        listeners.add(listener);

        return () => {
            listeners.delete(listener);
        };
    }, []);
}

export function useOwnTokenRequest(): boolean {
    useListener();

    return fresh(askedAt, clockNow(), ASKED_MS);
}

// What is known of the linked stream's token that the reader has not seen, for
// the bar and the sheet to say until they have (ownTokenLogic.ts tokenNews). Of
// that stream alone: never of one they link next.
let unseen: {stream: string; what: TokenUnseen} = {stream: '', what: ''};

export function setTokenUnseen(stream: string, what: TokenUnseen): void {
    unseen = {stream, what};
    listeners.forEach((listener) => listener());
}

export const tokenUnseen = (stream: string): TokenUnseen => (unseen.stream === stream ? unseen.what : '');

export function useTokenUnseen(stream: string): TokenUnseen {
    useListener();

    return tokenUnseen(stream);
}
