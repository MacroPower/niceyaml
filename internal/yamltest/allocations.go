package yamltest

import (
	"runtime"
	"testing"
)

// AllocatedBytes runs f and returns the bytes that the process allocated
// on the heap while f ran, including bytes that it freed again.
//
// The count covers every goroutine of the process, so it includes the
// allocations of each parallel test that runs beside f. AllocatedBytes
// therefore panics while a parallel test runs. The test that calls it must
// not call [testing.T.Parallel], and neither must a parent of that test.
// Every parallel test then waits until the calling test ends.
//
// A test of how the count grows calls AllocatedBytes for inputs of
// different sizes:
//
//	small := yamltest.AllocatedBytes(func() { decode(shortText) })
//	large := yamltest.AllocatedBytes(func() { decode(longText) })
func AllocatedBytes(f func()) uint64 {
	// AllocsPerRun panics while a parallel test runs.
	testing.AllocsPerRun(1, func() {})

	var before, after runtime.MemStats

	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)

	return after.TotalAlloc - before.TotalAlloc
}
