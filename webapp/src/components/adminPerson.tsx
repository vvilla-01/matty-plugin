import React from 'react';

import type {LetInPerson} from '../types';

import {Avatar} from './Avatar';

// Somebody in one of the Access card's lists (AdminAccess.tsx): who is let in,
// who has a stream, and who can't set one up.

type Person = Pick<LetInPerson, 'userId' | 'username' | 'name' | 'state'>;

// A display name that only repeats the username is no name: the row would
// read "carol @carol". The server sends "" for it; this holds whatever
// case either is in.
function realName(person: Person): string {
    if (!person.name || (person.username && person.name.toLowerCase() === person.username.toLowerCase())) {
        return '';
    }

    return person.name;
}

export function displayOf(person: Person): string {
    return realName(person) || (person.username ? `@${person.username}` : person.userId);
}

// A row's picture and words, in each of the card's lists.
export const PersonCells: React.FC<{person: Person; me: string; meta: string}> = ({person, me, meta}) => (
    <>
        <span
            className='vntv-admin-thumb'
            data-shape='circle'
            data-size='small'
        >
            <Avatar
                userId={person.state === 'gone' ? undefined : person.userId}
                name={displayOf(person)}
                className='vntv-admin-thumb-image'
                decorative={true}
            />
        </span>
        <div className='vntv-admin-row-main'>
            <p className='vntv-admin-row-title'>
                <span className='vntv-admin-row-name'>{displayOf(person)}</span>
                {realName(person) && person.username ? <span className='vntv-access-handle'>{`@${person.username}`}</span> : null}
                {person.userId === me ? <span className='vntv-access-handle'>{'(you)'}</span> : null}
                {person.state === 'deactivated' ? <span className='vntv-admin-flag'>{'Deactivated'}</span> : null}
                {person.state === 'gone' ? <span className='vntv-admin-flag'>{'Account deleted'}</span> : null}
            </p>
            <p className='vntv-admin-row-meta'>{meta}</p>
        </div>
    </>
);
