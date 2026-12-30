package astnode

import (
	"fmt"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"

	"go.jacobcolvin.com/niceyaml/internal/yamldecode"
)

// PanicError is the error that a function of this package returns when the
// decoder panics on a node.
type PanicError struct {
	// Value is the value of the panic.
	Value any
}

// Error names the decoder of go-yaml and the value of the panic.
func (e *PanicError) Error() string {
	return fmt.Sprintf("go-yaml's decoder panicked: %v", e.Value)
}

// DecodeNode decodes node into v with dec, as
// [yamldecode.Decoder.DecodeFromNode] does. When the decoder panics,
// DecodeNode returns a [*PanicError].
func DecodeNode(dec *yamldecode.Decoder, node ast.Node, v any) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = &PanicError{Value: p}
		}
	}()

	return dec.DecodeFromNode(node, v) //nolint:wrapcheck // The caller names the node.
}

// NodeToValue decodes node into v with the decoder of niceyaml, as
// [yamldecode.NodeToValue] does. When the decoder panics, NodeToValue
// returns a [*PanicError].
func NodeToValue(node ast.Node, v any, opts ...yamldecode.DecodeOption) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = &PanicError{Value: p}
		}
	}()

	return yamldecode.NodeToValue(node, v, opts...) //nolint:wrapcheck // The caller names the node.
}

// StockNodeToValue decodes node into v with go-yaml's own decoder, as
// [yaml.NodeToValue] does. The value is the one that a program reads when
// it decodes with go-yaml. So the decode calls the functions that
// [yaml.RegisterCustomUnmarshaler] registers. When the decoder panics,
// StockNodeToValue returns a [*PanicError].
func StockNodeToValue(node ast.Node, v any) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = &PanicError{Value: p}
		}
	}()

	return yaml.NodeToValue(node, v) //nolint:wrapcheck // The caller names the node.
}
