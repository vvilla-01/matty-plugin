//go:build amd64 || arm64

package gifwebp

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// program is what is started to read a GIF: this very test, or, where that is built with C (go test
// does so by itself, the race detector always), whose threads need more of the kernel than the lock leaves,
// the same without, as the Makefile builds the plugin.
var program = thisProgram

func TestMain(m *testing.M) {
	Child()
	if len(os.Args) == 3 && os.Args[1] == "try" {
		try(os.Args[2])
	}
	os.Exit(testAll(m))
}

func testAll(m *testing.M) int {
	if withC {
		dir, err := os.MkdirTemp("", "gifwebp")
		if err != nil {
			panic(err)
		}
		defer os.RemoveAll(dir)
		program = filepath.Join(dir, "plain")
		build := exec.Command("go", "test", "-c", "-o", program, ".")
		build.Env = append(os.Environ(), "CGO_ENABLED=0")
		if said, err := build.CombinedOutput(); err != nil {
			panic(string(said))
		}
	}

	return m.Run()
}

// attempts is what a process that somebody's GIF has taken over might try.
var attempts = map[string]func() error{
	"nothing": func() error { return nil },
	"open a file": func() error {
		_, err := unix.Openat(unix.AT_FDCWD, "/etc/passwd", unix.O_RDONLY, 0)
		return err
	},
	"write a file": func() error {
		_, err := unix.Openat(unix.AT_FDCWD, "/tmp/gifwebp", unix.O_CREAT|unix.O_WRONLY, 0o600)
		return err
	},
	"open with openat2": func() error {
		_, err := unix.Openat2(unix.AT_FDCWD, "/etc/passwd", &unix.OpenHow{})
		return err
	},
	"connect": func() error {
		_, err := net.DialTimeout("tcp", "127.0.0.1:80", time.Second)
		return err
	},
	"make a socket": func() error {
		_, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM, 0)
		return err
	},
	"start a program":  func() error { return exec.Command("/bin/true").Run() },
	"become a program": func() error { return unix.Exec("/bin/true", []string{"true"}, nil) },
	"fork": func() error {
		_, _, errno := unix.RawSyscall6(unix.SYS_CLONE, uintptr(unix.SIGCHLD), 0, 0, 0, 0, 0)
		return errno
	},
	"start a thread in a world of its own": func() error {
		_, _, errno := unix.RawSyscall6(unix.SYS_CLONE, unix.CLONE_VM|unix.CLONE_FS|unix.CLONE_FILES|unix.CLONE_SIGHAND|
			unix.CLONE_SYSVSEM|unix.CLONE_THREAD|unix.CLONE_NEWNET, 0, 0, 0, 0, 0)
		return errno
	},
	"clone3": func() error {
		_, _, errno := unix.RawSyscall(unix.SYS_CLONE3, 0, 0, 0)
		return errno
	},
	"kill its parent": func() error { return unix.Kill(os.Getppid(), 0) },
	"signal its parent's thread": func() error {
		return unix.Tgkill(os.Getppid(), os.Getppid(), 0)
	},
	"read its parent's memory": func() error {
		here := make([]byte, 8)
		_, err := unix.ProcessVMReadv(os.Getppid(), []unix.Iovec{{Base: &here[0], Len: 8}},
			[]unix.RemoteIovec{{Base: 0x400000, Len: 8}}, 0)
		return err
	},
	"trace its parent": func() error { return unix.PtraceAttach(os.Getppid()) },
	"make code": func() error {
		_, err := unix.Mmap(-1, 0, 4096, unix.PROT_READ|unix.PROT_WRITE|unix.PROT_EXEC, unix.MAP_ANON|unix.MAP_PRIVATE)
		return err
	},
	"make memory code": func() error {
		page := make([]byte, 3*4096)
		at := (uintptr(unsafe.Pointer(&page[0])) + 4095) &^ 4095
		_, _, errno := unix.RawSyscall(unix.SYS_MPROTECT, at, 4096, unix.PROT_READ|unix.PROT_EXEC)
		return errno
	},
	"map a file": func() error {
		_, _, errno := unix.RawSyscall6(unix.SYS_MMAP, 0, 4096, unix.PROT_READ, unix.MAP_PRIVATE, 0, 0)
		return errno
	},
	"io_uring": func() error {
		_, _, errno := unix.RawSyscall(unix.SYS_IO_URING_SETUP, 1, 0, 0)
		return errno
	},
	"raise its limits": func() error {
		return unix.Prlimit(0, unix.RLIMIT_CPU, &unix.Rlimit{Cur: 1000, Max: 1000}, nil)
	},
	"take off the lock": func() error {
		_, _, errno := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_STRICT, 0, 0)
		return errno
	},
	"from another thread": func() error {
		failed := make(chan error)
		go func() {
			runtime.LockOSThread()
			_, err := unix.Openat(unix.AT_FDCWD, "/etc/passwd", unix.O_RDONLY, 0)
			failed <- err
		}()
		return <-failed
	},
}

// How a process that tried ends, when the kernel hasn't ended it.
const (
	triedDone    = 50
	triedRefused = 51
	triedNoLock  = 60
)

func try(what string) {
	if step := lock(1); step != 0 {
		os.Exit(triedNoLock + step)
	}
	do := attempts[what]
	if do == nil {
		do = tooMuch[what]
	}
	if err := do(); err != nil {
		os.Exit(triedRefused)
	}
	os.Exit(triedDone)
}

// tooMuch is what a GIF might have it do without end, and what it does then.
var tooMuch = map[string]func() error{
	"compute": func() error {
		for {
			runtime.Gosched()
		}
	},
	"compute on many threads": func() error {
		for range 8 {
			go func() {
				runtime.LockOSThread()
				for {
				}
			}()
		}
		select {}
	},
	"take memory": func() error {
		var all [][]byte
		for {
			some := make([]byte, 16<<20)
			for i := 0; i < len(some); i += 4096 {
				some[i] = 1
			}
			all = append(all, some)
		}
	},
}

func start(t *testing.T, what string, extra ...*os.File) (*exec.ExitError, []byte) {
	t.Helper()

	process := prepared(t.Context(), program, "try", what)
	process.Stdin, process.ExtraFiles = io.LimitReader(bytes.NewReader(nil), 0), extra
	out := &bytes.Buffer{}
	process.Stdout = struct{ io.Writer }{out}
	err := process.Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		require.NoError(t, err)
	}
	require.NotNil(t, exit)

	return exit, out.Bytes()
}

func TestWhatTheLockedProcessTriesIsItsEnd(t *testing.T) {
	for what := range attempts {
		t.Run(what, func(t *testing.T) {
			exit, _ := start(t, what)
			if what == "nothing" {
				require.Equal(t, triedDone, exit.ExitCode())
				return
			}
			status, ok := exit.Sys().(syscall.WaitStatus)
			require.True(t, ok)
			require.True(t, status.Signaled(), "it went on, and ended with %d", exit.ExitCode())
			require.Equal(t, syscall.SIGSYS, status.Signal())
		})
	}
}

func TestNoLockWithSomethingLeftOpen(t *testing.T) {
	file, err := os.Open(os.DevNull)
	require.NoError(t, err)
	defer file.Close()

	exit, _ := start(t, "nothing", file)
	require.Equal(t, triedNoLock+3, exit.ExitCode())
}

func TestWhoeverEndsItIsNotTakenForAGIF(t *testing.T) {
	for _, signal := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP} {
		in, writer, err := os.Pipe()
		require.NoError(t, err)

		process := prepared(t.Context(), program, childName)
		process.Stdin, process.Stdout = in, struct{ io.Writer }{io.Discard}
		require.NoError(t, process.Start())
		require.NoError(t, in.Close())

		// Until it is locked up and reads.
		_, err = writer.Write([]byte("GIF89a"))
		require.NoError(t, err)
		name := fmt.Sprintf("/proc/%d/", process.Process.Pid)
		require.Eventually(t, func() bool {
			status, _ := os.ReadFile(name + "status")
			return bytes.Contains(status, []byte("Seccomp:\t2\n"))
		}, 5*time.Second, time.Millisecond)
		called, err := os.ReadFile(name + "comm")
		require.NoError(t, err)
		require.Equal(t, childName[:15]+"\n", string(called))
		last, err := os.ReadFile(name + "oom_score_adj")
		require.NoError(t, err)
		require.Equal(t, "1000\n", string(last))

		require.NoError(t, process.Process.Signal(signal))
		err = process.Wait()
		require.NoError(t, writer.Close())
		var exit *exec.ExitError
		require.ErrorAs(t, err, &exit)
		status, ok := exit.Sys().(syscall.WaitStatus)
		require.True(t, ok)
		require.Equal(t, signal, status.Signal())
		require.ErrorIs(t, ended(t.Context(), err, 0, false), ErrFailed)
	}
}

func TestWhatWouldNeverEndIsEnded(t *testing.T) {
	for what := range tooMuch {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			exit, _ := start(t, what)
			took := exit.UserTime() + exit.SystemTime()
			require.ErrorIs(t, ended(t.Context(), exit, took, false), ErrTooMuch)
			require.Less(t, took, 3*time.Second)
			require.Less(t, exit.SysUsage().(*syscall.Rusage).Maxrss, int64(lockMemory>>10)+64<<10)
		})
	}
}
