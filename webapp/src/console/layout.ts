// Where every section of the settings page is, and which settings it shows
// when: System Console > Plugins > Matty, drawn by console/ConsolePage.tsx
// from plugin.json. This file decides and imports nothing, so
// build/check-console.mjs runs it as it is written and holds it to
// plugin.json: a section there that is on no tab here, or a setting named
// here that is not there, fails make check-webapp.
//
// A new setting needs nothing here. A new section needs its key on a tab;
// its switch in MASTERS, if everything else in it waits for one; and its
// line in FEATURES, if it is something an admin switches on.

export type Tab = {key: string; title: string; sections: string[]};

export const OVERVIEW = 'overview';

export const TABS: Tab[] = [
    {key: OVERVIEW, title: 'Overview', sections: []},
    {key: 'streams', title: 'Streams', sections: ['origin', 'panel', 'streams', 'badge', 'twitch', 'media']},
    {key: 'clips', title: 'Clips', sections: ['clips']},
    {key: 'voice', title: 'Voice', sections: ['voice', 'voicetalk', 'soundboard', 'bridge']},
    {key: 'chat', title: 'Chat', sections: ['announcements', 'birthdays', 'history', 'purge', 'pictures', 'gifpicker', 'formats', 'bot']},
    {key: 'people', title: 'People', sections: ['airtime', 'levels', 'looks', 'steam', 'hytale']},
    {key: 'access', title: 'Access', sections: ['access', 'appcheck', 'inactive']},
    {key: 'notifications', title: 'Notifications', sections: ['push', 'ntfy']},
    {key: 'appearance', title: 'Appearance', sections: ['branding', 'theme']},
    {key: 'server', title: 'Server', sections: ['updates', 'backup', 'support']},
];

// A section that is on no tab is still shown: on the last one.
export function tabOf(section: string): string {
    const tab = TABS.find((candidate) => candidate.sections.includes(section));

    return (tab || TABS[TABS.length - 1]).key;
}

// The sections of a tab that this plugin.json has, in the tab's order, and
// on the last tab the ones no tab names.
export function sectionsOf(tab: string, known: string[]): string[] {
    const named = TABS.find((candidate) => candidate.key === tab);
    if (!named) {
        return [];
    }
    const listed = named.sections.filter((key) => known.includes(key));
    if (tab !== TABS[TABS.length - 1].key) {
        return listed;
    }

    return [...listed, ...known.filter((key) => !TABS.some((candidate) => candidate.sections.includes(key)))];
}

// The switch everything else in a section waits for. While it is off, the
// section is its switch, and a button that shows the rest: some of it works
// with the switch off (disconnecting somebody from Steam), and some of it is
// filled in before switching on.
export const MASTERS: Record<string, string> = {
    announcements: 'EnableAnnouncements',
    badge: 'EnableLiveBadge',
    birthdays: 'EnableBirthdays',
    bridge: 'EnableChatBridge',
    clips: 'EnableClips',
    formats: 'TryAVIF',
    gifpicker: 'ProxyGifPicker',
    history: 'EnableHistoryCleanup',
    hytale: 'EnableHytale',
    inactive: 'EnableInactiveAccounts',
    levels: 'EnableLevels',
    looks: 'EnableProfileLooks',
    media: 'MediaLookup',
    ntfy: 'EnableNtfy',
    pictures: 'KeepPictures',
    purge: 'EnableDatabaseCleanup',
    push: 'EnablePush',
    soundboard: 'EnableSoundboard',
    steam: 'EnableSteam',
    twitch: 'EnableTwitchLive',
    voice: 'EnableVoice',
    voicetalk: 'EnableVoiceTalk',
};

// What the Overview lists, by section: its switch, and the settings it does
// nothing without. One that is still empty, or off, is said beside the
// switch once the feature is on.
export type Feature = {section: string; setting: string; needs?: string[]};

export const FEATURES: Feature[] = [
    {section: 'badge', setting: 'EnableLiveBadge'},
    {section: 'twitch', setting: 'EnableTwitchLive', needs: ['TwitchClientID', 'TwitchClientSecret']},
    {section: 'media', setting: 'MediaLookup'},
    {section: 'clips', setting: 'EnableClips'},
    {section: 'voice', setting: 'EnableVoice', needs: ['MumbleServer']},
    {section: 'voicetalk', setting: 'EnableVoiceTalk', needs: ['EnableVoice', 'MumbleServer']},
    {section: 'soundboard', setting: 'EnableSoundboard', needs: ['EnableVoice', 'MumbleServer']},
    {section: 'bridge', setting: 'EnableChatBridge', needs: ['MumbleServer', 'BridgeChannel']},
    {section: 'announcements', setting: 'EnableAnnouncements'},
    {section: 'birthdays', setting: 'EnableBirthdays', needs: ['BirthdayChannel']},
    {section: 'history', setting: 'EnableHistoryCleanup'},
    {section: 'purge', setting: 'EnableDatabaseCleanup'},
    {section: 'pictures', setting: 'KeepPictures'},
    {section: 'gifpicker', setting: 'ProxyGifPicker'},
    {section: 'airtime', setting: 'EnableLeaderboard'},
    {section: 'levels', setting: 'EnableLevels'},
    {section: 'looks', setting: 'EnableProfileLooks'},
    {section: 'steam', setting: 'EnableSteam', needs: ['SteamWebAPIKey']},
    {section: 'hytale', setting: 'EnableHytale', needs: ['HytaleClientID', 'HytaleClientSecret']},
    {section: 'inactive', setting: 'EnableInactiveAccounts'},
    {section: 'push', setting: 'EnablePush'},
    {section: 'ntfy', setting: 'EnableNtfy', needs: ['NtfyServer', 'NtfyTopic']},
    {section: 'theme', setting: 'EnableTheme', needs: ['Theme']},
    {section: 'updates', setting: 'EnableUpdates'},
];

// Settings most servers never touch, under Advanced at the end of their
// section.
export const ADVANCED: Record<string, string[]> = {
    origin: ['PollIntervalSeconds', 'OfflineGraceChecks', 'BasicAuthUsername', 'BasicAuthPassword'],
    appcheck: ['AppCheckCertificates', 'AppCheckBootKeys'],
    push: ['PushAllowedHosts', 'PushOnlyListed', 'PushContact'],
    ntfy: ['NtfyUsername', 'NtfyTokenFile'],
    voice: ['MumbleUsername', 'VoiceHiddenNames'],
    voicetalk: ['VoiceTalkNoBudget'],
    levels: ['LevelXPMin', 'LevelXPMax', 'LevelCooldownSeconds'],
};

// A card or a setting that other sections' settings use as well, and those
// switches of theirs: while one is on, it is in view with its own section's off.
export const KEPT: Record<string, string[]> = {
    HistoryFiles: ['EnableDatabaseCleanup'],
    HistoryHour: ['EnableDatabaseCleanup', 'AlwaysOnChatDaily'],
    HistoryZone: ['EnableDatabaseCleanup', 'AlwaysOnChatDaily'],
    VoiceTalkStatus: ['EnableVoice'],
};

// A setting that does nothing while another one of its section stands as it
// does: shown only while that one is on, or filled in (no values here), or
// is one of the values named.
export type Condition = {setting: string; values?: string[]};

export const CONDITIONS: Record<string, Condition> = {
    AlwaysOnChatDaily: {setting: 'EnableStreamChat'},
    AppCheckComputers: {setting: 'DesktopAppCheck', values: ['approved']},
    AppCheckOthers: {setting: 'AppCheck', values: ['require']},
    BannerColor: {setting: 'BannerText'},
    BannerPlacement: {setting: 'BannerText'},
    ChannelPictures: {setting: 'AlwaysOnStreamKeys'},
    ChannelAchievements: {setting: 'EnableAchievements'},
    ClipShareChannel: {setting: 'ShareNewClips'},
    EnableBiggestFans: {setting: 'TopWatchers'},
    InactiveWarnDays: {setting: 'InactiveWarn'},
    HistoryChannels: {setting: 'HistoryScope', values: ['listed', 'except']},
    PreviewPictures: {setting: 'LivePreviews'},
    KeepGifsMB: {setting: 'KeepGifs'},
    LevelAnnounceChannel: {setting: 'LevelAnnounce', values: ['named']},
    ThemeApply: {setting: 'EnableTheme'},
};

// ---- Values ----------------------------------------------------------------

// A setting as plugin.json has it, of what the page uses.
export type SchemaSetting = {
    key: string;
    display_name?: string;
    type: string;
    help_text?: string;
    placeholder?: string;
    default?: unknown;
    options?: Array<{display_name: string; value: string}>;
    secret?: boolean;
};

export type SchemaSection = {
    key: string;
    title?: string;
    subtitle?: string;
    settings: SchemaSetting[];
};

// What a setting is worth on the page. A setting nobody has saved has no
// value in Mattermost's configuration, and the server then uses the default
// in plugin.json, so that is what the page shows; a dropdown without one
// shows its first choice, as Mattermost's own does.
export function valueOf(setting: SchemaSetting, value: unknown): unknown {
    const given = value === undefined || value === null ? setting.default : value;
    switch (setting.type) {
    case 'bool':
        return given === true || given === 'true';
    case 'number': {
        const parsed = typeof given === 'number' ? given : parseInt(String(given ?? ''), 10);

        return Number.isFinite(parsed) ? parsed : 0;
    }
    case 'dropdown': {
        const text = String(given ?? '');

        return text === '' ? setting.options?.[0]?.value ?? '' : text;
    }
    default:
        return String(given ?? '');
    }
}

// Whether a value counts as filled in, or on.
export function isSet(value: unknown): boolean {
    return typeof value === 'string' ? value.trim() !== '' : Boolean(value);
}

// The value of a setting by its key in plugin.json; undefined for one this
// plugin.json does not have.
export type Values = (key: string) => unknown;

export function applies(key: string, values: Values): boolean {
    const condition = CONDITIONS[key];
    if (!condition) {
        return true;
    }
    const value = values(condition.setting);
    if (value === undefined) {
        return true;
    }

    return condition.values ? condition.values.includes(String(value)) : isSet(value);
}

// What a feature that is on still needs, by the settings' keys.
export function missing(feature: Feature | undefined, values: Values): string[] {
    if (!feature || values(feature.setting) !== true) {
        return [];
    }

    return (feature.needs || []).filter((key) => {
        const value = values(key);

        return value !== undefined && !isSet(value);
    });
}

// How a section's settings stand on the page: the ones in view, the ones
// under Advanced, and the ones its switch hides while it is off.
export type SectionView = {plain: string[]; advanced: string[]; folded: string[]};

export function viewOf(section: SchemaSection, values: Values, opened: boolean): SectionView {
    const view: SectionView = {plain: [], advanced: [], folded: []};
    const master = MASTERS[section.key];
    const folds = master !== undefined && values(master) !== true && !opened;
    const advanced = ADVANCED[section.key] || [];

    for (const {key} of section.settings) {
        if (key === master) {
            view.plain.push(key);
        } else if (folds && !KEPT[key]?.some((other) => values(other) === true)) {
            view.folded.push(key);
        } else if (applies(key, values)) {
            (advanced.includes(key) ? view.advanced : view.plain).push(key);
        }
    }

    return view;
}

// ---- Help ------------------------------------------------------------------

// A help text's first line is the short one, always in view. Everything
// after it is behind More.
export function helpOf(text: string | undefined): {lead: string; rest: string[]} {
    const lines = (text || '').split('\n').map((line) => line.trim()).filter((line) => line !== '');

    return {lead: lines[0] || '', rest: lines.slice(1)};
}

// A line of help in pieces: words, words in bold, code, and links. The only
// Markdown the texts in plugin.json use.
export type Piece = {kind: 'text' | 'strong' | 'code' | 'link'; text: string; href?: string};

const PIECES = /`([^`]+)`|\*\*(.+?)\*\*|\[([^\]]+)\]\((https:\/\/[^)\s]+)\)/g;

export function piecesOf(line: string): Piece[] {
    const pieces: Piece[] = [];
    let at = 0;
    for (const match of line.matchAll(PIECES)) {
        if (match.index > at) {
            pieces.push({kind: 'text', text: line.slice(at, match.index)});
        }
        if (match[1] !== undefined) {
            pieces.push({kind: 'code', text: match[1]});
        } else if (match[2] !== undefined) {
            pieces.push({kind: 'strong', text: match[2].replace(/`/g, '')});
        } else {
            pieces.push({kind: 'link', text: match[3], href: match[4]});
        }
        at = match.index + match[0].length;
    }
    if (at < line.length) {
        pieces.push({kind: 'text', text: line.slice(at)});
    }

    return pieces;
}

// The first sentence of a section's subtitle, for the Overview.
export const firstSentence = (text: string): string => (/^.*?[.!?](?=\s|$)/).exec(text)?.[0] || text;

// ---- Search ----------------------------------------------------------------

const plainText = (text: string): string => text.replace(/\*\*|`/g, '').toLowerCase();

// The words of a search, every one of which has to be found.
export function wordsOf(query: string): string[] {
    return plainText(query).split(/\s+/).filter((word) => word !== '');
}

function foundIn(section: SchemaSection, words: string[], deep: boolean): string[] {
    const title = plainText(section.title || '');
    if (words.every((word) => title.includes(word))) {
        return section.settings.map((setting) => setting.key);
    }

    return section.settings.filter((setting) => {
        const text = [
            section.title,
            setting.display_name,
            setting.key,
            deep ? setting.help_text : helpOf(setting.help_text).lead,
            ...(setting.options || []).map((option) => option.display_name),
        ].map((part) => plainText(part || '')).join('\n');

        return words.every((word) => text.includes(word));
    }).map((setting) => setting.key);
}

// What a search finds, by section, each with the keys of its settings that
// match: by name, first line of help, choices or key, and all of a section's
// when it is the section that is found, by its title. Only when that finds
// nothing are the words behind More looked through as well.
export function search(sections: SchemaSection[], query: string): Map<string, string[]> {
    const words = wordsOf(query);
    const look = (deep: boolean) => sections.
        map((section): [string, string[]] => [section.key, foundIn(section, words, deep)]).
        filter(([, keys]) => keys.length > 0);
    if (words.length === 0) {
        return new Map();
    }
    const first = look(false);

    return new Map(first.length > 0 ? first : look(true));
}
