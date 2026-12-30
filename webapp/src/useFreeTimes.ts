import React from 'react';

import {askFreeTimes, closeFreeTimes, getFreeTimes, onFreeTimes, openFreeTimes, readFreeTimes} from './freeTimes';
import {dateOf, viewerZone} from './time';
import type {FreeTimes} from './types';

// When everybody is free (freeTimes.ts), for the sheet that shows it, while
// it is open. news is a word that moves when the answer may have: null for a
// reader or a server without any of this, which asks nothing. at is the time
// in the form and plan the plan it would move, where there is a form.
//
// Kept apart from the store so that check-free-times.mjs can load the store
// without React.
export function useFreeTimes(news: string | null, at?: number, plan?: string): FreeTimes | null {
    const [, bump] = React.useState(0);
    React.useEffect(() => onFreeTimes(() => bump((value) => value + 1)), []);

    const on = news !== null;

    // Midnight is news too: the two weeks begin with today.
    const word = `${news} ${dateOf(Date.now(), viewerZone())}`;
    const open = React.useRef(false);
    const heard = React.useRef(word);

    React.useEffect(() => {
        if (!on) {
            return undefined;
        }

        return () => {
            open.current = false;
            closeFreeTimes();
        };
    }, [on]);

    React.useEffect(() => {
        if (!on) {
            return;
        }
        if (open.current) {
            askFreeTimes(at, plan);
        } else {
            open.current = true;
            heard.current = word;
            void openFreeTimes(at, plan);
        }
    }, [on, at, plan]); // eslint-disable-line react-hooks/exhaustive-deps

    React.useEffect(() => {
        if (on && heard.current !== word) {
            heard.current = word;
            void readFreeTimes();
        }
    }, [on, word]);

    return on ? getFreeTimes() : null;
}
