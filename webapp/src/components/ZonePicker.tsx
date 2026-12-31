import React from 'react';

import {sameZone, searchZones, zoneWords} from '../hoursLogic';
import {composing} from '../keys';
import {clockTime} from '../time';

// Choosing a time zone: a box to search in and the list of every zone the
// browser knows, by city, each with the time there now. In place under what
// opened it, as the calendar is.
//
// The keyboard does what it does in the title box: the arrows move through
// the list while focus stays in the box, Enter takes the one highlighted, and
// Escape, which is the editor's, closes it.

type Props = {
    zones: string[];
    chosen: string;
    now: number;
    onPick: (zone: string) => void;

    // For a holiday: the first of the list is the zone of the free times, which
    // is picked as ''.
    same?: boolean;
};

export const SAME_ZONE = 'Same as your free times';

let nextListId = 0;

export const ZonePicker: React.FC<Props> = ({zones, chosen, now, onPick, same = false}) => {
    const [query, setQuery] = React.useState('');
    const [active, setActive] = React.useState(0);
    const [listId] = React.useState(() => {
        nextListId += 1;

        return `villanet-zones-${nextListId}`;
    });
    const list = React.useRef<HTMLUListElement | null>(null);

    const found = React.useMemo(() => {
        const zonesFound = searchZones(zones, query);

        return same && query.trim() === '' ? [''].concat(zonesFound) : zonesFound;
    }, [zones, query, same]);

    // The list goes on under the highlight, which starts at the top of every
    // new one.
    React.useEffect(() => setActive(0), [found]);
    React.useEffect(() => {
        list.current?.children[active]?.scrollIntoView?.({block: 'nearest'});
    }, [active, found]);

    // What each says of the time, worked out once a minute: there are more
    // than four hundred of them.
    const minute = Math.floor(now / 60000);
    const times = React.useMemo(() => new Map(zones.map((zone) => [zone, clockTime(minute * 60000, zone)])), [zones, minute]);

    const optionId = (index: number) => `${listId}-${index}`;

    return (
        <div
            className='vntv-zones'
            onMouseDown={(event) => {
                // Keeps focus in the box while an option is clicked.
                if (event.target !== event.currentTarget.querySelector('input')) {
                    event.preventDefault();
                }
            }}
        >
            <input
                className='vntv-input vntv-zones-input'
                type='text'
                role='combobox'
                aria-label='Search time zones'
                aria-expanded={true}
                aria-controls={listId}
                aria-autocomplete='list'
                aria-activedescendant={found.length > 0 ? optionId(active) : undefined}
                placeholder='Search for a city'
                autoFocus={true}
                autoComplete='off'
                spellCheck={false}
                value={query}
                onChange={(event) => setQuery(event.target.value)}
                onKeyDown={(event) => {
                    if (composing(event) || found.length === 0) {
                        return;
                    }
                    if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
                        event.preventDefault();
                        const by = event.key === 'ArrowDown' ? 1 : -1;
                        setActive((current) => Math.min(found.length - 1, Math.max(0, current + by)));
                    } else if (event.key === 'Enter') {
                        event.preventDefault();
                        onPick(found[active]);
                    }
                }}
            />
            <ul
                ref={list}
                id={listId}
                className='vntv-zones-list'
                role='listbox'
                aria-label='Time zones'
            >
                {found.map((zone, index) => {
                    const {city, region} = zoneWords(zone);

                    return (
                        <li
                            key={zone}
                            id={optionId(index)}
                            className='vntv-zones-option'
                            role='option'
                            aria-selected={sameZone(zone, chosen)}
                            data-active={index === active ? 'true' : undefined}
                            onMouseMove={() => setActive(index)}
                            onClick={() => onPick(zone)}
                        >
                            <span className='vntv-zone-name'>
                                {zone === '' ? SAME_ZONE : city}
                                {region === '' ? null : <span className='vntv-zone-region'>{` ${region}`}</span>}
                            </span>
                            {zone === '' ? null : <span className='vntv-zone-time'>{times.get(zone)}</span>}
                        </li>
                    );
                })}
            </ul>
            {found.length === 0 ? <p className='vntv-zones-none'>{'Not in the list. Try a bigger city with the same time.'}</p> : null}
        </div>
    );
};
