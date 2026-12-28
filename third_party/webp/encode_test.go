package webp

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"testing"
)

// drawn is a picture with something in it: a slope of colour and a square on it.
func drawn(width, height int, alpha uint8) *image.NRGBA {
	picture := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			pixel := color.NRGBA{R: uint8(x * 255 / width), G: uint8(y * 255 / height), B: 90, A: 255}
			if x > width/4 && x < width/2 && y > height/4 && y < height/2 {
				pixel = color.NRGBA{R: 230, G: 40, B: 20, A: alpha}
			}
			picture.SetNRGBA(x, y, pixel)
		}
	}

	return picture
}

// The size of a WebP with no transparency, from its own header (RFC 9649, 2.5).
func sizeOf(t *testing.T, data []byte) (int, int) {
	t.Helper()

	if len(data) < 30 || !bytes.Equal(data[:4], []byte("RIFF")) || !bytes.Equal(data[8:16], []byte("WEBPVP8 ")) {
		t.Fatalf("not a plain lossy WebP: %q", data[:min(len(data), 16)])
	}
	if int(binary.LittleEndian.Uint32(data[4:]))+8 != len(data) {
		t.Fatalf("it says it is %d bytes and is %d", binary.LittleEndian.Uint32(data[4:])+8, len(data))
	}

	return int(binary.LittleEndian.Uint16(data[26:]) & 0x3fff), int(binary.LittleEndian.Uint16(data[28:]) & 0x3fff)
}

func TestEncode(t *testing.T) {
	picture := drawn(161, 90, 255)

	small, err := Encode(picture, 20)
	if err != nil {
		t.Fatal(err)
	}
	large, err := Encode(picture, 95)
	if err != nil {
		t.Fatal(err)
	}
	if len(small) >= len(large) {
		t.Fatalf("quality changes nothing: %d and %d bytes", len(small), len(large))
	}
	if width, height := sizeOf(t, large); width != 161 || height != 90 {
		t.Fatalf("%d × %d", width, height)
	}
}

// A part of a larger picture is made as the same pixels on their own would be.
func TestEncodeAPartOfAPicture(t *testing.T) {
	whole := drawn(200, 120, 255)
	part := whole.SubImage(image.Rect(40, 20, 140, 100))

	alone := image.NewNRGBA(image.Rect(0, 0, 100, 80))
	for y := range 80 {
		for x := range 100 {
			alone.SetNRGBA(x, y, whole.NRGBAAt(x+40, y+20))
		}
	}

	of, err := Encode(part, 80)
	if err != nil {
		t.Fatal(err)
	}
	on, err := Encode(alone, 80)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(of, on) {
		t.Fatal("the part is not the same picture")
	}
}

func TestEncodeKeepsTransparency(t *testing.T) {
	data, err := Encode(drawn(64, 64, 100), 80)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data[:64], []byte("VP8X")) || !bytes.Contains(data, []byte("ALPH")) {
		t.Fatal("no transparency in it")
	}
}

func TestEncodeRefusesASizeItCannotMake(t *testing.T) {
	for _, bounds := range []image.Rectangle{{}, image.Rect(0, 0, MaxSide+1, 1), image.Rect(0, 0, 1, MaxSide+1)} {
		if _, err := Encode(image.NewUniform(color.Black), 80); err == nil {
			t.Fatal("a picture without an end was made")
		}
		if _, err := Encode(&image.NRGBA{Rect: bounds}, 80); err == nil {
			t.Fatalf("%v was made", bounds)
		}
	}
}
