package paths

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/aliaslimit"
	"go.jacobcolvin.com/niceyaml/internal/astnode"
)

// match is one node a path resolved to. The entry field holds the mapping
// entry that holds the node when the last selector picked a mapping key.
// The seq field holds the sequence that holds the node when the last
// selector picked an element. The index field holds the index of the node
// in that sequence.
//
// The keyless field is set where a `~` selector did not find a key, as
// [match.key] describes. Such a match keeps the node, entry, seq, and
// index fields of the match before the `~`. It is where the path points,
// for [Resolver.Token], but it does not select a node.
//
// The segs field holds the selectors that name the node alone. They are
// the selectors that the resolve has applied so far, and the resolve
// replaces each wildcard with the selectors that name what it matched. A
// `[*]` becomes the index it matched, and a `.*` becomes the name of the
// entry it matched. A `..name` or `..*` becomes the selectors down to the
// node it found.
//
// The order field holds one place for each step of the walk that reached
// the node. A step into a mapping adds the index of the entry, and a step
// into a sequence adds the index of the element. A step to the key of an
// entry adds -1, so a key comes before its value. Comparing two orders
// puts the matches in document order along the path. An entry that a `<<`
// merge key brings in takes the place of that merge key. A node reached
// through an alias takes the place of the alias.
type match struct {
	node    ast.Node
	entry   *ast.MappingValueNode
	seq     *ast.SequenceNode
	segs    []segment
	order   []int
	index   int
	keyless bool
}

// with returns the match at node that extends m. It appends seg to the
// selectors of m and ord to the order of m, in place. A resolve of a path
// of k selectors thus takes time in proportion to k rather than to k
// squared. The result can share the spare capacity of m, so at most one
// match can safely extend m. A selector that reaches several nodes from m
// clips m first. Each of its matches then copies the selectors and the
// order of m rather than writing past their end.
func (m match) with(node ast.Node, entry *ast.MappingValueNode, seg segment, ord ...int) match {
	return match{node: node, entry: entry, segs: append(m.segs, seg), order: append(m.order, ord...)}
}

// element returns the match at element i of seq that extends m, as
// [match.with] extends it, with the `[n]` selector that names the element.
func (m match) element(seq *ast.SequenceNode, i int) match {
	next := m.with(seq.Values[i], nil, segment{kind: segmentIndex, index: i}, i)
	next.seq, next.index = seq, i

	return next
}

// parent returns what holds the node of m, for [astnode.PathToken].
func (m match) parent() astnode.Parent {
	return astnode.Parent{Entry: m.entry, Sequence: m.seq, Index: m.index}
}

// key returns the match for the `~` selector applied to m. The match is
// the key of the entry that m holds. Either way, key appends the `~` to
// the selectors, as the path wrote it.
//
// Where m does not hold an entry, or its entry does not have a key, the
// `~` does not find a key. A sequence element and the root are such
// matches. The result is then m itself, marked keyless. It does not select
// a node. It keeps what m points at, so an error at the path still has a
// place in the source.
//
// The match drops the `?` of an explicit key but keeps the anchors and
// tags on the key, as a match of a value keeps those on the value. A tag
// thus decides how the key decodes, as it does when the decoder reads the
// mapping.
func (m match) key() match {
	seg := segment{kind: segmentKey}

	if m.entry == nil || astnode.Content(m.entry.Key) == nil {
		next := m.with(m.node, m.entry, seg)
		next.seq, next.index = m.seq, m.index
		next.keyless = true

		return next
	}

	key := ast.Node(m.entry.Key)
	if explicit, ok := key.(*ast.MappingKeyNode); ok {
		key = explicit.Value
	}

	return m.with(key, nil, seg, -1)
}

// resolver walks a document for the selectors of a [Path]. Its binding
// function returns the [*aliasBinding] of the document, and its first call
// reads the document. A resolver thus reads the document only when it
// follows an alias or weighs a match against the size of the document.
//
// The keys map holds the [*mappingKeys] of each mapping that a lookup or a
// recursive walk has read. A later lookup or walk in that mapping thus
// finds a key without reading its entries again. A [Resolver] can serve
// several goroutines, so the map is a [sync.Map], and the binding function
// reads the document once.
//
// Create instances with [newResolver].
type resolver struct {
	binding func() *aliasBinding
	// Returns the node that an alias of a name reads in the anchor of that
	// name that a reference document defines, as [WithReferenceAnchors]
	// sets it, or nil.
	references func(name string) (ast.Node, bool)
	keys       sync.Map
	// Turns off the limits that [resolver.excessive] and
	// [resolver.excessiveMerging] apply, as [WithAliasLimit] sets it.
	unlimited bool
}

// aliasBinding holds what a [resolver] reads from the aliases of its
// document. The targets map holds the anchor each alias refers to. The
// enclosed set holds each alias that lies inside the content of the anchor
// it refers to, other than one that a `<<` merge key names. The decoder
// reads such an alias as null, so the alias does not resolve.
//
// The holders map holds the tag right above each anchor that comes after a
// tag, as in `!!str &k 5`. The parser puts such an anchor under the tag,
// but YAML puts the tag and the anchor on one node. An alias of the anchor
// thus reads the tag too, as [resolver.aliasValue] gives it.
//
// The nodes field counts the nodes of the document. [resolver.excessive]
// weighs the matches of a selector against that count, and
// [resolver.excessiveMerging] weighs the merge reads of a selector or of
// an [EntryFinder] against it.
type aliasBinding struct {
	targets  map[*ast.AliasNode]*ast.AnchorNode
	enclosed map[*ast.AliasNode]bool
	holders  map[*ast.AnchorNode]*ast.TagNode
	nodes    int
}

// noBinding returns the binding of a [resolver] without a document, which
// does not hold an alias or a node. Every such resolver shares it and only
// reads it.
func noBinding() *aliasBinding {
	return emptyBinding
}

var (
	// The binding that [noBinding] returns.
	emptyBinding = &aliasBinding{}

	// The error of an alias without a name, which only a hand-built tree
	// holds. It wraps [ErrAlias] and does not match any reason.
	errNoAliasName = fmt.Errorf("%w: alias has no name", ErrAlias)

	// Matches the error of an alias inside the content of the anchor it
	// refers to, which the decoder reads as null.
	errEnclosed = errors.New("alias lies inside its anchor")
)

// mappingKeys indexes the entries of one mapping for [resolver.lookup] and
// [recursiveWalk.descend]. The names map holds the index of the last entry
// with each key name. The merges slice holds the index of each `<<` entry,
// in document order. The names map leaves out an entry whose key does not
// have a name, as [resolver.keyName] reports it, so a lookup never finds
// that entry.
//
// The decoder keeps a merge key apart from a real key whose text is `<<`,
// such as an alias key. The names map thus holds the last merge key under
// `<<` only when the mapping does not hold a real key of that name.
// [resolver.lookup] selects that merge key only when it does not find such
// a real key in any merge source either.
type mappingKeys struct {
	names  map[string]int
	merges []int
}

// mappingKeys returns the [*mappingKeys] of mapping, and reads its entries
// the first time a lookup or walk asks for them. Two goroutines that ask
// at the same time might each read the entries, and each gets an index
// with the same contents.
func (r *resolver) mappingKeys(mapping *ast.MappingNode) *mappingKeys {
	if cached, ok := r.keys.Load(mapping); ok {
		if keys, ok := cached.(*mappingKeys); ok {
			return keys
		}
	}

	keys := &mappingKeys{names: make(map[string]int, len(mapping.Values))}

	for i, entry := range mapping.Values {
		if entry == nil {
			continue
		}

		if astnode.IsMergeKey(entry.Key) {
			keys.merges = append(keys.merges, i)

			continue
		}

		if name, ok := r.keyName(entry.Key); ok {
			keys.names[name] = i
		}
	}

	if n := len(keys.merges); n > 0 {
		last := keys.merges[n-1]
		name, named := r.keyName(mapping.Values[last].Key)

		if _, ok := keys.names[name]; named && !ok {
			keys.names[name] = last
		}
	}

	r.keys.Store(mapping, keys)

	return keys
}

// newResolver creates a new [*resolver] for doc. The first call of its
// binding function reads doc with [bindAliases].
func newResolver(doc *ast.DocumentNode) *resolver {
	return &resolver{binding: sync.OnceValue(func() *aliasBinding { return bindAliases(doc) })}
}

// bindAliases returns the [*aliasBinding] of doc.
//
// It binds each alias to the last anchor of its name before it in doc. An
// anchor counts from where it starts and again where its content ends. For
// the aliases after it, the anchor thus wins over an anchor of the same
// name inside its content.
//
// At each `<<` merge key, newResolver reads again each mapping that the
// merge key brings in, so the anchors of that mapping count again there.
// Some anchors sit on the value of a `<<` merge key or on an element of a
// sequence there. Such an anchor counts for the aliases that other merge
// keys name. It counts for an alias in a value only when doc does not
// define another anchor of its name before that alias, as [anchorSet]
// describes.
//
// The decoder of goccy/go-yaml binds some aliases of reused anchor names
// otherwise. Into an interface, it binds an alias after an anchor on a
// merge value to the last other anchor of its name, even one after the
// alias. It looks up each alias of a merged mapping again at the merge
// key. It reads an alias inside the content of an anchor of its name as
// null, even after an inner anchor of that name.
//
// After it binds every alias, bindAliases counts the nodes of doc,
// comments included, and records the tag right above each anchor that
// comes after a tag. The enclosed set of the result holds each alias that
// the binder found inside the content of the anchor it refers to, other
// than one that a `<<` merge key names.
func bindAliases(doc *ast.DocumentNode) *aliasBinding {
	b := &aliasBinder{
		anchors:  newAnchorSet(),
		targets:  map[*ast.AliasNode]*ast.AnchorNode{},
		merged:   map[*ast.MappingNode]anchorSet{},
		pending:  map[*ast.MappingNode]*mergedRead{},
		open:     map[*ast.MappingNode]bool{},
		watched:  map[ast.Node]bool{},
		merges:   map[*ast.AliasNode]bool{},
		inside:   map[*ast.AnchorNode]bool{},
		enclosed: map[*ast.AliasNode]bool{},
		version:  1,
	}

	ast.Walk(b, doc.Body)

	var (
		nodes   int
		holders map[*ast.AnchorNode]*ast.TagNode
	)

	astnode.Inspect(doc.Body, func(node ast.Node) bool {
		nodes++

		if tag, ok := node.(*ast.TagNode); ok {
			if anchor, ok := tag.Value.(*ast.AnchorNode); ok && !astnode.IsNil(anchor) {
				if holders == nil {
					holders = map[*ast.AnchorNode]*ast.TagNode{}
				}

				holders[anchor] = tag
			}
		}

		return true
	})

	enclosed := map[*ast.AliasNode]bool{}

	for alias := range b.enclosed {
		if !b.merges[alias] {
			enclosed[alias] = true
		}
	}

	return &aliasBinding{targets: b.targets, enclosed: enclosed, holders: holders, nodes: nodes}
}

// anchorSet holds the anchors that the binder has recorded so far, in two
// maps. The nodes map holds the last anchor of each name. The values map
// holds the last anchor of each name outside the values of `<<` merge
// keys. Some anchors sit on the value of a merge key or on an element of a
// sequence there. Such an anchor goes into the nodes map alone, because it
// counts for an alias in a value only when no other anchor of its name
// comes before the alias.
//
// An alias in a value refers to the anchor in the values map. When the
// values map does not hold an anchor of its name, the alias refers to the
// one in the nodes map. An alias that a merge key names refers to the
// anchor in the nodes map.
//
// Create instances with [newAnchorSet].
type anchorSet struct {
	nodes  map[string]*ast.AnchorNode
	values map[string]*ast.AnchorNode
}

// newAnchorSet creates a new empty [anchorSet].
func newAnchorSet() anchorSet {
	return anchorSet{nodes: map[string]*ast.AnchorNode{}, values: map[string]*ast.AnchorNode{}}
}

// record records anchor under name in both maps. It skips a nil name.
func (s anchorSet) record(name *token.Token, anchor *ast.AnchorNode) {
	if name == nil {
		return
	}

	s.nodes[name.Value] = anchor
	s.values[name.Value] = anchor
}

// valueTarget returns the anchor that an alias in a value refers to when
// it names name, and whether it refers to any.
func (s anchorSet) valueTarget(name string) (*ast.AnchorNode, bool) {
	if target, ok := s.values[name]; ok {
		return target, true
	}

	target, ok := s.nodes[name]

	return target, ok
}

// add records every anchor of other over the ones of s, each in the map
// that holds it in other.
func (s anchorSet) add(other anchorSet) {
	maps.Copy(s.nodes, other.nodes)
	maps.Copy(s.values, other.values)
}

// aliasBinder binds aliases to anchors while [ast.Walk] visits a document
// in order. The anchors set holds the anchors that the walk has visited so
// far, and the targets map holds the anchor each visited alias refers to.
// Walk visits an anchor before its content, so an alias inside that
// content refers to the anchor around it. The binder records the anchor
// again after it walks the content. An alias after the content thus refers
// to that anchor rather than to one of the same name inside it.
//
// The merged map holds the anchors that merging a mapping records, from
// [aliasBinder.mergedAnchors], for each mapping that a merge key has
// brought in through an alias. It holds them only when that result holds
// for every later merge. The pending map holds the other results that
// mergedAnchors has read, each with the state it depends on. The open map
// holds the anchored and merged mappings that the walk is inside of, and
// the ones that mergedAnchors is reading. A merge that reaches an open
// mapping closes a cycle of merges, and it brings in nothing there.
//
// The watched set holds each mapping and alias that a result in the
// pending map depends on. The version field counts the changes to the
// state of a watched node. A result that held at one version thus holds
// until the next, as [aliasBinder.holds] describes.
//
// The merges set holds each alias that a `<<` merge key names and that the
// binder has bound.
//
// The inside set holds the anchors whose content the walk is inside. The
// enclosed set holds each alias that the binder bound to an anchor in the
// inside set. Each such alias lies inside the content of the anchor it
// refers to. A `<<` merge key does not bring in a mapping through such an
// alias, as [aliasBinder.findSources] describes.
type aliasBinder struct {
	anchors  anchorSet
	targets  map[*ast.AliasNode]*ast.AnchorNode
	merged   map[*ast.MappingNode]anchorSet
	pending  map[*ast.MappingNode]*mergedRead
	open     map[*ast.MappingNode]bool
	watched  map[ast.Node]bool
	merges   map[*ast.AliasNode]bool
	inside   map[*ast.AnchorNode]bool
	enclosed map[*ast.AliasNode]bool
	version  int
}

// Visit records an anchor or binds an alias, then returns b so [ast.Walk]
// continues into the children of node. It walks the content of an anchor
// and the entry of a `<<` merge key itself and returns nil for them.
//
// It returns nil for a nil node, including a typed nil that a hand-built
// tree might hold. Walk then stops rather than reading the fields behind
// that node.
func (b *aliasBinder) Visit(node ast.Node) ast.Visitor {
	if astnode.IsNil(node) {
		return nil
	}

	switch n := node.(type) {
	case *ast.AnchorNode:
		name := astnode.Token(n.Name)
		b.anchors.record(name, n)

		b.within([]*ast.AnchorNode{n}, func() {
			if mapping := anchoredMapping(n.Value); mapping != nil {
				b.walkOpen(mapping)
			} else {
				ast.Walk(b, n.Value)
			}
		})

		// An anchor counts again where its content ends, over any anchor
		// of the same name inside it.
		b.anchors.record(name, n)

		return nil

	case *ast.AliasNode:
		name := astnode.Token(n.Value)
		if name == nil {
			return b
		}

		if target, ok := b.anchors.valueTarget(name.Value); ok {
			b.bind(n, target)
		}

	case *ast.MappingValueNode:
		if astnode.IsMergeKey(n.Key) {
			ast.Walk(b, n.Key)
			b.merge(n.Value)

			return nil
		}
	}

	return b
}

// merge walks the value of a `<<` merge key in the order the decoder reads
// it. [aliasBinder.findSources] records the anchors and binds the aliases
// on the way to each mapping the value merges. Then merge walks each
// inline mapping, and records again the anchors of each mapping an alias
// brings in.
func (b *aliasBinder) merge(value ast.Node) {
	sources, _ := b.findSources(value, b.anchors.nodes, true)

	for _, src := range sources {
		if src.inline {
			b.within(src.anchors, func() { b.walkOpen(src.mapping) })

			continue
		}

		b.anchors.add(b.mergedAnchors(src.mapping).anchors)
	}
}

// mergeSource is a mapping a `<<` merge key brings in. The inline field
// reports whether the value of the merge key holds the mapping itself,
// rather than an alias to it. For an inline mapping, the anchors slice
// holds the anchors in the value of the merge key whose content holds the
// mapping.
type mergeSource struct {
	mapping *ast.MappingNode
	anchors []*ast.AnchorNode
	inline  bool
}

// findSources returns the mappings that a `<<` merge key with value brings
// in, in the order the decoder reads them. It looks through the anchors,
// tags, and aliases on value and on each element of a sequence of them.
// The decoder does the same before it reads any of the mappings.
// FindSources records each anchor on the way into nodes, the nodes map of
// an [anchorSet]. It follows an alias to the anchor that the alias is
// bound to, and stops at an alias it has already followed. It also returns
// each alias it stops at because the alias is not bound.
//
// FindSources also stops at an alias in the enclosed set of the binder.
// Such an alias lies inside the content of the anchor it refers to. The
// decoder rejects a merge key that names such an alias, so the merge
// brings in nothing through the alias, as for the merge of *a in "a: &a
// [{<<: *a}]".
//
// With bind set, findSources binds each alias of value itself to the
// anchor of its name in nodes. It also walks any other node of value where
// the decoder expects a mapping, so the aliases inside that node bind too.
func (b *aliasBinder) findSources(
	value ast.Node, nodes map[string]*ast.AnchorNode, bind bool,
) ([]mergeSource, []*ast.AliasNode) {
	var (
		sources []mergeSource
		unbound []*ast.AliasNode
	)

	// The wrap slice holds the anchors in value whose content holds node.
	var find func(node ast.Node, wrap []*ast.AnchorNode, inline, top bool)

	find = func(node ast.Node, wrap []*ast.AnchorNode, inline, top bool) {
		var followed []*ast.AliasNode

		for !astnode.IsNil(node) {
			switch n := node.(type) {
			case *ast.AnchorNode:
				if name := astnode.Token(n.Name); name != nil {
					nodes[name.Value] = n
				}

				if inline {
					wrap = append(slices.Clip(wrap), n)
				}

				node = n.Value

			case *ast.TagNode:
				node = n.Value
			case *ast.AliasNode:
				if slices.Contains(followed, n) {
					return
				}

				followed = append(followed, n)

				if bind && inline {
					b.within(wrap, func() { b.bindMergeAlias(n, nodes) })
				}

				target, ok := b.targets[n]
				if !ok {
					unbound = append(unbound, n)

					return
				}

				if b.enclosed[n] {
					return
				}

				node, inline = target.Value, false

			case *ast.MappingNode:
				src := mergeSource{mapping: n, inline: inline}
				if inline {
					src.anchors = wrap
				}

				sources = append(sources, src)

				return

			case *ast.SequenceNode:
				if top {
					for _, v := range n.Values {
						find(v, wrap, inline, false)
					}
				} else if bind && inline {
					b.within(wrap, func() { ast.Walk(b, n) })
				}

				return

			default:
				if bind && inline {
					b.within(wrap, func() { ast.Walk(b, n) })
				}

				return
			}
		}
	}

	find(value, nil, true, true)

	return sources, unbound
}

// bindMergeAlias binds alias to the anchor of its name in nodes and adds
// alias to the merges set. A `<<` merge key names alias, and nodes is the
// nodes map of an [anchorSet].
func (b *aliasBinder) bindMergeAlias(alias *ast.AliasNode, nodes map[string]*ast.AnchorNode) {
	name := astnode.Token(alias.Value)
	if name == nil {
		return
	}

	if target, ok := nodes[name.Value]; ok {
		b.merges[alias] = true
		b.bind(alias, target)
	}
}

// bind binds alias to target. It adds alias to the enclosed set when the
// walk is inside the content of target.
func (b *aliasBinder) bind(alias *ast.AliasNode, target *ast.AnchorNode) {
	b.targets[alias] = target

	if b.inside[target] {
		b.enclosed[alias] = true
	}

	b.touch(alias)
}

// within calls walk with each of anchors in the inside set, and then
// removes the ones that were not in the set before. The walk is inside the
// content of each of anchors.
func (b *aliasBinder) within(anchors []*ast.AnchorNode, walk func()) {
	var added []*ast.AnchorNode

	for _, anchor := range anchors {
		if !b.inside[anchor] {
			b.inside[anchor] = true
			added = append(added, anchor)
		}
	}

	defer func() {
		for _, anchor := range added {
			delete(b.inside, anchor)
		}
	}()

	walk()
}

// setOpen records whether the walk, or [aliasBinder.mergedAnchors], is
// inside mapping.
func (b *aliasBinder) setOpen(mapping *ast.MappingNode, open bool) {
	if open {
		b.open[mapping] = true
	} else {
		delete(b.open, mapping)
	}
}

// touch starts a new version when a result in the pending map depends on
// node. Callers call touch after the state of node changes.
func (b *aliasBinder) touch(node ast.Node) {
	if b.watched[node] {
		b.version++
	}
}

// mergedRead is the result of [aliasBinder.mergedAnchors]. The anchors set
// holds the anchors that merging a mapping records. The final field
// reports whether they hold for every later merge of the mapping.
//
// The mapping field holds the mapping that the result is for. The unbound
// set holds each alias of a merge key that the read found unbound. The
// reads slice holds the non-final results of the mappings that the read
// merged. A result that holds any such alias or result is not final.
//
// A result that is not final holds as long as the state it read stays the
// same:
//
//   - Its mapping does not have a final result yet.
//   - Each of its unbound aliases stays unbound.
//   - Each of its reads holds.
//
// The checked field holds the version at which [aliasBinder.holds] last
// checked the result, and the held field holds what that check found.
type mergedRead struct {
	anchors anchorSet
	mapping *ast.MappingNode
	unbound map[*ast.AliasNode]bool
	reads   []*mergedRead
	checked int
	final   bool
	held    bool
}

// mergedAnchors returns the anchors that count again when a `<<` merge key
// brings mapping in. Those are the last anchor of each name in mapping, in
// document order. A `<<` merge key inside mapping counts the anchors of
// the mappings it merges. MergedAnchors finds the mappings that those
// merge keys bring in through the aliases as Visit bound them.
//
// A merge that reaches a mapping that the walk or mergedAnchors is inside
// closes a cycle of merges, and the decoder rejects the document. The
// decoder rejects the merge of an alias whose content it is reading as a
// merge key that loops back to its anchor. Otherwise, it reads the merges
// of the cycle until it passes its maximum depth. For an open mapping,
// mergedAnchors thus returns an empty result that is final, so the merge
// brings in nothing there. It does not keep that result, because a merge
// after the walk leaves the mapping brings in all of it. No result depends
// on which mappings are open, so mergedAnchors reads each mapping at most
// once at each version.
//
// An alias that Visit has not bound yet can bring in a mapping after it
// binds. The result is not final when one of those merge keys names such
// an alias.
//
// MergedAnchors keeps a final result in the merged map. It keeps any other
// result in the pending map, and reuses that result as long as the result
// holds. A result that is not final refers to the results it merged rather
// than copying what they depend on. Each read thus adds only the merge
// keys of its own mapping.
func (b *aliasBinder) mergedAnchors(mapping *ast.MappingNode) *mergedRead {
	if anchors, ok := b.merged[mapping]; ok {
		return &mergedRead{anchors: anchors, final: true}
	}

	if b.open[mapping] {
		return &mergedRead{anchors: anchorSet{}, final: true}
	}

	if read, ok := b.pending[mapping]; ok && b.holds(read) {
		return read
	}

	b.setOpen(mapping, true)

	r := &anchorReader{
		binder:  b,
		anchors: newAnchorSet(),
		unbound: map[*ast.AliasNode]bool{},
		final:   true,
	}
	ast.Walk(r, mapping)

	b.setOpen(mapping, false)

	read := &mergedRead{
		anchors: r.anchors,
		mapping: mapping,
		unbound: r.unbound,
		reads:   r.reads,
		final:   r.final,
	}

	if read.final {
		b.merged[mapping] = read.anchors
		b.touch(mapping)

		return read
	}

	// The result holds until mapping has a final result or one of its
	// unbound aliases binds.
	b.watched[mapping] = true
	for alias := range read.unbound {
		b.watched[alias] = true
	}

	b.pending[mapping] = read

	return read
}

// holds reports whether read still holds, as [mergedRead] describes. The
// read argument is a result of [aliasBinder.mergedAnchors] that is not
// final.
//
// Every mapping and alias that a result depends on is in the watched set,
// so a result that held at the current version still holds. The checked
// and held fields of each result keep what the last check found. A chain
// of results that merge the ones before them thus costs one check for each
// result at each version.
func (b *aliasBinder) holds(read *mergedRead) bool {
	if read.checked == b.version {
		return read.held
	}

	_, final := b.merged[read.mapping]
	held := !final

	for alias := range read.unbound {
		if _, ok := b.targets[alias]; ok {
			held = false
		}
	}

	for _, sub := range read.reads {
		if !held {
			break
		}

		held = b.holds(sub)
	}

	read.checked, read.held = b.version, held

	return held
}

// anchorReader collects the anchors that [aliasBinder.mergedAnchors]
// returns while [ast.Walk] visits a mapping. The anchors set holds the
// anchors that the reader has recorded so far, and the final field reports
// whether the result holds for every merge. The unbound set and the reads
// slice hold the state that the result depends on, as [mergedRead]
// describes.
type anchorReader struct {
	binder  *aliasBinder
	anchors anchorSet
	unbound map[*ast.AliasNode]bool
	reads   []*mergedRead
	final   bool
}

// Visit records an anchor, or at a `<<` merge key the anchors of the
// mappings it merges. It walks the content of an anchor itself and records
// the anchor again after it, as [aliasBinder.Visit] does.
//
// Visit returns nil for an anchor and for the entry of a merge key. It
// also returns nil for a nil node, including a typed nil that a hand-built
// tree might hold. It returns nil for an alias because the merge does not
// record any anchor from the content of an alias. It returns r for any
// other node, so [ast.Walk] continues into the children of that node.
func (r *anchorReader) Visit(node ast.Node) ast.Visitor {
	if astnode.IsNil(node) {
		return nil
	}

	switch n := node.(type) {
	case *ast.AnchorNode:
		name := astnode.Token(n.Name)
		r.anchors.record(name, n)

		ast.Walk(r, n.Value)

		r.anchors.record(name, n)

		return nil

	case *ast.AliasNode:
		return nil

	case *ast.MappingValueNode:
		if astnode.IsMergeKey(n.Key) {
			r.merge(n.Value)

			return nil
		}
	}

	return r
}

// merge records the anchors a `<<` merge key with value brings in, in the
// order [aliasBinder.merge] records them.
func (r *anchorReader) merge(value ast.Node) {
	sources, unbound := r.binder.findSources(value, r.anchors.nodes, false)

	for _, alias := range unbound {
		r.unbound[alias] = true
		r.final = false
	}

	for _, src := range sources {
		read := r.binder.mergedAnchors(src.mapping)
		r.anchors.add(read.anchors)

		if !read.final {
			r.reads = append(r.reads, read)
			r.final = false
		}
	}
}

// walkOpen walks mapping and holds it open while the walk is inside it.
// The mapping is the content of an anchor or a mapping that a `<<` merge
// key holds inline.
func (b *aliasBinder) walkOpen(mapping *ast.MappingNode) {
	if !b.open[mapping] {
		b.setOpen(mapping, true)
		defer b.setOpen(mapping, false)
	}

	ast.Walk(b, mapping)
}

// anchoredMapping returns the mapping that an anchor's content holds, or
// nil when the content is not a mapping. It looks through tags.
func anchoredMapping(content ast.Node) *ast.MappingNode {
	for !astnode.IsNil(content) {
		switch n := content.(type) {
		case *ast.TagNode:
			content = n.Value
		case *ast.MappingNode:
			return n
		default:
			return nil
		}
	}

	return nil
}

// deref looks through anchors and aliases to the content node they carry.
// It returns the first tag it reaches unchanged, because the tag applies
// to the content under it. The anchors and aliases under the tag stay in
// the result.
//
// Returns an error wrapping [ErrAlias] for an alias that does not have an
// anchor of its name before it, or for an alias that leads back to itself,
// as [resolver.follow] describes. It also checks the aliases under the
// tag, which [resolver.unwrap] follows. An alias with a tag on it thus
// fails the same way as one without a tag.
func (r *resolver) deref(node ast.Node) (ast.Node, error) {
	tagged, _, err := r.content(node, false)

	return tagged, err
}

// selected returns the node that a path selects when its last selector
// reaches node, as [Resolver.Node] gives it. That node is the one that
// [resolver.deref] returns, with two exceptions. The content can lie in a
// reference document, as [WithReferenceAnchors] names those, or deref can
// reach an alias inside the content of the anchor it refers to. The
// decoder reads such an alias as null, so the alias holds a value. The
// node is then the alias that reads the reference document or null, or the
// first tag that deref reaches above that alias.
func (r *resolver) selected(node ast.Node) (ast.Node, error) {
	tagged, err := r.deref(node)
	if !errors.Is(err, ErrReferenceAlias) && !readsNull(err) {
		return tagged, err
	}

	// Deref checked each alias before the one that reads the reference
	// document or null, so the walk stops at that alias or at a tag above
	// it.
	for {
		switch n := node.(type) {
		case *ast.AnchorNode:
			node = n.Value
		case *ast.AliasNode:
			b := r.binding()

			target, ok := b.targets[n]
			if !ok || b.enclosed[n] {
				return n, nil
			}

			node = r.aliasValue(target)

		default:
			return node, nil
		}
	}
}

// unwrap does what [resolver.deref] does and then strips tags, so the
// result is a mapping, sequence, or scalar that selectors can apply to. It
// stops at a nil node, including a typed nil that a hand-built tree might
// hold. It returns an untyped nil for that node, as [resolver.follow]
// does.
func (r *resolver) unwrap(node ast.Node) (ast.Node, error) {
	_, content, err := r.content(node, false)

	return content, err
}

// selectable does what [resolver.unwrap] does, but it stops at a tag that
// converts the value under it, as [astnode.Converted] reads such a tag.
// The decoder does not read that value as a collection, so a selector does
// not select anything below it. A `<<` merge key reads its mappings
// through every tag, so the lookup of merge sources reads them with
// unwrap.
func (r *resolver) selectable(node ast.Node) (ast.Node, error) {
	_, content, err := r.content(node, true)

	return content, err
}

// collectionContent does what [resolver.unwrap] does. But where the value
// under every tag is a mapping or a sequence, it returns the first tag
// that converts that value. The decoder does not read a collection under
// such a tag, so collectionContent stops there, as [resolver.selectable]
// does. Unlike selectable, it gives the scalar under a converting tag on a
// scalar, such as `!!str 5`. It checks every alias that unwrap checks, so
// it fails exactly where [resolver.deref] fails.
func (r *resolver) collectionContent(node ast.Node) (ast.Node, error) {
	content, err := r.unwrap(node)
	if err != nil {
		return nil, err
	}

	switch content.(type) {
	case *ast.MappingNode, *ast.SequenceNode:
	default:
		return content, nil
	}

	// Unwrap resolved every alias on the way, so selectable does not fail.
	selected, err := r.selectable(node)
	if err != nil {
		return nil, err
	}

	if tag, ok := selected.(*ast.TagNode); ok {
		return tag, nil
	}

	return content, nil
}

// content looks through anchors, aliases, and tags from node. It returns
// two nodes. The first is the first tag it reaches, or the content when it
// does not reach a tag. The second is the content under every tag. With
// converts set, the second is the first tag that converts the value under
// it, when content reaches one. [resolver.deref] gives the first node, and
// [resolver.unwrap] and [resolver.selectable] give the second.
//
// It tracks the aliases it follows across every tag it looks through. For
// an alias that leads back to itself through a tag, content thus returns
// an error wrapping [ErrAlias].
func (r *resolver) content(node ast.Node, converts bool) (ast.Node, ast.Node, error) {
	followed := map[*ast.AliasNode]bool{}

	tagged, err := r.follow(node, followed)
	if err != nil {
		return nil, nil, err
	}

	content := tagged

	for {
		tag, ok := content.(*ast.TagNode)
		if !ok || converts && astnode.ConvertsCollection(tag) {
			return tagged, content, nil
		}

		content, err = r.follow(tag.Value, followed)
		if err != nil {
			return nil, nil, err
		}
	}
}

// follow looks through anchors and aliases from node and adds each alias
// it follows to followed. It returns an [*AliasError] wrapping [ErrAlias]
// for an alias that leads back to itself, that does not have an anchor, or
// that does not have a name. An alias leads back to itself when it is
// already in followed. It also leads back to itself when it lies inside
// the content of the anchor it refers to, unless a `<<` merge key names
// it. Follow goes on from an alias to the node that [resolver.aliasValue]
// gives. It thus stops at a tag that comes before the anchor of the alias.
// Follow stops at a nil node, including a typed nil that a hand-built tree
// might hold. It returns an untyped nil for that node, so a type assertion
// on the result never yields a nil pointer.
func (r *resolver) follow(node ast.Node, followed map[*ast.AliasNode]bool) (ast.Node, error) {
	for {
		if astnode.IsNil(node) {
			return nil, nil //nolint:nilnil // Nil content is a valid result.
		}

		switch n := node.(type) {
		case *ast.AnchorNode:
			node = n.Value
		case *ast.AliasNode:
			tk := astnode.Token(n.Value)
			if tk == nil {
				return nil, &AliasError{Alias: n, Cause: errNoAliasName}
			}

			name := tk.Value
			b := r.binding()

			switch {
			case followed[n]:
				return nil, &AliasError{Alias: n, Cause: newReasonError(ErrAliasCycle, name, false)}
			case b.enclosed[n]:
				return nil, &AliasError{Alias: n, Cause: newReasonError(ErrAliasCycle, name, true)}
			}

			followed[n] = true

			target, ok := b.targets[n]
			if !ok {
				return nil, &AliasError{Alias: n, Cause: r.missingAnchor(name)}
			}

			node = r.aliasValue(target)

		default:
			return node, nil
		}
	}
}

// aliasValue returns the node that an alias of target, an anchor of the
// document, reads. That node is the tag right above target where a tag
// comes before the anchor, as in `!!str &k 5`. YAML puts the tag and the
// anchor on one node, so the alias reads the tag too, as it does where the
// anchor comes first. For any other anchor, the node is the value of
// target.
func (r *resolver) aliasValue(target *ast.AnchorNode) ast.Node {
	if tag, ok := r.binding().holders[target]; ok {
		return tag
	}

	return target.Value
}

// missingAnchor returns the error of an alias named name that does not
// have an anchor of its name before it. The error wraps [ErrAlias] and
// matches [ErrAnchorMissing]. It matches [ErrReferenceAlias] instead when
// a reference document defines such an anchor, as [WithReferenceAnchors]
// reports.
func (r *resolver) missingAnchor(name string) error {
	if _, ok := r.reference(name); ok {
		return newReasonError(ErrReferenceAlias, name, false)
	}

	return newReasonError(ErrAnchorMissing, name, false)
}

// reference returns the node that an alias of name reads in the anchor of
// name that a reference document defines, as [WithReferenceAnchors] gives
// it, and reports false when none does. That node is the tag right above
// the anchor where a tag comes before the anchor, and the value of the
// anchor otherwise.
func (r *resolver) reference(name string) (ast.Node, bool) {
	if r.references == nil {
		return nil, false
	}

	return r.references(name)
}

// referenceContent returns the content of the anchor of a reference
// document that node reads, under the anchors, the aliases, and the tags
// on the way. Node is an alias whose lookup ends at such an anchor. Each
// alias of the document reads its anchor. Each alias of a reference
// document reads the anchor of its name that the reference documents
// define. It reports false for an alias that does not read an anchor, or
// that leads back to an alias of a reference document before it. It
// returns an untyped nil with true for content that is nil.
func (r *resolver) referenceContent(node ast.Node) (ast.Node, bool) {
	read := make(map[string]bool)

	for !astnode.IsNil(node) {
		switch n := node.(type) {
		case *ast.AnchorNode:
			node = n.Value
		case *ast.TagNode:
			node = n.Value
		case *ast.AliasNode:
			if target, ok := r.binding().targets[n]; ok {
				node = target.Value

				continue
			}

			name, ok := astnode.Name(n.Value)
			if !ok || read[name] {
				return nil, false
			}

			read[name] = true

			value, ok := r.reference(name)
			if !ok {
				return nil, false
			}

			node = value

		default:
			return node, true
		}
	}

	return nil, true
}

// resolveError returns err, the error of a resolve of p, after the path.
// When err holds an [*AliasError], the result is an AliasError for the
// same alias under p. It reads as in "resolve $.a.b: alias does not
// resolve: *x forms a cycle". For an alias that reads a reference
// document, it reads as in "resolve $.a.x: alias reads a reference
// document: *r0".
func resolveError(p Path, err error) error {
	a, ok := errors.AsType[*AliasError](err)
	if !ok {
		return fmt.Errorf("resolve %s: %w", p, err)
	}

	// An AliasError that nothing wraps gives its cause to the result, so
	// the chain of the result holds the alias once.
	cause := err
	if err == a { //nolint:errorlint // The check is for the outermost error, not for one in the chain.
		cause = a.Cause
	}

	return &AliasError{Path: p, Alias: a.Alias, Cause: cause, HasPath: true}
}

// reasonError is the error of an alias that does not resolve for reason,
// which is [ErrAliasCycle], [ErrAnchorMissing], or [ErrReferenceAlias]. It
// wraps [ErrAlias] and matches reason, so a tree of problems shows it as
// one problem rather than as one for each sentinel. An enclosed alias, one
// inside the content of the anchor it refers to, also matches errEnclosed.
//
// Create instances with [newReasonError].
type reasonError struct {
	reason   error
	text     string
	enclosed bool
}

// newReasonError creates a new [reasonError] of the alias named name. The
// error names the alias and the reason, as in "alias does not resolve: *x
// forms a cycle". An alias that reads a reference document reads as in
// "alias reads a reference document: *r0".
func newReasonError(reason error, name string, enclosed bool) *reasonError {
	text := ErrAlias.Error() + ": *" + name + " forms a cycle"

	if errors.Is(reason, ErrAnchorMissing) {
		text = ErrAlias.Error() + ": *" + name + " has no anchor before it"
	}

	if errors.Is(reason, ErrReferenceAlias) {
		text = ErrReferenceAlias.Error() + ": *" + name
	}

	return &reasonError{reason: reason, text: text, enclosed: enclosed}
}

// Error returns the text of e.
func (e *reasonError) Error() string {
	return e.text
}

// Unwrap returns [ErrAlias].
func (e *reasonError) Unwrap() error {
	return ErrAlias
}

// Is reports whether target is the reason of e, or errEnclosed for an
// enclosed alias.
func (e *reasonError) Is(target error) bool {
	return target == e.reason || e.enclosed && target == errEnclosed
}

// readsNull reports whether err is the error of a node whose content is an
// alias inside the content of the anchor it refers to, through anchors,
// aliases, and tags. The decoder reads the node as null.
func readsNull(err error) bool {
	return errors.Is(err, errEnclosed)
}

// resolve applies segs to root and returns every match, in document order
// along the path.
//
// A recursive selector can reach one entry or element from several
// matches, such as when one match lies inside another or two aliases share
// an anchor. Resolve keeps the first match of each, so a recursive
// selector yields each entry or element once. Only a recursive selector
// drops repeats, so a later `.name`, `.*`, `[n]`, or `[*]` selector can
// still reach one node through several aliases.
//
// A path does not reach into a key, so no selector after a `~` selects
// anything, whether or not the `~` found a key. A `~` selector that does
// not find a key leaves a keyless match, as [match.key] describes. Such a
// match does not select a node. The keyless matches that resolve returns
// are thus those of a `~` selector that ends the path. [Resolver.Token]
// points at them, and the methods that select nodes leave them out.
//
// Returns [ErrExcessiveAliasing] when the matches of one selector pass the
// limit that [resolver.excessive] applies. Resolve checks the limit after
// it applies the selector to each match. A `[*]` thus lists at most one
// sequence past the limit before it stops, and a `.*` at most one mapping.
// Returns [ErrExcessiveMerging] when the key lookups of one selector read
// past the limit that [resolver.excessiveMerging] applies, as
// [resolver.lookup] describes.
func (r *resolver) resolve(root ast.Node, segs []segment) ([]match, error) {
	matches := []match{{node: root}}

	for i, seg := range segs {
		var (
			next  []match
			reads lookupReads
		)

		if i > 0 && segs[i-1].kind == segmentKey {
			return nil, nil
		}

		switch seg.kind {
		case segmentKey:
			for _, m := range matches {
				next = append(next, m.key())
			}

		case segmentRecursive, segmentRecursiveAll:
			found, err := r.recurse(matches, seg)
			if err != nil {
				return nil, err
			}

			next = found

		default:
			for _, m := range matches {
				found, err := r.apply(seg, m, &reads)
				if err != nil {
					return nil, err
				}

				next = append(next, found...)

				if r.excessive(len(next)) {
					return nil, ErrExcessiveAliasing
				}
			}
		}

		// A selector applied to a match that lies inside another can reach
		// a node before the ones it reaches from the outer match.
		slices.SortStableFunc(next, func(a, b match) int {
			return slices.Compare(a.order, b.order)
		})

		if seg.kind == segmentRecursive || seg.kind == segmentRecursiveAll {
			next = uniqueMatches(next)
		}

		matches = next
	}

	return matches, nil
}

// excessive reports whether count matches of one selector pass the alias
// limit of the document. Without aliases, a selector reaches each node of
// the document at most one time. Only aliases can thus take count past the
// number of nodes in the document. [aliaslimit.Excessive] weighs the
// matches past that number as the nodes that aliases repeat in a decode.
//
// The aliased matches are those past the nodes of the document, so count
// bounds them. Where the limit allows count, excessive leaves the nodes of
// the document uncounted. A resolver without limits allows any count.
func (r *resolver) excessive(count int) bool {
	if r.unlimited || aliaslimit.Allows(count) {
		return false
	}

	nodes := r.binding().nodes

	return aliaslimit.Excessive(nodes, max(count-nodes, 0))
}

// lookupReads holds what the key lookups of one selector, or of one
// [EntryFinder], share. The count field counts the nodes under `<<` merge
// keys that those lookups have read, and [resolver.excessiveMerging]
// weighs that count. The sources field is a stack of the merge sources
// that the lookups in progress have yet to search. [resolver.lookup]
// pushes the sources of each merge key it reads and pops them after it
// searches them. Those lookups thus share one buffer rather than each
// allocating one for every merge key it reads.
type lookupReads struct {
	sources []lookupSource
	count   int
}

// lookupSource is one mapping that a `<<` merge key brings in, as the key
// lookups of [lookupReads] read it. The via field is nil for a mapping of
// the document. For a mapping of a reference document, it holds the error
// of the alias of the document through which the merge reads that mapping.
// That error wraps [ErrReferenceAlias]. Every merge source below such a
// mapping holds that error too.
type lookupSource struct {
	mapping *ast.MappingNode
	via     *AliasError
}

// These constants limit the nodes under `<<` merge keys that the key
// lookups of one selector or of one [EntryFinder] can read.
const (
	// The lookups can read this many times the number of nodes in the
	// document.
	mergeReadFactor = 64

	// The lookups can read this many nodes in any document, however few
	// nodes it holds.
	mergeReadFloor = 1 << 19
)

// excessiveMerging reports whether reads pass the limit for the document.
// The reads argument counts the nodes under `<<` merge keys that the key
// lookups of one selector or of one [EntryFinder] have read.
//
// Each lookup reads the merge chain behind its mapping again, so those
// lookups can read many times the number of nodes in the document. When a
// document grows but its mappings and merge chains keep their size, reads
// stay a fixed multiple of its nodes. The limit is a fixed multiple of
// those nodes too, so a document that grows that way stays within it. A
// document passes the limit when the chain that each lookup reads grows
// with the document. Reads then grow with the square of its nodes. A
// resolver without limits allows any count of reads.
func (r *resolver) excessiveMerging(reads int) bool {
	return !r.unlimited && reads > mergeReadFloor && reads > mergeReadFactor*r.binding().nodes
}

// uniqueMatches returns the first match of each entry or element, in the
// order matches holds them. It compares the entries, and the sequence and
// index of the elements, rather than their values. Two entries or two
// elements of a hand-built tree thus count as two matches when they share
// one value node or both hold nil.
func uniqueMatches(matches []match) []match {
	seen := make(map[matchID]bool, len(matches))
	unique := make([]match, 0, len(matches))

	for _, m := range matches {
		id := matchID{entry: m.entry}
		if m.seq != nil {
			id.seq, id.index = m.seq, m.index
		}

		if seen[id] {
			continue
		}

		seen[id] = true

		unique = append(unique, m)
	}

	return unique
}

// matchID identifies the entry or the element that a recursive selector
// found, for [uniqueMatches]. The ID of an entry sets the entry field
// alone. The ID of an element sets the seq field to the sequence that
// holds the element and the index field to its index there.
//
//nolint:unused // The fields tell the keys of the set apart.
type matchID struct {
	entry *ast.MappingValueNode
	seq   *ast.SequenceNode
	index int
}

// apply applies one `.name`, `.*`, `[n]`, or `[*]` selector to the node of
// m and returns the matches. Each match holds the selectors of m followed
// by the selector that names that match. A `.name` adds the nodes that its
// lookup reads under merge keys to the count of reads, as
// [resolver.lookup] describes. A `.*` adds the nodes that
// [resolver.entries] reads. Apply does not select anything from a nil
// node, including a typed nil.
func (r *resolver) apply(seg segment, m match, reads *lookupReads) ([]match, error) {
	content, err := r.selectable(m.node)

	switch {
	case readsNull(err) && (seg.kind == segmentChildAll || seg.kind == segmentIndexAll):
		// The decoder reads an alias inside the content of its own anchor
		// as null, and a `.*` or `[*]` selector selects nothing there.
		return nil, nil
	case err != nil || astnode.IsNil(content):
		return nil, err
	}

	switch seg.kind {
	case segmentChild:
		mapping, ok := content.(*ast.MappingNode)
		if !ok {
			return nil, nil
		}

		entry, i, ok, err := r.lookup(mapping, seg.name, nil, reads, nil)
		if err != nil || !ok {
			return nil, err
		}

		return []match{m.with(entry.Value, entry, seg, i)}, nil

	case segmentChildAll:
		mapping, ok := content.(*ast.MappingNode)
		if !ok {
			return nil, nil
		}

		return r.entries(mapping, m, reads)

	case segmentIndex:
		seq, ok := content.(*ast.SequenceNode)
		if !ok || seg.index >= len(seq.Values) {
			return nil, nil
		}

		return []match{m.element(seq, seg.index)}, nil

	case segmentIndexAll:
		seq, ok := content.(*ast.SequenceNode)
		if !ok {
			return nil, nil
		}

		// Clipped, m has no spare capacity, so each element copies its
		// selectors and its order rather than sharing one backing array.
		m.segs, m.order = slices.Clip(m.segs), slices.Clip(m.order)

		matches := make([]match, 0, len(seq.Values))
		for i := range seq.Values {
			matches = append(matches, m.element(seq, i))
		}

		return matches, nil

	default:
		return nil, nil
	}
}

// entries applies the `.*` selector to mapping, the content of the node of
// m. It returns a match for each entry that a `.name` selector resolves in
// mapping, one for each name. Each match thus holds the entry that
// [resolver.lookup] finds for its name, at the place that lookup gives it.
// Of two entries with one key, that is the later entry. An entry that a
// `<<` merge key brings in takes the place of that merge key. Each match
// holds the selectors of m followed by the `.name` selector for its name.
//
// A merge key is a source of entries rather than an entry, so entries
// leaves out a merge key that lookup finds for the name `<<`. A lookup
// finds an entry only when its key has a name, as [resolver.keyName]
// reports it.
//
// The matches come in the order of their places. The matches at the place
// of one merge key come in the order that [resolver.mergedNames] lists
// their names. To get that order, entries reads the keys of mapping in
// turn. It looks up each name it reads there, or under a merge key, the
// first time it reads that name. It lists the entry that lookup found when
// it reaches the place of that entry.
//
// Entries adds the nodes that mergedNames and each lookup read under merge
// keys to the count of reads. It returns [ErrExcessiveMerging] when that
// count passes the limit that [resolver.excessiveMerging] applies. It
// returns the error that mergedNames gives for a merge source that does
// not resolve.
func (r *resolver) entries(mapping *ast.MappingNode, m match, reads *lookupReads) ([]match, error) {
	// Clipped, m has no spare capacity, so each entry copies its selectors
	// and its order rather than sharing one backing array.
	m.segs, m.order = slices.Clip(m.segs), slices.Clip(m.order)

	var names []string

	matches := make([]match, 0, len(mapping.Values))
	placed := make(map[string]placedEntry, len(mapping.Values))

	for i, entry := range mapping.Values {
		if entry == nil {
			continue
		}

		names = names[:0]

		if astnode.IsMergeKey(entry.Key) {
			var err error

			// A lookup in mapping does not search mapping again when a
			// merge leads back to it, so the names of mapping are not
			// names this merge key brings in.
			seen := map[*ast.MappingNode]bool{mapping: true}

			names, err = r.mergedNames(names, entry.Value, seen, reads, nil)
			if err != nil {
				return nil, err
			}
		} else if name, ok := r.keyName(entry.Key); ok {
			names = append(names, name)
		}

		for _, name := range names {
			pe, ok := placed[name]
			if !ok {
				e, place, has, err := r.lookup(mapping, name, nil, reads, nil)
				if err != nil {
					return nil, err
				}

				if has && !astnode.IsMergeKey(e.Key) {
					pe = placedEntry{entry: e, place: place}
				}

				placed[name] = pe
			}

			if pe.entry == nil || pe.place != i {
				continue
			}

			// One merge key might name a key more than once, so the name
			// does not hold an entry after entries lists it.
			placed[name] = placedEntry{}

			matches = append(matches, m.with(pe.entry.Value, pe.entry, segment{kind: segmentChild, name: name}, i))
		}
	}

	return matches, nil
}

// placedEntry is the entry that [resolver.lookup] finds for one name in
// the mapping that [resolver.entries] lists, with the place of that entry
// in the mapping. The zero value stands for a name that does not have an
// entry to list.
type placedEntry struct {
	entry *ast.MappingValueNode
	place int
}

// mergedNames appends to names the name of each key that one `<<` merge
// key brings in, and returns the result. The value argument is the value
// of that merge key.
//
// The names come in the order of the sources of the merge key. The names
// of one source come in the order of its keys, as [resolver.keyName] gives
// them. A merge key of a source adds the names it brings in at its own
// place. The names thus cover every key that a lookup can find under
// value. One name might appear more than once. MergedNames skips a key
// that does not have a name.
//
// The seen set holds each mapping that mergedNames has read. MergedNames
// thus reads each source one time, even when several merge keys under
// value bring it in, and a cycle of merges ends. MergedNames adds the
// nodes it reads under merge keys to the count of reads, as
// [resolver.mergeSources] counts them. It returns [ErrExcessiveMerging]
// when that count passes the limit that [resolver.excessiveMerging]
// applies. When an alias that a merge key names does not resolve, the
// merge might bring in any key, so mergedNames returns an error wrapping
// [ErrAlias]. MergedNames leaves the sources stack of reads at the length
// it found it, unless it returns an error.
//
// MergedNames reads the mappings of reference documents too, as
// [resolver.lookup] reads them. The via argument is the error of the alias
// through which the merge key reads a reference document, or nil for a
// merge key of the document. When it cannot read such a mapping, the merge
// might bring in any key, so mergedNames returns the error of that alias.
func (r *resolver) mergedNames(
	names []string, value ast.Node, seen map[*ast.MappingNode]bool, reads *lookupReads, via *AliasError,
) ([]string, error) {
	if r.excessiveMerging(reads.count) {
		return nil, ErrExcessiveMerging
	}

	top := len(reads.sources)

	sources, read, err := r.mergeSources(reads.sources, value, via, true)

	reads.sources = sources
	reads.count += read

	if r.excessiveMerging(reads.count) {
		return nil, ErrExcessiveMerging
	}

	if err != nil {
		return nil, err
	}

	// Reading the names of one source pushes the sources of its merge keys
	// and might move the stack to a larger array. So the loop reads each
	// source from the stack of reads rather than from sources.
	for i := top; i < len(sources); i++ {
		src := reads.sources[i]
		if seen[src.mapping] {
			continue
		}

		seen[src.mapping] = true

		for _, entry := range src.mapping.Values {
			switch {
			case entry == nil:
			case astnode.IsMergeKey(entry.Key):
				names, err = r.mergedNames(names, entry.Value, seen, reads, src.via)
				if err != nil {
					return nil, err
				}

			default:
				if name, ok := r.keyName(entry.Key); ok {
					names = append(names, name)
				}
			}
		}
	}

	reads.sources = reads.sources[:top]

	return names, nil
}

// lookup finds the entry for name in mapping. It looks through the `<<`
// merge keys of mapping as well as its own entries, in the order of YAML's
// merge spec. An entry of the mapping itself wins over every merge key,
// wherever the mapping writes it, and the later of two such entries wins.
// Of the entries that the merge keys bring in, the one of the earliest
// merge key wins, and of one merge key, the one of the earliest source
// wins. The decoder keeps the value of that entry.
//
// The seen set guards against merge cycles through aliases, so one lookup
// reads each mapping at most one time. It still reads the whole value of
// each merge key it reaches. A sequence of sources that many mappings
// merge through an alias thus costs its length one time for each of them.
// Lookup adds the nodes it reads under merge keys to the count of reads,
// as [resolver.mergeSources] counts them. It returns [ErrExcessiveMerging]
// when that count passes the limit that [resolver.excessiveMerging]
// applies. A caller that shares reads among many lookups thus weighs them
// together against that limit.
//
// When the count has already passed the limit, lookup returns the error at
// the first merge key it reaches, before it reads the value of that key.
// Lookup adds the nodes it read even when it returns an error for an alias
// that does not resolve. A caller that ignores the error thus still weighs
// them. Lookup leaves the sources stack of reads at the length it found
// it.
//
// A merge key can read a mapping of a reference document through an alias,
// as [WithReferenceAnchors] gives those mappings. Lookup reads the keys of
// that mapping and the merge keys inside it, with the same seen set and
// count of reads. When the entry that wins lies in a reference document,
// lookup returns the error of the alias of the document that reads it,
// which wraps [ErrReferenceAlias]. It returns that error too when it
// cannot read a mapping of a reference document, such as one that merges
// an alias whose anchor does not appear in any reference document.
// Otherwise, the entry of the document wins, or no entry has the key. The
// via argument holds that error when mapping itself lies in a reference
// document, and it is nil for a mapping of the document.
//
// The int result is the index in mapping of the entry that lookup found.
// For an entry that a merge source holds, it is the index of the `<<`
// entry that brings that entry in. The bool result reports whether lookup
// found an entry.
func (r *resolver) lookup(
	mapping *ast.MappingNode, name string, seen map[*ast.MappingNode]bool, reads *lookupReads, via *AliasError,
) (*ast.MappingValueNode, int, bool, error) {
	keys := r.mappingKeys(mapping)

	// The names index might hold the last merge key under `<<`. The name
	// `<<` selects that merge key only when neither the mapping nor a
	// merge source holds a real key with that text. So lookup searches
	// every merge key before it settles on that one.
	own, hasOwn := keys.names[name]
	realKey := hasOwn && !astnode.IsMergeKey(mapping.Values[own].Key)

	// A real key of the mapping wins over every merge key.
	if realKey {
		return mapping.Values[own], own, true, nil
	}

	if seen == nil {
		seen = map[*ast.MappingNode]bool{}
	}

	seen[mapping] = true

	// An earlier merge key wins over a later one, as an earlier source in
	// one merge key does, so lookup reads the merge keys in order.
	for _, i := range keys.merges {
		top := len(reads.sources)

		found, ok, err := r.lookupMerge(mapping.Values[i].Value, name, seen, reads, via)

		reads.sources = reads.sources[:top]

		if err != nil {
			return nil, 0, false, err
		}

		if ok {
			return found, i, true, nil
		}
	}

	if hasOwn {
		return mapping.Values[own], own, true, nil
	}

	return nil, 0, false, nil
}

// lookupMerge finds the entry for name that the sources of one `<<` merge
// key bring in. The value argument is the value of that merge key.
// LookupMerge pushes the sources onto the stack of reads and leaves them
// there for [resolver.lookup] to pop. An earlier source wins over a later
// one, so lookupMerge searches them in order. It adds to the count of
// reads and returns [ErrExcessiveMerging] as lookup describes. It reads
// the sources of a reference document and returns the error of the alias
// that reads one, as lookup describes. The via argument is that of lookup.
// The bool result reports whether lookupMerge found an entry.
func (r *resolver) lookupMerge(
	value ast.Node, name string, seen map[*ast.MappingNode]bool, reads *lookupReads, via *AliasError,
) (*ast.MappingValueNode, bool, error) {
	// A caller that goes on after the error would otherwise read the whole
	// value again on each lookup past the limit.
	if r.excessiveMerging(reads.count) {
		return nil, false, ErrExcessiveMerging
	}

	top := len(reads.sources)

	sources, read, err := r.mergeSources(reads.sources, value, via, true)

	reads.sources = sources
	reads.count += read

	if r.excessiveMerging(reads.count) {
		return nil, false, ErrExcessiveMerging
	}

	if err != nil {
		return nil, false, err
	}

	// A lookup in one source pushes its own sources and might move the
	// stack to a larger array. So the loop reads each source from the
	// stack of reads rather than from sources. Each such lookup pops what
	// it pushed.
	for i := top; i < len(sources); i++ {
		src := reads.sources[i]
		if seen[src.mapping] {
			continue
		}

		found, _, ok, err := r.lookup(src.mapping, name, seen, reads, src.via)
		if err != nil {
			return nil, false, err
		}

		// A merge key in a source is not a key the merge brings in. An
		// entry of a reference document lies outside the document, so the
		// lookup stops at the alias that reads it.
		switch {
		case !ok || astnode.IsMergeKey(found.Key):
		case src.via != nil:
			return nil, false, src.via
		default:
			return found, true, nil
		}
	}

	return nil, false, nil
}

// overridden reports whether a path through name in mapping selects an
// entry other than the one at index i, the last entry of mapping with that
// name. A real key of the mapping wins over every merge key, as
// [resolver.lookup] describes, so only the last merge key can lose. A real
// `<<` key that one of the merge sources holds wins over it. When the
// merge keys do not resolve, a path through name does not select any
// entry, so overridden also reports true. Its lookup adds to the count of
// reads as [resolver.lookup] describes. Overridden returns the
// [ErrExcessiveMerging] that lookup returns. It also returns the error of
// lookup at an alias that reads a reference document. A path through name
// then selects an entry of that document, or lookup cannot read the
// document.
func (r *resolver) overridden(
	mapping *ast.MappingNode, name string, i int, reads *lookupReads,
) (bool, error) {
	entry := mapping.Values[i]
	if !astnode.IsMergeKey(entry.Key) {
		return false, nil
	}

	// Lookup gives the index of the merge key for an entry that a merge
	// source holds, so overridden compares the entries.
	found, _, ok, err := r.lookup(mapping, name, nil, reads, nil)
	if errors.Is(err, ErrExcessiveMerging) || errors.Is(err, ErrReferenceAlias) {
		return false, err
	}

	selects := err == nil && ok && found == entry

	return !selects, nil
}

// mergeSources appends to buf the mappings that a `<<` value merges in,
// and returns the buffer. The mappings are the value itself when it is a
// mapping, or each mapping element when it is a sequence. MergeSources
// skips a nil node, including a typed nil.
//
// With references set, mergeSources reads an alias that reads a reference
// document, as [resolver.mergeRead] reads it. Each mapping of a reference
// document holds the error of the alias of the document that reads it. The
// via argument holds that error when value lies in a reference document.
// Without references, such an alias does not resolve.
//
// The int result counts the nodes that mergeSources reads. It counts one
// for the value, and one more for each element when the value is a
// sequence, whether or not that element is a mapping. When the value or an
// element is an alias that does not resolve, the count ends with that
// node. The buffer then holds the sources before that node.
func (r *resolver) mergeSources(
	buf []lookupSource, value ast.Node, via *AliasError, references bool,
) ([]lookupSource, int, error) {
	content, via, err := r.mergeRead(value, via, references)
	if err != nil {
		return buf, 1, err
	}

	if astnode.IsNil(content) {
		return buf, 1, nil
	}

	switch n := content.(type) {
	case *ast.MappingNode:
		return append(buf, lookupSource{mapping: n, via: via}), 1, nil
	case *ast.SequenceNode:
		// Making room for the whole sequence costs its length, even when
		// an early element does not resolve and stops the count there. The
		// buffer keeps the room, so a caller that passes one buffer to
		// every call pays that cost once, not once for each call.
		buf = slices.Grow(buf, len(n.Values))

		for i, v := range n.Values {
			elem, elemVia, err := r.mergeRead(v, via, references)
			if err != nil {
				return buf, i + 2, err
			}

			if m, ok := elem.(*ast.MappingNode); ok && m != nil {
				buf = append(buf, lookupSource{mapping: m, via: elemVia})
			}
		}

		return buf, 1 + len(n.Values), nil

	default:
		return buf, 1, nil
	}
}

// mergeRead returns the content of node, the value of a `<<` merge key or
// an element of a sequence there, under every anchor, alias, and tag, as
// [resolver.unwrap] returns it. The via argument and result are those of
// [lookupSource]. The via argument is nil for a node of the document.
//
// With references set, mergeRead reads through an alias of the document
// that reads a reference document, as [resolver.referenceContent] reads
// it. The via result is then the error of that alias. A node of a
// reference document reads that way too. When mergeRead cannot read the
// content of such a node, it returns via as the error. Without references,
// it returns the error of the alias that reads a reference document, as
// unwrap does.
func (r *resolver) mergeRead(node ast.Node, via *AliasError, references bool) (ast.Node, *AliasError, error) {
	if via == nil {
		content, err := r.unwrap(node)
		if !references || !errors.Is(err, ErrReferenceAlias) {
			return content, nil, err
		}

		alias, ok := errors.AsType[*AliasError](err)
		if !ok || alias.Alias == nil {
			return nil, nil, err
		}

		node, via = alias.Alias, alias
	}

	content, ok := r.referenceContent(node)
	if !ok {
		return nil, via, via
	}

	return content, via, nil
}

// recurse applies seg, a `..name` or `..*` selector, to each of matches in
// order. It returns every node it finds below each match, in the order it
// finds them. It returns an error wrapping [ErrAlias] when the node of a
// match is an alias that does not resolve. It returns
// [ErrExcessiveMerging] when the key lookups of the walk read too many
// nodes under merge keys, as [recursiveWalk.descend] describes.
//
// A walk from one match can reach the start of another, such as when one
// match lies inside another. Take an earlier walk that reaches the start
// of a later match at an order that [covers] the order of that match.
// Entries below the start never sort earlier from the later walk than from
// the earlier one, so resolve keeps the entry that the earlier walk finds.
// Hence recurse skips a later match whose start an earlier walk covers. A
// walk also stops at the start of an earlier match whose order covers the
// walk there. On a chain of nested matches the first walk thus covers the
// rest, and the step costs one walk rather than one for each match.
func (r *resolver) recurse(matches []match, seg segment) ([]match, error) {
	w := &recursiveWalk{
		resolver: r,
		name:     seg.name,
		all:      seg.kind == segmentRecursiveAll,
		from:     matches,
		starts:   make(map[ast.Node][]int, len(matches)),
		skip:     make([]bool, len(matches)),
	}

	contents := make([]ast.Node, len(matches))

	for i, m := range matches {
		// A match of `.'<<'` or `..'<<'` starts at the sources of a merge
		// key, which it reads through every tag. Any other match stops at
		// a tag that converts its collection, as the other selectors do.
		read := r.selectable
		if m.entry != nil && astnode.IsMergeKey(m.entry.Key) {
			read = r.unwrap
		}

		content, err := read(m.node)

		switch {
		case readsNull(err):
			// The decoder reads an alias inside the content of its own
			// anchor as null, so the walk visits nothing below it.
			continue
		case err != nil:
			return nil, err
		}

		contents[i] = content

		if !astnode.IsNil(content) {
			w.starts[content] = append(w.starts[content], i)
		}
	}

	for i, m := range matches {
		if w.skip[i] || astnode.IsNil(contents[i]) {
			continue
		}

		// Clipped, the selectors and the order of the match have no spare
		// capacity, so the first push copies them rather than writing past
		// the end of the match.
		w.cur = i
		w.segs = slices.Clip(m.segs)
		w.order = slices.Clip(m.order)
		w.heldSegs, w.heldOrder = 0, 0

		err := w.descend(contents[i], m.entry != nil && astnode.IsMergeKey(m.entry.Key))
		if err != nil {
			return nil, err
		}
	}

	return w.found, nil
}

// covers reports whether a walk that reaches a node at order a finds each
// entry below the node no later than a walk that reaches it at order b
// does. Covers reports true when the orders are equal, or when they first
// differ at a place both hold and a is lower there. When one order extends
// the other, the entry decides which walk finds it first, so covers
// reports false.
func covers(a, b []int) bool {
	for i := range min(len(a), len(b)) {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}

	return len(a) == len(b)
}

// recursiveWalk walks the subtrees of the matches that one `..name` or
// `..*` selector applies to, as [resolver.recurse] describes. The name
// field holds the name of a `..name` selector, and the all field reports
// whether the selector is `..*`.
//
// The from field holds those matches, and the starts field maps the
// content each one starts from to its indexes in from. The cur field is
// the index of the current match, and the skip field marks the matches
// that an earlier walk covers.
//
// The segs and order stacks hold the selectors and the order down to the
// node the walk has reached. Each entry that the walk finds holds the
// stacks as they stand. The held fields record how much of each stack the
// entries hold, so a push to a held place copies the stack first. Entries
// along one branch thus share their selectors and their order rather than
// holding a copy each.
//
// The reads field holds the [lookupReads] of the key lookups of the walk,
// across the walks of every match.
//
// The undecided field holds the error of an alias that reads a reference
// document, or nil. It holds such an error while the walk descends into
// the value of a `<<` merge key that a path through `<<` might not select,
// as [recursiveWalk.descend] describes.
type recursiveWalk struct {
	resolver  *resolver
	starts    map[ast.Node][]int
	undecided error
	name      string
	from      []match
	skip      []bool
	found     []match
	segs      []segment
	order     []int
	reads     lookupReads
	cur       int
	heldSegs  int
	heldOrder int
	all       bool
}

// descend collects every mapping entry keyed name at any depth below node,
// in document order. For a `..*` selector it collects every entry and
// every element of a sequence instead, each before the nodes below it. It
// looks through anchors and tags but not aliases, so it visits an entry of
// the source at most one time, at its definition. It stops at a tag that
// converts the collection under it, as [astnode.ConvertsCollection] reads
// such a tag, because the decoder does not read that collection as a
// collection. It skips a mapping or sequence that the walk of another
// match covers, as [resolver.recurse] describes.
//
// The sources flag reports whether node is the value of a `<<` merge key.
// A `..*` selector leaves out the entry of a merge key and each element of
// a sequence that lists the sources of one. Those are sources of entries
// rather than entries. Descend still walks them, through every tag, as a
// merge key reads them, so it lists the entries of a mapping written
// inline there.
//
// For each entry and element it visits, descend pushes the selector and
// the place of that step onto the stacks. Before it returns, descend cuts
// both stacks back to the length they had when it began.
//
// It visits only the entry that a path through its key selects, and skips
// every other entry of that key and everything below it. When a mapping
// holds several `<<` keys, descend thus visits only the inline mapping of
// the last one, even though the decoder merges them all. A mapping can
// hold a real key whose text is `<<` next to a merge key, or a merge
// source can bring in such a key. A path through `<<` then selects the
// real key, so descend skips the merge key. A path selects an entry only
// when its key has a name. Descend thus also skips an entry whose key does
// not have a name, and everything below that entry.
//
// To find whether a real `<<` key wins over the last merge key, descend
// looks up `<<` at that merge key. The lookup reads the values of the
// merge keys it searches and the mappings they bring in. Returns
// [ErrExcessiveMerging] when the lookups of the walk read past the limit
// that [resolver.excessiveMerging] applies.
//
// The lookup can find that a merge key brings in a real `<<` key from a
// reference document, or it can fail to read such a document, as
// [resolver.lookup] describes. Its error then wraps [ErrReferenceAlias],
// and it means only that a path through `<<` does not select the merge
// key. The walk fails at that merge key when it lists it, and at the first
// entry or listed element that it visits in the value of the merge key. It
// does not fail at the value of the merge key otherwise, because an alias
// there brings in nothing that the walk visits.
func (w *recursiveWalk) descend(node ast.Node, sources bool) error {
	if astnode.IsNil(node) {
		return nil
	}

	segsDepth, orderDepth := len(w.segs), len(w.order)

	switch n := node.(type) {
	case *ast.MappingNode:
		if w.covered(n) {
			return nil
		}

		keys := w.resolver.mappingKeys(n)

		for i, entry := range n.Values {
			if entry == nil {
				continue
			}

			key, _ := w.resolver.keyName(entry.Key)
			if idx, ok := keys.names[key]; !ok || idx != i {
				continue
			}

			if w.undecided != nil {
				return w.undecided
			}

			overridden, err := w.resolver.overridden(n, key, i, &w.reads)

			undecided := error(nil)

			switch {
			case errors.Is(err, ErrReferenceAlias) && astnode.IsMergeKey(entry.Key) && !w.lists(entry, key):
				undecided = err
			case err != nil:
				return err
			case overridden:
				continue
			}

			w.push(segsDepth, orderDepth, segment{kind: segmentChild, name: key}, i)

			if w.lists(entry, key) {
				segs, order := w.hold()
				w.found = append(w.found, match{node: entry.Value, entry: entry, segs: segs, order: order})
			}

			w.undecided = undecided
			err = w.descend(entry.Value, astnode.IsMergeKey(entry.Key))
			w.undecided = nil

			if err != nil {
				return err
			}
		}

	case *ast.SequenceNode:
		if w.covered(n) {
			return nil
		}

		for i, v := range n.Values {
			w.push(segsDepth, orderDepth, segment{kind: segmentIndex, index: i}, i)

			if w.all && !sources {
				if w.undecided != nil {
					return w.undecided
				}

				segs, order := w.hold()
				w.found = append(w.found, match{node: v, seq: n, index: i, segs: segs, order: order})
			}

			err := w.descend(v, false)
			if err != nil {
				return err
			}
		}

	case *ast.AnchorNode:
		return w.descend(n.Value, sources)
	case *ast.TagNode:
		if !sources && astnode.ConvertsCollection(n) {
			return nil
		}

		return w.descend(n.Value, sources)
	}

	w.segs = w.segs[:segsDepth]
	w.order = w.order[:orderDepth]

	return nil
}

// lists reports whether the walk lists entry, whose key has the name key.
// A `..name` selector lists an entry with that name, and a `..*` selector
// lists every entry other than a `<<` merge key.
func (w *recursiveWalk) lists(entry *ast.MappingValueNode, key string) bool {
	if w.all {
		return !astnode.IsMergeKey(entry.Key)
	}

	return key == w.name
}

// covered reports whether the walk of an earlier match covers node, so the
// current walk leaves out everything below it, as [resolver.recurse]
// describes. It marks each later match that starts at node and that the
// current walk covers, so recurse skips it.
func (w *recursiveWalk) covered(node ast.Node) bool {
	for _, j := range w.starts[node] {
		switch {
		case j < w.cur && covers(w.from[j].order, w.order):
			return true
		case j > w.cur && covers(w.order, w.from[j].order):
			w.skip[j] = true
		}
	}

	return false
}

// push sets the selector and the order place of one step onto the stacks,
// at the given depths. It copies a stack first when the place it sets is
// one that an entry holds.
func (w *recursiveWalk) push(segsDepth, orderDepth int, seg segment, ord int) {
	if segsDepth < w.heldSegs {
		w.segs = slices.Clone(w.segs[:segsDepth])
		w.heldSegs = 0
	}

	if orderDepth < w.heldOrder {
		w.order = slices.Clone(w.order[:orderDepth])
		w.heldOrder = 0
	}

	w.segs = append(w.segs[:segsDepth], seg)
	w.order = append(w.order[:orderDepth], ord)
}

// hold returns the stacks as they stand, for an entry that the walk finds,
// and records that an entry holds them. Hold clips the results to their
// length, so an append to one copies it.
func (w *recursiveWalk) hold() ([]segment, []int) {
	w.heldSegs = max(w.heldSegs, len(w.segs))
	w.heldOrder = max(w.heldOrder, len(w.order))

	return slices.Clip(w.segs), slices.Clip(w.order)
}

// keyName returns the key text that a child selector compares against. A
// string key gives its unquoted text. A literal or folded block scalar key
// gives its content, as the decoder reads it. Any other key gives its
// source text. An alias key gives the name that the content of its anchor
// gives as a key, whether or not the alias has a tag. That anchor can lie
// in a reference document, as [resolver.referenceContent] reads it.
//
// The bool result is false for a key that does not have content, or that
// has content that a selector cannot name, such as a sequence. It is also
// false for an alias key that does not have an anchor before it, or one
// that leads back to itself. Such a key does not have a name, so keyName
// gives the empty string for it, and a child selector never matches it.
func (r *resolver) keyName(key ast.Node) (string, bool) {
	content := astnode.Content(key)

	if alias, ok := content.(*ast.AliasNode); ok {
		target, err := r.unwrap(alias)

		ok = err == nil
		if errors.Is(err, ErrReferenceAlias) {
			target, ok = r.referenceContent(alias)
		}

		if !ok || astnode.IsNil(target) {
			return "", false
		}

		content = target
	}

	switch k := content.(type) {
	case nil:
		return "", false
	case *ast.StringNode:
		return k.Value, true
	case *ast.LiteralNode:
		if k.Value == nil {
			return "", false
		}

		return k.Value.Value, true

	case ast.MapKeyNode:
		tk := astnode.Token(k)
		if tk == nil {
			return "", false
		}

		return tk.Value, true

	default:
		return "", false
	}
}
