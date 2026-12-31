package schemalint

import (
	"encoding/json"
	"fmt"
	"iter"
	"reflect"

	"go.jacobcolvin.com/niceyaml/internal/unmarshaler"
)

// valueText returns v as the JSON text that a schema holds, such as 20 or
// "SEK". For a value that it cannot encode as JSON, it returns the text
// that [fmt.Sprint] writes.
//
// A value can hold itself through a pointer, a map, or a slice.
// [json.Marshal] follows some of these loops until the stack overflows, and
// so does [fmt.Sprint]. The function skips each of the two calls for a
// value that can overflow it. It does not look at methods, so it also skips
// the call for a value whose own MarshalJSON or String method avoids the
// loop. When neither call gives a text, valueText returns the type of v, as
// in "map[string]interface {}(...)".
func valueText(v reflect.Value) string {
	if !marshalOverflows(v, map[visit]bool{}) {
		text, err := json.Marshal(v.Interface())
		if err == nil {
			return string(text)
		}
	}

	if sprintOverflows(v, true, map[visit]bool{}) {
		return fmt.Sprintf("%T(...)", v.Interface())
	}

	return fmt.Sprint(v.Interface())
}

// visit names a pointer, a map, or a slice that a walk of a value reaches.
//
//nolint:unused // The fields tell the keys of a map apart.
type visit struct {
	typ reflect.Type
	ptr uintptr
	len int
}

// visitOf returns the [visit] of v, which is a pointer, a map, or a slice.
func visitOf(v reflect.Value) visit {
	at := visit{typ: v.Type(), ptr: v.Pointer()}
	if v.Kind() == reflect.Slice {
		at.len = v.Len()
	}

	return at
}

// marshalOverflows reports whether [json.Marshal] follows a loop in v until
// the stack overflows. [json.Marshal] looks for a loop only in deeply
// nested JSON. Pointers and interfaces do not add a level to the JSON, so
// it follows a loop of only pointers and interfaces forever. The seen map
// holds each pointer, map, and slice that the walk reached.
func marshalOverflows(v reflect.Value, seen map[visit]bool) bool {
	chain := map[visit]bool{}

	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return false
		}

		if v.Kind() == reflect.Pointer {
			at := visitOf(v)
			if chain[at] {
				return true
			}

			if seen[at] {
				return false
			}

			chain[at] = true
			seen[at] = true
		}

		v = v.Elem()
	}

	if v.Kind() == reflect.Map || v.Kind() == reflect.Slice {
		at := visitOf(v)
		if seen[at] {
			return false
		}

		seen[at] = true
	}

	for child, marshaled := range children(v) {
		if marshaled && marshalOverflows(child, seen) {
			return true
		}
	}

	return false
}

// sprintOverflows reports whether [fmt.Sprint] follows a loop in v until
// the stack overflows. [fmt.Sprint] writes the address of a pointer instead
// of its target, except for a pointer at the top that points to an array, a
// slice, a struct, or a map. So it follows a loop of only maps, slices, and
// the values that hold them. The top parameter reports whether v is the
// argument of the call. The onPath map holds each map and slice that holds
// v.
func sprintOverflows(v reflect.Value, top bool, onPath map[visit]bool) bool {
	if v.Kind() == reflect.Interface {
		v = v.Elem()
	}

	if v.Kind() == reflect.Pointer {
		v = v.Elem()

		// A pointer to a pointer or to an interface prints as an address.
		if !top || v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
			return false
		}
	}

	if v.Kind() == reflect.Map || v.Kind() == reflect.Slice {
		at := visitOf(v)
		if onPath[at] {
			return true
		}

		onPath[at] = true
		defer delete(onPath, at)
	}

	for child := range children(v) {
		if sprintOverflows(child, false, onPath) {
			return true
		}
	}

	return false
}

// children yields each value that v holds directly. Those are the keys and
// the elements of a map, the elements of a slice or an array, and the
// fields of a struct. The second value reports whether [json.Marshal] can
// read the child. It is false only for a struct field that [marshals]
// rejects.
func children(v reflect.Value) iter.Seq2[reflect.Value, bool] {
	return func(yield func(reflect.Value, bool) bool) {
		switch v.Kind() {
		case reflect.Map:
			for key, elem := range v.Seq2() {
				if !yield(key, true) || !yield(elem, true) {
					return
				}
			}

		case reflect.Slice, reflect.Array:
			for i := range v.Len() {
				if !yield(v.Index(i), true) {
					return
				}
			}

		case reflect.Struct:
			for i := range v.NumField() {
				if !yield(v.Field(i), marshals(v.Type().Field(i))) {
					return
				}
			}

		default:
			// A value of any other kind does not hold values directly.
		}
	}
}

// marshals reports whether [json.Marshal] can read the struct field f. It
// skips a field with the tag "-", and an unexported field that is not an
// embedded struct. It reads an embedded struct of an unexported type, because
// the struct can have exported fields. The function does not look for another
// field that has the same JSON name and hides f.
func marshals(f reflect.StructField) bool {
	if f.Tag.Get("json") == "-" {
		return false
	}

	return f.IsExported() || f.Anonymous && unmarshaler.Base(f.Type).Kind() == reflect.Struct
}
