package yamltest

import (
	"bytes"
	"encoding/json"
	"math"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/niceyaml"
)

// RequireReadsAsJSON fails the test unless a decode of niceyaml reads yml,
// YAML text, as the value that [encoding/json] reads from js, JSON text.
// It decodes yml with [niceyaml.Source.DecodeInto], as a program that
// reads a file through niceyaml does.
//
// Strings, bools, and null match when they are equal, and objects match
// mappings with the same keys. An integer of js matches an integer of the
// same value, whatever the Go type of the two. Every other number of js
// matches the float64 that [json.Number.Float64] returns for it.
func RequireReadsAsJSON(tb testing.TB, js, yml string) {
	tb.Helper()

	dec := json.NewDecoder(bytes.NewReader([]byte(js)))
	dec.UseNumber()

	var want, got any

	require.NoError(tb, dec.Decode(&want), "decode the JSON %q", js)
	require.NoError(tb, niceyaml.NewSourceFromString(yml).DecodeInto(tb.Context(), &got), "decode the YAML %q", yml)
	require.Equal(tb, sameNumbers(tb, want), sameNumbers(tb, got), "the YAML %q of the JSON %q", yml, js)
}

// sameNumbers returns v, a value that encoding/json or a decode of
// niceyaml reads, with each integer as an int64 when an int64 holds it. It
// returns every other integer as a uint64 and each other number as a
// float64.
func sameNumbers(tb testing.TB, v any) any {
	tb.Helper()

	switch x := v.(type) {
	case json.Number:
		i, err := strconv.ParseInt(x.String(), 10, 64)
		if err == nil {
			return i
		}

		u, err := strconv.ParseUint(x.String(), 10, 64)
		if err == nil {
			return u
		}

		f, err := x.Float64()
		require.NoError(tb, err, "the JSON number %s", x)

		return f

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
			out[i] = sameNumbers(tb, e)
		}

		return out

	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = sameNumbers(tb, e)
		}

		return out

	default:
		return v
	}
}
