// The functions of this file are copies of functions in go-yaml's yaml.go.
// They run the encoder of this package in place of go-yaml's.

package yamlencode

import (
	"bytes"
	"context"

	"github.com/goccy/go-yaml/ast"
)

// Marshal serializes the value provided into a YAML document. The
// structure of the generated document reflects the structure of the value
// itself. Marshal accepts maps and pointers, such as pointers to a struct,
// a string, or an int, as the in value.
//
// See the documentation of go-yaml's Marshal for the struct tags and their
// options.
func Marshal(v interface{}) ([]byte, error) {
	return MarshalWithOptions(v)
}

// MarshalWithOptions serializes the value provided into a YAML document
// with EncodeOptions.
func MarshalWithOptions(v interface{}, opts ...EncodeOption) ([]byte, error) {
	return MarshalContext(context.Background(), v, opts...)
}

// MarshalContext serializes the value provided into a YAML document with
// context.Context and EncodeOptions.
func MarshalContext(ctx context.Context, v interface{}, opts ...EncodeOption) ([]byte, error) {
	var buf bytes.Buffer
	if err := NewEncoder(&buf, opts...).EncodeContext(ctx, v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ValueToNode convert from value to ast.Node.
func ValueToNode(v interface{}, opts ...EncodeOption) (ast.Node, error) {
	var buf bytes.Buffer
	node, err := NewEncoder(&buf, opts...).EncodeToNode(v)
	if err != nil {
		return nil, err
	}
	return node, nil
}
