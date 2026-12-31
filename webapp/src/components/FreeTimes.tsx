import React from 'react';

import {askedOf, askedQuiet, askedWords, betterWords, cellName, cellState, chosenDay, enoughPeople, freeWords, insteadWords, notCounted, quietWords, startWords, stepCell, stretchWords} from '../freeTimesLogic';
import {clockTime, noonOf, viewerZone} from '../time';
import type {FreeTimes} from '../types';

// When everyone's free, in the sheet behind the calendar in the bar
// (contract/README.md, "Work hours and free times"): two weeks with the best
// time to start on each day. The server works all of it out; the words are
// freeTimesLogic.ts's.
//
// Under a form, a day pressed puts its time in, and the line under the time
// there says what there is to say (FreeAskedLine). With no form, the line is
// under the days.
//
// The arrow keys move through the days, as in any calendar, and Tab leaves
// it: one tab stop, on the day chosen until the arrows have moved.

export const FREE_TITLE = 'When everyone’s free';

// The way into the reader's own: quiet once they have said when they are free,
// and until then the panel's main button under a line that says why, since
// the rest of it is worth little without them (FreeAdd below).
export const HoursButton: React.FC<{
    set: boolean;
    busy: boolean;
    onPress: () => void;
    buttonRef: React.Ref<HTMLButtonElement>;
}> = ({set, busy, onPress, buttonRef}) => (
    <button
        ref={buttonRef}
        type='button'
        className={set ? 'vntv-pill vntv-pill-muted vntv-free-hours' : 'vntv-sheet-primary vntv-free-hours'}
        aria-disabled={busy ? true : undefined}
        onClick={() => {
            if (!busy) {
                onPress();
            }
        }}
    >{set ? 'Your free times' : 'Add your free times'}</button>
);

// What stands in place of the days, or over them for a reader who is not
// counted, with their way in under it. Nothing else says it, so nobody has to
// find a small button to be asked.
export const FreeAdd: React.FC<{view: FreeTimes; me: string; children: React.ReactNode}> = ({view, me, children}) => (
    <div className='vntv-free-add'>
        <p className='vntv-free-instead'>{notCounted(view, me)}</p>
        {children}
    </div>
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

// What the days' colours mean, and, over a form, what a press does.
const FreeKey: React.FC<{press: boolean}> = ({press}) => (
    <p className='vntv-free-key'>
        <span><i data-state='all'/>{'Everyone’s free'}</span>
        <span><i data-state='some'/>{'Some can’t'}</span>
        {press ? <span>{'Pick a day to use its time'}</span> : null}
    </p>
);

type CardProps = {
    view: FreeTimes;
    me: string;

    // The time in the form, and what puts a day's own there. Neither where
    // there is no form.
    at?: number;
    onTake?: (start: number) => void;

    // Whether the reader is asked for theirs over it (FreeAdd), which says
    // already that there is nobody yet.
    asking?: boolean;
};

export const FreeCalendar: React.FC<CardProps> = ({view, me, at, onTake, asking = false}) => {
    const zone = viewerZone();
    const crew = {people: view.people, me};

    // The day pressed: the one whose time is in the form, or, with no form,
    // the one pressed last, the server's pick until then.
    const [day, setDay] = React.useState('');
    const suggested = chosenDay(view, day);
    const chosen = onTake ? view.days.find((item) => item.best && item.best.start === at) : suggested;

    // Which cell the Tab key stops at: where the arrows are, or the one
    // chosen.
    const [focused, setFocused] = React.useState(-1);
    const grid = React.useRef<HTMLDivElement | null>(null);
    const chosenIndex = Math.max(0, view.days.findIndex((item) => item === (chosen || suggested)));
    const stop = focused >= 0 && focused < view.days.length ? focused : chosenIndex;

    const names = React.useMemo(() => {
        const format = new Intl.DateTimeFormat(undefined, {weekday: 'short', timeZone: 'UTC'});

        return view.days.slice(0, 7).map(({date}) => format.format(noonOf(date)));
    }, [view.days]);

    const instead = insteadWords(view, me);
    if (instead !== '') {
        return asking && !enoughPeople(view) ? null : <p className='vntv-free-instead'>{instead}</p>;
    }

    const said = onTake ? undefined : chosen?.best;
    const quiet = said ? quietWords(said, said.start, crew, zone) : '';
    const move = (event: React.KeyboardEvent) => {
        if (!['ArrowLeft', 'ArrowRight', 'ArrowUp', 'ArrowDown', 'Home', 'End'].includes(event.key)) {
            return;
        }

        event.preventDefault();
        event.stopPropagation();
        const next = stepCell(stop, event.key, view.days.length);
        setFocused(next);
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
                        setFocused(-1);
                    }
                }}
            >
                <div
                    className='vntv-free-week'
                    aria-hidden={true}
                >
                    {names.map((name, index) => (
                        <span
                            key={index}
                            className='vntv-free-name'
                        >{name}</span>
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
                            const name = cellName(item, crew, zone);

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
                                        aria-label={name}
                                        title={name}
                                        aria-pressed={item === chosen}
                                        aria-disabled={start === undefined ? true : undefined}
                                        tabIndex={from + offset === stop ? 0 : -1}
                                        onClick={() => {
                                            if (start !== undefined) {
                                                (onTake || (() => setDay(item.date)))(start);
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
            <FreeKey press={Boolean(onTake)}/>
            {said ? (
                <div
                    className='vntv-free-said'
                    role='status'
                >
                    <p className='vntv-free-line'>
                        <b>{startWords(said, zone)}</b>
                        <span>{freeWords(said, crew)}</span>
                        <span className='vntv-free-stretch'>{stretchWords(said, zone)}</span>
                    </p>
                    {quiet === '' ? null : <p className='vntv-free-quiet'><Quiet words={quiet}/></p>}
                </div>
            ) : null}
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
    const quiet = asked ? askedQuiet(asked, crew, zone) : '';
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
