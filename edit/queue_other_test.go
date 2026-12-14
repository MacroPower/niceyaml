//go:build !(darwin || dragonfly || freebsd || linux || openbsd || solaris)

package edit_test

import (
	"testing"
	"time"
)

// clockStart is the reading of the monotonic clock that [threadClock]
// counts from.
var clockStart = time.Now()

// threadClock returns the wall-clock time since the tests started. The
// platform does not give the CPU time of a thread. So tests that compare
// the CPU times of two calls compare their wall-clock times instead.
func threadClock(t *testing.T) time.Duration {
	t.Helper()

	return time.Since(clockStart)
}
