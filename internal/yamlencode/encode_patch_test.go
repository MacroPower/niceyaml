package yamlencode_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/goccy/go-yaml/ast"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	up "github.com/goccy/go-yaml"

	"go.jacobcolvin.com/niceyaml"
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

// emptyKey returns YAML without a node from its MarshalYAML method.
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
// and a decode does not read that text back as the key. It writes a
// collection key under a tag as an implicit key, which go-yaml's parser
// refuses.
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

// TestEncoderMapItemMapping checks that the copy encodes a bare MapItem as a
// block mapping with one entry, as the parser reads the text of the item.
// Go-yaml's encoder makes a mapping value node without a mapping.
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
// mapping value node without a mapping, and its printer writes that node on
// the line of the anchor. The parser refuses that text.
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
			want: "&x\nw: 2\nv: 1\n",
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

	type twoInner struct {
		V *struct {
			T int `yaml:"t"`
		} `yaml:",inline,anchor=x"`
		C *fields `yaml:"c,anchor=x"`
		D *fields `yaml:"d,anchor=x"`
	}

	type inlineInline struct {
		Q *inline `yaml:",inline,anchor=x"`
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
			want:   "&x\na: 1\n",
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
			want:   "&x\ns: 2\n",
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
			want:   "&x\nw: 1\nb:\n  w: 1\n",
			wantUp: "v: &x\n  w: 1\nb: *x\n",
		},
		"two fields with one anchor name": {
			value: struct {
				V *fields        `yaml:",inline,anchor=x"`
				U map[string]int `yaml:",inline,anchor=x"`
			}{V: shared, U: map[string]int{"a": 2}},
			want:   "&x\nw: 1\na: 2\n",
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
			want:   "- &x\n  w: 1\n- &x\n  b:\n    w: 1\n  w: 2\n",
			wantUp: "- v: &x\n    w: 1\n- b: *x\n  v: &x\n    w: 2\n",
		},
		"earlier pointer with the anchor name after the field": {
			value:  []after{{V: shared}, {V: other, B: shared}},
			want:   "- &x\n  w: 1\n- &x\n  w: 2\n  b:\n    w: 1\n",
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
			want:   "- &x\n  w: 1\n- &x\n  b:\n    w: 1\n  w: 1\n",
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
		// An alias of x after the struct reads the inner anchor, the last one
		// of its name in the text.
		"pointer of an inner anchor after the struct": {
			value: struct {
				M recursive `yaml:"m"`
				D *fields   `yaml:"d"`
			}{M: recursive{V: shared, Child: &recursive{V: other}}, D: other},
			want:   "m: &x\n  w: 1\n  child: &x\n    w: 2\nd: *x\n",
			wantUp: "m:\n  v: &x\n    w: 1\n  child:\n    v: &x\n      w: 2\nd: *x\n",
		},
		"pointer of an inner anchor inside the struct and in a later field": {
			value: []recursive{
				{V: shared, Child: &recursive{V: other}, S: other},
				{V: other, S: shared},
			},
			want: "- &x\n  w: 1\n  child: &x\n    w: 2\n  s: *x\n" +
				"- &x\n  w: 2\n  s:\n    w: 1\n",
			wantUp: "- v: &x\n    w: 1\n  child:\n    v: &x\n      w: 2\n  s: *x\n" +
				"- <<: *x\n  s: *x\n",
		},
		// An alias of x after the struct reads the last inner anchor, so a
		// later field anchors the pointer of the first one again.
		"pointers of two inner anchors in later fields with an anchor": {
			value: struct {
				A *twoInner `yaml:"a"`
				K *fields   `yaml:"k,anchor=z"`
				L *fields   `yaml:"l"`
				M *fields   `yaml:"m,anchor=z"`
			}{A: &twoInner{C: shared, D: other}, K: shared, L: shared, M: other},
			want: "a: &x\n  c: &x\n    w: 1\n  d: &x\n    w: 2\n" +
				"k: &z\n  w: 1\nl: *z\nm: *x\n",
			wantUp: "a:\n  v: &x null\n  c: &x\n    w: 1\n  d: &x\n    w: 2\n" +
				"k: *x\nl: *x\nm: *x\n",
		},
		"pointer of the first inner anchor under two inline fields": {
			value: struct {
				A *twoInner    `yaml:"a"`
				K *fields      `yaml:"k,anchor=z"`
				L inlineInline `yaml:"l"`
			}{A: &twoInner{C: shared, D: other}, K: shared, L: inlineInline{Q: &inline{V: shared}}},
			want: "a: &x\n  c: &x\n    w: 1\n  d: &x\n    w: 2\n" +
				"k: &z\n  w: 1\nl: &x\n  <<: *z\n",
			wantUp: "a:\n  v: &x null\n  c: &x\n    w: 1\n  d: &x\n    w: 2\n" +
				"k: *x\nl:\n  q: &x\n    <<: *x\n",
		},
		// An alias of x after the struct reads the inner anchor, so the
		// pointer of the field encodes in full.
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

// mergeText is a marshaler whose YAML holds a merge key.
type mergeText struct{}

func (mergeText) MarshalYAML() ([]byte, error) {
	return []byte("<<: {q: 5}\nr: 1"), nil
}

// nestedText is a marshaler whose YAML holds an anchor inside a mapping.
type nestedText struct{}

func (nestedText) MarshalYAML() ([]byte, error) {
	return []byte("k: &x 1"), nil
}

func (*nestedText) UnmarshalYAML([]byte) error {
	return nil
}

// ptrMarshaler returns a pointer for the encoder to encode.
type ptrMarshaler struct {
	p any
}

func (m ptrMarshaler) MarshalYAML() (any, error) {
	return m.p, nil
}

// TestEncoderAnchoredPointer checks that the copy writes a pointer that
// an anchor holds in full, without the anchors of its fields, when an alias
// of the anchor reads another value. It keeps the alias of an unnamed inline
// anchor beside other entries when the field can hold an inline alias field
// and the mapping holds a merge key. Go-yaml's encoder writes an alias each
// time.
func TestEncoderAnchoredPointer(t *testing.T) {
	t.Parallel()

	type fields struct {
		W int `yaml:"w"`
	}

	type inner struct {
		P *fields `yaml:"p"`
		W int     `yaml:"w"`
	}

	type list struct {
		A *fields `yaml:"a,anchor"`
		B *fields `yaml:"b,omitempty"`
	}

	type auto struct {
		B *fields `yaml:"b,omitempty"`
		V *fields `yaml:",inline,anchor"`
	}

	type sibling struct {
		V *fields `yaml:",inline,anchor"`
		S int     `yaml:"s"`
	}

	type inlineMap struct {
		V *map[string]int `yaml:",inline,anchor"`
	}

	type replaced struct {
		V *fields `yaml:",inline,anchor"`
		W int     `yaml:"w"`
	}

	type inline struct {
		V *fields `yaml:",inline"`
	}

	type nested struct {
		C *fields `yaml:"c,anchor=x"`
		W int     `yaml:"w"`
	}

	type inlineNested struct {
		V *nested `yaml:",inline"`
	}

	type aliasNested struct {
		V *nested `yaml:",inline,alias"`
	}

	type other struct {
		C *fields `yaml:"c,anchor=y"`
		W int     `yaml:"w"`
	}

	type inlineOther struct {
		V *other `yaml:",inline"`
	}

	type aliasOther struct {
		V *other `yaml:",inline,alias"`
	}

	type autoFields struct {
		V *fields `yaml:",inline,anchor"`
	}

	type namedX struct {
		V *fields `yaml:",inline,anchor=x"`
	}

	type namedAnchor struct {
		V *fields `yaml:",inline,anchor=anchor"`
	}

	type afterX struct {
		B namedX  `yaml:"b"`
		C *fields `yaml:"c"`
		V *fields `yaml:",inline,anchor"`
	}

	type afterAnchor struct {
		B *fields     `yaml:"b"`
		C namedAnchor `yaml:"c"`
		V *fields     `yaml:",inline,anchor"`
	}

	type pointer struct {
		P *fields `yaml:"p"`
	}

	type unnamed struct {
		A *fields `yaml:"a,anchor"`
	}

	type unnamedPointer struct {
		A *pointer `yaml:"a,anchor"`
	}

	type nestedAnchor struct {
		C *fields `yaml:"c,anchor=anchor"`
	}

	type anchorX struct {
		Q *fields `yaml:"q,anchor=x"`
	}

	type holder struct {
		A auto `yaml:"a"`
	}

	type inlineHolder struct {
		V *holder `yaml:",inline,anchor"`
	}

	type anchored struct {
		K fields `yaml:"k,anchor=y"`
	}

	type omitted struct {
		V *inner `yaml:",inline,anchor"`
		W int    `yaml:"w,omitempty"`
	}

	type pair struct {
		W int `yaml:"w"`
		Z int `yaml:"z"`
	}

	type pairFirst struct {
		U *pair   `yaml:",inline"`
		V *fields `yaml:",inline"`
	}

	type pairLast struct {
		V *fields `yaml:",inline"`
		U *pair   `yaml:",inline"`
	}

	type pairAuto struct {
		U *pair   `yaml:",inline"`
		V *fields `yaml:",inline,anchor"`
	}

	type fieldAuto struct {
		B *fields `yaml:"b"`
		V *fields `yaml:",inline,anchor"`
	}

	type anchorAuto struct {
		B *fields `yaml:"b,anchor=x"`
		V *fields `yaml:",inline,anchor"`
	}

	type nestedAuto struct {
		B *fields    `yaml:"b,anchor=x"`
		C autoFields `yaml:"c"`
		V *fields    `yaml:",inline,anchor"`
	}

	type inlineBeside struct {
		P *fields `yaml:",inline"`
		Q int     `yaml:"q"`
	}

	type nestedFirst struct {
		M *inlineBeside `yaml:",inline"`
		U *pair         `yaml:",inline"`
	}

	type nestedLast struct {
		U *pair  `yaml:",inline"`
		M inline `yaml:",inline"`
	}

	type nestedAnchorAuto struct {
		V *inline `yaml:",inline,anchor"`
		U *fields `yaml:",inline"`
	}

	type nestedAnchorNamed struct {
		V *inline `yaml:",inline,anchor=x"`
		U *fields `yaml:",inline"`
	}

	type holdsAlias struct {
		A *fields `yaml:"a,anchor=y"`
		B *fields `yaml:",inline,alias"`
	}

	type autoAlias struct {
		V *holdsAlias `yaml:",inline,anchor"`
		S int         `yaml:"s"`
	}

	type inlineAlias struct {
		V *holdsAlias `yaml:",inline"`
	}

	type nameAlias struct {
		A *fields `yaml:"a,anchor=anchor"`
		B *fields `yaml:",inline,alias"`
	}

	type autoNameAlias struct {
		V *nameAlias `yaml:",inline,anchor"`
		S int        `yaml:"s"`
	}

	type holdsNestedAlias struct {
		K map[string]*holdsAlias `yaml:"k"`
	}

	type autoNestedAlias struct {
		V *holdsNestedAlias `yaml:",inline,anchor"`
		S int               `yaml:"s"`
	}

	type aliasMap map[string]*holdsAlias

	type autoAliasMap struct {
		V *aliasMap   `yaml:",inline,anchor"`
		S *holdsAlias `yaml:"s"`
	}

	type scalarX struct {
		Q int `yaml:"q,anchor=x"`
	}

	type inlineX struct {
		V *scalarX `yaml:",inline"`
	}

	type twoX struct {
		C *fields `yaml:"c,anchor=x"`
		D *fields `yaml:"d,anchor=x"`
	}

	p, q, s := &fields{W: 1}, &fields{W: 2}, &fields{W: 3}
	il := &inline{V: p}
	u, x, t2 := &unnamed{A: p}, &scalarX{Q: 1}, &twoX{C: p, D: q}
	ha, noAlias := &holdsAlias{A: p, B: p}, &holdsAlias{A: p}
	hn := &holdsNestedAlias{K: map[string]*holdsAlias{"m": ha}}
	na := &nameAlias{A: p, B: p}
	m := &map[string]int{"a": 1}
	g := &pair{W: 1, Z: 3}
	i := &inner{P: p, W: 5}
	n := &nested{C: p, W: 5}
	h := &holder{A: auto{V: p}}
	k := &anchored{K: fields{W: 3}}
	o := &other{C: p, W: 5}

	tcs := map[string]struct {
		value any
		// The value that a decode reads back, or nil for value itself.
		back   any
		want   string
		wantUp string
	}{
		"after a later anchor of the name": {
			value: struct {
				A *fields `yaml:"a,anchor=x"`
				B *fields `yaml:"b,anchor=x"`
				C *fields `yaml:"c"`
				D *fields `yaml:"d"`
			}{A: p, B: q, C: p, D: q},
			want:   "a: &x\n  w: 1\nb: &x\n  w: 2\nc:\n  w: 1\nd: *x\n",
			wantUp: "a: &x\n  w: 1\nb: &x\n  w: 2\nc: *x\nd: *x\n",
		},
		"inside a later anchor of the name": {
			value: struct {
				A *fields `yaml:"a,anchor=x"`
				B *inner  `yaml:"b,anchor=x"`
			}{A: p, B: &inner{P: p, W: 5}},
			want:   "a: &x\n  w: 1\nb: &x\n  p:\n    w: 1\n  w: 5\n",
			wantUp: "a: &x\n  w: 1\nb: &x\n  p: *x\n  w: 5\n",
		},
		"after a later anchor on a value that is not a pointer": {
			value: struct {
				A *fields `yaml:"a,anchor=x"`
				B int     `yaml:"b,anchor=x"`
				C *fields `yaml:"c"`
			}{A: p, B: 2, C: p},
			want:   "a: &x\n  w: 1\nb: &x 2\nc:\n  w: 1\n",
			wantUp: "a: &x\n  w: 1\nb: &x 2\nc: *x\n",
		},
		"after a later anchor on a null": {
			value: struct {
				A *fields `yaml:"a,anchor=x"`
				B *fields `yaml:"b,anchor=x"`
				D *fields `yaml:"d"`
			}{A: p, D: p},
			want:   "a: &x\n  w: 1\nb: &x null\nd:\n  w: 1\n",
			wantUp: "a: &x\n  w: 1\nb: &x null\nd: *x\n",
		},
		"unnamed anchors of the items of a slice": {
			value:  []list{{A: p}, {A: q, B: p}, {A: p, B: q}},
			want:   "- a: &a\n    w: 1\n- a: &a\n    w: 2\n  b:\n    w: 1\n- a:\n    w: 1\n  b: *a\n",
			wantUp: "- a: &a\n    w: 1\n- a: &a\n    w: 2\n  b: *a\n- a: *a\n  b: *a\n",
		},
		// The second field writes an alias, so the name keeps its anchor.
		"in two fields with one anchor name": {
			value: struct {
				A *fields `yaml:"a,anchor=x"`
				B *fields `yaml:"b,anchor=x"`
				C *fields `yaml:"c"`
			}{A: p, B: p, C: p},
			want:   "a: &x\n  w: 1\nb: *x\nc: *x\n",
			wantUp: "a: &x\n  w: 1\nb: *x\nc: *x\n",
		},
		// An anchor in the copy of k might hide an anchor that a later alias
		// reads, so the copy has none.
		"with an anchor inside the value": {
			value: struct {
				A *anchored `yaml:"a,anchor=x"`
				B *fields   `yaml:"b,anchor=x"`
				C *fields   `yaml:"c,anchor=y"`
				D *anchored `yaml:"d,anchor=z"`
				E *fields   `yaml:"e"`
			}{A: k, B: p, C: q, D: k, E: q},
			want: "a: &x\n  k: &y\n    w: 3\nb: &x\n  w: 1\nc: &y\n  w: 2\n" +
				"d:\n  k:\n    w: 3\ne: *y\n",
			wantUp: "a: &x\n  k: &y\n    w: 3\nb: &x\n  w: 1\nc: &y\n  w: 2\n" +
				"d: *x\ne: *y\n",
		},
		"in an inline field after a later anchor of the name": {
			value: struct {
				A *fields `yaml:"a,anchor=x"`
				B *fields `yaml:"b,anchor=x"`
				C inline  `yaml:"c"`
			}{A: p, B: q, C: inline{V: p}},
			want:   "a: &x\n  w: 1\nb: &x\n  w: 2\nc:\n  w: 1\n",
			wantUp: "a: &x\n  w: 1\nb: &x\n  w: 2\nc:\n  <<: *x\n",
		},
		"in an inline field after an anchor that holds its name": {
			value: struct {
				A *nested      `yaml:"a,anchor=x"`
				B inlineNested `yaml:"b"`
				C *nested      `yaml:"c"`
			}{A: n, B: inlineNested{V: n}, C: n},
			want:   "a: &x\n  c: &x\n    w: 1\n  w: 5\nb:\n  c: *x\n  w: 5\nc:\n  c: *x\n  w: 5\n",
			wantUp: "a: &x\n  c: &x\n    w: 1\n  w: 5\nb:\n  <<: *x\nc: *x\n",
		},
		// A decode reads the inline alias field only from a merge, so the
		// pointer in full reads back as nil.
		"after an inline alias field with an anchor that holds its name": {
			value: struct {
				A *nested     `yaml:"a,anchor=x"`
				B aliasNested `yaml:"b"`
				C *nested     `yaml:"c"`
				D *fields     `yaml:"d"`
			}{A: n, B: aliasNested{V: n}, C: n, D: p},
			want:   "a: &x\n  c: &x\n    w: 1\n  w: 5\nb:\n  c: *x\n  w: 5\nc:\n  c: *x\n  w: 5\nd: *x\n",
			wantUp: "a: &x\n  c: &x\n    w: 1\n  w: 5\nb:\n  <<: *x\nc: *x\nd: *x\n",
			back: struct {
				A *nested     `yaml:"a,anchor=x"`
				B aliasNested `yaml:"b"`
				C *nested     `yaml:"c"`
				D *fields     `yaml:"d"`
			}{A: n, C: n, D: p},
		},
		"after an anchor that holds its name": {
			value: struct {
				A *nested `yaml:"a,anchor=x"`
				B *nested `yaml:"b"`
				C *fields `yaml:"c"`
			}{A: n, B: n, C: p},
			want:   "a: &x\n  c: &x\n    w: 1\n  w: 5\nb:\n  c: *x\n  w: 5\nc: *x\n",
			wantUp: "a: &x\n  c: &x\n    w: 1\n  w: 5\nb: *x\nc: *x\n",
		},
		"after an unnamed anchor that holds its name": {
			value: struct {
				A *unnamed `yaml:"a,anchor"`
				B *unnamed `yaml:"b"`
			}{A: u, B: u},
			want:   "a: &a\n  a: &a\n    w: 1\nb:\n  a: *a\n",
			wantUp: "a: &a\n  a: &a\n    w: 1\nb: *a\n",
		},
		"after an anchor that holds its name on a scalar": {
			value: struct {
				A *scalarX `yaml:"a,anchor=x"`
				B *scalarX `yaml:"b"`
				C inlineX  `yaml:"c"`
			}{A: x, B: x, C: inlineX{V: x}},
			want:   "a: &x\n  q: &x 1\nb:\n  q: 1\nc:\n  q: 1\n",
			wantUp: "a: &x\n  q: &x 1\nb: *x\nc:\n  <<: *x\n",
		},
		// A later pointer in the anchor of a takes the name from the first.
		"after an anchor that holds its name two times": {
			value: struct {
				A *twoX   `yaml:"a,anchor=x"`
				B *twoX   `yaml:"b"`
				C *fields `yaml:"c"`
				D *fields `yaml:"d"`
			}{A: t2, B: t2, C: p, D: q},
			want: "a: &x\n  c: &x\n    w: 1\n  d: &x\n    w: 2\n" +
				"b:\n  c:\n    w: 1\n  d: *x\nc:\n  w: 1\nd: *x\n",
			wantUp: "a: &x\n  c: &x\n    w: 1\n  d: &x\n    w: 2\nb: *x\nc: *x\nd: *x\n",
		},
		"after an inline field merges an earlier anchor of the name": {
			value: struct {
				A *other      `yaml:"a,anchor=x"`
				B *fields     `yaml:"b,anchor=y"`
				C inlineOther `yaml:"c"`
				D *fields     `yaml:"d"`
			}{A: o, B: q, C: inlineOther{V: o}, D: q},
			want: "a: &x\n  c: &y\n    w: 1\n  w: 5\nb: &y\n  w: 2\n" +
				"c:\n  <<: *x\nd: *y\n",
			wantUp: "a: &x\n  c: &y\n    w: 1\n  w: 5\nb: &y\n  w: 2\n" +
				"c:\n  <<: *x\nd: *y\n",
		},
		"after an inline alias field merges an earlier anchor of the name": {
			value: struct {
				A *other     `yaml:"a,anchor=x"`
				B *fields    `yaml:"b,anchor=y"`
				C aliasOther `yaml:"c"`
				D *fields    `yaml:"d"`
			}{A: o, B: q, C: aliasOther{V: o}, D: q},
			want: "a: &x\n  c: &y\n    w: 1\n  w: 5\nb: &y\n  w: 2\n" +
				"c:\n  <<: *x\nd: *y\n",
			wantUp: "a: &x\n  c: &y\n    w: 1\n  w: 5\nb: &y\n  w: 2\n" +
				"c:\n  <<: *x\nd: *y\n",
		},
		// The anchor of b, on a struct that is not a pointer, takes the name
		// x from the anchor of a.
		"in an inline field after a later anchor on a struct": {
			value: struct {
				A *fields `yaml:"a,anchor=x"`
				B other   `yaml:"b,anchor=x"`
				C inline  `yaml:"c"`
				D *fields `yaml:"d"`
			}{A: q, B: other{C: p, W: 5}, C: inline{V: q}, D: p},
			want: "a: &x\n  w: 2\nb: &x\n  c: &y\n    w: 1\n  w: 5\n" +
				"c:\n  w: 2\nd: *y\n",
			wantUp: "a: &x\n  w: 2\nb: &x\n  c: &y\n    w: 1\n  w: 5\n" +
				"c:\n  <<: *x\nd: *y\n",
		},
		"after a marshaler's YAML with an anchor of the name": {
			value: struct {
				A *fields    `yaml:"a,anchor=x"`
				B nestedText `yaml:"b"`
				C *fields    `yaml:"c"`
			}{A: p, C: p},
			want:   "a: &x\n  w: 1\nb:\n  k: &x 1\nc:\n  w: 1\n",
			wantUp: "a: &x\n  w: 1\nb:\n  k: &x 1\nc: *x\n",
		},
		"inside an unnamed anchor of the name of its field": {
			value: struct {
				F unnamed        `yaml:"f"`
				G unnamedPointer `yaml:"g"`
			}{F: unnamed{A: p}, G: unnamedPointer{A: &pointer{P: p}}},
			want:   "f:\n  a: &a\n    w: 1\ng:\n  a: &a\n    p:\n      w: 1\n",
			wantUp: "f:\n  a: &a\n    w: 1\ng:\n  a: &a\n    p: *a\n",
		},
		"after a struct with the anchor of a pointer inside it": {
			value: struct {
				B anchorX `yaml:"b,anchor=x"`
				K *fields `yaml:"k"`
			}{B: anchorX{Q: q}, K: q},
			want:   "b: &x\n  q: &x\n    w: 2\nk: *x\n",
			wantUp: "b: &x\n  q: &x\n    w: 2\nk: *x\n",
		},
		"unnamed inline anchor": {
			value: struct {
				A inlineMap       `yaml:"a"`
				B *map[string]int `yaml:"b"`
			}{A: inlineMap{V: m}, B: m},
			want:   "a: &anchor\n  a: 1\nb: *anchor\n",
			wantUp: "a: &anchor\n  a: 1\nb: *anchor\n",
		},
		"inside a later unnamed inline anchor": {
			value:  []auto{{V: p}, {B: p, V: q}},
			want:   "- &anchor\n  w: 1\n- &anchor\n  b:\n    w: 1\n  w: 2\n",
			wantUp: "- &anchor\n    w: 1\n- &anchor\n    b: *anchor\n    w: 2\n",
		},
		"after a later unnamed inline anchor": {
			value:  []auto{{V: p}, {V: q}, {V: p}},
			want:   "- &anchor\n  w: 1\n- &anchor\n  w: 2\n- w: 1\n",
			wantUp: "- &anchor\n    w: 1\n- &anchor\n    w: 2\n- <<: *anchor\n",
		},
		"in a later unnamed inline anchor": {
			value:  []autoFields{{V: p}, {V: p}},
			want:   "- &anchor\n  w: 1\n- <<: *anchor\n",
			wantUp: "- &anchor\n    w: 1\n- <<: *anchor\n",
		},
		// The anchor of a holds an anchor of its name, but the anchor of b
		// does not.
		"in an inline field after an unnamed inline anchor takes the name": {
			value: struct {
				A *nestedAnchor `yaml:"a,anchor=anchor"`
				B autoFields    `yaml:"b"`
				C inline        `yaml:"c"`
			}{A: &nestedAnchor{C: p}, B: autoFields{V: q}, C: inline{V: q}},
			want:   "a: &anchor\n  c: &anchor\n    w: 1\nb: &anchor\n  w: 2\nc:\n  <<: *anchor\n",
			wantUp: "a: &anchor\n  c: &anchor\n    w: 1\nb: &anchor\n  w: 2\nc:\n  <<: *anchor\n",
		},
		// An anchor holds p when the struct s starts, so the mapping of s has
		// no anchor, although the field b takes the name of that anchor.
		"inside an unnamed inline anchor after a named one": {
			value: struct {
				R autoFields `yaml:"r"`
				P *fields    `yaml:"p,anchor=x"`
				S afterX     `yaml:"s"`
				E *fields    `yaml:"e"`
			}{R: autoFields{V: s}, P: p, S: afterX{B: namedX{V: q}, C: s, V: p}, E: s},
			want: "r: &anchor\n  w: 3\np: &x\n  w: 1\ns:\n  b: &x\n    w: 2\n" +
				"  c: *anchor\n  w: 1\ne: *anchor\n",
			wantUp: "r: &anchor\n  w: 3\np: &x\n  w: 1\ns:\n  b:\n    v: &x\n      w: 2\n" +
				"  c: *anchor\n  <<: *x\ne: *anchor\n",
		},
		"inside an unnamed inline anchor before a named one": {
			value: struct {
				R autoFields  `yaml:"r"`
				S afterAnchor `yaml:"s"`
			}{R: autoFields{V: s}, S: afterAnchor{B: s, C: namedAnchor{V: q}, V: s}},
			want:   "r: &anchor\n  w: 3\ns:\n  b: *anchor\n  c: &anchor\n    w: 2\n  w: 3\n",
			wantUp: "r: &anchor\n  w: 3\ns:\n  b: *anchor\n  c:\n    v: &anchor\n      w: 2\n  <<: *anchor\n",
		},
		// The entries of p stand in for a merge, which the w of the other
		// inline field overrides.
		"in an inline field after one with its key": {
			value: struct {
				A sibling   `yaml:"a"`
				B pairFirst `yaml:"b"`
			}{A: sibling{V: p, S: 2}, B: pairFirst{U: g, V: p}},
			want:   "a: &anchor\n  w: 1\n  s: 2\nb:\n  w: 1\n  z: 3\n",
			wantUp: "a: &anchor\n  w: 1\n  s: 2\nb:\n  w: 1\n  z: 3\n  <<: *anchor\n",
		},
		"in an inline field before one with its key": {
			value: struct {
				A sibling  `yaml:"a"`
				B pairLast `yaml:"b"`
			}{A: sibling{V: p, S: 2}, B: pairLast{V: p, U: g}},
			want:   "a: &anchor\n  w: 1\n  s: 2\nb:\n  w: 1\n  z: 3\n",
			wantUp: "a: &anchor\n  w: 1\n  s: 2\nb:\n  <<: *anchor\n  w: 1\n  z: 3\n",
		},
		// The copy of p sits inside another inline field.
		"in a nested inline field before one with its key": {
			value: struct {
				A sibling     `yaml:"a"`
				B nestedFirst `yaml:"b"`
			}{A: sibling{V: p, S: 2}, B: nestedFirst{M: &inlineBeside{P: p, Q: 4}, U: g}},
			want:   "a: &anchor\n  w: 1\n  s: 2\nb:\n  q: 4\n  w: 1\n  z: 3\n",
			wantUp: "a: &anchor\n  w: 1\n  s: 2\nb:\n  <<: *anchor\n  q: 4\n  w: 1\n  z: 3\n",
		},
		"in a nested inline field after one with its key": {
			value: struct {
				A sibling    `yaml:"a"`
				B nestedLast `yaml:"b"`
			}{A: sibling{V: p, S: 2}, B: nestedLast{U: g, M: inline{V: p}}},
			want:   "a: &anchor\n  w: 1\n  s: 2\nb:\n  w: 1\n  z: 3\n",
			wantUp: "a: &anchor\n  w: 1\n  s: 2\nb:\n  w: 1\n  z: 3\n  <<: *anchor\n",
		},
		// The w of the other inline field replaces the copy of p, so an alias
		// of the anchor might read another value than the field.
		"after an unnamed inline anchor that lost a copied entry": {
			value: struct {
				A sibling          `yaml:"a"`
				B nestedAnchorAuto `yaml:"b"`
				C *inline          `yaml:"c"`
			}{A: sibling{V: p, S: 2}, B: nestedAnchorAuto{V: il, U: &fields{W: 1}}, C: il},
			want:   "a: &anchor\n  w: 1\n  s: 2\nb: &anchor\n  w: 1\nc:\n  w: 1\n",
			wantUp: "a: &anchor\n  w: 1\n  s: 2\nb: &anchor\n  <<: *anchor\n  w: 1\nc: *anchor\n",
		},
		"after a named inline anchor that lost a copied entry": {
			value: struct {
				A sibling           `yaml:"a"`
				B nestedAnchorNamed `yaml:"b"`
				C *inline           `yaml:"c"`
			}{A: sibling{V: p, S: 2}, B: nestedAnchorNamed{V: il, U: &fields{W: 1}}, C: il},
			want:   "a: &anchor\n  w: 1\n  s: 2\nb: &x\n  w: 1\nc:\n  w: 1\n",
			wantUp: "a: &anchor\n  w: 1\n  s: 2\nb:\n  v: &x\n    <<: *anchor\n  w: 1\nc: *x\n",
		},
		// The anchor of e takes the name y, so the text of d in full loses the
		// value of its inline alias field.
		"unnamed inline anchor beside a field with an inline alias inside": {
			value: struct {
				A autoAlias   `yaml:"a"`
				E *fields     `yaml:"e,anchor=y"`
				D *holdsAlias `yaml:"d"`
			}{A: autoAlias{V: ha, S: 2}, E: q, D: ha},
			want: "a: &anchor\n  a: &y\n    w: 1\n  <<: *y\n  s: 2\ne: &y\n  w: 2\n" +
				"d: *anchor\n",
			wantUp: "a: &anchor\n  a: &y\n    w: 1\n  <<: *y\n  s: 2\ne: &y\n  w: 2\n" +
				"d: *anchor\n",
		},
		"unnamed inline anchor beside a field with an inline alias in a map": {
			value: struct {
				A autoNestedAlias   `yaml:"a"`
				E *fields           `yaml:"e,anchor=y"`
				D *holdsNestedAlias `yaml:"d"`
			}{A: autoNestedAlias{V: hn, S: 2}, E: q, D: hn},
			want: "a: &anchor\n  k:\n    m:\n      a: &y\n        w: 1\n      <<: *y\n  s: 2\n" +
				"e: &y\n  w: 2\nd: *anchor\n",
			wantUp: "a: &anchor\n  k:\n    m:\n      a: &y\n        w: 1\n      <<: *y\n  s: 2\n" +
				"e: &y\n  w: 2\nd: *anchor\n",
		},
		// An alias of the unnamed anchor reads the anchor of the field a.
		"unnamed inline anchor around its name with an inline alias inside": {
			value: struct {
				A autoNameAlias `yaml:"a"`
				D *nameAlias    `yaml:"d"`
			}{A: autoNameAlias{V: na, S: 2}, D: na},
			want: "a: &anchor\n  a: &anchor\n    w: 1\n  <<: *anchor\n  s: 2\n" +
				"d:\n  a: *anchor\n  <<: *anchor\n",
			wantUp: "a: &anchor\n  a: &anchor\n    w: 1\n  <<: *anchor\n  s: 2\n" +
				"d: *anchor\n",
		},
		"in an inline field with an inline alias inside": {
			value: struct {
				A autoAlias   `yaml:"a"`
				E *fields     `yaml:"e,anchor=y"`
				D inlineAlias `yaml:"d"`
			}{A: autoAlias{V: ha, S: 2}, E: q, D: inlineAlias{V: ha}},
			want: "a: &anchor\n  a: &y\n    w: 1\n  <<: *y\n  s: 2\ne: &y\n  w: 2\n" +
				"d:\n  <<: *anchor\n",
			wantUp: "a: &anchor\n  a: &y\n    w: 1\n  <<: *y\n  s: 2\ne: &y\n  w: 2\n" +
				"d:\n  <<: *anchor\n",
		},
		// A decode of a merge of the alias also sets the nil field.
		"in an inline field with a nil inline alias inside": {
			value: struct {
				A autoAlias   `yaml:"a"`
				D inlineAlias `yaml:"d"`
			}{A: autoAlias{V: noAlias, S: 2}, D: inlineAlias{V: noAlias}},
			want:   "a: &anchor\n  a: &y\n    w: 1\n  s: 2\nd:\n  a: *y\n",
			wantUp: "a: &anchor\n  a: &y\n    w: 1\n  s: 2\nd:\n  <<: *anchor\n",
		},
		"in a later unnamed inline anchor after an inline field": {
			value: struct {
				A autoFields `yaml:"a"`
				B pairAuto   `yaml:"b"`
			}{A: autoFields{V: p}, B: pairAuto{U: g, V: p}},
			want:   "a: &anchor\n  w: 1\nb:\n  w: 1\n  z: 3\n  <<: *anchor\n",
			wantUp: "a: &anchor\n  w: 1\nb:\n  w: 1\n  z: 3\n  <<: *anchor\n",
		},
		"in a later unnamed inline anchor after a field": {
			value: struct {
				A autoFields `yaml:"a"`
				B fieldAuto  `yaml:"b"`
				C *fields    `yaml:"c"`
			}{A: autoFields{V: p}, B: fieldAuto{B: p, V: p}, C: p},
			want:   "a: &anchor\n  w: 1\nb:\n  b: *anchor\n  <<: *anchor\nc: *anchor\n",
			wantUp: "a: &anchor\n  w: 1\nb:\n  b: *anchor\n  <<: *anchor\nc: *anchor\n",
		},
		// The field b of the struct s anchors p, so the mapping of s has no
		// anchor, and the anchor of r keeps its name.
		"after an unnamed inline anchor that an earlier field replaces": {
			value: struct {
				R autoFields `yaml:"r"`
				S anchorAuto `yaml:"s"`
				E *fields    `yaml:"e"`
			}{R: autoFields{V: s}, S: anchorAuto{B: p, V: p}, E: s},
			want:   "r: &anchor\n  w: 3\ns:\n  b: &x\n    w: 1\n  <<: *x\ne: *anchor\n",
			wantUp: "r: &anchor\n  w: 3\ns:\n  b: &x\n    w: 1\n  <<: *x\ne: *anchor\n",
		},
		"unnamed inline anchor beside a field": {
			value: struct {
				A sibling `yaml:"a"`
				B *fields `yaml:"b"`
			}{A: sibling{V: p, S: 2}, B: p},
			want:   "a: &anchor\n  w: 1\n  s: 2\nb:\n  w: 1\n",
			wantUp: "a: &anchor\n  w: 1\n  s: 2\nb: *anchor\n",
		},
		"unnamed inline anchor around an anchor of its name": {
			value: struct {
				A inlineHolder `yaml:"a"`
				B *holder      `yaml:"b"`
				C *fields      `yaml:"c"`
			}{A: inlineHolder{V: h}, B: h, C: p},
			want:   "a: &anchor\n  a: &anchor\n    w: 1\nb:\n  a:\n    <<: *anchor\nc: *anchor\n",
			wantUp: "a: &anchor\n  a: &anchor\n    w: 1\nb: *anchor\nc: *anchor\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			gotUp, err := up.Marshal(tc.value)
			require.NoError(t, err)
			assert.Equal(t, tc.wantUp, string(gotUp))

			got, err := yaml.Marshal(tc.value)
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))

			want := tc.value
			if tc.back != nil {
				want = tc.back
			}

			back := reflect.New(reflect.TypeOf(tc.value))
			require.NoError(t, niceyaml.NewSourceFromBytes(got).DecodeInto(t.Context(), back.Interface()))
			assert.Equal(t, want, back.Elem().Interface())
		})
	}

	type holdsC struct {
		C *fields `yaml:"c,anchor=y"`
		E *fields `yaml:"e"`
	}

	type replacesC struct {
		V *holdsC `yaml:",inline"`
		C int     `yaml:"c"`
	}

	type replacesNestedC struct {
		V *struct {
			U *holdsC `yaml:",inline"`
		} `yaml:",inline"`
		C int `yaml:"c"`
	}

	type replacesMapC struct {
		V map[string]nested `yaml:",inline"`
		C int               `yaml:"c"`
	}

	type replacesSliceC struct {
		V yaml.MapSlice `yaml:",inline"`
		C int           `yaml:"c"`
	}

	type replacesItemC struct {
		V yaml.MapItem `yaml:",inline"`
		C int          `yaml:"c"`
	}

	type aliasFields struct {
		V *fields `yaml:",inline,alias"`
	}

	type keys map[[1]int]int

	type autoKeys struct {
		V *keys `yaml:",inline,anchor"`
		S int   `yaml:"s"`
	}

	type inlineKeys struct {
		U keys  `yaml:",inline"`
		V *keys `yaml:",inline"`
	}

	type autoInline struct {
		V *inline `yaml:",inline,anchor"`
		S int     `yaml:"s"`
	}

	type inlineInline struct {
		U *pair   `yaml:",inline"`
		V *inline `yaml:",inline"`
	}

	type nestedMarshaler struct {
		U *pair        `yaml:",inline"`
		M ptrMarshaler `yaml:",inline"`
	}

	type mergeBesideAlias struct {
		V *holdsAlias `yaml:",inline,anchor"`
		M *fields     `yaml:",inline,alias"`
	}

	type mergesAndHolds struct {
		P *fields  `yaml:",inline"`
		K aliasMap `yaml:"k,omitempty"`
	}

	type replacesMerged struct {
		V *mergesAndHolds `yaml:",inline,anchor"`
		W int             `yaml:"w"`
	}

	type omittedKey struct {
		V *fields `yaml:",inline"`
		W int     `yaml:"w,omitempty"`
		Z int     `yaml:"z"`
	}

	type replacedAlias struct {
		V *holdsAlias `yaml:",inline,anchor"`
		A *fields     `yaml:"a"`
	}

	mh := &mergesAndHolds{P: p}
	am := &aliasMap{"k": ha}
	ik, pk, kk := &inline{V: p}, &pair{W: 4, Z: 4}, &keys{{1}: 1, {2}: 2}

	// These values do not read back into their own type, or the go-yaml
	// printer writes a node of theirs in a form that does not read back.
	texts := map[string]struct {
		value any
		want  string
	}{
		"in an inline marshaler after a field with its key": {
			value: struct {
				A sibling         `yaml:"a"`
				B nestedMarshaler `yaml:"b"`
			}{A: sibling{V: p, S: 2}, B: nestedMarshaler{U: g, M: ptrMarshaler{p: p}}},
			want: "a: &anchor\n  w: 1\n  s: 2\nb:\n  w: 1\n  z: 3\n",
		},
		// The map reads the entry s as its own.
		"unnamed inline anchor of a map with an inline alias inside": {
			value: struct {
				A autoAliasMap `yaml:"a"`
				B *aliasMap    `yaml:"b"`
			}{A: autoAliasMap{V: am, S: ha}, B: am},
			want: "a: &anchor\n  k:\n    a: &y\n      w: 1\n    <<: *y\n  s:\n    a: *y\n    <<: *y\n" +
				"b:\n  k:\n    a: *y\n    <<: *y\n",
		},
		"unnamed inline anchor with an inline alias and a replaced entry": {
			value: struct {
				P *fields       `yaml:"p,anchor=x"`
				A replacedAlias `yaml:"a"`
				B *holdsAlias   `yaml:"b"`
			}{P: p, A: replacedAlias{V: ha, A: q}, B: ha},
			want: "p: &x\n  w: 1\na: &anchor\n  <<: *x\n  a:\n    w: 2\nb:\n  a: *x\n  <<: *x\n",
		},
		// The alias reads the merge key of the field beside v, so a decode sets
		// the nil alias field of d. The text of d in full reads back equal.
		"unnamed inline anchor with a nil inline alias beside a merge key": {
			value: struct {
				P *fields          `yaml:"p,anchor=x"`
				A mergeBesideAlias `yaml:"a"`
				D *holdsAlias      `yaml:"d"`
			}{P: q, A: mergeBesideAlias{V: noAlias, M: q}, D: noAlias},
			want: "p: &x\n  w: 2\na: &anchor\n  a: &y\n    w: 1\n  <<: *x\nd: *anchor\n",
		},
		// The alias reads the w of a in place of the w of the merge. The text
		// of d in full reads back equal.
		"unnamed inline anchor beside a field with the key of its merge": {
			value: struct {
				P *fields         `yaml:"p,anchor=x"`
				A replacesMerged  `yaml:"a"`
				D *mergesAndHolds `yaml:"d"`
			}{P: p, A: replacesMerged{V: mh, W: 7}, D: mh},
			want: "p: &x\n  w: 1\na: &anchor\n  <<: *x\n  w: 7\nd: *anchor\n",
		},
		// The struct reads w into both fields.
		"unnamed inline anchor with a replaced entry": {
			value: struct {
				A replaced `yaml:"a"`
				B *fields  `yaml:"b"`
			}{A: replaced{V: p, W: 5}, B: p},
			want: "a: &anchor\n  w: 5\nb:\n  w: 1\n",
		},
		"unnamed inline anchor with an entry that an omitted field replaces": {
			value: struct {
				A omitted `yaml:"a"`
				B *inner  `yaml:"b"`
			}{A: omitted{V: i}, B: i},
			want: "a: &anchor\n  p:\n    w: 1\nb:\n  p:\n    w: 1\n  w: 5\n",
		},
		// The omitted field w still replaces the w of the pointer in full, so the text
		// loses that value.
		"in an inline field beside an omitted field with its key": {
			value: struct {
				A sibling    `yaml:"a"`
				B omittedKey `yaml:"b"`
			}{A: sibling{V: p, S: 2}, B: omittedKey{V: p, Z: 3}},
			want: "a: &anchor\n  w: 1\n  s: 2\nb:\n  z: 3\n",
		},
		// The anchor of c, on the mapping of a nil pointer, takes the name.
		"after an unnamed inline anchor of a nil pointer": {
			value: struct {
				R autoFields `yaml:"r"`
				S nestedAuto `yaml:"s"`
				E *fields    `yaml:"e"`
			}{R: autoFields{V: s}, S: nestedAuto{B: p, V: p}, E: s},
			want: "r: &anchor\n  w: 3\ns:\n  b: &x\n    w: 1\n  c: &anchor\n{}\n  <<: *x\n" +
				"e:\n  w: 3\n",
		},
		// The key c of the struct replaces the entry of the inline field that
		// holds the anchor y, so the anchor of a keeps its name.
		"after a replaced entry with an anchor of the name": {
			value: struct {
				A *fields     `yaml:"a,anchor=y"`
				B replacesC   `yaml:"b"`
				D *fields     `yaml:"d"`
				E *fields     `yaml:"e"`
				F aliasFields `yaml:"f"`
			}{A: p, B: replacesC{V: &holdsC{C: q, E: q}, C: 4}, D: q, E: p, F: aliasFields{V: p}},
			want: "a: &y\n  w: 1\nb:\n  e:\n    w: 2\n  c: 4\nd:\n  w: 2\ne: *y\nf:\n  <<: *y\n",
		},
		"after a replaced entry with the only anchor": {
			value: struct {
				B replacesC `yaml:"b"`
				D *fields   `yaml:"d"`
			}{B: replacesC{V: &holdsC{C: q, E: q}, C: 4}, D: q},
			want: "b:\n  e:\n    w: 2\n  c: 4\nd:\n  w: 2\n",
		},
		"after a replaced entry of a nested inline field": {
			value: struct {
				A *fields         `yaml:"a,anchor=y"`
				B replacesNestedC `yaml:"b"`
				D *fields         `yaml:"d"`
			}{
				A: p,
				B: replacesNestedC{
					V: &struct {
						U *holdsC `yaml:",inline"`
					}{U: &holdsC{C: q, E: q}},
					C: 4,
				},
				D: q,
			},
			want: "a: &y\n  w: 1\nb:\n  e:\n    w: 2\n  c: 4\nd:\n  w: 2\n",
		},
		// The entry c of the value under k is not an entry of the inline
		// field, so the field c does not replace it.
		"after a replaced entry of an inline map": {
			value: struct {
				A *fields      `yaml:"a,anchor=x"`
				B replacesMapC `yaml:"b"`
				D *fields      `yaml:"d"`
				E *fields      `yaml:"e"`
			}{
				A: p,
				B: replacesMapC{V: map[string]nested{"c": {C: q}, "k": {C: s}}, C: 4},
				D: q,
				E: s,
			},
			want: "a: &x\n  w: 1\nb:\n  k:\n    c: &x\n      w: 3\n    w: 0\n  c: 4\n" +
				"d:\n  w: 2\ne: *x\n",
		},
		"after a replaced entry of an inline slice of entries": {
			value: struct {
				A *fields        `yaml:"a,anchor=x"`
				B replacesSliceC `yaml:"b"`
				D *fields        `yaml:"d"`
				E *fields        `yaml:"e"`
			}{
				A: p,
				B: replacesSliceC{V: yaml.MapSlice{{Key: "c", Value: nested{C: q}}, {Key: "k", Value: 1}}, C: 4},
				D: q,
				E: p,
			},
			want: "a: &x\n  w: 1\nb:\n  k: 1\n  c: 4\nd:\n  w: 2\ne: *x\n",
		},
		"after a replaced inline entry": {
			value: struct {
				A *fields       `yaml:"a,anchor=x"`
				B replacesItemC `yaml:"b"`
				D *fields       `yaml:"d"`
				E *fields       `yaml:"e"`
			}{
				A: p,
				B: replacesItemC{V: yaml.MapItem{Key: "c", Value: anchorX{Q: q}}, C: 4},
				D: q,
				E: p,
			},
			want: "a: &x\n  w: 1\nb:\n  c: 4\nd:\n  w: 2\ne: *x\n",
		},
		// Each key is a sequence, so the first token of each is a "?".
		"in an inline field beside other collection keys": {
			value: struct {
				A autoKeys   `yaml:"a"`
				B inlineKeys `yaml:"b"`
			}{A: autoKeys{V: kk, S: 2}, B: inlineKeys{U: keys{{2}: 2, {3}: 3}, V: kk}},
			want: "a: &anchor\n  ? [1]: 1\n  ? [2]: 2\n  s: 2\n" +
				"b:\n  ? [2]: 2\n  ? [3]: 3\n  ? [1]: 1\n",
		},
		// The mapping holds one merge key, so the encoder writes v in full.
		// The w of u and the w of v differ, so no text holds both.
		"in an inline field beside another merge key": {
			value: struct {
				P *fields      `yaml:"p,anchor=x"`
				G *pair        `yaml:"g,anchor=y"`
				A autoInline   `yaml:"a"`
				B inlineInline `yaml:"b"`
			}{P: p, G: pk, A: autoInline{V: ik, S: 2}, B: inlineInline{U: pk, V: ik}},
			want: "p: &x\n  w: 1\ng: &y\n  w: 4\n  z: 4\na: &anchor\n  <<: *x\n  s: 2\n" +
				"b:\n  <<: *y\n  w: 1\n",
		},
		// The decode reads a map into the any field.
		"in an interface after a later anchor of the name": {
			value: struct {
				A *fields `yaml:"a,anchor=x"`
				B *fields `yaml:"b,anchor=x"`
				C any     `yaml:"c,anchor=x"`
				D *fields `yaml:"d"`
			}{A: p, B: q, C: p, D: q},
			want: "a: &x\n  w: 1\nb: &x\n  w: 2\nc:\n  w: 1\nd: *x\n",
		},
	}

	for name, tc := range texts {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := yaml.Marshal(tc.value)
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))
		})
	}
}

// TestEncoderAnchorInMapKey checks that an anchor in the value of a map entry
// takes the name of an anchor in the key, because the text holds the key
// first. Go-yaml's encoder writes an alias for the pointer of the key too.
func TestEncoderAnchorInMapKey(t *testing.T) {
	t.Parallel()

	type fields struct {
		W int `yaml:"w"`
	}

	type anchored struct {
		P *fields `yaml:"p,anchor=x"`
	}

	type root struct {
		M any     `yaml:"m"`
		D *fields `yaml:"d"`
		E *fields `yaml:"e"`
	}

	p, q := &fields{W: 1}, &fields{W: 2}
	want := "m:\n  ? {p: &x\n    w: 1}:\n    p: &x\n      w: 2\nd: *x\ne:\n  w: 1\n"

	tcs := map[string]any{
		"map":       map[anchored]anchored{{P: p}: {P: q}},
		"map slice": yaml.MapSlice{{Key: anchored{P: p}, Value: anchored{P: q}}},
		"map item":  yaml.MapItem{Key: anchored{P: p}, Value: anchored{P: q}},
	}

	for name, value := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := yaml.Marshal(root{M: value, D: q, E: p})
			require.NoError(t, err)
			assert.Equal(t, want, string(got))
		})
	}
}

// TestEncoderAnchoredPointerRenamed checks that the copy writes a pointer in
// full after a callback gives the name of its anchor to an unnamed inline
// anchor.
func TestEncoderAnchoredPointerRenamed(t *testing.T) {
	t.Parallel()

	type fields struct {
		W int `yaml:"w"`
	}

	type autoFields struct {
		V fields `yaml:",inline,anchor"`
	}

	p := &fields{W: 1}
	value := struct {
		A *fields     `yaml:"a,anchor=x"`
		B *autoFields `yaml:"b"`
		C *fields     `yaml:"c"`
	}{A: p, B: &autoFields{V: fields{W: 2}}, C: p}

	got, err := yaml.MarshalWithOptions(value, yaml.MarshalAnchor(func(anchor *ast.AnchorNode, _ any) error {
		name, ok := anchor.Name.(*ast.StringNode)
		require.True(t, ok)

		name.Value = "x"

		return nil
	}))
	require.NoError(t, err)
	assert.Equal(t, "a: &x\n  w: 1\nb: &x\n  w: 2\nc:\n  w: 1\n", string(got))
}

// TestEncoderInlineAliasFieldRenamed checks that an inline alias field still
// merges an unnamed inline anchor after a callback gives another name to a
// later one. It does not merge the anchor when a value inside the mapping of
// the later one took the name.
func TestEncoderInlineAliasFieldRenamed(t *testing.T) {
	t.Parallel()

	type fields struct {
		W int `yaml:"w"`
	}

	type otherFields struct {
		G int `yaml:"g"`
	}

	type autoFields struct {
		V *fields `yaml:",inline,anchor"`
	}

	type aliasFields struct {
		V *fields `yaml:",inline,alias"`
	}

	type innerPointer struct {
		X *fields      `yaml:"x,anchor=anchor"`
		V *otherFields `yaml:",inline,anchor"`
	}

	type innerValue struct {
		X fields       `yaml:"x,anchor=anchor"`
		V *otherFields `yaml:",inline,anchor"`
	}

	p, q := &fields{W: 1}, &fields{W: 2}

	tcs := map[string]struct {
		value any
		want  string
		// The number of the anchor that the callback renames, from 1.
		renamed int
	}{
		"later anchor": {
			value: &struct {
				A autoFields  `yaml:"a"`
				B autoFields  `yaml:"b"`
				C aliasFields `yaml:"c"`
				D aliasFields `yaml:"d"`
			}{A: autoFields{V: p}, B: autoFields{V: q}, C: aliasFields{V: p}, D: aliasFields{V: q}},
			renamed: 2,
			want:    "a: &anchor\n  w: 1\nb: &y\n  w: 2\nc:\n  <<: *anchor\nd:\n  <<: *y\n",
		},
		"later anchor around a pointer that took the name": {
			value: &struct {
				A autoFields   `yaml:"a"`
				B innerPointer `yaml:"b"`
				C aliasFields  `yaml:"c"`
				D aliasFields  `yaml:"d"`
			}{A: autoFields{V: p}, B: innerPointer{X: q, V: &otherFields{G: 3}}, C: aliasFields{V: p}, D: aliasFields{V: q}},
			renamed: 3,
			want:    "a: &anchor\n  w: 1\nb: &y\n  x: &anchor\n    w: 2\n  g: 3\nc:\n  w: 1\nd:\n  <<: *anchor\n",
		},
		"later anchor around a struct value that took the name": {
			value: &struct {
				A autoFields  `yaml:"a"`
				B innerValue  `yaml:"b"`
				C aliasFields `yaml:"c"`
			}{A: autoFields{V: p}, B: innerValue{X: *q, V: &otherFields{G: 3}}, C: aliasFields{V: p}},
			renamed: 3,
			want:    "a: &anchor\n  w: 1\nb: &y\n  x: &anchor\n    w: 2\n  g: 3\nc:\n  w: 1\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			anchors := 0
			got, err := yaml.MarshalWithOptions(tc.value, yaml.MarshalAnchor(func(anchor *ast.AnchorNode, _ any) error {
				anchors++
				if anchors != tc.renamed {
					return nil
				}

				name, ok := anchor.Name.(*ast.StringNode)
				require.True(t, ok)

				name.Value = "y"

				return nil
			}))
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))
		})
	}
}

// anchoredFields is a marshaler whose YAML puts the anchor x on a mapping.
type anchoredFields struct{}

func (anchoredFields) MarshalYAML() ([]byte, error) {
	return []byte("&x {w: 2}"), nil
}

// anchoredDoc holds a value with an anchor ahead of a value that can use the
// anchor.
type anchoredDoc[A, B any] struct {
	A A `yaml:"a"`
	B B `yaml:"b"`
}

// replacingDoc anchors a pointer, holds a value that merges it, and then uses
// that value again.
type replacingDoc[P, B, C any] struct {
	A *P `yaml:"a,anchor=x"`
	B B  `yaml:"b"`
	C C  `yaml:"c"`
}

// TestEncoderInlineAliasField checks that the copy writes the pointer of an
// inline alias field as a merge of an alias when the last anchor of the name
// holds the value of the pointer. It does so also when the mapping of an
// unnamed inline anchor holds entries of other fields beside every entry of a
// pointer to a struct. The same rule covers the pointer of an inline field
// inside the inline alias field. A decode reads both fields only from a merge,
// so the pointer in full reads back as nil. The copy writes it in full when the
// alias reads another value, and after an inline field with a named anchor.
func TestEncoderInlineAliasField(t *testing.T) {
	t.Parallel()

	type fields struct {
		W int `yaml:"w"`
	}

	type optional struct {
		W int `yaml:"w"`
		S int `yaml:"s,omitempty"`
	}

	type pair struct {
		A int `yaml:"a"`
		B int `yaml:"b"`
	}

	type quota struct {
		Q int `yaml:"q"`
	}

	type sibling struct {
		V *fields `yaml:",inline,anchor"`
		S int     `yaml:"s"`
	}

	type named struct {
		V *fields `yaml:",inline,anchor=x"`
		S int     `yaml:"s"`
	}

	type alias struct {
		V *fields `yaml:",inline,alias"`
	}

	type image struct {
		Image string `yaml:"image"`
	}

	type template struct {
		Name string `yaml:"name"`
		Spec *image `yaml:"spec,anchor=spec"`
	}

	type service struct {
		Base *image `yaml:",inline,alias"`
		Port int    `yaml:"port"`
	}

	type config struct {
		Templates []template `yaml:"templates"`
		Services  []service  `yaml:"services"`
	}

	type unnamedTemplate struct {
		Spec *image `yaml:"spec,anchor"`
	}

	type reuse struct {
		A *fields `yaml:"a,anchor=x"`
		B *fields `yaml:"b,anchor=x"`
		C alias   `yaml:"c"`
	}

	type nested struct {
		P *fields `yaml:"p,anchor=x"`
		W int     `yaml:"w"`
	}

	type nestedAlias struct {
		V *nested `yaml:",inline,alias"`
	}

	type replaced struct {
		V *fields `yaml:",inline,anchor"`
		W int     `yaml:"w"`
	}

	type mapSibling struct {
		V *map[string]int `yaml:",inline,anchor"`
		S int             `yaml:"s"`
	}

	type mapAlias struct {
		V *map[string]int `yaml:",inline,alias"`
	}

	type mapPtrSibling struct {
		V **map[string]int `yaml:",inline,anchor"`
		S int              `yaml:"s"`
	}

	type mapPtrAlias struct {
		V **map[string]int `yaml:",inline,alias"`
	}

	type twoAliases struct {
		U *quota  `yaml:",inline,alias"`
		V *fields `yaml:",inline,alias"`
	}

	type sameAliases struct {
		U *fields `yaml:",inline,alias"`
		V *fields `yaml:",inline,alias"`
	}

	type inlinePointer struct {
		P *fields `yaml:",inline"`
	}

	type nestedPointer struct {
		U *fields        `yaml:",inline,alias"`
		V *inlinePointer `yaml:",inline,alias"`
	}

	type twoAnchors struct {
		A *fields     `yaml:"a,anchor=x"`
		B *fields     `yaml:"b,anchor=x"`
		C sameAliases `yaml:"c"`
	}

	type unnamed struct {
		V *fields `yaml:",inline,anchor"`
	}

	type unnamedQuota struct {
		V *quota `yaml:",inline,anchor"`
	}

	type anchoredField struct {
		S *fields `yaml:"s,anchor=x"`
	}

	type merging struct {
		P *fields `yaml:",inline"`
		J int     `yaml:"j"`
	}

	type mergingAlias struct {
		V *merging `yaml:",inline,alias"`
	}

	p, q := &fields{W: 1}, &quota{Q: 5}

	type quotaAlias struct {
		V *quota `yaml:",inline,alias"`
	}

	type namedQuota struct {
		V *quota `yaml:",inline,anchor=x"`
	}

	type forgetting struct {
		S *fields    `yaml:"s,anchor=x"`
		T namedQuota `yaml:"t"`
		U *fields    `yaml:",inline,anchor"`
	}

	type anchorAndAlias struct {
		S *fields `yaml:"s,anchor=x"`
		V *quota  `yaml:",inline,alias"`
	}

	type anchorAndNestedAlias struct {
		S *fields    `yaml:"s,anchor=x"`
		D quotaAlias `yaml:"d"`
	}

	type quotaAnchor struct {
		Q *quota  `yaml:"q,anchor=anchor"`
		S *fields `yaml:"s,anchor=y"`
	}

	type inlineAliasEntry struct {
		I *fields `yaml:",inline,alias"`
		K int     `yaml:"k"`
	}

	type inlineAny struct {
		I any `yaml:",inline"`
		J int `yaml:"j"`
	}

	type inlineAnyAlias struct {
		V *inlineAny `yaml:",inline,alias"`
	}

	// The copy reaches the alias field after it wrote the unnamed anchor.
	type aliasAfterAnchor struct {
		S *fields    `yaml:"s,anchor=x"`
		T namedQuota `yaml:"t"`
		U *fields    `yaml:",inline,anchor"`
		D quotaAlias `yaml:"d"`
	}

	type aliasBeforeAnchor struct {
		S *fields    `yaml:"s,anchor=x"`
		T namedQuota `yaml:"t"`
		D quotaAlias `yaml:"d"`
		U *fields    `yaml:",inline,anchor"`
	}

	type spareAnchor struct {
		S *fields    `yaml:"s,anchor=x"`
		D quotaAlias `yaml:"d"`
		U *fields    `yaml:",inline,anchor"`
	}

	type spareInNeeded struct {
		M spareAnchor `yaml:"m"`
		U *fields     `yaml:",inline,anchor"`
	}

	type spareInSpare struct {
		T *fields     `yaml:"t,anchor=y"`
		M spareAnchor `yaml:"m"`
		U *fields     `yaml:",inline,anchor"`
	}

	type mapAnchor struct {
		D quotaAlias               `yaml:"d"`
		M map[string]anchoredField `yaml:"m"`
		U *fields                  `yaml:",inline,anchor"`
	}

	type unnamedField struct {
		D quotaAlias `yaml:"d"`
		S *fields    `yaml:"s,anchor"`
		U *fields    `yaml:",inline,anchor"`
	}

	type quotaInAlias struct {
		V struct {
			P *quota `yaml:",inline"`
		} `yaml:",inline,alias"`
	}

	type spareInAlias struct {
		S *fields      `yaml:"s,anchor=x"`
		D quotaInAlias `yaml:"d"`
		U *fields      `yaml:",inline,anchor"`
	}

	type inAliasField struct {
		V inlinePointer `yaml:",inline,alias"`
	}

	type twoInAliasField struct {
		V struct {
			P *fields `yaml:",inline"`
			Q *fields `yaml:",inline"`
		} `yaml:",inline,alias"`
	}

	type mergingMap struct {
		P *fields        `yaml:",inline"`
		M map[string]int `yaml:",inline"`
	}

	type mergingMapAlias struct {
		V *mergingMap `yaml:",inline,alias"`
	}

	type mergingMapSibling struct {
		V *mergingMap `yaml:",inline,anchor"`
		S int         `yaml:"s"`
	}

	type entryJ struct {
		J int `yaml:"j"`
	}

	type entryR struct {
		R int `yaml:"r"`
	}

	type sameEntryFirst struct {
		Q *entryJ  `yaml:",inline"`
		V *merging `yaml:",inline,anchor"`
	}

	type mergingText struct {
		I any       `yaml:",inline"`
		T plainText `yaml:",inline"`
	}

	type mergingTextAlias struct {
		V *mergingText `yaml:",inline,alias"`
	}

	type sameTextFirst struct {
		Q *entryR      `yaml:",inline"`
		V *mergingText `yaml:",inline,anchor"`
	}

	type sharedMerge struct {
		W int        `yaml:"w"`
		U *fields    `yaml:",inline,alias"`
		V *inlineAny `yaml:",inline,anchor"`
	}

	p2, equal := &fields{W: 2}, &fields{W: 1}
	q2 := &quota{Q: 6}
	mt := &mergingText{I: &inlineAliasEntry{I: p, K: 8}}
	ia := &inlineAny{I: &inlineAliasEntry{I: p, K: 8}, J: 5}
	mp := &merging{P: p, J: 5}
	mm := &mergingMap{P: p, M: map[string]int{"k": 8}}
	o := &optional{W: 1, S: 2}
	n := &nested{P: p, W: 5}
	m := &map[string]int{"w": 1}
	dev, prod := &image{Image: "dev:1"}, &image{Image: "prod:1"}
	zero, one := 0, 1

	var (
		inQuota quotaInAlias
		inTwo   twoInAliasField
	)

	inQuota.V.P = q
	inTwo.V.P, inTwo.V.Q = p, p

	tcs := map[string]struct {
		value any
		want  string
		// Reports whether the decode of the text equals value.
		readsBack bool
	}{
		"omitted float beside an integer": {
			value: struct {
				A sibling `yaml:"a"`
				B struct {
					V *fields `yaml:",inline,alias"`
					S float64 `yaml:"s,omitempty"`
				} `yaml:"b"`
			}{
				A: sibling{V: p},
				B: struct {
					V *fields `yaml:",inline,alias"`
					S float64 `yaml:"s,omitempty"`
				}{V: p},
			},
			want:      "a: &anchor\n  w: 1\n  s: 0\nb:\n  <<: *anchor\n",
			readsBack: true,
		},
		"omitted struct beside a flow mapping": {
			value: struct {
				A struct {
					V *fields `yaml:",inline,anchor"`
					S pair    `yaml:"s,flow"`
				} `yaml:"a"`
				B struct {
					V *fields `yaml:",inline,alias"`
					S pair    `yaml:"s,omitempty"`
				} `yaml:"b"`
			}{
				A: struct {
					V *fields `yaml:",inline,anchor"`
					S pair    `yaml:"s,flow"`
				}{V: p},
				B: struct {
					V *fields `yaml:",inline,alias"`
					S pair    `yaml:"s,omitempty"`
				}{V: p},
			},
			want:      "a: &anchor\n  w: 1\n  s: {a: 0, b: 0}\nb:\n  <<: *anchor\n",
			readsBack: true,
		},
		"omitted integer beside an anchor": {
			value: struct {
				A struct {
					V *fields `yaml:",inline,anchor"`
					S *int    `yaml:"s,anchor=n"`
				} `yaml:"a"`
				B struct {
					V *fields `yaml:",inline,alias"`
					S int     `yaml:"s,omitempty"`
				} `yaml:"b"`
			}{
				A: struct {
					V *fields `yaml:",inline,anchor"`
					S *int    `yaml:"s,anchor=n"`
				}{V: p, S: &zero},
				B: struct {
					V *fields `yaml:",inline,alias"`
					S int     `yaml:"s,omitempty"`
				}{V: p},
			},
			want:      "a: &anchor\n  w: 1\n  s: &n 0\nb:\n  <<: *anchor\n",
			readsBack: true,
		},
		"entry of the anchor that a field replaces": {
			value: struct {
				A struct {
					V *fields `yaml:",inline,anchor"`
					W *int    `yaml:"w,anchor=n"`
				} `yaml:"a"`
				B alias `yaml:"b"`
			}{
				A: struct {
					V *fields `yaml:",inline,anchor"`
					W *int    `yaml:"w,anchor=n"`
				}{V: p, W: &one},
				B: alias{V: p},
			},
			want: "a: &anchor\n  w: &n 1\nb:\n  w: 1\n",
		},
		"nil inline field beside the alias": {
			value: struct {
				A struct {
					V *optional `yaml:",inline,anchor"`
					T int       `yaml:"t"`
				} `yaml:"a"`
				B struct {
					U *struct {
						S int `yaml:"s,omitempty"`
					} `yaml:",inline"`
					V *optional `yaml:",inline,alias"`
				} `yaml:"b"`
			}{
				A: struct {
					V *optional `yaml:",inline,anchor"`
					T int       `yaml:"t"`
				}{V: o, T: 3},
				B: struct {
					U *struct {
						S int `yaml:"s,omitempty"`
					} `yaml:",inline"`
					V *optional `yaml:",inline,alias"`
				}{V: o},
			},
			want: "a: &anchor\n  w: 1\n  s: 2\n  t: 3\nb:\n  <<: *anchor\n",
		},
		"inline field with an omitted key of the anchor": {
			value: struct {
				A sibling `yaml:"a"`
				B struct {
					V *fields `yaml:",inline,alias"`
					R struct {
						W int `yaml:"w,omitempty"`
					} `yaml:",inline"`
				} `yaml:"b"`
			}{
				A: sibling{V: p, S: 2},
				B: struct {
					V *fields `yaml:",inline,alias"`
					R struct {
						W int `yaml:"w,omitempty"`
					} `yaml:",inline"`
				}{V: p},
			},
			want: "a: &anchor\n  w: 1\n  s: 2\nb:\n  <<: *anchor\n",
		},
		"after a named inline anchor beside a second alias": {
			value: struct {
				A named `yaml:"a"`
				B struct {
					V *fields `yaml:",inline,alias"`
					X *quota  `yaml:"x,anchor=y"`
					U *quota  `yaml:",inline,alias"`
				} `yaml:"b"`
			}{
				A: named{V: p, S: 2},
				B: struct {
					V *fields `yaml:",inline,alias"`
					X *quota  `yaml:"x,anchor=y"`
					U *quota  `yaml:",inline,alias"`
				}{V: p, X: q, U: q},
			},
			want: "a: &x\n  w: 1\n  s: 2\nb:\n  w: 1\n  x: &y\n    q: 5\n  <<: *y\n",
		},
		"after a named inline anchor beside a merge key": {
			value: struct {
				A named `yaml:"a"`
				B struct {
					V *fields   `yaml:",inline,alias"`
					U mergeText `yaml:",inline"`
				} `yaml:"b"`
			}{
				A: named{V: p, S: 2},
				B: struct {
					V *fields   `yaml:",inline,alias"`
					U mergeText `yaml:",inline"`
				}{V: p},
			},
			want: "a: &x\n  w: 1\n  s: 2\nb:\n  w: 1\n  <<: {q: 5}\n  r: 1\n",
		},
		"list of anchors with one name": {
			value: config{
				Templates: []template{{Name: "dev", Spec: dev}, {Name: "prod", Spec: prod}},
				Services:  []service{{Base: dev, Port: 1}, {Base: prod, Port: 2}},
			},
			want: "templates:\n- name: dev\n  spec: &spec\n    image: dev:1\n" +
				"- name: prod\n  spec: &spec\n    image: prod:1\n" +
				"services:\n- image: dev:1\n  port: 1\n- <<: *spec\n  port: 2\n",
		},
		"map of unnamed anchors": {
			value: struct {
				Templates map[string]unnamedTemplate `yaml:"templates"`
				Services  []service                  `yaml:"services"`
			}{
				Templates: map[string]unnamedTemplate{"dev": {Spec: dev}, "prod": {Spec: prod}},
				Services:  []service{{Base: dev, Port: 1}, {Base: prod, Port: 2}},
			},
			want: "templates:\n  dev:\n    spec: &spec\n      image: dev:1\n" +
				"  prod:\n    spec: &spec\n      image: prod:1\n" +
				"services:\n- image: dev:1\n  port: 1\n- <<: *spec\n  port: 2\n",
		},
		"after a later anchor of the name": {
			value: reuse{A: p, B: p2, C: alias{V: p}},
			want:  "a: &x\n  w: 1\nb: &x\n  w: 2\nc:\n  w: 1\n",
		},
		"after a later anchor of the name on an equal value": {
			value:     reuse{A: p, B: &fields{W: 1}, C: alias{V: p}},
			want:      "a: &x\n  w: 1\nb: &x\n  w: 1\nc:\n  <<: *x\n",
			readsBack: true,
		},
		"after an anchor that holds its name": {
			value: struct {
				A *nested     `yaml:"a,anchor=x"`
				C nestedAlias `yaml:"c"`
			}{A: n, C: nestedAlias{V: n}},
			want: "a: &x\n  p: &x\n    w: 1\n  w: 5\nc:\n  p: *x\n  w: 5\n",
		},
		"after a later anchor of the name on a struct": {
			value: struct {
				A *fields `yaml:"a,anchor=x"`
				B fields  `yaml:"b,anchor=x"`
				C alias   `yaml:"c"`
			}{A: p, B: fields{W: 2}, C: alias{V: p}},
			want: "a: &x\n  w: 1\nb: &x\n  w: 2\nc:\n  w: 1\n",
		},
		"after a later anchor of the name from a marshaler": {
			value: struct {
				A *fields        `yaml:"a,anchor=x"`
				B anchoredFields `yaml:"b"`
				C alias          `yaml:"c"`
			}{A: p, C: alias{V: p}},
			want: "a: &x\n  w: 1\nb: &x {w: 2}\nc:\n  w: 1\n",
		},
		"list of unnamed inline anchors beside other fields": {
			value: struct {
				A []sibling `yaml:"a"`
				B alias     `yaml:"b"`
				C alias     `yaml:"c"`
			}{A: []sibling{{V: p, S: 3}, {V: p2, S: 4}}, B: alias{V: p}, C: alias{V: p2}},
			want: "a:\n- &anchor\n  w: 1\n  s: 3\n- &anchor\n  w: 2\n  s: 4\n" +
				"b:\n  w: 1\nc:\n  <<: *anchor\n",
		},
		"entry of the anchor that a field replaces with another value": {
			value: struct {
				A replaced `yaml:"a"`
				B alias    `yaml:"b"`
			}{A: replaced{V: p, W: 7}, B: alias{V: p}},
			want: "a: &anchor\n  w: 7\nb:\n  w: 1\n",
		},
		"map beside another field of the anchor": {
			value: struct {
				A mapSibling `yaml:"a"`
				B mapAlias   `yaml:"b"`
			}{A: mapSibling{V: m, S: 2}, B: mapAlias{V: m}},
			want: "a: &anchor\n  w: 1\n  s: 2\nb:\n  w: 1\n",
		},
		"pointer to a map beside another field of the anchor": {
			value: struct {
				A mapPtrSibling `yaml:"a"`
				B mapPtrAlias   `yaml:"b"`
			}{A: mapPtrSibling{V: &m, S: 2}, B: mapPtrAlias{V: &m}},
			want: "a: &anchor\n  w: 1\n  s: 2\nb:\n  w: 1\n",
		},
		"two alias fields whose anchors share a name": {
			value: struct {
				A *quota     `yaml:"a,anchor=x"`
				B *fields    `yaml:"b,anchor=x"`
				C twoAliases `yaml:"c"`
			}{A: q, B: p2, C: twoAliases{U: q, V: p2}},
			want: "a: &x\n  q: 5\nb: &x\n  w: 2\nc:\n  q: 5\n  <<: *x\n",
		},
		"two alias fields with equal values whose anchors share a name": {
			value:     twoAnchors{A: p, B: equal, C: sameAliases{U: p, V: equal}},
			want:      "a: &x\n  w: 1\nb: &x\n  w: 1\nc:\n  <<: *x\n",
			readsBack: true,
		},
		"two alias fields with equal values in the reverse order of their anchors": {
			value:     twoAnchors{A: p, B: equal, C: sameAliases{U: equal, V: p}},
			want:      "a: &x\n  w: 1\nb: &x\n  w: 1\nc:\n  <<: *x\n",
			readsBack: true,
		},
		"two alias fields with equal values whose anchors have different names": {
			value: struct {
				A *fields     `yaml:"a,anchor=x"`
				B *fields     `yaml:"b,anchor=y"`
				C sameAliases `yaml:"c"`
			}{A: p, B: equal, C: sameAliases{U: p, V: equal}},
			want:      "a: &x\n  w: 1\nb: &y\n  w: 1\nc:\n  <<: *x\n",
			readsBack: true,
		},
		"two alias fields with equal values, one in an inline field": {
			value: struct {
				A *fields       `yaml:"a,anchor=x"`
				B *fields       `yaml:"b,anchor=x"`
				C nestedPointer `yaml:"c"`
			}{A: p, B: equal, C: nestedPointer{U: p, V: &inlinePointer{P: equal}}},
			want:      "a: &x\n  w: 1\nb: &x\n  w: 1\nc:\n  <<: *x\n",
			readsBack: true,
		},
		"beside an unnamed inline anchor whose pointer a field anchors": {
			value: struct {
				A unnamed `yaml:"a"`
				C struct {
					S *fields `yaml:"s,anchor=x"`
					U *fields `yaml:",inline,anchor"`
					V *fields `yaml:",inline,alias"`
				} `yaml:"c"`
			}{
				A: unnamed{V: p},
				C: struct {
					S *fields `yaml:"s,anchor=x"`
					U *fields `yaml:",inline,anchor"`
					V *fields `yaml:",inline,alias"`
				}{S: p2, U: p2, V: p},
			},
			want:      "a: &anchor\n  w: 1\nc:\n  s: &x\n    w: 2\n  w: 2\n  <<: *anchor\n",
			readsBack: true,
		},
		"beside an unnamed inline anchor of another type whose pointer a field anchors": {
			value: struct {
				A unnamedQuota `yaml:"a"`
				C struct {
					S *fields `yaml:"s,anchor=x"`
					U *fields `yaml:",inline,anchor"`
					V *quota  `yaml:",inline,alias"`
				} `yaml:"c"`
			}{
				A: unnamedQuota{V: q},
				C: struct {
					S *fields `yaml:"s,anchor=x"`
					U *fields `yaml:",inline,anchor"`
					V *quota  `yaml:",inline,alias"`
				}{S: p2, U: p2, V: q},
			},
			want:      "a: &anchor\n  q: 5\nc:\n  s: &x\n    w: 2\n  w: 2\n  <<: *anchor\n",
			readsBack: true,
		},
		"ahead of an unnamed inline anchor whose pointer a field anchors": {
			value: struct {
				A unnamedQuota `yaml:"a"`
				C struct {
					V *quota  `yaml:",inline,alias"`
					S *fields `yaml:"s,anchor=x"`
					U *fields `yaml:",inline,anchor"`
				} `yaml:"c"`
			}{
				A: unnamedQuota{V: q},
				C: struct {
					V *quota  `yaml:",inline,alias"`
					S *fields `yaml:"s,anchor=x"`
					U *fields `yaml:",inline,anchor"`
				}{V: q, S: p2, U: p2},
			},
			want:      "a: &anchor\n  q: 5\nc:\n  <<: *anchor\n  s: &x\n    w: 2\n  w: 2\n",
			readsBack: true,
		},
		"beside an unnamed inline anchor whose pointer a nested field anchors": {
			value: struct {
				A unnamedQuota `yaml:"a"`
				C struct {
					N anchoredField `yaml:"t"`
					U *fields       `yaml:",inline,anchor"`
					V *quota        `yaml:",inline,alias"`
				} `yaml:"c"`
			}{
				A: unnamedQuota{V: q},
				C: struct {
					N anchoredField `yaml:"t"`
					U *fields       `yaml:",inline,anchor"`
					V *quota        `yaml:",inline,alias"`
				}{N: anchoredField{S: p2}, U: p2, V: q},
			},
			want:      "a: &anchor\n  q: 5\nc:\n  t:\n    s: &x\n      w: 2\n  w: 2\n  <<: *anchor\n",
			readsBack: true,
		},
		"beside an unnamed inline anchor that the mapping holds": {
			value: struct {
				A unnamedQuota `yaml:"a"`
				C struct {
					S *fields `yaml:"s,anchor=x"`
					U *fields `yaml:",inline,anchor"`
					V *quota  `yaml:",inline,alias"`
				} `yaml:"c"`
			}{
				A: unnamedQuota{V: q},
				C: struct {
					S *fields `yaml:"s,anchor=x"`
					U *fields `yaml:",inline,anchor"`
					V *quota  `yaml:",inline,alias"`
				}{S: p, U: p2, V: q},
			},
			want: "a: &anchor\n  q: 5\nc: &anchor\n  s: &x\n    w: 1\n  w: 2\n  q: 5\n",
		},
		"after an unnamed inline anchor whose pointer lost the anchor of a field": {
			value: struct {
				B forgetting `yaml:"b"`
				C alias      `yaml:"c"`
			}{B: forgetting{S: p, T: namedQuota{V: q}, U: p}, C: alias{V: p}},
			want: "b: &anchor\n  s: &x\n    w: 1\n  t: &x\n    q: 5\n  w: 1\n" +
				"c:\n  <<: *anchor\n",
			readsBack: true,
		},
		"beside a field that anchors the pointer of an outer unnamed inline anchor": {
			value: struct {
				A unnamedQuota `yaml:"a"`
				B struct {
					N anchorAndAlias `yaml:"t"`
					U *fields        `yaml:",inline,anchor"`
				} `yaml:"b"`
			}{
				A: unnamedQuota{V: q},
				B: struct {
					N anchorAndAlias `yaml:"t"`
					U *fields        `yaml:",inline,anchor"`
				}{N: anchorAndAlias{S: p, V: q}, U: p},
			},
			want:      "a: &anchor\n  q: 5\nb:\n  t:\n    s: &x\n      w: 1\n    <<: *anchor\n  <<: *x\n",
			readsBack: true,
		},
		"in a struct beside a field that anchors the pointer of an outer unnamed inline anchor": {
			value: struct {
				A unnamedQuota `yaml:"a"`
				B struct {
					N anchorAndNestedAlias `yaml:"t"`
					U *fields              `yaml:",inline,anchor"`
				} `yaml:"b"`
			}{
				A: unnamedQuota{V: q},
				B: struct {
					N anchorAndNestedAlias `yaml:"t"`
					U *fields              `yaml:",inline,anchor"`
				}{N: anchorAndNestedAlias{S: p, D: quotaAlias{V: q}}, U: p},
			},
			want:      "a: &anchor\n  q: 5\nb:\n  t:\n    s: &x\n      w: 1\n    d:\n      <<: *anchor\n  <<: *x\n",
			readsBack: true,
		},
		"ahead of a nested field that anchors the pointer of an unnamed inline anchor": {
			value: struct {
				A unnamedQuota `yaml:"a"`
				B struct {
					D quotaAlias      `yaml:"d"`
					T []anchoredField `yaml:"t"`
					U *fields         `yaml:",inline,anchor"`
				} `yaml:"b"`
			}{
				A: unnamedQuota{V: q},
				B: struct {
					D quotaAlias      `yaml:"d"`
					T []anchoredField `yaml:"t"`
					U *fields         `yaml:",inline,anchor"`
				}{D: quotaAlias{V: q}, T: []anchoredField{{S: p}}, U: p},
			},
			want:      "a: &anchor\n  q: 5\nb:\n  d:\n    <<: *anchor\n  t:\n  - s: &x\n      w: 1\n  <<: *x\n",
			readsBack: true,
		},
		// The mapping of b holds the unnamed anchor, but the anchor of b.t.q
		// takes the name after it.
		"after a nested anchor that takes the name of an unnamed inline anchor": {
			value: struct {
				A unnamed `yaml:"a"`
				B struct {
					T quotaAnchor `yaml:"t"`
					N struct {
						D quotaAlias `yaml:"d"`
						U *fields    `yaml:",inline,anchor"`
					} `yaml:"m"`
					U *image `yaml:",inline,anchor"`
				} `yaml:"b"`
			}{
				A: unnamed{V: p},
				B: struct {
					T quotaAnchor `yaml:"t"`
					N struct {
						D quotaAlias `yaml:"d"`
						U *fields    `yaml:",inline,anchor"`
					} `yaml:"m"`
					U *image `yaml:",inline,anchor"`
				}{
					T: quotaAnchor{Q: q, S: p2},
					N: struct {
						D quotaAlias `yaml:"d"`
						U *fields    `yaml:",inline,anchor"`
					}{D: quotaAlias{V: q}, U: p2},
					U: dev,
				},
			},
			want: "a: &anchor\n  w: 1\nb: &anchor\n  t:\n    q: &anchor\n      q: 5\n    s: &y\n      w: 2\n" +
				"  m:\n    d:\n      <<: *anchor\n    <<: *y\n  image: dev:1\n",
			readsBack: true,
		},
		"merged entry of the anchor that a field replaces": {
			value: struct {
				A *fields `yaml:"a,anchor=x"`
				B struct {
					V *merging `yaml:",inline,anchor"`
					W int      `yaml:"w"`
				} `yaml:"b"`
				C mergingAlias `yaml:"c"`
			}{
				A: p,
				B: struct {
					V *merging `yaml:",inline,anchor"`
					W int      `yaml:"w"`
				}{V: mp, W: 7},
				C: mergingAlias{V: mp},
			},
			want: "a: &x\n  w: 1\nb: &anchor\n  <<: *x\n  j: 5\n  w: 7\nc:\n  <<: *x\n  j: 5\n",
		},
		"merged entry in an interface of the anchor that a field replaces": {
			value: struct {
				A *fields `yaml:"a,anchor=x"`
				B struct {
					V *inlineAny `yaml:",inline,anchor"`
					W int        `yaml:"w"`
				} `yaml:"b"`
				C struct {
					V *inlineAny `yaml:",inline,alias"`
				} `yaml:"c"`
			}{
				A: p,
				B: struct {
					V *inlineAny `yaml:",inline,anchor"`
					W int        `yaml:"w"`
				}{V: ia, W: 7},
				C: struct {
					V *inlineAny `yaml:",inline,alias"`
				}{V: ia},
			},
			want: "a: &x\n  w: 1\nb: &anchor\n  <<: *x\n  k: 8\n  j: 5\n  w: 7\n" +
				"c:\n  <<: *x\n  k: 8\n  j: 5\n",
		},
		"merged entry of the anchor in the merge key of an earlier field": {
			value: replacingDoc[fields, sharedMerge, inlineAnyAlias]{
				A: p,
				B: sharedMerge{W: 7, U: p, V: ia},
				C: inlineAnyAlias{V: ia},
			},
			want: "a: &x\n  w: 1\nb: &anchor\n  w: 7\n  <<: *x\n  k: 8\n  j: 5\n" +
				"c:\n  <<: *x\n  k: 8\n  j: 5\n",
		},
		"merge key of the anchor after a field with an entry of the pointer": {
			value: replacingDoc[fields, sameEntryFirst, mergingAlias]{
				A: p,
				B: sameEntryFirst{Q: &entryJ{J: 5}, V: mp},
				C: mergingAlias{V: mp},
			},
			want:      "a: &x\n  w: 1\nb: &anchor\n  j: 5\n  <<: *x\nc:\n  <<: *anchor\n",
			readsBack: true,
		},
		"merge key of the anchor after a field with an entry of a marshaler": {
			value: replacingDoc[fields, sameTextFirst, mergingTextAlias]{
				A: p,
				B: sameTextFirst{Q: &entryR{R: 3}, V: mt},
				C: mergingTextAlias{V: mt},
			},
			want: "a: &x\n  w: 1\nb: &anchor\n  r: 3\n  <<: *x\n  k: 8\nc:\n  <<: *anchor\n",
		},
		"after an unnamed inline anchor whose pointer lost its anchor": {
			value: anchoredDoc[unnamedQuota, aliasAfterAnchor]{
				A: unnamedQuota{V: q},
				B: aliasAfterAnchor{S: p, T: namedQuota{V: q2}, U: p, D: quotaAlias{V: q}},
			},
			want: "a: &anchor\n  q: 5\nb: &anchor\n  s: &x\n    w: 1\n  t: &x\n    q: 6\n" +
				"  w: 1\n  d:\n    q: 5\n",
		},
		"ahead of an unnamed inline anchor whose pointer lost its anchor": {
			value: anchoredDoc[unnamedQuota, aliasBeforeAnchor]{
				A: unnamedQuota{V: q},
				B: aliasBeforeAnchor{S: p, T: namedQuota{V: q2}, D: quotaAlias{V: q}, U: p},
			},
			want: "a: &anchor\n  q: 5\nb:\n  s: &x\n    w: 1\n  t: &x\n    q: 6\n" +
				"  d:\n    <<: *anchor\n  w: 1\n",
			readsBack: true,
		},
		"in a struct whose outer struct puts the unnamed anchor on its mapping": {
			value: anchoredDoc[unnamedQuota, spareInNeeded]{
				A: unnamedQuota{V: q},
				B: spareInNeeded{M: spareAnchor{S: p, D: quotaAlias{V: q}, U: p}, U: p2},
			},
			want: "a: &anchor\n  q: 5\nb: &anchor\n  m:\n    s: &x\n      w: 1\n" +
				"    d:\n      q: 5\n    <<: *x\n  w: 2\n",
		},
		"in two structs that do not need the unnamed anchor": {
			value: anchoredDoc[unnamedQuota, spareInSpare]{
				A: unnamedQuota{V: q},
				B: spareInSpare{T: p, M: spareAnchor{S: p2, D: quotaAlias{V: q}, U: p2}, U: p},
			},
			want: "a: &anchor\n  q: 5\nb:\n  t: &y\n    w: 1\n  m:\n    s: &x\n      w: 2\n" +
				"    d:\n      <<: *anchor\n    <<: *x\n  <<: *y\n",
			readsBack: true,
		},
		"ahead of a map that anchors the pointer of an unnamed inline anchor": {
			value: anchoredDoc[unnamedQuota, mapAnchor]{
				A: unnamedQuota{V: q},
				B: mapAnchor{
					D: quotaAlias{V: q},
					M: map[string]anchoredField{"k": {S: p}},
					U: p,
				},
			},
			want: "a: &anchor\n  q: 5\nb:\n  d:\n    <<: *anchor\n  m:\n    k:\n      s: &x\n        w: 1\n" +
				"  <<: *x\n",
			readsBack: true,
		},
		"ahead of an unnamed anchor on the pointer of an unnamed inline anchor": {
			value: anchoredDoc[unnamedQuota, unnamedField]{
				A: unnamedQuota{V: q},
				B: unnamedField{D: quotaAlias{V: q}, S: p, U: p},
			},
			want:      "a: &anchor\n  q: 5\nb:\n  d:\n    <<: *anchor\n  s: &s\n    w: 1\n  <<: *s\n",
			readsBack: true,
		},
		"in an inline field inside the field beside an unnamed inline anchor": {
			value: struct {
				A sibling      `yaml:"a"`
				C inAliasField `yaml:"c"`
			}{
				A: sibling{V: p, S: 2},
				C: inAliasField{V: inlinePointer{P: p}},
			},
			want:      "a: &anchor\n  w: 1\n  s: 2\nc:\n  <<: *anchor\n",
			readsBack: true,
		},
		"in an inline field inside the field with a repeated name": {
			value: struct {
				A *fields      `yaml:"a,anchor=x"`
				B *fields      `yaml:"b,anchor=x"`
				C inAliasField `yaml:"c"`
			}{A: p, B: equal, C: inAliasField{V: inlinePointer{P: p}}},
			want:      "a: &x\n  w: 1\nb: &x\n  w: 1\nc:\n  <<: *x\n",
			readsBack: true,
		},
		"in an inline field inside the field ahead of a spare unnamed anchor": {
			value: struct {
				A unnamedQuota `yaml:"a"`
				C spareInAlias `yaml:"c"`
			}{
				A: unnamedQuota{V: q},
				C: spareInAlias{S: p2, D: inQuota, U: p2},
			},
			want: "a: &anchor\n  q: 5\nc:\n  s: &x\n    w: 2\n" +
				"  d:\n    <<: *anchor\n  <<: *x\n",
			readsBack: true,
		},
		"in two inline fields inside the field with a repeated name": {
			value: struct {
				A *fields         `yaml:"a,anchor=x"`
				B *fields         `yaml:"b,anchor=x"`
				C twoInAliasField `yaml:"c"`
			}{A: p, B: equal, C: inTwo},
			want:      "a: &x\n  w: 1\nb: &x\n  w: 1\nc:\n  <<: *x\n",
			readsBack: true,
		},
		"merge key of the anchor beside a field with another key": {
			value: struct {
				A *fields `yaml:"a,anchor=x"`
				B struct {
					V *merging `yaml:",inline,anchor"`
					S int      `yaml:"s"`
				} `yaml:"b"`
				C mergingAlias `yaml:"c"`
			}{
				A: p,
				B: struct {
					V *merging `yaml:",inline,anchor"`
					S int      `yaml:"s"`
				}{V: mp, S: 7},
				C: mergingAlias{V: mp},
			},
			want:      "a: &x\n  w: 1\nb: &anchor\n  <<: *x\n  j: 5\n  s: 7\nc:\n  <<: *anchor\n",
			readsBack: true,
		},
		// The map in the alias field reads the entry s too.
		"merge key of the anchor of an inline map beside a field with another key": {
			value: replacingDoc[fields, mergingMapSibling, mergingMapAlias]{
				A: p,
				B: mergingMapSibling{V: mm, S: 7},
				C: mergingMapAlias{V: mm},
			},
			want: "a: &x\n  w: 1\nb: &anchor\n  <<: *x\n  k: 8\n  s: 7\nc:\n  <<: *x\n  k: 8\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := yaml.Marshal(tc.value)
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))

			back := reflect.New(reflect.TypeOf(tc.value))
			require.NoError(t, niceyaml.NewSourceFromBytes(got).DecodeInto(t.Context(), back.Interface()))

			if tc.readsBack {
				assert.Equal(t, tc.value, back.Elem().Interface())
			}
		})
	}
}

// quotedText is a marshaler whose YAML holds the string "<<" as a key.
type quotedText struct{}

func (quotedText) MarshalYAML() ([]byte, error) {
	return []byte("'<<': 5"), nil
}

// plainText is a marshaler whose YAML does not hold a merge key.
type plainText struct{}

func (plainText) MarshalYAML() ([]byte, error) {
	return []byte("r: 3"), nil
}

type mergeFields struct {
	W int `yaml:"w"`
}

type mergeQuota struct {
	Q int `yaml:"q"`
}

// mergeDoc anchors two pointers ahead of a value that uses them again.
type mergeDoc[T any] struct {
	A *mergeFields `yaml:"a,anchor=x"`
	B *mergeQuota  `yaml:"b,anchor=y"`
	C T            `yaml:"c"`
}

// mergeHolder holds an inline alias field.
type mergeHolder struct {
	W *mergeFields `yaml:",inline,alias"`
	Z int          `yaml:"z"`
}

// mergeOmitted holds an inline alias field in a struct that the encoder omits
// when the field is nil.
type mergeOmitted struct {
	N struct {
		W *mergeFields `yaml:",inline,alias"`
	} `yaml:",inline,omitempty"`
	Z int `yaml:"z"`
}

// mergeZero holds an inline alias field that reads the key w of the struct
// from a merge.
type mergeZero struct {
	W int         `yaml:"w"`
	F mergeFields `yaml:",inline,alias"`
}

// mergeZeroQuota holds an inline alias field that is not a pointer, so the
// field writes its zero entries.
type mergeZeroQuota struct {
	F mergeQuota `yaml:",inline,alias"`
	Z int        `yaml:"z"`
}

// mergeTwo holds two inline alias fields.
type mergeTwo struct {
	W *mergeFields `yaml:",inline,alias"`
	U *mergeQuota  `yaml:",inline,alias"`
	Z int          `yaml:"z"`
}

// mergeMap holds an inline map, which does not have an inline alias field.
type mergeMap struct {
	M map[string]int `yaml:",inline"`
	Z int            `yaml:"z"`
}

// mergeKeyed holds an inline alias field beside the key w.
type mergeKeyed[F any] struct {
	W int `yaml:"w"`
	F *F  `yaml:",inline,alias"`
}

// mergeInlineKeyed holds an inline alias field beside another inline field.
type mergeInlineKeyed[F, N any] struct {
	F *F `yaml:",inline,alias"`
	N N  `yaml:",inline"`
}

// mergeKeyedValue holds an inline alias field that is not a pointer.
type mergeKeyedValue[F any] struct {
	W int `yaml:"w"`
	F F   `yaml:",inline,alias"`
}

// mergeWrapped holds an inline pointer beside inline fields that can be nil.
type mergeWrapped struct {
	V *mergeFields   `yaml:",inline"`
	F *mergeQuota    `yaml:",inline,alias"`
	M map[string]int `yaml:",inline"`
	U *mergeQuota    `yaml:",inline"`
}

// mergeSingleKey holds an inline pointer beside the key s.
type mergeSingleKey struct {
	V *mergeFields `yaml:",inline"`
	S int          `yaml:"s"`
}

// mergeAlias holds an inline alias field alone.
type mergeAlias struct {
	F *mergeFields `yaml:",inline,alias"`
}

// mergeReader reads a key that none of its fields names.
type mergeReader struct {
	W int `yaml:"w"`
	Z int `yaml:"-"`
}

func (m *mergeReader) UnmarshalYAML(decode func(any) error) error {
	var entries map[string]int

	err := decode(&entries)
	if err != nil {
		return err
	}

	m.W, m.Z = entries["w"], entries["z"]

	return nil
}

// mergeReaderKeyed holds an inline alias field with an unmarshaler.
type mergeReaderKeyed struct {
	Z int          `yaml:"z"`
	F *mergeReader `yaml:",inline,alias"`
}

// mergeOptional omits the key w when it is zero.
type mergeOptional struct {
	W int `yaml:"w,omitempty"`
	R int `yaml:"r"`
}

// mergeRecursive holds an inline field of its own type.
type mergeRecursive struct {
	Next *mergeRecursive `yaml:",inline"`
	R    int             `yaml:"r"`
}

// mergeShared anchors a pointer, a struct that can hold it in an inline alias
// field, and a value that uses the struct again.
type mergeShared[F, V, D any] struct {
	F *F `yaml:"f,anchor=f"`
	V *V `yaml:"v,anchor=v"`
	D D  `yaml:"d"`
}

// mergeAliasText is a marshaler with an inline alias field.
type mergeAliasText struct {
	W *mergeFields `yaml:",inline,alias"`
}

func (mergeAliasText) MarshalYAML() ([]byte, error) {
	return []byte("k: 1"), nil
}

// mergeMarshaler holds an inline marshaler that has an inline alias field.
type mergeMarshaler struct {
	M mergeAliasText `yaml:",inline"`
	Z int            `yaml:"z"`
}

// mergeCycle holds an inline field that can lead back to the struct. The
// encoder omits that field, because IsZero reports true.
type mergeCycle struct {
	W    *mergeFields `yaml:",inline,alias"`
	Next *mergeCycle  `yaml:",inline,omitempty"`
	Z    int          `yaml:"z"`
}

func (*mergeCycle) IsZero() bool {
	return true
}

// mergeNested holds an inline alias field in the value of a key.
type mergeNested struct {
	K []map[string]mergeHolder `yaml:"k"`
}

// mergeNestedHolder holds an inline alias field beside one in the value of a
// key.
type mergeNestedHolder struct {
	K []map[string]mergeHolder `yaml:"k"`
	W *mergeFields             `yaml:",inline,alias"`
}

// mergeInline holds an inline pointer.
type mergeInline[T any] struct {
	V *T `yaml:",inline"`
}

// mergeInlinePlain holds an inline pointer beside a marshaler.
type mergeInlinePlain[T any] struct {
	V *T        `yaml:",inline"`
	M plainText `yaml:",inline"`
}

// mergeInlineQuota holds an inline pointer beside another one.
type mergeInlineQuota[T any] struct {
	V *T          `yaml:",inline"`
	U *mergeQuota `yaml:",inline"`
}

// mergeQuotaInline holds the fields of mergeInlineQuota in the other order.
type mergeQuotaInline[T any] struct {
	U *mergeQuota `yaml:",inline"`
	V *T          `yaml:",inline"`
}

// mergeAnchored anchors a pointer ahead of a value that uses it again.
type mergeAnchored[T, D any] struct {
	V *T `yaml:"v,anchor=v"`
	D D  `yaml:"d"`
}

// mergeKeyedQuota holds an inline alias field beside the keys w and q.
type mergeKeyedQuota struct {
	W int          `yaml:"w"`
	Q int          `yaml:"q"`
	F *mergeFields `yaml:",inline,alias"`
}

// mergeInlineBefore holds an inline pointer before an inline alias field.
type mergeInlineBefore[T, U any] struct {
	V *T `yaml:",inline"`
	U U  `yaml:",inline,alias"`
}

// mergeInlineAfter holds the fields of mergeInlineBefore in the other order.
type mergeInlineAfter[T, U any] struct {
	U U  `yaml:",inline,alias"`
	V *T `yaml:",inline"`
}

// mergeInlineNested holds an inline pointer beside an inline struct.
type mergeInlineNested[T, N any] struct {
	V *T `yaml:",inline"`
	N N  `yaml:",inline"`
}

// mergeInlineOmitempty holds an inline pointer before an inline alias field that
// the encoder omits when it is empty.
type mergeInlineOmitempty[T any] struct {
	V *T             `yaml:",inline"`
	U map[string]int `yaml:",inline,alias,omitempty"`
}

// mergeQuotaAlias holds an inline alias field that reads the key q.
type mergeQuotaAlias struct {
	U *mergeQuota `yaml:",inline,alias"`
}

// mergeInlineAlias holds an inline pointer in an inline alias field.
type mergeInlineAlias[T any] struct {
	T *mergeInline[T] `yaml:",inline,alias"`
}

// mergeZeroKeyed holds an inline alias field beside a zero one that reads the
// key z of the struct from a merge.
type mergeZeroKeyed struct {
	W *mergeFields `yaml:",inline,alias"`
	F mergeZ       `yaml:",inline,alias"`
	Z int          `yaml:"z"`
}

type mergeZ struct {
	Z int `yaml:"z"`
}

// mergeChain holds an inline alias field beside a key.
type mergeChain[T any] struct {
	H *T  `yaml:",inline,alias"`
	S int `yaml:"s"`
}

// mergeChainDoc anchors a pointer that a chain holds, then the chain.
type mergeChainDoc[T any] struct {
	A *mergeFields                                     `yaml:"a,anchor=x"`
	V *T                                               `yaml:"v,anchor=v"`
	U *mergeChain[T]                                   `yaml:"u,anchor=u"`
	C mergeInlineBefore[mergeChain[T], *mergeChain[T]] `yaml:"c"`
}

// mergeBoxed holds an inline field of an interface type.
type mergeBoxed struct {
	I any `yaml:",inline"`
	Z int `yaml:"z"`
}

// mergeAliasCycle holds an inline alias field that leads back to the struct
// through an inline pointer. The encoder omits that field.
type mergeAliasCycle struct {
	W *mergeFields  `yaml:",inline,alias"`
	N mergeBackward `yaml:",inline,alias,omitempty"`
}

type mergeBackward struct {
	P *mergeAliasCycle `yaml:",inline"`
}

func (mergeBackward) IsZero() bool {
	return true
}

// mergeReuse anchors two pointers under the name x, and a value between them.
type mergeReuse[P, T any] struct {
	A *mergeFields `yaml:"a,anchor=x"`
	V P            `yaml:"v,anchor=v"`
	B *mergeFields `yaml:"b,anchor=x,omitempty"`
	C T            `yaml:"c"`
}

// TestEncoderInlineMergeKeys checks that the copy writes at most one merge
// key into the mapping of a struct with inline fields. Go-yaml's encoder
// writes one for each inline pointer that an anchor holds, and a decode
// refuses the second.
func TestEncoderInlineMergeKeys(t *testing.T) {
	t.Parallel()

	type two struct {
		V *mergeFields `yaml:",inline"`
		U *mergeQuota  `yaml:",inline"`
	}

	type same struct {
		V *mergeFields `yaml:",inline"`
		U *mergeFields `yaml:",inline"`
	}

	type three struct {
		V *mergeFields `yaml:",inline"`
		U *mergeFields `yaml:",inline"`
		T *mergeFields `yaml:",inline"`
	}

	type sameNested struct {
		V *mergeFields `yaml:",inline"`
		N same         `yaml:",inline"`
	}

	type sameBesideAlias struct {
		V *mergeFields `yaml:",inline"`
		U *mergeFields `yaml:",inline"`
		T *mergeQuota  `yaml:",inline,alias"`
	}

	type sameBesideMarshaler struct {
		V *mergeFields `yaml:",inline"`
		U *mergeFields `yaml:",inline"`
		M plainText    `yaml:",inline"`
	}

	type holderBesideMarshaler struct {
		V *mergeHolder `yaml:",inline"`
		M plainText    `yaml:",inline"`
	}

	type nestedHolder struct {
		N struct {
			V *mergeHolder `yaml:",inline"`
		} `yaml:",inline"`
		M plainText `yaml:",inline"`
	}

	type holderBesideAlias struct {
		V *mergeHolder `yaml:",inline"`
		T *mergeFields `yaml:",inline,alias"`
	}

	type nestedBesideMarshaler struct {
		V *mergeNested `yaml:",inline"`
		M plainText    `yaml:",inline"`
	}

	type nestedBesideMerge struct {
		V *mergeNested `yaml:",inline"`
		M mergeText    `yaml:",inline"`
	}

	type aliasName struct {
		U *mergeQuota  `yaml:",inline"`
		V *mergeFields `yaml:",inline,alias=x"`
	}

	type wrongName struct {
		U *mergeQuota  `yaml:",inline"`
		V *mergeFields `yaml:",inline,alias=wrong"`
	}

	type iface struct {
		V *mergeFields `yaml:",inline"`
		U any          `yaml:",inline"`
	}

	type aliasFirst struct {
		V *mergeFields `yaml:",inline,alias"`
		U *mergeQuota  `yaml:",inline"`
	}

	type aliasLast struct {
		U *mergeQuota  `yaml:",inline"`
		V *mergeFields `yaml:",inline,alias"`
	}

	type aliasOmitempty struct {
		U *mergeQuota  `yaml:",inline"`
		V *mergeFields `yaml:",inline,alias,omitempty"`
	}

	type single struct {
		V *mergeFields `yaml:",inline"`
	}

	type alias struct {
		V *mergeFields `yaml:",inline,alias"`
	}

	type singleAlias struct {
		T *single   `yaml:",inline,alias"`
		M plainText `yaml:",inline"`
	}

	type singleValueAlias struct {
		T single    `yaml:",inline,alias"`
		M plainText `yaml:",inline"`
	}

	type sameInAlias struct {
		T *same `yaml:",inline,alias"`
	}

	type twoInAlias struct {
		T *two `yaml:",inline,alias"`
	}

	type aliasHolder struct {
		T *single `yaml:",inline,alias"`
	}

	type aliasHolderBesideMarshaler struct {
		V *aliasHolder `yaml:",inline"`
		M plainText    `yaml:",inline"`
	}

	type holderBesideQuota struct {
		V *mergeHolder `yaml:",inline"`
		T *mergeQuota  `yaml:",inline,alias"`
	}

	type nestedBesideQuota struct {
		V *mergeNested `yaml:",inline"`
		T *mergeQuota  `yaml:",inline,alias"`
	}

	type nestedAfterPointer struct {
		U *mergeFields `yaml:",inline"`
		V *mergeNested `yaml:",inline"`
	}

	type nestedBesideAlias struct {
		V *mergeNested `yaml:",inline"`
		T *mergeFields `yaml:",inline,alias"`
	}

	type sameNestedHolder struct {
		V *mergeNested `yaml:",inline"`
		U *mergeNested `yaml:",inline"`
	}

	type sharedAlias struct {
		T *mergeHolder `yaml:",inline,alias"`
	}

	type nestedShared struct {
		N mergeInline[mergeHolder] `yaml:",inline"`
		T *mergeHolder             `yaml:",inline,alias"`
	}

	type sharedReuse struct {
		T *mergeHolder `yaml:",inline,alias"`
		B *mergeFields `yaml:"b,anchor=v"`
		V *mergeHolder `yaml:",inline"`
	}

	type innerPointer struct {
		V *mergeFields `yaml:",inline"`
		S int          `yaml:"s"`
	}

	type innerAlias struct {
		F *innerPointer `yaml:",inline,alias"`
	}

	type outerPointer = mergeInline[mergeChain[innerAlias]]

	type outerDoc struct {
		A *mergeFields                                   `yaml:"a,anchor=x"`
		V *innerPointer                                  `yaml:"v,anchor=v"`
		U *mergeChain[innerAlias]                        `yaml:"u,anchor=u"`
		T *outerPointer                                  `yaml:"t,anchor=t"`
		C mergeInlineBefore[outerPointer, *outerPointer] `yaml:"c"`
	}

	type wrappedReuse struct {
		V *mergeHolder             `yaml:",inline"`
		B *mergeFields             `yaml:"b,anchor=v"`
		T mergeInline[mergeHolder] `yaml:",inline,alias"`
	}

	type inlineAnchor struct {
		U *mergeQuota `yaml:",inline,anchor=x"`
	}

	type forgottenAnchor struct {
		T *mergeFields             `yaml:",inline,alias"`
		B inlineAnchor             `yaml:"b"`
		N mergeInline[mergeFields] `yaml:",inline,alias"`
	}

	type inlineBesideAlias struct {
		N mergeInline[mergeFields] `yaml:",inline,alias"`
		U *mergeQuota              `yaml:",inline,alias"`
	}

	type keyedReuse struct {
		T *mergeKeyed[mergeFields] `yaml:",inline,alias"`
		B *mergeFields             `yaml:"b,anchor=v"`
		X *mergeFields             `yaml:"q,anchor=x"`
		V *mergeKeyed[mergeFields] `yaml:",inline"`
	}

	type nestedFirst struct {
		N single      `yaml:",inline"`
		U *mergeQuota `yaml:",inline"`
	}

	type nestedLast struct {
		U *mergeQuota `yaml:",inline"`
		N single      `yaml:",inline"`
	}

	type nestedAlias struct {
		U *mergeQuota `yaml:",inline"`
		N *alias      `yaml:",inline"`
	}

	type besideAlias struct {
		N struct {
			U *mergeQuota `yaml:",inline"`
			S int         `yaml:"s"`
		} `yaml:",inline"`
		V *mergeFields `yaml:",inline,alias"`
	}

	type omittedAlias struct {
		U *mergeQuota `yaml:",inline"`
		N *alias      `yaml:",inline,omitempty"`
	}

	type twoAliases struct {
		V *mergeFields `yaml:",inline,alias"`
		U *mergeQuota  `yaml:",inline,alias"`
	}

	type sameAlias struct {
		V *mergeFields `yaml:",inline,alias"`
		B *mergeFields `yaml:"b,anchor=x"`
		U *mergeFields `yaml:",inline,alias"`
	}

	type nestedSameAlias struct {
		V *mergeFields `yaml:",inline,alias"`
		N alias        `yaml:",inline"`
	}

	type marshalerFirst struct {
		M mergeText    `yaml:",inline"`
		V *mergeFields `yaml:",inline"`
	}

	type marshalerLast struct {
		V *mergeFields `yaml:",inline"`
		M mergeText    `yaml:",inline"`
	}

	type marshalerPointers struct {
		M ptrMarshaler `yaml:",inline"`
		N ptrMarshaler `yaml:",inline"`
	}

	type marshalerAlias struct {
		V *mergeFields `yaml:",inline,alias"`
		M mergeText    `yaml:",inline"`
	}

	type quoted struct {
		M quotedText   `yaml:",inline"`
		V *alias       `yaml:",inline"`
		T *mergeFields `yaml:",inline,alias"`
	}

	type quotedDoc struct {
		A *mergeFields `yaml:"a,anchor=x"`
		N struct {
			V *alias `yaml:",inline,anchor"`
			S int    `yaml:"s"`
		} `yaml:"e"`
		C quoted `yaml:"c"`
	}

	p, q := &mergeFields{W: 1}, &mergeQuota{Q: 5}

	const (
		head     = "a: &x\n  w: 1\nb: &y\n  q: 5\nc:\n"
		twoError = "inline fields put two merge keys into one mapping"
	)

	beside := besideAlias{V: p}
	beside.N.U, beside.N.S = q, 3

	quotes := quotedDoc{A: p, C: quoted{V: &alias{V: p}, T: p}}
	quotes.N.V, quotes.N.S = quotes.C.V, 2

	first, second := &mergeFields{W: 1}, &mergeFields{W: 9}
	holder := &mergeHolder{W: first, Z: 3}
	nested := &mergeNested{K: []map[string]mergeHolder{{"m": {W: first, Z: 3}}}}

	var inlineHolder nestedHolder

	inlineHolder.N.V = holder

	nilHolder, omitted := &mergeHolder{Z: 3}, &mergeOmitted{Z: 3}
	zeroField, twoFields := &mergeZero{W: 5}, &mergeTwo{U: q, Z: 3}
	zeroQuota := &mergeZeroQuota{Z: 3}
	nestedNil := &mergeNestedHolder{K: nested.K}
	inlineMap := &mergeMap{M: map[string]int{"m": 1, "z": 3}, Z: 3}
	marshaler, cycle := &mergeMarshaler{Z: 3}, &mergeCycle{Z: 3}
	cycle.Next = cycle

	keyed, lostKeyed := &mergeKeyed[mergeFields]{W: 5, F: first}, &mergeKeyed[mergeFields]{W: 5, F: second}
	optional, entries := &mergeOptional{R: 2}, &map[string]int{"k": 1}
	inlineFields, recursive := &mergeInline[mergeFields]{V: first}, &mergeRecursive{R: 2}
	keyedOptional := &mergeKeyed[mergeOptional]{W: 5, F: optional}
	keyedMap := &mergeKeyed[map[string]int]{W: 5, F: entries}
	keyedInline := &mergeKeyed[mergeInline[mergeFields]]{W: 5, F: inlineFields}
	keyedNil := &mergeKeyed[mergeHolder]{W: 5, F: nilHolder}
	keyedRecursive := &mergeKeyed[mergeRecursive]{W: 5, F: recursive}
	inlineKey := &mergeInlineKeyed[mergeFields, mergeFields]{F: first, N: mergeFields{W: 5}}
	mapKey := &mergeInlineKeyed[mergeFields, map[string]int]{F: first, N: map[string]int{"w": 5}}
	textKey := &mergeInlineKeyed[mergeOptional, plainText]{F: optional}
	keyedNested := &mergeInlineKeyed[mergeQuota, mergeKeyed[mergeFields]]{N: *keyed}

	wrapped := &mergeKeyed[mergeInline[mergeFields]]{W: 5, F: &mergeInline[mergeFields]{V: first}}
	wrappedValue := &mergeKeyedValue[mergeInline[mergeFields]]{W: 5, F: mergeInline[mergeFields]{V: first}}
	wrappedNil := &mergeKeyed[mergeWrapped]{W: 5, F: &mergeWrapped{V: first}}
	wrappedMap := &mergeKeyed[mergeWrapped]{W: 5, F: &mergeWrapped{V: first, M: map[string]int{"k": 2}}}
	wrappedKey := &mergeKeyed[mergeSingleKey]{W: 5, F: &mergeSingleKey{V: first, S: 2}}
	wrappedAlias := &mergeKeyed[mergeAlias]{W: 5, F: &mergeAlias{F: first}}
	wrappedText := &mergeKeyed[mergeInlinePlain[mergeFields]]{W: 5, F: &mergeInlinePlain[mergeFields]{V: first}}
	keyedQuota := &mergeKeyedQuota{W: 1, Q: 7, F: first}
	reader := &mergeReader{W: 1}
	readerKeyed := &mergeReaderKeyed{Z: 5, F: reader}

	zeroKeyed := &mergeZeroKeyed{W: first, Z: 3}
	chain, chainKeyed := &mergeChain[mergeHolder]{H: holder, S: 5}, &mergeChain[mergeKeyed[mergeFields]]{H: keyed, S: 5}
	chainNil := &mergeChain[mergeHolder]{H: nilHolder, S: 5}
	inner := &innerPointer{V: first}
	outer := &outerPointer{V: &mergeChain[innerAlias]{H: &innerAlias{F: inner}, S: 5}}
	boxed := &mergeBoxed{I: mergeAlias{F: first}, Z: 3}
	aliasCycle := &mergeAliasCycle{W: first}
	aliasCycle.N.P = aliasCycle

	type quotaAnchor struct {
		V *mergeQuota `yaml:",inline,anchor"`
	}

	type anchorAfterAlias struct {
		V *mergeQuota  `yaml:",inline,alias"`
		S *mergeFields `yaml:"s,anchor=x"`
		U *mergeFields `yaml:",inline,anchor"`
	}

	type replacedAnchor struct {
		S int              `yaml:"s"`
		I anchorAfterAlias `yaml:",inline"`
	}

	const (
		sharedHead = "a: &x\n  w: 1\nv: &v\n  <<: *x\n  z: 3\nc:\n"
		quotaHead  = "a: &x\n  w: 1\nv: &v\n  w: 1\n  q: 7\n  <<: *x\nc:\n"
		keyedHead  = "a: &x\n  w: 1\nv: &v\n  w: 5\n  <<: *x\n"
		nilHead    = "a: &x\n  w: 1\nv: &v\n  z: 3\nc:\n"
		holderHead = "a: &x\n  w: 1\nv: &v\n  <<: *x\n  z: 3\nb: &x\n  w: 9\nc:\n"
		nestedHead = "a: &x\n  w: 1\nv: &v\n  k:\n  - m:\n      <<: *x\n      z: 3\nb: &x\n  w: 9\nc:\n"
	)

	tcs := map[string]struct {
		value any
		want  string
		err   string
		// Reports whether the value does not read back into its own type.
		textOnly bool
	}{
		"two pointers": {
			value: mergeDoc[two]{A: p, B: q, C: two{V: p, U: q}},
			want:  head + "  <<: *x\n  q: 5\n",
		},
		// The field s of c replaces the field that anchors the pointer of the
		// unnamed inline anchor.
		"unnamed inline anchor in an inline field that loses another anchor": {
			value: anchoredDoc[quotaAnchor, replacedAnchor]{
				A: quotaAnchor{V: q},
				B: replacedAnchor{S: 9, I: anchorAfterAlias{V: q, S: p, U: p}},
			},
			err: `inline value holds the anchor "anchor" on its mapping`,
		},
		"one pointer in two fields": {
			value: mergeDoc[same]{A: p, B: q, C: same{V: p, U: p}},
			want:  head + "  <<: *x\n  w: 1\n",
		},
		"one pointer in three fields": {
			value: mergeDoc[three]{A: p, B: q, C: three{V: p, U: p, T: p}},
			want:  head + "  <<: *x\n  w: 1\n",
		},
		"one pointer in three fields at two depths": {
			value: mergeDoc[sameNested]{A: p, B: q, C: sameNested{V: p, N: same{V: p, U: p}}},
			want:  head + "  <<: *x\n  w: 1\n",
		},
		"one pointer in two fields beside a nil alias field": {
			value: mergeDoc[sameBesideAlias]{A: p, B: q, C: sameBesideAlias{V: p, U: p}},
			want:  head + "  w: 1\n",
		},
		"one pointer in two fields beside an alias field": {
			value: mergeDoc[sameBesideAlias]{A: p, B: q, C: sameBesideAlias{V: p, U: p, T: q}},
			want:  head + "  w: 1\n  <<: *y\n",
		},
		// The alias of the second anchor reads u back, but the marshaler
		// might need the merge key.
		"equal pointers beside a marshaler": {
			value: mergeReuse[*mergeFields, sameBesideMarshaler]{
				A: first,
				V: second,
				B: p,
				C: sameBesideMarshaler{V: p, U: first},
			},
			want: "a: &x\n  w: 1\nv: &v\n  w: 9\nb: &x\n  w: 1\nc:\n  w: 1\n  r: 3\n",
		},
		// The second anchor x takes the name, so the text of v in full loses
		// the pointer of its alias field.
		"pointer with an alias field beside a marshaler": {
			value: mergeReuse[*mergeHolder, holderBesideMarshaler]{
				A: first,
				V: holder,
				B: second,
				C: holderBesideMarshaler{V: holder},
			},
			want: holderHead + "  <<: *v\n  r: 3\n",
		},
		"pointer with an alias field in an inline struct": {
			value: mergeReuse[*mergeHolder, nestedHolder]{
				A: first,
				V: holder,
				B: second,
				C: inlineHolder,
			},
			want: holderHead + "  <<: *v\n  r: 3\n",
		},
		// A decode gives the alias to the nil field too. The text of v in full
		// does not set that field, but it loses the pointer of the alias field
		// in v.
		"pointer with an alias field beside a nil alias field": {
			value: mergeReuse[*mergeHolder, holderBesideAlias]{
				A: first,
				V: holder,
				B: second,
				C: holderBesideAlias{V: holder},
			},
			want:     holderHead + "  <<: *v\n",
			textOnly: true,
		},
		"pointer with an alias field beside an alias field": {
			value: mergeDoc[holderBesideAlias]{
				A: p,
				B: q,
				C: holderBesideAlias{V: &mergeHolder{W: p, Z: 3}, T: p},
			},
			want: head + "  <<: *x\n  z: 3\n",
		},
		// The second anchor x takes the name, so the text of v in full loses
		// the pointer of the alias field below its key k.
		"pointer with a reused name below a key beside a marshaler": {
			value: mergeReuse[*mergeNested, nestedBesideMarshaler]{
				A: first,
				V: nested,
				B: second,
				C: nestedBesideMarshaler{V: nested},
			},
			want: nestedHead + "  <<: *v\n  r: 3\n",
		},
		// The anchor x still holds the pointer below the key k, so v reads
		// back in full.
		"pointer with an alias field below a key beside a marshaler": {
			value: mergeReuse[*mergeNested, nestedBesideMerge]{
				A: first,
				V: nested,
				C: nestedBesideMerge{V: nested},
			},
			want: "a: &x\n  w: 1\nv: &v\n  k:\n  - m:\n      <<: *x\n      z: 3\n" +
				"c:\n  k:\n  - m:\n      <<: *x\n      z: 3\n  <<: {q: 5}\n  r: 1\n",
		},
		// A decode reads the alias field, and the pointer inside it, only
		// from the merge key.
		"pointer in an alias field beside a marshaler": {
			value: mergeDoc[singleAlias]{A: p, B: q, C: singleAlias{T: &single{V: p}}},
			want:  head + "  <<: *x\n  r: 3\n",
		},
		"pointer in an alias field without a pointer beside a marshaler": {
			value: mergeDoc[singleValueAlias]{A: p, B: q, C: singleValueAlias{T: single{V: p}}},
			want:  head + "  <<: *x\n  r: 3\n",
		},
		"one pointer twice in an alias field": {
			value: mergeDoc[sameInAlias]{A: p, B: q, C: sameInAlias{T: &same{V: p, U: p}}},
			want:  head + "  <<: *x\n",
		},
		"two pointers in an alias field": {
			value: mergeDoc[twoInAlias]{A: p, B: q, C: twoInAlias{T: &two{V: p, U: q}}},
			err:   twoError,
		},
		// The text of v in full cannot merge the first anchor x.
		"pointer with a pointer in an alias field beside a marshaler": {
			value: func() any {
				v := &aliasHolder{T: &single{V: first}}

				return mergeReuse[*aliasHolder, aliasHolderBesideMarshaler]{
					A: first,
					V: v,
					B: second,
					C: aliasHolderBesideMarshaler{V: v},
				}
			}(),
			want: "a: &x\n  w: 1\nv: &v\n  <<: *x\nb: &x\n  w: 9\nc:\n  <<: *v\n  r: 3\n",
		},
		// No anchor holds the pointer of the alias field, so the field does
		// not take the merge key, and a decode does not read it back.
		"pointer with an alias field beside an alias field without an anchor": {
			value: mergeReuse[*mergeHolder, holderBesideQuota]{
				A: first,
				V: holder,
				B: second,
				C: holderBesideQuota{V: holder, T: q},
			},
			want:     holderHead + "  <<: *v\n  q: 5\n",
			textOnly: true,
		},
		"pointer with a reused name beside an alias field without an anchor": {
			value: mergeReuse[*mergeNested, nestedBesideQuota]{
				A: first,
				V: nested,
				B: second,
				C: nestedBesideQuota{V: nested, T: q},
			},
			want:     nestedHead + "  <<: *v\n  q: 5\n",
			textOnly: true,
		},
		// Only the alias reads v back, so the first field leaves the merge
		// key to it.
		"pointer with a reused name after a pointer": {
			value: mergeReuse[*mergeNested, nestedAfterPointer]{
				A: first,
				V: nested,
				B: second,
				C: nestedAfterPointer{U: second, V: nested},
			},
			want: nestedHead + "  w: 9\n  <<: *v\n",
		},
		"pointer with a reused name in two fields": {
			value: mergeReuse[*mergeNested, sameNestedHolder]{
				A: first,
				V: nested,
				B: second,
				C: sameNestedHolder{V: nested, U: nested},
			},
			want: nestedHead + "  <<: *v\n",
		},
		"pointer with a reused name beside an alias field": {
			value: mergeReuse[*mergeNested, nestedBesideAlias]{
				A: first,
				V: nested,
				B: second,
				C: nestedBesideAlias{V: nested, T: second},
			},
			err: twoError,
		},
		// The anchor v holds only the entries of the pointer, but a decode of
		// a merge of its alias also sets the nil field.
		"pointer with a nil alias field": {
			value: mergeReuse[*mergeHolder, mergeInline[mergeHolder]]{
				A: first,
				V: nilHolder,
				C: mergeInline[mergeHolder]{V: nilHolder},
			},
			want: nilHead + "  z: 3\n",
		},
		"pointer with a nil alias field before a pointer": {
			value: mergeDoc[mergeAnchored[mergeHolder, mergeInlineQuota[mergeHolder]]]{
				A: p,
				B: q,
				C: mergeAnchored[mergeHolder, mergeInlineQuota[mergeHolder]]{
					V: nilHolder,
					D: mergeInlineQuota[mergeHolder]{V: nilHolder, U: q},
				},
			},
			want: head + "  v: &v\n    z: 3\n  d:\n    z: 3\n    q: 5\n",
		},
		"pointer with a nil alias field in an omitted struct": {
			value: mergeReuse[*mergeOmitted, mergeInline[mergeOmitted]]{
				A: first,
				V: omitted,
				C: mergeInline[mergeOmitted]{V: omitted},
			},
			want: nilHead + "  z: 3\n",
		},
		// The omitted struct holds the nil field, so the other pointer does not
		// encode as a merge either.
		"pointer with a nil alias field in an omitted struct before a pointer": {
			value: mergeDoc[mergeAnchored[mergeOmitted, mergeInlineQuota[mergeOmitted]]]{
				A: p,
				B: q,
				C: mergeAnchored[mergeOmitted, mergeInlineQuota[mergeOmitted]]{
					V: omitted,
					D: mergeInlineQuota[mergeOmitted]{V: omitted, U: q},
				},
			},
			want: head + "  v: &v\n    z: 3\n  d:\n    z: 3\n    q: 5\n",
		},
		"pointer with a nil alias field in an omitted struct after a pointer": {
			value: mergeDoc[mergeAnchored[mergeOmitted, mergeQuotaInline[mergeOmitted]]]{
				A: p,
				B: q,
				C: mergeAnchored[mergeOmitted, mergeQuotaInline[mergeOmitted]]{
					V: omitted,
					D: mergeQuotaInline[mergeOmitted]{V: omitted, U: q},
				},
			},
			want: head + "  v: &v\n    z: 3\n  d:\n    q: 5\n    z: 3\n",
		},
		"pointer with a zero alias field": {
			value: mergeReuse[*mergeZero, mergeInline[mergeZero]]{
				A: first,
				V: zeroField,
				C: mergeInline[mergeZero]{V: zeroField},
			},
			want: "a: &x\n  w: 1\nv: &v\n  w: 5\nc:\n  w: 5\n",
		},
		// The text of v in full leaves out the zero entry of its alias field,
		// which has the key of the other pointer.
		"pointer with a zero alias field before a pointer with its key": {
			value: mergeDoc[mergeAnchored[mergeZeroQuota, mergeInlineQuota[mergeZeroQuota]]]{
				A: p,
				B: q,
				C: mergeAnchored[mergeZeroQuota, mergeInlineQuota[mergeZeroQuota]]{
					V: zeroQuota,
					D: mergeInlineQuota[mergeZeroQuota]{V: zeroQuota, U: q},
				},
			},
			want: head + "  v: &v\n    q: 0\n    z: 3\n  d:\n    z: 3\n    q: 5\n",
		},
		// A decode reads the pointer only from a merge.
		"pointer with a nil alias field in an alias field": {
			value: mergeReuse[*mergeHolder, mergeInlineAlias[mergeHolder]]{
				A: first,
				V: nilHolder,
				C: mergeInlineAlias[mergeHolder]{T: &mergeInline[mergeHolder]{V: nilHolder}},
			},
			want:     nilHead + "  <<: *v\n",
			textOnly: true,
		},
		// The second anchor x takes the name, so the text of v in full loses
		// the pointer of the alias field below its key k.
		"pointer with a nil alias field and a reused name": {
			value: mergeReuse[*mergeNestedHolder, mergeInline[mergeNestedHolder]]{
				A: first,
				V: nestedNil,
				B: second,
				C: mergeInline[mergeNestedHolder]{V: nestedNil},
			},
			want:     nestedHead + "  <<: *v\n",
			textOnly: true,
		},
		// No anchor holds the pointer u of v, so a decode of the text in full
		// does not set the field.
		"pointer with a nil alias field beside a set one": {
			value: mergeReuse[*mergeTwo, mergeInline[mergeTwo]]{
				A: first,
				V: twoFields,
				C: mergeInline[mergeTwo]{V: twoFields},
			},
			want:     "a: &x\n  w: 1\nv: &v\n  q: 5\n  z: 3\nc:\n  <<: *v\n",
			textOnly: true,
		},
		// A decode of a merge of v reads the key w of v into the alias field.
		"pointer with the key of its alias field": {
			value: mergeReuse[*mergeKeyed[mergeFields], mergeInline[mergeKeyed[mergeFields]]]{
				A: first,
				V: keyed,
				C: mergeInline[mergeKeyed[mergeFields]]{V: keyed},
			},
			want: keyedHead + "c:\n  w: 5\n  <<: *x\n",
		},
		"pointer with the key of its alias field before a pointer": {
			value: mergeDoc[mergeAnchored[mergeKeyed[mergeFields], mergeInlineQuota[mergeKeyed[mergeFields]]]]{
				A: first,
				B: q,
				C: mergeAnchored[mergeKeyed[mergeFields], mergeInlineQuota[mergeKeyed[mergeFields]]]{
					V: keyed,
					D: mergeInlineQuota[mergeKeyed[mergeFields]]{V: keyed, U: q},
				},
			},
			want: head + "  v: &v\n    w: 5\n    <<: *x\n  d:\n    w: 5\n    <<: *x\n    q: 5\n",
		},
		"pointer with the key of its alias field beside a marshaler": {
			value: mergeReuse[*mergeKeyed[mergeFields], mergeInlinePlain[mergeKeyed[mergeFields]]]{
				A: first,
				V: keyed,
				C: mergeInlinePlain[mergeKeyed[mergeFields]]{V: keyed},
			},
			want: keyedHead + "c:\n  w: 5\n  <<: *x\n  r: 3\n",
		},
		"pointer with the omitted key of its alias field": {
			value: mergeShared[mergeOptional, mergeKeyed[mergeOptional], mergeInline[mergeKeyed[mergeOptional]]]{
				F: optional,
				V: keyedOptional,
				D: mergeInline[mergeKeyed[mergeOptional]]{V: keyedOptional},
			},
			want: "f: &f\n  r: 2\nv: &v\n  w: 5\n  <<: *f\nd:\n  w: 5\n  <<: *f\n",
		},
		"pointer with the key of an inline field in its alias field": {
			value: mergeShared[
				mergeInline[mergeFields],
				mergeKeyed[mergeInline[mergeFields]],
				mergeInline[mergeKeyed[mergeInline[mergeFields]]],
			]{
				F: inlineFields,
				V: keyedInline,
				D: mergeInline[mergeKeyed[mergeInline[mergeFields]]]{V: keyedInline},
			},
			want: "f: &f\n  w: 1\nv: &v\n  w: 5\n  <<: *f\nd:\n  w: 5\n  <<: *f\n",
		},
		"pointer with a map in its alias field": {
			value: mergeShared[map[string]int, mergeKeyed[map[string]int], mergeInline[mergeKeyed[map[string]int]]]{
				F: entries,
				V: keyedMap,
				D: mergeInline[mergeKeyed[map[string]int]]{V: keyedMap},
			},
			want: "f: &f\n  k: 1\nv: &v\n  w: 5\n  <<: *f\nd:\n  w: 5\n  <<: *f\n",
		},
		// The nil field in the alias field reads the merge key of the mapping
		// that the alias field reads, and the mapping of v has one.
		"pointer with a nil alias field in its alias field": {
			value: mergeShared[mergeHolder, mergeKeyed[mergeHolder], mergeInline[mergeKeyed[mergeHolder]]]{
				F: nilHolder,
				V: keyedNil,
				D: mergeInline[mergeKeyed[mergeHolder]]{V: keyedNil},
			},
			want: "f: &f\n  z: 3\nv: &v\n  w: 5\n  <<: *f\nd:\n  w: 5\n  <<: *f\n",
		},
		"pointer with an inline field that has the key of its alias field": {
			value: mergeShared[
				mergeFields,
				mergeInlineKeyed[mergeFields, mergeFields],
				mergeInline[mergeInlineKeyed[mergeFields, mergeFields]],
			]{
				F: first,
				V: inlineKey,
				D: mergeInline[mergeInlineKeyed[mergeFields, mergeFields]]{V: inlineKey},
			},
			want: "f: &f\n  w: 1\nv: &v\n  <<: *f\n  w: 5\nd:\n  <<: *f\n  w: 5\n",
		},
		"pointer with an inline map that has the key of its alias field": {
			value: mergeShared[
				mergeFields,
				mergeInlineKeyed[mergeFields, map[string]int],
				mergeInline[mergeInlineKeyed[mergeFields, map[string]int]],
			]{
				F: first,
				V: mapKey,
				D: mergeInline[mergeInlineKeyed[mergeFields, map[string]int]]{V: mapKey},
			},
			want: "f: &f\n  w: 1\nv: &v\n  <<: *f\n  w: 5\nd:\n  <<: *f\n  w: 5\n",
		},
		"pointer with a marshaler that writes the key of its alias field": {
			value: mergeShared[
				mergeOptional,
				mergeInlineKeyed[mergeOptional, plainText],
				mergeInline[mergeInlineKeyed[mergeOptional, plainText]],
			]{
				F: optional,
				V: textKey,
				D: mergeInline[mergeInlineKeyed[mergeOptional, plainText]]{V: textKey},
			},
			want: "f: &f\n  r: 2\nv: &v\n  <<: *f\n  r: 3\nd:\n  <<: *f\n  r: 3\n",
		},
		// The merge sets the nil field in both texts, but only the text in full
		// reads the other field back.
		"pointer with a nil alias field and the key of a set one": {
			value: mergeShared[
				mergeFields,
				mergeInlineKeyed[mergeQuota, mergeKeyed[mergeFields]],
				mergeInline[mergeInlineKeyed[mergeQuota, mergeKeyed[mergeFields]]],
			]{
				F: first,
				V: keyedNested,
				D: mergeInline[mergeInlineKeyed[mergeQuota, mergeKeyed[mergeFields]]]{V: keyedNested},
			},
			want:     "f: &f\n  w: 1\nv: &v\n  w: 5\n  <<: *f\nd:\n  w: 5\n  <<: *f\n",
			textOnly: true,
		},
		// No field of the alias field has the key w. The decode allocates each
		// inline pointer, so it does not read the type back.
		"pointer without a key of its recursive alias field": {
			value: mergeShared[mergeRecursive, mergeKeyed[mergeRecursive], mergeInline[mergeKeyed[mergeRecursive]]]{
				F: recursive,
				V: keyedRecursive,
				D: mergeInline[mergeKeyed[mergeRecursive]]{V: keyedRecursive},
			},
			want:     "f: &f\n  r: 2\nv: &v\n  w: 5\n  <<: *f\nd:\n  <<: *v\n",
			textOnly: true,
		},
		// No anchor holds the pointer of the alias field, so the text of v in
		// full loses it.
		"pointer with the key of its alias field without an anchor": {
			value: mergeReuse[*mergeKeyed[mergeFields], mergeInline[mergeKeyed[mergeFields]]]{
				A: first,
				V: lostKeyed,
				C: mergeInline[mergeKeyed[mergeFields]]{V: lostKeyed},
			},
			want:     "a: &x\n  w: 1\nv: &v\n  w: 5\nc:\n  <<: *v\n",
			textOnly: true,
		},
		// The struct in the alias field writes only a merge of x, so the text
		// of v in full does not lose an entry of it.
		"pointer with the key of a wrapped pointer": {
			value: mergeReuse[*mergeKeyed[mergeInline[mergeFields]], mergeInline[mergeKeyed[mergeInline[mergeFields]]]]{
				A: first,
				V: wrapped,
				C: mergeInline[mergeKeyed[mergeInline[mergeFields]]]{V: wrapped},
			},
			want: keyedHead + "c:\n  w: 5\n  <<: *x\n",
		},
		"pointer with the key of a pointer wrapped by value": {
			value: mergeReuse[
				*mergeKeyedValue[mergeInline[mergeFields]],
				mergeInline[mergeKeyedValue[mergeInline[mergeFields]]],
			]{
				A: first,
				V: wrappedValue,
				C: mergeInline[mergeKeyedValue[mergeInline[mergeFields]]]{V: wrappedValue},
			},
			want: keyedHead + "c:\n  w: 5\n  <<: *x\n",
		},
		// The decode allocates the nil pointer and the nil map.
		"pointer with the key of a pointer wrapped beside nil fields": {
			value: mergeReuse[*mergeKeyed[mergeWrapped], mergeInline[mergeKeyed[mergeWrapped]]]{
				A: first,
				V: wrappedNil,
				C: mergeInline[mergeKeyed[mergeWrapped]]{V: wrappedNil},
			},
			want:     keyedHead + "c:\n  w: 5\n  <<: *x\n",
			textOnly: true,
		},
		// The text of v in full loses the entry beside the wrapped pointer.
		"pointer with the key of a pointer wrapped beside a map": {
			value: mergeReuse[*mergeKeyed[mergeWrapped], mergeInline[mergeKeyed[mergeWrapped]]]{
				A: first,
				V: wrappedMap,
				C: mergeInline[mergeKeyed[mergeWrapped]]{V: wrappedMap},
			},
			want:     keyedHead + "  k: 2\nc:\n  <<: *v\n",
			textOnly: true,
		},
		"pointer with the key of a pointer wrapped beside a key": {
			value: mergeReuse[*mergeKeyed[mergeSingleKey], mergeInline[mergeKeyed[mergeSingleKey]]]{
				A: first,
				V: wrappedKey,
				C: mergeInline[mergeKeyed[mergeSingleKey]]{V: wrappedKey},
			},
			want:     keyedHead + "  s: 2\nc:\n  <<: *v\n",
			textOnly: true,
		},
		"pointer with the key of a pointer wrapped beside a marshaler": {
			value: mergeReuse[
				*mergeKeyed[mergeInlinePlain[mergeFields]],
				mergeInline[mergeKeyed[mergeInlinePlain[mergeFields]]],
			]{
				A: first,
				V: wrappedText,
				C: mergeInline[mergeKeyed[mergeInlinePlain[mergeFields]]]{V: wrappedText},
			},
			want:     keyedHead + "  r: 3\nc:\n  <<: *v\n",
			textOnly: true,
		},
		// No anchor holds the value of the other alias field, so the field
		// reads the key q only from a merge of v.
		"pointer with the key of its alias field before an alias field": {
			value: mergeReuse[*mergeKeyedQuota, mergeInlineBefore[mergeKeyedQuota, *mergeQuota]]{
				A: first,
				V: keyedQuota,
				C: mergeInlineBefore[mergeKeyedQuota, *mergeQuota]{V: keyedQuota, U: &mergeQuota{Q: 7}},
			},
			want: quotaHead + "  <<: *v\n  q: 7\n",
		},
		"pointer with the key of its alias field after an alias field": {
			value: mergeReuse[*mergeKeyedQuota, mergeInlineAfter[mergeKeyedQuota, *mergeQuota]]{
				A: first,
				V: keyedQuota,
				C: mergeInlineAfter[mergeKeyedQuota, *mergeQuota]{V: keyedQuota, U: &mergeQuota{Q: 7}},
			},
			want: quotaHead + "  q: 7\n  <<: *v\n",
		},
		"pointer with the key of its alias field beside an alias struct": {
			value: mergeReuse[*mergeKeyedQuota, mergeInlineBefore[mergeKeyedQuota, mergeQuota]]{
				A: first,
				V: keyedQuota,
				C: mergeInlineBefore[mergeKeyedQuota, mergeQuota]{V: keyedQuota, U: mergeQuota{Q: 7}},
			},
			want: quotaHead + "  <<: *v\n  q: 7\n",
		},
		"pointer with the key of its alias field beside a nested alias field": {
			value: mergeReuse[*mergeKeyedQuota, mergeInlineNested[mergeKeyedQuota, mergeQuotaAlias]]{
				A: first,
				V: keyedQuota,
				C: mergeInlineNested[mergeKeyedQuota, mergeQuotaAlias]{
					V: keyedQuota,
					N: mergeQuotaAlias{U: &mergeQuota{Q: 7}},
				},
			},
			want: quotaHead + "  <<: *v\n  q: 7\n",
		},
		// The other alias field is nil, so it does not need a merge of v. That
		// merge gives the alias field inside v the key w of v. The decode sets
		// the nil pointer.
		"pointer with the key of its alias field beside a nil alias field": {
			value: mergeReuse[*mergeKeyed[mergeFields], mergeInlineBefore[mergeKeyed[mergeFields], *mergeFields]]{
				A: first,
				V: keyed,
				C: mergeInlineBefore[mergeKeyed[mergeFields], *mergeFields]{V: keyed},
			},
			want:     keyedHead + "c:\n  w: 5\n  <<: *x\n",
			textOnly: true,
		},
		// The map is empty but not nil, so it is not a zero value. The decode
		// fills it from the merge.
		"pointer with the key of its alias field beside an omitted alias field": {
			value: mergeReuse[*mergeKeyed[mergeFields], mergeInlineOmitempty[mergeKeyed[mergeFields]]]{
				A: first,
				V: keyed,
				C: mergeInlineOmitempty[mergeKeyed[mergeFields]]{V: keyed, U: map[string]int{}},
			},
			want:     keyedHead + "c:\n  w: 5\n  <<: *x\n",
			textOnly: true,
		},
		// The field beside the pointer does not read a key of v, so the merge
		// does not help it.
		"pointer with the key of its alias field beside an unrelated alias field": {
			value: mergeReuse[*mergeKeyed[mergeFields], mergeInlineBefore[mergeKeyed[mergeFields], *mergeQuota]]{
				A: first,
				V: keyed,
				C: mergeInlineBefore[mergeKeyed[mergeFields], *mergeQuota]{V: keyed, U: &mergeQuota{Q: 7}},
			},
			want:     keyedHead + "c:\n  w: 5\n  <<: *x\n  q: 7\n",
			textOnly: true,
		},
		// The wrapped alias field reads the merge key of the mapping that the
		// merge names. The mapping of v has one, and the mapping of x does not.
		// So the field in c reads its pointer back, and the field in v does not.
		"pointer with the key of a wrapped alias field": {
			value: mergeReuse[*mergeKeyed[mergeAlias], mergeInline[mergeKeyed[mergeAlias]]]{
				A: first,
				V: wrappedAlias,
				C: mergeInline[mergeKeyed[mergeAlias]]{V: wrappedAlias},
			},
			want:     keyedHead + "c:\n  <<: *v\n",
			textOnly: true,
		},
		// The unmarshaler of the alias field reads the key z of v.
		"pointer with a key that its alias field reads by an unmarshaler": {
			value: mergeShared[mergeReader, mergeReaderKeyed, mergeInline[mergeReaderKeyed]]{
				F: reader,
				V: readerKeyed,
				D: mergeInline[mergeReaderKeyed]{V: readerKeyed},
			},
			want: "f: &f\n  w: 1\nv: &v\n  z: 5\n  <<: *f\nd:\n  z: 5\n  <<: *f\n",
		},
		// The second anchor x takes the name, so the text of v in full loses
		// the pointer of its alias field.
		"pointer with the key of its alias field and a reused name": {
			value: mergeReuse[*mergeKeyed[mergeFields], mergeInline[mergeKeyed[mergeFields]]]{
				A: first,
				V: keyed,
				B: second,
				C: mergeInline[mergeKeyed[mergeFields]]{V: keyed},
			},
			want:     keyedHead + "b: &x\n  w: 9\nc:\n  <<: *v\n",
			textOnly: true,
		},
		// A decode gives an inline map every key of the mapping, also z.
		"pointer with an inline map": {
			value: mergeReuse[*mergeMap, mergeInline[mergeMap]]{
				A: first,
				V: inlineMap,
				C: mergeInline[mergeMap]{V: inlineMap},
			},
			want: "a: &x\n  w: 1\nv: &v\n  m: 1\n  z: 3\nc:\n  <<: *v\n",
		},
		// The marshaler writes the YAML of its struct, so the nil field of the
		// struct does not count.
		"pointer with a nil alias field in a marshaler": {
			value: mergeReuse[*mergeMarshaler, mergeInline[mergeMarshaler]]{
				A: first,
				V: marshaler,
				C: mergeInline[mergeMarshaler]{V: marshaler},
			},
			want:     "a: &x\n  w: 1\nv: &v\n  k: 1\n  z: 3\nc:\n  <<: *v\n",
			textOnly: true,
		},
		// The search for the nil field ends at the pointer that leads back to
		// the struct. A decode does not read that pointer back.
		"pointer with a nil alias field that leads back to itself": {
			value: mergeReuse[*mergeCycle, mergeInline[mergeCycle]]{
				A: first,
				V: cycle,
				C: mergeInline[mergeCycle]{V: cycle},
			},
			want:     nilHead + "  z: 3\n",
			textOnly: true,
		},
		// The text of v in full takes the merge key for x, but both fields read
		// back from one merge of v.
		"pointer with an alias field before an alias field with it": {
			value: mergeReuse[*mergeHolder, mergeInlineBefore[mergeHolder, *mergeHolder]]{
				A: first,
				V: holder,
				C: mergeInlineBefore[mergeHolder, *mergeHolder]{V: holder, U: holder},
			},
			want: sharedHead + "  <<: *v\n",
		},
		"pointer with an alias field after an alias field with it": {
			value: mergeReuse[*mergeHolder, mergeInlineAfter[mergeHolder, *mergeHolder]]{
				A: first,
				V: holder,
				C: mergeInlineAfter[mergeHolder, *mergeHolder]{U: holder, V: holder},
			},
			want: sharedHead + "  <<: *v\n",
		},
		"pointer with an alias field before a nested alias field with it": {
			value: mergeReuse[*mergeHolder, mergeInlineNested[mergeHolder, sharedAlias]]{
				A: first,
				V: holder,
				C: mergeInlineNested[mergeHolder, sharedAlias]{V: holder, N: sharedAlias{T: holder}},
			},
			want: sharedHead + "  <<: *v\n",
		},
		"nested pointer with an alias field before an alias field with it": {
			value: mergeReuse[*mergeHolder, nestedShared]{
				A: first,
				V: holder,
				C: nestedShared{N: mergeInline[mergeHolder]{V: holder}, T: holder},
			},
			want: sharedHead + "  <<: *v\n",
		},
		"pointer with an alias field before an alias field that wraps it": {
			value: mergeReuse[*mergeHolder, mergeInlineBefore[mergeHolder, *mergeInline[mergeHolder]]]{
				A: first,
				V: holder,
				C: mergeInlineBefore[mergeHolder, *mergeInline[mergeHolder]]{
					V: holder,
					U: &mergeInline[mergeHolder]{V: holder},
				},
			},
			want: sharedHead + "  <<: *v\n",
		},
		// The other field merges the pointer inside v and not v itself.
		"pointer with an alias field before an alias field with its pointer": {
			value: mergeReuse[*mergeHolder, holderBesideAlias]{
				A: first,
				V: holder,
				C: holderBesideAlias{V: holder, T: first},
			},
			want: sharedHead + "  <<: *x\n  z: 3\n",
		},
		// A merge of v gives the alias field inside v the key w of v, so no text
		// reads both fields back.
		"pointer with the key of its alias field before an alias field with it": {
			value: mergeReuse[
				*mergeKeyed[mergeFields],
				mergeInlineBefore[mergeKeyed[mergeFields], *mergeKeyed[mergeFields]],
			]{
				A: first,
				V: keyed,
				C: mergeInlineBefore[mergeKeyed[mergeFields], *mergeKeyed[mergeFields]]{V: keyed, U: keyed},
			},
			err: twoError,
		},
		"pointer with the key of its zero alias field before an alias field with it": {
			value: mergeReuse[*mergeZeroKeyed, mergeInlineBefore[mergeZeroKeyed, *mergeZeroKeyed]]{
				A: first,
				V: zeroKeyed,
				C: mergeInlineBefore[mergeZeroKeyed, *mergeZeroKeyed]{V: zeroKeyed, U: zeroKeyed},
			},
			err: twoError,
		},
		// The anchor of b takes the name v after the merge of v.
		"pointer with an alias field and a reused name after an alias field with it": {
			value: mergeReuse[*mergeHolder, sharedReuse]{
				A: first,
				V: holder,
				C: sharedReuse{T: holder, B: &mergeFields{W: 2}, V: holder},
			},
			want: sharedHead + "  <<: *v\n  b: &v\n    w: 2\n",
		},
		"pointer with an alias field and a reused name before an alias field that wraps it": {
			value: mergeReuse[*mergeHolder, wrappedReuse]{
				A: first,
				V: holder,
				C: wrappedReuse{V: holder, B: &mergeFields{W: 2}, T: mergeInline[mergeHolder]{V: holder}},
			},
			want: sharedHead + "  <<: *v\n  b: &v\n    w: 2\n",
		},
		// The inline anchor of b takes the name x, so the encoder forgets the
		// pointer that the merge holds and writes it in full.
		"pointer with a forgotten anchor in an alias field after an alias field with it": {
			value: mergeDoc[forgottenAnchor]{
				A: p,
				B: q,
				C: forgottenAnchor{
					T: p,
					B: inlineAnchor{U: &mergeQuota{Q: 7}},
					N: mergeInline[mergeFields]{V: p},
				},
			},
			want: head + "  <<: *x\n  b: &x\n    q: 7\n  w: 1\n",
		},
		// The anchors of b and q take the names of both pointers, so the last
		// field writes each in full. A decode sets the alias field inside the
		// pointer from the merge of v.
		"pointer with the key of its alias field and two reused names after an alias field with it": {
			value: mergeReuse[*mergeKeyed[mergeFields], keyedReuse]{
				A: first,
				V: keyed,
				C: keyedReuse{T: keyed, B: &mergeFields{W: 8}, X: &mergeFields{W: 9}, V: keyed},
			},
			want: "a: &x\n  w: 1\nv: &v\n  w: 5\n  <<: *x\n" +
				"c:\n  <<: *v\n  b: &v\n    w: 8\n  q: &x\n    w: 9\n  w: 5\n",
			textOnly: true,
		},
		// The text of the pointer in full leaves the merge key to the alias field.
		"pointer before an alias field with it": {
			value: mergeReuse[*mergeHolder, mergeInlineBefore[mergeFields, *mergeFields]]{
				A: first,
				V: holder,
				C: mergeInlineBefore[mergeFields, *mergeFields]{V: first, U: first},
			},
			want: sharedHead + "  w: 1\n  <<: *x\n",
		},
		"pointer with a chain of alias fields before an alias field with it": {
			value: mergeChainDoc[mergeHolder]{
				A: first,
				V: holder,
				U: chain,
				C: mergeInlineBefore[mergeChain[mergeHolder], *mergeChain[mergeHolder]]{V: chain, U: chain},
			},
			want: "a: &x\n  w: 1\nv: &v\n  <<: *x\n  z: 3\nu: &u\n  <<: *v\n  s: 5\nc:\n  <<: *u\n",
		},
		// A merge of u gives the innermost alias field the key w of v.
		"pointer with a repeated key in a chain of alias fields before an alias field with it": {
			value: mergeChainDoc[mergeKeyed[mergeFields]]{
				A: first,
				V: keyed,
				U: chainKeyed,
				C: mergeInlineBefore[mergeChain[mergeKeyed[mergeFields]], *mergeChain[mergeKeyed[mergeFields]]]{
					V: chainKeyed,
					U: chainKeyed,
				},
			},
			err: twoError,
		},
		// A merge of u gives the nil innermost alias field the merge of v.
		"pointer with a nil field in a chain of alias fields before an alias field with it": {
			value: mergeChainDoc[mergeHolder]{
				A: first,
				V: nilHolder,
				U: chainNil,
				C: mergeInlineBefore[mergeChain[mergeHolder], *mergeChain[mergeHolder]]{V: chainNil, U: chainNil},
			},
			err: twoError,
		},
		// The merge of t leads through the merge of u, so it gives the innermost
		// alias field the key s of u.
		"pointer with a pointer to a chain of alias fields before an alias field with it": {
			value: outerDoc{
				A: first,
				V: inner,
				U: outer.V,
				T: outer,
				C: mergeInlineBefore[outerPointer, *outerPointer]{V: outer, U: outer},
			},
			err: twoError,
		},
		// A decode does not read the struct in the interface back.
		"pointer with an alias field in an interface before an alias field with it": {
			value: mergeReuse[*mergeBoxed, mergeInlineBefore[mergeBoxed, *mergeBoxed]]{
				A: first,
				V: boxed,
				C: mergeInlineBefore[mergeBoxed, *mergeBoxed]{V: boxed, U: boxed},
			},
			err: twoError,
		},
		"pointer with a cycle of alias fields before an alias field with it": {
			value: mergeReuse[*mergeAliasCycle, mergeInlineBefore[mergeAliasCycle, *mergeAliasCycle]]{
				A: first,
				V: aliasCycle,
				C: mergeInlineBefore[mergeAliasCycle, *mergeAliasCycle]{V: aliasCycle, U: aliasCycle},
			},
			err: twoError,
		},
		"pointer with a repeated name in an alias field beside an alias field": {
			value: mergeReuse[*mergeQuota, inlineBesideAlias]{
				A: first,
				V: q,
				B: p,
				C: inlineBesideAlias{N: mergeInline[mergeFields]{V: first}, U: q},
			},
			err: twoError,
		},
		"named alias field after a pointer": {
			value: mergeDoc[aliasName]{A: p, B: q, C: aliasName{U: q, V: p}},
			want:  head + "  <<: *y\n  w: 1\n",
		},
		"wrong alias name after a pointer": {
			value: mergeDoc[wrongName]{A: p, B: q, C: wrongName{U: q, V: p}},
			err:   `expected alias name is "wrong" but got "x"`,
		},
		"nil pointer before a pointer": {
			value:    mergeDoc[two]{A: p, B: q, C: two{U: q}},
			want:     head + "  <<: *y\n",
			textOnly: true,
		},
		"pointer in an interface": {
			value:    mergeDoc[iface]{A: p, B: q, C: iface{V: p, U: q}},
			want:     head + "  <<: *x\n  q: 5\n",
			textOnly: true,
		},
		// A decode reads the field with the alias option only from the merge
		// key, so the other field leaves the key to it.
		"alias field before a pointer": {
			value: mergeDoc[aliasFirst]{A: p, B: q, C: aliasFirst{V: p, U: q}},
			want:  head + "  <<: *x\n  q: 5\n",
		},
		"alias field after a pointer": {
			value: mergeDoc[aliasLast]{A: p, B: q, C: aliasLast{U: q, V: p}},
			want:  head + "  q: 5\n  <<: *x\n",
		},
		"alias field with omitempty": {
			value: mergeDoc[aliasOmitempty]{A: p, B: q, C: aliasOmitempty{U: q, V: p}},
			want:  head + "  q: 5\n  <<: *x\n",
		},
		// A decode gives the alias of a merge key to the nil field too.
		"nil alias field": {
			value: mergeDoc[aliasLast]{A: p, B: q, C: aliasLast{U: q}},
			want:  head + "  q: 5\n",
		},
		"omitted alias field": {
			value: mergeDoc[aliasOmitempty]{A: p, B: q, C: aliasOmitempty{U: q}},
			want:  head + "  q: 5\n",
		},
		"pointer in an inline struct before a pointer": {
			value: mergeDoc[nestedFirst]{A: p, B: q, C: nestedFirst{N: single{V: p}, U: q}},
			want:  head + "  <<: *x\n  q: 5\n",
		},
		"pointer in an inline struct after a pointer": {
			value: mergeDoc[nestedLast]{A: p, B: q, C: nestedLast{U: q, N: single{V: p}}},
			want:  head + "  <<: *y\n  w: 1\n",
		},
		"alias field in an inline struct": {
			value: mergeDoc[nestedAlias]{A: p, B: q, C: nestedAlias{U: q, N: &alias{V: p}}},
			want:  head + "  q: 5\n  <<: *x\n",
		},
		"alias field beside an inline struct": {
			value: mergeDoc[besideAlias]{A: p, B: q, C: beside},
			want:  head + "  q: 5\n  s: 3\n  <<: *x\n",
		},
		// The decode allocates the omitted pointer.
		"alias field in an omitted struct": {
			value:    mergeDoc[omittedAlias]{A: p, B: q, C: omittedAlias{U: q}},
			want:     head + "  <<: *y\n",
			textOnly: true,
		},
		"two alias fields": {
			value: mergeDoc[twoAliases]{A: p, B: q, C: twoAliases{V: p, U: q}},
			err:   twoError,
		},
		// Each alias field reads the one merge key. The anchor of b takes the
		// name x between the two fields.
		"one pointer in two alias fields": {
			value: mergeDoc[sameAlias]{A: p, B: q, C: sameAlias{V: p, B: &mergeFields{W: 2}, U: p}},
			want:  head + "  <<: *x\n  b: &x\n    w: 2\n",
		},
		"one anchor name in two alias fields": {
			value: func() any {
				r := &mergeFields{W: 2}

				return mergeDoc[sameAlias]{A: p, B: q, C: sameAlias{V: p, B: r, U: r}}
			}(),
			err: twoError,
		},
		"one pointer in an alias field of an inline struct": {
			value: mergeDoc[nestedSameAlias]{A: p, B: q, C: nestedSameAlias{V: p, N: alias{V: p}}},
			want:  head + "  <<: *x\n",
		},
		"pointer after a marshaler with a merge key": {
			value: mergeDoc[marshalerFirst]{A: p, B: q, C: marshalerFirst{V: p}},
			want:  head + "  <<: {q: 5}\n  r: 1\n  w: 1\n",
		},
		"pointer before a marshaler with a merge key": {
			value: mergeDoc[marshalerLast]{A: p, B: q, C: marshalerLast{V: p}},
			want:  head + "  w: 1\n  <<: {q: 5}\n  r: 1\n",
		},
		"pointers from two marshalers": {
			value: mergeDoc[marshalerPointers]{
				A: p,
				B: q,
				C: marshalerPointers{M: ptrMarshaler{p: p}, N: ptrMarshaler{p: q}},
			},
			want:     head + "  w: 1\n  q: 5\n",
			textOnly: true,
		},
		"alias field before a marshaler with a merge key": {
			value: mergeDoc[marshalerAlias]{A: p, B: q, C: marshalerAlias{V: p}},
			err:   twoError,
		},
		// The quoted key is a string, but a decode reads it and the merge
		// key of the pointer in full as one key.
		"merge key beside a quoted key": {
			value: quotes,
			err:   `inline fields put two different entries for the key "<<" into one mapping`,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := yaml.Marshal(tc.value)
			if tc.err != "" {
				require.EqualError(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))

			if tc.textOnly {
				return
			}

			back := reflect.New(reflect.TypeOf(tc.value))
			require.NoError(t, niceyaml.NewSourceFromBytes(got).DecodeInto(t.Context(), back.Interface()))
			assert.Equal(t, tc.value, back.Elem().Interface())
		})
	}
}

// yamlText is a marshaler that returns its text.
type yamlText string

func (y yamlText) MarshalYAML() ([]byte, error) {
	return []byte(y), nil
}

// taggedText is a marshaler that returns its text under the tag !t.
type taggedText string

func (y taggedText) MarshalYAML() ([]byte, error) {
	return []byte("!t\n" + string(y)), nil
}

type repeatInt struct {
	W int `yaml:"w"`
}

type repeatInt64 struct {
	W int64 `yaml:"w"`
	Z int   `yaml:"z"`
}

type repeatString struct {
	W string `yaml:"w"`
}

type repeatNumber struct {
	One string `yaml:"1"`
}

type repeatAnchor struct {
	K *repeatInt `yaml:"k,anchor=x"`
}

type repeatAlias struct {
	K struct {
		A *repeatInt `yaml:"a"`
	} `yaml:"k"`
}

type repeatRebind struct {
	A repeatAlias `yaml:",inline"`
	B *repeatInt  `yaml:"b,anchor=x"`
}

type repeatOption struct {
	K struct {
		A *repeatInt `yaml:"a,anchor=x"`
	} `yaml:"k"`
}

// repeatField holds one value under the key "k".
type repeatField struct {
	K any `yaml:"k"`
}

type repeatFlow[T any] struct {
	K T `yaml:"k,flow"`
}

type repeatNested struct {
	F repeatInt `yaml:",inline"`
}

// repeatQuoted has a key that the encoder quotes beside an inline map.
type repeatQuoted struct {
	Type string            `yaml:"@type"`
	M    map[string]string `yaml:",inline"`
}

// repeatFlowName has the text of a flow mapping as a key.
type repeatFlowName struct {
	Own int               `yaml:"{w: 1}"`
	M   map[repeatInt]int `yaml:",inline"`
}

// repeatText has the keys w and 1 beside an inline marshaler.
type repeatText struct {
	W   int      `yaml:"w"`
	One int      `yaml:"1"`
	T   yamlText `yaml:",inline"`
}

// repeatCopy anchors a pointer ahead of inline fields. The marshaler of T
// makes the encoder write the pointer of U in full.
type repeatCopy[P any] struct {
	P *P `yaml:"p,anchor=x"`
	C struct {
		V repeatInt `yaml:",inline"`
		U *P        `yaml:",inline"`
		T yamlText  `yaml:",inline"`
	} `yaml:"c"`
}

// repeatPair holds two inline fields.
type repeatPair[A, B any] struct {
	V A `yaml:",inline"`
	U B `yaml:",inline"`
}

// repeatDoc anchors a pointer ahead of two inline fields.
type repeatDoc[A, B any] struct {
	P *repeatInt       `yaml:"p,anchor=x"`
	C repeatPair[A, B] `yaml:"c"`
}

// repeatLater uses a pointer after two inline fields.
type repeatLater struct {
	C repeatPair[repeatAnchor, repeatAnchor] `yaml:"c"`
	L []*repeatInt                           `yaml:"l"`
}

// TestEncoderInlineRepeatedKeys checks that the copy writes an entry that two
// inline fields share once, and that it refuses two different entries of one
// key. Go-yaml's encoder writes both entries, and a decode refuses the second.
func TestEncoderInlineRepeatedKeys(t *testing.T) {
	t.Parallel()

	differs := func(key string) string {
		return "inline fields put two different entries for the key \"" + key + "\" into one mapping"
	}

	p, q, r := &repeatInt{W: 1}, &repeatInt{W: 1}, &repeatInt{W: 2}
	shared := &repeatAnchor{K: p}

	var first, second repeatAlias

	first.K.A, second.K.A = p, r

	var anchorOption repeatOption

	anchorOption.K.A = p

	copied := repeatCopy[repeatInt]{P: r}
	copied.C.V, copied.C.U, copied.C.T = *p, r, "z: 1"

	nested := repeatCopy[repeatNested]{P: &repeatNested{F: *r}}
	nested.C.V, nested.C.U, nested.C.T = *p, nested.P, "z: 1"

	tcs := map[string]struct {
		value any
		opts  []yaml.EncodeOption
		want  string
		err   string
		// Reports whether the value does not read back into its own type.
		textOnly bool
	}{
		"equal pointers": {
			value: repeatPair[*repeatInt, *repeatInt]{V: p, U: q},
			want:  "w: 1\n",
		},
		"one pointer": {
			value: repeatPair[*repeatInt, *repeatInt]{V: p, U: p},
			want:  "w: 1\n",
		},
		"different structs": {
			value: repeatPair[repeatInt, repeatInt]{V: *p, U: *r},
			err:   differs("w"),
		},
		"equal values of two types": {
			value: repeatPair[repeatInt, repeatInt64]{V: *p, U: repeatInt64{W: 1, Z: 3}},
			want:  "w: 1\nz: 3\n",
		},
		"number and string": {
			value: repeatPair[repeatInt, repeatString]{V: *p, U: repeatString{W: "1"}},
			err:   differs("w"),
		},
		"integer and float": {
			value: repeatPair[repeatInt, map[string]float64]{V: *p, U: map[string]float64{"w": 1}},
			err:   differs("w"),
		},
		"different values at two depths": {
			value: repeatPair[repeatInt, repeatPair[repeatInt, repeatString]]{
				V: *p,
				U: repeatPair[repeatInt, repeatString]{V: *r, U: repeatString{W: "a"}},
			},
			err: differs("w"),
		},
		"equal values at two depths": {
			value: repeatPair[repeatPair[repeatInt, repeatInt], repeatInt64]{
				V: repeatPair[repeatInt, repeatInt]{V: *p, U: *q},
				U: repeatInt64{W: 1},
			},
			want: "w: 1\nz: 0\n",
		},
		// The second field writes an alias of the anchor in the first.
		"one anchored pointer below the key": {
			value: repeatPair[repeatAnchor, repeatAnchor]{V: repeatAnchor{K: p}, U: repeatAnchor{K: p}},
			want:  "k: &x\n  w: 1\n",
		},
		"one struct with an anchored pointer": {
			value: repeatPair[*repeatAnchor, *repeatAnchor]{V: shared, U: shared},
			want:  "k: &x\n  w: 1\n",
		},
		"anchor beside another type": {
			value: repeatPair[repeatAnchor, map[string]map[string]int]{
				V: repeatAnchor{K: p},
				U: map[string]map[string]int{"k": {"w": 1}},
			},
			want: "k: &x\n  w: 1\n",
		},
		// The text does not hold the anchor of q.
		"pointers of the entries after the mapping": {
			value: repeatLater{
				C: repeatPair[repeatAnchor, repeatAnchor]{V: repeatAnchor{K: p}, U: repeatAnchor{K: q}},
				L: []*repeatInt{p, q},
			},
			want: "c:\n  k: &x\n    w: 1\nl:\n- *x\n- w: 1\n",
		},
		// The entry that the mapping leaves out does not use the pointer a
		// second time.
		"one pointer with smart anchors": {
			value:    repeatPair[map[string]any, map[string]any]{V: map[string]any{"k": p}, U: map[string]any{"k": p}},
			opts:     []yaml.EncodeOption{yaml.WithSmartAnchor()},
			want:     "k:\n  w: 1\n",
			textOnly: true,
		},
		// The text does not hold the first use of q.
		"pointer after its entry with smart anchors": {
			value: repeatPair[map[string]any, map[string]any]{
				V: map[string]any{"k": map[string]any{"a": *q}},
				U: map[string]any{"k": map[string]*repeatInt{"a": q}, "z": q},
			},
			opts:     []yaml.EncodeOption{yaml.WithSmartAnchor()},
			want:     "k:\n  a:\n    w: 1\nz:\n  w: 1\n",
			textOnly: true,
		},
		// Both entries have the text "k: {a: *x}", but b holds another anchor
		// x between them.
		"alias of a reused name": {
			value: repeatDoc[repeatRebind, repeatAlias]{
				P: p,
				C: repeatPair[repeatRebind, repeatAlias]{
					V: repeatRebind{A: first, B: r},
					U: second,
				},
			},
			err: differs("k"),
		},
		"map after a struct": {
			value:    repeatPair[repeatInt, map[string]int]{V: *p, U: map[string]int{"a": 2, "w": 1}},
			want:     "w: 1\na: 2\n",
			textOnly: true,
		},
		"different value in a map": {
			value: repeatPair[repeatInt, map[string]int]{V: *p, U: map[string]int{"w": 2}},
			err:   differs("w"),
		},
		"map slices": {
			value: repeatPair[yaml.MapSlice, yaml.MapSlice]{
				V: yaml.MapSlice{{Key: "a", Value: 1}, {Key: "b", Value: nil}},
				U: yaml.MapSlice{{Key: "b", Value: nil}, {Key: "c", Value: 3}},
			},
			want:     "a: 1\nb: null\nc: 3\n",
			textOnly: true,
		},
		"different value in a map slice": {
			value: repeatPair[repeatInt, yaml.MapSlice]{V: *p, U: yaml.MapSlice{{Key: "w", Value: 2}}},
			err:   differs("w"),
		},
		"quoted key": {
			value: repeatPair[repeatNumber, map[string]string]{
				V: repeatNumber{One: "a"},
				U: map[string]string{"1": "a"},
			},
			want: "\"1\": a\n",
		},
		// A decode reads both keys as one.
		"number key and string key": {
			value: repeatPair[map[int]string, map[string]string]{
				V: map[int]string{1: "a"},
				U: map[string]string{"1": "a"},
			},
			err: differs("1"),
		},
		// The keys 1 and "1" lie in one map, so the encoder writes both.
		"two keys of one map": {
			value:    repeatPair[map[any]int, repeatInt]{V: map[any]int{1: 1, "1": 2}, U: *p},
			want:     "1: 1\n\"1\": 2\nw: 1\n",
			textOnly: true,
		},
		"marshaler after a struct": {
			value:    repeatPair[repeatString, yamlText]{V: repeatString{W: "1"}, U: "'w': '1'\nr: 3"},
			want:     "w: \"1\"\nr: 3\n",
			textOnly: true,
		},
		"struct after a marshaler": {
			value:    repeatPair[yamlText, repeatInt]{V: "w: 1\nr: 3", U: *p},
			want:     "w: 1\nr: 3\n",
			textOnly: true,
		},
		"different value in a marshaler": {
			value: repeatPair[repeatInt, yamlText]{V: *p, U: "w: 2"},
			err:   differs("w"),
		},
		"anchor in a marshaler": {
			value: repeatPair[yamlText, yamlText]{V: "w: &a 1", U: "w: &a 1"},
			err:   differs("w"),
		},
		"explicit key": {
			value: repeatPair[yamlText, map[string]int]{V: "? w\n: 1", U: map[string]int{"w": 2}},
			err:   differs("w"),
		},
		"equal entry of an explicit key": {
			value:    repeatPair[map[string]int, yamlText]{V: map[string]int{"w": 1}, U: "? w\n: 1"},
			want:     "w: 1\n",
			textOnly: true,
		},
		"equal entry of a block scalar key": {
			value:    repeatPair[map[string]int, yamlText]{V: map[string]int{"w": 1}, U: "? |-\n  w\n: 1"},
			want:     "w: 1\n",
			textOnly: true,
		},
		// Without its tag or its anchor, the key can read as another value, or
		// an alias can lose its anchor.
		"tagged key": {
			value: repeatPair[yamlText, map[string]int]{V: "!!str w: 1", U: map[string]int{"w": 1}},
			err:   differs("w"),
		},
		"anchored key": {
			value: repeatPair[yamlText, map[string]int]{V: "&a w: 1", U: map[string]int{"w": 1}},
			err:   differs("w"),
		},
		"number under a string tag": {
			value: repeatPair[yamlText, map[string]int]{V: "!!str 1: 1", U: map[string]int{"1": 1}},
			err:   differs("1"),
		},
		// The tag reads the number by its text, so the mapping holds two keys.
		"hexadecimal number under a string tag": {
			value:    repeatPair[yamlText, map[string]int]{V: "!!str &a 0x1: 1", U: map[string]int{"1": 1}},
			want:     "!!str &a 0x1: 1\n\"1\": 1\n",
			textOnly: true,
		},
		"hexadecimal number under a binary tag": {
			value:    repeatPair[yamlText, yamlText]{V: "!!binary 0x10: 1", U: "16: 2"},
			want:     "!!binary 0x10: 1\n16: 2\n",
			textOnly: true,
		},
		// The tag converts the text, so the mapping holds two keys.
		"text of a hexadecimal number under a binary tag": {
			value:    repeatPair[yamlText, map[string]int]{V: "!!binary 0x10: 1", U: map[string]int{"0x10": 1}},
			want:     "!!binary 0x10: 1\n\"0x10\": 1\n",
			textOnly: true,
		},
		"text of a number under a float tag": {
			value: repeatPair[yamlText, map[string]int]{
				V: "!!float 100000000: 1",
				U: map[string]int{"100000000": 1},
			},
			want:     "!!float 100000000: 1\n\"100000000\": 1\n",
			textOnly: true,
		},
		"value of a number under a float tag": {
			value: repeatPair[yamlText, map[string]int]{V: "!!float 100000000: 1", U: map[string]int{"1e+08": 1}},
			err:   differs("1e+08"),
		},
		"text under a null tag": {
			value: repeatPair[yamlText, map[string]int]{V: "!!null x: 1", U: map[string]int{"null": 1}},
			err:   differs("null"),
		},
		"text under a null tag in a sequence key": {
			value: repeatPair[yamlText, map[[1]any]int]{V: "? [!!null x]\n: 1", U: map[[1]any]int{{nil}: 2}},
			err:   differs("[<nil>]"),
		},
		"hexadecimal number key": {
			value: repeatPair[yamlText, map[string]int]{V: "0x1: 1", U: map[string]int{"1": 1}},
			err:   differs("1"),
		},
		"null key": {
			value: repeatPair[map[any]int, map[string]int]{V: map[any]int{nil: 1}, U: map[string]int{"null": 1}},
			err:   differs("null"),
		},
		"string key and number key of a marshaler": {
			value: repeatPair[map[string]string, yamlText]{V: map[string]string{"1": "a"}, U: "1: a"},
			err:   differs("1"),
		},
		"sequence key": {
			value: repeatPair[yamlText, map[[1]string]int]{V: "? ['a']\n: 1", U: map[[1]string]int{{"a"}: 2}},
			err:   differs("[a]"),
		},
		"equal entry of a sequence key": {
			value:    repeatPair[yamlText, map[[1]string]int]{V: "? ['a']\n: 1", U: map[[1]string]int{{"a"}: 1}},
			want:     "? ['a']: 1\n",
			textOnly: true,
		},
		// The duplicate-key check of a decode reads two keys, but a decode into
		// a map gives both one name and refuses the second.
		"sequence key beside a string key with its text": {
			value:    repeatPair[yamlText, map[string]int]{V: "? [a]\n: 1", U: map[string]int{"[a]": 2}},
			want:     "? [a]: 1\n\"[a]\": 2\n",
			textOnly: true,
		},
		"empty string in a sequence key": {
			value: repeatPair[yamlText, map[[0]string]int]{
				V: "? ['']\n: 1",
				U: map[[0]string]int{{}: 2},
			},
			want:     "? ['']: 1\n? []: 2\n",
			textOnly: true,
		},
		"missing null under a string tag": {
			value: repeatPair[yamlText, map[string]int]{V: "? !!str\n: 1", U: map[string]int{"": 1}},
			err:   differs(""),
		},
		"null in a sequence key": {
			value: repeatPair[yamlText, map[[1]any]int]{V: "? [~]\n: 1", U: map[[1]any]int{{nil}: 2}},
			err:   differs("[<nil>]"),
		},
		// The encoder package quotes the item "b, c" of the second key.
		"two sequence keys": {
			value: repeatPair[yamlText, map[[2]string]int]{
				V: "? [a, b, c]\n: 1",
				U: map[[2]string]int{{"a", "b, c"}: 2},
			},
			want:     "? [a, b, c]: 1\n? [a, b, c]: 2\n",
			textOnly: true,
		},
		"mapping key": {
			value: repeatPair[yamlText, map[repeatInt]int]{V: "? {'w': 1}\n: 1", U: map[repeatInt]int{{W: 1}: 2}},
			err:   differs("{w: 1}"),
		},
		"alias key": {
			value: repeatPair[yamlText, yamlText]{V: "a: &x w\n*x : 1", U: "b: &x w\n*x : 1"},
			err:   differs("*x"),
		},
		"string key beside a merge key": {
			value: repeatPair[yamlText, map[string]int]{V: "<<: {w: 1}", U: map[string]int{"<<": 2}},
			err:   differs("<<"),
		},
		"merge key beside a string key": {
			value: repeatPair[map[string]int, yamlText]{V: map[string]int{"<<": 2}, U: "<<: {w: 1}"},
			err:   differs("<<"),
		},
		"merge of an alias beside a string key": {
			value: repeatDoc[map[string]int, *repeatInt]{
				P: p,
				C: repeatPair[map[string]int, *repeatInt]{V: map[string]int{"<<": 2}, U: p},
			},
			err: differs("<<"),
		},
		"string key beside a merge of an alias": {
			value: repeatDoc[*repeatInt, map[string]int]{
				P: p,
				C: repeatPair[*repeatInt, map[string]int]{V: p, U: map[string]int{"<<": 2}},
			},
			err: differs("<<"),
		},
		// The later anchor y makes the encoder write the pointer of T in full,
		// and that text holds the merge key.
		"string key beside the merge key of a pointer in full": {
			value: func() any {
				type merged struct {
					V *repeatInt `yaml:",inline,alias"`
					S int        `yaml:"s"`
				}

				type inline struct {
					M map[string]int `yaml:",inline"`
					T *merged        `yaml:",inline"`
				}

				m := &merged{V: p, S: 2}

				return struct {
					A *repeatInt `yaml:"a,anchor=x"`
					E *merged    `yaml:"e,anchor=y"`
					B *int       `yaml:"b,anchor=y"`
					C inline     `yaml:"c"`
				}{A: p, E: m, B: new(int), C: inline{M: map[string]int{"<<": 5}, T: m}}
			}(),
			err: differs("<<"),
		},
		// A decode reads the string and the mapping as two keys, so the field
		// of the struct does not replace the entry of its inline field.
		"name of a struct field with the text of a mapping key": {
			value:    repeatFlowName{Own: 1, M: map[repeatInt]int{{W: 1}: 2}},
			want:     "\"{w: 1}\": 1\n? {w: 1}: 2\n",
			textOnly: true,
		},
		"quoted name of a struct field": {
			value:    repeatQuoted{Type: "a", M: map[string]string{"@type": "b"}},
			want:     "\"@type\": a\n",
			textOnly: true,
		},
		"quoted name of a struct field in an inline field": {
			value: repeatPair[repeatInt, repeatQuoted]{
				V: *p,
				U: repeatQuoted{Type: "a", M: map[string]string{"@type": "b"}},
			},
			want:     "w: 1\n\"@type\": a\n",
			textOnly: true,
		},
		"names of struct fields with a tag and in another form": {
			value:    repeatText{W: 1, One: 2, T: "!!str w: 3\n0x1: 4\n!!str 0x1: 5"},
			want:     "w: 1\n\"1\": 2\n!!str 0x1: 5\n",
			textOnly: true,
		},
		"tagged mappings of two marshalers": {
			value: repeatPair[map[string]yamlText, map[string]taggedText]{
				V: map[string]yamlText{"k": "!t\na: 1"},
				U: map[string]taggedText{"k": "a: 1"},
			},
			want:     "k: !t\n  a: 1\n",
			textOnly: true,
		},
		"two tags": {
			value: repeatPair[repeatField, yamlText]{V: repeatField{K: yamlText("!t 1")}, U: "k: !u 1"},
			err:   differs("k"),
		},
		"two nulls under a string tag": {
			value: repeatPair[repeatField, yamlText]{V: repeatField{K: yamlText("!!str ~")}, U: "k: !!str null"},
			err:   differs("k"),
		},
		"two forms of null": {
			value:    repeatPair[repeatField, yamlText]{U: "k: ~"},
			want:     "k: null\n",
			textOnly: true,
		},
		"block scalar of a string": {
			value:    repeatPair[repeatField, yamlText]{V: repeatField{K: "a\nb\n"}, U: "k: |\n  a\n  b\n"},
			want:     "k: |\n  a\n  b\n",
			textOnly: true,
		},
		"block scalar and a number": {
			value: repeatPair[yamlText, repeatField]{V: "k: |-\n  1", U: repeatField{K: 1}},
			err:   differs("k"),
		},
		"another layout of a marshaler": {
			value: repeatPair[repeatField, yamlText]{
				V: repeatField{K: map[string]any{"a": []any{1, "b"}}},
				U: "k: {'a': [1, 'b']} # c",
			},
			want:     "k:\n  a:\n  - 1\n  - b\n",
			textOnly: true,
		},
		"longer sequence": {
			value: repeatPair[repeatField, repeatField]{V: repeatField{K: []int{1}}, U: repeatField{K: []int64{1, 2}}},
			err:   differs("k"),
		},
		"longer mapping": {
			value: repeatPair[repeatField, repeatField]{
				V: repeatField{K: map[string]int{"a": 1}},
				U: repeatField{K: map[string]int64{"a": 1, "b": 2}},
			},
			err: differs("k"),
		},
		"shorter mapping": {
			value: repeatPair[repeatField, repeatField]{
				V: repeatField{K: map[string]int{"a": 1, "b": 2}},
				U: repeatField{K: map[string]int64{"a": 1}},
			},
			err: differs("k"),
		},
		"flow option on two types": {
			value: repeatPair[repeatFlow[[]int], repeatFlow[[]int64]]{
				V: repeatFlow[[]int]{K: []int{1}},
				U: repeatFlow[[]int64]{K: []int64{1}},
			},
			want: "k: [1]\n",
		},
		// The entry that the mapping leaves out does not write its anchor.
		"anchor option on the repeated entry": {
			value: repeatPair[map[string]any, repeatOption]{
				V: map[string]any{"k": map[string]any{"a": map[string]int{"w": 1}}},
				U: anchorOption,
			},
			want:     "k:\n  a:\n    w: 1\n",
			textOnly: true,
		},
		// The pointer of u encodes in full beside the marshaler, and its entry
		// stands in for a merge, so the entry of v replaces it.
		"pointer in full after another field": {
			value:    copied,
			want:     "p: &x\n  w: 2\nc:\n  w: 1\n  z: 1\n",
			textOnly: true,
		},
		"inline field of a pointer in full": {
			value:    nested,
			want:     "p: &x\n  w: 2\nc:\n  w: 1\n  z: 1\n",
			textOnly: true,
		},
		// The pointer of v encodes in full beside the marshaler, and its entry
		// stands in for a merge, so the entry of u replaces it.
		"number key beside a string key of a pointer in full": {
			value: func() any {
				m := &map[string]int{"1": 1}

				return struct {
					M *map[string]int `yaml:"m,anchor=x"`
					C struct {
						V *map[string]int `yaml:",inline"`
						U map[int]int     `yaml:",inline"`
						T yamlText        `yaml:",inline"`
					} `yaml:"c"`
				}{M: m, C: struct {
					V *map[string]int `yaml:",inline"`
					U map[int]int     `yaml:",inline"`
					T yamlText        `yaml:",inline"`
				}{V: m, U: map[int]int{1: 1}, T: "2: 2"}}
			}(),
			want:     "m: &x\n  \"1\": 1\nc:\n  1: 1\n  2: 2\n",
			textOnly: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := yaml.MarshalWithOptions(tc.value, tc.opts...)
			if tc.err != "" {
				require.EqualError(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))

			if tc.textOnly {
				return
			}

			back := reflect.New(reflect.TypeOf(tc.value))
			require.NoError(t, niceyaml.NewSourceFromBytes(got).DecodeInto(t.Context(), back.Interface()))
			assert.Equal(t, tc.value, back.Elem().Interface())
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

// TestEncoderMarshalerColumn checks that the copy moves the outermost block
// collection of a marshaler text to the column where the encoder starts a
// collection of its own. A mapping under a tag or an anchor starts one indent
// right of its key, as a bare one does. Go-yaml's encoder keeps the column of
// the text. It does not indent a mapping under an anchor, or a mapping under a
// tag in a struct field. The copy does not move a flow collection to the
// column, because a line of it can start left of its brace.
func TestEncoderMarshalerColumn(t *testing.T) {
	t.Parallel()

	type textField struct {
		K yamlText `yaml:"k"`
	}

	tcs := map[string]struct {
		value   any
		decoded any
		want    string
		wantUp  string
		opts    []yaml.EncodeOption
		upOpts  []up.EncodeOption
	}{
		"an indented mapping": {
			value:   map[string]any{"k": yamlText("    a: 1\n    b:\n    - 1\n")},
			decoded: map[string]any{"k": map[string]any{"a": uint64(1), "b": []any{uint64(1)}}},
			want:    "k:\n  a: 1\n  b:\n  - 1\n",
			wantUp:  "k:\n      a: 1\n      b:\n      - 1\n",
		},
		"a mapping at the first column": {
			value:   map[string]any{"k": yamlText("a: 1\nb:\n- 1\n")},
			decoded: map[string]any{"k": map[string]any{"a": uint64(1), "b": []any{uint64(1)}}},
			want:    "k:\n  a: 1\n  b:\n  - 1\n",
			wantUp:  "k:\n  a: 1\n  b:\n  - 1\n",
		},
		"an indented tagged mapping in a map": {
			value:   map[string]any{"k": yamlText("!t\n    a: 1\n    b: 2\n")},
			decoded: map[string]any{"k": map[string]any{"a": uint64(1), "b": uint64(2)}},
			want:    "k: !t\n  a: 1\n  b: 2\n",
			wantUp:  "k: !t\n      a: 1\n      b: 2\n",
		},
		"an anchored mapping in a map": {
			value:   map[string]any{"k": yamlText("&x\na: 1")},
			decoded: map[string]any{"k": map[string]any{"a": uint64(1)}},
			want:    "k: &x\n  a: 1\n",
			wantUp:  "k: &x\na: 1\n",
		},
		"an anchored mapping in a map slice": {
			value:   yaml.MapSlice{{Key: "k", Value: yamlText("&x\na: 1")}},
			decoded: map[string]any{"k": map[string]any{"a": uint64(1)}},
			want:    "k: &x\n  a: 1\n",
			wantUp:  "k: &x\na: 1\n",
		},
		"an anchored mapping in a struct field": {
			value:   textField{K: yamlText("&x\na: 1")},
			decoded: map[string]any{"k": map[string]any{"a": uint64(1)}},
			want:    "k: &x\n  a: 1\n",
			wantUp:  "k: &x\na: 1\n",
		},
		"a tagged mapping in a map": {
			value:   map[string]any{"k": yamlText("!t\na: 1")},
			decoded: map[string]any{"k": map[string]any{"a": uint64(1)}},
			want:    "k: !t\n  a: 1\n",
			wantUp:  "k: !t\n  a: 1\n",
		},
		"a tagged mapping in a map slice": {
			value:   yaml.MapSlice{{Key: "k", Value: yamlText("!t\na: 1")}},
			decoded: map[string]any{"k": map[string]any{"a": uint64(1)}},
			want:    "k: !t\n  a: 1\n",
			wantUp:  "k: !t\n  a: 1\n",
		},
		"a tagged mapping in a struct field": {
			value:   textField{K: yamlText("!t\na: 1")},
			decoded: map[string]any{"k": map[string]any{"a": uint64(1)}},
			want:    "k: !t\n  a: 1\n",
			wantUp:  "k: !t\na: 1\n",
		},
		"a tagged mapping under an anchor in a map": {
			value:   map[string]any{"k": yamlText("&x !t\na: 1")},
			decoded: map[string]any{"k": map[string]any{"a": uint64(1)}},
			want:    "k: &x !t\n  a: 1\n",
			wantUp:  "k: &x !t\na: 1\n",
		},
		"a tagged mapping under an anchor in a map slice": {
			value:   yaml.MapSlice{{Key: "k", Value: yamlText("&x !t\na: 1")}},
			decoded: map[string]any{"k": map[string]any{"a": uint64(1)}},
			want:    "k: &x !t\n  a: 1\n",
			wantUp:  "k: &x !t\na: 1\n",
		},
		"a tagged mapping under an anchor in a struct field": {
			value:   textField{K: yamlText("&x !t\na: 1")},
			decoded: map[string]any{"k": map[string]any{"a": uint64(1)}},
			want:    "k: &x !t\n  a: 1\n",
			wantUp:  "k: &x !t\na: 1\n",
		},
		"an indented sequence": {
			value:   map[string]any{"k": yamlText("    - 1\n    - 2\n")},
			decoded: map[string]any{"k": []any{uint64(1), uint64(2)}},
			want:    "k:\n- 1\n- 2\n",
			wantUp:  "k:\n    - 1\n    - 2\n",
		},
		"a sequence with the IndentSequence option": {
			value:   map[string]any{"k": yamlText("- 1\n- 2\n")},
			decoded: map[string]any{"k": []any{uint64(1), uint64(2)}},
			want:    "k:\n  - 1\n  - 2\n",
			wantUp:  "k:\n- 1\n- 2\n",
			opts:    []yaml.EncodeOption{yaml.IndentSequence(true)},
			upOpts:  []up.EncodeOption{up.IndentSequence(true)},
		},
		"a flow mapping with a line left of its brace": {
			value:   map[string]any{"k": yamlText("      {a: 1,\nb: 2}")},
			decoded: map[string]any{"k": map[string]any{"a": uint64(1), "b": uint64(2)}},
			want:    "k:\n        {a: 1, b: 2}\n",
			wantUp:  "k:\n        {a: 1, b: 2}\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := yaml.MarshalWithOptions(tc.value, tc.opts...)
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))

			var back any

			require.NoError(t, niceyaml.NewSourceFromBytes(got).DecodeInto(t.Context(), &back))
			assert.Equal(t, tc.decoded, back)

			gotUp, err := up.MarshalWithOptions(tc.value, tc.upOpts...)
			require.NoError(t, err)
			assert.Equal(t, tc.wantUp, string(gotUp))
		})
	}
}

// inlineText holds an inline marshaler after another field.
type inlineText struct {
	A    int      `yaml:"a"`
	Rest yamlText `yaml:",inline"`
}

// TestEncoderInlineFlowText checks that each entry in the flow mapping of an
// inline marshaler encodes at the column of the mapping of the struct.
func TestEncoderInlineFlowText(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		text  yamlText
		root  string
		below string
	}{
		"two entries": {
			text:  "{b: 1, c: 2}",
			root:  "a: 1\nb: 1\nc: 2\n",
			below: "k:\n  a: 1\n  b: 1\n  c: 2\n",
		},
		"indented brace": {
			text:  "  {b: 1, c: 2}",
			root:  "a: 1\nb: 1\nc: 2\n",
			below: "k:\n  a: 1\n  b: 1\n  c: 2\n",
		},
		"a line of a value left of its key": {
			text:  "{b: 1, c: {\n  d: 1}}",
			root:  "a: 1\nb: 1\nc: {d: 1}\n",
			below: "k:\n  a: 1\n  b: 1\n  c: {d: 1}\n",
		},
		"tagged and anchored keys": {
			text:  "{!!str b: 1, &x c: 2}",
			root:  "a: 1\n!!str b: 1\n&x c: 2\n",
			below: "k:\n  a: 1\n  !!str b: 1\n  &x c: 2\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			value := inlineText{A: 1, Rest: tc.text}

			got, err := yaml.Marshal(value)
			require.NoError(t, err)
			assert.Equal(t, tc.root, string(got))

			got, err = yaml.Marshal(map[string]any{"k": value})
			require.NoError(t, err)
			assert.Equal(t, tc.below, string(got))

			gotUp, err := up.Marshal(value)
			require.NoError(t, err)
			assert.NotEqual(t, tc.root, string(gotUp))
		})
	}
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
