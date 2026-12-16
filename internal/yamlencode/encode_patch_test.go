package yamlencode_test

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/goccy/go-yaml/ast"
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
// the options for the type of a value in a field of an interface type. The
// value has a MarshalYAML method, which go-yaml's encoder calls.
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

// errKey is the error that the marshalers of the keys of
// TestEncoderMapKeyError return.
var errKey = errors.New("the key fails")

// badKey returns errKey from its MarshalYAML method.
type badKey struct{ S string }

func (badKey) MarshalYAML() (any, error) {
	return nil, errKey
}

// badText returns errKey from its MarshalText method.
type badText struct{ S string }

func (badText) MarshalText() ([]byte, error) {
	return nil, errKey
}

// emptyKey returns YAML with no node from its MarshalYAML method.
type emptyKey struct{ S string }

func (emptyKey) MarshalYAML() ([]byte, error) {
	return nil, nil
}

// funcKey is an int that a function of the options writes.
type funcKey int

// TestEncoderMapKeyError checks that the copy fails the encode of a map
// with the error of the encode of a key. Go-yaml's encoder drops the error
// and writes the key as fmt.Sprint formats it.
func TestEncoderMapKeyError(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		value    any
		err      error
		wantUp   string
		copied   []yaml.EncodeOption
		upstream []up.EncodeOption
	}{
		"a MarshalYAML method that fails": {
			value:  map[badKey]int{{"k"}: 1},
			err:    errKey,
			wantUp: "\"{k}\": 1\n",
		},
		"a MarshalText method that fails": {
			value:  map[badText]int{{"k"}: 1},
			err:    errKey,
			wantUp: "\"{k}\": 1\n",
		},
		"a MarshalYAML method that returns no node": {
			value:  map[emptyKey]int{{""}: 1},
			err:    yaml.ErrNoNode,
			wantUp: "\"{}\": 1\n",
		},
		"a function of the options that fails": {
			value: map[funcKey]int{7: 1},
			copied: []yaml.EncodeOption{
				yaml.CustomMarshaler(func(funcKey) ([]byte, error) { return nil, errKey }),
			},
			upstream: []up.EncodeOption{
				up.CustomMarshaler(func(funcKey) ([]byte, error) { return nil, errKey }),
			},
			err:    errKey,
			wantUp: "\"7\": 1\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := yaml.MarshalWithOptions(tc.value, tc.copied...)
			require.ErrorIs(t, err, tc.err)

			want, err := up.MarshalWithOptions(tc.value, tc.upstream...)
			require.NoError(t, err)
			assert.Equal(t, tc.wantUp, string(want))
		})
	}
}

// seqKey returns a sequence from its MarshalYAML method.
type seqKey struct{ S string }

func (seqKey) MarshalYAML() (any, error) {
	return []string{"a"}, nil
}

// TestEncoderCollectionKey checks that the copy writes a map key whose
// node is a bare sequence or mapping as an explicit key, in flow style.
// Go-yaml's encoder writes the key as fmt.Sprint formats it. The go-yaml
// printer puts the ":" of the explicit key on the line of the key. The
// encoder package moves it to the line below.
func TestEncoderCollectionKey(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		value  any
		want   string
		wantUp string
	}{
		"a MarshalYAML method that returns a sequence": {
			value:  map[seqKey]int{{"a"}: 1},
			want:   "? [a]: 1\n",
			wantUp: "\"{a}\": 1\n",
		},
		"an array": {
			value:  map[[1]string]int{{"a"}: 1},
			want:   "? [a]: 1\n",
			wantUp: "\"[a]\": 1\n",
		},
		"a struct": {
			value:  map[struct{ A string }]int{{"a"}: 1},
			want:   "? {a: a}: 1\n",
			wantUp: "\"{a}\": 1\n",
		},
		"a MapItem": {
			value:  map[up.MapItem]int{{Key: "a", Value: "b"}: 1},
			want:   "? {a: b}: 1\n",
			wantUp: "\"{a b}\": 1\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := yaml.Marshal(tc.value)
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))

			gotUp, err := up.Marshal(tc.value)
			require.NoError(t, err)
			assert.Equal(t, tc.wantUp, string(gotUp))
		})
	}
}

// TestEncoderMapItemMapping checks that the copy makes a bare MapItem as a
// block mapping of one value, as the parser reads the text of the item.
// Go-yaml's encoder makes a lone mapping value.
func TestEncoderMapItemMapping(t *testing.T) {
	t.Parallel()

	item := up.MapItem{Key: "k", Value: "v"}

	var copied, upstream strings.Builder

	got, err := yaml.NewEncoder(&copied).EncodeToNode(item)
	require.NoError(t, err)

	mapping, ok := got.(*ast.MappingNode)
	require.True(t, ok, "copy makes %T", got)
	require.Len(t, mapping.Values, 1)
	assert.False(t, mapping.IsFlowStyle)
	assert.Equal(t, "k: v", mapping.String())

	gotUp, err := up.NewEncoder(&upstream).EncodeToNode(item)
	require.NoError(t, err)
	assert.IsType(t, &ast.MappingValueNode{}, gotUp)
}

// TestEncoderMapItemKey checks that the copy writes the key of a MapItem
// that is not a string by the rule of the key of a Go map. Go-yaml's
// encoder asserts the key to a string and panics.
func TestEncoderMapItemKey(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		value any
		want  string
	}{
		"int key": {
			value: up.MapSlice{{Key: 1, Value: 2}},
			want:  "1: 2\n",
		},
		"bool key": {
			value: up.MapSlice{{Key: true, Value: "b"}},
			want:  "true: b\n",
		},
		"float key": {
			value: up.MapSlice{{Key: 1.5, Value: "a"}},
			want:  "1.5: a\n",
		},
		"nil key": {
			value: up.MapSlice{{Key: nil, Value: "a"}},
			want:  "null: a\n",
		},
		"int key of a bare map item": {
			value: up.MapItem{Key: 1, Value: 2},
			want:  "1: 2\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := yaml.Marshal(tc.value)
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))

			assert.Panics(t, func() {
				//nolint:errcheck // The call panics before it returns.
				_, _ = up.Marshal(tc.value)
			})
		})
	}
}

// TestEncoderNilMapKey checks that the copy writes a nil interface key of
// a Go map as null. Go-yaml's encoder looks the value up by the key and
// panics.
func TestEncoderNilMapKey(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		value any
		want  string
	}{
		"nil key": {
			value: map[any]any{nil: 1},
			want:  "null: 1\n",
		},
		"nil key beside other keys": {
			value: map[any]int{nil: 1, "a": 2, 0: 3},
			want:  "0: 3\nnull: 1\na: 2\n",
		},
		"nested nil key": {
			value: map[string]map[any]any{"k": {nil: nil}},
			want:  "k:\n  null: null\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := yaml.Marshal(tc.value)
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))

			assert.Panics(t, func() {
				//nolint:errcheck // The call panics before it returns.
				_, _ = up.Marshal(tc.value)
			})
		})
	}
}

// TestEncoderNaNMapKey checks that the copy writes the value under a NaN
// key of a Go map. Go-yaml's encoder looks the value up by the key, which
// does not equal itself, and writes null.
func TestEncoderNaNMapKey(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		value  any
		want   string
		wantUp string
	}{
		"NaN key": {
			value:  map[float64]int{math.NaN(): 1},
			want:   ".nan: 1\n",
			wantUp: ".nan: null\n",
		},
		"NaN key beside another key": {
			value:  map[any]int{math.NaN(): 1, "a": 2},
			want:   ".nan: 1\na: 2\n",
			wantUp: ".nan: null\na: 2\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := yaml.Marshal(tc.value)
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))

			gotUp, err := up.Marshal(tc.value)
			require.NoError(t, err)
			assert.Equal(t, tc.wantUp, string(gotUp))
		})
	}
}

// TestEncoderMapKeyOrder checks that the copy writes the keys of a Go map
// whose [fmt.Sprint] texts are equal in one order on every encode.
// Go-yaml's encoder writes such keys in the random order of the map.
func TestEncoderMapKeyOrder(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		value any
		want  string
	}{
		"string and int keys": {
			value: map[any]int{"1": 1, 1: 2},
			want:  "1: 2\n\"1\": 1\n",
		},
		"float and int keys": {
			value: map[any]any{1.0: 1.0, 1: 1},
			want:  "1.0: 1.0\n1: 1\n",
		},
		"array keys": {
			value: map[[2]any]int{{1, "1"}: 1, {"1", 1}: 2},
			want:  "? [\"1\", 1]: 2\n? [1, \"1\"]: 1\n",
		},
		"NaN keys": {
			value: map[float64]int{math.NaN(): 1, math.NaN(): 2},
			want:  ".nan: 1\n.nan: 2\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for range 100 {
				got, err := yaml.Marshal(tc.value)
				require.NoError(t, err)
				require.Equal(t, tc.want, string(got))
			}
		})
	}
}
