// Everybody's streams and bearer tokens, for the admins (System Console >
// Access; server/publishkeys_admin.go): how the card words them, worked out
// without a browser.
//
// A stream somebody linked was made either here, or by an admin by hand on
// Broadcast Box. One made by hand can be taken over, and is from then on
// looked after like one made here: its owner can look at the token, and gets
// another one when their password changes. Nothing about the stream changes. Of
// somebody's streams one is looked after, so another one ends with it.
//
// Imports nothing, so build/check-people.mjs can transpile it on its own and
// run it.

export type StreamPerson = {
    userId: string;
    username: string;
    name: string;
    state: 'active' | 'deactivated' | 'gone';
    streamKey: string;

    // Its token is looked after here.
    made: boolean;
    canTake: boolean;
    canReset: boolean;

    // Why it can't be taken over, in the server's words, or ''.
    why: string;

    // Another stream of theirs, looked after here until now, whose token stops
    // working when this one is taken over, or ''.
    ends: string;
};

// What taking over answers: how many it took, and who it didn't, with why.
export type TakenStreams = {
    ok: boolean;
    taken: number;
    failed: Array<{userId: string; username: string; error: string}>;
};

// What a reset answers: whether the person is told. Whoever has unlinked their
// stream is not, until they set it up again.
export type ResetToken = {ok: boolean; told: boolean};

export const STREAMS_HEAD = 'Streams and bearer tokens';
export const streamsHint = (name: string): string =>
    `${name} looks after the bearer tokens it makes: their owners can look at them, and get another one when their password changes. A stream you set up by hand can be taken over. It keeps its name, its hours and the token it has, so nobody has to change anything in OBS.`;

export const TAKE_OVER = 'Take over';
export const RESET_TOKEN = 'Reset token';
export const takeAllWords = (count: number): string => `Take over all ${count}`;

// Who is taken over with everybody's: nobody who loses another stream by it,
// which their own row says first.
export const takenWithAll = (person: StreamPerson): boolean => person.canTake && !person.ends;

const whose = (person: {username: string}): string => (person.username ? `@${person.username}’s` : 'their');
const streams = (count: number): string => (count === 1 ? '1 stream' : `${count} streams`);

// A row's second line: the stream, and who looks after its token.
export function streamMeta(person: StreamPerson, name: string): string {
    const by = person.made ? `Token looked after by ${name}` : 'Token set up by hand';
    const more = person.why || (person.ends ? `Taking it over ends their other stream, ${person.ends}.` : '');

    return `${person.streamKey} · ${by}${more ? `. ${more}` : ''}`;
}

export const takeQuestion = (person: StreamPerson, name: string): string =>
    `Click again to let ${name} look after ${whose(person)} stream. It keeps its name, its hours and its token, and stays theirs for good.${person.ends ? ` Their other stream, ${person.ends}, stops working.` : ''}`;
export const takeAllQuestion = (count: number, name: string): string =>
    `Click again to let ${name} look after ${streams(count)}. They keep their names, their hours and their tokens, and stay for good with whoever has them linked now.`;
export const resetQuestion = (person: StreamPerson): string =>
    `Click again to give ${person.username ? `@${person.username}` : 'them'} a new bearer token. The one in their OBS stops working.`;
export const resetNote = (answer: ResetToken, person: StreamPerson, name: string): string =>
    `${person.username ? `@${person.username} has` : 'They have'} a new bearer token. ${answer.told ? `${name} tells them to put it into OBS.` : `They have unlinked their stream, so ${name} can’t tell them until they set up streaming again.`}`;

// What became of a press of Take over, for one person or for all.
export function takenNote(answer: TakenStreams, person: StreamPerson | null, name: string): {note: string; error: string} {
    let note = '';
    if (person && answer.taken > 0) {
        note = `${name} looks after ${whose(person)} stream now. ${person.ends ? `Their other one, ${person.ends}, no longer works.` : 'Nothing changes in their OBS.'}`;
    } else if (answer.taken > 0) {
        note = `${name} took over ${streams(answer.taken)}. Nothing changes in anybody’s OBS.`;
    } else if (answer.failed.length === 0) {
        note = 'There was no stream to take over.';
    }

    return {note, error: answer.failed.map((one) => (person || !one.username ? one.error : `@${one.username}: ${one.error}`)).join(' ')};
}
