// Package astnode holds the nil and wrapper rules for go-yaml abstract
// syntax tree (AST) nodes. It also holds the rule for which document
// bodies hold a value and the rule for which token a path to a node points
// at.
//
// A tree built by hand might hold a typed nil behind a non-nil [ast.Node],
// where the parser always puts a node. Code that walks a tree calls
// [IsNil] rather than comparing a node with nil. It calls [Content] to
// reach the value behind a document, an anchor, a tag, or the `?` of an
// explicit key. Every walk then agrees on what a node holds.
//
//	if m, ok := astnode.Content(node).(*ast.MappingNode); ok {
//		// node is a mapping, or wraps one.
//	}
//
// The parser gives some documents a body that does not hold a value. Such
// a document is empty or holds only comments, only a directive, or only
// whitespace. Code that reads a document checks its body with
// [HasContent], so a decode and a path lookup agree on which documents are
// empty.
//
// A path points at one token of the document. [PathToken] returns that
// token for the node that the path selects and the [Parent] that holds the
// node. A scalar is its own token, and a value that holds a tag alone
// points at its tag.
//
// Mappings and sequences can span many lines, so each of them points at
// the token that introduces it. For the value of an entry, that token is
// the key of the entry. For an element of a block sequence, it is the "-"
// of the element. Any other mapping or sequence points into itself, at its
// opening bracket, its first key, or its first element.
//
// Code that reaches a node without a path also calls PathToken to point at
// it. So the node has the same place with a path and without one.
//
// Code walks a tree with [Inspect], which skips the typed nils that a
// hand-built tree might hold. [ExtentOf] returns the offsets that a node
// spans, and [Bounds] returns the tokens at its ends. Both count the token
// that closes a flow collection and the "-" of each block sequence
// element, even though the walk does not visit a node for either token.
package astnode

import (
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/nilness"
	"go.jacobcolvin.com/niceyaml/internal/yamldecode"
	"go.jacobcolvin.com/niceyaml/internal/yamlparse"
	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
	"go.jacobcolvin.com/niceyaml/tokens"
)

// Content looks through the nodes that wrap a value and returns the value
// behind a document, an anchor, a tag, or the `?` of an explicit key. It
// returns any other node unchanged. It returns nil for a nil node,
// including a typed nil, and for a wrapper of a nil node.
func Content(node ast.Node) ast.Node {
	for !IsNil(node) {
		switch n := node.(type) {
		case *ast.DocumentNode:
			node = n.Body
		case *ast.AnchorNode:
			node = n.Value
		case *ast.TagNode:
			node = n.Value
		case *ast.MappingKeyNode:
			node = n.Value
		default:
			return node
		}
	}

	return nil
}

// IsNil reports whether node is nil, including a typed nil behind a
// non-nil interface. A node that is not a pointer, such as a struct that
// embeds one, is never nil.
func IsNil(node ast.Node) bool {
	return nilness.IsNil(node)
}

// HasContent reports whether node holds a YAML value. It returns false for
// a nil node, including a typed nil, and for a comment group or a
// directive. Those are the bodies of an empty document, a document of
// comments alone, and a document of a %YAML directive alone. It also
// returns false for a scalar that holds the placeholder token of
// [tokens.Tokenize]. Tokenize makes that token for a source of whitespace
// alone, because the lexer does not emit a token for such a source.
func HasContent(node ast.Node) bool {
	if IsNil(node) {
		return false
	}

	if scalar, ok := node.(*ast.StringNode); ok && tokens.IsPlaceholder(scalar.Token) {
		return false
	}

	switch node.Type() {
	case ast.CommentType, ast.DirectiveType:
		return false

	default:
		return true
	}
}

// Parent names what holds a node in a tree: the mapping entry whose value
// is the node, or the sequence that holds the node as an element. The zero
// Parent holds the root of a document, the key of an entry, and any node
// whose place in the tree the caller does not know.
type Parent struct {
	// The entry whose value is the node, or nil.
	Entry *ast.MappingValueNode
	// The sequence that holds the node as an element, or nil.
	Sequence *ast.SequenceNode
	// The index of the node in Sequence.
	Index int
}

// PathToken returns the token that a path to node points at, where in
// holds node. A scalar is its own token, and so is an alias, whatever its
// anchor holds. A value that holds a tag alone, as in "a: !!null", points
// at its tag. A mapping or a sequence points at the token that introduces
// it, whether or not anchors and tags wrap it. The first of these rules
// that fits the mapping or the sequence gives that token.
//
//   - The value of a mapping entry points at the key of the entry, as
//     [KeyToken] returns it, whether the value is in block or flow style.
//   - An element of a block sequence points at its "-".
//   - A flow mapping or a flow sequence points at its own "{" or "[". Such
//     a node is, for example, the root of a document, an element of a flow
//     sequence, or the key of an entry.
//   - A block mapping or a block sequence points at the token that starts
//     its content, which is its first key or its first element. Such a
//     node is, for example, the root of a document.
//
// An entry without a key does not have a token that introduces its value.
// So PathToken handles that value as it handles a value outside an entry.
// PathToken returns nil for a nil node, including a typed nil.
func PathToken(node ast.Node, in Parent) *token.Token {
	if IsNil(node) {
		return nil
	}

	var start *token.Token

	switch n := unwrapped(node).(type) {
	case *ast.MappingNode:
		start = flowStart(n.IsFlowStyle, n.Start, token.MappingStartType)
	case *ast.SequenceNode:
		start = flowStart(n.IsFlowStyle, n.Start, token.SequenceStartType)
	default:
		return firstToken(node)
	}

	if tk := KeyToken(in.Entry); tk != nil {
		return tk
	}

	if tk := entryToken(in.Sequence, in.Index); tk != nil {
		return tk
	}

	if start != nil {
		return start
	}

	return firstToken(node)
}

// KeyToken returns the token that a path to the key of entry points at, as
// a path that ends in a `~` selector resolves it. It leaves out the `?` of
// an explicit key, and looks through the anchors and tags on the key. It
// returns nil for a nil entry and for an entry without a key.
func KeyToken(entry *ast.MappingValueNode) *token.Token {
	if entry == nil || Content(entry.Key) == nil {
		return nil
	}

	key := ast.Node(entry.Key)
	if explicit, ok := key.(*ast.MappingKeyNode); ok {
		key = explicit.Value
	}

	return PathToken(key, Parent{})
}

// unwrapped returns the node under the anchors and tags on node. It stops
// at an alias, which is a token of its own. It does not look through a
// document or the `?` of an explicit key, but [Content] does.
func unwrapped(node ast.Node) ast.Node {
	for !IsNil(node) {
		switch n := node.(type) {
		case *ast.AnchorNode:
			node = n.Value
		case *ast.TagNode:
			node = n.Value
		default:
			return node
		}
	}

	return nil
}

// flowStart returns start when it is the token of kind that opens a flow
// collection, and nil for a block collection. A tree built by hand might
// hold any token there, or nil.
func flowStart(flow bool, start *token.Token, kind token.Type) *token.Token {
	if !flow || start == nil || start.Type != kind {
		return nil
	}

	return start
}

// entryToken returns the "-" of element index of seq, or nil when seq does
// not hold one for it. In a flow sequence, the parser does not give the
// first element a token, and it gives each later element the "," before
// it. A tree built by hand might not hold any entries.
func entryToken(seq *ast.SequenceNode, index int) *token.Token {
	if seq == nil || index < 0 || index >= len(seq.Entries) {
		return nil
	}

	entry := seq.Entries[index]
	if entry == nil || entry.Start == nil || entry.Start.Type != token.SequenceEntryType {
		return nil
	}

	return entry.Start
}

// firstToken returns the token that starts the content of node: the first
// key of a mapping, the first element of a sequence, or the scalar itself.
// It looks through anchors and tags, and through the `?` indicator,
// anchors, and tags of the first key of a mapping. An alias is its own
// token. A mapping whose first entry does not have a key starts at the
// token of that entry. When the text does not write the value of a tag, as
// in "a: !!null", the node starts at the tag, which the user wrote. A nil
// node, including a typed nil, does not have a first token, so firstToken
// returns nil for it.
func firstToken(node ast.Node) *token.Token {
	for {
		if IsNil(node) {
			return nil
		}

		switch n := node.(type) {
		case *ast.AnchorNode:
			node = n.Value
		case *ast.TagNode:
			if unwritten(n.Value, n.GetToken()) {
				return n.GetToken()
			}

			node = n.Value

		case *ast.MappingNode:
			if len(n.Values) == 0 || n.Values[0] == nil {
				return n.GetToken()
			}

			key := Content(n.Values[0].Key)
			if key == nil {
				return n.Values[0].GetToken()
			}

			node = key

		case *ast.SequenceNode:
			if len(n.Values) == 0 {
				return n.GetToken()
			}

			node = n.Values[0]

		default:
			return node.GetToken()
		}
	}
}

// unwritten reports whether node, the value under tag, is a value that
// go-yaml's parser makes when the text does not write one. In a block
// collection, such a value has an implicit null token. In a flow
// collection, the token of such a value has the offset of the tag. For
// example, the null in "{a: !!null}" and the empty string in "{a: !!str}"
// have such a token.
func unwritten(node ast.Node, tag *token.Token) bool {
	if IsNil(node) {
		return false
	}

	tk := node.GetToken()
	if tk == nil {
		return false
	}

	return tk.Type == token.ImplicitNullType ||
		tk.Position != nil && tag != nil && tag.Position != nil && tk.Position.Offset == tag.Position.Offset
}

// Inspect calls f for node and for each node below it, in the order that
// [ast.Walk] visits them. A node comes before its comment group, and the
// comment group comes before the children of the node. Inspect visits the
// nodes below a node only when f returns true for that node. It skips a
// nil node, including a typed nil.
func Inspect(node ast.Node, f func(ast.Node) bool) {
	ast.Walk(inspector(f), node)
}

// inspector is the [ast.Visitor] of [Inspect].
type inspector func(ast.Node) bool

// Visit implements [ast.Visitor].
func (f inspector) Visit(node ast.Node) ast.Visitor {
	if IsNil(node) || !f(node) {
		return nil
	}

	return f
}

// SelfContaining returns the first node of the tree of node that contains
// itself, or nil when the tree does not hold one. The parser never makes
// such a node, but a program can. [ast.Walk], [Inspect], and the String
// method of a node overflow the stack on it. SelfContaining searches the
// nodes that ast.Walk visits. A node that stands at two places of the
// tree, neither of them inside the node, does not contain itself.
func SelfContaining(node ast.Node) ast.Node {
	return selfFinder{}.find(node)
}

// selfFinder finds the node that [SelfContaining] returns. It maps each
// node that the walk entered to whether the walk is still inside it. The
// walk enters each node one time. So its time grows with the count of
// nodes in the tree, not with the count of paths to them.
type selfFinder map[ast.Node]bool

// find returns the first node under node that contains itself, or nil.
func (f selfFinder) find(node ast.Node) ast.Node {
	if IsNil(node) {
		return nil
	}

	switch n := node.(type) {
	case *ast.DocumentNode:
		return f.within(n, n.Body)
	case *ast.MappingNode:
		return f.within(n, asNodes(n.Values)...)
	case *ast.MappingValueNode:
		return f.within(n, n.Key, n.Value)
	case *ast.MappingKeyNode:
		return f.within(n, n.Value)
	case *ast.SequenceNode:
		return f.within(n, n.Values...)
	case *ast.AnchorNode:
		return f.within(n, n.Name, n.Value)
	case *ast.AliasNode:
		return f.within(n, n.Value)
	case *ast.TagNode:
		return f.within(n, n.Value)
	case *ast.DirectiveNode:
		return f.within(n, append([]ast.Node{n.Name}, n.Values...)...)
	}

	return nil
}

// within returns node when the walk is already inside it. Otherwise it
// returns the first node under children that contains itself, or nil. The
// children are the nodes that node holds.
func (f selfFinder) within(node ast.Node, children ...ast.Node) ast.Node {
	inside, entered := f[node]
	if inside {
		return node
	}

	if entered {
		return nil
	}

	f[node] = true

	for _, child := range children {
		if n := f.find(child); n != nil {
			return n
		}
	}

	f[node] = false

	return nil
}

// asNodes returns the entries of a mapping as nodes.
func asNodes(entries []*ast.MappingValueNode) []ast.Node {
	nodes := make([]ast.Node, len(entries))
	for i, entry := range entries {
		nodes[i] = entry
	}

	return nodes
}

// Nodes returns the nodes under node in the order that [Inspect] visits
// them, with node first. It leaves out comments.
func Nodes(node ast.Node) []ast.Node {
	var nodes []ast.Node

	Inspect(node, func(n ast.Node) bool {
		if n.Type() == ast.CommentType {
			return false
		}

		nodes = append(nodes, n)

		return true
	})

	return nodes
}

// Token returns the token of node, or nil for a nil node, including a
// typed nil.
func Token(node ast.Node) *token.Token {
	if IsNil(node) {
		return nil
	}

	return node.GetToken()
}

// Name returns the value of the token of node. The decoder uses that value
// as the name of an anchor and as the name that an alias refers to. Name
// reports false for a node without a token.
func Name(node ast.Node) (string, bool) {
	tk := Token(node)
	if tk == nil {
		return "", false
	}

	return tk.Value, true
}

// Extent holds the lowest and the highest offset of a set of tokens. The
// zero Extent does not hold a token.
type Extent struct {
	// The lowest offset.
	Lo int
	// The highest offset.
	Hi int
	// Whether the Extent holds a token.
	OK bool
}

// With returns e widened to hold the offset of tk. A nil token, or one
// without a position, does not change e.
func (e Extent) With(tk *token.Token) Extent {
	if tk == nil || tk.Position == nil {
		return e
	}

	off := tk.Position.Offset

	return e.Union(Extent{Lo: off, Hi: off, OK: true})
}

// Union returns the Extent that holds both e and o.
func (e Extent) Union(o Extent) Extent {
	switch {
	case !o.OK:
		return e
	case !e.OK:
		return o
	}

	return Extent{Lo: min(e.Lo, o.Lo), Hi: max(e.Hi, o.Hi), OK: true}
}

// Holds reports whether off lies in e.
func (e Extent) Holds(off int) bool {
	return e.OK && e.Lo <= off && off <= e.Hi
}

// ExtentOf returns the lowest and the highest offset of the tokens under
// node, as [Bounds] finds them. When comments is false, it leaves out the
// comments, as [StartToken] does. It counts one token of each comment
// group, as [CommentToken] describes.
func ExtentOf(node ast.Node, comments bool) Extent {
	return Extent{}.of(node, comments)
}

// of returns e widened to hold the tokens under node, as [ExtentOf]
// describes. It has a switch of its own for the nodes that [ast.Walk]
// reaches, so it does not allocate a visitor.
func (e Extent) of(node ast.Node, comments bool) Extent {
	if IsNil(node) {
		return e
	}

	if node.Type() == ast.CommentType {
		if comments {
			e = e.With(node.GetToken())
		}

		return e
	}

	e = e.With(node.GetToken())

	var base *ast.BaseNode

	switch n := node.(type) {
	case *ast.NullNode:
		base = n.BaseNode
	case *ast.IntegerNode:
		base = n.BaseNode
	case *ast.FloatNode:
		base = n.BaseNode
	case *ast.StringNode:
		base = n.BaseNode
	case *ast.MergeKeyNode:
		base = n.BaseNode
	case *ast.BoolNode:
		base = n.BaseNode
	case *ast.InfinityNode:
		base = n.BaseNode
	case *ast.NanNode:
		base = n.BaseNode
	case *ast.LiteralNode:
		base = n.BaseNode
		e = e.of(n.Value, comments)

	case *ast.DirectiveNode:
		base = n.BaseNode
		e = e.of(n.Name, comments)

		for _, value := range n.Values {
			e = e.of(value, comments)
		}

	case *ast.TagNode:
		base = n.BaseNode
		e = e.of(n.Value, comments)

	case *ast.DocumentNode:
		base = n.BaseNode
		e = e.of(n.Body, comments)

	case *ast.MappingNode:
		base = n.BaseNode
		e = e.With(n.End)

		for _, value := range n.Values {
			e = e.of(value, comments)
		}

	case *ast.MappingKeyNode:
		base = n.BaseNode
		e = e.of(n.Value, comments)

	case *ast.MappingValueNode:
		base = n.BaseNode
		e = e.of(n.Key, comments).of(n.Value, comments)

	case *ast.SequenceNode:
		base = n.BaseNode
		e = e.With(n.End)

		for _, entry := range n.Entries {
			if entry != nil {
				e = e.With(entry.Start)
			}
		}

		for _, value := range n.Values {
			e = e.of(value, comments)
		}

	case *ast.AnchorNode:
		base = n.BaseNode
		e = e.of(n.Name, comments).of(n.Value, comments)

	case *ast.AliasNode:
		base = n.BaseNode
		e = e.of(n.Value, comments)
	}

	if comments && base != nil {
		e = e.With(CommentToken(node))
	}

	return e
}

// Bounds returns the tokens under node with the lowest offset, and then
// those with the highest offset. Several tokens can share an offset, so
// each result can hold more than one token, in the order of the walk.
// Bounds counts comments too. Both results are nil when none of the tokens
// under node carries a position.
func Bounds(node ast.Node) (token.Tokens, token.Tokens) {
	var b BoundsFinder

	Inspect(node, b.Visit)

	return b.Bounds()
}

// StartToken returns the token with the lowest offset under node that is
// not a comment, or nil when none of those tokens carries a position.
func StartToken(node ast.Node) *token.Token {
	b := BoundsFinder{skipComments: true}

	Inspect(node, b.Visit)

	if len(b.first) == 0 {
		return nil
	}

	return b.first[0]
}

// Tokens returns the tokens under node that carry a position, in the order
// that [Inspect] visits their nodes. It leaves out the comments. It counts
// the token that closes a flow collection and the "-" of each block
// sequence element, as [Bounds] does. The order can differ from the order
// of the offsets, because the token that closes a collection comes before
// the tokens of its entries.
func Tokens(node ast.Node) token.Tokens {
	var tks token.Tokens

	add := func(tk *token.Token) {
		if tk != nil && tk.Position != nil {
			tks = append(tks, tk)
		}
	}

	Inspect(node, func(n ast.Node) bool {
		if n.Type() == ast.CommentType {
			return false
		}

		add(n.GetToken())

		switch n := n.(type) {
		case *ast.SequenceNode:
			add(n.End)

			for _, entry := range n.Entries {
				if entry != nil {
					add(entry.Start)
				}
			}

		case *ast.MappingNode:
			add(n.End)
		}

		return true
	})

	return tks
}

// SplitColonComment returns the comment of the colon above n, as a group,
// and the other comments of n. It returns nil and all the comments of n
// when n does not hold the comment of a colon.
//
// The value of an implicit block key can start on a later line than the
// ":" of the key, as in "a: # c\n  b". The parser can then give the line
// comment of the ":" to a node of the value. That comment belongs to the
// line of the key, not to the lines of the value. It comes first in the
// group of the node that holds it. It stands on the line of the ":", which
// is above the token of the node. When a block scalar holds that comment,
// its group does not hold another one, because the value of the block
// scalar holds the other comments.
//
// The comments of n are those that [yamlparse.ValueComment] returns, so
// they include the comments that the parser moved off n.
func SplitColonComment(n ast.Node) (*ast.CommentGroupNode, *ast.CommentGroupNode) {
	group := yamlparse.ValueComment(n)
	tok := n.GetToken()

	if group == nil || len(group.Comments) == 0 || tok == nil || tok.Position == nil {
		return nil, group
	}

	first := group.Comments[0].Token
	colon := first.Prev

	if colon == nil || colon.Type != token.MappingValueType ||
		colon.Position.Line != first.Position.Line || first.Position.Line >= tok.Position.Line {
		return nil, group
	}

	colonGroup := ast.CommentGroup([]*token.Token{first})

	if lit, ok := n.(*ast.LiteralNode); ok && lit.Value != nil {
		return colonGroup, lit.Value.GetComment()
	}

	if len(group.Comments) == 1 {
		return colonGroup, nil
	}

	toks := make([]*token.Token, 0, len(group.Comments)-1)
	for _, c := range group.Comments[1:] {
		toks = append(toks, c.Token)
	}

	return colonGroup, ast.CommentGroup(toks)
}

// CommentToken returns the token that [Bounds] counts for the comment
// group of n, or nil when n does not hold such a group. That token is the
// first one of the group. But the group can start with the comment of the
// colon above n, as [SplitColonComment] finds it, and that comment stands
// outside n. CommentToken then returns the token of the next comment, or
// nil when the group does not hold another one. The next comment can be
// one that the parser moved off n, as [yamlparse.ValueComment] describes.
func CommentToken(n ast.Node) *token.Token {
	group := yamlparse.ValueComment(n)
	if group == nil || len(group.Comments) == 0 {
		return nil
	}

	if colon, _ := SplitColonComment(n); colon == nil {
		return group.GetToken()
	}

	if len(group.Comments) > 1 {
		return group.Comments[1].Token
	}

	return nil
}

// BoundsFinder finds the tokens that [Bounds] returns for a caller that
// walks the nodes itself. It records the tokens with the lowest and the
// highest offset. It takes them from the nodes that [BoundsFinder.Visit]
// gets and from the tokens that [BoundsFinder.Add] gets. When several
// tokens share one of those offsets, it records all of them.
//
// A caller that knows the bounds of a node can pass them to Add instead of
// walking below that node. Pass the nodes and the tokens in the order that
// [Inspect] visits them. The first token at each bound is then the one
// that Bounds puts first.
//
// The zero BoundsFinder does not hold a token.
type BoundsFinder struct {
	// The comment group of the node that Visit got last, or nil. Visit sets
	// it only when the group starts with the comment of the colon above the
	// node, as [SplitColonComment] finds it. The walk visits that group next.
	colonGroup *ast.CommentGroupNode
	// The token that [CommentToken] returns for the node of colonGroup.
	colonToken  *token.Token
	first, last token.Tokens
	// Whether the finder leaves out the comments.
	skipComments bool
}

// Visit widens the bounds to the tokens that node itself holds, but not to
// those of the nodes below it. It reports whether a walk visits the nodes
// below node, so a caller can pass Visit to [Inspect]. The argument node
// must not be nil.
func (b *BoundsFinder) Visit(node ast.Node) bool {
	if node.Type() == ast.CommentType {
		if b.skipComments {
			return false
		}

		// The comment of the colon above a node stands on the line of the key,
		// outside the node. So the group of the node counts the token that
		// [CommentToken] returns.
		if group, ok := node.(*ast.CommentGroupNode); ok && group == b.colonGroup {
			b.colonGroup = nil
			b.Add(b.colonToken)

			return false
		}
	}

	b.colonGroup = nil
	if colon, _ := SplitColonComment(node); colon != nil {
		b.colonGroup, b.colonToken = node.GetComment(), CommentToken(node)
	}

	b.Add(node.GetToken())

	// The walk does not visit a node for the token that closes a flow
	// collection or for the "-" of a block sequence element. The node of the
	// collection holds those tokens. An implicit null shares the offset of
	// the "-" of its element, so that "-" can be one of the last tokens of
	// the sequence.
	switch n := node.(type) {
	case *ast.SequenceNode:
		b.Add(n.End)

		for _, entry := range n.Entries {
			if entry != nil {
				b.Add(entry.Start)
			}
		}

	case *ast.MappingNode:
		b.Add(n.End)
	}

	return true
}

// Add widens the bounds to tk. When tk has the offset of a bound, Add adds
// it to the tokens at that bound. A nil token, or one without a position,
// does not change the bounds.
func (b *BoundsFinder) Add(tk *token.Token) {
	if tk == nil || tk.Position == nil {
		return
	}

	off := tk.Position.Offset

	switch {
	case len(b.first) == 0 || off < b.first[0].Position.Offset:
		b.first = append(b.first[:0], tk)
	case off == b.first[0].Position.Offset:
		b.first = append(b.first, tk)
	}

	switch {
	case len(b.last) == 0 || off > b.last[0].Position.Offset:
		b.last = append(b.last[:0], tk)
	case off == b.last[0].Position.Offset:
		b.last = append(b.last, tk)
	}
}

// Bounds returns the tokens with the lowest and the highest offset that
// the finder has recorded, as [Bounds] returns them. Both are nil when the
// finder does not hold a token.
func (b *BoundsFinder) Bounds() (token.Tokens, token.Tokens) {
	return b.first, b.last
}

// IsMergeKey reports whether key is a `<<` merge key. It looks through the
// `?` indicator, anchors, and tags. A nil key, including a typed nil, is
// not a merge key.
func IsMergeKey(key ast.Node) bool {
	_, ok := Content(key).(*ast.MergeKeyNode)

	return ok
}

// MergeValues returns the nodes that the `<<` merge key of entry merges.
// They are the elements of the value of the entry when it is a sequence,
// and otherwise the value itself. MergeValues looks through the anchors
// and tags on each node, but it does not resolve an alias. It returns nil
// when entry does not hold a merge key.
func MergeValues(entry *ast.MappingValueNode) []ast.Node {
	if entry == nil || !IsMergeKey(entry.Key) {
		return nil
	}

	value := Content(entry.Value)

	seq, ok := value.(*ast.SequenceNode)
	if !ok {
		return []ast.Node{value}
	}

	values := make([]ast.Node, 0, len(seq.Values))
	for _, elem := range seq.Values {
		values = append(values, Content(elem))
	}

	return values
}

// Entries returns the entries of the mapping that node holds, under its
// anchors and tags, and reports whether node holds a mapping. A
// [*ast.MappingValueNode] is a mapping of one entry.
func Entries(node ast.Node) ([]*ast.MappingValueNode, bool) {
	switch n := Content(node).(type) {
	case *ast.MappingNode:
		return n.Values, true
	case *ast.MappingValueNode:
		return []*ast.MappingValueNode{n}, true
	default:
		return nil, false
	}
}

// IsNullTag reports whether tag is the "!!null" tag of the YAML core
// schema.
func IsNullTag(tag *ast.TagNode) bool {
	return (tag.Directive == nil || yamlscan.CoreDirective(tag)) &&
		yamlscan.NodeTag(tag) == token.NullTag
}

// IsTaggedNull reports whether node is a tag that the go-yaml decoder
// reads as null. When node is an anchor, IsTaggedNull checks the value
// under the anchor. It asks the decoder, through a decode of the tag on
// its own. The go-yaml Unmarshal reads a document whose body is a tagged
// null as empty.
//
// Tags that the decoder reads as null:
//
//   - A "!!null" tag over a scalar or over an alias.
//   - A tag without a value, such as "!!seq", "!!map", or a local tag.
//
// Tags that the decoder does not read as null:
//
//   - A "!!null" tag over a mapping or a sequence, which the decoder
//     refuses.
//   - A tag that converts its value, such as "!!str" or "!!int", even when
//     it does not wrap a value.
//   - A "!!" tag after a %TAG directive that redefines the "!!" handle,
//     even when it does not wrap a value.
//   - Any other tag over a value, such as "!!map {}" or "!local ~". The
//     decoder reads the "~" under a local tag as a string.
//
// A decode of the tag on its own does not know the anchor of an alias. So
// IsTaggedNull reports true for a "!!null" tag over an alias without that
// decode, whatever the anchor holds and whether or not the alias has one.
// It reports false for any other tag over an alias.
func IsTaggedNull(node ast.Node) bool {
	if anchor, ok := node.(*ast.AnchorNode); ok {
		node = anchor.Value
	}

	tag, ok := node.(*ast.TagNode)
	if !ok {
		return false
	}

	if _, aliased := Content(tag).(*ast.AliasNode); aliased && IsNullTag(tag) {
		return true
	}

	var v any

	err := yamldecode.NodeToValue(tag, &v)

	return err == nil && v == nil
}

// IsConvertedNull reports whether node is a tag over a null that the
// go-yaml decoder reads without an error when it decodes the tag on its
// own. When node is an anchor, IsConvertedNull checks the value under the
// anchor. Further tags and anchors can stand between the tag and the null.
// A tag that converts a null, such as "!!str", counts, and so does a tag
// that keeps the null. A tag that refuses a null, such as "!!int", does
// not count, and neither does a tag over an alias.
func IsConvertedNull(node ast.Node) bool {
	if anchor, ok := node.(*ast.AnchorNode); ok {
		node = anchor.Value
	}

	tag, ok := node.(*ast.TagNode)
	if !ok {
		return false
	}

	// Check for the null first, so that a tag over a collection skips the
	// decode of the whole tag.
	inner := unwrapped(tag.Value)
	if !IsNil(inner) && inner.Type() != ast.NullType {
		return false
	}

	var v any

	return yamldecode.NodeToValue(tag, &v) == nil
}

// ScalarText returns the string that a decode reads from the scalar that
// node holds, before a tag converts it. It looks through the anchors and
// tags on the scalar. The string is the value of the token of the scalar,
// with its quotes, its escapes, and its folding resolved. But the token of
// a block scalar is its header, such as "|-". So the string of a block
// scalar is its content, with the indentation, the folding, and the
// chomping of the block applied.
//
// ScalarText reports false for a node that does not hold a scalar: nil, a
// mapping, a sequence, an alias, and the null of an entry or an item
// without a value.
func ScalarText(node ast.Node) (string, bool) {
	switch n := Content(node).(type) {
	case nil, *ast.MappingNode, *ast.MappingValueNode, *ast.SequenceNode, *ast.AliasNode:
		return "", false

	case *ast.LiteralNode:
		if n.Value == nil {
			return "", true
		}

		return n.Value.Value, true

	default:
		tk := Token(n)
		if tk == nil || tk.Type == token.ImplicitNullType {
			return "", false
		}

		return tk.Value, true
	}
}

// IsScalar reports whether node is any node but a [*ast.MappingNode], a
// [*ast.SequenceNode], or nil. A node that wraps another, such as an
// anchor or a tag, counts as a scalar whatever it holds.
func IsScalar(node ast.Node) bool {
	switch node.(type) {
	case nil, *ast.MappingNode, *ast.SequenceNode:
		return false
	default:
		return true
	}
}
