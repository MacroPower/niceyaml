package astnode

import (
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
)

// Converted returns the value under node as a decode reads it. That is the
// value that [Content] returns, except under a tag that converts a
// collection, as [ConvertsCollection] reports. A decode does not read the
// collection under such a tag as a collection, so Converted returns the
// tag. ConvertsCollection checks only the tag, so Converted also returns
// such a tag over a scalar.
//
// The tag can stand right before a collection, as in "!!str {a: 1}" or "&k
// !!str {a: 1}". It can also stand before the anchor of a collection, as
// in "!!str &k {a: 1}", or on an alias of one, as in "!!str *k". A caller
// reads the tag as a scalar. So it does not pass the tag to [Content] or
// [Entries], which look through it. A `<<` merge key reads its mappings
// through every tag, so a lookup of merge sources reads them with Content.
func Converted(node ast.Node) ast.Node {
	for !IsNil(node) {
		switch n := node.(type) {
		case *ast.DocumentNode:
			node = n.Body
		case *ast.AnchorNode:
			node = n.Value
		case *ast.TagNode:
			if ConvertsCollection(n) {
				return n
			}

			node = n.Value

		case *ast.MappingKeyNode:
			node = n.Value
		default:
			return node
		}
	}

	return nil
}

// ConvertsCollection reports whether the go-yaml decoder does not read a
// collection under tag as a collection. The decoder refuses a collection
// under a scalar tag such as !!str, !!null, or !!int. It reads a
// collection under a local tag such as !t as that collection.
// ConvertsCollection asks the decoder, through a decode of an empty
// mapping under the tag.
func ConvertsCollection(tag *ast.TagNode) bool {
	if tag == nil || tag.Start == nil {
		return false
	}

	empty, ok := probeTag(tag)
	_, mapping := empty.(map[string]any)

	return !ok || !mapping
}

// probeTag returns what the go-yaml decoder reads for an empty mapping
// under a copy of tag. It reports false when the decode fails.
func probeTag(tag *ast.TagNode) (any, bool) {
	probe := *tag
	probe.Value = ast.Mapping(token.New("{", "{", &token.Position{}), true)

	var v any

	err := NodeToValue(&probe, &v)

	return v, err == nil
}

// WrittenNullValue returns a copy of the value of tag in which a written
// null becomes a string node of its text. It reports true only when tag is
// the "!!str" or the "!!binary" tag of the YAML core schema over a written
// null. Anchors can stand between the tag and the null. For any other tag,
// WrittenNullValue returns nil and false. The null that the parser puts
// where the text does not write a value, as in "!!str" alone, is not a
// written null.
//
// A decode reads a written null under these tags by its text. So "!!str ~"
// reads "~", and "!!binary NULL" reads the bytes that "NULL" spells in
// base64. The go-yaml printer writes every null node as "null", which
// reads back as "null". But it writes the string node by its text. The
// string node keeps the token of the null.
//
// The copy does not share a node that it changes with tag, so
// WrittenNullValue does not change tag.
func WrittenNullValue(tag *ast.TagNode) (ast.Node, bool) {
	if tag == nil || tag.Directive != nil && !yamlscan.CoreDirective(tag) {
		return nil, false
	}

	switch yamlscan.NodeTag(tag) {
	case token.StringTag, token.BinaryTag:
	default:
		return nil, false
	}

	return writtenNullText(tag.Value)
}

// writtenNullText returns a copy of node as [WrittenNullValue] returns the
// value of its tag.
func writtenNullText(node ast.Node) (ast.Node, bool) {
	switch n := node.(type) {
	case *ast.AnchorNode:
		value, ok := writtenNullText(n.Value)
		if !ok {
			return nil, false
		}

		c := *n
		c.Value = value

		return &c, true

	case *ast.NullNode:
		if n.Token == nil || n.Token.Type == token.ImplicitNullType {
			return nil, false
		}

		return &ast.StringNode{BaseNode: n.BaseNode, Token: n.Token, Value: n.Token.Value}, true
	}

	return nil, false
}
