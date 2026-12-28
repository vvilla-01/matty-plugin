//go:build amd64 || arm64

package gifwebp

import (
	"errors"
	"io"
	"os"
	"runtime/debug"

	"golang.org/x/sys/unix"
)

// childName is the one word the process that reads a GIF is started with. Mattermost starts the plugin
// with none.
const childName = "matty-gif-to-webp"

// memoryForGo is when the process starts clearing up after itself in earnest, well below what the lock
// lets it have.
const memoryForGo = 384 << 20

// How it ends, and what each means. Anything else is a process that was ended.
var exits = []struct {
	code int
	err  error
}{{0, nil}, {21, ErrFailed}, {22, ErrStill}, {23, ErrBroken}, {24, ErrTooMuch}, {25, ErrNoSmaller}}

const (
	exitFailed = 21

	// exitNoLock and what is above it: which step of the lock could not be done.
	exitNoLock = 40
)

// Child is the process that makes a WebP of a GIF, when that is what this program was started for, and
// then doesn't come back: the first thing in main, before anything else is opened or begun.
//
// The GIF is what it reads, the WebP what it writes, and how it ends is all else it says. It locks itself
// up, for good, before it reads the first byte.
func Child() {
	if len(os.Args) != 2 || os.Args[1] != childName {
		return
	}
	if step := lock(lockSeconds); step != 0 {
		os.Exit(exitNoLock + step)
	}
	os.Exit(child())
}

func child() (code int) {
	// A fault in reading a GIF is a GIF that can't be read.
	defer func() {
		if recover() != nil {
			code = exitFailed
		}
	}()

	debug.SetMemoryLimit(memoryForGo)

	var made []byte
	gif, err := io.ReadAll(io.LimitReader(pipe(unix.Stdin), MaxGIF+1))
	switch {
	case err != nil:
		err = ErrFailed
	case len(gif) > MaxGIF:
		err = ErrTooMuch
	default:
		made, err = makeWebP(gif)
	}
	if err == nil && pipe(unix.Stdout).write(made) != nil {
		err = ErrFailed
	}
	for _, exit := range exits {
		if errors.Is(err, exit.err) {
			return exit.code
		}
	}

	return exitFailed
}

// pipe is an end of a pipe by its number, read and written and nothing else: the library's own files ask
// the kernel for more than that.
type pipe int

func (p pipe) Read(into []byte) (int, error) {
	for {
		n, err := unix.Read(int(p), into)
		switch {
		case errors.Is(err, unix.EINTR):
			continue
		case err != nil:
			return 0, err
		case n == 0 && len(into) > 0:
			return 0, io.EOF
		}

		return n, nil
	}
}

func (p pipe) write(data []byte) error {
	for len(data) > 0 {
		n, err := unix.Write(int(p), data)
		if err != nil && !errors.Is(err, unix.EINTR) {
			return err
		}
		data = data[max(n, 0):]
	}

	return nil
}
