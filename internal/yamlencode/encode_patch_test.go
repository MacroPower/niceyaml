package yamlencode_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	up "github.com/goccy/go-yaml"

	yaml "go.jacobcolvin.com/niceyaml/internal/yamlencode"
)

// TestEncoderMarshalerInsideInterface checks that the copy calls the
// marshaler of the options for the type of a value inside an interface,
// ahead of a method of the value. Go-yaml's encoder calls the method.
func TestEncoderMarshalerInsideInterface(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		value    any
		copied   yaml.EncodeOption
		upstream up.EncodeOption
		want     string
		wantUp   string
	}{
		"a MarshalYAML method that returns YAML": {
			value:    rawYAML("method"),
			copied:   yaml.CustomMarshaler(func(rawYAML) ([]byte, error) { return []byte("function"), nil }),
			upstream: up.CustomMarshaler(func(rawYAML) ([]byte, error) { return []byte("function"), nil }),
			want:     "k: function\n",
			wantUp:   "k: method\n",
		},
		"a MarshalYAML method that returns a value": {
			value:    valueMarshaler{v: "method"},
			copied:   yaml.CustomMarshaler(func(valueMarshaler) ([]byte, error) { return []byte("function"), nil }),
			upstream: up.CustomMarshaler(func(valueMarshaler) ([]byte, error) { return []byte("function"), nil }),
			want:     "k: function\n",
			wantUp:   "k: method\n",
		},
		"a MarshalText method": {
			value:    textMarshaler("method"),
			copied:   yaml.CustomMarshaler(func(textMarshaler) ([]byte, error) { return []byte("function"), nil }),
			upstream: up.CustomMarshaler(func(textMarshaler) ([]byte, error) { return []byte("function"), nil }),
			want:     "k: function\n",
			wantUp:   "k: method\n",
		},
		"a duration": {
			value:    time.Second,
			copied:   yaml.CustomMarshaler(func(time.Duration) ([]byte, error) { return []byte("function"), nil }),
			upstream: up.CustomMarshaler(func(time.Duration) ([]byte, error) { return []byte("function"), nil }),
			want:     "k: function\n",
			wantUp:   "k: 1s\n",
		},
		"a pointer": {
			value:    new(rawYAML("method")),
			copied:   yaml.CustomMarshaler(func(*rawYAML) ([]byte, error) { return []byte("function"), nil }),
			upstream: up.CustomMarshaler(func(*rawYAML) ([]byte, error) { return []byte("function"), nil }),
			want:     "k: function\n",
			wantUp:   "k: method\n",
		},
		"a nil pointer": {
			// The copy writes the nil pointer as null, as it writes one in
			// a slot of its type.
			value:    (*rawYAML)(nil),
			copied:   yaml.CustomMarshaler(func(*rawYAML) ([]byte, error) { return []byte("function"), nil }),
			upstream: up.CustomMarshaler(func(*rawYAML) ([]byte, error) { return []byte("function"), nil }),
			want:     "k: null\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			v := map[string]any{"k": tc.value}

			got, err := yaml.MarshalWithOptions(v, tc.copied)
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))

			if tc.wantUp == "" {
				return
			}

			want, err := up.MarshalWithOptions(v, tc.upstream)
			require.NoError(t, err)
			assert.Equal(t, tc.wantUp, string(want))
		})
	}
}

// TestEncoderMarshalerInField checks that the copy calls the marshaler of
// the options for the type of a value in a field of an interface type.
// The value has a MarshalYAML method, which go-yaml's encoder calls.
func TestEncoderMarshalerInField(t *testing.T) {
	t.Parallel()

	v := struct {
		M up.BytesMarshaler `yaml:"m"`
	}{M: rawYAML("method")}

	got, err := yaml.MarshalWithOptions(v, yaml.CustomMarshalerContext(
		func(context.Context, rawYAML) ([]byte, error) { return []byte("function"), nil },
	))
	require.NoError(t, err)
	assert.Equal(t, "m: function\n", string(got))
}
