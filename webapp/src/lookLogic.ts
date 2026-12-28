// Profile looks, as the web panel draws and sets them (contract/README.md,
// "Profile looks"): the colour of somebody's name, a background behind it in
// Matty's member list, an accent for their profile, and a picture behind
// their name, slightly softened and under a scrim. The server works every
// colour out; this file chooses which of the colours it was given to draw
// where, by the contract's one rule, and what a row will look like with a
// background or a picture still being chosen. Imports nothing, so
// build/check-looks.mjs runs it as written.

export const LOOK_HEADING = 'Your colours';
export const LOOK_NAME = 'Name';
export const LOOK_BACKGROUND = 'Background';
export const LOOK_ACCENT = 'Accent';
export const LOOK_CLEAR = 'None';
export const LOOK_REMOVE = 'Clear all';
export const LOOK_REMOVE_ARMED = 'Click again to clear your colours';
export const LOOK_SAVED = 'Your colours are saved.';
export const LOOK_REMOVED = 'Your colours are cleared.';
export const LOOK_HINT = 'Your name in this colour, and the background behind it in Matty\u2019s member list. The server lightens or darkens a name or an accent until it reads on dark and light themes, and a background until words can be read on it.';

export const LOOK_PICTURE_HEADING = 'Picture behind your name';
export const LOOK_PICTURE_CHOOSE = 'Choose a picture';
export const LOOK_PICTURE_ADJUST = 'Adjust';
export const LOOK_PICTURE_REMOVE = 'Remove';
export const LOOK_PICTURE_REMOVE_ARMED = 'Click again to remove your picture';
export const LOOK_PICTURE_SAVED = 'Your picture is saved.';
export const LOOK_PICTURE_REMOVED = 'Your picture is removed.';
export const LOOK_PICTURE_HINT = 'Behind your name in Matty\u2019s member list, under a wash of your background colour. A WebP, a JPEG, a PNG, an AVIF or a GIF; only a GIF stays animated.';

// The two previews' words.
export const LOOK_PREVIEW_DARK = 'Dark theme';
export const LOOK_PREVIEW_LIGHT = 'Light theme';
export const LOOK_PREVIEW_LINE = 'Online';

// What the file picker offers: a still is cut here and sent as a WebP, or as
// a JPEG to a server that takes none, and a GIF is sent whole.
export const LOOK_PICTURE_ACCEPT = 'image/webp,image/jpeg,image/png,image/avif,image/gif';

// The server's limits (server/looks.go), and its words for a picture that
// breaks them, said here too before anything is sent.
export const LOOK_PICTURE_MAX_BYTES = 256 << 10;
export const LOOK_PICTURE_GIF_MAX_BYTES = 1 << 20;
export const LOOK_PICTURE_NOT_A_PICTURE = 'A picture behind your name must be a WebP or a JPEG cut to the row, at most 600 by 100 pixels, or a GIF of at most 640 by 640 pixels and 150 frames.';
export const LOOK_PICTURE_TOO_LARGE = 'That picture is too large. A still picture can be up to 256 KB, and a GIF up to 1 MB.';
export const LOOK_PICTURE_TOO_TALL = 'This GIF is too tall to go behind a name. Choose a wider one.';

// How a picture is drawn behind a name (the contract): softened by a blur of
// this standard deviation in CSS pixels, which is what CSS's blur() takes,
// under the scrim at this opacity.
export const LOOK_BLUR_PX = 1;
export const LOOK_SCRIM = 0.7;

// The row is six wide by one high; a still is sent at most 600 by 100, never
// under 16 high or 96 wide.
export const ROW_ASPECT = 6;
const ROW_MAX_W = 600;
const ROW_MAX_H = 100;
const ROW_MIN_H = 16;

// A surface is dark under this relative luminance (the contract's rule).
const DARK_BELOW = 0.18;

// type is "webp", "jpeg" or "gif".
export type LookPicture = {v: string; type: string; crop?: number[]};

export type LookEntry = {
    name?: string;
    nameOnDark?: string;
    nameOnLight?: string;
    background?: string;

    // The background as chosen, only when the server had to move it for the
    // row's text to read; background is then the shade it moved it to.
    chosenBackground?: string;
    accent?: string;
    accentOnDark?: string;
    accentOnLight?: string;
    text?: string;
    picture?: LookPicture;
};

export type LookList = {version: string; people: Record<string, LookEntry>};

// A colour as the server writes one, or null.
function channels(hex: string | undefined): [number, number, number] | null {
    if (!hex || !/^#[0-9a-fA-F]{6}$/.test(hex)) {
        return null;
    }

    return [1, 3, 5].map((at) => parseInt(hex.slice(at, at + 2), 16)) as [number, number, number];
}

// WCAG 2.1's relative luminance of "#rrggbb", or of "r, g, b" as
// Mattermost's --*-rgb variables write one; null for neither.
export function luminanceOf(color: string): number | null {
    const trimmed = color.trim();
    let rgb = channels(trimmed);
    if (!rgb) {
        const parts = trimmed.split(',').map((part) => Number(part.trim()));
        if (parts.length !== 3 || !parts.every((part) => Number.isFinite(part) && part >= 0 && part <= 255)) {
            return null;
        }
        rgb = parts as [number, number, number];
    }

    const [r, g, b] = rgb.map((value) => {
        const channel = value / 255;

        return channel <= 0.04045 ? channel / 12.92 : Math.pow((channel + 0.055) / 1.055, 2.4);
    });

    return (0.2126 * r) + (0.7152 * g) + (0.0722 * b);
}

// Whether a surface is dark, by the contract's rule; an unreadable one is
// taken as light, as Mattermost's default theme is.
export function isDarkSurface(color: string): boolean {
    const luminance = luminanceOf(color);

    return luminance !== null && luminance < DARK_BELOW;
}

// Whether the entry draws a row of its own: a background or a picture.
export function hasRow(entry: LookEntry | null | undefined): boolean {
    return Boolean(entry && (channels(entry.background) || entry.picture));
}

// The name's colour on a surface: nameOnDark on a dark one, nameOnLight on
// a light one, or '' for none (the surface's own colour).
export function nameColorOn(entry: LookEntry | null | undefined, surfaceDark: boolean): string {
    if (!entry) {
        return '';
    }

    return (surfaceDark ? entry.nameOnDark : entry.nameOnLight) || '';
}

// A person's name on the panel's own surface (its cards, its boards): their
// colour for the theme, only for a reader who has colorful names on.
export function nameColorFor(entry: LookEntry | null | undefined, colorful: boolean, surfaceDark: boolean): string {
    return colorful ? nameColorOn(entry, surfaceDark) : '';
}

export type RowColors = {
    // The row's own ground, '' for the theme's.
    background: string;

    // The scrim's colour over a picture, '' for no picture.
    scrim: string;

    // The name, and every other word and chip on the row; '' for the
    // theme's own.
    name: string;
    text: string;
};

// How a member row is drawn for somebody's look (the contract): on a row
// with a background or a picture, everything is in the server's text colour
// but the name of a reader who has colorful names on, which takes the variant
// for the row's surface (the background, or black under a picture without
// one). Without either, only the name changes, for a reader who has colorful
// names on, by the theme's surface.
export function rowColors(entry: LookEntry | null | undefined, colorful: boolean, themeDark: boolean): RowColors {
    if (!entry || !hasRow(entry)) {
        return {background: '', scrim: '', name: nameColorFor(entry, colorful, themeDark), text: ''};
    }

    const ground = channels(entry.background) ? (entry.background as string) : '#000000';
    const text = entry.text || (isDarkSurface(ground) ? '#ffffff' : '#111114');
    const named = nameColorFor(entry, colorful, isDarkSurface(ground));

    return {
        background: entry.picture ? '' : ground,
        scrim: entry.picture ? ground : '',
        name: named || text,
        text,
    };
}

// WCAG 2.1's contrast ratio of two sRGB colours, each channel 0 to 255.
function contrastOf(a: number[], b: number[]): number {
    const [high, low] = [luminanceOf(a.join(',')) ?? 0, luminanceOf(b.join(',')) ?? 0].sort((x, y) => y - x);

    return (high + 0.05) / (low + 0.05);
}

// The scrim over a picture in the colour ground, over pure black and over
// pure white, per channel in sRGB (the contract): every pixel of the row lies
// between the two.
export function scrimComposites(ground: string): [number[], number[]] {
    const surface = channels(ground) || [0, 0, 0];
    const over = (under: number) => surface.map((value) => (LOOK_SCRIM * value) + ((1 - LOOK_SCRIM) * under));

    return [over(0), over(255)];
}

// Whether a colour reads at least 4.5:1 on a row with this ground: on the
// ground, or on both of a picture's composites.
export function readsOnRow(color: string | undefined, ground: string, picture: boolean): boolean {
    const rgb = channels(color);
    const surfaces = picture ? scrimComposites(ground) : [channels(ground) || [0, 0, 0]];

    return Boolean(rgb) && surfaces.every((surface) => contrastOf(rgb as number[], surface) >= 4.5 - 1e-9);
}

// The ground a row is drawn with for a background as chosen, and the text on
// it, as the server works them out (server/looks_color.go,
// readableBackground): the background itself when white or #111114 reads
// there, the row's own side first, or the nearest shade where one does, by
// whole hundredths of the way to black for a dark ground with white on it or
// to white for a light one with #111114, whichever is fewer.
export function readableRow(chosen: string, picture: boolean): {ground: string; text: string} {
    const from = channels(chosen) || [0, 0, 0];
    const sides = [{dark: true, text: '#ffffff', toward: 0}, {dark: false, text: '#111114', toward: 255}];
    if (!isDarkSurface(chosen)) {
        sides.reverse();
    }

    const as = sides.find((side) => readsOnRow(side.text, chosen, picture));
    if (as) {
        return {ground: chosen, text: as.text};
    }

    for (let step = 1; step < 100; step++) {
        for (const {dark, text, toward} of sides) {
            const ground = `#${from.map((value) => Math.floor(((value * (100 - step)) + (toward * step) + 50) / 100).toString(16).padStart(2, '0')).join('')}`;
            if (isDarkSurface(ground) === dark && readsOnRow(text, ground, picture)) {
                return {ground, text};
            }
        }
    }

    return {ground: sides[0].dark ? '#000000' : '#ffffff', text: sides[0].text};
}

// The background as somebody chose it, '' for none: what the editor's picker
// stands at.
export function chosenBackground(entry: LookEntry | null | undefined): string {
    return entry?.chosenBackground || entry?.background || '';
}

// The look to preview a picture just chosen with, before the server has
// answered for it: the look as it stands when it already has a picture;
// otherwise the same look with a picture, its ground and its text as the
// server will give them, and only the name colours that read there too, so a
// name the server would still move is drawn in the text colour until it
// answers.
export function withChosenPicture(entry: LookEntry | null | undefined): LookEntry {
    if (entry?.picture) {
        return entry;
    }

    const chosen = chosenBackground(entry);
    const {ground, text} = readableRow(channels(chosen) ? chosen : '#000000', true);
    const kept = (color: string | undefined) => (readsOnRow(color, ground, true) ? color : undefined);

    return {
        ...(entry || {}),
        nameOnDark: kept(entry?.nameOnDark),
        nameOnLight: kept(entry?.nameOnLight),
        background: channels(chosen) ? ground : undefined,
        text,
        picture: {v: '', type: 'jpeg'},
    };
}

// Whether the snapshot says pictures behind names are on (its
// looks.pictures); the section for one shows only then.
export function picturesOn(looks: {pictures?: boolean} | null | undefined): boolean {
    return looks?.pictures === true;
}

// Somebody's look in GET /looks, or null for none.
export function lookOf(list: LookList | null | undefined, userId: string): LookEntry | null {
    return (userId && list?.people?.[userId]) || null;
}

// The size a still is sent at, from the size of the part cut out of it in
// its own pixels (six by one): at most 600 by 100, and never under 16 high.
export function rowOut(cutW: number, cutH: number): {w: number; h: number} {
    if (cutW > ROW_MAX_W) {
        return {w: ROW_MAX_W, h: ROW_MAX_H};
    }
    if (cutH < ROW_MIN_H) {
        return {w: ROW_ASPECT * ROW_MIN_H, h: ROW_MIN_H};
    }

    const w = Math.max(ROW_ASPECT * ROW_MIN_H, Math.round(cutW));

    return {w, h: Math.max(ROW_MIN_H, Math.round(w / ROW_ASPECT))};
}

// What is wrong with a picture chosen, said before anything is sent, or ''.
export function chosenPictureProblem(file: {type: string; size: number}): string {
    if (file.type === 'image/gif') {
        return file.size > LOOK_PICTURE_GIF_MAX_BYTES ? LOOK_PICTURE_TOO_LARGE : '';
    }

    return ['image/webp', 'image/jpeg', 'image/png', 'image/avif'].includes(file.type) ? '' : LOOK_PICTURE_NOT_A_PICTURE;
}

// The body of PUT /me/look for one colour: "#rrggbb", or null to clear it.
export function lookChange(field: 'name' | 'background' | 'accent', value: string): Record<string, string | null> {
    return {[field]: channels(value) ? value.toLowerCase() : null};
}

// The colour an <input type="color"> starts at for a field: the colour as
// chosen, or a grey for none.
export function inputColor(value: string | undefined): string {
    return channels(value) ? (value as string).toLowerCase() : '#808080';
}

// The theme's two surfaces the previews are drawn on: Matty's dark and light
// cards.
export const PREVIEW_DARK_GROUND = '#1b1b1f';
export const PREVIEW_LIGHT_GROUND = '#f3f3f6';
export const PREVIEW_DARK_TEXT = '#f2f2f2';
export const PREVIEW_LIGHT_TEXT = '#111114';
