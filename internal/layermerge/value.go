package layermerge

import (
	"context"
	"slices"

	"go.jacobcolvin.com/niceyaml/internal/yamldecode"
	"go.jacobcolvin.com/niceyaml/paths"
)

// valueKind is the kind of a [Value].
type valueKind int

// [valueKind] constants. A value of the zero kind is a null.
const (
	kindNull valueKind = iota
	kindScalar
	kindSequence
	kindMapping
)

// Value is a value of the document that a merge of layers gives. A
// [Reader] reads one from each layer, with every alias and `<<` merge key
// of the layer resolved. [Value.Merge] puts the value of a higher layer
// over it.
type Value struct {
	// The entries of a mapping by the identity of their keys.
	keys map[string]*mapEntry
	// The last entry of each selector in a mapping. The hidden field of an
	// entry leads to the entry of the same selector before it.
	names   map[string]*mapEntry
	tag     string
	text    string
	items   []*Value
	entries []*mapEntry
	// Layer is the index of the layer the value comes from, among the
	// layers the merge reads. A mapping that several layers hold takes the
	// index of the highest one, and so does a sequence that several layers
	// append to.
	Layer int
	// The index of the value in the sequence that holds it in its own
	// layer. A sequence that several layers append to holds the element at
	// another index.
	index int
	// The index of the highest layer that holds the value and whose errors
	// report positions, when shows is set.
	shown   int
	kind    valueKind
	written bool
	shows   bool
}

// ErrorLayer returns the index of the layer that an error at v binds in.
// That is the highest layer that holds v and whose errors report
// positions, as [Reader.Positions] states. It is [Value.Layer] when no
// such layer holds v. The two differ only for a mapping that several
// layers hold, and for a sequence that several layers append to.
func (v *Value) ErrorLayer() int {
	if v.shows {
		return v.shown
	}

	return v.Layer
}

// Appends names the sequences that [Value.Merge] appends to the sequence
// below them. It holds paths of names and `.*` selectors, and each path
// reads from the value that Merge merges. The zero Appends does not name a
// sequence.
//
// Create instances with [NewAppends].
type Appends struct {
	// The selectors that each path still holds below the value, for each
	// path that matches every key down to that value.
	rest [][]paths.Selector
}

// NewAppends creates a new [Appends] that names the sequence at each of
// rels. Each path reads from the value that [Value.Merge] merges. It holds
// `.name` and `.*` selectors only, and Merge does not match a path that
// holds any other selector.
func NewAppends(rels ...paths.Path) Appends {
	var a Appends

	for _, rel := range rels {
		a.rest = append(a.rest, slices.Collect(rel.Selectors()))
	}

	return a
}

// here reports whether a names the sequence at the value itself.
func (a Appends) here() bool {
	return slices.ContainsFunc(a.rest, func(rest []paths.Selector) bool { return len(rest) == 0 })
}

// under returns the sequences that a names below the entry of the given
// name. A `.name` selector matches the name of the entry, and a `.*`
// selector matches every name.
func (a Appends) under(name string) Appends {
	var below Appends

	for _, rest := range a.rest {
		if len(rest) == 0 {
			continue
		}

		sel := rest[0]
		if sel.Kind == paths.SelectorChildAll || (sel.Kind == paths.SelectorChild && sel.Name == name) {
			below.rest = append(below.rest, rest[1:])
		}
	}

	return below
}

// mapEntry is an entry of a mapping in a [Value].
type mapEntry struct {
	value *Value
	// The entry of the same selector before this one in the mapping, or
	// nil. The keys 0x50 and "0x50" have one name and two identities, so
	// they have one selector until [Value.Separate] respells one of them.
	hidden *mapEntry
	// The text that a `.name` selector matches the key by in the document
	// of a layer, for each layer where it is not name. The map holds it by
	// the index of the layer. After "x: &x 0x10", it is "0x10" for the key
	// "!!str *x", and name is "16".
	layerNames map[int]string
	// The identity of the key, as [Reader.identity] gives it. Two layers
	// hold one key when their keys have one identity.
	id string
	// The text that a `.name` selector matches the key by in the merged
	// document, as [Reader.keyName] gives it for the lowest layer that
	// holds the key. A higher layer does not change it, so the paths of an
	// [Appends] name the same entry in every merge.
	name string
	// The text that a `.name` selector matches the key by after
	// [Value.Separate]. It is name, except for a key that Separate
	// respells.
	selector string
	// The YAML text of the key, with its tag, as the layer of value spells
	// it. A layer that gives the key another name does not change the text.
	// It then remains the text of the layer that last gave the key both a
	// value and this name. An alias takes the text of its scalar, or the
	// text that [Reader.respell] gives a tagged alias.
	key string
	// Whether a written null of a layer keeps the entry out of the merged
	// document. Such a null removes the entry that the layers below hold,
	// and it does not add an entry where they do not hold one. The value
	// field holds that null, so an error about the key binds at it. When
	// the layer is itself a merged document, [Value.Carry] makes that null,
	// which stands for the null in one of the layers of that document.
	removed bool
}

// add puts entry after the entries of v, a mapping that does not hold a
// key of the same identity.
func (v *Value) add(entry *mapEntry) {
	if v.keys == nil {
		v.keys, v.names = map[string]*mapEntry{}, map[string]*mapEntry{}
	}

	v.keys[entry.id] = entry
	v.entries = append(v.entries, entry)
	v.selectBy(entry, entry.name)
}

// selectBy gives entry the given selector and makes it the last entry of
// that selector in v.
func (v *Value) selectBy(entry *mapEntry, selector string) {
	entry.selector = selector
	entry.hidden = v.names[selector]
	v.names[selector] = entry
}

// live returns the entries of the given selector that no layer removed,
// last first.
func (v *Value) live(selector string) []*mapEntry {
	var live []*mapEntry

	for entry := v.names[selector]; entry != nil; entry = entry.hidden {
		if !entry.removed {
			live = append(live, entry)
		}
	}

	return live
}

// Separate respells keys of v that share a name with another key of their
// mapping, so that a path in the merged document selects each of them. In
// a mapping of 0x50 and "0x50", it respells the integer as 80.
//
// Separate writes a key as the text of its identity, as
// [mapEntry.respell] gives it. A string has that text already. Separate
// does not change a key whose value that text does not spell, such as one
// under "!!binary". It also does not change a key when a path already
// selects another entry by that text. For two keys that still share a
// name, a path selects the later one.
//
// Separate serves the value that the last [Value.Merge] returns. It does
// not change the names that the paths of an [Appends] match.
func (v *Value) Separate(ctx context.Context) {
	if v == nil {
		return
	}

	for _, item := range v.items {
		item.Separate(ctx)
	}

	respelled := false

	for _, entry := range v.entries {
		entry.value.Separate(ctx)

		if entry.removed || entry.id == entry.name || len(v.live(entry.name)) < 2 || len(v.live(entry.id)) > 0 {
			continue
		}

		if key, ok := entry.respell(ctx); ok {
			entry.key, entry.selector, respelled = key, entry.id, true
		}
	}

	if !respelled {
		return
	}

	v.names = map[string]*mapEntry{}

	for _, entry := range v.entries {
		v.selectBy(entry, entry.selector)
	}
}

// respell returns the YAML text that writes the identity of e and reads as
// the key of e does. That is the identity itself, or the identity under a
// "!!int" or a "!!float" tag, as in "!!float 1000" for 1000.0. It reports
// false when no such text reads as the key does.
func (e *mapEntry) respell(ctx context.Context) (string, bool) {
	var value any

	err := yamldecode.UnmarshalContext(ctx, []byte(e.key), &value)
	if err != nil {
		return "", false
	}

	for _, tag := range []string{"", "!!int", "!!float"} {
		s := spelling{value: value, tag: tag, text: e.id}
		if s.reads(ctx) {
			return s.String(), true
		}
	}

	return "", false
}

// named returns the entry of v that a `.name` selector selects in the
// merged document, or nil when v does not hold one. That entry is the last
// one of the selector in the merged text. When layers removed every entry
// of the selector, named returns the last of the removed entries.
func (v *Value) named(selector string) *mapEntry {
	last := v.names[selector]

	for entry := last; entry != nil; entry = entry.hidden {
		if !entry.removed {
			return entry
		}
	}

	return last
}

// nameIn returns the text that a `.name` selector matches the key of e by
// in the document of the layer at the given index.
func (e *mapEntry) nameIn(layer int) string {
	if name, ok := e.layerNames[layer]; ok {
		return name
	}

	return e.name
}

// merge puts upper, the entry that a higher layer holds under the key of
// e, over e. A removed upper removes e, and so does a null that removes,
// as [Value.removes] reports. Any other null does not change the value of
// e when e is removed or holds a null that removes. Any other value
// replaces a removed e, or merges over the value of e as [Value.Merge]
// describes. The paths of appends read from the value of e.
func (e *mapEntry) merge(upper *mapEntry, appends Appends) {
	value := upper.value

	switch {
	case upper.removed, value.removes():
		e.value, e.removed = value, true

	case value.kind == kindNull && (e.removed || e.value.removes()):
		// The null keeps the removal, or the null below that removes.

	case e.removed:
		value.strip()

		e.value, e.removed = value, false

	default:
		e.value = e.value.Merge(value, appends)
	}

	// The key takes the spelling of the layer of the value, unless that
	// spelling has another name.
	if e.value.Layer == value.Layer && upper.name == e.name {
		e.key = upper.key
	}

	if name := upper.nameIn(value.Layer); name != e.name {
		if e.layerNames == nil {
			e.layerNames = map[int]string{}
		}

		e.layerNames[value.Layer] = name
	}
}

// removes reports whether v is a null that removes the value that the
// layers below hold under its key. Such a null is written, and v does not
// have a tag. [Reader] leaves out a tag that lies directly on the null and
// keeps it a null, as in "!!null ~", so that null removes too.
//
// A null with a tag keeps the value below it, written or not. Such a null
// comes from one of these sources:
//
//   - A tag without a value, as in "!!str".
//   - A tag that converts a written null, as in "!!int ~".
//   - A tag on an alias of a null, or on the anchor of a null, as in
//     "!!null *x" and "!!null &x ~".
//
// A written null under "!!str" or "!!binary", without an alias between
// them, is not a null here, because Reader reads it by its text.
func (v *Value) removes() bool {
	return v.kind == kindNull && v.written && v.tag == ""
}

// strip marks as removed each entry of v whose null removes, as
// [Value.removes] reports. It does the same in each mapping under a key of
// v. Strip serves a value of a higher layer that the merged document takes
// whole. The layers below do not hold a value for such a null to remove,
// and the null does not add its key either. A sequence keeps each null
// inside it, because an element never merges with an element of a layer
// below.
func (v *Value) strip() {
	for _, entry := range v.entries {
		entry.strip()
	}
}

// strip marks e as removed when its null removes, and otherwise strips its
// value as [Value.strip] describes.
func (e *mapEntry) strip() {
	if e.value.removes() {
		e.removed = true

		return
	}

	e.value.strip()
}

// Merge returns upper merged over v, where upper comes from a higher
// layer. Either value can be nil. A nil value stands for a layer that does
// not hold a value there. The kinds of the two values decide the result:
//
//   - Two mappings merge entry by entry, as [mapEntry.merge] describes,
//     and v then holds the result.
//   - Two sequences that appends names put the elements of upper after the
//     elements of v, and v then holds them all. Each element keeps its own
//     layer.
//   - A null in upper keeps v, but it replaces a v that is a null too.
//   - Any other upper replaces v.
//
// A mapping or a sequence that holds the values of both layers takes the
// layer of upper. It also takes the tag of upper when upper has one.
//
// The paths of appends read from v. Merge matches them against the name of
// each entry on the way down. So they name only the sequence at v itself
// and sequences under the keys of mappings.
//
// For a nil v, the result is upper as its layer wrote it, with each null
// it holds. Over any other v, the null of an entry of upper that removes,
// as [Value.removes] reports, does not reach the merged document. It
// removes the entry that v holds under its key, and it does not add an
// entry where v does not hold one. The result keeps the entry of that null
// as a removed one. A sequence of upper keeps each null inside it.
//
// Merge does not let a null remove v itself. [mapEntry.merge] decides
// removal for the value under a key, and the root of a layer does not have
// a key.
func (v *Value) Merge(upper *Value, appends Appends) *Value {
	switch {
	case v == nil:
		return upper
	case upper == nil:
		return v
	case upper.kind == kindNull:
		if v.kind == kindNull {
			return upper
		}

		return v

	case v.kind == kindSequence && upper.kind == kindSequence && appends.here():
		v.items = append(v.items, upper.items...)

	case v.kind != kindMapping || upper.kind != kindMapping:
		upper.strip()

		return upper
	}

	for _, entry := range upper.entries {
		below := v.keys[entry.id]
		if below == nil {
			entry.strip()
			v.add(entry)

			continue
		}

		below.merge(entry, appends.under(below.name))
	}

	v.Layer = upper.Layer

	if upper.shows {
		v.shown, v.shows = upper.shown, true
	}

	if upper.tag != "" {
		v.tag = upper.tag
	}

	return v
}

// block reports whether v takes lines of its own in the merged document. A
// sequence with an element does, and so does a mapping with an entry that
// no layer removed.
func (v *Value) block() bool {
	return len(v.items) > 0 || slices.ContainsFunc(v.entries, func(e *mapEntry) bool { return !e.removed })
}

// inline returns the text of a value that is not a block, with its tag in
// front. An unwritten null under a tag takes the tag alone, so the merged
// document keeps "a: !!str" as it is and reads "" there. With keyed set,
// the text follows the ":" of a key, and an unwritten null without a tag
// has empty text. A written null in its place removes the value below it
// when the merged document is itself a layer.
func (v *Value) inline(keyed bool) string {
	text := v.text

	switch v.kind {
	case kindMapping:
		text = "{}"
	case kindSequence:
		text = "[]"
	case kindNull, kindScalar:
	}

	switch {
	case v.tag != "" && v.kind == kindNull && !v.written:
		return v.tag
	case v.tag != "":
		return v.tag + " " + text
	case keyed && v.kind == kindNull && !v.written:
		return ""
	}

	return text
}

// Find returns the value that rel, a path relative to v, selects in v, and
// true. When a value on the way does not hold the next selector of rel,
// Find returns that value and false. For a nil v, Find returns nil and
// false. For a key that a layer removed, Find returns the null that
// removed it and true.
func (v *Value) Find(rel paths.Path) (*Value, bool) {
	if v == nil {
		return nil, false
	}

	at := v

	for sel := range rel.Selectors() {
		next := at.child(sel)
		if next == nil {
			return at, false
		}

		at = next
	}

	return at, true
}

// LayerPath returns rel, a path relative to v, as the layer at the given
// index holds it. A sequence that several layers append to holds each
// element at another index than the layer of that element does. So each
// `[n]` selector of rel that selects an element of that layer takes the
// index the element has there. The layer can also name a key otherwise
// than the merged document does, such as 0x50 for the key 80. So each
// `.name` selector of rel that selects such a key takes the name that the
// layer gives it. LayerPath does not change any other selector.
func (v *Value) LayerPath(rel paths.Path, layer int) paths.Path {
	var held paths.Path

	at := v

	for sel := range rel.Selectors() {
		name := at.layerName(sel, layer)

		if at != nil {
			at = at.child(sel)
		}

		sel.Name = name

		if sel.Kind == paths.SelectorIndex && at != nil && at.Layer == layer {
			sel.Index = at.index
		}

		held = held.Append(sel)
	}

	return held
}

// layerName returns the name of sel as the layer at the given index holds
// it. When sel selects an entry of v, that is the name that the layer
// gives the entry, as [mapEntry.nameIn] returns it. For any other sel, and
// for a nil v, it is the name of sel itself.
func (v *Value) layerName(sel paths.Selector, layer int) string {
	if v == nil || sel.Kind != paths.SelectorChild {
		return sel.Name
	}

	if entry := v.named(sel.Name); entry != nil {
		return entry.nameIn(layer)
	}

	return sel.Name
}

// Element returns the first value on rel, a path relative to v, that is an
// element of a sequence that appends names. Every value at or below that
// element comes from the layer of the element. Element returns nil when
// rel does not select or pass such an element, and when v does not hold
// the element.
func (v *Value) Element(rel paths.Path, appends Appends) *Value {
	at := v

	for sel := range rel.Selectors() {
		if at == nil {
			return nil
		}

		named := at.kind == kindSequence && appends.here()

		// The paths of appends match the name of an entry, and sel matches
		// its selector.
		name := sel.Name
		if entry := at.named(name); entry != nil {
			name = entry.name
		}

		at = at.child(sel)

		switch sel.Kind {
		case paths.SelectorIndex:
			if named {
				return at
			}

			appends = Appends{}

		case paths.SelectorChild:
			appends = appends.under(name)

		case paths.SelectorKey:

		case paths.SelectorChildAll, paths.SelectorIndexAll, paths.SelectorRecursive, paths.SelectorRecursiveAll:
			return nil
		}
	}

	return nil
}

// child returns the value that sel selects in v, or nil when v does not
// hold one or sel is a wildcard or a recursive selector. The `~` selector
// of a key selects v itself, because the key of an entry belongs to the
// layer of its value. The name of an entry that a layer removed selects
// the null that removed it.
func (v *Value) child(sel paths.Selector) *Value {
	switch sel.Kind {
	case paths.SelectorKey:
		return v

	case paths.SelectorChild:
		if entry := v.named(sel.Name); entry != nil {
			return entry.value
		}

	case paths.SelectorIndex:
		if v.kind == kindSequence && sel.Index >= 0 && sel.Index < len(v.items) {
			return v.items[sel.Index]
		}

	case paths.SelectorChildAll, paths.SelectorIndexAll, paths.SelectorRecursive, paths.SelectorRecursiveAll:
	}

	return nil
}

// Carry copies onto v what the merged text that a [Reader] read v from
// does not show. It serves a layer that is itself a node of a merged
// document. The layer argument is the index of that layer. Held is the
// value that the layers of the merged document hold at the node. For a nil
// held, Carry does not change v.
//
// [Reader.Positions] holds for a whole layer, but only some layers of the
// merged document might report positions. So Carry sets, for v and for each
// value under the keys of its mappings, whether errors there report
// positions. They do when a layer that reports positions holds the value
// in the merged document. So [Value.ErrorLayer] does not prefer the layer
// at a mapping that only layers with positions off hold there. Carry does
// not change the elements of a sequence, because [Value.Merge] never
// merges an element with a value of another layer.
//
// The merged text also leaves out each key that a layer of the merged
// document removed. Carry adds an entry for each such key where held has
// it, as one that the layer at the given index removes. So a merge of v
// removes the same keys as the layers of the merged document do.
func (v *Value) Carry(held *Value, layer int) {
	if held == nil {
		return
	}

	v.shows = held.shows

	if v.kind != kindMapping || held.kind != kindMapping {
		return
	}

	entries := make([]*mapEntry, 0, len(held.entries))

	// The entries of v are the entries of held that no layer removed, in
	// the same order. The first entry of v that the loop did not place yet
	// is at next.
	next := 0

	for _, entry := range held.entries {
		switch {
		case entry.removed:
			entries = append(entries, &mapEntry{
				id:      entry.id,
				name:    entry.name,
				key:     entry.key,
				value:   &Value{Layer: layer, shown: layer, shows: entry.value.shows},
				removed: true,
			})

		case next < len(v.entries):
			v.entries[next].value.Carry(entry.value, layer)

			entries = append(entries, v.entries[next])
			next++
		}
	}

	entries = append(entries, v.entries[next:]...)
	v.entries, v.keys, v.names = nil, nil, nil

	for _, entry := range entries {
		v.add(entry)
	}
}
