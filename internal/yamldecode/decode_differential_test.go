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

// parsedInputs holds each input of the YAML test suite, by its name, that
// a patch of the parser copy in internal/yamlparse parses otherwise than
// go-yaml's parser. The value names the patch. The copy decodes each of
// these inputs, where go-yaml's decoder refuses it. The patch test of the
// parser copy records how the copy reads each of them.
var parsedInputs = map[string]string{
	// "[: empty key]": the parser copy reads a pair with an empty key.
	"empty-implicit-key-in-single-pair-flow-sequences": "11-empty-key-in-flow-sequence",
}

// TestDecoderDecodeSuite compares the copy with go-yaml's decoder on every
// input of the YAML test suite. Each input decodes as a stream into an any,
// with plain maps and with ordered maps. On the inputs of parsedInputs,
// the test checks that the copy decodes the input and that go-yaml's
// decoder refuses it, so each entry stays needed.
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

				if patch, ok := parsedInputs[input.Name]; ok {
					assert.NotEmpty(t, wantErr, "%s: %s", input.Name, patch)
					assert.Empty(t, gotErr, "%s: %s", input.Name, patch)

					continue
				}

				assert.Equal(t, want, got, input.Name)
				assert.Equal(t, wantErr, gotErr, input.Name)
			}
		})
	}
}
