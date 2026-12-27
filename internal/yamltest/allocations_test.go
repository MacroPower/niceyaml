package yamltest_test

import (
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"

	"go.jacobcolvin.com/niceyaml/internal/yamltest"
)

// TestAllocatedBytes does not run in parallel, because AllocatedBytes
// panics in a parallel test.
//
//nolint:paralleltest // See above.
func TestAllocatedBytes(t *testing.T) {
	const size = 8 << 20

	var kept []byte

	got := yamltest.AllocatedBytes(func() {
		// The count includes the first slice, which nothing keeps.
		kept = make([]byte, size)
		kept = make([]byte, size)
	})

	runtime.KeepAlive(kept)

	assert.GreaterOrEqual(t, got, uint64(2*size))
	assert.Less(t, got, uint64(3*size))
}

func TestAllocatedBytes_ParallelTest(t *testing.T) {
	t.Parallel()

	ran := false

	assert.Panics(t, func() {
		yamltest.AllocatedBytes(func() { ran = true })
	})
	assert.False(t, ran)
}
