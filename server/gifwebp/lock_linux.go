//go:build amd64 || arm64

package gifwebp

import (
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// The lock on the process that reads a GIF. It holds whoever runs the plugin, root included, asks for
// no right the plugin doesn't have, and can't be taken off again. What it leaves is to compute, to take
// and give back memory, to read the pipe in and write the pipe out.

const (
	// The most processor time it gets, in seconds, and memory. The time is about four times what the
	// slowest of the GIFs it was tried with took. The memory is what the encoder can take (256 MB, and
	// as much again while it grows), beside a GIF of the largest size and its canvases.
	lockSeconds = 60
	lockMemory  = 768 << 20
)

// lock shuts this process in, with so many seconds of a processor left to it, and answers 0, or the step
// that failed. It has then done part of it, and nothing more may be done but to end.
func lock(seconds uint64) (failed int) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	// What top and the kernel's log call it, of which there is room for 15 letters. It is no part of the lock.
	_ = os.WriteFile("/proc/self/comm", []byte(childName), 0)

	// Go opens what it waits for its own clocks with once, when it first needs one.
	time.Sleep(time.Microsecond)

	limits := func() error { return limitResources(seconds) }
	for step, do := range []func() error{firstToGo, plainSignals, onlyPipesOpen, lowestPriority, limits, noNewRights, onlyCompute} {
		if do() != nil {
			return step + 1
		}
	}

	return 0
}

// firstToGo has the kernel end this process before any other when the machine, or the container that the
// plugin shares with Mattermost, is out of memory.
func firstToGo() error {
	return os.WriteFile("/proc/self/oom_score_adj", []byte("1000"), 0)
}

// plainSignals gives back to the kernel what Go would do itself when somebody asks this process to end:
// Go needs more calls for that than are left, and it would look like a GIF that tried something.
func plainSignals() error {
	var plain [4]uintptr // as the kernel wants it: what to do, how, and two more
	for _, signal := range []unix.Signal{unix.SIGHUP, unix.SIGINT, unix.SIGTERM} {
		if _, _, errno := unix.RawSyscall6(unix.SYS_RT_SIGACTION, uintptr(signal),
			uintptr(unsafe.Pointer(&plain)), 0, unsafe.Sizeof(plain[0]), 0, 0); errno != 0 { //nolint:gosec // how it is asked
			return errno
		}
	}

	return nil
}

type lockError string

func (e lockError) Error() string { return string(e) }

// onlyPipesOpen is an error unless what is open is a pipe in, a pipe out, what stands in for a place to
// complain, and Go's own two: a file or a connection left open by whoever started the plugin could be
// used however little may be opened.
func onlyPipesOpen() error {
	const mine = "/proc/self/fd"
	entries, err := os.ReadDir(mine)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		number, err := strconv.Atoi(entry.Name())
		if err != nil {
			return err
		}
		at, err := os.Readlink(mine + "/" + entry.Name())
		switch {
		case os.IsNotExist(err):
			// The list itself, which is closed again.
		case err != nil:
			return err
		case number == unix.Stdin || number == unix.Stdout:
			if !strings.HasPrefix(at, "pipe:") {
				return lockError("not a pipe")
			}
		case number == unix.Stderr:
			if at != os.DevNull {
				return lockError("somewhere to write to")
			}
		case at != "anon_inode:[eventpoll]" && at != "anon_inode:[eventfd]":
			return lockError("something else is open")
		}
	}

	return nil
}

// lowestPriority has this process take only what nobody else in the same container wants of a processor. It
// is a thread's own on Linux, so each is told, and hands it on to those it starts.
func lowestPriority() error {
	threads, err := os.ReadDir("/proc/self/task")
	if err != nil {
		return err
	}
	for _, thread := range threads {
		number, err := strconv.Atoi(thread.Name())
		if err != nil {
			return err
		}
		if err := unix.Setpriority(unix.PRIO_PROCESS, number, 19); err != nil {
			return err
		}
	}

	return nil
}

// limitResources bounds what the kernel gives it. Past its time or its memory it is ended.
func limitResources(seconds uint64) error {
	for _, limit := range []struct {
		what int
		most uint64
	}{
		{unix.RLIMIT_CPU, seconds},
		{unix.RLIMIT_DATA, lockMemory},
		{unix.RLIMIT_FSIZE, 0},
		{unix.RLIMIT_CORE, 0},
		{unix.RLIMIT_MEMLOCK, 0},
		{unix.RLIMIT_NOFILE, 0},
	} {
		if err := unix.Setrlimit(limit.what, &unix.Rlimit{Cur: limit.most, Max: limit.most}); err != nil {
			return err
		}
	}

	return nil
}

// noNewRights is what the kernel wants before it takes a filter from somebody who isn't root, and worth
// having for itself.
func noNewRights() error {
	return unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0)
}

// What the filter answers.
const (
	answerAllow = unix.SECCOMP_RET_ALLOW
	answerKill  = unix.SECCOMP_RET_KILL_PROCESS
	answerNone  = unix.SECCOMP_RET_ERRNO | uint32(unix.ENOSYS)
)

// Where the filter finds what was called and with what. Both kinds of processor here put the lower
// half of a value first.
const (
	callNumber    = 0
	callProcessor = 4
	callArguments = 16
)

// The calls that may be made as they are: Go's own, for its threads, its memory and its clock, and
// reading and writing, for which only the pipes are open (onlyPipesOpen).
var callsLeft = []uint32{
	unix.SYS_READ, unix.SYS_WRITE,
	unix.SYS_FUTEX, unix.SYS_NANOSLEEP, unix.SYS_SCHED_YIELD, unix.SYS_CLOCK_GETTIME, unix.SYS_RESTART_SYSCALL,
	unix.SYS_MUNMAP, unix.SYS_MADVISE,
	unix.SYS_EPOLL_PWAIT,
	unix.SYS_RT_SIGPROCMASK, unix.SYS_RT_SIGRETURN, unix.SYS_SIGALTSTACK,
	unix.SYS_GETPID, unix.SYS_GETTID, unix.SYS_GETRANDOM,
	unix.SYS_EXIT, unix.SYS_EXIT_GROUP,
}

// onlyCompute gives up every other system call, on every thread there is and will be. The kernel ends the
// process at the first it makes all the same.
func onlyCompute() error {
	program := filter(uint32(unix.Getpid())) //nolint:gosec // never negative
	with := unix.SockFprog{Len: uint16(len(program)), Filter: &program[0]}

	// It answers with the number of a thread that could not be told.
	thread, _, errno := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER,
		unix.SECCOMP_FILTER_FLAG_TSYNC, uintptr(unsafe.Pointer(&with))) //nolint:gosec // how it is asked
	runtime.KeepAlive(program)
	if errno != 0 {
		return errno
	}
	if thread != 0 {
		return lockError("a thread was left out")
	}

	return nil
}

// filter is the rule above as the kernel reads it: a list gone through from the top for every call, by a
// machine that only goes forward.
func filter(process uint32) []unix.SockFilter {
	load := func(at uint32) unix.SockFilter {
		return unix.SockFilter{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: at}
	}
	answer := func(with uint32) unix.SockFilter {
		return unix.SockFilter{Code: unix.BPF_RET | unix.BPF_K, K: with}
	}
	// Go on when it is k, else pass over the next so many.
	unless := func(k uint32, over uint8) unix.SockFilter {
		return unix.SockFilter{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, Jf: over, K: k}
	}
	and := func(k uint32) unix.SockFilter {
		return unix.SockFilter{Code: unix.BPF_ALU | unix.BPF_AND | unix.BPF_K, K: k}
	}

	program := []unix.SockFilter{
		// Another processor's calls have other numbers.
		load(callProcessor),
		{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, Jt: 1, K: lockProcessor},
		answer(answerKill),
		load(callNumber),
	}

	for _, call := range append(callsLeft[:len(callsLeft):len(callsLeft)], callsLeftHere...) {
		program = append(program, unless(call, 1), answer(answerAllow))
	}

	// These with what they may be called with; the number is gone from then on, so each ends the matter.
	only := func(call uint32, rules ...unix.SockFilter) {
		program = append(program, unless(call, uint8(len(rules)+1))) //nolint:gosec // a handful
		program = append(program, rules...)
		program = append(program, answer(answerKill))
	}
	// Memory of its own that is no file and never code.
	only(unix.SYS_MMAP,
		load(callArguments+2*8), and(unix.PROT_EXEC), unless(0, 4),
		load(callArguments+3*8), and(unix.MAP_ANONYMOUS), unless(unix.MAP_ANONYMOUS, 1), answer(answerAllow))
	// A thread as Go starts them, and neither a process nor a thread in a world of its own.
	const thread = unix.CLONE_VM | unix.CLONE_FS | unix.CLONE_FILES | unix.CLONE_SIGHAND | unix.CLONE_SYSVSEM |
		unix.CLONE_THREAD
	only(unix.SYS_CLONE,
		load(callArguments), and(^uint32(unix.CLONE_SETTLS)), unless(thread, 1), answer(answerAllow))
	// A signal to itself, with which Go has a thread pause.
	only(unix.SYS_TGKILL,
		load(callArguments), unless(process, 1), answer(answerAllow))
	// With which Go gives its memory names, whether or not that works.
	program = append(program, unless(unix.SYS_PRCTL, 1), answer(answerNone))

	return append(program, answer(answerKill))
}
