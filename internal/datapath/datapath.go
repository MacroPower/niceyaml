// Package datapath finds where a location in decoded data lies in the
// document that the data decoded from.
//
// A decode names a mapping member by the value of its key, so the key 0x10
// sets the member 16. A path selects a key by its source text instead. A
// path built from the names of decoded data therefore might not select an
// entry, or might select the entry of another member.
//
// Several keys can set one member. With
// [go.jacobcolvin.com/niceyaml.WithAllowDuplicateKeys], a later key 16 can
// set the member of the key 0x10 again. With or without that option, the
// key 0x10 of a mapping wins over a key 16 from a `<<` merge key.
//
// An [Index] reads the members of each mapping as a decode sets them. A
// walk starts at a [Target] that holds the node that the data decoded
// from. It steps down one member or element at a time. Each step to a
// member writes the source spelling of its key into the path of the
// Target, when a path with that spelling selects the member. Each step
// also keeps the node that it reached. That node locates an error where
// the path does not select it:
//
//	t := datapath.Target{Path: paths.Current(), Node: root}
//	t = idx.Member(t, "ports")
//	t = idx.Member(t, "16") // @.ports.0x10
//	t = idx.Element(t, 0)   // @.ports.0x10[0]
//
// [Index.Reach] runs such a walk down a list of names. The names have the
// form in which a caller locates an error in decoded data.
//
// A walk in the other direction starts from the decoded data and pairs it
// with its document. [Read] gives the content of the node that the
// document holds for a value. The first entry that [Members] yields for a
// key is the one that a decode keeps. With [KeyOf] and [MapGroups], a walk
// of a decoded map names each key as the document spells it.
//
// [MemberName] copies the rule by which go-yaml's decoder names a key. It
// names a key that a decode read as a Go value, such as the key of a
// [github.com/goccy/go-yaml.MapItem]. The decoder does not offer a call
// that names a Go value. The encoder of go-yaml cannot take the place of
// such a call, because [github.com/goccy/go-yaml.ValueToNode] gives some
// keys a node that the decoder reads as another value. The float 2e+06
// gets a node that reads as 0, and a [time.Time] gets a string.
//
// [Members] and the member tables of an [Index] copy the order in which a
// decode weighs the entries of a mapping with `<<` merge keys. That order
// is the order of YAML's merge spec. An entry of the mapping wins over
// every merge key, and the later of two such entries wins. An earlier
// merge key wins over a later one, and so does an earlier source of one
// merge key. The decoder gives the values that it keeps, but not the
// entries of the document that set them.
//
// The tests compare the names of MemberName and the order of Members with
// those of the decoder.
package datapath

import (
	"cmp"
	"errors"
	"fmt"
	"iter"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/internal/mapkey"
	"go.jacobcolvin.com/niceyaml/paths"
)

// Target is where a location in decoded data lies in a document. It holds
// the path that names the location and the node that a walk reached there.
// The node locates an error where the path cannot. A walk starts at a
// Target that holds the node that the data decoded from and the path to
// that node. [Index.Member] and [Index.Element] each return the Target one
// step down.
type Target struct {
	// Node is the node at the location, or nil when the walk did not reach
	// the location.
	Node ast.Node
	// Parent is what holds Node. It is the entry of the member step that
	// reached it, or the sequence and the index of the element step that
	// reached it.
	Parent astnode.Parent
	// Path is the path that names the location.
	Path paths.Path
	// Unspelled reports whether the walk wrote a decoded name into Path
	// without finding that the name selects the entry of its member.
	Unspelled bool
}

// Token returns the token to bind an error at when the walk reached the
// location of t but Unspelled is set. The path then might not select the
// location. With key set, the error is about the key of the member, like
// the error for a path that ends in [paths.Path.Key]. The token is the one
// that [Target.Start] gives, which a path that selects the location
// resolves to.
//
// It returns nil when the path selects the location. It also returns nil
// when the walk did not reach the location, such as through a mapping with
// a key that the walk cannot name. Only the path then says where the error
// lies.
func (t Target) Token(key bool) *token.Token {
	if !t.Unspelled {
		return nil
	}

	return t.Start(key)
}

// Start returns the token that a path to the location of t resolves to,
// whether or not the path of t selects the location. With key set, the
// token is the key of the entry that holds the node, as [astnode.KeyToken]
// gives it. When key is not set, or when the node is not the value of an
// entry with a key, [astnode.PathToken] gives the token. That function
// gives a scalar its own token. It gives a mapping or a sequence the token
// that introduces it, such as the key of its entry or the "-" of its
// element. Start returns nil when the walk did not reach the location.
func (t Target) Start(key bool) *token.Token {
	if astnode.IsNil(t.Node) {
		return nil
	}

	if key {
		if tk := astnode.KeyToken(t.Parent.Entry); tk != nil {
			return tk
		}
	}

	return astnode.PathToken(t.Node, t.Parent)
}

// Index finds the members of the mappings of one document by the names
// that a decode gives them. It holds the member table of each mapping that
// it has read. Each key therefore decodes one time, however many lookups
// pass through its mapping or merge that mapping. An Index is not safe for
// concurrent use.
//
// The resolver binds the aliases of the document. The finder tells which
// entry a spelling selects. It counts the merge reads of every walk toward
// the limit behind [paths.ErrExcessiveMerging].
//
// Create instances with [NewIndex].
type Index struct {
	resolver *paths.Resolver
	finder   *paths.EntryFinder
	keys     *mapkey.Keys
	members  map[ast.Node]memberTable
}

// memberTable holds the members of one mapping, by the name that a decode
// gives each key. It is complete when it names every member that the
// decode keeps. The mapping of an incomplete table might hold a member
// whose name the table does not hold. [Index.memberNodes] describes which
// members such a table omits.
type memberTable struct {
	members  map[string]memberNode
	complete bool
}

// NewIndex creates a new [*Index] that follows aliases through r. It names
// each key of the document as keys names it, so a member has the name that
// niceyaml's decode gives its key.
func NewIndex(r *paths.Resolver, keys *mapkey.Keys) *Index {
	return &Index{resolver: r, finder: r.EntryFinder(), keys: keys, members: map[ast.Node]memberTable{}}
}

// Member returns the [Target] one step down from t, at the member whose
// decoded name is name. It adds a `.name` selector to the path of the
// Target.
//
// The name is the one that the decoder produced. The source might spell it
// another way, such as 0x10 for the member name 16. Member matches each
// key of the mapping at t by its decoded name and writes the source
// spelling of that key into the path instead. The spelling is the text
// that [paths.Resolver.KeyName] gives the key, and a path selector matches
// that text.
//
// Member follows each alias through the resolver of the index, so it
// reaches the node that a path through the same alias resolves to. A key
// under an aliased mapping takes its source spelling too, and an alias key
// takes the spelling of the content of its anchor. A member that a merge
// key brings in takes the spelling that its source gives the key.
//
// A name that Member cannot follow keeps its decoded form, such as a name
// behind an alias that does not resolve. The name also keeps its decoded
// form when t does not hold a node, and when Member finds the key but
// cannot spell it.
//
// Member writes a spelling only where a path selector with that spelling
// selects the entry that sets the member, as the finder of the index
// reports. A path selector compares the text of keys, but a decode
// compares their values. So a path selector can select another entry with
// the same spelling instead. That entry can be a later key of the mapping,
// a key of the mapping beside the merge key that brings in the member, or
// a key of an earlier merge source. The name then keeps its decoded form,
// and that form might not select an entry, or might select another entry.
//
// Where the name that Member writes does not select the entry of its
// member, every step below keeps its decoded name too. A spelled key below
// that name resolves under the entry that the name selects, not under the
// member. The Target then reports the path as unspelled. Member still
// follows each member that it finds, so the Target holds the node of the
// location, and [Target.Token] locates an error there. A member that
// Member does not find leaves the Target with a nil Node.
//
// The finder reads the sources of the merge keys for each spelling that
// the mapping itself does not hold. Steps through one index share the
// limit of one [paths.EntryFinder] on those reads. Past that limit, the
// finder does not report an entry for such a key, so its name and every
// name below keep their decoded forms.
func (idx *Index) Member(t Target, name string) Target {
	content := idx.Deref(t.Node)
	member := idx.lookup(content, name)

	if !t.Unspelled {
		var (
			spelled string
			ok      bool
		)

		if member.entry != nil {
			spelled, ok = idx.resolver.KeyName(member.entry.Key)
		}

		switch {
		case ok && idx.selects(content, spelled, member):
			name = spelled

		case idx.selects(content, name, member):
			// The decoded name selects the entry as it is.

		default:
			t.Unspelled = true
		}
	}

	t.Path = t.Path.Child(name)
	t.Node, t.Parent = member.value, astnode.Parent{Entry: member.entry}

	return t
}

// Element returns the [Target] one step down from t, at the element at
// index of the sequence at t. It adds a `[n]` selector to the path of the
// Target. It follows each alias on the way to the sequence, as
// [Index.Member] does. The Target holds a nil Node when t does not hold a
// sequence, or when the sequence does not have an element at that index.
//
// Element panics if index is negative, as [paths.Path.Index] does.
func (idx *Index) Element(t Target, index int) Target {
	content := idx.Deref(t.Node)

	t.Path = t.Path.Index(index)
	t.Node, t.Parent = ElementNode(content, index), astnode.Parent{}

	if seq, ok := content.(*ast.SequenceNode); ok && !astnode.IsNil(t.Node) {
		t.Parent = astnode.Parent{Sequence: seq, Index: index}
	}

	return t
}

// Deref returns the content under node, as [Deref] finds it through the
// resolver of the index.
func (idx *Index) Deref(node ast.Node) ast.Node {
	return Deref(idx.resolver, node)
}

// Deref returns the mapping, sequence, or scalar under node. It looks
// through what [astnode.Content] looks through and follows each alias
// through r. It returns nil for an alias that does not resolve. It also
// returns nil for an alias that it reaches a second time, such as an alias
// that leads back to itself through a tag.
func Deref(r *paths.Resolver, node ast.Node) ast.Node {
	var followed []*ast.AliasNode

	for {
		node = astnode.Content(node)

		alias, ok := node.(*ast.AliasNode)
		if !ok {
			return node
		}

		if slices.Contains(followed, alias) {
			return nil
		}

		followed = append(followed, alias)

		target, err := r.Deref(alias)
		if err != nil {
			return nil
		}

		node = target
	}
}

// Read returns the content of node, as [paths.Resolver.Deref] finds it, so
// the result can be a tag. The argument node is the value that the
// document holds for a field, an element, or a map value, and r binds the
// aliases of the document.
//
// The bool result reports whether node holds a value to decode. It is
// false for a nil node, for a null, and for an alias to a null. It is also
// false for an alias that does not resolve. The node is then nil. A null
// that has an anchor or a tag of its own, as in "&a null", counts as a
// value.
func Read(r *paths.Resolver, node ast.Node) (ast.Node, bool) {
	if astnode.IsNil(node) {
		return nil, false
	}

	held := node
	if alias, ok := node.(*ast.AliasNode); ok {
		anchor, err := r.Anchor(alias)
		if err != nil {
			return nil, false
		}

		held = astnode.Content(anchor)
	}

	if astnode.IsNil(held) || held.Type() == ast.NullType {
		return nil, false
	}

	content, err := r.Deref(node)
	if err != nil || astnode.IsNil(content) {
		return nil, false
	}

	return content, true
}

// ParentAt returns what holds the node that p selects in the document of
// r, for [astnode.PathToken]. When p ends in a `.name` selector, the
// holder is the entry that the selector selects. When p ends in an `[n]`
// selector, the holder is the sequence and the index. ParentAt does not
// check whether the sequence has an element at that index.
//
// The key of an entry does not have a holder, and a `~` that does not find
// a key does not select a node. ParentAt thus returns the zero
// [astnode.Parent] for a path that ends in `~`. It also returns the zero
// Parent for the root of the document and for a path that ends in any
// other selector. A `.name` selector that does not find an entry gives the
// zero Parent too, and so does an `[n]` selector that does not find a
// sequence. The zero Parent also stands for a path when
// [paths.Resolver.Node] cannot resolve the part before the last selector,
// such as a part that holds a `[*]`.
func ParentAt(r *paths.Resolver, p paths.Path) astnode.Parent {
	last, ok := p.Last()
	if !ok || p.IsKey() {
		return astnode.Parent{}
	}

	above, _ := p.Parent()

	node, err := r.Node(above)
	if err != nil {
		return astnode.Parent{}
	}

	switch last.Kind {
	case paths.SelectorChild:
		entry, err := r.Entry(node, last.Name)
		if err == nil {
			return astnode.Parent{Entry: entry}
		}

	case paths.SelectorIndex:
		if seq, ok := Deref(r, node).(*ast.SequenceNode); ok {
			return astnode.Parent{Sequence: seq, Index: last.Index}
		}

	default:
		// A selector that can select several nodes does not name one of
		// them.
	}

	return astnode.Parent{}
}

// MergeSources returns the mappings that entry, an entry with a `<<` merge
// key, brings in. It returns them in the order of their precedence in a
// decode, as [paths.Resolver.MergeSources] finds them. It returns an error
// that wraps [paths.ErrAlias] when an alias on the way does not resolve.
func MergeSources(r *paths.Resolver, entry *ast.MappingValueNode) ([]*ast.MappingNode, error) {
	return r.MergeSources(&ast.MappingNode{Values: []*ast.MappingValueNode{entry}})
}

// Members returns the entries of mapping and of the mappings that its `<<`
// merge keys bring in. The entries come in the order of their precedence
// in a decode, as the package documentation describes. The first entry
// that Members yields for a key is therefore the one that the decode
// keeps. Members skips each entry without a key and each entry with a
// merge key.
//
// It yields the entries of mapping first, from the last one back. An entry
// of the mapping wins over every merge key, and the later of two entries
// wins. It then yields the entries that the merge keys bring in. An
// earlier merge key wins over a later one, so it reads the merge keys in
// document order. An earlier source of one merge key wins over a later
// one, so it reads those sources in their order too. It yields the entries
// of each source as it yields those of mapping. It reads the sources of a
// merge key from reference documents too, as
// [paths.Resolver.MergeSourcesWithReferences] finds them.
//
// A merge key whose sources do not resolve might set any key that the
// entries before it in that order do not set. So Members stops there. It
// reads each mapping one time, at the first place where it reaches the
// mapping. It does not yield the entries again when another merge key or
// source brings in the same mapping.
func Members(r *paths.Resolver, mapping *ast.MappingNode) iter.Seq[*ast.MappingValueNode] {
	return func(yield func(*ast.MappingValueNode) bool) {
		members(r, mapping, map[*ast.MappingNode]bool{}, yield)
	}
}

// members yields the entries that [Members] yields for mapping. It reports
// false when the walk ends early. The walk ends at a merge key whose
// sources do not resolve, and when yield returns false.
func members(
	r *paths.Resolver, mapping *ast.MappingNode, seen map[*ast.MappingNode]bool,
	yield func(*ast.MappingValueNode) bool,
) bool {
	if seen[mapping] {
		return true
	}

	seen[mapping] = true

	for _, entry := range slices.Backward(mapping.Values) {
		if entry != nil && entry.Key != nil && !astnode.IsMergeKey(entry.Key) && !yield(entry) {
			return false
		}
	}

	for _, entry := range mapping.Values {
		if entry == nil || entry.Key == nil || !astnode.IsMergeKey(entry.Key) {
			continue
		}

		sources, err := r.MergeSourcesWithReferences(&ast.MappingNode{Values: []*ast.MappingValueNode{entry}})
		if err != nil {
			return false
		}

		for _, src := range sources {
			if !members(r, src, seen, yield) {
				return false
			}
		}
	}

	return true
}

// ElementNode returns the element at index of the sequence that node
// holds. It returns nil when node does not hold a sequence, such as for a
// typed nil, and when the sequence does not have an element at that index.
func ElementNode(node ast.Node, index int) ast.Node {
	seq, ok := astnode.Content(node).(*ast.SequenceNode)
	if !ok || index < 0 || index >= len(seq.Values) {
		return nil
	}

	return seq.Values[index]
}

// MemberNode returns the value node of the member whose decoded name is
// name, in the mapping that node holds. It returns nil when the index does
// not find such a member. It looks through what [astnode.Content] looks
// through but does not follow aliases. [Index.Deref] follows them.
func (idx *Index) MemberNode(node ast.Node, name string) ast.Node {
	return idx.lookup(node, name).value
}

// Lacks reports whether the value that a decode reads from node is sure to
// lack a member of the given name. It reports true for a mapping when the
// index names every member and name is not one of those names. It also
// reports true for a sequence or a scalar, because only a mapping holds
// members. It follows each alias on the way to the value, as
// [Index.Member] does.
//
// It reports false where the index cannot tell, such as for a nil node or
// behind an alias that does not resolve. It also reports false when
// the mapping or one of its merge sources holds a key that the index
// cannot name, or a merge key whose sources do not resolve. Such a key
// might set a member of any name.
func (idx *Index) Lacks(node ast.Node, name string) bool {
	content := idx.Deref(node)
	if content == nil {
		return false
	}

	table := idx.memberNodes(content)
	_, found := table.members[name]

	return table.complete && !found
}

// SelectsEntry reports whether a path selector with name selects an entry
// of the mapping that node holds, as the finder of the index reports. It
// follows each alias on the way to the mapping, as [Index.Member] does.
// Where the finder cannot tell, such as past the limit behind
// [paths.ErrExcessiveMerging], it also reports true, because the selector
// might select an entry. It reports false for a nil node and for an alias
// that does not resolve.
func (idx *Index) SelectsEntry(node ast.Node, name string) bool {
	if astnode.IsNil(node) {
		return false
	}

	_, err := idx.finder.Entry(idx.Deref(node), name)

	return !errors.Is(err, paths.ErrNotFound)
}

// SelectsOther reports whether a path selector with name selects an entry
// of the mapping that node holds, where a decode gives the key of that
// entry another name. For example, a decode gives the key 3.10 the name
// 3.1. A path that ends in name then selects an entry that does not set a
// member of that name. It follows each alias on the way to the mapping, as
// [Index.Member] does.
//
// It also reports true for an entry whose key the index cannot name,
// because such a key might set a member of any name. It reports false
// where the index finds a member of the given name in the mapping, because
// [Index.Member] tells which entry sets that member. It also reports false
// where the finder of the index returns an error or does not find an
// entry.
func (idx *Index) SelectsOther(node ast.Node, name string) bool {
	content := idx.Deref(node)
	if content == nil || idx.lookup(content, name).entry != nil {
		return false
	}

	entry, err := idx.finder.Entry(content, name)
	if err != nil || entry == nil {
		return false
	}

	decoded, ok := idx.keyName(entry.Key)

	return !ok || decoded != name
}

// lookup returns the member that [Index.memberNodes] finds for name in the
// mapping that node holds. It returns a member with nil nodes when
// memberNodes does not find one.
func (idx *Index) lookup(node ast.Node, name string) memberNode {
	return idx.memberNodes(node).members[name]
}

// selects reports whether a path selector with name selects the entry that
// sets member in the mapping that node holds, as the finder of idx
// reports. It reports false for a member with a nil entry. It also reports
// false where the finder returns an error, such as
// [paths.ErrExcessiveMerging] after its lookups pass the limit behind that
// error.
func (idx *Index) selects(node ast.Node, name string, member memberNode) bool {
	entry, err := idx.finder.Entry(node, name)

	return err == nil && member.entry != nil && entry == member.entry
}

// memberNode holds the entry that sets a mapping member, with the value
// node of that entry.
type memberNode struct {
	entry *ast.MappingValueNode
	value ast.Node
}

// memberNodes returns the members of the mapping that node holds, by the
// name that a decode gives each key. It returns an empty table for any
// other node. Where several entries of the mapping decode to one name, the
// table holds the last one, whose value the decode keeps.
//
// An entry of the mapping wins over every merge key. The sources of a
// merge key set only the members that the mapping and the earlier merge
// keys do not set. When several sources set one member, the table holds
// the member of the earliest source.
//
// A merge key might have a source that does not resolve or that leads back
// to the mapping. It might also have a source with an incomplete table of
// its own, such as a source that holds a key without a name. Each such
// source might set a member of any name that the table does not hold yet.
// The table therefore omits the members of that source, of the later
// sources, and of the later merge keys. When a source does not resolve,
// the table omits the members of every source of its merge key.
//
// A key without a name might set a member of any name. Such keys include
// an alias key that does not resolve, and a typed-nil key that a tree
// built by hand might hold. The key might replace the member of every
// entry before it and every member that a merge key sets, so the table
// omits those members.
func (idx *Index) memberNodes(node ast.Node) memberTable {
	node = astnode.Content(node)

	if table, ok := idx.members[node]; ok {
		return table
	}

	// A merge source that leads back to node reads this incomplete table.
	idx.members[node] = memberTable{}

	table := memberTable{members: map[string]memberNode{}, complete: true}
	members, _ := astnode.Entries(node)

	for _, member := range slices.Backward(members) {
		// A tree built by hand might hold a nil entry, which does not set
		// a member.
		if member == nil || astnode.IsMergeKey(member.Key) {
			continue
		}

		name, ok := idx.keyName(member.Key)
		if !ok {
			table.complete = false

			break
		}

		if _, seen := table.members[name]; !seen {
			table.members[name] = memberNode{entry: member, value: member.Value}
		}
	}

	for _, member := range members {
		if !table.complete {
			break
		}

		if member != nil && astnode.IsMergeKey(member.Key) && !idx.addMerged(table.members, member) {
			table.complete = false
		}
	}

	idx.members[node] = table

	return table
}

// keyName returns the member name that a decode gives key, as the keys of
// the index name it, and reports whether the key has one. A merge key has
// no name, because the decoder folds its value into the mapping.
func (idx *Index) keyName(key ast.MapKeyNode) (string, bool) {
	if astnode.IsMergeKey(key) {
		return "", false
	}

	return idx.keys.Key(key)
}

// addMerged reads the sources of the merge key of member. It adds each
// member of those sources to found, unless found already holds a member of
// that name. An earlier source takes precedence over a later one, as it
// does in a decode. It reports false when the sources do not resolve, or
// when the table of one of them is not complete. Before it reports false
// for such a table, it adds the members of the sources before that one.
func (idx *Index) addMerged(found map[string]memberNode, member *ast.MappingValueNode) bool {
	sources, err := MergeSources(idx.resolver, member)
	if err != nil {
		return false
	}

	for _, src := range sources {
		table := idx.memberNodes(src)
		if !table.complete {
			return false
		}

		for name, m := range table.members {
			if _, seen := found[name]; !seen {
				found[name] = m
			}
		}
	}

	return true
}

// MemberName returns the member name that a decode into a map gives a key
// whose Go value is key, such as the key of a
// [github.com/goccy/go-yaml.MapItem]. A string key gives its text, and any
// other key gives its printed Go value. A nil key gives null rather than
// the <nil> that [fmt.Sprint] prints for it. The go-yaml decoder names a
// key value that way, but it does not offer a call that names a Go value.
// An [Index] names each key node of a document through [mapkey.Keys]
// instead.
//
// A decode with [github.com/goccy/go-yaml.UseOrderedMap] reads a mapping
// in a key as a [github.com/goccy/go-yaml.MapSlice]. A decode into a map
// reads it as a map[string]any, which prints differently. MemberName
// prints each MapSlice in key as that map, so a later item of a name
// replaces an earlier one.
//
// The decoder gives each key of such a MapSlice as a string that it
// printed itself. MemberName does not change that string. So a mapping in
// a key of such a MapSlice prints as in "[{a 1}]", but a decode into a map
// gives "map[a:1]".
func MemberName(key any) string {
	switch k := key.(type) {
	case nil:
		return "null"
	case string:
		return k
	default:
		return fmt.Sprint(unordered(k))
	}
}

// unordered returns v with each [yaml.MapSlice] in it as the
// map[string]any that a decode into a map reads, as [MemberName] names its
// items.
func unordered(v any) any {
	switch x := v.(type) {
	case yaml.MapSlice:
		m := make(map[string]any, len(x))
		for _, item := range x {
			m[MemberName(item.Key)] = unordered(item.Value)
		}

		return m

	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = unordered(e)
		}

		return out

	default:
		return v
	}
}

// Reach walks t down names and returns the path to the location that they
// lead to. With key set, the location is the key of the entry there. The
// second result is the token to bind an error at where the path does not
// bind at the location. The token is nil where the path binds there, or
// where the walk did not reach a node to bind at. The third result is the
// number of names that the path holds.
//
// A name leads to an element when the walk is at a sequence and the name
// reads as an index, as [strconv.Itoa] writes one. Any other name leads to
// a member. For a value that the walk reaches, Reach returns the path of
// its [Target] and the token that [Target.Token] gives. It does the same
// for a value that the walk cannot follow, because the walk cannot tell
// there whether the data holds it. A schema reports a violation of such a
// value the same way.
//
// A value that the data lacks ends the walk. The data lacks an element
// past the end of its sequence, and it lacks a member where [Index.Lacks]
// reports so. The walk also treats a member as missing where a key of the
// mapping spells the name but sets a member of another name, as
// [Index.SelectsOther] reports. A path through that key does not stand for
// the member.
//
// For a missing value, Reach returns the path of the last value that the
// walk reached, with the missing name below it as the caller wrote it.
// That path does not end in a `~`, even with key set. It does not hold the
// names after the missing one, so the caller writes them below it in the
// form that it knows.
//
// The path to a missing value usually binds as any path to a key that the
// document omits, and the token is then nil. It binds elsewhere when the
// path to the last value does not select that value. It also binds
// elsewhere when a key of the mapping there spells the missing name, as
// [Index.SelectsEntry] reports. In both cases, the token is the one that
// [Target.Start] gives the last value with key set.
//
// The argument selectors makes the walk read some steps as a path of the
// document reads them. A `.name` or an `[n]` selector at the index of a
// name takes the place of that name. A `.name` selector matches a key by
// its source text, as [paths.Resolver.Entry] does. The walk reads the name
// itself where selectors holds the zero [paths.Selector] or is too short
// to hold one.
func (idx *Index) Reach(
	t Target,
	names []string,
	selectors []paths.Selector,
	key bool,
) (paths.Path, *token.Token, int) {
	for i, name := range names {
		var (
			next  Target
			lacks bool
		)

		if i < len(selectors) && selectors[i].Kind != 0 {
			next, lacks = idx.selectorStep(t, selectors[i])
		} else {
			next, lacks = idx.step(t, name)
		}

		if !lacks {
			t = next

			continue
		}

		if t.Unspelled || idx.SelectsEntry(t.Node, name) {
			return next.Path, t.Start(true), i + 1
		}

		return next.Path, nil, i + 1
	}

	path := t.Path
	if key {
		path = path.Key()
	}

	return path, t.Token(key), len(names)
}

// Find walks t down names as [Index.Reach] does and returns the path to
// the location that they lead to. It reports whether that path selects the
// location. It reports false when the data lacks a value there, and when
// the walk did not reach a node. It also reports false when the walk wrote
// a decoded name that might not select its member, as [Target.Unspelled]
// describes.
//
// The path to a missing value holds the missing name as Reach writes it.
// It holds each name after that one as a `.name` selector.
func (idx *Index) Find(t Target, names []string) (paths.Path, bool) {
	for i, name := range names {
		next, lacks := idx.step(t, name)
		if lacks {
			return next.Path.Child(names[i+1:]...), false
		}

		t = next
	}

	return t.Path, !t.Unspelled && !astnode.IsNil(t.Node)
}

// step returns the target one name down from t, as [Index.Reach] reads a
// name. It also reports whether the data lacks a value there. The target
// of a value that the data lacks holds its path and a nil node.
func (idx *Index) step(t Target, name string) (Target, bool) {
	if index, ok := elementIndex(idx.Deref(t.Node), name); ok {
		next := idx.Element(t, index)

		return next, astnode.IsNil(next.Node)
	}

	// The walk does not call [Index.Member] for a member that the data
	// lacks, because Member looks up the entry that the name selects, and
	// that lookup can read merge sources. The walk thus reads the same
	// merge sources as a schema that requires the member.
	if idx.Lacks(t.Node, name) || idx.SelectsOther(t.Node, name) {
		return Target{Path: t.Path.Child(name)}, true
	}

	return idx.Member(t, name), false
}

// selectorStep returns the target one path selector down from t, as a path
// of the document reads sel. It also reports whether the document lacks a
// value there. An `[n]` selector selects an element as [Index.Element]
// does. A `.name` selector selects the entry that [paths.Resolver.Entry]
// finds by the source text of its key. The walk might not tell whether the
// mapping holds that entry, such as behind an alias that does not resolve.
// The target then holds a nil node, as a member that [Index.Member] cannot
// follow does.
func (idx *Index) selectorStep(t Target, sel paths.Selector) (Target, bool) {
	if sel.Kind == paths.SelectorIndex {
		next := idx.Element(t, sel.Index)

		return next, astnode.IsNil(next.Node)
	}

	next := Target{Path: t.Path.Child(sel.Name), Unspelled: t.Unspelled}
	if astnode.IsNil(t.Node) {
		return next, false
	}

	entry, err := idx.finder.Entry(t.Node, sel.Name)
	if err != nil {
		return next, errors.Is(err, paths.ErrNotFound)
	}

	next.Node, next.Parent = entry.Value, astnode.Parent{Entry: entry}

	return next, false
}

// elementIndex returns the index that name stands for, and true, when node
// is a sequence and name is an index as [strconv.Itoa] writes one. Such an
// index consists of decimal digits without a sign or a leading zero. Any
// other name is the name of a member, and so is an index that is too large
// for an int.
func elementIndex(node ast.Node, name string) (int, bool) {
	if _, ok := node.(*ast.SequenceNode); !ok {
		return 0, false
	}

	if name == "" || (len(name) > 1 && name[0] == '0') {
		return 0, false
	}

	for i := range len(name) {
		if name[i] < '0' || name[i] > '9' {
			return 0, false
		}
	}

	index, err := strconv.Atoi(name)

	return index, err == nil
}

// nanKey stands in a name table for a NaN key. A NaN does not equal any
// value, itself included, so it does not find an entry under its own
// value.
type nanKey struct{}

// timeKey stands in a name table for a [time.Time] key. A [time.Time]
// holds a pointer to its location. A decode of an offset such as +05:30
// makes a new location each time, so two such keys that decode from the
// same text are not equal. The fields together form the key in the table.
//
//nolint:unused // The fields tell the keys of a table apart.
type timeKey struct {
	zone   string
	sec    int64
	nsec   int
	offset int
}

// KeyOf returns the value under which a table of key names holds the name
// of a map key. A key that decodes from a document entry then finds the
// name of that entry. The value is a stand-in for a float NaN and for a
// [time.Time], alone or behind an interface. For any other key, the value
// is key itself. A pointer key stands for the value that it points to,
// because go-yaml decodes a pointer key as that value. The bool result is
// false for a key that cannot key a map.
func KeyOf(key reflect.Value) (any, bool) {
	key = pointee(key)
	if !key.Comparable() {
		return nil, false
	}

	v := key
	if v.Kind() == reflect.Interface && !v.IsNil() {
		v = v.Elem()
	}

	if v.CanFloat() && math.IsNaN(v.Float()) {
		return nanKey{}, true
	}

	if tm, ok := reflect.TypeAssert[time.Time](v); ok {
		zone, offset := tm.Zone()

		return timeKey{zone: zone, sec: tm.Unix(), nsec: tm.Nanosecond(), offset: offset}, true
	}

	return key.Interface(), true
}

// pointee returns the value that key points to when key is a non-nil
// pointer to a value that can key a map. It returns key itself otherwise.
// The go-yaml decoder decodes a pointer key as the value that it points
// to, so that value names the key rather than the address. A value that
// cannot key a map might hold a slice or a map that refers back to itself,
// and formatting such a value does not finish. So pointee returns a
// pointer to such a value as it is, and [mapKey] names it by its type. It
// also returns an interface that holds a pointer as it is, because go-yaml
// never decodes a key of an interface type to a pointer.
func pointee(key reflect.Value) reflect.Value {
	if key.Kind() == reflect.Pointer && !key.IsNil() && key.Elem().Comparable() {
		return key.Elem()
	}

	return key
}

// MapEntry is one entry of a decoded map.
type MapEntry struct {
	// Key is the key of the entry.
	Key reflect.Value
	// Value is the value of the entry.
	Value reflect.Value
}

// MapGroup holds the entries of a decoded map that share one path segment
// and one key type, as [MapGroups] orders them.
type MapGroup struct {
	// Seg is the path segment of the entries.
	Seg string
	// Entries holds the entries of the group.
	Entries []MapEntry
	// Ambiguous reports whether several entries share Seg, in this group
	// or another, so that a path cannot select the entry of one key.
	Ambiguous bool
}

// mapEntry is a [MapEntry] with the path segment and the type name that
// order its key.
type mapEntry struct {
	MapEntry

	seg, typeName string
}

// MapGroups returns the entries of v, a decoded map, in groups that share
// a path segment and a key type. It orders the groups by segment and then
// by the name of the key type. The order therefore does not depend on how
// the map iterates. The argument names maps the value that [KeyOf] gives a
// key to the text of the key as the document spells it.
//
// The segment of a key is its text in names. When names does not hold the
// key, the segment is the string itself for a string key, and the
// formatted value for any other key. A non-nil pointer that [KeyOf] does
// not look through gives its type in parentheses instead, such as
// (*[]interface {}). A non-nil pointer behind an interface is such a
// pointer. Formatting it prints either a value that might refer back to
// itself or an address that changes from run to run.
//
// A key that prints such an address, alone or in one of its parts, gives
// its own type the same way. For example, a key of type [*ast.TagNode]
// that decodes from "!!seq [5]" has the segment (*ast.TagNode). Several
// keys of one such type share a segment.
//
// KeyOf can give several keys one value, such as several NaN keys, several
// time keys of one instant and zone, or several pointer keys to equal
// values. One text in names cannot tell such keys apart. So MapGroups
// deletes the text of those keys from names, and the keys then share one
// segment. Keys of different types can share a segment too, such as 1 and
// "1" in a map[any]T. A `<<` merge can bring in such a key beside one that
// the mapping spells.
//
// MapGroups marks a group as ambiguous when several entries share its
// segment. It reads each value from the iteration rather than by a lookup
// of its key. A NaN key does not equal any key, itself included, so a
// lookup cannot find it.
func MapGroups(v reflect.Value, names map[any]string) []MapGroup {
	entries := make([]mapEntry, 0, v.Len())
	shared := map[any]int{}

	for it := v.MapRange(); it.Next(); {
		key := it.Key()
		if k, ok := KeyOf(key); ok {
			shared[k]++
		}

		entries = append(entries, mapEntry{Key: key, Value: it.Value()})
	}

	for k, n := range shared {
		if n > 1 {
			delete(names, k)
		}
	}

	for i := range entries {
		entries[i].seg = mapKey(entries[i].Key, names)
		entries[i].typeName = keyTypeName(entries[i].Key)
	}

	compareKeys := func(a, b mapEntry) int {
		return cmp.Or(strings.Compare(a.seg, b.seg), strings.Compare(a.typeName, b.typeName))
	}

	slices.SortFunc(entries, compareKeys)

	ambiguous := map[string]bool{}

	for i := 1; i < len(entries); i++ {
		if entries[i].seg == entries[i-1].seg {
			ambiguous[entries[i].seg] = true
		}
	}

	var groups []MapGroup

	for len(entries) > 0 {
		n := 1
		for n < len(entries) && compareKeys(entries[0], entries[n]) == 0 {
			n++
		}

		group := MapGroup{Seg: entries[0].seg, Ambiguous: ambiguous[entries[0].seg]}
		for _, e := range entries[:n] {
			group.Entries = append(group.Entries, e.MapEntry)
		}

		groups = append(groups, group)
		entries = entries[n:]
	}

	return groups
}

// mapKey returns the path segment for a map key, as [MapGroups] describes.
func mapKey(key reflect.Value, names map[any]string) string {
	if k, ok := KeyOf(key); ok {
		if name, ok := names[k]; ok {
			return name
		}
	}

	held := pointee(key)
	if held.Kind() == reflect.String {
		return held.String()
	}

	v := held
	if v.Kind() == reflect.Interface && !v.IsNil() {
		v = v.Elem()
	}

	if v.Kind() == reflect.Pointer && !v.IsNil() {
		return "(" + v.Type().String() + ")"
	}

	if printsAddress(v) {
		return "(" + keyTypeName(key) + ")"
	}

	return fmt.Sprint(held.Interface())
}

// printsAddress reports whether [fmt.Sprint] prints a memory address for v,
// a value that can key a map, or for a part of v. The fmt package prints
// the address of each non-nil pointer and channel. It formats a value with
// a formatting method through that method instead, except in an unexported
// field, where it cannot call the method.
func printsAddress(v reflect.Value) bool {
	if v.IsValid() && v.CanInterface() {
		switch v.Interface().(type) {
		case fmt.Formatter, fmt.Stringer, error:
			return false
		}
	}

	switch v.Kind() {
	case reflect.Pointer, reflect.Chan, reflect.UnsafePointer:
		return !v.IsNil()

	case reflect.Interface:
		return printsAddress(v.Elem())

	case reflect.Struct:
		for _, field := range v.Fields() {
			if printsAddress(field) {
				return true
			}
		}

	case reflect.Array:
		for i := range v.Len() {
			if printsAddress(v.Index(i)) {
				return true
			}
		}

	default:
	}

	return false
}

// keyTypeName returns the name of the type of a map key. For a key of an
// interface type, that is the type of the value that the interface holds,
// or "" for a nil interface.
func keyTypeName(key reflect.Value) string {
	if key.Kind() == reflect.Interface {
		if key.IsNil() {
			return ""
		}

		key = key.Elem()
	}

	return key.Type().String()
}
