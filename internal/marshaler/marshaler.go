// Package marshaler holds the marshalers that the options of one encode
// give the types of a program. They add to the methods that the go-yaml
// encoder calls without an option, such as MarshalYAML.
//
// The options can hold functions, each for one type. A function returns
// another value for each value of its type, and the encoder writes that
// value in its place. The options can also have the encoder call
// MarshalJSON methods. [Options] holds both settings, and it builds the
// go-yaml options that register them with an encoder.
//
// A package can register a type of its own with [RefuseValue]. Every encode
// then refuses a nonzero value of that type that is not behind a pointer,
// unless the options of the encode hold a function for the type. [Refusals]
// returns the go-yaml options that register the refusals.
package marshaler

import (
	"context"
	"reflect"
	"slices"

	"go.jacobcolvin.com/niceyaml/internal/yamlencode"
)

// The go-yaml option of each type that [RefuseValue] registered.
var refusals []yamlencode.EncodeOption

// RefuseValue has every encode fail at a value of type T that is not
// behind a pointer, unless the options of the encode hold a function for
// T. The zero T is an exception and encodes as null.
// [yamlencode.RefuseValue] describes the refusal.
//
// A type needs the refusal when it has only unexported fields and declares
// its MarshalYAML method on the pointer. The encoder does not find that
// method at a T, so it writes the T as a struct without fields and loses
// the content. Such a type cannot declare the method on T instead when T
// holds a lock, or when a copy of a T does not follow later changes to the
// original.
//
// A package should call RefuseValue from its init function, because an
// encode reads the registered types without a lock.
func RefuseValue[T any]() {
	refusals = append(refusals, yamlencode.RefuseValue[T]())
}

// Refusals returns the go-yaml option of each type that [RefuseValue]
// registered. The caller must pass them to the encoder ahead of the options
// of [Options.YAMLOptions]. A function that those options register for such
// a type then replaces its refusal.
func Refusals() []yamlencode.EncodeOption {
	return slices.Clone(refusals)
}

// Func returns the value that the encoder writes in place of v. The type of
// v is the type that the options give the function, or a pointer to that
// type.
type Func func(ctx context.Context, v any) (any, error)

// ValueEncoder returns the YAML text of v under the options of the encode
// that calls it. The go-yaml options of a [Func] call it with the value
// that the function returns. The go-yaml encoder reads the text as it reads
// the bytes that a MarshalYAML method returns.
type ValueEncoder func(ctx context.Context, v any) ([]byte, error)

// Options holds the marshalers that the options of one encode give types.
// Each function that [Options.With] registers writes one type, and JSON
// turns on the MarshalJSON methods. The zero value does not give any type a
// marshaler.
type Options struct {
	// The function of each type, with one entry for each type.
	custom []custom
	// JSON has the encoder write each type that has a MarshalJSON method
	// through that method. A function for the type, a MarshalYAML method, or
	// a MarshalText method applies in place of MarshalJSON.
	JSON bool
}

// custom is the function that an option gives a type, with the go-yaml
// options that register it for the type and for a pointer to the type.
type custom struct {
	typ  reflect.Type
	fn   Func
	opts func(encode ValueEncoder) []yamlencode.EncodeOption
}

// With returns o with fn as the function for the type t. It replaces the
// function that an earlier call gave t. The go-yaml options that opts
// returns register fn with an encoder.
func (o Options) With(t reflect.Type, fn Func, opts func(ValueEncoder) []yamlencode.EncodeOption) Options {
	o = o.Without(t)
	o.custom = append(o.custom, custom{typ: t, fn: fn, opts: opts})

	return o
}

// Without returns o without a function for the type t. The encoder then
// writes t as it writes a type that never had a function.
func (o Options) Without(t reflect.Type) Options {
	o.custom = slices.DeleteFunc(slices.Clone(o.custom), func(c custom) bool { return c.typ == t })

	return o
}

// Lookup returns the function that o gives a value of the type t. It
// reports false when o does not hold a function for t or for the type that
// t points to.
//
// Lookup does not find a function for an interface type. For a value inside
// an interface, the caller must look the function up by the type of the
// value inside, as the go-yaml encoder does.
func (o Options) Lookup(t reflect.Type) (Func, bool) {
	for _, c := range o.custom {
		if c.typ == t || reflect.PointerTo(c.typ) == t {
			return c.fn, true
		}
	}

	return nil, false
}

// YAMLOptions returns the go-yaml options that register the marshalers of o
// with an encoder. The options of each function call encode with the value
// that the function returns.
func (o Options) YAMLOptions(encode ValueEncoder) []yamlencode.EncodeOption {
	var opts []yamlencode.EncodeOption

	for _, c := range o.custom {
		opts = append(opts, c.opts(encode)...)
	}

	if o.JSON {
		opts = append(opts, yamlencode.UseJSONMarshaler())
	}

	return opts
}
