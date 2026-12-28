package ntfy

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// The token file: a file on this server that holds the access token, so that
// a script that replaces the token everywhere can replace it here by writing
// a file. It is read at every request, and needs no save and no restart.
//
// The path is a setting, and a system admin does not always have access to the
// server's disk. So a file counts only when its own name says that it is for
// this: that keeps the setting from finding out which files there are, and
// from taking a token out of another program's. What is in the file is used
// only when it has the exact shape of an ntfy token, and no error says
// anything of what else it holds.

// maxTokenFile is the largest file read, far above what one token takes, for
// a file of settings that has the token among others.
const maxTokenFile = 64 << 10

var (
	tokenRE = regexp.MustCompile(`^tk_[A-Za-z0-9]{29}$`)

	// tokenLineRE is the token as shells and Docker keep it.
	tokenLineRE = regexp.MustCompile(`^(?:export\s+)?NTFY_TOKEN\s*=\s*(.*)$`)
)

// Why the token file gave no token.
const (
	ErrTokenPath     = Problem("The path of the token file has to be a whole one, from the root of the disk.")
	ErrTokenName     = Problem("The name of the token file has to have ntfy in it, such as /etc/matty/ntfy-token.")
	ErrTokenMissing  = Problem("The token file is not there.")
	ErrTokenAccess   = Problem("Mattermost's user account on the server may not read the token file.")
	ErrTokenNotAFile = Problem("The token file is not an ordinary file, or it is too large to be one.")
	ErrTokenNone     = Problem("The token file holds no ntfy access token (tk_ and 29 letters or digits).")
	ErrTokenRead     = Problem("The token file could not be read.")
)

// ReadTokenFile is the token in the file at path: the file's only line, or
// its line NTFY_TOKEN=….
func ReadTokenFile(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", ErrTokenPath
	}
	if path = filepath.Clean(path); !strings.Contains(strings.ToLower(filepath.Base(path)), "ntfy") {
		return "", ErrTokenName
	}

	// Before it is opened: opening a pipe would wait for somebody to write.
	if err := ordinaryFile(os.Stat(path)); err != nil {
		return "", err
	}
	file, err := os.Open(path)
	if err != nil {
		return "", tokenFileError(err)
	}
	defer func() { _ = file.Close() }()
	if err := ordinaryFile(file.Stat()); err != nil {
		return "", err
	}

	raw, err := io.ReadAll(io.LimitReader(file, maxTokenFile+1))
	if err != nil {
		return "", ErrTokenRead
	}
	if len(raw) > maxTokenFile {
		return "", ErrTokenNotAFile
	}

	return tokenIn(string(raw))
}

func ordinaryFile(info os.FileInfo, err error) error {
	switch {
	case err != nil:
		return tokenFileError(err)
	case !info.Mode().IsRegular() || info.Size() > maxTokenFile:
		return ErrTokenNotAFile
	default:
		return nil
	}
}

func tokenFileError(err error) error {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return ErrTokenMissing
	case errors.Is(err, os.ErrPermission):
		return ErrTokenAccess
	default:
		return ErrTokenRead
	}
}

func tokenIn(text string) (string, error) {
	var lines []string
	for _, line := range strings.Split(strings.TrimPrefix(text, "\ufeff"), "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			lines = append(lines, line)
		}
	}

	found := ""
	if len(lines) == 1 {
		found = lines[0]
	}
	// The last one, as it is for a shell that reads the file.
	for _, line := range lines {
		if match := tokenLineRE.FindStringSubmatch(line); match != nil {
			found = unquoted(match[1])
		}
	}
	if !TokenShaped(found) {
		return "", ErrTokenNone
	}

	return found, nil
}

func unquoted(text string) string {
	text = strings.TrimSpace(text)
	if len(text) >= 2 && (text[0] == '"' || text[0] == '\'') && text[len(text)-1] == text[0] {
		return text[1 : len(text)-1]
	}

	return text
}

// TokenShaped is whether text looks like an access token of ntfy's.
func TokenShaped(text string) bool { return tokenRE.MatchString(text) }
