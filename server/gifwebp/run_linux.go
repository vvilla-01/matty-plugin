//go:build amd64 || arm64

package gifwebp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"syscall"
	"time"
)

const (
	// thisProgram is the plugin's own file, also when a newer one has taken its place on the disk.
	thisProgram = "/proc/self/exe"

	// longestWait is how long a GIF may take by the clock. The process gives way to everything else, so on
	// a busy machine it is long in getting its time.
	longestWait = 10 * time.Minute

	// waitForPipes is how long after the end of the process what it wrote is waited for.
	waitForPipes = 5 * time.Second

	// exitOfGo is how a Go program ends that finds no more memory, among other things.
	exitOfGo = 2
)

// Make has a WebP made of the GIF that is read from gif, in a process of its own. It is for one at a
// time: nothing here counts them.
func Make(ctx context.Context, gif io.Reader) (Made, error) { return makeWith(ctx, thisProgram, gif) }

func makeWith(ctx context.Context, program string, gif io.Reader) (Made, error) {
	// The first bytes say how large the WebP has to be.
	head := make([]byte, 13)
	if _, err := io.ReadFull(gif, head); err != nil {
		return Made{}, ErrBroken
	}
	made := Made{}
	var err error
	if made.Width, made.Height, err = gifSize(head); err != nil {
		return Made{}, err
	}

	if need, free := roomFor(made.Width*made.Height), memoryFree("/proc", "/sys/fs/cgroup"); free < need {
		return Made{}, fmt.Errorf("%w: it takes %d MB of memory, and %d MB are free", ErrNotNow, need>>20, free>>20)
	}

	ctx, cancel := context.WithTimeout(ctx, longestWait)
	defer cancel()

	in := &countingReader{from: io.MultiReader(bytes.NewReader(head), io.LimitReader(gif, MaxGIF))}
	out := &boundedBuffer{most: MaxGIF / worthOf * worth, full: cancel}

	process := prepared(ctx, program, childName)
	process.Stdin, process.Stdout = in, out
	process.WaitDelay = waitForPipes

	err = process.Run()
	if state := process.ProcessState; state != nil {
		made.Took = state.UserTime() + state.SystemTime()
	}
	if err != nil || out.over {
		return made, ended(ctx, err, made.Took, out.over)
	}
	if !worthIt(int(in.read), out.Len()) {
		return made, ErrNoSmaller
	}
	if err := checkWebP(out.Bytes(), made.Width, made.Height); err != nil {
		return made, err
	}
	made.WebP = out.Bytes()

	return made, nil
}

// prepared is program as it is started: from nowhere in particular, and with nothing of the plugin's own
// environment, which can hold Mattermost's passwords. It has one processor, so that a GIF never takes more,
// and is told not to keep open what it would look that up in.
func prepared(ctx context.Context, program string, words ...string) *exec.Cmd {
	process := exec.CommandContext(ctx, program)
	process.Args = append([]string{childName}, words...)
	process.Dir = "/"
	process.Env = []string{"GOMAXPROCS=1", "GODEBUG=containermaxprocs=0,updatemaxprocs=0", "GOTRACEBACK=none"}

	return process
}

// ended is what the end of the process says of its GIF.
func ended(ctx context.Context, err error, took time.Duration, over bool) error {
	if over {
		return ErrFailed
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		// It didn't start: no process or no file number to spare, as a rule.
		return fmt.Errorf("%w: %w", ErrNotNow, err)
	}
	if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		switch {
		case status.Signal() == syscall.SIGSYS:
			return ErrStopped
		case status.Signal() == syscall.SIGKILL || took >= LongestTook-time.Second:
			// Out of time, or by the kernel for want of memory.
			return ErrTooMuch
		}

		return ErrFailed
	}

	code := exit.ExitCode()
	for _, known := range exits {
		if code == known.code {
			return known.err
		}
	}
	switch {
	case code == exitOfGo:
		return ErrTooMuch
	case code > exitNoLock && code < exitNoLock+20:
		return fmt.Errorf("%w (step %d)", ErrNoLock, code-exitNoLock)
	}

	return ErrFailed
}

type countingReader struct {
	from io.Reader
	read int64
}

func (c *countingReader) Read(into []byte) (int, error) {
	n, err := c.from.Read(into)
	c.read += int64(n)

	return n, err
}

// boundedBuffer takes so much and no more, and says when there was more.
type boundedBuffer struct {
	bytes.Buffer
	most int
	over bool
	full func()
}

func (b *boundedBuffer) Write(data []byte) (int, error) {
	if b.Len()+len(data) > b.most {
		b.over = true
		b.full()

		return 0, io.ErrShortWrite
	}

	return b.Buffer.Write(data)
}

// ReadFrom would go round that.
func (b *boundedBuffer) ReadFrom(from io.Reader) (int64, error) {
	return io.Copy(struct{ io.Writer }{b}, from)
}
