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
		// after, in order.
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
