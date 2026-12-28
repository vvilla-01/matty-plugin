// Profile banners, as the web panel sets them: one picture a person, drawn
// across the top of their profile in Matty (contract/README.md, "Profile
// banners"). Imports nothing, so build/check-banner.mjs runs it as written.
//
// A still picture is cut here, in the browser, to three wide by one high and
// sent at 1500 by 500 at most, as Matty sends it: as a WebP where the server
// takes one, and a JPEG otherwise. So it may be anything a browser opens, an
// AVIF too, which the server itself takes from nobody. A GIF is never
// re-encoded: it is sent whole, with the part chosen as its crop, and Adjust
// changes the part of a GIF already set. Everything else the server decides
// and says in its own sentences.

export const BANNER_HEADING = 'Profile banner';
export const BANNER_CHOOSE = 'Choose a picture';
export const BANNER_ADJUST = 'Adjust';
export const BANNER_REMOVE = 'Remove';

// Under the band.
export const BANNER_HINT = 'Shown across the top of your profile in Matty. A WebP, a JPEG, a PNG, an AVIF or a GIF; only a GIF keeps playing.';

// What Remove's first press changes it to, and what is said once it is gone.
export const BANNER_REMOVE_ARMED = 'Click again to remove your banner';
export const BANNER_REMOVED = 'Your banner is removed.';
export const BANNER_SAVED = 'Your banner is saved.';

// What the file picker offers.
export const BANNER_ACCEPT = 'image/webp,image/jpeg,image/png,image/avif,image/gif';

// The server's limits (server/banners.go), and its words for a picture that
// breaks them, said here too before anything is sent.
export const BANNER_MAX_BYTES = 2 << 20;
export const BANNER_GIF_MAX_BYTES = 8 << 20;
export const BANNER_NOT_A_PICTURE = 'A banner must be a WebP, a JPEG, a PNG or a GIF, from 64 to 2400 pixels on each side.';
export const BANNER_TOO_LARGE = 'That picture is too large. A still picture can be up to 2 MB, and a GIF up to 8 MB.';
export const BANNER_GIF_TOO_TALL = 'This GIF is too tall to be a banner. Choose a wider one.';

// The most a still is sent as, and the least it is sent high.
const MAX_WIDTH = 1500;
const MAX_HEIGHT = 500;
const MIN_SIDE = 64;

// The smallest part of a picture the server takes as a crop, and how far past
// the picture's edge rounding may take one.
const MIN_CROP = 0.05;
const CROP_SLACK = 1.0001;

// The smallest part of a GIF the cropper lets be chosen, across and down: a
// little over the server's smallest crop, so that writing it with four places
// never takes it under. Matty's cropper keeps the same.
export const GIF_CROP_MIN_PART = 0.0502;

export type BannerKind = 'still' | 'gif' | '';

// A still picture is cut here, and so is a WebP or an AVIF that moves, which
// stops; a GIF is sent as it is; anything else is not a banner.
export function bannerKindOf(type: string): BannerKind {
    if (type === 'image/gif') {
        return 'gif';
    }

    return ['image/webp', 'image/jpeg', 'image/png', 'image/avif'].includes(type) ? 'still' : '';
}

// The size a still is sent at, from the size of the part cut out of it in its
// own pixels (three by one): at most 1500 by 500, and never under 64 high, as
// Matty's bannerCut has it.
export function bannerOut(cutW: number, cutH: number): {w: number; h: number} {
    if (cutW > MAX_WIDTH) {
        return {w: MAX_WIDTH, h: MAX_HEIGHT};
    }
    if (cutH < MIN_SIDE) {
        return {w: 3 * MIN_SIDE, h: MIN_SIDE};
    }

    const w = Math.round(cutW);

    return {w, h: Math.max(MIN_SIDE, Math.round(w / 3))};
}

// One number of a crop as the contract writes it: from 0 to 1, a plain
// decimal with at most four places and no trailing zeros.
export function cropNumber(value: number): string {
    const kept = Math.min(1, Math.max(0, Number.isFinite(value) ? value : 0));

    return kept.toFixed(4).replace(/\.?0+$/, '') || '0';
}

// "x,y,w,h", for the upload's ?crop=.
export function cropQuery(crop: number[]): string {
    return crop.map(cropNumber).join(',');
}

// The part of the picture inside the cropper's frame, as fractions of the
// picture: the frame is stageW by stageH, the picture imageW by imageH drawn
// at scale with its top left corner at (x, y), which is never inside the
// frame.
export function regionOf(frame: {stageW: number; stageH: number; imageW: number; imageH: number; scale: number; x: number; y: number}): number[] {
    const shownW = frame.imageW * frame.scale;
    const shownH = frame.imageH * frame.scale;

    return [-frame.x / shownW, -frame.y / shownH, frame.stageW / shownW, frame.stageH / shownH];
}

// A crop from GET /banners, or null for one a client cannot use, which is
// drawn as none.
export function usableCrop(value: unknown): number[] | null {
    if (!Array.isArray(value) || value.length !== 4 || !value.every((n) => typeof n === 'number' && Number.isFinite(n) && n >= 0 && n <= 1)) {
        return null;
    }

    const [x, y, w, h] = value as number[];
    if (w < MIN_CROP || h < MIN_CROP || x + w > CROP_SLACK || y + h > CROP_SLACK) {
        return null;
    }

    return [x, y, w, h];
}

// How the picture is drawn into a band three wide by one high: the crop
// fills it, or, with none, the middle of the picture does.
export function bannerLook(crop: number[] | null): {size: string; position: string} {
    if (!crop) {
        return {size: 'cover', position: '50% 50%'};
    }

    const [x, y, w, h] = crop;
    const along = (start: number, part: number) => (part >= 1 ? 0 : Math.min(100, Math.max(0, (start / (1 - part)) * 100)));
    const percent = (value: number) => `${Number(value.toFixed(2))}%`;

    return {size: `${percent(100 / w)} auto`, position: `${percent(along(x, w))} ${percent(along(y, h))}`};
}

// Whether somebody may set a banner, as Matty decides it: anybody but a guest
// account or a bot. Somebody Mattermost has not loaded yet is let try, and
// the server says no if it must.
export function mayHaveBanner(user: {roles?: string; is_bot?: boolean} | undefined): boolean {
    if (!user) {
        return true;
    }

    return !user.is_bot && !(user.roles || '').split(' ').includes('system_guest');
}

// What is wrong with a picture chosen, said before anything is sent, or ''.
// A still of any size is cut here and sent small; a GIF is sent as it is, so
// one over the server's limit is refused here.
export function chosenProblem(file: {type: string; size: number}): string {
    const kind = bannerKindOf(file.type);
    if (kind === '') {
        return BANNER_NOT_A_PICTURE;
    }

    return kind === 'gif' && file.size > BANNER_GIF_MAX_BYTES ? BANNER_TOO_LARGE : '';
}

// Somebody's banner in GET /banners, or null for none.
export function bannerOf<T>(list: {people?: Record<string, T>} | null | undefined, userId: string): T | null {
    return list?.people?.[userId] || null;
}

// Whether a refusal says the banner is no longer the one the section shows:
// 409 for a part chosen for another picture, 404 for a banner that is gone or
// no longer current. The section then reads GET /banners again.
export function rereadsBanner(reason: unknown): boolean {
    const status = typeof reason === 'object' && reason !== null ? (reason as {status?: unknown}).status : undefined;

    return status === 409 || status === 404;
}

// Where the cropper starts for a part chosen before: the zoom that makes the
// part fill the frame's width (from 1 to maxZoom), and the picture's top left
// corner so that the part's top left is at the frame's, kept so that the
// picture covers the frame. regionOf of the result gives the part back.
export function cropperStart(start: {stageW: number; stageH: number; imageW: number; imageH: number; crop: number[]; maxZoom: number}): {zoom: number; x: number; y: number} {
    const {stageW, stageH, imageW, imageH, crop, maxZoom} = start;
    const cover = Math.max(stageW / imageW, stageH / imageH);
    const zoom = Math.min(maxZoom, Math.max(1, stageW / (crop[2] * imageW) / cover));
    const shownW = imageW * cover * zoom;
    const shownH = imageH * cover * zoom;

    return {
        zoom,
        x: Math.min(0, Math.max(stageW - shownW, -crop[0] * shownW)),
        y: Math.min(0, Math.max(stageH - shownH, -crop[1] * shownH)),
    };
}

// How far a GIF may be zoomed in the cropper's frame: up to maxZoom, but never
// so far that the part inside the frame is under GIF_CROP_MIN_PART of the
// picture across or down, and never under 1, where the picture just covers
// the frame.
export function gifMaxZoom(frame: {stageW: number; stageH: number; imageW: number; imageH: number; maxZoom: number}): number {
    const {stageW, stageH, imageW, imageH, maxZoom} = frame;
    const cover = Math.max(stageW / imageW, stageH / imageH);
    const across = stageW / (imageW * cover * GIF_CROP_MIN_PART);
    const down = stageH / (imageH * cover * GIF_CROP_MIN_PART);

    return Math.max(1, Math.min(maxZoom, across, down));
}

// Whether a GIF has no part the server takes in the cropper's frame: at zoom
// 1 its whole width is in the frame, and even that part, as it is sent, is
// under a twentieth of the picture down. Zooming in only makes the part
// smaller, so there is nothing to send.
export function gifTooTall(frame: {stageW: number; stageH: number; imageW: number; imageH: number}): boolean {
    const {stageW, stageH, imageW, imageH} = frame;
    const cover = Math.max(stageW / imageW, stageH / imageH);

    return Number(cropNumber(stageH / (imageH * cover))) < MIN_CROP;
}

// How far a scroller moves, in pixels, for a part of what it holds to show
// whole: nothing when it shows already, down until its foot shows when it is
// below, up until its top shows when it is above; a part taller than the view
// is shown from its top. Both boxes are on the screen, top above bottom.
export function scrollToShow(view: {top: number; bottom: number}, part: {top: number; bottom: number}): number {
    if (part.top < view.top) {
        return part.top - view.top;
    }
    if (part.bottom > view.bottom) {
        return Math.min(part.bottom - view.bottom, part.top - view.top);
    }

    return 0;
}
