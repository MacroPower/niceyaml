// Package pathindex finds the path of the node of a YAML document that
// holds a token, by the offset of the token.
//
// An [Index] holds one step for each entry of a mapping and each element
// of a sequence, with the offsets of their tokens. Entries and elements
// are the nodes that a path selector names. [Index.PathAt] finds the
// innermost step around an offset and spells its path. [Index.OwnerPath]
// finds the node that the go-yaml decoder names when it reports a token.
// [Index.NodePath] finds the path of a node of the tree.
package pathindex

import (
	"errors"
	"reflect"
	"slices"
	"sort"
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/internal/yamldecode"
	"go.jacobcolvin.com/niceyaml/paths"
)

// Index finds the node of one document that holds a token, by the offset
// of the token.
//
// It holds one step for each entry of a mapping and each element of a
// sequence in the document. Entries and elements are the nodes that a path
// selector names. Each step names the step that holds it, so the steps
// from one up to the root spell the path of its node. The index does not
// hold paths, so its size grows with the number of steps and not with
// their depth.
//
// The steps lie in the order that a walk of the tree reaches them, each
// before the steps it holds. That order is the order of their first
// offsets. So the last step that starts at or before an offset is the
// innermost step around that offset, or a step that ends before it. In the
// second case, the search then tries the holders of that step in turn.
//
// Create instances with [New].
type Index struct {
	// The body of the document.
	root  ast.Node
	steps []step
	// The offsets of the tokens of the body.
	body astnode.Extent
	// Whether a token that can name a mapping or its first key names the
	// mapping, as [Index.OfValues] sets it.
	values bool
}

// step is one selector of a path, with the offsets of the tokens of the
// node it selects. The node is an entry of a mapping, which a `.name`
// selector names, or an element of a sequence, which an `[n]` selector
// names.
type step struct {
	// The mapping that holds the entry, or nil for an element.
	mapping *ast.MappingNode
	// The sequence that holds the element, or nil for an entry.
	seq *ast.SequenceNode
	// The offsets of the first and the last token of the node, comments
	// left out.
	lo, hi int
	// The index in the steps of the step that holds this one, or -1 for a
	// step the body holds.
	parent int
	// The offsets of the tokens of the key of the entry, comments left
	// out. They do not hold a token for an element.
	key astnode.Extent
	// The index of the entry in its mapping, or of the element in its
	// sequence.
	index int
}

// entry returns the entry of the step, or nil for an element.
func (s step) entry() *ast.MappingValueNode {
	if s.mapping == nil {
		return nil
	}

	return s.mapping.Values[s.index]
}

// New creates a new [*Index] for a document with the given body. For a
// body without content, as [astnode.HasContent] reports it, the index does
// not hold steps or offsets. So it does not find any node.
func New(body ast.Node) *Index {
	if !astnode.HasContent(body) {
		return &Index{}
	}

	// The count holds the entries and elements inside a key too, which the
	// walk does not step into. So it is room enough for the steps.
	var count stepCounter

	ast.Walk(&count, body)

	b := &builder{steps: make([]step, 0, int(count))}
	offsets := b.walk(body, -1)

	return &Index{root: body, steps: b.steps, body: offsets}
}

// stepCounter is an [ast.Visitor] that counts the entries of each mapping
// and the elements of each sequence it visits. [New] sizes its steps from
// the count before it adds any, so a large document does not grow them
// many times.
type stepCounter int

// Visit implements [ast.Visitor].
func (c *stepCounter) Visit(node ast.Node) ast.Visitor {
	if astnode.IsNil(node) {
		return nil
	}

	switch n := node.(type) {
	case *ast.MappingNode:
		*c += stepCounter(len(n.Values))
	case *ast.SequenceNode:
		*c += stepCounter(len(n.Values))
	}

	return c
}

// builder collects the steps of an [Index] in one walk of the tree.
type builder struct {
	steps []step
}

// walk adds the steps under node, each held by the step at index parent,
// and returns the offsets of the tokens under node. It looks through an
// anchor and a tag, whose own tokens belong to the node that holds them. A
// comment does not belong to any node.
func (b *builder) walk(node ast.Node, parent int) astnode.Extent {
	if astnode.IsNil(node) {
		return astnode.Extent{}
	}

	switch n := node.(type) {
	case *ast.AnchorNode:
		return astnode.ExtentOf(n.Name, false).With(n.GetToken()).Union(b.walk(n.Value, parent))

	case *ast.TagNode:
		return astnode.Extent{}.With(n.GetToken()).Union(b.walk(n.Value, parent))

	case *ast.MappingNode:
		offsets := astnode.Extent{}.With(n.GetToken()).With(n.End)

		for i := range n.Values {
			offsets = offsets.Union(b.entry(n, i, parent))
		}

		return offsets

	case *ast.SequenceNode:
		offsets := astnode.Extent{}.With(n.GetToken()).With(n.End)

		for i, value := range n.Values {
			offsets = offsets.Union(b.element(n, i, value, parent))
		}

		return offsets

	default:
		return astnode.ExtentOf(node, false)
	}
}

// entry adds the step of the entry at index i of mapping, with the steps
// under its value, and returns the offsets of its tokens. The walk does
// not step into the key, so every token of the key belongs to the entry.
func (b *builder) entry(mapping *ast.MappingNode, i, parent int) astnode.Extent {
	entry := mapping.Values[i]
	if entry == nil {
		return astnode.Extent{}
	}

	id := len(b.steps)
	b.steps = append(b.steps, step{mapping: mapping, index: i, parent: parent})

	key := astnode.ExtentOf(entry.Key, false)
	b.steps[id].key = key

	return b.finish(id, key.With(entry.GetToken()).Union(b.walk(entry.Value, id)))
}

// element adds the step of the element at index i of seq, with the steps
// under it, and returns the offsets of its tokens. The "-" of a block
// sequence belongs to its element. A flow sequence holds the "," before an
// element in the same place. The "," belongs to the sequence.
func (b *builder) element(seq *ast.SequenceNode, i int, value ast.Node, parent int) astnode.Extent {
	id := len(b.steps)
	b.steps = append(b.steps, step{seq: seq, index: i, parent: parent})

	var offsets astnode.Extent

	if i < len(seq.Entries) && seq.Entries[i] != nil {
		if start := seq.Entries[i].Start; start != nil && start.Type == token.SequenceEntryType {
			offsets = offsets.With(start)
		}
	}

	return b.finish(id, offsets.Union(b.walk(value, id)))
}

// finish sets the offsets of the step at index id and returns them. A step
// whose node does not hold a token with a position lacks an offset to find
// it by, so finish drops it. The offsets of a step hold those of every
// step under it, so such a step does not hold any other step.
func (b *builder) finish(id int, offsets astnode.Extent) astnode.Extent {
	if !offsets.OK {
		b.steps = b.steps[:id]

		return offsets
	}

	b.steps[id].lo, b.steps[id].hi = offsets.Lo, offsets.Hi

	return offsets
}

// stepAt returns the index of the innermost step whose tokens hold the
// offset off, or -1 when the offset lies outside every step. Where a token
// without text, such as the empty content of a block scalar, shares its
// offset with the next node, stepAt picks the later step, whose token
// holds the text.
func (x *Index) stepAt(off int) int {
	i := sort.Search(len(x.steps), func(i int) bool { return x.steps[i].lo > off }) - 1

	for i >= 0 && off > x.steps[i].hi {
		i = x.steps[i].parent
	}

	return i
}

// PathAt returns the path of the innermost node that holds the token at
// offset off, with r resolving the keys of the document. The innermost
// node is an entry of a mapping or an element of a sequence. An offset in
// the key of an entry gives a path that ends in `~`, as [paths.Path.Key]
// writes one. Any other offset in the entry gives the path of the entry.
// The "-" of a block sequence belongs to its element. An offset in the
// text a collection holds between its entries or elements gives the path
// of the collection. It reports false when it cannot spell a path that
// selects the node.
func (x *Index) PathAt(r *paths.Resolver, off int) (paths.Path, bool) {
	if !x.body.Holds(off) {
		return paths.Path{}, false
	}

	at := x.stepAt(off)

	path, ok := x.spell(r, at, x.inKey(at, off), false)
	if !ok || !x.selects(r, at) {
		return paths.Path{}, false
	}

	return path, true
}

// HolderPath returns the path of the innermost node that holds the token
// at offset off and that a path selects, with r resolving the keys of the
// document. The node is an entry of a mapping or an element of a sequence,
// as [Index.PathAt] finds it. An offset in the key of an entry gives the
// path of the entry. PathAt reports false where no path spells or selects
// the innermost node. HolderPath then returns the path of the nearest node
// around it that a path selects. It returns the root path for an offset
// that no entry or element holds, including one that the body does not
// hold.
func (x *Index) HolderPath(r *paths.Resolver, off int) paths.Path {
	if !x.body.Holds(off) {
		return paths.Doc()
	}

	for i := x.stepAt(off); i >= 0; i = x.steps[i].parent {
		if path, ok := x.spell(r, i, false, false); ok && x.selects(r, i) {
			return path
		}
	}

	return paths.Doc()
}

// SitePath returns the path of the node that holds the token at offset
// off, as the document spells it, with r resolving the keys of the
// document. The node is the innermost entry of a mapping or element of a
// sequence around the offset, as [Index.PathAt] finds it. With key, it is
// the collection that holds that entry or element. The path names the node
// whether or not a lookup of the path selects it, as the earlier of two
// entries with one key shows. No path names a `<<` merge entry, so inside
// one the node is the mapping that holds the outermost such entry. No path
// names an entry whose key lacks a name, such as a collection. Inside one,
// the node is the mapping that holds the outermost such entry too. The
// root path stands for an offset outside every entry and element. The bool
// result reports whether the offset lies in the key of the entry that the
// path names, whose key path thus ends in `~`.
func (x *Index) SitePath(r *paths.Resolver, off int, key bool) (paths.Path, bool) {
	at := -1
	if x.body.Holds(off) {
		at = x.stepAt(off)
	}

	inner := at

	for i := at; i >= 0; i = x.steps[i].parent {
		entry := x.steps[i].entry()
		if entry == nil {
			continue
		}

		if _, named := r.KeyName(entry.Key); !named || astnode.IsMergeKey(entry.Key) {
			at, key = x.steps[i].parent, false
		}
	}

	if key && at >= 0 {
		at = x.steps[at].parent
	}

	path, _ := x.spell(r, at, false, false)

	return path, at == inner && x.inKey(at, off)
}

// OwnerPath returns the path of the outermost node that has tk as its own
// token. The go-yaml decoder names that node when it reports tk. The
// second result reports whether the path selects that node, and the third
// whether any path spells it. Both are false for a token that the body
// does not hold. A path below a tag that converts a collection spells the
// node but does not select it, because r selects nothing there.
//
// A node is the innermost one around its token, with one exception. A
// block mapping has the ":" of its first entry as its token, and a block
// sequence the "-" of its first element. The decoder reports a mapping or
// a sequence by that token, and never the entry or the element. So such a
// token gives the path of the collection. The parser makes a null for a
// value that the document leaves out, at the offset of the same ":" or
// "-". The type of that null tells it apart, so it gives the path of the
// entry or the element.
//
// The "?" of an explicit key gives the path of the key, because it is the
// token of the [*ast.MappingKeyNode]. In an Index from [Index.OfValues],
// the "?" of the first key of a block mapping gives the path of the
// mapping.
func (x *Index) OwnerPath(r *paths.Resolver, tk *token.Token) (paths.Path, bool, bool) {
	if tk == nil || tk.Position == nil || !x.body.Holds(tk.Position.Offset) {
		return paths.Path{}, false, false
	}

	at, key := x.owner(tk, x.values)

	return x.selectPath(r, at, key)
}

// OfValues returns an Index of the same document for the tokens of
// rejected values. The decoder reports a block mapping whose first key is
// explicit by the "?" of that key, as [yamldecode.ValueToken] returns it,
// because the first entry can lack a ":". So [Index.OwnerPath],
// [Index.MergedOwnerPath], and [Index.OwnerToken] of the result take that
// "?" for the token of the mapping, and not for the token of the key.
func (x *Index) OfValues() *Index {
	c := *x
	c.values = true

	return &c
}

// NodePath returns the path of node and true when that path selects node.
// The node is one of the document, or one of another parse of the same
// text. NodePath finds the node by the offset of its token, as
// [Index.OwnerPath] does, and tells apart the nodes that share that offset
// by their types. A block mapping has the token of its first entry,
// [*ast.MappingValueNode]. That token is the ":" of the entry, or a token
// of the key when the entry has a "?" key and does not have a ":".
// The entry thus gives its own path, and the mapping the path of the node
// that holds it. The empty content of a block scalar has the offset of the
// node after it, and gives the path of its block scalar.
//
// NodePath reports false for a nil node, a comment, a document node, and a
// node whose path does not select it. An alias that does not resolve still
// gives its path. It cannot tell a node of another text apart, so such a
// node gives the path of whatever node the document holds at its offset.
func (x *Index) NodePath(r *paths.Resolver, node ast.Node) (paths.Path, bool) {
	if astnode.IsNil(node) {
		return paths.Path{}, false
	}

	switch node.(type) {
	case *ast.CommentGroupNode, *ast.CommentNode, *ast.DocumentNode:
		return paths.Path{}, false
	}

	tk := node.GetToken()
	if tk == nil || tk.Position == nil || !x.body.Holds(tk.Position.Offset) {
		return paths.Path{}, false
	}

	off := tk.Position.Offset
	at, key := x.owner(tk, false)

	switch {
	case isEntry(node):
		at, key = x.stepAt(off), false
	case x.firstEntryOf(x.stepAt(off), node):
		// A block mapping has the token of its first entry, which is not a
		// ":" when that entry has a "?" key and leaves out its value. So
		// the mapping, and not the type of its token, tells the entry
		// apart from the mapping that holds it.
		at, key = x.steps[x.stepAt(off)].parent, false
	case isEmptyText(node) && x.endsInBlockText(x.stepEndingAt(off), off):
		// The parser gives the empty content of a block scalar the offset
		// of the node after it. So the content belongs to the step that
		// ends at that offset, and not to the step that starts there.
		// Other empty text, such as the value of a tag that a flow element
		// writes alone, starts the step it belongs to.
		at = x.stepEndingAt(off)
		key = x.inKey(at, off)

	case key && node != astnode.Content(x.steps[at].entry().Key) &&
		sameNode(x.steps[at].entry().Value, node):
		// The parser gives the null of a value that an entry with a "?"
		// key leaves out the offset of the key. A null that the key holds,
		// as `? !!null` writes one, can have the same type and position
		// too. So the key of the step itself tells the two nulls apart.
		// For a node of another parse they stay alike, and the key's null
		// gives the entry path.
		key = false
	}

	path, ok := x.spell(r, at, key, false)
	if !ok || !x.selects(r, at) {
		return paths.Path{}, false
	}

	// The index does not hold a step below an alias. So an alias that does
	// not resolve can only be the node at the path itself. Its path still
	// names where the document writes it, as [Index.PathAt] gives it.
	// Other errors reject a node, such as one inside a collection that a
	// tag converts to a scalar.
	var aliasErr *paths.AliasError

	_, err := r.Node(path)
	if err != nil && !errors.As(err, &aliasErr) {
		return paths.Path{}, false
	}

	return path, true
}

// isEmptyText reports whether node is a string whose token does not hold
// any text, such as the empty content of a block scalar.
func isEmptyText(node ast.Node) bool {
	if _, ok := node.(*ast.StringNode); !ok {
		return false
	}

	return strings.Trim(node.GetToken().Origin, " \t\r\n") == ""
}

// stepEndingAt returns the index of the innermost step that starts before
// the offset off and whose tokens hold it, or -1 when no step does. Where
// [Index.stepAt] picks the step that starts at off, stepEndingAt picks the
// step that holds a token without text at off as its last token.
func (x *Index) stepEndingAt(off int) int {
	i := sort.Search(len(x.steps), func(i int) bool { return x.steps[i].lo >= off }) - 1

	for i >= 0 && off > x.steps[i].hi {
		i = x.steps[i].parent
	}

	return i
}

// endsInBlockText reports whether the key or the value of the step at
// index at is a block scalar whose content has its token at the offset
// off. It reports false for -1, which stands for the body.
func (x *Index) endsInBlockText(at, off int) bool {
	if at < 0 {
		return false
	}

	step := x.steps[at]
	if entry := step.entry(); entry != nil {
		return blockTextAt(entry.Key, off) || blockTextAt(entry.Value, off)
	}

	return blockTextAt(step.seq.Values[step.index], off)
}

// blockTextAt reports whether node, behind any anchor, tag, or `?`, is a
// block scalar whose content has its token at the offset off.
func blockTextAt(node ast.Node, off int) bool {
	block, ok := astnode.Content(node).(*ast.LiteralNode)
	if !ok || block.Value == nil {
		return false
	}

	tk := block.Value.GetToken()

	return tk != nil && tk.Position != nil && tk.Position.Offset == off
}

// firstEntryOf reports whether the step at index at is the first entry of
// node, a mapping. It reports false for -1, which stands for the body.
func (x *Index) firstEntryOf(at int, node ast.Node) bool {
	if at < 0 || x.steps[at].index != 0 || x.steps[at].mapping == nil {
		return false
	}

	return sameNode(x.steps[at].mapping, node)
}

// isEntry reports whether node is an entry of a mapping.
func isEntry(node ast.Node) bool {
	_, ok := node.(*ast.MappingValueNode)

	return ok
}

// sameNode reports whether a and b have the same type and the same
// position, as two parses of one text give one node. The position holds
// the line and the column as well as the offset, because the parser gives
// some nulls one offset and different columns.
func sameNode(a, b ast.Node) bool {
	if astnode.IsNil(a) || reflect.TypeOf(a) != reflect.TypeOf(b) {
		return false
	}

	ta, tb := a.GetToken(), b.GetToken()
	if ta == nil || ta.Position == nil || tb == nil || tb.Position == nil {
		return false
	}

	pa, pb := ta.Position, tb.Position

	return pa.Offset == pb.Offset && pa.Line == pb.Line && pa.Column == pb.Column
}

// selectPath returns the path of the node of the step at index at, ending
// in `~` when key is set, as [Index.OwnerPath] returns it with its two
// reports.
func (x *Index) selectPath(r *paths.Resolver, at int, key bool) (paths.Path, bool, bool) {
	path, ok := x.spell(r, at, key, false)
	if !ok || !x.selects(r, at) {
		return path, false, ok
	}

	_, err := r.Node(path)

	return path, err == nil, true
}

// MergedOwnerPath returns the path that [Index.OwnerPath] returns for tk,
// read through the `<<` merge keys of the document. The path names an
// entry that a merge key brings in as an entry of the mapping that holds
// the merge key, as a path through the merge reads it. It thus leaves out
// the `<<` key, and the index of a sequence there. A node inside the value
// of a merge key, such as an alias there, has the path of that mapping.
// The path might select another entry of the same key, so MergedOwnerPath
// does not report whether it selects the node. It reports false where
// OwnerPath reports that no path spells the node.
func (x *Index) MergedOwnerPath(r *paths.Resolver, tk *token.Token) (paths.Path, bool) {
	if tk == nil || tk.Position == nil || !x.body.Holds(tk.Position.Offset) {
		return paths.Path{}, false
	}

	at, key := x.owner(tk, x.values)

	return x.spell(r, at, key, true)
}

// MergedCutPath returns the path of the mapping that holds the outermost
// entry around tk whose key lacks a name, such as a collection, with r
// resolving the keys of the document. The path reads through the `<<`
// merge keys of the document, as [Index.MergedOwnerPath] does. No path
// spells the way below that entry, so the path of the mapping is the most
// that a path tells about tk. It reports false when every entry around tk
// has a key with a name, or when the body does not hold tk.
func (x *Index) MergedCutPath(r *paths.Resolver, tk *token.Token) (paths.Path, bool) {
	if tk == nil || tk.Position == nil || !x.body.Holds(tk.Position.Offset) {
		return paths.Path{}, false
	}

	cut, at := false, -1

	for i := x.stepAt(tk.Position.Offset); i >= 0; i = x.steps[i].parent {
		entry := x.steps[i].entry()
		if entry == nil {
			continue
		}

		if _, named := r.KeyName(entry.Key); !named {
			cut, at = true, x.steps[i].parent
		}
	}

	if !cut {
		return paths.Path{}, false
	}

	return x.spell(r, at, false, true)
}

// OwnerToken returns the token that a path to the node that
// [Index.OwnerPath] names for tk points at, as [paths.Resolver.Token]
// gives it for a path that selects that node. For a path that ends in `~`,
// that token is the key of the entry. It returns nil for a token that the
// body does not hold.
func (x *Index) OwnerToken(tk *token.Token) *token.Token {
	if tk == nil || tk.Position == nil || !x.body.Holds(tk.Position.Offset) {
		return nil
	}

	at, key := x.owner(tk, x.values)
	if at < 0 {
		return astnode.PathToken(x.root, astnode.Parent{})
	}

	step := x.steps[at]
	entry := step.entry()

	switch {
	case entry != nil && key:
		return astnode.KeyToken(entry)
	case entry != nil:
		return astnode.PathToken(entry.Value, astnode.Parent{Entry: entry})
	default:
		return astnode.PathToken(step.seq.Values[step.index], astnode.Parent{Sequence: step.seq, Index: step.index})
	}
}

// InKey reports whether tk lies in the key of an entry of a mapping, at
// any depth inside the key. It reports false for a token that the body
// does not hold.
func (x *Index) InKey(tk *token.Token) bool {
	if tk == nil || tk.Position == nil || !x.body.Holds(tk.Position.Offset) {
		return false
	}

	off := tk.Position.Offset

	return x.inKey(x.stepAt(off), off)
}

// owner returns the index of the step of the node that [Index.OwnerPath]
// finds for tk, a token that the body holds. It also reports whether tk
// lies in the key of the entry of that step. With values set, it reads tk
// as [Index.OfValues] describes.
func (x *Index) owner(tk *token.Token, values bool) (int, bool) {
	off := tk.Position.Offset
	at := x.stepAt(off)

	if at >= 0 && x.opens(at, tk, values) {
		return x.steps[at].parent, false
	}

	return at, x.inKey(at, off)
}

// opens reports whether tk is a token of the block collection that the
// step at index at starts, as its first entry or its first element. For a
// block mapping, that token is the ":" of its first entry or, with values
// set, the "?" of that entry.
func (x *Index) opens(at int, tk *token.Token, values bool) bool {
	step := x.steps[at]
	off := tk.Position.Offset

	if step.mapping == nil {
		return tk.Type == token.SequenceEntryType && step.index == 0 && step.lo == off
	}

	var start *token.Token

	switch tk.Type {
	case token.MappingValueType:
		// A first entry that lacks a ":" has a token of its key as its
		// token. When the key is a mapping, that token can be the ":" of
		// an entry in the key, which does not name the outer mapping.
		if !x.inKey(at, off) {
			start = step.mapping.GetToken()
		}

	case token.MappingKeyType:
		if values && step.index == 0 {
			start = yamldecode.ValueToken(step.mapping)
		}

	default:
	}

	return start != nil && start.Position != nil && start.Position.Offset == off
}

// inKey reports whether the offset off lies in the key of the entry of the
// step at index at. It reports false for an element, and for -1, which
// stands for the body.
func (x *Index) inKey(at, off int) bool {
	return at >= 0 && x.steps[at].key.Holds(off)
}

// spell returns the path of the node of the step at index at, or the root
// path for -1, ending in `~` when key is set. With merged set, the path
// leaves out each step through a `<<` merge key. It also leaves out each
// element of a sequence that a merge key holds. It reports false when a
// key on the way lacks a name, as [paths.Resolver.KeyName] reports, so a
// path cannot spell the node.
func (x *Index) spell(r *paths.Resolver, at int, key, merged bool) (paths.Path, bool) {
	var selectors []paths.Path

	for i := at; i >= 0; i = x.steps[i].parent {
		step := x.steps[i]

		if merged && x.mergeStep(i) {
			continue
		}

		entry := step.entry()
		if entry == nil {
			selectors = append(selectors, paths.Current().Index(step.index))

			continue
		}

		name, ok := r.KeyName(entry.Key)
		if !ok {
			return paths.Path{}, false
		}

		selectors = append(selectors, paths.Current().Child(name))
	}

	slices.Reverse(selectors)

	if key {
		selectors = append(selectors, paths.Current().Key())
	}

	return paths.Doc().Join(selectors...), true
}

// selects reports whether each entry on the way to the step at index at is
// the entry that its name selects in its mapping, with the names that
// [Index.spell] spells. It reports false when a lookup of a name returns
// an error or finds another entry. Every key on the way must have a name.
func (x *Index) selects(r *paths.Resolver, at int) bool {
	for i := at; i >= 0; i = x.steps[i].parent {
		step := x.steps[i]

		entry := step.entry()
		if entry == nil {
			continue
		}

		name, _ := r.KeyName(entry.Key)

		found, err := r.Entry(step.mapping, name)
		if err != nil || found != ast.Node(entry) {
			return false
		}
	}

	return true
}

// mergeStep reports whether the step at index at is an entry with a `<<`
// merge key, or an element of a sequence that such an entry holds.
func (x *Index) mergeStep(at int) bool {
	step := x.steps[at]

	if entry := step.entry(); entry != nil {
		return astnode.IsMergeKey(entry.Key)
	}

	if step.parent < 0 {
		return false
	}

	holder := x.steps[step.parent].entry()

	return holder != nil && astnode.IsMergeKey(holder.Key)
}
