package varint

import (
	"math"
	"testing"
)

func TestRange(t *testing.T) {

	fn := func(i int64) {
		var b [MaxVarintLen]byte
		size := Encode(b[:], i)
		if size == 0 {
			t.Error("Encode returned size 0\n")
		}
		s := b[:size]

		val, size := Decode(s)
		if size == 0 {
			t.Error("Decode return size 0\n")
		}

		if i != val {
			t.Errorf("Encoded %d (%v) equals decoded %d\n", i, s, val)
		}
	}

	for i := int64(-10000); i <= 10000; i++ {
		fn(i)
	}

	fn(134342525)
	fn(10282934828342)
	fn(1028293482834200000)
}

// A number after the prefix for a negative one is read once, however many
// prefixes follow each other.
func TestARunOfNegativePrefixesIsNoNumber(t *testing.T) {
	if _, n := Decode([]byte{0xF8, 0x05}); n != 2 {
		t.Errorf("a negative number took %d bytes", n)
	}
	for _, b := range [][]byte{{0xF8}, {0xF8, 0xF8, 0x05}, make0xF8(1 << 20)} {
		if _, n := Decode(b); n != 0 {
			t.Errorf("%d bytes were read as a number", n)
		}
	}
}

func make0xF8(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = 0xF8
	}
	return b
}

func TestTheSmallestNumberHasNoEncoding(t *testing.T) {
	var b [MaxVarintLen]byte
	if n := Encode(b[:], math.MinInt64); n != 0 {
		t.Errorf("Encode returned size %d", n)
	}
	if n := Encode(b[:], -math.MaxInt64); n != 10 {
		t.Errorf("Encode returned size %d", n)
	}
}
