package niceyaml_test

import (
	"fmt"
	"strings"
	"testing"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
)

// BenchmarkNewSourceFromLayers merges layers of a document that holds 2000
// keys, where each layer sets every key, so the merge replaces each value
// once per layer above the first.
func BenchmarkNewSourceFromLayers(b *testing.B) {
	for _, count := range []int{2, 8} {
		layers := make([]*niceyaml.Source, count)
		for i := range layers {
			layers[i] = niceyaml.NewSourceFromString(
				yamltest.GenerateLines(2000, fmt.Sprintf("k%%[1]d: {name: n%%[1]d, layer: %d}", i)),
				niceyaml.WithName(fmt.Sprintf("layer%d.yaml", i)),
			)
		}

		b.Run(fmt.Sprintf("layers_%d", count), func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				_, err := niceyaml.NewSourceFromLayers(b.Context(), layers)
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkNewSourceFromLayers_TaggedAliases merges a layer that holds a
// chain of 200 aliases under a local tag and 2000 aliases of its end.
func BenchmarkNewSourceFromLayers_TaggedAliases(b *testing.B) {
	var sb strings.Builder

	sb.WriteString("a0: &a0 0x10\n")

	for i := range 200 {
		fmt.Fprintf(&sb, "a%[1]d: &a%[1]d !t *a%[2]d\n", i+1, i)
	}

	sb.WriteString(yamltest.GenerateLines(2000, "b%d: *a200"))

	layers := []*niceyaml.Source{niceyaml.NewSourceFromString(sb.String())}

	b.ReportAllocs()

	for b.Loop() {
		_, err := niceyaml.NewSourceFromLayers(b.Context(), layers)
		if err != nil {
			b.Fatal(err)
		}
	}
}
