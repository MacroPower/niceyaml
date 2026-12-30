package yamlparse

import (
	"fmt"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
)

// ScalarValue returns the value that a decode of internal/yamldecode into
// an any value reads from the scalar that n holds below its "?", its tags,
// and its anchors. It returns nil for a null. It applies the conversion of
// a tag, so `!!float 100000000` gives a float64 and `!!binary ""` gives a
// []byte. For an integer, the Go type can differ from the type that the
// decode gives, but [fmt.Sprint] prints both alike.
//
// A decode refuses some scalars under their tags, such as "!!int x".
// ScalarValue returns the value of such a scalar without the tag. It
// reports false for a node that does not hold a scalar, such as a
// collection or an alias.
func ScalarValue(n ast.Node) (any, bool) {
	switch nn := n.(type) {
	case *ast.MappingKeyNode:
		return ScalarValue(nn.Value)
	case *ast.AnchorNode:
		return ScalarValue(nn.Value)
	case *ast.TagNode:
		return taggedValue(nn)
	case *ast.NullNode:
		return nil, true
	case *ast.StringNode:
		return nn.Value, true
	case *ast.LiteralNode:
		return nn.Value.Value, true
	case *ast.BoolNode, *ast.IntegerNode, *ast.FloatNode, *ast.InfinityNode, *ast.NanNode:
		if scalar, ok := nn.(ast.ScalarNode); ok {
			return scalar.GetValue(), true
		}
	}

	return nil, false
}

// taggedValue returns the value of the scalar under tag, as [ScalarValue]
// returns it. The tags "!!str" and "!!binary" read a written null, a bool,
// a number, an infinity, or a NaN by its text, as in "~" or "0x1". A null
// that the document leaves out, as in "? !!str", does not have text, and
// "!!str" reads it as the empty string. A "!!" tag under a "%TAG !!"
// directive with a custom prefix reads every null as the empty string. It
// reads every other scalar as the string that [fmt.Sprint] prints for its
// value.
func taggedValue(tag *ast.TagNode) (any, bool) {
	v, ok := ScalarValue(tag.Value)
	if !ok {
		return nil, false
	}

	if tag.Directive != nil && !yamlscan.CoreDirective(tag) {
		return printedValue(v), true
	}

	name := yamlscan.NodeTag(tag)
	if name == token.StringTag || name == token.BinaryTag {
		if text, ok := writtenText(keyContent(tag.Value)); ok {
			v = text
		}
	}

	if name == token.StringTag {
		return printedValue(v), true
	}

	if converted, ok := yamlscan.CoreValue(name, v); ok {
		return converted, true
	}

	return v, true
}

// printedValue returns the string that a tag for strings reads from v, the
// value of a scalar. The string of a null is empty.
func printedValue(v any) string {
	if v == nil {
		return ""
	}

	return fmt.Sprint(v)
}

// writtenText returns the text of n, a null that the document writes, a
// bool, a number, an infinity, or a NaN. It reports false for every other
// node.
func writtenText(n ast.Node) (string, bool) {
	switch nn := n.(type) {
	case *ast.NullNode:
		if nn.Token == nil || nn.Token.Type == token.ImplicitNullType {
			return "", false
		}

		return nn.Token.Value, true

	case *ast.BoolNode, *ast.IntegerNode, *ast.FloatNode, *ast.InfinityNode, *ast.NanNode:
		return nn.GetToken().Value, true
	}

	return "", false
}
