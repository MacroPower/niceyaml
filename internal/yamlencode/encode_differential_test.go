package yamlencode_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	up "github.com/goccy/go-yaml"
	yamltestsuite "github.com/goccy/go-yaml/testdata/yaml-test-suite"
	goparser "go/parser"
	gotoken "go/token"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/encoder"
	yaml "go.jacobcolvin.com/niceyaml/internal/yamlencode"
	"go.jacobcolvin.com/niceyaml/internal/yamlparse"
)

// rawYAML encodes itself as the YAML text that it holds.
type rawYAML string

func (r rawYAML) MarshalYAML() ([]byte, error) {
	return []byte(r), nil
}

// rawJSON encodes itself as the JSON text that it holds, under the
// UseJSONMarshaler option.
type rawJSON string

func (r rawJSON) MarshalJSON() ([]byte, error) {
	return []byte(r), nil
}

// valueMarshaler encodes itself as the value that it holds.
type valueMarshaler struct{ v any }

func (m valueMarshaler) MarshalYAML() (any, error) {
	return m.v, nil
}

// contextMarshaler encodes itself as the value of its key in the context.
type contextMarshaler struct{}

// contextKey is the key of the value that a contextMarshaler encodes.
type contextKey struct{}

func (contextMarshaler) MarshalYAML(ctx context.Context) (any, error) {
	return ctx.Value(contextKey{}), nil
}

// textMarshaler encodes itself as the text that it holds.
type textMarshaler string

func (t textMarshaler) MarshalText() ([]byte, error) {
	return []byte(t), nil
}

// custom is a type that the options of an encode give a marshaler.
type custom struct{ N int }

// registered is a type that go-yaml's global registry gives a marshaler.
type registered struct{ Count int }

// inner is a struct that the struct of the tests holds inline.
type inner struct {
	C string `yaml:"c"`
	D []int  `yaml:"d,flow"`
}

// tagged has a field for each struct tag option of the encoder.
type tagged struct {
	A      string            `yaml:"a"`
	Empty  string            `yaml:"empty,omitempty"`
	Zero   time.Time         `yaml:"zero,omitzero"`
	Flow   map[string]int    `yaml:"flow,flow"`
	Anchor *inner            `yaml:"anchor,anchor=x"`
	Alias  *inner            `yaml:"alias,alias=x"`
	Inline inner             `yaml:",inline"`
	Hidden string            `yaml:"-"`
	JSON   string            `json:"json"`
	Map    map[string]string `yaml:"map,omitempty"`
}

// encodeText returns the text that marshal writes, and the text of the
// error or the panic that stops it.
func encodeText(
	marshal func() ([]byte, error),
) (out, errText string) { //nolint:nonamedreturns // The recover sets them.
	defer func() {
		if p := recover(); p != nil {
			errText = fmt.Sprintf("panic: %v", p)
		}
	}()

	b, err := marshal()
	if err != nil {
		return "", err.Error()
	}

	return string(b), ""
}

// optionSet holds the same encode options for go-yaml's encoder and for
// the copy.
type optionSet struct {
	upstream []up.EncodeOption
	copied   []yaml.EncodeOption
}

// optionSets holds each encode option that niceyaml passes the copy, and
// the other options of go-yaml's encoder, alone and in a few groups.
var optionSets = map[string]optionSet{
	"no options": {},
	"flow": {
		upstream: []up.EncodeOption{up.Flow(true)},
		copied:   []yaml.EncodeOption{yaml.Flow(true)},
	},
	"json": {
		upstream: []up.EncodeOption{up.JSON()},
		copied:   []yaml.EncodeOption{yaml.JSON()},
	},
	"indent and indent sequence": {
		upstream: []up.EncodeOption{up.Indent(4), up.IndentSequence(true)},
		copied:   []yaml.EncodeOption{yaml.Indent(4), yaml.IndentSequence(true)},
	},
	"literal blocks and single quotes": {
		upstream: []up.EncodeOption{up.UseLiteralStyleIfMultiline(true), up.UseSingleQuote(true)},
		copied:   []yaml.EncodeOption{yaml.UseLiteralStyleIfMultiline(true), yaml.UseSingleQuote(true)},
	},
	"omit empty, omit zero, and auto int": {
		upstream: []up.EncodeOption{up.OmitEmpty(), up.OmitZero(), up.AutoInt()},
		copied:   []yaml.EncodeOption{yaml.OmitEmpty(), yaml.OmitZero(), yaml.AutoInt()},
	},
	"json marshalers and custom marshalers": {
		upstream: []up.EncodeOption{
			up.UseJSONMarshaler(),
			up.CustomMarshalerContext(func(_ context.Context, c custom) ([]byte, error) {
				return fmt.Appendf(nil, "{custom: %d}", c.N), nil
			}),
		},
		copied: []yaml.EncodeOption{
			yaml.UseJSONMarshaler(),
			yaml.CustomMarshalerContext(func(_ context.Context, c custom) ([]byte, error) {
				return fmt.Appendf(nil, "{custom: %d}", c.N), nil
			}),
		},
	},
	"smart anchors": {
		upstream: []up.EncodeOption{up.WithSmartAnchor()},
		copied:   []yaml.EncodeOption{yaml.WithSmartAnchor()},
	},
	"comments": {
		upstream: []up.EncodeOption{up.WithComment(up.CommentMap{
			"$.a":    {up.HeadComment("head"), up.LineComment("line")},
			"$.flow": {up.FootComment("foot")},
		})},
		copied: []yaml.EncodeOption{yaml.WithComment(up.CommentMap{
			"$.a":    {up.HeadComment("head"), up.LineComment("line")},
			"$.flow": {up.FootComment("foot")},
		})},
	},
}

// encodeValues returns the values of the value test, by name.
func encodeValues(t *testing.T) map[string]any {
	t.Helper()

	node, err := yamlparse.ParseBytes([]byte("a: &x [1, 2]\nb: *x\nc: !t {d: e}\n"), yamlparse.ParseComments)
	require.NoError(t, err)

	shared := &inner{C: "shared"}

	return map[string]any{
		"nil":     nil,
		"scalars": []any{1, -2, uint8(3), 1.5, 2.0, float32(0.25), math.Inf(1), math.Inf(-1), math.NaN(), true, ""},
		"strings": []string{
			"a",
			"true",
			"null",
			"1",
			"a: b",
			"- a",
			"#a",
			"a #b",
			"'a'",
			`"a"`,
			"a\nb",
			"a\nb\n",
			" a",
			"[a]",
			"{a}",
			"a,b",
			"http://a",
			"é",
		},
		"map":      map[string]any{"b": 1, "a": []any{map[string]int{"c": 2}}, "d": map[string]any{}},
		"int keys": map[int]string{2: "b", 1: "a", 10: "c"},
		"map slice": up.MapSlice{
			{Key: "z", Value: 1},
			{Key: "a", Value: up.MapSlice{{Key: "b", Value: []int{1, 2}}}},
		},
		"map item": up.MapItem{Key: "k", Value: "v"},
		"map items": []any{
			[]any{up.MapItem{Key: "k", Value: "v"}},
			map[string]any{"x": up.MapItem{Key: "k", Value: "v"}},
			up.MapItem{Key: "b", Value: up.MapItem{Key: "c", Value: 1}},
			[]any{[]any{up.MapItem{Key: "k", Value: "v"}}},
			up.MapSlice{{Key: "a", Value: up.MapItem{Key: "k", Value: "v"}}},
			&up.MapItem{Key: "k", Value: "v"},
			struct{ M up.MapItem }{M: up.MapItem{Key: "k", Value: "v"}},
			up.MapItem{Key: "k", Value: []int{1, 2}},
			up.MapItem{Key: "k", Value: map[string]any{}},
			up.MapItem{Key: "k", Value: up.MapSlice{{Key: "a", Value: 1}}},
		},
		"nested":   []any{[]any{1, []any{2}}, map[string]any{"a": []any{map[string]any{"b": "c"}}}},
		"empty":    []any{[]any{}, map[string]any{}, [0]int{}, ""},
		"array":    [3]string{"a", "b", "c"},
		"bytes":    []byte("ab"),
		"time":     []any{time.Date(2024, 1, 2, 3, 4, 5, 6, time.UTC), 90 * time.Second},
		"pointers": []*int{nil, new(int)},
		"struct": tagged{
			A:      "a",
			Flow:   map[string]int{"x": 1},
			Anchor: shared,
			Alias:  shared,
			Inline: inner{C: "c", D: []int{1}},
			JSON:   "j",
		},
		"zero":      tagged{},
		"anonymous": struct{ A, B int }{1, 2},
		"marshalers": []any{
			rawYAML("a: [1, 2]\nb: {c: d}\n"),
			rawYAML("|\n  text\n"),
			rawYAML("&x a"),
			rawYAML("!!str 1"),
			valueMarshaler{v: map[string]any{"v": []int{1}}},
			contextMarshaler{},
			textMarshaler("a: b"),
			rawJSON(`{"a": [1, "b", null, true], "c": {"d": 1.5}}`),
			custom{N: 1},
			&custom{N: 2},
		},
		"ast node":   node.Docs[0].Body,
		"ast in any": map[string]any{"node": node.Docs[0].Body},
		"cycle-free shared map": func() any {
			m := map[string]any{"a": 1}

			return map[string]any{"x": m, "y": m}
		}(),
		"unsupported": map[string]any{"f": func() {}},
		"json values": func() any {
			var v any

			err := json.Unmarshal([]byte(`{"a": [1, 2.5, "x", null, {"b": false}]}`), &v)
			require.NoError(t, err)

			return v
		}(),
		"string keys":  map[string]any{"a b": 1, "a: b": 2, "?": 3, "-": 4, "": 5},
		"long strings": strings.Repeat("word ", 30),
	}
}

// TestEncoderValues compares the copy with go-yaml's encoder on a set of
// Go values, under each set of options. The copy writes every value as
// go-yaml does.
func TestEncoderValues(t *testing.T) {
	t.Parallel()

	values := encodeValues(t)
	ctx := context.WithValue(t.Context(), contextKey{}, []string{"from", "context"})

	for setName, set := range optionSets {
		t.Run(setName, func(t *testing.T) {
			t.Parallel()

			for name, v := range values {
				want, wantErr := encodeText(
					func() ([]byte, error) { return up.MarshalContext(ctx, v, set.upstream...) },
				)
				got, gotErr := encodeText(func() ([]byte, error) { return yaml.MarshalContext(ctx, v, set.copied...) })

				assert.Equal(t, want, got, name)
				assert.Equal(t, wantErr, gotErr, name)
			}
		})
	}
}

// TestEncoderSuiteValues compares the copy with go-yaml's encoder on the
// JSON value of each input of the YAML test suite, under each set of
// options.
func TestEncoderSuiteValues(t *testing.T) {
	t.Parallel()

	suite, err := yamltestsuite.TestSuites()
	require.NoError(t, err)
	require.NotEmpty(t, suite)

	for setName, set := range optionSets {
		t.Run(setName, func(t *testing.T) {
			t.Parallel()

			for _, input := range suite {
				for _, v := range input.InJSON {
					want, wantErr := encodeText(
						func() ([]byte, error) { return up.MarshalWithOptions(v, set.upstream...) },
					)
					got, gotErr := encodeText(
						func() ([]byte, error) { return yaml.MarshalWithOptions(v, set.copied...) },
					)

					assert.Equal(t, want, got, input.Name)
					assert.Equal(t, wantErr, gotErr, input.Name)
				}
			}
		})
	}
}

// readBack returns the value that a decode of niceyaml reads from text,
// printed with %#v, or the text of the error of the decode.
func readBack(
	t *testing.T,
	text string,
) (value, errText string) { //nolint:nonamedreturns // The names say which is which.
	t.Helper()

	var v any

	err := niceyaml.NewSourceFromString(text).DecodeInto(t.Context(), &v)
	if err != nil {
		return "", err.Error()
	}

	return fmt.Sprintf("%#v", v), ""
}

// rereads reports whether a decode of niceyaml reads out as it reads src.
// It does when both decodes read the same value, or when both fail.
func rereads(t *testing.T, src, out string) bool {
	t.Helper()

	in, inErr := readBack(t, src)
	back, backErr := readBack(t, out)

	if inErr != "" || backErr != "" {
		return inErr != "" && backErr != ""
	}

	return in == back
}

// checkReread checks what the copy writes for src, a YAML text that the
// copy reads and whose encode by the copy differs from go-yaml's encode.
// The copy writes got or returns the text of gotErr. The copy reads src as
// a decode of niceyaml reads it:
//
//   - When the copy refuses src with the message of [yaml.ErrNoNode], a
//     decode reads src as no value. Go-yaml's encoder returns a nil node
//     for such a text.
//   - When the copy refuses src otherwise, a decode refuses src too,
//     whether or not go-yaml refuses it.
//   - When the copy writes got, a decode of got reads the value that a
//     decode reads from src, or both decodes fail.
//
// The go-yaml printer writes some nodes of a marshaler's text in a form
// that does not read back, and the encoder package rewrites or refuses each
// of those. The printer writes an explicit key of a block mapping that
// holds a flow collection, a block sequence, or no node, as in
// "? [a]\n: c", "?   - a\n  - b: c", and "? \nb: c". It writes a tag on an
// empty explicit key in a flow collection, as in "[? !t ]", and an alias
// key without a space before its ":". It writes a plain key with a ":" in a
// flow mapping unquoted, as in "[b::]". From the tokens of the scanner
// copy, it writes a block scalar with the "+" indicator without its last
// line break. When the copy writes got that does not read back, checkReread
// checks that encode, the encode of the encoder package, writes text that
// reads back or refuses the value with [encoder.ErrEncode].
func checkReread(t *testing.T, src, got, gotErr string, encode func() ([]byte, error)) {
	t.Helper()

	switch {
	case gotErr == yaml.ErrNoNode.Error():
		in, inErr := readBack(t, src)
		assert.Empty(t, inErr, "the copy refuses %q as a text without a node", src)
		assert.Equal(t, "<nil>", in, "the copy refuses %q as a text without a node", src)

	case gotErr != "":
		// Go-yaml can refuse src too, at a token of its own.
		in, inErr := readBack(t, src)
		assert.NotEmpty(t, inErr, "the copy refuses %q, which a decode reads as %s: %s", src, in, gotErr)

	case rereads(t, src, got):
	default:
		out, err := encode()
		if err != nil {
			assert.ErrorIs(t, err, encoder.ErrEncode, src)

			return
		}

		assert.True(t, rereads(t, src, string(out)), "the encoder writes %q as %q", src, out)
	}
}

// TestEncoderSuiteJSON compares the copy with go-yaml's encoder on the
// JSON that a MarshalJSON method returns under UseJSONMarshaler. JSONToYAML
// of the copy decodes that JSON with the decoder copy in
// internal/yamldecode, and the encoder reads the YAML that JSONToYAML
// writes as a decode of niceyaml reads it. The JSON texts are those of the
// inputs of the YAML test suite, compact and indented, and a few texts
// with merge keys, repeated keys, numbers, escapes, and tabs.
//
// Go-yaml's lexer drops a tab from a plain scalar that JSONToYAML writes,
// such as the tab of "a\tb", and the scanner of internal/yamlscan keeps
// it. So the encoders write such a string otherwise. The errors of the
// two encoders also differ where their tokens differ. On each text where
// the encoders differ, [checkReread] checks the copy against a decode of
// the YAML that JSONToYAML writes.
func TestEncoderSuiteJSON(t *testing.T) {
	t.Parallel()

	suite, err := yamltestsuite.TestSuites()
	require.NoError(t, err)
	require.NotEmpty(t, suite)

	texts := []string{
		`{"<<": {"a": 1}, "b": 2}`,
		`{"<<": [{"a": 1}], "a": 0}`,
		`{"a": 0, "<<": [{"a": 1}, {"b": 2}]}`,
		`{"<<": 1}`,
		`{"a": 1, "a": 2}`,
		`[1e3, -0.0, 1.5e-7, 12345678901234567890, 0.1]`,
		`["\n", "\t a \t", "\u00ff", "\ud83d\ude00", "a\"b", ""]`,
		`{"": null, " ": [], "a: b": {}, "- c": "#d"}`,
		`["a\tb", "\ta", "a\t", "1 inline\ttab"]`,
	}

	for _, input := range suite {
		for _, v := range input.InJSON {
			compact, err := json.Marshal(v)
			require.NoError(t, err, input.Name)

			indented, err := json.MarshalIndent(v, "", "  ")
			require.NoError(t, err, input.Name)

			texts = append(texts, string(compact), string(indented))
		}
	}

	differ := 0

	for _, text := range texts {
		v := rawJSON(text)

		want, wantErr := encodeText(func() ([]byte, error) { return up.MarshalWithOptions(v, up.UseJSONMarshaler()) })
		got, gotErr := encodeText(func() ([]byte, error) { return yaml.MarshalWithOptions(v, yaml.UseJSONMarshaler()) })

		if want == got && wantErr == gotErr {
			continue
		}

		differ++

		// The copy reads the YAML that JSONToYAML writes.
		converted, err := yaml.JSONToYAML([]byte(text))
		require.NoError(t, err, text)

		checkReread(t, string(converted), got, gotErr, func() ([]byte, error) {
			return encoder.Marshal(t.Context(), v, encoder.WithMarshalers(encoder.JSONMarshalers(true)))
		})
	}

	// The texts with a tab differ, so the check runs.
	assert.Positive(t, differ)
}

// TestEncoderRereadTexts checks what each encoder writes for marshaler
// texts that the copy reads otherwise than go-yaml's encoder. Each patch
// of the parser copy in internal/yamlparse that changes what the encoder
// writes has an entry. The patch 08-empty-value-of-key-in-flow-mapping
// moves only the position of a null. The printer does not write that
// position, so the patch has no entry. Other entries show readings of the
// scanner copy in internal/yamlscan, which its doc lists, and a refusal
// of internal/docparse, which a decode of niceyaml makes too.
func TestEncoderRereadTexts(t *testing.T) {
	t.Parallel()

	// Each key is the text that the marshaler returns.
	tcs := map[string]struct {
		// The patch of the parser copy, or the reading of the scanner copy
		// or of internal/docparse, that changes what the copy writes.
		reading string
		// What go-yaml's encoder writes, or "" when it refuses the text.
		upstream string
		// What the copy writes, or "" when it refuses the text.
		copied string
	}{
		"{? [a]: c}": {
			reading: "01-flow-collection-explicit-key",
			copied:  "{? [a]: c}\n",
		},
		"[ a: 1\n  , b]": {
			reading: "02-comma-at-key-column",
			copied:  "[  a: 1, b]\n",
		},
		"[a: , b]": {
			reading: "03-empty-value-in-flow-sequence",
			copied:  "[ a:, b]\n",
		},
		"[? !t\n a]": {
			reading:  "04-tag-of-explicit-key-above-key",
			upstream: "[ ? !t : a]\n",
			copied:   "[ ? !t a:]\n",
		},
		"[a:\nb]": {
			reading: "05-value-column-in-flow",
			copied:  "[ a: b]\n",
		},
		"[? ]": {
			reading: "06-explicit-key-without-node",
			copied:  "[ ? :]\n",
		},
		"? &x\n  a\n: b": {
			reading: "07-anchor-of-explicit-key-above-key",
			copied:  "? &x a: b\n",
		},
		"[&x]": {
			reading: "09-properties-without-content-in-flow",
			copied:  "[&x]\n",
		},
		"{? !!int }": {
			reading:  "09-properties-without-content-in-flow",
			upstream: "{? !!int :}\n",
			copied:   "{? !!int 0:}\n",
		},
		"[? !t\n # c\n a: b]": {
			reading:  "10-comment-lines-under-explicit-key-properties",
			upstream: "[ ? !t :\n a: b]\n",
			copied:   "[ ? !t a: b]\n",
		},
		"[: b]": {
			reading: "11-empty-key-in-flow-sequence",
			copied:  "[ : b]\n",
		},
		// Go-yaml's printer writes the value on the line of the explicit
		// key, which reads back as a key that holds the mapping {[a]: c}.
		// The encoder package writes the ":" on the line below the key.
		"? [a]\n: c": {
			reading: "12-flow-collection-key-in-block-mapping",
			copied:  "? [a]: c\n",
		},
		"[? !t &x\n *y]": {
			reading:  "13-properties-of-explicit-key-above-alias",
			upstream: "[ ? !t : &x *y]\n",
		},
		"? \nb: c": {
			reading:  "14-explicit-key-without-node-in-block-mapping",
			upstream: "? b: c\n",
			copied:   "? :\nb: c\n",
		},
		"[!t\t1, 2]": {
			reading: "scanner: a tab after a tag",
			copied:  "[!t 1, 2]\n",
		},
		"[&x\t1, *x]": {
			reading: "scanner: a tab after the name of an anchor",
			copied:  "[&x 1, *x]\n",
		},
		"&x \ta: 1": {
			reading: "scanner: a tab after a space after the name of an anchor",
			copied:  "&x a: 1\n",
		},
		"{a: !t}": {
			reading: "scanner: a closing bracket after a tag in a flow collection",
			copied:  "{a: !t }\n",
		},
		"b: !!str": {
			reading:  "scanner: a tag at the end of the input",
			upstream: "b:\n",
			copied:   "b: !!str \n",
		},
		"a: b\tc": {
			reading:  "scanner: a tab after the text of a plain scalar",
			upstream: "a: bc\n",
			copied:   "a: b\tc\n",
		},
		"{x: [? a\n b: c]}": {
			reading: "scanner: a line that folds into a plain scalar in a flow collection",
			copied:  "{x: [     ? a b: c]}\n",
		},
		"{a: [b c:d]}": {
			reading:  "scanner: a colon inside an item of a flow sequence",
			upstream: "{a: [     b c: d]}\n",
			copied:   "{a: [b c:d]}\n",
		},
		"{a: [:b]}": {
			reading: "scanner: a plain scalar that starts with a colon",
			copied:  "{a: [:b]}\n",
		},
		"[? a:]": {
			reading: "scanner: a colon before the end of a flow sequence",
			copied:  "[ ? a:]\n",
		},
		"{a: b c: d}": {
			reading:  "scanner: a colon and a space in a value of a flow mapping",
			upstream: "{a: b c: d}\n",
		},
		"key: [a\n]": {
			reading:  "scanner: a line of a flow collection left of its block parent",
			upstream: "key: [a]\n",
		},
		"?\n: b": {
			reading: "scanner: a question mark before a line break",
			copied:  "? : b\n",
		},
		"[a: b\n c:]": {
			reading: "docparse: a key after the single pair of a flow sequence",
		},
	}

	for text, tc := range tcs {
		t.Run(tc.reading+"/"+text, func(t *testing.T) {
			t.Parallel()

			upOut, upErr := encodeText(func() ([]byte, error) { return up.Marshal(rawYAML(text)) })
			copyOut, copyErr := encodeText(func() ([]byte, error) { return yaml.Marshal(rawYAML(text)) })

			assert.Equal(t, tc.upstream, upOut)
			assert.Equal(t, tc.upstream == "", upErr != "", upErr)
			assert.Equal(t, tc.copied, copyOut)
			assert.Equal(t, tc.copied == "", copyErr != "", copyErr)
		})
	}
}

// patchTestInputs returns the input texts of the tests of the scanner copy
// in internal/yamlscan, of the parser copy in internal/yamlparse, and of
// the decoder copy in internal/yamldecode. Most of those texts show what a
// patch of a copy reads. The function reads each string literal that the
// field input or src takes in the test files.
func patchTestInputs(t *testing.T) []string {
	t.Helper()

	files := []string{
		filepath.Join("..", "yamlscan", "lexer_test.go"),
		filepath.Join("..", "yamlparse", "parser_patch_test.go"),
		filepath.Join("..", "yamldecode", "decode_patch_test.go"),
	}

	var texts []string

	for _, file := range files {
		f, err := goparser.ParseFile(gotoken.NewFileSet(), file, nil, 0)
		require.NoError(t, err)

		ast.Inspect(f, func(n ast.Node) bool {
			kv, ok := n.(*ast.KeyValueExpr)
			if !ok {
				return true
			}

			key, ok := kv.Key.(*ast.Ident)
			if !ok || key.Name != "input" && key.Name != "src" {
				return true
			}

			lit, ok := kv.Value.(*ast.BasicLit)
			if !ok || lit.Kind != gotoken.STRING {
				return true
			}

			text, err := strconv.Unquote(lit.Value)
			require.NoError(t, err)

			texts = append(texts, text)

			return true
		})
	}

	require.NotEmpty(t, texts)

	return texts
}

// TestEncoderMarshalerTexts compares the copy with go-yaml's encoder on the
// text of a marshaler. The texts are the inputs of the YAML test suite, the
// inputs of the corpus of internal/yamlscan, and the inputs of the tests of
// the scanner, parser, and decoder copies.
//
// The copy reads the text of a marshaler with the tokens of the scanner
// copy in internal/yamlscan and the parser copy in internal/yamlparse, as
// a decode of niceyaml reads a text. Go-yaml's encoder reads it with
// go-yaml's lexer and parser. So the encoders differ on the texts that the
// doc of internal/yamlscan and the doc of internal/yamlparse list with a
// reading of their patches. [TestEncoderRereadTexts] shows texts of those
// readings. The errors of the encoders also differ where the tokens differ,
// because each error shows the text of its tokens.
//
// The copy refuses a text of more than one document with a node, where
// go-yaml's encoder writes the first of them. A decode of niceyaml refuses
// such a text too. The copy also refuses a text with a directive. Go-yaml's
// encoder writes the directive alone for a text with one before its value,
// though a decode reads the value after the directive. So the test counts
// each refusal of a directive and does not read the text back.
//
// On each other text where the encoders differ, [checkReread] checks the
// copy against a decode of niceyaml.
func TestEncoderMarshalerTexts(t *testing.T) {
	t.Parallel()

	suite, err := yamltestsuite.TestSuites()
	require.NoError(t, err)
	require.NotEmpty(t, suite)

	files, err := filepath.Glob(filepath.Join("..", "yamlscan", "testdata", "corpus", "*", "*.yaml"))
	require.NoError(t, err)
	require.NotEmpty(t, files)

	texts := patchTestInputs(t)

	for _, input := range suite {
		texts = append(texts, string(input.InYAML))
	}

	for _, file := range files {
		src, err := os.ReadFile(file)
		require.NoError(t, err)

		texts = append(texts, string(src))
	}

	seen := map[string]bool{}
	differ := 0
	directives := 0

	for _, text := range texts {
		if seen[text] {
			continue
		}

		seen[text] = true

		v := rawYAML(text)

		want, wantErr := encodeText(func() ([]byte, error) { return up.Marshal(v) })
		got, gotErr := encodeText(func() ([]byte, error) { return yaml.Marshal(v) })

		if want == got && wantErr == gotErr {
			continue
		}

		differ++

		_, err := yaml.Marshal(v)
		if errors.Is(err, yaml.ErrDirective) {
			directives++

			continue
		}

		checkReread(t, text, got, gotErr, func() ([]byte, error) { return encoder.Marshal(t.Context(), v) })
	}

	// The scanner and the parser copies read some texts otherwise than
	// go-yaml, so the check runs. The texts of the suite hold directives.
	assert.Positive(t, differ)
	assert.Positive(t, directives)
}

// TestEncoderRegisteredMarshaler checks that the copy does not call a
// function of go-yaml's global registry, which go-yaml's encoder calls.
func TestEncoderRegisteredMarshaler(t *testing.T) {
	t.Parallel()

	up.RegisterCustomMarshaler(func(r registered) ([]byte, error) {
		return fmt.Appendf(nil, "registered %d", r.Count), nil
	})

	want, err := up.Marshal(registered{Count: 1})
	require.NoError(t, err)
	assert.Equal(t, "registered 1\n", string(want))

	got, err := yaml.Marshal(registered{Count: 1})
	require.NoError(t, err)
	assert.Equal(t, "count: 1\n", string(got))
}
