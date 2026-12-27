package astnode_test

import (
	"testing"

	"github.com/goccy/go-yaml/ast"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/paths"
)

func TestConverted(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The type of the node that Converted returns for the value of m.
		want ast.NodeType
	}{
		"string tag on an alias of a sequence": {input: "a: &k [x, y]\nm: !!str *k\n", want: ast.TagType},
		"null tag on an alias of a mapping":    {input: "a: &k {p: 1}\nm: !!null *k\n", want: ast.TagType},
		"anchor over a string tag on an alias": {input: "a: &k [x]\nm: &x !!str *k\n", want: ast.TagType},
		"local tag on an alias":                {input: "a: &k [x]\nm: !t *k\n", want: ast.AliasType},
		"local tag on a mapping":               {input: "m: !t {p: 1}\n", want: ast.MappingType},
		"string tag on a scalar":               {input: "m: !!str 16\n", want: ast.TagType},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)

			node, err := doc.DocumentResolver().Node(paths.MustParse("$.m"))
			require.NoError(t, err)

			got := astnode.Converted(node)
			require.NotNil(t, got)
			assert.Equal(t, tc.want, got.Type())
		})
	}
}

func TestConvertsCollection(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		tag      string
		converts bool
	}{
		"string":          {tag: "!!str", converts: true},
		"null":            {tag: "!!null", converts: true},
		"integer":         {tag: "!!int", converts: true},
		"float":           {tag: "!!float", converts: true},
		"boolean":         {tag: "!!bool", converts: true},
		"verbatim string": {tag: "!<tag:yaml.org,2002:str>", converts: true},
		"local tag":       {tag: "!t"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, "a: &k {p: 1}\nm: "+tc.tag+" *k\n")

			node, err := doc.DocumentResolver().Node(paths.MustParse("$.m"))
			require.NoError(t, err)

			tag, ok := node.(*ast.TagNode)
			require.True(t, ok)
			assert.Equal(t, tc.converts, astnode.ConvertsCollection(tag))
		})
	}
}

func TestWrittenNullValue(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The text of the value that WrittenNullValue returns for $.m, or ""
		// when it reports false.
		want string
		ok   bool
	}{
		"tilde":                      {input: "m: !!str ~\n", want: "~", ok: true},
		"null word":                  {input: "m: !!str Null\n", want: "Null", ok: true},
		"anchor below the tag":       {input: "m: !!str &a null\n", want: "&a null", ok: true},
		"verbatim tag":               {input: "m: !<tag:yaml.org,2002:str> ~\n", want: "~", ok: true},
		"binary tag":                 {input: "m: !!binary NULL\n", want: "NULL", ok: true},
		"binary tag without a value": {input: "m: !!binary\n"},
		"tag without a value":        {input: "m: !!str\n"},
		"string under the tag":       {input: "m: !!str x\n"},
		"written null under null":    {input: "m: !!null ~\n"},
		"written null under a local": {input: "m: !t ~\n"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)

			node, err := doc.DocumentResolver().Node(paths.MustParse("$.m"))
			require.NoError(t, err)

			tag, ok := node.(*ast.TagNode)
			require.True(t, ok)

			before := tag.Value

			got, ok := astnode.WrittenNullValue(tag)
			assert.Equal(t, tc.ok, ok)
			assert.Same(t, before, tag.Value)

			if !tc.ok {
				assert.Nil(t, got)

				return
			}

			assert.Equal(t, tc.want, got.String())
			assert.Equal(t, ast.StringType, astnode.Content(got).Type())
			assert.IsType(t, &ast.NullNode{}, astnode.Content(before))
		})
	}
}
