import React from 'react';

import {fetchMyHours} from '../client';
import {readFreeTimes} from '../freeTimes';
import {composing} from '../keys';
import type {FreeTimes, ScheduleItem, WorkHours} from '../types';
import {useFreeTimes} from '../useFreeTimes';

import {FREE_TITLE, FreeCalendar, HoursButton} from './FreeTimes';
import {HOURS_NOTE, HOURS_TITLE, HoursEditor} from './HoursEditor';
import {Reveal} from './Reveal';
import {ScheduleControls} from './ScheduleControls';
import {SheetHead} from './SheetHead';

// The sheet behind the calendar in the footer's bar: planning a stream, and
// under the form when everybody is free (contract/README.md, "Work hours and
// free times"). "Your hours" turns the same sheet into the editor of the
// reader's own, with an arrow back; the form waits behind it as it was, so
// nothing typed in it is lost on the way.
//
// Somebody who may join plans and not make them, a member let in by Let
// everybody in, has the calendar and their hours and no form.

type Props = {
    id: string;
    sheetRef: React.MutableRefObject<HTMLDivElement | null>;

    // Who is reading, and whether they may plan.
    me: string;
    plans: boolean;

    // The plan being changed, instead of a new one.
    plan: ScheduleItem | null;

    // A word that moves when the free times may have (freeNews), or null for
    // a server or a reader with none.
    news: string | null;

    onChanged: () => void;
    onClose: () => void;
};

export const PLAN_TITLE = 'Plan a stream';

// When to read the free times again while the sheet is open: somebody's hours
// have changed, or the plans, which keep people from other times.
export function freeNews(freeTimes: {version: string} | undefined, schedule: ScheduleItem[] | undefined): string | null {
    if (!freeTimes) {
        return null;
    }

    return JSON.stringify([
        freeTimes.version,
        (schedule || []).map((item) => [item.id, item.startsAt, (item.joined || []).map((person) => person.userId)]),
    ]);
}

export const PlanSheet: React.FC<Props> = ({id, sheetRef, me, plans, plan, news, onChanged, onClose}) => {
    // The reader's hours as they were read when the editor was opened; null
    // while it is not.
    const [hours, setHours] = React.useState<WorkHours | null>(null);
    const [reading, setReading] = React.useState(false);
    const [error, setError] = React.useState('');

    // Whether they have entered any, as the last answer about their own said:
    // the free times name them too, a moment later.
    const [entered, setEntered] = React.useState<boolean | null>(null);
    React.useEffect(() => setEntered((was) => (was === false ? null : was)), [news]);

    const alive = React.useRef(true);
    React.useEffect(() => {
        alive.current = true;

        return () => {
            alive.current = false;
        };
    }, []);

    const heading = React.useRef<HTMLSpanElement | null>(null);
    const hoursButton = React.useRef<HTMLButtonElement | null>(null);

    // The editor takes the sheet over, and gives it back: focus goes to its
    // heading, and back to the button that opened it, when it was in the
    // sheet to begin with.
    const editing = hours !== null;
    const wasEditing = React.useRef(editing);
    React.useEffect(() => {
        if (wasEditing.current === editing) {
            return;
        }

        wasEditing.current = editing;
        const active = document.activeElement;
        if (!active || active === document.body || sheetRef.current?.contains(active)) {
            (editing ? heading.current : hoursButton.current)?.focus({preventScroll: true});
        }
        if (sheetRef.current) {
            sheetRef.current.scrollTop = 0;
        }
    }, [editing, sheetRef]);

    const openHours = () => {
        setReading(true);
        setError('');
        fetchMyHours().then((answer) => {
            if (alive.current) {
                setEntered(answer.set);
                setHours(answer);
            }
        }, (reason: unknown) => {
            if (alive.current) {
                setError(reason instanceof Error ? reason.message : String(reason));
            }
        }).then(() => {
            if (alive.current) {
                setReading(false);
            }
        });
    };

    const closeHours = React.useCallback(() => setHours(null), []);

    // Saved or removed: the calendar is asked for again at once, rather than
    // when the snapshot says so.
    const hoursChanged = React.useCallback((set: boolean) => {
        setEntered(set);
        setHours(null);
        void readFreeTimes();
    }, []);

    const hoursKey = (view: FreeTimes) => (
        <HoursButton
            set={entered ?? view.people.some((person) => person.userId === me)}
            busy={reading}
            onPress={openHours}
            buttonRef={hoursButton}
        />
    );
    const problem = error === '' ? null : (
        <span
            className='vntv-hint vntv-notice-error'
            role='alert'
        >{error}</span>
    );

    let title = PLAN_TITLE;
    let note: string | undefined = 'It shows in Up next for everybody';
    if (!plans) {
        title = FREE_TITLE;
        note = undefined;
    } else if (plan) {
        title = 'Change a plan';
        note = plan.title;
    }

    const named = plan ? `Change ${plan.title}` : title;

    return (
        <div
            ref={sheetRef}
            id={id}
            className='vntv-sheet vntv-sheet-plan'
            role='group'
            aria-label={editing ? HOURS_TITLE : named}

            // The planning form has Escape first, from anywhere in it.
            onKeyDown={(event) => {
                if (event.key === 'Escape' && !composing(event)) {
                    event.preventDefault();
                    event.stopPropagation();
                    (editing ? closeHours : onClose)();
                }
            }}
        >
            {editing ? (
                <>
                    <SheetHead
                        title={HOURS_TITLE}
                        onClose={onClose}
                        onBack={closeHours}
                        backLabel={plans ? 'Back to the plan' : `Back to ${FREE_TITLE}`}
                        headingRef={heading}
                    />
                    <p className='vntv-hours-note'>{HOURS_NOTE}</p>
                    <HoursEditor
                        saved={hours}
                        onSaved={hoursChanged}
                    />
                </>
            ) : null}

            <div
                className='vntv-plan-face'
                hidden={editing}
            >
                {plans ? (
                    <>
                        <SheetHead
                            title={title}
                            note={note}
                            onClose={onClose}
                        />
                        <ScheduleControls
                            plan={plan}
                            onChanged={onChanged}
                            onDone={onClose}
                            free={news === null ? null : {
                                news,
                                me,
                                calendar: (view, day, onTake) => (
                                    <Reveal
                                        show={view !== null}
                                        label={FREE_TITLE}
                                        className='vntv-reveal-free'
                                    >
                                        {view ? (
                                            <div className='vntv-free vntv-free-under'>
                                                <div className='vntv-free-head'>
                                                    <p className='vntv-accounts-heading'>{FREE_TITLE}</p>
                                                    {hoursKey(view)}
                                                </div>
                                                <FreeCalendar
                                                    view={view}
                                                    me={me}
                                                    day={day}
                                                    onTake={onTake}
                                                />
                                                {problem}
                                            </div>
                                        ) : null}
                                    </Reveal>
                                ),
                            }}
                        />
                    </>
                ) : (
                    <FreeAlone
                        news={news}
                        me={me}
                        title={title}
                        onClose={onClose}
                        hoursKey={hoursKey}
                    >{problem}</FreeAlone>
                )}
            </div>
        </div>
    );
};

// The calendar with no form over it, for somebody who may join plans and not
// make them: the sheet's own head is the calendar's.
const FreeAlone: React.FC<{
    news: string | null;
    me: string;
    title: string;
    onClose: () => void;
    hoursKey: (view: FreeTimes) => React.ReactNode;
    children: React.ReactNode;
}> = ({news, me, title, onClose, hoursKey, children}) => {
    const view = useFreeTimes(news);
    const [day, setDay] = React.useState('');

    // Nothing in it to type in, so it opens onto its words.
    const heading = React.useRef<HTMLSpanElement | null>(null);
    React.useEffect(() => heading.current?.focus({preventScroll: true}), []);

    return (
        <>
            <SheetHead
                title={title}
                onClose={onClose}
                headingRef={heading}
            >{view ? hoursKey(view) : null}</SheetHead>
            <Reveal
                show={view !== null}
                label={title}
                className='vntv-reveal-free'
            >
                {view ? (
                    <div className='vntv-free'>
                        <FreeCalendar
                            view={view}
                            me={me}
                            day={day}
                            onTake={setDay}
                        />
                    </div>
                ) : null}
            </Reveal>
            {children}
        </>
    );
};
