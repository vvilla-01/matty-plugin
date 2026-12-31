import React from 'react';

import {fetchMyHours} from '../client';
import {useFocusHome} from '../focusHome';
import {getFreeFailure, getFreeTimes, onFreeTimes, readFreeTimes} from '../freeTimes';
import {countingWords, enoughPeople} from '../freeTimesLogic';
import {composing} from '../keys';
import {useTwoClicks} from '../twoClicks';
import type {FreeTimes, ScheduleItem, WorkHours} from '../types';
import {useFreeTimes} from '../useFreeTimes';

import {FREE_TITLE, FreeAdd, FreeCalendar, HoursButton} from './FreeTimes';
import {HOURS_ASK, HOURS_TITLE, HoursEditor} from './HoursEditor';
import type {Held} from './HoursEditor';
import {Reveal} from './Reveal';
import {ScheduleControls} from './ScheduleControls';
import {SheetHead} from './SheetHead';

// The sheet behind the calendar in the footer's bar: planning a stream, and
// under the form when everybody is free (contract/README.md, "Work hours and
// free times"). "Your free times" turns the same sheet into the editor of the
// reader's own, with an arrow back; the form waits behind it as it was, so
// nothing typed in it is lost on the way. Changed hours are not lost without
// a word either: leaving with some asks first.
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
    // the free times name them too, a moment later. Once theirs are removed
    // that holds until an answer comes without them: one still on its way
    // would put the other button back for a moment, and take focus with it.
    const [entered, setEntered] = React.useState<boolean | null>(null);
    React.useEffect(() => onFreeTimes(() => {
        if (!getFreeTimes()?.people.some((person) => person.userId === me)) {
            setEntered((was) => (was === false ? null : was));
        }
    }), [me]);

    // Said once theirs are saved for the first time, until the sheet closes
    // or they go back in.
    const [thanked, setThanked] = React.useState(false);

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
    const twice = useTwoClicks();
    const {disarm} = twice;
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
        if (!editing) {
            hoursButton.current?.scrollIntoView?.({block: 'nearest'});
            disarm();
        }
    }, [editing, sheetRef, disarm]);

    const openHours = () => {
        setReading(true);
        setThanked(false);
        setError('');
        fetchMyHours().then((answer) => {
            if (!alive.current) {
                return;
            }

            // Not over somebody who went on typing in the form, or in
            // Mattermost: the rest of their words would go into its message
            // box. A browser that gives a pressed button no focus gives it to
            // what the button is in.
            setEntered(answer.set);
            if (!document.activeElement || document.activeElement.contains(hoursButton.current)) {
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

    // Leaving the editor: at once with nothing changed, on the second press
    // with something, and going back waits for the answer to a save.
    const held = React.useRef<Held>('');
    const asks = twice.armed === 'discard' ? 'Discard changes?' : '';
    const leave = (to: () => void, event: {detail: number}) => {
        if (held.current !== 'changes' || twice.press('discard', event)) {
            to();
        }
    };
    const goBack = (event: {detail: number}) => {
        if (held.current !== 'save') {
            leave(() => setHours(null), event);
        }
    };

    // Saved or removed: the calendar is asked for again at once, rather than
    // when the snapshot says so.
    const hoursChanged = React.useCallback((set: boolean, first: boolean) => {
        setEntered(set);
        setThanked(first);
        setHours(null);
        void readFreeTimes();
    }, []);

    // Beside the heading once they have said when they are free, and until
    // then under a line of its own, over the days.
    const counted = (view: FreeTimes) => entered ?? view.people.some((person) => person.userId === me);
    const hoursKey = (view: FreeTimes, set: boolean) => (counted(view) === set ? (
        <HoursButton
            set={set}
            busy={reading}
            onPress={openHours}
            buttonRef={hoursButton}
        />
    ) : null);
    const askFor = (view: FreeTimes) => (counted(view) ? thanked && (
        <p
            className='vntv-free-saved'
            role='status'
        >{'Saved. You’re counted now.'}</p>
    ) : (
        <FreeAdd
            view={view}
            me={me}
        >{hoursKey(view, false)}</FreeAdd>
    ));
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

            // The planning form has Escape first, from anywhere in it. Held
            // down, it is one press of the editor's.
            onKeyDown={(event) => {
                if (event.key === 'Escape' && !composing(event)) {
                    event.preventDefault();
                    event.stopPropagation();
                    if (!editing) {
                        onClose();
                    } else if (!event.repeat) {
                        goBack({detail: 0});
                    }
                }
            }}
        >
            {editing ? (
                <>
                    <SheetHead
                        title={HOURS_TITLE}
                        onClose={(event) => leave(onClose, event)}
                        onBack={goBack}
                        backLabel={plans ? 'Back to the plan' : `Back to ${FREE_TITLE}`}
                        backAsks={asks}
                        headingRef={heading}
                    />
                    <span
                        className='vntv-sr-only'
                        role='status'
                    >{asks}</span>
                    <p className='vntv-hours-note'>{HOURS_ASK}</p>
                    <HoursEditor
                        id={id}
                        saved={hours}
                        held={held}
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
                                calendar: (view, at, onTake) => (
                                    <Reveal
                                        show={view !== null}
                                        label={FREE_TITLE}
                                        className='vntv-reveal-free'
                                    >
                                        {view ? (
                                            <div className='vntv-free vntv-free-under'>
                                                <div className='vntv-free-head'>
                                                    <div className='vntv-free-heading'>
                                                        <p className='vntv-accounts-heading'>{FREE_TITLE}</p>
                                                        {enoughPeople(view) && <p className='vntv-free-counting'>{countingWords(view, me)}</p>}
                                                    </div>
                                                    {hoursKey(view, true)}
                                                </div>
                                                {askFor(view)}
                                                <FreeCalendar
                                                    view={view}
                                                    me={me}
                                                    at={at}
                                                    onTake={onTake}
                                                    asking={!counted(view)}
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
                        hoursKey={(view) => hoursKey(view, true)}
                        counted={counted}
                        askFor={askFor}
                    >{problem}</FreeAlone>
                )}
            </div>
        </div>
    );
};

// The calendar with no form over it, for somebody who may join plans and not
// make them: the sheet's own head is the calendar's, and the day pressed is
// said under it, there being no time in a form to say it under. With nothing
// else in the sheet, a first read that fails says so, and is tried again.
const FreeAlone: React.FC<{
    news: string | null;
    me: string;
    title: string;
    onClose: () => void;
    hoursKey: (view: FreeTimes) => React.ReactNode;
    counted: (view: FreeTimes) => boolean;
    askFor: (view: FreeTimes) => React.ReactNode;
    children: React.ReactNode;
}> = ({news, me, title, onClose, hoursKey, counted, askFor, children}) => {
    const view = useFreeTimes(news);
    const failure = view ? '' : getFreeFailure();
    const [checking, setChecking] = React.useState(false);

    // Nothing in it to type in, so it opens onto its words.
    const heading = React.useRef<HTMLSpanElement | null>(null);
    React.useEffect(() => heading.current?.focus({preventScroll: true}), []);
    const keepFocus = useFocusHome(() => heading.current);

    return (
        <>
            <SheetHead
                title={title}
                note={view ? countingWords(view, me) : undefined}
                onClose={onClose}
                headingRef={heading}
            >{view ? hoursKey(view) : null}</SheetHead>
            {failure === '' ? null : (
                <div
                    className='vntv-free-failed'
                    onFocus={keepFocus.onFocus}
                    onBlur={keepFocus.onBlur}
                >
                    <span
                        className='vntv-hint vntv-notice-error'
                        role='alert'
                    >{failure}</span>
                    <button
                        type='button'
                        className='vntv-pill'
                        aria-disabled={checking ? true : undefined}
                        onClick={() => {
                            if (!checking) {
                                setChecking(true);
                                void readFreeTimes().then(() => setChecking(false));
                            }
                        }}
                    >{checking ? 'Checking…' : 'Try again'}</button>
                </div>
            )}
            <Reveal
                show={view !== null}
                label={title}
                className='vntv-reveal-free'
            >
                {view ? (
                    <div className='vntv-free'>
                        {askFor(view)}
                        <FreeCalendar
                            view={view}
                            me={me}
                            asking={!counted(view)}
                        />
                    </div>
                ) : null}
            </Reveal>
            {children}
        </>
    );
};
