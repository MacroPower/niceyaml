package yamldecode_test

import (
	"fmt"
	"strings"
	"testing"

	yaml "go.jacobcolvin.com/niceyaml/internal/yamldecode"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
)

// BenchmarkUnmarshal_MergeChainMapSlice decodes chains of mappings into
// MapSlice values. Each mapping of a chain merges the mapping before it
// and adds a key of its own. So a chain of m mappings holds m*(m+1)/2
// keys. The decoder writes the items of each merged mapping straight
// into the MapSlice that merges it. So the time per key stays flat as
// the chain grows.
func BenchmarkUnmarshal_MergeChainMapSlice(b *testing.B) {
	for _, m := range []int{60, 120, 240} {
		var sb strings.Builder

		sb.WriteString("a0: &a0 {k0: 0}\n")

		for i := 1; i < m; i++ {
			fmt.Fprintf(&sb, "a%[1]d: &a%[1]d {<<: *a%[2]d, k%[1]d: %[1]d}\n", i, i-1)
		}

		src := []byte(sb.String())

		b.Run(fmt.Sprintf("mappings_%d", m), func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				var got map[string]yaml.MapSlice

				err := yaml.Unmarshal(src, &got)
				if err != nil {
					b.Fatal(err)
				}
			}

			yamltest.ReportTimePer(b, m*(m+1)/2, "key")
		})
	}
}
