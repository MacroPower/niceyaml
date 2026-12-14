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
	// The copy decodes the input. Otherwise both decoders refuse it, at
	// different tokens.
	decodes bool
	// Go-yaml's decoder decodes the input, and the copy refuses it.
	upstreamDecodes bool
}

// parsedInputs holds each input of the YAML test suite, by its name, that
// a patch of the parser copy in internal/yamlparse parses otherwise than
// go-yaml's parser. Go-yaml's decoder refuses each of these inputs, except
// an entry with upstreamDecodes, which go-yaml's decoder decodes and the
// copy refuses. The patch test of the parser copy records how the copy
// reads each of them.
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
	// "? &a a\n: &b b\n: *a": the parser copy refuses "&b b" as an
	// implicit key on a line above its ":". Go-yaml reads it as that key,
	// and its decoder decodes {a: {b: a}}.
	"aliases-in-explicit-block-mapping": {
		patch:           "42-implicit-key-above-colon-in-block-mapping",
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
}

// TestDecoderDecodeSuite compares the copy with go-yaml's decoder on every
// input of the YAML test suite. Each input decodes as a stream into an any,
// with plain maps and with ordered maps. On the inputs of parsedInputs,
// the test checks that go-yaml's decoder refuses the input. It checks that
// the copy decodes the input, or that the copy refuses it with another
// error, so each entry stays needed. On an entry with upstreamDecodes, it
// checks that go-yaml's decoder decodes the input and that the copy
// refuses it.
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
					if in.upstreamDecodes {
						assert.Empty(t, wantErr, "%s: %s", input.Name, in.patch)
						assert.NotEmpty(t, gotErr, "%s: %s", input.Name, in.patch)

						continue
					}

					assert.NotEmpty(t, wantErr, "%s: %s", input.Name, in.patch)

					if in.decodes {
						assert.Empty(t, gotErr, "%s: %s", input.Name, in.patch)
					} else {
						assert.NotEmpty(t, gotErr, "%s: %s", input.Name, in.patch)
						assert.NotEqual(t, wantErr, gotErr, "%s: %s", input.Name, in.patch)
					}

					continue
				}

				assert.Equal(t, want, got, input.Name)
				assert.Equal(t, wantErr, gotErr, input.Name)
			}
		})
	}
}
