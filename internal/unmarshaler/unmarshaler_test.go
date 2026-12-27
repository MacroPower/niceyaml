package unmarshaler_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/goccy/go-yaml/ast"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/niceyaml/internal/unmarshaler"
	"go.jacobcolvin.com/niceyaml/internal/yamldecode"
)

// textValue decodes itself from text.
type textValue struct{}

func (*textValue) UnmarshalText([]byte) error { return nil }

// nodeValue decodes itself from its node.
type nodeValue struct{}

func (*nodeValue) UnmarshalYAML(ast.Node) error { return nil }

// callbackValue decodes itself through a decode function.
type callbackValue struct{}

func (*callbackValue) UnmarshalYAML(func(any) error) error { return nil }

// callbackContextValue decodes itself through a decode function and the
// context of the decode.
type callbackContextValue struct{}

func (*callbackContextValue) UnmarshalYAML(context.Context, func(any) error) error { return nil }

// bytesValue decodes itself from its YAML text.
type bytesValue struct{}

func (*bytesValue) UnmarshalYAML([]byte) error { return nil }

// embedsCallback gets its UnmarshalYAML from the field it embeds. The
// decoder prefers that method over the UnmarshalText it declares.
type embedsCallback struct {
	callbackValue
}

func (*embedsCallback) UnmarshalText([]byte) error { return nil }

// jsonValue decodes itself from JSON alone.
type jsonValue struct{}

func (*jsonValue) UnmarshalJSON([]byte) error { return nil }

// plainValue has no method.
type plainValue struct {
	Name string `yaml:"name"`
}

// refusedValue is a type that [TestOptions_Refusing] registers with
// [unmarshaler.Refuse].
type refusedValue struct{}

// embedsNode gets its UnmarshalYAML from the field it embeds.
type embedsNode struct {
	Name string `yaml:"name"`

	nodeValue
}

// embedsJSON gets its UnmarshalJSON from the field it embeds.
type embedsJSON struct {
	*jsonValue

	Name string `yaml:"name"`
}

// checker declares the one method of [checks].
type checker struct{}

func (checker) Check() error { return nil }

// checks is an interface of one method.
type checks interface{ Check() error }

// embedsChecker gets its Check from the field it embeds.
type embedsChecker struct {
	checker
}

// noOption is the go-yaml option of a function no test calls.
func noOption(unmarshaler.ValueDecoder) yamldecode.DecodeOption { return nil }

func TestBase(t *testing.T) {
	t.Parallel()

	assert.Equal(t, reflect.TypeFor[int](), unmarshaler.Base(reflect.TypeFor[**int]()))
	assert.Equal(t, reflect.TypeFor[int](), unmarshaler.Base(reflect.TypeFor[***int]()))
	assert.Equal(t, reflect.TypeFor[[]*int](), unmarshaler.Base(reflect.TypeFor[[]*int]()))

	// A pointer type that never ends in a type that is not a pointer gives
	// a pointer type of its chain.
	assert.Equal(t, reflect.TypeFor[selfPointer](), unmarshaler.Base(reflect.TypeFor[selfPointer]()))
	assert.Equal(t, reflect.Pointer, unmarshaler.Base(reflect.TypeFor[pointerA]()).Kind())
	assert.Equal(t, reflect.Pointer, unmarshaler.Base(reflect.TypeFor[*pointerB]()).Kind())
}

// selfPointer and the pair of pointerA and pointerB are pointer types that
// never end in a type that is not a pointer.
type (
	selfPointer *selfPointer
	pointerA    *pointerB
	pointerB    *pointerA
)

func TestDecodesItself(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		typ  reflect.Type
		want bool
	}{
		"text unmarshaler":        {typ: reflect.TypeFor[textValue](), want: true},
		"node unmarshaler":        {typ: reflect.TypeFor[nodeValue](), want: true},
		"embedded unmarshaler":    {typ: reflect.TypeFor[embedsNode](), want: true},
		"json alone":              {typ: reflect.TypeFor[jsonValue](), want: false},
		"plain struct":            {typ: reflect.TypeFor[plainValue](), want: false},
		"syntax node":             {typ: reflect.TypeFor[ast.StringNode](), want: true},
		"time reads from text":    {typ: reflect.TypeFor[time.Time](), want: true},
		"duration has no methods": {typ: reflect.TypeFor[time.Duration](), want: false},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, unmarshaler.DecodesItself(tc.typ))
			assert.Equal(t, tc.want, unmarshaler.DecodesItself(tc.typ), "a second call gives the same answer")
		})
	}
}

func TestIsSyntaxNode(t *testing.T) {
	t.Parallel()

	assert.True(t, unmarshaler.IsSyntaxNode(reflect.TypeFor[ast.MappingNode]()))
	assert.False(t, unmarshaler.IsSyntaxNode(reflect.TypeFor[*ast.MappingNode]()))
	assert.False(t, unmarshaler.IsSyntaxNode(reflect.TypeFor[struct{ ast.StringNode }]()))
	assert.False(t, unmarshaler.IsSyntaxNode(reflect.TypeFor[plainValue]()))
}

func TestDeclares(t *testing.T) {
	t.Parallel()

	iface := reflect.TypeFor[checks]()

	assert.True(t, unmarshaler.Declares(reflect.TypeFor[checker](), iface))
	assert.False(t, unmarshaler.Declares(reflect.TypeFor[embedsChecker](), iface))
	assert.False(t, unmarshaler.Declares(reflect.TypeFor[plainValue](), iface))
}

func TestTypeCache(t *testing.T) {
	t.Parallel()

	var (
		cache unmarshaler.TypeCache[int]
		calls int
	)

	compute := func(reflect.Type) int {
		calls++

		return calls
	}

	assert.Equal(t, 1, cache.Get(reflect.TypeFor[int](), compute))
	assert.Equal(t, 1, cache.Get(reflect.TypeFor[int](), compute))
	assert.Equal(t, 2, cache.Get(reflect.TypeFor[string](), compute))
	assert.Equal(t, 2, calls)
}

func TestOptions_Refusing(t *testing.T) {
	t.Parallel()

	unmarshaler.Refuse[refusedValue](func() error { return errors.New("refused") })

	decode := func(opts unmarshaler.Options) error {
		var v struct {
			X *refusedValue `yaml:"x"`
		}

		return yamldecode.UnmarshalWithOptions([]byte("x: {a: 1}\n"), &v, opts.YAMLOptions(nil)...)
	}

	refused := reflect.TypeFor[refusedValue]()
	plain := unmarshaler.Options{JSON: true}.With(reflect.TypeFor[plainValue](), noOption)
	got := plain.Refusing()

	assert.True(t, got.Custom(refused))
	assert.True(t, got.Custom(reflect.TypeFor[plainValue]()))
	assert.True(t, got.JSON)
	assert.False(t, plain.Custom(refused), "the first options keep their functions")
	require.ErrorContains(t, decode(unmarshaler.Options{}.Refusing()), "refused")

	own := unmarshaler.Options{}.With(refused, func(unmarshaler.ValueDecoder) yamldecode.DecodeOption {
		return yamldecode.CustomUnmarshaler(func(*refusedValue, []byte) error { return nil })
	})
	require.NoError(t, decode(own.Refusing()), "a function of the options replaces the refusal")
}

func TestOptions(t *testing.T) {
	t.Parallel()

	plain := reflect.TypeFor[plainValue]()
	custom := unmarshaler.Options{}.With(plain, noOption)

	t.Run("empty", func(t *testing.T) {
		t.Parallel()

		assert.True(t, unmarshaler.Options{}.Empty())
		assert.False(t, custom.Empty())
		assert.False(t, unmarshaler.Options{JSON: true}.Empty())
	})

	t.Run("with replaces the function of a type", func(t *testing.T) {
		t.Parallel()

		got := custom.With(plain, noOption).With(reflect.TypeFor[jsonValue](), noOption)

		assert.Len(t, got.YAMLOptions(nil), 2)
		assert.Len(t, custom.YAMLOptions(nil), 1, "the first options keep their function")
		assert.Len(t, unmarshaler.Options{JSON: true}.YAMLOptions(nil), 1)
	})

	t.Run("without removes the function of a type", func(t *testing.T) {
		t.Parallel()

		json := reflect.TypeFor[jsonValue]()
		both := custom.With(json, noOption)

		got := both.Without(plain)

		assert.False(t, got.Custom(plain))
		assert.True(t, got.Custom(json))
		assert.True(t, both.Custom(plain), "the first options keep their function")
		assert.True(t, custom.Without(json).Custom(plain), "a type with no function changes nothing")
		assert.True(t, unmarshaler.Options{}.Without(plain).Empty())
		assert.True(t, unmarshaler.Options{JSON: true}.Without(plain).JSON)
	})

	t.Run("custom", func(t *testing.T) {
		t.Parallel()

		assert.True(t, custom.Custom(plain))
		assert.False(t, custom.Custom(reflect.TypeFor[jsonValue]()))
	})
}

func TestOptions_Whole(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		typ   reflect.Type
		opts  unmarshaler.Options
		field int
		whole bool
	}{
		"plain":           {typ: reflect.TypeFor[plainValue](), field: -1},
		"declared method": {typ: reflect.TypeFor[nodeValue](), field: -1, whole: true},
		"embedded method": {typ: reflect.TypeFor[embedsNode](), field: 1, whole: true},
		"custom function": {
			typ:   reflect.TypeFor[embedsNode](),
			opts:  unmarshaler.Options{}.With(reflect.TypeFor[embedsNode](), noOption),
			field: -1,
			whole: true,
		},
		"json without its option": {typ: reflect.TypeFor[embedsJSON](), field: -1},
		"embedded json under its option": {
			typ:   reflect.TypeFor[embedsJSON](),
			opts:  unmarshaler.Options{JSON: true},
			field: 0,
			whole: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			field, whole := tc.opts.Whole(tc.typ)
			assert.Equal(t, tc.field, field)
			assert.Equal(t, tc.whole, whole)
		})
	}
}

func TestOptions_Calls(t *testing.T) {
	t.Parallel()

	syntaxNode := reflect.TypeFor[ast.StringNode]()
	timeType := reflect.TypeFor[time.Time]()
	json := unmarshaler.Options{JSON: true}

	tcs := map[string]struct {
		typ  reflect.Type
		opts unmarshaler.Options
		want bool
	}{
		"plain":            {typ: reflect.TypeFor[plainValue]()},
		"callback":         {typ: reflect.TypeFor[callbackValue](), want: true},
		"embedded method":  {typ: reflect.TypeFor[embedsNode](), want: true},
		"text":             {typ: reflect.TypeFor[textValue](), want: true},
		"json":             {typ: reflect.TypeFor[jsonValue]()},
		"json with option": {typ: reflect.TypeFor[jsonValue](), opts: json, want: true},
		"syntax node":      {typ: syntaxNode},
		"duration":         {typ: reflect.TypeFor[time.Duration]()},
		"time":             {typ: timeType},
		"time with json":   {typ: timeType, opts: json},
		"custom function": {
			typ:  reflect.TypeFor[plainValue](),
			opts: unmarshaler.Options{}.With(reflect.TypeFor[plainValue](), noOption),
			want: true,
		},
		"custom function for a syntax node": {
			typ:  syntaxNode,
			opts: unmarshaler.Options{}.With(syntaxNode, noOption),
			want: true,
		},
		"custom function for a time": {
			typ:  timeType,
			opts: unmarshaler.Options{}.With(timeType, noOption),
			want: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, tc.opts.Calls(tc.typ))
		})
	}
}

func TestOptions_Callback(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		typ  reflect.Type
		opts unmarshaler.Options
		want bool
	}{
		"callback":              {typ: reflect.TypeFor[callbackValue](), want: true},
		"callback with context": {typ: reflect.TypeFor[callbackContextValue](), want: true},
		"embedded callback":     {typ: reflect.TypeFor[embedsCallback](), want: true},
		"bytes":                 {typ: reflect.TypeFor[bytesValue]()},
		"node":                  {typ: reflect.TypeFor[nodeValue]()},
		"text":                  {typ: reflect.TypeFor[textValue]()},
		"plain":                 {typ: reflect.TypeFor[plainValue]()},
		"syntax node":           {typ: reflect.TypeFor[ast.StringNode]()},
		"json with option":      {typ: reflect.TypeFor[jsonValue](), opts: unmarshaler.Options{JSON: true}},
		"custom function ahead of a callback": {
			typ:  reflect.TypeFor[callbackValue](),
			opts: unmarshaler.Options{}.With(reflect.TypeFor[callbackValue](), noOption),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, tc.opts.Callback(tc.typ))
		})
	}
}

func TestOptions_ReportsOwnError(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		typ  reflect.Type
		opts unmarshaler.Options
		want bool
	}{
		"duration":         {typ: reflect.TypeFor[time.Duration](), want: true},
		"decodes itself":   {typ: reflect.TypeFor[textValue](), want: true},
		"plain":            {typ: reflect.TypeFor[plainValue]()},
		"json":             {typ: reflect.TypeFor[jsonValue]()},
		"json with option": {typ: reflect.TypeFor[jsonValue](), opts: unmarshaler.Options{JSON: true}, want: true},
		"custom": {
			typ:  reflect.TypeFor[plainValue](),
			opts: unmarshaler.Options{}.With(reflect.TypeFor[plainValue](), noOption),
			want: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, tc.opts.ReportsOwnError(tc.typ))
		})
	}
}
