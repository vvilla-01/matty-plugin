// A bearer token the server makes for somebody ("Set up streaming",
// server/publishkeys.go), as the panel offers and words it, worked out without
// a browser.
//
// "me" says what there is, in publishKey: canMake for a reader who may have one
// made, made for one whose linked stream has a token made here, and replaced
// while that token is not the one they last saw. The panel offers by that
// alone. The token itself is never in "me": it is asked for on a press
// (components/OwnToken.tsx).
//
// Imports nothing, so build/check-people.mjs can transpile it on its own and
// run it.

export type PublishKeyWord = {canMake?: boolean; made?: boolean; replaced?: boolean};

// What of "me" these rules read.
export type OwnTokenMe = {publishKey?: PublishKeyWord; whip?: string} | null | undefined;

export const SET_UP = 'Set up streaming';
export const setUpHint = (name: string): string =>
    `No bearer token yet? ${name} can make one for you, for OBS or anything else that streams with WHIP.`;

// The link key's sheet, for whoever's token is shown in it: it is theirs to
// read, not one to relink.
export const OWN_TOKEN_HEAD = 'Your stream';
export const OWN_TOKEN = 'Bearer token';

// The relink bar's name beside it, so that the two are told apart.
export const OTHER_TOKEN = 'Another bearer token';
export const HIDDEN_TOKEN = '••••••••••••';
export const COPY_TOKEN = 'Copy your bearer token';
export const TOKEN_COPIED = 'Copied';
export const NEW_TOKEN = 'Make a new one';
export const NEW_TOKEN_QUESTION = 'Make a new token? The old one stops working, so put the new one into OBS before you stream again.';

// They asked for a new one, and haven't seen it yet.
export const TOKEN_MADE = 'You have a new bearer token. The old one no longer works, so put the new one into OBS.';

// Why it was, the server doesn't say: a new password, an account that was
// switched off for a while, an admin's Unlink, or an admin's Reset token.
export const TOKEN_REPLACED = `${TOKEN_MADE} This happens when your password or your account changes, or when an admin resets it.`;

// They asked for a new one, and no answer came: the server may have made it.
export const TOKEN_UNSURE = 'Your bearer token may have been replaced. Check that OBS has the one you have now.';

// The clipboard was refused, so it is shown and selected instead.
export const TOKEN_PICKED = 'Your browser did not allow copying it. It is selected here, for you to copy.';

// Whether to offer Set up streaming: never to somebody linked, whatever an odd
// answer says.
export function maySetUp(me: OwnTokenMe, access: string): boolean {
    return access !== 'linked' && me?.publishKey?.canMake === true;
}

// Whether the linked reader's token was made here, and can be shown.
export function hasOwnToken(me: OwnTokenMe, access: string): boolean {
    return access === 'linked' && me?.publishKey?.made === true;
}

export function tokenWasReplaced(me: OwnTokenMe, access: string): boolean {
    return hasOwnToken(me, access) && me?.publishKey?.replaced === true;
}

// What a page knows of a token that the server has given out and the reader has
// not seen: the sheet was closed before the answer came, say, or the answer was
// lost. The server counts it as seen (ownToken.ts keeps this).
export type TokenUnseen = '' | 'replaced' | 'made' | 'unsure';

const UNSEEN_WORDS: Record<TokenUnseen, string> = {'': '', replaced: TOKEN_REPLACED, made: TOKEN_MADE, unsure: TOKEN_UNSURE};

// What there is to say of a token the reader has not seen, or '': the server's
// word first, as it knows.
export function tokenNews(replaced: boolean, unseen: TokenUnseen): string {
    return replaced ? TOKEN_REPLACED : UNSEEN_WORDS[unseen];
}

// Where the token goes: with the address over it, or without one.
export function whereItGoes(address: string): string {
    return `In OBS, under Settings → Stream: choose WHIP, then enter ${address === '' ? 'this token' : 'the address and this token'}.`;
}
