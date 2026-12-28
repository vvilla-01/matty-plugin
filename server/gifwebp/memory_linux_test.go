//go:build amd64 || arm64

package gifwebp

import (
	"bytes"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHowMuchMemoryIsFree(t *testing.T) {
	const mega = 1 << 20

	for what, one := range map[string]struct {
		files map[string]string
		want  int64
	}{
		"nothing is said": {nil, math.MaxInt64},
		"a machine without limits": {map[string]string{
			"proc/meminfo": "MemTotal: 4096 kB\nMemAvailable:    2048 kB\n", "proc/self/cgroup": "0::/\n",
		}, 2 * mega},
		"a container": {map[string]string{
			"proc/meminfo": "MemAvailable: 204800 kB\n", "proc/self/cgroup": "0::/\n",
			"groups/memory.max": "104857600\n", "groups/memory.current": "94371840\n",
			"groups/memory.stat": "anon 1\ninactive_file 20971520\nactive_file 20971520\n",
		}, 50 * mega},
		"a container without a limit": {map[string]string{
			"proc/meminfo": "MemAvailable: 204800 kB\n", "proc/self/cgroup": "0::/\n",
			"groups/memory.max": "max\n", "groups/memory.current": "94371840\n",
		}, 200 * mega},
		"a service in a slice that has the limit": {map[string]string{
			"proc/meminfo": "MemAvailable: 204800 kB\n", "proc/self/cgroup": "0::/system.slice/mattermost.service\n",
			"groups/system.slice/mattermost.service/memory.max":     "max\n",
			"groups/system.slice/mattermost.service/memory.current": "1048576\n",
			"groups/system.slice/memory.max":                        "3145728\n",
			"groups/system.slice/memory.current":                    "2097152\n",
		}, 1 * mega},
		"the older kind, seen from inside": {map[string]string{
			"proc/meminfo": "MemAvailable: 204800 kB\n", "proc/self/cgroup": "5:cpu:/x\n4:memory:/docker/abc\n",
			"groups/memory/memory.limit_in_bytes": "10485760\n", "groups/memory/memory.usage_in_bytes": "9437184\n",
			"groups/memory/memory.stat": "inactive_file 5\ntotal_inactive_file 524288\ntotal_active_file 524288\n",
		}, 2 * mega},
		"over the limit": {map[string]string{
			"proc/self/cgroup": "0::/\n", "groups/memory.max": "5\n", "groups/memory.current": "6\n",
		}, 0},
	} {
		dir := t.TempDir()
		for name, says := range one.files {
			path := filepath.Join(dir, name)
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
			require.NoError(t, os.WriteFile(path, []byte(says), 0o600))
		}
		require.Equal(t, one.want, memoryFree(filepath.Join(dir, "proc"), filepath.Join(dir, "groups")), what)
	}

	require.Positive(t, memoryFree("/proc", "/sys/fs/cgroup"))
	require.EqualValues(t, lockMemory+memorySpare, roomFor(MaxPixels))
	require.Less(t, roomFor(500*280), int64(330*mega))
}

func TestAProcessThatDoesNotStart(t *testing.T) {
	_, err := makeWith(t.Context(), "/nowhere", bytes.NewReader(movingGIF(64, 48, 3).bytes()))
	require.ErrorIs(t, err, ErrNotNow)
}
