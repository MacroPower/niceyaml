package encoder_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/niceyaml/encoder"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
)

func BenchmarkMarshal_comments(b *testing.B) {
	for _, keys := range []int{100, 1000, 10000} {
		input := make(map[string]int, keys)
		comments := make(yaml.CommentMap, keys)

		for i := range keys {
			key := fmt.Sprintf("key%05d", i)
			input[key] = i
			comments["$."+key] = []*yaml.Comment{yaml.LineComment(" line " + key)}
		}

		b.Run(fmt.Sprintf("keys_%d/none", keys), func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				_, err := encoder.Marshal(b.Context(), input)
				require.NoError(b, err)
			}
		})

		b.Run(fmt.Sprintf("keys_%d/line", keys), func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				_, err := encoder.Marshal(b.Context(), input, encoder.WithYAMLComments(comments))
				require.NoError(b, err)
			}
		})
	}
}

// BenchmarkMarshal_aliasChain encodes a chain of anchors, where each value
// is an alias of the anchor before it under a string tag. The check of the
// scalar tags follows each alias to the content of its anchor, and it
// follows the value of each anchor once. The decode of the output checks
// the string tag over each alias, and it follows the anchor of each alias once
// for that check. So the time per entry does not grow with the number of
// entries. The encodes turn the alias limit off, because the longer chains
// exceed it.
func BenchmarkMarshal_aliasChain(b *testing.B) {
	for _, entries := range []int{100, 1000, 10000} {
		var chain strings.Builder

		chain.WriteString("a0: &a0 x\n")

		for i := 1; i < entries; i++ {
			fmt.Fprintf(&chain, "a%d: &a%d !!str *a%d\n", i, i, i-1)
		}

		input := rawYAML(chain.String())

		b.Run(fmt.Sprintf("entries_%d", entries), func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				_, err := encoder.Marshal(b.Context(), input, encoder.WithAliasLimit(false))
				require.NoError(b, err)
			}

			yamltest.ReportTimePer(b, entries, "entry")
		})
	}
}
