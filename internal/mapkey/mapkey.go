// Package mapkey names the keys of the mappings of a YAML document as
// niceyaml's decode names them in a decode into a map.
//
// The decoder names an entry by the value that it decodes for the key.
// That name is the string of a string, "null" for a null, and the print of
// any other value, such as "map[a:1]" for a mapping. A key without an
// alias does not read an anchor, so its decode does not depend on its
// place. The keys of one text share their decodes.
//
// An alias in a key reads the anchor that
// [go.jacobcolvin.com/niceyaml/paths.Resolver] binds it to. The decode of
// niceyaml reads each alias that way, through the decode tree of the
// document. An alias inside the value of the anchor that it reads reads
// null. The binding of an alias does not depend on where a decode reads
// the key. So a key that a `<<` merge key brings in reads the anchors that
// it reads at its own place. The decoder of go-yaml binds some reused
// anchor names otherwise, as the documentation of the paths package
// describes. In "b: &b {*b : 1}" and "m: {<<: *b}", niceyaml names the key
// of m "null", and go-yaml names it "map[null:1]".
//
// A [Keys] has the go-yaml decoder ask a [Resolver] for the node that each
// alias of a key reads, as niceyaml's decode does. A `<<` merge key can
// bring in a key of a reference document. Such a key reads the anchors of
// the reference documents alone, as the decode reads the anchor that holds
// it. [Keys.ValueOf] decodes a node from outside the document. The aliases
// of that node read the anchors inside it and those of the reference
// documents. A panic of the decoder on a key makes the key one that does
// not decode.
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
	// The resolver of the aliases of the document, and the resolver of the
	// aliases to the reference documents of its Source.
	resolve Resolver
	refs    Resolver
	// The decodes of the scalar keys without an alias, which [Keys.Share]
	// can give other Keys too.
	plain *Plain
	// The decode of each key without an alias that is not a scalar, and of
	// each key that holds an alias, by its node.
	nodes map[ast.Node]result
}

// Plain holds the decodes of the scalar keys without an alias, by their
// text. Such a key does not read an anchor. So its decode does not depend
// on the parse that holds it, and the [Keys] of several parses of a
// document can share one Plain. A key whose tag names a directive of its
// document decodes by that directive, so each parse keeps its own decode
// of such a key. A Plain is not safe for concurrent use.
//
// Create instances with [NewPlain].
type Plain struct {
	// The decoder of the keys, which does not read an anchor.
	dec   *yamldecode.Decoder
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
// without an alias, or the error of that decode, as [astnode.NodeToValue]
// gives it. A scalar without an alias does not read an anchor. So its
// decode does not depend on the parse that holds it, as for a key, and p
// keeps the value of each scalar that decodes. A scalar whose tag names a
// directive of its document decodes on each call, and so does a node that
// does not hold a scalar. A nil Plain does not keep any value.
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

// result is the key that a decode names and whether the key decodes.
type result struct {
	key string
	ok  bool
}

// decoded returns the result of a decode of a key that gave k and err.
func decoded(k string, err error) result {
	return result{key: k, ok: err == nil}
}

// NewKeys creates a new [*Keys] of a document. The argument resolve binds
// the aliases that a decode of the document reads, as niceyaml's decode
// binds them. The argument refs binds an alias by its name to an anchor of
// the reference documents. With a nil resolve, a key that holds an alias
// does not decode. A nil refs does not read any reference document.
func NewKeys(resolve, refs Resolver) *Keys {
	return &Keys{
		resolve: resolve,
		refs:    refs,
		plain:   NewPlain(),
		nodes:   make(map[ast.Node]result),
	}
}

// Share makes r read and keep the decodes of its scalar keys without an
// alias in p, as [Plain] describes, in place of a Plain of its own.
func (r *Keys) Share(p *Plain) {
	r.plain = p
}

// Plain returns the [*Plain] that r reads and keeps its decodes in.
func (r *Keys) Plain() *Plain {
	return r.plain
}

// Key returns the key that a decode into a map gives an entry whose key
// node is key, a node that a decode of the document reads. That node can
// lie in a reference document, whose aliases read the anchors of the
// reference documents alone. Key reports false for a key that does not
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

// ValueOf returns what a decode into any reads for node, a node outside
// the document. An alias of node reads the last anchor of its name before
// it inside node. An alias whose name does not name any anchor inside node
// reads the anchor of that name in the reference documents. ValueOf
// returns the error of a decode that fails, and a panic of the decoder
// comes back as an [*astnode.PanicError].
func (r *Keys) ValueOf(node ast.Node) (any, error) {
	var v any

	err := astnode.DecodeNode(r.outside(node), node, &v)

	return v, err //nolint:wrapcheck // The caller names the node.
}

// outside returns a decoder for node, a node outside the document. An
// alias of the name of an anchor inside node reads the last such anchor
// before the alias in the text. Any other alias reads the anchor of its
// name in the reference documents. Where a tag comes before the anchor, as
// in "!!str &k 5", the alias reads the tag right above the anchor, as
// [yamldecode.ResolveAlias] binds it.
func (r *Keys) outside(node ast.Node) *yamldecode.Decoder {
	if r.refs == nil {
		return newDecoder()
	}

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

		if name, ok := astnode.Name(alias.Value); ok && own[name] {
			return nil, false
		}

		return r.refs(alias)
	}

	return newDecoder(yamldecode.ResolveAlias(resolve))
}

// plainKey returns the key of key, a key without an alias, which does not
// read an anchor.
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

// resolvedKey decodes key, a key that holds an alias, as niceyaml's decode
// reads it, with each alias bound by the resolver of r.
func (r *Keys) resolvedKey(key ast.Node) result {
	if r.resolve == nil {
		return result{}
	}

	dec := newDecoder(yamldecode.ResolveAlias(r.resolve))

	return decoded(decodeKey(dec, key))
}

// StringOf returns the string that go-yaml's decoder reads from node into
// a string, under the tags of node. It reports false when the decoder
// reads node as null. So "!!null x" reads as null, and the number 2 reads
// "2". It returns the error of a decode that does not read a string, such
// as the decode of a mapping or of a timestamp.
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

// newDecoder creates a decoder of keys with opts. The decoder allows
// duplicate keys. The decode of the document has already refused a key
// that holds two keys of one name when its Source does not allow them. So
// a Keys only names keys and never refuses one.
func newDecoder(opts ...yamldecode.DecodeOption) *yamldecode.Decoder {
	return yamldecode.NewDecoder(&bytes.Buffer{}, append(opts, yamldecode.AllowDuplicateMapKey())...)
}

// decodeKey decodes a mapping of key to null with dec, and returns the key
// of the entry of the decode.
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

	// The ":" and the null value of the mapping of each decode of a key.
	// The decoder does not write to the nodes that it reads, so the
	// decodes share them.
	colon = token.New(":", ":", &token.Position{})
	null  = ast.Null(token.New("null", "null", &token.Position{}))
)

// NewAlias returns an alias of the anchor name.
func NewAlias(name string) *ast.AliasNode {
	pos := &token.Position{}
	alias := ast.Alias(token.New("*", "*", pos))
	alias.Value = ast.String(&token.Token{Type: token.StringType, Value: name, Origin: name, Position: pos})

	return alias
}

// HoldsAlias reports whether an alias lies under node.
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

// anchorNames returns the names of the anchors under node.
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

// scalarKey is what the decode of a scalar key reads. It holds the text of
// each tag on the key, then the kind and the text of the scalar under its
// tags and its anchors.
type scalarKey [3]string

// directive reports whether a tag of k names a directive of its document.
func (k scalarKey) directive() bool {
	return strings.Contains(k[0], directiveMark)
}

// directiveMark follows the text of a tag of a [scalarKey] that names a
// directive.
const directiveMark = " %"

// textOf returns the [scalarKey] of key. It reports false for a key that
// does not hold a scalar.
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
