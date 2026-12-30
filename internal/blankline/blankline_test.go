package blankline_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/niceyaml/internal/blankline"
	"go.jacobcolvin.com/niceyaml/internal/yamlparse"
)

func TestAfter(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The value of each token that the printer writes a blank line
		// after, in sorted order.
		want []string
	}{
		"key right after a key": {
			input: "a: 1\nb: 2\n",
		},
		"key after an empty line": {
			input: "a: 1\n\nb: 2\n",
			want:  []string{"1"},
		},
		"comment line after an empty line": {
			input: "a: 1\n\n# c\nb: 2\n",
			want:  []string{"1"},
		},
		"key after a block scalar with empty lines": {
			input: "a: |+\n  x\n\n\nb: 2\n",
			want:  []string{"x\n\n\n"},
		},
		"key after a block scalar without empty lines": {
			input: "a: |+\n  x\n  y\nb: 2\n",
		},
		"sequence entry after an empty line": {
			input: "- a\n\n- b\n",
		},
		"key after a null with an empty line": {
			input: "a:\n\nb: 2\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := yamlparse.ParseBytes([]byte(tc.input), yamlparse.ParseComments)
			require.NoError(t, err)
			require.Len(t, f.Docs, 1)

			var got []string

			for tk, blank := range blankline.After(f.Docs[0]) {
				if blank {
					got = append(got, tk.Value)
				}
			}

			slices.Sort(got)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestAfter_Nil(t *testing.T) {
	t.Parallel()

	assert.Empty(t, blankline.After(nil))
}

func TestDrop(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  string
	}{
		"key after an empty line": {
			input: "a: 1\n\nb: 2\n",
			want:  "a: 1\nb: 2\n",
		},
		"comment line after an empty line": {
			input: "a: 1\n\n# c\nb: 2\n",
			want:  "a: 1\n# c\nb: 2\n",
		},
		"key after a sequence entry": {
			input: "- a\n\n- b: 1\n",
			want:  "- a\n- b: 1\n",
		},
		"key after a block scalar that ends in a line of spaces": {
			input: "a: |+\n  x\n   \nb: 2\n",
			want:  "a: |+\n  x\n   \nb: 2\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := yamlparse.ParseBytes([]byte(tc.input), yamlparse.ParseComments)
			require.NoError(t, err)
			require.Len(t, f.Docs, 1)

			blank := blankline.After(f.Docs[0])
			require.NotEmpty(t, blank)

			blankline.Drop(f.Docs[0], blank)
			assert.Equal(t, tc.want, f.String())
			assert.Empty(t, blankline.After(f.Docs[0]))

			// The Prev chain from the last token still reaches each token
			// that the printer measured a blank line from.
			for tk := range blank {
				last := tk
				for last.Next != nil {
					last = last.Next
				}

				reached := false

				for p := last; p != nil && !reached; p = p.Prev {
					reached = p == tk
				}

				assert.True(t, reached, "the Prev chain does not reach %q", tk.Value)
			}
		})
	}
}

func TestDrop_KeepsOtherBlankLines(t *testing.T) {
	t.Parallel()

	input := "a: 1\n\nb: 2\n\nc: 3\n"

	f, err := yamlparse.ParseBytes([]byte(input), yamlparse.ParseComments)
	require.NoError(t, err)
	require.Len(t, f.Docs, 1)

	blank := blankline.After(f.Docs[0])

	for tk := range blank {
		if tk.Value == "2" {
			delete(blank, tk)
		}
	}

	blankline.Drop(f.Docs[0], blank)
	assert.Equal(t, "a: 1\nb: 2\n\nc: 3\n", f.String())
}
