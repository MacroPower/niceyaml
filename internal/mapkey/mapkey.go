// Package mapkey names the keys of the mappings of a YAML document as
// niceyaml's decode into an any value names them.
//
// The decoder names an entry by the value that it decodes for the key. The
// name is the string of a string, "null" for a null, and the print of any
// other value, such as "map[a:1]" for a mapping. A decode into a Go map
// type can name a key differently. For example, a decode of "~: 1" into
// map[string]any gives the key "".
//
// A key without an alias does not read an anchor, so its decode does not
// depend on its place. Scalar keys of one text therefore share one decode,
// as [Plain] describes.
//
// An alias in a key reads the anchor that
// [go.jacobcolvin.com/niceyaml/paths.Resolver] binds it to. Niceyaml's
// decode reads each alias that way, through the decode tree of the
// document. An alias inside the value of the anchor that it reads gives
// null.
//
// The binding of an alias does not depend on where a decode reads the key.
// A key that a `<<` merge key brings in therefore reads the same anchors as
// at its own place. The decoder of go-yaml binds the aliases in such a key
// again at the merge key. In this document, niceyaml names the key of m
// "null", and go-yaml names it "map[null:1]":
//
//	b: &b {*b : 1}
//	m: {<<: *b}
//
// The decoder of go-yaml also binds some reused anchor names differently,
// as the documentation of the paths package describes.
//
// A [Keys] has the decoder ask a [Resolver] for the node that each alias of
// a key reads, as niceyaml's decode does. A `<<` merge key can bring in a
// key of a reference document. The aliases of such a key read only the
// anchors of the reference documents. A key does not decode when the
// decoder panics on it.
//
// [Keys.ValueOf] decodes a node from outside the document. The aliases of
// that node read the anchors inside it and those of the reference
// documents.
package mapkey

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/internal/yamldecode"
)

// Resolver returns the node that alias reads, as [yamldecode.ResolveAlias]
// takes it. It reports false for an alias that does not read a node.
type Resolver func(alias *ast.AliasNode) (ast.Node, bool)

// Keys names the keys of one parse of a document. It keeps the decode of
// each key that it reads, so a parse decodes each key once. A Keys is not
// safe for concurrent use.
//
// Create instances with [NewKeys].
type Keys struct {
	// The resolver of the aliases in the keys that a decode of the document
	// reads, or nil.
	resolve Resolver
	// The resolver that [Keys.ValueOf] asks for the anchors of the reference
	// documents, or nil.
	refs Resolver
	// The decodes of the scalar keys without an alias. Other Keys can share
	// them through [Keys.Share].
	plain *Plain
	// The decode of each key that plain does not keep, by its node. Such a
	// key holds an alias, is not a scalar, or has a tag that names a
	// directive.
	nodes map[ast.Node]result
}

// Plain holds the decodes of scalar keys and scalar values that do not hold
// an alias. Two keys share a decode when they have the same tags, the same
// kind of scalar, and the same text. Two values share one in the same way.
//
// A scalar without an alias does not read an anchor. Its decode therefore
// does not depend on the parse that holds it, and the [Keys] of several
// parses of a document can share one Plain. A scalar whose tag names a
// directive of its document decodes by that directive, so a Plain does not
// keep its decode. A Plain is not safe for concurrent use.
//
// Create instances with [NewPlain].
type Plain struct {
	// The decoder of the keys without an alias, or nil before the first
	// decode. It does not have a resolver, because such keys do not need
	// one.
	dec *yamldecode.Decoder
	// The decode of each scalar key, by its text.
	texts map[scalarKey]result
	// The value that a decode into any reads from each scalar value that
	// decodes, by its text.
	values map[scalarKey]any
}

// NewPlain creates a new [*Plain].
func NewPlain() *Plain {
	return &Plain{texts: make(map[scalarKey]result), values: make(map[scalarKey]any)}
}

// Value returns the value that a decode into any reads from node, a value
// without an alias. When that decode fails, Value returns its error, as
// [astnode.NodeToValue] gives it.
//
// The Plain keeps the value of each scalar that decodes. Value decodes a
// scalar whose tag names a directive of its document on each call. It does
// the same for a node that does not hold a scalar. A nil Plain does not
// keep any value.
func (p *Plain) Value(node ast.Node) (any, error) {
	text, scalar := textOf(node)
	kept := p != nil && scalar && !text.directive()

	if kept {
		if v, ok := p.values[text]; ok {
			return v, nil
		}
	}

	var v any

	err := astnode.NodeToValue(node, &v, yamldecode.AllowDuplicateMapKey())
	if err == nil && kept {
		p.values[text] = v
	}

	return v, err
}

// key returns the decode of key, a scalar key without an alias whose text
// is text.
func (p *Plain) key(key ast.Node, text scalarKey) result {
	if got, ok := p.texts[text]; ok {
		return got
	}

	if p.dec == nil {
		p.dec = newDecoder()
	}

	got := decoded(decodeKey(p.dec, key))
	p.texts[text] = got

	return got
}

// result holds the name that a decode gives a key, and whether the key
// decodes.
type result struct {
	key string
	ok  bool
}

// decoded returns the result of a decode that returned the name k and err.
func decoded(k string, err error) result {
	return result{key: k, ok: err == nil}
}

// NewKeys creates a new [*Keys] of a document.
//
// [Keys.Key] asks resolve for the node of each alias. The resolver must
// bind every alias that a decode of the document reads, as niceyaml's
// decode binds it. Those aliases include the ones that read a reference
// document. With a nil resolve, a key that holds an alias does not decode.
//
// Only [Keys.ValueOf] asks refs, which binds an alias by its name to an
// anchor of the reference documents. With a nil refs, the aliases of a node
// that ValueOf decodes read only the anchors inside the node.
func NewKeys(resolve, refs Resolver) *Keys {
	return &Keys{
		resolve: resolve,
		refs:    refs,
		plain:   NewPlain(),
		nodes:   make(map[ast.Node]result),
	}
}

// Share has r use p in place of its own [Plain]. From then on, r reads and
// keeps the decodes of its scalar keys without an alias in p.
func (r *Keys) Share(p *Plain) {
	r.plain = p
}

// Plain returns the [*Plain] that holds the decodes of the scalar keys of
// r.
func (r *Keys) Plain() *Plain {
	return r.plain
}

// Key returns the name that a decode into any gives the entry whose key
// node is key. A decode of the document must read that node. The node can
// lie in a reference document, and its aliases then read only the anchors
// of the reference documents. Key reports false for a key that does not
// decode, such as an alias that does not find an anchor.
func (r *Keys) Key(key ast.Node) (string, bool) {
	got := r.key(key)

	return got.key, got.ok
}

// key returns the decode of key, as [Keys.Key] describes.
func (r *Keys) key(key ast.Node) result {
	if astnode.IsNil(key) {
		return result{}
	}

	if !HoldsAlias(key) {
		return r.plainKey(key)
	}

	if got, ok := r.nodes[key]; ok {
		return got
	}

	got := r.resolvedKey(key)
	r.nodes[key] = got

	return got
}

// ValueOf returns the value that a decode into any reads from node, a node
// outside the document.
//
// An alias of node reads the last anchor of its name before it inside node.
// The decode fails when node holds such an anchor only after the alias.
// When node does not hold an anchor of the name, the alias reads the anchor
// of that name in the reference documents.
//
// ValueOf returns the error of a decode that fails. When the decoder
// panics, it returns an [*astnode.PanicError].
func (r *Keys) ValueOf(node ast.Node) (any, error) {
	var v any

	err := astnode.DecodeNode(r.outside(node), node, &v)

	return v, err //nolint:wrapcheck // The caller names the node.
}

// outside returns a decoder for node, a node outside the document. The
// decoder binds each alias of node as [Keys.ValueOf] describes. Where a tag
// comes before the anchor, as in "!!str &k 5", the alias reads the tag
// right above the anchor, as [yamldecode.ResolveAlias] requires.
func (r *Keys) outside(node ast.Node) *yamldecode.Decoder {
	own := map[string]bool{}

	for _, name := range anchorNames(node) {
		own[name] = true
	}

	last := map[string]ast.Node{}
	bound := map[*ast.AliasNode]ast.Node{}
	holders := map[*ast.AnchorNode]*ast.TagNode{}

	// The walk visits a tag before the anchor right below it.
	astnode.Inspect(node, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.TagNode:
			if anchor, ok := n.Value.(*ast.AnchorNode); ok {
				holders[anchor] = n
			}

		case *ast.AnchorNode:
			if name, ok := astnode.Name(n.Name); ok {
				last[name] = n.Value
				if tag, held := holders[n]; held {
					last[name] = tag
				}
			}

		case *ast.AliasNode:
			if name, ok := astnode.Name(n.Value); ok && last[name] != nil {
				bound[n] = last[name]
			}
		}

		return true
	})

	resolve := func(alias *ast.AliasNode) (ast.Node, bool) {
		if value, ok := bound[alias]; ok {
			return value, true
		}

		if name, ok := astnode.Name(alias.Value); r.refs == nil || ok && own[name] {
			return nil, false
		}

		return r.refs(alias)
	}

	return newDecoder(yamldecode.ResolveAlias(resolve))
}

// plainKey returns the decode of key, a key without an alias.
func (r *Keys) plainKey(key ast.Node) result {
	text, scalar := textOf(key)
	if scalar && !text.directive() {
		return r.plain.key(key, text)
	}

	if got, ok := r.nodes[key]; ok {
		return got
	}

	if r.plain.dec == nil {
		r.plain.dec = newDecoder()
	}

	got := decoded(decodeKey(r.plain.dec, key))
	r.nodes[key] = got

	return got
}

// resolvedKey returns the decode of key, a key that holds an alias. The
// resolver of r binds each alias. Without a resolver, the key does not
// decode.
func (r *Keys) resolvedKey(key ast.Node) result {
	if r.resolve == nil {
		return result{}
	}

	dec := newDecoder(yamldecode.ResolveAlias(r.resolve))

	return decoded(decodeKey(dec, key))
}

// StringOf returns the string that niceyaml's decoder reads from node into
// a string, under the tags of node. For example, the number 2 reads as "2".
// StringOf reports false when the decoder reads node as null, as it reads
// "!!null x". It returns the error of a decode that fails. A mapping and a
// !!timestamp do not decode into a string, for example.
func StringOf(node ast.Node) (string, bool, error) {
	var v any

	err := astnode.NodeToValue(node, &v)
	if err != nil || v == nil {
		return "", false, err
	}

	var s string

	err = astnode.NodeToValue(node, &s)
	if err != nil {
		return "", false, err
	}

	return s, true, nil
}

// newDecoder creates a new [*yamldecode.Decoder] with opts that allows
// duplicate keys. A key can be a mapping that holds two keys of one name.
// When the Source of the document does not allow such a key, the decode of
// the document refuses it. So a [Keys] names the key and does not refuse
// it.
func newDecoder(opts ...yamldecode.DecodeOption) *yamldecode.Decoder {
	return yamldecode.NewDecoder(&bytes.Buffer{}, append(opts, yamldecode.AllowDuplicateMapKey())...)
}

// decodeKey returns the name that dec gives key. It decodes a mapping of
// key to null, and the name is the key of the one entry that the decode
// gives.
func decodeKey(dec *yamldecode.Decoder, key ast.Node) (string, error) {
	mk, ok := key.(ast.MapKeyNode)
	if !ok {
		explicit := ast.MappingKey(token.New("?", "?", &token.Position{}))
		explicit.Value = key
		mk = explicit
	}

	var v any

	err := astnode.DecodeNode(dec, ast.MappingValue(colon, mk, null), &v)
	if err != nil {
		return "", fmt.Errorf("decode the key: %w", err)
	}

	m, ok := v.(map[string]any)
	if !ok || len(m) != 1 {
		return "", fmt.Errorf("%w: %T", errNotKey, v)
	}

	for k := range m {
		return k, nil
	}

	return "", errNotKey
}

var (
	// The error of a node that does not decode as a key.
	errNotKey = errors.New("not a key")

	// The ":" and the null value of the mapping that [decodeKey] decodes.
	// The decoder does not write to the nodes that it reads, so all decodes
	// share them.
	colon = token.New(":", ":", &token.Position{})
	null  = ast.Null(token.New("null", "null", &token.Position{}))
)

// NewAlias creates a new [*ast.AliasNode] that refers to the anchor of the
// given name.
func NewAlias(name string) *ast.AliasNode {
	pos := &token.Position{}
	alias := ast.Alias(token.New("*", "*", pos))
	alias.Value = ast.String(&token.Token{Type: token.StringType, Value: name, Origin: name, Position: pos})

	return alias
}

// HoldsAlias reports whether node is an alias or holds one at any depth.
func HoldsAlias(node ast.Node) bool {
	for {
		switch x := node.(type) {
		case *ast.MappingKeyNode:
			node = x.Value
		case *ast.AnchorNode:
			node = x.Value
		case *ast.TagNode:
			node = x.Value
		case *ast.AliasNode:
			return true
		case *ast.MappingNode, *ast.MappingValueNode, *ast.SequenceNode:
			found := false

			astnode.Inspect(x, func(n ast.Node) bool {
				_, alias := n.(*ast.AliasNode)
				found = found || alias

				return !found
			})

			return found

		default:
			return false
		}
	}
}

// anchorNames returns the name of each anchor in the tree of node.
func anchorNames(node ast.Node) []string {
	var names []string

	astnode.Inspect(node, func(n ast.Node) bool {
		if anchor, ok := n.(*ast.AnchorNode); ok {
			if name, ok := astnode.Name(anchor.Name); ok {
				names = append(names, name)
			}
		}

		return true
	})

	return names
}

// scalarKey identifies a scalar key or a scalar value by what its decode
// reads. It holds the text of the tags, then the kind of the scalar, and
// then the text of the scalar. It leaves out the anchors.
type scalarKey [3]string

// directive reports whether a tag of k names a directive of its document.
func (k scalarKey) directive() bool {
	return strings.Contains(k[0], directiveMark)
}

// directiveMark follows the text of each tag in a [scalarKey] that names a
// directive of its document.
const directiveMark = " %"

// textOf returns the [scalarKey] of key. It reports false for a key that
// does not hold a scalar, such as an alias or a mapping.
func textOf(key ast.Node) (scalarKey, bool) {
	var (
		k    scalarKey
		tags strings.Builder
		text string
	)

	node := key

	for {
		switch x := node.(type) {
		case *ast.MappingKeyNode:
			node = x.Value

			continue

		case *ast.AnchorNode:
			node = x.Value

			continue

		case *ast.TagNode:
			if x == nil || x.Start == nil {
				return k, false
			}

			tags.WriteString(x.Start.Value)

			if x.Directive != nil {
				tags.WriteString(directiveMark)
			}

			tags.WriteByte(0)

			node = x.Value

			continue

		case *ast.StringNode:
			if x == nil {
				return k, false
			}

			text = x.Value

		case *ast.LiteralNode:
			if x == nil || x.Value == nil {
				return k, false
			}

			text = x.Value.Value

		case *ast.NullNode, *ast.BoolNode, *ast.IntegerNode, *ast.FloatNode, *ast.InfinityNode, *ast.NanNode:
			tk := astnode.Token(x)
			if tk == nil {
				return k, false
			}

			text = tk.Value

		default:
			return k, false
		}

		return scalarKey{tags.String(), node.Type().String(), text}, true
	}
}
