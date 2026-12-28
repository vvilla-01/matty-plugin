package gifwebp

import "time"

// Made is what came of one GIF: a WebP, unless there is an error beside it, and the processor time that
// went into it either way.
type Made struct {
	WebP          []byte
	Width, Height int
	Took          time.Duration
}

// LongestTook is the most processor time one GIF gets.
const LongestTook = lockSeconds * time.Second
