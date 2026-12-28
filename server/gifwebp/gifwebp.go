// Package gifwebp makes a smaller animated WebP of a GIF somebody else made, in a process of its own
// that can do nothing but that.
//
// Whoever can post a link decides what is read here, so it is written for the day one of them finds a
// fault in it. There are three walls, one behind the other, and none leans on the next:
//
//   - The GIF is read by plain Go (gif.go), which checks every access to memory, and the WebP is made by
//     libwebp translated to Go the same way (third_party/webpanim), in memory that is all it knows of.
//     Nothing here is C, and nothing uses unsafe.
//   - It runs in another process than the plugin (child.go): the same program, started with one word, no
//     environment and nothing open but a pipe in and a pipe out. It has a limit on memory and on
//     processor time and the lowest priority, and before it reads the first byte it gives up every
//     system call but those of a program that only computes (lock_linux.go): it can open no file and no
//     connection, start nothing and look at no other process, and the kernel ends it should it try.
//     Where that can't be done, no GIF is read at all.
//   - What comes back is looked at like something a stranger sent (check.go), and goes only where that
//     stranger's own picture would have gone.
//
// A GIF nothing comes of stays as it is.
package gifwebp

import "errors"

const (
	// MaxGIF is the largest GIF taken, and MaxPixels the most pixels one may show at a time.
	MaxGIF    = 20 << 20
	MaxPixels = 4 << 20

	// maxFrames is for a GIF that is nothing but frames: what they cost beyond that is for the limit on
	// processor time to end.
	maxFrames = 5000

	// longestPlay is how long one may play, in milliseconds, well below what the encoder can count to.
	longestPlay = 24 * 60 * 60 * 1000

	// A WebP has to be at most this much of its GIF to be worth it: it is another picture, if ever so
	// slightly, and whoever has seen the GIF loads nothing new for it.
	worthOf, worth = 4, 3

	// How good a WebP is made, 1 to 100, and how hard the encoder tries, 0 to 6. See docs/pictures.md for
	// what was measured.
	quality = 75
	method  = 2
)

var (
	// ErrStill is a GIF that doesn't move. It is no smaller for being a WebP, or hardly.
	ErrStill = errors.New("the GIF does not move")

	// ErrBroken is a GIF that isn't as its format says. Browsers show some of those anyway.
	ErrBroken = errors.New("the GIF could not be read")

	// ErrTooMuch is a GIF that is past a limit: pixels, frames, length, memory or processor time.
	ErrTooMuch = errors.New("the GIF is too much work")

	// ErrNoSmaller is a GIF whose WebP saves too little.
	ErrNoSmaller = errors.New("the WebP is hardly smaller")

	// ErrFailed is an encoder that made nothing, or something that is no WebP.
	ErrFailed = errors.New("no WebP came of the GIF")

	// ErrStopped is a process the kernel ended because it did what the lock doesn't allow. It should never
	// be seen: it is a fault in this package, or somebody's GIF that found one.
	ErrStopped = errors.New("the process that read a GIF tried something it may not, and was ended")

	// ErrNotNow is a machine that has no memory or no process to spare. Nothing was read.
	ErrNotNow = errors.New("there is no room for the process that reads GIFs")

	// ErrNoLock is a machine on which the process can't be shut in. Nothing was read.
	ErrNoLock = errors.New("the process that would read GIFs can't be shut in on this machine")
)
