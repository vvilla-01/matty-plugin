import {getIdentity, onIdentityChange} from './identity';
import {PLUGIN_BASE} from './manifest';

// Mattermost's GIF picker, asking this server and not GIPHY, while an admin has
// that on (server/gif_picker.go).
//
// The picker is GIPHY's own library (@giphy/js-fetch-api), which Mattermost
// loads when somebody first opens it. As it loads, and only then, it reads from
// window.GIPHY_API_URL where GIPHY's API is, and is at api.giphy.com without
// one. So what is set here decides for the picker of the whole page; a page
// whose picker was open before stays with what it had until it is loaded again,
// and the server sends it on to GIPHY once this is switched off.
//
// The addresses of the previews are the server's, which writes them into its
// answer. It leaves out what the library would report to GIPHY with, so nothing
// is reported either.

type Giphy = {GIPHY_API_URL?: string};

// Where the library is to look: it puts "gifs/search?..." behind it.
export const gifServer = (origin: string, base: string): string => `${origin}${base}/api/v1/`;

// Sets it or takes it away; one that somebody else has set is left alone.
export function pointGifPicker(page: Giphy, server: string, on: boolean): void {
    if (on && page.GIPHY_API_URL === undefined) {
        page.GIPHY_API_URL = server;
    } else if (!on && page.GIPHY_API_URL === server) {
        delete page.GIPHY_API_URL;
    }
}

// Follows "me", which says whether it is on. Returns what stops that, and has
// the picker, where it was never opened, ask GIPHY again.
export function installGifPicker(): () => void {
    const page = window as unknown as Giphy;
    const server = gifServer(window.location.origin, PLUGIN_BASE);
    const follow = () => pointGifPicker(page, server, getIdentity()?.gifSearch === true);
    const unfollow = onIdentityChange(follow);
    follow();

    return () => {
        unfollow();
        pointGifPicker(page, server, false);
    };
}
