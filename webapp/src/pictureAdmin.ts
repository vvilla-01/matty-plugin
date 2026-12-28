import type {AdminPictures} from './client';

// The words of the System Console's card on how the AVIF test goes
// (components/AdminPictureFormats.tsx), worked out from what the server sends
// (GET /api/v1/admin/pictures). It imports nothing but types, so
// build/check-pictures.mjs runs it as it is written.

// A line of the card, and how it is worn: the page's own colour, quieter, or
// the danger red.
export type PictureLine = {text: string; tone: 'plain' | 'quiet' | 'error'};

const plural = (n: number, one: string, many: string): string => `${n} ${n === 1 ? one : many}`;

// "412 KB", "3.1 MB", in thousands of bytes.
export function pictureSize(bytes: number): string {
    if (bytes < 999500) {
        return `${Math.max(1, Math.round(bytes / 1000))} KB`;
    }

    return `${Math.round(bytes / 100000) / 10} MB`;
}

// How much smaller the second is than the first: "19% smaller".
function smaller(before: number, after: number): string {
    const percent = Math.round((1 - (after / before)) * 100);

    return percent < 1 ? 'about the same size' : `${percent}% smaller`;
}

// "1.7 seconds", "0.3 seconds", "12 seconds".
function seconds(millis: number): string {
    const value = millis < 9950 ? Math.max(0.1, Math.round(millis / 100) / 10) : Math.round(millis / 1000);

    return `${value} ${value === 1 ? 'second' : 'seconds'}`;
}

// The card's head: whether the test is on, and since when this server has
// counted. when is how the card says a time (time.ts shortStamp), passed in
// so this file needs nothing of the page.
export function pictureHead(view: AdminPictures, when: (at: number) => string): string {
    if (!view.on) {
        return 'The AVIF test is off.';
    }

    const since = Date.parse(view.since || '');

    return Number.isFinite(since) ? `The AVIF test is on, counted since ${when(since)}.` : 'The AVIF test is on.';
}

// The card's lines: with the test off, what the switch above does; with it
// on, how the copies compare with the pictures they are of and how long
// making one takes, the ones not worth keeping, failed or waiting, how often
// one was sent, and what the test covers.
export function pictureLines(view: AdminPictures): PictureLine[] {
    if (!view.on) {
        return [{
            text: 'The switch above has the server keep an AVIF copy of each live still and clip picture beside the WebP or JPEG one, and send it to whatever can show it. Nothing is measured while it is off.',
            tone: 'plain',
        }];
    }

    const {made = 0, kept = 0, failed = 0, waiting = 0, beforeBytes = 0, avifBytes = 0, millis = 0, served = 0} = view;
    const lines: PictureLine[] = [];
    if (made <= 0) {
        lines.push({
            text: failed > 0 ?
                'No copy could be made so far. If this server cannot make AVIF at all, its log says so.' :
                'No copy made yet: the next live still or clip picture shown gets the first.',
            tone: 'plain',
        });
    } else {
        const compared = kept > 0 && beforeBytes > 0 ?
            `${plural(kept, 'picture', 'pictures')}: ${pictureSize(beforeBytes)} as WebP or JPEG, ${pictureSize(avifBytes)} as AVIF, ${smaller(beforeBytes, avifBytes)}.` :
            'No picture came out smaller as AVIF.';
        lines.push({text: `${compared} Making one took the server ${seconds(millis / made)} on average.`, tone: 'plain'});
        if (kept > 0) {
            const not = made - kept;
            const left = not > 0 ? `${not} more came out no smaller, so ${not === 1 ? 'it was' : 'they were'} not kept. ` : '';
            lines.push({text: `${left}${served > 0 ? `An AVIF copy was sent ${plural(served, 'time', 'times')}.` : 'No AVIF copy has been sent yet.'}`, tone: 'quiet'});
        }
    }
    if (waiting > 0) {
        lines.push({text: `${plural(waiting, 'picture is', 'pictures are')} waiting for a copy.`, tone: 'quiet'});
    }
    if (failed > 0) {
        lines.push({text: `${plural(failed, 'picture', 'pictures')} could not be made into AVIF, and ${failed === 1 ? 'is' : 'are'} sent as before.`, tone: 'error'});
    }
    lines.push({
        text: 'Only live stills and clip pictures are covered. While the test is on, Matty’s apps also show a switch for sending photos as AVIF.',
        tone: 'quiet',
    });

    return lines;
}
