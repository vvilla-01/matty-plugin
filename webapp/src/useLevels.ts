import React from 'react';

import {getLevels, onLevels} from './levels';

// The levels store (levels.ts) for a component: everybody's level while
// levels are on and the list has been read, and null otherwise. It re-renders
// whenever the store changes, as useBoards does, and is kept apart from the
// store so that the checks can load the store without React.
export function useLevels(): Record<string, number> | null {
    const [, bump] = React.useState(0);
    const current = getLevels();
    const rendered = React.useRef(current);
    rendered.current = current;

    React.useEffect(() => {
        const listener = () => {
            if (getLevels() !== rendered.current) {
                bump((value) => value + 1);
            }
        };
        const unsubscribe = onLevels(listener);
        listener();

        return unsubscribe;
    }, []);

    return current;
}
