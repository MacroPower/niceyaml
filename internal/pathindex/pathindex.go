// Package pathindex finds the path of the node that holds a token in a
// YAML document. It finds the node by the offset of the token.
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
// second case, the search then tries the steps that hold that step, from
// the inside out.
//
// Create instances with [New].
type Index struct {
	// The body of the document.
	root  ast.Node
	steps []step
	// The offsets of the tokens of the body.
	body astnode.Extent
	// Whether the "?" of the first key of a block mapping names the
	// mapping, and not the key. [Index.OfValues] sets it.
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
	// The index of the step that holds this one, or -1 for a step that the
	// body holds.
	parent int
	// The offsets of the tokens of the key of the entry, comments left
	// out. An element has the zero Extent.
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

// New creates a new [*Index] for a document with the given body. The Index
// of a body without content, as [astnode.HasContent] reports it, does not
// hold steps or offsets. Its methods then treat every offset as one
// outside the body.
func New(body ast.Node) *Index {
	if !astnode.HasContent(body) {
		return &Index{}
	}

	// The walk does not step into a key, but the count includes the
	// entries and the elements inside each key. So the count is never less
	// than the number of steps.
	var count stepCounter

	ast.Walk(&count, body)

	b := &builder{steps: make([]step, 0, int(count))}
	offsets := b.walk(body, -1)

	return &Index{root: body, steps: b.steps, body: offsets}
}

// stepCounter is an [ast.Visitor] that counts the entries of each mapping
// and the elements of each sequence it visits. [New] allocates the slice
// of steps for that count, so the slice does not grow when New adds the
// steps of a large document.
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
// anchor and a tag, and counts their own tokens too. It does not count
// comments.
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
// sequence belongs to its element. In a flow sequence, seq.Entries holds
// the "," before an element in place of a "-". That "," belongs to the
// sequence, so element does not count it.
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

// finish sets the offsets of the step at index id and returns them. When
// the node of the step does not hold a token with a position, no offset
// can find the step, so finish drops it. The offsets of a step hold those
// of every step under it. So a step without offsets does not hold any
// other step.
func (b *builder) finish(id int, offsets astnode.Extent) astnode.Extent {
	if !offsets.OK {
		b.steps = b.steps[:id]

		return offsets
	}

	b.steps[id].lo, b.steps[id].hi = offsets.Lo, offsets.Hi

	return offsets
}

// stepAt returns the index of the innermost step whose tokens hold the
// offset off, or -1 when the offset lies outside every step. A token
// without text, such as the empty content of a block scalar, can share its
// offset with the next node. The later step then holds the token with the
// text, and stepAt picks that step.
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
// The "-" of a block sequence belongs to its element. An offset in a
// collection but outside its entries and elements, such as that of a "["
// or a ",", gives the path of the collection.
//
// PathAt reports false for an offset outside the body. It also reports
// false when a key on the way to the node lacks a name. The same is true
// when a lookup of the name of a key there returns an error or selects
// another entry. The name of the earlier of two entries with one key
// selects the later entry. A lookup of a `<<` merge key returns an error
// when an alias that the key merges does not resolve.
//
// PathAt also reports false for a node below a tag that converts a
// collection, such as `!!str`, because r does not select anything there.
// [Index.SpelledPathAt] gives the path of such a node. A value that is an
// alias that does not resolve still gives its path.
func (x *Index) PathAt(r *paths.Resolver, off int) (paths.Path, bool) {
	if !x.body.Holds(off) {
		return paths.Path{}, false
	}

	at := x.stepAt(off)

	return x.nodePath(r, at, x.inKey(at, off))
}

// SpelledPathAt returns the path that [Index.PathAt] returns for the
// offset off. It also returns a path for a node below a tag that converts
// a collection, where PathAt reports false. That path spells the node and
// no other, but r does not select anything there. SpelledPathAt reports
// false everywhere else that PathAt does.
func (x *Index) SpelledPathAt(r *paths.Resolver, off int) (paths.Path, bool) {
	if !x.body.Holds(off) {
		return paths.Path{}, false
	}

	at := x.stepAt(off)

	return x.ownPath(r, at, x.inKey(at, off))
}

// HolderPath returns the path of the innermost entry or element around the
// offset off that r selects by its path. An offset in the key of an entry
// gives the path of the entry, without the `~` that [Index.PathAt] adds.
// HolderPath skips an entry or an element whose value is an alias that
// does not resolve, because r returns an error for its path. PathAt
// returns that path. HolderPath returns the root path when r does not
// select any entry or element around the offset, and for an offset outside
// the body.
//
// The bool result reports whether HolderPath skipped an entry or an
// element that holds the offset.
func (x *Index) HolderPath(r *paths.Resolver, off int) (paths.Path, bool) {
	if !x.body.Holds(off) {
		return paths.Doc(), false
	}

	at := x.stepAt(off)

	for i := at; i >= 0; i = x.steps[i].parent {
		if path, selected, _ := x.selectPath(r, i, false); selected {
			return path, i != at
		}
	}

	return paths.Doc(), at >= 0
}

// SitePath returns the path of the node that holds the token at offset
// off, as the document spells it, with r resolving the keys of the
// document. The node is the innermost entry of a mapping or element of a
// sequence around the offset, as [Index.PathAt] finds it. When key is
// true, the node is the collection that holds that entry or element. The
// root path stands for an offset outside every entry and element.
//
// SitePath returns the path of the node even when a lookup of that path
// selects another node, as for the earlier of two entries with one key.
// But it does not name a `<<` merge entry, or an entry whose key lacks a
// name, such as a collection. For an offset inside such entries, the node
// is the mapping that holds the outermost of them, whether key is true or
// false.
//
// The bool result reports whether the offset lies in the key of the entry
// that the path names. The path of that key is the returned path with a
// `~` at its end.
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

// OwnerPath returns the path of the node that the go-yaml decoder names
// when it reports tk. The second result reports whether the path selects
// that node, and the third whether any path spells it. Both are false for
// a nil token and for a token that the body does not hold. A path below a
// tag that converts a collection spells the node but does not select it,
// because r does not select anything there.
//
// The node is the innermost one around the token, as [Index.PathAt] finds
// it, except for the token of a block collection. The token of a block
// mapping is the ":" of its first entry, and the token of a block sequence
// is the "-" of its first element. The decoder reports a mapping or a
// sequence by that token, and never the entry or the element. So such a
// token gives the path of the collection.
//
// The parser makes a null for a value that the document leaves out, at the
// offset of the ":" or the "-" before it. OwnerPath tells that null apart
// by its type, so the null gives the path of the entry or the element.
//
// The "?" of an explicit key gives the path of the key, because it is the
// token of the [*ast.MappingKeyNode]. In an Index from [Index.OfValues],
// the "?" of the first key of a block mapping gives the path of the
// mapping.
//
// An entry can lack a ":", such as the entry of "{a}", or an entry that
// holds only a "?" and a key. Its null and the entry itself then have a
// token at the offset of a token of the key. So does a block mapping when
// that entry is its first one. Each of those tokens gives the path of the
// key.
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
// [Index.MergedOwnerPath], and [Index.OwnerToken] of the result read that
// "?" as the token of the mapping, and not as the token of the key.
func (x *Index) OfValues() *Index {
	c := *x
	c.values = true

	return &c
}

// NodePath returns the path of node and true when that path selects node.
// The node is one of the document, or one of another parse of the same
// text.
//
// NodePath finds the node by the offset of its token, as [Index.OwnerPath]
// does. Nodes of different types can share that offset, and NodePath tells
// them apart.
//
// A block mapping has the token of its first entry, an
// [*ast.MappingValueNode]. That token is the ":" of the entry, or a token
// of the key when the entry has a "?" key and does not have a ":". The
// entry gives its own path. The mapping gives the path of the entry or
// element that holds the mapping, or the root path for the body.
//
// The empty content of a block scalar has the offset of the node after it.
// It gives the path of its block scalar.
//
// NodePath reports false for a nil node, a comment, a document node, and a
// node whose path does not select it. An alias that does not resolve still
// gives its path, unless it is a key or a `<<` merge key merges it. Such a
// key lacks a name, and a lookup of such a merge key returns an error.
//
// NodePath cannot recognize a node of another text. Such a node gives the
// path of whatever node the document holds at its offset.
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
		// A block mapping has the token of its first entry. That token is
		// not a ":" when the entry has a "?" key and does not have a ":".
		// So the case compares node with the mapping of the step, and does
		// not check the type of the token.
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
		// An entry can leave out both its ":" and its value. The parser
		// then makes a null for the value, at the offset of the key. A
		// null that the key holds, as `? !!null` writes one, can have the
		// same type and position. So the case compares node with the key
		// of the step to tell the two nulls apart. A node of another parse
		// is never that key, so the null of its key gives the path of the
		// entry.
		key = false
	}

	return x.nodePath(r, at, key)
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
// the offset off and whose tokens hold it, or -1 when no step does. When a
// step starts at off, [Index.stepAt] picks that step. But stepEndingAt
// picks a step that starts earlier, such as one whose last token does not
// hold text and lies at off.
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
// position. Two parses of one text give each node the same type and
// position. The position holds the line and the column as well as the
// offset, because the parser gives some nulls one offset and different
// columns. It reports false when a is nil or when either node lacks a
// position.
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
// in `~` when key is set. It also returns the two reports of
// [Index.OwnerPath].
func (x *Index) selectPath(r *paths.Resolver, at int, key bool) (paths.Path, bool, bool) {
	path, ok := x.spell(r, at, key, false)
	if !ok || !x.selects(r, at) {
		return path, false, ok
	}

	_, err := r.Node(path)

	return path, err == nil, true
}

// MergedOwnerPath returns the path that [Index.OwnerPath] returns for tk,
// read through the `<<` merge keys of the document. A path through a merge
// reads an entry that a merge key brings in as an entry of the mapping
// that holds the merge key. So the path leaves out the `<<` key, and the
// index of an element when the merge key holds a sequence. The value of a
// merge key has the path of that mapping, and so does each element when
// the value is a sequence. The merge key itself has that path with a `~`
// at its end.
//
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

// OwnerToken returns the token that a path to a node points at, for the
// node that [Index.OwnerPath] names for tk. When the path selects that
// node, the token is the one that [paths.Resolver.Token] returns for the
// path. For a path that ends in `~`, it is the token of the key, as
// [astnode.KeyToken] returns it. OwnerToken returns nil for a nil token
// and for a token that the body does not hold.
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

// opens reports whether tk names a block collection by its first entry or
// its first element, which is the step at index at. For a block sequence,
// tk is then the "-" of the element. For a block mapping, it is the ":" of
// the entry or, with values set, the "?" of the entry.
func (x *Index) opens(at int, tk *token.Token, values bool) bool {
	step := x.steps[at]
	off := tk.Position.Offset

	if step.mapping == nil {
		return tk.Type == token.SequenceEntryType && step.index == 0 && step.lo == off
	}

	var start *token.Token

	switch tk.Type {
	case token.MappingValueType:
		// When the first entry lacks a ":", the token of the mapping is a
		// token of the key of that entry. When that key is a mapping, the
		// token can be the ":" of an entry in the key, which does not name
		// the outer mapping.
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

// nodePath returns the path of the node of the step at index at, or the
// root path for -1, ending in `~` when key is set. It reports false when
// the path does not select that node. An alias that does not resolve still
// gives its path.
func (x *Index) nodePath(r *paths.Resolver, at int, key bool) (paths.Path, bool) {
	path, ok := x.ownPath(r, at, key)
	if !ok {
		return paths.Path{}, false
	}

	// The index does not hold a step below an alias. So an alias that does
	// not resolve can only be the node at the path itself. Its path still
	// names where the document writes it. Any other error rejects the
	// node, such as one inside a collection that a tag converts to a
	// scalar.
	var aliasErr *paths.AliasError

	_, err := r.Node(path)
	if err != nil && !errors.As(err, &aliasErr) {
		return paths.Path{}, false
	}

	return path, true
}

// ownPath returns the path that [Index.spell] gives for the step at index
// at. It reports false when a key on the way lacks a name, and when the
// name of an entry on the way does not select that entry, as
// [Index.selects] reports.
func (x *Index) ownPath(r *paths.Resolver, at int, key bool) (paths.Path, bool) {
	path, ok := x.spell(r, at, key, false)
	if !ok || !x.selects(r, at) {
		return paths.Path{}, false
	}

	return path, true
}

// spell returns the path of the node of the step at index at, or the root
// path for -1, ending in `~` when key is set. With merged set, the path
// leaves out each entry with a `<<` merge key and each element of a
// sequence that such an entry holds. It reports false when a key on the
// way lacks a name, as [paths.Resolver.KeyName] reports, because no path
// spells the node then.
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
// the entry that its name selects in its mapping. The names are the ones
// that [Index.spell] writes. It reports false when a lookup of a name
// returns an error or finds another entry. Every key on the way must have
// a name, so callers call spell first. It does not check for a tag that
// converts a collection. [Index.nodePath] rejects a node below such a tag.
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
