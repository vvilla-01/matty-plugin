package gifwebp

import (
	"bytes"
	"encoding/binary"
)

// checkWebP looks a WebP over whose maker is not believed: that it is one that moves, as large as its GIF,
// whole, and made of nothing but what is needed for that (RFC 9649). Its frames are not unpacked: a
// browser is as careful with this one as with the GIF it takes the place of.
func checkWebP(data []byte, width, height int) error {
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WEBP" ||
		int(binary.LittleEndian.Uint32(data[4:])) != len(data)-8 {
		return ErrFailed
	}

	rest := data[12:]
	head, ok := chunk(&rest, "VP8X")
	const moves, seeThrough = 0x02, 0x10
	if !ok || len(head) != 10 || head[0]&^seeThrough != moves || !bytes.Equal(head[1:4], []byte{0, 0, 0}) ||
		little24(head[4:])+1 != width || little24(head[7:])+1 != height {
		return ErrFailed
	}
	if about, ok := chunk(&rest, "ANIM"); !ok || len(about) != 6 {
		return ErrFailed
	}

	frames := 0
	for ; len(rest) > 0; frames++ {
		frame, ok := chunk(&rest, "ANMF")
		if !ok || len(frame) < 16 || frame[15]&^3 != 0 {
			return ErrFailed
		}
		x, y, w, h := little24(frame)*2, little24(frame[3:])*2, little24(frame[6:])+1, little24(frame[9:])+1
		if x+w > width || y+h > height {
			return ErrFailed
		}

		inside := frame[16:]
		_, _ = chunk(&inside, "ALPH")
		if _, ok := chunk(&inside, "VP8 "); !ok {
			if _, ok = chunk(&inside, "VP8L"); !ok {
				return ErrFailed
			}
		}
		if len(inside) > 0 {
			return ErrFailed
		}
	}
	// All its frames were the same, as it turned out.
	if frames < 2 {
		return ErrStill
	}

	return nil
}

// chunk takes the next chunk off rest, if it is of this kind and all there.
func chunk(rest *[]byte, kind string) ([]byte, bool) {
	data := *rest
	if len(data) < 8 || string(data[:4]) != kind {
		return nil, false
	}
	size := int(binary.LittleEndian.Uint32(data[4:]))
	if size > len(data)-8 {
		return nil, false
	}
	end := 8 + size
	if size%2 == 1 {
		if end == len(data) || data[end] != 0 {
			return nil, false
		}
		end++
	}
	*rest = data[end:]

	return data[8 : 8+size], true
}

func little24(data []byte) int { return int(data[0]) | int(data[1])<<8 | int(data[2])<<16 }
