package yamlencode

import (
	"context"
	"fmt"
	"reflect"
)

// RefuseValue returns an option that makes the encoder fail at a value of
// type T that is not behind a pointer. The error tells the program to hold a
// pointer to T. The zero T is an exception and encodes as null, because a
// decode leaves it in a field whose key the document does not hold.
//
// A later option of [CustomMarshalerContext] for T replaces the refusal.
//
// The encoder omits a T by an omitempty or an omitzero option only when the T
// is the zero value. A struct of any other type that has neither an exported
// field nor an IsZero method does not get this check, so these options omit it
// whatever it holds.
func RefuseValue[T any]() EncodeOption {
	t := reflect.TypeFor[T]()

	return func(e *Encoder) error {
		if e.refusedValues == nil {
			e.refusedValues = make(map[reflect.Type]struct{})
		}

		e.refusedValues[t] = struct{}{}

		return CustomMarshalerContext(func(_ context.Context, v T) ([]byte, error) {
			if reflect.ValueOf(&v).Elem().IsZero() {
				return []byte("null"), nil
			}

			return nil, fmt.Errorf("the type %v does not encode without a pointer: "+
				"hold a value of type *%v instead", t, t)
		})(e)
	}
}

// refusesValue reports whether t is a type of [RefuseValue].
func (e *Encoder) refusesValue(t reflect.Type) bool {
	_, ok := e.refusedValues[t]

	return ok
}
