import React from 'react';

import {askFreeTimes, closeFreeTimes, getFreeTimes, onFreeTimes, openFreeTimes, readFreeTimes} from './freeTimes';
import {bestPassed} from './freeTimesLogic';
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

        // Looked at again now and then, for a time or a day that has gone.
        const timer = window.setInterval(() => bump((value) => value + 1), 30000);

        return () => {
            window.clearInterval(timer);
            open.current = false;
            closeFreeTimes();
        };
    }, [on]);

    // A time on offer that has begun is news as well. Asked about once: a
    // clock ahead of the server's finds the next answer's begun too, and must
    // not ask over and over.
    const passed = on && bestPassed(getFreeTimes(), Date.now());
    React.useEffect(() => {
        if (passed && open.current) {
            void readFreeTimes();
        }
    }, [passed]);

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
