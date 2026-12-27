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
// points at its tag. A mapping or a sequence spans many lines, so it
// points at the token that introduces it. That token is the key of the
// entry whose value it is, or the "-" of the block sequence element that
// it is. Code that points at a node that it reached without a path calls
// PathToken too, so both name the same place for one node.
//
// A walk of a tree goes through [Inspect], which skips the typed nils that
// a hand-built tree might hold. The offsets that a node spans come from
// [ExtentOf], and the tokens at its ends from [Bounds]. Both count the
// token that closes a flow collection and the "-" of each block sequence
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
// returns any other node unchanged. Content returns nil for a nil node,
// including a typed nil, whether that node wraps a value or is one.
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
// alone, which the lexer does not emit a token for.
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
// it, under the anchors and tags on node. The first of these rules that
// fits the node gives that token.
//
//   - The value of a mapping entry points at the key of the entry, as
//     [KeyToken] gives it, whether the value is in block or flow style.
//   - An element of a block sequence points at its "-".
//   - A flow mapping or a flow sequence points at its own "{" or "[". One
//     at the root of a document does, and so does an element of a flow
//     sequence or the key of an entry.
//   - A block mapping or a block sequence points at the token that starts
//     its content, which is its first key or its first element. One at the
//     root of a document does.
//
// An entry without a key does not introduce a token, so PathToken handles
// its value as it handles a value outside an entry. PathToken returns nil
// for a nil node, including a typed nil.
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
// not write one for it. The parser does not give a flow sequence a token
// for its first element, and it gives the "," for each later one. A tree
// built by hand might not hold any entries.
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
// token. An entry without a key starts at its own token. A tag over a
// value that the text does not write, as in "a: !!null", starts at the
// tag, which is the token that the user wrote. It returns nil for a nil
// node, including a typed nil.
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

// unwritten reports whether node, the value under the tag tag, is a value
// that go-yaml's parser writes where the text writes none. In a block
// collection such a value has an implicit null token. In a flow collection
// its token has the offset of the tag, as the null under "!!null" and the
// empty string under "!!str" do.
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
// [ast.Walk] visits them. That order puts a node before the nodes that it
// holds and the comment group of a node before its children. It goes below
// a node only when f returns true for it. It skips a nil node, including a
// typed nil, and everything below one.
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
// method of a node overflow the stack on it. SelfContaining follows the
// nodes that ast.Walk follows. A node that sits at two places of the tree,
// neither of them inside the node, does not contain itself.
func SelfContaining(node ast.Node) ast.Node {
	return selfFinder{}.find(node)
}

// selfFinder finds the node that [SelfContaining] returns. It maps each
// node that the walk entered to whether the walk is still inside it. The
// walk enters each node one time, so a tree that holds one node at many
// places takes no longer than its count of nodes.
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

// within returns node when the walk is inside it, and otherwise the first
// node under children, the nodes in node, that contains itself.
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

// Name returns the value of the token of node, which is the name that the
// decoder gives an anchor or resolves an alias by. It reports false for a
// node without a token.
func Name(node ast.Node) (string, bool) {
	tk := Token(node)
	if tk == nil {
		return "", false
	}

	return tk.Value, true
}

// Extent holds the offsets of the first and the last of some tokens. The
// zero Extent does not hold a token.
type Extent struct {
	// The offset of the first token.
	Lo int
	// The offset of the last token.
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

// ExtentOf returns the offsets of the first and the last token under node,
// as [Bounds] finds them. With comments unset, it leaves out the comments,
// as [StartToken] does. A comment group counts its first token.
func ExtentOf(node ast.Node, comments bool) Extent {
	return Extent{}.of(node, comments)
}

// of returns e widened to hold the tokens under node, as [ExtentOf]
// describes. It reads the nodes that [ast.Walk] reaches, in its own switch
// rather than through a visitor, so it does not allocate.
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

// Bounds returns the tokens under node with the lowest and the highest
// offset, comments included, each in walk order, or nil when none of the
// tokens under node carries a position. Several tokens can share an
// offset, so each bound can hold more than one.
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

// Tokens returns the tokens under node that carry a position, comments
// left out, in the order that [Inspect] visits their nodes. It counts the
// token that closes a flow collection and the "-" of each block sequence
// element, as [Bounds] does. The order is not the order of their offsets,
// because the token that closes a collection comes before the tokens of
// its entries.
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
// and the other comments of n. It returns nil and the comment group of n
// when n does not hold the comment of a colon.
//
// The parser gives the line comment of the ":" of an implicit block key
// whose value starts on a later line to a node of the value, as in "a: #
// c\n  b". That comment belongs to the line of the key, and the lines of
// the value do not hold it. It comes first in the group of the node that
// holds it, and it stands on the line of the ":" above the token of the
// node. A block scalar that holds that comment does not hold another one,
// and its value holds the comments of the block scalar.
//
// The comments of n are those of the group that [yamlparse.ValueComment]
// gives n, with the comments that the parser moved off a value.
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

// CommentToken returns the token of the comment group of n that [Bounds]
// counts, or nil when n does not hold such a group. A group counts its
// first token. The comment of the colon above n, as [SplitColonComment]
// finds it, stands outside n, so the group then counts its next comment.
// That comment can be one that the parser moved off n, as
// [yamlparse.ValueComment] describes.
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
// highest offset among the nodes that [BoundsFinder.Visit] gets and the
// tokens that [BoundsFinder.Add] gets, all of them when several share the
// offset.
//
// A caller that knows the bounds of a node hands them to Add in place of a
// walk below that node. The first token at each bound is then the one that
// Bounds puts first, when the caller hands the nodes and the tokens over
// in the order that [Inspect] visits them. The zero BoundsFinder does not
// hold a token.
type BoundsFinder struct {
	// The comment group of the node that Visit got last, when that group
	// starts with the comment of the colon above the node, as
	// [SplitColonComment] finds it. The walk visits that group next.
	colonGroup *ast.CommentGroupNode
	// The token of colonGroup that [CommentToken] gives.
	colonToken  *token.Token
	first, last token.Tokens
	// Whether the finder leaves out the comments.
	skipComments bool
}

// Visit widens the bounds to the tokens that node itself holds, and not to
// those of the nodes below it. It reports whether a walk goes below node,
// so a caller can pass it to [Inspect] as the function. The argument node
// must not be nil.
func (b *BoundsFinder) Visit(node ast.Node) bool {
	if node.Type() == ast.CommentType {
		if b.skipComments {
			return false
		}

		// The comment of the colon above a node stands on the line of the
		// key, outside the node, so the group of the node counts the token
		// that [CommentToken] gives.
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

	// The walk visits the nodes of a collection, not the token that closes
	// a flow collection or the "-" that opens each entry of a block
	// sequence, which the node holds beside them. An entry whose value is
	// an implicit null shares the offset of its "-", which then ends the
	// sequence.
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

// Add widens the bounds to tk, or adds tk to the tokens at a bound that it
// shares the offset of. A nil token, or one without a position, does not
// change the bounds.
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

// MergeValues returns the nodes that the `<<` merge key of entry merges,
// the value of the entry or each element of a sequence there, under their
// anchors and tags. An alias stays an alias. It returns nil when entry
// does not hold a merge key.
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

// IsTaggedNull reports whether node, or the value that an anchor on node
// names, is a tag that the go-yaml decoder reads as null. The decoder
// answers, through a decode of the tag on its own. A "!!null" tag over a
// scalar or over an alias is such a tag. So is a tag without a value, such
// as "!!seq", "!!map", or a local tag. The decoder refuses a "!!null" tag
// over a mapping or a sequence, so IsTaggedNull reports false for it. The
// go-yaml Unmarshal reads a document whose body is a tagged null as empty.
// A tag that converts its value, such as "!!str" or "!!int", reads as a
// value even when it does not wrap a value. So does a "!!" tag after a
// %TAG directive that redefines the "!!" handle. A decode of the tag on
// its own does not know the anchor of an alias. So IsTaggedNull reports
// true for a "!!null" tag over an alias without that decode, whatever the
// anchor holds and whether or not the alias has one. It reports false for
// any other tag over an alias.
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

// IsConvertedNull reports whether node, or the value that an anchor on
// node names, is a tag over a null that decodes cleanly. Such a null is
// one that the go-yaml decoder reads without an error when it decodes the
// tag on its own. The null can sit under further tags and anchors. A tag
// that converts a null, such as "!!str", counts, and so does a tag that
// keeps the null. A tag that refuses a null, such as "!!int", does not
// count, and neither does a tag over an alias.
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

// ScalarText returns the string that a decode reads from node, a scalar
// under its anchors and tags, before a tag converts it. That string is the
// value of the token of the scalar, with its quotes, its escapes, and its
// folding resolved. The token of a block scalar is its header, such as
// "|-". The string of a block scalar is its content instead, with the
// indentation, the folding, and the chomping of the block applied.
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

// IsScalar reports whether node is any node but a mapping, a sequence, or
// nil. A node that wraps another, such as an anchor or a tag, counts as a
// scalar whatever it holds.
func IsScalar(node ast.Node) bool {
	switch node.(type) {
	case nil, *ast.MappingNode, *ast.SequenceNode:
		return false
	default:
		return true
	}
}
