package yamlencode_test

import (
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	yaml "go.jacobcolvin.com/niceyaml/internal/yamlencode"
)

func TestJSONValue(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		want  any
		err   error
		input string
		msg   string
	}{
		"a string":            {input: `"\n"`, want: "\n"},
		"a bool":              {input: `true`, want: true},
		"null":                {input: ` null `, want: nil},
		"an integer":          {input: `-12`, want: int64(-12)},
		"negative zero":       {input: `-0`, want: int64(0)},
		"an integer of int64": {input: `-9223372036854775808`, want: int64(-9223372036854775808)},
		"an integer of uint64": {
			input: `18446744073709551615`,
			want:  uint64(18446744073709551615),
		},
		"an exponent":        {input: `1e3`, want: float64(1000)},
		"a decimal point":    {input: `1.0`, want: float64(1)},
		"a large exponent":   {input: `1e20`, want: float64(1e20)},
		"the smallest float": {input: `5e-324`, want: 5e-324},
		"an object in the order of its keys": {
			input: `{"b": {}, "a": [], "<<": [1, "x"]}`,
			want: yaml.MapSlice{
				{Key: "b", Value: yaml.MapSlice{}},
				{Key: "a", Value: []any{}},
				{Key: "<<", Value: []any{int64(1), "x"}},
			},
		},
		"an integer past uint64": {
			input: `18446744073709551616`,
			msg:   "the JSON integer 18446744073709551616 is outside the range of int64 and uint64",
		},
		"an integer before int64": {
			input: `-9223372036854775809`,
			msg:   "the JSON integer -9223372036854775809 is outside the range of int64 and uint64",
		},
		"an integer of 400 digits": {
			input: "1" + strings.Repeat("0", 399),
			msg:   "the JSON integer 1" + strings.Repeat("0", 399) + " is outside the range of int64 and uint64",
		},
		"a number past float64": {
			input: `[-1e400]`,
			msg:   "the JSON number -1e400 is beyond the range of float64",
		},
		"a repeated key": {
			input: `{"a": 1, "b": {"a": 1, "a": 2}}`,
			msg:   `mapping key "a" already defined`,
		},
		"a second value": {
			input: `1 2`,
			msg:   "text after the JSON value",
		},
		"a word after the value": {
			input: `{} x`,
			msg:   "invalid character 'x' looking for beginning of value",
		},
		"YAML": {
			input: `a: 1`,
			msg:   "invalid character 'a' looking for beginning of value",
		},
		"a comma at the end of an array": {
			input: `[1,]`,
			msg:   "invalid character ',' looking for beginning of value",
		},
		"empty text": {
			input: ``,
			err:   io.ErrUnexpectedEOF,
		},
		"a space": {
			input: ` `,
			err:   io.ErrUnexpectedEOF,
		},
		"an object that ends after its key": {
			input: `{"a":`,
			err:   io.ErrUnexpectedEOF,
		},
		"an array that ends after a value": {
			input: `[1 `,
			err:   io.ErrUnexpectedEOF,
		},
		"a string that does not end": {
			input: `"a`,
			err:   io.ErrUnexpectedEOF,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := yaml.JSONValue([]byte(tc.input))
			if tc.err != nil || tc.msg != "" {
				require.Error(t, err)
				assert.ErrorContains(t, err, "decode the JSON of a MarshalJSON method: "+tc.msg)

				if tc.err != nil {
					require.ErrorIs(t, err, tc.err)
				}

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}
