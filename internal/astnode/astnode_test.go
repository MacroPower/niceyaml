package astnode_test

import (
	"testing"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/goccy/go-yaml/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/internal/yamlparse"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/tokens"
)

// embeddedNode is a struct value that satisfies [ast.Node] through an
// embedded node pointer.
type embeddedNode struct{ *ast.StringNode }

// decoratedNode wraps an [ast.Node] the way a decorator does.
type decoratedNode struct{ ast.Node }

func TestContent(t *testing.T) {
	t.Parallel()

	mapping := &ast.MappingNode{}
	scalar := &ast.StringNode{Value: "a"}
	alias := &ast.AliasNode{Value: scalar}

	tcs := map[string]struct {
		node ast.Node
		want ast.Node
	}{
		"nil":                      {node: nil},
		"typed nil":                {node: (*ast.MappingNode)(nil)},
		"scalar":                   {node: scalar, want: scalar},
		"document":                 {node: &ast.DocumentNode{Body: mapping}, want: mapping},
		"anchor":                   {node: &ast.AnchorNode{Value: mapping}, want: mapping},
		"tag":                      {node: &ast.TagNode{Value: mapping}, want: mapping},
		"explicit key":             {node: &ast.MappingKeyNode{Value: mapping}, want: mapping},
		"typed nil wrapper":        {node: (*ast.AnchorNode)(nil)},
		"wrapper around typed nil": {node: &ast.TagNode{Value: (*ast.MappingNode)(nil)}},
		"nested wrappers": {
			node: &ast.DocumentNode{Body: &ast.AnchorNode{Value: &ast.TagNode{Value: mapping}}},
			want: mapping,
		},
		"alias": {node: alias, want: alias},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := astnode.Content(tc.node)
			if tc.want == nil {
				// Callers assert a pointer type on the result, and a typed
				// nil passes that assertion, so Content returns an untyped
				// nil.
				assert.Equal(t, ast.Node(nil), got)

				return
			}

			assert.Same(t, tc.want, got)
		})
	}
}

func TestIsNil(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		node ast.Node
		want bool
	}{
		"nil":                     {node: nil, want: true},
		"typed nil":               {node: (*ast.StringNode)(nil), want: true},
		"node":                    {node: &ast.StringNode{}},
		"struct embedding a node": {node: embeddedNode{&ast.StringNode{}}},
		"decorator":               {node: decoratedNode{&ast.StringNode{}}},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, astnode.IsNil(tc.node))
		})
	}
}

func TestHasContent(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		node ast.Node
		want bool
	}{
		"nil":                {node: nil},
		"typed nil mapping":  {node: (*ast.MappingNode)(nil)},
		"typed nil scalar":   {node: (*ast.StringNode)(nil)},
		"comment group":      {node: &ast.CommentGroupNode{}},
		"directive":          {node: &ast.DirectiveNode{}},
		"placeholder scalar": {node: &ast.StringNode{Token: tokens.Tokenize("  \n")[0]}},
		"scalar":             {node: &ast.StringNode{Token: tokens.Tokenize("a")[0], Value: "a"}, want: true},
		"mapping":            {node: &ast.MappingNode{}, want: true},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, astnode.HasContent(tc.node))
		})
	}
}

// step follows steps down from node. A string step selects the value of
// the entry with that key, and an int step selects the element at that
// index. It returns the last node with the [astnode.Parent] that holds it.
func step(t *testing.T, node ast.Node, steps ...any) (ast.Node, astnode.Parent) {
	t.Helper()

	var in astnode.Parent

	for _, s := range steps {
		switch s := s.(type) {
		case string:
			mapping, ok := astnode.Content(node).(*ast.MappingNode)
			require.True(t, ok, "step %q reads a mapping", s)

			var found *ast.MappingValueNode

			for _, entry := range mapping.Values {
				if astnode.KeyToken(entry).Value == s {
					found = entry
				}
			}

			require.NotNil(t, found, "mapping holds the key %q", s)

			node, in = found.Value, astnode.Parent{Entry: found}

		case int:
			seq, ok := astnode.Content(node).(*ast.SequenceNode)
			require.True(t, ok, "step %d reads a sequence", s)
			require.Less(t, s, len(seq.Values))

			node, in = seq.Values[s], astnode.Parent{Sequence: seq, Index: s}

		default:
			require.Fail(t, "step is neither a key nor an index")
		}
	}

	return node, in
}

func TestPathToken(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The keys and the indexes from the root down to the node.
		steps []any
		want  string
	}{
		"scalar at the root": {
			input: "abc\n",
			want:  "abc@1:1",
		},
		"tag on a scalar": {
			input: "!!str v\n",
			want:  "v@1:7",
		},
		"scalar under a key": {
			input: "a: v\n",
			steps: []any{"a"},
			want:  "v@1:4",
		},
		"scalar element": {
			input: "- x\n",
			steps: []any{0},
			want:  "x@1:3",
		},
		"block mapping at the root starts at its first key": {
			input: "k: v\n",
			want:  "k@1:1",
		},
		"block mapping at the root with an explicit first key": {
			input: stringtest.LinesLF("? k", ": v"),
			want:  "k@1:3",
		},
		"block mapping at the root with an anchor on the first key": {
			input: "&a k: v\n",
			want:  "k@1:4",
		},
		"block sequence at the root starts at its first element": {
			input: stringtest.LinesLF("- x", "- y"),
			want:  "x@1:3",
		},
		"block sequence of mappings at the root": {
			input: "- k: v\n",
			want:  "k@1:3",
		},
		"flow mapping at the root": {
			input: "{k: v}\n",
			want:  "{@1:1",
		},
		"flow sequence at the root": {
			input: "[x, y]\n",
			want:  "[@1:1",
		},
		"anchor on a flow mapping at the root": {
			input: "&a {k: v}\n",
			want:  "{@1:4",
		},
		"empty mapping at the root": {
			input: "{}\n",
			want:  "{@1:1",
		},
		"empty sequence at the root": {
			input: "[]\n",
			want:  "[@1:1",
		},
		"block mapping under a key": {
			input: stringtest.LinesLF("a:", "  k: v"),
			steps: []any{"a"},
			want:  "a@1:1",
		},
		"block sequence under a key": {
			input: stringtest.LinesLF("a:", "  - x"),
			steps: []any{"a"},
			want:  "a@1:1",
		},
		"flow mapping under a key": {
			input: "a: {k: v}\n",
			steps: []any{"a"},
			want:  "a@1:1",
		},
		"empty sequence under a key": {
			input: "a: []\n",
			steps: []any{"a"},
			want:  "a@1:1",
		},
		"anchor on a mapping under a key": {
			input: stringtest.LinesLF("a: &x", "  k: v"),
			steps: []any{"a"},
			want:  "a@1:1",
		},
		"tag on a mapping under a key": {
			input: stringtest.LinesLF("a: !!map", "  k: v"),
			steps: []any{"a"},
			want:  "a@1:1",
		},
		"mapping under an explicit key": {
			input: stringtest.LinesLF("? a", ": {k: v}"),
			steps: []any{"a"},
			want:  "a@1:3",
		},
		"mapping under a nested key": {
			input: stringtest.LinesLF("a:", "  b:", "    k: v"),
			steps: []any{"a", "b"},
			want:  "b@2:3",
		},
		"block mapping element": {
			input: stringtest.LinesLF("- k: v", "- l: w"),
			steps: []any{1},
			want:  "-@2:1",
		},
		"flow mapping element of a block sequence": {
			input: "- {k: v}\n",
			steps: []any{0},
			want:  "-@1:1",
		},
		"anchor on a block mapping element": {
			input: stringtest.LinesLF("- &x", "  k: v"),
			steps: []any{0},
			want:  "-@1:1",
		},
		"block sequence element of a block sequence": {
			input: "- - x\n",
			steps: []any{0},
			want:  "-@1:1",
		},
		"scalar in a nested block sequence": {
			input: "- - x\n",
			steps: []any{0, 0},
			want:  "x@1:5",
		},
		"first flow mapping element of a flow sequence": {
			input: "[{a: 1}, {b: 2}]\n",
			steps: []any{0},
			want:  "{@1:2",
		},
		"later flow mapping element of a flow sequence": {
			input: "[{a: 1}, {b: 2}]\n",
			steps: []any{1},
			want:  "{@1:10",
		},
		"flow sequence element of a flow sequence": {
			input: "[[x], [y]]\n",
			steps: []any{1},
			want:  "[@1:7",
		},
		"mapping element under a key": {
			input: stringtest.LinesLF("a:", "  - k: v"),
			steps: []any{"a", 0},
			want:  "-@2:3",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			node, in := step(t, yamltest.FirstDocument(t, tc.input).AST(), tc.steps...)

			assert.Equal(t, tc.want, yamltest.TokenPlace(astnode.PathToken(node, in)))
		})
	}

	t.Run("alias is its own token", func(t *testing.T) {
		t.Parallel()

		root := yamltest.FirstDocument(t, stringtest.LinesLF("a: &x {k: v}", "b: *x", "c:", "  - *x")).AST()

		alias, in := step(t, root, "b")
		assert.Same(t, alias.GetToken(), astnode.PathToken(alias, in))

		alias, in = step(t, root, "c", 0)
		assert.Same(t, alias.GetToken(), astnode.PathToken(alias, in))
	})

	t.Run("entry with no key introduces nothing", func(t *testing.T) {
		t.Parallel()

		mapping := yamltest.FirstDocument(t, "{k: v}\n").AST()
		entry := &ast.MappingValueNode{Value: mapping}

		assert.Equal(t, "{@1:1", yamltest.TokenPlace(astnode.PathToken(mapping, astnode.Parent{Entry: entry})))
	})

	t.Run("sequence with no entries introduces nothing", func(t *testing.T) {
		t.Parallel()

		element, in := step(t, yamltest.FirstDocument(t, "- k: v\n").AST(), 0)
		in.Sequence = &ast.SequenceNode{Values: in.Sequence.Values}

		assert.Equal(t, "k@1:3", yamltest.TokenPlace(astnode.PathToken(element, in)))
	})

	t.Run("index outside the sequence introduces nothing", func(t *testing.T) {
		t.Parallel()

		element, in := step(t, yamltest.FirstDocument(t, "- k: v\n").AST(), 0)

		in.Index = 1
		assert.Equal(t, "k@1:3", yamltest.TokenPlace(astnode.PathToken(element, in)))

		in.Index = -1
		assert.Equal(t, "k@1:3", yamltest.TokenPlace(astnode.PathToken(element, in)))
	})

	t.Run("nil node has no token", func(t *testing.T) {
		t.Parallel()

		assert.Nil(t, astnode.PathToken(nil, astnode.Parent{}))
		assert.Nil(t, astnode.PathToken((*ast.MappingNode)(nil), astnode.Parent{}))
	})
}

func TestKeyToken(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  string
	}{
		"plain key":                             {input: "k: v\n", want: "k@1:1"},
		"explicit key leaves out its indicator": {input: stringtest.LinesLF("? k", ": v"), want: "k@1:3"},
		"anchor on the key":                     {input: "&a k: v\n", want: "k@1:4"},
		"tag on the key":                        {input: "!!str k: v\n", want: "k@1:7"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			mapping, ok := yamltest.FirstDocument(t, tc.input).AST().(*ast.MappingNode)
			require.True(t, ok)
			require.Len(t, mapping.Values, 1)

			assert.Equal(t, tc.want, yamltest.TokenPlace(astnode.KeyToken(mapping.Values[0])))
		})
	}

	t.Run("no key has no token", func(t *testing.T) {
		t.Parallel()

		assert.Nil(t, astnode.KeyToken(nil))
		assert.Nil(t, astnode.KeyToken(&ast.MappingValueNode{}))
		assert.Nil(t, astnode.KeyToken(&ast.MappingValueNode{Key: (*ast.StringNode)(nil)}))
	})
}

// parse returns the body of the first document of input, comments
// included.
func parse(t *testing.T, input string) ast.Node {
	t.Helper()

	file, err := parser.ParseBytes([]byte(input), parser.ParseComments)
	require.NoError(t, err)
	require.NotEmpty(t, file.Docs)

	return file.Docs[0].Body
}

// describe returns the type of node and the value of its token.
func describe(node ast.Node) string {
	tk := node.GetToken()
	if tk == nil {
		return node.Type().String()
	}

	return node.Type().String() + ":" + tk.Value
}

func TestInspect(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		node ast.Node
		// The node types whose children the walk skips.
		prune map[ast.NodeType]bool
		want  []string
	}{
		"nil":                    {node: nil},
		"typed nil":              {node: (*ast.MappingNode)(nil)},
		"typed nil below a node": {node: &ast.TagNode{Value: (*ast.StringNode)(nil)}, want: []string{"Tag"}},
		"walk order": {
			node: parse(t, stringtest.LinesLF("a: &x [1, 2] # c", "b: *x")),
			want: []string{
				"Mapping::", "MappingValue::", "String:a", "Anchor:&", "String:x",
				"Sequence:[", "Comment: c", "Integer:1", "Integer:2",
				"MappingValue::", "String:b", "Alias:*", "String:x",
			},
		},
		"pruned": {
			node:  parse(t, stringtest.LinesLF("a: [1, 2]", "b: 3")),
			prune: map[ast.NodeType]bool{ast.SequenceType: true},
			want: []string{
				"Mapping::", "MappingValue::", "String:a", "Sequence:[",
				"MappingValue::", "String:b", "Integer:3",
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got []string

			astnode.Inspect(tc.node, func(n ast.Node) bool {
				got = append(got, describe(n))

				return !tc.prune[n.Type()]
			})

			assert.Equal(t, tc.want, got)
		})
	}
}

func TestSelfContaining(t *testing.T) {
	t.Parallel()

	doc := &ast.DocumentNode{}
	doc.Body = doc

	entryValue := &ast.MappingValueNode{Key: &ast.StringNode{Value: "a"}}
	mapping := &ast.MappingNode{Values: []*ast.MappingValueNode{entryValue}}
	entryValue.Value = mapping

	entryKey := &ast.MappingValueNode{}
	mappingKey := &ast.MappingKeyNode{Value: entryKey}
	entryKey.Key = mappingKey

	seq := &ast.SequenceNode{}
	seq.Values = []ast.Node{&ast.StringNode{Value: "a"}, seq}

	anchorName := &ast.AnchorNode{}
	anchorName.Name = anchorName

	tag := &ast.TagNode{}
	anchor := &ast.AnchorNode{Value: tag}
	tag.Value = anchor

	alias := &ast.AliasNode{}
	alias.Value = alias

	directiveName := &ast.DirectiveNode{}
	directiveName.Name = directiveName

	directive := &ast.DirectiveNode{}
	directive.Values = []ast.Node{directive}

	shared := &ast.SequenceNode{Values: []ast.Node{&ast.StringNode{Value: "a"}}}

	// Each node holds the node before it two times, so 2^100 paths lead to
	// the first one. A walk that follows each path does not end in practice.
	wide := shared
	for range 100 {
		wide = &ast.SequenceNode{Values: []ast.Node{wide, wide}}
	}

	tcs := map[string]struct {
		node ast.Node
		want ast.Node
	}{
		"nil":                          {},
		"typed nil":                    {node: (*ast.MappingNode)(nil)},
		"nil nodes in a tree":          {node: &ast.MappingNode{Values: []*ast.MappingValueNode{nil, {}}}},
		"parsed tree":                  {node: parse(t, "a: &x !t {k: [1]}\nb:\n- *x\n- |\n  c\n")},
		"scalar":                       {node: &ast.StringNode{Value: "a"}},
		"node at two places":           {node: &ast.SequenceNode{Values: []ast.Node{shared, shared}}},
		"nodes at many places":         {node: wide},
		"document":                     {node: doc, want: doc},
		"mapping through its entry":    {node: mapping, want: mapping},
		"entry through its mapping":    {node: entryValue, want: entryValue},
		"explicit key":                 {node: mappingKey, want: mappingKey},
		"entry through its key":        {node: entryKey, want: entryKey},
		"sequence":                     {node: seq, want: seq},
		"anchor through its name":      {node: anchorName, want: anchorName},
		"anchor through its value":     {node: anchor, want: anchor},
		"tag":                          {node: tag, want: tag},
		"alias":                        {node: alias, want: alias},
		"directive through its name":   {node: directiveName, want: directiveName},
		"directive through its values": {node: directive, want: directive},
		"below a node": {
			node: &ast.SequenceNode{Values: []ast.Node{shared, &ast.TagNode{Value: seq}}},
			want: seq,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := astnode.SelfContaining(tc.node)
			if tc.want == nil {
				assert.Nil(t, got)
			} else {
				assert.Same(t, tc.want, got)
			}
		})
	}
}

func TestNodes(t *testing.T) {
	t.Parallel()

	var got []string

	for _, n := range astnode.Nodes(parse(t, stringtest.LinesLF("# head", "a: 1 # line"))) {
		got = append(got, describe(n))
	}

	assert.Equal(t, []string{"Mapping::", "MappingValue::", "String:a", "Integer:1"}, got)
	assert.Empty(t, astnode.Nodes(nil))
}

func TestToken(t *testing.T) {
	t.Parallel()

	scalar := &ast.StringNode{Token: token.New("a", "a", nil), Value: "a"}

	assert.Same(t, scalar.Token, astnode.Token(scalar))
	assert.Nil(t, astnode.Token(nil))
	assert.Nil(t, astnode.Token((*ast.StringNode)(nil)))
}

func TestName(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		node ast.Node
		want string
		ok   bool
	}{
		"scalar":    {node: &ast.StringNode{Token: token.New("x", "x", nil)}, want: "x", ok: true},
		"no token":  {node: &ast.StringNode{}},
		"nil":       {node: nil},
		"typed nil": {node: (*ast.StringNode)(nil)},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, ok := astnode.Name(tc.node)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.ok, ok)
		})
	}
}

func TestExtent(t *testing.T) {
	t.Parallel()

	at := func(off int) *token.Token {
		return &token.Token{Position: &token.Position{Offset: off}}
	}

	tcs := map[string]struct {
		extent astnode.Extent
		want   astnode.Extent
	}{
		"empty":     {extent: astnode.Extent{}, want: astnode.Extent{}},
		"one token": {extent: astnode.Extent{}.With(at(4)), want: astnode.Extent{Lo: 4, Hi: 4, OK: true}},
		"tokens widen it": {
			extent: astnode.Extent{}.With(at(4)).With(at(9)).With(at(2)),
			want:   astnode.Extent{Lo: 2, Hi: 9, OK: true},
		},
		"no position changes nothing": {
			extent: astnode.Extent{}.With(at(4)).With(&token.Token{}).With(nil),
			want:   astnode.Extent{Lo: 4, Hi: 4, OK: true},
		},
		"union": {
			extent: astnode.Extent{Lo: 1, Hi: 3, OK: true}.Union(astnode.Extent{Lo: 6, Hi: 8, OK: true}),
			want:   astnode.Extent{Lo: 1, Hi: 8, OK: true},
		},
		"union with empty": {
			extent: astnode.Extent{}.Union(astnode.Extent{Lo: 6, Hi: 8, OK: true}).Union(astnode.Extent{}),
			want:   astnode.Extent{Lo: 6, Hi: 8, OK: true},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, tc.extent)
		})
	}

	t.Run("holds", func(t *testing.T) {
		t.Parallel()

		e := astnode.Extent{Lo: 2, Hi: 5, OK: true}

		assert.False(t, e.Holds(1))
		assert.True(t, e.Holds(2))
		assert.True(t, e.Holds(5))
		assert.False(t, e.Holds(6))
		assert.False(t, astnode.Extent{}.Holds(0))
	})
}

func TestExtentOf(t *testing.T) {
	t.Parallel()

	// The go-yaml parser counts the offsets of the first line from 1.
	tcs := map[string]struct {
		input    string
		comments astnode.Extent
		content  astnode.Extent
	}{
		"scalar": {
			input:    "abc\n",
			comments: astnode.Extent{Lo: 1, Hi: 1, OK: true},
			content:  astnode.Extent{Lo: 1, Hi: 1, OK: true},
		},
		"flow mapping ends at its brace": {
			input:    "{a: 1}\n",
			comments: astnode.Extent{Lo: 1, Hi: 6, OK: true},
			content:  astnode.Extent{Lo: 1, Hi: 6, OK: true},
		},
		"block sequence starts at its dash": {
			input:    stringtest.LinesLF("- a", "- b"),
			comments: astnode.Extent{Lo: 1, Hi: 7, OK: true},
			content:  astnode.Extent{Lo: 1, Hi: 7, OK: true},
		},
		"comment after a value": {
			input:    "a: 1 # c\n",
			comments: astnode.Extent{Lo: 1, Hi: 6, OK: true},
			content:  astnode.Extent{Lo: 1, Hi: 4, OK: true},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			node := parse(t, tc.input)

			assert.Equal(t, tc.comments, astnode.ExtentOf(node, true))
			assert.Equal(t, tc.content, astnode.ExtentOf(node, false))
		})
	}

	t.Run("matches the bounds", func(t *testing.T) {
		t.Parallel()

		// The file that each input parses to.
		files := map[string]*ast.File{}

		for _, input := range []string{
			stringtest.LinesLF("# head", "a: 1 # line", "b: [x, y] # tail"),
			stringtest.LinesLF("- &a {k: v}", "- *a", "-"),
			stringtest.LinesLF("<<: [*a, *b]", "? k", ": v"),
			stringtest.LinesLF("a: |", "  text", "# foot"),
			stringtest.LinesLF("%YAML 1.2", "---", "!!map {a: 1}"),
		} {
			file, err := parser.ParseBytes([]byte(input), parser.ParseComments)
			require.NoError(t, err)

			files[input] = file
		}

		// The parser of yamlparse gives the comment after the ":" of a key to
		// the value below the key.
		for _, input := range []string{
			stringtest.LinesLF("a: # d", "  b"),
			stringtest.LinesLF("a: # d", "  # d2", "  b # e"),
			stringtest.LinesLF("a: # d", "  &x", "  b: c"),
			stringtest.LinesLF("x: # d", "  &y b", "z: *y"),
			stringtest.LinesLF("a: # d", "  &x | # e", "    b"),
			stringtest.LinesLF("a: # d", "  !t [b] # e"),
		} {
			file, err := yamlparse.ParseBytes([]byte(input), yamlparse.ParseComments)
			require.NoError(t, err)

			files[input] = file
		}

		for input, file := range files {
			for _, n := range astnode.Nodes(file.Docs[0]) {
				first, last := astnode.Bounds(n)

				want := astnode.Extent{}
				if len(first) > 0 {
					want = astnode.Extent{Lo: first[0].Position.Offset, Hi: last[0].Position.Offset, OK: true}
				}

				assert.Equal(t, want, astnode.ExtentOf(n, true), "%q: %s", input, describe(n))

				start := astnode.StartToken(n)
				if start != nil {
					assert.Equal(t, start.Position.Offset, astnode.ExtentOf(n, false).Lo)
				}
			}
		}
	})

	t.Run("nil", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, astnode.Extent{}, astnode.ExtentOf(nil, true))
		assert.Equal(t, astnode.Extent{}, astnode.ExtentOf((*ast.MappingNode)(nil), false))
	})
}

func TestBounds(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input       string
		first, last []string
	}{
		"block mapping": {
			input: stringtest.LinesLF("a: 1", "b: 2"),
			first: []string{"a@1:1"},
			last:  []string{"2@2:4"},
		},
		"comment counts": {
			input: "a: 1 # c\n",
			first: []string{"a@1:1"},
			last:  []string{" c@1:6"},
		},
		"flow sequence ends at its bracket": {
			input: "[a, b]\n",
			first: []string{"[@1:1"},
			last:  []string{"]@1:6"},
		},
		"implicit null shares the offset of its dash": {
			input: stringtest.LinesLF("- a", "-"),
			first: []string{"-@1:1", "-@1:1"},
			last:  []string{"-@2:1", "null@2:3"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			first, last := astnode.Bounds(parse(t, tc.input))

			assert.Equal(t, tc.first, places(first))
			assert.Equal(t, tc.last, places(last))
		})
	}

	t.Run("nil", func(t *testing.T) {
		t.Parallel()

		first, last := astnode.Bounds((*ast.MappingNode)(nil))
		assert.Nil(t, first)
		assert.Nil(t, last)
	})
}

func TestBounds_ColonComment(t *testing.T) {
	t.Parallel()

	// The parser of yamlparse gives the comment after the ":" to the value
	// below the key. That comment stands on the line of the key, so the
	// bounds of the value leave it out. The bounds of the entry span it,
	// because they start at the key.
	tcs := map[string]struct {
		input       string
		first, last []string
	}{
		"scalar": {
			input: stringtest.LinesLF("a: # c", "  b"),
			first: []string{"b@2:3"},
			last:  []string{"b@2:3"},
		},
		"scalar below a comment line": {
			input: stringtest.LinesLF("a: # c", "  # d", "  b"),
			first: []string{" d@2:3"},
			last:  []string{"b@3:3"},
		},
		"anchor of a block mapping": {
			input: stringtest.LinesLF("a: # c", "  &x", "  b: 1"),
			first: []string{"&@2:3"},
			last:  []string{"1@3:6"},
		},
		"block scalar": {
			input: stringtest.LinesLF("a: # c", "  | # e", "    b"),
			first: []string{"|@2:3"},
			last:  []string{"b\n@3:5"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			entry := firstCopyEntry(t, tc.input)

			first, last := astnode.Bounds(entry.Value)
			assert.Equal(t, tc.first, places(first))
			assert.Equal(t, tc.last, places(last))

			first, _ = astnode.Bounds(entry)
			assert.Equal(t, []string{"a@1:1"}, places(first))
		})
	}
}

func TestBoundsFinder(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
	}{
		"anchor in a flow mapping": {
			input: "a: {k: &x [p, q], j: 1}\n",
		},
		"anchor at the end of a block mapping": {
			input: stringtest.LinesLF("a:", "  k: 1", "  j: &x", "    p: 1 # tail"),
		},
		"anchor at the start of a block sequence": {
			input: stringtest.LinesLF("- &x {k: v}", "- *x", "-"),
		},
		"anchors inside each other": {
			input: "a: &x [&y [&z p, q], r] # tail\n",
		},
		"anchor on a sequence that ends in a null": {
			input: stringtest.LinesLF("- &x", "  - a", "  -"),
		},
		"no anchor": {
			input: stringtest.LinesLF("# head", "a: 1 # line", "b: [x, y] # tail"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// A walk that adds the bounds of each anchor below a node, instead of
			// visiting the anchor, finds the bounds of the node.
			for _, n := range astnode.Nodes(parse(t, tc.input)) {
				var b astnode.BoundsFinder

				astnode.Inspect(n, func(node ast.Node) bool {
					if _, ok := node.(*ast.AnchorNode); !ok || node == n {
						return b.Visit(node)
					}

					first, last := astnode.Bounds(node)
					require.NotEmpty(t, first)

					b.Add(first[0])
					b.Add(last[0])

					return false
				})

				wantFirst, wantLast := astnode.Bounds(n)
				first, last := b.Bounds()

				require.NotEmpty(t, first, describe(n))
				require.NotEmpty(t, last, describe(n))
				assert.Same(t, wantFirst[0], first[0], describe(n))
				assert.Same(t, wantLast[0], last[0], describe(n))
			}
		})
	}

	t.Run("zero value", func(t *testing.T) {
		t.Parallel()

		var b astnode.BoundsFinder

		b.Add(nil)
		b.Add(&token.Token{})

		first, last := b.Bounds()
		assert.Nil(t, first)
		assert.Nil(t, last)
	})
}

// places returns the place of each token, as [yamltest.TokenPlace] writes
// it.
func places(tks token.Tokens) []string {
	var out []string

	for _, tk := range tks {
		out = append(out, yamltest.TokenPlace(tk))
	}

	return out
}

func TestStartToken(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		node ast.Node
		want string
	}{
		"comment before a value": {node: parse(t, stringtest.LinesLF("# c", "a: 1")), want: "a@2:1"},
		"anchor":                 {node: parse(t, "&x [1]\n"), want: "&@1:1"},
		"nil":                    {node: nil},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, yamltest.TokenPlace(astnode.StartToken(tc.node)))
		})
	}
}

// firstEntry returns the first entry of the mapping that input holds.
func firstEntry(t *testing.T, input string) *ast.MappingValueNode {
	t.Helper()

	entries, ok := astnode.Entries(parse(t, input))
	require.True(t, ok)
	require.NotEmpty(t, entries)

	return entries[0]
}

// firstCopyEntry returns the first entry of the mapping that input holds,
// in the tree that [yamlparse.ParseBytes] returns.
func firstCopyEntry(t *testing.T, input string) *ast.MappingValueNode {
	t.Helper()

	file, err := yamlparse.ParseBytes([]byte(input), yamlparse.ParseComments)
	require.NoError(t, err)
	require.NotEmpty(t, file.Docs)

	entries, ok := astnode.Entries(file.Docs[0].Body)
	require.True(t, ok)
	require.NotEmpty(t, entries)

	return entries[0]
}

func TestSplitColonComment(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		node  func(*ast.MappingValueNode) ast.Node
		input string
		colon []string
		own   []string
	}{
		"scalar below the key": {
			input: stringtest.LinesLF("a: # c", "  b"),
			colon: []string{" c"},
		},
		"scalar below a comment line": {
			input: stringtest.LinesLF("a: # c", "  # d", "  b"),
			colon: []string{" c"},
			own:   []string{" d"},
		},
		"block scalar with a comment of its own": {
			input: stringtest.LinesLF("a: # c", "  | # e", "    b"),
			colon: []string{" c"},
			own:   []string{" e"},
		},
		"name of the anchor of a block mapping": {
			input: stringtest.LinesLF("a: # c", "  &x", "  b: 1"),
			node: func(e *ast.MappingValueNode) ast.Node {
				anchor, ok := e.Value.(*ast.AnchorNode)
				if !ok {
					return nil
				}

				return anchor.Name
			},
			colon: []string{" c"},
		},
		"scalar on the line of the key": {
			input: "a: b # c\n",
			own:   []string{" c"},
		},
		"null on the line of the key": {
			input: "a: # c\n",
			own:   []string{" c"},
		},
		"key above a block sequence": {
			input: stringtest.LinesLF("a: # c", "  - b"),
			node:  func(e *ast.MappingValueNode) ast.Node { return e.Key },
			own:   []string{" c"},
		},
		"node without a comment": {
			input: stringtest.LinesLF("a:", "  b"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			entry := firstCopyEntry(t, tc.input)

			node := entry.Value
			if tc.node != nil {
				node = tc.node(entry)
			}

			require.NotNil(t, node)

			colon, own := astnode.SplitColonComment(node)
			assert.Equal(t, tc.colon, groupTexts(colon), "colon")
			assert.Equal(t, tc.own, groupTexts(own), "own")
		})
	}
}

// groupTexts returns the text of each comment of g, or nil for a nil
// group.
func groupTexts(g *ast.CommentGroupNode) []string {
	if g == nil {
		return nil
	}

	var texts []string

	for _, c := range g.Comments {
		texts = append(texts, c.Token.Value)
	}

	return texts
}

func TestIsMergeKey(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		key  ast.Node
		want bool
	}{
		"merge key":          {key: firstEntry(t, "<<: {a: 1}\n").Key, want: true},
		"explicit merge key": {key: &ast.MappingKeyNode{Value: &ast.MergeKeyNode{}}, want: true},
		"anchored merge key": {key: firstEntry(t, "&k <<: {a: 1}\n").Key, want: true},
		"quoted key":         {key: firstEntry(t, "'<<': {a: 1}\n").Key},
		"plain key":          {key: firstEntry(t, "a: 1\n").Key},
		"nil":                {key: nil},
		"typed nil":          {key: (*ast.MappingKeyNode)(nil)},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, astnode.IsMergeKey(tc.key))
		})
	}
}

func TestMergeValues(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  []string
	}{
		"one alias":           {input: "<<: *a\n", want: []string{"Alias:*"}},
		"sequence of aliases": {input: "<<: [*a, &b !t {k: v}]\n", want: []string{"Alias:*", "Mapping:{"}},
		"no merge key":        {input: "a: *a\n"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got []string

			for _, n := range astnode.MergeValues(firstEntry(t, tc.input)) {
				got = append(got, describe(n))
			}

			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("nil entry", func(t *testing.T) {
		t.Parallel()

		assert.Nil(t, astnode.MergeValues(nil))
	})
}

func TestEntries(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		node ast.Node
		want int
		ok   bool
	}{
		"mapping":              {node: parse(t, stringtest.LinesLF("a: 1", "b: 2")), want: 2, ok: true},
		"mapping of one entry": {node: firstEntry(t, "a: 1\n"), want: 1, ok: true},
		"anchored mapping":     {node: parse(t, "&x {a: 1, b: 2, c: 3}\n"), want: 3, ok: true},
		"sequence":             {node: parse(t, "[a]\n")},
		"typed nil":            {node: (*ast.MappingNode)(nil)},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, ok := astnode.Entries(tc.node)
			assert.Len(t, got, tc.want)
			assert.Equal(t, tc.ok, ok)
		})
	}
}

func TestIsNullTag(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  bool
	}{
		"shorthand":              {input: "a: !!null x\n", want: true},
		"shorthand on an alias":  {input: "a: !!null *k\n", want: true},
		"verbatim":               {input: "a: !<tag:yaml.org,2002:null> x\n", want: true},
		"handle of core schema":  {input: "%TAG !e! tag:yaml.org,2002:\n---\na: !e!null x\n", want: true},
		"handle of other schema": {input: "%TAG !! tag:example.com,2000:\n---\na: !!null x\n"},
		"local tag":              {input: "a: !null x\n"},
		"other core tag":         {input: "a: !!str x\n"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			file, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			require.NoError(t, err)
			require.NotEmpty(t, file.Docs)

			// The parser puts a %TAG directive in a document of its own.
			entries, ok := astnode.Entries(file.Docs[len(file.Docs)-1].Body)
			require.True(t, ok)
			require.Len(t, entries, 1)

			tag, ok := entries[0].Value.(*ast.TagNode)
			require.True(t, ok)
			assert.Equal(t, tc.want, astnode.IsNullTag(tag))
		})
	}
}

func TestIsTaggedNull(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  bool
	}{
		"null tag over a value":     {input: "a: !!null x\n", want: true},
		"null tag over a mapping":   {input: "a: !!null {b: 1}\n"},
		"null tag over a sequence":  {input: "a: !!null [1]\n"},
		"map tag over no value":     {input: "a: !!map\n", want: true},
		"map tag over a mapping":    {input: "a: !!map {}\n"},
		"local tag over no value":   {input: "a: !local\n", want: true},
		"anchor on a tagged null":   {input: "a: &x !!seq\n", want: true},
		"string tag over no value":  {input: "a: !!str\n"},
		"integer tag over no value": {input: "a: !!int\n"},
		"binary tag over no value":  {input: "a: !!binary\n"},
		"local tag over a tilde":    {input: "a: !local ~\n"},
		"local tag over a value":    {input: "a: !local x\n"},
		"null tag over an alias":    {input: "a: !!null *k\n", want: true},
		"local tag over an alias":   {input: "a: !local *k\n"},
		"redefined handle over no value": {
			input: "%TAG !! tag:example.com,2000:\n---\na: !!map\n",
		},
		"no tag": {input: "a: x\n"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			file, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			require.NoError(t, err)
			require.NotEmpty(t, file.Docs)

			// The parser puts a %TAG directive in a document of its own.
			entries, ok := astnode.Entries(file.Docs[len(file.Docs)-1].Body)
			require.True(t, ok)
			require.Len(t, entries, 1)

			assert.Equal(t, tc.want, astnode.IsTaggedNull(entries[0].Value))
		})
	}
}

func TestIsConvertedNull(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  bool
	}{
		"string tag over no value":  {input: "a: !!str\n", want: true},
		"anchor on a string tag":    {input: "a: &x !!str\n", want: true},
		"local tag over no value":   {input: "a: !local\n", want: true},
		"null tag over a null":      {input: "a: !!null ~\n", want: true},
		"binary tag over no value":  {input: "a: !!binary\n", want: true},
		"integer tag over no value": {input: "a: !!int\n"},
		"boolean tag over no value": {input: "a: !!bool\n"},
		"string tag over a value":   {input: "a: !!str x\n"},
		"string tag over an alias":  {input: "x: &x\na: !!str *x\n"},
		"map tag over a mapping":    {input: "a: !!map {}\n"},
		"no tag":                    {input: "a:\n"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			entries, ok := astnode.Entries(parse(t, tc.input))
			require.True(t, ok)

			assert.Equal(t, tc.want, astnode.IsConvertedNull(entries[len(entries)-1].Value))
		})
	}
}

func TestScalarText(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  string
		// Whether the value holds a scalar.
		scalar bool
	}{
		"plain scalar":          {input: "a: b c\n", want: "b c", scalar: true},
		"folded plain scalar":   {input: "a: b\n  c\n", want: "b c", scalar: true},
		"double-quoted scalar":  {input: `a: "b\tc"` + "\n", want: "b\tc", scalar: true},
		"single-quoted scalar":  {input: "a: 'it''s'\n", want: "it's", scalar: true},
		"literal block scalar":  {input: "a: |-\n  b\n  c\n", want: "b\nc", scalar: true},
		"folded block scalar":   {input: "a: >\n  b\n  c\n", want: "b c\n", scalar: true},
		"empty block scalar":    {input: "a: |\n", want: "", scalar: true},
		"tagged and anchored":   {input: "a: &x !!str |-\n  b\n", want: "b", scalar: true},
		"integer":               {input: "a: 0x10\n", want: "0x10", scalar: true},
		"null":                  {input: "a: ~\n", want: "~", scalar: true},
		"entry without a value": {input: "a:\n"},
		"mapping":               {input: "a: {b: 1}\n"},
		"sequence":              {input: "a: [1]\n"},
		"alias":                 {input: "x: &x 1\na: *x\n"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			entries, ok := astnode.Entries(parse(t, tc.input))
			require.True(t, ok)

			got, scalar := astnode.ScalarText(entries[len(entries)-1].Value)
			assert.Equal(t, tc.scalar, scalar)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestIsScalar(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		node ast.Node
		want bool
	}{
		"nil":      {node: nil},
		"mapping":  {node: &ast.MappingNode{}},
		"sequence": {node: &ast.SequenceNode{}},
		"scalar":   {node: &ast.StringNode{}, want: true},
		"alias":    {node: &ast.AliasNode{}, want: true},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, astnode.IsScalar(tc.node))
		})
	}
}
