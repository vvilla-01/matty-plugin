package picclean

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
)

// A PNG is chunks, each with its length, its kind and a checksum (W3C, Portable
// Network Graphics, third edition). Kept are those that draw the picture or its
// animation, and say what its colors are. Text of every kind, EXIF but for which
// way up it is, the time, every chunk that isn't known, and what comes behind the
// end go.

const pngSignature = "\x89PNG\r\n\x1a\n"

// pngSmall is the chunks that are kept whole, and how long each can be. One of
// another length is no such chunk to any program that shows pictures.
var pngSmall = map[string]func(length uint32) bool{
	"PLTE": func(n uint32) bool { return n >= 3 && n <= 768 && n%3 == 0 },
	"tRNS": func(n uint32) bool { return n >= 1 && n <= 256 },
	"gAMA": exactly(4),
	"cHRM": exactly(32),
	"sRGB": exactly(1),
	"cICP": exactly(4),
	"mDCV": exactly(24),
	"cLLI": exactly(8),
	"sBIT": func(n uint32) bool { return n >= 1 && n <= 4 },
	"bKGD": func(n uint32) bool { return n == 1 || n == 2 || n == 6 },
	"pHYs": exactly(9),
	"acTL": exactly(8),
	"fcTL": exactly(26),
}

func exactly(length uint32) func(uint32) bool {
	return func(n uint32) bool { return n == length }
}

func cleanPNG(in *source, out *sink) error {
	drawn := false
	err := cleanChunks(in, out, &drawn)
	if errors.Is(err, errEnded) && drawn {
		// As much of it as there is.
		return nil
	}

	return err
}

func cleanChunks(in *source, out *sink, drawn *bool) error {
	signature, err := in.bytes(len(pngSignature))
	if err != nil {
		return err
	}
	if string(signature) != pngSignature {
		return ErrNotFollowed
	}
	if err := out.put(signature); err != nil {
		return err
	}

	turned := false
	for first := true; ; first = false {
		var head [8]byte
		if err := in.fill(head[:]); err != nil {
			return err
		}
		length, kind := binary.BigEndian.Uint32(head[:]), string(head[4:])
		if length > 1<<31-1 || !letters(kind) || first != (kind == "IHDR") {
			return ErrNotFollowed
		}

		fits, small := pngSmall[kind]
		switch {
		case kind == "IHDR":
			if length != 13 {
				return ErrNotFollowed
			}
			data, err := pngData(in, kind, length)
			if err == nil && data == nil {
				err = ErrNotFollowed
			}
			if err == nil {
				err = putPNG(out, kind, data)
			}
			if err != nil {
				return err
			}

		case kind == "IEND":
			if !*drawn {
				return ErrNotFollowed
			}

			return putPNG(out, kind, nil)

		case kind == "IDAT", kind == "fdAT":
			*drawn = *drawn || kind == "IDAT"
			if err := out.put(head[:]); err != nil {
				return err
			}
			if err := out.copy(in, int64(length)+4); err != nil {
				return err
			}

		case small && fits(length):
			data, err := pngData(in, kind, length)
			switch {
			case err != nil:
				return err
			case data != nil:
				if err := putPNG(out, kind, data); err != nil {
					return err
				}
			case kind == "PLTE":
				return ErrNotFollowed
			}

		case kind == "iCCP" && length <= maxProfile:
			data, err := pngData(in, kind, length)
			if err != nil {
				return err
			}
			if profile := cleanProfile(unpackedProfile(data)); profile != nil {
				if err := putPNG(out, kind, packedProfile(profile)); err != nil {
					return err
				}
			}

		case kind == "eXIf" && length <= maxExif && !turned:
			turned = true
			data, err := pngData(in, kind, length)
			if err != nil {
				return err
			}
			if orientation := orientationOf(data); orientation != upright {
				if err := putPNG(out, kind, orientationOnly(orientation)); err != nil {
					return err
				}
			}

		case kind[0] >= 'A' && kind[0] <= 'Z':
			// One the picture can't be shown without, by its name.
			return ErrNotFollowed

		default:
			if err := in.skip(int64(length) + 4); err != nil {
				return err
			}
		}
	}
}

func letters(kind string) bool {
	for i := range len(kind) {
		if c := kind[i] | 0x20; c < 'a' || c > 'z' {
			return false
		}
	}

	return true
}

// pngData is a chunk's data, or nil when its checksum is wrong and nobody would
// use it.
func pngData(in *source, kind string, length uint32) ([]byte, error) {
	data, err := in.bytes(int(length) + 4)
	if err != nil {
		return nil, err
	}
	data, said := data[:length], binary.BigEndian.Uint32(data[length:])
	if pngSum(kind, data) != said {
		return nil, nil
	}

	return data, nil
}

func putPNG(out *sink, kind string, data []byte) error {
	head := binary.BigEndian.AppendUint32(nil, uint32(len(data))) //nolint:gosec // never past maxProfile
	head = append(head, kind...)

	return out.put(head, data, binary.BigEndian.AppendUint32(nil, pngSum(kind, data)))
}

func pngSum(kind string, data []byte) uint32 {
	return crc32.Update(crc32.ChecksumIEEE([]byte(kind)), crc32.IEEETable, data)
}

// unpackedProfile is the color profile in an iCCP chunk, or nothing: its name,
// up to 79 letters, a zero, how it is packed (0), and the profile.
func unpackedProfile(data []byte) []byte {
	name, packed, found := bytes.Cut(data, []byte{0})
	if !found || len(name) > 79 || len(packed) < 1 || packed[0] != 0 {
		return nil
	}
	reader, err := zlib.NewReader(bytes.NewReader(packed[1:]))
	if err != nil {
		return nil
	}
	profile, err := io.ReadAll(io.LimitReader(reader, maxProfile+1))
	if err != nil || len(profile) > maxProfile {
		return nil
	}

	return profile
}

func packedProfile(profile []byte) []byte {
	packed := bytes.NewBufferString("ICC Profile\x00\x00")
	writer := zlib.NewWriter(packed)
	_, _ = writer.Write(profile) // nothing in memory can fail
	_ = writer.Close()

	return packed.Bytes()
}
