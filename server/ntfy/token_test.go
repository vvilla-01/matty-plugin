package ntfy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTheTokenInAFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ntfy-token")
	other := "tk_" + strings.Repeat("b", 29)

	for text, want := range map[string]string{
		testToken:                                        testToken,
		testToken + "\n":                                 testToken,
		"\ufeff" + testToken + "\r\n\r\n":                testToken,
		"# rotated today\n" + testToken:                  testToken,
		"NTFY_TOKEN=" + testToken:                        testToken,
		"export NTFY_TOKEN='" + testToken + "'\nOTHER=1": testToken,
		"A=1\nNTFY_TOKEN = \"" + testToken + "\"\nB=2":   testToken,
		"# — all of ours\nNTFY_BASE=\"https://push.example.com\"\nNTFY_TOKEN=\"" + testToken + "\"\n": testToken,
		"NTFY_TOKEN=" + other + "\nNTFY_TOKEN=" + testToken:                                           testToken,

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
	folder := filepath.Join(dir, "ntfy")
	require.NoError(t, os.MkdirAll(filepath.Join(folder, "deeper"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(folder, "client.yml"), []byte("default-token: "+testToken+"\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(folder, "deeper", "token"), []byte(testToken), 0o600))
	for path, want := range map[string]error{
		"":                              ErrTokenPath,
		"ntfy-token":                    ErrTokenPath,
		"../../etc/ntfy":                ErrTokenPath,
		filepath.Join(dir, "none.ntfy"): ErrTokenMissing,
		folder:                          ErrTokenNotAFile,
		folder + "/credentials.conf":    ErrTokenMissing,

		// ntfy's own files are no token files.
		folder + "/client.yml": ErrTokenNone,

		// Nothing is said of a file that is not for this.
		"/etc/passwd":                            ErrTokenName,
		"/passwd":                                ErrTokenName,
		"/no/such/file":                          ErrTokenName,
		folder + "/../secrets.env":               ErrTokenName,
		folder + "/deeper/token":                 ErrTokenName,
		folder + "/deeper/../../secrets.env":     ErrTokenName,
		filepath.Join(dir, "x") + "/ntfy/../env": ErrTokenName,
	} {
		_, err := ReadTokenFile(path)
		require.Equal(t, want, err, path)
	}
}

// The file as many keep it for everything on a server, replaced in place as
// sed -i does: another file under the same name.
func TestATokenFileInAFolderForNtfy(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "ntfy")
	require.NoError(t, os.Mkdir(folder, 0o700))
	path, other := filepath.Join(folder, "credentials.conf"), "tk_"+strings.Repeat("b", 29)
	require.False(t, TokenFileThere(path))
	for _, token := range []string{testToken, other} {
		aside := filepath.Join(folder, "sedXyZ")
		require.NoError(t, os.WriteFile(aside, []byte("NTFY_BASE=\"https://push.example.com\"\nNTFY_TOKEN=\""+token+"\"\n"), 0o600))
		require.NoError(t, os.Rename(aside, path))
		read, err := ReadTokenFile(path)
		require.NoError(t, err)
		require.Equal(t, token, read)
		require.True(t, TokenFileThere(path))
	}

	require.Equal(t, "credentials.conf", filepath.Base(StandardTokenFile))
	_, err := ReadTokenFile(StandardTokenFile)
	require.NotEqual(t, ErrTokenName, err)
	require.NotEqual(t, ErrTokenPath, err)
}
