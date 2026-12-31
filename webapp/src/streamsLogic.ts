// Everybody's streams and bearer tokens, for the admins (System Console >
// Access; server/publishkeys_admin.go): how the card words them, worked out
// without a browser.
//
// A stream somebody linked was made either here, or by an admin by hand on
// Broadcast Box. One made by hand can be taken over, and is from then on
// looked after like one made here: its owner can look at the token, and gets
// another one when their password changes. Nothing about the stream changes.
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
};

// What taking over answers: how many it took, and who it didn't, with why.
export type TakenStreams = {
    ok: boolean;
    taken: number;
    failed: Array<{userId: string; username: string; error: string}>;
};

export const STREAMS_HEAD = 'Streams and bearer tokens';
export const streamsHint = (name: string): string =>
    `${name} looks after the bearer tokens it makes: their owners can look at them, and get another one when their password changes. A stream you set up by hand can be taken over. It keeps its name, its hours and the token it has, so nobody has to change anything in OBS.`;

export const TAKE_OVER = 'Take over';
export const RESET_TOKEN = 'Reset token';
export const takeAllWords = (count: number): string => `Take over all ${count}`;

const whose = (person: {username: string}): string => (person.username ? `@${person.username}’s` : 'their');
const streams = (count: number): string => (count === 1 ? '1 stream' : `${count} streams`);

// A row's second line: the stream, and who looks after its token.
export function streamMeta(person: StreamPerson, name: string): string {
    const by = person.made ? `Token looked after by ${name}` : 'Token set up by hand';

    return `${person.streamKey} · ${by}${person.why ? `. ${person.why}` : ''}`;
}

export const takeQuestion = (person: StreamPerson, name: string): string =>
    `Click again to let ${name} look after ${whose(person)} stream. It keeps its name, its hours and its token.`;
export const takeAllQuestion = (count: number, name: string): string =>
    `Click again to let ${name} look after ${streams(count)}. They keep their names, their hours and their tokens.`;
export const resetQuestion = (person: StreamPerson): string =>
    `Click again to give ${person.username ? `@${person.username}` : 'them'} a new bearer token. The one in their OBS stops working.`;
export const resetNote = (person: StreamPerson, name: string): string =>
    `${person.username ? `@${person.username} has` : 'They have'} a new bearer token. ${name} tells them to put it into OBS.`;

// What became of a press of Take over, for one person or for all.
export function takenNote(answer: TakenStreams, person: StreamPerson | null, name: string): {note: string; error: string} {
    let note = '';
    if (person && answer.taken > 0) {
        note = `${name} looks after ${whose(person)} stream now. Nothing changes in their OBS.`;
    } else if (answer.taken > 0) {
        note = `${name} looks after ${streams(answer.taken)} now. Nothing changes in anybody’s OBS.`;
    } else if (answer.failed.length === 0) {
        note = 'There was no stream to take over.';
    }

    return {note, error: answer.failed.map((one) => (person || !one.username ? one.error : `@${one.username}: ${one.error}`)).join(' ')};
}
