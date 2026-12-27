package reftable

import (
	"slices"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/aliasing"
	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/internal/yamldecode"
	"go.jacobcolvin.com/niceyaml/paths"
)

// Table holds the anchors of reference documents by name.
//
// The anchors of the documents of a table hide those of the tables it
// reads, and a later table among those hides an earlier one. Within the
// documents, the last anchor of a name in the text wins, even one after
// the alias that reads it. An anchor inside another anchor comes after it
// in the text. In a document, the rule decides each alias that does not
// follow an anchor of its name. It also decides every alias inside a
// reference document, wherever a decode reads it.
//
// [Table.Weights] weighs an alias by the anchor that the rule picks for
// its name, the anchor that every decode reads for the alias.
//
// The go-yaml decoder reads the trees of a table and does not write to
// them, so the decodes of many goroutines share them. A nil Table does not
// hold any anchors.
//
// Create instances with [New].
type Table struct {
	// The anchors of the documents of the table, the last of each name.
	own map[string]*ast.AnchorNode
	// The tag right above each anchor of own that comes after a tag, as in
	// `!!str &k 5`.
	holders map[*ast.AnchorNode]*ast.TagNode
	// The weights of the anchors that the table holds, as [Table.Weights]
	// returns them.
	weights *aliasing.ReferenceWeights
	// The tables whose anchors those of own hide, in order.
	refs []*Table
}

// New creates a new [*Table] of the anchors under bodies, the bodies of
// documents in order, over the anchors of refs. New skips each nil table
// in refs.
func New(bodies []ast.Node, refs ...*Table) *Table {
	t := &Table{
		own:     map[string]*ast.AnchorNode{},
		holders: map[*ast.AnchorNode]*ast.TagNode{},
		refs:    slices.DeleteFunc(slices.Clone(refs), isNil),
	}
	t.weights = aliasing.NewReferenceWeights(t.Anchor, t.Value)

	// The walk visits the anchors in the order their names appear in the
	// text, so an anchor inside another comes after it. It visits a tag
	// before the anchor right below it.
	for _, body := range bodies {
		astnode.Inspect(body, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.AnchorNode:
				if name, ok := astnode.Name(n.Name); ok {
					t.own[name] = n
				}

			case *ast.TagNode:
				if anchor, ok := n.Value.(*ast.AnchorNode); ok && !astnode.IsNil(anchor) {
					t.holders[anchor] = n
				}
			}

			return true
		})
	}

	return t
}

// isNil reports whether t is nil.
func isNil(t *Table) bool {
	return t == nil
}

// Anchor returns the anchor the table holds for name, and reports false
// when it does not hold one.
func (t *Table) Anchor(name string) (*ast.AnchorNode, bool) {
	if t == nil {
		return nil, false
	}

	if anchor, ok := t.own[name]; ok {
		return anchor, true
	}

	for _, ref := range slices.Backward(t.refs) {
		if anchor, ok := ref.Anchor(name); ok {
			return anchor, true
		}
	}

	return nil, false
}

// Value returns the node that an alias of name reads in the anchor that
// the table holds for name, as [Table.Anchor] finds it. It reports false
// when the table does not hold one. That node is the tag right above the
// anchor where a tag comes before the anchor, as in `!!str &k 5`. YAML
// puts the tag and the anchor on one node, so the alias reads the tag too,
// as it does where the anchor comes first. For any other anchor, the node
// is the value of the anchor.
func (t *Table) Value(name string) (ast.Node, bool) {
	if t == nil {
		return nil, false
	}

	if anchor, ok := t.own[name]; ok {
		if tag, held := t.holders[anchor]; held {
			return tag, true
		}

		return anchor.Value, true
	}

	for _, ref := range slices.Backward(t.refs) {
		if value, ok := ref.Value(name); ok {
			return value, true
		}
	}

	return nil, false
}

// Weights returns what the alias limit weighs for the anchors that the
// table holds, as [aliasing.ReferenceWeights] describes. An alias under
// one of those anchors reads the anchor that this table holds for its
// name. The weights thus belong to this table and not to a table that it
// reads. Every document that reads the table shares them. The Weights of a
// nil Table are nil.
func (t *Table) Weights() *aliasing.ReferenceWeights {
	if t == nil {
		return nil
	}

	return t.weights
}

// maxPlaces is the count of places at which a lookup of [Places] stops. A
// caller learns from at most two places whether a node reaches a token,
// and whether it reaches it on one path alone.
const maxPlaces = 2

// Places finds the places of one token of the reference documents of a
// [Table], as [Places.Paths] and [Places.MergePaths] describe them. A
// lookup reads below an alias only when the anchor of the alias holds a
// place of the token. Places counts the places under the anchor of each
// name once for a read as a value, and once for a read as a merge source.
// Later lookups reuse the counts, and each lookup stops at the second
// place. A lookup thus reads each anchor of the reference documents at
// most a few times, however many aliases repeat it. A Places is not safe
// for concurrent use.
//
// The counts read an anchor without the anchors that the path to it goes
// through. They match the paths when the anchors do not form a loop. The
// decoder reads an alias inside an anchor that it is reading as null, and
// the lookups skip such an alias.
//
// Create instances with [Table.Places], [Table.KeyPlaces], or
// [Table.EveryPlace].
type Places struct {
	table *Table
	// The token the lookups find.
	tk *token.Token
	// The resolver that spells the keys that are not aliases.
	names *paths.Resolver
	// The count of the places of tk under the anchor of each name, up to
	// maxPlaces, for each anchor that the lookups have counted.
	counts map[countKey]int
	// The anchors whose places a lookup is counting.
	counting map[countKey]bool
	// The reads of the token that count as places.
	kind placeKind
}

// placeKind tells which reads of a token count as places of a [Places].
type placeKind int

const (
	// The places that [Table.Places] describes.
	spelledPlaces placeKind = iota
	// The places that [Table.KeyPlaces] describes.
	keyPlaces
	// The places that [Table.EveryPlace] describes.
	everyPlace
)

// countKey names the anchor of a name, read as a value or, with merge set,
// as the value of a `<<` merge key. The fields together form the key of
// the counts of [Places].
//
//nolint:unused // The fields tell the keys of the map apart.
type countKey struct {
	name  string
	merge bool
}

// Places creates new [*Places] that find tk in the reference documents of
// the table. A place is a node that the go-yaml decoder reports by tk, as
// [yamldecode.ValueToken] returns it. An entry whose key has tk, on a tag
// or an anchor or on the key itself, is a place too. When tk is inside a
// key that does not have text a selector can match, the place is the
// mapping that holds the key.
//
// These places leave out the reads that [Table.EveryPlace] adds.
func (t *Table) Places(tk *token.Token) *Places {
	return t.places(tk, spelledPlaces)
}

// KeyPlaces creates new [*Places] that find the keys that have tk in the
// reference documents of the table. A place is an entry whose key has tk,
// on a tag or an anchor or on the key itself. A key that is an alias also
// has the tokens of the scalar that the alias reads. A value that has tk
// is not a place, and neither is a key that does not have text a selector
// can match. The path to each place thus ends in the `~` selector of
// [paths.Path.Key].
func (t *Table) KeyPlaces(tk *token.Token) *Places {
	return t.places(tk, keyPlaces)
}

// EveryPlace creates new [*Places] that find every read of tk in the
// reference documents of the table. Besides the places of [Table.Places],
// they find the keys of [Table.KeyPlaces] and the reads inside an entry
// whose key does not have text a selector can match. For a read inside the
// key or the value of such an entry, the place is the mapping that holds
// the entry. An anchor without any such place cannot lead the decoder to
// tk.
func (t *Table) EveryPlace(tk *token.Token) *Places {
	return t.places(tk, everyPlace)
}

// places creates new [*Places] of kind that find tk in the reference
// documents of the table.
func (t *Table) places(tk *token.Token, kind placeKind) *Places {
	return &Places{
		table:    t,
		tk:       tk,
		names:    paths.NewResolver(nil),
		counts:   map[countKey]int{},
		counting: map[countKey]bool{},
		kind:     kind,
	}
}

// Paths returns the `@` path from node to each of the first two places in
// the reference documents where the go-yaml decoder can report the token
// of p, in document order. The argument node is a node of the reference
// documents as the decoder reads it, such as an anchor that [Table.Anchor]
// returns. The function that created p tells what a place is. The decoder
// reports an unknown field at the key of an entry, so the path to a key
// ends in the `~` selector of [paths.Path.Key]. A node inside a place is
// not a place of its own.
//
// The paths read the documents as the decoder does. An alias reads the
// anchor that the table holds for its name. The entries that a `<<` merge
// key brings in read as entries of the mapping that holds the merge key,
// at every depth of merge keys. The decoder reads an alias inside the
// anchor that it reads as null, so Paths does not follow such an alias,
// and a loop of anchors ends. It does not return a path through a key that
// does not have text a selector can match, as [paths.Resolver.KeyName]
// spells keys.
func (p *Places) Paths(node ast.Node) []paths.Path {
	w := p.walk(true)
	w.find(node, paths.Current())

	return w.found
}

// MergePaths returns the paths that [Places.Paths] returns, for node read
// as the value of a `<<` merge key. The paths then start at the mapping
// that holds the merge key. Node brings in the entries of a mapping, or of
// each mapping of a sequence, as entries of that mapping. A path thus does
// not name the index of such a sequence.
func (p *Places) MergePaths(node ast.Node) []paths.Path {
	w := p.walk(true)
	w.merged(node, paths.Current())

	return w.found
}

// walk returns a new [*placeWalk] of p. With collect set, the walk keeps
// the path to each place. Without it, the walk only counts the places.
func (p *Places) walk(collect bool) *placeWalk {
	return &placeWalk{p: p, open: map[*ast.AnchorNode]bool{}, collect: collect}
}

// count returns the count of the places of the token of p under anchor,
// the anchor that the table holds for name, up to [maxPlaces]. With merge
// set, the count reads anchor as the value of a `<<` merge key. It counts
// the places of each anchor once. It returns zero for an anchor whose
// places a lookup is counting, which an alias inside it reaches through a
// loop of anchors.
func (p *Places) count(name string, anchor *ast.AnchorNode, merge bool) int {
	key := countKey{name: name, merge: merge}
	if count, ok := p.counts[key]; ok {
		return count
	}

	if p.counting[key] {
		return 0
	}

	p.counting[key] = true

	w := p.walk(false)
	w.inside(anchor, func(value ast.Node) { w.read(value, merge, paths.Path{}) })

	delete(p.counting, key)

	p.counts[key] = w.count

	return w.count
}

// placeWalk holds the state of one walk of [Places].
type placeWalk struct {
	p *Places
	// The anchors that the path the walk reads goes through.
	open map[*ast.AnchorNode]bool
	// The paths to the places, in document order, when collect is set.
	found []paths.Path
	// The count of the places that the walk has found.
	count int
	// Whether the walk keeps the paths to the places.
	collect bool
	// Whether the walk is inside an entry whose key a path cannot spell.
	// Each place there has the path of the mapping that holds the entry.
	cut bool
}

// spells reports whether the walk spells the path to the node that it
// reads. A walk that only counts the places does not need any path.
func (w *placeWalk) spells() bool {
	return w.collect && !w.cut
}

// names reports whether the token of p names node, a node that the decoder
// reads as a value. The walk of [Table.KeyPlaces] does not find values.
func (w *placeWalk) names(node ast.Node) bool {
	return w.p.kind != keyPlaces && yamldecode.ValueToken(node) == w.p.tk
}

// done reports whether the walk has found [maxPlaces] places.
func (w *placeWalk) done() bool {
	return w.count >= maxPlaces
}

// add adds at as a place.
func (w *placeWalk) add(at paths.Path) {
	w.count++

	if w.collect {
		w.found = append(w.found, at)
	}
}

// read reads node as a value, or with merge set as the value of a `<<`
// merge key, where at is the path to node.
func (w *placeWalk) read(node ast.Node, merge bool, at paths.Path) {
	if merge {
		w.merged(node, at)
	} else {
		w.find(node, at)
	}
}

// find adds the places under node, where at is the path to node.
func (w *placeWalk) find(node ast.Node, at paths.Path) {
	if w.done() || astnode.IsNil(node) {
		return
	}

	if w.names(node) {
		w.add(at)

		return
	}

	switch n := node.(type) {
	case *ast.AnchorNode:
		w.inside(n, func(value ast.Node) { w.find(value, at) })

	case *ast.TagNode:
		w.find(n.Value, at)

	case *ast.AliasNode:
		w.through(n, false, at)

	case *ast.MappingNode:
		for _, entry := range n.Values {
			w.entry(entry, at)
		}

	case *ast.MappingValueNode:
		w.entry(n, at)

	case *ast.SequenceNode:
		for i, value := range n.Values {
			if w.spells() {
				w.find(value, at.Index(i))
			} else {
				w.find(value, at)
			}
		}
	}
}

// entry adds the places under entry, an entry of the mapping that the path
// at names.
func (w *placeWalk) entry(entry *ast.MappingValueNode, at paths.Path) {
	if w.done() || entry == nil {
		return
	}

	if astnode.IsMergeKey(entry.Key) {
		w.merged(entry.Value, at)

		return
	}

	name, ok := w.keyName(entry.Key)
	if !ok {
		w.unnamed(entry, at)

		return
	}

	child := at
	if w.spells() {
		child = at.Child(name)
	}

	if w.isKey(entry.Key) {
		if w.spells() {
			child = child.Key()
		}

		w.add(child)

		return
	}

	w.find(entry.Value, child)
}

// unnamed adds the places inside entry, whose key does not have text that
// a selector can match. Each has the path at, which names the mapping that
// holds entry.
func (w *placeWalk) unnamed(entry *ast.MappingValueNode, at paths.Path) {
	switch w.p.kind {
	case keyPlaces:
		// The path to such a key does not name the key.

	case spelledPlaces:
		if w.holdsToken(entry.Key) {
			w.add(at)
		}

	case everyPlace:
		if w.isKey(entry.Key) {
			w.add(at)

			return
		}

		key := ast.Node(entry.Key)
		if explicit, ok := key.(*ast.MappingKeyNode); ok {
			key = explicit.Value
		}

		outer := w.cut
		w.cut = true

		w.find(key, at)
		w.find(entry.Value, at)

		w.cut = outer
	}
}

// holdsToken reports whether a node inside key has the token of p.
func (w *placeWalk) holdsToken(key ast.Node) bool {
	held := false

	astnode.Inspect(key, func(n ast.Node) bool {
		held = held || !astnode.IsNil(n) && n.GetToken() == w.p.tk

		return !held
	})

	return held
}

// isKey reports whether the token of p is a token of key. The decoder
// reports a key at its tag or at its content. It reports the content of an
// alias key at the node that the alias reads. The walk of [Table.Places]
// leaves that node out.
func (w *placeWalk) isKey(key ast.Node) bool {
	followed := w.p.kind == spelledPlaces

	for !astnode.IsNil(key) {
		if key.GetToken() == w.p.tk {
			return true
		}

		switch k := key.(type) {
		case *ast.MappingKeyNode:
			key = k.Value
		case *ast.AnchorNode:
			key = k.Value
		case *ast.TagNode:
			key = k.Value
		case *ast.AliasNode:
			if _, ok := w.anchor(k); !ok || followed {
				return false
			}

			// The content of an anchor is never an alias, so a key follows
			// one alias at most.
			name, _ := astnode.Name(k.Value)
			key, _ = w.p.table.Value(name)
			followed = true

		default:
			return false
		}
	}

	return false
}

// merged adds the places through the entries of each mapping that value,
// the value of a `<<` merge key, brings into the mapping that the path at
// names. A node of value that the decoder reports by the token is a place
// with that path.
func (w *placeWalk) merged(value ast.Node, at paths.Path) {
	if w.done() || astnode.IsNil(value) {
		return
	}

	if w.names(value) {
		w.add(at)

		return
	}

	switch v := value.(type) {
	case *ast.AnchorNode:
		w.inside(v, func(value ast.Node) { w.merged(value, at) })

	case *ast.TagNode:
		w.merged(v.Value, at)

	case *ast.AliasNode:
		w.through(v, true, at)

	case *ast.SequenceNode:
		for _, elem := range v.Values {
			w.merged(elem, at)
		}

	case *ast.MappingNode:
		for _, entry := range v.Values {
			w.entry(entry, at)
		}

	case *ast.MappingValueNode:
		w.entry(v, at)
	}
}

// through adds the places under the anchor that the table holds for the
// name of alias, read as a value or, with merge set, as the value of a
// `<<` merge key. It skips an anchor that the path the walk reads goes
// through, and one without a place. A walk that counts adds the count of
// the anchor without reading it.
func (w *placeWalk) through(alias *ast.AliasNode, merge bool, at paths.Path) {
	anchor, ok := w.anchor(alias)
	if !ok {
		return
	}

	name, _ := astnode.Name(alias.Value)
	count := w.p.count(name, anchor, merge)

	switch {
	case count == 0:
		return
	case !w.collect:
		w.count = min(w.count+count, maxPlaces)
	default:
		w.inside(anchor, func(value ast.Node) { w.read(value, merge, at) })
	}
}

// anchor returns the anchor that the table holds for the name of alias. It
// reports false when the table does not hold one, or when that anchor is
// on the path that the walk reads.
func (w *placeWalk) anchor(alias *ast.AliasNode) (*ast.AnchorNode, bool) {
	name, ok := astnode.Name(alias.Value)
	if !ok {
		return nil, false
	}

	anchor, ok := w.p.table.Anchor(name)

	return anchor, ok && !w.open[anchor]
}

// inside calls read with the value of anchor, with the path the walk reads
// going through anchor.
func (w *placeWalk) inside(anchor *ast.AnchorNode, read func(ast.Node)) {
	if !w.open[anchor] {
		w.open[anchor] = true
		defer delete(w.open, anchor)
	}

	read(anchor.Value)
}

// keyName returns the text that a child selector matches key by, as
// [paths.Resolver.KeyName] gives it. An alias key reads the anchor that
// the table holds for its name, unless the path the walk reads goes
// through that anchor.
func (w *placeWalk) keyName(key ast.Node) (string, bool) {
	alias, ok := astnode.Content(key).(*ast.AliasNode)
	if !ok {
		return w.p.names.KeyName(key)
	}

	anchor, ok := w.anchor(alias)
	if !ok {
		return "", false
	}

	return w.p.names.KeyName(anchor.Value)
}
