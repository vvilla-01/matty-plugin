// The birthday list's rules, for its card in the System Console
// (components/AdminBirthdays.tsx). Imports nothing, so build/check-birthdays.mjs
// runs it as it is written.
//
// The server reads the list row by row (server/birthdays.go parseBirthdays): a
// row it cannot use is skipped, with a warning in the log naming its place and
// why, and every other row is used. The card works the same out here, from the
// list as typed, by the same rules, so an admin sees which rows are skipped
// before anybody's birthday comes round.

// One row, in the shape of a birthdays.json file.
export type BirthdayEntry = {
    name?: string;
    birthday?: string;
    birth_year?: number;
    username?: string;

    // One parent or a list of them, for somebody with no account.
    parent_username?: string | string[] | null;
};

// An account of their own, or a child greeted through their parents.
export type BirthdayKind = 'account' | 'child';

// Why the server skips a row (server/birthdays.go, birthdaySkipNoName,
// birthdaySkipBadDate and birthdaySkipNobody), in plain words that name no
// field of the stored list.
export const BIRTHDAY_SKIP = {
    name: 'it has no name',
    date: 'its birthday is not a real date',
    nobody: 'it names no account and no parent',
};

export type SkipReason = '' | keyof typeof BIRTHDAY_SKIP;

// A skipped row: its place in the list counted from 1, its name, and why.
export type SkippedRow = {row: number; name: string; why: string};

// The parents a row names, as the server reads them: one name or a list,
// each trimmed, the empty ones left out.
export function parentsOf(entry: BirthdayEntry): string[] {
    const parents = entry.parent_username;
    if (Array.isArray(parents)) {
        return parents.filter((name) => typeof name === 'string').map((name) => name.trim()).filter(Boolean);
    }
    if (typeof parents === 'string' && parents.trim() !== '') {
        return [parents.trim()];
    }

    return [];
}

// The kind of a stored row: a child when it has parent_username at all, even
// with no names in it yet.
export function kindOf(entry: BirthdayEntry): BirthdayKind {
    return entry.parent_username === undefined || entry.parent_username === null ? 'account' : 'child';
}

// A whole number as Go's strconv.Atoi reads one: an optional sign and digits.
const atoi = (text: string): number => (/^[+-]?\d+$/.test(text) ? Number(text) : NaN);

// MM-DD, as the server accepts it: a month from 1 to 12, and a day that month
// has in a leap year, so the 29th of February is a date somebody can have.
export function validMonthDay(value: unknown): boolean {
    if (typeof value !== 'string' || value.length !== 5 || value[2] !== '-') {
        return false;
    }

    const month = atoi(value.slice(0, 2));
    const day = atoi(value.slice(3));
    if (!(month >= 1 && month <= 12) || !(day >= 1)) {
        return false;
    }

    return day <= new Date(2020, month, 0).getDate();
}

// Why the server skips a row, the first reason only, or '' when it is used.
export function skipReason(entry: BirthdayEntry): SkipReason {
    if (typeof entry.name !== 'string' || entry.name.trim() === '') {
        return 'name';
    }
    if (!validMonthDay(entry.birthday)) {
        return 'date';
    }
    if (!entry.username && parentsOf(entry).length === 0) {
        return 'nobody';
    }

    return '';
}

// The rows the server skips, as the card lists them. A row just added is not
// listed until it has been filled in and left, or the page saved. A row that
// is neither an account nor somebody's child, and that was changed since the
// page was last saved (waiting), is not listed until a save: choosing "A
// child" empties the parents, and that is not yet a mistake.
export function skippedRows(entries: BirthdayEntry[], stateAt: (index: number) => RowState): SkippedRow[] {
    const skipped: SkippedRow[] = [];
    entries.forEach((entry, index) => {
        const reason = skipReason(entry);
        const state = stateAt(index);
        if (reason === '' || state.added || (reason === 'nobody' && state.waiting)) {
            return;
        }

        skipped.push({row: index + 1, name: typeof entry.name === 'string' ? entry.name.trim() : '', why: BIRTHDAY_SKIP[reason]});
    });

    return skipped;
}

// "Row 4, Carol Fisher: it names no account and no parent".
export function skipLine(skip: SkippedRow): string {
    return `Row ${skip.row}${skip.name === '' ? '' : `, ${skip.name}`}: ${skip.why}`;
}

// The line over the list of skipped rows.
export function skippedHead(count: number): string {
    return `${count === 1 ? 'One row is' : `${count} rows are`} skipped. Every other birthday on the list is still posted.`;
}

// What is wrong with a row, under it, in the words somebody would use about
// it. A row that is neither says so only once the page has been saved since
// it was changed (waiting is false).
export function complaint(entry: BirthdayEntry, waiting: boolean): string {
    switch (skipReason(entry)) {
    case 'name':
        return 'This one needs a name.';
    case 'date':
        return 'This one needs a date.';
    case 'nobody':
        return waiting ? '' : 'Pick an account, or name a parent for somebody who has none.';
    default:
        return '';
    }
}

// The names in the parents field as typed: split at the commas, each trimmed
// and without a leading @, the empty ones left out.
export function parseParents(text: string): string[] {
    return text.split(',').map((name) => name.trim().replace(/^@/, '')).filter(Boolean);
}

// What the parents field shows: what was typed while it still says the
// stored names (so "alice, " keeps its comma and space while the next name is
// typed), and otherwise the stored names, as when the list changed under it.
export function shownParents(typed: string, parents: string[]): string {
    const named = parseParents(typed);
    if (named.length === parents.length && named.every((name, index) => name === parents[index])) {
        return typed;
    }

    return parents.join(', ');
}

// ---- The card's rows ----
//
// Each row's own state beside its value: its kind, chosen with Has an account
// and A child, and whether it changed since the page was last saved
// (waiting), which keeps a row that is neither from being called a mistake
// before the admin saves. A row added with Add somebody is also added: blank
// until anything in it changes, then filled until focus leaves it; while it
// is added, nothing at all is said about it.
export type RowState = {kind: BirthdayKind; waiting: boolean; added?: 'blank' | 'filled'};

// What happens to the rows: a kind chosen, a row added, changed, left (focus
// went out of it) or removed, the page saved. A choice, an addition and a
// removal are given the list as it is, so a row added from outside the card
// comes along; a change or a leave only ends an added row's quiet, and every
// added row is in the state already.
export type RowChange =
    | {type: 'choose'; entries: BirthdayEntry[]; index: number; kind: BirthdayKind}
    | {type: 'add'; entries: BirthdayEntry[]}
    | {type: 'edit'; index: number}
    | {type: 'leave'; index: number}
    | {type: 'remove'; entries: BirthdayEntry[]; index: number}
    | {type: 'save'};

// Each row's state as the page opens, from the stored row, nothing waiting.
export function openingRows(entries: BirthdayEntry[]): RowState[] {
    return entries.map((entry) => ({kind: kindOf(entry), waiting: false}));
}

// A row's state. A row the state does not have yet (the list changed from
// outside the card) takes its kind from its value.
export function rowStateAt(rows: RowState[], entries: BirthdayEntry[], index: number): RowState {
    return rows[index] || {kind: kindOf(entries[index] || {}), waiting: false};
}

// One state for each row of the list as it is.
function alignedRows(rows: RowState[], entries: BirthdayEntry[]): RowState[] {
    return entries.map((_, index) => rowStateAt(rows, entries, index));
}

// A row as it is once something in it changed: an added row is filled.
const filled = (state: RowState): RowState => (state.added ? {...state, added: 'filled'} : state);

// A row as it is once focus leaves it: an added row that was filled in is an
// ordinary row changed since the save.
const left = (state: RowState): RowState => (state.added === 'filled' ? {kind: state.kind, waiting: state.waiting} : state);

// The rows after a change. A row chosen or added waits for a save; a save
// ends every row's waiting and every added row's quiet. The state given is
// never changed.
export function nextRows(rows: RowState[], change: RowChange): RowState[] {
    switch (change.type) {
    case 'choose':
        return alignedRows(rows, change.entries).map((state, at) => (at === change.index ? filled({...state, kind: change.kind, waiting: true}) : state));
    case 'add':
        return alignedRows(rows, change.entries).concat({kind: 'account', waiting: true, added: 'blank'});
    case 'edit':
        return rows.map((state, at) => (at === change.index ? filled(state) : state));
    case 'leave':
        return rows.map((state, at) => (at === change.index ? left(state) : state));
    case 'remove':
        return alignedRows(rows, change.entries).filter((_, at) => at !== change.index);
    case 'save':
        return rows.map((state) => ({kind: state.kind, waiting: false}));
    default:
        return rows;
    }
}

// What choosing a kind changes in the row's value. A child's parents field
// shows at once, with the parents it had, or empty; an account keeps its
// username, or starts with an empty one.
export function chosenEntry(entry: BirthdayEntry, kind: BirthdayKind): Partial<BirthdayEntry> {
    if (kind === 'child') {
        return {username: undefined, parent_username: parentsOf(entry)};
    }

    return {parent_username: undefined, username: entry.username || ''};
}

// A row as the card shows it: which field it has, from its own state, and
// what is wrong with it: nothing while it is added, and a row that is
// neither only once it no longer waits for a save.
export function rowShown(entry: BirthdayEntry, state: RowState): {hasAccount: boolean; wrong: string} {
    return {hasAccount: state.kind === 'account', wrong: state.added ? '' : complaint(entry, state.waiting)};
}

// How long until a row's next birthday, as of now in the browser's own zone:
// whole calendar days from today's date to that birthday's date, 0 on the day
// itself at any hour, and the age turned then (0 without a birth year). The
// days are counted between the two dates, never between two moments, so the
// evening of the day, or a day the clocks change, counts the same as its
// morning. null for a row with no month and day.
export function untilBirthday(entry: BirthdayEntry, now: Date): {days: number; turning: number; when: string} | null {
    const month = Number(entry.birthday?.slice(0, 2));
    const day = Number(entry.birthday?.slice(3));
    if (!month || !day) {
        return null;
    }

    const today = new Date(now.getFullYear(), now.getMonth(), now.getDate());
    let next = new Date(now.getFullYear(), month - 1, day);
    if (next < today) {
        next = new Date(now.getFullYear() + 1, month - 1, day);
    }

    const dateNumber = (date: Date) => Date.UTC(date.getFullYear(), date.getMonth(), date.getDate()) / 86400000;
    const days = dateNumber(next) - dateNumber(today);
    const year = entry.birth_year || 0;
    const turning = year > 0 ? next.getFullYear() - year : 0;

    return {days, turning, when: days === 0 ? 'today' : `in ${days} ${days === 1 ? 'day' : 'days'}`};
}
