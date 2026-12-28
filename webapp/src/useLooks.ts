import React from 'react';

import {nameColorFor} from './lookLogic';
import type {LookList} from './lookLogic';
import {getLooks, onLooks} from './looks';
import {colorfulNames, themeIsDark} from './mattermost';

// The looks store (looks.ts) for a component, re-rendered whenever it
// changes.
export function useLooks(): LookList {
    return React.useSyncExternalStore(onLooks, getLooks);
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
