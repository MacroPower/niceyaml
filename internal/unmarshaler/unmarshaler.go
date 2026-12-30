// Package unmarshaler holds the rules that the go-yaml decoder follows
// when it decodes a value whole, through an unmarshaler, in place of its
// fields, elements, or entries.
//
// A type decodes itself through a method that the decoder looks for, or as
// a node of the go-yaml ast package, as [DecodesItself] reports. The
// options of a decode can give other types an unmarshaler too: a function
// for one type, or the UnmarshalJSON method of every type that has one.
// [Options] holds those unmarshalers. Its methods answer for one decode
// what the functions of the package answer for every decode.
//
// A package can also have every decode refuse a type of its own through
// [Refuse], and [Options.Refusing] adds those types to the options of a
// decode.
package unmarshaler

import (
	"context"
	"encoding"
	"math"
	"reflect"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"

	"go.jacobcolvin.com/niceyaml/internal/yamldecode"
)

var (
	// Interfaces holds the interfaces that the go-yaml decoder looks for
	// on the pointer to a value. When the pointer implements one, the
	// decoder decodes the value through it and not field by field. The
	// decoder checks the interfaces in this order and calls the first one
	// that the pointer implements.
	Interfaces = []reflect.Type{
		reflect.TypeFor[yaml.BytesUnmarshalerContext](),
		reflect.TypeFor[yaml.BytesUnmarshaler](),
		reflect.TypeFor[yaml.InterfaceUnmarshalerContext](),
		reflect.TypeFor[yaml.InterfaceUnmarshaler](),
		reflect.TypeFor[yaml.NodeUnmarshaler](),
		reflect.TypeFor[yaml.NodeUnmarshalerContext](),
		reflect.TypeFor[encoding.TextUnmarshaler](),
	}

	// The elements of [Interfaces] whose method takes a decode function.
	callbackInterfaces = []reflect.Type{
		reflect.TypeFor[yaml.InterfaceUnmarshalerContext](),
		reflect.TypeFor[yaml.InterfaceUnmarshaler](),
	}

	// TimeType is [time.Time]. The go-yaml decoder parses one from the
	// value of a scalar itself, ahead of its UnmarshalText method, and
	// reads a !!timestamp tag as one.
	TimeType = reflect.TypeFor[time.Time]()

	// DurationType is [time.Duration]. The go-yaml decoder parses one from
	// the text of a scalar and returns the error of [time.ParseDuration]
	// as it is.
	DurationType = reflect.TypeFor[time.Duration]()

	// MapSliceType is [yaml.MapSlice]. The go-yaml decoder decodes a
	// mapping into a destination of this type. When a decode turns on
	// ordered maps, it also decodes a mapping for an interface into one.
	MapSliceType = reflect.TypeFor[yaml.MapSlice]()

	// JSONType is the interface that the go-yaml decoder decodes a value
	// through when a decode turns on UnmarshalJSON methods.
	JSONType = reflect.TypeFor[interface{ UnmarshalJSON(data []byte) error }]()

	// The import path of the go-yaml ast package, which declares the node
	// types that go-yaml sets whole.
	astPackage = reflect.TypeFor[ast.StringNode]().PkgPath()

	// The result of [DecodesItself] for each type that it has read.
	decodesWhole TypeCache[bool]

	// The function of each type that [Refuse] registered.
	refused []custom
)

// TypeCache holds one computed value for each type that it reads. A type
// never changes, so every decode shares the values. The zero TypeCache
// does not hold any values.
type TypeCache[V any] struct {
	values sync.Map
}

// Get returns the value of t. The first call for t runs compute and stores
// its result for the calls after it.
func (c *TypeCache[V]) Get(t reflect.Type, compute func(reflect.Type) V) V {
	if cached, ok := c.values.Load(t); ok {
		if v, ok := cached.(V); ok {
			return v
		}
	}

	v := compute(t)
	c.values.Store(t, v)

	return v
}

// Base returns the type that t points to through every pointer on it,
// because the decoder decodes a pointer as the value that it points to.
// The pointers of a type such as "type P *P" loop, so Base returns a
// pointer type of that loop.
func Base(t reflect.Type) reflect.Type {
	// The walk moves fast two steps for each step of slow, so fast meets
	// slow when the chain of pointers loops.
	slow, fast := t, t

	for fast.Kind() == reflect.Pointer {
		fast = fast.Elem()
		if fast.Kind() != reflect.Pointer {
			break
		}

		fast, slow = fast.Elem(), slow.Elem()
		if fast == slow {
			break
		}
	}

	return fast
}

// DecodesItself reports whether go-yaml decodes a value of type t whole.
// The fields, elements, or entries of such a value do not have to mirror
// the document. A type decodes itself through an unmarshaler method of its
// own, or as a node of the go-yaml ast package, as [IsSyntaxNode] reports.
// Like the decoder, DecodesItself checks the method set of the pointer,
// because that set holds the methods of both value and pointer receivers.
func DecodesItself(t reflect.Type) bool {
	return decodesWhole.Get(t, func(t reflect.Type) bool {
		return IsSyntaxNode(t) || slices.ContainsFunc(Interfaces, reflect.PointerTo(t).Implements)
	})
}

// IsSyntaxNode reports whether t is an [ast.Node] type that the go-yaml
// ast package declares. The decoder sets a value of such a type to the
// node that it decodes rather than decoding it field by field. The tokens
// of such a node link to every other token of the file. A struct that gets
// the methods of an [ast.Node] from an embedded field decodes field by
// field.
func IsSyntaxNode(t reflect.Type) bool {
	return t.PkgPath() == astPackage && reflect.PointerTo(t).Implements(reflect.TypeFor[ast.Node]())
}

// Declares reports whether the pointer to t implements iface, an interface
// of one method, through a method that t declares on its value or its
// pointer. A struct that gets the method from an embedded field does not
// declare it.
func Declares(t, iface reflect.Type) bool {
	return reflect.PointerTo(t).Implements(iface) && !promotesMethod(t, iface.Method(0).Name)
}

// Options names the types that get an unmarshaler from the options of one
// decode. The go-yaml decoder does not call such an unmarshaler on its
// own. A function that [Options.With] registers decodes one type. JSON
// gives an unmarshaler to every other type that has an UnmarshalJSON
// method and for which [DecodesItself] reports false. Under JSON, the
// decoder also calls the UnmarshalJSON method of a type that decodes
// through its UnmarshalText method, for a node without a text, such as a
// mapping.
//
// The decoder decodes a value of such a type whole, through that function
// or method, in place of its fields, elements, or entries. So a walk that
// reads a type beside a document treats such a type as one that decodes
// itself. The zero value does not give any type an unmarshaler.
type Options struct {
	// The function of each type, with one entry for each type.
	custom []custom
	// JSON has the decoder call UnmarshalJSON methods, for the types that
	// the comment of [Options] names.
	JSON bool
}

// custom is the function that an option gives a type, as the go-yaml
// option that registers the function with a decoder. The decoder hands the
// function a callback that decodes the node of the value.
type custom struct {
	typ reflect.Type
	opt yamldecode.DecodeOption
}

// With returns o with the function that opt registers for the type t, in
// place of the one that an earlier call gave t. The option comes from
// [yamldecode.CallbackUnmarshaler].
func (o Options) With(t reflect.Type, opt yamldecode.DecodeOption) Options {
	o = o.Without(t)
	o.custom = append(o.custom, custom{typ: t, opt: opt})

	return o
}

// Without returns o without a function for the type t, so the decoder
// reads t as it reads a type that the options do not name.
func (o Options) Without(t reflect.Type) Options {
	o.custom = slices.DeleteFunc(slices.Clone(o.custom), func(c custom) bool { return c.typ == t })

	return o
}

// Refuse has every decode fail with the error of refusal at a value of
// type T, unless the options of the decode hold a function for T. A type
// that has only unexported fields needs it, because the decoder reads such
// a type as a struct without fields and loses the value of the document. A
// struct that embeds a T gets the methods of T. So an UnmarshalYAML method
// on T, in place of Refuse, refuses that struct too.
//
// The decoder calls refusal for each value that it refuses, so each
// problem gets an error of its own. A package should call Refuse from its
// init function, because a decode reads the registered types without a
// lock.
func Refuse[T any](refusal func() error) {
	refused = append(refused, custom{
		typ: reflect.TypeFor[T](),
		opt: yamldecode.CallbackUnmarshaler(func(context.Context, *T, func(any) error) error {
			return refusal()
		}),
	})
}

// Refusing returns o with the function of each type that [Refuse]
// registered, except for the types that already have a function in o.
func (o Options) Refusing() Options {
	merged := slices.Clone(o.custom)

	for _, c := range refused {
		if !o.Custom(c.typ) {
			merged = append(merged, c)
		}
	}

	o.custom = merged

	return o
}

// Empty reports whether o does not give any type an unmarshaler.
func (o Options) Empty() bool {
	return len(o.custom) == 0 && !o.JSON
}

// YAMLOptions returns the go-yaml options that register the unmarshalers
// with a decoder.
func (o Options) YAMLOptions() []yamldecode.DecodeOption {
	opts := make([]yamldecode.DecodeOption, 0, len(o.custom)+1)

	for _, c := range o.custom {
		opts = append(opts, c.opt)
	}

	if o.JSON {
		opts = append(opts, yamldecode.UseJSONUnmarshaler())
	}

	return opts
}

// Custom reports whether a function of o decodes a value of type t. The
// decoder calls that function ahead of any unmarshaler method of t.
func (o Options) Custom(t reflect.Type) bool {
	return slices.ContainsFunc(o.custom, func(c custom) bool { return c.typ == t })
}

// decodesJSON reports whether the decoder decodes a value of type t
// through its UnmarshalJSON method. It does so under JSON for a type with
// that method, when o does not hold a function for the type and
// [DecodesItself] reports false. The decoder looks first for such a
// function and for the unmarshalers that [DecodesItself] finds.
func (o Options) decodesJSON(t reflect.Type) bool {
	return o.JSON && !o.Custom(t) && !DecodesItself(t) && reflect.PointerTo(t).Implements(JSONType)
}

// Whole reports whether the decoder decodes a value of type t whole,
// through a method of t, as [DecodesItself] reports, or through an
// unmarshaler that o gives t. The int result is the index of the embedded
// field of t whose method decodes t, or -1 when t lacks such a field. That
// field holds the document in place of t. A type that declares its method
// lacks such a field, and so does a type that a function of o decodes.
func (o Options) Whole(t reflect.Type) (int, bool) {
	switch {
	case o.Custom(t):
		return -1, true

	case DecodesItself(t):
		field, _ := decoderField(t)

		return field, true

	case o.decodesJSON(t):
		return jsonDecoderField(t), true

	default:
		return -1, false
	}
}

// Calls reports whether the decoder calls an unmarshaler for a value of
// type t: a function of o, or a method of t. Unlike [Options.Whole], it
// reports false for a node of the go-yaml ast package, which the decoder
// sets itself. It also reports false for a [time.Time], which the decoder
// parses ahead of its UnmarshalText method.
func (o Options) Calls(t reflect.Type) bool {
	if o.Custom(t) || o.decodesJSON(t) {
		return true
	}

	return DecodesItself(t) && !IsSyntaxNode(t) && t != TimeType
}

// Callback reports whether the unmarshaler of a value of type t gets a
// decode function. That unmarshaler is a function of o, or an
// UnmarshalYAML method that takes a decode function. The method can be one
// that t declares or one of an embedded field. The decode function decodes
// from the node of the value. So it reads each alias as the decode of any
// other value does. Every other unmarshaler gets the text or the node of
// the value.
func (o Options) Callback(t reflect.Type) bool {
	if o.Custom(t) {
		return true
	}

	k := slices.IndexFunc(Interfaces, reflect.PointerTo(t).Implements)

	return k >= 0 && slices.Contains(callbackInterfaces, Interfaces[k])
}

// ReportsOwnError reports whether the decoder can return an error for a
// value of type t without a token of the source. It can for a
// [time.Duration], for a type that decodes itself, as [DecodesItself]
// reports, and for a type that o gives an unmarshaler. The decoder does
// not call a function from [yaml.RegisterCustomUnmarshaler], so such a
// function does not change what ReportsOwnError reports.
func (o Options) ReportsOwnError(t reflect.Type) bool {
	return t == DurationType || DecodesItself(t) || o.Custom(t) || o.decodesJSON(t)
}

// decoderField returns the index of the embedded field of t whose
// unmarshaler method decodes t. It returns false when t declares the
// method that go-yaml calls, or when t lacks an embedded field with that
// method. Go-yaml calls the first method of [Interfaces] that the pointer
// to t has. So an UnmarshalYAML that t gets from a field takes precedence
// over an UnmarshalText that t declares.
func decoderField(t reflect.Type) (int, bool) {
	i := findDecoderField(t)

	return i, i >= 0
}

// findDecoderField returns the index that [decoderField] returns, or -1
// when t lacks such a field.
func findDecoderField(t reflect.Type) int {
	k := slices.IndexFunc(Interfaces, reflect.PointerTo(t).Implements)
	if k < 0 {
		return -1
	}

	return promotingField(t, Interfaces[k])
}

// jsonDecoderField returns the index of the embedded field of t whose
// UnmarshalJSON method decodes t under JSON, or -1 when t declares the
// method or lacks it. It finds the field as [decoderField] does, and its
// caller asks only about a type that go-yaml decodes through
// UnmarshalJSON.
func jsonDecoderField(t reflect.Type) int {
	if !reflect.PointerTo(t).Implements(JSONType) {
		return -1
	}

	return promotingField(t, JSONType)
}

// promotingField returns the index of the embedded field that gives t the
// one method of unmarshaler, an interface that the pointer to t
// implements, or -1 when t declares that method itself.
func promotingField(t, unmarshaler reflect.Type) int {
	if t.Kind() != reflect.Struct || !hasEmbedded(t) {
		return -1
	}

	name := unmarshaler.Method(0).Name
	if !promotesMethod(t, name) {
		return -1
	}

	found, depth := -1, math.MaxInt

	for i := range t.NumField() {
		field := t.Field(i)
		if !field.Anonymous {
			continue
		}

		// The method set of the pointer to t holds the methods of the
		// pointer to each embedded field that is not a pointer or an
		// interface.
		methods := field.Type
		if methods.Kind() != reflect.Pointer && methods.Kind() != reflect.Interface {
			methods = reflect.PointerTo(methods)
		}

		if !methods.Implements(unmarshaler) {
			continue
		}

		// When two fields have a method at the shallowest depth, the
		// method set of the pointer to t does not hold it. That set holds
		// this method, so only one field has it at that depth.
		if d := methodDepth(field.Type, name); d < depth {
			found, depth = i, d
		}
	}

	return found
}

// methodDepth returns how many embedded fields deep in t a type declares
// the method called name. It returns 0 for t itself, and [math.MaxInt]
// when the pointer to t lacks such a method. A pointer counts as the type
// that it points to. The search reads one depth at a time, so it finds the
// shallowest declaration. It reads each type once, so it ends for a type
// that embeds a pointer to itself.
func methodDepth(t reflect.Type, name string) int {
	seen := map[reflect.Type]bool{}
	level := []reflect.Type{t}

	for depth := 0; len(level) > 0; depth++ {
		var next []reflect.Type

		for _, lt := range level {
			if lt.Kind() == reflect.Pointer {
				lt = lt.Elem()
			}

			if seen[lt] {
				continue
			}

			seen[lt] = true

			methods := lt
			if methods.Kind() != reflect.Interface {
				methods = reflect.PointerTo(methods)
			}

			if _, ok := methods.MethodByName(name); !ok {
				continue
			}

			if !promotesMethod(lt, name) {
				return depth
			}

			for field := range lt.Fields() {
				if field.Anonymous {
					next = append(next, field.Type)
				}
			}
		}

		level = next
	}

	return math.MaxInt
}

// promotesMethod reports whether the method called name of the pointer to
// t comes from an embedded field of t rather than from t itself. The
// reflect package does not report the difference, so promotesMethod checks
// for the "<autogenerated>" file that the compiler gives a promoted
// method. Go does not promise that file name, so the tests of embedded
// fields check it. The compiler also generates a pointer method for each
// method that a type declares on its value. So promotesMethod reads the
// method set of the value first.
func promotesMethod(t reflect.Type, name string) bool {
	if t.Kind() != reflect.Struct || !hasEmbedded(t) {
		return false
	}

	method, ok := t.MethodByName(name)
	if !ok {
		method, ok = reflect.PointerTo(t).MethodByName(name)
		if !ok {
			return false
		}
	}

	fn := runtime.FuncForPC(method.Func.Pointer())
	if fn == nil {
		return false
	}

	file, _ := fn.FileLine(fn.Entry())

	return file == "<autogenerated>"
}

// hasEmbedded reports whether t, a struct type, has an embedded field.
func hasEmbedded(t reflect.Type) bool {
	for field := range t.Fields() {
		if field.Anonymous {
			return true
		}
	}

	return false
}
