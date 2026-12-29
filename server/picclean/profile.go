package picclean

import (
	"encoding/binary"
)

// A color profile says what a picture's numbers mean as colors. One that a
// monitor or a printer was measured for also says whose it is: the maker, the
// model, at times the serial number, and the day. So a profile is written anew,
// from what turns numbers into colors and nothing else (ICC.1:2022).

// maxProfile is the largest profile that is kept. Those of printing presses
// are half of this, and most have a few hundred bytes.
const maxProfile = 2 << 20

const (
	profileHead     = 128
	profileMostTags = 200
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

// cleanProfile is profile as it may be kept, or nil when it is none that can be:
// the picture then has the colors of one without.
func cleanProfile(profile []byte) []byte {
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
	tags := profile[profileHead+4:]
	count := int(binary.BigEndian.Uint32(profile[profileHead:]))
	if count < 1 || count > profileMostTags || len(tags) < 12*count {
		return nil
	}

	b := &profileBuilder{placed: map[[8]byte][2]uint32{}}
	version := profile[8]
	b.add("desc", profileWords(version, "Color profile", true))
	b.add("cprt", profileWords(version, "None", false))
	seen := map[string]bool{}
	for ; count > 0; count, tags = count-1, tags[12:] {
		name := string(tags[:4])
		kinds, kept := profileTags[name]
		if !kept || seen[name] {
			continue
		}
		seen[name] = true

		// Several can be the same: they stay so.
		place := [8]byte(tags[4:12])
		if at, found := b.placed[place]; found {
			b.tags = append(b.tags, profileTag{name, at})
			continue
		}
		from, long := int64(binary.BigEndian.Uint32(place[:])), int64(binary.BigEndian.Uint32(place[4:]))
		if from < profileHead || from+long > size {
			return nil
		}
		element := profileElement(profile[from:from+long], kinds)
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
	copy(built[68:80], []byte{0, 0, 0xF6, 0xD6, 0, 1, 0, 0, 0, 0, 0xD3, 0x2D})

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
		need = 12 + 2*int64(binary.BigEndian.Uint32(element[8:]))
	case "para":
		params := []int64{1, 3, 4, 5, 7}
		form := int(binary.BigEndian.Uint16(element[8:]))
		if form >= len(params) {
			return nil
		}
		need = 12 + 4*params[form]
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
	if need > long {
		return nil
	}
	clean := append([]byte{}, element[:need]...)
	copy(clean[4:8], []byte{0, 0, 0, 0})

	return clean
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
