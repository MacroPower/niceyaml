package yamlparse_test

import (
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/parser"
	"github.com/goccy/go-yaml/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/internal/yamlparse"
)

func TestParse_TabTailSnippet(t *testing.T) {
	t.Parallel()

	// The scanner of internal/yamlscan can end a token with the tabs that
	// open the next line. The snippet of the error shows each line of the
	// input once, with its own number.
	tcs := map[string]struct {
		input string
		want  string
		// Go-yaml's parser gives the tokens the same snippet.
		goYAMLAgrees bool
	}{
		"tab lines of a block scalar": {
			input: "\na: |\n\tb\n\tc\n",
			want: "[3:2] found a tab character where an indentation space is expected\n" +
				"   2 | a: |\n>  3 | \tb\n        ^\n   4 | \tc\n   5 | ",
		},
		"tab lines of a block scalar in a sequence": {
			input: "- |\n\tb\n\tc\n- d\n",
			want: "[2:2] found a tab character where an indentation space is expected\n" +
				"   1 | - |\n>  2 | \tb\n        ^\n   3 | \tc\n   4 | - d\n   5 | ",
		},
		"tab in the token of the error": {
			// The snippet shows each line of the token of the error above
			// the caret.
			input: "a: |\n  b\n\tc\n",
			want: "[2:3] found a tab character where an indentation space is expected\n" +
				"   1 | a: |\n>  2 |   b\n   3 | \tc\n         ^\n",
			goYAMLAgrees: true,
		},
		"tab line above a blank line": {
			input: "a: |\n  b\n\t\n  c\n",
			want: "[2:3] found a tab character where an indentation space is expected\n" +
				"   1 | a: |\n>  2 |   b\n   3 | \t\n         ^\n   4 |   c\n   5 | ",
			goYAMLAgrees: true,
		},
		"tab lines below the caret before a block scalar": {
			// The snippet shows the lines of context below the caret
			// after the tab line that ends the token of the error.
			input: "  - e\n\tc\n\t# c\n: |\n  \n\n",
			want: "[1:5] found character '\t' that cannot start any token\n" +
				">  1 |   - e\n   2 | \tc\n           ^\n   3 | \t# c\n" +
				"   4 | : |\n   5 |   \n   6 | \n   7 | ",
		},
		"tab tail of a token below the caret": {
			// The token of the error ends with a line break, so the
			// scalar on the line below it starts below the caret. The
			// snippet shows that scalar as go-yaml shows it, with the tab
			// that ends it past the lines of context.
			input: "  - e\n  d\n? x\n  x\n  y\n\t# c\n",
			want: "[2:3] value is not allowed in this context\n" +
				"   1 |   - e\n>  2 |   d\n         ^\n   3 | ? x\n" +
				"   4 |   x\n   5 |   y\n   6 | \t",
			goYAMLAgrees: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Parse reads the tokens that ParseBytes hands it.
			tks := parserTokens(tc.input)
			before := origins(tks)

			_, err := yamlparse.Parse(tks, 0)
			require.Error(t, err)
			assert.Equal(t, tc.want, err.Error())

			// The tokens of the caller keep their Origins.
			assert.Equal(t, before, origins(tks))

			_, err = yamlparse.ParseBytes([]byte(tc.input), 0)
			require.Error(t, err)
			assert.Equal(t, tc.want, err.Error())

			_, err = niceyaml.NewSourceFromString(tc.input).File()

			var syntax *yaml.SyntaxError

			require.ErrorAs(t, err, &syntax)
			assert.Equal(t, tc.want, syntax.Error())

			_, err = parser.Parse(parserTokens(tc.input), 0)
			require.Error(t, err)

			if tc.goYAMLAgrees {
				assert.Equal(t, tc.want, err.Error())
			} else {
				assert.NotEqual(t, tc.want, err.Error())
			}
		})
	}
}

// origins joins the Origins of tks.
func origins(tks token.Tokens) string {
	var sb strings.Builder

	for _, tk := range tks {
		sb.WriteString(tk.Origin)
	}

	return sb.String()
}
