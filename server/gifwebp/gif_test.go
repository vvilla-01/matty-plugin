package gifwebp

import (
	"bytes"
	"compress/lzw"
	"encoding/binary"
	"errors"
	"image/gif"
	"io"
	"math/rand/v2"
	"testing"

	"github.com/stretchr/testify/require"
)

// drawnGIF is a GIF as a test writes it: with everything the format has, right or wrong.
type drawnGIF struct {
	version       string
	width, height int
	palette       []byte
	loops         int // as the file says it, or -1 for not at all
	frames        []drawnFrame
	end           []byte
}

type drawnFrame struct {
	x, y, width, height int
	palette             []byte
	leaves              byte
	stays               int // in hundredths of a second
	transparent         int
	interlaced, plain   bool // plain has nothing said before it
	indexes             []byte
	bits                int
}

func (g *drawnGIF) bytes() []byte {
	var out bytes.Buffer
	number := func(n int) { _ = binary.Write(&out, binary.LittleEndian, uint16(n)) }
	colours := func(palette []byte) byte {
		if palette == nil {
			return 0
		}
		size := byte(0)
		for 3<<(size+1) < len(palette) {
			size++
		}

		return 0x80 | size
	}

	out.WriteString(g.version)
	number(g.width)
	number(g.height)
	out.Write([]byte{colours(g.palette), 0, 0})
	out.Write(g.palette)
	if g.loops >= 0 {
		out.WriteString("!\xff\x0bNETSCAPE2.0\x03\x01")
		number(g.loops)
		out.WriteByte(0)
	}
	for _, f := range g.frames {
		out.WriteString("!\xfe\x05hello\x00") // A remark.
		if !f.plain {
			flags, transparent := f.leaves<<2, byte(0)
			if f.transparent >= 0 {
				flags, transparent = flags|1, byte(f.transparent)
			}
			out.Write([]byte{'!', 0xf9, 4, flags})
			number(f.stays)
			out.Write([]byte{transparent, 0})
		}

		out.WriteByte(',')
		number(f.x)
		number(f.y)
		number(f.width)
		number(f.height)
		flags := colours(f.palette)
		if f.interlaced {
			flags |= 0x40
		}
		out.WriteByte(flags)
		out.Write(f.palette)

		var packed bytes.Buffer
		writer := lzw.NewWriter(&packed, lzw.LSB, f.bits)
		_, _ = writer.Write(f.indexes)
		_ = writer.Close()
		out.WriteByte(byte(f.bits))
		for rest := packed.Bytes(); len(rest) > 0; {
			n := min(len(rest), 255)
			out.WriteByte(byte(n))
			out.Write(rest[:n])
			rest = rest[n:]
		}
		out.WriteByte(0)
	}
	out.Write(g.end)

	return out.Bytes()
}

// anyGIF is one with a bit of everything, all of it right.
func anyGIF(random *rand.Rand, width, height, frames int) *drawnGIF {
	palette := func(bits int) []byte {
		out := make([]byte, 3<<bits)
		for i := range out {
			out[i] = byte(random.Uint32())
		}

		return out
	}

	const bits = 4
	g := &drawnGIF{version: "GIF89a", width: width, height: height, palette: palette(bits), loops: random.IntN(5) - 1, end: []byte(";")}
	for i := range frames {
		f := drawnFrame{
			width: 1 + random.IntN(width), height: 1 + random.IntN(height), leaves: byte(random.IntN(4)),
			stays: 2 + random.IntN(20), transparent: random.IntN(2<<bits) - 1<<bits, interlaced: random.IntN(2) == 0, bits: bits,
		}
		if f.transparent < 0 {
			f.transparent = -1
		}
		if i == 0 {
			f.width, f.height = width, height
		}
		f.x, f.y = random.IntN(width-f.width+1), random.IntN(height-f.height+1)
		if random.IntN(3) == 0 {
			f.palette = palette(bits)
		}
		f.indexes = make([]byte, f.width*f.height)
		for i := range f.indexes {
			f.indexes[i] = byte(random.IntN(1 << bits))
		}
		g.frames = append(g.frames, f)
	}

	return g
}

// slowly is what data shows, frame by frame, by the library's own reader and pixel by pixel.
func slowly(t *testing.T, data []byte) (seen [][]byte, stays []int) {
	t.Helper()

	read, err := gif.DecodeAll(bytes.NewReader(data))
	require.NoError(t, err)
	width, height := read.Config.Width, read.Config.Height
	canvas := make([]byte, width*height*4)
	for i, frame := range read.Image {
		before := bytes.Clone(canvas)
		where := frame.Bounds()
		for y := where.Min.Y; y < where.Max.Y; y++ {
			for x := where.Min.X; x < where.Max.X; x++ {
				if r, g, b, a := frame.At(x, y).RGBA(); a != 0 {
					copy(canvas[(y*width+x)*4:], []byte{byte(b >> 8), byte(g >> 8), byte(r >> 8), 255})
				}
			}
		}
		seen, stays = append(seen, bytes.Clone(canvas)), append(stays, read.Delay[i]*10)

		switch read.Disposal[i] {
		case gif.DisposalPrevious:
			canvas = before
		case gif.DisposalBackground:
			for y := where.Min.Y; y < where.Max.Y; y++ {
				for x := where.Min.X; x < where.Max.X; x++ {
					copy(canvas[(y*width+x)*4:], []byte{0, 0, 0, 0})
				}
			}
		}
	}

	return seen, stays
}

func TestAGIFIsSeenAsTheLibrarySeesIt(t *testing.T) {
	for seed := range uint64(300) {
		random := rand.New(rand.NewPCG(seed, 1))
		g := anyGIF(random, 1+random.IntN(40), 1+random.IntN(40), 1+random.IntN(8))
		data := g.bytes()
		seen, stays := slowly(t, data)

		r, err := newGIFReader(data)
		require.NoError(t, err)
		for i := range seen {
			took, err := r.next()
			require.NoError(t, err)
			require.Equal(t, stays[i], took)
			require.True(t, bytes.Equal(seen[i], r.canvas), "seed %d, frame %d", seed, i)
		}
		_, err = r.next()
		require.ErrorIs(t, err, io.EOF)

		want := g.loops + 1 // So often again.
		switch g.loops {
		case 0:
			want = 0
		case -1:
			want = 1
		}
		require.Equal(t, want, r.loops)
	}
}

func TestWhatIsSaidOfAFrame(t *testing.T) {
	g := anyGIF(rand.New(rand.NewPCG(1, 2)), 4, 4, 4)
	g.frames[0].stays, g.frames[1].stays, g.frames[2].stays, g.frames[3].plain = 0, 1, 2, true
	r, err := newGIFReader(g.bytes())
	require.NoError(t, err)
	for _, want := range []int{100, 100, 20, 100} {
		stays, err := r.next()
		require.NoError(t, err)
		require.Equal(t, want, stays)
	}
	require.Equal(t, gifFrame{
		x: g.frames[3].x, y: g.frames[3].y, width: g.frames[3].width, height: g.frames[3].height, stays: 100, transparent: -1,
	}, r.last, "nothing is left of what was said of the one before")
}

func TestAFrameThatIsTakenAwayTheOldWay(t *testing.T) {
	read := func(leaves byte) (seen [][]byte) {
		g := anyGIF(rand.New(rand.NewPCG(6, 6)), 9, 9, 4)
		g.frames[1].leaves, g.frames[2].leaves = leaves, leaves
		r, err := newGIFReader(g.bytes())
		require.NoError(t, err)
		for {
			if _, err := r.next(); err != nil {
				require.ErrorIs(t, err, io.EOF)
				return seen
			}
			seen = append(seen, bytes.Clone(r.canvas))
		}
	}
	require.Equal(t, read(3), read(4))
	require.NotEqual(t, read(3), read(1))
	require.Equal(t, read(1), read(0))
	require.Equal(t, read(1), read(5))
}

func TestABrokenGIFIsNotGuessedAt(t *testing.T) {
	good := func() *drawnGIF { return anyGIF(rand.New(rand.NewPCG(3, 3)), 8, 8, 3) }
	whole := good().bytes()

	for what, change := range map[string]func(g *drawnGIF){
		"another version":            func(g *drawnGIF) { g.version = "GIF88a" },
		"no width":                   func(g *drawnGIF) { g.width = 0 },
		"past the right edge":        func(g *drawnGIF) { g.frames[1].x = 8 },
		"past the bottom":            func(g *drawnGIF) { g.frames[1].height, g.frames[1].y = 8, 1 },
		"nothing wide":               func(g *drawnGIF) { g.frames[1].width = 0 },
		"too few pixels":             func(g *drawnGIF) { g.frames[1].indexes = g.frames[1].indexes[:3] },
		"a palette that isn't there": func(g *drawnGIF) { g.palette, g.frames = g.palette[:7], nil },
		"no palette at all":          func(g *drawnGIF) { g.palette, g.frames[1].palette = nil, nil },
		"a colour past the palette": func(g *drawnGIF) {
			g.frames[1].palette, g.frames[1].transparent = make([]byte, 3*8), 14
			g.frames[1].indexes[0] = 15
		},
		"no frame":                    func(g *drawnGIF) { g.frames = nil },
		"something else in its place": func(g *drawnGIF) { g.frames, g.end = nil, []byte("what?") },
	} {
		g := good()
		change(g)
		_, err := makeWebP(g.bytes())
		require.ErrorIs(t, err, ErrBroken, what)
	}

	for n := range whole {
		_, err := makeWebP(whole[:n])
		if !errors.Is(err, ErrBroken) && !errors.Is(err, ErrStill) {
			// It ended between two frames, and shows as many as it has.
			require.ErrorIs(t, err, ErrNoSmaller, n)
		}
	}
}

func TestAGIFPastALimit(t *testing.T) {
	large := &drawnGIF{version: "GIF89a", width: 65535, height: 65535}
	_, err := makeWebP(large.bytes())
	require.ErrorIs(t, err, ErrTooMuch)

	long := anyGIF(rand.New(rand.NewPCG(1, 1)), 2, 2, 200)
	for i := range long.frames {
		long.frames[i].stays = 65535
	}
	_, err = makeWebP(long.bytes())
	require.ErrorIs(t, err, ErrTooMuch)

	many := anyGIF(rand.New(rand.NewPCG(1, 1)), 1, 1, maxFrames+1)
	_, err = makeWebP(many.bytes())
	require.ErrorIs(t, err, ErrTooMuch)
}

func TestThePlaceOfTheTransparentColourMayBePastThePalette(t *testing.T) {
	g := anyGIF(rand.New(rand.NewPCG(3, 3)), 8, 8, 2)
	g.frames[1].palette, g.frames[1].transparent = make([]byte, 3*8), 14
	for i := range g.frames[1].indexes {
		g.frames[1].indexes[i] = 14
	}
	r, err := newGIFReader(g.bytes())
	require.NoError(t, err)
	for range 2 {
		_, err = r.next()
		require.NoError(t, err)
	}
}

// FuzzGIF has whatever it is given read, which may fail but not stop the program, or go on for ever.
func FuzzGIF(f *testing.F) {
	for seed := range uint64(20) {
		random := rand.New(rand.NewPCG(seed, 9))
		f.Add(anyGIF(random, 1+random.IntN(12), 1+random.IntN(12), 1+random.IntN(4)).bytes())
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		r, err := newGIFReader(data)
		if err != nil || r.width*r.height > 1<<16 {
			return
		}
		for range 100 {
			if _, err := r.next(); err != nil {
				return
			}
		}
	})
}
