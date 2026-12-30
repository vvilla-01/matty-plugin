// Announcements in the System Console, the parts that need no page: what an
// announcement is, the message and the card exactly as the server posts them
// (server/announce.go), the warnings for links an app opens, what can be
// seen to be wrong before Save, and the words for a schedule and a copy.
// Imports nothing, so build/check-announce.mjs runs it on its own.

export type AnnounceNotify = '' | 'here' | 'channel';
export type AnnounceKind = 'once' | 'days' | 'weekly' | 'monthly';

export type AnnounceField = {title: string; value: string; short?: boolean};

export type AnnounceCard = {
    color?: string;
    pretext?: string;
    authorName?: string;
    authorIcon?: string;
    authorLink?: string;
    title?: string;
    titleLink?: string;
    text?: string;
    fields?: AnnounceField[];
    image?: string;
    thumb?: string;
    footer?: string;
    footerIcon?: string;
};

export type AnnounceSchedule = {
    kind: AnnounceKind;
    zone: string;
    date: string;
    time: string;
    every?: number;
    weekdays?: number[];
    end?: string;
};

export type Announcement = {
    id: string;
    name: string;
    paused: boolean;
    channels: string[];
    message: string;
    card: AnnounceCard;
    notify: AnnounceNotify;
    schedule: AnnounceSchedule;
    removePrevious: boolean;
    pinNewest: boolean;

    // Whether it also goes to ntfy. Absent is no, and is sent as such.
    ntfy?: boolean;
    dueFrom?: number;
};

export type AnnounceCopy = {
    at: number;
    for?: number;
    how?: 'scheduled' | 'late' | 'now';
    state: 'posted' | 'failed' | 'missed' | 'removed' | 'claimed';
    channel?: string;
    post?: string;
    note?: string;
    edited?: number;
    pinned?: boolean;
};

export type AnnounceView = Announcement & {
    next?: number;
    finished?: boolean;
    last?: AnnounceCopy;

    // Whether it is the one the plugin came with, unchanged.
    readyMade?: boolean;
    channelNames: Record<string, string>;
};

// The card as Mattermost stores a message attachment, which is what the
// preview draws and what the server posts.
export type Attachment = {
    fallback: string;
    color: string;
    pretext: string;
    author_name: string;
    author_icon: string;
    author_link: string;
    title: string;
    title_link: string;
    text: string;
    fields: Array<{title: string; value: string; short: boolean}>;
    image_url: string;
    thumb_url: string;
    footer: string;
    footer_icon: string;
};

// The server's own words (server/announce.go and announce_schedule.go),
// which the editor says before Save where it can tell.
export const ANNOUNCE_TEXT = {
    name: 'Give it a name.',
    nameLong: 'The name is longer than 80 characters.',
    empty: 'Write a message or fill in the card.',
    channels: 'Choose at least one channel to post in.',
    manyChannels: 'Choose at most 20 channels.',
    mention: 'Choose who is notified under Notify rather than typing @here, @channel or @all.',
    color: 'The colour must look like #1c58d9.',
    titleLink: 'Give the card a title for its link.',
    authorLink: 'Give the card an author name for its link.',
    cardLink: 'The card\u2019s links must start https:// or http://. To open an app, link to an https page that opens it.',
    picture: 'A picture must be an https address or a picture uploaded here.',
    fields: 'A card takes at most 25 fields.',
    zone: 'Choose a time zone, such as Europe/London.',
    date: 'Choose the date it starts on.',
    time: 'Choose a time of day, such as 09:00.',
    every: 'Every so many days takes a number from 1 to 365.',
    weekdays: 'Choose at least one day of the week.',
    end: 'The last day can\u2019t be before the first.',
    past: 'That date and time has passed. Choose a time from now on.',
    noTimeLeft: 'That schedule has no time left to post: its last day has passed.',
    appLink: 'Links that start %s:// open only where an app takes them, and Matty opens only https, http and email links. Link to an https page that opens the app instead.',
    obtainium: 'For Obtainium, use the https link Obtainium\u2019s own site gives for adding an app, which opens Obtainium from the browser.',
    keptReplies: 'kept: it has replies',
} as const;

// Under the one the plugin came with (server/announce_apps.go).
export const READY_MADE = 'Comes with Matty. Change it, pause it or delete it as you like.';

export const WEEKDAYS = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday'];

export function cardEmpty(card: AnnounceCard): boolean {
    return !card.pretext && !card.authorName && !card.authorIcon && !card.title && !card.text &&
        !(card.fields && card.fields.length > 0) && !card.image && !card.thumb && !card.footer;
}

// A new one, starting in the admin's own time zone today at 09:00, weekly on
// that weekday.
export function blankAnnouncement(zone: string, today: string): Announcement {
    const weekday = new Date(`${today}T12:00:00Z`).getUTCDay();

    return {
        id: '',
        name: '',
        paused: false,
        channels: [],
        message: '',
        card: {},
        notify: '',
        schedule: {kind: 'weekly', zone, date: today, time: '09:00', every: 7, weekdays: [Number.isNaN(weekday) ? 1 : weekday]},
        removePrevious: false,
        pinNewest: false,
        ntfy: false,
    };
}

// Duplicate: everything but who it is and when it was due, as a new one.
export function duplicateOf(a: Announcement): Announcement {
    return {
        id: '',
        name: `${a.name} (copy)`.slice(0, 80),
        paused: false,
        channels: [...a.channels],
        message: a.message,
        card: {...a.card, fields: (a.card.fields || []).map((field) => ({...field}))},
        notify: a.notify,
        schedule: {...a.schedule, weekdays: [...(a.schedule.weekdays || [])]},
        removePrevious: a.removePrevious,
        pinNewest: a.pinNewest,
        ntfy: Boolean(a.ntfy),
    };
}

const trimEnd = (text?: string) => (text || '').replace(/[ \t\r\n]+$/, '');
const trim = (text?: string) => (text || '').trim();

// What the server keeps of what was typed (tidy in server/announce.go):
// trimmed, with empty fields dropped.
export function tidied<T extends Pick<Announcement, 'name' | 'message' | 'card' | 'notify'>>(a: T): T {
    const c = a.card;

    return {
        ...a,
        name: trim(a.name),
        notify: trim(a.notify) as AnnounceNotify,
        message: trimEnd(a.message),
        card: {
            color: trim(c.color),
            pretext: trimEnd(c.pretext),
            authorName: trim(c.authorName),
            authorIcon: trim(c.authorIcon),
            authorLink: trim(c.authorLink),
            title: trim(c.title),
            titleLink: trim(c.titleLink),
            text: trimEnd(c.text),
            fields: (c.fields || []).
                map((field) => ({title: trim(field.title), value: trimEnd(field.value), short: Boolean(field.short)})).
                filter((field) => field.title !== '' || field.value !== ''),
            image: trim(c.image),
            thumb: trim(c.thumb),
            footer: trim(c.footer),
            footerIcon: trim(c.footerIcon),
        },
    };
}

// The post's own words, as the server writes them: who is notified first.
// A test notifies nobody.
export function messageOf(draft: Pick<Announcement, 'name' | 'message' | 'card' | 'notify'>, test = false): string {
    const a = tidied(draft);
    const mention = test ? '' : ({here: '@here', channel: '@channel', '': ''} as Record<string, string>)[a.notify] ?? '';
    if (mention === '') {
        return a.message;
    }

    return a.message === '' ? mention : `${mention}\n${a.message}`;
}

// The card as the server posts it, or null for none.
export function attachmentOf(draft: Pick<Announcement, 'name' | 'message' | 'card' | 'notify'>): Attachment | null {
    const a = tidied(draft);
    const c = a.card;
    if (cardEmpty(c)) {
        return null;
    }

    let fallback = '';
    for (const words of [c.title, c.pretext, c.text, c.authorName, a.message, a.name]) {
        if (trim(words) !== '') {
            fallback = trim(words);
            break;
        }
    }

    return {
        fallback: Array.from(fallback).slice(0, 300).join(''),
        color: c.color || '',
        pretext: c.pretext || '',
        author_name: c.authorName || '',
        author_icon: c.authorIcon || '',
        author_link: c.authorLink || '',
        title: c.title || '',
        title_link: c.titleLink || '',
        text: c.text || '',
        fields: (c.fields || []).map((field) => ({title: field.title, value: field.value, short: Boolean(field.short)})),
        image_url: c.image || '',
        thumb_url: c.thumb || '',
        footer: c.footer || '',
        footer_icon: c.footerIcon || '',
    };
}

// Mattermost still reads @here, @channel or @all in a word once it trims
// marks such as _ . - and : off the word's ends, so only a letter or a digit
// on either side lets one stand.
const MENTION = /(^|[^\p{L}\p{N}])@(here|channel|all)($|[^\p{L}\p{N}])/iu;
const SCHEME = /\]\(\s*<?([A-Za-z][A-Za-z0-9+.-]*):|(?:^|[^A-Za-z0-9+.-])([A-Za-z][A-Za-z0-9+.-]*):\/\//g;

// A whole https link. A link inside one, as in the one Obtainium's own site
// gives, is that page's to open.
const WEB_LINK = /(^|[^A-Za-z0-9+.-])https?:\/\/[^\s<>()[\]]*/gi;

// A sentence for each kind of link other than https, http and email the
// texts hold, as the server warns of them on Save.
export function linkWarnings(...texts: string[]): string[] {
    const schemes = new Set<string>();
    for (const text of texts) {
        for (const match of (text || '').replace(WEB_LINK, '$1 ').matchAll(SCHEME)) {
            const scheme = (match[1] || match[2] || '').toLowerCase();
            if (scheme !== 'http' && scheme !== 'https' && scheme !== 'mailto') {
                schemes.add(scheme);
            }
        }
    }

    return [...schemes].sort().map((scheme) => {
        const warning = ANNOUNCE_TEXT.appLink.replace('%s', scheme);

        return scheme === 'obtainium' ? `${warning} ${ANNOUNCE_TEXT.obtainium}` : warning;
    });
}

// The texts a mention or a link can be in.
export function markedTexts(a: Pick<Announcement, 'message' | 'card'>): string[] {
    return [a.message, a.card.pretext || '', a.card.text || '', ...(a.card.fields || []).map((field) => field.value)];
}

const httpLink = (text: string) => /^https?:\/\/[^\s/?#]+/i.test(text);

// The first thing the editor can see is wrong, in the server's words, or ''.
// The server checks everything again, and more, on Save.
export function draftProblem(draft: Announcement): string {
    const a = tidied(draft);
    if (a.name === '') {
        return ANNOUNCE_TEXT.name;
    }
    if (Array.from(a.name).length > 80) {
        return ANNOUNCE_TEXT.nameLong;
    }
    if (a.channels.length === 0) {
        return ANNOUNCE_TEXT.channels;
    }
    if (a.channels.length > 20) {
        return ANNOUNCE_TEXT.manyChannels;
    }

    return contentProblem(a) || scheduleProblem(a.schedule);
}

// What a test of the draft needs: the message and the card alone.
export function contentProblem(draft: Pick<Announcement, 'name' | 'message' | 'card' | 'notify'>): string {
    const a = tidied(draft);
    const c = a.card;
    if (a.message === '' && cardEmpty(c)) {
        return ANNOUNCE_TEXT.empty;
    }
    if (c.color && !/^#[0-9a-fA-F]{6}$/.test(c.color)) {
        return ANNOUNCE_TEXT.color;
    }
    if ((c.fields || []).length > 25) {
        return ANNOUNCE_TEXT.fields;
    }
    if (markedTexts(a).some((text) => MENTION.test(text))) {
        return ANNOUNCE_TEXT.mention;
    }
    if (c.titleLink && !c.title) {
        return ANNOUNCE_TEXT.titleLink;
    }
    if (c.authorLink && !c.authorName) {
        return ANNOUNCE_TEXT.authorLink;
    }
    for (const link of [c.titleLink, c.authorLink]) {
        if (link && !httpLink(link)) {
            return ANNOUNCE_TEXT.cardLink;
        }
    }

    return '';
}

const DAY = /^\d{4}-\d{2}-\d{2}$/;

export function scheduleProblem(s: AnnounceSchedule): string {
    if (s.zone.trim() === '' || s.zone.trim().toLowerCase() === 'local') {
        return ANNOUNCE_TEXT.zone;
    }
    if (!DAY.test(s.date)) {
        return ANNOUNCE_TEXT.date;
    }
    if (!/^([01]\d|2[0-3]):[0-5]\d$/.test(s.time)) {
        return ANNOUNCE_TEXT.time;
    }
    if (s.kind === 'days' && !(Number.isInteger(s.every) && (s.every as number) >= 1 && (s.every as number) <= 365)) {
        return ANNOUNCE_TEXT.every;
    }
    if (s.kind === 'weekly' && (s.weekdays || []).length === 0) {
        return ANNOUNCE_TEXT.weekdays;
    }
    if (s.kind !== 'once' && trim(s.end) !== '' && (!DAY.test(trim(s.end)) || trim(s.end) < s.date)) {
        return ANNOUNCE_TEXT.end;
    }

    return '';
}

// The moment a date and time of day is in a zone, as milliseconds, or NaN,
// as the server takes it: a time the clock skips that day is moved on by the
// skip (02:30 on a day the clock goes from 02:00 to 03:00 is 03:30), and a
// time the clock passes twice is the first.
export function zonedMoment(date: string, time: string, zone: string): number {
    const day = date.match(/^(\d{4})-(\d{2})-(\d{2})$/);
    const clock = time.match(/^(\d{2}):(\d{2})$/);
    if (!day || !clock) {
        return Number.NaN;
    }
    const wall = Date.UTC(Number(day[1]), Number(day[2]) - 1, Number(day[3]), Number(clock[1]), Number(clock[2]));

    let format: Intl.DateTimeFormat;
    try {
        format = new Intl.DateTimeFormat('en-US', {timeZone: zone, hourCycle: 'h23', year: 'numeric', month: 'numeric', day: 'numeric', hour: 'numeric', minute: 'numeric'});
    } catch {
        return Number.NaN;
    }
    const offset = (ms: number) => {
        const parts = Object.fromEntries(format.formatToParts(new Date(ms)).map((part) => [part.type, part.value]));

        return Date.UTC(Number(parts.year), Number(parts.month) - 1, Number(parts.day), Number(parts.hour) % 24, Number(parts.minute)) - Math.floor(ms / 60000) * 60000;
    };

    // The zone's offsets a day either side, so one is from before any change
    // of the clock near the time and one from after it, in every zone. A
    // reading that gives back the time asked for is the moment (the earlier,
    // when the clock goes back and the time comes twice); a time the clock
    // skips has none, and is the later of the two readings.
    const readings = [wall - offset(wall - 86400000), wall - offset(wall + 86400000)];
    const real = readings.filter((moment) => moment + offset(moment) === wall);

    return real.length > 0 ? Math.min(...real) : Math.max(...readings);
}

// A schedule whose times are all gone, in the server's words: a one-time
// moment already past, or a last day whose time has passed. Said for a new
// announcement and for a schedule just changed; the server says it for
// those alone too.
export function timeProblem(s: AnnounceSchedule, now: number): string {
    if (s.kind === 'once') {
        const at = zonedMoment(s.date, s.time, s.zone);

        return !Number.isNaN(at) && at < now ? ANNOUNCE_TEXT.past : '';
    }

    const end = trim(s.end);
    const last = end === '' ? Number.NaN : zonedMoment(end, s.time, s.zone);

    return !Number.isNaN(last) && last < now ? ANNOUNCE_TEXT.noTimeLeft : '';
}

// Which weekday of its month a date is, as a monthly schedule posts on it:
// "first Saturday". The fifth one is the last, which every month has.
export function weekdayOfMonth(date: string): string {
    const day = new Date(`${date}T12:00:00Z`);
    const weekday = WEEKDAYS[day.getUTCDay()];

    return weekday ? `${['first', 'second', 'third', 'fourth', 'last'][Math.floor((day.getUTCDate() - 1) / 7)]} ${weekday}` : '';
}

// "Every Monday and Thursday at 09:00, Europe/London, until 2027-03-01".
// Every so many days that make whole weeks is said with the weekday it falls
// on: "Every 2 weeks on Saturday at 12:00 from 2027-01-09, Europe/London".
export function scheduleWords(s: AnnounceSchedule): string {
    const until = s.kind !== 'once' && s.end ? `, until ${s.end}` : '';
    const where = s.zone ? `, ${s.zone}` : '';

    switch (s.kind) {
    case 'once':
        return `Once, on ${s.date} at ${s.time}${where}`;
    case 'days': {
        const days = s.every || 0;
        const weekday = WEEKDAYS[new Date(`${s.date}T12:00:00Z`).getUTCDay()];
        let every = days === 1 ? 'Every day' : `Every ${s.every} days`;
        if (days > 0 && days % 7 === 0 && weekday) {
            every = days === 7 ? `Every ${weekday}` : `Every ${days / 7} weeks on ${weekday}`;
        }

        return `${every} at ${s.time} from ${s.date}${where}${until}`;
    }
    case 'monthly': {
        const day = weekdayOfMonth(s.date);

        return `Every month${day ? ` on the ${day}` : ''} at ${s.time} from ${s.date}${where}${until}`;
    }
    default: {
        const days = [...new Set(s.weekdays || [])].sort((a, b) => a - b).map((day) => WEEKDAYS[day]).filter(Boolean);
        const named = days.length <= 1 ? days.join('') : `${days.slice(0, -1).join(', ')} and ${days[days.length - 1]}`;

        return `Every ${named} at ${s.time}${where}${until}`;
    }
    }
}

// A moment, in the announcement's own zone: "Mon 11 Jan, 09:00".
export function whenWords(ms: number, zone: string): string {
    try {
        return new Intl.DateTimeFormat('en-GB', {
            timeZone: zone || undefined,
            weekday: 'short',
            day: 'numeric',
            month: 'short',
            hour: '2-digit',
            minute: '2-digit',
            hourCycle: 'h23',
        }).format(new Date(ms));
    } catch {
        return new Date(ms).toISOString().slice(0, 16).replace('T', ' ');
    }
}

// Today in a zone, as YYYY-MM-DD.
export function todayIn(zone: string, now: Date): string {
    try {
        const parts = new Intl.DateTimeFormat('en-CA', {timeZone: zone || undefined, year: 'numeric', month: '2-digit', day: '2-digit'}).formatToParts(now);
        const part = (type: string) => parts.find((p) => p.type === type)?.value || '';

        return `${part('year')}-${part('month')}-${part('day')}`;
    } catch {
        return now.toISOString().slice(0, 10);
    }
}

// One line of the history, with the server's note where it gave one. A
// note that is a whole sentence follows the line; a short one ("kept: it
// has replies") joins the list after it.
export function copyWords(c: AnnounceCopy, channel: string, zone: string): string {
    const where = channel ? ` in ${channel}` : '';
    const when = whenWords(c.at, zone);

    switch (c.state) {
    case 'missed':
        if (channel) {
            return `${whenWords(c.for || c.at, zone)}: not posted${where}. ${c.note || ''}`.trim();
        }

        return `${whenWords(c.for || c.at, zone)}: ${c.note || 'Missed.'}`;
    case 'failed':
        return `${when}: not posted${where}. ${c.note || ''}`.trim();
    case 'removed':
        return `${when}: posted${where}, removed when the next copy was posted.${c.note ? ` ${c.note}` : ''}`;
    case 'claimed':
        return `${when}: being posted${where}.`;
    default: {
        const how = c.how === 'now' ? ' (Post now)' : c.how === 'late' ? ' (late)' : '';
        const note = c.note || '';
        const sentence = note.endsWith('.') ? ` ${note}` : '';
        const extra = [c.pinned ? 'pinned' : '', c.edited ? 'edited' : '', sentence ? '' : note].filter(Boolean).join('; ');

        return `${when}: posted${where}${how}${extra ? `; ${extra}` : ''}.${sentence}`;
    }
    }
}

// What Post now says it did, from the copies it answers: posted everywhere,
// in some of the channels, or nowhere, with the first reason.
export function postNowWords(name: string, copies: AnnounceCopy[]): string {
    const posted = copies.filter((c) => c.state === 'posted').length;
    if (copies.length > 0 && posted === 0) {
        const reason = copies.find((c) => c.note)?.note || '';

        return reason ? `Not posted: ${reason}` : 'Not posted.';
    }
    if (posted < copies.length) {
        return `Posted “${name}” in ${posted} of ${copies.length} channels. Its history says why not in the others.`;
    }

    return `Posted “${name}”. Its history says where.`;
}

// What Pause or Resume says it did, from the announcement it answers. One
// with no time left to post says so when it is resumed.
export function pauseWords(name: string, saved: Pick<AnnounceView, 'paused' | 'finished'>): string {
    if (saved.paused) {
        return `Paused “${name}”.`;
    }

    return saved.finished ? `Resumed “${name}”. It has no time left to post.` : `Resumed “${name}”: it posts from its next time on.`;
}

// Whether a picture can be shown in the preview: https, or uploaded here.
export function previewablePicture(address: string, origin: string): boolean {
    const text = (address || '').trim();
    if (/^https:\/\/[^\s/?#@]+/i.test(text)) {
        return true;
    }

    return origin !== '' && text.startsWith(`${origin}/plugins/`) && /\/static\/announce\/[0-9a-f]{16}$/.test(text);
}
