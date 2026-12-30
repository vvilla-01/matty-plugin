// The small mark on every picture in the chat and the GIF picker that says
// which way it came: a shield for one this server handed out itself, whether it
// is somebody's upload or another site's picture passed on, and a warning
// triangle for one the browser fetched from another site, which saw the
// reader's address. Nothing is changed in the picture: the mark is drawn over it
// by the stylesheet ("Which way a picture came" in styles.ts), and a picture
// that is saved or copied has none.
//
// It goes by what happened, not by what a message says. A picture is marked once
// it has loaded, by the address the browser loaded, and an address here that the
// server answered with a way to another site counts as that site's: the plugin
// does so for the GIF picker's previews once that is switched off, for a page
// that was open before.
//
// Mattermost draws the chat itself, so all that is put on its elements is an
// attribute, which React leaves alone, and a load is heard at the document,
// wherever in the page the picture is.

export type Way = 'server' | 'site';

// Which way a picture at this address came to a page of origin; null for one
// that came with the page itself (data:, blob:) and is nobody's to pass on.
// sentOn says whether the server is known to have answered it with an address
// elsewhere.
export function wayOf(address: string, origin: string, sentOn: (address: string) => boolean): Way | null {
    let url: URL;
    try {
        url = new URL(address);
    } catch {
        return null;
    }
    if (url.protocol !== 'https:' && url.protocol !== 'http:') {
        return null;
    }

    return url.origin === origin && !sentOn(address) ? 'server' : 'site';
}

// What the browser notes of one request, as far as it is read here.
type Timing = {redirectStart: number; responseStatus?: number; encodedBodySize?: number};

// Whether a request to this server ended somewhere else. A browser gives no
// status for a picture that came from another site, and no size either, unless
// that site allows it to; then it also says when the redirect was. A redirect
// alone says nothing: Mattermost's image proxy answers so for a picture that is
// on this server. A browser that doesn't know the status (it is undefined) goes
// by the address.
export const wasSentOn = (timing: Timing): boolean =>
    timing.responseStatus === 0 && (timing.redirectStart > 0 || timing.encodedBodySize === 0);

// What a danger mark says when the pointer rests on the picture.
export function siteWords(address: string, origin: string): string {
    let host = '';
    try {
        const url = new URL(address);
        host = url.origin === origin ? '' : url.hostname;
    } catch {
        // Its site goes unnamed.
    }

    return `This came straight from ${host || 'another site'}, not through this server.`;
}

// A picture, or a video that plays in the message, which is a page of its site's.
type Picture = HTMLImageElement | HTMLIFrameElement;

const isPicture = (target: EventTarget | null): target is Picture =>
    target instanceof HTMLImageElement || target instanceof HTMLIFrameElement;

const ATTRIBUTE = 'data-vntv-way';

// Where pictures are marked: messages, wherever Mattermost shows them, and its
// GIF picker. Not in the channel's header or the full-screen view, nor in what
// is still being written: a message under edit and the list of drafts, which
// Mattermost draws like messages.
const PLACES = '.post, .giphy-grid';
const WRITING = '.AdvancedTextEditor, .DraftPanelBody';

// What Mattermost 12.2, GIPHY's library in it and the plugin's own cards draw
// around one picture and as large as it is. The mark is drawn in its corner.
const FRAMES = '.image-loaded-container, .small-image__container, .MediaGallery__tile, .video-thumbnail__container, ' +
    '.video-playing, .giphy-gif, .vntv-postclip-pic, .vntv-plancard-art';

// A picture with a side shorter than this has no room for a mark: an icon in a
// line, the face beside a card's author.
const SMALLEST = 36;

// The most addresses remembered as sent on, the latest of them.
const MOST = 500;

export function installPictureWays(): () => void {
    const origin = window.location.origin;
    const sentOn = new Set<string>();
    const titled = new WeakSet<Element>();
    const framed = new WeakMap<Picture, HTMLElement>();

    const frameOf = (picture: Element): HTMLElement | null => {
        const found = picture.closest<HTMLElement>(FRAMES);

        return found?.closest(PLACES) && !found.closest(WRITING) ? found : null;
    };

    const unmark = (at: Element) => {
        at.removeAttribute(ATTRIBUTE);
        if (titled.delete(at)) {
            at.removeAttribute('title');
        }
    };

    const mark = (picture: Picture, at: HTMLElement) => {
        const address = picture instanceof HTMLImageElement ? picture.currentSrc : picture.src;

        // A video's still is taken by the page from the file, which is this
        // server's like every other file in a gallery.
        const way = address.startsWith('data:') && at.matches('.MediaGallery__tile') ?
            'server' : wayOf(address, origin, (asked) => sentOn.has(asked));
        if (way === at.getAttribute(ATTRIBUTE) && way !== 'site') {
            return;
        }

        unmark(at);
        if (way !== null) {
            at.setAttribute(ATTRIBUTE, way);
        }
        if (way === 'site' && !at.title) {
            at.title = siteWords(address, origin);
            titled.add(at);
        }
    };

    // Tells how large a picture is once it is shown, and again when that
    // changes: Mattermost keeps one hidden until it hears that it has loaded.
    // The browser has the page laid out when it says so, so a channel full of
    // pictures is not laid out again for each.
    const sizes = new ResizeObserver((changed) => {
        for (const {target} of changed) {
            const picture = target as Picture;
            const at = frameOf(picture);
            if (!at) {
                // Taken out of the page: a shared clip that is gone by now shows
                // its placeholder in the same frame.
                const last = framed.get(picture);
                sizes.unobserve(picture);
                if (last && !last.querySelector('img, iframe')) {
                    unmark(last);
                }
                continue;
            }
            const {width, height} = picture.getBoundingClientRect();
            if (width >= SMALLEST && height >= SMALLEST) {
                mark(picture, at);
            } else {
                unmark(at);
            }
        }
    });

    // Let go of first, or Chromium says nothing of one it observes already: the
    // picker shows an empty picture until it has the GIF, in the same element.
    const follow = (picture: Picture, at: HTMLElement) => {
        framed.set(picture, at);
        sizes.unobserve(picture);
        sizes.observe(picture);
    };
    const loaded = ({target}: Event) => {
        const at = isPicture(target) ? frameOf(target) : null;
        if (at) {
            follow(target as Picture, at);
        }
    };
    const failed = ({target}: Event) => {
        const at = isPicture(target) ? frameOf(target) : null;
        if (at) {
            sizes.unobserve(target as Picture);
            unmark(at);
        }
    };

    // The browser's note on a request can come after the picture itself, so what
    // was marked by then is looked at again.
    const hear = (entries: PerformanceEntry[]) => {
        let news = false;
        for (const entry of entries as PerformanceResourceTiming[]) {
            if (entry.initiatorType !== 'img' || !entry.name.startsWith(`${origin}/`)) {
                continue;
            }
            const was = sentOn.delete(entry.name);
            const now = wasSentOn(entry);
            if (now) {
                sentOn.add(entry.name);
            }
            news = news || was !== now;
        }
        for (const oldest of sentOn) {
            if (sentOn.size <= MOST) {
                break;
            }
            sentOn.delete(oldest);
        }
        if (news) {
            document.querySelectorAll<HTMLElement>(`[${ATTRIBUTE}]`).forEach((at) => {
                const picture = at.querySelector('img, iframe');
                if (isPicture(picture)) {
                    mark(picture, at);
                }
            });
        }
    };

    let requests: PerformanceObserver | null = null;
    try {
        requests = new PerformanceObserver((list) => hear(list.getEntries()));

        // With what was loaded before the plugin was.
        requests.observe({type: 'resource', buffered: true});
    } catch {
        // Then a picture is taken at its address.
    }

    document.addEventListener('load', loaded, true);
    document.addEventListener('error', failed, true);
    for (const picture of document.images) {
        const at = picture.complete && picture.naturalWidth > 0 ? frameOf(picture) : null;
        if (at) {
            follow(picture, at);
        }
    }

    return () => {
        document.removeEventListener('load', loaded, true);
        document.removeEventListener('error', failed, true);
        requests?.disconnect();
        sizes.disconnect();
        document.querySelectorAll(`[${ATTRIBUTE}]`).forEach(unmark);
    };
}
