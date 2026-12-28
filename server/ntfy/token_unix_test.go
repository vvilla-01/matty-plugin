//go:build !windows

package ntfy

import (
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

// Reading a pipe that nobody writes to would never end.
func TestAPipeIsNoTokenFile(t *testing.T) {
	pipe := filepath.Join(t.TempDir(), "ntfy-pipe")
	require.NoError(t, syscall.Mkfifo(pipe, 0o600))
	token, err := ReadTokenFile(pipe)
	require.Empty(t, token)
	require.Equal(t, ErrTokenNotAFile, err)
}
