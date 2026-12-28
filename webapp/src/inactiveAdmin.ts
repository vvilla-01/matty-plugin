// The words of System Console > Plugins > Matty > Inactive accounts > Who
// goes next (components/AdminInactive.tsx), worked out from what the server
// sends (GET /api/v1/admin/inactive, server/inactive_api.go). It imports
// nothing, so build/check-inactive.mjs runs it as it is written.

// An account that may be deactivated: when it was last used, and when it
// goes if it is not used before then.
export type InactiveNext = {userId: string; username: string; last: number; at: number};

export type InactiveEntry = {
    at: number;
    userId: string;
    username: string;
    last: number;
    days: number;

    // Whether it had a password here, which was erased.
    password: boolean;

    // Why it could not be deactivated.
    error?: string;
};

export type InactiveStatus = {
    on: boolean;
    problem?: string;
    days: number;

    // When the first account may go, while that is still to come.
    startsAt?: number;

    // How many may be deactivated, and how many are left alone: system
    // admins, and the ones on the list. unknown are the names on the list
    // that no active account has.
    accounts: number;
    admins: number;
    kept: number;
    unknown: string[];

    // How many have gone unused for the days by now.
    due: number;
    next: InactiveNext[];
    log: InactiveEntry[];
    now: number;
};

// A line of the card, and how it is worn: the page's own colour, quieter, a
// warning, or the danger red.
export type InactiveLine = {text: string; tone: 'plain' | 'quiet' | 'warning' | 'error'};

const plural = (n: number, one: string, many: string): string => `${n} ${n === 1 ? one : many}`;

export function inactiveDay(ms: number): string {
    return new Intl.DateTimeFormat(undefined, {day: 'numeric', month: 'short', year: 'numeric'}).format(new Date(ms));
}

export function inactiveMoment(ms: number): string {
    return new Intl.DateTimeFormat(undefined, {weekday: 'short', day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit', hourCycle: 'h23'}).format(new Date(ms));
}

export function inactiveHead(status: InactiveStatus): string {
    if (!status.on || status.problem) {
        return 'Nobody is deactivated.';
    }

    return status.startsAt ? 'Nobody is deactivated yet.' : 'Inactive accounts are deactivated.';
}

// The card's lines, top to bottom.
export function inactiveLines(status: InactiveStatus): InactiveLine[] {
    if (status.problem) {
        return [{text: status.problem, tone: 'error'}];
    }

    const lines: InactiveLine[] = [];
    const due = status.due === 0 ? 'nobody' : plural(status.due, 'account', 'accounts');
    if (!status.on) {
        lines.push({text: `This is off. If you switched it on now, ${due} would go tomorrow.`, tone: 'plain'});
    } else if (status.startsAt) {
        lines.push({text: `The first account goes on ${inactiveMoment(status.startsAt)} at the earliest, a day after this was switched on or the days were lowered. So far that is ${due}.`, tone: 'plain'});
    } else if (status.due > 0) {
        lines.push({text: `${plural(status.due, 'account goes', 'accounts go')} at the next look, within half an hour.`, tone: 'plain'});
    }
    if (status.unknown.length > 0) {
        const names = status.unknown.map((name) => `@${name}`).join(', ');
        lines.push({text: `No active account is called ${names}. Check the list above.`, tone: 'warning'});
    }

    const alone: string[] = [];
    if (status.admins > 0) {
        alone.push(plural(status.admins, 'system admin', 'system admins'));
    }
    if (status.kept > 0) {
        alone.push(`${status.kept} on the list`);
    }
    if (alone.length > 0) {
        lines.push({text: `Left alone: ${alone.join(' and ')}.`, tone: 'quiet'});
    }

    return lines;
}

// What stands over the accounts that go first.
export function inactiveNextTitle(status: InactiveStatus): string {
    const more = status.accounts - status.next.length;

    return more > 0 ? `First of ${plural(status.accounts, 'account', 'accounts')}, if they are not used before then:` : 'If they are not used before then:';
}

// An account that goes: "@bob: last used 29 Nov 2026, goes on 29 Dec 2026."
export function inactiveNextLine(next: InactiveNext, status: InactiveStatus): string {
    const goes = status.on ? 'goes' : 'would go';
    const when = next.at <= status.now ? (status.on ? 'at the next look' : 'first') : `on ${inactiveDay(next.at)}`;

    return `@${next.username}: last used ${inactiveDay(next.last)}, ${goes} ${when}.`;
}

// One account of the log.
export function inactiveLogLine(entry: InactiveEntry): string {
    const day = inactiveDay(entry.at);
    if (entry.error) {
        const password = entry.password ? ' Its password was erased.' : '';

        return `${day}: @${entry.username} could not be deactivated, and is tried again in a day.${password} ${entry.error}`;
    }

    return `${day}: @${entry.username}, last used ${inactiveDay(entry.last)}.`;
}

// The settings as saved, in one string: the card reads the server's view
// again when it changes, so a Save shows at once.
export function inactiveSavedKey(settings: Record<string, unknown> | undefined): string {
    return JSON.stringify(['enableinactiveaccounts', 'inactivedays', 'inactivekeep'].map((key) => settings?.[key] ?? null));
}
