package yamlencode

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
)

// nullKey is the text of the entryKey of a null key. A decode into a map with
// string keys gives a null key this name.
const nullKey = "null"

// entryKey identifies a key among the entries of a mapping. Two keys have
// equal entryKeys when the duplicate-key check of a decode reads them as one.
// That check does not follow an alias, so the key *x equals only another *x.
type entryKey struct {
	// The value of a scalar key, or the text of another key.
	text string
	// Reports whether the key is a scalar.
	isScalar bool
}

// newEntryKey returns the entryKey of key. It looks through the "?", the tags,
// and the anchors of key. A quoted key and a plain key with one value get the
// same entryKey, as "1", 1, and 0x1 do. The tags "!!str" and "!!binary" read
// a scalar by its text, so "!!str 0x1" gets the entryKey of "0x1" in quotes.
func newEntryKey(key ast.Node) entryKey {
	switch n := key.(type) {
	case *ast.MappingKeyNode:
		return newEntryKey(n.Value)

	case *ast.AnchorNode:
		return newEntryKey(n.Value)

	case *ast.TagNode:
		if name := yamlscan.NodeTag(n); name == token.StringTag || name == token.BinaryTag {
			switch content := astnode.Content(n.Value).(type) {
			case *ast.NullNode, *ast.BoolNode, *ast.IntegerNode, *ast.FloatNode, *ast.InfinityNode, *ast.NanNode:
				// The text of a null that the YAML does not write is empty.
				text, _ := astnode.ScalarText(content)

				return entryKey{text: text, isScalar: true}
			}
		}

		return newEntryKey(n.Value)

	case *ast.NullNode:
		return entryKey{text: nullKey, isScalar: true}

	case *ast.BoolNode, *ast.IntegerNode, *ast.FloatNode, *ast.InfinityNode, *ast.NanNode:
		if scalar, ok := n.(ast.ScalarNode); ok {
			return entryKey{text: fmt.Sprint(scalar.GetValue()), isScalar: true}
		}

	case *ast.SequenceNode:
		items := make([]string, 0, len(n.Values))
		for _, value := range n.Values {
			items = append(items, itemKey(value, false))
		}

		return entryKey{text: "[" + strings.Join(items, ", ") + "]"}

	case *ast.MappingNode:
		items := make([]string, 0, len(n.Values))
		for _, entry := range n.Values {
			items = append(items, itemKey(entry, false))
		}

		return entryKey{text: "{" + strings.Join(items, ", ") + "}"}

	case *ast.MappingValueNode:
		return entryKey{text: itemKey(n.Key, true) + ": " + itemKey(n.Value, false)}

	case *ast.MergeKeyNode:
		return entryKey{text: n.Token.Value, isScalar: true}
	}

	if text, ok := stringText(key); ok {
		return entryKey{text: text, isScalar: true}
	}

	return entryKey{text: key.String()}
}

// itemKey returns the text of node, a part of a collection that is a key, in
// the entryKey of that collection. The isKey argument reports whether node is
// the key of an entry in the collection. The text quotes a scalar that a
// reader can take for a part of the collection, such as "a, b". A decode names
// a null in a collection "<nil>", apart from a null key.
func itemKey(node ast.Node, isKey bool) string {
	id := newEntryKey(node)
	if !id.isScalar {
		return id.text
	}

	if _, isNull := astnode.Content(node).(*ast.NullNode); isNull && !isKey && id.text == nullKey {
		return "<nil>"
	}

	if id.text == "" || strings.TrimSpace(id.text) != id.text || strings.ContainsAny(id.text, "[]{},:\"*\n") {
		return strconv.Quote(id.text)
	}

	return id.text
}

// stringText returns the string that node holds, without quotes, and reports
// whether node is a string or a block scalar. A node that the encoder makes
// holds a quoted string with its quotes, and a node of the parser holds it
// without them. The encoder writes a string with a line break as a block
// scalar, so a quote in such a string belongs to its text.
func stringText(node ast.Node) (string, bool) {
	if _, ok := node.(*ast.LiteralNode); ok {
		return astnode.ScalarText(node)
	}

	n, ok := node.(*ast.StringNode)
	if !ok {
		return "", false
	}

	text := n.Value
	if len(text) < 2 || strings.ContainsAny(text, "\n\r") ||
		n.Token.Type == token.SingleQuoteType || n.Token.Type == token.DoubleQuoteType {
		return text, true
	}

	switch text[0] {
	case '"':
		unquoted, err := strconv.Unquote(text)
		if err == nil {
			return unquoted, true
		}

	case '\'':
		return strings.ReplaceAll(text[1:len(text)-1], "''", "'"), true
	}

	return text, true
}

// sameNode reports whether a and b hold the same YAML, so that a decode reads
// one value from both. It compares the tags, the collections, the strings, and
// the text of each other scalar. It does not compare the layout, such as the
// quotes of a string, the indentation, and the flow style. It reports false for
// a node that holds an anchor or an alias, because the place of an alias
// decides what it reads.
func sameNode(a, b ast.Node) bool {
	if key, ok := a.(*ast.MappingKeyNode); ok {
		a = key.Value
	}

	if key, ok := b.(*ast.MappingKeyNode); ok {
		b = key.Value
	}

	if text, ok := stringText(a); ok {
		other, ok := stringText(b)

		return ok && text == other
	}

	switch a := a.(type) {
	case *ast.AnchorNode, *ast.AliasNode:
		return false

	case *ast.TagNode:
		b, ok := b.(*ast.TagNode)

		return ok && a.Start.Value == b.Start.Value && sameNode(a.Value, b.Value)

	case *ast.NullNode:
		// ParseDocument makes a string node of "~" under the tag "!!str".
		return b.Type() == ast.NullType

	case *ast.SequenceNode:
		b, ok := b.(*ast.SequenceNode)

		return ok && slices.EqualFunc(a.Values, b.Values, sameNode)

	case ast.MapNode:
		b, ok := b.(ast.MapNode)

		return ok && sameEntries(a, b)
	}

	return a.Type() == b.Type() && a.GetToken().Value == b.GetToken().Value
}

// sameEntries reports whether a and b hold the same entries in one order, as
// [sameNode] compares them.
func sameEntries(a, b ast.MapNode) bool {
	x, y := a.MapRange(), b.MapRange()
	for x.Next() {
		if !y.Next() || !sameNode(x.Key(), y.Key()) || !sameNode(x.Value(), y.Value()) {
			return false
		}
	}

	return !y.Next()
}
