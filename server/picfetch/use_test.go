package picfetch

import (
	"encoding/json"
	"math/rand"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func everything(uint64) bool { return true }

// namesIn is whether text names the picture at address.
func namesIn(t *testing.T, text, address string) bool {
	t.Helper()

	parsed, err := ParseAddress(address)
	require.NoError(t, err, address)
	found := false
	UsesIn(text, everything, func(use Use) {
		for _, own := range parsed.Uses() {
			found = found || own == use
		}
	})

	return found
}

func TestATextNamesItsPictures(t *testing.T) {
	const picture = "https://media.example.com/a/Cat_1.gif"

	for _, text := range []string{
		picture,
		"http://media.example.com/a/Cat_1.gif",
		"HTTPS://MEDIA.example.com/a/Cat_1.gif",
		"look: " + picture,
		"look: " + picture + ".",
		"look (" + picture + "), nice",
		"![cat](" + picture + ")",
		"![cat](" + picture + " =100x50)",
		"![cat](" + picture + ` "A cat")`,
		"[![cat](" + picture + ")](https://example.org/)",
		"<" + picture + ">",
		"**" + picture + "**",
		"_" + picture + "_",
		"~~" + picture + "~~",
		"| a | " + picture + "|b|",
		"`" + picture + "`",
		"x\n" + picture + "\ny",
		"見て" + picture + "見て",
		picture + "#part",
		"https://media.example.com:443/a/Cat_1.gif",
		"http://media.example.com:80/a/Cat_1.gif",
		"https://media.example.com/a/Cat%5F1.gif",
		"https://media.example.com/a/Cat\\_1.gif",
		"https://chat.example.org/api/v4/image?url=" + url.QueryEscape(picture),
		"https://chat.example.org/api/v4/image?url=" + url.QueryEscape("https://chat.example.org/api/v4/image?url="+url.QueryEscape(picture)),
		"https://chat.example.org/api/v4/image?url=" + url.QueryEscape(picture) + "&x=1",
		"https://web.archive.org/web/2026/" + picture,
		`{"attachments": [{"text": "a\nb", "image_url": "` + picture + `", "x": 1}]}`,
		`{"attachments":[{"text":"![cat](` + picture + `)\nmore"}]}`,
		"https://one.example/ https://two.example/ https://three.example/ https://four.example/ https://five.example/ " + picture,
	} {
		require.True(t, namesIn(t, text, picture), text)
	}

	for _, text := range []string{
		"",
		"//",
		"media.example.com/a/Cat_1.gif",
		"https://media.example.com/a/Cat_1.gif.png",
		"https://media.example.com/a/Cat_1.gif?size=2",
		"https://media.example.com/a/Cat_1.gif/more",
		"https://media.example.com/a/",
		"https://media.example.com/b/Cat_1.gif",
		"https://media.example.org/a/Cat_1.gif",
		"https://media.example.com/a/Cat _1.gif",
		"https://media.example.com/a/ Cat_1.gif",
		"https://mediaexample.com/a/Cat_1.gif",
		"https://media.examplec.om/a/Cat_1.gif",
		"https://media.example.com.a/Cat_1.gif",
		"https://media.example.coma/Cat_1.gif",
		"https://media.example/com/a/Cat_1.gif",
		"https://media.example.com:8443/a/Cat_1.gif",
	} {
		require.False(t, namesIn(t, text, picture), text)
	}
}

func TestATextNamesPicturesWithOddAddresses(t *testing.T) {
	for _, one := range []struct{ picture, text string }{
		{"https://www.example.com/cat.png", "www.example.com/cat.png"},
		{"https://www.example.com/cat.png", "see (www.example.com/cat.png)"},
		{"https://www.example.com/cat.png", "WWW.example.com/cat.png"},
		{"https://example.com/?a=1&b=2", "https://example.com?a=1&b=2"},
		{"https://example.com/i?a=1&b=2", "![](https://example.com/i?a=1&amp;b=2)"},
		{"https://example.com/i?a=1&b=2", `{"image_url":"https://example.com/i?a=1\u0026b=2"}`},
		{"https://example.com/i?a=1&b=2", "https://chat.example.org/?url=https%3A%2F%2Fexample.com%2Fi%3Fa%3D1%26b%3D2"},
		{"https://example.com/a%20b.png", "![](<https://example.com/a b.png>)"},
		{"https://example.com/a%20b.png", "![](https://example.com/a b.png)"},
		{"https://example.com/a%20b.png", `{"image_url": "https://example.com/a b.png", "text": "x"}`},
		{"https://example.com/i?a=1&b=2", "![](https://example.com/i?a=1&#038;b=2)"},
		{"https://example.com/i?a=1&b=2", "![](https://example.com/i?a=1&#38;b=2)"},
		{"https://example.com/i?a=1&b=2", `{"image_url":"https://example.com/i?a=1\u0026#x26;b=2"}`},
		{"https://example.com/a/b.png", "https:&#x2F;&#x2F;example.com&#47;a/b.png"},
		{"https://www2.example.com/cat.png", "look at www2.example.com/cat.png"},
		{"https://www.example.com/cat.png", "_www.example.com/cat.png_"},
		{"https://www.example.com/cat.png", "~~www.example.com/cat.png~~"},
		{"https://example.com/", "_https://example.com_"},
		{"https://example.com/", "I like https://example.com."},
		{"https://example.com/", "![](https://EXAMPLE.com:443)"},
		{"https://example.com/f?u=//1//2//3//4//5//6", "https://example.com/f?u=//1//2//3//4//5//6"},
		{"https://example.com/a.png", "/api/v4/image?url=https%3A%2F%2Fexample.com%2Fa.png"},
		{"https://example.com/a%20b.png", "https://example.com/a%20b.png"},
		{"https://example.com/caf%C3%A9.png", "https://example.com/café.png"},
		{"https://example.com/café.png", "https://example.com/caf%c3%a9.png"},
		{"https://example.com/a%2520b.png", "https://example.com/a%2520b.png"},
		{"https://example.com/100%25ab.png", "https://example.com/100%25ab.png"},
		{"https://bücher.example.com/a.png", "https://BÜCHER.example.com/a.png"},
		{"https://bücher.example.com/a.png", "https://xn--bcher-kva.example.com/a.png"},
		{"https://bücher.example.com/a.png", "https://b%C3%BCcher.example.com/a.png"},
		{"https://example.com/a(1).png", "![](https://example.com/a(1).png)"},
		{"https://example.com/a,b;c!d'e*f.png", "https://example.com/a,b;c!d'e*f.png "},
		{"https://example.com/w/200//https://cdn.example.org/a.png", "https://example.com/w/200//https://cdn.example.org/a.png"},
		{"https://example.com/" + strings.Repeat("a", 4000), "x https://example.com/" + strings.Repeat("a", 4000) + " y"},
	} {
		require.True(t, namesIn(t, one.text, one.picture), one.text)
	}
}

func TestATextNamesWhatAPictureIsShownFor(t *testing.T) {
	const still, other = "https://i.ytimg.com/vi/dQw4w9WgXcQ/hqdefault.jpg", "https://i.ytimg.com/vi/DQw4w9WgXcQ/hqdefault.jpg"
	for _, text := range []string{
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		"https://www.youtube.com/watch?list=PL123&v=dQw4w9WgXcQ&t=10s",
		"https://m.youtube.com/watch?app=desktop&amp;v=dQw4w9WgXcQ",
		"https://music.youtube.com/watch?v=dQw4w9WgXcQ).",
		"http://youtu.be/dQw4w9WgXcQ?si=abc",
		"www.youtube.com/watch?v=dQw4w9WgXcQ",
		"https://www.youtube.com/shorts/dQw4w9WgXcQ",
		"https://www.youtube.com/live/dQw4w9WgXcQ?feature=share",
		"https://www.youtube-nocookie.com/embed/dQw4w9WgXcQ",
		"![](https://img.youtube.com/vi/dQw4w9WgXcQ/0.jpg)",
	} {
		require.True(t, namesIn(t, text, still), text)
		require.True(t, namesIn(t, text, "https://img.youtube.com/vi/dQw4w9WgXcQ/maxresdefault.jpg"), text)
		require.True(t, namesIn(t, text, "https://i4.ytimg.com/vi_webp/dQw4w9WgXcQ/sddefault.webp"), text)
		require.False(t, namesIn(t, text, other), "the names of videos have capitals: "+text)
	}
	for _, list := range []string{
		"https://www.youtube.com/playlist?list=PLrAXtmErZgOeiKm4sgNOknGvNjby9efdf",
		"https://music.youtube.com/playlist?list=PLrAXtmErZgOeiKm4sgNOknGvNjby9efdf",
		`<iframe src="https://www.youtube.com/embed/videoseries?list=PLrAXtmErZgOeiKm4sgNOknGvNjby9efdf">`,
	} {
		require.True(t, namesIn(t, list, still), "one of its videos: "+list)
		require.True(t, namesIn(t, list, "https://i.ytimg.com/pl_c/PLrAXtmErZgOeiKm4sgNOknGvNjby9efdf/studio_square_thumbnail.jpg"), "or its own: "+list)
		require.False(t, namesIn(t, list, "https://i.example.com/vi/dQw4w9WgXcQ/hqdefault.jpg"), list)
	}
	require.True(t, namesIn(t, `<iframe src="https://open.spotify.com/embed/track/4uLU6hMCjMI75M1A2tKUQC?x">`, "https://i.scdn.co/image/ab67616d0000b273"))
	require.True(t, namesIn(t, "https://open.spotify.com/embed/album/4uLU6hMCjMI75M1A2tKUQC", "https://image-cdn-ak.spotifycdn.com/image/ab67616d0000b273"))
	require.False(t, namesIn(t, "https://open.spotify.com/track/4uLU6hMCjMI75M1A2tKUQC", "https://i.scdn.co/image/ab67616d0000b273"))

	require.False(t, namesIn(t, "https://www.youtube.com/watch?v=short https://youtube.com https://youtu.be/", still))
	require.False(t, namesIn(t, "https://notyoutube.com/watch?v=dQw4w9WgXcQ", still))
	require.False(t, namesIn(t, "https://www.youtube.com/ x?v=dQw4w9WgXcQ", still))

	for _, gif := range []string{
		"https://media.giphy.com/media/3o7TKSjRrfIPjeiVyM/giphy.gif",
		"https://media2.giphy.com/media/v1.Y2lkPTc5/3o7TKSjRrfIPjeiVyM/200.gif?cid=1",
		"https://i.giphy.com/3o7TKSjRrfIPjeiVyM.gif",
	} {
		require.True(t, namesIn(t, gif, gif))
		require.True(t, namesIn(t, "https://giphy.com/gifs/cat-dog-3o7TKSjRrfIPjeiVyM", gif), gif)
		require.True(t, namesIn(t, "https://giphy.com/gifs/3o7TKSjRrfIPjeiVyM?utm=1", gif), gif)
		require.False(t, namesIn(t, "https://giphy.com/gifs/cat-dog-3o7TKSjRrfIPjeiVyN", gif), gif)
		require.False(t, namesIn(t, "https://giphy.com/search/cats", gif), gif)
	}
}

func TestAPageIsNotTheSiteItIsOn(t *testing.T) {
	names := func(text, page string) bool {
		found := false
		UsesIn(text, everything, func(use Use) { found = found || use == UseOf(page) })

		return found
	}

	require.True(t, names("https://example.com/blog", "https://example.com/blog"))
	require.True(t, names("https://example.com/blog/", "https://example.com/blog"))
	require.True(t, names("https://example.com/blog#new", "https://example.com/blog#new"))
	require.True(t, names("https://example.com/blog#new", "https://example.com/blog"))
	require.True(t, names("www.example.com/blog", "http://www.example.com/blog"))
	require.True(t, names("[a](https://example.com).", "https://example.com"))
	require.False(t, names("https://example.com/blog/one", "https://example.com/blog"))
	require.False(t, names("https://example.com/blog?page=2", "https://example.com/blog"))
	require.False(t, names("https://example.com/blog-two", "https://example.com/blog"))
	require.False(t, names("https://example.com/blog", "https://example.com/"))
	require.False(t, names("https://example.com.evil.org/", "https://example.com/"))
}

// beginnings is how many addresses begin in text.
func beginnings(text string) int {
	count := 0
	for at := range len(text) {
		if _, begins := beginsAt(text, at); begins {
			count++
		}
	}

	return count
}

// Whatever an address looks like, it is found in what is made of it.
func TestAnyAddressIsFoundAgain(t *testing.T) {
	const seed = 7
	random := rand.New(rand.NewSource(seed))
	pieces := []string{"a", "B", "7", "/", "//", ".", "-", "_", "~", "%20", "%2F", "%25x", "%41", "%c3%a9", "é", "写", "+", "=", "&", "?", "@", ":", ",", ";", "!", "'", "(", ")", "*", "$", "|", "[", "]", "{", "}", "^", "\"", "www.", "https://b.example/", "&amp;", "v="}

	tried := 0
	for range 6000 {
		raw := "https://pics.example.com/"
		for range 1 + random.Intn(12) {
			raw += pieces[random.Intn(len(pieces))]
		}
		address, err := ParseAddress(raw)
		if err != nil || beginnings(raw) >= useNested {
			continue
		}
		tried++

		encoded, err := json.Marshal(map[string]string{"image_url": raw, "text": "![](" + raw + ")"})
		require.NoError(t, err)
		for _, text := range []string{
			raw, address.text, "x " + raw + " y", "![a](" + raw + ")", "<" + raw + ">", string(encoded),
			"https://chat.example.org/api/v4/image?url=" + url.QueryEscape(raw),
			"https://chat.example.org/api/v4/image?url=" + url.QueryEscape(address.text) + ")",
		} {
			require.True(t, namesIn(t, text, raw), "%q in %q", raw, text)
		}
	}
	require.Greater(t, tried, 3000)
}

func TestUsesAreReadInTimeWhateverTheText(t *testing.T) {
	const size = 1 << 18
	for name, piece := range map[string]string{
		"beginnings":    "//a",
		"slashes":       "/",
		"www":           "(www.",
		"encoded":       "%25",
		"encoded again": "%2F%2Fa%2525",
		"foreign":       "//ä",
		"in quotes":     `"//a b,`,
		"www again":     "_www.",
		"www and more":  ":www.é:",
		"references":    "&#x26;&amp",
		"videos":        "//youtube.com/",
		"video names":   "//youtube.com/watch?v=",
		"gifs":          "//giphy.com/gifs/a-",
		"one address":   "a",
		"ends":          "//a,b,c,d,e,f,g,h",
		"long and ends": strings.Repeat("//a", useNested) + "/" + strings.Repeat("a,", maxAddress),
		"escapes":       `\u0026`,
	} {
		text := "https://example.com/" + strings.Repeat(piece, 1+size/len(piece))
		for looked, wanted := range map[string]func(uint64) bool{"nothing": func(uint64) bool { return false }, "everything": everything} {
			start := time.Now()
			UsesIn(text, wanted, func(Use) {})
			t.Log(name, looked, time.Since(start))
			require.Less(t, time.Since(start), 20*time.Second, name)
		}
	}
}

func TestAUseIsWrittenDownAndRead(t *testing.T) {
	use := UseOf("https://example.com/a.png")
	read, ok := ParseUse(use.String())
	require.True(t, ok)
	require.Equal(t, use, read)

	// Only what is wanted is found, and by the hash that a use begins with.
	const text = "https://example.com/a.png https://example.com/b.png https://youtu.be/dQw4w9WgXcQ"
	for _, one := range append(youTubeUses(t), use) {
		found := []Use{}
		UsesIn(text, func(quick uint64) bool { return quick == one.Quick() }, func(use Use) { found = append(found, use) })
		require.Equal(t, []Use{one}, found)
	}

	// Copies on the disk have it, and it is not to change unnoticed.
	require.Equal(t, "6137a6a4bc2ff663ac5c66efad71b0ea663f031cbc6b9043", UseOf("https://media.example.com/a/Cat_1.gif?x=1&y=%C3%BC").String())

	for _, bad := range []string{"", "00", use.String() + "00", strings.Repeat("z", 48)} {
		_, ok := ParseUse(bad)
		require.False(t, ok, bad)
	}
}

// youTubeUses are the uses of a video in a text with a link to it.
func youTubeUses(t *testing.T) []Use {
	address, err := ParseAddress("https://i.ytimg.com/vi/dQw4w9WgXcQ/hqdefault.jpg")
	require.NoError(t, err)

	return address.Uses()[1:2]
}
