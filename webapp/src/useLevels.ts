import React from 'react';

import {getLevels, onLevels} from './levels';

// The levels store (levels.ts) for a component: everybody's level while
// levels are on and the list has been read, and null otherwise. Kept apart
// from the store so that the checks can load the store without React.
export function useLevels(): Record<string, number> | null {
    return React.useSyncExternalStore(onLevels, getLevels);
}
