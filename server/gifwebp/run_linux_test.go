//go:build amd64 || arm64

package gifwebp

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
	"testing/iotest"
	"time"

	"github.com/stretchr/testify/require"
)

func makeOf(t *testing.T, gif []byte) (Made, error) {
	t.Helper()

	return makeWith(t.Context(), program, bytes.NewReader(gif))
}

func TestAGIFIsMadeAWebPInAProcessOfItsOwn(t *testing.T) {
	gif := movingGIF(200, 120, 20).bytes()
	here, err := makeWebP(gif)
	require.NoError(t, err)

	made, err := makeOf(t, gif)
	require.NoError(t, err)
	require.Equal(t, here, made.WebP, "the same as without the lock")
	require.Equal(t, 200, made.Width)
	require.Equal(t, 120, made.Height)
	require.Positive(t, made.Took)
	require.Less(t, made.Took, LongestTook)

	// However it comes in.
	made, err = makeWith(t.Context(), program, iotest.HalfReader(bytes.NewReader(gif)))
	require.NoError(t, err)
	require.Equal(t, here, made.WebP)
}

func TestWhyThereIsNoWebP(t *testing.T) {
	still := movingGIF(200, 120, 1).bytes()
	torn := movingGIF(200, 120, 3).bytes()
	noise := anyGIF(rand.New(rand.NewPCG(4, 4)), 60, 60, 6).bytes()
	large := (&drawnGIF{version: "GIF89a", width: 65535, height: 65535}).bytes()
	huge := append(movingGIF(200, 120, 3).bytes(), make([]byte, MaxGIF)...)

	for what, one := range map[string]struct {
		gif  []byte
		want error
	}{
		"nothing": {nil, ErrBroken}, "no GIF": {[]byte("<html>and so on</html>"), ErrBroken}, "still": {still, ErrStill},
		"torn": {torn[:len(torn)-300], ErrBroken}, "noise": {noise, ErrNoSmaller}, "too large": {large, ErrTooMuch},
		"too long": {huge, ErrTooMuch},
	} {
		made, err := makeOf(t, one.gif)
		require.ErrorIs(t, err, one.want, what)
		require.Empty(t, made.WebP, what)
	}
}

func TestAGIFThatNeverEndsIsEnded(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()

	never, writer, err := os.Pipe()
	require.NoError(t, err)
	defer never.Close()
	defer writer.Close()
	_, err = writer.Write(movingGIF(64, 48, 3).bytes()[:100])
	require.NoError(t, err)

	began := time.Now()
	go func() {
		<-ctx.Done()
		_ = never.SetReadDeadline(time.Now())
	}()
	_, err = makeWith(ctx, program, never)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Less(t, time.Since(began), waitForPipes+5*time.Second)
}

func TestNothingOfTheEnvironmentGoesAlong(t *testing.T) {
	t.Setenv("MM_SQLSETTINGS_DATASOURCE", "postgres://mmuser:secret@db")
	for _, said := range prepared(t.Context(), program, childName).Env {
		require.NotContains(t, said, "secret")
	}
	require.Equal(t, []string{childName, childName}, prepared(t.Context(), program, childName).Args)
}

func TestTheAnswerIsBounded(t *testing.T) {
	stopped := false
	out := &boundedBuffer{most: 10, full: func() { stopped = true }}
	n, err := io.Copy(out, bytes.NewReader(make([]byte, 10)))
	require.NoError(t, err)
	require.EqualValues(t, 10, n)
	require.False(t, stopped || out.over)

	_, err = io.Copy(out, bytes.NewReader(make([]byte, 1)))
	require.Error(t, err)
	require.True(t, stopped && out.over)
	require.Equal(t, 10, out.Len())
}

func TestTheSizeIsTakenFromTheGIF(t *testing.T) {
	head := make([]byte, 13)
	copy(head, "GIF89a")
	binary.LittleEndian.PutUint16(head[6:], 640)
	binary.LittleEndian.PutUint16(head[8:], 480)
	width, height, err := gifSize(head)
	require.NoError(t, err)
	require.Equal(t, 640, width)
	require.Equal(t, 480, height)
}

// Whatever the process does, the plugin is done with it in time, and has nothing of it left.
func TestAProcessThatDoesAsItLikes(t *testing.T) {
	gif := movingGIF(64, 48, 3).bytes()
	open := func() int {
		entries, err := os.ReadDir("/proc/self/fd")
		require.NoError(t, err)

		return len(entries)
	}
	before := open()

	for what, one := range map[string]struct {
		script string
		want   error
	}{
		"writes without end":         {"exec cat /dev/zero", ErrFailed},
		"writes something else":      {"echo '<html>'", ErrFailed},
		"writes nothing":             {"exit 0", ErrFailed},
		"ends as nobody expects":     {"exit 99", ErrFailed},
		"never ends":                 {"exec sleep 100", context.DeadlineExceeded},
		"never ends and says so":     {"exec sleep 100 >&- <&-", context.DeadlineExceeded},
		"leaves somebody at its end": {"sleep 20 & exit 0", nil},
	} {
		script := filepath.Join(t.TempDir(), "program")
		require.NoError(t, os.WriteFile(script, []byte("#!/bin/sh\n"+one.script+"\n"), 0o700)) //nolint:gosec // a program

		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		began := time.Now()
		made, err := makeWith(ctx, script, bytes.NewReader(gif))
		cancel()
		require.Error(t, err, what)
		if one.want != nil {
			require.ErrorIs(t, err, one.want, what)
		}
		require.Empty(t, made.WebP, what)
		require.Less(t, time.Since(began), waitForPipes+3*time.Second, what)
	}
	require.Equal(t, before, open())
}
