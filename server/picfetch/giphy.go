package picfetch

import "regexp"

// giphyGIF is a GIF of GIPHY's in one of the sizes it has as a WebP too, as its
// API lists them (https://developers.giphy.com/docs/api/schema/, "webp"), and
// what may stand behind it. The other sizes, "downsized" ones and stills, it
// has as a GIF alone.
var giphyGIF = regexp.MustCompile(`^(https://(?:media[0-9]?|i)\.giphy\.com/media/(?:[^?]*/)?(?:giphy|200w?(?:_d)?|100w?))\.gif(\?.*)?$`)

// WebP is where the site at a has the same moving picture as a WebP, a fraction
// as large, and whether it is known to. That is GIPHY alone, which gives a GIF
// at the address of the GIF whatever a request says it takes. It is another
// address at the same host, and is asked under the same rules.
func (a Address) WebP() (Address, bool) {
	parts := giphyGIF.FindStringSubmatch(a.text)
	if parts == nil {
		return Address{}, false
	}
	webp, err := ParseAddress(parts[1] + ".webp" + parts[2])

	return webp, err == nil && webp.host == a.host
}
