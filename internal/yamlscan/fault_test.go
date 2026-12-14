package yamlscan_test

import (
	"slices"
	"testing"

	"github.com/goccy/go-yaml/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
)

func TestFaultPlace(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The line and column of the fault, or nil when the fault of the
		// invalid token lies inside its Origin.
		want []int
	}{
		"unknown escape": {
			input: "a: \"xyz \\q\"\n",
			want:  []int{1, 10},
		},
		"unknown escape after a crlf": {
			input: "a: \"x\r\n  \\q\"\r\n",
			want:  []int{2, 4},
		},
		"header inside a quoted scalar": {
			input: "a: \"x\n---\nb: 2\n",
			want:  []int{2, 1},
		},
		"short utf-16 escape": {
			input: "a: \"\\u00e9\\u\"",
			want:  []int{1, 11},
		},
		"short utf-32 escape": {
			input: "a: \"\\U0000\"",
			want:  []int{1, 5},
		},
		"short surrogate pair": {
			input: "a: \"\\uD83D\"",
			want:  []int{1, 5},
		},
		"character after a high surrogate": {
			input: "a: \"\\uD83Dxxxxxxxxx\"\n",
			want:  []int{1, 5},
		},
		"high surrogate before a character that is not a low surrogate": {
			input: "a: \"\\uD83D\\u0041\"\n",
			want:  []int{1, 5},
		},
		"tab inside the origin": {
			input: "a: \"x\n\ty\"\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tks := yamlscan.Tokenize(tc.input)
			i := slices.IndexFunc(tks, func(tk *token.Token) bool { return tk.Type == token.InvalidType })
			require.GreaterOrEqual(t, i, 0, "want an invalid token")

			got := yamlscan.FaultPlace(tks[i])
			if tc.want == nil {
				assert.Nil(t, got)

				return
			}

			require.NotNil(t, got)
			assert.Equal(t, tc.want, []int{got.Line, got.Column})

			// The fault opens the token after the invalid token.
			require.Greater(t, len(tks), i+1)

			next := tks[i+1].Position
			assert.Equal(t, []int{next.Line, next.Column, next.Offset}, []int{got.Line, got.Column, got.Offset})
		})
	}
}

func TestFaultPlace_ValidTokens(t *testing.T) {
	t.Parallel()

	for _, tk := range yamlscan.Tokenize("a: \"x\"\nb: [1, 2]\n") {
		assert.Nil(t, yamlscan.FaultPlace(tk), tk.Value)
	}

	assert.Nil(t, yamlscan.FaultPlace(nil))
}
