import React from 'react';

import {removeMyHours, saveMyHours} from '../client';
import {useFocusHome} from '../focusHome';
import {
    anotherShift,
    bodyOf,
    changedFrom,
    daysChosen,
    draftOf,
    elsewhere,
    endsNextDay,
    holidayBounds,
    holidayDates,
    maySave,
    MOST_HOLIDAYS,
    MOST_SHIFTS,
    newHoliday,
    sameZone,
    weekOrder,
    withDay,
    withFirst,
    zoneList,
    zoneWords,
} from '../hoursLogic';
import {composing} from '../keys';
import {clockTime, dateOf, dayMonth, noonOf, spokenDay, viewerZone} from '../time';
import {useTwoClicks} from '../twoClicks';
import type {DaysOff, WorkHours, WorkShift} from '../types';

import {ChevronIcon, CloseIcon} from './icons';
import {firstWeekday, WhenPicker} from './WhenPicker';
import {ZonePicker} from './ZonePicker';

// The reader's own work hours: the time zone, the hours as days and a time of
// day, and the holidays (contract/README.md, "Work hours and free times").
// The sheet around it is PlanSheet.tsx's, with an arrow back.
//
// Nothing here is typed: the days are toggles, the times are the planning
// form's clock and the holidays its calendar, and one of those is open at a
// time, under what opened it. Nothing is kept until Save, and the sheet asks
// before it throws away what was changed. Nothing changes while a save is on
// its way: it would be lost when the save lands and the editor goes.

export const HOURS_TITLE = 'Your hours';
export const HOURS_NOTE = 'Others see when you’re free or on holiday and your local time, never your hours.';

// What leaving would lose: changes, or the answer to a save on its way.
export type Held = '' | 'changes' | 'save';

type Props = {
    // The sheet's, for the ids of what is in it.
    id: string;
    saved: WorkHours;

    // Kept up to date for the sheet, which has the ways out.
    held: React.MutableRefObject<Held>;

    // Saved, true, or removed, false.
    onSaved: (set: boolean) => void;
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

const FREE_OR_AWAY = [{away: false, label: 'Free'}, {away: true, label: 'Away'}];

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
    const keepFocus = useFocusHome(() => home.current.current?.querySelector<HTMLElement>('.vntv-hours-add') ||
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

    const changeShift = (index: number, shift: WorkShift) =>
        setDraft((was) => ({...was, shifts: was.shifts.map((other, at) => (at === index ? shift : other))}));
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
    const needsDays = !daysChosen(draft);
    const needsDaysId = `${id}-days`;
    const send = (kind: 'save' | 'remove') => {
        setBusy(kind);
        setError('');
        const sending: Promise<unknown> = kind === 'save' ? saveMyHours(bodyOf(draft)) : removeMyHours();
        sending.then(() => {
            if (alive.current) {
                onSaved(kind === 'save');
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

    const {city, region} = zoneWords(draft.zone);
    const removeWords = twice.armed === 'remove' ? 'Remove your hours?' : (busy === 'remove' ? 'Removing…' : 'Remove my hours');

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
            <div
                className='vntv-hours-part'
                inert={busy !== ''}
            >
                <button
                    ref={zoneRef}
                    type='button'
                    className='vntv-when-button vntv-hours-zone'
                    aria-expanded={isOpen({kind: 'zone'})}
                    onClick={(event) => toggle({kind: 'zone'}, event)}
                >
                    <span className='vntv-hours-zone-label'>{'Time zone'}</span>
                    <span className='vntv-zone-name'>
                        {city}
                        {region === '' ? null : <span className='vntv-zone-region'>{` ${region}`}</span>}
                    </span>
                    <span className='vntv-zone-time'>{clockTime(now, draft.zone)}</span>
                    <span
                        className='vntv-hours-chevron'
                        aria-hidden={true}
                    ><ChevronIcon size={12}/></span>
                </button>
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
                {sameZone(draft.zone, device) ? null : (
                    <p className='vntv-hours-device'>
                        {`This device is in ${zoneWords(device).city}`}
                        <button
                            type='button'
                            className='vntv-pill'
                            aria-label={`Use ${zoneWords(device).city}`}
                            onClick={() => {
                                setDraft((was) => ({...was, zone: device}));
                                setOpen(null);
                                zoneRef.current?.focus();
                            }}
                        >{'Use'}</button>
                    </p>
                )}
            </div>

            <div
                ref={shiftsRef}
                className='vntv-hours-part'
                inert={busy !== ''}
            >
                {draft.shifts.length === 0 ? <p className='vntv-hours-none'>{'No fixed hours. You count as free all day.'}</p> : null}
                {draft.shifts.map((shift, index) => (
                    <ShiftRow
                        key={index}
                        shift={shift}
                        openEnd={(['from', 'to'] as const).find((end) => isOpen({kind: end, index})) || ''}
                        onToggle={(end, event) => toggle({kind: end, index}, event)}
                        onChange={(next) => changeShift(index, next)}
                        onClose={close}
                        onRemove={() => {
                            home.current = shiftsRef;
                            setOpen(null);
                            setDraft((was) => ({...was, shifts: was.shifts.filter((_, at) => at !== index)}));
                        }}
                    />
                ))}
                {draft.shifts.length < MOST_SHIFTS ? (
                    <button
                        type='button'
                        className='vntv-hours-add'
                        onClick={() => {
                            home.current = shiftsRef;
                            setOpen(null);
                            setDraft((was) => ({...was, shifts: was.shifts.concat(anotherShift(was.shifts))}));
                        }}
                    >{draft.shifts.length === 0 ? 'Add hours' : 'Add other hours'}</button>
                ) : null}
            </div>

            <div
                ref={holidaysRef}
                className='vntv-hours-part vntv-hours-under'
                inert={busy !== ''}
            >
                <p className='vntv-accounts-heading'>{'Holidays'}</p>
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
                    <button
                        type='button'
                        className='vntv-hours-add'
                        onClick={() => {
                            home.current = holidaysRef;
                            setOpen(null);
                            setDraft((was) => ({...was, off: was.off.concat(newHoliday(Date.now(), was.zone))}));
                        }}
                    >{'Add a holiday'}</button>
                ) : null}
                {draft.off.length > 0 ? <p className='vntv-hours-hint'>{'Free: off work, up for plans. Away: not free at all.'}</p> : null}
            </div>

            {error === '' ? null : (
                <span
                    className='vntv-hint vntv-notice-error'
                    role='alert'
                >{error}</span>
            )}

            {needsDays ? (
                <p
                    id={needsDaysId}
                    className='vntv-hours-hint'
                >{'Choose at least one day of the week for each of your hours.'}</p>
            ) : null}

            <div className='vntv-hours-foot'>
                <button
                    type='button'
                    className='vntv-sheet-primary'
                    disabled={!ready && busy === ''}
                    aria-disabled={busy === '' ? undefined : true}
                    aria-describedby={needsDays ? needsDaysId : undefined}
                    onClick={() => {
                        if (ready) {
                            send('save');
                        }
                    }}
                >{busy === 'save' ? 'Saving…' : 'Save'}</button>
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

// One block of hours: the days, a circle each, in the reader's own week, and
// the two times.
const ShiftRow: React.FC<{
    shift: WorkShift;
    openEnd: 'from' | 'to' | '';
    onToggle: (end: 'from' | 'to', event: React.MouseEvent<HTMLButtonElement>) => void;
    onChange: (next: WorkShift) => void;
    onClose: () => void;
    onRemove: () => void;
}> = ({shift, openEnd, onToggle, onChange, onClose, onRemove}) => {
    const days = React.useMemo(() => {
        const letter = new Intl.DateTimeFormat(undefined, {weekday: 'narrow', timeZone: 'UTC'});
        const name = new Intl.DateTimeFormat(undefined, {weekday: 'long', timeZone: 'UTC'});

        // 7 January 2024 was a Sunday.
        return weekOrder(firstWeekday()).map((day) => {
            const on = Date.UTC(2024, 0, 7 + day, 12);

            return {day, letter: letter.format(on), name: name.format(on)};
        });
    }, []);

    const time = (end: 'from' | 'to', words: string) => (
        <button
            type='button'
            className='vntv-when-button vntv-hours-time'
            aria-label={`${words} ${shift[end]}`}
            aria-expanded={openEnd === end}
            onClick={(event) => onToggle(end, event)}
        >{shift[end]}</button>
    );

    return (
        <div
            className='vntv-hours-row'
            role='group'
            aria-label='Hours'
        >
            <div className='vntv-hours-main'>
                <div
                    className='vntv-hours-days'
                    role='group'
                    aria-label='Days'
                >
                    {days.map(({day, letter, name}) => (
                        <button
                            key={day}
                            type='button'
                            className='vntv-hours-day'
                            aria-label={name}
                            aria-pressed={shift.days.includes(day)}
                            onClick={() => onChange(withDay(shift, day))}
                        >{letter}</button>
                    ))}
                </div>
                <div className='vntv-hours-times'>
                    {time('from', 'From')}
                    <span aria-hidden={true}>{'–'}</span>
                    {time('to', 'To')}
                    {endsNextDay(shift) ? <span className='vntv-hours-next'>{'next day'}</span> : null}
                </div>
            </div>
            <RemoveButton
                label='Remove these hours'
                onPress={onRemove}
            />
            {openEnd === '' ? null : (
                <WhenPicker
                    key={openEnd}
                    only='time'
                    head={<span className='vntv-hours-end'>{openEnd === 'from' ? 'Start' : 'End'}</span>}
                    value={clockAt(shift[openEnd])}
                    earliest={clockAt('00:00')}
                    latest={clockAt('23:59')}
                    onChange={(at) => onChange({...shift, [openEnd]: timeAt(at)})}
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
                        aria-label='Up for plans'
                        onKeyDown={(event) => {
                            if (!['ArrowLeft', 'ArrowRight', 'ArrowUp', 'ArrowDown'].includes(event.key)) {
                                return;
                            }
                            event.preventDefault();
                            onChange({...off, away: !off.away});
                            segments.current[off.away ? 0 : 1]?.focus();
                        }}
                    >
                        {FREE_OR_AWAY.map(({away, label}, index) => (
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
