package yamlencode_test

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	yaml "go.jacobcolvin.com/niceyaml/internal/yamlencode"
)

// ring is a struct that its field can point back to. The type of the field
// sets the option of the field.
type ring[F any] struct {
	Next F `yaml:"next"`
}

// anchorRing is a struct that a field with a named anchor points back to.
type anchorRing struct {
	Next *anchorRing `yaml:"next,anchor=x"`
}

// autoAnchorRing is a struct that a field with an unnamed anchor points back
// to.
type autoAnchorRing struct {
	Next *autoAnchorRing `yaml:"next,anchor"`
}

// aliasRing is a struct that a field with the alias option points back to.
type aliasRing struct {
	Next *aliasRing `yaml:"next,alias=x"`
}

// inlineRing is a struct that an inline field points back to.
type inlineRing struct {
	Next *inlineRing `yaml:",inline"`
	A    int         `yaml:"a"`
}

// inlineAliasRing is a struct that an inline alias field points back to.
type inlineAliasRing struct {
	Next *inlineAliasRing `yaml:",inline,alias"`
	A    int              `yaml:"a"`
}

// unnamedAnchor puts an unnamed anchor on its mapping.
type unnamedAnchor struct {
	V *omitRing `yaml:",inline,anchor"`
}

// ringBeforeAnchor holds an alias of an earlier anchor and a pointer ahead of a
// field that can put an unnamed anchor on the mapping.
type ringBeforeAnchor struct {
	D struct {
		V *omitRing `yaml:",inline,alias"`
	} `yaml:"d"`
	C *ring[any] `yaml:"c"`
	U *omitRing  `yaml:",inline,anchor"`
}

// omitRing is a struct with a pointer that the encoder does not write.
type omitRing struct {
	Next *omitRing `yaml:"-"`
	A    int       `yaml:"a"`
}

// replacedRing is a struct whose field A replaces an entry of its inline map.
type replacedRing struct {
	M map[string]any `yaml:",inline"`
	A int            `yaml:"a"`
}

// pointerRing is a pointer that can point to itself.
type pointerRing *pointerRing

// selfMarshaler returns its own pointer.
type selfMarshaler struct{ _ int }

func (m *selfMarshaler) MarshalYAML() (any, error) { return m, nil }

// insideMarshaler returns a value that holds its own pointer.
type insideMarshaler struct{ _ int }

func (m *insideMarshaler) MarshalYAML(context.Context) (any, error) {
	return map[string]any{"m": m}, nil
}

// copyMarshaler returns its own value, which does not hold a pointer.
type copyMarshaler int

func (m copyMarshaler) MarshalYAML() (any, error) { return m, nil }

// countMarshaler returns the next smaller countMarshaler, down to 0. It does
// not reach 0 from a negative number.
type countMarshaler int

func (m countMarshaler) MarshalYAML() (any, error) {
	if m == 0 {
		return "end", nil
	}

	return m - 1, nil
}

// nameMarshaler is a struct with a pointer to itself that its marshaler leaves
// out.
type nameMarshaler struct {
	Next *nameMarshaler
	Name string
}

func (m *nameMarshaler) MarshalYAML() (any, error) { return m.Name, nil }

// fieldsMarshaler returns its own pointer as a type without a marshaler.
type fieldsMarshaler struct {
	A int `yaml:"a"`
}

// plainFields is a pointer to a fieldsMarshaler without the marshaler.
type plainFields *fieldsMarshaler

func (m *fieldsMarshaler) MarshalYAML() (any, error) { return plainFields(m), nil }

// textKey is the key of a map that writes its text alone.
type textKey struct {
	Attrs map[string]any
	Name  string
}

func (k *textKey) MarshalText() ([]byte, error) { return []byte(k.Name), nil }

// textID is the text of a key. The key marshals to the text.
type textID string

func (id textID) MarshalText() ([]byte, error) { return []byte(id), nil }

// stringKey is the key of a map that fmt prints through its String method. The
// mutex guards the map.
type stringKey struct {
	mu    *sync.Mutex
	attrs map[string]any
	textID
}

func (k *stringKey) String() string {
	k.mu.Lock()
	defer k.mu.Unlock()

	return string(k.textID)
}

// keyError is the key of a map that fmt prints through its Error method.
type keyError struct {
	Attrs map[string]any
	textID
}

func (k *keyError) Error() string { return string(k.textID) }

// formatKey is the key of a map that fmt prints through its Format method.
type formatKey struct {
	Attrs map[string]any
	textID
}

func (k *formatKey) Format(s fmt.State, _ rune) {
	fmt.Fprint(s, string(k.textID)) //nolint:errcheck // Writes to a fmt.State do not fail.
}

// goStringKey is the key of a map that fmt prints through its GoString method
// under %#v. All such keys print one text under %v.
type goStringKey struct {
	Attrs map[string]any
	textID
}

func (k *goStringKey) String() string { return "key" }

func (k *goStringKey) GoString() string { return string(k.textID) }

// attrsText is a map that fmt prints through its String method.
type attrsText map[string]any

func (attrsText) String() string { return "attrs" }

// GoString returns the text of String.
func (a attrsText) GoString() string { return a.String() }

// nestedKey is the key of a map that fmt prints field by field.
type nestedKey struct {
	Attrs attrsText
	textID
}

// selfMap returns a map that holds itself.
func selfMap() map[string]any {
	m := map[string]any{}
	m["m"] = m

	return m
}

// TestEncoderSelfReference checks that the copy refuses a value that contains
// itself. Go-yaml's encoder overflows the stack on such a value, which ends the
// process.
func TestEncoderSelfReference(t *testing.T) {
	t.Parallel()

	const pkg = "yamlencode_test."

	tcs := map[string]struct {
		input func() any
		opts  []yaml.EncodeOption
		err   string
	}{
		"pointer in a field": {
			input: func() any {
				r := &ring[any]{}
				r.Next = r

				return r
			},
			err: "value contains itself through a *" + pkg + "ring[interface {}]",
		},
		"pointer behind another type": {
			input: func() any {
				r := &ring[any]{}
				r.Next = map[string]any{"k": []any{r}}

				return r
			},
			err: "value contains itself through a *" + pkg + "ring[interface {}]",
		},
		"pointer that is not the root": {
			input: func() any {
				r := &ring[any]{}
				r.Next = r

				return ring[any]{Next: r}
			},
			err: "value contains itself through a *" + pkg + "ring[interface {}]",
		},
		"field with a named anchor": {
			input: func() any {
				r := &anchorRing{}
				r.Next = r

				return r
			},
			err: "value contains itself through a *" + pkg + "anchorRing",
		},
		"field with an unnamed anchor": {
			input: func() any {
				r := &autoAnchorRing{}
				r.Next = r

				return r
			},
			err: "value contains itself through a *" + pkg + "autoAnchorRing",
		},
		// A decode reads the alias of "a: &x {next: *x}" as null.
		"alias field inside its anchor": {
			input: func() any {
				r := &aliasRing{}
				r.Next = r

				return struct {
					A *aliasRing `yaml:"a,anchor=x"`
				}{A: r}
			},
			err: "value contains itself through a *" + pkg + "aliasRing",
		},
		"inline field": {
			input: func() any {
				r := &inlineRing{}
				r.Next = r

				return r
			},
			err: "value contains itself through a *" + pkg + "inlineRing",
		},
		// The encoder looks for the merge key of the field C before it
		// encodes C.
		"inline field after an alias": {
			input: func() any {
				r := &inlineRing{}
				r.Next = r

				p := &omitRing{}

				return struct {
					A *omitRing   `yaml:"a,anchor=x"`
					B *omitRing   `yaml:",inline"`
					C *inlineRing `yaml:",inline"`
				}{A: p, B: p, C: r}
			},
			err: "value contains itself through a *" + pkg + "inlineRing",
		},
		"inline alias field after an alias": {
			input: func() any {
				r := &inlineAliasRing{}
				r.Next = r

				p := &omitRing{}

				return struct {
					A *omitRing        `yaml:"a,anchor=x"`
					B *omitRing        `yaml:",inline"`
					C *inlineAliasRing `yaml:",inline,alias"`
				}{A: p, B: p, C: r}
			},
			err: "value contains itself through a *" + pkg + "inlineAliasRing",
		},
		// The encoder looks in the field C for an anchor of the pointer of U
		// before it encodes C.
		"field between an inline alias field and an unnamed inline anchor": {
			input: func() any {
				r := &ring[any]{}
				r.Next = r

				p := &omitRing{}
				b := ringBeforeAnchor{C: r, U: &omitRing{}}
				b.D.V = p

				return anchoredDoc[unnamedAnchor, ringBeforeAnchor]{A: unnamedAnchor{V: p}, B: b}
			},
			err: "value contains itself through a *" + pkg + "ring[interface {}]",
		},
		"pointer to itself": {
			input: func() any {
				var p pointerRing

				p = &p

				return p
			},
			err: "value contains itself through a " + pkg + "pointerRing",
		},
		"pointer to the interface that holds it": {
			input: func() any {
				var v any

				v = &v

				return ring[any]{Next: v}
			},
			err: "value contains itself through a *interface {}",
		},
		"map": {
			input: func() any { return selfMap() },
			err:   "value contains itself through a map[string]interface {}",
		},
		"map key": {
			input: func() any {
				m := map[any]any{}
				m[&m] = 1

				return m
			},
			err: "value contains itself through a map[interface {}]interface {}",
		},
		// The encoder sorts the entries of a map by their text before it
		// encodes the entries.
		"map keys that hold themselves": {
			input: func() any {
				a, b := selfMap(), selfMap()

				return map[any]any{&a: 1, &b: 2}
			},
			err: "value contains itself through a map[string]interface {}",
		},
		"map values that hold themselves under equal keys": {
			input: func() any {
				return map[any]any{&omitRing{}: selfMap(), &omitRing{}: selfMap()}
			},
			err: "value contains itself through a map[string]interface {}",
		},
		"slice": {
			input: func() any {
				s := []any{nil}
				s[0] = s

				return s
			},
			err: "value contains itself through a []interface {}",
		},
		"slice inside a longer slice of the same array": {
			input: func() any {
				s := []any{nil, 1}
				s[0] = s[:1]

				return s
			},
			err: "value contains itself through a []interface {}",
		},
		"array": {
			input: func() any {
				a := &[1]any{}
				a[0] = a

				return a
			},
			err: "value contains itself through a *[1]interface {}",
		},
		"MapSlice": {
			input: func() any {
				s := yaml.MapSlice{{Key: "k"}}
				s[0].Value = s

				return s
			},
			err: "value contains itself through a yaml.MapSlice",
		},
		"smart anchors": {
			input: func() any { return selfMap() },
			opts:  []yaml.EncodeOption{yaml.WithSmartAnchor()},
			err:   "value contains itself through a map[string]interface {}",
		},
		"marshaler that returns its pointer": {
			input: func() any { return &selfMarshaler{} },
			err:   "value contains itself through a *" + pkg + "selfMarshaler",
		},
		"marshaler that returns a value that holds its pointer": {
			input: func() any { return &insideMarshaler{} },
			err:   "value contains itself through a *" + pkg + "insideMarshaler",
		},
		"marshaler that returns a map that holds itself": {
			input: func() any { return &ring[any]{Next: valueMarshaler{selfMap()}} },
			err:   "value contains itself through a map[string]interface {}",
		},
		"marshaler that returns its value": {
			input: func() any { return copyMarshaler(1) },
			err: "value contains itself: the marshaler of " + pkg +
				"copyMarshaler is inside the values of 10000 other marshalers",
		},
		"marshalers that return new values without end": {
			input: func() any { return countMarshaler(-1) },
			err: "value contains itself: the marshaler of " + pkg +
				"countMarshaler is inside the values of 10000 other marshalers",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := yaml.MarshalWithOptions(tc.input(), tc.opts...)
			require.ErrorIs(t, err, yaml.ErrSelfReference)
			require.EqualError(t, err, tc.err)
			assert.Empty(t, got)
		})
	}
}

// TestEncoderRepeatedValue checks that the copy writes a value that holds one
// pointer, map, or slice at two places, or that points back to itself only where
// the encoder does not write it.
func TestEncoderRepeatedValue(t *testing.T) {
	t.Parallel()

	shared := map[string]any{"k": 1}
	items := []any{1, 2}

	omitted := &omitRing{A: 1}
	omitted.Next = omitted

	named := &nameMarshaler{Name: "x"}
	named.Next = named

	key := &textKey{Name: "b", Attrs: selfMap()}

	replaced := &replacedRing{M: map[string]any{"a": selfMap()}, A: 1}

	tcs := map[string]struct {
		input any
		want  string
	}{
		"map at two places": {
			input: []any{shared, shared},
			want:  "- k: 1\n- k: 1\n",
		},
		"pointer at two depths": {
			input: []any{&shared, []any{&shared}},
			want:  "- k: 1\n- - k: 1\n",
		},
		"slice beside a shorter slice of its array": {
			input: []any{items, items[:1]},
			want:  "- - 1\n  - 2\n- - 1\n",
		},
		"empty slices of one array": {
			input: append(items[:0:0], items[:0], []any{items[:0]}),
			want:  "- []\n- - []\n",
		},
		"struct and its first field": {
			input: func() any {
				r := &ring[any]{}
				p := &ring[*ring[any]]{Next: r}

				return []any{p, &p.Next}
			}(),
			want: "- next:\n    next: null\n- next: null\n",
		},
		"pointer in a field that the encoder skips": {
			input: omitted,
			want:  "a: 1\n",
		},
		"pointer in a field that a marshaler leaves out": {
			input: named,
			want:  "x\n",
		},
		// The encoder searches the pointer for an alias before it writes the
		// pointer in full beside the marshaler.
		"map in an entry that a field replaces": {
			input: struct {
				P *replacedRing  `yaml:"p,anchor=x"`
				Q *replacedRing  `yaml:",inline"`
				M valueMarshaler `yaml:",inline"`
			}{P: replaced, Q: replaced, M: valueMarshaler{map[string]any{"b": 2}}},
			want: "p: &x\n  a: 1\na: 1\nb: 2\n",
		},
		"marshaler that returns its pointer as another type": {
			input: &fieldsMarshaler{A: 1},
			want:  "a: 1\n",
		},
		"chain of 10,000 marshalers": {
			input: countMarshaler(9999),
			want:  "end\n",
		},
		// The encoder sorts a key that fmt does not print by its type.
		"map key that a marshaler writes": {
			input: map[any]any{key: 1, "a": 2},
			want:  "b: 1\na: 2\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := yaml.Marshal(tc.input)
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))
		})
	}
}

// TestEncoderMapKeyMethods checks that the copy sorts map keys by the text that
// fmt prints through their methods, also when a field of each key holds a map
// that contains itself. The encoder names a smart anchor after the same text.
func TestEncoderMapKeyMethods(t *testing.T) {
	t.Parallel()

	tcs := map[string]func(textID) any{
		"String": func(id textID) any {
			return &stringKey{textID: id, mu: &sync.Mutex{}, attrs: selfMap()}
		},
		"Error":    func(id textID) any { return &keyError{textID: id, Attrs: selfMap()} },
		"Format":   func(id textID) any { return &formatKey{textID: id, Attrs: selfMap()} },
		"GoString": func(id textID) any { return &goStringKey{textID: id, Attrs: selfMap()} },
		"String of a field": func(id textID) any {
			return &nestedKey{textID: id, Attrs: selfMap()}
		},
	}

	for name, newKey := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			input := map[any]int{}

			var want strings.Builder

			// Ten keys without an order rarely come out in this order.
			for id := 'a'; id < 'k'; id++ {
				input[newKey(textID(id))] = 1
				want.WriteString(string(id) + ": 1\n")
			}

			got, err := yaml.Marshal(input)
			require.NoError(t, err)
			assert.Equal(t, want.String(), string(got))
		})
	}

	t.Run("smart anchor", func(t *testing.T) {
		t.Parallel()

		shared := &omitRing{A: 1}
		input := map[*stringKey]*omitRing{
			{textID: "b", mu: &sync.Mutex{}, attrs: selfMap()}: shared,
			{textID: "a", mu: &sync.Mutex{}, attrs: selfMap()}: shared,
		}

		got, err := yaml.MarshalWithOptions(input, yaml.WithSmartAnchor())
		require.NoError(t, err)

		// Go-yaml repeats the anchor before the alias, as in "b: &a *a".
		assert.True(t, strings.HasPrefix(string(got), "a: &a\n  a: 1\nb: "), "%s", got)
	})
}

// TestEncoderMapKeyLock checks that the copy reads the fields of a map key only
// through the String method of the key. The race detector reports a read
// without the lock.
func TestEncoderMapKeyLock(t *testing.T) {
	t.Parallel()

	a := &stringKey{textID: "a", mu: &sync.Mutex{}, attrs: map[string]any{}}
	b := &stringKey{textID: "b", mu: &sync.Mutex{}, attrs: map[string]any{}}

	var wg sync.WaitGroup

	wg.Go(func() {
		for i := range 1000 {
			a.mu.Lock()

			a.attrs["k"] = i
			a.mu.Unlock()
		}
	})

	for range 100 {
		got, err := yaml.Marshal(map[*stringKey]int{a: 1, b: 2})
		require.NoError(t, err)
		assert.Equal(t, "a: 1\nb: 2\n", string(got))
	}

	wg.Wait()
}

// TestEncoderMapKeyReflectValue checks that the copy does not overflow the stack
// when it sorts keys of type [reflect.Value]. Fmt prints the value that such a
// key holds, here a map that contains itself.
func TestEncoderMapKeyReflectValue(t *testing.T) {
	t.Parallel()

	_, err := yaml.Marshal(map[reflect.Value]int{
		reflect.ValueOf(selfMap()): 1,
		reflect.ValueOf(selfMap()): 2,
	})
	require.EqualError(t, err, "unknown value type reflect.flag")
}

// TestShareOpenValues checks that an encoder that runs inside another one finds
// the values that the outer encoder is inside.
func TestShareOpenValues(t *testing.T) {
	t.Parallel()

	var opts []yaml.EncodeOption

	opts = append(opts, yaml.ShareOpenValues(), yaml.CustomMarshaler(func(r *omitRing) ([]byte, error) {
		return yaml.MarshalWithOptions(map[string]any{"a": r.A, "next": r.Next}, opts...)
	}))

	r := &omitRing{A: 1, Next: &omitRing{A: 2}}

	got, err := yaml.MarshalWithOptions(r, opts...)
	require.NoError(t, err)
	assert.Equal(t, "a: 1\nnext:\n  a: 2\n  next: null\n", string(got))

	r.Next.Next = r

	_, err = yaml.MarshalWithOptions(r, opts...)
	require.ErrorIs(t, err, yaml.ErrSelfReference)

	// The failed encode leaves every value.
	r.Next.Next = nil

	_, err = yaml.MarshalWithOptions(r, opts...)
	require.NoError(t, err)
}
