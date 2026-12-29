package picclean

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/stretchr/testify/require"
	_ "golang.org/x/image/webp"
)

// The pictures in testdata are Matty for Android's (app/src/test/resources/media):
// made with exiftool, ffmpeg and ImageMagick, each with a place, a camera, times,
// XMP, comments and the rest, and "Secret…" in every field that holds text.

func sample(t testing.TB, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	require.NoError(t, err)

	return data
}

// kept is a file in memory.
type kept struct{ data []byte }

func (k *kept) Write(p []byte) (int, error) {
	k.data = append(k.data, p...)
	return len(p), nil
}

func (k *kept) WriteAt(p []byte, at int64) (int, error) {
	if at < 0 || at+int64(len(p)) > int64(len(k.data)) {
		return 0, errors.New("past what is there")
	}

	return copy(k.data[at:], p), nil
}

func kindOf(picture []byte) string {
	switch {
	case bytes.HasPrefix(picture, []byte("\xFF\xD8")):
		return "image/jpeg"
	case bytes.HasPrefix(picture, []byte("\x89PNG")):
		return "image/png"
	case bytes.HasPrefix(picture, []byte("GIF")):
		return "image/gif"
	default:
		return "image/webp"
	}
}

func clean(picture []byte) ([]byte, error) {
	into := &kept{}
	cleaned, err := Clean(into, bytes.NewReader(picture), kindOf(picture))
	if err == nil && cleaned.Bytes != int64(len(into.data)) {
		return nil, errors.New("says another length than it wrote")
	}

	return into.data, err
}

func mustClean(t testing.TB, picture []byte) []byte {
	t.Helper()
	cleaned, err := clean(picture)
	require.NoError(t, err)

	return cleaned
}

func refused(t testing.TB, picture []byte, why string) {
	t.Helper()
	_, err := clean(picture)
	require.ErrorIs(t, err, ErrNotFollowed, why)
}

func noneOf(t testing.TB, in []byte, planted ...string) {
	t.Helper()
	for _, text := range planted {
		require.False(t, bytes.Contains(in, []byte(text)), "%q is still there", text)
	}
}

func allOf(t testing.TB, in []byte, planted ...string) {
	t.Helper()
	for _, text := range planted {
		require.True(t, bytes.Contains(in, []byte(text)), "%q is not there", text)
	}
}

func pixels(t testing.TB, picture image.Image) []byte {
	t.Helper()
	drawn := image.NewNRGBA(picture.Bounds())
	draw.Draw(drawn, drawn.Bounds(), picture, picture.Bounds().Min, draw.Src)

	return drawn.Pix
}

func sameStill(t testing.TB, before, after []byte) {
	t.Helper()
	was, _, err := image.Decode(bytes.NewReader(before))
	require.NoError(t, err)
	is, _, err := image.Decode(bytes.NewReader(after))
	require.NoError(t, err)
	require.Equal(t, was.Bounds(), is.Bounds())
	require.Equal(t, pixels(t, was), pixels(t, is))
}

// ---- JPEG ----

type segment struct {
	marker byte
	data   []byte
}

// segments are a JPEG's up to its first scan, and where that is.
func segments(t testing.TB, picture []byte) (found []segment, scan int) {
	t.Helper()
	for at := 2; at+4 <= len(picture); {
		require.EqualValues(t, 0xFF, picture[at])
		marker, length := picture[at+1], int(binary.BigEndian.Uint16(picture[at+2:]))
		if marker == jpegSOS {
			return found, at
		}
		found = append(found, segment{marker, picture[at+4 : at+2+length]})
		at += 2 + length
	}
	t.Fatal("no scan")

	return nil, 0
}

func only(t testing.TB, all []segment, marker byte) []byte {
	t.Helper()
	var found []byte
	for _, one := range all {
		if one.marker == marker {
			require.Nil(t, found, "more than one %X", marker)
			found = one.data
		}
	}

	return found
}

// jpegWith is picture with more segments straight after its start, and behind it.
func jpegWith(picture []byte, behind string, more ...segment) []byte {
	with := append([]byte{}, picture[:2]...)
	for _, one := range more {
		with = append(with, 0xFF, one.marker, byte((len(one.data)+2)>>8), byte(len(one.data)+2))
		with = append(with, one.data...)
	}

	return append(append(with, picture[2:]...), behind...)
}

func drawnJPEG(t testing.TB) []byte {
	t.Helper()
	into := &bytes.Buffer{}
	require.NoError(t, jpeg.Encode(into, scenery(48, 32), nil))

	return into.Bytes()
}

func scenery(width, height int) *image.NRGBA {
	picture := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			picture.Set(x, y, color.NRGBA{byte(x * 5), byte(y * 7), byte(x * y), 255}) //nolint:gosec // any color will do
		}
	}

	return picture
}

func TestAJPEGLosesWhatIsNotThePicture(t *testing.T) {
	photo := sample(t, "photo.jpg")
	secrets := []string{"SecretMaker", "SecretModel", "SecretArtist", "SecretXmp", "SecretIptc", "SecretComment",
		"SecretTrailer", "Photoshop 3.0", "http://ns.adobe.com/xap/1.0/"}
	allOf(t, photo, secrets...)

	out := mustClean(t, photo)
	noneOf(t, out, append(secrets, "Secret", "2026")...)
	require.Equal(t, 0, bytes.LastIndex(out, []byte{0xFF, 0xD8, 0xFF}), "no thumbnail")
	require.Equal(t, []byte{0xFF, 0xD9}, out[len(out)-2:])

	_, was := segments(t, photo)
	all, is := segments(t, out)
	require.Equal(t, photo[was:bytes.Index(photo, []byte("SecretTrailer"))], out[is:], "the packed picture is as it was")
	sameStill(t, photo, out)

	// It lies on its side, and says so and nothing else.
	require.Equal(t, append([]byte("Exif\x00\x00"), orientationOnly(6)...), only(t, all, jpegAPP1))
	require.Equal(t, []byte{0, 0}, only(t, all, jpegAPP0)[12:], "no thumbnail there either")
	for _, one := range all {
		require.Contains(t, []byte{jpegAPP0, jpegAPP1, jpegDQT, jpegSOF0, jpegDHT}, one.marker)
	}

	require.Equal(t, out, mustClean(t, out), "nothing is left to clean")
}

func TestAJPEGThatStandsUprightHasNoEXIF(t *testing.T) {
	picture := drawnJPEG(t)
	exif := append([]byte("Exif\x00\x00"), orientationOnly(1)...)
	out := mustClean(t, jpegWith(picture, "", segment{jpegAPP1, exif}))
	require.Equal(t, picture, out)
}

func TestWhatElseAJPEGCanCarryGoes(t *testing.T) {
	picture := drawnJPEG(t)
	carried := []segment{
		{jpegAPP0, []byte("JFIF\x00\x01\x02\x01\x00\x48\x00\x48\x01\x01SecretThumbnail")},
		{jpegAPP0, []byte("JFXX\x00\x10SecretThumbnail")},
		{jpegAPP1, []byte("http://ns.adobe.com/xap/1.0/\x00SecretXmp")},
		{jpegAPP1, []byte("http://ns.adobe.com/xmp/extension/\x00SecretXmp")},
		{jpegAPP2, []byte("MPF\x00SecretPictures")},
		{jpegAPP2, []byte("FPXR\x00Secret")},
		{0xEB, []byte("JP\x00\x01\x00\x00\x00\x01SecretClaim")}, // C2PA
		{0xED, []byte("Photoshop 3.0\x00Secret")},
		{0xEC, []byte("Ducky\x00Secret")},
		{jpegAPPF, []byte("Secret")},
		{jpegCOM, []byte("SecretComment")},
	}
	video := "\x00\x00\x00\x18ftypmp42SecretVideo"

	out := mustClean(t, jpegWith(picture, video, carried...))
	noneOf(t, out, "Secret", "JFXX", "MPF")
	sameStill(t, picture, out)
	all, _ := segments(t, out)
	require.Equal(t, []byte("JFIF\x00\x01\x02\x01\x00\x48\x00\x48\x00\x00"), only(t, all, jpegAPP0), "the density stays")
}

func TestAdobesNoteOnColorsStaysWithoutItsVersion(t *testing.T) {
	picture := drawnJPEG(t)
	out := mustClean(t, jpegWith(picture, "", segment{jpegAPPE, []byte("Adobe\x00\x65\x12\x34\x56\x78\x01Secret")}))
	all, _ := segments(t, out)
	require.Equal(t, []byte("Adobe\x00\x64\x00\x00\x00\x00\x01"), only(t, all, jpegAPPE))
	noneOf(t, out, "Secret")
}

func TestAProgressiveJPEGKeepsItsScans(t *testing.T) {
	// Between the scans of one there are tables, and here comments too.
	scan := []byte{0xFF, jpegSOS, 0, 8, 1, 1, 0, 1, 63, 0, 1, 2, 0xFF, 0, 3, 0xFF, 0xD3, 4}
	comment := []byte{0xFF, jpegCOM, 0, 8, 'S', 'e', 'c', 'r', 'e', 't'}
	table := []byte{0xFF, jpegDHT, 0, 20, 0x10, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 7}
	other := append(bytes.Clone(table[:21]), 8)
	frame := []byte{0xFF, 0xC2, 0, 11, 8, 0, 8, 0, 8, 1, 1, 0x11, 0}
	exif := append([]byte{0xFF, jpegAPP1, 0, 34}, append([]byte("Exif\x00\x00"), orientationOnly(3)...)...)
	end := []byte{0xFF, jpegEOI}

	out := mustClean(t, joined(frame, table, scan, comment, other, exif, scan, end, []byte("Secret")))
	require.Equal(t, joined(frame, table, scan, other, scan, end), out)

	// A table that is there already isn't written again.
	out = mustClean(t, joined(frame, table, scan, table, scan, end))
	require.Equal(t, joined(frame, table, scan, scan, end), out)

	// Fill bytes, and what stands where nothing may, are passed over.
	out = mustClean(t, joined(frame, []byte{1, 2, 0xFF, 0}, table, scan, []byte{0xFF, 0xFF}, comment, []byte{0xFF, 0xD0}, scan, []byte{0xFF, 0xFF}, end))
	require.Equal(t, joined(frame, table, scan, scan, end), out)
}

// joined is a JPEG of parts, behind its start.
func joined(parts ...[]byte) []byte {
	return bytes.Join(append([][]byte{{0xFF, 0xD8}}, parts...), nil)
}

func jpegPart(marker byte, data ...byte) []byte {
	return append([]byte{0xFF, marker, byte((len(data) + 2) >> 8), byte(len(data) + 2)}, data...)
}

func TestAJPEGKeepsTheTablesItsScansUse(t *testing.T) {
	quantize := func(number, value byte) []byte { return append([]byte{number}, bytes.Repeat([]byte{value}, 64)...) }
	codes := func(number, value byte) []byte {
		return append(append([]byte{number, 0, 1}, make([]byte, 14)...), value)
	}
	// Three colors, the first with the tables 0 and the others with the tables 1.
	header := []byte{8, 0, 8, 0, 8, 3, 1, 0x11, 0, 2, 0x11, 1, 3, 0x11, 1}
	first, others := []byte{1, 1, 0, 0, 63, 0}, []byte{2, 2, 0x11, 3, 0x11, 0, 63, 0}
	data, end := []byte{1, 2, 3}, []byte{0xFF, jpegEOI}
	secret := bytes.Repeat([]byte("Secret!!"), 8)

	carried := joined(
		jpegPart(jpegDHT, codes(3, 'S')...), jpegPart(jpegDHT, codes(0x11, 7)...), jpegPart(jpegDHT, codes(1, 6)...),
		jpegPart(jpegDQT, append([]byte{3}, secret...)...), jpegPart(jpegDQT, append([]byte{0}, secret...)...),
		jpegPart(jpegDAC, []byte("\x00S\x01e\x02c\x03r\x10e\x11t")...), jpegPart(jpegDRI, 'S', 'e'),
		jpegPart(jpegDQT, append(quantize(1, 1), quantize(0, 2)...)...),
		jpegPart(0xC0, header...),
		jpegPart(jpegDHT, append(codes(0, 4), codes(0x10, 5)...)...), jpegPart(jpegDRI, 0, 9), jpegPart(jpegDNL, 'S', 'e'),
		jpegPart(jpegSOS, first...), data,
		jpegPart(jpegDNL, 'S', 'e'), jpegPart(jpegDHT, codes(0x13, 'S')...), jpegPart(jpegDQT, append([]byte{2}, secret...)...),
		jpegPart(jpegSOS, others...), data,
		jpegPart(jpegDQT, append([]byte{1}, secret...)...), jpegPart(jpegDHT, codes(0, 'S')...), jpegPart(jpegDAC, []byte("\x00S")...), end)
	require.Equal(t, joined(
		jpegPart(jpegDQT, append(quantize(0, 2), quantize(1, 1)...)...),
		jpegPart(0xC0, header...),
		jpegPart(jpegDHT, append(codes(0, 4), codes(0x10, 5)...)...), jpegPart(jpegDRI, 0, 9),
		jpegPart(jpegSOS, first...), data,
		jpegPart(jpegDHT, append(codes(1, 6), codes(0x11, 7)...)...),
		jpegPart(jpegSOS, others...), data, end), mustClean(t, carried))

	// With arithmetic coding it is the other tables. A lossless one has no more
	// than the first of each, and a progressive one what each scan is of.
	arithmetic := jpegPart(jpegDAC, 0, 1, 0x10, 2, 1, 3)
	huffman := jpegPart(jpegDHT, append(codes(0, 4), codes(0x10, 5)...)...)
	one := func(kind byte) []byte { return jpegPart(kind, 8, 0, 8, 0, 8, 1, 1, 0x11, 0) }
	for kind, tables := range map[byte][]byte{
		0xC0: huffman, 0xC1: huffman, 0xC2: jpegPart(jpegDHT, codes(0, 4)...), 0xC3: jpegPart(jpegDHT, codes(0, 4)...),
		0xC9: jpegPart(jpegDAC, 0, 1, 0x10, 2), 0xCA: jpegPart(jpegDAC, 0, 1), 0xCB: jpegPart(jpegDAC, 0, 1),
	} {
		scan := jpegPart(jpegSOS, 1, 1, 0, 0, 0, 0)
		require.Equal(t, joined(one(kind), tables, scan, data, end),
			mustClean(t, joined(huffman, arithmetic, one(kind), scan, data, end)), "%X", kind)
	}
	// Of a progressive one's first numbers, more bits need no codes.
	some, more, rest := jpegPart(jpegSOS, 1, 1, 0, 0, 0, 1), jpegPart(jpegSOS, 1, 1, 0, 0, 0, 0x10), jpegPart(jpegSOS, 1, 1, 0, 1, 63, 0x10)
	require.Equal(t, joined(one(0xC2), jpegPart(jpegDHT, codes(0, 4)...), some, data, more, data, jpegPart(jpegDHT, codes(0x10, 5)...), rest, data, end),
		mustClean(t, joined(one(0xC2), huffman, some, data, jpegPart(jpegDHT, codes(0, 'S')...), more, data, rest, data, end)))
	// And a scan names no table that it has no use for: it isn't there.
	three := []byte{8, 0, 8, 0, 8, 3, 1, 0x11, 0, 2, 0x11, 0, 3, 0x11, 0}
	named := func(ones, begins, ends, bits byte) []byte { return jpegPart(jpegSOS, 1, 1, ones, begins, ends, bits) }
	both := joined(jpegPart(0xC2, three...), jpegPart(jpegDHT, append(append(codes(2, 4), codes(0x13, 5)...), codes(3, 'S')...)...))
	require.Equal(t, joined(jpegPart(0xC2, three...),
		jpegPart(jpegDHT, codes(2, 4)...), named(0x20, 0, 0, 1), data, jpegPart(jpegDHT, codes(0x13, 5)...), named(0x03, 1, 63, 0), data,
		named(0, 0, 0, 0x10), data, named(0x03, 1, 63, 0x10), data, end),
		mustClean(t, bytes.Join([][]byte{
			both, named(0x23, 0, 0, 1), data, named(0x23, 1, 63, 0), data, named(0x23, 0, 0, 0x10), data, named(0x33, 1, 63, 0x10), data, end,
		}, nil)))
	require.Equal(t, joined(one(0xC3), jpegPart(jpegDHT, codes(2, 4)...), named(0x20, 1, 0, 0), data, end),
		mustClean(t, joined(one(0xC3), jpegPart(jpegDHT, codes(2, 4)...), named(0x23, 1, 0, 0), data, end)))
	for _, kind := range []byte{0xC5, 0xC6, 0xC7, 0xCD, 0xCE, 0xCF} {
		refused(t, joined(one(kind), jpegPart(jpegSOS, 1, 1, 0, 0, 0, 0), data, end), "a frame no program shows")
	}

	// One that only says behind its first scan how high it is.
	tall := jpegPart(0xC0, 8, 0, 0, 0, 8, 1, 1, 0x11, 0)
	scan := jpegPart(jpegSOS, 1, 1, 0, 0, 63, 0)
	require.Equal(t, joined(tall, scan, data, jpegPart(jpegDNL, 0, 8), scan, data, end),
		mustClean(t, joined(tall, scan, data, jpegPart(jpegDNL, 0, 8), jpegPart(jpegDNL, 'S', 'e'), scan, data, jpegPart(jpegDNL, 'S', 'e'), end)))
}

func TestAJPEGCutShortEndsWhereItDoes(t *testing.T) {
	photo := sample(t, "photo.jpg")
	_, scan := segments(t, photo)
	out := mustClean(t, photo[:scan+40])
	require.Equal(t, []byte{0xFF, 0xD9}, out[len(out)-2:])
	noneOf(t, out, "Secret")

	refused(t, photo[:scan], "no scan yet")
	refused(t, photo[:100], "in the middle of its EXIF")
}

func TestAJPEGThatCantBeFollowedIsRefused(t *testing.T) {
	picture := drawnJPEG(t)
	for why, more := range map[string]segment{
		"a table with something behind it":      {jpegDQT, append(make([]byte, 65), "Secret"...)},
		"a table of no known width":             {jpegDQT, append([]byte{0x20}, make([]byte, 192)...)},
		"codes with something behind them":      {jpegDHT, append(make([]byte, 17), 'S')},
		"codes that aren't all there":           {jpegDHT, append([]byte{0, 200}, make([]byte, 100)...)},
		"a restart interval of three bytes":     {jpegDRI, []byte{0, 1, 2}},
		"a frame with something behind it":      {jpegSOF0, []byte("\x08\x00\x08\x00\x08\x01\x01\x11\x00Secret")},
		"a frame of nothing":                    {jpegSOF0, nil},
		"a start within":                        {jpegSOI, []byte("Secret")},
		"a marker nobody knows":                 {0xF1, []byte("Secret")},
		"one that is left for later":            {0xC8, []byte("Secret")},
		"a scan before there is a frame":        {jpegSOS, []byte{1, 1, 0, 0, 63, 0}},
		"arithmetic codes that aren't in pairs": {jpegDAC, []byte{1}},
		"a table of a number there can't be":    {jpegDQT, append([]byte{4}, make([]byte, 64)...)},
		"more codes than there can be":          {jpegDHT, append([]byte{0, 200, 57}, make([]byte, 14+257)...)},
		"a second frame":                        {jpegSOF0, []byte("\x08\x00\x08\x00\x08\x01\x01\x11\x00")},
		"a frame of too many colors":            {jpegSOF0, append([]byte{8, 0, 8, 0, 8, 5}, make([]byte, 15)...)},
		"a picture in several sizes":            {0xDE, []byte("\x08\x00\x08\x00\x08\x01\x01\x11\x00")},
	} {
		refused(t, jpegWith(picture, "", more), why)
	}
	header, scan := jpegPart(0xC0, 8, 0, 8, 0, 8, 1, 1, 0x11, 0), jpegPart(jpegSOS, 1, 1, 0, 0, 63, 0)
	require.NotNil(t, mustClean(t, joined(header, scan, []byte{1, 0xFF, 0, 2, 0xFF, 0xD0, 3, 0xFF, 0xFF, 0xD1, 4})))
	for _, b := range []byte{0x01, 0x02, 0x4F, 0xBF} {
		refused(t, joined(header, scan, []byte{1, 0xFF, 0xD0, 2, 0xFF, b, 3, 0xFF, 0xD1, 4, 0xFF, jpegEOI}), "broken in the middle")
		refused(t, joined(header, scan, []byte{1, 0xFF, b, 0xFF, 0xFF}), "and nothing behind it")
	}
	refused(t, []byte{0xFF, 0xD8, 0xFF, 0xD9}, "no picture")
	refused(t, []byte{0xFF, 0xD8, 0xFF, jpegCOM, 0, 1}, "a length that can't be")
	refused(t, []byte("\xFF\xD9"), "no start")
}

// ---- PNG ----

type chunk struct {
	kind string
	data []byte
}

func chunks(t testing.TB, picture []byte) (found []chunk) {
	t.Helper()
	for at := 8; at < len(picture); {
		length := int(binary.BigEndian.Uint32(picture[at:]))
		body := picture[at+4 : at+8+length]
		require.Equal(t, crc32.ChecksumIEEE(body), binary.BigEndian.Uint32(picture[at+8+length:]))
		found = append(found, chunk{string(body[:4]), body[4:]})
		at += 12 + length
	}

	return found
}

func kinds(all []chunk) string {
	names := []string{}
	for _, one := range all {
		names = append(names, one.kind)
	}

	return strings.Join(names, " ")
}

func pngChunk(kind string, data []byte) []byte {
	out := binary.BigEndian.AppendUint32(nil, uint32(len(data))) //nolint:gosec // a test's
	out = append(append(out, kind...), data...)

	return binary.BigEndian.AppendUint32(out, crc32.ChecksumIEEE(out[4:]))
}

// pngWith is picture with more chunks straight after its header.
func pngWith(picture []byte, more ...chunk) []byte {
	with := append([]byte{}, picture[:33]...)
	for _, one := range more {
		with = append(with, pngChunk(one.kind, one.data)...)
	}

	return append(with, picture[33:]...)
}

func drawnPNG(t testing.TB) []byte {
	t.Helper()

	return drawnPNGOf(t, scenery(40, 30))
}

func drawnPNGOf(t testing.TB, picture image.Image) []byte {
	t.Helper()
	into := &bytes.Buffer{}
	require.NoError(t, png.Encode(into, picture))

	return into.Bytes()
}

func TestAPNGLosesWhatIsNotThePicture(t *testing.T) {
	photo := sample(t, "photo.png")
	allOf(t, photo, "Secret", "eXIf")

	out := mustClean(t, photo)
	noneOf(t, out, "Secret", "tEXt", "iTXt", "zTXt", "tIME", "2026")
	sameStill(t, photo, out)
	require.Equal(t, out, mustClean(t, out))
	t.Log(kinds(chunks(t, photo)), "→", kinds(chunks(t, out)))
}

func TestAPNGKeepsItsColorsAndWhichWayUpItIs(t *testing.T) {
	picture := drawnPNG(t)
	turned := append(orientationOnly(8), "Secret"...)
	colors := []chunk{
		{"gAMA", []byte{0, 0, 0xB1, 0x8F}}, {"cHRM", make([]byte, 32)}, {"sRGB", []byte{0}}, {"cICP", []byte{12, 16, 0, 1}},
		{"mDCV", make([]byte, 24)}, {"cLLI", make([]byte, 8)}, {"sBIT", []byte{8, 8, 8}}, {"bKGD", make([]byte, 6)},
		{"pHYs", make([]byte, 9)},
	}
	other := []chunk{
		{"eXIf", turned}, {"tEXt", []byte("Author\x00Secret")}, {"iTXt", []byte("XML:com.adobe.xmp\x00Secret")}, {"zTXt", []byte("Secret")},
		{"tIME", make([]byte, 7)}, {"iDOT", []byte("Secret")}, {"prVt", []byte("Secret")}, {"caBX", []byte("SecretClaim")},
		{"gAMA", []byte("\x00\x00\xB1\x8FSecret")}, {"pHYs", nil}, {"eXIf", orientationOnly(3)},
	}

	out := mustClean(t, append(pngWith(picture, append(colors, other...)...), "SecretBehind"...))
	noneOf(t, out, "Secret")
	all := chunks(t, out)
	require.Equal(t, "IHDR gAMA cHRM sRGB cICP mDCV cLLI sBIT bKGD pHYs eXIf IDAT IEND", kinds(all))
	require.Equal(t, orientationOnly(8), all[10].data)
	sameStill(t, picture, out)
}

func TestAnAnimatedPNGStaysAnimated(t *testing.T) {
	moving := sample(t, "anim.png")
	out := mustClean(t, moving)
	noneOf(t, out, "Secret")

	var was, is []chunk
	for _, one := range chunks(t, moving) {
		if strings.Contains("IHDR PLTE tRNS acTL fcTL fdAT IDAT IEND", one.kind) {
			was = append(was, one)
		}
	}
	for _, one := range chunks(t, out) {
		if one.kind != "pHYs" && one.kind != "gAMA" && one.kind != "cHRM" && one.kind != "sRGB" && one.kind != "bKGD" {
			is = append(is, one)
		}
	}
	require.Contains(t, kinds(is), "fdAT")
	require.Equal(t, was, is)
}

func TestAPNGKeepsAChunkWhereProgramsLookForIt(t *testing.T) {
	secret := func(length int) []byte { return bytes.Repeat([]byte("Secret"), length/6+1)[:length] }
	control := secret(26)

	// In a still picture there are no frames, however many it says there are.
	picture := drawnPNG(t)
	end := len(picture) - 12
	behind := bytes.Join([][]byte{
		picture[:end], pngChunk("acTL", secret(8)), pngChunk("fcTL", control), pngChunk("fdAT", secret(6000)), pngChunk("gAMA", secret(4)),
		pngChunk("cHRM", secret(32)), pngChunk("tRNS", secret(6)), pngChunk("PLTE", secret(300)), pngChunk("iCCP", secret(60)), picture[end:],
	}, nil)
	require.Equal(t, picture, mustClean(t, behind))
	require.Equal(t, picture, mustClean(t, pngWith(picture, chunk{"acTL", make([]byte, 8)}, chunk{"fcTL", control}, chunk{"fdAT", secret(60)},
		chunk{"PLTE", secret(300)}, chunk{"tRNS", secret(256)}, chunk{"bKGD", secret(2)}, chunk{"sBIT", secret(4)})), "it has other colors")

	// Of each there is one.
	gamma, back := chunk{"gAMA", []byte{0, 0, 0xB1, 0x8F}}, chunk{"bKGD", make([]byte, 6)}
	require.Equal(t, pngWith(picture, gamma, back), mustClean(t, pngWith(picture, gamma, chunk{"gAMA", secret(4)}, back, chunk{"bKGD", secret(6)})))

	// What is said of a palette's colors stands behind them, and nothing is said
	// of those the picture's numbers can't name.
	eight := image.NewPaletted(image.Rect(0, 0, 9, 9), color.Palette{color.Black, color.White, color.Transparent})
	drawn := drawnPNGOf(t, eight)
	all := chunks(t, drawn)
	require.Equal(t, "IHDR PLTE tRNS IDAT IEND", kinds(all))
	require.EqualValues(t, 2, all[0].data[8], "bits, for four colors")
	four, clearness := append(bytes.Clone(all[1].data), 1, 2, 3), append(bytes.Clone(all[2].data), 4)
	require.Len(t, four, 4*3)
	require.Len(t, clearness, 4)
	of := func(before []chunk, more, still []byte) []byte {
		return pngOf(append(append([]chunk{all[0]}, before...), chunk{"PLTE", append(bytes.Clone(four), more...)},
			chunk{"tRNS", append(bytes.Clone(clearness), still...)}, chunk{"bKGD", []byte{1}}, all[3], all[4])...)
	}
	require.Equal(t, of(nil, make([]byte, 300), make([]byte, 90)), mustClean(t, of([]chunk{{"tRNS", secret(3)}, {"bKGD", secret(1)}}, secret(300), secret(90))))
	require.Equal(t, of(nil, nil, nil), mustClean(t, of(nil, nil, nil)))

	// In an animation a frame has one header, and nothing goes without a frame.
	moves := func(all ...chunk) []byte {
		out := bytes.Clone(picture[:33])
		for _, one := range all {
			out = append(out, pngChunk(one.kind, one.data)...)
		}

		return append(out, picture[end:]...)
	}
	says, frame := chunk{"acTL", []byte{0, 0, 0, 2, 0, 0, 0, 0}}, chunk{"fcTL", make([]byte, 26)}
	idat, fdat := chunk{"IDAT", picture[41 : end-4]}, chunk{"fdAT", append([]byte{0, 0, 0, 2}, picture[41:end-4]...)}
	stray := chunk{"fcTL", control}
	require.Equal(t, moves(says, frame, idat, frame, fdat), mustClean(t, moves(stray, frame, says, idat, frame, fdat, stray, chunk{"fdAT", secret(99)}, stray)),
		"it says that there are two, and can say it behind the first one's header")
	require.Equal(t, moves(idat), mustClean(t, moves(frame, idat, frame, fdat)), "it doesn't say that it moves")
	require.Equal(t, moves(says, frame, idat, frame, fdat, fdat),
		mustClean(t, moves(says, stray, chunk{"fdAT", secret(99)}, frame, idat, chunk{"fdAT", secret(99)}, stray, frame, fdat, fdat, stray, chunk{"tEXt", secret(9)})))
}

func TestAPNGCutShortEndsWhereItDoes(t *testing.T) {
	picture := pngWith(drawnPNG(t), chunk{"tEXt", []byte("Author\x00Secret")})
	at := bytes.Index(picture, []byte("IDAT"))
	out := mustClean(t, picture[:at+40])
	noneOf(t, out, "Secret")
	require.True(t, bytes.HasSuffix(out, picture[at-4:at+40]))

	refused(t, picture[:at-4], "nothing drawn yet")
}

func TestAPNGThatCantBeFollowedIsRefused(t *testing.T) {
	picture := drawnPNG(t)
	refused(t, pngWith(picture, chunk{"SECR", []byte("Secret")}), "a chunk that has to be known")
	few := drawnPNGOf(t, image.NewPaletted(image.Rect(0, 0, 9, 9), color.Palette{color.Black, color.White}))
	require.Equal(t, few, mustClean(t, few))
	refused(t, pngWith(few, chunk{"PLTE", []byte("Secr")}), "colors that aren't in threes")
	refused(t, pngWith(picture, chunk{"IHDR", picture[16:29]}), "a second header")
	refused(t, pngWith(picture, chunk{"te\x00t", nil}), "no name for a chunk")
	refused(t, append(append([]byte{}, picture[:8]...), picture[33:]...), "no header")
	refused(t, append(append([]byte{}, picture[:33]...), pngChunk("IEND", nil)...), "no picture")
	refused(t, append(append([]byte{}, picture[:33]...), "\xFF\xFF\xFF\xFFtEXt"...), "a length that can't be")

	broken := bytes.Clone(picture)
	broken[17]++
	refused(t, broken, "a header its checksum isn't of")

	// Nobody uses a chunk whose checksum is wrong.
	broken = pngWith(picture, chunk{"gAMA", []byte{0, 0, 1, 1}})
	broken[44]++
	require.Equal(t, picture, mustClean(t, broken))
}

func pngOf(all ...chunk) []byte {
	out := []byte(pngSignature)
	for _, one := range all {
		out = append(out, pngChunk(one.kind, one.data)...)
	}

	return out
}

// ---- GIF ----

func TestAGIFLosesWhatIsNotThePicture(t *testing.T) {
	moving := sample(t, "anim.gif")
	allOf(t, moving, "Secret")

	out := mustClean(t, moving)
	noneOf(t, out, "Secret", "XMP")
	require.EqualValues(t, gifEnd, out[len(out)-1])

	was, err := gif.DecodeAll(bytes.NewReader(moving))
	require.NoError(t, err)
	is, err := gif.DecodeAll(bytes.NewReader(out))
	require.NoError(t, err)
	require.Greater(t, len(is.Image), 1)
	require.Equal(t, was, is, "frames, timing, colors and how often it plays")
	require.Equal(t, out, mustClean(t, out))
}

func TestWhatElseAGIFCanCarryGoes(t *testing.T) {
	into := &bytes.Buffer{}
	frame := image.NewPaletted(image.Rect(0, 0, 9, 9), color.Palette{color.Black, color.White})
	require.NoError(t, gif.EncodeAll(into, &gif.GIF{
		Image: []*image.Paletted{frame, frame}, Delay: []int{3, 4}, LoopCount: 7, Disposal: []byte{1, 2},
	}))
	picture := into.Bytes()
	at := bytes.Index(picture, []byte("\x21\xFF\x0BNETSCAPE2.0"))
	require.Positive(t, at)

	carried := "\x21\xFE\x06Secret\x00" + // a comment
		"\x21\x01\x0C" + strings.Repeat("\x00", 12) + "\x06Secret\x00" + // plain text
		"\x21\xFF\x0BXMP DataXMP\x06Secret\x00" +
		"\x21\xFF\x0BICCRGBG1012\x06Secret\x00" +
		"\x21\x77\x06Secret\x00"
	with := string(picture[:at]) + carried + string(picture[at:]) + "SecretBehind"
	require.Equal(t, picture, mustClean(t, []byte(with)))

	// The loop block and the timing hold what they are for and no more.
	loops := "\x21\xFF\x0BNETSCAPE2.0\x03\x01\x07\x00\x00"
	fat := strings.Replace(with, loops, "\x21\xFF\x0BANIMEXTS1.0\x05\x02SecS\x09\x01\x07\x00Secret\x03\x01\x09\x09\x00", 1)
	timing := string(picture[bytes.Index(picture, []byte("\x21\xF9\x04")):][:8])
	fat = strings.Replace(fat, timing, "\x21\xF9\x0A"+timing[3:7]+"Secret\x06Secret\x00", 1)
	require.NotEqual(t, with, fat)
	require.Equal(t, picture, mustClean(t, []byte(fat)))
}

func TestAGIFKeepsOneTimingForAFrame(t *testing.T) {
	begin, frame := "GIF89a\x01\x00\x01\x00\x00\x00\x00", "\x2C\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02\x01\x01\x00"
	loops := "\x21\xFF\x0BNETSCAPE2.0\x03\x01\x07\x00\x00"
	others := strings.Replace(loops, "\x07", "\x02", 1)
	timing, stray := "\x21\xF9\x04\x05\x09\x00\x01\x00", "\x21\xF9\x04Secr\x00"
	require.Equal(t, begin+loops+timing+frame+frame+timing+frame+";",
		string(mustClean(t, []byte(begin+stray+others+stray+timing+frame+loops+frame+strings.Replace(timing, "\x05", "\xE5", 1)+frame+stray+stray+";"))))
}

func TestAGIFHasNothingInItsSpareBits(t *testing.T) {
	begin, codes := "GIF89a\x01\x00\x01\x00\x00\x00\x00", "\x02\x01\x01\x00"
	frame := func(packed byte, colors string) string {
		return "\x2C\x00\x00\x00\x00\x01\x00\x01\x00" + string([]byte{packed}) + colors + codes
	}
	timing := func(packed, clear byte) string { return "\x21\xF9\x04" + string([]byte{packed, 9, 0, clear}) + "\x00" }
	require.Equal(t, begin+timing(4, 0)+frame(0x40, "")+timing(5, 1)+frame(0xE0, "sixsix")+";",
		string(mustClean(t, []byte(begin+timing(4, 'S')+frame(0x7F, "")+timing(5, 1)+frame(0xF8, "sixsix")+";"))))
}

func TestAGIFCutShortEndsWhereItDoes(t *testing.T) {
	moving := sample(t, "anim.gif")
	whole := mustClean(t, moving)
	for at := 0; at < len(moving); at += 7 {
		out, err := clean(moving[:at])
		if err != nil {
			require.ErrorIs(t, err, ErrNotFollowed)
			continue
		}
		noneOf(t, out, "Secret")
		require.True(t, bytes.HasPrefix(whole, bytes.TrimSuffix(out, []byte{gifEnd})), "cut at %d", at)
	}

	// Something that is no block, where the programs that show it stop.
	at := bytes.LastIndexByte(whole, gifEnd)
	require.Equal(t, whole, mustClean(t, append(append([]byte{}, whole[:at]...), "\x00Secret"...)))
	refused(t, []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;"), "no picture")
	refused(t, []byte("GIF90a\x01\x00\x01\x00\x00\x00\x00;"), "no GIF")
}

// ---- WebP ----

func riffChunks(t testing.TB, data []byte) (found []chunk) {
	t.Helper()
	for len(data) > 0 {
		length := int(binary.LittleEndian.Uint32(data[4:]))
		found = append(found, chunk{string(data[:4]), data[8 : 8+length]})
		if length&1 == 1 {
			require.Zero(t, data[8+length])
			length++
		}
		data = data[8+length:]
	}

	return found
}

func webpChunks(t testing.TB, picture []byte) []chunk {
	t.Helper()
	require.EqualValues(t, len(picture)-8, binary.LittleEndian.Uint32(picture[4:]))

	return riffChunks(t, picture[12:])
}

func riff(all ...chunk) []byte {
	out := []byte{}
	for _, one := range all {
		out = append(out, one.kind...)
		out = binary.LittleEndian.AppendUint32(out, uint32(len(one.data))) //nolint:gosec // a test's
		out = append(append(out, one.data...), make([]byte, len(one.data)&1)...)
	}

	return out
}

func webpOf(all ...chunk) []byte {
	body := riff(all...)
	out := binary.LittleEndian.AppendUint32([]byte("RIFF"), uint32(len(body)+4)) //nolint:gosec // a test's

	return append(append(out, "WEBP"...), body...)
}

func TestAWebPLosesWhatIsNotThePicture(t *testing.T) {
	photo := sample(t, "photo.webp")
	allOf(t, photo, "Secret", "EXIF", "XMP ")

	out := mustClean(t, photo)
	noneOf(t, out, "Secret", "XMP ")
	all := webpChunks(t, out)
	t.Log(kinds(webpChunks(t, photo)), "→", kinds(all))
	require.Zero(t, all[0].data[0]&0x04, "it says there is no XMP")
	require.Equal(t, orientationOnly(3), all[len(all)-1].data)
	require.NotZero(t, all[0].data[0]&webpExif)

	sameStill(t, photo, out)
	require.Equal(t, out, mustClean(t, out))
}

func TestAnAnimatedWebPStaysAnimated(t *testing.T) {
	moving := sample(t, "anim.webp")
	out := mustClean(t, moving)
	noneOf(t, out, "Secret", "EXIF", "XMP ")
	all := webpChunks(t, out)
	require.NotZero(t, all[0].data[0]&webpAnimation)

	frames := webpChunks(t, moving)
	moves := []chunk{}
	for _, one := range frames {
		if one.kind == "ANIM" || one.kind == "ANMF" {
			moves = append(moves, one)
		}
	}
	require.Greater(t, len(moves), 2)
	require.Equal(t, moves, all[1:], "how it plays, and its frames")

	// Something in a frame, beside the picture. Its length comes before it.
	for i, one := range frames {
		if one.kind == "ANMF" {
			inner := riffChunks(t, one.data[16:])
			inner = append(append([]chunk{{"secr", []byte("Secret!")}}, inner...), chunk{"EXIF", []byte("Secret")}, inner[0])
			frames[i].data = append(append([]byte{}, one.data[:16]...), riff(inner...)...)
		}
	}
	require.Equal(t, out, mustClean(t, append(webpOf(frames...), "SecretBehind"...)))
}

func TestWhatElseAWebPCanCarryGoes(t *testing.T) {
	still := webpChunks(t, mustClean(t, sample(t, "photo.webp")))
	i := 0
	for still[i].kind != "VP8 " && still[i].kind != "VP8L" {
		i++
	}
	picture := chunk{"VP8 ", still[i].data}

	// Without the extended header the picture is all there is.
	require.Equal(t, webpOf(picture), mustClean(t, webpOf(picture, chunk{"EXIF", []byte("Secret")})))

	head := chunk{"VP8X", bytes.Clone(still[0].data)}
	head.data[0], head.data[1], head.data[2], head.data[3] = 0xFF&^webpAnimation, 'S', 'S', 'S'
	alpha := chunk{"ALPH", []byte{0, 1, 2}}
	exif := chunk{"EXIF", append([]byte("Exif\x00\x00"), append(orientationOnly(3), "Secret"...)...)}
	with := webpOf(head, chunk{"ICCP", []byte("Secret")}, chunk{"what", []byte("Secret!")}, alpha, picture,
		chunk{"XMP ", []byte("Secret")}, exif, exif, picture, chunk{"VP8X", head.data}, chunk{"ANMF", []byte("Secret")})

	clean := chunk{"VP8X", append([]byte{webpAlpha | webpExif, 0, 0, 0}, head.data[4:]...)}
	require.Equal(t, webpOf(clean, alpha, picture, chunk{"EXIF", orientationOnly(3)}), mustClean(t, with))

	// The last chunk can break off, or do without the byte that makes it even.
	odd := webpOf(head, picture, chunk{"XMP ", []byte("Secret!")})
	clean.data[0] = webpAlpha
	require.Equal(t, webpOf(clean, picture), mustClean(t, odd[:len(odd)-1]))
	require.Equal(t, webpOf(clean, picture), mustClean(t, odd[:len(odd)-5]))
	require.Equal(t, webpOf(clean, picture), mustClean(t, odd[:len(odd)-12]))
}

func TestAWebPKeepsAChunkWhereProgramsLookForIt(t *testing.T) {
	still := webpChunks(t, mustClean(t, sample(t, "photo.webp")))
	picture := chunk{"VP8 ", still[1].data}
	head := func(flags byte) chunk { return chunk{"VP8X", append([]byte{flags, 0, 0, 0}, still[0].data[4:]...)} }
	secret := chunk{"ALPH", []byte("Secret")}
	anim, alpha := chunk{"ANIM", []byte("Secret")}, chunk{"ALPH", []byte{0, 1, 2, 3}}

	require.Equal(t, webpOf(head(0), picture), mustClean(t, webpOf(head(0), secret, anim, picture, secret)), "nothing is transparent")
	require.Equal(t, webpOf(head(webpAlpha), alpha, picture), mustClean(t, webpOf(head(webpAlpha), alpha, secret, picture, secret)))
	lossless := chunk{"VP8L", picture.data}
	require.Equal(t, webpOf(head(webpAlpha), lossless), mustClean(t, webpOf(head(webpAlpha), lossless, alpha)))
	refused(t, webpOf(head(webpAlpha), alpha, lossless), "it has its transparency within")

	place := func(all ...chunk) chunk { return chunk{"ANMF", append(make([]byte, 16), riff(all...)...)} }
	plays := chunk{"ANIM", make([]byte, 6)}
	refused(t, webpOf(head(webpAnimation), place(picture)), "it doesn't say how it plays")
	refused(t, webpOf(head(webpAnimation), chunk{"ANIM", make([]byte, 4)}, place(picture)), "nor there")
	refused(t, webpOf(head(webpAnimation), place(picture), plays), "nor in time")
	for _, more := range []string{"Secret", "Secret!"} {
		require.Equal(t, webpOf(head(webpAnimation), plays, place(picture)),
			mustClean(t, webpOf(head(webpAnimation), chunk{"ANIM", append(make([]byte, 6), more...)}, place(picture))), "as much as programs read")
	}
	spare := place(picture)
	spare.data[15] = 0xFE
	of := place(picture)
	of.data[15] = 2
	require.Equal(t, webpOf(head(webpAnimation), plays, of), mustClean(t, webpOf(head(webpAnimation), plays, spare)))

	// Where the file doesn't say that it has EXIF, not every program looks.
	turned := chunk{"EXIF", orientationOnly(3)}
	require.Equal(t, webpOf(head(0), picture, turned), mustClean(t, webpOf(head(0), picture, turned)))
	require.Equal(t, webpOf(head(webpExif), picture, turned), mustClean(t, webpOf(head(webpExif), picture, turned)))
	require.Equal(t, webpOf(head(0), picture), mustClean(t, webpOf(head(webpExif), picture)))

	require.Equal(t, webpOf(head(webpAnimation), plays, place(picture), place(picture)),
		mustClean(t, webpOf(head(webpAnimation), secret, picture, plays, anim, place(picture, secret), secret, place(picture), anim)))
	// A frame's transparency is used whatever the file says, so it says so.
	require.Equal(t, webpOf(head(webpAnimation|webpAlpha), plays, place(alpha, picture)),
		mustClean(t, webpOf(head(webpAnimation), plays, place(alpha, secret, picture))))
	refused(t, webpOf(head(webpAnimation), plays, picture), "an animation without a frame")
	refused(t, webpOf(head(webpAnimation|webpAlpha), plays, place(alpha, lossless)), "it has its transparency within")
}

func TestAWebPThatCantBeFollowedIsRefused(t *testing.T) {
	photo := mustClean(t, sample(t, "photo.webp"))
	all := webpChunks(t, photo)
	refused(t, photo[:60], "half a picture")
	refused(t, webpOf(all[0]), "no picture")
	refused(t, webpOf(chunk{"EXIF", nil}, all[0]), "something else first")
	refused(t, webpOf(chunk{"VP8X", make([]byte, 11)}, all[1]), "a header of another length")

	moving := webpChunks(t, mustClean(t, sample(t, "anim.webp")))
	frame := moving[2].data
	refused(t, webpOf(moving[0], moving[1], chunk{"ANMF", frame[:16]}), "a frame of nothing")
	refused(t, webpOf(moving[0], moving[1], chunk{"ANMF", frame[:10]}), "less than a frame")
	refused(t, webpOf(moving[0], moving[1], chunk{"ANMF", frame[:len(frame)-9]}), "a frame longer than itself")
}

// ---- Color profiles ----

// profileOf is a profile of version with tags, and with more behind each
// element that nobody would look for.
func profileOf(version byte, tags ...chunk) []byte {
	head := make([]byte, 128)
	copy(head[4:], "appl")
	head[8] = version
	copy(head[12:], "mntrRGB XYZ \x07\xEA\x00\x0C\x00\x1D\x00\x0E\x00\x31\x00\x0EacspAPPL")
	copy(head[48:], "SecrSecrSecrSecr")
	copy(head[68:], "\x00\x00\xF6\xD6\x00\x01\x00\x00\x00\x00\xD3\x2D")
	copy(head[80:], "SecretSecretSecret")

	table := binary.BigEndian.AppendUint32(nil, uint32(len(tags))) //nolint:gosec // a test's
	data := []byte{}
	for _, one := range tags {
		table = append(table, one.kind...)
		table = binary.BigEndian.AppendUint32(table, uint32(132+12*len(tags)+len(data))) //nolint:gosec // a test's
		table = binary.BigEndian.AppendUint32(table, uint32(len(one.data)))              //nolint:gosec // a test's
		data = append(append(data, one.data...), make([]byte, -len(one.data)&3)...)
	}
	profile := append(append(head, table...), data...)
	binary.BigEndian.PutUint32(profile, uint32(len(profile))) //nolint:gosec // a test's

	return profile
}

// cleaned is profile cleaned for a picture of any colors.
func cleaned(profile []byte) []byte { return cleanProfile(profile, "GRAY", "RGB ", "CMYK") }

// screen is a profile with more, and behind it what it can't do without.
func screen(version byte, more ...chunk) []byte {
	for _, name := range []string{"rXYZ", "gXYZ", "bXYZ"} {
		more = append(more, chunk{name, []byte("XYZ \x00\x00\x00\x00" + strings.Repeat(name[:1], 12))})
	}
	for _, name := range []string{"rTRC", "gTRC", "bTRC"} {
		more = append(more, chunk{name, []byte("curv\x00\x00\x00\x00\x00\x00\x00\x00")})
	}

	return profileOf(version, more...)
}

// press is a profile of a printing press, with a table from its four colors, or
// with more in place of it.
func press(more ...chunk) []byte {
	profile := profileOf(2, append(more, chunk{"A2B0", simpleTable(4, 3)})...)
	copy(profile[12:], "prtrCMYKLab ")

	return profile
}

func simpleTable(in, out int) []byte {
	cells := out
	for range in {
		cells *= 2
	}
	table := []byte{'m', 'f', 't', '1', 0, 0, 0, 0, byte(in), byte(out), 2, 0} //nolint:gosec // a test's

	return append(append(table, make([]byte, 36)...), bytes.Repeat([]byte{9}, 256*in+cells+256*out)...)
}

func tagsOf(t testing.TB, profile []byte) map[string][]byte {
	t.Helper()
	require.EqualValues(t, len(profile), binary.BigEndian.Uint32(profile))
	tags := map[string][]byte{}
	for i := range int(binary.BigEndian.Uint32(profile[128:])) {
		entry := profile[132+12*i:]
		at, long := binary.BigEndian.Uint32(entry[4:]), binary.BigEndian.Uint32(entry[8:])
		require.Zero(t, at%4)
		tags[string(entry[:4])] = profile[at : at+long]
	}

	return tags
}

func monitor(version byte) []byte {
	xyz := func(x string) []byte { return []byte("XYZ \x00\x00\x00\x00" + strings.Repeat(x, 12)) }

	return profileOf(version,
		chunk{"desc", []byte("desc\x00\x00\x00\x00\x00\x00\x00\x07Secret\x00")},
		chunk{"cprt", []byte("text\x00\x00\x00\x00Secret")},
		chunk{"dmnd", []byte("desc\x00\x00\x00\x00\x00\x00\x00\x07Secret\x00")},
		chunk{"mmod", []byte("mmod\x00\x00\x00\x00SecretSerialNumber")},
		chunk{"vcgt", []byte("vcgtSecret")},
		chunk{"meta", []byte("dictSecret")},
		chunk{"rXYZ", xyz("r")}, chunk{"gXYZ", xyz("g")}, chunk{"bXYZ", xyz("b")},
		chunk{"wtpt", append(xyz("w"), "Secret"...)},
		chunk{"rTRC", []byte("curv\x00\x00\x00\x00\x00\x00\x00\x01\x02\x33Secret")},
		chunk{"gTRC", []byte("para\x00\x00\x00\x00\x00\x01\x00\x00" + "gammaaaabbbbSecret")},
		chunk{"bTRC", []byte("curvSecr\x00\x00\x00\x02\x00\x00\xFF\xFFSecret")},
	)
}

func TestAProfileKeepsItsColorsAndNotWhoseItIs(t *testing.T) {
	for _, version := range []byte{2, 4} {
		was := monitor(version)
		is := cleaned(was)
		require.NotNil(t, is)
		noneOf(t, is, "Secret", "Secr", "appl", "APPL", "mmod", "vcgt", "\x07\xEA")

		before, after := tagsOf(t, was), tagsOf(t, is)
		require.Len(t, after, 9)
		for _, name := range []string{"rXYZ", "gXYZ", "bXYZ"} {
			require.Equal(t, before[name], after[name])
		}
		require.Equal(t, before["wtpt"][:20], after["wtpt"])
		require.Equal(t, before["rTRC"][:14], after["rTRC"])
		require.Equal(t, before["gTRC"][:24], after["gTRC"])
		require.Equal(t, "curv\x00\x00\x00\x00\x00\x00\x00\x02\x00\x00\xFF\xFF", string(after["bTRC"]))
		require.Equal(t, was[8:24], is[8:24])
		require.Equal(t, is, cleaned(is), "nothing is left to clean")
	}
}

func TestAProfilesStepsAreTakenApart(t *testing.T) {
	number := func(at int) string { return string(binary.BigEndian.AppendUint32(nil, uint32(at))) } //nolint:gosec // a test's
	gamma := "para\x00\x00\x00\x00\x00\x00\x00\x00\x00\x02\x00\x00"
	curve := "curv\x00\x00\x00\x00\x00\x00\x00\x01\x02\x00"
	matrix := strings.Repeat("\x00\x01\x00\x00", 12)
	table := "\x02\x02\x02\x03" + strings.Repeat("\x00", 12) + "\x01\x00\x00\x00" + strings.Repeat("\x07", 2*2*2*3*3)
	pad := "\x00\x00"
	three, four := gamma+curve+pad+gamma, strings.Repeat(curve+pad, 4)
	const head = "mAB \x00\x00\x00\x00\x04\x03\x00\x00" // four colors to three
	steps := func(gap string) string {
		parts, places := "", ""
		for _, one := range []string{three, matrix, three, table, four} {
			places += number(32 + len(parts) + len(gap))
			parts += gap + one
		}

		return head + places + parts
	}

	// With something in every gap, and in every place that is for later.
	lean, planted := steps(""), steps("SecretSecret")
	for _, one := range [][2]string{
		{"\x04\x03\x00\x00", "\x04\x03Se"}, {"\x02\x02\x02\x03\x00\x00", "\x02\x02\x02\x03Se"}, {"\x01\x00\x00\x00\x07", "\x01Sec\x07"},
		{"curv\x00\x00\x00\x00", "curvSecr"}, {"para\x00\x00\x00\x00\x00\x00\x00\x00", "paraSecr\x00\x00Se"},
	} {
		require.Contains(t, planted, one[0])
		planted = strings.ReplaceAll(planted, one[0], one[1])
	}
	is := cleaned(press(chunk{"A2B0", []byte(planted + "Secret")}))
	require.NotNil(t, is)
	require.Equal(t, lean, string(tagsOf(t, is)["A2B0"]))
	require.Equal(t, is, cleaned(is))

	// Rows that are the same, or the beginning of the same, stay so.
	shared := head + number(44) + number(0) + number(44) + number(44+len(four)) + number(44) + "SecretSecret" + four + table + "Secret"
	is = cleaned(press(chunk{"A2B0", []byte(shared)}))
	require.NotNil(t, is)
	require.Equal(t, head+number(32)+number(0)+number(32)+number(32+len(four))+number(32)+four+table, string(tagsOf(t, is)["A2B0"]))
	require.Equal(t, is, cleaned(is))

	for why, element := range map[string]string{
		"nothing in it":            head + strings.Repeat("\x00", 20) + "Secret",
		"no colors":                strings.Replace(lean, "\x04\x03", "\x00\x03", 1),
		"more colors than can be":  strings.Replace(lean, "\x04\x03", "\x40\x03", 1),
		"other colors":             strings.Replace(lean, "\x04\x03", "\x03\x03", 1),
		"a curve that isn't there": strings.Replace(lean, "para", "Secr", 1),
		"a table longer than it":   strings.Replace(lean, "\x02\x02\x02\x03", "\xFF\xFF\xFF\xFF", 1),
		"a table of no places":     strings.Replace(lean, "\x02\x02\x02\x03", "\x02\x02\x00\x03", 1),
		"numbers of three bytes":   strings.Replace(lean, "\x01\x00\x00\x00\x07", "\x03\x00\x00\x00\x07", 1),
		"a step behind the end":    head + number(4000) + lean[16:],
		"a step in its own head":   head + number(8) + lean[16:],
		"cut short":                lean[:len(lean)-4],
	} {
		require.Nil(t, cleaned(press(chunk{"A2B0", []byte(element)})), why)
	}
}

func TestAProfileIsForThePicturesColors(t *testing.T) {
	gray := profileOf(2, chunk{"kTRC", []byte("curv\x00\x00\x00\x00\x00\x00\x00\x00")})
	copy(gray[16:], "GRAY")
	profiles := map[string][]byte{"RGB ": screen(4), "GRAY": gray, "CMYK": press()}
	for space, profile := range profiles {
		for _, other := range []string{"RGB ", "GRAY", "CMYK"} {
			require.Equal(t, space == other, cleanProfile(profile, other) != nil, "%s in %s", space, other)
		}
	}

	frame := func(parts byte) []byte {
		header, scan := []byte{8, 0, 8, 0, 8, parts}, []byte{parts}
		for i := range parts {
			header, scan = append(header, i, 0x11, 0), append(scan, i, 0)
		}

		return joined(jpegPart(0xC0, header...), jpegPart(jpegSOS, append(scan, 0, 63, 0)...), []byte{1, 0xFF, jpegEOI})
	}
	for kind, takes := range map[string]string{"\x01": "GRAY RGB ", "\x03": "RGB ", "\x04": "CMYK"} {
		for space, profile := range profiles {
			out := mustClean(t, jpegWith(frame(kind[0]), "", segment{jpegAPP2, append([]byte("ICC_PROFILE\x00\x01\x01"), profile...)}))
			require.Equal(t, strings.Contains(takes, space), bytes.Contains(out, jpegProfile), "%s in a JPEG of %d", space, kind[0])
		}
	}
	for picture, takes := range map[string]string{
		string(drawnPNG(t)): "RGB ", string(drawnPNGOf(t, image.NewGray(image.Rect(0, 0, 9, 9)))): "GRAY RGB ",
		string(drawnPNGOf(t, image.NewPaletted(image.Rect(0, 0, 9, 9), color.Palette{color.Black, color.White}))): "RGB ",
	} {
		for space, profile := range profiles {
			out := mustClean(t, pngWith([]byte(picture), chunk{"iCCP", packedProfile(profile)}))
			require.Equal(t, strings.Contains(takes, space), strings.Contains(kinds(chunks(t, out)), "iCCP"), "%s in a PNG for %s", space, takes)
		}
	}
	still := webpChunks(t, mustClean(t, sample(t, "photo.webp")))
	still[0].data[0] = webpProfile
	for space, profile := range profiles {
		out := mustClean(t, webpOf(still[0], chunk{"ICCP", profile}, still[1]))
		require.Equal(t, space == "RGB ", bytes.Contains(out, []byte("ICCP")), "%s in a WebP", space)
	}
}

func TestAProfileKeepsWhatIsReadOfIt(t *testing.T) {
	names := func(profile []byte) string {
		is := cleaned(profile)
		require.NotNil(t, is)
		require.Equal(t, is, cleaned(is))
		found := []string{}
		for name := range tagsOf(t, is) {
			found = append(found, name)
		}
		slices.Sort(found)

		return strings.Join(found, " ")
	}
	to, back := simpleTable(4, 3), simpleTable(3, 4)
	require.Equal(t, "A2B0 A2B1 A2B2 B2A0 cprt desc", names(press(chunk{"A2B0", to}, chunk{"A2B1", to}, chunk{"A2B2", to},
		chunk{"B2A0", back}, chunk{"B2A1", back}, chunk{"B2A2", back}, chunk{"gamt", back})))
	three := simpleTable(3, 3)
	require.Equal(t, "A2B0 bTRC bXYZ cprt desc gTRC gXYZ rTRC rXYZ", names(screen(2, chunk{"A2B0", three}, chunk{"B2A0", three}, chunk{"B2A1", three},
		chunk{"kTRC", []byte("curv\x00\x00\x00\x00\x00\x00\x00\x00")}, chunk{"gamt", []byte("Secret Secret")}, chunk{"lumi", []byte("Secret Secret")})))

	// Of its header, what it is for and what it is a version of.
	version := screen(4)
	copy(version[9:], "\x30SS")
	for said, is := range map[uint32]uint32{0: 0, 1: 1, 3: 3, 4: 0, 0x53530001: 0} {
		binary.BigEndian.PutUint32(version[64:], said)
		out := cleaned(version)
		require.Equal(t, []byte{4, 0x30, 0, 0}, out[8:12])
		require.Equal(t, is, binary.BigEndian.Uint32(out[64:]))
	}

	// Programs take none with a broken way back, even if they don't go there.
	require.Nil(t, cleaned(screen(2, chunk{"B2A1", three[:99]})))
	require.Nil(t, cleaned(press(chunk{"B2A0", to})))
	gray := profileOf(2, chunk{"kTRC", []byte("curv\x00\x00\x00\x00\x00\x00\x00\x00")}, chunk{"B2A0", simpleTable(3, 1)})
	copy(gray[16:], "GRAY")
	require.Nil(t, cleaned(gray))
}

func TestAProfileThatIsNoneIsLeftOut(t *testing.T) {
	good := monitor(2)
	require.Nil(t, cleaned(nil))
	require.Nil(t, cleaned(good[:130]))
	require.Nil(t, cleaned(good[:len(good)-1]))
	require.Nil(t, cleaned(profileOf(2)))
	require.Nil(t, cleaned(profileOf(2, chunk{"kTRC", []byte("curv\x00\x00\x00\x00\x00\x00\x00\x00")})), "no colors, but for gray")
	half := profileOf(2, chunk{"rXYZ", []byte("XYZ \x00\x00\x00\x00Secret Secret")}, chunk{"rTRC", []byte("curv\x00\x00\x00\x00\x00\x00\x00\x00")})
	require.Nil(t, cleaned(half), "a third of its colors")
	other := bytes.Clone(good)
	copy(other[20:], "Luv ")
	require.Nil(t, cleaned(other))

	link := bytes.Clone(good)
	copy(link[12:], "link")
	require.Nil(t, cleaned(link))

	for name, element := range map[string]string{
		"rTRC": "curv\x00\x00\x00\x00\x7F\xFF\xFF\xFF\x00\x00\x00\x00",
		"gTRC": "para\x00\x00\x00\x00\x00\x09\x00\x00aaaabbbbccccddddeeee",
		"rXYZ": "text\x00\x00\x00\x00Secret secret secret",
		"wtpt": "XYZ \x00\x00\x00\x00shortone",
		"A2B0": "mft2\x00\x00\x00\x00\xFF\xFF\xFF\x00" + strings.Repeat("\xFF", 40),
		"A2B1": "mft1\x00\x00\x00\x00\x03\x03\x02\x00",
		"A2B2": "mft1\x00\x00\x00\x00\x03\x03\x00\x00" + strings.Repeat("Secret", 300), // no places
		"B2A0": "mft1\x00\x00\x00\x00\x00\x00\x03\x00" + strings.Repeat("\x00", 40),    // no colors
		"B2A1": "mft2\x00\x00\x00\x00\x03\x03\x02\x00" + strings.Repeat("\x00", 90),    // curves of nothing
	} {
		require.Nil(t, cleaned(screen(2, chunk{name, []byte(element)})), name)
	}

	// Nor do programs take one that is for another light, or whose table of what
	// is in it leads nowhere.
	other = bytes.Clone(good)
	other[70] = 0xF3
	require.Nil(t, cleaned(other))
	other = bytes.Clone(good)
	other[71], other[79] = 0, 0xFF
	require.Equal(t, cleaned(good), cleaned(other), "a little off is none")
	lost := screen(2, chunk{"what", []byte("Secret")})
	require.NotNil(t, cleaned(lost))
	lost[132+5] = 9
	require.Nil(t, cleaned(lost))

	// Many names for the same large piece, each a byte further on.
	names := []string{"A2B0", "A2B1", "A2B2", "B2A0", "B2A1", "B2A2"}
	all := []chunk{}
	for _, name := range names {
		all = append(all, chunk{name, nil})
	}
	much := screen(2, append(all, chunk{"none", bytes.Repeat([]byte("mft2"), 1000)})...)
	begins := bytes.Index(much, []byte("mft2mft2"))
	for i := range names {
		binary.BigEndian.PutUint32(much[132+12*i+4:], uint32(begins+4*i)) //nolint:gosec // a test's
		binary.BigEndian.PutUint32(much[132+12*i+8:], 3000)
	}
	require.Nil(t, cleaned(much))
}

func TestCurvesThatAreTheSameStaySo(t *testing.T) {
	curve := append([]byte("curv\x00\x00\x00\x00\x00\x00\x04\x00"), make([]byte, 2048)...)
	profile := screen(2, chunk{"rTRC", curve}, chunk{"gTRC", nil}, chunk{"bTRC", nil})
	copy(profile[132+12+4:132+12+12], profile[132+4:132+12])
	copy(profile[132+24+4:132+24+12], profile[132+4:132+12])

	is := cleaned(profile)
	require.NotNil(t, is)
	require.Less(t, len(is), 2048+600)
	tags := tagsOf(t, is)
	require.Equal(t, curve, tags["gTRC"])
	require.Equal(t, curve, tags["bTRC"])
}

func TestEveryKindHasItsProfileCleaned(t *testing.T) {
	was := monitor(4)
	is := cleaned(was)

	// In two segments, the second first.
	half := len(was) / 2
	icc := func(number byte, part []byte) segment {
		return segment{jpegAPP2, append([]byte("ICC_PROFILE\x00"), append([]byte{number, 2}, part...)...)}
	}
	out := mustClean(t, jpegWith(drawnJPEG(t), "", icc(2, was[half:]), icc(1, was[:half])))
	all, _ := segments(t, out)
	require.Equal(t, "ICC_PROFILE\x00\x01\x01"+string(is), string(only(t, all, jpegAPP2)))
	require.Less(t, bytes.Index(out, jpegProfile), bytes.Index(out, []byte{0xFF, jpegSOF0}), "before the frame")
	for why, parts := range map[string][]segment{
		"a part is missing":     {icc(1, was)},
		"a part is there twice": {icc(1, was[:half]), icc(1, was[:half]), icc(2, was[half:])},
		"a part of no number":   {icc(0, was), icc(1, was), icc(2, was)},
	} {
		out = mustClean(t, jpegWith(drawnJPEG(t), "", parts...))
		all, _ = segments(t, out)
		require.Nil(t, only(t, all, jpegAPP2), why)
	}

	// Programs take the first that is whole.
	second := bytes.Clone(was)
	second[67]++
	for _, behind := range [][]segment{
		{icc(1, was[:half]), icc(2, was[half:])},
		{icc(1, second[:half]), icc(2, second[half:])},
		{{jpegAPP2, append([]byte("ICC_PROFILE\x00\x01\x01"), second...)}},
	} {
		out = mustClean(t, jpegWith(drawnJPEG(t), "", append([]segment{icc(1, was[:half]), icc(2, was[half:])}, behind...)...))
		all, _ = segments(t, out)
		require.Equal(t, "ICC_PROFILE\x00\x01\x01"+string(is), string(only(t, all, jpegAPP2)))
	}

	packed := bytes.NewBufferString("Secret profile\x00\x00")
	writer := zlib.NewWriter(packed)
	_, _ = writer.Write(was)
	require.NoError(t, writer.Close())
	found := chunks(t, mustClean(t, pngWith(drawnPNG(t), chunk{"iCCP", packed.Bytes()})))
	require.Equal(t, "IHDR iCCP IDAT IEND", kinds(found))
	require.Equal(t, is, unpackedProfile(found[1].data))
	noneOf(t, found[1].data, "Secret")

	still := webpChunks(t, mustClean(t, sample(t, "photo.webp")))
	head := chunk{"VP8X", bytes.Clone(still[0].data)}
	head.data[0] = webpAlpha
	require.Equal(t, webpOf(head, still[1]), mustClean(t, webpOf(head, chunk{"ICCP", was}, still[1])), "programs use none that it doesn't tell of")
	head.data[0] |= webpProfile
	require.Equal(t, webpOf(head, chunk{"ICCP", is}, still[1]), mustClean(t, webpOf(head, chunk{"ICCP", was}, chunk{"ICCP", was}, still[1])))
	require.Equal(t, webpOf(head, still[1], chunk{"ICCP", is}), mustClean(t, webpOf(head, still[1], chunk{"ICCP", was})), "also behind the picture")
}

func TestALargeProfileGoesInParts(t *testing.T) {
	curve := append([]byte("curv\x00\x00\x00\x00\x00\x01\x00\x00"), make([]byte, 128<<10)...)
	was := screen(2, chunk{"rTRC", curve}, chunk{"gTRC", curve})
	parts := []segment{}
	count := (len(was) + 59999) / 60000
	for i := range count {
		part := was[i*60000 : min(len(was), (i+1)*60000)]
		parts = append(parts, segment{jpegAPP2, append([]byte("ICC_PROFILE\x00"), append([]byte{byte(i + 1), byte(count)}, part...)...)})
	}
	out := mustClean(t, jpegWith(drawnJPEG(t), "", parts...))

	collected := jpegProfileParts{}
	all, _ := segments(t, out)
	for _, one := range all {
		if one.marker == jpegAPP2 {
			collected.take(one.data)
		}
	}
	require.Greater(t, collected.count, 1)
	require.Equal(t, cleaned(was), collected.whole())
}

func TestAPackedProfileThatIsTooLargeIsLeftOut(t *testing.T) {
	packed := bytes.NewBufferString("bomb\x00\x00")
	writer := zlib.NewWriter(packed)
	nothing := make([]byte, 1<<20)
	for range 200 {
		_, _ = writer.Write(nothing)
	}
	require.NoError(t, writer.Close())
	picture := pngWith(drawnPNG(t), chunk{"iCCP", packed.Bytes()})

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	out := mustClean(t, picture)
	runtime.ReadMemStats(&after)
	require.Equal(t, drawnPNG(t), out)
	require.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(40<<20))
}

// ---- Which way up ----

func TestWhichWayUpIsReadFromEitherOrder(t *testing.T) {
	little := "II*\x00\x08\x00\x00\x00\x02\x00" + "\x0F\x01\x02\x00\x04\x00\x00\x00abc\x00" + "\x12\x01\x03\x00\x01\x00\x00\x00\x05\x00\x00\x00"
	require.EqualValues(t, 5, orientationOf([]byte(little)))
	for i := byte(1); i <= 8; i++ {
		require.Equal(t, i, orientationOf(orientationOnly(i)))
	}
	for _, wrong := range []string{
		"", "MM", "MM\x00*\xFF\xFF\xFF\xFF", "MM\x00*\x00\x00\x00\x08", little[:30], "XX" + little[2:],
		strings.Replace(little, "\x05\x00\x00\x00", "\x09\x00\x00\x00", 1), strings.Replace(little, "\x12\x01\x03", "\x12\x01\x04", 1),
	} {
		require.EqualValues(t, upright, orientationOf([]byte(wrong)), "%q", wrong)
	}
}

// ---- All of them ----

var samples = []string{"photo.jpg", "photo.png", "anim.png", "anim.gif", "photo.webp", "anim.webp"}

// told is a source that breaks off with an error of its own.
func TestABrokenConnectionIsNoEnd(t *testing.T) {
	lost := errors.New("lost")
	for _, name := range samples {
		picture := sample(t, name)
		whole := mustClean(t, picture)
		for _, end := range []error{lost, io.ErrUnexpectedEOF} {
			for at := 0; at < len(picture); at += 11 {
				into := &kept{}
				_, err := Clean(into, io.MultiReader(bytes.NewReader(picture[:at]), iotest.ErrReader(end)), kindOf(picture))
				if err == nil {
					require.Equal(t, whole, into.data, "%s cut at %d: it had come to its end", name, at)
					continue
				}
				if !errors.Is(err, end) {
					require.ErrorIs(t, err, ErrNotFollowed)
					require.Less(t, at, 40, "%s cut at %d", name, at)
				}
			}
		}
	}
}

func TestADiskThatIsFullIsTold(t *testing.T) {
	for _, name := range samples {
		picture := sample(t, name)
		_, err := Clean(fullDisk{}, bytes.NewReader(picture), kindOf(picture))
		require.ErrorIs(t, err, errFull)
	}
}

type fullDisk struct{}

var errFull = errors.New("full")

func (fullDisk) Write([]byte) (int, error)          { return 0, errFull }
func (fullDisk) WriteAt([]byte, int64) (int, error) { return 0, errFull }

func TestItIsReadInAnyPieces(t *testing.T) {
	for _, name := range samples {
		picture := sample(t, name)
		into := &kept{}
		one, err := Clean(into, iotest.OneByteReader(bytes.NewReader(picture)), kindOf(picture))
		require.NoError(t, err)
		again, err := Clean(&kept{}, iotest.DataErrReader(bytes.NewReader(picture)), kindOf(picture))
		require.NoError(t, err)
		require.Equal(t, one, again)
		require.Equal(t, mustClean(t, picture), into.data)
	}
}

func TestTheSumTellsPicturesApart(t *testing.T) {
	seen := map[[32]byte]string{}
	for _, name := range samples {
		picture := sample(t, name)
		cleaned, err := Clean(&kept{}, bytes.NewReader(picture), kindOf(picture))
		require.NoError(t, err)
		require.Empty(t, seen[cleaned.Sum])
		seen[cleaned.Sum] = name
	}
}

func TestPicturesOfVeryManyPiecesDontTakeLong(t *testing.T) {
	const size = 20 << 20
	frame := webpChunks(t, mustClean(t, sample(t, "anim.webp")))
	head, anim := frame[0], frame[1]
	tiny := chunk{"ANMF", append(make([]byte, 16), riff(chunk{"VP8L", nil}, chunk{"what", nil})...)}

	jpegHead := "\xFF\xD8\xFF\xC0\x00\x0B\x08\x00\x08\x00\x08\x01\x01\x11\x00\xFF\xDA\x00\x08\x01\x01\x00\x00\x3F\x00"
	repeated := func(begin, piece, end string) []byte {
		return []byte(begin + strings.Repeat(piece, (size-len(begin)-len(end))/len(piece)) + end)
	}
	webpHead := string(webpOf(head, anim))
	many := repeated(webpHead, string(riff(tiny)), "")
	binary.LittleEndian.PutUint32(many[4:], uint32(len(many)-8)) //nolint:gosec // a test's

	for name, picture := range map[string][]byte{
		"a JPEG of comments":        repeated("\xFF\xD8", "\xFF\xFE\x00\x02", jpegHead[2:]),
		"a JPEG of scans":           repeated(jpegHead, "\xFF\xDA\x00\x08\x01\x01\x00\x00\x3F\x00", "\xFF\xD9"),
		"a JPEG of stuffed bytes":   repeated(jpegHead, "\xFF\x00", "\xFF\xD9"),
		"a JPEG of fill":            repeated(jpegHead, "\xFF", "\xD9"),
		"a PNG of empty chunks":     repeated(string(drawnPNG(t)[:33]), string(pngChunk("IDAT", nil)), string(pngChunk("IEND", nil))),
		"a PNG of small ones":       repeated(string(drawnPNG(t)[:33]), string(pngChunk("gAMA", make([]byte, 4))), string(pngChunk("IDAT", nil))),
		"a GIF of small blocks":     repeated("GIF89a\x01\x00\x01\x00\x00\x00\x00\x2C\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02", "\x01\x00\x00\x2C\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02", "\x00;"),
		"a GIF of blocks of a byte": repeated("GIF89a\x01\x00\x01\x00\x00\x00\x00\x2C\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02", "\x01\x01", "\x00;"),
		"a GIF of comments":         repeated("GIF89a\x01\x00\x01\x00\x00\x00\x00\x2C\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02\x00", "\x21\xFE\x01S\x00", ";"),
		"a WebP of frames":          many,
		"a PNG of large profiles":   repeated(string(drawnPNG(t)[:33]), string(pngChunk("iCCP", packedProfile(largestProfile(false)))), string(pngChunk("IDAT", nil))),
		"a PNG of small profiles":   repeated(string(drawnPNG(t)[:33]), string(pngChunk("iCCP", packedProfile(screen(2)))), string(pngChunk("IDAT", nil))),
		"a PNG of timings":          repeated(string(drawnPNG(t)[:33])+string(pngChunk("acTL", []byte{0, 0, 0, 1, 0, 0, 0, 0})), string(pngChunk("fcTL", make([]byte, 26))), string(pngChunk("IDAT", nil))),
		"a JPEG of tables":          repeated(jpegHead[:15], string(jpegPart(jpegDHT, make([]byte, 17)...)), jpegHead[15:]),
		"a JPEG of tables in use":   repeated(jpegHead, string(jpegPart(jpegDRI, 0, 1))+jpegHead[15:]+string(jpegPart(jpegDRI, 0, 2))+jpegHead[15:], "\xFF\xD9"),
	} {
		into := io.NewOffsetWriter(scratch(t), 0)
		begun := time.Now()
		cleaned, err := Clean(into, bytes.NewReader(picture), kindOf(picture))
		require.NoError(t, err, name)
		took := time.Since(begun)
		require.LessOrEqual(t, cleaned.Bytes, int64(size)+100, name)
		require.Less(t, took, 20*time.Second, name)
		t.Logf("%-26s %8d bytes kept, %v", name, cleaned.Bytes, took.Round(time.Millisecond))
	}
}

// largestProfile is one as large as can be, of nothing or of something.
func largestProfile(something bool) []byte {
	const numbers = (maxProfile - 1024) / 2
	curve := binary.BigEndian.AppendUint32([]byte("curv\x00\x00\x00\x00"), numbers)
	random := rand.New(rand.NewPCG(3, 5)) //nolint:gosec // a test's
	for range numbers {
		high := byte(0)
		if something {
			high = byte(random.Uint32()) //nolint:gosec // any number will do
		}
		curve = append(curve, high, 0)
	}

	return screen(2, chunk{"rTRC", curve})
}

func TestTheLargestProfileTakesLittle(t *testing.T) {
	was := largestProfile(true)
	require.Greater(t, len(was), maxProfile-1024)
	picture := pngWith(drawnPNG(t), chunk{"iCCP", packedProfile(was)})

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	begun := time.Now()
	out := mustClean(t, picture)
	took := time.Since(begun)
	runtime.ReadMemStats(&after)
	allocated := after.TotalAlloc - before.TotalAlloc
	t.Logf("%v, %d MB", took, allocated>>20)
	require.Equal(t, cleaned(was), unpackedProfile(chunks(t, out)[1].data))
	// Wide enough for the race detector, which takes about 20 times as long and half
	// as much memory again.
	require.Less(t, took, 20*time.Second)
	require.Less(t, allocated, uint64(20*maxProfile))
}

func scratch(t testing.TB) *os.File {
	t.Helper()
	file, err := os.Create(filepath.Join(t.TempDir(), "picture"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = file.Close() })

	return file
}

func TestPicturesWithBytesChangedAreCleanedOrRefused(t *testing.T) {
	random := rand.New(rand.NewPCG(7, 11)) //nolint:gosec // a test's
	for _, name := range samples {
		picture := sample(t, name)
		for range 3000 {
			changed := bytes.Clone(picture)
			for range 1 + random.IntN(4) {
				changed[2+random.IntN(len(changed)-2)] = byte(random.Uint32()) //nolint:gosec // any byte will do
			}
			checkCleaned(t, changed)
		}
	}
}

// checkCleaned is what holds of any bytes: they are refused, or what comes of
// them has nothing more to clean.
func checkCleaned(t testing.TB, picture []byte) {
	t.Helper()
	out, err := clean(picture)
	if err != nil {
		require.ErrorIs(t, err, ErrNotFollowed)
		return
	}
	again, err := clean(out)
	require.NoError(t, err)
	require.True(t, bytes.Equal(out, again), "there was something left to clean")
}

func FuzzClean(f *testing.F) {
	for _, name := range samples {
		f.Add(sample(f, name))
	}
	f.Add(jpegWith(drawnJPEG(f), "", segment{jpegAPP2, append([]byte("ICC_PROFILE\x00\x01\x01"), monitor(4)...)}))
	f.Fuzz(func(t *testing.T, picture []byte) {
		if len(picture) < 4 {
			return
		}
		checkCleaned(t, picture)
	})
}

func FuzzProfile(f *testing.F) {
	f.Add(monitor(2))
	f.Add(monitor(4))
	f.Add(press())
	f.Add(press(chunk{"B2A0", simpleTable(3, 4)}))
	f.Fuzz(func(t *testing.T, profile []byte) {
		out := cleaned(profile)
		if out == nil {
			return
		}
		require.LessOrEqual(t, len(out), len(profile)+1024)
		require.Equal(t, out, cleaned(out))
	})
}
