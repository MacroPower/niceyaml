package yamlencode

import (
	"errors"
	"fmt"
	"reflect"
	"unsafe"

	"github.com/goccy/go-yaml/ast"

	"go.jacobcolvin.com/niceyaml/internal/astnode"
)

// ErrSelfReference matches the error of a value that contains itself through a
// pointer, a map, a slice, or the values that marshalers return. Such a value
// has no end, so no YAML holds it. YAML can write an alias inside its own
// anchor, as in "&x {n: *x}", but a decode reads that alias as null.
//
// It also matches the error of marshalers that return values with marshalers
// more than [maxMarshalers] deep. Each of them can return a new value, so the
// encoder does not see one value twice.
//
// The encoder package gives this error for an AST node that contains itself
// too. An [Encoder] does not see the nodes in an AST node, because the
// marshaler of the node returns the text of the whole tree.
var ErrSelfReference = errors.New("value contains itself")

// maxMarshalers is the most calls of marshalers that the encoder nests, each
// inside the value that another returns. The decoder of go-yaml does not read a
// document that nests deeper than this limit.
const maxMarshalers = 10_000

// openValue identifies a pointer, a map, or a slice by its type, its address,
// and its length. A struct and its first field share an address, and so do a
// slice and a shorter slice of it. The pointer keeps the value alive, so no
// value that a marshaler creates inside it gets its address.
//
//nolint:unused // The fields tell the keys of the refs of openValues apart.
type openValue struct {
	typ reflect.Type
	ptr unsafe.Pointer
	len int
}

// openValues holds the pointers, the maps, and the slices that a walk of a
// value is inside. The zero value is ready to use.
type openValues struct {
	refs map[openValue]struct{}
	// The number of the marshalers whose values the walk is inside.
	marshalers int
}

// enter records that the walk is inside v. It reports false when the walk was
// inside v before, so v contains itself. The caller passes the openValue to
// leave when the walk is done with v. Enter does not record a value of another
// kind or an empty map or slice, because such a value alone does not contain
// itself.
func (o *openValues) enter(v reflect.Value) (openValue, bool) {
	ref := openValue{}

	switch v.Kind() {
	case reflect.Pointer:
	case reflect.Map, reflect.Slice:
		if v.Len() == 0 {
			return ref, true
		}

		ref.len = v.Len()

	default:
		return ref, true
	}

	ref.typ, ref.ptr = v.Type(), v.UnsafePointer()

	if _, isOpen := o.refs[ref]; isOpen {
		return openValue{}, false
	}

	if o.refs == nil {
		o.refs = make(map[openValue]struct{})
	}

	o.refs[ref] = struct{}{}

	return ref, true
}

// leave records that the walk left the value that enter returned ref for.
func (o *openValues) leave(ref openValue) {
	delete(o.refs, ref)
}

// enterMarshaler records that the walk is inside the value that the marshaler
// of a value of type t returns. It returns an error that matches
// [ErrSelfReference] when the walk is inside [maxMarshalers] such values. The
// caller calls leaveMarshaler when the walk is done with the value.
func (o *openValues) enterMarshaler(t reflect.Type) error {
	if o.marshalers >= maxMarshalers {
		return fmt.Errorf("%w: the marshaler of %v is inside the values of %d other marshalers",
			ErrSelfReference, t, maxMarshalers)
	}

	o.marshalers++

	return nil
}

// leaveMarshaler records that the walk left the value of a marshaler.
func (o *openValues) leaveMarshaler() {
	o.marshalers--
}

// ShareOpenValues returns an option that makes every encoder that gets it share
// one record of the values that the encoders are inside. A function of
// [CustomMarshalerContext] that encodes its value with an encoder of its own
// passes the option of the outer encoder to that encoder. The encoders then
// refuse a value that contains itself through the function, with an error that
// matches [ErrSelfReference]. Only encoders that run inside one another can
// share an option.
func ShareOpenValues() EncodeOption {
	open := &openValues{}

	return func(e *Encoder) error {
		e.open = open

		return nil
	}
}

// sortText returns the text of v under format, which is "%v" or "%#v". The
// encoder sorts the entries of a map by this text. Fmt never returns for a map
// or a slice that contains itself, and the String method of an AST node never
// returns for a node that contains itself. So for a value that fmt prints with
// such a map, slice, or node, sortText returns the name of the type. A value of
// any other type that fmt prints through a method, such as String, sorts by the
// text of the method, whatever its fields hold.
func sortText(format string, v any) string {
	root, ok := v.(reflect.Value)
	if !ok {
		root = reflect.ValueOf(v)
	}

	// Fmt prints the value that a reflect.Value holds, not its fields.
	if printsItself(root, true, format == "%#v", &openValues{}) {
		return fmt.Sprintf("%T", v)
	}

	return fmt.Sprintf(format, v)
}

// printsItself reports whether fmt prints a map, a slice, or an AST node of v
// inside its own text. The isRoot argument reports whether v is the whole value
// to print. Fmt follows a pointer only there, and only to an array, a map, a
// slice, or a struct. It prints the address of every other pointer. The
// isGoSyntax argument reports whether the verb is %#v.
//
// Fmt does not read the fields or the elements of a value that it prints
// through a method, so printsItself does not read them either. A mutex that the
// method locks can guard them. An AST node is an exception, because its String
// method prints the nodes in it.
func printsItself(v reflect.Value, isRoot, isGoSyntax bool, open *openValues) bool {
	if v.IsValid() && v.CanInterface() && printsByMethod(v.Type(), isGoSyntax) {
		node, ok := reflect.TypeAssert[ast.Node](v)

		return ok && astnode.SelfContaining(node) != nil
	}

	switch v.Kind() {
	case reflect.Pointer:
		if !isRoot {
			return false
		}

		switch elem := v.Elem(); elem.Kind() {
		case reflect.Array, reflect.Map, reflect.Slice, reflect.Struct:
			return printsItself(elem, false, isGoSyntax, open)
		default:
		}

	case reflect.Interface:
		return printsItself(v.Elem(), false, isGoSyntax, open)

	case reflect.Struct:
		for _, field := range v.Fields() {
			if printsItself(field, false, isGoSyntax, open) {
				return true
			}
		}

	case reflect.Array, reflect.Slice:
		ref, ok := open.enter(v)
		if !ok {
			return true
		}

		defer open.leave(ref)

		for i := range v.Len() {
			if printsItself(v.Index(i), false, isGoSyntax, open) {
				return true
			}
		}

	case reflect.Map:
		ref, ok := open.enter(v)
		if !ok {
			return true
		}

		defer open.leave(ref)

		for it := v.MapRange(); it.Next(); {
			if printsItself(it.Key(), false, isGoSyntax, open) || printsItself(it.Value(), false, isGoSyntax, open) {
				return true
			}
		}

	default:
	}

	return false
}

// printsByMethod reports whether fmt prints a value of type t through a method
// of t. The method is Format, or GoString under %#v, or Error or String under
// %v.
func printsByMethod(t reflect.Type, isGoSyntax bool) bool {
	switch {
	case t.Implements(reflect.TypeFor[fmt.Formatter]()):
		return true
	case isGoSyntax:
		return t.Implements(reflect.TypeFor[fmt.GoStringer]())
	default:
		return t.Implements(reflect.TypeFor[error]()) || t.Implements(reflect.TypeFor[fmt.Stringer]())
	}
}
