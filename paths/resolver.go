package paths

import (
	"errors"
	"fmt"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/position"
)

// AliasError is the error of an alias that does not resolve, as the
// lookups of a [Resolver] find one. It wraps [ErrAlias] and the reason.
// The reason is [ErrAliasCycle] for an alias that leads back to itself and
// [ErrAnchorMissing] for one without an anchor of its name before it. It
// is [ErrReferenceAlias] for an alias whose anchor a reference document
// defines. Find the AliasError in an error with [errors.As], and read the
// alias from [AliasError.Alias] or its position from
// [AliasError.Position].
type AliasError struct {
	// Alias is the alias that does not resolve.
	Alias *ast.AliasNode
	// Cause says why the alias does not resolve. It wraps [ErrAlias]. A
	// nil Cause stands for ErrAlias itself.
	Cause error
	// Path is the path whose resolve read the alias, for the error of a
	// resolve such as [Resolver.Node]. It is set only when HasPath is
	// true.
	Path Path
	// HasPath reports whether Path is set. A call without a path, such as
	// [Resolver.Deref], leaves it false. Path alone does not tell, because
	// the zero Path is also the `@` path.
	HasPath bool
}

// Error returns the text of Cause. When HasPath is true, it names Path in
// front of that text, as in "resolve $.a.b: alias does not resolve: *x
// forms a cycle".
func (e *AliasError) Error() string {
	cause := e.Unwrap().Error()

	if !e.HasPath {
		return cause
	}

	return "resolve " + e.Path.String() + ": " + cause
}

// Unwrap returns Cause, or [ErrAlias] for a nil Cause.
func (e *AliasError) Unwrap() error {
	if e.Cause == nil {
		return ErrAlias
	}

	return e.Cause
}

// Position returns the position of Alias in the document. It reports false
// for a nil Alias and for an alias without a token or a position, such as
// one of a hand-built tree.
func (e *AliasError) Position() (position.Position, bool) {
	if e.Alias == nil {
		return position.Position{}, false
	}

	tk := e.Alias.GetToken()
	if tk == nil || tk.Position == nil {
		return position.Position{}, false
	}

	return position.NewFromToken(tk), true
}

// Resolver resolves paths in one document, from its root. Only
// [Resolver.NodeFrom] and [Resolver.MatchesFrom] take a current node for
// an `@` path to read from, as the Starting Points section of the package
// documentation describes.
//
// A Resolver reads the aliases and the keys of its document once. A caller
// should thus create one Resolver for a document and resolve every path
// through it. A Resolver is safe for concurrent use. After a change to the
// document, create a new Resolver.
//
// Create instances with [NewResolver].
type Resolver struct {
	doc      *ast.DocumentNode
	resolver *resolver
}

// ResolverOption configures a [Resolver] that [NewResolver] creates.
//
// Available options:
//   - [WithReferenceAnchors]
//   - [WithAliasLimit]
type ResolverOption func(*resolverConfig)

// resolverConfig holds the settings that a [ResolverOption] configures.
type resolverConfig struct {
	// Returns the node that an alias of a name reads in the anchor of that
	// name that a reference document defines, or nil.
	references func(name string) (ast.Node, bool)
	// Turns off the limits behind [ErrExcessiveAliasing] and
	// [ErrExcessiveMerging].
	unlimited bool
}

// WithReferenceAnchors is a [ResolverOption] that gives the anchors of the
// reference documents of the document, such as those of
// [go.jacobcolvin.com/niceyaml.WithReferences]. The function anchor
// returns the node that an alias of a name reads in the anchor of that
// name that those documents define. It reports false when they do not
// define one. That node is the tag immediately above the anchor where a
// tag comes before the anchor, as in `!!str &k 5`. Otherwise it is the
// value of the anchor. The [Resolver] also calls the function for the
// aliases inside a node that it returned.
//
// An alias reads such an anchor only when the document does not define an
// anchor of its name before the alias. A path can select such an alias but
// cannot enter it, as [ErrReferenceAlias] describes. A `<<` merge key that
// reads such an anchor brings in the keys of its mapping. A path through a
// key whose entry the merge key brings in returns that error too.
// [Resolver.MergeSourcesWithReferences] returns that mapping. A nil anchor
// does not change anything.
func WithReferenceAnchors(anchor func(name string) (ast.Node, bool)) ResolverOption {
	return func(c *resolverConfig) {
		c.references = anchor
	}
}

// WithAliasLimit is a [ResolverOption] that sets whether the [Resolver]
// limits what the selectors of a path reach and read. The default is true.
// With the limit on, a selector that aliases lead to far more nodes than
// the document holds stops with [ErrExcessiveAliasing]. Key lookups that
// read far more nodes under `<<` merge keys stop with
// [ErrExcessiveMerging]. The option sets both limits, including the one
// that an [EntryFinder] applies to its lookups.
//
// With the limit off, one path through a few hundred bytes of nested
// aliases can select millions of nodes. Turn the limit off only for a
// document that the program trusts, such as a file it ships:
//
//	r := paths.NewResolver(doc, paths.WithAliasLimit(false))
func WithAliasLimit(enabled bool) ResolverOption {
	return func(c *resolverConfig) {
		c.unlimited = !enabled
	}
}

// NewResolver creates a new [*Resolver] for doc with opts. A nil doc gives
// a Resolver without a document to resolve in. For a `$` path without a
// wildcard, [Resolver.Nearest] thus reports false, and every other method
// that resolves a path returns an error wrapping [ErrNoDocument].
func NewResolver(doc *ast.DocumentNode, opts ...ResolverOption) *Resolver {
	var cfg resolverConfig

	for _, opt := range opts {
		opt(&cfg)
	}

	if doc == nil {
		return &Resolver{resolver: &resolver{binding: noBinding, references: cfg.references, unlimited: cfg.unlimited}}
	}

	r := newResolver(doc)
	r.references = cfg.references
	r.unlimited = cfg.unlimited

	return &Resolver{doc: doc, resolver: r}
}

// Node resolves the node at the `$` path p in the document of the
// Resolver.
//
// Node looks through anchors and aliases, so the result is the content the
// path names. It stops at a tag, because the tag decides how that content
// decodes, and it keeps any anchor or alias under the tag. It also stops
// at an alias that reads a reference document and at an alias inside the
// content of the anchor it refers to. The result can thus be an alias.
//
// Wraps [ErrNoCurrentNode] for an `@` path, which [Resolver.NodeFrom]
// resolves. Returns [ErrWildcard] for a path with a `.*`, `[*]`, or `..`
// selector, which [Resolver.Nodes] resolves. Wraps [ErrNotFound] when
// nothing exists at the path, together with [ErrNoDocument] when the
// document does not have content. Wraps [ErrAlias] when an alias on the
// path does not resolve. That error is an [*AliasError], which carries the
// alias and the path. Wraps [ErrExcessiveMerging] when the key lookups of
// a selector read far more nodes under `<<` merge keys than the document
// holds.
func (r *Resolver) Node(p Path) (ast.Node, error) {
	m, err := p.single(r.resolver, r.doc)
	if err != nil {
		return nil, err
	}

	// Only the keyless match at the header of a document without content
	// comes from such a document.
	if m.keyless && !astnode.HasContent(r.doc.Body) {
		return nil, fmt.Errorf("resolve %s: %w: %w", p, ErrNotFound, ErrNoDocument)
	}

	return r.nodeOf(p, m)
}

// NodeFrom resolves the node at p with node as the current node, as
// [Resolver.Node] resolves p from the root of the document. An `@` path
// reads from the current node. The node belongs to the document of the
// Resolver, such as one that Node or NodeFrom returned. A caller that
// walks down the document can resolve each step from the node above it,
// rather than a longer path from the root each time:
//
//	spec, err := r.Node(paths.Doc().Child("spec"))
//	replicas, err := r.NodeFrom(spec, paths.Current().Child("replicas"))
//
// A `$` path reads from the document root wherever it resolves, so
// NodeFrom ignores node for one. NodeFrom gets node without the entry that
// holds it, so an `@` path that starts with the `~` selector from
// [Path.Key] does not find a key. To select the key of node, join the `$`
// path of node with p and resolve the result with Node.
//
// Returns the errors [Resolver.Node] returns, other than
// [ErrNoCurrentNode]. For an `@` path, NodeFrom does not wrap
// [ErrNoDocument], and it wraps [ErrNotFound] when node is nil.
func (r *Resolver) NodeFrom(node ast.Node, p Path) (ast.Node, error) {
	if p.absolute {
		return r.Node(p)
	}

	m, err := p.singleFrom(r.resolver, node)
	if err != nil {
		return nil, err
	}

	return r.nodeOf(p, m)
}

// nodeOf returns the content of the node of m, a match of p, as
// [Resolver.Node] gives it. A keyless match does not select a node, so
// nodeOf returns an error wrapping [ErrNotFound] for one.
func (r *Resolver) nodeOf(p Path, m match) (ast.Node, error) {
	if m.keyless {
		return nil, fmt.Errorf("resolve %s: %w", p, ErrNotFound)
	}

	node, err := r.resolver.selected(m.node)
	if err != nil {
		return nil, resolveError(p, err)
	}

	// A tree built by hand might hold a nil where the parser always puts a
	// node, and a path that reaches one selects nothing.
	if astnode.IsNil(node) {
		return nil, fmt.Errorf("resolve %s: %w", p, ErrNotFound)
	}

	return node, nil
}

// Token resolves the [*token.Token] that p points at in the document of
// the Resolver. An error at the path binds to that token. A scalar is its
// own token, and a value that holds a tag alone, as in "a: !!null", points
// at its tag. A mapping or a sequence spans many lines, so it points at
// the token that introduces it:
//
//   - The value of a mapping entry points at the key of the entry, whether
//     the value is in block or flow style.
//   - An element of a block sequence points at its "-".
//   - Any other flow mapping or flow sequence points at its own "{" or
//     "[", such as one at the root or an element of a flow sequence.
//   - A block mapping or a block sequence at the root points at its first
//     key or its first element.
//
// A path that ends in the `~` selector from [Path.Key] points at the key
// of the entry. After a sequence element or the root, which do not have a
// key, it points where the path before the `~` does. An alias at the end
// of the path points at its own token rather than at the content of its
// anchor.
//
// Token returns the same errors as [Resolver.Node], except at the end of
// the path. A `~` there without a key to select and an alias there that
// does not resolve both give a token.
func (r *Resolver) Token(p Path) (*token.Token, error) {
	m, err := p.single(r.resolver, r.doc)
	if err != nil {
		return nil, err
	}

	return p.tokenOf(m)
}

// Nearest returns the path of the nearest node the document holds on the
// way to p. It also reports whether p misses a node below that node. It
// resolves the `$` path p from the root of the document, and the path it
// returns starts at `$`.
//
// When the document does not hold a node that p names, p does not select
// anything. Nearest then returns the longest prefix of p that resolves,
// whatever selector after it misses. That prefix can hold a mapping that
// lacks a key, a sequence too short for an index, or a scalar, which does
// not hold names. An error about a value the document does not hold, such
// as a required field, points there:
//
//	// In a document that holds server and no tls under it.
//	near, ok := r.Nearest(paths.Doc().Child("server", "tls", "cert"))
//	// $.server, true
//
// A caller that inserts the missing value at the prefix must check the
// kind of the node there. Only a mapping or a null takes a key, and only a
// sequence takes an index.
//
// It reports false for a path that [Resolver.Token] resolves, for an `@`
// path, and for a path with a `.*`, `[*]`, or `..` selector. It also
// reports false for a path that enters an alias that does not resolve and
// for a document without content.
func (r *Resolver) Nearest(p Path) (Path, bool) {
	if !p.absolute || p.HasWildcard() || r.doc == nil || !astnode.HasContent(r.doc.Body) {
		return Path{}, false
	}

	// A prefix resolves whenever a longer one does, so the first prefix
	// that resolves, from the longest down, is the longest.
	for k := len(p.segments); k >= 0; k-- {
		m, err := Path{segments: p.segments[:k], absolute: true}.single(r.resolver, r.doc)
		if errors.Is(err, ErrNotFound) {
			continue
		}

		if err != nil || k == len(p.segments) {
			return Path{}, false
		}

		// A `~` that does not find a key does not select a node.
		if m.keyless {
			continue
		}

		return Doc().extend(p.segments[:k]...), true
	}

	return Path{}, false
}

// Matches resolves every node that p selects in the document of the
// Resolver, as [Resolver.Nodes] does. It returns each node with the path
// that selects it alone and with the entry or the sequence that holds it,
// as [Match] describes. A caller that checks each element of a sequence,
// each entry of a mapping, or each node a `..` selector finds can thus
// report the one it checked:
//
//	for _, m := range matches {
//		fmt.Println(m.Path) // $.items[0], $.items[1], ...
//	}
//
// A path without `.*`, `[*]`, or `..` selectors yields at most one match.
// The path of a node reached through an alias or a `<<` merge key is the
// path as written, not the location of the anchor. Returns the errors
// [Resolver.Nodes] returns.
func (r *Resolver) Matches(p Path) ([]Match, error) {
	found, err := p.matches(r.resolver, r.doc)
	if err != nil {
		return nil, err
	}

	return r.matchesOf(p, found, true)
}

// MatchesFrom resolves every node that p selects with node as the current
// node, as [Resolver.NodeFrom] resolves one node. An `@` path reads from
// node, and the path of each match is the `@` path that selects its node
// alone from node. A caller that holds a node, rather than a path to it,
// can thus list what a wildcard selects below it:
//
//	matches, err := r.MatchesFrom(spec, paths.Current().Child("containers").IndexAll())
//	// @.containers[0], @.containers[1], ...
//
// A `$` path reads from the document root wherever it resolves, so
// MatchesFrom ignores node for one. An `@` path does not yield a match
// when node is nil or when the path starts with a `~`. Returns the errors
// that [Resolver.Matches] returns, other than those that wrap
// [ErrNoCurrentNode] or, for an `@` path, [ErrNoDocument].
func (r *Resolver) MatchesFrom(node ast.Node, p Path) ([]Match, error) {
	if p.absolute {
		return r.Matches(p)
	}

	found, err := r.resolver.resolve(node, p.segments)
	if err != nil {
		return nil, resolveError(p, err)
	}

	return r.matchesOf(p, found, false)
}

// matchesOf returns the [Match] of each of found, the matches of p, as
// [Resolver.Matches] gives them. It leaves out a keyless match, which does
// not select a node. The path of each starts at `$` when absolute is set,
// and at `@` otherwise.
func (r *Resolver) matchesOf(p Path, found []match, absolute bool) ([]Match, error) {
	matches := make([]Match, 0, len(found))

	for _, m := range found {
		if m.keyless {
			continue
		}

		node, err := r.resolver.selected(m.node)
		if err != nil {
			return nil, resolveError(p, err)
		}

		// A tree built by hand might hold a nil where the parser always
		// puts a node, and Matches does not list a nil.
		if astnode.IsNil(node) {
			continue
		}

		matches = append(matches, Match{
			Node:     node,
			Path:     Path{segments: m.segs, absolute: absolute},
			Entry:    m.entry,
			Sequence: m.seq,
			Index:    m.index,
			written:  m.node,
		})
	}

	return matches, nil
}

// Nodes resolves every node that p selects in the document of the
// Resolver, in document order. Each node is the one that [Resolver.Node]
// gives for the path that selects it alone, and [Resolver.Matches] returns
// the nodes with those paths. An empty result means that nothing exists at
// the path, as in a document without content.
//
// Nodes lists one node for each path that selects it. A node that several
// aliases or `<<` merge keys lead to thus appears once for each, in the
// place of that alias or merge key. [Path.ChildAll] describes the entries
// that a `.*` selector selects. A `..name` or `..*` selector lists each
// node once, where the source writes it, as [Path.RecursiveAll] describes.
//
// Wraps [ErrNoCurrentNode] for an `@` path. Wraps [ErrNoDocument],
// together with [ErrNotFound], only when the Resolver has a nil document.
// Wraps [ErrAlias] when an alias on the path does not resolve. That error
// is an [*AliasError], as [Resolver.Node] returns one. A `.*` selector
// reads every `<<` merge key of its mapping, and a `..*` selector lists
// every value below the node it starts from. One alias without an anchor
// among them thus fails the whole call. A `.*` selector also fails, with
// an error that wraps [ErrReferenceAlias] too, when a merge key brings in
// an entry from a reference document.
//
// Wraps [ErrExcessiveAliasing] when aliases lead a selector to far more
// nodes than the document holds. Wraps [ErrExcessiveMerging] when the key
// lookups of a selector read far more nodes under `<<` merge keys than the
// document holds.
func (r *Resolver) Nodes(p Path) ([]ast.Node, error) {
	found, err := r.Matches(p)
	if err != nil {
		return nil, err
	}

	nodes := make([]ast.Node, 0, len(found))
	for _, m := range found {
		nodes = append(nodes, m.Node)
	}

	return nodes, nil
}

// Deref returns the content under node. It looks through the anchors on
// node and follows an alias to the content of the anchor it refers to, as
// [Resolver.Node] does. It stops at a tag on node or on that content, and
// keeps any anchor or alias under the tag. The result thus reads as the
// decoder reads node, and a caller can learn from the tag how the decoder
// types a scalar. A caller that walks the document itself should read the
// node that selectors apply to with [Resolver.Content], which also looks
// through the tags. Deref gives an untyped nil for a nil node and for an
// anchor or alias whose content is nil.
//
// Returns an [*AliasError] wrapping [ErrAlias] for an alias that does not
// resolve, including one under the tag it stops at. The error wraps
// [ErrReferenceAlias] too for an alias that reads a reference document.
// Deref thus fails for such an alias that [Resolver.Node] returned.
func (r *Resolver) Deref(node ast.Node) (ast.Node, error) {
	content, err := r.resolver.deref(node)
	if err != nil {
		return nil, fmt.Errorf("deref: %w", err)
	}

	return content, nil
}

// Content returns the node that selectors apply to at node. That node is
// the mapping, sequence, or scalar under every anchor, alias, and tag on
// node. The one exception is a tag that converts a collection, such as
// `!!str` on a mapping. The decoder does not read a collection there, so
// Content returns that [*ast.TagNode].
//
// A caller that walks the document itself can thus branch on the type of
// the result. The result is an [*ast.MappingNode] exactly where `.name`
// and `.*` apply to the entries below node. It is an [*ast.SequenceNode]
// exactly where `[n]` and `[*]` apply to the items below node. Any other
// result means that no selector selects below node. Content gives an
// untyped nil where [Resolver.Deref] does, such as for a nil node.
//
// Returns the errors that [Resolver.Deref] returns for node.
func (r *Resolver) Content(node ast.Node) (ast.Node, error) {
	content, err := r.resolver.collectionContent(node)
	if err != nil {
		return nil, fmt.Errorf("content: %w", err)
	}

	return content, nil
}

// KeyName returns the text a child selector matches key by, where key is
// the key node of a mapping entry. [Path.Child] with that text selects the
// value of that entry, or of a later entry of the mapping that repeats the
// key. A string key gives its unquoted text, and a block scalar key gives
// its content. Any other scalar key gives its source text, so the key 0x10
// gives the text 0x10. An alias key gives the text of the content of its
// anchor. The anchors and tags on key do not change its text.
//
// The bool result is false for a key that does not have such a text, such
// as a sequence, a mapping, or an alias key without an anchor. No selector
// selects the entry of such a key. The result is true for the quoted empty
// key `""`.
func (r *Resolver) KeyName(key ast.Node) (string, bool) {
	return r.resolver.keyName(key)
}

// Entry returns the entry that [Path.Child] with name selects in the
// mapping at node. Where a `<<` merge key brings that entry in, it belongs
// to the merge source. Entry looks through the anchors, tags, and aliases
// on node.
//
// A caller that walks a mapping itself can compare the result with an
// entry it reached to learn whether a path through name selects that
// entry. Another entry with the same key text can win over it, as the
// Resolution section of the package documentation describes.
//
// Returns an error wrapping [ErrNotFound] when node is not a mapping or
// name does not select an entry in it. Returns an [*AliasError] wrapping
// [ErrAlias] when an alias on the way does not resolve. The error wraps
// [ErrReferenceAlias] too when the entry lies in a reference document.
// Returns an error wrapping [ErrExcessiveMerging] when the lookup reads
// far more nodes under `<<` merge keys than the document holds. A caller
// that looks up many entries should use an [EntryFinder].
func (r *Resolver) Entry(node ast.Node, name string) (*ast.MappingValueNode, error) {
	return r.EntryFinder().Entry(node, name)
}

// EntryFinder finds entries in the mappings of one document, as
// [Resolver.Entry] does. All its lookups share the limit behind
// [ErrExcessiveMerging], but each call of Resolver.Entry can read as many
// nodes as that limit allows. A caller that looks up many entries should
// thus use one EntryFinder for them. An EntryFinder is not safe for
// concurrent use.
//
// Create instances with [Resolver.EntryFinder].
type EntryFinder struct {
	resolver *resolver
	reads    lookupReads
}

// EntryFinder creates a new [*EntryFinder] for the document of the
// Resolver.
func (r *Resolver) EntryFinder() *EntryFinder {
	return &EntryFinder{resolver: r.resolver}
}

// Entry returns the entry that [Path.Child] with name selects in the
// mapping at node, as [Resolver.Entry] does, with the same results and
// errors.
//
// After its lookups pass the limit, every lookup that reads a merge key
// returns an error wrapping [ErrExcessiveMerging]. A lookup of a key that
// the mapping writes itself still returns its entry.
func (f *EntryFinder) Entry(node ast.Node, name string) (*ast.MappingValueNode, error) {
	content, err := f.resolver.selectable(node)
	if err != nil {
		return nil, fmt.Errorf("entry %q: %w", name, err)
	}

	mapping, ok := content.(*ast.MappingNode)
	if !ok || mapping == nil {
		return nil, fmt.Errorf("entry %q: %w: not a mapping", name, ErrNotFound)
	}

	entry, _, ok, err := f.resolver.lookup(mapping, name, nil, &f.reads, nil)
	if err != nil {
		return nil, fmt.Errorf("entry %q: %w", name, err)
	}

	if !ok {
		return nil, fmt.Errorf("entry %q: %w", name, ErrNotFound)
	}

	return entry, nil
}

// Anchor returns the anchor that alias refers to. Where the anchor holds
// another alias, Anchor stops at the anchor, but [Resolver.Deref]
// continues to the content of the anchor that the second alias refers to.
// Anchor also returns the anchor of an alias inside the content of that
// anchor, which Deref rejects.
//
// The document holds a tagged alias, such as `!!str *x`, as an
// [*ast.TagNode] whose Value is the alias, so pass that Value to Anchor.
//
// Returns an [*AliasError] wrapping [ErrAlias] for an alias that does not
// name an anchor before it. The error of an alias whose anchor a reference
// document defines wraps [ErrReferenceAlias] too. Returns an error
// wrapping [ErrNotFound] for a nil alias.
func (r *Resolver) Anchor(alias *ast.AliasNode) (*ast.AnchorNode, error) {
	if alias == nil {
		return nil, fmt.Errorf("anchor: %w: nil alias", ErrNotFound)
	}

	tk := astnode.Token(alias.Value)
	if tk == nil {
		return nil, fmt.Errorf("anchor: %w", &AliasError{Alias: alias, Cause: errNoAliasName})
	}

	anchor, ok := r.resolver.binding().targets[alias]
	if !ok {
		return nil, fmt.Errorf("anchor: %w", &AliasError{Alias: alias, Cause: r.resolver.missingAnchor(tk.Value)})
	}

	return anchor, nil
}

// AliasValue returns the node that alias reads. That node is the tag
// immediately above the anchor of alias where a tag comes before the
// anchor, as in `!!str &k 5`. Otherwise it is the value of the anchor that
// [Resolver.Anchor] returns. AliasValue fails where Anchor fails, with the
// same error.
func (r *Resolver) AliasValue(alias *ast.AliasNode) (ast.Node, error) {
	anchor, err := r.Anchor(alias)
	if err != nil {
		return nil, err
	}

	return r.resolver.aliasValue(anchor), nil
}

// MergeSources returns the mappings the `<<` merge keys of the mapping at
// node bring in, in the order of their precedence in a decode. The result
// lists the sources of an earlier merge key first, and the sources of one
// merge key in sequence order. An earlier source thus wins over a later
// one for a key both define. MergeSources looks through the anchors, tags,
// and aliases on node, on each merge value, and on each element of a
// sequence of sources.
//
// Returns nil when node is not a mapping, and an [*AliasError] wrapping
// [ErrAlias] when an alias on the way does not resolve. MergeSources
// returns mappings of the document alone, so the error of an alias that
// reads a reference document wraps [ErrReferenceAlias].
// [Resolver.MergeSourcesWithReferences] reads such an alias.
func (r *Resolver) MergeSources(node ast.Node) ([]*ast.MappingNode, error) {
	return r.mergeSources(node, false)
}

// MergeSourcesWithReferences returns the mappings the `<<` merge keys of
// the mapping at node bring in, as [Resolver.MergeSources] does. It also
// reads a merge alias that reads an anchor of [WithReferenceAnchors]. It
// returns the mapping of the reference document that the anchor holds in
// the place of that alias.
//
// Returns nil when node is not a mapping. Returns an [*AliasError]
// wrapping [ErrAlias] when an alias on the way does not resolve, in the
// document or in a reference document.
func (r *Resolver) MergeSourcesWithReferences(node ast.Node) ([]*ast.MappingNode, error) {
	return r.mergeSources(node, true)
}

// mergeSources returns the mappings for [Resolver.MergeSources] and
// [Resolver.MergeSourcesWithReferences]. With references set, it reads an
// alias that reads a reference document.
func (r *Resolver) mergeSources(node ast.Node, references bool) ([]*ast.MappingNode, error) {
	content, err := r.resolver.unwrap(node)
	if err != nil {
		return nil, fmt.Errorf("merge sources: %w", err)
	}

	mapping, ok := content.(*ast.MappingNode)
	if !ok || mapping == nil {
		return nil, nil
	}

	var (
		sources []*ast.MappingNode
		found   []lookupSource
	)

	for _, entry := range mapping.Values {
		if entry == nil || !astnode.IsMergeKey(entry.Key) {
			continue
		}

		found, _, err = r.resolver.mergeSources(found[:0], entry.Value, nil, references)
		if err != nil {
			return nil, fmt.Errorf("merge sources: %w", err)
		}

		for _, src := range found {
			sources = append(sources, src.mapping)
		}
	}

	return sources, nil
}
