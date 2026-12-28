package gifwebp

import (
	"bytes"
	"encoding/binary"
	"math/rand/v2"
	"testing"

	"github.com/stretchr/testify/require"
)

// movingGIF is a large plain picture with a square moving over it: much smaller as a WebP, and with
// colours a test can look for.
func movingGIF(width, height, frames int) *drawnGIF {
	g := &drawnGIF{version: "GIF89a", width: width, height: height, loops: 0, end: []byte(";")}
	g.palette = []byte{0, 0, 0, 255, 255, 255, 200, 30, 30, 30, 30, 200}
	random := rand.New(rand.NewPCG(5, 5))
	ground := make([]byte, width*height)
	for y := range height {
		for x := range width {
			ground[y*width+x] = byte(random.IntN(2))
		}
	}
	for i := range frames {
		f := drawnFrame{width: width, height: height, stays: 5, transparent: -1, bits: 2, indexes: append([]byte{}, ground...)}
		for y := range height / 4 {
			for x := range width / 4 {
				f.indexes[(y+i)%height*width+(x+i)%width] = 2
			}
		}
		g.frames = append(g.frames, f)
	}

	return g
}

// told is what a WebP says of itself: how often it plays, and how long each frame is shown.
func told(t *testing.T, webp []byte) (loops int, stays []int) {
	t.Helper()

	rest := webp[12:]
	_, ok := chunk(&rest, "VP8X")
	require.True(t, ok)
	about, ok := chunk(&rest, "ANIM")
	require.True(t, ok)
	for len(rest) > 0 {
		frame, ok := chunk(&rest, "ANMF")
		require.True(t, ok)
		stays = append(stays, little24(frame[12:]))
	}

	return int(binary.LittleEndian.Uint16(about[4:])), stays
}

func TestAWebPPlaysAsLongAndAsOften(t *testing.T) {
	g := movingGIF(64, 48, 12)
	for i := range g.frames {
		g.frames[i].stays = 3 + i
	}
	for said, want := range map[int]int{-1: 1, 0: 0, 1: 2, 7: 8, 65535: 65535} {
		g.loops = said
		made, err := makeWebP(g.bytes())
		require.NoError(t, err)
		require.NoError(t, checkWebP(made, 64, 48))
		loops, stays := told(t, made)
		require.Equal(t, want, loops, said)
		require.Equal(t, []int{30, 40, 50, 60, 70, 80, 90, 100, 110, 120, 130, 140}, stays)
	}
}

func TestHowOftenItPlaysMayBeSaidLast(t *testing.T) {
	g := movingGIF(64, 48, 3)
	g.loops = 5
	g.end = []byte("!\xff\x0bNETSCAPE2.0\x03\x01\x00\x00\x00;")
	made, err := makeWebP(g.bytes())
	require.NoError(t, err)
	loops, _ := told(t, made)
	require.Zero(t, loops, "for ever")
}

// What it looks like was compared with the GIF by another reader, Pillow's: without this, the start of a
// fade stood in squares over its end.
func TestSmallStepsAddUp(t *testing.T) {
	require.Equal(t, 5, unseen, "for a quality of 75")

	const width, height = 21, 13
	shown, now := make([]byte, width*height*4), make([]byte, width*height*4)
	for i := range now {
		now[i] = 200
	}
	takeOver(shown, now, width, height)
	require.Equal(t, now, shown)

	changes := 0
	for range 100 {
		for i := range now {
			if i%4 != 3 {
				now[i]--
			}
		}
		before := bytes.Clone(shown)
		takeOver(shown, now, width, height)
		if !bytes.Equal(before, shown) {
			require.Equal(t, now, shown)
			changes++
		}
		for i := range now {
			require.InDelta(t, now[i], shown[i], float64(unseen))
		}
	}
	require.Equal(t, 100/(unseen+1), changes)

	// One pixel takes along what is in its square, but no more than the box around all changes.
	takeOver(shown, now, width, height)
	before := bytes.Clone(shown)
	for i := range now {
		now[i]++
	}
	at := (9*width + 17) * 4
	now[at] = 0
	takeOver(shown, now, width, height)
	for y := range height {
		for x := range width {
			i, want := (y*width+x)*4, before
			if (y == 8 || y == 9) && (x == 16 || x == 17) {
				want = now
			}
			require.Equal(t, want[i:i+4], shown[i:i+4], "%d,%d", x, y)
		}
	}
}

// The encoder takes only the box around all changes. What is outside has to add up too, also in a square
// that is partly inside.
func TestAMarginFadesWithThePicture(t *testing.T) {
	const side, margin = 64, 4
	shown, now, kept := make([]byte, side*side*4), make([]byte, side*side*4), make([]byte, side*side*4)
	for frame := range 80 {
		for i := range now {
			x, y := i/4%side, i/4/side
			switch inside := min(x, y) >= margin && max(x, y) < side-margin; {
			case i%4 == 3:
				now[i] = 255
			case inside:
				now[i] = byte(40 + (x/3+y/3+frame)%2*160)
			default:
				now[i] = byte(250 - 3*frame)
			}
		}

		before := bytes.Clone(shown)
		takeOver(shown, now, side, side)
		box := changes(before, shown, side, side)
		for y := box.Min.Y; y < box.Max.Y; y++ {
			from, to := (y*side+box.Min.X)*4, (y*side+box.Max.X)*4
			copy(kept[from:to], shown[from:to])
		}
		for i := range now {
			require.InDelta(t, now[i], kept[i], float64(unseen))
		}
	}
}

func TestAGIFThatStandsStill(t *testing.T) {
	one := movingGIF(64, 48, 1)
	_, err := makeWebP(one.bytes())
	require.ErrorIs(t, err, ErrStill)

	// Frames enough, and all of them the same.
	same := movingGIF(64, 48, 1)
	for range 5 {
		same.frames = append(same.frames, same.frames[0])
	}
	made, err := makeWebP(same.bytes())
	if err == nil {
		err = checkWebP(made, 64, 48)
	}
	require.Error(t, err)
}

func TestAWebPThatIsntOne(t *testing.T) {
	made, err := makeWebP(movingGIF(64, 48, 4).bytes())
	require.NoError(t, err)
	require.NoError(t, checkWebP(made, 64, 48))

	require.Error(t, checkWebP(made, 64, 47))
	require.Error(t, checkWebP(made, 63, 48))
	require.Error(t, checkWebP(nil, 64, 48))
	require.Error(t, checkWebP([]byte("<!doctype html><script>alert(1)</script>"), 64, 48))
	for n := range made {
		require.Error(t, checkWebP(made[:n], 64, 48), n)
	}
	require.Error(t, checkWebP(append(append([]byte{}, made...), 0, 0), 64, 48), "more than it says")

	// As long as it says, with something in it that has no business there.
	with := func(at int, chunk string) []byte {
		out := append(append(append([]byte{}, made[:at]...), chunk...), made[at:]...)
		binary.LittleEndian.PutUint32(out[4:], uint32(len(out)-8))

		return out
	}
	require.Error(t, checkWebP(with(len(made), "EXIF\x02\x00\x00\x00hi"), 64, 48))
	require.Error(t, checkWebP(with(30, "XMP \x02\x00\x00\x00hi"), 64, 48))
	for flag := range 8 {
		said := append([]byte{}, made...)
		said[20] ^= 1 << flag
		if err := checkWebP(said, 64, 48); flag != 4 {
			require.Error(t, err, flag)
		}
	}
}
