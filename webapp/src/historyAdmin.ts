// The words of System Console > Plugins > Matty > History cleanup > Count
// and confirm (components/AdminHistory.tsx), worked out from what the server
// sends (GET /api/v1/admin/history, server/history_api.go). It imports
// nothing, so build/check-history.mjs runs it as it is written.
//
// The server decides everything: what a count found, whether a confirmation
// stands, when the next run is. The card only says it.

export type HistoryLine = {line: string; id: string};

export type HistoryValues = {
    days: number;
    scope: 'all' | 'listed' | 'except';
    channels: HistoryLine[];
    dms: boolean;
    keepPinnedThreads: boolean;
    files: 'remove' | 'keep';
};

export type HistoryChannelTally = {id: string; name: string; messages: number};

export type HistoryTally = {
    messages: number;
    replies: number;
    files: number;
    fileBytes: number;
    filesKept?: number;
    keptPinned: number;
    keptNewer: number;
    keptChanged?: number;
    archived: number;
    archivedMessages: number;

    // How many channels lose messages; channels names at most 50 of them.
    channelCount?: number;
    channels: HistoryChannelTally[];
};

export type HistoryCount = {
    state: 'counting' | 'done' | 'failed';
    by: string;
    startedAt: number;
    endedAt?: number;
    values: HistoryValues;
    tally?: HistoryTally;
    error?: string;
};

export type HistoryConfirmation = {
    values: HistoryValues;
    by: string;
    byName: string;
    at: number;
    countAt: number;
    messages: number;
};

export type HistoryRun = {
    night: string;
    start: number;
    end: number;
    confirmedBy: string;
    values: HistoryValues;
    tally: HistoryTally;
    finished: boolean;
    stopped?: string;
    notStarted?: string;
    errors?: string[];
};

export type HistoryStatus = {
    on: boolean;
    databaseProblem?: string;
    filesLocal: boolean;
    values: HistoryValues;
    lineProblem?: string;
    zone: string;
    zoneKnown: boolean;
    hour: number;
    count?: HistoryCount;
    countMatches: boolean;
    confirmation?: HistoryConfirmation;
    voided?: {reason: string; at: number};
    nextRun?: number;
    paused: boolean;
    running?: HistoryRun;
    runs: HistoryRun[];
    now: number;
};

// A line of the card, and how it is worn: the page's own colour, quieter, a
// warning, or the danger red.
export type HistoryCardLine = {text: string; tone: 'plain' | 'quiet' | 'warning' | 'error'};

const plural = (n: number, one: string, many: string): string => `${n} ${n === 1 ? one : many}`;

// A sense of the size: "79 KB", "1.4 MB", "2.3 GB".
export function historySize(bytes: number): string {
    if (bytes < 1024) {
        return plural(bytes, 'byte', 'bytes');
    }
    const units = ['KB', 'MB', 'GB', 'TB'];
    let value = bytes / 1024;
    let unit = 0;
    while (value >= 1024 && unit < units.length - 1) {
        value /= 1024;
        unit++;
    }

    return `${value < 10 ? Math.round(value * 10) / 10 : Math.round(value)} ${units[unit]}`;
}

// A moment in the cleanup's own time zone, where the hour is read: "Tue 22
// Dec, 03:00". The server's own zone ("Local") is the reader's.
export function historyWhen(ms: number, zone: string): string {
    const options: Intl.DateTimeFormatOptions = {weekday: 'short', day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit', hourCycle: 'h23'};
    try {
        if (zone && zone !== 'Local') {
            return new Intl.DateTimeFormat(undefined, {...options, timeZone: zone}).format(new Date(ms));
        }
    } catch {
        // A zone this browser does not know: the reader's own.
    }

    return new Intl.DateTimeFormat(undefined, options).format(new Date(ms));
}

// What a count found, in one sentence: what goes, and its files.
export function historyGoes(tally: HistoryTally): string {
    if (tally.messages === 0) {
        return 'Nothing would be deleted.';
    }

    const replies = tally.replies > 0 ? ` (${tally.replies} of them replies)` : '';
    const channels = plural(tally.channelCount ?? tally.channels.length, 'channel', 'channels');
    const files = tally.files > 0 ? `, with ${plural(tally.files, 'file', 'files')} (${historySize(tally.fileBytes)})` : '';

    return `${plural(tally.messages, 'message', 'messages')}${replies} would be deleted in ${channels}${files}.`;
}

// What stays of the old messages, and why, when anything does.
export function historyStays(tally: HistoryTally): string {
    const parts: string[] = [];
    if (tally.keptPinned > 0) {
        parts.push(`${plural(tally.keptPinned, 'old message stays', 'old messages stay')} for a pinned message`);
    }
    if (tally.keptNewer > 0) {
        parts.push(`${plural(tally.keptNewer, 'stays', 'stay')} under a newer reply`);
    }
    if (tally.archived > 0) {
        parts.push(`${plural(tally.archived, 'archived channel is', 'archived channels are')} left alone (${plural(tally.archivedMessages, 'old message', 'old messages')})`);
    }
    if (parts.length === 0) {
        return '';
    }
    const last = parts.pop() as string;
    const sentence = parts.length === 0 ? last : `${parts.join(', ')} and ${last}`;

    return `${sentence.charAt(0).toUpperCase()}${sentence.slice(1)}.`;
}

// The card's lines, top to bottom.
export function historyCardLines(status: HistoryStatus): HistoryCardLine[] {
    const lines: HistoryCardLine[] = [];

    if (!status.on) {
        lines.push({text: 'History cleanup is off. Nothing is deleted.', tone: 'plain'});
    }
    if (status.databaseProblem) {
        lines.push({text: status.databaseProblem, tone: 'error'});
    }
    if (status.lineProblem) {
        lines.push({text: status.lineProblem, tone: 'error'});
    }
    if (!status.zoneKnown) {
        lines.push({text: 'The time zone is not known, so the server’s own time zone is used.', tone: 'warning'});
    }
    if (status.values.files === 'remove' && !status.filesLocal) {
        lines.push({text: 'Files of deleted messages stay where they are: Mattermost’s file storage is not the Local file system.', tone: 'warning'});
    }
    if (status.paused) {
        lines.push({text: 'Paused. No run starts until you press Resume.', tone: 'warning'});
    }
    if (status.running) {
        lines.push({text: `Running now, since ${historyWhen(status.running.start, status.zone)}.`, tone: 'plain'});
    }

    if (status.confirmation) {
        const who = status.confirmation.byName ? `@${status.confirmation.byName}` : 'an admin';
        lines.push({text: `Confirmed by ${who} on ${historyWhen(status.confirmation.at, status.zone)}, when about ${plural(status.confirmation.messages, 'message was', 'messages were')} to go.`, tone: 'plain'});
        if (status.on && status.nextRun && !status.paused && !status.running) {
            const when = status.nextRun <= status.now ? 'now, within this run’s two hours' : historyWhen(status.nextRun, status.zone);
            lines.push({text: `The next run starts ${when}.`, tone: 'plain'});
        }
    } else if (status.voided) {
        // A count made after the void, ready to confirm, needs no new count,
        // and one still under way needs only to finish.
        const after = Boolean(status.count && status.count.startedAt > status.voided.at);
        let next = ' Count and confirm again.';
        if (historyCanConfirm(status)) {
            next = ' The new count can be confirmed.';
        } else if (after && status.count?.state === 'counting') {
            next = '';
        }
        lines.push({text: `The confirmation was voided because ${status.voided.reason}.${next}`, tone: 'warning'});
    } else if (status.on) {
        lines.push({text: 'Not confirmed. Nothing is deleted until you count and confirm.', tone: 'plain'});
    }

    const count = status.count;
    if (count) {
        if (count.state === 'counting') {
            lines.push({text: 'Counting…', tone: 'quiet'});
        } else if (count.state === 'failed') {
            lines.push({text: `The count did not finish because ${count.error || 'something went wrong'}. Count again.`, tone: 'error'});
        } else if (count.tally) {
            lines.push({text: `Counted ${historyWhen(count.startedAt, status.zone)}: ${historyGoes(count.tally)}`, tone: 'plain'});
            const stays = historyStays(count.tally);
            if (stays) {
                lines.push({text: stays, tone: 'quiet'});
            }
            if (!status.countMatches && !status.confirmation) {
                lines.push({text: 'The settings changed since this count. Count again before you confirm.', tone: 'warning'});
            } else if (!historyCountFresh(count, status.now) && !status.confirmation) {
                lines.push({text: historyCountStaleText, tone: 'warning'});
            }
        }
    }

    return lines;
}

// How old a count may be and still be confirmed: the server's
// historyCountFresh.
export const historyCountFreshMs = 24 * 60 * 60 * 1000;

// The server's answer to Confirm for a count older than that.
export const historyCountStaleText = 'This count is more than a day old. Count again.';

// Whether a count ended recently enough to be confirmed at [now], and not far
// ahead of it, by a clock that has been put right since.
function historyCountFresh(count: HistoryCount, now: number): boolean {
    return Math.abs(now - (count.endedAt ?? count.startedAt)) <= historyCountFreshMs;
}

// Whether Confirm has anything to confirm: a finished count, made with the
// settings in force less than a day ago, not yet confirmed, started after the
// last confirmation was voided, on a server that can run it.
export function historyCanConfirm(status: HistoryStatus): boolean {
    const count = status.count;

    return status.on && !status.databaseProblem && !status.lineProblem && status.countMatches &&
        Boolean(count && count.state === 'done' && count.tally) &&
        Boolean(count && historyCountFresh(count, status.now)) &&
        (!status.confirmation || status.confirmation.countAt !== count?.startedAt) &&
        (!status.voided || (count?.startedAt ?? 0) > status.voided.at);
}

// The card's heading: whether old messages are deleted each night.
export function historyHead(status: HistoryStatus): string {
    if (!status.confirmation) {
        return 'Nothing is deleted.';
    }

    return status.paused ? 'Runs are paused.' : 'Old messages are deleted each night.';
}

// The note under the buttons after Count, while the count is under way.
export const historyCountingNote = 'Counting. The card shows the count when it is done.';

// The note under the buttons after Confirm.
export const historyConfirmedNote = 'Confirmed. Runs start from the next night on.';

const pausedNote = 'Paused. A run under way stops now.';
const resumedNote = 'Resumed. Runs start again from the next night on.';
const resumedUnconfirmedNote = 'Resumed. Nothing runs until a count is confirmed.';

// The note the card shows now. A note says how things stood when it was
// made: the one after Count goes once the count is shown, and the ones after
// Confirm, Pause and Resume go once the server's view says otherwise (a
// confirmation voided, a pause lifted or made again).
export function historyNote(note: string, status: HistoryStatus | null): string {
    if (!status) {
        return note;
    }
    const confirmed = Boolean(status.confirmation);
    const stale = (note === historyCountingNote && Boolean(status.count) && status.count?.state !== 'counting') ||
        (note === historyConfirmedNote && !confirmed) ||
        (note === pausedNote && !status.paused) ||
        (note === resumedNote && (status.paused || !confirmed)) ||
        (note === resumedUnconfirmedNote && (status.paused || confirmed));

    return stale ? '' : note;
}

// The note the card keeps when the saved settings change: the notes after
// Confirm, Pause and Resume told how things stood before the save, so they go.
export function historyNoteAfterSave(note: string): string {
    return [historyConfirmedNote, pausedNote, resumedNote, resumedUnconfirmedNote].includes(note) ? '' : note;
}

// The note after Pause or Resume, from what the server sent back.
export function historyPauseNote(status: HistoryStatus): string {
    if (status.paused) {
        return pausedNote;
    }

    return status.confirmation ? resumedNote : resumedUnconfirmedNote;
}

// The cleanup's settings as saved, in one string: the card reads the
// server's view again when it changes, so a Save shows at once.
export function historySavedKey(settings: Record<string, unknown> | undefined): string {
    const keys = ['enablehistorycleanup', 'historydays', 'historyscope', 'historychannels', 'historydms',
        'historykeeppinnedthreads', 'historyfiles', 'historyhour', 'historyzone'];

    return JSON.stringify(keys.map((key) => settings?.[key] ?? null));
}

// What the second press of Confirm does, said while it waits.
export function historyConfirmHint(status: HistoryStatus): string {
    const count = status.count;
    const messages = count?.tally?.messages || 0;

    return `Click again to confirm. From the next night on, each night deletes messages older than ${plural(status.values.days, 'day', 'days')}, about ${plural(messages, 'message', 'messages')} now. There is no undo.`;
}

// One run of the log, in a line: "22 Dec: 120 messages deleted, 8 files
// removed. Finished."
export function historyRunLine(run: HistoryRun): string {
    if (run.notStarted) {
        return `${run.night}: did not start. ${run.notStarted}`;
    }

    const parts = [`${run.night}: ${plural(run.tally.messages, 'message', 'messages')} deleted`];
    if (run.values.files === 'remove') {
        parts.push(`${plural(run.tally.files, 'file', 'files')} removed`);
    }
    const end = run.finished ? 'Finished.' : `Stopped because ${run.stopped || 'it was stopped'}.`;
    const failed = run.errors && run.errors.length > 0 ? ` ${plural(run.errors.length, 'delete', 'deletes')} failed.` : '';

    return `${parts.join(', ')}. ${end}${failed}`;
}

// Whether the card should look again soon by itself: while a count or a run
// is under way.
export function historyBusy(status: HistoryStatus): boolean {
    return Boolean(status.running) || status.count?.state === 'counting';
}
