package yamlparse_test

import (
	"fmt"
	"testing"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/niceyaml/internal/yamlparse"
	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
)

func TestParse_FlowCollectionKey(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The text of the document, when the input parses.
		want string
		// The message of the error, when the input does not parse.
		msg string
	}{
		"anchored mapping in a flow mapping": {
			input: "{? &x {a: b}}\n",
			want:  "{? &x {a: b}:}",
		},
		"anchored mapping in a flow sequence": {
			input: "[? &x {a: b}]\n",
			want:  "[ ? &x {a: b}:]",
		},
		"anchored and tagged mapping in a flow sequence": {
			input: "[? &x !t {a: b}]\n",
			want:  "[ ? &x !t {a: b}:]",
		},
		"tagged and anchored mapping in a flow sequence": {
			input: "[? !t &x {a: b}]\n",
			want:  "[ ? !t &x {a: b}:]",
		},
		"anchored mapping under a mapping tag": {
			input: "{? &x !!map {a: b}}\n",
			want:  "{? &x !!map {a: b}:}",
		},
		"mapping under a mapping tag in a flow sequence": {
			input: "[? !!map {a: b}]\n",
			want:  "[ ? !!map {a: b}:]",
		},
		"mapping without properties": {
			input: "{? {a: b}}\n",
			want:  "{? {a: b}:}",
		},
		"anchored sequence": {
			input: "[? &x [a]]\n",
			want:  "[ ? &x [a]:]",
		},
		"with a value in a flow mapping": {
			input: "{? &x {a: b}: c, d: e}\n",
			want:  "{? &x {a: b}: c, d: e}",
		},
		"with a value in a flow sequence": {
			input: "[? {a: b} : c, d]\n",
			want:  "[ ? {a: b}: c, d]",
		},
		"with a colon before a comma": {
			input: "[? {a: b}: , d]\n",
			want:  "[ ? {a: b}:, d]",
		},
		"with an alias of the key as a value": {
			input: "{? &x {a: b}: c, k: *x}\n",
			want:  "{? &x {a: b}: c, k: *x}",
		},
		"in a flow mapping of a block mapping": {
			input: "k: {? &x [a]: c}\n",
			want:  "k: {? &x [a]: c}",
		},
		"with two keys": {
			input: "{? [a], ? [b]: c}\n",
			want:  "{? [a]:, ? [b]: c}",
		},
		"with a value after the key without a colon": {
			input: "[? {a: b} c]\n",
			msg:   "',' or ']' must be specified",
		},
		"repeated": {
			input: "{? [a], ? [a]: c}\n",
			msg:   `mapping key "?" already defined at [1:2]`,
		},
		"repeated mapping": {
			input: "{? {a: b}: c, ? {a: b}: d}\n",
			msg:   `mapping key "?" already defined at [1:2]`,
		},
		"repeated mapping with a quoted value": {
			input: "{? {a: b}: 1, ? {a: 'b'}: 2}\n",
			msg:   `mapping key "?" already defined at [1:2]`,
		},
		"repeated mapping with a quoted key": {
			input: "{? {a: b}: 1, ? {\"a\": b}: 2}\n",
			msg:   `mapping key "?" already defined at [1:2]`,
		},
		"repeated sequence with a comment": {
			input: "{? [a]: 1, ? [a # c\n]: 2}\n",
			msg:   `mapping key "?" already defined at [1:2]`,
		},
		"sequence with a quoted item that holds a comma": {
			input: "{? ['a, b']: 1, ? [a, b]: 2}\n",
			want:  "{? ['a, b']: 1, ? [a, b]: 2}",
		},
		"with a key inside the key that a later key repeats": {
			input: "{? {a: b}: c, a: d}\n",
			want:  "{? {a: b}: c, a: d}",
		},
		"with a key inside the key that an earlier key repeats": {
			input: "{a: d, ? {a: b}: c}\n",
			want:  "{a: d, ? {a: b}: c}",
		},
		"with a key inside each key": {
			input: "{? {a: b}: c, ? {a: x}: d}\n",
			want:  "{? {a: b}: c, ? {a: x}: d}",
		},
		"with a key repeated inside the key": {
			input: "{? {a: b, a: c}: d}\n",
			msg:   `mapping key "a" already defined at [1:5]`,
		},
		"without the end of the collection": {
			input: "{? &x {a: b}\n",
			msg:   "could not find flow mapping end token '}'",
		},
	}

	readings := map[string]func(src string) (*ast.File, error){
		"lexer tokens": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), 0)
		},
		"scanner tokens with comments": func(src string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for reading, parse := range readings {
				f, err := parse(tc.input)

				if tc.msg != "" {
					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, reading)
					assert.Equal(t, tc.msg, syntaxErr.Message, reading)

					continue
				}

				require.NoError(t, err, reading)
				require.Len(t, f.Docs, 1, reading)
				assert.Equal(t, tc.want, f.Docs[0].String(), reading)
			}
		})
	}
}

func TestParse_FlowCollectionKeyNodes(t *testing.T) {
	t.Parallel()

	f, err := yamlparse.ParseBytes([]byte("{? &x {a: b}: c}\n"), 0)
	require.NoError(t, err)
	require.Len(t, f.Docs, 1)

	m, ok := f.Docs[0].Body.(*ast.MappingNode)
	require.True(t, ok)
	require.Len(t, m.Values, 1)

	key, ok := m.Values[0].Key.(*ast.MappingKeyNode)
	require.True(t, ok)

	anchor, ok := key.Value.(*ast.AnchorNode)
	require.True(t, ok)
	assert.Equal(t, "x", anchor.Name.GetToken().Value)

	inner, ok := anchor.Value.(*ast.MappingNode)
	require.True(t, ok)
	assert.True(t, inner.IsFlowStyle)
	assert.Equal(t, "{a: b}", inner.String())
	// The nodes inside the key take paths through "?", so they do not
	// take the paths of the entries of the mapping that holds the pair.
	assert.Equal(t, "$.?", inner.GetPath())
	require.Len(t, inner.Values, 1)
	assert.Equal(t, "$.?.a", inner.Values[0].Key.GetPath())
	assert.Equal(t, "$.?.a", inner.Values[0].Value.GetPath())

	assert.Equal(t, "c", m.Values[0].Value.GetToken().Value)
	assert.Equal(t, "$.{a: b}", m.Values[0].Value.GetPath())
}

func TestParse_CommaAtKeyColumn(t *testing.T) {
	t.Parallel()

	// The column of a "," in a flow collection does not matter, so the
	// "," ends the single pair of a flow sequence wherever it sits.
	tcs := map[string]struct {
		input string
		// The text of each item of the sequence, with "key: value" for
		// the key and the value of a pair.
		want []string
	}{
		"at the column of the key": {
			input: "[ a: 1\n  , b]\n",
			want:  []string{"a: 1", "b"},
		},
		"at the column of the question mark": {
			input: "[ ? a: 1\n  , b]\n",
			want:  []string{"a: 1", "b"},
		},
		"at the column of the question mark after a value line": {
			input: "[ ? a\n  : 1\n  , b]\n",
			want:  []string{"a: 1", "b"},
		},
		"before another pair": {
			input: "[ a: 1\n  , b: 2]\n",
			want:  []string{"a: 1", "b: 2"},
		},
		"before the end of the sequence": {
			input: "[ a: 1\n  ,\n  ]\n",
			want:  []string{"a: 1"},
		},
		"after a comment": {
			input: "[ a: 1\n  # c\n  , b]\n",
			want:  []string{"a: 1", "b"},
		},
		"in a sequence of a block mapping": {
			input: "k:\n  [ a: 1\n    , b]\n",
			want:  []string{"a: 1", "b"},
		},
	}

	readings := map[string]func(src string) (*ast.File, error){
		"lexer tokens": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), 0)
		},
		"scanner tokens with comments": func(src string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for reading, parse := range readings {
				f, err := parse(tc.input)
				require.NoError(t, err, reading)
				require.Len(t, f.Docs, 1, reading)

				seqs := ast.Filter(ast.SequenceType, f.Docs[0].Body)
				require.Len(t, seqs, 1, reading)

				seq, ok := seqs[0].(*ast.SequenceNode)
				require.True(t, ok, reading)

				got := make([]string, 0, len(seq.Values))
				for _, v := range seq.Values {
					if m, ok := v.(*ast.MappingNode); ok {
						require.Len(t, m.Values, 1, reading)

						var key ast.Node = m.Values[0].Key

						if k, ok := key.(*ast.MappingKeyNode); ok {
							key = k.Value
						}

						got = append(got, key.String()+": "+m.Values[0].Value.String())

						continue
					}

					got = append(got, v.String())
				}

				assert.Equal(t, tc.want, got, reading)
			}
		})
	}
}

func TestParse_EmptyValueInFlowSequence(t *testing.T) {
	t.Parallel()

	// A "," or a "]" after the ":" of a single pair in a flow sequence
	// ends the pair, which takes a null. The same holds for an explicit
	// key without a value, with or without its ":".
	tcs := map[string]struct {
		input string
		// The text of each item of the sequence, with "key: value" for
		// the key and the value of a pair, and "key: <null>" for a pair
		// whose value is a null.
		want []string
	}{
		"before the end of the sequence": {
			input: "[a: ]\n",
			want:  []string{"a: <null>"},
		},
		"before a comma": {
			input: "[a: , b]\n",
			want:  []string{"a: <null>", "b"},
		},
		"before a comma and the end of the sequence": {
			input: "[a: ,]\n",
			want:  []string{"a: <null>"},
		},
		"after another pair": {
			input: "[a: 1, b: ]\n",
			want:  []string{"a: 1", "b: <null>"},
		},
		"before a comma on a lower line": {
			input: "[a:\n  , b]\n",
			want:  []string{"a: <null>", "b"},
		},
		"after a comment": {
			input: "[a: # c\n  ]\n",
			want:  []string{"a: <null>"},
		},
		"in a flow mapping": {
			input: "{x: [a: ]}\n",
			want:  []string{"a: <null>"},
		},
		"in a flow mapping before a comma": {
			input: "{x: [a: , b]}\n",
			want:  []string{"a: <null>", "b"},
		},
		"after an explicit key": {
			input: "[? a]\n",
			want:  []string{"? a: <null>"},
		},
		"after the colon of an explicit key": {
			input: "[? a: , b]\n",
			want:  []string{"? a: <null>", "b"},
		},
	}

	readings := map[string]func(src string) (*ast.File, error){
		"lexer tokens": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), 0)
		},
		"scanner tokens with comments": func(src string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for reading, parse := range readings {
				f, err := parse(tc.input)
				require.NoError(t, err, reading)
				require.Len(t, f.Docs, 1, reading)

				seqs := ast.Filter(ast.SequenceType, f.Docs[0].Body)
				require.Len(t, seqs, 1, reading)

				seq, ok := seqs[0].(*ast.SequenceNode)
				require.True(t, ok, reading)

				got := make([]string, 0, len(seq.Values))
				for _, v := range seq.Values {
					m, ok := v.(*ast.MappingNode)
					if !ok {
						got = append(got, v.String())

						continue
					}

					require.Len(t, m.Values, 1, reading)

					value := m.Values[0].Value.String()
					if _, ok := m.Values[0].Value.(*ast.NullNode); ok {
						value = "<null>"
					}

					got = append(got, m.Values[0].Key.String()+": "+value)
				}

				assert.Equal(t, tc.want, got, reading)
			}
		})
	}
}

func TestParse_EmptyValueInFlowSequencePosition(t *testing.T) {
	t.Parallel()

	// The null of an empty value sits one column after the ":" of the
	// pair. A pair without a ":" takes the null one column after the
	// first character of its key, past any tag or anchor of the key.
	// The line and the column count from 1, as go-yaml counts them. The
	// test reads the tokens of the scanner, because the go-yaml lexer
	// places a scalar after a tag one column early.
	tcs := map[string]struct {
		input string
		line  int
		col   int
	}{
		"after the colon of a single pair": {
			input: "[a: ]\n",
			line:  1,
			col:   4,
		},
		"after the colon of a single pair with an anchor": {
			input: "[&x a: ]\n",
			line:  1,
			col:   7,
		},
		"after an explicit key": {
			input: "[? a]\n",
			line:  1,
			col:   5,
		},
		"after an explicit key with an anchor": {
			input: "[? &x a]\n",
			line:  1,
			col:   8,
		},
		"after an explicit key with a tag": {
			input: "[? !t a]\n",
			line:  1,
			col:   8,
		},
		"after an explicit key with an anchor and a tag": {
			input: "[? &x !t a # c\n]\n",
			line:  1,
			col:   11,
		},
		"after an explicit key with a tag before a comma": {
			input: "[? !t 'a', b]\n",
			line:  1,
			col:   8,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), yamlparse.ParseComments)
			require.NoError(t, err)
			require.Len(t, f.Docs, 1)

			nulls := ast.Filter(ast.NullType, f.Docs[0].Body)
			require.Len(t, nulls, 1)

			pos := nulls[0].GetToken().Position
			assert.Equal(t, tc.line, pos.Line)
			assert.Equal(t, tc.col, pos.Column)
		})
	}
}

func TestParse_EmptyValueOfKeyInFlowMappingPosition(t *testing.T) {
	t.Parallel()

	// A key without a value in a flow mapping takes a null, with or
	// without a "?". The null sits one column after the first character
	// of the scalar or the alias name of the key, past any tag or anchor
	// of the key. The line and the column count from 1, as go-yaml
	// counts them.
	tcs := map[string]struct {
		input string
		line  int
		col   int
	}{
		"without a tag or an anchor": {
			input: "{? a}\n",
			line:  1,
			col:   5,
		},
		"with an anchor": {
			input: "{? &x a}\n",
			line:  1,
			col:   8,
		},
		"with a tag": {
			input: "{? !t abc}\n",
			line:  1,
			col:   8,
		},
		"with an anchor before a comma": {
			input: "{? &x a, b: 1}\n",
			line:  1,
			col:   8,
		},
		"with an anchor and a tag": {
			input: "{? &x !t a}\n",
			line:  1,
			col:   11,
		},
		"with a tag and an anchor": {
			input: "{? !t &x 'a'}\n",
			line:  1,
			col:   11,
		},
		"with an anchor above the key": {
			input: "{? &x\n a}\n",
			line:  2,
			col:   3,
		},
		"with an alias": {
			input: "{? *x}\n",
			line:  1,
			col:   6,
		},
		"implicit without a tag or an anchor": {
			input: "{a}\n",
			line:  1,
			col:   3,
		},
		"implicit with an anchor": {
			input: "{&x a}\n",
			line:  1,
			col:   6,
		},
		"implicit with a tag": {
			input: "{!t abc}\n",
			line:  1,
			col:   6,
		},
		"implicit with an anchor before a comma": {
			input: "{&x a, b: 1}\n",
			line:  1,
			col:   6,
		},
		"implicit with an anchor and a tag": {
			input: "{&x !t a}\n",
			line:  1,
			col:   9,
		},
		"implicit with an alias": {
			input: "{*x}\n",
			line:  1,
			col:   4,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), yamlparse.ParseComments)
			require.NoError(t, err)
			require.Len(t, f.Docs, 1)

			nulls := ast.Filter(ast.NullType, f.Docs[0].Body)
			require.Len(t, nulls, 1)

			pos := nulls[0].GetToken().Position
			assert.Equal(t, tc.line, pos.Line)
			assert.Equal(t, tc.col, pos.Column)
		})
	}
}

func TestParse_TagAboveExplicitKey(t *testing.T) {
	t.Parallel()

	// In a flow collection, a tag at the end of the line of a "?" tags
	// the scalar of the key on a line below.
	tcs := map[string]struct {
		input string
		// The tag and the text of the key.
		tag, key string
		// The text of the value, or "<null>" for a null.
		want string
	}{
		"without a value in a flow sequence": {
			input: "[? !t\n a]\n",
			tag:   "!t",
			key:   "a",
			want:  "<null>",
		},
		"with a value in a flow sequence": {
			input: "[? !t\n a: b]\n",
			tag:   "!t",
			key:   "a",
			want:  "b",
		},
		"with a comment after the tag": {
			input: "[? !t # c\n a: b]\n",
			tag:   "!t",
			key:   "a",
			want:  "b",
		},
		"with a comment after the tag and a key on two lines": {
			input: "[? !t # c\n a\n b: c]\n",
			tag:   "!t",
			key:   "a b",
			want:  "c",
		},
		"with a quoted key": {
			input: "[? !t\n 'a': b]\n",
			tag:   "!t",
			key:   "a",
			want:  "b",
		},
		"with a secondary tag": {
			input: "[? !!str\n 1: b]\n",
			tag:   "!!str",
			key:   "1",
			want:  "b",
		},
		"without a value in a flow mapping": {
			input: "{? !t\n a}\n",
			tag:   "!t",
			key:   "a",
			want:  "<null>",
		},
		"with a value in a flow mapping": {
			input: "{? !t # c\n a: b}\n",
			tag:   "!t",
			key:   "a",
			want:  "b",
		},
		"in a flow sequence of a block mapping": {
			input: "k: [? !t\n    a: b]\n",
			tag:   "!t",
			key:   "a",
			want:  "b",
		},
	}

	// The go-yaml lexer cuts a plain scalar of a flow collection at the
	// start of each line, so the test reads the tokens of the scanner.
	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for mode, m := range modes {
				f, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), m)
				require.NoError(t, err, mode)
				require.Len(t, f.Docs, 1, mode)

				pairs := ast.Filter(ast.MappingValueType, f.Docs[0].Body)
				require.NotEmpty(t, pairs, mode)

				pair, ok := pairs[len(pairs)-1].(*ast.MappingValueNode)
				require.True(t, ok, mode)

				key, ok := pair.Key.(*ast.MappingKeyNode)
				require.True(t, ok, mode)

				tag, ok := key.Value.(*ast.TagNode)
				require.True(t, ok, mode)
				assert.Equal(t, tc.tag, tag.Start.Value, mode)
				require.NotNil(t, tag.Value, mode)
				assert.Equal(t, tc.key, tag.Value.GetToken().Value, mode)

				value := pair.Value.String()
				if _, ok := pair.Value.(*ast.NullNode); ok {
					value = "<null>"
				}

				assert.Equal(t, tc.want, value, mode)
			}
		})
	}
}

func TestParse_TagOfExplicitKeyInBlockMapping(t *testing.T) {
	t.Parallel()

	// A tag at the end of the line of a "?" in a block mapping tags a
	// null key, as in go-yaml. It does not take the key of the next pair.
	tcs := map[string]struct {
		input string
	}{
		"at the top level": {
			input: "? !t\nb: c\n",
		},
		"after a flow sequence": {
			input: "k: [a]\n? !t\nb: c\n",
		},
		"after a flow mapping": {
			input: "k: {a: b}\n? !t\nb: c\n",
		},
		"in a nested block mapping": {
			input: "k:\n  ? !t\n  b: c\n",
		},
		"in a block sequence": {
			input: "- ? !t\n  b: c\n",
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for mode, m := range modes {
				f, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), m)
				require.NoError(t, err, mode)
				require.Len(t, f.Docs, 1, mode)

				var explicit, plain *ast.MappingValueNode

				for _, n := range ast.Filter(ast.MappingValueType, f.Docs[0].Body) {
					pair, ok := n.(*ast.MappingValueNode)
					require.True(t, ok, mode)

					if _, ok := pair.Key.(*ast.MappingKeyNode); ok {
						explicit = pair
					} else if pair.Key.GetToken().Value == "b" {
						plain = pair
					}
				}

				require.NotNil(t, explicit, mode)

				key, ok := explicit.Key.(*ast.MappingKeyNode)
				require.True(t, ok, mode)

				tag, ok := key.Value.(*ast.TagNode)
				require.True(t, ok, mode)
				assert.Equal(t, "!t", tag.Start.Value, mode)
				assert.IsType(t, &ast.NullNode{}, tag.Value, mode)
				assert.IsType(t, &ast.NullNode{}, explicit.Value, mode)

				require.NotNil(t, plain, mode)
				assert.Equal(t, "c", plain.Value.String(), mode)
			}
		})
	}
}

func TestParse_TagAboveCommentLineInEachMode(t *testing.T) {
	t.Parallel()

	// A comment line between the tag of an explicit key and the key
	// scalar gives the same tree, or the same error, in each parse mode.
	// The parse without comments drops the comment tokens before it
	// groups the tokens.
	tcs := map[string]struct {
		input string
	}{
		"without a value in a flow sequence": {
			input: "[? !t\n # c\n a]\n",
		},
		"with a value in a flow sequence": {
			input: "[? !t\n # c\n a: c]\n",
		},
		"with a value in a flow mapping": {
			input: "{? !t\n # c\n a: c}\n",
		},
		"with a comment after the tag": {
			input: "[? !t # c\n # d\n a]\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			plain, plainErr := yamlparse.Parse(yamlscan.Tokenize(tc.input), 0)

			comments, commentsErr := yamlparse.Parse(yamlscan.Tokenize(tc.input), yamlparse.ParseComments)
			if commentsErr != nil {
				require.Error(t, plainErr)
				assert.Equal(t, commentsErr.Error(), plainErr.Error())

				return
			}

			require.NoError(t, plainErr)
			assert.Equal(t, nodesOf(comments), nodesOf(plain))
		})
	}
}

func TestParse_ValueLeftOfKeyInFlowSequence(t *testing.T) {
	t.Parallel()

	// The column of a value in a flow collection does not matter, so the
	// value of a pair in a flow sequence belongs to its key also when the
	// value starts at or left of the column of the key, on a lower line.
	// The column of the key of an explicit key is the column of its "?".
	tcs := map[string]struct {
		input string
		// The nodes of the key of the pair, without the "?" of an
		// explicit key, as nodeTexts lists them.
		key []string
		// The nodes of the value of the pair, as nodeTexts lists them.
		value []string
	}{
		"explicit key on two lines in a flow mapping": {
			input: "{x: [? a\n b: c]}\n",
			key:   []string{"String a b"},
			value: []string{"String c"},
		},
		"explicit key on two lines below a comment line in a flow mapping": {
			input: "{x: [? # c\n a\n b: c]}\n",
			key:   []string{"String a b"},
			value: []string{"String c"},
		},
		"colon on a line of its own below an explicit key in a flow mapping": {
			input: "{x: [? a\n b\n : c]}\n",
			key:   []string{"String a b"},
			value: []string{"String c"},
		},
		"anchored explicit key on two lines in a flow mapping": {
			input: "{x: [? &x a\n b: c]}\n",
			key:   []string{"Anchor &", "String x", "String a b"},
			value: []string{"String c"},
		},
		"explicit key on two lines in a block mapping": {
			input: "ab: [? a\n b: c]\n",
			key:   []string{"String a b"},
			value: []string{"String c"},
		},
		"value left of the key of a single pair": {
			input: "[a:\nb]\n",
			key:   []string{"String a"},
			value: []string{"String b"},
		},
		"value left of the key of a single pair in a block mapping": {
			input: "x: [a:\n   b]\n",
			key:   []string{"String a"},
			value: []string{"String b"},
		},
		"value left of the key below a comment": {
			input: "[a: # c\nb]\n",
			key:   []string{"String a"},
			value: []string{"String b"},
		},
		"anchored value left of the key": {
			input: "[a:\n&x b]\n",
			key:   []string{"String a"},
			value: []string{"Anchor &", "String x", "String b"},
		},
		"value left of the key below its anchor": {
			input: "[a: &x\nb]\n",
			key:   []string{"String a"},
			value: []string{"Anchor &", "String x", "String b"},
		},
		"tagged value left of the key below its anchor": {
			input: "[a: &x\n!t b]\n",
			key:   []string{"String a"},
			value: []string{"Anchor &", "String x", "Tag !t", "String b"},
		},
		"tagged value at the column of the key": {
			input: "[a:\n !t b]\n",
			key:   []string{"String a"},
			value: []string{"Tag !t", "String b"},
		},
		"tagged value at the column of an explicit key": {
			input: "[? a:\n !t b]\n",
			key:   []string{"String a"},
			value: []string{"Tag !t", "String b"},
		},
		"flow mapping value at the column of the key": {
			input: "[a:\n {b: c}]\n",
			key:   []string{"String a"},
			value: []string{"Mapping {", "MappingValue :", "String b", "String c"},
		},
		"flow mapping value left of the key": {
			input: "[a:\n{b: c}]\n",
			key:   []string{"String a"},
			value: []string{"Mapping {", "MappingValue :", "String b", "String c"},
		},
		"flow mapping value at the column of an explicit key": {
			input: "[? a:\n {b: c}]\n",
			key:   []string{"String a"},
			value: []string{"Mapping {", "MappingValue :", "String b", "String c"},
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for mode, m := range modes {
				f, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), m)
				require.NoError(t, err, mode)
				require.Len(t, f.Docs, 1, mode)

				seqs := ast.Filter(ast.SequenceType, f.Docs[0].Body)
				require.Len(t, seqs, 1, mode)

				seq, ok := seqs[0].(*ast.SequenceNode)
				require.True(t, ok, mode)
				require.Len(t, seq.Values, 1, mode)

				pairs, ok := seq.Values[0].(*ast.MappingNode)
				require.True(t, ok, mode)
				require.Len(t, pairs.Values, 1, mode)

				var key ast.Node = pairs.Values[0].Key

				if k, ok := key.(*ast.MappingKeyNode); ok {
					key = k.Value
				}

				assert.Equal(t, tc.key, nodeTexts(key), mode)
				assert.Equal(t, tc.value, nodeTexts(pairs.Values[0].Value), mode)
			}
		})
	}
}

func TestParse_AnchoredEmptyValueInFlowSequence(t *testing.T) {
	t.Parallel()

	// An anchor that a "," or a "]" follows anchors a null as the value of
	// a pair in a flow sequence, at any column and on any line.
	tcs := map[string]struct {
		input string
		// The nodes of the file, as nodesOf lists them.
		want []string
	}{
		"before the end of the sequence on a lower line": {
			input: "[a: &x\n]\n",
			want:  anchoredNullPair(),
		},
		"before a comma on a lower line": {
			input: "[a: &x\n, b]\n",
			want:  append(anchoredNullPair(), "String b"),
		},
		"before the end of the sequence": {
			input: "[a: &x]\n",
			want:  anchoredNullPair(),
		},
		"before a comma": {
			input: "[a: &x, b]\n",
			want:  append(anchoredNullPair(), "String b"),
		},
		"before a comment": {
			input: "[a: &x # c\n]\n",
			want:  anchoredNullPair(),
		},
		"below a comment": {
			input: "[a: # c\n&x\n]\n",
			want:  anchoredNullPair(),
		},
		"below the key left of it": {
			input: "[a:\n&x]\n",
			want:  anchoredNullPair(),
		},
		"below the key at its column": {
			input: "[a:\n &x\n]\n",
			want:  anchoredNullPair(),
		},
		"in a flow mapping": {
			input: "{x: [a: &x\n]}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "String x",
				"Sequence [", "Mapping :", "MappingValue :", "String a",
				"Anchor &", "String x", "Null null",
			},
		},
		"before a comma right of the key in a block mapping": {
			input: "x: [a: &x\n      , b]\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "String x",
				"Sequence [", "Mapping :", "MappingValue :", "String a",
				"Anchor &", "String x", "Null null", "String b",
			},
		},
		"after the colon of an explicit key": {
			input: "[? a: &x\n , b]\n",
			want: []string{
				"Document [", "Sequence [", "Mapping :", "MappingValue :",
				"MappingKey ?", "String a", "Anchor &", "String x",
				"Null null", "String b",
			},
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for mode, m := range modes {
				f, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), m)
				require.NoError(t, err, mode)
				assert.Equal(t, tc.want, nodesOf(f), mode)
			}
		})
	}
}

func TestParse_ExplicitKeyWithoutNode(t *testing.T) {
	t.Parallel()

	// A "?" that a ":", a ",", or the end of a flow collection follows
	// starts an explicit key without a node, which takes a null.
	tcs := map[string]struct {
		input string
		// The nodes of the file, as nodesOf lists them, when the input
		// parses.
		want []string
		// The message of the error, when the input does not parse.
		msg string
	}{
		"before the end of a flow sequence": {
			input: "[? ]\n",
			want:  nullPairInSequence("null"),
		},
		"before the end of a flow mapping": {
			input: "{? }\n",
			want:  nullPairInMapping("null"),
		},
		"before a colon and the end of a flow sequence": {
			input: "[? : ]\n",
			want:  nullPairInSequence(":"),
		},
		"before a colon and the end of a flow mapping": {
			input: "{? :}\n",
			want:  nullPairInMapping(":"),
		},
		"before a comma in a flow sequence": {
			input: "[? , b]\n",
			want:  append(nullPairInSequence("null"), "String b"),
		},
		"before a comma in a flow mapping": {
			input: "{? , a: b}\n",
			want:  append(nullPairInMapping("null"), "MappingValue :", "String a", "String b"),
		},
		"before a comment and the end of a flow sequence": {
			input: "[? # c\n]\n",
			want:  nullPairInSequence("null"),
		},
		"with a value in a flow sequence": {
			input: "[? : b]\n",
			want: []string{
				"Document [", "Sequence [", "Mapping :", "MappingValue :",
				"MappingKey ?", "Null null", "String b",
			},
		},
		"with a value in a flow mapping": {
			input: "{? : b}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :",
				"MappingKey ?", "Null null", "String b",
			},
		},
		"with a value below a comment": {
			input: "[? # c\n : b]\n",
			want: []string{
				"Document [", "Sequence [", "Mapping :", "MappingValue :",
				"MappingKey ?", "Null null", "String b",
			},
		},
		"with a flow mapping as a value": {
			input: "{? : {x: y}}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :",
				"MappingKey ?", "Null null", "Mapping {", "MappingValue :",
				"String x", "String y",
			},
		},
		"in a flow sequence in a flow sequence": {
			input: "[[? ]]\n",
			want: []string{
				"Document [", "Sequence [", "Sequence [", "Mapping null",
				"MappingValue null", "MappingKey ?", "Null null", "Null null",
			},
		},
		"twice in a flow sequence": {
			input: "[? , ? ]\n",
			want:  append(nullPairInSequence("null"), nullPairInSequence("null")[2:]...),
		},
		"twice in a flow mapping": {
			input: "{? , ? }\n",
			msg:   `mapping key "?" already defined at [1:2]`,
		},
	}

	readings := map[string]func(src string) (*ast.File, error){
		"lexer tokens": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), 0)
		},
		"scanner tokens with comments": func(src string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for reading, parse := range readings {
				f, err := parse(tc.input)

				if tc.msg != "" {
					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, reading)
					assert.Equal(t, tc.msg, syntaxErr.Message, reading)

					continue
				}

				require.NoError(t, err, reading)
				assert.Equal(t, tc.want, nodesOf(f), reading)
			}
		})
	}
}

func TestParse_ExplicitKeyWithoutNodePosition(t *testing.T) {
	t.Parallel()

	// The null of a key without a node sits one column after its "?".
	// The null of an empty value sits one column after the ":" of the
	// pair, or after the null of the key when the pair has no ":". The
	// line and the column count from 1, as go-yaml counts them.
	tcs := map[string]struct {
		input string
		// The line and the column of the null of the key, then those of
		// the null of the value.
		want []string
	}{
		"in a flow sequence": {
			input: "[? ]\n",
			want:  []string{"1:3", "1:4"},
		},
		"in a flow mapping": {
			input: "{ ? }\n",
			want:  []string{"1:4", "1:5"},
		},
		"before a colon": {
			input: "[? :]\n",
			want:  []string{"1:3", "1:5"},
		},
		"before a colon on a lower line": {
			input: "{? # c\n :}\n",
			want:  []string{"1:3", "2:3"},
		},
		// Go-yaml's lexer reads a "?" before a line break as a plain
		// scalar, but the scanner reads it as the indicator of a key.
		"before a line break": {
			input: "[?\n]\n",
			want:  []string{"1:3", "1:4"},
		},
		"before a line break and a colon": {
			input: "{?\n: b}\n",
			want:  []string{"1:3"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), yamlparse.ParseComments)
			require.NoError(t, err)
			require.Len(t, f.Docs, 1)

			got := []string{}
			for _, n := range ast.Filter(ast.NullType, f.Docs[0].Body) {
				p := n.GetToken().Position
				got = append(got, fmt.Sprintf("%d:%d", p.Line, p.Column))
			}

			assert.Equal(t, tc.want, got)
		})
	}
}

func TestParse_AnchorAboveExplicitKey(t *testing.T) {
	t.Parallel()

	// An anchor at the end of the line of a "?" anchors the scalar of the
	// key on a line below, in a flow collection and in a block mapping.
	tcs := map[string]struct {
		input string
		// The tag of the key, or "" for a key without a tag.
		tag string
		// The text of the scalar of the key.
		key string
		// The text of the value, or "<null>" for a null.
		want string
	}{
		"with a value in a flow mapping": {
			input: "{? &x\n a: 1}\n",
			key:   "a",
			want:  "1",
		},
		"without a value in a flow mapping": {
			input: "{? &x # c\n a}\n",
			key:   "a",
			want:  "<null>",
		},
		"with a value in a flow sequence": {
			input: "[? &x # c\n a: 1]\n",
			key:   "a",
			want:  "1",
		},
		"without a value in a flow sequence": {
			input: "[? &x\n a]\n",
			key:   "a",
			want:  "<null>",
		},
		"with a key on two lines": {
			input: "[? &x # c\n a\n b: c]\n",
			key:   "a b",
			want:  "c",
		},
		"with a quoted key": {
			input: "[? &x\n 'a': c]\n",
			key:   "a",
			want:  "c",
		},
		"with a tag after the anchor": {
			input: "[? &x !t\n a: c]\n",
			tag:   "!t",
			key:   "a",
			want:  "c",
		},
		"with a tag before the anchor": {
			input: "[? !t &x\n a: c]\n",
			tag:   "!t",
			key:   "a",
			want:  "c",
		},
		"in a flow sequence of a block mapping": {
			input: "k: [? &x\n    a: b]\n",
			key:   "a",
			want:  "b",
		},
		"with a value in a block mapping": {
			input: "? &x # c\n  a\n: 1\n",
			key:   "a",
			want:  "1",
		},
		"without a value in a block mapping": {
			input: "? &x\n  a\n",
			key:   "a",
			want:  "<null>",
		},
		"in a nested block mapping": {
			input: "k:\n  ? &x\n    a\n  : 1\n",
			key:   "a",
			want:  "1",
		},
		"in a block sequence": {
			input: "- ? &x\n    a\n  : 1\n",
			key:   "a",
			want:  "1",
		},
		"with a tag on the line of the key in a flow mapping": {
			input: "{? &x\n !!str 1: c}\n",
			tag:   "!!str",
			key:   "1",
			want:  "c",
		},
		"with a tag on the line of the key in a flow sequence": {
			input: "[? &x # c\n !t a: c]\n",
			tag:   "!t",
			key:   "a",
			want:  "c",
		},
		"with a tag on a line between the anchor and the key": {
			input: "[? &x\n !t\n a: c]\n",
			tag:   "!t",
			key:   "a",
			want:  "c",
		},
		"with a tag on the line of the key in a block mapping": {
			input: "? &x # c\n  !!str a\n: 1\n",
			tag:   "!!str",
			key:   "a",
			want:  "1",
		},
	}

	// The go-yaml lexer cuts a plain scalar of a flow collection at the
	// start of each line, so the test reads the tokens of the scanner.
	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for mode, m := range modes {
				f, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), m)
				require.NoError(t, err, mode)
				require.Len(t, f.Docs, 1, mode)

				pairs := ast.Filter(ast.MappingValueType, f.Docs[0].Body)
				require.NotEmpty(t, pairs, mode)

				pair, ok := pairs[len(pairs)-1].(*ast.MappingValueNode)
				require.True(t, ok, mode)

				key, ok := pair.Key.(*ast.MappingKeyNode)
				require.True(t, ok, mode)

				tag, anchor, scalar := nodeProperties(key.Value)
				assert.Equal(t, tc.tag, tag, mode)
				assert.Equal(t, "x", anchor, mode)
				require.NotNil(t, scalar, mode)
				assert.Equal(t, tc.key, scalar.GetToken().Value, mode)

				value := pair.Value.String()
				if _, ok := pair.Value.(*ast.NullNode); ok {
					value = "<null>"
				}

				assert.Equal(t, tc.want, value, mode)
			}
		})
	}
}

func TestParse_AnchorAboveExplicitKeyRefused(t *testing.T) {
	t.Parallel()

	// An anchor at the end of the line of a "?" keeps the go-yaml refusal
	// when a comment line stands between the anchor and the scalar, in
	// each parse mode, and when a second anchor or an alias stands on the
	// line below, also after a tag. In a block mapping, it also keeps the
	// refusal when the scalar on the line below is the key of a pair, when
	// the scalar does not stand right of the "?", and when a tag stands
	// between the "?" and the anchor.
	tcs := map[string]struct {
		input string
		// The message of the refusal, or "" for "could not find anchor
		// value".
		msg string
	}{
		"with a comment line in a flow mapping": {
			input: "{? &x\n # c\n a}\n",
		},
		"with a comment line in a block mapping": {
			input: "? &x\n  # c\n  a\n: 1\n",
		},
		"with a comment line before a tag": {
			input: "[? &x\n # c\n !t a: c]\n",
		},
		"above a second anchor in a flow sequence": {
			input: "[? &x\n &y a]\n",
		},
		"above an alias in a flow sequence": {
			input: "[? &x\n *y]\n",
		},
		"above an alias in a block mapping": {
			input: "? &x\n  *y\n: 1\n",
		},
		"above a tag and a second anchor in a flow sequence": {
			input: "[? &x\n !t &y a]\n",
		},
		"above a tag line and a second anchor in a flow sequence": {
			input: "[? &x\n !t\n &y a]\n",
		},
		"above a tag and an alias in a flow sequence": {
			input: "[? &x\n !t *y]\n",
		},
		"above a tag and a second anchor in a block mapping": {
			input: "? &x\n  !t &y a\n: 1\n",
		},
		"with a tag above a second anchor in a flow sequence": {
			input: "[? &x !t\n &y a]\n",
		},
		"with a tag above an alias in a flow sequence": {
			input: "[? &x !t\n *y]\n",
		},
		"with a tag before the anchor in a block mapping": {
			input: "? !t &x\n  a\n: 1\n",
			msg:   "unexpected key name",
		},
		"above a pair in a block mapping": {
			input: "? &x\n  a: 1\n",
		},
		"above a pair with a tag in a block mapping": {
			input: "? &x\n  !!str a: 1\n",
		},
		"above the key of the next pair in a block mapping": {
			input: "? &x\na: 1\n",
		},
		"above a tag left of the key in a block mapping": {
			input: "? &x\n!!str a\n: 1\n",
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			want := tc.msg
			if want == "" {
				want = "could not find anchor value"
			}

			for mode, m := range modes {
				_, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), m)

				var syntaxErr *yaml.SyntaxError

				require.ErrorAs(t, err, &syntaxErr, mode)
				assert.Equal(t, want, syntaxErr.Message, mode)
			}
		})
	}
}

// nodeProperties returns the tag and the anchor name of n, and the node
// that they hold. It returns "" for a property that n does not have.
func nodeProperties(n ast.Node) (string, string, ast.Node) {
	var tag, anchor string

	for {
		switch v := n.(type) {
		case *ast.TagNode:
			tag = v.Start.Value
			n = v.Value

		case *ast.AnchorNode:
			anchor = v.Name.GetToken().Value
			n = v.Value

		default:
			return tag, anchor, n
		}
	}
}

// nullPairInSequence returns the nodes, as nodesOf lists them, of a flow
// sequence at the root whose first item pairs a key without a node with
// an empty value. The pair takes the text of its token from colon, which
// is ":" for a pair with a ":" and "null" for a pair without one.
func nullPairInSequence(colon string) []string {
	return []string{
		"Document [", "Sequence [", "Mapping " + colon, "MappingValue " + colon,
		"MappingKey ?", "Null null", "Null null",
	}
}

// nullPairInMapping returns the nodes, as nodesOf lists them, of a flow
// mapping at the root whose first pair has a key without a node and an
// empty value. The pair takes the text of its token from colon, as for
// nullPairInSequence.
func nullPairInMapping(colon string) []string {
	return []string{
		"Document {", "Mapping {", "MappingValue " + colon,
		"MappingKey ?", "Null null", "Null null",
	}
}

// anchoredNullPair returns the nodes, as nodesOf lists them, of a flow
// sequence at the root whose first item pairs the key a with a null under
// the anchor x.
func anchoredNullPair() []string {
	return []string{
		"Document [", "Sequence [", "Mapping :", "MappingValue :",
		"String a", "Anchor &", "String x", "Null null",
	}
}

// nodeTexts returns the type and the token text of each node of n other
// than a comment, in the order of [ast.Walk].
func nodeTexts(n ast.Node) []string {
	v := &nodeLister{}
	ast.Walk(v, n)

	return v.nodes
}

// nodesOf returns the type and the token text of each node of f other than
// a comment, in the order of [ast.Walk].
func nodesOf(f *ast.File) []string {
	v := &nodeLister{}
	for _, doc := range f.Docs {
		ast.Walk(v, doc)
	}

	return v.nodes
}

// nodeLister is an [ast.Visitor] that lists the nodes it visits other than
// comments.
type nodeLister struct {
	nodes []string
}

// Visit lists n unless n is a comment.
func (v *nodeLister) Visit(n ast.Node) ast.Visitor {
	if n.Type() == ast.CommentType || n.Type() == ast.CommentGroupType {
		return v
	}

	v.nodes = append(v.nodes, n.Type().String()+" "+n.GetToken().Value)

	return v
}
