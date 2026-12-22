package main

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// The colours of a look (looks.go), worked out here and only here, so that
// Matty and the web panel draw the same colours and never disagree about
// whether one can be read.
//
// Contrast is WCAG 2.1's: (L1 + 0.05) / (L2 + 0.05) of the two relative
// luminances. A colour is moved toward readable by changing its lightness in
// OKLCH alone, keeping its hue and as much of its chroma as sRGB can show at
// the new lightness, so a name stays the colour it was chosen as, lighter or
// darker. A colour that already reads is kept exactly as chosen.
//
// The surfaces it is read on:
//
//   - On dark, nameOnDark and accentOnDark read at least 6.7:1 on black, and
//     on light, nameOnLight and accentOnLight at least 5.4:1 on white. That
//     keeps 4.5:1 on the darkest and lightest surfaces Matty draws.
//   - On a row with a background colour and no picture: the background.
//   - On a row with a picture: the scrim over it, drawn by a client in the
//     background colour (black when there is none) at 0.7. Whatever the
//     picture is, every pixel under the scrim lies between the scrim over pure
//     black and the scrim over pure white, per channel in sRGB 0.7 B +
//     0.3 x {0, 255}, and contrast against those two is the worst case.
//   - A row's surface is dark when the relative luminance of its colour (the
//     background, or black under a picture without one) is under 0.18: then a
//     client draws nameOnDark there, and nameOnLight otherwise.
//
// Text on such a row (the second line, the chips, a name drawn without its
// colour) is white or #111114, whichever reads at least 4.5:1 on every
// surface of the row, the surface's own side first.

const (
	// Contrast a name or an accent keeps on black, and on white.
	lookOnBlack = 6.7
	lookOnWhite = 5.4

	// Contrast anything drawn on a row keeps on the row.
	lookOnRow = 4.5

	// Below this relative luminance a surface is dark.
	lookDarkBelow = 0.18

	// How much of the scrim's colour covers a picture.
	lookScrim = 0.7

	lookTextLight = "#ffffff"
	lookTextDark  = "#111114"
)

// rgb is a colour in sRGB, each channel from 0 to 255; not always whole, since
// a scrim's composite is worked out exactly.
type rgb [3]float64

var (
	lookBlack = rgb{0, 0, 0}
	lookWhite = rgb{255, 255, 255}
)

// parseLookColor reads "#rrggbb", in either case, and gives it back in lower
// case as well.
func parseLookColor(text string) (rgb, string, bool) {
	if len(text) != 7 || text[0] != '#' {
		return rgb{}, "", false
	}

	var c rgb
	for i := range 3 {
		value, err := strconv.ParseUint(text[1+2*i:3+2*i], 16, 8)
		if err != nil {
			return rgb{}, "", false
		}
		c[i] = float64(value)
	}

	return c, strings.ToLower(text), true
}

// hex is the colour as "#rrggbb", each channel rounded.
func (c rgb) hex() string {
	channel := func(value float64) int {
		return int(math.Round(math.Min(255, math.Max(0, value))))
	}

	return fmt.Sprintf("#%02x%02x%02x", channel(c[0]), channel(c[1]), channel(c[2]))
}

// linear is one sRGB channel, from 0 to 255, in linear light from 0 to 1.
func linear(channel float64) float64 {
	value := channel / 255
	if value <= 0.04045 {
		return value / 12.92
	}

	return math.Pow((value+0.055)/1.055, 2.4)
}

// gamma is linear light from 0 to 1 back to an sRGB channel from 0 to 1.
func gamma(value float64) float64 {
	if value <= 0.0031308 {
		return 12.92 * value
	}

	return 1.055*math.Pow(value, 1/2.4) - 0.055
}

// luminance is WCAG's relative luminance.
func (c rgb) luminance() float64 {
	return 0.2126*linear(c[0]) + 0.7152*linear(c[1]) + 0.0722*linear(c[2])
}

// contrast is WCAG's contrast ratio of two colours, from 1 to 21.
func contrast(a, b rgb) float64 {
	la, lb := a.luminance(), b.luminance()
	if la < lb {
		la, lb = lb, la
	}

	return (la + 0.05) / (lb + 0.05)
}

// scrimOver is the scrim, in the colour of a row's surface, over one sRGB
// value: 0.7 of the surface and 0.3 of what is under it.
func scrimOver(surface rgb, under float64) rgb {
	var c rgb
	for i := range 3 {
		c[i] = lookScrim*surface[i] + (1-lookScrim)*under
	}

	return c
}

// oklch is a colour in OKLCH: lightness from 0 to 1, chroma, and hue in
// radians.
type oklch struct {
	l, c, h float64
}

// toOKLCH is Björn Ottosson's OKLab, as polar coordinates.
func (c rgb) toOKLCH() oklch {
	r, g, b := linear(c[0]), linear(c[1]), linear(c[2])

	l := math.Cbrt(0.4122214708*r + 0.5363325363*g + 0.0514459929*b)
	m := math.Cbrt(0.2119034982*r + 0.6806995451*g + 0.1073969566*b)
	s := math.Cbrt(0.0883024619*r + 0.2817188376*g + 0.6299787005*b)

	lightness := 0.2104542553*l + 0.7936177850*m - 0.0040720468*s
	a := 1.9779984951*l - 2.4285922050*m + 0.4505937099*s
	bb := 0.0259040371*l + 0.7827717662*m - 0.8086757660*s

	return oklch{l: lightness, c: math.Hypot(a, bb), h: math.Atan2(bb, a)}
}

// linearOf is an OKLCH colour in linear sRGB, which may lie outside 0 to 1.
func (o oklch) linearOf() [3]float64 {
	a, b := o.c*math.Cos(o.h), o.c*math.Sin(o.h)

	l := o.l + 0.3963377774*a + 0.2158037573*b
	m := o.l - 0.1055613458*a - 0.0638541728*b
	s := o.l - 0.0894841775*a - 1.2914855480*b
	l, m, s = l*l*l, m*m*m, s*s*s

	return [3]float64{
		+4.0767416621*l - 3.3077115913*m + 0.2309699292*s,
		-1.2684380046*l + 2.6097574011*m - 0.3413193965*s,
		-0.0041960863*l - 0.7034186147*m + 1.7076147010*s,
	}
}

// inGamut is whether the colour can be shown in sRGB.
func (o oklch) inGamut() bool {
	for _, value := range o.linearOf() {
		if value < -1e-7 || value > 1+1e-7 {
			return false
		}
	}

	return true
}

// toRGB is the colour in sRGB, with as much of its chroma as sRGB can show
// at its lightness and hue.
func (o oklch) toRGB() rgb {
	o.l = math.Min(1, math.Max(0, o.l))
	if !o.inGamut() {
		low, high := 0.0, o.c
		for range 24 {
			middle := (low + high) / 2
			if (oklch{l: o.l, c: middle, h: o.h}).inGamut() {
				low = middle
			} else {
				high = middle
			}
		}
		o.c = low
	}

	var c rgb
	for i, value := range o.linearOf() {
		c[i] = 255 * gamma(math.Min(1, math.Max(0, value)))
	}

	return c
}

// readsOn is whether a colour reads at least so well on every surface.
func readsOn(c rgb, ratio float64, surfaces []rgb) bool {
	for _, surface := range surfaces {
		if contrast(c, surface) < ratio-1e-9 {
			return false
		}
	}

	return true
}

// lookTarget is what a colour must read on: at least ratio on each of
// surfaces, and at least rowRatio on each of rows.
type lookTarget struct {
	surfaces []rgb
	ratio    float64
	rows     []rgb
}

func (t lookTarget) met(c rgb) bool {
	return readsOn(c, t.ratio, t.surfaces) && readsOn(c, lookOnRow, t.rows)
}

// errNoReadableColor is a colour that no lightness of makes readable.
var errNoReadableColor = errors.New("no lightness of the colour reads")

// readableLightness is the chosen colour, or the nearest lightness of it
// that meets the target, as "#rrggbb": lighter when up, darker otherwise.
// What a whole step finds is narrowed to the nearest by halving, and the
// colour given is one that was checked, after its rounding to whole channels.
func readableLightness(chosen rgb, chosenHex string, up bool, target lookTarget) (string, error) {
	if target.met(chosen) {
		return chosenHex, nil
	}

	start := chosen.toOKLCH()
	at := func(lightness float64) (rgb, bool) {
		c := start
		c.l = lightness
		rounded, _, _ := parseLookColor(c.toRGB().hex())

		return rounded, target.met(rounded)
	}

	end := 1.0
	if !up {
		end = 0
	}

	const steps = 50
	before := start.l
	for step := 1; step <= steps; step++ {
		lightness := start.l + (end-start.l)*float64(step)/steps
		if _, ok := at(lightness); !ok {
			before = lightness
			continue
		}

		// Between the last that did not read and the first that does.
		found := lightness
		for range 16 {
			middle := (before + found) / 2
			if _, ok := at(middle); ok {
				found = middle
			} else {
				before = middle
			}
		}

		c, _ := at(found)

		return c.hex(), nil
	}

	return "", errNoReadableColor
}

// lookChoice is what somebody chose, every colour "#rrggbb" in lower case or
// "" for none.
type lookChoice struct {
	Name       string `json:"name,omitempty"`
	Background string `json:"background,omitempty"`
	Accent     string `json:"accent,omitempty"`
}

// empty is whether nothing is chosen.
func (c lookChoice) empty() bool {
	return c.Name == "" && c.Background == "" && c.Accent == ""
}

// lookColors are the colours a client draws, worked out from a choice.
type lookColors struct {
	Name          string `json:"name,omitempty"`
	NameOnDark    string `json:"nameOnDark,omitempty"`
	NameOnLight   string `json:"nameOnLight,omitempty"`
	Background    string `json:"background,omitempty"`
	Accent        string `json:"accent,omitempty"`
	AccentOnDark  string `json:"accentOnDark,omitempty"`
	AccentOnLight string `json:"accentOnLight,omitempty"`
	Text          string `json:"text,omitempty"`
}

// Why a choice cannot be drawn readably, each a sentence for the person.
var (
	errLookBackground        = errors.New("no text reads on that background")
	errLookBackgroundPicture = errors.New("no text reads on that background under a picture")
	errLookName              = errors.New("no lightness of that name colour reads on that background")
)

// rowSurfaces is what a row's text is read on, and whether the row is dark;
// none for a row with no background and no picture, which is the reader's
// own surface.
func rowSurfaces(background rgb, hasBackground, picture bool) ([]rgb, bool) {
	switch {
	case picture:
		return []rgb{scrimOver(background, 0), scrimOver(background, 255)}, background.luminance() < lookDarkBelow
	case hasBackground:
		return []rgb{background}, background.luminance() < lookDarkBelow
	default:
		return nil, false
	}
}

// deriveLook is the colours to draw for a choice, on a row with a picture
// behind it or without, or why there are none.
func deriveLook(choice lookChoice, picture bool) (lookColors, error) {
	colors := lookColors{Name: choice.Name, Background: choice.Background, Accent: choice.Accent}

	background, _, hasBackground := parseLookColor(choice.Background)
	if !hasBackground {
		background = lookBlack
	}
	rows, dark := rowSurfaces(background, hasBackground, picture)

	if len(rows) > 0 {
		order := []string{lookTextDark, lookTextLight}
		if dark {
			order = []string{lookTextLight, lookTextDark}
		}
		for _, candidate := range order {
			c, _, _ := parseLookColor(candidate)
			if readsOn(c, lookOnRow, rows) {
				colors.Text = candidate
				break
			}
		}
		if colors.Text == "" {
			if picture {
				return lookColors{}, errLookBackgroundPicture
			}

			return lookColors{}, errLookBackground
		}
	}

	// The variant drawn on the row is held to the row as well.
	onDark := lookTarget{surfaces: []rgb{lookBlack}, ratio: lookOnBlack}
	onLight := lookTarget{surfaces: []rgb{lookWhite}, ratio: lookOnWhite}
	nameOnDark, nameOnLight := onDark, onLight
	if dark {
		nameOnDark.rows = rows
	} else {
		nameOnLight.rows = rows
	}

	if name, hex, ok := parseLookColor(choice.Name); ok {
		var err error
		if colors.NameOnDark, err = readableLightness(name, hex, true, nameOnDark); err != nil {
			return lookColors{}, errLookName
		}
		if colors.NameOnLight, err = readableLightness(name, hex, false, nameOnLight); err != nil {
			return lookColors{}, errLookName
		}
	}

	if accent, hex, ok := parseLookColor(choice.Accent); ok {
		var err error
		if colors.AccentOnDark, err = readableLightness(accent, hex, true, onDark); err != nil {
			return lookColors{}, errLookName
		}
		if colors.AccentOnLight, err = readableLightness(accent, hex, false, onLight); err != nil {
			return lookColors{}, errLookName
		}
	}

	return colors, nil
}
