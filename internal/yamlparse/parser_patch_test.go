package yamlparse_test

import (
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
