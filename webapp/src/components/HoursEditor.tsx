import React from 'react';

import {removeMyHours, saveMyHours} from '../client';
import {useFocusHome} from '../focusHome';
import {
    anotherRow,
    bodyOf,
    changedFrom,
    draftOf,
    elsewhere,
    endsNextDay,
    holidayBounds,
    holidayDates,
    maySave,
    MOST_HOLIDAYS,
    MOST_SHIFTS,
    needs,
    newHoliday,
    pressed,
    sameZone,
    weekIn,
    withDay,
    withExact,
    withFirst,
    withoutExact,
    withRows,
    zoneList,
    zoneWords,
} from '../hoursLogic';
import {composing} from '../keys';
import {clockTime, dateOf, dayMonth, noonOf, spokenDay, viewerZone} from '../time';
import {useTwoClicks} from '../twoClicks';
import type {DaysOff, WorkHours, WorkShift} from '../types';

import {FreeWeek, weekdays} from './FreeWeek';
import {ChevronIcon, CloseIcon} from './icons';
import {WhenPicker} from './WhenPicker';
import {ZonePicker} from './ZonePicker';

// When the reader is free: a week to press (FreeWeek.tsx), and under it, for
// whoever wants more than that, the holidays and the time zone
// (contract/README.md, "Work hours and free times"). The sheet around it is
// PlanSheet.tsx's, with an arrow back.
//
// It asks when they are free, and nowhere when they are not: that is what
// people took the hours it asked for until 4.15.0 to be. Exact times, which
// few want, take the week's place while they are open, and are of when they
// are free as well.
//
// Nothing here is typed: the days are toggles, the times are the planning
// form's clock and the holidays its calendar, and one of those is open at a
// time, under what opened it. Nothing is kept until Save, and the sheet asks
// before it throws away what was changed. Nothing changes while a save is on
// its way: it would be lost when the save lands and the editor goes.

export const HOURS_TITLE = 'Your free times';
export const HOURS_ASK = 'Pick when you’re usually free. It repeats every week.';
export const HOURS_NOTE = 'Others only see that you added these, whether you’re free or on holiday at a time, and your local time.';

// What leaving would lose: changes, or the answer to a save on its way.
export type Held = '' | 'changes' | 'save';

type Props = {
    // The sheet's, for the ids of what is in it.
    id: string;
    saved: WorkHours;

    // Kept up to date for the sheet, which has the ways out.
    held: React.MutableRefObject<Held>;

    // Saved, true, or removed, false; and whether that made them counted.
    onSaved: (set: boolean, first: boolean) => void;
};

// What is open: one of a block's two times, one of a holiday's two days, its
// time zone, or the time zone of the hours.
type Open =
    {kind: 'zone'} |
    {kind: 'from' | 'to' | 'first' | 'last' | 'there'; index: number} |
    null;

// A day with no clock change in it, for the clock to be read on: only its
// hour and minute are taken.
const CLOCK_DAY: [number, number, number] = [2024, 0, 10];

const clockAt = (time: string) => new Date(...CLOCK_DAY, Number(time.slice(0, 2)), Number(time.slice(3, 5))).getTime();
const timeAt = (at: number) => {
    const on = new Date(at);

    return `${String(on.getHours()).padStart(2, '0')}:${String(on.getMinutes()).padStart(2, '0')}`;
};

// A day of a calendar with no zone, as the picker's own dates are: the
// browser's.
const localDay = (date: string, hour = 0) => new Date(Number(date.slice(0, 4)), Number(date.slice(5, 7)) - 1, Number(date.slice(8)), hour).getTime();

// Every zone the browser knows; an older one that will not say knows its own.
function knownZones(): string[] {
    const intl = Intl as typeof Intl & {supportedValuesOf?: (key: string) => string[]};

    try {
        return intl.supportedValuesOf ? intl.supportedValuesOf('timeZone') : [];
    } catch {
        return [];
    }
}

const AWAY_OR_FREE = [{away: true, label: 'Away'}, {away: false, label: 'Free all day'}];

export const HoursEditor: React.FC<Props> = ({id, saved, held, onSaved}) => {
    const device = viewerZone() || 'UTC';
    const [first] = React.useState(() => draftOf(saved, device));
    const [draft, setDraft] = React.useState(first);
    const [open, setOpen] = React.useState<Open>(null);
    const [busy, setBusy] = React.useState<'' | 'save' | 'remove'>('');
    const [error, setError] = React.useState('');
    const twice = useTwoClicks();

    // What was wrong with a save is no longer said of hours changed since.
    React.useEffect(() => setError(''), [draft]);
    const zones = React.useMemo(() => zoneList(knownZones().concat(saved.zone || []), device), [saved.zone, device]);

    const [now, setNow] = React.useState(() => Date.now());
    React.useEffect(() => {
        const timer = window.setInterval(() => setNow(Date.now()), 15000);

        return () => window.clearInterval(timer);
    }, []);

    const alive = React.useRef(true);
    React.useEffect(() => {
        alive.current = true;

        return () => {
            alive.current = false;
        };
    }, []);

    // The button that opened what is open, which focus goes back to; and, for
    // a row taken away with focus on it, the button that adds another, or the
    // last row once that button has gone, with as many as there may be.
    const opener = React.useRef<HTMLButtonElement | null>(null);
    const zoneRef = React.useRef<HTMLButtonElement | null>(null);
    const shiftsRef = React.useRef<HTMLDivElement | null>(null);
    const holidaysRef = React.useRef<HTMLDivElement | null>(null);
    const home = React.useRef(shiftsRef);
    const keepFocus = useFocusHome(() => home.current.current?.querySelector<HTMLElement>('[data-more]') ||
        home.current.current?.querySelector<HTMLElement>('.vntv-hours-row:last-of-type button') || null);

    const toggle = (next: NonNullable<Open>, event: React.MouseEvent<HTMLButtonElement>) => {
        opener.current = event.currentTarget;
        setOpen(isOpen(next) ? null : next);
    };
    const close = () => {
        setOpen(null);
        opener.current?.focus();
    };
    const isOpen = (which: NonNullable<Open>) => Boolean(open && open.kind === which.kind &&
        ('index' in open ? open.index : -1) === ('index' in which ? which.index : -1));

    const changeRows = (change: (rows: WorkShift[]) => WorkShift[]) =>
        setDraft((was) => withRows(was, change(was.exact || [])));
    const changeOff = (index: number, off: DaysOff) =>
        setDraft((was) => ({...was, off: was.off.map((other, at) => (at === index ? off : other))}));

    const ready = maySave(saved, first, draft) && busy === '';
    const changed = changedFrom(first, draft);
    React.useEffect(() => {
        held.current = busy === '' ? (changed ? 'changes' : '') : 'save';

        return () => {
            held.current = '';
        };
    }, [held, busy, changed]);
    const missing = needs(draft);
    const missingId = `${id}-missing`;
    const week = React.useMemo(() => weekIn(draft), [draft]);
    const {exact} = draft;

    // From the week to the exact times and back, with focus on the way back
    // again: the button is the same one.
    const swap = () => {
        setOpen(null);
        setDraft(exact ? withoutExact : withExact);
    };
    const send = (kind: 'save' | 'remove') => {
        setBusy(kind);
        setError('');
        const sending: Promise<unknown> = kind === 'save' ? saveMyHours(bodyOf(draft)) : removeMyHours();
        sending.then(() => {
            if (alive.current) {
                onSaved(kind === 'save', kind === 'save' && !saved.set);
            }
        }, (reason: unknown) => {
            if (alive.current) {
                setBusy('');
                setError(reason instanceof Error ? reason.message : String(reason));
            }
        });
    };

    // What opens in a sheet that scrolls comes into sight whole.
    const root = React.useRef<HTMLDivElement>(null);
    const opened = open ? `${open.kind} ${'index' in open ? open.index : ''}` : '';
    React.useEffect(() => {
        if (opened !== '') {
            root.current?.querySelector('.vntv-pop, .vntv-zones')?.scrollIntoView?.({block: 'nearest'});
        }
    }, [opened]);

    const {city} = zoneWords(draft.zone);
    const removeWords = twice.armed === 'remove' ? 'Remove your free times?' : (busy === 'remove' ? 'Removing…' : 'Remove my free times');

    return (
        <div
            ref={root}
            className='vntv-hours'
            onFocus={keepFocus.onFocus}
            onBlur={keepFocus.onBlur}

            // Escape closes what is open first; with nothing open the sheet
            // takes it, and goes back.
            onKeyDown={(event) => {
                if (event.key === 'Escape' && open && !composing(event)) {
                    event.preventDefault();
                    event.stopPropagation();
                    close();
                }
            }}
        >
            {sameZone(draft.zone, device) ? null : (
                <p
                    className='vntv-hours-device'
                    inert={busy !== ''}
                >
                    {`These are ${zoneWords(draft.zone).city} times, and this device is in ${zoneWords(device).city}.`}
                    <button
                        type='button'
                        className='vntv-pill'
                        aria-label={`Use ${zoneWords(device).city} times`}
                        onClick={() => {
                            setDraft((was) => ({...was, zone: device}));
                            setOpen(null);
                            zoneRef.current?.focus({preventScroll: true});
                        }}
                    >{`Use ${zoneWords(device).city}`}</button>
                </p>
            )}

            <div
                ref={shiftsRef}
                className='vntv-hours-part'
                inert={busy !== ''}
            >
                {exact ? exact.map((row, index) => (
                    <TimesRow
                        key={index}
                        row={row}
                        openEnd={(['from', 'to'] as const).find((end) => isOpen({kind: end, index})) || ''}
                        onToggle={(end, event) => toggle({kind: end, index}, event)}
                        onChange={(next) => changeRows((rows) => rows.map((other, at) => (at === index ? next : other)))}
                        onClose={close}
                        onRemove={exact.length > 1 ? () => {
                            home.current = shiftsRef;
                            setOpen(null);
                            changeRows((rows) => rows.filter((_, at) => at !== index));
                        } : undefined}
                    />
                )) : (
                    <FreeWeek
                        label={HOURS_ASK}
                        week={week}
                        onPress={(cells) => setDraft((was) => pressed(was, cells))}
                    />
                )}
                <div className='vntv-hours-ways'>
                    {exact && exact.length < MOST_SHIFTS ? (
                        <button
                            type='button'
                            className='vntv-hours-add'
                            data-more={true}
                            onClick={() => {
                                home.current = shiftsRef;
                                setOpen(null);
                                changeRows((rows) => rows.concat(anotherRow()));
                            }}
                        >{'Add other times'}</button>
                    ) : null}
                    <button
                        type='button'
                        className='vntv-hours-swap'
                        onClick={swap}
                    >{exact ? 'Back to the week' : 'Set exact times'}</button>
                </div>
            </div>

            <div
                ref={holidaysRef}
                className='vntv-hours-part vntv-hours-under'
                inert={busy !== ''}
            >
                {draft.off.length > 0 ? <p className='vntv-accounts-heading'>{'Holidays'}</p> : null}
                {draft.off.map((off, index) => (
                    <HolidayRow
                        key={index}
                        off={off}
                        zone={draft.zone}
                        zones={zones}
                        now={now}
                        open={(['first', 'last', 'there'] as const).find((kind) => isOpen({kind, index})) || ''}
                        onOpen={(kind, event) => {
                            if (event) {
                                toggle({kind, index}, event);
                            } else {
                                setOpen({kind, index});
                            }
                        }}
                        onChange={(next) => {
                            changeOff(index, next);
                            if (next.away && isOpen({kind: 'there', index})) {
                                setOpen(null);
                            }
                        }}
                        onClose={close}
                        onRemove={() => {
                            home.current = holidaysRef;
                            setOpen(null);
                            setDraft((was) => ({...was, off: was.off.filter((_, at) => at !== index)}));
                        }}
                    />
                ))}
                {draft.off.length < MOST_HOLIDAYS ? (
                    <p className='vntv-hours-line'>
                        {draft.off.length === 0 ? <span>{'Going away?'}</span> : null}
                        <button
                            type='button'
                            className='vntv-hours-add'
                            data-more={true}
                            onClick={() => {
                                home.current = holidaysRef;
                                setOpen(null);
                                setDraft((was) => ({...was, off: was.off.concat(newHoliday(Date.now(), was.zone))}));
                            }}
                        >{'Add a holiday'}</button>
                    </p>
                ) : null}
                <p className='vntv-hours-line'>
                    <span>{`In ${city} time, ${clockTime(now, draft.zone)} now`}</span>
                    <button
                        ref={zoneRef}
                        type='button'
                        className='vntv-hours-add'
                        aria-label='Change the time zone'
                        aria-expanded={isOpen({kind: 'zone'})}
                        onClick={(event) => toggle({kind: 'zone'}, event)}
                    >{'Change'}</button>
                </p>
                {isOpen({kind: 'zone'}) ? (
                    <ZonePicker
                        zones={zones}
                        chosen={draft.zone}
                        now={now}
                        onPick={(zone) => {
                            setDraft((was) => ({...was, zone}));
                            close();
                        }}
                    />
                ) : null}
                <p className='vntv-hours-hint'>{HOURS_NOTE}</p>
            </div>

            <div className='vntv-hours-foot'>
                {error === '' ? null : (
                    <span
                        className='vntv-hint vntv-notice-error vntv-hours-failed'
                        role='alert'
                    >{error}</span>
                )}
                <button
                    type='button'
                    className='vntv-sheet-primary'
                    disabled={!ready && busy === ''}
                    aria-disabled={busy === '' ? undefined : true}
                    aria-describedby={missing === '' ? undefined : missingId}
                    onClick={() => {
                        if (ready) {
                            send('save');
                        }
                    }}
                >{busy === 'save' ? 'Saving…' : 'Save'}</button>
                {missing === '' ? null : (
                    <p
                        id={missingId}
                        className='vntv-hours-hint'
                    >{missing}</p>
                )}
                {saved.set ? (
                    <button
                        type='button'
                        className='vntv-hours-remove-all'
                        data-armed={twice.armed === 'remove' ? 'true' : undefined}
                        aria-disabled={busy === '' ? undefined : true}
                        onClick={(event) => {
                            if (busy === '' && twice.press('remove', event)) {
                                send('remove');
                            }
                        }}
                    >{removeWords}</button>
                ) : null}
            </div>
        </div>
    );
};

const RemoveButton: React.FC<{label: string; onPress: () => void}> = ({label, onPress}) => (
    <button
        type='button'
        className='vntv-hours-remove'
        aria-label={label}
        title={label}
        onClick={onPress}
    ><CloseIcon size={12}/></button>
);

// One row of exact times: the days, by name, in the reader's own week, and
// from when until when they are free on them.
const TimesRow: React.FC<{
    row: WorkShift;
    openEnd: 'from' | 'to' | '';
    onToggle: (end: 'from' | 'to', event: React.MouseEvent<HTMLButtonElement>) => void;
    onChange: (next: WorkShift) => void;
    onClose: () => void;

    // None for the only one there is.
    onRemove?: () => void;
}> = ({row, openEnd, onToggle, onChange, onClose, onRemove}) => {
    const days = React.useMemo(weekdays, []);

    const time = (end: 'from' | 'to', words: string) => (
        <button
            type='button'
            className='vntv-when-button vntv-hours-time'
            aria-label={`Free ${words} ${row[end]}`}
            aria-expanded={openEnd === end}
            onClick={(event) => onToggle(end, event)}
        >{row[end]}</button>
    );

    return (
        <div
            className='vntv-hours-row vntv-hours-exact'
            role='group'
            aria-label='Free times'
        >
            <div
                className='vntv-hours-days'
                role='group'
                aria-label='Days'
            >
                {days.map(({day, short, name}) => (
                    <button
                        key={day}
                        type='button'
                        className='vntv-hours-day'
                        aria-label={name}
                        aria-pressed={row.days.includes(day)}
                        onClick={() => onChange(withDay(row, day))}
                    >{short}</button>
                ))}
            </div>
            <div className='vntv-hours-times'>
                {time('from', 'from')}
                <span aria-hidden={true}>{'to'}</span>
                {time('to', 'to')}
                {endsNextDay(row) ? <span className='vntv-hours-next'>{'next day'}</span> : null}
            </div>
            {onRemove ? (
                <RemoveButton
                    label='Remove these times'
                    onPress={onRemove}
                />
            ) : null}
            {openEnd === '' ? null : (
                <WhenPicker
                    key={openEnd}
                    only='time'
                    head={<span className='vntv-hours-end'>{openEnd === 'from' ? 'Free from' : 'Free to'}</span>}
                    value={clockAt(row[openEnd])}
                    earliest={clockAt('00:00')}
                    latest={clockAt('23:59')}
                    onChange={(at) => onChange({...row, [openEnd]: timeAt(at)})}
                    onClose={onClose}
                />
            )}
        </div>
    );
};

// One holiday: its days, whether they are up for plans, and, when they are,
// where they are spent when that is on another clock.
const HolidayRow: React.FC<{
    off: DaysOff;
    zone: string;
    zones: string[];
    now: number;
    open: 'first' | 'last' | 'there' | '';
    onOpen: (kind: 'first' | 'last' | 'there', event?: React.MouseEvent<HTMLButtonElement>) => void;
    onChange: (next: DaysOff) => void;
    onClose: () => void;
    onRemove: () => void;
}> = ({off, zone, zones, now, open, onOpen, onChange, onClose, onRemove}) => {
    const segments = React.useRef<Array<HTMLButtonElement | null>>([]);
    const others = React.useMemo(() => zones.filter((other) => !sameZone(other, zone)), [zones, zone]);
    const dates = holidayDates(off);
    const there = elsewhere(off, zone) ? off.zone || '' : '';
    const dayOpen = open === 'first' || open === 'last' ? open : '';
    const bounds = dayOpen === '' ? null : holidayBounds(off, dayOpen, now, zone);

    const end = (kind: 'first' | 'last', words: string) => (
        <button
            type='button'
            className='vntv-pop-tab'
            aria-pressed={open === kind}
            onClick={() => onOpen(kind)}
        >{`${words}, ${dayMonth(noonOf(off[kind]), 'UTC')}`}</button>
    );

    return (
        <div
            className='vntv-hours-row'
            role='group'
            aria-label={`Holiday, ${dates}`}
        >
            <div className='vntv-hours-main'>
                <button
                    type='button'
                    className='vntv-when-button vntv-hours-dates'
                    aria-label={off.first === off.last ? spokenDay(noonOf(off.first), 'UTC') :
                        `From ${spokenDay(noonOf(off.first), 'UTC')} to ${spokenDay(noonOf(off.last), 'UTC')}`}
                    aria-expanded={dayOpen !== ''}
                    onClick={(event) => (dayOpen === '' ? onOpen('first', event) : onClose())}
                >{dates}</button>
                <div className='vntv-hours-how'>
                    <div
                        className='vntv-segments vntv-hours-segments'
                        role='radiogroup'
                        aria-label='Free or away'
                        onKeyDown={(event) => {
                            if (!['ArrowLeft', 'ArrowRight', 'ArrowUp', 'ArrowDown'].includes(event.key)) {
                                return;
                            }
                            event.preventDefault();
                            onChange({...off, away: !off.away});
                            segments.current[off.away ? 1 : 0]?.focus();
                        }}
                    >
                        {AWAY_OR_FREE.map(({away, label}, index) => (
                            <button
                                key={label}
                                ref={(element) => {
                                    segments.current[index] = element;
                                }}
                                type='button'
                                role='radio'
                                className='vntv-segment'
                                tabIndex={off.away === away ? 0 : -1}
                                aria-checked={off.away === away}
                                onClick={() => onChange({...off, away})}
                            >{label}</button>
                        ))}
                    </div>
                    {off.away ? null : (
                        <button
                            type='button'
                            className='vntv-hours-there'
                            aria-expanded={open === 'there'}
                            onClick={(event) => onOpen('there', event)}
                        >
                            <span className='vntv-hours-where'>{there === '' ? 'Another time zone' : `in ${zoneWords(there).city}`}</span>
                            <span
                                className='vntv-hours-chevron'
                                aria-hidden={true}
                            ><ChevronIcon size={10}/></span>
                        </button>
                    )}
                </div>
            </div>
            <RemoveButton
                label={`Remove the holiday, ${dates}`}
                onPress={onRemove}
            />
            {dayOpen !== '' && bounds ? (
                <WhenPicker
                    only='day'
                    head={(
                        <>
                            {end('first', 'First day')}
                            {end('last', 'Last day')}
                        </>
                    )}
                    value={localDay(off[dayOpen], 12)}
                    earliest={localDay(bounds.from)}
                    latest={localDay(bounds.to, 12)}
                    between={[localDay(off.first), localDay(off.last)]}
                    onChange={(at) => {
                        const date = dateOf(at, undefined);
                        if (dayOpen === 'first') {
                            onChange(withFirst(off, date));
                            onOpen('last');
                        } else {
                            onChange({...off, last: date});
                            onClose();
                        }
                    }}
                    onClose={onClose}
                />
            ) : null}
            {open === 'there' ? (
                <ZonePicker
                    zones={others}
                    chosen={there}
                    now={now}
                    same={true}
                    onPick={(next) => {
                        const {zone: _, ...rest} = off;
                        onChange(next === '' ? rest : {...rest, zone: next});
                        onClose();
                    }}
                />
            ) : null}
        </div>
    );
};
