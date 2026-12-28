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

// Somebody on the list whose username is another by now.
export type InactiveRename = {from: string; to: string};

export type InactiveStatus = {
    on: boolean;

    // Why it cannot work here, and why it could not be read just now, which
    // says nothing of what the server does.
    problem?: string;
    unread?: string;
    days: number;

    // When the first account may go, while that is still to come.
    startsAt?: number;

    // When the last look was, while there should have been another since.
    lookedAt?: number;

    // How many may be deactivated, and how many are left alone: system
    // admins, the ones on the list, and the ones LDAP decides over.
    accounts: number;
    admins: number;
    kept: number;
    ldap: number;

    // On the list under an older username, and the names on it that no
    // active account has.
    renamed: InactiveRename[];
    unknown: string[];

    // How many would go but may be in use by a program, and the first names.
    programs: number;
    programNames: string[];

    // How many go at the first look that deactivates anybody, and the most
    // that one look deactivates.
    due: number;
    atOnce: number;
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
    if (status.on && status.unread) {
        return 'Who goes next could not be read.';
    }
    if (!status.on || status.problem) {
        return 'Nobody is deactivated.';
    }

    return status.startsAt ? 'Nobody is deactivated yet.' : 'Inactive accounts are deactivated.';
}

const named = (names: string[], all: number): string => {
    const list = names.map((name) => `@${name}`).join(', ');

    return all > names.length ? `${list} and ${all - names.length} more` : list;
};

// How many go, and when.
function inactiveDueLine(status: InactiveStatus): string {
    const {due, atOnce} = status;
    const accounts = plural(due, 'account', 'accounts');
    if (!status.on) {
        return `This is off. If you switched it on now, ${due === 0 ? 'nobody' : accounts} would go tomorrow${due === 0 ? '' : ', if not used before then'}.`;
    }
    if (status.startsAt) {
        let goes = due === 0 ? 'Nobody is due by then' : `${plural(due, 'account goes', 'accounts go')} then, if not used before`;
        if (due > atOnce) {
            goes = `${accounts} are due then, if not used before, and ${atOnce} of them go every half hour`;
        }

        return `The first look that deactivates anybody is on ${inactiveMoment(status.startsAt)}, a day after this was switched on, the days were lowered or somebody was taken off the list. ${goes}.`;
    }
    if (due > atOnce) {
        return `${accounts} are due. The first ${atOnce} go at the next look, within half an hour, and the others at the looks after it.`;
    }

    return due === 0 ? '' : `${plural(due, 'account goes', 'accounts go')} at the next look, within half an hour.`;
}

// The card's lines, top to bottom.
export function inactiveLines(status: InactiveStatus): InactiveLine[] {
    if (status.problem) {
        return [{text: status.problem, tone: 'error'}];
    }
    if (status.unread) {
        const lines: InactiveLine[] = [{text: status.unread, tone: 'error'}];
        if (status.on) {
            lines.push({text: 'This is switched on, so accounts may be deactivated all the same.', tone: 'plain'});
        }

        return lines;
    }

    const lines: InactiveLine[] = [];
    const due = inactiveDueLine(status);
    if (due !== '') {
        lines.push({text: due, tone: 'plain'});
    }
    if (status.lookedAt) {
        lines.push({text: `The last look was on ${inactiveMoment(status.lookedAt)}, and there should be one every half hour. The server's log may say why.`, tone: 'warning'});
    }
    for (const {from, to} of status.renamed) {
        lines.push({text: `@${from} on the list is called @${to} now, and is still left alone. Put the new name on the list.`, tone: 'warning'});
    }
    if (status.unknown.length > 0) {
        lines.push({text: `No active account is called ${named(status.unknown, status.unknown.length)}. Check the list above.`, tone: 'warning'});
    }
    if (status.programs > 0) {
        lines.push({text: `Unused as far as Mattermost knows, but left alone because a program may be using them, with an access token or as a connected app: ${named(status.programNames, status.programs)}.`, tone: 'plain'});
    }

    const alone: string[] = [];
    if (status.admins > 0) {
        alone.push(plural(status.admins, 'system admin', 'system admins'));
    }
    if (status.kept > 0) {
        alone.push(`${status.kept} on the list`);
    }
    if (status.ldap > 0) {
        alone.push(`${status.ldap} from LDAP`);
    }
    if (alone.length > 0) {
        const last = alone.pop();
        lines.push({text: `Left alone: ${alone.length > 0 ? `${alone.join(', ')} and ` : ''}${last}.`, tone: 'quiet'});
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
    const when = next.at <= status.now ? 'at the next look' : `on ${inactiveDay(next.at)}`;

    return `@${next.username}: last used ${inactiveDay(next.last)}, ${status.on ? 'goes' : 'would go'} ${when}.`;
}

// One account of the log: who went, or who could not be deactivated and still
// is to be.
export function inactiveLogLine(entry: InactiveEntry, status: InactiveStatus): string {
    const day = inactiveDay(entry.at);
    if (entry.error) {
        const password = entry.password ? ' Its password was erased.' : '';

        return `${day}: @${entry.username} could not be deactivated.${status.on ? ' This is tried again every day.' : ''}${password} ${entry.error}`;
    }

    return `${day}: @${entry.username}, last used ${inactiveDay(entry.last)}.`;
}

// The settings as saved, in one string: the card reads the server's view
// again when it changes, so a Save shows at once.
export function inactiveSavedKey(settings: Record<string, unknown> | undefined): string {
    return JSON.stringify(['enableinactiveaccounts', 'inactivedays', 'inactivekeep'].map((key) => settings?.[key] ?? null));
}
