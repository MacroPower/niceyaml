package astnode_test

import (
	"testing"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/internal/docparse"
	"go.jacobcolvin.com/niceyaml/tokens"
)

func TestMisnested(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The token value of each misnested line and of its property.
		want []string
	}{
		"tag on an empty value": {
			input: stringtest.LinesLF("a: !t", "b: 1", "c: 2"),
			want:  []string{"b !t", "c !t"},
		},
		"tag on an empty value in a mapping": {
			input: stringtest.LinesLF("a:", "  b: !t", "c: 1"),
			want:  []string{"c !t"},
		},
		"tag on an empty item": {
			input: stringtest.LinesLF("- !t", "- 1"),
			want:  []string{"- !t"},
		},
		"anchor on an empty item": {
			input: stringtest.LinesLF("r0:", "- &x0", "r1: 1"),
			want:  []string{"r1 &"},
		},
		"anchor on an empty value": {
			input: stringtest.LinesLF("a: &x", "b: 1"),
		},
		"tag on a mapping": {
			input: stringtest.LinesLF("a: !t", "  b: 1"),
		},
		"tag on a sequence at the column of its key": {
			input: stringtest.LinesLF("a: !t", "- 1"),
		},
		"tag on a flow mapping": {
			input: stringtest.LinesLF("a: !t {b: 1}", "c: 2"),
		},
		"verbatim core tag on an empty value": {
			input: stringtest.LinesLF("a: !<tag:yaml.org,2002:str>", "b: 1", "c: 2"),
			want:  []string{"b !<tag:yaml.org,2002:str>"},
		},
		"directive core tag on an empty value": {
			input: stringtest.LinesLF("%TAG !e! tag:yaml.org,2002:", "---", "a: !e!int", "b: 1"),
			want:  []string{"b !e!int"},
		},
		"verbatim core tag on an empty item": {
			input: stringtest.LinesLF("- !<tag:yaml.org,2002:null> # c", "# d", "- 1"),
			want:  []string{"- !<tag:yaml.org,2002:null>"},
		},
		"verbatim core tag on its own line": {
			input: stringtest.LinesLF("a:", "  !<tag:yaml.org,2002:str>", "b: 1"),
			want:  []string{"b !<tag:yaml.org,2002:str>"},
		},
		"verbatim core tag on an empty value at the end": {
			input: stringtest.LinesLF("z: 1", "a: !<tag:yaml.org,2002:str>"),
		},
		"verbatim core tag on an empty value before a document end": {
			input: stringtest.LinesLF("a: !<tag:yaml.org,2002:str>", "..."),
		},
		"verbatim core tag on an explicit key above its colon": {
			input: stringtest.LinesLF("? !<tag:yaml.org,2002:str>", ": b"),
		},
		"verbatim core tag on a scalar": {
			input: stringtest.LinesLF("a: !<tag:yaml.org,2002:str> x", "b: 1"),
		},
		"verbatim core tag on an explicit key before a key": {
			input: stringtest.LinesLF("? !<tag:yaml.org,2002:str>", "? b"),
		},
		"verbatim core tag on an explicit key before an entry": {
			input: stringtest.LinesLF("? !<tag:yaml.org,2002:str>", "c: 1"),
		},
		"anchored verbatim core tag on an explicit key before a key": {
			input: stringtest.LinesLF("k:", "  ? &x !<tag:yaml.org,2002:int>", "  ? x"),
		},
		"verbatim core tag on an explicit value": {
			input: stringtest.LinesLF("? a", ": !<tag:yaml.org,2002:str>", "b: 1"),
			want:  []string{"b !<tag:yaml.org,2002:str>"},
		},
		"verbatim core seq tag on an empty value": {
			input: stringtest.LinesLF("a: !<tag:yaml.org,2002:seq>", "b: 1"),
			want:  []string{"b !<tag:yaml.org,2002:seq>"},
		},
		"directive core seq tag on an empty value": {
			input: stringtest.LinesLF("%TAG !e! tag:yaml.org,2002:", "---", "a: !e!seq", "b: 1"),
			want:  []string{"b !e!seq"},
		},
		"verbatim core seq tag before an anchor on an empty value": {
			input: stringtest.LinesLF("a: !<tag:yaml.org,2002:seq> &x", "b: 1"),
			want:  []string{"b !<tag:yaml.org,2002:seq>"},
		},
		"verbatim core tag on an implicit key before its colon": {
			input: stringtest.LinesLF("!<tag:yaml.org,2002:str> &x : b", "c: 1"),
		},
		"verbatim core seq tag on a flow sequence": {
			input: stringtest.LinesLF("a: !<tag:yaml.org,2002:seq> []", "b: 1"),
		},
		"secondary core tag on an empty value": {
			input: stringtest.LinesLF("a: !!str", "b: 1"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got []string

			stopped := astnode.Misnested(parseCopy(t, tc.input), func(tk *token.Token, props ast.Node) bool {
				got = append(got, tk.Value+" "+props.GetToken().Value)

				return true
			})

			assert.False(t, stopped)
			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("stop", func(t *testing.T) {
		t.Parallel()

		calls := 0

		stopped := astnode.Misnested(parseCopy(t, stringtest.LinesLF("a: !t", "b: 1", "c: 2")),
			func(*token.Token, ast.Node) bool {
				calls++

				return false
			})

		assert.True(t, stopped)
		assert.Equal(t, 1, calls)
	})
}

// parseCopy returns the body of the last document of input, in the tree
// that a Source parses. The parse puts the directives before a "---" in a
// document of their own, so the last document holds the body after them.
func parseCopy(t *testing.T, input string) ast.Node {
	t.Helper()

	r := docparse.Parse(tokens.Tokenize(input))
	require.Empty(t, r.Failures)
	require.NotEmpty(t, r.File.Docs)

	return r.File.Docs[len(r.File.Docs)-1].Body
}
