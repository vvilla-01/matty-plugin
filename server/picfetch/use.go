package picfetch

import (
	"crypto/sha256"
	"encoding/hex"
	"hash"
	"regexp"
	"strings"

	"github.com/vvilla-01/matty-plugin/server/pushsend"
)

// A picture that is kept has to be found again in the messages that show it, to
// know when none does any more. An address is not written in a message as it is
// asked for: it stands in Markdown or in JSON, is escaped, encoded once or
// twice, inside another address, or followed by a full stop, and every app has
// its own idea of where it ends. So the two are compared by what the spellings
// have in common: the letters and digits after the scheme, in lower case.
//
// This errs to one side. A text can be taken to name a picture that it doesn't,
// and the copy stays a while longer.

// Use is one way in which a text names a picture. It is a hash, as Address.Key
// is, so that it can be kept without saying the address.
type Use [16]byte

func (u Use) String() string { return hex.EncodeToString(u[:]) }

// ParseUse reads what String wrote.
func ParseUse(text string) (use Use, ok bool) {
	raw, err := hex.DecodeString(text)
	if err != nil || len(raw) != len(use) {
		return Use{}, false
	}

	return Use(raw), true
}

// What a use is of: an address, or the name that a site gives one of its videos
// or GIFs.
const (
	useOfAddress = "matty-picture-use\x00address\x00"
	useOfYouTube = "matty-picture-use\x00youtube\x00"
	useOfGiphy   = "matty-picture-use\x00giphy\x00"
)

const (
	// useNested is how many addresses are read at one time, each begun inside
	// the one before.
	useNested = 4

	// useHost and useLink are how far into a text a host is looked for, and
	// the name of a video or a GIF behind it.
	useHost = 300
	useLink = 512

	// useEncoded is how many times over a character may be encoded.
	useEncoded = 8
)

// Pictures that an app shows for a link to something else, at an address that is
// in no text: the still of a video, which has a dozen of them, and the GIF of a
// page about it.
var (
	youTubePicture = regexp.MustCompile(`^https://(?:i[0-9]*\.ytimg|img\.youtube)\.com/[a-z_]+/([A-Za-z0-9_-]{11})/`)
	giphyPicture   = regexp.MustCompile(`^https://(?:[a-z0-9-]+\.)*giphy\.com/(?:media/)?(?:v1\.[^/]+/)?([A-Za-z0-9]{5,64})[/.]`)
	giphyPage      = regexp.MustCompile(`^/[a-z]+/(?:[A-Za-z0-9_-]*-)?([A-Za-z0-9]{5,64})`)
)

func useOf(kind, name string) Use {
	sum := sha256.Sum256([]byte(kind + name))

	return Use(sum[:len(Use{})])
}

// Uses are the ways in which a text may name the picture at a.
func (a Address) Uses() []Use {
	uses := []Use{UseOf(a.text)}
	if found := youTubePicture.FindStringSubmatch(a.text); found != nil {
		uses = append(uses, useOf(useOfYouTube, found[1]))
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
	one, _ := begin(address, 0)
	for at := one.from; at < len(address); {
		char, width := charAt(address, at)
		one.take(char)
		at += width
	}

	return one.use()
}

// UsesIn calls found for everything in text that may be the address of a picture
// or of a page, or a video or a GIF that a picture is shown for. The time it
// takes is in proportion to the length of the text, whatever is in it.
func UsesIn(text string, found func(Use)) {
	open := make([]*reading, 0, useNested)
	end := func() {
		for _, one := range open {
			if one.more {
				one.more = false
				found(one.use())
			}
		}
	}

	for at := 0; at < len(text); {
		if from, begins := beginsAt(text, at); begins {
			one, host := begin(text, from)
			if len(open) == useNested {
				open = append(open[:0], open[1:]...)
			}
			open = append(open, one)
			shownFor(host, text[one.from:min(len(text), one.from+useLink)], found)
		}

		char, width := charAt(text, at)
		if width == 1 && parts(char) {
			end()
			// A space can be part of an address in brackets.
			stay := open[:0]
			for _, one := range open {
				if char == ' ' && one.brackets {
					stay = append(stay, one)
				}
			}
			open = stay
		} else {
			if mayEnd(char) {
				end()
			}
			stay := open[:0]
			for _, one := range open {
				if at < one.from || one.take(char) {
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
	hash     hash.Hash
	from     int // where what follows its host is in the text
	length   int
	more     bool // since it was last looked at
	brackets bool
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
	_, _ = r.hash.Write([]byte{char})
	r.length++
	r.more = true

	return true
}

func (r *reading) use() Use {
	var sum [sha256.Size]byte

	return Use(r.hash.Sum(sum[:0])[:len(Use{})])
}

// beginsAt is whether the "//" or the "www." that an address begins with is at
// at, and where its host is.
func beginsAt(text string, at int) (host int, begins bool) {
	switch text[at] {
	case '/', '%', '\\':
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
		return at, len(text)-at >= len("www.") && strings.EqualFold(text[at:at+len("www.")], "www.") &&
			(at == 0 || !counts(text[at-1]) && !strings.ContainsRune("/.-_", rune(text[at-1])))
	}

	return 0, false
}

// begin reads the host that is at at.
func begin(text string, at int) (one *reading, host string) {
	name := []byte{}
	next, foreign := at, false
	for next < min(len(text), at+useHost) {
		char, width := charAt(text, next)
		if !counts(char) && !strings.ContainsRune(".-_:", rune(char)) {
			break
		}
		foreign = foreign || char >= 0x80
		name = append(name, char)
		next += width
	}

	host = strings.TrimSuffix(strings.TrimSuffix(string(name), ":443"), ":80")
	if foreign {
		if canonical, err := pushsend.CanonicalHost(host); err == nil {
			host = canonical
		}
	}
	one = &reading{hash: sha256.New(), from: next, brackets: inBrackets(text, at)}
	_, _ = one.hash.Write([]byte(useOfAddress))
	for i := range len(host) {
		one.take(host[i])
	}

	return one, strings.ToLower(host)
}

// inBrackets is whether a bracket stands before the address whose host is at at.
func inBrackets(text string, at int) bool {
	before := strings.ToLower(text[max(0, at-len("<https://")):at])
	for _, scheme := range []string{"https://", "http://", "//"} {
		if bracket, found := strings.CutSuffix(before, scheme); found {
			before = bracket
			break
		}
	}

	return strings.HasSuffix(before, "(") || strings.HasSuffix(before, "<")
}

// shownFor finds the video or the GIF that an app shows a picture for in place
// of a link: host is the link's, and behind what follows it.
func shownFor(host, behind string, found func(Use)) {
	if end := strings.IndexFunc(behind, func(char rune) bool { return char < 0x80 && parts(byte(char)) }); end >= 0 {
		behind = behind[:end]
	}

	switch {
	case under(host, "youtu.be"):
		if name := videoAt(behind, 1); name != "" {
			found(useOf(useOfYouTube, name))
		}
	case under(host, "youtube.com"), under(host, "youtube-nocookie.com"), under(host, "ytimg.com"):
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

func under(host, site string) bool {
	return host == site || strings.HasSuffix(host, "."+site)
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

// charAt is the character at at and how wide it is written there. An "&amp;" is
// an "&", however the two of its ends are written.
func charAt(text string, at int) (char byte, width int) {
	char, width = encodedAt(text, at)
	if amp := at + width; char == '&' && len(text)-amp > len("amp") && strings.EqualFold(text[amp:amp+len("amp")], "amp") {
		if end, one := encodedAt(text, amp+len("amp")); end == ';' {
			width += len("amp") + one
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
