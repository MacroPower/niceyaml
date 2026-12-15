package yamldecode_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	up "github.com/goccy/go-yaml"
	yamltestsuite "github.com/goccy/go-yaml/testdata/yaml-test-suite"

	yaml "go.jacobcolvin.com/niceyaml/internal/yamldecode"
)

// decodeStream decodes every document of a stream into an any with decode.
// It returns the value of each document, and the text of the error or the
// panic that ended the stream.
func decodeStream(
	decode func(v any) error,
) (values []any, errText string) { //nolint:nonamedreturns // The recover sets them.
	defer func() {
		if p := recover(); p != nil {
			errText = fmt.Sprintf("panic: %v", p)
		}
	}()

	for len(values) <= 1000 {
		var v any

		err := decode(&v)
		if errors.Is(err, io.EOF) {
			return values, ""
		}

		if err != nil {
			return values, err.Error()
		}

		values = append(values, v)
	}

	return values, "more than 1000 documents"
}

// parsedInput names the patch of the parser copy that changes the reading
// of an input of the YAML test suite.
type parsedInput struct {
	// The patch that changes the reading.
	patch string
	// The copy decodes the input. Otherwise the copy refuses it, and
	// go-yaml's decoder refuses it at another token unless upstreamDecodes
	// is set.
	decodes bool
	// Go-yaml's decoder decodes the input.
	upstreamDecodes bool
}

// parsedInputs holds each input of the YAML test suite, by its name, that
// a patch of the parser copy in internal/yamlparse parses otherwise than
// go-yaml's parser. Go-yaml's decoder refuses each of these inputs, except
// an entry with upstreamDecodes, which go-yaml's decoder decodes. The copy
// refuses such an entry, or it decodes the entry to another value when the
// entry also sets decodes. The patch test of the parser copy records how
// the copy reads each of them.
var parsedInputs = map[string]parsedInput{
	// "[: empty key]": the parser copy reads a pair with an empty key.
	"empty-implicit-key-in-single-pair-flow-sequences": {
		patch:   "11-empty-key-in-flow-sequence",
		decodes: true,
	},
	// "? - Detroit Tigers\n  - Chicago cubs\n:": the parser copy reads the
	// block sequence as the node of an explicit key.
	"spec-example-2-11-mapping-between-sequences": {
		patch:   "34-block-sequence-key-in-block-mapping",
		decodes: true,
	},
	// "complex1:\n  ? - a\n": the parser copy reads the block sequence as
	// the node of an explicit key. It then refuses the folded scalar of
	// complex3, because go-yaml's lexer gives the scalar an empty content
	// and reads "b" on its own.
	"various-combinations-of-explicit-block-mappings": {
		patch: "34-block-sequence-key-in-block-mapping",
	},
	// "? # lala\n - seq1\n: # lala": the parser copy reads the block
	// sequence below the "?" as the node of an explicit key.
	"various-trailing-comments": {
		patch:   "34-block-sequence-key-in-block-mapping",
		decodes: true,
	},
	// The same key as in the other input.
	"various-trailing-comments-1-3": {
		patch:   "34-block-sequence-key-in-block-mapping",
		decodes: true,
	},
	// Spec example 8.19 holds the explicit key of the compact mapping
	// "earth: blue". The parser copy reads that mapping as the node of the
	// key.
	"spec-example-8-19-compact-block-mappings": {
		patch:   "45-compact-mapping-key-in-block-mapping",
		decodes: true,
	},
	// "? []: x": the parser copy reads the flow sequence as the first key
	// of a compact mapping in the node of the explicit key. So it decodes
	// {{[]: x}: null}.
	"question-mark-edge-cases/01": {
		patch:   "76-flow-collection-key-of-compact-mapping-in-explicit-key",
		decodes: true,
	},
	// "{a: [b, c], [d, e]: f}": the parser copy reads a flow collection at
	// the start of an entry of a flow mapping as a key.
	"flow-sequence-in-flow-mapping": {
		patch:   "20-flow-collection-implicit-key",
		decodes: true,
	},
	// "{ &a [a, &b b]: *b, *a: [c, *b, d]}": the parser copy reads the
	// anchored flow sequence as a key. The keys &a [a, &b b] and *a are
	// one node, so the copy refuses them as a duplicate key.
	"aliases-in-flow-objects": {
		patch: "20-flow-collection-implicit-key",
	},
	// "[ a, [ [[b,c]]: d, e]]: 23": a ":" follows a flow collection at the
	// start of an entry of a flow sequence on its line. The parser copy
	// reads the collection as the key of a single pair.
	"nested-implicit-complex-keys": {
		patch:   "20-flow-collection-implicit-key",
		decodes: true,
	},
	// "{foo\n: bar}": the parser copy reads a plain key of a flow mapping
	// on a line above its ":".
	"flow-mapping-colon-on-line-after-key/02": {
		patch:   "22-implicit-key-above-colon-in-flow-mapping",
		decodes: true,
	},
	// "k: {\n k\n :\n v\n }": the parser copy reads the plain key of the
	// flow mapping on a line above its ":".
	"flow-collections-over-many-lines/01": {
		patch:   "22-implicit-key-above-colon-in-flow-mapping",
		decodes: true,
	},
	// "k: {\nk\n:\nv\n}": YAML refuses the lines of the flow mapping at
	// the column of the block key that holds it. Neither parser checks
	// that column, so both decoders read "k: {\n'k'\n:\nv\n}". The parser
	// copy reads the plain key the same way. The scanner of
	// internal/yamlscan refuses the text, so the parse of a Source does
	// too.
	"flow-collections-over-many-lines/00": {
		patch:   "22-implicit-key-above-colon-in-flow-mapping",
		decodes: true,
	},
	// "[flow]: block": the parser copy reads a flow collection that starts
	// a block entry as the implicit key of a pair of a block mapping when a
	// ":" follows it on its line.
	"implicit-flow-mapping-key-on-one-line": {
		patch:   "44-flow-collection-implicit-key-in-block-mapping",
		decodes: true,
	},
	// "&mapping\n&key [ &item a, b, c ]: value": the parser copy reads the
	// anchored flow sequence as the key of the anchored mapping.
	"mapping-key-and-flow-sequence-item-anchors": {
		patch:   "44-flow-collection-implicit-key-in-block-mapping",
		decodes: true,
	},
	// "{ first: Sammy, last: Sosa }:": the parser copy reads the flow
	// mapping as the key of a pair whose value is the block mapping below
	// it.
	"spec-example-6-12-separation-spaces": {
		patch:   "44-flow-collection-implicit-key-in-block-mapping",
		decodes: true,
	},
	// "? &a a\n: &b b\n: *a": the parser copy reads the second ":" as the
	// start of a pair with an empty key, so it decodes {a: b, null: a}.
	// Go-yaml reads "&b b" as the key of that ":", and its decoder decodes
	// {a: {b: a}}.
	"aliases-in-explicit-block-mapping": {
		patch:           "68-empty-key-in-block-mapping",
		decodes:         true,
		upstreamDecodes: true,
	},
	// `%YAML 1.2\n%YAML 1.2\n---`: the parser copy refuses the second
	// %YAML directive. Go-yaml refuses the first directive.
	"duplicate-yaml-directive": {
		patch: "50-directives-before-header",
	},
	// "- !!str\n-\n  !!null : a": the parser copy gives the tag of the
	// first entry a null. On the tokens of go-yaml's lexer, it then refuses
	// the key "!!null" on the line below the second "-". Go-yaml refuses
	// the second "-" as the content of the tag.
	"tags-on-empty-scalars": {
		patch: "64-empty-scalar-tag-in-block-collection",
	},
	// "plain key: in-line value\n: # Both empty": the parser copy reads a
	// ":" without a key on its line as the start of a pair with an empty
	// key.
	"spec-example-8-18-implicit-block-mapping-entries": {
		patch:   "68-empty-key-in-block-mapping",
		decodes: true,
	},
	// ":\n\n\n": the same reading, with a ":" that opens the input.
	"empty-lines-at-end-of-document": {
		patch:   "68-empty-key-in-block-mapping",
		decodes: true,
	},
	// ":": the same reading as in empty-lines-at-end-of-document.
	"single-character-streams/01": {
		patch:   "68-empty-key-in-block-mapping",
		decodes: true,
	},
	// "- :": the same reading in an entry of a block sequence.
	"syntax-character-edge-cases/00": {
		patch:   "68-empty-key-in-block-mapping",
		decodes: true,
	},
	// ": a\n: b": the parser copy reads two pairs with an empty key, and it
	// refuses the second null key as a repeat of the first. Go-yaml refuses
	// the first ":".
	"block-mapping-with-missing-keys": {
		patch: "68-empty-key-in-block-mapping",
	},
	// "key: &x\n!!map\n  a: b": the parser copy gives the anchor a null. It
	// refuses the tag at the column of the key as a node that does not
	// start a pair. Go-yaml refuses the tag in the value of the key.
	"node-anchor-not-indented": {
		patch: "132-node-at-key-column-below-empty-properties",
	},
	// "--- !prefix!B": the %TAG directive of the input declares "!prefix!"
	// only for the first document. The parser copy refuses the undeclared
	// handle of the second document. Go-yaml reads a local tag, and its
	// decoder decodes three mappings.
	"tag-shorthand-used-in-documents-but-only-defined-in-the-first": {
		patch:           "148-undeclared-tag-handle",
		upstreamDecodes: true,
	},
	// "implicit: entry,\n?\n}": the parser copy reads the "?" before a
	// line break as the indicator of an explicit key without a node, so
	// it decodes the key null. Go-yaml's lexer reads that "?" as a plain
	// scalar, and go-yaml decodes the key "?".
	"spec-example-7-16-flow-mapping-entries": {
		patch:           "147-key-indicator-before-line-break",
		decodes:         true,
		upstreamDecodes: true,
	},
	// "?\n- a\n- b\n:\n- c\n- d": the parser copy reads the "?" before a
	// line break as the indicator of an explicit key, and the block
	// sequence at the column of the "?" as the node of the key. Go-yaml's
	// lexer reads that "?" as a plain scalar, and go-yaml refuses the "-"
	// after it.
	"zero-indented-sequences-in-explicit-mapping-keys": {
		patch:   "147-key-indicator-before-line-break",
		decodes: true,
	},
	// "- ? : x": both decoders refuse the input at the same token. The
	// snippet of the error of the copy keeps the space between the "-"
	// and the "?". Go-yaml's lexer leaves that space out of its tokens.
	"question-mark-edge-cases/00": {
		patch: "175-key-indicator-indent-in-error-snippet",
	},
	// "{\n  ? Foo :,\n  : bar,\n}": both decoders refuse the second ":".
	// The snippet of the error of the copy shows the "?" and the second
	// ":" each on its own line. Go-yaml shows the "?" on the line of the
	// "{", and the ":" on the line of the "?". Patch 181 of the parser
	// copy puts the text before the ":" back.
	"spec-example-7-3-completely-empty-flow-nodes": {
		patch: "175-key-indicator-indent-in-error-snippet",
	},
	// "-\n  ? &d\n-\n  ? &e\n  : &a": both decoders refuse the undefined
	// anchor. The snippet of the error of the copy shows each "?" on its
	// own line. Go-yaml shows the "?" of "&e" on the line of the "-" above
	// it.
	"anchors-on-empty-scalars": {
		patch: "175-key-indicator-indent-in-error-snippet",
	},
	// "key1: &alias value1\n&b *alias : value2": both decoders refuse the
	// alias key. The snippet of the error of the copy keeps the space
	// before the ":". Go-yaml's lexer leaves that space out of its tokens.
	"anchor-and-alias-as-mapping-key": {
		patch: "181-value-indicator-indent-in-error-snippet",
	},
	// "{\n key: value, : empty key\n}": both decoders refuse the empty
	// key. The snippet of the error of the copy keeps the space before the
	// ":". Go-yaml's lexer leaves that space out of its tokens.
	"empty-keys-in-block-and-flow-mapping": {
		patch: "181-value-indicator-indent-in-error-snippet",
	},
	// "? -\n:\t": both decoders refuse the tab. The snippet of the error
	// of the copy shows the ":" on its own line. Go-yaml shows it on the
	// line of the "?".
	"tabs-in-various-contexts/007": {
		patch: "181-value-indicator-indent-in-error-snippet",
	},
	// Both decoders refuse the tab of "? Key:\n:\tkey". The snippet of the
	// error of the copy shows the second ":" on its own line. Go-yaml
	// shows it on the line of the "?".
	"tabs-in-various-contexts/009": {
		patch: "181-value-indicator-indent-in-error-snippet",
	},
}

// TestDecoderDecodeSuite compares the copy with go-yaml's decoder on every
// input of the YAML test suite. Each input decodes as a stream into an any,
// with plain maps and with ordered maps. On the inputs of parsedInputs,
// the test checks that go-yaml's decoder refuses the input. It checks that
// the copy decodes the input, or that the copy refuses it with another
// error, so each entry stays needed. On an entry with upstreamDecodes, it
// checks that go-yaml's decoder decodes the input. It then checks that the
// copy refuses the input, or, when the entry also sets decodes, that the
// copy decodes the input to another value.
func TestDecoderDecodeSuite(t *testing.T) {
	t.Parallel()

	suite, err := yamltestsuite.TestSuites()
	require.NoError(t, err)
	require.NotEmpty(t, suite)

	// Each key must name an input of the suite, so that its entry exempts
	// that input.
	names := map[string]bool{}
	for _, input := range suite {
		names[input.Name] = true
	}

	for name := range parsedInputs {
		require.True(t, names[name], "no input of the suite has the name %q", name)
	}

	modes := map[string]struct {
		upstream []up.DecodeOption
		copied   []yaml.DecodeOption
	}{
		"plain maps": {},
		"ordered maps": {
			upstream: []up.DecodeOption{up.UseOrderedMap()},
			copied:   []yaml.DecodeOption{yaml.UseOrderedMap()},
		},
	}

	for name, mode := range modes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for _, input := range suite {
				want, wantErr := decodeStream(up.NewDecoder(bytes.NewReader(input.InYAML), mode.upstream...).Decode)
				got, gotErr := decodeStream(yaml.NewDecoder(bytes.NewReader(input.InYAML), mode.copied...).Decode)

				if in, ok := parsedInputs[input.Name]; ok {
					assertParsedInput(t, in, input.Name, want, got, wantErr, gotErr)

					continue
				}

				assert.Equal(t, want, got, input.Name)
				assert.Equal(t, wantErr, gotErr, input.Name)
			}
		})
	}
}

// assertParsedInput checks the decodes of the input name of the YAML test
// suite, an entry of parsedInputs, as TestDecoderDecodeSuite describes.
// Want and wantErr hold the decode of go-yaml's decoder, and got and gotErr
// hold the decode of the copy.
func assertParsedInput(t *testing.T, in parsedInput, name string, want, got []any, wantErr, gotErr string) {
	t.Helper()

	if in.upstreamDecodes {
		assert.Empty(t, wantErr, "%s: %s", name, in.patch)
	} else {
		assert.NotEmpty(t, wantErr, "%s: %s", name, in.patch)
	}

	switch {
	case in.decodes:
		assert.Empty(t, gotErr, "%s: %s", name, in.patch)

		if in.upstreamDecodes {
			assert.NotEqual(t, want, got, "%s: %s", name, in.patch)
		}

	case in.upstreamDecodes:
		assert.NotEmpty(t, gotErr, "%s: %s", name, in.patch)
	default:
		assert.NotEmpty(t, gotErr, "%s: %s", name, in.patch)
		assert.NotEqual(t, wantErr, gotErr, "%s: %s", name, in.patch)
	}
}
