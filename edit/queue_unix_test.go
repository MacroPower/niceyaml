//go:build darwin || dragonfly || freebsd || linux || openbsd || solaris

package edit_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// threadClock returns the CPU time that the calling thread has spent.
func threadClock(t *testing.T) time.Duration {
	t.Helper()

	var ts unix.Timespec

	require.NoError(t, unix.ClockGettime(unix.CLOCK_THREAD_CPUTIME_ID, &ts))

	return time.Duration(ts.Nano())
}
