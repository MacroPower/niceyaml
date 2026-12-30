package yamltest

import (
	"math"
	"reflect"
	"slices"
	"time"
)

// SameValue reports whether x and y, two values that a decode returned, hold
// the same content. It compares them as [reflect.DeepEqual] does, but two
// NaN floats match. A nil slice or map thus differs from an empty one, and
// an int differs from a uint64 of the same value.
//
// Pointers match when the values that they point to match. SameValue does
// not return for a value that holds itself. A map with a NaN key does not
// match any map.
func SameValue(x, y any) bool {
	return sameReflected(reflect.ValueOf(x), reflect.ValueOf(y))
}

// sameReflected reports whether x and y match, as [SameValue] compares
// them.
func sameReflected(x, y reflect.Value) bool {
	if !x.IsValid() || !y.IsValid() {
		return x.IsValid() == y.IsValid()
	}

	if x.Type() != y.Type() {
		return false
	}

	switch x.Kind() {
	case reflect.Float32, reflect.Float64:
		return x.Float() == y.Float() || math.IsNaN(x.Float()) && math.IsNaN(y.Float())

	case reflect.Interface, reflect.Pointer:
		if x.IsNil() || y.IsNil() {
			return x.IsNil() == y.IsNil()
		}

		return sameReflected(x.Elem(), y.Elem())

	case reflect.Slice, reflect.Array:
		if x.Kind() == reflect.Slice && x.IsNil() != y.IsNil() || x.Len() != y.Len() {
			return false
		}

		for i := range x.Len() {
			if !sameReflected(x.Index(i), y.Index(i)) {
				return false
			}
		}

		return true

	case reflect.Map:
		if x.IsNil() != y.IsNil() || x.Len() != y.Len() {
			return false
		}

		for _, k := range x.MapKeys() {
			if v := y.MapIndex(k); !v.IsValid() || !sameReflected(x.MapIndex(k), v) {
				return false
			}
		}

		return true

	case reflect.Struct:
		for i := range x.NumField() {
			if !sameReflected(x.Field(i), y.Field(i)) {
				return false
			}
		}

		return true

	default:
		return x.Equal(y)
	}
}

// HoldsBytesOrTime reports whether v, a value of a decode into any, is or
// holds a []byte or a [time.Time]. An encode writes each []byte as a
// sequence of numbers and each [time.Time] as a string, so neither reads
// back as itself. A test of a round trip skips such a value.
func HoldsBytesOrTime(v any) bool {
	switch x := v.(type) {
	case []byte, time.Time:
		return true

	case []any:
		return slices.ContainsFunc(x, HoldsBytesOrTime)

	case map[string]any:
		for _, e := range x {
			if HoldsBytesOrTime(e) {
				return true
			}
		}
	}

	return false
}
