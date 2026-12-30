import React from 'react';

import {askedOf, askedWords, betterWords, cellName, cellState, chosenDay, enoughPeople, freeWords, insteadWords, quietWords, startWords, stepCell, stretchWords} from '../freeTimesLogic';
import {clockTime, noonOf, viewerZone} from '../time';
import type {FreeTimes} from '../types';

// When everyone's free, in the sheet behind the calendar in the bar
// (contract/README.md, "Work hours and free times"): two weeks with the best
// time to start on each day, and a line about the day chosen. The server
// works all of it out; the words are freeTimesLogic.ts's.
//
// The arrow keys move through the days, as in any calendar, and Tab leaves
// it: one tab stop, on the day chosen until the arrows have moved.

export const FREE_TITLE = 'When everyone’s free';

// The way into the reader's own hours: quiet once they have some, and in the
// accent until then, since the rest of it is worth little without them.
export const HoursButton: React.FC<{
    set: boolean;
    busy: boolean;
    onPress: () => void;
    buttonRef: React.Ref<HTMLButtonElement>;
}> = ({set, busy, onPress, buttonRef}) => (
    <button
        ref={buttonRef}
        type='button'
        className={set ? 'vntv-pill vntv-pill-muted vntv-free-hours' : 'vntv-pill vntv-free-hours'}
        aria-disabled={busy ? true : undefined}
        onClick={() => {
            if (!busy) {
                onPress();
            }
        }}
    >{set ? 'Your hours' : 'Add your hours'}</button>
);

// The holidays and the clocks: each one whole on its line, where it fits.
const Quiet: React.FC<{words: string}> = ({words}) => (
    <>
        {words.split(' · ').map((piece, index) => (
            <React.Fragment key={index}>
                {index === 0 ? '' : '\u00a0· '}
                <span className='vntv-free-piece'>{piece}</span>
            </React.Fragment>
        ))}
    </>
);

type CardProps = {
    view: FreeTimes;
    me: string;

    // The day of the time in the form, once somebody has chosen one there;
    // '' until then.
    day: string;

    // A day pressed: its date, and the time to start.
    onTake: (date: string, start: number) => void;
};

export const FreeCalendar: React.FC<CardProps> = ({view, me, day, onTake}) => {
    const zone = viewerZone();
    const crew = {people: view.people, me};
    const chosen = chosenDay(view, day);
    const best = chosen?.best;

    // Which cell the Tab key stops at: where the arrows are, or the one
    // chosen.
    const [at, setAt] = React.useState(-1);
    const grid = React.useRef<HTMLDivElement | null>(null);
    const chosenIndex = Math.max(0, view.days.findIndex((item) => item === chosen));
    const stop = at >= 0 && at < view.days.length ? at : chosenIndex;

    const letters = React.useMemo(() => {
        const format = new Intl.DateTimeFormat(undefined, {weekday: 'narrow', timeZone: 'UTC'});

        return view.days.slice(0, 7).map(({date}) => format.format(noonOf(date)));
    }, [view.days]);

    const instead = insteadWords(view, me);
    if (instead !== '' || !best) {
        return <p className='vntv-free-instead'>{instead}</p>;
    }

    const quiet = quietWords(best, best.start, crew, zone);
    const move = (event: React.KeyboardEvent) => {
        if (!['ArrowLeft', 'ArrowRight', 'ArrowUp', 'ArrowDown', 'Home', 'End'].includes(event.key)) {
            return;
        }

        event.preventDefault();
        event.stopPropagation();
        const next = stepCell(stop, event.key, view.days.length);
        setAt(next);
        grid.current?.querySelectorAll<HTMLElement>('.vntv-free-day')[next]?.focus();
    };

    return (
        <>
            <div
                ref={grid}
                className='vntv-free-days'
                role='grid'
                aria-label={FREE_TITLE}
                onKeyDown={move}
                onBlur={(event) => {
                    if (!event.currentTarget.contains(event.relatedTarget as Node | null)) {
                        setAt(-1);
                    }
                }}
            >
                <div
                    className='vntv-free-week'
                    aria-hidden={true}
                >
                    {letters.map((letter, index) => (
                        <span
                            key={index}
                            className='vntv-cal-letter'
                        >{letter}</span>
                    ))}
                </div>
                {[0, 7].map((from) => (
                    <div
                        key={from}
                        className='vntv-free-week'
                        role='row'
                    >
                        {view.days.slice(from, from + 7).map((item, offset) => {
                            const start = item.best?.start;

                            return (
                                <span
                                    key={item.date}
                                    role='gridcell'
                                    className='vntv-free-cell'
                                >
                                    <button
                                        type='button'
                                        className='vntv-free-day'
                                        data-state={cellState(item)}
                                        aria-label={cellName(item, crew, zone)}
                                        aria-pressed={item === chosen}
                                        aria-disabled={start === undefined ? true : undefined}
                                        tabIndex={from + offset === stop ? 0 : -1}
                                        onClick={() => {
                                            if (start !== undefined) {
                                                onTake(item.date, start);
                                            }
                                        }}
                                    >
                                        <span>{Number(item.date.slice(8))}</span>
                                        {start === undefined ? null : <span className='vntv-free-time'>{clockTime(start, zone)}</span>}
                                    </button>
                                </span>
                            );
                        })}
                    </div>
                ))}
            </div>
            <div className='vntv-free-said'>
                <p className='vntv-free-line'>
                    <b>{startWords(best, zone)}</b>
                    <span>{freeWords(best, crew)}</span>
                    <span className='vntv-free-stretch'>{stretchWords(best, zone)}</span>
                </p>
                {quiet === '' ? null : <p className='vntv-free-quiet'><Quiet words={quiet}/></p>}
            </div>
        </>
    );
};

// Under the time in the planning form: who isn't free then, and a time close
// by that suits more people, one press away. It keeps nobody from saving.
//
// Its line is there, empty, from the first answer on, so that the form does
// not move under the hand choosing a time; and once the better time is
// taken, the room its button had is kept until another time is chosen.
export const FreeAskedLine: React.FC<{
    view: FreeTimes;
    me: string;
    at: number;
    now: number;
    onTake: (start: number) => void;
}> = ({view, me, at, now, onTake}) => {
    const box = React.useRef<HTMLDivElement | null>(null);
    const [kept, setKept] = React.useState({at: 0, height: 0});
    if (!enoughPeople(view)) {
        return null;
    }

    const zone = viewerZone();
    const crew = {people: view.people, me};
    const asked = askedOf(view, at);
    const quiet = asked ? quietWords(asked, asked.start, crew, zone) : '';
    const better = asked?.better;

    return (
        <div
            ref={box}
            className='vntv-free-asked'
            style={kept.at === at ? {minHeight: kept.height} : undefined}
        >
            <p
                className='vntv-free-asked-line'
                role='status'
            >
                {asked ? <span className='vntv-free-piece'>{askedWords(asked, crew)}</span> : null}
                {quiet === '' ? null : (
                    <span className='vntv-free-quiet'>
                        {'\u00a0· '}
                        <Quiet words={quiet}/>
                    </span>
                )}
            </p>
            {better ? (
                <button
                    type='button'
                    className='vntv-pill vntv-free-better'
                    onClick={() => {
                        setKept({at: better.start, height: box.current?.offsetHeight || 0});
                        onTake(better.start);
                    }}
                >
                    <span className='vntv-sr-only'>{'Take '}</span>
                    {betterWords(better, crew, zone, now)}
                </button>
            ) : null}
        </div>
    );
};
