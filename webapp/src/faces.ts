import React from 'react';

import {fetchUsersByIds} from './client';
import {mattermostStore, profileOf} from './mattermost';

// Where a person's profile picture is, for every face the panel draws
// (Avatar.tsx, and the wash of colour in LiveCard.tsx).
//
// Mattermost lets a browser keep a picture for a day without asking again, so
// its own pages put in the address when the person last changed it
// (last_picture_update): a new picture has a new address. The panel uses the
// same address, letter for letter, so it shows a new picture when the chat
// beside it does, and a picture the chat has loaded is not loaded twice.

// When the people Mattermost has not loaded last changed theirs, as it
// answered. Each is asked about once while the page is open, in one request
// for all that are drawn together. That is enough: Mattermost tells every page
// of a changed picture, and keeps the person's profile from then on, and a
// profile it has comes before what is kept here.
const answered = new Map<string, number>();
const asked = new Set<string>();
let waiting: string[] = [];

const listeners = new Set<() => void>();
let unfollow: (() => void) | undefined;

function tell(): void {
    Array.from(listeners).forEach((listener) => listener());
}

// The address of a person's picture: without a time only until it is known.
export function pictureOf(userId: string): string {
    const profile = profileOf(userId);
    const at = profile ? profile.last_picture_update || 0 : answered.get(userId);
    const address = `/api/v4/users/${encodeURIComponent(userId)}/image`;

    return at === undefined ? address : `${address}?_=${at}`;
}

function askAbout(userId: string): void {
    if (userId === '' || asked.has(userId) || profileOf(userId)) {
        return;
    }

    asked.add(userId);
    waiting.push(userId);
    if (waiting.length === 1) {
        window.setTimeout(askNow, 0);
    }
}

function askNow(): void {
    const ids = waiting;
    waiting = [];
    fetchUsersByIds(ids).then((users) => {
        users.forEach((user) => answered.set(user.id, user.last_picture_update || 0));
        tell();
    }, () => {
        // Not answered: asked again with the next face of theirs.
        ids.forEach((id) => asked.delete(id));
    });
}

const people = (): unknown => (mattermostStore()?.getState() as {entities?: {users?: {profiles?: unknown}}} | undefined)?.entities?.users?.profiles;

// Mattermost's store changes with every letter typed, its people hardly ever:
// one look for all the faces at whether they did.
function subscribe(listener: () => void): () => void {
    listeners.add(listener);
    if (!unfollow) {
        let last = people();
        unfollow = mattermostStore()?.subscribe(() => {
            const next = people();
            if (next !== last) {
                last = next;
                tell();
            }
        });
    }

    return () => {
        listeners.delete(listener);
        if (listeners.size === 0) {
            unfollow?.();
            unfollow = undefined;
        }
    };
}

// The same for a component, drawn again when it changes. '' for nobody.
export function usePicture(userId = ''): string {
    React.useEffect(() => askAbout(userId), [userId]);

    return React.useSyncExternalStore(subscribe, () => (userId === '' ? '' : pictureOf(userId)));
}
