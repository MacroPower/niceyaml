package yamlparse_test

import (
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/parser"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/internal/yamlparse"
	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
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
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tks := yamlscan.Tokenize(tc.input)

			_, err := yamlparse.Parse(tks, 0)
			require.Error(t, err)
			assert.Equal(t, tc.want, err.Error())

			// The tokens of the caller keep their Origins.
			var origins strings.Builder

			for _, tk := range tks {
				origins.WriteString(tk.Origin)
			}

			assert.Equal(t, tc.input, origins.String())

			_, err = yamlparse.ParseBytes([]byte(tc.input), 0)
			require.Error(t, err)
			assert.Equal(t, tc.want, err.Error())

			_, err = niceyaml.NewSourceFromString(tc.input).File()

			var syntax *yaml.SyntaxError

			require.ErrorAs(t, err, &syntax)
			assert.Equal(t, tc.want, syntax.Error())

			_, err = parser.Parse(yamlscan.Tokenize(tc.input), 0)
			require.Error(t, err)

			if tc.goYAMLAgrees {
				assert.Equal(t, tc.want, err.Error())
			} else {
				assert.NotEqual(t, tc.want, err.Error())
			}
		})
	}
}
