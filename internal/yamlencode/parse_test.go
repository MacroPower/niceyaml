package yamlencode_test

import (
	"errors"
	"testing"

	"github.com/goccy/go-yaml/ast"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	up "github.com/goccy/go-yaml"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/internal/docparse"
	yaml "go.jacobcolvin.com/niceyaml/internal/yamlencode"
)

// TestMarshal_anchoredValueUnderScalarTag checks the marshaler texts with
// an anchor under a scalar tag that go-yaml reserves, where the anchor
// stands apart from its value. The copy reads the line after the value, as
// a decode of niceyaml reads it, and it drops every comment. A decode of
// its output thus reads the value of the input. A decode refuses a
// collection under such a tag, so a decode of the output then fails as the
// decode of the input does.
func TestMarshal_anchoredValueUnderScalarTag(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  string
		// Marshals the text as the value of a in a map with the key z
		// after it.
		inMap bool
	}{
		"key after a flow sequence": {
			input: stringtest.LinesLF("p: !!str &k [1]", "q: 1"),
			want:  stringtest.LinesLF("p: !!str &k [1]", "q: 1"),
		},
		"comment line after a flow sequence": {
			input: stringtest.LinesLF("p: !!str &k [1]", "# l", "q: 1"),
			want:  stringtest.LinesLF("p: !!str &k [1]", "q: 1"),
		},
		"comment lines after a flow sequence": {
			input: stringtest.LinesLF("p: !!str &k [1]", "# l", "# m", "q: 1"),
			want:  stringtest.LinesLF("p: !!str &k [1]", "q: 1"),
		},
		"line comment after a flow sequence": {
			input: stringtest.LinesLF("p: !!str &k [1] # l", "q: 1"),
			want:  stringtest.LinesLF("p: !!str &k [1]", "q: 1"),
		},
		"flow mapping in a sequence entry": {
			input: stringtest.LinesLF("- a: !!null &k {x: 1}", "  # c", "  b: 2", "- 3"),
			want:  stringtest.LinesLF("- a: !!null &k {x: 1}", "  b: 2", "- 3"),
		},
		"scalar below the anchor": {
			input: stringtest.LinesLF("r: !!int &j", "  4", "# m", "s: 5"),
			want:  stringtest.LinesLF("r: !!int &j 4", "s: 5"),
		},
		"comment line inside a value below the anchor": {
			input: stringtest.LinesLF("r: !!int &j", "  # m", "  4", "s: 5"),
			want:  stringtest.LinesLF("r: !!int &j 4", "s: 5"),
		},
		"two values": {
			input: stringtest.LinesLF("p: !!str &k [1]", "# l", "q: 1", "r: !!int &j [2]", "s: 5"),
			want:  stringtest.LinesLF("p: !!str &k [1]", "q: 1", "r: !!int &j [2]", "s: 5"),
		},
		"other comments": {
			input: stringtest.LinesLF("a: 1 # x", "# y", "p: !!int &k", "  4", "# l", "q: 1 # z"),
			want:  stringtest.LinesLF("a: 1", "p: !!int &k 4", "q: 1"),
		},
		"foot comment and comment line after a block sequence": {
			input: stringtest.LinesLF("p: !!str &k", "  - 1", "  # f", "# l", "q: 1"),
			want:  stringtest.LinesLF("p: !!str &k", "  - 1", "q: 1"),
		},
		"sequence entry after a flow sequence": {
			input: stringtest.LinesLF("- !!str &k [1]", "- 2"),
			want:  stringtest.LinesLF("- !!str &k [1]", "- 2"),
		},
		"comment line after a flow sequence before a sequence entry": {
			input: stringtest.LinesLF("- !!str &k [1]", "# c", "- 2"),
			want:  stringtest.LinesLF("- !!str &k [1]", "- 2"),
		},
		"line comment after a flow sequence before a sequence entry": {
			input: stringtest.LinesLF("- !!str &k [1] # c", "- 2"),
			want:  stringtest.LinesLF("- !!str &k [1]", "- 2"),
		},
		"flow sequence in a nested sequence": {
			input: stringtest.LinesLF("- - !!str &k [1]", "  # c", "  - 2", "- 3"),
			want:  stringtest.LinesLF("- - !!str &k [1]", "  - 2", "- 3"),
		},
		"flow sequence in a mapping before a sequence entry": {
			input: stringtest.LinesLF("- a: !!str &k [1]", "  # c", "- 2"),
			want:  stringtest.LinesLF("- a: !!str &k [1]", "- 2"),
		},
		"two values before sequence entries": {
			input: stringtest.LinesLF("- !!str &k [1]", "- 2", "- !!int &j [3]", "- 4"),
			want:  stringtest.LinesLF("- !!str &k [1]", "- 2", "- !!int &j [3]", "- 4"),
		},
		"scalar on the line of the anchor": {
			input: stringtest.LinesLF("- !!str &k x", "# c", "- 2", "- !!int &j", "  1", "# d", "- 3"),
			want:  stringtest.LinesLF("- !!str &k x", "- 2", "- !!int &j 1", "- 3"),
		},
		"flow sequence in a flow sequence": {
			input: stringtest.LinesLF("[!!str &k [1], 2]"),
			want:  stringtest.LinesLF("[!!str &k [1], 2]"),
		},
		"flow sequence in a flow mapping": {
			input: stringtest.LinesLF("{a: !!str &k [1], b: 2}"),
			want:  stringtest.LinesLF("{a: !!str &k [1], b: 2}"),
		},
		"comment line after an anchor without a value": {
			// The copy drops the comment, and the anchor at the end of the
			// text holds a null under the tag, which a decode reads as "".
			input: stringtest.LinesLF("k1: !!str &e", "# c"),
			inMap: true,
			want:  stringtest.LinesLF("a:", "  k1: !!str &e", "z: 1"),
		},
		"comment line after an anchor without a value in a sequence": {
			input: stringtest.LinesLF("- !!str &e", "# c"),
			inMap: true,
			want:  stringtest.LinesLF("a:", "- !!str &e", "z: 1"),
		},
		"anchor without a value in a sequence": {
			input: stringtest.LinesLF("- &e"),
			inMap: true,
			want:  stringtest.LinesLF("a:", "- &e", "z: 1"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var value any = rawYAML(tc.input)

			if tc.inMap {
				value = map[string]any{"a": rawYAML(tc.input), "z": 1}
			}

			got, err := yaml.Marshal(value)
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))

			// A decode refuses a collection under a scalar tag, so the
			// output then fails as the input does.
			var want, back any

			wantErr := niceyaml.NewSourceFromString(tc.input).DecodeInto(t.Context(), &want)
			backErr := niceyaml.NewSourceFromString(string(got)).DecodeInto(t.Context(), &back)

			if wantErr != nil {
				require.EqualError(t, backErr, wantErr.Error())

				return
			}

			require.NoError(t, backErr)

			if tc.inMap {
				want = map[string]any{"a": want, "z": uint64(1)}
			}

			assert.Equal(t, want, back)
		})
	}
}

// TestMarshal_documents checks that the copy writes the node of a
// marshaler text with one document that holds a node. It refuses a text
// with more than one such document, but go-yaml's encoder writes the first
// document. It also refuses a text with a directive. Go-yaml's encoder
// writes the directive alone for a text with one before its value.
func TestMarshal_documents(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		err   error
		input string
		want  string
		msg   string
	}{
		"document start": {
			input: stringtest.LinesLF("---", "a: 1"),
			want:  stringtest.LinesLF("a: 1"),
		},
		"empty document after the value": {
			input: stringtest.LinesLF("a: 1", "---"),
			want:  stringtest.LinesLF("a: 1"),
		},
		"empty document before the value": {
			input: stringtest.LinesLF("---", "---", "a: 1"),
			want:  stringtest.LinesLF("a: 1"),
		},
		"two documents": {
			input: stringtest.LinesLF("a: 1", "---", "b: 2"),
			err:   yaml.ErrDocuments,
			msg:   "a document starts at line 3",
		},
		"second document with an explicit key": {
			input: stringtest.LinesLF("a: 1", "---", "? x", ": y"),
			err:   yaml.ErrDocuments,
			msg:   "a document starts at line 3",
		},
		"two documents after an empty one": {
			input: stringtest.LinesLF("---", "a: 1", "...", "---", "b: 2"),
			err:   yaml.ErrDocuments,
			msg:   "a document starts at line 5",
		},
		"YAML directive": {
			input: stringtest.LinesLF("%YAML 1.2", "---", "a: 1"),
			err:   yaml.ErrDirective,
			msg:   "%YAML at line 1",
		},
		"TAG directive": {
			input: stringtest.LinesLF("%TAG !e! tag:example.com,2000:", "---", "!e!x a"),
			err:   yaml.ErrDirective,
			msg:   "%TAG at line 1",
		},
		"directive alone": {
			input: stringtest.LinesLF("%YAML 1.2", "---"),
			err:   yaml.ErrDirective,
		},
		"comment alone": {
			input: "# c",
			err:   yaml.ErrNoNode,
		},
		"empty text": {
			input: "",
			err:   yaml.ErrNoNode,
		},
		"empty documents": {
			input: stringtest.LinesLF("# a", "---", "# b"),
			err:   yaml.ErrNoNode,
		},
		"directive before the second document": {
			input: stringtest.LinesLF("a: 1", "...", "%YAML 1.2", "---", "b: 2"),
			err:   yaml.ErrDirective,
			msg:   "%YAML at line 3",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := yaml.Marshal(map[string]any{"k": rawYAML(tc.input)})
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				require.ErrorContains(t, err, tc.msg)

				return
			}

			require.NoError(t, err)

			want, err := yaml.Marshal(map[string]any{"k": rawYAML(tc.want)})
			require.NoError(t, err)
			assert.Equal(t, string(want), string(got))
		})
	}
}

// TestMarshal_noNode checks that the copy refuses a marshaler text without
// a node in each place of a value. Go-yaml's encoder returns a nil node
// for such a text. Its printer writes that node as "<nil>" or as a panic
// message, and its encode of a struct field panics on the node.
func TestMarshal_noNode(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input any
	}{
		"value": {
			input: rawYAML("# c"),
		},
		"map value": {
			input: map[string]rawYAML{"v": "# c"},
		},
		"sequence entry": {
			input: []rawYAML{"# c"},
		},
		"struct field": {
			input: struct{ V rawYAML }{V: "# c"},
		},
		"interface struct field": {
			input: struct{ V any }{V: rawYAML("---")},
		},
		"omitempty struct field": {
			input: struct {
				V rawYAML `yaml:",omitempty"`
			}{V: " "},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := yaml.Marshal(tc.input)
			require.ErrorIs(t, err, yaml.ErrNoNode)
			assert.Empty(t, got)
		})
	}
}

// TestMarshal_emptyProperties checks a marshaler text with a tag or an
// anchor on an empty value, before a line at or left of the column of its
// key or its "-". The copy writes such a text as a decode of niceyaml
// reads it. The properties hold a null, and the line is not part of their
// content. Go-yaml's parser reads the line as the content of the
// properties, so go-yaml's encoder writes another value.
func TestMarshal_emptyProperties(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  string
	}{
		"anchor on an empty value before a sequence entry": {
			input: stringtest.LinesLF("- k1: !!str &e", "- 2"),
			want:  stringtest.LinesLF("- k1: !!str &e", "- 2"),
		},
		"anchor on an empty value before a comment and a sequence entry": {
			input: stringtest.LinesLF("- 1", "- k1: !!t &e", "  # d", "- 2"),
			want:  stringtest.LinesLF("- 1", "- k1: !!t &e", "- 2"),
		},
		"anchor on an empty value before a comment line and a key": {
			input: stringtest.LinesLF("k1: !!str &e", "# c", "k2: 1"),
			want:  stringtest.LinesLF("k1: !!str &e", "k2: 1"),
		},
		"tag on an empty value before a key": {
			input: stringtest.LinesLF("a: !t", "b: 1"),
			want:  stringtest.LinesLF("a: !t ", "b: 1"),
		},
		"anchor on an empty item before a key": {
			input: stringtest.LinesLF("r0:", "- &x0", "r1: 1"),
			want:  stringtest.LinesLF("r0:", "- &x0", "r1: 1"),
		},
		"tag on an empty value before an anchored value under a scalar tag": {
			input: stringtest.LinesLF("a: !t", "b: 1", "p: !!str &k [1]", "q: 1"),
			want:  stringtest.LinesLF("a: !t ", "b: 1", "p: !!str &k [1]", "q: 1"),
		},
		// The second anchor stands at the end of the text, so it holds a
		// null under its tag.
		"anchor on an empty value after an anchor on an empty value": {
			input: stringtest.LinesLF("k0: !!str &e", "# c", "k1: !!str &e", "# c"),
			want:  stringtest.LinesLF("k0: !!str &e", "k1: !!str &e"),
		},
		"anchor on an empty value after a comment line after a flow mapping": {
			input: stringtest.LinesLF("- !!null &n {x: 1}", "# c", "- !!str &e", "- 3"),
			want:  stringtest.LinesLF("- !!null &n {x: 1}", "- !!str &e", "- 3"),
		},
		"tag on an empty value before a nested key": {
			input: stringtest.LinesLF("a: !t", "  b: 1"),
			want:  stringtest.LinesLF("a: !t", "  b: 1"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := yaml.Marshal(rawYAML(tc.input))
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))
		})
	}
}

// TestMarshal_stringTagNull checks a marshaler text with a null under a
// "!!str" tag. A decode of niceyaml reads such a null by its text, so the
// copy keeps the text. Go-yaml's printer writes every null as "null".
func TestMarshal_stringTagNull(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input  string
		want   string
		wantUp string
	}{
		"tilde under the tag": {
			input:  "!!str ~",
			want:   "!!str ~\n",
			wantUp: "!!str null\n",
		},
		"tilde under an anchor below the tag": {
			input:  "!!str &a ~",
			want:   "!!str &a ~\n",
			wantUp: "!!str &a null\n",
		},
		// The parser puts a null where the text does not write a value,
		// and the copy keeps that null.
		"tag without a value": {
			input:  "a: !!str",
			want:   "a: !!str \n",
			wantUp: "a:\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := yaml.Marshal(rawYAML(tc.input))
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))

			gotUp, err := up.Marshal(rawYAML(tc.input))
			require.NoError(t, err)
			assert.Equal(t, tc.wantUp, string(gotUp))
		})
	}
}

func TestParseDocument(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		err   error
		input string
		// The text of the node.
		want string
		// The text of the error. The parse fails when msg is set.
		msg string
	}{
		"value": {
			input: stringtest.LinesLF("a: 1"),
			want:  "a: 1",
		},
		"byte order mark before a key": {
			input: "\ufeffa: 1",
			want:  "a: 1",
		},
		"comment alone": {
			input: "# c",
			err:   yaml.ErrNoNode,
			msg:   "marshaler YAML holds no node",
		},
		"two documents": {
			input: stringtest.LinesLF("a: 1", "---", "b: 2"),
			err:   yaml.ErrDocuments,
			msg:   "a document starts at line 3",
		},
		"directive": {
			input: stringtest.LinesLF("x: 1", "...", "%YAML 1.2", "---", "y: 2"),
			err:   yaml.ErrDirective,
			msg:   "marshaler YAML holds a directive: %YAML at line 3",
		},
		"tag on an empty value before a key": {
			input: stringtest.LinesLF("a: !t", "b: 1"),
			want:  stringtest.JoinLF("a: !t ", "b: 1"),
		},
		"key after an anchored value under a scalar tag": {
			input: stringtest.LinesLF("p: !!str &k [1]", "q: 1"),
			want:  stringtest.JoinLF("p: !!str &k [1]", "q: 1"),
		},
		"key below a single pair of a flow sequence": {
			input: stringtest.LinesLF("[a: b", " c: d]"),
			err:   docparse.ErrFlowPair,
			msg:   "',' or ']' must be specified",
		},
		"comment in a key of a single pair of a flow sequence": {
			// Without comments, the parse fails with "value is not allowed
			// in this context". The parse with comments fails as a decode
			// does.
			input: stringtest.LinesLF("[a: b", "   c", "   # x", "   d: e]"),
			msg:   "',' or ']' must be specified",
		},
		"comment in a key of a single pair under a named tag handle": {
			// Both parses take the handle that no directive declares. So
			// the parse with comments fails as a decode does in a document
			// that declares the handle.
			input: stringtest.LinesLF("!e!x [a: b", "   c", "   # x", "   d: e]"),
			msg:   "',' or ']' must be specified",
		},
		"named tag handle without a directive": {
			input: "a: !e!x 1",
			want:  "a: !e!x 1",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := yaml.ParseDocument([]byte(tc.input))
			if tc.msg != "" {
				if tc.err != nil {
					require.ErrorIs(t, err, tc.err)
				}

				require.ErrorContains(t, err, tc.msg)
				assert.Nil(t, got)

				for _, other := range []error{
					yaml.ErrDocuments, yaml.ErrNoNode, yaml.ErrDirective,
					yaml.ErrParserPanic, docparse.ErrFlowPair,
				} {
					if !errors.Is(other, tc.err) {
						require.NotErrorIs(t, err, other)
					}
				}

				return
			}

			require.NoError(t, err)
			require.NotNil(t, got)
			assert.Equal(t, tc.want, got.String())
		})
	}
}

func TestParseDocument_directive(t *testing.T) {
	t.Parallel()

	_, err := yaml.ParseDocument([]byte(stringtest.LinesLF("%TAG !e! tag:example.com,2000:", "---", "!e!x a")))

	directive, ok := errors.AsType[*yaml.DirectiveError](err)
	require.True(t, ok)
	require.NotNil(t, directive.Directive)
	assert.Equal(t, 1, directive.Directive.Start.Position.Line)
	assert.Equal(t, "marshaler YAML holds a directive: %TAG at line 1", err.Error())
}

// TestParseDocument_addColumn checks that the AddColumn method of the node
// moves the key of each entry by the given number of columns, also for an
// entry without a ":".
func TestParseDocument_addColumn(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
	}{
		"explicit keys": {input: stringtest.LinesLF("? a", "? b", "c: d")},
		"empty keys":    {input: stringtest.LinesLF("?", "a:")},
		"flow mapping":  {input: stringtest.LinesLF("{a, b: c, ? d, &x e}")},
		"nested keys":   {input: stringtest.LinesLF("a: b", "? - ? c", ": ? d")},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			node, err := yaml.ParseDocument([]byte(tc.input))
			require.NoError(t, err)

			columns := func() []int {
				var got []int

				for _, entry := range ast.Filter(ast.MappingValueType, node) {
					pair, ok := entry.(*ast.MappingValueNode)
					require.True(t, ok)

					var key ast.Node = pair.Key

					if explicit, ok := key.(*ast.MappingKeyNode); ok {
						got = append(got, explicit.Start.Position.Column)
						key = explicit.Value
					}

					got = append(got, astnode.StartToken(key).Position.Column)
				}

				return got
			}

			want := columns()
			for i := range want {
				want[i] += 3
			}

			node.AddColumn(3)
			assert.Equal(t, want, columns())
		})
	}
}

func TestParseDocument_syntaxError(t *testing.T) {
	t.Parallel()

	// The error of a refusal of the parse reads as its syntax error and
	// unwraps to it.
	_, err := yaml.ParseDocument([]byte(stringtest.LinesLF("k0: !t", "&x", "k1: 1")))

	syntax, ok := errors.AsType[*up.SyntaxError](err)
	require.True(t, ok)
	assert.Equal(t, syntax.Error(), err.Error())
	assert.Equal(t, 2, syntax.Token.Position.Line)
	assert.Equal(t, 1, syntax.Token.Position.Column)
}
