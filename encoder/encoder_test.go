package encoder_test

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/goccy/go-yaml/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/encoder"
	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/internal/yamlencode"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
)

// mustEncode returns what an encoder that takes opts writes for input. The
// test fails when the encoder returns an error.
func mustEncode(t *testing.T, input any, opts ...encoder.Option) string {
	t.Helper()

	var buf bytes.Buffer

	require.NoError(t, encoder.New(&buf, opts...).Encode(t.Context(), input))

	return buf.String()
}

// literalBlock is a string whose marshaler returns it as a literal block.
type literalBlock string

func (b literalBlock) MarshalYAML() ([]byte, error) {
	return []byte(literal(string(b))), nil
}

// taggedLiteralBlock is a string whose marshaler returns it as a literal
// block with a "!!str" tag.
type taggedLiteralBlock string

func (b taggedLiteralBlock) MarshalYAML() ([]byte, error) {
	return []byte("!!str " + literal(string(b))), nil
}

// anchoredLiteralBlock is a string whose marshaler returns it as a literal
// block with a "&k" anchor.
type anchoredLiteralBlock string

func (b anchoredLiteralBlock) MarshalYAML() ([]byte, error) {
	return []byte("&k " + literal(string(b))), nil
}

// taggedString is a string whose marshaler returns it as a plain scalar
// with a "!!str" tag.
type taggedString string

func (s taggedString) MarshalYAML() ([]byte, error) {
	return []byte("!!str " + string(s)), nil
}

// rawYAML is a string whose marshaler returns it unchanged as YAML.
type rawYAML string

func (r rawYAML) MarshalYAML() ([]byte, error) {
	return []byte(r), nil
}

// flowField holds a value under a key with the flow option in its yaml
// tag.
type flowField struct {
	K any `yaml:"k,flow"`
}

// goYAMLBody returns the body of the first document that go-yaml's parser
// reads from in with comments. Go-yaml's parser gives the comment after
// the ":" of a key with its value on the next line to the key.
func goYAMLBody(t *testing.T, in string) ast.Node {
	t.Helper()

	return goYAMLDocument(t, in).Body
}

// goYAMLDocument returns the first document that go-yaml's parser reads
// from in.
func goYAMLDocument(t *testing.T, in string) *ast.DocumentNode {
	t.Helper()

	f, err := parser.ParseBytes([]byte(in), parser.ParseComments)
	require.NoError(t, err)
	require.NotEmpty(t, f.Docs)

	return f.Docs[0]
}

// literal returns s as a literal block that strips the final line break.
func literal(s string) string {
	return "|-\n  " + strings.ReplaceAll(s, "\n", "\n  ") + "\n"
}

func TestEncoder_Encode_quoting(t *testing.T) {
	t.Parallel()

	flow := encoder.WithFlow(true)
	literalStyle := encoder.WithLiteralBlocks(true)
	emptyBinary := yamltest.FirstDocument(t, "x: !!binary\n").AST()
	explicitKey := yamltest.FirstDocument(t, "? a\n: c\n").AST()
	explicitMapKey := yamltest.FirstDocument(t, "? !!map\n: c\n").AST()
	aliasKey := yamltest.FirstDocument(t, "x: &a k\n*a : c\n").AST()
	aliasKeyMapping, ok := aliasKey.(*ast.MappingNode)
	require.True(t, ok)

	aliasExplicitKey := yamltest.FirstDocument(t, "x: &a k\n? *a\n: c\n").AST()
	aliasFlowKey := yamltest.FirstDocument(t, "x: &a k\ny: {*a : c}\n").AST()

	aliasKeyFile, err := niceyaml.NewSourceFromString("x: &a k\n*a : c\n").File()
	require.NoError(t, err)

	flowKeyFile, err := niceyaml.NewSourceFromString("? [a]\n: c\n").File()
	require.NoError(t, err)

	aliasEntries, ok := yamltest.FirstDocument(t, "y:\n  x: &a k\n  *a : c\n").AST().(*ast.MappingNode)
	require.True(t, ok)

	aliasKeyEntries, ok := yamltest.FirstDocument(t, "? {x: &a k, *a : c}\n: v\n").AST().(*ast.MappingNode)
	require.True(t, ok)

	literalEntries, ok := yamltest.FirstDocument(t, "a: |\n  x\n  y\n").AST().(*ast.MappingNode)
	require.True(t, ok)

	literal, ok := literalEntries.Values[0].Value.(*ast.LiteralNode)
	require.True(t, ok)

	keepEntries, ok := yamltest.FirstDocument(t, "k: |+\n  x\n\n\nz: s\n").AST().(*ast.MappingNode)
	require.True(t, ok)

	keepLiteral, ok := keepEntries.Values[0].Value.(*ast.LiteralNode)
	require.True(t, ok)

	keepParent, ok := yamltest.FirstDocument(t, "a:\n  b: |+\n    x\n\n\nc: s\n").AST().(*ast.MappingNode)
	require.True(t, ok)

	keepSequence, ok := yamltest.FirstDocument(t, "- - |+\n    x\n\n\n- k: 1\n").AST().(*ast.SequenceNode)
	require.True(t, ok)

	aliasFile, err := niceyaml.NewSourceFromString("a: &x 1\nb: *x\n").File()
	require.NoError(t, err)

	tcs := map[string]struct {
		input any
		// Holds the value want decodes to, when it differs from input.
		decoded any
		want    string
		opts    []encoder.Option
	}{
		"leading question mark": {
			input: map[string]string{"k": "? x"},
			want:  stringtest.LinesLF(`k: "? x"`),
		},
		"leading question mark key": {
			input: map[string]int{"? x": 1},
			want:  stringtest.LinesLF(`"? x": 1`),
		},
		"leading dash before NUL": {
			input: "-\x00x",
			want:  stringtest.LinesLF(`"-\x00x"`),
		},
		"leading tab": {
			input: map[string]string{"k": "\tx"},
			want:  stringtest.LinesLF(`k: "\tx"`),
		},
		"trailing tab": {
			input: map[string]string{"k": "x\t"},
			want:  stringtest.LinesLF(`k: "x\t"`),
		},
		"inner tab": {
			input: "x\tx",
			want:  stringtest.LinesLF(`"x\tx"`),
		},
		"colon before tab": {
			input: map[string]string{"k": "a:\tb"},
			want:  stringtest.LinesLF(`k: "a:\tb"`),
		},
		"infinity": {
			input: map[string]string{"k": ".inf"},
			want:  stringtest.LinesLF(`k: ".inf"`),
		},
		"negative infinity": {
			input: "-.inf",
			want:  stringtest.LinesLF(`"-.inf"`),
		},
		"not a number": {
			input: map[string]string{"k": ".nan"},
			want:  stringtest.LinesLF(`k: ".nan"`),
		},
		"not a number key": {
			input: map[string]int{".NaN": 1},
			want:  stringtest.LinesLF(`".NaN": 1`),
		},
		"document start marker": {
			input: "---",
			want:  stringtest.LinesLF(`"---"`),
		},
		"document end marker": {
			input: "...",
			want:  stringtest.LinesLF(`"..."`),
		},
		"document end marker with text": {
			input: "...x",
			want:  stringtest.LinesLF(`"...x"`),
		},
		"merge key": {
			input: map[string]int{"<<": 1},
			want:  stringtest.LinesLF(`"<<": 1`),
		},
		"key ending in merge key": {
			input: map[string]int{"x<<": 1},
			want:  stringtest.LinesLF(`"x<<": 1`),
		},
		"CRLF line break": {
			input: map[string]string{"k": "x\r\ny"},
			want:  stringtest.LinesLF(`k: "x\r\ny"`),
		},
		"CR line break": {
			input: "x\ry",
			want:  stringtest.LinesLF(`"x\ry"`),
		},
		"line break key": {
			input: map[string]int{"x\ny": 1},
			want:  stringtest.LinesLF(`"x\ny": 1`),
		},
		"line break alone": {
			input: "\n",
			want:  stringtest.LinesLF(`"\n"`),
		},
		"indented line after line break": {
			input: map[string]string{"k": "\n  y"},
			want:  stringtest.LinesLF(`k: "\n  y"`),
		},
		"space at end of last line": {
			input: map[string]string{"k": "x\ny "},
			opts:  []encoder.Option{literalStyle},
			want:  stringtest.LinesLF(`k: "x\ny "`),
		},
		"space before final line break at indent 1": {
			input: map[string]string{"k": "x \n"},
			opts:  []encoder.Option{encoder.WithIndent(1)},
			want:  stringtest.LinesLF(`k: "x \n"`),
		},
		"blank last line": {
			input: map[string]string{"k": "x\n \n"},
			want:  stringtest.LinesLF(`k: "x\n \n"`),
		},
		"line breaks alone before sequence entry": {
			input: []string{"\n\n", "z"},
			want:  stringtest.LinesLF(`- "\n\n"`, "- z"),
		},
		"line break in flow mapping": {
			input: map[string]string{"k": "x\ny"},
			opts:  []encoder.Option{flow},
			want:  stringtest.LinesLF(`{k: "x\ny"}`),
		},
		"flow indicator in flow mapping": {
			input: map[string]string{"k": "a[b"},
			opts:  []encoder.Option{flow},
			want:  stringtest.LinesLF(`{k: "a[b"}`),
		},
		"byte order mark": {
			input: "\ufeffx",
			want:  stringtest.LinesLF(`"\ufeffx"`),
		},
		"byte order mark key": {
			input: map[string]int{"\ufeffx": 1},
			want:  stringtest.LinesLF(`"\ufeffx": 1`),
		},
		"control character": {
			input: "a\x01b",
			want:  stringtest.LinesLF(`"a\x01b"`),
		},
		"control character key": {
			input: map[string]int{"a\x01b": 1},
			want:  stringtest.LinesLF(`"a\x01b": 1`),
		},
		"control character in flow sequence": {
			input: []string{"a\x01b"},
			opts:  []encoder.Option{flow},
			want:  stringtest.LinesLF(`["a\x01b"]`),
		},
		"control character with a line break": {
			input: map[string]string{"k": "a\x01\nb\n"},
			want:  stringtest.LinesLF(`k: "a\x01\nb\n"`),
		},
		"control characters of every escape": {
			input: []string{"\x00", "\a", "\x1b", "\x7f", "\u0080", "\u009f", "\ufffe", "\uffff"},
			want: stringtest.LinesLF(
				`- "\x00"`, `- "\a"`, `- "\x1b"`, `- "\x7f"`, `- "\u0080"`, `- "\u009f"`, `- "\ufffe"`, `- "\uffff"`,
			),
		},
		"control character in a single-quoted scalar of a marshaler": {
			input:   map[string]any{"k": rawYAML("'a\x01b'")},
			decoded: map[string]string{"k": "a\x01b"},
			want:    stringtest.LinesLF(`k: "a\x01b"`),
		},
		"str tag on a hex integer of a marshaler": {
			// The decode reads the text under the tag.
			input:   map[string]any{"a": rawYAML("!!str 0x1")},
			decoded: map[string]any{"a": "0x1"},
			want:    "a: !!str 0x1\n",
		},
		"control character in a literal block of a marshaler": {
			input:   map[string]any{"k": rawYAML("|\n  a\x01\n  b\n")},
			decoded: map[string]string{"k": "a\x01\nb\n"},
			want:    stringtest.LinesLF(`k: "a\x01\nb\n"`),
		},
		"next line character": {
			// YAML allows U+0085 in a text.
			input: "a\u0085b",
			want:  stringtest.LinesLF("a\u0085b"),
		},
		"indented line in sequence at indent 1": {
			input: []string{"x\n y"},
			opts:  []encoder.Option{encoder.WithIndent(1)},
			want:  stringtest.LinesLF(`- "x\n y"`),
		},
		"indented line in indented sequence at indent 1": {
			input: map[string][]string{"k": {"x\n  y"}},
			opts:  []encoder.Option{encoder.WithIndent(1), encoder.WithIndentSequence(true)},
			want:  stringtest.LinesLF("k:", ` - "x\n  y"`),
		},
		"marshaled literal block in flow mapping": {
			input: map[string]literalBlock{"k": "x\ny"},
			opts:  []encoder.Option{flow},
			want:  stringtest.LinesLF(`{k: "x\ny"}`),
		},
		"marshaled literal block in flow sequence": {
			input: []literalBlock{"x\ny"},
			opts:  []encoder.Option{flow},
			want:  stringtest.LinesLF(`["x\ny"]`),
		},
		"marshaled literal block with anchor in flow mapping": {
			input: struct {
				A literalBlock `yaml:"a,anchor"`
			}{A: "x\ny"},
			opts: []encoder.Option{flow},
			want: stringtest.LinesLF(`{a: &a "x\ny"}`),
		},
		"marshaled literal block with tag in flow sequence": {
			input: []taggedLiteralBlock{"x\ny"},
			opts:  []encoder.Option{flow},
			want:  stringtest.LinesLF(`[!!str "x\ny"]`),
		},
		"marshaled literal block key": {
			input: map[literalBlock]int{"x\ny": 1},
			want:  stringtest.LinesLF(`"x\ny": 1`),
		},
		"marshaled literal block key with tag": {
			input: map[taggedLiteralBlock]int{"x\ny": 1},
			want:  stringtest.LinesLF(`!!str "x\ny": 1`),
		},
		"marshaled literal block key with anchor": {
			input: map[anchoredLiteralBlock]int{"x\ny": 1},
			want:  stringtest.LinesLF(`&k "x\ny": 1`),
		},
		"marshaled literal block key of one line": {
			input: map[literalBlock]int{"x": 1},
			want:  stringtest.LinesLF("x: 1"),
		},
		"marshaled merge key with tag": {
			input: map[taggedString]int{"<<": 1},
			want:  stringtest.LinesLF(`!!str "<<": 1`),
		},
		"marshaled plain scalar over a blank line": {
			input:   map[string]rawYAML{"k": "a\n\n  b"},
			decoded: map[string]rawYAML{"k": "a\nb"},
			want:    stringtest.LinesLF(`k: "a\nb"`),
		},
		"marshaled plain scalar over a blank line at top level": {
			input:   rawYAML("a\n\n  b"),
			decoded: rawYAML("a\nb"),
			want:    stringtest.LinesLF(`"a\nb"`),
		},
		"marshaled plain scalar over a blank line in nested mapping": {
			input:   map[string]map[string]rawYAML{"a": {"k": "a\n\n  b"}},
			decoded: map[string]map[string]rawYAML{"a": {"k": "a\nb"}},
			want:    stringtest.LinesLF("a:", `  k: "a\nb"`),
		},
		"marshaled single-quoted line break": {
			input:   map[string]rawYAML{"k": "'a\n\n  b'"},
			decoded: map[string]rawYAML{"k": "a\nb"},
			want:    stringtest.LinesLF(`k: "a\nb"`),
		},
		"marshaled single-quoted line break key": {
			input:   map[rawYAML]string{"'a\n\n  b'": "v"},
			decoded: map[rawYAML]string{"a\nb": "v"},
			want:    stringtest.LinesLF(`"a\nb": v`),
		},
		"marshaled keyword under a custom tag": {
			input:   map[string]rawYAML{"k": "!foo .inf"},
			decoded: map[string]rawYAML{"k": ".inf"},
			want:    "k: !foo .inf\n",
		},
		"marshaled number under a custom tag": {
			input:   []rawYAML{"!foo 1"},
			decoded: []rawYAML{"1"},
			want:    "- !foo 1\n",
		},
		"marshaled keyword key under a custom tag": {
			input:   map[rawYAML]int{"!foo true": 1},
			decoded: map[rawYAML]int{"true": 1},
			want:    "!foo true: 1\n",
		},
		"marshaled block mapping in flow mapping": {
			input:   map[string]rawYAML{"k": "? a\n: |"},
			decoded: map[string]map[string]string{"k": {"a": ""}},
			opts:    []encoder.Option{flow},
			want:    stringtest.LinesLF(`{k: {? a: ""}}`),
		},
		"marshaled block collections in flow sequence": {
			input: map[string][]rawYAML{"k": {"a: x\nb:\n  - y\n  - |\n    z\n"}},
			decoded: map[string][]map[string]any{
				"k": {{"a": "x", "b": []any{"y", "z\n"}}},
			},
			opts: []encoder.Option{flow},
			want: stringtest.LinesLF(`{k: [{a: x, b: [y, "z\n"]}]}`),
		},
		"marshaled control characters in block collection in flow mapping": {
			input:   map[string]rawYAML{"k": "x: a\x01b\ny:\n  - 'c\x01d'\n"},
			decoded: map[string]map[string]any{"k": {"x": "a\x01b", "y": []any{"c\x01d"}}},
			opts:    []encoder.Option{flow},
			want:    stringtest.LinesLF(`{k: {x: "a\x01b", y: ["c\x01d"]}}`),
		},
		"marshaled blank line in flow mapping": {
			input:   map[string]rawYAML{"k": "x: a\n\ny: b\n"},
			decoded: map[string]map[string]string{"k": {"x": "a", "y": "b"}},
			opts:    []encoder.Option{flow},
			want:    stringtest.LinesLF("{k: {x: a, y: b}}"),
		},
		"marshaled blank line in flow field": {
			input:   map[string]flowField{"a": {K: map[string]rawYAML{"m": "x: a\n\ny: b\n"}}},
			decoded: map[string]map[string]map[string]map[string]string{"a": {"k": {"m": {"x": "a", "y": "b"}}}},
			want:    stringtest.LinesLF("a:", "  k: {m: {x: a, y: b}}"),
		},
		"marshaled implicit nulls in flow mapping": {
			input:   map[string]rawYAML{"k": "x:\ny:\n-\n- a\n"},
			decoded: map[string]map[string]any{"k": {"x": nil, "y": []any{nil, "a"}}},
			opts:    []encoder.Option{flow},
			want:    stringtest.LinesLF("{k: {x: null, y: [null, a]}}"),
		},
		"marshaled tagged empty node in flow mapping": {
			input:   map[string]rawYAML{"k": "x: 1\ny: !!str\n"},
			decoded: map[string]map[string]string{"k": {"x": "1", "y": ""}},
			opts:    []encoder.Option{flow},
			want:    stringtest.LinesLF(`{k: {x: 1, y: !!str ""}}`),
		},
		"marshaled empty node under binary tag": {
			input:   map[string]rawYAML{"k": "x: !!binary\n"},
			decoded: map[string]map[string]any{"k": {"x": []byte{}}},
			want:    stringtest.LinesLF("k:", `  x: !!binary ""`),
		},
		"marshaled empty node under binary tag in flow mapping": {
			input:   map[string]rawYAML{"k": "x: !!binary\n"},
			decoded: map[string]map[string]any{"k": {"x": []byte{}}},
			opts:    []encoder.Option{flow},
			want:    stringtest.LinesLF(`{k: {x: !!binary ""}}`),
		},
		"marshaled empty node under verbatim binary tag": {
			input:   map[string]rawYAML{"k": "x: !<tag:yaml.org,2002:binary>\n"},
			decoded: map[string]map[string]any{"k": {"x": []byte{}}},
			want:    stringtest.LinesLF("k:", `  x: !<tag:yaml.org,2002:binary> ""`),
		},
		"marshaled empty node under verbatim string tag in flow mapping": {
			input:   map[string]rawYAML{"k": "x: 1\ny: !<tag:yaml.org,2002:str>\n"},
			decoded: map[string]map[string]string{"k": {"x": "1", "y": ""}},
			opts:    []encoder.Option{flow},
			want:    stringtest.LinesLF(`{k: {x: 1, y: !<tag:yaml.org,2002:str> ""}}`),
		},
		"marshaled empty node under binary tag and anchor in sequence": {
			input:   map[string]rawYAML{"k": "- &a !!binary\n"},
			decoded: map[string][]any{"k": {[]byte{}}},
			want:    stringtest.LinesLF("k:", `- &a !!binary ""`),
		},
		"marshaled empty node under binary tag before an anchor": {
			input:   map[string]rawYAML{"k": "- !!binary &a\n- *a\n"},
			decoded: map[string][]any{"k": {[]byte{}, []byte{}}},
			want:    stringtest.LinesLF("k:", `- !!binary &a ""`, "- *a"),
		},
		"marshaled empty nodes under scalar tags before anchors in flow mapping": {
			input:   map[string]rawYAML{"k": "- !!binary &a\n- *a\n- !!str &b\n- *b\n- !!null &c\n"},
			decoded: map[string][]any{"k": {[]byte{}, []byte{}, "", "", nil}},
			opts:    []encoder.Option{flow},
			want:    stringtest.LinesLF(`{k: [!!binary &a "", *a, !!str &b "", *b, !!null &c ""]}`),
		},
		"marshaled empty keys under scalar tags before anchors in flow mapping": {
			input:   map[string]rawYAML{"j": "? !!binary &a\n: c\n", "k": "? !!str &b\n: c\n"},
			decoded: map[string]map[string]string{"j": {"": "c"}, "k": {"": "c"}},
			opts:    []encoder.Option{flow},
			want:    stringtest.LinesLF(`{j: {? !!binary &a "": c}, k: {? !!str &b "": c}}`),
		},
		"marshaled empty node under binary tag at root": {
			input: rawYAML("!!binary\n"),
			// The decode target is a pointer to any, because go-yaml does
			// not decode the tag into []byte.
			decoded: func() *any {
				var v any = []byte{}

				return &v
			}(),
			want: stringtest.LinesLF(`!!binary ""`),
		},
		"marshaled empty key under binary tag": {
			input:   map[string]rawYAML{"k": "? !!binary\n: c\n"},
			decoded: map[string]map[string]string{"k": {"": "c"}},
			want:    stringtest.LinesLF("k:", `  !!binary "": c`),
		},
		"AST with empty node under binary tag as a map value": {
			input:   map[string]any{"k": emptyBinary},
			decoded: map[string]map[string]any{"k": {"x": []byte{}}},
			want:    stringtest.LinesLF("k:", `  x: !!binary ""`),
		},
		"marshaled empty nodes under tags of no scalar type in flow mapping": {
			input:   map[string]rawYAML{"j": "a: !!map\n", "k": "- !!seq\n", "m": "a: &a !foo\n"},
			decoded: map[string]any{"j": map[string]any{"a": nil}, "k": []any{nil}, "m": map[string]any{"a": nil}},
			opts:    []encoder.Option{flow},
			want:    stringtest.LinesLF(`{j: {a: null}, k: [null], m: {a: &a null}}`),
		},
		"marshaled empty nodes under reserved tags before anchors in flow mapping": {
			input: map[string]rawYAML{
				"j": "a: !!map &a\nz: *a\n",
				"k": "- !!seq &b\n- !!omap &c\n- !!set &d\n",
				"m": "a: !!merge &e\nz: 1\n",
				"o": "a: !<tag:yaml.org,2002:map> &f\n",
			},
			decoded: map[string]any{
				"j": map[string]any{"a": nil, "z": nil},
				"k": []any{nil, nil, nil},
				"m": map[string]any{"a": nil, "z": uint64(1)},
				"o": map[string]any{"a": nil},
			},
			opts: []encoder.Option{flow},
			want: stringtest.LinesLF(
				"{j: {a: &a null, z: *a}, k: [&b null, &c null, &d null], m: {a: &e null, z: 1}, o: {a: &f null}}",
			),
		},
		"marshaled flow collections with empty nodes under reserved tags before anchors": {
			input: map[string]rawYAML{
				"j": "{a: !!map &a , z: 1}\n",
				"k": "[!!set &b , 1]\n",
				"m": "[!!merge &c , 1]\n",
			},
			decoded: map[string]any{
				"j": map[string]any{"a": nil, "z": uint64(1)},
				"k": []any{nil, uint64(1)},
				"m": []any{nil, uint64(1)},
			},
			want: stringtest.LinesLF("j: {a: &a null, z: 1}", "k: [&b null, 1]", "m: [&c null, 1]"),
		},
		"marshaled empty nodes under custom tags before anchors in flow mapping": {
			input: map[string]rawYAML{
				"j": "a: !t &a\nz: *a\n",
				"k": "- !!foo &b\n- 1\n",
			},
			decoded: map[string]any{
				"j": map[string]any{"a": nil, "z": nil},
				"k": []any{nil, uint64(1)},
			},
			opts: []encoder.Option{flow},
			want: stringtest.LinesLF("{j: {a: &a null, z: *a}, k: [&b null, 1]}"),
		},
		"marshaled flow mapping with empty node under custom tag before an anchor": {
			input:   rawYAML("{a: !t &a , z: 1}\n"),
			decoded: map[string]*int{"a": nil, "z": new(1)},
			want:    stringtest.LinesLF("{a: &a null, z: 1}"),
		},
		"marshaled flow sequence with empty node under custom tag before an anchor": {
			input:   rawYAML("[!t &a , *a]\n"),
			decoded: []any{nil, nil},
			want:    stringtest.LinesLF("[&a null, *a]"),
		},
		"marshaled empty key under collection tag in flow mapping": {
			input:   map[string]rawYAML{"k": "? !!map\n: c\n"},
			decoded: map[string]map[any]string{"k": {nil: "c"}},
			opts:    []encoder.Option{flow},
			want:    stringtest.LinesLF(`{k: {? null: c}}`),
		},
		"marshaled literal block as explicit key in flow mapping": {
			input:   map[string]rawYAML{"k": "? |\n  a\n  b\n: c\n"},
			decoded: map[string]map[string]string{"k": {"a\nb\n": "c"}},
			opts:    []encoder.Option{flow},
			want:    stringtest.LinesLF(`{k: {? "a\nb\n": c}}`),
		},
		"marshaled one-line literal block as explicit key in flow sequence": {
			input:   map[string]rawYAML{"k": "- ? |-\n    ab\n  : c\n"},
			decoded: map[string][]map[string]string{"k": {{"ab": "c"}}},
			opts:    []encoder.Option{flow},
			want:    stringtest.LinesLF(`{k: [{? "ab": c}]}`),
		},
		"marshaled tagged flow sequence as key in flow mapping": {
			input:   map[rawYAML]int{"!t [a]": 1},
			decoded: yaml.MapSlice{{Key: []any{"a"}, Value: uint64(1)}},
			opts:    []encoder.Option{flow},
			want:    stringtest.LinesLF(`{? !t [a]: 1}`),
		},
		"marshaled anchored flow mapping as key in flow mapping": {
			input:   map[rawYAML]int{"&x {a: b}": 1},
			decoded: yaml.MapSlice{{Key: map[string]any{"a": "b"}, Value: uint64(1)}},
			opts:    []encoder.Option{flow},
			want:    stringtest.LinesLF(`{? &x {a: b}: 1}`),
		},
		"marshaled tagged block sequence as key in flow mapping": {
			input:   map[rawYAML]int{"!t\n- a\n": 1},
			decoded: yaml.MapSlice{{Key: []any{"a"}, Value: uint64(1)}},
			opts:    []encoder.Option{flow},
			want:    stringtest.LinesLF(`{? !t [a]: 1}`),
		},
		"marshaled tagged flow sequence as key in flow mapping under key": {
			input:   flowField{K: map[rawYAML]int{"!t [a]": 1}},
			decoded: map[string]yaml.MapSlice{"k": {{Key: []any{"a"}, Value: uint64(1)}}},
			want:    stringtest.LinesLF(`k: {? !t [a]: 1}`),
		},
		// Go-yaml's encoder writes the key as "!t [a]: 1", which a decode
		// of niceyaml refuses.
		"marshaled tagged flow sequence as key": {
			input:   map[rawYAML]int{"!t [a]": 1},
			decoded: yaml.MapSlice{{Key: []any{"a"}, Value: uint64(1)}},
			want:    stringtest.LinesLF("? !t [a]", ": 1"),
		},
		"marshaled tagged flow sequence as MapSlice key": {
			input:   yaml.MapSlice{{Key: rawYAML("!t [a]"), Value: 2}},
			decoded: yaml.MapSlice{{Key: []any{"a"}, Value: uint64(2)}},
			want:    stringtest.LinesLF("? !t [a]", ": 2"),
		},
		// Go-yaml's encoder writes a key whose node is a bare collection
		// as fmt.Sprint formats the Go value, as in "\"[a]\": 1".
		"marshaled flow sequence as key": {
			input:   map[rawYAML]int{"[a]": 1},
			decoded: yaml.MapSlice{{Key: []any{"a"}, Value: uint64(1)}},
			want:    stringtest.LinesLF("? [a]", ": 1"),
		},
		"marshaled block sequence as key": {
			input:   map[rawYAML]int{"- a\n- b\n": 1},
			decoded: yaml.MapSlice{{Key: []any{"a", "b"}, Value: uint64(1)}},
			want:    stringtest.LinesLF("? [a, b]", ": 1"),
		},
		"array as key": {
			input:   map[[2]int]string{{1, 2}: "x"},
			decoded: yaml.MapSlice{{Key: []any{uint64(1), uint64(2)}, Value: "x"}},
			want:    stringtest.LinesLF("? [1, 2]", ": x"),
		},
		// The encoder moves a sequence one indent to the right under
		// WithIndentSequence(true). A "?" at the column of the sequence
		// then sits apart from the key "z".
		"array as key beside a string key with sequence indent": {
			input: map[any]int{"z": 1, [2]int{1, 2}: 2},
			opts:  []encoder.Option{encoder.WithIndentSequence(true)},
			decoded: yaml.MapSlice{
				{Key: []any{uint64(1), uint64(2)}, Value: uint64(2)},
				{Key: "z", Value: uint64(1)},
			},
			want: stringtest.LinesLF("? [1, 2]", ": 2", "z: 1"),
		},
		// A block mapping that the encoder parses from a marshaler's text
		// sits at the column of its ":", one column past the key.
		"marshaled block mapping as key beside a string key": {
			input: map[rawYAML]int{"z": 1, "a: b\n": 2},
			decoded: yaml.MapSlice{
				{Key: map[string]any{"a": "b"}, Value: uint64(2)},
				{Key: "z", Value: uint64(1)},
			},
			want: stringtest.LinesLF("? {a: b}", ": 2", "z: 1"),
		},
		"struct as key": {
			input:   map[struct{ A string }]int{{"a"}: 1},
			decoded: yaml.MapSlice{{Key: map[string]any{"a": "a"}, Value: uint64(1)}},
			want:    stringtest.LinesLF("? {a: a}", ": 1"),
		},
		"array as key in flow mapping": {
			input:   map[string]map[[1]string]int{"m": {{"a"}: 1}},
			opts:    []encoder.Option{flow},
			decoded: map[string]yaml.MapSlice{"m": {{Key: []any{"a"}, Value: uint64(1)}}},
			want:    stringtest.LinesLF(`{m: {? [a]: 1}}`),
		},
		"array as key in sequence entry": {
			input:   []map[[1]string]int{{{"a"}: 1}},
			decoded: []yaml.MapSlice{{{Key: []any{"a"}, Value: uint64(1)}}},
			want:    stringtest.LinesLF("- ? [a]", "  : 1"),
		},
		"marshaled anchored flow mapping as key in sequence entry": {
			input:   []map[rawYAML]int{{"&x {a: b}": 1}},
			decoded: []yaml.MapSlice{{{Key: map[string]any{"a": "b"}, Value: uint64(1)}}},
			want:    stringtest.LinesLF("- ? &x {a: b}", "  : 1"),
		},
		// Go-yaml's encoder writes the key as "!t\n- a: 1", which reads
		// back as a sequence. Go-yaml's parser refuses a block sequence
		// after "?", as in "? - a".
		"marshaled tagged block sequence as key under key": {
			input:   map[string]map[rawYAML]int{"k": {"!t\n- a\n": 1}},
			decoded: map[string]yaml.MapSlice{"k": {{Key: []any{"a"}, Value: uint64(1)}}},
			want:    stringtest.LinesLF("k:", "  ? !t [a]", "  : 1"),
		},
		"marshaled tagged block mapping as key with nested block collections": {
			input: map[rawYAML]int{"&x !t\na:\n  - b\n  - c: d\n": 1},
			decoded: yaml.MapSlice{{
				Key:   map[string]any{"a": []any{"b", map[string]any{"c": "d"}}},
				Value: uint64(1),
			}},
			want: stringtest.LinesLF("? &x !t {a: [b, {c: d}]}", ": 1"),
		},
		"marshaled tagged flow sequences as keys of nested block mappings": {
			input:   map[rawYAML]map[rawYAML]int{"!t [a]": {"&y [b]": 2}},
			decoded: yaml.MapSlice{{Key: []any{"a"}, Value: map[string]any{"[b]": uint64(2)}}},
			want:    stringtest.LinesLF("? !t [a]", ":", "  ? &y [b]", "  : 2"),
		},
		"marshaled single-quoted string": {
			input:   map[string]rawYAML{"k": "'a b'"},
			decoded: map[string]rawYAML{"k": "a b"},
			want:    "k: 'a b'\n",
		},
		"literal block": {
			input: map[string]string{"k": "x\ny"},
			want:  stringtest.LinesLF("k: |-", "  x", "  y"),
		},
		"literal block with space before line break": {
			input: map[string]string{"k": "x  \ny"},
			want:  stringtest.LinesLF("k: |-", "  x  ", "  y"),
		},
		"literal block with tab before line break": {
			input: map[string]string{"k": "x\t\ny"},
			want:  stringtest.LinesLF("k: |-", "  x\t", "  y"),
		},
		"literal block with tab at end": {
			input: map[string]string{"k": "x\ny\t"},
			want:  stringtest.LinesLF("k: |-", "  x", "  y\t"),
		},
		"literal block with space before final line breaks": {
			input: map[string]string{"k": "x \n\n"},
			want:  stringtest.LinesLF("k: |+", "  x ", ""),
		},
		"literal block in sequence at indent 1": {
			input: []string{"x\ny"},
			opts:  []encoder.Option{encoder.WithIndent(1)},
			want:  stringtest.LinesLF("- |-", "   x", "   y"),
		},
		"marshaled literal block": {
			input: map[string]literalBlock{"k": "x\ny"},
			want:  stringtest.LinesLF("k: |-", "  x", "  y"),
		},
		"marshaled literal block under nested key": {
			input: map[string]map[string]literalBlock{"a": {"k": "x\ny"}},
			want:  stringtest.LinesLF("a:", "  k: |-", "    x", "    y"),
		},
		"marshaled literal block with tag under nested key": {
			input: map[string]map[string]taggedLiteralBlock{"a": {"k": "x\ny"}},
			want:  stringtest.LinesLF("a:", "  k: !!str |-", "    x", "    y"),
		},
		"marshaled literal block with anchor under nested key": {
			input: map[string]map[string]anchoredLiteralBlock{"a": {"k": "x\ny"}},
			want:  stringtest.LinesLF("a:", "  k: &k |-", "    x", "    y"),
		},
		"marshaled literal block under nested key at indent 4": {
			input: map[string]map[string]literalBlock{"a": {"k": "x\n y"}},
			opts:  []encoder.Option{encoder.WithIndent(4)},
			want:  stringtest.LinesLF("a:", "    k: |-", "        x", "         y"),
		},
		"marshaled literal block in marshaled mapping under key": {
			input:   map[string]rawYAML{"k": "a: |\n  x\n  y\n"},
			decoded: map[string]map[string]string{"k": {"a": "x\ny\n"}},
			want:    stringtest.LinesLF("k:", "  a: |", "    x", "    y"),
		},
		"marshaled literal block under explicit key": {
			input:   rawYAML("? a\n: |\n  x\n  y\n"),
			decoded: map[string]string{"a": "x\ny\n"},
			want:    stringtest.LinesLF("a: |", "  x", "  y"),
		},
		"marshaled literal block under explicit key under key": {
			input:   map[string]rawYAML{"k": "? a\n: |\n  x\n  y\n"},
			decoded: map[string]map[string]string{"k": {"a": "x\ny\n"}},
			want:    stringtest.LinesLF("k:", "  a: |", "    x", "    y"),
		},
		"marshaled explicit key under key": {
			input:   map[string]rawYAML{"k": "? a\n: c\n"},
			decoded: map[string]map[string]string{"k": {"a": "c"}},
			want:    stringtest.LinesLF("k:", "  a: c"),
		},
		"marshaled explicit key without value": {
			input:   map[string]rawYAML{"k": "? a\n"},
			decoded: map[string]map[string]any{"k": {"a": nil}},
			want:    stringtest.LinesLF("k:", "  a:"),
		},
		"marshaled explicit key with mapping value": {
			input:   map[string]rawYAML{"k": "? a\n: x: 1\n"},
			decoded: map[string]map[string]map[string]int{"k": {"a": {"x": 1}}},
			want:    stringtest.LinesLF("k:", "  a:", "    x: 1"),
		},
		"marshaled explicit key with sequence value": {
			input:   rawYAML("? a\n: - 1\n  - 2\n"),
			decoded: map[string][]int{"a": {1, 2}},
			want:    stringtest.LinesLF("a:", "  - 1", "  - 2"),
		},
		"marshaled explicit key under tag": {
			input:   map[string]rawYAML{"k": "? !!str\n: c\n"},
			decoded: map[string]map[string]string{"k": {"": "c"}},
			want:    stringtest.LinesLF("k:", "  !!str : c"),
		},
		"marshaled explicit key under verbatim string tag": {
			input:   map[string]rawYAML{"k": "? !<tag:yaml.org,2002:str>\n: c\n"},
			decoded: map[string]map[string]string{"k": {"": "c"}},
			want:    stringtest.LinesLF("k:", "  !<tag:yaml.org,2002:str> : c"),
		},
		"marshaled empty explicit key under map tag": {
			input:   map[string]rawYAML{"k": "? !!map\n: c\n"},
			decoded: map[string]map[any]string{"k": {nil: "c"}},
			want:    stringtest.LinesLF("k:", "  null: c"),
		},
		"marshaled empty explicit key under seq tag without value": {
			input:   map[string]rawYAML{"k": "? !!seq\n"},
			decoded: map[string]map[any]any{"k": {nil: nil}},
			want:    stringtest.LinesLF("k:", "  null:"),
		},
		"marshaled empty explicit key under custom tag": {
			input:   map[string]rawYAML{"k": "? !t\n: c\n"},
			decoded: map[string]map[any]string{"k": {nil: "c"}},
			want:    stringtest.LinesLF("k:", "  null: c"),
		},
		"marshaled empty explicit key under map tag in sequence": {
			input:   map[string]rawYAML{"k": "- a: b\n\n- ? !!map\n  : c\n"},
			decoded: map[string][]map[any]string{"k": {{"a": "b"}, {nil: "c"}}},
			want:    stringtest.LinesLF("k:", "- a: b", "", "- null: c"),
		},
		"AST with empty explicit key under map tag": {
			input:   map[string]any{"k": explicitMapKey},
			decoded: map[string]map[any]string{"k": {nil: "c"}},
			want:    stringtest.LinesLF("k:", "  null: c"),
		},
		"marshaled empty explicit key under anchor": {
			input:   map[string]rawYAML{"k": "? &x\n: c\n"},
			decoded: map[string]map[any]string{"k": {nil: "c"}},
			want:    stringtest.LinesLF("k:", "  &x null: c"),
		},
		"marshaled empty explicit key under custom tag and anchor": {
			input:   map[string]rawYAML{"k": "? !t &x\n: c\n"},
			decoded: map[string]map[any]string{"k": {nil: "c"}},
			want:    stringtest.LinesLF("k:", "  &x null: c"),
		},
		"marshaled empty explicit key under merge tag and anchor": {
			input:   map[string]rawYAML{"k": "? !!merge &x\n: c\n"},
			decoded: map[string]map[any]string{"k": {nil: "c"}},
			want:    stringtest.LinesLF("k:", "  &x null: c"),
		},
		"marshaled empty explicit key under merge tag and anchor before a key": {
			input:   map[string]rawYAML{"k": "? !!merge &x\nb: c\n"},
			decoded: map[string]map[any]any{"k": {nil: nil, "b": "c"}},
			want:    stringtest.LinesLF("k:", "  &x null:", "  b: c"),
		},
		"marshaled empty explicit key under merge tag and anchor in flow mapping": {
			input:   map[string]rawYAML{"k": "? !!merge &x\n: c\n"},
			opts:    []encoder.Option{flow},
			decoded: map[string]map[any]string{"k": {nil: "c"}},
			want:    stringtest.LinesLF("{k: {? &x null: c}}"),
		},
		"marshaled empty explicit key under merge tag and anchor before a key in flow mapping": {
			input:   map[string]rawYAML{"k": "? !!merge &x\nb: c\n"},
			opts:    []encoder.Option{flow},
			decoded: map[string]map[any]any{"k": {nil: nil, "b": "c"}},
			want:    stringtest.LinesLF("{k: {? &x null: null, b: c}}"),
		},
		"marshaled empty explicit key under unknown secondary tag and anchor before a key": {
			input:   map[string]rawYAML{"k": "? !!foo &x\nb: c\n"},
			decoded: map[string]map[any]any{"k": {nil: nil, "b": "c"}},
			want:    stringtest.LinesLF("k:", "  &x null:", "  b: c"),
		},
		"marshaled empty explicit key under str tag and anchor": {
			input:   map[string]rawYAML{"k": "? !!str &x\n: c\n"},
			decoded: map[string]map[string]string{"k": {"": "c"}},
			want:    stringtest.LinesLF("k:", "  !!str &x \"\": c"),
		},
		"marshaled empty explicit key under binary tag and anchor": {
			input:   rawYAML("? !!binary &x\n: c\nk: *x\n"),
			decoded: map[string]any{"": "c", "k": []byte{}},
			want:    stringtest.LinesLF("!!binary &x \"\": c", "k: *x"),
		},
		"marshaled empty explicit key under verbatim binary tag and anchor": {
			input:   map[string]rawYAML{"k": "? !<tag:yaml.org,2002:binary> &x\n: c\n"},
			decoded: map[string]map[string]string{"k": {"": "c"}},
			want:    stringtest.LinesLF("k:", "  !<tag:yaml.org,2002:binary> &x \"\": c"),
		},
		"marshaled tilde under str tag": {
			input:   map[string]rawYAML{"a": "!!str ~"},
			decoded: map[string]string{"a": "~"},
			want:    "a: !!str \"~\"\n",
		},
		"marshaled capitalized null under str tag": {
			input:   map[string]rawYAML{"a": "!!str Null"},
			decoded: map[string]string{"a": "Null"},
			want:    "a: !!str \"Null\"\n",
		},
		"marshaled tilde under str tag and anchor": {
			input:   map[string]rawYAML{"a": "!!str &x ~"},
			decoded: map[string]string{"a": "~"},
			want:    "a: !!str &x \"~\"\n",
		},
		"marshaled tilde under str tag in a flow sequence": {
			input:   map[string]rawYAML{"a": "[!!str ~]"},
			decoded: map[string][]string{"a": {"~"}},
			want:    "a: [!!str \"~\"]\n",
		},
		"marshaled capitalized null under binary tag": {
			input:   map[string]rawYAML{"a": "!!binary NULL"},
			decoded: map[string][]byte{"a": {0x35, 0x42, 0xcb}},
			want:    "a: !!binary \"NULL\"\n",
		},
		"marshaled scalars that resolve under binary tag": {
			input:   map[string]rawYAML{"a": "[!!binary 1234, !!binary True]"},
			decoded: map[string][][]byte{"a": {{0xd7, 0x6d, 0xf8}, {0x4e, 0xbb, 0x9e}}},
			want:    "a: [!!binary 1234, !!binary True]\n",
		},
		"marshaled null keys of two spellings under binary tag": {
			input: map[string]rawYAML{"a": "{!!binary null: 1, !!binary NULL: 2}"},
			decoded: map[string]map[string]int{
				"a": {"\x9e\xe9\x65": 1, "\x35\x42\xcb": 2},
			},
			want: "a: {!!binary \"null\": 1, !!binary \"NULL\": 2}\n",
		},
		"marshaled binary tag over an alias of a tilde": {
			input:   rawYAML("x: &x ~\na: !!binary *x\n"),
			decoded: map[string]any{"x": nil, "a": []byte{}},
			want:    "x: &x null\na: !!binary *x\n",
		},
		"marshaled binary tag over an alias of a local tag": {
			input:   rawYAML("w: &w 0x10\nx: &x !t *w\na: !!binary *x\n"),
			decoded: map[string]any{"w": uint64(16), "x": uint64(16), "a": []byte{0xd3, 0x1d, 0x74}},
			want:    "w: &w 0x10\nx: &x !t *w\na: !!binary *x\n",
		},
		"AST uppercase null under binary tag": {
			input:   map[string]any{"a": yamltest.FirstDocument(t, "!!binary NULL\n").AST()},
			decoded: map[string][]byte{"a": {0x35, 0x42, 0xcb}},
			want:    "a: !!binary \"NULL\"\n",
		},
		"marshaled str tag without a value": {
			input:   map[string]rawYAML{"a": "!!str"},
			decoded: map[string]string{"a": ""},
			want:    "a: !!str \n",
		},
		"AST tilde under str tag": {
			input:   map[string]any{"a": yamltest.FirstDocument(t, "!!str ~\n").AST()},
			decoded: map[string]string{"a": "~"},
			want:    "a: !!str \"~\"\n",
		},
		"AST tilde under str tag in a flow sequence": {
			input:   map[string]any{"a": yamltest.FirstDocument(t, "[!!str ~]\n").AST()},
			decoded: map[string][]string{"a": {"~"}},
			want:    "a: [!!str \"~\"]\n",
		},
		"AST capitalized null under str tag and anchor": {
			input:   map[string]any{"a": yamltest.FirstDocument(t, "!!str &x Null\n").AST()},
			decoded: map[string]string{"a": "Null"},
			want:    "a: !!str &x \"Null\"\n",
		},
		"AST tilde key under str tag": {
			input:   map[string]any{"a": yamltest.FirstDocument(t, "{!!str ~: 1}\n").AST()},
			decoded: map[string]map[string]int{"a": {"~": 1}},
			want:    "a: {!!str \"~\": 1}\n",
		},
		"marshaled empty explicit key under anchor and str tag": {
			input:   map[string]rawYAML{"k": "? &x !!str\n: c\n"},
			decoded: map[string]map[string]string{"k": {"": "c"}},
			want:    stringtest.LinesLF("k:", "  &x !!str : c"),
		},
		"marshaled explicit key under anchor": {
			input:   rawYAML("? &x a\n: c\nz: *x\n"),
			decoded: map[string]string{"a": "c", "z": "a"},
			want:    stringtest.LinesLF("&x a: c", "z: *x"),
		},
		"marshaled alias as key": {
			input:   map[string]rawYAML{"k": "x: &a k\n*a : c\n"},
			decoded: map[string]map[string]string{"k": {"x": "k", "k": "c"}},
			want:    stringtest.LinesLF("k:", "  x: &a k", "  *a : c"),
		},
		"marshaled alias as explicit key": {
			input:   map[string]rawYAML{"k": "x: &a k\n? *a\n: c\n"},
			decoded: map[string]map[string]string{"k": {"x": "k", "k": "c"}},
			want:    stringtest.LinesLF("k:", "  x: &a k", "  *a : c"),
		},
		"marshaled alias as key without value": {
			input:   map[string]rawYAML{"k": "x: &a k\n*a :\n"},
			decoded: map[string]map[string]any{"k": {"x": "k", "k": nil}},
			want:    stringtest.LinesLF("k:", "  x: &a k", "  *a :"),
		},
		"marshaled alias as key with mapping value": {
			input:   map[string]rawYAML{"k": "x: &a k\n*a :\n  y: 1\n"},
			decoded: map[string]map[string]any{"k": {"x": "k", "k": map[string]any{"y": uint64(1)}}},
			want:    stringtest.LinesLF("k:", "  x: &a k", "  *a :", "    y: 1"),
		},
		"marshaled alias as key in flow mapping": {
			input:   map[string]rawYAML{"k": "{x: &a k, *a : c}\n"},
			decoded: map[string]map[string]string{"k": {"x": "k", "k": "c"}},
			want:    stringtest.LinesLF("k: {x: &a k, *a : c}"),
		},
		"marshaled alias as explicit key in flow mapping": {
			input:   map[string]rawYAML{"k": "{x: &a k, ? *a : c}\n"},
			decoded: map[string]map[string]string{"k": {"x": "k", "k": "c"}},
			want:    stringtest.LinesLF("k: {x: &a k, ? *a : c}"),
		},
		"marshaled alias as key in sequence": {
			input:   map[string]rawYAML{"k": "- &a k\n- *a : c\n"},
			decoded: map[string][]any{"k": {"k", map[string]any{"k": "c"}}},
			want:    stringtest.LinesLF("k:", "- &a k", "- *a : c"),
		},
		"marshaled tagged alias as key": {
			input:   map[string]rawYAML{"k": "x: &a k\n!!str *a : c\n"},
			decoded: map[string]map[string]string{"k": {"x": "k", "k": "c"}},
			want:    stringtest.LinesLF("k:", "  x: &a k", "  !!str *a : c"),
		},
		"marshaled tagged alias as explicit key": {
			input:   map[string]rawYAML{"k": "x: &a k\n? !!str *a\n: c\n"},
			decoded: map[string]map[string]string{"k": {"x": "k", "k": "c"}},
			want:    stringtest.LinesLF("k:", "  x: &a k", "  !!str *a : c"),
		},
		"marshaled tagged alias as key in flow mapping": {
			input:   map[string]rawYAML{"k": "{x: &a k, !!str *a : c}\n"},
			decoded: map[string]map[string]string{"k": {"x": "k", "k": "c"}},
			want:    stringtest.LinesLF("k: {x: &a k, !!str *a : c}"),
		},
		"marshaled tagged alias as explicit key in flow mapping": {
			input:   map[string]rawYAML{"k": "{x: &a k, ? !!str *a : c}\n"},
			decoded: map[string]map[string]string{"k": {"x": "k", "k": "c"}},
			want:    stringtest.LinesLF("k: {x: &a k, ? !!str *a : c}"),
		},
		"marshaled tagged alias as key in sequence": {
			input:   map[string]rawYAML{"k": "- &a k\n- !!str *a : c\n"},
			decoded: map[string][]any{"k": {"k", map[string]any{"k": "c"}}},
			want:    stringtest.LinesLF("k:", "- &a k", "- !!str *a : c"),
		},
		"marshaled anchor on empty key": {
			input:   map[string]rawYAML{"k": "&a : c\n"},
			decoded: map[string]map[any]string{"k": {nil: "c"}},
			want:    stringtest.LinesLF("k:", "  &a null: c"),
		},
		"marshaled tagged anchor on empty key": {
			input:   map[string]rawYAML{"k": "!t &a : c\n"},
			decoded: map[string]map[any]string{"k": {nil: "c"}},
			want:    stringtest.LinesLF("k:", "  &a null: c"),
		},
		"marshaled custom tag on empty key": {
			input:   map[string]rawYAML{"k": "!t : c\n"},
			decoded: map[string]map[any]string{"k": {nil: "c"}},
			want:    stringtest.LinesLF("k:", "  null: c"),
		},
		"marshaled map tag on empty key": {
			input:   map[string]rawYAML{"k": "x: 1\n\n!!map : c\n"},
			decoded: map[string]map[any]any{"k": {"x": uint64(1), nil: "c"}},
			want:    stringtest.LinesLF("k:", "  x: 1", "", "  null: c"),
		},
		"marshaled anchor on empty key in sequence": {
			input:   map[string]rawYAML{"k": "- &a : c\n  d: e\n"},
			decoded: map[string][]map[any]string{"k": {{nil: "c", "d": "e"}}},
			want:    stringtest.LinesLF("k:", "- &a null: c", "  d: e"),
		},
		"marshaled custom tag above colon before a pair": {
			input:   map[string]rawYAML{"k": "a: !t\n : b\n c: d\n"},
			decoded: map[string]map[string]map[any]string{"k": {"a": {nil: "b", "c": "d"}}},
			want:    stringtest.LinesLF("k:", "  a: !t", "   null: b", "   c: d"),
		},
		"marshaled custom tag on its own line above colon before a pair": {
			input:   map[string]rawYAML{"k": "a:\n  !t\n : b\n c: d\n"},
			decoded: map[string]map[string]map[any]string{"k": {"a": {nil: "b", "c": "d"}}},
			want:    stringtest.LinesLF("k:", "  a: !t", "   null: b", "   c: d"),
		},
		"marshaled custom tag above colon of a mapping under a custom tag above colon": {
			input:   map[string]rawYAML{"k": "a: !t\n : !u\n  : c\n"},
			decoded: map[string]map[string]map[any]map[any]string{"k": {"a": {nil: {nil: "c"}}}},
			want:    stringtest.LinesLF("k:", "  a: !t", "   null: !u", "    null: c"),
		},
		"marshaled custom tag above colon of a block sequence": {
			input:   map[string]rawYAML{"k": "a: !t\n :\n - x\n"},
			decoded: map[string]map[string]map[any][]string{"k": {"a": {nil: {"x"}}}},
			want:    stringtest.LinesLF("k:", "  a: !t", "   null:", "   - x"),
		},
		"marshaled custom tag above colon of a flow sequence": {
			input:   map[string]rawYAML{"k": "a: !t\n :\n  [x]\n"},
			decoded: map[string]map[string]map[any][]string{"k": {"a": {nil: {"x"}}}},
			want:    stringtest.LinesLF("k:", "  a: !t", "   null:", "    [x]"),
		},
		"marshaled alias as value": {
			input:   map[string]rawYAML{"k": "x: &a k\ny: *a\n"},
			decoded: map[string]map[string]string{"k": {"x": "k", "y": "k"}},
			want:    stringtest.LinesLF("k:", "  x: &a k", "  y: *a"),
		},
		"marshaled quoted explicit key": {
			input:   rawYAML("? \"a: b\"\n: c\n"),
			decoded: map[string]string{"a: b": "c"},
			want:    stringtest.LinesLF(`"a: b": c`),
		},
		"marshaled explicit key after blank line": {
			input:   map[string]rawYAML{"k": "x: s\n\n? a\n: c\ny: t\n"},
			decoded: map[string]map[string]string{"k": {"a": "c", "x": "s", "y": "t"}},
			want:    stringtest.LinesLF("k:", "  x: s", "", "  a: c", "  y: t"),
		},
		"marshaled explicit keys in sequence": {
			input:   map[string]rawYAML{"k": "- ? a\n  : c\n- ? b\n  : - d\n"},
			decoded: map[string][]map[string]any{"k": {{"a": "c"}, {"b": []any{"d"}}}},
			want:    stringtest.LinesLF("k:", "- a: c", "- b:", "    - d"),
		},
		"marshaled explicit key in sequence after blank line": {
			input:   map[string]rawYAML{"k": "- x\n\n- ? a\n  : c\n"},
			decoded: map[string][]any{"k": {"x", map[string]any{"a": "c"}}},
			want:    stringtest.LinesLF("k:", "- x", "", "- a: c"),
		},
		"marshaled explicit keys in sequence with blank line between": {
			input:   map[string]rawYAML{"k": "- ? a\n  : c\n\n- ? b\n  : d\n"},
			decoded: map[string][]map[string]string{"k": {{"a": "c"}, {"b": "d"}}},
			want:    stringtest.LinesLF("k:", "- a: c", "", "- b: d"),
		},
		"marshaled explicit key on line after sequence entry": {
			input:   map[string]rawYAML{"k": "- x\n-\n  ? a\n  : c\n"},
			decoded: map[string][]any{"k": {"x", map[string]any{"a": "c"}}},
			want:    stringtest.LinesLF("k:", "- x", "- a: c"),
		},
		"marshaled explicit key after blank line inside sequence entry": {
			input:   map[string]rawYAML{"k": "- x\n-\n\n  ? a\n  : c\n"},
			decoded: map[string][]any{"k": {"x", map[string]any{"a": "c"}}},
			want:    stringtest.LinesLF("k:", "- x", "", "- a: c"),
		},
		"marshaled explicit key after blank line inside nested sequence entry": {
			input:   map[string]rawYAML{"k": "- x\n- -\n\n    ? a\n    : c\n"},
			decoded: map[string][]any{"k": {"x", []any{map[string]any{"a": "c"}}}},
			want:    stringtest.LinesLF("k:", "- x", "", "- - a: c"),
		},
		"marshaled explicit key in nested sequence after blank line": {
			input:   map[string]rawYAML{"k": "- x\n\n- - ? a\n    : c\n"},
			decoded: map[string][]any{"k": {"x", []any{map[string]any{"a": "c"}}}},
			want:    stringtest.LinesLF("k:", "- x", "", "- - a: c"),
		},
		"marshaled explicit key after comment after blank line": {
			input:   map[string]rawYAML{"k": "x: s\n\n? # note\n  a\n: c\n"},
			decoded: map[string]map[string]string{"k": {"a": "c", "x": "s"}},
			want:    stringtest.LinesLF("k:", "  x: s", "", "  a: c"),
		},
		"marshaled literal block as explicit key after blank line": {
			input:   map[string]rawYAML{"k": "x: s\n\n? |\n  a\n: c\n"},
			decoded: map[string]map[string]string{"k": {"a\n": "c", "x": "s"}},
			want:    stringtest.LinesLF("k:", "  x: s", "", `  "a\n": c`),
		},
		// Go-yaml's printer writes the value of an explicit key on the
		// line of the key, as in "? [a]: c", which a decode reads as a key
		// that holds the mapping {[a]: c}. Go-yaml's parser refuses the
		// flow collection as an implicit key, so the encoder keeps the "?"
		// and writes the ":" on the line below the key. A decode into a
		// map of strings refuses a collection key. So the cases decode the
		// mapping of such a key into a value of type any.
		"marshaled flow sequence as explicit key": {
			input:   map[string]rawYAML{"k": "? [a]\n: c"},
			decoded: map[string]any{"k": map[string]any{"[a]": "c"}},
			want:    stringtest.LinesLF("k:", "  ? [a]", "  : c"),
		},
		// The encoder writes a block mapping whose first key is an explicit
		// key on the line below the "?", as it writes a compact mapping key.
		"marshaled explicit key mapping as explicit key": {
			input:   map[string]rawYAML{"k": "? ? a\n: b\n"},
			decoded: map[string]any{"k": map[string]any{"map[a:<nil>]": "b"}},
			want:    stringtest.LinesLF("k:", "  ? ", "    a:", "  : b"),
		},
		"marshaled explicit key mapping with a value as explicit key": {
			input:   map[string]rawYAML{"k": "? ? a\n  : b\n: c\n"},
			decoded: map[string]any{"k": map[string]any{"map[a:b]": "c"}},
			want:    stringtest.LinesLF("k:", "  ? ", "    a: b", "  : c"),
		},
		"marshaled explicit flow sequence key mapping as explicit key": {
			input:   map[string]rawYAML{"k": "? ? [a]\n: b\n"},
			decoded: map[string]any{"k": map[string]any{"map[[a]:<nil>]": "b"}},
			want:    stringtest.LinesLF("k:", "  ? ", "    ? [a]", "    :", "  : b"),
		},
		"marshaled flow mapping as explicit key": {
			input:   map[string]rawYAML{"k": "? {a: b}\n: c\n"},
			decoded: map[string]any{"k": map[string]any{"map[a:b]": "c"}},
			want:    stringtest.LinesLF("k:", "  ? {a: b}", "  : c"),
		},
		"marshaled tagged compact mapping with flow sequence key as explicit key": {
			input:   map[string]rawYAML{"k": "? !t\n  [a]: b\n: c\n"},
			decoded: map[string]any{"k": map[string]any{"map[[a]:b]": "c"}},
			want:    stringtest.LinesLF("k:", "  ? !t {? [a]: b}", "  : c"),
		},
		"marshaled anchored compact mapping with flow sequence key as explicit key": {
			input:   map[string]rawYAML{"k": "? &x\n  [a]: b\n: c\n"},
			decoded: map[string]any{"k": map[string]any{"map[[a]:b]": "c"}},
			want:    stringtest.LinesLF("k:", "  ? &x {? [a]: b}", "  : c"),
		},
		// The node of the key is a compact mapping whose first key is a flow
		// sequence. The inner key keeps its "?", so the encoder writes the
		// mapping on the line below the outer "?".
		"marshaled compact mapping with flow sequence key as explicit key": {
			input:   map[string]rawYAML{"k": "? [a]: b\n: c\n"},
			decoded: map[string]any{"k": map[string]any{"map[[a]:b]": "c"}},
			want:    stringtest.LinesLF("k:", "  ? ", "    ? [a]", "    : b", "  : c"),
		},
		// The node of the key is a block mapping whose first key is an
		// explicit key. The node of that inner key is a compact mapping whose
		// first key is a flow sequence. The encoder writes each mapping on the
		// line below its "?".
		"marshaled flow sequence key of compact mapping in nested explicit key": {
			input:   map[string]rawYAML{"k": "? ? [a]: b\n: c\n"},
			decoded: map[string]any{"k": map[string]any{"map[map[[a]:b]:<nil>]": "c"}},
			want:    stringtest.LinesLF("k:", "  ? ", "    ? ", "      ? [a]", "      : b", "    :", "  : c"),
		},
		"marshaled flow sequence key of compact mapping in nested explicit key with a value": {
			input:   map[string]rawYAML{"k": "? ? [a]: b\n  : c\n: d\n"},
			decoded: map[string]any{"k": map[string]any{"map[map[[a]:b]:c]": "d"}},
			want:    stringtest.LinesLF("k:", "  ? ", "    ? ", "      ? [a]", "      : b", "    : c", "  : d"),
		},
		"marshaled anchor on empty value of compact mapping in explicit key": {
			input:   map[string]rawYAML{"k": "? [a]: &x\n  b: c\n: d\n"},
			decoded: map[string]any{"k": map[string]any{"map[[a]:<nil> b:c]": "d"}},
			want:    stringtest.LinesLF("k:", "  ? ", "    ? [a]", "    : &x", "    b: c", "  : d"),
		},
		"marshaled anchor on empty value of flow sequence key": {
			input:   map[string]rawYAML{"k": "[a]: &x\nb: c\n"},
			decoded: map[string]any{"k": map[string]any{"[a]": nil, "b": "c"}},
			want:    stringtest.LinesLF("k:", "  ? [a]", "  : &x", "  b: c"),
		},
		"marshaled flow sequence as explicit key under tag and anchor": {
			input:   map[string]rawYAML{"k": "? !t &x [a]\n: c"},
			decoded: map[string]any{"k": map[string]any{"[a]": "c"}},
			want:    stringtest.LinesLF("k:", "  ? !t &x [a]", "  : c"),
		},
		"marshaled flow sequence as explicit key in sequence entry": {
			input:   map[string]rawYAML{"k": "- ? [a]\n  : c\n"},
			decoded: map[string][]any{"k": {map[string]any{"[a]": "c"}}},
			want:    stringtest.LinesLF("k:", "- ? [a]", "  : c"),
		},
		"marshaled flow sequence as explicit key in sequence entry at indent 4": {
			input:   map[string][]rawYAML{"k": {"? [a]\n: c\n"}},
			decoded: map[string][]any{"k": {map[string]any{"[a]": "c"}}},
			opts:    []encoder.Option{encoder.Pretty(), encoder.WithIndent(4)},
			want:    stringtest.LinesLF("k:", "    - ? [a]", "      : c"),
		},
		"marshaled flow sequence as explicit key without a value": {
			input:   map[string]rawYAML{"k": "? [a]\n"},
			decoded: map[string]any{"k": map[string]any{"[a]": nil}},
			want:    stringtest.LinesLF("k:", "  ? [a]", "  :"),
		},
		"marshaled flow sequence as explicit key with a block mapping value": {
			input:   map[string]rawYAML{"k": "? [a]\n: x: 1\n"},
			decoded: map[string]any{"k": map[string]any{"[a]": map[string]any{"x": uint64(1)}}},
			want:    stringtest.LinesLF("k:", "  ? [a]", "  :", "    x: 1"),
		},
		"marshaled flow sequence as explicit key with a literal block value": {
			input:   map[string]rawYAML{"k": "? [a]\n: |\n  x\n  y\n"},
			decoded: map[string]any{"k": map[string]any{"[a]": "x\ny\n"}},
			want:    stringtest.LinesLF("k:", "  ? [a]", "  : |", "      x", "      y"),
		},
		"marshaled flow sequence as explicit key after a keep block": {
			input:   map[string]rawYAML{"k": "x: |+\n  y\n\n\n? [z]\n: s\n"},
			decoded: map[string]any{"k": map[string]any{"x": "y\n\n\n", "[z]": "s"}},
			want:    stringtest.LinesLF("k:", "  x: |+", "    y", "    ", "", "  ? [z]", "  : s"),
		},
		// The printer writes the first entry of a block sequence key after
		// "? " and the spaces of its column, right of the later entries.
		// So the encoder writes the sequence on the line below the "?".
		"marshaled block sequence as explicit key": {
			input:   map[string]rawYAML{"k": "? - a\n  - b\n: c\n"},
			decoded: map[string]any{"k": map[string]any{"[a b]": "c"}},
			want:    stringtest.LinesLF("k:", "  ? ", "    - a", "    - b", "  : c"),
		},
		"marshaled block sequence at the column of the indicator as explicit key": {
			input:   map[string]rawYAML{"k": "?\n- a\n- b\n:\n- c\n"},
			decoded: map[string]any{"k": map[string]any{"[a b]": []any{"c"}}},
			want:    stringtest.LinesLF("k:", "  ? ", "  - a", "  - b", "  :", "  - c"),
		},
		"AST with block sequence as explicit key": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "? - a\n  - b\n: c\n").AST()},
			decoded: map[string]any{"k": map[string]any{"[a b]": "c"}},
			want:    stringtest.LinesLF("k:", "  ? ", "    - a", "    - b", "  : c"),
		},
		// The same holds for a block mapping key. The printer writes the
		// first entry of the mapping after "? " and the spaces of its
		// column.
		"marshaled compact mapping as explicit key": {
			input:   map[string]rawYAML{"k": "? c: d\n  e: f\n: g\n"},
			decoded: map[string]any{"k": map[string]any{"map[c:d e:f]": "g"}},
			want:    stringtest.LinesLF("k:", "  ? ", "    c: d", "    e: f", "  : g"),
		},
		"marshaled compact mapping of one entry as explicit key": {
			input:   map[string]rawYAML{"k": "? c: d\n: e\n"},
			decoded: map[string]any{"k": map[string]any{"map[c:d]": "e"}},
			want:    stringtest.LinesLF("k:", "  ? ", "    c: d", "  : e"),
		},
		"marshaled compact mapping as explicit key without a value": {
			input:   map[string]rawYAML{"k": "? c: d\n"},
			decoded: map[string]any{"k": map[string]any{"map[c:d]": nil}},
			want:    stringtest.LinesLF("k:", "  ? ", "    c: d", "  :"),
		},
		"AST with compact mapping as explicit key": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "? c: d\n  e: f\n: g\n").AST()},
			decoded: map[string]any{"k": map[string]any{"map[c:d e:f]": "g"}},
			want:    stringtest.LinesLF("k:", "  ? ", "    c: d", "    e: f", "  : g"),
		},
		"AST with compact mapping of one entry as explicit key": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "? c: d\n: e\n").AST()},
			decoded: map[string]any{"k": map[string]any{"map[c:d]": "e"}},
			want:    stringtest.LinesLF("k:", "  ? ", "    c: d", "  : e"),
		},
		"AST with flow sequence as explicit key": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "? [a]\n: c\n").AST()},
			decoded: map[string]any{"k": map[string]any{"[a]": "c"}},
			want:    stringtest.LinesLF("k:", "  ? [a]", "  : c"),
		},
		"AST with anchored flow mapping as explicit key": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "? &x {a: b}\n: c\nk: *x\n").AST()},
			decoded: map[string]any{"k": map[string]any{"map[a:b]": "c", "k": map[string]any{"a": "b"}}},
			want:    stringtest.LinesLF("k:", "  ? &x {a: b}", "  : c", "  k: *x"),
		},
		"AST with flow sequence as explicit key in sequence entry": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "- ? [a]\n  : c\n").AST()},
			decoded: map[string][]any{"k": {map[string]any{"[a]": "c"}}},
			want:    stringtest.LinesLF("k:", "- ? [a]", "  : c"),
		},
		"AST with flow sequence as explicit key in flow mapping": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "{? [a]: c}\n").AST()},
			decoded: map[string]any{"k": map[string]any{"[a]": "c"}},
			want:    "k: {? [a]: c}\n",
		},
		"AST with flow sequence as explicit key in flow mapping under key": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "k: {? [a]: c}\n").AST()},
			decoded: map[string]map[string]any{"k": {"k": map[string]any{"[a]": "c"}}},
			want:    stringtest.LinesLF("k:", "  k: {? [a]: c}"),
		},
		"AST with literal block as explicit key": {
			input:   yamltest.FirstDocument(t, "? |\n  a\n: c\n").AST(),
			decoded: map[string]string{"a\n": "c"},
			want:    stringtest.LinesLF(`"a\n": c`),
		},
		"AST with folded block as explicit key": {
			input:   yamltest.FirstDocument(t, "? >\n  a\n: c\n").AST(),
			decoded: map[string]string{"a\n": "c"},
			want:    stringtest.LinesLF(`"a\n": c`),
		},
		"AST with literal block as explicit key without a value": {
			input:   yamltest.FirstDocument(t, "? |\n  a\n").AST(),
			decoded: map[string]any{"a\n": nil},
			want:    stringtest.LinesLF(`"a\n":`),
		},
		"AST with flow mapping as explicit key": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "? {a: b}\n: c\n").AST()},
			decoded: map[string]any{"k": map[string]any{"map[a:b]": "c"}},
			want:    stringtest.LinesLF("k:", "  ? {a: b}", "  : c"),
		},
		"AST with flow sequence as explicit key without a value": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "? [a]\n").AST()},
			decoded: map[string]any{"k": map[string]any{"[a]": nil}},
			want:    stringtest.LinesLF("k:", "  ? [a]", "  :"),
		},
		"AST with tagged flow sequence as explicit key": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "? !t [a]\n: c\n").AST()},
			decoded: map[string]any{"k": map[string]any{"[a]": "c"}},
			want:    stringtest.LinesLF("k:", "  ? !t [a]", "  : c"),
		},
		"AST with flow sequence over two lines as explicit key": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "? [a,\n  b]\n: c\n").AST()},
			decoded: map[string]any{"k": map[string]any{"[a b]": "c"}},
			want:    stringtest.LinesLF("k:", "  ? [a, b]", "  : c"),
		},
		"AST with flow sequence as nested explicit key": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "x:\n  ? [a]\n  : c\n").AST()},
			decoded: map[string]any{"k": map[string]any{"x": map[string]any{"[a]": "c"}}},
			want:    stringtest.LinesLF("k:", "  x:", "    ? [a]", "    : c"),
		},
		"AST flow sequence as explicit key in a document node as a map value": {
			input:   map[string]any{"k": flowKeyFile.Docs[0]},
			decoded: map[string]any{"k": map[string]any{"[a]": "c"}},
			want:    stringtest.LinesLF("k:", "  ? [a]", "  : c"),
		},
		"AST with literal block as value of explicit key": {
			input:   yamltest.FirstDocument(t, "? a\n: |\n  x\n  y\nb: c\n").AST(),
			decoded: map[string]string{"a": "x\ny\n", "b": "c"},
			want:    stringtest.LinesLF("a: |", "  x", "  y", "b: c"),
		},
		"AST with literal block at the end": {
			input:   yamltest.FirstDocument(t, "a: |\n  x\n  y\n").AST(),
			decoded: map[string]string{"a": "x\ny\n"},
			want:    stringtest.LinesLF("a: |", "  x", "  y"),
		},
		"AST with literal block at the end as a map value": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "a: |\n  x\n  y\n").AST()},
			decoded: map[string]map[string]string{"k": {"a": "x\ny\n"}},
			want:    stringtest.LinesLF("k:", "  a: |", "    x", "    y"),
		},
		"AST with literal block below a comment line as a map value": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "a:\n  # d\n  |\n    b\n").AST()},
			decoded: map[string]map[string]string{"k": {"a": "b\n"}},
			want:    stringtest.LinesLF("k:", "  a: |", "    b"),
		},
		"AST with literal block below two comment lines as a map value": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "a:\n  # d\n  # d2\n  |\n    b\n").AST()},
			decoded: map[string]map[string]string{"k": {"a": "b\n"}},
			want:    stringtest.LinesLF("k:", "  a: |", "    b"),
		},
		"AST with folded block below two comment lines as a map value": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "a:\n  # d\n  # d2\n  >\n    b\n").AST()},
			decoded: map[string]map[string]string{"k": {"a": "b\n"}},
			want:    stringtest.LinesLF("k:", "  a: |", "    b"),
		},
		"AST with literal block below comment lines split by a blank line as a map value": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "a:\n  # d\n\n  # d2\n  |\n    b\n").AST()},
			decoded: map[string]map[string]string{"k": {"a": "b\n"}},
			want:    stringtest.LinesLF("k:", "  a: |", "    b"),
		},
		"AST with keep block below two comment lines as a map value": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "a:\n  # d\n  # d2\n  |+\n    b\n\n").AST()},
			decoded: map[string]map[string]string{"k": {"a": "b\n\n"}},
			want:    stringtest.LinesLF("k:", "  a: |+", "    b", ""),
		},
		"AST with literal block below two comment lines in a sequence as a map value": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "-\n  # d\n  # d2\n  |\n    b\n").AST()},
			decoded: map[string][]string{"k": {"b\n"}},
			want:    stringtest.LinesLF("k:", "- |", "  b"),
		},
		"AST with root literal block below two comment lines as a map value": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "# d\n# d2\n|\n  b\n").AST()},
			decoded: map[string]string{"k": "b\n"},
			want:    stringtest.LinesLF("k: |", "  b"),
		},
		"AST with scalar below a comment after the colon as a map value": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "a: # d\n  b\n").AST()},
			decoded: map[string]any{"k": map[string]any{"a": "b"}},
			want:    stringtest.LinesLF("k:", "  a: b"),
		},
		"AST with scalar below two comments after the colon as a map value": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "a: # d\n  # d2\n  b\n").AST()},
			decoded: map[string]any{"k": map[string]any{"a": "b"}},
			want:    stringtest.LinesLF("k:", "  a: b"),
		},
		"AST with literal block below a comment after the colon as a map value": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "a: # d\n  |\n    b\n").AST()},
			decoded: map[string]any{"k": map[string]any{"a": "b\n"}},
			want:    stringtest.LinesLF("k:", "  a: |", "    b"),
		},
		"AST with scalar below a comment after the colon before a pair as a map value": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "a: # d\n  b\nc: e\n").AST()},
			decoded: map[string]any{"k": map[string]any{"a": "b", "c": "e"}},
			want:    stringtest.LinesLF("k:", "  a: b", "  c: e"),
		},
		"AST with scalar below a comment after the colon after a pair as a map value": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "x: 1\na: # d\n  b\n").AST()},
			decoded: map[string]any{"k": map[string]any{"x": uint64(1), "a": "b"}},
			want:    stringtest.LinesLF("k:", "  x: 1", "  a: b"),
		},
		"AST with alias below a comment after the colon as a map value": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "x: &y 1\na: # d\n  *y\n").AST()},
			decoded: map[string]any{"k": map[string]any{"x": uint64(1), "a": uint64(1)}},
			want:    stringtest.LinesLF("k:", "  x: &y 1", "  a: *y"),
		},
		"AST with anchored scalar below a comment after the colon as a map value": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "a: # d\n  &x b\n").AST()},
			decoded: map[string]any{"k": map[string]any{"a": "b"}},
			want:    stringtest.LinesLF("k:", "  a: &x b"),
		},
		"AST with tagged scalar below a comment after the colon as a map value": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "a: # d\n  !t b\n").AST()},
			decoded: map[string]any{"k": map[string]any{"a": "b"}},
			want:    stringtest.LinesLF("k:", "  a: !t b"),
		},
		"AST with anchored block mapping below a comment after the colon as a map value": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "a: # d\n  &x\n  b: c\n").AST()},
			decoded: map[string]any{"k": map[string]any{"a": map[string]any{"b": "c"}}},
			want:    stringtest.LinesLF("k:", "  a: &x", "    b: c"),
		},
		"AST with anchored block sequence below a comment after the colon as a map value": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "a: # d\n  &x\n  - b\n").AST()},
			decoded: map[string]any{"k": map[string]any{"a": []any{"b"}}},
			want:    stringtest.LinesLF("k:", "  a: &x", "    - b"),
		},
		"AST with nested scalar below a comment after the colon as a map value": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "p:\n  a: # d\n    b\n").AST()},
			decoded: map[string]any{"k": map[string]any{"p": map[string]any{"a": "b"}}},
			want:    stringtest.LinesLF("k:", "  p:", "    a: b"),
		},
		"AST with scalar below a comment after the colon in a sequence as a map value": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "- a: # d\n    b\n").AST()},
			decoded: map[string]any{"k": []any{map[string]any{"a": "b"}}},
			want:    stringtest.LinesLF("k:", "- a: b"),
		},
		// A Source refuses a node at the column of its key, so go-yaml's
		// parser builds each tree with a flow or empty sequence there.
		"go-yaml AST with flow sequence at the key indent below a comment after the colon as a map value": {
			input:   map[string]any{"k": goYAMLBody(t, "a: # d\n[1]\n")},
			decoded: map[string]any{"k": map[string]any{"a": []any{uint64(1)}}},
			want:    stringtest.LinesLF("k:", "  a: [1]"),
		},
		"go-yaml AST with empty sequence at the key indent below a comment after the colon as a map value": {
			input:   map[string]any{"k": goYAMLBody(t, "a: # d\n[]\n")},
			decoded: map[string]any{"k": map[string]any{"a": []any{}}},
			want:    stringtest.LinesLF("k:", "  a: []"),
		},
		"go-yaml AST with flow sequence at the key indent below a comment after the colon before a pair as a map value": {
			input:   map[string]any{"k": goYAMLBody(t, "a: # d\n[1]\nc: e\n")},
			decoded: map[string]any{"k": map[string]any{"a": []any{uint64(1)}, "c": "e"}},
			want:    stringtest.LinesLF("k:", "  a: [1]", "  c: e"),
		},
		"AST with block sequence below a comment after the colon as a map value": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "a: # d\n  - b\n").AST()},
			decoded: map[string]any{"k": map[string]any{"a": []any{"b"}}},
			want:    stringtest.LinesLF("k:", "  a:", "    - b"),
		},
		"go-yaml AST with scalar below a comment after the colon as a map value": {
			input:   map[string]any{"k": goYAMLBody(t, "a: # d\n  b\n")},
			decoded: map[string]any{"k": map[string]any{"a": "b"}},
			want:    stringtest.LinesLF("k:", "  a: b"),
		},
		"go-yaml AST with scalar before a pair below a comment after the colon as a map value": {
			input:   map[string]any{"k": goYAMLBody(t, "a: # d\n  b\nc: e\n")},
			decoded: map[string]any{"k": map[string]any{"a": "b", "c": "e"}},
			want:    stringtest.LinesLF("k:", "  a: b", "  c: e"),
		},
		"go-yaml AST with anchored block mapping below a comment after the colon as a map value": {
			input:   map[string]any{"k": goYAMLBody(t, "a: # d\n  &x\n  b: c\n")},
			decoded: map[string]any{"k": map[string]any{"a": map[string]any{"b": "c"}}},
			want:    stringtest.LinesLF("k:", "  a: &x", "    b: c"),
		},
		"AST literal block": {
			input:   literal,
			decoded: "x\ny\n",
			want:    stringtest.LinesLF("|", "  x", "  y"),
		},
		"AST literal block as a map value": {
			input:   map[string]any{"k": literal},
			decoded: map[string]string{"k": "x\ny\n"},
			want:    stringtest.LinesLF("k: |", "  x", "  y"),
		},
		"AST with literal block as sequence entry at the end": {
			input:   yamltest.FirstDocument(t, "- |\n  x\n").AST(),
			decoded: []string{"x\n"},
			want:    stringtest.LinesLF("- |", "  x"),
		},
		"AST with literal block without a final line break": {
			input:   yamltest.FirstDocument(t, "a: |\n  x\n  y").AST(),
			decoded: map[string]string{"a": "x\ny"},
			want:    stringtest.LinesLF("a: |-", "  x", "  y"),
		},
		"AST with literal block with CRLF line breaks": {
			input:   yamltest.FirstDocument(t, "a: |\r\n  x\r\n\r\nb: c\r\n").AST(),
			decoded: map[string]string{"a": "x\n", "b": "c"},
			want:    stringtest.LinesLF("a: |", "  x", "", "b: c"),
		},
		"AST with folded block at the end": {
			input:   yamltest.FirstDocument(t, "a: >\n  x\n  y\n").AST(),
			decoded: map[string]string{"a": "x y\n"},
			want:    stringtest.LinesLF("a: |", "  x y"),
		},
		"AST with literal block with indentation indicator at the end": {
			input:   yamltest.FirstDocument(t, "a: |2\n   x\n").AST(),
			decoded: map[string]string{"a": " x\n"},
			want:    stringtest.LinesLF(`a: " x\n"`),
		},
		"AST with keep block before a key": {
			input:   yamltest.FirstDocument(t, "k: |+\n  x\n\n\nz: s\n").AST(),
			decoded: map[string]string{"k": "x\n\n\n", "z": "s"},
			want:    stringtest.LinesLF("k: |+", "  x", "  ", "", "z: s"),
		},
		"AST with keep block at the end": {
			input:   yamltest.FirstDocument(t, "k: |+\n  x\n\n\n").AST(),
			decoded: map[string]string{"k": "x\n\n\n"},
			want:    stringtest.LinesLF("k: |+", "  x", "  ", ""),
		},
		"AST with keep block before a key of the parent mapping": {
			input:   yamltest.FirstDocument(t, "a:\n  b: |+\n    x\n\n\nc: s\n").AST(),
			decoded: map[string]any{"a": map[string]any{"b": "x\n\n\n"}, "c": "s"},
			want:    stringtest.LinesLF("a:", "  b: |+", "    x", "    ", "", "c: s"),
		},
		"AST with keep block before a comment": {
			input:   yamltest.FirstDocument(t, "k: |+\n  x\n\n\n# c\nz: s\n").AST(),
			decoded: map[string]string{"k": "x\n\n\n", "z": "s"},
			want:    stringtest.LinesLF("k: |+", "  x", "  ", "", "z: s"),
		},
		"AST with keep block before an anchored key": {
			input:   yamltest.FirstDocument(t, "k: |+\n  x\n\n\n&a z: s\n").AST(),
			decoded: map[string]string{"k": "x\n\n\n", "z": "s"},
			want:    stringtest.LinesLF("k: |+", "  x", "  ", "", "&a z: s"),
		},
		"AST with keep block before an explicit key": {
			input:   map[string]any{"m": yamltest.FirstDocument(t, "k: |+\n  x\n\n\n? [z]\n: s\n").AST()},
			decoded: map[string]any{"m": map[string]any{"k": "x\n\n\n", "[z]": "s"}},
			want:    stringtest.LinesLF("m:", "  k: |+", "    x", "    ", "", "  ? [z]", "  : s"),
		},
		"AST with keep block before a sequence entry": {
			input:   yamltest.FirstDocument(t, "- |+\n  x\n\n\n- y\n").AST(),
			decoded: []string{"x\n\n\n", "y"},
			want:    stringtest.LinesLF("- |+", "  x", "", "", "- y"),
		},
		"AST with keep block before a mapping in a sequence entry": {
			input:   yamltest.FirstDocument(t, "- |+\n  x\n\n\n- a: 1\n").AST(),
			decoded: []any{"x\n\n\n", map[string]any{"a": uint64(1)}},
			want:    stringtest.LinesLF("- |+", "  x", "", "", "- a: 1"),
		},
		"AST with keep block in a mapping in a sequence entry": {
			input:   yamltest.FirstDocument(t, "- a: |+\n    x\n\n\n- b: 1\n").AST(),
			decoded: []map[string]any{{"a": "x\n\n\n"}, {"b": uint64(1)}},
			want:    stringtest.LinesLF("- a: |+", "    x", "    ", "", "- b: 1"),
		},
		"AST with keep block before a tagged empty key": {
			input:   yamltest.FirstDocument(t, "k: |+\n  x\n\n\n!!null : s\n").AST(),
			decoded: map[string]string{"k": "x\n\n\n", "": "s"},
			want:    stringtest.LinesLF("k: |+", "  x", "  ", "", "!!null null: s"),
		},
		"AST with keep block before a tagged empty key in a sequence entry": {
			input:   yamltest.FirstDocument(t, "- |+\n  x\n\n\n- !!null : s\n").AST(),
			decoded: []any{"x\n\n\n", map[string]any{"null": "s"}},
			want:    stringtest.LinesLF("- |+", "  x", "", "", "- !!null null: s"),
		},
		"AST with keep block with CRLF line breaks": {
			input:   yamltest.FirstDocument(t, "k: |+\r\n  x\r\n\r\n\r\nz: s\r\n").AST(),
			decoded: map[string]string{"k": "x\n\n\n", "z": "s"},
			want:    stringtest.LinesLF("k: |+", "  x", "  ", "", "z: s"),
		},
		"AST keep block from a mapping": {
			input:   keepLiteral,
			decoded: "x\n\n\n",
			want:    stringtest.LinesLF("|+", "  x", "  ", ""),
		},
		"AST keep block from a mapping as a map value": {
			input:   map[string]any{"q": keepLiteral},
			decoded: map[string]string{"q": "x\n\n\n"},
			want:    stringtest.LinesLF("q: |+", "  x", "  ", ""),
		},
		"AST mapping with keep block before a key of the parent mapping": {
			input:   keepParent.Values[0].Value,
			decoded: map[string]string{"b": "x\n\n\n"},
			want:    stringtest.LinesLF("b: |+", "  x", "  ", ""),
		},
		"AST sequence with keep block before a key of the parent sequence": {
			input:   keepSequence.Values[0],
			decoded: []string{"x\n\n\n"},
			want:    stringtest.LinesLF("- |+", "  x", "", ""),
		},
		"AST with keep block of a more indented line of spaces": {
			input:   yamltest.FirstDocument(t, "a: |+\n  x\n     \n").AST(),
			decoded: map[string]string{"a": "x\n   \n"},
			want:    stringtest.LinesLF(`a: "x\n   \n"`),
		},
		"AST with keep block of empty lines": {
			input:   yamltest.FirstDocument(t, "a: |+\n  \n\nb: c\n").AST(),
			decoded: map[string]string{"a": "\n\n", "b": "c"},
			want:    stringtest.LinesLF(`a: "\n\n"`, "b: c"),
		},
		"AST single-quoted line break in sequence": {
			input:   yamltest.FirstDocument(t, "- 'a\n\n  b'\n").AST(),
			decoded: []string{"a\nb"},
			want:    stringtest.LinesLF(`- "a\nb"`),
		},
		"AST single-quoted line break at the end in sequence": {
			input:   yamltest.FirstDocument(t, "- 'a\n\n  '\n").AST(),
			decoded: []string{"a\n"},
			want:    stringtest.LinesLF(`- "a\n"`),
		},
		"AST single-quoted line breaks at the end in sequence": {
			input:   yamltest.FirstDocument(t, "- 'a\n\n\n  '\n").AST(),
			decoded: []string{"a\n\n"},
			want:    stringtest.LinesLF(`- "a\n\n"`),
		},
		"AST single-quoted line break as a map value": {
			input:   yamltest.FirstDocument(t, "k: 'a\n\n  b'\n").AST(),
			decoded: map[string]string{"k": "a\nb"},
			want:    stringtest.LinesLF(`k: "a\nb"`),
		},
		"AST single-quoted line break with CRLF line breaks": {
			input:   yamltest.FirstDocument(t, "k: 'a\r\n\r\n  b'\r\n").AST(),
			decoded: map[string]string{"k": "a\nb"},
			want:    stringtest.LinesLF(`k: "a\nb"`),
		},
		"AST single-quoted line break and quote": {
			input:   yamltest.FirstDocument(t, "k: 'it''s\n\n  \"b\"'\n").AST(),
			decoded: map[string]string{"k": "it's\n\"b\""},
			want:    stringtest.LinesLF(`k: "it's\n\"b\""`),
		},
		"AST single-quoted line break under tag and anchor": {
			input:   yamltest.FirstDocument(t, "k: !!str &a 'a\n\n  b'\nl: *a\n").AST(),
			decoded: map[string]string{"k": "a\nb", "l": "a\nb"},
			want:    stringtest.LinesLF(`k: !!str &a "a\nb"`, "", "l: *a"),
		},
		"AST single-quoted line break in flow sequence": {
			input:   yamltest.FirstDocument(t, "k: ['a\n\n  b', c]\n").AST(),
			decoded: map[string][]string{"k": {"a\nb", "c"}},
			want:    stringtest.LinesLF(`k: ["a\nb", c]`),
		},
		"AST single-quoted line break in explicit key": {
			input:   yamltest.FirstDocument(t, "? 'a\n\n  b'\n: c\n").AST(),
			decoded: map[string]string{"a\nb": "c"},
			want:    stringtest.LinesLF(`"a\nb": c`),
		},
		"AST single-quoted line break in explicit key in flow mapping": {
			input:   yamltest.FirstDocument(t, "{? 'a\n\n  b' : c}\n").AST(),
			decoded: map[string]string{"a\nb": "c"},
			want:    stringtest.LinesLF(`{? "a\nb": c}`),
		},
		"AST string with single-quoted line break": {
			input:   yamltest.FirstDocument(t, "'a\n\n  b'\n").AST(),
			decoded: "a\nb",
			want:    stringtest.LinesLF(`"a\nb"`),
		},
		"AST string with single-quoted line break in a map": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "'a\n\n  b'\n").AST()},
			decoded: map[string]string{"k": "a\nb"},
			want:    stringtest.LinesLF(`k: "a\nb"`),
		},
		"AST string of a program with a final line break": {
			input:   ast.String(token.New("a\n", "a\n", &token.Position{Line: 1, Column: 1, IndentNum: 2})),
			decoded: "a\n",
			want:    stringtest.LinesLF("|", "  a"),
		},
		"AST folded single-quoted string without line break": {
			input:   yamltest.FirstDocument(t, "k: 'a\n  b'\n").AST(),
			decoded: map[string]string{"k": "a b"},
			want:    stringtest.LinesLF("k: 'a b'"),
		},
		"AST plain line break in flow sequence": {
			input:   yamltest.FirstDocument(t, "k: [a\n\n  b, c]\n").AST(),
			decoded: map[string][]string{"k": {"a\nb", "c"}},
			want:    stringtest.LinesLF(`k: ["a\nb", c]`),
		},
		"AST plain line break in root flow sequence": {
			input:   yamltest.FirstDocument(t, "[a\n\n  b]\n").AST(),
			decoded: []string{"a\nb"},
			want:    stringtest.LinesLF(`["a\nb"]`),
		},
		"AST plain line break in flow mapping": {
			input:   yamltest.FirstDocument(t, "k: {a: a\n\n  b, b: c}\n").AST(),
			decoded: map[string]map[string]string{"k": {"a": "a\nb", "b": "c"}},
			want:    stringtest.LinesLF(`k: {a: "a\nb", b: c}`),
		},
		"AST plain line break in explicit key in flow mapping": {
			input:   yamltest.FirstDocument(t, "{? a\n\n  b : c}\n").AST(),
			decoded: map[string]string{"a\nb": "c"},
			want:    stringtest.LinesLF(`{? "a\nb": c}`),
		},
		"AST plain line break in flow sequence as explicit key": {
			input:   yamltest.FirstDocument(t, "? [a\n\n  b]\n: c\n").AST(),
			decoded: map[[1]string]string{{"a\nb"}: "c"},
			want:    stringtest.LinesLF(`? ["a\nb"]`, ": c"),
		},
		"AST plain line break in nested flow collection": {
			input:   yamltest.FirstDocument(t, "- [a, {b: c\n\n  d}]\n").AST(),
			decoded: [][]any{{"a", map[string]any{"b": "c\nd"}}},
			want:    stringtest.LinesLF(`- [a, {b: "c\nd"}]`),
		},
		"AST plain line break under tag and anchor in flow sequence": {
			input:   yamltest.FirstDocument(t, "[!!str &a a\n\n  b, *a]\n").AST(),
			decoded: []string{"a\nb", "a\nb"},
			want:    stringtest.LinesLF(`[!!str &a "a\nb", *a]`),
		},
		"AST plain line break with CRLF line breaks in flow sequence": {
			input:   yamltest.FirstDocument(t, "[a\r\n\r\n  b]\r\n").AST(),
			decoded: []string{"a\nb"},
			want:    stringtest.LinesLF(`["a\nb"]`),
		},
		"AST plain line break in flow sequence in a map": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "[a\n\n  b]\n").AST()},
			decoded: map[string][]string{"k": {"a\nb"}},
			want:    stringtest.LinesLF(`k: ["a\nb"]`),
		},
		"AST plain line break in block sequence": {
			input:   yamltest.FirstDocument(t, "- a\n\n  b\n").AST(),
			decoded: []string{"a\nb"},
			want:    stringtest.LinesLF("- |-", "  a", "  b"),
		},
		"AST comment on a single-quoted key with a quote above a mapping": {
			input:   yamltest.FirstDocument(t, "'it''s': # c\n  a: 1\n").AST(),
			decoded: map[string]map[string]int{"it's": {"a": 1}},
			want:    stringtest.LinesLF("'it''s':", "  a: 1"),
		},
		"AST comment on a single-quoted key with a quote at the end above a sequence": {
			input:   yamltest.FirstDocument(t, "'a''': # c\n  - 1\n").AST(),
			decoded: map[string][]int{"a'": {1}},
			want:    stringtest.LinesLF("'a''':", "  - 1"),
		},
		"AST comment on a single-quoted key with a quote in a sequence": {
			input:   yamltest.FirstDocument(t, "- 'it''s': # c\n    a: 1\n").AST(),
			decoded: []map[string]map[string]int{{"it's": {"a": 1}}},
			want:    stringtest.LinesLF("- 'it''s':", "    a: 1"),
		},
		"AST comment on an anchored key above a mapping": {
			input:   yamltest.FirstDocument(t, "&x a: # c\n  b: 1\nc: *x\n").AST(),
			decoded: map[string]any{"a": map[string]any{"b": uint64(1)}, "c": "a"},
			want:    stringtest.LinesLF("&x a:", "  b: 1", "c: *x"),
		},
		"AST comment on a tagged key above a sequence": {
			input:   yamltest.FirstDocument(t, "!!str 1: # c\n  - b\n").AST(),
			decoded: map[any]any{"1": []any{"b"}},
			want:    stringtest.LinesLF("!!str 1:", "  - b"),
		},
		"AST comment on an item of a flow sequence": {
			input:   yamltest.FirstDocument(t, "k: [a # x\n  , 1]\n").AST(),
			decoded: map[string][]any{"k": {"a", uint64(1)}},
			want:    stringtest.LinesLF("k: [a, 1]"),
		},
		"AST comment on a quoted item of a flow sequence": {
			input:   yamltest.FirstDocument(t, "k: ['a' # x\n  , 1]\n").AST(),
			decoded: map[string][]any{"k": {"a", uint64(1)}},
			want:    stringtest.LinesLF("k: ['a', 1]"),
		},
		"AST comment on the last item of a root flow sequence": {
			input:   yamltest.FirstDocument(t, "[1 # c\n]\n").AST(),
			decoded: []int{1},
			want:    stringtest.LinesLF("[1]"),
		},
		"AST comment above a quoted item of a flow sequence": {
			input:   yamltest.FirstDocument(t, "k: [1,\n  # h\n  'a\n\n  b', 1]\n").AST(),
			decoded: map[string][]any{"k": {uint64(1), "a\nb", uint64(1)}},
			want:    stringtest.LinesLF(`k: [1, "a\nb", 1]`),
		},
		"AST comment on a value of a flow mapping": {
			input:   yamltest.FirstDocument(t, "k: {a: a # x\n  , b: 1}\n").AST(),
			decoded: map[string]map[string]any{"k": {"a": "a", "b": uint64(1)}},
			want:    stringtest.LinesLF("k: {a: a, b: 1}"),
		},
		"AST comment on a key of a flow mapping": {
			input:   yamltest.FirstDocument(t, "k: {a # x\n  : 1}\n").AST(),
			decoded: map[string]map[string]int{"k": {"a": 1}},
			want:    stringtest.LinesLF("k: {a: 1}"),
		},
		"AST comment on an explicit key of a flow mapping": {
			input:   yamltest.FirstDocument(t, "{? a # x\n  : 1}\n").AST(),
			decoded: map[string]int{"a": 1},
			want:    stringtest.LinesLF("{? a: 1}"),
		},
		"AST comment lines in a flow mapping": {
			input:   yamltest.FirstDocument(t, "k: {\n  # h\n  a: 1,\n  # h2\n  b: 2\n  # f\n  }\n").AST(),
			decoded: map[string]map[string]int{"k": {"a": 1, "b": 2}},
			want:    stringtest.LinesLF("k: {a: 1, b: 2}"),
		},
		"AST comments on nested flow collections": {
			input:   yamltest.FirstDocument(t, "[[1] # x\n  , {a: 1} # y\n  , 2]\n").AST(),
			decoded: []any{[]any{uint64(1)}, map[string]any{"a": uint64(1)}, uint64(2)},
			want:    stringtest.LinesLF("[[1], {a: 1}, 2]"),
		},
		"AST comments on anchor, alias, and tag in a flow sequence": {
			input:   yamltest.FirstDocument(t, "[&a 1 # x\n  , *a # y\n  , !!str 2 # z\n  ]\n").AST(),
			decoded: []any{uint64(1), uint64(1), "2"},
			want:    stringtest.LinesLF("[&a 1, *a, !!str 2]"),
		},
		"AST comment in a flow sequence as an explicit key": {
			input:   yamltest.FirstDocument(t, "? [a # x\n  ]\n: c\n").AST(),
			decoded: map[[1]string]string{{"a"}: "c"},
			want:    stringtest.LinesLF("? [a]", ": c"),
		},
		"AST comment in a flow sequence in a map": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "[a # x\n  , 1]\n").AST()},
			decoded: map[string][]any{"k": {"a", uint64(1)}},
			want:    stringtest.LinesLF("k: [a, 1]"),
		},
		// A comment line of a block collection can end above a blank line.
		"AST blank line between comment and key": {
			input:   yamltest.FirstDocument(t, "a: 1\n# c\n\nb: 2\n").AST(),
			decoded: map[string]int{"a": 1, "b": 2},
			want:    stringtest.LinesLF("a: 1", "", "b: 2"),
		},
		"AST with explicit key as a map value": {
			input:   map[string]any{"k": explicitKey},
			decoded: map[string]map[string]string{"k": {"a": "c"}},
			want:    stringtest.LinesLF("k:", "  a: c"),
		},
		"AST alias as key": {
			input:   aliasKey,
			decoded: map[string]string{"x": "k", "k": "c"},
			want:    stringtest.LinesLF("x: &a k", "*a : c"),
		},
		"AST anchor on empty key": {
			input:   yamltest.FirstDocument(t, "&a : c\nd: *a\n").AST(),
			decoded: map[any]any{nil: "c", "d": nil},
			want:    stringtest.LinesLF("&a null: c", "d: *a"),
		},
		"AST custom tag and anchor on empty key": {
			input:   yamltest.FirstDocument(t, "x: 1\n\n!t &a : c\n").AST(),
			decoded: map[any]any{"x": uint64(1), nil: "c"},
			want:    stringtest.LinesLF("x: 1", "", "&a null: c"),
		},
		"AST map tag on empty key": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "!!map : c\n").AST()},
			decoded: map[string]map[any]string{"k": {nil: "c"}},
			want:    stringtest.LinesLF("k:", "  null: c"),
		},
		"AST string tag and anchor on empty key": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "!!str &a : c\n").AST()},
			decoded: map[string]map[string]string{"k": {"": "c"}},
			want:    stringtest.LinesLF("k:", `  !!str &a "": c`),
		},
		"AST string tag and anchor on empty key in sequence": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "- !!str &a : c\n").AST()},
			decoded: map[string][]map[string]string{"k": {{"": "c"}}},
			want:    stringtest.LinesLF("k:", `- !!str &a "": c`),
		},
		"AST binary tag and anchor on empty key": {
			input:   yamltest.FirstDocument(t, "!!binary &a : c\n").AST(),
			decoded: map[string]string{"": "c"},
			want:    stringtest.LinesLF(`!!binary &a "": c`),
		},
		"AST anchor on empty key in flow mapping": {
			input:   yamltest.FirstDocument(t, "{&a : c, d: *a}\n").AST(),
			decoded: map[any]any{nil: "c", "d": nil},
			want:    stringtest.LinesLF("{&a null: c, d: *a}"),
		},
		"AST anchor on empty key in flow mapping as a map value": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "{&a : c}\n").AST()},
			decoded: map[string]map[any]string{"k": {nil: "c"}},
			want:    stringtest.LinesLF("k: {&a null: c}"),
		},
		"AST anchor on empty explicit key in flow mapping": {
			input:   yamltest.FirstDocument(t, "{? &a : c}\n").AST(),
			decoded: map[any]string{nil: "c"},
			want:    stringtest.LinesLF("{? &a null: c}"),
		},
		"AST custom tag and anchor on empty explicit key in flow mapping": {
			input:   yamltest.FirstDocument(t, "{? !t &a : c}\n").AST(),
			decoded: map[any]string{nil: "c"},
			want:    stringtest.LinesLF("{? &a null: c}"),
		},
		"AST anchor on empty key in single pair of flow sequence": {
			input:   yamltest.FirstDocument(t, "[&a : c]\n").AST(),
			decoded: []map[any]string{{nil: "c"}},
			want:    stringtest.LinesLF("[{&a null: c}]"),
		},
		"AST string tag and anchor on empty key in flow mapping": {
			input:   yamltest.FirstDocument(t, "{!!str &a : c}\n").AST(),
			decoded: map[string]string{"": "c"},
			want:    stringtest.LinesLF(`{!!str &a "": c}`),
		},
		"AST alias as key as a map value": {
			input:   map[string]any{"k": aliasKey},
			decoded: map[string]map[string]string{"k": {"x": "k", "k": "c"}},
			want:    stringtest.LinesLF("k:", "  x: &a k", "  *a : c"),
		},
		"AST alias as key in a map of mapping nodes": {
			input:   map[string]*ast.MappingNode{"k": aliasKeyMapping},
			decoded: map[string]map[string]string{"k": {"x": "k", "k": "c"}},
			want:    stringtest.LinesLF("k:", "  x: &a k", "  *a : c"),
		},
		"AST alias as key in a field of type ast.Node": {
			input: struct {
				Node ast.Node `yaml:"node"`
			}{Node: aliasKey},
			decoded: map[string]map[string]string{"node": {"x": "k", "k": "c"}},
			want:    stringtest.LinesLF("node:", "  x: &a k", "  *a : c"),
		},
		"AST alias as key in a document node as a map value": {
			input:   map[string]any{"k": aliasKeyFile.Docs[0]},
			decoded: map[string]map[string]string{"k": {"x": "k", "k": "c"}},
			want:    stringtest.LinesLF("k:", "  x: &a k", "  *a : c"),
		},
		"AST alias as key under a tag as a map value": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "--- !!map\nx: &a k\n*a : c\n").AST()},
			decoded: map[string]map[string]string{"k": {"x": "k", "k": "c"}},
			want:    stringtest.LinesLF("k: !!map", "  x: &a k", "  *a : c"),
		},
		"AST alias as key under an anchor as a map value": {
			input:   map[string]any{"k": yamltest.FirstDocument(t, "--- &m\nx: &a k\n*a : c\n").AST()},
			decoded: map[string]map[string]string{"k": {"x": "k", "k": "c"}},
			want:    stringtest.LinesLF("k: &m", "  x: &a k", "  *a : c"),
		},
		"AST alias as key in the value of a mapping value node as a map value": {
			input:   map[string]any{"k": aliasEntries.Values[0]},
			decoded: map[string]map[string]map[string]string{"k": {"y": {"x": "k", "k": "c"}}},
			want:    stringtest.LinesLF("k:", "  y:", "    x: &a k", "    *a : c"),
		},
		"AST alias as key in the value of a mapping key node as a map value": {
			input:   map[string]any{"k": aliasKeyEntries.Values[0].Key},
			decoded: map[string]any{"k": map[string]any{"map[k:c x:k]": nil}},
			want:    stringtest.LinesLF("k:", "  ? {x: &a k, *a : c}", "  :"),
		},
		"AST alias as key in the value of a mapping key node under flow style": {
			input:   map[string]any{"k": aliasKeyEntries.Values[0].Key},
			decoded: map[string]any{"k": map[string]any{"map[k:c x:k]": nil}},
			opts:    []encoder.Option{flow},
			want:    stringtest.LinesLF("{k: {? {x: &a k, *a : c}: null}}"),
		},
		"AST alias as explicit key": {
			input:   aliasExplicitKey,
			decoded: map[string]string{"x": "k", "k": "c"},
			want:    stringtest.LinesLF("x: &a k", "*a : c"),
		},
		"AST alias as explicit key as a map value": {
			input:   map[string]any{"k": aliasExplicitKey},
			decoded: map[string]map[string]string{"k": {"x": "k", "k": "c"}},
			want:    stringtest.LinesLF("k:", "  x: &a k", "  *a : c"),
		},
		"AST tagged alias as key": {
			input:   yamltest.FirstDocument(t, "x: &a k\n!!str *a : c\n").AST(),
			decoded: map[string]string{"x": "k", "k": "c"},
			want:    stringtest.LinesLF("x: &a k", "!!str *a : c"),
		},
		"AST alias as key in flow mapping": {
			input:   aliasFlowKey,
			decoded: map[string]any{"x": "k", "y": map[string]any{"k": "c"}},
			want:    stringtest.LinesLF("x: &a k", "y: {*a : c}"),
		},
		"AST alias as key in flow mapping as a map value": {
			input:   map[string]any{"k": aliasFlowKey},
			decoded: map[string]any{"k": map[string]any{"x": "k", "y": map[string]any{"k": "c"}}},
			want:    stringtest.LinesLF("k:", "  x: &a k", "  y: {*a : c}"),
		},
		"AST alias as key in flow mapping in a sequence": {
			input:   yamltest.FirstDocument(t, "- &a k\n- {*a : c}\n").AST(),
			decoded: []any{"k", map[string]any{"k": "c"}},
			want:    stringtest.LinesLF("- &a k", "- {*a : c}"),
		},
		"AST alias as key in nested mapping": {
			input:   yamltest.FirstDocument(t, "x: &a k\ny:\n  *a : c\n").AST(),
			decoded: map[string]any{"x": "k", "y": map[string]any{"k": "c"}},
			want:    stringtest.LinesLF("x: &a k", "y:", "  *a : c"),
		},
		"marshaled explicit key in flow mapping": {
			input:   map[string]rawYAML{"k": "{? a : c}\n"},
			decoded: map[string]map[string]string{"k": {"a": "c"}},
			want:    stringtest.LinesLF("k: {? a: c}"),
		},
		"marshaled literal block as explicit key under key": {
			input:   map[string]rawYAML{"k": "? |\n  a\n  b\n: c\n"},
			decoded: map[string]map[string]string{"k": {"a\nb\n": "c"}},
			want:    stringtest.LinesLF(`k:`, `  "a\nb\n": c`),
		},
		"marshaled literal block under explicit key in sequence at indent 1": {
			input:   []rawYAML{"? a\n: |-\n  x\n  y\n"},
			decoded: []map[string]string{{"a": "x\ny"}},
			opts:    []encoder.Option{encoder.WithIndent(1)},
			want:    stringtest.LinesLF("- a: |-", "   x", "   y"),
		},
		"marshaled literal block in marshaled sequence under key": {
			input:   map[string]rawYAML{"k": "- |\n  x\n  y\n"},
			decoded: map[string][]string{"k": {"x\ny\n"}},
			want:    stringtest.LinesLF("k:", "- |", "  x", "  y"),
		},
		"marshaled literal block in marshaled mapping in sequence under IndentSequence": {
			input:   map[string][]rawYAML{"a": {"k: |-\n  x\n    y\n"}},
			decoded: map[string][]map[string]string{"a": {{"k": "x\n  y"}}},
			opts:    []encoder.Option{encoder.WithIndentSequence(true)},
			want:    stringtest.LinesLF("a:", "  - k: |-", "      x", "        y"),
		},
		"marshaled literal block of uneven lines in nested sequence": {
			input:   map[string]map[string][]rawYAML{"a": {"b": {"|-\n  x\n    y\n"}}},
			decoded: map[string]map[string][]string{"a": {"b": {"x\n  y"}}},
			want:    stringtest.LinesLF("a:", "  b:", "  - |-", "    x", "      y"),
		},
		"marshaled literal block of uneven lines in sequence under Pretty": {
			input:   []rawYAML{"|-\n  x\n    y\n  z\n"},
			decoded: []string{"x\n  y\nz"},
			opts:    []encoder.Option{encoder.Pretty()},
			want:    stringtest.LinesLF("- |-", "  x", "    y", "  z"),
		},
		"marshaled literal block of uneven lines in sequence of sequence": {
			input:   [][]rawYAML{{"|-\n x\n  y\n"}},
			decoded: [][]string{{"x\n y"}},
			want:    stringtest.LinesLF("- - |-", "    x", "     y"),
		},
		"marshaled literal block of uneven lines with tag in nested sequence": {
			input:   map[string]map[string][]rawYAML{"a": {"b": {"!!str |-\n  x\n    y\n"}}},
			decoded: map[string]map[string][]string{"a": {"b": {"x\n  y"}}},
			want:    stringtest.LinesLF("a:", "  b:", "  - !!str |-", "    x", "      y"),
		},
		"marshaled literal block of uneven lines with anchor in sequence under IndentSequence": {
			input:   map[string][]rawYAML{"a": {"&x |-\n  x\n    y\n"}},
			decoded: map[string][]string{"a": {"x\n  y"}},
			opts:    []encoder.Option{encoder.WithIndentSequence(true)},
			want:    stringtest.LinesLF("a:", "  - &x |-", "    x", "      y"),
		},
		"marshaled literal block of even lines in nested sequence": {
			input:   map[string]map[string][]rawYAML{"a": {"b": {"|-\n  x\n  y\n"}}},
			decoded: map[string]map[string][]string{"a": {"b": {"x\ny"}}},
			want:    stringtest.LinesLF("a:", "  b:", "  - |-", "    x", "    y"),
		},
		"marshaled literal block of indented line in sequence at indent 1": {
			input:   map[string][]rawYAML{"a": {"|-\n  x\n   y\n"}},
			decoded: map[string][]string{"a": {"x\n y"}},
			opts:    []encoder.Option{encoder.WithIndent(1)},
			want:    stringtest.LinesLF("a:", `- "x\n y"`),
		},
		"marshaled literal block with indentation indicator in sequence under Pretty": {
			input:   []rawYAML{"|2-\n   x\n"},
			decoded: []string{" x"},
			opts:    []encoder.Option{encoder.Pretty()},
			want:    stringtest.LinesLF(`- " x"`),
		},
		"marshaled folded block under nested key": {
			input:   map[string]map[string]rawYAML{"a": {"k": ">\n  x\n  y\n"}},
			decoded: map[string]map[string]string{"a": {"k": "x y\n"}},
			want:    stringtest.LinesLF("a:", "  k: |", "    x y"),
		},
		"marshaled literal block with indentation indicator": {
			input:   map[string]rawYAML{"k": "|2\n   x\n"},
			decoded: map[string]string{"k": " x\n"},
			want:    stringtest.LinesLF(`k: " x\n"`),
		},
		"marshaled literal block that keeps its final line breaks under nested key": {
			input:   map[string]map[string]rawYAML{"a": {"k": "|+\n  x\n\n\n"}},
			decoded: map[string]map[string]string{"a": {"k": "x\n\n\n"}},
			want:    stringtest.LinesLF("a:", "  k: |+", "    x", "    ", ""),
		},
		"marshaled literal block that keeps its final line breaks before key": {
			input:   rawYAML("k: |+\n  x\n\n\nz: s\n"),
			decoded: map[string]string{"k": "x\n\n\n", "z": "s"},
			want:    stringtest.LinesLF("k: |+", "  x", "  ", "", "z: s"),
		},
		"marshaled literal block that keeps one blank line before key": {
			input:   rawYAML("k: |+\n  x\n\nz: s\n"),
			decoded: map[string]string{"k": "x\n\n", "z": "s"},
			want:    stringtest.LinesLF("k: |+", "  x", "", "z: s"),
		},
		"marshaled literal block that keeps its final line breaks before key of outer mapping": {
			input:   rawYAML("a:\n  k: |+\n    x\n\n\nz: s\n"),
			decoded: map[string]any{"a": map[string]any{"k": "x\n\n\n"}, "z": "s"},
			want:    stringtest.LinesLF("a:", "  k: |+", "    x", "    ", "", "z: s"),
		},
		"marshaled literal block that keeps its final line breaks before comment and key": {
			input:   rawYAML("k: |+\n  x\n\n# c\n\nz: s\n"),
			decoded: map[string]string{"k": "x\n\n", "z": "s"},
			want:    stringtest.LinesLF("k: |+", "  x", "", "z: s"),
		},
		"marshaled literal block that keeps its final line breaks before explicit key": {
			input:   rawYAML("k: |+\n  x\n\n\n? z\n: s\n"),
			decoded: map[string]string{"k": "x\n\n\n", "z": "s"},
			want:    stringtest.LinesLF("k: |+", "  x", "  ", "", "z: s"),
		},
		"marshaled literal block that keeps its final line breaks in sequence before explicit key": {
			input:   rawYAML("- k: |+\n    x\n\n\n- ? z\n  : s\n"),
			decoded: []map[string]string{{"k": "x\n\n\n"}, {"z": "s"}},
			want:    stringtest.LinesLF("- k: |+", "    x", "    ", "", "- z: s"),
		},
		"marshaled double-quoted literal block that keeps its final line breaks before explicit key": {
			input:   rawYAML("k: |2+\n    x\n\n\n? z\n: s\n"),
			decoded: map[string]string{"k": "  x\n\n\n", "z": "s"},
			want:    stringtest.LinesLF(`k: "  x\n\n\n"`, "", "z: s"),
		},
		"marshaled literal block that keeps its final line breaks in sequence before key": {
			input:   rawYAML("- k: |+\n    x\n\n\n- z: s\n"),
			decoded: []map[string]string{{"k": "x\n\n\n"}, {"z": "s"}},
			want:    stringtest.LinesLF("- k: |+", "    x", "    ", "", "- z: s"),
		},
		"marshaled literal block that keeps its final line breaks as sequence entry before mapping entry": {
			input:   rawYAML("- |+\n  x\n\n\n- k: s\n"),
			decoded: []any{"x\n\n\n", map[string]any{"k": "s"}},
			want:    stringtest.LinesLF("- |+", "  x", "", "", "- k: s"),
		},
		"marshaled literal block that keeps its final line breaks as sequence entry before key of outer mapping": {
			input:   rawYAML("a:\n- |+\n  x\n\n\nb: s\n"),
			decoded: map[string]any{"a": []any{"x\n\n\n"}, "b": "s"},
			want:    stringtest.LinesLF("a:", "- |+", "  x", "", "", "b: s"),
		},
		"marshaled literal block that keeps its final line breaks as nested sequence entry before mapping entry": {
			input:   rawYAML("k:\n  - |+\n    x\n\n\n  - z: s\n"),
			decoded: map[string]any{"k": []any{"x\n\n\n", map[string]any{"z": "s"}}},
			want:    stringtest.LinesLF("k:", "  - |+", "    x", "", "", "  - z: s"),
		},
		"marshaled literal block that keeps its final line breaks as sequence entry before explicit key": {
			input:   rawYAML("- |+\n  x\n\n\n- ? z\n  : s\n"),
			decoded: []any{"x\n\n\n", map[string]any{"z": "s"}},
			want:    stringtest.LinesLF("- |+", "  x", "", "", "- z: s"),
		},
		"marshaled literal block that keeps its final line breaks before blank line in sequence entry": {
			input:   rawYAML("- |+\n  x\n\n-\n\n  z: s\n"),
			decoded: []any{"x\n\n", map[string]any{"z": "s"}},
			want:    stringtest.LinesLF("- |+", "  x", "", "- z: s"),
		},
		"marshaled literal block that keeps its final line breaks before empty sequence and mapping entry": {
			input:   rawYAML("- |+\n  x\n\n- []\n\n- z: s\n"),
			decoded: []any{"x\n\n", []any{}, map[string]any{"z": "s"}},
			want:    stringtest.LinesLF("- |+", "  x", "", "- []", "", "- z: s"),
		},
		"marshaled literal block that keeps its final line breaks before empty mapping and mapping entry": {
			input:   rawYAML("- |+\n  x\n\n- {}\n\n- z: s\n"),
			decoded: []any{"x\n\n", map[string]any{}, map[string]any{"z": "s"}},
			want:    stringtest.LinesLF("- |+", "  x", "", "- {}", "", "- z: s"),
		},
		"marshaled literal block that keeps its final line breaks before integer and mapping entry": {
			input:   rawYAML("- |+\n  x\n\n- 1\n\n- z: s\n"),
			decoded: []any{"x\n\n", uint64(1), map[string]any{"z": "s"}},
			want:    stringtest.LinesLF("- |+", "  x", "", "- 1", "", "- z: s"),
		},
		"marshaled literal block that keeps its final line breaks at end of explicit key": {
			input: rawYAML("? - |+\n    x\n\n:\n\n  z: s\n"),
			decoded: yaml.MapSlice{
				{Key: []any{"x\n\n"}, Value: map[string]any{"z": "s"}},
			},
			want: stringtest.LinesLF("? ", "  - |+", "    x", "", ":", "", "  z: s"),
		},
		"marshaled literal block that keeps its final line breaks before mapping entry in explicit key": {
			input: rawYAML("? - |+\n    x\n\n  - z: s\n: 1\n"),
			decoded: yaml.MapSlice{
				{Key: []any{"x\n\n", map[string]any{"z": "s"}}, Value: uint64(1)},
			},
			want: stringtest.LinesLF("? ", "  - |+", "    x", "", "  - z: s", ": 1"),
		},
		"marshaled literal block that keeps its final line breaks before explicit key with mapping value": {
			input:   rawYAML("- |+\n  x\n\n- ? [a]\n  :\n\n    z: s\n"),
			decoded: []any{"x\n\n", map[string]any{"[a]": map[string]any{"z": "s"}}},
			want:    stringtest.LinesLF("- |+", "  x", "", "- ? [a]", "  :", "", "    z: s"),
		},
		"marshaled folded block that keeps its final line breaks before key": {
			input:   rawYAML("k: >+\n  x\n\n\nz: s\n"),
			decoded: map[string]string{"k": "x\n\n\n", "z": "s"},
			want:    stringtest.LinesLF("k: |+", "  x", "  ", "", "z: s"),
		},
		"marshaled anchored literal block that keeps its final line breaks before key": {
			input:   rawYAML("m: &m |+\n  x\n\nv:\n  a: *m\n  b: s\n"),
			decoded: map[string]any{"m": "x\n\n", "v": map[string]any{"a": "x\n\n", "b": "s"}},
			want:    stringtest.LinesLF("m: &m |+", "  x", "", "v:", "  a: *m", "  b: s"),
		},
		"marshaled tagged literal block that keeps its final line breaks before key": {
			input:   rawYAML("k: !!str |+\n  x\n\n\nz: s\n"),
			decoded: map[string]string{"k": "x\n\n\n", "z": "s"},
			want:    stringtest.LinesLF("k: !!str |+", "  x", "  ", "", "z: s"),
		},
		"marshaled double-quoted literal block that keeps its final line breaks before key": {
			input:   rawYAML("k: |2+\n    x\n\n\nz: s\n"),
			decoded: map[string]string{"k": "  x\n\n\n", "z": "s"},
			want:    stringtest.LinesLF(`k: "  x\n\n\n"`, "", "z: s"),
		},
		"marshaled commented literal block that keeps its final line breaks before key": {
			input:   rawYAML("k: |+\n  x\n\n\nz: s\n"),
			decoded: map[string]string{"k": "x\n\n\n", "z": "s"},
			want:    stringtest.LinesLF(`k: "x\n\n\n" #lc`, "", "z: s"),
			opts:    []encoder.Option{encoder.WithYAMLComments(yaml.CommentMap{"$.k": {yaml.LineComment("lc")}})},
		},
		"marshaled clipped literal block before blank lines and key": {
			input:   rawYAML("k: |\n  x\n\n\nz: s\n"),
			decoded: map[string]string{"k": "x\n", "z": "s"},
			want:    stringtest.LinesLF("k: |", "  x", "", "z: s"),
		},
		"marshaled literal block that keeps its final line breaks at top level": {
			input:   rawYAML("|+\n  x\n\n"),
			decoded: rawYAML("x\n\n"),
			want:    stringtest.LinesLF("|+", "  x", ""),
		},
		"marshaled literal block of one line": {
			input:   map[string]map[string]rawYAML{"a": {"k": "|-\n  x\n"}},
			decoded: map[string]map[string]string{"a": {"k": "x"}},
			want:    stringtest.LinesLF("a:", "  k: x"),
		},
		"marshaled literal block of one line that reads as a mapping": {
			input:   map[string]rawYAML{"k": "|-\n  a: b\n"},
			decoded: map[string]string{"k": "a: b"},
			want:    stringtest.LinesLF(`k: "a: b"`),
		},
		"marshaled literal block of lines that go-yaml quotes as a Go string": {
			input:   map[string]rawYAML{"k": "|-\n  a: b\n  c\n"},
			decoded: map[string]string{"k": "a: b\nc"},
			want:    stringtest.LinesLF("k: |-", "  a: b", "  c"),
		},
		"marshaled literal block of one line that reads as a bool": {
			input:   []rawYAML{"|-\n  true\n"},
			decoded: []string{"true"},
			want:    stringtest.LinesLF(`- "true"`),
		},
		"marshaled literal block of one line in flow mapping": {
			input:   map[string]rawYAML{"k": "|-\n  x\n"},
			decoded: map[string]string{"k": "x"},
			opts:    []encoder.Option{flow},
			want:    stringtest.LinesLF(`{k: "x"}`),
		},
		"marshaled literal block with a space at the start": {
			input:   map[string]map[string]rawYAML{"a": {"k": "|2-\n   x\n  y\n"}},
			decoded: map[string]map[string]string{"a": {"k": " x\ny"}},
			want:    stringtest.LinesLF("a:", `  k: " x\ny"`),
		},
		"plain string": {
			input: map[string]string{"k": "a-b ?c"},
			want:  "k: a-b ?c\n",
		},
		"large float with an exponent": {
			input: map[string]float64{"k": 1e6},
			want:  stringtest.LinesLF("k: 1.0e+06"),
		},
		"small float with an exponent": {
			input: map[string]float64{"k": 0.00001},
			want:  stringtest.LinesLF("k: 1.0e-05"),
		},
		"negative float with an exponent": {
			input: map[string]float64{"k": -1e30},
			want:  stringtest.LinesLF("k: -1.0e+30"),
		},
		"float with an exponent and a fraction": {
			input: map[string]float64{"k": 1.5e6},
			want:  stringtest.LinesLF("k: 1.5e+06"),
		},
		"float32 with an exponent": {
			input: map[string]float32{"k": 1e21},
			want:  stringtest.LinesLF("k: 1.0e+21"),
		},
		"float with an exponent in a flow sequence": {
			input: []float64{1e6, 5e-324},
			opts:  []encoder.Option{flow},
			want:  stringtest.LinesLF("[1.0e+06, 5.0e-324]"),
		},
		"float key with an exponent": {
			input: map[float64]int{1e21: 1},
			want:  stringtest.LinesLF("1.0e+21: 1"),
		},
		"marshaled exponent without a decimal point": {
			input: map[string]rawYAML{"k": "1e6"},
			// Go-yaml reads the text of the marshaler as a string, so the
			// encode keeps the string and quotes it.
			decoded: map[string]string{"k": "1e6"},
			want:    stringtest.LinesLF(`k: "1e6"`),
		},
		"alias after the anchor of another marshaler's YAML": {
			input:   []any{rawYAML("&x 1"), rawYAML("*x")},
			decoded: []int{1, 1},
			want:    stringtest.LinesLF("- &x 1", "- *x"),
		},
		"AST alias after its anchor": {
			input:   aliasFile.Docs[0].Body,
			decoded: map[string]int{"a": 1, "b": 1},
			want:    stringtest.LinesLF("a: &x 1", "b: *x"),
		},
		"marshaled alias inside the value of its anchor": {
			input:   rawYAML("&x [*x]"),
			decoded: []any{nil},
			want:    stringtest.LinesLF("&x [*x]"),
		},
		"marshaled merge of an anchor before it": {
			input: rawYAML("b: &m {c: 1}\nd:\n  <<: *m\n  e: 2"),
			decoded: map[string]map[string]int{
				"b": {"c": 1},
				"d": {"c": 1, "e": 2},
			},
			want: stringtest.LinesLF("b: &m {c: 1}", "d:", "  <<: *m", "  e: 2"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			encoded := mustEncode(t, tc.input, tc.opts...)
			assert.Equal(t, tc.want, encoded)

			decoded := tc.decoded
			if decoded == nil {
				decoded = tc.input
			}

			got := reflect.New(reflect.TypeOf(decoded))
			doc := yamltest.FirstDocument(t, encoded)

			require.NoError(t, doc.DecodeInto(t.Context(), got.Interface()))
			assert.Equal(t, decoded, got.Elem().Interface())
		})
	}
}

// itemList is a document that lists its items under a key.
type itemList struct {
	Items []string `yaml:"items"`
}

// shared is a value that [anchoredDoc] and [unencodableDoc] anchor.
type shared struct {
	Name string `yaml:"name"`
}

// anchoredDoc anchors the [shared] value it points to.
type anchoredDoc struct {
	A *shared `yaml:"a,anchor"`
}

// aliasedDoc anchors the [shared] value of A and writes B as an alias of
// that anchor.
type aliasedDoc struct {
	A *shared `yaml:"a,anchor=x"`
	B *shared `yaml:"b,alias=x"`
}

// taggedMapping is a value whose marshaler returns a mapping with a tag.
type taggedMapping struct{}

func (taggedMapping) MarshalYAML() ([]byte, error) {
	return []byte("!custom\nname: x\n"), nil
}

// unencodableDoc anchors a [shared] value before a field go-yaml cannot
// encode.
type unencodableDoc struct {
	A *shared  `yaml:"a,anchor"`
	C chan int `yaml:"c"`
}

func TestEncoder_Encode_documents(t *testing.T) {
	t.Parallel()

	s := &shared{Name: "x"}

	type step struct {
		value any
		opts  []encoder.Option
		fails bool
	}

	tcs := map[string]struct {
		steps []step
		want  string
		opts  []encoder.Option
	}{
		"separator between documents": {
			steps: []step{{value: "a"}, {value: "b"}},
			want:  stringtest.LinesLF("a", "---", "b"),
		},
		"document marker strings": {
			steps: []step{{value: "---"}, {value: "..."}, {value: "next"}},
			want: stringtest.LinesLF(
				`"---"`,
				"---",
				`"..."`,
				"---",
				"next",
			),
		},
		"anchor in every document": {
			steps: []step{
				{value: anchoredDoc{A: s}},
				{value: anchoredDoc{A: s}},
			},
			want: stringtest.LinesLF(
				"a: &a",
				"  name: x",
				"---",
				"a: &a",
				"  name: x",
			),
		},
		"no anchor from a failed encode": {
			steps: []step{
				{value: unencodableDoc{A: s, C: make(chan int)}, fails: true},
				{value: anchoredDoc{A: s}},
			},
			want: stringtest.LinesLF("a: &a", "  name: x"),
		},
		"pretty root sequence in each document": {
			steps: []step{
				{value: []string{"a"}},
				{value: itemList{Items: []string{"b"}}},
				{value: []string{"c"}},
			},
			opts: []encoder.Option{encoder.Pretty()},
			want: stringtest.LinesLF(
				"- a",
				"---",
				"items:",
				"  - b",
				"---",
				"- c",
			),
		},
		"comments in every document": {
			// The comments of a later WithYAMLComments replace those of an
			// earlier one.
			steps: []step{
				{value: map[string]int{"a": 1}},
				{value: map[string]int{"a": 2}},
			},
			opts: []encoder.Option{
				encoder.WithYAMLComments(yaml.CommentMap{"$.a": {yaml.LineComment(" replaced")}}),
				encoder.WithYAMLComments(yaml.CommentMap{"$.a": {yaml.LineComment(" count")}}),
			},
			want: stringtest.LinesLF("a: 1 # count", "---", "a: 2 # count"),
		},
		"comments of each document": {
			// The comments of a call apply to its document only, so a "$"
			// head comment does not repeat.
			steps: []step{
				{
					value: map[string]int{"a": 1},
					opts: []encoder.Option{encoder.WithYAMLComments(yaml.CommentMap{
						"$": {yaml.HeadComment(" Source: one.yaml")},
					})},
				},
				{
					value: map[string][]int{"items": {1}},
					opts: []encoder.Option{encoder.WithYAMLComments(yaml.CommentMap{
						"$":          {yaml.HeadComment(" Source: two.yaml")},
						"$.items[0]": {yaml.LineComment(" first")},
					})},
				},
				{value: map[string]int{"b": 2}},
			},
			want: stringtest.LinesLF(
				"# Source: one.yaml",
				"a: 1",
				"---",
				"# Source: two.yaml",
				"items:",
				"- 1 # first",
				"---",
				"b: 2",
			),
		},
		"comments of a call replace those of New for its document": {
			steps: []step{
				{
					value: map[string]int{"a": 1},
					opts: []encoder.Option{encoder.WithYAMLComments(yaml.CommentMap{
						"$.a": {yaml.LineComment(" call")},
					})},
				},
				{value: map[string]int{"a": 2}, opts: []encoder.Option{encoder.WithYAMLComments(nil)}},
				{value: map[string]int{"a": 3}},
			},
			opts: []encoder.Option{
				encoder.WithYAMLComments(yaml.CommentMap{"$.a": {yaml.LineComment(" new")}}),
			},
			want: stringtest.LinesLF("a: 1 # call", "---", "a: 2", "---", "a: 3 # new"),
		},
		"comment fault of a call fails its document only": {
			steps: []step{
				{
					value: map[string]int{"a": 1},
					opts: []encoder.Option{encoder.WithYAMLComments(yaml.CommentMap{
						"$..a": {yaml.LineComment(" group")},
					})},
					fails: true,
				},
				{value: map[string]int{"a": 2}},
			},
			want: stringtest.LinesLF("a: 2"),
		},
		"settings of a call apply to its document only": {
			steps: []step{
				{value: itemList{Items: []string{"a"}}},
				{value: itemList{Items: []string{"b"}}, opts: []encoder.Option{encoder.WithIndent(4)}},
				{value: itemList{Items: []string{"c"}}, opts: []encoder.Option{encoder.WithIndentSequence(false)}},
				{value: itemList{Items: []string{"d"}}},
			},
			opts: []encoder.Option{encoder.Pretty()},
			want: stringtest.LinesLF(
				"items:",
				"  - a",
				"---",
				"items:",
				"    - b",
				"---",
				"items:",
				"- c",
				"---",
				"items:",
				"  - d",
			),
		},
		"marshalers of a call reach the values they return": {
			steps: []step{
				{
					value: map[string]note{"k": {text: "x"}},
					opts: []encoder.Option{encoder.WithMarshalers(
						encoder.CustomMarshaler(func(context.Context, note) (any, error) {
							return map[string]net.IPNet{"net": tenNet}, nil
						}),
						cidr,
					)},
				},
				{value: map[string]string{"k": "z"}},
			},
			want: stringtest.LinesLF("k:", "  net: 10.0.0.0/8", "---", "k: z"),
		},
		"marshalers of a call add to those of New": {
			// The marshaler of the call returns a net.IPNet, which the
			// marshaler of New writes.
			steps: []step{
				{
					value: map[string]note{"k": {text: "x"}},
					opts: []encoder.Option{encoder.WithMarshalers(
						encoder.CustomMarshaler(func(context.Context, note) (any, error) {
							return tenNet, nil
						}),
					)},
				},
				{value: map[string]net.IPNet{"k": tenNet}},
			},
			opts: []encoder.Option{encoder.WithMarshalers(cidr)},
			want: stringtest.LinesLF("k: 10.0.0.0/8", "---", "k: 10.0.0.0/8"),
		},
		"comments only in the documents their path selects a node in": {
			steps: []step{
				{value: map[string][]int{"items": {1, 2}}},
				{value: map[string][]int{"other": {1}}},
				{value: map[string][]int{"items": {1}}},
			},
			opts: []encoder.Option{
				encoder.WithYAMLComments(yaml.CommentMap{"$.items[1]": {yaml.LineComment(" second")}}),
			},
			want: stringtest.LinesLF(
				"items:",
				"- 1",
				"- 2 # second",
				"---",
				"other:",
				"- 1",
				"---",
				"items:",
				"- 1",
			),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer

			enc := encoder.New(&buf, tc.opts...)

			for i, st := range tc.steps {
				err := enc.Encode(t.Context(), st.value, st.opts...)
				if st.fails {
					require.Error(t, err, "step %d", i)
				} else {
					require.NoError(t, err, "step %d", i)
				}
			}

			assert.Equal(t, tc.want, buf.String())

			docs := niceyaml.NewSourceFromString(buf.String()).Documents()

			for i, doc := range docs {
				var got any

				require.NoError(t, doc.DecodeInto(t.Context(), &got), "document %d", i)
			}
		})
	}
}

// emptyMarshaler marshals to empty text.
type emptyMarshaler struct{}

func (emptyMarshaler) MarshalYAML() ([]byte, error) {
	return nil, nil
}

// commentMarshaler marshals to YAML that holds only a comment.
type commentMarshaler struct{}

func (commentMarshaler) MarshalYAML() ([]byte, error) {
	return []byte("# comment\n"), nil
}

func TestEncoder_Encode_noNode(t *testing.T) {
	t.Parallel()

	comments := yamltest.FirstDocument(t, "# comment\n").AST()

	tcs := map[string]struct {
		input any
	}{
		"empty marshaler": {
			input: emptyMarshaler{},
		},
		"empty marshaler as a map value": {
			input: map[string]any{"k": emptyMarshaler{}},
		},
		"empty marshaler as a sequence entry": {
			input: []any{emptyMarshaler{}, 1},
		},
		"empty marshaler as a map key": {
			input: map[emptyMarshaler]int{{}: 1},
		},
		"comment marshaler as a map key": {
			input: map[commentMarshaler]int{{}: 1},
		},
		"comment marshaler as a map value": {
			input: map[string]any{"k": commentMarshaler{}},
		},
		"comment marshaler as a struct field": {
			input: struct{ K commentMarshaler }{},
		},
		"comment marshaler as an interface struct field": {
			input: struct{ K any }{K: commentMarshaler{}},
		},
		"comment marshaler as an omitempty struct field": {
			input: struct {
				K any `yaml:",omitempty"`
			}{K: commentMarshaler{}},
		},
		"comment-only AST": {
			input: comments,
		},
		"comment-only AST as a map value": {
			input: map[string]any{"k": comments},
		},
		"comment-only AST as a map key": {
			input: map[any]int{comments: 1},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer

			enc := encoder.New(&buf)

			err := enc.Encode(t.Context(), tc.input)
			require.ErrorIs(t, err, encoder.ErrNoNode)
			require.ErrorIs(t, err, encoder.ErrEncode, "ErrNoNode labels an ErrEncode error")
			require.NotErrorAs(t, err, new(*niceyaml.PanicError))
			assert.Empty(t, buf.String())

			require.NoError(t, enc.Encode(t.Context(), "next"))
			assert.Equal(t, "next\n", buf.String(), "a later document has no separator")
		})
	}
}

// writeRecorder keeps the text of each write it receives.
type writeRecorder struct {
	writes []string
}

func (w *writeRecorder) Write(p []byte) (int, error) {
	w.writes = append(w.writes, string(p))

	return len(p), nil
}

func TestEncoder_Encode_writes(t *testing.T) {
	t.Parallel()

	var w writeRecorder

	enc := encoder.New(&w)

	require.NoError(t, enc.Encode(t.Context(), map[string]int{"a": 1}))
	assert.Equal(t, []string{"a: 1\n"}, w.writes, "the document reaches the writer before Encode returns")

	require.NoError(t, enc.Encode(t.Context(), []string{"b", "c"}))
	assert.Equal(
		t,
		[]string{"a: 1\n", stringtest.LinesLF("---", "- b", "- c")},
		w.writes,
		"a separator shares the write of its document",
	)

	require.ErrorIs(t, enc.Encode(t.Context(), emptyMarshaler{}), encoder.ErrNoNode)
	assert.Len(t, w.writes, 2, "an Encode that returns an error makes no write")
}

// failWriter refuses every write with errWrite.
type failWriter struct{}

var (
	// The error that failWriter refuses each write with.
	errWrite = errors.New("disk full")
	// The error that failingMarshaler and failingText return.
	errMarshal = errors.New("the marshaler fails")
	// The error that the marshalers and the writer of
	// TestEncoder_Encode_panics panic with.
	errPanic = errors.New("the marshaler panics")
	// Every sentinel of the encoder package, so a test can check that an
	// error does not match any sentinel other than its own.
	sentinels = []error{encoder.ErrEncode, encoder.ErrNoNode, encoder.ErrComment, encoder.ErrWrite}
)

func (failWriter) Write([]byte) (int, error) {
	return 0, errWrite
}

// countingMarshaler counts the calls to its MarshalYAML method.
type countingMarshaler struct {
	calls *int
}

func (m countingMarshaler) MarshalYAML() (any, error) {
	*m.calls++

	return "x", nil
}

func TestEncoder_Encode_writeError(t *testing.T) {
	t.Parallel()

	enc := encoder.New(failWriter{})

	err := enc.Encode(t.Context(), map[string]int{"a": 1})
	require.ErrorIs(t, err, errWrite)
	requireOnly(t, err, encoder.ErrWrite)
	require.EqualError(t, err, "writer refused the document: disk full")

	err = enc.Encode(t.Context(), map[string]int{"b": 2})
	require.ErrorIs(t, err, errWrite, "a later Encode reports the same error")
	requireOnly(t, err, encoder.ErrWrite)

	err = enc.Encode(t.Context(), make(chan int))
	require.ErrorIs(t, err, errWrite, "a value go-yaml cannot encode reports the write error")
	requireOnly(t, err, encoder.ErrWrite)

	calls := 0
	err = enc.Encode(t.Context(), countingMarshaler{calls: &calls})
	require.ErrorIs(t, err, errWrite)
	assert.Zero(t, calls, "Encode runs no marshaler after a refused write")
}

// policyKey is the context key that [policyMarshaler] reads.
type policyKey struct{}

// policyMarshaler encodes as the policy its context holds, or as "none".
type policyMarshaler struct{}

func (policyMarshaler) MarshalYAML(ctx context.Context) (any, error) {
	policy, ok := ctx.Value(policyKey{}).(string)
	if !ok {
		policy = "none"
	}

	return policy, nil
}

func TestMarshal(t *testing.T) {
	t.Parallel()

	type pair struct {
		Name  string `yaml:"name"`
		Value int    `yaml:"value"`
	}

	type omittedKey struct {
		W int `yaml:"w,omitempty"`
	}

	emptyMap := map[string]int{}
	merged := &omittedKey{W: 1}

	mappingRef := niceyaml.NewSourceFromString("base: &base {port: 80}\n")
	scalarRef := niceyaml.NewSourceFromString("base: &base x\n")

	namedTag, ok := yamltest.FirstDocument(t, "%TAG !e! tag:x,2000:\n---\na: !e!x 1\n").AST().(*ast.MappingNode)
	require.True(t, ok)

	reused, ok := yamltest.FirstDocument(t, "a: {k: &p 80}\nb: &p 90\nc: {k: *p}\n").AST().(*ast.MappingNode)
	require.True(t, ok)

	// The encoder checks the YAML of a custom marshaler on its own. So an
	// alias of an anchor in the YAML of another marshaler does not read
	// any anchor.
	rawLabel := encoder.WithMarshalers(encoder.CustomMarshaler(func(_ context.Context, l label) (any, error) {
		return rawYAML(string(l)), nil
	}))

	tcs := map[string]struct {
		input any
		want  string
		opts  []encoder.Option
	}{
		"null": {
			input: nil,
			want:  "null\n",
		},
		"struct with an inline field named like a key": {
			input: struct {
				V map[string]int `yaml:",inline"`
				X int            `yaml:"v"`
			}{V: map[string]int{"v": 1, "w": 2}, X: 1},
			want: "w: 2\nv: 1\n",
		},
		"struct with two inline fields, one of which omits their key": {
			input: struct {
				A omittedKey `yaml:",inline"`
				B omittedKey `yaml:",inline"`
			}{A: omittedKey{W: 1}},
			want: "w: 1\n",
		},
		// A decode reads the w of the merge into the omitted field.
		"struct that omits a key beside a merge that holds it": {
			input: struct {
				A *omittedKey `yaml:"a,anchor=x"`
				B *omittedKey `yaml:",inline,alias"`
				W int         `yaml:"w,omitempty"`
			}{A: merged, B: merged},
			want: stringtest.LinesLF("a: &x", "  w: 1", "<<: *x"),
		},
		"map with two keys that a decode reads as one": {
			// The Source that reads the output decides whether it allows
			// such keys.
			input: map[any]any{1: "a", "1": "b"},
			want:  "1: a\n\"1\": b\n",
		},
		"AST node with a named tag handle": {
			// The encoder takes a named handle that no %TAG directive of
			// the YAML declares, because the document that gets the value
			// can declare it.
			input: map[string]any{"k": namedTag.Values[0].Value},
			want:  "k: !e!x 1\n",
		},
		"marshaler's YAML with a named tag handle": {
			input: map[string]any{"k": rawYAML("!e!x 9")},
			want:  "k: !e!x 9\n",
		},
		"number": {
			input: 1,
			want:  "1\n",
		},
		"string": {
			input: "hello",
			want:  "hello\n",
		},
		"empty string": {
			input: "",
			want:  stringtest.LinesLF(`""`),
		},
		"mapping": {
			input: map[string]string{"key": "value"},
			want:  "key: value\n",
		},
		"struct": {
			input: pair{Name: "test", Value: 42},
			want:  stringtest.LinesLF("name: test", "value: 42"),
		},
		"empty mapping": {
			input: map[string]int{},
			want:  "{}\n",
		},
		"struct key without a marshaler": {
			// The struct does not have an exported field, so the key encodes as
			// an empty mapping, which Encode writes as an explicit key.
			input: map[struct{ a int }]int{{1}: 1},
			want:  "? {}\n: 1\n",
		},
		// Go-yaml's encoder writes a MapItem key as fmt.Sprint formats it,
		// as in "\"{a b}\": 1".
		"MapItem key": {
			input: map[yaml.MapItem]int{{Key: "a", Value: "b"}: 1},
			want:  stringtest.LinesLF("? {a: b}", ": 1"),
		},
		"key whose MarshalYAML method returns a MapItem": {
			input: map[mapItemKey]int{{"x"}: 1},
			want:  stringtest.LinesLF("? {a: b}", ": 1"),
		},
		"MapItem key in a flow mapping": {
			input: map[string]any{"m": map[yaml.MapItem]int{{Key: "a", Value: "b"}: 1}},
			opts:  []encoder.Option{encoder.WithFlow(true)},
			want:  stringtest.LinesLF("{m: {? {a: b}: 1}}"),
		},
		"MapItem key in a sequence entry": {
			input: []any{map[yaml.MapItem]int{{Key: "a", Value: "b"}: 1}},
			want:  stringtest.LinesLF("- ? {a: b}", "  : 1"),
		},
		// Go-yaml's encoder asserts a MapItem key to a string and panics.
		"MapSlice with an int key": {
			input: yaml.MapSlice{{Key: 1, Value: 2}},
			want:  "1: 2\n",
		},
		"MapItem with an int key": {
			input: yaml.MapItem{Key: 1, Value: 2},
			want:  "1: 2\n",
		},
		// A decode into a MapSlice returns these keys for "1: a\ntrue: b",
		// "null: a", and "1.5: a".
		"MapSlice with an int and a bool key": {
			input: yaml.MapSlice{{Key: uint64(1), Value: "a"}, {Key: true, Value: "b"}},
			want:  stringtest.LinesLF("1: a", "true: b"),
		},
		"MapSlice with a nil key": {
			input: yaml.MapSlice{{Key: nil, Value: "a"}},
			want:  "null: a\n",
		},
		"MapSlice with a float key": {
			input: yaml.MapSlice{{Key: 1.5, Value: "a"}},
			want:  "1.5: a\n",
		},
		"empty sequence": {
			input: []int{},
			want:  "[]\n",
		},
		"empty struct": {
			input: struct{}{},
			want:  "{}\n",
		},
		// Go-yaml's printer writes a block collection on the line after its
		// anchor. It writes an empty one at the column of its key there, as in
		// "a: &a\n[]".
		"empty sequence with an anchor": {
			input: struct {
				A []string `yaml:"a,anchor"`
			}{A: []string{}},
			want: "a: &a []\n",
		},
		"empty mapping with an anchor": {
			input: struct {
				A map[string]int `yaml:"a,anchor"`
			}{A: map[string]int{}},
			want: "a: &a {}\n",
		},
		"empty struct with an anchor": {
			input: struct {
				A struct{} `yaml:"a,anchor"`
			}{},
			want: "a: &a {}\n",
		},
		"empty sequence pointer with an anchor": {
			input: struct {
				A *[]string `yaml:"a,anchor"`
			}{A: &[]string{}},
			want: "a: &a []\n",
		},
		"empty sequence with an anchor in a sequence entry": {
			input: []any{struct {
				A []string `yaml:"a,anchor"`
			}{A: []string{}}},
			want: "- a: &a []\n",
		},
		"empty mapping with an anchor and an alias": {
			input: struct {
				A *map[string]int `yaml:"a,anchor"`
				B *map[string]int `yaml:"b,alias=a"`
			}{A: &emptyMap, B: &emptyMap},
			want: stringtest.LinesLF("a: &a {}", "b: *a"),
		},
		"nil AST mapping node inside an interface": {
			input: map[string]any{"k": (*ast.MappingNode)(nil)},
			want:  "k: null\n",
		},
		"nil AST document node inside an interface": {
			input: map[string]any{"k": (*ast.DocumentNode)(nil)},
			want:  "k: null\n",
		},
		"nil AST node in a field of type ast.Node": {
			input: struct {
				Node ast.Node `yaml:"node"`
			}{Node: (*ast.MappingNode)(nil)},
			want: "node: null\n",
		},
		"root sequence": {
			input: []string{"a", "b"},
			want:  stringtest.LinesLF("- a", "- b"),
		},
		"literal block": {
			input: map[string]string{"k": "a\nb\n"},
			want:  stringtest.LinesLF("k: |", "  a", "  b"),
		},
		"literal block that keeps its final line breaks": {
			input: map[string]string{"k": "a\nb\n\n"},
			want:  stringtest.LinesLF("k: |+", "  a", "  b", ""),
		},
		"marshaled YAML with no final line break": {
			input: rawYAML("a: 1"),
			want:  "a: 1\n",
		},
		"marshaled YAML with an empty second document": {
			input: rawYAML(stringtest.LinesLF(
				"a: 1",
				"---",
			)),
			want: "a: 1\n",
		},
		"marshaled YAML that only niceyaml reads": {
			// The encoder reads the YAML of a marshaler with the parser of
			// niceyaml, which gives the pair an empty value. Go-yaml's
			// parser refuses the text.
			input: rawYAML("[a: , b]"),
			want:  "[{a: null}, b]\n",
		},
		// A decode merges the mapping under the tag of a merge key.
		"marshaled YAML with an anchored flow mapping under a string tag on a merge key at the end": {
			input: rawYAML(stringtest.LinesLF("q: 1", "<<: !!str &k {x: 1}")),
			want:  stringtest.LinesLF("q: 1", "<<: !!str &k {x: 1}"),
		},
		// The scalar starts on a line below the anchor. The encoder reads
		// the line of s after it, as a decode reads it, and it drops the
		// comment line.
		"marshaled YAML with an anchored scalar below an int tag before a comment line": {
			input: rawYAML(stringtest.LinesLF("r: !!int &j", "  4", "# m", "s: 5")),
			want:  stringtest.LinesLF("r: !!int &j 4", "s: 5"),
		},
		"marshaled YAML with an anchored scalar below an int tag before a key": {
			input: rawYAML(stringtest.LinesLF("r: !!int &j", "  4", "s: 5")),
			want:  stringtest.LinesLF("r: !!int &j 4", "s: 5"),
		},
		// The encoder drops every comment of the YAML of a marshaler.
		"marshaled YAML with an anchored flow mapping under a string tag on a merge key before a comment line": {
			input: rawYAML(stringtest.LinesLF("a: 1 # x", "<<: !!str &k {x: 1}", "# l", "q: 1")),
			want:  stringtest.LinesLF("a: 1", "<<: !!str &k {x: 1}", "q: 1"),
		},
		"marshaled YAML with an anchored flow mapping under a string tag on a merge key before a line comment and a comment line": {
			input: rawYAML(stringtest.LinesLF("<<: !!str &k {x: 1} # c", "# l", "q: 1")),
			want:  stringtest.LinesLF("<<: !!str &k {x: 1}", "q: 1"),
		},
		"marshaled YAML with an anchored flow mapping under a string tag on a merge key before a key": {
			input: rawYAML(stringtest.LinesLF("<<: !!str &k {x: 1}", "q: 1")),
			want:  stringtest.LinesLF("<<: !!str &k {x: 1}", "q: 1"),
		},
		"marshaled YAML with an anchored flow mapping under a string tag on a merge key before a comment line and a sequence entry": {
			input: rawYAML(stringtest.LinesLF("- <<: !!str &k {x: 1}", "# c", "- 2")),
			want:  stringtest.LinesLF("- <<: !!str &k {x: 1}", "- 2"),
		},
		"marshaled YAML with an anchored flow mapping under a null tag on a merge key before a comment line in a nested sequence": {
			input: map[string]any{"a": rawYAML(stringtest.LinesLF("- <<: !!null &k {x: 1}", "# c", "- 2")), "b": 1},
			want:  stringtest.LinesLF("a:", "- <<: !!null &k {x: 1}", "- 2", "b: 1"),
		},
		"marshaled YAML with anchored flow mappings under string tags on merge keys before sequence entries": {
			input: rawYAML(stringtest.LinesLF("- <<: !!str &k {x: 1}", "# c", "- 2", "- <<: !!str &j {y: 3}", "- 4")),
			want:  stringtest.LinesLF("- <<: !!str &k {x: 1}", "- 2", "- <<: !!str &j {y: 3}", "- 4"),
		},
		"marshaled anchored flow mapping under a null tag on a merge key before a map key": {
			input: map[string]any{"a": rawYAML("<<: !!null &k {x: 1}"), "b": 2},
			want:  stringtest.LinesLF("a:", "  <<: !!null &k {x: 1}", "b: 2"),
		},
		"marshaled anchored flow mapping under a string tag on a merge key before a sequence entry": {
			input: []any{rawYAML("<<: !!str &k {x: 1}"), 2},
			want:  stringtest.LinesLF("- <<: !!str &k {x: 1}", "- 2"),
		},
		"marshaled anchored flow mapping under a string tag on a merge key at the end of a flow sequence": {
			input: []any{rawYAML("<<: !!str &k {x: 1}")},
			opts:  []encoder.Option{encoder.WithFlow(true)},
			want:  "[{<<: !!str &k {x: 1}}]\n",
		},
		"marshaled anchored flow mapping under a string tag on a merge key before a flow entry": {
			input: map[string]any{"a": rawYAML("<<: !!str &k {x: 1}"), "b": 2},
			opts:  []encoder.Option{encoder.WithFlow(true)},
			want:  "{a: {<<: !!str &k {x: 1}}, b: 2}\n",
		},
		// A decode merges a mapping under a scalar tag as the value of a
		// merge key, or as an entry of a sequence there.
		"marshaled YAML with a mapping under a string tag on a merge key": {
			input: rawYAML("<<: !!str {a: 1}"),
			want:  "<<: !!str {a: 1}\n",
		},
		"marshaled YAML with a sequence under an int tag on a merge key": {
			input: rawYAML("<<: !!int [{a: 1}]"),
			want:  "<<: !!int [{a: 1}]\n",
		},
		"marshaled YAML with mappings under scalar tags in a sequence on a merge key": {
			input: rawYAML("<<: [!!str {a: 1}, !!null {b: 2}]"),
			want:  "<<: [!!str {a: 1}, !!null {b: 2}]\n",
		},
		"marshaled YAML with an alias under a string tag on a merge key": {
			input: rawYAML(stringtest.LinesLF("x: &m {a: 1}", "y:", "  <<: !!str *m")),
			want:  stringtest.LinesLF("x: &m {a: 1}", "y:", "  <<: !!str *m"),
		},
		"marshaled YAML with a mapping under a string tag on a tagged merge key": {
			input: rawYAML("!!merge <<: !!str {a: 1}"),
			want:  "!!merge <<: !!str {a: 1}\n",
		},
		"marshaled YAML with an alias of a merged mapping on a merge key": {
			input: rawYAML(stringtest.LinesLF("<<: [&m !!str {a: 1}]", "y: {<<: *m}")),
			want:  stringtest.LinesLF("<<: [&m !!str {a: 1}]", "y: {<<: *m}"),
		},
		"marshaled YAML with an alias of a merged sequence on a merge key": {
			input: rawYAML(stringtest.LinesLF("<<: &n [!!str {a: 1}]", "z: {<<: *n}")),
			want:  stringtest.LinesLF("<<: &n [!!str {a: 1}]", "z: {<<: *n}"),
		},
		"marshaled YAML with an empty mapping on a merge key": {
			input: rawYAML("z: {<<: {}}"),
			want:  "z: {<<: {}}\n",
		},
		"marshaled YAML with an empty sequence on a merge key": {
			input: rawYAML("z: {<<: []}"),
			want:  "z: {<<: []}\n",
		},
		"marshaled YAML with an alias of an alias of a mapping on a merge key": {
			input: rawYAML(stringtest.LinesLF("a: &a {x: 1}", "b: &b [*a]", "z: {<<: *b}")),
			want:  stringtest.LinesLF("a: &a {x: 1}", "b: &b [*a]", "z: {<<: *b}"),
		},
		"marshaled YAML that merges an alias of another marshaler's mapping": {
			input: yaml.MapSlice{{Key: "a", Value: rawYAML("&k {x: 1}")}, {Key: "b", Value: rawYAML("{<<: *k}")}},
			want:  stringtest.LinesLF("a: &k {x: 1}", "b: {<<: *k}"),
		},
		"custom marshaler's YAML that merges an alias of another marshaler's mapping": {
			input: yaml.MapSlice{{Key: "a", Value: rawYAML("&k {x: 1}")}, {Key: "b", Value: label("{<<: *k}")}},
			opts:  []encoder.Option{rawLabel},
			want:  stringtest.LinesLF("a: &k {x: 1}", "b: {<<: *k}"),
		},
		"custom marshaler's YAML that merges a sequence of an alias of another marshaler's mapping": {
			input: yaml.MapSlice{{Key: "a", Value: rawYAML("&k {x: 1}")}, {Key: "b", Value: label("{<<: [*k]}")}},
			opts:  []encoder.Option{rawLabel},
			want:  stringtest.LinesLF("a: &k {x: 1}", "b: {<<: [*k]}"),
		},
		// A decode reads the alias inside its own anchor as null, and the
		// merge does not read that alias as a merge.
		"marshaled YAML that merges an anchor with an alias of itself": {
			input: rawYAML(stringtest.LinesLF("m: &m {k: *m}", "z: {<<: *m}")),
			want:  stringtest.LinesLF("m: &m {k: *m}", "z: {<<: *m}"),
		},
		"marshaled YAML with a byte that is not UTF-8": {
			input: rawYAML("a: x\xff"),
			want:  "a: x\ufffd\n",
		},
		"marshaled YAML with an alias of an anchor that holds an alias of itself": {
			input: rawYAML(stringtest.LinesLF("m: &m {k: *m}", "z: *m")),
			want:  stringtest.LinesLF("m: &m {k: *m}", "z: *m"),
		},
		// The int does not hold the anchor of the document, so a decode reads
		// 80 for the alias in place of 90.
		"AST nodes with an alias whose anchor sits on a value between them": {
			input: yaml.MapSlice{
				{Key: "a", Value: reused.Values[0].Value},
				{Key: "b", Value: 90},
				{Key: "c", Value: reused.Values[2].Value},
			},
			want: stringtest.LinesLF("a: {k: &p 80}", "b: 90", "c: {k: *p}"),
		},
		"marshaled YAML that merges an anchor that merges another anchor": {
			input: rawYAML(stringtest.LinesLF("a: &a {x: 1}", "b: &b {<<: *a}", "c: {<<: [*a, *b]}")),
			want:  stringtest.LinesLF("a: &a {x: 1}", "b: &b {<<: *a}", "c: {<<: [*a, *b]}"),
		},
		"marshaled YAML that merges an anchor of an earlier entry of the merge": {
			input: rawYAML("z: {<<: [&x {k: 1}, *x]}"),
			want:  "z: {<<: [&x {k: 1}, *x]}\n",
		},
		// The alias reads the inner anchor of its name.
		"marshaled YAML that merges an inner anchor of the name of its own anchor": {
			input: rawYAML("m: &m {a: &m {x: 1}, <<: *m}"),
			want:  "m: &m {a: &m {x: 1}, <<: *m}\n",
		},
		// A quoted explicit key "<<" is not a merge key.
		"marshaled YAML with a scalar on an explicit key": {
			input: rawYAML("? '<<'\n: 1"),
			want:  "'<<': 1\n",
		},
		// An explicit plain key "<<" is a merge key, as "<<:" is.
		"marshaled YAML with a mapping on an explicit merge key": {
			input: rawYAML("? <<\n: {a: 1}"),
			want:  "<<: {a: 1}\n",
		},
		"marshaled YAML with an alias of a scalar under a string tag": {
			input: rawYAML(stringtest.LinesLF("a: &k x", "b: !!str *k")),
			want:  stringtest.LinesLF("a: &k x", "b: !!str *k"),
		},
		// The anchor before the alias hides the anchor of the reference
		// document.
		"marshaled YAML with an alias of a scalar under a string tag that hides a reference anchor": {
			input: rawYAML(stringtest.LinesLF("base: &base x", "server: !!str *base")),
			opts:  []encoder.Option{encoder.WithReferences(mappingRef)},
			want:  stringtest.LinesLF("base: &base x", "server: !!str *base"),
		},
		// A later reference document hides an earlier one.
		"marshaled YAML with an alias of a scalar of a later reference document under a string tag": {
			input: rawYAML("server: !!str *base"),
			opts:  []encoder.Option{encoder.WithReferences(mappingRef, scalarRef)},
			want:  "server: !!str *base\n",
		},
		// A decode reads an alias inside the anchor that it reads as null,
		// also where another alias leads to it.
		"marshaled YAML with an alias of its enclosing sequence under a string tag": {
			input: rawYAML("a: &k [!!str *k]"),
			want:  "a: &k [!!str *k]\n",
		},
		"marshaled YAML with an alias of its enclosing mapping under a string tag": {
			input: rawYAML("a: &k {b: !!str *k}"),
			want:  "a: &k {b: !!str *k}\n",
		},
		"marshaled YAML with an alias of its enclosing sequence under an anchored string tag": {
			input: rawYAML("a: &k [&j !!str *k]"),
			want:  "a: &k [&j !!str *k]\n",
		},
		"marshaled YAML with an alias of its enclosing sequence under a later anchor of its name": {
			input: rawYAML(stringtest.LinesLF("a: &k [1]", "b: &k [!!str *k]")),
			want:  stringtest.LinesLF("a: &k [1]", "b: &k [!!str *k]"),
		},
		"marshaled YAML with an alias under a string tag of an anchor that holds an alias of its enclosing sequence": {
			input: rawYAML(stringtest.LinesLF("a: &k [&j !!null *k]", "b: !!str *j")),
			want:  stringtest.LinesLF("a: &k [&j !!null *k]", "b: !!str *j"),
		},
		"marshaled YAML with a tab after a tag": {
			// The scanner of niceyaml ends the tag at the tab, as YAML
			// does. Go-yaml's lexer reads the tab and the 1 into the tag.
			input: rawYAML("[!t\t1, 2]"),
			want:  "[!t 1, 2]\n",
		},
		"marshaled YAML with a plain scalar that starts with a colon": {
			input: rawYAML("{a: [:b]}"),
			want:  "{a: [:b]}\n",
		},
		"marshaled YAML with a line folded into an explicit key": {
			// YAML folds the line into the key "a b". Go-yaml's lexer cuts
			// the key at the line break.
			input: rawYAML("{x: [? a\n b: c]}"),
			want:  "{x: [{? a b: c}]}\n",
		},
		"marshaled YAML with a colon before the end of a flow sequence": {
			// The colon ends the key a, but go-yaml reads the key "a:".
			input: rawYAML("[? a:]"),
			want:  "[{? a: null}]\n",
		},
		"marshaled YAML with a colon at the end of a key in a flow sequence": {
			// A decode reads the key "b:". In a flow mapping, it reads a
			// plain "b:" as the key b, so the encoder quotes the key.
			input: rawYAML("[b::]"),
			want:  "[{\"b:\": null}]\n",
		},
		"marshaled flow sequence as explicit key in flow mapping": {
			// YAML reads the "?" of the key in a flow mapping, so the key
			// reads back as [a].
			input: rawYAML("{? [a] : c}"),
			want:  "{? [a]: c}\n",
		},
		"marshaled flow sequence as explicit key under flow style": {
			input: map[string]rawYAML{"k": "? [a]\n: c\n"},
			opts:  []encoder.Option{encoder.WithFlow(true)},
			want:  "{k: {? [a]: c}}\n",
		},
		"options": {
			input: map[string]map[string][]string{"k": {"items": {"one"}}},
			opts: []encoder.Option{
				encoder.Pretty(),
				encoder.WithYAMLComments(yaml.CommentMap{"$.k": {yaml.HeadComment(" head")}}),
			},
			want: stringtest.LinesLF("# head", "k:", "  items:", "    - one"),
		},
		"flow style": {
			input: map[string][]string{"items": {"one", "two"}},
			opts:  []encoder.Option{encoder.WithFlow(true)},
			want:  "{items: [one, two]}\n",
		},
		"map item in a map under flow style": {
			input: map[string]any{"x": yaml.MapItem{Key: "b", Value: 2}},
			opts:  []encoder.Option{encoder.WithFlow(true)},
			want:  "{x: {b: 2}}\n",
		},
		"map item in a sequence under flow style": {
			input: []any{yaml.MapItem{Key: "b", Value: 2}},
			opts:  []encoder.Option{encoder.WithFlow(true)},
			want:  "[{b: 2}]\n",
		},
		"map item under an anchor": {
			input: struct {
				M yaml.MapItem `yaml:"m,anchor=x"`
			}{M: yaml.MapItem{Key: "k", Value: "v"}},
			want: "m: &x\n  k: v\n",
		},
		"map item under an anchor under flow style": {
			input: struct {
				M yaml.MapItem `yaml:"m,anchor=x"`
			}{M: yaml.MapItem{Key: "k", Value: "v"}},
			opts: []encoder.Option{encoder.WithFlow(true)},
			want: "{m: &x {k: v}}\n",
		},
		"marshaler that reads the context": {
			input: map[string]policyMarshaler{"policy": {}},
			want:  "policy: redact\n",
		},
		// A decode converts each scalar under its tag, so the encoder
		// writes it.
		"marshaled YAML with a hexadecimal number under an int tag": {
			input: rawYAML("a: !!int 0x1F"),
			want:  "a: !!int 0x1F\n",
		},
		"marshaled YAML with a quoted number under an int tag": {
			input: rawYAML(`a: !!int "12"`),
			want:  "a: !!int \"12\"\n",
		},
		"marshaled YAML with an infinity under a float tag": {
			input: rawYAML("a: !!float .inf"),
			want:  "a: !!float .inf\n",
		},
		"marshaled YAML with a date under a timestamp tag": {
			input: rawYAML("a: !!timestamp 2001-12-14"),
			want:  "a: !!timestamp 2001-12-14\n",
		},
		"marshaled YAML with yes under a bool tag": {
			input: rawYAML("a: !!bool yes"),
			want:  "a: !!bool yes\n",
		},
		"marshaled YAML with an alias of a number under an int tag": {
			input: rawYAML("k: &k 12\na: !!int *k"),
			want:  "k: &k 12\na: !!int *k\n",
		},
		// A decode reads an alias that reads as null as an empty string
		// under a string tag.
		"marshaled YAML with an alias of an empty anchor under a string tag": {
			input: rawYAML("k: &k\na: !!str *k"),
			want:  "k: &k\na: !!str *k\n",
		},
		"marshaled YAML with an alias inside its own anchor under a string tag": {
			input: rawYAML("a: &a [!!str *a]"),
			want:  "a: &a [!!str *a]\n",
		},
		"marshaled YAML with an alias of a quoted number under an int tag": {
			input: rawYAML("k: &k !!str 12\na: !!int *k"),
			want:  "k: &k !!str 12\na: !!int *k\n",
		},
		"marshaled YAML with a chain of string tags over aliases under an int tag": {
			input: rawYAML("a: &a 1\nb: &b !!str *a\nc: &c !!str *b\nd: !!int *c"),
			want:  "a: &a 1\nb: &b !!str *a\nc: &c !!str *b\nd: !!int *c\n",
		},
		// The encoder reads the text without its comments, so the anchor
		// ends the text, and it holds a null under the tag.
		"marshaled empty anchor under string tag before a comment line in a map": {
			input: map[string]any{"a": rawYAML(stringtest.LinesLF("k1: !!str &e", "# c")), "z": 1},
			want:  stringtest.LinesLF("a:", "  k1: !!str &e", "z: 1"),
		},
		"marshaled empty anchor under string tag after an empty anchor and a comment line in a map": {
			input: map[string]any{
				"a": rawYAML(stringtest.LinesLF("k0: !!str &e", "# c", "k1: !!str &e", "# c")),
				"z": 1,
			},
			want: stringtest.LinesLF("a:", "  k0: !!str &e", "  k1: !!str &e", "z: 1"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// The context holds a policy, which only policyMarshaler
			// reads.
			ctx := context.WithValue(t.Context(), policyKey{}, "redact")

			got, err := encoder.Marshal(ctx, tc.input, tc.opts...)
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))

			var buf bytes.Buffer

			require.NoError(t, encoder.New(&buf, tc.opts...).Encode(ctx, tc.input))
			assert.Equal(t, buf.String(), string(got), "Marshal returns what Encode writes")
		})
	}
}

// TestMarshal_keptBlockBeforeReplacedEntry checks that a block that keeps
// its final line breaks reads back with the same number of them when a
// field of the struct replaces an entry after the block.
func TestMarshal_keptBlockBeforeReplacedEntry(t *testing.T) {
	t.Parallel()

	type raw struct {
		V rawYAML `yaml:",inline"`
		C int     `yaml:"c"`
	}

	type fields struct {
		D string `yaml:"d"`
	}

	type afterFields struct {
		U fields  `yaml:",inline"`
		V rawYAML `yaml:",inline"`
		C int     `yaml:"c"`
	}

	// Each input replaces the entry c of the marshaler with 4.
	tcs := map[string]struct {
		input any
		opts  []encoder.Option
		want  string
		// The value of every other entry in a decode of want.
		decoded map[string]any
	}{
		"blank line after the replaced entry": {
			input:   raw{V: "d: |+\n  a\n\nc: 1\n\nf: 1", C: 4},
			want:    stringtest.LinesLF("d: |+", "  a", "", "f: 1", "c: 4"),
			decoded: map[string]any{"d": "a\n\n", "f": 1},
		},
		"replaced entry of more than one line": {
			input:   raw{V: "d: |+\n  a\n\nc:\n  x: 1\n  y: 2\n\nf: 1", C: 4},
			want:    stringtest.LinesLF("d: |+", "  a", "", "f: 1", "c: 4"),
			decoded: map[string]any{"d": "a\n\n", "f": 1},
		},
		"replaced entry with a kept block": {
			input:   raw{V: "d: |+\n  a\n\nc: |+\n  b\n\nf: 1", C: 4},
			want:    stringtest.LinesLF("d: |+", "  a", "", "f: 1", "c: 4"),
			decoded: map[string]any{"d": "a\n\n", "f": 1},
		},
		"explicit key after the replaced entry": {
			input:   raw{V: "d: |+\n  a\n\nc: 1\n\n? f\n: 1", C: 4},
			want:    stringtest.LinesLF("d: |+", "  a", "", "f: 1", "c: 4"),
			decoded: map[string]any{"d": "a\n\n", "f": 1},
		},
		"kept block at the end of a sequence": {
			input:   raw{V: "d:\n- |+\n  a\n\nc: 1\n\nf: 1", C: 4},
			want:    stringtest.LinesLF("d:", "- |+", "  a", "", "f: 1", "c: 4"),
			decoded: map[string]any{"d": []any{"a\n\n"}, "f": 1},
		},
		"kept block of another field": {
			input:   afterFields{U: fields{D: "a\n\n"}, V: "c: 1\n\nf: 1", C: 4},
			want:    stringtest.LinesLF("d: |+", "  a", "", "f: 1", "c: 4"),
			decoded: map[string]any{"d": "a\n\n", "f": 1},
		},
		// The printer leaves out the line comment of a string that it writes
		// as a literal block.
		"commented kept block of another field": {
			input: afterFields{U: fields{D: "a\n\n"}, V: "c: 1\n\nf: 1", C: 4},
			opts: []encoder.Option{
				encoder.WithYAMLComments(yaml.CommentMap{"$.d": {yaml.LineComment(" hi")}}),
			},
			want:    stringtest.LinesLF("d: |+", "  a", "", "f: 1", "c: 4"),
			decoded: map[string]any{"d": "a\n\n", "f": 1},
		},
		// The blank line before f does not follow a kept block, so the
		// encoder keeps it.
		"clipped block": {
			input:   raw{V: "d: |\n  a\n\nc: 1\n\nf: 1", C: 4},
			want:    stringtest.LinesLF("d: |", "  a", "", "f: 1", "c: 4"),
			decoded: map[string]any{"d": "a\n", "f": 1},
		},
		"double-quoted string": {
			input:   raw{V: "d: \"a\\n\\n\"\n\nc: 1\n\nf: 1", C: 4},
			want:    stringtest.LinesLF(`d: "a\n\n"`, "", "f: 1", "c: 4"),
			decoded: map[string]any{"d": "a\n\n", "f": 1},
		},
		"entry between the kept block and the replaced entry": {
			input:   raw{V: "d: |+\n  a\n\ne: []\nc: 1\n\nf: 1", C: 4},
			want:    stringtest.LinesLF("d: |+", "  a", "", "e: []", "", "f: 1", "c: 4"),
			decoded: map[string]any{"d": "a\n\n", "e": []any{}, "f": 1},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := encoder.Marshal(t.Context(), tc.input, tc.opts...)
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))

			decoded, err := yamltest.FirstDocument(t, string(got)).Decode[map[string]any](t.Context())
			require.NoError(t, err)

			tc.decoded["c"] = 4
			assert.EqualValues(t, wideInts(tc.decoded), wideInts(decoded))
		})
	}
}

// TestMarshal_keptBlockInEditedNode checks that a block that keeps its
// final line breaks reads back with the same number of them when a program
// changed the entries around it in an AST node.
func TestMarshal_keptBlockInEditedNode(t *testing.T) {
	t.Parallel()

	mapping := func(t *testing.T, node ast.Node) *ast.MappingNode {
		t.Helper()

		m, ok := node.(*ast.MappingNode)
		require.True(t, ok)

		return m
	}

	sequence := func(t *testing.T, node ast.Node) *ast.SequenceNode {
		t.Helper()

		s, ok := node.(*ast.SequenceNode)
		require.True(t, ok)

		return s
	}

	// Removes the second entry of a mapping.
	removeSecond := func(t *testing.T, node ast.Node) {
		t.Helper()

		m := mapping(t, node)
		m.Values = slices.Delete(m.Values, 1, 2)
	}

	// Removes the second entry of a sequence.
	removeSecondItem := func(t *testing.T, node ast.Node) {
		t.Helper()

		s := sequence(t, node)
		s.Values = slices.Delete(s.Values, 1, 2)

		if len(s.ValueHeadComments) > 0 {
			s.ValueHeadComments = slices.Delete(s.ValueHeadComments, 1, 2)
		}
	}

	tcs := map[string]struct {
		input   string
		edit    func(t *testing.T, node ast.Node)
		want    string
		decoded any
	}{
		"removed entry before a blank line": {
			input:   "d: |+\n  a\n\nc: 1\n\nf: 1\n",
			edit:    removeSecond,
			want:    stringtest.LinesLF("d: |+", "  a", "", "f: 1"),
			decoded: map[string]any{"d": "a\n\n", "f": 1},
		},
		"removed entry before a key without a blank line": {
			input:   "d: |+\n  a\n\nc: 1\nf: 1\n",
			edit:    removeSecond,
			want:    stringtest.LinesLF("d: |+", "  a", "", "f: 1"),
			decoded: map[string]any{"d": "a\n\n", "f": 1},
		},
		"removed entry before a comment": {
			input:   "d: |+\n  a\n\nc: 1\n\n# h\n\nf: 1\n",
			edit:    removeSecond,
			want:    stringtest.LinesLF("d: |+", "  a", "", "f: 1"),
			decoded: map[string]any{"d": "a\n\n", "f": 1},
		},
		"removed entry before an explicit key": {
			input:   "d: |+\n  a\n\nc: 1\n\n? f\n: 1\n",
			edit:    removeSecond,
			want:    stringtest.LinesLF("d: |+", "  a", "", "f: 1"),
			decoded: map[string]any{"d": "a\n\n", "f": 1},
		},
		"removed entry before a foot comment": {
			input: "m:\n  d: |+\n    a\n\n  c: 1\n\n  # foot\nf: 1\n",
			edit: func(t *testing.T, node ast.Node) {
				t.Helper()

				m := mapping(t, mapping(t, node).Values[0].Value)
				require.NotNil(t, m.Values[1].FootComment)

				m.Values[0].FootComment = m.Values[1].FootComment
				m.Values = m.Values[:1]
			},
			want:    stringtest.LinesLF("m:", "  d: |+", "    a", "", "f: 1"),
			decoded: map[string]any{"m": map[string]any{"d": "a\n\n"}, "f": 1},
		},
		"removed entry before a foot comment of a sequence": {
			input: "m:\n  - |+\n    a\n\n  - 1\n\n  # foot\nf: 1\n",
			edit: func(t *testing.T, node ast.Node) {
				t.Helper()

				s := sequence(t, mapping(t, node).Values[0].Value)
				require.NotNil(t, s.FootComment)
				removeSecondItem(t, s)
			},
			want:    stringtest.LinesLF("m:", "  - |+", "    a", "", "f: 1"),
			decoded: map[string]any{"m": []any{"a\n\n"}, "f": 1},
		},
		"removed entry before a mapping in a sequence": {
			input:   "- |+\n  a\n\n- c: 1\n\n- f: 1\n",
			edit:    removeSecondItem,
			want:    stringtest.LinesLF("- |+", "  a", "", "- f: 1"),
			decoded: []any{"a\n\n", map[string]any{"f": 1}},
		},
		"removed entry before a comment in a sequence": {
			input:   "- |+\n  a\n\n- c: 1\n\n# h\n- f: 1\n",
			edit:    removeSecondItem,
			want:    stringtest.LinesLF("- |+", "  a", "", "- f: 1"),
			decoded: []any{"a\n\n", map[string]any{"f": 1}},
		},
		"removed entry before a commented sequence in a sequence": {
			input:   "- |+\n  a\n\n- c: 1\n\n-\n\n  # h\n  - 1\n",
			edit:    removeSecondItem,
			want:    stringtest.LinesLF("- |+", "  a", "", "- - 1"),
			decoded: []any{"a\n\n", []any{1}},
		},
		// The parser puts the comment on the entry f. Only a program puts
		// it on the mapping.
		"removed entry before a commented mapping in a sequence": {
			input: "- |+\n  a\n\n- c: 1\n\n-\n\n  # h\n  f: 1\n  g: 2\n",
			edit: func(t *testing.T, node ast.Node) {
				t.Helper()

				removeSecondItem(t, node)

				m := mapping(t, sequence(t, node).Values[1])
				comment := m.Values[0].GetComment()
				require.NotNil(t, comment)
				require.NoError(t, m.SetComment(comment))
				require.NoError(t, m.Values[0].SetComment(nil))
			},
			want:    stringtest.LinesLF("- |+", "  a", "", "- f: 1", "  g: 2"),
			decoded: []any{"a\n\n", map[string]any{"f": 1, "g": 2}},
		},
		"entry moved above the block": {
			input: "d: |+\n  a\n\nc: 1\nf: 1\n",
			edit: func(t *testing.T, node ast.Node) {
				t.Helper()

				m := mapping(t, node)
				m.Values[0], m.Values[1] = m.Values[1], m.Values[0]
			},
			want:    stringtest.LinesLF("c: 1", "d: |+", "  a", "", "f: 1"),
			decoded: map[string]any{"c": 1, "d": "a\n\n", "f": 1},
		},
		"value replaced with a string": {
			input: "d: 1\n\nf: 1\n",
			edit: func(t *testing.T, node ast.Node) {
				t.Helper()

				str := ast.String(token.New("a\n\n", "a\n\n", &token.Position{Line: 1, Column: 1, IndentNum: 2}))
				mapping(t, node).Values[0].Value = str
			},
			want:    stringtest.LinesLF("d: |+", "  a", "", "f: 1"),
			decoded: map[string]any{"d": "a\n\n", "f": 1},
		},
		// The blank line between the comment and the entry stands above
		// the comment in the text of the go-yaml printer.
		"unchanged entries around a comment between blank lines": {
			input:   "- |+\n  a\n\n# h\n\n- f: 1\n",
			want:    stringtest.LinesLF("- |+", "  a", "", "- f: 1"),
			decoded: []any{"a\n\n", map[string]any{"f": 1}},
		},
		// The block prints in double quotes, so the encoder keeps the
		// blank line before f.
		"block of line breaks alone": {
			input:   "d: |+\n\n\nc: 1\n\nf: 1\n",
			edit:    removeSecond,
			want:    stringtest.LinesLF(`d: "\n\n"`, "", "f: 1"),
			decoded: map[string]any{"d": "\n\n", "f": 1},
		},
		// The blank line before f does not follow a kept block, so the
		// encoder keeps it.
		"clipped block": {
			input:   "d: |\n  a\n\nc: 1\n\nf: 1\n",
			edit:    removeSecond,
			want:    stringtest.LinesLF("d: |", "  a", "", "f: 1"),
			decoded: map[string]any{"d": "a\n", "f": 1},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			node := yamltest.FirstDocument(t, tc.input).AST()
			if tc.edit != nil {
				tc.edit(t, node)
			}

			before := node.String()

			got, err := encoder.Marshal(t.Context(), node)
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))
			assert.Equal(t, before, node.String(), "Marshal does not change the node")

			decoded, err := yamltest.FirstDocument(t, string(got)).Decode[any](t.Context())
			require.NoError(t, err)
			assert.EqualValues(t, wideInts(tc.decoded), wideInts(decoded))

			got, err = encoder.Marshal(t.Context(), map[string]any{"k": node})
			require.NoError(t, err)

			decoded, err = yamltest.FirstDocument(t, string(got)).Decode[any](t.Context())
			require.NoError(t, err)
			assert.EqualValues(t, wideInts(map[string]any{"k": tc.decoded}), wideInts(decoded))
		})
	}
}

func FuzzMarshal(f *testing.F) {
	for _, seed := range []string{
		"",
		"a: 1\nb: [x, 2.5, true, null, -3]\nc: {d: {}, e: []}\n",
		"- .nan\n- -.inf\n- 0x1F\n- 1e300\n- 1.0\n- 18446744073709551615\n",
		"- !!int \"42\"\n- !!str 42\n- !!float 1\n- !!bool \"true\"\n",
		"- !!binary aGk=\n- !!timestamp 2020-01-01\n",
		"- \"\"\n- ' a '\n- \"#b\"\n- 'c: d'\n- \"- e\"\n- 'null'\n- '1'\n- 'yes'\n- '<<'\n",
		"- \"a\\tb\\x07\\u0085\\u2028\\ufeff\\\\\"\n- \"\\n\\n x\\n\"\n- \"\\r\\n\"\n",
		"lit: |+\n  one\n\n   two\n\nfold: >-\n  three\n  four\n",
		"a: &a {b: 1}\nc: {<<: *a, d: *a}\n? 'x y'\n: z\n1: 2\ntrue: 3\n",
		"a: 1\n---\nb\n",
	} {
		f.Add([]byte(seed))
	}

	f.Fuzz(func(t *testing.T, text []byte) {
		t.Parallel()

		for _, doc := range niceyaml.NewSourceFromBytes(text).Documents() {
			want, err := doc.Decode[any](t.Context())
			if err != nil {
				continue
			}

			// Marshal writes a []byte and a time.Time as other values.
			if yamltest.HoldsBytesOrTime(want) {
				continue
			}

			out, err := encoder.Marshal(t.Context(), want)
			require.NoError(t, err)

			// The output writes out each alias of text, so it can be longer
			// than the byte limit.
			got, err := yamltest.FirstDocument(t, string(out), yamltest.NoSizeLimits()...).Decode[any](t.Context())
			require.NoError(t, err, "decode the output %q", out)
			require.True(t, yamltest.SameValue(wideInts(want), wideInts(got)),
				"the output %q of %#v decodes to %#v", out, want, got)
		}
	})
}

// wideInts returns v, a value of a decode into any, with each integer that
// an int64 holds as an int64. Such a decode reads the integer 42 as a
// uint64 and "!!int 42" as an int, and wideInts makes the two equal.
func wideInts(v any) any {
	switch x := v.(type) {
	case int:
		return int64(x)

	case uint64:
		if x <= math.MaxInt64 {
			return int64(x)
		}

		return x

	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = wideInts(e)
		}

		return out

	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = wideInts(e)
		}

		return out

	default:
		return v
	}
}

func TestMarshal_anchoredPointer(t *testing.T) {
	t.Parallel()

	type fields struct {
		W int `yaml:"w"`
	}

	type inner struct {
		P *fields `yaml:"p"`
		W int     `yaml:"w"`
	}

	type auto struct {
		B *fields `yaml:"b,omitempty"`
		V *fields `yaml:",inline,anchor"`
	}

	type autoMap struct {
		V *map[string]int `yaml:",inline,anchor"`
	}

	type sibling struct {
		V *fields `yaml:",inline,anchor"`
		S int     `yaml:"s"`
	}

	type alias struct {
		V *fields `yaml:",inline,alias"`
	}

	type root struct {
		A *fields         `yaml:"a,anchor=x"`
		B *fields         `yaml:"b,anchor=x"`
		C *fields         `yaml:"c"`
		D *inner          `yaml:"d,anchor=x"`
		E []auto          `yaml:"e"`
		F autoMap         `yaml:"f"`
		G *map[string]int `yaml:"g"`
		H sibling         `yaml:"h"`
		I alias           `yaml:"i"`
		J *fields         `yaml:"j"`
	}

	first, second, third := &fields{W: 1}, &fields{W: 2}, &fields{W: 3}
	shared := &map[string]int{"a": 1}
	value := root{
		A: first,
		B: second,
		C: first,
		D: &inner{P: second, W: 5},
		E: []auto{{V: &fields{W: 4}}, {B: first, V: &fields{W: 6}}},
		F: autoMap{V: shared},
		G: shared,
		H: sibling{V: third, S: 7},
		I: alias{V: third},
		J: third,
	}

	got, err := encoder.Marshal(t.Context(), value)
	require.NoError(t, err)
	assert.Equal(t, stringtest.LinesLF(
		"a: &x",
		"  w: 1",
		"b: &x",
		"  w: 2",
		"c:",
		"  w: 1",
		"d: &x",
		"  p:",
		"    w: 2",
		"  w: 5",
		"e:",
		"- &anchor",
		"  w: 4",
		"- &anchor",
		"  b:",
		"    w: 1",
		"  w: 6",
		"f: &anchor",
		"  a: 1",
		"g: *anchor",
		"h: &anchor",
		"  w: 3",
		"  s: 7",
		"i:",
		"  <<: *anchor",
		"j:",
		"  w: 3",
	), string(got))

	decoded, err := yamltest.FirstDocument(t, string(got)).Decode[root](t.Context())
	require.NoError(t, err)
	assert.Equal(t, value, decoded)
}

// TestMarshal_anchorInMapKey checks that a decode reads each pointer of a
// map whose key and value hold anchors of one name.
func TestMarshal_anchorInMapKey(t *testing.T) {
	t.Parallel()

	type fields struct {
		W int `yaml:"w"`
	}

	type anchored struct {
		P *fields `yaml:"p,anchor=x"`
	}

	first, second := &fields{W: 1}, &fields{W: 2}

	tcs := map[string]any{
		"map":       map[anchored]anchored{{P: first}: {P: second}},
		"map slice": yaml.MapSlice{{Key: anchored{P: first}, Value: anchored{P: second}}},
	}

	for name, value := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := encoder.Marshal(t.Context(), struct {
				M any     `yaml:"m"`
				D *fields `yaml:"d"`
				E *fields `yaml:"e"`
			}{M: value, D: second, E: first})
			require.NoError(t, err)
			assert.Equal(t, stringtest.LinesLF(
				"m:",
				"  ? {p: &x {w: 1}}",
				"  :",
				"    p: &x",
				"      w: 2",
				"d: *x",
				"e:",
				"  w: 1",
			), string(got))

			// The pointer in the key prevents a comparison of the map.
			type pointers struct {
				D *fields `yaml:"d"`
				E *fields `yaml:"e"`
			}

			decoded, err := yamltest.FirstDocument(t, string(got)).Decode[pointers](t.Context())
			require.NoError(t, err)
			assert.Equal(t, pointers{D: second, E: first}, decoded)
		})
	}
}

// TestMarshal_inlineMergeKey checks that a decode reads two inline pointers
// that anchors hold, and that the encode fails when each needs a merge key.
func TestMarshal_inlineMergeKey(t *testing.T) {
	t.Parallel()

	type fields struct {
		W int `yaml:"w"`
	}

	type quota struct {
		Q int `yaml:"q"`
	}

	type inline struct {
		V *fields `yaml:",inline"`
		U *quota  `yaml:",inline"`
	}

	type inlineAlias struct {
		V *fields `yaml:",inline,alias"`
		U *quota  `yaml:",inline,alias"`
	}

	type root struct {
		A *fields      `yaml:"a,anchor=x"`
		B *quota       `yaml:"b,anchor=y"`
		C *inline      `yaml:"c,omitempty"`
		D *inlineAlias `yaml:"d,omitempty"`
	}

	p, q := &fields{W: 1}, &quota{Q: 5}
	value := root{A: p, B: q, C: &inline{V: p, U: q}}

	got, err := encoder.Marshal(t.Context(), value)
	require.NoError(t, err)
	assert.Equal(t, stringtest.LinesLF(
		"a: &x",
		"  w: 1",
		"b: &y",
		"  q: 5",
		"c:",
		"  <<: *x",
		"  q: 5",
	), string(got))

	decoded, err := yamltest.FirstDocument(t, string(got)).Decode[root](t.Context())
	require.NoError(t, err)
	assert.Equal(t, value, decoded)

	_, err = encoder.Marshal(t.Context(), root{A: p, B: q, D: &inlineAlias{V: p, U: q}})
	require.ErrorIs(t, err, encoder.ErrEncode)
	require.ErrorContains(t, err, "inline fields put two merge keys into one mapping")
}

// mergeKeyFields is the struct of the pointers in TestMarshal_inlineMergeKeyName.
type mergeKeyFields struct {
	W int `yaml:"w"`
}

// mergeKeyDoc holds an anchored pointer ahead of a struct that can merge its
// alias.
type mergeKeyDoc[C any] struct {
	A *mergeKeyFields `yaml:"a,anchor=x"`
	C C               `yaml:"c"`
}

// TestMarshal_inlineMergeKeyName checks that the encode fails when one mapping
// holds the string key "<<" and the merge key of an inline field. A decode
// reads the two as one key.
func TestMarshal_inlineMergeKeyName(t *testing.T) {
	t.Parallel()

	type fields = mergeKeyFields

	type nameFirst struct {
		X fields  `yaml:"<<"`
		U *fields `yaml:",inline"`
	}

	type nameLast struct {
		U *fields `yaml:",inline"`
		X fields  `yaml:"<<"`
	}

	type aliasName struct {
		X *fields `yaml:"<<,alias"`
		U *fields `yaml:",inline"`
	}

	type inlineAlias struct {
		X fields  `yaml:"<<"`
		U *fields `yaml:",inline,alias"`
	}

	type inner struct {
		I *fields `yaml:",inline"`
	}

	type inlineStruct struct {
		X fields `yaml:"<<"`
		U inner  `yaml:",inline"`
	}

	type omittedName struct {
		X fields  `yaml:"<<,omitempty"`
		U *fields `yaml:",inline"`
	}

	type inlineEntries struct {
		M yaml.MapSlice `yaml:",inline"`
	}

	type named struct {
		X fields `yaml:"<<"`
		Z int    `yaml:"z"`
	}

	type sharedPair struct {
		U *named `yaml:",inline"`
		V *named `yaml:",inline"`
	}

	type sharedDoc struct {
		A *named     `yaml:"a,anchor=x"`
		C sharedPair `yaml:"c"`
	}

	const twoEntries = `inline fields put two different entries for the key "<<" into one mapping`

	p := &fields{W: 1}
	n := &named{X: fields{W: 2}, Z: 3}

	tcs := map[string]struct {
		input any
		want  string
		err   string
		// Reports whether want holds a key twice, so that a decode refuses it.
		repeats bool
	}{
		"field before an inline pointer": {
			input: mergeKeyDoc[nameFirst]{A: p, C: nameFirst{X: fields{W: 2}, U: p}},
			err:   twoEntries,
		},
		"field after an inline pointer": {
			input: mergeKeyDoc[nameLast]{A: p, C: nameLast{U: p, X: fields{W: 2}}},
			err:   twoEntries,
		},
		"alias field beside an inline pointer": {
			input: mergeKeyDoc[aliasName]{A: p, C: aliasName{X: p, U: p}},
			err:   twoEntries,
		},
		"field beside an inline alias field": {
			input: mergeKeyDoc[inlineAlias]{A: p, C: inlineAlias{X: fields{W: 2}, U: p}},
			err:   twoEntries,
		},
		"field beside an inline struct with an inline pointer": {
			input: mergeKeyDoc[inlineStruct]{A: p, C: inlineStruct{X: fields{W: 2}, U: inner{I: p}}},
			err:   twoEntries,
		},
		"omitted field beside an inline pointer": {
			input: mergeKeyDoc[omittedName]{A: p, C: omittedName{U: p}},
			want: stringtest.LinesLF(
				"a: &x",
				"  w: 1",
				"c:",
				"  <<: *x",
			),
		},
		"field beside an inline pointer without an anchor": {
			input: mergeKeyDoc[nameFirst]{A: p, C: nameFirst{X: fields{W: 2}, U: &fields{W: 2}}},
			want: stringtest.LinesLF(
				"a: &x",
				"  w: 1",
				"c:",
				`  "<<":`,
				"    w: 2",
				"  w: 2",
			),
		},
		"field inside a pointer in full beside a merge": {
			input: sharedDoc{A: n, C: sharedPair{U: n, V: n}},
			want: stringtest.LinesLF(
				"a: &x",
				`  "<<":`,
				"    w: 2",
				"  z: 3",
				"c:",
				"  <<: *x",
				"  z: 3",
			),
		},
		"two string keys in one inline field": {
			input:   inlineEntries{M: yaml.MapSlice{{Key: "<<", Value: 1}, {Key: "<<", Value: 2}}},
			want:    "\"<<\": 1\n\"<<\": 2\n",
			repeats: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := encoder.Marshal(t.Context(), tc.input)
			if tc.err != "" {
				require.ErrorIs(t, err, encoder.ErrEncode)
				require.ErrorContains(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))

			if tc.repeats {
				return
			}

			decoded := reflect.New(reflect.TypeOf(tc.input))
			require.NoError(t, yamltest.FirstDocument(t, string(got)).DecodeInto(t.Context(), decoded.Interface()))
			assert.Equal(t, tc.input, decoded.Elem().Interface())
		})
	}
}

// TestMarshal_inlineNilAliasField checks that a decode does not set a nil
// field with the inline and alias options in the struct of an inline pointer
// that an anchor holds.
func TestMarshal_inlineNilAliasField(t *testing.T) {
	t.Parallel()

	type fields struct {
		W int `yaml:"w"`
	}

	type holder struct {
		A *fields `yaml:"a,anchor=y"`
		B *fields `yaml:",inline,alias"`
	}

	type inline struct {
		V *holder `yaml:",inline"`
	}

	type root struct {
		A *holder `yaml:"a,anchor=x"`
		D inline  `yaml:"d"`
	}

	shared := &holder{A: &fields{W: 1}}
	value := root{A: shared, D: inline{V: shared}}

	got, err := encoder.Marshal(t.Context(), value)
	require.NoError(t, err)
	assert.Equal(t, stringtest.LinesLF(
		"a: &x",
		"  a: &y",
		"    w: 1",
		"d:",
		"  a: *y",
	), string(got))

	decoded, err := yamltest.FirstDocument(t, string(got)).Decode[root](t.Context())
	require.NoError(t, err)
	assert.Equal(t, value, decoded)
}

// TestMarshal_inlineSetAliasField checks a struct with a field that has the
// inline and alias options, when an inline field holds an anchored pointer to
// that struct. A decode does not give the inner field a key of the struct.
func TestMarshal_inlineSetAliasField(t *testing.T) {
	t.Parallel()

	type fields struct {
		W int `yaml:"w"`
	}

	type holder struct {
		W int     `yaml:"w"`
		B *fields `yaml:",inline,alias"`
	}

	type inline struct {
		V *holder `yaml:",inline"`
	}

	type root struct {
		F *fields `yaml:"f,anchor=y"`
		A *holder `yaml:"a,anchor=x"`
		D inline  `yaml:"d"`
	}

	inner := &fields{W: 1}
	shared := &holder{W: 5, B: inner}
	value := root{F: inner, A: shared, D: inline{V: shared}}

	got, err := encoder.Marshal(t.Context(), value)
	require.NoError(t, err)
	assert.Equal(t, stringtest.LinesLF(
		"f: &y",
		"  w: 1",
		"a: &x",
		"  w: 5",
		"  <<: *y",
		"d:",
		"  w: 5",
		"  <<: *y",
	), string(got))

	decoded, err := yamltest.FirstDocument(t, string(got)).Decode[root](t.Context())
	require.NoError(t, err)
	assert.Equal(t, value, decoded)
}

// TestMarshal_inlineRepeatedKey checks that a decode reads one entry into two
// inline fields that hold it. It also checks that the encode fails when the
// values of the key differ.
func TestMarshal_inlineRepeatedKey(t *testing.T) {
	t.Parallel()

	type fields struct {
		W int `yaml:"w"`
	}

	type pointers struct {
		V *fields `yaml:",inline"`
		U *fields `yaml:",inline"`
	}

	type structs struct {
		V fields `yaml:",inline"`
		U fields `yaml:",inline"`
	}

	value := pointers{V: &fields{W: 1}, U: &fields{W: 1}}

	got, err := encoder.Marshal(t.Context(), value)
	require.NoError(t, err)
	assert.Equal(t, "w: 1\n", string(got))

	decoded, err := yamltest.FirstDocument(t, string(got)).Decode[pointers](t.Context())
	require.NoError(t, err)
	assert.Equal(t, value, decoded)

	_, err = encoder.Marshal(t.Context(), structs{V: fields{W: 1}, U: fields{W: 2}})
	require.ErrorIs(t, err, encoder.ErrEncode)
	require.ErrorContains(t, err, `inline fields put two different entries for the key "w" into one mapping`)
}

// TestMarshal_inlineReplacedAnchor checks inline fields whose YAML has an
// anchor in an entry that another field replaces. The encode fails when an
// alias in another entry of that YAML reads the anchor.
func TestMarshal_inlineReplacedAnchor(t *testing.T) {
	t.Parallel()

	type replacing struct {
		V rawYAML `yaml:",inline"`
		C int     `yaml:"c"`
	}

	type anchored struct {
		A int       `yaml:"a,anchor=x"`
		B replacing `yaml:"b"`
	}

	type plain struct {
		B replacing `yaml:"b"`
	}

	type config struct {
		Dev  ast.Node `yaml:"dev"`
		Port int      `yaml:"port"`
		Rest ast.Node `yaml:",inline"`
	}

	decoded, err := yamltest.FirstDocument(t, stringtest.LinesLF(
		"dev:",
		"  port: &p 80",
		"port: &p 90",
		"probe: *p",
	)).Decode[config](t.Context())
	require.NoError(t, err)

	value := replacing{V: "c: &x 1\ne: *x", C: 4}

	tcs := map[string]struct {
		input any
		err   string
		opts  []encoder.Option
	}{
		"marshaler after an anchor of the name": {
			input: anchored{A: 7, B: value},
			err:   "value does not encode: alias *x reads an anchor in an entry that another field replaces",
		},
		"marshaler without another anchor": {
			input: plain{B: value},
			err:   "value does not encode: alias *x reads an anchor in an entry that another field replaces",
		},
		"marshaler with an anchor of the name in a reference document": {
			input: plain{B: value},
			opts:  []encoder.Option{encoder.WithReferences(niceyaml.NewSourceFromString("r: &x 9"))},
			err:   "value does not encode: alias *x reads an anchor in an entry that another field replaces",
		},
		"decoded AST node": {
			input: decoded,
			err:   "value does not encode: alias *p reads an anchor in an entry that another field replaces",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := encoder.Marshal(t.Context(), tc.input, tc.opts...)
			require.ErrorIs(t, err, encoder.ErrEncode)
			require.EqualError(t, err, tc.err)
		})
	}
}

// TestMarshal_anchorInsideItsName checks anchors that hold an anchor of
// their own name. An alias after both reads the inner anchor in a decode,
// and the encoder writes and refuses the alias by the same rule.
func TestMarshal_anchorInsideItsName(t *testing.T) {
	t.Parallel()

	t.Run("pointers", func(t *testing.T) {
		t.Parallel()

		type inner struct {
			Q int `yaml:"q,anchor=x"`
		}

		type inline struct {
			V *inner `yaml:",inline"`
		}

		type outer struct {
			C *inner `yaml:"c,anchor=y"`
			W int    `yaml:"w"`
		}

		type root struct {
			A *inner `yaml:"a,anchor=x"`
			B inline `yaml:"b"`
			C *inner `yaml:"c"`
			D *outer `yaml:"d,anchor=y"`
			E *outer `yaml:"e"`
			F *inner `yaml:"f"`
		}

		shared, nested := &inner{Q: 1}, &outer{C: &inner{Q: 2}, W: 3}
		value := root{A: shared, B: inline{V: shared}, C: shared, D: nested, E: nested, F: nested.C}

		got, err := encoder.Marshal(t.Context(), value)
		require.NoError(t, err)
		assert.Equal(t, stringtest.LinesLF(
			"a: &x",
			"  q: &x 1",
			"b:",
			"  q: 1",
			"c:",
			"  q: 1",
			"d: &y",
			"  c: &y",
			"    q: &x 2",
			"  w: 3",
			"e:",
			"  c: *y",
			"  w: 3",
			"f: *y",
		), string(got))

		decoded, err := yamltest.FirstDocument(t, string(got)).Decode[root](t.Context())
		require.NoError(t, err)
		assert.Equal(t, value, decoded)
	})

	t.Run("marshaler's YAML", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			input string
			want  any
			// The errors of the encode and of the decode, or empty.
			err, decodeErr string
		}{
			"merge of a mapping in a mapping": {
				input: "a: &x {k: 1, b: &x {k: 2}}\nc: {<<: *x}\n",
				want: map[string]any{
					"a": map[string]any{"k": uint64(1), "b": map[string]any{"k": uint64(2)}},
					"c": map[string]any{"k": uint64(2)},
				},
			},
			"merge of a scalar in a mapping": {
				input:     "a: &x {k: 1, b: &x 1}\nc: {<<: *x}\n",
				err:       "value does not encode: merge key reads a scalar, not a mapping",
				decodeErr: "expected mapping, got integer",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				got, err := encoder.Marshal(t.Context(), rawYAML(tc.input))
				if tc.err != "" {
					require.ErrorIs(t, err, encoder.ErrEncode)
					require.EqualError(t, err, tc.err)
				} else {
					require.NoError(t, err)
					assert.Equal(t, tc.input, string(got))
				}

				decoded, err := yamltest.FirstDocument(t, tc.input).Decode[any](t.Context())
				if tc.decodeErr != "" {
					require.ErrorIs(t, err, niceyaml.ErrWrongKind)
					require.ErrorContains(t, err, tc.decodeErr)

					return
				}

				require.NoError(t, err)
				assert.Equal(t, tc.want, decoded)
			})
		}
	})
}

func TestMarshal_inlineNamedAnchor(t *testing.T) {
	t.Parallel()

	type inlineMap struct {
		V map[string]any `yaml:",inline,anchor=x"`
	}

	type inlinePointer struct {
		V *map[string]int `yaml:",inline,anchor=x"`
		S int             `yaml:"s"`
	}

	type fields struct {
		W int `yaml:"w"`
	}

	type before struct {
		B *fields `yaml:"b,omitempty"`
		V *fields `yaml:",inline,anchor=x"`
	}

	type after struct {
		V *fields `yaml:",inline,anchor=x"`
		B *fields `yaml:"b,omitempty"`
	}

	type recursive struct {
		V     *fields    `yaml:",inline,anchor=x"`
		Child *recursive `yaml:"child,omitempty"`
	}

	type root struct {
		M inlineMap       `yaml:"m"`
		P []inlinePointer `yaml:"p"`
		B *map[string]int `yaml:"b"`
		F []before        `yaml:"f"`
		G []after         `yaml:"g"`
		H recursive       `yaml:"h"`
		I *fields         `yaml:"i"`
	}

	shared := &map[string]int{"a": 1}
	first, second := &fields{W: 1}, &fields{W: 2}
	value := root{
		M: inlineMap{V: map[string]any{"a": "b"}},
		P: []inlinePointer{{V: shared, S: 2}},
		B: shared,
		F: []before{{V: first}, {B: first, V: second}},
		G: []after{{V: &fields{W: 3}}, {V: &fields{W: 4}, B: second}},
		H: recursive{V: first, Child: &recursive{V: second}},
		I: second,
	}

	got, err := encoder.Marshal(t.Context(), value)
	require.NoError(t, err)
	assert.Equal(t, stringtest.LinesLF(
		"m: &x",
		"  a: b",
		"p:",
		"- &x",
		"  a: 1",
		"  s: 2",
		"b:",
		"  a: 1",
		"f:",
		"- &x",
		"  w: 1",
		"- &x",
		"  b:",
		"    w: 1",
		"  w: 2",
		"g:",
		"- &x",
		"  w: 3",
		"- &x",
		"  w: 4",
		"  b:",
		"    w: 2",
		"h: &x",
		"  w: 1",
		"  child: &x",
		"    w: 2",
		"i: *x",
	), string(got))

	// The inline map of a pointer field also reads the key of S.
	want := value
	want.P = []inlinePointer{{V: &map[string]int{"a": 1, "s": 2}, S: 2}}

	decoded, err := yamltest.FirstDocument(t, string(got)).Decode[root](t.Context())
	require.NoError(t, err)
	assert.Equal(t, want, decoded)

	_, err = encoder.Marshal(t.Context(), struct {
		A inlineMap `yaml:"a,anchor=y"`
	}{A: value.M})
	require.ErrorIs(t, err, encoder.ErrEncode)
	require.ErrorContains(t, err, `the anchors "y" and "x" sit on one value`)
}

// TestMarshal_inlineAnchorLayout checks the column of the mapping of a struct
// with an inline anchor. Below a key, the mapping starts one indent right of
// the key. At the root, it starts at the first column.
func TestMarshal_inlineAnchorLayout(t *testing.T) {
	t.Parallel()

	type fields struct {
		W int `yaml:"w"`
	}

	type named struct {
		V fields `yaml:",inline,anchor=x"`
	}

	type unnamed struct {
		V fields `yaml:",inline,anchor"`
	}

	tcs := map[string]struct {
		value any
		want  string
	}{
		"named at the root": {
			value: named{V: fields{W: 1}},
			want:  "&x\nw: 1\n",
		},
		"named in a slice": {
			value: []named{{V: fields{W: 1}}},
			want:  "- &x\n  w: 1\n",
		},
		"named under a key": {
			value: map[string]any{"k": named{V: fields{W: 1}}},
			want:  "k: &x\n  w: 1\n",
		},
		"unnamed at the root": {
			value: &unnamed{V: fields{W: 1}},
			want:  "&anchor\nw: 1\n",
		},
		"unnamed in a slice": {
			value: []unnamed{{V: fields{W: 1}}},
			want:  "- &anchor\n  w: 1\n",
		},
		"unnamed under a key": {
			value: map[string]any{"k": unnamed{V: fields{W: 1}}},
			want:  "k: &anchor\n  w: 1\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := encoder.Marshal(t.Context(), tc.value)
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))
		})
	}
}

func TestMarshal_anchorAtSharedAddress(t *testing.T) {
	t.Parallel()

	type inner struct {
		W int `yaml:"w"`
	}

	type outer struct {
		G inner `yaml:"g"`
		H int   `yaml:"h"`
	}

	type inline struct {
		V *outer `yaml:",inline,anchor=y"`
	}

	type pointer *outer

	type root struct {
		A *outer  `yaml:"a,anchor=x"`
		B *inner  `yaml:"b"`
		C *outer  `yaml:"c"`
		D inline  `yaml:"d"`
		E *inner  `yaml:"e"`
		F *[2]int `yaml:"f,anchor=z"`
		G []int   `yaml:"g"`
		H *int    `yaml:"h"`
		I pointer `yaml:"i"`
	}

	first, second := &outer{G: inner{W: 1}, H: 2}, &outer{G: inner{W: 3}, H: 4}
	array := &[2]int{5, 6}
	value := root{
		A: first,
		B: &first.G,
		C: first,
		D: inline{V: second},
		E: &second.G,
		F: array,
		G: array[:1],
		H: &array[0],
		I: first,
	}

	got, err := encoder.Marshal(t.Context(), value)
	require.NoError(t, err)
	assert.Equal(t, stringtest.LinesLF(
		"a: &x",
		"  g:",
		"    w: 1",
		"  h: 2",
		"b:",
		"  w: 1",
		"c: *x",
		"d: &y",
		"  g:",
		"    w: 3",
		"  h: 4",
		"e:",
		"  w: 3",
		"f: &z",
		"- 5",
		"- 6",
		"g:",
		"- 5",
		"h: 5",
		"i: *x",
	), string(got))

	decoded, err := yamltest.FirstDocument(t, string(got)).Decode[root](t.Context())
	require.NoError(t, err)
	assert.Equal(t, value, decoded)
	assert.Same(t, (*outer)(decoded.I), decoded.A)
}

// freshPointer is a number whose marshaler returns a struct with an anchored
// pointer that it creates. The marshaler first collects the pointers that
// earlier calls created, so a new pointer can take the address of one.
type freshPointer int

// freshPointerFields is the struct that a freshPointer encodes as.
type freshPointerFields struct {
	P *freshPointerTarget `yaml:"p,anchor=x"`
}

// freshPointerTarget is the value that the pointer of a freshPointerFields
// refers to.
type freshPointerTarget struct {
	W int    `yaml:"w"`
	S string `yaml:"s"`
}

func (p freshPointer) MarshalYAML() (any, error) {
	runtime.GC()

	return freshPointerFields{P: &freshPointerTarget{W: int(p)}}, nil
}

func TestMarshal_anchorOnFreshPointer(t *testing.T) {
	t.Parallel()

	items := make([]freshPointer, 50)
	want := make([]freshPointerFields, len(items))

	for i := range items {
		items[i] = freshPointer(i)
		want[i].P = &freshPointerTarget{W: i}
	}

	got, err := encoder.Marshal(t.Context(), items)
	require.NoError(t, err)
	assert.NotContains(t, string(got), "*x")

	decoded, err := yamltest.FirstDocument(t, string(got)).Decode[[]freshPointerFields](t.Context())
	require.NoError(t, err)
	assert.Equal(t, want, decoded)
}

// nodeField holds an [ast.Node] under a key.
type nodeField struct {
	Dev ast.Node `yaml:"dev"`
}

// nestedNodeField holds a [nodeField] under a key.
type nestedNodeField struct {
	A nodeField `yaml:"a"`
}

// inlineNodeAfter holds an inline [ast.Node] after another field.
type inlineNodeAfter struct {
	A    int      `yaml:"a"`
	Rest ast.Node `yaml:",inline"`
}

// inlineNodeOnly holds an inline [ast.Node] as its only field, under a key.
type inlineNodeOnly struct {
	V struct {
		Rest ast.Node `yaml:",inline"`
	} `yaml:"v"`
}

// inlineNodeItems holds a sequence of [inlineNodeAfter] values.
type inlineNodeItems struct {
	S []inlineNodeAfter `yaml:"s"`
}

// inlineNodeField holds an [inlineNodeAfter] under a key.
type inlineNodeField struct {
	V inlineNodeAfter `yaml:"v"`
}

// inlineNodeBefore holds an inline [ast.Node] before another field, under a
// key.
type inlineNodeBefore struct {
	V struct {
		Rest ast.Node `yaml:",inline"`
		Z    int      `yaml:"z"`
	} `yaml:"v"`
}

// roundTripAs decodes text into a T and returns the encode of that value.
func roundTripAs[T any](t *testing.T, text string, opts ...encoder.Option) string {
	t.Helper()

	v, err := yamltest.FirstDocument(t, text).Decode[T](t.Context())
	require.NoError(t, err)

	got, err := encoder.Marshal(t.Context(), v, opts...)
	require.NoError(t, err)

	return string(got)
}

// TestMarshal_columnsAST checks that an [ast.Node] field encodes at the column
// where the encoder starts a collection of its own. So the text does not
// change with each decode and encode.
func TestMarshal_columnsAST(t *testing.T) {
	t.Parallel()

	pretty := []encoder.Option{encoder.Pretty()}

	tcs := map[string]struct {
		// Decodes and encodes a text.
		round func(t *testing.T, text string, opts ...encoder.Option) string
		input string
		// Holds the text of each round. An empty want stands for input.
		want string
		opts []encoder.Option
	}{
		"mapping in a field": {
			round: roundTripAs[nodeField],
			input: "dev:\n  port:\n    x: 1\n",
		},
		"mapping in a field with Pretty": {
			round: roundTripAs[nodeField],
			input: "dev:\n  port:\n    x: 1\n",
			opts:  pretty,
		},
		"mapping in a field with a wider indent": {
			round: roundTripAs[nodeField],
			input: "dev:\n    port:\n        x: 1\n",
			want:  "dev:\n  port:\n      x: 1\n",
		},
		"sequence in a field with Pretty": {
			round: roundTripAs[nodeField],
			input: "dev:\n  - x\n",
			opts:  pretty,
		},
		"indented sequence in a field": {
			round: roundTripAs[nodeField],
			input: "dev:\n  - x\n",
			want:  "dev:\n- x\n",
		},
		"mapping in a nested field": {
			round: roundTripAs[nestedNodeField],
			input: "a:\n  dev:\n    port:\n      x: 1\n",
		},
		"sequence in a nested field": {
			round: roundTripAs[nestedNodeField],
			input: "a:\n  dev:\n  - x\n",
		},
		"sequence in a nested field with Pretty": {
			round: roundTripAs[nestedNodeField],
			input: "a:\n  dev:\n    - x\n",
			opts:  pretty,
		},
		"tagged mapping in a nested field": {
			round: roundTripAs[nestedNodeField],
			input: "a:\n  dev: !t\n    a: 1\n",
		},
		"tagged sequence in a nested field": {
			round: roundTripAs[nestedNodeField],
			input: "a:\n  dev: !t\n  - a: 1\n",
		},
		"inline node in a sequence": {
			round: roundTripAs[inlineNodeItems],
			input: "s:\n- a: 1\n  b: 2\n",
		},
		"inline node in a sequence with Pretty": {
			round: roundTripAs[inlineNodeItems],
			input: "s:\n  - a: 1\n    b: 2\n",
			opts:  pretty,
		},
		"inline node after a field": {
			round: roundTripAs[inlineNodeField],
			input: "v:\n  a: 1\n  b: 2\n",
		},
		"inline node before a field": {
			round: roundTripAs[inlineNodeBefore],
			input: "v:\n  b: 2\n  z: 3\n",
		},
		"inline flow node after a field": {
			round: roundTripAs[inlineNodeField],
			input: "v: {a: 1, b: 2}\n",
			want:  "v:\n  a: 1\n  b: 2\n",
		},
		"inline flow node at the root": {
			round: roundTripAs[inlineNodeAfter],
			input: "{a: 1, b: 2}\n",
			want:  "a: 1\nb: 2\n",
		},
		"inline flow node before a field": {
			round: roundTripAs[inlineNodeBefore],
			input: "v: {b: 2, z: 3}\n",
			want:  "v:\n  b: 2\n  z: 3\n",
		},
		"inline flow node as the only field": {
			round: roundTripAs[inlineNodeOnly],
			input: "v: {a: 1, b: 2}\n",
			want:  "v:\n  a: 1\n  b: 2\n",
		},
		"inline flow node in a sequence with Pretty": {
			round: roundTripAs[inlineNodeItems],
			input: "s:\n  - {b: 2, a: 1}\n",
			want:  "s:\n  - a: 1\n    b: 2\n",
			opts:  pretty,
		},
		"tagged sequence at the root": {
			round: roundTripAs[ast.Node],
			input: "!t\n- 1\n- 2\n",
		},
		"tagged sequence at the root with Pretty": {
			round: roundTripAs[ast.Node],
			input: "!t\n- 1\n- 2\n",
			opts:  pretty,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			want := cmp.Or(tc.want, tc.input)
			text := tc.input

			for range 4 {
				text = tc.round(t, text, tc.opts...)
				assert.Equal(t, want, text)
			}
		})
	}
}

// TestMarshal_inlineFlowText checks that an explicit key in the flow mapping
// of an inline marshaler encodes at the column of the other fields.
func TestMarshal_inlineFlowText(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		text rawYAML
		want string
	}{
		"sequence key": {
			text: "{? [x, y] : 1, c: 1}",
			want: "a: 1\n? [x, y]\n: 1\nc: 1\n",
		},
		"mapping key with a line left of it": {
			text: "{b: 1, ? {\n  x: 1} : 2}",
			want: "a: 1\nb: 1\n? {x: 1}\n: 2\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := encoder.Marshal(t.Context(), struct {
				A    int     `yaml:"a"`
				Rest rawYAML `yaml:",inline"`
			}{A: 1, Rest: tc.text})
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))
		})
	}
}

// TestMarshal_propertiesInSequenceAST checks that a block collection under
// a tag or an anchor in a sequence entry of an [ast.Node] field keeps its
// column through each decode and encode.
func TestMarshal_propertiesInSequenceAST(t *testing.T) {
	t.Parallel()

	type fields struct {
		Dev ast.Node `yaml:"dev"`
	}

	tcs := map[string]struct {
		input string
		// Holds the text of each round. An empty want stands for input.
		want string
		opts []encoder.Option
	}{
		"tagged mapping": {
			input: "dev:\n- !t\n  a: 1\n",
		},
		"anchored collections in an indented sequence": {
			input: "dev:\n  - &x\n    a: 1\n  - &y\n    - 1\n",
			opts:  []encoder.Option{encoder.Pretty()},
		},
		"tagged mapping in a tagged sequence": {
			input: "dev:\n- !If\n  - C\n  - !t\n    a: 1\n  - !Ref x\n",
		},
		"tag and anchor": {
			input: "dev:\n- !t &x\n  a: 1\n- &y !t\n  - 1\n",
		},
		"blank lines": {
			input: "dev:\n- !t\n\n  a: 1\n\n  b: 2\n",
		},
		"block scalar": {
			input: "dev:\n- !t\n  a: |\n    x\n      y\n  b: 1\n",
		},
		"collection one column right of the dash": {
			input: "dev:\n- !t\n a:\n  b: 1\n",
			want:  "dev:\n- !t\n  a:\n   b: 1\n",
		},
		"collection six columns right of the dash": {
			input: "dev:\n- !t\n      a:\n        b: 1\n",
			want:  "dev:\n- !t\n  a:\n    b: 1\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			want := cmp.Or(tc.want, tc.input)
			text := tc.input

			for range 3 {
				v, err := yamltest.FirstDocument(t, text).Decode[fields](t.Context())
				require.NoError(t, err)

				got, err := encoder.Marshal(t.Context(), v, tc.opts...)
				require.NoError(t, err)

				text = string(got)
				assert.Equal(t, want, text)
			}
		})
	}
}

// TestMarshal_blockInSequenceAST checks that a sequence entry of an
// [ast.Node] field with more than one line keeps its value through each decode
// and encode. It also checks that the lines of the entry sit two columns right
// of the "-".
func TestMarshal_blockInSequenceAST(t *testing.T) {
	t.Parallel()

	type fields struct {
		Dev ast.Node `yaml:"dev"`
	}

	tcs := map[string]struct {
		input string
		// Holds the text of each round. An empty want stands for input.
		want string
		opts []encoder.Option
	}{
		"literal one column right of the dash": {
			input: "dev:\n- |\n x\n   y\n",
			want:  "dev:\n- |\n  x\n    y\n",
		},
		"folded one column right of the dash": {
			input: "dev:\n- >\n x\n   z\n y\n",
			want:  "dev:\n- |\n  x\n    z\n  y\n",
		},
		"line two columns right of the dash": {
			input: "dev:\n- |\n x\n  z\n y\n",
			want:  "dev:\n- |\n  x\n   z\n  y\n",
		},
		"leading blank line": {
			input: "dev:\n- |\n\n x\n   y\n",
			want:  "dev:\n- |\n\n  x\n    y\n",
		},
		"nested sequence": {
			input: "dev:\n- - |\n   x\n     z\n   y\n  - z\n",
			want:  "dev:\n- - |\n    x\n      z\n    y\n  - z\n",
		},
		"stray space on a blank line": {
			input: "dev:\n- |\n  x\n \n  y\n",
			want:  "dev:\n- |\n  x\n\n  y\n",
		},
		"stray space on a leading blank line": {
			input: "dev:\n- |\n \n  x\n  y\n",
			want:  "dev:\n- |\n\n  x\n  y\n",
		},
		"spaces of the text on a blank line": {
			input: "dev:\n- |\n x\n   \n y\n",
			want:  "dev:\n- |\n  x\n    \n  y\n",
		},
		"kept line breaks": {
			input: "dev:\n- |+\n x\n   y\n\n- z\n",
			want:  "dev:\n- |+\n  x\n    y\n\n- z\n",
		},
		"tagged flow mapping with comments": {
			input: "dev:\n- !t {a: {x: 1,\n       # h\n       y: 2},\n   # g\n   c: 3}\n",
			want:  "dev:\n- !t {a: {x: 1, y: 2}, c: 3}\n",
		},
		"tagged literal": {
			input: "dev:\n- !Sub |\n  x\n    y\n  z\n",
		},
		"anchored literal": {
			input: "dev:\n- &a |\n  x\n    y\n  z\n",
		},
		"indented sequence under Pretty": {
			input: "dev:\n  - |\n   x\n     z\n   y\n",
			want:  "dev:\n  - |\n    x\n      z\n    y\n",
			opts:  []encoder.Option{encoder.Pretty()},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			want := cmp.Or(tc.want, tc.input)
			text := tc.input

			value, err := yamltest.FirstDocument(t, text).Decode[any](t.Context())
			require.NoError(t, err)

			for range 2 {
				v, err := yamltest.FirstDocument(t, text).Decode[fields](t.Context())
				require.NoError(t, err)

				got, err := encoder.Marshal(t.Context(), v, tc.opts...)
				require.NoError(t, err)

				text = string(got)
				assert.Equal(t, want, text)

				read, err := yamltest.FirstDocument(t, text).Decode[any](t.Context())
				require.NoError(t, err)
				assert.Equal(t, value, read)
			}
		})
	}
}

// TestMarshal_blockSpaceLineAST checks an encode of a literal or folded
// block that go-yaml parsed and whose last line holds only spaces. The
// go-yaml parser drops the spaces of that line from the value of a block
// with the "-" indicator. It can also count an indentation indicator from
// another column than that of the parent of the block. The output reads back
// as the input does.
func TestMarshal_blockSpaceLineAST(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  string
	}{
		"literal": {
			input: "a: |-\n  x\n   \n",
			want:  "a: \"x\\n \"\n",
		},
		"folded": {
			input: "a: >-\n  x\n   \n",
			want:  "a: \"x\\n \"\n",
		},
		"folded lines": {
			input: "a: >-\n  x\n  y\n   \n",
			want:  "a: \"x y\\n \"\n",
		},
		"sequence entry": {
			input: "- |-\n  x\n   \n- 1\n",
			want:  "- \"x\\n \"\n- 1\n",
		},
		"explicit key": {
			input: "? |-\n  x\n   \n: 1\n",
			want:  "\"x\\n \": 1\n",
		},
		"root": {
			input: "|-\n  x\n   \n",
			want:  "\"x\\n \"\n",
		},
		"without a final line break": {
			input: "a: |-\n  x\n   ",
			want:  "a: \"x\\n \"\n",
		},
		"CRLF line breaks": {
			input: "a: |-\r\n  x\r\n   \r\n",
			want:  "a: \"x\\n \"\n",
		},
		"comment on the header": {
			input: "a: |- # c\n  x\n   \n",
			want:  "a: \"x\\n \"\n",
		},
		"below an empty line": {
			input: "a: |-\n  x\n\n   \nb: 1\n",
			want:  "a: \"x\\n\\n \"\n\nb: 1\n",
		},
		"below another line of spaces": {
			input: "a: |-\n  x\n    \n   \n",
			want:  "a: \"x\\n  \\n \"\n",
		},
		"above a line of the indentation": {
			input: "a: |-\n  x\n   \n  \n",
			want:  "a: \"x\\n \"\n",
		},
		"spaces of the indentation": {
			input: "a: |-\n  x\n  y\n  \n",
			want:  "a: |-\n  x\n  y\n",
		},
		"indentation indicator": {
			input: "a: |2-\n  x\n   \n",
			want:  "a: \"x\\n \"\n",
		},
		"indentation indicator with a leading space": {
			input: "a: |-2\n   x\n    \n",
			want:  "a: \" x\\n  \"\n",
		},
		"spaces after a text with a leading space": {
			input: "a: |2-\n   x \n",
			want:  "a: \" x \"\n",
		},
		"without an indicator": {
			input: "a: |\n  x\n   \n",
			want:  "a: \"x\\n \\n\"\n",
		},
		"indentation indicator without a text": {
			input: "r:\n    a: |2-\n      \n",
			want:  "r:\n    a: \"\"\n",
		},
		"only spaces": {
			input: "a: |2-\n    \n",
			want:  "a: \"  \"\n",
		},
		"only spaces in a folded block": {
			input: "a: >2-\n    \n",
			want:  "a: \"  \"\n",
		},
		"only spaces without a final line break": {
			input: "a: |-2\n    ",
			want:  "a: \"  \"\n",
		},
		"only spaces of the indentation": {
			input: "a: |2-\n  \nb: 1\n",
			want:  "a: \"\"\nb: 1\n",
		},
		"only spaces without an indentation indicator": {
			input: "a: |-\n    \n",
			want:  "a: \"\"\n",
		},
		"only spaces below a line of the indentation": {
			input: "a: |2-\n  \n   \n",
			want:  "a: \"\\n \"\n",
		},
		"only spaces below two empty lines": {
			input: "a: |2-\n\n\n    \n  \n",
			want:  "a: \"\\n\\n  \"\n",
		},
		"only spaces on two lines": {
			input: "a: |2-\n   \n    \n",
			want:  "a: \" \\n  \"\n",
		},
		"only spaces above another entry": {
			input: "a: |2-\n    \nb: 1\n",
			want:  "a: \"  \"\nb: 1\n",
		},
		"only spaces above another entry with CRLF line breaks": {
			input: "a: |2-\r\n  \r\n    \r\nb: 1\r\n",
			want:  "a: \"\\n  \"\nb: 1\n",
		},
		"only spaces above another entry with CR line breaks": {
			input: "a: |2-\r  \r    \rb: 1\r",
			want:  "a: \"\\n  \"\nb: 1\n",
		},
		"only spaces below an entry without a value": {
			input: "- a:\n  b: |2-\n      \n",
			want:  "- a:\n  b: \"  \"\n",
		},
		"only spaces above another entry of a nested mapping": {
			input: "a:\n  b: |2- # c\n      \n  c: 1\n",
			want:  "a:\n  b: \"  \"\n  c: 1\n",
		},
		"only spaces above another document": {
			input: "a: |2-\n    \n---\nb: 1\n",
			want:  "a: \"  \"\n",
		},
		"only spaces at the root": {
			input: "|2-\n    \n",
			want:  "\"  \"\n",
		},
		"only spaces at the root below a tag": {
			input: "--- !!str |2-\n   \n    \n",
			want:  "!!str \" \\n  \"\n",
		},
		"only spaces at the root without a chomping indicator": {
			input: "--- |2\n   \n    \n",
			want:  "\" \\n  \\n\"\n",
		},
		"only spaces at the root with every final line break": {
			input: "--- !!str >2+\n\n   \n  \n",
			want:  "!!str \"\\n \\n\\n\"\n",
		},
		"only spaces at the root without a document marker": {
			input: "|2\n    \n",
			want:  "\"  \\n\"\n",
		},
		"only spaces in a nested mapping without a chomping indicator": {
			input: "a:\n  b: |2\n      \n",
			want:  "a:\n  b: \"  \\n\"\n",
		},
		"only spaces in a sequence entry": {
			input: "- - |2-\n      \n",
			want:  "- - \"  \"\n",
		},
		"only spaces in a mapping in a sequence entry": {
			input: "-   a: |2-\n        \n",
			want:  "- a: \"  \"\n",
		},
		"only spaces below a tag and an anchor": {
			input: "a: !!str &x |2-\n    \n",
			want:  "a: !!str &x \"  \"\n",
		},
		"only spaces below a tag in a mapping in a sequence entry": {
			input: "- a: !t |2-\n      \n",
			want:  "- a: !t \"  \"\n",
		},
		"only spaces below an anchor in a mapping in a sequence entry": {
			input: "- a: &x |2-\n      \n",
			want:  "- a: &x \"  \"\n",
		},
		"only spaces below a comment above the header": {
			input: "- a: # c\n    |2-\n      \n",
			want:  "- a: \"  \"\n",
		},
		"only spaces below a tag above the header": {
			input: "a: !t\n    |2-\n    \n",
			want:  "a: !t \"  \"\n",
		},
		"only spaces below a key with an anchor": {
			input: "- &x a: |1-\n    \n     \n  b: 1\n",
			want:  "- &x a: \" \\n  \"\n  b: 1\n",
		},
		"only spaces below a key with an anchor without a chomping indicator": {
			input: "- &x a: |1\n    \n     \n  b: 1\n",
			want:  "- &x a: \" \\n  \\n\"\n  b: 1\n",
		},
		"only spaces below a key with an anchor with every final line break": {
			input: "- &x a: |1+\n    \n\n  b: 1\n",
			want:  "- &x a: \" \\n\\n\"\n\n  b: 1\n",
		},
		"only spaces below a key with an anchor that go-yaml reads in part": {
			input: "&x a: >1\n     \n",
			want:  "&x a: \"    \\n\"\n",
		},
		"only spaces below a key with an anchor with CRLF line breaks": {
			input: "&x a: |1\r\n   \r\nb: 1\r\n",
			want:  "&x a: \"  \\n\"\nb: 1\n",
		},
		"only spaces below a key with a tag": {
			input: "!!str a: |1\n   \nb: 1\n",
			want:  "!!str a: \"  \\n\"\nb: 1\n",
		},
		"only spaces below an alias key": {
			input: "- &x 1\n- *x : |1\n    \n",
			want:  "- &x 1\n- *x : \" \\n\"\n",
		},
		"only spaces below an explicit quoted key": {
			input: "? \"a\"\n: |1\n   \n",
			want:  "\"a\": \"  \\n\"\n",
		},
		"only spaces below an explicit block key": {
			input: "? | # c\n    a\n: |1\n   \nb: 1\n",
			want:  "\"a\\n\": \"  \\n\"\nb: 1\n",
		},
		"only spaces of the indentation without a final line break": {
			input: "--- |2+\n  ",
			want:  "\"\\n\"\n",
		},
		"only spaces below a quoted key after a tab in a sequence entry": {
			input: "- &x \t\"b\": |1\n       \n",
			want:  "- &x \"b\": \"    \\n\"\n",
		},
		"only spaces below an explicit key with a hyphen without a chomping indicator": {
			input: "? x\n    -y\n: |1\n      \n",
			want:  "x -y: \"     \\n\"\n",
		},
		"only spaces below an alias key after an empty nested entry": {
			input: "r: &x 1\nb:\n    c:\n*x : |1\n     \n       \n",
			want:  "r: &x 1\nb:\n    c:\n*x : \"    \\n      \\n\"\n",
		},
		"only spaces on one line with two chomping indicators": {
			input: "|+1-\n   \n",
			want:  "\"  \"\n",
		},
		"only spaces on one line with two chomping indicators after the digit": {
			input: "|1+-\n   \n",
			want:  "\"  \"\n",
		},
		"only spaces on one line with two chomping indicators around the digit": {
			input: "|-1+\n   \n",
			want:  "\"  \"\n",
		},
		"only spaces with two chomping indicators and an ignored digit": {
			input: "|+-1\n  \n",
			want:  "\"\\n\"\n",
		},
		"only spaces with two chomping indicators": {
			input: "|+1-\n  \n    \n",
			want:  "\" \\n   \"\n",
		},
		"only spaces below a key with an anchor without a final line break": {
			input: "&x a: |1\n     ",
			want:  "&x a: \"    \"\n",
		},
		"only spaces below a plain key with a tab": {
			input: "a\t: |1\n   \n",
			want:  "a: \"  \\n\"\n",
		},
		"only spaces below a key after an empty block key": {
			input: "? |-\n: a: |1\n     \n",
			want:  "\"\":\n  a: \"  \\n\"\n",
		},
		"only spaces below a key after an empty block key with the strip indicator": {
			input: "? |-\n: a: |1-\n     \n",
			want:  "\"\":\n  a: \"  \"\n",
		},
		"only spaces below a key with a tab after an empty block": {
			input: "c: |3-\n \na\t: |1-\n   \n",
			want:  "c: \"\"\na: \"  \"\n",
		},
		"only spaces below an empty key with a tag": {
			input: "!!str : |1\n    \n",
			want:  "!!str \"\": \"   \\n\"\n",
		},
		"only spaces below an empty key with a tag in a sequence entry": {
			input: "- !!str : |2\n     \n",
			want:  "- !!str \"\": \" \\n\"\n",
		},
		"only spaces below an empty key with a tag with the strip indicator": {
			input: "- !!str : |1-\n    \n",
			want:  "- !!str \"\": \" \"\n",
		},
		"only spaces below an empty key with a null tag": {
			input: "- !!null : |1-\n    \n",
			want:  "- !!null null: \" \"\n",
		},
		"only spaces below an empty key with an anchor and a tag": {
			input: "- &x !!str : >1+\n    \n",
			want:  "- &x\n  !!str \"\": \" \\n\"\n",
		},
		"only spaces with a tag below an empty key with a tag": {
			input: "- !!str : !t |2 # c\n     \n",
			want:  "- !!str \"\": !t \" \\n\"\n",
		},
		"only spaces below a plain key with a tab with the strip indicator": {
			input: "a\t: |1-\n   \n",
			want:  "a: \"  \"\n",
		},
		"only spaces below a plain key with a tab in a mapping": {
			input: "a:\n   b\t: |1-\n      \n",
			want:  "a:\n   b: \"  \"\n",
		},
		"only spaces below a plain key with a tab in a sequence entry": {
			input: "- a\t: |1-\n     \n",
			want:  "- a: \"  \"\n",
		},
		"only spaces below a plain key with a tab at the column of the key above": {
			input: "-   &x !!str a1\t:\n    a2\t: |-1\n          \n",
			want:  "- &x !!str a1:\n  a2: \"     \"\n",
		},
		"only spaces below a key with an anchor and a tab in a sequence entry": {
			input: "- &x a\t: |1-\n         \n",
			want:  "- &x a: \"      \"\n",
		},
		"only spaces in an explicit key": {
			input: "? |2-\n    \n",
			want:  "\"  \":\n",
		},
		"only spaces in the value of an explicit key": {
			input: "k:\n  ? a\n  : |2-\n      \n",
			want:  "k:\n  a: \"  \"\n",
		},
		"only spaces in a mapping in the value of an explicit key": {
			input: "? a\n: b: |2-\n      \n",
			want:  "a:\n  b: \"  \"\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := mustEncode(t, goYAMLBody(t, tc.input))
			assert.Equal(t, tc.want, got)

			want, err := yamltest.FirstDocument(t, tc.input).Decode[any](t.Context())
			require.NoError(t, err)

			read, err := yamltest.FirstDocument(t, got).Decode[any](t.Context())
			require.NoError(t, err)
			assert.Equal(t, want, read)
		})
	}
}

// TestMarshal_blankBlockKeyAST checks an encode of a literal or folded block
// of only blank lines that go-yaml parsed as an explicit key. The go-yaml
// parser reads such an entry as two entries. The output holds the one entry
// of the input, and the encode does not change the node.
func TestMarshal_blankBlockKeyAST(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  string
	}{
		"literal with an empty line": {
			input: "? |\n\n: 1\n",
			want:  "\"\": 1\n",
		},
		"folded with two empty lines": {
			input: "? >\n\n\n: 1\n",
			want:  "\"\": 1\n",
		},
		"without a line": {
			input: "? |-\n: 1\n",
			want:  "\"\": 1\n",
		},
		"spaces past the indentation": {
			input: "? |2-\n    \n: 1\n",
			want:  "\"  \": 1\n",
		},
		"spaces past the indentation without a chomping indicator": {
			input: "? |2\n    \n: 1\n",
			want:  "\"  \\n\": 1\n",
		},
		"spaces of the indentation": {
			input: "? |-\n  \n    \n: 1\n",
			want:  "\"\": 1\n",
		},
		"CRLF line breaks": {
			input: "? |\r\n\r\n: 1\r\n",
			want:  "\"\": 1\n",
		},
		"comment on the header": {
			input: "? | # c\n\n: 1\n",
			want:  "\"\": 1\n",
		},
		"comment below the block": {
			input: "? |\n\n# c\n: 1\n",
			want:  "\"\": 1\n",
		},
		"tag and anchor": {
			input: "? !!str &x |\n\n: 1\nz: *x\n",
			want:  "!!str &x \"\": 1\nz: *x\n",
		},
		"empty value": {
			input: "? |\n\n:\nz: 1\n",
			want:  "\"\":\nz: 1\n",
		},
		"without a value": {
			input: "? |\n\n",
			want:  "\"\":\n",
		},
		"block mapping as the value": {
			input: "? |\n\n:\n  a: 1\n  b: 2\n",
			want:  "\"\":\n  a: 1\n  b: 2\n",
		},
		"blank block as the value": {
			input: "? |\n\n: |\n\n",
			want:  "\"\": \"\"\n",
		},
		"between other entries": {
			input: "a: 1\n? |\n\n: 2\nb: 3\n",
			want:  "a: 1\n\"\": 2\nb: 3\n",
		},
		"two blank blocks": {
			input: "? |\n\n: 1\n? >2-\n    \n: 2\n",
			want:  "\"\": 1\n\"  \": 2\n",
		},
		"mapping in a sequence": {
			input: "- ? |\n\n  : 1\n- 2\n",
			want:  "- \"\": 1\n- 2\n",
		},
		"nested mapping": {
			input: "a:\n  ? |\n\n  : 1\n",
			want:  "a:\n  \"\": 1\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			node := goYAMLBody(t, tc.input)
			before := node.String()

			got := mustEncode(t, node)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, before, node.String())

			want, err := yamltest.FirstDocument(t, tc.input).Decode[any](t.Context())
			require.NoError(t, err)

			read, err := yamltest.FirstDocument(t, got).Decode[any](t.Context())
			require.NoError(t, err)
			assert.Equal(t, want, read)
		})
	}
}

// TestMarshal_blankBlockKeyChangedAST checks an encode of the two entries
// that go-yaml parses from an explicit key that is a block of only blank
// lines, after a program changed them. The encode fails when it cannot tell
// the value of the key. It also checks that the encode keeps a key of blank
// text that is not the rest of such a block.
func TestMarshal_blankBlockKeyChangedAST(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input  string
		change func(m *ast.MappingNode)
		want   string
		err    error
	}{
		"value of the second entry": {
			input:  "? |\n\n: 1\nz: 2\n",
			change: func(m *ast.MappingNode) { m.Values[1].Value = m.Values[2].Value },
			want:   "\"\": 2\nz: 2\n",
		},
		"entries in another order": {
			input:  "? |\n\n: 1\nz: 2\n",
			change: func(m *ast.MappingNode) { slices.Reverse(m.Values) },
			want:   "z: 2\n\"\": 1\n",
		},
		"another key for the second entry": {
			input: "? |\n\n: 1\n",
			change: func(m *ast.MappingNode) {
				m.Values[1].Key = ast.String(token.New("b", "b", m.Values[1].Key.GetToken().Position))
			},
			want: "\"\":\nb: 1\n",
		},
		"another text for the second key": {
			input: "? |\n\n: 1\n",
			change: func(m *ast.MappingNode) {
				key, ok := m.Values[1].Key.(*ast.StringNode)
				if ok {
					key.Value = "b"
				}
			},
			want: "\"\":\nb: 1\n",
		},
		"built key of a line break": {
			input: "a: 1\n",
			change: func(m *ast.MappingNode) {
				m.Values[0].Key = ast.String(token.New("\n", "\n", m.Values[0].Key.GetToken().Position))
			},
			want: "\"\\n\": 1\n",
		},
		"quoted key of a line break": {
			input:  "a: 1\n\"\\n\": 2\n",
			change: func(*ast.MappingNode) {},
			want:   "a: 1\n\"\\n\": 2\n",
		},
		"empty text for a plain key": {
			input: "a: 1\nb: 2\n",
			change: func(m *ast.MappingNode) {
				key, ok := m.Values[1].Key.(*ast.StringNode)
				if ok {
					key.Value, key.Token.Value = "", ""
				}
			},
			want: "a: 1\n\"\": 2\n",
		},
		"written null for the first entry": {
			input:  "? |\n\n: 1\nz: null\n",
			change: func(m *ast.MappingNode) { m.Values[0].Value = m.Values[2].Value },
			err:    encoder.ErrEncode,
		},
		"first entries of two blank blocks swapped": {
			input:  "? |2-\n    \n: 1\n? |\n\n: 2\n",
			change: func(m *ast.MappingNode) { m.Values[0], m.Values[2] = m.Values[2], m.Values[0] },
			want:   "\"\": 2\n\"  \": 1\n",
		},
		"without the second entry": {
			input:  "? |\n\n: 1\n",
			change: func(m *ast.MappingNode) { m.Values = m.Values[:1] },
			want:   "\"\":\n",
		},
		"without the first entry": {
			input:  "? |\n\n: 1\n",
			change: func(m *ast.MappingNode) { m.Values = m.Values[1:] },
			err:    encoder.ErrEncode,
		},
		"value of the first entry": {
			input:  "? |\n\n: 1\nz: 2\n",
			change: func(m *ast.MappingNode) { m.Values[0].Value = m.Values[2].Value },
			err:    encoder.ErrEncode,
		},
		"empty key below a blank block as a value": {
			input:  "a: |\n\n: 1\n",
			change: func(*ast.MappingNode) {},
			err:    encoder.ErrEncode,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			mapping, ok := goYAMLBody(t, tc.input).(*ast.MappingNode)
			require.True(t, ok)

			tc.change(mapping)

			got, err := encoder.Marshal(t.Context(), mapping)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				require.ErrorContains(t, err, `mapping key "\n" holds the blank lines of a block scalar`)
				assert.Empty(t, got)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))
		})
	}
}

// TestMarshal_blockSpaceLineTaggedKeyAST checks an encode of a mapping that
// niceyaml parsed and that holds a block of only spaces below an empty key
// with a tag. The output holds the value that niceyaml decodes. The encoder
// corrects values that go-yaml reads wrong from such a block, and the tree
// does not show which parser read the block. So the encoder must not add
// spaces of the indentation to a value that is already right.
func TestMarshal_blockSpaceLineTaggedKeyAST(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  string
	}{
		"sequence entry": {
			input: "-  !!str : |2-\n    \n",
			want:  "- !!str \"\": \"\"\n",
		},
		"sequence entry with spaces past the indentation": {
			input: "-  !!str : |2-\n      \n",
			want:  "- !!str \"\": \" \"\n",
		},
		"anchor below the tag": {
			input: "- !!str &x : |2-\n    \n",
			want:  "- !!str &x \"\": \"\"\n",
		},
		"verbatim tag": {
			input: "- !<tag:yaml.org,2002:str> : |2-\n    \n",
			want:  "- !<tag:yaml.org,2002:str> \"\": \"\"\n",
		},
		"explicit key without a value": {
			input: "? !!str : |1-\n   \n",
			want:  "? \n  !!str \"\": \"\"\n:\n",
		},
		"sequence entry in an explicit key without a value": {
			input: "? - !!str : |1-\n     \n",
			want:  "? \n  - !!str \"\": \"\"\n:\n",
		},
		"value in an explicit key without a value": {
			input: "? ? a\n  : !!str : |1-\n    \n",
			want:  "? \n  a:\n    !!str \"\": \"\"\n:\n",
		},
		"value of an explicit key that is a block with a tab": {
			input: "? |\n \t\n: !!str : |1\n  \n",
			want:  "\"\\t\\n\":\n  !!str \"\": \"\"\n",
		},
		"value with spaces of an explicit key that is a block with a tab": {
			input: "? |\n \t\n: !!str : |1\n      \n",
			want:  "\"\\t\\n\":\n  !!str \"\": \"   \\n\"\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := niceyaml.NewSourceFromString(tc.input).File()
			require.NoError(t, err)

			got := mustEncode(t, f.Docs[0].Body)
			assert.Equal(t, tc.want, got)

			want, err := yamltest.FirstDocument(t, tc.input).Decode[any](t.Context())
			require.NoError(t, err)

			read, err := yamltest.FirstDocument(t, got).Decode[any](t.Context())
			require.NoError(t, err)
			assert.Equal(t, want, read)
		})
	}
}

// TestMarshal_blockFlowKeyAST checks an encode of the first document of a
// source, when it holds a block after a key that is a flow collection. The
// block is the value of that key, or it stands in a sequence or a mapping that
// starts on the line of the ":" of the key. The header of the block holds a
// digit, which counts from the start of the parent and not from a "?" or a ":"
// in the collection. The niceyaml parser reads the block right, also when the
// collection holds an empty node. So the output holds every leading space of
// the text and does not add any.
func TestMarshal_blockFlowKeyAST(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  string
	}{
		"mapping": {
			input: "{? a}: |1\n    x\n---\nb\n",
			want:  "? {? a: null}\n: \"   x\\n\"\n",
		},
		"mapping in the only document": {
			input: "{? a}: |1\n    x\n",
			want:  "? {? a: null}\n: \"   x\\n\"\n",
		},
		"mapping with a value": {
			input: "{? a : b}: |1\n    x\n---\nb\n",
			want:  "? {? a: b}\n: \"   x\\n\"\n",
		},
		"mapping with a value in the only document": {
			input: "{? a: b}: |1\n    x\n",
			want:  "? {? a: b}\n: \"   x\\n\"\n",
		},
		"sequence": {
			input: "[? a]: |1\n    x\n---\nb\n",
			want:  "? [{? a: null}]\n: \"   x\\n\"\n",
		},
		"nested mapping": {
			input: "[b, {? a}, c]: |1\n        x\n---\nb\n",
			want:  "? [b, {? a: null}, c]\n: \"       x\\n\"\n",
		},
		"mapping with an anchor": {
			input: "&x {? a}: |1\n        x\n---\nb\n",
			want:  "? &x {? a: null}\n: \"       x\\n\"\n",
		},
		"mapping in a sequence entry": {
			input: "- {? a}: |1\n       x\n---\nb\n",
			want:  "- ? {? a: null}\n  : \"    x\\n\"\n",
		},
		"sequence in a sequence entry": {
			input: "- [? a]: |1\n       x\n---\nb\n",
			want:  "- ? [{? a: null}]\n  : \"    x\\n\"\n",
		},
		"mapping in the value of an explicit key": {
			input: "? b\n: {? a}: |1\n       x\n---\nb\n",
			want:  "b:\n  ? {? a: null}\n  : \"    x\\n\"\n",
		},
		"mapping without an explicit key in the value of an explicit key": {
			input: "? b\n: {a: c}: |1\n       x\n---\nb\n",
			want:  "b:\n  ? {a: c}\n  : \"    x\\n\"\n",
		},
		"only spaces": {
			input: "{? a}: |1+\n  \n---\nb\n",
			want:  "? {? a: null}\n: \" \\n\"\n",
		},
		"only spaces below a sequence with an empty value": {
			input: "[a: , b]: |1\n   \n",
			want:  "? [{a: null}, b]\n: \"  \\n\"\n",
		},
		"only spaces in a sequence below a sequence with an empty value": {
			input: "? [a: , b]\n: - |-2\n    \n",
			want:  "? [{a: null}, b]\n:\n  - \"\"\n",
		},
		"empty tagged node in a sequence entry": {
			input: "- [!!str ]: |1\n    x\n",
			want:  "- ? [!!str \"\"]\n  : \" x\\n\"\n",
		},
		"empty tagged node before another node": {
			input: "- [!!str , a]: |1\n    x\n",
			want:  "- ? [!!str \"\", a]\n  : \" x\\n\"\n",
		},
		"empty node with a tag and an anchor": {
			input: "- [!!str &x ]: |1\n    x\n",
			want:  "- ? [!!str &x \"\"]\n  : \" x\\n\"\n",
		},
		"empty tagged value": {
			input: "- {a: !!str }: >1\n    x\n",
			want:  "- ? {a: !!str \"\"}\n  : \" x\\n\"\n",
		},
		"empty tagged node in the value of an explicit key": {
			input: "? b\n: [!!str ]: |1\n    x\n",
			want:  "b:\n  ? [!!str \"\"]\n  : \" x\\n\"\n",
		},
		"empty tagged key and only spaces": {
			input: "- [!!str : 1]: |1\n    \n",
			want:  "- ? [{!!str \"\": 1}]\n  : \" \\n\"\n",
		},
		"empty tagged key and only spaces of the indentation": {
			input: "- [!!str : 1]: |3-\n    \n",
			want:  "- ? [{!!str \"\": 1}]\n  : \"\"\n",
		},
		"only spaces of the indentation": {
			input: "- [a]: |3-\n    \n",
			want:  "- ? [a]\n  : \"\"\n",
		},
		"only spaces below an empty key in a sequence": {
			input: "? [: , b]\n: - : |1\n                 \n",
			want:  "? [{null: null}, b]\n:\n  - null: \"            \\n\"\n",
		},
		"only spaces of the indentation below an empty key in a sequence": {
			input: "? [ : 1]\n: - : |3+\n       \n",
			want:  "? [{null: 1}]\n:\n  - null: \"\\n\"\n",
		},
		"only spaces of the indentation below a key with an anchor in a sequence": {
			input: "- ? [!!null ]\n  : - &x a: |3+\n        \n",
			want:  "- ? [!!null null]\n  :\n    - &x a: \"\\n\"\n",
		},
		"empty key in a nested sequence": {
			input: "- ? [ : 1]\n  : - - : |1-\n         x\n",
			want:  "- ? [{null: 1}]\n  :\n    - - null: x\n",
		},
		"empty tagged key in a sequence": {
			input: "? [ : 1]\n: - !!null : >3\n              x\n",
			want:  "? [{null: 1}]\n:\n  - !!null null: \"       x\\n\"\n",
		},
		"only spaces below a key after a tag on the line of the collection": {
			input: "[: , b]: !!map a: |1\n                        \n",
			want:  "? [{null: null}, b]\n: !!map\n               a: \"              \\n\"\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := niceyaml.NewSourceFromString(tc.input).File()
			require.NoError(t, err)
			require.NotEmpty(t, f.Docs)

			assert.Equal(t, tc.want, mustEncode(t, f.Docs[0].Body))
		})
	}
}

// TestMarshal_blockSpaceLineEmptyKeyAST checks an encode of a block of only
// spaces that niceyaml parsed below an empty key with a tag. The token of
// that key does not link to the tokens before it. The encode keeps the value,
// because niceyaml reads such a block without a fault.
func TestMarshal_blockSpaceLineEmptyKeyAST(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  string
	}{
		"integer tag": {
			input: "!!int : |2\n    \n",
			want:  "\"  \\n\"\n",
		},
		"string tag in a sequence entry": {
			input: "- !!str : |2\n     \n",
			want:  "\" \\n\"\n",
		},
		"string tag in a sequence entry above spaces of the indentation": {
			input: "- !!str : |2-\n    \n",
			want:  "\"\"\n",
		},
		"null tag in a sequence entry above spaces of the indentation": {
			input: "- !!null : |2-\n    \n",
			want:  "\"\"\n",
		},
		"binary tag in a sequence entry above spaces of the indentation": {
			input: "- !!binary : >2-\n    \n",
			want:  "\"\"\n",
		},
		"tag and anchor in a sequence entry above spaces of the indentation": {
			input: "- !!str &x : |1-\n   \n",
			want:  "\"\"\n",
		},
		"anchor and tag in a sequence entry above spaces of the indentation": {
			input: "- &x !!str : |2-\n    \n",
			want:  "\"\"\n",
		},
		"string tag in an explicit key above spaces of the indentation": {
			input: "? !!str : |2-\n    \n",
			want:  "\"\"\n",
		},
		"string tag after the colon of an explicit key above spaces of the indentation": {
			input: "? a\n: !!str : |2-\n    \n",
			want:  "\"\"\n",
		},
		"string tag in a sequence entry above more spaces than the indentation": {
			input: "- !!str : |2-\n      \n",
			want:  "\"  \"\n",
		},
		"string tag at the start of a line above more spaces than the indentation": {
			input: "!!str : |2-\n    \n",
			want:  "\"  \"\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := niceyaml.NewSourceFromString(tc.input).File()
			require.NoError(t, err)

			blocks := ast.Filter(ast.LiteralType, f.Docs[0].Body)
			require.Len(t, blocks, 1)
			assert.Equal(t, tc.want, mustEncode(t, blocks[0]))
		})
	}
}

// TestMarshal_blockAssignedFromEmptyKeyAST checks an encode of a block of only
// spaces of the indentation after a program assigns it to a key of another
// mapping. The block stood below an empty key with a tag in a sequence entry.
// The output holds the empty value that niceyaml parsed.
func TestMarshal_blockAssignedFromEmptyKeyAST(t *testing.T) {
	t.Parallel()

	f, err := niceyaml.NewSourceFromString("- !!str : |2-\n    \n").File()
	require.NoError(t, err)

	blocks := ast.Filter(ast.LiteralType, f.Docs[0].Body)
	require.Len(t, blocks, 1)

	dst, err := niceyaml.NewSourceFromString("a: 1\nb: 2\n").File()
	require.NoError(t, err)

	body, ok := dst.Docs[0].Body.(*ast.MappingNode)
	require.True(t, ok)

	body.Values[0].Value = blocks[0]
	assert.Equal(t, "a: \"\"\nb: 2\n", mustEncode(t, body))
}

// TestMarshal_blockSpaceLineRenamedKeyAST checks an encode of a block of only
// spaces that go-yaml parsed below a key, after a program gives the key another
// name. The length of the new name does not change the value.
func TestMarshal_blockSpaceLineRenamedKeyAST(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input  string
		origin string
		want   string
	}{
		"longer name": {
			input:  "a: |1-\n   \n",
			origin: "longer",
			want:   "longer: \"  \"\n",
		},
		"longer name with tabs": {
			input:  "a: |1-\n   \n",
			origin: "longer\t\t\t",
			want:   "longer: \"  \"\n",
		},
		"longer name in a sequence entry": {
			input:  "- a: |1-\n     \n",
			origin: "longer",
			want:   "- longer: \"  \"\n",
		},
		"longer name with a tab in a sequence entry": {
			input:  "- a: |1-\n     \n",
			origin: "longer\t",
			want:   "- longer: \"  \"\n",
		},
		"name of the same length with tabs": {
			input:  "abcdef: |1-\n   \n",
			origin: "longer\t\t\t",
			want:   "longer: \"  \"\n",
		},
		"shorter name": {
			input:  "the longest: |1-\n   \n",
			origin: "longer",
			want:   "longer: \"  \"\n",
		},
		"quoted name with a tab in a sequence entry": {
			input:  "- \"abcdef\": |1-\n     \n",
			origin: "\"longer\t\"",
			want:   "- \"longer\": \"  \"\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			body := goYAMLBody(t, tc.input)

			var key *ast.StringNode

			astnode.Inspect(body, func(n ast.Node) bool {
				if mv, ok := n.(*ast.MappingValueNode); ok {
					key, ok = mv.Key.(*ast.StringNode)
					require.True(t, ok)
				}

				return true
			})

			require.NotNil(t, key)

			key.Value = "longer"
			key.Token.Value = "longer"
			key.Token.Origin = tc.origin

			assert.Equal(t, tc.want, mustEncode(t, body))
		})
	}
}

// TestMarshal_blockReplacedValueAST checks an encode of a literal or folded
// block that go-yaml parsed and that a program then gave another value. The
// spaces of the origin belong to the text that go-yaml read. So the output
// does not add them to a value that has another last line.
func TestMarshal_blockReplacedValueAST(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input  string
		value  string
		origin string
		want   string
		// Reports whether the new token links to the header of the block.
		linked bool
	}{
		"text of a block without an indicator": {
			input:  "a: |-\n  x\n",
			value:  "y\n \n",
			origin: "  y\n   \n",
			want:   "a: \"y\\n \\n\"\n",
		},
		"empty lines": {
			input:  "a: |-\n  x\n",
			value:  "y\n \n\n",
			origin: "  y\n   \n\n",
			want:   "a: |+\n  y\n   \n\n",
		},
		"leading spaces past the origin": {
			input:  "a: |-\n  x\n   \n",
			value:  "     z\n",
			origin: "  x\n   ",
			want:   "a: \"     z\\n\"\n",
		},
		"text that ends in the text of the origin": {
			input:  "a: |2-\n   x \n",
			value:  " fix",
			origin: "   x ",
			want:   "a: \" fix\"\n",
		},
		"line of spaces below a text that ends in the text of the origin": {
			input:  "a: |2-\n   x\n    \n",
			value:  " fix\n",
			origin: "   x\n    ",
			want:   "a: \" fix\\n\"\n",
		},
		"folded text that ends in the text of the origin": {
			input:  "a: >2-\n   x \n",
			value:  " fix",
			origin: "   x ",
			want:   "a: \" fix\"\n",
		},
		"leading space with spaces after the origin": {
			input:  "a: |-\n  x \n",
			value:  " z",
			origin: "  x ",
			want:   "a: \" z\"\n",
		},
		"text of another origin": {
			input:  "a: |-\n  x\n",
			value:  "new",
			origin: "  x\n",
			want:   "a: new\n",
		},
		"origin in quotes": {
			input:  "a: |-\n  x\n",
			value:  "new",
			origin: ` "new"`,
			want:   "a: new\n",
		},
		"origin that is not UTF-8": {
			input:  "a: |-\n  x\n",
			value:  "x",
			origin: "  x\xff\n",
			want:   "a: x\n",
		},
		"text that ends in a space and the text of the origin": {
			input:  "a: |2-\n   x \n",
			value:  " a x",
			origin: "   x ",
			want:   "a: \" a x\"\n",
		},
		"space below an empty line of the origin": {
			input:  "a: >2-\n   x\n\n    \n",
			value:  " y \n",
			origin: "   x\n\n    ",
			want:   "a: \" y \\n\"\n",
		},
		"text in place of spaces": {
			input:  "a: |2-\n    \n",
			value:  "x",
			origin: "    \n",
			want:   "a: x\n",
		},
		"line break in place of spaces": {
			input:  "a: |2-\n    \n",
			value:  "\n",
			origin: "    \n",
			want:   "a: \"\\n\"\n",
		},
		"line breaks in place of spaces": {
			input:  "a: |2-\n   \n    \n",
			value:  "\n\n",
			origin: "   \n    \n",
			want:   "a: \"\\n\\n\"\n",
		},
		"more lines than the origin": {
			input:  "a: |2-\n    \n",
			value:  " \n\n\n",
			origin: "    \n",
			want:   "a: \" \\n\\n\\n\"\n",
		},
		"empty text": {
			input:  "a: |2-\n    \nb: 1\n",
			value:  "",
			origin: "",
			want:   "a: \"\"\nb: 1\n",
		},
		"another leading space below a key": {
			input:  "a: |2-\n  x\n",
			value:  " x",
			origin: "  x\n",
			want:   "a: \" x\"\n",
		},
		"another leading space below a sequence entry": {
			input:  "- |2\n  x\n",
			value:  " x\n",
			origin: "  x\n",
			want:   "- \" x\\n\"\n",
		},
		"another leading space at the root": {
			input:  "|2-\n  x\n",
			value:  " x",
			origin: "  x\n",
			want:   "\" x\"\n",
		},
		"linked text with fewer leading spaces at the root": {
			input:  "|1\n    x\n",
			value:  " x\n",
			origin: "    x\n",
			linked: true,
			want:   "\" x\\n\"\n",
		},
		"another leading space below a key with an anchor": {
			input:  "&x a: |1\n     x\n",
			value:  " x\n",
			origin: "     x\n",
			want:   "&x a: \" x\\n\"\n",
		},
		"another text below a key with an anchor": {
			input:  "&x a: |1\n     x\n",
			value:  " y\n",
			origin: "     x\n",
			linked: true,
			want:   "&x a: \" y\\n\"\n",
		},
		"another space on a line of spaces": {
			input:  "a: |2\n    \n",
			value:  "   \n",
			origin: "    \n",
			want:   "a: \"   \\n\"\n",
		},
		"fewer spaces on a line of spaces": {
			input:  "a: |2\n     \n",
			value:  "  \n",
			origin: "     \n",
			want:   "a: \"  \\n\"\n",
		},
		"fewer spaces below a tag after an empty line": {
			input:  "\n!!str |1\n    \n",
			value:  "  \n",
			origin: "    \n",
			want:   "!!str \"  \\n\"\n",
		},
		"another space below a key with an anchor": {
			input:  "&x a: |1\n     \n",
			value:  "  \n",
			origin: "     \n",
			want:   "&x a: \"  \\n\"\n",
		},
		"linked text with fewer spaces below a sequence entry": {
			input:  "- |2\n     \n",
			value:  "  \n",
			origin: "     \n",
			linked: true,
			want:   "- \"  \\n\"\n",
		},
		"linked text with fewer spaces below a key": {
			input:  "a: |2\n     \n",
			value:  "  \n",
			origin: "     \n",
			linked: true,
			want:   "a: \"  \\n\"\n",
		},
		"line break in place of spaces below an empty line": {
			input:  "a: |2-\n\n    \n",
			value:  "\n",
			origin: "\n    \n",
			want:   "a: \"\\n\"\n",
		},
		"line break without an origin": {
			input:  "a: |+\n",
			value:  "\n",
			origin: "",
			want:   "a: \"\\n\"\n",
		},
		"linked text without an origin": {
			input:  "a: |+\n",
			value:  "x",
			origin: "",
			linked: true,
			want:   "a: x\n",
		},
		"linked line break without an origin or the keep indicator": {
			input:  "a: |-\n  x\n",
			value:  "\n",
			origin: "",
			linked: true,
			want:   "a: \"\\n\"\n",
		},
		// The go-yaml parser drops the "?", so the output is not the
		// document of the input.
		"spaces in a mapping in an explicit key": {
			input:  "? a: |2-\n      \n",
			value:  "",
			origin: "      \n",
			want:   "a: \"  \"\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			body := goYAMLBody(t, tc.input)

			blocks := ast.Filter(ast.LiteralType, body)
			require.Len(t, blocks, 1)

			lit, ok := blocks[0].(*ast.LiteralNode)
			require.True(t, ok)

			tk := token.New(tc.value, tc.origin, lit.Value.Token.Position)
			if tc.linked {
				tk.Prev = lit.Start
			}

			lit.Value = ast.String(tk)

			assert.Equal(t, tc.want, mustEncode(t, body))
		})
	}
}

// TestMarshal_blockChangedValueAST checks an encode of a literal or folded
// block after a program set the Value of its string node. The token of the
// node keeps the old text, and the output holds the new value.
func TestMarshal_blockChangedValueAST(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		value string
		want  string
	}{
		"literal": {
			input: "a: |-\n  old\n",
			value: "new",
			want:  "a: new\n",
		},
		"folded": {
			input: "a: >-\n  old\n  text\n",
			value: "new",
			want:  "a: new\n",
		},
		"more lines": {
			input: "a: |-\n  old\n",
			value: "new\n\n  text",
			want:  "a: |-\n  new\n  \n    text\n",
		},
		"line breaks of a folded block": {
			input: "a: >-\n  old\n  text\n",
			value: "old\ntext",
			want:  "a: |-\n  old\n  text\n",
		},
		"final line break": {
			input: "a: |-\n  old\nb: 1\n",
			value: "new\n",
			want:  "a: |\n  new\nb: 1\n",
		},
		"final line breaks": {
			input: "a: |-\n  old\nb: 1\n",
			value: "new\n\n",
			want:  "a: |+\n  new\n\nb: 1\n",
		},
		"without the final line break": {
			input: "a: |\n  old\nb: 1\n",
			value: "old",
			want:  "a: old\nb: 1\n",
		},
		"leading space": {
			input: "a: |-\n  old\n",
			value: " new",
			want:  "a: \" new\"\n",
		},
		"without the leading space": {
			input: "a: |2-\n   old\n",
			value: "old",
			want:  "a: old\n",
		},
		"carriage return": {
			input: "a: |-\n  old\n",
			value: "a\r\nb",
			want:  "a: \"a\\r\\nb\"\n",
		},
		"indicator characters": {
			input: "a: |-\n  old\n",
			value: "b: 1 # c",
			want:  "a: \"b: 1 # c\"\n",
		},
		"empty": {
			input: "a: |-\n  old\n",
			value: "",
			want:  "a: \"\"\n",
		},
		"text of an empty block": {
			input: "a: |-\nb: 1\n",
			value: "new\ntext",
			want:  "a: |-\n  new\n  text\nb: 1\n",
		},
		"root": {
			input: "|-\n  old\n",
			value: "a: 1\nb: 2",
			want:  "|-\n  a: 1\n  b: 2\n",
		},
		"document marker in a block without indentation": {
			input: "--- |-\nold\n",
			value: "new\n---\ntext",
			want:  "|-\n  new\n  ---\n  text\n",
		},
		"nested sequence entry": {
			input: "- - |-\n    old\n  - 1\n",
			value: "new\ntext",
			want:  "- - |-\n    new\n    text\n  - 1\n",
		},
		"key": {
			input: "? |-\n  old\n: 1\n",
			value: "new",
			want:  "new: 1\n",
		},
		"tag and anchor": {
			input: "a: !!str &x |-\n  old\nb: *x\n",
			value: "new",
			want:  "a: !!str &x new\nb: *x\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			bodies := map[string]ast.Node{
				"go-yaml":  goYAMLBody(t, tc.input),
				"niceyaml": yamltest.FirstDocument(t, tc.input).AST(),
			}
			for parser, body := range bodies {
				setBlockValue(t, body, tc.value)
				assert.Equal(t, tc.want, mustEncode(t, body), parser)
			}
		})
	}
}

// TestMarshal_blockTrimmedValueAST checks an encode of a block that niceyaml
// parsed after a program removed the spaces at the end of its value. The
// go-yaml parser drops those spaces, so the value is then the one that
// go-yaml reads from the origin of the block.
func TestMarshal_blockTrimmedValueAST(t *testing.T) {
	t.Parallel()

	body := yamltest.FirstDocument(t, "a: |-\n  x \n").AST()
	assert.Equal(t, "a: \"x \"\n", mustEncode(t, body))

	setBlockValue(t, body, "x")
	assert.Equal(t, "a: x\n", mustEncode(t, body))
}

// setBlockValue sets the Value of the string node of the first literal or
// folded block in root, as a program does. It does not change the token of
// the node.
func setBlockValue(t *testing.T, root ast.Node, value string) {
	t.Helper()

	for _, n := range ast.Filter(ast.LiteralType, root) {
		lit, ok := n.(*ast.LiteralNode)
		require.True(t, ok)

		lit.Value.Value = value

		return
	}

	require.Fail(t, "no literal or folded block")
}

// TestMarshal_blockMisreadAST checks an encode of a block whose value the
// go-yaml parser misreads. The output holds the text that the source of the
// block holds.
func TestMarshal_blockMisreadAST(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  string
	}{
		"folded without a final line break": {
			input: "a: >-\n  x\n  y",
			want:  "a: x y\n",
		},
		"space below a tab": {
			input: "a: |-\n  \tx\n    y\n",
			want:  "a: \"\\tx\\n  y\"\n",
		},
		"tab without a final line break": {
			input: "a: |-\n  \t",
			want:  "a: \"\\t\"\n",
		},
		"indentation indicator above an empty line": {
			input: "k:\n  - >2-\n    x \n\n  - 1\n",
			want:  "k:\n  - \"x \"\n  - 1\n",
		},
		"space at the end without indentation": {
			input: "--- |-\nx \n",
			want:  "\"x \"\n",
		},
		"folded without indentation": {
			input: "--- >-\nx\ny",
			want:  "x y\n",
		},
		"line of spaces without indentation": {
			input: "--- |-\nx\n \n...\n",
			want:  "\"x\\n \"\n",
		},
		"indentation indicator below a document marker": {
			input: "--- |2-\n  x\n",
			want:  "x\n",
		},
		"indentation indicator of one space": {
			input: "--- |1-\n x\n",
			want:  "x\n",
		},
		"indentation indicator with CRLF line breaks": {
			input: "--- |2\r\n  x\r\n  y\r\n",
			want:  "|\n  x\n  y\n",
		},
		"indentation indicator of a folded block": {
			input: "--- >3-\n   x\n   y\n",
			want:  "x y\n",
		},
		"indentation indicator with a leading space": {
			input: "--- |2-\n   x\n",
			want:  "\" x\"\n",
		},
		"indentation indicator above a line of spaces": {
			input: "--- |2-\n  x\n   \n",
			want:  "\"x\\n \"\n",
		},
		"indentation indicator below a tag and an anchor": {
			input: "--- !!str &a |2-\n  x\n",
			want:  "!!str &a x\n",
		},
		"indentation indicator below a tag without a document marker": {
			input: "!!str |2-\n  x\n",
			want:  "!!str x\n",
		},
		"indentation indicator of a header behind a space": {
			input: " |2-\n  x\n",
			want:  "x\n",
		},
		"indentation indicator above another document": {
			input: "--- |2-\n  x\n---\nb: 1\n",
			want:  "x\n",
		},
		"indentation indicator above a comment": {
			input: "--- |2\n  x\n # e\n",
			want:  "|\n  x\n",
		},
		"indentation indicator above a line with less indentation": {
			input: "--- |2\n  x\n y\n",
			want:  "\" x\\ny\\n\"\n",
		},
		"indentation indicator of a folded block above a line with less indentation": {
			input: "--- >2-\n  first\n second\n",
			want:  "\" first\\nsecond\"\n",
		},
		"indentation indicator of one space above a line without indentation": {
			input: "--- |1\n x\ny\n",
			want:  "\" x\\ny\\n\"\n",
		},
		"indentation indicator below a key with an anchor": {
			input: "- &x a: |1\n      x\n  b: 1\n",
			want:  "- &x a: \"   x\\n\"\n  b: 1\n",
		},
		"indentation indicator below a root key with an anchor": {
			input: "&x a: |1\n     x\n",
			want:  "&x a: \"    x\\n\"\n",
		},
		"indentation indicator below a key with a tag": {
			input: "- !!str a: |1\n         y\n",
			want:  "- !!str a: \"      y\\n\"\n",
		},
		"indentation indicator below an empty key with a tag": {
			input: "- !!str : |1\n    x\n",
			want:  "- !!str \"\": \" x\\n\"\n",
		},
		"indentation indicator below a root empty key with a tag": {
			input: "!!str : |3\n   x\n",
			want:  "!!str \"\": |\n  x\n",
		},
		"indentation indicator with leading spaces below a root empty key with a tag": {
			input: "!!str : |2\n    x\n",
			want:  "!!str \"\": \"  x\\n\"\n",
		},
		"indentation indicator below an explicit quoted key": {
			input: "? \"a\"\n: |1\n    y\n",
			want:  "\"a\": \"   y\\n\"\n",
		},
		"indentation indicator below an explicit block key": {
			input: "? |\n  t\n: |1\n    y\n",
			want:  "\"t\\n\": \"   y\\n\"\n",
		},
		"indentation indicator below an alias key": {
			input: "- &x 1\n- *x : |1\n   y\n",
			want:  "- &x 1\n- *x : |\n    y\n",
		},
		"indentation indicator of a folded block below a key with an anchor": {
			input: "&x a: >1-\n     x\n     y \n\n     z\nb: 1\n",
			want:  "&x a: \"    x\\n    y \\n\\n    z\"\nb: 1\n",
		},
		"indentation indicator below a key with an anchor with every final line break": {
			input: "- &x a: |1+\n      x\n\n  b: 1\n",
			want:  "- &x a: \"   x\\n\\n\"\n\n  b: 1\n",
		},
		"indentation indicator below a key with an anchor with CRLF line breaks": {
			input: "&x a: |1\r\n     x\r\n      y\r\nb: 1\r\n",
			want:  "&x a: \"    x\\n     y\\n\"\nb: 1\n",
		},
		"indentation indicator below a key with an anchor with CR line breaks": {
			input: "- &x a: |1+\r         k\r  b: 1\r",
			want:  "- &x a: \"      k\\n\"\n  b: 1\n",
		},
		"indentation indicator below a key with an anchor with CR line breaks below a line of spaces": {
			input: "&x a: |1\r       \r     x\r",
			want:  "&x a: \"      \\n    x\\n\"\n",
		},
		"indentation indicator below a key with an anchor above a line of spaces": {
			input: "&x a: |1-\n     x\n      \n",
			want:  "&x a: \"    x\\n     \"\n",
		},
		"indentation indicator below a key with an anchor above spaces at the end": {
			input: "&x a: |1-\n     x\n      ",
			want:  "&x a: \"    x\\n     \"\n",
		},
		"indentation indicator below a key with an anchor above a comment": {
			input: "&x a: |1\n     x\n# c\nb: 1\n",
			want:  "&x a: \"    x\\n\"\nb: 1\n",
		},
		// The go-yaml parser reads the last line as a comment, although it
		// belongs to the text. The output holds the lines above it.
		"indentation indicator below a key with an anchor above an indented comment": {
			input: "&x a: |1\n     x\n  # c\nb: 1\n",
			want:  "&x a: \"    x\\n\"\nb: 1\n",
		},
		// Below an empty block and a blank line, the go-yaml scanner reads the
		// "?" or the "-" before a key into the text of the key.
		"indentation indicator after an empty block below an explicit key with only spaces": {
			input: "c: |\n\n? a: |1-\n   \n",
			want:  "c: \"\"\n? \n  a: \"\"\n:\n",
		},
		"indentation indicator after an empty block below an entry in an explicit key with only spaces": {
			input: "c: |\n\n? - a: |1-\n  \n",
			want:  "c: \"\"\n? \n  - a: \"\"\n:\n",
		},
		"indentation indicator after an empty block below an explicit key with only spaces and a line break": {
			input: "c: |\n\n? a: |1\n     \n",
			want:  "c: \"\"\n? \n  a: \"  \\n\"\n:\n",
		},
		"indentation indicator after an empty block below an explicit key": {
			input: "c: |\n\n? a: |1\n      x\n",
			want:  "c: \"\"\n? \n  a: \"   x\\n\"\n:\n",
		},
		"indentation indicator after an empty block below an explicit key behind more spaces": {
			input: "c: |\n\n?   a: |1\n        x\n",
			want:  "c: \"\"\n? \n    a: \"   x\\n\"\n:\n",
		},
		"indentation indicator after an empty block below an explicit key with an anchor": {
			input: "c: |\n\n? &x a: |1\n      x\n",
			want:  "c: \"\"\n? \n  &x a: \"   x\\n\"\n:\n",
		},
		"indentation indicator after an empty block below a key in a sequence entry": {
			input: "c:\n- |\n\n- a: |1\n      x\n",
			want:  "c:\n- \"\"\n- a: \"   x\\n\"\n",
		},
		// The text of a quoted key is not indentation, even when it starts with
		// an indicator.
		"indentation indicator below a quoted key that starts with an indicator": {
			input: "\"- a\": |1\n   x\n",
			want:  "\"- a\": \"  x\\n\"\n",
		},
		"empty with the keep indicator": {
			input: "a: |+\n",
			want:  "a: \"\"\n",
		},
		"empty with the keep indicator in a folded block": {
			input: "a: >+\n",
			want:  "a: \"\"\n",
		},
		"empty with the keep indicator and CRLF line breaks": {
			input: "a: |+\r\n",
			want:  "a: \"\"\n",
		},
		"empty with the keep indicator without a line break": {
			input: "a: |+",
			want:  "a: \"\"\n",
		},
		"empty with the keep indicator with a comment on the header": {
			input: "a: |+ # c\n",
			want:  "a: \"\"\n",
		},
		"empty with the keep and indentation indicators below a document marker": {
			input: "--- |2+\n",
			want:  "\"\"\n",
		},
		"empty with the keep and indentation indicators": {
			input: "k:\n  a: |2+\n",
			want:  "k:\n  a: \"\"\n",
		},
		"empty with the keep indicator in a sequence entry": {
			input: "- |+\n",
			want:  "- \"\"\n",
		},
		"empty with the keep indicator at the root": {
			input: "|+\n",
			want:  "\"\"\n",
		},
		"empty with the keep indicator below a tag and an anchor": {
			input: "a: !!str &x |+\n",
			want:  "a: !!str &x \"\"\n",
		},
		"empty with the keep indicator in an explicit key": {
			input: "? |+\n",
			want:  "\"\":\n",
		},
		"empty line with the keep indicator": {
			input: "a: |+\n\n",
			want:  "a: \"\\n\"\n",
		},
		"empty lines with the keep indicator": {
			input: "a: |+\n\n\n",
			want:  "a: \"\\n\\n\"\n",
		},
		"line of spaces with the keep indicator": {
			input: "a: |+\n  ",
			want:  "a: \"\\n\"\n",
		},
		"line of spaces with the keep and indentation indicators": {
			input: "a: |2+\n  \nb: 1\n",
			want:  "a: \"\\n\"\nb: 1\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, mustEncode(t, goYAMLBody(t, tc.input)))
		})
	}
}

// TestMarshal_blockClearedValueAST checks an encode of a block that holds
// only spaces after a program sets the value of its node to "" and keeps
// the token. The parser read another value, so the output does not hold the
// spaces of the source.
func TestMarshal_blockClearedValueAST(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		parse func(t *testing.T, in string) ast.Node
		input string
	}{
		"node of the go-yaml parser": {
			parse: goYAMLBody,
			input: "a: |2-\n   \n    \n",
		},
		"node that niceyaml decodes": {
			parse: func(t *testing.T, in string) ast.Node {
				t.Helper()

				node, err := yamltest.FirstDocument(t, in).Decode[ast.Node](t.Context())
				require.NoError(t, err)

				return node
			},
			input: "a: |2-\n    \n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			body := tc.parse(t, tc.input)

			m, ok := body.(*ast.MappingNode)
			require.True(t, ok)

			lit, ok := m.Values[0].Value.(*ast.LiteralNode)
			require.True(t, ok)
			require.NotEmpty(t, lit.Value.Value)

			lit.Value.Value = ""

			assert.Equal(t, "a: \"\"\n", mustEncode(t, body))
		})
	}
}

// TestMarshal_blockMovedAST checks an encode of a block that holds only
// spaces after a program moves its node. The indentation of the block then
// still counts from the column of the key in the source.
func TestMarshal_blockMovedAST(t *testing.T) {
	t.Parallel()

	const input = "a:\n  b: |2-\n      \n  c: 1\n"

	tcs := map[string]struct {
		move func(root, inner *ast.MappingNode) ast.Node
		want string
	}{
		"to another column": {
			move: func(root, inner *ast.MappingNode) ast.Node {
				inner.AddColumn(2)

				return root
			},
			want: "a:\n    b: \"  \"\n    c: 1\n",
		},
		"to another key": {
			move: func(root, inner *ast.MappingNode) ast.Node {
				root.Values[0].Value = inner.Values[0].Value

				return root
			},
			want: "a: \"  \"\n",
		},
		"to a mapping at another column": {
			move: func(root, inner *ast.MappingNode) ast.Node {
				root.Values = append(root.Values, inner.Values[0])

				return root
			},
			want: "a:\n  b: \"  \"\n  c: 1\nb: \"  \"\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root, ok := goYAMLBody(t, input).(*ast.MappingNode)
			require.True(t, ok)

			inner, ok := root.Values[0].Value.(*ast.MappingNode)
			require.True(t, ok)

			assert.Equal(t, tc.want, mustEncode(t, tc.move(root, inner)))
		})
	}
}

// TestMarshal_blockMovedSpaceLineAST checks an encode of a block of only
// spaces, or of text below a key with an anchor, in a tree that a program
// moves to another column. The go-yaml parser read the block before the move,
// so the encoder finds the indentation from the columns of the source.
func TestMarshal_blockMovedSpaceLineAST(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  string
		// Reports whether niceyaml parses the input, and not go-yaml.
		niceyaml bool
	}{
		"root block": {
			input: "|1-\n   \n \n",
			want:  "\"  \"\n",
		},
		"root block after a block in the first column": {
			input: "---\n|1\n  \n...\n!!str |1-\n   \n    \n",
			want:  "!!str \"  \\n   \"\n",
		},
		"root block after an end marker": {
			input: "x\n...\n!!str |1\n   \n",
			want:  "!!str \"  \\n\"\n",
		},
		"alias key after an explicit key": {
			input: "r: &x 1\n? a\n: b\n*x : |1-\n    \n     \n",
			want:  "r: &x 1\na: b\n*x : \"   \\n    \"\n",
		},
		"quoted key with a tab": {
			input: "'\t': |2-\n   \n    \n",
			want:  "'\t': \" \\n  \"\n",
		},
		"key after a line with a tab": {
			input:    "? !t |\n \t\n: |3\n      \n",
			want:     "!t \"\\t\\n\": \"   \\n\"\n",
			niceyaml: true,
		},
		"key with a tag": {
			input: "!!str a: >1\n        \n",
			want:  "!!str a: \"       \\n\"\n",
		},
		"key with an anchor in a sequence entry": {
			input: "- &x a: |1\n    \n     \n  b: 1\n",
			want:  "- &x a: \" \\n  \\n\"\n  b: 1\n",
		},
		"text below a key with an anchor in a sequence entry": {
			input: "- &x a: |1\n      x\n  b: 1\n",
			want:  "- &x a: \"   x\\n\"\n  b: 1\n",
		},
		"quoted key with a tag and a tab in an explicit key": {
			input: "k:\n  ? !t \"q\tz\": |+1\n   \n",
			want:  "k:\n  !t \"q\\tz\": \"\\n\"\n",
		},
		"empty key with a tag in a sequence entry": {
			input: "- !!str : |1\n    \n",
			want:  "- !!str \"\": \" \\n\"\n",
		},
		"empty key with a tag in an explicit key without a value": {
			input:    "? !!str : |1-\n   \n",
			want:     "? \n  !!str \"\": \"\"\n:\n",
			niceyaml: true,
		},
		"plain key with tabs in it and after it": {
			input: "é\tb \t\t: |2-\n     \n",
			want:  "éb: \"   \"\n",
		},
		"key after an empty block key": {
			input:    "? |1\n\n: a: |1\n     \n",
			want:     "\"\":\n  a: \"  \\n\"\n",
			niceyaml: true,
		},
		"key after a sequence that ends in a block of only spaces": {
			input:    "? - |1\n     \n: a: |1\n     \n",
			want:     "? \n  - \"  \\n\"\n:\n  a: \"  \\n\"\n",
			niceyaml: true,
		},
		"alias key in an explicit key without a value": {
			input:    "r: &x 1\n? *x : |1\n     \n",
			want:     "r: &x 1\n? \n  *x : \"  \\n\"\n:\n",
			niceyaml: true,
		},
		"key after the colon of an explicit key that holds an empty value": {
			input: "w:\n ? a:\n    b:\n    ? c\n    : 1\n :  d : |2-\n           \n",
			want:  "w:\n a:\n    b:\n    c:\n      1:\n    d: \"     \"\n",
		},
		"key with an anchor after the colon of an explicit key that holds an empty value": {
			input: "w:\n ? a:\n    b:\n    ? c\n    : 1\n :  &x d : |2\n           \n",
			want:  "w:\n a:\n    b:\n    c:\n      1:\n    &x d: \"     \\n\"\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := parser.ParseBytes([]byte(tc.input), 0)
			if tc.niceyaml {
				f, err = niceyaml.NewSourceFromString(tc.input).File()
			}

			require.NoError(t, err)
			require.NotEmpty(t, f.Docs)

			for _, doc := range f.Docs {
				doc.Body.AddColumn(2)
			}

			assert.Equal(t, tc.want, mustEncode(t, f.Docs[len(f.Docs)-1].Body))
		})
	}
}

// TestMarshal_blockMovedLeftAST checks an encode of a block of only spaces
// after a program moves the mapping of the block to the left. The block stands
// in an explicit key without a value. The output holds the value that niceyaml
// parsed.
func TestMarshal_blockMovedLeftAST(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  string
		// Holds the number of columns that the mapping below "w" moves.
		columns int
	}{
		"explicit key without a value": {
			input:   "w:\n    ? a : |1-\n       \n",
			columns: -2,
			want:    "w:\n  ? \n    a: \"\"\n  :\n",
		},
		"folded block in an explicit key without a value": {
			input:   "w:\n    ? a : >-1\n       \n",
			columns: -3,
			want:    "w:\n ? \n   a: \"\"\n :\n",
		},
		"anchor on an empty key in an explicit key without a value": {
			input:   "w:\n    ? &x : |2-\n       \n",
			columns: -2,
			want:    "w:\n  ? \n    &x null: \"\"\n  :\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := niceyaml.NewSourceFromString(tc.input).File()
			require.NoError(t, err)

			body, ok := f.Docs[0].Body.(*ast.MappingNode)
			require.True(t, ok)

			body.Values[0].Value.AddColumn(tc.columns)
			assert.Equal(t, tc.want, mustEncode(t, body))
		})
	}
}

// TestMarshal_blockMergedExplicitKeyAST checks an encode of a block of only
// spaces after a program merges the mapping of the block into a mapping further
// left. An explicit key without a value stands before the block. The null that
// the niceyaml parser makes for the value hides the start of the line of the
// block.
func TestMarshal_blockMergedExplicitKeyAST(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// Holds the index of the merged mapping among the mappings of the input.
		mapping int
		want    string
	}{
		"anchor as wide as the move": {
			input:   "w:\n   ? &x a: |1\n         \n",
			mapping: 1,
			want:    "x: 1\ny: 2\n? \n  &x a: \"   \\n\"\n:\n",
		},
		"tag as wide as the move": {
			input:   "w:\n   ? !t a: >1+\n         \n",
			mapping: 1,
			want:    "x: 1\ny: 2\n? \n  !t a: \"   \\n\"\n:\n",
		},
		"explicit key with the strip indicator": {
			input:   "w:\n    ? a : |1-\n       \n",
			mapping: 1,
			want:    "x: 1\ny: 2\n? \n  a: \"\"\n:\n",
		},
		"mapping taken out of the explicit key": {
			input:   "? a: |2-\n   \n",
			mapping: 1,
			want:    "x: 1\ny: 2\na: \"\"\n",
		},
		"mapping taken out of a sequence in the explicit key": {
			input:   "? - a: |2-\n   \n",
			mapping: 1,
			want:    "x: 1\ny: 2\na: \"\"\n",
		},
		"key below the explicit key": {
			input: "- ? - |\n  a: |3-\n    \n",
			want:  "x: 1\ny: 2\n? \n  - \"\"\n:\na: \"\"\n",
		},
		"key in the entry below the explicit key": {
			input:   "- ? : |\n- a: |3-\n    \n",
			mapping: 2,
			want:    "x: 1\ny: 2\na: \"\"\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dst, ok := goYAMLBody(t, "x: 1\ny: 2\n").(*ast.MappingNode)
			require.True(t, ok)

			f, err := niceyaml.NewSourceFromString(tc.input).File()
			require.NoError(t, err)

			mappings := ast.Filter(ast.MappingType, f.Docs[0].Body)
			require.Greater(t, len(mappings), tc.mapping)

			src, ok := mappings[tc.mapping].(*ast.MappingNode)
			require.True(t, ok)

			dst.Merge(src)
			assert.Equal(t, tc.want, mustEncode(t, dst))
		})
	}
}

// TestMarshal_blockMergedEmptyKeyAST checks an encode of a block of only
// spaces of the indentation below an empty key, after a program merges the
// mapping of the key into a mapping further left. The output holds the empty
// value that niceyaml parsed.
func TestMarshal_blockMergedEmptyKeyAST(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// Holds the index of the merged mapping among the mappings of the input.
		mapping int
		want    string
	}{
		"tag below an explicit key without a value": {
			input: "- ? - |\n  !!str : |3-\n    \n",
			want:  "x: 1\ny: 2\n? \n  - \"\"\n:\n!!str \"\": \"\"\n",
		},
		"tag in the entry below an explicit key without a value": {
			input:   "- ? : |\n- !!str : |3-\n    \n",
			mapping: 2,
			want:    "x: 1\ny: 2\n!!str \"\": \"\"\n",
		},
		"tag taken out of an explicit key without a value": {
			input:   "? ? [a]\n  : !!str : |2-\n   \n",
			mapping: 2,
			want:    "x: 1\ny: 2\n!!str \"\": \"\"\n",
		},
		"tag and anchor taken out of an explicit key without a value": {
			input:   "? !!str &z : |-1\n  \n",
			mapping: 1,
			want:    "x: 1\ny: 2\n!!str &z \"\": \"\"\n",
		},
		"without a tag": {
			input: "- : |-3\n    \n",
			want:  "x: 1\ny: 2\nnull: \"\"\n",
		},
		"explicit key without a value and without a tag": {
			input: "- ?  : |2-\n       \n- z\n",
			want:  "x: 1\ny: 2\n? \n   null: \"\"\n:\n",
		},
		"flow collection key above a sequence": {
			input: "? [ : 1]\n: - : |3\n       \n",
			want:  "x: 1\ny: 2\n? [{null: 1}]\n:\n  - null: \"\"\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dst, ok := goYAMLBody(t, "x: 1\ny: 2\n").(*ast.MappingNode)
			require.True(t, ok)

			f, err := niceyaml.NewSourceFromString(tc.input).File()
			require.NoError(t, err)

			mappings := ast.Filter(ast.MappingType, f.Docs[0].Body)
			require.Greater(t, len(mappings), tc.mapping)

			src, ok := mappings[tc.mapping].(*ast.MappingNode)
			require.True(t, ok)

			dst.Merge(src)
			assert.Equal(t, tc.want, mustEncode(t, dst))
		})
	}
}

// TestMarshal_blockMergedAST checks an encode of a block that holds only
// spaces below an entry without a value, after a program merges the mapping
// of the block into a mapping at another column. The indentation of the
// block then still counts from the column of the key in the source.
func TestMarshal_blockMergedAST(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  string
	}{
		"only spaces": {
			input: "a:\n  x:\n  b: |2-\n      \n",
			want:  "r: 1\nx:\nb: \"  \"\n",
		},
		"only spaces of the indentation": {
			input: "a:\n  x:\n  b: |2-\n    \n",
			want:  "r: 1\nx:\nb: \"\"\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root, ok := goYAMLBody(t, "r: 1\n").(*ast.MappingNode)
			require.True(t, ok)

			source, ok := goYAMLBody(t, tc.input).(*ast.MappingNode)
			require.True(t, ok)

			inner, ok := source.Values[0].Value.(*ast.MappingNode)
			require.True(t, ok)

			root.Merge(inner)

			assert.Equal(t, tc.want, mustEncode(t, root))
		})
	}
}

// TestMarshal_blockIndicatorAST checks that a literal or folded block with
// an indentation indicator in an [ast.Node] field keeps its text through
// each decode and encode.
func TestMarshal_blockIndicatorAST(t *testing.T) {
	t.Parallel()

	type fields struct {
		Dev ast.Node `yaml:"dev"`
	}

	type nested struct {
		A fields `yaml:"a"`
	}

	inField := func(v any) any { return map[string]any{"a": map[string]any{"dev": v}} }
	inRoot := func(v any) any { return map[string]any{"dev": v} }

	tcs := map[string]struct {
		// Holds the value that the input and the output read as.
		value any
		input string
		// Holds a part of the text of each round. An entry of a sequence
		// names only its header, because the column of its lines can differ
		// from the input.
		want string
		// Reports whether the input decodes into fields and not into nested.
		root bool
	}{
		"literal with leading spaces": {
			input: "a:\n  dev: |2\n      x\n    y\n",
			value: inField("  x\ny\n"),
			want:  "a:\n  dev: \"  x\\ny\\n\"\n",
		},
		"folded with leading spaces": {
			input: "a:\n  dev: >2\n      x\n    y\n",
			value: inField("  x\ny\n"),
			want:  "a:\n  dev: \"  x\\ny\\n\"\n",
		},
		"indicator 4 with leading spaces": {
			input: "a:\n  dev: |4\n        x\n      y\n",
			value: inField("  x\ny\n"),
			want:  "a:\n  dev: \"  x\\ny\\n\"\n",
		},
		"leading spaces after a line break": {
			input: "a:\n  dev: |2\n\n      x\n    y\n",
			value: inField("\n  x\ny\n"),
			want:  "a:\n  dev: \"\\n  x\\ny\\n\"\n",
		},
		"leading line of spaces": {
			input: "a:\n  dev: |2\n      \n    y\n",
			value: inField("  \ny\n"),
			want:  "a:\n  dev: \"  \\ny\\n\"\n",
		},
		"no leading spaces": {
			input: "a:\n  dev: |2\n    x\n    y\n",
			value: inField("x\ny\n"),
			want:  "a:\n  dev: |\n    x\n    y\n",
		},
		"no leading spaces with strip chomping": {
			input: "a:\n  dev: |2-\n    x\n      y\n",
			value: inField("x\n  y"),
			want:  "a:\n  dev: |-\n    x\n      y\n",
		},
		"sequence entry": {
			input: "a:\n  dev:\n  - |2\n    x\n    y\n",
			value: inField([]any{"x\ny\n"}),
			want:  "- |\n",
		},
		"tagged sequence entry": {
			input: "dev:\n- !t |2\n  x\n  y\n",
			value: inRoot([]any{"x\ny\n"}),
			want:  "- !t |\n",
			root:  true,
		},
		"anchored sequence entry": {
			input: "dev:\n- &n |2\n  x\n  y\n",
			value: inRoot([]any{"x\ny\n"}),
			want:  "- &n |\n",
			root:  true,
		},
		"sequence entry one column right of the dash": {
			input: "dev:\n- |1\n x\n y\n",
			value: inRoot([]any{"x\ny\n"}),
			want:  "- |\n",
			root:  true,
		},
		"only spaces": {
			input: "a:\n  dev: |2-\n      \n",
			value: inField("  "),
			want:  "a:\n  dev: \"  \"\n",
		},
		"only spaces of the indentation": {
			input: "a:\n  dev: |2-\n    \n",
			value: inField(""),
			want:  "a:\n  dev: \"\"\n",
		},
		// The parser puts the token of the empty value of the key between
		// the "?" and the next token.
		"only spaces of the indentation in a sequence in a key": {
			input: "a:\n  dev:\n    ? - |1-\n       \n",
			value: inField(map[string]any{"[]": nil}),
			want:  "- \"\"\n",
		},
		"only spaces of the indentation in a mapping in a key": {
			input: "a:\n  dev:\n    ? b: |1-\n       \n",
			value: inField(map[string]any{"map[b:]": nil}),
			want:  "b: \"\"\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			text := tc.input

			for range 2 {
				doc := yamltest.FirstDocument(t, text)

				read, err := doc.Decode[any](t.Context())
				require.NoError(t, err)
				assert.Equal(t, tc.value, read)

				var v any

				if tc.root {
					v, err = doc.Decode[fields](t.Context())
				} else {
					v, err = doc.Decode[nested](t.Context())
				}

				require.NoError(t, err)

				got, err := encoder.Marshal(t.Context(), v)
				require.NoError(t, err)

				text = string(got)
				assert.Contains(t, text, tc.want)
			}

			read, err := yamltest.FirstDocument(t, text).Decode[any](t.Context())
			require.NoError(t, err)
			assert.Equal(t, tc.value, read)
		})
	}
}

// TestMarshal_propertiesInSequence checks where a block collection under a
// tag or an anchor sits when a marshaler returns it for a slice entry.
func TestMarshal_propertiesInSequence(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input any
		want  string
	}{
		"collection at the column of the dash": {
			input: []rawYAML{"!t\nw:\n  k: 1\nb: 2\n"},
			want:  "- !t\n  w:\n    k: 1\n  b: 2\n",
		},
		"collection right of the dash": {
			input: []rawYAML{"&x\n    w:\n      k: 1\n    b: 2\n"},
			want:  "- &x\n  w:\n    k: 1\n  b: 2\n",
		},
		"sequence in nested mappings": {
			input: map[string]any{"k": map[string]any{"l": []rawYAML{"!t\nw:\n  k: 1\nb: 2\n"}}},
			want:  "k:\n  l:\n  - !t\n    w:\n      k: 1\n    b: 2\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, mustEncode(t, tc.input))
		})
	}
}

// TestMarshal_propertiesInSequenceBareEntry checks that an encode keeps the
// value of a mapping entry under its key when the entry stands without a
// mapping under a tag or an anchor in a sequence. The encode writes the entry
// as a mapping below the tag or the anchor.
func TestMarshal_propertiesInSequenceBareEntry(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		// Holds a sequence whose entry is a mapping with one entry under a
		// tag or an anchor.
		input string
		want  string
	}{
		"tag": {
			input: "- !t\n  a:\n    b: 1\n",
			want:  "- !t\n  a:\n    b: 1\n",
		},
		"anchor": {
			input: "- &x\n  a:\n    b: 1\n    c: 2\n",
			want:  "- &x\n  a:\n    b: 1\n    c: 2\n",
		},
		"tag and anchor": {
			input: "- !t &x\n  a:\n    b: 1\n",
			want:  "- !t &x\n  a:\n    b: 1\n",
		},
		"right of the dash": {
			input: "- !t\n      a:\n        b: 1\n",
			want:  "- !t\n  a:\n    b: 1\n",
		},
		"block scalar": {
			input: "- !t\n  a: |\n    x\n    y\n",
			want:  "- !t\n  a: |\n    x\n    y\n",
		},
		"block scalar with an indentation indicator": {
			input: "- !t\n  a: |2\n      x\n    y\n",
			want:  "- !t\n  a: \"  x\\ny\\n\"\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			seq, ok := goYAMLBody(t, tc.input).(*ast.SequenceNode)
			require.True(t, ok)

			seq.Values[0] = bareEntry(t, seq.Values[0])

			assert.Equal(t, tc.want, mustEncode(t, seq))
		})
	}

	t.Run("entry from a map item", func(t *testing.T) {
		t.Parallel()

		seq, ok := goYAMLBody(t, "- !t\n  a: 1\n").(*ast.SequenceNode)
		require.True(t, ok)

		tag, ok := seq.Values[0].(*ast.TagNode)
		require.True(t, ok)

		item, err := yaml.ValueToNode(yaml.MapItem{Key: "a", Value: map[string]int{"b": 1}})
		require.NoError(t, err)
		require.IsType(t, &ast.MappingValueNode{}, item)

		tag.Value = item

		assert.Equal(t, "- !t\n  a:\n    b: 1\n", mustEncode(t, seq))
	})

	// The value of the entry comes from another document, so its lines can
	// sit at or left of the column of the key.
	grafts := map[string]struct {
		input string
		// Holds a mapping whose first value replaces the value in input.
		value string
		want  string
	}{
		"mapping at the column of the key": {
			input: "- !t\n  a: 1\n",
			value: "z:\n  b: 1\n",
			want:  "- !t\n  a:\n    b: 1\n",
		},
		"mapping left of the key": {
			input: "- !t\n      a: 1\n",
			value: "z:\n    b: 1\n    c: 2\n",
			want:  "- !t\n  a:\n    b: 1\n    c: 2\n",
		},
		"mapping left of the key under an anchor": {
			input: "- &x\n    a: 1\n",
			value: "z:\n b: 1\n",
			want:  "- &x\n  a:\n    b: 1\n",
		},
		"sequence at the first column": {
			input: "- !t\n  a: 1\n",
			value: "z:\n- 1\n- 2\n",
			want:  "- !t\n  a:\n    - 1\n    - 2\n",
		},
		"block scalar at the column of the key": {
			input: "- !t\n  a: 1\n",
			value: "z: |\n  x\n  y\n",
			want:  "- !t\n  a: |\n    x\n    y\n",
		},
		"block scalar with the indicator 1": {
			input: "- !t\n  a: 1\n",
			value: "z: |1\n   x\n  y\n",
			want:  "- !t\n  a: \"  x\\n y\\n\"\n",
		},
		"block scalar with the indicator 2": {
			input: "- !t\n  a: 1\n",
			value: "z: |2\n    x\n  y\n",
			want:  "- !t\n  a: \"  x\\ny\\n\"\n",
		},
		"block scalar with the indicator 2 and no leading spaces": {
			input: "- !t\n  a: 1\n",
			value: "z: |2\n  x\n  y\n",
			want:  "- !t\n  a: |\n    x\n    y\n",
		},
		"tagged block scalar with an indicator": {
			input: "- !t\n  a: 1\n",
			value: "z: !u |2-\n    x\n  y\n",
			want:  "- !t\n  a: !u \"  x\\ny\"\n",
		},
	}

	for name, tc := range grafts {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			seq, ok := goYAMLBody(t, tc.input).(*ast.SequenceNode)
			require.True(t, ok)

			source, ok := goYAMLBody(t, tc.value).(*ast.MappingNode)
			require.True(t, ok)

			mapping, ok := astnode.Content(seq.Values[0]).(*ast.MappingNode)
			require.True(t, ok)

			mapping.Values[0].Value = source.Values[0].Value
			seq.Values[0] = bareEntry(t, seq.Values[0])

			assert.Equal(t, tc.want, mustEncode(t, seq))
		})
	}
}

// bareEntry returns node with the mapping under its tags and anchors
// replaced by the first entry of that mapping.
func bareEntry(t *testing.T, node ast.Node) ast.Node {
	t.Helper()

	switch n := node.(type) {
	case *ast.TagNode:
		n.Value = bareEntry(t, n.Value)
	case *ast.AnchorNode:
		n.Value = bareEntry(t, n.Value)
	case *ast.MappingNode:
		require.NotEmpty(t, n.Values)

		return n.Values[0]

	default:
		require.Failf(t, "unexpected node", "%T", node)
	}

	return node
}

// TestMarshal_valueLeftOfKeyAST checks an encode of a value that a program
// gave a key at a column too far left for the key. The encode writes the
// value right of the key and does not change the node.
func TestMarshal_valueLeftOfKeyAST(t *testing.T) {
	t.Parallel()

	text, err := yaml.ValueToNode("x\ny")
	require.NoError(t, err)

	carriageReturn, err := yaml.ValueToNode("x\ry")
	require.NoError(t, err)

	breakInKey, err := yaml.ValueToNode(map[string]int{"x\ny": 1})
	require.NoError(t, err)

	// The key of anchoredKey is the key of breakInKey under an anchor.
	anchoredKey := goYAMLBody(t, "&x b: 1\n")
	keyed, ok := bareEntry(t, anchoredKey).(*ast.MappingValueNode)
	require.True(t, ok)

	anchor, ok := keyed.Key.(*ast.AnchorNode)
	require.True(t, ok)

	anchor.Value = ast.String(token.New("x\ny", "x\ny", anchor.Value.GetToken().Position))

	nilEntry, ok := goYAMLBody(t, "- 1\n- 2\n").(*ast.SequenceNode)
	require.True(t, ok)

	nilEntry.Values[0] = nil

	tcs := map[string]struct {
		input string
		// Replaces the value of the key a in input.
		value ast.Node
		want  string
	}{
		"mapping": {
			input: "a: 1\n",
			value: goYAMLBody(t, "b: 1\n"),
			want:  "a:\n  b: 1\n",
		},
		"mapping at the column of a nested key": {
			input: "k:\n  a: 1\n  c: 2\n",
			value: firstValue(t, "z:\n  b: 1\n"),
			want:  "k:\n  a:\n    b: 1\n  c: 2\n",
		},
		"mapping right of the key": {
			input: "a: 1\n",
			value: firstValue(t, "z:\n b: 1\n"),
			want:  "a:\n b: 1\n",
		},
		"nested mapping": {
			input: "k:\n  a: 1\n",
			value: goYAMLBody(t, "b:\n  c: |\n    x\n    y\n"),
			want:  "k:\n  a:\n    b:\n      c: |\n        x\n        y\n",
		},
		"sequence": {
			input: "k:\n  a: 1\n",
			value: goYAMLBody(t, "- 1\n- 2\n"),
			want:  "k:\n  a:\n    - 1\n    - 2\n",
		},
		"sequence at the column of the key": {
			input: "a: 1\n",
			value: goYAMLBody(t, "- 1\n- 2\n"),
			want:  "a:\n- 1\n- 2\n",
		},
		"tagged mapping": {
			input: "a: 1\nz: 2\n",
			value: goYAMLBody(t, "!t\nb: 1\n"),
			want:  "a: !t\n  b: 1\nz: 2\n",
		},
		"block scalar": {
			input: "k:\n  a: 1\n",
			value: firstValue(t, "z: |\n  b: 1\n"),
			want:  "k:\n  a: |\n    b: 1\n",
		},
		"string with a line break": {
			input: "k:\n  a: 1\n",
			value: text,
			want:  "k:\n  a: |-\n    x\n    y\n",
		},
		"mapping in a sequence": {
			input: "- a: 1\n",
			value: goYAMLBody(t, "b: 1\n"),
			want:  "- a:\n    b: 1\n",
		},
		"mapping entry without a mapping": {
			input: "a: 1\n",
			value: bareEntry(t, goYAMLBody(t, "b: 1\n")),
			want:  "a:\n  b: 1\n",
		},
		"flow mapping from the line below its key": {
			input: "- - a: 1\n",
			value: firstValue(t, "z:\n  {x: 1}\n"),
			want:  "- - a: {x: 1}\n",
		},
		"flow mapping with a comment": {
			input: "- a: 1\n",
			value: yamltest.FirstDocument(t, "{x: 1, # h\ny: 2}\n").AST(),
			want:  "- a: {x: 1, y: 2}\n",
		},
		"tagged flow mapping without a start token": {
			input: "a: 1\n",
			value: &ast.TagNode{
				BaseNode: &ast.BaseNode{},
				Start:    token.New("!t", "!t", &token.Position{Line: 1, Column: 1}),
				Value:    &ast.MappingNode{BaseNode: &ast.BaseNode{}, IsFlowStyle: true},
			},
			want: "a: !t {}\n",
		},
		"tagged empty block mapping in a sequence": {
			input: "- a: 1\n  c: 2\n",
			value: &ast.TagNode{
				BaseNode: &ast.BaseNode{},
				Start:    token.New("!t", "!t", &token.Position{Line: 1, Column: 1}),
				Value:    &ast.MappingNode{BaseNode: &ast.BaseNode{}},
			},
			want: "- a: !t {}\n  c: 2\n",
		},
		"anchored empty block sequence": {
			input: "a: 1\nc: 2\n",
			value: &ast.AnchorNode{
				BaseNode: &ast.BaseNode{},
				Start:    token.New("&", "&", &token.Position{Line: 1, Column: 1}),
				Name:     ast.String(token.New("x", "x", &token.Position{Line: 1, Column: 2})),
				Value:    &ast.SequenceNode{BaseNode: &ast.BaseNode{}},
			},
			want: "a: &x []\nc: 2\n",
		},
		"mapping with a line break in its key": {
			input: "a: 1\n",
			value: breakInKey,
			want:  "a:\n  \"x\\ny\": 1\n",
		},
		"mapping with a line break in its key under a nested key": {
			input: "k:\n  a: 1\n  c: 2\n",
			value: breakInKey,
			want:  "k:\n  a:\n    \"x\\ny\": 1\n  c: 2\n",
		},
		"mapping with a line break in its anchored key": {
			input: "a: 1\n",
			value: anchoredKey,
			want:  "a:\n  &x \"x\\ny\": 1\n",
		},
		"string with a space before its first line": {
			input: "k:\n  a: 1\n",
			value: ast.String(token.New(" x\n y", " x\n y", &token.Position{Line: 1, Column: 1, IndentNum: 2})),
			want:  "k:\n  a: \" x\\n y\"\n",
		},
		"string with a carriage return": {
			input: "k:\n  a: 1\n",
			value: carriageReturn,
			want:  "k:\n  a: \"x\\ry\"\n",
		},
		"document of a sequence": {
			input: "a: 1\n",
			value: goYAMLDocument(t, "- 1\n- 2\n"),
			want:  "a:\n- 1\n- 2\n",
		},
		"document of a mapping": {
			input: "a: 1\n",
			value: goYAMLDocument(t, "---\nb: 1\n"),
			want:  "a:\n  b: 1\n",
		},
		"document of a literal block in a flow mapping": {
			input: "{a: 1}\n",
			value: goYAMLDocument(t, "|-\n  p\n  q\n"),
			want:  "{a: \"p\\nq\"}\n",
		},
		"document of a mapping in a flow mapping": {
			input: "{a: 1}\n",
			value: goYAMLDocument(t, "---\nb: 1\n"),
			want:  "{a: {b: 1}}\n",
		},
		"mapping entry without a mapping in a flow mapping": {
			input: "{a: 1}\n",
			value: bareEntry(t, goYAMLBody(t, "b: 1\n")),
			want:  "{a: {b: 1}}\n",
		},
		"tagged mapping entry without a mapping in a flow mapping": {
			input: "{a: 1}\n",
			value: bareEntry(t, goYAMLBody(t, "!t\nb: 1\n")),
			want:  "{a: !t {b: 1}}\n",
		},
		"tagged empty nodes in a flow mapping": {
			input: "{a: 1}\n",
			value: yamltest.FirstDocument(t, "- !!str\n- !!str &m\n- !t\n- !t &n\n- 1\n").AST(),
			want:  "{a: [!!str \"\", !!str &m \"\", null, &n null, 1]}\n",
		},
		"sequence with a nil entry in a flow mapping": {
			input: "{a: 1}\n",
			value: nilEntry,
			want:  "{a: [2]}\n",
		},
		"empty node under a reserved tag and an anchor in a flow mapping": {
			input: "{a: 1}\n",
			value: yamltest.FirstDocument(t, "- !!map &n\n- 1\n").AST(),
			want:  "{a: [&n null, 1]}\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root := goYAMLBody(t, tc.input)

			entry := root
			for {
				if seq, ok := entry.(*ast.SequenceNode); ok {
					entry = seq.Values[0]

					continue
				}

				mapping, ok := entry.(*ast.MappingNode)
				require.True(t, ok)

				first := mapping.Values[0]
				if first.Key.String() == "a" {
					first.Value = tc.value

					break
				}

				entry = first.Value
			}

			before := root.String()

			assert.Equal(t, tc.want, mustEncode(t, root))
			assert.Equal(t, before, root.String())
		})
	}
}

// TestMarshal_emptiedCollectionAST checks an encode of a block collection
// whose entries a program removed. The encode writes the empty collection in
// flow style on the line of its key and does not change the node.
func TestMarshal_emptiedCollectionAST(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		// Holds the key a, whose value loses its entries.
		input string
		// Replaces the entries of a sequence. A mapping does not keep any.
		entries []ast.Node
		want    string
	}{
		"sequence in a sequence": {
			input: "- a:\n    - 1\n  c: 2\n",
			want:  "- a: []\n  c: 2\n",
		},
		"mapping in a sequence": {
			input: "- a:\n    b: 1\n  c: 2\n",
			want:  "- a: {}\n  c: 2\n",
		},
		"sequence at the root": {
			input: "a:\n  - 1\nc: 2\n",
			want:  "a: []\nc: 2\n",
		},
		"mapping at the root": {
			input: "a:\n  b: 1\nc: 2\n",
			want:  "a: {}\nc: 2\n",
		},
		"sequence at the column of its key": {
			input: "- a:\n  - 1\n  c: 2\n",
			want:  "- a: []\n  c: 2\n",
		},
		"sequence in a nested mapping": {
			input: "- k:\n    a:\n      - 1\n    c: 2\n",
			want:  "- k:\n    a: []\n    c: 2\n",
		},
		"anchored sequence": {
			input: "- a: &x\n    - 1\n  c: *x\n",
			want:  "- a: &x []\n  c: *x\n",
		},
		"tagged mapping": {
			input: "- a: !t\n    b: 1\n  c: 2\n",
			want:  "- a: !t {}\n  c: 2\n",
		},
		"sequence with comments": {
			input: "- a: # l\n    # h\n    - 1\n    # f\n  c: 2\n",
			want:  "- a: []\n  c: 2\n",
		},
		"sequence of nil entries in a sequence": {
			input:   "- a:\n    - 1\n    - 2\n  c: 2\n",
			entries: []ast.Node{nil, nil},
			want:    "- a: []\n  c: 2\n",
		},
		"sequence of nil entries at the root": {
			input:   "a:\n  - 1\nc: 2\n",
			entries: []ast.Node{nil},
			want:    "a: []\nc: 2\n",
		},
		"anchored sequence of nil entries": {
			input:   "a: &x\n  - 1\nc: *x\n",
			entries: []ast.Node{nil},
			want:    "a: &x []\nc: *x\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root := yamltest.FirstDocument(t, tc.input).AST()

			var held ast.Node

			astnode.Inspect(root, func(n ast.Node) bool {
				if mv, ok := n.(*ast.MappingValueNode); ok && mv.Key.GetToken().Value == "a" {
					held = mv.Value
				}

				return true
			})

			switch n := held.(type) {
			case *ast.AnchorNode:
				held = n.Value
			case *ast.TagNode:
				held = n.Value
			}

			switch n := held.(type) {
			case *ast.SequenceNode:
				n.Values = tc.entries
			case *ast.MappingNode:
				n.Values = nil
			default:
				require.Failf(t, "unexpected value", "%T", held)
			}

			before := root.String()

			assert.Equal(t, tc.want, mustEncode(t, root))
			assert.Equal(t, before, root.String())
		})
	}
}

// TestMarshal_documentInSequenceAST checks an encode of a document that a
// program made an entry of a sequence. The encode writes the value of the
// document without its markers and does not change the node.
func TestMarshal_documentInSequenceAST(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		// Holds a sequence whose last entry the document replaces.
		input string
		value *ast.DocumentNode
		want  string
	}{
		"start marker": {
			input: "- 1\n- 2\n",
			value: goYAMLDocument(t, "---\n3\n"),
			want:  "- 1\n- 3\n",
		},
		"start marker in a flow sequence": {
			input: "[1, 2]\n",
			value: goYAMLDocument(t, "---\n3\n"),
			want:  "[1, 3]\n",
		},
		"end marker": {
			input: "- 1\n- 2\n",
			value: goYAMLDocument(t, "3\n...\n"),
			want:  "- 1\n- 3\n",
		},
		"end marker in a flow sequence": {
			input: "[1, 2]\n",
			value: goYAMLDocument(t, "3\n...\n"),
			want:  "[1, 3]\n",
		},
		"mapping": {
			input: "- 1\n- 2\n",
			value: goYAMLDocument(t, "---\nb: 1\nc:\n  d: 2\n...\n"),
			want:  "- 1\n- b: 1\n  c:\n    d: 2\n",
		},
		"sequence": {
			input: "- 1\n- 2\n",
			value: goYAMLDocument(t, "---\n- 3\n- 4\n"),
			want:  "- 1\n- - 3\n  - 4\n",
		},
		"tagged mapping": {
			input: "- 1\n- 2\n",
			value: goYAMLDocument(t, "--- !t\nb: 1\nc: 2\n"),
			want:  "- 1\n- !t\n  b: 1\n  c: 2\n",
		},
		"literal block": {
			input: "- 1\n- 2\n",
			value: goYAMLDocument(t, "--- |\n  p\n  q\n"),
			want:  "- 1\n- |\n  p\n  q\n",
		},
		"literal block in a flow sequence": {
			input: "[1, 2]\n",
			value: goYAMLDocument(t, "--- |-\n  p\n  q\n"),
			want:  "[1, \"p\\nq\"]\n",
		},
		"mapping below a block that keeps its line breaks": {
			input: "- |+\n  x\n\n- 2\n",
			value: goYAMLDocument(t, "---\n\nb: 1\n"),
			want:  "- |+\n  x\n\n- b: 1\n",
		},
		"mapping in a flow sequence": {
			input: "[1, 2]\n",
			value: goYAMLDocument(t, "---\nb: 1\nc:\n  - 2\n"),
			want:  "[1, {b: 1, c: [2]}]\n",
		},
		"sequence in a flow sequence": {
			input: "[1, 2]\n",
			value: goYAMLDocument(t, "---\n- 3\n- 4\n"),
			want:  "[1, [3, 4]]\n",
		},
		"empty document": {
			input: "- 1\n- 2\n",
			value: goYAMLDocument(t, "---\n"),
			want:  "- 1\n- null\n",
		},
		"empty document in a flow sequence": {
			input: "[1, 2]\n",
			value: goYAMLDocument(t, "---\n"),
			want:  "[1, null]\n",
		},
		"document of comments in a flow sequence": {
			input: "[1, 2]\n",
			value: goYAMLDocument(t, "---\n# c\n"),
			want:  "[1, null]\n",
		},
		"document in a document": {
			input: "- 1\n- 2\n",
			value: ast.Document(token.New("---", "---", &token.Position{}), goYAMLDocument(t, "---\n3\n")),
			want:  "- 1\n- 3\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root := goYAMLBody(t, tc.input)

			seq, ok := root.(*ast.SequenceNode)
			require.True(t, ok)

			seq.Values[len(seq.Values)-1] = tc.value

			before := root.String()

			assert.Equal(t, tc.want, mustEncode(t, root))
			assert.Equal(t, before, root.String())
		})
	}
}

// TestMarshal_documentUnderNodeAST checks an encode of a document that a
// program put under a tag or an anchor, or after the "?" of an explicit key.
// The encode writes the value of the document without its markers and does
// not change the node. The rows without a document hold an empty node, or a
// block collection at the column that the root of a document has.
func TestMarshal_documentUnderNodeAST(t *testing.T) {
	t.Parallel()

	// The niceyaml parser keeps the comment above the entry b, so the go-yaml
	// printer writes this mapping on two lines.
	flowLines := ast.Document(
		token.New("---", "---", &token.Position{}),
		yamltest.FirstDocument(t, "---\n{a: 1, # c\n b: 2}\n").AST(),
	)

	entry, ok := goYAMLBody(t, "b: 1\n").(*ast.MappingNode)
	require.True(t, ok)

	empty, ok := goYAMLBody(t, "a:\n").(*ast.MappingNode)
	require.True(t, ok)

	emptyNode := empty.Values[0].Value

	tcs := map[string]struct {
		// Holds one node under a tag, an anchor, or a "?", which value
		// replaces.
		input string
		value ast.Node
		want  string
	}{
		"tag in a sequence": {
			input: "- !t 1\n- 2\n",
			value: goYAMLDocument(t, "---\n3\n"),
			want:  "- !t 3\n- 2\n",
		},
		"anchor in a sequence": {
			input: "- &x 1\n- 2\n",
			value: goYAMLDocument(t, "---\n3\n"),
			want:  "- &x 3\n- 2\n",
		},
		"tag in a mapping": {
			input: "a: !t 1\n",
			value: goYAMLDocument(t, "---\n3\n"),
			want:  "a: !t 3\n",
		},
		"anchor in a mapping": {
			input: "a: &x 1\n",
			value: goYAMLDocument(t, "---\n3\n"),
			want:  "a: &x 3\n",
		},
		"tag in a flow sequence": {
			input: "[!t 1, 2]\n",
			value: goYAMLDocument(t, "---\n3\n"),
			want:  "[!t 3, 2]\n",
		},
		"tag at the root": {
			input: "!t 1\n",
			value: goYAMLDocument(t, "---\n3\n"),
			want:  "!t 3\n",
		},
		"anchor under a tag": {
			input: "a: !!str &x 1\n",
			value: goYAMLDocument(t, "---\n3\n"),
			want:  "a: !!str &x 3\n",
		},
		"end marker": {
			input: "a: !t 1\nb: 2\n",
			value: goYAMLDocument(t, "3\n...\n"),
			want:  "a: !t 3\nb: 2\n",
		},
		"mapping under a tag": {
			input: "a: !t 1\n",
			value: goYAMLDocument(t, "---\nb: 1\nc: 2\n"),
			want:  "a: !t\n  b: 1\n  c: 2\n",
		},
		"sequence under an anchor": {
			input: "- &x 1\n- 2\n",
			value: goYAMLDocument(t, "---\n- 3\n- 4\n"),
			want:  "- &x\n  - 3\n  - 4\n- 2\n",
		},
		"literal block under a tag": {
			input: "a: !t 1\nb: 2\n",
			value: goYAMLDocument(t, "--- |\n  p\n  q\n"),
			want:  "a: !t |\n  p\n  q\nb: 2\n",
		},
		"written null under a str tag": {
			input: "a: !!str &x 1\n",
			value: goYAMLDocument(t, "--- ~\n"),
			want:  "a: !!str &x \"~\"\n",
		},
		"written null under a tag": {
			input: "a: !t 1\n",
			value: goYAMLDocument(t, "--- ~\n"),
			want:  "a: !t null\n",
		},
		"empty document under a tag": {
			input: "a: !t 1\nb: 2\n",
			value: goYAMLDocument(t, "---\n"),
			want:  "a: !t \nb: 2\n",
		},
		"empty document under a tag with an anchor": {
			input: "a: !t &x 1\nb: *x\n",
			value: goYAMLDocument(t, "---\n"),
			want:  "a: !t &x\nb: *x\n",
		},
		"empty document under a map tag": {
			input: "a: !!map {}\n",
			value: goYAMLDocument(t, "---\n"),
			want:  "a: !!map \n",
		},
		"empty document under a seq tag": {
			input: "a: !!seq []\n",
			value: goYAMLDocument(t, "---\n"),
			want:  "a: !!seq \n",
		},
		"empty document under a tag in an explicit key": {
			input: "? !t 1\n: 2\n",
			value: goYAMLDocument(t, "---\n"),
			want:  "null: 2\n",
		},
		"empty document under an anchor": {
			input: "[&x 1, 2]\n",
			value: goYAMLDocument(t, "---\n"),
			want:  "[&x null, 2]\n",
		},
		"empty document under a str tag": {
			input: "[!!str 1, 2]\n",
			value: goYAMLDocument(t, "---\n"),
			want:  "[!!str \"\", 2]\n",
		},
		"empty document under a binary tag": {
			input: "a: !!binary MQ==\n",
			value: goYAMLDocument(t, "---\n"),
			want:  "a: !!binary \"\"\n",
		},
		"empty document under a str tag with an anchor in a key": {
			input: "!!str &x 1 : 2\n",
			value: goYAMLDocument(t, "---\n"),
			want:  "!!str &x \"\": 2\n",
		},
		"empty document under a null tag with an anchor in a key": {
			input: "!!null &x 1 : 2\n",
			value: goYAMLDocument(t, "---\n"),
			want:  "!!null &x null: 2\n",
		},
		"empty document under a verbatim null tag with an anchor in a key": {
			input: "!<tag:yaml.org,2002:null> &x 1 : 2\n",
			value: goYAMLDocument(t, "---\n"),
			want:  "!<tag:yaml.org,2002:null> &x null: 2\n",
		},
		"empty document under a null tag with an anchor in a key between entries": {
			input: "a: 1\n!!null &x 1 : 2\nz: *x\n",
			value: goYAMLDocument(t, "---\n"),
			want:  "a: 1\n!!null &x null: 2\nz: *x\n",
		},
		"empty document under a null tag with an anchor in a key of a block mapping": {
			input: "!!null &x 1 :\n  a: 2\n",
			value: goYAMLDocument(t, "---\n"),
			want:  "!!null &x null:\n  a: 2\n",
		},
		"empty document under a null tag with an anchor in an explicit key": {
			input: "? !!null &x 1\n: 2\n",
			value: goYAMLDocument(t, "---\n"),
			want:  "!!null &x null: 2\n",
		},
		"empty document under a null tag in a key": {
			input: "!!null 1 : 2\n",
			value: goYAMLDocument(t, "---\n"),
			want:  "!!null null: 2\n",
		},
		"empty node under a null tag with an anchor in a key": {
			input: "!!null &x 1 : 2\n",
			value: emptyNode,
			want:  "!!null &x null: 2\n",
		},
		"empty node under a str tag with an anchor in a key": {
			input: "!!str &x 1 : 2\n",
			value: emptyNode,
			want:  "!!str &x \"\": 2\n",
		},
		"empty node under a binary tag with an anchor in a key": {
			input: "!!binary &x MQ== : 2\nz: *x\n",
			value: emptyNode,
			want:  "!!binary &x \"\": 2\nz: *x\n",
		},
		"empty node under a str tag in a key": {
			input: "!!str 1 : 2\n",
			value: emptyNode,
			want:  "!!str \"\": 2\n",
		},
		"document of comments under a tag": {
			input: "[!t 1, 2]\n",
			value: goYAMLDocument(t, "---\n# c\n"),
			want:  "[null, 2]\n",
		},
		"explicit key": {
			input: "? 1\n: 2\n",
			value: goYAMLDocument(t, "---\n3\n"),
			want:  "3: 2\n",
		},
		"explicit key in a flow mapping": {
			input: "{? 1 : 2}\n",
			value: goYAMLDocument(t, "---\n3\n"),
			want:  "{? 3: 2}\n",
		},
		"end marker in an explicit key": {
			input: "? 1\n: 2\n",
			value: goYAMLDocument(t, "3\n...\n"),
			want:  "3: 2\n",
		},
		"empty document in an explicit key": {
			input: "? 1\n: 2\n",
			value: goYAMLDocument(t, "---\n"),
			want:  "null: 2\n",
		},
		"tag in an explicit key": {
			input: "? !t 1\n: 2\n",
			value: goYAMLDocument(t, "---\n3\n"),
			want:  "!t 3: 2\n",
		},
		"literal block in an explicit key": {
			input: "? !t 1\n: 2\n",
			value: goYAMLDocument(t, "--- |-\n  p\n  q\n"),
			want:  "!t \"p\\nq\": 2\n",
		},
		"mapping in an explicit key": {
			input: "? 1\n: 2\n",
			value: goYAMLDocument(t, "---\nb: 1\nc: 2\n"),
			want:  "? \n  b: 1\n  c: 2\n: 2\n",
		},
		"mapping under a tag in an explicit key": {
			input: "? !t 1\n: 2\n",
			value: goYAMLDocument(t, "---\nb: 1\n"),
			want:  "? !t\n  b: 1\n: 2\n",
		},
		"sequence in a nested explicit key": {
			input: "x:\n  ? 1\n  : 2\n",
			value: goYAMLDocument(t, "---\n- 3\n- 4\n"),
			want:  "x:\n  ? \n    - 3\n    - 4\n  : 2\n",
		},
		"mapping without a document in an explicit key": {
			input: "? 1\n: 2\n",
			value: goYAMLBody(t, "b: 1\n"),
			want:  "? \n  b: 1\n: 2\n",
		},
		"mapping entry without a mapping in an explicit key": {
			input: "? 1\n: 2\n",
			value: ast.Document(token.New("---", "---", &token.Position{}), entry.Values[0]),
			want:  "? \n  b: 1\n: 2\n",
		},
		"tagged key": {
			input: "!t 1 : 2\n",
			value: goYAMLDocument(t, "---\n3\n"),
			want:  "!t 3: 2\n",
		},
		"sequence in a tagged key": {
			input: "!t 1 : 2\n",
			value: goYAMLDocument(t, "---\n- 3\n- 4\n"),
			want:  "? !t\n- 3\n- 4\n: 2\n",
		},
		"mapping in an anchored key": {
			input: "- a: 1\n\n  &x 1 : 2\n  z: 3\n",
			value: goYAMLDocument(t, "---\nb: 1\nc: 2\n"),
			want:  "- a: 1\n\n  ? &x\n    b: 1\n    c: 2\n  : 2\n  z: 3\n",
		},
		"sequence without a document in a tagged key": {
			input: "!t 1 : 2\n",
			value: goYAMLBody(t, "- 3\n- 4\n"),
			want:  "? !t\n- 3\n- 4\n: 2\n",
		},
		"flow mapping of two lines in a nested explicit key": {
			input: "x:\n  ? 1\n  : 2\n",
			value: flowLines,
			want:  "x:\n  ? {a: 1, b: 2}\n  : 2\n",
		},
		"flow mapping of two lines in a tagged key": {
			input: "!t 1 : 2\n",
			value: flowLines,
			want:  "? !t {a: 1, b: 2}\n: 2\n",
		},
		"block mapping without entries in a tagged key": {
			input: "!t 1 : 2\n",
			value: ast.Document(
				token.New("---", "---", &token.Position{Line: 1, Column: 1}),
				ast.Mapping(token.New("{", "{", &token.Position{Line: 1, Column: 1}), false),
			),
			want: "? !t {}\n: 2\n",
		},
		"block sequence without entries in a nested anchored key": {
			input: "x:\n  &x 1 : 2\n",
			value: ast.Sequence(token.New("[", "[", &token.Position{Line: 1, Column: 1}), false),
			want:  "x:\n  ? &x []\n  : 2\n",
		},
		"mapping under a tag in a flow mapping": {
			input: "{a: !t 1}\n",
			value: goYAMLDocument(t, "---\nb: 1\nc: 2\n"),
			want:  "{a: !t {b: 1, c: 2}}\n",
		},
		"sequence under an anchor in a flow sequence": {
			input: "[&x 1, 2]\n",
			value: goYAMLDocument(t, "---\n- 3\n- 4\n"),
			want:  "[&x [3, 4], 2]\n",
		},
		"mapping in an explicit key of a flow mapping": {
			input: "{? 1 : 2}\n",
			value: goYAMLDocument(t, "---\nb: 1\n"),
			want:  "{? {b: 1}: 2}\n",
		},
		"empty document in a tagged key of a flow mapping": {
			input: "{!t 1 : 2}\n",
			value: goYAMLDocument(t, "---\n"),
			want:  "{null: 2}\n",
		},
		"empty document under a tag with an anchor in a flow sequence": {
			input: "[!t &x 1, 2]\n",
			value: goYAMLDocument(t, "---\n"),
			want:  "[&x null, 2]\n",
		},
		"empty document in a tagged key below a blank line": {
			input: "a: 1\n\n!t 1 : 2\n",
			value: goYAMLDocument(t, "---\n"),
			want:  "a: 1\n\nnull: 2\n",
		},
		"document of an anchor in a tagged key below a blank line": {
			input: "a: 1\n\n!t 1 : 2\n",
			value: yamltest.FirstDocument(t, "--- &y\n").AST(),
			want:  "a: 1\n\n&y null: 2\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root := goYAMLBody(t, tc.input)

			var held *ast.Node

			astnode.Inspect(root, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.TagNode:
					held = &n.Value
				case *ast.AnchorNode:
					held = &n.Value
				case *ast.MappingKeyNode:
					held = &n.Value
				}

				return true
			})

			require.NotNil(t, held)

			*held = tc.value

			before := root.String()

			assert.Equal(t, tc.want, mustEncode(t, root))
			assert.Equal(t, before, root.String())
			assert.Same(t, tc.value, *held)
		})
	}
}

// TestMarshal_emptyDocumentInRefusedKeyAST checks that an encode refuses an
// empty document that a program put under the tag of a key, when a decode
// refuses an empty node under that tag. The error names the tag.
func TestMarshal_emptyDocumentInRefusedKeyAST(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		// Holds an anchor on the node that the document replaces.
		input string
		msg   string
	}{
		"int tag": {
			input: "!!int &x 1 : 2\n",
			msg:   "value does not encode: empty node under the !!int tag",
		},
		"float tag before a second entry": {
			input: "!!float &x 1 : 2\nz: *x\n",
			msg:   "value does not encode: empty node under the !!float tag",
		},
		"int tag in an explicit key": {
			input: "? !!int &x 1\n: 2\n",
			msg:   "value does not encode: empty node under the !!int tag",
		},
		"int tag in a flow mapping": {
			input: "{!!int &x 1 : 2}\n",
			msg:   "value does not encode: empty node under the !!int tag",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root := goYAMLBody(t, tc.input)

			var held *ast.AnchorNode

			astnode.Inspect(root, func(n ast.Node) bool {
				if anchor, ok := n.(*ast.AnchorNode); ok {
					held = anchor
				}

				return true
			})

			require.NotNil(t, held)

			held.Value = goYAMLDocument(t, "---\n")

			before := root.String()

			_, err := encoder.Marshal(t.Context(), root)
			require.ErrorIs(t, err, encoder.ErrEncode)
			require.EqualError(t, err, tc.msg)
			assert.Equal(t, before, root.String())
		})
	}
}

// TestMarshal_nodeWithoutPositionAST checks an encode of a node that a
// program built without a position and put in a parsed collection.
func TestMarshal_nodeWithoutPositionAST(t *testing.T) {
	t.Parallel()

	tag := ast.Tag(token.New("!t", "!t", nil))
	tag.Value = goYAMLDocument(t, "---\n")

	block, ok := goYAMLBody(t, "b: 1\n").(*ast.MappingNode)
	require.True(t, ok)

	block.Start = nil

	tcs := map[string]struct {
		// Holds a "?" or a sequence. Value replaces the node after the "?" or
		// the first entry of the sequence.
		input string
		value ast.Node
		want  string
	}{
		"flow sequence in an explicit key": {
			input: "? 1\n: 2\n",
			value: ast.Sequence(token.New("[", "[", nil), true),
			want:  "? []\n: 2\n",
		},
		"flow sequence without a token in an explicit key": {
			input: "? 1\n: 2\n",
			value: &ast.SequenceNode{BaseNode: &ast.BaseNode{}, IsFlowStyle: true},
			want:  "? []\n: 2\n",
		},
		"block mapping without a token in an explicit key": {
			input: "? 1\n: 2\n",
			value: block,
			want:  "? \n  b: 1\n: 2\n",
		},
		"tag on an empty document in a sequence": {
			input: "- 1\n- 2\n",
			value: tag,
			want:  "- !t \n- 2\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root := goYAMLBody(t, tc.input)

			switch n := root.(type) {
			case *ast.SequenceNode:
				n.Values[0] = tc.value
			case *ast.MappingNode:
				explicit, ok := n.Values[0].Key.(*ast.MappingKeyNode)
				require.True(t, ok)

				explicit.Value = tc.value

			default:
				require.Failf(t, "unexpected root", "%T", root)
			}

			assert.Equal(t, tc.want, mustEncode(t, root))
		})
	}
}

// TestMarshal_entryUnderPropertiesAST checks an encode of a mapping entry
// that a program put without a mapping under a tag or an anchor. The encode
// writes a mapping there, so the tag or the anchor does not move to the key
// of the entry. It does not change the node.
func TestMarshal_entryUnderPropertiesAST(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		// Holds a 1 under a tag or an anchor, which the entry replaces.
		input string
		// Holds a mapping whose first entry replaces the 1.
		entry string
		want  string
	}{
		"anchor in a sequence": {
			input: "- &x 1\n- *x\n",
			entry: "b: 1\n",
			want:  "- &x\n  b: 1\n- *x\n",
		},
		"tag in a sequence": {
			input: "- !t 1\n- 2\n",
			entry: "b: 1\n",
			want:  "- !t\n  b: 1\n- 2\n",
		},
		"tag at the root": {
			input: "!t 1\n",
			entry: "b: 1\n",
			want:  "!t\nb: 1\n",
		},
		"anchor under a tag at the root": {
			input: "!t &x 1\n",
			entry: "b: 1\n",
			want:  "!t &x\nb: 1\n",
		},
		"tag of a value": {
			input: "a: !t 1\nc: 2\n",
			entry: "b: 1\n",
			want:  "a: !t\n  b: 1\nc: 2\n",
		},
		"anchor in a flow sequence": {
			input: "[&x 1, *x]\n",
			entry: "b: 1\n",
			want:  "[&x {b: 1}, *x]\n",
		},
		"anchor of an explicit key": {
			input: "? &x 1\n: 2\nz: *x\n",
			entry: "b: 1\n",
			want:  "? &x\n  b: 1\n: 2\nz: *x\n",
		},
		"tag of an explicit key": {
			input: "? !t 1\n: 2\n",
			entry: "b: 1\n",
			want:  "? !t\n  b: 1\n: 2\n",
		},
		"tag of a key": {
			input: "!t 1 : 2\n",
			entry: "b: 1\n",
			want:  "? !t\n  b: 1\n: 2\n",
		},
		"anchor of a key": {
			input: "&x 1 : 2\nz: *x\n",
			entry: "b: 1\n",
			want:  "? &x\n  b: 1\n: 2\nz: *x\n",
		},
		"sequence in the entry of a tagged key": {
			input: "!t 1 : 2\n",
			entry: "b:\n- 1\n",
			want:  "? !t\n  b:\n  - 1\n: 2\n",
		},
		"empty value in the entry of a tagged key": {
			input: "!t 1 : 2\n",
			entry: "b:\n",
			want:  "? !t\n  b:\n: 2\n",
		},
		"empty value in the entry of an anchored key": {
			input: "&x 1 : 2\nz: *x\n",
			entry: "b:\n",
			want:  "? &x\n  b:\n: 2\nz: *x\n",
		},
		"literal block in the entry of a tagged key": {
			input: "!t 1 : 2\n",
			entry: "b: |\n  x\n",
			want:  "? !t\n  b: |\n    x\n: 2\n",
		},
		"folded block in the entry of a tagged key": {
			input: "!t 1 : 2\n",
			entry: "b: >-\n  x\n",
			want:  "? !t\n  b: x\n: 2\n",
		},
		"tag of a key in a flow mapping": {
			input: "{!t 1 : 2}\n",
			entry: "b: 1\n",
			want:  "{? !t {b: 1}: 2}\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root := goYAMLBody(t, tc.input)

			mapping, ok := goYAMLBody(t, tc.entry).(*ast.MappingNode)
			require.True(t, ok)

			entry := mapping.Values[0]

			var held *ast.Node

			astnode.Inspect(root, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.TagNode:
					held = &n.Value
				case *ast.AnchorNode:
					held = &n.Value
				}

				return true
			})

			require.NotNil(t, held)

			*held = entry

			before := root.String()

			assert.Equal(t, tc.want, mustEncode(t, root))
			assert.Equal(t, before, root.String())
			assert.Same(t, entry, *held)
		})
	}
}

// TestMarshal_entryAsValueAST checks an encode of a mapping entry that a
// program made the value of a key without a mapping. The encode writes a
// mapping there in the style of the entry, so the entry does not become a
// sibling of the key. It does not change the node.
func TestMarshal_entryAsValueAST(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		// Holds a mapping whose first value the entry replaces.
		input string
		// Holds a mapping whose first entry replaces the value.
		entry string
		// Reports whether the entry is in flow style.
		flow bool
		want string
	}{
		"block style": {
			input: "a: 1\nc: 2\n",
			entry: "b: 1\n",
			want:  "a:\n  b: 1\nc: 2\n",
		},
		"flow style": {
			input: "a: 1\nc: 2\n",
			entry: "b: 1\n",
			flow:  true,
			want:  "a: {b: 1}\nc: 2\n",
		},
		"empty value in flow style": {
			input: "a: 1\nc: 2\n",
			entry: "b:\n",
			flow:  true,
			want:  "a: {b: null}\nc: 2\n",
		},
		"literal block in flow style": {
			input: "a: 1\nc: 2\n",
			entry: "b: |\n  x\n",
			flow:  true,
			want:  "a: {b: \"x\\n\"}\nc: 2\n",
		},
		"sequence in flow style": {
			input: "a: 1\nc: 2\n",
			entry: "b:\n- 1\n",
			flow:  true,
			want:  "a: {b: [1]}\nc: 2\n",
		},
		"flow style below an explicit key": {
			input: "? a\n: 1\nc: 2\n",
			entry: "b: 1\n",
			flow:  true,
			want:  "a: {b: 1}\nc: 2\n",
		},
		"flow style in a mapping of a sequence": {
			input: "- a: 1\n  c: 2\n",
			entry: "b: 1\n",
			flow:  true,
			want:  "- a: {b: 1}\n  c: 2\n",
		},
		"block style in a flow mapping": {
			input: "{a: 1, c: 2}\n",
			entry: "b: 1\n",
			want:  "{a: {b: 1}, c: 2}\n",
		},
		"flow style in a flow mapping": {
			input: "{a: 1, c: 2}\n",
			entry: "b: 1\n",
			flow:  true,
			want:  "{a: {b: 1}, c: 2}\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root := goYAMLBody(t, tc.input)

			mapping, ok := goYAMLBody(t, tc.entry).(*ast.MappingNode)
			require.True(t, ok)

			entry := mapping.Values[0]
			entry.IsFlowStyle = tc.flow

			var holder *ast.MappingValueNode

			astnode.Inspect(root, func(n ast.Node) bool {
				if mv, ok := n.(*ast.MappingValueNode); ok && holder == nil {
					holder = mv
				}

				return holder == nil
			})

			require.NotNil(t, holder)

			holder.Value = entry

			before := root.String()

			assert.Equal(t, tc.want, mustEncode(t, root))
			assert.Equal(t, before, root.String())
			assert.Same(t, entry, holder.Value)
			assert.Equal(t, tc.flow, entry.IsFlowStyle)
		})
	}
}

// TestMarshal_explicitFlowEntryAST checks an encode of a mapping entry in
// flow style that has an explicit key and that a program put outside a flow
// collection. The encode writes the entry in block style there, so its value
// does not become a part of its key. It does not change the node.
func TestMarshal_explicitFlowEntryAST(t *testing.T) {
	t.Parallel()

	inSequence := func(input string) func(*testing.T, *ast.MappingValueNode) ast.Node {
		return func(t *testing.T, entry *ast.MappingValueNode) ast.Node {
			t.Helper()

			seq, ok := goYAMLBody(t, input).(*ast.SequenceNode)
			require.True(t, ok)

			seq.Values[0] = entry

			return seq
		}
	}

	inMapping := func(input string, index int) func(*testing.T, *ast.MappingValueNode) ast.Node {
		return func(t *testing.T, entry *ast.MappingValueNode) ast.Node {
			t.Helper()

			mapping, ok := goYAMLBody(t, input).(*ast.MappingNode)
			require.True(t, ok)

			mapping.Values[index] = entry

			return mapping
		}
	}

	root := func(_ *testing.T, entry *ast.MappingValueNode) ast.Node { return entry }

	tcs := map[string]struct {
		// Holds a mapping whose first entry place takes.
		entry string
		// Returns the node to encode, which holds the entry.
		place func(t *testing.T, entry *ast.MappingValueNode) ast.Node
		want  string
	}{
		"root": {
			entry: "? b\n: 1\n",
			place: root,
			want:  "b: 1\n",
		},
		"body of a document": {
			entry: "? b\n: 1\n",
			place: func(t *testing.T, entry *ast.MappingValueNode) ast.Node {
				t.Helper()

				doc := goYAMLDocument(t, "a\n")
				doc.Body = entry

				return doc
			},
			want: "b: 1\n",
		},
		"block sequence": {
			entry: "? b\n: 1\n",
			place: inSequence("- 1\n- 2\n"),
			want:  "- b: 1\n- 2\n",
		},
		"first entry of a block mapping": {
			entry: "? b\n: 1\n",
			place: inMapping("k: 1\nz: 2\n", 0),
			want:  "b: 1\nz: 2\n",
		},
		"last entry of a block mapping": {
			entry: "? b\n: 1\n",
			place: inMapping("k: 1\nz: 2\n", 1),
			want:  "k: 1\nb: 1\n",
		},
		"explicit key": {
			entry: "? b\n: 1\n",
			place: func(t *testing.T, entry *ast.MappingValueNode) ast.Node {
				t.Helper()

				mapping, ok := goYAMLBody(t, "? a\n: 2\n").(*ast.MappingNode)
				require.True(t, ok)

				key, ok := mapping.Values[0].Key.(*ast.MappingKeyNode)
				require.True(t, ok)

				key.Value = entry

				return mapping
			},
			want: "? \n  b: 1\n: 2\n",
		},
		"collection as the key": {
			entry: "? [b, c]\n: 1\n",
			place: inSequence("- 1\n- 2\n"),
			want:  "- ? [b, c]\n  : 1\n- 2\n",
		},
		"empty value": {
			entry: "? b\n",
			place: inSequence("- 1\n- 2\n"),
			want:  "- b:\n- 2\n",
		},
		"literal block as the value": {
			entry: "? b\n: |\n  x\n",
			place: inSequence("- 1\n- 2\n"),
			want:  "- b: |\n    x\n- 2\n",
		},
		"flow mapping as the value": {
			entry: "? b\n: {c: 1}\n",
			place: inMapping("k: 1\nz: 2\n", 0),
			want:  "b: {c: 1}\nz: 2\n",
		},
		"flow sequence": {
			entry: "? b\n: 1\n",
			place: inSequence("[1, 2]\n"),
			want:  "[{? b: 1}, 2]\n",
		},
		"flow mapping": {
			entry: "? b\n: 1\n",
			place: inMapping("{k: 1, z: 2}\n", 0),
			want:  "{? b: 1, z: 2}\n",
		},
		"key without a question mark": {
			entry: "b:\n- 1\n",
			place: inSequence("- 1\n- 2\n"),
			want:  "- b: [1]\n- 2\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			mapping, ok := yamltest.FirstDocument(t, tc.entry).AST().(*ast.MappingNode)
			require.True(t, ok)

			entry := mapping.Values[0]
			entry.IsFlowStyle = true

			node := tc.place(t, entry)
			before := node.String()

			assert.Equal(t, tc.want, mustEncode(t, node))
			assert.Equal(t, before, node.String())
			assert.True(t, entry.IsFlowStyle)
		})
	}
}

// TestMarshal_emptyDocumentValueAST checks an encode of a document without
// a value that a program made the value of a key. The go-yaml printer panics
// on a key with an empty document, so the test does not print the node.
func TestMarshal_emptyDocumentValueAST(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		value *ast.DocumentNode
		want  string
	}{
		"start marker": {
			input: "a: 1\nb: 2\n",
			value: goYAMLDocument(t, "---\n"),
			want:  "a: null\nb: 2\n",
		},
		"start marker in a flow mapping": {
			input: "{a: 1, b: 2}\n",
			value: goYAMLDocument(t, "---\n"),
			want:  "{a: null, b: 2}\n",
		},
		"comments in a flow mapping": {
			input: "{a: 1, b: 2}\n",
			value: goYAMLDocument(t, "# c\n"),
			want:  "{a: null, b: 2}\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root := goYAMLBody(t, tc.input)

			mapping, ok := root.(*ast.MappingNode)
			require.True(t, ok)

			mapping.Values[0].Value = tc.value

			assert.Equal(t, tc.want, mustEncode(t, root))
			assert.Same(t, tc.value, mapping.Values[0].Value)
		})
	}
}

// TestMarshal_blockKeyAST checks an encode of a literal or folded block that
// a program made a key. The encode writes the key as a string and does not
// change the node.
func TestMarshal_blockKeyAST(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// Holds the value that replaces the first key of the innermost
		// mapping of input.
		key  string
		want string
	}{
		"literal block": {
			input: "b: 1\n",
			key:   "|-\n  x\n  y\n",
			want:  "\"x\\ny\": 1\n",
		},
		"in a nested mapping": {
			input: "k:\n   b: 1\n   c: 2\n",
			key:   "|-\n  x\n  y\n",
			want:  "k:\n   \"x\\ny\": 1\n   c: 2\n",
		},
		"in a sequence": {
			input: "- b: 1\n",
			key:   "|-\n  x\n  y\n",
			want:  "- \"x\\ny\": 1\n",
		},
		"in a flow mapping": {
			input: "{b: 1, c: 2}\n",
			key:   "|-\n  x\n  y\n",
			want:  "{\"x\\ny\": 1, c: 2}\n",
		},
		"comma in a flow mapping": {
			input: "{b: 1}\n",
			key:   "|-\n  a, b\n",
			want:  "{\"a, b\": 1}\n",
		},
		"above a block sequence": {
			input: "b:\n  - 1\n",
			key:   "|-\n  x\n  y\n",
			want:  "\"x\\ny\":\n  - 1\n",
		},
		"line breaks at the end": {
			input: "b: 1\n",
			key:   "|+\n  x\n  y\n\n",
			want:  "\"x\\ny\\n\\n\": 1\n",
		},
		"folded block": {
			input: "b: 1\n",
			key:   ">\n  x\n  y\n",
			want:  "\"x y\\n\": 1\n",
		},
		"without a line break": {
			input: "b: 1\n",
			key:   "|-\n  x\n",
			want:  "x: 1\n",
		},
		"without a line break that needs quotes": {
			input: "b: 1\n",
			key:   "|-\n  a: b\n",
			want:  "\"a: b\": 1\n",
		},
		"comment": {
			input: "b: 1\n",
			key:   "|- # c\n  x\n  y\n",
			want:  "\"x\\ny\": 1\n",
		},
		"anchor": {
			input: "b: 1\n",
			key:   "&x |-\n  x\n  y\n",
			want:  "&x \"x\\ny\": 1\n",
		},
		"tag": {
			input: "b: 1\n",
			key:   "!!binary |\n  aGk=\n",
			want:  "!!binary \"aGk=\\n\": 1\n",
		},
		"number text": {
			input: "b: 1\n",
			key:   "|-\n  1e3\n",
			want:  "\"1e3\": 1\n",
		},
		"tagged number text": {
			input: "b: 1\n",
			key:   "!!float |-\n  1e3\n",
			want:  "!!float 1e3: 1\n",
		},
		"tagged number text of an explicit key": {
			input: "? b\n: 1\n",
			key:   "!!float |-\n  1e3\n",
			want:  "!!float 1e3: 1\n",
		},
		"explicit key": {
			input: "? b\n: 1\n",
			key:   "|-\n  x\n  y\n",
			want:  "\"x\\ny\": 1\n",
		},
		"space at the end": {
			input: "b: 1\n",
			key:   "|-\n  x\n  y \n",
			want:  "\"x\\ny \": 1\n",
		},
		"space at the end in a flow mapping": {
			input: "{? b : 1}\n",
			key:   ">-\n  x \n",
			want:  "{? \"x \": 1}\n",
		},
		"space at the end of an explicit key": {
			input: "? b\n: 1\n",
			key:   "|-\n  x \n",
			want:  "\"x \": 1\n",
		},
		"line of spaces at the end": {
			input: "b: 1\n",
			key:   "|-\n  x\n   \n",
			want:  "\"x\\n \": 1\n",
		},
		"line of spaces at the end of an explicit key": {
			input: "? b\n: 1\n",
			key:   ">-\n  x\n   \n",
			want:  "\"x\\n \": 1\n",
		},
		"line of spaces at the end in a flow mapping": {
			input: "{b: 1}\n",
			key:   "|-\n  x\n   \n",
			want:  "{\"x\\n \": 1}\n",
		},
		"explicit key right of its text": {
			input: "k:\n   ? b\n   : 1\n   c: 2\n",
			key:   "|-\n  #a\n",
			want:  "k:\n   \"#a\": 1\n   c: 2\n",
		},
		"explicit key in a flow mapping": {
			input: "{? b : 1}\n",
			key:   "|-\n  x\n  y\n",
			want:  "{? \"x\\ny\": 1}\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root := goYAMLBody(t, tc.input)
			node := root

			if seq, ok := node.(*ast.SequenceNode); ok {
				node = seq.Values[0]
			}

			mapping, ok := node.(*ast.MappingNode)
			require.True(t, ok)

			if inner, ok := mapping.Values[0].Value.(*ast.MappingNode); ok {
				mapping = inner
			}

			key, ok := firstValue(t, "z: "+tc.key).(ast.MapKeyNode)
			require.True(t, ok)

			if explicit, ok := mapping.Values[0].Key.(*ast.MappingKeyNode); ok {
				explicit.Value = key
			} else {
				mapping.Values[0].Key = key
			}

			before := root.String()

			assert.Equal(t, tc.want, mustEncode(t, root))
			assert.Equal(t, before, root.String())
		})
	}
}

// TestMarshal_blockKeySpaceLineAST checks an encode of a block key that
// niceyaml parsed and whose last line holds only spaces. The value of the
// node already holds the spaces of that line right of the indentation.
func TestMarshal_blockKeySpaceLineAST(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  string
	}{
		"block mapping": {
			input: "b: 1\n",
			want:  "\"x\\n \": 1\n",
		},
		"flow mapping": {
			input: "{b: 1}\n",
			want:  "{\"x\\n \": 1}\n",
		},
		"explicit key": {
			input: "? b\n: 1\n",
			want:  "\"x\\n \": 1\n",
		},
		"explicit key in a flow mapping": {
			input: "{? b : 1}\n",
			want:  "{? \"x\\n \": 1}\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source, ok := yamltest.FirstDocument(t, "z: |-\n  x\n   \n").AST().(*ast.MappingNode)
			require.True(t, ok)

			key, ok := source.Values[0].Value.(ast.MapKeyNode)
			require.True(t, ok)

			mapping, ok := goYAMLBody(t, tc.input).(*ast.MappingNode)
			require.True(t, ok)

			if explicit, ok := mapping.Values[0].Key.(*ast.MappingKeyNode); ok {
				explicit.Value = key
			} else {
				mapping.Values[0].Key = key
			}

			assert.Equal(t, tc.want, mustEncode(t, mapping))
		})
	}
}

// TestMarshal_blockKeyWithoutPositionAST checks an encode of an explicit key
// that holds a literal block whose tokens do not have a position. In a
// mapping, only the "?" of such a key needs one.
func TestMarshal_blockKeyWithoutPositionAST(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		text  string
		want  string
	}{
		"block mapping": {
			input: "? b\n: 1\n",
			text:  "x\ny",
			want:  "\"x\\ny\": 1\n",
		},
		"without a line break": {
			input: "? b\n: 1\n",
			text:  "x",
			want:  "x: 1\n",
		},
		"nested mapping": {
			input: "k:\n  ? b\n  : 1\n  c: 2\n",
			text:  "x\ny",
			want:  "k:\n  \"x\\ny\": 1\n  c: 2\n",
		},
		"flow mapping": {
			input: "{? b : 1}\n",
			text:  "x\ny",
			want:  "{? \"x\\ny\": 1}\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root := goYAMLBody(t, tc.input)

			mapping, ok := root.(*ast.MappingNode)
			require.True(t, ok)

			if inner, ok := mapping.Values[0].Value.(*ast.MappingNode); ok {
				mapping = inner
			}

			explicit, ok := mapping.Values[0].Key.(*ast.MappingKeyNode)
			require.True(t, ok)

			origin := "  " + strings.ReplaceAll(tc.text, "\n", "\n  ")
			key := ast.Literal(token.New("|-", "|-", nil))
			key.Value = ast.String(token.New(tc.text, origin, nil))
			explicit.Value = key

			assert.Equal(t, tc.want, mustEncode(t, root))
		})
	}
}

// TestMarshal_loneBlockKeyWithoutPositionAST checks an encode of an explicit
// key without a mapping whose tokens do not have a position. The key holds a
// literal block.
func TestMarshal_loneBlockKeyWithoutPositionAST(t *testing.T) {
	t.Parallel()

	block := ast.Literal(token.New("|-", "|-", nil))
	block.Value = ast.String(token.New("x\ny", "  x\n  y", nil))

	key := ast.MappingKey(token.New("?", "?", nil))
	key.Value = block

	assert.Equal(t, "\"x\\ny\":\n", mustEncode(t, key))
}

// TestMarshal_explicitBlockKeyWithFlowAST checks an encode of a literal
// block as an explicit key of a block mapping that [encoder.WithFlow] puts
// in a flow collection.
func TestMarshal_explicitBlockKeyWithFlowAST(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  string
	}{
		"text": {
			input: "? |-\n  x\n: 1\n",
			want:  "{q: {? \"x\": 1}}\n",
		},
		"tagged number text": {
			input: "? !!float |-\n  1e3\n: 1\n",
			want:  "{q: {? !!float \"1e3\": 1}}\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			value := map[string]any{"q": goYAMLBody(t, tc.input)}
			assert.Equal(t, tc.want, mustEncode(t, value, encoder.WithFlow(true)))
		})
	}
}

// TestMarshal_blockInFlowAST checks an encode of a node of a block
// collection that a program put in a flow collection. The encode writes a
// block scalar as a string in double quotes and a block collection in flow
// style. It does not change the node.
func TestMarshal_blockInFlowAST(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// Holds the YAML whose first value replaces each string "X" of
		// input.
		block string
		want  string
	}{
		"flow mapping": {
			input: "{a: X, b: 1}\n",
			block: "x: |-\n  p\n  q\n",
			want:  "{a: \"p\\nq\", b: 1}\n",
		},
		"one line": {
			input: "{a: X}\n",
			block: "x: |-\n  p\n",
			want:  "{a: \"p\"}\n",
		},
		"flow indicators": {
			input: "{a: X}\n",
			block: "x: |-\n  p, b: [q}\n",
			want:  "{a: \"p, b: [q}\"}\n",
		},
		"folded block": {
			input: "{a: X}\n",
			block: "x: >\n  p\n  q\n",
			want:  "{a: \"p q\\n\"}\n",
		},
		"line breaks at the end": {
			input: "{a: X, b: 1}\n",
			block: "x: |+\n  p\n\n",
			want:  "{a: \"p\\n\\n\", b: 1}\n",
		},
		"space that the go-yaml parser drops": {
			input: "{a: X}\n",
			block: "x: |-\n  p \n",
			want:  "{a: \"p \"}\n",
		},
		"empty block": {
			input: "{a: X}\n",
			block: "x: |-\ny: 1\n",
			want:  "{a: \"\"}\n",
		},
		"comment": {
			input: "{a: X, b: 1}\n",
			block: "x: |- # c\n  p\n  q\n",
			want:  "{a: \"p\\nq\", b: 1}\n",
		},
		"tag and anchor": {
			input: "{a: X, b: *n}\n",
			block: "x: !!str &n |-\n  p\n  q\n",
			want:  "{a: !!str &n \"p\\nq\", b: *n}\n",
		},
		"flow sequence": {
			input: "[X, 1]\n",
			block: "x: |-\n  p\n  q\n",
			want:  "[\"p\\nq\", 1]\n",
		},
		"nested flow collections in a block mapping": {
			input: "k:\n  - {a: [X]}\nz: 1\n",
			block: "x: |-\n  p\n  q\n",
			want:  "k:\n  - {a: [\"p\\nq\"]}\nz: 1\n",
		},
		"value of an explicit key": {
			input: "{? a : X}\n",
			block: "x: |-\n  p\n  q\n",
			want:  "{? a: \"p\\nq\"}\n",
		},
		"flow sequence as an explicit key": {
			input: "? [X]\n: 1\n",
			block: "x: |-\n  p\n  q\n",
			want:  "? [\"p\\nq\"]\n: 1\n",
		},
		"block mapping": {
			input: "{a: X}\n",
			block: "x:\n  b: 1\n",
			want:  "{a: {b: 1}}\n",
		},
		"block sequence": {
			input: "{a: X}\n",
			block: "x:\n  - 1\n  - 2\n",
			want:  "{a: [1, 2]}\n",
		},
		"tagged block sequence": {
			input: "{a: X}\n",
			block: "x: !t\n  - 1\n  - 2\n",
			want:  "{a: !t [1, 2]}\n",
		},
		"anchored block mapping": {
			input: "{a: X, b: *n}\n",
			block: "x: &n\n  b: 1\n",
			want:  "{a: &n {b: 1}, b: *n}\n",
		},
		"block collections in a flow sequence": {
			input: "[X, 1]\n",
			block: "x:\n  b: 1\n  c:\n    - 2\n    - d: 3\n      e: 4\n",
			want:  "[{b: 1, c: [2, {d: 3, e: 4}]}, 1]\n",
		},
		"block mapping in nested flow collections of a block mapping": {
			input: "k:\n  - {a: [X]}\nz: 1\n",
			block: "x:\n  b: 1\n  c: 2\n",
			want:  "k:\n  - {a: [{b: 1, c: 2}]}\nz: 1\n",
		},
		"block sequence in an explicit key": {
			input: "? [X]\n: 1\n",
			block: "x:\n  - 1\n  - 2\n",
			want:  "? [[1, 2]]\n: 1\n",
		},
		"empty collections in a block mapping": {
			input: "{a: X}\n",
			block: "x:\n  b: &n {}\n  c: []\n",
			want:  "{a: {b: &n {}, c: []}}\n",
		},
		"flow collection on the line below its key": {
			input: "{a: X}\n",
			block: "x:\n  b:\n    [1, 2]\n",
			want:  "{a: {b: [1, 2]}}\n",
		},
		"comments and blank lines in a block mapping": {
			input: "k:\n  j: {a: X}\n",
			block: "x:\n  # h\n  b: 1 # l\n\n  # h\n  c: 2\n\n  d: 3\n  # f\n",
			want:  "k:\n  j: {a: {b: 1, c: 2, d: 3}}\n",
		},
		"blank line in a block mapping in an explicit key": {
			input: "k:\n    ? [X]\n    : 1\n",
			block: "x:\n  b: 1\n\n  c: 2\n",
			want:  "k:\n    ? [{b: 1, c: 2}]\n    : 1\n",
		},
		"head comment in a block mapping in an explicit key": {
			input: "k:\n    ? [X]\n    : 1\n",
			block: "x:\n  b: 1\n  # h\n  c: 2\n",
			want:  "k:\n    ? [{b: 1, c: 2}]\n    : 1\n",
		},
		"flow collection on the line below its key in an explicit key": {
			input: "k:\n    ? [X]\n    : 1\n",
			block: "x:\n  b:\n    [1, 2]\n",
			want:  "k:\n    ? [{b: [1, 2]}]\n    : 1\n",
		},
		"explicit key in a block mapping": {
			input: "{a: X}\n",
			block: "x:\n  z: 0\n  ? b\n  : 1\n",
			want:  "{a: {z: 0, ? b: 1}}\n",
		},
		"block scalar in a block mapping": {
			input: "{a: X}\n",
			block: "x:\n  b: |\n    p\n    q\n  c: 1\n",
			want:  "{a: {b: \"p\\nq\\n\", c: 1}}\n",
		},
		"plain strings with flow indicators": {
			input: "{a: X}\n",
			block: "x:\n  b: p, q\n  c[0]: r]\n",
			want:  "{a: {b: \"p, q\", \"c[0]\": \"r]\"}}\n",
		},
		"plain string outside a block collection": {
			input: "{a: X}\n",
			block: "x: p, q\n",
			want:  "{a: \"p, q\"}\n",
		},
		"plain key with a colon": {
			input: "{a: X}\n",
			block: "x:\n  b:c: 1\n",
			want:  "{a: {\"b:c\": 1}}\n",
		},
		"empty nodes": {
			input: "{a: X}\n",
			block: "x:\n  -\n  - b:\n    c: &n\n    d: 1\n  -\n",
			want:  "{a: [null, {b: null, c: &n null, d: 1}, null]}\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root := yamltest.FirstDocument(t, tc.input).AST()
			block := firstValue(t, tc.block)

			for _, n := range ast.Filter(ast.MappingValueType, root) {
				mv, ok := n.(*ast.MappingValueNode)
				require.True(t, ok)

				if mv.Value.String() == "X" {
					mv.Value = block
				}
			}

			for _, n := range ast.Filter(ast.SequenceType, root) {
				seq, ok := n.(*ast.SequenceNode)
				require.True(t, ok)

				for i, v := range seq.Values {
					if v.String() == "X" {
						seq.Values[i] = block
					}
				}
			}

			before := root.String()

			assert.Equal(t, tc.want, mustEncode(t, root))
			assert.Equal(t, before, root.String())
		})
	}
}

// firstValue returns the value of the first entry of the mapping that
// [goYAMLBody] reads from in.
func firstValue(t *testing.T, in string) ast.Node {
	t.Helper()

	mapping, ok := goYAMLBody(t, in).(*ast.MappingNode)
	require.True(t, ok)
	require.NotEmpty(t, mapping.Values)

	return mapping.Values[0].Value
}

// TestMarshal_entryFromAnotherColumnAST checks an encode of a block mapping
// that holds an entry from another column than its first entry, as after a
// program appends an entry of another document. The encode writes every
// entry at the column of the first entry and does not change the node.
func TestMarshal_entryFromAnotherColumnAST(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		// Holds the mapping that takes the added entries as its innermost
		// mapping.
		input string
		// Holds a mapping with the added entries. When it holds the key m,
		// the entries of the mapping below m are the added entries.
		added string
		want  string
	}{
		"left of a mapping in a sequence": {
			input: "- a: 1\n  c: 3\n",
			added: "bcd: 2\n",
			want:  "- a: 1\n  c: 3\n  bcd: 2\n",
		},
		"left of a single entry in a sequence": {
			input: "- bcd: 2\n",
			added: "a: 1\n",
			want:  "- bcd: 2\n  a: 1\n",
		},
		"left of a tagged mapping in a sequence": {
			input: "- !t\n  a: 1\n",
			added: "bcd: 2\n",
			want:  "- !t\n  a: 1\n  bcd: 2\n",
		},
		"left of a nested mapping": {
			input: "k:\n  a: 1\n",
			added: "b: 2\n",
			want:  "k:\n  a: 1\n  b: 2\n",
		},
		"with a mapping": {
			input: "k:\n  a: 1\n",
			added: "b:\n  x: 1\n  y: 2\n",
			want:  "k:\n  a: 1\n  b:\n    x: 1\n    y: 2\n",
		},
		"with a block scalar": {
			input: "k:\n  a: 1\n",
			added: "b: |\n  x\n",
			want:  "k:\n  a: 1\n  b: |\n    x\n",
		},
		"with an empty line in a block scalar": {
			input: "k:\n  a: 1\n",
			added: "b: |+\n  x\n\n    y\n\n",
			want:  "k:\n  a: 1\n  b: |+\n    x\n    \n      y\n\n",
		},
		"right of a nested mapping without a value": {
			input: "k:\n  a:\n",
			added: "m:\n    b: 2\n",
			want:  "k:\n  a:\n  b: 2\n",
		},
		"right of a mapping": {
			input: "a: 1\n",
			added: "m:\n    b: 2\n",
			want:  "a: 1\nb: 2\n",
		},
		"right of a mapping with a mapping": {
			input: "a: 1\n",
			added: "m:\n    b:\n      x: 1\n",
			want:  "a: 1\nb:\n  x: 1\n",
		},
		"right of a mapping with an empty line in a block scalar": {
			input: "a: 1\n",
			added: "m:\n    b: |\n      x\n\n        y\n",
			want:  "a: 1\nb: |\n  x\n  \n    y\n",
		},
		"with an explicit mapping key": {
			input: "k:\n  a: 1\n",
			added: "? x: 1\n  y: 2\n: 2\n",
			want:  "k:\n  a: 1\n  ? \n    x: 1\n    y: 2\n  : 2\n",
		},
		"right of a mapping with an explicit mapping key": {
			input: "a: 1\n",
			added: "m:\n    ? x: 1\n      y: 2\n    : 2\n",
			want:  "a: 1\n? \n  x: 1\n  y: 2\n: 2\n",
		},
		"with a flow mapping below its key": {
			input: "k:\n  a: 1\n",
			added: "bcd:\n  {x: 1}\n",
			want:  "k:\n  a: 1\n  bcd: {x: 1}\n",
		},
		"with a flow mapping of two lines": {
			input: "- - a: 1\n  - 2\n",
			added: "bcd: {x: 1, # h\n  y: 2}\n",
			want:  "- - a: 1\n    bcd: {x: 1, y: 2}\n  - 2\n",
		},
		"with a flow mapping of two lines as an explicit key": {
			input: "- - a: 1\n  - 2\n",
			added: "? {x: 1, # h\n  y: 2}\n: 2\n",
			want:  "- - a: 1\n    ? {x: 1, y: 2}\n    : 2\n  - 2\n",
		},
		"of a flow mapping": {
			input: "k:\n  a: 1\n",
			added: "{b: 1, bcd: 2}\n",
			want:  "k:\n  a: 1\n  b: 1\n  bcd: 2\n",
		},
		"of a flow mapping of two lines": {
			input: "- a: 1\n",
			added: "{ b: 1,\nbcd: 2 }\n",
			want:  "- a: 1\n  b: 1\n  bcd: 2\n",
		},
		"with comments": {
			input: "- a: 1\n",
			added: "# h\nb: # c\n  - 1 # d\n# f\n",
			want:  "- a: 1\n  b:\n    - 1\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root := yamltest.FirstDocument(t, tc.input).AST()

			var mapping *ast.MappingNode

			astnode.Inspect(root, func(n ast.Node) bool {
				if m, ok := n.(*ast.MappingNode); ok {
					mapping = m
				}

				return true
			})
			require.NotNil(t, mapping)

			added, ok := yamltest.FirstDocument(t, tc.added).AST().(*ast.MappingNode)
			require.True(t, ok)

			if added.Values[0].Key.String() == "m" {
				added, ok = added.Values[0].Value.(*ast.MappingNode)
				require.True(t, ok)
			}

			mapping.Values = append(mapping.Values, added.Values...)
			before := root.String()

			assert.Equal(t, tc.want, mustEncode(t, root))
			assert.Equal(t, before, root.String())
		})
	}
}

func TestMarshal_aliasKeyAST(t *testing.T) {
	t.Parallel()

	node := yamltest.FirstDocument(t, "x: &a k\n*a : c\ny:\n  - {*a : d}\n").AST()
	before := node.String()

	got, err := encoder.Marshal(t.Context(), map[string]any{"k": node})
	require.NoError(t, err)
	assert.Equal(t, stringtest.LinesLF("k:", "  x: &a k", "  *a : c", "  y:", "    - {*a : d}"), string(got))
	assert.Equal(t, before, node.String(), "Marshal leaves the AST of the value as it is")
}

// TestMarshal_misreadAliasKeyAST checks an encode of an alias key below a
// literal or folded block of only blank lines. The go-yaml parser reads such a
// key as a plain string. The output holds the alias, and the encode does not
// change the node.
func TestMarshal_misreadAliasKeyAST(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  string
		err   error
	}{
		"literal": {
			input: "r: &x 1\nb: |\n\n*x : 1\n",
			want:  "r: &x 1\nb: \"\"\n*x : 1\n",
		},
		"folded": {
			input: "r: &x 1\nb: >\n\n*x : 1\n",
			want:  "r: &x 1\nb: \"\"\n*x : 1\n",
		},
		"CRLF line breaks": {
			input: "r: &x 1\r\nb: |\r\n\r\n*x : 1\r\n",
			want:  "r: &x 1\nb: \"\"\n*x : 1\n",
		},
		"line of spaces": {
			input: "r: &x 1\nb: |1-\n    \n*x : 1\n",
			want:  "r: &x 1\nb: \"   \"\n*x : 1\n",
		},
		"tab before the colon": {
			input: "r: &x 1\nb: |\n\n*x\t: 1\n",
			want:  "r: &x 1\nb: \"\"\n*x : 1\n",
		},
		"colon in the name": {
			input: "r: &x:y 1\nb: |\n\n*x:y : 1\n",
			want:  "r: &x:y 1\nb: \"\"\n*x:y : 1\n",
		},
		"sequence as the value": {
			input: "r: &x 1\nb: |\n\n*x :\n  - 1\n",
			want:  "r: &x 1\nb: \"\"\n*x :\n  - 1\n",
		},
		"comment after the colon": {
			input: "r: &x 1\nb: |\n\n*x : # c\n  - 1\n",
			want:  "r: &x 1\nb: \"\"\n*x :\n  - 1\n",
		},
		"mapping in a sequence": {
			input: "- &x 1\n- b: |\n\n  *x : 1\n",
			want:  "- &x 1\n- b: \"\"\n  *x : 1\n",
		},
		"plain key that ends in an alias": {
			input: "b: |\n\na *x: 1\n",
			want:  "b: \"\"\na *x: 1\n",
		},
		"without a space before the colon": {
			input: "r: &x 1\nb: |\n\n*x: 1\n",
			err:   encoder.ErrEncode,
		},
		"text after the alias": {
			input: "r: &x 1\nb: |\n\n*x y : 1\n",
			err:   encoder.ErrEncode,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			node := goYAMLBody(t, tc.input)
			before := node.String()

			got, err := encoder.Marshal(t.Context(), node)
			assert.Equal(t, before, node.String())

			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				assert.Empty(t, got)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))

			want, err := yamltest.FirstDocument(t, tc.input).Decode[any](t.Context())
			require.NoError(t, err)

			read, err := yamltest.FirstDocument(t, string(got)).Decode[any](t.Context())
			require.NoError(t, err)
			assert.Equal(t, want, read)
		})
	}
}

// TestMarshal_aliasTextKeyAST checks that the encode refuses a key that a
// program changed to the text of an alias. As an alias, the key reads back as
// the value of the anchor.
func TestMarshal_aliasTextKeyAST(t *testing.T) {
	t.Parallel()

	tcs := map[string]func(t *testing.T, entry *ast.MappingValueNode){
		"built key": func(_ *testing.T, entry *ast.MappingValueNode) {
			entry.Key = ast.String(token.New("*x", "*x", entry.Key.GetToken().Position))
		},
		"another text for the key": func(t *testing.T, entry *ast.MappingValueNode) {
			t.Helper()

			key, ok := entry.Key.(*ast.StringNode)
			require.True(t, ok)

			key.Value = "*x"
		},
	}

	for name, change := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			mapping, ok := goYAMLBody(t, "r: &x 1\nb: |\n\nc : 2\n").(*ast.MappingNode)
			require.True(t, ok)

			change(t, mapping.Values[2])

			got, err := encoder.Marshal(t.Context(), mapping)
			require.ErrorIs(t, err, encoder.ErrEncode)
			assert.Empty(t, got)
		})
	}
}

func TestMarshal_keyCommentAST(t *testing.T) {
	t.Parallel()

	node := yamltest.FirstDocument(t, "a: # d\n  b\nc: # e\n  - f\n").AST()
	before := node.String()

	got, err := encoder.Marshal(t.Context(), map[string]any{"k": node})
	require.NoError(t, err)
	assert.Equal(t, stringtest.LinesLF("k:", "  a: b", "  c:", "    - f"), string(got))
	assert.Equal(t, before, node.String(), "Marshal leaves the AST of the value as it is")
}

func TestMarshal_flowCommentAST(t *testing.T) {
	t.Parallel()

	node := yamltest.FirstDocument(t, "# h\n'it''s': # c\n  a: [&x 1 # d\n    , *x # e\n    ]\n  # f\n").AST()
	before := node.String()

	got, err := encoder.Marshal(t.Context(), node)
	require.NoError(t, err)
	assert.Equal(t, stringtest.LinesLF("'it''s':", "  a: [&x 1, *x]"), string(got))
	assert.Equal(t, before, node.String(), "Marshal leaves the AST of the value as it is")
}

// A program can build a node without a BaseNode, such as the tag here. The
// node in it can hold a comment of a document.
func TestMarshal_commentBelowBareTagAST(t *testing.T) {
	t.Parallel()

	seq, ok := yamltest.FirstDocument(t, "[!t a # c\n  , 1]\n").AST().(*ast.SequenceNode)
	require.True(t, ok)

	tag, ok := seq.Values[0].(*ast.TagNode)
	require.True(t, ok)

	seq.Values[0] = &ast.TagNode{Start: tag.Start, Value: tag.Value}

	got, err := encoder.Marshal(t.Context(), seq)
	require.NoError(t, err)
	assert.Equal(t, stringtest.LinesLF("[!t a, 1]"), string(got))
}

// The printer writes the string without quotes, as in "k: b: c", which a
// decode refuses.
func TestMarshal_unquotedTextAST(t *testing.T) {
	t.Parallel()

	m, ok := yamltest.FirstDocument(t, "k: b\n").AST().(*ast.MappingNode)
	require.True(t, ok)

	str, ok := m.Values[0].Value.(*ast.StringNode)
	require.True(t, ok)

	str.Value = "b: c"

	got, err := encoder.Marshal(t.Context(), m)
	require.ErrorIs(t, err, encoder.ErrEncode)
	assert.Nil(t, got)
}

func TestMarshal_blankLineBelowHeadCommentAST(t *testing.T) {
	t.Parallel()

	doc := yamltest.FirstDocument(t, "# h\n\na: 1\n")

	comments, err := doc.YAMLComments(t.Context())
	require.NoError(t, err)

	got, err := encoder.Marshal(t.Context(), doc.AST(), encoder.WithYAMLComments(comments))
	require.NoError(t, err)
	assert.Equal(t, stringtest.LinesLF("# h", "", "a: 1"), string(got))
}

// A program can put a comment on a mapping whose first entry has a comment
// of its own below a blank line.
func TestMarshal_commentAboveCommentedEntryAST(t *testing.T) {
	t.Parallel()

	root := yamltest.FirstDocument(t, "- k:\n    z: 1\n\n    # h\n    a: 1\n").AST()

	seq, ok := root.(*ast.SequenceNode)
	require.True(t, ok)

	item, ok := seq.Values[0].(*ast.MappingNode)
	require.True(t, ok)

	m, ok := item.Values[0].Value.(*ast.MappingNode)
	require.True(t, ok)

	m.Values = m.Values[1:]
	require.NotNil(t, m.Values[0].GetComment())
	require.NoError(t, m.SetComment(ast.CommentGroup([]*token.Token{token.New(" c", " c", nil)})))

	before := m.String()

	got, err := encoder.Marshal(t.Context(), root)
	require.NoError(t, err)
	assert.Equal(t, stringtest.LinesLF("- k:", "    a: 1"), string(got))
	assert.Equal(t, before, m.String(), "Marshal leaves the AST of the value as it is")
}

func TestMarshal_quotedKeyComments(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
	}{
		"quote at the end above a sequence": {
			input: "'a''': # c\n  - 1\n",
		},
		"quote in the middle above a sequence": {
			input: "'it''s': # c\n  - 1\n",
		},
		"two comment lines above a sequence": {
			input: "'it''s': # c\n  # d\n  - 1\n",
		},
		"question mark below a collection key": {
			input: "? \n  - 1\n:\n  - 2\n\"?\": # c\n  - 3 # d\n",
		},
		"question mark above a collection key": {
			input: "\"?\": # c\n  - 3 # d\n? \n  - 1\n:\n  - 2\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)

			comments, err := doc.YAMLComments(t.Context())
			require.NoError(t, err)

			node := doc.AST()
			before := node.String()

			got, err := encoder.Marshal(t.Context(), node, encoder.WithYAMLComments(comments))
			require.NoError(t, err)
			assert.Equal(t, tc.input, string(got))
			assert.Equal(t, before, node.String(), "Marshal leaves the AST of the value as it is")

			got, err = encoder.Marshal(t.Context(), rawYAML(tc.input), encoder.WithYAMLComments(comments))
			require.NoError(t, err)
			assert.Equal(t, tc.input, string(got))
		})
	}
}

// The text of each key differs from the name that a decode gives the key,
// or from the text that go-yaml takes for the name.
func TestMarshal_scalarKeyComments(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// Holds the output when it differs from input.
		want string
	}{
		"hexadecimal number": {
			input: "# h\n0x1: 2 # c\n# f\n",
		},
		"hexadecimal number above a sequence": {
			input: "0x1: # c\n  - 1 # d\n",
		},
		"hexadecimal number above a mapping": {
			input: "0x1:\n  # h\n  0x2: 1 # d\n",
		},
		"hexadecimal number above a string with its text": {
			input: "0x1: 1\n\"0x1\": 2 # c\n",
		},
		"hexadecimal number with a comment above a string with its text": {
			input: "0x1: 1 # c\n\"0x1\": 2 # d\n",
		},
		"hexadecimal number below a string with its text": {
			input: "\"0x1\": 1 # c\n0x1: 2 # d\n",
		},
		"hexadecimal numbers above strings with their texts at two levels": {
			input: "0x1:\n  0x2: 1 # c\n\"0x1\":\n  \"0x2\": 2 # d\n  y: 3 # e\n",
		},
		"float with a final zero": {
			input: "1.50: 2 # c\n",
		},
		"float with a final zero whose path is a prefix of the path of a string": {
			input: "1.50: 1 # c\n\"1.50'.b\": 2 # d\n",
		},
		"infinity": {
			input: ".inf: 2 # c\n",
		},
		"infinity above a string that holds one single quote": {
			input: ".inf: 1 # c\n\"'\": 2 # d\n",
		},
		"boolean in capitals": {
			input: "TRUE: 2 # c\n",
		},
		"tilde": {
			input: "~: 2 # c\n",
			want:  "null: 2 # c\n",
		},
		"string that holds single quotes": {
			input: "\"'x'\": 1 # c\n",
		},
		"string that holds single quotes above its text": {
			input: "\"'x'\": 1 # c\nx: 2 # d\n",
		},
		"single-quoted string that starts with a double quote": {
			input: "'\"x': 1 # c\nb: 2 # d\n",
		},
		"single-quoted string that holds double quotes": {
			input: "'\"x\"': 1 # c\nx: 2 # d\n",
		},
		"empty string": {
			input: "\"\": 1 # c\n",
		},
		"merge key": {
			input: "<<:\n  a: 1 # c\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)

			comments, err := doc.YAMLComments(t.Context())
			require.NoError(t, err)

			want := cmp.Or(tc.want, tc.input)

			node := doc.AST()
			before := node.String()

			got, err := encoder.Marshal(t.Context(), node, encoder.WithYAMLComments(comments))
			require.NoError(t, err)
			assert.Equal(t, want, string(got))
			assert.Equal(t, before, node.String(), "Marshal leaves the AST of the value as it is")

			got, err = encoder.Marshal(t.Context(), rawYAML(tc.input), encoder.WithYAMLComments(comments))
			require.NoError(t, err)
			assert.Equal(t, want, string(got))
		})
	}
}

// A tag, an anchor, or an alias key stands before the text of the key.
func TestMarshal_taggedAnchoredAndAliasKeyComments(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
	}{
		"tag": {
			input: "# h\n!!str a: 2 # c\n# f\n",
		},
		"tag above a sequence": {
			input: "!!str a: # c\n  # d\n  - 1 # e\n",
		},
		"tag above a mapping": {
			input: "!!str a:\n  # h\n  b: 1 # d\n",
		},
		"tag on a string of digits": {
			input: "!!str 0x1: 2 # c\n",
		},
		"tag that converts the text": {
			input: "!!int \"0x1\": 2 # c\n",
		},
		"tag on a string that starts with a double quote": {
			input: "!!str '\"x': 1 # c\nb: 2 # d\n",
		},
		"tag on an empty string": {
			input: "!!str '': 1 # c\n",
		},
		"custom tag": {
			input: "!t a: 2 # c\n",
		},
		"tag on a merge key": {
			input: "!!merge <<:\n  a: 1 # c\n",
		},
		"anchor": {
			input: "b: 1\n# h\n&x a: 2 # c\n",
		},
		"anchor on a quoted key above a sequence": {
			input: "k:\n  &x 'it''s': # c\n    - 1 # d\n",
		},
		"anchor on a number": {
			input: "&x 0x1: 2 # c\n",
		},
		"anchor and tag above a sequence": {
			input: "&x !!str a: # c\n  - 1\n",
		},
		"alias": {
			input: "x: &x a\n# h\n*x : 2 # c\n",
		},
		"alias above a sequence": {
			input: "x: &x a\n*x : # c\n  - 1 # d\n",
		},
		"alias above a mapping": {
			input: "x: &x a\n*x :\n  # h\n  b: 2 # c\n",
		},
		"alias of a reused anchor": {
			input: "x: &x a\ny: &x b\n*x : 2 # c\n",
		},
		"alias of a number": {
			input: "x: &x 0x1\n*x : 2 # c\n",
		},
		"alias of a tagged value": {
			input: "x: !!str &x 0x1\n*x : 2 # c\n",
		},
		"alias above a sequence below a block": {
			input: "x: &x |+\n  t\n\n*x : # c\n  - 1\n",
		},
		"tag on an alias": {
			input: "x: &x a\n!!str *x : 2 # c\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)

			comments, err := doc.YAMLComments(t.Context())
			require.NoError(t, err)

			node := doc.AST()
			before := node.String()

			got, err := encoder.Marshal(t.Context(), node, encoder.WithYAMLComments(comments))
			require.NoError(t, err)
			assert.Equal(t, tc.input, string(got))
			assert.Equal(t, before, node.String(), "Marshal leaves the AST of the value as it is")

			got, err = encoder.Marshal(t.Context(), rawYAML(tc.input), encoder.WithYAMLComments(comments))
			require.NoError(t, err)
			assert.Equal(t, tc.input, string(got))
		})
	}
}

// An entry of a flow mapping below a comment starts at the column of its
// key in the document.
func TestMarshal_flowMappingHeadCommentsAST(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  string
	}{
		"below a block key": {
			input: "k: {\n  a: 1,\n  # h\n  b: 2\n  }\n",
			want:  stringtest.LinesLF("k: {a: 1, # h", "  b: 2}"),
		},
		"three entries in a nested mapping": {
			input: "x:\n  k: {\n    alpha: one,\n    # head\n    beta: two,\n    # head2\n    gamma: three\n    }\n",
			want: stringtest.LinesLF(
				"x:",
				"  k: {alpha: one, # head",
				"    beta: two, # head2",
				"    gamma: three}",
			),
		},
		"mapping on the line below its key": {
			input: "a:\n  {b: 1, # c\n   c: 2}\n",
			want:  stringtest.LinesLF("a:", "  {b: 1, # c", "   c: 2}"),
		},
		"root mapping": {
			input: "{a: 1,\n # h\n b: 2}\n",
			want:  stringtest.LinesLF("{a: 1, # h", " b: 2}"),
		},
		"explicit key": {
			input: "k: {b: 1,\n  # h\n  ? a : 2}\n",
			want:  stringtest.LinesLF("k: {b: 1, # h", "  ? a: 2}"),
		},
		"explicit number": {
			input: "k: {b: 1,\n  # h\n  ? 0x1 : 2}\n",
			want:  stringtest.LinesLF("k: {b: 1, # h", "  ? 0x1: 2}"),
		},
		"explicit key with an anchor": {
			input: "k: {b: 1,\n  # h\n  ? &x a : 2}\n",
			want:  stringtest.LinesLF("k: {b: 1, # h", "  ? &x a: 2}"),
		},
		"explicit alias key": {
			input: "k: {x: &x 'a', b: 1,\n  # h\n  ? *x : 2}\n",
			want:  stringtest.LinesLF("k: {x: &x 'a', b: 1, # h", "  ? *x : 2}"),
		},
		"alias key": {
			input: "k: {x: &x 'a', b: 1,\n  # h\n  *x : 2}\n",
			want:  stringtest.LinesLF("k: {x: &x 'a', b: 1, # h", "  *x : 2}"),
		},
		"mapping under an explicit key": {
			input: "{? a : {b: 1,\n # h\n c: 2}}\n",
			want:  stringtest.LinesLF("{? a: {b: 1, # h", " c: 2}}"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)

			comments, err := doc.YAMLComments(t.Context())
			require.NoError(t, err)

			got, err := encoder.Marshal(t.Context(), doc.AST(), encoder.WithYAMLComments(comments))
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))
		})
	}
}

// A program can build an entry of a flow mapping without a BaseNode, which
// holds the comment of a node.
func TestMarshal_flowMappingBareEntryAST(t *testing.T) {
	t.Parallel()

	m, ok := yamltest.FirstDocument(t, "{a: 1, b: 2}\n").AST().(*ast.MappingNode)
	require.True(t, ok)

	entry := m.Values[1]
	m.Values[1] = &ast.MappingValueNode{Start: entry.Start, Key: entry.Key, Value: entry.Value, IsFlowStyle: true}

	got, err := encoder.Marshal(t.Context(), m)
	require.NoError(t, err)
	assert.Equal(t, stringtest.LinesLF("{a: 1, b: 2}"), string(got))
}

func TestEncoder_Encode_keyCommentDocument(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  string
	}{
		"scalar below a comment after the colon": {
			input: "a: # d\n  b\n",
			want:  stringtest.LinesLF("a: b"),
		},
		"nested scalar below a comment after the colon before a pair": {
			input: "p:\n  a: # d\n    b\nq: r\n",
			want:  stringtest.LinesLF("p:", "  a: b", "q: r"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := niceyaml.NewSourceFromString(tc.input).File()
			require.NoError(t, err)
			require.NotEmpty(t, f.Docs)

			var b bytes.Buffer

			require.NoError(t, encoder.New(&b).Encode(t.Context(), f.Docs[0]))
			assert.Equal(t, tc.want, b.String())
		})
	}
}

func TestMarshal_explicitKeyAST(t *testing.T) {
	t.Parallel()

	node := yamltest.FirstDocument(t, "k:\n  ? [a]\n  : c\n").AST()
	before := node.String()

	got, err := encoder.Marshal(t.Context(), map[string]any{"k": node})
	require.NoError(t, err)
	assert.Equal(t, stringtest.LinesLF("k:", "  k:", "    ? [a]", "    : c"), string(got))
	assert.Equal(t, before, node.String(), "Marshal leaves the AST of the value as it is")
}

// The encoder writes the explicit key as an implicit key, so its tag stands
// on the line below an empty value of a nested mapping.
func TestMarshal_taggedExplicitKeyAST(t *testing.T) {
	t.Parallel()

	node := yamltest.FirstDocument(t, "a:\n  b:\n? !t k\n: 1\n").AST()

	got, err := encoder.Marshal(t.Context(), node)
	require.NoError(t, err)
	assert.Equal(t, stringtest.LinesLF("a:", "  b:", "!t k: 1"), string(got))
}

func TestMarshal_compactMappingKeyAST(t *testing.T) {
	t.Parallel()

	node := yamltest.FirstDocument(t, "? c: d\n  e: f\n: g\n").AST()

	got, err := encoder.Marshal(t.Context(), node)
	require.NoError(t, err)
	assert.Equal(t, stringtest.LinesLF("? ", "  c: d", "  e: f", ": g"), string(got))
}

// TestMarshal_emptyKeyInExplicitKey checks that a marshaler's YAML can hold
// an explicit key whose node or value is a mapping with an empty key.
func TestMarshal_emptyKeyInExplicitKey(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input rawYAML
		want  string
	}{
		"anchor and string tag": {
			input: "e:\n  ? &y !!str : 1\n  q: 1",
			want:  stringtest.LinesLF("e:", "  ? ", `    &y !!str "": 1`, "  :", "  q: 1"),
		},
		"string tag and anchor": {
			input: "? !!str &y : 1\n: 2",
			want:  stringtest.LinesLF("? ", `  !!str &y "": 1`, ": 2"),
		},
		"anchor": {
			input: "? &y : 1\n: 2",
			want:  stringtest.LinesLF("? ", "  &y null: 1", ": 2"),
		},
		"without properties": {
			input: "? : 1\n: 2",
			want:  stringtest.LinesLF("? ", "  null: 1", ": 2"),
		},
		"below the anchor of the mapping": {
			input: "? &y\n  : 1\n: 2",
			want:  stringtest.LinesLF("? &y", "  null: 1", ": 2"),
		},
		"anchor in the value of an explicit key": {
			input: "? a\n: &y : 1",
			want:  stringtest.LinesLF("a:", "  &y null: 1"),
		},
		"in the value of an explicit key that holds an anchor": {
			input: "? &y\n: : 1",
			want:  stringtest.LinesLF("&y null:", "  null: 1"),
		},
		"in the value of an outer key that holds an explicit key without a value": {
			input: "? ? a\n: : 1",
			want:  stringtest.LinesLF("? ", "  a:", ":", "  null: 1"),
		},
		"string tag and anchor in the value of an explicit key": {
			input: "? a\n: !!str &y : 1\n  b: 2",
			want:  stringtest.LinesLF("a:", `  !!str &y "": 1`, "  b: 2"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := encoder.Marshal(t.Context(), tc.input)
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))

			want, err := yamltest.FirstDocument(t, string(tc.input)).Decode[any](t.Context())
			require.NoError(t, err)

			decoded, err := yamltest.FirstDocument(t, string(got)).Decode[any](t.Context())
			require.NoError(t, err)
			assert.Equal(t, want, decoded)
		})
	}
}

// TestMarshal_explicitKeyWithoutColon checks that a marshaler's YAML can hold
// an explicit key without a ":" in a sequence that the encoder moves to
// another column.
func TestMarshal_explicitKeyWithoutColon(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input rawYAML
		want  string
	}{
		"plain key": {
			input: "  - a:\n    ? b\n",
			want:  stringtest.LinesLF("- a:", "  b:"),
		},
		"empty key": {
			input: "  - a:\n    ?\n",
			want:  stringtest.LinesLF("- a:", "  null:"),
		},
		"empty key in a sequence with an indent of one": {
			input: " - a:\n   ?\n",
			want:  stringtest.LinesLF("- a:", "  null:"),
		},
		"empty first key": {
			input: " -\n  ?\n  a:\n",
			want:  stringtest.LinesLF("- null:", "  a:"),
		},
		"only key": {
			input: " - ? b\n",
			want:  stringtest.LinesLF("- b:"),
		},
		"quoted key": {
			input: "  - a:\n    ? \"b: c\"\n",
			want:  stringtest.LinesLF("- a:", `  "b: c":`),
		},
		"anchored key": {
			input: "  - a:\n    ? &x b\n",
			want:  stringtest.LinesLF("- a:", "  &x b:"),
		},
		"tagged empty key": {
			input: "  - ? !t\n    ? b\n",
			want:  stringtest.LinesLF("- null:", "  b:"),
		},
		"alias key": {
			input: "  - a: &x 1\n    ? *x\n",
			want:  stringtest.LinesLF("- a: &x 1", "  *x :"),
		},
		"flow sequence key": {
			input: "  - ? [a, b]\n    ? c\n",
			want:  stringtest.LinesLF("- ? [a, b]", "  :", "  c:"),
		},
		"block sequence key": {
			input: "  - ? - a\n      - b\n    ? c\n",
			want:  stringtest.LinesLF("- ? ", "    - a", "    - b", "  :", "  c:"),
		},
		"mapping key": {
			input: "  - ? ? a\n    ? b\n",
			want:  stringtest.LinesLF("- ? ", "    a:", "  :", "  b:"),
		},
		"nested sequence": {
			input: "  - - ? b\n    - c\n",
			want:  stringtest.LinesLF("- - b:", "  - c"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := encoder.Marshal(t.Context(), tc.input)
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))

			want, err := yamltest.FirstDocument(t, string(tc.input)).Decode[any](t.Context())
			require.NoError(t, err)

			decoded, err := yamltest.FirstDocument(t, string(got)).Decode[any](t.Context())
			require.NoError(t, err)
			assert.Equal(t, want, decoded)
		})
	}
}

// registeredMarshaler is a type that go-yaml's global registry of
// marshalers gives a function.
type registeredMarshaler struct {
	Count int `yaml:"count"`
}

// TestMarshal_registeredMarshaler checks that an encode writes a type by
// its fields when only [yaml.RegisterCustomMarshaler] gives the type a
// function.
func TestMarshal_registeredMarshaler(t *testing.T) {
	t.Parallel()

	yaml.RegisterCustomMarshaler(func(registeredMarshaler) ([]byte, error) {
		return []byte("registered"), nil
	})

	got, err := encoder.Marshal(t.Context(), registeredMarshaler{Count: 1})
	require.NoError(t, err)
	assert.Equal(t, "count: 1\n", string(got))
}

// TestMarshal_emptyProperties checks that a marshaler's YAML can end a
// value in node properties without content, before the next entry or item
// of the output. The properties hold a null, as a decode of the YAML alone
// reads them, and they do not hold the next entry. Go-yaml's parser reads the
// next entry as the content of the properties.
func TestMarshal_emptyProperties(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		raw string
	}{
		"tag on an empty value":                {raw: "k1: !t\n"},
		"string tag on an empty value":         {raw: "k1: !!str\n"},
		"string tag on an empty item":          {raw: "- !!str\n"},
		"anchor and string tag on empty value": {raw: "k1: &e !!str\n"},
		"seq tag on an empty value":            {raw: "k1: !!seq\n"},
		"seq tag on an empty item":             {raw: "- !!seq\n"},
		"anchor on an empty value before an item": {
			raw: stringtest.LinesLF("- k1: !!str &e", "- 2"),
		},
		"anchor on an empty value before a comment and an item": {
			raw: stringtest.LinesLF("- 1", "- k1: !!t &e", "  # d", "- 2"),
		},
		"anchor on an empty value before a comment line and a key": {
			raw: stringtest.LinesLF("k1: !!str &e", "# c", "k2: 1"),
		},
		"tag on an empty value before a key": {
			raw: stringtest.LinesLF("a: !t", "b: 1"),
		},
		"verbatim core tag on an empty value before a key": {
			raw: stringtest.LinesLF("a: !<tag:yaml.org,2002:str>", "b: 1"),
		},
		"verbatim core seq tag on an empty value before a key": {
			raw: stringtest.LinesLF("a: !<tag:yaml.org,2002:seq>", "b: 1"),
		},
		"tag on an empty value in a compact mapping key before a key": {
			raw: stringtest.LinesLF("? a: !t", "b: 1"),
		},
		"anchor under a string tag after a comment line after a merge": {
			raw: stringtest.LinesLF("- <<: !!null &n {x: 1}", "# c", "- !!str &e", "- 3"),
		},
		"anchor under a string tag at the end before a comment line": {
			raw: stringtest.LinesLF("k1: !!str &e", "# c"),
		},
		"anchor under a string tag on the last item": {
			raw: stringtest.LinesLF("- !!str &e"),
		},
		"anchor on the last item": {
			raw: stringtest.LinesLF("- &e"),
		},
		"anchors under string tags before comment lines": {
			raw: stringtest.LinesLF("k0: !!str &e", "# c", "k1: !!str &e", "# c"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			want, err := yamltest.FirstDocument(t, tc.raw).Decode[any](t.Context())
			require.NoError(t, err)

			got, err := encoder.Marshal(t.Context(), map[string]any{"a": rawYAML(tc.raw), "z": 1})
			require.NoError(t, err)

			read, err := yamltest.FirstDocument(t, string(got)).Decode[any](t.Context())
			require.NoError(t, err)
			assert.Equal(t, map[string]any{"a": want, "z": uint64(1)}, read, string(got))
		})
	}
}

// failingMarshaler returns errMarshal from its MarshalYAML method.
type failingMarshaler struct{}

func (failingMarshaler) MarshalYAML() (any, error) {
	return nil, errMarshal
}

// failingText returns errMarshal from its MarshalText method.
type failingText struct{}

func (failingText) MarshalText() ([]byte, error) {
	return nil, errMarshal
}

// stringMarshaler is a string whose MarshalYAML method returns it as a
// string value.
type stringMarshaler string

func (s stringMarshaler) MarshalYAML() (any, error) {
	return string(s), nil
}

// mapItemKey is a map key whose MarshalYAML method returns a MapItem.
type mapItemKey struct{ S string }

func (mapItemKey) MarshalYAML() (any, error) {
	return yaml.MapItem{Key: "a", Value: "b"}, nil
}

// label is a string that a function of [encoder.CustomMarshaler] writes.
type label string

// requireOnly checks that err matches each sentinel in errs and no other
// sentinel of the encoder package.
func requireOnly(t *testing.T, err error, errs ...error) {
	t.Helper()

	for _, sentinel := range sentinels {
		if slices.Contains(errs, sentinel) {
			require.ErrorIs(t, err, sentinel)
		} else {
			require.NotErrorIs(t, err, sentinel)
		}
	}
}

// TestEncoder_Encode_errors checks that Encode does not write and Marshal
// returns nil bytes for a value or an option that does not encode. The
// error matches its sentinels and keeps the cause in its chain.
func TestEncoder_Encode_errors(t *testing.T) {
	t.Parallel()

	emptyBool := yamltest.FirstDocument(t, "x: !!bool\n").AST()
	emptyInt := yamltest.FirstDocument(t, "x: !!int\n").AST()
	textInt := yamltest.FirstDocument(t, "x: !!int y\n").AST()
	tagCollection := yamltest.FirstDocument(t, "x: !!str [1]\n").AST()
	mergeScalar := yamltest.FirstDocument(t, "x: {<<: 1}\n").AST()
	mergeLoop := yamltest.FirstDocument(t, "m: &m {<<: *m}\n").AST()
	mergeNull := yamltest.FirstDocument(t, "x: &x {s: &s [*x]}\nz: {<<: *s}\n").AST()
	aliasLevels := yamltest.FirstDocument(t, yamltest.AliasLevels(8)).AST()

	aliasFile, err := niceyaml.NewSourceFromString("a: &x 1\nb: *x\n").File()
	require.NoError(t, err)

	aliasEntries, ok := aliasFile.Docs[0].Body.(*ast.MappingNode)
	require.True(t, ok)

	aliasEntry := aliasEntries.Values[1]

	aliasKeyFile, err := niceyaml.NewSourceFromString("a: &x [1]\nb:\n  ? *x\n  : v\n").File()
	require.NoError(t, err)

	aliasKeyEntries, ok := aliasKeyFile.Docs[0].Body.(*ast.MappingNode)
	require.True(t, ok)

	labelMarshaler := encoder.CustomMarshaler(func(_ context.Context, l label) (any, error) {
		return string(l), nil
	})
	tagCollectionMarshaler := encoder.CustomMarshaler(func(_ context.Context, _ label) (any, error) {
		return rawYAML("!!str [1]"), nil
	})
	mergeScalarMarshaler := encoder.CustomMarshaler(func(_ context.Context, _ label) (any, error) {
		return rawYAML("{<<: 1}"), nil
	})
	selfNodeMarshaler := encoder.CustomMarshaler(func(_ context.Context, _ label) (any, error) {
		return selfAlias(), nil
	})
	rawLabelMarshaler := encoder.CustomMarshaler(func(_ context.Context, l label) (any, error) {
		return rawYAML(string(l)), nil
	})
	invalidNodeMarshaler := encoder.CustomMarshaler(func(_ context.Context, _ label) (any, error) {
		return stringNode(token.DoubleQuoteType, "\xff"), nil
	})

	// InvalidStrings returns the node of in with the byte 0xff in place of
	// each string or name "X".
	invalidStrings := func(in string) ast.Node {
		node := goYAMLBody(t, in)

		for _, n := range ast.Filter(ast.StringType, node) {
			if s, ok := n.(*ast.StringNode); ok && s.Value == "X" {
				s.Value = "\xff"
			}
		}

		return node
	}

	tcs := map[string]struct {
		input    any
		comments yaml.CommentMap
		// Holds the message of the error.
		msg  string
		opts []encoder.Option
		// Holds the sentinels of the encoder package that the error
		// matches.
		errs []error
		// Holds the error of go-yaml or of the marshaler that the error wraps.
		wraps error
	}{
		"value that encodes to no node": {
			input: emptyMarshaler{},
			errs:  []error{encoder.ErrEncode, encoder.ErrNoNode},
			msg:   "value encodes to no YAML node",
		},
		"pointer to itself": {
			input: selfLink(),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: value contains itself through a *encoder_test.selfLinked",
			wraps: yamlencode.ErrSelfReference,
		},
		"mapping node that contains itself": {
			input: selfMapping(t),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: value contains itself through a *ast.MappingNode",
			wraps: yamlencode.ErrSelfReference,
		},
		"node that contains itself in a map": {
			input: map[string]any{"k": []ast.Node{selfMapping(t)}},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: value contains itself through a *ast.MappingNode",
			wraps: yamlencode.ErrSelfReference,
		},
		"node that contains itself as a map key": {
			input: map[ast.Node]int{selfMapping(t): 1, selfMapping(t): 2},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: value contains itself through a *ast.MappingNode",
			wraps: yamlencode.ErrSelfReference,
		},
		"node that contains itself from a function": {
			input: label("x"),
			opts:  []encoder.Option{encoder.WithMarshalers(selfNodeMarshaler)},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: value contains itself through a *ast.AliasNode",
			wraps: yamlencode.ErrSelfReference,
		},
		"alias node that contains itself": {
			input: selfAlias(),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: value contains itself through a *ast.AliasNode",
			wraps: yamlencode.ErrSelfReference,
		},
		"directive node that contains itself": {
			input: selfDirective(),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: value contains itself through a *ast.DirectiveNode",
			wraps: yamlencode.ErrSelfReference,
		},
		"value go-yaml cannot encode": {
			input: make(chan int),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: unknown value type chan int",
		},
		"marshaler that returns an error": {
			input: failingMarshaler{},
			errs:  []error{encoder.ErrEncode},
			wraps: errMarshal,
			msg:   "value does not encode: the marshaler fails",
		},
		"marshaler that returns an error as a map value": {
			input: map[string]any{"k": failingMarshaler{}},
			errs:  []error{encoder.ErrEncode},
			wraps: errMarshal,
			msg:   "value does not encode: the marshaler fails",
		},
		"marshaler that returns an error as a map key": {
			input: map[failingMarshaler]int{{}: 1},
			errs:  []error{encoder.ErrEncode},
			wraps: errMarshal,
			msg:   "value does not encode: the marshaler fails",
		},
		"marshaler that returns an error as a MapSlice key": {
			input: yaml.MapSlice{{Key: failingMarshaler{}, Value: 2}},
			errs:  []error{encoder.ErrEncode},
			wraps: errMarshal,
			msg:   "value does not encode: the marshaler fails",
		},
		"MarshalText that returns an error as a map key": {
			input: map[failingText]int{{}: 1},
			errs:  []error{encoder.ErrEncode},
			wraps: errMarshal,
			msg:   "value does not encode: the marshaler fails",
		},
		"map key go-yaml cannot encode": {
			input: map[complex128]int{1 + 2i: 1},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: unknown value type complex128",
		},
		"marshaled empty node under bool tag": {
			input: rawYAML("x: !!bool\n"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!bool tag",
		},
		"marshaled empty node under bool tag at root": {
			input: rawYAML("!!bool\n"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!bool tag",
		},
		"marshaled empty explicit key under bool tag and anchor before a key": {
			input: map[string]rawYAML{"k": "? !!bool &x\nb: c\n"},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!bool tag",
		},
		"marshaled empty explicit key under int tag and anchor": {
			input: map[string]rawYAML{"k": "? !!int &x\n: c\n"},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!int tag",
		},
		"marshaled empty explicit key under float tag and anchor": {
			input: map[string]rawYAML{"k": "? !!float &x\n: c\n"},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!float tag",
		},
		"marshaled empty explicit key under timestamp tag and anchor": {
			input: map[string]rawYAML{"k": "? !!timestamp &x\n: c\n"},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!timestamp tag",
		},
		"marshaled empty node under bool tag in flow mapping": {
			input: map[string]rawYAML{"k": "x: !!bool\n"},
			opts:  []encoder.Option{encoder.WithFlow(true)},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!bool tag",
		},
		"marshaled empty node under bool tag and anchor in flow sequence": {
			input: map[string]rawYAML{"k": "- &a !!bool\n"},
			opts:  []encoder.Option{encoder.WithFlow(true)},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!bool tag",
		},
		"marshaled empty node under float tag": {
			input: rawYAML("x: !!float\n"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!float tag",
		},
		"marshaled empty node under float tag in flow mapping": {
			input: map[string]rawYAML{"k": "x: !!float\n"},
			opts:  []encoder.Option{encoder.WithFlow(true)},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!float tag",
		},
		"marshaled empty node under verbatim bool tag": {
			input: map[string]rawYAML{"k": "y: !<tag:yaml.org,2002:bool>\n"},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!bool tag",
		},
		"marshaled empty node under timestamp tag": {
			input: rawYAML("x: !!timestamp\n"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!timestamp tag",
		},
		"marshaled empty node under timestamp tag in flow mapping": {
			input: map[string]rawYAML{"k": "x: !!timestamp\n"},
			opts:  []encoder.Option{encoder.WithFlow(true)},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!timestamp tag",
		},
		"marshaled flow sequence with empty int entry": {
			input: map[string]rawYAML{"k": "[!!int , 1]"},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!int tag",
		},
		"marshaled flow mapping with empty bool value": {
			input: map[string]rawYAML{"k": "{x: !!bool }"},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!bool tag",
		},
		"flow mapping AST with empty int value": {
			input: yamltest.FirstDocument(t, "{a: !!int }").AST(),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!int tag",
		},
		"flow sequence AST with empty float entry and anchor": {
			input: yamltest.FirstDocument(t, "[!!float &a , 1]").AST(),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!float tag",
		},
		"flow mapping AST with empty bool key and anchor": {
			input: yamltest.FirstDocument(t, "{!!bool &a : 1, b: *a}").AST(),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!bool tag",
		},
		"block mapping AST with empty int key and anchor": {
			input: yamltest.FirstDocument(t, "!!int &x : 2\n").AST(),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!int tag",
		},
		"block mapping AST with empty float key and anchor": {
			input: yamltest.FirstDocument(t, "!!float &x : 2\n").AST(),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!float tag",
		},
		"block mapping AST with empty bool key and anchor": {
			input: yamltest.FirstDocument(t, "!!bool &x : 2\n").AST(),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!bool tag",
		},
		"block mapping AST with empty timestamp key and anchor": {
			input: yamltest.FirstDocument(t, "!!timestamp &x : 2\n").AST(),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!timestamp tag",
		},
		"block mapping AST with empty verbatim int key and anchor": {
			input: yamltest.FirstDocument(t, "!<tag:yaml.org,2002:int> &x : 2\n").AST(),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!int tag",
		},
		"block mapping AST with alias of anchor on empty int key": {
			input: yamltest.FirstDocument(t, "a: 1\n!!int &x : 2\nz: *x\n").AST(),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!int tag",
		},
		"nested block mapping AST with empty int key and anchor": {
			input: yamltest.FirstDocument(t, "- a:\n    !!int &x : 2\n").AST(),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!int tag",
		},
		"marshaled flow mapping with empty timestamp explicit key": {
			input: map[string]rawYAML{"k": "{? !!timestamp }"},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!timestamp tag",
		},
		"marshaled empty float implicit key of block mapping": {
			input: map[string]rawYAML{"k": "!!float : a"},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!float tag",
		},
		"marshaled flow sequence with empty int entry before anchor": {
			input: map[string]rawYAML{"k": "[&x !!int , *x]"},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!int tag",
		},
		"marshaled flow sequence with empty int entry and anchor": {
			input: map[string]rawYAML{"k": "[!!int &x , *x]"},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!int tag",
		},
		// A decode refuses a mapping or a sequence under a scalar tag that
		// go-yaml reserves.
		"marshaled sequence under int tag": {
			input: rawYAML("p: !!int &k [1]"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: sequence under the !!int tag",
		},
		"marshaled sequence under string tag": {
			input: rawYAML("p: !!str [1]"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: sequence under the !!str tag",
		},
		// A verbatim core tag reads as its shorthand.
		"marshaled sequence under verbatim string tag": {
			input: rawYAML("p: !<tag:yaml.org,2002:str> [1]"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: sequence under the !<tag:yaml.org,2002:str> tag",
		},
		"marshaled mapping under null tag": {
			input: rawYAML("p: !!null {a: 1}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: mapping under the !!null tag",
		},
		"marshaled mapping under bool tag": {
			input: rawYAML("p: !!bool {a: 1}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: mapping under the !!bool tag",
		},
		"marshaled sequence under float tag": {
			input: rawYAML("p: !!float [1]"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: sequence under the !!float tag",
		},
		"marshaled sequence under timestamp tag": {
			input: rawYAML("!!timestamp [1]"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: sequence under the !!timestamp tag",
		},
		"marshaled sequence under binary tag in a sequence": {
			input: []any{rawYAML("!!binary [1]")},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: sequence under the !!binary tag",
		},
		"marshaled sequence under string tag as a key": {
			input: rawYAML("? !!str [1]\n: 2"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: sequence under the !!str tag",
		},
		"marshaled sequence under string tag in flow mapping": {
			input: map[string]rawYAML{"k": "x: !!str [1]\n"},
			opts:  []encoder.Option{encoder.WithFlow(true)},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: sequence under the !!str tag",
		},
		"marshaled alias of a sequence under null tag": {
			input: rawYAML("a: &k [1]\np: !!null *k"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: sequence under the !!null tag",
		},
		// The anchor sits in the YAML of another marshaler.
		"alias of another marshaler's sequence under string tag": {
			input: yaml.MapSlice{{Key: "a", Value: rawYAML("&k [1]")}, {Key: "b", Value: rawYAML("!!str *k")}},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: sequence under the !!str tag",
		},
		// The alias does not carry a tag, but the anchor holds one over an
		// alias of a sequence.
		"marshaled alias of a string tag over an alias of a sequence": {
			input: rawYAML("a: &k [1]\nb: &j !!str *k\nc: *j"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: sequence under the !!str tag",
		},
		// A decode merges the mapping under the tag of a merge key, but an
		// alias of its anchor elsewhere reads the tag.
		"marshaled alias of a mapping under string tag on a merge key": {
			input: rawYAML("<<: &m !!str {a: 1}\ny: *m"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: mapping under the !!str tag",
		},
		"marshaled alias of a mapping under string tag before its anchor on a merge key": {
			input: rawYAML("<<: !!str &m {a: 1}\ny: *m"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: mapping under the !!str tag",
		},
		// An alias that reads a sequence on a merge key as a value reads
		// each entry of the sequence as a value.
		"marshaled alias of a sequence on a merge key with a mapping under string tag": {
			input: rawYAML("<<: &n [!!str {a: 1}]\nz: *n"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: mapping under the !!str tag",
		},
		"marshaled alias of a sequence on a merge key with an alias of a mapping under string tag": {
			input: rawYAML("x: &m {a: 1}\n<<: &n [!!str *m]\nz: *n"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: mapping under the !!str tag",
		},
		"marshaled mapping under string tag in the value of a merge key": {
			input: rawYAML("<<: {a: !!str [1]}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: sequence under the !!str tag",
		},
		// A quoted explicit key "<<" is not a merge key.
		"marshaled mapping under string tag on an explicit key": {
			input: rawYAML("? '<<'\n: !!str {a: 1}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: mapping under the !!str tag",
		},
		// An explicit plain key "<<" is a merge key, as "<<:" is.
		"marshaled scalar on an explicit merge key": {
			input: rawYAML("? <<\n: 1"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key reads a scalar, not a mapping",
		},
		"marshaled scalar on a merge key": {
			input: rawYAML("z: {<<: 1}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key reads a scalar, not a mapping",
		},
		"marshaled scalar on a merge key at the root": {
			input: rawYAML("<<: 1"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key reads a scalar, not a mapping",
		},
		"marshaled scalar on a merge key in a sequence": {
			input: rawYAML("- <<: 1"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key reads a scalar, not a mapping",
		},
		"marshaled string on a merge key": {
			input: rawYAML(`z: {<<: "x"}`),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key reads a scalar, not a mapping",
		},
		"marshaled scalar under a string tag on a merge key": {
			input: rawYAML("z: {<<: !!str 1}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key reads a scalar, not a mapping",
		},
		"marshaled anchored scalar on a merge key": {
			input: rawYAML("z: {<<: &q 1}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key reads a scalar, not a mapping",
		},
		"marshaled scalar on a tagged merge key": {
			input: rawYAML("!!merge <<: 1"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key reads a scalar, not a mapping",
		},
		"marshaled null on a merge key": {
			input: rawYAML("z: {<<: null}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key reads a null, not a mapping",
		},
		"marshaled empty value on a merge key": {
			input: rawYAML("z:\n  <<:\n  a: 1"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key reads a null, not a mapping",
		},
		"marshaled sequence of a sequence on a merge key": {
			input: rawYAML("z: {<<: [[1]]}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key reads a sequence with a sequence entry, not a mapping",
		},
		"marshaled sequence with a scalar after a mapping on a merge key": {
			input: rawYAML("z: {<<: [{a: 1}, 2]}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key reads a sequence with a scalar entry, not a mapping",
		},
		"marshaled alias of a scalar on a merge key": {
			input: rawYAML("a: &a 1\nz: {<<: *a}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key reads a scalar, not a mapping",
		},
		"marshaled alias of a sequence of a scalar on a merge key": {
			input: rawYAML("s: &n [1]\nz: {<<: *n}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key reads a sequence with a scalar entry, not a mapping",
		},
		"marshaled alias of a sequence of a sequence on a merge key": {
			input: rawYAML("s: &n [[1]]\nz: {<<: *n}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key reads a sequence with a sequence entry, not a mapping",
		},
		"marshaled sequence with an alias of a scalar on a merge key": {
			input: rawYAML("a: &a 1\nz: {<<: [*a]}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key reads a sequence with a scalar entry, not a mapping",
		},
		"marshaled sequence with an alias of a sequence of a mapping on a merge key": {
			input: rawYAML("a: &a {x: 1}\nb: &b [*a]\nz: {<<: [*b]}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key reads a sequence with a sequence entry, not a mapping",
		},
		"marshaled alias of a mapping with a scalar on a merge key": {
			input: rawYAML("m: &m {<<: 1}\nz: *m"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key reads a scalar, not a mapping",
		},
		"marshaled merge key with an alias of another marshaler's scalar": {
			input: yaml.MapSlice{{Key: "a", Value: rawYAML("&k 1")}, {Key: "b", Value: rawYAML("{<<: *k}")}},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key reads a scalar, not a mapping",
		},
		// The check of the custom marshaler's YAML on its own skips the
		// alias, and the check of the whole document refuses it.
		"custom marshaler's merge key with an alias of another marshaler's scalar": {
			input: yaml.MapSlice{{Key: "a", Value: rawYAML("&k 1")}, {Key: "b", Value: label("{<<: *k}")}},
			opts:  []encoder.Option{encoder.WithMarshalers(rawLabelMarshaler)},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key reads a scalar, not a mapping",
		},
		"custom marshaler's merge key with a sequence of an alias of another marshaler's scalar": {
			input: yaml.MapSlice{{Key: "a", Value: rawYAML("&k 1")}, {Key: "b", Value: label("{<<: [*k]}")}},
			opts:  []encoder.Option{encoder.WithMarshalers(rawLabelMarshaler)},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key reads a sequence with a scalar entry, not a mapping",
		},
		"AST with scalar on a merge key": {
			input: mergeScalar,
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key reads a scalar, not a mapping",
		},
		"custom marshaler with scalar on a merge key": {
			input: label("x"),
			opts:  []encoder.Option{encoder.WithMarshalers(mergeScalarMarshaler)},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key reads a scalar, not a mapping",
		},
		"marshaled merge key that loops back to its anchor": {
			input: rawYAML("m: &m {<<: *m}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key loops back to anchor m",
		},
		"marshaled merge key that loops back to its anchor at the root": {
			input: rawYAML("&m {<<: *m}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key loops back to anchor m",
		},
		"marshaled merge key that loops back to its anchor in a sequence": {
			input: rawYAML("- &m {<<: *m}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key loops back to anchor m",
		},
		"marshaled merge key that loops back to its anchor under a map tag": {
			input: rawYAML("m: &m !!map {<<: *m}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key loops back to anchor m",
		},
		"marshaled merge key with a sequence that loops back to its anchor": {
			input: rawYAML("m: &m {<<: [*m]}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key loops back to anchor m",
		},
		"marshaled merge key with a sequence that loops back to its anchor after a mapping": {
			input: rawYAML("a: &a {x: 1}\nm: &m {<<: [*a, *m]}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key loops back to anchor m",
		},
		"marshaled merge key that loops back to an outer anchor": {
			input: rawYAML("b: &b {k: &a {<<: *b}}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key loops back to anchor b",
		},
		"marshaled merge key in a sequence that loops back to an outer anchor": {
			input: rawYAML("m: &m {k: [{<<: *m}]}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key loops back to anchor m",
		},
		"marshaled merge key that loops back to an anchor on a merge key": {
			input: rawYAML("z: {<<: &x {<<: *x}}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key loops back to anchor x",
		},
		"marshaled merge key that loops back to an anchor in a sequence on a merge key": {
			input: rawYAML("z: {<<: &x [{<<: *x}]}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key loops back to anchor x",
		},
		// The merge enters the anchor of the inner alias inside that
		// anchor, where a value reads the alias as null.
		"marshaled merge key with an alias of a sequence that loops back to its anchor": {
			input: rawYAML("m: &m [*m]\nz: {<<: *m}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key loops back to anchor m",
		},
		"marshaled merge key with an alias of a sequence of an anchor that loops back to it": {
			input: rawYAML("s: &s [&m {<<: *s}]"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key loops back to anchor s",
		},
		// The merge reads each entry of the sequence of s. A decode reads
		// the entry *x inside its own anchor as null.
		"marshaled merge key with an alias of a sequence that holds an alias inside its own anchor": {
			input: rawYAML("x: &x {s: &s [*x]}\nz: {<<: *s}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key reads a sequence with a null entry, not a mapping",
		},
		"marshaled merge key with an alias of a sequence that holds a mapping and an alias inside its own anchor": {
			input: rawYAML("x: &x {s: &s [{a: 1}, *x]}\nz: {<<: *s}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key reads a sequence with a null entry, not a mapping",
		},
		"marshaled merge key with an alias of a tagged sequence that holds an alias inside its own anchor": {
			input: rawYAML("x: &x {s: &s !!seq [*x]}\nz: {<<: *s}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key reads a sequence with a null entry, not a mapping",
		},
		"marshaled merge key with an alias of a tagged alias inside its own anchor": {
			input: rawYAML("x: &x {s: &s !foo *x}\nz: {<<: *s}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key reads a null, not a mapping",
		},
		// The error names the first merge key that reads a null.
		"marshaled merge keys that read a null and then a sequence with a null entry": {
			input: rawYAML("x: &x {s: &s !foo *x, t: &t [*x]}\nz: {<<: *s}\nw: {<<: *t}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key reads a null, not a mapping",
		},
		"marshaled merge keys that read a sequence with a null entry and then a null": {
			input: rawYAML("x: &x {s: &s !foo *x, t: &t [*x]}\nw: {<<: *t}\nz: {<<: *s}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key reads a sequence with a null entry, not a mapping",
		},
		// A decode refuses the loop before it reads the null.
		"marshaled merge key inside an anchor with an alias of a sequence that holds an alias of that anchor": {
			input: rawYAML("x: &x {s: &s [*x], z: {<<: *s}}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key loops back to anchor x",
		},
		"AST with a merge key that reads an alias inside its own anchor": {
			input: mergeNull,
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key reads a sequence with a null entry, not a mapping",
		},
		"AST with a merge key that loops back to its anchor": {
			input: mergeLoop,
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key loops back to anchor m",
		},
		"custom marshaler's merge key that loops back to its anchor": {
			input: label("m: &m {<<: *m}"),
			opts:  []encoder.Option{encoder.WithMarshalers(rawLabelMarshaler)},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: merge key loops back to anchor m",
		},
		"AST with sequence under string tag": {
			input: tagCollection,
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: sequence under the !!str tag",
		},
		"custom marshaler with sequence under string tag": {
			input: label("x"),
			opts:  []encoder.Option{encoder.WithMarshalers(tagCollectionMarshaler)},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: sequence under the !!str tag",
		},
		"marshaled empty key under bool tag": {
			input: map[string]rawYAML{"k": "? !!bool\n: c\n"},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!bool tag",
		},
		"marshaled empty node under int tag": {
			input: rawYAML("x: !!int\n"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!int tag",
		},
		"marshaled empty node under int tag at root": {
			input: rawYAML("!!int\n"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!int tag",
		},
		"marshaled empty node under int tag in block mapping": {
			input: map[string]rawYAML{"k": "x: !!int\n"},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!int tag",
		},
		"marshaled empty node under int tag in flow mapping": {
			input: map[string]rawYAML{"k": "x: !!int\n"},
			opts:  []encoder.Option{encoder.WithFlow(true)},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!int tag",
		},
		"marshaled empty node under int tag and anchor in block sequence": {
			input: map[string]rawYAML{"k": "- &a !!int\n"},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!int tag",
		},
		"marshaled empty node under int tag and anchor in flow sequence": {
			input: map[string]rawYAML{"k": "- &a !!int\n"},
			opts:  []encoder.Option{encoder.WithFlow(true)},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!int tag",
		},
		// In block style, the empty key decodes to 0, but its flow form
		// does not decode, so Encode refuses the key in every style.
		"marshaled empty key under int tag": {
			input: map[string]rawYAML{"k": "? !!int\n: c\n"},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!int tag",
		},
		"marshaled empty key under int tag in flow mapping": {
			input: map[string]rawYAML{"k": "? !!int\n: c\n"},
			opts:  []encoder.Option{encoder.WithFlow(true)},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!int tag",
		},
		// The error names the first empty node that Encode refuses.
		"marshaled empty nodes under int and bool tags": {
			input: map[string]rawYAML{"a": "!!int\n", "b": "!!bool\n"},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!int tag",
		},
		"marshaled empty nodes under bool and int tags": {
			input: map[string]rawYAML{"a": "!!bool\n", "b": "!!int\n"},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!bool tag",
		},
		// A decode refuses a scalar that its tag does not convert.
		"marshaled text under int tag": {
			input: rawYAML("a: !!int x"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: scalar under the !!int tag: expected integer, got string",
		},
		"marshaled text under float tag": {
			input: rawYAML("a: !!float x"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: scalar under the !!float tag: expected float, got string",
		},
		"marshaled text under timestamp tag": {
			input: rawYAML("a: !!timestamp foo"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: scalar under the !!timestamp tag: expected timestamp, got string",
		},
		"marshaled integer under timestamp tag": {
			input: rawYAML("a: !!timestamp 1"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: scalar under the !!timestamp tag: expected timestamp, got integer",
		},
		"marshaled text under bool tag": {
			input: rawYAML("a: !!bool x"),
			errs:  []error{encoder.ErrEncode},
			msg:   `value does not encode: scalar under the !!bool tag: cannot convert "x" to boolean`,
		},
		"marshaled integer under binary tag": {
			input: rawYAML("a: !!binary 1"),
			errs:  []error{encoder.ErrEncode},
			msg:   `value does not encode: scalar under the !!binary tag: value is not base64`,
		},
		"marshaled invalid base64 under binary tag": {
			input: rawYAML("a: !!binary aGk"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: scalar under the !!binary tag: value is not base64",
		},
		"marshaled float under int tag": {
			input: rawYAML("a: !!int 1.5"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: scalar under the !!int tag: expected integer, got float",
		},
		"marshaled null under int tag": {
			input: rawYAML("a: !!int null"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: scalar under the !!int tag: expected integer, got null",
		},
		"marshaled integer past the range of a uint64 under int tag": {
			input: rawYAML("a: !!int 18446744073709551616"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: scalar under the !!int tag: expected integer, got string",
		},
		// A decode reads the block as "5\n", which is not an integer.
		"marshaled block scalar under int tag": {
			input: rawYAML("a: !!int |\n  5\n"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: scalar under the !!int tag: expected integer, got string",
		},
		"marshaled text under int tag and anchor": {
			input: rawYAML("a: !!int &k x"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: scalar under the !!int tag: expected integer, got string",
		},
		"marshaled alias of text under int tag": {
			input: rawYAML("k: &k x\na: !!int *k"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: scalar under the !!int tag: expected integer, got string",
		},
		"marshaled alias of a string tag over an alias of text under int tag": {
			input: rawYAML("k: &k x\nm: &m !!str *k\na: !!int *m"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: scalar under the !!int tag: expected integer, got string",
		},
		// A decode reads an alias of an anchor without content as null.
		"marshaled alias of an empty anchor under int tag": {
			input: rawYAML("k: &k\na: !!int *k"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: scalar under the !!int tag: expected integer, got null",
		},
		"marshaled alias of an empty anchor under bool tag": {
			input: rawYAML("k: &k\na: !!bool *k"),
			errs:  []error{encoder.ErrEncode},
			msg:   `value does not encode: scalar under the !!bool tag: cannot convert "<nil>" to boolean`,
		},
		"marshaled alias of an empty anchor under int tag as a key": {
			input: rawYAML("k: &k\n!!int *k : v"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: scalar under the !!int tag: expected integer, got null",
		},
		// A decode reads an alias inside its own anchor as null.
		"marshaled alias inside its own anchor under int tag": {
			input: rawYAML("a: &a [!!int *a]"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: scalar under the !!int tag: expected integer, got null",
		},
		"marshaled text under int tag as a key": {
			input: rawYAML("{!!int x: 1}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: scalar under the !!int tag: expected integer, got string",
		},
		"marshaled text under int tag in a sequence": {
			input: []any{1, rawYAML("!!int x")},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: scalar under the !!int tag: expected integer, got string",
		},
		"custom marshaler of text under int tag": {
			input: label("a: !!int x"),
			opts:  []encoder.Option{encoder.WithMarshalers(rawLabelMarshaler)},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: scalar under the !!int tag: expected integer, got string",
		},
		// A decode of niceyaml refuses the text, because a "," must come
		// before the second key. Go-yaml reads {a: "b c: d"}.
		"marshaled YAML with a second key in a value of a flow mapping": {
			input: rawYAML("{a: b c: d}"),
			errs:  []error{encoder.ErrEncode},
		},
		// YAML does not allow the rune "é" in a tag shorthand, and go-yaml
		// reads the tag as a local tag.
		"marshaled YAML with a malformed tag shorthand": {
			input: rawYAML("!café v"),
			errs:  []error{encoder.ErrEncode},
		},
		// A value is one node. Go-yaml's encoder writes the first document
		// and drops the second.
		"marshaled YAML of two documents": {
			input: map[string]rawYAML{"k": rawYAML(stringtest.LinesLF("a: 1", "---", "b: 2"))},
			errs:  []error{encoder.ErrEncode},
			msg: "value does not encode: marshaler YAML holds more than one document: " +
				"a document starts at line 3",
		},
		// Go-yaml's encoder writes the directive alone, which a decode of
		// niceyaml refuses.
		"marshaled YAML with a directive": {
			input: rawYAML(stringtest.LinesLF("%YAML 1.2", "---", "a: 1")),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: marshaler YAML holds a directive: %YAML at line 1",
		},
		// A decode of niceyaml refuses the line of the flow sequence left
		// of its block parent.
		"marshaled YAML with a flow line left of its block parent": {
			input: rawYAML("key: [a\n]"),
			errs:  []error{encoder.ErrEncode},
		},
		"AST with empty node under bool tag": {
			input: emptyBool,
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!bool tag",
		},
		"AST with empty node under bool tag as a map value": {
			input: map[string]any{"k": emptyBool},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!bool tag",
		},
		"AST with empty node under int tag": {
			input: emptyInt,
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!int tag",
		},
		"AST with empty node under int tag as a map value": {
			input: map[string]any{"k": emptyInt},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: empty node under the !!int tag",
		},
		"AST with text under int tag": {
			input: map[string]any{"k": textInt},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: scalar under the !!int tag: expected integer, got string",
		},
		// YAML cannot hold a string that is not UTF-8. Go-yaml writes the
		// byte as it is in a plain string or a literal block, where its
		// decoder reads it as U+FFFD. In double quotes, it writes the
		// escape \xff, which YAML reads as U+00FF.
		"string that is not UTF-8": {
			input: map[string]string{"k": "a\xff"},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: string holds the byte 0xff, which is not UTF-8",
		},
		"string that is not UTF-8 in double quotes": {
			input: map[string]string{"k": "x: \xff"},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: string holds the byte 0xff, which is not UTF-8",
		},
		"string that is not UTF-8 in a literal block": {
			input: map[string]string{"k": "\xff\n"},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: string holds the byte 0xff, which is not UTF-8",
		},
		"string that is not UTF-8 with a control character": {
			input: map[string]string{"k": "a\x01\xff"},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: string holds the byte 0xff, which is not UTF-8",
		},
		"string that is not UTF-8 at the root": {
			input: "\xff",
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: string holds the byte 0xff, which is not UTF-8",
		},
		"string that is not UTF-8 in a flow sequence": {
			input: []string{"a", "\xff"},
			opts:  []encoder.Option{encoder.WithFlow(true)},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: string holds the byte 0xff, which is not UTF-8",
		},
		"key that is not UTF-8": {
			input: map[string]int{"\xff": 1},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: string holds the byte 0xff, which is not UTF-8",
		},
		"key that is not UTF-8 in double quotes": {
			input: map[string]int{"x: \xff": 1},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: string holds the byte 0xff, which is not UTF-8",
		},
		"string that is not UTF-8 from a marshaler": {
			input: map[string]any{"k": stringMarshaler("x: \xff")},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: string holds the byte 0xff, which is not UTF-8",
		},
		"string that is not UTF-8 from a marshaler function": {
			input: map[string]any{"k": label("x: \xff")},
			opts:  []encoder.Option{encoder.WithMarshalers(labelMarshaler)},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: string holds the byte 0xff, which is not UTF-8",
		},
		// The printer writes the byte of an AST node as it writes that of a
		// Go string, and the encoder parses the printed text. So every
		// string of the parsed tree is UTF-8.
		"AST string that is not UTF-8 in double quotes": {
			input: map[string]any{"k": stringNode(token.DoubleQuoteType, "\xff")},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: string holds the byte 0xff, which is not UTF-8",
		},
		"AST string that is not UTF-8": {
			input: map[string]any{"k": stringNode(token.StringType, "\xff")},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: string holds the byte 0xff, which is not UTF-8",
		},
		"AST string that is not UTF-8 in single quotes": {
			input: map[string]any{"k": stringNode(token.SingleQuoteType, "\xff")},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: string holds the byte 0xff, which is not UTF-8",
		},
		"AST string that is not UTF-8 with a line break": {
			input: map[string]any{"k": stringNode(token.StringType, " x\n\xff")},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: string holds the byte 0xff, which is not UTF-8",
		},
		"AST string that is not UTF-8 at the root": {
			input: stringNode(token.DoubleQuoteType, "\xff"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: string holds the byte 0xff, which is not UTF-8",
		},
		"AST string that is not UTF-8 as a map key": {
			input: map[ast.Node]int{stringNode(token.DoubleQuoteType, "\xff"): 1},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: string holds the byte 0xff, which is not UTF-8",
		},
		"AST string that is not UTF-8 from a function": {
			input: label("x"),
			opts:  []encoder.Option{encoder.WithMarshalers(invalidNodeMarshaler)},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: string holds the byte 0xff, which is not UTF-8",
		},
		"AST literal block that is not UTF-8": {
			input: map[string]any{"k": blockNode("x\xff", "  x\xff")},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: string holds the byte 0xff, which is not UTF-8",
		},
		"AST literal block with a value that is not UTF-8": {
			input: map[string]any{"k": blockNode("x\xff", "  x")},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: string holds the byte 0xff, which is not UTF-8",
		},
		"AST mapping with a value that is not UTF-8": {
			input: invalidStrings("{a: X}"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: string holds the byte 0xff, which is not UTF-8",
		},
		"AST mapping with a key that is not UTF-8": {
			input: invalidStrings("X: 1"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: string holds the byte 0xff, which is not UTF-8",
		},
		"AST explicit key that is not UTF-8": {
			input: invalidStrings("? X\n: 1"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: string holds the byte 0xff, which is not UTF-8",
		},
		"AST sequence with an entry that is not UTF-8": {
			input: invalidStrings("- a\n- !!str X"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: string holds the byte 0xff, which is not UTF-8",
		},
		"AST anchor name that is not UTF-8": {
			input: invalidStrings("&X a"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: string holds the byte 0xff, which is not UTF-8",
		},
		"AST alias name that is not UTF-8": {
			input: invalidStrings("- &a 1\n- *X"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: string holds the byte 0xff, which is not UTF-8",
		},
		// Go-yaml writes a comment text byte for byte, and YAML cannot
		// hold a byte that is not UTF-8. The comment map alone decides the
		// error, so it does not match ErrEncode.
		"line comment that is not UTF-8": {
			input:    map[string]string{"k": "v"},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" x\x85y")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.k": text " x\x85y" holds the byte 0x85, which is not UTF-8`,
		},
		"line comment with the byte 0xff": {
			input:    map[string]string{"k": "v"},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" x\xffy")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.k": text " x\xffy" holds the byte 0xff, which is not UTF-8`,
		},
		"head comment that is not UTF-8": {
			input:    map[string]string{"k": "v"},
			comments: yaml.CommentMap{"$.k": {yaml.HeadComment(" a", " x\xffy")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.k": text " x\xffy" holds the byte 0xff, which is not UTF-8`,
		},
		"foot comment that is not UTF-8": {
			input:    map[string]any{"k": map[string]string{"a": "b"}},
			comments: yaml.CommentMap{"$.k": {yaml.FootComment(" x\xffy")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.k": text " x\xffy" holds the byte 0xff, which is not UTF-8`,
		},
		"comment that is not UTF-8 on a path that selects no node": {
			input:    map[string]string{"k": "v"},
			comments: yaml.CommentMap{"$.nope": {yaml.LineComment(" x\xffy")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.nope": text " x\xffy" holds the byte 0xff, which is not UTF-8`,
		},
		// Go-yaml writes a comment as "#" and its text, so the rest of a
		// text after a line break becomes YAML content. The comment map
		// alone decides the error.
		"line comment with a line feed": {
			input:    map[string]string{"k": "v"},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" x\n y")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.k": text " x\n y" holds a line break`,
		},
		"line comment with a carriage return": {
			input:    map[string]string{"k": "v"},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" x\r y")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.k": text " x\r y" holds a line break`,
		},
		"line comment with a carriage return and a line feed": {
			input:    map[string]string{"k": "v"},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" x\r\n y")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.k": text " x\r\n y" holds a line break`,
		},
		"line comment with a line break before a comment line": {
			input:    map[string]string{"k": "v"},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" x\n# y")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.k": text " x\n# y" holds a line break`,
		},
		"head comment with a line break": {
			input:    map[string]string{"k": "v"},
			comments: yaml.CommentMap{"$.k": {yaml.HeadComment(" a", " x\n y")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.k": text " x\n y" holds a line break`,
		},
		"foot comment with a line break": {
			input:    map[string]any{"k": map[string]string{"a": "b"}},
			comments: yaml.CommentMap{"$.k": {yaml.FootComment(" x\n y")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.k": text " x\n y" holds a line break`,
		},
		"line comment with a line break on a literal block": {
			input:    map[string]rawYAML{"k": "|\n  a\n  b\n"},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" x\n y")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.k": text " x\n y" holds a line break`,
		},
		"comment with a line break on a path that selects no node": {
			input:    map[string]string{"k": "v"},
			comments: yaml.CommentMap{"$.nope": {yaml.LineComment(" x\n y")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.nope": text " x\n y" holds a line break`,
		},
		// A comment does not have an escape, so YAML cannot hold a text with a
		// character outside the printable set of YAML 1.2. The comment map
		// alone decides the error.
		"line comment with a control character": {
			input:    map[string]string{"k": "v"},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" x\x01y")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.k": text " x\x01y" holds U+0001, which YAML does not allow in a comment`,
		},
		"line comment with a delete character": {
			input:    map[string]string{"k": "v"},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" x\x7fy")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.k": text " x\x7fy" holds U+007F, which YAML does not allow in a comment`,
		},
		"line comment with a null character": {
			input:    map[string]string{"k": "v"},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" x\x00y")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.k": text " x\x00y" holds U+0000, which YAML does not allow in a comment`,
		},
		"line comment with U+FFFE": {
			input:    map[string]string{"k": "v"},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" x\ufffey")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.k": text " x\ufffey" holds U+FFFE, which YAML does not allow in a comment`,
		},
		"line comment with a C1 control character": {
			input:    map[string]string{"k": "v"},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" x\u009fy")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.k": text " x\u009fy" holds U+009F, which YAML does not allow in a comment`,
		},
		"head comment with a control character": {
			input:    map[string]string{"k": "v"},
			comments: yaml.CommentMap{"$.k": {yaml.HeadComment(" x\x01y")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.k": text " x\x01y" holds U+0001, which YAML does not allow in a comment`,
		},
		"foot comment with a control character": {
			input:    map[string]any{"k": map[string]string{"a": "b"}},
			comments: yaml.CommentMap{"$.k": {yaml.FootComment(" x\x01y")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.k": text " x\x01y" holds U+0001, which YAML does not allow in a comment`,
		},
		"comment with a control character on a path that selects no node": {
			input:    map[string]string{"k": "v"},
			comments: yaml.CommentMap{"$.nope": {yaml.LineComment(" x\x01y")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.nope": text " x\x01y" holds U+0001, which YAML does not allow in a comment`,
		},
		"comment key that is not a path": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{"a": {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrInvalidPathString,
			msg:      `comment does not apply: "a": invalid path at 0: invalid path string`,
		},
		"empty comment key": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{"": {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrInvalidPathString,
			msg:      `comment does not apply: "": required '$' character at first: invalid path string`,
		},
		"comment key that ends in an index number": {
			input:    []int{1},
			comments: yaml.CommentMap{"$[0": {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrInvalidPathString,
			msg:      `comment does not apply: "$[0": unexpected end of YAML Path: invalid path string`,
		},
		"comment key that ends in an index number under a key": {
			input:    map[string][]int{"a": {1, 2}},
			comments: yaml.CommentMap{"$.a[1": {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrInvalidPathString,
		},
		"comment key that ends in an index wildcard": {
			input:    []int{1},
			comments: yaml.CommentMap{"$[*": {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrInvalidPathString,
		},
		"comment key with a bad index after an escape in a quoted step": {
			input:    map[string][]int{"a'b": {1}},
			comments: yaml.CommentMap{`$.'a\'b'[x]`: {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrInvalidPathString,
			msg:      `comment does not apply: "$.'a\\'b'[x]": invalid character 'x' at 8: invalid path string`,
		},
		"comment key with an index out of the int64 range": {
			input:    []int{1},
			comments: yaml.CommentMap{"$[99999999999999999999]": {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrInvalidPathString,
			msg: `comment does not apply: "$[99999999999999999999]": ` +
				`strconv.ParseInt: parsing "99999999999999999999": value out of range: invalid path string`,
		},
		"comment key with a key step before the root": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{`.a`: {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrInvalidPathString,
			msg:      `comment does not apply: ".a": required '$' character at first: invalid path string`,
		},
		"comment key with an index step before the root": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{`[0]`: {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrInvalidPathString,
			msg:      `comment does not apply: "[0]": required '$' character at first: invalid path string`,
		},
		"comment key with a root after a key": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{`$.a$`: {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrInvalidPathString,
			msg:      `comment does not apply: "$.a$": specified '$' after '.' character: invalid path string`,
		},
		"comment key with a wildcard key": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{`$.*`: {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrInvalidPathString,
			msg:      `comment does not apply: "$.*": specified '*' after '.' character: invalid path string`,
		},
		"comment key with a bracket after a key": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{`$.a]`: {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrInvalidPathString,
			msg:      `comment does not apply: "$.a]": specified ']' after '.' character: invalid path string`,
		},
		"comment key with a root after a quoted key": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{`$.'a'$`: {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrInvalidPathString,
			msg:      `comment does not apply: "$.'a'$": specified '$' after '.' character: invalid path string`,
		},
		"comment key with a wildcard after a quoted key": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{`$.'a'*`: {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrInvalidPathString,
			msg:      `comment does not apply: "$.'a'*": specified '*' after '.' character: invalid path string`,
		},
		"comment key with a bracket after a quoted key": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{`$.'a']`: {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrInvalidPathString,
			msg:      `comment does not apply: "$.'a']": specified ']' after '.' character: invalid path string`,
		},
		"comment key with a root after an escape in a quoted key": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{`$.'a\'b'$`: {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrInvalidPathString,
			msg:      `comment does not apply: "$.'a\\'b'$": specified '$' after '.' character: invalid path string`,
		},
		"comment key with a root in a key after an escape in a quoted step": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{`$.'a\'b'.x$`: {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrInvalidPathString,
			msg:      `comment does not apply: "$.'a\\'b'.x$": specified '$' after '.' character: invalid path string`,
		},
		"comment key with a root in a recursive step": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{`$..$`: {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrInvalidPathString,
			msg:      `comment does not apply: "$..$": specified '$' after '..' character: invalid path string`,
		},
		"comment key with a wildcard in a recursive step": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{`$..*`: {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrInvalidPathString,
			msg:      `comment does not apply: "$..*": specified '*' after '..' character: invalid path string`,
		},
		"comment key with a bracket in a recursive step": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{`$..]`: {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrInvalidPathString,
			msg:      `comment does not apply: "$..]": specified ']' after '..' character: invalid path string`,
		},
		"comment key with an empty recursive step": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{`$..`: {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrInvalidPathString,
			msg:      `comment does not apply: "$..": not found recursive selector: invalid path string`,
		},
		"comment key with a root in a key after a recursive step": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{`$..a.$`: {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrInvalidPathString,
			msg:      `comment does not apply: "$..a.$": specified '$' after '.' character: invalid path string`,
		},
		"comment key that ends after an index bracket": {
			input:    []int{1},
			comments: yaml.CommentMap{`$[`: {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrInvalidPathString,
			msg:      `comment does not apply: "$[": unexpected end of YAML Path: invalid path string`,
		},
		"comment key that ends in a dot after the root": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{`$.`: {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrInvalidPathString,
			msg:      `comment does not apply: "$.": could not find by empty key: invalid path string`,
		},
		"comment key with an empty quoted key": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{`$.''`: {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrInvalidPathString,
			msg:      `comment does not apply: "$.''": could not find by empty key: invalid path string`,
		},
		"comment key that ends in a dot after a key": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{`$.a.`: {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrInvalidPathString,
			msg:      `comment does not apply: "$.a.": could not find by empty key: invalid path string`,
		},
		"comment key with an unclosed quoted key": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{`$.'a`: {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrInvalidPathString,
			msg:      `comment does not apply: "$.'a": could not find end delimiter for key: invalid path string`,
		},
		"comment key with a letter after an index number": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{`$[0x]`: {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrInvalidPathString,
			msg:      `comment does not apply: "$[0x]": invalid character x at 3: invalid path string`,
		},
		"unknown comment position": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{"$.a": {{Texts: []string{" x"}, Position: 99}}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrUnknownCommentPositionType,
			msg:      `comment does not apply: "$.a": unknown comment position type`,
		},
		"unknown comment position under a path to a missing key": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{"$.missing": {{Texts: []string{" x"}, Position: 99}}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrUnknownCommentPositionType,
			msg:      `comment does not apply: "$.missing": unknown comment position type`,
		},
		"unknown comment position under a path to an index past the end": {
			input:    map[string][]int{"a": {1}},
			comments: yaml.CommentMap{"$.a[3]": {{Texts: []string{" x"}, Position: 99}}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrUnknownCommentPositionType,
			msg:      `comment does not apply: "$.a[3]": unknown comment position type`,
		},
		"unknown comment position on a value go-yaml cannot encode": {
			input:    make(chan int),
			comments: yaml.CommentMap{"$.a": {{Texts: []string{" x"}, Position: 99}}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrUnknownCommentPositionType,
			msg:      `comment does not apply: "$.a": unknown comment position type`,
		},
		"unknown comment position after a comment the node cannot hold": {
			input:    "x",
			comments: yaml.CommentMap{"$": {yaml.FootComment(" x"), {Texts: []string{" x"}, Position: 99}}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrUnknownCommentPositionType,
			msg:      `comment does not apply: "$": unknown comment position type`,
		},
		"unknown comment position under a quoted key": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{"$.'a'": {{Texts: []string{" x"}, Position: 99}}},
			errs:     []error{encoder.ErrComment},
			wraps:    yaml.ErrUnknownCommentPositionType,
			msg:      `comment does not apply: "$.'a'": unknown comment position type`,
		},
		"head comment under a recursive path that matches no key": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{"$..missing": {yaml.HeadComment(" x")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$..missing": unsupported comment head position for Mapping`,
		},
		"line comment under a recursive path that matches no key": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{"$..missing": {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$..missing": unsupported comment line position for Mapping`,
		},
		"foot comment under a recursive path that matches no key": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{"$..missing": {yaml.FootComment(" x")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$..missing": unsupported comment foot position for Mapping`,
		},
		"line comment under a recursive path that matches one key": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{"$..a": {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$..a": unsupported comment line position for Mapping`,
		},
		"line comment under a recursive path after a key": {
			input:    map[string]map[string]int{"a": {"b": 1}},
			comments: yaml.CommentMap{"$.a..b": {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.a..b": unsupported comment line position for Mapping`,
		},
		"head comment under a key of every item": {
			input:    map[string][]map[string]int{"items": {{"name": 1}}},
			comments: yaml.CommentMap{"$.items[*].name": {yaml.HeadComment(" x")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.items[*].name": unsupported comment head position for Mapping`,
		},
		"line comment under a key of every item": {
			input:    map[string][]map[string]int{"items": {{"name": 1}, {"name": 2}}},
			comments: yaml.CommentMap{"$.items[*].name": {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.items[*].name": unsupported comment line position for Mapping`,
		},
		"foot comment under a key of every item": {
			input:    map[string][]map[string]int{"items": {{"name": 1}}},
			comments: yaml.CommentMap{"$.items[*].name": {yaml.FootComment(" x")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.items[*].name": unsupported comment foot position for Mapping`,
		},
		"line comment under a key of every item of an empty sequence": {
			input:    map[string][]map[string]int{"items": {}},
			comments: yaml.CommentMap{"$.items[*].name": {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.items[*].name": unsupported comment line position for Mapping`,
		},
		"line comment under a key that an item does not have": {
			input:    map[string][]map[string]int{"items": {{"name": 1}, {"other": 2}}},
			comments: yaml.CommentMap{"$.items[*].name": {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.items[*].name": unsupported comment line position for Mapping`,
		},
		"line comment under an index of every item": {
			input:    map[string][][]int{"items": {{1, 2}, {3, 4}}},
			comments: yaml.CommentMap{"$.items[*][1]": {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.items[*][1]": unsupported comment line position for Mapping`,
		},
		"line comment on an empty sequence in a sequence": {
			input:    map[string]any{"a": rawYAML("[[1], []]")},
			comments: yaml.CommentMap{"$.a[1]": {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.a[1]": unsupported comment line position for Sequence`,
		},
		"line comment on an empty sequence in a flow mapping": {
			input:    map[string][]int{"a": {}},
			comments: yaml.CommentMap{"$.a": {yaml.LineComment(" x")}},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.a": unsupported comment line position for Mapping`,
		},
		"line comment on a flow sequence in a flow mapping": {
			input:    map[string][]int{"a": {1, 2}},
			comments: yaml.CommentMap{"$.a": {yaml.LineComment(" x")}},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.a": unsupported comment line position for Mapping`,
		},
		"line comment on an empty sequence in a marshaler's flow mapping": {
			input:    map[string]any{"a": rawYAML("{b: [], c: 1}")},
			comments: yaml.CommentMap{"$.a.b": {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.a.b": unsupported comment line position for Mapping`,
		},
		"line comment on a scalar in a flow mapping": {
			input:    map[string]int{"a": 1, "b": 2},
			comments: yaml.CommentMap{"$.a": {yaml.LineComment(" x")}},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.a": unsupported comment line position for Mapping`,
		},
		"line comment on a scalar in a flow sequence": {
			input:    map[string]any{"a": rawYAML("[1, 2]")},
			comments: yaml.CommentMap{"$.a[0]": {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.a[0]": unsupported comment line position for Sequence`,
		},
		"line comment on a mapping in a flow sequence": {
			input:    map[string]any{"a": rawYAML("[1, {b: 2}]")},
			comments: yaml.CommentMap{"$.a[1]": {yaml.LineComment(" x")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.a[1]": unsupported comment line position for Sequence`,
		},
		"head comment on the first pair of a nested flow mapping": {
			input:    map[string]any{"x": map[string]any{"a": 1}},
			comments: yaml.CommentMap{"$.x.a": {yaml.HeadComment(" c")}},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.x.a": unsupported comment head position for Mapping`,
		},
		"head comment on the first pair of a flow mapping in a flow sequence": {
			input:    []any{map[string]any{"a": 1}},
			comments: yaml.CommentMap{"$[0].a": {yaml.HeadComment(" c")}},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$[0].a": unsupported comment head position for Mapping`,
		},
		"head comment on the first pair of a marshaler's flow mapping": {
			input:    map[string]any{"x": rawYAML("{a: 1, b: 2}")},
			comments: yaml.CommentMap{"$.x.a": {yaml.HeadComment(" c")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.x.a": unsupported comment head position for Mapping`,
		},
		"head comment on the first pair of a flow field": {
			input:    flowField{K: map[string]any{"a": 1}},
			comments: yaml.CommentMap{"$.k.a": {yaml.HeadComment(" c")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.k.a": unsupported comment head position for Mapping`,
		},
		"head comment on a later item of a flow root sequence": {
			input:    []int{1, 2},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			comments: yaml.CommentMap{"$[1]": {yaml.HeadComment(" h")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$[1]": unsupported comment head position for Sequence`,
		},
		"head comment on an item of a flow sequence in a flow mapping": {
			input:    map[string]any{"a": []int{1}, "c": 1},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			comments: yaml.CommentMap{"$.a[0]": {yaml.HeadComment(" h")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.a[0]": unsupported comment head position for Sequence`,
		},
		"head comment on an item of a flow sequence in a flow root sequence": {
			input:    [][]int{{1}},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			comments: yaml.CommentMap{"$[0][0]": {yaml.HeadComment(" h")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$[0][0]": unsupported comment head position for Sequence`,
		},
		"head comment on an item of a marshaler's flow sequence": {
			input:    map[string]any{"a": rawYAML("[1]")},
			comments: yaml.CommentMap{"$.a[0]": {yaml.HeadComment(" h")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.a[0]": unsupported comment head position for Sequence`,
		},
		"head comment on an item of a marshaler's flow sequence in a block sequence": {
			input:    []any{rawYAML("[1]")},
			comments: yaml.CommentMap{"$[0][0]": {yaml.HeadComment(" h")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$[0][0]": unsupported comment head position for Sequence`,
		},
		"head comment on an item of a flow field": {
			input:    flowField{K: []int{1}},
			comments: yaml.CommentMap{"$.k[0]": {yaml.HeadComment(" h")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.k[0]": unsupported comment head position for Sequence`,
		},
		"foot comment on a root scalar": {
			input:    "x",
			comments: yaml.CommentMap{"$": {yaml.FootComment(" x")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$": unsupported comment foot position for String`,
		},
		"foot comment on a root sequence with a tag": {
			input:    rawYAML("!t\n- 1"),
			comments: yaml.CommentMap{"$": {yaml.FootComment(" x")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$": unsupported comment foot position for Tag`,
		},
		"head comment on a group under a root scalar": {
			input:    "x",
			comments: yaml.CommentMap{"$..a": {yaml.HeadComment(" x")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$..a": unsupported comment head position for String`,
		},
		"foot comment on the last value of a flow mapping": {
			input:    map[string]any{"a": []int{1}, "c": 1},
			comments: yaml.CommentMap{"$.c": {yaml.FootComment(" f")}},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.c": unsupported comment foot position for Mapping`,
		},
		"foot comment on a flow sequence in a flow mapping": {
			input:    map[string]any{"a": []int{1}, "c": 1},
			comments: yaml.CommentMap{"$.a": {yaml.FootComment(" f")}},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.a": unsupported comment foot position for Mapping`,
		},
		"foot comment on a value in a marshaler's flow mapping": {
			input:    map[string]any{"a": rawYAML("{b: 1}"), "c": 1},
			comments: yaml.CommentMap{"$.a.b": {yaml.FootComment(" f")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.a.b": unsupported comment foot position for Mapping`,
		},
		"foot comment on an item of a marshaler's flow sequence": {
			input:    map[string]any{"a": rawYAML("[1]"), "c": 1},
			comments: yaml.CommentMap{"$.a[0]": {yaml.FootComment(" f")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.a[0]": unsupported comment foot position for Sequence`,
		},
		"foot comment on an item of a flow sequence in a flow mapping": {
			input:    map[string]any{"a": []int{1}},
			comments: yaml.CommentMap{"$.a[0]": {yaml.FootComment(" f")}},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$.a[0]": unsupported comment foot position for Sequence`,
		},
		"foot comment on a flow root sequence": {
			input:    []int{1},
			comments: yaml.CommentMap{"$": {yaml.FootComment(" f")}},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$": unsupported comment foot position for Sequence`,
		},
		"foot comment on an item of a flow root sequence": {
			input:    []int{1},
			comments: yaml.CommentMap{"$[0]": {yaml.FootComment(" f")}},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$[0]": unsupported comment foot position for Sequence`,
		},
		"foot comment on all items of a flow root sequence": {
			input:    []int{1},
			comments: yaml.CommentMap{"$[*]": {yaml.FootComment(" f")}},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$[*]": unsupported comment foot position for Sequence`,
		},
		"foot comment on an empty root sequence": {
			input:    []int{},
			comments: yaml.CommentMap{"$": {yaml.FootComment(" f")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$": unsupported comment foot position for Sequence`,
		},
		"foot comment on all items of an empty root sequence": {
			input:    []int{},
			comments: yaml.CommentMap{"$[*]": {yaml.FootComment(" f")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$[*]": unsupported comment foot position for Sequence`,
		},
		"foot comment on a flow root mapping": {
			input:    map[string]int{"b": 2},
			comments: yaml.CommentMap{"$": {yaml.FootComment(" f")}},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$": unsupported comment foot position for Mapping`,
		},
		"foot comment on an empty root mapping": {
			input:    map[string]int{},
			comments: yaml.CommentMap{"$": {yaml.FootComment(" f")}},
			errs:     []error{encoder.ErrComment},
			msg:      `comment does not apply: "$": unsupported comment foot position for Mapping`,
		},
		"AST entry with an alias of an anchor outside it": {
			input: aliasEntry,
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: alias *x has no anchor before it",
		},
		"AST alias of an anchor outside it": {
			input: aliasEntry.Value,
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: alias *x has no anchor before it",
		},
		"AST alias of an anchor outside it as a map value": {
			input: map[string]any{"k": aliasEntry.Value},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: alias *x has no anchor before it",
		},
		"AST alias key of an anchor outside it": {
			input: aliasKeyEntries.Values[1].Value,
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: alias *x has no anchor before it",
		},
		"marshaler's YAML with an alias alone": {
			input: map[string]any{"k": rawYAML("*x")},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: alias *x has no anchor before it",
		},
		"alias before the anchor of another marshaler's YAML": {
			input: []any{rawYAML("*x"), rawYAML("&x 1")},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: alias *x has no anchor before it",
		},
		"marshaler's YAML with an alias key before its anchor": {
			input: rawYAML("? *x\n: &x a"),
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: alias *x has no anchor before it",
		},
		"marshaler's YAML whose aliases expand past the alias limit": {
			input: rawYAML(yamltest.AliasLevels(8)),
			errs:  []error{encoder.ErrEncode},
			wraps: niceyaml.ErrExcessiveAliasing,
			msg:   "value does not encode: aliases expand the document past the alias limit",
		},
		"marshaler's YAML with a named tag handle whose aliases expand past the alias limit": {
			// The check of the aliases reads a named handle that the YAML
			// does not declare, as the encoder does.
			input: rawYAML("t: !e!x 1\n" + yamltest.AliasLevels(8)),
			errs:  []error{encoder.ErrEncode},
			wraps: niceyaml.ErrExcessiveAliasing,
			msg:   "value does not encode: aliases expand the document past the alias limit",
		},
		"AST node whose aliases expand past the alias limit": {
			input: aliasLevels,
			errs:  []error{encoder.ErrEncode},
			wraps: niceyaml.ErrExcessiveAliasing,
			msg:   "value does not encode: aliases expand the document past the alias limit",
		},
		// Only the decode of the output refuses the character.
		"marshaler's YAML whose anchor holds a control character": {
			// Go-yaml's encoder writes the anchor of a marshaler as it is.
			input: map[string]any{"k": rawYAML("&a\x01 v")},
			errs:  []error{encoder.ErrEncode},
			msg:   "value does not encode: found character U+0001 that YAML does not allow",
		},
		"alias with a reference document that does not parse": {
			// Only the decode of the output refuses the reference document,
			// and the error keeps the place in that document.
			input: map[string]any{"k": rawYAML("*x")},
			opts: []encoder.Option{encoder.WithReferences(
				niceyaml.NewSourceFromString("x: &x 1\n"),
				niceyaml.NewSourceFromString("{a\n", niceyaml.WithName("broken.yaml")),
			)},
			errs: []error{encoder.ErrEncode},
			msg:  "value does not encode: broken.yaml:1:2: could not find flow map content",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			opts := slices.Concat(tc.opts, []encoder.Option{encoder.WithYAMLComments(tc.comments)})
			check := func(err error) {
				requireOnly(t, err, tc.errs...)

				// The value is at fault, not a document, and the error
				// does not bind to the text of the encode.
				assert.False(t, niceyaml.IsInvalid(err))
				assert.NotErrorAs(t, err, new(*niceyaml.SourceError))

				if tc.wraps != nil {
					require.ErrorIs(t, err, tc.wraps)
				}

				if tc.msg != "" {
					require.EqualError(t, err, tc.msg)
				}
			}

			var buf bytes.Buffer

			check(encoder.New(&buf, opts...).Encode(t.Context(), tc.input))
			assert.Empty(t, buf.String())

			got, err := encoder.Marshal(t.Context(), tc.input, opts...)
			check(err)
			assert.Nil(t, got)
		})
	}
}

// selfLinked is a struct that can point to itself.
type selfLinked struct {
	Next *selfLinked `yaml:"next,anchor=x"`
}

// selfLink returns a selfLinked that points to itself.
func selfLink() *selfLinked {
	l := &selfLinked{}
	l.Next = l

	return l
}

// selfMapping returns a mapping node that is the value of its own entry.
func selfMapping(t *testing.T) *ast.MappingNode {
	t.Helper()

	f, err := parser.ParseBytes([]byte("a: {b: 1}\n"), 0)
	require.NoError(t, err)

	m, ok := f.Docs[0].Body.(*ast.MappingNode)
	require.True(t, ok)

	m.Values[0].Value = m

	return m
}

// selfAlias returns an alias node that is its own name.
func selfAlias() *ast.AliasNode {
	n := ast.Alias(token.New("*", "*", &token.Position{Line: 1, Column: 1}))
	n.Value = n

	return n
}

// selfDirective returns a directive node that is its own argument.
func selfDirective() *ast.DirectiveNode {
	n := ast.Directive(token.New("%", "%", &token.Position{Line: 1, Column: 1}))
	n.Name = ast.String(token.New("YAML", "YAML", &token.Position{Line: 1, Column: 2}))
	n.Values = []ast.Node{n}

	return n
}

// stringNode returns a string node with the value s and a token of type
// typ, as a program builds one.
func stringNode(typ token.Type, s string) *ast.StringNode {
	tk := token.New(s, s, &token.Position{Line: 1, Column: 1})
	tk.Type = typ

	return ast.String(tk)
}

// blockNode returns a literal block without a final line break, as a
// program builds one. Its value is value, and its lines are origin.
func blockNode(value, origin string) *ast.LiteralNode {
	n := ast.Literal(token.New("|-", "|-", &token.Position{Line: 1, Column: 1}))
	n.Value = ast.String(token.New(value, origin, &token.Position{Line: 2, Column: 3}))

	return n
}

// ctxMarshaler returns the error of its context from its MarshalYAML
// method, or "x" when the context has not ended.
type ctxMarshaler struct{}

func (ctxMarshaler) MarshalYAML(ctx context.Context) (any, error) {
	err := ctx.Err()
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}

	return "x", nil
}

// cancelMarshaler ends its context with cancel in its MarshalYAML method,
// and returns "x".
type cancelMarshaler struct{ cancel context.CancelFunc }

func (m cancelMarshaler) MarshalYAML(context.Context) (any, error) {
	m.cancel()

	return "x", nil
}

func TestEncoder_Encode_contextEnded(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		// The context of the encode and the value that it encodes.
		encode func(t *testing.T) (context.Context, any)
		want   error
	}{
		"canceled": {
			encode: func(t *testing.T) (context.Context, any) {
				t.Helper()

				ctx, cancel := context.WithCancel(t.Context())
				cancel()

				return ctx, ctxMarshaler{}
			},
			want: context.Canceled,
		},
		"deadline exceeded": {
			encode: func(t *testing.T) (context.Context, any) {
				t.Helper()

				ctx, cancel := context.WithDeadline(t.Context(), time.Unix(0, 0))
				t.Cleanup(cancel)

				return ctx, ctxMarshaler{}
			},
			want: context.DeadlineExceeded,
		},
		"canceled by a marshaler": {
			// The context ends after go-yaml's encoder wrote the value,
			// and the decode of the text of the document notices it.
			encode: func(t *testing.T) (context.Context, any) {
				t.Helper()

				ctx, cancel := context.WithCancel(t.Context())
				t.Cleanup(cancel)

				return ctx, cancelMarshaler{cancel: cancel}
			},
			want: context.Canceled,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer

			ctx, v := tc.encode(t)

			err := encoder.New(&buf).Encode(ctx, map[string]any{"k": v})
			require.ErrorIs(t, err, tc.want)
			requireOnly(t, err)
			assert.NotErrorAs(t, err, new(*niceyaml.SourceError))
			assert.Empty(t, buf.String())

			ctx, v = tc.encode(t)

			got, err := encoder.Marshal(ctx, v)
			require.ErrorIs(t, err, tc.want)
			requireOnly(t, err)
			assert.NotErrorAs(t, err, new(*niceyaml.SourceError))
			assert.Nil(t, got)
		})
	}
}

// timeoutMarshaler returns the error of a context of its own from its
// MarshalYAML method, as a marshaler that fetches its value with a timeout
// does.
type timeoutMarshaler struct{}

func (timeoutMarshaler) MarshalYAML(context.Context) (any, error) {
	return nil, fmt.Errorf("fetch: %w", context.DeadlineExceeded)
}

func TestEncoder_Encode_marshalerContextError(t *testing.T) {
	t.Parallel()

	// The context of the call lives, so the value is at fault.
	var buf bytes.Buffer

	err := encoder.New(&buf).Encode(t.Context(), map[string]any{"k": timeoutMarshaler{}})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	requireOnly(t, err, encoder.ErrEncode)
	assert.Empty(t, buf.String())

	got, err := encoder.Marshal(t.Context(), timeoutMarshaler{})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	requireOnly(t, err, encoder.ErrEncode)
	assert.Nil(t, got)
}

// panicBytesYAML panics with "boom" in the MarshalYAML method of a
// [yaml.BytesMarshaler].
type panicBytesYAML struct{}

func (panicBytesYAML) MarshalYAML() ([]byte, error) {
	panic("boom")
}

// panicBytesYAMLContext panics with "boom" in the MarshalYAML method of a
// [yaml.BytesMarshalerContext].
type panicBytesYAMLContext struct{}

func (panicBytesYAMLContext) MarshalYAML(context.Context) ([]byte, error) {
	panic("boom")
}

// panicYAML panics with errPanic in the MarshalYAML method of a
// [yaml.InterfaceMarshaler].
type panicYAML struct{}

func (panicYAML) MarshalYAML() (any, error) {
	panic(errPanic)
}

// panicYAMLContext panics with errPanic in the MarshalYAML method of a
// [yaml.InterfaceMarshalerContext].
type panicYAMLContext struct{}

func (panicYAMLContext) MarshalYAML(context.Context) (any, error) {
	panic(errPanic)
}

// panicText panics with "boom" in its MarshalText method.
type panicText struct{}

func (panicText) MarshalText() ([]byte, error) {
	panic("boom")
}

// panicJSON panics with errPanic in its MarshalJSON method.
type panicJSON struct{}

func (panicJSON) MarshalJSON() ([]byte, error) {
	panic(errPanic)
}

// encodePanicYAML panics in its MarshalYAML method with the error of a
// nested encode of a channel, which matches [encoder.ErrEncode].
type encodePanicYAML struct{}

func (encodePanicYAML) MarshalYAML(ctx context.Context) (any, error) {
	_, err := encoder.Marshal(ctx, make(chan int))
	panic(err)
}

// decodePanicYAML panics in its MarshalYAML method with an error that
// matches [niceyaml.ErrDecode], as a marshaler does that panics with the
// error of a decode.
type decodePanicYAML struct{}

func (decodePanicYAML) MarshalYAML() (any, error) {
	panic(fmt.Errorf("read: %w", niceyaml.ErrDecode))
}

// syntaxPanicYAML panics in its MarshalYAML method with an error that
// matches [niceyaml.ErrSyntax], as a marshaler does that panics with the
// error of a parse.
type syntaxPanicYAML struct{}

func (syntaxPanicYAML) MarshalYAML() (any, error) {
	panic(fmt.Errorf("parse: %w", niceyaml.ErrSyntax))
}

// heldPanicYAML returns an error that holds a [niceyaml.PanicError] from
// its MarshalYAML method, as a marshaler does that runs a call that
// recovered a panic.
type heldPanicYAML struct{}

func (heldPanicYAML) MarshalYAML() (any, error) {
	return nil, fmt.Errorf("nested: %w", &niceyaml.PanicError{Value: "held", Stack: []byte("held stack")})
}

// funcInt is an int that tests write through a function of
// [encoder.CustomMarshaler].
type funcInt int

// unexportedTags is an unexported named slice that [embedsUnexported]
// embeds.
type unexportedTags []string

// embedsUnexported embeds an unexported named slice, on which go-yaml's
// encoder panics.
type embedsUnexported struct {
	unexportedTags `yaml:"tags"` //nolint:unused // Only reflect reads the field.
}

const (
	// The value that go-yaml's encoder panics with on an embedsUnexported.
	unexportedPanic = "reflect.Value.Interface: cannot return value obtained from unexported field or method"
	// The message of the error that encodePanicYAML panics with.
	chanError = "value does not encode: unknown value type chan int"
)

// panicWriter panics with errPanic on every write.
type panicWriter struct{}

func (panicWriter) Write([]byte) (int, error) {
	panic(errPanic)
}

// TestEncoder_Encode_panics checks that a panic fails the encode with an
// error that holds a [niceyaml.PanicError]. The panic comes from a
// marshaler of the value, from the encode of the value of a function of
// [encoder.CustomMarshaler], or from go-yaml's encoder. The encoder does not
// write, and its next document is its first.
func TestEncoder_Encode_panics(t *testing.T) {
	t.Parallel()

	// Under the options that withFunc returns, an encode writes each
	// funcInt through fn.
	withFunc := func(fn func(context.Context, funcInt) (any, error)) []encoder.Option {
		return []encoder.Option{encoder.WithMarshalers(encoder.CustomMarshaler(fn))}
	}

	tcs := map[string]struct {
		input any
		opts  []encoder.Option
		want  string
		// Holds the value of the PanicError that the error holds, as
		// fmt.Sprint formats it.
		panicked string
		// Holds the errors that the error matches. The error does not
		// match any other sentinel of the encoder package.
		errs []error
		// Holds the errors that the value of the panic matches and the
		// error does not.
		refused []error
		// Reports whether the context of the call ended before the call.
		canceled bool
		// Reports whether the writer panics, which the call does not
		// recover.
		writerPanics bool
	}{
		"MarshalYAML method of a BytesMarshaler": {
			input:    panicBytesYAML{},
			want:     "encoder panicked: boom",
			panicked: "boom",
		},
		"MarshalYAML method of a BytesMarshalerContext": {
			input:    []any{panicBytesYAMLContext{}},
			want:     "encoder panicked: boom",
			panicked: "boom",
		},
		"MarshalYAML method of an InterfaceMarshaler": {
			input:    map[string]any{"k": panicYAML{}},
			want:     "encoder panicked: the marshaler panics",
			panicked: "the marshaler panics",
			errs:     []error{errPanic},
		},
		"MarshalYAML method of an InterfaceMarshalerContext of a map key": {
			input:    map[panicYAMLContext]int{{}: 1},
			want:     "encoder panicked: the marshaler panics",
			panicked: "the marshaler panics",
			errs:     []error{errPanic},
		},
		"MarshalText method": {
			input:    panicText{},
			want:     "encoder panicked: boom",
			panicked: "boom",
		},
		"MarshalText method of a map key": {
			input:    map[panicText]int{{}: 1},
			want:     "encoder panicked: boom",
			panicked: "boom",
		},
		"MarshalJSON method": {
			input:    map[string]any{"k": panicJSON{}},
			opts:     []encoder.Option{encoder.WithMarshalers(encoder.JSONMarshalers(true))},
			want:     "encoder panicked: the marshaler panics",
			panicked: "the marshaler panics",
			errs:     []error{errPanic},
		},
		"MarshalJSON method of a map key": {
			input:    map[panicJSON]int{{}: 1},
			opts:     []encoder.Option{encoder.WithMarshalers(encoder.JSONMarshalers(true))},
			want:     "encoder panicked: the marshaler panics",
			panicked: "the marshaler panics",
			errs:     []error{errPanic},
		},
		"function of CustomMarshaler": {
			input:    funcInt(1),
			opts:     withFunc(func(context.Context, funcInt) (any, error) { panic("boom") }),
			want:     "encoder panicked: boom",
			panicked: "boom",
		},
		"function of CustomMarshaler of a map key": {
			input:    map[funcInt]int{1: 1},
			opts:     withFunc(func(context.Context, funcInt) (any, error) { panic(errPanic) }),
			want:     "encoder panicked: the marshaler panics",
			panicked: "the marshaler panics",
			errs:     []error{errPanic},
		},
		"value of a function of CustomMarshaler": {
			input:    []funcInt{1},
			opts:     withFunc(func(context.Context, funcInt) (any, error) { return panicYAML{}, nil }),
			want:     "encoder panicked: the marshaler panics",
			panicked: "the marshaler panics",
			errs:     []error{errPanic},
		},
		"value of a function of CustomMarshaler of a map key": {
			input:    map[funcInt]int{1: 1},
			opts:     withFunc(func(context.Context, funcInt) (any, error) { return panicText{}, nil }),
			want:     "encoder panicked: boom",
			panicked: "boom",
		},
		"unexported embedded named slice": {
			input:    embedsUnexported{unexportedTags{"a"}},
			want:     "encoder panicked: " + unexportedPanic,
			panicked: unexportedPanic,
		},
		// The error matches what the value of the panic matches.
		"MarshalYAML method that panics with an encode error": {
			input:    map[string]any{"k": encodePanicYAML{}},
			want:     "encoder panicked: " + chanError,
			panicked: chanError,
			errs:     []error{encoder.ErrEncode},
		},
		// The error does not match a decode or syntax sentinel of niceyaml.
		"MarshalYAML method that panics with a decode error": {
			input:    decodePanicYAML{},
			want:     "encoder panicked: read: value does not decode",
			panicked: "read: value does not decode",
			refused:  []error{niceyaml.ErrDecode},
		},
		"MarshalYAML method that panics with a syntax error": {
			input:    syntaxPanicYAML{},
			want:     "encoder panicked: parse: invalid YAML syntax",
			panicked: "parse: invalid YAML syntax",
			refused:  []error{niceyaml.ErrSyntax},
		},
		// The guard returns the panic as it is, without the error of the
		// context.
		"MarshalYAML method after the context ended": {
			input:    map[string]any{"k": panicYAML{}},
			want:     "encoder panicked: the marshaler panics",
			panicked: "the marshaler panics",
			errs:     []error{errPanic},
			canceled: true,
		},
		// A returned error fails the encode with ErrEncode, whatever it
		// holds.
		"MarshalYAML method that returns an error that holds a PanicError": {
			input:    heldPanicYAML{},
			want:     "value does not encode: nested: panic: held",
			panicked: "held",
			errs:     []error{encoder.ErrEncode},
		},
		// The panic of the writer reaches the caller.
		"writer that panics": {
			input:        map[string]int{"a": 1},
			writerPanics: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if tc.writerPanics {
				require.PanicsWithValue(t, errPanic, func() {
					//nolint:errcheck // The call panics before it returns.
					_ = encoder.New(panicWriter{}).Encode(t.Context(), tc.input, tc.opts...)
				})

				return
			}

			ctx := t.Context()

			if tc.canceled {
				var cancel context.CancelFunc

				ctx, cancel = context.WithCancel(ctx)
				cancel()
			}

			check := func(err error) {
				t.Helper()

				require.EqualError(t, err, tc.want)
				requireOnly(t, err, tc.errs...)

				for _, target := range tc.errs {
					require.ErrorIs(t, err, target)
				}

				assert.False(t, niceyaml.IsInvalid(err))

				p, ok := errors.AsType[*niceyaml.PanicError](err)
				require.True(t, ok)
				assert.Equal(t, tc.panicked, fmt.Sprint(p.Value))
				assert.NotEmpty(t, p.Stack)

				for _, target := range tc.refused {
					require.ErrorIs(t, p, target)
					require.NotErrorIs(t, err, target)
				}
			}

			var (
				buf bytes.Buffer
				err error
			)

			enc := encoder.New(&buf)

			require.NotPanics(t, func() { err = enc.Encode(ctx, tc.input, tc.opts...) })
			check(err)
			assert.Empty(t, buf.String())

			require.NoError(t, enc.Encode(t.Context(), map[string]int{"a": 1}))
			assert.Equal(t, "a: 1\n", buf.String(), "the next document is the first")

			var got []byte

			require.NotPanics(t, func() { got, err = encoder.Marshal(ctx, tc.input, tc.opts...) })
			check(err)
			assert.Nil(t, got)
		})
	}
}

func TestWithIndent_panicsBelowOne(t *testing.T) {
	t.Parallel()

	for _, spaces := range []int{0, -1} {
		assert.Panics(t, func() { encoder.WithIndent(spaces) }, "spaces=%d", spaces)
	}
}

func TestPretty(t *testing.T) {
	t.Parallel()

	type server struct {
		Name  string `yaml:"name"`
		Ports []int  `yaml:"ports"`
	}

	// Every want is the text prettier writes for the input, except where a
	// marshaler returned YAML.
	tcs := map[string]struct {
		input any
		want  string
	}{
		"sequence under a key": {
			input: itemList{Items: []string{"one", "two"}},
			want:  stringtest.LinesLF("items:", "  - one", "  - two"),
		},
		"root sequence": {
			input: []string{"one", "two"},
			want:  stringtest.LinesLF("- one", "- two"),
		},
		"root sequence of mappings": {
			input: []server{{Name: "a", Ports: []int{1, 2}}, {Name: "b"}},
			want: stringtest.LinesLF(
				"- name: a",
				"  ports:",
				"    - 1",
				"    - 2",
				"- name: b",
				"  ports: []",
			),
		},
		"root sequence of sequences": {
			input: [][]string{{"a", "b"}, {"c"}},
			want:  stringtest.LinesLF("- - a", "  - b", "- - c"),
		},
		"literal block in a root sequence": {
			input: []string{"one\ntwo\n"},
			want:  stringtest.LinesLF("- |", "  one", "  two"),
		},
		"literal block in a mapping in a root sequence": {
			input: []map[string]string{{"k": "one\ntwo\n"}},
			want:  stringtest.LinesLF("- k: |", "    one", "    two"),
		},
		"root sequence that a marshaler returned": {
			input: rawYAML("- a\n- b\n"),
			want:  stringtest.LinesLF("- a", "- b"),
		},
		"anchored root sequence that a marshaler returned": {
			input: rawYAML("&x\n- a\n- b\n"),
			want:  stringtest.LinesLF("&x", "- a", "- b"),
		},
		"root sequence that holds YAML a marshaler returned": {
			input: []rawYAML{"- a\n- b\n"},
			want:  stringtest.LinesLF("- - a", "  - b"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, mustEncode(t, tc.input, encoder.Pretty()))
		})
	}
}

func TestPretty_order(t *testing.T) {
	t.Parallel()

	var (
		pretty     = stringtest.LinesLF("k:", "  items:", "    - one")
		fourSpaces = stringtest.LinesLF("k:", "    items:", "        - one")
		atParent   = stringtest.LinesLF("k:", "  items:", "  - one")
	)

	tcs := map[string]struct {
		want string
		opts []encoder.Option
	}{
		"alone": {
			opts: []encoder.Option{encoder.Pretty()},
			want: pretty,
		},
		"twice": {
			opts: []encoder.Option{encoder.Pretty(), encoder.Pretty()},
			want: pretty,
		},
		"before WithIndent": {
			opts: []encoder.Option{encoder.Pretty(), encoder.WithIndent(4)},
			want: fourSpaces,
		},
		"after WithIndent": {
			opts: []encoder.Option{encoder.WithIndent(4), encoder.Pretty()},
			want: pretty,
		},
		"before WithIndentSequence": {
			opts: []encoder.Option{encoder.Pretty(), encoder.WithIndentSequence(false)},
			want: atParent,
		},
		"after WithIndentSequence": {
			opts: []encoder.Option{encoder.WithIndentSequence(false), encoder.Pretty()},
			want: pretty,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := mustEncode(t, map[string]map[string][]string{"k": {"items": {"one"}}}, tc.opts...)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestPretty_reuse(t *testing.T) {
	t.Parallel()

	pretty := encoder.Pretty()
	input := map[string][]string{"items": {"one"}}

	wide := mustEncode(t, input, pretty, encoder.WithIndent(4))
	plain := mustEncode(t, input, pretty)

	assert.Equal(t, stringtest.LinesLF("items:", "    - one"), wide)
	assert.Equal(
		t,
		stringtest.LinesLF("items:", "  - one"),
		plain,
		"an option after Pretty in one call reaches no other call",
	)
}

// TestPretty_indentOptions checks that Pretty writes what WithIndent(2)
// and WithIndentSequence(true) write in its place, before and after each
// set of other options.
func TestPretty_indentOptions(t *testing.T) {
	t.Parallel()

	type server struct {
		Name  string   `yaml:"name"`
		Note  string   `yaml:"note,omitempty"`
		Ports []int    `yaml:"ports"`
		Tags  []string `yaml:"tags,omitempty"`
	}

	inputs := map[string]any{
		"null":                       nil,
		"plain string":               "x",
		"quoted keyword":             ".inf",
		"quoted tab":                 "a\tb",
		"root sequence":              []string{"a", "b"},
		"root sequence of sequences": [][]string{{"a", "b"}, {"c"}},
		"nested mapping": map[string]any{
			"k": map[string]any{"items": []string{"one", "two"}, "n": 1},
		},
		"root sequence of mappings": []server{
			{Name: "a", Ports: []int{1, 2}, Note: "l1\nl2\n"},
			{Name: "b", Tags: []string{"x"}},
		},
		"literal block in a root sequence":      []map[string]string{{"k": "one\ntwo\n"}},
		"root sequence that a marshaler wrote":  rawYAML("- a\n- b\n"),
		"root sequence of YAML from marshalers": []rawYAML{"- a\n- b\n"},
		"YAML from a marshaler under a key":     map[string]rawYAML{"k": "x:\n  - 1\n"},
	}

	tcs := map[string]struct {
		opts []encoder.Option
	}{
		"no other option": {},
		"indent 4": {
			opts: []encoder.Option{encoder.WithIndent(4)},
		},
		"indent 1": {
			opts: []encoder.Option{encoder.WithIndent(1)},
		},
		"sequences at the parent indent": {
			opts: []encoder.Option{encoder.WithIndentSequence(false)},
		},
		"indent 3": {
			opts: []encoder.Option{encoder.WithIndent(3)},
		},
		"flow style": {
			opts: []encoder.Option{encoder.WithFlow(true)},
		},
		"literal style": {
			opts: []encoder.Option{encoder.WithLiteralBlocks(true)},
		},
		"comments": {
			opts: []encoder.Option{encoder.WithYAMLComments(yaml.CommentMap{"$": {yaml.HeadComment(" h")}})},
		},
		"indent, sequence, and block style": {
			opts: []encoder.Option{
				encoder.WithIndent(4),
				encoder.WithIndentSequence(false),
				encoder.WithFlow(false),
			},
		},
	}

	encode := func(t *testing.T, input any, opts ...encoder.Option) (string, string) {
		t.Helper()

		var (
			buf bytes.Buffer
			msg string
		)

		err := encoder.New(&buf, opts...).Encode(t.Context(), input)
		if err != nil {
			msg = err.Error()
		}

		return buf.String(), msg
	}

	pretty := []encoder.Option{encoder.Pretty()}
	indentOptions := []encoder.Option{encoder.WithIndent(2), encoder.WithIndentSequence(true)}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for inputName, input := range inputs {
				want, wantErr := encode(t, input, slices.Concat(indentOptions, tc.opts)...)
				got, gotErr := encode(t, input, slices.Concat(pretty, tc.opts)...)

				assert.Equal(t, want, got, "%s, with Pretty first", inputName)
				assert.Equal(t, wantErr, gotErr, "%s, with Pretty first", inputName)

				want, wantErr = encode(t, input, slices.Concat(tc.opts, indentOptions)...)
				got, gotErr = encode(t, input, slices.Concat(tc.opts, pretty)...)

				assert.Equal(t, want, got, "%s, with Pretty last", inputName)
				assert.Equal(t, wantErr, gotErr, "%s, with Pretty last", inputName)
			}
		})
	}
}

func TestWithIndentSequence(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input  any
		want   string
		indent int
		seq    bool
	}{
		"root sequence": {
			input:  []string{"a"},
			indent: 2,
			want:   "- a\n",
		},
		"indented root sequence": {
			input:  []string{"a"},
			indent: 2,
			seq:    true,
			want:   "- a\n",
		},
		"sequence under a key": {
			input:  []map[string][]string{{"k": {"a"}}},
			indent: 2,
			want:   stringtest.LinesLF("- k:", "  - a"),
		},
		"indented sequence under a key": {
			input:  []map[string][]string{{"k": {"a"}}},
			indent: 2,
			seq:    true,
			want:   stringtest.LinesLF("- k:", "    - a"),
		},
		"indented sequence under a key at indent 4": {
			input:  []map[string][]string{{"k": {"a"}}},
			indent: 4,
			seq:    true,
			want:   stringtest.LinesLF("- k:", "      - a"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := mustEncode(t, tc.input, encoder.WithIndent(tc.indent), encoder.WithIndentSequence(tc.seq))
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestWithFlow(t *testing.T) {
	t.Parallel()

	input := map[string]any{"a": map[string]any{"b": []any{1, 2}}}
	marshaled := map[string]any{"k": rawYAML("x: [1, 2]\ny:\n  z: 1\n")}
	jsonMarshaled := map[string]any{"k": jsonText{v: map[string]any{"a": []int{1, 2}, "b": map[string]int{"c": 1}}}}
	jsonMarshalers := encoder.WithMarshalers(encoder.JSONMarshalers(true))

	tcs := map[string]struct {
		input any
		opts  []encoder.Option
		want  string
	}{
		"default": {
			input: input,
			want:  stringtest.LinesLF("a:", "  b:", "  - 1", "  - 2"),
		},
		"flow": {
			input: input,
			opts:  []encoder.Option{encoder.WithFlow(true)},
			want:  "{a: {b: [1, 2]}}\n",
		},
		"block": {
			input: input,
			opts:  []encoder.Option{encoder.WithFlow(false)},
			want:  stringtest.LinesLF("a:", "  b:", "  - 1", "  - 2"),
		},
		"block after flow": {
			input: input,
			opts:  []encoder.Option{encoder.WithFlow(true), encoder.WithFlow(false)},
			want:  stringtest.LinesLF("a:", "  b:", "  - 1", "  - 2"),
		},
		"marshaler styles under default": {
			input: marshaled,
			want:  stringtest.LinesLF("k:", "  x: [1, 2]", "  y:", "    z: 1"),
		},
		"marshaler styles under flow": {
			input: marshaled,
			opts:  []encoder.Option{encoder.WithFlow(true)},
			want:  "{k: {x: [1, 2], y: {z: 1}}}\n",
		},
		"JSON marshaler styles under default": {
			input: jsonMarshaled,
			opts:  []encoder.Option{jsonMarshalers},
			want:  stringtest.LinesLF("k:", "  a:", "  - 1", "  - 2", "  b:", "    c: 1"),
		},
		"JSON marshaler styles under flow": {
			input: jsonMarshaled,
			opts:  []encoder.Option{jsonMarshalers, encoder.WithFlow(true)},
			want:  "{k: {a: [1, 2], b: {c: 1}}}\n",
		},
		"JSON marshaler in flow sequence": {
			input: map[string]any{
				"k": []any{jsonText{v: map[string]any{"a": []string{"x"}, "b": map[string]int{"c": 1}}}},
			},
			opts: []encoder.Option{jsonMarshalers, encoder.WithFlow(true)},
			want: "{k: [{a: [x], b: {c: 1}}]}\n",
		},
		"JSON marshaler in flow field under default": {
			input: flowField{K: map[string]any{"m": jsonMarshaled["k"]}},
			opts:  []encoder.Option{jsonMarshalers},
			want:  "k: {m: {a: [1, 2], b: {c: 1}}}\n",
		},
		// Go-yaml writes "{x:\n  b: 2}", which reads back as {x: "b: 2"}.
		"MapItem in flow mapping": {
			input: map[string]any{"x": yaml.MapItem{Key: "b", Value: 2}},
			opts:  []encoder.Option{encoder.WithFlow(true)},
			want:  "{x: {b: 2}}\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := mustEncode(t, tc.input, tc.opts...)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestWithLiteralBlocks(t *testing.T) {
	t.Parallel()

	input := map[string]string{"s": "a: b\nc", "t": "a\nb"}

	tcs := map[string]struct {
		opts []encoder.Option
		want string
	}{
		"default": {
			want: stringtest.LinesLF(`s: "a: b\nc"`, "t: |-", "  a", "  b"),
		},
		"literal blocks": {
			opts: []encoder.Option{encoder.WithLiteralBlocks(true)},
			want: stringtest.LinesLF("s: |-", "  a: b", "  c", "t: |-", "  a", "  b"),
		},
		"default after literal blocks": {
			opts: []encoder.Option{encoder.WithLiteralBlocks(true), encoder.WithLiteralBlocks(false)},
			want: stringtest.LinesLF(`s: "a: b\nc"`, "t: |-", "  a", "  b"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := mustEncode(t, input, tc.opts...)
			assert.Equal(t, tc.want, got)
		})
	}
}

// omitted holds the values for the tests of the options that leave out
// fields:
//
//   - a zero number
//   - an empty slice that is not nil
//   - an array of length zero
//   - an array whose element is zero
//   - a zero time
//   - a struct whose fields are all zero
//   - a struct with one field that is not zero, an unexported one
//   - a string
type omitted struct {
	T time.Time     `yaml:"t"`
	N int           `yaml:"num"`
	L []int         `yaml:"l"`
	R [0]int        `yaml:"r"`
	W [1]int        `yaml:"w"`
	E omittedPart   `yaml:"e"`
	H omittedHidden `yaml:"h"`
	S string        `yaml:"s"`
}

// omittedPart is a struct field of [omitted].
type omittedPart struct {
	A int `yaml:"a"`
}

// omittedHidden is a struct field of [omitted] with an unexported field.
type omittedHidden struct {
	A int `yaml:"a"`
	//nolint:unused // The encoder does not read unexported fields, so the code never reads b.
	b int
}

func TestWithOmitEmpty(t *testing.T) {
	t.Parallel()

	input := omitted{L: []int{}, H: omittedHidden{b: 1}, S: "x"}
	all := stringtest.LinesLF(
		"t: 0001-01-01T00:00:00Z", "num: 0", "l: []", "r: []", "w:", "- 0", "e:", "  a: 0", "h:", "  a: 0", "s: x",
	)

	tcs := map[string]struct {
		opts []encoder.Option
		want string
	}{
		"default": {
			want: all,
		},
		"omit empty": {
			opts: []encoder.Option{encoder.WithOmitEmpty(true)},
			want: stringtest.LinesLF("t: 0001-01-01T00:00:00Z", "r: []", "w:", "- 0", "e: {}", "h: {}", "s: x"),
		},
		"default after omit empty": {
			opts: []encoder.Option{encoder.WithOmitEmpty(true), encoder.WithOmitEmpty(false)},
			want: all,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := mustEncode(t, input, tc.opts...)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestWithOmitZero(t *testing.T) {
	t.Parallel()

	input := omitted{L: []int{}, H: omittedHidden{b: 1}, S: "x"}
	all := stringtest.LinesLF(
		"t: 0001-01-01T00:00:00Z", "num: 0", "l: []", "r: []", "w:", "- 0", "e:", "  a: 0", "h:", "  a: 0", "s: x",
	)

	tcs := map[string]struct {
		opts []encoder.Option
		want string
	}{
		"default": {
			want: all,
		},
		"omit zero": {
			opts: []encoder.Option{encoder.WithOmitZero(true)},
			want: stringtest.LinesLF("l: []", "r: []", "w:", "- 0", "s: x"),
		},
		"default after omit zero": {
			opts: []encoder.Option{encoder.WithOmitZero(true), encoder.WithOmitZero(false)},
			want: all,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := mustEncode(t, input, tc.opts...)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestWithReferences(t *testing.T) {
	t.Parallel()

	ref := niceyaml.NewSourceFromString("base: &base {port: 80}\n")
	app := niceyaml.NewSourceFromString("server: *base\n", niceyaml.WithReferences(ref))
	// Outer reads the anchor of ref through its own reference documents.
	outer := niceyaml.NewSourceFromString("other: 1\n", niceyaml.WithReferences(ref))
	unrelated := niceyaml.NewSourceFromString("x: &x 1\n")
	scalar := niceyaml.NewSourceFromString("base: &base x\n")
	// The anchor of empty does not hold any content, so its alias reads as
	// null.
	empty := niceyaml.NewSourceFromString("base: &base\nother: 1\n")
	// The anchor of taggedText holds text under an int tag.
	taggedText := niceyaml.NewSourceFromString("base: &base !!int x\n")
	// The anchor of wrapped holds a string tag over an alias of a mapping.
	wrapped := niceyaml.NewSourceFromString("base: &base {port: 80}\nwrapped: &wrapped !!str *base\n")
	// The anchor of merged holds a sequence on a merge key with a mapping
	// under a string tag.
	merged := niceyaml.NewSourceFromString("<<: &base [!!str {port: 80}]\n")
	// The anchor of deep holds a sequence under a string tag below its top
	// level.
	deep := niceyaml.NewSourceFromString("base: &base {port: !!str [80]}\n")
	// The anchor of base holds an alias of the sequence on a merge key
	// with a mapping under a string tag.
	mergedAlias := niceyaml.NewSourceFromString("<<: &n [!!str {a: 1}]\nbase: &base {k: *n}\n")
	// The anchor of entry holds a sequence with a mapping that holds a
	// sequence under a string tag.
	entry := niceyaml.NewSourceFromString("s: &base [{port: !!str [80]}]\n")
	// The anchor of base holds a sequence with an alias of a sequence with
	// a mapping under a string tag.
	nested := niceyaml.NewSourceFromString("p: &p [!!str {a: 1}]\nbase: &base [*p]\n")
	// The anchor of merges holds a mapping under a string tag on a merge
	// key, which a decode merges.
	merges := niceyaml.NewSourceFromString("base: &base {<<: !!str {port: 80}}\n")
	// The anchor of base holds a merge key with an alias of a mapping
	// under a string tag, which a decode merges.
	mergesAlias := niceyaml.NewSourceFromString("n: &n !!str {port: 80}\nbase: &base {<<: *n}\n")
	// The anchors of tagFirstSeq, tagFirstMap, and tagFirstText come after
	// a tag, which an alias of each reads too.
	tagFirstSeq := niceyaml.NewSourceFromString("base: !!str &base [1]\n")
	tagFirstMap := niceyaml.NewSourceFromString("base: !!str &base {port: 80}\n")
	tagFirstText := niceyaml.NewSourceFromString("base: !!int &base x\n")
	// The anchor of seqSeq holds a sequence of a sequence.
	seqSeq := niceyaml.NewSourceFromString("s: &base [[1]]\n")
	// The anchor of seqScalar holds a sequence of a scalar.
	seqScalar := niceyaml.NewSourceFromString("s: &base [1]\n")
	// The anchor of mergesScalar holds a mapping with a scalar on a merge
	// key.
	mergesScalar := niceyaml.NewSourceFromString("base: &base {<<: 1}\n")
	// The anchor of selfMap holds an alias of itself.
	selfMap := niceyaml.NewSourceFromString("base: &base {k: *base}\n")
	// The anchor of selfSeq holds an alias of itself.
	selfSeq := niceyaml.NewSourceFromString("base: &base [*base]\n")
	// The anchors of aliasLoopBase and aliasLoopNext hold aliases that
	// loop through each other.
	aliasLoopBase := niceyaml.NewSourceFromString("base: &base {k: *next}\n")
	aliasLoopNext := niceyaml.NewSourceFromString("next: &next {k: *base}\n")
	// The anchor of mergeLoop holds a merge key that loops back to it.
	mergeLoop := niceyaml.NewSourceFromString("base: &base {<<: [*base]}\n")
	// The anchors of loopBase and loopNext hold merge keys that loop
	// through each other.
	loopBase := niceyaml.NewSourceFromString("base: &base {<<: *next}\n")
	loopNext := niceyaml.NewSourceFromString("next: &next {<<: *base}\n")
	// The anchor of base lies inside an anchor that a merge key in base
	// enters.
	loopInner := niceyaml.NewSourceFromString("outer: &outer {x: &base {<<: *outer}}\n")
	// The anchor of loopBeside holds a merge key that loops back to it,
	// beside the anchor of base.
	loopBeside := niceyaml.NewSourceFromString("base: &base {port: 80}\nloop: &loop {<<: *loop}\n")

	appFile, err := app.File()
	require.NoError(t, err)

	appBody := appFile.Docs[0].Body

	// The caller changes the slice after it passed it, and the option
	// keeps its Sources.
	refs := []*niceyaml.Source{ref}
	copied := encoder.WithReferences(refs...)
	refs[0] = unrelated

	tcs := map[string]struct {
		input any
		opts  []encoder.Option
		// Holds the reference documents of the decode of the output, or
		// nil for ref.
		refs []*niceyaml.Source
		// Holds the message of the error, or "" for a nil error.
		err  string
		want string
	}{
		"AST alias of a reference anchor": {
			input: appBody,
			opts:  []encoder.Option{encoder.WithReferences(ref)},
			want:  "server: *base\n",
		},
		"AST alias of a reference anchor without the option": {
			input: appBody,
			err:   "value does not encode: alias *base has no anchor before it",
		},
		"marshaler's YAML with an alias of a reference anchor": {
			input: map[string]any{"server": rawYAML("*base")},
			opts:  []encoder.Option{encoder.WithReferences(ref)},
			want:  "server: *base\n",
		},
		"marshaler's YAML with an alias of a reference anchor without the option": {
			input: map[string]any{"server": rawYAML("*base")},
			err:   "value does not encode: alias *base has no anchor before it",
		},
		"marshaler's YAML with an alias of a reference anchor under a string tag": {
			input: map[string]any{"server": rawYAML("!!str *base")},
			opts:  []encoder.Option{encoder.WithReferences(ref)},
			err:   "value does not encode: mapping under the !!str tag",
		},
		"marshaler's YAML with an alias of a reference scalar under an int tag": {
			input: map[string]any{"server": rawYAML("!!int *base")},
			opts:  []encoder.Option{encoder.WithReferences(scalar)},
			err:   "value does not encode: scalar under the !!int tag: expected integer, got string",
		},
		"marshaler's YAML with an alias of an empty reference anchor under an int tag": {
			input: map[string]any{"server": rawYAML("!!int *base")},
			opts:  []encoder.Option{encoder.WithReferences(empty)},
			err:   "value does not encode: scalar under the !!int tag: expected integer, got null",
		},
		"marshaler's YAML with an alias of a reference anchor that holds text under an int tag": {
			input: map[string]any{"server": rawYAML("*base")},
			opts:  []encoder.Option{encoder.WithReferences(taggedText)},
			err:   "value does not encode: scalar under the !!int tag: expected integer, got string",
		},
		// A null tag does not read the value below it, so the error names
		// the int tag of the reference.
		"marshaler's YAML with a null tag over an alias of a reference anchor that holds text under an int tag": {
			input: map[string]any{"server": rawYAML("!!null *base")},
			opts:  []encoder.Option{encoder.WithReferences(taggedText)},
			err:   "value does not encode: scalar under the !!int tag: expected integer, got string",
		},
		"marshaler's YAML with an alias of a reference anchor that holds a string tag": {
			input: map[string]any{"server": rawYAML("*wrapped")},
			opts:  []encoder.Option{encoder.WithReferences(wrapped)},
			err:   "value does not encode: mapping under the !!str tag",
		},
		"marshaler's YAML with an alias of a reference sequence on a merge key with a mapping under a string tag": {
			input: map[string]any{"server": rawYAML("*base")},
			opts:  []encoder.Option{encoder.WithReferences(merged)},
			err:   "value does not encode: mapping under the !!str tag",
		},
		"marshaler's YAML with an alias of a reference anchor that holds a sequence under a string tag below its top level": {
			input: map[string]any{"server": rawYAML("*base")},
			opts:  []encoder.Option{encoder.WithReferences(deep)},
			err:   "value does not encode: sequence under the !!str tag",
		},
		"marshaler's YAML that merges a reference anchor that holds a sequence under a string tag below its top level": {
			input: map[string]any{"server": rawYAML("{<<: *base}")},
			opts:  []encoder.Option{encoder.WithReferences(deep)},
			err:   "value does not encode: sequence under the !!str tag",
		},
		"marshaler's YAML with an alias of a reference anchor that holds an alias of a merged sequence": {
			input: map[string]any{"server": rawYAML("*base")},
			opts:  []encoder.Option{encoder.WithReferences(mergedAlias)},
			err:   "value does not encode: mapping under the !!str tag",
		},
		"marshaler's YAML with an alias of a reference sequence with an entry that holds a sequence under a string tag": {
			input: map[string]any{"server": rawYAML("*base")},
			opts:  []encoder.Option{encoder.WithReferences(entry)},
			err:   "value does not encode: sequence under the !!str tag",
		},
		"marshaler's YAML with an alias of a reference sequence with an alias of a sequence with a mapping under a string tag": {
			input: map[string]any{"server": rawYAML("*base")},
			opts:  []encoder.Option{encoder.WithReferences(nested)},
			err:   "value does not encode: mapping under the !!str tag",
		},
		"marshaler's YAML with an alias of a reference anchor that merges a mapping under a string tag": {
			input: map[string]any{"server": rawYAML("*base")},
			opts:  []encoder.Option{encoder.WithReferences(merges)},
			refs:  []*niceyaml.Source{merges},
			want:  "server: *base\n",
		},
		"marshaler's YAML with an alias of a reference anchor that merges an alias of a mapping under a string tag": {
			input: map[string]any{"server": rawYAML("*base")},
			opts:  []encoder.Option{encoder.WithReferences(mergesAlias)},
			refs:  []*niceyaml.Source{mergesAlias},
			want:  "server: *base\n",
		},
		"marshaler's YAML that merges a reference sequence with a mapping under a string tag": {
			input: map[string]any{"server": rawYAML("{<<: *base}")},
			opts:  []encoder.Option{encoder.WithReferences(merged)},
			refs:  []*niceyaml.Source{merged},
			want:  "server: {<<: *base}\n",
		},
		"marshaler's YAML with an alias of a reference anchor after a string tag over a sequence": {
			input: map[string]any{"server": rawYAML("*base")},
			opts:  []encoder.Option{encoder.WithReferences(tagFirstSeq)},
			err:   "value does not encode: sequence under the !!str tag",
		},
		"marshaler's YAML with an alias of a reference anchor after a string tag over a mapping": {
			input: map[string]any{"server": rawYAML("*base")},
			opts:  []encoder.Option{encoder.WithReferences(tagFirstMap)},
			err:   "value does not encode: mapping under the !!str tag",
		},
		"marshaled AST with an alias of a reference anchor after a string tag over a mapping": {
			input: yamltest.FirstDocument(t, "server: *base\n").AST(),
			opts:  []encoder.Option{encoder.WithReferences(tagFirstMap)},
			err:   "value does not encode: mapping under the !!str tag",
		},
		"marshaler's YAML with an alias of a reference anchor after an int tag over text": {
			input: map[string]any{"server": rawYAML("*base")},
			opts:  []encoder.Option{encoder.WithReferences(tagFirstText)},
			err:   "value does not encode: scalar under the !!int tag: expected integer, got string",
		},
		// A merge skips the tags above the mapping that it reads.
		"marshaler's YAML that merges a reference anchor after a string tag over a mapping": {
			input: map[string]any{"server": rawYAML("{<<: *base}")},
			opts:  []encoder.Option{encoder.WithReferences(tagFirstMap)},
			refs:  []*niceyaml.Source{tagFirstMap},
			want:  "server: {<<: *base}\n",
		},
		"marshaler's YAML that merges a reference sequence of a sequence": {
			input: map[string]any{"server": rawYAML("{<<: *base}")},
			opts:  []encoder.Option{encoder.WithReferences(seqSeq)},
			err:   "value does not encode: merge key reads a sequence with a sequence entry, not a mapping",
		},
		"marshaler's YAML that merges a reference sequence of a scalar": {
			input: map[string]any{"server": rawYAML("{<<: *base}")},
			opts:  []encoder.Option{encoder.WithReferences(seqScalar)},
			err:   "value does not encode: merge key reads a sequence with a scalar entry, not a mapping",
		},
		"marshaler's YAML with an alias of a reference anchor with a scalar on a merge key": {
			input: map[string]any{"server": rawYAML("*base")},
			opts:  []encoder.Option{encoder.WithReferences(mergesScalar)},
			err:   "value does not encode: merge key reads a scalar, not a mapping",
		},
		"marshaler's YAML that merges a reference anchor with a scalar on a merge key": {
			input: map[string]any{"server": rawYAML("{<<: *base}")},
			opts:  []encoder.Option{encoder.WithReferences(mergesScalar)},
			err:   "value does not encode: merge key reads a scalar, not a mapping",
		},
		"marshaler's YAML that merges a reference anchor with a merge key that loops back to it": {
			input: map[string]any{"server": rawYAML("{<<: *base}")},
			opts:  []encoder.Option{encoder.WithReferences(mergeLoop)},
			err:   "value does not encode: merge key loops back to anchor base",
		},
		"marshaler's YAML with an alias of a reference anchor with a merge key that loops back to it": {
			input: map[string]any{"server": rawYAML("*base")},
			opts:  []encoder.Option{encoder.WithReferences(mergeLoop)},
			err:   "value does not encode: merge key loops back to anchor base",
		},
		"marshaler's YAML that merges reference anchors whose merge keys loop": {
			input: map[string]any{"server": rawYAML("{<<: *base}")},
			opts:  []encoder.Option{encoder.WithReferences(loopBase, loopNext)},
			err:   "value does not encode: merge key loops back to anchor base",
		},
		"marshaler's YAML with an alias of a reference anchor inside an anchor that its merge key enters": {
			input: map[string]any{"server": rawYAML("*base")},
			opts:  []encoder.Option{encoder.WithReferences(loopInner)},
			err:   "value does not encode: merge key loops back to anchor outer",
		},
		// The decode does not read the anchor of loop.
		"marshaler's YAML that merges a reference mapping beside an anchor with a merge key that loops": {
			input: map[string]any{"server": rawYAML("{<<: *base}")},
			opts:  []encoder.Option{encoder.WithReferences(loopBeside)},
			refs:  []*niceyaml.Source{loopBeside},
			want:  "server: {<<: *base}\n",
		},
		"marshaler's YAML that merges a reference mapping": {
			input: map[string]any{"server": rawYAML("{<<: *base}")},
			opts:  []encoder.Option{encoder.WithReferences(ref)},
			want:  "server: {<<: *base}\n",
		},
		// A decode weighs an alias of a reference anchor that loops back
		// to its own name past the alias limit.
		"marshaler's YAML with an alias of a reference anchor that holds an alias of itself": {
			input: map[string]any{"server": rawYAML("*base")},
			opts:  []encoder.Option{encoder.WithReferences(selfMap)},
			err:   "value does not encode: aliases expand the document past the alias limit",
		},
		"marshaler's YAML with an alias of a reference sequence that holds an alias of itself": {
			input: map[string]any{"server": rawYAML("*base")},
			opts:  []encoder.Option{encoder.WithReferences(selfSeq)},
			err:   "value does not encode: aliases expand the document past the alias limit",
		},
		"marshaler's YAML that merges a reference anchor that holds an alias of itself": {
			input: map[string]any{"server": rawYAML("{<<: *base}")},
			opts:  []encoder.Option{encoder.WithReferences(selfMap)},
			err:   "value does not encode: aliases expand the document past the alias limit",
		},
		"marshaler's YAML with an alias of reference anchors whose aliases loop": {
			input: map[string]any{"server": rawYAML("*base")},
			opts:  []encoder.Option{encoder.WithReferences(aliasLoopBase, aliasLoopNext)},
			err:   "value does not encode: aliases expand the document past the alias limit",
		},
		// A later reference document hides an earlier one.
		"marshaler's YAML with an alias under a string tag of a later reference document": {
			input: map[string]any{"server": rawYAML("!!str *base")},
			opts:  []encoder.Option{encoder.WithReferences(scalar, ref)},
			err:   "value does not encode: mapping under the !!str tag",
		},
		"alias that no reference document defines": {
			input: rawYAML("*nope"),
			opts:  []encoder.Option{encoder.WithReferences(ref)},
			err:   "value does not encode: alias *nope has no anchor before it",
		},
		"anchor of a reference document of a reference document": {
			input: map[string]any{"server": rawYAML("*base")},
			opts:  []encoder.Option{encoder.WithReferences(outer)},
			want:  "server: *base\n",
		},
		"nil Source": {
			input: map[string]any{"server": rawYAML("*base")},
			opts:  []encoder.Option{encoder.WithReferences(nil, ref)},
			want:  "server: *base\n",
		},
		"nil Source alone": {
			input: map[string]any{"server": rawYAML("*base")},
			opts:  []encoder.Option{encoder.WithReferences(nil)},
			err:   "value does not encode: alias *base has no anchor before it",
		},
		"reference documents of earlier options": {
			input: map[string]any{"server": rawYAML("*base")},
			opts:  []encoder.Option{encoder.WithReferences(ref), encoder.WithReferences(unrelated)},
			want:  "server: *base\n",
		},
		"slice changed after the call": {
			input: map[string]any{"server": rawYAML("*base")},
			opts:  []encoder.Option{copied},
			want:  "server: *base\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer

			err := encoder.New(&buf).Encode(t.Context(), tc.input, tc.opts...)
			if tc.err != "" {
				require.ErrorIs(t, err, encoder.ErrEncode)
				require.EqualError(t, err, tc.err)
				assert.Empty(t, buf.String())

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, buf.String())

			var got map[string]map[string]int

			refs := tc.refs
			if refs == nil {
				refs = []*niceyaml.Source{ref}
			}

			out := niceyaml.NewSourceFromString(buf.String(), niceyaml.WithReferences(refs...))
			require.NoError(t, out.DecodeInto(t.Context(), &got))
			assert.Equal(t, map[string]map[string]int{"server": {"port": 80}}, got)
		})
	}
}

func TestWithAliasLimit(t *testing.T) {
	t.Parallel()

	levels := yamltest.AliasLevels(8)
	// The Source of unlimited turns the alias limit off.
	unlimited := yamltest.FirstDocument(t, levels, niceyaml.WithAliasLimit(false))
	// The anchor of selfMap holds an alias of itself.
	selfMap := niceyaml.NewSourceFromString("base: &base {k: *base}\n")

	tcs := map[string]struct {
		input any
		// The options of New.
		newOpts []encoder.Option
		// The options of Encode.
		opts []encoder.Option
		want string
		err  error
	}{
		"AST node of a Source with the limit off, by default": {
			input: unlimited.AST(),
			err:   niceyaml.ErrExcessiveAliasing,
		},
		"AST node of a Source with the limit off, with the setting of the Source": {
			input: unlimited.AST(),
			opts:  []encoder.Option{encoder.WithAliasLimit(unlimited.Source().LimitsAliases())},
			want:  levels,
		},
		"AST node with the limit on": {
			input: unlimited.AST(),
			opts:  []encoder.Option{encoder.WithAliasLimit(true)},
			err:   niceyaml.ErrExcessiveAliasing,
		},
		"marshaler's YAML with the limit off": {
			input: rawYAML(levels),
			opts:  []encoder.Option{encoder.WithAliasLimit(false)},
			want:  levels,
		},
		"marshaler's YAML with the limit off in New": {
			input:   rawYAML(levels),
			newOpts: []encoder.Option{encoder.WithAliasLimit(false)},
			want:    levels,
		},
		"marshaler's YAML with the limit off in New and on in Encode": {
			input:   rawYAML(levels),
			newOpts: []encoder.Option{encoder.WithAliasLimit(false)},
			opts:    []encoder.Option{encoder.WithAliasLimit(true)},
			err:     niceyaml.ErrExcessiveAliasing,
		},
		"alias of a reference anchor that holds an alias of itself, with the limit off": {
			input: map[string]any{"server": rawYAML("*base")},
			opts:  []encoder.Option{encoder.WithReferences(selfMap), encoder.WithAliasLimit(false)},
			want:  "server: *base\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer

			err := encoder.New(&buf, tc.newOpts...).Encode(t.Context(), tc.input, tc.opts...)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				require.ErrorIs(t, err, encoder.ErrEncode)
				assert.Empty(t, buf.String())

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, buf.String())
		})
	}
}

// TestEncoder_Encode_aliasOfCustomMarshaler checks that an alias that a
// function of [encoder.CustomMarshaler] writes reads the anchor of the
// YAML of another marshaler before it.
func TestEncoder_Encode_aliasOfCustomMarshaler(t *testing.T) {
	t.Parallel()

	aliasMarshaler := encoder.CustomMarshaler(func(_ context.Context, l label) (any, error) {
		return rawYAML(l), nil
	})

	got := mustEncode(t, []any{rawYAML("&x 1"), label("*x")}, encoder.WithMarshalers(aliasMarshaler))
	assert.Equal(t, stringtest.LinesLF("- &x 1", "- *x"), got)
}

func TestWithAutoInt(t *testing.T) {
	t.Parallel()

	input := map[string]float64{"f": 1, "g": 1.5, "h": 1e6}

	tcs := map[string]struct {
		opts []encoder.Option
		want string
	}{
		"default": {
			want: stringtest.LinesLF("f: 1.0", "g: 1.5", "h: 1.0e+06"),
		},
		"auto int": {
			opts: []encoder.Option{encoder.WithAutoInt(true)},
			want: stringtest.LinesLF("f: 1", "g: 1.5", "h: 1.0e+06"),
		},
		"default after auto int": {
			opts: []encoder.Option{encoder.WithAutoInt(true), encoder.WithAutoInt(false)},
			want: stringtest.LinesLF("f: 1.0", "g: 1.5", "h: 1.0e+06"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := mustEncode(t, input, tc.opts...)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestWithYAMLComments(t *testing.T) {
	t.Parallel()

	s := &shared{Name: "x"}
	explicitKey := yamltest.FirstDocument(t, "? a\n: c\n").AST()
	collectionKey, ok := yamltest.FirstDocument(t, "? [a]\n: 1\n").AST().(*ast.MappingNode)
	require.True(t, ok)

	taggedKey, ok := yamltest.FirstDocument(t, "!!str a: 1\n").AST().(*ast.MappingNode)
	require.True(t, ok)

	tcs := map[string]struct {
		input    any
		comments yaml.CommentMap
		want     string
		opts     []encoder.Option
	}{
		"line comment on a root sequence": {
			input:    []string{"x"},
			comments: yaml.CommentMap{"$": {yaml.LineComment(" x")}},
			want:     "# x\n- x\n",
		},
		"line comment on a sequence in a sequence": {
			input:    []any{[]any{1}, 1},
			comments: yaml.CommentMap{"$[0]": {yaml.LineComment(" l")}},
			want:     "- # l\n  - 1\n- 1\n",
		},
		"line comment on every item of a root sequence": {
			input:    []int{1, 2},
			comments: yaml.CommentMap{"$[*]": {yaml.LineComment(" l")}},
			want:     "# l\n- 1\n- 2\n",
		},
		"head and line comment on a root sequence": {
			input:    []int{1},
			comments: yaml.CommentMap{"$": {yaml.HeadComment(" h"), yaml.LineComment(" l")}},
			want:     "# h\n# l\n- 1\n",
		},
		"line comment on an empty root sequence": {
			input:    []int{},
			comments: yaml.CommentMap{"$": {yaml.LineComment(" l")}},
			want:     "[] # l\n",
		},
		"line comment on an empty sequence in a block sequence": {
			input:    []any{[]any{}, 1},
			comments: yaml.CommentMap{"$[0]": {yaml.LineComment(" l")}},
			want:     "- [] # l\n- 1\n",
		},
		// The encoder gives the "[" of a flow sequence the column of its key,
		// but the printer writes the "[" on the line of the key. So the entry
		// below the comment keeps its column.
		"head comment in a nested mapping of a flow sequence": {
			input:    flowField{K: []map[string]any{{"x": map[string]int{"g": 1, "h": 2}}}},
			comments: yaml.CommentMap{"$.k[0].x.h": {yaml.HeadComment(" c")}},
			want:     "k: [{x: {g: 1, # c\n  h: 2}}]\n",
		},
		"head comment in a mapping of a flow sequence": {
			input:    flowField{K: []map[string]int{{"g": 1, "h": 2}}},
			comments: yaml.CommentMap{"$.k[0].h": {yaml.HeadComment(" c")}},
			want:     "k: [{g: 1, # c\n  h: 2}]\n",
		},
		"line comment on a root flow sequence": {
			input:    []int{1, 2},
			comments: yaml.CommentMap{"$": {yaml.LineComment(" l")}},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			want:     "[1, 2] # l\n",
		},
		"line comment on an empty sequence in a block sequence under a key": {
			input:    map[string]any{"a": []any{[]any{}}},
			comments: yaml.CommentMap{"$.a[0]": {yaml.LineComment(" l")}},
			want:     "a:\n- [] # l\n",
		},
		"line comment on a raw root flow sequence": {
			input:    rawYAML("[1, 2]"),
			comments: yaml.CommentMap{"$": {yaml.LineComment(" l")}},
			want:     "[1, 2] # l\n",
		},
		"line comment on a raw flow sequence in a block sequence": {
			input:    []any{rawYAML("[1, 2]"), 3},
			comments: yaml.CommentMap{"$[0]": {yaml.LineComment(" l")}},
			want:     "- [1, 2] # l\n- 3\n",
		},
		"line comment on every item of an empty root sequence": {
			input:    []int{},
			comments: yaml.CommentMap{"$[*]": {yaml.LineComment(" l")}},
			want:     "[] # l\n",
		},
		"head, line, and foot comments": {
			input: map[string]any{"a": 1, "b": map[string]any{"c": "x"}},
			comments: yaml.CommentMap{
				"$.a":   {yaml.HeadComment(" head a"), yaml.LineComment(" line a")},
				"$.b.c": {yaml.LineComment(" line c")},
				"$.b":   {yaml.FootComment(" foot b")},
			},
			want: stringtest.LinesLF(
				"# head a",
				"a: 1 # line a",
				"b:",
				"  c: x # line c",
				"# foot b",
			),
		},
		// The encoder refuses a byte that is not UTF-8 and a line break ("\n"
		// or "\r") in a text. But U+0085, a tab, and a byte order mark reach
		// the output.
		"comments with UTF-8 characters": {
			input: map[string]string{"k": "v"},
			comments: yaml.CommentMap{
				"$.k": {yaml.HeadComment(" x\u0085y"), yaml.LineComment(" x\ty\ufeff")},
			},
			want: stringtest.LinesLF("# x\u0085y", "k: v # x\ty\ufeff"),
		},
		// YAML 1.2 allows a tab, U+0085, U+2028, U+2029, and a byte order
		// mark in a text, so the encoder writes each in a comment.
		"line comment with tab": {
			input:    map[string]string{"k": "v"},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" x\ty")}},
			want:     "k: v # x\ty\n",
		},
		"line comment with U+0085": {
			input:    map[string]string{"k": "v"},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" x\u0085y")}},
			want:     "k: v # x\u0085y\n",
		},
		"line comment with U+2028": {
			input:    map[string]string{"k": "v"},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" x\u2028y")}},
			want:     "k: v # x\u2028y\n",
		},
		"line comment with U+2029": {
			input:    map[string]string{"k": "v"},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" x\u2029y")}},
			want:     "k: v # x\u2029y\n",
		},
		"line comment with a byte order mark": {
			input:    map[string]string{"k": "v"},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" x\ufeffy")}},
			want:     "k: v # x\ufeffy\n",
		},
		// A comment of more than one line takes one text per line.
		"line comment of two texts": {
			input: map[string]string{"k": "v"},
			comments: yaml.CommentMap{
				"$.k": {{Texts: []string{" x", " y"}, Position: yaml.CommentLinePosition}},
			},
			want: stringtest.LinesLF("k: v # x", "# y"),
		},
		// Each later text of a line comment starts at the column of the
		// key of its entry, or of the block collection below that key.
		"line comment of two texts on a nested key": {
			input:    map[string]map[string]int{"a": {"b": 1}},
			comments: yaml.CommentMap{"$.a.b": {{Texts: []string{" x", " y"}, Position: yaml.CommentLinePosition}}},
			want:     stringtest.LinesLF("a:", "  b: 1 # x", "  # y"),
		},
		"line comment of three texts on a nested key above a later key": {
			input: map[string]map[string]int{"a": {"b": 1, "c": 2}},
			comments: yaml.CommentMap{
				"$.a.b": {{Texts: []string{" x", " y", " z"}, Position: yaml.CommentLinePosition}},
			},
			want: stringtest.LinesLF("a:", "  b: 1 # x", "  # y", "  # z", "  c: 2"),
		},
		"line comment of two texts on a key of a mapping in a sequence item": {
			input:    []map[string]map[string]int{{"x": {"a": 1, "b": 2}}},
			comments: yaml.CommentMap{"$[0].x.a": {{Texts: []string{" x", " y"}, Position: yaml.CommentLinePosition}}},
			want:     stringtest.LinesLF("- x:", "    a: 1 # x", "    # y", "    b: 2"),
		},
		"line comment of two texts on a nested tagged scalar": {
			input:    map[string]rawYAML{"a": "b: !!str x"},
			comments: yaml.CommentMap{"$.a.b": {{Texts: []string{" x", " y"}, Position: yaml.CommentLinePosition}}},
			want:     stringtest.LinesLF("a:", "  b: !!str x # x", "  # y"),
		},
		"line comment of two texts on a nested alias": {
			input:    map[string]rawYAML{"a": "x: &y 1\nb: *y"},
			comments: yaml.CommentMap{"$.a.b": {{Texts: []string{" x", " y"}, Position: yaml.CommentLinePosition}}},
			want:     stringtest.LinesLF("a:", "  x: &y 1", "  b: *y # x", "  # y"),
		},
		"line comment of two texts on a nested anchored scalar": {
			input:    map[string]rawYAML{"a": "b: &y 1\nc: *y"},
			comments: yaml.CommentMap{"$.a.b": {{Texts: []string{" x", " y"}, Position: yaml.CommentLinePosition}}},
			want:     stringtest.LinesLF("a:", "  b: &y 1 # x", "  # y", "  c: *y"),
		},
		"line comment of two texts on a key of a mapping in an indented sequence item": {
			input:    map[string][]map[string]int{"k": {{"a": 1, "b": 2}}},
			opts:     []encoder.Option{encoder.WithIndentSequence(true)},
			comments: yaml.CommentMap{"$.k[0].a": {{Texts: []string{" x", " y"}, Position: yaml.CommentLinePosition}}},
			want:     stringtest.LinesLF("k:", "  - a: 1 # x", "    # y", "    b: 2"),
		},
		"line comment of two texts on a nested flow sequence": {
			input:    map[string]rawYAML{"a": "b: [1]"},
			comments: yaml.CommentMap{"$.a.b": {{Texts: []string{" x", " y"}, Position: yaml.CommentLinePosition}}},
			want:     stringtest.LinesLF("a:", "  b: [1] # x", "  # y"),
		},
		"line comment of two texts on a nested block sequence": {
			input:    map[string]map[string][]int{"a": {"b": {1}}},
			comments: yaml.CommentMap{"$.a.b": {{Texts: []string{" x", " y"}, Position: yaml.CommentLinePosition}}},
			want:     stringtest.LinesLF("a:", "  b: # x", "  # y", "  - 1"),
		},
		"line comment of two texts on an indented nested block sequence": {
			input:    map[string]map[string][]int{"a": {"b": {1}}},
			opts:     []encoder.Option{encoder.WithIndentSequence(true)},
			comments: yaml.CommentMap{"$.a.b": {{Texts: []string{" x", " y"}, Position: yaml.CommentLinePosition}}},
			want:     stringtest.LinesLF("a:", "  b: # x", "    # y", "    - 1"),
		},
		// The head comment of b follows the anchored value of a scalar tag
		// that go-yaml reserves.
		"head comment after an anchored flow mapping under a string tag on a merge key": {
			input:    yaml.MapSlice{{Key: "a", Value: rawYAML("<<: !!str &k {x: 1}")}, {Key: "b", Value: 2}},
			comments: yaml.CommentMap{"$.b": {yaml.HeadComment(" h")}},
			want:     stringtest.LinesLF("a:", "  <<: !!str &k {x: 1}", "# h", "b: 2"),
		},
		// The encoder drops the comment line of the marshaler's YAML, and it
		// writes the head comment of the map above the second entry.
		"head comment after a marshaled anchored flow mapping under a string tag on a merge key before a sequence entry": {
			input:    rawYAML(stringtest.LinesLF("- <<: !!str &k {x: 1}", "# c", "- 2")),
			comments: yaml.CommentMap{"$[1]": {yaml.HeadComment(" h")}},
			want:     stringtest.LinesLF("- <<: !!str &k {x: 1}", "# h", "- 2"),
		},
		"line comment under a quoted key with escaped quotes": {
			input:    map[string]any{"m": map[string]any{"'x'": map[string]any{"k": "v"}}},
			comments: yaml.CommentMap{`$.m.'\'\'x\'\''.k`: {yaml.LineComment(" line")}},
			want:     stringtest.LinesLF("m:", `  "'x'":`, "    k: v # line"),
		},
		"line comment on an item under a quoted key with an escaped quote": {
			input:    map[string][]string{"a'b": {"x", "y"}},
			comments: yaml.CommentMap{`$.'a\'b'[0]`: {yaml.LineComment(" line")}},
			want:     stringtest.LinesLF("a'b:", "- x # line", `- "y"`),
		},
		"line comment under a quoted key with an escaped backslash": {
			input:    map[string]any{`a\b`: map[string]any{"k": "v"}},
			comments: yaml.CommentMap{`$.'a\\b'.k`: {yaml.LineComment(" line")}},
			want:     stringtest.LinesLF(`"a\\b":`, "  k: v # line"),
		},
		"line comment on the path of the go-yaml path example": {
			input:    map[string]any{"foo": map[string]any{"bar.baz's value": map[string]any{"hoge": 1}}},
			comments: yaml.CommentMap{`$.foo.'bar.baz\'s value'.hoge`: {yaml.LineComment(" line")}},
			want:     stringtest.LinesLF("foo:", "  bar.baz's value:", "    hoge: 1 # line"),
		},
		"line comment on a quoted keyword": {
			input:    map[string]string{"k": ".inf"},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" not a float")}},
			want:     stringtest.LinesLF(`k: ".inf" # not a float`),
		},
		"line comment on a quoted CRLF string": {
			input:    map[string]string{"k": "x\r\ny"},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" two lines")}},
			want:     stringtest.LinesLF(`k: "x\r\ny" # two lines`),
		},
		"line comment on a mapping": {
			input:    map[string]any{"b": map[string]any{"c": "x"}},
			comments: yaml.CommentMap{"$.b": {yaml.LineComment(" nested")}},
			want:     stringtest.LinesLF("b: # nested", "  c: x"),
		},
		"line comment on a block sequence": {
			input:    map[string][]string{"items": {"one"}},
			comments: yaml.CommentMap{"$.items": {yaml.LineComment(" list")}},
			want:     stringtest.LinesLF("items: # list", "- one"),
		},
		"line comment on a map item": {
			input:    map[string]any{"a": yaml.MapItem{Key: "b", Value: "c"}},
			comments: yaml.CommentMap{"$.a": {yaml.LineComment(" lc")}},
			want:     stringtest.LinesLF("a: # lc", "  b: c"),
		},
		"line comment on a map item in a map item": {
			input:    map[string]any{"a": yaml.MapItem{Key: "b", Value: yaml.MapItem{Key: "c", Value: "d"}}},
			comments: yaml.CommentMap{"$.a.b": {yaml.LineComment(" lc")}},
			want:     stringtest.LinesLF("a:", "  b: # lc", "    c: d"),
		},
		"line comment on an empty sequence": {
			input:    map[string][]string{"items": {}},
			comments: yaml.CommentMap{"$.items": {yaml.LineComment(" list")}},
			want:     "items: [] # list\n",
		},
		"line comment on a flow sequence": {
			input:    map[string]any{"items": rawYAML("[1, 2]")},
			comments: yaml.CommentMap{"$.items": {yaml.LineComment(" list")}},
			want:     "items: [1, 2] # list\n",
		},
		"line comment on a flow mapping": {
			input:    map[string]any{"a": rawYAML("{b: [], c: 1}")},
			comments: yaml.CommentMap{"$.a": {yaml.LineComment(" x")}},
			want:     "a: {b: [], c: 1} # x\n",
		},
		"line comment on a root flow mapping": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{"$": {yaml.LineComment(" x")}},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			want:     "{a: 1} # x\n",
		},
		"line comment on a root block mapping": {
			input:    map[string]int{"a": 1, "b": 2},
			comments: yaml.CommentMap{"$": {yaml.LineComment(" l")}},
			want:     stringtest.LinesLF("# l", "a: 1", "b: 2"),
		},
		"line comment on an empty root mapping": {
			input:    map[string]int{},
			comments: yaml.CommentMap{"$": {yaml.LineComment(" l")}},
			want:     "{} # l\n",
		},
		"line comment on a root scalar": {
			input:    "x",
			comments: yaml.CommentMap{"$": {yaml.LineComment(" root")}},
			want:     "x # root\n",
		},
		// The printer writes the comment of a scalar after the value, so
		// the encoder writes the head comment of the root above the text.
		"head comment on a root scalar": {
			input:    "x",
			comments: yaml.CommentMap{"$": {yaml.HeadComment(" h")}},
			want:     stringtest.LinesLF("# h", "x"),
		},
		"head comment on a root integer": {
			input:    1,
			comments: yaml.CommentMap{"$": {yaml.HeadComment(" h")}},
			want:     stringtest.LinesLF("# h", "1"),
		},
		"head comment on a root null": {
			input:    nil,
			comments: yaml.CommentMap{"$": {yaml.HeadComment(" h")}},
			want:     stringtest.LinesLF("# h", "null"),
		},
		"head comment on a root block scalar": {
			input:    "a\nb",
			comments: yaml.CommentMap{"$": {yaml.HeadComment(" h")}},
			want:     stringtest.LinesLF("# h", "|-", "  a", "  b"),
		},
		"head comment on a marshaled root scalar with a tag": {
			input:    rawYAML("!t x"),
			comments: yaml.CommentMap{"$": {yaml.HeadComment(" h")}},
			want:     stringtest.LinesLF("# h", "!t x"),
		},
		"head comment on a marshaled root scalar with an anchor": {
			input:    rawYAML("&a x"),
			comments: yaml.CommentMap{"$": {yaml.HeadComment(" h")}},
			want:     stringtest.LinesLF("# h", "&a x"),
		},
		"head comment on a marshaled root mapping with a tag": {
			input:    rawYAML("!t\na: 1"),
			comments: yaml.CommentMap{"$": {yaml.HeadComment(" h")}},
			want:     stringtest.LinesLF("# h", "!t", "a: 1"),
		},
		"head comment on a marshaled root mapping with an anchor": {
			input:    rawYAML("&a\na: 1"),
			comments: yaml.CommentMap{"$": {yaml.HeadComment(" h")}},
			want:     stringtest.LinesLF("# h", "&a", "a: 1"),
		},
		"head comment of two lines on a root scalar": {
			input:    "x",
			comments: yaml.CommentMap{"$": {yaml.HeadComment(" h1", " h2")}},
			want:     stringtest.LinesLF("# h1", "# h2", "x"),
		},
		"head and line comment on a root scalar": {
			input:    "x",
			comments: yaml.CommentMap{"$": {yaml.HeadComment(" h"), yaml.LineComment(" l")}},
			want:     stringtest.LinesLF("# h", "x # l"),
		},
		"line and head comment on a root scalar": {
			input:    "x",
			comments: yaml.CommentMap{"$": {yaml.LineComment(" l"), yaml.HeadComment(" h")}},
			want:     stringtest.LinesLF("# h", "x # l"),
		},
		"line comment on a marshaled block at the root": {
			input:    literalBlock("a\nb"),
			comments: yaml.CommentMap{"$": {yaml.LineComment(" root")}},
			want:     stringtest.LinesLF("|- # root", "  a", "  b"),
		},
		"line comment on a marshaled block under a key": {
			input:    map[string]literalBlock{"k": "a\nb"},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" two lines")}},
			want:     stringtest.LinesLF("k: |- # two lines", "  a", "  b"),
		},
		"head comment on a marshaled explicit key": {
			input:    map[string]rawYAML{"k": "? a\n: c\n"},
			comments: yaml.CommentMap{"$.k.a": {yaml.HeadComment(" hc")}},
			want:     stringtest.LinesLF("k:", "  # hc", "  a: c"),
		},
		"line comment on a marshaled explicit key": {
			input:    map[string]rawYAML{"k": "? a\n: c\nb: d\n"},
			comments: yaml.CommentMap{"$.k.a": {yaml.LineComment(" lc")}},
			want:     stringtest.LinesLF("k:", "  a: c # lc", "  b: d"),
		},
		// The array key writes as an explicit collection key, and Encode
		// skips a path to such a key.
		"line comment on an array key": {
			input:    map[string]map[[1]string]int{"m": {{"a"}: 1}},
			comments: yaml.CommentMap{"$.m.'[a]'": {yaml.LineComment(" c")}},
			want:     stringtest.LinesLF("m:", "  ? [a]", "  : 1"),
		},
		// The step "?" names the key "?", also when that key is an explicit
		// key of a flow mapping. It does not name another explicit key.
		"line comments under a missing question mark key of a marshaled collection key": {
			input: rawYAML("? - 1\n: - 2\n"),
			comments: yaml.CommentMap{
				"$.?":    {yaml.LineComment(" c")},
				"$.?[0]": {yaml.LineComment(" d")},
			},
			want: stringtest.LinesLF("? ", "  - 1", ":", "  - 2"),
		},
		"line comment under a missing question mark key of a lone AST entry": {
			input:    collectionKey.Values[0],
			comments: yaml.CommentMap{"$.?": {yaml.LineComment(" c")}},
			want:     stringtest.LinesLF("? [a]", ": 1"),
		},
		"line comment under a tagged key of a lone AST entry": {
			input:    taggedKey.Values[0],
			comments: yaml.CommentMap{"$.a": {yaml.LineComment(" c")}},
			want:     "!!str a: 1 # c\n",
		},
		"line comment under the tag of a key": {
			input:    rawYAML("!!str a: 1"),
			comments: yaml.CommentMap{"$.!!str": {yaml.LineComment(" c")}},
			want:     "!!str a: 1\n",
		},
		"line comment under an alias key of a reference document": {
			input:    rawYAML("*x : 1"),
			comments: yaml.CommentMap{"$.a": {yaml.LineComment(" c")}},
			opts:     []encoder.Option{encoder.WithReferences(niceyaml.NewSourceFromString("x: &x a\n"))},
			want:     "*x : 1 # c\n",
		},
		"line comment under an alias key whose anchor holds the alias": {
			input:    rawYAML("a: &a !t *a\n*a : 1"),
			comments: yaml.CommentMap{"$.null": {yaml.LineComment(" c")}},
			want:     stringtest.LinesLF("a: &a !t *a", "*a : 1 # c"),
		},
		"line comments under keys that hold a collection": {
			input: rawYAML("x: &x [a]\n*x : 1\n? !!seq [b]\n: 2\n"),
			comments: yaml.CommentMap{
				"$.'[a]'": {yaml.LineComment(" c")},
				"$.'[b]'": {yaml.LineComment(" d")},
			},
			want: stringtest.LinesLF("x: &x [a]", "*x : 1", "? !!seq [b]", ": 2"),
		},
		"line comment of two texts under a tagged key above a sequence": {
			input:    rawYAML("!!str a:\n  - 1"),
			comments: yaml.CommentMap{"$.a": {yaml.LineComment(" c"), yaml.LineComment(" d")}},
			want:     stringtest.LinesLF("!!str a: # c", "  # d", "  - 1"),
		},
		"head comment on a missing question mark key of a flow mapping": {
			input:    rawYAML("k: {b: 1, ? a : 1}"),
			comments: yaml.CommentMap{"$.k.?": {yaml.HeadComment(" c")}},
			want:     "k: {b: 1, ? a: 1}\n",
		},
		"head comment on an explicit question mark key of a flow mapping": {
			input:    rawYAML("k: {? [a] : 1, ? '?' : 2}"),
			comments: yaml.CommentMap{"$.k.?": {yaml.HeadComment(" c")}},
			want:     stringtest.LinesLF("k: {? [a]: 1, # c", "               ? '?': 2}"),
		},
		"head comment on an explicit question mark key with a tag in a flow mapping": {
			input:    rawYAML("k: {b: 1, ? !!str '?' : 2}"),
			comments: yaml.CommentMap{"$.k.?": {yaml.HeadComment(" c")}},
			want:     stringtest.LinesLF("k: {b: 1, # c", "          ? !!str '?': 2}"),
		},
		"head comment on an explicit question mark key with an anchor in a flow mapping": {
			input:    rawYAML("k: {b: 1, ? &x '?' : 2}"),
			comments: yaml.CommentMap{"$.k.?": {yaml.HeadComment(" c")}},
			want:     stringtest.LinesLF("k: {b: 1, # c", "          ? &x '?': 2}"),
		},
		"line comment on a mapping below a blank line": {
			input:    rawYAML("k:\n\n  a: 1\n"),
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" c")}},
			want:     stringtest.LinesLF("k:", "  # c", "", "  a: 1"),
		},
		"line comment on a mapping below a blank line in a sequence": {
			input:    rawYAML("- k:\n\n    a: 1\n"),
			comments: yaml.CommentMap{"$[0].k": {yaml.LineComment(" c")}},
			want:     stringtest.LinesLF("- k:", "    # c", "", "    a: 1"),
		},
		"line comment of two texts on a mapping below a blank line in a sequence": {
			input: rawYAML("- k:\n\n    a: 1\n"),
			comments: yaml.CommentMap{
				"$[0].k": {{Texts: []string{" x", " y"}, Position: yaml.CommentLinePosition}},
			},
			want: stringtest.LinesLF("- k:", "    # x", "    # y", "", "    a: 1"),
		},
		"line comment on a mapping below a blank line in a nested sequence": {
			input:    rawYAML("- - k:\n\n      a: 1\n"),
			comments: yaml.CommentMap{"$[0][0].k": {yaml.LineComment(" c")}},
			want:     stringtest.LinesLF("- - k:", "      # c", "", "      a: 1"),
		},
		"line comment on an item below a blank line in a nested sequence": {
			input:    rawYAML("- k:\n\n    -\n\n      a: 1\n"),
			comments: yaml.CommentMap{"$[0].k[0]": {yaml.LineComment(" c")}},
			want:     stringtest.LinesLF("- k:", "    - # c", "", "      a: 1"),
		},
		"line comment on a mapping above a blank line and an explicit key": {
			input:    rawYAML("- k:\n\n    ? [a]\n    : 1\n"),
			comments: yaml.CommentMap{"$[0].k": {yaml.LineComment(" c")}},
			want:     stringtest.LinesLF("- k:", "    # c", "", "    ? [a]", "    : 1"),
		},
		"line and head comment on a mapping below a blank line in a sequence": {
			input: rawYAML("- k:\n\n    a: 1\n"),
			comments: yaml.CommentMap{
				"$[0].k":   {yaml.LineComment(" c")},
				"$[0].k.a": {yaml.HeadComment(" h")},
			},
			want: stringtest.LinesLF("- k:", "    # c", "    # h", "", "    a: 1"),
		},
		// The printer writes a comment without texts as a blank line.
		"line comment on a mapping above a head comment without texts": {
			input: rawYAML("- k:\n    a: 1\n"),
			comments: yaml.CommentMap{
				"$[0].k":   {yaml.LineComment(" c")},
				"$[0].k.a": {yaml.HeadComment()},
			},
			want: stringtest.LinesLF("- k:", "    # c", "    a: 1"),
		},
		"line comment on an explicit key in an AST node": {
			input:    map[string]any{"k": explicitKey},
			comments: yaml.CommentMap{"$.k.a": {yaml.LineComment(" lc")}},
			want:     stringtest.LinesLF("k:", "  a: c # lc"),
		},
		"line comment on a marshaled block with a final line break": {
			input:    map[string]rawYAML{"k": "|\n  a\n  b\n"},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" clip")}},
			want:     stringtest.LinesLF("k: | # clip", "  a", "  b"),
		},
		"line comment of two texts on a marshaled block": {
			input:    map[string]rawYAML{"k": "|\n  a\n  b\n"},
			comments: yaml.CommentMap{"$.k": {{Texts: []string{" x", " y"}, Position: yaml.CommentLinePosition}}},
			want:     stringtest.LinesLF(`k: "a\nb\n" # x`, "# y"),
		},
		"line comment of two texts on a marshaled block in a root sequence": {
			input:    []rawYAML{"|\n  a\n  b\n"},
			comments: yaml.CommentMap{"$[0]": {{Texts: []string{" x", " y"}, Position: yaml.CommentLinePosition}}},
			want:     stringtest.LinesLF(`- "a\nb\n" # x`, "  # y"),
		},
		"line comment of two texts on a block in an AST node": {
			input:    map[string]any{"k": yamltest.FirstDocument(t, "a: |\n  b\n").AST()},
			comments: yaml.CommentMap{"$.k.a": {{Texts: []string{" x", " y"}, Position: yaml.CommentLinePosition}}},
			want:     stringtest.LinesLF("k:", `  a: "b\n" # x`, "  # y"),
		},
		"line comment of two texts on a block in an AST sequence": {
			input:    map[string]any{"k": yamltest.FirstDocument(t, "- |\n  b\n").AST()},
			comments: yaml.CommentMap{"$.k[0]": {{Texts: []string{" x", " y"}, Position: yaml.CommentLinePosition}}},
			want:     stringtest.LinesLF("k:", `- "b\n" # x`, "  # y"),
		},
		"line comment on a marshaled block that keeps its final line breaks": {
			input:    map[string]rawYAML{"k": "|+\n  a\n  b\n\n"},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" keep")}},
			want:     `k: "a\nb\n\n" # keep` + "\n",
		},
		"line comment on a marshaled block under an indent of four": {
			input:    map[string]map[string]literalBlock{"a": {"k": "a\nb"}},
			comments: yaml.CommentMap{"$.a.k": {yaml.LineComment(" four")}},
			opts:     []encoder.Option{encoder.WithIndent(4)},
			want:     stringtest.LinesLF("a:", "    k: |- # four", "        a", "        b"),
		},
		"line comment on a marshaled block under a nested key": {
			input:    map[string]map[string]literalBlock{"a": {"k": "a\nb"}},
			comments: yaml.CommentMap{"$.a.k": {yaml.LineComment(" two lines")}},
			want:     stringtest.LinesLF("a:", "  k: |- # two lines", "    a", "    b"),
		},
		"line comment on a marshaled block in a sequence": {
			input:    map[string][]literalBlock{"a": {"a\nb", "c\nd"}},
			comments: yaml.CommentMap{"$.a[0]": {yaml.LineComment(" first")}},
			want:     stringtest.LinesLF("a:", "- |- # first", "  a", "  b", "- |-", "  c", "  d"),
		},
		"line comment on a marshaled block in an indented sequence": {
			input:    map[string][]literalBlock{"a": {"a\nb", "c\nd"}},
			comments: yaml.CommentMap{"$.a[1]": {yaml.LineComment(" second")}},
			opts:     []encoder.Option{encoder.WithIndentSequence(true)},
			want:     stringtest.LinesLF("a:", "  - |-", "    a", "    b", "  - |- # second", "    c", "    d"),
		},
		"line comment on a marshaled block in a root sequence": {
			input:    []literalBlock{"a\nb"},
			comments: yaml.CommentMap{"$[0]": {yaml.LineComment(" first")}},
			want:     stringtest.LinesLF("- |- # first", "  a", "  b"),
		},
		"line comment on a marshaled block of one line": {
			input:    map[string]literalBlock{"k": "a"},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" one line")}},
			want:     "k: a # one line\n",
		},
		"line comment on a scalar with a tag": {
			input:    map[string]rawYAML{"k": "!!str x"},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" c")}},
			want:     "k: !!str x # c\n",
		},
		"line comment on a scalar with an anchor": {
			input:    map[string]rawYAML{"k": "&a x"},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" c")}},
			want:     "k: &a x # c\n",
		},
		"line comment on a scalar with an anchor and a tag": {
			input:    map[string]rawYAML{"k": "&a !!str x"},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" c")}},
			want:     "k: &a !!str x # c\n",
		},
		"line comment on a field with the anchor option": {
			input: struct {
				A string `yaml:"a,anchor"`
			}{A: "x"},
			comments: yaml.CommentMap{"$.a": {yaml.LineComment(" c")}},
			want:     "a: &a x # c\n",
		},
		"line comment on an empty sequence field with the anchor option": {
			input: struct {
				A []string `yaml:"a,anchor"`
			}{A: []string{}},
			comments: yaml.CommentMap{"$.a": {yaml.LineComment(" c")}},
			want:     "a: &a [] # c\n",
		},
		"line comment on an empty mapping field with the anchor option": {
			input: struct {
				A map[string]int `yaml:"a,anchor"`
			}{A: map[string]int{}},
			comments: yaml.CommentMap{"$.a": {yaml.LineComment(" c")}},
			want:     "a: &a {} # c\n",
		},
		"line comment on a null with an anchor": {
			input:    map[string]rawYAML{"k": "&a null"},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" c")}},
			want:     "k: &a null # c\n",
		},
		"line comment on a scalar with a tag in a sequence": {
			input:    []taggedString{"x", "y"},
			comments: yaml.CommentMap{"$[1]": {yaml.LineComment(" c")}},
			want:     stringtest.LinesLF("- !!str x", "- !!str y # c"),
		},
		"line comment on a root scalar with a tag": {
			input:    taggedString("x"),
			comments: yaml.CommentMap{"$": {yaml.LineComment(" c")}},
			want:     "!!str x # c\n",
		},
		"line comment on a flow sequence with a tag": {
			input:    map[string]rawYAML{"k": "!!seq [1, 2]"},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" c")}},
			want:     "k: !!seq [1, 2] # c\n",
		},
		"line comment on a flow mapping with an anchor": {
			input:    map[string]rawYAML{"k": "&a {b: 1}"},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" c")}},
			want:     "k: &a {b: 1} # c\n",
		},
		"line comment on a marshaled block with a tag": {
			input:    map[string]taggedLiteralBlock{"k": "a\nb"},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" c")}},
			want:     stringtest.LinesLF("k: !!str |- # c", "  a", "  b"),
		},
		"line comment on a marshaled block with an anchor": {
			input:    map[string]anchoredLiteralBlock{"k": "a\nb"},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" c")}},
			want:     stringtest.LinesLF("k: &k |- # c", "  a", "  b"),
		},
		"line comment on a mapping with a tag": {
			input: map[string]any{"a": taggedMapping{}, "b": 1},
			comments: yaml.CommentMap{
				"$.a": {yaml.LineComment(" x")},
				"$.b": {yaml.LineComment(" one")},
			},
			want: stringtest.LinesLF("a: !custom", "  name: x", "b: 1 # one"),
		},
		"line comment on a mapping with an anchor": {
			input:    anchoredDoc{A: &shared{Name: "x"}},
			comments: yaml.CommentMap{"$.a": {yaml.LineComment(" x")}},
			want:     stringtest.LinesLF("a: &a", "  name: x"),
		},
		"line comment on a sequence with an anchor": {
			input:    map[string]rawYAML{"a": "&s\n- 1\n"},
			comments: yaml.CommentMap{"$.a": {yaml.LineComment(" x")}},
			want:     stringtest.LinesLF("a: &s", "- 1"),
		},
		"line comment on a root mapping with a tag": {
			input:    taggedMapping{},
			comments: yaml.CommentMap{"$": {yaml.LineComment(" x")}},
			want:     stringtest.LinesLF("!custom", "name: x"),
		},
		"line comment on an alias": {
			input:    aliasedDoc{A: s, B: s},
			comments: yaml.CommentMap{"$.b": {yaml.LineComment(" c")}},
			want:     stringtest.LinesLF("a: &x", "  name: x", "b: *x # c"),
		},
		"line comment on an alias in a sequence": {
			input:    rawYAML("a: &x 1\nl:\n- *x\n- 2\n"),
			comments: yaml.CommentMap{"$.l[0]": {yaml.LineComment(" c")}},
			want:     stringtest.LinesLF("a: &x 1", "l:", "- *x # c", "- 2"),
		},
		"head and foot comments on an alias": {
			input:    aliasedDoc{A: s, B: s},
			comments: yaml.CommentMap{"$.b": {yaml.HeadComment(" h"), yaml.FootComment(" f")}},
			want:     stringtest.LinesLF("a: &x", "  name: x", "# h", "b: *x", "# f"),
		},
		"head and foot comments on a scalar with a tag": {
			input:    map[string]taggedString{"k": "x"},
			comments: yaml.CommentMap{"$.k": {yaml.HeadComment(" h"), yaml.FootComment(" f")}},
			want:     stringtest.LinesLF("# h", "k: !!str x", "# f"),
		},
		"head comment on a marshaled block": {
			input:    map[string]literalBlock{"k": "a\nb"},
			comments: yaml.CommentMap{"$.k": {yaml.HeadComment(" head")}},
			want:     stringtest.LinesLF("# head", "k: |-", "  a", "  b"),
		},
		"head comment of two lines": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{"$.a": {yaml.HeadComment(" one", " two")}},
			want:     stringtest.LinesLF("# one", "# two", "a: 1"),
		},
		"head comment on a sequence entry": {
			input:    map[string][]string{"items": {"one", "two"}},
			comments: yaml.CommentMap{"$.items[1]": {yaml.HeadComment(" second")}},
			opts:     []encoder.Option{encoder.Pretty()},
			want:     stringtest.LinesLF("items:", "  - one", "  # second", "  - two"),
		},
		"head comment on a root sequence": {
			input:    []string{"a"},
			comments: yaml.CommentMap{"$": {yaml.HeadComment(" list")}},
			want:     stringtest.LinesLF("# list", "- a"),
		},
		// Go-yaml's printer writes the comment of a flow or empty mapping
		// after the closing brace. So the encoder writes the head comment
		// of a root collection above the text.
		"head comment on a flow root mapping": {
			input:    map[string]int{"a": 1, "b": 2},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			comments: yaml.CommentMap{"$": {yaml.HeadComment(" h")}},
			want:     stringtest.LinesLF("# h", "{a: 1, b: 2}"),
		},
		"head comment on an empty root mapping": {
			input:    map[string]int{},
			comments: yaml.CommentMap{"$": {yaml.HeadComment(" h")}},
			want:     stringtest.LinesLF("# h", "{}"),
		},
		"head comment on a marshaled flow root mapping": {
			input:    rawYAML("{a: 1}"),
			comments: yaml.CommentMap{"$": {yaml.HeadComment(" h")}},
			want:     stringtest.LinesLF("# h", "{a: 1}"),
		},
		"head comment of two lines on a flow root mapping": {
			input:    map[string]int{"a": 1},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			comments: yaml.CommentMap{"$": {yaml.HeadComment(" h1", " h2")}},
			want:     stringtest.LinesLF("# h1", "# h2", "{a: 1}"),
		},
		"head and line comment on a flow root mapping": {
			input:    map[string]int{"a": 1},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			comments: yaml.CommentMap{"$": {yaml.HeadComment(" h"), yaml.LineComment(" l")}},
			want:     stringtest.LinesLF("# h", "{a: 1} # l"),
		},
		"line and head comment on a flow root mapping": {
			input:    map[string]int{"a": 1},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			comments: yaml.CommentMap{"$": {yaml.LineComment(" l"), yaml.HeadComment(" h")}},
			want:     stringtest.LinesLF("# h", "{a: 1} # l"),
		},
		"head and line comment on a block root mapping": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{"$": {yaml.HeadComment(" h"), yaml.LineComment(" l")}},
			want:     stringtest.LinesLF("# h", "# l", "a: 1"),
		},
		"line and head comment on a block root mapping": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{"$": {yaml.LineComment(" l"), yaml.HeadComment(" h")}},
			want:     stringtest.LinesLF("# h", "# l", "a: 1"),
		},
		"head comments on a root sequence and its first item": {
			input:    []string{"a", "b"},
			comments: yaml.CommentMap{"$": {yaml.HeadComment(" x")}, "$[0]": {yaml.HeadComment(" y")}},
			want:     stringtest.LinesLF("# x", "# y", "- a", "- b"),
		},
		"head comment on a flow root sequence": {
			input:    []int{1},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			comments: yaml.CommentMap{"$": {yaml.HeadComment(" h")}},
			want:     stringtest.LinesLF("# h", "[1]"),
		},
		"head comment on an empty root sequence": {
			input:    []int{},
			comments: yaml.CommentMap{"$": {yaml.HeadComment(" h")}},
			want:     stringtest.LinesLF("# h", "[]"),
		},
		"head comment on a marshaled flow root sequence": {
			input:    rawYAML("[1]"),
			comments: yaml.CommentMap{"$": {yaml.HeadComment(" h")}},
			want:     stringtest.LinesLF("# h", "[1]"),
		},
		"head comment on every item of a flow root sequence": {
			input:    []int{1},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			comments: yaml.CommentMap{"$[*]": {yaml.HeadComment(" h")}},
			want:     stringtest.LinesLF("# h", "[1]"),
		},
		// Go-yaml drops the head comment of an item of a flow sequence.
		// The encoder writes that comment of the first item of a flow root
		// sequence above the text.
		"head comment on the first item of a flow root sequence": {
			input:    []int{1},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			comments: yaml.CommentMap{"$[0]": {yaml.HeadComment(" h")}},
			want:     stringtest.LinesLF("# h", "[1]"),
		},
		"head comment on the first item of a flow root sequence of flow sequences": {
			input:    [][]int{{1}},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			comments: yaml.CommentMap{"$[0]": {yaml.HeadComment(" h")}},
			want:     stringtest.LinesLF("# h", "[[1]]"),
		},
		"head comment on the first item of a flow root sequence of flow mappings": {
			input:    []any{map[string]any{"a": 1}},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			comments: yaml.CommentMap{"$[0]": {yaml.HeadComment(" h")}},
			want:     stringtest.LinesLF("# h", "[{a: 1}]"),
		},
		"head comment on the first item of a marshaled flow root sequence": {
			input:    rawYAML("[1]"),
			comments: yaml.CommentMap{"$[0]": {yaml.HeadComment(" h")}},
			want:     stringtest.LinesLF("# h", "[1]"),
		},
		"head comment on a later pair of a flow root mapping with a flow sequence": {
			input:    map[string]any{"a": []int{1}, "c": 1},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			comments: yaml.CommentMap{"$.c": {yaml.HeadComment(" h")}},
			want:     stringtest.LinesLF("{a: [1], # h", "c: 1}"),
		},
		"head comment on a later pair of a flow mapping in a flow root sequence": {
			input:    []any{map[string]any{"a": 1, "b": 2}},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			comments: yaml.CommentMap{"$[0].b": {yaml.HeadComment(" h")}},
			want:     stringtest.LinesLF("[{a: 1, # h", "b: 2}]"),
		},
		"head comment on the first item of a block root sequence": {
			input:    []int{1},
			comments: yaml.CommentMap{"$[0]": {yaml.HeadComment(" h")}},
			want:     stringtest.LinesLF("# h", "- 1"),
		},
		"head comment on the first item of a block sequence under a key": {
			input:    map[string]any{"a": []int{1}},
			comments: yaml.CommentMap{"$.a[0]": {yaml.HeadComment(" h")}},
			want:     stringtest.LinesLF("a:", "# h", "- 1"),
		},
		"head comment on every item of an empty root sequence": {
			input:    []int{},
			comments: yaml.CommentMap{"$[*]": {yaml.HeadComment(" h")}},
			want:     stringtest.LinesLF("# h", "[]"),
		},
		// Go-yaml writes the head comment of the first pair of a flow
		// mapping right after the "{". So the encoder writes that comment
		// of a flow root mapping above the text.
		"head comment on the first pair of a flow root mapping": {
			input:    map[string]any{"a": 1, "b": 2},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			comments: yaml.CommentMap{"$.a": {yaml.HeadComment(" c")}},
			want:     stringtest.LinesLF("# c", "{a: 1, b: 2}"),
		},
		"head comment on the first pair of a marshaled flow root mapping": {
			input:    rawYAML("{a: 1, b: 2}"),
			comments: yaml.CommentMap{"$.a": {yaml.HeadComment(" c")}},
			want:     stringtest.LinesLF("# c", "{a: 1, b: 2}"),
		},
		"head comment on a flow collection as the first pair of a flow root mapping": {
			input:    map[string]any{"a": map[string]any{"x": 1}},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			comments: yaml.CommentMap{"$.a": {yaml.HeadComment(" h")}},
			want:     stringtest.LinesLF("# h", "{a: {x: 1}}"),
		},
		"head comment on a later pair of a flow root mapping": {
			input:    map[string]any{"a": 1, "b": 2},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			comments: yaml.CommentMap{"$.b": {yaml.HeadComment(" c")}},
			want:     stringtest.LinesLF("{a: 1, # c", "b: 2}"),
		},
		"line comment on a sequence entry": {
			input:    map[string][]string{"items": {"one", "two"}},
			comments: yaml.CommentMap{"$.items[0]": {yaml.LineComment(" first")}},
			want:     stringtest.LinesLF("items:", "- one # first", "- two"),
		},
		"foot comment on a sequence": {
			input:    map[string][]string{"items": {"one", "two"}},
			comments: yaml.CommentMap{"$.items[0]": {yaml.FootComment(" end")}},
			want:     stringtest.LinesLF("items:", "- one", "- two", "# end"),
		},
		"foot comment on a root sequence": {
			input:    []int{1},
			comments: yaml.CommentMap{"$": {yaml.FootComment(" f")}},
			want:     stringtest.LinesLF("- 1", "# f"),
		},
		"foot comment on a root mapping": {
			input:    map[string]int{"b": 2},
			comments: yaml.CommentMap{"$": {yaml.FootComment(" f")}},
			want:     stringtest.LinesLF("b: 2", "# f"),
		},
		"foot comment on a root MapSlice": {
			input:    yaml.MapSlice{{Key: "b", Value: 2}},
			comments: yaml.CommentMap{"$": {yaml.FootComment(" f")}},
			want:     stringtest.LinesLF("b: 2", "# f"),
		},
		"foot comment on a root MapItem": {
			input:    yaml.MapItem{Key: "b", Value: 2},
			comments: yaml.CommentMap{"$": {yaml.FootComment(" f")}},
			want:     stringtest.LinesLF("b: 2", "# f"),
		},
		"foot comment on a root mapping with a mapping last": {
			input: yaml.MapSlice{
				{Key: "a", Value: 1},
				{Key: "b", Value: map[string]int{"c": 1}},
			},
			comments: yaml.CommentMap{"$": {yaml.FootComment(" f")}},
			want:     stringtest.LinesLF("a: 1", "b:", "  c: 1", "# f"),
		},
		"foot comment on a root mapping with a block sequence last": {
			input:    yaml.MapSlice{{Key: "b", Value: []int{1}}},
			comments: yaml.CommentMap{"$": {yaml.FootComment(" f")}},
			want:     stringtest.LinesLF("b:", "- 1", "# f"),
		},
		// "$" and the last key of a root mapping share one place, and the
		// encoder writes both comments there in the sorted order of the
		// paths.
		"foot comments on a root mapping and its last key": {
			input: map[string]int{"b": 2},
			comments: yaml.CommentMap{
				"$":   {yaml.FootComment(" root")},
				"$.b": {yaml.FootComment(" item")},
			},
			want: stringtest.LinesLF("b: 2", "# root", "# item"),
		},
		"foot comment on an empty sequence under a mapping key": {
			input:    map[string]any{"a": []int{}},
			comments: yaml.CommentMap{"$.a": {yaml.FootComment(" f")}},
			want:     stringtest.LinesLF("a: []", "# f"),
		},
		"foot comment on a flow sequence under a mapping key": {
			input:    map[string]any{"a": rawYAML("[1]")},
			comments: yaml.CommentMap{"$.a": {yaml.FootComment(" f")}},
			want:     stringtest.LinesLF("a: [1]", "# f"),
		},
		"foot comment on a flow mapping in a block sequence": {
			input:    []any{rawYAML("{b: 1}")},
			comments: yaml.CommentMap{"$[0]": {yaml.FootComment(" f")}},
			want:     stringtest.LinesLF("- {b: 1}", "# f"),
		},
		"foot comment on an empty sequence in a block sequence": {
			input:    []any{[]int{}},
			comments: yaml.CommentMap{"$[0]": {yaml.FootComment(" f")}},
			want:     stringtest.LinesLF("- []", "# f"),
		},
		"path to a key the mapping does not have": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{"$.missing": {yaml.HeadComment(" none")}},
			want:     "a: 1\n",
		},
		"path that indexes a scalar": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{"$.a[0]": {yaml.LineComment(" x")}},
			want:     "a: 1\n",
		},
		"path with a quoted key that indexes a scalar": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{"$.'a'[00]": {yaml.LineComment(" x")}},
			want:     "a: 1\n",
		},
		"path that indexes a mapping": {
			input:    map[string]map[string]int{"a": {"b": 1}},
			comments: yaml.CommentMap{"$.a[0]": {yaml.LineComment(" x")}},
			want:     stringtest.LinesLF("a:", "  b: 1"),
		},
		"path to an index past the end of the sequence": {
			input: map[string][]string{"items": {"one"}},
			comments: yaml.CommentMap{
				"$.items[0]": {yaml.LineComment(" first")},
				"$.items[1]": {yaml.LineComment(" second")},
			},
			want: stringtest.LinesLF("items:", "- one # first"),
		},
		"path into an empty sequence": {
			input:    map[string][]string{"items": nil},
			comments: yaml.CommentMap{"$.items[0]": {yaml.HeadComment(" first")}},
			want:     "items: []\n",
		},
		"path to a key of a sequence": {
			input:    map[string][]string{"items": {"one"}},
			comments: yaml.CommentMap{"$.items.name": {yaml.LineComment(" x")}},
			want:     stringtest.LinesLF("items:", "- one"),
		},
		"path to a key of a null": {
			input:    map[string]any{"db": nil, "name": "api"},
			comments: yaml.CommentMap{"$.db.host": {yaml.LineComment(" x")}, "$.name": {yaml.LineComment(" short")}},
			want:     stringtest.LinesLF("db: null", "name: api # short"),
		},
		"path to a key of a root scalar": {
			input:    "x",
			comments: yaml.CommentMap{"$.a": {yaml.FootComment(" x")}},
			want:     "x\n",
		},
		"path to a value with an anchor": {
			input:    aliasedDoc{A: s, B: s},
			comments: yaml.CommentMap{"$.a": {yaml.HeadComment(" shared")}},
			want:     stringtest.LinesLF("# shared", "a: &x", "  name: x", "b: *x"),
		},
		"path into a value with an anchor": {
			input: aliasedDoc{A: s, B: s},
			comments: yaml.CommentMap{
				"$.a.name": {yaml.LineComment(" x")},
				"$.b":      {yaml.HeadComment(" again")},
			},
			want: stringtest.LinesLF("a: &x", "  name: x", "# again", "b: *x"),
		},
		"path into an alias": {
			input:    aliasedDoc{A: s, B: s},
			comments: yaml.CommentMap{"$.b.name": {yaml.LineComment(" x")}},
			want:     stringtest.LinesLF("a: &x", "  name: x", "b: *x"),
		},
		"path into a value with a tag": {
			input: map[string]any{"a": taggedMapping{}, "b": 1},
			comments: yaml.CommentMap{
				"$.a.name": {yaml.LineComment(" x")},
				"$.b":      {yaml.LineComment(" one")},
			},
			want: stringtest.LinesLF("a: !custom", "  name: x", "b: 1 # one"),
		},
		"path to a key below a key that starts with a double quote": {
			input:    map[string]any{"m": rawYAML("'\"x': 1\nb: 2\n")},
			comments: yaml.CommentMap{"$.m.b": {yaml.LineComment(" two")}},
			want:     stringtest.LinesLF("m:", `  '"x': 1`, "  b: 2 # two"),
		},
		"path to a missing key beside a key that starts with a double quote": {
			input:    map[string]any{"m": rawYAML("b: 2\n'\"x': 1\n")},
			comments: yaml.CommentMap{"$.m.missing": {yaml.LineComment(" x")}},
			want:     stringtest.LinesLF("m:", "  b: 2", `  '"x': 1`),
		},
		"paths to a multiline key that starts with a double quote and the key below it": {
			input: map[string]int{"\"a\nb": 1, "z": 2},
			opts:  []encoder.Option{encoder.WithLiteralBlocks(true)},
			comments: yaml.CommentMap{
				"$.\"a\nb": {yaml.LineComment(" one")},
				"$.z":      {yaml.LineComment(" two")},
			},
			want: stringtest.LinesLF(`"\"a\nb": 1 # one`, "z: 2 # two"),
		},
		"path to a string that reads as a number without quotes": {
			input:    map[any]int{1: 1, "0x1": 2, "1": 3},
			comments: yaml.CommentMap{"$.0x1": {yaml.LineComment(" x")}},
			want:     stringtest.LinesLF(`"0x1": 2 # x`, "1: 1", `"1": 3`),
		},
		"path to the name of two keys selects the first": {
			input:    yaml.MapSlice{{Key: 1, Value: 1}, {Key: "1", Value: 2}},
			comments: yaml.CommentMap{"$.1": {yaml.LineComment(" x")}},
			want:     stringtest.LinesLF("1: 1 # x", `"1": 2`),
		},
		"path to a float key": {
			input:    map[float64]int{1.5: 1, 2: 2},
			comments: yaml.CommentMap{"$.'1.5'": {yaml.LineComment(" x")}, "$.2": {yaml.LineComment(" y")}},
			want:     stringtest.LinesLF("1.5: 1 # x", "2.0: 2 # y"),
		},
		"path that holds the text of a number key and not its value": {
			input:    rawYAML("0x1: 1\n"),
			comments: yaml.CommentMap{"$.0x1": {yaml.LineComment(" x")}},
			want:     "0x1: 1\n",
		},
		"path to the number key of a lone map item": {
			input:    yaml.MapItem{Key: 1.0, Value: 1},
			comments: yaml.CommentMap{"$.1": {yaml.LineComment(" x")}},
			want:     "1.0: 1 # x\n",
		},
		"path to the quoted key of a lone map item": {
			input:    yaml.MapItem{Key: "1", Value: 1},
			comments: yaml.CommentMap{"$.1": {yaml.LineComment(" x")}},
			want:     `"1": 1 # x` + "\n",
		},
		"path with a quoted key that holds a dot": {
			input:    map[string]int{"a.b": 1, "a": 2},
			comments: yaml.CommentMap{"$.'a.b'": {yaml.LineComment(" x")}},
			want:     stringtest.LinesLF("a: 2", "a.b: 1 # x"),
		},
		"path with an escaped quote in a quoted key": {
			input:    map[string]int{"it's": 1},
			comments: yaml.CommentMap{`$.'it\'s'`: {yaml.LineComment(" x")}},
			want:     "it's: 1 # x\n",
		},
		"path with escaped quotes around a quoted key": {
			input:    map[string]int{"a": 1, "'a'": 2},
			comments: yaml.CommentMap{`$.'\'a\''`: {yaml.LineComment(" x")}},
			want:     stringtest.LinesLF(`"'a'": 2`, "a: 1 # x"),
		},
		"path with an escaped backslash in a quoted key": {
			input:    map[string]int{`a\b`: 1},
			comments: yaml.CommentMap{`$.'a\\b'`: {yaml.LineComment(" x")}},
			want:     `"a\\b": 1 # x` + "\n",
		},
		"path to a key that encodes in double quotes": {
			input:    map[string]int{"a\tb": 1, "a": 2},
			comments: yaml.CommentMap{"$.'a\tb'": {yaml.LineComment(" x")}},
			want:     stringtest.LinesLF("a: 2", `"a\tb": 1 # x`),
		},
		"path to a key in single quotes": {
			input:    map[string]any{"m": rawYAML("'a': 1\nb: 2\n")},
			comments: yaml.CommentMap{"$.m.a": {yaml.LineComment(" x")}},
			want:     stringtest.LinesLF("m:", "  'a': 1 # x", "  b: 2"),
		},
		"path that starts again after an index": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{"$[0]$.a": {yaml.LineComment(" x")}},
			want:     "a: 1 # x\n",
		},
		"path with a repeated root": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{"$$.a": {yaml.LineComment(" x")}},
			want:     "a: 1 # x\n",
		},
		"path to the key of a lone map item": {
			input:    yaml.MapItem{Key: "a", Value: 1},
			comments: yaml.CommentMap{"$.a": {yaml.LineComment(" x")}},
			want:     "a: 1 # x\n",
		},
		"path to a key that a lone map item does not have": {
			input:    yaml.MapItem{Key: "a", Value: 1},
			comments: yaml.CommentMap{"$.b": {yaml.LineComment(" x")}},
			want:     "a: 1\n",
		},
		"path to an index of a nested sequence": {
			input:    map[string][][]int{"items": {{1}, {2, 3}}},
			comments: yaml.CommentMap{"$.items[1][1]": {yaml.LineComment(" x")}},
			want:     stringtest.LinesLF("items:", "- - 1", "- - 2", "  - 3 # x"),
		},
		"path that ends in an index wildcard": {
			input:    map[string][]string{"items": {"one", "two"}},
			comments: yaml.CommentMap{"$.items[*]": {yaml.FootComment(" end")}},
			want:     stringtest.LinesLF("items:", "- one", "- two", "# end"),
		},
		"path that ends in an index wildcard into a scalar": {
			input:    map[string]int{"items": 1},
			comments: yaml.CommentMap{"$.items[*]": {yaml.LineComment(" x")}},
			want:     "items: 1\n",
		},
		"recursive path after a key the mapping does not have": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{"$.missing..a": {yaml.LineComment(" x")}},
			want:     "a: 1\n",
		},
		"recursive path after an index past the end of the sequence": {
			input:    map[string][]map[string]int{"items": {{"name": 1}}},
			comments: yaml.CommentMap{"$.items[1]..name": {yaml.LineComment(" x")}},
			want:     stringtest.LinesLF("items:", "- name: 1"),
		},
		"path to every item of a key the mapping does not have": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{"$.items[*].name": {yaml.LineComment(" x")}},
			want:     "a: 1\n",
		},
		"path to every item of a scalar": {
			input:    map[string]int{"items": 1},
			comments: yaml.CommentMap{"$.items[*].name": {yaml.LineComment(" x")}},
			want:     "items: 1\n",
		},
		"path to every item of a null": {
			input:    map[string]*int{"items": nil},
			comments: yaml.CommentMap{"$.items[*].name": {yaml.LineComment(" x")}},
			want:     "items: null\n",
		},
		"path to a key of every item with an item of another kind": {
			input:    map[string][]any{"items": {map[string]int{"name": 1}, 3}},
			comments: yaml.CommentMap{"$.items[*].name": {yaml.LineComment(" x")}},
			want:     stringtest.LinesLF("items:", "- name: 1", "- 3"),
		},
		"path to an index of every item past the end of an item": {
			input:    map[string][][]int{"items": {{1, 2}, {3}}},
			comments: yaml.CommentMap{"$.items[*][1]": {yaml.LineComment(" x")}},
			want:     stringtest.LinesLF("items:", "- - 1", "  - 2", "- - 3"),
		},
		"two line comments on a mapping value": {
			input:    map[string]any{"k": "v"},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" x"), yaml.LineComment(" y")}},
			want:     stringtest.LinesLF("k: v # x", "# y"),
		},
		// The encoder double-quotes a marshaled block scalar whose line
		// comment has more than one line.
		"two line comments on a marshaled literal block": {
			input:    map[string]rawYAML{"k": "|\n  a\n  b\n"},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" x"), yaml.LineComment(" y")}},
			want:     stringtest.LinesLF(`k: "a\nb\n" # x`, "# y"),
		},
		"two line comments on a mapping under a key": {
			input:    map[string]any{"k": map[string]any{"a": 1}},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" x"), yaml.LineComment(" y")}},
			want:     stringtest.LinesLF("k: # x", "  # y", "  a: 1"),
		},
		"two line comments on a sequence item": {
			input:    []any{"a", "b"},
			comments: yaml.CommentMap{"$[1]": {yaml.LineComment(" x"), yaml.LineComment(" y")}},
			want:     stringtest.LinesLF("- a", "- b # x", "  # y"),
		},
		"two line comments on a root scalar": {
			input:    "v",
			comments: yaml.CommentMap{"$": {yaml.LineComment(" x"), yaml.LineComment(" y")}},
			want:     stringtest.LinesLF("v # x", "# y"),
		},
		"two line comments on a tagged scalar": {
			input:    map[string]any{"k": rawYAML("!!str x")},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" x"), yaml.LineComment(" y")}},
			want:     stringtest.LinesLF("k: !!str x # x", "# y"),
		},
		"two line comments on an alias": {
			input:    rawYAML("a: &x 1\nb: *x"),
			comments: yaml.CommentMap{"$.b": {yaml.LineComment(" x"), yaml.LineComment(" y")}},
			want:     stringtest.LinesLF("a: &x 1", "b: *x # x", "# y"),
		},
		"two line comments on a root mapping": {
			input:    map[string]int{"a": 1, "b": 2},
			comments: yaml.CommentMap{"$": {yaml.LineComment(" x"), yaml.LineComment(" y")}},
			want:     stringtest.LinesLF("# x", "# y", "a: 1", "b: 2"),
		},
		"two line comments on an empty sequence under a mapping key": {
			input:    map[string]any{"k": []int{}},
			comments: yaml.CommentMap{"$.k": {yaml.LineComment(" x"), yaml.LineComment(" y")}},
			want:     stringtest.LinesLF("k: [] # x", "# y"),
		},
		"two head comments on a mapping key": {
			input:    map[string]any{"k": "v", "j": "w"},
			comments: yaml.CommentMap{"$.k": {yaml.HeadComment(" x"), yaml.HeadComment(" y")}},
			want:     stringtest.LinesLF("j: w", "# x", "# y", "k: v"),
		},
		"two foot comments on a mapping key": {
			input:    map[string]any{"k": "v", "j": "w"},
			comments: yaml.CommentMap{"$.j": {yaml.FootComment(" x"), yaml.FootComment(" y")}},
			want:     stringtest.LinesLF("j: w", "# x", "# y", "k: v"),
		},
		"two head comments on a sequence item": {
			input:    []any{"a", "b"},
			comments: yaml.CommentMap{"$[1]": {yaml.HeadComment(" x"), yaml.HeadComment(" y")}},
			want:     stringtest.LinesLF("- a", "# x", "# y", "- b"),
		},
		"two head comments on a root scalar": {
			input:    "v",
			comments: yaml.CommentMap{"$": {yaml.HeadComment(" x"), yaml.HeadComment(" y")}},
			want:     stringtest.LinesLF("# x", "# y", "v"),
		},
		// The encoder writes the foot comment of each item below the sequence.
		"foot comments on two sequence items": {
			input: []any{"a", "b"},
			comments: yaml.CommentMap{
				"$[0]": {yaml.FootComment(" x")},
				"$[1]": {yaml.FootComment(" y")},
			},
			want: stringtest.LinesLF("- a", "- b", "# x", "# y"),
		},
		// The texts follow the byte order of the paths, so "$[10]" comes
		// before "$[9]".
		"foot comments on two sequence items in the byte order of the paths": {
			input: []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10},
			comments: yaml.CommentMap{
				"$[9]":  {yaml.FootComment(" nine")},
				"$[10]": {yaml.FootComment(" ten")},
			},
			want: stringtest.LinesLF(
				"- 0", "- 1", "- 2", "- 3", "- 4", "- 5", "- 6", "- 7", "- 8", "- 9", "- 10",
				"# ten", "# nine",
			),
		},
		// "$.items" and "$.items[*]" select one sequence, and the encoder
		// writes the line comment of the sequence on its key.
		"line comments on a sequence and every item of it": {
			input: map[string]any{"items": []any{1}},
			comments: yaml.CommentMap{
				"$.items":    {yaml.LineComment(" x")},
				"$.items[*]": {yaml.LineComment(" y")},
			},
			want: stringtest.LinesLF("items: # x", "# y", "- 1"),
		},
		"line comments on a root sequence and every item of it": {
			input: []int{1, 2},
			comments: yaml.CommentMap{
				"$":    {yaml.LineComment(" x")},
				"$[*]": {yaml.LineComment(" y")},
			},
			want: stringtest.LinesLF("# x", "# y", "- 1", "- 2"),
		},
		"two head comments on a flow root mapping": {
			input:    map[string]int{"a": 1},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			comments: yaml.CommentMap{"$": {yaml.HeadComment(" x"), yaml.HeadComment(" y")}},
			want:     stringtest.LinesLF("# x", "# y", "{a: 1}"),
		},
		"head comments on a flow root sequence and every item of it": {
			input:    []int{1},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			comments: yaml.CommentMap{"$": {yaml.HeadComment(" x")}, "$[*]": {yaml.HeadComment(" y")}},
			want:     stringtest.LinesLF("# x", "# y", "[1]"),
		},
		"head comments on a flow root sequence and its first item": {
			input:    []int{1},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			comments: yaml.CommentMap{"$": {yaml.HeadComment(" x")}, "$[0]": {yaml.HeadComment(" y")}},
			want:     stringtest.LinesLF("# x", "# y", "[1]"),
		},
		"head comments on a flow root mapping and its first pair": {
			input:    map[string]any{"a": 1},
			opts:     []encoder.Option{encoder.WithFlow(true)},
			comments: yaml.CommentMap{"$": {yaml.HeadComment(" r")}, "$.a": {yaml.HeadComment(" c")}},
			want:     stringtest.LinesLF("# r", "# c", "{a: 1}"),
		},
		"nil comment": {
			input:    map[string]int{"a": 1},
			comments: yaml.CommentMap{"$.a": {nil, yaml.LineComment(" one")}, "$.missing": {nil}},
			want:     "a: 1 # one\n",
		},
		"nil map": {
			input: map[string]int{"a": 1},
			want:  "a: 1\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := mustEncode(t, tc.input, append(tc.opts, encoder.WithYAMLComments(tc.comments))...)
			assert.Equal(t, tc.want, got)
		})
	}
}
