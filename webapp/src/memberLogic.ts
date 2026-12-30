// Members let in by Let everybody in, and the WHIP address, as the panel
// shows them (server/everybody.go), worked out without a browser.
//
// A member's access reads "letIn", as somebody on the let-in list's does;
// "me" says the rest: everybody is true, and can lists what they may do
// beyond watching ("vote", "join", "awards"). The server decides all of it;
// the panel only words it and shows the controls it says are theirs.
//
// Imports nothing, so build/check-people.mjs can transpile it on its own and
// run it.

export const MEMBER_WORD = 'Member';
export const WATCH_ONLY_WORD = 'Watch only';

export const STREAM_TO = 'Stream to';
export const COPY_WHIP = 'Copy the WHIP address';
export const WHIP_COPIED = 'Copied';

// What of "me" these rules read.
export type MemberMe = {
    everybody?: boolean;
    can?: string[];
    whip?: string;
} | null | undefined;

// Whether "me" says the reader is a member who may do this.
export function memberCan(me: MemberMe, what: 'vote' | 'join' | 'awards'): boolean {
    return Boolean(me && me.everybody === true && Array.isArray(me.can) && me.can.includes(what));
}

// Whether "me" says the reader is a member let in by Let everybody in: the
// server's everybody is true. The let-in footer's word and the banner and
// colours in its sheet both go by this.
export function isMember(me: MemberMe): boolean {
    return Boolean(me && me.everybody === true);
}

// The let-in footer's word: Member for a member, Watch only for somebody on
// the let-in list.
export function letInWord(me: MemberMe): string {
    return isMember(me) ? MEMBER_WORD : WATCH_ONLY_WORD;
}

// Whether the reader may join plans: linked, or a member whose "me" says so.
export function mayJoinPlans(access: string, me: MemberMe): boolean {
    return access === 'linked' || (access === 'letIn' && memberCan(me, 'join'));
}

// Whether the reader has the Trophies card's You tab, their own awards and
// achievements: linked, or a member whose "me" says so.
export function mayChooseAwards(access: string, me: MemberMe): boolean {
    return access === 'linked' || (access === 'letIn' && memberCan(me, 'awards'));
}

// The WHIP address to show, or '' for none: only to a reader who may open
// the panel, and only an https address with nothing in it a person should
// not be shown (the server sends nothing else; this only keeps an old or odd
// answer from being drawn).
export function whipShown(me: MemberMe, access: string): string {
    if (!me || (access !== 'linked' && access !== 'letIn') || typeof me.whip !== 'string') {
        return '';
    }

    const address = me.whip.trim();
    if (!(/^https:\/\/[^\s/?#@]+(\/[^\s?#@]*)?$/i).test(address)) {
        return '';
    }

    return address;
}

// What of "me" the Unlink confirmation reads: a linked reader's alsoLetIn
// (they would still be let in after unlinking), alsoMember (as a member,
// while Let everybody in is on), and whether their token was made here, so that
// one press gets it back (ownTokenLogic.ts).
export type UnlinkMe = {
    alsoLetIn?: boolean;
    alsoMember?: boolean;
    publishKey?: {made?: boolean};
} | null | undefined;

// The Unlink confirmation, on the first press: a member stays a member, a
// reader on the let-in list may watch only, and anybody else is locked out.
export function unlinkConfirmWords(me: UnlinkMe, name: string): string {
    if (me && me.alsoMember === true) {
        return 'Unlink? You stay a member: you can still watch, upvote clips and join plans.';
    }
    const until = me && me.publishKey?.made === true ?
        'until you set up streaming again or enter a bearer token' :
        'until you enter your bearer token again';
    if (me && me.alsoLetIn === true) {
        return `Unlink? You will be able to watch only, ${until}.`;
    }

    return `Unlink? ${name} locks for you ${until}.`;
}

// What the reader is right after unlinking, until the server's next answer:
// let in, and a member when "me" said they would be one, or locked. The
// streams play on for anybody still let in.
export function accessAfterUnlink(me: UnlinkMe): {access: 'letIn' | 'locked'; everybody?: boolean} {
    if (me && me.alsoMember === true) {
        return {access: 'letIn', everybody: true};
    }

    return {access: me && me.alsoLetIn === true ? 'letIn' : 'locked'};
}

// The server's answer to an admin's Unlink somebody: member is true while
// they are still a member under Let everybody in, and letIn while they can
// still watch at all. On a server that makes bearer tokens, blocked says that
// they can't set up streaming again until an admin allows it, made that their
// token was made here, and replaced that it is worth nothing already.
export type AdminUnlinkAnswer = {
    wasLinked: boolean;
    letIn: boolean;
    member?: boolean;
    blocked?: boolean;
    made?: boolean;
    replaced?: boolean;
};

// What is said after the rest of an unlink's line about their bearer token.
function unlinkedTokenNote(answer: AdminUnlinkAnswer): string {
    if (answer.blocked !== true) {
        return '';
    }
    if (answer.made === true) {
        return answer.replaced === true ?
            ' Their bearer token no longer works, and they can’t set up streaming again until you allow it.' :
            ' Their bearer token stops working once Broadcast Box answers, and they can’t set up streaming again until you allow it.';
    }

    return answer.wasLinked ?
        ' They can’t set up streaming until you allow it. Their own bearer token still works on Broadcast Box, so remove it there.' :
        ' They can’t set up streaming until you allow it.';
}

// The admin card's line after Unlink somebody: a member stays a member,
// somebody on the let-in list may still watch (and stillLetIn puts the
// Remove pill under the line), and anybody else is locked.
export function adminUnlinkNote(answer: AdminUnlinkAnswer, username: string, product: string): {text: string; stillLetIn?: string} {
    const token = unlinkedTokenNote(answer);
    if (!answer.wasLinked) {
        return {text: `@${username} had no linked stream.${token}`};
    }
    if (answer.member === true) {
        return {text: `Unlinked. @${username} is still a member.${token}`};
    }
    if (answer.letIn) {
        return {text: `Unlinked. @${username} is still let in to watch.${token}`, stillLetIn: username};
    }

    return {text: `Unlinked. ${product} is locked for @${username}.${token}`};
}
