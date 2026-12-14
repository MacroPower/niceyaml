package astnode

import (
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"
)

// Converted returns the value under node as a decode reads it. That is the
// value that [Content] returns, except under a tag that converts a
// collection, as [ConvertsCollection] reports. A decode does not read the
// collection under such a tag as a collection, so Converted returns the
// tag. The parser takes such a tag right before a collection, as in
// "!!str {a: 1}" or "&k !!str {a: 1}", and before the anchor of one, as in
// "!!str &k {a: 1}". It also takes one on an alias of a collection, as in
// "!!str *k". A caller reads the tag as a scalar and does not look through
// it, as [Content] and [Entries] do. A `<<` merge key reads its mappings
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
// under a scalar tag such as !!str, !!null, or !!int, but a local tag such
// as !t reads it as the collection. The decoder answers from its decode of
// an empty mapping under the tag.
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
