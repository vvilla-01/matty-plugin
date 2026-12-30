// The words and the arithmetic of System Console > Plugins > Matty > ntfy >
// Notices (components/AdminNtfy.tsx): how sending stands, from what the server
// sends (GET /api/v1/admin/ntfy, server/ntfy_api.go), and what an admin
// writes. It imports nothing, so build/check-ntfy.mjs runs it as it is
// written.

export type NtfyWaiting = {id: string; kind: string; title: string; at: number};

// A notice that is done with: taken by ntfy, or given up with why.
export type NtfyEntry = {
    id: string;
    kind: string;
    topic?: string;
    title: string;
    priority?: number;
    at: number;

    // The ntfy server that took it, which alone can take it back.
    server?: string;

    // When ntfy sends out one with a time of its own.
    due?: number;
    error?: string;

    // Who wrote it, and when it was taken back.
    by?: string;
    byName?: string;
    back?: number;
};

export type NtfyTrouble = {since: number; at: number; words: string};

export type NtfyStatus = {
    on: boolean;

    // What keeps every notice from going out, or only those for the admins or
    // the announcements, and where they go.
    problem?: string;
    adminsProblem?: string;
    announceProblem?: string;
    host?: string;

    // Whether the token travels unencrypted to another machine.
    plain?: boolean;
    signIn: 'file' | 'token' | 'password' | 'none';
    topic: string;
    announceTopic: string;
    sentAt?: number;

    // Since when nothing has gone through, or none of those for one topic, and
    // why.
    trouble?: NtfyTrouble;
    adminsTrouble?: NtfyTrouble;
    announceTrouble?: NtfyTrouble;
    waiting: NtfyWaiting[];
    log: NtfyEntry[];
    now: number;
};

// What came of a test, in the server's words: what ntfy took, and what it did
// not.
export type NtfyTested = {done?: string; failed?: string};

export type NtfyLine = {text: string; tone: 'plain' | 'quiet' | 'warning' | 'error'};

const plural = (n: number, one: string, many: string): string => `${n} ${n === 1 ? one : many}`;

export function ntfyMoment(ms: number): string {
    return new Intl.DateTimeFormat(undefined, {weekday: 'short', day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit', hourCycle: 'h23'}).format(new Date(ms));
}

const KINDS: Record<string, string> = {
    updates: 'New version',
    trouble: 'Trouble',
    cleanup: 'Nightly cleanup',
    inactive: 'Inactive accounts',
    starts: 'Start',
    announcement: 'Announcement',
    test: 'Test',
    admin: 'Written here',
};

export function ntfyHead(status: NtfyStatus): string {
    if (!status.on) {
        return 'No notices are sent.';
    }
    if (status.problem) {
        return 'No notice can go out.';
    }
    if (status.trouble) {
        return 'Notices do not get through just now.';
    }
    if (status.adminsProblem || status.announceProblem || status.adminsTrouble || status.announceTrouble) {
        return 'Some notices do not get through.';
    }

    if (status.sentAt) {
        return 'Notices go to ntfy.';
    }

    return tried(status) ? 'Only a test has been sent yet.' : 'Nothing has been sent yet.';
}

// Whether a test already went where these settings point, before they were
// saved or while ntfy was off: any other notice that ntfy took sets sentAt.
function tried(status: NtfyStatus): boolean {
    return status.log.some((entry) => !entry.error && entry.server === status.host && entry.topic === status.topic);
}

const SIGN_IN: Record<NtfyStatus['signIn'], string> = {
    file: 'The access token comes from the file under Advanced',
    token: 'The access token comes from the setting',
    password: 'Signed in with a user name and a password',
    none: 'Sent without signing in',
};

// An address that only leads somewhere on the network it is used in, with or
// without a port.
const OWN_NETWORK = /^((10\.\d+|192\.168|172\.(1[6-9]|2\d|3[01]))\.\d+\.\d+|\[f[cd][0-9a-f:]+\])(:\d+)?$/;

// The card's lines, top to bottom.
export function ntfyLines(status: NtfyStatus): NtfyLine[] {
    if (!status.on) {
        return [{text: 'Switch on Send notices to ntfy above, and save.', tone: 'quiet'}];
    }

    const lines: NtfyLine[] = [];
    if (status.problem) {
        lines.push({text: status.problem, tone: 'error'});
    } else if (status.trouble) {
        lines.push({text: `Since ${ntfyMoment(status.trouble.since)}: ${status.trouble.words}`, tone: 'error'});
    }
    for (const [whose, problem, trouble] of [
        ['Notices for the admins', status.adminsProblem, status.adminsTrouble],
        ['Announcements', status.announceProblem, status.announceTrouble],
    ] as Array<[string, string | undefined, NtfyTrouble | undefined]>) {
        if (problem) {
            lines.push({text: `${whose} cannot go out: ${problem}`, tone: 'error'});
        } else if (trouble && !status.problem) {
            lines.push({text: `${whose} have not got through since ${ntfyMoment(trouble.since)}: ${trouble.words}`, tone: 'error'});
        }
    }
    if (status.waiting.length > 0) {
        lines.push({text: `${plural(status.waiting.length, 'notice waits', 'notices wait')}, and ${status.waiting.length === 1 ? 'is' : 'are'} tried again for a day.`, tone: 'plain'});
    }
    if (status.host && status.plain) {
        // It keeps nothing from going out, so on one's own network it is said
        // without alarm. That it works is not said beside an error.
        const works = lines.every((line) => line.tone !== 'error');
        lines.push({text: `${works ? 'An http:// address works, but the' : 'The address is http://, so the'} access token and the notices travel unencrypted to ${status.host}. That is all right on a network you trust.`, tone: OWN_NETWORK.test(status.host) ? 'quiet' : 'warning'});
    }
    if (status.host && status.topic) {
        const announcements = status.announceTopic && status.announceTopic !== status.topic ? `, announcements to ${status.announceTopic}` : '';
        lines.push({text: `To the topic ${status.topic}${announcements}, on ${status.host}. ${SIGN_IN[status.signIn]}.`, tone: 'quiet'});
    }
    if (!status.problem && lines.every((line) => line.tone !== 'error') && !status.sentAt && !tried(status)) {
        lines.push({text: 'Press Send a test above to see whether one arrives on your phone.', tone: 'plain'});
    }

    return lines;
}

// Under a notice's title: when, what it was about, where it went and who
// wrote it.
export function ntfyEntryLine(entry: NtfyWaiting & Partial<NtfyEntry>): string {
    const parts = [ntfyMoment(entry.at), KINDS[entry.kind] || entry.kind];
    if (entry.topic) {
        parts.push(entry.topic);
    }
    if (entry.byName) {
        parts.push(`@${entry.byName}`);
    }

    return parts.join(' \u00b7 ');
}

// What came of it, when that is more than that it was sent.
export function ntfyEntryNote(entry: NtfyEntry, now: number): string {
    if (entry.error) {
        return `Not sent: ${entry.error}`;
    }
    if (entry.back) {
        return `Taken back on ${ntfyMoment(entry.back)}.`;
    }

    return entry.due && entry.due > now ? `Goes out on ${ntfyMoment(entry.due)}.` : '';
}

export const ntfyCanTakeBack = (entry: NtfyEntry, status: NtfyStatus): boolean => !entry.error && !entry.back && Boolean(entry.topic) && entry.server === status.host;

// What an empty topic means under Write a notice.
export function ntfyTopicHint(status: NtfyStatus): string {
    const own = status.adminsProblem ? 'Enter one: the topic for the admins is missing or not valid.' : `Empty is ${status.topic}.`;

    return status.announceTopic && status.announceTopic !== status.topic ? `${own} Announcements go to ${status.announceTopic}.` : own;
}

// Whether the card is to look again by itself, since how it stands may change
// any minute: a new token, for one, looks the same as the old one here.
export const ntfyMayChange = (status: NtfyStatus): boolean => status.on && status.waiting.length > 0;

// A test is among the last notices, which another card shows
// (components/AdminNtfyTest.tsx, components/AdminNtfy.tsx).
const listeners = new Set<() => void>();

export const ntfyWasTested = (): void => listeners.forEach((listener) => listener());

export function onNtfyTested(listener: () => void): () => void {
    listeners.add(listener);

    return () => {
        listeners.delete(listener);
    };
}

// The settings as saved, in one string: the card reads the server's view
// again when it changes, so a Save shows at once.
export function ntfySavedKey(settings: Record<string, unknown> | undefined): string {
    return JSON.stringify(['enablentfy', 'ntfyserver', 'ntfytopic', 'ntfyannouncetopic', 'ntfytoken', 'ntfyusername', 'ntfytokenfile'].map((key) => settings?.[key] ?? null));
}

// ---- What an admin writes ----

export type NtfyButton = {
    // This page's own name for it.
    id: string;

    action: 'view' | 'http' | 'copy';
    label: string;

    // The address, or the text that is copied.
    target: string;
    method: string;

    // One "Name: value" to a line.
    headers: string;
    body: string;
    clear: boolean;
};

export type NtfyDraft = {
    // The notice's own from the start: sent again because the answer was lost,
    // it takes its own place on the phones.
    id: string;

    topic: string;
    title: string;
    message: string;
    priority: number;
    tags: string;
    click: string;
    icon: string;
    attach: string;
    filename: string;
    buttons: NtfyButton[];

    // As a datetime-local field has it, in this browser's own time.
    at: string;
    email: string;
    call: string;
    notKept: boolean;
    noFirebase: boolean;
};

export const NTFY_PRIORITIES: Array<{value: number; label: string}> = [
    {value: 5, label: 'Urgent: long sound, pops up'},
    {value: 4, label: 'High: pops up'},
    {value: 3, label: 'Normal'},
    {value: 2, label: 'Low: no sound'},
    {value: 1, label: 'Lowest: only in the list'},
];

export const NTFY_MOST_BUTTONS = 3;
export const NTFY_MOST_BYTES = 4000;

// 26 letters and digits, as Mattermost's own IDs have.
const newId = (): string => Array.from(crypto.getRandomValues(new Uint8Array(26)), (byte) => 'abcdefghijklmnopqrstuvwxyz234567'[byte % 32]).join('');

export const blankNtfyDraft = (): NtfyDraft => ({
    id: newId(),
    topic: '', title: '', message: '', priority: 3, tags: '', click: '', icon: '', attach: '', filename: '', buttons: [], at: '', email: '', call: '', notKept: false, noFirebase: false,
});

export const blankNtfyButton = (): NtfyButton => ({id: newId(), action: 'view', label: '', target: '', method: 'POST', headers: '', body: '', clear: false});

const bytes = (text: string): number => new TextEncoder().encode(text).length;

// How much of a message's room is used, once that matters.
export function ntfyRoom(message: string): string {
    const used = bytes(message.trim());
    if (used <= NTFY_MOST_BYTES * 0.8) {
        return '';
    }

    return used > NTFY_MOST_BYTES ? `Too long by ${plural(used - NTFY_MOST_BYTES, 'byte', 'bytes')}.` : `Room for ${plural(NTFY_MOST_BYTES - used, 'more byte', 'more bytes')}.`;
}

const SOONEST = 10 * 1000;
const LATEST = 3 * 24 * 60 * 60 * 1000;

// What can be seen to be wrong before the server is asked, or "".
export function ntfyDraftProblem(draft: NtfyDraft, now: number): string {
    if (draft.title.trim() === '' && draft.message.trim() === '') {
        return 'Write a title or a message.';
    }
    if (bytes(draft.message.trim()) > NTFY_MOST_BYTES) {
        return 'The message is too long.';
    }
    if (draft.at !== '') {
        const at = new Date(draft.at).getTime();
        if (Number.isNaN(at) || at < now + SOONEST || at > now + LATEST) {
            return 'ntfy sends a notice later only from 10 seconds to 3 days ahead.';
        }
        if (draft.email.trim() !== '' || draft.call.trim() !== '' || draft.notKept) {
            return 'ntfy sends a notice with a time of its own neither by email nor by phone call, and always keeps it. Leave out the time or the rest.';
        }
    }
    for (const button of draft.buttons) {
        if (button.label.trim() === '' || button.target.trim() === '') {
            return `Give every button a label and ${button.action === 'copy' ? 'the text it copies' : 'an address'}.`;
        }
        if (button.action === 'http' && Object.keys(headersOf(button.headers)).length < button.headers.split('\n').filter((line) => line.trim() !== '').length) {
            return 'Write each header on a line of its own, as Name: value.';
        }
    }

    return '';
}

function headersOf(text: string): Record<string, string> {
    const headers: Record<string, string> = {};
    for (const line of text.split('\n')) {
        const colon = line.indexOf(':');
        const name = line.slice(0, Math.max(0, colon)).trim();
        if (name !== '') {
            headers[name] = line.slice(colon + 1).trim();
        }
    }

    return headers;
}

// Whether anything has been written, which one press must not throw away.
export function ntfyWritten(draft: NtfyDraft): boolean {
    return JSON.stringify(ntfyRequest(draft)) !== JSON.stringify(ntfyRequest({...blankNtfyDraft(), id: draft.id}));
}

// The request for a draft: POST /api/v1/admin/ntfy/send.
export function ntfyRequest(draft: NtfyDraft): Record<string, unknown> {
    return {
        id: draft.id,
        topic: draft.topic.trim(),
        title: draft.title,
        message: draft.message,
        priority: draft.priority,
        tags: draft.tags.split(',').map((tag) => tag.trim()).filter((tag) => tag !== ''),
        click: draft.click.trim(),
        icon: draft.icon.trim(),
        attach: draft.attach.trim(),
        filename: draft.filename.trim(),
        actions: draft.buttons.map((button) => {
            const action: Record<string, unknown> = {action: button.action, label: button.label.trim(), clear: button.clear};
            if (button.action === 'copy') {
                action.value = button.target;
            } else {
                action.url = button.target.trim();
            }
            if (button.action === 'http') {
                action.method = button.method;
                action.headers = headersOf(button.headers);
                action.body = button.body;
            }

            return action;
        }),
        at: draft.at === '' ? 0 : new Date(draft.at).getTime(),
        email: draft.email.trim(),
        call: draft.call.trim(),
        notKept: draft.notKept,
        noFirebase: draft.noFirebase,
    };
}

export function ntfySentWords(draft: NtfyDraft, status: NtfyStatus): string {
    const topic = draft.topic.trim() || status.topic;

    return draft.at === '' ? `Sent to ${topic}.` : `ntfy sends it to ${topic} on ${ntfyMoment(new Date(draft.at).getTime())}.`;
}
