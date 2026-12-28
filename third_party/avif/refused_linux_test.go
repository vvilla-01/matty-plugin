package avif

import (
	"os"
	"os/exec"
	"testing"

	"golang.org/x/sys/unix"
)

// Where no program may run code it wrote itself, New says so, instead of an encoder that keeps a
// processor busy for half a minute with one small picture. Tried in a process of its own, which cannot
// go back.
func TestNoEncoderWhereNoCodeMayRun(t *testing.T) {
	const inside = "AVIF_NO_CODE_OF_ITS_OWN"
	if os.Getenv(inside) == "" {
		run := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v")
		run.Env = append(os.Environ(), inside+"=1")
		if said, err := run.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, said)
		}
		return
	}

	if err := unix.Prctl(unix.PR_SET_MDWE, unix.PR_MDWE_REFUSE_EXEC_GAIN, 0, 0, 0); err != nil {
		t.Skipf("this system has no such rule: %v", err)
	}
	if _, err := New(t.Context()); err == nil {
		t.Fatal("an encoder was made")
	} else {
		t.Log(err)
	}
}
