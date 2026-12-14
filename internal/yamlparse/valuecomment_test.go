package yamlparse_test

import (
	"testing"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/niceyaml/internal/yamlparse"
	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
)

// commentParses holds the parses with comments of the copy, from the
// tokens of go-yaml's lexer and from those of internal/yamlscan.
var commentParses = map[string]func(src string) (*ast.File, error){
	"lexer tokens": func(src string) (*ast.File, error) {
		return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
	},
	"scanner tokens": func(src string) (*ast.File, error) {
		return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
	},
}

// commentTexts returns the text of each comment of g.
func commentTexts(g *ast.CommentGroupNode) []string {
	if g == nil {
		return nil
	}

	texts := make([]string, 0, len(g.Comments))
	for _, c := range g.Comments {
		texts = append(texts, c.Token.Value)
	}

	return texts
}

// firstPair returns the first pair of a block mapping in f.
func firstPair(t *testing.T, f *ast.File) *ast.MappingValueNode {
	t.Helper()

	pairs := ast.Filter(ast.MappingValueType, f.Docs[0])
	require.NotEmpty(t, pairs)

	pair, ok := pairs[0].(*ast.MappingValueNode)
	require.True(t, ok)

	return pair
}

// valueNode returns the node below the anchors and the tags of value, or
// the name of value when it is an alias.
func valueNode(value ast.Node) ast.Node {
	for {
		switch v := value.(type) {
		case *ast.AnchorNode:
			value = v.Value
		case *ast.TagNode:
			value = v.Value
		case *ast.AliasNode:
			return v.Value
		default:
			return value
		}
	}
}

func TestParse_CommentLinesAboveScalarValue(t *testing.T) {
	t.Parallel()

	// With comments, a scalar, block scalar, or alias value of a pair of a
	// block mapping keeps its first comment, and the foot comment of the
	// pair takes the others. The printer writes them at the column of the key. Go-yaml
	// writes them at column 0, and a block sequence cuts the "#" off.
	tcs := map[string]struct {
		input string
		// The text of the file with comments.
		want string
		// The text of the file that go-yaml gives with comments, or
		// empty when it is the same as want.
		upstream string
	}{
		"sequence item": {
			input:    "- b:\n    # t\n    # u\n    1\n",
			want:     "- b: 1 # t\n  # u\n",
			upstream: "- b: 1 # t\n  u\n",
		},
		"root mapping": {
			input: "b:\n  # t\n  # u\n  1\n",
			want:  "b: 1 # t\n# u\n",
		},
		"nested mapping": {
			input:    "a:\n  b:\n    # t\n    # u\n    1\n",
			want:     "a:\n  b: 1 # t\n  # u\n",
			upstream: "a:\n  b: 1 # t\n# u\n",
		},
		"nested sequence item": {
			input:    "- - b:\n      # t\n      # u\n      1\n",
			want:     "- - b: 1 # t\n    # u\n",
			upstream: "- - b: 1 # t\n\n",
		},
		"foot comment of the pair": {
			input:    "- b:\n    # t\n    # u\n    1\n  # f\n",
			want:     "- b: 1 # t\n  # u\n  # f\n",
			upstream: "- b: 1 # t\n  u\n  # f\n",
		},
		"commented colon": {
			input:    "- b: # k\n    # t\n    1\n",
			want:     "- b: 1 # k\n  # t\n",
			upstream: "- b # k: 1 # t\n",
		},
		"line comment below a commented colon": {
			input:    "- b: # k\n    1 # e\n",
			want:     "- b: 1 # k\n  # e\n",
			upstream: "- b # k: 1 # e\n",
		},
		"anchor": {
			input:    "- b: &x\n    # t\n    # u\n    1\n",
			want:     "- b: &x 1 # t\n  # u\n",
			upstream: "- b: &x 1 # t\n  u\n",
		},
		"tag": {
			input:    "- b: !!str\n    # t\n    # u\n    1\n",
			want:     "- b: !!str 1 # t\n  # u\n",
			upstream: "- b: !!str 1 # t\n  u\n",
		},
		"anchor below a commented colon": {
			input:    "- b: # k\n    &x\n    # t\n    1\n",
			want:     "- b: &x 1 # k\n  # t\n",
			upstream: "- b # k: &x 1 # t\n",
		},
		"line comment of an anchored scalar below a commented colon": {
			input:    "- b: # k\n    &x 1 # e\n",
			want:     "- b: &x 1 # k\n  # e\n",
			upstream: "- b # k: &x 1 # e\n",
		},
		"line comment of an alias below a commented colon": {
			input:    "- b: # k\n    *x # e\n",
			want:     "- b: *x # k\n  # e\n",
			upstream: "- b # k: *x # e\n",
		},
		"literal scalar": {
			input:    "- b:\n    # t\n    # u\n    |\n      lit\n",
			want:     "- b: | # t\n      lit\n  # u\n",
			upstream: "- b: | # t\n  u\n      lit\n",
		},
		"anchor of a folded scalar": {
			input:    "- b: &x\n    # t\n    # u\n    >\n      lit\n",
			want:     "- b: &x > # t\n      lit\n  # u\n",
			upstream: "- b: &x > # t\n  u\n      lit\n",
		},
		// The comment line above an anchor or a tag belongs to it, and the
		// printer drops it.
		"comment line above a tag": {
			input:    "- b: # k\n    !!str\n    # t\n    &y\n    1\n",
			want:     "- b: !!str &y 1 # k\n",
			upstream: "- b # k: !!str &y 1\n",
		},
		// A comment line below a block scalar with "+" ends the blank
		// lines that it keeps, so the copy leaves its comments as go-yaml
		// does.
		"literal scalar with the keep indicator": {
			input: "- b:\n    # t\n    # u\n    |+\n      lit\n\n  c: 2\n",
			want:  "- b: |+ # t\n  u\n      lit\n\n  c: 2\n",
		},
		// After a comment on the line of the ":", the value of a block
		// scalar holds the comment lines above the header.
		"literal scalar below a commented colon": {
			input:    "- b: # k\n    # t\n    # u\n    |\n      lit\n",
			want:     "- b: | # k\n      lit\n",
			upstream: "- b # k: | # t\n  u\n      lit\n",
		},
		// A flow collection writes the comments of a scalar where the
		// text of the collection goes on.
		"flow mapping": {
			input: "- {b:\n    # t\n    # u\n    1}\n",
			want:  "- {b: 1 # t\n  # u}\n",
		},
		// The printer writes the comments of a scalar under an explicit
		// key after the scalar too, and the copy keeps them there. The
		// printer writes the pair as "? J: 2", which does not read back as
		// the same key with or without the comments.
		"comment lines above the colon of an explicit key": {
			input: "- ? j\n  # c\n  # d\n  : 2\n",
			want:  "- ? j: 2 # c\n  d\n",
		},
		"comment lines below the colon of an explicit key": {
			input: "- ? j\n  :\n    # c\n    # d\n    2\n",
			want:  "- ? j: 2 # c\n  d\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			upstream := tc.upstream
			if upstream == "" {
				upstream = tc.want
			}

			up, err := parser.ParseBytes([]byte(tc.input), parser.ParseComments)
			require.NoError(t, err)
			assert.Equal(t, upstream, up.String())

			for reading, parse := range commentParses {
				f, err := parse(tc.input)
				require.NoError(t, err, reading)
				assert.Equal(t, tc.want, f.String(), reading)
			}
		})
	}
}

func TestValueComment(t *testing.T) {
	t.Parallel()

	// ValueComment gives the node below the anchors and the tags of the
	// value of the first pair the comments that the parse moved off it.
	// ValueFootComment leaves them out of the foot comment of the pair.
	tcs := map[string]struct {
		input string
		// The texts of the comments of the node.
		want []string
		// The texts of the foot comment of the pair.
		foot []string
		// The texts of the comments that the node holds in the tree.
		held []string
	}{
		"comment lines": {
			input: "- b:\n    # t\n    # u\n    1\n",
			want:  []string{" t", " u"},
			held:  []string{" t"},
		},
		"comment lines and a foot comment": {
			input: "- b:\n    # t\n    # u\n    1\n  # f\n",
			want:  []string{" t", " u"},
			foot:  []string{" f"},
			held:  []string{" t"},
		},
		"commented colon and a comment line": {
			input: "b: # k\n  # t\n  1\n",
			want:  []string{" k", " t"},
			held:  []string{" k"},
		},
		"line comment below a commented colon": {
			input: "b: # k\n  1 # e\n",
			want:  []string{" k", " e"},
			held:  []string{" k"},
		},
		"one comment line": {
			input: "b:\n  # t\n  1\n",
			want:  []string{" t"},
			held:  []string{" t"},
		},
		"line comment": {
			input: "b: 1 # e\n",
			want:  []string{" e"},
			held:  []string{" e"},
		},
		"foot comment": {
			input: "a:\n  b: 1\n  # f\nc: 2\n",
			foot:  []string{" f"},
		},
		"flow mapping": {
			input: "{b:\n  # t\n  # u\n  1}\n",
			want:  []string{" t", " u"},
			held:  []string{" t", " u"},
		},
		"anchor": {
			input: "b: &x\n  # t\n  # u\n  1\n  # f\n",
			want:  []string{" t", " u"},
			foot:  []string{" f"},
			held:  []string{" t"},
		},
		"tag below a commented colon": {
			input: "b: # k\n  !!str\n  # t\n  1\n",
			want:  []string{" k", " t"},
			held:  []string{" k"},
		},
		"line comment of an anchored scalar below a commented colon": {
			input: "b: # k\n  &x !!int 1 # e\n",
			want:  []string{" k", " e"},
			held:  []string{" k"},
		},
		"line comment of an alias below a commented colon": {
			input: "b: # k\n  *x # e\n",
			want:  []string{" k", " e"},
			held:  []string{" k"},
		},
		"comment lines above and below an anchor": {
			input: "b:\n  # t\n  &x\n  # u\n  # w\n  1\n",
			want:  []string{" u", " w"},
			held:  []string{" u"},
		},
		// The anchor holds the comment line above it.
		"comment line above an anchor below a commented colon": {
			input: "b: # k\n  !!str\n  # t\n  &y\n  1\n",
			want:  []string{" k"},
			held:  []string{" k"},
		},
		"literal scalar": {
			input: "b:\n  # t\n  # u\n  |\n    lit\n",
			want:  []string{" t", " u"},
			held:  []string{" t"},
		},
		// The value of the block scalar holds the comment line.
		"literal scalar below a commented colon": {
			input: "b: # k\n  # t\n  |\n    lit\n",
			want:  []string{" k"},
			held:  []string{" k"},
		},
		// A comment line below a block scalar with "+" ends the blank
		// lines that it keeps, so the parse moves none of its comments.
		"literal scalar with the keep indicator": {
			input: "b:\n  # t\n  # u\n  |+\n    lit\n\nc: 2\n",
			want:  []string{" t", " u"},
			held:  []string{" t", " u"},
		},
		// The anchor holds the comment on its line.
		"line comment of an anchor below a commented colon": {
			input: "b: # k\n  &x # v\n  1\n",
			want:  []string{" k"},
			held:  []string{" k"},
		},
		"line comment of a tag below a commented colon": {
			input: "b: # k\n  !!str # v\n  1\n",
			want:  []string{" k"},
			held:  []string{" k"},
		},
		"comment line below the line comment of an anchor": {
			input: "b: # k\n  &x # v\n  # t\n  1\n",
			want:  []string{" k", " t"},
			held:  []string{" k"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for reading, parse := range commentParses {
				f, err := parse(tc.input)
				require.NoError(t, err, reading)

				pair := firstPair(t, f)
				for {
					inner, ok := pair.Value.(*ast.MappingNode)
					if !ok || len(inner.Values) == 0 {
						break
					}

					pair = inner.Values[0]
				}

				value := valueNode(pair.Value)
				assert.Equal(t, tc.want, commentTexts(yamlparse.ValueComment(value)), reading)
				assert.Equal(t, tc.foot, commentTexts(yamlparse.ValueFootComment(pair)), reading)
				assert.Equal(t, tc.held, commentTexts(value.GetComment()), reading)
			}
		})
	}
}
