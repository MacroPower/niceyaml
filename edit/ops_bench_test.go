package edit_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/niceyaml/edit"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/paths"
)

func BenchmarkNode_Remove(b *testing.B) {
	sizes := []struct {
		name    string
		aliases int
	}{
		{"aliases_100", 100},
		{"aliases_1000", 1000},
		{"aliases_10000", 10000},
	}

	extra := paths.MustParse("$.base.extra")

	for _, sz := range sizes {
		// Each item aliases the mapping that loses a key, so the edit
		// changes the value of every item.
		var text strings.Builder

		text.WriteString("base: &b\n  k: 1\n  extra: 2\nitems:\n")

		for range sz.aliases {
			text.WriteString("  - b: *b\n")
		}

		b.Run(sz.name, func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				b.StopTimer()

				doc := yamltest.FirstDocument(b, text.String(), yamltest.NoSizeLimits()...)

				d, err := edit.New(doc)
				require.NoError(b, err)

				b.StartTimer()

				err = d.Apply(b.Context(), paths.Doc(), func(_ context.Context, n *edit.Node) error {
					return n.At(extra).Remove()
				})
				require.NoError(b, err)
			}
		})
	}
}
