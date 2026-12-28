package picfetch

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"hash"
	"html"
	"regexp"
	"slices"
	"strings"

	"github.com/vvilla-01/matty-plugin/server/pushsend"
)

// A picture that is kept has to be found again in the messages that show it, to
// know when none does any more. An address is not written in a message as it is
// asked for: it stands in Markdown or in JSON, is escaped, encoded once or
// twice, inside another address, or followed by a full stop, and every app has
// its own idea of where it ends. So the two are compared by what the spellings
// have in common: the host, and the letters and digits of what follows it, in
// lower case.
//
// This errs to one side. A text can be taken to name a picture that it doesn't,
// and the copy stays a while longer. But never one of another host: whoever has a
// site could otherwise put a picture there that has the name of any address
// anywhere, and ask by it whether a message has that address.

// Use is one way in which a text names a picture. It is a hash, as Address.Key
// is, so that it can be kept without saying the address: the first eight bytes a
// quick one, by which a text is gone through, and the others one that nobody can
// find a second name for.
type Use [24]byte

func (u Use) String() string { return hex.EncodeToString(u[:]) }

// Quick is the quick one.
func (u Use) Quick() uint64 { return binary.BigEndian.Uint64(u[:]) }

// ParseUse reads what String wrote.
func ParseUse(text string) (use Use, ok bool) {
	raw, err := hex.DecodeString(text)
	if err != nil || len(raw) != len(use) {
		return Use{}, false
	}

	return Use(raw), true
}

// What a use is of: an address, the name that a site gives one of its videos or
// GIFs, or any picture of a site's at all.
const (
	useOfAddress = "matty-picture-use\x00address\x00"
	useOfYouTube = "matty-picture-use\x00youtube\x00"
	useOfGiphy   = "matty-picture-use\x00giphy\x00"
	useOfAny     = "matty-picture-use\x00any\x00"
)

const (
	// useNested is how many addresses are read at one time, each begun inside
	// the one before.
	useNested = 8

	// useHost and useLink are how far into a text a host is looked for, and
	// the name of a video or a GIF behind it.
	useHost = 300
	useLink = 512

	// useEncoded is how many times over a character may be encoded, and
	// useReference how long an HTML character reference may be.
	useEncoded   = 8
	useReference = 10
)

// Pictures that an app shows for a link to something else, at an address that is
// in no text: the still of a video, which has a dozen of them, and the GIF of a
// page about it.
var (
	youTubePicture = regexp.MustCompile(`^https://(?:i[0-9]*\.ytimg|img\.youtube)\.com/[a-z_]+/([A-Za-z0-9_-]{11})/`)
	giphyPicture   = regexp.MustCompile(`^https://(?:[a-z0-9-]+\.)*giphy\.com/(?:media/)?(?:v1\.[^/]+/)?([A-Za-z0-9]{5,64})[/.]`)
	giphyPage      = regexp.MustCompile(`^/[a-z]+/(?:[A-Za-z0-9_-]*-)?([A-Za-z0-9]{5,64})`)

	youTubeSite = regexp.MustCompile(`^https://(?:i[0-9]*\.ytimg|img\.youtube)\.com/`)
	spotifySite = regexp.MustCompile(`^https://[a-z0-9.-]+\.(?:scdn\.co|spotifycdn\.com)/`)
)

// Links whose picture nothing says: Mattermost keeps no record of the preview of
// a list of videos, nor of what Matty asks for the page of a player. While there
// is such a link, it may be any of the site's.
var (
	anyYouTube = useOf(useOfAny, "youtube")
	anySpotify = useOf(useOfAny, "spotify")
)

func useOf(kind, name string) Use {
	one := reading{}
	one.start(kind + name)

	return one.use()
}

// The quick hash is FNV-1a, which grows by one character at a time.
const quickStart uint64 = 14695981039346656037

func quicker(quick uint64, char byte) uint64 { return (quick ^ uint64(char)) * 1099511628211 }

// Uses are the ways in which a text may name the picture at a.
func (a Address) Uses() []Use {
	uses := []Use{UseOf(a.text)}
	if found := youTubePicture.FindStringSubmatch(a.text); found != nil {
		uses = append(uses, useOf(useOfYouTube, found[1]))
	}
	if youTubeSite.MatchString(a.text) {
		uses = append(uses, anyYouTube)
	}
	if spotifySite.MatchString(a.text) {
		uses = append(uses, anySpotify)
	}
	if found := giphyPicture.FindStringSubmatch(a.text); found != nil {
		uses = append(uses, useOf(useOfGiphy, found[1]))
	}

	return uses
}

// UseOf is how a text names one whole address, whatever that is of.
func UseOf(address string) Use {
	if _, behind, found := strings.Cut(address, "//"); found {
		address = behind
	}
	one := &reading{}
	one.begin(address, 0)
	for at := one.from; at < len(address); {
		char, width := charAt(address, at)
		one.take(char)
		at += width
	}

	return one.use()
}

// UsesIn calls found for what in text may be the address of a picture or of a
// page, or a video or a GIF that a picture is shown for, where wanted says that
// one with that quick hash is looked for. The time it takes is in proportion to
// the length of the text, whatever is in it.
func UsesIn(text string, wanted func(quick uint64) bool, found func(Use)) {
	var all [useNested]reading
	open := make([]*reading, 0, useNested)
	host := 0 // where the last one that was read ends
	end := func() {
		for _, one := range open {
			if one.more {
				one.more = false
				if wanted(one.quick) {
					found(one.use())
				}
			}
		}
	}
	say := func(use Use) {
		if wanted(use.Quick()) {
			found(use)
		}
	}

	for at := 0; at < len(text); {
		if from, begins := beginsAt(text, at); begins && from >= host {
			if len(open) == useNested {
				open = append(open[:0], open[1:]...)
			}
			for i := range all {
				if one := &all[i]; !slices.Contains(open, one) {
					name := one.begin(text, from)
					open, host = append(open, one), one.from
					shownFor(name, text[host:min(len(text), host+useLink)], say)
					break
				}
			}
		}

		char, width := charAt(text, at)
		if width == 1 && parts(char) {
			end()
			// A space can be part of an address in brackets or quotes.
			stay := open[:0]
			for _, one := range open {
				if char == ' ' && one.within != 0 {
					stay = append(stay, one)
				}
			}
			open = stay
		} else {
			if mayEnd(char) {
				end()
			}
			quote := char == '"' && width == 1 && text[at-min(at, 1)] != '\\'
			stay := open[:0]
			for _, one := range open {
				if at < one.from || one.take(char) && !(quote && one.within == '"') {
					stay = append(stay, one)
				}
			}
			open = stay
		}
		at += width
	}
	end()
}

// parts is whether an address never goes on after a character that is written
// as itself.
func parts(char byte) bool {
	return char <= ' ' || char == 0x7f || char == '<' || char == '>'
}

// mayEnd is whether an address may end before a character, in one app's opinion
// or another's. Not before one that only joins two parts of an address: a page
// is not the site it is on.
func mayEnd(char byte) bool {
	return !counts(char) && !strings.ContainsRune("/?=%-+.:@$~_", rune(char)) || char >= 0xc0
}

// counts is whether a character is one that an address is compared by.
func counts(char byte) bool {
	return char >= '0' && char <= '9' || char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= 0x80
}

// reading is an address that is being read.
type reading struct {
	name   []byte    // what was read of it and sum has not had yet
	sum    hash.Hash // of what it had
	quick  uint64
	from   int // where what follows its host is in the text
	length int
	more   bool // since it was last looked at
	within byte // the bracket or the quote that stands before it, or 0
}

// start makes the first part of a name what was read.
func (r *reading) start(name string) {
	*r = reading{name: append(r.name[:0], name...), sum: r.sum, quick: quickStart}
	if r.sum == nil {
		r.sum = sha256.New()
	}
	r.sum.Reset()
	for _, char := range r.name {
		r.quick = quicker(r.quick, char)
	}
}

// use is what was read so far, hashed. An address can be asked for its use at
// every character, so what was hashed once is not hashed again.
func (r *reading) use() (use Use) {
	r.sum.Write(r.name)
	r.name = r.name[:0]
	binary.BigEndian.PutUint64(use[:], r.quick)
	copy(use[8:], r.sum.Sum(nil))

	return use
}

// take reads one more character, and is false once this is longer than an
// address may be.
func (r *reading) take(char byte) bool {
	if !counts(char) {
		return true
	}
	if r.length == maxAddress {
		return false
	}
	if 'A' <= char && char <= 'Z' {
		char += 'a' - 'A'
	}
	r.name, r.quick = append(r.name, char), quicker(r.quick, char)
	r.length++
	r.more = true

	return true
}

// beginsAt is whether the "//" or the "www." that an address begins with is at
// at, and where its host is.
func beginsAt(text string, at int) (host int, begins bool) {
	switch text[at] {
	case '/', '%', '\\', '&':
		first, one := charAt(text, at)
		if first != '/' || at+one >= len(text) {
			return 0, false
		}
		second, two := charAt(text, at+one)
		host = at + one + two
		if second != '/' || host >= len(text) {
			return 0, false
		}
		next, _ := charAt(text, host)

		return host, counts(next)

	case 'w', 'W':
		if at > 0 && (counts(text[at-1]) || strings.IndexByte("/.-:@", text[at-1]) >= 0) {
			return 0, false
		}

		return at, webHost.MatchString(text[at:min(len(text), at+len("www123."))])
	}

	return 0, false
}

// webHost is what Mattermost makes a link of without a scheme.
var webHost = regexp.MustCompile(`^(?i:www)[0-9]{0,3}\.`)

// begin reads the host that is at at. That is compared as it is, but for its case
// and the default port.
func (r *reading) begin(text string, at int) (host string) {
	name := make([]byte, 0, 64)
	next, foreign := at, false
	for next < min(len(text), at+useHost) {
		char, width := charAt(text, next)
		if !counts(char) && strings.IndexByte(".-_:", char) < 0 {
			break
		}
		foreign = foreign || char >= 0x80
		name = append(name, char)
		next += width
	}

	host = strings.TrimRight(strings.TrimSuffix(strings.TrimSuffix(string(name), ":443"), ":80"), ".-_:")
	if foreign {
		if canonical, err := pushsend.CanonicalHost(host); err == nil {
			host = canonical
		}
	}
	host = strings.ToLower(host)

	r.start(useOfAddress + host + "\x00")
	r.from, r.more, r.within = next, true, bracketAt(text, at)

	return host
}

// bracketAt is the bracket or the quote that stands before the address whose host
// is at at, or 0.
func bracketAt(text string, at int) byte {
	before := strings.ToLower(text[max(0, at-len("<https://")):at])
	for _, scheme := range []string{"https://", "http://", "//"} {
		if bracket, found := strings.CutSuffix(before, scheme); found {
			before = bracket
			break
		}
	}
	if before == "" || strings.IndexByte(`(<"`, before[len(before)-1]) < 0 {
		return 0
	}

	return before[len(before)-1]
}

// shownFor finds the video or the GIF that an app shows a picture for in place
// of a link: host is the link's, and behind what follows it.
func shownFor(host, behind string, found func(Use)) {
	if !slices.ContainsFunc(shownHosts, func(site string) bool { return under(host, site) }) {
		return
	}
	if end := strings.IndexFunc(behind, func(char rune) bool { return char < 0x80 && parts(byte(char)) }); end >= 0 {
		behind = behind[:end]
	}

	switch {
	case host == "open.spotify.com":
		if strings.HasPrefix(behind, "/embed/") {
			found(anySpotify)
		}
	case under(host, "youtu.be"):
		if name := videoAt(behind, 1); name != "" {
			found(useOf(useOfYouTube, name))
		}
	case under(host, "youtube.com"), under(host, "youtube-nocookie.com"), under(host, "ytimg.com"):
		if strings.HasPrefix(behind, "/playlist") || strings.HasPrefix(behind, "/embed/videoseries") {
			found(anyYouTube)
		}
		// /shorts/ID, /embed/ID, /vi/ID/0.jpg and the like, and /watch?v=ID.
		if len(behind) > 1 {
			if slash := strings.IndexByte(behind[1:], '/'); slash >= 0 {
				if name := videoAt(behind, slash+2); name != "" {
					found(useOf(useOfYouTube, name))
				}
			}
		}
		for at := range len(behind) {
			if strings.HasPrefix(behind[at:], "v=") && at > 0 && strings.IndexByte("?&;", behind[at-1]) >= 0 {
				if name := videoAt(behind, at+len("v=")); name != "" {
					found(useOf(useOfYouTube, name))
				}
			}
		}
	case under(host, "giphy.com"):
		if page := giphyPage.FindStringSubmatch(behind); page != nil {
			found(useOf(useOfGiphy, page[1]))
		}
	}
}

// shownHosts are the sites whose links shownFor knows.
var shownHosts = []string{"youtu.be", "youtube.com", "youtube-nocookie.com", "ytimg.com", "giphy.com", "open.spotify.com"}

func under(host, site string) bool {
	return strings.HasSuffix(host, site) && (len(host) == len(site) || host[len(host)-len(site)-1] == '.')
}

// videoAt is the name of the YouTube video at at, or "".
func videoAt(text string, at int) string {
	const length = 11
	if len(text) < at+length {
		return ""
	}
	name := text[at : at+length]
	for i := range len(name) {
		if char := name[i]; char >= 0x80 || !counts(char) && char != '-' && char != '_' {
			return ""
		}
	}

	return name
}

// charAt is the character at at and how wide it is written there. An HTML
// character reference is what it stands for: "&amp;" and "&#038;" are an "&",
// however their own characters are written.
func charAt(text string, at int) (char byte, width int) {
	char, width = encodedAt(text, at)
	if char != '&' {
		return char, width
	}
	reference := make([]byte, 1, useReference)
	reference[0] = '&'
	for next := at + width; next < len(text) && len(reference) < useReference; {
		one, wide := encodedAt(text, next)
		if one != '#' && one != ';' && !counts(one) || one >= 0x80 {
			break
		}
		reference = append(reference, one)
		next += wide
		if one == ';' {
			if stands := html.UnescapeString(string(reference)); len(stands) == 1 {
				return stands[0], next - at
			}
			break
		}
	}

	return char, width
}

// encodedAt is a character as an address or JSON writes it: "A", "%41", "%2541"
// as in an address inside another, or "\u0041".
func encodedAt(text string, at int) (char byte, width int) {
	rest := text[at:]
	switch rest[0] {
	case '\\':
		if low := `\u00`; strings.HasPrefix(rest, low) && len(rest) >= len(low)+2 {
			if raw, err := hex.DecodeString(rest[len(low) : len(low)+2]); err == nil && raw[0] < 0x80 {
				return raw[0], len(low) + 2
			}
		}
	case '%':
		end := 1
		for range useEncoded {
			if strings.HasPrefix(rest[end:], "25") {
				end += len("25")
			}
		}
		if len(rest) >= end+2 {
			if raw, err := hex.DecodeString(rest[end : end+2]); err == nil {
				return raw[0], end + 2
			}
		}

		return '%', end
	}

	return rest[0], 1
}
