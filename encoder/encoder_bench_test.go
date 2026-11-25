package encoder_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/niceyaml/encoder"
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

// BenchmarkMarshal_skipTags marshals YAML where go-yaml's parser skips a
// comment line after the value of an anchored !!str tag. In the sequence
// cases the parse without comments fails, so the encoder reads the
// comments after the value of each such tag. In the mapping cases the
// parse without comments leaves out a line after each tag, so the encoder
// reads the comments before each line that the parse leaves out. The time
// of each entry stays flat as the entries grow.
func BenchmarkMarshal_skipTags(b *testing.B) {
	for _, entries := range []int{100, 1000, 10000} {
		var seq, mapping strings.Builder

		seq.WriteString("- !!str &k [1]\n# c\n- 2\n")

		for i := range entries {
			fmt.Fprintf(&seq, "- !!str &k%d x\n", i)
			fmt.Fprintf(&mapping, "p%d: !!str &k%d [1]\n# l\nq%d: 1\n", i, i, i)
		}

		inputs := map[string]rawYAML{
			"sequence": rawYAML(seq.String()),
			"mapping":  rawYAML(mapping.String()),
		}

		for name, input := range inputs {
			b.Run(fmt.Sprintf("%s/entries_%d", name, entries), func(b *testing.B) {
				b.ReportAllocs()

				for b.Loop() {
					_, err := encoder.Marshal(b.Context(), input)
					require.NoError(b, err)
				}
			})
		}
	}
}
