package avif

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"testing"
	"time"
)

func TestMake(t *testing.T) {
	maker, err := New(t.Context())
	if err != nil {
		t.Skipf("this machine has no AVIF encoder: %v", err)
	}
	defer func() {
		if err := maker.Close(context.Background()); err != nil {
			t.Error(err)
		}
	}()

	picture := image.NewNRGBA(image.Rect(10, 10, 171, 100))
	for y := 10; y < 100; y++ {
		for x := 10; x < 171; x++ {
			picture.SetNRGBA(x, y, color.NRGBA{R: uint8(x), G: uint8(y * 2), B: uint8(x * y), A: 255})
		}
	}

	small, err := maker.Make(t.Context(), picture, 20, 8)
	if err != nil {
		t.Fatal(err)
	}
	large, err := maker.Make(t.Context(), picture, 90, 8)
	if err != nil {
		t.Fatal(err)
	}
	if len(small) >= len(large) {
		t.Fatalf("quality changes nothing: %d and %d bytes", len(small), len(large))
	}
	if !bytes.Equal(large[4:12], []byte("ftypavif")) {
		t.Fatalf("not an AVIF: %q", large[:12])
	}
	// Its size, in the box that says it (ISO/IEC 23008-12, 6.5.3).
	if at := bytes.Index(large, []byte("ispe")); at < 0 || !bytes.Equal(large[at+8:at+16], []byte{0, 0, 0, 161, 0, 0, 0, 90}) {
		t.Fatal("it does not say it is 161 × 90")
	}

	if _, err := maker.Make(t.Context(), image.NewUniform(color.Black), 60, 8); err == nil {
		t.Fatal("a picture without an end was made")
	}

	// One that is not done in time ends, and the next is made as ever.
	brief, stop := context.WithTimeout(t.Context(), 5*time.Millisecond)
	defer stop()
	if _, err := maker.Make(brief, image.NewNRGBA(image.Rect(0, 0, 2048, 2048)), 60, 0); err == nil {
		t.Fatal("it was made in no time")
	}
	if _, err := maker.Make(t.Context(), picture, 20, 8); err != nil {
		t.Fatal(err)
	}

	// So does one there is not enough memory for.
	if _, err := maker.Make(t.Context(), image.NewNRGBA(image.Rect(0, 0, maxSide, maxSide)), 60, 8); err == nil {
		t.Fatal("it was made in 512 MB")
	}
	if again, err := maker.Make(t.Context(), picture, 20, 8); err != nil || !bytes.Equal(again, small) {
		t.Fatalf("the next one came out otherwise: %v", err)
	}
}
