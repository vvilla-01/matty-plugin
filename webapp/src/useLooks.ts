import React from 'react';

import {nameColorFor} from './lookLogic';
import type {LookList} from './lookLogic';
import {getLooks, onLooks} from './looks';
import {colorfulNames, themeIsDark} from './mattermost';

// The looks store (looks.ts) for a component, re-rendered whenever it
// changes, as useBoards.ts does it.
export function useLooks(): LookList {
    const [, bump] = React.useState(0);
    const current = getLooks();
    const rendered = React.useRef(current);
    rendered.current = current;

    React.useEffect(() => {
        const listener = () => {
            if (getLooks() !== rendered.current) {
                bump((value) => value + 1);
            }
        };
        const unsubscribe = onLooks(listener);
        listener();

        return unsubscribe;
    }, []);

    return current;
}

// The colour somebody's name is drawn in on the panel's own surface, for a
// reader who has colorful names on, or undefined for the theme's.
export function useNameColor(userId: string | undefined, surfaceDark?: boolean): string | undefined {
    const list = useLooks();
    if (!userId) {
        return undefined;
    }

    return nameColorFor(list.people[userId], colorfulNames(), surfaceDark ?? themeIsDark()) || undefined;
}
