package ntfy

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTheTokenInAFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ntfy-token")
	other := "tk_" + strings.Repeat("b", 29)

	for text, want := range map[string]string{
		testToken:                                           testToken,
		testToken + "\n":                                    testToken,
		"\ufeff" + testToken + "\r\n\r\n":                   testToken,
		"# rotated today\n" + testToken:                     testToken,
		"NTFY_TOKEN=" + testToken:                           testToken,
		"export NTFY_TOKEN='" + testToken + "'\nOTHER=1":    testToken,
		"A=1\nNTFY_TOKEN = \"" + testToken + "\"\nB=2":      testToken,
		"NTFY_TOKEN=" + other + "\nNTFY_TOKEN=" + testToken: testToken,

		"":                                     string(ErrTokenNone),
		"hunter2":                              string(ErrTokenNone),
		"NTFY_TOKEN=":                          string(ErrTokenNone),
		"NTFY_TOKEN=hunter2":                   string(ErrTokenNone),
		"PASSWORD=" + testToken:                string(ErrTokenNone),
		testToken + "x":                        string(ErrTokenNone),
		testToken + "\n" + other:               string(ErrTokenNone),
		"tk_" + strings.Repeat("b", 28) + "\"": string(ErrTokenNone),
		strings.Repeat("#\n", maxTokenFile):    string(ErrTokenNotAFile),
	} {
		require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
		token, err := ReadTokenFile(path)
		if err != nil {
			require.Empty(t, token)
			token = err.Error()
		}
		require.Equal(t, want, token, "%.60q", text)
	}
}

func TestAFileThatIsNoTokenFile(t *testing.T) {
	dir := t.TempDir()
	folder, pipe := filepath.Join(dir, "ntfy"), filepath.Join(dir, "ntfy-pipe")
	require.NoError(t, os.Mkdir(folder, 0o700))
	require.NoError(t, syscall.Mkfifo(pipe, 0o600))
	for path, want := range map[string]error{
		"":                              ErrTokenPath,
		"ntfy-token":                    ErrTokenPath,
		"../../etc/ntfy":                ErrTokenPath,
		filepath.Join(dir, "none.ntfy"): ErrTokenMissing,
		folder:                          ErrTokenNotAFile,
		pipe:                            ErrTokenNotAFile,

		// Nothing is said of a file that is not for this.
		"/etc/passwd":                            ErrTokenName,
		"/no/such/file":                          ErrTokenName,
		folder + "/../secrets.env":               ErrTokenName,
		"/etc/ntfy/server.yml":                   ErrTokenName,
		filepath.Join(dir, "x") + "/ntfy/../env": ErrTokenName,
	} {
		_, err := ReadTokenFile(path)
		require.Equal(t, want, err, path)
	}
}
