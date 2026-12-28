//go:build !linux || !(amd64 || arm64)

package gifwebp

import (
	"context"
	"errors"
	"io"
)

const lockSeconds = 60

// ErrStopped is never seen here.
var ErrStopped = errors.New("not on this system")

// Child is nothing here: only Linux has the lock.
func Child() {}

// Make reads nothing here.
func Make(context.Context, io.Reader) (Made, error) { return Made{}, ErrNoLock }
