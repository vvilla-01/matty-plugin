package picfetch

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWhereGIPHYHasAGIFAsAWebP(t *testing.T) {
	for raw, want := range map[string]string{
		"https://media.giphy.com/media/JIX9t2j0ZTN9S/giphy.gif":        "https://media.giphy.com/media/JIX9t2j0ZTN9S/giphy.webp",
		"http://Media0.Giphy.com/media/JIX9t2j0ZTN9S/200.gif":          "https://media0.giphy.com/media/JIX9t2j0ZTN9S/200.webp",
		"https://i.giphy.com/media/JIX9t2j0ZTN9S/200w.gif":             "https://i.giphy.com/media/JIX9t2j0ZTN9S/200w.webp",
		"https://media2.giphy.com/media/JIX9t2j0ZTN9S/100.gif":         "https://media2.giphy.com/media/JIX9t2j0ZTN9S/100.webp",
		"https://media2.giphy.com/media/JIX9t2j0ZTN9S/100w.gif#x":      "https://media2.giphy.com/media/JIX9t2j0ZTN9S/100w.webp",
		"https://media2.giphy.com/media/JIX9t2j0ZTN9S/200_d.gif":       "https://media2.giphy.com/media/JIX9t2j0ZTN9S/200_d.webp",
		"https://media2.giphy.com/media/JIX9t2j0ZTN9S/200w_d.gif?ct=g": "https://media2.giphy.com/media/JIX9t2j0ZTN9S/200w_d.webp?ct=g",
		// As its API hands them out.
		"https://media4.giphy.com/media/v1.Y2lkPTc5MGI3NjEx/JIX9t2j0ZTN9S/200.gif?cid=790b7611&ep=v1_gifs_search&rid=200.gif&ct=g": "https://media4.giphy.com/media/v1.Y2lkPTc5MGI3NjEx/JIX9t2j0ZTN9S/200.webp?cid=790b7611&ep=v1_gifs_search&rid=200.gif&ct=g",
	} {
		address, err := ParseAddress(raw)
		require.NoError(t, err)
		webp, has := address.WebP()
		require.True(t, has, raw)
		require.Equal(t, want, webp.text)
		require.Equal(t, address.Host(), webp.Host())
		require.NotEqual(t, address.Key(), webp.Key())
	}

	for _, raw := range []string{
		"https://media.example.com/media/x/giphy.gif",
		"https://media.giphy.com.example.com/media/x/giphy.gif",
		"https://notgiphy.com/media/x/giphy.gif",
		"https://evil.giphy.com/media/x/giphy.gif",
		"https://mediaX.giphy.com/media/x/giphy.gif",
		"https://example.com/?https://media.giphy.com/media/x/giphy.gif",
		"https://api.giphy.com/media/x/giphy.gif",
		"https://giphy.com/gifs/x",
		"https://media.giphy.com/media/x/giphy.webp",
		"https://media.giphy.com/media/x/giphy.mp4",
		"https://media.giphy.com/media/x/giphy-downsized.gif",
		"https://media.giphy.com/media/x/giphy_s.gif",
		"https://media.giphy.com/media/x/200_s.gif",
		"https://media.giphy.com/media/x/other.gif",
		"https://media.giphy.com/media/x/giphy.gif/more",
		"https://media.giphy.com/media/x/?a=/giphy.gif",
		"https://media.giphy.com/x/giphy.gif",
		// One letter more would be too many.
		"https://media.giphy.com/media/" + strings.Repeat("x", maxAddress-len("https://media.giphy.com/media//giphy.gif")) + "/giphy.gif",
	} {
		address, err := ParseAddress(raw)
		require.NoError(t, err, raw)
		_, has := address.WebP()
		require.False(t, has, raw)
	}
	_, has := Address{}.WebP()
	require.False(t, has)
}

func TestAWebPThatMoves(t *testing.T) {
	head := []byte("RIFF\x00\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00\x02\x00\x00\x00")
	require.True(t, MovingWebP(head))
	require.False(t, MovingWebP(head[:20]))

	still := []byte(strings.Replace(string(head), "\x0a\x00\x00\x00\x02", "\x0a\x00\x00\x00\x10", 1))
	require.False(t, MovingWebP(still))
	for _, other := range []string{"", "GIF89a and then some more of it", "RIFF\x00\x00\x00\x00WEBPVP8 \x0a\x00\x00\x00\x02\x00", "RIFX" + string(head[4:]), "RIFF\x00\x00\x00\x00WAVEVP8X\x0a\x00\x00\x00\x02\x00"} {
		require.False(t, MovingWebP([]byte(other)), other)
	}
}
