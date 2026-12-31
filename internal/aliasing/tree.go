package aliasing

import (
	"errors"
	"strconv"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/aliaslimit"
	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/internal/fault"
	"go.jacobcolvin.com/niceyaml/internal/quantity"
	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
	"go.jacobcolvin.com/niceyaml/paths"
)

// Node is a node of a YAML document, such as a *niceyaml.Node, whose
// document state [StateOf] returns.
type Node interface {
	// AST returns the go-yaml node that the Node selects.
	AST() ast.Node
}

// CheckDecode returns a [*RatioError] when n holds an alias and aliases
// make up too much of what a decode of its document reads. The count
// covers the whole document, with each alias reading its content in full.
// A decode of a node below the root reads only the anchors that the node
// needs. But CheckDecode applies one limit per document, so every node
// that holds an alias gets the verdict of its document. A node without an
// alias decodes on its own and does not read anything twice, so it passes.
// A nil Node passes too. So does every node of a document whose source
// turns the limit off with niceyaml.WithAliasLimit.
//
// An alias that only a reference document resolves counts what the anchor
// of its name holds there, as [ReferenceWeights] weighs it. Each reference
// anchor that the aliases of the document reach also counts once, as the
// definition of an anchor counts in its own document. A reached anchor
// inside another reached anchor counts as part of the outer anchor.
//
// A document thus gets the verdict that it gets with those anchors defined
// inside it, unless the anchors form a loop of names or share a name.
// Where the reference documents define one anchor name more than once,
// each alias of the name weighs the anchor that a decode reads for it.
// ReferenceWeights describes what a loop and a shared name weigh.
//
// The count depends on the document and its reference documents alone, so
// the document keeps it. A check of each item of a list thus counts the
// document once.
func CheckDecode(n Node) error {
	state := stateOf(n)
	if state == nil || !state.AliasLimit() || !holdsAlias(n.AST()) {
		return nil
	}

	return state.ExcessiveAliasing(func() error {
		return checkRead(state, readValue)
	})
}

// PastLimit reports whether aliases make up too much of what a decode of
// the whole document of n reads, as [CheckDecode] counts it. It reads the
// verdict of the document whether or not n holds an alias. So it reports
// true for every node of a document past the limit. It reports false for a
// nil Node, for a document without an alias, and for every node of a
// document whose source turns the limit off with niceyaml.WithAliasLimit.
// The document keeps the count, as it keeps the count of CheckDecode, so
// only the first call of either counts.
//
// A reader that reads the content of the aliases of a document in its own
// way, such as a lookup of the entries that a `<<` merge key brings in,
// asks PastLimit first. What it reads is part of what the count weighs. So
// it does not read the content of an alias of a document past the limit.
func PastLimit(n Node) bool {
	state := stateOf(n)
	if state == nil || !state.AliasLimit() || len(state.Facts().Aliases) == 0 {
		return false
	}

	return state.ExcessiveAliasing(func() error {
		return checkRead(state, readValue)
	}) != nil
}

// CheckDecodeText returns a [*RatioError] when n holds an alias and
// aliases make up too much of the text that the decoder writes out for the
// document of n. To decode a type with an UnmarshalText method, or one
// that reads YAML bytes, the decoder writes the node out as text with each
// alias in full. The count covers the whole document, as the count of
// [CheckDecode] does. It reads every node as text, so each scalar counts
// one node per byte of its text. A node without an alias passes. So do a
// nil Node and every node of a document that the limit does not apply to.
// The document keeps the result of the count, as it keeps the result of
// CheckDecode.
//
// An alias that only a reference document resolves writes out the text
// that the anchor of its name holds there. That text counts against the
// limit as the text of an anchor of the document does.
//
// A caller that decodes n into a type that [DecodesText] reports runs
// CheckDecodeText as well as CheckDecode. CheckDecodeText does not apply
// the [Budget] of the document. The decoder and the layer merge count the
// text that they write against the Budget.
func CheckDecodeText(n Node) error {
	state := stateOf(n)
	if state == nil || !state.AliasLimit() || !holdsAlias(n.AST()) {
		return nil
	}

	return state.ExcessiveTextAliasing(func() error {
		return checkRead(state, readText)
	})
}

// Budget bounds the text that the aliases of a document write out where a
// reader writes a node out as text. It applies in addition to the alias
// limit. The niceyaml package takes each bound from the document byte
// limit and the depth limit of the source of the document. A bound of zero
// is off.
//
// The readers that write the text count it as they write it. The decoder
// counts the text that it hands to unmarshalers, with each alias written
// out in full. A merge of layers counts the text that it writes for the
// aliases of each layer. Each byte of that text counts once, also inside
// the text of an outer alias.
type Budget struct {
	// Bytes is the most text that the aliases of the document write out,
	// in bytes, with the indent of each line.
	Bytes int
	// Depth is the most levels of mappings and sequences that the text of
	// an alias nests. The decoder counts the levels from the root of the
	// text that it hands an unmarshaler. A merge counts them from the root
	// of the layer.
	Depth int
}

// ExpansionError is the failure of a document whose aliases, written out
// in full, take the text that a reader writes past a bound of its
// [Budget]. It matches [aliaslimit.ErrExcessiveAliasing] and
// [fault.ErrLimit].
type ExpansionError struct {
	// Alias is the outermost alias whose text the reader was writing when
	// the text passed the bound.
	Alias *ast.AliasNode
	// Limit is the bound that the text passes, in bytes for the byte bound
	// and in levels for the depth bound.
	Limit int
	// Depth reports whether the text passes the depth bound of the Budget.
	// When Depth is false, the text passes the byte bound.
	Depth bool
}

// Error returns the message of e, such as "aliases repeat more than 256
// KiB of text" or "aliases nest the document more than 100 levels".
func (e *ExpansionError) Error() string {
	if e.Depth {
		return "aliases nest the document more than " + strconv.Itoa(e.Limit) + " levels"
	}

	return "aliases repeat more than " + quantity.Bytes(e.Limit) + " of text"
}

// Is reports whether target is [aliaslimit.ErrExcessiveAliasing] or
// [fault.ErrLimit].
func (e *ExpansionError) Is(target error) bool {
	return target == aliaslimit.ErrExcessiveAliasing || target == fault.ErrLimit
}

// RatioError is the failure of a document whose aliases make up too much
// of what a decode of it reads, as [aliaslimit.Excessive] reports. It
// matches [aliaslimit.ErrExcessiveAliasing].
type RatioError struct {
	// Alias is the alias of the document that repeats the most nodes. It
	// is never an alias of a reference document. When several aliases
	// repeat that count, Alias is the first of them outside every anchor,
	// such as the value that reads a chain of anchors, or else the first
	// of them. Counts stop at [aliaslimit.CountCap], so in a deep enough
	// chain several aliases repeat the same count.
	Alias *ast.AliasNode
}

// Error returns the message of e, "aliases expand the document past the
// alias limit".
func (e *RatioError) Error() string {
	return "aliases expand the document past the alias limit"
}

// Is reports whether target is [aliaslimit.ErrExcessiveAliasing].
func (e *RatioError) Is(target error) bool {
	return target == aliaslimit.ErrExcessiveAliasing
}

// stateOf returns the state of the document of n, or nil for a nil Node.
func stateOf(n Node) *State {
	if n == nil {
		return nil
	}

	return StateOf(n)
}

// checkRead counts what a decode of the document of state reads as mode.
// It returns a [*RatioError] when the aliases of the document make up too
// much of the read.
func checkRead(state *State, mode readMode) error {
	f := state.Facts()

	c := newTreeCounter(f.nulls)
	c.resolver = f.resolver
	c.enclosed = f.Enclosed
	c.reference = state.References().lookup()
	c.reached = map[*refWeight]bool{}
	c.walked = map[*refAnchor]bool{}
	c.mode = mode

	c.count(f.body, true, mode)
	c.addReached()

	if aliaslimit.Excessive(c.distinct, c.aliased) {
		return &RatioError{Alias: c.heaviest}
	}

	return nil
}

// holdsAlias reports whether node or any node below it is an alias.
func holdsAlias(node ast.Node) bool {
	if astnode.IsNil(node) {
		return false
	}

	var found aliasFinder

	ast.Walk(&found, node)

	return bool(found)
}

// aliasFinder is an [ast.Visitor] that records whether it visited an alias
// and stops the walk after it has.
type aliasFinder bool

// Visit implements [ast.Visitor].
func (f *aliasFinder) Visit(node ast.Node) ast.Visitor {
	if bool(*f) || astnode.IsNil(node) {
		return nil
	}

	if _, ok := node.(*ast.AliasNode); ok {
		*f = true

		return nil
	}

	return f
}

// readMode is how the decoder reads a node. The mode decides what a read
// of an alias to a scalar costs.
type readMode int

const (
	// A read into a value shares a scalar between its aliases.
	readValue readMode = iota

	// A read as text copies the text of a scalar at each alias to it.
	readText

	// The number of read modes.
	readModes
)

// treeCounter counts the nodes that a decode of a document tree reads, the
// way gopkg.in/yaml.v3 counts them for its alias limit. In that count,
// each alias reads the content that it refers to in full. The count covers
// a mapping that a merge key brings in, which the decoder reads again at
// every merge.
//
// An alias is a node itself, beside the content that it refers to. That
// holds for an alias inside the content of another alias too. A chain of
// tagged aliases over a mapping or a sequence therefore counts, at each
// alias, every alias that a decode follows from there.
//
// The tree is the body of a document, or an anchor of a reference document
// that [ReferenceWeights] weighs. In a document, the resolver binds each
// alias to its content. An alias that the resolver leaves to the reference
// documents reads the anchor of its name there, and the reference function
// returns its [refWeight]. Every alias of a reference anchor reads by
// name, so its counter does not hold a resolver. That holds for an alias
// inside an anchor of its own name too, so the nulls set of such a counter
// is empty. [treeCounter.resolve] finds what each alias reads.
//
// The enclosed set holds the aliases of a document that lie inside the
// anchor that they refer to, as [Facts] finds them. The derefs map holds
// what [treeCounter.deref] has found for each alias of the document. A
// chain of tagged aliases then costs one walk, however many aliases lead
// into it.
//
// An alias that does not resolve counts as one unaliased node. So does an
// alias in the nulls set, which holds the aliases that count as null, as
// [NewFacts] describes them for a document. Either kind of alias counts as
// one node wherever the counter reads it, so the count does not depend on
// the order of the aliases.
//
// Where the decoder reads a node into a value, an alias to a scalar counts
// as one unaliased node, as a shared scalar does in a decoded value. The
// decoder reads some nodes as text instead. It writes out a key that is or
// refers to a mapping, a sequence, or a !!binary scalar. It also converts
// the scalar under a text tag from its text, so the value under such a tag
// counts as text. A text tag is a !!str, !!int, !!bool, or !!binary tag,
// or a "!!" tag over a scalar after a %TAG directive that redefines the
// "!!" handle.
//
// Each copy of a scalar in that text costs its length. A scalar read as
// text therefore counts one node per byte, and an alias to it adds that
// count to the aliased nodes. The content of an anchor on a scalar counts
// its bytes too where the counter reads its definition. A scalar written
// out once therefore weighs what its anchor does.
//
// An alias to a text tag, such as *s for `&s !!str x`, counts the text
// under the tag even where the decoder reads the alias into a value. Some
// types, such as a named string type, cannot take the value that the
// decoder converted for the anchor. Where an alias decodes into such a
// type, the decoder converts the text under the tag again at each alias.
//
// An alias to a tag over another alias, such as *s for `&s !foo *k`,
// refers to what *k refers to. A mapping under k then counts in full at
// each *s, and a key *s counts as text when *k refers to a !!binary
// scalar.
//
// An alias that refers to a !!binary scalar counts the text of the scalar
// even where the decoder reads the alias into a value. A decode shares the
// bytes between such aliases, and the schema validator spells them as text
// again at each one. The !!binary tag can lie under an anchor, as in `&b
// !!binary x`, or behind a tagged alias, as it does for *s with `&s !foo
// *b`. After a %TAG directive that redefines the "!!" handle, !!binary
// names a tag of that prefix. The decoder reads the scalar under it as
// text, so an alias to it counts as an alias to a !!str scalar does.
//
// The distinct field counts the nodes of the tree once each, and an alias
// in the tree is one of them. The aliased field counts the nodes that the
// aliases in the tree repeat. The sizes maps hold the size of the content
// of each alias after the counter has read it, one map for each read mode.
// A chain of nested aliases therefore costs one read per anchor in each
// mode. The open map holds the content of each alias that the counter is
// reading. An alias that leads back into that content then counts as one
// node, and the count ends.
//
// The reached set holds the weight of each name of the reference documents
// whose anchor the aliases of a document reach, as [treeCounter.reach]
// finds them. The walked set holds each reference anchor whose aliases
// reach has read. After the counter has read the document,
// [treeCounter.addReached] adds the reads of those anchors to the count.
// The mode field holds the mode that the document reads as. A counter of a
// reference anchor has a nil reached set and does not add any reads.
//
// A counter of a reference anchor shares the [anchorCounts] of its
// [ReferenceWeights] in the kept field. It keeps there what it found for
// each anchor of the tree, and takes what the counter of another anchor
// kept. The kept field of the counter of a document is nil.
//
// For each alias that [treeCounter.reaches] has followed, the traits maps
// hold whether the content that the alias leads to has each [trait]. A
// chain of tagged aliases then costs one walk, however many aliases lead
// into it. The repeated map holds what [treeCounter.repeats] has found for
// the content of each alias.
//
// The heaviest field holds the alias of the tree that repeats the most
// nodes so far, as [RatioError] picks it. The heaviestSize field holds
// what that alias repeats. The anchored field counts the anchors around
// the node that the counter reads, but not the anchors that it reads
// through an alias. The heaviestAnchored field holds whether an anchor
// lies around heaviest.
type treeCounter struct {
	resolver  *paths.Resolver
	reference func(name string) *refWeight
	kept      *anchorCounts
	nulls     map[*ast.AliasNode]bool
	enclosed  map[*ast.AliasNode]bool
	derefs    map[*ast.AliasNode]deref
	reached   map[*refWeight]bool
	walked    map[*refAnchor]bool
	sizes     [readModes]map[ast.Node]int
	open      map[ast.Node]bool
	traits    [traits]map[*ast.AliasNode]bool
	repeated  map[ast.Node]bool
	heaviest  *ast.AliasNode
	mode      readMode
	distinct  int
	aliased   int
	anchored  int

	heaviestSize     int
	heaviestAnchored bool
}

// newTreeCounter creates a new [*treeCounter] of a tree. The set nulls
// holds the aliases of the tree that count as null. The counter does not
// resolve any alias until its caller sets the resolver, the reference
// function, or both.
func newTreeCounter(nulls map[*ast.AliasNode]bool) *treeCounter {
	return &treeCounter{
		nulls:    nulls,
		derefs:   map[*ast.AliasNode]deref{},
		sizes:    [readModes]map[ast.Node]int{{}, {}},
		open:     map[ast.Node]bool{},
		traits:   [traits]map[*ast.AliasNode]bool{{}, {}, {}},
		repeated: map[ast.Node]bool{},
	}
}

// resolve returns what alias reads. It reports false for an alias that the
// counter takes as one node. Such an alias does not resolve, or it counts
// as null. An alias reads one of two things:
//
//   - The content of an anchor of the tree, which is the first result.
//     That content can be nil.
//   - The anchor of its name in the reference documents, whose weight is
//     the second result.
//
// Where a tag lies on the way, as in `&a !!str *b`, the alias reads the
// tag as content. The counter resolves the alias under the tag when it
// reads that content. Where a tag comes before the anchor, as in `!!str &a
// 5`, the alias reads that tag too, as [paths.Resolver.AliasValue] gives
// it.
func (c *treeCounter) resolve(alias *ast.AliasNode) (ast.Node, *refWeight, bool) {
	if c.nulls[alias] {
		return nil, nil, false
	}

	if c.resolver == nil {
		ref := c.named(alias)

		return nil, ref, ref != nil
	}

	found := c.deref(alias)

	switch found.end {
	case derefContent:
		return found.target, nil, true
	case derefFailed:
		return nil, nil, false
	case derefReference:
	}

	// The walk reaches the reference documents, either at alias or at an
	// alias of the content of its anchor.
	value, err := c.resolver.AliasValue(alias)
	if err != nil {
		ref := c.named(alias)

		return nil, ref, ref != nil
	}

	return value, nil, true
}

// deref is what [treeCounter.deref] finds for an alias of a document.
type deref struct {
	// The content of the anchor of the alias, as [paths.Resolver.Deref]
	// returns it, when end is derefContent.
	target ast.Node
	// How the walk from the alias ends.
	end derefEnd
}

// derefEnd is how the walk of [treeCounter.deref] from an alias ends.
type derefEnd int

const (
	// The walk reaches content, and [paths.Resolver.Deref] returns it.
	derefContent derefEnd = iota

	// The walk reaches an alias that reads the reference documents, and
	// Deref fails with [paths.ErrReferenceAlias].
	derefReference

	// The walk reaches an alias that does not resolve or that leads back
	// to itself, and Deref fails with another error.
	derefFailed
)

// deref returns what [paths.Resolver.Deref] gives for alias, an alias of a
// document. Deref follows a chain of aliases through every tag on the way
// and checks each alias. A call of Deref for each alias of a chain of
// tagged aliases thus reads the rest of the chain each time. Every alias
// on the way leads to the same end of the walk. So deref keeps the result
// of each alias that it follows, and stops at an alias that it has kept.
// It keeps derefFailed for an alias before it follows the alias. A walk
// that returns to that alias then fails, as Deref fails for an alias that
// leads back to itself.
func (c *treeCounter) deref(alias *ast.AliasNode) deref {
	var (
		// The aliases that the walk follows, in order.
		followed []*ast.AliasNode
		// The aliases of followed after the last tag of the walk, whose
		// target is the next tag or content that the walk reaches.
		untagged []*ast.AliasNode
		node     ast.Node = alias
		end      derefEnd
	)

	// Sets the target of each alias of untagged to target. Each alias
	// keeps derefFailed until the walk ends, so a walk that passes a tag
	// and returns to the tag fails.
	reach := func(target ast.Node) {
		for _, a := range untagged {
			c.derefs[a] = deref{target: target, end: derefFailed}
		}

		untagged = untagged[:0]
	}

walk:
	for {
		if astnode.IsNil(node) {
			reach(nil)

			break
		}

		switch n := node.(type) {
		case *ast.AnchorNode:
			node = n.Value

		case *ast.TagNode:
			reach(n)

			node = n.Value

		case *ast.AliasNode:
			if found, ok := c.derefs[n]; ok {
				end = found.end
				reach(found.target)

				break walk
			}

			c.derefs[n] = deref{end: derefFailed}
			followed = append(followed, n)

			if c.enclosed[n] {
				end = derefFailed

				break walk
			}

			value, err := c.resolver.AliasValue(n)
			if err != nil {
				end = derefFailed
				if errors.Is(err, paths.ErrReferenceAlias) {
					end = derefReference
				}

				break walk
			}

			untagged = append(untagged, n)
			node = value

		default:
			reach(n)

			break walk
		}
	}

	for _, a := range followed {
		found := c.derefs[a]
		found.end = end
		c.derefs[a] = found
	}

	return c.derefs[alias]
}

// named returns the weight of the anchor that the reference documents hold
// for the name of alias, or nil when they do not hold one.
func (c *treeCounter) named(alias *ast.AliasNode) *refWeight {
	name, ok := astnode.Name(alias.Value)
	if !ok || c.reference == nil {
		return nil
	}

	return c.reference(name)
}

// reach records the reference anchor of ref as an anchor that the aliases
// of a document reach. The count of the document adds one read of each
// such anchor, as [treeCounter.addReached] describes. A read of an anchor
// also reads each anchor that an alias under it names, so reach records
// those the same way. The walked set holds each anchor whose aliases reach
// has read, so reach reads the aliases under each reference anchor once
// for a document.
func (c *treeCounter) reach(ref *refWeight) {
	if c.reached == nil || c.reached[ref] {
		return
	}

	c.reached[ref] = true

	// The depth of the call stack does not grow with the length of a chain
	// of anchors, because the loop keeps the anchors in pending.
	for pending := []*refAnchor{ref.read}; len(pending) > 0; {
		last := pending[len(pending)-1]
		pending = pending[:len(pending)-1]

		if c.walked[last] {
			continue
		}

		c.walked[last] = true

		for _, item := range last.items {
			if item.inner != nil {
				pending = append(pending, item.inner)

				continue
			}

			next := c.reference(item.name)
			if next != nil && !c.reached[next] {
				c.reached[next] = true
				pending = append(pending, next.read)
			}
		}
	}
}

// addReached adds the reads of the reference anchors in the reached set to
// the count of a document. The read of an anchor counts as the definition
// of the anchor counts in its own document. That read holds the nodes of
// every anchor inside the anchor. A reached anchor inside another reached
// anchor therefore does not add a read of its own, and each node of the
// reference documents counts once.
func (c *treeCounter) addReached() {
	// The anchors inside a reached anchor, at every depth.
	inside := map[*refAnchor]bool{}

	var pending []*refAnchor

	for ref := range c.reached {
		for pending = ref.read.appendInner(pending[:0]); len(pending) > 0; {
			last := pending[len(pending)-1]
			pending = pending[:len(pending)-1]

			// The walk from another reached anchor has marked the anchors
			// inside a marked anchor.
			if !inside[last] {
				inside[last] = true
				pending = last.appendInner(pending)
			}
		}
	}

	for ref := range c.reached {
		if inside[ref.read] {
			continue
		}

		c.distinct = aliaslimit.AddCapped(c.distinct, ref.distinct[c.mode])
		c.aliased = aliaslimit.AddCapped(c.aliased, ref.aliased[c.mode])
	}
}

// count returns the number of nodes that a decode of node reads as mode. A
// scalar counts one, or its length in bytes when read as text. A mapping
// or a sequence counts one plus the count of each key, value, or element
// in it. An anchor, a tag, or the `?` of an explicit key counts what it
// wraps. With top set, the counter reads node where the tree writes it and
// not through an alias. Then count adds its nodes to distinct and the
// nodes that its aliases repeat to aliased.
func (c *treeCounter) count(node ast.Node, top bool, mode readMode) int {
	if astnode.IsNil(node) {
		return 0
	}

	switch n := node.(type) {
	case *ast.AliasNode:
		return c.alias(n, top, mode)
	case *ast.AnchorNode:
		return c.anchor(n, top, mode)
	case *ast.TagNode:
		return c.count(n.Value, top, c.tagMode(n, mode))
	case *ast.MappingKeyNode:
		return c.count(n.Value, top, mode)
	case *ast.CommentGroupNode:
		return 0
	}

	size := 1
	if mode == readText && !isCollection(node) {
		size = textSize(node)
	}

	if top {
		c.distinct = aliaslimit.AddCapped(c.distinct, size)
	}

	switch n := node.(type) {
	case *ast.MappingNode:
		for _, entry := range n.Values {
			size = aliaslimit.AddCapped(size, c.entry(entry, top, mode))
		}

	case *ast.MappingValueNode:
		size = aliaslimit.AddCapped(size, c.entry(n, top, mode))

	case *ast.SequenceNode:
		for _, elem := range n.Values {
			size = aliaslimit.AddCapped(size, c.count(elem, top, mode))
		}
	}

	return size
}

// entry returns the number of nodes that a decode of the key and the value
// of a mapping entry reads, as [treeCounter.count] counts them. The key
// counts as text where the decoder writes it out as text.
func (c *treeCounter) entry(entry *ast.MappingValueNode, top bool, mode readMode) int {
	if entry == nil {
		return 0
	}

	keyMode := mode
	if c.keyAsText(entry.Key) {
		keyMode = readText
	}

	key := c.count(entry.Key, top, keyMode)

	return aliaslimit.AddCapped(key, c.count(entry.Value, top, mode))
}

// keyAsText reports whether the decoder writes the whole value of key out
// as text. It does so for a mapping, a sequence, or a !!binary scalar, and
// for an alias that refers to one through the aliases that
// [treeCounter.reaches] follows.
func (c *treeCounter) keyAsText(key ast.Node) bool {
	if astnode.IsNil(key) {
		return false
	}

	return c.reaches(key, traitTextKey)
}

// tagMode returns how the decoder reads the value under tag when it reads
// the tagged node as mode.
func (c *treeCounter) tagMode(tag *ast.TagNode, mode readMode) readMode {
	if c.isTextTag(tag) {
		return readText
	}

	return mode
}

// isTextTag reports whether node is a text tag. A text tag is a !!str,
// !!int, !!bool, or !!binary tag, or a "!!" tag over a scalar after a %TAG
// directive that redefines the "!!" handle. The decoder converts the
// scalar under such a tag from its text. A mapping or a sequence under a
// "!!" tag of a %TAG directive, also under an anchor or through an alias,
// reads as it does without the tag. A verbatim core tag, such as
// "!<tag:yaml.org,2002:int>", reads as its shorthand. So does a tag whose
// %TAG handle maps to the prefix of the YAML core schema, such as "!e!int"
// when a directive gives "!e!" the prefix "tag:yaml.org,2002:".
func (c *treeCounter) isTextTag(node ast.Node) bool {
	tag, ok := node.(*ast.TagNode)
	if !ok || tag.Start == nil {
		return false
	}

	if tag.Directive != nil && !yamlscan.CoreDirective(tag) {
		return !c.holdsCollection(tag.Value)
	}

	switch yamlscan.NodeTag(tag) {
	case token.StringTag, token.IntegerTag, token.BooleanTag, token.BinaryTag:
		return true
	default:
		return false
	}
}

// anchor returns the number of nodes that a decode of the content of the
// anchor reads, as [treeCounter.count] counts them. With top set, the
// counter reads the definition of the anchor. The content of an anchor on
// a scalar counts as text there, because an alias to it might copy that
// text. Elsewhere, such as in an alias to a mapping around the anchor, the
// decoder reads the anchored scalar as it reads any other. The scalar then
// counts as mode reads it. An anchor on an alias, also under a tag, does
// not define content of its own, so its alias counts the same as an alias
// without the anchor.
//
// A counter of a reference anchor keeps what it found for anchor in its
// [anchorCounts]. A later count of an anchor around anchor takes that
// result and does not read the nodes under anchor again.
func (c *treeCounter) anchor(anchor *ast.AnchorNode, top bool, mode readMode) int {
	if c.kept == nil {
		return c.countAnchor(anchor, top, mode)
	}

	key := anchorCount{anchor: anchor, mode: mode, top: top}

	found, ok := c.kept.counts[key]
	if !ok {
		distinct, aliased := c.distinct, c.aliased
		c.distinct, c.aliased = 0, 0

		found.size = c.countAnchor(anchor, top, mode)
		found.distinct, found.aliased = c.distinct, c.aliased
		c.kept.counts[key] = found

		c.distinct, c.aliased = distinct, aliased
	}

	c.distinct = aliaslimit.AddCapped(c.distinct, found.distinct)
	c.aliased = aliaslimit.AddCapped(c.aliased, found.aliased)

	return found.size
}

// countAnchor counts the content of anchor for [treeCounter.anchor].
func (c *treeCounter) countAnchor(anchor *ast.AnchorNode, top bool, mode readMode) int {
	_, onAlias := astnode.Content(anchor.Value).(*ast.AliasNode)
	if top && !onAlias && !isCollection(anchor.Value) {
		mode = readText
	}

	if !top {
		return c.count(anchor.Value, top, mode)
	}

	c.anchored++
	size := c.count(anchor.Value, top, mode)
	c.anchored--

	return size
}

// alias returns the number of nodes that a decode of the alias reads as
// mode. The number is one for an alias that does not resolve or that
// counts as null, and for an alias to a shared scalar that it does not
// read as text. Otherwise it is one for the alias itself, plus the size of
// what the alias refers to. That is the size of a mapping or a sequence,
// or the length of the text of a scalar read as text.
//
// An alias to a text tag reads the text under the tag in either mode. A
// !!str tag is such a tag, and so is a "!!" tag over a scalar after a %TAG
// directive that redefines the "!!" handle. An alias that refers to a
// !!binary scalar under other tags and anchors or through a tagged alias,
// as [treeCounter.holdsBinary] finds it, reads its text too. Where the
// decoder reads it into a value, an alias to any other scalar counts one.
// An alias to a tag over another alias, as in `&s !foo *k`, refers to what
// that alias refers to.
//
// An alias that reads the reference documents counts the size that their
// [refWeight] holds for mode, by the same rules.
//
// With top set, the counter reads the alias where the tree writes it and
// not through another alias. The method then adds one to distinct and adds
// the size of what the alias repeats to aliased. For an alias that reads
// the reference documents, it also records their anchors as reached, with
// [treeCounter.reach].
func (c *treeCounter) alias(alias *ast.AliasNode, top bool, mode readMode) int {
	target, ref, ok := c.resolve(alias)

	if top && ref != nil {
		c.reach(ref)
	}

	if !ok || (ref == nil && c.open[target]) || (mode == readValue && !c.repeats(target, ref)) {
		if top {
			c.distinct = aliaslimit.AddCapped(c.distinct, 1)
		}

		return 1
	}

	size := c.contentSize(target, ref, mode)

	if top {
		// The alias is a node of its own, as gopkg.in/yaml.v3 counts it.
		c.distinct = aliaslimit.AddCapped(c.distinct, 1)
		c.aliased = aliaslimit.AddCapped(c.aliased, size)

		c.weigh(alias, size)
	}

	return aliaslimit.AddCapped(size, 1)
}

// contentSize returns the number of nodes that an alias repeats as mode.
// The alias reads target, the content of an anchor of the tree, or ref,
// the weight of the anchor of its name in the reference documents. The
// counter reads the content of each anchor of the tree once for each mode.
func (c *treeCounter) contentSize(target ast.Node, ref *refWeight, mode readMode) int {
	if ref != nil {
		return ref.sizes[mode]
	}

	size, ok := c.sizes[mode][target]
	if !ok {
		c.open[target] = true
		size = c.count(target, false, mode)
		delete(c.open, target)

		c.sizes[mode][target] = size
	}

	return size
}

// weigh records alias, an alias of the tree that repeats size nodes, as
// the heaviest when it repeats more nodes than the heaviest so far. On a
// tie, an alias outside every anchor replaces one inside an anchor. In any
// other tie, weigh keeps the earlier alias.
func (c *treeCounter) weigh(alias *ast.AliasNode, size int) {
	anchored := c.anchored > 0

	switch {
	case c.heaviest == nil, size > c.heaviestSize:
	case size == c.heaviestSize && c.heaviestAnchored && !anchored:
	default:
		return
	}

	c.heaviest, c.heaviestSize, c.heaviestAnchored = alias, size, anchored
}

// repeats reports whether each alias reads more than a shared scalar where
// the decoder reads the alias into a value. The alias reads target, the
// content of an anchor of the tree, or ref, the weight of the anchor of
// its name in the reference documents. The answer for target depends on
// target alone, so the counter keeps it. The counter walks the anchors and
// tags of target once, however many aliases refer to the anchor.
func (c *treeCounter) repeats(target ast.Node, ref *refWeight) bool {
	if ref != nil {
		return ref.repeats
	}

	repeated, ok := c.repeated[target]
	if !ok {
		repeated = c.repeatsContent(target)
		c.repeated[target] = repeated
	}

	return repeated
}

// repeatsContent reports whether an alias to node, the content of an
// anchor, reads more than a shared scalar where the decoder reads the
// alias into a value. It does for a text tag, for a !!binary scalar, and
// for a mapping or a sequence.
func (c *treeCounter) repeatsContent(node ast.Node) bool {
	return c.isTextTag(node) || c.holdsBinary(node) || c.holdsCollection(node)
}

// textSize returns the length in bytes of the text of the scalar that node
// holds, but at least one.
func textSize(node ast.Node) int {
	size := 0

	switch n := astnode.Content(node).(type) {
	case *ast.StringNode:
		size = len(n.Value)

	case *ast.LiteralNode:
		if n.Value != nil {
			size = len(n.Value.Value)
		}

	case ast.ScalarNode:
		if tk := n.GetToken(); tk != nil {
			size = len(tk.Value)
		}
	}

	return max(size, 1)
}

// holdsCollection reports whether node holds a mapping or a sequence under
// its anchors and tags, or refers to one through the aliases that
// [treeCounter.reaches] follows.
func (c *treeCounter) holdsCollection(node ast.Node) bool {
	return c.reaches(node, traitCollection)
}

// holdsBinary reports whether node holds a !!binary tag among its anchors
// and tags, or refers to one through the aliases that
// [treeCounter.reaches] follows.
func (c *treeCounter) holdsBinary(node ast.Node) bool {
	return c.reaches(node, traitBinary)
}

// trait is a property of a node that [treeCounter.reaches] looks for
// behind the aliases that the node leads to.
type trait int

const (
	// The node holds a mapping or a sequence under its anchors and tags.
	traitCollection trait = iota

	// The decoder writes the node out as text in a key, as [isTextKey]
	// reports.
	traitTextKey

	// One of the tags around the content of the node is a !!binary tag.
	traitBinary

	// The number of traits.
	traits
)

// of reports whether node has the trait.
func (t trait) of(node ast.Node) bool {
	switch t {
	case traitCollection:
		return isCollection(node)
	case traitTextKey:
		return isTextKey(node)
	default:
		return underBinary(node)
	}
}

// reaches reports whether node has the trait want, or the content of an
// alias that node leads to has it. It follows the alias under the anchors
// and tags of node to the content of its anchor. It continues from there
// in the same way. [paths.Resolver.Deref] stops at a tag. An alias to an
// anchor such as `&s !foo *k` therefore gives the tag over *k, and reaches
// continues to the content that *k refers to. It stops at an alias that
// does not resolve, at one that counts as null, and at one that it has
// followed before. At an alias that reads the reference documents, it
// takes the answer that their [refWeight] holds.
//
// For each alias that reaches has followed for want, the traits map of
// want holds whether the content that the alias leads to has the trait.
// That answer does not depend on where the walk began. So reaches records
// it for every alias on the way and stops at an alias that it has
// recorded. It records false for an alias before it follows the alias, so
// a walk that returns to that alias finds false.
func (c *treeCounter) reaches(node ast.Node, want trait) bool {
	if want.of(node) {
		return true
	}

	var (
		results  = c.traits[want]
		followed []*ast.AliasNode
		found    bool
	)

	for {
		alias, ok := astnode.Content(node).(*ast.AliasNode)
		if !ok {
			break
		}

		if known, ok := results[alias]; ok {
			found = known

			break
		}

		results[alias] = false
		followed = append(followed, alias)

		target, ref, ok := c.resolve(alias)
		if !ok {
			break
		}

		if ref != nil {
			found = ref.traits[want]

			break
		}

		if want.of(target) {
			found = true

			break
		}

		node = target
	}

	for _, alias := range followed {
		results[alias] = found
	}

	return found
}

// isTextKey reports whether node holds a mapping or a sequence or is a
// !!binary tag, either of which the decoder writes out as text in a key.
func isTextKey(node ast.Node) bool {
	return isCollection(node) || isBinary(node)
}

// isBinary reports whether node is a !!binary tag, whose value the decoder
// reads as bytes. A %TAG directive that redefines the "!!" handle makes
// !!binary a tag of its own prefix. The decoder reads the value under such
// a tag as text, so the tag is not a !!binary tag. The verbatim tag
// "!<tag:yaml.org,2002:binary>" is a !!binary tag. So is "!e!binary" when
// a directive gives "!e!" the prefix "tag:yaml.org,2002:".
func isBinary(node ast.Node) bool {
	tag, ok := node.(*ast.TagNode)

	return ok && tag.Start != nil && (tag.Directive == nil || yamlscan.CoreDirective(tag)) &&
		yamlscan.NodeTag(tag) == token.BinaryTag
}

// underBinary reports whether one of the tags around the content of node
// is a !!binary tag. It looks through the anchors and tags of node, so it
// finds the tag in `&b !!binary x`.
func underBinary(node ast.Node) bool {
	for !astnode.IsNil(node) {
		switch n := node.(type) {
		case *ast.AnchorNode:
			node = n.Value

		case *ast.TagNode:
			if isBinary(n) {
				return true
			}

			node = n.Value

		default:
			return false
		}
	}

	return false
}

// isCollection reports whether node holds a mapping or a sequence under
// its anchors and tags.
func isCollection(node ast.Node) bool {
	switch astnode.Content(node).(type) {
	case *ast.MappingNode, *ast.MappingValueNode, *ast.SequenceNode:
		return true
	default:
		return false
	}
}
