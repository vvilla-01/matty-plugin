package picclean

import (
	"bytes"
	"encoding/binary"
)

// A color profile says what a picture's numbers mean as colors. One that a
// monitor or a printer was measured for also says whose it is: the maker, the
// model, at times the serial number, and the day. So a profile is written anew,
// from what turns numbers into colors and nothing else (ICC.1:2022).

// maxProfile is the largest profile that is kept. Those of printing presses can
// have more than half of this, and most have a few hundred bytes.
const maxProfile = 4 << 20

// profilesAtATime is how many are taken apart at one time: a large one takes some
// times its size in memory, and some of the processor's.
var profilesAtATime = make(chan struct{}, 2)

// aloneWithProfile waits for a turn, and answers what gives it back.
func aloneWithProfile() (done func()) {
	profilesAtATime <- struct{}{}

	return func() { <-profilesAtATime }
}

const (
	profileHead     = 128
	profileMostTags = 200

	// profileOwn is more than what is put in every profile takes.
	profileOwn = 512
)

// profileTags is what is kept of a profile, and what each can be written as.
var profileTags = map[string]string{
	"wtpt": "XYZ ", "bkpt": "XYZ ", "lumi": "XYZ ",
	"rXYZ": "XYZ ", "gXYZ": "XYZ ", "bXYZ": "XYZ ",
	"rTRC": "curvpara", "gTRC": "curvpara", "bTRC": "curvpara", "kTRC": "curvpara",
	"chad": "sf32",
	"cicp": "cicp",
	"A2B0": "mft1mft2mAB ", "A2B1": "mft1mft2mAB ", "A2B2": "mft1mft2mAB ",
	"B2A0": "mft1mft2mBA ", "B2A1": "mft1mft2mBA ", "B2A2": "mft1mft2mBA ",
	"gamt": "mft1mft2mBA ",
}

// profileSpare is what programs that show pictures don't look at. One that is
// broken is left out, and the rest stays.
var profileSpare = map[string]bool{"bkpt": true, "lumi": true, "gamt": true}

// profileWhite is the light every profile is for, and how far off programs let
// it be, in 65536ths. They take no other.
var profileWhite = [3]int64{0xF6D6, 0x10000, 0xD32D}

const profileWhiteOff = 0x10000 / 100

// cleanProfile is profile as it may be kept, or nil when it is none that can be:
// the picture then has the colors of one without.
func cleanProfile(profile []byte) []byte {
	defer aloneWithProfile()()

	return rebuiltProfile(profile)
}

func rebuiltProfile(profile []byte) []byte {
	if len(profile) < profileHead+4 || len(profile) > maxProfile || string(profile[36:40]) != "acsp" {
		return nil
	}
	size := int64(binary.BigEndian.Uint32(profile))
	if size > int64(len(profile)) || size < profileHead+4 {
		return nil
	}
	profile = profile[:size]

	switch string(profile[12:16]) {
	case "mntr", "scnr", "prtr", "spac":
	default:
		return nil
	}
	for i, white := range profileWhite {
		off := int64(int32(binary.BigEndian.Uint32(profile[68+4*i:]))) - white //nolint:gosec // it is a signed number
		if off < -profileWhiteOff || off > profileWhiteOff {
			return nil
		}
	}
	tags := profile[profileHead+4:]
	count := int(binary.BigEndian.Uint32(profile[profileHead:]))
	if count < 1 || count > profileMostTags || len(tags) < 12*count {
		return nil
	}

	b := &profileBuilder{placed: map[[8]byte][2]uint32{}, data: make([]byte, 0, size+profileOwn)}
	version := profile[8]
	b.add("desc", profileWords(version, "Color profile", true))
	b.add("cprt", profileWords(version, "None", false))
	seen := map[string]bool{}
	for ; count > 0; count, tags = count-1, tags[12:] {
		name, place := string(tags[:4]), [8]byte(tags[4:12])
		from, long := int64(binary.BigEndian.Uint32(place[:])), int64(binary.BigEndian.Uint32(place[4:]))
		if from < profileHead || from+long > size {
			return nil
		}
		kinds, kept := profileTags[name]
		if !kept || seen[name] {
			continue
		}
		seen[name] = true

		// Several can be the same: they stay so.
		if at, found := b.placed[place]; found {
			b.tags = append(b.tags, profileTag{name, at})
			continue
		}
		element := profileElement(profile[from:from+long], kinds)
		if element == nil && profileSpare[name] {
			continue
		}
		if element == nil {
			return nil
		}
		// Places that overlap could make much of little.
		if int64(len(b.data)+len(element)) > size {
			return nil
		}
		b.add(name, element)
		b.placed[place] = b.tags[len(b.tags)-1].at
	}

	return b.build(profile)
}

type profileTag struct {
	name string
	at   [2]uint32 // from where the elements begin, and how long
}

type profileBuilder struct {
	tags   []profileTag
	placed map[[8]byte][2]uint32
	data   []byte
}

func (b *profileBuilder) add(name string, element []byte) {
	at := [2]uint32{uint32(len(b.data)), uint32(len(element))} //nolint:gosec // never past maxProfile
	b.tags = append(b.tags, profileTag{name, at})
	b.data = append(b.data, element...)
	for len(b.data)%4 != 0 {
		b.data = append(b.data, 0)
	}
}

func (b *profileBuilder) build(old []byte) []byte {
	head := profileHead + 4 + 12*len(b.tags)
	built := make([]byte, profileHead, head+len(b.data))
	binary.BigEndian.PutUint32(built, uint32(head+len(b.data))) //nolint:gosec // never past maxProfile and a little
	copy(built[8:12], old[8:12])                                // the version
	copy(built[12:24], old[12:24])                              // for what, from which numbers to which
	copy(built[24:36], []byte{7, 208, 0, 1, 0, 1})              // the first day of 2000
	copy(built[36:40], "acsp")
	copy(built[64:68], old[64:68]) // what to keep when a color can't be shown
	for i, white := range profileWhite {
		binary.BigEndian.PutUint32(built[68+4*i:], uint32(white)) //nolint:gosec // it is a small number
	}

	built = binary.BigEndian.AppendUint32(built, uint32(len(b.tags))) //nolint:gosec // never past profileMostTags
	for _, tag := range b.tags {
		built = append(built, tag.name...)
		built = binary.BigEndian.AppendUint32(built, uint32(head)+tag.at[0]) //nolint:gosec // as above
		built = binary.BigEndian.AppendUint32(built, tag.at[1])
	}

	return append(built, b.data...)
}

// profileElement is element as one of kinds, no longer than what it says it
// holds, or nil when it is none.
func profileElement(element []byte, kinds string) []byte {
	if len(element) < 12 {
		return nil
	}
	kind := string(element[:4])
	known := false
	for ; kinds != ""; kinds = kinds[4:] {
		known = known || kinds[:4] == kind
	}
	if !known {
		return nil
	}

	long := int64(len(element))
	need := long
	switch kind {
	case "XYZ ":
		need = 20
	case "cicp":
		need = 12
	case "sf32":
		need = 8 + 9*4
	case "curv":
		need = profileCurve(element)
	case "para":
		need = profileCurve(element)
	case "mAB ":
		return profileSteps(element, int(element[9]), int(element[8]))
	case "mBA ":
		return profileSteps(element, int(element[8]), int(element[9]))
	case "mft1", "mft2":
		if long < 52 {
			return nil
		}
		in, out, grid := int64(element[8]), int64(element[9]), int64(element[10])
		cells := out
		for range in {
			if cells *= grid; cells > long {
				return nil
			}
		}
		if kind == "mft1" {
			need = 48 + 256*in + cells + 256*out
		} else {
			before, after := int64(binary.BigEndian.Uint16(element[48:])), int64(binary.BigEndian.Uint16(element[50:]))
			need = 52 + 2*(before*in+cells+after*out)
		}
	}
	if need < 0 || need > long {
		return nil
	}

	return profileZeroed(element[:need])
}

// profileZeroed is a copy of element with nothing where nothing has to be.
func profileZeroed(element []byte) []byte {
	clean := bytes.Clone(element)
	clear(clean[4:8])
	switch string(clean[:4]) {
	case "para":
		clear(clean[10:12])
	case "mft1", "mft2":
		clean[11] = 0
	}

	return clean
}

// profileCurve is how long the curve is that curve begins with, or -1 when it is
// none. It may be longer than curve.
func profileCurve(curve []byte) int64 {
	if len(curve) < 12 {
		return -1
	}
	switch string(curve[:4]) {
	case "curv":
		return 12 + 2*int64(binary.BigEndian.Uint32(curve[8:]))
	case "para":
		params := []int64{1, 3, 4, 5, 7}
		if form := int(binary.BigEndian.Uint16(curve[8:])); form < len(params) {
			return 12 + 4*params[form]
		}
	}

	return -1
}

// profileSteps is an element of up to five steps, each at a place that it says:
// curves for the colors of the side that doesn't depend on the device (near of
// them), a matrix, curves again, a table, and curves for the device's (far).
func profileSteps(element []byte, near, far int) []byte {
	const head, most = 32, 15
	if len(element) < head || near < 1 || near > most || far < 1 || far > most {
		return nil
	}

	clean := make([]byte, head, len(element)+3)
	copy(clean, element[:4])
	copy(clean[8:10], element[8:10])

	curves := func(count int) func([]byte) []byte {
		return func(from []byte) []byte { return profileCurves(from, count) }
	}
	matrix := func(from []byte) []byte {
		if len(from) < 48 {
			return nil
		}

		return from[:48]
	}
	grid := func(from []byte) []byte { return profileGrid(from, int(element[8]), int(element[9])) }

	// Two rows of as many curves can be the same one.
	type row struct {
		from   uint32
		curves int
	}
	placed := map[row]uint32{}
	for step, take := range []struct {
		curves int
		part   func([]byte) []byte
	}{{near, curves(near)}, {0, matrix}, {near, curves(near)}, {0, grid}, {far, curves(far)}} {
		from := binary.BigEndian.Uint32(element[12+4*step:])
		if from == 0 {
			if step == 0 {
				return nil // the one there has to be
			}

			continue
		}
		if from < head || int64(from) > int64(len(element)) {
			return nil
		}

		at, found := placed[row{from, take.curves}]
		if !found || take.curves == 0 {
			part := take.part(element[from:])
			if part == nil || len(clean)+len(part) > cap(clean) {
				return nil
			}
			at = uint32(len(clean)) //nolint:gosec // never past maxProfile
			placed[row{from, take.curves}] = at
			clean = append(clean, part...)
		}
		binary.BigEndian.PutUint32(clean[12+4*step:], at)
	}

	return clean
}

// profileCurves is the row of count curves that from begins with, each made
// up to a length that four divides, or nil when they aren't there.
func profileCurves(from []byte, count int) []byte {
	row := []byte{}
	for range count {
		need := profileCurve(from)
		if need < 0 || need > int64(len(from)) {
			return nil
		}
		row = append(row, profileZeroed(from[:need])...)
		row = append(row, make([]byte, -need&3)...)
		from = from[min((need+3)&^3, int64(len(from))):]
	}

	return row
}

// profileGrid is the table that from begins with, or nil when it isn't there: how
// many places it has for each of in colors, how many bytes a number has, and out
// numbers for each place.
func profileGrid(from []byte, in, out int) []byte {
	const head = 20
	if len(from) < head || from[16] < 1 || from[16] > 2 {
		return nil
	}
	cells := int64(out) * int64(from[16])
	for _, places := range from[:in] {
		if cells *= int64(places); cells < 1 || cells > int64(len(from)) {
			return nil
		}
	}
	if head+cells > int64(len(from)) {
		return nil
	}

	table := make([]byte, head, head+cells+3)
	copy(table, from[:in])
	table[16] = from[16]
	table = append(table, from[head:head+cells]...)

	return append(table, make([]byte, -cells&3)...)
}

// profileWords is a few words as a profile of version has them: every one needs
// a description and a word on who may use it.
func profileWords(version byte, words string, description bool) []byte {
	if version >= 4 {
		element := []byte("mluc\x00\x00\x00\x00\x00\x00\x00\x01\x00\x00\x00\x0cenUS\x00\x00\x00\x00\x00\x00\x00\x1c")
		element[23] = byte(2 * len(words))
		for i := range len(words) {
			element = append(element, 0, words[i])
		}

		return element
	}
	if !description {
		return append([]byte("text\x00\x00\x00\x00"), words+"\x00"...)
	}
	element := append([]byte("desc\x00\x00\x00\x00\x00\x00\x00"), byte(len(words)+1))
	element = append(element, words+"\x00"...)

	return append(element, make([]byte, 4+4+2+1+67)...)
}
