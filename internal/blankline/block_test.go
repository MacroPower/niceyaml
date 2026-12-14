package blankline_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"go.jacobcolvin.com/niceyaml/internal/blankline"
)

func TestIndent(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		origin string
		value  string
		want   int
		ok     bool
	}{
		"indented content": {
			origin: "  lit\n\n",
			value:  "lit\n\n",
			want:   2,
			ok:     true,
		},
		"more indented first line": {
			origin: "   lit\n",
			value:  " lit\n",
			want:   2,
			ok:     true,
		},
		"empty lines before the content": {
			origin: "\n    lit\n",
			value:  "\nlit\n",
			want:   4,
			ok:     true,
		},
		"content at column 0": {
			origin: "lit\n\n",
			value:  "lit\n\n",
			want:   0,
			ok:     true,
		},
		"only line breaks": {
			origin: "\n\n",
			value:  "\n\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, ok := blankline.Indent(tc.origin, tc.value)
			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestKeep(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		origin string
		value  string
		want   string
		blank  bool
	}{
		"empty lines": {
			origin: "  lit\n\n\n",
			value:  "lit\n\n\n",
			want:   "  lit\n  \n  \n",
		},
		"empty lines before a blank line": {
			origin: "  lit\n\n\n",
			value:  "lit\n\n\n",
			blank:  true,
			want:   "  lit\n  \n\n",
		},
		"one empty line before a blank line": {
			origin: "  lit\n\n",
			value:  "lit\n\n",
			blank:  true,
			want:   "  lit\n\n",
		},
		"indented empty lines before a blank line": {
			origin: "  lit\n  \n  \n",
			value:  "lit\n\n\n",
			blank:  true,
			want:   "  lit\n  \n\n",
		},
		"line of spaces past the indentation": {
			origin: "  lit\n   \n\n",
			value:  "lit\n \n\n",
			want:   "  lit\n   \n  \n",
		},
		"CRLF line breaks": {
			origin: "  lit\r\n\r\n\r\n",
			value:  "lit\n\n\n",
			blank:  true,
			want:   "  lit\r\n  \n\n",
		},
		"bare CR line breaks": {
			origin: "  lit\r\r\r",
			value:  "lit\n\n\n",
			want:   "  lit\r  \r  \n",
		},
		"final line of spaces": {
			origin: "  lit\n\n  ",
			value:  "lit\n\n",
			want:   "  lit\n  \n  ",
		},
		"no empty lines": {
			origin: "  lit\n",
			value:  "lit\n",
			want:   "  lit\n",
		},
		"no empty lines before a blank line": {
			origin: "  lit\n   \n",
			value:  "lit\n \n",
			blank:  true,
			want:   "  lit\n   \n",
		},
		"content at column 0": {
			origin: "lit\n\n\n",
			value:  "lit\n\n\n",
			want:   "lit\n\n\n",
		},
		"only line breaks": {
			origin: "\n\n",
			value:  "\n\n",
			want:   "\n\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, blankline.Keep(tc.origin, tc.value, tc.blank))
		})
	}
}

func TestEndsAtContent(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		origin string
		value  string
		want   bool
	}{
		"line of content": {
			origin: "  lit\n",
			value:  "lit\n",
			want:   true,
		},
		"line of spaces past the indentation": {
			origin: "  lit\n   \n",
			value:  "lit\n \n",
			want:   true,
		},
		"spaces before the next token": {
			origin: "    lit\n     \n  ",
			value:  "lit\n \n",
			want:   true,
		},
		"CRLF line breaks": {
			origin: "  lit\r\n   \r\n",
			value:  "lit\n \n",
			want:   true,
		},
		"empty line": {
			origin: "  lit\n   \n\n",
			value:  "lit\n \n\n",
		},
		"indented empty line": {
			origin: "  lit\n  \n",
			value:  "lit\n\n",
		},
		"last line without a line ending": {
			origin: "  lit",
			value:  "lit",
		},
		"only line breaks": {
			origin: "\n\n",
			value:  "\n\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, blankline.EndsAtContent(tc.origin, tc.value))
		})
	}
}

func TestBare(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		text   string
		want   string
		indent int
	}{
		"indented empty lines": {
			text:   "  lit\n  \n  \n",
			indent: 2,
			want:   "  lit\n\n\n",
		},
		"line of spaces past the indentation": {
			text:   "  lit\n   \n  \n",
			indent: 2,
			want:   "  lit\n   \n\n",
		},
		"empty line between lines of content": {
			text:   "  a\n  \n  b\n  \n",
			indent: 2,
			want:   "  a\n  \n  b\n\n",
		},
		"CRLF line breaks": {
			text:   "  lit\r\n  \r\n",
			indent: 2,
			want:   "  lit\r\n\r\n",
		},
		"final line of spaces": {
			text:   "  lit\n  \n  ",
			indent: 2,
			want:   "  lit\n\n  ",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, blankline.Bare(tc.text, tc.indent))
		})
	}
}
