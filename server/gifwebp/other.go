//go:build !linux || !(amd64 || arm64)

package gifwebp

import (
	"context"
	"io"
)

const lockSeconds = 60

// Child is nothing here: only Linux has the lock.
func Child() {}

// Make reads nothing here.
func Make(context.Context, io.Reader) (Made, error) { return Made{}, ErrNoLock }
