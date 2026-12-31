import React from 'react';

import {PRODUCT_NAME} from '../name';
import {RESET_TOKEN, streamMeta, STREAMS_HEAD, streamsHint, TAKE_OVER, takeAllWords} from '../streamsLogic';
import type {StreamPerson} from '../streamsLogic';

import {AdminPill} from './adminParts';
import {displayOf, PersonCells} from './adminPerson';

// The Access card's list of everybody who has a stream, while the server makes
// bearer tokens (server/publishkeys_admin.go): a stream an admin set up by hand
// can be taken over, one or all of them, and a token that is looked after here
// be replaced. The card asks and says what came of it (AdminAccess.tsx).
//
// No token is shown here, nor sent: a new one is for its owner to look at.

type Props = {
    people: StreamPerson[];
    me: string;
    disabled?: boolean;
    waiting: boolean;

    // The press that is being worked on, and the one that waits for its second:
    // take, take:<user id> or reset:<user id>.
    busy: string;
    armed: string;
    onTake: (person: StreamPerson | null, count: number, event: {detail: number}) => void;
    onReset: (person: StreamPerson, event: {detail: number}) => void;

    // What a second press will do, for the row that waits for it, and the status
    // line that says it to a screen reader. That is over the list, where it is
    // seen once something was done, and for what is about everybody.
    hint: string;
    children: React.ReactNode;
};

// Past this many rows, the first ones and a pill that shows the rest: where
// everybody sets up streaming, everybody is here.
const FOLD_AFTER = 8;

export const AdminStreams: React.FC<Props> = ({people, me, disabled, waiting, busy, armed, onTake, onReset, hint, children}) => {
    const [unfolded, setUnfolded] = React.useState(false);
    const byHand = people.filter((person) => person.canTake).length;
    const drawn = unfolded ? people : people.slice(0, FOLD_AFTER);
    const inRow = hint !== '' && armed !== 'take';

    // What was said over the list goes with the first press on a row, whose own
    // line then says what the second will do. The room stays until then, or the
    // pill would move from under the mouse.
    const over = React.useRef<HTMLDivElement | null>(null);
    const [room, setRoom] = React.useState(0);
    const press = (then: () => void) => {
        setRoom(over.current?.offsetHeight ?? 0);
        then();
    };

    return (
        <>
            <h4 className='vntv-admin-sub'>{STREAMS_HEAD}</h4>
            <p className='vntv-admin-line vntv-admin-quiet'>{streamsHint(PRODUCT_NAME)}</p>
            {byHand > 1 ? (
                <div className='vntv-admin-actions'>
                    <AdminPill
                        tone='primary'
                        off={disabled}
                        waiting={waiting}
                        working={busy === 'take'}
                        workingWords='Taking over…'
                        confirms={true}
                        armed={armed === 'take'}
                        onPress={(event) => onTake(null, byHand, event)}
                    >{takeAllWords(byHand)}</AdminPill>
                </div>
            ) : null}
            <div
                ref={over}
                style={{display: 'flow-root', minHeight: inRow ? room : undefined}}
            >
                <div className={inRow ? 'vntv-sr-only' : undefined}>{children}</div>
            </div>
            <ul className='vntv-admin-list'>
                {drawn.map((person) => {
                    // One pill in this place, whichever it is, so focus stays on
                    // it as Take over turns into Reset token.
                    const takes = !person.made;
                    const id = `${takes ? 'take' : 'reset'}:${person.userId}`;

                    return (
                        <li
                            key={person.userId}
                            className='vntv-admin-row'
                        >
                            <PersonCells
                                person={person}
                                me={me}
                                meta={inRow && armed === id ? hint : streamMeta(person, PRODUCT_NAME)}
                            />
                            {person.canTake || person.canReset ? (
                                <AdminPill
                                    off={disabled}
                                    waiting={waiting}
                                    working={busy === id}
                                    workingWords={takes ? 'Taking over…' : 'Resetting…'}
                                    confirms={true}
                                    armed={armed === id}
                                    label={takes ? `Take over the stream of ${displayOf(person)}` : `Reset the bearer token of ${displayOf(person)}`}
                                    onPress={(event) => press(() => (takes ? onTake(person, 1, event) : onReset(person, event)))}
                                >{takes ? TAKE_OVER : RESET_TOKEN}</AdminPill>
                            ) : null}
                        </li>
                    );
                })}
            </ul>
            {people.length > FOLD_AFTER ? (
                <div className='vntv-admin-actions'>
                    <button
                        type='button'
                        className='vntv-pill'
                        aria-expanded={unfolded}
                        onClick={() => setUnfolded(!unfolded)}
                    >{unfolded ? 'Show fewer' : `Show all ${people.length}`}</button>
                </div>
            ) : null}
        </>
    );
};
