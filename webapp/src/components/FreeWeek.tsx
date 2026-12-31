import React from 'react';

import {cellOf, PARTS, partTimes} from '../freeWeek';
import type {Cell, Part, Week} from '../freeWeek';
import {shortDays, weekOrder} from '../hoursLogic';

import {firstWeekday} from './WhenPicker';

// The week to press in Your free times (HoursEditor.tsx): a row for every
// day, with its morning, its afternoon and its evening. One pressed says
// "Free", in words as well as in colour. One that is free for some of it,
// from exact times or from hours an older app saved, is filled for that much
// and says from when, or until when. The name of a day presses all of it, and
// the name of a part presses it on every day.
//
// The arrow keys move through it, the names included, and Tab leaves it: one
// tab stop, as the calendar of when everyone's free has.

const PART_NAMES: Record<Part, string> = {morning: 'Morning', afternoon: 'Afternoon', evening: 'Evening'};

// The days of a week in the reader's own order, short and in full.
export function weekdays(): Array<{day: number; short: string; name: string}> {
    const short = shortDays();
    const name = new Intl.DateTimeFormat(undefined, {weekday: 'long', timeZone: 'UTC'});

    // 7 January 2024 was a Sunday.
    return weekOrder(firstWeekday()).map((day) => ({day, short: short[day], name: name.format(Date.UTC(2024, 0, 7 + day, 12))}));
}

// What a part of a day says, and nothing where they are not free.
export function cellWords({state, since, until}: Cell): string {
    if (state !== 'some') {
        return state === 'all' ? 'Free' : '';
    }
    if (since) {
        return `from ${since}`;
    }

    return until ? `until ${until}` : 'Partly';
}

// The part of it that is free, filled where it is.
function filled({state, spans}: Cell): React.CSSProperties | undefined {
    if (state !== 'some') {
        return undefined;
    }

    const stops = spans.map(([from, to]) => {
        const [starts, ends] = [from, to].map((share) => `${Math.round(share * 1000) / 10}%`);

        return `transparent ${starts}, var(--vntv-week-some) ${starts}, var(--vntv-week-some) ${ends}, transparent ${ends}`;
    });

    return {backgroundImage: `linear-gradient(to right, ${stops.join(', ')})`};
}

const CHECKED = {all: true, some: 'mixed', none: false} as const;

// The same of all the parts a name presses.
function pressedOf(week: Week, cells: Array<{day: number; part: Part}>): boolean | 'mixed' {
    const states = new Set(cells.map(({day, part}) => cellOf(week, day, part).state));

    return states.size === 1 ? CHECKED[Array.from(states)[0]] : 'mixed';
}

export const FreeWeek: React.FC<{
    label: string;
    week: Week;
    onPress: (cells: Array<{day: number; part: Part}>) => void;
}> = ({label, week, onPress}) => {
    const days = React.useMemo(weekdays, []);

    // Where the Tab key stops: the first part there is to press, until the
    // arrows have moved. Row and column 0 are the names.
    const [at, setAt] = React.useState({row: 1, column: 1});
    const grid = React.useRef<HTMLDivElement | null>(null);
    const move = (event: React.KeyboardEvent) => {
        const by: Record<string, [number, number]> = {ArrowUp: [-1, 0], ArrowDown: [1, 0], ArrowLeft: [0, -1], ArrowRight: [0, 1]};
        const step = by[event.key];
        if (!step) {
            return;
        }

        event.preventDefault();
        event.stopPropagation();
        const row = Math.min(days.length, Math.max(0, at.row + step[0]));
        const column = Math.min(PARTS.length, Math.max(0, at.column + step[1]));
        if (row > 0 || column > 0) {
            grid.current?.querySelector<HTMLElement>(`[data-at="${row} ${column}"]`)?.focus();
        }
    };
    const place = (row: number, column: number) => ({
        'data-at': `${row} ${column}`,
        tabIndex: at.row === row && at.column === column ? 0 : -1,
        onFocus: () => setAt({row, column}),
    });

    return (
        <div
            ref={grid}
            className='vntv-week'
            role='grid'
            aria-label={label}
            onKeyDown={move}
        >
            <div
                className='vntv-week-row'
                role='row'
            >
                <span role='gridcell'/>
                {PARTS.map((part, index) => {
                    const {from, to} = partTimes(part);
                    const times = part === 'evening' ? `from ${from}` : `${from.replace(/^0/, '')}–${to}`;
                    const cells = days.map(({day}) => ({day, part}));

                    return (
                        <span
                            key={part}
                            className='vntv-week-cell'
                            role='columnheader'
                        >
                            <button
                                type='button'
                                className='vntv-week-name vntv-week-part'
                                aria-label={`Every ${part}, ${times}`}
                                aria-pressed={pressedOf(week, cells)}
                                title={`Every ${part}`}
                                {...place(0, index + 1)}
                                onClick={() => onPress(cells)}
                            >
                                <span>{PART_NAMES[part]}</span>
                                <span className='vntv-week-times'>{times}</span>
                            </button>
                        </span>
                    );
                })}
            </div>
            {days.map(({day, short, name}, row) => (
                <div
                    key={day}
                    className='vntv-week-row'
                    role='row'
                >
                    <span
                        className='vntv-week-cell'
                        role='rowheader'
                    >
                        <button
                            type='button'
                            className='vntv-week-name'
                            aria-label={`All of ${name}`}
                            aria-pressed={pressedOf(week, PARTS.map((part) => ({day, part})))}
                            title={`All of ${name}`}
                            {...place(row + 1, 0)}
                            onClick={() => onPress(PARTS.map((part) => ({day, part})))}
                        >{short}</button>
                    </span>
                    {PARTS.map((part, index) => {
                        const cell = cellOf(week, day, part);
                        const words = cellWords(cell);

                        return (
                            <span
                                key={part}
                                className='vntv-week-cell'
                                role='gridcell'
                            >
                                <button
                                    type='button'
                                    role='checkbox'
                                    className='vntv-week-press'
                                    data-state={cell.state}
                                    aria-checked={CHECKED[cell.state]}
                                    aria-label={`${name} ${part}${cell.state === 'some' ? `, ${words}` : ''}`}
                                    style={filled(cell)}
                                    {...place(row + 1, index + 1)}
                                    onClick={() => onPress([{day, part}])}
                                >{words}</button>
                            </span>
                        );
                    })}
                </div>
            ))}
        </div>
    );
};
