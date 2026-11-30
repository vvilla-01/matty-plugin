import React from 'react';

import {PLAYING_EYEBROW, playingGroups} from '../accountsLogic';
import type {PlayingItem} from '../accountsLogic';
import {useIdentity} from '../identity';

import {GamepadIcon} from './icons';

type Props = {
    items: PlayingItem[];
};

// The gap between two entries, which is also where a swipe leaves the entry
// it settles on (scroll-padding in the stylesheet): the entry before it
// ends exactly at the row's edge, so nothing of it shows.
const SNAP_GAP = 16;

// Who is in a Steam game right now, as one row under In voice
// (design/3.4.0.md 5.4, Victor's P2 pick, B): VoiceStrip's twin, and for the
// same reasons. It renders NOTHING unless somebody connected is in a game,
// so on an evening nobody plays it costs nothing, and on one they do it says
// who is in what at the moment friends gather, without anybody opening
// anything.
//
// One line that never wraps and scrolls sideways, as the voice row does: a
// row that grew on a busy night would push the players down the panel. Each
// entry is a game and its people, so four games are wider than a 400 px panel;
// a soft fade at whichever end has more beyond it says so, as the Trophies
// card's tabs do, rather than a word cut off at the edge.
//
// A swipe settles on a whole entry (scroll snapping, in the stylesheet),
// and so does the end: the list is given just enough room after the last
// entry for it to come to the start too. Without it, swiped to the end,
// the row began with the tail of somebody's name half-faded against the
// controller, which read like stray letters.
//
// Snapping also carries the row along with the entry it rests on when the
// entries change. At rest at the start, that would hide whoever just
// started playing: Bob's game sorted in before Dave's, and the row moved on
// to keep Dave's first, with Bob's behind the fade and nobody having
// scrolled. So a row
// the reader left at its start stays there when who is playing changes; one
// they scrolled along keeps their place, as snapping keeps it.
//
// Only people in a game, each by their Mattermost name, not their Steam one:
// this is a row about the people here. Online is not news, offline is never
// drawn for others in the panel, and Hytale is who you are there, not what
// you are doing.
//
// One entry per game (playingGroups): the game, then who plays it, "Factorio
// · Alice, Bob", the games most people play first. People in a game Steam
// does not name are one entry, the controller and their names. The
// controller at the start of the row says what the row is; the word Playing
// is its name for a screen reader only, which hears each entry in full,
// everybody named.
export const PlayingStrip: React.FC<Props> = ({items}) => {
    const me = useIdentity();
    const list = React.useRef<HTMLUListElement>(null);
    const [edges, setEdges] = React.useState({start: false, end: false, tail: 0});

    const measure = React.useCallback(() => {
        const row = list.current;
        if (!row) {
            return;
        }

        const entries = row.children;
        const first = entries[0] as HTMLElement | undefined;
        const last = entries[entries.length - 1] as HTMLElement | undefined;
        const wide = first && last ? last.offsetLeft + last.offsetWidth - first.offsetLeft : 0;
        const tail = last && wide > row.clientWidth + 1 ? Math.max(0, row.clientWidth - last.offsetWidth - SNAP_GAP) : 0;
        const start = row.scrollLeft > 1;
        const end = row.scrollLeft + row.clientWidth < row.scrollWidth - 1;
        setEdges((current) => (current.start === start && current.end === end && current.tail === tail ? current : {start, end, tail}));
    }, []);

    // Whether the reader left the row at its start. Nobody has scrolled a new
    // row, so it starts out true.
    const atStart = React.useRef(true);
    const scrolled = React.useCallback(() => {
        const row = list.current;
        if (row) {
            atStart.current = row.scrollLeft <= 1;
        }
        measure();
    }, [measure]);

    React.useLayoutEffect(() => {
        const row = list.current;
        if (!row) {
            atStart.current = true;
            return undefined;
        }
        if (!atStart.current) {
            measure();
            return undefined;
        }

        // Back to the start. Chrome re-snaps to the person the row rested on
        // as soon as anything reads the new layout, which setting scrollLeft
        // does first, so this puts it back before it is ever painted. The
        // next frame does it again for a browser that re-snaps later.
        row.scrollLeft = 0;
        measure();
        let pending = true;
        const frame = requestAnimationFrame(() => {
            pending = false;
            row.scrollLeft = 0;
            measure();
        });

        // Another change before that frame keeps the row at its start too,
        // whatever the re-snap's own scroll said about it meanwhile.
        return () => {
            if (pending) {
                cancelAnimationFrame(frame);
                atStart.current = true;
            }
        };
    }, [items, measure]);

    // Again when the panel's width changes, and once the display font has
    // arrived, which widens every name.
    const shown = items.length > 0;
    React.useEffect(() => {
        const row = list.current;
        let current = true;
        document.fonts?.ready.then(() => {
            if (current) {
                measure();
            }
        });
        if (!row || typeof ResizeObserver === 'undefined') {
            return () => {
                current = false;
            };
        }

        const observer = new ResizeObserver(measure);
        observer.observe(row);

        return () => {
            current = false;
            observer.disconnect();
        };
    }, [shown, measure]);

    if (!shown) {
        return null;
    }

    const groups = playingGroups(items);

    return (
        <div className='vntv-voice vntv-playing'>
            <span
                className='vntv-voice-icon'
                aria-hidden={true}
            ><GamepadIcon size={16}/></span>
            <ul
                ref={list}
                className='vntv-voice-list'
                aria-label={PLAYING_EYEBROW}
                data-more-start={edges.start ? 'true' : undefined}
                data-more-end={edges.end ? 'true' : undefined}
                style={edges.tail > 0 ? {paddingInlineEnd: edges.tail} : undefined}
                onScroll={scrolled}
            >
                {groups.map((group) => (
                    <li
                        key={group.key}
                        className='vntv-voice-person'
                        data-me={Boolean(me?.userId) && group.people.some((person) => person.userId === me?.userId)}
                        title={group.title}
                    >
                        <span aria-hidden={true}>
                            {group.game === '' ? (
                                <span className='vntv-playing-untitled'><GamepadIcon size={12}/></span>
                            ) : group.game}
                            <span className='vntv-playing-names'>{group.game === '' ? group.names : ` · ${group.names}`}</span>
                        </span>
                        <span className='vntv-sr-only'>{group.heard}</span>
                    </li>
                ))}
            </ul>
        </div>
    );
};
