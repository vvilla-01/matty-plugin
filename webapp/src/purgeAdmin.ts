// The words of System Console > Plugins > Matty > Database cleanup > What is
// removed (components/AdminPurge.tsx), worked out from what the server sends
// (GET /api/v1/admin/purge, server/purge_api.go). It imports nothing, so
// build/check-purge.mjs runs it as it is written.

export type PurgeRun = {
    start: number;
    end: number;
    days: number;

    // Whether files were taken off the disk as well.
    filesToo: boolean;

    // Messages, how many of them replies, older versions of edited ones, and
    // rows about messages that had been removed without them.
    messages: number;
    replies: number;
    versions: number;
    leftovers: number;

    // File records, files on the disk, and the bytes those freed.
    records: number;
    files: number;
    bytes: number;

    finished: boolean;
    stopped?: string;
    failed?: number;
    errors?: string[];

    kept: number;
    pinned: number;
};

export type PurgeStatus = {
    on: boolean;

    // Why it cannot work here, and why what waits could not be read just now.
    problem?: string;
    unread?: string;
    days: number;

    // "remove" or "keep", whether files can be removed here at all, and
    // whether the plugin could not write to where they are.
    files: string;
    filesLocal: boolean;
    filesRefused?: boolean;

    // When the next run may start, or would if it were switched on now;
    // whether that is after the first day's wait; and when the run under way
    // started.
    nextRun?: number;
    firstWait: boolean;
    running?: number;

    // Messages marked deleted, the ones that go in the next run, and the ones
    // left alone: for a pinned message, so many of them pinned themselves, for
    // one under review, or for a reply under them that still stands.
    deleted: number;
    due: number;
    kept: number;
    pinned: number;

    runs: PurgeRun[];
    now: number;
};

// A line of the card, and how it is worn: the page's own colour, quieter, a
// warning, or the danger red.
export type PurgeLine = {text: string; tone: 'plain' | 'quiet' | 'warning' | 'error'};

const count = (n: number): string => new Intl.NumberFormat(undefined).format(n);

const plural = (n: number, one: string, many: string): string => `${count(n)} ${n === 1 ? one : many}`;

export function purgeMoment(ms: number): string {
    return new Intl.DateTimeFormat(undefined, {weekday: 'short', day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit', hourCycle: 'h23'}).format(new Date(ms));
}

export function purgeSize(bytes: number): string {
    let size = bytes;
    let unit = 'bytes';
    for (const next of ['kB', 'MB', 'GB', 'TB']) {
        if (size < 999.95) {
            break;
        }
        size /= 1000;
        unit = next;
    }

    return unit === 'bytes' ? plural(size, 'byte', 'bytes') : `${size.toFixed(1)} ${unit}`;
}

export function purgeHead(status: PurgeStatus): string {
    if (!status.on || status.problem) {
        return 'Nothing is removed.';
    }
    if (status.running) {
        return 'Deleted messages are being removed.';
    }

    return status.firstWait ? 'Nothing is removed yet.' : 'Deleted messages are removed every night.';
}

// What goes next, and when.
function purgeDueLine(status: PurgeStatus): string {
    const days = plural(status.days, 'day', 'days');
    const due = `${plural(status.due, 'deleted message', 'deleted messages')}`;
    const when = purgeMoment(status.nextRun || 0);
    if (!status.on) {
        return `This is off. If you switched it on now, the first run would be on ${when} and remove ${status.due === 0 ? 'nothing' : due}.`;
    }
    const first = status.firstWait ? `The first run is on ${when}, at least a day after this was switched on or changed to remove more.` : `The next run is on ${when}.`;

    return status.due === 0 ? `${first} No message will have been deleted for ${days} by then.` : `${first} It removes ${due}, deleted at least ${days} before.`;
}

// The card's lines, top to bottom.
export function purgeLines(status: PurgeStatus): PurgeLine[] {
    if (status.problem) {
        return [{text: status.problem, tone: 'error'}];
    }

    const lines: PurgeLine[] = [];
    if (status.unread) {
        lines.push({text: status.unread, tone: 'error'});
        if (status.on) {
            lines.push({text: 'This is switched on, so deleted messages may be removed all the same.', tone: 'plain'});
        }

        return lines;
    }

    if (!status.running || !status.on) {
        lines.push({text: purgeDueLine(status), tone: 'plain'});
    }
    if (status.files !== 'remove') {
        lines.push({text: 'Files stay on the disk, and their records in the database, because Files of deleted messages under History cleanup says Leave on disk.', tone: 'plain'});
    } else if (!status.filesLocal) {
        lines.push({text: 'Files stay where they are, and their records in the database, because Mattermost does not keep them on the local file system.', tone: 'plain'});
    } else if (status.filesRefused) {
        lines.push({text: 'Files stay on the disk, and their records in the database, because the plugin cannot write to the file storage directory. If that was changed, restart Mattermost.', tone: 'warning'});
    }
    if (status.pinned > 0) {
        lines.push({text: `${plural(status.pinned, 'pinned message is', 'pinned messages are')} marked deleted. ${status.pinned === 1 ? 'It stays' : 'They stay'} in the database, with what is marked deleted in ${status.pinned === 1 ? 'its thread' : 'their threads'}.`, tone: 'plain'});
    }

    const waiting = status.deleted - status.due - status.kept;
    if (status.deleted > 0) {
        const parts = [`${plural(status.deleted, 'deleted message', 'deleted messages')} in the database now`];
        if (waiting > 0) {
            parts.push(`${count(waiting)} not deleted for long enough yet`);
        }
        if (status.kept > 0) {
            parts.push(`${count(status.kept)} left alone`);
        }
        lines.push({text: `${parts.join(', ')}.`, tone: 'quiet'});
    }

    return lines;
}

// Whether a run went wrong, rather than ran out of time.
export function purgeRunFailed(run: PurgeRun): boolean {
    return Boolean(run.failed) || Boolean(run.errors && run.errors.length > 0);
}

// One run of the log.
export function purgeRunLine(run: PurgeRun): string {
    const parts: string[] = [];
    if (run.messages > 0) {
        parts.push(plural(run.messages, 'message', 'messages'));
    }
    if (run.versions > 0) {
        parts.push(plural(run.versions, 'older version', 'older versions'));
    }
    if (run.records > 0) {
        parts.push(plural(run.records, 'file record', 'file records'));
    }
    if (run.leftovers > 0) {
        parts.push(plural(run.leftovers, 'leftover', 'leftovers'));
    }
    let what = `${parts.join(', ')} removed`;
    if (parts.length === 0) {
        what = run.finished && !run.failed ? 'nothing to remove' : 'nothing removed';
    }
    let text = `${purgeMoment(run.start)}: ${what}.`;
    if (run.files > 0) {
        text += ` ${plural(run.files, 'file', 'files')} taken off the disk, ${purgeSize(run.bytes)} freed.`;
    }
    if (!run.finished && run.stopped) {
        text += ` It stopped because ${run.stopped}.`;
    }
    if (run.failed) {
        text += ` ${plural(run.failed, 'removal', 'removals')} failed.`;
    }

    return text;
}

// The settings as saved, in one string: the card reads the server's view
// again when it changes, so a Save shows at once.
export function purgeSavedKey(settings: Record<string, unknown> | undefined): string {
    return JSON.stringify(['enabledatabasecleanup', 'databasecleanupdays', 'historyfiles', 'historyhour', 'historyzone'].map((key) => settings?.[key] ?? null));
}
