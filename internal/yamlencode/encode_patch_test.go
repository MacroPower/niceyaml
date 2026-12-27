package yamlencode_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"runtime"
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
// with the error of the encode of a key, as it fails with the error of a
// value. Go-yaml's encoder drops the error and writes the key as
// fmt.Sprint formats it.
func TestEncoderMapKeyError(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		value    any
		err      error
		msg      string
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
		"a type that the encoder cannot write": {
			value:  map[complex128]int{1: 1},
			msg:    "unknown value type complex128",
			wantUp: "(1+0i): 1\n",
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
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
			}

			require.ErrorContains(t, err, tc.msg)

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

// taggedSeqKey returns a sequence under a tag from its MarshalYAML method.
type taggedSeqKey struct{ S string }

func (taggedSeqKey) MarshalYAML() ([]byte, error) {
	return []byte("!t [a]"), nil
}

// TestEncoderCollectionKey checks that the copy writes a map key whose
// node is a sequence or a mapping as an explicit key, in flow style.
// Go-yaml's encoder writes a bare collection key as fmt.Sprint formats it,
// and a decode reads neither text back as the key. It writes a collection
// key under a tag as an implicit key, which go-yaml's parser refuses.
//
// Go-yaml's parser refuses a block collection in an explicit key, as in
// "? - a", so the copy sets flow style on the key. The copy puts the "?"
// at the column of the mapping, and a block collection there can sit at
// another column. The go-yaml printer puts the ":" of the explicit key on
// the line of the key. The encoder package moves it to the line below.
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
		"a MarshalYAML method that returns a sequence under a tag": {
			value:  map[taggedSeqKey]int{{"a"}: 1},
			want:   "? !t [a]: 1\n",
			wantUp: "!t [a]: 1\n",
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

// TestEncoderMapItemUnderAnchor checks that a MapItem under an anchor
// writes as a block mapping below the anchor. Go-yaml's encoder makes a
// lone mapping value, which its printer writes on the line of the anchor.
// The parser refuses that text.
func TestEncoderMapItemUnderAnchor(t *testing.T) {
	t.Parallel()

	v := struct {
		M up.MapItem `yaml:"m,anchor=x"`
	}{M: up.MapItem{Key: "k", Value: "v"}}

	got, err := yaml.Marshal(v)
	require.NoError(t, err)
	assert.Equal(t, "m: &x\n  k: v\n", string(got))

	gotUp, err := up.Marshal(v)
	require.NoError(t, err)
	assert.Equal(t, "m: &x   k: v\n", string(gotUp))
}

// TestEncoderJSONMarshaler checks the YAML that the copy writes for the
// JSON of a MarshalJSON method under UseJSONMarshaler. The copy decodes
// the JSON with [yaml.JSONValue] and writes the value as it writes a Go
// value. Go-yaml's encoder converts the JSON to YAML and reads that YAML
// as the YAML of a marshaler. Go-yaml's decoder reads the number 1e3 of
// that YAML as a string, and its parser reads a string that opens with a
// question mark and a space as a mapping.
func TestEncoderJSONMarshaler(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		json   string
		flow   bool
		want   string
		wantUp string
	}{
		"exponent": {
			json:   `1e3`,
			want:   "k: 1000.0\n",
			wantUp: "k: 1e3\n",
		},
		// The copy writes a string node. The encoder package quotes the
		// text of such a node where it does not read back.
		"string that starts with a question mark": {
			json:   `"? x"`,
			want:   "k: ? x\n",
			wantUp: "k:\n  ? x:\n",
		},
		"object under the flow option": {
			json:   `{"a": [1]}`,
			flow:   true,
			want:   "{k: {a: [1]}}\n",
			wantUp: "{k:\n  a:\n  - 1}\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			v := map[string]any{"k": rawJSON(tc.json)}

			got, err := yaml.MarshalWithOptions(v, yaml.UseJSONMarshaler(), yaml.Flow(tc.flow))
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))

			gotUp, err := up.MarshalWithOptions(v, up.UseJSONMarshaler(), up.Flow(tc.flow))
			require.NoError(t, err)
			assert.Equal(t, tc.wantUp, string(gotUp))
		})
	}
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

// TestEncoderInlineFieldNamedLikeKey checks that the copy encodes a struct
// with an inline field whose name is also the key of another field. The
// inline field does not write a key of its own name. Go-yaml's encoder
// refuses such a struct.
func TestEncoderInlineFieldNamedLikeKey(t *testing.T) {
	t.Parallel()

	type fields struct {
		W int `yaml:"w"`
	}

	tcs := map[string]struct {
		value any
		want  string
		err   string
	}{
		"inline map before the key": {
			value: struct {
				V map[string]int `yaml:",inline"`
				X int            `yaml:"v"`
			}{V: map[string]int{"v": 3, "w": 2}, X: 1},
			want: "w: 2\nv: 1\n",
		},
		"inline struct after the key": {
			value: struct {
				X int    `yaml:"v"`
				V fields `yaml:",inline"`
			}{X: 1, V: fields{W: 2}},
			want: "v: 1\nw: 2\n",
		},
		"inline field with a named anchor": {
			value: struct {
				V *fields `yaml:",inline,anchor=x"`
				X int     `yaml:"v"`
			}{V: &fields{W: 2}, X: 1},
			want: "&x\n  w: 2\n  v: 1\n",
		},
		"two fields that write one key": {
			value: struct {
				V map[string]int `yaml:",inline"`
				X int            `yaml:"v"`
				Y int            `yaml:"v"`
			}{},
			err: "duplicated struct field name v",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := up.Marshal(tc.value)
			require.EqualError(t, err, "duplicated struct field name v")

			got, err := yaml.Marshal(tc.value)
			if tc.err != "" {
				require.EqualError(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))
		})
	}
}

// TestEncoderInlineFieldNamedAnchor checks that the copy writes the entries
// of an inline field with a named anchor into the mapping of the struct, and
// that it writes the anchor on that mapping. Go-yaml's encoder writes the
// field under a key of its own name, which a decode reads as an entry of the
// field.
func TestEncoderInlineFieldNamedAnchor(t *testing.T) {
	t.Parallel()

	type fields struct {
		W int `yaml:"w"`
	}

	type inline struct {
		V *fields `yaml:",inline,anchor=x"`
	}

	type sibling struct {
		V *fields `yaml:",inline,anchor=x"`
		S int     `yaml:"s"`
	}

	type replaced struct {
		V *fields `yaml:",inline,anchor=x"`
		W int     `yaml:"w"`
	}

	type before struct {
		B *fields `yaml:"b,omitempty"`
		V *fields `yaml:",inline,anchor=x"`
	}

	type after struct {
		V *fields `yaml:",inline,anchor=x"`
		B *fields `yaml:"b,omitempty"`
	}

	type omitted struct {
		B *fields `yaml:"b"`
		V *fields `yaml:",inline,anchor=x,omitempty"`
	}

	type nested struct {
		G map[string]int `yaml:"g,anchor=x"`
	}

	type inlineNested struct {
		V *nested `yaml:",inline,anchor=x"`
	}

	type recursive struct {
		V     *fields    `yaml:",inline,anchor=x"`
		Child *recursive `yaml:"child,omitempty"`
		S     *fields    `yaml:"s,omitempty"`
	}

	type afterChild struct {
		S     *fields    `yaml:"s"`
		Child *recursive `yaml:"child"`
		V     *fields    `yaml:",inline,anchor=x"`
	}

	shared := &fields{W: 1}
	other := &fields{W: 2}
	holder := &nested{G: map[string]int{"a": 1}}

	tcs := map[string]struct {
		value  any
		want   string
		wantUp string
		err    string
	}{
		"map": {
			value: struct {
				V map[string]int `yaml:",inline,anchor=x"`
			}{V: map[string]int{"a": 1}},
			want:   "&x\n  a: 1\n",
			wantUp: "v: &x\n  a: 1\n",
		},
		"empty map": {
			value: struct {
				V map[string]int `yaml:",inline,anchor=x"`
			}{},
			want:   "&x\n{}\n",
			wantUp: "v: &x\n{}\n",
		},
		"nil pointer beside a field": {
			value:  sibling{S: 2},
			want:   "&x\n  s: 2\n",
			wantUp: "v: &x null\ns: 2\n",
		},
		"value of a key": {
			value:  map[string]sibling{"k": {V: shared, S: 2}},
			want:   "k: &x\n  w: 1\n  s: 2\n",
			wantUp: "k:\n  v: &x\n    w: 1\n  s: 2\n",
		},
		"alias of the field": {
			value: struct {
				A inline
				B *fields `yaml:"b,alias=x"`
			}{A: inline{V: shared}, B: shared},
			want:   "a: &x\n  w: 1\nb: *x\n",
			wantUp: "a:\n  v: &x\n    w: 1\nb: *x\n",
		},
		// The anchor holds an entry that the pointer does not, so an alias
		// of it reads another value.
		"pointer of the field after a field beside it": {
			value: struct {
				A sibling
				B *fields `yaml:"b,alias=x"`
			}{A: sibling{V: shared, S: 2}, B: shared},
			want:   "a: &x\n  w: 1\n  s: 2\nb:\n  w: 1\n",
			wantUp: "a:\n  v: &x\n    w: 1\n  s: 2\nb: *x\n",
		},
		"pointer of the field after a field that replaces its entry": {
			value: struct {
				A replaced
				B *fields `yaml:"b,alias=x"`
			}{A: replaced{V: shared, W: 5}, B: shared},
			want:   "a: &x\n  w: 5\nb:\n  w: 1\n",
			wantUp: "a:\n  v: &x\n    w: 1\n  w: 5\nb: *x\n",
		},
		"pointer of the field inside the anchor": {
			value: struct {
				V *fields `yaml:",inline,anchor=x"`
				B *fields `yaml:"b"`
			}{V: shared, B: shared},
			want:   "&x\n  w: 1\n  b:\n    w: 1\n",
			wantUp: "v: &x\n  w: 1\nb: *x\n",
		},
		"two fields with one anchor name": {
			value: struct {
				V *fields        `yaml:",inline,anchor=x"`
				U map[string]int `yaml:",inline,anchor=x"`
			}{V: shared, U: map[string]int{"a": 2}},
			want:   "&x\n  w: 1\n  a: 2\n",
			wantUp: "v: &x\n  w: 1\nu: &x\n  a: 2\n",
		},
		"two fields with two anchor names": {
			value: struct {
				V *fields        `yaml:",inline,anchor=x"`
				U map[string]int `yaml:",inline,anchor=y"`
			}{V: shared, U: map[string]int{"a": 2}},
			wantUp: "v: &x\n  w: 1\nu: &y\n  a: 2\n",
			err:    `inline fields put the anchor "y" and another anchor on one mapping`,
		},
		"named anchor and unnamed anchor": {
			value: struct {
				V *fields        `yaml:",inline,anchor=x"`
				U map[string]int `yaml:",inline,anchor"`
			}{V: shared, U: map[string]int{"a": 2}},
			wantUp: "&anchor\n  v: &x\n    w: 1\n  a: 2\n",
			err:    `inline fields put the anchor "x" and another anchor on one mapping`,
		},
		// A decode reads an alias inside its own anchor as null, so an
		// earlier pointer with the name of the anchor encodes in full.
		"earlier pointer with the anchor name before the field": {
			value:  []before{{V: shared}, {B: shared, V: other}},
			want:   "- &x\n    w: 1\n- &x\n    b:\n      w: 1\n    w: 2\n",
			wantUp: "- v: &x\n    w: 1\n- b: *x\n  v: &x\n    w: 2\n",
		},
		"earlier pointer with the anchor name after the field": {
			value:  []after{{V: shared}, {V: other, B: shared}},
			want:   "- &x\n    w: 1\n- &x\n    w: 2\n    b:\n      w: 1\n",
			wantUp: "- v: &x\n    w: 1\n- v: &x\n    w: 2\n  b: *x\n",
		},
		"earlier pointer of an anchor option": {
			value: struct {
				A *fields `yaml:"a,anchor=x"`
				C before  `yaml:"c"`
			}{A: shared, C: before{B: shared, V: other}},
			want:   "a: &x\n  w: 1\nc: &x\n  b:\n    w: 1\n  w: 2\n",
			wantUp: "a: &x\n  w: 1\nc:\n  b: *x\n  v: &x\n    w: 2\n",
		},
		"earlier pointer with the anchor name after the struct": {
			value: struct {
				A inline
				B sibling
				C *fields
			}{A: inline{V: shared}, B: sibling{V: other, S: 3}, C: shared},
			want:   "a: &x\n  w: 1\nb: &x\n  w: 2\n  s: 3\nc:\n  w: 1\n",
			wantUp: "a:\n  v: &x\n    w: 1\nb:\n  v: &x\n    w: 2\n  s: 3\nc: *x\n",
		},
		"earlier pointer beside an omitted field": {
			value: struct {
				A *fields `yaml:"a,anchor=x"`
				C omitted `yaml:"c"`
			}{A: shared, C: omitted{B: shared}},
			want:   "a: &x\n  w: 1\nc:\n  b: *x\n",
			wantUp: "a: &x\n  w: 1\nc:\n  b: *x\n",
		},
		"earlier pointer in the field": {
			value:  []before{{V: shared}, {B: shared, V: shared}},
			want:   "- &x\n    w: 1\n- &x\n    b:\n      w: 1\n    w: 1\n",
			wantUp: "- v: &x\n    w: 1\n- b: *x\n  <<: *x\n",
		},
		"earlier pointer in an interface field": {
			value: struct {
				A *fields `yaml:"a,anchor=x"`
				C struct {
					V any `yaml:",inline,anchor=x"`
				} `yaml:"c"`
			}{A: shared, C: struct {
				V any `yaml:",inline,anchor=x"`
			}{V: shared}},
			want:   "a: &x\n  w: 1\nc: &x\n  w: 1\n",
			wantUp: "a: &x\n  w: 1\nc:\n  <<: *x\n",
		},
		// The child takes the anchor name from the pointer before the inline
		// field encodes, so the field still puts its anchor on the mapping.
		"earlier pointer in the field after an inner anchor": {
			value: struct {
				A *fields    `yaml:"a,anchor=x"`
				M afterChild `yaml:"m"`
			}{A: shared, M: afterChild{S: shared, Child: &recursive{V: other}, V: shared}},
			want:   "a: &x\n  w: 1\nm: &x\n  s:\n    w: 1\n  child: &x\n    w: 2\n  w: 1\n",
			wantUp: "a: &x\n  w: 1\nm:\n  s: *x\n  child:\n    v: &x\n      w: 2\n  <<: *x\n",
		},
		// A niceyaml decode reads an alias of x after the struct as the
		// whole mapping of the struct, so a pointer that an inner anchor
		// holds encodes in full there.
		"pointer of an inner anchor after the struct": {
			value: struct {
				M recursive `yaml:"m"`
				D *fields   `yaml:"d"`
			}{M: recursive{V: shared, Child: &recursive{V: other}}, D: other},
			want:   "m: &x\n  w: 1\n  child: &x\n    w: 2\nd:\n  w: 2\n",
			wantUp: "m:\n  v: &x\n    w: 1\n  child:\n    v: &x\n      w: 2\nd: *x\n",
		},
		"pointer of an inner anchor inside the struct and in a later field": {
			value: []recursive{
				{V: shared, Child: &recursive{V: other}, S: other},
				{V: other, S: shared},
			},
			want: "- &x\n    w: 1\n    child: &x\n      w: 2\n    s: *x\n" +
				"- &x\n    w: 2\n    s:\n      w: 1\n",
			wantUp: "- v: &x\n    w: 1\n  child:\n    v: &x\n      w: 2\n  s: *x\n" +
				"- <<: *x\n  s: *x\n",
		},
		// A niceyaml decode reads an alias of x after the struct as the
		// whole mapping. A parser that binds an alias to the anchor written
		// last before it reads the inner anchor. The pointer in full reads
		// back in both.
		"pointer of a field that holds an anchor of the same name": {
			value: struct {
				A inlineNested
				B *nested
			}{A: inlineNested{V: holder}, B: holder},
			want:   "a: &x\n  g: &x\n    a: 1\nb:\n  g: &x\n    a: 1\n",
			wantUp: "a:\n  v: &x\n    g: &x\n      a: 1\nb: *x\n",
		},
		"in a field with a named anchor": {
			value: struct {
				A inline `yaml:"a,anchor=y"`
			}{A: inline{V: shared}},
			wantUp: "a: &y\n  v: &x\n    w: 1\n",
			err:    `the anchors "y" and "x" sit on one value`,
		},
		"in a field with an unnamed anchor": {
			value: struct {
				A inline `yaml:"a,anchor"`
			}{A: inline{V: shared}},
			wantUp: "a: &a\n  v: &x\n    w: 1\n",
			err:    `the anchors "a" and "x" sit on one value`,
		},
		"inside an inline field": {
			value: struct {
				A sibling `yaml:",inline"`
			}{A: sibling{V: shared, S: 2}},
			wantUp: "v: &x\n  w: 1\ns: 2\n",
			err:    `inline value holds the anchor "x" on its mapping`,
		},
		"scalar": {
			value: struct {
				V int `yaml:",inline,anchor=x"`
			}{V: 1},
			wantUp: "v: &x 1\n",
			err:    "inline value is must be map or struct type",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			gotUp, err := up.Marshal(tc.value)
			require.NoError(t, err)
			assert.Equal(t, tc.wantUp, string(gotUp))

			got, err := yaml.Marshal(tc.value)
			if tc.err != "" {
				require.EqualError(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))
		})
	}
}

// TestEncoderAnchorAtSharedAddress checks that the copy writes a pointer as
// an alias only when an anchor holds a pointer to a value of the same type.
// A struct and its first field share one address, and go-yaml's encoder
// writes a pointer to the field as an alias of the struct.
func TestEncoderAnchorAtSharedAddress(t *testing.T) {
	t.Parallel()

	type field struct {
		W int `yaml:"w"`
	}

	type first struct {
		G field `yaml:"g"`
	}

	type inline struct {
		V *first `yaml:",inline,anchor"`
	}

	type pointer *first

	shared := &first{G: field{W: 1}}

	tcs := map[string]struct {
		value    any
		want     string
		wantUp   string
		copied   []yaml.EncodeOption
		upstream []up.EncodeOption
	}{
		"named anchor": {
			value: struct {
				A *first `yaml:"a,anchor=x"`
				B *field
				C *first
			}{A: shared, B: &shared.G, C: shared},
			want:   "a: &x\n  g:\n    w: 1\nb:\n  w: 1\nc: *x\n",
			wantUp: "a: &x\n  g:\n    w: 1\nb: *x\nc: *x\n",
		},
		"unnamed anchor": {
			value: struct {
				A *first `yaml:"a,anchor"`
				B *field
			}{A: shared, B: &shared.G},
			want:   "a: &a\n  g:\n    w: 1\nb:\n  w: 1\n",
			wantUp: "a: &a\n  g:\n    w: 1\nb: *a\n",
		},
		"unnamed inline anchor": {
			value: struct {
				A *inline
				B *field
				C *first
			}{A: &inline{V: shared}, B: &shared.G, C: shared},
			want:   "a: &anchor\n  g:\n    w: 1\nb:\n  w: 1\nc: *anchor\n",
			wantUp: "a: &anchor\n  g:\n    w: 1\nb: *anchor\nc: *anchor\n",
		},
		"pointer to the field before a pointer to the struct": {
			value: struct {
				A *field `yaml:"a,anchor=x"`
				B *first
			}{A: &shared.G, B: shared},
			want:   "a: &x\n  w: 1\nb:\n  g:\n    w: 1\n",
			wantUp: "a: &x\n  w: 1\nb: *x\n",
		},
		"named pointer type after an anchor": {
			value: struct {
				A *first  `yaml:"a,anchor=x"`
				B pointer `yaml:"b,alias=x"`
			}{A: shared, B: shared},
			want:   "a: &x\n  g:\n    w: 1\nb: *x\n",
			wantUp: "a: &x\n  g:\n    w: 1\nb: *x\n",
		},
		"anchor on a named pointer type": {
			value: struct {
				A pointer `yaml:"a,anchor=x"`
				B *first
			}{A: shared, B: shared},
			want:   "a: &x\n  g:\n    w: 1\nb: *x\n",
			wantUp: "a: &x\n  g:\n    w: 1\nb: *x\n",
		},
		"smart anchor": {
			value:    map[string]any{"a": shared, "b": &shared.G},
			want:     "a:\n  g:\n    w: 1\nb:\n  w: 1\n",
			wantUp:   "a: &a\n  g:\n    w: 1\nb: &a *a\n",
			copied:   []yaml.EncodeOption{yaml.WithSmartAnchor()},
			upstream: []up.EncodeOption{up.WithSmartAnchor()},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := yaml.MarshalWithOptions(tc.value, tc.copied...)
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))

			gotUp, err := up.MarshalWithOptions(tc.value, tc.upstream...)
			require.NoError(t, err)
			assert.Equal(t, tc.wantUp, string(gotUp))
		})
	}
}

// freshValue is the value that a freshMarshaler points to. The string field
// makes the garbage collector free each value on its own.
type freshValue struct {
	W int    `yaml:"w"`
	S string `yaml:"s"`
}

// freshMarshaler is a marshaler that returns what its function returns. It
// first collects the values that earlier marshalers created, so a value that
// the function creates can take the address of a collected one.
type freshMarshaler func() any

func (m freshMarshaler) MarshalYAML() (any, error) {
	runtime.GC()

	return m(), nil
}

// TestEncoderAnchorOnFreshPointer checks that the copy encodes each pointer
// that a marshaler creates in full. Go-yaml's encoder does not keep an
// anchored value alive, so it can write a later pointer as an alias of a
// value that the garbage collector freed.
func TestEncoderAnchorOnFreshPointer(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		marshal func(n int) any
		entry   string
		opts    []yaml.EncodeOption
	}{
		"named anchor": {
			marshal: func(n int) any {
				return struct {
					P *freshValue `yaml:"p,anchor=x"`
				}{P: &freshValue{W: n}}
			},
			entry: "- p: &x\n    w: %d\n    s: \"\"\n",
		},
		"smart anchor": {
			marshal: func(n int) any {
				return map[string]*freshValue{"p": {W: n}}
			},
			entry: "- p:\n    w: %d\n    s: \"\"\n",
			opts:  []yaml.EncodeOption{yaml.WithSmartAnchor()},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var want strings.Builder

			items := make([]freshMarshaler, 50)
			for i := range items {
				items[i] = func() any { return tc.marshal(i) }

				fmt.Fprintf(&want, tc.entry, i)
			}

			got, err := yaml.MarshalWithOptions(items, tc.opts...)
			require.NoError(t, err)
			assert.Equal(t, want.String(), string(got))
		})
	}
}

// anchoredText is a marshaler whose YAML holds an anchor.
type anchoredText struct{}

func (anchoredText) MarshalYAML() ([]byte, error) {
	return []byte("&a 1"), nil
}

// TestEncoderAnchorOnAnchor checks that the copy refuses to put an anchor on
// a value that holds one. Go-yaml's encoder writes both, which is not YAML.
func TestEncoderAnchorOnAnchor(t *testing.T) {
	t.Parallel()

	value := struct {
		V anchoredText `yaml:"v,anchor=x"`
	}{}

	gotUp, err := up.Marshal(value)
	require.NoError(t, err)
	assert.Equal(t, "v: &x &a 1\n", string(gotUp))

	_, err = yaml.Marshal(value)
	require.EqualError(t, err, `the anchors "x" and "a" sit on one value`)
}

// TestEncoderInlineFieldAnchorCallback checks that the callback of
// MarshalAnchor gets the value of an inline field with a named anchor, and
// that an alias of the field takes the name that the callback sets.
func TestEncoderInlineFieldAnchorCallback(t *testing.T) {
	t.Parallel()

	type fields struct {
		W int `yaml:"w"`
	}

	type inline struct {
		V *fields `yaml:",inline,anchor=x"`
	}

	shared := &fields{W: 1}
	value := struct {
		A inline
		B *fields
	}{A: inline{V: shared}, B: shared}

	var got any

	out, err := yaml.MarshalWithOptions(value, yaml.MarshalAnchor(func(anchor *ast.AnchorNode, v any) error {
		got = v

		return anchor.SetName("y")
	}))
	require.NoError(t, err)
	assert.Same(t, shared, got)
	assert.Equal(t, "a: &y\n  w: 1\nb: *y\n", string(out))

	errCallback := errors.New("callback")

	_, err = yaml.MarshalWithOptions(value, yaml.MarshalAnchor(func(*ast.AnchorNode, any) error {
		return errCallback
	}))
	require.ErrorIs(t, err, errCallback)
}
