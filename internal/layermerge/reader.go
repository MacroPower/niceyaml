package layermerge

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/aliasing"
	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/internal/mapkey"
	"go.jacobcolvin.com/niceyaml/internal/reftable"
	"go.jacobcolvin.com/niceyaml/internal/yamldecode"
	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
	"go.jacobcolvin.com/niceyaml/paths"
)

// errNoScalarText is the error of a node that a merge cannot write into
// the merged document. Such a node is not a collection and does not hold
// text.
var errNoScalarText = errors.New("node has no text to merge")

// Reader reads the value of one layer as the go-yaml decoder reads it,
// into a [Value] without aliases or `<<` merge keys.
//
// An alias reads the anchor that the [paths.Resolver] of the document
// binds it to. A decode of the layer reads the same anchor. When the
// resolver does not bind an alias to an anchor, the alias reads the anchor
// that the [*reftable.Table] of the reference documents of the layer holds
// for its name. Every alias inside a reference document reads its anchor
// the same way. An alias inside the anchor it refers to reads as null, as
// the decoder reads it.
//
// The merged document holds the values of several documents under the
// preamble of one of them. So each tag of the value names the tag that it
// names in its own document, whatever the %TAG directives of the merged
// document declare. A tag whose handle a directive of its own document
// declares reads in its verbatim form. So "!e!y" reads as
// "!<tag:x,2000:y>" when a directive gives "!e!" the prefix "tag:x,2000:".
// The parser gives each "!!" tag under a "%TAG !!" directive with a custom
// prefix that directive, and such a tag reads in its verbatim form too.
// Every other tag keeps its text.
//
// A tag on an alias of a scalar reads the value of the anchor, but a tag on
// the scalar itself reads its text. So after "x: &x 0x10", the value of
// "!!str *x" takes the text `!!str "16"` and not "!!str 0x10".
// [Reader.respell] gives that text.
//
// The read counts the text that [Text] writes for the content that each
// alias of the layer copies, against Budget. An alias at the place of a
// value takes the bytes that Text writes for its copy at that place, less
// the bytes that the aliases inside the copy took. An alias under a `<<`
// merge key takes the bytes that Text writes for each entry that it brings
// into the mapping. The bytes that the aliases inside the value of the
// entry took come off that count. An alias at the key of an entry takes
// the bytes of the key that Text writes for it. So each byte of alias text
// counts once. The levels of the layer above the place of an alias and the
// levels of its copy count against the depth bound. A read past a bound
// fails with an [*aliasing.ExpansionError] at the outermost alias of the
// layer whose text passed the bound.
type Reader struct {
	// Ctx cancels the read. The read can run long, because it copies the
	// anchor of each alias in full.
	Ctx context.Context
	// UnnamedKey is the error of a key without a name. The read wraps it
	// in a [NodeError].
	UnnamedKey error
	// Handles returns the handles that the %TAG directives of the document
	// holding tk declare, or nil when no document of the layer or of its
	// reference documents holds tk. When Handles is nil, or returns nil,
	// each tag other than a "!!" tag with a Directive keeps its text.
	Handles func(tk *token.Token) *yamlscan.TagHandles
	// Enclosed holds each alias of the layer that lies inside the anchor
	// it refers to. Each such alias reads as null.
	Enclosed map[*ast.AliasNode]bool
	// The anchors whose content the reader is inside.
	open map[*ast.AnchorNode]bool
	// References holds the anchors of the reference documents of the
	// layer, or nil when the layer does not have any.
	References *reftable.Table
	// The node that each alias that the read followed reads.
	followed map[*ast.AliasNode]ast.Node
	// The results of [Reader.respell], by the outermost tag.
	respelled map[*ast.TagNode]respelling
	// The decoder of [Reader.decode], or nil before its first call.
	dec *yamldecode.Decoder
	// The keys that a decode of the layer gives, for [Reader.identity], or
	// nil before its first call.
	keys *mapkey.Keys
	// Plain keeps the decodes of the scalar keys, which the readers of
	// several layers can share. With a nil Plain, the reader keeps its own.
	Plain *mapkey.Plain
	// Resolver resolves the aliases and the key names of the layer.
	Resolver *paths.Resolver
	// The outermost alias of the layer whose content the read copies, or
	// copied last.
	outer *ast.AliasNode
	// Budget bounds the text that the read writes for the aliases of the
	// layer, as [Reader] describes. A bound of zero is off.
	Budget aliasing.Budget
	// Layer is the index of the layer among the layers the merge reads.
	// Each value the read returns holds it as [Value.Layer].
	Layer int
	// The count of the aliases whose content the read copies, one inside
	// the other.
	copying int
	// The bytes of alias text that the read took off Budget.
	charged int
	// The count of the mappings and the sequences of the layer around the
	// value that the read reads.
	level int
	// Positions reports whether the errors of the layer report positions.
	// [Value.ErrorLayer] prefers a layer that does.
	Positions bool
	// Whether the value that the read reads is an element of a sequence.
	element bool
}

// NodeError is the error of a node that the reader cannot merge. Such a
// node is an alias without an anchor, a scalar without text, or a key
// without a name.
type NodeError struct {
	// Err is the reason the reader cannot merge the node.
	Err error
	// Token is the token the error lies at. It is nil inside a reference
	// document, because a node there does not have a position in the
	// layer.
	Token *token.Token
}

// Error returns the message of Err.
func (e *NodeError) Error() string {
	return e.Err.Error()
}

// Unwrap returns Err.
func (e *NodeError) Unwrap() error {
	return e.Err
}

// Read returns the value of node, the body of the document of the layer.
// It returns a [*NodeError] for a node it cannot merge, and the error of
// Ctx when Ctx ends.
func (r *Reader) Read(node ast.Node) (*Value, error) {
	if r.open == nil {
		r.open = map[*ast.AnchorNode]bool{}
	}

	return r.value(node, false)
}

// value returns the value under node. The ref flag says that node lies in
// a reference document, where an alias reads only the reference documents.
// It returns the error of Ctx when Ctx is done. It checks Ctx for each
// value it reads, because the read copies the anchor of each alias in
// full.
func (r *Reader) value(node ast.Node, ref bool) (*Value, error) {
	err := r.Ctx.Err()
	if err != nil {
		return nil, err
	}

	var v *Value

	err = r.follow(node, ref, takenTag{}, func(content ast.Node, tag takenTag, ref bool) error {
		var start int

		if tag.alias != nil {
			start = r.enterCopy(tag.alias)
			defer r.leaveCopy()
		}

		var err error

		v, err = r.content(content, ref)
		if err != nil {
			return err
		}

		// A decode reads a written null under "!!str" or "!!binary" by its
		// text, so the value is a scalar, which replaces what lies below it.
		if tag.spells && v.kind == kindNull && v.written {
			v.kind = kindScalar
		}

		v.tag = tag.text

		// Nil content is an alias inside its own anchor, which reads as
		// null. The tag stands alone there.
		if tag.aliased > 0 && content != nil {
			r.retag(v, tag)
		}

		if tag.alias != nil {
			return r.spend(v, start)
		}

		return nil
	})

	return v, err
}

// retag gives v, the content of an alias under tag, the tag and the text
// that [Reader.respell] finds. It does not change a mapping or a sequence,
// because every tag that a layer can hold there reads as the collection.
//
// A tag on an alias of a null reads as the tag over a null that the
// document leaves out. For "!!str" and "!!binary", that null is "" or empty
// bytes in a scalar and a null in a collection. So v remains a null, which
// keeps the value below it. The tags on the way can also give a value with
// content, as when "!!str" reads the empty bytes of "!!binary" as "[]".
// Then v becomes a scalar.
func (r *Reader) retag(v *Value, tag takenTag) {
	if v.kind != kindNull && v.kind != kindScalar {
		return
	}

	null := v.kind == kindNull

	s, ok := r.respell(tag, v.text, null)
	if !ok {
		return
	}

	v.tag, v.text = s.tag, s.text

	if null {
		v.written = s.text != ""
		if !s.holdsNull() {
			v.kind = kindScalar
		}
	}
}

// enterCopy notes that the read copies the content of alias, and returns
// the bytes that the aliases of the layer took so far. The alias is the
// outermost alias of the copy when the read does not copy the content of
// another alias.
func (r *Reader) enterCopy(alias *ast.AliasNode) int {
	if r.copying == 0 {
		r.outer = alias
	}

	r.copying++

	return r.charged
}

// leaveCopy notes that the read has copied the content of an alias.
func (r *Reader) leaveCopy() {
	r.copying--
}

// spend takes the text that [Text] writes for v, the copy of an alias at
// the place of the value that the read reads, off the budget. The aliases
// inside the copy took what the read took after it had taken start bytes.
func (r *Reader) spend(v *Value, start int) error {
	var bytes, levels int

	if r.level == 0 {
		bytes, levels = documentSize(v), v.levels()
	} else {
		bytes, levels = Size(v, 2*r.level, r.element)
	}

	return r.take(bytes, levels, start)
}

// spendEntry takes the text that [Text] writes for an entry of a mapping
// that a `<<` merge of an alias brings in off the budget. That text holds
// the indent of the mapping, the key, the ":", and value. The aliases
// inside value took what the read took after it had taken start bytes.
func (r *Reader) spendEntry(key string, value *Value, start int) error {
	bytes, levels := Size(value, 2*r.level, false)
	bytes += 2*(r.level-1) + len(key) + len(":")

	return r.take(bytes, levels, start)
}

// take takes bytes off the budget, less what the read took after it had
// taken start bytes. The text nests levels below the value that the read
// reads. It returns an [*aliasing.ExpansionError] at the outermost alias
// of the copy when the text passes a bound of the budget.
func (r *Reader) take(bytes, levels, start int) error {
	cost := max(bytes-(r.charged-start), 0)
	r.charged += cost

	if r.Budget.Bytes > 0 && r.charged > r.Budget.Bytes {
		return &aliasing.ExpansionError{Alias: r.outer, Limit: r.Budget.Bytes}
	}

	if r.Budget.Depth > 0 && r.level+levels > r.Budget.Depth {
		return &aliasing.ExpansionError{Alias: r.outer, Limit: r.Budget.Depth, Depth: true}
	}

	return nil
}

// enter notes that the read enters a mapping or a sequence of the layer,
// whose values are elements when element is set. It returns the function
// that leaves it.
func (r *Reader) enter(element bool) func() {
	level, inside := r.level, r.element
	r.level, r.element = level+1, element

	return func() { r.level, r.element = level, inside }
}

// takenTag is the tag that [Reader.follow] takes on its way to the content
// under a node.
type takenTag struct {
	// The first alias that follow passed, or nil when it passed none.
	alias *ast.AliasNode
	// The text of the tag, as [Reader.tagText] gives it, or empty when
	// follow does not take a tag.
	text string
	// The tag and each tag that follow passed after it, outermost first.
	tags []*ast.TagNode
	// The count of the tags that lie on an alias, or above a tag that does.
	// They come first in tags.
	aliased int
	// Whether follow passed a tag that [spellsNull] reports and no alias
	// after it. A written null then reads by its text.
	spells bool
}

// follow calls visit with the content behind the anchors, aliases, tags,
// and `?` indicators under node. It also passes whether that content lies
// in a reference document, and a tag. The tag is outer, or else the first
// tag on the way that [tagsNoValue] does not report. Each anchor on the
// way stays open while visit runs. An alias inside its own anchor gives
// nil content.
//
// Follow also records in the followed map the node that each alias on the
// way reads, for [Reader.decode].
func (r *Reader) follow(
	node ast.Node, ref bool, outer takenTag, visit func(content ast.Node, tag takenTag, ref bool) error,
) error {
	if astnode.IsNil(node) {
		return visit(nil, outer, ref)
	}

	switch n := node.(type) {
	case *ast.AnchorNode:
		if r.open[n] {
			return visit(nil, outer, ref)
		}

		r.open[n] = true
		defer delete(r.open, n)

		return r.follow(n.Value, ref, outer, visit)

	case *ast.AliasNode:
		// An alias that lies inside the anchor it refers to reads as null
		// wherever the reader reaches it from. The open anchors alone miss
		// one that a `<<` merge key brought in, because mapping reads that
		// value after the anchor has closed.
		if !ref && r.Enclosed[n] {
			return visit(nil, outer, ref)
		}

		anchor, inRef, err := r.anchor(n, ref)
		if err != nil {
			return err
		}

		if r.followed == nil {
			r.followed = map[*ast.AliasNode]ast.Node{}
		}

		// The decoder takes the value of an anchor for an alias of it.
		r.followed[n] = anchor
		if a, ok := anchor.(*ast.AnchorNode); ok {
			r.followed[n] = a.Value
		}

		outer.aliased, outer.spells = len(outer.tags), false
		if outer.alias == nil {
			outer.alias = n
		}

		return r.follow(anchor, inRef, outer, visit)

	case *ast.TagNode:
		if outer.text == "" && !tagsNoValue(n) {
			outer.text = r.tagText(n)
		}

		if outer.text != "" {
			outer.tags = append(outer.tags, n)
			outer.spells = outer.spells || spellsNull(n)
		}

		return r.follow(n.Value, ref, outer, visit)

	case *ast.MappingKeyNode:
		return r.follow(n.Value, ref, outer, visit)
	case *ast.DocumentNode:
		return r.follow(n.Body, ref, outer, visit)
	default:
		return visit(node, outer, ref)
	}
}

// tagText returns the text of tag as the merged document writes it. That
// text names the tag that tag names in its own document. A "!!" tag with a
// suffix and a Directive takes its verbatim form, and so does a tag whose
// handle a directive of its document declares. The verbatim form escapes
// each byte that is not a URI character, as [yamlscan.VerbatimTag] does.
// Every other tag keeps its text, and so does "!!" alone.
func (r *Reader) tagText(tag *ast.TagNode) string {
	tk := tag.GetToken()
	text := tk.Value

	if suffix, ok := strings.CutPrefix(text, "!!"); ok {
		// Under "%TAG !! !", the verbatim form of "!!" is "!<!>", which
		// the scanner refuses, so "!!" alone keeps its text, as
		// [yamlscan.TagHandles.Verbatim] keeps a tag without a suffix.
		if suffix == "" {
			return text
		}

		// The parser gives a "!!" tag a Directive only under a "%TAG !!"
		// directive with a prefix other than "tag:yaml.org,2002:". Under
		// the prefix "tag:a,2000:", "!!int" reads as "!<tag:a,2000:int>".
		if prefix, ok := directivePrefix(tag.Directive); ok {
			return yamlscan.VerbatimTag(prefix + suffix)
		}

		return text
	}

	if r.Handles == nil {
		return text
	}

	handles := r.Handles(tk)
	if handles == nil {
		return text
	}

	if verbatim, ok := handles.Verbatim(text); ok {
		return verbatim
	}

	return text
}

// directivePrefix returns the prefix that directive, a %TAG directive,
// gives its handle. It reports false for a nil directive and for one that
// does not hold a handle and a prefix.
func directivePrefix(directive *ast.DirectiveNode) (string, bool) {
	if directive == nil || len(directive.Values) != 2 {
		return "", false
	}

	prefix, ok := directive.Values[1].(*ast.StringNode)
	if !ok {
		return "", false
	}

	return prefix.Value, true
}

// spellsNull reports whether a decode reads a written null under tag by
// its text. It does under the "!!str" and the "!!binary" tag of the YAML
// core schema, also in a verbatim form or through a %TAG handle.
func spellsNull(tag *ast.TagNode) bool {
	if tag.Directive != nil && !yamlscan.CoreDirective(tag) {
		return false
	}

	name := yamlscan.NodeTag(tag)

	return name == token.StringTag || name == token.BinaryTag
}

// tagsNoValue reports whether tag stands over a missing or null value and
// the go-yaml decoder reads it as null, as [astnode.IsTaggedNull]
// describes. The merged document writes that null as text. Behind a local
// tag the text reads as a string, and behind a tag such as "!!map" it does
// not parse.
func tagsNoValue(tag *ast.TagNode) bool {
	return astnode.IsTaggedNull(tag) && (astnode.IsNil(tag.Value) || tag.Value.Type() == ast.NullType)
}

// anchor returns the anchor alias reads, and whether that anchor lies in a
// reference document. An alias of the document reads the anchor the
// resolver binds it to. An alias that the resolver does not bind to an
// anchor reads the anchor that References holds for its name. Every alias
// of a reference document reads that anchor too.
//
// Where a tag comes before the anchor, as in "!!str &k 5", anchor returns
// the tag right above the anchor in its place. YAML puts the tag and the
// anchor on one node, so the alias reads the tag too, as
// [paths.Resolver.AliasValue] and [reftable.Table.Value] give it.
func (r *Reader) anchor(alias *ast.AliasNode, ref bool) (ast.Node, bool, error) {
	if !ref {
		anchor, err := r.Resolver.Anchor(alias)
		if err == nil && anchor != nil {
			value, _ := r.Resolver.AliasValue(alias) //nolint:errcheck // Anchor found the anchor.

			return heldBy(value, anchor), false, nil
		}
	}

	name, _ := astnode.Name(alias.Value)

	anchor, ok := r.References.Anchor(name)
	if !ok {
		err := fmt.Errorf("%w: *%s has no anchor to read", paths.ErrAlias, name)

		return nil, false, r.invalid(err, alias, ref)
	}

	value, _ := r.References.Value(name)

	return heldBy(value, anchor), true, nil
}

// heldBy returns value, the node that an alias of anchor reads, when it is
// the tag right above anchor, and anchor otherwise.
func heldBy(value ast.Node, anchor *ast.AnchorNode) ast.Node {
	if tag, ok := value.(*ast.TagNode); ok && tag.Value == ast.Node(anchor) {
		return tag
	}

	return anchor
}

// content returns the value of content, a node [Reader.follow] found.
func (r *Reader) content(content ast.Node, ref bool) (*Value, error) {
	v := &Value{Layer: r.Layer, shown: r.Layer, shows: r.Positions}

	switch n := content.(type) {
	case nil:
		v.text = "null"
	case *ast.NullNode:
		tk := n.GetToken()

		v.text, v.written = tk.Value, tk.Type == token.NullType

	case *ast.MappingNode, *ast.MappingValueNode:
		entries, _ := astnode.Entries(content)

		defer r.enter(false)()

		return v, r.mapping(v, entries, ref)

	case *ast.SequenceNode:
		v.kind = kindSequence

		defer r.enter(true)()

		for i, elem := range n.Values {
			item, err := r.value(elem, ref)
			if err != nil {
				return nil, err
			}

			item.index = i

			v.items = append(v.items, item)
		}

	default:
		text, ok := scalarText(content)
		if !ok {
			return nil, r.invalid(errNoScalarText, content, ref)
		}

		v.kind, v.text = kindScalar, text
	}

	return v, nil
}

// invalid returns err as the [*NodeError] of node, a node the layer cannot
// merge: an alias, a scalar, or the key of an entry. The error lies at the
// token that [astnode.PathToken] gives node without a parent. A node of a
// reference document does not have a position in the layer, so its error
// does not lie at a token.
func (*Reader) invalid(err error, node ast.Node, ref bool) error {
	if ref {
		return &NodeError{Err: err}
	}

	return &NodeError{Err: err, Token: astnode.PathToken(astnode.Content(node), astnode.Parent{})}
}

// flatEntry is an entry of a mapping as [Reader.flatten] finds it. It
// holds the key and the value, and whether they lie in a reference
// document. It also holds the name that a path in the merged document
// selects the key by, and the name that a path in the layer selects it by.
// The merge field is the alias of the `<<` merge key that brought the
// entry into the mapping, or nil.
type flatEntry struct {
	key       ast.Node
	value     ast.Node
	merge     *ast.AliasNode
	name      string
	layerName string
	ref       bool
}

// mapping fills v with the entries of a mapping: its own entries and the
// entries that its `<<` merge keys bring in. It reads the values of only
// the entries that the mapping keeps.
func (r *Reader) mapping(v *Value, entries []*ast.MappingValueNode, ref bool) error {
	v.kind = kindMapping

	var f flattened

	err := r.flatten(&f, entries, ref)
	if err != nil {
		return err
	}

	for _, id := range f.order {
		entry := f.kept[id]

		key, value, err := r.entry(entry)
		if err != nil {
			return err
		}

		merged := &mapEntry{id: id, name: entry.name, key: key, value: value}

		if entry.layerName != entry.name {
			merged.layerNames = map[int]string{r.Layer: entry.layerName}
		}

		v.add(merged)
	}

	return nil
}

// entry returns the key and the value of entry. An entry that a `<<` merge
// of an alias brings in copies the content of that alias, so its text
// spends the budget.
func (r *Reader) entry(entry flatEntry) (string, *Value, error) {
	var start int

	if entry.merge != nil {
		start = r.enterCopy(entry.merge)
		defer r.leaveCopy()
	}

	key, err := r.key(entry.key, entry.ref)
	if err != nil {
		return "", nil, err
	}

	value, err := r.value(entry.value, entry.ref)
	if err != nil {
		return "", nil, err
	}

	if entry.merge != nil {
		err = r.spendEntry(key, value, start)
		if err != nil {
			return "", nil, err
		}
	}

	return key, value, nil
}

// flattened holds the entries that a mapping keeps, as [Reader.flatten]
// finds them. It holds the entry of each key by the identity of the key,
// as [Reader.identity] gives it, and the identities in the order in which
// the document first sets them.
type flattened struct {
	kept  map[string]flatEntry
	order []string
}

// set keeps entry under id, the identity of its key. An entry of the
// mapping itself replaces the entry that f holds, and a merged entry goes
// in only where f does not hold one.
func (f *flattened) set(id string, entry flatEntry, own bool) {
	if f.kept == nil {
		f.kept = map[string]flatEntry{}
	}

	if _, ok := f.kept[id]; !ok {
		f.order = append(f.order, id)
	} else if !own {
		return
	}

	f.kept[id] = entry
}

// flatten fills f with each entry of entries under the identity of its
// key, as [Reader.identity] gives it, in document order. It adds the
// entries of each `<<` merge key at the place where that key stands. The
// decoder reads the merge keys in the order of YAML's merge spec. An entry
// of the mapping wins over every merge key, and the later of two such
// entries wins. An earlier merge key wins over a later one, and so does an
// earlier source of one merge key. So f holds the entry that the decoder
// keeps. Flatten returns an error for a key without a name or an identity.
func (r *Reader) flatten(f *flattened, entries []*ast.MappingValueNode, ref bool) error {
	for _, entry := range entries {
		if entry == nil {
			continue
		}

		if astnode.IsMergeKey(entry.Key) {
			err := r.merged(f, entry.Value, ref)
			if err != nil {
				return err
			}

			continue
		}

		layerName, ok := r.Resolver.KeyName(entry.Key)
		if !ok {
			return r.invalid(r.UnnamedKey, entry.Key, ref)
		}

		name, err := r.keyName(entry.Key, layerName, ref)
		if err != nil {
			return err
		}

		id, err := r.identity(entry.Key, ref)
		if err != nil {
			return err
		}

		f.set(id, flatEntry{key: entry.Key, value: entry.Value, name: name, layerName: layerName, ref: ref}, true)
	}

	return nil
}

// merged fills f with the entries the value of a `<<` merge key brings in,
// as [Reader.flatten] describes. The value is a mapping, or a sequence of
// mappings that apply in order. It skips any other value, and each element
// of the sequence that is not a mapping. It reads each mapping by itself,
// so the entries of a mapping win over those of its own merge keys.
//
// Each entry that a mapping of an alias brings in records the outermost
// alias on the way to it, as [flatEntry] describes.
func (r *Reader) merged(f *flattened, value ast.Node, ref bool) error {
	source := func(content ast.Node, alias *ast.AliasNode, ref bool) error {
		entries, ok := astnode.Entries(content)
		if !ok {
			return nil
		}

		var inner flattened

		err := r.flatten(&inner, entries, ref)
		if err != nil {
			return err
		}

		for _, id := range inner.order {
			entry := inner.kept[id]
			if alias != nil {
				entry.merge = alias
			}

			f.set(id, entry, false)
		}

		return nil
	}

	return r.follow(value, ref, takenTag{}, func(content ast.Node, tag takenTag, ref bool) error {
		seq, ok := content.(*ast.SequenceNode)
		if !ok {
			return source(content, tag.alias, ref)
		}

		for _, elem := range seq.Values {
			err := r.follow(elem, ref, takenTag{}, func(content ast.Node, inner takenTag, ref bool) error {
				alias := tag.alias
				if alias == nil {
					alias = inner.alias
				}

				return source(content, alias, ref)
			})
			if err != nil {
				return err
			}
		}

		return nil
	})
}

// key returns the YAML text of key, the key of a mapping entry, with its
// tag in front. A key at an alias copies the scalar of its anchor, so its
// text spends the budget.
func (r *Reader) key(key ast.Node, ref bool) (string, error) {
	var text string

	err := r.follow(key, ref, takenTag{}, func(content ast.Node, tag takenTag, _ bool) error {
		scalar, ok := scalarText(content)
		if !ok {
			return r.invalid(r.UnnamedKey, key, ref)
		}

		text = r.spellKey(content, scalar, tag).String()

		if tag.alias != nil {
			start := r.enterCopy(tag.alias)
			defer r.leaveCopy()

			return r.take(len(text), 0, start)
		}

		return nil
	})

	return text, err
}

// keyName returns the name that a path selects key by in the merged
// document, where layerName is the name that a path in the layer selects
// it by. The two differ for a key that the merged document writes as a
// converted value in quotes. So after "x: &x 0x10", the name of "!!str *x"
// is "16", and its layerName is "0x10".
func (r *Reader) keyName(key ast.Node, layerName string, ref bool) (string, error) {
	name := layerName

	err := r.follow(key, ref, takenTag{}, func(content ast.Node, tag takenTag, _ bool) error {
		// A key without a tag keeps its text.
		if tag.text == "" {
			return nil
		}

		scalar, ok := scalarText(content)
		if !ok {
			return r.invalid(r.UnnamedKey, key, ref)
		}

		if s := r.spellKey(content, scalar, tag); s.quoted {
			name = s.unquoted
		}

		return nil
	})

	return name, err
}

// identity returns the name that a decode into an any value gives key, as
// [mapkey.Keys.Key] finds it. The decoder reads two keys of one identity
// as one key. So 80, 0x50, and "80" share the identity "80", but the
// identity of "0x50" is "0x50". Each alias of key reads the node that
// [Reader.follow] found for it, so the read must follow key first, as
// [Reader.keyName] does.
func (r *Reader) identity(key ast.Node, ref bool) (string, error) {
	if r.keys == nil {
		r.keys = mapkey.NewKeys(r.reads, nil)

		if r.Plain != nil {
			r.keys.Share(r.Plain)
		}
	}

	id, ok := r.keys.Key(key)
	if !ok {
		return "", r.invalid(r.UnnamedKey, key, ref)
	}

	return id, nil
}

// spellKey returns the text of a key, where [Reader.follow] passes content
// with tag, and scalar is the text that [scalarText] gives content.
func (r *Reader) spellKey(content ast.Node, scalar string, tag takenTag) spelling {
	s := spelling{tag: tag.text, text: scalar}

	// A "!!str" or "!!binary" tag over a null that the document leaves out
	// reads "" or empty bytes. A block key cannot write the tag alone, so
	// the key writes the empty string after it.
	if tag.spells && unwrittenNull(content) {
		s.text, s.quoted = `""`, true
	}

	if tag.aliased > 0 {
		if respelled, ok := r.respell(tag, s.text, false); ok {
			respelled.quoted = respelled.quoted || (s.quoted && respelled.text == s.text)

			return respelled
		}
	}

	return s
}

// unwrittenNull reports whether content is a null that the document leaves
// out.
func unwrittenNull(content ast.Node) bool {
	null, ok := content.(*ast.NullNode)
	if !ok {
		return false
	}

	tk := null.GetToken()

	return tk == nil || tk.Type == token.ImplicitNullType
}

// scalarText returns the YAML text that reads as the scalar node on one
// line of a block collection. It reports false for a node that is not a
// scalar. A scalar that is not a string keeps the text of the source, such
// as 0x10 or 1.50. A string keeps its text and its quotes where they read
// the same on one line, and takes double quotes otherwise.
func scalarText(node ast.Node) (string, bool) {
	switch n := node.(type) {
	case nil:
		return "", false

	case *ast.LiteralNode:
		if n.Value == nil {
			return `""`, true
		}

		return strconv.Quote(n.Value.Value), true

	case *ast.StringNode:
		return stringText(n), true

	case ast.ScalarNode:
		if tk := n.GetToken(); tk != nil {
			return tk.Value, true
		}
	}

	return "", false
}

// stringText returns the YAML text of the string n, as [scalarText]
// describes.
func stringText(n *ast.StringNode) string {
	tk := n.GetToken()

	switch {
	case tk == nil, tk.Type == token.DoubleQuoteType, strings.ContainsFunc(n.Value, notPrintable):
		return strconv.Quote(n.Value)
	case tk.Type == token.SingleQuoteType:
		return "'" + strings.ReplaceAll(n.Value, "'", "''") + "'"
	case !plainSafe(n.Value):
		return strconv.Quote(n.Value)
	default:
		return n.Value
	}
}

// notPrintable reports whether r is a character a quoted scalar writes as
// an escape, such as a line break or a tab.
func notPrintable(r rune) bool {
	return !unicode.IsPrint(r)
}

// plainSafe reports whether the text s of a plain scalar reads as that
// scalar on a line of a block collection, as a key or as a value. A flow
// collection accepts some plain scalars that a block collection reads as
// something else. The root of a document reads "---" and "..." as markers.
func plainSafe(s string) bool {
	if s == "" || strings.TrimSpace(s) != s {
		return false
	}

	if strings.ContainsAny(s[:1], "[]{},#&*!|>'\"%@`") {
		return false
	}

	for _, indicator := range []string{"-", "?", ":"} {
		if s == indicator || strings.HasPrefix(s, indicator+" ") {
			return false
		}
	}

	return !strings.HasPrefix(s, "---") && !strings.HasPrefix(s, "...") &&
		!strings.Contains(s, ": ") && !strings.Contains(s, " #") && !strings.HasSuffix(s, ":")
}
