// Making the pictures the panel sends: the types to try, in order, and a
// canvas's picture in one of them or none. Imports nothing, so
// build/check-pictures.mjs runs it as written.
//
// WebP first, since at the same look it is smaller than a JPEG and keeps what
// is see-through, wherever the server takes it: a snapshot with no pictures
// in it is a plugin from before it did, which gets what it always got. JPEG
// last, which every server and every browser can.
//
// Never AVIF, which most browsers cannot make: while the AVIF test is on, the
// server makes its own copies (types.ts, pictures).

export const WEBP = 'image/webp';
export const PNG = 'image/png';
export const JPEG = 'image/jpeg';
const AVIF = 'image/avif';

// What a file of each type made here is called.
export const ENDINGS: {[type: string]: string} = {[WEBP]: 'webp', [PNG]: 'png', [JPEG]: 'jpg'};

// The most a WebP is on a side.
export const WEBP_MAX_SIDE = 16383;

// The types this browser was asked for and made something else instead, so it
// is not asked again: Safari answers a request for a WebP with a PNG and no
// error, and would make one for nothing with every still.
const cannot = new Set<string>();

// The types to try for a picture, best first. takes is what the route takes
// on top of what every one of them does (the snapshot's pictures.types), and
// seeThrough whether the picture may be see-through and the route takes a PNG.
export function pictureOrder(takes: readonly string[] | undefined, seeThrough = false): string[] {
    return [
        ...(takes?.includes(WEBP) ? [WEBP] : []),
        ...(seeThrough ? [PNG] : []),
        JPEG,
    ].filter((type) => !cannot.has(type));
}

// What is on a canvas, as the type asked for; null when this browser made
// something else, or nothing.
export function encodeAs(canvas: HTMLCanvasElement, type: string, quality?: number): Promise<Blob | null> {
    if (cannot.has(type)) {
        return Promise.resolve(null);
    }

    return new Promise((resolve) => {
        try {
            canvas.toBlob((blob) => {
                if (blob && blob.type !== type) {
                    cannot.add(type);
                }
                resolve(blob && blob.type === type ? blob : null);
            }, type, quality);
        } catch {
            // A canvas the browser will not read back.
            resolve(null);
        }
    });
}

export type PictureAsk = {
    takes: readonly string[] | undefined;

    // The two qualities, from 0 to 1. Not one number: WebP's scale is not
    // JPEG's.
    webp: number;
    jpeg: number;

    // The picture may be see-through, and the route takes a PNG.
    seeThrough?: boolean;

    // The server's limit. A JPEG is tried after a PNG or a WebP over it.
    maxBytes?: number;

    // The colour under a picture that cannot stay see-through.
    ground?: string;
};

// A picture in the first type that can be had, from draw, which draws it on a
// ground of the colour given, or on none. Where both a WebP and a PNG may be
// sent, the smaller of them: a photo is far smaller as a WebP, and a small
// icon in a few flat colours can be smaller as a PNG, which loses nothing.
// Null when this browser made none; one over maxBytes is given back all the
// same, for the caller to say so.
export async function makePicture(draw: (ground?: string) => HTMLCanvasElement, ask: PictureAsk): Promise<Blob | null> {
    const fits = (blob: Blob | null): boolean => blob !== null && blob.size <= (ask.maxBytes ?? Infinity);

    let best: Blob | null = null;
    for (const type of pictureOrder(ask.takes, ask.seeThrough)) {
        if (type === JPEG && fits(best)) {
            break;
        }

        const canvas = draw(type === JPEG || !ask.seeThrough ? ask.ground : undefined);
        const made = await encodeAs(canvas, type, type === WEBP ? ask.webp : ask.jpeg);
        if (made && (!best || made.size < best.size)) {
            best = made;
        }
    }

    return best;
}

// ---- Files sent as they are picked ----
//
// The artwork and an announcement's pictures are not cut, so the file itself
// goes to the server. A PNG or a JPEG goes as a WebP instead when that is
// clearly smaller, with every pixel it had; an AVIF always does, since the
// server takes none. Anything else, an SVG, a GIF or a WebP, goes as picked.

// How good a JPEG or an AVIF is kept. A PNG is only ever sent as a lossless
// WebP.
const PICKED_QUALITY = 0.9;

// "Clearly smaller": at most seven eighths of the file.
const CLEARLY_SMALLER = 7 / 8;

// The biggest file looked into, and the most pixels drawn: what a canvas
// holds on an iPhone, which has the lowest limit there is.
const PICKED_MAX_BYTES = 32 << 20;
const PICKED_MAX_PIXELS = 4096 * 4096;

export const PICKED_NOT_OPENED = 'That file could not be opened as a picture.';
export const PICKED_TOO_BIG = 'That picture is too big to send. Choose one of at most 16 million pixels.';
export const PICKED_NOT_MADE = 'This browser could not make the picture.';

// What a file's first bytes say it is: its type; its size in pixels, for a
// PNG or a JPEG; and whether drawing it on a canvas keeps all of it. Not for
// more than 8 bits a colour, colours beyond sRGB, an HDR photo's second
// layer, or a PNG that moves.
type Head = {type: string; width: number; height: number; plain: boolean};

const latin = (bytes: Uint8Array, from: number, to: number): string => {
    let text = '';
    for (let at = from; at < Math.min(to, bytes.length); at++) {
        text += String.fromCharCode(bytes[at]);
    }

    return text;
};
const short = (bytes: Uint8Array, at: number): number => (bytes[at] << 8) | bytes[at + 1];
const long = (bytes: Uint8Array, at: number): number => (short(bytes, at) * 65536) + short(bytes, at + 2);

// Whether a colour profile's name is sRGB's. "Display P3 Gamut with sRGB
// Transfer" is not.
const namesSRGB = (name: string): boolean => name.includes('sRGB') && !name.includes('P3');

// A colour profile's own name: its "desc" tag, found by the table after the
// 128-byte header. Newer profiles write two bytes to a letter.
function profileName(profile: Uint8Array): string {
    for (let at = 132, left = long(profile, 128); left > 0 && at + 12 <= profile.length; at += 12, left--) {
        if (latin(profile, at, at + 4) === 'desc') {
            const start = long(profile, at + 4);

            return latin(profile, start, start + long(profile, at + 8)).replace(/\0/g, '');
        }
    }

    return '';
}

function pngHead(bytes: Uint8Array): Head | null {
    if (bytes.length < 33 || latin(bytes, 12, 16) !== 'IHDR') {
        return null;
    }

    const head = {type: PNG, width: long(bytes, 16), height: long(bytes, 20), plain: bytes[24] <= 8};
    for (let at = 8; at + 8 <= bytes.length;) {
        const name = latin(bytes, at + 4, at + 8);
        if (name === 'IDAT') {
            return head;
        }

        const body = at + 8;
        const length = long(bytes, at);
        const sRGBCode = name === 'cICP' && bytes[body] === 1 && bytes[body + 1] === 13;
        if (name === 'acTL' || (name === 'cICP' && !sRGBCode) || (name === 'iCCP' && !namesSRGB(latin(bytes, body, body + 80).split('\0')[0]))) {
            head.plain = false;
        }
        at = body + length + 4;
    }

    return null;
}

function jpegHead(bytes: Uint8Array): Head | null {
    const head = {type: JPEG, width: 0, height: 0, plain: true};
    for (let at = 2; at + 4 <= bytes.length && bytes[at] === 0xff;) {
        const marker = bytes[at + 1];
        if (marker === 0xff) {
            at++;
            continue;
        }
        if (marker === 0xda) {
            return head.width > 0 ? head : null;
        }

        const body = at + 4;
        const end = at + 2 + short(bytes, at + 2);
        if (marker >= 0xc0 && marker <= 0xcf && marker !== 0xc4 && marker !== 0xc8 && marker !== 0xcc) {
            head.height = short(bytes, body + 1);
            head.width = short(bytes, body + 3);
            head.plain = head.plain && bytes[body] === 8 && bytes[body + 5] <= 3;
        } else if (marker === 0xe1 || marker === 0xe2) {
            const words = latin(bytes, body, end);

            // A profile starts in the segment numbered 1, with its name.
            const beyond = words.startsWith('ICC_PROFILE\0\x01') && !namesSRGB(profileName(bytes.subarray(body + 14, end)));
            if (beyond || (/hdrgm|iso:ts:21496/).test(words)) {
                head.plain = false;
            }
        }
        at = end;
    }

    return null;
}

// Null for anything that goes as picked: another type, or a file that is not
// whole.
export function headOf(bytes: Uint8Array): Head | null {
    if (latin(bytes, 0, 8) === '\x89PNG\r\n\x1a\n') {
        return pngHead(bytes);
    }
    if (bytes[0] === 0xff && bytes[1] === 0xd8) {
        return jpegHead(bytes);
    }

    // An AVIF, still or moving, by the names in its first box.
    if (latin(bytes, 4, 8) === 'ftyp' && (/avif|avis/).test(latin(bytes, 8, Math.min(long(bytes, 0), 256)))) {
        return {type: AVIF, width: 0, height: 0, plain: true};
    }

    return null;
}

// Whether a WebP is a lossless one. Asked for at quality 1, a browser may
// make either.
async function lossless(webp: Blob): Promise<boolean> {
    return latin(new Uint8Array(await webp.slice(0, 4096).arrayBuffer()), 0, 4096).includes('VP8L');
}

// Whether a canvas gives back what was drawn on it. A browser set against
// fingerprinting gives back noise, or a blank, with no error, and that must
// not go in place of the picture somebody picked.
function givesBack(): boolean {
    const canvas = document.createElement('canvas');
    canvas.width = 16;
    canvas.height = 1;
    const context = canvas.getContext('2d');
    if (!context) {
        return false;
    }

    for (let x = 0; x < 16; x++) {
        context.fillStyle = `rgb(${x * 16}, ${255 - (x * 16)}, ${(x * 48) % 256})`;
        context.fillRect(x, 0, 1, 1);
    }
    const {data} = context.getImageData(0, 0, 16, 1);
    for (let x = 0; x < 16; x++) {
        const at = x * 4;
        if (data[at] !== x * 16 || data[at + 1] !== 255 - (x * 16) || data[at + 2] !== (x * 48) % 256 || data[at + 3] !== 255) {
            return false;
        }
    }

    return true;
}

// The file as a picture the server takes, or null for a PNG or a JPEG that is
// better sent as it is. Throws a sentence when there is none to be had.
async function redrawn(file: File, head: Head, maxBytes: number): Promise<Blob | null> {
    const address = URL.createObjectURL(file);
    try {
        const image = new Image();
        await new Promise<void>((resolve, reject) => {
            image.onload = () => resolve();
            image.onerror = () => reject(new Error(PICKED_NOT_OPENED));
            image.src = address;
        });

        const width = image.naturalWidth;
        const height = image.naturalHeight;
        if (width * height > PICKED_MAX_PIXELS) {
            throw new Error(PICKED_TOO_BIG);
        }

        // Turned the way its EXIF says, a JPEG's sides may have changed
        // places. Any other size is one the browser took from the file's
        // print resolution, and drawing at that would lose pixels.
        const avif = head.type === AVIF;
        const whole = (width === head.width && height === head.height) || (width === head.height && height === head.width);
        if (!avif && !whole) {
            return null;
        }

        if (!givesBack()) {
            throw new Error(PICKED_NOT_MADE);
        }
        const draw = (ground?: string): HTMLCanvasElement => {
            const canvas = document.createElement('canvas');
            canvas.width = width;
            canvas.height = height;
            const context = canvas.getContext('2d');
            if (!context) {
                throw new Error(PICKED_NOT_MADE);
            }
            if (ground) {
                context.fillStyle = ground;
                context.fillRect(0, 0, width, height);
            }
            context.drawImage(image, 0, 0, width, height);

            return canvas;
        };

        const takes = Math.max(width, height) > WEBP_MAX_SIDE ? [] : [WEBP];
        if (avif) {
            // As the cropper makes a channel's picture: a JPEG on black only
            // for one that is over the limit any other way.
            const made = await makePicture(draw, {takes, seeThrough: true, webp: PICKED_QUALITY, jpeg: PICKED_QUALITY, maxBytes, ground: '#000000'});
            if (!made) {
                throw new Error(PICKED_NOT_MADE);
            }

            return made;
        }

        const webp = takes.length > 0 ? await encodeAs(draw(), WEBP, head.type === PNG ? 1 : PICKED_QUALITY) : null;
        if (!webp || webp.size > file.size * CLEARLY_SMALLER || (head.type === PNG && !(await lossless(webp)))) {
            return null;
        }

        return webp;
    } finally {
        URL.revokeObjectURL(address);
    }
}

// The file to send for one that was picked: a WebP of it, or the file itself.
// maxBytes is the server's limit, which an AVIF is made to fit where it can
// be. Throws a sentence for an AVIF this browser cannot open or turn into
// anything the server takes; whatever goes wrong with any other, it is sent
// as picked.
export async function pickedToSend(file: File, maxBytes: number): Promise<File> {
    const head = file.size > PICKED_MAX_BYTES ? null : headOf(new Uint8Array(await file.arrayBuffer()));
    const avif = head?.type === AVIF;
    if (!head || !head.plain || (!avif && cannot.has(WEBP))) {
        return file;
    }

    let made: Blob | null = null;
    try {
        made = await redrawn(file, head, maxBytes);
    } catch (reason) {
        if (avif) {
            throw reason;
        }
    }
    if (!made) {
        return file;
    }

    const base = file.name.replace(/\.[^.]*$/, '') || 'picture';

    return new File([made], `${base}.${ENDINGS[made.type]}`, {type: made.type});
}
