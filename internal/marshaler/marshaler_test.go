package marshaler_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/niceyaml/internal/marshaler"
	"go.jacobcolvin.com/niceyaml/internal/yamlencode"
)

// refusedValue is a type that [TestRefuseValue] registers with
// [marshaler.RefuseValue].
type refusedValue struct {
	text string
}

func (v *refusedValue) MarshalYAML() (any, error) { return v.text, nil }

func TestRefuseValue(t *testing.T) {
	t.Parallel()

	marshaler.RefuseValue[refusedValue]()

	held := []refusedValue{{text: "a"}}

	_, err := yamlencode.MarshalWithOptions(held, marshaler.Refusals()...)
	require.EqualError(t, err, "the type marshaler_test.refusedValue does not encode without a pointer: "+
		"hold a value of type *marshaler_test.refusedValue instead")

	own := marshaler.Options{}.With(reflect.TypeFor[refusedValue](), nil,
		func(marshaler.ValueEncoder) []yamlencode.EncodeOption {
			return []yamlencode.EncodeOption{yamlencode.CustomMarshalerContext(
				func(context.Context, refusedValue) ([]byte, error) { return []byte("own"), nil },
			)}
		})

	got, err := yamlencode.MarshalWithOptions(held, append(marshaler.Refusals(), own.YAMLOptions(nil)...)...)
	require.NoError(t, err)
	assert.Equal(t, "- own\n", string(got), "a function of the options replaces the refusal")
}
