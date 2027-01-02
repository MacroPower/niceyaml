package yamlparse_test

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/goccy/go-yaml/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/internal/yamlparse"
	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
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
			msg:   `mapping key "[a]" already defined at [1:2]`,
		},
		"repeated mapping": {
			input: "{? {a: b}: c, ? {a: b}: d}\n",
			msg:   `mapping key "{a: b}" already defined at [1:2]`,
		},
		"repeated mapping with a quoted value": {
			input: "{? {a: b}: 1, ? {a: 'b'}: 2}\n",
			msg:   `mapping key "{a: b}" already defined at [1:2]`,
		},
		"repeated mapping with a quoted key": {
			input: "{? {a: b}: 1, ? {\"a\": b}: 2}\n",
			msg:   `mapping key "{a: b}" already defined at [1:2]`,
		},
		"repeated sequence with a comment": {
			input: "{? [a]: 1, ? [a # c\n]: 2}\n",
			msg:   `mapping key "[a]" already defined at [1:2]`,
		},
		"repeated alias": {
			input: "{? &x a: 1, ? *x : 2, ? *x : 3}\n",
			msg:   `mapping key "*x" already defined at [1:13]`,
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
		"bytes": func(src string) (*ast.File, error) {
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
	// The collection takes the path of the key. The nodes inside it take
	// paths through "?", so they do not take the paths of the entries of
	// the mapping that holds the pair.
	assert.Equal(t, "$.{a: b}", inner.GetPath())
	require.Len(t, inner.Values, 1)
	assert.Equal(t, "$.?.a", inner.Values[0].Key.GetPath())
	assert.Equal(t, "$.?.a", inner.Values[0].Value.GetPath())

	assert.Equal(t, "c", m.Values[0].Value.GetToken().Value)
	assert.Equal(t, "$.{a: b}", m.Values[0].Value.GetPath())
}

func TestParse_FlowCollectionImplicitKey(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The text of the document, when the input parses.
		want string
		// The message of the error, when the input does not parse.
		msg string
	}{
		"flow mapping in a flow sequence": {
			input: "[{a: b}: c]\n",
			want:  "[ ? {a: b}: c]",
		},
		"flow sequence in a flow sequence": {
			input: "[[a]: c]\n",
			want:  "[ ? [a]: c]",
		},
		"flow mapping in a flow mapping": {
			input: "{{a: b}: c}\n",
			want:  "{? {a: b}: c}",
		},
		"flow sequence in a flow mapping": {
			input: "{[a]: c}\n",
			want:  "{? [a]: c}",
		},
		"after an item of a flow sequence": {
			input: "[x, [a]: c, d]\n",
			want:  "[x,     ? [a]: c, d]",
		},
		"without a value in a flow sequence": {
			input: "[[a]: ]\n",
			want:  "[ ? [a]:]",
		},
		"anchored in a flow sequence": {
			input: "[&x [a]: c, *x]\n",
			want:  "[ ? &x [a]: c, *x]",
		},
		"tagged and anchored in a flow sequence": {
			input: "[!t &x [a]: c]\n",
			want:  "[ ? !t &x [a]: c]",
		},
		"anchored in a flow mapping": {
			input: "{&x [a]: c, d: e}\n",
			want:  "{? &x [a]: c, d: e}",
		},
		"below an anchor in a flow mapping": {
			input: "{&x\n{a: b}: c}\n",
			want:  "{? &x {a: b}: c}",
		},
		"with a colon below the key in a flow mapping": {
			input: "{[a]\n: c}\n",
			want:  "{? [a]: c}",
		},
		"without a colon in a flow mapping": {
			input: "{[a]}\n",
			want:  "{? [a]:}",
		},
		"without a colon before a pair in a flow mapping": {
			input: "{[a], b: c}\n",
			want:  "{? [a]:, b: c}",
		},
		"in a flow mapping of a block mapping": {
			input: "k: {[a]: c}\n",
			want:  "k: {? [a]: c}",
		},
		"with a key inside the key that a later key repeats": {
			input: "{{a: b}: c, a: d}\n",
			want:  "{? {a: b}: c, a: d}",
		},
		"inside a key": {
			input: "[\n  [ a, [ [[b,c]]: d, e]]: 23\n]\n",
			want:  "[  ? [a, [         ? [[b, c]]: d, e]]: 23]",
		},
		"repeated": {
			input: "{[a]: 1, [a]: 2}\n",
			msg:   `mapping key "[a]" already defined at [1:2]`,
		},
		"repeating an explicit key": {
			input: "{? [a]: 1, [a]: 2}\n",
			msg:   `mapping key "[a]" already defined at [1:2]`,
		},
		// YAML takes the key of a single pair on one line.
		"with a colon below the key in a flow sequence": {
			input: "[[a]\n: c]\n",
			msg:   "found an invalid key for this map",
		},
		"on two lines in a flow sequence": {
			input: "[[a,\n b]: c]\n",
			msg:   "found an invalid key for this map",
		},
		"below an anchor in a flow sequence": {
			input: "[&x\n[a]: c]\n",
			msg:   "found an invalid key for this map",
		},
		"below an anchor and a comment line in a flow sequence": {
			input: "[&x\n# c\n[a]: c]\n",
			msg:   "found an invalid key for this map",
		},
		// A value cannot hold an implicit key.
		"in the value of a pair of a flow mapping": {
			input: "{a: [b]: c}\n",
			msg:   "found an invalid key for this map",
		},
		"in the value of a pair of a flow sequence": {
			input: "[a: [b]: c]\n",
			msg:   "found an invalid key for this map",
		},
		"with a value right after the colon": {
			input: "[[a]:b]\n",
			want:  "[ ? [a]: b]",
		},
		"with a colon right before the end of the sequence": {
			input: "[[a]:]\n",
			want:  "[ ? [a]:]",
		},
		"with a value right after the colon after an item": {
			input: "[x, {a: b}:c]\n",
			want:  "[x,     ? {a: b}: c]",
		},
		"spec example 7.21": {
			input: "- [ YAML : separate ]\n- [ \"JSON like\":adjacent ]\n- [ {JSON: like}:adjacent ]\n",
			want:  "- [    YAML: separate]\n- [    \"JSON like\": adjacent]\n- [    ? {JSON: like}: adjacent]",
		},
		"with a value right after a colon below the key": {
			input: "[[a]\n:b]\n",
			msg:   "',' or ']' must be specified",
		},
	}

	readings := map[string]struct {
		parse func(src string) (*ast.File, error)
	}{
		"bytes": {
			parse: func(src string) (*ast.File, error) { return yamlparse.ParseBytes([]byte(src), 0) },
		},
		"bytes with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
			},
		},
		"scanner tokens with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Go-yaml refuses each input.
			_, err := parser.ParseBytes([]byte(tc.input), 0)
			require.Error(t, err)

			for reading, r := range readings {
				f, err := r.parse(tc.input)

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

func TestParse_FlowCollectionImplicitKeyNodes(t *testing.T) {
	t.Parallel()

	src := "[x, &k {a: b}: c]\n"

	f, err := yamlparse.ParseBytes([]byte(src), 0)
	require.NoError(t, err)
	require.Len(t, f.Docs, 1)

	seq, ok := f.Docs[0].Body.(*ast.SequenceNode)
	require.True(t, ok)
	require.Len(t, seq.Values, 2)

	pair, ok := seq.Values[1].(*ast.MappingNode)
	require.True(t, ok)
	require.Len(t, pair.Values, 1)

	// The parser reads the key as an explicit key. Its "?" does not stand
	// in the text, so its origin is empty, and it takes the position of
	// the anchor.
	key, ok := pair.Values[0].Key.(*ast.MappingKeyNode)
	require.True(t, ok)
	assert.Empty(t, key.Start.Origin)
	assert.Equal(t, 1, key.Start.Position.Line)
	assert.Equal(t, 5, key.Start.Position.Column)

	anchor, ok := key.Value.(*ast.AnchorNode)
	require.True(t, ok)
	assert.Equal(t, "k", anchor.Name.GetToken().Value)

	inner, ok := anchor.Value.(*ast.MappingNode)
	require.True(t, ok)
	assert.Equal(t, "{a: b}", inner.String())
	// The nodes inside the key take paths through "?", as the nodes inside
	// an explicit key do.
	require.Len(t, inner.Values, 1)
	assert.Equal(t, "$[1].?.a", inner.Values[0].Key.GetPath())

	assert.Equal(t, "c", pair.Values[0].Value.GetToken().Value)
	assert.Equal(t, "$[1].{a: b}", pair.Values[0].Value.GetPath())
}

func TestParse_FlowCollectionImplicitKeyInBlockMapping(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The text of the document, when the input parses.
		want string
		// The message of the error, when the input does not parse.
		msg string
		// The line and column of the error, as "line:column", when set.
		pos string
	}{
		"flow sequence": {
			input: "[a]: b\n",
			want:  "? [a]: b",
		},
		"flow mapping": {
			input: "{a: b}: c\n",
			want:  "? {a: b}: c",
		},
		"in a block sequence": {
			input: "- [a]: b\n",
			want:  "- ? [a]: b",
		},
		"before a pair": {
			input: "[a]: b\nc: d\n",
			want:  "? [a]: b\nc: d",
		},
		"before a pair with a flow collection key": {
			input: "[a]: b\n[c]: d\n",
			want:  "? [a]: b\n? [c]: d",
		},
		"before a pair in a block sequence": {
			input: "- [a]: b\n  c: d\n",
			want:  "- ? [a]: b\n  c: d",
		},
		"before a pair in a nested mapping": {
			input: "k:\n  [a]: b\n  c: d\n",
			want:  "k:\n  ? [a]: b\n  c: d",
		},
		"after a pair": {
			input: "x: 1\n[a]: b\n",
			want:  "x: 1\n? [a]: b",
		},
		"with a space before the colon": {
			input: "[a] : b\n",
			want:  "? [a]: b",
		},
		"tagged": {
			input: "!!seq [a]: b\n",
			want:  "? !!seq [a]: b",
		},
		"with a value that spans lines": {
			input: "[a]: b\n  c\n",
			want:  "? [a]: b c",
		},
		"anchored with a value that spans lines": {
			input: "&k [a]: b\n  c\n",
			want:  "? &k [a]: b c",
		},
		// The anchor on the line above the key anchors the mapping.
		"below an anchor": {
			input: "&m\n[a]: b\n",
			want:  "&m\n? [a]: b",
		},
		"mapping key and flow sequence item anchors": {
			input: "---\n&mapping\n&key [ &item a, b, c ]: value\n",
			want:  "---\n&mapping\n? &key [&item a, b, c]: value",
		},
		"spec example 6.12 without comments": {
			input: "{ first: Sammy, last: Sosa }:\n  hr: 65\n  avg: 0.278\n",
			want:  "? {first: Sammy, last: Sosa}:\n  hr: 65\n  avg: 0.278",
		},
		// The value of an explicit key can be a compact mapping.
		"in the value of an explicit key": {
			input: "? a\n: [b]: c\n",
			want:  "? a:\n  ? [b]: c",
		},
		"in the value of an explicit key in a block sequence": {
			input: "- ? a\n  : [b]: c\n",
			want:  "- ? a:\n    ? [b]: c",
		},
		// A ":" on a later line takes the value of an explicit key.
		"explicit key with a block scalar": {
			input: "? [a]\n: |\n  x\n  y\n",
			want:  "? [a]: |\n  x\n  y",
		},
		"explicit key with a value that spans lines": {
			input: "? [a]\n: b\n  c\n",
			want:  "? [a]: b c",
		},
		// The indentation indicator of a block scalar counts from the
		// column of the key, and each line of the value stands right of
		// it.
		"with a block scalar with an indentation indicator": {
			input: "[a]: |2\n  x\n",
			want:  "? [a]: |2\n  x",
		},
		"with a block scalar with an indentation indicator in a block sequence": {
			input: "- [a]: |2\n    x\n",
			want:  "- ? [a]: |2\n    x",
			pos:   "2:5",
		},
		"with a folded scalar with an indentation indicator in a block sequence": {
			input: "- [a]: >2\n    x\n",
			want:  "- ? [a]: >2\n    x",
		},
		"anchored with a block scalar with an indentation indicator in a block sequence": {
			input: "- &k [a]: |2\n    x\n",
			want:  "- ? &k [a]: |2\n    x",
		},
		"with a block scalar with an indentation indicator in a nested mapping": {
			input: "k:\n  [a]: |2\n    x\n",
			want:  "k:\n  ? [a]: |2\n    x",
		},
		"with a block scalar with an indentation indicator in the value of an explicit key": {
			input: "? a\n: [b]: |2\n    x\n",
			want:  "? a:\n  ? [b]: |2\n    x",
		},
		"with a block scalar left of its indentation indicator in a block sequence": {
			input: "- [a]: |2\n   x\n",
			msg:   "invalid number of indent is specified in the multi-line header",
			pos:   "2:4",
		},
		"with a block scalar at the column of the mapping in a block sequence": {
			input: "- [a]: |\n  x\n",
			msg:   "non-map value is specified",
		},
		"with a scalar at the column of the mapping in a block sequence": {
			input: "- [a]: b\n  c\n",
			msg:   "non-map value is specified",
		},
		"with a value that spans lines in a block sequence": {
			input: "- [a]: b\n   c\n",
			want:  "- ? [a]: b c",
		},
		// A lone "\r" breaks a line, as a "\n" does.
		"with a block scalar after a blank line with lone carriage returns": {
			input: "[a]: |\r\r  x\r",
			want:  "? [a]: |\n\r  x\r",
		},
		"with a block scalar with an indentation indicator with lone carriage returns": {
			input: "[a]: |2\r\r  x\r",
			want:  "? [a]: |2\n\r  x\r",
			pos:   "3:3",
		},
		"with a scalar at the column of the mapping with lone carriage returns in a block sequence": {
			input: "- [a]: b\r  c\r",
			msg:   "non-map value is specified",
			pos:   "2:3",
		},
		"repeated": {
			input: "[a]: b\n[a]: c\n",
			msg:   `mapping key "[a]" already defined at [1:1]`,
		},
		// YAML limits an implicit key to one line. The ":" below the key
		// starts a pair with an empty key, and the parse refuses it after
		// the collection.
		"with a colon below the key": {
			input: "[a]\n: b\n",
			msg:   "value is not allowed in this context",
		},
		"on two lines": {
			input: "[a,\n b]: c\n",
			msg:   "found an invalid key for this map",
		},
		// A block mapping cannot start in the value of a pair on its line,
		// or on the line of a document header.
		"in the value of a pair": {
			input: "a: [b]: c\n",
			msg:   "found an invalid key for this map",
		},
		"with a key in its value": {
			input: "[a]: b: c\n",
			msg:   "mapping value is not allowed in this context",
		},
		"on the line of a document header": {
			input: "--- [a]: b\n",
			msg:   "found an invalid key for this map",
		},
		"anchored on the line of a document header": {
			input: "--- &x [a]: b\n",
			msg:   "found an invalid key for this map",
		},
		// A block sequence cannot start on the line of the ":" of an
		// implicit key.
		"flow sequence with a sequence on its line": {
			input: "[a]: - b\n",
			msg:   "block sequence entries are not allowed in this context",
			pos:   "1:6",
		},
		"flow mapping with a sequence on its line": {
			input: "{a: 1}: - b\n",
			msg:   "block sequence entries are not allowed in this context",
			pos:   "1:9",
		},
		"with an empty sequence entry on its line": {
			input: "[a]: -\n",
			msg:   "block sequence entries are not allowed in this context",
			pos:   "1:6",
		},
		"with a sequence on its line in a block sequence": {
			input: "- [a]: - b\n",
			msg:   "block sequence entries are not allowed in this context",
			pos:   "1:8",
		},
		"with a sequence on its line in the value of an explicit key": {
			input: "? x\n: [a]: - b\n",
			msg:   "block sequence entries are not allowed in this context",
			pos:   "2:8",
		},
		"with a sequence on its line in an explicit key": {
			input: "? [a]: - b\n",
			msg:   "block sequence entries are not allowed in this context",
			pos:   "1:8",
		},
		"with a sequence on its line that holds a block scalar": {
			input: "[!!str a]: - b: |2\n               x\n",
			msg:   "block sequence entries are not allowed in this context",
			pos:   "1:12",
		},
		"with a sequence on the next line": {
			input: "[a]:\n- b\n",
			want:  "? [a]:\n- b",
		},
		// The value of an explicit key can be a sequence on the line of the
		// ":".
		"explicit key with a sequence on the line of the colon": {
			input: "? [a]\n: - b\n",
			want:  "? [a]:\n  - b",
		},
		// Block context requires a blank after the ":".
		"with a value right after the colon": {
			input: "[a]:b\n",
			msg:   "value is not allowed in this context",
		},
	}

	readings := map[string]struct {
		parse func(src string) (*ast.File, error)
	}{
		"bytes": {
			parse: func(src string) (*ast.File, error) { return yamlparse.ParseBytes([]byte(src), 0) },
		},
		"bytes with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
			},
		},
		"scanner tokens with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Go-yaml refuses each input.
			_, err := parser.ParseBytes([]byte(tc.input), 0)
			require.Error(t, err)

			for reading, r := range readings {
				f, err := r.parse(tc.input)

				msg := tc.msg
				if msg != "" {
					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, reading)
					assert.Equal(t, msg, syntaxErr.Message, reading)

					if tc.pos != "" {
						p := syntaxErr.Token.Position
						assert.Equal(t, tc.pos, fmt.Sprintf("%d:%d", p.Line, p.Column), reading)
					}

					continue
				}

				require.NoError(t, err, reading)
				require.Len(t, f.Docs, 1, reading)
				assert.Equal(t, tc.want, f.Docs[0].String(), reading)
			}
		})
	}
}

func TestParse_FlowCollectionImplicitKeyInBlockMappingNodes(t *testing.T) {
	t.Parallel()

	src := "&m\n&k [a]: b\n"

	f, err := yamlparse.Parse(yamlscan.Tokenize(src), 0)
	require.NoError(t, err)
	require.Len(t, f.Docs, 1)

	// The anchor on the line above the key anchors the mapping.
	anchor, ok := f.Docs[0].Body.(*ast.AnchorNode)
	require.True(t, ok)
	assert.Equal(t, "m", anchor.Name.GetToken().Value)

	mapping, ok := anchor.Value.(*ast.MappingNode)
	require.True(t, ok)
	require.Len(t, mapping.Values, 1)

	// The parser reads the key as an explicit key. Its "?" does not stand
	// in the text, so its origin is empty, and it takes the position of
	// the anchor on the line of the key.
	key, ok := mapping.Values[0].Key.(*ast.MappingKeyNode)
	require.True(t, ok)
	assert.Empty(t, key.Start.Origin)
	assert.Equal(t, 2, key.Start.Position.Line)
	assert.Equal(t, 1, key.Start.Position.Column)

	keyAnchor, ok := key.Value.(*ast.AnchorNode)
	require.True(t, ok)
	assert.Equal(t, "k", keyAnchor.Name.GetToken().Value)

	seq, ok := keyAnchor.Value.(*ast.SequenceNode)
	require.True(t, ok)
	require.Len(t, seq.Values, 1)
	assert.Equal(t, "$.?[0]", seq.Values[0].GetPath())

	assert.Equal(t, "b", mapping.Values[0].Value.GetToken().Value)
}

func TestParse_FlowCollectionKeyOfCompactMappingInExplicitKey(t *testing.T) {
	t.Parallel()

	// The node of an explicit key in a block mapping can be a compact
	// mapping whose first key is a flow collection, so "? [a]: c" reads as
	// {{[a]: c}: null}. A ":" at the column of the "?" takes the value of
	// the explicit key. Go-yaml refuses the ":" after the collection.
	// Go-yaml's ast package prints the ":" of an explicit key on the last
	// line of its node, so want holds that text.
	tcs := map[string]struct {
		input string
		// The text of the document, when the input parses.
		want string
		// The text of the document in the readings that keep comments,
		// when it differs from want.
		commented string
		// The message of the error, when the input does not parse.
		msg string
		// The line of the error in the source that the error prints, and
		// the caret below it.
		caret string
	}{
		"flow sequence": {
			input: "? [a]: c\n",
			want:  "?   ? [a]: c:",
		},
		"flow sequence with a value": {
			input: "? [a]: c\n: d\n",
			want:  "?   ? [a]: c: d",
		},
		"flow mapping with a value": {
			input: "? {a: 1}: b\n: c\n",
			want:  "?   ? {a: 1}: b: c",
		},
		"in a nested mapping above a pair": {
			input: "k:\n  ? [a]: b\n  c: d\n",
			want:  "k:\n  ?     ? [a]: b:\n  c: d",
		},
		"before a pair of the mapping": {
			input: "? [a]: b\n  c: d\n: e\n",
			want:  "?   ? [a]: b\n  c: d: e",
		},
		"before a pair of the mapping with a flow collection key": {
			input: "? [a]: b\n  [c]: d\n: e\n",
			want:  "?   ? [a]: b\n  ? [c]: d: e",
		},
		"before an explicit key of the mapping": {
			input: "? [a]: b\n  ? c\n  : d\n: e\n",
			want:  "?   ? [a]: b\n  ? c: d: e",
		},
		"before an explicit key of the mapping without a value": {
			input: "? [a]: b\n  ? c\n: e\n",
			want:  "?   ? [a]: b\n  ? c:: e",
		},
		// A line at the column of the compact mapping after an empty value
		// starts the next pair of that mapping.
		"with an empty value before a pair of the mapping": {
			input: "? [a]:\n  b: c\n: d\n",
			want:  "?   ? [a]:\n  b: c: d",
		},
		"with an anchored empty value before a pair of the mapping": {
			input: "? [a]: &x\n  b: c\n: d\n",
			want:  "?   ? [a]: &x\n  b: c: d",
		},
		"with an empty value before a pair of the mapping in a nested mapping": {
			input: "k:\n  ? [a]:\n    b: c\n  : d\n",
			want:  "k:\n  ?     ? [a]:\n    b: c: d",
		},
		"with an empty value before a pair of the parent mapping": {
			input: "? [a]:\nb: c\n",
			want:  "?   ? [a]::\nb: c",
		},
		"with a value on more than one line": {
			input: "? [a]: b\n   c\n: d\n",
			want:  "?   ? [a]: b c: d",
		},
		"with a block scalar": {
			input: "? [a]: |\n   x\n: c\n",
			want:  "?   ? [a]: |\n   x: c",
		},
		// The indentation indicator counts from the column of the key.
		"with a block scalar with an indentation indicator": {
			input: "? [a]: |2\n    x\n: c\n",
			want:  "?   ? [a]: |2\n    x: c",
		},
		"in a sequence entry": {
			input: "- ? [a]: b\n  : c\n",
			want:  "- ?     ? [a]: b: c",
		},
		"anchored": {
			input: "? &x [a]: b\n: c\n",
			want:  "?   ? &x [a]: b: c",
		},
		"tagged": {
			input: "? !!seq [a]: b\n: c\n",
			want:  "?   ? !!seq [a]: b: c",
		},
		"with a space before the colon": {
			input: "? [a] : b\n",
			want:  "?   ? [a]: b:",
		},
		"with a comment line before the colon": {
			input:     "? [a]: b\n# c\n: d\n",
			want:      "?   ? [a]: b: d",
			commented: "?   ? [a]: b: d # c",
		},
		"on the line below the question mark": {
			input: "? \n  [a]: b\n: c\n",
			want:  "?   ? [a]: b: c",
		},
		"below a comment on the line of the question mark": {
			input: "? # x\n  [a]: b\n: c\n",
			want:  "?   ? [a]: b: c",
		},
		"in the value of an explicit key": {
			input: "? a\n: ? [b]: c\n",
			want:  "? a:\n  ?     ? [b]: c:",
		},
		"in the value of an explicit key in a sequence entry": {
			input: "- ? a\n  : ? [b]: c\n",
			want:  "- ? a:\n    ?       ? [b]: c:",
		},
		// A ":" at the column of the compact mapping starts a pair of that
		// mapping with an empty key.
		"with an empty key": {
			input: "? [a]: b\n  : c\n",
			want:  "?   ? [a]: b\n  : c:",
		},
		"with an empty key and a value": {
			input: "? [a]: b\n  : c\n: d\n",
			want:  "?   ? [a]: b\n  : c: d",
		},
		// YAML limits an implicit key to one line.
		"on two lines": {
			input: "? [a,\n b]: c\n",
			msg:   "found an invalid key for this map",
		},
		// A block mapping cannot start in the value of a pair on its line.
		"with a key in its value": {
			input: "? [a]: b: c\n",
			msg:   "mapping value is not allowed in this context",
		},
		// Block context requires a blank after the ":".
		"with a value right after the colon": {
			input: "? [a]:b\n",
			msg:   "value is not allowed in this context",
		},
		// The ":" stands right of the "?" and left of the compact mapping.
		"with a colon between the columns": {
			input: "? [a]: b\n : c\n",
			msg:   "value is not allowed in this context",
		},
		// A block mapping cannot start on the line of the ":" of its
		// parent key, or on the line of a document header.
		"in the value of a pair": {
			input: "a: ? [b]: c\n",
			msg:   "found an invalid key for this map",
		},
		"anchored in the value of a pair": {
			input: "a: &x ? [b]: c\n",
			msg:   "found an invalid key for this map",
		},
		"on the line of a document header": {
			input: "--- ? [a]: b\n",
			msg:   "found an invalid key for this map",
		},
		// The value of the pair does not have a line at the column of the
		// compact mapping.
		"with a block scalar at the column of the mapping": {
			input: "? [a]: |\n  x\n: c\n",
			msg:   "non-map value is specified",
		},
		"with a block scalar at the column of the mapping without a value": {
			input: "? [a]: |\n  x\n",
			msg:   "non-map value is specified",
		},
		"with a folded scalar at the column of the mapping": {
			input: "? [a]: >\n  x\n: c\n",
			msg:   "non-map value is specified",
		},
		"with a block scalar at the column of the mapping in a nested mapping": {
			input: "k:\n  ? [a]: |\n    x\n  : c\n",
			msg:   "non-map value is specified",
		},
		"with a block scalar left of its indentation indicator": {
			input: "? [a]: |2\n   x\n: c\n",
			msg:   "invalid number of indent is specified in the multi-line header",
		},
		"with a scalar at the column of the mapping": {
			input: "? [a]: b\n  c\n: d\n",
			msg:   "non-map value is specified",
			caret: ">  2 |   c\n         ^\n",
		},
		"with a scalar at the column of the mapping above another line": {
			input: "? [a]: b\n  c\n  d\n: e\n",
			msg:   "non-map value is specified",
			caret: ">  2 |   c\n         ^\n",
		},
		"with a block scalar at the column of the mapping above another line": {
			input: "? [a]: |\n  x\n  y\n: c\n",
			msg:   "non-map value is specified",
			caret: ">  2 |   x\n         ^\n",
		},
		"with a scalar at the column of the mapping above a colon": {
			input: "? [a]: b\n  c\n  : d\n",
			msg:   "unexpected key name",
		},
		"with an anchored scalar at the column of the mapping": {
			input: "? [a]: &x b\n  c\n: d\n",
			msg:   "non-map value is specified",
		},
		"with a double-quoted scalar at the column of the mapping": {
			input: "? [a]: \"b\n  c\"\n: d\n",
			msg:   "a line of a quoted scalar must be indented past the block node that holds it",
		},
	}

	readings := map[string]struct {
		parse func(src string) (*ast.File, error)
		// The parse keeps the comments of the input.
		comments bool
	}{
		"bytes": {
			parse: func(src string) (*ast.File, error) { return yamlparse.ParseBytes([]byte(src), 0) },
		},
		"bytes with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
			},
			comments: true,
		},
		"scanner tokens with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
			},
			comments: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Go-yaml refuses each input.
			_, err := parser.ParseBytes([]byte(tc.input), 0)
			require.Error(t, err)

			for reading, r := range readings {
				f, err := r.parse(tc.input)

				msg := tc.msg
				if msg != "" {
					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, reading)
					assert.Equal(t, msg, syntaxErr.Message, reading)

					if tc.caret != "" {
						assert.Contains(t, err.Error(), tc.caret, reading)
					}

					continue
				}

				want := tc.want
				if r.comments && tc.commented != "" {
					want = tc.commented
				}

				require.NoError(t, err, reading)
				require.Len(t, f.Docs, 1, reading)
				assert.Equal(t, want, f.Docs[0].String(), reading)
			}
		})
	}
}

func TestParse_FlowCollectionKeyInNestedExplicitKey(t *testing.T) {
	t.Parallel()

	// The node of an explicit key in a block mapping can be a block
	// mapping whose first key is an explicit key. The node of that inner
	// key can be a compact mapping whose first key is a flow collection.
	// So "? ? [a]:
	// b" reads as {{{[a]: b}: null}: null}. Go-yaml refuses the ":" after
	// the collection. Go-yaml's ast package prints the ":" of an explicit
	// key on the last line of its node, so want holds that text.
	tcs := map[string]struct {
		input string
		// The text of the document, when the input parses.
		want string
		// The text of the document in the readings that keep comments,
		// when it differs from want.
		commented string
		// The message of the error, when the input does not parse.
		msg string
	}{
		"flow sequence": {
			input: "? ? [a]: b\n",
			want:  "?   ?     ? [a]: b::",
		},
		"flow sequence with a value": {
			input: "? ? [a]: b\n: c\n",
			want:  "?   ?     ? [a]: b:: c",
		},
		"in a sequence entry": {
			input: "- ? ? [a]: b\n",
			want:  "- ?     ?       ? [a]: b::",
		},
		"flow mapping": {
			input: "? ? {a: 1}: b\n",
			want:  "?   ?     ? {a: 1}: b::",
		},
		"in a nested mapping": {
			input: "a:\n  ? ? [a]: b\n",
			want:  "a:\n  ?     ?       ? [a]: b::",
		},
		"in the value of an explicit key": {
			input: "? a\n: ? ? [b]: c\n",
			want:  "? a:\n  ?     ?       ? [b]: c::",
		},
		"nested twice": {
			input: "? ? ? [a]: b\n",
			want:  "?   ?     ?       ? [a]: b:::",
		},
		"below the outer indicator": {
			input: "? \n  ? [a]: b\n: c\n",
			want:  "?   ?     ? [a]: b:: c",
		},
		"below the inner indicator": {
			input: "? ? \n    [a]: b\n: c\n",
			want:  "?   ?     ? [a]: b:: c",
		},
		"below a comment after the inner indicator": {
			input: "? ? # x\n    [a]: b\n: c\n",
			want:  "?   ?     ? [a]: b:: c",
		},
		"below both indicators": {
			input: "? \n  ? \n    [a]: b\n: c\n",
			want:  "?   ?     ? [a]: b:: c",
		},
		"with a value of the inner key": {
			input: "? ? [a]: b\n  : c\n: d\n",
			want:  "?   ?     ? [a]: b: c: d",
		},
		"before a pair of the compact mapping": {
			input: "? ? [a]: b\n    c: d\n",
			want:  "?   ?     ? [a]: b\n    c: d::",
		},
		"before a flow sequence key of the compact mapping": {
			input: "? ? [a]: b\n    [c]: d\n",
			want:  "?   ?     ? [a]: b\n    ? [c]: d::",
		},
		"before a pair of the inner mapping": {
			input: "? ? [a]: b\n  c: d\n: e\n",
			want:  "?   ?     ? [a]: b:\n  c: d: e",
		},
		"before a flow sequence key of the inner mapping": {
			input: "? ? [a]: b\n  [c]: d\n: e\n",
			want:  "?   ?     ? [a]: b:\n  ? [c]: d: e",
		},
		"with an anchor": {
			input: "? ? &x [a]: b\n: c\n",
			want:  "?   ?     ? &x [a]: b:: c",
		},
		"with a tag": {
			input: "? ? !!seq [a]: b\n: c\n",
			want:  "?   ?     ? !!seq [a]: b:: c",
		},
		"with a blank before the colon": {
			input: "? ? [a] : b\n",
			want:  "?   ?     ? [a]: b::",
		},
		"with a comment line before the colon": {
			input:     "? ? [a]: b\n# c\n: d\n",
			want:      "?   ?     ? [a]: b:: d",
			commented: "?   ?     ? [a]: b:: d # c",
		},
		"in a sequence entry with a value": {
			input: "- ? ? [a]: b\n  : c\n",
			want:  "- ?     ?       ? [a]: b:: c",
		},
		// The outer "?" must start a block entry, and YAML refuses each of
		// these texts.
		"on the line of a document header": {
			input: "--- ? ? [a]: b\n",
			msg:   "found an invalid key for this map",
		},
		"in the value of a pair on its line": {
			input: "a: ? ? [b]: c\n",
			msg:   "found an invalid key for this map",
		},
		"above a colon between the indicator and the mapping": {
			input: "? ? [a]: b\n   : c\n: d\n",
			msg:   "value is not allowed in this context",
		},
		"with a key that spans lines": {
			input: "? ? [a,\n b]: c\n",
			msg:   "a line of a flow collection must be indented past the block node that holds it",
		},
		"without a blank after the colon": {
			input: "? ? [a]:b\n",
			msg:   "value is not allowed in this context",
		},
		"with a pair in the value": {
			input: "? ? [a]: b: c\n",
			msg:   "mapping value is not allowed in this context",
		},
	}

	readings := map[string]struct {
		parse func(src string) (*ast.File, error)
		// The parse keeps the comments of the input.
		comments bool
	}{
		"bytes": {
			parse: func(src string) (*ast.File, error) { return yamlparse.ParseBytes([]byte(src), 0) },
		},
		"bytes with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
			},
			comments: true,
		},
		"scanner tokens with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
			},
			comments: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for reading, r := range readings {
				f, err := r.parse(tc.input)

				msg := tc.msg
				if msg != "" {
					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, reading)
					assert.Equal(t, msg, syntaxErr.Message, reading)

					continue
				}

				want := tc.want
				if r.comments && tc.commented != "" {
					want = tc.commented
				}

				require.NoError(t, err, reading)
				require.Len(t, f.Docs, 1, reading)
				assert.Equal(t, want, f.Docs[0].String(), reading)
			}
		})
	}
}

func TestParse_FlowCollectionKeyBelowCommentLine(t *testing.T) {
	t.Parallel()

	// Comment lines can stand between the properties of a flow collection
	// key and the collection, with or without a "?". They can also stand
	// between a "?" and its collection, and before the key of a single
	// pair in a flow sequence. Each parse mode gives the same key. Go-yaml
	// refuses each input.
	tcs := map[string]struct {
		input string
		// The tags and the anchors of the key, in the order of the text.
		props []string
		// The type of the collection of the key.
		node ast.NodeType
		// The value of the pair, or "<null>".
		want string
		// The head comment of the pair in the parse modes that keep
		// comments, when the comment lines stand before the key.
		comment string
	}{
		"explicit anchored mapping in a flow mapping": {
			input: "{? &x\n# c\n{a: b}: c}\n",
			props: []string{"&x"},
			node:  ast.MappingType,
			want:  "c",
		},
		"explicit tagged sequence in a flow sequence": {
			input: "[? !t\n# c\n[a]: c]\n",
			props: []string{"!t"},
			node:  ast.SequenceType,
			want:  "c",
		},
		"explicit sequence without properties in a flow mapping": {
			input: "{? \n# c\n[a]: c}\n",
			node:  ast.SequenceType,
			want:  "c",
		},
		"implicit anchored sequence in a flow mapping": {
			input: "{&x\n# c\n[a]: c}\n",
			props: []string{"&x"},
			node:  ast.SequenceType,
			want:  "c",
		},
		"implicit tagged sequence without a colon in a flow mapping": {
			input: "{!t\n# c\n[a]}\n",
			props: []string{"!t"},
			node:  ast.SequenceType,
			want:  "<null>",
		},
		"implicit mapping below two comment lines": {
			input: "{!t &x\n# c\n# d\n{a: b}: c}\n",
			props: []string{"!t", "&x"},
			node:  ast.MappingType,
			want:  "c",
		},
		"implicit sequence after an item in a flow sequence": {
			input:   "[x,\n# c\n[a]: e]\n",
			node:    ast.SequenceType,
			want:    "e",
			comment: "# c",
		},
		"implicit mapping at the start of a flow sequence": {
			input:   "[\n# c\n{a: b}: e]\n",
			node:    ast.MappingType,
			want:    "e",
			comment: "# c",
		},
		"implicit anchored sequence after an item in a flow sequence": {
			input:   "[x,\n# c\n&y [a]: e]\n",
			props:   []string{"&y"},
			node:    ast.SequenceType,
			want:    "e",
			comment: "# c",
		},
		"implicit sequence in a flow sequence of a block sequence": {
			input:   "- [x,\n  # c\n  [a]: b]\n",
			node:    ast.SequenceType,
			want:    "b",
			comment: "# c",
		},
		// The comment on the line of the "," belongs to the entry before
		// the key.
		"implicit sequence after a comment on the line of the comma": {
			input: "[x, # c\n[a]: e]\n",
			node:  ast.SequenceType,
			want:  "e",
		},
		"explicit sequence after an item in a flow sequence": {
			input:   "[x,\n# c\n? [a]: e]\n",
			node:    ast.SequenceType,
			want:    "e",
			comment: "# c",
		},
	}

	readings := map[string]struct {
		parse func(src string) (*ast.File, error)
		// The parse keeps comments.
		comments bool
	}{
		"bytes": {
			parse: func(src string) (*ast.File, error) { return yamlparse.ParseBytes([]byte(src), 0) },
		},
		"bytes with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
			},
			comments: true,
		},
		"scanner tokens with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
			},
			comments: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := parser.ParseBytes([]byte(tc.input), 0)
			require.Error(t, err)

			for reading, r := range readings {
				f, err := r.parse(tc.input)
				require.NoError(t, err, reading)
				require.Len(t, f.Docs, 1, reading)

				// The walk visits the pair of the key before the pairs
				// inside the key.
				pairs := ast.Filter(ast.MappingValueType, f.Docs[0].Body)
				require.NotEmpty(t, pairs, reading)

				pair, ok := pairs[0].(*ast.MappingValueNode)
				require.True(t, ok, reading)

				key, ok := pair.Key.(*ast.MappingKeyNode)
				require.True(t, ok, reading)

				var props []string

				node := key.Value
				for {
					if tag, ok := node.(*ast.TagNode); ok {
						props = append(props, tag.Start.Value)
						node = tag.Value

						continue
					}

					if anchor, ok := node.(*ast.AnchorNode); ok {
						props = append(props, "&"+anchor.Name.GetToken().Value)
						node = anchor.Value

						continue
					}

					break
				}

				assert.Equal(t, tc.props, props, reading)
				assert.Equal(t, tc.node, node.Type(), reading)

				value := "<null>"
				if _, ok := pair.Value.(*ast.NullNode); !ok {
					value = pair.Value.GetToken().Value
				}

				assert.Equal(t, tc.want, value, reading)

				if tc.comment == "" {
					continue
				}

				// The parse modes that keep comments give the comment
				// lines before the key to the pair.
				var comment string

				if cm := pair.GetComment(); cm != nil {
					comment = cm.String()
				}

				if r.comments {
					assert.Equal(t, tc.comment, comment, reading)
				} else {
					assert.Empty(t, comment, reading)
				}
			}
		})
	}
}

func TestParse_FlowCollectionKeyInBlockMapping(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The text of the document, when the input parses.
		want string
		// The text of the document in the named readings, where it differs
		// from want.
		readingWant map[string]string
		// The message of the error, when the input does not parse.
		msg string
		// The text of the document in go-yaml's reading, when go-yaml
		// accepts the input.
		upstream string
	}{
		"flow mapping": {
			input: "? {a: b}\n: c\n",
			want:  "? {a: b}: c",
		},
		"anchored flow mapping": {
			input: "? &x {a: b}\n: c\n",
			want:  "? &x {a: b}: c",
		},
		"tagged flow mapping": {
			input: "? !!map {a: b}\n: c\n",
			want:  "? !!map {a: b}: c",
		},
		"flow sequence": {
			input: "? [a]\n: c\n",
			want:  "? [a]: c",
		},
		"anchored flow sequence": {
			input: "? &x [a]\n: c\n",
			want:  "? &x [a]: c",
		},
		"flow sequence on two lines": {
			input: "? [a\n  , b]\n: c\n",
			want:  "? [a, b]: c",
		},
		"with a value on the line below the colon": {
			input: "? [a]\n:\n  c\n",
			want:  "? [a]: c",
		},
		"with a flow sequence as the value": {
			input: "? [a]\n: [c]\n",
			want:  "? [a]: [c]",
		},
		// YAML puts the ":" of an explicit key at the column of its "?".
		"with an indented colon": {
			input: "? [a]\n  : c\n",
			msg:   "value is not allowed in this context",
		},
		"without a colon": {
			input: "? [a]\n",
			want:  "? [a]:",
		},
		// Go-yaml reads the tag as a null key and the collection as its
		// value.
		"tagged flow mapping without a colon": {
			input:    "? !!map {a: b}\n",
			want:     "? !!map {a: b}:",
			upstream: "? !!map : {a: b}",
		},
		"tagged flow sequence without a colon": {
			input:    "? !!seq [a]\n",
			want:     "? !!seq [a]:",
			upstream: "? !!seq : [a]",
		},
		// Go-yaml reads two null keys, so it refuses the second one.
		"tagged flow sequence without a colon twice": {
			input: "? !!seq [a]\n? !!seq [b]\n",
			want:  "? !!seq [a]:\n? !!seq [b]:",
		},
		"anchored flow sequence without a colon": {
			input: "? &x [a]\n",
			want:  "? &x [a]:",
		},
		"without a colon before a pair": {
			input: "? [a]\nb: c\n",
			want:  "? [a]:\nb: c",
		},
		"after a pair": {
			input: "a: 1\n? [b]\n: c\nd: e\n",
			want:  "a: 1\n? [b]: c\nd: e",
		},
		"after a key without a value": {
			input: "a:\n? [b]\n: c\n",
			want:  "a:\n? [b]: c",
		},
		"after a key with only an anchor": {
			input: "k: &x\n? [a]\n: c\n",
			want:  "k: &x\n? [a]: c",
		},
		"twice": {
			input: "? [a]\n? [b]\n: c\n",
			want:  "? [a]:\n? [b]: c",
		},
		"with a key inside the key that a later key repeats": {
			input: "? {a: b}\n: c\na: d\n",
			want:  "? {a: b}: c\na: d",
		},
		"with an alias of the key as a value": {
			input: "? &x [a]\n: c\nb: *x\n",
			want:  "? &x [a]: c\nb: *x",
		},
		"in a nested block mapping": {
			input: "k:\n  ? [a]\n  : c\n  d: e\n",
			want:  "k:\n  ? [a]: c\n  d: e",
		},
		"in a block sequence": {
			input: "- ? [a]\n  : c\n",
			want:  "- ? [a]: c",
		},
		"under a mapping tag": {
			input: "!!map\n? [a]\n: c\n",
			want:  "!!map\n? [a]: c",
		},
		"below an anchor on the line of the question mark": {
			input: "? &x\n  [a]\n: c\n",
			want:  "? &x [a]: c",
		},
		// The collection can start on a later line right of the "?".
		"flow sequence below the question mark": {
			input: "? \n  [a]\n: 1\n",
			want:  "? [a]: 1",
		},
		"flow mapping below the question mark": {
			input: "? \n  {a: b}\n: 1\n",
			want:  "? {a: b}: 1",
		},
		"flow sequence below the question mark without a colon": {
			input: "? \n  [a]\n",
			want:  "? [a]:",
		},
		"flow sequence below a comment on the line of the question mark": {
			input: "? # x\n  [a]\n: 1\n",
			want:  "? [a]: 1",
		},
		"flow sequence on two lines below the question mark": {
			input: "? \n  [a,\n   b]\n: 1\n",
			want:  "? [a, b]: 1",
		},
		"anchored flow sequence below the question mark": {
			input: "? \n  &x [a]\n: 1\n",
			want:  "? &x [a]: 1",
		},
		"flow sequence below the question mark in a block sequence": {
			input: "- ? \n    [a]\n  : 1\n",
			want:  "- ? [a]: 1",
		},
		"flow sequence below the question mark in a nested block mapping": {
			input: "k:\n  ? \n    [a]\n  : 1\n",
			want:  "k:\n  ? [a]: 1",
		},
		// With comments kept, the comment line becomes a head comment of
		// the collection, or of the first pair of a flow mapping.
		"flow sequence below a comment line": {
			input: "? \n# c\n  [a]\n: 1\n",
			want:  "? [a]: 1",
			readingWant: map[string]string{
				"bytes with comments":          "? [a] # c: 1",
				"scanner tokens with comments": "? [a] # c: 1",
			},
		},
		"flow mapping below a comment line": {
			input: "? \n# c\n  {a: b}\n: 1\n",
			want:  "? {a: b}: 1",
			readingWant: map[string]string{
				"bytes with comments":          "? {# c\n   a: b}: 1",
				"scanner tokens with comments": "? {# c\n   a: b}: 1",
			},
		},
		"flow sequence below a comment line right of the collection": {
			input: "? \n    # c\n  [a]\n: 1\n",
			want:  "? [a]: 1",
			readingWant: map[string]string{
				"bytes with comments":          "? [a] # c: 1",
				"scanner tokens with comments": "? [a] # c: 1",
			},
		},
		"flow sequence below a tag on the line of the question mark": {
			input: "? !t\n  [a]\n: c\n",
			want:  "? !t [a]: c",
		},
		"below an anchor on the line of the question mark without a colon": {
			input: "? &x\n  [a]\n",
			want:  "? &x [a]:",
		},
		"flow mapping below a tag on the line of the question mark": {
			input: "? !t\n  {a: b}\n: c\n",
			want:  "? !t {a: b}: c",
		},
		"below an anchor below a tag on the line of the question mark": {
			input: "? !t\n  &x\n  [a]\n: c\n",
			want:  "? !t &x [a]: c",
		},
		"below a tag below an anchor on the line of the question mark": {
			input: "? &x\n  !t\n  [a]\n: c\n",
			want:  "? &x !t [a]: c",
		},
		// Go-yaml reads the tag as a null key and the collection as its
		// value.
		"below a tag on the line of the question mark without a colon": {
			input:    "? !t\n  [a]\n",
			want:     "? !t [a]:",
			upstream: "? !t :\n  [a]",
		},
		// A reserved scalar tag holds the collection, as on the line of
		// the "?".
		"flow sequence below a scalar tag on the line of the question mark": {
			input: "? !!str\n  [a]\n: c\n",
			want:  "? !!str [a]: c",
		},
		"flow mapping below an anchor and a scalar tag on the line of the question mark": {
			input: "? &x !!str\n  {a: b}\n: c\n",
			want:  "? &x !!str {a: b}: c",
		},
		"flow sequence below a scalar tag below the question mark": {
			input: "k:\n  ? \n    !!null\n    [a]\n  : 1\n",
			want:  "k:\n  ? !!null [a]: 1",
		},
		"below the question mark with a scalar after the key": {
			input: "? \n  [a] b\n: 1\n",
			msg:   "value is not allowed in this context",
		},
		"below the question mark with a pair below the key": {
			input: "? \n  [a]\n  b: c\n",
			msg:   "value is not allowed in this context",
		},
		// A collection at the column of the "?" is not the node of the
		// key.
		"at the column of the question mark below it": {
			input: "? \n[a]\n: 1\n",
			msg:   "non-map value is specified",
		},
		"with a scalar after the key": {
			input: "? [a] b\n: c\n",
			msg:   "value is not allowed in this context",
		},
		"with a pair below the key": {
			input: "? [a]\n  b: c\n",
			msg:   "value is not allowed in this context",
		},
		"repeated": {
			input: "? [a]\n: c\n? [a]\n: d\n",
			msg:   `mapping key "[a]" already defined at [1:1]`,
		},
		// A block key cannot start on the line of the ":" of its parent
		// key. Both parses refuse a scalar key there too.
		"on the line of the colon of a key": {
			input: "a: ? [b]\n",
			msg:   "mapping value is not allowed in this context",
		},
		"with a colon below, on the line of the colon of a key": {
			input: "a: ? [b]\n  : c\n",
			msg:   "mapping value is not allowed in this context",
		},
		"on the line of the colon of a key in a block sequence": {
			input: "- a: ? [b]\n",
			msg:   "mapping value is not allowed in this context",
		},
		"flow mapping on the line of the colon of a key": {
			input: "a: ? {b: c}\n  : d\n",
			msg:   "mapping value is not allowed in this context",
		},
		// No block key starts on the line of an anchor or a tag either.
		// Go-yaml refuses these inputs too.
		"after an anchor on the line of the colon of a key": {
			input: "a: &x ? [b]\n",
			msg:   "mapping keys are not allowed after anchor on the same line",
		},
		"after a tag on the line of the colon of a key": {
			input: "a: !!map ? [b]\n",
			msg:   "mapping keys are not allowed after tag on the same line",
		},
		// No block key starts on the line of a document header. Both
		// parses refuse a scalar key there too. Go-yaml refuses each of
		// these inputs.
		"on the line of a document header": {
			input: "--- ? [a]\n",
			msg:   "value cannot be placed after document separator",
		},
		"flow mapping on the line of a document header": {
			input: "--- ? {a: b}\n",
			msg:   "value cannot be placed after document separator",
		},
		"anchored on the line of a document header": {
			input: "--- ? &x [a]\n",
			msg:   "value cannot be placed after document separator",
		},
		"tagged on the line of a document header": {
			input: "--- ? !t [a]\n",
			msg:   "value cannot be placed after document separator",
		},
		"with a comment on the line of a document header": {
			input: "--- ? [a] # c\n",
			msg:   "value cannot be placed after document separator",
		},
		"with a colon below, on the line of a document header": {
			input: "--- ? [a]\n: b\n",
			msg:   "value cannot be placed after document separator",
		},
		"below a document header": {
			input: "---\n? [a]\n",
			want:  "---\n? [a]:",
		},
		"below a document header with a comment": {
			input: "--- # c\n? [a]\n: b\n",
			want:  "---\n? [a]: b",
		},
		"flow half of spec example 2.11": {
			input: "? [ New York Yankees,\n    Atlanta Braves ]\n: [ 2001-07-02, 2001-08-12,\n    2001-08-14 ]\n",
			want:  "? [New York Yankees, Atlanta Braves]: [2001-07-02, 2001-08-12, 2001-08-14]",
		},
		// The block sequence of the first key is the node of that key, and
		// go-yaml's ast package prints its ":" on the last line of the
		// key.
		"spec example 2.11": {
			input: "? - Detroit Tigers\n  - Chicago cubs\n:\n  - 2001-07-23\n\n" +
				"? [ New York Yankees,\n    Atlanta Braves ]\n: [ 2001-07-02, 2001-08-12,\n    2001-08-14 ]\n",
			want: "?   - Detroit Tigers\n  - Chicago cubs:\n  - 2001-07-23\n\n" +
				"? [New York Yankees, Atlanta Braves]: [2001-07-02, 2001-08-12, 2001-08-14]",
		},
	}

	readings := map[string]func(src string) (*ast.File, error){
		"bytes": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), 0)
		},
		"bytes with comments": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
		},
		"scanner tokens with comments": func(src string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			upstream, err := parser.ParseBytes([]byte(tc.input), 0)
			if tc.upstream == "" {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				require.Len(t, upstream.Docs, 1)
				assert.Equal(t, tc.upstream, upstream.Docs[0].String())
			}

			for reading, parse := range readings {
				f, err := parse(tc.input)

				if tc.msg != "" {
					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, reading)
					assert.Equal(t, tc.msg, syntaxErr.Message, reading)

					continue
				}

				want := tc.want
				if rw, ok := tc.readingWant[reading]; ok {
					want = rw
				}

				require.NoError(t, err, reading)
				require.Len(t, f.Docs, 1, reading)
				assert.Equal(t, want, f.Docs[0].String(), reading)
			}
		})
	}
}

func TestParse_FlowCollectionKeyInBlockMappingAfterEmptyValue(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
	}{
		"after a key without a value": {
			input: "a:\n? [b]\n: c\n",
		},
		"after a key with only an anchor": {
			input: "a: &x\n? [b]\n: c\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			require.NoError(t, err)
			require.Len(t, f.Docs, 1)

			// The collection key starts a pair of the top mapping, so the
			// first key keeps a null value.
			m, ok := f.Docs[0].Body.(*ast.MappingNode)
			require.True(t, ok)
			require.Len(t, m.Values, 2)
			assert.Equal(t, "a", m.Values[0].Key.GetToken().Value)

			_, ok = m.Values[1].Key.(*ast.MappingKeyNode)
			assert.True(t, ok)
			assert.Equal(t, "c", m.Values[1].Value.GetToken().Value)
		})
	}
}

func TestParse_FlowCollectionKeyInBlockMappingNodes(t *testing.T) {
	t.Parallel()

	f, err := yamlparse.ParseBytes([]byte("? &x {a: b}\n: c\n? [d]\n"), 0)
	require.NoError(t, err)
	require.Len(t, f.Docs, 1)

	m, ok := f.Docs[0].Body.(*ast.MappingNode)
	require.True(t, ok)
	assert.False(t, m.IsFlowStyle)
	require.Len(t, m.Values, 2)

	key, ok := m.Values[0].Key.(*ast.MappingKeyNode)
	require.True(t, ok)

	anchor, ok := key.Value.(*ast.AnchorNode)
	require.True(t, ok)
	assert.Equal(t, "x", anchor.Name.GetToken().Value)

	inner, ok := anchor.Value.(*ast.MappingNode)
	require.True(t, ok)
	assert.True(t, inner.IsFlowStyle)
	// The collection takes the path of the key. The nodes inside it take
	// paths through "?", so they do not take the paths of the entries of
	// the mapping that holds the pair.
	assert.Equal(t, "$.{a: b}", inner.GetPath())
	require.Len(t, inner.Values, 1)
	assert.Equal(t, "$.?.a", inner.Values[0].Key.GetPath())

	assert.Equal(t, "c", m.Values[0].Value.GetToken().Value)
	assert.Equal(t, "$.{a: b}", m.Values[0].Value.GetPath())

	// A key without a ":" takes a null one column after the end of the
	// collection.
	null, ok := m.Values[1].Value.(*ast.NullNode)
	require.True(t, ok)
	assert.Equal(t, 3, null.GetToken().Position.Line)
	assert.Equal(t, 6, null.GetToken().Position.Column)
}

func TestParse_CommaAtKeyColumn(t *testing.T) {
	t.Parallel()

	// The column of a "," in a flow collection does not matter, so the ","
	// ends the single pair of a flow sequence wherever it sits.
	tcs := map[string]struct {
		input string
		// The text of each item of the sequence, with "key: value" for the
		// key and the value of a pair.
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
		"bytes": func(src string) (*ast.File, error) {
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
		// The text of each item of the sequence, with "key: value" for the
		// key and the value of a pair, and "key: <null>" for a pair whose
		// value is a null.
		want []string
	}{
		"after the colon of an explicit key before the end of the sequence": {
			input: "[? a: ]\n",
			want:  []string{"? a: <null>"},
		},
		"before the end of the sequence left of the key": {
			input: "[a:\n]\n",
			want:  []string{"a: <null>"},
		},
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
		"bytes": func(src string) (*ast.File, error) {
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
	// pair. A pair without a ":" takes the null one column after the first
	// character of its key, past any tag or anchor of the key. The line
	// and the column count from 1, as go-yaml counts them. The test reads
	// the tokens of the scanner, because the go-yaml lexer places a scalar
	// after a tag one column early.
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
	// without a "?". The null sits one column after the first character of
	// the scalar or the alias name of the key, past any tag or anchor of
	// the key. The line and the column count from 1, as go-yaml counts
	// them.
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

	// In a flow collection, a tag at the end of the line of a "?" tags the
	// scalar of the key on a line below. A "!!merge" or "!" tag takes a
	// "<<" merge key there.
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
		"below a comment line in a flow sequence": {
			input: "[? !t\n # c\n a: c]\n",
			tag:   "!t",
			key:   "a",
			want:  "c",
		},
		"below a comment line without a value": {
			input: "[? !t\n # c\n a]\n",
			tag:   "!t",
			key:   "a",
			want:  "<null>",
		},
		"below a comment line in a flow mapping": {
			input: "{? !t\n # c\n a: c}\n",
			tag:   "!t",
			key:   "a",
			want:  "c",
		},
		"below a comment after the tag and a comment line": {
			input: "[? !t # c\n # d\n a]\n",
			tag:   "!t",
			key:   "a",
			want:  "<null>",
		},
		"below two comment lines with a secondary tag": {
			input: "[? !!str\n # c\n # d\n 1: b]\n",
			tag:   "!!str",
			key:   "1",
			want:  "b",
		},
		"with a merge tag in a flow mapping": {
			input: "{? !!merge\n << : x}\n",
			tag:   "!!merge",
			key:   "<<",
			want:  "x",
		},
		"with a merge tag above a merge key above its colon": {
			input: "{? !!merge\n <<\n : x}\n",
			tag:   "!!merge",
			key:   "<<",
			want:  "x",
		},
		"with a merge tag without a value": {
			input: "{? !!merge\n <<}\n",
			tag:   "!!merge",
			key:   "<<",
			want:  "<null>",
		},
		"with a merge tag in a flow sequence": {
			input: "[? !!merge\n << : x]\n",
			tag:   "!!merge",
			key:   "<<",
			want:  "x",
		},
		"with a merge tag below a comment line": {
			input: "{? !!merge\n # c\n <<\n : x}\n",
			tag:   "!!merge",
			key:   "<<",
			want:  "x",
		},
		"with a non-specific tag above a merge key": {
			input: "{? !\n << : x}\n",
			tag:   "!",
			key:   "<<",
			want:  "x",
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

func TestParse_TagAboveExplicitKeyRefused(t *testing.T) {
	t.Parallel()

	// YAML does not let an alias carry a tag. So in a flow collection, a
	// tag at the end of the line of a "?" refuses an alias on a line
	// below, also after comment lines. The refusal holds for every tag,
	// the merge tag, the collection tags, and verbatim tags included.
	// Go-yaml reads "[? !t\n *y]" with the tag on a null key and the alias
	// in the value of the pair.
	tcs := map[string]struct {
		input string
	}{
		"in a flow sequence": {
			input: "[? !t\n *y]\n",
		},
		"in a flow mapping": {
			input: "{? !t\n *y}\n",
		},
		"with a secondary tag": {
			input: "[? !!str\n *y]\n",
		},
		"with a merge tag": {
			input: "[? !!merge\n *y]\n",
		},
		"with a collection tag": {
			input: "{? !!map\n *y}\n",
		},
		"with a verbatim tag": {
			input: "[? !<tag:x>\n *y]\n",
		},
		"with a value": {
			input: "[&y a, ? !t\n *y: b]\n",
		},
		"with a comment after the tag": {
			input: "{a: &y b, ? !t # c\n *y}\n",
		},
		"below a comment line": {
			input: "[? !t\n # c\n *y]\n",
		},
		"in a flow sequence of a block mapping": {
			input: "k: [? !t\n    *y]\n",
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
				_, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), m)

				var syntaxErr *yaml.SyntaxError

				require.ErrorAs(t, err, &syntaxErr, mode)
				assert.Equal(t, "tag is not allowed in this context", syntaxErr.Message, mode)
			}
		})
	}
}

func TestParse_SecondTagInFlowRefused(t *testing.T) {
	t.Parallel()

	// YAML gives a node one tag at most. So in a flow collection, the copy
	// refuses a tag that follows a tag at the second tag. Comments and one
	// anchor can stand between the tags. Go-yaml reads "[? !t !u a]" and
	// "[!t\n !u a]", and it drops one of the tags. It refuses
	// "[? !t\n !u a]".
	tcs := map[string]struct {
		input string
		// The position of the error, as line:column.
		pos string
	}{
		"of an explicit key on the line below": {
			input: "[? !t\n !u a]\n",
			pos:   "2:2",
		},
		"of an explicit key below a comment line": {
			input: "[? !t\n # c\n !u a]\n",
			pos:   "3:2",
		},
		"of an explicit key on one line": {
			input: "[? !t !u a]\n",
			pos:   "1:7",
		},
		"of an explicit key in a flow mapping": {
			input: "{? !t\n !u a}\n",
			pos:   "2:2",
		},
		"of an explicit key before a colon": {
			input: "{? !t !u : b}\n",
			pos:   "1:7",
		},
		"of an explicit key above an alias": {
			input: "[? !t\n !u *y]\n",
			pos:   "2:2",
		},
		"of an entry on the line below": {
			input: "[!t\n !u a]\n",
			pos:   "2:2",
		},
		"of an entry after a comment": {
			input: "[!t # c\n !u a]\n",
			pos:   "2:2",
		},
		"of an entry on one line": {
			input: "[!t !u a]\n",
			pos:   "1:5",
		},
		"of an entry without content": {
			input: "[!t !u ]\n",
			pos:   "1:5",
		},
		"of a flow collection": {
			input: "[!t\n !u {a: b}]\n",
			pos:   "2:2",
		},
		"after a secondary tag": {
			input: "[!!str !u a]\n",
			pos:   "1:8",
		},
		"of an entry after an anchor": {
			input: "[!t &x !u a]\n",
			pos:   "1:8",
		},
		"of an entry below an anchor": {
			input: "[!t &x\n !u a]\n",
			pos:   "2:2",
		},
		"of a value of a flow mapping after an anchor": {
			input: "{a: !t &x !u b}\n",
			pos:   "1:11",
		},
		"of an implicit key of a flow mapping": {
			input: "{!t\n!u a: b}\n",
			pos:   "2:1",
		},
		"after an anchor of an implicit key of a flow mapping": {
			input: "{&x !t\n!u a: b}\n",
			pos:   "2:1",
		},
		"of a value in a flow mapping": {
			input: "{a: !t\n !u b}\n",
			pos:   "2:2",
		},
		"of a value below a comment line": {
			input: "{a: !t\n # c\n !u b}\n",
			pos:   "3:2",
		},
		"of a value in a flow sequence": {
			input: "[a: !t\n  !u b]\n",
			pos:   "2:3",
		},
		"in a flow sequence of a block mapping": {
			input: "k: [!t\n    !u a]\n",
			pos:   "2:5",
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
				_, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), m)

				var syntaxErr *yaml.SyntaxError

				require.ErrorAs(t, err, &syntaxErr, mode)
				assert.Equal(t, "tag is not allowed in this context", syntaxErr.Message, mode)

				p := syntaxErr.Token.Position
				assert.Equal(t, tc.pos, fmt.Sprintf("%d:%d", p.Line, p.Column), mode)
			}
		})
	}
}

func TestParse_SecondTagInBlockRefused(t *testing.T) {
	t.Parallel()

	// YAML gives a node one tag at most. So outside a flow collection, the
	// copy refuses a tag that follows a tag at the second tag. Comments
	// and one anchor can stand between the tags. Go-yaml reads "a:
	// !t\n  !u b" as the scalar b with both tags, and its decoder drops
	// one of them. It reads a tag right after a secondary tag on one line
	// the same way, as in "d: !!timestamp !!int 2001-12-14".
	tcs := map[string]struct {
		input string
		// The position of the error, as line:column.
		pos string
	}{
		"of a value on the line below": {
			input: "a: !t\n  !u b\n",
			pos:   "2:3",
		},
		"of a value below a comment line": {
			input: "a: !t\n  # c\n  !u b\n",
			pos:   "3:3",
		},
		"of a value on one line": {
			input: "a: !t !u b\n",
			pos:   "1:7",
		},
		"of a value without content": {
			input: "a: !t\n  !u\n",
			pos:   "2:3",
		},
		"of an anchored value": {
			input: "a: !t\n  !u &x b\n",
			pos:   "2:3",
		},
		"above an alias": {
			input: "a: !t\n  !u *x\n",
			pos:   "2:3",
		},
		"of a quoted value": {
			input: "a: !t\n  !u 'b'\n",
			pos:   "2:3",
		},
		"of a block scalar": {
			input: "a: !t\n  !u |\n  b\n",
			pos:   "2:3",
		},
		"of a flow sequence": {
			input: "a: !t\n  !u [b]\n",
			pos:   "2:3",
		},
		"of a flow mapping": {
			input: "a: !t\n  !u {b: c}\n",
			pos:   "2:3",
		},
		"of a block mapping on a line of its own": {
			input: "a: !t\n  !u\n  b: c\n",
			pos:   "2:3",
		},
		"of a block sequence": {
			input: "a: !t\n  !u\n  - b\n",
			pos:   "2:3",
		},
		"after a secondary tag": {
			input: "a: !!str\n  !u b\n",
			pos:   "2:3",
		},
		"of a value on one line after a secondary tag": {
			input: "d: !!timestamp !!int 2001-12-14\n",
			pos:   "1:16",
		},
		"of a value on one line after a secondary tag before a local tag": {
			input: "d: !!str !u a\n",
			pos:   "1:10",
		},
		"of an entry of a block sequence after a secondary tag": {
			input: "- !!str !!int 1\n",
			pos:   "1:9",
		},
		"of a document after a secondary tag": {
			input: "!!str !!int 1\n",
			pos:   "1:7",
		},
		"of an explicit key after a secondary tag": {
			input: "? !!str !!int 1\n",
			pos:   "1:9",
		},
		"of an entry of a block sequence": {
			input: "- !t\n  !u b\n",
			pos:   "2:3",
		},
		"of an explicit key": {
			input: "? !t\n  !u b\n",
			pos:   "2:3",
		},
		"of a document": {
			input: "!t\n!u a\n",
			pos:   "2:1",
		},
		"of a document after its separator": {
			input: "--- !t\n!u a\n",
			pos:   "2:1",
		},
		"of a key on one line": {
			input: "!t !u a: b\n",
			pos:   "1:4",
		},
		"of a block mapping of a document": {
			input: "!t\n!u\na: b\n",
			pos:   "2:1",
		},
		"of an explicit key on one line": {
			input: "? !t !u a\n",
			pos:   "1:6",
		},
		"of a value after an anchor on the line below": {
			input: "a: !t\n  &x !u b\n",
			pos:   "2:6",
		},
		"of a value below an anchor": {
			input: "a: !t &x\n  !u b\n",
			pos:   "2:3",
		},
		"of a value below an anchor and a comment line": {
			input: "a: !t &x\n  # c\n  !u b\n",
			pos:   "3:3",
		},
		"of a value after an anchor on one line": {
			input: "a: !t &x !u b\n",
			pos:   "1:10",
		},
		"of an entry of a block sequence below an anchor": {
			input: "- !t &x\n  !u b\n",
			pos:   "2:3",
		},
		"of a document below an anchor": {
			input: "!t &x\n!u a\n",
			pos:   "2:1",
		},
		"of an explicit key after an anchor on one line": {
			input: "? !t &x !u a\n",
			pos:   "1:9",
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
				_, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), m)

				var syntaxErr *yaml.SyntaxError

				require.ErrorAs(t, err, &syntaxErr, mode)
				assert.Equal(t, "tag is not allowed in this context", syntaxErr.Message, mode)

				p := syntaxErr.Token.Position
				assert.Equal(t, tc.pos, fmt.Sprintf("%d:%d", p.Line, p.Column), mode)
			}
		})
	}
}

func TestParse_TagAboveTaggedBlockKey(t *testing.T) {
	t.Parallel()

	// Outside a flow collection, a tag on a line of its own can tag a
	// block mapping whose first key has a tag of its own. So the copy
	// reads a second tag on a later line, before the ":" of a pair on that
	// line.
	tcs := map[string]struct {
		input string
		want  string
	}{
		"of a document": {
			input: "!t\n!u a: b\n",
			want:  "!t\n!u a: b",
		},
		"of a document after its separator": {
			input: "--- !t\n!u a: b\n",
			want:  "---\n!t\n!u a: b",
		},
		"of a value": {
			input: "a: !t\n  !u b: c\n",
			want:  "a: !t\n  !u b: c",
		},
		"with an anchor on the key": {
			input: "a: !t\n  !u &x b: c\n",
			want:  "a: !t\n  !u &x b: c",
		},
		"with a quoted key": {
			input: "a: !t\n  !u 'b': c\n",
			want:  "a: !t\n  !u 'b': c",
		},
		"with secondary tags": {
			input: "a: !!map\n  !!str b: c\n",
			want:  "a: !!map\n  !!str b: c",
		},
		"of an entry of a block sequence": {
			input: "- !t\n  !u b: c\n",
			want:  "- !t\n    !u b: c",
		},
		"of a value without content above a tagged key": {
			input: "a: !t\n!u b: c\n",
			want:  "a: !t \n!u b: c",
		},
		"with an anchor on the mapping": {
			input: "a: !t &x\n  !u b: c\n",
			want:  "a: !t &x\n  !u b: c",
		},
		"with an anchor before the tag of the key": {
			input: "a: !t\n  &x !u b: c\n",
			want:  "a: !t\n  &x !u b: c",
		},
		"of a document with an anchor on the mapping": {
			input: "!t &x\n!u a: b\n",
			want:  "!t &x\n!u a: b",
		},
	}

	readings := map[string]func(src string) (*ast.File, error){
		"bytes": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), 0)
		},
		"scanner tokens": func(src string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), 0)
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
				assert.Equal(t, tc.want, f.Docs[0].String(), reading)
			}
		})
	}
}

func TestParse_TagOfExplicitKeyInBlockMapping(t *testing.T) {
	t.Parallel()

	// A tag at the end of the line of a "?" in a block mapping tags a null
	// key, as in go-yaml. It does so when no node stands right of the "?"
	// on a later line and no "-" follows at the column of the "?". It does
	// not take the key of the next pair.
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

func TestParse_PropertiesAboveBlockExplicitKey(t *testing.T) {
	t.Parallel()

	// In a block mapping, the tag and the anchor of an explicit key on the
	// line of the "?" belong to the node below them, when that node stands
	// right of the "?". The properties can also stand on lines below the
	// "?", and comment lines can stand between them and the node. Go-yaml
	// refuses most of these texts. It reads the others with the tag on a
	// null key and the node in the value of the pair. YAML does not let an
	// alias carry a tag, so the copy refuses a tag above an alias.
	tcs := map[string]struct {
		input string
		// The text of the document, when the input parses.
		want string
		// The text of the document in the named readings, where it differs
		// from want.
		readingWant map[string]string
		// The message and the position of the error, when the input does
		// not parse.
		msg  string
		line int
		col  int
		// The text of the document in go-yaml's reading, when go-yaml
		// accepts the input.
		upstream string
	}{
		"tag above a scalar": {
			input: "? !t\n  a\n: c\n",
			want:  "? !t a: c",
		},
		"anchor and tag above a scalar": {
			input: "? &x !t\n  a\n: c\n",
			want:  "? &x !t a: c",
		},
		"anchor and tag above a scalar without a colon": {
			input: "? &x !t\n  a\n",
			want:  "? &x !t a:",
		},
		"anchor above a tag line above a scalar": {
			input: "? &x\n  !t\n  a\n: c\n",
			want:  "? &x !t a: c",
		},
		"anchor above a tag line above a scalar without a colon": {
			input: "? &x\n  !t\n  a\n",
			want:  "? &x !t a:",
		},
		"tag above an anchor line above a scalar": {
			input: "? !t\n  &x\n  a\n: c\n",
			want:  "? !t &x a: c",
		},
		"tag above a comment line above a scalar": {
			input: "? !t\n  # c\n  a\n: c\n",
			want:  "? !t a: c",
			readingWant: map[string]string{
				"bytes with comments":          "? !t a # c: c",
				"scanner tokens with comments": "? !t a # c: c",
			},
		},
		"comment line above a tag line above a scalar": {
			input: "?\n  # c\n  !t\n  a\n: b\n",
			want:  "? !t a: b",
		},
		"comment line above a tag line above a scalar without a colon": {
			input: "?\n  # c\n  !t\n  a\n",
			want:  "? !t a:",
		},
		"comment line above an anchor line and a tag line above a scalar": {
			input: "?\n  # c\n  &x\n  !t\n  a\n: b\n",
			want:  "? &x !t a: b",
		},
		"tag above a scalar in the value of a key": {
			input: "x:\n  ? !t\n    a\n  : c\n",
			want:  "x:\n  ? !t a: c",
		},
		"tag above a scalar in a sequence entry": {
			input: "- ? !t\n    a\n  : c\n",
			want:  "- ? !t a: c",
		},
		"secondary tag above a block sequence": {
			input: "? !!seq\n  - a\n: c\n",
			want:  "? !!seq\n  - a: c",
		},
		"anchor above a block sequence": {
			input: "? &x\n  - a\n: c\n",
			want:  "? &x\n  - a: c",
		},
		"anchor above a compact mapping without a colon": {
			input: "? &x\n  a: b\n",
			want:  "? &x\n  a: b:",
		},
		"anchor and tag above a compact mapping without a colon": {
			input: "? &x !t\n  a: b\n",
			want:  "? &x !t\n  a: b:",
		},
		"tag above a scalar that spans lines": {
			input: "? !t\n  a\n  b\n: c\n",
			want:  "? !t a b: c",
		},
		"tag above a scalar without a colon": {
			input:    "? !t\n  a\n",
			want:     "? !t a:",
			upstream: "? !t : a",
		},
		"tag above an integer without a colon": {
			input:    "? !t\n  1\n",
			want:     "? !t 1:",
			upstream: "? !t : 1",
		},
		"tag and anchor above a scalar without a colon": {
			input:    "? !t &x\n  a\n",
			want:     "? !t &x a:",
			upstream: "? !t : &x a",
		},
		"string tag above a scalar without a colon": {
			input:    "? !!str\n  a\n",
			want:     "? !!str a:",
			upstream: "? !!str : a",
		},
		"string tag and anchor above a scalar without a colon": {
			input:    "? !!str &x\n  a\n",
			want:     "? !!str &x a:",
			upstream: "? !!str : &x a",
		},
		"string tag above a comment line above a scalar without a colon": {
			input: "? !!str\n  # c\n  a\n",
			want:  "? !!str a:",
			readingWant: map[string]string{
				"bytes with comments":          "? !!str a # c:",
				"scanner tokens with comments": "? !!str a # c:",
			},
			upstream: "? !!str : a",
		},
		"tag above a double-quoted scalar without a colon": {
			input:    "? !t\n  \"a\"\n",
			want:     "? !t \"a\":",
			upstream: "? !t : \"a\"",
		},
		"tag above a double-quoted scalar": {
			input:    "? !t\n  \"a\"\n: c\n",
			want:     "? !t \"a\": c",
			upstream: "? !t :\n  \"a\": c",
		},
		"tag above a single-quoted scalar": {
			input:    "? !t\n  'a'\n: c\n",
			want:     "? !t 'a': c",
			upstream: "? !t :\n  'a': c",
		},
		"tag above an anchored scalar": {
			input:    "? !t\n  &x a\n: c\n",
			want:     "? !t &x a: c",
			upstream: "? !t :\n  &x a: c",
		},
		"string tag above an integer": {
			input:    "? !!str\n  1\n: c\n",
			want:     "? !!str 1: c",
			upstream: "? !!str :\n  1: c",
		},
		"integer tag above an integer": {
			input:    "? !!int\n  1\n: c\n",
			want:     "? !!int 1: c",
			upstream: "? !!int :\n  1: c",
		},
		"tag above a scalar with a line comment": {
			input: "? !t\n  a # c\n: c\n",
			want:  "? !t a: c",
			readingWant: map[string]string{
				"bytes with comments":          "? !t a # c: c",
				"scanner tokens with comments": "? !t a # c: c",
			},
			upstream: "? !t :\n  a: c",
		},
		"tag with a line comment above an integer": {
			input:    "? !t # m\n  1\n: v\n",
			want:     "? !t 1: v",
			upstream: "? !t :\n  1: v",
		},
		"tag above a literal scalar without a colon": {
			input:    "? !t\n  |\n  a\n",
			want:     "? !t |\n  a:",
			upstream: "? !t : |\n  a",
		},
		"tag above a literal scalar": {
			input:    "? !t\n  |\n   k\n: v\n",
			want:     "? !t |\n   k: v",
			upstream: "? !t :\n  |\n   k: v",
		},
		"string tag above a literal scalar": {
			input:    "? !!str\n  |\n   k\n: v\n",
			want:     "? !!str |\n   k: v",
			upstream: "? !!str :\n  |\n   k: v",
		},
		"tag above a block sequence without a colon": {
			input:    "? !t\n  - a\n",
			want:     "? !t\n  - a:",
			upstream: "? !t :\n  - a",
		},
		"tag above a compact mapping without a colon": {
			input:    "? !t\n  a: b\n",
			want:     "? !t\n  a: b:",
			upstream: "? !t :\n  a: b",
		},
		"tag and anchor above a compact mapping without a colon": {
			input:    "? !t &x\n  a: b\n",
			want:     "? !t &x\n  a: b:",
			upstream: "? !t : &x\n  a: b",
		},
		"tag above an anchor line above a flow sequence without a colon": {
			input:    "? !t\n  &x\n  [a]\n",
			want:     "? !t &x [a]:",
			upstream: "? !t : &x [a]",
		},
		"tag above an anchor line above a block sequence without a colon": {
			input:    "? !t\n  &x\n  - a\n",
			want:     "? !t &x\n  - a:",
			upstream: "? !t : &x\n  - a",
		},
		"tag above an anchor line above a compact mapping without a colon": {
			input:    "? !t\n  &x\n  a: b\n",
			want:     "? !t &x\n  a: b:",
			upstream: "? !t : &x\n  a: b",
		},
		"tag above a scalar that spans lines without a colon": {
			input:    "? !t\n  a\n  b\n",
			want:     "? !t a b:",
			upstream: "? !t : a b",
		},
		"tag above a blank line above a scalar": {
			input: "? !t\n\n  a\n: c\n",
			want:  "? !t a: c",
		},
		"anchor above a compact mapping": {
			input: "? &x\n  a: b\n: c\n",
			want:  "? &x\n  a: b: c",
		},
		"tag above an anchor line above a block sequence": {
			input: "? !t\n  &x\n  - a\n: c\n",
			want:  "? !t &x\n  - a: c",
		},
		"tag below the indicator above a scalar": {
			input: "? \n  !t\n  a\n: c\n",
			want:  "? !t a: c",
		},
		"tag and anchor above a scalar with a value": {
			input: "? !t &x\n  a\n: 1\n",
			want:  "? !t &x a: 1",
		},
		"anchor above a comment line above a compact mapping": {
			input: "? &x\n  # c\n  a: 1\n",
			want:  "? &x\n  a: 1:",
			readingWant: map[string]string{
				"bytes with comments":          "? &x\n  # c\n  a: 1:",
				"scanner tokens with comments": "? &x\n  # c\n  a: 1:",
			},
		},
		"anchor above a compact mapping with a value": {
			input: "? &x\n  a: 1\n",
			want:  "? &x\n  a: 1:",
		},
		"anchor above a compact mapping with a tagged key": {
			input: "? &x\n  !!str a: 1\n",
			want:  "? &x\n  !!str a: 1:",
		},
		"tag and anchor above a compact mapping with an anchored key": {
			input: "? !t &x\n  &y a: b\n: c\n",
			want:  "? !t &x\n  &y a: b: c",
		},
		"tag and anchor above a compact mapping with an alias key": {
			input: "m: &m x\n? !t &x\n  *m : b\n: c\n",
			want:  "m: &m x\n? !t &x\n  *m: b: c",
		},
		"tag and anchor above a compact mapping with an anchored and tagged key": {
			input: "? !t &x\n  &y !u a: b\n: c\n",
			want:  "? !t &x\n  &y !u a: b: c",
		},
		"tag above an alias": {
			input:    "? !t\n  *y\n",
			msg:      "tag is not allowed in this context",
			line:     1,
			col:      3,
			upstream: "? !t : *y",
		},
		"tag above an alias after its anchor": {
			input:    "m: &m x\n? !t\n  *m\n",
			msg:      "tag is not allowed in this context",
			line:     2,
			col:      3,
			upstream: "m: &m x\n? !t : *m",
		},
	}

	readings := map[string]func(src string) (*ast.File, error){
		"bytes": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), 0)
		},
		"bytes with comments": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
		},
		"scanner tokens": func(src string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), 0)
		},
		"scanner tokens with comments": func(src string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			upstream, err := parser.ParseBytes([]byte(tc.input), 0)
			if tc.upstream == "" {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				require.Len(t, upstream.Docs, 1)
				assert.Equal(t, tc.upstream, upstream.Docs[0].String())
			}

			for reading, parse := range readings {
				f, err := parse(tc.input)

				if tc.msg != "" {
					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, reading)
					assert.Equal(t, tc.msg, syntaxErr.Message, reading)
					assert.Equal(t, tc.line, syntaxErr.Token.Position.Line, reading)
					assert.Equal(t, tc.col, syntaxErr.Token.Position.Column, reading)

					continue
				}

				want := tc.want
				if rw, ok := tc.readingWant[reading]; ok {
					want = rw
				}

				require.NoError(t, err, reading)
				require.Len(t, f.Docs, 1, reading)
				assert.Equal(t, want, f.Docs[0].String(), reading)
			}
		})
	}
}

func TestParse_PropertiesAboveFlowCollectionKeyOfCompactMapping(t *testing.T) {
	t.Parallel()

	// In a block mapping, the tags and the anchors of an explicit key can
	// stand on the line of the "?", or on lines below it. They belong to
	// the compact mapping below them when its first key is a flow
	// collection. Properties on the line of the collection belong to the
	// collection. Go-yaml refuses each text. Go-yaml's ast package prints
	// the ":" of an explicit key on the last line of its node, so want
	// holds that text.
	tcs := map[string]struct {
		input string
		// The text of the document.
		want string
		// The text of the document in the named readings, where it differs
		// from want.
		readingWant map[string]string
	}{
		"tag": {
			input: "? !t\n  [a]: b\n: c\n",
			want:  "? !t\n  ? [a]: b: c",
		},
		"anchor": {
			input: "? &x\n  [a]: b\n: c\n",
			want:  "? &x\n  ? [a]: b: c",
		},
		"tag without a colon": {
			input: "? !t\n  [a]: b\n",
			want:  "? !t\n  ? [a]: b:",
		},
		"tag above a flow mapping key without a colon": {
			input: "? !t\n  {a: b}: c\n",
			want:  "? !t\n  ? {a: b}: c:",
		},
		"secondary map tag": {
			input: "? !!map\n  [a]: b\n: c\n",
			want:  "? !!map\n  ? [a]: b: c",
		},
		"tag and anchor": {
			input: "? !t &x\n  [a]: b\n: c\n",
			want:  "? !t &x\n  ? [a]: b: c",
		},
		"tag above an anchor line": {
			input: "? !t\n  &x\n  [a]: b\n: c\n",
			want:  "? !t &x\n  ? [a]: b: c",
		},
		"tag below the indicator": {
			input: "? \n  !t\n  [a]: b\n: c\n",
			want:  "? !t\n  ? [a]: b: c",
		},
		"anchor below the indicator": {
			input: "? \n  &x\n  [a]: b\n: c\n",
			want:  "? &x\n  ? [a]: b: c",
		},
		"tag above an anchor on the line of the collection": {
			input: "? !t\n  &x [a]: b\n: c\n",
			want:  "? !t\n  ? &x [a]: b: c",
		},
		"tag and anchor above a second anchor on a flow sequence": {
			input: "? !t &x\n  &y [a]: b\n: c\n",
			want:  "? !t &x\n  ? &y [a]: b: c",
		},
		"tag and anchor above a second anchor on a flow mapping": {
			input: "? !t &x\n  &y {a: 1}: b\n: c\n",
			want:  "? !t &x\n  ? &y {a: 1}: b: c",
		},
		"tag above a comment line": {
			input: "? !t\n  # c\n  [a]: b\n: c\n",
			want:  "? !t\n  ? [a]: b: c",
			readingWant: map[string]string{
				"bytes with comments":          "? !t\n  # c\n  ? [a]: b: c",
				"scanner tokens with comments": "? !t\n  # c\n  ? [a]: b: c",
			},
		},
		"in the value of a key": {
			input: "x:\n  ? !t\n    [a]: b\n  : c\n",
			want:  "x:\n  ? !t\n    ? [a]: b: c",
		},
		"in a sequence entry": {
			input: "- ? !t\n    [a]: b\n  : c\n",
			want:  "- ? !t\n    ? [a]: b: c",
		},
		"with an empty value above a second pair": {
			input: "? !t\n  [a]:\n  b: c\n: d\n",
			want:  "? !t\n  ? [a]:\n  b: c: d",
		},
		"with a second pair with an empty key": {
			input: "? !t\n  [a]: b\n  : c\n",
			want:  "? !t\n  ? [a]: b\n  : c:",
		},
		"with a second pair": {
			input: "? !t\n  [a]: b\n  c: d\n: e\n",
			want:  "? !t\n  ? [a]: b\n  c: d: e",
		},
	}

	readings := map[string]struct {
		parse func(src string) (*ast.File, error)
	}{
		"bytes": {
			parse: func(src string) (*ast.File, error) { return yamlparse.ParseBytes([]byte(src), 0) },
		},
		"bytes with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
			},
		},
		"scanner tokens": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), 0)
			},
		},
		"scanner tokens with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Go-yaml refuses each input.
			_, err := parser.ParseBytes([]byte(tc.input), 0)
			require.Error(t, err)

			for reading, r := range readings {
				f, err := r.parse(tc.input)

				want := tc.want
				if rw, ok := tc.readingWant[reading]; ok {
					want = rw
				}

				require.NoError(t, err, reading)
				require.Len(t, f.Docs, 1, reading)
				assert.Equal(t, want, f.Docs[0].String(), reading)
			}
		})
	}
}

func TestParse_PropertiesAboveFlowCollectionKeyOfCompactMappingNodes(t *testing.T) {
	t.Parallel()

	// The tag above the line of the collection tags the compact mapping,
	// and the anchor on that line anchors the collection.
	f, err := yamlparse.Parse(yamlscan.Tokenize("? !t\n  &x [a]: b\n: c\n"), 0)
	require.NoError(t, err)
	require.Len(t, f.Docs, 1)
	assert.Equal(t, []string{
		"Document :",
		"Mapping :",
		"MappingValue :",
		"MappingKey ?",
		"Tag !t",
		"Mapping :",
		"MappingValue :",
		"MappingKey ?",
		"Anchor &",
		"String x",
		"Sequence [",
		"String a",
		"String b",
		"String c",
	}, nodesOf(f))
}

func TestParse_PropertiesAboveCommentLineInEachMode(t *testing.T) {
	t.Parallel()

	// A comment line between the tag or the anchor of an explicit key and
	// the key scalar gives the same tree, or the same error, in each parse
	// mode. The parse without comments drops the comment tokens before it
	// groups the tokens. The parse with comments gives the comment lines
	// to the scalar as its head comment.
	tcs := map[string]struct {
		input string
		// The nodes that hold a comment in the parse with comments, as
		// commentedNodes lists them, when the test checks them.
		comments []string
	}{
		"tag above a comment line and a key in a flow sequence": {
			input:    "[? !t\n # c\n a: b]\n",
			comments: []string{"String a: # c"},
		},
		"anchor above a comment line and a key in a flow sequence": {
			input:    "[? &x\n # c\n a]\n",
			comments: []string{"String a: # c"},
		},
		"anchor of an implicit key above a comment line": {
			input:    "{&x\n # c\n a: b}\n",
			comments: []string{"String a: # c"},
		},
		"tag of an implicit key above a comment line": {
			input:    "{!t\n # c\n a: b}\n",
			comments: []string{"String a: # c"},
		},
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
		"with an anchor in a flow mapping": {
			input: "{? &x\n # c\n a: b}\n",
		},
		"with an anchor in a block mapping": {
			input: "? &x\n  # c\n  a\n: 1\n",
		},
		"with an anchor above a tag line": {
			input: "[? &x\n # c\n !t\n # d\n a]\n",
		},
		"with an anchor and a tag": {
			input: "[? &x !t\n # c\n a]\n",
		},
		"with an anchor above a second anchor": {
			input: "[? &x\n # c\n &y a]\n",
		},
		"with a tag above a comment line and an anchor line": {
			input: "[? !t\n # c\n &x\n a: b]\n",
		},
		"with comment lines on each side of an anchor line below a tag": {
			input: "[? !t\n # c\n &x\n # d\n a]\n",
		},
		"with a tag in a flow mapping above a comment line and an anchor line": {
			input: "{? !t\n # c\n &x\n a: b}\n",
		},
		"with a comment line above a tag line in a flow sequence": {
			input: "[?\n # c\n !t\n a]\n",
		},
		"with a comment line above a tag line in a flow mapping": {
			input: "{?\n # c\n !t\n a: b}\n",
		},
		"with a comment line above an anchor line and a tag line in a flow mapping": {
			input: "{?\n # c\n &x\n !t\n a: b}\n",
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

			if tc.comments != nil {
				assert.Equal(t, tc.comments, commentedNodes(comments))
			}
		})
	}
}

func TestParse_ValueLeftOfKeyInFlowSequence(t *testing.T) {
	t.Parallel()

	// The column of a value in a flow collection does not matter. So the
	// value of a pair in a flow sequence belongs to its key also when the
	// value starts at or left of the column of the key, on a lower line.
	// The column of the key of an explicit key is the column of its "?".
	tcs := map[string]struct {
		input string
		// The nodes of the key of the pair, without the "?" of an explicit
		// key, as nodeTexts lists them.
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
		"tag without a value left of the key": {
			input: "[a:\n!t ]\n",
			key:   []string{"String a"},
			value: []string{"Tag !t", "Null null"},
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
			msg:   `mapping key "null" already defined at [1:2]`,
		},
	}

	readings := map[string]func(src string) (*ast.File, error){
		"bytes": func(src string) (*ast.File, error) {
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

	// The null of a key without a node sits one column after its "?". The
	// null of an empty value sits one column after the ":" of the pair, or
	// after the null of the key when the pair does not have a ":". The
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
		"before a line break": {
			input: "[?\n]\n",
			want:  []string{"1:3", "1:4"},
		},
		"before a line break and a colon": {
			input: "{?\n: b}\n",
			want:  []string{"1:3"},
		},
		"in a block mapping": {
			input: "? \n",
			want:  []string{"1:2", "1:3"},
		},
		"before a colon in a block mapping": {
			input: "? \n: b\n",
			want:  []string{"1:2"},
		},
		"before a line break in a nested block mapping": {
			input: "a:\n  ?\n  : b\n",
			want:  []string{"2:4"},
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

func TestParse_ExplicitKeyWithoutNodeInBlockMapping(t *testing.T) {
	t.Parallel()

	// A "?" in a block mapping starts an explicit key without a node,
	// which takes a null, when only comments follow it. It does so too
	// when its next token stands on a later line at or left of its column.
	tcs := map[string]struct {
		input string
		// The text of the file, when the input parses.
		want string
		// The message of the error, when the input does not parse.
		msg string
	}{
		"before a line break": {
			input: "? \n",
			want:  "? :\n",
		},
		"at the end of the text": {
			input: "? ",
			want:  "? :\n",
		},
		"before a comment": {
			input: "? # c\n",
			want:  "? :\n",
		},
		"with a value": {
			input: "? \n: b\n",
			want:  "? : b\n",
		},
		"with a comment and a value": {
			input: "? # c\n: b\n",
			want:  "? : b\n",
		},
		"with a value and a later key": {
			input: "? \n: b\nc: d\n",
			want:  "? : b\nc: d\n",
		},
		"above a key": {
			input: "? \nb: c\n",
			want:  "? :\nb: c\n",
		},
		"above an anchored key": {
			input: "? \n&x b: c\n",
			want:  "? :\n&x b: c\n",
		},
		"after a key": {
			input: "a: 1\n? \n",
			want:  "a: 1\n? :\n",
		},
		"in a nested mapping": {
			input: "a:\n  ? \n  : b\n",
			want:  "a:\n  ? : b\n",
		},
		"in a nested mapping above a key of the parent": {
			input: "a:\n  ? \nb: c\n",
			want:  "a:\n  ? :\nb: c\n",
		},
		"in a block sequence": {
			input: "- ? \n- b\n",
			want:  "- ? :\n- b\n",
		},
		"in a block sequence with a value": {
			input: "- ? \n  : b\n",
			want:  "- ? : b\n",
		},
		"before a document header": {
			input: "? \n---\na\n",
			want:  "? :\n---\na\n",
		},
		"before a document end": {
			input: "? \n...\n",
			want:  "? :\n...\n",
		},
		"twice": {
			input: "? \n? \n",
			msg:   `mapping key "null" already defined at [1:1]`,
		},
		// As in go-yaml, no key starts on the line of a document header.
		"on the line of a document header": {
			input: "--- ? \n",
			msg:   "value cannot be placed after document separator",
		},
		"on the line of a document header without a space": {
			input: "--- ?\n",
			msg:   "value cannot be placed after document separator",
		},
		"before a line break without a space": {
			input: "?\n",
			want:  "? :\n",
		},
		"at the end of the text without a space": {
			input: "?",
			want:  "? :\n",
		},
		"before a line break without a space with a value": {
			input: "?\n: b\n",
			want:  "? : b\n",
		},
		"before a line break without a space in a nested mapping": {
			input: "a:\n  ?\n  : b\n",
			want:  "a:\n  ? : b\n",
		},
		// Control: a node right of the "?" on a later line is the node of
		// the key, as in go-yaml.
		"above its node": {
			input: "? \n  a\n: b\n",
			want:  "? a: b\n",
		},
		// Control: a "-" at the column of the "?" starts a block sequence,
		// and the copy reads the sequence as the node of the key.
		"above a block sequence at its column": {
			input: "? \n- a\n: b\n",
			want:  "? - a: b\n",
		},
		// No key starts on the line of an anchor or a tag, because a block
		// mapping cannot start on the line of the properties of its node.
		"after a tag": {
			input: "!t ? \n",
			msg:   "mapping keys are not allowed after tag on the same line",
		},
		"after a tag above a value": {
			input: "!t ? \n: b\n",
			msg:   "mapping keys are not allowed after tag on the same line",
		},
		"after a tag in a block sequence above a value": {
			input: "- !t ? \n: b\n",
			msg:   "mapping keys are not allowed after tag on the same line",
		},
		"after an anchor above a value": {
			input: "&x ? \n: b\n",
			msg:   "mapping keys are not allowed after anchor on the same line",
		},
		// Control: as in go-yaml, no key starts after the ":" of a pair on
		// its line.
		"as a value": {
			input: "a: ? \n",
			msg:   "mapping value is not allowed in this context",
		},
	}

	readings := map[string]struct {
		parse func(src string) (*ast.File, error)
		// The parse keeps the comments.
		comments bool
	}{
		"bytes": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.ParseBytes([]byte(src), 0)
			},
		},
		"scanner tokens": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), 0)
			},
		},
		"scanner tokens with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
			},
			comments: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for reading, r := range readings {
				f, err := r.parse(tc.input)

				if tc.msg != "" {
					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, reading)
					assert.Equal(t, tc.msg, syntaxErr.Message, reading)

					continue
				}

				require.NoError(t, err, reading)

				if !r.comments {
					assert.Equal(t, tc.want, f.String(), reading)

					continue
				}

				// The parse with comments keeps them in the text, so it
				// must find the nodes of the parse without them.
				plain, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), 0)
				require.NoError(t, err, reading)
				assert.Equal(t, nodesOf(plain), nodesOf(f), reading)
			}
		})
	}
}

func TestParse_KeyIndicatorBeforeFlowIndicatorRefused(t *testing.T) {
	t.Parallel()

	// Inside a flow collection, YAML refuses a "?" right before a ",", a
	// "]", or a "}". The "?" of an explicit key needs white space or a
	// line break after it, and a plain scalar cannot start with a "?" that
	// a flow indicator follows. Go-yaml reads "[?]" as ["?"] and "{x: ?}"
	// as {x: "?"}.
	tcs := map[string]struct {
		input string
		// The position of the error, as line:column.
		pos string
	}{
		"alone in a flow sequence": {
			input: "[?]\n",
			pos:   "1:2",
		},
		"after an entry of a flow sequence": {
			input: "[a, ?]\n",
			pos:   "1:5",
		},
		"alone in a flow mapping": {
			input: "{?}\n",
			pos:   "1:2",
		},
		"before a comma in a flow mapping": {
			input: "{?, y: c}\n",
			pos:   "1:2",
		},
		"as a value of a flow mapping": {
			input: "{x: ?}\n",
			pos:   "1:5",
		},
		"as a value before a comma": {
			input: "{x: ?, y: c}\n",
			pos:   "1:5",
		},
		"after an anchor": {
			input: "[&a ?]\n",
			pos:   "1:5",
		},
		"after a tag of a value": {
			input: "{x: !t ?}\n",
			pos:   "1:8",
		},
		"after an anchor of a value": {
			input: "{x: &a ?, y: c}\n",
			pos:   "1:8",
		},
		"in a nested flow sequence": {
			input: "[[?]]\n",
			pos:   "1:3",
		},
		"in a nested flow mapping": {
			input: "{a: {?}}\n",
			pos:   "1:6",
		},
		"in a flow sequence of a block sequence": {
			input: "- [?]\n",
			pos:   "1:4",
		},
		"as the node of an explicit key": {
			input: "{? ?}\n",
			pos:   "1:4",
		},
		"after a tag before a comma": {
			input: "[!t ?, b]\n",
			pos:   "1:5",
		},
		"on the line below a tag": {
			input: "[!t\n ?]\n",
			pos:   "2:2",
		},
		"after a double-quoted scalar": {
			input: "[\"a\" ?]\n",
			pos:   "1:6",
		},
		"after an alias": {
			input: "[*x ?]\n",
			pos:   "1:5",
		},
		"below a comment": {
			input: "[a #c\n ?]\n",
			pos:   "2:2",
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
				_, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), m)

				var syntaxErr *yaml.SyntaxError

				require.ErrorAs(t, err, &syntaxErr, mode)
				assert.Equal(t, `a "?" in a flow collection cannot stand right before ",", "]", or "}"`,
					syntaxErr.Message, mode)

				p := syntaxErr.Token.Position
				assert.Equal(t, tc.pos, fmt.Sprintf("%d:%d", p.Line, p.Column), mode)
			}
		})
	}
}

func TestParse_ExplicitKeyNodeSpanningLinesBeforeColon(t *testing.T) {
	t.Parallel()

	// In a block mapping, a ":" on the last line of the node of an
	// explicit key that spans lines starts an implicit key inside the
	// node. YAML limits an implicit key to one line, so the parse refuses
	// the text at the first token of the content of the node.
	tcs := map[string]struct {
		input string
		// The text of the file, when the input parses.
		want string
		// The message of the error, when the input does not parse.
		msg string
		// The position of the error as line:column.
		pos string
	}{
		"plain": {
			input: "? a\n  b: 1\n",
			msg:   "unexpected key name",
			pos:   "1:3",
		},
		"plain with a tab": {
			input: "? a\n \tb: 1\n",
			msg:   "unexpected key name",
			pos:   "1:3",
		},
		"plain on three lines": {
			input: "? a\n  b\n  c: 1\n",
			msg:   "unexpected key name",
			pos:   "1:3",
		},
		"single quoted": {
			input: "? 'a\n  b': 1\n",
			msg:   "unexpected key name",
			pos:   "1:3",
		},
		"double quoted": {
			input: "? \"a\n  b\": 1\n",
			msg:   "unexpected key name",
			pos:   "1:3",
		},
		"anchored": {
			input: "? &x a\n  b: 1\n",
			msg:   "unexpected key name",
			pos:   "1:6",
		},
		"tagged": {
			input: "? !t a\n  b: 1\n",
			msg:   "unexpected key name",
			pos:   "1:6",
		},
		"below the ?": {
			input: "?\n  a\n  b: 1\n",
			msg:   "unexpected key name",
			pos:   "2:3",
		},
		"in a block sequence": {
			input: "- ? a\n    b: 1\n",
			msg:   "unexpected key name",
			pos:   "1:5",
		},
		"in a nested mapping": {
			input: "x:\n  ? a\n    b: 1\n",
			msg:   "unexpected key name",
			pos:   "2:5",
		},
		// Control: a ":" on a later line than the end of the node takes
		// the value of the key.
		"with the colon on a later line": {
			input: "? a\n  b\n: 1\n",
			want:  "? a b: 1\n",
		},
		"with a comment and the colon on a later line": {
			input: "? a\n  b # c\n: 1\n",
			want:  "? a b: 1\n",
		},
		// Control: the explicit key of a flow collection can span lines
		// before its ":".
		"in a flow mapping": {
			input: "{? a\n b: 1}\n",
			want:  "{? a b: 1}\n",
		},
		"in a flow sequence": {
			input: "[? a\n b: 1]\n",
			want:  "[ ? a b: 1]\n",
		},
	}

	readings := map[string]struct {
		parse func(src string) (*ast.File, error)
		// The parse keeps the comments.
		comments bool
	}{
		"bytes": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.ParseBytes([]byte(src), 0)
			},
		},
		"scanner tokens": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), 0)
			},
		},
		"scanner tokens with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
			},
			comments: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for reading, r := range readings {
				f, err := r.parse(tc.input)

				if tc.msg != "" {
					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, reading)
					assert.Equal(t, tc.msg, syntaxErr.Message, reading)

					p := syntaxErr.Token.Position
					assert.Equal(t, tc.pos, fmt.Sprintf("%d:%d", p.Line, p.Column), reading)

					continue
				}

				require.NoError(t, err, reading)

				if !r.comments {
					assert.Equal(t, tc.want, f.String(), reading)

					continue
				}

				// The parse with comments keeps them in the text, so it
				// must find the nodes of the parse without them.
				plain, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), 0)
				require.NoError(t, err, reading)
				assert.Equal(t, nodesOf(plain), nodesOf(f), reading)
			}
		})
	}
}

func TestParse_NodeAfterExplicitKeyWithoutColon(t *testing.T) {
	t.Parallel()

	// The value of an explicit key in a block mapping follows a ":". A
	// line comment, a comment line, a quoted scalar, an alias, or the tag
	// of a collection ends the node of the key. So the parse refuses a
	// node right of the "?" of a key without a ":", on the line where the
	// key ends or on a later line. Go-yaml reads that node as the value of
	// the key.
	tcs := map[string]struct {
		input string
		// The text of the file, when the input parses.
		want string
		// The message of the error, when the input does not parse.
		msg string
		// The position of the error as line:column.
		pos string
	}{
		"flow sequence below a line comment": {
			input: "? a # c\n  [1]\n",
			msg:   "value is not allowed in this context",
			pos:   "2:3",
		},
		"flow mapping below a line comment": {
			input: "? a # c\n  {b: c}\n",
			msg:   "value is not allowed in this context",
			pos:   "2:3",
		},
		"plain scalar below a line comment": {
			input: "? a # c\n  b\n",
			msg:   "value is not allowed in this context",
			pos:   "2:3",
		},
		"quoted scalar below a line comment": {
			input: "? a # c\n  'b'\n",
			msg:   "value is not allowed in this context",
			pos:   "2:3",
		},
		"anchored scalar below a line comment": {
			input: "? a # c\n  &x b\n",
			msg:   "value is not allowed in this context",
			pos:   "2:3",
		},
		"tagged scalar below a line comment": {
			input: "? a # c\n  !t b\n",
			msg:   "value is not allowed in this context",
			pos:   "2:3",
		},
		"alias below a line comment": {
			input: "? a # c\n  *x\n",
			msg:   "value is not allowed in this context",
			pos:   "2:3",
		},
		"block scalar below a line comment": {
			input: "? a # c\n  |\n  b\n",
			msg:   "value is not allowed in this context",
			pos:   "2:3",
		},
		"block mapping below a line comment": {
			input: "? a # c\n  b: c\n",
			msg:   "value is not allowed in this context",
			pos:   "2:3",
		},
		"block sequence below a line comment": {
			input: "? a # c\n  - b\n",
			msg:   "value is not allowed in this context",
			pos:   "2:3",
		},
		"explicit key below a line comment": {
			input: "? a # c\n  ? b\n",
			msg:   "value is not allowed in this context",
			pos:   "2:3",
		},
		"below a comment line": {
			input: "? a\n  # c\n  b\n",
			msg:   "value is not allowed in this context",
			pos:   "3:3",
		},
		"below a quoted key": {
			input: "? 'a'\n  b\n",
			msg:   "value is not allowed in this context",
			pos:   "2:3",
		},
		"below a key below the ?": {
			input: "?\n  a # c\n  b\n",
			msg:   "value is not allowed in this context",
			pos:   "3:3",
		},
		"below a tagged and anchored key": {
			input: "? !t &x a # c\n  b\n",
			msg:   "value is not allowed in this context",
			pos:   "2:3",
		},
		"in a block sequence": {
			input: "- ? a # c\n    [1]\n",
			msg:   "value is not allowed in this context",
			pos:   "2:5",
		},
		"in a block sequence with a colon in the comment": {
			input: "- ? a # c:\n    [1]\n",
			msg:   "value is not allowed in this context",
			pos:   "2:5",
		},
		"in a nested mapping": {
			input: "x:\n  ? a # c\n    b\n",
			msg:   "value is not allowed in this context",
			pos:   "3:5",
		},
		"scalar after a mapping tag": {
			input: "? !!map c\n",
			msg:   "value is not allowed in this context",
			pos:   "1:9",
		},
		"scalar after a sequence tag": {
			input: "? !!seq c\n",
			msg:   "value is not allowed in this context",
			pos:   "1:9",
		},
		"scalar after a set tag": {
			input: "? !!set c\n",
			msg:   "value is not allowed in this context",
			pos:   "1:9",
		},
		"scalar after an ordered map tag": {
			input: "? !!omap c\n",
			msg:   "value is not allowed in this context",
			pos:   "1:10",
		},
		"scalar after a verbatim mapping tag": {
			input: "? !<tag:yaml.org,2002:map> c\n",
			msg:   "value is not allowed in this context",
			pos:   "1:28",
		},
		"scalar after a mapping tag of a declared handle": {
			input: "%TAG !e! tag:yaml.org,2002:\n---\n? !e!map c\n",
			msg:   "value is not allowed in this context",
			pos:   "3:10",
		},
		"quoted scalar after a mapping tag": {
			input: "? !!map 'c'\n",
			msg:   "value is not allowed in this context",
			pos:   "1:9",
		},
		"block scalar after a mapping tag": {
			input: "? !!map |\n  c\n",
			msg:   "value is not allowed in this context",
			pos:   "1:9",
		},
		"anchored scalar after a mapping tag": {
			input: "? !!map &x c\n",
			msg:   "value is not allowed in this context",
			pos:   "1:9",
		},
		"scalar below an anchor after a mapping tag": {
			input: "? !!map &x\n  c\n",
			msg:   "value is not allowed in this context",
			pos:   "1:9",
		},
		"alias after a mapping tag": {
			input: "? !!map *x\n",
			msg:   "value is not allowed in this context",
			pos:   "1:9",
		},
		"scalar after a mapping tag below the ?": {
			input: "? \n  !!map c\n",
			msg:   "value is not allowed in this context",
			pos:   "2:9",
		},
		"scalar after a mapping tag above an explicit key": {
			input: "? !!map c\n? e\n: f\n",
			msg:   "value is not allowed in this context",
			pos:   "1:9",
		},
		"scalar after a mapping tag in a block sequence": {
			input: "- ? !!map c\n",
			msg:   "value is not allowed in this context",
			pos:   "1:11",
		},
		"scalar after a mapping tag in a nested mapping": {
			input: "a:\n  ? !!map c\nb: c\n",
			msg:   "value is not allowed in this context",
			pos:   "2:11",
		},
		"scalar after a mapping tag in an explicit key": {
			input: "? ? !!map c\n",
			msg:   "value is not allowed in this context",
			pos:   "1:11",
		},
		"scalar after a quoted key": {
			input: "? 'a' b\n",
			msg:   "value is not allowed in this context",
			pos:   "1:7",
		},
		"scalar after a tagged quoted key": {
			input: "? !t 'a' b\n",
			msg:   "value is not allowed in this context",
			pos:   "1:10",
		},
		"flow sequence after a quoted key": {
			input: "? 'a' [b]\n",
			msg:   "value is not allowed in this context",
			pos:   "1:7",
		},
		"scalar after a quoted key on two lines": {
			input: "? 'a\n  b' c\n",
			msg:   "value is not allowed in this context",
			pos:   "2:6",
		},
		"scalar after an alias key": {
			input: "x: &x 1\n? *x b\n",
			msg:   "value is not allowed in this context",
			pos:   "2:6",
		},
		// Control: without a comment, the scanner folds the line below
		// into the plain scalar of the key.
		"plain scalar on two lines": {
			input: "? a\n  [1]\n",
			want:  "? a [1]:\n",
		},
		// Control: a ":" at the column of the "?" takes the value.
		"colon below a line comment": {
			input: "? a # c\n: b\n",
			want:  "? a: b\n",
		},
		// Control: a key at the column of the "?" starts the next pair.
		"key below a line comment": {
			input: "? a # c\nb: c\n",
			want:  "? a:\nb: c\n",
		},
		"explicit key below a line comment at the column of the ?": {
			input: "? a # c\n? b\n",
			want:  "? a:\n? b:\n",
		},
		// Control: the node of the key can follow its properties on a
		// later line.
		"node below the properties of the key": {
			input: "? &x # c\n  b\n: c\n",
			want:  "? &x b: c\n",
		},
		// Control: a collection tag without content holds a null, and a
		// ":" takes the value.
		"colon below a mapping tag": {
			input: "? !!map\n: d\n",
			want:  "? !!map : d\n",
		},
		// Control: the content of a collection tag is a collection.
		"flow mapping after a mapping tag": {
			input: "? !!map {a: b}\n",
			want:  "? !!map {a: b}:\n",
		},
		// Control: a flow collection ends a pair at a "," or its end.
		"in a flow sequence": {
			input: "[? a # c\n b]\n",
			msg:   "',' or ']' must be specified",
			pos:   "2:2",
		},
	}

	readings := map[string]struct {
		parse func(src string) (*ast.File, error)
		// The parse keeps the comments.
		comments bool
	}{
		"bytes": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.ParseBytes([]byte(src), 0)
			},
		},
		"scanner tokens": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), 0)
			},
		},
		"scanner tokens with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
			},
			comments: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for reading, r := range readings {
				f, err := r.parse(tc.input)

				if tc.msg != "" {
					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, reading)
					assert.Equal(t, tc.msg, syntaxErr.Message, reading)

					p := syntaxErr.Token.Position
					assert.Equal(t, tc.pos, fmt.Sprintf("%d:%d", p.Line, p.Column), reading)

					continue
				}

				require.NoError(t, err, reading)

				if !r.comments {
					assert.Equal(t, tc.want, f.String(), reading)

					continue
				}

				// The parse with comments keeps them in the text, so it
				// must find the nodes of the parse without them.
				plain, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), 0)
				require.NoError(t, err, reading)
				assert.Equal(t, nodesOf(plain), nodesOf(f), reading)
			}
		})
	}
}

func TestParse_EmptyKeyInFlowSequence(t *testing.T) {
	t.Parallel()

	// A ":" right after the "[" or a "," of a flow sequence starts a
	// single pair with an empty key, which takes a null.
	tcs := map[string]struct {
		input string
		// The nodes of the file, as nodesOf lists them, when the input
		// parses.
		want []string
		// The message of the error, when the input does not parse.
		msg string
	}{
		"before the end of a flow sequence": {
			input: "[: ]\n",
			want:  emptyKeyPair("Null null"),
		},
		"before a comma": {
			input: "[: , b]\n",
			want:  append(emptyKeyPair("Null null"), "String b"),
		},
		"with a value": {
			input: "[: b]\n",
			want:  emptyKeyPair("String b"),
		},
		"with a value on a lower line": {
			input: "[:\n b]\n",
			want:  emptyKeyPair("String b"),
		},
		"with a flow mapping as a value": {
			input: "[: {x: y}]\n",
			want: emptyKeyPair(
				"Mapping {", "MappingValue :", "String x", "String y",
			),
		},
		"after a comma": {
			input: "[a, : b]\n",
			want: []string{
				"Document [", "Sequence [", "String a", "Mapping :",
				"MappingValue :", "Null null", "String b",
			},
		},
		"below a comment line": {
			input: "[\n# c\n: b]\n",
			want:  emptyKeyPair("String b"),
		},
		"twice": {
			input: "[: a, : b]\n",
			want:  append(emptyKeyPair("String a"), emptyKeyPair("String b")[2:]...),
		},
		"in a flow sequence in a flow mapping": {
			input: "{x: [: ]}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "String x",
				"Sequence [", "Mapping :", "MappingValue :", "Null null",
				"Null null",
			},
		},
		"before the end of a flow sequence without a space": {
			input: "[:]\n",
			want:  emptyKeyPair("Null null"),
		},
		"before a comma without a space": {
			input: "[:, b]\n",
			want:  append(emptyKeyPair("Null null"), "String b"),
		},
		"after a comma without a space": {
			input: "[a, :]\n",
			want: []string{
				"Document [", "Sequence [", "String a", "Mapping :",
				"MappingValue :", "Null null", "Null null",
			},
		},
	}

	readings := map[string]struct {
		parse func(src string) (*ast.File, error)
	}{
		"bytes": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.ParseBytes([]byte(src), 0)
			},
		},
		"scanner tokens with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for reading, r := range readings {
				f, err := r.parse(tc.input)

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

func TestParse_EmptyKeyInFlowSequencePosition(t *testing.T) {
	t.Parallel()

	// The null of an empty key sits at the ":" of its pair. The null of an
	// empty value sits one column after that ":". The line and the column
	// count from 1, as go-yaml counts them.
	tcs := map[string]struct {
		input string
		// The line and the column of the null of the key, then those of
		// the null of the value.
		want []string
	}{
		"before the end of a flow sequence": {
			input: "[:]\n",
			want:  []string{"1:2", "1:3"},
		},
		"after a space": {
			input: "[ : ]\n",
			want:  []string{"1:3", "1:4"},
		},
		"after a comma on a lower line": {
			input: "[a,\n : b]\n",
			want:  []string{"2:2"},
		},
		"before a line break": {
			input: "[:\n]\n",
			want:  []string{"1:2", "1:3"},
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

func TestParse_EmptyKeyInFlowMapping(t *testing.T) {
	t.Parallel()

	// A ":" right after the "{" or a "," of a flow mapping, or after the
	// comment lines below it, starts a pair with an empty key, which takes
	// a null. Go-yaml refuses such a ":".
	tcs := map[string]struct {
		input string
		// The nodes of the file, as nodesOf lists them, when the input
		// parses.
		want []string
		// The message of the error, when no reading parses the input.
		msg string
		// The head comment of the last pair, in the readings that keep
		// comments.
		head string
		// The position of the "," of the last pair, as line:column, when
		// the pair has one.
		entry string
	}{
		"with a value": {
			input: "{: b}\n",
			want:  emptyKeyMapping("String b"),
		},
		"before the end of a flow mapping": {
			input: "{: }\n",
			want:  emptyKeyMapping("Null null"),
		},
		"before the end of a flow mapping without a space": {
			input: "{:}\n",
			want:  emptyKeyMapping("Null null"),
		},
		"after a comma": {
			input: "{a: b, : c}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "String a", "String b",
				"MappingValue :", "Null null", "String c",
			},
			entry: "1:6",
		},
		"after a comma before the end of a flow mapping": {
			input: "{a: b, :}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "String a", "String b",
				"MappingValue :", "Null null", "Null null",
			},
			entry: "1:6",
		},
		"after an explicit key without a value": {
			// YAML spec example 7.3.
			input: "{ ? foo :, : bar }\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "MappingKey ?", "String foo",
				"Null null", "MappingValue :", "Null null", "String bar",
			},
			entry: "1:10",
		},
		"on a line below the start of a flow mapping": {
			input: "{\n: b}\n",
			want:  emptyKeyMapping("String b"),
		},
		"below a line comment": {
			input: "{ # c\n: b}\n",
			want:  emptyKeyMapping("String b"),
		},
		// The readings that keep comments give the comment line to the
		// pair, as before any key, as in "{\n# c\nx: b}".
		"below a comment line": {
			input: "{\n# c\n: b}\n",
			want:  emptyKeyMapping("String b"),
			head:  "# c",
		},
		"with a flow sequence as a value": {
			input: "{: [a]}\n",
			want:  emptyKeyMapping("Sequence [", "String a"),
		},
		"in a flow sequence": {
			input: "[{: b}]\n",
			want: []string{
				"Document [", "Sequence [", "Mapping {", "MappingValue :", "Null null", "String b",
			},
		},
		"twice": {
			input: "{: b, : c}\n",
			msg:   "mapping key \"null\" already defined at [1:2]",
		},
		"with a key in its value": {
			input: "{: \"a\": b}\n",
			msg:   "a value of a flow mapping cannot hold an implicit key",
		},
		// YAML lets a plain scalar start with a ":" that an ns-plain-safe
		// character follows, so the key of the entry is ":b".
		"before text": {
			input: "{:b}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :b", "String :b", "Null null",
			},
		},
	}

	readings := map[string]struct {
		parse func(src string) (*ast.File, error)
		// The parse keeps comments.
		comments bool
	}{
		"bytes": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.ParseBytes([]byte(src), 0)
			},
		},
		"scanner tokens": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), 0)
			},
		},
		"scanner tokens with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
			},
			comments: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for reading, r := range readings {
				f, err := r.parse(tc.input)

				if tc.msg != "" {
					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, reading)
					assert.Equal(t, tc.msg, syntaxErr.Message, reading)

					continue
				}

				require.NoError(t, err, reading)
				assert.Equal(t, tc.want, nodesOf(f), reading)

				if tc.head != "" && r.comments {
					m, ok := f.Docs[0].Body.(*ast.MappingNode)
					require.True(t, ok, reading)
					require.NotEmpty(t, m.Values, reading)

					cm := m.Values[len(m.Values)-1].GetComment()
					require.NotNil(t, cm, reading)
					assert.Equal(t, tc.head, cm.String(), reading)
				}

				if tc.entry != "" {
					require.Len(t, f.Docs, 1, reading)

					m, ok := f.Docs[0].Body.(*ast.MappingNode)
					require.True(t, ok, reading)
					require.NotEmpty(t, m.Values, reading)

					entry := m.Values[len(m.Values)-1].CollectEntry
					require.NotNil(t, entry, reading)

					p := entry.Position
					assert.Equal(t, tc.entry, fmt.Sprintf("%d:%d", p.Line, p.Column), reading)
				}
			}
		})
	}
}

// emptyKeyMapping returns the nodes, as nodesOf lists them, of a flow
// mapping at the root whose only entry has an empty key, followed by the
// nodes of the value.
func emptyKeyMapping(value ...string) []string {
	return append([]string{
		"Document {", "Mapping {", "MappingValue :", "Null null",
	}, value...)
}

func TestParse_ExplicitKeyColonBeforeFlowSequenceEnd(t *testing.T) {
	t.Parallel()

	// In a flow sequence, a ":" that a "," or a "]" follows ends an
	// explicit key.
	tcs := map[string]struct {
		input string
		// The nodes of the file, as nodesOf lists them.
		want []string
	}{
		"before the end of a flow sequence": {
			input: "[? a:]\n",
			want:  explicitNullPair("String a"),
		},
		"before a comma": {
			input: "[? a:, b]\n",
			want:  append(explicitNullPair("String a"), "String b"),
		},
		"after a space": {
			input: "[? a :]\n",
			want:  explicitNullPair("String a"),
		},
		"after a quoted key": {
			input: "[? 'a':]\n",
			want:  explicitNullPair("String a"),
		},
		"after a flow collection key": {
			input: "[? [a]:]\n",
			want:  explicitNullPair("Sequence [", "String a"),
		},
		"on a line below the key": {
			input: "[? a\n:]\n",
			want:  explicitNullPair("String a"),
		},
		"below a comment after the key": {
			input: "[? a # c\n:]\n",
			want:  explicitNullPair("String a"),
		},
		"after an anchored key": {
			input: "[? &x a:]\n",
			want:  explicitNullPair("Anchor &", "String x", "String a"),
		},
		"after a tagged key": {
			input: "[? !t a:]\n",
			want:  explicitNullPair("Tag !t", "String a"),
		},
		"after a key that spans lines": {
			input: "[? a\n  b:]\n",
			want:  explicitNullPair("String a b"),
		},
		"after an integer key": {
			input: "[? 1:]\n",
			want:  explicitNullPair("Integer 1"),
		},
		"after a colon in the key": {
			input: "[? a::]\n",
			want:  explicitNullPair("String a:"),
		},
		"in a nested flow sequence": {
			input: "[[? a:]]\n",
			want: []string{
				"Document [", "Sequence [", "Sequence [", "Mapping :",
				"MappingValue :", "MappingKey ?", "String a", "Null null",
			},
		},
		"in a flow sequence in a flow mapping": {
			input: "{x: [? a:]}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "String x",
				"Sequence [", "Mapping :", "MappingValue :", "MappingKey ?",
				"String a", "Null null",
			},
		},
		"before a character": {
			input: "[? a:b]\n",
			want: []string{
				"Document [", "Sequence [", "Mapping a:b", "MappingValue a:b",
				"MappingKey ?", "String a:b", "Null null",
			},
		},
		"in an anchor name": {
			input: "[? &x:]\n",
			want: []string{
				"Document [", "Sequence [", "Mapping &", "MappingValue &",
				"MappingKey ?", "Anchor &", "String x:", "Null null",
				"Null null",
			},
		},
		"in an alias name": {
			input: "[? *x:]\n",
			want: []string{
				"Document [", "Sequence [", "Mapping *", "MappingValue *",
				"MappingKey ?", "Alias *", "String x:", "Null null",
			},
		},
	}

	readings := map[string]struct {
		parse func(src string) (*ast.File, error)
	}{
		"bytes": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.ParseBytes([]byte(src), 0)
			},
		},
		"bytes with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
			},
		},
		"scanner tokens with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for reading, r := range readings {
				f, err := r.parse(tc.input)
				require.NoError(t, err, reading)
				assert.Equal(t, tc.want, nodesOf(f), reading)
			}
		})
	}
}

func TestParse_ExplicitKeyColonBeforeFlowSequenceEndPosition(t *testing.T) {
	t.Parallel()

	// The ":" of the key stands right before the "," or the "]" after it,
	// so the null of the value sits at that "," or "]". The line and the
	// column count from 1, as go-yaml counts them.
	tcs := map[string]struct {
		input string
		// The line and the column of the null of the value.
		want string
	}{
		"before the end of a flow sequence": {
			input: "[? a:]\n",
			want:  "1:6",
		},
		"before a comma": {
			input: "[? ab:, c]\n",
			want:  "1:7",
		},
		"after a key that spans lines": {
			input: "[? a\n  b:]\n",
			want:  "2:5",
		},
		"after a quoted key": {
			input: "[? 'a':]\n",
			want:  "1:8",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			require.NoError(t, err)
			require.Len(t, f.Docs, 1)

			nulls := ast.Filter(ast.NullType, f.Docs[0].Body)
			require.Len(t, nulls, 1)

			p := nulls[0].GetToken().Position
			assert.Equal(t, tc.want, fmt.Sprintf("%d:%d", p.Line, p.Column))
		})
	}
}

// explicitNullPair returns the nodes, as nodesOf lists them, of a flow
// sequence at the root that holds one pair of an explicit key and a null.
// The key holds the nodes of key.
func explicitNullPair(key ...string) []string {
	nodes := []string{
		"Document [", "Sequence [", "Mapping :", "MappingValue :", "MappingKey ?",
	}
	nodes = append(nodes, key...)

	return append(nodes, "Null null")
}

func TestParse_EmptyKeyInBlockMapping(t *testing.T) {
	t.Parallel()

	// A ":" outside a flow collection starts a pair of a block mapping
	// whose implicit key is empty, when no key stands before it on its
	// line. The key takes a null. A node alone on the line above the ":"
	// at its column is the key of the ":", as go-yaml reads it. A "?" on
	// an earlier line can also take the ":" as the end of its explicit
	// key.
	tcs := map[string]struct {
		input string
		// The nodes of the file, as nodesOf lists them, when the input
		// parses.
		want []string
		// The message of the error, when the input does not parse.
		msg string
		// The position of the error in the tokens of the scanner, as
		// line:column.
		pos string
	}{
		// A ":" without a key on its line starts a pair with an empty key.
		"at the start of the text": {
			input: ": 1\n",
			want:  []string{"Document :", "Mapping :", "MappingValue :", "Null null", "Integer 1"},
		},
		"after a pair": {
			input: "a: b\n: 1\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"String a",
				"String b",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		"after a key without a value": {
			input: "a:\n: 1\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"String a",
				"Null null",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		"in spec example 8.18": {
			input: "plain key: in-line value\n: # Both empty\n\"quoted key\":\n- entry\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"String plain key",
				"String in-line value",
				"MappingValue :",
				"Null null",
				"Null null",
				"MappingValue :",
				"String quoted key",
				"Sequence -",
				"String entry",
			},
		},
		"in a sequence entry": {
			input: "- : 1\n",
			want:  []string{"Document -", "Sequence -", "Mapping :", "MappingValue :", "Null null", "Integer 1"},
		},
		"in the value of a key": {
			input: "a:\n  : 1\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"String a",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		"before a pair": {
			input: ": 1\na: b\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
				"MappingValue :",
				"String a",
				"String b",
			},
		},
		"before a pair in the value of a key": {
			input: "x:\n  : a\n  b: c\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"String x",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"String a",
				"MappingValue :",
				"String b",
				"String c",
			},
		},
		// The text of a block scalar value starts right of the ":".
		"above a key indicator below a block scalar header": {
			input: ": |\n?\n  x\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Literal |",
				"String ",
				"MappingValue x",
				"MappingKey ?",
				"String x",
				"Null null",
			},
		},
		"with a block scalar with an indentation indicator": {
			input: ": |2\n   x\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Literal |2",
				"String  x\n",
			},
		},
		// The value of an explicit key can be a compact mapping whose
		// first key is empty.
		"after the colon of an explicit key": {
			input: "? a\n: : 1\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"String a",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		"after the value of an explicit key": {
			input: "? a\n: 1\n: 2\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"String a",
				"Integer 1",
				"MappingValue :",
				"Null null",
				"Integer 2",
			},
		},
		"after an explicit key in the value of a key": {
			input: "a:\n  ? b\n: 1\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"String a",
				"Mapping b",
				"MappingValue b",
				"MappingKey ?",
				"String b",
				"Null null",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		"below the colon of an explicit key": {
			input: "? a\n:\n  : 2\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"String a",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 2",
			},
		},
		"below the colon of an explicit key in a sequence entry": {
			input: "- ? a\n  :\n    : 2\n",
			want: []string{
				"Document -",
				"Sequence -",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"String a",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 2",
			},
		},
		"below the colon of an explicit key without a node": {
			input: "? \n:\n  : 2\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"Null null",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 2",
			},
		},
		"below the colon of a flow sequence key": {
			input: "? [a]\n:\n  : 2\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"Sequence [",
				"String a",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 2",
			},
		},
		"below the colon of an explicit key without a node in a sequence entry": {
			input: "- ? \n  :\n    : 2\n",
			want: []string{
				"Document -",
				"Sequence -",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"Null null",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 2",
			},
		},
		"after the colon of an explicit key in a sequence entry": {
			input: "- ? a\n  : : 1\n",
			want: []string{
				"Document -",
				"Sequence -",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"String a",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		"after the colon of an explicit key above a pair": {
			input: "? a\n: : 1\n  b: 2\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"String a",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
				"MappingValue :",
				"String b",
				"Integer 2",
			},
		},
		"after the colon of an explicit key without a node": {
			input: "? \n: : 1\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"Null null",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		// Go-yaml refuses the ":" of each of these empty keys.
		"after the colon of an explicit key that holds an anchor": {
			input: "? &x\n: : 1\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"Anchor &",
				"String x",
				"Null null",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		"after the colon of an explicit key that holds a tag and an anchor": {
			input: "? !t &x\n: : 1\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"Tag !t",
				"Anchor &",
				"String x",
				"Null null",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		"after the colon of an explicit key that holds an anchor and a tag": {
			input: "? &x !t\n: : 1\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"Anchor &",
				"String x",
				"Tag !t",
				"Null null",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		"after the colon of an explicit key that holds an anchor below the indicator": {
			input: "?\n  &x\n: : 1\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"Anchor &",
				"String x",
				"Null null",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		"after the colon of an explicit key that holds an anchor below a comment line": {
			input: "? &x\n# c\n: : 1\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"Anchor &",
				"String x",
				"Null null",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		"after the colon of an explicit key that holds an anchor above pairs": {
			input: "? &x\n: : 1\n  b: 2\nc: 3\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"Anchor &",
				"String x",
				"Null null",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
				"MappingValue :",
				"String b",
				"Integer 2",
				"MappingValue :",
				"String c",
				"Integer 3",
			},
		},
		"after the colon of an explicit key that holds an anchor in an explicit key": {
			input: "? ? &x\n  : : 1\n: 2\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"Anchor &",
				"String x",
				"Null null",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
				"Integer 2",
			},
		},
		// The first ":" stands left of the inner "?", and it ends the key of the
		// outer "?".
		"after the colon of an outer key whose mapping ends with an explicit key that holds an anchor": {
			input: "? a: b\n  ? &x\n: : 1\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"Mapping :",
				"MappingValue :",
				"String a",
				"String b",
				"MappingValue &",
				"MappingKey ?",
				"Anchor &",
				"String x",
				"Null null",
				"Null null",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		"after the colon of an outer key whose nested mapping holds an explicit key that holds an anchor": {
			input: "? a:\n    ? &x\n: : 1\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"Mapping :",
				"MappingValue :",
				"String a",
				"Mapping &",
				"MappingValue &",
				"MappingKey ?",
				"Anchor &",
				"String x",
				"Null null",
				"Null null",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		// No "?" takes the first ":", so it starts an empty implicit key, and
		// the value of that key cannot be a mapping on its line.
		"after the colon of an empty key left of an explicit key that holds an anchor": {
			input: "a:\n  ? &x\n: : 1\n",
			msg:   "mapping value is not allowed in this context",
			pos:   "3:3",
		},
		// The first ":" stands left of the mapping of the sequence entry.
		"after a colon left of an explicit key that holds an anchor in a sequence entry": {
			input: "- ? &x\n: : 1\n",
			msg:   "value is not allowed in this context",
			pos:   "2:1",
		},
		"after two colons of an explicit key that holds an anchor": {
			input: "? &x\n: : : 1\n",
			msg:   "mapping value is not allowed in this context",
			pos:   "2:5",
		},
		// The inner "?" does not have a ":", so the first ":" ends the key
		// of the outer "?".
		"after the colon of an outer key that holds an explicit key without a value": {
			input: "? ? a\n: : 1\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"Mapping a",
				"MappingValue a",
				"MappingKey ?",
				"String a",
				"Null null",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		"after the colon of an outer key that holds an explicit key of only a tag": {
			input: "? ? !t\n: : 1\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"Mapping !t",
				"MappingValue !t",
				"MappingKey ?",
				"Tag !t",
				"Null null",
				"Null null",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		"after the colon of an outer key that holds an explicit key without a value below a comment line": {
			input: "? ? a\n# c\n: : 1\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"Mapping a",
				"MappingValue a",
				"MappingKey ?",
				"String a",
				"Null null",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		"after the colon of an anchored outer key that holds an explicit key without a value": {
			input: "? &m\n  ? a\n: : 1\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"Anchor &",
				"String m",
				"Mapping a",
				"MappingValue a",
				"MappingKey ?",
				"String a",
				"Null null",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		"after the colon of an outer key whose mapping ends with an explicit key without a value": {
			input: "? b: c\n  ? a\n: : 1\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"Mapping :",
				"MappingValue :",
				"String b",
				"String c",
				"MappingValue a",
				"MappingKey ?",
				"String a",
				"Null null",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		"after the colon of an outer key whose sequence holds an explicit key without a value": {
			input: "? - ? a\n: : 1\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"Sequence -",
				"Mapping a",
				"MappingValue a",
				"MappingKey ?",
				"String a",
				"Null null",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		"after the colons of two outer keys that hold an explicit key without a value": {
			input: "? ? ? a\n  : : 1\n: : 2\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"Mapping a",
				"MappingValue a",
				"MappingKey ?",
				"String a",
				"Null null",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 2",
			},
		},
		// No "?" takes the first ":", so it starts an empty implicit key.
		"after the colon of an empty key left of an explicit key without a value": {
			input: "a:\n  ? b\n: : 1\n",
			msg:   "mapping value is not allowed in this context",
			pos:   "3:3",
		},
		// The first ":" stands left of the mapping of the sequence entry.
		"after a colon left of an explicit key without a value in a sequence entry": {
			input: "- ? a\n: : 1\n",
			msg:   "value is not allowed in this context",
			pos:   "2:1",
		},
		"after two colons of an outer key that holds an explicit key without a value": {
			input: "? ? a\n: : : 1\n",
			msg:   "mapping value is not allowed in this context",
			pos:   "2:5",
		},
		"after the colon of an empty key left of an explicit key without a node": {
			input: "a:\n  ?\n: : 1\n",
			msg:   "mapping value is not allowed in this context",
			pos:   "3:3",
		},
		"after the colon of an empty key left of a flow sequence key": {
			input: "a:\n  ? [a]\n: : 1\n",
			msg:   "mapping value is not allowed in this context",
			pos:   "3:3",
		},
		"after the colon of an empty key left of a flow mapping key": {
			input: "a:\n  ? {a: b}\n: : 1\n",
			msg:   "mapping value is not allowed in this context",
			pos:   "3:3",
		},
		"after the colon of an empty key left of an explicit key without a node below a comment line": {
			input: "a:\n  ?\n# c\n: : 1\n",
			msg:   "mapping value is not allowed in this context",
			pos:   "4:3",
		},
		"after the colon of an empty key left of an explicit key without a node in an explicit key": {
			input: "? a:\n    ?\n  : : 1\n",
			msg:   "mapping value is not allowed in this context",
			pos:   "3:5",
		},
		"after the colon of an empty key left of a flow sequence key in an explicit key": {
			input: "? a:\n    ? [a]\n  : : 1\n",
			msg:   "mapping value is not allowed in this context",
			pos:   "3:5",
		},
		// The outer "?" takes the first ":", which stands left of the inner "?".
		"after the colon of an outer key that holds an explicit key without a node": {
			input: "? ?\n: : 1\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"Mapping null",
				"MappingValue null",
				"MappingKey ?",
				"Null null",
				"Null null",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		"after the colon of an outer key whose mapping ends with an explicit key without a node": {
			input: "? b: c\n  ?\n: : 1\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"Mapping :",
				"MappingValue :",
				"String b",
				"String c",
				"MappingValue null",
				"MappingKey ?",
				"Null null",
				"Null null",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		"after the colon of an outer key whose nested mapping holds a flow sequence key": {
			input: "? a:\n    ? [a]\n: : 1\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"Mapping :",
				"MappingValue :",
				"String a",
				"Mapping ]",
				"MappingValue ]",
				"MappingKey ?",
				"Sequence [",
				"String a",
				"Null null",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		"after the colon of an outer key whose sequence holds a flow sequence key": {
			input: "? - ? [a]\n: : 1\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"Sequence -",
				"Mapping ]",
				"MappingValue ]",
				"MappingKey ?",
				"Sequence [",
				"String a",
				"Null null",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		"after the colon of a flow sequence key": {
			input: "? [a]\n: : 1\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"Sequence [",
				"String a",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		"after the colon of an explicit key below a comment line": {
			input: "? a\n# c\n: : 1\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"String a",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		"after the colon of a block sequence key": {
			input: "? - a\n: : 1\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"Sequence -",
				"String a",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		// A node above the ":" ends before its line.
		"after a block scalar": {
			input: "a: |\n  x\n: d\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"String a",
				"Literal |",
				"String x\n",
				"MappingValue :",
				"Null null",
				"String d",
			},
		},
		// The scanner puts the content of an empty block scalar at the ":" of
		// the next pair, but the scalar ends on the line of its header.
		"after an empty block scalar": {
			input: "a: |\n: b\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"String a",
				"Literal |",
				"String ",
				"MappingValue :",
				"Null null",
				"String b",
			},
		},
		"after an empty block scalar that an explicit key holds as its value": {
			input: "? a\n: |\n: b\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"String a",
				"Literal |",
				"String ",
				"MappingValue :",
				"Null null",
				"String b",
			},
		},
		"after an empty folded scalar with a comment on its header": {
			input: "? a\n: >- # c\n: b\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"String a",
				"Literal >-",
				"String ",
				"MappingValue :",
				"Null null",
				"String b",
			},
		},
		"after a block scalar of blank lines": {
			input: "? a\n: |+\n\n: b\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"String a",
				"Literal |+",
				"String \n",
				"MappingValue :",
				"Null null",
				"String b",
			},
		},
		"after an empty block scalar with a tag and an anchor": {
			input: "? a\n: !t &x |\n: b\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"String a",
				"Tag !t",
				"Anchor &",
				"String x",
				"Literal |",
				"String ",
				"MappingValue :",
				"Null null",
				"String b",
			},
		},
		"after an empty block scalar in the sequence of an explicit key": {
			input: "? a\n: - |\n: b\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"String a",
				"Sequence -",
				"Literal |",
				"String ",
				"MappingValue :",
				"Null null",
				"String b",
			},
		},
		"after an empty block scalar in a nested mapping": {
			input: "x:\n  a: |\n: b\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"String x",
				"Mapping :",
				"MappingValue :",
				"String a",
				"Literal |",
				"String ",
				"MappingValue :",
				"Null null",
				"String b",
			},
		},
		"before a tagged colon after an empty block scalar": {
			input: "? a\n: |\n: !!str : b\n",
			msg:   "mapping value is not allowed in this context",
			pos:   "3:3",
		},
		"after an empty block scalar in a sequence entry": {
			input: "- |\n: b\n",
			msg:   "value is not allowed in this context",
			pos:   "2:1",
		},
		"after a value that spans lines": {
			input: "a: x\n  y\n: d\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"String a",
				"String x y",
				"MappingValue :",
				"Null null",
				"String d",
			},
		},
		"after a block sequence": {
			input: "a:\n  - b\n: c\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"String a",
				"Sequence -",
				"String b",
				"MappingValue :",
				"Null null",
				"String c",
			},
		},
		"after a pair in a sequence entry": {
			input: "- a: b\n  : c\n",
			want: []string{
				"Document -",
				"Sequence -",
				"Mapping :",
				"MappingValue :",
				"String a",
				"String b",
				"MappingValue :",
				"Null null",
				"String c",
			},
		},
		"with a value that spans lines": {
			input: "a: b\n: x\n  y\nb: c\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"String a",
				"String b",
				"MappingValue :",
				"Null null",
				"String x y",
				"MappingValue :",
				"String b",
				"String c",
			},
		},
		"with a value that spans lines after a quoted value": {
			input: "a: 'q'\n: x\n  y\nb: c\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"String a",
				"String q",
				"MappingValue :",
				"Null null",
				"String x y",
				"MappingValue :",
				"String b",
				"String c",
			},
		},
		"below a comment line": {
			input: "a: b\n# c\n: 1\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"String a",
				"String b",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		"above a pair in a sequence entry": {
			input: "- : b\n  c: d\n",
			want: []string{
				"Document -",
				"Sequence -",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"String b",
				"MappingValue :",
				"String c",
				"String d",
			},
		},
		"with a block scalar in a sequence entry": {
			input: "- : |2\n    x\n",
			want: []string{
				"Document -",
				"Sequence -",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Literal |2",
				"String x\n",
			},
		},
		"after an anchored value of an explicit key": {
			input: "? &a a\n: &b b\n: *a\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"Anchor &",
				"String a",
				"String a",
				"Anchor &",
				"String b",
				"String b",
				"MappingValue :",
				"Null null",
				"Alias *",
				"String a",
			},
		},
		// YAML puts the ":" of an explicit key at the column of its "?".
		"after a value of an explicit key right of its colon": {
			input: "? a\n  : b\n: c\n",
			msg:   "value is not allowed in this context",
			pos:   "2:3",
		},
		"after a flow sequence key": {
			input: "[a]: b\n: c\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"Sequence [",
				"String a",
				"String b",
				"MappingValue :",
				"Null null",
				"String c",
			},
		},
		"after a flow sequence key in a sequence entry": {
			input: "- [a]: b\n  : c\n",
			want: []string{
				"Document -",
				"Sequence -",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"Sequence [",
				"String a",
				"String b",
				"MappingValue :",
				"Null null",
				"String c",
			},
		},
		"after a flow sequence key in the value of a key": {
			input: "x:\n  [a]: b\n  : c\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"String x",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"Sequence [",
				"String a",
				"String b",
				"MappingValue :",
				"Null null",
				"String c",
			},
		},
		"after a flow sequence key below an explicit key": {
			input: "? a\n[b]: c\n: d\n",
			want: []string{
				"Document a",
				"Mapping a",
				"MappingValue a",
				"MappingKey ?",
				"String a",
				"Null null",
				"MappingValue :",
				"MappingKey ?",
				"Sequence [",
				"String b",
				"String c",
				"MappingValue :",
				"Null null",
				"String d",
			},
		},
		"after a flow sequence key below an explicit key in a sequence entry": {
			input: "- ? a\n  [b]: c\n  : d\n",
			want: []string{
				"Document -",
				"Sequence -",
				"Mapping a",
				"MappingValue a",
				"MappingKey ?",
				"String a",
				"Null null",
				"MappingValue :",
				"MappingKey ?",
				"Sequence [",
				"String b",
				"String c",
				"MappingValue :",
				"Null null",
				"String d",
			},
		},
		"with a block sequence value on a later line": {
			input: ":\n- a\n",
			want:  []string{"Document :", "Mapping :", "MappingValue :", "Null null", "Sequence -", "String a"},
		},
		// Two empty keys of one mapping repeat each other.
		"twice": {
			input: ": a\n: b\n",
			msg:   "mapping key \"null\" already defined at [1:1]",
			pos:   "2:1",
		},
		// The ":" left of the "?" starts an empty key after the sequence.
		"left of an explicit key in a sequence entry": {
			input: "- ? a\n: b\n",
			msg:   "value is not allowed in this context",
			pos:   "2:1",
		},
		// A block sequence cannot start on the line of the ":".
		"with a block sequence on its line": {
			input: ": - a\n",
			msg:   "block sequence entries are not allowed in this context",
			pos:   "1:3",
		},
		"with a block sequence on its line after a pair": {
			input: "a: b\n: - c\n",
			msg:   "block sequence entries are not allowed in this context",
			pos:   "2:3",
		},
		"with a block sequence on its line in a sequence entry": {
			input: "- : - a\n",
			msg:   "block sequence entries are not allowed in this context",
			pos:   "1:5",
		},
		"with a block sequence on its line after the colon of an explicit key": {
			input: "? a\n: : - b\n",
			msg:   "block sequence entries are not allowed in this context",
			pos:   "2:5",
		},
		// The value of an implicit key cannot be a mapping on the line of
		// its ":", as in "key: : b".
		"after a tag of a value on its line": {
			input: "a: !t : b\n",
			msg:   "found an invalid key for this map",
			pos:   "1:7",
		},
		"block sequence value of an explicit key": {
			input: "? a\n: - b\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"MappingKey ?",
				"String a",
				"Sequence -",
				"String b",
			},
		},
		// These texts keep their readings.
		"quoted key above its colon": {
			input: "\"a\"\n: 1\n",
			msg:   "unexpected key name",
			pos:   "1:1",
		},
		"quoted key above its colon in a sequence entry": {
			input: "- \"q\"\n  : 1\n",
			msg:   "unexpected key name",
			pos:   "1:3",
		},
		"tag before a colon": {
			input: "!!str : 1\n",
			want:  []string{"Document :", "Mapping :", "MappingValue :", "Tag !!str", "String ", "Integer 1"},
		},
		// A tag alone above the ":" belongs to the mapping, as an anchor
		// does. A secondary scalar tag cannot tag a mapping, so it takes
		// its default value, and the parse refuses the ":" after it.
		"tag above a colon": {
			input: "!t\n: 1\n",
			want:  []string{"Document !t", "Tag !t", "Mapping :", "MappingValue :", "Null null", "Integer 1"},
		},
		"string tag above a colon": {
			input: "!!str\n: 1\n",
			msg:   "value is not allowed in this context",
			pos:   "2:1",
		},
		"explicit key without a node": {
			input: "? \n: 1\n",
			want:  []string{"Document :", "Mapping :", "MappingValue :", "MappingKey ?", "Null null", "Integer 1"},
		},
		"explicit key above a comment line": {
			input: "? a\n# c\n: 1\n",
			want:  []string{"Document :", "Mapping :", "MappingValue :", "MappingKey ?", "String a", "Integer 1"},
		},
		"tagged key above its colon": {
			input: "x: 1\n!t a\n: 1\n",
			msg:   "unexpected key name",
			pos:   "2:1",
		},
		"str tag before a colon with a value that spans lines": {
			input: "!!str : 1\n  c\n",
			want:  []string{"Document :", "Mapping :", "MappingValue :", "Tag !!str", "String ", "String 1 c"},
		},
		"null tag before a colon with a value that spans lines": {
			input: "!!null : 1\n  c\n",
			want:  []string{"Document :", "Mapping :", "MappingValue :", "Tag !!null", "Null null", "String 1 c"},
		},
		"alias key with a value that spans lines": {
			input: "x: &a k\n*a : b\n  c\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"String x",
				"Anchor &",
				"String a",
				"String k",
				"MappingValue :",
				"Alias *",
				"String a",
				"String b c",
			},
		},
		"plain key that spans lines": {
			input: "this\n is\n  invalid: x\n",
			msg:   "unexpected key name",
			pos:   "1:1",
		},
		"after the colon of a key": {
			input: "key: : 1\n",
			msg:   "mapping value is not allowed in this context",
			pos:   "1:6",
		},
		// YAML puts the ":" of an explicit key at the column of its "?".
		"colon of an explicit key right of the indicator": {
			input: "? a\n  : b\n",
			msg:   "value is not allowed in this context",
			pos:   "2:3",
		},
		"colon of an explicit key right of the indicator below a comment line": {
			input: "? a\n  # c\n  : b\n",
			msg:   "value is not allowed in this context",
			pos:   "3:3",
		},
		"colon of an explicit key right of the indicator in the value of a key": {
			input: "x:\n  ? a\n    : b\n",
			msg:   "value is not allowed in this context",
			pos:   "3:5",
		},
		"colon of an explicit key right of the indicator in a sequence entry": {
			input: "- ? a\n    : b\n",
			msg:   "value is not allowed in this context",
			pos:   "2:5",
		},
		"anchor before a colon": {
			input: "&x : b\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"Anchor &",
				"String x",
				"Null null",
				"String b",
			},
		},
		// An anchor without content on a line above the ":" belongs to the
		// mapping that the ":" starts, at any column, as it does in YAML.
		// Its key is empty.
		"anchor above the colon": {
			input: "&x\n: 1\n",
			want: []string{
				"Document &",
				"Anchor &",
				"String x",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		"anchor above the colon and a later pair": {
			input: "&x\n: 1\nb: 2\n",
			want: []string{
				"Document &",
				"Anchor &",
				"String x",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
				"MappingValue :",
				"String b",
				"Integer 2",
			},
		},
		"anchor above a comment line and the colon": {
			input: "&x\n# c\n: 1\n",
			want: []string{
				"Document &",
				"Anchor &",
				"String x",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		"tag above an anchor above the colon": {
			input: "!t\n&x\n: 1\n",
			want: []string{
				"Document !t",
				"Tag !t",
				"Anchor &",
				"String x",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		// Properties on one line above the ":" all belong to the mapping,
		// in either order.
		"tag and anchor above the colon": {
			input: "!t &x\n: 1\n",
			want: []string{
				"Document !t",
				"Tag !t",
				"Anchor &",
				"String x",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		"anchor and tag above the colon": {
			input: "&x !t\n: 1\n",
			want: []string{
				"Document &",
				"Anchor &",
				"String x",
				"Tag !t",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		"anchor above the colon in the value of a key": {
			input: "a:\n  &x\n  : 1\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"String a",
				"Anchor &",
				"String x",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		"anchor above the colon in a sequence entry": {
			input: "- &x\n  : 1\n",
			want: []string{
				"Document -",
				"Sequence -",
				"Anchor &",
				"String x",
				"Mapping :",
				"MappingValue :",
				"Null null",
				"Integer 1",
			},
		},
		"empty anchor of a tagged key above its pair": {
			input: "key: !!map & # c\n  a: b\n",
			msg:   "an anchor or an alias needs a name",
			pos:   "1:12",
		},
	}

	readings := map[string]struct {
		parse func(src string) (*ast.File, error)
	}{
		"bytes": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.ParseBytes([]byte(src), 0)
			},
		},
		"scanner tokens with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for reading, r := range readings {
				f, err := r.parse(tc.input)

				if tc.msg != "" {
					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, reading)
					assert.Equal(t, tc.msg, syntaxErr.Message, reading)

					p := syntaxErr.Token.Position
					assert.Equal(t, tc.pos, fmt.Sprintf("%d:%d", p.Line, p.Column), reading)

					continue
				}

				require.NoError(t, err, reading)
				assert.Equal(t, tc.want, nodesOf(f), reading)
			}
		})
	}
}

func TestParse_ColonColumnOfExplicitKey(t *testing.T) {
	t.Parallel()

	// In a block mapping, a ":" that opens a later line takes the value of
	// an explicit key only at the column of its "?". YAML puts that ":" at
	// the indent of the mapping, so both parses refuse a ":" right or left
	// of the "?".
	tcs := map[string]struct {
		input string
		// The text of the document, when the input parses.
		want string
		// The text of the document in the named readings, where it differs
		// from want.
		readingWant map[string]string
		// The message of the error, when the input does not parse.
		msg string
		// The text of the document in go-yaml's reading, when go-yaml
		// accepts the input.
		upstream string
	}{
		"right of a scalar key": {
			input:    "? a\n  : b\n",
			msg:      "value is not allowed in this context",
			upstream: "? a: b",
		},
		"right of a scalar key below a comment line": {
			input:    "? a\n  # c\n  : b\n",
			msg:      "value is not allowed in this context",
			upstream: "? a: b",
		},
		"right of a scalar key with a line comment": {
			input:    "? a # c\n  : b\n",
			msg:      "value is not allowed in this context",
			upstream: "? a: b",
		},
		"right of a scalar key below a blank line": {
			input:    "? a\n\n  : b\n",
			msg:      "value is not allowed in this context",
			upstream: "? a: b",
		},
		"right of a scalar key that spans lines": {
			input:    "? a\n   b\n  : c\n",
			msg:      "value is not allowed in this context",
			upstream: "? a b: c",
		},
		"right of a scalar key below a tag on the line of the indicator": {
			input:    "? !t\n  \"a\"\n  : c\n",
			msg:      "value is not allowed in this context",
			upstream: "? !t :\n  \"a\": c",
		},
		"right of a scalar key in the value of a key": {
			input:    "x:\n  ? a\n    : b\n",
			msg:      "value is not allowed in this context",
			upstream: "x:\n  ? a: b",
		},
		"left of a scalar key in the value of a key": {
			input:    "x:\n  ? a\n : b\n",
			msg:      "value is not allowed in this context",
			upstream: "x:\n  ? a: b",
		},
		"right of a scalar key in a sequence entry": {
			input:    "- ? a\n    : b\n",
			msg:      "value is not allowed in this context",
			upstream: "- ? a: b",
		},
		"right of a double-quoted key": {
			input:    "? \"a\"\n  : c\n",
			msg:      "value is not allowed in this context",
			upstream: "? \"a\": c",
		},
		"right of a double-quoted key that spans lines": {
			input:    "? \"a\n  b\"\n  : c\n",
			msg:      "value is not allowed in this context",
			upstream: "? \"a b\": c",
		},
		"right of a scalar key below an anchor": {
			input: "? &x\n  a\n  : c\n",
			msg:   "value is not allowed in this context",
		},
		"right of a double-quoted key below an anchor": {
			input: "? &x\n  \"a\"\n  : c\n",
			msg:   "value is not allowed in this context",
		},
		"right of a flow sequence key": {
			input: "? [a]\n  : b\n",
			msg:   "value is not allowed in this context",
		},
		"right of a flow sequence key of two entries": {
			input: "? [a, b]\n  : c\n",
			msg:   "value is not allowed in this context",
		},
		"right of a flow mapping key": {
			input: "? {a: 1}\n  : b\n",
			msg:   "value is not allowed in this context",
		},
		"right of a flow sequence key in the value of a key": {
			input: "x:\n  ? [a]\n    : b\n",
			msg:   "value is not allowed in this context",
		},
		"right of a flow sequence key below the question mark": {
			input: "? \n  [a]\n  : c\n",
			msg:   "value is not allowed in this context",
		},
		"at the column of a scalar key": {
			input:    "? a\n: b\n",
			want:     "? a: b",
			upstream: "? a: b",
		},
		"at the column of a scalar key in the value of a key": {
			input:    "x:\n  ? a\n  : b\n",
			want:     "x:\n  ? a: b",
			upstream: "x:\n  ? a: b",
		},
		"at the column of a scalar key in a sequence entry": {
			input:    "- ? a\n  : b\n",
			want:     "- ? a: b",
			upstream: "- ? a: b",
		},
		// Comment lines do not count, so a comment line left of the "?"
		// does not move the column of the ":".
		"at the column of a scalar key below a comment line": {
			input: "? a\n# c\n: b\n",
			want:  "? a: b",
			readingWant: map[string]string{
				"bytes with comments":          "? a: b # c",
				"scanner tokens with comments": "? a: b # c",
			},
			upstream: "? a: b",
		},
		"at the column of a double-quoted key that spans lines": {
			input:    "? \"a\n  b\"\n: c\n",
			want:     "? \"a b\": c",
			upstream: "? \"a b\": c",
		},
		"at the column of a flow sequence key": {
			input: "? [a]\n: b\n",
			want:  "? [a]: b",
		},
		// The ":" at the column of the inner "?" takes the value of the
		// inner key. The ":" at the column of the outer "?" takes the
		// value of the outer key.
		"at the column of each of two nested keys": {
			input: "? ? [a]\n  : b\n: c\n",
			want:  "?   ? [a]: b: c",
		},
		// A ":" at the column of an outer mapping starts a pair of that
		// mapping with an empty key, and the explicit key takes a null.
		"at the column of an outer mapping": {
			input:    "x:\n  ? a\n: b\n",
			want:     "x:\n  ? a:\n: b",
			upstream: "x:\n  ? a: b",
		},
		"at the column of an outer mapping after a flow sequence key": {
			input: "x:\n  ? [a]\n: b\n",
			want:  "x:\n  ? [a]:\n: b",
		},
		"at the column of an outer mapping after a key without a node": {
			input: "x:\n  ? \n: b\n",
			want:  "x:\n  ? :\n: b",
		},
		// The ":" of an implicit flow collection key follows the key on
		// its line.
		"after an implicit flow sequence key": {
			input: "[a]: b\n",
			want:  "? [a]: b",
		},
	}

	readings := map[string]func(src string) (*ast.File, error){
		"bytes": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), 0)
		},
		"bytes with comments": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
		},
		"scanner tokens with comments": func(src string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			upstream, err := parser.ParseBytes([]byte(tc.input), 0)
			if tc.upstream == "" {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				require.Len(t, upstream.Docs, 1)
				assert.Equal(t, tc.upstream, upstream.Docs[0].String())
			}

			for reading, parse := range readings {
				f, err := parse(tc.input)

				if tc.msg != "" {
					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, reading)
					assert.Equal(t, tc.msg, syntaxErr.Message, reading)

					continue
				}

				want := tc.want
				if rw, ok := tc.readingWant[reading]; ok {
					want = rw
				}

				require.NoError(t, err, reading)
				require.Len(t, f.Docs, 1, reading)
				assert.Equal(t, want, f.Docs[0].String(), reading)
			}
		})
	}
}

func TestParse_EmptyKeyInBlockMappingComments(t *testing.T) {
	t.Parallel()

	// The tree keeps a comment line between a pair and the ":" of an empty
	// key. It also keeps a comment line between a "?" and that ":", and
	// between an explicit key and its ":".
	tcs := map[string]struct {
		input string
		want  string
	}{
		"below a pair": {
			input: "a: b\n# c\n: 1\n",
			want:  "a: b\n# c\n: 1\n",
		},
		"below an explicit key": {
			input: "? a\n# c\n: : 1\n",
			want:  "? a:\n  # c\n  : 1\n",
		},
		"below the anchor of an explicit key without a node": {
			input: "? &x\n# c\n: : 1\n",
			want:  "? &x:\n  # c\n  : 1\n",
		},
		"below an outer key that holds an explicit key without a value": {
			input: "? ? a\n# c\n: : 1\n",
			want:  "?   ? a::\n  # c\n  : 1\n",
		},
		"below an explicit key indicator": {
			input: "?\n  # c\n  : 1\n",
			want:  "?   # c\n  : 1:\n",
		},
		"below the anchor of an explicit key": {
			input: "? &x\n  # c\n  : 1\n",
			want:  "? &x\n  # c\n  : 1:\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), yamlparse.ParseComments)
			require.NoError(t, err)
			assert.Equal(t, tc.want, f.String())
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
		"above a comment line in a flow mapping": {
			input: "{? &x\n # c\n a}\n",
			key:   "a",
			want:  "<null>",
		},
		"above a comment line in a block mapping": {
			input: "? &x\n  # c\n  a\n: 1\n",
			key:   "a",
			want:  "1",
		},
		"above a comment line and a tag": {
			input: "[? &x\n # c\n !t a: c]\n",
			tag:   "!t",
			key:   "a",
			want:  "c",
		},
		"above comment lines on each side of a tag line": {
			input: "[? &x\n # c\n !t\n # d\n a: c]\n",
			tag:   "!t",
			key:   "a",
			want:  "c",
		},
		"with a tag after the anchor above a comment line": {
			input: "[? &x !t\n # c\n a]\n",
			tag:   "!t",
			key:   "a",
			want:  "<null>",
		},
		"with a tag before the anchor above two comment lines": {
			input: "[? !t &x\n # c\n # d\n a: b]\n",
			tag:   "!t",
			key:   "a",
			want:  "b",
		},
		"with a tag above a comment line and an anchor line": {
			input: "[? !t\n # c\n &x\n a: b]\n",
			tag:   "!t",
			key:   "a",
			want:  "b",
		},
		"with comment lines on each side of an anchor line below a tag": {
			input: "[? !t\n # c\n &x\n # d\n a]\n",
			tag:   "!t",
			key:   "a",
			want:  "<null>",
		},
		"with a tag in a flow mapping above a comment line and an anchor line": {
			input: "{? !t\n # c\n &x\n a: b}\n",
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
	// when a second anchor or an alias stands on the line below. It keeps
	// the refusal after a tag or a comment line too.
	//
	// In a flow collection, a tag and an anchor of an explicit key, in
	// either order, refuse an alias or a second tag after them. A tag
	// before the anchor also refuses an alias after them in a block
	// mapping. It refuses a second anchor after them in a block mapping
	// and in a flow collection. The refusal holds also when go-yaml reads
	// the tag on a null key and the anchored node in the value of the
	// pair. Go-yaml reads "[? !t &x\n *y]", "[? !t &x !u a]",
	// "? !t &x\n  *y\n: c", and "? !t &x\n  &y a\n: c" that way. In a
	// block mapping, the refusal also holds when a ":" in a flow
	// collection follows the alias on its line, as in
	// "? !t &x\n  *y {a: 1}\n: c".
	tcs := map[string]struct {
		input string
		// The message of the refusal, or "" for "could not find anchor
		// value".
		msg string
	}{
		"above a comment line and a second anchor": {
			input: "[? &x\n # c\n &y a]\n",
		},
		"above a comment line and an alias": {
			input: "[? &x\n # c\n *y]\n",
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
		"with a tag before the anchor above an alias in a flow sequence": {
			input: "[? !t &x\n *y]\n",
		},
		"with a tag before the anchor above an alias after an entry": {
			input: "[&y b, ? !t &x\n *y]\n",
		},
		"with a tag before the anchor above an alias in a flow mapping": {
			input: "{? !t &x\n *y}\n",
		},
		"with a tag before the anchor above an alias and a colon": {
			input: "[? !t &x\n *y : b]\n",
		},
		"with a secondary tag before the anchor above an alias": {
			input: "[? !!str &x\n *y]\n",
		},
		"with a tag before the anchor above a comment line and an alias": {
			input: "[? !t &x\n # c\n *y]\n",
		},
		"below a tag line above an alias in a flow sequence": {
			input: "[? !t\n # c\n &x\n # d\n *y]\n",
		},
		"with a tag before the anchor above a tagged alias": {
			input: "[? !t &x\n !u *y]\n",
		},
		"with a tag before the anchor above a comment line and a tagged alias": {
			input: "[? !t &x\n # c\n !!str *y]\n",
		},
		"below a tag line above a tagged alias in a flow sequence": {
			input: "[? !t\n &x\n !u *y]\n",
		},
		"with a tag before the anchor above a second tag": {
			input: "[? !t &x\n !u a]\n",
		},
		"with a tag before the anchor and a second tag on one line": {
			input: "{? !t &x !u a}\n",
		},
		"with a tag after the anchor and an alias on one line": {
			input: "[&y b, ? &x !t *y]\n",
		},
		"with a tag after the anchor and a second tag on one line": {
			input: "[? &x !t !u a]\n",
		},
		"with a tag after the anchor and a second tag on the line below": {
			input: "[? &x\n !t !u a]\n",
		},
		"with a tag after the anchor above a tagged alias in a flow mapping": {
			input: "{a: &y b, ? &x\n !t !u *y}\n",
		},
		"with a tag after the anchor below a comment line above a tagged alias": {
			input: "[&y b, ? &x\n # c\n !t !u *y]\n",
		},
		"with two tags before the anchor above an alias": {
			input: "[&y b, ? !t !u &x\n *y]\n",
		},
		"with two tags on two lines before the anchor above an alias": {
			input: "[&y b, ? !t\n !u &x\n *y]\n",
		},
		"with two tags before the anchor above an alias in a flow mapping": {
			input: "{a: &y b, ? !t !u &x\n *y}\n",
		},
		"with a tag before the anchor above a second anchor and a colon line": {
			input: "? !t &x\n  &y a\n: c\n",
			msg:   "anchors cannot be used consecutively",
		},
		"below a tag line above a second anchor and a colon line": {
			input: "? !t\n  &x\n  &y a\n: c\n",
			msg:   "anchors cannot be used consecutively",
		},
		"with a tag before the anchor above a comment line, a second anchor, and a colon line": {
			input: "? !t &x\n  # c\n  &y a\n: c\n",
			msg:   "anchors cannot be used consecutively",
		},
		"with a tag before the anchor above a tagged second anchor and a colon line": {
			input: "? !t &x\n  &y !u a\n: c\n",
			msg:   "anchors cannot be used consecutively",
		},
		"with a tag before the anchor above a second anchor in a block sequence": {
			input: "- ? !t &x\n    &y a\n  : c\n",
			msg:   "anchors cannot be used consecutively",
		},
		"with a tag before the anchor above a second anchor in a nested block mapping": {
			input: "x:\n  ? !t &x\n    &y a\n  : c\n",
			msg:   "anchors cannot be used consecutively",
		},
		"below a bare key indicator above a second anchor and a colon line": {
			input: "?\n  !t &x\n  &y a\n: c\n",
			msg:   "anchors cannot be used consecutively",
		},
		"with a tag before the anchor above a second anchor and a colon line in a flow mapping": {
			input: "{? !t &x\n &y a\n : c}\n",
			msg:   "anchors cannot be used consecutively",
		},
		"below a tag line above a second anchor and a colon line in a flow mapping": {
			input: "{? !t\n &x\n &y a\n : c}\n",
			msg:   "anchors cannot be used consecutively",
		},
		"with a tag before the anchor above a second anchor and a colon line in a flow sequence": {
			input: "[? !t &x\n &y a\n : c]\n",
			msg:   "anchors cannot be used consecutively",
		},
		"with a tag before the anchor above a second anchor and a colon in a flow sequence": {
			input: "[? !t &x\n &y a: b]\n",
			msg:   "anchors cannot be used consecutively",
		},
		"with a tag before the anchor above an alias and a colon line in a block mapping": {
			input: "m: &m x\n? !t &x\n  *m\n: c\n",
		},
		"with a tag before the anchor above an alias and a flow mapping in a block mapping": {
			input: "m: &m x\n? !t &x\n  *m {a: 1}\n: c\n",
		},
		"below a tag line above an alias and a colon line in a block mapping": {
			input: "m: &m x\n? !t\n  &x\n  *m\n: c\n",
		},
		"with a tag before the anchor above a comment line, an alias, and a colon line": {
			input: "m: &m x\n? !t &x\n  # c\n  *m\n: c\n",
		},
		"with a tag before the anchor above a comment line, an undefined alias, and a colon line": {
			input: "? !t &x\n  # c\n  *y\n: c\n",
		},
		"below a bare key indicator above an alias and a colon line": {
			input: "m: &m x\n?\n  !t &x\n  *m\n: c\n",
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

func TestParse_AnchorOfExplicitKeyWithoutContentInBlockMapping(t *testing.T) {
	t.Parallel()

	// In a block mapping, an explicit key whose node holds only an anchor
	// and tags on the line of its "?" holds a null under them, as "? !t\n:
	// 1" holds a null under the tag. The node ends at the properties when
	// the next token stands on a later line at or left of the column of
	// the "?", or when the document ends. Go-yaml refuses "? &x\nb: 1" and
	// "? &x\n: 1", and it reads "? !t &x\nb: 2" with the anchor on the
	// null value of the key. A node at the column of the "?" below such a
	// key is not a key, so the parse refuses it.
	keyNodes := []string{"MappingKey ?", "Anchor &", "String x", "Null null"}
	tcs := map[string]struct {
		input string
		// The nodes of the file, as nodesOf lists them, when the input
		// parses.
		want []string
		// The message and the position of the refusal, as "msg L:C".
		err string
		// The refusal of the parse without comments, when it differs.
		errWithoutComments string
	}{
		"before a key": {
			input: "? &x\nb: 1\n",
			want: slices.Concat([]string{"Document &", "Mapping &", "MappingValue &"}, keyNodes,
				[]string{"Null null", "MappingValue :", "String b", "Integer 1"}),
		},
		"before a colon": {
			input: "? &x\n: 1\n",
			want: slices.Concat(
				[]string{"Document :", "Mapping :", "MappingValue :"},
				keyNodes,
				[]string{"Integer 1"},
			),
		},
		"before a comment line and a colon": {
			input: "? &x\n# c\n: 1\n",
			want: slices.Concat(
				[]string{"Document :", "Mapping :", "MappingValue :"},
				keyNodes,
				[]string{"Integer 1"},
			),
		},
		"with a comment before a key": {
			input: "? &x # c\nb: 1\n",
			want: slices.Concat([]string{"Document &", "Mapping &", "MappingValue &"}, keyNodes,
				[]string{"Null null", "MappingValue :", "String b", "Integer 1"}),
		},
		"above the key of the next pair": {
			input: "? &x\na: 1\n",
			want: slices.Concat([]string{"Document &", "Mapping &", "MappingValue &"}, keyNodes,
				[]string{"Null null", "MappingValue :", "String a", "Integer 1"}),
		},
		"with a tag after the anchor before a key": {
			input: "? &x !t\nb: 1\n",
			want: []string{
				"Document !t", "Mapping !t", "MappingValue !t", "MappingKey ?", "Anchor &", "String x", "Tag !t",
				"Null null", "Null null", "MappingValue :", "String b", "Integer 1",
			},
		},
		"with a tag before the anchor before a colon": {
			input: "? !t &x\n: 1\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "MappingKey ?", "Tag !t", "Anchor &", "String x",
				"Null null", "Integer 1",
			},
		},
		"with a tag before the anchor before a key": {
			input: "? !t &x\nb: 2\n",
			want: []string{
				"Document &", "Mapping &", "MappingValue &", "MappingKey ?", "Tag !t", "Anchor &", "String x",
				"Null null", "Null null", "MappingValue :", "String b", "Integer 2",
			},
		},
		"with a tag before the anchor above an anchored key": {
			input: "? !t &x\n&y a: b\n",
			want: []string{
				"Document &", "Mapping &", "MappingValue &", "MappingKey ?", "Tag !t", "Anchor &", "String x",
				"Null null", "Null null", "MappingValue :", "Anchor &", "String y", "String a", "String b",
			},
		},
		"with a tag before the anchor above an alias key": {
			input: "m: &m x\n? !t &x\n*m : b\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "String m", "Anchor &", "String m", "String x",
				"MappingValue &", "MappingKey ?", "Tag !t", "Anchor &", "String x", "Null null", "Null null",
				"MappingValue :", "Alias *", "String m", "String b",
			},
		},
		"in a nested mapping": {
			input: "v:\n  ? &x\n  : 1\n",
			want: slices.Concat(
				[]string{"Document :", "Mapping :", "MappingValue :", "String v", "Mapping :", "MappingValue :"},
				keyNodes,
				[]string{"Integer 1"},
			),
		},
		"in a sequence entry": {
			input: "- ? &x\n  : 1\n",
			want: slices.Concat([]string{"Document -", "Sequence -", "Mapping :", "MappingValue :"}, keyNodes,
				[]string{"Integer 1"}),
		},
		"before an explicit key": {
			input: "? &x\n? b\n",
			want: slices.Concat([]string{"Document &", "Mapping &", "MappingValue &"}, keyNodes,
				[]string{"Null null", "MappingValue b", "MappingKey ?", "String b", "Null null"}),
		},
		"with a sequence tag after the anchor": {
			input: "? &x !!seq\n: c\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "MappingKey ?", "Anchor &", "String x", "Tag !!seq",
				"Null null", "String c",
			},
		},
		"with a sequence tag before the anchor": {
			input: "? !!seq &x\n: c\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "MappingKey ?", "Tag !!seq", "Anchor &", "String x",
				"Null null", "String c",
			},
		},
		"with an ordered map tag before the anchor": {
			input: "? !!omap &x\n: c\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "MappingKey ?", "Tag !!omap", "Anchor &", "String x",
				"Null null", "String c",
			},
		},
		"with a mapping tag before the anchor": {
			input: "? !!map &x\n: c\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "MappingKey ?", "Tag !!map", "Anchor &", "String x",
				"Null null", "String c",
			},
		},
		"with a sequence tag before the anchor in a nested mapping": {
			input: "v:\n  ? !!seq &x\n  : c\n  d: *x\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "String v", "Mapping :", "MappingValue :",
				"MappingKey ?", "Tag !!seq", "Anchor &", "String x", "Null null", "String c",
				"MappingValue :", "String d", "Alias *", "String x",
			},
		},
		"above a comment line at the end": {
			input: "? &x\n# c\n",
			want: slices.Concat([]string{"Document &", "Mapping &", "MappingValue &"}, keyNodes,
				[]string{"Null null"}),
		},
		"above a comment line and a document end marker": {
			input: "? &x\n# c\n...\n",
			want: slices.Concat([]string{"Document &", "Mapping &", "MappingValue &"}, keyNodes,
				[]string{"Null null"}),
		},
		"above a document end marker": {
			input: "? &x\n...\n",
			want: slices.Concat([]string{"Document &", "Mapping &", "MappingValue &"}, keyNodes,
				[]string{"Null null"}),
		},
		"with a tag before the anchor above a document end marker": {
			input: "? !t &x\n...\n",
			want: []string{
				"Document &", "Mapping &", "MappingValue &", "MappingKey ?", "Tag !t", "Anchor &", "String x",
				"Null null", "Null null",
			},
		},
		"above a document header": {
			input: "? &x\n---\nb: 1\n",
			want: slices.Concat([]string{"Document &", "Mapping &", "MappingValue &"}, keyNodes,
				[]string{"Null null", "Document :", "Mapping :", "MappingValue :", "String b", "Integer 1"}),
		},
		"above a comment line and a document header": {
			input: "? &x\n# c\n---\nb: 1\n",
			want: slices.Concat([]string{"Document &", "Mapping &", "MappingValue &"}, keyNodes,
				[]string{"Null null", "Document :", "Mapping :", "MappingValue :", "String b", "Integer 1"}),
		},
		"above a tag left of the key": {
			input: "? &x\n!!str a\n: 1\n",
			err:   "unexpected key name 2:1",
		},
		"on the line of a document header": {
			input: "--- ? &x\n: b\n",
			err:   "value cannot be placed after document separator 1:5",
		},
		"after an anchor on the line of the key": {
			input: "&y ? &x\n: b\n",
			err:   "mapping keys are not allowed after anchor on the same line 1:4",
		},
		"above a scalar at the column of the key": {
			input: "? &x\na\n",
			err:   "non-map value is specified 2:1",
		},
		"with a tag before the anchor above a scalar at the column of the key": {
			input: "? !t &x\na\n",
			err:   "non-map value is specified 2:1",
		},
		"with a tag before the anchor above a scalar in a nested mapping": {
			input: "x:\n  ? !t &x\n  a\n",
			err:   "non-map value is specified 3:3",
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	parses := map[string]func(string, yamlparse.Mode) (*ast.File, error){
		"bytes": func(src string, m yamlparse.Mode) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), m)
		},
		"tokens": func(src string, m yamlparse.Mode) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), m)
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for mode, m := range modes {
				for parse, fn := range parses {
					msg := mode + " from " + parse
					want := tc.err
					if m == 0 && tc.errWithoutComments != "" {
						want = tc.errWithoutComments
					}

					f, err := fn(tc.input, m)
					if want == "" {
						require.NoError(t, err, msg)
						assert.Equal(t, tc.want, nodesOf(f), msg)

						continue
					}

					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, msg)

					pos := syntaxErr.Token.Position
					assert.Equal(t, want, fmt.Sprintf("%s %d:%d", syntaxErr.Message, pos.Line, pos.Column), msg)
				}
			}
		})
	}
}

func TestParse_AnchorWithoutValueAtEndOfDocument(t *testing.T) {
	t.Parallel()

	// An anchor without a value at the end of a document, or before a
	// "---" header or a "..." marker, anchors a null one column after the
	// start of the anchor. A tag before the anchor tags the null. Go-yaml
	// refuses the anchor at the end of the tokens, and before a header or
	// a marker in some places. YAML requires the anchor to stand right of
	// the column of its key or its "-". So the parse refuses the anchor at
	// or left of that column.
	tcs := map[string]struct {
		input string
		// The nodes of each document, as nodesOf lists them, when the
		// input parses. A nil entry stands for a document without a body.
		want [][]string
		// The message and the position of the refusal, as "msg L:C".
		err string
	}{
		"value of a key without a line break": {
			input: "b: &x",
			want: [][]string{
				{"Document :", "Mapping :", "MappingValue :", "String b", "Anchor &", "String x", "Null null"},
			},
		},
		"value of a key": {
			input: "b: &x\n",
			want: [][]string{
				{"Document :", "Mapping :", "MappingValue :", "String b", "Anchor &", "String x", "Null null"},
			},
		},
		"value of a key after a pair": {
			input: "a: 1\nb: &x\n",
			want: [][]string{
				{
					"Document :",
					"Mapping :",
					"MappingValue :",
					"String a",
					"Integer 1",
					"MappingValue :",
					"String b",
					"Anchor &",
					"String x",
					"Null null",
				},
			},
		},
		"value of a nested key": {
			input: "a:\n  b: &x\n",
			want: [][]string{
				{
					"Document :",
					"Mapping :",
					"MappingValue :",
					"String a",
					"Mapping :",
					"MappingValue :",
					"String b",
					"Anchor &",
					"String x",
					"Null null",
				},
			},
		},
		"item": {
			input: "- &x\n",
			want: [][]string{
				{"Document -", "Sequence -", "Anchor &", "String x", "Null null"},
			},
		},
		"root": {
			input: "&x\n",
			want: [][]string{
				{"Document &", "Anchor &", "String x", "Null null"},
			},
		},
		"value of an explicit key": {
			input: "? a\n: &x\n",
			want: [][]string{
				{
					"Document :",
					"Mapping :",
					"MappingValue :",
					"MappingKey ?",
					"String a",
					"Anchor &",
					"String x",
					"Null null",
				},
			},
		},
		"explicit key": {
			input: "? &x\n",
			want: [][]string{
				{
					"Document &",
					"Mapping &",
					"MappingValue &",
					"MappingKey ?",
					"Anchor &",
					"String x",
					"Null null",
					"Null null",
				},
			},
		},
		"explicit key after a str tag": {
			input: "? !!str &x\n",
			want: [][]string{
				{
					"Document &",
					"Mapping &",
					"MappingValue &",
					"MappingKey ?",
					"Tag !!str",
					"Anchor &",
					"String x",
					"Null null",
					"Null null",
				},
			},
		},
		"after a tag": {
			input: "b: !t &x\n",
			want: [][]string{
				{
					"Document :",
					"Mapping :",
					"MappingValue :",
					"String b",
					"Tag !t",
					"Anchor &",
					"String x",
					"Null null",
				},
			},
		},
		"before a line comment": {
			input: "b: &x # c\n",
			want: [][]string{
				{"Document :", "Mapping :", "MappingValue :", "String b", "Anchor &", "String x", "Null null"},
			},
		},
		"below its key": {
			input: "b:\n  &x\n",
			want: [][]string{
				{"Document :", "Mapping :", "MappingValue :", "String b", "Anchor &", "String x", "Null null"},
			},
		},
		"below its dash": {
			input: "-\n  &x\n",
			want: [][]string{
				{"Document -", "Sequence -", "Anchor &", "String x", "Null null"},
			},
		},
		"below a tag of a value": {
			input: "b: !t\n  &x\n",
			want: [][]string{
				{
					"Document :",
					"Mapping :",
					"MappingValue :",
					"String b",
					"Tag !t",
					"Anchor &",
					"String x",
					"Null null",
				},
			},
		},
		"below a tag of an item": {
			input: "- !t\n  &x\n",
			want: [][]string{
				{"Document -", "Sequence -", "Tag !t", "Anchor &", "String x", "Null null"},
			},
		},
		"after a header": {
			input: "--- &x\n",
			want: [][]string{
				{"Document &", "Anchor &", "String x", "Null null"},
			},
		},
		"after a str tag": {
			input: "a: !!str &x\n",
			want: [][]string{
				{
					"Document :",
					"Mapping :",
					"MappingValue :",
					"String a",
					"Tag !!str",
					"Anchor &",
					"String x",
					"Null null",
				},
			},
		},
		"after a merge tag": {
			input: "a: !!merge &x\n",
			want: [][]string{
				{
					"Document :",
					"Mapping :",
					"MappingValue :",
					"String a",
					"Tag !!merge",
					"Anchor &",
					"String x",
					"Null null",
				},
			},
		},
		"after a merge tag of an item": {
			input: "- !!merge &x\n",
			want: [][]string{
				{"Document -", "Sequence -", "Tag !!merge", "Anchor &", "String x", "Null null"},
			},
		},
		"after a merge tag before a marker": {
			input: "a: !!merge &x\n...\n",
			want: [][]string{
				{
					"Document :",
					"Mapping :",
					"MappingValue :",
					"String a",
					"Tag !!merge",
					"Anchor &",
					"String x",
					"Null null",
				},
			},
		},
		"root before a header": {
			input: "&x\n---\nc: 1\n",
			want: [][]string{
				{"Document &", "Anchor &", "String x", "Null null"},
				{"Document :", "Mapping :", "MappingValue :", "String c", "Integer 1"},
			},
		},
		"root before a marker": {
			input: "&x\n...\n",
			want: [][]string{
				{"Document &", "Anchor &", "String x", "Null null"},
			},
		},
		"after a tag of an item before a header": {
			input: "- !t &x\n---\n",
			want: [][]string{
				{"Document -", "Sequence -", "Tag !t", "Anchor &", "String x", "Null null"},
				nil,
			},
		},
		"after a tag of a value before a header": {
			input: "b: !t &x\n---\nc: 1\n",
			want: [][]string{
				{
					"Document :",
					"Mapping :",
					"MappingValue :",
					"String b",
					"Tag !t",
					"Anchor &",
					"String x",
					"Null null",
				},
				{"Document :", "Mapping :", "MappingValue :", "String c", "Integer 1"},
			},
		},
		"explicit key before a header": {
			input: "? &x\n---\n",
			want: [][]string{
				{
					"Document &",
					"Mapping &",
					"MappingValue &",
					"MappingKey ?",
					"Anchor &",
					"String x",
					"Null null",
					"Null null",
				},
				nil,
			},
		},
		"value of an explicit key before a header": {
			input: "? a\n: &x\n---\n",
			want: [][]string{
				{
					"Document :",
					"Mapping :",
					"MappingValue :",
					"MappingKey ?",
					"String a",
					"Anchor &",
					"String x",
					"Null null",
				},
				nil,
			},
		},
		"at the column of its key": {
			input: "b:\n&x\n",
			err:   "anchor is not allowed in this context 2:1",
		},
		"at the column of its dash": {
			input: "-\n&x\n",
			err:   "anchor is not allowed in this sequence context 2:1",
		},
		"at the column of its key below a tag": {
			input: "b: !t\n&x\n",
			err:   "anchor is not allowed in this context 2:1",
		},
		"at the column of its key below an anchor and a tag": {
			input: "b: &y !t\n&x\n",
			err:   "anchor is not allowed in this context 2:1",
		},
		"at the column of its dash below a tag": {
			input: "- !t\n&x\n",
			err:   "anchor is not allowed in this context 2:1",
		},
		"at the column of its dash below an anchor and a str tag": {
			input: "- &y !!str\n&x\n",
			err:   "value is not allowed in this context 2:1",
		},
		"at the column of an explicit key below an anchor and a tag": {
			input: "? a\n: &y !t\n&x\n",
			err:   "anchor is not allowed in this context 3:1",
		},
		"at the column of its key before a marker": {
			input: "b: &y !t\n&x\n...\n",
			err:   "anchor is not allowed in this context 2:1",
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	parses := map[string]func(string, yamlparse.Mode) (*ast.File, error){
		"bytes": func(src string, m yamlparse.Mode) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), m)
		},
		"tokens": func(src string, m yamlparse.Mode) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), m)
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for mode, m := range modes {
				for parse, fn := range parses {
					msg := mode + " from " + parse

					f, err := fn(tc.input, m)
					if tc.err == "" {
						require.NoError(t, err, msg)

						got := make([][]string, 0, len(f.Docs))
						for _, doc := range f.Docs {
							// Ast.Walk fails on a document without a body.
							if doc.Body == nil {
								got = append(got, nil)

								continue
							}

							got = append(got, nodesOf(&ast.File{Docs: []*ast.DocumentNode{doc}}))

							for _, n := range ast.Filter(ast.AnchorType, doc.Body) {
								anchor, ok := n.(*ast.AnchorNode)
								require.True(t, ok, msg)

								null, ok := anchor.Value.(*ast.NullNode)
								require.True(t, ok, msg)

								start, pos := anchor.Start.Position, null.Token.Position
								assert.Equal(t, [2]int{start.Line, start.Column + 1}, [2]int{pos.Line, pos.Column}, msg)
							}
						}

						assert.Equal(t, tc.want, got, msg)

						continue
					}

					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, msg)

					pos := syntaxErr.Token.Position
					assert.Equal(t, tc.err, fmt.Sprintf("%s %d:%d", syntaxErr.Message, pos.Line, pos.Column), msg)
				}
			}
		})
	}
}

func TestParse_PropertiesOfExplicitKeyBelowIndicatorWithoutContent(t *testing.T) {
	t.Parallel()

	// In a block mapping, the anchors and tags of an explicit key without
	// content can stand on lines below the "?", right of its column, with
	// comment lines between them. They hold a null key, as they do on the
	// line of the "?". Go-yaml reads "? !t\n  &x\nb: 1" with the anchor on
	// the value of the key, and it refuses most other such texts.
	tcs := map[string]struct {
		input string
		// The text of the file, when the input parses.
		want string
		// The text of the file in the parse with comments, when it
		// differs.
		wantWithComments string
		// The nodes that hold a comment in the parse with comments, as
		// commentedNodes lists them, when the test checks them.
		comments []string
		// The message and the position of the refusal, as "msg L:C".
		err string
	}{
		"sequence tag on the line of the indicator": {
			// A collection tag holds a null before the ":", as a key tag
			// does in "!!seq : a".
			input: "? !!seq\n: a\n",
			want:  "? !!seq : a\n",
		},
		"anchor below a tag before a key": {
			input: "? !t\n  &x\nb: 1\n",
			want:  "? !t &x:\nb: 1\n",
		},
		"tag below an anchor before a key": {
			input: "? &x\n  !t\nb: 1\n",
			want:  "? &x !t :\nb: 1\n",
		},
		"anchor below a tag before a colon": {
			input: "? !t\n  &x\n: 1\n",
			want:  "? !t &x: 1\n",
		},
		"anchor below a tag in a nested mapping": {
			input: "v:\n  ? !t\n    &x\n  b: 1\n",
			want:  "v:\n  ? !t &x:\n  b: 1\n",
		},
		"anchor below a tag in a sequence entry": {
			input: "- ? !t\n    &x\n  : 1\n",
			want:  "- ? !t &x: 1\n",
		},
		"anchor below a tag before an explicit key": {
			input: "? !t\n  &x\n? b\n",
			want:  "? !t &x:\n? b:\n",
		},
		"anchor below a tag above a comment line and a colon": {
			input:            "? !t\n  &x\n# c\n: 1\n",
			want:             "? !t &x: 1\n",
			wantWithComments: "? !t &x: 1 # c\n",
		},
		"anchor below a tag above an indented comment line and a colon": {
			input:            "? !t\n  &x\n  # c\n: 1\n",
			want:             "? !t &x: 1\n",
			wantWithComments: "? !t &x: 1 # c\n",
		},
		"tag below an anchor above a comment line and a key": {
			input:            "? &x\n  !t\n# c\nb: 1\n",
			want:             "? &x !t :\nb: 1\n",
			wantWithComments: "? &x !t :\n# c\nb: 1\n",
		},
		"comment line between an anchor and a tag": {
			input:    "? &x\n  # c\n  !t\nb: 1\n",
			want:     "? &x !t :\nb: 1\n",
			comments: []string{"Tag !t: # c"},
		},
		"comment line between an anchor and a tag with a comment": {
			input: "? &x\n  # c\n  !t # e\n: 1\n",
			want:  "? &x !t : 1\n",
			// The tag keeps its line comment after the comment line above
			// it. The printer writes the ":" right after the null of the
			// tag. A comment of the null turns the ":" and the value into
			// comment text, so the tag keeps the comment.
			comments: []string{"Tag !t: # c\n# e"},
		},
		"comment line between a tag and an anchor before a colon": {
			input:    "? !t\n  # c\n  &x\n: 1\n",
			want:     "? !t &x: 1\n",
			comments: []string{"Anchor &: # c"},
		},
		"comment line between the indicator and an anchor": {
			input:    "? \n  # c\n  &x\n: 1\n",
			want:     "? &x: 1\n",
			comments: []string{"Anchor &: # c"},
		},
		"anchor below the indicator before a key": {
			input: "? \n  &x\nb: 1\n",
			want:  "? &x:\nb: 1\n",
		},
		"anchor below the indicator before a colon": {
			input: "? \n  &x\n: 1\n",
			want:  "? &x: 1\n",
		},
		"tag and anchor below the indicator": {
			input: "? \n  !t\n  &x\nb: 1\n",
			want:  "? !t &x:\nb: 1\n",
		},
		"anchor and tag below the indicator": {
			input: "? \n  &x\n  !t\nb: 1\n",
			want:  "? &x !t :\nb: 1\n",
		},
		"anchor below a sequence tag": {
			input: "? !!seq\n  &x\n: c\n",
			want:  "? !!seq &x: c\n",
		},
		"sequence tag below an anchor": {
			input: "? &x\n  !!seq\n: c\n",
			want:  "? &x !!seq : c\n",
		},
		"anchor below an ordered map tag": {
			input: "? !!omap\n  &x\n: c\n",
			want:  "? !!omap &x: c\n",
		},
		"anchor below a mapping tag": {
			input: "? !!map\n  &x\n: c\n",
			want:  "? !!map &x: c\n",
		},
		"set tag below an anchor": {
			input: "? &x\n  !!set\n: c\n",
			want:  "? &x !!set : c\n",
		},
		"anchor below a sequence tag in a nested mapping": {
			input: "v:\n  ? !!seq\n    &x\n  : c\n  d: *x\n",
			want:  "v:\n  ? !!seq &x: c\n  d: *x\n",
		},
		"anchor below a tag above a document end marker": {
			input: "? !t\n  &x\n...\n",
			want:  "? !t &x:\n...\n",
		},
		"anchor below a tag above a document header": {
			input: "? !t\n  &x\n---\nb: 1\n",
			want:  "? !t &x:\n---\nb: 1\n",
		},
		"tag below a tag": {
			input: "? !t\n  !u\nb: 1\n",
			err:   "tag is not allowed in this context 2:3",
		},
		"anchor below an anchor": {
			input: "? &x\n  &y\nb: 1\n",
			err:   "anchors cannot be used consecutively 2:3",
		},
		// A property on a later line at the column of the "?" does not
		// belong to the key.
		"anchor at the column of the indicator below a tag": {
			input: "? !t\n&x\nb: 1\n",
			err:   "anchor is not allowed in this context 2:1",
		},
		"tag at the column of the indicator below an anchor": {
			// A tag alone above a ":" belongs to the mapping that the ":"
			// starts, so it cannot start a pair of the mapping of the "?".
			input: "? &x\n!t\n: 1\n",
			err:   "non-map value is specified 2:1",
		},
		"anchor at the column of the indicator below a tag in a nested mapping": {
			input: "v:\n  ? !t\n  &x\n  b: 1\n",
			err:   "anchor is not allowed in this context 3:3",
		},
		"anchor below a tag on the line of a document header": {
			input: "--- ? !t\n  &x\n: b\n",
			err:   "value cannot be placed after document separator 1:5",
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	parses := map[string]func(string, yamlparse.Mode) (*ast.File, error){
		"bytes": func(src string, m yamlparse.Mode) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), m)
		},
		"tokens": func(src string, m yamlparse.Mode) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), m)
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for mode, m := range modes {
				for parse, fn := range parses {
					msg := mode + " from " + parse

					f, err := fn(tc.input, m)
					if tc.err == "" {
						require.NoError(t, err, msg)

						want := tc.want
						if m != 0 && tc.wantWithComments != "" {
							want = tc.wantWithComments
						}

						assert.Equal(t, want, f.String(), msg)

						if m != 0 && tc.comments != nil {
							assert.Equal(t, tc.comments, commentedNodes(f), msg)
						}

						continue
					}

					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, msg)

					pos := syntaxErr.Token.Position
					assert.Equal(t, tc.err, fmt.Sprintf("%s %d:%d", syntaxErr.Message, pos.Line, pos.Column), msg)
				}
			}
		})
	}
}

func TestParse_SecondAnchorOfExplicitKeyWithoutContentInBlockMapping(t *testing.T) {
	t.Parallel()

	// In a block mapping, the properties of an explicit key without
	// content hold one anchor at most, as the properties of every node do.
	// So the parse refuses a second anchor, even with a tag between the
	// two, at the line of the "?" and on the lines below it.
	tcs := map[string]struct {
		input string
		// The position of the refusal, as "L:C".
		err string
	}{
		"tag between two anchors before a key": {
			input: "? &x !t &y\nb: 1\n",
			err:   "1:9",
		},
		"tag between two anchors before a colon": {
			input: "? &x !t &y\n: 1\n",
			err:   "1:9",
		},
		"sequence tag between two anchors before a colon": {
			input: "? &x !!seq &y\n: 1\n",
			err:   "1:12",
		},
		"tag between two anchors with a comment before a key": {
			input: "? &x !t &y # c\nb: 1\n",
			err:   "1:9",
		},
		"tag between two anchors in a nested mapping": {
			input: "v:\n  ? &x !!str &y\n  : 1\n",
			err:   "2:14",
		},
		"tag between two anchors in a sequence entry": {
			input: "- ? &x !t &y\n  : 1\n",
			err:   "1:11",
		},
		"anchor below a tag after an anchor": {
			input: "? &x !t\n  &y\nb: 1\n",
			err:   "2:3",
		},
		"tag and anchor below an anchor": {
			input: "? &x\n  !t &y\nb: 1\n",
			err:   "2:6",
		},
		"anchor below a tag below an anchor": {
			input: "? &x\n  !t\n  &y\n: 1\n",
			err:   "3:3",
		},
		"anchor below a comment line and a tag below an anchor": {
			input: "? &x\n  !t\n  # c\n  &y\n: 1\n",
			err:   "4:3",
		},
		"tag and two anchors below the indicator": {
			input: "? \n  &x\n  !t\n  &y\nb: 1\n",
			err:   "4:3",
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
				parses := map[string]func() (*ast.File, error){
					"bytes": func() (*ast.File, error) {
						return yamlparse.ParseBytes([]byte(tc.input), m)
					},
					"tokens": func() (*ast.File, error) {
						return yamlparse.Parse(yamlscan.Tokenize(tc.input), m)
					},
				}

				for parse, fn := range parses {
					msg := mode + " from " + parse

					_, err := fn()

					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, msg)

					pos := syntaxErr.Token.Position
					assert.Equal(t, "anchors cannot be used consecutively "+tc.err,
						fmt.Sprintf("%s %d:%d", syntaxErr.Message, pos.Line, pos.Column), msg)
				}
			}
		})
	}
}

func TestParse_SecondAnchorAfterTag(t *testing.T) {
	t.Parallel()

	// The properties of a node hold one anchor at most. So the parse
	// refuses a second anchor after a tag, in a block collection and in a
	// flow collection, with content and without it.
	tcs := map[string]struct {
		input string
		// The position of the refusal, as "L:C".
		err string
	}{
		"value of a block mapping": {
			input: "a: &x !t &y v\n",
			err:   "1:10",
		},
		"root scalar": {
			input: "&x !t &y v\n",
			err:   "1:7",
		},
		"implicit key without content in a block mapping": {
			input: "&x !t &y : 1\n",
			err:   "1:7",
		},
		"explicit key with content in a block mapping": {
			input: "? &x !t &y v\n: 1\n",
			err:   "1:9",
		},
		"entry of a block sequence above a block sequence": {
			input: "- &x !t &y\n  - 1\n",
			err:   "1:9",
		},
		"value above a block mapping": {
			input: "a: &x !t &y\n  b: 1\n",
			err:   "1:10",
		},
		"value with a flow sequence": {
			input: "a: &x !t &y [1]\n",
			err:   "1:10",
		},
		"null tag without content above a key": {
			input: "a: &x !!null &y\nb: 1\n",
			err:   "1:14",
		},
		"string tag with content": {
			input: "a: &x !!str &y v\n",
			err:   "1:13",
		},
		"anchor below a tag": {
			input: "a: &x !t\n  &y v\n",
			err:   "2:3",
		},
		"anchor below a tag below an anchor": {
			input: "a: &x\n  !!str\n  &y b\n",
			err:   "3:3",
		},
		"entry of a flow sequence without content": {
			input: "[&x !t &y]\n",
			err:   "1:8",
		},
		"entry of a flow sequence with content": {
			input: "[&x !t &y v]\n",
			err:   "1:8",
		},
		"verbatim tag in a flow sequence": {
			input: "[&x !<!bar> &y]\n",
			err:   "1:13",
		},
		"comment lines in a flow sequence": {
			input: "[&x # c\n  !t # d\n  &y]\n",
			err:   "3:3",
		},
		"value of a flow mapping without content": {
			input: "{a: &x !!str &y }\n",
			err:   "1:14",
		},
		"implicit key of a flow mapping": {
			input: "{&x !t &y v: 1}\n",
			err:   "1:8",
		},
		"explicit key of a flow mapping without content": {
			input: "{? &x !t &y : 1}\n",
			err:   "1:10",
		},
		"explicit key of a flow sequence without content": {
			input: "[? &x !t &y ]\n",
			err:   "1:10",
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
				parses := map[string]func() (*ast.File, error){
					"bytes": func() (*ast.File, error) {
						return yamlparse.ParseBytes([]byte(tc.input), m)
					},
					"tokens": func() (*ast.File, error) {
						return yamlparse.Parse(yamlscan.Tokenize(tc.input), m)
					},
				}

				for parse, fn := range parses {
					msg := mode + " from " + parse

					_, err := fn()

					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, msg)

					pos := syntaxErr.Token.Position
					assert.Equal(t, "anchors cannot be used consecutively "+tc.err,
						fmt.Sprintf("%s %d:%d", syntaxErr.Message, pos.Line, pos.Column), msg)
				}
			}
		})
	}
}

func TestParse_PropertiesOfExplicitKeyAboveKeyOfPairKept(t *testing.T) {
	t.Parallel()

	// A tag and an anchor of an explicit key of a block mapping keep the
	// go-yaml refusal when the anchor does not stand right of the "?", as
	// in "? !t\n&x\n  &y a\n: c".
	tcs := map[string]struct {
		input string
		// The message and the position of the refusal.
		err  string
		line int
		col  int
	}{
		"anchor at the column of the key indicator above a second anchor": {
			input: "? !t\n&x\n  &y a\n: c\n",
			err:   "anchor is not allowed in this context",
			line:  2,
			col:   1,
		},
		"anchor at the column of the key indicator above an alias": {
			input: "m: &m x\n? !t\n&x\n  *m\n: c\n",
			err:   "anchor is not allowed in this context",
			line:  3,
			col:   1,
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
				_, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), m)

				var syntaxErr *yaml.SyntaxError

				require.ErrorAs(t, err, &syntaxErr, mode)
				assert.Equal(t, tc.err, syntaxErr.Message, mode)
				assert.Equal(t, tc.line, syntaxErr.Token.Position.Line, mode)
				assert.Equal(t, tc.col, syntaxErr.Token.Position.Column, mode)
			}
		})
	}
}

func TestParse_PropertiesWithoutContent(t *testing.T) {
	t.Parallel()

	// A tag or an anchor that a "," or the end of a flow collection
	// follows holds an empty node. A secondary scalar tag holds the
	// default value of its type, and every other tag or anchor holds a
	// null. A key of a flow mapping with only properties and neither a "?"
	// nor a ":" reads as its explicit form, as "{&x }" reads as "{? &x }".
	tcs := map[string]struct {
		input string
		// The nodes of the file, as nodesOf lists them, when the input
		// parses.
		want []string
		// The message of the error, when the input does not parse.
		msg string
	}{
		"str tag before a comma in a flow mapping": {
			input: "{a: !!str , b: c}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "String a", "Tag !!str",
				"String ", "MappingValue :", "String b", "String c",
			},
		},
		"converting tag as an implicit key before the end of a flow mapping": {
			// A converting tag such as "!!int" holds a null, not the
			// default value of its type, because the tag does not convert
			// empty content.
			input: "{!!int }\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue !!int", "Tag !!int",
				"Null null", "Null null",
			},
		},
		"str tag as an implicit key right before the end of a flow mapping": {
			input: "{!!str}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue !!str", "Tag !!str",
				"String ", "Null null",
			},
		},
		"verbatim str tag as an implicit key before the end of a flow mapping": {
			// The scanner keeps a verbatim tag whole, so the key reads as
			// it does with "!!str".
			input: "{!<tag:yaml.org,2002:str>}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue !<tag:yaml.org,2002:str>",
				"Tag !<tag:yaml.org,2002:str>", "String ", "Null null",
			},
		},
		"verbatim str tag as an implicit key before a colon": {
			input: "{!<tag:yaml.org,2002:str> : a}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :",
				"Tag !<tag:yaml.org,2002:str>", "String ", "String a",
			},
		},
		"tag before the end of a flow sequence": {
			input: "[!t ]\n",
			want:  []string{"Document [", "Sequence [", "Tag !t", "Null null"},
		},
		"tag before a comma in a flow sequence": {
			input: "[!t , b]\n",
			want:  []string{"Document [", "Sequence [", "Tag !t", "Null null", "String b"},
		},
		"float tag before the end of a flow sequence": {
			input: "[!!float ]\n",
			want:  []string{"Document [", "Sequence [", "Tag !!float", "Null null"},
		},
		"tag before a comma that ends the input": {
			input: "[!t,",
			msg:   "sequence end token ']' not found",
		},
		"tag before the end of a flow mapping": {
			input: "{b: !t }\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "String b",
				"Tag !t", "Null null",
			},
		},
		"tag before a comma in a flow mapping": {
			input: "{a: !t , b: c}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "String a",
				"Tag !t", "Null null", "MappingValue :", "String b", "String c",
			},
		},
		"tag on the line above the end of a flow mapping": {
			input: "{a: !t\n}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "String a",
				"Tag !t", "Null null",
			},
		},
		"tag above a comment line": {
			input: "{a: !t\n# c\n}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "String a",
				"Tag !t", "Null null",
			},
		},
		"tag of a pair in a flow sequence": {
			input: "[b: !t ]\n",
			want:  append(pairInSequence("b"), "Tag !t", "Null null"),
		},
		"tag of a pair on the line above the end of a flow sequence": {
			input: "[a: !t\n]\n",
			want:  append(pairInSequence("a"), "Tag !t", "Null null"),
		},
		"tag of a pair left of its key": {
			input: "[a:\n!t, b]\n",
			want:  append(pairInSequence("a"), "Tag !t", "Null null", "String b"),
		},
		"tag of the value of an explicit key": {
			input: "[? b: !t ]\n",
			want: []string{
				"Document [", "Sequence [", "Mapping :", "MappingValue :",
				"MappingKey ?", "String b", "Tag !t", "Null null",
			},
		},
		"secondary tag before the end of a flow mapping": {
			input: "{a: !!str }\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "String a",
				"Tag !!str", "String ",
			},
		},
		"secondary tag before the end of a flow sequence": {
			input: "[a: !!int ]\n",
			want:  append(pairInSequence("a"), "Tag !!int", "Null null"),
		},
		"anchor before the end of a flow sequence": {
			input: "[&x]\n",
			want:  []string{"Document [", "Sequence [", "Anchor &", "String x", "Null null"},
		},
		"anchor before a comma in a flow sequence": {
			input: "[&x, b]\n",
			want: []string{
				"Document [", "Sequence [", "Anchor &", "String x", "Null null",
				"String b",
			},
		},
		"anchor before the end of a flow mapping": {
			input: "{a: &x}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "String a",
				"Anchor &", "String x", "Null null",
			},
		},
		"anchor before a comma in a flow mapping": {
			input: "{a: &x, b: c}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "String a",
				"Anchor &", "String x", "Null null", "MappingValue :",
				"String b", "String c",
			},
		},
		"anchor on the line above the end of a flow mapping": {
			input: "{a: &x\n}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "String a",
				"Anchor &", "String x", "Null null",
			},
		},
		"anchor above a comment line": {
			input: "{a: &x\n# c\n}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "String a",
				"Anchor &", "String x", "Null null",
			},
		},
		"anchor and tag": {
			input: "[a: &x !t ]\n",
			want:  append(pairInSequence("a"), "Anchor &", "String x", "Tag !t", "Null null"),
		},
		"tag and anchor": {
			input: "[a: !t &x ]\n",
			want:  append(pairInSequence("a"), "Tag !t", "Anchor &", "String x", "Null null"),
		},
		"secondary tag and anchor before the end of a flow sequence": {
			input: "[!!str &x ]\n",
			want: []string{
				"Document [", "Sequence [", "Tag !!str", "Anchor &", "String x",
				"String ",
			},
		},
		"secondary tag and anchor before a comma in a flow sequence": {
			input: "[!!int &x , b]\n",
			want: []string{
				"Document [", "Sequence [", "Tag !!int", "Anchor &", "String x",
				"Null null", "String b",
			},
		},
		"secondary tag and anchor above a comment line": {
			input: "[!!str &x\n# c\n, b]\n",
			want: []string{
				"Document [", "Sequence [", "Tag !!str", "Anchor &", "String x",
				"String ", "String b",
			},
		},
		"secondary tag and anchor before the end of a flow mapping": {
			input: "{a: !!str &x }\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "String a",
				"Tag !!str", "Anchor &", "String x", "String ",
			},
		},
		"secondary tag and anchor of an explicit key": {
			input: "[? !!str &x ]\n",
			want: []string{
				"Document [", "Sequence [", "Mapping &", "MappingValue &",
				"MappingKey ?", "Tag !!str", "Anchor &", "String x", "String ",
				"Null null",
			},
		},
		"tagged explicit key in a flow sequence": {
			input: "[? !t ]\n",
			want: []string{
				"Document [", "Sequence [", "Mapping !t", "MappingValue !t",
				"MappingKey ?", "Tag !t", "Null null", "Null null",
			},
		},
		"anchored explicit key in a flow sequence": {
			input: "[? &x ]\n",
			want: []string{
				"Document [", "Sequence [", "Mapping &", "MappingValue &",
				"MappingKey ?", "Anchor &", "String x", "Null null", "Null null",
			},
		},
		"anchored explicit key above a comment line": {
			input: "[? &x\n# c\n]\n",
			want: []string{
				"Document [", "Sequence [", "Mapping &", "MappingValue &",
				"MappingKey ?", "Anchor &", "String x", "Null null", "Null null",
			},
		},
		"anchored explicit key in a flow mapping": {
			input: "{? &x }\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue &",
				"MappingKey ?", "Anchor &", "String x", "Null null", "Null null",
			},
		},
		"secondary tag of an explicit key": {
			input: "{? !!str }\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue !!str",
				"MappingKey ?", "Tag !!str", "String ", "Null null",
			},
		},
		"integer tag of an explicit key": {
			input: "{? !!int }\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue !!int",
				"MappingKey ?", "Tag !!int", "Null null", "Null null",
			},
		},
		"sequence tag of an explicit key": {
			input: "[? !!seq ]\n",
			want: []string{
				"Document [", "Sequence [", "Mapping !!seq", "MappingValue !!seq",
				"MappingKey ?", "Tag !!seq", "Sequence ]", "Null null",
			},
		},
		"sequence tag of an explicit key in a flow mapping": {
			input: "{? !!seq }\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue !!seq",
				"MappingKey ?", "Tag !!seq", "Sequence }", "Null null",
			},
		},
		"map tag of an explicit key": {
			input: "{? !!map }\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue !!map",
				"MappingKey ?", "Tag !!map", "Null null", "Null null",
			},
		},
		"map tag of an explicit key before a comma": {
			input: "{? !!map , a: b}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue !!map",
				"MappingKey ?", "Tag !!map", "Null null", "Null null",
				"MappingValue :", "String a", "String b",
			},
		},
		"map tag before the end of a flow mapping": {
			input: "{a: !!map }\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "String a",
				"Tag !!map", "Null null",
			},
		},
		"map tag before a comma in a flow sequence": {
			input: "[!!map , a]\n",
			want: []string{
				"Document [", "Sequence [", "Tag !!map", "Null null", "String a",
			},
		},
		"anchored implicit key of a flow mapping": {
			input: "{&x }\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue &", "Anchor &",
				"String x", "Null null", "Null null",
			},
		},
		"anchored implicit key before a comma": {
			input: "{&x , a}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue &", "Anchor &",
				"String x", "Null null", "Null null", "MappingValue a",
				"String a", "Null null",
			},
		},
		"tagged implicit key of a flow mapping": {
			input: "{!t }\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue !t", "Tag !t",
				"Null null", "Null null",
			},
		},
		"tagged implicit key before a comma": {
			input: "{!t , a}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue !t", "Tag !t",
				"Null null", "Null null", "MappingValue a", "String a",
				"Null null",
			},
		},
		"tagged and anchored implicit key of a flow mapping": {
			input: "{!t &x}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue &", "Tag !t",
				"Anchor &", "String x", "Null null", "Null null",
			},
		},
		"anchored and tagged implicit key of a flow mapping": {
			input: "{&x !t }\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue !t", "Anchor &",
				"String x", "Tag !t", "Null null", "Null null",
			},
		},
		"secondary tag and anchor as an implicit key before a comma": {
			input: "{!!int &x ,}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue &", "Tag !!int",
				"Anchor &", "String x", "Null null", "Null null",
			},
		},
		"sequence tag as an implicit key": {
			input: "{!!seq }\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue !!seq", "Tag !!seq",
				"Sequence }", "Null null",
			},
		},
		"anchored implicit key before a comment": {
			input: "{&x # c\n}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue &", "Anchor &",
				"String x", "Null null", "Null null",
			},
		},
		"anchored implicit key before an alias": {
			// An alias cannot take an anchor, so the parse refuses the
			// key.
			input: "{&x *y}\n",
			msg:   "could not find flow map content",
		},
		"secondary tag as an implicit key before a comma": {
			input: "{!!int ,}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue !!int", "Tag !!int",
				"Null null", "Null null",
			},
		},
		"secondary tag as an implicit key before a pair": {
			input: "{!!str , a: b}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue !!str", "Tag !!str",
				"String ", "Null null", "MappingValue :", "String a", "String b",
			},
		},
		"secondary tag as an implicit key after a pair": {
			input: "{a: b, !!str ,}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "String a", "String b",
				"MappingValue !!str", "Tag !!str", "String ", "Null null",
			},
		},
		"tag right before the end of a flow sequence": {
			input: "[!t]\n",
			want:  []string{"Document [", "Sequence [", "Tag !t", "Null null"},
		},
		"tag of a pair right before the end of a flow sequence": {
			input: "[a: !t]\n",
			want:  append(pairInSequence("a"), "Tag !t", "Null null"),
		},
		"tag right before the end of a nested flow sequence": {
			input: "[[!t]]\n",
			want: []string{
				"Document [", "Sequence [", "Sequence [", "Tag !t", "Null null",
			},
		},
		"tag right before the end of a flow mapping": {
			input: "{a: !t}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "String a",
				"Tag !t", "Null null",
			},
		},
		"verbatim tag with a comma in a flow sequence": {
			input: "[!<tag:yaml.org,2002:str> x]\n",
			want: []string{
				"Document [", "Sequence [", "Tag !<tag:yaml.org,2002:str>", "String x",
			},
		},
		"verbatim tag with a comma before the end of a flow sequence": {
			input: "[!<tag:yaml.org,2002:str> ]\n",
			want: []string{
				"Document [", "Sequence [", "Tag !<tag:yaml.org,2002:str>", "String ",
			},
		},
		"verbatim tag with a comma in a flow mapping": {
			input: "{a: !<tag:yaml.org,2002:str> x}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "String a",
				"Tag !<tag:yaml.org,2002:str>", "String x",
			},
		},
		"verbatim tag with a comma before a comma": {
			input: "{a: !<tag:yaml.org,2002:int> , b: c}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "String a",
				"Tag !<tag:yaml.org,2002:int>", "Null null",
				"MappingValue :", "String b", "String c",
			},
		},
		"verbatim tag with a comma of an explicit key": {
			input: "[? !<tag:yaml.org,2002:str> ]\n",
			want: []string{
				"Document [", "Sequence [", "Mapping !<tag:yaml.org,2002:str>",
				"MappingValue !<tag:yaml.org,2002:str>", "MappingKey ?",
				"Tag !<tag:yaml.org,2002:str>", "String ", "Null null",
			},
		},
		"tagged and anchored explicit key before a comma": {
			input: "{? !t &x , b: c}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue &",
				"MappingKey ?", "Tag !t", "Anchor &", "String x", "Null null",
				"Null null", "MappingValue :", "String b", "String c",
			},
		},
	}

	readings := map[string]func(src string) (*ast.File, error){
		"bytes": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), 0)
		},
		"scanner tokens": func(src string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), 0)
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

				msg := tc.msg
				if msg != "" {
					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, reading)
					assert.Equal(t, msg, syntaxErr.Message, reading)

					continue
				}

				require.NoError(t, err, reading)
				assert.Equal(t, tc.want, nodesOf(f), reading)
			}
		})
	}
}

func TestParse_PropertiesWithoutContentPosition(t *testing.T) {
	t.Parallel()

	// The null of a tag or an anchor without content sits one column after
	// the start of the tag or the anchor. Go-yaml places the null of a tag
	// or an anchor without a value in a block mapping there too. The line
	// and the column count from 1, as go-yaml counts them.
	tcs := map[string]struct {
		input string
		// The line and the column of each null, in the order of
		// [ast.Filter].
		want []string
	}{
		"converting tag and anchor in a flow sequence": {
			// The null of a converting tag sits one column after the start
			// of the last property, as the default value of a secondary
			// scalar tag does.
			input: "[!!int &x ]\n",
			want:  []string{"1:9"},
		},
		"tag in a flow sequence": {
			input: "[!t ]\n",
			want:  []string{"1:3"},
		},
		"tag in a flow mapping": {
			input: "{a:  !t , b: c}\n",
			want:  []string{"1:7"},
		},
		"anchor in a flow mapping": {
			input: "{a: &x\n}\n",
			want:  []string{"1:6"},
		},
		"anchor of an explicit key": {
			input: "[? &x ]\n",
			want:  []string{"1:5", "1:5"},
		},
		"map tag of an explicit key": {
			input: "{? !!map }\n",
			want:  []string{"1:5", "1:5"},
		},
		"secondary tag of an explicit key": {
			input: "{? !!str }\n",
			want:  []string{"1:5"},
		},
		"anchor of an implicit key": {
			input: "{&x }\n",
			want:  []string{"1:3", "1:3"},
		},
		"tag and anchor of an implicit key": {
			input: "{!t &x}\n",
			want:  []string{"1:6", "1:6"},
		},
		"anchor of an implicit key before a pair": {
			input: "{&x , a}\n",
			want:  []string{"1:3", "1:3", "1:8"},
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

func TestParse_KeyPropertiesBeforeColon(t *testing.T) {
	t.Parallel()

	// The node of an explicit key in a flow collection can hold anchors
	// and tags without content before the ":" of the pair. It can hold
	// them before a "," or the end of the collection too. The properties
	// hold the same empty node there, and the ":" takes the value of the
	// key. Go-yaml refuses each of these keys that has an anchor or a tag
	// other than a secondary tag. It gives a secondary tag a null.
	tcs := map[string]struct {
		input string
		// The nodes of the file, as nodesOf lists them, when the input
		// parses.
		want []string
		// The message of the error, when the input does not parse.
		msg string
	}{
		"anchor": {
			input: "{? &x : 1}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "MappingKey ?",
				"Anchor &", "String x", "Null null", "Integer 1",
			},
		},
		"anchor and secondary tag": {
			input: "{? &x !!int : 1}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "MappingKey ?",
				"Anchor &", "String x", "Tag !!int", "Null null", "Integer 1",
			},
		},
		"secondary tag and anchor": {
			input: "{? !!int &x : 1}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "MappingKey ?",
				"Tag !!int", "Anchor &", "String x", "Null null", "Integer 1",
			},
		},
		"anchor and tag": {
			input: "{? &x !t : 1}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "MappingKey ?",
				"Anchor &", "String x", "Tag !t", "Null null", "Integer 1",
			},
		},
		"tag and anchor": {
			input: "{? !t &x : 1}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "MappingKey ?",
				"Tag !t", "Anchor &", "String x", "Null null", "Integer 1",
			},
		},
		"tag": {
			input: "{? !t : 1}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "MappingKey ?",
				"Tag !t", "Null null", "Integer 1",
			},
		},
		"secondary tag": {
			input: "{? !!int : 1}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "MappingKey ?",
				"Tag !!int", "Null null", "Integer 1",
			},
		},
		"string tag": {
			input: "{? !!str : 1}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "MappingKey ?",
				"Tag !!str", "String ", "Integer 1",
			},
		},
		"sequence tag": {
			input: "{? !!seq : 1}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "MappingKey ?",
				"Tag !!seq", "Sequence :", "Integer 1",
			},
		},
		"anchor and map tag": {
			input: "{? &x !!map : 1}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "MappingKey ?",
				"Anchor &", "String x", "Tag !!map", "Null null", "Integer 1",
			},
		},
		"anchor in a flow sequence": {
			input: "[? &x : 1]\n",
			want: []string{
				"Document [", "Sequence [", "Mapping :", "MappingValue :",
				"MappingKey ?", "Anchor &", "String x", "Null null", "Integer 1",
			},
		},
		"anchor and secondary tag in a flow sequence": {
			input: "[? &x !!int : 1, b]\n",
			want: []string{
				"Document [", "Sequence [", "Mapping :", "MappingValue :",
				"MappingKey ?", "Anchor &", "String x", "Tag !!int", "Null null",
				"Integer 1", "String b",
			},
		},
		"anchor before a colon without a value": {
			input: "{? &x : , a: b}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "MappingKey ?",
				"Anchor &", "String x", "Null null", "Null null",
				"MappingValue :", "String a", "String b",
			},
		},
		"anchor above the colon": {
			input: "{? &x\n: 1}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "MappingKey ?",
				"Anchor &", "String x", "Null null", "Integer 1",
			},
		},
		"anchor above a comment line and the colon": {
			input: "{? &x\n# c\n: 1}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "MappingKey ?",
				"Anchor &", "String x", "Null null", "Integer 1",
			},
		},
		"alias of the anchored key": {
			input: "{? &x : 1, k: *x}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "MappingKey ?",
				"Anchor &", "String x", "Null null", "Integer 1",
				"MappingValue :", "String k", "Alias *", "String x",
			},
		},
		"anchor and two tags": {
			input: "{? &x !t !u : 1}\n",
			msg:   "could not find anchor value",
		},
		"tag of a value before a colon": {
			input: "[a: !t : 1]\n",
			msg:   "found an invalid key for this map",
		},
		"anchor before the question mark": {
			// Go-yaml reads the tag on the key. The copy refuses an anchor
			// or a tag before the "?" of any pair in a flow collection.
			input: "[&x ? !!str : 1]\n",
			msg:   "mapping keys are not allowed after anchor in a flow collection",
		},
		"anchor before the question mark and a later entry": {
			input: "[&x ? !!seq : 1, b]\n",
			msg:   "mapping keys are not allowed after anchor in a flow collection",
		},
	}

	readings := map[string]func(src string) (*ast.File, error){
		"bytes": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), 0)
		},
		"scanner tokens": func(src string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), 0)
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

func TestParse_KeyPropertiesBeforeColonPosition(t *testing.T) {
	t.Parallel()

	// The null of the properties of an explicit key before the ":" of the
	// pair sits one column after the start of the last tag or anchor. The
	// same holds before a "," or the end of the collection. The line and
	// the column count from 1, as go-yaml counts them.
	tcs := map[string]struct {
		input string
		// The line and the column of each null, in the order of
		// [ast.Filter].
		want []string
	}{
		"anchor": {
			input: "{? &x : 1}\n",
			want:  []string{"1:5"},
		},
		"anchor above the colon": {
			input: "{? &x\n: 1}\n",
			want:  []string{"1:5"},
		},
		"tag": {
			input: "{?  !t : 1}\n",
			want:  []string{"1:6"},
		},
		"anchor and tag": {
			input: "[? &x !t : 1]\n",
			want:  []string{"1:8"},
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

func TestParse_ImplicitKeyPropertiesBeforeColon(t *testing.T) {
	t.Parallel()

	// The implicit key of an entry of a flow mapping, or of a single pair
	// of a flow sequence, can hold only anchors and tags before the ":" of
	// the pair. The key reads as its explicit form reads, as in
	// TestParse_KeyPropertiesBeforeColon, but the AST does not hold a
	// MappingKey node for a "?" that the text lacks. Go-yaml refuses each
	// of these keys that has an anchor or a tag other than a secondary
	// scalar tag.
	tcs := map[string]struct {
		input string
		// The nodes of the file, as nodesOf lists them, when the input
		// parses.
		want []string
		// The nodes that hold a comment in the parse with comments, as
		// commentedNodes lists them.
		comments []string
		// The message of the error, when the input does not parse.
		msg string
	}{
		"anchor and str tag of a key in a flow sequence with an alias": {
			// The anchor belongs to the key, as for "[? &x !!str : a]", so
			// the alias names "". Go-yaml puts the anchor on the mapping
			// of the pair.
			input: "[&x !!str : a, *x]\n",
			want: []string{
				"Document [", "Sequence [", "Mapping :", "MappingValue :", "Anchor &",
				"String x", "Tag !!str", "String ", "String a", "Alias *", "String x",
			},
		},
		"tag": {
			input: "{!t : a}\n",
			want:  propertiesPair("{", "Tag !t", "Null null", "String a"),
		},
		"anchor": {
			input: "{&x : a}\n",
			want:  propertiesPair("{", "Anchor &", "String x", "Null null", "String a"),
		},
		"tag after a pair": {
			input: "{a: b, !t : c}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "String a", "String b",
				"MappingValue :", "Tag !t", "Null null", "String c",
			},
		},
		"anchor after a pair": {
			input: "{a: b, &x : c}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "String a", "String b",
				"MappingValue :", "Anchor &", "String x", "Null null", "String c",
			},
		},
		"tag and anchor": {
			input: "{!t &x : a}\n",
			want:  propertiesPair("{", "Tag !t", "Anchor &", "String x", "Null null", "String a"),
		},
		"anchor and tag": {
			input: "{&x !t : a}\n",
			want:  propertiesPair("{", "Anchor &", "String x", "Tag !t", "Null null", "String a"),
		},
		"string tag and anchor": {
			input: "{!!str &x : a}\n",
			want:  propertiesPair("{", "Tag !!str", "Anchor &", "String x", "String ", "String a"),
		},
		"anchor and integer tag": {
			input: "{&x !!int : a}\n",
			want:  propertiesPair("{", "Anchor &", "String x", "Tag !!int", "Null null", "String a"),
		},
		"verbatim tag": {
			input: "{!<tag:x> : a}\n",
			want:  propertiesPair("{", "Tag !<tag:x>", "Null null", "String a"),
		},
		"sequence tag": {
			input: "{!!seq : a}\n",
			want:  propertiesPair("{", "Tag !!seq", "Sequence :", "String a"),
		},
		"map tag": {
			input: "{!!map : a}\n",
			want:  propertiesPair("{", "Tag !!map", "Null null", "String a"),
		},
		"string tag": {
			input: "{!!str : a}\n",
			want:  propertiesPair("{", "Tag !!str", "String ", "String a"),
		},
		"tag before a colon without a value": {
			input: "{!t : }\n",
			want:  propertiesPair("{", "Tag !t", "Null null", "Null null"),
		},
		"tag above the colon": {
			input: "{!t\n: a}\n",
			want:  propertiesPair("{", "Tag !t", "Null null", "String a"),
		},
		"tag with a line comment above the colon": {
			input:    "{!t # c\n: a}\n",
			want:     propertiesPair("{", "Tag !t", "Null null", "String a"),
			comments: []string{"Tag !t: # c"},
		},
		"tag above a comment line and the colon": {
			input:    "{!t\n# c\n: a}\n",
			want:     propertiesPair("{", "Tag !t", "Null null", "String a"),
			comments: []string{"String a: # c"},
		},
		"anchor above a comment line and the colon": {
			input:    "{&x\n# c\n: a}\n",
			want:     propertiesPair("{", "Anchor &", "String x", "Null null", "String a"),
			comments: []string{"String a: # c"},
		},
		"tag and anchor above the colon": {
			input: "{!t &x\n: a}\n",
			want:  propertiesPair("{", "Tag !t", "Anchor &", "String x", "Null null", "String a"),
		},
		"anchor above a tag": {
			input: "{&x\n!t : a}\n",
			want:  propertiesPair("{", "Anchor &", "String x", "Tag !t", "Null null", "String a"),
		},
		"alias of the anchored key": {
			input: "{&x : a, k: *x}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "Anchor &", "String x",
				"Null null", "String a", "MappingValue :", "String k", "Alias *", "String x",
			},
		},
		"tag in a flow sequence": {
			input: "[!t : b]\n",
			want:  propertiesPair("[", "Tag !t", "Null null", "String b"),
		},
		"anchor in a flow sequence": {
			input: "[&x : b]\n",
			want:  propertiesPair("[", "Anchor &", "String x", "Null null", "String b"),
		},
		"tag after an item of a flow sequence": {
			input: "[a, !t : c]\n",
			want: []string{
				"Document [", "Sequence [", "String a", "Mapping :", "MappingValue :",
				"Tag !t", "Null null", "String c",
			},
		},
		"tag before an item of a flow sequence": {
			input: "[!t : b, c]\n",
			want:  append(propertiesPair("[", "Tag !t", "Null null", "String b"), "String c"),
		},
		"tag below a comment line in a flow sequence": {
			input: "[x,\n# c\n!t : b]\n",
			want: []string{
				"Document [", "Sequence [", "String x", "Mapping :", "MappingValue :",
				"Tag !t", "Null null", "String b",
			},
			comments: []string{"MappingValue :: # c"},
		},
		"anchor below a comment line in a flow sequence": {
			input: "[x,\n# c\n&x : b]\n",
			want: []string{
				"Document [", "Sequence [", "String x", "Mapping :", "MappingValue :",
				"Anchor &", "String x", "Null null", "String b",
			},
			comments: []string{"MappingValue :: # c"},
		},
		"anchor and string tag in a flow sequence": {
			// The anchor sits on the key, as in "[? &x !!str : a]", and
			// not on the mapping of the pair.
			input: "[&x !!str : a]\n",
			want:  propertiesPair("[", "Anchor &", "String x", "Tag !!str", "String ", "String a"),
		},
		"string tag below a comment line in a flow sequence": {
			input:    "[\n# c\n!!str : b]\n",
			want:     propertiesPair("[", "Tag !!str", "String ", "String b"),
			comments: []string{"MappingValue :: # c"},
		},
		"tag of a value before a colon": {
			// The value of a pair cannot hold an implicit key.
			input: "[a: !t : b]\n",
			msg:   "found an invalid key for this map",
		},
		"string tag before an implicit key in the value": {
			input: "[!!str : b: c]\n",
			msg:   "mapping value is not allowed in this context",
		},
		"tag before an implicit key in the value": {
			input: "[!t : b: c]\n",
			msg:   "mapping value is not allowed in this context",
		},
		"anchor before an implicit key in the value": {
			input: "[&x : b: c]\n",
			msg:   "mapping value is not allowed in this context",
		},
		// The anchor after a sequence tag holds an empty sequence, as the
		// tag does without the anchor, and the tag holds the anchor.
		"sequence tag and anchor": {
			input: "{!!seq &x : a}\n",
			want:  propertiesPair("{", "Tag !!seq", "Anchor &", "String x", "Sequence :", "String a"),
		},
		"sequence tag and anchor after a pair": {
			input: "{a: b, !!seq &x : a}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "String a", "String b",
				"MappingValue :", "Tag !!seq", "Anchor &", "String x", "Sequence :", "String a",
			},
		},
		"sequence tag and anchor in a flow sequence": {
			input: "[!!seq &x : a]\n",
			want:  propertiesPair("[", "Tag !!seq", "Anchor &", "String x", "Sequence :", "String a"),
		},
		// An implicit key of a flow sequence stands on one line.
		"tag above the colon in a flow sequence": {
			input: "[!t\n: b]\n",
			msg:   "found an invalid key for this map",
		},
		"anchor above the colon in a flow sequence": {
			input: "[&x\n: b]\n",
			msg:   "found an invalid key for this map",
		},
		"tag with a line comment above the colon in a flow sequence": {
			input: "[!t # c\n: b]\n",
			msg:   "found an invalid key for this map",
		},
		"anchor above a tag in a flow sequence": {
			input: "[&x\n!t : b]\n",
			msg:   "found an invalid key for this map",
		},
		// Two keys of only properties both hold a null. The error names
		// the later key by that null.
		"two anchored keys": {
			input: "{&x : a, &y : b}\n",
			msg:   `mapping key "null" already defined at [1:2]`,
		},
		"two tagged keys": {
			input: "{!t : a, !u : b}\n",
			msg:   `mapping key "null" already defined at [1:2]`,
		},
	}

	readings := map[string]func(src string) (*ast.File, error){
		"bytes": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), 0)
		},
		"scanner tokens": func(src string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), 0)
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

				if reading == "scanner tokens with comments" {
					assert.Equal(t, tc.comments, commentedNodes(f), reading)
				}
			}
		})
	}
}

func TestParse_ImplicitKeyPropertiesBeforeColonPosition(t *testing.T) {
	t.Parallel()

	// The null of the properties of an implicit key before the ":" of the
	// pair sits one column after the start of the last tag or anchor, as
	// for an explicit key. The line and the column count from 1, as
	// go-yaml counts them.
	tcs := map[string]struct {
		input string
		// The line and the column of each null, in the order of
		// [ast.Filter].
		want []string
	}{
		"tag": {
			input: "{!t : a}\n",
			want:  []string{"1:3"},
		},
		"tag and anchor": {
			input: "{!t &x : a}\n",
			want:  []string{"1:6"},
		},
		"anchor above the colon": {
			input: "{&x\n: a}\n",
			want:  []string{"1:3"},
		},
		"anchor in a flow sequence": {
			input: "[a, &x : b]\n",
			want:  []string{"1:6"},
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

func TestParse_BlockKeyPropertiesBeforeColon(t *testing.T) {
	t.Parallel()

	// The implicit key of a block mapping can hold only anchors and tags
	// before the ":" of the pair, on the line of the ":". The key then
	// holds a null, or the default value of a secondary scalar tag. The
	// properties start their line or follow a "-", a "?", or the ":" of an
	// explicit key. Go-yaml refuses each of these keys that has an anchor or
	// a tag other than a secondary scalar tag. It also refuses a later pair,
	// because its lexer folds the next line into the plain value of the
	// first pair.
	tcs := map[string]struct {
		input string
		// The nodes of the file, as nodesOf lists them, when the input
		// parses.
		want []string
		// The message of the error, when the input does not parse.
		msg string
	}{
		"tag": {
			input: "!t : b\n",
			want:  blockPropertiesPair("Tag !t", "Null null", "String b"),
		},
		"anchor": {
			input: "&x : b\n",
			want:  blockPropertiesPair("Anchor &", "String x", "Null null", "String b"),
		},
		"anchor before a pair": {
			input: "&a : a\nb: 1\n",
			want: append(
				blockPropertiesPair("Anchor &", "String a", "Null null", "String a"),
				"MappingValue :", "String b", "Integer 1",
			),
		},
		"anchor after a pair": {
			input: "x: 1\n&a : a\nb: 1\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "String x", "Integer 1",
				"MappingValue :", "Anchor &", "String a", "Null null", "String a",
				"MappingValue :", "String b", "Integer 1",
			},
		},
		"anchor in a sequence entry": {
			input: "- &a : a\n",
			want: []string{
				"Document -", "Sequence -", "Mapping :", "MappingValue :",
				"Anchor &", "String a", "Null null", "String a",
			},
		},
		"anchor before a pair in a sequence entry": {
			input: "- &a : a\n  b: 1\n",
			want: []string{
				"Document -", "Sequence -", "Mapping :", "MappingValue :",
				"Anchor &", "String a", "Null null", "String a",
				"MappingValue :", "String b", "Integer 1",
			},
		},
		"tag in a sequence entry": {
			input: "- !t : b\n",
			want: []string{
				"Document -", "Sequence -", "Mapping :", "MappingValue :",
				"Tag !t", "Null null", "String b",
			},
		},
		"anchor in a nested mapping": {
			input: "a:\n  &x : b\n  c: d\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "String a", "Mapping :",
				"MappingValue :", "Anchor &", "String x", "Null null", "String b",
				"MappingValue :", "String c", "String d",
			},
		},
		"tag and anchor": {
			input: "!t &x : b\n",
			want:  blockPropertiesPair("Tag !t", "Anchor &", "String x", "Null null", "String b"),
		},
		"anchor and tag": {
			input: "&x !t : b\n",
			want:  blockPropertiesPair("Anchor &", "String x", "Tag !t", "Null null", "String b"),
		},
		"string tag and anchor": {
			input: "!!str &x : a\n",
			want:  blockPropertiesPair("Tag !!str", "Anchor &", "String x", "String ", "String a"),
		},
		"alias of the anchored key": {
			input: "&x : b\nc: *x\n",
			want: append(
				blockPropertiesPair("Anchor &", "String x", "Null null", "String b"),
				"MappingValue :", "String c", "Alias *", "String x",
			),
		},
		"anchor and integer tag": {
			// The anchor sits on the key, not on the mapping.
			input: "&x !!int : a\nb: *x\n",
			want: append(
				blockPropertiesPair("Anchor &", "String x", "Tag !!int", "Null null", "String a"),
				"MappingValue :", "String b", "Alias *", "String x",
			),
		},
		"verbatim tag": {
			input: "!<tag:x> : a\n",
			want:  blockPropertiesPair("Tag !<tag:x>", "Null null", "String a"),
		},
		"sequence tag": {
			input: "!!seq : a\n",
			want:  blockPropertiesPair("Tag !!seq", "Null null", "String a"),
		},
		"map tag": {
			input: "!!map : a\n",
			want:  blockPropertiesPair("Tag !!map", "Null null", "String a"),
		},
		"null tag before a pair": {
			input: "!!null : a\nb: c\n",
			want: append(
				blockPropertiesPair("Tag !!null", "Null null", "String a"),
				"MappingValue :", "String b", "String c",
			),
		},
		"null tag before a pair in a sequence entry": {
			input: "- !!null : a\n  b: c\n",
			want: []string{
				"Document -", "Sequence -", "Mapping :", "MappingValue :",
				"Tag !!null", "Null null", "String a",
				"MappingValue :", "String b", "String c",
			},
		},
		"null tag below a sequence entry": {
			input: "-\n  !!null : a\n  b: !!str\n",
			want: []string{
				"Document -", "Sequence -", "Mapping :", "MappingValue :",
				"Tag !!null", "Null null", "String a",
				"MappingValue :", "String b", "Tag !!str", "Null null",
			},
		},
		// The token of an empty block scalar takes the position of the
		// token after it, so it stands on the line of the properties.
		"anchor below an explicit key that holds an empty block scalar": {
			input: "? |\n&x : b\n",
			want: []string{
				"Document |", "Mapping |", "MappingValue |", "MappingKey ?", "Literal |", "String ", "Null null",
				"MappingValue :", "Anchor &", "String x", "Null null", "String b",
			},
		},
		"tag below an explicit key that holds an empty block scalar": {
			input: "? |\n!t : b\n",
			want: []string{
				"Document |", "Mapping |", "MappingValue |", "MappingKey ?", "Literal |", "String ", "Null null",
				"MappingValue :", "Tag !t", "Null null", "String b",
			},
		},
		"anchor below a pair that holds an empty block scalar": {
			input: "a: |\n&x : b\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "String a", "Literal |", "String ",
				"MappingValue :", "Anchor &", "String x", "Null null", "String b",
			},
		},
		// A pair value cannot hold an implicit key.
		"tag of a value before a colon": {
			input: "a: !t : b\n",
			msg:   "found an invalid key for this map",
		},
		"anchor of a value before a colon": {
			input: "a: &x : b\n",
			msg:   "mapping value is not allowed in this context",
		},
		// Go-yaml groups only the "!!str" with the ":", so it reads
		// {a: {"": b}} and anchors the inner mapping.
		"anchor and string tag of a value before a colon": {
			input: "a: &x !!str : b\n",
			msg:   "mapping value is not allowed in this context",
		},
		"anchor and string tag of a value before a colon without a value": {
			input: "a: &x !!str :\n",
			msg:   "mapping value is not allowed in this context",
		},
		"anchor and null tag of a value before a colon": {
			input: "a: &x !!null : b\n",
			msg:   "mapping value is not allowed in this context",
		},
		"anchor and verbatim string tag of a value before a colon": {
			input: "a: &x !<tag:yaml.org,2002:str> : b\n",
			msg:   "mapping value is not allowed in this context",
		},
		"anchor and mapping tag of a value before a colon": {
			input: "a: &x !!map : b\n",
			msg:   "mapping value is not allowed in this context",
		},
		"string tag and anchor of a value before a colon": {
			input: "a: !!str &x : b\n",
			msg:   "mapping value is not allowed in this context",
		},
		"anchor and string tag of a nested value before a colon": {
			input: "- a: &x !!str : b\n  c: d\n",
			msg:   "mapping value is not allowed in this context",
		},
		"anchor and string tag of the value of a flow collection key before a colon": {
			input: "[a]: &x !!str : b\n",
			msg:   "mapping value is not allowed in this context",
		},
		// The mapping can start on the line below the anchor of the value.
		"anchor of a value above a string tag before a colon": {
			input: "a: &x\n  !!str : b\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "String a", "Anchor &", "String x",
				"Mapping :", "MappingValue :", "Tag !!str", "String ", "String b",
			},
		},
		// The properties after a "?" start a compact mapping in the node
		// of the explicit key. Go-yaml ends the explicit key at the ":"
		// after "!!str", so it reads "? !!str : b" as {"": b}.
		"tag after an explicit key indicator": {
			input: "? !t : b\n",
			want:  explicitPropertiesPair("b", "Tag !t", "Null null", "String b", "Null null"),
		},
		"anchor after an explicit key indicator": {
			input: "? &x : b\n",
			want:  explicitPropertiesPair("b", "Anchor &", "String x", "Null null", "String b", "Null null"),
		},
		"string tag after an explicit key indicator": {
			input: "? !!str : b\n: c\n",
			want:  explicitPropertiesPair(":", "Tag !!str", "String ", "String b", "String c"),
		},
		"anchor and string tag after an explicit key indicator": {
			input: "? &x !!str : b\n",
			want: explicitPropertiesPair(
				"b", "Anchor &", "String x", "Tag !!str", "String ", "String b", "Null null",
			),
		},
		"string tag and anchor after an explicit key indicator": {
			input: "? !!str &x : b\n: c\n",
			want: explicitPropertiesPair(
				":", "Tag !!str", "Anchor &", "String x", "String ", "String b", "String c",
			),
		},
		"anchor and string tag below an explicit key indicator": {
			input: "?\n  &x !!str : b\n: c\n",
			want: explicitPropertiesPair(
				":", "Anchor &", "String x", "Tag !!str", "String ", "String b", "String c",
			),
		},
		"anchor and string tag below the tag of an explicit key": {
			// The tag on the line of the "?" sits on the mapping.
			input: "? !t\n  &x !!str : b\n: c\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "MappingKey ?", "Tag !t",
				"Mapping :", "MappingValue :",
				"Anchor &", "String x", "Tag !!str", "String ", "String b", "String c",
			},
		},
		"anchor and string tag before a pair in an explicit key": {
			input: "? &x !!str : b\n  c: d\n: e\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "MappingKey ?",
				"Mapping :", "MappingValue :",
				"Anchor &", "String x", "Tag !!str", "String ", "String b",
				"MappingValue :", "String c", "String d", "String e",
			},
		},
		"anchor and string tag before an empty key in an explicit key": {
			// The second ":" stands at the column of the anchor, so it
			// starts a pair of the mapping in the explicit key.
			input: "? &x !!str : b\n  : c\n",
			want: []string{
				"Document c", "Mapping c", "MappingValue c", "MappingKey ?",
				"Mapping :", "MappingValue :",
				"Anchor &", "String x", "Tag !!str", "String ", "String b",
				"MappingValue :", "Null null", "String c", "Null null",
			},
		},
		"anchor and string tag before a colon left of the key in an explicit key": {
			input: "? &x !!str : b\n : c\n",
			msg:   "value is not allowed in this context",
		},
		"anchor and string tag below an explicit key indicator before a colon left of the key": {
			// The parser refuses the first ":", as it does for the plain
			// key of "?\n    a : b\n  : c\n".
			input: "?\n    &x !!str : b\n  : c\n",
			msg:   "mapping value is not allowed in this context",
		},
		"map tag before a pair on the line of an explicit key indicator": {
			input: "? !!map a: b\n  : c\n",
			msg:   "mapping value is not allowed in this context",
		},
		"anchor and string tag after two explicit key indicators": {
			input: "? ? &x !!str : b\n  : c\n: d\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "MappingKey ?",
				"Mapping :", "MappingValue :", "MappingKey ?", "Mapping :", "MappingValue :",
				"Anchor &", "String x", "Tag !!str", "String ", "String b", "String c", "String d",
			},
		},
		"explicit key indicator after a document header": {
			input: "--- ? &x : b\n",
			msg:   "value cannot be placed after document separator",
		},
		"explicit key indicator after a colon": {
			input: "a: ? &x : b\n",
			msg:   "mapping value is not allowed in this context",
		},
		// The properties after the ":" of an explicit key start a compact
		// mapping in the value of that key. Go-yaml refuses these texts.
		"anchor after the colon of an explicit key": {
			input: "? a\n: &x : b\n",
			want:  explicitValuePropertiesPair("Anchor &", "String x", "Null null", "String b"),
		},
		"tag after the colon of an explicit key": {
			input: "? a\n: !t : b\n",
			want:  explicitValuePropertiesPair("Tag !t", "Null null", "String b"),
		},
		"map tag after the colon of an explicit key": {
			// The tag sits on the key, not on the mapping.
			input: "? a\n: !!map : b\n",
			want:  explicitValuePropertiesPair("Tag !!map", "Null null", "String b"),
		},
		"tag and anchor after the colon of an explicit key": {
			input: "? a\n: !t &x : b\n",
			want:  explicitValuePropertiesPair("Tag !t", "Anchor &", "String x", "Null null", "String b"),
		},
		"anchor and tag after the colon of an explicit key": {
			input: "? a\n: &x !t : b\n",
			want:  explicitValuePropertiesPair("Anchor &", "String x", "Tag !t", "Null null", "String b"),
		},
		"string tag and anchor after the colon of an explicit key": {
			input: "? a\n: !!str &x : b\n",
			want:  explicitValuePropertiesPair("Tag !!str", "Anchor &", "String x", "String ", "String b"),
		},
		"anchor after the colon of an explicit key before a pair": {
			input: "? a\n: &x : b\n  c: d\ne: f\n",
			want: append(
				explicitValuePropertiesPair("Anchor &", "String x", "Null null", "String b"),
				"MappingValue :", "String c", "String d",
				"MappingValue :", "String e", "String f",
			),
		},
		"anchor after the colon of an explicit key above a colon": {
			// The last ":" starts a pair of the outer mapping.
			input: "? a\n: &x : b\n: c\n",
			want: append(
				explicitValuePropertiesPair("Anchor &", "String x", "Null null", "String b"),
				"MappingValue :", "Null null", "String c",
			),
		},
		"anchor after the colon of an explicit key in a sequence": {
			input: "- ? a\n  : &x : b\n",
			want: []string{
				"Document -", "Sequence -", "Mapping :", "MappingValue :", "MappingKey ?", "String a",
				"Mapping :", "MappingValue :", "Anchor &", "String x", "Null null", "String b",
			},
		},
		"anchor after the colon of an explicit key in an explicit key": {
			input: "? ? a\n  : &x : b\n: c\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "MappingKey ?",
				"Mapping :", "MappingValue :", "MappingKey ?", "String a",
				"Mapping :", "MappingValue :", "Anchor &", "String x", "Null null", "String b",
				"String c",
			},
		},
		"anchor after the colon of an explicit key without a node": {
			input: "?\n: &x : b\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "MappingKey ?", "Null null",
				"Mapping :", "MappingValue :", "Anchor &", "String x", "Null null", "String b",
			},
		},
		"anchor after the colon of an explicit key that holds a sequence": {
			input: "?\n- a\n: &x : b\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "MappingKey ?", "Sequence -", "String a",
				"Mapping :", "MappingValue :", "Anchor &", "String x", "Null null", "String b",
			},
		},
		"anchor after the colon of an explicit key that holds an empty block scalar": {
			input: "? |\n: &x : b\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "MappingKey ?", "Literal |", "String ",
				"Mapping :", "MappingValue :", "Anchor &", "String x", "Null null", "String b",
			},
		},
		"anchor after the colon of an explicit key that holds an empty folded scalar": {
			input: "? >\n: &x : b\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "MappingKey ?", "Literal >", "String ",
				"Mapping :", "MappingValue :", "Anchor &", "String x", "Null null", "String b",
			},
		},
		"anchor after the colon of an explicit key that holds an empty block scalar with a comment on its header": {
			input: "? | # c\n: &x : b\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "MappingKey ?", "Literal |", "String ",
				"Mapping :", "MappingValue :", "Anchor &", "String x", "Null null", "String b",
			},
		},
		"anchor after the colon of an explicit key below a comment": {
			input: "? a\n# c\n: &x : b\n",
			want:  explicitValuePropertiesPair("Anchor &", "String x", "Null null", "String b"),
		},
		"two properties before colons after the colon of an explicit key": {
			// The value of the anchored key cannot hold an implicit key on
			// the line of its ":".
			input: "? a\n: &x : &y : b\n",
			msg:   "mapping value is not allowed in this context",
		},
		// The ":" of an empty implicit key does not end an explicit key,
		// so its value cannot hold an implicit key on its line.
		"anchor after the colon of an empty key": {
			input: ": &x : b\n",
			msg:   "mapping value is not allowed in this context",
		},
		"anchor and string tag after the colon of an empty key": {
			input: ": &x !!str : b\n",
			msg:   "mapping value is not allowed in this context",
		},
		"anchor and string tag after the colon of an empty key below an explicit key": {
			input: "? a\n: b\n: &x !!str : c\n",
			msg:   "mapping value is not allowed in this context",
		},
		"tag after the colon of an empty key": {
			input: ": !t : b\n",
			msg:   "found an invalid key for this map",
		},
		"tag after the colon of an empty key below an explicit key": {
			input: "? a\n: b\n: !t : c\n",
			msg:   "found an invalid key for this map",
		},
		"tag after the colon of an empty key below a sequence": {
			input: "? a\n:\n- b\n: !t : c\n",
			msg:   "found an invalid key for this map",
		},
		"anchor after an empty key in the value of an explicit key": {
			input: "? a\n: : &x : b\n",
			msg:   "mapping value is not allowed in this context",
		},
		// In a flow collection, a pair cannot hold a mapping that starts
		// on a line below its ":".
		"tag after the colon of a pair in a flow sequence above a colon": {
			input: "[a: !t\n : b]\n",
			msg:   "mapping value is not allowed in this context",
		},
		"tag after a document header": {
			input: "--- !t : b\n",
			msg:   "found an invalid key for this map",
		},
		"anchor after a document header": {
			input: "--- &x : b\n",
			msg:   "value cannot be placed after document separator",
		},
		"anchor and string tag after a document header": {
			input: "--- &x !!str : b\n",
			msg:   "value cannot be placed after document separator",
		},
		"pair below the value of the key": {
			// A plain value cannot hold "c: d".
			input: "&x : b\n  c: d\n",
			msg:   "mapping value is not allowed in this context",
		},
		// Two keys of only properties both hold a null. The error names
		// the later key by that null.
		"two anchored keys": {
			input: "&x : b\n&y : c\n",
			msg:   `mapping key "null" already defined at [1:1]`,
		},
		"two tagged keys": {
			input: "!t : b\n!u : c\n",
			msg:   `mapping key "null" already defined at [1:1]`,
		},
		// The value of the key ends at the line break before a line at or
		// left of the column of the key.
		"tag before a pair": {
			input: "!t : a\nb: 1\n",
			want: append(
				blockPropertiesPair("Tag !t", "Null null", "String a"),
				"MappingValue :", "String b", "Integer 1",
			),
		},
		"anchor and tag before a pair": {
			input: "&x !t  : a\nb: 1\n",
			want: append(
				blockPropertiesPair("Anchor &", "String x", "Tag !t", "Null null", "String a"),
				"MappingValue :", "String b", "Integer 1",
			),
		},
		"anchor before a pair in each of two sequence entries": {
			input: "- &a : a\n  b: 1\n- !t : c\n  d: 2\n",
			want: []string{
				"Document -", "Sequence -",
				"Mapping :", "MappingValue :", "Anchor &", "String a", "Null null", "String a",
				"MappingValue :", "String b", "Integer 1",
				"Mapping :", "MappingValue :", "Tag !t", "Null null", "String c",
				"MappingValue :", "String d", "Integer 2",
			},
		},
		"value on two lines before a pair": {
			input: "&a : a\n  b\nc: d\n",
			want: append(
				blockPropertiesPair("Anchor &", "String a", "Null null", "String a b"),
				"MappingValue :", "String c", "String d",
			),
		},
		"value of the next pair on two lines": {
			input: "&a : a\nb: 1\n  2\n",
			want: append(
				blockPropertiesPair("Anchor &", "String a", "Null null", "String a"),
				"MappingValue :", "String b", "String 1 2",
			),
		},
		"block scalar of the next pair": {
			input: "&a : a\nb: |\n  t\n",
			want: append(
				blockPropertiesPair("Anchor &", "String a", "Null null", "String a"),
				"MappingValue :", "String b", "Literal |", "String t\n",
			),
		},
		"anchor with a name of other than ASCII before a pair": {
			input: "&ä : a\nb: 1\n",
			want: append(
				blockPropertiesPair("Anchor &", "String ä", "Null null", "String a"),
				"MappingValue :", "String b", "Integer 1",
			),
		},
		// The indentation indicator of a block scalar value counts from
		// the column of the key. Go-yaml counts it from the column of the
		// last key, "-", or "?" before the header. A key of only
		// properties does not set that column, and nothing before it does
		// here. So go-yaml counts from one column left of the line and
		// keeps one more space in the text.
		"block scalar with an indentation indicator": {
			input: "!!str : |2\n   x\n",
			want:  blockPropertiesPair("Tag !!str", "String ", "Literal |2", "String  x\n"),
		},
		"block scalar with an indentation indicator before a pair": {
			input: "&a : |2\n   x\nb: 1\n",
			want: append(
				blockPropertiesPair("Anchor &", "String a", "Null null", "Literal |2", "String  x\n"),
				"MappingValue :", "String b", "Integer 1",
			),
		},
	}

	readings := map[string]func(src string) (*ast.File, error){
		"bytes": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), 0)
		},
		"bytes with comments": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
		},
		"scanner tokens": func(src string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), 0)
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

func TestParse_BlockAliasKeyBeforePair(t *testing.T) {
	t.Parallel()

	// The plain value of an alias key of a block mapping ends at the line
	// break before a line at or left of the column of the key. The same
	// holds for a key of only anchors and tags. Go-yaml's lexer takes the
	// column of a key from a scalar before the ":". It keeps the column of
	// the last key or indicator before an alias key. So when the alias key
	// opens its block mapping, the lexer folds the next line into the
	// value, and go-yaml refuses the ":" after it.
	tcs := map[string]struct {
		input string
		// The nodes of the file, as nodesOf lists them.
		want []string
	}{
		"anchor key at column 0": {
			input: "&x : a\nb: 1\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "Anchor &", "String x", "Null null",
				"String a", "MappingValue :", "String b", "Integer 1",
			},
		},
		"alias key in a sequence entry": {
			input: "- &a x\n- *a : b\n  c: d\n",
			want: []string{
				"Document -", "Sequence -", "Anchor &", "String a", "String x",
				"Mapping :", "MappingValue :", "Alias *", "String a", "String b",
				"MappingValue :", "String c", "String d",
			},
		},
		"alias key at column 0": {
			input: "*a : b\nc: d\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "Alias *", "String a", "String b",
				"MappingValue :", "String c", "String d",
			},
		},
		"alias key in a nested mapping": {
			input: "&a k: v\nx:\n  *a : b\n  c: d\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "Anchor &", "String a", "String k", "String v",
				"MappingValue :", "String x",
				"Mapping :", "MappingValue :", "Alias *", "String a", "String b",
				"MappingValue :", "String c", "String d",
			},
		},
		"tagged alias key": {
			input: "- &a x\n- !t *a : b\n  c: d\n",
			want: []string{
				"Document -", "Sequence -", "Anchor &", "String a", "String x",
				"Mapping :", "MappingValue :", "Tag !t", "Alias *", "String a", "String b",
				"MappingValue :", "String c", "String d",
			},
		},
		"alias with a name of other than ASCII": {
			input: "- &ä x\n- *ä : b\n  c: d\n",
			want: []string{
				"Document -", "Sequence -", "Anchor &", "String ä", "String x",
				"Mapping :", "MappingValue :", "Alias *", "String ä", "String b",
				"MappingValue :", "String c", "String d",
			},
		},
		"value on two lines": {
			input: "- &a x\n- *a : b\n    c\n  d: e\n",
			want: []string{
				"Document -", "Sequence -", "Anchor &", "String a", "String x",
				"Mapping :", "MappingValue :", "Alias *", "String a", "String b c",
				"MappingValue :", "String d", "String e",
			},
		},
		// The indentation indicator of a block scalar value counts from
		// the column of the key. Go-yaml counts from the column of the
		// outer key "x", so it keeps two more spaces in the text.
		"block scalar with an indentation indicator": {
			input: "&a k: v\nx:\n  *a : |2\n     y\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "Anchor &", "String a", "String k", "String v",
				"MappingValue :", "String x",
				"Mapping :", "MappingValue :", "Alias *", "String a", "Literal |2", "String  y\n",
			},
		},
	}

	readings := map[string]func(src string) (*ast.File, error){
		"bytes": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), 0)
		},
		"bytes with comments": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
		},
		"scanner tokens": func(src string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), 0)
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
				assert.Equal(t, tc.want, nodesOf(f), reading)
			}
		})
	}
}

func TestParse_PropertiesAboveEmptyKeyInBlockMapping(t *testing.T) {
	t.Parallel()

	// Anchors and tags alone on lines above a ":" that starts an empty key
	// are properties of the block mapping that the ":" starts, as YAML
	// reads them. So the key takes a null, whatever the column of the ":".
	// A secondary scalar tag cannot tag a mapping. It takes its default
	// value at the ":", and the parse refuses the ":" after it. After an
	// earlier pair of the mapping, the properties cannot belong to the
	// mapping, so the parse refuses them. Go-yaml reads a tag there as the
	// key of the ":", and it refuses the ":" after an anchor or a tag
	// other than a secondary scalar tag.
	tcs := map[string]struct {
		input string
		// The text of the file, when the input parses.
		want string
		// The error, as "[line:column] message", when the input does not
		// parse.
		err string
	}{
		"anchor": {
			input: "&x\n: 1\n",
			want:  "&x\n: 1\n",
		},
		"local tag": {
			input: "!t\n: 1\n",
			want:  "!t\n: 1\n",
		},
		"map tag": {
			input: "!!map\n: 1\n",
			want:  "!!map\n: 1\n",
		},
		"verbatim tag": {
			input: "!<tag:x>\n: 1\n",
			want:  "!<tag:x>\n: 1\n",
		},
		"unreserved secondary tag": {
			input: "!!x\n: 1\n",
			want:  "!!x\n: 1\n",
		},
		"anchor and tag": {
			input: "&x !t\n: 1\n",
			want:  "&x !t\n: 1\n",
		},
		"tag and anchor": {
			input: "!t &x\n: 1\n",
			want:  "!t &x\n: 1\n",
		},
		"tag and anchor on two lines": {
			input: "!t\n&x\n: 1\n",
			want:  "!t &x\n: 1\n",
		},
		"tag after a document header": {
			input: "--- !t\n: 1\n",
			want:  "---\n!t\n: 1\n",
		},
		"tag above a colon right of the tag": {
			input: "!t\n  : 1\n",
			want:  "!t\n  : 1\n",
		},
		"anchor before a pair": {
			input: "&x\n: 1\nb: 2\n",
			want:  "&x\n: 1\nb: 2\n",
		},
		"tag before a pair": {
			input: "!t\n: 1\nb: 2\n",
			want:  "!t\n: 1\nb: 2\n",
		},
		"anchor in a nested mapping": {
			input: "a:\n  &x\n  : 1\n",
			want:  "a: &x\n  : 1\n",
		},
		"anchor in a sequence entry": {
			input: "- &x\n  : 1\n",
			want:  "- &x\n    : 1\n",
		},
		"tag in a sequence entry before a pair": {
			input: "- !t\n  : 1\n  b: 2\n",
			want:  "- !t\n    : 1\n    b: 2\n",
		},
		// A ":" right of the "-", the key, or the ":" of the entry around
		// the tag starts a mapping in the value of the entry, also left of
		// the column of the tag.
		"tag in a sequence entry above a colon right of the entry": {
			input: "- !t\n : b\n",
			want:  "- !t\n   : b\n",
		},
		"tag above a colon right of the outer key": {
			input: "a:\n  !t\n : b\n",
			want:  "a: !t\n : b\n",
		},
		"tag of an explicit value above a colon right of the outer colon": {
			input: "? a\n: !t\n : b\n",
			want:  "? a: !t\n : b\n",
		},
		"tag after the outer colon": {
			input: "a: !t\n : b\n",
			want:  "a: !t\n : b\n",
		},
		"tag after the outer colon in a sequence entry": {
			input: "- a: !t\n   : b\n",
			want:  "- a: !t\n   : b\n",
		},
		// The mapping takes the column of its ":", so a later key at that
		// column starts its next pair.
		"tag after the outer colon and a second pair": {
			input: "a: !t\n : b\n c: d\n",
			want:  "a: !t\n : b\n c: d\n",
		},
		"tag after the outer colon and a second explicit key": {
			input: "a: !t\n : b\n ? c\n",
			want:  "a: !t\n : b\n ? c:\n",
		},
		"tag above a colon left of the tag and a second pair": {
			input: "a:\n  !t\n : b\n c: d\n",
			want:  "a: !t\n : b\n c: d\n",
		},
		"tag above a colon right of the tag and a second pair": {
			input: "a:\n  !t\n   :\n   c: d\n",
			want:  "a: !t\n   :\n   c: d\n",
		},
		"tag after the outer colon and a tagged mapping": {
			input: "a: !t\n : !u\n  : c\n",
			want:  "a: !t\n : !u\n  : c\n",
		},
		"later key at the column of the tag": {
			input: "!t\n : b\nc: d\n",
			err:   "[3:1] value is not allowed in this context",
		},
		"later key at the column of the tag in the value of a key": {
			input: "a:\n  !t\n   : b\n  c: d\n",
			err:   "[4:3] value is not allowed in this context",
		},
		// A secondary scalar tag cannot tag a mapping.
		"string tag": {
			input: "!!str\n: 1\n",
			err:   "[2:1] value is not allowed in this context",
		},
		"null tag": {
			input: "!!null\n: 1\n",
			err:   "[2:1] value is not allowed in this context",
		},
		"sequence tag": {
			input: "!!seq\n: 1\n",
			err:   "[2:1] value is not allowed in this context",
		},
		"anchor and string tag": {
			input: "&x !!str\n: 1\n",
			err:   "[2:1] value is not allowed in this context",
		},
		"string tag in a nested mapping": {
			input: "a:\n  !!str\n  : 1\n",
			err:   "[3:3] value is not allowed in this context",
		},
		"string tag in a sequence entry": {
			input: "- !!str\n  : 1\n",
			err:   "[2:3] value is not allowed in this context",
		},
		"string tag after the outer colon": {
			input: "a: !!str\n : b\n",
			err:   "[2:2] value is not allowed in this context",
		},
		"string tag in a sequence entry above a colon right of the entry": {
			input: "- !!str\n : b\n",
			err:   "[2:2] value is not allowed in this context",
		},
		"string tag above a colon right of the outer key": {
			input: "a:\n  !!str\n : b\n",
			err:   "[3:2] value is not allowed in this context",
		},
		// After an earlier pair, the properties cannot belong to the
		// mapping.
		"string tag after a pair": {
			input: "a: 1\n!!str\n: 2\n",
			err:   "[2:1] non-map value is specified",
		},
		"null tag after a pair": {
			input: "x: 1\n!!null\n: 2\n",
			err:   "[2:1] non-map value is specified",
		},
		"anchor after a pair": {
			input: "a: 1\n&x\n: 2\n",
			err:   "[2:1] non-map value is specified",
		},
		"local tag after a pair": {
			input: "a: 1\n!t\n: 2\n",
			err:   "[2:1] non-map value is specified",
		},
		"two empty keys": {
			input: "!t\n: 1\n: 2\n",
			err:   `[3:1] mapping key "null" already defined at [2:1]`,
		},
		// A ":" at or left of the column of the "-", the key, or the ":"
		// of the entry around the tag belongs to that collection or to one
		// around it. So the tag cannot start a mapping there. The tag
		// holds a null, and the ":" starts a pair of the outer mapping, as
		// YAML reads it. After a sequence at the root, no mapping holds
		// the ":".
		"tag after the outer colon above a colon of the outer mapping": {
			input: "a: !t\n: b\n",
			want:  "a: !t \n: b\n",
		},
		"tag above a colon of the outer mapping": {
			input: "a:\n  !t\n: b\n",
			want:  "a: !t \n: b\n",
		},
		"tag of an explicit value above a colon of the outer mapping": {
			input: "? a\n: !t\n: b\n",
			want:  "? a: !t \n: b\n",
		},
		"tag in a sequence entry above a colon at the column of the entry": {
			input: "- !t\n: b\n",
			err:   "[2:1] value is not allowed in this context",
		},
		// A secondary scalar tag takes its default value there, and the
		// ":" starts a pair of the outer mapping too.
		"string tag above a colon of the outer mapping": {
			input: "a:\n  !!str\n: b\n",
			want:  "a: !!str \n: b\n",
		},
		"string tag of an explicit value above a colon of the outer mapping": {
			input: "? a\n: !!str\n: b\n",
			want:  "? a: !!str \n: b\n",
		},
		"string tag above a colon at the column of the outer key": {
			input: "a:\n  b:\n    !!str\n  : c\n",
			want:  "a:\n  b: !!str \n  : c\n",
		},
		// The value of the ":" starts after the ":". So it cannot open a
		// compact mapping on the line of the ":", as the value of "a: b:
		// c" cannot.
		"tag after the outer colon and a compact mapping": {
			input: "a: !t\n : b: c\n",
			err:   "[2:4] mapping value is not allowed in this context",
		},
		"tag after the outer colon in a sequence entry and a compact mapping": {
			input: "- a: !t\n   : b: c\n",
			err:   "[2:6] mapping value is not allowed in this context",
		},
		"tag above a colon and a compact mapping": {
			input: "a:\n  !t\n : b: c\n",
			err:   "[3:4] mapping value is not allowed in this context",
		},
		// A key with content, an explicit key, and a flow collection keep
		// their readings.
		"tag of an explicit key": {
			input: "? !t\n: 1\n",
			want:  "? !t : 1\n",
		},
		"tag above an explicit key": {
			input: "!t\n? a\n: 1\n",
			want:  "!t\n? a: 1\n",
		},
		"tagged key above its colon": {
			input: "!t a\n: 1\n",
			err:   "[1:1] unexpected key name",
		},
		"quoted key above its colon": {
			input: "\"a\"\n: 1\n",
			err:   "[1:1] unexpected key name",
		},
		"tag in a flow sequence": {
			input: "[!t\n: 1]\n",
			err:   "[2:1] found an invalid key for this map",
		},
	}

	readings := map[string]func(src string) (*ast.File, error){
		"bytes": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), 0)
		},
		"bytes with comments": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
		},
		"scanner tokens": func(src string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), 0)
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

				if tc.err != "" {
					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, reading)

					pos := syntaxErr.Token.Position
					assert.Equal(t, tc.err, fmt.Sprintf("[%d:%d] %s", pos.Line, pos.Column, syntaxErr.Message), reading)

					continue
				}

				require.NoError(t, err, reading)
				assert.Equal(t, tc.want, f.String(), reading)
			}
		})
	}
}

func TestParse_EmptyKeyInExplicitKey(t *testing.T) {
	t.Parallel()

	// The node of an explicit key in a block mapping can be a compact
	// mapping whose first key is empty. The ":" of that key stands on the
	// line of the "?", or on a later line right of it. The anchors and the
	// tags on a line above the ":" belong to the mapping. Go-yaml reads the
	// ":" as the node of the explicit key and refuses it.
	tcs := map[string]struct {
		input string
		// The nodes of the file, as nodesOf lists them, when the input
		// parses.
		want []string
		// The message of the error, when the input does not parse.
		msg string
	}{
		"on the line of the indicator": {
			input: "? : 1\n",
			want:  explicitPropertiesPair("1", "Null null", "Integer 1", "Null null"),
		},
		"on the line of the indicator with a value": {
			input: "? : 1\n: 2\n",
			want:  explicitPropertiesPair(":", "Null null", "Integer 1", "Integer 2"),
		},
		"on the line of the indicator without a value": {
			input: "? :\n",
			want:  explicitPropertiesPair("null", "Null null", "Null null", "Null null"),
		},
		"at the end of the text": {
			input: "? :",
			want:  explicitPropertiesPair("null", "Null null", "Null null", "Null null"),
		},
		"below the indicator": {
			input: "?\n  : 1\n",
			want:  explicitPropertiesPair("1", "Null null", "Integer 1", "Null null"),
		},
		"below the indicator with a value": {
			input: "?\n  : 1\n: 2\n",
			want:  explicitPropertiesPair(":", "Null null", "Integer 1", "Integer 2"),
		},
		"below a comment on the line of the indicator": {
			input: "? # c\n  : 1\n: 2\n",
			want:  explicitPropertiesPair(":", "Null null", "Integer 1", "Integer 2"),
		},
		"below an anchor": {
			input: "? &m\n  : 1\n: 2\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "MappingKey ?", "Anchor &", "String m",
				"Mapping :", "MappingValue :", "Null null", "Integer 1", "Integer 2",
			},
		},
		"below a tag": {
			input: "? !m\n  : 1\n: 2\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "MappingKey ?", "Tag !m",
				"Mapping :", "MappingValue :", "Null null", "Integer 1", "Integer 2",
			},
		},
		"below a map tag": {
			input: "? !!map\n  : 1\n: 2\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "MappingKey ?", "Tag !!map",
				"Mapping :", "MappingValue :", "Null null", "Integer 1", "Integer 2",
			},
		},
		"below a tag and an anchor": {
			input: "? !m &m\n  : 1\n",
			want: []string{
				"Document 1", "Mapping 1", "MappingValue 1", "MappingKey ?", "Tag !m", "Anchor &", "String m",
				"Mapping :", "MappingValue :", "Null null", "Integer 1", "Null null",
			},
		},
		"before a pair": {
			input: "? : 1\n  a: b\n: 2\n",
			want: explicitPropertiesPair(
				":", "Null null", "Integer 1", "MappingValue :", "String a", "String b", "Integer 2",
			),
		},
		"above a key": {
			input: "? : 1\na: b\n",
			want: explicitPropertiesPair(
				"1", "Null null", "Integer 1", "Null null", "MappingValue :", "String a", "String b",
			),
		},
		"with a mapping on a line below its colon": {
			input: "? :\n    a: b\n: 2\n",
			want: explicitPropertiesPair(
				":", "Null null", "Mapping :", "MappingValue :", "String a", "String b", "Integer 2",
			),
		},
		"above another empty key as the value": {
			input: "? : 1\n: : 2\n",
			want: explicitPropertiesPair(
				":", "Null null", "Integer 1", "Mapping :", "MappingValue :", "Null null", "Integer 2",
			),
		},
		"above an anchored empty key as the value": {
			input: "? : 1\n: &x : 2\n",
			want: explicitPropertiesPair(
				":", "Null null", "Integer 1",
				"Mapping :", "MappingValue :", "Anchor &", "String x", "Null null", "Integer 2",
			),
		},
		"in a sequence": {
			input: "- ? : 1\n  : 2\n",
			want: []string{
				"Document -", "Sequence -", "Mapping :", "MappingValue :", "MappingKey ?",
				"Mapping :", "MappingValue :", "Null null", "Integer 1", "Integer 2",
			},
		},
		"after two indicators": {
			input: "? ? : 1\n  : 2\n: 3\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "MappingKey ?",
				"Mapping :", "MappingValue :", "MappingKey ?",
				"Mapping :", "MappingValue :", "Null null", "Integer 1", "Integer 2", "Integer 3",
			},
		},
		"twice": {
			input: "? : 1\n  : 2\n",
			msg:   `mapping key "null" already defined at [1:3]`,
		},
		"twice below the indicator": {
			input: "?\n  : 1\n  : 2\n",
			msg:   `mapping key "null" already defined at [2:3]`,
		},
		"above a colon left of the key": {
			input: "? : 1\n : 2\n",
			msg:   "value is not allowed in this context",
		},
		// The value of an implicit key cannot be a block collection on the
		// line of its ":".
		"with another empty key on its line": {
			input: "? : : 1\n",
			msg:   "mapping value is not allowed in this context",
		},
		"with another empty key on its line below the indicator": {
			input: "?\n  : : 1\n",
			msg:   "mapping value is not allowed in this context",
		},
		"with an anchored empty key on its line": {
			input: "? : &x : 1\n",
			msg:   "mapping value is not allowed in this context",
		},
		"with a key on its line": {
			input: "? : a: b\n",
			msg:   "mapping value is not allowed in this context",
		},
		"with a sequence on its line": {
			input: "? : - a\n",
			msg:   "block sequence entries are not allowed in this context",
		},
		"with an indicator on its line": {
			input: "? : ? a\n",
			msg:   "mapping value is not allowed in this context",
		},
	}

	readings := map[string]func(src string) (*ast.File, error){
		"bytes": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), 0)
		},
		"bytes with comments": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
		},
		"scanner tokens": func(src string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), 0)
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

func TestParse_BlockKeyPropertiesBeforeColonPosition(t *testing.T) {
	t.Parallel()

	// The null of the properties of an implicit key of a block mapping
	// sits one column after the start of the last tag or anchor, as for an
	// explicit key. So does the default value of a secondary scalar tag,
	// and the null of a converting tag. The line and the column count from
	// 1, as go-yaml counts them.
	tcs := map[string]struct {
		input string
		// The line and the column of the null or the default value of the
		// key.
		want string
	}{
		"anchor": {
			input: "&x : b\n",
			want:  "1:2",
		},
		"tag and anchor": {
			input: "!t &x : b\n",
			want:  "1:5",
		},
		"anchor and tag": {
			input: "&x !t : b\n",
			want:  "1:5",
		},
		"null tag and anchor": {
			input: "!!null &x : a\n",
			want:  "1:9",
		},
		"string tag and anchor": {
			input: "!!str &x : a\n",
			want:  "1:8",
		},
		"int tag and anchor": {
			input: "!!int &x : a\n",
			want:  "1:8",
		},
		"string tag": {
			input: "!!str : a\n",
			want:  "1:2",
		},
		"anchor in a sequence entry": {
			input: "- &x : b\n",
			want:  "1:4",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), yamlparse.ParseComments)
			require.NoError(t, err)
			require.Len(t, f.Docs, 1)

			pairs := ast.Filter(ast.MappingValueType, f.Docs[0].Body)
			require.NotEmpty(t, pairs)

			pair, ok := pairs[0].(*ast.MappingValueNode)
			require.True(t, ok)

			// The value of the key sits under its properties.
			var key ast.Node = pair.Key

			for done := false; !done; {
				switch n := key.(type) {
				case *ast.AnchorNode:
					key = n.Value
				case *ast.TagNode:
					key = n.Value
				default:
					done = true
				}
			}

			p := key.GetToken().Position
			assert.Equal(t, tc.want, fmt.Sprintf("%d:%d", p.Line, p.Column))
		})
	}
}

// blockPropertiesPair returns the nodes, as nodesOf lists them, of a block
// mapping at the root whose first pair holds the given nodes of its key
// and its value.
func blockPropertiesPair(nodes ...string) []string {
	return append([]string{"Document :", "Mapping :", "MappingValue :"}, nodes...)
}

// explicitPropertiesPair returns the nodes, as nodesOf lists them, of a
// block mapping at the root whose first key is an explicit key that holds a
// mapping of one pair. The nodes of that pair and of the value of the
// explicit key follow. Start is the ":" of the explicit key. When the
// explicit key does not have a ":", start is its last token.
func explicitPropertiesPair(start string, nodes ...string) []string {
	return append([]string{
		"Document " + start, "Mapping " + start, "MappingValue " + start,
		"MappingKey ?", "Mapping :", "MappingValue :",
	}, nodes...)
}

// explicitValuePropertiesPair returns the nodes, as nodesOf lists them, of
// a block mapping at the root whose first pair has the explicit key "a" and
// a mapping as its value. The nodes of the first pair of that mapping
// follow.
func explicitValuePropertiesPair(nodes ...string) []string {
	return append([]string{
		"Document :", "Mapping :", "MappingValue :", "MappingKey ?", "String a",
		"Mapping :", "MappingValue :",
	}, nodes...)
}

// propertiesPair returns the nodes, as nodesOf lists them, of a flow
// collection at the root whose first entry is a pair. The nodes of the key
// and the value of the pair follow. Start is the "{" of a flow mapping or
// the "[" of a flow sequence.
func propertiesPair(start string, nodes ...string) []string {
	pair := []string{"Document {", "Mapping {", "MappingValue :"}
	if start == "[" {
		pair = []string{"Document [", "Sequence [", "Mapping :", "MappingValue :"}
	}

	return append(pair, nodes...)
}

// commentedNodes returns the type, the token text, and the comment of each
// node of f that holds a comment, in the order of [ast.Walk]. It leaves
// out the comment nodes of f. It returns nil when no node holds a comment.
func commentedNodes(f *ast.File) []string {
	v := &commentLister{}
	for _, doc := range f.Docs {
		ast.Walk(v, doc)
	}

	return v.nodes
}

// valueCommentedNodes lists the nodes of f that hold a comment, as
// commentedNodes does, with the comments that [yamlparse.ValueComment]
// gives each node.
func valueCommentedNodes(f *ast.File) []string {
	v := &commentLister{value: true}
	for _, doc := range f.Docs {
		ast.Walk(v, doc)
	}

	return v.nodes
}

// commentLister is an [ast.Visitor] that lists the nodes it visits that
// hold a comment, other than comments.
type commentLister struct {
	nodes []string
	// The lister reads the comments of each node with
	// [yamlparse.ValueComment].
	value bool
}

// Visit lists n when n holds a comment and is not a comment.
func (v *commentLister) Visit(n ast.Node) ast.Visitor {
	if n.Type() == ast.CommentType || n.Type() == ast.CommentGroupType {
		return v
	}

	cm := n.GetComment()
	if v.value {
		cm = yamlparse.ValueComment(n)
	}

	if cm != nil {
		v.nodes = append(v.nodes, n.Type().String()+" "+n.GetToken().Value+": "+cm.String())
	}

	return v
}

func TestParse_PropertiesAboveImplicitKeyInFlowMapping(t *testing.T) {
	t.Parallel()

	// The tags and the anchor of an implicit key of a flow mapping can
	// stand on a line above the scalar of the key, also with comment lines
	// between them. Go-yaml refuses each of these texts.
	tcs := map[string]struct {
		input string
		// The tag of the key, or "" for a key without a tag.
		tag string
		// The name of the anchor of the key, or "" for a key without one.
		anchor string
		// The text of the scalar of the key.
		key string
		// The text of the value, or "<null>" for a null.
		want string
		// The line and the column of the null value, for a key without a
		// value. They count from 1, as go-yaml counts them.
		null string
	}{
		"quoted key below its anchor": {
			input:  "{&x\n'a': b}\n",
			anchor: "x",
			key:    "a",
			want:   "b",
		},
		"double-quoted key below its anchor": {
			input:  "{&x\n\"a\": b}\n",
			anchor: "x",
			key:    "a",
			want:   "b",
		},
		"plain key below its anchor": {
			input:  "{&x\na: b}\n",
			anchor: "x",
			key:    "a",
			want:   "b",
		},
		"quoted key below its tag": {
			input: "{!t\n'a': b}\n",
			tag:   "!t",
			key:   "a",
			want:  "b",
		},
		"key below a secondary tag": {
			input: "{!!int\n1: b}\n",
			tag:   "!!int",
			key:   "1",
			want:  "b",
		},
		"key below a comment after its anchor": {
			input:  "{&x # c\na: b}\n",
			anchor: "x",
			key:    "a",
			want:   "b",
		},
		"key below a comment line under its anchor": {
			input:  "{&x\n# c\na: b}\n",
			anchor: "x",
			key:    "a",
			want:   "b",
		},
		"key below its tag and anchor": {
			input:  "{!t &x\na: b}\n",
			tag:    "!t",
			anchor: "x",
			key:    "a",
			want:   "b",
		},
		"key below its anchor and tag": {
			input:  "{&x !t\na: b}\n",
			tag:    "!t",
			anchor: "x",
			key:    "a",
			want:   "b",
		},
		"tagged key below its anchor": {
			input:  "{&x\n!t a: b}\n",
			tag:    "!t",
			anchor: "x",
			key:    "a",
			want:   "b",
		},
		"anchored key below its tag": {
			input:  "{!t\n&x a: b}\n",
			tag:    "!t",
			anchor: "x",
			key:    "a",
			want:   "b",
		},
		"key below a tag line between comment lines under its anchor": {
			input:  "{&x\n# c\n!t\n# d\na: b}\n",
			tag:    "!t",
			anchor: "x",
			key:    "a",
			want:   "b",
		},
		"key below an anchor line under its tag and a comment line": {
			input:  "{!t\n# c\n&x\na: b}\n",
			tag:    "!t",
			anchor: "x",
			key:    "a",
			want:   "b",
		},
		"key below its anchor after a pair": {
			input:  "{c: d, &x\na: b}\n",
			anchor: "x",
			key:    "a",
			want:   "b",
		},
		"key on two lines below its anchor": {
			input:  "{&x\na\nb: c}\n",
			anchor: "x",
			key:    "a b",
			want:   "c",
		},
		"key below its anchor above its colon": {
			input:  "{&x\n'a'\n: b}\n",
			anchor: "x",
			key:    "a",
			want:   "b",
		},
		"key below its anchor in a flow mapping of a flow sequence": {
			input:  "[{&x\na: b}]\n",
			anchor: "x",
			key:    "a",
			want:   "b",
		},
		"key below its anchor in a flow mapping of a block mapping": {
			input:  "k: {&x\n  a: b}\n",
			anchor: "x",
			key:    "a",
			want:   "b",
		},
		"key without a value below its anchor": {
			input:  "{&x\nab}\n",
			anchor: "x",
			key:    "ab",
			want:   "<null>",
			null:   "2:2",
		},
		"key without a value below its tag before a pair": {
			input: "{!t\nab, b: c}\n",
			tag:   "!t",
			key:   "ab",
			want:  "<null>",
			null:  "2:2",
		},
		"key without a value below its anchor and tag": {
			input:  "{&x !t\n# c\nab}\n",
			tag:    "!t",
			anchor: "x",
			key:    "ab",
			want:   "<null>",
			null:   "3:2",
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := parser.Parse(yamlscan.Tokenize(tc.input), 0)
			require.Error(t, err)

			for mode, m := range modes {
				f, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), m)
				require.NoError(t, err, mode)
				require.Len(t, f.Docs, 1, mode)

				pairs := ast.Filter(ast.MappingValueType, f.Docs[0].Body)
				require.NotEmpty(t, pairs, mode)

				// The key with a value is the last pair, and the key
				// without a value is the first.
				i := len(pairs) - 1
				if tc.null != "" {
					i = 0
				}

				pair, ok := pairs[i].(*ast.MappingValueNode)
				require.True(t, ok, mode)

				tag, anchor, scalar := nodeProperties(pair.Key)
				assert.Equal(t, tc.tag, tag, mode)
				assert.Equal(t, tc.anchor, anchor, mode)
				require.NotNil(t, scalar, mode)
				assert.Equal(t, tc.key, scalar.GetToken().Value, mode)

				value := pair.Value.String()
				if null, ok := pair.Value.(*ast.NullNode); ok {
					value = "<null>"
					p := null.GetToken().Position
					assert.Equal(t, tc.null, fmt.Sprintf("%d:%d", p.Line, p.Column), mode)
				}

				assert.Equal(t, tc.want, value, mode)
			}
		})
	}
}

func TestParse_PropertiesAboveImplicitKeyInFlowMappingRefused(t *testing.T) {
	t.Parallel()

	// YAML does not let an alias carry properties, and it gives a node one
	// anchor at most. So the properties of an implicit key of a flow
	// mapping on a line above an alias or a second anchor keep the go-yaml
	// refusal.
	tcs := map[string]struct {
		input string
		msg   string
	}{
		"anchor above an alias": {
			input: "{&x\n*y : b}\n",
			msg:   "could not find flow map content",
		},
		"anchor above a second anchor": {
			input: "{&x\n&y a: b}\n",
			msg:   "could not find flow map content",
		},
		"tag and anchor above an alias": {
			input: "{!t &x\n*y: b}\n",
			msg:   "could not find flow map content",
		},
		"anchor and tag above an alias": {
			input: "{&x !t\n*y: b}\n",
			msg:   "could not find flow map content",
		},
		"tag above an alias": {
			input: "{!t\n*y: b}\n",
			msg:   "could not find flow map content",
		},
		"tag above an alias without a value": {
			input: "{!t\n *y}\n",
			msg:   "could not find flow map content",
		},
		"tag above an alias after a pair": {
			input: "{a: b, !t\n *y}\n",
			msg:   "could not find flow map content",
		},
		"anchor above a tagged alias": {
			input: "{&x\n!t *y: b}\n",
			msg:   "could not find flow map content",
		},
		"anchor above a tag and a second anchor": {
			input: "{&x\n!t &y a: b}\n",
			msg:   "could not find flow map content",
		},
		"anchor above an explicit key": {
			input: "{&x\n? a: b}\n",
			msg:   "could not find flow map content",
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
				_, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), m)

				var syntaxErr *yaml.SyntaxError

				require.ErrorAs(t, err, &syntaxErr, mode)
				assert.Equal(t, tc.msg, syntaxErr.Message, mode)
			}
		})
	}
}

func TestParse_ImplicitKeyAboveColonInFlowMapping(t *testing.T) {
	t.Parallel()

	// The implicit key of an entry of a flow mapping can stand on a line
	// above its ":". Go-yaml refuses a plain key there.
	tcs := map[string]struct {
		input string
		// The text of the document.
		want string
	}{
		"plain key": {
			input: "{a\n: b}\n",
			want:  "{a: b}",
		},
		"key after a blank line": {
			input: "{a\n\n: b}\n",
			want:  "{a: b}",
		},
		"key without a value": {
			input: "{a\n:}\n",
			want:  "{a:}",
		},
		"key that spans lines": {
			input: "{a\nb\n: c}\n",
			want:  "{a b: c}",
		},
		"keys of two entries": {
			input: "{a\n: b, c\n:d}\n",
			want:  "{a: b, c: d}",
		},
		"mapping in a flow sequence": {
			input: "[{a\n: b}]\n",
			want:  "[{a: b}]",
		},
		"mapping in the value of a flow mapping": {
			input: "{x: {a\n: b}}\n",
			want:  "{x: {a: b}}",
		},
		"mapping in a flow sequence in a flow mapping": {
			input: "{x: [{a\n: b}]}\n",
			want:  "{x: [{a: b}]}",
		},
		"flow sequence in the value": {
			input: "{a\n: [b]}\n",
			want:  "{a: [b]}",
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := parser.ParseBytes([]byte(tc.input), 0)
			require.Error(t, err)

			for mode, m := range modes {
				for tokens, parse := range map[string]func() (*ast.File, error){
					"bytes":          func() (*ast.File, error) { return yamlparse.ParseBytes([]byte(tc.input), m) },
					"scanner tokens": func() (*ast.File, error) { return yamlparse.Parse(yamlscan.Tokenize(tc.input), m) },
				} {
					msg := mode + ", " + tokens

					f, err := parse()
					require.NoError(t, err, msg)
					require.Len(t, f.Docs, 1, msg)
					assert.Equal(t, tc.want, f.Docs[0].String(), msg)
				}
			}
		})
	}
}

func TestParse_LineCommentOfImplicitKeyAboveColon(t *testing.T) {
	t.Parallel()

	// With comments, an implicit key of an entry of a flow mapping keeps
	// its line comment when its ":" stands on a later line. Each parse
	// mode finds the nodes that the parse without comments finds. Go-yaml
	// refuses a plain key there, and it drops the comment of a key without
	// properties.
	tcs := map[string]struct {
		input string
		// The refusal of each parse mode, when the copy refuses the input.
		err string
		// The nodes that hold a comment in the parse modes that keep
		// comments, as commentedNodes lists them.
		comments []string
		// Go-yaml reads the input with comments and keeps the comment.
		stock bool
	}{
		"plain key with a comment after its colon": {
			// The comment after the ":" takes the place of the comment of
			// the key.
			input:    "{a # c\n: # d\n b}\n",
			comments: []string{"String a: # d"},
		},
		"plain key": {
			input:    "{a # c\n: b}\n",
			comments: []string{"String a: # c"},
		},
		"plain key without a value": {
			input:    "{a # c\n:}\n",
			comments: []string{"String a: # c"},
		},
		"double-quoted key": {
			input:    "{\"a\" # c\n: b}\n",
			comments: []string{"String a: # c"},
		},
		"single-quoted key": {
			input:    "{'a' # c\n: b}\n",
			comments: []string{"String a: # c"},
		},
		"integer key": {
			input:    "{1 # c\n: b}\n",
			comments: []string{"Integer 1: # c"},
		},
		"key of a second entry": {
			input:    "{x: y, a # c\n: b}\n",
			comments: []string{"String a: # c"},
		},
		"mapping in a flow sequence": {
			input:    "[{a # c\n: b}]\n",
			comments: []string{"String a: # c"},
		},
		"key above a comment line": {
			input:    "{a # c\n# d\n: b}\n",
			comments: []string{"String a: # c", "String b: # d"},
		},
		"key of a lone tag": {
			input:    "{!!str # c\n: b}\n",
			comments: []string{"Tag !!str: # c"},
		},
		"anchored key": {
			input:    "{&x a # c\n: b}\n",
			comments: []string{"String a: # c"},
			stock:    true,
		},
		"explicit key": {
			input:    "{? a # c\n: b}\n",
			comments: []string{"String a: # c"},
			stock:    true,
		},
		"key of a lone tag of a pair in a flow sequence": {
			input: "[!!str # c\n: b]\n",
			err:   "map key definition includes an implicit line break",
		},
	}

	readings := map[string]struct {
		parse func(src string) (*ast.File, error)
		// The parse keeps comments.
		comments bool
	}{
		"bytes": {
			parse: func(src string) (*ast.File, error) { return yamlparse.ParseBytes([]byte(src), 0) },
		},
		"bytes with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
			},
			comments: true,
		},
		"scanner tokens": {
			parse: func(src string) (*ast.File, error) { return yamlparse.Parse(yamlscan.Tokenize(src), 0) },
		},
		"scanner tokens with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
			},
			comments: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if tc.err != "" {
				for reading, r := range readings {
					_, err := r.parse(tc.input)

					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, reading)
					assert.Equal(t, tc.err, syntaxErr.Message, reading)
					assert.Equal(t, 1, syntaxErr.Token.Position.Line, reading)
					assert.Equal(t, 2, syntaxErr.Token.Position.Column, reading)
				}

				return
			}

			stock, err := parser.ParseBytes([]byte(tc.input), parser.ParseComments)
			if tc.stock {
				require.NoError(t, err)
				assert.Equal(t, tc.comments, commentedNodes(stock))
			} else if err == nil {
				assert.Nil(t, commentedNodes(stock))
			}

			plain, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			require.NoError(t, err)

			for reading, r := range readings {
				f, err := r.parse(tc.input)
				require.NoError(t, err, reading)
				assert.Equal(t, nodesOf(plain), nodesOf(f), reading)

				if r.comments {
					assert.Equal(t, tc.comments, commentedNodes(f), reading)
				} else {
					assert.Nil(t, commentedNodes(f), reading)
				}
			}
		})
	}
}

func TestParse_ImplicitKeyAboveColonRefused(t *testing.T) {
	t.Parallel()

	// YAML takes the implicit key of a pair in a flow sequence and its ":"
	// on one line. So each of these texts keeps the go-yaml refusal, also
	// inside a flow mapping.
	tcs := map[string]struct {
		input string
	}{
		"key of a pair in a flow sequence": {
			input: "[a\n: b]\n",
		},
		"flow sequence in the value of a flow mapping": {
			input: "{x: [a\n: b]}\n",
		},
		"flow sequence in the value of a key above its colon": {
			input: "{a\n: [c\n: d]}\n",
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
				for tokens, parse := range map[string]func() (*ast.File, error){
					"stock parser":   func() (*ast.File, error) { return parser.ParseBytes([]byte(tc.input), parser.Mode(m)) },
					"bytes":          func() (*ast.File, error) { return yamlparse.ParseBytes([]byte(tc.input), m) },
					"scanner tokens": func() (*ast.File, error) { return yamlparse.Parse(yamlscan.Tokenize(tc.input), m) },
				} {
					msg := mode + ", " + tokens

					_, err := parse()

					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, msg)
					assert.Equal(t, "map key definition includes an implicit line break", syntaxErr.Message, msg)
				}
			}
		})
	}
}

func TestParse_ImplicitKeyAboveColonOutsideFlowMappingKey(t *testing.T) {
	t.Parallel()

	// YAML takes an implicit key and its ":" on one line, except the key
	// of an entry of a flow mapping. The copy refuses each such key at its
	// first token, whatever the type of the key. The value of a flow
	// mapping entry cannot hold a key at all. So the copy refuses a key
	// there with a message of its own. Go-yaml checks only a plain key
	// without a tag or an anchor. It refuses some of these texts by the
	// column of the value, and it reads the others.
	type refusal struct {
		msg  string
		line int
		col  int
	}

	const (
		implicitLineBreak = "map key definition includes an implicit line break"
		valueKey          = "a value of a flow mapping cannot hold an implicit key"
	)

	tcs := map[string]struct {
		// The refusal of each parse, unless another field names the
		// refusal of that parse.
		err refusal
		// The refusal of the parse with comments, when it differs.
		withComments *refusal
		input        string
	}{
		"anchored key above its colon in a flow sequence": {
			// The check counts lines from the anchor.
			input: "[&x a\n: b]\n",
			err:   refusal{implicitLineBreak, 1, 2},
		},
		"single-quoted key in the value of an entry": {
			input: "{x: 'a'\n: b}\n",
			err:   refusal{valueKey, 1, 5},
		},
		"double-quoted key in the value of an entry": {
			input: "{x: \"a\"\n: b}\n",
			err:   refusal{valueKey, 1, 5},
		},
		"integer key in the value of an entry": {
			input: "{x: 1\n: b}\n",
			err:   refusal{valueKey, 1, 5},
		},
		"float key in the value of an entry": {
			input: "{x: 1.5\n: b}\n",
			err:   refusal{valueKey, 1, 5},
		},
		"boolean key in the value of an entry": {
			input: "{x: true\n: b}\n",
			err:   refusal{valueKey, 1, 5},
		},
		"null key in the value of an entry": {
			input: "{x: null\n: b}\n",
			err:   refusal{valueKey, 1, 5},
		},
		"alias key in the value of an entry": {
			input: "{x: *y\n: b}\n",
			err:   refusal{valueKey, 1, 5},
		},
		"tagged plain key in the value of an entry": {
			input: "{x: !t a\n: b}\n",
			err:   refusal{valueKey, 1, 5},
		},
		"tagged quoted key in the value of an entry": {
			input: "{x: !t 'a'\n: b}\n",
			err:   refusal{valueKey, 1, 5},
		},
		"anchored integer key in the value of an entry": {
			input: "{x: &y 1\n: b}\n",
			err:   refusal{valueKey, 1, 5},
		},
		"quoted key in the value of a second entry": {
			input: "{x: y, z: 'a'\n: b}\n",
			err:   refusal{valueKey, 1, 11},
		},
		"quoted key in the value of an explicit key": {
			input: "{? x : 'a'\n: b}\n",
			err:   refusal{valueKey, 1, 8},
		},
		"quoted key with a comment in the value of an entry": {
			input: "{x: 'a' # c\n: b}\n",
			err:   refusal{valueKey, 1, 5},
		},
		"quoted key above a comment line in the value of an entry": {
			input:        "{x: 'a'\n# c\n: b}\n",
			err:          refusal{valueKey, 1, 5},
			withComments: &refusal{"',' or '}' must be specified", 2, 1},
		},
		"quoted key below the key of its entry": {
			input: "{x:\n'a'\n: b}\n",
			err:   refusal{valueKey, 2, 1},
		},
		"quoted key above an indented colon": {
			input: "{x: 'a'\n  : b}\n",
			err:   refusal{valueKey, 1, 5},
		},
		"quoted key above a colon without a value": {
			input: "{x: 'a'\n:}\n",
			err:   refusal{valueKey, 1, 5},
		},
		"quoted key in the value of a pair in a flow sequence": {
			// An earlier check refuses the quoted scalar after the pair,
			// before the parse reaches its ":", so the text keeps that
			// refusal.
			input: "[x:\n'a'\n: b]\n",
			err:   refusal{"',' or ']' must be specified", 2, 1},
		},
		"quoted key in the value of a pair in a nested flow sequence": {
			input: "{x: [a:\n'b'\n: c]}\n",
			err:   refusal{"',' or ']' must be specified", 2, 1},
		},
		"quoted key of a pair in a flow sequence": {
			// The scan reads "\n: b" as a plain scalar.
			input: "['a'\n: b]\n",
			err:   refusal{"',' or ']' must be specified", 2, 1},
		},
		"integer key of a pair in a flow sequence": {
			input: "[1\n: b]\n",
			err:   refusal{implicitLineBreak, 1, 2},
		},
		"string tag key of a pair in a flow sequence": {
			input: "[!!str\n: 1]\n",
			err:   refusal{implicitLineBreak, 1, 2},
		},
		"null tag key of a pair in a flow sequence": {
			input: "[!!null\n: 1]\n",
			err:   refusal{implicitLineBreak, 1, 2},
		},
		"tagged quoted key on two lines in the value of an entry": {
			input: "{x: !t \"a\nb\": c}\n",
			err:   refusal{valueKey, 1, 5},
		},
		"anchored quoted key on two lines in the value of an entry": {
			input: "{x: &q 'a\nb': c}\n",
			err:   refusal{valueKey, 1, 5},
		},
		"tagged single-quoted key on two lines of a pair in a flow sequence": {
			// The scan refuses a quoted key on two lines in a flow
			// sequence first.
			input: "[!t 'a\n b': c]\n",
			err:   refusal{"',' or ']' must be specified", 2, 4},
		},
		"anchored single-quoted key on two lines of a pair in a flow sequence": {
			input: "[&x 'a\n b': c]\n",
			err:   refusal{"',' or ']' must be specified", 2, 4},
		},
		"tagged double-quoted key on two lines of a pair in a flow sequence": {
			input: "[!t \"a\n b\": c]\n",
			err:   refusal{"',' or ']' must be specified", 2, 4},
		},
		"tagged plain key on two lines of a pair in a flow sequence": {
			input: "[!t a\n b: c]\n",
			err:   refusal{"',' or ']' must be specified", 2, 2},
		},
		"string tag key above a comment line in a flow sequence": {
			input: "[!!str\n# c\n: 1]\n",
			err:   refusal{implicitLineBreak, 1, 2},
		},
		"commented string tag key above a comment line in a flow sequence": {
			input: "[!!str # l\n# c\n: 1]\n",
			err:   refusal{implicitLineBreak, 1, 2},
		},
		"string tag key above a comment line in a nested flow sequence": {
			input: "{a: [!!str\n  # c\n  : 1]}\n",
			err:   refusal{implicitLineBreak, 1, 6},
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
				for tokens, parse := range map[string]func() (*ast.File, error){
					"bytes":          func() (*ast.File, error) { return yamlparse.ParseBytes([]byte(tc.input), m) },
					"scanner tokens": func() (*ast.File, error) { return yamlparse.Parse(yamlscan.Tokenize(tc.input), m) },
				} {
					msg := mode + ", " + tokens

					want := tc.err

					if m == yamlparse.ParseComments && tc.withComments != nil {
						want = *tc.withComments
					}

					_, err := parse()

					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, msg)
					assert.Equal(t, want.msg, syntaxErr.Message, msg)
					assert.Equal(t, want.line, syntaxErr.Token.Position.Line, msg)
					assert.Equal(t, want.col, syntaxErr.Token.Position.Column, msg)
				}
			}
		})
	}
}

func TestParse_TypedImplicitKeyAboveColonInFlowMapping(t *testing.T) {
	t.Parallel()

	// The implicit key of an entry of a flow mapping can stand on a line
	// above its ":" whatever its type, as a plain key can. An explicit key
	// can too, in a flow mapping and in a flow sequence. A key that spans
	// lines but ends on the line of its ":" passes the check.
	tcs := map[string]struct {
		input string
		// The text of the document.
		want string
	}{
		"single-quoted key": {
			input: "{'a'\n: b}\n",
			want:  "{'a': b}",
		},
		"integer key": {
			input: "{1\n: b}\n",
			want:  "{1: b}",
		},
		"tagged quoted key": {
			input: "{!t 'a'\n: b}\n",
			want:  "{!t 'a': b}",
		},
		"anchored integer key": {
			input: "{&x 1\n: b}\n",
			want:  "{&x 1: b}",
		},
		"mapping in a flow sequence": {
			input: "[{'a'\n: b}]\n",
			want:  "[{'a': b}]",
		},
		"mapping in the value of a flow mapping": {
			input: "{x: {'a'\n: b}}\n",
			want:  "{x: {'a': b}}",
		},
		"explicit key of a flow mapping": {
			input: "{? 'a'\n: b}\n",
			want:  "{? 'a': b}",
		},
		"explicit key of a flow sequence": {
			input: "[? 'a'\n: b]\n",
			want:  "[ ? 'a': b]",
		},
		"quoted key on two lines": {
			input: "{\"a\nb\": c}\n",
			want:  "{\"a b\": c}",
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
				for tokens, parse := range map[string]func() (*ast.File, error){
					"bytes":          func() (*ast.File, error) { return yamlparse.ParseBytes([]byte(tc.input), m) },
					"scanner tokens": func() (*ast.File, error) { return yamlparse.Parse(yamlscan.Tokenize(tc.input), m) },
				} {
					msg := mode + ", " + tokens

					f, err := parse()
					require.NoError(t, err, msg)
					require.Len(t, f.Docs, 1, msg)
					assert.Equal(t, tc.want, f.Docs[0].String(), msg)
				}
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
// sequence at the root whose first item pairs a key without a node with an
// empty value. The pair takes the text of its token from colon, which is
// ":" for a pair with a ":" and "null" for a pair without one.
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

// emptyKeyPair returns the nodes, as nodesOf lists them, of a flow
// sequence at the root whose first item is a pair with an empty key. The
// nodes of the value of the pair follow.
func emptyKeyPair(value ...string) []string {
	return append([]string{
		"Document [", "Sequence [", "Mapping :", "MappingValue :", "Null null",
	}, value...)
}

// pairInSequence returns the nodes, as nodesOf lists them, of a flow
// sequence at the root whose first item is a pair with the key, up to the
// nodes of the value.
func pairInSequence(key string) []string {
	return []string{
		"Document [", "Sequence [", "Mapping :", "MappingValue :", "String " + key,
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

func TestParse_ImplicitKeyAboveColonInBlockMapping(t *testing.T) {
	t.Parallel()

	// YAML puts the content of an implicit key of a block mapping on the
	// line of its ":", whatever the type and the properties of the key.
	// Go-yaml refuses only a plain key without properties or a line
	// comment, and a quoted key without properties that spans lines. The
	// copy refuses each key whose first scalar, alias, or block scalar
	// header stands on a line above the ":", at the first token of the
	// key. Properties alone on a line above the ":" are not a key. They
	// belong to the mapping that the ":" starts, which must be the first
	// node of the properties.
	tcs := map[string]struct {
		input string
		// The text of the document, when the input parses.
		want string
		// The text of the document in the named readings, where it differs
		// from want.
		readingWant map[string]string
		// The message of the error, when the input does not parse.
		msg string
		// The position of the error, as line:column.
		pos string
	}{
		"tagged key": {
			input: "x: 1\n!t a\n: 1\n",
			msg:   "unexpected key name",
			pos:   "2:1",
		},
		"key with a secondary tag": {
			input: "x: 1\n!!str a\n: 1\n",
			msg:   "unexpected key name",
			pos:   "2:1",
		},
		"anchored key": {
			input: "x: 1\n&y a\n: 1\n",
			msg:   "unexpected key name",
			pos:   "2:1",
		},
		"anchored and tagged key": {
			input: "x: 1\n&y !t a\n: 1\n",
			msg:   "unexpected key name",
			pos:   "2:1",
		},
		"tagged key with a line comment": {
			input: "x: 1\n!t a # c\n: 1\n",
			msg:   "unexpected key name",
			pos:   "2:1",
		},
		"tagged key above a comment line": {
			input: "x: 1\n!t a\n# c\n: 1\n",
			msg:   "unexpected key name",
			pos:   "2:1",
		},
		"plain key above a comment line and a colon without a value": {
			input: "a\n# c\n:\n",
			msg:   "unexpected key name",
			pos:   "1:1",
		},
		"single-quoted key above a comment line": {
			input: "'a'\n# c\n: 1\n",
			msg:   "unexpected key name",
			pos:   "1:1",
		},
		"tagged quoted key that spans lines": {
			input: "x: 1\n!t 'a\n  b'\n: 1\n",
			msg:   "unexpected key name",
			pos:   "2:1",
		},
		"tagged quoted key that ends on the line of its colon": {
			input: "x: 1\n!t 'a\n  b': 1\n",
			msg:   "unexpected key name",
			pos:   "2:1",
		},
		"tagged key after an explicit key": {
			input: "? b\n!!str a\n: 1\n",
			msg:   "unexpected key name",
			pos:   "2:1",
		},
		"tagged key after an explicit key without a node": {
			input: "?\n!!str a\n: 1\n",
			msg:   "unexpected key name",
			pos:   "2:1",
		},
		"tagged key after the value of an explicit key": {
			input: "? b\n: c\n!!str a\n: 1\n",
			msg:   "unexpected key name",
			pos:   "3:1",
		},
		"tagged key of a root mapping": {
			input: "!t a\n: 1\n",
			msg:   "unexpected key name",
			pos:   "1:1",
		},
		"tagged key in a block sequence": {
			input: "- !t a\n  : 1\n",
			msg:   "unexpected key name",
			pos:   "1:3",
		},
		"tagged key in a nested mapping": {
			input: "v:\n  !t a\n  : 1\n",
			msg:   "unexpected key name",
			pos:   "2:3",
		},
		"anchored plain key that spans lines": {
			input: "&a a\nb: 1\n",
			msg:   "unexpected key name",
			pos:   "1:1",
		},
		"tagged plain key that spans lines": {
			input: "!t a\nb: 1\n",
			msg:   "unexpected key name",
			pos:   "1:1",
		},
		// YAML 1.2 lets an anchor name hold a ":", so the anchor is "a:".
		"key after an anchor that ends with a colon": {
			input: "&a: a\nb: 1\n",
			msg:   "unexpected key name",
			pos:   "1:1",
		},
		"key after an anchor that ends with a colon in a block sequence": {
			input: "- &a: a\n  b: 1\n",
			msg:   "unexpected key name",
			pos:   "1:3",
		},
		"single-quoted key": {
			input: "x: 1\n'a'\n: 1\n",
			msg:   "unexpected key name",
			pos:   "2:1",
		},
		"double-quoted key": {
			input: "x: 1\n\"a\"\n: 1\n",
			msg:   "unexpected key name",
			pos:   "2:1",
		},
		"double-quoted key of a root mapping": {
			input: "\"a\"\n: 1\n",
			msg:   "unexpected key name",
			pos:   "1:1",
		},
		"double-quoted key in a block sequence": {
			input: "- \"q\"\n  : 1\n",
			msg:   "unexpected key name",
			pos:   "1:3",
		},
		"integer key": {
			input: "x: 1\n1\n: 1\n",
			msg:   "unexpected key name",
			pos:   "2:1",
		},
		"tagged integer key": {
			input: "x: 1\n!t 1\n: 2\n",
			msg:   "unexpected key name",
			pos:   "2:1",
		},
		"float key": {
			input: "x: 1\n1.5\n: 1\n",
			msg:   "unexpected key name",
			pos:   "2:1",
		},
		"boolean key": {
			input: "x: 1\ntrue\n: 1\n",
			msg:   "unexpected key name",
			pos:   "2:1",
		},
		"null key": {
			input: "x: 1\nnull\n: 1\n",
			msg:   "unexpected key name",
			pos:   "2:1",
		},
		"alias key": {
			input: "x: &a 1\n*a\n: 1\n",
			msg:   "unexpected key name",
			pos:   "2:1",
		},
		// The scanner refuses a block scalar header at the column of the
		// key before it, before the parse reads the header as a key.
		"block scalar key": {
			input: "x: 1\n|\n a\n: c\n",
			msg:   "a block scalar header must be indented past the block node that holds it",
			pos:   "2:1",
		},
		"block scalar key in a nested mapping": {
			input: "m:\n  |-\n    k\n  : v",
			msg:   "unexpected key name",
			pos:   "2:3",
		},
		"plain key with a line comment": {
			input: "a # c\n: 1\n",
			msg:   "unexpected key name",
			pos:   "1:1",
		},
		"plain key with a line comment after a pair": {
			input: "x: 1\na # c\n: 1\n",
			msg:   "unexpected key name",
			pos:   "2:1",
		},
		"plain key with a line comment in a block sequence": {
			input: "- a # c\n  : 1\n",
			msg:   "unexpected key name",
			pos:   "1:3",
		},
		"quoted key with a space before the line break": {
			input: "'q' \n: 1",
			msg:   "unexpected key name",
			pos:   "1:1",
		},
		"quoted key with spaces before the line break after a pair": {
			input: "a: 1\n'q'  \n: 2",
			msg:   "unexpected key name",
			pos:   "2:1",
		},
		"double-quoted key with a space before the line break": {
			input: "\"q\" \n: 1",
			msg:   "unexpected key name",
			pos:   "1:1",
		},
		"double-quoted key above a blank line": {
			input: "\"q\"\n  \n: 1",
			msg:   "unexpected key name",
			pos:   "1:1",
		},
		"double-quoted key with a tab before the line break": {
			input: "\"q\"\t\n: 1",
			msg:   "unexpected key name",
			pos:   "1:1",
		},
		"double-quoted key with a space in a block sequence": {
			input: "- \"q\" \n  : 1",
			msg:   "unexpected key name",
			pos:   "1:3",
		},
		"empty quoted key above a blank line": {
			input: "''\n\n:",
			msg:   "unexpected key name",
			pos:   "1:1",
		},
		// The scanner reads the lines before the ":" as one plain string key
		// at the first line, and the "<<" ends its text.
		"plain lines above a <<": {
			input: "x\nx\n<<: *an",
			msg:   "unexpected key name",
			pos:   "1:1",
		},
		"plain line and an alias above a <<": {
			input: "x\n*a\n\n<<: *an",
			msg:   "unexpected key name",
			pos:   "1:1",
		},
		"indented plain line above a <<": {
			input: "  text\n<<: *an",
			msg:   "unexpected key name",
			pos:   "1:3",
		},
		// Properties alone above the ":" belong to the mapping. A
		// secondary scalar tag cannot tag a mapping, and after an earlier
		// pair the properties cannot belong to the mapping at all.
		"key of only a tag": {
			input: "!!str\n: 1\n",
			msg:   "value is not allowed in this context",
			pos:   "2:1",
		},
		"key of only a local tag": {
			input: "!t\n: 1\n",
			want:  "!t\n: 1",
		},
		"key of only a tag on the line of its colon": {
			input: "!!str : 1\n",
			want:  "!!str : 1",
		},
		"key of only a tag after a pair": {
			input: "a: 1\n!!str\n: 2\n",
			msg:   "non-map value is specified",
			pos:   "2:1",
		},
		"key of only a null tag after a pair": {
			input: "x: 1\n!!null\n: 2\n",
			msg:   "non-map value is specified",
			pos:   "2:1",
		},
		"key of only an anchor after a pair": {
			input: "a: 1\n&x\n: 2\n",
			msg:   "non-map value is specified",
			pos:   "2:1",
		},
		"key of only a tag above a comment line": {
			input: "!!str\n# c\n: 1\n",
			msg:   "value is not allowed in this context",
			pos:   "3:1",
		},
		// Keys on the line of their ":" keep go-yaml's reading.
		"anchored key on the line of its colon": {
			input: "&a a: 1\n",
			want:  "&a a: 1",
		},
		"tag of the mapping above its key": {
			input: "!t\na: 1\n",
			want:  "!t\na: 1",
		},
		"tag of the mapping above its key in a block sequence": {
			input: "- !t\n  a: 1\n",
			want:  "- !t\n    a: 1",
		},
		"explicit key above its colon": {
			input: "? a\n: 1\n",
			want:  "? a: 1",
		},
		"explicit key above a comment line and its colon": {
			input: "? a\n# c\n: 1\n",
			want:  "? a: 1",
			readingWant: map[string]string{
				"bytes with comments":          "? a: 1 # c",
				"scanner tokens with comments": "? a: 1 # c",
			},
		},
	}

	readings := map[string]func(src string) (*ast.File, error){
		"bytes": func(src string) (*ast.File, error) { return yamlparse.ParseBytes([]byte(src), 0) },
		"bytes with comments": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
		},
		"scanner tokens": func(src string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), 0)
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

				var wantErr string

				if tc.msg != "" {
					wantErr = tc.pos + " " + tc.msg
				}

				want := tc.want
				if rw, ok := tc.readingWant[reading]; ok {
					want, wantErr = rw, ""
				}

				if wantErr != "" {
					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, reading)

					p := syntaxErr.Token.Position
					assert.Equal(t, wantErr, fmt.Sprintf("%d:%d %s", p.Line, p.Column, syntaxErr.Message), reading)

					continue
				}

				require.NoError(t, err, reading)
				require.Len(t, f.Docs, 1, reading)
				assert.Equal(t, want, f.Docs[0].String(), reading)
			}
		})
	}
}

func TestParse_CommentLinesBeforeColonOfExplicitKey(t *testing.T) {
	t.Parallel()

	// In a block mapping, comment lines can stand between an explicit key
	// and its ":". Each parse mode finds the nodes that the parse without
	// comments finds. The parse modes that keep comments give the comment
	// lines to the value of the key. Go-yaml refuses most inputs when it
	// keeps comments.
	tcs := map[string]struct {
		input string
		// The text of the document in the parse modes without comments.
		want string
		// The comment group of the value in the parse modes that keep
		// comments, as [yamlparse.ValueComment] gives it.
		comment string
		// Go-yaml reads the input with comments.
		stock bool
	}{
		"scalar key": {
			input:   "? a\n# c\n: b\n",
			want:    "? a: b",
			comment: "# c",
		},
		"two comment lines": {
			input:   "? a\n# c\n# d\n: b\n",
			want:    "? a: b",
			comment: "# c\n# d",
			stock:   true,
		},
		"blank lines around the comment line": {
			input:   "? a\n\n# c\n\n: b\n",
			want:    "? a: b",
			comment: "# c",
		},
		"indented comment line": {
			input:   "? a\n  # c\n: b\n",
			want:    "? a: b",
			comment: "# c",
		},
		"anchored and tagged scalar key": {
			input:   "? &x !t a\n# c\n: b\n",
			want:    "? &x !t a: b",
			comment: "# c",
		},
		"block scalar key": {
			input:   "? |\n  a\n# c\n: b\n",
			want:    "? |\n  a: b",
			comment: "# c",
		},
		"flow sequence key": {
			input:   "? [a]\n# c\n: b\n",
			want:    "? [a]: b",
			comment: "# c",
		},
		"key without a node": {
			input:   "? \n# c\n: b\n",
			want:    "? : b",
			comment: "# c",
		},
		"key with only a tag": {
			input:   "? !t\n# c\n: b\n",
			want:    "? !t : b",
			comment: "# c",
		},
		"key in a nested mapping": {
			input:   "x:\n  ? a\n  # c\n  : b\n",
			want:    "x:\n  ? a: b",
			comment: "# c",
		},
		"value with comment lines of its own": {
			input:   "? a\n# c\n:\n  # d\n  b\n",
			want:    "? a: b",
			comment: "# c\n# d",
		},
		// The value keeps its line comment after the comment lines between
		// the key and the ":". Go-yaml drops it.
		"value with a line comment": {
			input:   "? a\n# c\n: b # d\n",
			want:    "? a: b",
			comment: "# c\n# d",
		},
		"flow sequence key and value with a line comment": {
			input:   "? [a]\n# c\n: b # d\n",
			want:    "? [a]: b",
			comment: "# c\n# d",
		},
		"mapping value with comment lines of its own": {
			input:   "? a\n# c\n:\n  # d\n  x: y\n",
			want:    "? a:\n  x: y",
			comment: "# c\n# d",
		},
		"sequence value": {
			input:   "? [a]\n# c\n:\n  - x\n",
			want:    "? [a]:\n  - x",
			comment: "# c",
		},
		"empty value": {
			input:   "? a\n# c\n:\nz: 1\n",
			want:    "? a:\nz: 1",
			comment: "# c",
			stock:   true,
		},
	}

	readings := map[string]struct {
		parse func(src string) (*ast.File, error)
		// The parse keeps comments.
		comments bool
	}{
		"bytes": {
			parse: func(src string) (*ast.File, error) { return yamlparse.ParseBytes([]byte(src), 0) },
		},
		"bytes with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
			},
			comments: true,
		},
		"scanner tokens": {
			parse: func(src string) (*ast.File, error) { return yamlparse.Parse(yamlscan.Tokenize(src), 0) },
		},
		"scanner tokens with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
			},
			comments: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := parser.ParseBytes([]byte(tc.input), parser.ParseComments)
			if tc.stock {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}

			plain, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			require.NoError(t, err)

			for reading, r := range readings {
				f, err := r.parse(tc.input)
				require.NoError(t, err, reading)
				require.Len(t, f.Docs, 1, reading)
				assert.Equal(t, nodesOf(plain), nodesOf(f), reading)

				m, ok := f.Docs[0].Body.(*ast.MappingNode)
				require.True(t, ok, reading)

				// The pair of the explicit key is the first pair of the
				// innermost mapping that starts the document.
				pair := m.Values[0]
				for {
					inner, ok := pair.Value.(*ast.MappingNode)
					if !ok || pair.Key.GetToken().Value == "?" {
						break
					}

					pair = inner.Values[0]
				}

				// A mapping value holds its head comment on its first
				// pair.
				node := pair.Value
				if inner, ok := node.(*ast.MappingNode); ok {
					node = inner.Values[0]
				}

				var comment string

				// The parse moves the comments after the first of a value
				// to the foot comment of its pair, and ValueComment gives
				// them back.
				if cm := yamlparse.ValueComment(node); cm != nil {
					comment = cm.String()
				}

				if r.comments {
					assert.Equal(t, tc.comment, comment, reading)
				} else {
					assert.Equal(t, tc.want, f.Docs[0].String(), reading)
					assert.Empty(t, comment, reading)
				}
			}
		})
	}
}

func TestParse_CommentLinesBeforeColonOfImplicitKeyInFlowMapping(t *testing.T) {
	t.Parallel()

	// In a flow mapping, comment lines can stand between the implicit key
	// of an entry and its ":". Each parse mode finds the nodes that the
	// parse without comments finds. The parse modes that keep comments
	// give the comment lines to the value of the key, or to the null of a
	// key without a value. Go-yaml refuses each input when it keeps
	// comments.
	tcs := map[string]struct {
		input string
		// The nodes that hold a comment in the parse modes that keep
		// comments, as commentedNodes lists them.
		comments []string
	}{
		"single-quoted key without a value": {
			input:    "{'a'\n# c\n:}\n",
			comments: []string{"Null null: # c"},
		},
		"single-quoted key": {
			input:    "{'a'\n# c\n: b}\n",
			comments: []string{"String b: # c"},
		},
		"double-quoted key": {
			input:    "{\"a\"\n# c\n: b}\n",
			comments: []string{"String b: # c"},
		},
		"integer key": {
			input:    "{1\n# c\n: b}\n",
			comments: []string{"String b: # c"},
		},
		"plain key": {
			input:    "{a\n# c\n: b}\n",
			comments: []string{"String b: # c"},
		},
		"two comment lines": {
			input:    "{a\n# c\n# d\n: b}\n",
			comments: []string{"String b: # c\n# d"},
		},
		"blank line before the comment line": {
			input:    "{a\n\n# c\n: b}\n",
			comments: []string{"String b: # c"},
		},
		"indented comment line and colon": {
			input:    "{a\n  # c\n  : b}\n",
			comments: []string{"String b: # c"},
		},
		"anchored key": {
			input:    "{&x a\n# c\n: b}\n",
			comments: []string{"String b: # c"},
		},
		"tagged key": {
			input:    "{!t a\n# c\n: b}\n",
			comments: []string{"String b: # c"},
		},
		"alias key": {
			input:    "{*x\n# c\n: b}\n",
			comments: []string{"String b: # c"},
		},
		"key of a second entry": {
			input:    "{x: y, a\n# c\n: b}\n",
			comments: []string{"String b: # c"},
		},
		"alias key of a second entry": {
			input:    "{&x a, *x\n# c\n: b}\n",
			comments: []string{"String b: # c"},
		},
		"mapping in a flow sequence": {
			input:    "[{a\n# c\n: b}]\n",
			comments: []string{"String b: # c"},
		},
		"key without a value": {
			input:    "{a\n# c\n:}\n",
			comments: []string{"Null null: # c"},
		},
		"key with a line comment": {
			input:    "{a # c\n# d\n: b}\n",
			comments: []string{"String a: # c", "String b: # d"},
		},
		"key with a line comment and without a value": {
			input:    "{a # c\n# d\n:}\n",
			comments: []string{"String a: # c", "Null null: # d"},
		},
		"value with comment lines of its own": {
			input:    "{a\n# c\n:\n# d\n b}\n",
			comments: []string{"String b: # c\n# d"},
		},
		"flow sequence value": {
			input:    "{a\n# c\n: [b]}\n",
			comments: []string{"Sequence [: # c"},
		},
	}

	readings := map[string]struct {
		parse func(src string) (*ast.File, error)
		// The parse keeps comments.
		comments bool
	}{
		"bytes": {
			parse: func(src string) (*ast.File, error) { return yamlparse.ParseBytes([]byte(src), 0) },
		},
		"bytes with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
			},
			comments: true,
		},
		"scanner tokens": {
			parse: func(src string) (*ast.File, error) { return yamlparse.Parse(yamlscan.Tokenize(src), 0) },
		},
		"scanner tokens with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
			},
			comments: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := parser.ParseBytes([]byte(tc.input), parser.ParseComments)
			require.Error(t, err)

			plain, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			require.NoError(t, err)

			for reading, r := range readings {
				f, err := r.parse(tc.input)
				require.NoError(t, err, reading)
				assert.Equal(t, nodesOf(plain), nodesOf(f), reading)

				if r.comments {
					assert.Equal(t, tc.comments, commentedNodes(f), reading)
				} else {
					assert.Nil(t, commentedNodes(f), reading)
				}
			}
		})
	}
}

func TestParse_CommentLinesBeforeColonOfImplicitKeyInFlowMappingRefused(t *testing.T) {
	t.Parallel()

	// Comment lines above the ":" of an implicit key do not change the
	// refusal of a key that does not start an entry of a flow mapping. A
	// scalar in the value of an entry is not a key, and the parse with
	// comments reads the comment line where it requires a "," or a "}".
	// YAML takes the implicit key of a pair in a flow sequence and its ":"
	// on one line. The parse with comments refuses such a key above its
	// ":", as the parse without them does.
	tcs := map[string]struct {
		input string
		// The message of the refusal of the parse with comments.
		msg string
		// The position of the refusal, as line and column.
		line, col int
	}{
		"single-quoted scalar in the value of an entry": {
			input: "{x: 'a'\n# c\n: b}\n",
			msg:   "',' or '}' must be specified",
			line:  2,
			col:   1,
		},
		"double-quoted scalar in the value of an entry": {
			input: "{x: \"a\"\n# c\n: b}\n",
			msg:   "',' or '}' must be specified",
			line:  2,
			col:   1,
		},
		"integer in the value of an entry": {
			input: "{x: 1\n# c\n: b}\n",
			msg:   "',' or '}' must be specified",
			line:  2,
			col:   1,
		},
		"plain scalar in the value of an entry": {
			input: "{x: a\n# c\n: b}\n",
			msg:   "',' or '}' must be specified",
			line:  2,
			col:   1,
		},
		"scalar in the value of an entry of a mapping in a flow sequence": {
			input: "[{x: 'a'\n# c\n: b}]\n",
			msg:   "',' or '}' must be specified",
			line:  2,
			col:   1,
		},
		"key of a pair in a flow sequence": {
			input: "[a\n# c\n: b]\n",
			msg:   "map key definition includes an implicit line break",
			line:  1,
			col:   2,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for tokens, parse := range map[string]func() (*ast.File, error){
				"bytes": func() (*ast.File, error) {
					return yamlparse.ParseBytes([]byte(tc.input), yamlparse.ParseComments)
				},
				"scanner tokens": func() (*ast.File, error) {
					return yamlparse.Parse(yamlscan.Tokenize(tc.input), yamlparse.ParseComments)
				},
			} {
				_, err := parse()

				var syntaxErr *yaml.SyntaxError

				require.ErrorAs(t, err, &syntaxErr, tokens)
				assert.Equal(t, tc.msg, syntaxErr.Message, tokens)
				assert.Equal(t, tc.line, syntaxErr.Token.Position.Line, tokens)
				assert.Equal(t, tc.col, syntaxErr.Token.Position.Column, tokens)

				_, err = yamlparse.ParseBytes([]byte(tc.input), 0)
				require.Error(t, err, tokens)
			}
		})
	}
}

func TestParse_CommentLinesAfterExplicitKeyIndicator(t *testing.T) {
	t.Parallel()

	// Comment lines can stand between the "?" of an explicit key and the
	// node of the key, in a block mapping and in a flow collection. Each
	// parse mode finds the nodes that the parse without comments finds.
	// The parse modes that keep comments give the comment lines to the
	// node of the key as its head comment, or to the null of a key without
	// a node. Go-yaml refuses each input when it keeps comments.
	tcs := map[string]struct {
		input string
		// The text of the file in the parse modes that keep comments.
		want string
		// The nodes that hold a comment in the parse modes that keep
		// comments, as commentedNodes lists them.
		comments []string
	}{
		"scalar key": {
			input:    "? \n# c\n  a\n: 1\n",
			want:     "? a # c: 1\n",
			comments: []string{"String a: # c"},
		},
		"no space after the indicator": {
			input:    "?\n# c\n  a\n: 1\n",
			want:     "? a # c: 1\n",
			comments: []string{"String a: # c"},
		},
		"comment on the line of the indicator": {
			input:    "? # x\n# c\n  a\n: 1\n",
			want:     "? a # c: 1\n",
			comments: []string{"MappingKey ?: # x", "String a: # c"},
		},
		"comment on the line of the indicator of a key without a colon": {
			input:    "? # x\n# c\n  a\n",
			want:     "? a # c:\n",
			comments: []string{"MappingKey ?: # x", "String a: # c"},
		},
		"two comment lines": {
			input:    "? \n# c\n# d\n  a\n: 1\n",
			want:     "? a # c\n# d: 1\n",
			comments: []string{"String a: # c\n# d"},
		},
		"blank line below the comment line": {
			input:    "? \n# c\n\n  a\n: 1\n",
			want:     "? a # c: 1\n",
			comments: []string{"String a: # c"},
		},
		"indented comment line": {
			input:    "? \n  # c\n  a\n: 1\n",
			want:     "? a # c: 1\n",
			comments: []string{"String a: # c"},
		},
		"key in a sequence entry": {
			input:    "- ? \n  # c\n    a\n  : 1\n",
			want:     "- ? a # c: 1\n",
			comments: []string{"String a: # c"},
		},
		"key in a nested mapping": {
			input:    "a:\n  ? \n  # c\n    b\n  : 1\n",
			want:     "a:\n  ? b # c: 1\n",
			comments: []string{"String b: # c"},
		},
		"single-quoted key": {
			input:    "? \n# c\n  'a'\n: 1\n",
			want:     "? 'a' # c: 1\n",
			comments: []string{"String a: # c"},
		},
		"double-quoted key": {
			input:    "? \n# c\n  \"a\"\n: 1\n",
			want:     "? \"a\" # c: 1\n",
			comments: []string{"String a: # c"},
		},
		"block scalar key": {
			input:    "? \n# c\n  |\n  a\n: 1\n",
			want:     "? | # c\n  a: 1\n",
			comments: []string{"Literal |: # c"},
		},
		"alias key": {
			input:    "? \n# c\n  *x\n: 1\n",
			want:     "? *x: 1\n",
			comments: []string{"Alias *: # c"},
		},
		"anchored key": {
			input:    "? \n# c\n  &x a\n: 1\n",
			want:     "? &x a: 1\n",
			comments: []string{"Anchor &: # c"},
		},
		"tagged key": {
			input:    "? \n# c\n  !t a\n: 1\n",
			want:     "? !t a: 1\n",
			comments: []string{"Tag !t: # c"},
		},
		"multi-line scalar key": {
			input:    "? \n# c\n  a\n  b\n: 1\n",
			want:     "? a b # c: 1\n",
			comments: []string{"String a b: # c"},
		},
		"key without a colon": {
			input:    "? \n# c\n  a\n",
			want:     "? a # c:\n",
			comments: []string{"String a: # c"},
		},
		"comment lines before the colon too": {
			input:    "? \n# c\n  a\n# d\n: 1\n",
			want:     "? a # c: 1 # d\n",
			comments: []string{"String a: # c", "Integer 1: # d"},
		},
		// The key keeps its line comment after the comment lines.
		"scalar key with a line comment": {
			input:    "? \n# c\n  a # t\n: 1\n",
			want:     "? a # c\n# t: 1\n",
			comments: []string{"String a: # c\n# t"},
		},
		"block flow sequence key": {
			input:    "? \n# c\n  [a]\n: 1\n",
			want:     "? [a] # c: 1\n",
			comments: []string{"Sequence [: # c"},
		},
		"block sequence key": {
			input:    "? \n# c\n  - a\n: 1\n",
			want:     "?   # c\n  - a: 1\n",
			comments: []string{"Sequence -: # c"},
		},
		"key in a flow mapping": {
			input:    "{? \n# c\n a: 1}\n",
			want:     "{? a # c: 1}\n",
			comments: []string{"String a: # c"},
		},
		"key without a value in a flow mapping": {
			input:    "{? \n# c\n a}\n",
			want:     "{? a # c:}\n",
			comments: []string{"String a: # c"},
		},
		"comment on the line of the indicator in a flow mapping": {
			input:    "{? # x\n# c\n a}\n",
			want:     "{? a # c:}\n",
			comments: []string{"MappingKey ?: # x", "String a: # c"},
		},
		"key with a line comment in a flow mapping": {
			input:    "{? \n# c\n a # t\n : b}\n",
			want:     "{? a # c\n# t: b}\n",
			comments: []string{"String a: # c\n# t"},
		},
		"key in a flow sequence": {
			input:    "[? \n# c\n a]\n",
			want:     "[ ? a # c:]\n",
			comments: []string{"String a: # c"},
		},
		"key with a value in a flow sequence": {
			input:    "[? \n# c\n a: 1]\n",
			want:     "[ ? a # c: 1]\n",
			comments: []string{"String a: # c"},
		},
		"anchored key in a flow sequence": {
			input:    "[? \n# c\n &x a]\n",
			want:     "[ ? &x a:]\n",
			comments: []string{"Anchor &: # c"},
		},
		"tagged key in a flow sequence": {
			input:    "[? \n# c\n !t a]\n",
			want:     "[ ? !t a:]\n",
			comments: []string{"Tag !t: # c"},
		},
		"key without a node at the end of a flow sequence": {
			input:    "[? \n# c\n ]\n",
			want:     "[ ? # c:]\n",
			comments: []string{"Null null: # c"},
		},
		"key without a node before a comma": {
			input:    "[? \n# c\n , b]\n",
			want:     "[ ? # c:, b]\n",
			comments: []string{"Null null: # c"},
		},
		"key without a node at the end of a flow mapping": {
			input:    "{? \n# c\n }\n",
			want:     "{? # c:}\n",
			comments: []string{"Null null: # c"},
		},
		"key without a node before a colon": {
			input:    "{? \n# c\n : b}\n",
			want:     "{? # c: b}\n",
			comments: []string{"Null null: # c"},
		},
	}

	readings := map[string]struct {
		parse func(src string) (*ast.File, error)
		// The parse keeps comments.
		comments bool
	}{
		"bytes": {
			parse: func(src string) (*ast.File, error) { return yamlparse.ParseBytes([]byte(src), 0) },
		},
		"bytes with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
			},
			comments: true,
		},
		"scanner tokens": {
			parse: func(src string) (*ast.File, error) { return yamlparse.Parse(yamlscan.Tokenize(src), 0) },
		},
		"scanner tokens with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
			},
			comments: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := parser.ParseBytes([]byte(tc.input), parser.ParseComments)
			require.Error(t, err)

			plain, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), 0)
			require.NoError(t, err)

			for reading, r := range readings {
				f, err := r.parse(tc.input)
				require.NoError(t, err, reading)
				assert.Equal(t, nodesOf(plain), nodesOf(f), reading)

				if !r.comments {
					assert.Empty(t, commentedNodes(f), reading)

					continue
				}

				assert.Equal(t, tc.want, f.String(), reading)

				assert.Equal(t, tc.comments, commentedNodes(f), reading)
			}
		})
	}
}

func TestParseBytes_KeyIndicatorBeforeLineBreak(t *testing.T) {
	t.Parallel()

	// ParseBytes reads a "?" before a line break or the end of the input
	// as the indicator of an explicit key, as the parse of the scanner
	// tokens does. Go-yaml's lexer reads that "?" as a plain scalar, so
	// go-yaml refuses each input or reads it otherwise.
	tcs := map[string]struct {
		input string
		// The text of the file.
		want string
	}{
		"mapping key in the value of a key": {
			input: "v:\n  ?\n    a: 1\n",
			want:  "v:\n  ?     a: 1:\n",
		},
		"mapping key with a colon": {
			input: "v:\n  ?\n    a: 1\n  :\n",
			want:  "v:\n  ?     a: 1:\n",
		},
		"mapping key with a value": {
			input: "v:\n  ?\n    a: 1\n  : b\n",
			want:  "v:\n  ?     a: 1: b\n",
		},
		"mapping key at the top": {
			input: "?\n  a: 1\n",
			want:  "?   a: 1:\n",
		},
		"mapping key in a sequence entry": {
			input: "- ?\n    a: 1\n",
			want:  "- ?     a: 1:\n",
		},
		"explicit key in the key": {
			input: "v:\n  ?\n    ? a\n",
			want:  "v:\n  ?     ? a::\n",
		},
		"explicit key in the key with colons": {
			input: "v:\n  ?\n    ? a\n    :\n  :\n",
			want:  "v:\n  ?     ? a::\n",
		},
		"comment line before an explicit key in the key": {
			input: "v:\n  ?\n    # c\n    ? a\n",
			want:  "v:\n  ?     ? a::\n",
		},
		"comment line before a mapping key": {
			input: "v:\n  ?\n    # c\n    a: 1\n",
			want:  "v:\n  ?     a: 1:\n",
		},
		"scalar key": {
			input: "?\n  a\n: 1\n",
			want:  "? a: 1\n",
		},
		"two keys": {
			input: "?\n  a\n: 1\n?\n  b\n: 2\n",
			want:  "? a: 1\n? b: 2\n",
		},
		"key after a multibyte rune": {
			input: "é: 1\n?\n  a\n: 2\n",
			want:  "é: 1\n? a: 2\n",
		},
		"key before a CRLF": {
			input: "?\r\n  a: 1\r\n",
			want:  "?   a: 1:\n",
		},
		"key at the end of the input": {
			input: "?",
			want:  "? :\n",
		},
		"key in a flow sequence": {
			input: "[?\n a]\n",
			want:  "[ ? a:]\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			plain, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), 0)
			require.NoError(t, err)

			stock, err := parser.ParseBytes([]byte(tc.input), 0)
			if err == nil {
				assert.NotEqual(t, nodesOf(plain), nodesOf(stock))
			}

			f, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			require.NoError(t, err)
			assert.Equal(t, tc.want, f.String())
			assert.Equal(t, nodesOf(plain), nodesOf(f))

			assert.Equal(t, nodeOffsets(plain), nodeOffsets(f))
		})
	}
}

func TestParseBytes_MergeKeyAfterMergeTag(t *testing.T) {
	t.Parallel()

	// ParseBytes reads a "<<" after a merge tag as a merge key wherever
	// the parse of the scanner tokens does, also when no ":" follows the
	// "<<" on its line. Go-yaml's lexer reads such a "<<" as a plain
	// scalar, so go-yaml refuses each input or reads a string key. The tag
	// of a block mapping on the line above its "<<" key counts too.
	tcs := map[string]struct {
		input string
		// The text of the file.
		want string
	}{
		"implicit key of a flow mapping below its tag": {
			input: "{!!merge\n << : {a: 1}}\n",
			want:  "{!!merge <<:\n      {a: 1}}\n",
		},
		"key below the tag and an anchor": {
			input: "? !!merge &x\n  <<\n: {a: 1}\n",
			want:  "? !!merge &x <<: {a: 1}\n",
		},
		"explicit key without a tag": {
			input: "? <<\n: {a: 1}\n",
			want:  "? <<: {a: 1}\n",
		},
		"explicit key": {
			input: "? !!merge <<\n: {a: 1}\n",
			want:  "? !!merge <<: {a: 1}\n",
		},
		"explicit key in a mapping": {
			input: "v:\n  ? !!merge <<\n  : {a: 1}\n  b: 2\n",
			want:  "v:\n  ? !!merge <<: {a: 1}\n  b: 2\n",
		},
		"explicit key in a sequence entry": {
			input: "- ? !!merge <<\n  : {a: 1}\n",
			want:  "- ? !!merge <<:\n    {a: 1}\n",
		},
		"explicit key without a value": {
			input: "? !!merge <<\n",
			want:  "? !!merge <<:\n",
		},
		"key below its tag": {
			input: "? !!merge\n  <<\n: {a: 1}\n",
			want:  "? !!merge <<: {a: 1}\n",
		},
		"key below the tag on its own line": {
			input: "? \n  !!merge <<\n: {a: 1}\n",
			want:  "? !!merge <<: {a: 1}\n",
		},
		"comment between the tag and the key": {
			input: "? !!merge # c\n  <<\n: {a: 1}\n",
			want:  "? !!merge <<: {a: 1}\n",
		},
		"tag of a handle with the core prefix": {
			input: "%TAG !e! tag:yaml.org,2002:\n---\n? !e!merge <<\n: {a: 1}\n",
			want:  "%TAG !e! tag:yaml.org,2002:\n---\n? !e!merge <<: {a: 1}\n",
		},
		"anchor before the tag": {
			input: "? &x !!merge <<\n: {a: 1}\n",
			want:  "? &x !!merge <<: {a: 1}\n",
		},
		"anchor after the tag": {
			input: "? !!merge &x <<\n: {a: 1}\n",
			want:  "? !!merge &x <<: {a: 1}\n",
		},
		"verbatim tag": {
			input: "? !<tag:yaml.org,2002:merge> <<\n: {a: 1}\n",
			want:  "? !<tag:yaml.org,2002:merge> <<: {a: 1}\n",
		},
		"two keys": {
			input: "? !!merge <<\n: {a: 1}\nb:\n  ? !!merge <<\n  : {c: 2}\n",
			want:  "? !!merge <<: {a: 1}\nb:\n  ? !!merge <<: {c: 2}\n",
		},
		"key after a CRLF comment": {
			input: "# c\r\n? !!merge <<\r\n: {a: 1}\r\n",
			want:  "? !!merge <<: {a: 1}\n",
		},
		"key after a tagged string on its line": {
			input: "{a: !!str <<, ? !!merge <<\n  : {b: 1}}\n",
			want:  "{a: !!str <<, ? !!merge <<:\n    {b: 1}}\n",
		},
		"key after a tagged string in a flow sequence": {
			input: "[!!str <<, {? !!merge <<\n  : {b: 1}}]\n",
			want:  "[!!str <<, {? !!merge <<:\n    {b: 1}}]\n",
		},
		"key after an anchor named <<": {
			input: "{a: &<< x, ? !!merge <<\n  : {b: 1}}\n",
			want:  "{a: &<< x, ? !!merge <<:\n    {b: 1}}\n",
		},
		"key below the tag of its mapping": {
			input: "!t\n<<\t: {a: 1}\n",
			want:  "!t\n<<: {a: 1}\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			plain, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), 0)
			require.NoError(t, err)

			stock, err := parser.ParseBytes([]byte(tc.input), 0)
			if err == nil {
				assert.NotContains(t, nodesOf(stock), "MergeKey <<")
			}

			f, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			require.NoError(t, err)
			assert.Equal(t, tc.want, f.String())
			assert.Equal(t, nodesOf(plain), nodesOf(f))
			assert.Contains(t, nodesOf(f), "MergeKey <<")
		})
	}
}

func TestParseBytes_KeyIndicatorAfterInvalidUTF8(t *testing.T) {
	t.Parallel()

	// The scanner reads a byte that is not valid UTF-8 as the rune U+FFFD,
	// which takes three bytes. After such a byte, ParseBytes keeps a
	// literal key whole, and it reads a "?" before a line break as the
	// indicator of an explicit key.
	tcs := map[string]struct {
		input string
		// The nodes of the file.
		want []string
	}{
		"literal key": {
			input: "a: \"\xff\xff\xff\xff\"\n? |\n  abc\n: v\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "String a",
				"String \uFFFD\uFFFD\uFFFD\uFFFD", "MappingValue :", "MappingKey ?",
				"Literal |", "String abc\n", "String v",
			},
		},
		"key indicator before a line break": {
			input: "a: \"\xff\"\n?\n  c: 1\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "String a",
				"String \uFFFD", "MappingValue 1", "MappingKey ?", "Mapping :",
				"MappingValue :", "String c", "Integer 1", "Null null",
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			plain, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), 0)
			require.NoError(t, err)

			f, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			require.NoError(t, err)
			assert.Equal(t, tc.want, nodesOf(f))
			assert.Equal(t, nodesOf(plain), nodesOf(f))
		})
	}
}

func TestParseBytes_KeyIndicatorIndentInErrorSnippet(t *testing.T) {
	t.Parallel()

	// Go-yaml's lexer leaves the blanks and the line breaks before a "?"
	// out of the Origin of the "?". The snippet of an error of ParseBytes
	// still shows each "?" on its own line, with the number of that line.
	// Go-yaml shows that "?" on the line above, and it numbers each later
	// line one too low.
	tcs := map[string]struct {
		input string
		// The text of the error.
		want string
	}{
		"key in the value of a key": {
			input: "k:\n  ? a\n  : |\n x\n",
			want: "[4:2] value is not allowed in this context\n" +
				"   1 | k:\n   2 |   ? a\n   3 |   : |\n>  4 |  x\n        ^\n",
		},
		"key after a sequence entry": {
			input: "- \n  ? a\n  : |\n x\n",
			want: "[4:2] value is not allowed in this context\n" +
				"   1 | - \n   2 |   ? a\n   3 |   : |\n>  4 |  x\n        ^\n",
		},
		"key after a comment": {
			input: "k: # c\n  ? a\n  : |\n x\n",
			want: "[4:2] value is not allowed in this context\n" +
				"   1 | k: # c\n   2 |   ? a\n   3 |   : |\n>  4 |  x\n        ^\n",
		},
		"key before a line break": {
			input: "k:\n  ?\n    a\n  : |\n x\n",
			want: "[5:2] value is not allowed in this context\n" +
				"   2 |   ?\n   3 |     a\n   4 |   : |\n>  5 |  x\n        ^\n",
		},
		"flow sequence key of a compact mapping": {
			input: "k:\n  ? [a]: |\n    x\n    y\n  : c\n",
			want: "[3:5] non-map value is specified\n" +
				"   1 | k:\n   2 |   ? [a]: |\n>  3 |     x\n           ^\n   4 |     y\n   5 |   : c\n   6 | ",
		},
		"repeated key": {
			input: "k:\n  ? a\n  : b\n  ? a\n  : c\n",
			want: "[4:3] mapping key \"a\" already defined at [2:3]\n" +
				"   1 | k:\n   2 |   ? a\n   3 |   : b\n>  4 |   ? a\n         ^\n   5 |   : c\n   6 | ",
		},
		"key before a CRLF": {
			input: "k:\r\n  ? a\r\n  : |\r\n x\r\n",
			want: "[4:2] value is not allowed in this context\n" +
				"   1 | k:\r\n   2 |   ? a\r\n   3 |   : |\r\n>  4 |  x\n        ^\n",
		},
		"key below a key with an empty value": {
			input: "a: \nk:\n  ? b\n  : |\n x\n",
			want: "[5:2] value is not allowed in this context\n" +
				"   2 | k:\n   3 |   ? b\n   4 |   : |\n>  5 |  x\n        ^\n",
		},
		"key below deep keys with empty values": {
			input: "a:\n  b:\n    c:\n      d:\nk:\n  ? b\n  : c\n  ? b\n  : c\n",
			want: "[8:3] mapping key \"b\" already defined at [6:3]\n" +
				"   5 | k:\n   6 |   ? b\n   7 |   : c\n>  8 |   ? b\n         ^\n   9 |   : c\n  10 | ",
		},
		"key below a key with an empty value before a CRLF": {
			input: "a: \r\nk:\r\n  ? b\r\n  : |\r\n x\r\n",
			want: "[5:2] value is not allowed in this context\n" +
				"   2 | k:\r\n   3 |   ? b\r\n   4 |   : |\r\n>  5 |  x\n        ^\n",
		},
		"key below a key with an empty value after invalid UTF-8": {
			input: "x: \"\xff\"\na: \nk:\n  ? b\n  : |\n x\n",
			want: "[6:2] value is not allowed in this context\n" +
				"   3 | k:\n   4 |   ? b\n   5 |   : |\n>  6 |  x\n        ^\n",
		},
		"key at the start of the input": {
			input: "\n  ? a\n  : |\n x\n",
			want: "[4:2] value is not allowed in this context\n" +
				"   2 |   ? a\n   3 |   : |\n>  4 |  x\n        ^\n",
		},
		"key after invalid UTF-8": {
			input: "a: \"\xff\"\nk:\n  ? a\n  : |\n x\n",
			want: "[5:2] value is not allowed in this context\n" +
				"   2 | k:\n   3 |   ? a\n   4 |   : |\n>  5 |  x\n        ^\n",
		},
		"key below a line of blanks at the start of the input": {
			input: "    \n  ? a\n  : |\n x\n",
			want: "[4:2] value is not allowed in this context\n" +
				"   2 |   ? a\n   3 |   : |\n>  4 |  x\n        ^\n",
		},
		"key below a line of blanks": {
			input: "k:\n    \n  ? a\n  : |\n x\n",
			want: "[5:2] value is not allowed in this context\n" +
				"   3 |   ? a\n   4 |   : |\n>  5 |  x\n        ^\n",
		},
		"key below a line of blanks before a CRLF": {
			input: "k:\r\n    \r\n  ? a\r\n  : |\r\n x\r\n",
			want: "[5:2] value is not allowed in this context\n" +
				"   3 |   ? a\r\n   4 |   : |\r\n>  5 |  x\n        ^\n",
		},
		"key before a line break below a key with an empty value": {
			input: "a: \n  ?\n    a\n  : |\n x\n",
			want: "[5:2] value is not allowed in this context\n" +
				"   2 |   ?\n   3 |     a\n   4 |   : |\n>  5 |  x\n        ^\n",
		},
		"key below a document start with a trailing blank": {
			input: "--- \n-\n  ? b\n  : |\n x\n",
			want: "[5:2] value is not allowed in this context\n" +
				"   2 | -\n   3 |   ? b\n   4 |   : |\n>  5 |  x\n        ^\n",
		},
		"key below a quoted key with a blank before its colon": {
			input: "- \"a\" : b\n-\n  ? b\n  : |\n x\n",
			want: "[5:2] value is not allowed in this context\n" +
				"   2 | -\n   3 |   ? b\n   4 |   : |\n>  5 |  x\n        ^\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			require.Error(t, err)
			assert.Equal(t, tc.want, err.Error())

			_, err = parser.ParseBytes([]byte(tc.input), 0)
			if err != nil {
				assert.NotEqual(t, tc.want, err.Error())
			}
		})
	}
}

func TestParseBytes_ValueIndicatorIndentInErrorSnippet(t *testing.T) {
	t.Parallel()

	// Go-yaml's lexer leaves the blanks and the line breaks before a ":"
	// out of the Origin of the ":". The snippet of an error of ParseBytes
	// still shows a ":" that opens a line on that line, with the number of
	// that line. Go-yaml shows that ":" on the line above, and it numbers
	// each later line one too low.
	tcs := map[string]struct {
		input string
		// The text of the error.
		want string
		// Whether go-yaml gives the same text, because its tokens hold the
		// text before each ":".
		same bool
	}{
		"colon after a quoted explicit key": {
			input: "k:\n  ? \"a\"\n  : b\n  ? \"a\"\n  : c\n",
			want: "[4:3] mapping key \"a\" already defined at [2:3]\n" +
				"   1 | k:\n   2 |   ? \"a\"\n   3 |   : b\n>  4 |   ? \"a\"\n         ^\n   5 |   : c\n   6 | ",
		},
		"colon after an explicit key with only an anchor": {
			input: "k:\n  ? &x\n  : b\n  ? &y\n  : c\n",
			want: "[4:3] mapping key \"null\" already defined at [2:3]\n" +
				"   1 | k:\n   2 |   ? &x\n   3 |   : b\n>  4 |   ? &y\n         ^\n   5 |   : c\n   6 | ",
		},
		"colon after a key indicator on its line": {
			input: "? : - a\n  b: c\n",
			want: "[1:5] block sequence entries are not allowed in this context\n" +
				">  1 | ? : - a\n           ^\n   2 |   b: c\n   3 | ",
		},
		"blank before a colon": {
			input: "a: 1\n&b *a : 2\n",
			want: "[2:1] non-map value is specified\n" +
				"   1 | a: 1\n>  2 | &b *a : 2\n       ^\n",
		},
		"tab before a colon": {
			input: "a\t: 1\na\t: 2\n",
			want: "[2:1] mapping key \"a\" already defined at [1:1]\n" +
				"   1 | a\t: 1\n>  2 | a\t: 2\n       ^\n",
			same: true,
		},
		"tab at the end of an explicit key": {
			input: "? a\t\n: b\n? a\n: c\n",
			want: "[3:1] mapping key \"a\" already defined at [1:1]\n" +
				"   1 | ? a\t\n   2 | : b\n>  3 | ? a\n       ^\n   4 | : c\n   5 | ",
		},
		"tab at the end of an explicit key before an indented colon": {
			input: "? a\t\n  : b\n? a\n: c\n",
			want: "[2:3] value is not allowed in this context\n" +
				"   1 | ? a\t\n>  2 |   : b\n         ^\n   3 | ? a\n   4 | : c\n   5 | ",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			require.Error(t, err)
			assert.Equal(t, tc.want, err.Error())

			_, err = parser.ParseBytes([]byte(tc.input), 0)
			if tc.same {
				require.Error(t, err)
				assert.Equal(t, tc.want, err.Error())
			} else if err != nil {
				assert.NotEqual(t, tc.want, err.Error())
			}
		})
	}
}

// nodeOffsets lists the offset of the token of each node of f that nodesOf
// lists.
func nodeOffsets(f *ast.File) []int {
	v := &offsetLister{}
	for _, doc := range f.Docs {
		ast.Walk(v, doc)
	}

	return v.offsets
}

// offsetLister is an [ast.Visitor] that lists the offset of the token of
// each node it visits other than comments.
type offsetLister struct {
	offsets []int
}

// Visit lists the offset of the token of n unless n is a comment.
func (v *offsetLister) Visit(n ast.Node) ast.Visitor {
	if n.Type() == ast.CommentType || n.Type() == ast.CommentGroupType {
		return v
	}

	v.offsets = append(v.offsets, n.GetToken().Position.Offset)

	return v
}

func TestParseBytes_TagLineBreakOnce(t *testing.T) {
	t.Parallel()

	// Go-yaml's lexer writes the line break that ends a tag into the
	// Origin of the tag and again at the start of the Origin of the token
	// after it. The tokens of ParseBytes hold that line break once, so
	// their Origins join to the input. Go-yaml's Origins join to one more
	// line after each such tag, and they leave out the line break at the
	// end of the input. The parser adds the token " null" for the empty
	// value of a key.
	tcs := map[string]struct {
		input string
		// The Origins of the tokens, joined.
		want string
		// The Origins of go-yaml's tokens, joined.
		stock string
	}{
		"tag above a scalar": {
			input: "v:\n  k: !!str\n    a\n",
			want:  "v:\n  k: !!str\n    a\n",
			stock: "v:\n  k: !!str\n\n    a",
		},
		"tag above a scalar in a sequence": {
			input: "v:\n  - !!str\n    a\n",
			want:  "v:\n  - !!str\n    a\n",
			stock: "v:\n  - !!str\n\n    a",
		},
		"tag above a block mapping": {
			input: "v: !!map\n  a: 1\n",
			want:  "v: !!map\n  a: 1\n",
			stock: "v: !!map\n\n  a: 1",
		},
		"tag above a block sequence": {
			input: "v: !!seq\n  - a\n",
			want:  "v: !!seq\n  - a\n",
			stock: "v: !!seq\n\n  - a",
		},
		"tag above an empty line": {
			input: "v: !!str\n\n  a\n",
			want:  "v: !!str\n\n  a\n",
			stock: "v: !!str\n\n\n  a",
		},
		"tag of an empty value": {
			input: "v: !t\nw: 1\n",
			want:  "v: !t\nw: 1\n",
			stock: "v: !t\n\nw: 1",
		},
		"tag before a CRLF": {
			input: "v: !!str\r\n  a\r\n",
			want:  "v: !!str\r\n  a\r\n",
			stock: "v: !!str\r\r\n  a\r",
		},
		"tag before a CR": {
			input: "v: !!str\r  a\r",
			want:  "v: !!str\r  a\r",
			stock: "v: !!str\r\r  a",
		},
		"tag before a key indicator": {
			input: "v: !!set\n  ? a\n",
			want:  "v: !!set\n  ? a\n null",
			stock: "v: !!set\n? a null",
		},
		"tag at the end of the input": {
			input: "- !t\n",
			want:  "- !t\n",
			stock: "- !t\n",
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		for modeName, mode := range modes {
			t.Run(name+" "+modeName, func(t *testing.T) {
				t.Parallel()

				f, err := yamlparse.ParseBytes([]byte(tc.input), mode)
				require.NoError(t, err)
				assert.Equal(t, tc.want, joinedOrigins(f))

				f, err = parser.ParseBytes([]byte(tc.input), parser.Mode(mode))
				require.NoError(t, err)
				assert.Equal(t, tc.stock, joinedOrigins(f))
			})
		}
	}
}

// joinedOrigins joins the Origins of the tokens of the first document of
// f, from the first token to the last.
func joinedOrigins(f *ast.File) string {
	tk := f.Docs[0].Body.GetToken()
	for tk.Prev != nil {
		tk = tk.Prev
	}

	var sb strings.Builder

	for ; tk != nil; tk = tk.Next {
		sb.WriteString(tk.Origin)
	}

	return sb.String()
}

func TestParseBytes_TagLineBreakInErrorSnippet(t *testing.T) {
	t.Parallel()

	// Go-yaml's lexer writes the line break that ends a tag into the
	// Origin of the tag and into the Origin of the token after it. The
	// snippet of an error counts the line breaks of the Origins to number
	// its lines. The snippet of an error of ParseBytes shows each line
	// below such a tag with its own number. Go-yaml shows an empty line
	// below the tag, and it numbers each later line one too high.
	tcs := map[string]struct {
		input string
		// The text of the error.
		want string
	}{
		"repeated key below a tag": {
			input: "a: !t\n  b\na: 1\n",
			want: "[3:1] mapping key \"a\" already defined at [1:1]\n" +
				"   1 | a: !t\n   2 |   b\n>  3 | a: 1\n       ^\n",
		},
		"block mapping below a tag": {
			input: "a: !t\n  b: c\n  d\n",
			want: "[3:3] non-map value is specified\n" +
				"   1 | a: !t\n   2 |   b: c\n>  3 |   d\n         ^\n",
		},
		"block sequence below a tag": {
			input: "a: !t\n  - b\n  c\n",
			want: "[3:3] value is not allowed in this context\n" +
				"   1 | a: !t\n   2 |   - b\n>  3 |   c\n         ^\n",
		},
		"sequence entry below a tag": {
			input: "- !t\n  a\n- b: c\n  d\n",
			want: "[4:3] non-map value is specified\n" +
				"   1 | - !t\n   2 |   a\n   3 | - b: c\n>  4 |   d\n         ^\n",
		},
		"tag before a CRLF": {
			input: "a: !t\r\n  b: c\r\n  d\r\n",
			want: "[3:3] non-map value is specified\n" +
				"   1 | a: !t\r\n   2 |   b: c\r\n>  3 |   d\n         ^\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			require.Error(t, err)
			assert.Equal(t, tc.want, err.Error())

			_, err = parser.ParseBytes([]byte(tc.input), 0)
			require.Error(t, err)
			assert.NotEqual(t, tc.want, err.Error())
		})
	}
}

func TestParseBytes_CommentCRLF(t *testing.T) {
	t.Parallel()

	// Go-yaml's lexer ends a comment at its "\r". For a comment that a
	// CRLF ends, it then reads the "\n" as a line break of its own. It
	// writes that "\n" at the start of the Origin of the next token. So it
	// places each later token one line too low. The tokens of ParseBytes
	// hold the CRLF in the comment, and they number each line as the input
	// does. A comment that a "\r" alone ends keeps the reading of go-yaml.
	tcs := map[string]struct {
		input string
		// The line of each token, in order.
		lines []int
		// The Origins of the tokens, joined.
		want string
		// The line of each of go-yaml's tokens, in order.
		stock []int
	}{
		"comment after a key": {
			input: "a: # c\r\nb: 1\r\n",
			lines: []int{1, 1, 1, 2, 2, 2},
			want:  "a: # c\r\nb: 1\r\n",
			stock: []int{1, 1, 1, 3, 3, 3},
		},
		"comment after a value": {
			input: "a: 1 # c\r\nb: 1\r\n",
			lines: []int{1, 1, 1, 1, 2, 2, 2},
			want:  "a: 1 # c\r\nb: 1\r\n",
			stock: []int{1, 1, 1, 1, 3, 3, 3},
		},
		"comment lines": {
			input: "# c\r\n# d\r\nb: 1\r\nc: 2\r\n",
			lines: []int{1, 2, 3, 3, 3, 4, 4, 4},
			want:  "# c\r\n# d\r\nb: 1\r\nc: 2\r\n",
			stock: []int{1, 3, 5, 5, 5, 6, 6, 6},
		},
		"comment above an empty line": {
			input: "# c\r\n\r\nb: 1\r\n",
			lines: []int{1, 3, 3, 3},
			want:  "# c\r\n\r\nb: 1\r\n",
			stock: []int{1, 4, 4, 4},
		},
		"indented comment line": {
			input: "a:\r\n  # c\r\n  b: 1\r\n",
			lines: []int{1, 1, 2, 3, 3, 3},
			want:  "a:\r\n  # c\r\n  b: 1\r\n",
			stock: []int{1, 1, 2, 4, 4, 4},
		},
		"comment after a sequence entry": {
			input: "- # c\r\n  - x\r\n",
			lines: []int{1, 1, 2, 2},
			want:  "- # c\r\n  - x\r\n",
			stock: []int{1, 1, 3, 3},
		},
		"comment in a flow mapping": {
			input: "{a: 1, # c\r\n b: 2}",
			lines: []int{1, 1, 1, 1, 1, 1, 2, 2, 2, 2},
			want:  "{a: 1, # c\r\n b: 2}",
			stock: []int{1, 1, 1, 1, 1, 1, 3, 3, 3, 3},
		},
		"comment above a key indicator": {
			input: "# c\r\n? a\r\n: b\r\n",
			lines: []int{1, 2, 2, 3, 3},
			want:  "# c\r\n? a\r\n: b\r\n",
			stock: []int{1, 3, 3, 4, 4},
		},
		"comment above a document header": {
			input: "a: 1\r\n# c\r\n---\r\nb: 1\r\n",
			lines: []int{1, 1, 1, 2, 3, 4, 4, 4},
			want:  "a: 1\r\n# c\r\n---\r\nb: 1\r\n",
			stock: []int{1, 1, 1, 2, 4, 5, 5, 5},
		},
		"comment at the end of the input": {
			input: "a: 1 # c\r\n",
			lines: []int{1, 1, 1, 1},
			want:  "a: 1 # c\r\n",
			stock: []int{1, 1, 1, 1},
		},
		"comment that a CR ends": {
			input: "a: # c\rb: 1\r",
			lines: []int{1, 1, 1, 2, 2, 2},
			want:  "a: # c\rb: 1\r",
			stock: []int{1, 1, 1, 2, 2, 2},
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		for modeName, mode := range modes {
			t.Run(name+" "+modeName, func(t *testing.T) {
				t.Parallel()

				f, err := yamlparse.ParseBytes([]byte(tc.input), mode)
				require.NoError(t, err)
				assert.Equal(t, tc.lines, tokenLines(f))
				assert.Equal(t, tc.want, joinedOrigins(f))

				f, err = parser.ParseBytes([]byte(tc.input), parser.Mode(mode))
				require.NoError(t, err)
				assert.Equal(t, tc.stock, tokenLines(f))

				// The scanner of internal/yamlscan numbers the lines of
				// the input as ParseBytes does.
				f, err = yamlparse.Parse(yamlscan.Tokenize(tc.input), mode)
				require.NoError(t, err)
				assert.Equal(t, tc.lines, tokenLines(f))
			})
		}
	}
}

// tokenLines returns the line of each token of the first document of f,
// from the first token to the last.
func tokenLines(f *ast.File) []int {
	tk := f.Docs[0].Body.GetToken()
	for tk.Prev != nil {
		tk = tk.Prev
	}

	var lines []int

	for ; tk != nil; tk = tk.Next {
		lines = append(lines, tk.Position.Line)
	}

	return lines
}

func TestParseBytes_CommentCRLFInErrorSnippet(t *testing.T) {
	t.Parallel()

	// Go-yaml's lexer counts the CRLF that ends a comment as two line
	// breaks. So go-yaml's position of an error after such a comment names
	// the line below the line of the error. ParseBytes counts that CRLF
	// once.
	tcs := map[string]struct {
		input string
		// The text of the error.
		want string
	}{
		"repeated key below a comment": {
			input: "a: 1 # c\r\na: 2\r\n",
			want: "[2:1] mapping key \"a\" already defined at [1:1]\n" +
				"   1 | a: 1 # c\r\n>  2 | a: 2\n       ^\n",
		},
		"value below a comment line": {
			input: "a:\r\n  # c\r\n  b: c\r\n  d\r\n",
			want: "[4:3] non-map value is specified\n" +
				"   1 | a:\r\n   2 |   # c\r\n   3 |   b: c\r\n>  4 |   d\n         ^\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			require.Error(t, err)
			assert.Equal(t, tc.want, err.Error())

			// ParseBytes gives the LF form of the input an error at the
			// same position, with the same message.
			_, err = yamlparse.ParseBytes([]byte(strings.ReplaceAll(tc.input, "\r\n", "\n")), 0)
			require.Error(t, err)
			assert.Equal(t,
				strings.SplitN(tc.want, "\n", 2)[0],
				strings.SplitN(err.Error(), "\n", 2)[0],
			)

			_, err = parser.ParseBytes([]byte(tc.input), 0)
			require.Error(t, err)
			assert.NotEqual(t, tc.want, err.Error())
		})
	}
}

func TestParseBytes_KeyIndicatorBelowCommentCRLF(t *testing.T) {
	t.Parallel()

	// ParseBytes reads a "?" before a line break as a key indicator. A
	// comment that a CRLF ends above the "?" does not move the "?" to the
	// line below, so ParseBytes reads the "?" as it reads it without the
	// comment.
	f, err := yamlparse.ParseBytes([]byte("# c\r\nv:\r\n  ?\r\n    a: 1\r\n"), 0)
	require.NoError(t, err)

	g, err := yamlparse.ParseBytes([]byte("v:\r\n  ?\r\n    a: 1\r\n"), 0)
	require.NoError(t, err)

	assert.Equal(t, g.String(), f.String())
}

func TestParseBytes_QuoteCRLF(t *testing.T) {
	t.Parallel()

	// In a quoted scalar, go-yaml's lexer counts a line for the "\r" and
	// one more for the "\n" of each CRLF. So it places each later token
	// one line too low for each such CRLF. The tokens of ParseBytes count
	// each CRLF in a quoted scalar once, as a CRLF that a "\\" escapes in
	// a double-quoted scalar.
	tcs := map[string]struct {
		input string
		// The line of each token, in order.
		want []int
		// The line of each of go-yaml's tokens, in order.
		stock []int
	}{
		"single-quoted value": {
			input: "a: 'a\r\n  b'\r\nz: 1\r\n",
			want:  []int{1, 1, 1, 3, 3, 3},
			stock: []int{1, 1, 1, 4, 4, 4},
		},
		"double-quoted value": {
			input: "a: \"a\r\n  b\"\r\nz: 1\r\n",
			want:  []int{1, 1, 1, 3, 3, 3},
			stock: []int{1, 1, 1, 4, 4, 4},
		},
		"empty line in a quoted value": {
			input: "a: 'a\r\n\r\n  b'\r\nz: 1\r\n",
			want:  []int{1, 1, 1, 4, 4, 4},
			stock: []int{1, 1, 1, 6, 6, 6},
		},
		"quoted value below its key": {
			input: "a:\r\n  'a\r\n  b'\r\nz: 1\r\n",
			want:  []int{1, 1, 2, 4, 4, 4},
			stock: []int{1, 1, 2, 5, 5, 5},
		},
		"escaped CRLF": {
			input: "a: \"a\\\r\n  b\"\r\nz: 1\r\n",
			want:  []int{1, 1, 1, 3, 3, 3},
			stock: []int{1, 1, 1, 3, 3, 3},
		},
		"escaped backslash before a CRLF": {
			input: "a: \"a\\\\\r\n  b\"\r\nz: 1\r\n",
			want:  []int{1, 1, 1, 3, 3, 3},
			stock: []int{1, 1, 1, 4, 4, 4},
		},
		"escaped quote before a CRLF": {
			input: "a: \"a\\\"\r\n  b\"\r\nz: 1\r\n",
			want:  []int{1, 1, 1, 3, 3, 3},
			stock: []int{1, 1, 1, 4, 4, 4},
		},
		"hex escape before a CRLF": {
			input: "a: \"\\x41\r\n  b\"\r\nz: 1\r\n",
			want:  []int{1, 1, 1, 3, 3, 3},
			stock: []int{1, 1, 1, 4, 4, 4},
		},
		"hex escape before an escaped CRLF": {
			input: "a: \"\\x41\\\r\n  b\"\r\nz: 1\r\n",
			want:  []int{1, 1, 1, 3, 3, 3},
			stock: []int{1, 1, 1, 3, 3, 3},
		},
		"unicode escape before an escaped CRLF": {
			input: "a: \"\\u0041\\\r\n  b\"\r\nz: 1\r\n",
			want:  []int{1, 1, 1, 3, 3, 3},
			stock: []int{1, 1, 1, 3, 3, 3},
		},
		"hex escape that takes a backslash before an escaped CRLF": {
			input: "a: \"\\x5\\\\\r\n  y\"\r\nz: 1\r\n",
			want:  []int{1, 1, 1, 3, 3, 3},
			stock: []int{1, 1, 1, 3, 3, 3},
		},
		"hex escape that takes a backslash before a CRLF": {
			input: "a: \"\\x5\\\r\n  y\"\r\nz: 1\r\n",
			want:  []int{1, 1, 1, 3, 3, 3},
			stock: []int{1, 1, 1, 4, 4, 4},
		},
		"tab and blanks above a hex escape that takes a backslash": {
			input: "a: \"t\t  \r\n  \\x5\\\r\n  y\"\r\nz: 1\r\n",
			want:  []int{1, 1, 1, 4, 4, 4},
			stock: []int{1, 1, 1, 6, 6, 6},
		},
		"unicode escape that takes a backslash before an escaped CRLF": {
			input: "a: \"\\u004\\\\\r\n  y\"\r\nz: 1\r\n",
			want:  []int{1, 1, 1, 3, 3, 3},
			stock: []int{1, 1, 1, 3, 3, 3},
		},
		"long unicode escape before a CRLF": {
			input: "a: \"\\U00000041\r\n  b\"\r\nz: 1\r\n",
			want:  []int{1, 1, 1, 3, 3, 3},
			stock: []int{1, 1, 1, 4, 4, 4},
		},
		"comment after a hex escape and an escaped CRLF": {
			input: "a: \"\\x41\\\r\n  b\" # c\r\n? z\r\n: 1\r\n",
			want:  []int{1, 1, 1, 2, 3, 3, 4, 4},
			stock: []int{1, 1, 1, 2, 4, 4, 5, 5},
		},
		"comment after a quoted value": {
			input: "a: 'a\r\n  b' # c\r\nz: 1\r\n",
			want:  []int{1, 1, 1, 2, 3, 3, 3},
			stock: []int{1, 1, 1, 3, 5, 5, 5},
		},
		"comment above a key indicator": {
			input: "a: 'a\r\n  b' # c\r\n? z\r\n: 1\r\n",
			want:  []int{1, 1, 1, 2, 3, 3, 4, 4},
			stock: []int{1, 1, 1, 3, 5, 5, 6, 6},
		},
		"quoted key in a flow mapping": {
			input: "{'a\r\n b': 1,\r\n c: 2}\r\n",
			want:  []int{1, 1, 2, 2, 2, 3, 3, 3, 3},
			stock: []int{1, 1, 3, 3, 3, 4, 4, 4, 4},
		},
		"quoted value that a LF breaks": {
			input: "a: 'a\n  b'\r\nz: 1\r\n",
			want:  []int{1, 1, 1, 3, 3, 3},
			stock: []int{1, 1, 1, 3, 3, 3},
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		for modeName, mode := range modes {
			t.Run(name+" "+modeName, func(t *testing.T) {
				t.Parallel()

				f, err := yamlparse.ParseBytes([]byte(tc.input), mode)
				require.NoError(t, err)
				assert.Equal(t, tc.want, tokenLines(f))

				f, err = parser.ParseBytes([]byte(tc.input), parser.Mode(mode))
				require.NoError(t, err)
				assert.Equal(t, tc.stock, tokenLines(f))

				// The scanner of internal/yamlscan numbers the lines of
				// the input as ParseBytes does.
				f, err = yamlparse.Parse(yamlscan.Tokenize(tc.input), mode)
				require.NoError(t, err)
				assert.Equal(t, tc.want, tokenLines(f))
			})
		}
	}
}

func TestParseBytes_QuoteCRLFInErrorSnippet(t *testing.T) {
	t.Parallel()

	// Go-yaml's lexer counts a CRLF in a quoted scalar as two line breaks.
	// So go-yaml's position of an error after such a scalar names a line
	// below the line of the error. ParseBytes counts that CRLF once.
	tcs := map[string]struct {
		input string
		// The text of the error.
		want string
	}{
		"repeated key below a quoted value": {
			input: "a: 'x\r\n  y'\r\na: 2\r\n",
			want: "[3:1] mapping key \"a\" already defined at [1:1]\n" +
				"   1 | a: 'x\r\n   2 |   y'\r\n>  3 | a: 2\n       ^\n",
		},
		"value below a quoted value": {
			input: "a: \"x\r\n  y\"\r\nb:\r\n  c: 1\r\n  d\r\n",
			want: "[5:3] non-map value is specified\n" +
				"   3 | b:\r\n   4 |   c: 1\r\n>  5 |   d\n         ^\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			require.Error(t, err)
			assert.Equal(t, tc.want, err.Error())

			// ParseBytes gives the LF form of the input an error at the
			// same position, with the same message.
			_, err = yamlparse.ParseBytes([]byte(strings.ReplaceAll(tc.input, "\r\n", "\n")), 0)
			require.Error(t, err)
			assert.Equal(t,
				strings.SplitN(tc.want, "\n", 2)[0],
				strings.SplitN(err.Error(), "\n", 2)[0],
			)

			_, err = parser.ParseBytes([]byte(tc.input), 0)
			require.Error(t, err)
			assert.NotEqual(t, tc.want, err.Error())
		})
	}
}

func TestParseBytes_QuoteCRLFAfterHexEscapeInError(t *testing.T) {
	t.Parallel()

	// Go-yaml's lexer leaves the "x41" of a "\\x41" escape out of the
	// Origin of a double-quoted scalar. So the Origin of the scalar below
	// holds "\\\\\r\n" as for an escaped "\\" before a CRLF. ParseBytes
	// reads the escaped CRLF in the input, and it counts that CRLF once,
	// as the lexer does.
	input := "a: \"\\x41\\\r\n  b\"\r\nz: 1\r\nz: 2\r\n"
	want := "[4:1] mapping key \"z\" already defined at [3:1]"

	_, err := yamlparse.ParseBytes([]byte(input), 0)
	require.Error(t, err)
	assert.Equal(t, want, strings.SplitN(err.Error(), "\n", 2)[0])

	_, err = yamlparse.ParseBytes([]byte(strings.ReplaceAll(input, "\r\n", "\n")), 0)
	require.Error(t, err)
	assert.Equal(t, want, strings.SplitN(err.Error(), "\n", 2)[0])

	_, err = parser.ParseBytes([]byte(input), 0)
	require.Error(t, err)
	assert.Equal(t, want, strings.SplitN(err.Error(), "\n", 2)[0])
}

func TestParseBytes_EscapedCRLFTokenColumns(t *testing.T) {
	t.Parallel()

	// Go-yaml's lexer numbers the column of each token after a CRLF that a
	// "\\" escapes, on the line of that CRLF, two too high. The tokens of
	// ParseBytes number those columns as the scanner of internal/yamlscan
	// numbers them.
	tcs := map[string]struct {
		input string
		// The column of each token, in order.
		want []int
		// The column of each of go-yaml's tokens, in order.
		stock []int
	}{
		"flow mapping": {
			input: "{a: \"\\\r\nb\", c: 1}\r\n",
			want:  []int{1, 2, 3, 5, 3, 5, 6, 8, 9},
			stock: []int{1, 2, 3, 5, 5, 7, 8, 10, 11},
		},
		"comment after the scalar": {
			input: "a: \"x\\\r\n  y\" # c\r\nz: 1\r\n",
			want:  []int{1, 2, 4, 6, 1, 2, 4},
			stock: []int{1, 2, 4, 8, 1, 2, 4},
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		for modeName, mode := range modes {
			t.Run(name+" "+modeName, func(t *testing.T) {
				t.Parallel()

				f, err := yamlparse.ParseBytes([]byte(tc.input), mode)
				require.NoError(t, err)
				assert.Equal(t, tc.want, tokenColumns(f))

				f, err = parser.ParseBytes([]byte(tc.input), parser.Mode(mode))
				require.NoError(t, err)
				assert.Equal(t, tc.stock, tokenColumns(f))

				f, err = yamlparse.Parse(yamlscan.Tokenize(tc.input), mode)
				require.NoError(t, err)
				assert.Equal(t, tc.want, tokenColumns(f))
			})
		}
	}
}

func TestParseBytes_KeyIndicatorBelowQuoteCRLF(t *testing.T) {
	t.Parallel()

	// ParseBytes reads a "?" before a line break as a key indicator. A
	// CRLF in a quoted scalar above the "?" does not move the "?" to the
	// line below, so ParseBytes reads the "?" as it reads it below a
	// quoted scalar on one line.
	tcs := map[string]struct {
		input string
	}{
		"CRLF": {
			input: "a: 'x\r\n  y'\r\nv:\r\n  ?\r\n    a: 1\r\n",
		},
		"escaped CRLF after a hex escape": {
			input: "a: \"\\x41\\\r\n  y\"\r\nv:\r\n  ?\r\n    a: 1\r\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			require.NoError(t, err)

			body, ok := f.Docs[0].Body.(*ast.MappingNode)
			require.True(t, ok)
			require.Len(t, body.Values, 2)

			v, ok := body.Values[1].Value.(*ast.MappingNode)
			require.True(t, ok)
			require.Len(t, v.Values, 1)

			key, ok := v.Values[0].Key.(*ast.MappingKeyNode)
			require.True(t, ok)
			assert.Equal(t, "a: 1", strings.TrimSpace(key.Value.String()))
		})
	}
}

func TestParseBytes_QuoteTabSkippedBreak(t *testing.T) {
	t.Parallel()

	// For each tab in a double-quoted scalar that some rune other than a
	// blank follows on its line, go-yaml's lexer skips a rune after the
	// closing quote. When it skips a line break that blank lines follow,
	// it places each later token one line too high. The tokens of
	// ParseBytes count that line break in each case of the table.
	tcs := map[string]struct {
		input string
		// The line of each token, in order.
		want []int
		// The line of each of go-yaml's tokens, in order.
		stock []int
	}{
		"blank lines": {
			input: "a: \"t\tb\"\n  \n  \nc: 1\n",
			want:  []int{1, 1, 1, 4, 4, 4},
			stock: []int{1, 1, 1, 3, 3, 3},
		},
		"empty line": {
			input: "a: \"t\tb\"\n\nc: 1\n",
			want:  []int{1, 1, 1, 3, 3, 3},
			stock: []int{1, 1, 1, 2, 2, 2},
		},
		"blank line with a tab": {
			input: "a: \"t\tb\"\n \t\nb: 1\n",
			want:  []int{1, 1, 1, 3, 3, 3},
			stock: []int{1, 1, 1, 2, 2, 2},
		},
		"comment below blank lines": {
			input: "a: \"t\tb\"\n  \n  \n# c\nd: 1\n",
			want:  []int{1, 1, 1, 4, 5, 5, 5},
			stock: []int{1, 1, 1, 3, 4, 4, 4},
		},
		"two tabs": {
			input: "a: \"t\tb\tc\"\n\n\nc: 1\n",
			want:  []int{1, 1, 1, 4, 4, 4},
			stock: []int{1, 1, 1, 2, 2, 2},
		},
		"tab on a later line of the scalar": {
			input: "a: \"x\n  t\tb\"\n\nc: 1\n",
			want:  []int{1, 1, 1, 4, 4, 4},
			stock: []int{1, 1, 1, 3, 3, 3},
		},
		"key indicator below an empty line": {
			input: "x:\n  a: \"t\tb\"\n\n  ? b\n  : c\n",
			want:  []int{1, 1, 2, 2, 2, 4, 4, 5, 5},
			stock: []int{1, 1, 2, 2, 2, 3, 3, 4, 4},
		},
		"sequence entry": {
			input: "- \"t\tb\"\n\n- c\n",
			want:  []int{1, 1, 3, 3},
			stock: []int{1, 1, 2, 2},
		},
		"flow sequence": {
			input: "[\"t\tb\"\n\n]\n",
			want:  []int{1, 1, 3},
			stock: []int{1, 1, 2},
		},
		"same scalar twice in a flow sequence": {
			input: "k: [\"t\tb\" , \"t\tb\"\n\n ]\nz: 1\n",
			want:  []int{1, 1, 1, 1, 1, 1, 3, 4, 4, 4},
			stock: []int{1, 1, 1, 1, 1, 1, 2, 3, 3, 3},
		},
		"single-quoted key with the same text": {
			input: "'\"t\tb\"': \"t\tb\"\n\nz: 1\n",
			want:  []int{1, 1, 1, 3, 3, 3},
			stock: []int{1, 1, 1, 2, 2, 2},
		},
		"plain key with the same text": {
			input: "a\"t\tb\": \"t\tb\"\n\nz: 1\n",
			want:  []int{1, 1, 1, 3, 3, 3},
			stock: []int{1, 1, 1, 2, 2, 2},
		},
		"single-quoted scalar with the same text in a flow sequence": {
			input: "k: ['\"t\tb\"', \"t\tb\"\n\n ]\nz: 1\n",
			want:  []int{1, 1, 1, 1, 1, 1, 3, 4, 4, 4},
			stock: []int{1, 1, 1, 1, 1, 1, 2, 3, 3, 3},
		},
		"tag before the scalar": {
			input: "a: !!str \"t\tb\"\n\nc: 1\n",
			want:  []int{1, 1, 1, 1, 3, 3, 3},
			stock: []int{1, 1, 1, 1, 2, 2, 2},
		},
		"tags before the scalars with the same text in a flow sequence": {
			input: "k: [!t '\"t\tb\"', !t \"t\tb\"\n\n ]\nz: 1\n",
			want:  []int{1, 1, 1, 1, 1, 1, 1, 1, 3, 4, 4, 4},
			stock: []int{1, 1, 1, 1, 1, 1, 1, 1, 2, 3, 3, 3},
		},
		"CR": {
			input: "a: \"t\tb\"\r\rc: 1\r",
			want:  []int{1, 1, 1, 3, 3, 3},
			stock: []int{1, 1, 1, 2, 2, 2},
		},
		"CRLF": {
			// The lexer skips the "\r" and reads the "\n".
			input: "a: \"t\tb\"\r\n\r\nc: 1\r\n",
			want:  []int{1, 1, 1, 3, 3, 3},
			stock: []int{1, 1, 1, 3, 3, 3},
		},
		"CRLF after two tabs": {
			input: "a: \"t\tb\tc\"\r\n\r\nc: 1\r\n",
			want:  []int{1, 1, 1, 3, 3, 3},
			stock: []int{1, 1, 1, 2, 2, 2},
		},
		"CRLF in the scalar": {
			input: "a: \"x\r\n  t\tb\tc\"\r\n\r\nc: 1\r\n",
			want:  []int{1, 1, 1, 4, 4, 4},
			stock: []int{1, 1, 1, 4, 4, 4},
		},
		// The lexer numbers the column of the second scalar too high after
		// the escaped CR. The line pass lowers that column before it looks
		// for the scalar in the input.
		"after an escaped CRLF on the line": {
			input: "k: [\"a\\\r\n  b\", \"t\tb\tc\"\r\n\r\n ]\r\nz: 1\r\n",
			want:  []int{1, 1, 1, 1, 2, 2, 4, 5, 5, 5},
			stock: []int{1, 1, 1, 1, 2, 2, 3, 4, 4, 4},
		},
		"after an escaped CR on the line": {
			input: "k: [\"a\\\r  b\", \"t\tb\"\r\r ]\rz: 1\r",
			want:  []int{1, 1, 1, 1, 2, 2, 4, 5, 5, 5},
			stock: []int{1, 1, 1, 1, 2, 2, 3, 4, 4, 4},
		},
		"after two escaped CRLFs": {
			input: "k: [\"a\\\r\n  b\\\r\n  c\", \"t\tb\tc\"\r\n\r\n ]\r\nz: 1\r\n",
			want:  []int{1, 1, 1, 1, 3, 3, 5, 6, 6, 6},
			stock: []int{1, 1, 1, 1, 3, 3, 4, 5, 5, 5},
		},
		"after an escaped CRLF and a scalar with a tab": {
			input: "k: [\"a\\\r\n  b\", \"x\t\", \"t\tb\tc\"\r\n\r\n ]\r\nz: 1\r\n",
			want:  []int{1, 1, 1, 1, 2, 2, 2, 2, 4, 5, 5, 5},
			stock: []int{1, 1, 1, 1, 2, 2, 2, 2, 3, 4, 4, 4},
		},
		"tab before the closing quote": {
			input: "a: \"t\t\"\n\nc: 1\n",
			want:  []int{1, 1, 1, 3, 3, 3},
			stock: []int{1, 1, 1, 3, 3, 3},
		},
		"blank after the closing quote": {
			input: "a: \"t\tb\" \n\nc: 1\n",
			want:  []int{1, 1, 1, 3, 3, 3},
			stock: []int{1, 1, 1, 3, 3, 3},
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		for modeName, mode := range modes {
			t.Run(name+" "+modeName, func(t *testing.T) {
				t.Parallel()

				f, err := yamlparse.ParseBytes([]byte(tc.input), mode)
				require.NoError(t, err)
				assert.Equal(t, tc.want, tokenLines(f))

				f, err = parser.ParseBytes([]byte(tc.input), parser.Mode(mode))
				require.NoError(t, err)
				assert.Equal(t, tc.stock, tokenLines(f))

				// The scanner of internal/yamlscan numbers the lines of
				// the input as ParseBytes does.
				f, err = yamlparse.Parse(yamlscan.Tokenize(tc.input), mode)
				require.NoError(t, err)
				assert.Equal(t, tc.want, tokenLines(f))
			})
		}
	}
}

func TestParseBytes_QuoteTabSkippedBreakInErrorSnippet(t *testing.T) {
	t.Parallel()

	// Go-yaml's lexer can skip the line break after a double-quoted scalar
	// with a tab. So go-yaml's position of an error below blank lines
	// after such a scalar names the line above the line of the error. Its
	// snippet leaves out one of the blank lines. ParseBytes counts that
	// line break, and the snippet shows each line of the input.
	tcs := map[string]struct {
		input string
		// The text of the error.
		want string
	}{
		"repeated key below an empty line": {
			input: "a: \"x\tz\"\n\na: 2\n",
			want: "[3:1] mapping key \"a\" already defined at [1:1]\n" +
				"   1 | a: \"x\tz\"\n   2 | \n>  3 | a: 2\n       ^\n",
		},
		"value below a blank line": {
			input: "a: \"x\tz\"\n  \nb:\n  c: 1\n  d\n",
			want: "[5:3] non-map value is specified\n" +
				"   3 | b:\n   4 |   c: 1\n>  5 |   d\n         ^\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			require.Error(t, err)
			assert.Equal(t, tc.want, err.Error())

			// ParseBytes gives the CRLF form of the input an error at the
			// same position, with the same message.
			_, err = yamlparse.ParseBytes([]byte(strings.ReplaceAll(tc.input, "\n", "\r\n")), 0)
			require.Error(t, err)
			assert.Equal(t,
				strings.SplitN(tc.want, "\n", 2)[0],
				strings.SplitN(err.Error(), "\n", 2)[0],
			)

			_, err = parser.ParseBytes([]byte(tc.input), 0)
			require.Error(t, err)
			assert.NotEqual(t, tc.want, err.Error())
		})
	}
}

func TestParseBytes_QuoteTabSkippedRunes(t *testing.T) {
	t.Parallel()

	// For each tab in a double-quoted scalar that some rune other than a
	// blank follows on its line, go-yaml's lexer skips a rune after the
	// closing quote without reading it. So go-yaml loses a ",", a ":", a
	// "]", or a line break after the scalar, and it refuses each input of
	// the table. ParseBytes reads the skipped runes, as the scanner of
	// internal/yamlscan does.
	tcs := map[string]struct {
		input string
		// The parsed input.
		want string
		// The error of go-yaml.
		stock string
	}{
		"entry of a flow sequence": {
			input: "[\"a\tb\", \"c\"]\n",
			want:  "[\"a\\tb\", \"c\"]\n",
			stock: "[1:9] ',' or ']' must be specified",
		},
		"key of a flow mapping": {
			input: "{\"a\tb\": 1, c: 2}\n",
			want:  "{\"a\\tb\": 1, c: 2}\n",
			stock: "[1:2] could not find flow map content",
		},
		"value of a block mapping": {
			input: "a: \"x\ty\"\nb: 1\n",
			want:  "a: \"x\\ty\"\nb: 1\n",
			stock: "[1:10] value is not allowed in this context. map key-value is pre-defined",
		},
		"key of a block mapping": {
			input: "\"t\tb\": 1\n",
			want:  "\"t\\tb\": 1\n",
			stock: "[1:8] value is not allowed in this context",
		},
		"last entry of a flow sequence": {
			input: "[\"t\tb\"]",
			want:  "[\"t\\tb\"]\n",
			stock: "[1:1] sequence end token ']' not found",
		},
		"two tabs": {
			input: "[\"t\tb\tc\", d]\n",
			want:  "[\"t\\tb\\tc\", d]\n",
			stock: "[1:11] ',' or ']' must be specified",
		},
		"CRLF after two tabs": {
			input: "a: \"t\tb\tc\"\r\nd: 2\r\n",
			want:  "a: \"t\\tb\\tc\"\nd: 2\n",
			stock: "[1:13] value is not allowed in this context. map key-value is pre-defined",
		},
		"value on each line": {
			input: "a: \"t\tb\"\nc: \"t\tb\"\nd: \"t\tb\"\ne: 1\n",
			want:  "a: \"t\\tb\"\nc: \"t\\tb\"\nd: \"t\\tb\"\ne: 1\n",
			stock: "[1:10] value is not allowed in this context. map key-value is pre-defined",
		},
		"entry on the line after a scalar with a tab": {
			input: "[\"t\tb\",\n \"t\tb\", c]\n",
			want:  "[\"t\\tb\", \"t\\tb\", c]\n",
			stock: "[2:2] ',' or ']' must be specified",
		},
		// The lexer skips the line break, so it numbers the columns of the
		// second line from the start of the first line.
		"single-quoted key with the same text on the next line": {
			input: "a: \"t\tb\"\n'\"t\tb\"': \"t\tb\"\n",
			want:  "a: \"t\\tb\"\n'\"t\tb\"': \"t\\tb\"\n",
			stock: "[1:10] value is not allowed in this context. map key-value is pre-defined",
		},
		"scalar after an escaped CRLF on its line": {
			input: "k: [\"a\\\r\n  b\", \"t\tb\tc\"]\r\nz: 1\r\n",
			want:  "k: [\"ab\", \"t\\tb\\tc\"]\nz: 1\n",
			stock: "[3:1] ',' or ']' must be specified",
		},
		"block scalar after the scalar": {
			input: "a: [\"t\tb\", c]\nd: | # e\n  x\nf: 1\n",
			want:  "a: [\"t\\tb\", c]\nd: |\n  x\nf: 1\n",
			stock: "[1:12] ',' or ']' must be specified",
		},
		"tab on a later line of the scalar": {
			input: "a: \"x\n  t\tb\"\nc: 1\n",
			want:  "a: \"x t\\tb\"\n\nc: 1\n",
			stock: "[2:8] value is not allowed in this context. map key-value is pre-defined",
		},
		// The lexer numbers the columns of the closing line from the start
		// of that line. So a tab on an earlier line of the scalar does not
		// move the column of a token after the scalar.
		"tab on an earlier line of a flow key": {
			input: "{\"a\tb\nc\": 1, d: 2}\n",
			want:  "{\"a\\tb c\": 1, d: 2}\n",
			stock: "[1:2] could not find flow map content",
		},
		"tabs on two lines of a flow key": {
			input: "{\"a\tb\nc\td\": 1, e: 2}\n",
			want:  "{\"a\\tb c\\td\": 1, e: 2}\n",
			stock: "[1:2] could not find flow map content",
		},
		"tab on an earlier line of a flow entry": {
			input: "a: [\"a\tb\n c\", x]\n",
			want:  "a: [\"a\\tb c\", x]\n",
			stock: "[2:5] ',' or ']' must be specified",
		},
		"implicit flow key after a scalar with a tab on an earlier line": {
			input: "[\"a\tb\n c\", d e: f]\n",
			want:  "[\"a\\tb c\",      d e: f]\n",
			stock: "[2:5] ',' or ']' must be specified",
		},
		// The lexer skips the opening quote of each scalar after the
		// first.
		"entries without a space": {
			input: "[\"a\tb\tc\",\"a\tb\tc\",\"a\tb\tc\",\"a\tb\tc\"]\n",
			want:  "[\"a\\tb\\tc\", \"a\\tb\\tc\", \"a\\tb\\tc\", \"a\\tb\\tc\"]\n",
			stock: "[1:11] ',' or ']' must be specified",
		},
		"entries of a block sequence": {
			input: "- \"a\tb\tc\td\"\n- \"x\ty\tz\tw\"\n- \"x\ty\"\n",
			want:  "- \"a\\tb\\tc\\td\"\n- \"x\\ty\\tz\\tw\"\n- \"x\\ty\"\n",
			stock: "[1:15] value is not allowed in this context",
		},
		"keys and values of a flow mapping without spaces": {
			input: "{\"a\tb\tc\":\"x\ty\", \"d\te\tf\":\"g\"}\n",
			want:  "{\"a\\tb\\tc\": \"x\\ty\", \"d\\te\\tf\": \"g\"}\n",
			stock: "[1:2] could not find flow map content",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			require.NoError(t, err)
			assert.Equal(t, tc.want, f.String())

			// The scanner of internal/yamlscan reads the input in the same
			// way.
			scanned, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), 0)
			require.NoError(t, err)
			assert.Equal(t, tc.want, scanned.String())

			// ParseBytes places each token as it places the token of the
			// input with an "x" in place of each tab, which the lexer
			// reads without a skip.
			plain, err := yamlparse.ParseBytes([]byte(strings.ReplaceAll(tc.input, "\t", "x")), 0)
			require.NoError(t, err)
			assert.Equal(t, tokenLines(plain), tokenLines(f))
			assert.Equal(t, tokenColumns(plain), tokenColumns(f))
			assert.Equal(t, tokenOffsets(plain), tokenOffsets(f))

			_, err = parser.ParseBytes([]byte(tc.input), 0)
			require.Error(t, err)
			assert.Equal(t, tc.stock, strings.SplitN(err.Error(), "\n", 2)[0])
		})
	}
}

func TestParseBytes_QuoteTabSkippedBlanks(t *testing.T) {
	t.Parallel()

	// Go-yaml's lexer skips a rune after a double-quoted scalar for each
	// tab in the scalar that some rune other than a blank follows on its
	// line. Each input of the table holds blanks right after the closing
	// quote, or a line break before a blank line. Go-yaml reads those
	// runes in another way than YAML when it does not skip them. It
	// refuses a tab before a ":" and a line that holds only a tab, for
	// example. ParseBytes reads each input as the scanner of
	// internal/yamlscan does.
	tcs := map[string]struct {
		input string
		// The parsed input.
		want string
	}{
		"tab before the colon of a key": {
			input: "\"a\tb\"\t: 1\n",
			want:  "\"a\\tb\": 1\n",
		},
		"tab before the colon of a flow key": {
			input: "{\"a\tb\"\t: 1, c: 2}\n",
			want:  "{\"a\\tb\": 1, c: 2}\n",
		},
		"tab before a flow entry": {
			input: "[\"a\tb\"\t, c]\n",
			want:  "[\"a\\tb\", c]\n",
		},
		"tab before a comment": {
			input: "a: \"x\ty\"\t# c\n",
			want:  "a: \"x\\ty\" # c\n",
		},
		"tab before the colon of a flow key with two lines": {
			input: "{\"a\tb\nc\"\t: 1}\n",
			want:  "{\"a\\tb c\": 1}\n",
		},
		"tab and a skipped colon": {
			input: "{\"a\tb\tc\"\t: 1}\n",
			want:  "{\"a\\tb\\tc\": 1}\n",
		},
		"line of a tab after the scalar": {
			input: "k2: \"a\tb\"\n\t\nz: 1\n",
			want:  "k2: \"a\\tb\"\n\nz: 1\n",
		},
		"tab after a CR": {
			input: "- \"a\tb\"\r\t",
			want:  "- \"a\\tb\"\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := yamlparse.ParseBytes([]byte(tc.input), yamlparse.ParseComments)
			require.NoError(t, err)
			assert.Equal(t, tc.want, f.String())

			scanned, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), yamlparse.ParseComments)
			require.NoError(t, err)
			assert.Equal(t, tc.want, scanned.String())
			assert.Equal(t, tokenLines(scanned), tokenLines(f))
			assert.Equal(t, tokenColumns(scanned), tokenColumns(f))
			assert.Equal(t, tokenOffsets(scanned), tokenOffsets(f))
		})
	}
}

func TestParseBytes_QuoteTabSkippedText(t *testing.T) {
	t.Parallel()

	// Go-yaml's lexer skips the "y" after the scalar of "a: \"\t\tx\"y",
	// so it reads the input as {a: "\t\tx"}. YAML refuses the "y".
	// ParseBytes reads the "y" and refuses it, as the scanner of
	// internal/yamlscan does.
	input := "a: \"\t\tx\"y\n"
	want := "[1:9] value is not allowed in this context. map key-value is pre-defined"

	_, err := yamlparse.ParseBytes([]byte(input), 0)
	require.Error(t, err)
	assert.Equal(t, want, strings.SplitN(err.Error(), "\n", 2)[0])

	_, err = yamlparse.Parse(yamlscan.Tokenize(input), 0)
	require.Error(t, err)
	assert.Equal(t, want, strings.SplitN(err.Error(), "\n", 2)[0])

	f, err := parser.ParseBytes([]byte(input), 0)
	require.NoError(t, err)
	assert.Equal(t, "a: \"\\t\\tx\"\n", f.String())
}

func TestParseBytes_CommentOffset(t *testing.T) {
	t.Parallel()

	// Go-yaml's lexer leaves the "#" of each comment out of the offsets of
	// the later tokens. So it gives each token after a comment an offset
	// one too low, and one more too low for each later comment. The tokens
	// of ParseBytes count the "#" of each comment before them.
	tcs := map[string]struct {
		input string
		// The offset of each token, in order.
		want []int
		// The offset of each of go-yaml's tokens, in order.
		stock []int
	}{
		"comment line": {
			input: "# c\nb: 1\n",
			want:  []int{1, 5, 6, 8},
			stock: []int{1, 4, 5, 7},
		},
		"comment lines": {
			input: "# c\n# d\nb: 1\n",
			want:  []int{1, 5, 9, 10, 12},
			stock: []int{1, 4, 7, 8, 10},
		},
		"comment line between keys": {
			input: "a: 1\n# c\nb: 2\n",
			want:  []int{1, 2, 4, 6, 10, 11, 13},
			stock: []int{1, 2, 4, 6, 9, 10, 12},
		},
		"comments after values": {
			input: "a: 1 # c\nb: 2 # d\nc: 3\n",
			want:  []int{1, 2, 4, 6, 10, 11, 13, 15, 19, 20, 22},
			stock: []int{1, 2, 4, 6, 9, 10, 12, 14, 17, 18, 20},
		},
		"comment that a CRLF ends": {
			input: "a: # c\r\nb: 1\r\n",
			want:  []int{1, 2, 4, 9, 10, 12},
			stock: []int{1, 2, 4, 8, 9, 11},
		},
		"comment in a flow mapping": {
			input: "{a: 1, # c\n b: 2}",
			want:  []int{1, 2, 3, 5, 6, 8, 13, 14, 16, 17},
			stock: []int{1, 2, 3, 5, 6, 8, 12, 13, 15, 16},
		},
		"comment with a multibyte character": {
			input: "a: 1 # \u00e9\nb: 2\n",
			want:  []int{1, 2, 4, 6, 10, 11, 13},
			stock: []int{1, 2, 4, 6, 9, 10, 12},
		},
		"comment above a key indicator": {
			input: "# c\n? a\n: b\n",
			want:  []int{1, 5, 7, 9, 11},
			stock: []int{1, 4, 6, 8, 10},
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		for modeName, mode := range modes {
			t.Run(name+" "+modeName, func(t *testing.T) {
				t.Parallel()

				f, err := yamlparse.ParseBytes([]byte(tc.input), mode)
				require.NoError(t, err)
				assert.Equal(t, tc.want, tokenOffsets(f))

				f, err = parser.ParseBytes([]byte(tc.input), parser.Mode(mode))
				require.NoError(t, err)
				assert.Equal(t, tc.stock, tokenOffsets(f))

				// The scanner of internal/yamlscan gives each token the
				// offset that ParseBytes gives it.
				f, err = yamlparse.Parse(yamlscan.Tokenize(tc.input), mode)
				require.NoError(t, err)
				assert.Equal(t, tc.want, tokenOffsets(f))
			})
		}
	}
}

func TestParseBytes_BlockScalarOffset(t *testing.T) {
	t.Parallel()

	// Go-yaml's lexer moves past the indicator of a block scalar header
	// without counting it. So it gives each token after the header an
	// offset one too low. A comment on the header line raises the offsets
	// of that comment and of each later token by the bytes of the header
	// instead. The lexer also counts back from the end of the text of the
	// scalar by the runes of its value. The tokens of ParseBytes count the
	// runes of the input.
	tcs := map[string]struct {
		input string
		// The offset of each token, in order.
		want []int
		// The offset of each of go-yaml's tokens, in order.
		stock []int
	}{
		"literal": {
			input: "a: |\n  x\nb: 1\n",
			want:  []int{1, 2, 4, 8, 10, 11, 13},
			stock: []int{1, 2, 4, 7, 9, 10, 12},
		},
		"folded": {
			input: "a: >\n  x\nb: 1\n",
			want:  []int{1, 2, 4, 8, 10, 11, 13},
			stock: []int{1, 2, 4, 7, 9, 10, 12},
		},
		"strip indicator": {
			input: "a: |-\n  x\nb: 1\n",
			want:  []int{1, 2, 4, 9, 11, 12, 14},
			stock: []int{1, 2, 4, 8, 10, 11, 13},
		},
		"indentation indicator": {
			input: "a: |2\n   x\nb: 1\n",
			want:  []int{1, 2, 4, 10, 12, 13, 15},
			stock: []int{1, 2, 4, 8, 11, 12, 14},
		},
		"in a sequence": {
			input: "- |\n  x\n- y\n",
			want:  []int{1, 3, 7, 9, 11},
			stock: []int{1, 3, 6, 8, 10},
		},
		"after an anchor": {
			input: "a: &y |\n  x\nb: 1\n",
			want:  []int{1, 2, 4, 5, 7, 11, 13, 14, 16},
			stock: []int{1, 2, 4, 5, 7, 10, 12, 13, 15},
		},
		"after a tag": {
			input: "a: !!str |\n  x\nb: 1\n",
			want:  []int{1, 2, 4, 10, 14, 16, 17, 19},
			stock: []int{1, 2, 4, 9, 12, 14, 15, 17},
		},
		"lines of text": {
			input: "a: |\n  x\n  y\n\nb: 1\n",
			want:  []int{1, 2, 4, 8, 15, 16, 18},
			stock: []int{1, 2, 4, 9, 14, 15, 17},
		},
		"CRLF line breaks": {
			input: "a: |\r\n  x\r\nb: 1\r\n",
			want:  []int{1, 2, 4, 9, 12, 13, 15},
			stock: []int{1, 2, 4, 9, 11, 12, 14},
		},
		"without text": {
			input: "a: |\nb: 1\n",
			want:  []int{1, 2, 4, 6, 6, 7, 9},
			stock: []int{1, 2, 4, 5, 5, 6, 8},
		},
		"two scalars": {
			input: "a:\n  b: |\n    x\n  c: >\n    y\nd: 1\n",
			want:  []int{1, 2, 6, 7, 9, 15, 19, 20, 22, 28, 30, 31, 33},
			stock: []int{1, 2, 6, 7, 9, 16, 18, 19, 21, 26, 28, 29, 31},
		},
		"literal header comment": {
			input: "a: | # c\n  x\nb: 1\n",
			want:  []int{1, 2, 4, 6, 12, 14, 15, 17},
			stock: []int{1, 2, 4, 7, 14, 16, 17, 19},
		},
		"folded header comment": {
			input: "a: > # c\n  x\nb: 1\n",
			want:  []int{1, 2, 4, 6, 12, 14, 15, 17},
			stock: []int{1, 2, 4, 7, 14, 16, 17, 19},
		},
		"header comment in a sequence": {
			input: "- | # c\n  x\n- y\n",
			want:  []int{1, 3, 5, 11, 13, 15},
			stock: []int{1, 3, 6, 13, 15, 17},
		},
		"header comment that a CRLF ends": {
			input: "a: | # c\r\n  x\r\nb: 1\r\n",
			want:  []int{1, 2, 4, 6, 13, 16, 17, 19},
			stock: []int{1, 2, 4, 7, 16, 18, 19, 21},
		},
		"header comment without text": {
			input: "a: | # c\nb: 1\n",
			want:  []int{1, 2, 4, 6, 10, 10, 11, 13},
			stock: []int{1, 2, 4, 7, 12, 12, 13, 15},
		},
		"comment line after the scalar": {
			input: "a: | # c\n  x\n# d\nb: 1\n",
			want:  []int{1, 2, 4, 6, 12, 14, 18, 19, 21},
			stock: []int{1, 2, 4, 7, 14, 16, 19, 20, 22},
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		for modeName, mode := range modes {
			t.Run(name+" "+modeName, func(t *testing.T) {
				t.Parallel()

				f, err := yamlparse.ParseBytes([]byte(tc.input), mode)
				require.NoError(t, err)
				assert.Equal(t, tc.want, tokenOffsets(f))

				f, err = parser.ParseBytes([]byte(tc.input), parser.Mode(mode))
				require.NoError(t, err)
				assert.Equal(t, tc.stock, tokenOffsets(f))

				// The scanner of internal/yamlscan gives each token the
				// offset that ParseBytes gives it.
				f, err = yamlparse.Parse(yamlscan.Tokenize(tc.input), mode)
				require.NoError(t, err)
				assert.Equal(t, tc.want, tokenOffsets(f))
			})
		}
	}
}

func TestParseBytes_BlockScalarTextPosition(t *testing.T) {
	t.Parallel()

	// Go-yaml's lexer numbers the column of the text of a block scalar by
	// a search for its value in its Origin. It numbers the line back from
	// the end of the scalar by the line breaks of the value. So it gives
	// the column 0 to text of several lines, to folded text, and to text
	// that a CRLF ends. It gives text that a document marker ends the line
	// of that marker. ParseBytes places the text at its first rune that is
	// not a blank or a line break.
	tcs := map[string]struct {
		input string
		// The line and the column of the text.
		line, column int
		// The line and the column of the text of go-yaml.
		stockLine, stockColumn int
	}{
		"one line": {
			input:       "a: |\n  x\nb: 1\n",
			line:        2,
			column:      3,
			stockLine:   2,
			stockColumn: 3,
		},
		"lines of text": {
			input:       "a: |\n  x\n  y\n\nb: 1\n",
			line:        2,
			column:      3,
			stockLine:   2,
			stockColumn: 0,
		},
		"folded text with a more indented line": {
			input:       "a: >-\n  x\n\n   y\n  z\nb: 1\n",
			line:        2,
			column:      3,
			stockLine:   2,
			stockColumn: 0,
		},
		"CRLF line breaks": {
			input:       "a: |\r\n  x\r\nb: 1\r\n",
			line:        2,
			column:      3,
			stockLine:   2,
			stockColumn: 0,
		},
		"CR line breaks": {
			input:       "a: |\r  x\r  y\rb: 1\r",
			line:        2,
			column:      3,
			stockLine:   2,
			stockColumn: 0,
		},
		"indentation indicator": {
			input:       "a: |2\n   x\nb: 1\n",
			line:        2,
			column:      4,
			stockLine:   2,
			stockColumn: 3,
		},
		"blank line before the text": {
			input:       "a: |\n\n  x\nb: 1\n",
			line:        3,
			column:      3,
			stockLine:   2,
			stockColumn: 0,
		},
		"in a sequence": {
			input:       "- |\n  x\n  y\n- z\n",
			line:        2,
			column:      3,
			stockLine:   2,
			stockColumn: 0,
		},
		"end of the input": {
			input:       "a: |\n  x\n  y",
			line:        2,
			column:      3,
			stockLine:   3,
			stockColumn: 3,
		},
		"document header after the scalar": {
			input:       "a: |\n  x\n---\nb: 1\n",
			line:        2,
			column:      3,
			stockLine:   3,
			stockColumn: 1,
		},
		"document end after the scalar": {
			input:       "a: |\n  x\n...\n",
			line:        2,
			column:      3,
			stockLine:   3,
			stockColumn: 1,
		},
		"header comment": {
			input:       "a: | # c\n  x\n  y\nb: 1\n",
			line:        2,
			column:      3,
			stockLine:   2,
			stockColumn: 0,
		},
		"header comment that a CRLF ends": {
			input:       "a: | # c\r\n  x\r\n  y\r\nb: 1\r\n",
			line:        2,
			column:      3,
			stockLine:   2,
			stockColumn: 0,
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		for modeName, mode := range modes {
			t.Run(name+" "+modeName, func(t *testing.T) {
				t.Parallel()

				f, err := yamlparse.ParseBytes([]byte(tc.input), mode)
				require.NoError(t, err)

				text := blockScalarText(t, f)
				assert.Equal(t, tc.line, text.Position.Line)
				assert.Equal(t, tc.column, text.Position.Column)

				f, err = parser.ParseBytes([]byte(tc.input), parser.Mode(mode))
				require.NoError(t, err)

				text = blockScalarText(t, f)
				assert.Equal(t, tc.stockLine, text.Position.Line)
				assert.Equal(t, tc.stockColumn, text.Position.Column)

				// The scanner of internal/yamlscan places the text where
				// ParseBytes places it.
				f, err = yamlparse.Parse(yamlscan.Tokenize(tc.input), mode)
				require.NoError(t, err)

				text = blockScalarText(t, f)
				assert.Equal(t, tc.line, text.Position.Line)
				assert.Equal(t, tc.column, text.Position.Column)
			})
		}
	}
}

// blockScalarText returns the text token of the first block scalar of the
// first document of f.
func blockScalarText(t *testing.T, f *ast.File) *token.Token {
	t.Helper()

	tk := f.Docs[0].Body.GetToken()
	for tk.Prev != nil {
		tk = tk.Prev
	}

	for ; tk != nil; tk = tk.Next {
		if tk.Type != token.LiteralType && tk.Type != token.FoldedType {
			continue
		}

		text := tk.Next
		if text != nil && text.Type == token.CommentType {
			text = text.Next
		}

		require.NotNil(t, text)
		require.Equal(t, token.StringType, text.Type)

		return text
	}

	require.FailNow(t, "no block scalar")

	return nil
}

func TestParseBytes_BlockHeaderCommentColumn(t *testing.T) {
	t.Parallel()

	// Before a comment on the header line of a block scalar, go-yaml's
	// lexer adds the bytes of the header to the column. So it can give the
	// comment a column too high. The comment of ParseBytes names the
	// column of its "#".
	tcs := map[string]struct {
		input string
		// The column of the comment.
		want int
		// The column of go-yaml's comment.
		stock int
	}{
		"literal": {
			input: "a: | # c\n  x\nb: 1\n",
			want:  6,
			stock: 7,
		},
		"folded": {
			input: "a: > # c\n  x\nb: 1\n",
			want:  6,
			stock: 7,
		},
		"after an anchor": {
			input: "a: &y | # c\n  x\nb: 1\n",
			want:  9,
			stock: 10,
		},
		"after a tag": {
			input: "a: !!str | # c\n  x\nb: 1\n",
			want:  12,
			stock: 11,
		},
		"blanks before the comment": {
			input: "a:   |-   # c\n  x\nb: 1\n",
			want:  11,
			stock: 14,
		},
		"in a sequence": {
			input: "- | # c\n  x\n- y\n",
			want:  5,
			stock: 6,
		},
		"header below an anchor": {
			input: "a: &y\n  | # c\n  x\nb: 1\n",
			want:  5,
			stock: 8,
		},
		"multibyte key": {
			input: "é: | # c\n  x\nb: 1\n",
			want:  6,
			stock: 7,
		},
		"header that a CRLF ends": {
			input: "a: | # c\r\n  x\r\nb: 1\r\n",
			want:  6,
			stock: 7,
		},
	}

	// CommentColumn returns the column of the first comment of f.
	commentColumn := func(t *testing.T, f *ast.File) int {
		t.Helper()

		tk := f.Docs[0].Body.GetToken()
		for tk.Prev != nil {
			tk = tk.Prev
		}

		for ; tk != nil; tk = tk.Next {
			if tk.Type == token.CommentType {
				return tk.Position.Column
			}
		}

		require.Fail(t, "no comment token")

		return 0
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		for modeName, mode := range modes {
			t.Run(name+" "+modeName, func(t *testing.T) {
				t.Parallel()

				f, err := yamlparse.ParseBytes([]byte(tc.input), mode)
				require.NoError(t, err)
				assert.Equal(t, tc.want, commentColumn(t, f))

				f, err = parser.ParseBytes([]byte(tc.input), parser.Mode(mode))
				require.NoError(t, err)
				assert.Equal(t, tc.stock, commentColumn(t, f))

				// The scanner of internal/yamlscan gives the comment the
				// column that ParseBytes gives it.
				f, err = yamlparse.Parse(yamlscan.Tokenize(tc.input), mode)
				require.NoError(t, err)
				assert.Equal(t, tc.want, commentColumn(t, f))
			})
		}
	}
}

func TestParseBytes_TagOffset(t *testing.T) {
	t.Parallel()

	// Go-yaml's lexer counts one rune fewer than each tag holds. So it
	// gives each token after a tag an offset one too low, and one more too
	// low for each later tag. It also gives each later token on the line
	// of the tag a column one too low. The tokens of ParseBytes count each
	// tag in full.
	tcs := map[string]struct {
		input string
		// The offset and the column of each token, in order.
		offsets, columns []int
		// The offset and the column of each of go-yaml's tokens, in order,
		// or nil when go-yaml refuses the input.
		stockOffsets, stockColumns []int
	}{
		"tag before a scalar": {
			input:        "a: !!str x\nb: 1\n",
			offsets:      []int{1, 2, 4, 10, 12, 13, 15},
			columns:      []int{1, 2, 4, 10, 1, 2, 4},
			stockOffsets: []int{1, 2, 4, 9, 11, 12, 14},
			stockColumns: []int{1, 2, 4, 9, 1, 2, 4},
		},
		"tag above its scalar": {
			input:        "a: !!str\n  x\nb: 1\n",
			offsets:      []int{1, 2, 4, 12, 14, 15, 17},
			columns:      []int{1, 2, 4, 3, 1, 2, 4},
			stockOffsets: []int{1, 2, 4, 11, 13, 14, 16},
			stockColumns: []int{1, 2, 4, 3, 1, 2, 4},
		},
		"tag that a CRLF ends": {
			input:        "a: !t\r\n  x\r\nb: 1\r\n",
			offsets:      []int{1, 2, 4, 10, 13, 14, 16},
			columns:      []int{1, 2, 4, 3, 1, 2, 4},
			stockOffsets: []int{1, 2, 4, 9, 12, 13, 15},
			stockColumns: []int{1, 2, 4, 3, 1, 2, 4},
		},
		"tags in a flow sequence": {
			input:        "[!t a, !u b]\n",
			offsets:      []int{1, 2, 5, 6, 8, 11, 12},
			columns:      []int{1, 2, 5, 6, 8, 11, 12},
			stockOffsets: []int{1, 2, 4, 5, 7, 9, 10},
			stockColumns: []int{1, 2, 4, 5, 7, 9, 10},
		},
		"tag before an anchor": {
			input:        "- !t &x a\n- *x\n",
			offsets:      []int{1, 3, 6, 7, 9, 11, 13, 14},
			columns:      []int{1, 3, 6, 7, 9, 1, 3, 4},
			stockOffsets: []int{1, 3, 5, 6, 8, 10, 12, 13},
			stockColumns: []int{1, 3, 5, 6, 8, 1, 3, 4},
		},
		"tag before a comment": {
			input:        "a: !t # c\n  x\nb: 1\n",
			offsets:      []int{1, 2, 4, 7, 13, 15, 16, 18},
			columns:      []int{1, 2, 4, 7, 3, 1, 2, 4},
			stockOffsets: []int{1, 2, 4, 6, 11, 13, 14, 16},
			stockColumns: []int{1, 2, 4, 6, 3, 1, 2, 4},
		},
		"tag before a multibyte character": {
			input:        "a: !t \u00e9\nb: 1\n",
			offsets:      []int{1, 2, 4, 7, 9, 10, 12},
			columns:      []int{1, 2, 4, 7, 1, 2, 4},
			stockOffsets: []int{1, 2, 4, 6, 8, 9, 11},
			stockColumns: []int{1, 2, 4, 6, 1, 2, 4},
		},
		"tag before a double-quoted scalar with a tab": {
			input:        "a: !t \"t\tb\"\n\nc: 1\n",
			offsets:      []int{1, 2, 4, 7, 14, 15, 17},
			columns:      []int{1, 2, 4, 7, 1, 2, 4},
			stockOffsets: []int{1, 2, 4, 6, 13, 14, 16},
			stockColumns: []int{1, 2, 4, 6, 1, 2, 4},
		},
		"tag of an implicit key without content": {
			input:   "!t : a\nb: 1\n",
			offsets: []int{1, 4, 6, 8, 9, 11},
			columns: []int{1, 4, 6, 1, 2, 4},
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		for modeName, mode := range modes {
			t.Run(name+" "+modeName, func(t *testing.T) {
				t.Parallel()

				f, err := yamlparse.ParseBytes([]byte(tc.input), mode)
				require.NoError(t, err)
				assert.Equal(t, tc.offsets, tokenOffsets(f))
				assert.Equal(t, tc.columns, tokenColumns(f))

				f, err = parser.ParseBytes([]byte(tc.input), parser.Mode(mode))
				if tc.stockOffsets == nil {
					require.Error(t, err)
				} else {
					require.NoError(t, err)
					assert.Equal(t, tc.stockOffsets, tokenOffsets(f))
					assert.Equal(t, tc.stockColumns, tokenColumns(f))
				}

				// The scanner of internal/yamlscan gives each token the
				// place that ParseBytes gives it.
				f, err = yamlparse.Parse(yamlscan.Tokenize(tc.input), mode)
				require.NoError(t, err)
				assert.Equal(t, tc.offsets, tokenOffsets(f))
				assert.Equal(t, tc.columns, tokenColumns(f))
			})
		}
	}
}

// tokenOffsets returns the offset of each token of the first document of
// f, from the first token to the last.
func tokenOffsets(f *ast.File) []int {
	tk := f.Docs[0].Body.GetToken()
	for tk.Prev != nil {
		tk = tk.Prev
	}

	var offsets []int

	for ; tk != nil; tk = tk.Next {
		offsets = append(offsets, tk.Position.Offset)
	}

	return offsets
}

// tokenColumns returns the column of each token of the first document of
// f, from the first token to the last.
func tokenColumns(f *ast.File) []int {
	tk := f.Docs[0].Body.GetToken()
	for tk.Prev != nil {
		tk = tk.Prev
	}

	var columns []int

	for ; tk != nil; tk = tk.Next {
		columns = append(columns, tk.Position.Column)
	}

	return columns
}

func TestParse_LineCommentOfExplicitKeyIndicator(t *testing.T) {
	t.Parallel()

	// The node of an explicit key takes the comment on the line of the
	// "?", also when a ":" follows the key. Go-yaml keeps the comment only
	// for a key without a ":", and drops it when a ":" follows. A line
	// comment of the ":" replaces it in both parsers.
	tcs := map[string]struct {
		input string
		// The text of the file in the parse modes that keep comments.
		want string
		// The nodes that hold a comment in the parse modes that keep
		// comments, as commentedNodes lists them.
		comments []string
		// The nodes that hold a comment when go-yaml keeps comments.
		stock []string
		// Go-yaml refuses the input when it keeps comments.
		refused bool
	}{
		"block mapping": {
			input:    "? # x\n  a\n: 1\n",
			want:     "? a: 1\n",
			comments: []string{"MappingKey ?: # x"},
		},
		"flow mapping": {
			input:    "{? # x\n a: 1}\n",
			want:     "{? a: 1}\n",
			comments: []string{"MappingKey ?: # x"},
		},
		"flow sequence": {
			input:    "[? # x\n a: 1]\n",
			want:     "[ ? a: 1]\n",
			comments: []string{"MappingKey ?: # x"},
		},
		"empty value": {
			input:    "? # x\n  a\n:\n",
			want:     "? a:\n",
			comments: []string{"MappingKey ?: # x"},
		},
		"key in a sequence entry": {
			input:    "- ? # x\n    a\n  : 1\n",
			want:     "- ? a: 1\n",
			comments: []string{"MappingKey ?: # x"},
		},
		"anchored key": {
			input:    "? # x\n  &y a\n: 1\n",
			want:     "? &y a: 1\n",
			comments: []string{"MappingKey ?: # x"},
		},
		"comment line before the colon": {
			input:    "? # x\n  a\n# c\n: 1\n",
			want:     "? a: 1 # c\n",
			comments: []string{"MappingKey ?: # x", "Integer 1: # c"},
			refused:  true,
		},
		"comment line after the indicator": {
			input:    "? # x\n# c\n  a\n: 1\n",
			want:     "? a # c: 1\n",
			comments: []string{"MappingKey ?: # x", "String a: # c"},
			refused:  true,
		},
		"key with a line comment": {
			input:    "? # x\n  a # t\n: 1\n",
			want:     "? a # t: 1\n",
			comments: []string{"MappingKey ?: # x", "String a: # t"},
			stock:    []string{"String a: # t"},
		},
		// The printer writes the comment of the key after the ":" when the
		// value starts on the next line.
		"block mapping value": {
			input:    "? # x\n  a\n:\n  b: 1\n",
			want:     "? a: # x\n  b: 1\n",
			comments: []string{"MappingKey ?: # x"},
		},
		"flow mapping value": {
			input:    "{? # x\n a: {b: 1}}\n",
			want:     "{? a: # x\n    {b: 1}}\n",
			comments: []string{"MappingKey ?: # x"},
		},
		"key without a colon": {
			input:    "? # x\n  a\n",
			want:     "? a:\n",
			comments: []string{"MappingKey ?: # x"},
			stock:    []string{"MappingKey ?: # x"},
		},
		"key without a colon in a flow sequence": {
			input:    "[? # x\n a]\n",
			want:     "[ ? a:]\n",
			comments: []string{"MappingKey ?: # x"},
			refused:  true,
		},
		"key without a node": {
			input:    "? # x\n: 1\n",
			want:     "? : 1\n",
			comments: []string{"MappingKey ?: # x"},
			refused:  true,
		},
		// Each node holds one comment, so the line comment of the ":"
		// replaces the comment of the "?".
		"colon with a line comment": {
			input:    "? # x\n  a\n: # v\n  1\n",
			want:     "? a: 1\n",
			comments: []string{"MappingKey ?: # v"},
			stock:    []string{"MappingKey ?: # v"},
		},
		"colon with a line comment in a flow mapping": {
			input:    "{? # x\n a: # v\n 1}\n",
			want:     "{? a: 1}\n",
			comments: []string{"MappingKey ?: # v"},
			stock:    []string{"MappingKey ?: # v"},
		},
	}

	readings := map[string]func(src string) (*ast.File, error){
		"bytes": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
		},
		"scanner tokens": func(src string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			stock, err := parser.ParseBytes([]byte(tc.input), parser.ParseComments)
			if tc.refused {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tc.stock, commentedNodes(stock))
			}

			plain, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), 0)
			require.NoError(t, err)

			for reading, parse := range readings {
				f, err := parse(tc.input)
				require.NoError(t, err, reading)
				assert.Equal(t, nodesOf(plain), nodesOf(f), reading)
				assert.Equal(t, tc.want, f.String(), reading)
				assert.Equal(t, tc.comments, commentedNodes(f), reading)
			}
		})
	}
}

func TestParse_NodeAtKeyColumnBelowKey(t *testing.T) {
	t.Parallel()

	// In a block mapping, a node on a line below a key, at the column of
	// the key, starts a new entry. So the key takes a null when it does
	// not have a ":", or when nothing but a comment follows its ":". A "-"
	// there holds the value only after a ":". The parse then refuses a
	// node that does not start a pair. Go-yaml reads the node as the value
	// of the key.
	tcs := map[string]struct {
		input string
		// The position of the error, as "line:column".
		pos string
	}{
		"flow sequence below a key with a comment after its colon": {
			input: "a: # c\n[x]\n",
			pos:   "2:1",
		},
		"scalar below a literal key": {
			input: "? |\nfoo\n",
			pos:   "2:1",
		},
		"scalar below a folded key": {
			input: "? >\nfoo\n",
			pos:   "2:1",
		},
		"scalar below an explicit key": {
			input: "? a\nfoo\n",
			pos:   "2:1",
		},
		"scalar that starts with a document marker below an explicit key": {
			input: "? a\n---x\n",
			pos:   "2:1",
		},
		"scalar below a quoted explicit key": {
			input: "? \"a\"\nfoo\n",
			pos:   "2:1",
		},
		"quoted scalar below an explicit key": {
			input: "? a\n\"q\"\n",
			pos:   "2:1",
		},
		"flow sequence below an explicit key": {
			input: "? a\n[x]\n",
			pos:   "2:1",
		},
		"block sequence below an explicit key": {
			input: "? a\n- b\n",
			pos:   "2:1",
		},
		"block sequence below an explicit key above a key": {
			input: "? a\n- b\nc: 1\n",
			pos:   "2:1",
		},
		"block sequence below a literal key": {
			input: "? |\n- b\n",
			pos:   "2:1",
		},
		"block sequence below a literal key and a blank line": {
			input: "? |\n\n- b\n",
			pos:   "3:1",
		},
		"flow sequence below a literal key and a blank line": {
			input: "? |\n\n[b]\n",
			pos:   "3:1",
		},
		"block sequence below the text of a literal key": {
			input: "? |\n  t\n- b\n",
			pos:   "3:1",
		},
		"scalar below a key of two lines": {
			input: "? a\n  b\nfoo\n",
			pos:   "3:1",
		},
		"scalar below a key with a tag": {
			input: "? !t\na\n",
			pos:   "2:1",
		},
		"scalar below a key with a secondary tag": {
			input: "? !!str\na\n",
			pos:   "2:1",
		},
		"quoted scalar below a key with a tag": {
			input: "? !t\n\"a\"\n",
			pos:   "2:1",
		},
		"flow sequence below a key with a tag": {
			input: "? !t\n[a]\n",
			pos:   "2:1",
		},
		"scalar below a key with a tag and a comment": {
			input: "? !t # c\na\n",
			pos:   "2:1",
		},
		"anchored scalar below a key with a tag": {
			input: "? !t\n&x a\n",
			pos:   "2:1",
		},
		"scalar below a key with a tag and a comment line": {
			input: "? !t\n# c\na\n",
			pos:   "3:1",
		},
		"scalar below a key with a tag in a nested mapping": {
			input: "x:\n  ? !t\n  a\n",
			pos:   "3:3",
		},
		"scalar below a key with a tag in a block sequence": {
			input: "- ? !t\n  a\n",
			pos:   "2:3",
		},
		"alias below an explicit key": {
			input: "x: &x 1\n? a\n*x\n",
			pos:   "3:1",
		},
		"scalar below an implicit key": {
			input: "a:\nfoo\n",
			pos:   "2:1",
		},
		"alias below an implicit key": {
			input: "x: &x 1\na:\n*x\n",
			pos:   "3:1",
		},
		"flow sequence below an implicit key and a comment": {
			input: "a: # d\n[1]\n",
			pos:   "2:1",
		},
		"scalar below an implicit key and a comment": {
			input: "a: # c\nfoo\n",
			pos:   "2:1",
		},
		"flow sequence below an implicit key and a comment in a nested mapping": {
			input: "v:\n  a: # d\n  [1]\n",
			pos:   "3:3",
		},
		"scalar below a literal key in a nested mapping": {
			input: "a:\n  ? |\n  foo\n",
			pos:   "3:3",
		},
		"scalar below a literal key in a block sequence": {
			input: "- ? |\n  foo\n",
			pos:   "2:3",
		},
		"scalar below a key whose node stands below the ?": {
			input: "?\n  a\nfoo\n",
			pos:   "3:1",
		},
		"block sequence below a key whose node stands below the ?": {
			input: "?\n  a\n- b\n",
			pos:   "3:1",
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
				reads := map[string]func() (*ast.File, error){
					"scanner tokens": func() (*ast.File, error) { return yamlparse.Parse(yamlscan.Tokenize(tc.input), m) },
					"bytes":          func() (*ast.File, error) { return yamlparse.ParseBytes([]byte(tc.input), m) },
				}

				for tokens, parse := range reads {
					reading := mode + ", " + tokens

					_, err := parse()

					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, reading)
					assert.Equal(t, "non-map value is specified", syntaxErr.Message, reading)

					p := syntaxErr.Token.Position
					assert.Equal(t, tc.pos, fmt.Sprintf("%d:%d", p.Line, p.Column), reading)
				}
			}
		})
	}
}

func TestParse_NodeAtKeyColumnBelowKeyKept(t *testing.T) {
	t.Parallel()

	// A node at the column of a key keeps the go-yaml reading when it is a
	// "-" after a ":", or when it stands on the line of the ":". A node
	// right of the column of the key keeps it too.
	tcs := map[string]struct {
		input string
		// The text of the file in the parse modes without comments.
		want string
	}{
		"block sequence below an implicit key": {
			input: "a:\n- b\n",
			want:  "a:\n- b\n",
		},
		"block sequence below an implicit key and a comment": {
			input: "a: # d\n- b\n",
			want:  "a:\n- b\n",
		},
		"indented flow sequence below an implicit key and a comment": {
			input: "a: # d\n  [1]\n",
			want:  "a:\n  [1]\n",
		},
		"indented scalar below an implicit key": {
			input: "a:\n  b\n",
			want:  "a: b\n",
		},
		"indented alias below an implicit key": {
			input: "x: &x 1\na:\n  *x\n",
			want:  "x: &x 1\na: *x\n",
		},
		"value of an explicit key": {
			input: "? a\n: b\n",
			want:  "? a: b\n",
		},
		"value of a literal key": {
			input: "? |\n foo\n: bar\n",
			want:  "? |\n foo: bar\n",
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			stock, err := parser.ParseBytes([]byte(tc.input), 0)
			require.NoError(t, err)

			for mode, m := range modes {
				for tokens, parse := range map[string]func() (*ast.File, error){
					"bytes":          func() (*ast.File, error) { return yamlparse.ParseBytes([]byte(tc.input), m) },
					"scanner tokens": func() (*ast.File, error) { return yamlparse.Parse(yamlscan.Tokenize(tc.input), m) },
				} {
					reading := mode + ", " + tokens

					f, err := parse()
					require.NoError(t, err, reading)
					assert.Equal(t, nodesOf(stock), nodesOf(f), reading)

					if m == 0 {
						assert.Equal(t, tc.want, f.String(), reading)
					}
				}
			}
		})
	}
}

func TestParse_NodeAtKeyColumnBelowEmptyProperties(t *testing.T) {
	t.Parallel()

	// Node properties without content leave the value of a key empty when
	// the next node stands on a later line at the column of the key. The
	// properties end the line of the ":", or they stand on later lines
	// right of the column of the key. An explicit key without a ":" ends
	// its line with them too. The properties take a null, and the parse
	// refuses the node, because it does not start a pair. Go-yaml reads
	// the node as the content of the properties.
	// TestParse_EmptyPropertiesBeforeOuterNode covers a node left of that
	// column and a key at it.
	tcs := map[string]struct {
		input string
		// The position of the error, as "line:column".
		pos string
	}{
		"scalar below an anchor": {
			input: "a: &x\nfoo\n",
			pos:   "2:1",
		},
		"scalar below a tag": {
			input: "a: !t\nfoo\n",
			pos:   "2:1",
		},
		"scalar below an anchor after the colon of an explicit key": {
			input: "? a\n: &x\nfoo\n",
			pos:   "3:1",
		},
		"scalar below a tag and an anchor of an explicit key": {
			input: "? !t &x\na\n",
			pos:   "2:1",
		},
		"flow sequence below a tag and an anchor of an explicit key": {
			input: "? !t &x\n[a]\n",
			pos:   "2:1",
		},
		"quoted scalar below a tag and an anchor of an explicit key": {
			input: "? !t &x\n\"a\"\n",
			pos:   "2:1",
		},
		"scalar below a tag, an anchor, and a comment of an explicit key": {
			input: "? !t &x # c\na\n",
			pos:   "2:1",
		},
		"scalar below a tag and an anchor of an explicit key and a comment line": {
			input: "? !t &x\n# c\na\n",
			pos:   "3:1",
		},
		"scalar below a tag and an anchor of an explicit key in a nested mapping": {
			input: "x:\n  ? !t &x\n  a\n",
			pos:   "3:3",
		},
		"scalar below a tag and an anchor of an explicit key in a block sequence": {
			input: "- ? !t &x\n  a\n",
			pos:   "2:3",
		},
		"scalar below a tag and an anchor": {
			input: "a: !t &x\nfoo\n",
			pos:   "2:1",
		},
		"scalar below an anchor and a tag": {
			input: "a: &x !t\nfoo\n",
			pos:   "2:1",
		},
		"scalar below an anchor and a comment": {
			input: "a: &x # c\nfoo\n",
			pos:   "2:1",
		},
		"scalar below an anchor and a comment line": {
			input: "a: &x\n# c\nfoo\n",
			pos:   "3:1",
		},
		"scalar below an anchor in a nested mapping": {
			input: "x:\n  a: &x\n  foo\n",
			pos:   "3:3",
		},
		"scalar below an anchor on its own line": {
			input: "a:\n  &x\nfoo\n",
			pos:   "3:1",
		},
		"scalar below an anchor and a tag on a later line": {
			input: "a: &x\n  !t\nfoo\n",
			pos:   "3:1",
		},
		"scalar below a tag and an anchor on a later line": {
			input: "a: !t\n  &x\nfoo\n",
			pos:   "3:1",
		},
		"scalar below an anchor and a tag on two later lines": {
			input: "a:\n  &x\n  !t\nfoo\n",
			pos:   "4:1",
		},
		"flow sequence below a sequence tag": {
			input: "a: !!seq\n[x]\n",
			pos:   "2:1",
		},
		"flow sequence below an anchor and a sequence tag": {
			input: "a: &x !!seq\n[x]\n",
			pos:   "2:1",
		},
		"flow sequence below a sequence tag and an anchor": {
			input: "a: !!seq &x\n[x]\n",
			pos:   "2:1",
		},
		"flow sequence below an ordered map tag and an anchor": {
			input: "a: !!omap &x\n[x]\n",
			pos:   "2:1",
		},
		"scalar below a mapping tag": {
			input: "a: !!map\nfoo\n",
			pos:   "2:1",
		},
		"scalar below a set tag": {
			input: "a: !!set\nfoo\n",
			pos:   "2:1",
		},
		"flow sequence below an ordered map tag": {
			input: "a: !!omap\n[x]\n",
			pos:   "2:1",
		},
		"scalar below a verbatim mapping tag": {
			input: "a: !<tag:yaml.org,2002:map>\nfoo\n",
			pos:   "2:1",
		},
		"flow sequence below a verbatim sequence tag": {
			input: "a: !<tag:yaml.org,2002:seq>\n[x]\n",
			pos:   "2:1",
		},
		"scalar below a string tag and an anchor": {
			input: "a: !!str &x\nfoo\n",
			pos:   "2:1",
		},
		"scalar below an integer tag and an anchor": {
			input: "a: !!int &x\n1\n",
			pos:   "2:1",
		},
		"scalar below a string tag and an anchor of an explicit key": {
			input: "? !!str &x\na\n",
			pos:   "2:1",
		},
		"scalar below a string tag": {
			input: "a: !!str\nfoo\n",
			pos:   "2:1",
		},
		"scalar below a null tag": {
			input: "a: !!null\nfoo\n",
			pos:   "2:1",
		},
		"anchored scalar below a tag": {
			input: "a: !t\n&y foo\n",
			pos:   "2:1",
		},
		"alias below an anchor": {
			input: "b: &y 1\na: &x\n*y\n",
			pos:   "3:1",
		},
		"tag below an anchor": {
			input: "key: &x\n!!map\n  a: b\n",
			pos:   "2:1",
		},
		"directive below an anchor": {
			input: "a: &x\n%YAML 1.2\n---\nb: 1\n",
			pos:   "2:1",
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
				reads := map[string]func() (*ast.File, error){
					"bytes":          func() (*ast.File, error) { return yamlparse.ParseBytes([]byte(tc.input), m) },
					"scanner tokens": func() (*ast.File, error) { return yamlparse.Parse(yamlscan.Tokenize(tc.input), m) },
				}

				for tokens, parse := range reads {
					reading := mode + ", " + tokens

					_, err := parse()

					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, reading)
					assert.Equal(t, "non-map value is specified", syntaxErr.Message, reading)

					p := syntaxErr.Token.Position
					assert.Equal(t, tc.pos, fmt.Sprintf("%d:%d", p.Line, p.Column), reading)
				}
			}
		})
	}
}

func TestParse_NodeAtKeyColumnBelowEmptyPropertiesKept(t *testing.T) {
	t.Parallel()

	// Node properties keep the go-yaml reading when a "-" after a ":"
	// stands at the column of the key below them. They keep it too when a
	// key of the mapping stands below a lone anchor on the line of its
	// key. They keep it as well when a node shares the line of their last
	// property, or when the next node stands right of the column of the
	// key. A flow collection ignores the column of a value.
	tcs := map[string]struct {
		input string
		// The text of the file in the parse modes without comments.
		want string
	}{
		"block sequence below an anchor": {
			input: "a: &x\n- b\n",
			want:  "a: &x\n- b\n",
		},
		"block sequence below a tag": {
			input: "a: !t\n- b\n",
			want:  "a: !t\n- b\n",
		},
		"block sequence below an anchor and a tag on a later line": {
			input: "a: &x\n  !t\n- b\n",
			want:  "a: &x !t\n- b\n",
		},
		"key below an anchor": {
			input: "a: &x\nb: 1\n",
			want:  "a: &x\nb: 1\n",
		},
		"indented key below an anchor and a tag on a later line": {
			input: "a: &x\n  !t\n  b: 1\n",
			want:  "a: &x !t\n  b: 1\n",
		},
		"key on the line of a tag below an anchor": {
			input: "a: &x\n  !t b: 1\n",
			want:  "a: &x\n  !t b: 1\n",
		},
		"indented scalar below an anchor": {
			input: "a: &x\n  foo\n",
			want:  "a: &x foo\n",
		},
		"scalar below an anchor in a flow mapping": {
			input: "{a: &x\nfoo}\n",
			want:  "{a: &x foo}\n",
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			stock, err := parser.ParseBytes([]byte(tc.input), 0)
			require.NoError(t, err)

			for mode, m := range modes {
				for tokens, parse := range map[string]func() (*ast.File, error){
					"bytes":          func() (*ast.File, error) { return yamlparse.ParseBytes([]byte(tc.input), m) },
					"scanner tokens": func() (*ast.File, error) { return yamlparse.Parse(yamlscan.Tokenize(tc.input), m) },
				} {
					reading := mode + ", " + tokens

					f, err := parse()
					require.NoError(t, err, reading)
					assert.Equal(t, nodesOf(stock), nodesOf(f), reading)

					if m == 0 {
						assert.Equal(t, tc.want, f.String(), reading)
					}
				}
			}
		})
	}
}

func TestParse_EmptyPropertiesBeforeOuterNode(t *testing.T) {
	t.Parallel()

	// Node properties without content leave the value of a key, or an
	// item, empty in one case. The next node then stands on a later line
	// at or left of the column of the key or the "-". The properties can
	// span lines right of that column, and comment lines can stand after
	// them.
	//
	// They take a null, and the next node does not belong to them. A key
	// at the column of the key and a "-" at the column of the "-" start
	// the next entry or item. The parse refuses each other such node, and
	// an anchor alone on such a line. Go-yaml reads the next node as the
	// content of the properties, unless an anchor stands alone on the line
	// of its key or its "-".
	tcs := map[string]struct {
		input string
		// The text of the file in the parse modes without comments.
		want string
		// The error of every parse mode, as "line:column message".
		err string
	}{
		"anchor on an empty item at the column of its key before a key": {
			input: "r0:\n- &x\nr1: 1\n",
			want:  "r0:\n- &x\nr1: 1\n",
		},
		"tag on an empty value before a key at its column": {
			input: "a: !t\nb: 1\n",
			want:  "a: !t \nb: 1\n",
		},
		"tag on an empty item before an item": {
			input: "- !t\n- 1\n",
			want:  "- !t \n- 1\n",
		},
		"tag with a line comment before a key": {
			input: "a: !t # c\nb: 1\n",
			want:  "a: !t \nb: 1\n",
		},
		"tag above a comment line and a key": {
			input: "a: !t\n# c\nb: 1\n",
			want:  "a: !t \nb: 1\n",
		},
		"tag above a tagged key": {
			input: "a: !t\n!u b: c\n",
			want:  "a: !t \n!u b: c\n",
		},
		"tag above an anchored key": {
			input: "a: !t\n&k b: c\n",
			want:  "a: !t \n&k b: c\n",
		},
		"tag on a nested value before a key left of its key": {
			input: "a:\n  b: !t\nc: 1\n",
			want:  "a:\n  b: !t \nc: 1\n",
		},
		"tag after an anchor before a key": {
			input: "a: &x !t\nb: 1\n",
			want:  "a: &x !t \nb: 1\n",
		},
		"anchor after a tag before a key": {
			input: "a: !t &x\nb: 1\n",
			want:  "a: !t &x\nb: 1\n",
		},
		"anchor after a tag before an item": {
			input: "- !t &x\n- 1\n",
			want:  "- !t &x\n- 1\n",
		},
		"anchor on an empty item before a key left of the dash": {
			input: "r0:\n- &x0\nr1: 1\n",
			want:  "r0:\n- &x0\nr1: 1\n",
		},
		"anchor after a string tag before a key": {
			input: "a: !!str &x\nb: 1\n",
			want:  "a: !!str &x\nb: 1\n",
		},
		"anchor after a string tag in a nested mapping before an item": {
			input: "- k1: !!str &e\n- 2\n",
			want:  "- k1: !!str &e\n- 2\n",
		},
		"string tag before a key": {
			input: "a: !!str\nb: 1\n",
			want:  "a: !!str \nb: 1\n",
		},
		"integer tag before a key": {
			input: "a: !!int\nb: 1\n",
			want:  "a: !!int \nb: 1\n",
		},
		"string tag before an item": {
			input: "- !!str\n- 1\n",
			want:  "- !!str \n- 1\n",
		},
		"string tag after an anchor before a key": {
			input: "a: &x !!str\nb: 1\n",
			want:  "a: &x !!str \nb: 1\n",
		},
		"string tag on a line below the key": {
			input: "a:\n  !!str\nb: 1\n",
			want:  "a: !!str \nb: 1\n",
		},
		"string tag after the colon of an explicit key": {
			input: "? a\n: !!str\nb: 1\n",
			want:  "? a: !!str \nb: 1\n",
		},
		"tag on a line below the key": {
			input: "a:\n  !t\nb: 1\n",
			want:  "a: !t \nb: 1\n",
		},
		"tag on a line below a key with a comment": {
			input: "a: # c\n  !t\nb: 1\n",
			want:  "a: !t \nb: 1\n",
		},
		"anchor on a line below the key": {
			input: "a:\n  &x\nb: 1\n",
			want:  "a: &x\nb: 1\n",
		},
		"anchor and tag on a line below the key": {
			input: "a:\n  &x !t\nb: 1\n",
			want:  "a: &x !t \nb: 1\n",
		},
		"tag on a line below an anchor": {
			input: "a: &x\n  !t\nb: 1\n",
			want:  "a: &x !t \nb: 1\n",
		},
		"anchor on a line below a tag": {
			input: "a: !t\n  &x\nb: 1\n",
			want:  "a: !t &x\nb: 1\n",
		},
		"tag on a line below an anchor line below the key": {
			input: "a:\n  &x\n  !t\nb: 1\n",
			want:  "a: &x !t \nb: 1\n",
		},
		"tag on a line below an anchored item": {
			input: "- &x\n  !t\n- 1\n",
			want:  "- &x !t \n- 1\n",
		},
		"anchor on a line below a tagged item": {
			input: "- !t\n  &x\n- 1\n",
			want:  "- !t &x\n- 1\n",
		},
		"tag on a line below an empty dash": {
			input: "-\n  !t\n- 1\n",
			want:  "- !t \n- 1\n",
		},
		"tag after the colon of an explicit key": {
			input: "? a\n: !t\nb: 1\n",
			want:  "? a: !t \nb: 1\n",
		},
		"anchor after the colon of an explicit key": {
			input: "? a\n: &x\nb: 1\n",
			want:  "? a: &x\nb: 1\n",
		},
		"anchor and tag after the colon of an explicit key": {
			input: "? a\n: &x !t\nb: 1\n",
			want:  "? a: &x !t \nb: 1\n",
		},
		"tag after the colon of an explicit key in an item": {
			input: "- ? a\n  : !t\n- 1\n",
			want:  "- ? a: !t \n- 1\n",
		},
		"map tag before a key": {
			input: "a: !!map\nb: 1\n",
			want:  "a: !!map \nb: 1\n",
		},
		"seq tag before a key": {
			input: "a: !!seq\nb: 1\n",
			want:  "a: !!seq \nb: 1\n",
		},
		"omap tag before a key": {
			input: "a: !!omap\nb: 1\n",
			want:  "a: !!omap \nb: 1\n",
		},
		"seq tag before an item": {
			input: "- !!seq\n- 1\n",
			want:  "- !!seq \n- 1\n",
		},
		"set tag before an item": {
			input: "- !!set\n- 1\n",
			want:  "- !!set \n- 1\n",
		},
		"anchor below a comment line before a key": {
			input: "a: &x\n# c\nb: 1\n",
			want:  "a: &x\nb: 1\n",
		},
		"anchor below a comment line before an item": {
			input: "- &x\n# c\n- 1\n",
			want:  "- &x\n- 1\n",
		},
		"anchor below a comment line before a scalar at the dash": {
			input: "- &x\n# c\na\n",
			err:   "3:1 value is not allowed in this context",
		},
		"anchor line at the column of the key below a tag": {
			input: "k0: !t\n&x1\nk2: 1\n",
			err:   "2:1 anchor is not allowed in this context",
		},
		"anchor line below a string tag": {
			input: "k0: !!str\n&x1\nk2: 1\n",
			err:   "2:1 anchor is not allowed in this context",
		},
		"anchor line above an item below a tag": {
			input: "k0: !t\n&x1\n- 1\n",
			err:   "2:1 anchor is not allowed in this context",
		},
		"anchor line above an indented key below a tag": {
			input: "k0: !t\n&x1\n  k2: 1\n",
			err:   "2:1 anchor is not allowed in this context",
		},
		"anchor line below a tagged item": {
			input: "- !t\n&x\n- 1\n",
			err:   "2:1 anchor is not allowed in this context",
		},
		"anchor line above an indented item below a tagged item": {
			input: "- !t\n&x\n  - 1\n",
			err:   "2:1 anchor is not allowed in this context",
		},
		"anchor line below a tag in an item": {
			input: "- k0: !t\n  &x1\n- 1\n",
			err:   "2:3 anchor is not allowed in this context",
		},
		"key after a tagged item at the root": {
			input: "- !t\nb: 1\n",
			err:   "2:1 value is not allowed in this context",
		},
		"key after an anchored item at the root": {
			input: "- &x\nb: 1\n",
			err:   "2:1 value is not allowed in this context",
		},
		"scalar left of a nested tagged value": {
			input: "x:\n  a: !t\nfoo\n",
			err:   "3:1 non-map value is specified",
		},
		"scalar left of a nested tagged and anchored value": {
			input: "x:\n  a: !t &y\nfoo\n",
			err:   "3:1 non-map value is specified",
		},
		"scalar left of a nested explicit value": {
			input: "x:\n  ? a\n  : !t\nfoo\n",
			err:   "4:1 non-map value is specified",
		},
		"scalar left of a nested tagged item": {
			input: "x:\n  - !t\nfoo\n",
			err:   "3:1 non-map value is specified",
		},
		// These keep the go-yaml reading. A lone anchor on the line of its
		// key, a "-" at the column of a key after its ":", and a node
		// right of that column do not end the properties. A flow
		// collection ignores the columns.
		"anchor alone before a key": {
			input: "a: &x\nb: 1\n",
			want:  "a: &x\nb: 1\n",
		},
		"tag before a sequence at the column of its key": {
			input: "a: !t\n- 1\n",
			want:  "a: !t\n- 1\n",
		},
		"tag before an indented mapping": {
			input: "a: !t\n  b: 1\n",
			want:  "a: !t\n  b: 1\n",
		},
		"tag on a line below the key before an indented mapping": {
			input: "a:\n  !t\n  b: 1\n",
			want:  "a: !t\n  b: 1\n",
		},
		"tag after the colon of an explicit key before an indented mapping": {
			input: "? a\n: !t\n  b: 1\n",
			want:  "? a: !t\n  b: 1\n",
		},
		"tag on a line below an empty dash before an indented sequence": {
			input: "-\n  !t\n  - 1\n",
			want:  "- !t\n    - 1\n",
		},
		"tag on a line below the key before a sequence": {
			input: "a:\n  !t\n- 1\n",
			want:  "a: !t\n- 1\n",
		},
		"seq tag before a sequence": {
			input: "a: !!seq\n- 1\n",
			want:  "a: !!seq\n- 1\n",
		},
		"map tag before an indented mapping": {
			input: "a: !!map\n  b: 1\n",
			want:  "a: !!map\n  b: 1\n",
		},
		"tag on a line below an anchor before an indented mapping": {
			input: "a: &x\n  !t\n  b: 1\n",
			want:  "a: &x !t\n  b: 1\n",
		},
		"integer tag in a flow mapping": {
			input: "{a: !!int , b: 1}\n",
			want:  "{a: !!int , b: 1}\n",
		},
	}

	readings := map[string]struct {
		parse func(src string) (*ast.File, error)
		// The parse keeps comments.
		comments bool
	}{
		"bytes": {
			parse: func(src string) (*ast.File, error) { return yamlparse.ParseBytes([]byte(src), 0) },
		},
		"bytes with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
			},
			comments: true,
		},
		"scanner tokens": {
			parse: func(src string) (*ast.File, error) { return yamlparse.Parse(yamlscan.Tokenize(src), 0) },
		},
		"scanner tokens with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
			},
			comments: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for reading, r := range readings {
				f, err := r.parse(tc.input)

				if tc.err != "" {
					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, reading)

					pos := syntaxErr.Token.Position
					assert.Equal(t, tc.err, fmt.Sprintf("%d:%d %s", pos.Line, pos.Column, syntaxErr.Message), reading)

					continue
				}

				require.NoError(t, err, reading)

				if !r.comments {
					assert.Equal(t, tc.want, f.String(), reading)

					continue
				}

				// The parse with comments gives the comments to the nodes,
				// and it reads the nodes as the parse without comments.
				plain, err := yamlparse.ParseBytes([]byte(tc.input), 0)
				require.NoError(t, err, reading)
				assert.Equal(t, nodesOf(plain), nodesOf(f), reading)
			}
		})
	}
}

func TestParse_TaggedKeyBelowEmptyValue(t *testing.T) {
	t.Parallel()

	// A tag that starts a key can end an empty value or an empty item, as
	// a key without a tag does. It ends the value when it stands left of
	// the column of the key of the value. It ends the item when it stands
	// at or left of the column of the "-". The value takes a null, and the
	// tag belongs to the key of the mapping around it. Go-yaml refuses the
	// tag. The parse refuses a tag alone on its line there, a tagged node
	// that is not a key, and a tagged key at a column where no mapping has
	// a key.
	tcs := map[string]struct {
		input string
		// The text of the file in the parse mode without comments.
		want string
		// The error of each parse mode, as "line:column message".
		err string
	}{
		"below a nested key": {
			input: "a:\n  b:\n!t k: 1\n",
			want:  "a:\n  b:\n!t k: 1\n",
		},
		"string tag below a nested key": {
			input: "a:\n  b:\n!!str k: 1\n",
			want:  "a:\n  b:\n!!str k: 1\n",
		},
		"tag and anchor below a nested key": {
			input: "a:\n  b:\n!t &x k: 1\n",
			want:  "a:\n  b:\n!t &x k: 1\n",
		},
		"key without a value below a nested key": {
			input: "a:\n  b:\n!t k:\n",
			want:  "a:\n  b:\n!t k:\n",
		},
		"key of a block mapping below a nested key": {
			input: "a:\n  b:\n!t k:\n  c: 1\n",
			want:  "a:\n  b:\n!t k:\n  c: 1\n",
		},
		"below a key two mappings deeper": {
			input: "a:\n  b:\n    c:\n!t k: 1\n",
			want:  "a:\n  b:\n    c:\n!t k: 1\n",
		},
		"below a nested key and a comment line": {
			input: "a:\n  b:\n# c\n!t k: 1\n",
			want:  "a:\n  b:\n!t k: 1\n",
		},
		"below a nested explicit key without a colon": {
			input: "a:\n  ? b\n!t k: 1\n",
			want:  "a:\n  ? b:\n!t k: 1\n",
		},
		"below a nested key in an item": {
			input: "- a:\n    b:\n  !t k: 1\n",
			want:  "- a:\n    b:\n  !t k: 1\n",
		},
		"below an indented item": {
			input: "a:\n  -\n!t k: 1\n",
			want:  "a:\n  - \n!t k: 1\n",
		},
		"below an item at the column of its key": {
			input: "a:\n-\n!t k: 1\n",
			want:  "a:\n- \n!t k: 1\n",
		},
		"below an item and a comment line": {
			input: "a:\n  -\n# c\n!t k: 1\n",
			want:  "a:\n  - \n!t k: 1\n",
		},
		"tag alone below a nested key": {
			input: "a:\n  b:\n!t\nk: 1\n",
			err:   "3:1 tag is not allowed in this context",
		},
		"tag alone below an item": {
			input: "a:\n  -\n!t\nk: 1\n",
			err:   "3:1 tag is not allowed in this sequence context",
		},
		"tagged scalar below a nested key": {
			input: "a:\n  b:\n!t k\n",
			err:   "3:1 tag is not allowed in this context",
		},
		"tagged scalar below an item": {
			input: "a:\n  -\n!t k\n",
			err:   "3:1 tag is not allowed in this sequence context",
		},
		"between the columns of two mappings": {
			input: "a:\n    b:\n  !t k: 1\n",
			err:   "3:3 value is not allowed in this context",
		},
		"below an item at the root": {
			input: "-\n!t k: 1\n",
			err:   "2:1 value is not allowed in this context",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			plain, plainErr := yamlparse.ParseBytes([]byte(tc.input), 0)
			comments, commentsErr := yamlparse.ParseBytes([]byte(tc.input), yamlparse.ParseComments)

			if tc.err != "" {
				for _, err := range []error{plainErr, commentsErr} {
					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr)

					pos := syntaxErr.Token.Position
					assert.Equal(t, tc.err, fmt.Sprintf("%d:%d %s", pos.Line, pos.Column, syntaxErr.Message))
				}

				return
			}

			require.NoError(t, plainErr)
			require.NoError(t, commentsErr)
			assert.Equal(t, tc.want, plain.String())
			assert.Equal(t, nodesOf(plain), nodesOf(comments))
		})
	}
}

func TestParse_ExplicitKeyAfterPropertiesOnTheirLine(t *testing.T) {
	t.Parallel()

	// A block collection cannot start on the line of the properties of its
	// node. So a "?" after an anchor or a tag on its line does not start a
	// block mapping. The parse fails at the "?", as it fails at a "-"
	// there.
	const (
		anchorMsg = "mapping keys are not allowed after anchor on the same line"
		tagMsg    = "mapping keys are not allowed after tag on the same line"
	)

	tcs := map[string]struct {
		input string
		// The text of the document, when the input parses.
		want string
		// The message of the error, when the input does not parse.
		msg string
		// The line and the column of the "?", counted from 1, in the
		// tokens of the scanner. Go-yaml's lexer puts a "?" after a tag on
		// its line one column left of its place.
		pos string
		// The text of the document in a reading whose text differs from
		// want.
		readingWant map[string]string
	}{
		"after a tag on the line of a document header": {
			input: "--- !t ? b\n",
			msg:   tagMsg,
			pos:   "1:8",
		},
		"after an anchor on the line of the colon of a key": {
			input: "a: &x ? b\n",
			msg:   anchorMsg,
			pos:   "1:7",
		},
		"after a tag on the line of the colon of a key": {
			input: "a: !!map ? b\n",
			msg:   tagMsg,
			pos:   "1:10",
		},
		"flow collection key after an anchor": {
			input: "a: &x ? [b]\n",
			msg:   anchorMsg,
			pos:   "1:7",
		},
		"flow collection key after a tag": {
			input: "a: !!map ? [b]\n",
			msg:   tagMsg,
			pos:   "1:10",
		},
		"after an anchor at the top": {
			input: "&x ? b\n",
			msg:   anchorMsg,
			pos:   "1:4",
		},
		"after an anchor in a block sequence": {
			input: "- &x ? b\n",
			msg:   anchorMsg,
			pos:   "1:6",
		},
		"after an anchor in a nested block sequence": {
			input: "- - &x ? b\n",
			msg:   anchorMsg,
			pos:   "1:8",
		},
		"after a tag at the top": {
			input: "!!map ? b\n",
			msg:   tagMsg,
			pos:   "1:7",
		},
		"after a tag in a block sequence": {
			input: "- !!map ? b\n",
			msg:   tagMsg,
			pos:   "1:9",
		},
		"after a local tag at the top": {
			input: "!t ? b\n",
			msg:   tagMsg,
			pos:   "1:4",
		},
		"after a tag and an anchor": {
			input: "a: !t &x ? b\n",
			msg:   anchorMsg,
			pos:   "1:10",
		},
		"after a tag and an anchor at the top": {
			input: "!t &x ? b\n",
			msg:   anchorMsg,
			pos:   "1:7",
		},
		"after an anchor and a tag": {
			input: "a: &x !t ? b\n",
			msg:   tagMsg,
			pos:   "1:10",
		},
		"without a node after an anchor": {
			input: "a: &x ? \n",
			msg:   anchorMsg,
			pos:   "1:7",
		},
		"without a node after a tag": {
			input: "a: !!map ? \n",
			msg:   tagMsg,
			pos:   "1:10",
		},
		"with a value below after an anchor": {
			input: "a: &x ? b\n  : c\n",
			msg:   anchorMsg,
			pos:   "1:7",
		},
		"after an anchor on the line of a document header": {
			input: "--- &a ? b\n",
			msg:   anchorMsg,
			pos:   "1:8",
		},
		"without a node after a tag on the line of a document header": {
			input: "--- !t ? \n",
			msg:   tagMsg,
			pos:   "1:8",
		},
		"after a scalar tag": {
			input: "a: !!str ? b\n",
			msg:   tagMsg,
			pos:   "1:10",
		},
		"after a scalar tag in a block sequence": {
			input: "- !!str ? b\n",
			msg:   tagMsg,
			pos:   "1:9",
		},
		"after a scalar tag at the top": {
			input: "!!str ? b\n",
			msg:   tagMsg,
			pos:   "1:7",
		},
		"after a sequence tag": {
			input: "a: !!seq ? b\n",
			msg:   tagMsg,
			pos:   "1:10",
		},
		// After a scalar tag, the parse of the scalar reads the anchor.
		"after a scalar tag and an anchor": {
			input: "a: !!str &x ? b\n",
			msg:   anchorMsg,
			pos:   "1:13",
		},
		"after a scalar tag and an anchor at the top": {
			input: "!!str &x ? b\n",
			msg:   anchorMsg,
			pos:   "1:10",
		},
		"after a scalar tag and an anchor in a block sequence": {
			input: "- !!str &x ? b\n",
			msg:   anchorMsg,
			pos:   "1:12",
		},
		"after an anchor below a scalar tag": {
			input: "a: !!str\n  &x ? b\n",
			msg:   anchorMsg,
			pos:   "2:6",
		},
		"after an anchor below a tag": {
			input: "a: !t\n  &x ? b\n",
			msg:   anchorMsg,
			pos:   "2:6",
		},
		"before a line break after an anchor": {
			input: "a: &x ?\n",
			msg:   anchorMsg,
			pos:   "1:7",
		},
		"before a line break after a tag": {
			input: "a: !t ?\n",
			msg:   tagMsg,
			pos:   "1:7",
		},
		"before a line break after an anchor at the top": {
			input: "&a ?\n",
			msg:   anchorMsg,
			pos:   "1:4",
		},
		"before a line break after an anchor on the line of a document header": {
			input: "--- &a ?\n",
			msg:   anchorMsg,
			pos:   "1:8",
		},
		"before a line break after a tag on the line of a document header": {
			input: "--- !t ?\n",
			msg:   tagMsg,
			pos:   "1:8",
		},
		"before a line break after an anchor in a block sequence": {
			input: "- &a ?\n",
			msg:   anchorMsg,
			pos:   "1:6",
		},
		// Control: a "?" on a later line starts the block mapping that the
		// properties hold.
		"below an anchor": {
			input: "a: &x\n  ? b\n",
			want:  "a: &x\n  ? b:",
		},
		"below an anchor at the top": {
			input: "&x\n? b\n",
			want:  "&x\n? b:",
		},
		"below a tag at the top": {
			input: "!!map\n? b\n: c\n",
			want:  "!!map\n? b: c",
		},
		"below a tag": {
			input: "a: !!map\n  ? b\n",
			want:  "a: !!map\n  ? b:",
		},
		"below a scalar tag and an anchor": {
			input: "a: !!str &x\n  ? b\n",
			want:  "a: !!str &x\n  ? b:",
		},
		"below an anchor in a block sequence": {
			input: "- &x\n  ? b\n",
			want:  "- &x\n    ? b:",
		},
		"below an anchor and a comment": {
			input: "a: &x # c\n  ? b\n",
			want:  "a: &x\n  ? b:",
			readingWant: map[string]string{
				"scanner tokens with comments": "a: &x # c\n  ? b:",
			},
		},
		// Control: a "?" without properties before it.
		"in a block sequence": {
			input: "- ? b\n",
			want:  "- ? b:",
		},
		"with an anchored node": {
			input: "? &x a\n: c\n",
			want:  "? &x a: c",
		},
		// Control: the check leaves flow collections alone.
		"with an anchored node in a flow sequence": {
			input: "[? &x a : b]\n",
			want:  "[ ? &x a: b]",
		},
		"with an anchored node in a flow mapping": {
			input: "{? &x a : b}\n",
			want:  "{? &x a: b}",
		},
	}

	readings := map[string]struct {
		parse func(src string) (*ast.File, error)
	}{
		"bytes": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.ParseBytes([]byte(src), 0)
			},
		},
		"scanner tokens": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), 0)
			},
		},
		"scanner tokens with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for reading, r := range readings {
				f, err := r.parse(tc.input)

				if tc.msg != "" {
					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, reading)
					assert.Equal(t, tc.msg, syntaxErr.Message, reading)

					pos := syntaxErr.Token.Position
					assert.Equal(t, tc.pos, fmt.Sprintf("%d:%d", pos.Line, pos.Column), reading)

					continue
				}

				want := tc.want
				if w, ok := tc.readingWant[reading]; ok {
					want = w
				}

				require.NoError(t, err, reading)
				require.Len(t, f.Docs, 1, reading)
				assert.Equal(t, want, f.Docs[0].String(), reading)
			}
		})
	}
}

func TestParse_FlowCollectionUnderScalarTag(t *testing.T) {
	t.Parallel()

	// A reserved scalar tag right before a flow collection holds the
	// collection, with or without an anchor before the tag. Go-yaml
	// refuses each input.
	type testCase struct {
		input string
		// The text of the file in the parse modes without comments.
		want string
		// The message of go-yaml's refusal, when it differs from
		// "unexpected scalar value type".
		stock string
	}

	tcs := map[string]testCase{
		"sequence under a str tag": {
			input: "p: !!str [1]\nq: 1\n",
			want:  "p: !!str [1]\nq: 1\n",
		},
		"mapping under a str tag": {
			input: "p: !!str {a: 1}\nq: 1\n",
			want:  "p: !!str {a: 1}\nq: 1\n",
		},
		"sequence under an anchor and a str tag": {
			input: "p: &k !!str [1]\nq: 1\n",
			want:  "p: &k !!str [1]\nq: 1\n",
		},
		"mapping under an anchor and a str tag": {
			input: "p: &k !!str {a: 1}\nq: 1\n",
			want:  "p: &k !!str {a: 1}\nq: 1\n",
		},
		"block sequence item": {
			input: "- !!str [1]\n- 2\n",
			want:  "- !!str [1]\n- 2\n",
		},
		"flow sequence item": {
			input: "[!!str [1], 2]\n",
			want:  "[!!str [1], 2]\n",
		},
		"flow mapping value": {
			input: "{a: !!str [1], b: 2}\n",
			want:  "{a: !!str [1], b: 2}\n",
		},
		"comment after the collection": {
			input: "p: !!str [1] # c\nq: 1\n",
			want:  "p: !!str [1]\nq: 1\n",
		},
		"collection on the line below the tag": {
			input: "p: !!str\n  [1]\nq: 1\n",
			want:  "p: !!str [1]\nq: 1\n",
		},
		"tagged collection alone": {
			input: "!!str [1]\n",
			want:  "!!str [1]\n",
		},
		"explicit key": {
			input: "? !!str [1]\n: v\n",
			want:  "? !!str [1]: v\n",
			stock: "found an invalid key for this map",
		},
		"flow mapping key": {
			input: "{!!str [1]: v}\n",
			want:  "{? !!str [1]: v}\n",
			stock: "found an invalid key for this map",
		},
		"alias of an anchor before the tag": {
			input: "p: &k !!str [1]\nq: *k\n",
			want:  "p: &k !!str [1]\nq: *k\n",
		},
	}

	for _, tag := range []string{"!!str", "!!null", "!!int", "!!float", "!!bool", "!!binary", "!!timestamp"} {
		for _, coll := range []string{"[1]", "{a: 1}"} {
			for _, props := range []string{tag, "&k " + tag} {
				input := "p: " + props + " " + coll + "\nq: 1\n"
				tcs[input] = testCase{input: input, want: input}
			}
		}
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			stock := tc.stock
			if stock == "" {
				stock = "unexpected scalar value type"
			}

			_, err := parser.ParseBytes([]byte(tc.input), 0)

			var syntaxErr *yaml.SyntaxError

			require.ErrorAs(t, err, &syntaxErr)
			assert.Equal(t, stock, syntaxErr.Message)

			plain, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			require.NoError(t, err)

			for mode, m := range modes {
				for tokens, parse := range map[string]func() (*ast.File, error){
					"bytes":          func() (*ast.File, error) { return yamlparse.ParseBytes([]byte(tc.input), m) },
					"scanner tokens": func() (*ast.File, error) { return yamlparse.Parse(yamlscan.Tokenize(tc.input), m) },
				} {
					reading := mode + ", " + tokens

					f, err := parse()
					require.NoError(t, err, reading)
					assert.Equal(t, nodesOf(plain), nodesOf(f), reading)

					if m == 0 {
						assert.Equal(t, tc.want, f.String(), reading)
					}

					tags := scalarTagsOf(f)
					require.NotEmpty(t, tags, reading)

					for _, tag := range tags {
						switch tag.Value.(type) {
						case *ast.SequenceNode, *ast.MappingNode:
						default:
							assert.Failf(
								t,
								"tag holds no collection",
								"%s: %s holds %T",
								reading,
								tag.Start.Value,
								tag.Value,
							)
						}
					}
				}
			}
		})
	}
}

// scalarTagsOf returns each node of f with a reserved scalar tag, such as
// "!!str".
func scalarTagsOf(f *ast.File) []*ast.TagNode {
	var tags []*ast.TagNode

	for _, n := range ast.FilterFile(ast.TagType, f) {
		tag, ok := n.(*ast.TagNode)
		if !ok {
			continue
		}

		switch tag.Start.Value {
		case "!!str", "!!null", "!!int", "!!float", "!!bool", "!!binary", "!!timestamp":
			tags = append(tags, tag)
		}
	}

	return tags
}

func TestParse_BlockCollectionBelowScalarTag(t *testing.T) {
	t.Parallel()

	// A block collection on a line below a reserved scalar tag, such as
	// "!!str", gives the tag the collection, with or without an anchor
	// before the tag. An anchor after the tag gives it the collection too.
	// Go-yaml refuses each input at the first token of the collection.
	type testCase struct {
		input string
		// The text of the file in the parse modes without comments.
		want string
		// The message of go-yaml's refusal, when it differs from
		// "unexpected scalar value type".
		stock string
	}

	tcs := map[string]testCase{
		"explicit key below a str tag in a sequence entry": {
			input: "- !!str\n  ? a\n  : 1\n",
			want:  "- !!str\n    ? a: 1\n",
			stock: "unexpected scalar value",
		},
		"sequence below a null tag at the root": {
			input: "!!null\n- 1\n",
			want:  "!!null\n- 1\n",
		},
		"sequence under a str tag": {
			input: "p: !!str\n  - 1\nq: 1\n",
			want:  "p: !!str\n  - 1\nq: 1\n",
		},
		"sequence under an anchor and a str tag": {
			input: "p: &k !!str\n  - 1\nq: 1\n",
			want:  "p: &k !!str\n  - 1\nq: 1\n",
		},
		"alias of an anchor before the tag": {
			input: "p: &k !!str\n  - 1\nq: *k\n",
			want:  "p: &k !!str\n  - 1\nq: *k\n",
		},
		"mapping under a str tag": {
			input: "p: !!str\n  a: 1\nq: 1\n",
			want:  "p: !!str\n  a: 1\nq: 1\n",
			stock: "unexpected scalar value",
		},
		"mapping under an anchor and a str tag": {
			input: "p: &k !!str\n  a: 1\nq: 1\n",
			want:  "p: &k !!str\n  a: 1\nq: 1\n",
			stock: "unexpected scalar value",
		},
		"explicit key": {
			input: "p: !!str\n  ? a\n  : 1\nq: 1\n",
			want:  "p: !!str\n  ? a: 1\nq: 1\n",
			stock: "unexpected scalar value",
		},
		"explicit key without a node": {
			input: "p: !!str\n  ?\n  : 1\nq: 1\n",
			want:  "p: !!str\n  ? : 1\nq: 1\n",
			stock: "unexpected scalar value",
		},
		"explicit key with a flow collection": {
			input: "p: !!str\n  ? [a]\n  : 1\nq: 1\n",
			want:  "p: !!str\n  ? [a]: 1\nq: 1\n",
			stock: "found an invalid key for this map",
		},
		"sequence at the column of the key": {
			input: "p: !!str\n- 1\nq: 1\n",
			want:  "p: !!str\n- 1\nq: 1\n",
		},
		"sequence at the root": {
			input: "!!str\n- 1\n- 2\n",
			want:  "!!str\n- 1\n- 2\n",
		},
		"mapping at the root": {
			input: "!!str\na: 1\n",
			want:  "!!str\na: 1\n",
			stock: "unexpected scalar value",
		},
		"sequence under a sequence entry": {
			input: "- !!str\n  - 1\n- 2\n",
			want:  "- !!str\n    - 1\n- 2\n",
		},
		"mapping under a sequence entry": {
			input: "- !!str\n  a: 1\n- 2\n",
			want:  "- !!str\n    a: 1\n- 2\n",
			stock: "unexpected scalar value",
		},
		"comment line between the tag and the sequence": {
			input: "p: !!str\n  # c\n  - 1\nq: 1\n",
			want:  "p: !!str\n  - 1\nq: 1\n",
		},
		"tag alone below its key": {
			input: "p:\n  !!str\n  - 1\nq: 1\n",
			want:  "p: !!str\n  - 1\nq: 1\n",
		},
	}

	for _, tag := range []string{"!!str", "!!null", "!!int", "!!float", "!!bool", "!!binary", "!!timestamp"} {
		for _, coll := range []string{"  - 1", "  a: 1"} {
			for _, props := range []string{tag, "&k " + tag} {
				input := "p: " + props + "\n" + coll + "\nq: 1\n"

				tc := testCase{input: input, want: input}
				if coll == "  a: 1" {
					tc.stock = "unexpected scalar value"
				}

				tcs[input] = tc
			}
		}
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			stock := tc.stock
			if stock == "" {
				stock = "unexpected scalar value type"
			}

			_, err := parser.ParseBytes([]byte(tc.input), 0)

			var syntaxErr *yaml.SyntaxError

			require.ErrorAs(t, err, &syntaxErr)
			assert.Equal(t, stock, syntaxErr.Message)

			plain, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), 0)
			require.NoError(t, err)

			for mode, m := range modes {
				for tokens, parse := range map[string]func() (*ast.File, error){
					"bytes":          func() (*ast.File, error) { return yamlparse.ParseBytes([]byte(tc.input), m) },
					"scanner tokens": func() (*ast.File, error) { return yamlparse.Parse(yamlscan.Tokenize(tc.input), m) },
				} {
					reading := mode + ", " + tokens

					f, err := parse()
					require.NoError(t, err, reading)
					assert.Equal(t, nodesOf(plain), nodesOf(f), reading)

					if m == 0 {
						assert.Equal(t, tc.want, f.String(), reading)
					}

					tags := scalarTagsOf(f)
					require.Len(t, tags, 1, reading)

					switch tags[0].Value.(type) {
					case *ast.SequenceNode, *ast.MappingNode:
					default:
						assert.Failf(
							t,
							"tag holds no collection",
							"%s: %s holds %T",
							reading,
							tags[0].Start.Value,
							tags[0].Value,
						)
					}
				}
			}
		})
	}
}

func TestParse_BlockCollectionBelowScalarTagRefused(t *testing.T) {
	t.Parallel()

	// A "?" on the line of a reserved scalar tag, or after the tag in a
	// flow collection, does not start a collection under the tag. So the
	// parse still refuses it.
	tcs := map[string]struct {
		input string
		// The position and the message of the error.
		err string
	}{
		"explicit key on the line of the tag of a mapping value": {
			input: "p: !!str ? a : 1\n",
			err:   "[1:10] mapping keys are not allowed after tag on the same line",
		},
		"explicit key on the line of the tag of a sequence entry": {
			input: "- !!str ? a : 1\n",
			err:   "[1:9] mapping keys are not allowed after tag on the same line",
		},
		"explicit key on the line of the tag at the root": {
			input: "!!str ? a : 1\n",
			err:   "[1:7] mapping keys are not allowed after tag on the same line",
		},
		"explicit key after the tag in a flow sequence": {
			input: "[!!str ? a : 1]\n",
			err:   "[1:8] mapping keys are not allowed after tag in a flow collection",
		},
		"pair below the tag in a flow sequence": {
			input: "[!!str\n ? a : 1]\n",
			err:   "[2:2] mapping keys are not allowed after tag in a flow collection",
		},
		"explicit key below the tag in a flow sequence": {
			input: "[!!str\n ? a]\n",
			err:   "[2:2] mapping keys are not allowed after tag in a flow collection",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for _, mode := range []yamlparse.Mode{0, yamlparse.ParseComments} {
				_, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), mode)
				require.Error(t, err)
				assert.True(t, strings.HasPrefix(err.Error(), tc.err), err.Error())
			}
		})
	}
}

func TestParse_CommentLinesAfterDirective(t *testing.T) {
	t.Parallel()

	// Comment lines can stand between a directive and its document header.
	// Each parse mode finds the documents that the parse without comments
	// finds. The parse modes that keep comments give the comment lines to
	// the directive node, after its head comment. Go-yaml refuses each
	// input when it keeps comments.
	tcs := map[string]struct {
		input string
		// The texts of the documents in the parse modes without comments.
		want []string
		// The comment of the directive node in the parse modes that keep
		// comments.
		comment string
	}{
		"yaml directive": {
			input:   "%YAML 1.2\n# c\n---\na: 1\n",
			want:    []string{"%YAML 1.2", "---\na: 1"},
			comment: "# c",
		},
		"tag directive with a blank line between the comment lines": {
			input:   "%TAG !e! tag:e,2000:\n# c\n\n# d\n---\n!e!x y\n",
			want:    []string{"%TAG !e! tag:e,2000:", "---\n!e!x y"},
			comment: "# c\n# d",
		},
		"reserved directive": {
			input:   "%FOO bar\n# c\n---\na: 1\n",
			want:    []string{"%FOO bar", "---\na: 1"},
			comment: "# c",
		},
		"directive with a head comment": {
			input:   "# a\n%YAML 1.2\n# c\n---\na: 1\n",
			want:    []string{"%YAML 1.2", "---\na: 1"},
			comment: "# a\n# c",
		},
		"indented comment line": {
			input:   "%YAML 1.2\n  # c\n---\na: 1\n",
			want:    []string{"%YAML 1.2", "---\na: 1"},
			comment: "# c",
		},
	}

	readings := map[string]struct {
		parse func(src string) (*ast.File, error)
		// The parse keeps comments.
		comments bool
	}{
		"bytes": {
			parse: func(src string) (*ast.File, error) { return yamlparse.ParseBytes([]byte(src), 0) },
		},
		"bytes with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
			},
			comments: true,
		},
		"scanner tokens": {
			parse: func(src string) (*ast.File, error) { return yamlparse.Parse(yamlscan.Tokenize(src), 0) },
		},
		"scanner tokens with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
			},
			comments: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := parser.ParseBytes([]byte(tc.input), parser.ParseComments)
			require.Error(t, err)

			plain, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			require.NoError(t, err)

			for reading, r := range readings {
				f, err := r.parse(tc.input)
				require.NoError(t, err, reading)
				require.Len(t, f.Docs, len(tc.want), reading)
				assert.Equal(t, nodesOf(plain), nodesOf(f), reading)

				directive, ok := f.Docs[0].Body.(*ast.DirectiveNode)
				require.True(t, ok, reading)

				var comment string

				if cm := directive.GetComment(); cm != nil {
					comment = cm.String()
				}

				if r.comments {
					assert.Equal(t, tc.comment, comment, reading)
				} else {
					docs := make([]string, 0, len(f.Docs))
					for _, doc := range f.Docs {
						docs = append(docs, doc.String())
					}

					assert.Equal(t, tc.want, docs, reading)
					assert.Empty(t, comment, reading)
				}
			}
		})
	}
}

func TestParse_CommentLinesAfterDirectiveRefused(t *testing.T) {
	t.Parallel()

	// A directive needs a document header after it. Comment lines between
	// the directive and the end of the document or of the text keep the
	// go-yaml refusal in each parse mode.
	tcs := map[string]struct {
		input string
	}{
		"document end after the comment line": {
			input: "%YAML 1.2\n# c\n...\n",
		},
		"end of the text after the comment line": {
			input: "%YAML 1.2\n# c\n",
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
				for tokens, parse := range map[string]func() (*ast.File, error){
					"stock parser":   func() (*ast.File, error) { return parser.ParseBytes([]byte(tc.input), parser.Mode(m)) },
					"bytes":          func() (*ast.File, error) { return yamlparse.ParseBytes([]byte(tc.input), m) },
					"scanner tokens": func() (*ast.File, error) { return yamlparse.Parse(yamlscan.Tokenize(tc.input), m) },
				} {
					msg := mode + ", " + tokens

					_, err := parse()

					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, msg)
					assert.Equal(t, "unexpected directive value. document not started", syntaxErr.Message, msg)
				}
			}
		})
	}
}

func TestParse_CommentLinesAfterRoot(t *testing.T) {
	t.Parallel()

	// Comment lines can close a document below its root node. Each parse
	// mode finds the documents that the parse without comments finds. In
	// the parse modes that keep comments, a block collection at the root
	// takes the lines as its foot comment at any column. So an indented
	// root files them as a root at column 0 does.
	//
	// A flow collection at the root takes them as its foot comment, also
	// under an anchor or a tag. Every other root gives them to the
	// document node. Go-yaml refuses most inputs when it keeps comments.
	tcs := map[string]struct {
		input string
		// The texts of the documents in the parse modes without comments.
		want []string
		// The comment of the first document node in the parse modes that
		// keep comments. It is empty when a node of the root holds the
		// lines.
		comment string
		// The path of the foot comment that holds the lines in the parse
		// modes that keep comments, when a node of the root holds them.
		foot string
		// Go-yaml reads the input with comments.
		stock bool
	}{
		"plain scalar": {
			input:   "a\n# c\n",
			want:    []string{"a"},
			comment: "# c",
		},
		"plain scalar with an indented comment line": {
			input:   "a\n  # c\n",
			want:    []string{"a"},
			comment: "# c",
		},
		"quoted scalar before a later document": {
			input:   "\"a\"\n# c\n---\nb\n",
			want:    []string{"\"a\"", "---\nb"},
			comment: "# c",
		},
		"block scalar": {
			input:   "|\n  t\n# c\n",
			want:    []string{"|\n  t"},
			comment: "# c",
		},
		"anchored scalar": {
			input:   "&x a\n# c\n",
			want:    []string{"&x a"},
			comment: "# c",
		},
		"alias": {
			input:   "*x\n# c\n",
			want:    []string{"*x"},
			comment: "# c",
		},
		"flow sequence": {
			input: "[1]\n# c\n",
			want:  []string{"[1]"},
			foot:  "$[0]",
		},
		"empty flow sequence": {
			input: "[]\n# c\n",
			want:  []string{"[]"},
			foot:  "$",
		},
		"flow mapping": {
			input: "{a: 1}\n# c\n",
			want:  []string{"{a: 1}"},
			foot:  "$",
		},
		"empty flow mapping": {
			input: "{}\n# c\n",
			want:  []string{"{}"},
			foot:  "$",
		},
		"anchored flow sequence": {
			input: "&x [1]\n# c\n",
			want:  []string{"&x [1]"},
			foot:  "$[0]",
		},
		"tagged flow mapping": {
			input: "!!map {a: 1}\n# c\n",
			want:  []string{"!!map {a: 1}"},
			foot:  "$",
		},
		"anchored flow mapping on the line of the header": {
			input: "--- &x {}\n# c\n",
			want:  []string{"---\n&x {}"},
			foot:  "$",
		},
		"indented mapping": {
			input: "  a: 1\n# c\n",
			want:  []string{"  a: 1"},
			foot:  "$.a",
		},
		"indented mapping of two keys": {
			input: "  a: 1\n  b: 2\n# c\n",
			want:  []string{"  a: 1\n  b: 2"},
			foot:  "$.b",
		},
		"indented mapping with a nested mapping": {
			input: "  a:\n    b: 1\n# c\n",
			want:  []string{"  a:\n    b: 1"},
			foot:  "$.a",
		},
		"indented explicit key": {
			input: "  ? a\n# c\n",
			want:  []string{"  ? a:"},
			foot:  "$.a",
		},
		"indented sequence": {
			input: "  - 1\n# c\n",
			want:  []string{"  - 1"},
			foot:  "$[0]",
		},
		"indented sequence of two items": {
			input: "  - 1\n  - 2\n# c\n",
			want:  []string{"  - 1\n  - 2"},
			foot:  "$[1]",
		},
		// Go-yaml gives the lines to the null of the tag. The copy moves
		// them to the document node, as for any other scalar at the root.
		"tag without a value": {
			input:   "!!str\n# c\n",
			want:    []string{"!!str "},
			comment: "# c",
			stock:   true,
		},
		"anchored tag without a value": {
			input:   "&x !!str\n# c\n",
			want:    []string{"&x !!str "},
			comment: "# c",
			stock:   true,
		},
		"tag without a value before a later document": {
			input:   "!t\n# c\n---\nb\n",
			want:    []string{"!t ", "---\nb"},
			comment: "# c",
			stock:   true,
		},
	}

	readings := map[string]struct {
		parse func(src string) (*ast.File, error)
		// The parse keeps comments.
		comments bool
	}{
		"bytes": {
			parse: func(src string) (*ast.File, error) { return yamlparse.ParseBytes([]byte(src), 0) },
		},
		"bytes with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
			},
			comments: true,
		},
		"scanner tokens": {
			parse: func(src string) (*ast.File, error) { return yamlparse.Parse(yamlscan.Tokenize(src), 0) },
		},
		"scanner tokens with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
			},
			comments: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := parser.ParseBytes([]byte(tc.input), parser.ParseComments)
			if tc.stock {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}

			plain, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			require.NoError(t, err)

			for reading, r := range readings {
				f, err := r.parse(tc.input)
				require.NoError(t, err, reading)
				require.Len(t, f.Docs, len(tc.want), reading)
				assert.Equal(t, nodesOf(plain), nodesOf(f), reading)

				var comment string

				if cm := f.Docs[0].Comment; cm != nil {
					comment = cm.String()
				}

				feet := footComments(f.Docs[0])

				if r.comments {
					assert.Equal(t, tc.comment, comment, reading)

					if tc.foot == "" {
						assert.Empty(t, feet, reading)
					} else {
						assert.Equal(t, map[string]string{tc.foot: "# c"}, feet, reading)
					}

					continue
				}

				docs := make([]string, 0, len(f.Docs))
				for _, doc := range f.Docs {
					docs = append(docs, doc.String())
				}

				assert.Equal(t, tc.want, docs, reading)
				assert.Empty(t, comment, reading)
				assert.Empty(t, feet, reading)
			}
		})
	}
}

func TestParse_CommentLinesAfterRootRefused(t *testing.T) {
	t.Parallel()

	// A node after the comment lines that close the root does not belong
	// to the document. Each parse mode refuses that node at its own
	// position.
	tcs := map[string]struct {
		input string
		// The message of the error, with its position.
		err string
	}{
		"scalar below a scalar": {
			input: "a\n# c\nb\n",
			err:   "[3:1] value is not allowed in this context",
		},
		"key left of an indented mapping": {
			input: "  a: 1\n# c\nb: 2\n",
			err:   "[3:1] value is not allowed in this context",
		},
		"colon below a flow sequence": {
			input: "[a]\n# c\n: 1\n",
			err:   "[3:1] value is not allowed in this context",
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
				for tokens, parse := range map[string]func() (*ast.File, error){
					"bytes":          func() (*ast.File, error) { return yamlparse.ParseBytes([]byte(tc.input), m) },
					"scanner tokens": func() (*ast.File, error) { return yamlparse.Parse(yamlscan.Tokenize(tc.input), m) },
				} {
					msg := mode + ", " + tokens

					_, err := parse()
					require.Error(t, err, msg)
					assert.Equal(t, tc.err, strings.SplitN(err.Error(), "\n", 2)[0], msg)
				}
			}
		})
	}
}

// footComments returns the text of each foot comment in node by its path.
func footComments(node ast.Node) map[string]string {
	feet := map[string]string{}

	ast.Walk(footLister(func(n ast.Node) {
		var foot *ast.CommentGroupNode

		switch n := n.(type) {
		case *ast.MappingNode:
			foot = n.FootComment
		case *ast.MappingValueNode:
			foot = n.FootComment
		case *ast.SequenceNode:
			foot = n.FootComment
		}

		if foot != nil {
			feet[foot.GetPath()] = foot.String()
		}
	}), node)

	return feet
}

// footLister calls itself on each node that [ast.Walk] visits.
type footLister func(ast.Node)

// Visit implements [ast.Visitor].
func (f footLister) Visit(n ast.Node) ast.Visitor {
	f(n)

	return f
}

func TestParse_DirectivesBeforeHeader(t *testing.T) {
	t.Parallel()

	// Any number of directives can stand before a document header. Each
	// directive reads as a document of its own, as a single directive
	// does. Go-yaml refuses each input, because it requires the header
	// right after the first directive.
	tcs := map[string]struct {
		input string
		// The texts of the documents in each reading.
		want []string
		// The comment of the first directive node in the readings that
		// keep comments.
		comment string
	}{
		"yaml and tag directives": {
			input: "%YAML 1.2\n%TAG !e! tag:e.com,2000:\n---\na: 1\n",
			want:  []string{"%YAML 1.2", "%TAG !e! tag:e.com,2000:", "---\na: 1"},
		},
		"two tag directives": {
			input: "%TAG !e! tag:e.com,2000:\n%TAG !f! tag:f.com,2000:\n---\na: 1\n",
			want:  []string{"%TAG !e! tag:e.com,2000:", "%TAG !f! tag:f.com,2000:", "---\na: 1"},
		},
		"reserved directives": {
			input: "%FOO a\n%BAR b\n---\na: 1\n",
			want:  []string{"%FOO a", "%BAR b", "---\na: 1"},
		},
		"head comment of the first directive": {
			input:   "# a\n%YAML 1.2\n%TAG !e! tag:e.com,2000:\n---\na: 1\n",
			want:    []string{"%YAML 1.2", "%TAG !e! tag:e.com,2000:", "---\na: 1"},
			comment: "# a",
		},
		"comment line between the directives": {
			input:   "%YAML 1.2\n# c\n%TAG !e! tag:e.com,2000:\n---\na: 1\n",
			want:    []string{"%YAML 1.2", "%TAG !e! tag:e.com,2000:", "---\na: 1"},
			comment: "# c",
		},
		"directives of the document after a marker": {
			input: "%YAML 1.2\n---\na\n...\n%YAML 1.2\n%TAG !e! tag:e,2000:\n---\nb\n",
			want:  []string{"%YAML 1.2", "---\na\n...", "%YAML 1.2", "%TAG !e! tag:e,2000:", "---\nb"},
		},
	}

	readings := map[string]struct {
		parse func(src string) (*ast.File, error)
		// The parse keeps comments.
		comments bool
	}{
		"bytes": {
			parse: func(src string) (*ast.File, error) { return yamlparse.ParseBytes([]byte(src), 0) },
		},
		"bytes with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
			},
			comments: true,
		},
		"scanner tokens": {
			parse: func(src string) (*ast.File, error) { return yamlparse.Parse(yamlscan.Tokenize(src), 0) },
		},
		"scanner tokens with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
			},
			comments: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := parser.ParseBytes([]byte(tc.input), 0)
			require.Error(t, err)

			for reading, r := range readings {
				f, err := r.parse(tc.input)
				require.NoError(t, err, reading)

				docs := make([]string, 0, len(f.Docs))
				for _, doc := range f.Docs {
					docs = append(docs, doc.String())
				}

				assert.Equal(t, tc.want, docs, reading)

				directive, ok := f.Docs[0].Body.(*ast.DirectiveNode)
				require.True(t, ok, reading)

				var comment string

				if cm := directive.GetComment(); cm != nil {
					comment = cm.String()
				}

				if r.comments {
					assert.Equal(t, tc.comment, comment, reading)
				} else {
					assert.Empty(t, comment, reading)
				}
			}
		})
	}
}

func TestParse_DirectivesBeforeHeaderRefused(t *testing.T) {
	t.Parallel()

	// A document cannot repeat its %YAML directive or the handle of a %TAG
	// directive, and its directives need a document header after them.
	tcs := map[string]struct {
		input string
		// The message of the error, with its position.
		message string
	}{
		"repeated yaml directive": {
			input:   "%YAML 1.2\n%YAML 1.2\n---\na: 1\n",
			message: "[2:7] YAML version has already been specified",
		},
		"repeated yaml directive after a comment line": {
			input:   "%YAML 1.2\n# c\n%YAML 1.2\n---\na: 1\n",
			message: "[3:7] YAML version has already been specified",
		},
		"repeated tag handle": {
			input:   "%TAG ! !foo\n%TAG ! !foo\n---\nbar\n",
			message: "[2:6] TAG directive for handle \"!\" has already been specified",
		},
		"end of the text after the directives": {
			input:   "%YAML 1.2\n%TAG !e! tag:e,2000:\n",
			message: "[2:1] unexpected directive value. document not started",
		},
		"document without a header after the directives": {
			input:   "%YAML 1.2\n%TAG !e! tag:e,2000:\na: 1\n",
			message: "[2:1] unexpected directive value. document not started",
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
				for tokens, parse := range map[string]func() (*ast.File, error){
					"bytes":          func() (*ast.File, error) { return yamlparse.ParseBytes([]byte(tc.input), m) },
					"scanner tokens": func() (*ast.File, error) { return yamlparse.Parse(yamlscan.Tokenize(tc.input), m) },
				} {
					msg := mode + ", " + tokens

					_, err := parse()

					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, msg)
					assert.True(t, strings.HasPrefix(err.Error(), tc.message), "%s: %s", msg, err.Error())
				}
			}
		})
	}
}

func TestParse_DirectivesOfEachDocument(t *testing.T) {
	t.Parallel()

	// A "..." marker ends the directives of its document, so the next
	// document can repeat its %YAML directive and the handles of its %TAG
	// directives.
	tcs := map[string]struct {
		input string
		// The texts of the documents in each reading.
		want []string
	}{
		"tag handle": {
			input: "%TAG ! !foo\n---\na\n...\n%TAG ! !foo\n---\nb\n",
			want:  []string{"%TAG ! !foo", "---\na\n...", "%TAG ! !foo", "---\nb"},
		},
		"yaml directive": {
			input: "%YAML 1.2\n---\na\n...\n%YAML 1.2\n---\nb\n",
			want:  []string{"%YAML 1.2", "---\na\n...", "%YAML 1.2", "---\nb"},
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
				for tokens, parse := range map[string]func() (*ast.File, error){
					"bytes":          func() (*ast.File, error) { return yamlparse.ParseBytes([]byte(tc.input), m) },
					"scanner tokens": func() (*ast.File, error) { return yamlparse.Parse(yamlscan.Tokenize(tc.input), m) },
				} {
					msg := mode + ", " + tokens

					f, err := parse()
					require.NoError(t, err, msg)

					docs := make([]string, 0, len(f.Docs))
					for _, doc := range f.Docs {
						docs = append(docs, doc.String())
					}

					assert.Equal(t, tc.want, docs, msg)
				}
			}
		})
	}
}

func TestParse_TagHandle(t *testing.T) {
	t.Parallel()

	// YAML allows only "!", "!!", or "!" with ASCII letters, digits, or
	// "-" and a final "!" as the handle of a %TAG directive. A quoted
	// handle is not a handle. Go-yaml accepts each refused input.
	refused := map[string]struct {
		input string
		// The message of the error, with its position.
		message string
	}{
		"prefix without a scheme": {
			input:   "%TAG !e! foo/\n---\na: 1\n",
			message: `[1:10] found invalid %TAG prefix "foo/"`,
		},
		"prefix with a scheme that is not a URI scheme": {
			input:   "%TAG !e! $:\n---\na: 1\n",
			message: `[1:10] found invalid %TAG prefix "$:"`,
		},
		"prefix with a rune outside the URI characters": {
			input:   "%TAG !e! tag:a>b:\n---\na: 1\n",
			message: `[1:10] found invalid %TAG prefix "tag:a>b:"`,
		},
		"prefix with a percent sign before letters that are not hex digits": {
			input:   "%TAG !e! tag:x%zz:\n---\na: 1\n",
			message: `[1:10] found invalid %TAG prefix "tag:x%zz:"`,
		},
		"quoted prefix": {
			input:   "%TAG !e! \"tag:x:\"\n---\na: 1\n",
			message: `[1:10] found invalid %TAG prefix "\"tag:x:\""`,
		},
		"rune outside the word characters": {
			input:   "%TAG !é! tag:x:\n---\na: 1\n",
			message: `[1:6] found invalid %TAG handle "!é!"`,
		},
		"underscore": {
			input:   "%TAG !a_b! tag:x:\n---\na: 1\n",
			message: `[1:6] found invalid %TAG handle "!a_b!"`,
		},
		"without the closing indicator": {
			input:   "%TAG !e tag:x:\n---\na: 1\n",
			message: `[1:6] found invalid %TAG handle "!e"`,
		},
		"without the opening indicator": {
			input:   "%TAG e! tag:x:\n---\na: 1\n",
			message: `[1:6] found invalid %TAG handle "e!"`,
		},
		"without indicators": {
			input:   "%TAG e tag:x:\n---\na: 1\n",
			message: `[1:6] found invalid %TAG handle "e"`,
		},
		"indicator inside the name": {
			input:   "%TAG !e!f! tag:x:\n---\na: 1\n",
			message: `[1:6] found invalid %TAG handle "!e!f!"`,
		},
		"three indicators": {
			input:   "%TAG !!! tag:x:\n---\na: 1\n",
			message: `[1:6] found invalid %TAG handle "!!!"`,
		},
		"double-quoted handle": {
			input:   "%TAG \"!e!\" tag:x:\n---\na: !e!x 1\n",
			message: `[1:6] found invalid %TAG handle "\"!e!\""`,
		},
		"single-quoted handle": {
			input:   "%TAG '!e!' tag:x:\n---\na: !e!x 1\n",
			message: `[1:6] found invalid %TAG handle "'!e!'"`,
		},
	}

	accepted := map[string]struct {
		input string
		// The handle of the directive.
		want string
	}{
		"named handle": {
			input: "%TAG !e! tag:x:\n---\na: !e!x 1\n",
			want:  "!e!",
		},
		"named handle with a digit and a hyphen": {
			input: "%TAG !E-9! tag:x:\n---\na: !E-9!x 1\n",
			want:  "!E-9!",
		},
		"primary handle": {
			input: "%TAG ! tag:x:\n---\na: !x 1\n",
			want:  "!",
		},
		"secondary handle": {
			input: "%TAG !! tag:example.com,2000:app/\n---\n!!int 1 - 3\n",
			want:  "!!",
		},
		"line comment after the prefix": {
			input: "%TAG !e! tag:x: # c\n---\na: !e!x 1\n",
			want:  "!e!",
		},
		"two spaces around the handle": {
			input: "%TAG  !e!  tag:x:\n---\na: !e!x 1\n",
			want:  "!e!",
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	parses := func(src string, m yamlparse.Mode) map[string]func() (*ast.File, error) {
		return map[string]func() (*ast.File, error){
			"bytes":          func() (*ast.File, error) { return yamlparse.ParseBytes([]byte(src), m) },
			"scanner tokens": func() (*ast.File, error) { return yamlparse.Parse(yamlscan.Tokenize(src), m) },
		}
	}

	for name, tc := range refused {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := parser.ParseBytes([]byte(tc.input), 0)
			require.NoError(t, err)

			for mode, m := range modes {
				for tokens, parse := range parses(tc.input, m) {
					msg := mode + ", " + tokens

					_, err := parse()

					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, msg)
					assert.True(t, strings.HasPrefix(err.Error(), tc.message), "%s: %s", msg, err.Error())
				}
			}
		})
	}

	for name, tc := range accepted {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for mode, m := range modes {
				for tokens, parse := range parses(tc.input, m) {
					msg := mode + ", " + tokens

					f, err := parse()
					require.NoError(t, err, msg)

					directive, ok := f.Docs[0].Body.(*ast.DirectiveNode)
					require.True(t, ok, msg)
					require.Len(t, directive.Values, 2, msg)
					assert.Equal(t, tc.want, directive.Values[0].String(), msg)
				}
			}
		})
	}
}

func TestParse_RepeatedKeyName(t *testing.T) {
	t.Parallel()

	// The message of a repeated key names the later key by its node. It
	// names an alias by "*" and the name of its anchor, and a scalar by
	// its text without its tag, anchor, or quotes. Go-yaml names the key
	// by its first token, such as "*", "!!str", or "&".
	tcs := map[string]struct {
		input string
		msg   string
	}{
		"alias key in a block mapping": {
			input: "k: &k abc\n*k : 1\n*k : 2\n",
			msg:   `mapping key "*k" already defined at [2:1]`,
		},
		"alias key in a flow mapping": {
			input: "k: &k abc\nm: {*k : 1, *k : 2}\n",
			msg:   `mapping key "*k" already defined at [2:5]`,
		},
		"tagged key in a block mapping": {
			input: "a: 1\n!!str a: 2\n",
			msg:   `mapping key "a" already defined at [1:1]`,
		},
		"anchored key in a block mapping": {
			input: "a: 1\n&x a: 2\n",
			msg:   `mapping key "a" already defined at [1:1]`,
		},
		"quoted key in a block mapping": {
			input: "a: 1\n'a': 2\n",
			msg:   `mapping key "a" already defined at [1:1]`,
		},
		"anchored key in a flow mapping": {
			input: "{a: 1, &x a: 2}\n",
			msg:   `mapping key "a" already defined at [1:2]`,
		},
		"tagged key in a flow mapping": {
			input: "{a: 1, !!str a: 2}\n",
			msg:   `mapping key "a" already defined at [1:2]`,
		},
		"two anchored keys in a flow mapping": {
			input: "{&x a: 1, &y a: 2}\n",
			msg:   `mapping key "a" already defined at [1:2]`,
		},
		"two tagged keys in a flow mapping": {
			input: "{!t a: 1, !t a: 2}\n",
			msg:   `mapping key "a" already defined at [1:2]`,
		},
		"tagged alias key in a block mapping": {
			input: "k: &k abc\n*k : 1\n!!str *k : 2\n",
			msg:   `mapping key "*k" already defined at [2:1]`,
		},
		"implicit alias key after an explicit one in a flow mapping": {
			input: "k: &k abc\nm: {? *k : 1, *k : 2}\n",
			msg:   `mapping key "*k" already defined at [2:5]`,
		},
		// The explicit key "~" repeats the decoded name of "null". The
		// message names the later key, the one that the error points at,
		// not the earlier one.
		"explicit key that repeats the decoded name of an earlier key": {
			input: "? null\n: 1\n? ~\n: 2\n",
			msg:   `mapping key "~" already defined at [1:1]`,
		},
	}

	readings := map[string]func(src string) (*ast.File, error){
		"bytes": func(src string) (*ast.File, error) {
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
				_, err := parse(tc.input)

				var syntaxErr *yaml.SyntaxError

				require.ErrorAs(t, err, &syntaxErr, reading)
				assert.Equal(t, tc.msg, syntaxErr.Message, reading)
			}
		})
	}
}

func TestParse_CommentLinesBetweenTagAndColon(t *testing.T) {
	t.Parallel()

	// Outside a flow collection, comment lines can stand between a tag or
	// an anchor on a line of its own and the ":" of an empty key below it.
	// Each parse mode reads the properties as those of the mapping that
	// the ":" starts, as the parse without comments does. The parse modes
	// that keep comments keep the comment lines in place.
	tcs := map[string]struct {
		input string
		// The text of the file in the parse modes that keep comments. The
		// parse modes without comments give it without its comment lines.
		want string
		// The error of each parse mode, as "[line:column] message".
		err string
	}{
		"local tag": {
			input: "!t\n# c\n: 1\n",
			want:  "!t\n# c\n: 1\n",
		},
		"unreserved secondary tag": {
			input: "!!x\n# c\n: 1\n",
			want:  "!!x\n# c\n: 1\n",
		},
		"anchor": {
			input: "&x\n# c\n: 1\n",
			want:  "&x\n# c\n: 1\n",
		},
		"local tag with a line comment": {
			input: "!t # l\n# c\n: 1\n",
			want:  "!t\n# c\n: 1\n",
		},
		"value with a line comment": {
			input: "!t\n# c\n: 1 # v\n",
			want:  "!t\n# c\n: 1 # v\n",
		},
		// A ":" right of the outer key starts a mapping in its value, also
		// left of the column of the tag.
		"local tag above a colon right of the outer key": {
			input: "a:\n  !t\n# c\n : 1\n",
			want:  "a: !t\n # c\n : 1\n",
		},
		// A secondary scalar tag cannot tag a mapping.
		"string tag": {
			input: "!!str\n# c\n: 1\n",
			err:   "[3:1] value is not allowed in this context",
		},
		"string tag in a nested mapping": {
			input: "a:\n  !!str\n  # c\n  : 1\n",
			err:   "[4:3] value is not allowed in this context",
		},
		"string tag in a sequence entry": {
			input: "- !!str\n  # c\n  : 1\n",
			err:   "[3:3] value is not allowed in this context",
		},
		"null tag": {
			input: "!!null\n# c\n: 1\n",
			err:   "[3:1] value is not allowed in this context",
		},
		"sequence tag": {
			input: "!!seq\n# c\n: 1\n",
			err:   "[3:1] value is not allowed in this context",
		},
		"anchor and string tag": {
			input: "&x !!str\n# c\n: 1\n",
			err:   "[3:1] value is not allowed in this context",
		},
		"string tag with a line comment": {
			input: "!!str # l\n# c\n: 1\n",
			err:   "[3:1] value is not allowed in this context",
		},
		"string tag and a value with a line comment": {
			input: "!!str\n# c\n: 1 # v\n",
			err:   "[3:1] value is not allowed in this context",
		},
		"string tag in a nested mapping and a value with a line comment": {
			input: "a:\n  !!str\n  # c\n  : 1 # v\n",
			err:   "[4:3] value is not allowed in this context",
		},
		// After an earlier pair, the tag cannot belong to the mapping.
		"string tag after a pair": {
			input: "a: 0\n!!str\n# c\n: 1\n",
			err:   "[2:1] non-map value is specified",
		},
		// A ":" at the column of the outer key belongs to the outer
		// mapping. A tag cannot start a mapping there. A local tag holds a
		// null, and a secondary scalar tag takes its default value.
		"local tag above a colon of the outer mapping": {
			input: "a:\n  !t\n# c\n: 1\n",
			want:  "a: !t \n# c\n: 1\n",
		},
		"string tag above a colon of the outer mapping": {
			input: "a:\n  !!str\n# c\n: 1\n",
			want:  "a: !!str \n# c\n: 1\n",
		},
	}

	readings := map[string]struct {
		parse func(src string) (*ast.File, error)
		// The parse keeps comments.
		comments bool
	}{
		"bytes": {
			parse: func(src string) (*ast.File, error) { return yamlparse.ParseBytes([]byte(src), 0) },
		},
		"bytes with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
			},
			comments: true,
		},
		"scanner tokens": {
			parse: func(src string) (*ast.File, error) { return yamlparse.Parse(yamlscan.Tokenize(src), 0) },
		},
		"scanner tokens with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
			},
			comments: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if tc.err != "" {
				for reading, r := range readings {
					_, err := r.parse(tc.input)

					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, reading)

					pos := syntaxErr.Token.Position
					assert.Equal(t, tc.err, fmt.Sprintf("[%d:%d] %s", pos.Line, pos.Column, syntaxErr.Message), reading)
				}

				return
			}

			plain, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			require.NoError(t, err)

			for reading, r := range readings {
				f, err := r.parse(tc.input)
				require.NoError(t, err, reading)

				if !r.comments {
					assert.Equal(t, withoutCommentLines(tc.want), f.String(), reading)

					continue
				}

				assert.Equal(t, tc.want, f.String(), reading)

				// Each pair starts at its ":", as it does without the
				// comment lines.
				assert.Equal(t, mappingValueStarts(plain), mappingValueStarts(f), reading)
			}
		})
	}
}

// withoutCommentLines returns s without its lines that hold only a
// comment, and without the line comments of its other lines.
func withoutCommentLines(s string) string {
	var b strings.Builder

	for line := range strings.Lines(s) {
		text, _, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " #")
		if strings.TrimSpace(text) == "" || strings.HasPrefix(strings.TrimSpace(text), "#") {
			continue
		}

		b.WriteString(text + "\n")
	}

	return b.String()
}

// mappingValueStarts returns the type and the position of the start token
// of each pair of f, in the order of the walk of f.
func mappingValueStarts(f *ast.File) []string {
	var starts []string

	for _, n := range ast.FilterFile(ast.MappingValueType, f) {
		start := n.GetToken()
		starts = append(starts, fmt.Sprintf("%s %d:%d", start.Type, start.Position.Line, start.Position.Column))
	}

	return starts
}

func TestParse_PropertiesBeforeFlowExplicitKey(t *testing.T) {
	t.Parallel()

	// A pair in a flow collection cannot carry node properties before its
	// "?", on the line of the properties or on a later line. The parse
	// fails at the "?". The value of an entry of a flow mapping cannot
	// hold an explicit key at all. So the parse refuses such a value at
	// its first token before it reads the properties.
	const (
		anchorMsg = "mapping keys are not allowed after anchor in a flow collection"
		tagMsg    = "mapping keys are not allowed after tag in a flow collection"
		// The message of a key in the value of a flow mapping entry.
		valueKeyMsg = "a value of a flow mapping cannot hold an explicit key"
		// The parse of a flow mapping refuses properties before the "?" of
		// its first pair before the check reads them.
		flowMapMsg = "could not find flow map content"
	)

	tcs := map[string]struct {
		input string
		// The text of the document, when the input parses.
		want string
		// The message of the error, when the input does not parse.
		msg string
		// The line and the column of the token of the error, counted from
		// 1, in the tokens of the scanner. That token is the "?", or the
		// first token of the value of a flow mapping entry. Go-yaml's
		// lexer puts a "?" after a tag on its line one column left of its
		// place.
		pos string
	}{
		"below a tag": {
			input: "[!t\n ? a : 1]\n",
			msg:   tagMsg,
			pos:   "2:2",
		},
		"below an anchor": {
			input: "[&x\n ? a : 1]\n",
			msg:   anchorMsg,
			pos:   "2:2",
		},
		"without a value below a tag": {
			input: "[!t\n ? a]\n",
			msg:   tagMsg,
			pos:   "2:2",
		},
		"after an anchor": {
			input: "[&x ? a : 1]\n",
			msg:   anchorMsg,
			pos:   "1:5",
		},
		"after an anchor in a later entry": {
			input: "[b, &x ? a : 1]\n",
			msg:   anchorMsg,
			pos:   "1:8",
		},
		"after a tag and an anchor": {
			input: "[!t &x ? a : 1]\n",
			msg:   anchorMsg,
			pos:   "1:8",
		},
		"after a mapping tag": {
			input: "[!!map ? a : 1]\n",
			msg:   tagMsg,
			pos:   "1:8",
		},
		"below a mapping tag": {
			input: "[!!map\n ? a : 1]\n",
			msg:   tagMsg,
			pos:   "2:2",
		},
		"below a set tag": {
			input: "[!!set\n ? a]\n",
			msg:   tagMsg,
			pos:   "2:2",
		},
		"below a verbatim tag": {
			input: "[!<tag:x>\n ? a : 1]\n",
			msg:   tagMsg,
			pos:   "2:2",
		},
		"below an anchor and a tag": {
			input: "[&x !t\n ? a : 1]\n",
			msg:   tagMsg,
			pos:   "2:2",
		},
		"below a tag and an anchor": {
			input: "[!t &x\n ? a : 1]\n",
			msg:   anchorMsg,
			pos:   "2:2",
		},
		"below a tag in a later entry": {
			input: "[b, !t\n ? a : 1]\n",
			msg:   tagMsg,
			pos:   "2:2",
		},
		"below a tag and a comment line": {
			input: "[!t\n # c\n ? a : 1]\n",
			msg:   tagMsg,
			pos:   "3:2",
		},
		"below an anchor and a comment line": {
			input: "[&x\n # c\n ? a : 1]\n",
			msg:   anchorMsg,
			pos:   "3:2",
		},
		"after a tag": {
			input: "[!t ? a : 1]\n",
			msg:   tagMsg,
			pos:   "1:5",
		},
		"after a verbatim tag": {
			input: "[!<tag:x> ? a : 1]\n",
			msg:   tagMsg,
			pos:   "1:11",
		},
		"after an anchor and a tag": {
			input: "[&x !t ? a : 1]\n",
			msg:   tagMsg,
			pos:   "1:8",
		},
		"below a scalar tag": {
			input: "[!!str\n ? a : 1]\n",
			msg:   tagMsg,
			pos:   "2:2",
		},
		// After a scalar tag, the parse of the scalar reads the anchor.
		"after a scalar tag and an anchor": {
			input: "[!!str &x ? a : 1]\n",
			msg:   anchorMsg,
			pos:   "1:11",
		},
		"below a scalar tag and an anchor": {
			input: "[!!str &x\n ? a : 1]\n",
			msg:   anchorMsg,
			pos:   "2:2",
		},
		"after a sequence tag": {
			input: "[!!seq ? a]\n",
			msg:   tagMsg,
			pos:   "1:8",
		},
		"below a sequence tag": {
			input: "[!!seq\n ? a : 1]\n",
			msg:   tagMsg,
			pos:   "2:2",
		},
		"below an ordered mapping tag": {
			input: "[!!omap\n ? a : 1]\n",
			msg:   tagMsg,
			pos:   "2:2",
		},
		"after a tag of a tag directive": {
			input: "%TAG !! tag:example.com,2000:\n---\n[!!t ? a : 1]\n",
			msg:   tagMsg,
			pos:   "3:6",
		},
		"in the value of a pair in a flow sequence after an anchor": {
			input: "[a: &x ? b]\n",
			msg:   anchorMsg,
			pos:   "1:8",
		},
		"in the value of a pair in a flow sequence below a tag": {
			input: "[a: !t\n ? b]\n",
			msg:   tagMsg,
			pos:   "2:2",
		},
		"in the value of a flow mapping entry below a tag": {
			input: "{k: !t\n ? a : 1}\n",
			msg:   valueKeyMsg,
			pos:   "1:5",
		},
		"in the value of a flow mapping entry after an anchor": {
			input: "{k: &x ? a : 1}\n",
			msg:   valueKeyMsg,
			pos:   "1:5",
		},
		"in the value of a flow mapping entry after a scalar tag and an anchor": {
			input: "{k: !!str &x ? a : 1}\n",
			msg:   valueKeyMsg,
			pos:   "1:5",
		},
		"in the value of a flow mapping entry below a tag at the column of the brace": {
			input: "{x: !t\n? a : b, y: c}\n",
			msg:   valueKeyMsg,
			pos:   "1:5",
		},
		"in the value of a flow mapping entry after an anchor before a later entry": {
			input: "{x: &q ? a : b, y: c}\n",
			msg:   valueKeyMsg,
			pos:   "1:5",
		},
		"in the value of a flow mapping entry after a mapping tag": {
			input: "{x: !!map ? a : b, y: c}\n",
			msg:   valueKeyMsg,
			pos:   "1:5",
		},
		"in the value of a flow mapping entry below a tag above the brace": {
			input: "{x: !t\n ? a : b\n}\n",
			msg:   valueKeyMsg,
			pos:   "1:5",
		},
		// The node of an explicit key can hold only properties. A "?"
		// after them fails as well.
		"in the node of an explicit key below a tag": {
			input: "[? !t\n ? a]\n",
			msg:   tagMsg,
			pos:   "2:2",
		},
		"in the node of an explicit key below a tag before a later entry": {
			input: "[? !t\n ? a, b]\n",
			msg:   tagMsg,
			pos:   "2:2",
		},
		"in the node of an explicit key below an anchor": {
			input: "[? &x\n ? a]\n",
			msg:   anchorMsg,
			pos:   "2:2",
		},
		"in the node of an explicit key after an anchor": {
			input: "[? &x ? a]\n",
			msg:   anchorMsg,
			pos:   "1:7",
		},
		"in the node of an explicit key below an anchor and a tag": {
			input: "[? &x !t\n ? a]\n",
			msg:   tagMsg,
			pos:   "2:2",
		},
		"in the node of an explicit key below a tag and a comment line": {
			input: "[? !t\n # c\n ? a]\n",
			msg:   tagMsg,
			pos:   "3:2",
		},
		"in the node of an explicit key below a scalar tag": {
			input: "[? !!str\n ? a]\n",
			msg:   tagMsg,
			pos:   "2:2",
		},
		"in the node of an explicit key of a flow mapping below a tag": {
			input: "{? !t\n ? a}\n",
			msg:   tagMsg,
			pos:   "2:2",
		},
		"in the node of an explicit key of a flow mapping below an anchor": {
			input: "{? &x\n ? a : b}\n",
			msg:   anchorMsg,
			pos:   "2:2",
		},
		// Control: properties before the "?" of the first pair of a flow
		// mapping keep their own refusal.
		"after an anchor in a flow mapping": {
			input: "{&x ? a : 1}\n",
			msg:   flowMapMsg,
			pos:   "1:2",
		},
		"below a tag in a flow mapping": {
			input: "{!t\n ? a : 1}\n",
			msg:   flowMapMsg,
			pos:   "1:2",
		},
		// Control: a "?" without properties before it, and properties
		// after it.
		"without properties": {
			input: "[? a : 1]\n",
			want:  "[ ? a: 1]",
		},
		"with an anchored node": {
			input: "[? &x a : 1]\n",
			want:  "[ ? &x a: 1]",
		},
		"with a tagged node below": {
			input: "[? !t\n a : 1]\n",
			want:  "[ ? !t a: 1]",
		},
		"with an anchor without a node in a flow mapping": {
			input: "{? &x : b}\n",
			want:  "{? &x: b}",
		},
		"with a tag without a node": {
			input: "[? !t : b]\n",
			want:  "[ ? !t : b]",
		},
		// Control: properties without a "?" after them.
		"anchored scalar": {
			input: "[&x a, b]\n",
			want:  "[&x a, b]",
		},
		"anchored scalar below": {
			input: "[&x\n a, b]\n",
			want:  "[&x a, b]",
		},
		"scalar after a scalar tag and an anchor": {
			input: "[!!str &x a, b]\n",
			want:  "[!!str &x a, b]",
		},
		"anchor without a node": {
			input: "[&x, b]\n",
			want:  "[&x, b]",
		},
		"tag without a node": {
			input: "[!t , b]\n",
			want:  "[!t , b]",
		},
		"anchor without a node in a flow mapping entry": {
			input: "{a: &x , b: c}\n",
			want:  "{a: &x, b: c}",
		},
		"tag without a node below": {
			input: "[!t\n]\n",
			want:  "[!t ]",
		},
	}

	readings := map[string]struct {
		parse func(src string) (*ast.File, error)
	}{
		"bytes": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.ParseBytes([]byte(src), 0)
			},
		},
		"scanner tokens": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), 0)
			},
		},
		"scanner tokens with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for reading, r := range readings {
				f, err := r.parse(tc.input)

				if tc.msg != "" {
					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, reading)
					assert.Equal(t, tc.msg, syntaxErr.Message, reading)

					pos := syntaxErr.Token.Position
					assert.Equal(t, tc.pos, fmt.Sprintf("%d:%d", pos.Line, pos.Column), reading)

					continue
				}

				require.NoError(t, err, reading)
				require.Len(t, f.Docs, 1, reading)
				assert.Equal(t, tc.want, f.Docs[0].String(), reading)
			}
		})
	}
}

func TestParse_SecondKeyOfFlowPair(t *testing.T) {
	t.Parallel()

	// The single pair of a flow sequence holds one key, so the parse
	// refuses a second key without a "," before it. The error matches
	// ErrFlowPair. Other refusals with the same message do not.
	const pairMsg = "',' or ']' must be specified"

	tcs := map[string]struct {
		input string
		// The message of the error.
		msg string
		// The line and the column of the token of the error, counted
		// from 1.
		pos string
		// Whether the error matches yamlparse.ErrFlowPair.
		pair bool
	}{
		"key below a value": {
			input: "[a: b\n c: d]\n",
			msg:   pairMsg,
			pos:   "2:2",
			pair:  true,
		},
		"key below a value before another entry": {
			input: "[a: b\n c: d, e]\n",
			msg:   pairMsg,
			pos:   "2:2",
			pair:  true,
		},
		"two keys below a value": {
			input: "[a: b\n c: d\n e: f]\n",
			msg:   pairMsg,
			pos:   "2:2",
			pair:  true,
		},
		"key below a quoted value": {
			input: "[a: 'b'\n c: d]\n",
			msg:   pairMsg,
			pos:   "2:2",
			pair:  true,
		},
		"key below a flow sequence value": {
			input: "[a: [b]\n c: d]\n",
			msg:   pairMsg,
			pos:   "2:2",
			pair:  true,
		},
		"key below a key without a value": {
			input: "[a:\n c: d]\n",
			msg:   pairMsg,
			pos:   "2:2",
			pair:  true,
		},
		"key indented below a key without a value": {
			input: "[a:\n  c: d]\n",
			msg:   pairMsg,
			pos:   "2:3",
			pair:  true,
		},
		"keys indented below a key without a value": {
			input: "[a:\n  c: d\n  e: f]\n",
			msg:   pairMsg,
			pos:   "2:3",
			pair:  true,
		},
		"key indented below a key without a value and a key below it": {
			input: "[a:\n  c: d\n e: f]\n",
			msg:   pairMsg,
			pos:   "2:3",
			pair:  true,
		},
		"key left of a key without a value": {
			input: "[ a:\nc: d]\n",
			msg:   pairMsg,
			pos:   "2:1",
			pair:  true,
		},
		"key at the column of an explicit key without a value": {
			input: "[? a:\n c: d]\n",
			msg:   pairMsg,
			pos:   "2:2",
			pair:  true,
		},
		"key indented below an explicit key without a value": {
			input: "[? a :\n  c: d]\n",
			msg:   pairMsg,
			pos:   "2:3",
			pair:  true,
		},
		"key indented below a key without a value in a block sequence": {
			input: "k:\n  - [a:\n      c: d]\n",
			msg:   pairMsg,
			pos:   "3:7",
			pair:  true,
		},
		"key below a value in a tagged flow sequence": {
			input: "!!seq\n[a: b\n c: d]\n",
			msg:   pairMsg,
			pos:   "3:2",
			pair:  true,
		},
		"key indented below a key without a value in a tagged flow sequence": {
			input: "!!seq\n[a:\n  c: d]\n",
			msg:   pairMsg,
			pos:   "3:3",
			pair:  true,
		},
		"key below a value in an ordered map": {
			input: "!!omap\n[a: b\n c: d]\n",
			msg:   pairMsg,
			pos:   "3:2",
			pair:  true,
		},
		"key below a comment": {
			input: "[a: b\n # c\n c: d]\n",
			msg:   pairMsg,
			pos:   "3:2",
			pair:  true,
		},
		"key below a comment below a key without a value": {
			input: "[a:\n # c\n c: d]\n",
			msg:   pairMsg,
			pos:   "3:2",
			pair:  true,
		},
		"key below an anchored pair": {
			input: "[&x a: b\n c: d]\n",
			msg:   pairMsg,
			pos:   "2:2",
			pair:  true,
		},
		"explicit key below a value": {
			input: "[a: b\n ? c : d]\n",
			msg:   pairMsg,
			pos:   "2:2",
			pair:  true,
		},
		"explicit key on two lines below a value": {
			input: "[a: b\n ? c\n : d]\n",
			msg:   pairMsg,
			pos:   "2:2",
			pair:  true,
		},
		"explicit key below a key without a value": {
			input: "[a:\n ? c : d]\n",
			msg:   pairMsg,
			pos:   "2:2",
			pair:  true,
		},
		"key below the value of an explicit key": {
			input: "[? a : b\n c: d]\n",
			msg:   pairMsg,
			pos:   "2:2",
			pair:  true,
		},
		"key below a value of a nested pair": {
			input: "[a: [x: y\n     z: w]\n c: d]\n",
			msg:   pairMsg,
			pos:   "2:6",
			pair:  true,
		},
		"keys indented below an anchor without a value": {
			input: "[a: &x\n  c: d\n  e: f]\n",
			msg:   pairMsg,
			pos:   "2:3",
			pair:  true,
		},
		"keys indented below a tag without a value": {
			input: "[a: !t\n  c: d\n  e: f]\n",
			msg:   pairMsg,
			pos:   "2:3",
			pair:  true,
		},
		"key indented below an anchor and a tag": {
			input: "[a: &x !t\n  c: d]\n",
			msg:   pairMsg,
			pos:   "2:3",
			pair:  true,
		},
		"anchored key indented below a key without a value": {
			input: "[a:\n  &y c: d]\n",
			msg:   pairMsg,
			pos:   "2:3",
			pair:  true,
		},
		"tagged key below a value": {
			input: "[a: b\n !t c: d]\n",
			msg:   pairMsg,
			pos:   "2:2",
			pair:  true,
		},
		"quoted key below a value": {
			input: "[a: b\n 'c': d]\n",
			msg:   pairMsg,
			pos:   "2:2",
			pair:  true,
		},
		// The tokenizer refuses the "-" as a sequence entry in a flow
		// collection, so the parse refuses the tokens before it reads the
		// key.
		"key below a value before a sequence entry": {
			input: "[a: b\n c: -\n x]\n",
			msg:   "sequence entries are not allowed in a flow collection",
			pos:   "2:5",
		},
		// The key stands left of the first key, so the parse refuses it as
		// an entry without a "," before it.
		"key left of the key of a value": {
			input: "[ a: b\nc: d]\n",
			msg:   pairMsg,
			pos:   "2:1",
		},
		"key below a value in a block sequence": {
			input: "- [a: b\n  c: d]\n",
			msg:   pairMsg,
			pos:   "2:3",
		},
		"entry after a scalar": {
			input: "[x\n y: z]\n",
			msg:   pairMsg,
			pos:   "2:2",
		},
		"sequence entry below a value": {
			input: "[a: b\n - x\n c: d]\n",
			msg:   "non-map value is specified",
			pos:   "2:2",
		},
		"explicit key below an anchor": {
			input: "[a: &x\n  ? c\n  : d]\n",
			msg:   "mapping keys are not allowed after anchor in a flow collection",
			pos:   "2:3",
		},
		// The value of a flow mapping entry cannot hold a key, so the
		// parse refuses the first "?".
		"explicit key in the value of a flow mapping": {
			input: "{k:\n  ? a : 1\n  ? b : 2}\n",
			msg:   "a value of a flow mapping cannot hold an explicit key",
			pos:   "2:3",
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
				_, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), m)

				var syntaxErr *yaml.SyntaxError

				require.ErrorAs(t, err, &syntaxErr, mode)
				assert.Equal(t, tc.msg, syntaxErr.Message, mode)
				assert.Equal(t, syntaxErr.Error(), err.Error(), mode)

				pos := syntaxErr.Token.Position
				assert.Equal(t, tc.pos, fmt.Sprintf("%d:%d", pos.Line, pos.Column), mode)

				if tc.pair {
					require.ErrorIs(t, err, yamlparse.ErrFlowPair, mode)
				} else {
					require.NotErrorIs(t, err, yamlparse.ErrFlowPair, mode)
				}
			}
		})
	}
}

func TestParse_BlockSequenceKeyInBlockMapping(t *testing.T) {
	t.Parallel()

	// The node of an explicit key in a block mapping can be a block
	// sequence. The sequence starts on the line of the "?", on a later
	// line right of the "?", or on a later line at its column. A ":" at
	// the column of the "?" takes the value of the key. Go-yaml refuses
	// each input. Go-yaml's ast package prints the ":" of such a key on
	// the last line of the key, so want holds that text.
	tcs := map[string]struct {
		input string
		// The text of the document, when the input parses.
		want string
		// The text of the document in the named readings, where it differs
		// from want.
		readingWant map[string]string
		// The message of the error, when the input does not parse.
		msg string
	}{
		"sequence of two entries": {
			input: "? - a\n  - b\n: c\n",
			want:  "?   - a\n  - b: c",
		},
		"sequence of one entry": {
			input: "? - a\n: c\n",
			want:  "?   - a: c",
		},
		"with a block sequence as the value": {
			input: "? - a\n  - b\n:\n  - c\n",
			want:  "?   - a\n  - b:\n  - c",
		},
		"in a nested block mapping": {
			input: "v:\n  ? - a\n  b: 2\n",
			want:  "v:\n  ?     - a:\n  b: 2",
		},
		"in a block sequence": {
			input: "- ? - a\n    - b\n  : c\n",
			want:  "- ?     - a\n    - b: c",
		},
		"sequence at the column of the indicator": {
			input: "? \n- a\n: b\n",
			want:  "? - a: b",
		},
		"sequence below an indicator before a line break": {
			input: "?\n  - a\n  - b\n: c\n",
			want:  "?   - a\n  - b: c",
		},
		"sequence at the column of an indicator before a line break": {
			input: "?\n- a\n- b\n:\n- c\n",
			want:  "? - a\n- b:\n- c",
		},
		"comment line before the colon": {
			input: "? - a\n# c\n: b\n",
			want:  "?   - a: b",
			readingWant: map[string]string{
				"bytes with comments":          "?   - a: b # c",
				"scanner tokens with comments": "?   - a: b # c",
			},
		},
		"comment line above a sequence right of the indicator": {
			input: "? \n# c\n  - a\n: 1\n",
			want:  "?   - a: 1",
			readingWant: map[string]string{
				"bytes with comments":          "?   # c\n  - a: 1",
				"scanner tokens with comments": "?   # c\n  - a: 1",
			},
		},
		"comment line above a sequence at the column of the indicator": {
			input: "? \n# c\n- a\n: 1\n",
			want:  "? - a: 1",
			readingWant: map[string]string{
				"bytes with comments":          "? # c\n- a: 1",
				"scanner tokens with comments": "? # c\n- a: 1",
			},
		},
		// The tree drops a comment on the line of the "?".
		"comment on the line of the indicator": {
			input: "? # x\n  - a\n: c\n",
			want:  "?   - a: c",
		},
		"without a colon before a pair": {
			input: "? - a\n  - b\nc: d\n",
			want:  "?   - a\n  - b:\nc: d",
		},
		"folded value below the colon": {
			input: "? - a\n: >\n  b\n",
			want:  "?   - a: >\n  b",
		},
		"sequence of a pair": {
			input: "? - a: b\n: c\n",
			want:  "?   - a: b: c",
		},
		"sequence key in a sequence key": {
			input: "? - a\n  - ? - b\n    : c\n: d\n",
			want:  "?   - a\n  - ?       - b: c: d",
		},
		// YAML refuses an entry left of the first entry of the sequence.
		"entry left of the sequence": {
			input: "? - a\n- b\n: c\n",
			msg:   "non-map value is specified",
		},
		// YAML puts the ":" of an explicit key at the indent of the
		// mapping.
		"colon right of the indicator": {
			input: "? - a\n  - b\n  : c\n",
			msg:   "value is not allowed in this context",
		},
		"colon right of the indicator below a sequence on a later line": {
			input: "? \n  - a\n  : b\n",
			msg:   "value is not allowed in this context",
		},
		// A tag or an anchor on a block sequence key does not let the key
		// take a ":" right of the "?".
		"colon right of the indicator below a tagged sequence": {
			input: "? !t\n- a\n : c\n",
			msg:   "value is not allowed in this context",
		},
		"colon right of the indicator below an anchored sequence": {
			input: "? &x\n- a\n : c\n",
			msg:   "value is not allowed in this context",
		},
		// YAML does not let a compact sequence carry node properties.
		"anchored sequence on the line of the indicator": {
			input: "? &x - a\n  - b\n: c\n",
			msg:   "sequence entries are not allowed after anchor on the same line",
		},
	}

	readings := map[string]func(src string) (*ast.File, error){
		"bytes": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), 0)
		},
		"bytes with comments": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
		},
		"scanner tokens": func(src string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), 0)
		},
		"scanner tokens with comments": func(src string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := parser.ParseBytes([]byte(tc.input), 0)
			require.Error(t, err)

			for reading, parse := range readings {
				f, err := parse(tc.input)

				if tc.msg != "" {
					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, reading)
					assert.Equal(t, tc.msg, syntaxErr.Message, reading)

					continue
				}

				want := tc.want
				if rw, ok := tc.readingWant[reading]; ok {
					want = rw
				}

				require.NoError(t, err, reading)
				require.Len(t, f.Docs, 1, reading)
				assert.Equal(t, want, f.Docs[0].String(), reading)
			}
		})
	}
}

func TestParse_PropertiesAboveBlockSequenceKeyAtColumn(t *testing.T) {
	t.Parallel()

	// Anchors and tags can stand on the line of the "?" of a block
	// mapping, or on later lines right of its column. They belong to the
	// block sequence below them when its "-" stands on a later line at the
	// column of the "?". Go-yaml reads such a tag on a null key, with the
	// sequence as its value, and it refuses such an anchor. Go-yaml's ast
	// package prints the ":" of such a key on the last line of the key, so
	// want holds that text.
	tcs := map[string]struct {
		input string
		// The text of the document.
		want string
		// The text of the document in the named readings, where it differs
		// from want.
		readingWant map[string]string
		// The text of the document in go-yaml's reading, when go-yaml
		// accepts the input.
		upstream string
	}{
		"tag": {
			input:    "? !t\n- a\n",
			want:     "? !t\n- a:",
			upstream: "? !t :\n- a",
		},
		"tag and anchor": {
			input:    "? !t &x\n- a\n",
			want:     "? !t &x\n- a:",
			upstream: "? !t : &x\n- a",
		},
		"anchor and tag": {
			input: "? &x !t\n- a\n",
			want:  "? &x !t\n- a:",
		},
		"anchor": {
			input: "? &x\n- a\n",
			want:  "? &x\n- a:",
		},
		"sequence tag": {
			input:    "? !!seq\n- a\n",
			want:     "? !!seq\n- a:",
			upstream: "? !!seq :\n- a",
		},
		"tag with a value": {
			input: "? !t\n- a\n: b\n",
			want:  "? !t\n- a: b",
		},
		"anchor with a value": {
			input: "? &x\n- a\n: b\n",
			want:  "? &x\n- a: b",
		},
		"sequence of two entries": {
			input:    "? !t\n- a\n- b\n",
			want:     "? !t\n- a\n- b:",
			upstream: "? !t :\n- a\n- b",
		},
		"without a colon before a pair": {
			input:    "? !t\n- a\nb: c\n",
			want:     "? !t\n- a:\nb: c",
			upstream: "? !t :\n- a\nb: c",
		},
		"in a nested block mapping": {
			input:    "x:\n  ? !t\n  - a\n",
			want:     "x:\n  ? !t\n  - a:",
			upstream: "x:\n  ? !t :\n  - a",
		},
		"in a block sequence": {
			input:    "- ? !t\n  - a\n",
			want:     "- ? !t\n  - a:",
			upstream: "- ? !t :\n  - a",
		},
		"comment line above the sequence": {
			input:    "? !t\n# c\n- a\n",
			want:     "? !t\n- a:",
			upstream: "? !t :\n- a",
			readingWant: map[string]string{
				"bytes with comments":          "? !t\n# c\n- a:",
				"scanner tokens with comments": "? !t\n# c\n- a:",
			},
		},
		// Go-yaml's ast package prints a tag node without its comment.
		"comment after the tag": {
			input:    "? !t # c\n- a\n",
			want:     "? !t\n- a:",
			upstream: "? !t :\n- a",
		},
		"comment after the anchor": {
			input: "? &x # c\n- a\n",
			want:  "? &x\n- a:",
			readingWant: map[string]string{
				"bytes with comments":          "? &x # c\n- a:",
				"scanner tokens with comments": "? &x # c\n- a:",
			},
		},
		"tag below the indicator": {
			input: "? \n  !t\n- a\n: b\n",
			want:  "? !t\n- a: b",
		},
		"tag above an anchor line": {
			input: "? !t\n  &x\n- a\n: b\n",
			want:  "? !t &x\n- a: b",
		},
		"anchor above a tag line": {
			input: "? &x\n  !t\n- a\n: b\n",
			want:  "? &x !t\n- a: b",
		},
		"anchor below the indicator": {
			input: "? \n  &x\n- a\n: b\n",
			want:  "? &x\n- a: b",
		},
		"tag below the indicator without a colon": {
			input:    "? \n  !t\n- a\n",
			want:     "? !t\n- a:",
			upstream: "? !t :\n- a",
		},
		"comment line before the colon": {
			input: "? !t\n- a\n# c\n: b\n",
			want:  "? !t\n- a: b",
			readingWant: map[string]string{
				"bytes with comments":          "? !t\n- a\n# c: b",
				"scanner tokens with comments": "? !t\n- a\n# c: b",
			},
		},
	}

	readings := map[string]func(src string) (*ast.File, error){
		"bytes": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), 0)
		},
		"bytes with comments": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
		},
		"scanner tokens": func(src string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), 0)
		},
		"scanner tokens with comments": func(src string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			upstream, err := parser.ParseBytes([]byte(tc.input), 0)
			if tc.upstream == "" {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				require.Len(t, upstream.Docs, 1)
				assert.Equal(t, tc.upstream, upstream.Docs[0].String())
			}

			for reading, parse := range readings {
				want := tc.want
				if rw, ok := tc.readingWant[reading]; ok {
					want = rw
				}

				f, err := parse(tc.input)
				require.NoError(t, err, reading)
				require.Len(t, f.Docs, 1, reading)
				assert.Equal(t, want, f.Docs[0].String(), reading)
			}
		})
	}
}

func TestParse_UnreservedSecondaryTag(t *testing.T) {
	t.Parallel()

	// A secondary tag with a name that go-yaml does not reserve, such as
	// "!!x", takes the places of a primary tag such as "!t". So it tags
	// the key that follows it. Go-yaml leaves such a tag alone. It refuses
	// the tag before the key of a flow mapping. It puts the tag of a key
	// of a block mapping or of a single pair on the mapping. It puts the
	// tag after a "?" on a null key.
	tcs := map[string]struct {
		input string
		// The nodes of the file, as nodesOf lists them, when the input
		// parses.
		want []string
		// The nodes that hold a comment in the parse with comments, as
		// commentedNodes lists them.
		comments []string
		// The message of the error, when the input does not parse.
		msg string
	}{
		"key of a flow mapping": {
			input: "{!!x a: 1}\n",
			want:  propertiesPair("{", "Tag !!x", "String a", "Integer 1"),
		},
		"key before a pair": {
			input: "{!!x a: 1, b: 2}\n",
			want: append(
				propertiesPair("{", "Tag !!x", "String a", "Integer 1"),
				"MappingValue :", "String b", "Integer 2",
			),
		},
		"key after a pair": {
			input: "{c: d, !!x a: 1}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "String c", "String d",
				"MappingValue :", "Tag !!x", "String a", "Integer 1",
			},
		},
		"quoted key with a longer name": {
			input: "{!!foo \"a\": 1}\n",
			want:  propertiesPair("{", "Tag !!foo", "String a", "Integer 1"),
		},
		"explicit key of a flow mapping": {
			input: "{? !!x a : 1}\n",
			want:  propertiesPair("{", "MappingKey ?", "Tag !!x", "String a", "Integer 1"),
		},
		"explicit key on a later line": {
			input: "{? !!x\n a : 1}\n",
			want:  propertiesPair("{", "MappingKey ?", "Tag !!x", "String a", "Integer 1"),
		},
		"implicit key on a later line": {
			input: "{!!x\n a: b}\n",
			want:  propertiesPair("{", "Tag !!x", "String a", "String b"),
		},
		"implicit key below a comment line": {
			input:    "{!!x\n # c\n a: b}\n",
			want:     propertiesPair("{", "Tag !!x", "String a", "String b"),
			comments: []string{"String a: # c"},
		},
		"key before a line comment": {
			input:    "{!!x a: 1} # c\n",
			want:     propertiesPair("{", "Tag !!x", "String a", "Integer 1"),
			comments: []string{"Mapping {: # c"},
		},
		"tag and anchor of a key": {
			input: "{!!x &k a: 1}\n",
			want:  propertiesPair("{", "Tag !!x", "Anchor &", "String k", "String a", "Integer 1"),
		},
		"anchor and tag of a key": {
			input: "{&k !!x a: 1}\n",
			want:  propertiesPair("{", "Anchor &", "String k", "Tag !!x", "String a", "Integer 1"),
		},
		"integer key": {
			input: "{!!x 1: 2}\n",
			want:  propertiesPair("{", "Tag !!x", "String 1", "Integer 2"),
		},
		"key of a block mapping": {
			input: "!!x a: 1\n",
			want:  []string{"Document :", "Mapping :", "MappingValue :", "Tag !!x", "String a", "Integer 1"},
		},
		"tag and anchor of a key of a block mapping": {
			input: "!!x &k a: 1\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "Tag !!x", "Anchor &", "String k",
				"String a", "Integer 1",
			},
		},
		"key of a single pair": {
			input: "[!!x a: 1]\n",
			want:  propertiesPair("[", "Tag !!x", "String a", "Integer 1"),
		},
		"explicit key of a single pair on a later line": {
			input: "[? !!x\n a]\n",
			want: []string{
				"Document [", "Sequence [", "Mapping !!x", "MappingValue !!x", "MappingKey ?",
				"Tag !!x", "String a", "Null null",
			},
		},
		"key without content": {
			input: "{!!x : 1}\n",
			want:  propertiesPair("{", "Tag !!x", "Null null", "Integer 1"),
		},
		"explicit key after the tag on its line": {
			input: "!!x ? a\n",
			msg:   "mapping keys are not allowed after tag on the same line",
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

				if tc.msg != "" {
					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, mode)
					assert.Equal(t, tc.msg, syntaxErr.Message, mode)

					continue
				}

				require.NoError(t, err, mode)
				assert.Equal(t, tc.want, nodesOf(f), mode)

				if m == yamlparse.ParseComments {
					assert.Equal(t, tc.comments, commentedNodes(f), mode)
				}
			}
		})
	}
}

// TestParse_BlockMappingAllocations checks that the bytes that the parse
// of a block mapping allocates grow in proportion to its pairs. Go-yaml's
// parser copies the pairs after each pair into the mapping of that pair.
// Four times the pairs then take more than ten times the bytes. The test
// counts the allocations of the whole process, so it does not run in
// parallel.
//
//nolint:paralleltest // See above.
func TestParse_BlockMappingAllocations(t *testing.T) {
	tcs := map[string]struct {
		// The text of one entry of the mapping, with the number of the
		// entry as its only argument. Each entry holds two pairs.
		entry string
	}{
		"scalar values": {
			entry: "p%[1]d: a\nq%[1]d: 1\n",
		},
		"comment lines between pairs": {
			entry: "p%[1]d: a\n# l\nq%[1]d: 1\n",
		},
		"anchored tagged flow sequences above comment lines": {
			entry: "p%[1]d: !!str &k%[1]d [1]\n# l\nq%[1]d: 1\n",
		},
	}

	for name, tc := range tcs {
		//nolint:paralleltest // See above.
		t.Run(name, func(t *testing.T) {
			allocated := func(count int) uint64 {
				var b strings.Builder

				for i := range count {
					fmt.Fprintf(&b, tc.entry, i)
				}

				tks := yamlscan.Tokenize(b.String())

				var (
					f   *ast.File
					err error
				)

				got := yamltest.AllocatedBytes(func() {
					f, err = yamlparse.Parse(tks, yamlparse.ParseComments)
				})

				require.NoError(t, err)
				require.Len(t, f.Docs, 1)

				m, ok := f.Docs[0].Body.(*ast.MappingNode)
				require.True(t, ok, "body %T", f.Docs[0].Body)
				require.Len(t, m.Values, 2*count)

				return got
			}

			small, large := allocated(500), allocated(2000)

			// Four times the entries take about four times the bytes.
			assert.Less(t, large, 6*small, "bytes for 500 entries: %d, for 2000: %d", small, large)
		})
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

func TestParse_LeadingCommaInFlowMappingRefused(t *testing.T) {
	t.Parallel()

	// A flow mapping holds an entry before its first ",". So the copy
	// refuses a "," right after the "{", as both parses refuse one right
	// after the "[" of a flow sequence. Go-yaml reads "{, a: 1}" as {a: 1}
	// and "{,}" as {}.
	tcs := map[string]struct {
		input string
		// The position of the error, as line:column.
		pos string
	}{
		"before an entry": {
			input: "{, a: 1}\n",
			pos:   "1:2",
		},
		"without an entry": {
			input: "{,}\n",
			pos:   "1:2",
		},
		"after a space": {
			input: "{ , a: 1}\n",
			pos:   "1:3",
		},
		"in a value of a block mapping": {
			input: "a: {, b: 1}\n",
			pos:   "1:5",
		},
		"in a flow sequence": {
			input: "[{, a: 1}]\n",
			pos:   "1:3",
		},
		"below a comment": {
			input: "{ # c\n, a: 1}\n",
			pos:   "2:1",
		},
		"before a comment": {
			input: "{, # d\n}\n",
			pos:   "1:2",
		},
	}

	parses := map[string]func(src string, mode yamlparse.Mode) (*ast.File, error){
		"bytes": func(src string, mode yamlparse.Mode) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), mode)
		},
		"tokens": func(src string, mode yamlparse.Mode) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), mode)
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for parse, fn := range parses {
				for mode, m := range modes {
					_, err := fn(tc.input, m)

					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, "%s, %s", parse, mode)
					assert.Equal(t, "expected map entry, but found ','", syntaxErr.Message, "%s, %s", parse, mode)
					assert.Equal(t, ",", syntaxErr.Token.Value, "%s, %s", parse, mode)

					p := syntaxErr.Token.Position
					assert.Equal(t, tc.pos, fmt.Sprintf("%d:%d", p.Line, p.Column), "%s, %s", parse, mode)
				}
			}
		})
	}
}

func TestParse_CommaAfterEntryInFlowMappingKept(t *testing.T) {
	t.Parallel()

	// A "," after an entry of a flow mapping keeps parsing, also when it
	// is the last token before the "}".
	tcs := map[string]struct {
		input string
		want  string
	}{
		"trailing comma": {
			input: "{a: 1,}\n",
			want:  "{a: 1}",
		},
		"trailing comma before a comment": {
			input: "{a: 1, # d\n}\n",
			want:  "{a: 1}",
		},
		"between entries": {
			input: "{a: 1, b: 2}\n",
			want:  "{a: 1, b: 2}",
		},
		"empty mapping": {
			input: "{}\n",
			want:  "{}",
		},
		"after an explicit key": {
			input: "{? a, b: 1}\n",
			want:  "{? a:, b: 1}",
		},
		"after a flow collection key": {
			input: "{[a]: 1, b: 2}\n",
			want:  "{? [a]: 1, b: 2}",
		},
		"after a secondary tag without content": {
			input: "{!!str , a: b}\n",
			want:  "{!!str :, a: b}",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), 0)
			require.NoError(t, err)
			require.Len(t, f.Docs, 1)
			assert.Equal(t, tc.want, f.Docs[0].String())
		})
	}
}

func TestParse_CompactMappingKeyInBlockMapping(t *testing.T) {
	t.Parallel()

	// The node of an explicit key in a block mapping can be a compact
	// mapping, on the line of the "?" or on a later line right of it. A
	// ":" at the column of the "?" takes the value of the key. Go-yaml
	// reads the first key of the mapping as the node of the explicit key,
	// and its value as the value of that key. Go-yaml's ast package prints
	// the ":" of an explicit key on the last line of its node, so want
	// holds that text.
	tcs := map[string]struct {
		input string
		// The text of the file, when the input parses.
		want string
		// The message of the error, when the input does not parse.
		msg string
	}{
		"under a key above a key": {
			input: "v:\n  ? c: d\n  b: 2\n",
			want:  "v:\n  ?     c: d:\n  b: 2\n",
		},
		"without a value": {
			input: "? c: d\n",
			want:  "?   c: d:\n",
		},
		"without a value above a key": {
			input: "? c: d\nb: 2\n",
			want:  "?   c: d:\nb: 2\n",
		},
		"of two entries without a value": {
			input: "? c: d\n  e: f\n",
			want:  "?   c: d\n  e: f:\n",
		},
		"with a value": {
			input: "? c: d\n: e\n",
			want:  "?   c: d: e\n",
		},
		"in a sequence entry": {
			input: "- ? c: d\n  : e\n",
			want:  "- ?     c: d: e\n",
		},
		"of two entries": {
			input: "? c: d\n  e: f\n: g\n",
			want:  "?   c: d\n  e: f: g\n",
		},
		"spec example 8.19": {
			input: "- sun: yellow\n- ? earth: blue\n  : moon: white\n",
			want:  "- sun: yellow\n- ?     earth: blue:\n    moon: white\n",
		},
		"with an anchored key": {
			input: "? &k a: b\n: c\n",
			want:  "?   &k a: b: c\n",
		},
		"with a tagged key": {
			input: "? !t a: b\n: c\n",
			want:  "?   !t a: b: c\n",
		},
		"with a quoted key": {
			input: "? 'a': b\n: c\n",
			want:  "?   'a': b: c\n",
		},
		"with an alias key": {
			input: "? *a : b\n: c\n",
			want:  "?   *a: b: c\n",
		},
		"with a comment line before the colon": {
			input: "? a: b\n# c\n: d\n",
			want:  "?   a: b: d\n",
		},
		"with a flow sequence value": {
			input: "? a: [b]\n: c\n",
			want:  "?   a: [b]: c\n",
		},
		"with a block mapping value": {
			input: "? a: b\n  c:\n    d: e\n: f\n",
			want:  "?   a: b\n  c:\n    d: e: f\n",
		},
		"below the indicator": {
			input: "? \n  c: d\n: e\n",
			want:  "?   c: d: e\n",
		},
		"below the indicator before a line break": {
			input: "?\n  c: d\n: e\n",
			want:  "?   c: d: e\n",
		},
		"below a comment line below the indicator": {
			input: "? \n  # c\n  a: b\n: d\n",
			want:  "?   a: b: d\n",
		},
		// YAML puts the ":" of an explicit key at the indent of the
		// mapping.
		"with a colon right of the indicator": {
			input: "? a: b\n : c\n",
			msg:   "value is not allowed in this context",
		},
		// A ":" at the column of the compact mapping starts a pair of that
		// mapping with an empty key.
		"with an empty key at the column of the mapping": {
			input: "? a: b\n  : c\n",
			want:  "?   a: b\n  : c:\n",
		},
		"with an empty key at the column of the mapping and a value": {
			input: "? a: b\n  : c\n: d\n",
			want:  "?   a: b\n  : c: d\n",
		},
		// A block scalar holds content right of the column of its key.
		"with a block scalar value without content": {
			input: "? a: |\n  x\n: c\n",
			msg:   "non-map value is specified",
		},
		"above an entry at the column of the indicator": {
			input: "? a: b\n- x\n: c\n",
			msg:   "non-map value is specified",
		},
		// An anchor on the line of the "?" anchors the compact mapping on
		// a later line.
		"below an anchor on the line of the indicator": {
			input: "? &k\n  a: b\n: c\n",
			want:  "? &k\n  a: b: c\n",
		},
		// The first key can be a "<<" merge key. Go-yaml reads the "?" and
		// the "<<" as one key, so it merges {a: 1} into the outer mapping,
		// or it refuses the ":" of the explicit key.
		"with a merge key": {
			input: "? <<: {a: 1}\n: c\n",
			want:  "?   <<: {a: 1}: c\n",
		},
		"with a merge key without a value": {
			input: "? <<: {a: 1}\n",
			want:  "?   <<: {a: 1}:\n",
		},
		"with a merge key below the indicator": {
			input: "? \n  <<: {a: 1}\n: c\n",
			want:  "?   <<: {a: 1}: c\n",
		},
		"with a merge key below an anchor on the line of the indicator": {
			input: "? &k\n  <<: {a: 1}\n: c\n",
			want:  "? &k\n  <<: {a: 1}: c\n",
		},
		"with a merge key below a tag on the line of the indicator": {
			input: "? !!map\n  <<: {a: 1}\n: c\n",
			want:  "? !!map\n  <<: {a: 1}: c\n",
		},
		// Control: as in go-yaml, no key starts after the ":" of a pair on
		// its line.
		"as a value": {
			input: "a: ? b: c\n",
			msg:   "mapping value is not allowed in this context",
		},
	}

	readings := map[string]struct {
		parse func(src string) (*ast.File, error)
		// The parse keeps the comments.
		comments bool
	}{
		"bytes": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.ParseBytes([]byte(src), 0)
			},
		},
		"scanner tokens": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), 0)
			},
		},
		"scanner tokens with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
			},
			comments: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for reading, r := range readings {
				f, err := r.parse(tc.input)

				if tc.msg != "" {
					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, reading)
					assert.Equal(t, tc.msg, syntaxErr.Message, reading)

					continue
				}

				require.NoError(t, err, reading)

				if !r.comments {
					assert.Equal(t, tc.want, f.String(), reading)

					continue
				}

				// The parse with comments keeps them in the text, so it
				// must find the nodes of the parse without them.
				plain, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), 0)
				require.NoError(t, err, reading)
				assert.Equal(t, nodesOf(plain), nodesOf(f), reading)
			}
		})
	}
}

func TestParse_ExplicitKeyNodeOfExplicitKeyInBlockMapping(t *testing.T) {
	t.Parallel()

	// The node of an explicit key in a block mapping can be a block
	// mapping whose first key is an explicit key. That inner key stands on
	// the line of the "?" or on a later line right of it. A ":" at the
	// column of the outer "?" takes the value of the outer key. Go-yaml
	// groups the outer "?" with the inner one, and it refuses the inner
	// "?" as a scalar.
	tcs := map[string]struct {
		input string
		// The text of the file, when the input parses.
		want string
		// The message of the error, when the input does not parse.
		msg string
	}{
		"without a value": {
			input: "? ? a\n",
			want:  "?   ? a::\n",
		},
		"with a value": {
			input: "? ? a\n: b\n",
			want:  "?   ? a:: b\n",
		},
		"with a value of the inner key": {
			input: "? ? a\n  : b\n: c\n",
			want:  "?   ? a: b: c\n",
		},
		"in a sequence entry": {
			input: "- ? ? a\n",
			want:  "- ?     ? a::\n",
		},
		"in a nested mapping": {
			input: "a:\n  ? ? b\n",
			want:  "a:\n  ?     ? b::\n",
		},
		"as the value of an explicit key": {
			input: "? a\n: ? ? b\n",
			want:  "? a:\n  ?     ? b::\n",
		},
		"below the indicator": {
			input: "? \n  ? a\n",
			want:  "?   ? a::\n",
		},
		"below the indicator with a value": {
			input: "? \n  ? a\n: b\n",
			want:  "?   ? a:: b\n",
		},
		"below the indicator with another value": {
			input: "? \n  ? a\n: c\n",
			want:  "?   ? a:: c\n",
		},
		"of a flow sequence": {
			input: "? ? [a]\n",
			want:  "?   ? [a]::\n",
		},
		"of a flow sequence with a value": {
			input: "? ? [a]\n: b\n",
			want:  "?   ? [a]:: b\n",
		},
		"with a comment line before the colon": {
			input: "? ? a\n# c\n: b\n",
			want:  "?   ? a:: b\n",
		},
		"of a flow sequence with a comment line before the colon": {
			input: "? ? [a]\n# c\n: b\n",
			want:  "?   ? [a]:: b\n",
		},
		"nested twice": {
			input: "? ? ? a\n",
			want:  "?   ?     ? a:::\n",
		},
		"nested twice with a value": {
			input: "? ? ? a\n: b\n",
			want:  "?   ?     ? a::: b\n",
		},
		"of two keys": {
			input: "? ? a\n  ? b\n: c\n",
			want:  "?   ? a:\n  ? b:: c\n",
		},
		"below the indicator with a value of the inner key": {
			input: "? \n  ? a\n  : b\n: c\n",
			want:  "?   ? a: b: c\n",
		},
		"of a compact mapping": {
			input: "? ? a: b\n",
			want:  "?   ?     a: b::\n",
		},
		"of a block sequence": {
			input: "? ? - a\n: b\n",
			want:  "?   ?     - a:: b\n",
		},
		"below the indicator before a line break": {
			input: "?\n  ? a\n: c\n",
			want:  "?   ? a:: c\n",
		},
		// A ":" left of the "?" of a key belongs to an outer mapping, and
		// it starts a pair with an empty key there.
		"of a flow sequence in a nested mapping above a colon left of it": {
			input: "a:\n  ? [x]\n: b\n",
			want:  "a:\n  ? [x]:\n: b\n",
		},
		"of a flow sequence in a sequence entry above a colon left of it": {
			input: "- ? [a]\n: b\n",
			msg:   "value is not allowed in this context",
		},
		"without a node in a nested mapping above a colon left of it": {
			input: "x:\n  ? \n: b\n",
			want:  "x:\n  ? :\n: b\n",
		},
		"without a node in a sequence entry above a colon left of it": {
			input: "- ? \n: b\n",
			msg:   "value is not allowed in this context",
		},
	}

	readings := map[string]struct {
		parse func(src string) (*ast.File, error)
		// The parse keeps the comments.
		comments bool
	}{
		"bytes": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.ParseBytes([]byte(src), 0)
			},
		},
		"scanner tokens": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), 0)
			},
		},
		"scanner tokens with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
			},
			comments: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for reading, r := range readings {
				f, err := r.parse(tc.input)

				if tc.msg != "" {
					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, reading)
					assert.Equal(t, tc.msg, syntaxErr.Message, reading)

					continue
				}

				require.NoError(t, err, reading)

				if !r.comments {
					assert.Equal(t, tc.want, f.String(), reading)

					continue
				}

				// The parse with comments keeps them in the text, so it
				// must find the nodes of the parse without them.
				plain, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), 0)
				require.NoError(t, err, reading)
				assert.Equal(t, nodesOf(plain), nodesOf(f), reading)
			}
		})
	}
}

func TestParse_PropertiesAboveExplicitKeyNodeOfExplicitKey(t *testing.T) {
	t.Parallel()

	// The tags and the anchors of an explicit key in a block mapping can
	// stand above a block mapping whose first key is an explicit key. The
	// properties belong to that mapping, and a ":" at the column of the
	// outer "?" takes the value of the outer key. The inner "?" stands on
	// a later line than the last property. Go-yaml puts a tag there on a
	// null key, and it refuses an anchor with "could not find anchor
	// value".
	tcs := map[string]struct {
		input string
		// The text of the file, when the input parses.
		want string
		// The input does not parse.
		err bool
	}{
		"tag": {
			input: "? !t\n  ? a\n: c\n",
			want:  "? !t\n  ? a:: c\n",
		},
		"anchor": {
			input: "? &x\n  ? a\n: c\n",
			want:  "? &x\n  ? a:: c\n",
		},
		"tag without a value": {
			input: "? !t\n  ? a\n",
			want:  "? !t\n  ? a::\n",
		},
		"anchor without a value": {
			input: "? &x\n  ? a\n",
			want:  "? &x\n  ? a::\n",
		},
		"tag and anchor": {
			input: "? !t &x\n  ? a\n: c\n",
			want:  "? !t &x\n  ? a:: c\n",
		},
		"anchor on a line below the tag": {
			input: "? !t\n  &x\n  ? a\n: c\n",
			want:  "? !t &x\n  ? a:: c\n",
		},
		"comment line between the tag and the mapping": {
			input: "? !t\n  # c\n  ? a\n: c\n",
			want:  "? !t\n  ? a:: c\n",
		},
		"tag below the indicator": {
			input: "? \n  !t\n  ? a\n: c\n",
			want:  "? !t\n  ? a:: c\n",
		},
		"map tag": {
			input: "? !!map\n  ? a\n: c\n",
			want:  "? !!map\n  ? a:: c\n",
		},
		"tag above two keys": {
			input: "? !t\n  ? a\n  ? b\n: c\n",
			want:  "? !t\n  ? a:\n  ? b:: c\n",
		},
		"tag above a key with a value": {
			input: "? !t\n  ? a\n  : b\n: c\n",
			want:  "? !t\n  ? a: b: c\n",
		},
		"tag in a nested mapping": {
			input: "x:\n  ? !t\n    ? a\n  : c\n",
			want:  "x:\n  ? !t\n    ? a:: c\n",
		},
		"tag in a sequence entry": {
			input: "- ? !t\n    ? a\n  : c\n",
			want:  "- ? !t\n    ? a:: c\n",
		},
		"anchor with an alias": {
			input: "? &x\n  ? a\n: c\nd: *x\n",
			want:  "? &x\n  ? a:: c\nd: *x\n",
		},
		"tag above a flow sequence key with a value": {
			input: "k:\n  ? !t\n    ? [a]\n    : b\n  : c\n",
			want:  "k:\n  ? !t\n    ? [a]: b: c\n",
		},
		"tag above a flow sequence key with a value at a deeper column": {
			input: "? !t\n     ? [a]\n     : b\n: c\n",
			want:  "? !t\n     ? [a]: b: c\n",
		},
		"anchor above a flow sequence key with a value at a deeper column": {
			input: "? &x\n      ? [a]\n      : b\n: c\n",
			want:  "? &x\n      ? [a]: b: c\n",
		},
		"comment line before the colon": {
			input: "? !t\n  ? a\n# c\n: d\n",
			want:  "? !t\n  ? a:: d\n",
		},
		"tag of the inner key above another mapping": {
			input: "? !t\n  ? !u\n    ? a\n: c\n",
			want:  "? !t\n  ? !u\n    ? a::: c\n",
		},
		"tag above an inner key of an inner key": {
			input: "? !t\n  ? ? a\n: c\n",
			want:  "? !t\n  ?     ? a::: c\n",
		},
		// YAML does not let a block mapping start on the line of its
		// properties.
		"tag on the line of the inner key": {
			input: "? !t ? a\n: c\n",
			err:   true,
		},
		"anchor on the line of the inner key": {
			input: "? &x ? a\n: c\n",
			err:   true,
		},
	}

	readings := map[string]struct {
		parse func(src string) (*ast.File, error)
		// The parse keeps the comments.
		comments bool
	}{
		"bytes": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.ParseBytes([]byte(src), 0)
			},
		},
		"bytes with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
			},
			comments: true,
		},
		"scanner tokens": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), 0)
			},
		},
		"scanner tokens with comments": {
			parse: func(src string) (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
			},
			comments: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for reading, r := range readings {
				f, err := r.parse(tc.input)
				if tc.err {
					require.Error(t, err, reading)

					continue
				}

				require.NoError(t, err, reading)

				if !r.comments {
					assert.Equal(t, tc.want, f.String(), reading)

					continue
				}

				// The parse with comments keeps them in the text, so it
				// must find the nodes of the parse without them.
				plain, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), 0)
				require.NoError(t, err, reading)
				assert.Equal(t, nodesOf(plain), nodesOf(f), reading)
			}
		})
	}
}

func TestParse_BlockScalarBelowScalarTag(t *testing.T) {
	t.Parallel()

	// A block scalar header on a line below a reserved scalar tag, such as
	// "!!str", gives the tag the block scalar. Go-yaml parses the block
	// scalar, but it refuses its header with "value is not allowed in this
	// context".
	tcs := map[string]struct {
		input string
		// The text of the file, when the input parses.
		want string
		// The position and the message of the error, when the input does
		// not parse.
		pos string
		msg string
	}{
		"folded in a sequence entry": {
			input: "- !!str\n  >\n   foo\n- x\n",
			want:  "- !!str >\n     foo\n- x\n",
		},
		"literal at the root": {
			input: "!!str\n|\n  foo\n",
			want:  "!!str |\n  foo\n",
		},
		"folded at the root": {
			input: "!!str\n>\n  foo\n",
			want:  "!!str >\n  foo\n",
		},
		"anchor before the tag": {
			input: "&a !!str\n|\n  foo\n",
			want:  "&a !!str |\n  foo\n",
		},
		"tag on the document header": {
			input: "--- !!str\n|\n  foo\n",
			want:  "---\n!!str |\n  foo\n",
		},
		"comment line between the tag and the header": {
			input: "!!str\n# c\n|\n foo\n",
			want:  "!!str |\n foo\n",
		},
		"document end after the content": {
			input: "!!str\n|\n  foo\n...\n",
			want:  "!!str |\n  foo\n...\n",
		},
		"indentation indicator": {
			input: "!!str\n|2\n   x\n",
			want:  "!!str |2\n   x\n",
		},
		"int tag": {
			input: "!!int\n|\n 1\n",
			want:  "!!int |\n 1\n",
		},
		"mapping value": {
			input: "a: !!str\n  |\n   foo\nb: 1\n",
			want:  "a: !!str |\n   foo\nb: 1\n",
		},
		"sequence entry": {
			input: "- !!str\n  |\n   foo\n- x\n",
			want:  "- !!str |\n     foo\n- x\n",
		},
		"content after the block scalar": {
			input: "!!str\n|\n  foo\nbar\n",
			pos:   "[4:1]",
			msg:   "value is not allowed in this context",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if tc.msg != "" {
				_, err := yamlparse.ParseBytes([]byte(tc.input), 0)

				var syntaxErr *yaml.SyntaxError

				require.ErrorAs(t, err, &syntaxErr)
				assert.Equal(t, tc.msg, syntaxErr.Message)
				assert.True(t, strings.HasPrefix(err.Error(), tc.pos+" "+tc.msg), err.Error())

				return
			}

			_, err := parser.ParseBytes([]byte(tc.input), 0)

			var syntaxErr *yaml.SyntaxError

			require.ErrorAs(t, err, &syntaxErr)
			assert.Equal(t, "value is not allowed in this context", syntaxErr.Message)

			f, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			require.NoError(t, err)
			assert.Equal(t, tc.want, f.String())

			tags := scalarTagsOf(f)
			require.Len(t, tags, 1)
			assert.IsType(t, &ast.LiteralNode{}, tags[0].Value)
		})
	}
}

func TestParse_DefaultSecondaryTagPrefix(t *testing.T) {
	t.Parallel()

	// A %TAG directive that gives "!!" its default prefix,
	// "tag:yaml.org,2002:", leaves the handle as it is without a
	// directive. So a reserved scalar tag keeps its typed scalar and does
	// not take a directive. Go-yaml reads such a directive as a custom
	// prefix, and it reads the scalar as a string under that directive. A
	// directive with any other prefix keeps that reading.
	tcs := map[string]struct {
		input string
		// Whether the tag takes the directive.
		directive bool
		// The type of the value of the tag.
		want ast.Node
	}{
		"default prefix": {
			input: "%TAG !! tag:yaml.org,2002:\n---\na: !!int 3\n",
			want:  &ast.IntegerNode{},
		},
		"no directive": {
			input: "a: !!int 3\n",
			want:  &ast.IntegerNode{},
		},
		"custom prefix": {
			input:     "%TAG !! tag:a,2000:\n---\na: !!int 3\n",
			directive: true,
			want:      &ast.StringNode{},
		},
		"default prefix without its final colon": {
			input:     "%TAG !! tag:yaml.org,2002\n---\na: !!int 3\n",
			directive: true,
			want:      &ast.StringNode{},
		},
		"default prefix after a custom prefix of an earlier document": {
			input: "%TAG !! tag:a,2000:\n---\na\n...\n%TAG !! tag:yaml.org,2002:\n---\nb: !!int 3\n",
			want:  &ast.IntegerNode{},
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		for modeName, mode := range modes {
			t.Run(name+" "+modeName, func(t *testing.T) {
				t.Parallel()

				f, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), mode)
				require.NoError(t, err)

				tags := scalarTagsOf(f)
				require.Len(t, tags, 1)

				if tc.directive {
					assert.NotNil(t, tags[0].Directive)
				} else {
					assert.Nil(t, tags[0].Directive)
				}

				assert.IsType(t, tc.want, tags[0].Value)
			})
		}
	}
}

func TestParse_TagUnderSecondaryTagDirective(t *testing.T) {
	t.Parallel()

	// A "%TAG !!" directive with a custom prefix gives each "!!" tag of
	// its document the directive, and the tag reads its content as it
	// reads it without the directive. A typed scalar under such a tag
	// reads as a string. A tag with another handle keeps a nil directive.
	// Go-yaml reads the token after every tag of the document as a string.
	// So it panics on a tag without content, reads a "-" or a "," as the
	// content, and refuses a collection after the tag. It also keeps the
	// directive for the later documents of the stream.
	const prefix = "%TAG !! tag:a,2000:\n---\n"

	tcs := map[string]struct {
		input string
		// Each tag of the file, as describeTag describes it.
		want []string
		// The comment of the content under the tag, under its anchor, in
		// the parse with comments.
		comment string
	}{
		"tag without content": {
			input: prefix + "!!x\n",
			want:  []string{"!!x directive Null"},
		},
		"tag of a value without content": {
			input: prefix + "a: !!x\n",
			want:  []string{"!!x directive Null"},
		},
		"reserved tag without content": {
			input: prefix + "!!str\n",
			want:  []string{"!!str directive Null"},
		},
		"primary tag without content": {
			input: prefix + "!t\n",
			want:  []string{"!t Null"},
		},
		"tag of an item before an item": {
			input: prefix + "- !!x\n- b\n",
			want:  []string{"!!x directive Null"},
		},
		"tag before a comma in a flow sequence": {
			input: prefix + "[!!x , a]\n",
			want:  []string{"!!x directive Null"},
		},
		"tag before a comma in a flow mapping": {
			input: prefix + "{a: !!x , b: c}\n",
			want:  []string{"!!x directive Null"},
		},
		"primary tag before a comma in a flow sequence": {
			input: prefix + "[!t , a]\n",
			want:  []string{"!t Null"},
		},
		"scalar on the line of the tag": {
			input: prefix + "!!x y\n",
			want:  []string{"!!x directive String"},
		},
		"scalar below the tag": {
			input: prefix + "!!x\ny\n",
			want:  []string{"!!x directive String"},
		},
		"primary tag on a scalar": {
			input: prefix + "!t y\n",
			want:  []string{"!t String"},
		},
		"verbatim tag on a scalar": {
			input: prefix + "!<tag:a,2000:x> y\n",
			want:  []string{"!<tag:a,2000:x> String"},
		},
		"null scalar": {
			input: prefix + "e: !!null null\n",
			want:  []string{"!!null directive String"},
		},
		"mapping below a reserved tag": {
			input: prefix + "!!map\na: 1\n",
			want:  []string{"!!map directive Mapping"},
		},
		"flow sequence": {
			input: prefix + "!!x [a]\n",
			want:  []string{"!!x directive Sequence"},
		},
		"flow mapping": {
			input: prefix + "!!x {a: 1}\n",
			want:  []string{"!!x directive Mapping"},
		},
		"primary tag on a flow sequence": {
			input: prefix + "!t [a]\n",
			want:  []string{"!t Sequence"},
		},
		"anchored flow sequence": {
			input: prefix + "!!x &a [a]\n",
			want:  []string{"!!x directive Anchor Sequence"},
		},
		"alias": {
			input: prefix + "a: &a [1]\nb: !!x *a\n",
			want:  []string{"!!x directive Alias"},
		},
		"anchored integer of an item": {
			input: prefix + "- !!x &a 3\n- *a\n",
			want:  []string{"!!x directive Anchor String"},
		},
		"reserved tag on an integer with a comment": {
			input:   prefix + "a: !!int 3 # c\n",
			want:    []string{"!!int directive String"},
			comment: "# c",
		},
		"anchored integer with a comment": {
			input:   prefix + "a: !!x &a 3 # c\n",
			want:    []string{"!!x directive Anchor String"},
			comment: "# c",
		},
		"directive before another directive": {
			input: "%TAG !! tag:a,2000:\n%YAML 1.2\n---\n!!x a\n",
			want:  []string{"!!x directive String"},
		},
		"later document": {
			input: prefix + "!!x a\n---\n!!int 3\n",
			want:  []string{"!!x directive String", "!!int Integer"},
		},
		"later document after a marker": {
			input: prefix + "!!x a\n...\n---\n!!int 3\n",
			want:  []string{"!!x directive String", "!!int Integer"},
		},
		"collection in a later document": {
			input: prefix + "a\n...\n---\n!!x [a]\n",
			want:  []string{"!!x Sequence"},
		},
		"document after an empty document": {
			input: prefix + "...\n---\n!!int 3\n",
			want:  []string{"!!int Integer"},
		},
		"collection after an empty document": {
			input: prefix + "---\n!!x [a]\n",
			want:  []string{"!!x Sequence"},
		},
	}

	parses := map[string]func(input string) (*ast.File, error){
		"tokens without comments": func(input string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(input), 0)
		},
		"tokens with comments": func(input string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(input), yamlparse.ParseComments)
		},
		"bytes": func(input string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(input), 0)
		},
	}

	for name, tc := range tcs {
		for parseName, parse := range parses {
			t.Run(name+" "+parseName, func(t *testing.T) {
				t.Parallel()

				f, err := parse(tc.input)
				require.NoError(t, err)

				var tags []*ast.TagNode

				for _, doc := range f.Docs {
					if doc.Body == nil {
						continue
					}

					for _, n := range ast.Filter(ast.TagType, doc.Body) {
						tag, ok := n.(*ast.TagNode)
						require.True(t, ok)

						tags = append(tags, tag)
					}
				}

				got := make([]string, 0, len(tags))
				for _, tag := range tags {
					got = append(got, describeTag(tag))
				}

				assert.Equal(t, tc.want, got)

				if parseName != "tokens with comments" {
					return
				}

				content := tags[0].Value
				if anchor, ok := content.(*ast.AnchorNode); ok {
					content = anchor.Value
				}

				if tc.comment == "" {
					assert.Nil(t, content.GetComment())
				} else if assert.NotNil(t, content.GetComment()) {
					assert.Equal(t, tc.comment, content.GetComment().String())
				}
			})
		}
	}
}

func TestParse_ReservedTagUnderSecondaryTagDirective(t *testing.T) {
	t.Parallel()

	// Under a "%TAG !!" directive with a custom prefix, a name that
	// go-yaml reserves, such as "!!map", "!!int", or "!!merge", names a
	// tag of that prefix. So it reads its content as "!!x" does. Under the
	// directive, go-yaml refuses a scalar under "!!map" or "!!seq" and
	// "!!merge" without a merge key. It reads the "," after "!!int"
	// without content in a flow collection as the content of the tag.
	const prefix = "%TAG !! tag:a,2000:\n---\n"

	tcs := map[string]struct {
		input string
		// Each tag of the file, as describeTag describes it.
		want []string
	}{
		"integer tag without content in a block sequence": {
			// A reserved scalar tag without content still ends its node
			// in a block collection.
			input: prefix + "- !!int\n- b\n",
			want:  []string{"!!int directive Null"},
		},
		"integer tag without content in an explicit key": {
			input: prefix + "? &x !!int\n: b\n",
			want:  []string{"!!int directive Null"},
		},
		"scalar under a mapping tag": {
			input: prefix + "!!map y\n",
			want:  []string{"!!map directive String"},
		},
		"scalar under a set tag": {
			input: prefix + "!!set y\n",
			want:  []string{"!!set directive String"},
		},
		"scalar under a sequence tag": {
			input: prefix + "!!seq y\n",
			want:  []string{"!!seq directive String"},
		},
		"scalar under an omap tag": {
			input: prefix + "!!omap y\n",
			want:  []string{"!!omap directive String"},
		},
		"flow sequence under a mapping tag": {
			input: prefix + "!!map [a]\n",
			want:  []string{"!!map directive Sequence"},
		},
		"flow mapping under a sequence tag": {
			input: prefix + "!!seq {a: 1}\n",
			want:  []string{"!!seq directive Mapping"},
		},
		"scalar under a merge tag": {
			input: prefix + "!!merge y\n",
			want:  []string{"!!merge directive String"},
		},
		"merge key under a merge tag": {
			input: prefix + "a: !!merge <<\n",
			want:  []string{"!!merge directive String"},
		},
		"integer tag before a comma in a flow sequence": {
			input: prefix + "[!!int , a]\n",
			want:  []string{"!!int directive Null"},
		},
		"sequence tag before a comma in a flow sequence": {
			input: prefix + "[!!seq , a]\n",
			want:  []string{"!!seq directive Null"},
		},
		"anchored integer tag before a comma": {
			input: prefix + "[!!int &x , a]\n",
			want:  []string{"!!int directive Anchor Null"},
		},
		"integer tag of a flow mapping key without content": {
			input: prefix + "{!!int , a: b}\n",
			want:  []string{"!!int directive Null"},
		},
		"integer tag of an explicit key before its colon": {
			input: prefix + "{? !!int : b}\n",
			want:  []string{"!!int directive Null"},
		},
		"integer tag of a block key before its colon": {
			input: prefix + "!!int : b\n",
			want:  []string{"!!int directive Null"},
		},
		"string tag on a flow mapping key": {
			input: prefix + "{!!str a: 1}\n",
			want:  []string{"!!str directive String"},
		},
		"anchored flow mapping under a string tag": {
			input: prefix + "a: !!str &k {x: 1}\nd: 2\n",
			want:  []string{"!!str directive Anchor Mapping"},
		},
		"later document": {
			input: prefix + "a\n---\n!!int 3\n",
			want:  []string{"!!int Integer"},
		},
		"later document after a marker": {
			input: prefix + "a\n...\n---\n!!int 3\n",
			want:  []string{"!!int Integer"},
		},
		"bare document after a marker": {
			input: prefix + "a\n...\n!!int 3\n",
			want:  []string{"!!int Integer"},
		},
		"string tag before a comma in a later document": {
			input: prefix + "a\n---\n[!!str , a]\n",
			want:  []string{"!!str String"},
		},
		"default prefix": {
			// A directive that restates the default prefix of "!!" leaves
			// the reserved names as they are without a directive.
			input: "%TAG !! tag:yaml.org,2002:\n---\n[!!str , a]\n",
			want:  []string{"!!str String"},
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		for modeName, mode := range modes {
			t.Run(name+" "+modeName, func(t *testing.T) {
				t.Parallel()

				f, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), mode)
				require.NoError(t, err)

				var got []string

				for _, doc := range f.Docs {
					if doc.Body == nil {
						continue
					}

					for _, n := range ast.Filter(ast.TagType, doc.Body) {
						tag, ok := n.(*ast.TagNode)
						require.True(t, ok)

						got = append(got, describeTag(tag))
					}
				}

				assert.Equal(t, tc.want, got)
			})
		}
	}

	// The reserved names keep the go-yaml refusals in a document that the
	// directive does not govern, and under a directive that restates the
	// default prefix of "!!".
	refused := map[string]struct {
		input string
		// The message of the error, with its position.
		err string
	}{
		"mapping tag under the default prefix": {
			input: "%TAG !! tag:yaml.org,2002:\n---\n!!map y\n",
			err:   "[3:7] could not find map",
		},
		"merge tag under the default prefix": {
			input: "%TAG !! tag:yaml.org,2002:\n---\n!!merge y\n",
			err:   "[3:9] could not find merge key",
		},
		"merge tag in a later document": {
			input: prefix + "a\n---\n!!merge y\n",
			err:   "[5:9] could not find merge key",
		},
		"merge tag in a later document after a marker": {
			input: prefix + "a\n...\n---\n!!merge y\n",
			err:   "[6:9] could not find merge key",
		},
		"merge tag in a bare document after a marker": {
			input: prefix + "a\n...\n!!merge y\n",
			err:   "[5:9] could not find merge key",
		},
		"mapping tag in a later document": {
			input: prefix + "a\n---\n!!map y\n",
			err:   "[5:7] could not find map",
		},
	}

	for name, tc := range refused {
		for modeName, mode := range modes {
			t.Run(name+" "+modeName, func(t *testing.T) {
				t.Parallel()

				_, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), mode)
				require.ErrorContains(t, err, tc.err)
			})
		}
	}
}

// describeTag describes tag as its name, the word "directive" when it
// holds a directive, and the type of each node under it through its
// anchors.
func describeTag(tag *ast.TagNode) string {
	parts := []string{tag.Start.Value}
	if tag.Directive != nil {
		parts = append(parts, "directive")
	}

	node := tag.Value
	for {
		parts = append(parts, node.Type().String())

		anchor, ok := node.(*ast.AnchorNode)
		if !ok {
			break
		}

		node = anchor.Value
	}

	return strings.Join(parts, " ")
}

func TestParse_VerbatimCoreTag(t *testing.T) {
	t.Parallel()

	// A verbatim tag of the YAML core schema, such as
	// "!<tag:yaml.org,2002:int>", reads as its shorthand, such as "!!int".
	// Go-yaml reads it as a local tag. A verbatim tag with a name that
	// go-yaml does not reserve reads as "!t" does, so it tags the key of
	// "!<tag:yaml.org,2002:x> a: 1".
	tcs := map[string]struct {
		input string
		// Each tag of the file, as describeTag describes it.
		want []string
	}{
		"integer": {
			input: "a: !<tag:yaml.org,2002:int> 3\n",
			want:  []string{"!<tag:yaml.org,2002:int> Integer"},
		},
		"hexadecimal integer": {
			input: "a: !<tag:yaml.org,2002:int> 0x10\n",
			want:  []string{"!<tag:yaml.org,2002:int> Integer"},
		},
		"boolean": {
			input: "a: !<tag:yaml.org,2002:bool> true\n",
			want:  []string{"!<tag:yaml.org,2002:bool> Bool"},
		},
		"null": {
			input: "a: !<tag:yaml.org,2002:null> null\n",
			want:  []string{"!<tag:yaml.org,2002:null> Null"},
		},
		"string of a block key without content": {
			input: "!<tag:yaml.org,2002:str> : b\n",
			want:  []string{"!<tag:yaml.org,2002:str> String"},
		},
		"merge key under a merge tag": {
			input: "x: &b {c: 1}\ny:\n  !<tag:yaml.org,2002:merge> <<: *b\n",
			want:  []string{"!<tag:yaml.org,2002:merge> MergeKey"},
		},
		"unreserved name on a key": {
			input: "!<tag:yaml.org,2002:x> a: 1\n",
			want:  []string{"!<tag:yaml.org,2002:x> String"},
		},
		"local tag on a key": {
			input: "!t a: 1\n",
			want:  []string{"!t String"},
		},
		"verbatim tag of another prefix": {
			input: "a: !<tag:x> 3\n",
			want:  []string{"!<tag:x> String"},
		},
		"integer under a secondary tag directive": {
			// The directive gives "!!" a custom prefix, but a verbatim tag
			// names its tag in full.
			input: "%TAG !! tag:a,2000:\n---\na: !<tag:yaml.org,2002:int> 3\n",
			want:  []string{"!<tag:yaml.org,2002:int> Integer"},
		},
		"anchored mapping under a mapping tag": {
			// The anchor after the tag holds the mapping, as it does after
			// "!!map".
			input: "a: !<tag:yaml.org,2002:map> &x {b: c}\n",
			want:  []string{"!<tag:yaml.org,2002:map> Anchor Mapping"},
		},
		"anchored sequence under a sequence tag": {
			input: "a: !<tag:yaml.org,2002:seq> &x [b]\n",
			want:  []string{"!<tag:yaml.org,2002:seq> Anchor Sequence"},
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		for modeName, mode := range modes {
			t.Run(name+" "+modeName, func(t *testing.T) {
				t.Parallel()

				f, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), mode)
				require.NoError(t, err)

				var got []string

				for _, doc := range f.Docs {
					if doc.Body == nil {
						continue
					}

					for _, n := range ast.Filter(ast.TagType, doc.Body) {
						tag, ok := n.(*ast.TagNode)
						require.True(t, ok)

						got = append(got, describeTag(tag))
					}
				}

				assert.Equal(t, tc.want, got)
			})
		}
	}

	// A verbatim core tag keeps the refusals of its shorthand.
	refused := map[string]struct {
		input string
		// The message of the error, without its position.
		err string
	}{
		"scalar under a mapping tag": {
			input: "a: !<tag:yaml.org,2002:map> b\n",
			err:   "could not find map",
		},
		"scalar under a merge tag": {
			input: "a: !<tag:yaml.org,2002:merge> <<\n",
			err:   "could not find merge key",
		},
		"unreserved name before an explicit key": {
			// The parse refuses "!t" in place of the verbatim tag with the
			// same error.
			input: "!<tag:yaml.org,2002:x> ? a\n",
			err:   "mapping keys are not allowed after tag on the same line",
		},
		"scalar under a mapping tag under a secondary tag directive": {
			input: "%TAG !! tag:a,2000:\n---\na: !<tag:yaml.org,2002:map> b\n",
			err:   "could not find map",
		},
	}

	for name, tc := range refused {
		for modeName, mode := range modes {
			t.Run(name+" "+modeName, func(t *testing.T) {
				t.Parallel()

				_, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), mode)
				require.ErrorContains(t, err, tc.err)
			})
		}
	}
}

func TestParse_TagDirectiveCoreHandle(t *testing.T) {
	t.Parallel()

	// A %TAG directive that maps a handle other than "!!" to the prefix of
	// the YAML core schema gives each tag of that handle in its document
	// the directive. Such a tag names a core tag, so "!e!int" reads its
	// content as "!!int" does. Go-yaml reads such a tag as a local tag, so
	// it reads the content as a string and leaves the directive nil. A tag
	// whose handle maps to another prefix keeps the reading of go-yaml.
	const prefix = "%TAG !e! tag:yaml.org,2002:\n---\n"

	tcs := map[string]struct {
		input string
		// Each tag of the file, as describeTag describes it.
		want []string
	}{
		"integer": {
			input: prefix + "a: !e!int 3\n",
			want:  []string{"!e!int directive Integer"},
		},
		"null": {
			input: prefix + "a: !e!null null\n",
			want:  []string{"!e!null directive Null"},
		},
		"binary": {
			input: prefix + "a: !e!binary aGk=\n",
			want:  []string{"!e!binary directive String"},
		},
		"string without content before a comma": {
			input: prefix + "{a: !e!str , b: c}\n",
			want:  []string{"!e!str directive String"},
		},
		"string of a flow mapping key without content": {
			input: prefix + "{!e!str , a: b}\n",
			want:  []string{"!e!str directive String"},
		},
		"merge key": {
			input: prefix + "x: &b {c: 1}\ny:\n  !e!merge <<: *b\n",
			want:  []string{"!e!merge directive MergeKey"},
		},
		"unreserved name on a scalar": {
			input: prefix + "a: !e!x 3\n",
			want:  []string{"!e!x directive String"},
		},
		"unreserved name on a key": {
			input: prefix + "!e!x a: 1\n",
			want:  []string{"!e!x directive String"},
		},
		"primary handle": {
			input: "%TAG ! tag:yaml.org,2002:\n---\na: !int 3\n",
			want:  []string{"!int directive Integer"},
		},
		"non-specific tag under the primary handle": {
			input: "%TAG ! tag:yaml.org,2002:\n---\na: ! 3\n",
			want:  []string{"! String"},
		},
		"handle of another prefix": {
			input: "%TAG !e! tag:a,2000:\n---\na: !e!int 3\n",
			want:  []string{"!e!int String"},
		},
		"directive before another directive": {
			input: "%TAG !e! tag:yaml.org,2002:\n%YAML 1.2\n---\na: !e!int 3\n",
			want:  []string{"!e!int directive Integer"},
		},
		"directive of the secondary handle": {
			input: "%TAG !! tag:a,2000:\n%TAG !e! tag:yaml.org,2002:\n---\n- !e!int 3\n- !!int 4\n",
			want:  []string{"!e!int directive Integer", "!!int directive String"},
		},
		"later document": {
			input: "%TAG ! tag:yaml.org,2002:\n---\na: !int 3\n---\nb: !int 4\n",
			want:  []string{"!int directive Integer", "!int String"},
		},
		"later document after a marker": {
			input: "%TAG ! tag:yaml.org,2002:\n---\na: !int 3\n...\n---\nb: !int 4\n",
			want:  []string{"!int directive Integer", "!int String"},
		},
	}

	parses := map[string]func(input string) (*ast.File, error){
		"tokens without comments": func(input string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(input), 0)
		},
		"tokens with comments": func(input string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(input), yamlparse.ParseComments)
		},
	}

	for name, tc := range tcs {
		for parseName, parse := range parses {
			t.Run(name+" "+parseName, func(t *testing.T) {
				t.Parallel()

				f, err := parse(tc.input)
				require.NoError(t, err)

				got := []string{}

				for _, doc := range f.Docs {
					if doc.Body == nil {
						continue
					}

					for _, n := range ast.Filter(ast.TagType, doc.Body) {
						tag, ok := n.(*ast.TagNode)
						require.True(t, ok)

						got = append(got, describeTag(tag))
					}
				}

				assert.Equal(t, tc.want, got)
			})
		}
	}
}

func TestParse_HeaderThenMarker(t *testing.T) {
	t.Parallel()

	// A "..." marker right after a "---" header ends the empty document of
	// the header, and the tokens after the marker start the next document.
	// Go-yaml loses the marker and puts the header in front of the next
	// group of tokens. So it refuses a later header, and it reads a
	// directive or a bare document into the empty document.
	tcs := map[string]struct {
		input string
		// The text of each document, when the input parses.
		want []string
		// The text of each document in the parse that keeps comments, when
		// it differs from want.
		withComments []string
		// The message of the error, with its position, when the input does
		// not parse.
		err string
	}{
		"header after the marker": {
			input: "---\n...\n---\nb\n",
			want:  []string{"---", "---\nb"},
		},
		"comment on the line of the header": {
			input: "--- # c\n...\n---\nb\n",
			want:  []string{"---", "---\nb"},
		},
		"empty header after the marker": {
			input: "---\n...\n---\n",
			want:  []string{"---", "---"},
		},
		"two empty documents": {
			input: "---\n...\n---\n...\n---\nb\n",
			want:  []string{"---", "---", "---\nb"},
		},
		"two markers": {
			input: "---\n...\n...\n---\nb\n",
			want:  []string{"---", "---\nb"},
		},
		"document before the header": {
			input: "a\n---\n...\n---\nb\n",
			want:  []string{"a", "---", "---\nb"},
		},
		"directive before the header": {
			input: "%YAML 1.2\n---\n...\n---\nb\n",
			want:  []string{"%YAML 1.2", "---", "---\nb"},
		},
		"directive after the marker": {
			input: "---\n...\n%YAML 1.2\n---\nb\n",
			want:  []string{"---", "%YAML 1.2", "---\nb"},
		},
		"version directive of each document": {
			input: "%YAML 1.2\n---\n...\n%YAML 1.2\n---\nb\n",
			want:  []string{"%YAML 1.2", "---", "%YAML 1.2", "---\nb"},
		},
		"block mapping after the marker": {
			input: "---\n...\na: b\n",
			want:  []string{"---", "a: b"},
		},
		"block sequence after the marker": {
			input: "---\n...\n- a\n",
			want:  []string{"---", "- a"},
		},
		"flow sequence after the marker": {
			input: "---\n...\n[a]\n",
			want:  []string{"---", "[a]"},
		},
		"tagged scalar after the marker": {
			input: "---\n...\n!t b\n",
			want:  []string{"---", "!t b"},
		},
		"syntax error in the next document": {
			input: "---\n...\n---\n[\n",
			err:   "[4:1] sequence end token ']' not found",
		},
		"comment line after the marker": {
			input:        "---\n...\n# c\n---\nb\n",
			want:         []string{"---", "---\nb"},
			withComments: []string{"---", "# c", "---\nb"},
		},
		"comment line before the marker": {
			input:        "---\n# c\n...\n---\nb\n",
			want:         []string{"---", "---\nb"},
			withComments: []string{"---\n# c\n...", "---\nb"},
		},
		"spec example 9.6": {
			input: "Document\n---\n# Empty\n...\n%YAML 1.2\n---\nmatches %: 20\n",
			want:  []string{"Document", "---", "%YAML 1.2", "---\nmatches %: 20"},
			withComments: []string{
				"Document", "---\n# Empty\n...", "%YAML 1.2", "---\nmatches %: 20",
			},
		},
		"spec example 9.6 with a mapping": {
			input: "Mapping: Document\n---\n# Empty\n...\n%YAML 1.2\n---\nmatches %: 20\n",
			want:  []string{"Mapping: Document", "---", "%YAML 1.2", "---\nmatches %: 20"},
			withComments: []string{
				"Mapping: Document", "---\n# Empty\n...", "%YAML 1.2", "---\nmatches %: 20",
			},
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		for modeName, mode := range modes {
			t.Run(name+" "+modeName, func(t *testing.T) {
				t.Parallel()

				f, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), mode)
				if tc.err != "" {
					require.Error(t, err)
					assert.True(t, strings.HasPrefix(err.Error(), tc.err), err.Error())

					return
				}

				require.NoError(t, err)

				want := tc.want
				if mode == yamlparse.ParseComments && tc.withComments != nil {
					want = tc.withComments
				}

				got := make([]string, 0, len(f.Docs))
				for _, doc := range f.Docs {
					got = append(got, doc.String())
				}

				assert.Equal(t, want, got)
			})
		}
	}
}

func TestParse_HeaderAfterHeader(t *testing.T) {
	t.Parallel()

	// A "---" header right after a header starts a document of its own.
	// The parse without comments drops the comment lines between two
	// headers, so the headers stand next to each other there. Go-yaml
	// drops every token from the second header on, so it loses the later
	// documents and each syntax error in them.
	tcs := map[string]struct {
		input string
		// The text of each document, when the input parses.
		want []string
		// The text of each document in the parse that keeps comments, when
		// it differs from want.
		withComments []string
		// The message of the error, with its position, when the input does
		// not parse.
		err string
	}{
		"two headers": {
			input: "---\n---\nb\n",
			want:  []string{"---", "---\nb"},
		},
		"two empty headers": {
			input: "---\n---\n",
			want:  []string{"---", "---"},
		},
		"document before the headers": {
			input: "a\n---\n---\nb\n",
			want:  []string{"a", "---", "---\nb"},
		},
		"version directive before the headers": {
			input: "%YAML 1.2\n---\n---\nb\n",
			want:  []string{"%YAML 1.2", "---", "---\nb"},
		},
		"tag directive before the headers": {
			input: "%TAG !! tag:a,2000:\n---\n---\nb\n",
			want:  []string{"%TAG !! tag:a,2000:", "---", "---\nb"},
		},
		"document after the headers": {
			input: "---\n---\nb\n---\nc\n",
			want:  []string{"---", "---\nb", "---\nc"},
		},
		"three headers": {
			input: "---\n---\n---\nb\n",
			want:  []string{"---", "---", "---\nb"},
		},
		"syntax error after the headers": {
			input: "---\n---\n[\n",
			err:   "[3:1] sequence end token ']' not found",
		},
		"comment line between the headers": {
			input:        "---\n# c\n---\nb\n",
			want:         []string{"---", "---\nb"},
			withComments: []string{"---\n# c", "---\nb"},
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		for modeName, mode := range modes {
			t.Run(name+" "+modeName, func(t *testing.T) {
				t.Parallel()

				f, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), mode)
				if tc.err != "" {
					require.Error(t, err)
					assert.True(t, strings.HasPrefix(err.Error(), tc.err), err.Error())

					return
				}

				require.NoError(t, err)

				want := tc.want
				if mode == yamlparse.ParseComments && tc.withComments != nil {
					want = tc.withComments
				}

				got := make([]string, 0, len(f.Docs))
				for _, doc := range f.Docs {
					got = append(got, doc.String())
				}

				assert.Equal(t, want, got)
			})
		}
	}
}

func TestParse_ScalarAfterDocumentEnd(t *testing.T) {
	t.Parallel()

	// A scalar on a line after a "..." marker opens a bare document.
	// Go-yaml refuses it with "unexpected end content". The parse still
	// refuses a scalar on the line of the marker, because YAML allows only
	// a comment there.
	tcs := map[string]struct {
		input string
		// The text of each document, when the input parses.
		want []string
		// The text of each document in the parse that keeps comments, when
		// it differs from want.
		withComments []string
		// The message of the error, with its position, when the input does
		// not parse.
		err string
	}{
		"plain scalar": {
			input: "a\n...\nb\n",
			want:  []string{"a\n...", "b"},
		},
		"plain scalar after a mapping": {
			input: "a: 1\n...\nb\n",
			want:  []string{"a: 1\n...", "b"},
		},
		"plain scalar after a leading marker": {
			input: "...\nb\n",
			want:  []string{"b"},
		},
		"single-quoted scalar": {
			input: "a\n...\n'b'\n",
			want:  []string{"a\n...", "'b'"},
		},
		"double-quoted scalar": {
			input: "a\n...\n\"b\"\n",
			want:  []string{"a\n...", "\"b\""},
		},
		"anchored scalar": {
			input: "a\n...\n&x b\n",
			want:  []string{"a\n...", "&x b"},
		},
		"alias": {
			input: "&x a\n...\n*x\n",
			want:  []string{"&x a\n...", "*x"},
		},
		"block scalar": {
			input: "a\n...\n|\n b\n",
			want:  []string{"a\n...", "|\n b"},
		},
		"null": {
			input: "a\n...\n~\n",
			want:  []string{"a\n...", "null"},
		},
		"integer": {
			input: "a\n...\n1\n",
			want:  []string{"a\n...", "1"},
		},
		"multi-line plain scalar": {
			input: "a\n...\nb c\n d\n",
			want:  []string{"a\n...", "b c d"},
		},
		"comment on the line of the marker": {
			input: "a\n... # c\nb\n",
			want:  []string{"a\n...", "b"},
		},
		"two markers": {
			input: "a\n...\n...\nb\n",
			want:  []string{"a\n...", "b"},
		},
		"header after the scalar": {
			input: "a\n...\nb\n---\nc\n",
			want:  []string{"a\n...", "b", "---\nc"},
		},
		"comment line before the scalar": {
			input:        "a\n...\n# c\nb\n",
			want:         []string{"a\n...", "b"},
			withComments: []string{"a\n...", "b # c"},
		},
		"empty document of a header": {
			input: "---\n...\nb\n",
			want:  []string{"---", "b"},
		},
		"plain scalar on the line of the marker": {
			input: "a\n... b\n",
			err:   "[2:5] unexpected end content",
		},
		"single-quoted scalar on the line of the marker": {
			input: "a\n... 'b'\n",
			err:   "[2:5] unexpected end content",
		},
		"anchored scalar on the line of the marker": {
			input: "a\n... &x b\n",
			err:   "[2:5] unexpected end content",
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		for modeName, mode := range modes {
			t.Run(name+" "+modeName, func(t *testing.T) {
				t.Parallel()

				f, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), mode)
				if tc.err != "" {
					require.Error(t, err)
					assert.True(t, strings.HasPrefix(err.Error(), tc.err), err.Error())

					return
				}

				require.NoError(t, err)

				want := tc.want
				if mode == yamlparse.ParseComments && tc.withComments != nil {
					want = tc.withComments
				}

				got := make([]string, 0, len(f.Docs))
				for _, doc := range f.Docs {
					got = append(got, doc.String())
				}

				assert.Equal(t, want, got)
			})
		}
	}
}

func TestParse_DocumentAfterEmptyKey(t *testing.T) {
	t.Parallel()

	// The parser adds a null after the last token of a document for its
	// empty key and another for the empty value. The nulls must not
	// overwrite the "..." or the first token of the next document.
	tcs := map[string]struct {
		input string
		// The type of the body of the last document.
		want ast.NodeType
	}{
		"comment below an empty explicit key": {
			input: "?\n...\n# c\n",
			want:  ast.CommentType,
		},
		"comment below an empty explicit key in a sequence": {
			input: "- ?\n...\n# c\n",
			want:  ast.CommentType,
		},
		"comment below an empty explicit key with a colon": {
			input: "?\n:\n...\n# c\n",
			want:  ast.CommentType,
		},
		"comment below an empty implicit key": {
			input: ":\n...\n# c\n",
			want:  ast.CommentType,
		},
		"scalar below an empty explicit key": {
			input: "?\n...\nb\n",
			want:  ast.StringType,
		},
		"mapping below an empty explicit key": {
			input: "?\n...\nb: 1\n",
			want:  ast.MappingType,
		},
		"scalar below an empty implicit key": {
			input: ":\n...\nb\n",
			want:  ast.StringType,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), yamlparse.ParseComments)
			require.NoError(t, err)
			require.Len(t, f.Docs, 2)
			assert.Equal(t, tc.want, f.Docs[1].Body.Type())
		})
	}
}

func TestParse_ColonlessEntryPathInFlowMapping(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  string
		root  int
		entry int
	}{
		"plain key": {
			input: "m: {a, b: c}\n",
			want:  "$.m.a",
		},
		"plain key after a pair": {
			input: "m: {a: , b}\n",
			entry: 1,
			want:  "$.m.b",
		},
		"key in quotes": {
			input: "m: {\"a\", b: c}\n",
			want:  "$.m.a",
		},
		"key with a tag": {
			input: "m: {!t a, b: c}\n",
			want:  "$.m.a",
		},
		"key with an anchor": {
			input: "m: {&y a, b: c}\n",
			want:  "$.m.a",
		},
		"key with an anchor above a comment": {
			input: "m: {&x # l\n  a, b: c}\n",
			want:  "$.m.a",
		},
		"key with a comment": {
			input: "m: {a # c\n  , b: c}\n",
			want:  "$.m.a",
		},
		"key of only a secondary tag": {
			input: "m: {!!int , b: c}\n",
			want:  "$.m.null",
		},
		"key of only an anchor": {
			input: "m: {&x , a: b}\n",
			want:  "$.m.null",
		},
		"alias key": {
			input: "x: &x 1\nm: {*x, b: c}\n",
			root:  1,
			want:  "$.m.*x",
		},
		"alias key with a comment": {
			input: "x: &x 1\nm: {*x # c\n  , b: c}\n",
			root:  1,
			want:  "$.m.*x",
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		for modeName, mode := range modes {
			t.Run(name+" "+modeName, func(t *testing.T) {
				t.Parallel()

				f, err := yamlparse.ParseBytes([]byte(tc.input), mode)
				require.NoError(t, err)
				require.Len(t, f.Docs, 1)

				root, ok := f.Docs[0].Body.(*ast.MappingNode)
				require.True(t, ok)
				require.Len(t, root.Values, tc.root+1)

				m, ok := root.Values[tc.root].Value.(*ast.MappingNode)
				require.True(t, ok)
				require.Greater(t, len(m.Values), tc.entry)

				entry := m.Values[tc.entry]
				assert.Equal(t, tc.want, entry.GetPath(), "pair")
				assert.Equal(t, tc.want, entry.Value.GetPath(), "null")

				// The nodes under the tags and the anchors of the key, and
				// the name node of an alias key, take the path of the key
				// too. So do their comment groups.
				var key ast.Node = entry.Key

				for key != nil {
					assert.Equal(t, tc.want, key.GetPath(), "%T %q", key, key.String())

					if c := key.GetComment(); c != nil {
						assert.Equal(t, tc.want, c.GetPath(), "comment of %T", key)
					}

					switch n := key.(type) {
					case *ast.TagNode:
						key = n.Value
					case *ast.AnchorNode:
						assert.Equal(t, tc.want, n.Name.GetPath(), "anchor name")

						if c := n.Name.GetComment(); c != nil {
							assert.Equal(t, tc.want, c.GetPath(), "comment of the anchor name")
						}

						key = n.Value

					case *ast.AliasNode:
						key = n.Value

					default:
						key = nil
					}
				}

				// The entries after it keep the paths of their keys.
				for _, other := range m.Values[tc.entry+1:] {
					assert.Equal(t, "$.m."+other.Key.GetToken().Value, other.GetPath())
				}
			})
		}
	}
}

func TestParse_ExplicitKeyNodePath(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The path of the key, which its node, the tags and anchors around
		// that node, and their comment groups take.
		want string
		// The path of the first node inside a collection key, when the key
		// holds a collection.
		inner string
	}{
		"flow mapping in a block mapping": {
			input: "? {a: b} # c\n: x\n",
			want:  "$.{a: b}",
			inner: "$.?.a",
		},
		"anchored flow mapping in a flow mapping": {
			input: "{? &x # c\n {a: b}: x}\n",
			want:  "$.{a: b}",
			inner: "$.?.a",
		},
		"tagged flow sequence in a flow mapping": {
			input: "{? !t # c\n [a]: x}\n",
			want:  "$.'[a]'",
			inner: "$.?[0]",
		},
		"block sequence": {
			input: "? - a # c\n: b\n",
			want:  "$.'[a]'",
			inner: "$.?[0]",
		},
		"compact mapping": {
			input: "? a: b # c\n: x\n",
			want:  "$.{a: b}",
			inner: "$.?.a",
		},
		"block mapping with an explicit first key": {
			input: "? ? a # c\n: b\n",
			want:  "$.{a: null}",
			inner: "$.?.a",
		},
		"null of a key without a node in a block mapping": {
			input: "? \n: b\n",
			want:  "$.null",
		},
		"null of a key without a node in a flow mapping": {
			input: "{? \n : b}\n",
			want:  "$.null",
		},
		"tag without content in a flow mapping": {
			input: "{? !t # c\n : b}\n",
			want:  "$.null",
		},
		"anchor without content in a flow mapping": {
			input: "{? &x # c\n : b}\n",
			want:  "$.null",
		},
		"scalar in a block mapping": {
			input: "? a # l\n: v\n",
			want:  "$.a",
		},
		"tagged scalar in a block mapping": {
			input: "? !t a # l\n: v\n",
			want:  "$.a",
		},
		"scalar in a flow mapping": {
			input: "{? a # l\n : v}\n",
			want:  "$.a",
		},
		"scalar below an anchor with a comment": {
			input: "? &x # l\n  a\n: v\n",
			want:  "$.a",
		},
		"scalar below an anchor and a comment line": {
			input: "? &x\n# c\n  a\n: v\n",
			want:  "$.a",
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		for modeName, mode := range modes {
			t.Run(name+" "+modeName, func(t *testing.T) {
				t.Parallel()

				f, err := yamlparse.ParseBytes([]byte(tc.input), mode)
				require.NoError(t, err)
				require.Len(t, f.Docs, 1)

				m, ok := f.Docs[0].Body.(*ast.MappingNode)
				require.True(t, ok)
				require.Len(t, m.Values, 1)

				key, ok := m.Values[0].Key.(*ast.MappingKeyNode)
				require.True(t, ok)
				assert.Equal(t, tc.want, key.GetPath(), "key")

				n := key.Value
				for n != nil {
					assert.Equal(t, tc.want, n.GetPath(), "%T", n)

					if c := n.GetComment(); c != nil {
						assert.Equal(t, tc.want, c.GetPath(), "comment of %T", n)
					}

					switch nn := n.(type) {
					case *ast.TagNode:
						n = nn.Value
					case *ast.AnchorNode:
						assert.Equal(t, tc.want, nn.Name.GetPath(), "anchor name")

						if c := nn.Name.GetComment(); c != nil {
							assert.Equal(t, tc.want, c.GetPath(), "comment of the anchor name")
						}

						n = nn.Value

					case *ast.MappingNode:
						// The nodes inside a collection key keep paths
						// through "?".
						require.NotEmpty(t, nn.Values)
						assert.Equal(t, tc.inner, nn.Values[0].GetPath(), "first entry")

						n = nil

					case *ast.SequenceNode:
						require.NotEmpty(t, nn.Values)
						assert.Equal(t, tc.inner, nn.Values[0].GetPath(), "first item")

						n = nil

					default:
						assert.Empty(t, tc.inner, "%T is not a collection", n)

						n = nil
					}
				}
			})
		}
	}
}

func TestParse_AliasKeyNodePath(t *testing.T) {
	t.Parallel()

	// The alias node of a key, its name node, and the comment on its name
	// take the path of the key. Go-yaml gives the name node the path of
	// the mapping.
	tcs := map[string]struct {
		input string
	}{
		"explicit key": {
			input: "x: &x 1\nm:\n  ? *x # c\n  : a\n",
		},
		"explicit key with a tag": {
			input: "x: &x 1\nm:\n  ? !!str *x # c\n  : a\n",
		},
		"implicit key of a flow mapping": {
			input: "x: &x 1\nm: {*x # c\n  : a, b: c}\n",
		},
		"implicit key with a tag": {
			input: "x: &x 1\nm: {!!str *x # c\n  : a}\n",
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		for modeName, mode := range modes {
			t.Run(name+" "+modeName, func(t *testing.T) {
				t.Parallel()

				f, err := yamlparse.ParseBytes([]byte(tc.input), mode)
				require.NoError(t, err)
				require.Len(t, f.Docs, 1)

				root, ok := f.Docs[0].Body.(*ast.MappingNode)
				require.True(t, ok)
				require.Len(t, root.Values, 2)

				m, ok := root.Values[1].Value.(*ast.MappingNode)
				require.True(t, ok)
				require.NotEmpty(t, m.Values)

				var key ast.Node = m.Values[0].Key

				alias, ok := key.(*ast.AliasNode)
				for !ok {
					switch n := key.(type) {
					case *ast.MappingKeyNode:
						key = n.Value
					case *ast.TagNode:
						key = n.Value
					default:
						require.Failf(t, "no alias in the key", "%T", key)
					}

					alias, ok = key.(*ast.AliasNode)
				}

				assert.Equal(t, "$.m.*x", alias.GetPath(), "alias")
				assert.Equal(t, "$.m.*x", alias.Value.GetPath(), "alias name")

				if c := alias.Value.GetComment(); c != nil {
					assert.Equal(t, "$.m.*x", c.GetPath(), "comment of the alias name")
				} else {
					assert.Zero(t, mode&yamlparse.ParseComments, "comment of the alias name")
				}
			})
		}
	}
}

func TestParse_ContentOnDocumentEndLine(t *testing.T) {
	t.Parallel()

	// YAML allows only a comment on the line of a "..." marker, so the
	// copy refuses any content there with "unexpected end content".
	// Go-yaml refuses only a scalar there, and it reads other content as
	// the next document.
	tcs := map[string]struct {
		input string
		// The text of each document, when the input parses.
		want []string
		// The message of the error, with its position, when the input does
		// not parse.
		err string
	}{
		"block mapping": {
			input: "a\n... b: 1\n",
			err:   "[2:5] unexpected end content",
		},
		"block sequence": {
			input: "a\n... - b\n",
			err:   "[2:5] unexpected end content",
		},
		"tagged scalar": {
			input: "a\n... !!str b\n",
			err:   "[2:5] unexpected end content",
		},
		"flow sequence": {
			input: "a\n... [b]\n",
			err:   "[2:5] unexpected end content",
		},
		"flow mapping": {
			input: "a\n... {b: 1}\n",
			err:   "[2:5] unexpected end content",
		},
		"explicit key": {
			input: "a\n... ? b\n",
			err:   "[2:5] unexpected end content",
		},
		"tag alone": {
			input: "a\n... !!str\n",
			err:   "[2:5] unexpected end content",
		},
		"tag above a scalar": {
			input: "a\n... !!str\nb\n",
			err:   "[2:5] unexpected end content",
		},
		"tag above a mapping": {
			input: "a\n... !!map\nb: 1\n",
			err:   "[2:5] unexpected end content",
		},
		"anchored key": {
			input: "a\n... &x b: 1\n",
			err:   "[2:5] unexpected end content",
		},
		"tagged key": {
			input: "a\n... !t b: 1\n",
			err:   "[2:5] unexpected end content",
		},
		"quoted key": {
			input: "a\n... 'b': 1\n",
			err:   "[2:5] unexpected end content",
		},
		"directive": {
			// The scanner refuses the "%" before the parser reads it.
			input: "a\n... %YAML 1.2\n---\nb\n",
			err:   "[2:5] a plain scalar cannot start with a \"%\"",
		},
		"block sequence after a leading marker": {
			input: "... - b\n",
			err:   "[1:5] unexpected end content",
		},
		"two spaces before a mapping": {
			input: "a\n...  b: 1\n",
			err:   "[2:6] unexpected end content",
		},
		"plain scalar": {
			input: "a\n... b\n",
			err:   "[2:5] unexpected end content",
		},
		"anchored scalar": {
			input: "a\n... &x b\n",
			err:   "[2:5] unexpected end content",
		},
		"comment": {
			input: "a\n... # c\nb: 1\n",
			want:  []string{"a\n...", "b: 1"},
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		for modeName, mode := range modes {
			t.Run(name+" "+modeName, func(t *testing.T) {
				t.Parallel()

				f, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), mode)
				if tc.err != "" {
					require.Error(t, err)
					assert.True(t, strings.HasPrefix(err.Error(), tc.err), err.Error())

					return
				}

				require.NoError(t, err)

				got := make([]string, 0, len(f.Docs))
				for _, doc := range f.Docs {
					got = append(got, doc.String())
				}

				assert.Equal(t, tc.want, got)
			})
		}
	}
}

func TestParse_AnchorAboveAlias(t *testing.T) {
	t.Parallel()

	// YAML does not let an alias carry an anchor. Go-yaml refuses an
	// anchor before an alias on one line. But it reads an anchor on a line
	// above an alias as a property of the alias. The copy refuses both. It
	// accepts a tag on an alias, and it accepts an anchor over a tagged
	// alias.
	tcs := map[string]struct {
		input string
		// The text of the document, when the input parses.
		want string
		// The message of the error, with its position, when the input does
		// not parse.
		err string
	}{
		"anchor above an alias in a flow sequence": {
			input: "[&x\n *y]\n",
			err:   "[2:2] unexpected scalar value type",
		},
		"anchor above an alias in a flow mapping": {
			input: "{a: &x\n *y}\n",
			err:   "[2:2] unexpected scalar value type",
		},
		"anchor above an alias in a block mapping": {
			input: "a: &x\n  *y\n",
			err:   "[2:3] unexpected scalar value type",
		},
		"anchor above a blank line and an alias": {
			input: "a: &x\n\n  *y\n",
			err:   "[3:3] unexpected scalar value type",
		},
		"anchor above an alias in a block sequence": {
			input: "- &x\n  *y\n",
			err:   "[2:3] unexpected scalar value type",
		},
		"anchor above an alias at the root": {
			input: "&x\n*y\n",
			err:   "[2:1] unexpected scalar value type",
		},
		"anchor above a comment line and an alias": {
			input: "- &x\n  # c\n  *y\n",
			err:   "[3:3] unexpected scalar value type",
		},
		"anchor and comment above an alias": {
			input: "[&x # c\n *y]\n",
			err:   "[2:2] unexpected scalar value type",
		},
		"tag and anchor above an alias in a flow sequence": {
			input: "[!t &x\n *y]\n",
			err:   "[2:2] unexpected scalar value type",
		},
		"tag and anchor above an alias in a flow pair": {
			input: "[a: !t &x\n *y]\n",
			err:   "[2:2] unexpected scalar value type",
		},
		"scalar tag and anchor above an alias in a block mapping": {
			input: "a: !!str &x\n  *y\n",
			err:   "[2:3] unexpected scalar value type",
		},
		"scalar tag and anchor above an alias at the root": {
			input: "!!str &x\n*y\n",
			err:   "[2:1] unexpected scalar value type",
		},
		"scalar tag and anchor above an alias in a block sequence": {
			input: "- !!int &x\n  *y\n",
			err:   "[2:3] unexpected scalar value type",
		},
		"scalar tag and anchor above an alias in a flow sequence": {
			input: "[!!str &x\n *y]\n",
			err:   "[2:2] unexpected scalar value type",
		},
		"scalar tag and anchor above an alias in a flow mapping": {
			input: "{a: !!str &x\n *y}\n",
			err:   "[2:2] unexpected scalar value type",
		},
		"anchor before an alias on one line": {
			input: "[&x *y]\n",
			err:   "[1:5] unexpected scalar value type",
		},
		"tag on an alias in a flow sequence": {
			input: "[!t *y]\n",
			want:  "[!t *y]",
		},
		"tag above an alias": {
			input: "a: !t\n  *y\n",
			want:  "a: !t *y",
		},
		"anchor and tag above an alias": {
			input: "[&x !t\n *y]\n",
			want:  "[&x !t *y]",
		},
		"anchor and tag before an alias": {
			input: "[&x !t *y]\n",
			want:  "[&x !t *y]",
		},
		"anchor and scalar tag before an alias": {
			input: "a: &x !!str *y\n",
			want:  "a: &x !!str *y",
		},
		"anchor above a tagged alias in a block mapping": {
			input: "a: &x\n  !t *y\n",
			want:  "a: &x !t *y",
		},
		"anchor above a tagged alias in a flow mapping": {
			input: "{a: &x\n !t *y}\n",
			want:  "{a: &x !t *y}",
		},
		"anchor on a mapping with an alias key at the root": {
			input: "&x\n*y : v\n",
		},
		"scalar tag and anchor on a mapping with an alias key at the root": {
			input: "!!str &x\n*y : v\n",
		},
		"scalar tag and anchor on a mapping with an alias key": {
			input: "a: !!str &x\n  *y : v\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), 0)
			if tc.err != "" {
				require.Error(t, err)
				assert.True(t, strings.HasPrefix(err.Error(), tc.err), err.Error())

				return
			}

			require.NoError(t, err)

			if tc.want != "" {
				require.Len(t, f.Docs, 1)
				assert.Equal(t, tc.want, f.Docs[0].String())
			}
		})
	}
}

func TestParse_CommentAfterFlowCollectionEnd(t *testing.T) {
	t.Parallel()

	// With comments, a flow sequence keeps the comment after its "[" and
	// the line comment after its "]" in one comment group. Go-yaml keeps
	// only the comment after the "]".
	tcs := map[string]struct {
		input string
		// The text of the document body with comments.
		want string
		// The text of the document body that go-yaml gives with comments.
		upstream string
	}{
		"empty sequence at the root": {
			input:    "[ # c\n] # d\n",
			want:     "[] # c\n# d",
			upstream: "[] # d",
		},
		"sequence with an item in a block mapping": {
			input:    "a: [ # c\n  1] # d\n",
			want:     "a: [1] # c\n# d",
			upstream: "a: [1] # d",
		},
		"sequence with an item in a block sequence": {
			input:    "- [ # c\n  1] # d\n",
			want:     "- [1] # c\n  # d",
			upstream: "- [1] # d",
		},
		"empty mapping at the root": {
			input:    "{ # c\n} # d\n",
			want:     "{} # c\n# d",
			upstream: "{} # d",
		},
		"mapping with a pair in a block mapping": {
			input:    "a: { # c\n  b: 1} # d\n",
			want:     "a: {b: 1} # c\n# d",
			upstream: "a: {b: 1} # d",
		},
	}

	readings := map[string]func(src string) (*ast.File, error){
		"bytes": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
		},
		"scanner tokens": func(src string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			up, err := parser.ParseBytes([]byte(tc.input), parser.ParseComments)
			require.NoError(t, err)
			require.Len(t, up.Docs, 1)
			assert.Equal(t, tc.upstream, up.Docs[0].Body.String())

			for reading, parse := range readings {
				f, err := parse(tc.input)
				require.NoError(t, err, reading)
				require.Len(t, f.Docs, 1, reading)
				assert.Equal(t, tc.want, f.Docs[0].Body.String(), reading)
			}
		})
	}
}

func TestParse_CommentAfterFlowMappingStart(t *testing.T) {
	t.Parallel()

	// With comments, a flow mapping keeps the comment after its "{" in its
	// comment group, as a flow sequence keeps the comment after its "[".
	// Go-yaml drops the comment after the "{".
	tcs := map[string]struct {
		input string
		// The text of the document body with comments.
		want string
		// The text of the document body that go-yaml gives with comments,
		// or empty when go-yaml refuses the input.
		upstream string
	}{
		"empty mapping at the root": {
			input:    "{ # c\n}\n",
			want:     "{} # c",
			upstream: "{}",
		},
		"empty mapping in a block mapping": {
			input:    "a: { # c\n  }\n",
			want:     "a: {} # c",
			upstream: "a: {}",
		},
		"mapping with a pair at the root": {
			input:    "{ # c\n  a: 1}\n",
			want:     "{a: 1} # c",
			upstream: "{a: 1}",
		},
		"empty mapping as an explicit key": {
			input: "? { # c\n  }\n: v\n",
			want:  "? {} # c: v",
		},
	}

	readings := map[string]func(src string) (*ast.File, error){
		"bytes": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
		},
		"scanner tokens": func(src string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			up, err := parser.ParseBytes([]byte(tc.input), parser.ParseComments)
			if tc.upstream == "" {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				require.Len(t, up.Docs, 1)
				assert.Equal(t, tc.upstream, up.Docs[0].Body.String())
			}

			for reading, parse := range readings {
				f, err := parse(tc.input)
				require.NoError(t, err, reading)
				require.Len(t, f.Docs, 1, reading)
				assert.Equal(t, tc.want, f.Docs[0].Body.String(), reading)
			}
		})
	}
}

func TestParse_AnchoredValueUnderScalarTag(t *testing.T) {
	t.Parallel()

	// An anchor under a reserved scalar tag, such as "!!str", can stand
	// apart from its value, as before a collection or above a value on a
	// later line. The parse then reads the token group after that value.
	// Go-yaml skips that group, so it loses the next key or entry.
	tcs := map[string]struct {
		input string
		// The text of the document.
		want string
		// The text of the document in the parse with comments, when it
		// differs from want.
		commented string
	}{
		"flow sequence in a block mapping": {
			input: "p: !!str &k [1]\nq: 1\n",
			want:  "p: !!str &k [1]\nq: 1",
		},
		"flow sequence before two keys": {
			input: "p: !!str &k [1]\nq: 1\nr: 2\n",
			want:  "p: !!str &k [1]\nq: 1\nr: 2",
		},
		"string on the line below the anchor": {
			input: "p: !!str &k\n  foo\nq: 1\n",
			want:  "p: !!str &k foo\nq: 1",
		},
		"integer on the line below the anchor": {
			input: "p: !!int &k\n  5\nq: 1\n",
			want:  "p: !!int &k 5\nq: 1",
		},
		"anchor and flow sequence on the line below the tag": {
			input: "p: !!str\n  &k [1]\nq: 1\n",
			want:  "p: !!str &k [1]\nq: 1",
		},
		"flow sequence in a block sequence": {
			input: "- !!str &k [1]\n- 2\n",
			want:  "- !!str &k [1]\n- 2",
		},
		"flow sequence in a flow sequence": {
			input: "[!!str &k [1], 2]\n",
			want:  "[!!str &k [1], 2]",
		},
		"flow sequence in a flow mapping": {
			input: "{a: !!str &k [1], b: 2}\n",
			want:  "{a: !!str &k [1], b: 2}",
		},
		"comment line after the flow sequence": {
			input:     "p: !!str &k [1]\n# c\nq: 1\n",
			want:      "p: !!str &k [1]\nq: 1",
			commented: "p: !!str &k [1]\n# c\nq: 1",
		},
		"comment line after the flow sequence in a block sequence": {
			input:     "- !!str &k [1]\n# c\n- 2\n",
			want:      "- !!str &k [1]\n- 2",
			commented: "- !!str &k [1]\n# c\n- 2",
		},
		"comment line after the integer on the line below the anchor": {
			input:     "p: !!int &k\n  4\n# c\nq: 1\n",
			want:      "p: !!int &k 4\nq: 1",
			commented: "p: !!int &k 4\n# c\nq: 1",
		},
		"anchor and scalar on the line below the tag": {
			input: "p: !!str\n  &k foo\nq: 1\n",
			want:  "p: !!str &k foo\nq: 1",
		},
		"anchor and scalar on the line of the tag": {
			input: "p: !!str &k foo\nq: 1\n",
			want:  "p: !!str &k foo\nq: 1",
		},
	}

	readings := map[string]func(src string, mode yamlparse.Mode) (*ast.File, error){
		"bytes": func(src string, mode yamlparse.Mode) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), mode)
		},
		"scanner tokens": func(src string, mode yamlparse.Mode) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), mode)
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			commented := tc.commented
			if commented == "" {
				commented = tc.want
			}

			for reading, parse := range readings {
				f, err := parse(tc.input, 0)
				require.NoError(t, err, reading)
				require.Len(t, f.Docs, 1, reading)
				assert.Equal(t, tc.want, f.Docs[0].String(), reading)

				// With comments, a comment line after the value is the
				// group that go-yaml skips, so go-yaml loses the comment.
				f, err = parse(tc.input, yamlparse.ParseComments)
				require.NoError(t, err, reading)
				require.Len(t, f.Docs, 1, reading)
				assert.Equal(t, commented, f.Docs[0].String(), reading)
			}
		})
	}
}

func TestParse_EmptyScalarTagInBlockCollection(t *testing.T) {
	t.Parallel()

	// A secondary scalar tag without content in a block collection holds a
	// null, as it does at the end of the document. An anchor can stand
	// before the tag. Go-yaml reads the next entry or key as the content
	// of the tag, and it refuses that token.
	tcs := map[string]struct {
		input string
		// The text of the document, when the input parses.
		want string
		// The message of the error, with its position, when the input does
		// not parse.
		err string
		// The tag holds content, so the check of the null does not apply.
		content bool
		// The head comment of the anchor in the parse with comments, when
		// comment lines stand before the anchor.
		anchorComment string
		// The head comment of the tag in the parse with comments, when
		// comment lines stand between the anchor and the tag.
		tagComment string
	}{
		"anchor and tag before an entry": {
			input: "m:\n- &y !!str\n- x\n",
			want:  "m:\n- &y !!str \n- x",
		},
		"tag before an entry": {
			input: "- !!str\n- x\n",
			want:  "- !!str \n- x",
		},
		"anchor and tag before an alias of the anchor": {
			input: "- &y !!int\n- *y\n",
			want:  "- &y !!int \n- *y",
		},
		"anchor and tag before a comment line and an entry": {
			input: "- &y !!str\n# c\n- x\n",
			want:  "- &y !!str \n- x",
		},
		"anchor and tag before a key": {
			input: "a: &y !!int\nb: 1\n",
			want:  "a: &y !!int \nb: 1",
		},
		"tag before a key": {
			input: "a: !!bool\nb: 1\n",
			want:  "a: !!bool \nb: 1",
		},
		"anchor and tag before a key left of the key": {
			input: "a:\n  b: &y !!null\nc: 1\n",
			want:  "a:\n  b: &y !!null \nc: 1",
		},
		"anchor and tag in a compact mapping before an entry": {
			input: "- a: &y !!float\n- x\n",
			want:  "- a: &y !!float \n- x",
		},
		"anchor and tag on the value of an explicit key": {
			input: "? a\n: &y !!str\nb: 1\n",
			want:  "? a: &y !!str \nb: 1",
		},
		"anchor and tag on an explicit key before its colon": {
			input: "? &y !!null\n: b\n",
			want:  "? &y !!null : b",
		},
		"anchor and tag on an explicit key before a key": {
			input: "? &y !!str\nb: 1\n",
			want:  "? &y !!str :\nb: 1",
		},
		"anchor and tag on an explicit key at the end": {
			input: "? &y !!int\n",
			want:  "? &y !!int :",
		},
		"anchor and tag above content": {
			input:   "a: &y !!str\n  x\nb: 1\n",
			want:    "a: &y !!str x\nb: 1",
			content: true,
		},
		"anchor and tag on a later line above an entry": {
			input: "- &y\n  !!str\n- x\n",
			want:  "- &y !!str \n- x",
		},
		"comment line before a tag before a key": {
			input: "a:\n  # c\n  !!str\nb: 1\n",
			want:  "a: !!str \nb: 1",
		},
		"comment line before a tag before an entry": {
			input: "-\n  # c\n  !!str\n- 1\n",
			want:  "- !!str \n- 1",
		},
		"comment line between an anchor and a tag before a key": {
			input:      "a: &y\n  # c\n  !!str\nb: 1\n",
			want:       "a: &y !!str \nb: 1",
			tagComment: "# c",
		},
		"comment line between an anchor and a tag before an entry": {
			input:      "- &y\n  # c\n  !!str\n- 1\n",
			want:       "- &y !!str \n- 1",
			tagComment: "# c",
		},
		"comment lines before and after an anchor before a tag": {
			input:         "a:\n  # h\n  &y\n  # c\n  # d\n  !!str\nb: 1\n",
			want:          "a: &y !!str \nb: 1",
			anchorComment: "# h",
			tagComment:    "# c\n# d",
		},
		"tag below an anchor and a comment line at the column of the entry": {
			input: "- &y\n  # c\n!!str\n- x\n",
			err:   "[3:1] value is not allowed in this context",
		},
		"tag below an anchor at the column of the key": {
			input: "a: &y\n!!str\n",
			err:   "[2:1] non-map value is specified",
		},
		"tag below an anchor at the column of the entry": {
			input: "- &y\n!!str\n- x\n",
			err:   "[2:1] value is not allowed in this context",
		},
		"tag below an anchor at the column of a nested key": {
			input: "a:\n  b: &y\n  !!str\n  c: x\n",
			err:   "[3:3] non-map value is specified",
		},
		"tags on empty scalars of the YAML test suite": {
			input: "- !!str\n-\n  !!null : a\n  b: !!str\n- !!str : !!null\n",
			want:  "- !!str \n- !!null null: a\n  b: !!str \n- !!str : !!null ",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for _, mode := range []yamlparse.Mode{0, yamlparse.ParseComments} {
				f, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), mode)
				if tc.err != "" {
					require.Error(t, err)
					assert.True(t, strings.HasPrefix(err.Error(), tc.err), err.Error())

					continue
				}

				require.NoError(t, err)
				require.Len(t, f.Docs, 1)

				if mode == 0 {
					assert.Equal(t, tc.want, f.Docs[0].String())
				}

				tags := ast.Filter(ast.TagType, f.Docs[0].Body)
				require.NotEmpty(t, tags)

				tag, ok := tags[0].(*ast.TagNode)
				require.True(t, ok)

				if !tc.content {
					assert.IsType(t, &ast.NullNode{}, tag.Value)
				}

				if mode != yamlparse.ParseComments {
					continue
				}

				if tc.tagComment != "" {
					require.NotNil(t, tag.GetComment())
					assert.Equal(t, tc.tagComment, tag.GetComment().String())
				}

				if tc.anchorComment != "" {
					anchors := ast.Filter(ast.AnchorType, f.Docs[0].Body)
					require.NotEmpty(t, anchors)
					require.NotNil(t, anchors[0].GetComment())
					assert.Equal(t, tc.anchorComment, anchors[0].GetComment().String())
				}
			}
		})
	}
}

func TestParse_AnchoredMergeKey(t *testing.T) {
	t.Parallel()

	// An anchor before a "<<" merge key on its line anchors the key, as an
	// anchor before any other key does. Go-yaml anchors the mapping, and
	// it refuses the anchor after a "?". An anchor at the end of the line
	// of a "?", or of the start of an entry of a flow mapping, anchors the
	// "<<" on a later line too. It anchors another scalar there the same
	// way.
	tcs := map[string]struct {
		input string
		// The text of the document, when the input parses.
		want string
		// The message of the error, when the input does not parse.
		msg string
	}{
		"explicit key in a flow mapping below a merge tag and an anchor": {
			input: "{? !!merge &x\n << : {a: 1}}\n",
			want:  "{? !!merge &x <<:\n      {a: 1}}\n",
		},
		"key below the anchor of an explicit key above its colon": {
			input: "? &x\n  <<\n: {a: 1}\n",
			want:  "? &x <<: {a: 1}\n",
		},
		"implicit key": {
			input: "&x <<: {a: 1}\n",
			want:  "&x <<: {a: 1}\n",
		},
		"implicit key before another key": {
			input: "&x <<: {a: 1}\nd: 2\n",
			want:  "&x <<: {a: 1}\nd: 2\n",
		},
		"implicit key after another key": {
			input: "m:\n  b: 2\n  &x <<: {a: 1}\n",
			want:  "m:\n  b: 2\n  &x <<: {a: 1}\n",
		},
		"implicit key in a flow mapping": {
			input: "{&x <<: {a: 1}}\n",
			want:  "{&x <<: {a: 1}}\n",
		},
		"implicit key of an item": {
			input: "- &x <<: {a: 1}\n- *x\n",
			want:  "- &x <<: {a: 1}\n- *x\n",
		},
		"implicit key after a merge tag": {
			input: "!!merge &x <<: {a: 1}\n",
			want:  "!!merge &x <<: {a: 1}\n",
		},
		"explicit key in a flow mapping": {
			input: "{? &x << : {a: 1}}\n",
			want:  "{? &x <<: {a: 1}}\n",
		},
		"explicit key in a flow sequence": {
			input: "[? &x << : {a: 1}]\n",
			want:  "[ ? &x <<: {a: 1}]\n",
		},
		"explicit key after a merge tag in a flow mapping": {
			input: "{? !!merge &x << : {a: 1}}\n",
			want:  "{? !!merge &x <<: {a: 1}}\n",
		},
		"explicit key above its colon": {
			input: "? &x <<\n: {a: 1}\n",
			want:  "? &x <<: {a: 1}\n",
		},
		"explicit key above its colon after a merge tag": {
			input: "? !!merge &x <<\n: {a: 1}\n",
			want:  "? !!merge &x <<: {a: 1}\n",
		},
		"explicit key above its colon before a merge tag": {
			input: "? &x !!merge <<\n: {a: 1}\n",
			want:  "? &x !!merge <<: {a: 1}\n",
		},
		"explicit key above its colon in a flow mapping": {
			input: "{? &x <<\n : {a: 1}}\n",
			want:  "{? &x <<:\n   {a: 1}}\n",
		},
		"explicit key below its anchor in a flow mapping": {
			input: "{? &x\n << : {a: 1}}\n",
			want:  "{? &x <<:\n      {a: 1}}\n",
		},
		"explicit key above its colon below its anchor in a flow mapping": {
			input: "{? &x\n <<\n : {a: 1}}\n",
			want:  "{? &x <<:\n   {a: 1}}\n",
		},
		"explicit key below its anchor and a comment line in a flow mapping": {
			input: "{? &x\n # c\n << : {a: 1}}\n",
			want:  "{? &x <<:\n      {a: 1}}\n",
		},
		"explicit key below its anchor in a flow sequence": {
			input: "[? &x\n << : {a: 1}]\n",
			want:  "[ ? &x <<:\n      {a: 1}]\n",
		},
		"implicit key below its anchor in a flow mapping": {
			input: "{&x\n << : {a: 1}}\n",
			want:  "{&x <<:\n      {a: 1}}\n",
		},
		"anchor on the line above the merge key": {
			// Control: the anchor names the mapping.
			input: "&x\n<<: {a: 1}\n",
			want:  "&x\n<<: {a: 1}\n",
		},
		"anchor on the line of a value": {
			// Control: go-yaml reads the same.
			input: "a: &x <<\n",
			want:  "a: &x <<\n",
		},
		"implicit key on the line of a colon": {
			// YAML refuses a block mapping on the line of a key, as in "m:
			// a: 1". Go-yaml reads {m: {a: 1}}.
			input: "m: &q <<: {a: 1}\n",
			msg:   "mapping value is not allowed in this context",
		},
		"implicit key after a merge tag on the line of a colon": {
			input: "m: !!merge &q <<: {a: 1}\n",
			msg:   "mapping value is not allowed in this context",
		},
		// A ":" on the line of the "<<" makes the "<<" the first key of a
		// block mapping below the "?". The anchor names that mapping, as
		// it does in "? &x\n  a : 1". Go-yaml refuses the anchor.
		"anchor on the line of the indicator above the merge key": {
			input: "? &x\n  << : {a: 1}\n",
			want:  "? &x\n  <<: {a: 1}:\n",
		},
		"anchor on the line of the indicator above the merge key and a comment line": {
			input: "? &x\n  # c\n  << : {a: 1}\n",
			want:  "? &x\n  <<: {a: 1}:\n",
		},
		"anchor on the line of the indicator above the merge key and a value": {
			input: "? &x\n  <<: {a: 1}\n: 2\n",
			want:  "? &x\n  <<: {a: 1}: 2\n",
		},
		"string tag before an anchored merge key": {
			// A core scalar tag makes the "<<" a scalar, as in "!!str <<:
			// {a: 1}", whether or not an anchor sits between. The scanner
			// copy reads it as a plain scalar.
			input: "!!str &x <<: {a: 1}\n",
			want:  "!!str &x <<: {a: 1}\n",
		},
		"int tag before an anchored merge key and another key": {
			input: "!!int &x <<: {a: 1}\nb: 2\n",
			want:  "!!int &x <<: {a: 1}\nb: 2\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), 0)

			if tc.msg != "" {
				var syntaxErr *yaml.SyntaxError

				require.ErrorAs(t, err, &syntaxErr)
				assert.Equal(t, tc.msg, syntaxErr.Message)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, f.String())
		})
	}
}

func TestParse_ColonCommentAboveValue(t *testing.T) {
	t.Parallel()

	// With comments, the line comment after the ":" of an implicit block
	// key can precede a value that starts on a later line. The node of the
	// value that the printer writes last on the line of the key takes that
	// comment. Go-yaml gives it to the key, and the printer writes it
	// before the ":".
	tcs := map[string]struct {
		input string
		// The text of the file with comments.
		want string
		// The text of the file that go-yaml gives with comments, or empty
		// when it is the same as want.
		upstream string
	}{
		"scalar": {
			input:    "a: # d\n  b\n",
			want:     "a: b # d\n",
			upstream: "a # d: b\n",
		},
		"scalar above another key": {
			input:    "a: # d\n  b\nc: e\n",
			want:     "a: b # d\nc: e\n",
			upstream: "a # d: b\nc: e\n",
		},
		"alias": {
			input:    "x: &y 1\na: # d\n  *y\n",
			want:     "x: &y 1\na: *y # d\n",
			upstream: "x: &y 1\na # d: *y\n",
		},
		"block scalar": {
			input:    "a: # d\n  |\n    b\n",
			want:     "a: | # d\n    b\n",
			upstream: "a # d: |\n    b\n",
		},
		"scalar below a comment line": {
			input:    "a: # d\n  # d2\n  b\n",
			want:     "a: b # d\n# d2\n",
			upstream: "a # d: b # d2\n",
		},
		"anchor of a scalar": {
			input:    "a: # d\n  &x b\n",
			want:     "a: &x b # d\n",
			upstream: "a # d: &x b\n",
		},
		"tag of a scalar": {
			input:    "a: # d\n  !t b\n",
			want:     "a: !t b # d\n",
			upstream: "a # d: !t b\n",
		},
		"anchor of a block mapping": {
			input:    "a: # d\n  &x\n  b: c\n",
			want:     "a: &x # d\n  b: c\n",
			upstream: "a # d: &x\n  b: c\n",
		},
		"tag of a block mapping": {
			input:    "a: # d\n  !t\n  b: c\n",
			want:     "a: !t\n  b: c\n",
			upstream: "a # d: !t\n  b: c\n",
		},
		"anchor above the tag of a block mapping": {
			input:    "a: # d\n  &x !t\n  b: c\n",
			want:     "a: &x !t\n  b: c\n",
			upstream: "a # d: &x !t\n  b: c\n",
		},
		"tag of a flow sequence": {
			input:    "a: # d\n  !t [b]\n",
			want:     "a: !t [b] # d\n",
			upstream: "a # d: !t [b]\n",
		},
		"anchor of a flow sequence": {
			input:    "a: # d\n  &x [b]\n",
			want:     "a: &x [b] # d\n",
			upstream: "a # d: &x [b]\n",
		},
		"scalar with a line comment": {
			input:    "a: # d\n  b # e\n",
			want:     "a: b # d\n# e\n",
			upstream: "a # d: b # e\n",
		},
		"literal scalar with a line comment": {
			input:    "a: # d\n  | # e\n    b\n",
			want:     "a: | # d\n    b\n",
			upstream: "a # d: | # e\n    b\n",
		},
		"folded scalar with a line comment": {
			input:    "a: # d\n  > # e\n    b\n",
			want:     "a: > # d\n    b\n",
			upstream: "a # d: > # e\n    b\n",
		},
		"folded scalar below a comment line": {
			input:    "a: # d\n  # d2\n  >\n    b\n",
			want:     "a: > # d\n    b\n",
			upstream: "a # d: > # d2\n    b\n",
		},
		"literal scalar below a comment line in a nested mapping": {
			input:    "p:\n  a: # d\n    # d2\n    |\n      b\n",
			want:     "p:\n  a: | # d\n      b\n",
			upstream: "p:\n  a # d: | # d2\n      b\n",
		},
		"anchor of a literal scalar with a line comment": {
			input:    "a: # d\n  &x | # e\n    b\n",
			want:     "a: &x | # d\n    b\n",
			upstream: "a # d: &x | # e\n    b\n",
		},
		"scalar in a nested mapping": {
			input:    "p:\n  a: # d\n    b\n",
			want:     "p:\n  a: b # d\n",
			upstream: "p:\n  a # d: b\n",
		},
		"scalar in a sequence item": {
			input:    "- a: # d\n    b\n",
			want:     "- a: b # d\n",
			upstream: "- a # d: b\n",
		},
		"tag without a value": {
			input:    "a: # d\n  !t\n",
			want:     "a: !t # d\n",
			upstream: "a # d: !t \n",
		},
		"deeper block sequence": {
			input: "a: # d\n  - b\n",
			want:  "a: # d\n  - b\n",
		},
		"block sequence at the column of the key": {
			input: "a: # d\n- b\n",
			want:  "a: # d\n- b\n",
		},
		"deeper flow sequence": {
			input: "a: # d\n  [b]\n",
			want:  "a: # d\n  [b]\n",
		},
		"block mapping": {
			input: "a: # d\n  b: c\n",
			want:  "a: # d\n  b: c\n",
		},
		"explicit key": {
			input: "? a\n: # d\n  1\n",
			want:  "? a: 1\n",
		},
		"pair in a flow mapping": {
			input: "{a: # d\n b}\n",
			want:  "{a # d: b}\n",
		},
	}

	readings := map[string]func(src string) (*ast.File, error){
		"bytes": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
		},
		"scanner tokens": func(src string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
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

			for reading, parse := range readings {
				f, err := parse(tc.input)
				require.NoError(t, err, reading)
				assert.Equal(t, tc.want, f.String(), reading)
			}
		})
	}
}

func TestParse_AliasKeyText(t *testing.T) {
	t.Parallel()

	// The copy compares an alias key by its anchor name, so two alias keys
	// to different anchors are two keys. Go-yaml gives every alias key the
	// same empty text and refuses the second one.
	tcs := map[string]struct {
		input string
		// The end of the message of the error, or empty when the parse
		// accepts the input.
		err string
	}{
		"explicit keys in a block mapping": {
			input: "x: &x 1\ny: &y 2\nm:\n  ? *x\n  : 1\n  ? *y\n  : 2\n",
		},
		"explicit keys in a flow mapping": {
			input: "x: &x 1\ny: &y 2\nm: {? *x : 1, ? *y : 2}\n",
		},
		"explicit key after an empty quoted key": {
			input: "x: &x 1\nm:\n  \"\": 1\n  ? *x\n  : 2\n",
		},
		"implicit keys in a flow mapping": {
			input: "x: &x 1\ny: &y 2\nm: {*x : 1, *y : 2}\n",
		},
		"implicit key after an empty quoted key in a flow mapping": {
			input: "x: &x 1\nm: {\"\": 1, *x : 2}\n",
		},
		"implicit key after an explicit key in a block mapping": {
			input: "x: &x 1\ny: &y 2\nm:\n  ? *x\n  : 1\n  *y : 2\n",
		},
		"alias key and the quoted key that spells it": {
			input: "x: &x 1\nm:\n  ? *x\n  : a\n  ? '*x'\n  : b\n",
		},
		"tagged alias key and the quoted key that spells it": {
			input: "x: &x 1\nm: {!!str *x : 1, '*x': 2}\n",
		},
		"tagged alias key and an alias key to the same anchor": {
			input: "x: &x 1\nm: {!!str *x : 1, *x : 2}\n",
			err:   "already defined at [2:5]",
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		for modeName, mode := range modes {
			t.Run(name+" "+modeName, func(t *testing.T) {
				t.Parallel()

				_, err := yamlparse.ParseBytes([]byte(tc.input), mode)
				if tc.err == "" {
					require.NoError(t, err)

					return
				}

				var syntaxErr *yaml.SyntaxError

				require.ErrorAs(t, err, &syntaxErr)
				assert.True(t, strings.HasSuffix(syntaxErr.Message, tc.err), syntaxErr.Message)
			})
		}
	}
}

func TestParse_AliasKeyPath(t *testing.T) {
	t.Parallel()

	f, err := yamlparse.ParseBytes([]byte("x: &x 1\nm:\n  ? *x\n  : {k: v}\n"), 0)
	require.NoError(t, err)
	require.Len(t, f.Docs, 1)

	root, ok := f.Docs[0].Body.(*ast.MappingNode)
	require.True(t, ok)
	require.Len(t, root.Values, 2)

	m, ok := root.Values[1].Value.(*ast.MappingNode)
	require.True(t, ok)
	require.Len(t, m.Values, 1)

	entry := m.Values[0]
	assert.Equal(t, "$.m.*x", entry.GetPath(), "pair")

	key, ok := entry.Key.(*ast.MappingKeyNode)
	require.True(t, ok)
	assert.Equal(t, "$.m.*x", key.GetPath(), "key")

	value, ok := entry.Value.(*ast.MappingNode)
	require.True(t, ok)
	require.Len(t, value.Values, 1)
	assert.Equal(t, "$.m.*x.k", value.Values[0].Key.GetPath(), "key of the value")
}

func TestParse_DuplicateKeyByDecodedName(t *testing.T) {
	t.Parallel()

	// The copy compares the keys of a mapping by the name that a decode
	// into a map with string keys gives them. Go-yaml compares them by
	// their text, so it accepts "{null: 1, ~: 2}" and "{1: a, 0x1: b}".
	tcs := map[string]struct {
		input string
		// The message of the error and the position of its token, as the
		// lexer gives it, or empty when the parse accepts the input.
		err string
	}{
		"null and tilde in a flow mapping": {
			input: "{null: 1, ~: 2}\n",
			err:   `mapping key "~" already defined at [1:2] 1:11`,
		},
		"two spellings of null": {
			input: "{null: 1, Null: 2}\n",
			err:   `mapping key "Null" already defined at [1:2] 1:11`,
		},
		"null and tilde in a block mapping": {
			input: "null: 1\n~: 2\n",
			err:   `mapping key "~" already defined at [1:1] 2:1`,
		},
		"null and tilde as explicit keys": {
			input: "? null\n: 1\n? ~\n: 2\n",
			err:   `mapping key "~" already defined at [1:1] 3:1`,
		},
		"an integer and its hexadecimal spelling": {
			input: "{1: a, 0x1: b}\n",
			err:   `mapping key "0x1" already defined at [1:2] 1:8`,
		},
		"an integer and its octal spelling": {
			input: "{0o20: a, 16: b}\n",
			err:   `mapping key "16" already defined at [1:2] 1:11`,
		},
		"an integer and its signed spelling": {
			input: "{1: a, +1: b}\n",
			err:   `mapping key "+1" already defined at [1:2] 1:8`,
		},
		"an integer and a float of one value": {
			input: "{1: a, 1.0: b}\n",
			err:   `mapping key "1.0" already defined at [1:2] 1:8`,
		},
		"two spellings of true": {
			input: "{true: 1, True: 2}\n",
			err:   `mapping key "True" already defined at [1:2] 1:11`,
		},
		"two spellings of infinity": {
			input: "{.inf: a, .Inf: b}\n",
			err:   `mapping key ".Inf" already defined at [1:2] 1:11`,
		},
		"two spellings of negative infinity": {
			input: "{-.inf: a, -.Inf: b}\n",
			err:   `mapping key "-.Inf" already defined at [1:2] 1:12`,
		},
		"two spellings of NaN": {
			input: "{.nan: a, .NaN: b}\n",
			err:   `mapping key ".NaN" already defined at [1:2] 1:11`,
		},
		"a string that spells the name of NaN": {
			input: "NaN: a\n.nan: b\n",
			err:   `mapping key ".nan" already defined at [1:1] 2:1`,
		},
		"an integer and the quoted key that spells it": {
			input: "{1: a, \"1\": b}\n",
			err:   `mapping key "1" already defined at [1:2] 1:8`,
		},
		"an anchored null and a tagged null": {
			input: "{&a null: 1, !!null ~: 2}\n",
			err:   `mapping key "~" already defined at [1:2] 1:14`,
		},
		"a null of properties without content and a null": {
			input: "{&x : a, ~: b}\n",
			err:   `mapping key "~" already defined at [1:2] 1:10`,
		},
		"a null in two flow sequence keys": {
			input: "{[null]: a, [~]: b}\n",
			err:   `mapping key "[~]" already defined at [1:2] 1:13`,
		},
		"a null in two explicit flow sequence keys": {
			input: "{? [null] : a, ? [~] : b}\n",
			err:   `mapping key "[~]" already defined at [1:2] 1:16`,
		},
		"a null in two nested flow sequence keys": {
			input: "{[[~]]: a, [[null]]: b}\n",
			err:   `mapping key "[[null]]" already defined at [1:2] 1:12`,
		},
		"a null key and a quoted null key of flow mapping keys": {
			input: "{? {~: a} : 1, ? {\"null\": a} : 2}\n",
			err:   `mapping key "{null: a}" already defined at [1:2] 1:16`,
		},
		"a null value in two flow mapping keys": {
			input: "{? {a: ~} : 1, ? {a: null} : 2}\n",
			err:   `mapping key "{a: null}" already defined at [1:2] 1:16`,
		},
		"a null item and a quoted nil item of flow sequence keys": {
			input: "{[\"<nil>\"]: a, [~]: b}\n",
			err:   `mapping key "[~]" already defined at [1:2] 1:16`,
		},
		"a written null under a str tag and the quoted key that spells it": {
			input: "{!!str ~: a, \"~\": b}\n",
			err:   `mapping key "~" already defined at [1:2] 1:14`,
		},
		"an anchored written null under a str tag and the quoted key that spells it": {
			input: "{!!str &a ~: a, \"~\": b}\n",
			err:   `mapping key "~" already defined at [1:2] 1:17`,
		},
		"a written null under a str tag and a null of the same text": {
			input: "{!!str null: a, null: b}\n",
			err:   `mapping key "null" already defined at [1:2] 1:17`,
		},
		"a number under a binary tag and the quoted key that spells it": {
			input: "{!!binary 1e10: a, !!binary \"1e10\": b}\n",
			err:   `mapping key "1e10" already defined at [1:2] 1:20`,
		},
		"a binary tag without content and the empty string under one": {
			input: "? !!binary\n: a\n? !!binary \"\"\n: b\n",
			err:   `mapping key "" already defined at [1:1] 3:1`,
		},
		"a str tag without content and the empty key": {
			input: "? !!str\n: a\n? \"\"\n: b\n",
			err:   `mapping key "" already defined at [1:1] 3:1`,
		},
		"a number under a str tag and the quoted key that spells it": {
			input: "{&a !!str 0x1: a, \"0x1\": b}\n",
			err:   `mapping key "0x1" already defined at [1:2] 1:19`,
		},
		"an integer under a float tag and the integer": {
			input: "{!!float 1: a, 1: b}\n",
			err:   `mapping key "1" already defined at [1:2] 1:16`,
		},
		"an empty string under a null tag and a null": {
			input: "{!!null '': a, null: b}\n",
			err:   `mapping key "null" already defined at [1:2] 1:16`,
		},
		"a quoted number under a float tag and an integer of its value": {
			input: "{!!float \"1.0\": a, 1: b}\n",
			err:   `mapping key "1" already defined at [1:2] 1:20`,
		},
		"two spellings of the base64 text of some bytes under a binary tag": {
			input: "{!!binary \"aGk=\": a, !!binary \"a Gk=\": b}\n",
			err:   `mapping key "a Gk=" already defined at [1:2] 1:22`,
		},
		"a null item and a null tag over text in flow sequence keys": {
			input: "{[~]: a, [!!null x]: b}\n",
			err:   `mapping key "[x]" already defined at [1:2] 1:10`,
		},
		"a word and the word under an int tag that refuses it": {
			input: "{x: a, !!int x: b}\n",
			err:   `mapping key "x" already defined at [1:2] 1:8`,
		},
		"a null under a tag of a custom prefix and the empty key": {
			input: "%TAG !! tag:example.com,2000:\n---\n{!!x : a, \"\": b}\n",
			err:   `mapping key "" already defined at [3:2] 3:11`,
		},
		"bool keys of two values": {
			input: "{yes: 1, true: 2}\n",
		},
		"a tilde and the quoted tilde": {
			input: "{~: 1, \"~\": 2}\n",
		},
		"a hexadecimal integer and the quoted key that spells it": {
			input: "{0x1: a, \"0x1\": b}\n",
		},
		"one key in the flow mapping values of a tilde and the quoted tilde": {
			input: "{~: {a: 1}, \"~\": {a: 2}}\n",
		},
		"one key in the block mapping values of a tilde and the quoted tilde": {
			input: "~:\n  a: 1\n\"~\":\n  a: 2\n",
		},
		"one key in the sequence values of a tilde and the quoted tilde": {
			input: "{~: [{a: 1}], \"~\": [{a: 2}]}\n",
		},
		"one key in the values of a hexadecimal integer and the quoted key that spells it": {
			input: "{0x1: {a: 1}, \"0x1\": {a: 2}}\n",
		},
		"one key in the values of a null item and a quoted null item": {
			input: "{[null]: {a: 1}, [\"null\"]: {a: 2}}\n",
		},
		"one key in the values of a written null under a str tag and a null": {
			input: "{!!str ~: {a: 1}, null: {a: 2}}\n",
		},
		"a repeated key in the value of the quoted tilde beside a tilde": {
			input: "{~: {a: 1}, \"~\": {a: 2, a: 3}}\n",
			err:   `mapping key "a" already defined at [1:19] 1:25`,
		},
		"null and tilde with mapping values": {
			input: "{null: {a: 1}, ~: {a: 2}}\n",
			err:   `mapping key "~" already defined at [1:2] 1:16`,
		},
		"a null item and a quoted null item of flow sequence keys": {
			input: "{[~]: a, [\"null\"]: b}\n",
		},
		"a null item and a quoted null item spelled null": {
			input: "{[null]: a, [\"null\"]: b}\n",
		},
		"a null value and a quoted null value of flow mapping keys": {
			input: "{? {a: ~} : 1, ? {a: \"null\"} : 2}\n",
		},
		"a quoted nil key and a null key": {
			input: "{\"<nil>\": a, ~: b}\n",
		},
		"flow sequence keys of one item and of two items": {
			input: "{[a, b]: 1, [a b]: 2}\n",
		},
		"a flow sequence key and the quoted key of its decoded name": {
			input: "{[1, 2]: x, \"[1 2]\": y}\n",
		},
		"an integer and a float tag over its text": {
			input: "{100000000: a, !!float 100000000: b}\n",
		},
		"the empty key and a binary tag over the empty text": {
			input: "{\"\": a, !!binary \"\": b}\n",
		},
		"a string and a null tag over its text": {
			input: "{x: a, !!null x: b}\n",
		},
		"a string and a bool tag over its text": {
			input: "{yes: a, !!bool yes: b}\n",
		},
		"a string item and a null tag over its text in flow sequence keys": {
			input: "{[x]: a, [!!null x]: b}\n",
		},
		"one key in the values of a string and a null tag over its text": {
			input: "{x: {a: 1}, !!null x: {a: 2}}\n",
		},
		"a number under a str tag and the integer of its value": {
			input: "{!!str 0x1: a, 1: b}\n",
		},
		"two spellings of null under a binary tag": {
			input: "{!!binary null: a, !!binary NULL: b}\n",
		},
		"two spellings of a number under a binary tag": {
			input: "{!!binary 0x10: a, !!binary 0X10: b, !!binary 16: c}\n",
		},
		"a written null under a str tag and a null": {
			input: "{!!str ~: a, null: b}\n",
		},
		"a written null under a str tag and the empty key": {
			input: "{!!str ~: a, \"\": b}\n",
		},
		"an anchored written null under a str tag and the empty key": {
			input: "{!!str &a ~: a, \"\": b}\n",
		},
		"a null under a tag of a custom prefix and a null": {
			input: "%TAG !! tag:example.com,2000:\n---\n{!!x : a, null: b}\n",
		},
		"a flow sequence key and the quoted key that spells its text": {
			input: "{[a]: 1, \"[a]\": 2}\n",
		},
		"a quoted key and the flow sequence key of its text": {
			input: "{\"[a]\": 1, [a]: 2}\n",
		},
		"an explicit flow sequence key and the quoted key that spells its text": {
			input: "{? [a] : 1, \"[a]\": 2}\n",
		},
		"an explicit flow sequence key and the quoted key that spells its text in a block mapping": {
			input: "m:\n  ? [a]\n  : 1\n  '[a]': 2\n",
		},
		"a flow sequence key of an alias and the quoted key that spells its text": {
			input: "x: &x 1\nm: {? [*x] : 1, \"[*x]\": 2}\n",
		},
		"a flow sequence key of two items and the quoted key that spells its text": {
			input: "{? [a, b] : 1, \"[a, b]\": 2}\n",
		},
		"a flow mapping key and the quoted key that spells its text": {
			input: "{? {a: b} : 1, \"{a: b}\": 2}\n",
		},
		"a quoted key and the empty flow mapping key of its text": {
			input: "{\"{}\": 1, ? {} : 2}\n",
		},
		"a flow sequence key and a quoted key that escapes a byte before its text": {
			input: "{? [a] : 1, \"\\0[a]\": 2}\n",
		},
		"a flow sequence key whose path repeats the path of a key of another mapping": {
			input: "\"a'.'[b]\": 0\n\"'a'\":\n  ? [b]\n  : 1\n",
		},
		"a scalar key that spells the duplicate path of a flow sequence key of another mapping": {
			input: "\"a.b'.$'[c]\": 0\n\"a.b\": {[c]: 1}\n",
		},
		"a flow sequence key whose duplicate path a scalar key of another mapping spells": {
			input: "\"a.b\": {[c]: 1}\n\"a.b'.$'[c]\": 0\n",
		},
		"two flow sequence keys of one text": {
			input: "{[a]: 1, [a]: 2}\n",
			err:   `mapping key "[a]" already defined at [1:2] 1:10`,
		},
		"two explicit flow sequence keys of a plain and a quoted item": {
			input: "{? [a] : 1, ? [\"a\"] : 2}\n",
			err:   `mapping key "[a]" already defined at [1:2] 1:13`,
		},
		"a flow sequence key and a quoted key that spells its identity": {
			input: "{? [a, 0x1] : x, \"[a, 1]\": y}\n",
		},
		"a flow mapping key and the quoted key of its printed text": {
			input: "{? {~: a} : 1, \"{null: a}\": 2}\n",
		},
		"a flow sequence key and the quoted key of its printed text": {
			input: "{[~]: a, \"[null]\": b}\n",
		},
		"a quoted key and the flow sequence key that prints as its text": {
			input: "{\"[null]\": a, [Null]: b}\n",
		},
		"a flow sequence key and the quoted key that spells its tilde": {
			input: "{[~]: a, \"[~]\": b}\n",
		},
		"a quoted key that spells the identity of a later flow sequence key": {
			input: "{\"[<nil>]\": a, [~]: b}\n",
		},
		"flow sequence keys of one text and two identities": {
			input: "{[~]: a, [\"~\"]: b}\n",
		},
		"alias keys to anchors of one value": {
			input: "x: &x 1\ny: &y 1\nm: {? *x : 1, ? *y : 2}\n",
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		for modeName, mode := range modes {
			t.Run(name+" "+modeName, func(t *testing.T) {
				t.Parallel()

				_, err := yamlparse.ParseBytes([]byte(tc.input), mode)
				if tc.err == "" {
					require.NoError(t, err)

					_, err = yamlparse.ParseBytes([]byte(tc.input), mode, yamlparse.AllowDuplicateMapKey())
					require.NoError(t, err)

					return
				}

				var syntaxErr *yaml.SyntaxError

				require.ErrorAs(t, err, &syntaxErr)

				pos := syntaxErr.Token.Position
				assert.Equal(t, tc.err, fmt.Sprintf("%s %d:%d", syntaxErr.Message, pos.Line, pos.Column))

				_, err = yamlparse.ParseBytes([]byte(tc.input), mode, yamlparse.AllowDuplicateMapKey())
				require.NoError(t, err)
			})
		}
	}
}

func TestParse_DuplicateKeyByDecodedNamePath(t *testing.T) {
	t.Parallel()

	// A key keeps the path of its text, though the duplicate-key check
	// compares it by its decoded name.
	f, err := yamlparse.ParseBytes([]byte("{1: a, 0x1: b}\n"), 0, yamlparse.AllowDuplicateMapKey())
	require.NoError(t, err)
	require.Len(t, f.Docs, 1)

	m, ok := f.Docs[0].Body.(*ast.MappingNode)
	require.True(t, ok)
	require.Len(t, m.Values, 2)

	assert.Equal(t, "$.1", m.Values[0].Key.GetPath())
	assert.Equal(t, "$.0x1", m.Values[1].Key.GetPath())

	// A flow collection key and a quoted key that spells its text take one
	// path, though the check reads them as two keys.
	f, err = yamlparse.ParseBytes([]byte("{? [a] : 1, \"[a]\": 2}\n"), 0)
	require.NoError(t, err)
	require.Len(t, f.Docs, 1)

	m, ok = f.Docs[0].Body.(*ast.MappingNode)
	require.True(t, ok)
	require.Len(t, m.Values, 2)

	assert.Equal(t, "$.'[a]'", m.Values[0].Key.GetPath())
	assert.Equal(t, "$.'[a]'", m.Values[1].Key.GetPath())
}

func TestParse_DuplicateKeyOfNestedKey(t *testing.T) {
	t.Parallel()

	// The duplicate-key check files each key under its path. A key of a
	// nested mapping can take the path text of a key one level up, as
	// "$.'a.b'" for "a.b" and for "b'" below "'a". The check reads such
	// keys apart, and it still refuses two keys of one mapping.
	tcs := map[string]struct {
		input string
		// The message of the error and the position of its token, as the
		// lexer gives it, or empty when the parse accepts the input.
		err string
	}{
		"key of a nested block mapping": {
			input: "\"a.b\": v\n\"'a\":\n  \"b'\": w\n",
		},
		"key of a nested block mapping below a tagged key": {
			input: "!!null a.b: v\n\"'a\":\n  \"b'\": w\n",
		},
		"key of a nested flow mapping": {
			input: "{\"a.b\": v, \"'a\": {\"b'\": w}}\n",
		},
		"key of a mapping in a sequence": {
			input: "\"a[0].b\": v\n\"'a\":\n- \"b'\": w\n",
		},
		"repeated key of a nested mapping": {
			input: "\"'a\":\n  \"b'\": v\n  \"b'\": w\n",
			err:   `mapping key "b'" already defined at [2:3] 3:3`,
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		for modeName, mode := range modes {
			t.Run(name+" "+modeName, func(t *testing.T) {
				t.Parallel()

				_, err := yamlparse.ParseBytes([]byte(tc.input), mode)
				if tc.err == "" {
					require.NoError(t, err)

					return
				}

				var syntaxErr *yaml.SyntaxError

				require.ErrorAs(t, err, &syntaxErr)

				pos := syntaxErr.Token.Position
				assert.Equal(t, tc.err, fmt.Sprintf("%s %d:%d", syntaxErr.Message, pos.Line, pos.Column))
			})
		}
	}
}

func TestParseBytes_BlockScalarKey(t *testing.T) {
	t.Parallel()

	// The copy compares a block scalar key by its content, whatever its
	// header. Go-yaml compares it by its header, such as "|" or ">".
	tcs := map[string]struct {
		input string
		// The start of the error, or empty when the parse accepts the
		// input.
		err string
	}{
		"literal keys of two contents": {
			input: "? |\n  a\n: 1\n? |\n  b\n: 2\n",
		},
		"folded keys of two contents": {
			input: "? >\n  a\n: 1\n? >\n  b\n: 2\n",
		},
		"literal keys of two contents without colons": {
			input: "? |\n  a\n? |\n  b\n",
		},
		"literal key and the quoted key of its header": {
			input: "? |\n  a\n: 1\n\"|\": 2\n",
		},
		"stripped key and the tilde key": {
			input: "? |-\n  ~\n: x\n~: y\n",
		},
		"integer tagged key and a stripped key of its content": {
			input: "? !!int |-\n  0x1\n: x\n? |-\n  0x1\n: y\n",
		},
		"literal keys of one content": {
			input: "? |\n  a\n: 1\n? |\n  a\n: 2\n",
			err:   `[4:1] mapping key "a\n" already defined at [1:1]`,
		},
		"literal and kept literal keys of one content": {
			input: "? |\n  a\n: 1\n? |+\n  a\n: 2\n",
			err:   `[4:1] mapping key "a\n" already defined at [1:1]`,
		},
		"literal and folded keys of one content": {
			input: "? |\n  a\n: 1\n? >\n  a\n: 2\n",
			err:   `[4:1] mapping key "a\n" already defined at [1:1]`,
		},
		"quoted key and a literal key of its content": {
			input: "\"a\\n\": 1\n? |\n  a\n: 2\n",
			err:   `[2:1] mapping key "a\n" already defined at [1:1]`,
		},
		"stripped key and a plain key of its content": {
			input: "? |-\n  a\n: 1\na: 2\n",
			err:   `[4:1] mapping key "a" already defined at [1:1]`,
		},
		"stripped key and an integer key of its content": {
			input: "? |-\n  1\n: x\n1: y\n",
			err:   `[4:1] mapping key "1" already defined at [1:1]`,
		},
		"stripped key and an integer key of its value": {
			input: "? |-\n  1\n: x\n0x1: y\n",
			err:   `[4:1] mapping key "0x1" already defined at [1:1]`,
		},
		"integer tagged key and an integer key of its value": {
			input: "? !!int |-\n  0x1\n: x\n1: y\n",
			err:   `[4:1] mapping key "1" already defined at [1:1]`,
		},
		"stripped key and a null key of its content": {
			input: "? |-\n  null\n: x\nnull: y\n",
			err:   `[4:1] mapping key "null" already defined at [1:1]`,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			if tc.err == "" {
				require.NoError(t, err)

				return
			}

			require.Error(t, err)
			assert.True(t, strings.HasPrefix(err.Error(), tc.err), "error: %v", err)

			_, err = yamlparse.ParseBytes([]byte(tc.input), 0, yamlparse.AllowDuplicateMapKey())
			require.NoError(t, err)
		})
	}

	// The key and the nodes of its value take paths through the content.
	f, err := yamlparse.ParseBytes([]byte("? |\n  a\n: {x: 1}\n"), 0)
	require.NoError(t, err)
	require.Len(t, f.Docs, 1)

	m, ok := f.Docs[0].Body.(*ast.MappingNode)
	require.True(t, ok)
	require.Len(t, m.Values, 1)

	assert.Equal(t, "$.a\n", m.Values[0].Key.GetPath())

	value, ok := m.Values[0].Value.(*ast.MappingNode)
	require.True(t, ok)
	require.Len(t, value.Values, 1)

	assert.Equal(t, "$.a\n.x", value.Values[0].Key.GetPath())
}

func TestParse_ColonlessKeyDuplicate(t *testing.T) {
	t.Parallel()

	// The copy checks a key of a flow mapping that no ":" follows against
	// the other keys of the mapping. Go-yaml skips that check, so it reads
	// "{a, a}" and "{a: 1, a}" as {a: null}.
	tcs := map[string]struct {
		input string
		// The text of the document, when the input parses.
		want string
		// The message of the error, when the input does not parse.
		msg string
	}{
		"two keys without a colon": {
			input: "{a, a}\n",
			msg:   `mapping key "a" already defined at [1:2]`,
		},
		"a key without a colon after a key with a colon": {
			input: "{a: 1, a}\n",
			msg:   `mapping key "a" already defined at [1:2]`,
		},
		"a key with a colon after a key without a colon": {
			input: "{a, a: 2}\n",
			msg:   `mapping key "a" already defined at [1:2]`,
		},
		"a key without a colon after another key": {
			input: "{a, b, a}\n",
			msg:   `mapping key "a" already defined at [1:2]`,
		},
		"a key without a colon after a key with an empty value": {
			input: "{a: , a}\n",
			msg:   `mapping key "a" already defined at [1:2]`,
		},
		"a key without a colon after an explicit key": {
			input: "{? a, a}\n",
			msg:   `mapping key "a" already defined at [1:2]`,
		},
		"an explicit key after a key without a colon": {
			input: "{a, ? a}\n",
			msg:   `mapping key "a" already defined at [1:2]`,
		},
		"two secondary scalar tags without a colon": {
			input: "{!!int , !!int }\n",
			msg:   `mapping key "null" already defined at [1:2]`,
		},
		"two anchors without a colon": {
			input: "{&x , &y }\n",
			msg:   `mapping key "null" already defined at [1:2]`,
		},
		"two spellings of null without a colon": {
			input: "{null, ~}\n",
			msg:   `mapping key "~" already defined at [1:2]`,
		},
		"two alias keys to one anchor without a colon": {
			input: "x: &x 1\nm: {*x , *x}\n",
			msg:   `mapping key "*x" already defined at [2:5]`,
		},
		"two alias keys to two anchors without a colon": {
			input: "x: &x 1\ny: &y 2\nm: {*x , *y}\n",
			want:  "x: &x 1\ny: &y 2\nm: {*x:, *y:}",
		},
		"a key without a colon that spans lines": {
			input: "{a\n b, c}\n",
			want:  "{a b:, c:}",
		},
		"a key without a colon in a value repeats a key outside": {
			input: "{a, b: {a}}\n",
			want:  "{a:, b: {a:}}",
		},
	}

	readings := map[string]func(src string, opts ...yamlparse.Option) (*ast.File, error){
		"bytes": func(src string, opts ...yamlparse.Option) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), 0, opts...)
		},
		"scanner tokens with comments": func(src string, opts ...yamlparse.Option) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments, opts...)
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

					_, err = parse(tc.input, yamlparse.AllowDuplicateMapKey())
					require.NoError(t, err, reading)

					continue
				}

				require.NoError(t, err, reading)
				require.Len(t, f.Docs, 1, reading)
				assert.Equal(t, tc.want, f.Docs[0].String(), reading)
			}
		})
	}
}

func TestParse_LineCommentOfTagOnNull(t *testing.T) {
	t.Parallel()

	// With comments, the null of a tag without content outside a flow
	// collection takes the line comment after the tag. So the printer
	// writes it after the tag. Go-yaml gives it to the tag, and the
	// printer does not write the comment of a tag.
	tcs := map[string]struct {
		input string
		// The text of the file with comments.
		want string
		// The text of the file that go-yaml gives with comments, or empty
		// when it is the same as want.
		upstream string
		// Whether go-yaml refuses the input.
		upstreamRefuses bool
		// The nodes that hold a comment, as commentedNodes lists them.
		comments []string
	}{
		"tag of a value": {
			input:    "a: !t # l\n",
			want:     "a: !t # l\n",
			upstream: "a: !t \n",
			comments: []string{"Null null: # l"},
		},
		"secondary tag of a value": {
			input:    "a: !!str # l\n",
			want:     "a: !!str # l\n",
			upstream: "a: !!str \n",
			comments: []string{"Null null: # l"},
		},
		"secondary tag of an item": {
			input:    "- !!str # l\n",
			want:     "- !!str # l\n",
			upstream: "- !!str \n",
			comments: []string{"Null null: # l"},
		},
		"tag of the root": {
			input:    "!t # l\n",
			want:     "!t # l\n",
			upstream: "!t \n",
			comments: []string{"Null null: # l"},
		},
		"anchor and tag of a value": {
			input:    "a: &x !t # l\n",
			want:     "a: &x !t # l\n",
			upstream: "a: &x !t \n",
			comments: []string{"Null null: # l"},
		},
		"mapping tag of a value": {
			input:    "a: !!map # l\n",
			want:     "a: !!map # l\n",
			upstream: "a: !!map \n",
			comments: []string{"Null null: # l"},
		},
		"tag below a commented colon": {
			// The null takes the comment of the tag, and the comment after
			// the ":" precedes it.
			input:    "a: # d\n  !t # l\n",
			want:     "a: !t # d\n# l\n",
			upstream: "a # d: !t \n",
			comments: []string{"Null null: # d\n# l"},
		},
		// The null does not take the comment lines below the tag, so it
		// takes the line comment. Go-yaml gives the lines to the null, and
		// the printer writes them in place of the line comment.
		"tag above a comment line": {
			input:    "a: !t # l\n# c\n",
			want:     "a: !t # l\n# c\n",
			upstream: "a: !t # c\n",
			comments: []string{"Null null: # l"},
		},
		"tag above an indented comment line": {
			input:    "a: !t # l\n  # c\n",
			want:     "a: !t # l\n# c\n",
			upstream: "a: !t # c\n",
			comments: []string{"Null null: # l"},
		},
		// Only an implicit null takes the comment, so the tag of a null on
		// a later line keeps it.
		"tag above a null on a later line": {
			input:    "a: !!null # l\n  ~\n",
			want:     "a: !!null null\n",
			comments: []string{"Tag !!null: # l"},
		},
		// Inside a flow collection the tag keeps the comment, because the
		// printer writes the collection on one line.
		"tag in a flow sequence": {
			upstreamRefuses: true,
			input:           "a: [!t # l\n  ]\n",
			want:            "a: [!t ]\n",
			comments:        []string{"Tag !t: # l"},
		},
		"tag in a flow mapping": {
			upstreamRefuses: true,
			input:           "{a: !t # l\n }\n",
			want:            "{a: !t }\n",
			comments:        []string{"Tag !t: # l"},
		},
		// A tag above the ":" of an empty key tags the mapping, so it
		// keeps the comment.
		"tag of a mapping above the colon of its empty key": {
			upstreamRefuses: true,
			input:           "!t # l\n: v\n",
			want:            "!t\n: v\n",
			comments:        []string{"Tag !t: # l"},
		},
		// The printer writes the ":" of a block explicit key right after
		// the node of the key, so the tag of that node keeps the comment.
		"tag of a block explicit key above its colon": {
			input:    "? !t # l\n: v\n",
			want:     "? !t : v\n",
			comments: []string{"Tag !t: # l"},
		},
		"anchor and tag of a block explicit key above its colon": {
			upstreamRefuses: true,
			input:           "? &x !t # l\n: v\n",
			want:            "? &x !t : v\n",
			comments:        []string{"Tag !t: # l"},
		},
		"tag of a block explicit key in a nested mapping": {
			input:    "m:\n  ? !t # l\n  : v\n",
			want:     "m:\n  ? !t : v\n",
			comments: []string{"Tag !t: # l"},
		},
		"tag of a block explicit key in a sequence item": {
			input:    "- ? !t # l\n  : v\n",
			want:     "- ? !t : v\n",
			comments: []string{"Tag !t: # l"},
		},
		"tag of a block explicit key without a colon": {
			input:    "? !t # l\nb: 1\n",
			want:     "? !t : # l\nb: 1\n",
			comments: []string{"Tag !t: # l", "Null null: # l"},
		},
		"tag below the indicator of a block explicit key": {
			upstreamRefuses: true,
			input:           "? &x\n  !t # l\n: v\n",
			want:            "? &x !t : v\n",
			comments:        []string{"Tag !t: # l"},
		},
	}

	readings := map[string]func(src string) (*ast.File, error){
		"bytes": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
		},
		"scanner tokens": func(src string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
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
			if tc.upstreamRefuses {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, upstream, up.String())
			}

			for reading, parse := range readings {
				f, err := parse(tc.input)
				require.NoError(t, err, reading)
				assert.Equal(t, tc.want, f.String(), reading)
				assert.Equal(t, tc.comments, commentedNodes(f), reading)
			}
		})
	}
}

func TestParse_CommentLinesBelowTagWithoutValue(t *testing.T) {
	t.Parallel()

	// With comments, the parse files the comment lines below a tag without
	// a value as it files the comment lines below a scalar in place of the
	// tag. It does so when only comment lines follow the tag to the end of
	// the document. The null of the tag stands on the line of the tag and
	// does not hold any of them. Go-yaml gives them to the null, and the
	// printer writes them on the line of the tag.
	tcs := map[string]struct {
		input string
		// The text of the file with comments.
		want string
		// The text of the file that go-yaml gives with comments.
		upstream string
		// The nodes that hold a comment, as commentedNodes lists them. A
		// foot comment of a collection is not among them.
		comments []string
		// Whether go-yaml panics on the input.
		upstreamPanics bool
		// Whether the tag takes a %TAG directive.
		directive bool
	}{
		"secondary tag of a value": {
			input:    "a: !!str\n# c\n",
			want:     "a: !!str \n# c\n",
			upstream: "a: !!str # c\n",
		},
		"tag of an item": {
			input:    "- !t\n# c\n",
			want:     "- !t \n# c\n",
			upstream: "- !t # c\n",
		},
		"secondary tag of an item": {
			input:    "- !!str\n# c\n",
			want:     "- !!str \n# c\n",
			upstream: "- !!str # c\n",
		},
		"tag of a nested value": {
			input:    "a:\n  b: !t\n# c\n",
			want:     "a:\n  b: !t \n# c\n",
			upstream: "a:\n  b: !t # c\n",
		},
		"tag of a nested value above an indented comment line": {
			input:    "a:\n  b: !!str\n  # c\n",
			want:     "a:\n  b: !!str \n  # c\n",
			upstream: "a:\n  b: !!str # c\n",
		},
		"tag with a line comment": {
			input:    "a: !t # l\n# c\n",
			want:     "a: !t # l\n# c\n",
			upstream: "a: !t # c\n",
			comments: []string{"Null null: # l"},
		},
		"tag of the value of an explicit key": {
			input:    "? a\n: !t\n# c\n",
			want:     "? a: !t \n# c\n",
			upstream: "? a: !t # c\n",
		},
		"tag after an anchor": {
			input:    "a: &x !t\n# c\n",
			want:     "a: &x !t \n# c\n",
			upstream: "a: &x !t # c\n",
		},
		"tag above a document end": {
			input:    "a: !t\n# c\n...\n",
			want:     "a: !t \n# c\n...\n",
			upstream: "a: !t # c\n...\n",
		},
		"tag of the root": {
			input:    "!!str\n# c\n",
			want:     "!!str \n",
			upstream: "!!str # c\n",
			comments: []string{"Document !!str: # c"},
		},
		"tag under a secondary tag directive": {
			input:          "%TAG !! tag:a,2000:\n---\na: !!x\n# c\n",
			want:           "%TAG !! tag:a,2000:\n---\na: !!x \n# c\n",
			upstreamPanics: true,
			directive:      true,
		},
	}

	readings := map[string]func(src string) (*ast.File, error){
		"bytes": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
		},
		"scanner tokens": func(src string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if tc.upstreamPanics {
				assert.Panics(t, func() {
					_, err := parser.ParseBytes([]byte(tc.input), parser.ParseComments)
					assert.NoError(t, err)
				})
			} else {
				up, err := parser.ParseBytes([]byte(tc.input), parser.ParseComments)
				require.NoError(t, err)
				assert.Equal(t, tc.upstream, up.String())
			}

			for reading, parse := range readings {
				f, err := parse(tc.input)
				require.NoError(t, err, reading)
				assert.Equal(t, tc.want, f.String(), reading)
				assert.Equal(t, tc.comments, commentedNodes(f), reading)

				tags := ast.FilterFile(ast.TagType, f)
				require.Len(t, tags, 1, reading)

				tag, ok := tags[0].(*ast.TagNode)
				require.True(t, ok, reading)
				assert.IsType(t, &ast.NullNode{}, tag.Value, reading)

				if tc.directive {
					assert.NotNil(t, tag.Directive, reading)
				} else {
					assert.Nil(t, tag.Directive, reading)
				}
			}
		})
	}
}

func TestParse_CommentLinesBelowTagInUnclosedFlow(t *testing.T) {
	t.Parallel()

	// Inside a flow collection, the comment lines below a tag without a
	// value can reach the end of the tokens only when the collection never
	// closes. The parse refuses that text as it refuses it without the
	// comment lines, and as go-yaml refuses it.
	tcs := map[string]struct {
		input string
		err   string
	}{
		"flow sequence of a value": {
			input: "a: [!t\n# c\n",
			err:   "[1:4] sequence end token ']' not found",
		},
		"flow sequence at the root": {
			input: "[!t\n# c\n",
			err:   "[1:1] sequence end token ']' not found",
		},
		"secondary tag in a flow sequence": {
			input: "a: [!!str\n# c\n",
			err:   "[1:4] sequence end token ']' not found",
		},
	}

	readings := map[string]func(src string, mode yamlparse.Mode) error{
		"bytes": func(src string, mode yamlparse.Mode) error {
			_, err := yamlparse.ParseBytes([]byte(src), mode)
			return err
		},
		"scanner tokens": func(src string, mode yamlparse.Mode) error {
			_, err := yamlparse.Parse(yamlscan.Tokenize(src), mode)
			return err
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := parser.ParseBytes([]byte(tc.input), parser.ParseComments)
			require.Error(t, err)
			assert.True(t, strings.HasPrefix(err.Error(), tc.err), "upstream: %s", err.Error())

			for modeName, mode := range modes {
				for reading, parse := range readings {
					err := parse(tc.input, mode)
					require.Error(t, err, reading+" "+modeName)
					assert.True(t, strings.HasPrefix(err.Error(), tc.err),
						"%s %s: %s", reading, modeName, err.Error())
				}
			}
		})
	}
}

func TestParse_CommentAfterLaterDash(t *testing.T) {
	t.Parallel()

	// With comments, the item after a later "-" of a block sequence takes
	// the comment on the line of that "-" as a head comment, after the
	// comment lines above the "-". The printer writes it above the "-".
	// Go-yaml gives it only to the entry of the "-", and the printer drops
	// it.
	tcs := map[string]struct {
		input string
		// The text of the document with comments.
		want string
		// The text of the document that go-yaml gives with comments.
		upstream string
	}{
		"block sequence": {
			input:    "v:\n- 1\n- # i\n  - 2\n",
			want:     "v:\n- 1\n# i\n- - 2",
			upstream: "v:\n- 1\n- - 2",
		},
		"scalar": {
			input:    "v:\n- 1\n- # i\n  2\n",
			want:     "v:\n- 1\n# i\n- 2",
			upstream: "v:\n- 1\n- 2",
		},
		"block mapping": {
			input:    "v:\n- 1\n- # i\n  a: 1\n",
			want:     "v:\n- 1\n# i\n- a: 1",
			upstream: "v:\n- 1\n- a: 1",
		},
		"flow sequence": {
			input:    "v:\n- 1\n- # i\n  [2]\n",
			want:     "v:\n- 1\n# i\n- [2]",
			upstream: "v:\n- 1\n- [2]",
		},
		"anchored scalar": {
			input:    "v:\n- 1\n- # i\n  &x 2\n",
			want:     "v:\n- 1\n# i\n- &x 2",
			upstream: "v:\n- 1\n- &x 2",
		},
		"root sequence": {
			input:    "- 1\n- # i\n  2\n",
			want:     "- 1\n# i\n- 2",
			upstream: "- 1\n- 2",
		},
		"comment lines above the dash": {
			input:    "v:\n- 1\n# h\n- # i\n  - 2\n",
			want:     "v:\n- 1\n# h\n# i\n- - 2",
			upstream: "v:\n- 1\n# h\n- - 2",
		},
		"comment after each dash": {
			// Go-yaml keeps the comment after the first "-".
			input:    "v:\n- # a\n  1\n- # b\n  - 2\n",
			want:     "v:\n# a\n- 1\n# b\n- - 2",
			upstream: "v:\n# a\n- 1\n- - 2",
		},
		"comment lines below the dash": {
			// The scalar takes the comment line below the "-" as its line
			// comment.
			input:    "v:\n- 1\n- # i\n  # j\n  2\n",
			want:     "v:\n- 1\n# i\n- 2 # j",
			upstream: "v:\n- 1\n- 2 # j",
		},
		"comment after a value on the line of the dash": {
			input:    "v:\n- 1\n- 2 # c\n",
			want:     "v:\n- 1\n- 2 # c",
			upstream: "v:\n- 1\n- 2 # c",
		},
	}

	readings := map[string]func(src string) (*ast.File, error){
		"bytes": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
		},
		"scanner tokens": func(src string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			up, err := parser.ParseBytes([]byte(tc.input), parser.ParseComments)
			require.NoError(t, err)
			require.Len(t, up.Docs, 1)
			assert.Equal(t, tc.upstream, up.Docs[0].String())

			for reading, parse := range readings {
				f, err := parse(tc.input)
				require.NoError(t, err, reading)
				require.Len(t, f.Docs, 1, reading)
				assert.Equal(t, tc.want, f.Docs[0].String(), reading)
			}
		})
	}
}

func TestParse_KeyInFlowMappingValue(t *testing.T) {
	t.Parallel()

	// The value of an entry of a flow mapping cannot hold an implicit key.
	// It cannot hold an explicit key either. The copy refuses such a value
	// at its first token, which can be a tag or an anchor on a line above
	// the key. Go-yaml reads a quoted, alias, or explicit key there as a
	// nested mapping. It refuses a few such texts by a "}" right of the
	// inner key.
	type refusal struct {
		msg  string
		line int
		col  int
	}

	const (
		implicitKey = "a value of a flow mapping cannot hold an implicit key"
		explicitKey = "a value of a flow mapping cannot hold an explicit key"
	)

	tcs := map[string]struct {
		// The text of the document of each parse, when the input parses.
		want string
		// The refusal of each parse, unless another field names the result
		// of that parse.
		err *refusal
		// The refusal of the parse with comments, when it differs.
		withComments *refusal
		input        string
	}{
		"double-quoted key": {
			input: "{x: \"a\": b, y: c}\n",
			err:   &refusal{implicitKey, 1, 5},
		},
		"single-quoted key": {
			input: "{x: 'a': b, y: c}\n",
			err:   &refusal{implicitKey, 1, 5},
		},
		"quoted key before a trailing comma": {
			input: "{x: \"a\": b,}\n",
			err:   &refusal{implicitKey, 1, 5},
		},
		"quoted key before a line break": {
			input: "{x: \"a\": b\n}\n",
			err:   &refusal{implicitKey, 1, 5},
		},
		"quoted key before a comma on the next line": {
			input: "{x: \"a\": b\n, y: c}\n",
			err:   &refusal{implicitKey, 1, 5},
		},
		"quoted key in a flow sequence": {
			input: "[{x: \"a\": b, y: c}]\n",
			err:   &refusal{implicitKey, 1, 6},
		},
		"quoted key in a nested flow mapping": {
			input: "{x: {y: \"a\": b, z: c}}\n",
			err:   &refusal{implicitKey, 1, 9},
		},
		"tagged quoted key": {
			input: "{x: !t \"a\": b, y: c}\n",
			err:   &refusal{implicitKey, 1, 5},
		},
		"anchored quoted key": {
			input: "{x: &q \"a\": b, y: c}\n",
			err:   &refusal{implicitKey, 1, 5},
		},
		"quoted key below a tag": {
			input: "{x: !t\n\"a\": b, y: c}\n",
			err:   &refusal{implicitKey, 1, 5},
		},
		"quoted key below an anchor": {
			input: "{x: &q\n\"a\": b, y: c}\n",
			err:   &refusal{implicitKey, 1, 5},
		},
		"quoted key below a tag and an anchor": {
			input: "{x: !t &q\n\"a\": b, y: c}\n",
			err:   &refusal{implicitKey, 1, 5},
		},
		"quoted key below a tag before the end of the mapping": {
			input: "{x: !t\n\"a\": b}\n",
			err:   &refusal{implicitKey, 1, 5},
		},
		"quoted key on two lines below a tag": {
			input: "{x: !t\n\"a\nb\": c}\n",
			err:   &refusal{implicitKey, 1, 5},
		},
		"alias key": {
			input: "{x: *q : b, y: c}\n",
			err:   &refusal{implicitKey, 1, 5},
		},
		"double-quoted key on two lines": {
			input: "{x: \"a\nb\": c}\n",
			err:   &refusal{implicitKey, 1, 5},
		},
		"single-quoted key on two lines": {
			input: "{x: 'a\nb': c}\n",
			err:   &refusal{implicitKey, 1, 5},
		},
		"tagged quoted key on two lines": {
			input: "{x: !t \"a\nb\": c}\n",
			err:   &refusal{implicitKey, 1, 5},
		},
		"quoted key before the end of the mapping": {
			input: "{x: \"a\": b}\n",
			err:   &refusal{implicitKey, 1, 5},
		},
		"single-quoted key before the end of the mapping": {
			input: "{x: 'a': b}\n",
			err:   &refusal{implicitKey, 1, 5},
		},
		"quoted key before a space and the end of the mapping": {
			input: "{x: \"a\": b }\n",
			err:   &refusal{implicitKey, 1, 5},
		},
		"quoted key in the value of an explicit key": {
			input: "{? x : \"a\": b}\n",
			err:   &refusal{implicitKey, 1, 8},
		},
		"quoted key after a space before the colon": {
			input: "{x : \"a\": b, y: c}\n",
			err:   &refusal{implicitKey, 1, 6},
		},
		"quoted key right after the colon of a quoted key": {
			input: "{\"x\":\"a\": b, y: c}\n",
			err:   &refusal{implicitKey, 1, 6},
		},
		"quoted key after a quoted key": {
			input: "{\"x\": \"a\": b, y: c}\n",
			err:   &refusal{implicitKey, 1, 7},
		},
		"quoted key in a flow mapping of a block mapping": {
			input: "a: {x: \"a\": b, y: c}\n",
			err:   &refusal{implicitKey, 1, 8},
		},
		"plain key above its colon": {
			input: "{x: a\n: b}\n",
			err:   &refusal{implicitKey, 1, 5},
		},
		"quoted key above a comment line": {
			// The parse with comments reads the comment line where it
			// requires a "," or a "}".
			input:        "{x: 'a'\n# c\n: b}\n",
			err:          &refusal{implicitKey, 1, 5},
			withComments: &refusal{"',' or '}' must be specified", 2, 1},
		},
		"explicit key": {
			input: "{x: ? a : b, y: c}\n",
			err:   &refusal{explicitKey, 1, 5},
		},
		"explicit key without a value": {
			input: "{x: ? a, y: c}\n",
			err:   &refusal{explicitKey, 1, 5},
		},
		"explicit quoted key": {
			input: "{x: ? \"a\" : b, y: c}\n",
			err:   &refusal{explicitKey, 1, 5},
		},
		"explicit key before the end of the mapping": {
			input: "{x: ? a : b}\n",
			err:   &refusal{explicitKey, 1, 5},
		},
		"explicit key below a tag": {
			input: "{x: !t\n? a : b, y: c}\n",
			err:   &refusal{explicitKey, 1, 5},
		},
		"explicit key below an anchor": {
			input: "{x: &q\n? a : b, y: c}\n",
			err:   &refusal{explicitKey, 1, 5},
		},
		// The key of an entry can hold only a tag or an anchor, and it can
		// stand on a line above its ":". The value of such an entry cannot
		// hold a key either.
		"quoted key in the value of a tagged key": {
			input: "{!t : \"a\": b, y: c}\n",
			err:   &refusal{implicitKey, 1, 7},
		},
		"quoted key in the value of an anchored key": {
			input: "{&q : \"a\": b, y: c}\n",
			err:   &refusal{implicitKey, 1, 7},
		},
		"quoted key in the value of a tagged key above its colon": {
			input: "{!t\n: \"a\": b, y: c}\n",
			err:   &refusal{implicitKey, 2, 3},
		},
		"quoted key in the value of an anchored key above its colon": {
			input: "{&q\n: \"a\": b, y: c}\n",
			err:   &refusal{implicitKey, 2, 3},
		},
		"single-quoted key in the value of a second anchored key": {
			input: "{x: 1, &q\n: 'a': b, y: c}\n",
			err:   &refusal{implicitKey, 2, 3},
		},
		"alias key in the value of a tagged key above its colon": {
			input: "{!t\n: *q : b, y: c}\n",
			err:   &refusal{implicitKey, 2, 3},
		},
		"explicit key in the value of a tagged key above its colon": {
			input: "{!t\n: ? a : b, y: c}\n",
			err:   &refusal{explicitKey, 2, 3},
		},
		// A flow collection can be the key of an entry, with or without a
		// "?". The value of such an entry cannot hold a key either.
		// Go-yaml refuses a flow collection key.
		"quoted key in the value of a flow sequence key": {
			input: "{[x]: \"a\": b, y: c}\n",
			err:   &refusal{implicitKey, 1, 7},
		},
		"quoted key in the value of a flow mapping key": {
			input: "{{x: y}: \"a\": b, y: c}\n",
			err:   &refusal{implicitKey, 1, 10},
		},
		"quoted key in the value of a flow sequence key before the end of the mapping": {
			input: "{[x]: \"a\": b}\n",
			err:   &refusal{implicitKey, 1, 7},
		},
		"quoted key in the value of a later flow sequence key": {
			input: "{y: c, [x]: 'a': b}\n",
			err:   &refusal{implicitKey, 1, 13},
		},
		"alias key in the value of a flow sequence key": {
			input: "{[x]: *q : b, y: c}\n",
			err:   &refusal{implicitKey, 1, 7},
		},
		"quoted key below a tag in the value of a flow sequence key": {
			input: "{[x]: !t\n\"a\": b, y: c}\n",
			err:   &refusal{implicitKey, 1, 7},
		},
		"explicit key in the value of a flow sequence key": {
			input: "{[x]: ? a : b, y: c}\n",
			err:   &refusal{explicitKey, 1, 7},
		},
		"quoted key in the value of an explicit flow sequence key": {
			input: "{? [x] : \"a\": b, y: c}\n",
			err:   &refusal{implicitKey, 1, 10},
		},
		"quoted key in the value of an explicit key without a node": {
			input: "{? : \"a\": b, y: c}\n",
			err:   &refusal{implicitKey, 1, 6},
		},
		"quoted key in the value of an explicit key with only a tag": {
			input: "{? !t : \"a\": b, y: c}\n",
			err:   &refusal{implicitKey, 1, 9},
		},
		"plain key in the value of a flow sequence key": {
			input: "{[x]: a: b, y: c}\n",
			err:   &refusal{implicitKey, 1, 7},
		},
		// The scan refuses a plain key in the value of an entry at the
		// key.
		"plain key": {
			input: "{x: a: b, y: c}\n",
			err:   &refusal{implicitKey, 1, 5},
		},
		"tagged plain key": {
			input: "{x: !t a: b, y: c}\n",
			err:   &refusal{implicitKey, 1, 8},
		},
		"anchored plain key": {
			input: "{x: &q a: b, y: c}\n",
			err:   &refusal{implicitKey, 1, 8},
		},
		"plain key below a tag": {
			input: "{x: !t\na: b, y: c}\n",
			err:   &refusal{implicitKey, 2, 1},
		},
		"plain key below an anchor": {
			input: "{x: &q\na: b, y: c}\n",
			err:   &refusal{implicitKey, 2, 1},
		},
		// Control: the key of an entry can span lines, and a value can
		// hold a flow collection with a key inside.
		"key of an entry on two lines": {
			input: "{\"a\nb\": c}\n",
			want:  "{\"a b\": c}",
		},
		"key of an entry above its colon": {
			input: "{a\n: b}\n",
			want:  "{a: b}",
		},
		"pair in a flow sequence value": {
			input: "{x: [\"a\": b]}\n",
			want:  "{x: [     \"a\": b]}",
		},
		"pair in a flow sequence value before an entry": {
			input: "{x: [\"a\": b], y: c}\n",
			want:  "{x: [     \"a\": b], y: c}",
		},
		"pair in a flow sequence value of a flow sequence key": {
			input: "{[x]: [\"a\": b], y: c}\n",
			want:  "{? [x]: [       \"a\": b], y: c}",
		},
		"flow mapping value of a flow sequence key": {
			input: "{[x]: {\"a\": b}}\n",
			want:  "{? [x]: {\"a\": b}}",
		},
		"flow mapping value": {
			input: "{x: {\"a\": b}}\n",
			want:  "{x: {\"a\": b}}",
		},
		"quoted value": {
			input: "{x: \"a\", y: c}\n",
			want:  "{x: \"a\", y: c}",
		},
		"tag without a node": {
			input: "{x: !t , y: c}\n",
			want:  "{x: !t , y: c}",
		},
		"quoted key in the value of a pair in a flow sequence": {
			input: "[x: \"a\": b]\n",
			err:   &refusal{"mapping value is not allowed in this context", 1, 5},
		},
		// The single pair of a flow sequence refuses a key in its value
		// the same way when its key is a flow collection.
		"quoted key in the value of a pair with a flow sequence key": {
			input: "[[x]: \"a\": b]\n",
			err:   &refusal{"mapping value is not allowed in this context", 1, 7},
		},
		"quoted key in the value of a pair with an explicit flow sequence key": {
			input: "[? [x] : \"a\": b]\n",
			err:   &refusal{"mapping value is not allowed in this context", 1, 10},
		},
		"explicit key in the value of a pair with a flow sequence key": {
			input: "[[x]: ? a : b]\n",
			err:   &refusal{"mapping value is not allowed in this context", 1, 7},
		},
		"alias key in the value of a pair with a flow sequence key": {
			input: "[[x]: *q : b]\n",
			err:   &refusal{"mapping value is not allowed in this context", 1, 7},
		},
		"quoted key below a tag in the value of a pair with a flow sequence key": {
			input: "[[x]: !t\n\"a\": b]\n",
			err:   &refusal{"mapping value is not allowed in this context", 1, 7},
		},
		// A "?" behind properties keeps the refusal that names the
		// properties, as it does after a scalar key.
		"explicit key below a tag in the value of a pair with a flow sequence key": {
			input: "[[x]: !t\n? a : b]\n",
			err:   &refusal{"mapping keys are not allowed after tag in a flow collection", 2, 1},
		},
		"explicit key below an anchor in the value of a pair with a flow sequence key": {
			input: "[[x]: &a\n? a : b]\n",
			err:   &refusal{"mapping keys are not allowed after anchor in a flow collection", 2, 1},
		},
		"explicit key below a tag in the value of a pair": {
			input: "[x: !t\n? a : b]\n",
			err:   &refusal{"mapping keys are not allowed after tag in a flow collection", 2, 1},
		},
		"quoted key in the value of a pair with an explicit key without a node": {
			input: "[? : \"a\": b]\n",
			err:   &refusal{"mapping value is not allowed in this context", 1, 6},
		},
		"quoted key in the value of a nested pair with a flow sequence key": {
			input: "[{x: [[y]: \"a\": b]}]\n",
			err:   &refusal{"mapping value is not allowed in this context", 1, 12},
		},
		"flow sequence value of a pair with a flow sequence key": {
			input: "[[x]: [\"a\": b]]\n",
			want:  "[ ? [x]: [       \"a\": b]]",
		},
		"flow sequence key in the value of an entry": {
			input: "{x: [a]: b, y: c}\n",
			err:   &refusal{"found an invalid key for this map", 1, 8},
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
				for tokens, parse := range map[string]func() (*ast.File, error){
					"bytes":          func() (*ast.File, error) { return yamlparse.ParseBytes([]byte(tc.input), m) },
					"scanner tokens": func() (*ast.File, error) { return yamlparse.Parse(yamlscan.Tokenize(tc.input), m) },
				} {
					msg := mode + ", " + tokens

					want := tc.err

					if m == yamlparse.ParseComments && tc.withComments != nil {
						want = tc.withComments
					}

					f, err := parse()

					if want == nil {
						require.NoError(t, err, msg)
						require.Len(t, f.Docs, 1, msg)
						assert.Equal(t, tc.want, f.Docs[0].String(), msg)

						continue
					}

					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, msg)
					assert.Equal(t, want.msg, syntaxErr.Message, msg)
					assert.Equal(t, want.line, syntaxErr.Token.Position.Line, msg)
					assert.Equal(t, want.col, syntaxErr.Token.Position.Column, msg)
				}
			}
		})
	}
}

func TestParse_CommentAfterCommaInFlowMapping(t *testing.T) {
	t.Parallel()

	// With comments, the pair after a "," of a flow mapping takes the line
	// comment of that ",". The key and the value of that pair keep their
	// own comments. Go-yaml gives the comment to the value, or to the key
	// when the value starts on a later line, in place of the comment that
	// node holds.
	tcs := map[string]struct {
		input string
		// The comment of the pair after the ",".
		pair string
		// The comments of the key and of the value of that pair.
		key   string
		value string
	}{
		"value on the line of the key": {
			input: "{a: 1, # d\n b: 2}",
			pair:  "# d",
		},
		"comment after the value": {
			input: "{a: 1, # d\n b: 2 # e\n}",
			pair:  "# d",
			value: "# e",
		},
		"comment after the colon": {
			input: "{a: 1, # d\n b: # e\n  2}",
			pair:  "# d",
			key:   "# e",
		},
		"comment after a key above its colon": {
			input: "{a: 1, # d\n b # e\n : 2}",
			pair:  "# d",
			key:   "# e",
		},
	}

	readings := map[string]func(src string) (*ast.File, error){
		"bytes": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
		},
		"scanner tokens": func(src string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
		},
	}

	text := func(n ast.Node) string {
		if cm := n.GetComment(); cm != nil {
			return cm.String()
		}

		return ""
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for reading, parse := range readings {
				f, err := parse(tc.input)
				require.NoError(t, err, reading)
				require.Len(t, f.Docs, 1, reading)

				m, ok := f.Docs[0].Body.(*ast.MappingNode)
				require.True(t, ok, reading)
				require.Len(t, m.Values, 2, reading)

				pair := m.Values[1]
				assert.Equal(t, tc.pair, text(pair), reading)
				assert.Equal(t, tc.key, text(pair.Key), reading)
				assert.Equal(t, tc.value, text(pair.Value), reading)
			}
		})
	}
}

func TestParse_LineCommentAfterTrailingComma(t *testing.T) {
	t.Parallel()

	// With comments, the line comment after the last "," of a flow
	// collection is the foot comment of the collection. It takes the path
	// of the last value. Go-yaml drops the comment.
	tcs := map[string]struct {
		input string
		// The text of each foot comment of the file, by its path.
		want map[string]string
		// The comment of the first value of the mapping at the root.
		value string
	}{
		"flow mapping": {
			input: "{a: 1, # d\n}\n",
			want:  map[string]string{"$.a": "# d"},
		},
		"flow mapping in a block mapping": {
			input: "v: {a: 1, # d\n  }\n",
			want:  map[string]string{"$.v.a": "# d"},
		},
		"flow mapping with two pairs": {
			input: "{a: 1, b: 2, # d\n}\n",
			want:  map[string]string{"$.b": "# d"},
		},
		"flow sequence": {
			input: "[a, # d\n]\n",
			want:  map[string]string{"$[0]": "# d"},
		},
		"flow sequence in a block mapping": {
			input: "v: [a, # d\n  ]\n",
			want:  map[string]string{"$.v[0]": "# d"},
		},
		"nested flow sequence": {
			input: "v: [[a, # d\n  ]]\n",
			want:  map[string]string{"$.v[0][0]": "# d"},
		},
		"line comment of the last value": {
			input: "{a: 1 # e\n, # d\n}\n",
			want:  map[string]string{"$.a": "# d"},
			value: "# e",
		},
		"flow sequence above a comment line at the root": {
			input: "[a, # d\n]\n# c\n",
			want:  map[string]string{"$[0]": "# d\n# c"},
		},
		"flow mapping above a comment line at the root": {
			input: "{a: 1, # d\n}\n# c\n",
			want:  map[string]string{"$.a": "# d\n# c"},
		},
	}

	readings := map[string]func(src string) (*ast.File, error){
		"bytes": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
		},
		"scanner tokens": func(src string) (*ast.File, error) {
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
				assert.Equal(t, tc.want, footComments(f.Docs[0]), reading)

				if tc.value == "" {
					continue
				}

				m, ok := f.Docs[0].Body.(*ast.MappingNode)
				require.True(t, ok, reading)
				require.NotEmpty(t, m.Values, reading)
				require.NotNil(t, m.Values[0].Value.GetComment(), reading)
				assert.Equal(t, tc.value, m.Values[0].Value.GetComment().String(), reading)
			}
		})
	}
}

func TestParse_UndeclaredTagHandle(t *testing.T) {
	t.Parallel()

	// YAML allows a named tag handle only when a %TAG directive of its
	// document declares it, and a directive governs only the document
	// after it. Go-yaml reads such a tag as a local tag.
	refused := map[string]struct {
		input string
		// The message of the error, with its position.
		message string
		// Whether go-yaml's parser refuses the input at another token,
		// with another error.
		upstreamRefuses bool
	}{
		"second document after a directive": {
			// A directive governs only the document after it.
			input:   "%TAG !e! tag:x:\n--- !e!a\n--- !e!b\n",
			message: "[3:5] no %TAG directive declares the tag handle !e!",
		},
		"value": {
			input:   "a: !e!int 3\n",
			message: "[1:4] no %TAG directive declares the tag handle !e!",
		},
		"item of a flow sequence": {
			input:   "a: [!e!x 1]\n",
			message: "[1:5] no %TAG directive declares the tag handle !e!",
		},
		"root": {
			input:   "!e!x\na: 1\n",
			message: "[1:1] no %TAG directive declares the tag handle !e!",
		},
		"empty value of a flow mapping": {
			input:           "{a: !e!x , b: c}\n",
			message:         "[1:5] no %TAG directive declares the tag handle !e!",
			upstreamRefuses: true,
		},
		"tag after an anchor": {
			input:   "a: &x !e!x 1\n",
			message: "[1:7] no %TAG directive declares the tag handle !e!",
		},
		"explicit key": {
			input:   "? !e!x a\n: 1\n",
			message: "[1:3] no %TAG directive declares the tag handle !e!",
		},
		"directive of another handle": {
			input:   "%TAG !! tag:example.com,2000:\n---\na: !e!int 3\n",
			message: "[3:4] no %TAG directive declares the tag handle !e!",
		},
		"directive of an earlier document": {
			input:   "%TAG !prefix! tag:example.com,2011:\n--- !prefix!A\na: b\n--- !prefix!B\nc: d\n",
			message: "[4:5] no %TAG directive declares the tag handle !prefix!",
		},
		"directive before a document end marker": {
			input:   "%TAG !e! tag:example.com,2000:\n---\na: !e!int 3\n...\n---\nb: !e!int 4\n",
			message: "[6:4] no %TAG directive declares the tag handle !e!",
		},
		"directive before an empty document": {
			input:   "%TAG !e! tag:example.com,2000:\n---\n---\na: !e!int 3\n",
			message: "[4:4] no %TAG directive declares the tag handle !e!",
		},
	}

	accepted := map[string]string{
		"declared handle":                 "%TAG !e! tag:example.com,2000:\n---\na: !e!int 3\n",
		"two directives":                  "%TAG !e! tag:a,2000:\n%TAG !f! tag:b,2000:\n---\na: !e!x 1\nb: !f!y 2\n",
		"local tag":                       "a: !local 3\n",
		"secondary handle":                "a: !!int 3\n",
		"non-specific tag":                "a: ! 3\n",
		"verbatim tag":                    "a: !<tag:x> 3\n",
		"verbatim local tag":              "a: !<!bar> baz\n",
		"verbatim tags of example 6.24":   "!<tag:yaml.org,2002:str> foo :\n  !<!bar> baz\n",
		"directive of the first document": "%TAG !prefix! tag:example.com,2011:\n--- !prefix!A\na: b\n",
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	parses := func(src string, m yamlparse.Mode, opts ...yamlparse.Option) map[string]func() (*ast.File, error) {
		return map[string]func() (*ast.File, error){
			"bytes": func() (*ast.File, error) { return yamlparse.ParseBytes([]byte(src), m, opts...) },
			"scanner tokens": func() (*ast.File, error) {
				return yamlparse.Parse(yamlscan.Tokenize(src), m, opts...)
			},
		}
	}

	for name, tc := range refused {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := parser.ParseBytes([]byte(tc.input), 0)
			assert.Equal(t, tc.upstreamRefuses, err != nil, err)

			for mode, m := range modes {
				for tokens, parse := range parses(tc.input, m) {
					msg := mode + ", " + tokens

					_, err := parse()

					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, msg)
					assert.True(t, strings.HasPrefix(err.Error(), tc.message), "%s: %s", msg, err.Error())
				}

				// AnyTagHandle reads the tag as a local tag, as go-yaml
				// does.
				for tokens, parse := range parses(tc.input, m, yamlparse.AnyTagHandle()) {
					_, err := parse()
					require.NoError(t, err, "%s, %s, AnyTagHandle", mode, tokens)
				}
			}
		})
	}

	for name, input := range accepted {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for mode, m := range modes {
				for tokens, parse := range parses(input, m) {
					_, err := parse()
					require.NoError(t, err, "%s, %s", mode, tokens)
				}
			}
		})
	}
}

func TestParse_NullAfterKeyAtDocumentEnd(t *testing.T) {
	t.Parallel()

	// The null of an explicit key without a value at the end of the
	// document follows the last token of the node of the key. So the chain
	// of Next links keeps the whole node, with its properties and its
	// content.
	tcs := map[string]struct {
		input string
		// The origins of the tokens, joined in the order of the Next links
		// from the first token.
		want string
	}{
		"literal with keep chomping": {
			input: "v:\n  ? |+\n    a\n\n",
			want:  "v:\n  ? |+\n    a\n\n null",
		},
		"literal": {
			input: "v:\n  ? |\n    a\n",
			want:  "v:\n  ? |\n    a\n null",
		},
		"folded": {
			input: "v:\n  ? >\n    a\n",
			want:  "v:\n  ? >\n    a\n null",
		},
		"anchored literal": {
			input: "v:\n  ? &x |\n    a\n",
			want:  "v:\n  ? &x |\n    a\n null",
		},
		"tagged literal": {
			input: "v:\n  ? !!str |\n    a\n",
			want:  "v:\n  ? !!str |\n    a\n null",
		},
		"literal in a sequence entry": {
			input: "v:\n  - ? |\n      a\n",
			want:  "v:\n  - ? |\n      a\n null",
		},
		"anchored scalar": {
			input: "v:\n  ? &x a\n",
			want:  "v:\n  ? &x a\n null",
		},
		"scalar with a str tag": {
			input: "v:\n  ? !!str a\n",
			want:  "v:\n  ? !!str a\n null",
		},
		"scalar with a custom tag": {
			input: "v:\n  ? !t a\n",
			want:  "v:\n  ? !t a\n null",
		},
		"alias": {
			input: "m: &m x\nv:\n  ? *m\n",
			want:  "m: &m x\nv:\n  ? *m\n null",
		},
		"literal at the root": {
			input: "? |\n  a\n",
			want:  "? |\n  a\n null",
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		for modeName, mode := range modes {
			t.Run(name+" "+modeName, func(t *testing.T) {
				t.Parallel()

				tokens := yamlscan.Tokenize(tc.input)
				_, err := yamlparse.Parse(tokens, mode)
				require.NoError(t, err)

				var got strings.Builder

				for tk := tokens[0]; tk != nil; tk = tk.Next {
					got.WriteString(tk.Origin)
				}

				assert.Equal(t, tc.want, got.String())
			})
		}
	}
}

func TestParse_LineCommentAfterScalarOnSeveralLines(t *testing.T) {
	t.Parallel()

	// With comments, a plain or quoted scalar on several lines takes the
	// comment on its last line as its line comment. A scalar on one line
	// takes the comment on its line the same way. Each parse mode finds
	// the nodes that the parse without comments finds. The next pair takes
	// the comment lines below the content of a block scalar.
	tcs := map[string]struct {
		input string
		// Text that the file prints in the parse modes that keep comments.
		printed string
		// The nodes that hold a comment in the parse modes that keep
		// comments, as commentedNodes lists them.
		comments []string
	}{
		"plain explicit key": {
			input:    "? k\n  m # d\n: 1\n",
			printed:  "? k m # d: 1\n",
			comments: []string{"String k m: # d"},
		},
		"single-quoted explicit key": {
			input:    "? 'k\n  m' # d\n: 1\n",
			printed:  "? 'k m' # d: 1\n",
			comments: []string{"String k m: # d"},
		},
		"double-quoted explicit key": {
			input:    "? \"k\n  m\" # d\n: 1\n",
			printed:  "? \"k m\" # d: 1\n",
			comments: []string{"String k m: # d"},
		},
		// The null of the key without a colon holds the comment too, as it
		// does for a key on one line.
		"explicit key without a colon": {
			input:    "? k\n  m # d\n",
			printed:  "? k m # d",
			comments: []string{"String k m: # d", "Null null: # d"},
		},
		"explicit key on one line without a colon": {
			input:    "? k # d\n",
			printed:  "? k # d",
			comments: []string{"String k: # d", "Null null: # d"},
		},
		"root scalar": {
			input:    "a\n b # c\n",
			printed:  "a b # c\n",
			comments: []string{"String a b: # c"},
		},
		"value of an implicit key": {
			input:    "k: a\n  b # c\nz: 1\n",
			printed:  "k: a b # c\nz: 1\n",
			comments: []string{"String a b: # c"},
		},
		"entry of a flow sequence": {
			input:    "[a\n b # c\n]\n",
			printed:  "[a b # c]\n",
			comments: []string{"String a b: # c"},
		},
		// A no-break space is part of the scalar, so the last line of the
		// key is the line of the no-break space.
		"explicit key that ends with a no-break space": {
			input:    "? b\n  \u00a0 # c\n: 1\n",
			printed:  "# c",
			comments: []string{"String b \u00a0: # c"},
		},
		"comment line below a folded scalar": {
			input:    "d:\n  s: >-\n    a\n    b\n    c\n\n  # x\n  t: 1\n",
			printed:  "    c\n",
			comments: []string{"MappingValue :: # x"},
		},
		"comment line below a folded scalar with a header comment": {
			input:    "d:\n  s: >- # h\n    a\n    b\n    c\n\n  # x\n  t: 1\n",
			printed:  "    c\n",
			comments: []string{"Literal >-: # h", "MappingValue :: # x"},
		},
		// The scanner gives the content of a block scalar without text the
		// position of the comment line below it.
		"comment line below an empty literal scalar": {
			input:    "a: |\n# z\nc: b\n",
			printed:  "a: |\n\n# z\nc: b\n",
			comments: []string{"MappingValue :: # z"},
		},
		"comment line below an empty literal scalar at the end": {
			input:   "a: |\n# z\n",
			printed: "a: |\n\n# z\n",
		},
		"empty line and comment line below an empty literal scalar": {
			input:    "a: |\n\n# z\nc: b\n",
			printed:  "a: |\n\n# z\nc: b\n",
			comments: []string{"MappingValue :: # z"},
		},
		"comment lines below an empty folded scalar": {
			input:    "a: >-\n# y\n# z\nc: b\n",
			printed:  "a: >-\n\n# y\n# z\nc: b\n",
			comments: []string{"MappingValue :: # y\n# z"},
		},
		"comment line below an empty literal scalar with a header comment": {
			input:    "a: | # h\n# z\nc: b\n",
			printed:  "a: | # h\n\n# z\nc: b\n",
			comments: []string{"Literal |: # h", "MappingValue :: # z"},
		},
		"comment line below an empty literal scalar in a sequence": {
			input:   "- |\n# z\n- b\n",
			printed: "- |\n\n# z\n- b\n",
		},
		"comment line below an empty literal scalar in a nested mapping": {
			input:    "m:\n  a: |\n# z\nc: b\n",
			printed:  "m:\n  a: |\n\n# z\nc: b\n",
			comments: []string{"MappingValue :: # z"},
		},
	}

	readings := map[string]func(src string) (*ast.File, error){
		"bytes": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
		},
		"scanner tokens": func(src string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			plain, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), 0)
			require.NoError(t, err)

			for reading, parse := range readings {
				f, err := parse(tc.input)
				require.NoError(t, err, reading)
				assert.Equal(t, nodesOf(plain), nodesOf(f), reading)
				assert.Contains(t, f.String(), tc.printed, reading)
				assert.Equal(t, tc.comments, commentedNodes(f), reading)
			}
		})
	}
}

func TestParse_CommentLineBelowAnchorWithoutValue(t *testing.T) {
	t.Parallel()

	// A comment line below an anchor without a value on the line of its
	// key or "-" does not change the value of the anchor. Go-yaml reads
	// the column of the comment in place of the column of the node below
	// it. So a comment left of the key gives the anchor a null, and the
	// parser then refuses the deeper content below the comment.
	tcs := map[string]struct {
		input string
		// The type of the value of the anchor x.
		want ast.NodeType
	}{
		"comment left of the key above a deeper mapping": {
			input: "x:\n  a: &x\n# c\n    b: 1\n",
			want:  ast.MappingType,
		},
		"comment left of the entry above a deeper sequence": {
			input: "x:\n  - &x\n# c\n    - 1\n",
			want:  ast.SequenceType,
		},
		"comment left of the entry above a deeper scalar": {
			input: "x:\n  - &x\n# c\n    1\n",
			want:  ast.IntegerType,
		},
		"comment left of the key above a sequence in its column": {
			input: "x:\n  a: &x\n# c\n  - 1\n",
			want:  ast.SequenceType,
		},
		"comment left of the key above a deeper scalar": {
			input: "m:\n  a: &x\n# c\n    1\n",
			want:  ast.IntegerType,
		},
		"next key": {
			input: "a: &x\nb: 1\n",
			want:  ast.NullType,
		},
		"comment in the column of the key above the next key": {
			input: "a: &x\n# c\nb: 1\n",
			want:  ast.NullType,
		},
		"comment right of the key above the next key": {
			input: "a: &x\n  # c\nb: 1\n",
			want:  ast.NullType,
		},
		"comment in the column of the key above a key of an outer mapping": {
			input: "m:\n  a: &x\n  # c\nb: 1\n",
			want:  ast.NullType,
		},
		"next entry": {
			input: "- &x\n- 1\n",
			want:  ast.NullType,
		},
		"comment in the column of the entry above the next entry": {
			input: "- &x\n# c\n- 1\n",
			want:  ast.NullType,
		},
		"comment right of the entry above the next entry": {
			input: "- &x\n  # c\n- 1\n",
			want:  ast.NullType,
		},
		"comment left of the entry above the next entry": {
			input: "x:\n  - &x\n# c\n  - 1\n",
			want:  ast.NullType,
		},
		"comment at the end of a mapping": {
			input: "a: &x\n# c\n",
			want:  ast.NullType,
		},
		"comment at the end of a sequence": {
			input: "- &x\n# c\n",
			want:  ast.NullType,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Parse returns the value of the anchor x in the given mode.
			parse := func(mode yamlparse.Mode) (*ast.File, ast.Node) {
				t.Helper()

				f, err := yamlparse.ParseBytes([]byte(tc.input), mode)
				require.NoError(t, err)

				v := &anchorFinder{name: "x"}
				for _, doc := range f.Docs {
					ast.Walk(v, doc)
				}

				require.NotNil(t, v.value)

				return f, v.value
			}

			f, got := parse(yamlparse.ParseComments)
			assert.Equal(t, tc.want, got.Type(), "with comments")

			if strings.Contains(tc.input, "# c") {
				assert.Contains(t, f.String(), "# c")
			}

			// Without comments, the anchor takes the same value at the
			// same position, so a comment line moves neither.
			_, want := parse(0)
			assert.Equal(t, tc.want, want.Type(), "without comments")

			gotPos := got.GetToken().Position
			wantPos := want.GetToken().Position
			assert.Equal(t, wantPos.Line, gotPos.Line, "line")
			assert.Equal(t, wantPos.Column, gotPos.Column, "column")
		})
	}
}

func TestParse_CommentLinesAfterAnchorWithoutValue(t *testing.T) {
	t.Parallel()

	// With comments, an anchor without a value anchors a null when only
	// comment lines follow it up to the end of its document. The null sits
	// one column after the start of the anchor, and the tree keeps the
	// comment lines. A directive below such an anchor leaves it a null
	// too, so the copy refuses the directive. Go-yaml takes the first
	// comment line as the value of the anchor, or the directive below the
	// comment lines.
	tcs := map[string]struct {
		input string
		// The nodes of each document, as nodesOf lists them, when the
		// input parses.
		want [][]string
		// The text of each document, when the input parses.
		text []string
		// The comment of the first document, when the input parses.
		comment string
		// The message and the position of the refusal, as "msg L:C".
		err string
		// The reading of go-yaml: the type of the value of the anchor, or
		// the message of its refusal.
		upstream string
	}{
		"root": {
			input:    "&x\n# c\n",
			want:     [][]string{{"Document &", "Anchor &", "String x", "Null null"}},
			text:     []string{"&x"},
			comment:  "# c",
			upstream: "Comment",
		},
		"root below comment lines": {
			input:    "&x\n# c\n# d\n",
			want:     [][]string{{"Document &", "Anchor &", "String x", "Null null"}},
			text:     []string{"&x"},
			comment:  "# c\n# d",
			upstream: "Comment",
		},
		"root after a header above the next document": {
			input: "--- &x\n# c\n---\nb: 1\n",
			want: [][]string{
				{"Document &", "Anchor &", "String x", "Null null"},
				{"Document :", "Mapping :", "MappingValue :", "String b", "Integer 1"},
			},
			text:     []string{"---\n&x", "---\nb: 1"},
			comment:  "# c",
			upstream: "Comment",
		},
		"value of a key": {
			input: "a: &x\n# c\n",
			want: [][]string{{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"String a",
				"Anchor &",
				"String x",
				"Null null",
			}},
			text:     []string{"a: &x\n# c"},
			upstream: "Comment",
		},
		"value of a key above a marker": {
			input: "a: &x\n# c\n...\n",
			want: [][]string{{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"String a",
				"Anchor &",
				"String x",
				"Null null",
			}},
			text:     []string{"a: &x\n# c\n..."},
			upstream: "Comment",
		},
		"item": {
			input: "- &x\n# c\n",
			want: [][]string{{
				"Document -",
				"Sequence -",
				"Anchor &",
				"String x",
				"Null null",
			}},
			text:     []string{"- &x\n# c"},
			upstream: "Comment",
		},
		"explicit key": {
			input: "? &x\n# c\n",
			want: [][]string{{
				"Document &",
				"Mapping &",
				"MappingValue &",
				"MappingKey ?",
				"Anchor &",
				"String x",
				"Null null",
				"Null null",
			}},
			text:     []string{"? &x:\n# c"},
			upstream: "could not find anchor value",
		},
		"value on a line of its own above a comment left of the root": {
			input: "  a:\n    &x\n# c\n---\nb: 1\n",
			want: [][]string{
				{"Document :", "Mapping :", "MappingValue :", "String a", "Anchor &", "String x", "Null null"},
				{"Document :", "Mapping :", "MappingValue :", "String b", "Integer 1"},
			},
			text:     []string{"  a: &x\n  # c", "---\nb: 1"},
			upstream: "Comment",
		},
		"directive below a root anchor": {
			input:    "&x\n%YAML 1.2\n---\nb: 1\n",
			err:      "value is not allowed in this context 2:1",
			upstream: "Directive",
		},
		"directive below a comment line below a root anchor": {
			input:    "&x\n# c\n%YAML 1.2\n---\nb: 1\n",
			err:      "value is not allowed in this context 3:1",
			upstream: "Directive",
		},
		"directive below a comment line below the value of a key": {
			input:    "a: &x\n# c\n%YAML 1.2\n---\nb: 1\n",
			err:      "non-map value is specified 3:1",
			upstream: "Directive",
		},
	}

	parses := map[string]func(string) (*ast.File, error){
		"bytes": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
		},
		"tokens": func(src string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for parse, fn := range parses {
				f, err := fn(tc.input)
				if tc.err != "" {
					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, parse)

					pos := syntaxErr.Token.Position
					assert.Equal(t, tc.err, fmt.Sprintf("%s %d:%d", syntaxErr.Message, pos.Line, pos.Column), parse)

					continue
				}

				require.NoError(t, err, parse)

				got := make([][]string, 0, len(f.Docs))
				text := make([]string, 0, len(f.Docs))

				for _, doc := range f.Docs {
					got = append(got, nodesOf(&ast.File{Docs: []*ast.DocumentNode{doc}}))
					text = append(text, doc.String())

					for _, n := range ast.Filter(ast.AnchorType, doc.Body) {
						anchor, ok := n.(*ast.AnchorNode)
						require.True(t, ok, parse)

						null, ok := anchor.Value.(*ast.NullNode)
						require.True(t, ok, "%s: got %T", parse, anchor.Value)
						assert.Equal(t, token.ImplicitNullType, null.Token.Type, parse)

						start, pos := anchor.Start.Position, null.Token.Position
						assert.Equal(t, [2]int{start.Line, start.Column + 1}, [2]int{pos.Line, pos.Column}, parse)
					}
				}

				assert.Equal(t, tc.want, got, parse)
				assert.Equal(t, tc.text, text, parse)

				var comment string

				if c := f.Docs[0].Comment; c != nil {
					comment = c.String()
				}

				assert.Equal(t, tc.comment, comment, parse)
			}

			// Go-yaml reads the comment line or the directive below the
			// anchor otherwise.
			f, err := parser.ParseBytes([]byte(tc.input), parser.ParseComments)
			if err != nil {
				var syntaxErr *yaml.SyntaxError

				require.ErrorAs(t, err, &syntaxErr)
				assert.Equal(t, tc.upstream, syntaxErr.Message)

				return
			}

			v := &anchorFinder{name: "x"}
			for _, doc := range f.Docs {
				ast.Walk(v, doc)
			}

			require.NotNil(t, v.value)
			assert.Equal(t, tc.upstream, v.value.Type().String())
		})
	}
}

// anchorFinder is an [ast.Visitor] that finds the value of the anchor with
// the given name.
type anchorFinder struct {
	value ast.Node
	name  string
}

// Visit records the value of n when n is the anchor that v looks for.
func (v *anchorFinder) Visit(n ast.Node) ast.Visitor {
	if anchor, ok := n.(*ast.AnchorNode); ok && anchor.Name.GetToken().Value == v.name {
		v.value = anchor.Value
	}

	return v
}

func TestParse_AnchorAfterCollectionTag(t *testing.T) {
	t.Parallel()

	// YAML takes the tag and the anchor of a node in either order. An
	// anchor after a !!map, !!set, !!seq, or !!omap tag holds the node
	// that the tag holds without it, and the tag holds the anchor. Go-yaml
	// requires the collection right after such a tag, so it refuses each
	// text. A "&" whose name does not follow it on its line keeps the
	// refusal. A refusal of a node on the line of the anchor names the
	// node, at line and col of the parse with comments.
	tcs := map[string]struct {
		input     string
		want      []string
		err       string
		line, col int
	}{
		"flow mapping": {
			input: "!!map &x {a: b}\n",
			want: []string{
				"Document !!map", "Tag !!map", "Anchor &", "String x",
				"Mapping {", "MappingValue :", "String a", "String b",
			},
		},
		"flow sequence": {
			input: "!!seq &x [a]\n",
			want:  []string{"Document !!seq", "Tag !!seq", "Anchor &", "String x", "Sequence [", "String a"},
		},
		"block mapping": {
			input: "!!map &x\na: b\n",
			want: []string{
				"Document !!map", "Tag !!map", "Anchor &", "String x",
				"Mapping :", "MappingValue :", "String a", "String b",
			},
		},
		"block sequence": {
			input: "!!seq &x\n- a\n",
			want:  []string{"Document !!seq", "Tag !!seq", "Anchor &", "String x", "Sequence -", "String a"},
		},
		"block mapping in a value": {
			input: "v: !!map &x\n  a: b\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "String v", "Tag !!map", "Anchor &", "String x",
				"Mapping :", "MappingValue :", "String a", "String b",
			},
		},
		"set": {
			input: "v: !!set &x {a}\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "String v", "Tag !!set", "Anchor &", "String x",
				"Mapping {", "MappingValue a", "String a", "Null null",
			},
		},
		"ordered map": {
			input: "v: !!omap &x [a: 1]\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "String v", "Tag !!omap", "Anchor &", "String x",
				"Sequence [", "Mapping :", "MappingValue :", "String a", "Integer 1",
			},
		},
		"block sequence in a block sequence": {
			input: "- !!seq &x\n  - a\n",
			want: []string{
				"Document -", "Sequence -", "Tag !!seq", "Anchor &", "String x", "Sequence -", "String a",
			},
		},
		"comment between the tag and the anchor": {
			input: "v: !!map # c\n  &x {a: b}\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "String v", "Tag !!map", "Anchor &", "String x",
				"Mapping {", "MappingValue :", "String a", "String b",
			},
		},
		"comment line between the anchor and the mapping": {
			input: "v: !!map &x\n  # c\n  a: b\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "String v", "Tag !!map", "Anchor &", "String x",
				"Mapping :", "MappingValue :", "String a", "String b",
			},
		},
		"no node at the end of the document": {
			input: "a: !!map &x\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"String a",
				"Tag !!map",
				"Anchor &",
				"String x",
				"Null null",
			},
		},
		"no node with a comment at the end of the document": {
			input: "a: !!seq &x # c\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"String a",
				"Tag !!seq",
				"Anchor &",
				"String x",
				"Null null",
			},
		},
		"no node in the document": {
			input: "!!seq &x\n",
			want:  []string{"Document !!seq", "Tag !!seq", "Anchor &", "String x", "Null null"},
		},
		"no node before the next key": {
			input: "a: !!map &x\nb: c\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"String a",
				"Tag !!map",
				"Anchor &",
				"String x",
				"Null null",
				"MappingValue :",
				"String b",
				"String c",
			},
		},
		"no node in a flow sequence": {
			input: "[!!map &x ]\n",
			want:  []string{"Document [", "Sequence [", "Tag !!map", "Anchor &", "String x", "Null null"},
		},
		"implicit key": {
			input: "!!map &x : b\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "Tag !!map", "Anchor &", "String x", "Null null",
				"String b",
			},
		},
		"anchor of a key below the tag": {
			// The anchor holds the key a, and the tag holds the mapping.
			input: "!!map\n&x a: b\n",
			want: []string{
				"Document !!map", "Tag !!map", "Mapping :", "MappingValue :", "Anchor &", "String x", "String a",
				"String b",
			},
		},
		"verbatim mapping tag": {
			input: "a: !<tag:yaml.org,2002:map> &x {b: c}\n",
			want: []string{
				"Document :",
				"Mapping :",
				"MappingValue :",
				"String a",
				"Tag !<tag:yaml.org,2002:map>",
				"Anchor &",
				"String x",
				"Mapping {",
				"MappingValue :",
				"String b",
				"String c",
			},
		},
		"flow sequence key": {
			input: "{!!seq &x [a]: c}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "MappingKey ?", "Tag !!seq", "Anchor &", "String x",
				"Sequence [", "String a", "String c",
			},
		},
		"explicit key": {
			input: "? !!map &x {a: b}\n: c\n",
			want: []string{
				"Document :", "Mapping :", "MappingValue :", "MappingKey ?", "Tag !!map", "Anchor &", "String x",
				"Mapping {", "MappingValue :", "String a", "String b", "String c",
			},
		},
		"second anchor below the anchor": {
			input: "!!map &x\n&y {a: b}\n",
			err:   "anchors cannot be used consecutively",
			line:  2,
			col:   1,
		},
		"second anchor below the anchor of a sequence tag": {
			input: "!!seq &x\n&y\n- a\n",
			err:   "anchors cannot be used consecutively",
			line:  2,
			col:   1,
		},
		"second anchor on the line of the anchor": {
			input: "!!map &x &y {a: b}\n",
			err:   "could not find map",
			line:  1,
			col:   10,
		},
		"scalar on the line of the anchor": {
			input: "a: !!map &x b\n",
			err:   "could not find map",
			line:  1,
			col:   13,
		},
		"alias on the line of the anchor": {
			input: "a: !!set &x *y\n",
			err:   "could not find map",
			line:  1,
			col:   13,
		},
		"scalar on the line of the anchor of a sequence tag": {
			input: "a: !!seq &x b\n",
			err:   "value is not allowed in this context",
			line:  1,
			col:   13,
		},
		"scalar in a flow sequence": {
			input: "[!!omap &x b]\n",
			err:   "',' or ']' must be specified",
			line:  1,
			col:   12,
		},
		"scalar in a flow mapping": {
			input: "{a: !!seq &x \"b\"}\n",
			err:   "',' or '}' must be specified",
			line:  1,
			col:   14,
		},
		"sequence under a mapping tag": {
			input: "a: !!map &x [b]\n",
			err:   "could not find map",
		},
		"mapping under a sequence tag": {
			input: "a: !!seq &x {b: c}\n",
			err:   "value is not allowed in this context",
		},
		"explicit key on the line of the anchor": {
			input: "a: !!map &x ? b\n",
			err:   "mapping keys are not allowed after anchor on the same line",
		},
		"no name, comment after a mapping tag": {
			input: "key: !!map & # c\n  {a: b}\n",
			err:   "an anchor or an alias needs a name",
			line:  1,
			col:   12,
		},
		"no name, comment after a sequence tag": {
			input: "- !!seq & # c\n  - a\n",
			err:   "an anchor or an alias needs a name",
			line:  1,
			col:   9,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			readings := map[string]func() (*ast.File, error){
				"bytes": func() (*ast.File, error) {
					return yamlparse.ParseBytes([]byte(tc.input), 0)
				},
				"scanner tokens with comments": func() (*ast.File, error) {
					return yamlparse.Parse(yamlscan.Tokenize(tc.input), yamlparse.ParseComments)
				},
			}

			for reading, parse := range readings {
				f, err := parse()
				if tc.err != "" {
					require.ErrorContains(t, err, tc.err, reading)

					if tc.line != 0 && reading == "scanner tokens with comments" {
						var syntaxErr *yaml.SyntaxError

						require.ErrorAs(t, err, &syntaxErr, reading)
						assert.Equal(t, tc.line, syntaxErr.Token.Position.Line, reading)
						assert.Equal(t, tc.col, syntaxErr.Token.Position.Column, reading)
					}

					continue
				}

				require.NoError(t, err, reading)
				assert.Equal(t, tc.want, nodesOf(f), reading)
			}

			if tc.err == "" {
				return
			}

			_, err := parser.ParseBytes([]byte(tc.input), 0)
			require.Error(t, err, "go-yaml")
		})
	}
}

func TestParse_CommentLinesInFlowCollection(t *testing.T) {
	t.Parallel()

	// Comment lines can stand after the "[", the "{", or a "," of a flow
	// collection, before a "," or its closing bracket, and between a key
	// and its ":". The parse with comments reads the nodes of the parse
	// without them. The value of the key takes the lines before a ":", and
	// an entry takes the lines before it. The lines before the closing
	// bracket become the foot comment of the collection. The parse with
	// comments refuses each text that the parse without them refuses.
	type refusal struct {
		msg       string
		line, col int
	}

	tcs := map[string]struct {
		input string
		// The nodes that hold a comment, as commentedNodes lists them.
		comments []string
		// The foot comments, by path.
		feet map[string]string
		// The start of each pair, as mappingValueStarts lists them, when
		// the test checks them.
		starts []string
		// The refusal of the parse with comments, when it refuses the
		// input.
		err *refusal
	}{
		"before the colon of an explicit key in a flow mapping": {
			input:    "{? a\n# c\n: 1}\n",
			comments: []string{"Integer 1: # c"},
		},
		"before the colon of an explicit key in a flow sequence": {
			input:    "[? a\n# c\n: 1]\n",
			comments: []string{"Integer 1: # c"},
		},
		"before the colon of a flow sequence key": {
			input:    "{[a]\n# c\n: b}\n",
			comments: []string{"String b: # c"},
		},
		"before the colon of a flow mapping key": {
			input:    "{{a: b}\n# c\n: d}\n",
			comments: []string{"String d: # c"},
		},
		"before the colon of an explicit flow sequence key in a flow mapping": {
			input:    "{? [a]\n# c\n: b}\n",
			comments: []string{"String b: # c"},
		},
		"before the colon of an explicit flow sequence key in a flow sequence": {
			input:    "[? [a]\n# c\n: b]\n",
			comments: []string{"String b: # c"},
		},
		"before the colon of a string tag key": {
			input:    "{!!str\n# c\n: 1}\n",
			comments: []string{"Integer 1: # c"},
			starts:   []string{"MappingValue 3:1"},
		},
		"before the colon of a null tag key": {
			input:    "{!!null\n# c\n: 1}\n",
			comments: []string{"Integer 1: # c"},
			starts:   []string{"MappingValue 3:1"},
		},
		"before a comma in a flow sequence": {
			input:    "a: [1\n# c\n , 2]\n",
			comments: []string{"Integer 2: # c"},
		},
		"before the end of a flow sequence": {
			input: "[1\n# c\n]\n",
			feet:  map[string]string{"$[0]": "# c"},
		},
		"before the end of a flow mapping": {
			input: "{a: 1\n# c\n}\n",
			feet:  map[string]string{"$.a": "# c"},
		},
		"before a comma in a flow mapping": {
			input:    "{a: b\n# c\n,x: y}\n",
			comments: []string{"MappingValue :: # c"},
		},
		"after an explicit key before the end of a flow mapping": {
			input: "{? a\n# c\n}\n",
			feet:  map[string]string{"$.a": "# c"},
		},
		"after an explicit key before a comma": {
			input:    "{? a\n# c\n, b}\n",
			comments: []string{"MappingValue b: # c"},
		},
		"after an explicit key before the end of a flow sequence": {
			input: "[? a\n# c\n]\n",
			feet:  map[string]string{"$[0]": "# c"},
		},
		"after a key without a colon before a comma": {
			input:    "{a\n# c\n,b}\n",
			comments: []string{"MappingValue b: # c"},
		},
		"at the start of a flow mapping": {
			input:    "{\n# c\na: 1}\n",
			comments: []string{"MappingValue :: # c"},
		},
		"between flow mapping entries": {
			input:    "a: {b: 1,\n# c\n  d: 2}\n",
			comments: []string{"MappingValue :: # c"},
		},
		"after a trailing comma of a flow mapping": {
			input: "{a: 1,\n# c\n}\n",
			feet:  map[string]string{"$.a": "# c"},
		},
		"after a trailing comma of a flow sequence": {
			input: "[a,\n# c\n]\n",
			feet:  map[string]string{"$[0]": "# c"},
		},
		"in an empty flow mapping": {
			input: "a: {\n  # c\n }\n",
			feet:  map[string]string{"$.a": "# c"},
		},
		"in an empty flow sequence": {
			input: "a: [\n  # c\n ]\n",
			feet:  map[string]string{"$.a": "# c"},
		},
		"after a colon before the end of a flow mapping": {
			input: "{a:\n# c\n}\n",
			feet:  map[string]string{"$.a": "# c"},
		},
		"after a colon before a comma": {
			input:    "{a:\n# c\n, b: c}\n",
			comments: []string{"MappingValue :: # c"},
		},
		"after the colon of a pair before the end of a flow sequence": {
			input: "[a:\n# c\n]\n",
			feet:  map[string]string{"$[0]": "# c"},
		},
		"before an explicit flow sequence key": {
			input:    "{a: 1,\n# c\n? [x]: b}\n",
			comments: []string{"MappingValue :: # c"},
		},
		"before an explicit key without a node": {
			input:    "{\n# c\n? : b}\n",
			comments: []string{"MappingValue :: # c"},
		},
		"before a flow sequence key": {
			input:    "{a: 1,\n# c\n[x]: b}\n",
			comments: []string{"MappingValue :: # c"},
		},
		"before a string tag key without a colon": {
			input:    "{a: 1,\n# c\n!!str , b: c}\n",
			comments: []string{"MappingValue !!str: # c"},
		},
		"after an explicit flow sequence key before a comma": {
			input:    "{? [x]\n# c\n, a: b}\n",
			comments: []string{"MappingValue :: # c"},
		},
		"after an explicit flow sequence key before the end of a flow sequence": {
			input: "[? [x]\n# c\n]\n",
			feet:  map[string]string{"$[0]": "# c"},
		},
		"on the last line of a plain scalar before the end of a flow sequence": {
			input:    "[a\n b # c\n]\n",
			comments: []string{"String a b: # c"},
		},
		"on the last line of a plain scalar before a comma": {
			input:    "[a\n b # c\n, d]\n",
			comments: []string{"String a b: # c"},
		},
		"on the last line of a quoted scalar before the end of a flow mapping": {
			input:    "{a: \"x\n y\" # c\n}\n",
			comments: []string{"String x y: # c"},
		},
		"below an anchor without a value": {
			input:    "[&x\n# c\n]\n",
			comments: []string{"Null null: # c"},
		},
		"below a tag without a value": {
			input:    "[!t\n# c\n, a]\n",
			comments: []string{"Null null: # c"},
		},
		"below a string tag key without a colon": {
			input:    "{!!str\n# c\n}\n",
			comments: []string{"String : # c"},
		},
		"below a string tag of an explicit key in a flow mapping": {
			input:    "{? !!str\n# c\n: 1}\n",
			comments: []string{"String : # c"},
		},
		"below a string tag of an explicit key in a flow sequence": {
			input:    "[? !!str\n# c\n: 1]\n",
			comments: []string{"String : # c"},
		},
		"below a tag key": {
			input:    "{!t\n# c\n: 1}\n",
			comments: []string{"Integer 1: # c"},
		},
		"below an anchor key": {
			input:    "{&x\n# c\n: 1}\n",
			comments: []string{"Integer 1: # c"},
		},
		// The null after the ":" holds the comment.
		"below a tag key without a value": {
			input:    "{!t\n# c\n:, a: b}\n",
			comments: []string{"Null null: # c"},
		},
		"below a tag key above a flow mapping": {
			input:    "{!t\n# c\n: {b: 1}}\n",
			comments: []string{"MappingValue :: # c"},
		},
		"between the anchor and the tag of a key": {
			input:    "{&x\n# c\n!t\n# d\n: 1}\n",
			comments: []string{"Tag !t: # c", "Integer 1: # d"},
		},
		"below a tag key in a nested flow mapping": {
			input:    "a: {!t\n  # c\n  : 1}\n",
			comments: []string{"Integer 1: # c"},
		},
		"before an empty key at the start of a flow mapping": {
			input:    "{\n# c\n: b}\n",
			comments: []string{"MappingValue :: # c"},
		},
		"before an empty key after a comma": {
			input:    "{a: 1,\n# c\n: b}\n",
			comments: []string{"MappingValue :: # c"},
		},
		"before an empty key without a value": {
			input:    "{a: 1,\n# c\n:}\n",
			comments: []string{"MappingValue :: # c"},
		},
		"before an empty key in a nested flow mapping": {
			input:    "a: {\n  # c\n  : b}\n",
			comments: []string{"MappingValue :: # c"},
		},
		"after the line comment of a comma": {
			input:    "{a: 1, # d\n# f\nb: 2}\n",
			comments: []string{"MappingValue :: # d\n# f"},
		},
		"after the line comment of a trailing comma of a flow mapping": {
			input: "{a: 1, # d\n# c\n}\n",
			feet:  map[string]string{"$.a": "# d\n# c"},
		},
		"after the line comment of a trailing comma of a flow sequence": {
			input: "[a, # d\n# c\n]\n",
			feet:  map[string]string{"$[0]": "# d\n# c"},
		},
		"before a string tag key before the end of a flow mapping": {
			input:    "{a: 1,\n# c\n!!str ,}\n",
			comments: []string{"MappingValue !!str: # c"},
		},
		"before an anchor key": {
			input:    "{a: 1,\n# c\n&x}\n",
			comments: []string{"MappingValue &: # c"},
		},
		"below a string tag key with a line comment": {
			input:    "{!!str # l\n# c\n: 1}\n",
			comments: []string{"Tag !!str: # l", "Integer 1: # c"},
			starts:   []string{"MappingValue 3:1"},
		},
		"around the line comment of a comma": {
			input:    "{a: 1\n# c\n, # e\nb: 2}\n",
			comments: []string{"MappingValue :: # c\n# e"},
		},
		"in an empty flow mapping at the root": {
			input: "{\n# c\n}\n",
			feet:  map[string]string{"$": "# c"},
		},
		"in an empty flow sequence at the root": {
			input: "[\n# c\n]\n",
			feet:  map[string]string{"$": "# c"},
		},
		"between a tag key and its colon in a flow sequence": {
			input: "[!t\n# c\n: 1]\n",
			err:   &refusal{"found an invalid key for this map", 3, 1},
		},
		"between an anchor key and its colon in a flow sequence": {
			input: "[&x\n# c\n: 1]\n",
			err:   &refusal{"found an invalid key for this map", 3, 1},
		},
		"between a scalar in a value and a colon": {
			input: "{x: a\n# c\n:}\n",
			err:   &refusal{"',' or '}' must be specified", 2, 1},
		},
		"between a scalar in a value and a colon before a comma": {
			input: "{x: a\n# c\n:, y: b}\n",
			err:   &refusal{"',' or '}' must be specified", 2, 1},
		},
		"between a flow sequence and a colon in a flow sequence": {
			input: "[[a]\n# c\n: b]\n",
			err:   &refusal{"found an invalid key for this map", 3, 1},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for tokens, parse := range map[string]func(m yamlparse.Mode) (*ast.File, error){
				"bytes": func(m yamlparse.Mode) (*ast.File, error) {
					return yamlparse.ParseBytes([]byte(tc.input), m)
				},
				"scanner tokens": func(m yamlparse.Mode) (*ast.File, error) {
					return yamlparse.Parse(yamlscan.Tokenize(tc.input), m)
				},
			} {
				f, err := parse(yamlparse.ParseComments)
				if tc.err != nil {
					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, tokens)
					assert.Equal(t, tc.err.msg, syntaxErr.Message, tokens)
					assert.Equal(t, tc.err.line, syntaxErr.Token.Position.Line, tokens)
					assert.Equal(t, tc.err.col, syntaxErr.Token.Position.Column, tokens)

					_, err = parse(0)
					require.Error(t, err, tokens)

					continue
				}

				require.NoError(t, err, tokens)

				plain, err := parse(0)
				require.NoError(t, err, tokens)

				assert.Equal(t, nodesOf(plain), nodesOf(f), tokens)
				assert.Equal(t, tc.comments, commentedNodes(f), tokens)

				feet := tc.feet
				if feet == nil {
					feet = map[string]string{}
				}

				require.Len(t, f.Docs, 1, tokens)
				assert.Equal(t, feet, footComments(f.Docs[0]), tokens)

				if tc.starts != nil {
					assert.Equal(t, tc.starts, mappingValueStarts(f), tokens)
				}
			}
		})
	}
}

func TestParse_CommentLinesAboveHeldCommentLines(t *testing.T) {
	t.Parallel()

	// A node can hold comment lines above its token when the parse gives
	// it comment lines from above. The parse with comments then gives the
	// node one group that holds both, in the order of the text. For a
	// mapping, the node is its first pair. Go-yaml refuses each input when
	// it keeps comments.
	tcs := map[string]struct {
		input string
		// The path of the pair that holds the comments.
		path string
		// The comments of the pair.
		want string
	}{
		"block mapping value": {
			input: "v:\n  # h\n  {\n  # i\n  a: 1}\n",
			path:  "$.v.a",
			want:  "# h\n# i",
		},
		"root": {
			input: "# h\n{\n# i\na: 1}\n",
			path:  "$.a",
			want:  "# h\n# i",
		},
		"tagged block mapping value": {
			input: "v: !t\n  # h\n  {\n  # i\n  a: 1}\n",
			path:  "$.v.a",
			want:  "# h\n# i",
		},
		"explicit key": {
			input: "# h\n{\n# i\n? a: 1}\n",
			path:  "$.a",
			want:  "# h\n# i",
		},
		"comment line only above the first pair": {
			input: "v:\n  {\n  # i\n  a: 1}\n",
			path:  "$.v.a",
			want:  "# i",
		},
		"comment line below the line comment of a comma": {
			input: "{a: 1, # d\n# f\nb: 2}\n",
			path:  "$.b",
			want:  "# d\n# f",
		},
		"comment lines between an explicit key and its colon": {
			input: "? a\n# c\n:\n  # d\n  x: y\n",
			path:  "$.a.x",
			want:  "# c\n# d",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := parser.ParseBytes([]byte(tc.input), parser.ParseComments)
			require.Error(t, err)

			for tokens, parse := range map[string]func(m yamlparse.Mode) (*ast.File, error){
				"bytes": func(m yamlparse.Mode) (*ast.File, error) {
					return yamlparse.ParseBytes([]byte(tc.input), m)
				},
				"scanner tokens": func(m yamlparse.Mode) (*ast.File, error) {
					return yamlparse.Parse(yamlscan.Tokenize(tc.input), m)
				},
			} {
				f, err := parse(yamlparse.ParseComments)
				require.NoError(t, err, tokens)

				plain, err := parse(0)
				require.NoError(t, err, tokens)

				assert.Equal(t, nodesOf(plain), nodesOf(f), tokens)
				assert.Equal(t, []string{"MappingValue :: " + tc.want}, commentedNodes(f), tokens)

				var pair ast.Node

				for _, n := range ast.Filter(ast.MappingValueType, f.Docs[0].Body) {
					if n.GetPath() == tc.path {
						pair = n
					}
				}

				require.NotNil(t, pair, tokens)
				require.NotNil(t, pair.GetComment(), tokens)
				assert.Equal(t, tc.want, pair.GetComment().String(), tokens)
				assert.Equal(t, tc.path, pair.GetComment().GetPath(), tokens)
			}
		})
	}
}

func TestParse_LineCommentBelowCommentLines(t *testing.T) {
	t.Parallel()

	// With comments, a node keeps its line comment after the comment lines
	// above it, in one comment group. A block sequence keeps the comment
	// after its first "-", and a flow collection keeps the comment after
	// its opening bracket. A block scalar keeps go-yaml's group, because
	// go-yaml's printer writes the whole group on its header line. The
	// parse moves the line comment of a scalar value in a block mapping to
	// the foot comment of its pair, and [yamlparse.ValueComment] gives it
	// back. The parse without comments finds the nodes that go-yaml finds.
	tcs := map[string]struct {
		input string
		// The nodes that hold a comment, as valueCommentedNodes lists
		// them.
		comments []string
		// The nodes that hold a comment in go-yaml's parse.
		upstream []string
	}{
		"block mapping value": {
			input:    "a:\n  # d\n  b # e\n",
			comments: []string{"String b: # d\n# e"},
			upstream: []string{"String b: # d"},
		},
		"flow mapping value": {
			input:    "{a:\n# d\n b # e\n}\n",
			comments: []string{"String b: # d\n# e"},
			upstream: []string{"String b: # d"},
		},
		"value of an explicit key": {
			input:    "? a\n# d\n: b # e\n",
			comments: []string{"String b: # d\n# e"},
		},
		"sequence item": {
			input:    "-\n  # d\n  b # e\n",
			comments: []string{"String b: # d\n# e"},
			upstream: []string{"String b: # d"},
		},
		"flow sequence value": {
			input:    "a:\n  # d\n  [b] # e\n",
			comments: []string{"Sequence [: # d\n# e"},
			upstream: []string{"Sequence [: # d"},
		},
		"flow mapping value with a line comment": {
			input:    "a:\n  # d\n  {x: y} # e\n",
			comments: []string{"Mapping {: # d\n# e"},
			upstream: []string{"Mapping {: # d"},
		},
		"root scalar": {
			input:    "# d\nb # e\n",
			comments: []string{"String b: # d\n# e"},
			upstream: []string{"String b: # d"},
		},
		"root flow mapping": {
			input:    "# h\n{a: 1, b: 2} # l\n",
			comments: []string{"Mapping {: # h\n# l"},
			upstream: []string{"Mapping {: # h"},
		},
		"comment after the first dash of a block sequence": {
			input:    "a:\n  # d\n  - # c\n    b\n",
			comments: []string{"Sequence -: # d\n# c"},
			upstream: []string{"Sequence -: # d"},
		},
		"tag with a line comment": {
			input:    "-\n  # d\n  !t # c\n  k: b\n",
			comments: []string{"Tag !t: # d\n# c"},
			upstream: []string{"Tag !t: # d"},
		},
		"tag and value with line comments": {
			input:    "a:\n  # d\n  !t # c\n  b # e\n",
			comments: []string{"Tag !t: # d\n# c", "String b: # e"},
			upstream: []string{"Tag !t: # d", "String b: # e"},
		},
		"empty flow sequence with a comment after its bracket": {
			input:    "# h\n[ # c\n]\n",
			comments: []string{"Sequence [: # h\n# c"},
			upstream: []string{"Sequence [: # h"},
		},
		"flow sequence with a comment after its bracket": {
			input:    "# h\n[ # c\n  1]\n",
			comments: []string{"Sequence [: # h\n# c"},
			upstream: []string{"Sequence [: # h"},
		},
		"flow mapping with a comment after its brace": {
			input:    "# h\n{ # c\n  a: 1}\n",
			comments: []string{"Mapping {: # h\n# c"},
		},
		"block scalar": {
			input:    "a:\n  # d\n  | # e\n    b\n",
			comments: []string{"Literal |: # d"},
			upstream: []string{"Literal |: # d"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if tc.upstream != nil {
				up, err := parser.ParseBytes([]byte(tc.input), parser.ParseComments)
				require.NoError(t, err)
				assert.Equal(t, tc.upstream, commentedNodes(up))
			}

			plain, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			require.NoError(t, err)

			stock, err := parser.ParseBytes([]byte(tc.input), 0)
			require.NoError(t, err)
			assert.Equal(t, stock.String(), plain.String())

			for reading, parse := range commentParses {
				f, err := parse(tc.input)
				require.NoError(t, err, reading)
				assert.Equal(t, tc.comments, valueCommentedNodes(f), reading)
				assert.Equal(t, nodesOf(plain), nodesOf(f), reading)
			}
		})
	}
}

func TestParse_NodeAfterColonlessFlowKey(t *testing.T) {
	t.Parallel()

	// An explicit key without a ":" in a flow collection ends at a ",", or
	// at the end of the collection. A node after the node of the key, also
	// after a collection tag or a quoted scalar, belongs to the node of
	// the key. YAML refuses such a node, as it refuses "[!!seq b]".
	// Go-yaml reads the node as the value of the key, so it reads "{?
	// !!seq b}" as {null: b}.
	tcs := map[string]struct {
		input string
		msg   string
		// The position of the node that the refusal names, as line:column,
		// in the tokens of the scanner. Go-yaml's lexer puts a token after
		// a tag on its line one column left of its place.
		pos string
	}{
		"scalar after a mapping tag and an anchor in a flow sequence": {
			// The error names the scalar after the anchor.
			input: "[? !!map &x b]\n",
			msg:   "',' or ']' must be specified",
			pos:   "1:13",
		},
		"scalar after a sequence tag in a flow mapping": {
			input: "{? !!seq b}\n",
			msg:   "',' or '}' must be specified",
			pos:   "1:10",
		},
		"scalar after a sequence tag in a flow sequence": {
			input: "[? !!seq b]\n",
			msg:   "',' or ']' must be specified",
			pos:   "1:10",
		},
		"scalar after a mapping tag": {
			input: "{? !!map b}\n",
			msg:   "',' or '}' must be specified",
			pos:   "1:10",
		},
		"scalar after a set tag": {
			input: "{? !!set b}\n",
			msg:   "',' or '}' must be specified",
			pos:   "1:10",
		},
		"scalar after an ordered map tag": {
			input: "{? !!omap b}\n",
			msg:   "',' or '}' must be specified",
			pos:   "1:11",
		},
		"quoted scalar after a sequence tag": {
			input: "{? !!seq \"b\"}\n",
			msg:   "',' or '}' must be specified",
			pos:   "1:10",
		},
		"alias after a sequence tag": {
			input: "{? !!seq *a}\n",
			msg:   "',' or '}' must be specified",
			pos:   "1:10",
		},
		"anchored scalar after a sequence tag": {
			input: "{? !!seq &x b}\n",
			msg:   "',' or '}' must be specified",
			pos:   "1:13",
		},
		"anchored scalar after a mapping tag": {
			input: "{? !!map &x b}\n",
			msg:   "',' or '}' must be specified",
			pos:   "1:13",
		},
		"anchored scalar after a sequence tag before a pair": {
			input: "{? !!seq &x b, c: d}\n",
			msg:   "',' or '}' must be specified",
			pos:   "1:13",
		},
		"anchored scalar after a sequence tag in a flow sequence": {
			input: "[? !!seq &x b]\n",
			msg:   "',' or ']' must be specified",
			pos:   "1:13",
		},
		"scalar after a sequence tag before an entry": {
			input: "[? !!seq b, c]\n",
			msg:   "',' or ']' must be specified",
			pos:   "1:10",
		},
		"scalar below a sequence tag": {
			input: "{? !!seq\n b}\n",
			msg:   "',' or '}' must be specified",
			pos:   "2:2",
		},
		"scalar below a sequence tag in a flow sequence": {
			input: "[? !!seq\n a]\n",
			msg:   "',' or ']' must be specified",
			pos:   "2:2",
		},
		"scalar below a comment after a sequence tag": {
			input: "{? !!seq # c\n b}\n",
			msg:   "',' or '}' must be specified",
			pos:   "2:2",
		},
		"scalar after a sequence tag in a nested flow mapping": {
			input: "[{? !!seq b}]\n",
			msg:   "',' or '}' must be specified",
			pos:   "1:11",
		},
		"scalar after a sequence tag in a nested flow sequence": {
			input: "{a: [? !!seq b]}\n",
			msg:   "',' or ']' must be specified",
			pos:   "1:14",
		},
		"scalar after a quoted scalar": {
			input: "{? \"a\" b}\n",
			msg:   "',' or '}' must be specified",
			pos:   "1:8",
		},
		"quoted scalar after a quoted scalar": {
			input: "[? 'a' \"b\"]\n",
			msg:   "',' or ']' must be specified",
			pos:   "1:8",
		},
		"scalar after a flow sequence under a sequence tag": {
			input: "{? !!seq [a] b}\n",
			msg:   "',' or '}' must be specified",
			pos:   "1:14",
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
				for tokens, parse := range map[string]func() (*ast.File, error){
					"bytes":          func() (*ast.File, error) { return yamlparse.ParseBytes([]byte(tc.input), m) },
					"scanner tokens": func() (*ast.File, error) { return yamlparse.Parse(yamlscan.Tokenize(tc.input), m) },
				} {
					reading := mode + ", " + tokens

					_, err := parse()

					var syntaxErr *yaml.SyntaxError

					require.ErrorAs(t, err, &syntaxErr, reading)
					assert.Equal(t, tc.msg, syntaxErr.Message, reading)

					if tokens == "scanner tokens" {
						p := syntaxErr.Token.Position
						assert.Equal(t, tc.pos, fmt.Sprintf("%d:%d", p.Line, p.Column), reading)
					}
				}
			}
		})
	}
}

func TestParse_NodeAfterColonlessFlowKeyKept(t *testing.T) {
	t.Parallel()

	// A ",", the end of the collection, a ":", or a comment after the node
	// of an explicit key in a flow collection keeps the reading of the
	// key.
	tcs := map[string]struct {
		input string
		want  []string
	}{
		"empty sequence before a comma": {
			input: "{? !!seq , c: d}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue !!seq", "MappingKey ?", "Tag !!seq",
				"Sequence ,", "Null null", "MappingValue :", "String c", "String d",
			},
		},
		"flow sequence under a sequence tag": {
			input: "[? !!seq [a]]\n",
			want: []string{
				"Document [", "Sequence [", "Mapping ]", "MappingValue ]", "MappingKey ?", "Tag !!seq",
				"Sequence [", "String a", "Null null",
			},
		},
		"quoted scalar before a comment": {
			input: "{? \"a\" # c\n}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue a", "MappingKey ?", "String a", "Null null",
			},
		},
		"scalar before a colon": {
			input: "{? a : b}\n",
			want: []string{
				"Document {", "Mapping {", "MappingValue :", "MappingKey ?", "String a", "String b",
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for tokens, parse := range map[string]func() (*ast.File, error){
				"bytes":          func() (*ast.File, error) { return yamlparse.ParseBytes([]byte(tc.input), 0) },
				"scanner tokens": func() (*ast.File, error) { return yamlparse.Parse(yamlscan.Tokenize(tc.input), 0) },
			} {
				f, err := parse()
				require.NoError(t, err, tokens)
				assert.Equal(t, tc.want, nodesOf(f), tokens)
			}
		})
	}
}

func TestParse_LineCommentAfterEmptySequenceTag(t *testing.T) {
	t.Parallel()

	// With comments, a "!!seq" or "!!omap" tag without content holds an
	// empty sequence that starts at the token after the tag. The node of
	// that token, such as the collection of a "]" or a "}", keeps the line
	// comment of the token. The empty sequence does not take a copy of it.
	// Go-yaml gives the sequence a copy, so the comment stands twice in
	// the tree.
	tcs := map[string]struct {
		input string
		// The nodes that hold a comment, as commentedNodes lists them.
		want []string
		// The nodes that hold a comment in go-yaml's tree, or nil when
		// go-yaml refuses the input.
		upstream []string
	}{
		"flow sequence": {
			input:    "v: [!!seq\n  ] # c\n",
			want:     []string{"Sequence [: # c"},
			upstream: []string{"Sequence [: # c", "Sequence ]: # c"},
		},
		"flow sequence after an item": {
			input:    "v: [a, !!seq ] # c\n",
			want:     []string{"Sequence [: # c"},
			upstream: []string{"Sequence [: # c", "Sequence ]: # c"},
		},
		"value of a flow mapping": {
			input:    "v: {a: !!seq\n  } # c\n",
			want:     []string{"Mapping {: # c"},
			upstream: []string{"Mapping {: # c", "Sequence }: # c"},
		},
		"implicit key of a flow mapping": {
			input: "v: {!!seq\n  } # c\n",
			want:  []string{"Mapping {: # c"},
		},
		"anchored implicit key of a flow mapping": {
			input: "v: {&x !!seq\n  } # c\n",
			want:  []string{"Mapping {: # c"},
		},
		"omap tag on an implicit key of a flow mapping": {
			input: "v: {!!omap\n  } # c\n",
			want:  []string{"Mapping {: # c"},
		},
		"explicit key of a flow mapping": {
			// Go-yaml gives every tag of an explicit key with only
			// properties a null, so it reads the tag on a null key.
			input:    "v: {? !!seq\n  } # c\n",
			want:     []string{"Mapping {: # c"},
			upstream: []string{"Mapping {: # c"},
		},
		"flow mapping at the root": {
			input: "{!!seq } # c\n",
			want:  []string{"Mapping {: # c"},
		},
	}

	readings := map[string]func(src string) (*ast.File, error){
		"bytes": func(src string) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), yamlparse.ParseComments)
		},
		"scanner tokens": func(src string) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), yamlparse.ParseComments)
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			up, err := parser.ParseBytes([]byte(tc.input), parser.ParseComments)
			if tc.upstream == nil {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tc.upstream, commentedNodes(up))
			}

			for reading, parse := range readings {
				f, err := parse(tc.input)
				require.NoError(t, err, reading)
				assert.Equal(t, tc.want, commentedNodes(f), reading)
			}
		})
	}
}

func TestParseBytes_PlainScalarTab(t *testing.T) {
	t.Parallel()

	// Go-yaml's lexer drops each tab inside the text of a plain scalar
	// from its value. ParseBytes keeps those tabs, as the scanner of
	// internal/yamlscan and YAML do.
	tcs := map[string]struct {
		input string
		// The parsed input.
		want string
		// The parsed input of go-yaml.
		stock string
	}{
		"block mapping value": {
			input: "k: a\tb\n",
			want:  "k: a\tb\n",
			stock: "k: ab\n",
		},
		"quote inside the scalar": {
			input: "k: x\"t\tb\"\n",
			want:  "k: x\"t\tb\"\n",
			stock: "k: x\"tb\"\n",
		},
		"two tabs": {
			input: "k: a\t\tb c\n",
			want:  "k: a\t\tb c\n",
			stock: "k: ab c\n",
		},
		"space before the tab": {
			input: "k: a \tb\n",
			want:  "k: a \tb\n",
			stock: "k: a b\n",
		},
		"space after the tab": {
			input: "k: a\t b\n",
			want:  "k: a\t b\n",
			stock: "k: a b\n",
		},
		"block mapping key": {
			input: "a\tb: c\n",
			want:  "a\tb: c\n",
			stock: "ab: c\n",
		},
		"explicit key": {
			input: "? a\tb\n: c\td\n",
			want:  "? a\tb: c\td\n",
			stock: "? ab: cd\n",
		},
		"block sequence entry": {
			input: "- a\tb\n",
			want:  "- a\tb\n",
			stock: "- ab\n",
		},
		"flow sequence entries": {
			input: "[a\tb, c\td]\n",
			want:  "[a\tb, c\td]\n",
			stock: "[ab, cd]\n",
		},
		"flow mapping key": {
			input: "{a\tb: c}\n",
			want:  "{a\tb: c}\n",
			stock: "{ab: c}\n",
		},
		"folded lines": {
			input: "k: a\tb\n  c\td\n",
			want:  "k: a\tb c\td\n",
			stock: "k: ab cd\n",
		},
		"CRLF line breaks": {
			input: "k: a\tb\r\n  c\td\r\nz: 1\r\n",
			want:  "k: a\tb c\td\nz: 1\n",
			stock: "k: ab cd\nz: 1\n",
		},
		"folded lines in a flow sequence": {
			input: "k: [a\tb\n  c, d]\n",
			want:  "k: [a\tb c, d]\n",
			stock: "k: [ab c, d]\n",
		},
		"anchored and tagged scalar": {
			input: "k: &x !!str a\tb\nj: *x\n",
			want:  "k: &x !!str a\tb\nj: *x\n",
			stock: "k: &x !!str ab\nj: *x\n",
		},
		// The words of a directive end at its line.
		"directive before the document": {
			input: "%YAML 1.2\n---\nk: a\tb\n",
			want:  "%YAML 1.2\n---\nk: a\tb\n",
			stock: "%YAML 1.2\n---\nk: ab\n",
		},
		// The lexer puts the line break after the directive in the Origin
		// of the comment.
		"comment after a directive": {
			input: "%YAML 1.2 # c\n--- a\tb\n",
			want:  "%YAML 1.2\n---\na\tb\n",
			stock: "%YAML 1.2\n---\nab\n",
		},
		// A tab at the end of the text is not part of the scalar.
		"tab before a comment": {
			input: "k: a\t#c\n",
			want:  "k: a\n",
			stock: "k: a\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			require.NoError(t, err)
			assert.Equal(t, tc.want, f.String())

			scanned, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), 0)
			require.NoError(t, err)
			assert.Equal(t, tc.want, scanned.String())

			stock, err := parser.ParseBytes([]byte(tc.input), 0)
			require.NoError(t, err)
			assert.Equal(t, tc.stock, stock.String())
		})
	}

	// The scalar takes the type that its value gives it. Go-yaml reads
	// these scalars as a number and a null.
	types := map[string]struct {
		input string
		want  ast.NodeType
		stock ast.NodeType
	}{
		"number": {
			input: "k: 1\t2\n",
			want:  ast.StringType,
			stock: ast.IntegerType,
		},
		"null": {
			input: "k: nu\tll\n",
			want:  ast.StringType,
			stock: ast.NullType,
		},
	}

	scalarType := func(t *testing.T, f *ast.File) ast.NodeType {
		t.Helper()

		require.Len(t, f.Docs, 1)

		mapping, ok := f.Docs[0].Body.(*ast.MappingNode)
		require.True(t, ok)
		require.Len(t, mapping.Values, 1)

		return mapping.Values[0].Value.Type()
	}

	for name, tc := range types {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			require.NoError(t, err)
			assert.Equal(t, tc.want, scalarType(t, f))

			scanned, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), 0)
			require.NoError(t, err)
			assert.Equal(t, tc.want, scalarType(t, scanned))

			stock, err := parser.ParseBytes([]byte(tc.input), 0)
			require.NoError(t, err)
			assert.Equal(t, tc.stock, scalarType(t, stock))
		})
	}

	// A block scalar keeps each tab of its text, as in go-yaml.
	kept := map[string]struct {
		input string
		want  string
	}{
		"block scalar": {
			input: "a: |\n  x\ty\n",
			want:  "a: |\n  x\ty\n",
		},
	}

	for name, tc := range kept {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			require.NoError(t, err)
			assert.Equal(t, tc.want, f.String())

			stock, err := parser.ParseBytes([]byte(tc.input), 0)
			require.NoError(t, err)
			assert.Equal(t, tc.want, stock.String())
		})
	}
}

func TestParseBytes_AnchorNameTab(t *testing.T) {
	t.Parallel()

	// YAML ends the name of an anchor at a tab. Go-yaml's lexer reads the
	// text after the tab into the name and drops the tab from it.
	// ParseBytes ends the name at the tab, as the scanner of
	// internal/yamlscan does.
	tcs := map[string]struct {
		input string
		// The parsed input.
		want string
		// The parsed input of go-yaml.
		stock string
		// The error of go-yaml's parse, when it refuses the input.
		stockErr string
	}{
		"plain scalar": {
			input: "&a\tb c\n",
			want:  "&a b c\n",
			stock: "&ab c\n",
		},
		"two tabs": {
			input:    "&a\t\tb\n",
			want:     "&a b\n",
			stockErr: "undefined anchor value",
		},
		"two tabs before a colon": {
			input: "&a\t\t: c\n",
			want:  "&a: c\n",
			// Go-yaml reads the anchor name "a:" on the scalar "c".
			stock: "&a: c\n",
		},
		"tab inside the scalar": {
			input: "&a\tb\tc d\n",
			want:  "&a b\tc d\n",
			stock: "&abc d\n",
		},
		"block mapping value": {
			input: "k: &a\tb\nj: *a\n",
			want:  "k: &a b\nj: *a\n",
			stock: "k: &ab\nj: *a\n",
		},
		"block mapping key": {
			input: "&a\tb: c\n",
			want:  "&a b: c\n",
			stock: "&ab: c\n",
		},
		"block sequence entry": {
			input:    "- &a\tb\n",
			want:     "- &a b\n",
			stockErr: "undefined anchor value",
		},
		"flow sequence entry": {
			input:    "[&a\tb, c]\n",
			want:     "[&a b, c]\n",
			stockErr: "unexpected scalar value type",
		},
		"folded lines": {
			input: "&a\tb\n  c\n",
			want:  "&a b c\n",
			stock: "&ab c\n",
		},
		"tag": {
			input: "k: &a\t!!str b\n",
			want:  "k: &a !!str b\n",
			stock: "k: &a!!str b\n",
		},
		"number": {
			input:    "&a\t1\n",
			want:     "&a 1\n",
			stockErr: "undefined anchor value",
		},
		"double-quoted scalar": {
			input:    "&a\t\"b\"\n",
			want:     "&a \"b\"\n",
			stockErr: "undefined anchor value",
		},
		"flow sequence": {
			input:    "&a\t[b]\n",
			want:     "&a [b]\n",
			stockErr: "undefined anchor value",
		},
		"properties of a key": {
			input:    "&a\t!t : c\n",
			want:     "&a !t : c\n",
			stockErr: "found an invalid key for this map",
		},
		"CRLF line break": {
			input:    "&a\tb\r\n",
			want:     "&a b\n",
			stockErr: "undefined anchor value",
		},
		"space and a tab before a colon": {
			input:    "&a \t: c\n",
			want:     "&a: c\n",
			stockErr: "tab character cannot use as a map key directly",
		},
		"space and two tabs before a colon": {
			input:    "&a \t\t: c\n",
			want:     "&a: c\n",
			stockErr: "tab character cannot use as a map key directly",
		},
		"tab and a space before a colon": {
			input:    "&a\t \t: c\n",
			want:     "&a: c\n",
			stockErr: "tab character cannot use as a map key directly",
		},
		"space and a tab before a block mapping key": {
			input:    "&a \tb: c\n",
			want:     "&a b: c\n",
			stockErr: "tab character cannot use as a map key directly",
		},
		"space and a tab before a colon in a block sequence entry": {
			input:    "- &a \t: c\n",
			want:     "- &a: c\n",
			stockErr: "tab character cannot use as a map key directly",
		},
		"space and a tab before a colon in a flow mapping": {
			input:    "{&a \t: c}\n",
			want:     "{&a: c}\n",
			stockErr: "tab character cannot use as a map key directly",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			require.NoError(t, err)
			assert.Equal(t, tc.want, f.String())

			scanned, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), 0)
			require.NoError(t, err)
			assert.Equal(t, tc.want, scanned.String())

			stock, err := parser.ParseBytes([]byte(tc.input), 0)
			if tc.stockErr != "" {
				require.ErrorContains(t, err, tc.stockErr)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.stock, stock.String())
		})
	}

	// The name holds the tab in its Origin, as the scanner of
	// internal/yamlscan gives it.
	t.Run("origin", func(t *testing.T) {
		t.Parallel()

		f, err := yamlparse.ParseBytes([]byte("&a\tb c\n"), 0)
		require.NoError(t, err)
		require.Len(t, f.Docs, 1)

		anchor, ok := f.Docs[0].Body.(*ast.AnchorNode)
		require.True(t, ok)
		assert.Equal(t, "a", anchor.Name.GetToken().Value)
		assert.Equal(t, "a\t", anchor.Name.GetToken().Origin)

		value := anchor.Value.GetToken()
		assert.Equal(t, "b c", value.Value)
		assert.Equal(t, "b c\n", value.Origin)
		assert.Equal(t, 4, value.Position.Column)
		assert.Equal(t, 4, value.Position.Offset)
	})

	// The name holds the space and the tab in its Origin, as the scanner
	// gives it.
	t.Run("origin after a space", func(t *testing.T) {
		t.Parallel()

		f, err := yamlparse.ParseBytes([]byte("&a \tb: c\n"), 0)
		require.NoError(t, err)
		require.Len(t, f.Docs, 1)

		body, ok := f.Docs[0].Body.(*ast.MappingNode)
		require.True(t, ok)
		require.Len(t, body.Values, 1)

		anchor, ok := body.Values[0].Key.(*ast.AnchorNode)
		require.True(t, ok)
		assert.Equal(t, "a", anchor.Name.GetToken().Value)
		assert.Equal(t, "a \t", anchor.Name.GetToken().Origin)

		key := anchor.Value.GetToken()
		assert.Equal(t, "b", key.Value)
		assert.Equal(t, "b", key.Origin)
		assert.Equal(t, 5, key.Position.Column)
		assert.Equal(t, 5, key.Position.Offset)
	})
}

func TestParseBytes_AliasNameTab(t *testing.T) {
	t.Parallel()

	// YAML ends the name of an alias at a tab. Go-yaml's lexer reads the
	// text after the tab into the name and drops the tab from it.
	// ParseBytes ends the name at the tab, as the scanner of
	// internal/yamlscan does.
	tcs := map[string]struct {
		input string
		// The parsed input.
		want string
		// The error of the parse, when it refuses the input.
		err string
		// The parsed input of go-yaml.
		stock string
		// The error of go-yaml's parse, when it refuses the input.
		stockErr string
	}{
		"plain scalar after the alias": {
			input: "k: *a\tb\n",
			err:   "[1:7] value is not allowed in this context. map key-value is pre-defined",
			stock: "k: *ab\n",
		},
		"two tabs before a plain scalar": {
			input: "k: *a\t\tb\n",
			err:   "value is not allowed in this context. map key-value is pre-defined",
			stock: "k: *ab\n",
		},
		"block mapping key": {
			input:    "a: &a x\n*a\t: c\n",
			want:     "a: &a x\n*a: c\n",
			stockErr: "non-map value is specified",
		},
		"two tabs before a colon": {
			input:    "a: &a x\n*a\t\t: c\n",
			want:     "a: &a x\n*a: c\n",
			stockErr: "non-map value is specified",
		},
		"space and a tab before a colon": {
			input:    "a: &a x\n*a \t: c\n",
			want:     "a: &a x\n*a: c\n",
			stockErr: "tab character cannot use as a map key directly",
		},
		"space and two tabs before a colon": {
			input:    "a: &a x\n*a \t\t: c\n",
			want:     "a: &a x\n*a: c\n",
			stockErr: "tab character cannot use as a map key directly",
		},
		"space and a tab before a colon in a flow mapping": {
			input:    "{*a \t: b}\n",
			want:     "{*a: b}\n",
			stockErr: "tab character cannot use as a map key directly",
		},
		"nested block mapping key": {
			input:    "a: &a x\nb:\n  *a\t: c\n",
			want:     "a: &a x\nb:\n  *a: c\n",
			stockErr: "value is not allowed in this context",
		},
		"block sequence entry key": {
			input:    "a: &a x\nb:\n- *a\t: c\n",
			want:     "a: &a x\nb:\n- *a: c\n",
			stockErr: "value is not allowed in this context",
		},
		"flow mapping key": {
			input:    "{*a\t: b}\n",
			want:     "{*a: b}\n",
			stockErr: "could not find flow map content",
		},
		"flow sequence entry": {
			input: "[*a\t, b]\n",
			want:  "[*a, b]\n",
			stock: "[*a, b]\n",
		},
		"comment": {
			input: "k: *a\t# c\n",
			want:  "k: *a\n",
			stock: "k: *a\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			scanned, scanErr := yamlparse.Parse(yamlscan.Tokenize(tc.input), 0)

			if tc.err != "" {
				require.ErrorContains(t, err, tc.err)
				require.ErrorContains(t, scanErr, tc.err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tc.want, f.String())

				require.NoError(t, scanErr)
				assert.Equal(t, tc.want, scanned.String())
			}

			stock, err := parser.ParseBytes([]byte(tc.input), 0)
			if tc.stockErr != "" {
				require.ErrorContains(t, err, tc.stockErr)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.stock, stock.String())
		})
	}

	// The token after the name holds the tab in its Origin, so the snippet
	// of the error shows the line as the input holds it.
	t.Run("origin", func(t *testing.T) {
		t.Parallel()

		_, err := yamlparse.ParseBytes([]byte("k: *a\tb\n"), 0)
		require.ErrorContains(t, err, "k: *a\tb")
	})

	// The alias key keeps the name "a" and the place of its ":".
	t.Run("key", func(t *testing.T) {
		t.Parallel()

		f, err := yamlparse.ParseBytes([]byte("*a\t: c\n"), 0)
		require.NoError(t, err)
		require.Len(t, f.Docs, 1)

		body, ok := f.Docs[0].Body.(*ast.MappingNode)
		require.True(t, ok)
		require.Len(t, body.Values, 1)

		m := body.Values[0]
		alias, ok := m.Key.(*ast.AliasNode)
		require.True(t, ok)
		assert.Equal(t, "a", alias.Value.GetToken().Value)
		assert.Equal(t, 4, m.Start.Position.Column)
		assert.Equal(t, 4, m.Start.Position.Offset)
	})
}

func TestParseBytes_TagTab(t *testing.T) {
	t.Parallel()

	// YAML ends a tag at a tab. Go-yaml's lexer reads the tab, and the
	// text after it, into the tag. ParseBytes ends the tag at the tab, as
	// the scanner of internal/yamlscan does.
	tcs := map[string]struct {
		input string
		// The parsed input.
		want string
		// The error of the parse, when it refuses the input.
		err string
		// The parsed input of go-yaml.
		stock string
		// The error of go-yaml's parse, when it refuses the input.
		stockErr string
	}{
		"block mapping key": {
			input: "!t\tk: c\n",
			want:  "!t k: c\n",
			// Go-yaml reads the tag "!t\tk:" on the scalar "c".
			stock: "!t\tk: c\n",
		},
		"nested block mapping key": {
			input: "v:\n  !!map\tk: c\n",
			want:  "v: !!map\n        k: c\n",
			stock: "v: !!map\tk: c\n",
		},
		"two tabs before a block mapping key": {
			input: "!!str\t\ta: 1\n",
			want:  "!!str a: 1\n",
			stock: "!!str\t\ta: 1\n",
		},
		"space and a tab before a block mapping key": {
			input:    "!t \tk: c\n",
			want:     "!t k: c\n",
			stockErr: "tab character cannot use as a map key directly",
		},
		"tab, space, and tab before a block mapping key": {
			input:    "!t\t \tk: c\n",
			want:     "!t k: c\n",
			stockErr: "tab character cannot use as a map key directly",
		},
		"double-quoted key": {
			input: "!t\t\"k\": c\n",
			want:  "!t \"k\": c\n",
			stock: "!t\t\"k\": c\n",
		},
		"colon": {
			input: "!!str\t: c\n",
			want:  "!!str : c\n",
			stock: "!!str\t: c\n",
		},
		"block mapping value": {
			input: "k: !!str\tc\n",
			want:  "k: !!str c\n",
			stock: "k: !!str\tc \n",
		},
		"block sequence entry": {
			input: "- !!str\tc\n",
			want:  "- !!str c\n",
			stock: "- !!str\tc \n",
		},
		"flow sequence entry": {
			input:    "[!!str\tc]\n",
			want:     "[!!str c]\n",
			stockErr: "sequence end token ']' not found",
		},
		"tag before a comma": {
			input:    "[!!str\t, b]\n",
			want:     "[!!str , b]\n",
			stockErr: "unexpected scalar value type",
		},
		"flow mapping key": {
			input:    "{!!str\tk: c}\n",
			want:     "{!!str k: c}\n",
			stockErr: "could not find flow map content",
		},
		"comment": {
			input: "k: !!str\t# c\n",
			want:  "k: !!str \n",
			// Go-yaml reads the tag "!!str\t#" on the scalar "c".
			stock: "k: !!str\t# c\n",
		},
		"end of the line": {
			input: "k: !!str\t\nj: 1\n",
			want:  "k: !!str \nj: 1\n",
			stock: "k: !!str\t\nj: 1\n",
		},
		"end of the input": {
			input: "k: !!str\t",
			want:  "k: !!str \n",
			stock: "k:\n",
		},
		"anchor": {
			input: "!t\t&a k: c\n",
			want:  "!t &a k: c\n",
			stock: "!t\t&a k: c\n",
		},
		"block scalar": {
			input: "!t\t|\n  x\n",
			want:  "!t |\n  x\n",
			stock: "!t\t| x\n",
		},
		// YAML puts a line break between a tag and the first "-" of its
		// sequence.
		"space and a tab before a sequence entry": {
			input:    "!t \t- a\n",
			err:      "sequence entries are not allowed after tag on the same line",
			stockErr: "tab character cannot use as a sequence delimiter",
		},
		"tab before a sequence entry": {
			input: "k: !t\t- a\n",
			err:   "sequence entries are not allowed after tag on the same line",
			// Go-yaml reads the tag "!t\t-" on the scalar "a".
			stock: "k: !t\t- a\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			scanned, scanErr := yamlparse.Parse(yamlscan.Tokenize(tc.input), 0)

			if tc.err != "" {
				require.ErrorContains(t, err, tc.err)
				require.ErrorContains(t, scanErr, tc.err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tc.want, f.String())

				require.NoError(t, scanErr)
				assert.Equal(t, tc.want, scanned.String())
			}

			stock, err := parser.ParseBytes([]byte(tc.input), 0)
			if tc.stockErr != "" {
				require.ErrorContains(t, err, tc.stockErr)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.stock, stock.String())
		})
	}

	// The tag holds the tab in its Origin, as the scanner of
	// internal/yamlscan gives it.
	t.Run("origin", func(t *testing.T) {
		t.Parallel()

		f, err := yamlparse.ParseBytes([]byte("!t\tk: c\n"), 0)
		require.NoError(t, err)
		require.Len(t, f.Docs, 1)

		tag := f.Docs[0].Body.GetToken()
		for tag.Prev != nil {
			tag = tag.Prev
		}

		require.Equal(t, token.TagType, tag.Type)
		assert.Equal(t, "!t", tag.Value)
		assert.Equal(t, "!t\t", tag.Origin)

		key := tag.Next
		require.NotNil(t, key)
		assert.Equal(t, "k", key.Value)
		assert.Equal(t, "k", key.Origin)
		assert.Equal(t, 4, key.Position.Column)
		assert.Equal(t, 4, key.Position.Offset)
	})

	// The tag holds the space and the tab in its Origin, as the scanner
	// gives it.
	t.Run("origin after a space", func(t *testing.T) {
		t.Parallel()

		f, err := yamlparse.ParseBytes([]byte("!t \tk: c\n"), 0)
		require.NoError(t, err)
		require.Len(t, f.Docs, 1)

		tag := f.Docs[0].Body.GetToken()
		for tag.Prev != nil {
			tag = tag.Prev
		}

		require.Equal(t, token.TagType, tag.Type)
		assert.Equal(t, "!t \t", tag.Origin)

		key := tag.Next
		require.NotNil(t, key)
		assert.Equal(t, "k", key.Value)
		assert.Equal(t, "k", key.Origin)
		assert.Equal(t, 5, key.Position.Column)
		assert.Equal(t, 5, key.Position.Offset)
	})
}

func TestParseBytes_PlainScalarTabPosition(t *testing.T) {
	t.Parallel()

	// Go-yaml's lexer skips the column of most tabs inside the text of a
	// plain scalar. It counts the column only when the tab stands at or
	// before the column that it keeps from the last mapping key, "-", or
	// "?" before the tab. It still counts a skipped tab in the offset and
	// in the indent of its line.
	//
	// So it gives the scalar an offset one too high for each skipped tab
	// on its first line. It adds those tabs to the IndentNum of the
	// scalar. It gives each later token on the last line of the scalar a
	// column one too low for each skipped tab. It adds the tabs to the
	// IndentNum of the token too. The tokens of ParseBytes count each such
	// tab as the scanner of internal/yamlscan counts it.
	tcs := map[string]struct {
		input string
		// The offset, the column, and the IndentNum of each token, in
		// order.
		offsets, columns, indents []int
		// The offset, the column, and the IndentNum of each of go-yaml's
		// tokens, in order.
		stockOffsets, stockColumns, stockIndents []int
	}{
		"flow sequence entries": {
			input:        "[a\tb, c\td]\n",
			offsets:      []int{1, 2, 5, 7, 10},
			columns:      []int{1, 2, 5, 7, 10},
			indents:      []int{0, 0, 0, 0, 0},
			stockOffsets: []int{1, 3, 5, 8, 10},
			stockColumns: []int{1, 2, 4, 6, 8},
			stockIndents: []int{0, 1, 1, 2, 2},
		},
		"block mapping value": {
			input:        "k: a\tb c\nz: 1\n",
			offsets:      []int{1, 2, 4, 10, 11, 13},
			columns:      []int{1, 2, 4, 1, 2, 4},
			indents:      []int{0, 0, 0, 0, 0, 0},
			stockOffsets: []int{1, 2, 5, 10, 11, 13},
			stockColumns: []int{1, 2, 4, 1, 2, 4},
			stockIndents: []int{0, 0, 1, 0, 0, 0},
		},
		"tab after the text": {
			input:        "[a\t, b]\n",
			offsets:      []int{1, 2, 4, 6, 7},
			columns:      []int{1, 2, 4, 6, 7},
			indents:      []int{0, 0, 0, 0, 0},
			stockOffsets: []int{1, 3, 4, 6, 7},
			stockColumns: []int{1, 2, 3, 5, 6},
			stockIndents: []int{0, 1, 1, 1, 1},
		},
		"tabs before a comment": {
			input:        "k: a\tb\t# c\n",
			offsets:      []int{1, 2, 4, 8},
			columns:      []int{1, 2, 4, 8},
			indents:      []int{0, 0, 0, 0},
			stockOffsets: []int{1, 2, 6, 8},
			stockColumns: []int{1, 2, 4, 6},
			stockIndents: []int{0, 0, 2, 2},
		},
		// The lexer leaves the tab out of the Origin of the scalar.
		"tab that ends a line": {
			input:        "k: a\t\nz: 1\n",
			offsets:      []int{1, 2, 4, 7, 8, 10},
			columns:      []int{1, 2, 4, 1, 2, 4},
			indents:      []int{0, 0, 0, 0, 0, 0},
			stockOffsets: []int{1, 2, 5, 7, 8, 10},
			stockColumns: []int{1, 2, 4, 1, 2, 4},
			stockIndents: []int{0, 0, 1, 0, 0, 0},
		},
		"folded lines": {
			input:        "k: [a\tb\n  c\td, x]\n",
			offsets:      []int{1, 2, 4, 5, 14, 16, 17},
			columns:      []int{1, 2, 4, 5, 6, 8, 9},
			indents:      []int{0, 0, 0, 0, 2, 2, 2},
			stockOffsets: []int{1, 2, 4, 6, 14, 16, 17},
			stockColumns: []int{1, 2, 4, 5, 5, 7, 8},
			stockIndents: []int{0, 0, 0, 1, 3, 3, 3},
		},
		// The tab that opens the second line counts in the indent of the
		// line, but the tab after the text does not.
		"tab that opens a folded line": {
			input:        "k: [a\n  \tb\tc, d]\n",
			offsets:      []int{1, 2, 4, 5, 13, 15, 16},
			columns:      []int{1, 2, 4, 5, 7, 9, 10},
			indents:      []int{0, 0, 0, 0, 3, 3, 3},
			stockOffsets: []int{1, 2, 4, 5, 13, 15, 16},
			stockColumns: []int{1, 2, 4, 5, 5, 7, 8},
			stockIndents: []int{0, 0, 0, 0, 4, 4, 4},
		},
		// The lexer gives the scalar the column of the tab before it.
		"tab before the scalar": {
			input:        "k:\ta\tb\n",
			offsets:      []int{1, 2, 4},
			columns:      []int{1, 2, 4},
			indents:      []int{0, 0, 1},
			stockOffsets: []int{1, 2, 5},
			stockColumns: []int{1, 2, 3},
			stockIndents: []int{0, 0, 2},
		},
		"tab before the first entry": {
			input:        "[\ta\tb, c\td]\n",
			offsets:      []int{1, 3, 6, 8, 11},
			columns:      []int{1, 3, 6, 8, 11},
			indents:      []int{0, 1, 1, 1, 1},
			stockOffsets: []int{1, 4, 6, 9, 11},
			stockColumns: []int{1, 2, 4, 6, 8},
			stockIndents: []int{0, 2, 2, 3, 3},
		},
		// Go-yaml reads the tabs and the text after them into the name of
		// the anchor. ParseBytes ends the name at the first tab.
		"anchor before the scalar": {
			input:        "k: &a\tb\tc d\n",
			offsets:      []int{1, 2, 4, 5, 7},
			columns:      []int{1, 2, 4, 5, 7},
			indents:      []int{0, 0, 0, 0, 0},
			stockOffsets: []int{1, 2, 4, 7, 11},
			stockColumns: []int{1, 2, 4, 5, 9},
			stockIndents: []int{0, 0, 0, 2, 2},
		},
		// The tab stands before the column of the key b, so the lexer
		// counts its column.
		"counted tab before a key": {
			input:        "a:\n  b: c\nd\t: e\n",
			offsets:      []int{1, 2, 6, 7, 9, 11, 13, 15},
			columns:      []int{1, 2, 3, 4, 6, 1, 3, 5},
			indents:      []int{0, 0, 2, 2, 2, 0, 0, 0},
			stockOffsets: []int{1, 2, 6, 7, 9, 11, 13, 15},
			stockColumns: []int{1, 2, 3, 4, 6, 1, 3, 5},
			stockIndents: []int{0, 0, 2, 2, 2, 0, 0, 0},
		},
		"counted tab after a block scalar": {
			input:        "k: |\n  x\na\t: b\n",
			offsets:      []int{1, 2, 4, 8, 10, 12, 14},
			columns:      []int{1, 2, 4, 3, 1, 3, 5},
			indents:      []int{0, 0, 0, 0, 0, 0, 0},
			stockOffsets: []int{1, 2, 4, 7, 9, 11, 13},
			stockColumns: []int{1, 2, 4, 3, 1, 3, 5},
			stockIndents: []int{0, 0, 0, 0, 0, 0, 0},
		},
		// The lexer counts the column of the tab inside the text, and it
		// skips the column of the tab after the text.
		"counted and skipped tabs": {
			input:        "k: >\n  x\na\tb\t: c\n",
			offsets:      []int{1, 2, 4, 8, 10, 14, 16},
			columns:      []int{1, 2, 4, 3, 1, 5, 7},
			indents:      []int{0, 0, 0, 0, 0, 0, 0},
			stockOffsets: []int{1, 2, 4, 7, 10, 13, 15},
			stockColumns: []int{1, 2, 4, 3, 1, 4, 6},
			stockIndents: []int{0, 0, 0, 0, 1, 1, 1},
		},
		"tagged scalar": {
			input:        "[!t a\tb, c]\n",
			offsets:      []int{1, 2, 5, 8, 10, 11},
			columns:      []int{1, 2, 5, 8, 10, 11},
			indents:      []int{0, 0, 0, 0, 0, 0},
			stockOffsets: []int{1, 2, 5, 7, 9, 10},
			stockColumns: []int{1, 2, 4, 6, 8, 9},
			stockIndents: []int{0, 0, 1, 1, 1, 1},
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		for modeName, mode := range modes {
			t.Run(name+" "+modeName, func(t *testing.T) {
				t.Parallel()

				f, err := yamlparse.ParseBytes([]byte(tc.input), mode)
				require.NoError(t, err)
				assert.Equal(t, tc.offsets, tokenOffsets(f))
				assert.Equal(t, tc.columns, tokenColumns(f))
				assert.Equal(t, tc.indents, tokenIndents(f))

				f, err = parser.ParseBytes([]byte(tc.input), parser.Mode(mode))
				require.NoError(t, err)
				assert.Equal(t, tc.stockOffsets, tokenOffsets(f))
				assert.Equal(t, tc.stockColumns, tokenColumns(f))
				assert.Equal(t, tc.stockIndents, tokenIndents(f))

				f, err = yamlparse.Parse(yamlscan.Tokenize(tc.input), mode)
				require.NoError(t, err)
				assert.Equal(t, tc.offsets, tokenOffsets(f))
				assert.Equal(t, tc.columns, tokenColumns(f))
				assert.Equal(t, tc.indents, tokenIndents(f))
			})
		}
	}

	// The position of an error after such a scalar names the column of its
	// token. Go-yaml names a column one too low for each tab.
	input := "[a\tb, c\td] x\n"

	_, err := yamlparse.ParseBytes([]byte(input), 0)
	require.Error(t, err)
	assert.True(t, strings.HasPrefix(err.Error(), "[1:12] "), err.Error())

	_, err = yamlparse.Parse(yamlscan.Tokenize(input), 0)
	require.Error(t, err)
	assert.True(t, strings.HasPrefix(err.Error(), "[1:12] "), err.Error())

	_, err = parser.ParseBytes([]byte(input), 0)
	require.Error(t, err)
	assert.True(t, strings.HasPrefix(err.Error(), "[1:10] "), err.Error())

	// The lexer counts the column of the tab after d, so the error names
	// the column of the second ":" as go-yaml names it.
	input = "a:\n  b: c\nd\t: e: f\n"

	for _, parse := range []func() error{
		func() error { _, err := yamlparse.ParseBytes([]byte(input), 0); return err },
		func() error { _, err := yamlparse.Parse(yamlscan.Tokenize(input), 0); return err },
		func() error { _, err := parser.ParseBytes([]byte(input), 0); return err },
	} {
		err := parse()
		require.Error(t, err)
		assert.True(t, strings.HasPrefix(err.Error(), "[3:5] "), err.Error())
	}
}

func TestParseBytes_BlankTabPosition(t *testing.T) {
	t.Parallel()

	// Go-yaml's lexer moves through a tab before a token without counting
	// a column for it when the tab stands past the column that it keeps
	// from the last mapping key, "-", or "?". It still counts the tab in
	// the offset. So it gives the token after the tab, and each later
	// token on the line, a column one too low for each such tab. The
	// tokens of ParseBytes count each such tab, as the scanner of
	// internal/yamlscan counts it.
	tcs := map[string]struct {
		input string
		// The offset, the column, and the IndentNum of each token, in
		// order.
		offsets, columns, indents []int
		// The column of each of go-yaml's tokens, in order.
		stockColumns []int
	}{
		"scalar and comment after a value tab": {
			input:        "k:\ta # c\n",
			offsets:      []int{1, 2, 4, 6},
			columns:      []int{1, 2, 4, 6},
			indents:      []int{0, 0, 1, 1},
			stockColumns: []int{1, 2, 3, 5},
		},
		"flow sequence after a value tab": {
			input:        "k:\t[a]\n",
			offsets:      []int{1, 2, 4, 5, 6},
			columns:      []int{1, 2, 4, 5, 6},
			indents:      []int{0, 0, 1, 1, 1},
			stockColumns: []int{1, 2, 3, 4, 5},
		},
		"scalar and comment after a sequence entry tab": {
			input:        "-\ta # c\n",
			offsets:      []int{1, 3, 5},
			columns:      []int{1, 3, 5},
			indents:      []int{0, 1, 1},
			stockColumns: []int{1, 2, 4},
		},
		"tab between spaces": {
			input:        "k:  \t a\n",
			offsets:      []int{1, 2, 7},
			columns:      []int{1, 2, 7},
			indents:      []int{0, 0, 1},
			stockColumns: []int{1, 2, 6},
		},
		"tabs before each token": {
			input:        "k:\t[a,\tb]\n",
			offsets:      []int{1, 2, 4, 5, 6, 8, 9},
			columns:      []int{1, 2, 4, 5, 6, 8, 9},
			indents:      []int{0, 0, 1, 1, 1, 2, 2},
			stockColumns: []int{1, 2, 3, 4, 5, 6, 7},
		},
		"tab that opens a flow sequence line": {
			input:        "\t[a]\n",
			offsets:      []int{2, 3, 4},
			columns:      []int{2, 3, 4},
			indents:      []int{1, 1, 1},
			stockColumns: []int{1, 2, 3},
		},
		"tab after a document header": {
			input:        "--- \tscalar\n",
			offsets:      []int{1, 6},
			columns:      []int{1, 6},
			indents:      []int{0, 1},
			stockColumns: []int{1, 5},
		},
		// The lexer counts the tab in the column of the scalar, and the
		// scalar keeps its column.
		"scalar before a space after a space and a tab": {
			input:        "k: \tbb \n",
			offsets:      []int{1, 2, 5},
			columns:      []int{1, 2, 5},
			indents:      []int{0, 0, 1},
			stockColumns: []int{1, 2, 5},
		},
		"entry before a space after a space and a tab": {
			input:        "- \tllama \n",
			offsets:      []int{1, 4},
			columns:      []int{1, 4},
			indents:      []int{0, 1},
			stockColumns: []int{1, 4},
		},
		// The lexer gives the scalar an offset one too high. The scalar
		// moves as far as the "[" before it.
		"scalar with a tab in a flow sequence after a value tab": {
			input:        "k:\t[a\tb]\n",
			offsets:      []int{1, 2, 4, 5, 8},
			columns:      []int{1, 2, 4, 5, 8},
			indents:      []int{0, 0, 1, 1, 1},
			stockColumns: []int{1, 2, 3, 4, 6},
		},
		"alias name and comment after a value tab": {
			input:        "a: &x 1\nb:\t*x\t# c\n",
			offsets:      []int{1, 2, 4, 5, 7, 9, 10, 12, 13, 15},
			columns:      []int{1, 2, 4, 5, 7, 1, 2, 4, 5, 7},
			indents:      []int{0, 0, 0, 0, 0, 0, 0, 1, 1, 1},
			stockColumns: []int{1, 2, 4, 5, 7, 1, 2, 3, 4, 5},
		},
		// The tag moves by two columns, and the scalar after it moves to
		// the column of its offset.
		"scalar after a tag after two tabs": {
			input:        "-\t\t!t a  \n",
			offsets:      []int{1, 4, 7},
			columns:      []int{1, 4, 7},
			indents:      []int{0, 2, 2},
			stockColumns: []int{1, 2, 6},
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		for modeName, mode := range modes {
			t.Run(name+" "+modeName, func(t *testing.T) {
				t.Parallel()

				f, err := yamlparse.ParseBytes([]byte(tc.input), mode)
				require.NoError(t, err)
				assert.Equal(t, tc.offsets, tokenOffsets(f))
				assert.Equal(t, tc.columns, tokenColumns(f))
				assert.Equal(t, tc.indents, tokenIndents(f))

				f, err = parser.ParseBytes([]byte(tc.input), parser.Mode(mode))
				require.NoError(t, err)
				assert.Equal(t, tc.stockColumns, tokenColumns(f))

				f, err = yamlparse.Parse(yamlscan.Tokenize(tc.input), mode)
				require.NoError(t, err)
				assert.Equal(t, tc.offsets, tokenOffsets(f))
				assert.Equal(t, tc.columns, tokenColumns(f))
				assert.Equal(t, tc.indents, tokenIndents(f))
			})
		}
	}

	// The position of an error after such a tab names the column of its
	// token. Go-yaml names a column one too low for each tab.
	input := "k:\t[a] x\n"

	_, err := yamlparse.ParseBytes([]byte(input), 0)
	require.Error(t, err)
	assert.True(t, strings.HasPrefix(err.Error(), "[1:8] "), err.Error())

	_, err = yamlparse.Parse(yamlscan.Tokenize(input), 0)
	require.Error(t, err)
	assert.True(t, strings.HasPrefix(err.Error(), "[1:8] "), err.Error())

	_, err = parser.ParseBytes([]byte(input), 0)
	require.Error(t, err)
	assert.True(t, strings.HasPrefix(err.Error(), "[1:7] "), err.Error())

	// Each parse refuses the "::" after such a tab at its column.
	input = "k:\t::\n"

	for _, parse := range []func() error{
		func() error { _, err := yamlparse.ParseBytes([]byte(input), 0); return err },
		func() error { _, err := yamlparse.Parse(yamlscan.Tokenize(input), 0); return err },
		func() error { _, err := parser.ParseBytes([]byte(input), 0); return err },
	} {
		err := parse()
		require.Error(t, err)
		assert.True(t, strings.HasPrefix(err.Error(), "[1:4] "), err.Error())
	}

	// A tag after two such tabs keeps the column of its first rune.
	input = ":\t{\t!t{ \n"

	_, err = yamlparse.ParseBytes([]byte(input), 0)
	require.Error(t, err)
	assert.True(t, strings.HasPrefix(err.Error(), "[1:5] "), err.Error())

	_, err = yamlparse.Parse(yamlscan.Tokenize(input), 0)
	require.Error(t, err)
	assert.True(t, strings.HasPrefix(err.Error(), "[1:5] "), err.Error())
}

// tokenIndents returns the IndentNum of each token of the first document
// of f, from the first token to the last.
func tokenIndents(f *ast.File) []int {
	tk := f.Docs[0].Body.GetToken()
	for tk.Prev != nil {
		tk = tk.Prev
	}

	var indents []int

	for ; tk != nil; tk = tk.Next {
		indents = append(indents, tk.Position.IndentNum)
	}

	return indents
}

func TestParseBytes_PlainScalarLineEndBlanks(t *testing.T) {
	t.Parallel()

	// When the text of a plain scalar reaches a line break, go-yaml's
	// lexer places the scalar back from the line break by the runes of its
	// text. It leaves out the blanks before the line break, but it counts
	// each space among them in the column and the offset. So it gives the
	// scalar a column and an offset one too high for each such space. The
	// tokens of ParseBytes place the scalar at its first rune, as the
	// scanner of internal/yamlscan places it.
	tcs := map[string]struct {
		input string
		// The offset, the column, and the IndentNum of each token, in
		// order.
		offsets, columns, indents []int
		// The offset, the column, and the IndentNum of each of go-yaml's
		// tokens, in order.
		stockOffsets, stockColumns, stockIndents []int
	}{
		"mapping value": {
			input:        "k: a \nz: 1\n",
			offsets:      []int{1, 2, 4, 7, 8, 10},
			columns:      []int{1, 2, 4, 1, 2, 4},
			indents:      []int{0, 0, 0, 0, 0, 0},
			stockOffsets: []int{1, 2, 5, 7, 8, 10},
			stockColumns: []int{1, 2, 5, 1, 2, 4},
			stockIndents: []int{0, 0, 0, 0, 0, 0},
		},
		"folded lines": {
			input:        "k: a \n  b\n",
			offsets:      []int{1, 2, 4},
			columns:      []int{1, 2, 4},
			indents:      []int{0, 0, 0},
			stockOffsets: []int{1, 2, 5},
			stockColumns: []int{1, 2, 5},
			stockIndents: []int{0, 0, 0},
		},
		// Only the blanks that end the first line of the text count.
		"blanks that end each line": {
			input:        "k: a  \n  b \n  c\nz: 1\n",
			offsets:      []int{1, 2, 4, 17, 18, 20},
			columns:      []int{1, 2, 4, 1, 2, 4},
			indents:      []int{0, 0, 0, 0, 0, 0},
			stockOffsets: []int{1, 2, 6, 17, 18, 20},
			stockColumns: []int{1, 2, 6, 1, 2, 4},
			stockIndents: []int{0, 0, 0, 0, 0, 0},
		},
		"sequence entries": {
			input:        "- a \n- b\n",
			offsets:      []int{1, 3, 6, 8},
			columns:      []int{1, 3, 1, 3},
			indents:      []int{0, 0, 0, 0},
			stockOffsets: []int{1, 4, 6, 8},
			stockColumns: []int{1, 4, 1, 3},
			stockIndents: []int{0, 0, 0, 0},
		},
		"flow sequence entry": {
			input:        "[a \n, b]\n",
			offsets:      []int{1, 2, 5, 7, 8},
			columns:      []int{1, 2, 1, 3, 4},
			indents:      []int{0, 0, 0, 0, 0},
			stockOffsets: []int{1, 3, 5, 7, 8},
			stockColumns: []int{1, 3, 1, 3, 4},
			stockIndents: []int{0, 0, 0, 0, 0},
		},
		"CRLF": {
			input:        "k: a \r\nz: 1\r\n",
			offsets:      []int{1, 2, 4, 8, 9, 11},
			columns:      []int{1, 2, 4, 1, 2, 4},
			indents:      []int{0, 0, 0, 0, 0, 0},
			stockOffsets: []int{1, 2, 5, 8, 9, 11},
			stockColumns: []int{1, 2, 5, 1, 2, 4},
			stockIndents: []int{0, 0, 0, 0, 0, 0},
		},
		"tagged scalar": {
			input:        "k: !!str a \nz: 1\n",
			offsets:      []int{1, 2, 4, 10, 13, 14, 16},
			columns:      []int{1, 2, 4, 10, 1, 2, 4},
			indents:      []int{0, 0, 0, 0, 0, 0, 0},
			stockOffsets: []int{1, 2, 4, 10, 12, 13, 15},
			stockColumns: []int{1, 2, 4, 10, 1, 2, 4},
			stockIndents: []int{0, 0, 0, 0, 0, 0, 0},
		},
		// The lexer skips the column of the tab, but it counts the tab in
		// the offset and the indent.
		"tab and space": {
			input:        "k: a\t \nz: 1\n",
			offsets:      []int{1, 2, 4, 8, 9, 11},
			columns:      []int{1, 2, 4, 1, 2, 4},
			indents:      []int{0, 0, 0, 0, 0, 0},
			stockOffsets: []int{1, 2, 6, 8, 9, 11},
			stockColumns: []int{1, 2, 5, 1, 2, 4},
			stockIndents: []int{0, 0, 1, 0, 0, 0},
		},
		"space and tab before a folded line": {
			input:        "kkkkkk:\n  a \t \n  b\nz: 1\n",
			offsets:      []int{1, 7, 11, 20, 21, 23},
			columns:      []int{1, 7, 3, 1, 2, 4},
			indents:      []int{0, 0, 2, 0, 0, 0},
			stockOffsets: []int{1, 7, 14, 20, 21, 23},
			stockColumns: []int{1, 7, 5, 1, 2, 4},
			stockIndents: []int{0, 0, 3, 0, 0, 0},
		},
		// Only the scalar that ends the text of its line moves, even when
		// an earlier scalar on the line has the same text.
		"key with the text of its value": {
			input:        "a: a \nz: 1\n",
			offsets:      []int{1, 2, 4, 7, 8, 10},
			columns:      []int{1, 2, 4, 1, 2, 4},
			indents:      []int{0, 0, 0, 0, 0, 0},
			stockOffsets: []int{1, 2, 5, 7, 8, 10},
			stockColumns: []int{1, 2, 5, 1, 2, 4},
			stockIndents: []int{0, 0, 0, 0, 0, 0},
		},
		"key with the text of its value at the end": {
			input:        "a: a \n",
			offsets:      []int{1, 2, 4},
			columns:      []int{1, 2, 4},
			indents:      []int{0, 0, 0},
			stockOffsets: []int{1, 2, 5},
			stockColumns: []int{1, 2, 5},
			stockIndents: []int{0, 0, 0},
		},
		"key with the text of its value before a space": {
			input:        "b : b \n",
			offsets:      []int{1, 3, 5},
			columns:      []int{1, 3, 5},
			indents:      []int{0, 0, 0},
			stockOffsets: []int{1, 3, 6},
			stockColumns: []int{1, 3, 6},
			stockIndents: []int{0, 0, 0},
		},
		"key with the text that ends its value": {
			input:        "a: b a \n",
			offsets:      []int{1, 2, 4},
			columns:      []int{1, 2, 4},
			indents:      []int{0, 0, 0},
			stockOffsets: []int{1, 2, 5},
			stockColumns: []int{1, 2, 5},
			stockIndents: []int{0, 0, 0},
		},
		"flow entries with the same text": {
			input:        "[a, a \n]\n",
			offsets:      []int{1, 2, 3, 5, 8},
			columns:      []int{1, 2, 3, 5, 1},
			indents:      []int{0, 0, 0, 0, 0},
			stockOffsets: []int{1, 2, 3, 6, 8},
			stockColumns: []int{1, 2, 3, 6, 1},
			stockIndents: []int{0, 0, 0, 0, 0},
		},
		"key with the text of its value in a sequence entry": {
			input:        "- a: a \n",
			offsets:      []int{1, 3, 4, 6},
			columns:      []int{1, 3, 4, 6},
			indents:      []int{0, 0, 0, 0},
			stockOffsets: []int{1, 3, 4, 7},
			stockColumns: []int{1, 3, 4, 7},
			stockIndents: []int{0, 0, 0, 0},
		},
		// A comment ends the line, so go-yaml does not move the scalar
		// before it. Go-yaml leaves the "#" out of the offsets after the
		// comment.
		"comment with the text of the scalar": {
			input:        "k: v # v \nz: 1\n",
			offsets:      []int{1, 2, 4, 6, 11, 12, 14},
			columns:      []int{1, 2, 4, 6, 1, 2, 4},
			indents:      []int{0, 0, 0, 0, 0, 0, 0},
			stockOffsets: []int{1, 2, 4, 6, 10, 11, 13},
			stockColumns: []int{1, 2, 4, 6, 1, 2, 4},
			stockIndents: []int{0, 0, 0, 0, 0, 0, 0},
		},
		// The text of a block scalar is not a plain scalar, also when a
		// comment follows its header.
		"literal scalar after a comment": {
			input:        "a: | # c\n  x \nb: 1\n",
			offsets:      []int{1, 2, 4, 6, 12, 15, 16, 18},
			columns:      []int{1, 2, 4, 6, 3, 1, 2, 4},
			indents:      []int{0, 0, 0, 0, 0, 0, 0, 0},
			stockOffsets: []int{1, 2, 4, 7, 14, 17, 18, 20},
			stockColumns: []int{1, 2, 4, 7, 3, 1, 2, 4},
			stockIndents: []int{0, 0, 0, 0, 0, 0, 0, 0},
		},
		"folded scalar after a comment": {
			input:        "- > # c\n  x  \n- b\n",
			offsets:      []int{1, 3, 5, 11, 15, 17},
			columns:      []int{1, 3, 5, 3, 1, 3},
			indents:      []int{0, 0, 0, 0, 0, 0},
			stockOffsets: []int{1, 3, 6, 13, 17, 19},
			stockColumns: []int{1, 3, 6, 3, 1, 3},
			stockIndents: []int{0, 0, 0, 0, 0, 0},
		},
		// The lexer places a scalar at the end of the input by its runes.
		"no line break": {
			input:        "k: a ",
			offsets:      []int{1, 2, 4},
			columns:      []int{1, 2, 4},
			indents:      []int{0, 0, 0},
			stockOffsets: []int{1, 2, 4},
			stockColumns: []int{1, 2, 4},
			stockIndents: []int{0, 0, 0},
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		for modeName, mode := range modes {
			t.Run(name+" "+modeName, func(t *testing.T) {
				t.Parallel()

				f, err := yamlparse.ParseBytes([]byte(tc.input), mode)
				require.NoError(t, err)
				assert.Equal(t, tc.offsets, tokenOffsets(f))
				assert.Equal(t, tc.columns, tokenColumns(f))
				assert.Equal(t, tc.indents, tokenIndents(f))

				f, err = parser.ParseBytes([]byte(tc.input), parser.Mode(mode))
				require.NoError(t, err)
				assert.Equal(t, tc.stockOffsets, tokenOffsets(f))
				assert.Equal(t, tc.stockColumns, tokenColumns(f))
				assert.Equal(t, tc.stockIndents, tokenIndents(f))

				f, err = yamlparse.Parse(yamlscan.Tokenize(tc.input), mode)
				require.NoError(t, err)
				assert.Equal(t, tc.offsets, tokenOffsets(f))
				assert.Equal(t, tc.columns, tokenColumns(f))
				assert.Equal(t, tc.indents, tokenIndents(f))
			})
		}
	}

	// The position of an error at such a scalar names the column of its
	// first rune. In the second input, the lexer counts the column of the
	// tab after d, so go-yaml names a column two too high.
	errs := map[string]struct {
		input       string
		want, stock string
	}{
		"space": {
			input: "a \nb: c\n",
			want:  "[1:1] ",
			stock: "[1:2] ",
		},
		"counted tab": {
			input: "a:\n  bbbb: c\nd\t \n",
			want:  "[3:1] ",
			stock: "[3:3] ",
		},
	}

	for name, tc := range errs {
		t.Run("error "+name, func(t *testing.T) {
			t.Parallel()

			_, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			require.Error(t, err)
			assert.True(t, strings.HasPrefix(err.Error(), tc.want), err.Error())

			_, err = yamlparse.Parse(yamlscan.Tokenize(tc.input), 0)
			require.Error(t, err)
			assert.True(t, strings.HasPrefix(err.Error(), tc.want), err.Error())

			_, err = parser.ParseBytes([]byte(tc.input), 0)
			require.Error(t, err)
			assert.True(t, strings.HasPrefix(err.Error(), tc.stock), err.Error())
		})
	}
}

func TestParse_TabBlankLineAboveKey(t *testing.T) {
	t.Parallel()

	// YAML reads a line of blanks as a blank line, also when it holds a
	// tab. The scanner of internal/yamlscan gives the blank lines above
	// the first key to the token of the key. Go-yaml's parser counts the
	// break of such a line as a break inside the key, and it refuses the
	// key. The copy trims the tab with the other blanks, in Parse and in
	// ParseBytes.
	tcs := map[string]struct {
		input string
		// The parsed input.
		want string
		// The error of the parse, when it refuses the input.
		err string
	}{
		"tab line": {
			input: "\t\na: 1\n",
			want:  "a: 1\n",
		},
		"tab line without a final line break": {
			input: "\t\na: 1",
			want:  "a: 1\n",
		},
		"tab and space line": {
			input: "\t \na: 1\n",
			want:  "a: 1\n",
		},
		"space and tab line": {
			input: " \t\na: 1\n",
			want:  "a: 1\n",
		},
		"two tab lines": {
			input: "\t\n\t\na: 1\n",
			want:  "a: 1\n",
		},
		"empty line above a tab line": {
			input: "\n\t\na: 1\n",
			want:  "a: 1\n",
		},
		"tab line with CRLF": {
			input: "\t\r\na: 1\r\n",
			want:  "a: 1\n",
		},
		"single-quoted key": {
			input: "\t\n'a': 1\n",
			want:  "'a': 1\n",
		},
		"double-quoted key": {
			input: "\t\n\"a\": 1\n",
			want:  "\"a\": 1\n",
		},
		"key above its colon": {
			input: "\t\na\n: 1\n",
			err:   "[2:1] unexpected key name",
		},
		"quoted key on two lines": {
			input: "\t\n'a\n b': 1\n",
			err:   "[2:1] unexpected key name",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for _, mode := range []yamlparse.Mode{0, yamlparse.ParseComments} {
				f, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), mode)
				lexed, lexErr := yamlparse.ParseBytes([]byte(tc.input), mode)

				if tc.err != "" {
					require.ErrorContains(t, err, tc.err)
					require.ErrorContains(t, lexErr, tc.err)

					continue
				}

				require.NoError(t, err)
				assert.Equal(t, tc.want, f.String())

				require.NoError(t, lexErr)
				assert.Equal(t, tc.want, lexed.String())

				_, err = parser.Parse(yamlscan.Tokenize(tc.input), parser.Mode(mode))
				require.ErrorContains(t, err, "unexpected key name")
			}
		})
	}
}

func TestParse_TabBlankLineInErrorSnippet(t *testing.T) {
	t.Parallel()

	// The scanner of internal/yamlscan gives the blank lines above the
	// first text of the input to the token of that text. Go-yaml's snippet
	// of an error trims spaces and line breaks from the front of that
	// token, but not a tab. So it shows a tab line with the number of the
	// line of the token, and it numbers each later line one too high. The
	// snippet of Parse shows the lines as the snippet of ParseBytes does.
	tcs := map[string]struct {
		input string
		mode  yamlparse.Mode
		// The text of the error.
		want string
		// Go-yaml's parser reads the input without an error.
		goYAMLParses bool
	}{
		"key above its colon": {
			input: "\t\na\n: 1\n",
			want: "[2:1] unexpected key name\n" +
				">  2 | a\n       ^\n   3 | : 1\n   4 | ",
		},
		"line of a space, a tab, and a space": {
			input: " \t \na\n: 1\n",
			want: "[2:1] unexpected key name\n" +
				">  2 | a\n       ^\n   3 | : 1\n   4 | ",
		},
		"two tab lines": {
			input: "\t\n\t\na\n: 1\n",
			want: "[3:1] unexpected key name\n" +
				">  3 | a\n       ^\n   4 | : 1\n   5 | ",
		},
		"tab line with CRLF": {
			input: "\t\r\na\r\n: 1\r\n",
			want: "[2:1] unexpected key name\n" +
				">  2 | a\n       ^\n   3 | : 1\r\n   4 | ",
		},
		"repeated key": {
			input: "\t\na: 1\na: 2\n",
			want: "[3:1] mapping key \"a\" already defined at [2:1]\n" +
				"   2 | a: 1\n>  3 | a: 2\n       ^\n",
		},
		"comment line": {
			input: "\t\n# c\na\n: 1\n",
			want: "[3:1] unexpected key name\n" +
				"   2 | # c\n>  3 | a\n       ^\n   4 | : 1\n   5 | ",
		},
		"implicit null off the chain": {
			input: "\t\n---\n|\n---\n?\n  x\n---\n&a: b\nc: 1\n",
			want: "[8:1] unexpected key name\n" +
				"   5 | ?\n   6 |   x\n   7 | ---\n>  8 | &a: b\n   9 | c\n       ^\n   9 | : 1\n  10 | ",
			goYAMLParses: true,
		},
		"implicit null off the chain near the tab line": {
			input: "\t\n?\n  x\n---\n&a: b\nc: 1\n",
			want: "[5:1] unexpected key name\n" +
				"   2 | ?\n   3 |   x\n   4 | ---\n>  5 | &a: b\n   6 | c\n       ^\n   6 | : 1\n   7 | ",
			goYAMLParses: true,
		},
		"comment line with comments": {
			input: "\t\n# c\na\n: 1\n",
			mode:  yamlparse.ParseComments,
			want: "[3:1] unexpected key name\n" +
				"   2 | # c\n>  3 | a\n       ^\n   4 | : 1\n   5 | ",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tks := yamlscan.Tokenize(tc.input)

			_, err := yamlparse.Parse(tks, tc.mode)
			require.Error(t, err)
			assert.Equal(t, tc.want, err.Error())

			// The tokens of the caller keep their Origins.
			var origins strings.Builder

			for _, tk := range tks {
				origins.WriteString(tk.Origin)
			}

			assert.Equal(t, tc.input, origins.String())

			_, err = parser.Parse(yamlscan.Tokenize(tc.input), parser.Mode(tc.mode))
			if tc.goYAMLParses {
				require.NoError(t, err)

				return
			}

			require.Error(t, err)
			assert.NotEqual(t, tc.want, err.Error())
		})
	}
}

func TestParseBytes_ScannerTokens(t *testing.T) {
	t.Parallel()

	// ParseBytes reads the tokens of the scanner of internal/yamlscan, as
	// tokens.ForParser prepares them. So it gives the values, the
	// positions, and the errors that Parse gives for those tokens, where
	// go-yaml's lexer reads the input otherwise.
	tcs := map[string]string{
		"tab blank line above a key":                      "\t\na: 1\n",
		"tab blank line above a sequence":                 "\t\n- 1\n",
		"tab line in a block scalar of blanks":            "a: |\n\t\n---\nb: 1\n",
		"compact mapping of two pairs in an explicit key": "? !t\n  [a]: b\n  c: d\n: e\n",
		"comment after a tab after a flow sequence":       "k:\t[a]\t# c\n",
		"tab after an alias in a flow sequence":           "k: [a, *x\t]\n",
		"tab after the star of an alias":                  "k: &x [a]\nj: [*\tx]\n",
		"tab before a dash":                               "a:\n\t- b\n",
		"tab before a colon":                              "a:\n\t: b\n",
		"key after a dash and a tab":                      "-\ta: b\n  c\n",
		"explicit key after a dash and a tab":             "-\t? a\n",
		"explicit keys after a colon and a tab":           "v:\n  ? x\n  :\t? a\n   ? b\n",
		"tab line below a tag":                            "a: !t\n\t",
		"block scalar at the root":                        ">\n1",
		"document marker in a block scalar":               "--- |\n---\n?\n  x\n",
		"implicit key in the value of a flow pair":        "[? a: b:]\n",
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, input := range tcs {
		for modeName, mode := range modes {
			t.Run(name+" "+modeName, func(t *testing.T) {
				t.Parallel()

				want := parseOf(func(src string) (*ast.File, error) {
					return yamlparse.Parse(parserTokens(src), mode)
				}, input)
				got := parseOf(func(src string) (*ast.File, error) {
					return yamlparse.ParseBytes([]byte(src), mode)
				}, input)

				assert.Equal(t, summarize(want), summarize(got))

				// The summaries leave out the positions of the tokens.
				same := reflect.DeepEqual(want, got) //nolint:govet // The tokens of the parses must match.
				assert.True(t, same, "the parses differ")
			})
		}
	}
}

func TestParseBytes_BlankInput(t *testing.T) {
	t.Parallel()

	// The scanner of internal/yamlscan gives a text of blanks and line
	// breaks alone one placeholder token, where go-yaml's lexer gives
	// none. ParseBytes drops that token, so the document does not hold a
	// value, as in go-yaml.
	tcs := map[string]string{
		"empty":                   "",
		"line break":              "\n",
		"spaces and a line break": "  \n",
		"tab and a line break":    "\t\n",
		"CRLF":                    "\r\n",
		"blank lines":             "\n \n\t\n",
	}

	for name, input := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := yamlparse.ParseBytes([]byte(input), yamlparse.ParseComments)
			require.NoError(t, err)
			require.Len(t, f.Docs, 1)
			assert.Nil(t, f.Docs[0].Body)

			want, err := parser.ParseBytes([]byte(input), parser.ParseComments)
			require.NoError(t, err)
			assert.Equal(t, want.String(), f.String())
		})
	}
}

func TestParseBytes_SourceErrorPlace(t *testing.T) {
	t.Parallel()

	// ParseBytes refuses a tab in the indent of a block scalar at the
	// place where the parse of a Source refuses it. An invalid token of
	// whitespace alone stands where the scanner puts it.
	tcs := map[string]struct {
		input string
		want  string
	}{
		"tab lines of content":            {input: "\na: |\n\tb\n\tc\n", want: "3:2"},
		"tab line above an empty line":    {input: "a: |\n\t\n\n", want: "3:1"},
		"tab line above a document":       {input: "a: |\n\t\n---\nb: 1\n", want: "3:1"},
		"tab that ends the input":         {input: "a: |\n\t", want: "2:2"},
		"tab line that ends the input":    {input: "a: >\n\t\n", want: "2:2"},
		"tab line below a line of a text": {input: "a: |\n  x\n\t\n", want: "2:3"},
		"tab lines of a block scalar in a second document after an explicit key": {
			input: "? |\n---\na: |\n\tb\n\tc\n",
			want:  "4:2",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			require.ErrorContains(t, err, "found a tab character where an indentation space is expected")

			var syntax *yaml.SyntaxError

			require.ErrorAs(t, err, &syntax)
			assert.Equal(t, tc.want, fmt.Sprintf("%d:%d", syntax.Token.Position.Line, syntax.Token.Position.Column))

			_, err = niceyaml.NewSourceFromString(tc.input).File()
			require.ErrorContains(t, err, tc.want+": found a tab character")
		})
	}
}

func TestParseBytes_LineCommentOfAnchorAboveNode(t *testing.T) {
	t.Parallel()

	// With comments, an anchor whose node starts on a later line takes the
	// comment on its own line when the node prints on that line. The name
	// of the anchor does not take that comment. Go-yaml writes the comment
	// of the name right after the name and then the node on the same line.
	// So a comment of the name takes in the node, as in "a: &x # l 1".
	// Go-yaml does not write the comment of the anchor, so the tree prints
	// the node after the anchor and leaves the comment out. A block
	// collection, a node without text, and the node of an anchor in a flow
	// collection keep the comment on the name.
	tcs := map[string]struct {
		input string
		want  string
		// The nodes that hold a comment, as commentedNodes lists them.
		comments []string
	}{
		"scalar value": {
			input:    "a: &x # l\n  1\n",
			want:     "a: &x 1\n",
			comments: []string{"Anchor &: # l"},
		},
		"scalar of a sequence item": {
			input:    "- &x # l\n  1\n",
			want:     "- &x 1\n",
			comments: []string{"Anchor &: # l"},
		},
		"root scalar": {
			input:    "&x # l\n1\n",
			want:     "&x 1\n",
			comments: []string{"Anchor &: # l"},
		},
		"literal scalar": {
			input:    "a: &x # l\n  |\n  x\n",
			want:     "a: &x |\n  x\n",
			comments: []string{"Anchor &: # l"},
		},
		"flow sequence": {
			input:    "a: &x # l\n  [1]\n",
			want:     "a: &x [1]\n",
			comments: []string{"Anchor &: # l"},
		},
		"anchor after a tag": {
			input:    "a: !t &x # l\n  1\n",
			want:     "a: !t &x 1\n",
			comments: []string{"Anchor &: # l"},
		},
		"anchor after a core tag": {
			input:    "a: !!str &x # l\n  1\n",
			want:     "a: !!str &x 1\n",
			comments: []string{"Anchor &: # l"},
		},
		"anchor after a collection tag": {
			input:    "a: !!map &x # l\n  {b: 1}\n",
			want:     "a: !!map &x {b: 1}\n",
			comments: []string{"Anchor &: # l"},
		},
		"tag above a block mapping": {
			input:    "a: &x # l\n  !t\n  b: 1\n",
			want:     "a: &x !t\n  b: 1\n",
			comments: []string{"Anchor &: # l"},
		},
		"comment line above the anchor": {
			input:    "a:\n  # h\n  &x # l\n  1\n",
			want:     "a: &x 1\n",
			comments: []string{"Anchor &: # h\n# l"},
		},
		"block mapping": {
			input:    "a: &x # l\n  b: 1\n",
			want:     "a: &x # l\n  b: 1\n",
			comments: []string{"String x: # l"},
		},
		"block sequence": {
			input:    "a: &x # l\n  - 1\n",
			want:     "a: &x # l\n  - 1\n",
			comments: []string{"String x: # l"},
		},
		"anchor without a node": {
			input:    "a: &x # l\nb: 1\n",
			want:     "a: &x # l\nb: 1\n",
			comments: []string{"String x: # l"},
		},
		"flow sequence item": {
			input:    "a: [&x # l\n  1]\n",
			want:     "a: [&x # l 1]\n",
			comments: []string{"String x: # l"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := yamlparse.ParseBytes([]byte(tc.input), yamlparse.ParseComments)
			require.NoError(t, err)
			assert.Equal(t, tc.want, f.String())
			assert.Equal(t, tc.comments, commentedNodes(f))
		})
	}
}

func TestParse_InsertedTokenInErrorSnippet(t *testing.T) {
	t.Parallel()

	// The parser inserts some tokens without a Prev, such as the null of
	// an empty node or the value of a tag without content, as in "!!null".
	// The token before the inserted token keeps its Next to the token
	// after it. The snippet of an error walks back from the token of the
	// error through the Prev links, so it can stop at the inserted token.
	// The snippet then shows the text of that token, such as " null", in
	// the place of the lines of the input before it. It also numbers each
	// later line from the line of the inserted token.
	//
	// For an error at the null of an empty key, such a snippet shows
	// " null: b". The parser also appends the null of an empty value at
	// the end of the tokens at times, as for a flow collection without its
	// closing bracket. The snippet can then show " null" on a line below
	// the input. The snippet of the copy shows the lines of the input
	// around each inserted token.
	tcs := map[string]struct {
		input string
		// The text of the error.
		want string
	}{
		"repeated explicit key in a flow mapping": {
			input: "{\n  ? foo :,\n  ? foo : bar,\n}\n",
			want: "[3:3] mapping key \"foo\" already defined at [2:3]\n" +
				"   1 | {\n   2 |   ? foo :,\n>  3 |   ? foo : bar,\n         ^\n   4 | }\n   5 | ",
		},
		"empty key after a flow entry": {
			input: "{a: 1,\n  : \"bar\": c}\n",
			want: "[2:5] a value of a flow mapping cannot hold an implicit key\n" +
				"   1 | {a: 1,\n>  2 |   : \"bar\": c}\n           ^\n",
		},
		"empty key on each line": {
			input: "{a: 1,\n  : \"bar\": c,\n  : d}\n",
			want: "[2:5] a value of a flow mapping cannot hold an implicit key\n" +
				"   1 | {a: 1,\n>  2 |   : \"bar\": c,\n           ^\n   3 |   : d}\n   4 | ",
		},
		"empty key without a value": {
			input: "{\n  :\n  \"b\": c}\n",
			want: "[3:3] a value of a flow mapping cannot hold an implicit key\n" +
				"   1 | {\n   2 |   :\n>  3 |   \"b\": c}\n         ^\n",
		},
		"empty key below an empty line": {
			input: "{a: 1,\n\n   : \"bar\": c}\n",
			want: "[3:6] a value of a flow mapping cannot hold an implicit key\n" +
				"   1 | {a: 1,\n   2 | \n>  3 |    : \"bar\": c}\n            ^\n",
		},
		"empty key below a comment": {
			input: "{a: 1, # c\n  : \"bar\": c}\n",
			want: "[2:5] a value of a flow mapping cannot hold an implicit key\n" +
				"   1 | {a: 1, # c\n>  2 |   : \"bar\": c}\n           ^\n",
		},
		"empty key before a CRLF": {
			input: "{a: 1,\r\n  : \"bar\": c}\r\n",
			want: "[2:5] a value of a flow mapping cannot hold an implicit key\n" +
				"   1 | {a: 1,\r\n>  2 |   : \"bar\": c}\n           ^\n",
		},
		"empty key below a comment before a CRLF": {
			input: "k: # c\r\n  : v\r\n  w\r\n",
			want: "[3:3] non-map value is specified\n" +
				"   1 | k: # c\r\n   2 |   : v\r\n>  3 |   w\n         ^\n",
		},
		"key that repeats a key with an empty value": {
			input: "a: \n? a\n  : |\n x\n",
			want: "[2:1] mapping key \"a\" already defined at [1:1]\n" +
				"   1 | a: \n>  2 | ? a\n       ^\n   3 |   : |\n   4 |  x\n   5 | ",
		},
		"explicit key after a key with an empty value": {
			input: "k:\n  a:\n  ? b\n  : |\n x\n",
			want: "[5:2] value is not allowed in this context\n" +
				"   2 |   a:\n   3 |   ? b\n   4 |   : |\n>  5 |  x\n        ^\n",
		},
		"repeated empty key": {
			input: "x:\n  : a\n  : b\n",
			want: "[3:3] mapping key \"null\" already defined at [2:3]\n" +
				"   1 | x:\n   2 |   : a\n>  3 |   : b\n         ^\n",
		},
		"repeated empty key at the start of the document": {
			input: ": a\n: b\n",
			want: "[2:1] mapping key \"null\" already defined at [1:1]\n" +
				"   1 | : a\n>  2 | : b\n       ^\n",
		},
		"repeated empty explicit key": {
			input: "x:\n  ?\n  : a\n  ?\n  : b\n",
			want: "[4:3] mapping key \"null\" already defined at [2:3]\n" +
				"   1 | x:\n   2 |   ?\n   3 |   : a\n>  4 |   ?\n         ^\n   5 |   : b\n   6 | ",
		},
		"plain key before a comment": {
			input: "- a: # c\n  b\n",
			want: "[2:3] non-map value is specified\n" +
				"   1 | - a: # c\n>  2 |   b\n         ^\n",
		},
		"flow sequence key before a comment": {
			input: "- [a]: # c\n  b\n",
			want: "[2:3] non-map value is specified\n" +
				"   1 | - [a]: # c\n>  2 |   b\n         ^\n",
		},
		"flow mapping key before a comment": {
			input: "- {a: 1}: # c\n  b\n",
			want: "[2:3] non-map value is specified\n" +
				"   1 | - {a: 1}: # c\n>  2 |   b\n         ^\n",
		},
		"flow sequence key": {
			input: "- [a]:\n  b\n",
			want: "[2:3] non-map value is specified\n" +
				"   1 | - [a]:\n>  2 |   b\n         ^\n",
		},
		"sequence below a key with an empty value": {
			input: "v:\n- A\n- 1\n- B:\n - 2\n - 3\n",
			want: "[5:2] value is not allowed in this context\n" +
				"   2 | - A\n   3 | - 1\n   4 | - B:\n>  5 |  - 2\n        ^\n   6 |  - 3\n   7 | ",
		},
		"unclosed flow sequence after an empty value": {
			input: "[a: \n",
			want: "[1:1] sequence end token ']' not found\n" +
				">  1 | [a: \n       ^\n",
		},
		"unclosed flow sequence after an empty key and value": {
			input: "[: \n",
			want: "[1:1] sequence end token ']' not found\n" +
				">  1 | [: \n       ^\n",
		},
		"unclosed flow mapping after an empty key and value": {
			input: "{: \n",
			want: "[1:1] could not find flow mapping end token '}'\n" +
				">  1 | {: \n       ^\n",
		},
		"unclosed flow sequence after an empty value before a comment": {
			input: "[a: # c\n",
			want: "[1:1] sequence end token ']' not found\n" +
				">  1 | [a: # c\n       ^\n",
		},
		"unclosed flow sequence after an empty value before a document": {
			input: "[a: \n---\nb\n",
			want: "[1:1] sequence end token ']' not found\n" +
				">  1 | [a: \n       ^\n   2 | ---\n   3 | b\n   4 | ",
		},
		"repeated empty key in a sequence": {
			input: "a:\n  - b: \n  - b: \n    b: 1\n",
			want: "[4:5] mapping key \"b\" already defined at [3:5]\n" +
				"   1 | a:\n   2 |   - b: \n   3 |   - b: \n>  4 |     b: 1\n           ^\n",
		},
		"null tag before a colon": {
			input: "!!null\n: 1\n",
			want: "[2:1] value is not allowed in this context\n" +
				"   1 | !!null\n>  2 | : 1\n       ^\n",
		},
		"null tag in a sequence before a colon": {
			input: "- !!null\n  : 1\n",
			want: "[2:3] value is not allowed in this context\n" +
				"   1 | - !!null\n>  2 |   : 1\n         ^\n",
		},
		"str tag before a colon": {
			input: "a:\n  !!str\n : b\n",
			want: "[3:2] value is not allowed in this context\n" +
				"   1 | a:\n   2 |   !!str\n>  3 |  : b\n        ^\n",
		},
		"repeated null tag key": {
			input: "x:\n  !!null : a\n  !!null : b\n",
			want: "[3:3] mapping key \"null\" already defined at [2:3]\n" +
				"   1 | x:\n   2 |   !!null : a\n>  3 |   !!null : b\n         ^\n",
		},
		"unclosed nested flow sequence after an empty value": {
			input: "a:\n  - [b: \n",
			want: "[2:5] sequence end token ']' not found\n" +
				"   1 | a:\n>  2 |   - [b: \n           ^\n",
		},
		"empty explicit key before a document": {
			input: "?\n---\n  - b:\n*x: 1\n",
			want: "[4:1] value is not allowed in this context\n" +
				"   1 | ?\n   2 | ---\n   3 |   - b:\n>  4 | *x: 1\n       ^\n",
		},
		"empty explicit key and sequence entry before a document": {
			input: "?\n- \n---\n}\n  b: 2\n",
			want: "[4:1] unexpected key name\n" +
				"   1 | ?\n   2 | - \n   3 | ---\n>  4 | }\n   5 |   b: 2\n       ^\n",
		},
		"empty explicit key and sequence entry before an anchor": {
			input: "?\n-\n---\n&a: b\n  : b\n",
			want: "[5:3] value is not allowed in this context\n" +
				"   2 | -\n   3 | ---\n   4 | &a: b\n>  5 |   : b\n         ^\n",
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		for modeName, mode := range modes {
			t.Run(name+" "+modeName, func(t *testing.T) {
				t.Parallel()

				_, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), mode)
				require.Error(t, err)
				assert.Equal(t, tc.want, err.Error())

				_, err = yamlparse.ParseBytes([]byte(tc.input), mode)
				require.Error(t, err)
				assert.Equal(t, tc.want, err.Error())

				// Go-yaml reads "- a: # c\n  b" without an error.
				_, err = parser.Parse(yamlscan.Tokenize(tc.input), parser.Mode(mode))
				if err != nil {
					assert.NotEqual(t, tc.want, err.Error())
				}
			})
		}
	}
}

func TestParse_InsertedTokenInErrorSnippetOfRun(t *testing.T) {
	t.Parallel()

	// The package internal/docparse parses each run of documents of a
	// stream as a part of the tokens of the stream, one run after another.
	// The tokens around a run are not tokens that the parser inserts. So
	// when an error falls in one run, its snippet holds the lines of the
	// runs around it. The parse of a run keeps the links between
	// neighboring tokens of the stream. The parser inserts a null into a
	// run that holds an empty key or value, as for "a:". A link to that
	// null makes the snippet of an error in another run stop there, show
	// " null", and leave out lines of the input.
	tcs := map[string]struct {
		// The text of each run, in the order of the stream. Each run
		// starts on a new line.
		runs []string
		// The text of the error of the one run that does not parse.
		want string
	}{
		"unclosed flow sequence before a document": {
			runs: []string{"a: [\n", "---\nb: 1\nc: 2\n"},
			want: "[1:4] sequence end token ']' not found\n" +
				">  1 | a: [\n          ^\n   2 | ---\n   3 | b: 1\n   4 | c: 2\n   5 | ",
		},
		"bad indent before a document": {
			runs: []string{"a: 1\n  b: 2\n", "---\nc: 3\n"},
			want: "[1:4] mapping value is not allowed in this context\n" +
				">  1 | a: 1\n   2 |   b: 2\n          ^\n   3 | ---\n   4 | c: 3\n   5 | ",
		},
		"unclosed flow sequence after a document": {
			runs: []string{"a\n", "---\nb: [\n"},
			want: "[3:4] sequence end token ']' not found\n" +
				"   1 | a\n   2 | ---\n>  3 | b: [\n          ^\n",
		},
		"empty value before a document": {
			runs: []string{"a:\n", "---\nb: [\n"},
			want: "[3:4] sequence end token ']' not found\n" +
				"   1 | a:\n   2 | ---\n>  3 | b: [\n          ^\n",
		},
		"empty value in a sequence before a document": {
			runs: []string{"- a:\n", "---\nb: c: d\n"},
			want: "[3:4] mapping value is not allowed in this context\n" +
				"   1 | - a:\n   2 | ---\n>  3 | b: c: d\n          ^\n",
		},
		"empty value before a document end": {
			runs: []string{"a:\n...\n", "b: [\n"},
			want: "[3:4] sequence end token ']' not found\n" +
				"   1 | a:\n   2 | ...\n>  3 | b: [\n          ^\n",
		},
		"empty value before a comment": {
			runs: []string{"a:\n# c\n", "---\nb: [\n"},
			want: "[4:4] sequence end token ']' not found\n" +
				"   1 | a:\n   2 | # c\n   3 | ---\n>  4 | b: [\n          ^\n",
		},
		"empty value before another key": {
			runs: []string{"a:\nb: 1\n", "---\nc: [\n"},
			want: "[4:4] sequence end token ']' not found\n" +
				"   1 | a:\n   2 | b: 1\n   3 | ---\n>  4 | c: [\n          ^\n",
		},
		"empty value at the end of the stream": {
			runs: []string{"a: [\n", "---\nb:\n"},
			want: "[1:4] sequence end token ']' not found\n" +
				">  1 | a: [\n          ^\n   2 | ---\n   3 | b:\n   4 | ",
		},
		"empty key between documents": {
			runs: []string{"a: 1\n", "---\n: b\n", "---\nc: [\n"},
			want: "[5:4] sequence end token ']' not found\n" +
				"   2 | ---\n   3 | : b\n   4 | ---\n>  5 | c: [\n          ^\n",
		},
		"empty key after a document end": {
			runs: []string{"a: 1\n...\n", ": b\n", "---\nc: [\n"},
			want: "[5:4] sequence end token ']' not found\n" +
				"   2 | ...\n   3 | : b\n   4 | ---\n>  5 | c: [\n          ^\n",
		},
		"empty key at the start of the stream": {
			runs: []string{": a\n", "---\nb: [\n"},
			want: "[3:4] sequence end token ']' not found\n" +
				"   1 | : a\n   2 | ---\n>  3 | b: [\n          ^\n",
		},
		"empty explicit key at the start of the stream": {
			runs: []string{"? \n", "---\nb: [\n"},
			want: "[3:4] sequence end token ']' not found\n" +
				"   1 | ? \n   2 | ---\n>  3 | b: [\n          ^\n",
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		for modeName, mode := range modes {
			t.Run(name+" "+modeName, func(t *testing.T) {
				t.Parallel()

				tks := yamlscan.Tokenize(strings.Join(tc.runs, ""))

				// Each run starts at the first token on a line below the
				// lines of the runs before it.
				var cuts []int

				lines := 0
				for _, run := range tc.runs[:len(tc.runs)-1] {
					lines += strings.Count(run, "\n")
					cut := slices.IndexFunc(tks, func(tk *token.Token) bool {
						return tk.Position.Line > lines
					})
					require.Positive(t, cut)

					cuts = append(cuts, cut)
				}

				var errs []error

				start := 0
				for _, end := range append(cuts, len(tks)) {
					_, err := yamlparse.Parse(tks[start:end], mode)
					if err != nil {
						errs = append(errs, err)
					}

					start = end
				}

				require.Len(t, errs, 1)
				assert.Equal(t, tc.want, errs[0].Error())

				for _, cut := range cuts {
					assert.Same(t, tks[cut], tks[cut-1].Next)
					assert.Same(t, tks[cut-1], tks[cut].Prev)
				}
			})
		}
	}
}

// reading is a case of [assertReadings].
type reading struct {
	input string
	// The text of the file in the parse without comments, when the input
	// parses.
	want string
	// The nodes that hold a comment in the parse with comments, as
	// commentedNodes lists them, when the case checks them.
	comments []string
	// The message and the position of the refusal, as "msg L:C".
	err string
}

// assertReadings parses the input of each case of tcs from its bytes and
// from the tokens of the scanner, with comments and without them. Each
// parse finds the nodes of the parse of the tokens without comments, or
// the refusal of the case.
func assertReadings(t *testing.T, tcs map[string]reading) {
	t.Helper()

	parses := map[string]func(src string, m yamlparse.Mode) (*ast.File, error){
		"bytes": func(src string, m yamlparse.Mode) (*ast.File, error) {
			return yamlparse.ParseBytes([]byte(src), m)
		},
		"tokens": func(src string, m yamlparse.Mode) (*ast.File, error) {
			return yamlparse.Parse(yamlscan.Tokenize(src), m)
		},
	}

	modes := map[string]yamlparse.Mode{
		"without comments": 0,
		"with comments":    yamlparse.ParseComments,
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for parse, fn := range parses {
				for mode, m := range modes {
					msg := mode + " from " + parse

					f, err := fn(tc.input, m)
					if tc.err != "" {
						var syntaxErr *yaml.SyntaxError

						require.ErrorAs(t, err, &syntaxErr, msg)

						pos := syntaxErr.Token.Position
						assert.Equal(t, tc.err, fmt.Sprintf("%s %d:%d", syntaxErr.Message, pos.Line, pos.Column), msg)

						continue
					}

					require.NoError(t, err, msg)

					plain, err := yamlparse.Parse(yamlscan.Tokenize(tc.input), 0)
					require.NoError(t, err, msg)
					assert.Equal(t, nodesOf(plain), nodesOf(f), msg)

					if m == 0 {
						assert.Equal(t, tc.want, f.String(), msg)
					} else if tc.comments != nil {
						assert.Equal(t, tc.comments, commentedNodes(f), msg)
					}
				}
			}
		})
	}
}

func TestParse_MergeTagAboveScalarRefused(t *testing.T) {
	t.Parallel()

	// A merge tag takes a "<<" on a later line, as another tag takes a
	// scalar there. Any other scalar gets the refusal it gets on the line
	// of the tag.
	assertReadings(t, map[string]reading{
		"scalar on the line of the tag in a flow mapping": {
			input: "{? !!merge a : 1}\n",
			err:   "could not find merge key 1:12",
		},
		"scalar below the tag in a flow mapping": {
			input: "{? !!merge\n a : 1}\n",
			err:   "could not find merge key 2:2",
		},
		"scalar below the tag in a block mapping": {
			input: "? !!merge\n  a\n: 1\n",
			err:   "could not find merge key 2:3",
		},
	})
}

func TestParse_FlowCollectionKeyBelowExplicitKeyIndicator(t *testing.T) {
	t.Parallel()

	// In a block mapping, the flow collection of an explicit key can start
	// on a line below the "?". Comment lines can stand between them. The
	// parse with comments gives those lines to the collection as its head
	// comment, or to the first pair of a flow mapping.
	assertReadings(t, map[string]reading{
		"sequence": {
			input:    "? \n# c\n  [a]\n: b\n",
			want:     "? [a]: b\n",
			comments: []string{"Sequence [: # c"},
		},
		"mapping": {
			input:    "? \n# c\n  {a: b}\n: c\n",
			want:     "? {a: b}: c\n",
			comments: []string{"MappingValue :: # c"},
		},
		"sequence below an indicator before a line break": {
			input: "?\n  [a]\n",
			want:  "? [a]:\n",
		},
		"sequence on the line of a document header": {
			input: "--- ? [b]\n",
			err:   "value cannot be placed after document separator 1:5",
		},
	})
}

func TestParseBytes_ScannerReadings(t *testing.T) {
	t.Parallel()

	// ParseBytes reads the tokens of the scanner of internal/yamlscan. So
	// it reads some texts that go-yaml's lexer refuses, and it refuses
	// some texts that the lexer reads, as YAML reads them. It places an
	// error at a fault inside a token at the start of that token.
	assertReadings(t, map[string]reading{
		"colon right after a quoted key of a flow sequence": {
			input: "[ \"a\":b ]\n",
			want:  "[  \"a\": b]\n",
		},
		"comment without a blank before it": {
			input: "[a]#c\n",
			err:   "a comment must follow white space 1:4",
		},
		"plain dash before a flow indicator": {
			input: "[-]\n",
			err:   "a plain scalar cannot start with a \"-\" before a flow indicator 1:2",
		},
		"dash after a tag on its line": {
			// YAML puts a line break between the properties of a block
			// sequence and its first "-". Go-yaml reads {k: [1]}.
			input: "k: !t - 1\n",
			err:   "sequence entries are not allowed after tag on the same line 1:7",
		},
		"unknown escape in a quoted scalar": {
			// Go-yaml's lexer places the error at the "\".
			input: "a: \"\\q\"\n",
			err:   "found unknown escape character 'q' 1:4",
		},
	})
}

func TestParse_TagDirectiveCoreHandleRefused(t *testing.T) {
	t.Parallel()

	// A tag whose %TAG handle maps to the prefix of the YAML core schema
	// takes the parse rules of the tag that it names.
	assertReadings(t, map[string]reading{
		"scalar under a mapping tag": {
			input: "%TAG !e! tag:yaml.org,2002:\n---\na: !e!map b\n",
			err:   "could not find map 3:11",
		},
	})
}

func TestParse_ConvertingTagWithoutContent(t *testing.T) {
	t.Parallel()

	// A converting tag without content holds a null, because YAML gives
	// the tag empty content and the tag does not convert it. So a decode
	// refuses the null, as it refuses "- !!int\n- 1". Go-yaml gives such a
	// tag the default value of its type, such as 0 or false.
	tcs := map[string]struct {
		input string
		// The tag that holds the null.
		tag string
	}{
		"integer tag in a flow sequence": {
			input: "[!!int , 1]\n",
			tag:   "!!int",
		},
		"bool tag in a flow mapping": {
			input: "{a: !!bool }\n",
			tag:   "!!bool",
		},
		"integer tag of a key": {
			input: "!!int : a\n",
			tag:   "!!int",
		},
		"float tag in a flow sequence": {
			input: "[!!float ]\n",
			tag:   "!!float",
		},
		"integer tag in a block sequence": {
			input: "- !!int\n- 1\n",
			tag:   "!!int",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := yamlparse.ParseBytes([]byte(tc.input), 0)
			require.NoError(t, err)
			require.Len(t, f.Docs, 1)

			tags := ast.Filter(ast.TagType, f.Docs[0].Body)
			require.Len(t, tags, 1)

			tag, ok := tags[0].(*ast.TagNode)
			require.True(t, ok)
			assert.Equal(t, tc.tag, tag.Start.Value)
			assert.IsType(t, &ast.NullNode{}, tag.Value)

			var v any

			err = niceyaml.NewSourceFromString(tc.input).DecodeInto(t.Context(), &v)
			require.Error(t, err)
		})
	}
}
