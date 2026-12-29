// The words of System Console > Plugins > Matty > Inactive accounts > Who is
// next (components/AdminInactive.tsx), worked out from what the server
// sends (GET /api/v1/admin/inactive, server/inactive_api.go). It imports
// nothing, so build/check-inactive.mjs runs it as it is written.

// An account that may be deactivated: when it was last used, and what becomes
// of it if it is not used before then.
export type InactiveNext = {
    userId: string;
    username: string;
    last: number;

    // When its password is reset, while it has one here, and whether that is
    // done.
    passwordAt?: number;
    reset?: boolean;

    // When it is deactivated.
    at: number;

    // When its owner was warned of what comes next. Before that, when they
    // are, and whether that was tried and did not work.
    warnedAt?: number;
    warnAt?: number;
    warnFailed?: boolean;
};

export type InactiveEntry = {
    at: number;
    userId: string;
    username: string;
    last: number;
    days: number;

    // Only its password was to be reset, and it stays active.
    passwordOnly?: boolean;

    // Whether it had a password here, which was erased.
    password: boolean;

    // Why what was to be done could not be.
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

    // After how many days the password is reset, and after how many the
    // account is deactivated. And what the setting says of the latter, when
    // that is sooner than the reset and so is not followed.
    passwordDays: number;
    days: number;
    daysSet?: number;

    // How many days before either their owners are warned, 0 for not at all,
    // and why Mattermost sends no emails about messages: its switch for them is
    // off, or it has no mail server.
    warnDays: number;
    mailOff?: 'notifications' | 'server';

    // When the first account may be touched, while that is still to come.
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

    // How many would be due but may be in use by a program, and the first
    // names.
    programs: number;
    programNames: string[];

    // How many are deactivated at the first look that touches anybody, how
    // many only have their password reset then, how many of the others have
    // their owner warned, and the most accounts that one look touches.
    due: number;
    passwordsDue: number;
    warningsDue: number;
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
        return 'Who is next could not be read.';
    }
    if (!status.on || status.problem) {
        return 'Nothing is done to unused accounts.';
    }
    if (status.startsAt) {
        return 'Nothing is done to unused accounts yet.';
    }
    const warned = status.warnDays > 0 ? ` Their owners are warned ${plural(status.warnDays, 'day', 'days')} before.` : '';
    if (status.passwordDays >= status.days) {
        return `Unused accounts lose their password and are deactivated after ${status.days} days.${warned}`;
    }

    return `Unused accounts lose their password after ${status.passwordDays} days and are deactivated after ${status.days}.${warned}`;
}

const named = (names: string[], all: number): string => {
    const list = names.map((name) => `@${name}`).join(', ');

    return all > names.length ? `${list} and ${all - names.length} more` : list;
};

// "one", "one and two" or "one, two and three".
const listed = (parts: string[]): string => (parts.length < 2 ? parts.join('') : `${parts.slice(0, -1).join(', ')} and ${parts[parts.length - 1]}`);

// What is done to the accounts that are due: "1 account is deactivated, the
// passwords of 3 others are reset and the owners of 2 others are warned". Empty
// when none is due.
function inactiveDone({due, passwordsDue, warningsDue}: InactiveStatus, be: (n: number) => string): string {
    const done: string[] = [];
    if (due > 0) {
        done.push(`${plural(due, 'account', 'accounts')} ${be(due)} deactivated`);
    }
    if (passwordsDue > 0) {
        const whose = due > 0 ? plural(passwordsDue, 'other', 'others') : plural(passwordsDue, 'account', 'accounts');
        done.push(`the ${passwordsDue === 1 ? 'password' : 'passwords'} of ${whose} ${be(passwordsDue)} reset`);
    }
    if (warningsDue > 0) {
        const whose = done.length > 0 ? plural(warningsDue, 'other', 'others') : plural(warningsDue, 'account', 'accounts');
        done.push(`the ${warningsDue === 1 ? 'owner' : 'owners'} of ${whose} ${be(warningsDue)} warned`);
    }

    return listed(done);
}

const isOrAre = (n: number): string => (n === 1 ? 'is' : 'are');

// How many are due, and when.
function inactiveDueLine(status: InactiveStatus): string {
    const {atOnce} = status;
    if (!status.on) {
        const would = inactiveDone(status, () => 'would be');

        return `This is off. If you switched it on now, ${would === '' ? 'nothing would happen to any account tomorrow' : `${would} tomorrow, if not used before then`}.`;
    }

    const done = inactiveDone(status, isOrAre);
    const inTurns = status.due + status.passwordsDue + status.warningsDue > atOnce ? `, ${atOnce} accounts every half hour` : '';
    if (status.startsAt) {
        const then = done === '' ? 'Nobody is due by then' : `Then ${done}, if not used before${inTurns}`;

        return `Nothing is done to any account before ${inactiveMoment(status.startsAt)}, a day after this was switched on, the days were lowered, the warnings were switched off or somebody was taken off the list. ${then}.`;
    }

    return done === '' ? '' : `At the next look, within half an hour, ${done}${inTurns}.`;
}

// The card's lines, top to bottom.
export function inactiveLines(status: InactiveStatus): InactiveLine[] {
    if (status.problem) {
        return [{text: status.problem, tone: 'error'}];
    }
    if (status.unread) {
        const lines: InactiveLine[] = [{text: status.unread, tone: 'error'}];
        if (status.on) {
            lines.push({text: 'This is switched on, so passwords may be reset and accounts deactivated all the same.', tone: 'plain'});
        }

        return lines;
    }

    const lines: InactiveLine[] = [];
    const due = inactiveDueLine(status);
    if (due !== '') {
        lines.push({text: due, tone: 'plain'});
    }
    if (status.daysSet) {
        lines.push({text: `The setting says to deactivate after ${status.daysSet} days, but that is never done before the password is reset. So both are done after ${status.days} days.`, tone: 'plain'});
    }
    if (status.mailOff) {
        const where = status.mailOff === 'server' ? 'No mail server is set up in System Console > Environment > SMTP.' : '"Enable Email Notifications" is off in System Console > Site Configuration > Notifications.';
        lines.push({text: `Mattermost sends no emails about messages on this server, so somebody who stays away learns of the warning only on a phone that is still signed in. ${where}`, tone: 'warning'});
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
        lines.push({text: `Left alone: ${listed(alone)}.`, tone: 'quiet'});
    }

    return lines;
}

// What stands over the accounts that come first.
export function inactiveNextTitle(status: InactiveStatus): string {
    const more = status.accounts - status.next.length;
    const when = status.on ? 'if they are not used before then' : 'if this were on and they are not used before then';
    if (more > 0) {
        return `First of ${plural(status.accounts, 'account', 'accounts')}, ${when}:`;
    }

    return `${when.charAt(0).toUpperCase()}${when.slice(1)}:`;
}

// An account that comes first: "@bob: last used 29 Nov 2026, was warned on 22
// Dec 2026, password reset on 29 Dec 2026, deactivated on 28 Jan 2027."
export function inactiveNextLine(next: InactiveNext, status: InactiveStatus): string {
    const when = (at: number): string => (at <= status.now ? 'at the next look' : `on ${inactiveDay(at)}`);

    let warned = '';
    if (next.warnedAt) {
        warned = `was warned on ${inactiveDay(next.warnedAt)}, `;
    } else if (next.warnFailed) {
        warned = 'could not be warned yet, ';
    } else if (next.warnAt) {
        warned = `warned ${when(next.warnAt)}, `;
    }

    let what = `${warned}deactivated ${when(next.at)}`;
    if (next.passwordAt && next.passwordAt >= next.at) {
        what = `${warned}password reset and account deactivated ${when(next.at)}`;
    } else if (next.passwordAt) {
        what = `${warned}password reset ${when(next.passwordAt)}, deactivated ${when(next.at)}`;
    } else if (next.reset) {
        what = `password was reset, ${what}`;
    }

    return `@${next.username}: last used ${inactiveDay(next.last)}, ${what}.`;
}

// The two lists of the log, each with what stands over it, without the empty.
export function inactiveLogs(status: InactiveStatus): Array<{title: string; entries: InactiveEntry[]}> {
    return [
        {title: 'Deactivated last:', entries: status.log.filter((entry) => !entry.passwordOnly)},
        {title: 'Passwords reset last:', entries: status.log.filter((entry) => entry.passwordOnly)},
    ].filter(({entries}) => entries.length > 0);
}

// One account of the log: what was done, or what could not be and still is to
// be.
export function inactiveLogLine(entry: InactiveEntry, status: InactiveStatus): string {
    const day = inactiveDay(entry.at);
    if (entry.error) {
        const again = status.on ? ' This is tried again every day.' : '';
        if (entry.passwordOnly) {
            return `${day}: the password of @${entry.username} could not be reset.${again} ${entry.error}`;
        }
        const password = entry.password ? ' Its password was erased.' : '';

        return `${day}: @${entry.username} could not be deactivated.${again}${password} ${entry.error}`;
    }

    return `${day}: @${entry.username}, last used ${inactiveDay(entry.last)}.`;
}

// The settings as saved, in one string: the card reads the server's view
// again when it changes, so a Save shows at once.
export function inactiveSavedKey(settings: Record<string, unknown> | undefined): string {
    return JSON.stringify(['enableinactiveaccounts', 'inactivedays', 'inactivedeactivatedays', 'inactivewarn', 'inactivewarndays', 'inactivekeep'].map((key) => settings?.[key] ?? null));
}
