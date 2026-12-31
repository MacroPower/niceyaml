package docparse_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/niceyaml/internal/docparse"
	"go.jacobcolvin.com/niceyaml/tokens"
)

func TestUnprintable(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The Origin of the token that holds the character, with the line
		// break that ends it. It is empty when YAML allows every character
		// of the input.
		origin string
		// The byte index of the character in origin.
		index int
		char  rune
	}{
		"control character in a plain scalar": {
			input:  "k: x\x01y\n",
			origin: " x\x01y\n",
			index:  2,
			char:   0x01,
		},
		"control character after a multi-byte rune": {
			input:  "k: é\x01\n",
			origin: " é\x01\n",
			index:  3,
			char:   0x01,
		},
		"control character in a comment": {
			input:  "k: v # x\x01y\n",
			origin: "# x\x01y\n",
			index:  3,
			char:   0x01,
		},
		"delete in a plain scalar": {
			input:  "k: x\x7fy\n",
			origin: " x\x7fy\n",
			index:  2,
			char:   0x7f,
		},
		"noncharacter in a plain scalar": {
			input:  "k: x\ufffey\n",
			origin: " x\ufffey\n",
			index:  2,
			char:   0xfffe,
		},
		"control character in a double-quoted scalar": {
			input:  "k: \"x\x1by\"\n",
			origin: " \"x\x1by\"\n",
			index:  3,
			char:   0x1b,
		},
		"control character in a single-quoted scalar": {
			input:  "k: 'x\x00y'\n",
			origin: " 'x\x00y'\n",
			index:  3,
			char:   0x00,
		},
		"control character in an unterminated double-quoted scalar": {
			input:  "k: \"x\x01\n",
			origin: " \"x\x01\n",
			index:  3,
			char:   0x01,
		},
		"non-c0 characters in unterminated quoted scalars": {
			input: "a: \"x\x7f\u0080\ufffe\uffffy\n",
		},
		"non-c0 characters in quoted scalars": {
			input: "a: \"x\x7f\u0080\ufffe\uffffy\"\nb: 'x\x7f\u0080\ufffe\uffffy'\n",
		},
		"tabs and line breaks": {
			input: "a: x\ty\nb: \"x\ty\"\nc: |\r\n  x\ty\r\n",
		},
		"next line and byte order mark in a plain scalar": {
			input: "k: x\u0085\ufeffy\n",
		},
		"character past the basic multilingual plane": {
			input: "k: x\U0001F600y\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := docparse.Unprintable(tokens.Tokenize(tc.input))
			if tc.origin == "" {
				assert.Nil(t, got)

				return
			}

			require.NotNil(t, got)
			assert.Equal(t, tc.origin, got.Token.Origin)
			assert.Equal(t, tc.index, got.Index)
			assert.Equal(t, tc.char, got.Char)
		})
	}
}
