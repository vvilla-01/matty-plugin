package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/color/palette"
	"image/gif"
	"image/jpeg"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/stretchr/testify/require"
)

// ---- The colour maths ----

func mustColor(t *testing.T, text string) rgb {
	t.Helper()

	c, _, ok := parseLookColor(text)
	require.True(t, ok, text)

	return c
}

// WCAG's own figures: black on white is 21:1, #767676 is the lightest grey
// that reads 4.5:1 on white and #777777 just misses it, pure red on white is
// 4:1, and the luminance of white is 1 and of black 0.
func TestLookContrastIsWCAGs(t *testing.T) {
	near := func(want, got float64, about string) {
		require.InDelta(t, want, got, 0.005, about)
	}

	near(21, contrast(lookBlack, lookWhite), "black on white")
	near(21, contrast(lookWhite, lookBlack), "either way round")
	near(4.54, contrast(mustColor(t, "#767676"), lookWhite), "#767676")
	near(4.48, contrast(mustColor(t, "#777777"), lookWhite), "#777777")
	near(4.0, contrast(mustColor(t, "#ff0000"), lookWhite), "red")
	near(1, lookWhite.luminance(), "white")
	near(0, lookBlack.luminance(), "black")
	near(0.2159, mustColor(t, "#808080").luminance(), "mid grey")
}

func TestALookColourIsWrittenAsHex(t *testing.T) {
	for _, bad := range []string{"", "#fff", "ffffff", "#gggggg", "#ffffff ", " #ffffff", "#ffffffff", "red"} {
		_, _, ok := parseLookColor(bad)
		require.False(t, ok, bad)
	}

	c, normal, ok := parseLookColor("#A0B1C2")
	require.True(t, ok)
	require.Equal(t, "#a0b1c2", normal, "kept in lower case")
	require.Equal(t, rgb{160, 177, 194}, c)
	require.Equal(t, "#a0b1c2", c.hex())
}

// The scrim, per channel in sRGB: 0.7 of the surface over 0.3 of black or
// white. Black's over white is #4d4d4d (76.5), white's over black #b3b3b3.
func TestTheScrimIsSevenTenthsOfTheSurfacePerChannel(t *testing.T) {
	require.Equal(t, rgb{76.5, 76.5, 76.5}, scrimOver(lookBlack, 255))
	require.Equal(t, rgb{0, 0, 0}, scrimOver(lookBlack, 0))
	require.Equal(t, rgb{178.5, 178.5, 178.5}, scrimOver(lookWhite, 0))
	require.Equal(t, rgb{255, 255, 255}, scrimOver(lookWhite, 255))

	red := mustColor(t, "#c83214")
	require.Equal(t, rgb{0.7*200 + 76.5, 0.7*50 + 76.5, 0.7*20 + 76.5}, scrimOver(red, 255))
}

// OKLCH both ways gives the colour back.
func TestOKLCHGoesBothWays(t *testing.T) {
	for _, text := range []string{"#000000", "#ffffff", "#ff0000", "#00ff00", "#0000ff", "#7f3fbf", "#123456", "#e0c080"} {
		c := mustColor(t, text)
		require.Equal(t, text, c.toOKLCH().toRGB().hex(), text)
	}

	require.InDelta(t, 1.0, lookWhite.toOKLCH().l, 1e-6)
	require.InDelta(t, 0.0, lookBlack.toOKLCH().l, 1e-6)
}

// Every colour a person might choose comes out as two that read: on dark at
// least 6.7:1 on black, on light at least 5.4:1 on white; the same hue,
// lightened or darkened; and exactly as chosen when it reads already.
func TestNameColoursReadOnDarkAndLight(t *testing.T) {
	// The contract's figures, written out, so that the constants below are
	// held to them.
	require.Equal(t, 6.7, lookOnBlack)
	require.Equal(t, 5.4, lookOnWhite)

	for r := 0; r <= 255; r += 51 {
		for g := 0; g <= 255; g += 51 {
			for b := 0; b <= 255; b += 51 {
				chosen := rgb{float64(r), float64(g), float64(b)}
				hex := chosen.hex()

				colors, err := deriveLook(lookChoice{Name: hex, Accent: hex}, false)
				require.NoError(t, err, hex)
				require.Equal(t, hex, colors.Name, "the choice as chosen")
				require.Empty(t, colors.Text, "no row, no text colour")

				for _, pair := range [][2]string{{colors.NameOnDark, colors.NameOnLight}, {colors.AccentOnDark, colors.AccentOnLight}} {
					onDark, onLight := mustColor(t, pair[0]), mustColor(t, pair[1])
					require.GreaterOrEqual(t, contrast(onDark, lookBlack), lookOnBlack, "%s on black: %s", hex, pair[0])
					require.GreaterOrEqual(t, contrast(onLight, lookWhite), lookOnWhite, "%s on white: %s", hex, pair[1])

					if contrast(chosen, lookBlack) >= lookOnBlack {
						require.Equal(t, hex, pair[0], "%s reads on black already", hex)
					}
					if contrast(chosen, lookWhite) >= lookOnWhite {
						require.Equal(t, hex, pair[1], "%s reads on white already", hex)
					}

					// The same hue, where there is one to keep.
					from := chosen.toOKLCH()
					for _, moved := range []rgb{onDark, onLight} {
						to := moved.toOKLCH()
						if from.c > 0.05 && to.c > 0.05 {
							turn := math.Abs(math.Remainder(from.h-to.h, 2*math.Pi))
							require.Less(t, turn, 0.2, "%s keeps its hue as %s", hex, moved.hex())
						}
					}
				}
			}
		}
	}
}

// The nearest readable lightness: a dark blue for a dark theme is lighter,
// and no lighter than it needs to be.
func TestANameIsMovedNoFurtherThanItNeeds(t *testing.T) {
	chosen := mustColor(t, "#1e3a8a")
	colors, err := deriveLook(lookChoice{Name: "#1e3a8a"}, false)
	require.NoError(t, err)
	require.Equal(t, "#1e3a8a", colors.NameOnLight, "reads on white already")

	lighter := mustColor(t, colors.NameOnDark)
	require.Greater(t, lighter.luminance(), chosen.luminance())
	ratio := contrast(lighter, lookBlack)
	require.GreaterOrEqual(t, ratio, 6.7)
	require.Less(t, ratio, 6.7+0.3, "only just past the line: %s", colors.NameOnDark)

	// And a light yellow for a light theme is darker, only just past 5.4:1
	// on white.
	colors, err = deriveLook(lookChoice{Name: "#f2c14e"}, false)
	require.NoError(t, err)
	ratio = contrast(mustColor(t, colors.NameOnLight), lookWhite)
	require.GreaterOrEqual(t, ratio, 5.4)
	require.Less(t, ratio, 5.4+0.3, "only just past the line: %s", colors.NameOnLight)
}

// Every background, with a picture over it and without: a look that is not
// refused has a text colour that reads 4.5:1 on its row (the background, or
// both scrim composites), the name colour a client draws there reads 4.5:1 on
// it too, and a look is refused only when neither white nor #111114 can be
// read there.
func TestTextReadsOnEverySavedBackground(t *testing.T) {
	white, dark := mustColor(t, lookTextLight), mustColor(t, lookTextDark)
	refusals := 0

	for r := 0; r <= 255; r += 17 {
		for g := 0; g <= 255; g += 17 {
			for b := 0; b <= 255; b += 17 {
				background := rgb{float64(r), float64(g), float64(b)}
				hex := background.hex()

				for _, picture := range []bool{false, true} {
					rows := []rgb{background}
					if picture {
						rows = []rgb{scrimOver(background, 0), scrimOver(background, 255)}
					}

					colors, err := deriveLook(lookChoice{Name: "#3366cc", Background: hex}, picture)
					if err != nil {
						refusals++
						require.False(t, readsOn(white, lookOnRow, rows), "%s (picture %v) was refused, yet white reads", hex, picture)
						require.False(t, readsOn(dark, lookOnRow, rows), "%s (picture %v) was refused, yet #111114 reads", hex, picture)

						continue
					}

					require.True(t, readsOn(mustColor(t, colors.Text), lookOnRow, rows), "text %s on %s (picture %v)", colors.Text, hex, picture)

					drawn := colors.NameOnLight
					if background.luminance() < lookDarkBelow {
						drawn = colors.NameOnDark
					}
					require.True(t, readsOn(mustColor(t, drawn), lookOnRow, rows), "name %s on %s (picture %v)", drawn, hex, picture)
				}
			}
		}
	}

	require.Positive(t, refusals, "some backgrounds cannot be read on")
}

// Over a picture with no background the scrim is black: the text is white,
// and a dark name is lightened until it reads on the scrim over white too.
func TestAPictureWithoutABackgroundIsUnderABlackScrim(t *testing.T) {
	colors, err := deriveLook(lookChoice{Name: "#3050a0"}, true)
	require.NoError(t, err)
	require.Equal(t, lookTextLight, colors.Text)
	require.Empty(t, colors.Background)

	name := mustColor(t, colors.NameOnDark)
	require.GreaterOrEqual(t, contrast(name, scrimOver(lookBlack, 255)), lookOnRow, colors.NameOnDark)
	require.GreaterOrEqual(t, contrast(name, lookBlack), lookOnBlack)

	alone, err := deriveLook(lookChoice{}, true)
	require.NoError(t, err)
	require.Equal(t, lookColors{Text: lookTextLight}, alone, "a picture alone: only the text colour")
}

func TestAMidGreyBackgroundIsRefused(t *testing.T) {
	_, err := deriveLook(lookChoice{Background: "#808080"}, true)
	require.ErrorIs(t, err, errLookBackgroundPicture)

	// #6a6a6a's luminance is 0.144: white reads 5.4:1 on it, but not on the
	// scrim of it over white.
	_, err = deriveLook(lookChoice{Background: "#6a6a6a"}, false)
	require.NoError(t, err)
	_, err = deriveLook(lookChoice{Background: "#6a6a6a"}, true)
	require.ErrorIs(t, err, errLookBackgroundPicture)

	// Between the two: neither white nor #111114 reads.
	_, err = deriveLook(lookChoice{Background: "#7a7a7a"}, false)
	require.ErrorIs(t, err, errLookBackground)
}

// ---- The routes ----

func looksScene(t *testing.T, pictures bool) (*accessScene, string) {
	t.Helper()

	s, _ := bannerScene(t)
	dir := filepath.Join(t.TempDir(), lookPicturesDir)
	s.p.lookPictures().setDir(dir, "")
	s.p.setConfiguration(&configuration{EnableProfileLooks: true, LookPictures: pictures})

	return s, dir
}

var jsonHeaders = map[string]string{"Content-Type": "application/json", "X-Requested-With": "XMLHttpRequest"}

func putLook(s *accessScene, userID, body string) *httptest.ResponseRecorder {
	return s.serve(http.MethodPut, "/api/v1/me/look", userID, body, jsonHeaders)
}

func lookList(t *testing.T, s *accessScene) looksView {
	t.Helper()

	response := s.serve(http.MethodGet, "/api/v1/looks", sceneLocked, "", nil)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())

	var list looksView
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &list))

	return list
}

func uploadLookPicture(s *accessScene, userID, kind string, data []byte, query string) *httptest.ResponseRecorder {
	return s.serve(http.MethodPost, "/api/v1/me/look/picture"+query, userID, string(data), map[string]string{
		"Content-Type": kind, "X-Requested-With": "XMLHttpRequest",
	})
}

// lookGIF is an animation of so many frames, each the whole screen.
func lookGIF(t *testing.T, width, height, frames int) []byte {
	t.Helper()

	animation := &gif.GIF{Config: image.Config{Width: width, Height: height, ColorModel: color.Palette(palette.Plan9)}}
	for frame := range frames {
		picture := image.NewPaletted(image.Rect(0, 0, width, height), palette.Plan9)
		picture.SetColorIndex(0, 0, uint8(frame%200+1))
		animation.Image = append(animation.Image, picture)
		animation.Delay = append(animation.Delay, 10)
	}

	var out bytes.Buffer
	require.NoError(t, gif.EncodeAll(&out, animation))

	return out.Bytes()
}

func lookJPEG(t *testing.T, width, height int) []byte {
	t.Helper()

	var out bytes.Buffer
	require.NoError(t, jpeg.Encode(&out, image.NewRGBA(image.Rect(0, 0, width, height)), nil))

	return out.Bytes()
}

func TestLooksAreOffUntilAnAdminTurnsThemOn(t *testing.T) {
	s, _ := looksScene(t, true)
	s.p.setConfiguration(&configuration{})

	require.Nil(t, s.p.looksWord(), "nothing in the snapshot")

	refused := s.serve(http.MethodGet, "/api/v1/looks", sceneLocked, "", nil)
	requireRefused(t, refused, http.StatusConflict, codeConflict, "the list")
	require.Equal(t, looksOffText, refusalOf(t, refused).Error)

	requireRefused(t, putLook(s, bannerMember, `{"name":"#3366cc"}`), http.StatusConflict, codeConflict, "choosing")
	picture := uploadLookPicture(s, bannerMember, bannerTypeJPEG, lookJPEG(t, 600, 100), "")
	requireRefused(t, picture, http.StatusConflict, codeConflict, "a picture")
	require.Equal(t, lookPicturesOffText, refusalOf(t, picture).Error)

	// Taking one's own away always works.
	require.Equal(t, http.StatusOK, s.serve(http.MethodDelete, "/api/v1/me/look", bannerMember, "", jsonHeaders).Code)
	require.Equal(t, http.StatusOK, s.serve(http.MethodDelete, "/api/v1/me/look/picture", bannerMember, "", jsonHeaders).Code)

	// Pictures on without looks: nothing is on.
	s.p.setConfiguration(&configuration{LookPictures: true})
	require.Nil(t, s.p.looksWord(), "pictures alone put nothing in the snapshot")
	picture = uploadLookPicture(s, bannerMember, bannerTypeJPEG, lookJPEG(t, 600, 100), "")
	requireRefused(t, picture, http.StatusConflict, codeConflict, "a picture without looks")
	require.Equal(t, lookPicturesOffText, refusalOf(t, picture).Error)

	// Colours on, pictures off: pictures are still refused, and the
	// snapshot does not say they are on.
	s.p.setConfiguration(&configuration{EnableProfileLooks: true})
	word := s.p.looksWord()
	require.NotNil(t, word)
	require.False(t, word.Pictures)
	encoded, err := json.Marshal(word)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "pictures", "absent while pictures are off")
	requireRefused(t, uploadLookPicture(s, bannerMember, bannerTypeJPEG, lookJPEG(t, 600, 100), ""), http.StatusConflict, codeConflict, "pictures off")
	requireRefused(t, s.serve(http.MethodGet, "/api/v1/look/picture?user="+bannerMember+"&v=0123456789abcdef", sceneLocked, "", nil),
		http.StatusConflict, codeConflict, "loading one")

	// Both on: the snapshot says so.
	s.p.setConfiguration(&configuration{EnableProfileLooks: true, LookPictures: true})
	encoded, err = json.Marshal(s.p.looksWord())
	require.NoError(t, err)
	require.Contains(t, string(encoded), `"pictures":true`)
}

func TestChoosingALook(t *testing.T) {
	s, _ := looksScene(t, false)

	empty := lookList(t, s)
	require.Empty(t, empty.People)
	require.Equal(t, empty.Version, s.p.looksWord().Version, "the snapshot carries the list's own word")

	saved := putLook(s, bannerMember, `{"name":"#1E3A8A","accent":"#ffcc00"}`)
	require.Equal(t, http.StatusOK, saved.Code, saved.Body.String())
	require.True(t, republished(s))

	var entry lookEntry
	require.NoError(t, json.Unmarshal(saved.Body.Bytes(), &entry))
	require.Equal(t, "#1e3a8a", entry.Name, "kept in lower case")
	require.Equal(t, "#1e3a8a", entry.NameOnLight)
	require.NotEqual(t, "#1e3a8a", entry.NameOnDark, "lightened for dark themes")
	require.Equal(t, "#ffcc00", entry.Accent)
	require.Empty(t, entry.Text, "no background, no picture")

	list := lookList(t, s)
	require.Equal(t, entry, list.People[bannerMember])
	require.NotEqual(t, empty.Version, list.Version, "the version moves")
	require.Equal(t, list.Version, s.p.looksWord().Version)

	// A background alone, the rest kept; then the name cleared.
	require.Equal(t, http.StatusOK, putLook(s, bannerMember, `{"background":"#202040"}`).Code)
	withBack := lookList(t, s).People[bannerMember]
	require.Equal(t, "#202040", withBack.Background)
	require.Equal(t, lookTextLight, withBack.Text)
	require.Equal(t, "#1e3a8a", withBack.Name)

	require.Equal(t, http.StatusOK, putLook(s, bannerMember, `{"name":null,"accent":null}`).Code)
	alone := lookList(t, s).People[bannerMember]
	require.Equal(t, lookEntry{lookColors: lookColors{Background: "#202040", Text: lookTextLight}}, alone, "a background alone is a look")

	// Taking it away.
	require.Equal(t, http.StatusOK, s.serve(http.MethodDelete, "/api/v1/me/look", bannerMember, "", jsonHeaders).Code)
	require.Empty(t, lookList(t, s).People)
	require.Equal(t, empty.Version, lookList(t, s).Version)
}

func TestALookIsConditional(t *testing.T) {
	s, _ := looksScene(t, false)
	require.Equal(t, http.StatusOK, putLook(s, bannerMember, `{"name":"#3366cc"}`).Code)

	tag := `"` + lookList(t, s).Version + `"`
	again := s.serve(http.MethodGet, "/api/v1/looks", sceneLocked, "", map[string]string{"If-None-Match": tag})
	require.Equal(t, http.StatusNotModified, again.Code)

	require.Equal(t, http.StatusOK, putLook(s, bannerMember, `{"name":"#cc3366"}`).Code)
	moved := s.serve(http.MethodGet, "/api/v1/looks", sceneLocked, "", map[string]string{"If-None-Match": tag})
	require.Equal(t, http.StatusOK, moved.Code)
}

func TestALookBodyIsThreeColoursAtMost(t *testing.T) {
	s, _ := looksScene(t, false)

	for _, body := range []string{
		``, `[]`, `null`, `"#3366cc"`, `{"name":"#36c"}`, `{"name":"blue"}`, `{"name":3}`,
		`{"colour":"#3366cc"}`, `{"name":"#3366cc","name":"#cc3366"}`, `{"name":"#3366cc"} {}`,
		`{"name":"#3366cc","picture":null}`, `{"name":"` + strings.Repeat("#", 2000) + `"}`,
	} {
		refused := putLook(s, bannerMember, body)
		requireRefused(t, refused, http.StatusBadRequest, codeBadRequest, body)
		require.Equal(t, lookBadBodyText, refusalOf(t, refused).Error)
	}

	require.Equal(t, http.StatusOK, putLook(s, bannerMember, `{}`).Code, "nothing to change is no change")
	require.Empty(t, lookList(t, s).People)
}

func TestOnlyRegularMembersChooseALook(t *testing.T) {
	s, _ := looksScene(t, true)

	for _, userID := range []string{bannerGuest, bannerBot} {
		refused := putLook(s, userID, `{"name":"#3366cc"}`)
		requireRefused(t, refused, http.StatusForbidden, codeForbidden, userID)
		require.Equal(t, lookNotYoursText, refusalOf(t, refused).Error)

		picture := uploadLookPicture(s, userID, bannerTypeJPEG, lookJPEG(t, 600, 100), "")
		requireRefused(t, picture, http.StatusForbidden, codeForbidden, userID)
		require.Equal(t, lookPictureNotYoursText, refusalOf(t, picture).Error)
	}

	// Locked, let in or linked: anybody else.
	for _, userID := range []string{bannerMember, bannerLetIn, bannerLinked} {
		require.Equal(t, http.StatusOK, putLook(s, userID, `{"name":"#3366cc"}`).Code, userID)
	}
}

func TestChoosingALookIsMetered(t *testing.T) {
	s, _ := looksScene(t, false)

	for i := range lookChanges {
		require.Equal(t, http.StatusOK, putLook(s, bannerMember, `{"name":"#3366c`+string(rune('0'+i%10))+`"}`).Code, i)
	}
	refused := putLook(s, bannerMember, `{"name":"#3366cc"}`)
	requireRefused(t, refused, http.StatusTooManyRequests, codeRateLimited, "the thirty-first")
	require.Equal(t, lookTooManyText, refusalOf(t, refused).Error)

	// Taking it away is never metered.
	require.Equal(t, http.StatusOK, s.serve(http.MethodDelete, "/api/v1/me/look", bannerMember, "", jsonHeaders).Code)

	// Another person has a meter of their own.
	require.Equal(t, http.StatusOK, putLook(s, bannerLinked, `{"name":"#3366cc"}`).Code)
}

func TestAnUnreadableBackgroundIsRefusedInTheServersWords(t *testing.T) {
	s, _ := looksScene(t, true)

	refused := putLook(s, bannerMember, `{"background":"#7a7a7a"}`)
	requireRefused(t, refused, http.StatusBadRequest, codeBadLook, "mid grey")
	require.Equal(t, lookBackgroundText, refusalOf(t, refused).Error)
	require.Empty(t, lookList(t, s).People, "nothing was saved")

	// With a picture, the check is against the scrim's two composites, and
	// the picture's upload is held to it as well.
	require.Equal(t, http.StatusOK, putLook(s, bannerMember, `{"background":"#6a6a6a"}`).Code)
	picture := uploadLookPicture(s, bannerMember, bannerTypeJPEG, lookJPEG(t, 600, 100), "")
	requireRefused(t, picture, http.StatusBadRequest, codeBadLook, "a picture under #6a6a6a")
	require.Equal(t, lookBackgroundPicText, refusalOf(t, picture).Error)

	require.Equal(t, http.StatusOK, putLook(s, bannerMember, `{"background":null}`).Code)
	require.Equal(t, http.StatusCreated, uploadLookPicture(s, bannerMember, bannerTypeJPEG, lookJPEG(t, 600, 100), "").Code)

	again := putLook(s, bannerMember, `{"background":"#6a6a6a"}`)
	requireRefused(t, again, http.StatusBadRequest, codeBadLook, "a background under the picture")
	require.Equal(t, lookBackgroundPicText, refusalOf(t, again).Error)
}

// Clearing a background under a picture puts the name on the black scrim, and
// it is worked out again for that.
func TestABackgroundClearedUnderAPictureMovesTheName(t *testing.T) {
	s, _ := looksScene(t, true)

	require.Equal(t, http.StatusOK, putLook(s, bannerMember, `{"name":"#203060","background":"#f0f0f0"}`).Code)
	require.Equal(t, http.StatusCreated, uploadLookPicture(s, bannerMember, bannerTypeJPEG, lookJPEG(t, 600, 100), "").Code)

	light := lookList(t, s).People[bannerMember]
	require.Equal(t, lookTextDark, light.Text)
	require.NotNil(t, light.Picture)

	require.Equal(t, http.StatusOK, putLook(s, bannerMember, `{"background":null}`).Code)
	dark := lookList(t, s).People[bannerMember]
	require.Equal(t, lookTextLight, dark.Text)
	require.GreaterOrEqual(t, contrast(mustColor(t, dark.NameOnDark), scrimOver(lookBlack, 255)), lookOnRow)
}

func TestAPictureBehindAName(t *testing.T) {
	s, dir := looksScene(t, true)

	// A JPEG cut to the row.
	still := lookJPEG(t, 600, 100)
	saved := uploadLookPicture(s, bannerMember, bannerTypeJPEG, still, "")
	require.Equal(t, http.StatusCreated, saved.Code, saved.Body.String())
	require.True(t, republished(s))
	require.Len(t, bannerNames(t, dir), 1)

	entry := lookList(t, s).People[bannerMember]
	require.NotNil(t, entry.Picture)
	require.Equal(t, "jpeg", entry.Picture.Type)
	require.Equal(t, lookTextLight, entry.Text, "under the black scrim")

	served := s.serve(http.MethodGet, "/api/v1/look/picture?user="+bannerMember+"&v="+entry.Picture.V, sceneLocked, "", nil)
	require.Equal(t, http.StatusOK, served.Code)
	require.Equal(t, still, served.Body.Bytes(), "byte for byte")
	require.Equal(t, bannerTypeJPEG, served.Header().Get("Content-Type"))

	// A GIF with the part to show, six by one, then another part.
	animation := lookGIF(t, 300, 300, 4)
	cropped := uploadLookPicture(s, bannerMember, bannerTypeGIF, animation, "?crop=0,0.4,1,0.1667")
	require.Equal(t, http.StatusCreated, cropped.Code, cropped.Body.String())
	moving := lookList(t, s).People[bannerMember].Picture
	require.Equal(t, "gif", moving.Type)
	require.Equal(t, &bannerCrop{0, 4000, 10000, 1667}, moving.Crop)
	require.Len(t, bannerNames(t, dir), 1, "one picture a person")

	adjusted := s.serve(http.MethodPut, "/api/v1/me/look/picture/crop", bannerMember, `{"crop":[0,0,1,0.15],"v":"`+moving.V+`"}`, jsonHeaders)
	require.Equal(t, http.StatusOK, adjusted.Code, adjusted.Body.String())
	require.Equal(t, &bannerCrop{0, 0, 10000, 1500}, lookList(t, s).People[bannerMember].Picture.Crop)

	// Pictures switched off: the picture is not drawn.
	s.p.setConfiguration(&configuration{EnableProfileLooks: true})
	require.Nil(t, lookList(t, s).People[bannerMember].Picture)
	s.p.setConfiguration(&configuration{EnableProfileLooks: true, LookPictures: true})

	// Taking it away.
	require.Equal(t, http.StatusOK, s.serve(http.MethodDelete, "/api/v1/me/look/picture", bannerMember, "", jsonHeaders).Code)
	require.Empty(t, lookList(t, s).People)
	require.Empty(t, bannerNames(t, dir))
}

// A row picture's own limits: a JPEG of the row's shape and at most 600 by
// 100, a GIF of at most 1 MiB, 640 by 640 and 150 frames, and a crop five to
// seven and a half times as wide as it is high.
func TestARowPicturesLimits(t *testing.T) {
	s, _ := looksScene(t, true)

	refused := func(kind string, data []byte, query string, status int, code, about string) {
		t.Helper()
		s.p.lookPictures().limiter = newRateLimiter(100, time.Minute)
		requireRefused(t, uploadLookPicture(s, bannerMember, kind, data, query), status, code, about)
	}
	kept := func(kind string, data []byte, query, about string) {
		t.Helper()
		s.p.lookPictures().limiter = newRateLimiter(100, time.Minute)
		response := uploadLookPicture(s, bannerMember, kind, data, query)
		require.Equal(t, http.StatusCreated, response.Code, "%s: %s", about, response.Body.String())
	}

	kept(bannerTypeJPEG, lookJPEG(t, 600, 100), "", "600 by 100")
	kept(bannerTypeJPEG, lookJPEG(t, 500, 100), "", "five by one")
	kept(bannerTypeJPEG, lookJPEG(t, 300, 40), "", "seven and a half by one")
	refused(bannerTypeJPEG, lookJPEG(t, 300, 100), "", http.StatusBadRequest, codeBadImage, "three by one")
	refused(bannerTypeJPEG, lookJPEG(t, 450, 100), "", http.StatusBadRequest, codeBadImage, "four and a half by one")
	refused(bannerTypeJPEG, lookJPEG(t, 320, 40), "", http.StatusBadRequest, codeBadImage, "eight by one")
	refused(bannerTypeJPEG, lookJPEG(t, 720, 120), "", http.StatusBadRequest, codeBadImage, "over 600 by 100")
	refused(bannerTypeJPEG, lookJPEG(t, 60, 10), "", http.StatusBadRequest, codeBadImage, "too small")
	refused(bannerTypePNG, bannerPNG(t, 600, 100), "", http.StatusBadRequest, codeBadImage, "a PNG is no row picture")

	kept(bannerTypeGIF, lookGIF(t, 640, 640, 3), "?crop=0,0,1,0.1667", "a GIF at its largest screen")
	kept(bannerTypeGIF, lookGIF(t, 96, 16, 150), "", "150 frames")
	refused(bannerTypeGIF, lookGIF(t, 96, 16, 151), "", http.StatusBadRequest, codeBadImage, "151 frames")
	refused(bannerTypeGIF, lookGIF(t, 96, 12, 2), "", http.StatusBadRequest, codeBadImage, "a side under 16")
	refused(bannerTypeGIF, lookGIF(t, 641, 100, 2), "", http.StatusBadRequest, codeBadImage, "a screen over 640")
	refused(bannerTypeGIF, lookGIF(t, 300, 300, 2), "?crop=0,0,1,0.3333", http.StatusBadRequest, codeBadCrop, "a three by one part")
	refused(bannerTypeGIF, lookGIF(t, 300, 300, 2), "?crop=0,0,1,0.2222", http.StatusBadRequest, codeBadCrop, "a four and a half by one part")
	kept(bannerTypeGIF, lookGIF(t, 300, 300, 2), "?crop=0,0,1,0.2", "a five by one part")

	large := append(lookGIF(t, 96, 16, 2), bytes.Repeat([]byte{0}, maxLookGIFBytes)...)
	tooLarge := uploadLookPicture(s, bannerMember, bannerTypeGIF, large, "")
	requireRefused(t, tooLarge, http.StatusRequestEntityTooLarge, codeTooLarge, "over 1 MiB")
	require.Equal(t, lookPictureTooLargeText, refusalOf(t, tooLarge).Error)

	bad := uploadLookPicture(s, bannerMember, bannerTypeJPEG, []byte("not a picture"), "")
	require.Equal(t, lookPictureBadImageText, refusalOf(t, bad).Error, "in the row picture's words")

	// A banner's limits are its own still.
	require.False(t, checkBanner(lookGIF(t, 96, 16, 2), bannerTypeGIF), "a banner is at least 64 on each side")
}

// A GIF so tall that no part of it is five wide by one high once it is at
// least a twentieth of the picture each way: any crop of it is refused in
// words that say so, on the upload and on Adjust. A GIF just wide enough
// keeps the sentence about the part. A crop with a side under a twentieth is
// refused on the upload by its numbers, before the picture is read, in the
// sentence about the part; Adjust reads the picture kept and says it is too
// tall.
func TestATooTallRowGIFIsSaidToBeTooTall(t *testing.T) {
	s, _ := looksScene(t, true)
	s.p.lookPictures().limiter = newRateLimiter(1000, time.Minute)
	s.p.lookPictures().cropLimiter = newRateLimiter(1000, time.Minute)

	tall := lookGIF(t, 100, 640, 2)
	refused := uploadLookPicture(s, bannerMember, bannerTypeGIF, tall, "?crop=0,0,1,0.05")
	requireRefused(t, refused, http.StatusBadRequest, codeBadCrop, "100 by 640")
	require.Equal(t, lookPictureTooTallText, refusalOf(t, refused).Error)

	thin := uploadLookPicture(s, bannerMember, bannerTypeGIF, tall, "?crop=0,0.487,1,0.026")
	requireRefused(t, thin, http.StatusBadRequest, codeBadCrop, "100 by 640, h 0.026")
	require.Equal(t, lookPictureBadCropText, refusalOf(t, thin).Error, "refused by its numbers, before the picture is read")

	wideEnough := uploadLookPicture(s, bannerMember, bannerTypeGIF, lookGIF(t, 160, 640, 2), "?crop=0,0,1,0.1")
	requireRefused(t, wideEnough, http.StatusBadRequest, codeBadCrop, "160 by 640, a part too narrow")
	require.Equal(t, lookPictureBadCropText, refusalOf(t, wideEnough).Error)
	kept := uploadLookPicture(s, bannerMember, bannerTypeGIF, lookGIF(t, 160, 640, 2), "?crop=0,0,1,0.05")
	require.Equal(t, http.StatusCreated, kept.Code, "160 by 640 has a part: all of its width over a twentieth of its height")

	// Sent with no crop, it is kept, and Adjust says the same.
	require.Equal(t, http.StatusCreated, uploadLookPicture(s, bannerMember, bannerTypeGIF, tall, "").Code)
	adjusted := s.serve(http.MethodPut, "/api/v1/me/look/picture/crop", bannerMember, `{"crop":[0,0,1,0.05]}`, jsonHeaders)
	requireRefused(t, adjusted, http.StatusBadRequest, codeBadCrop, "Adjust on 100 by 640")
	require.Equal(t, lookPictureTooTallText, refusalOf(t, adjusted).Error)
	thinAdjusted := s.serve(http.MethodPut, "/api/v1/me/look/picture/crop", bannerMember, `{"crop":[0,0.487,1,0.026]}`, jsonHeaders)
	requireRefused(t, thinAdjusted, http.StatusBadRequest, codeBadCrop, "Adjust on 100 by 640, h 0.026")
	require.Equal(t, lookPictureTooTallText, refusalOf(t, thinAdjusted).Error)

	// On a GIF just wide enough, the same crop keeps the sentence about the part.
	require.Equal(t, http.StatusCreated, uploadLookPicture(s, bannerMember, bannerTypeGIF, lookGIF(t, 160, 640, 2), "").Code)
	thinWide := s.serve(http.MethodPut, "/api/v1/me/look/picture/crop", bannerMember, `{"crop":[0,0.487,1,0.026]}`, jsonHeaders)
	requireRefused(t, thinWide, http.StatusBadRequest, codeBadCrop, "Adjust on 160 by 640, h 0.026")
	require.Equal(t, lookPictureBadCropText, refusalOf(t, thinWide).Error)
}

func TestRowPictureUploadsAreMeteredApartFromBanners(t *testing.T) {
	s, _ := looksScene(t, true)

	for i := range lookPictureUploads {
		require.Equal(t, http.StatusCreated, uploadLookPicture(s, bannerMember, bannerTypeJPEG, lookJPEG(t, 600, 100), "").Code, i)
	}
	refused := uploadLookPicture(s, bannerMember, bannerTypeJPEG, lookJPEG(t, 600, 100), "")
	requireRefused(t, refused, http.StatusTooManyRequests, codeRateLimited, "the seventh")
	require.Equal(t, lookPictureTooManyText, refusalOf(t, refused).Error)

	banner := uploadBanner(s, bannerMember, bannerTypePNG, bannerPNG(t, 300, 100))
	require.Equal(t, http.StatusCreated, banner.Code, "a banner's meter is its own")
}

func TestASystemAdminTakesALookAway(t *testing.T) {
	s, dir := looksScene(t, true)

	require.Equal(t, http.StatusOK, putLook(s, bannerMember, `{"name":"#3366cc"}`).Code)
	require.Equal(t, http.StatusCreated, uploadLookPicture(s, bannerMember, bannerTypeJPEG, lookJPEG(t, 600, 100), "").Code)
	require.Len(t, lookList(t, s).People, 1)

	refused := s.serve(http.MethodDelete, "/api/v1/admin/look?user="+bannerMember, bannerLinked, "", jsonHeaders)
	requireRefused(t, refused, http.StatusForbidden, codeForbidden, "not an admin")
	require.Equal(t, lookAdminText, refusalOf(t, refused).Error)

	whose := s.serve(http.MethodDelete, "/api/v1/admin/look?user=nobody", sceneLockedAdmin, "", jsonHeaders)
	requireRefused(t, whose, http.StatusBadRequest, codeBadRequest, "no user")
	require.Equal(t, lookWhoseText, refusalOf(t, whose).Error)

	// Whatever the settings say.
	s.p.setConfiguration(&configuration{})
	taken := s.serve(http.MethodDelete, "/api/v1/admin/look?user="+bannerMember, sceneLockedAdmin, "", jsonHeaders)
	require.Equal(t, http.StatusOK, taken.Code, taken.Body.String())
	require.Empty(t, bannerNames(t, dir))

	s.p.setConfiguration(&configuration{EnableProfileLooks: true, LookPictures: true})
	require.Empty(t, lookList(t, s).People)
}

// A look another node saved is seen here once the document is read again.
func TestAnotherNodeSeesALookWithinItsReadTime(t *testing.T) {
	s, _ := looksScene(t, false)
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	clock := start
	s.p.looks().now = func() time.Time { return clock }

	before := lookList(t, s)
	s.setKV(kvLooks, []byte(`{"version":1,"people":{"`+bannerLinked+`":{"name":"#3366cc"}}}`))
	require.Equal(t, before.Version, lookList(t, s).Version, "believed for a while")

	clock = start.Add(looksReadTTL)
	require.Contains(t, lookList(t, s).People, bannerLinked)
}

// ---- The contract ----

// Who has a look in the contract's scene: ids as Mattermost makes them.
const (
	contractLookAlice = "alicelook00000000000000000"
	contractLookBob   = "boblook0000000000000000000"
	contractLookDave  = "davelook000000000000000000"
)

// From 4.8.0: GET /looks with a look of each kind (Alice's colours alone,
// Bob's name on a background, Dave's GIF behind his name with the part of it
// that shows), what PUT /me/look answers, and the refusal of a background
// nothing can be read on (looks.go).
func TestContractLooks(t *testing.T) {
	s, dir := looksScene(t, true)

	s.lock.Lock()
	for _, userID := range []string{contractLookAlice, contractLookBob, contractLookDave} {
		s.users[userID] = &model.User{Id: userID, Username: strings.TrimRight(userID, "0"), Roles: model.SystemUserRoleId}
	}
	s.lock.Unlock()

	require.Equal(t, http.StatusOK, putLook(s, contractLookAlice, `{"name":"#2f6fdb","accent":"#e0802f"}`).Code)

	saved := putLook(s, contractLookBob, `{"name":"#f2c14e","background":"#1d2b4f"}`)
	require.Equal(t, http.StatusOK, saved.Code, saved.Body.String())
	contractFixture(t, "look-saved.json", saved.Body.Bytes())

	animation, err := os.ReadFile("testdata/look-row.gif")
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, putLook(s, contractLookDave, `{"name":"#7a3fb0"}`).Code)
	picture := uploadLookPicture(s, contractLookDave, bannerTypeGIF, animation, "?crop=0,0.4167,1,0.1667")
	require.Equal(t, http.StatusCreated, picture.Code, picture.Body.String())
	require.Len(t, bannerNames(t, dir), 1)

	response := s.serve(http.MethodGet, "/api/v1/looks", sceneLocked, "", nil)
	require.Equal(t, http.StatusOK, response.Code)

	var list looksView
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &list))
	require.Len(t, list.People, 3)
	require.Empty(t, list.People[contractLookAlice].Text, "no background, no picture: no text colour")
	require.Equal(t, lookTextLight, list.People[contractLookBob].Text)
	require.Equal(t, lookTextLight, list.People[contractLookDave].Text, "under the black scrim")
	require.Equal(t, list.Version, s.p.looksWord().Version, "the snapshot carries the list's own word")
	contractFixture(t, "looks.json", response.Body.Bytes())

	refused := putLook(s, contractLookBob, `{"background":"#7a7a7a"}`)
	require.Equal(t, http.StatusBadRequest, refused.Code)
	contractFixture(t, "refusal-bad-look.json", refused.Body.Bytes())
}
