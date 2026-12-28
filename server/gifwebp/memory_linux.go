//go:build amd64 || arm64

package gifwebp

import (
	"bytes"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Before a GIF is begun there has to be memory for it, and some to spare. The lock has the kernel end this
// process first when there is none left (firstToGo), but some systems then end everything that was started
// with it, Mattermost included.

const (
	// memoryLeast and memoryPixel are what the process was seen to take, and somewhat more: for itself, and
	// for each pixel the GIF shows at a time.
	memoryLeast = 96 << 20
	memoryPixel = 200

	// memorySpare is what has to be left for everybody else.
	memorySpare = 192 << 20
)

// roomFor is how much has to be free before a GIF of so many pixels is begun.
func roomFor(pixels int) int64 {
	return min(memoryLeast+int64(pixels)*memoryPixel, lockMemory) + memorySpare
}

// memoryFree is how much memory there is for one more process here: of the machine's, and within the limits
// of the container or the service it is in. What can't be found out counts as no limit. Proc and groups are
// where the kernel says so.
func memoryFree(proc, groups string) int64 {
	free := int64(math.MaxInt64)
	for _, line := range lines(filepath.Join(proc, "meminfo")) {
		if of, found := strings.CutPrefix(line, "MemAvailable:"); found {
			if kilobytes, err := strconv.ParseInt(strings.TrimSpace(strings.TrimSuffix(of, "kB")), 10, 64); err == nil {
				free = kilobytes << 10
			}
		}
	}

	// A line is number:what:where. There is one with neither for the newer kind of limits, and one that
	// names memory for the older.
	for _, line := range lines(filepath.Join(proc, "self/cgroup")) {
		of := strings.SplitN(line, ":", 3)
		switch {
		case len(of) != 3:
		case of[1] == "":
			free = min(free, groupFree(groups, of[2], "memory.max", "memory.current", ""))
		case of[1] == "memory":
			free = min(free, groupFree(filepath.Join(groups, "memory"), of[2],
				"memory.limit_in_bytes", "memory.usage_in_bytes", "total_"))
		}
	}

	return free
}

// groupFree is the least there is under root in the group at path and those it is in. A container sees its
// own as the root, whatever path says, so that is always looked at. All is what the kernel puts before the
// name of a number that is to have the groups below in it.
func groupFree(root, path, most, used, all string) int64 {
	free := int64(math.MaxInt64)
	for path = filepath.Clean("/" + path); ; path = filepath.Dir(path) {
		group := filepath.Join(root, path)
		if limit, ok := number(filepath.Join(group, most)); ok {
			if now, ok := number(filepath.Join(group, used)); ok {
				// Files the kernel holds in memory only because there is room count as used, and go first.
				for _, line := range lines(filepath.Join(group, "memory.stat")) {
					what, of, _ := strings.Cut(line, " ")
					if what == all+"inactive_file" || what == all+"active_file" {
						held, _ := strconv.ParseInt(of, 10, 64)
						now -= held
					}
				}
				free = min(free, max(limit-now, 0))
			}
		}
		if path == "/" {
			return free
		}
	}
}

func lines(path string) []string {
	data, _ := os.ReadFile(path)

	return strings.Split(string(data), "\n")
}

// number is what a file says when that is a number: no limit is a word.
func number(path string) (int64, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	value, err := strconv.ParseInt(string(bytes.TrimSpace(data)), 10, 64)

	return value, err == nil
}
