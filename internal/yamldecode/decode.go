package yamldecode

import (
	"bytes"
	"cmp"
	"context"
	"encoding"
	stderrors "errors"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/goccy/go-yaml/ast"
	"go.jacobcolvin.com/niceyaml/internal/yamldecode/errors"
	"go.jacobcolvin.com/niceyaml/internal/yamldecode/format"
	parser "go.jacobcolvin.com/niceyaml/internal/yamlparse"
	"github.com/goccy/go-yaml/token"
	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
)

// Decoder reads and decodes YAML values from an input stream.
type Decoder struct {
	reader               io.Reader
	referenceReaders     []io.Reader
	anchorNodeMap        map[string]ast.Node
	anchorValueMap       map[string]reflect.Value
	customUnmarshalerMap map[reflect.Type]func(context.Context, interface{}, []byte) error
	commentMaps          []CommentMap
	toCommentMap         CommentMap
	opts                 []DecodeOption
	referenceFiles       []string
	referenceDirs        []string
	isRecursiveDir       bool
	isResolvedReference  bool
	validator            StructValidator
	disallowUnknownField bool
	allowedFieldPrefixes []string
	allowDuplicateMapKey bool
	useOrderedMap        bool
	useJSONUnmarshaler   bool
	parsedFile           *ast.File
	streamIndex          int
	decodeDepth          int
	steps                int
	aliasDepth           int
	aliasNodesLeft       int
	bounded              bool
	stopped              error
	origins              []*format.Origins
	resolveAlias         func(*ast.AliasNode) (ast.Node, bool)
	// aliasText bounds the text that the formatter writes for aliases,
	// from AliasBudget.
	aliasText format.Budget
	// aliasEntry is the alias that took aliasDepth from 0 to 1 last.
	aliasEntry *ast.AliasNode
	// resolveMergeAlias, from ResolveMergeAlias, binds each alias that the
	// decoder enters under a merge key.
	resolveMergeAlias func(*ast.AliasNode) (ast.Node, bool)
	collectErrors     bool
	// unknownField, from ReportUnknownField, takes the error of each
	// unknown field, and the decode does not return that error.
	unknownField func(error)
	// anchorUnknown holds the unknown fields that the decoder reported
	// while it read the value that anchorValueMap keeps under the same
	// key, with their paths below the anchor.
	anchorUnknown map[string][]unknownReport
	// anchorAnyMap holds, under ResolveAlias, the value of each anchor that
	// the decoder read into an any value, by the keys of anchorValueMap.
	// anchorValueMap then holds only the values of other places. The
	// decoder does not hand a value from one map to a place of the other,
	// because the two kinds of place name some map keys differently. An any
	// value is one of a type that isAny reports.
	anchorAnyMap map[string]reflect.Value
	// path holds the steps from the node of a decode under CollectErrors
	// to the value that the decoder reads.
	path []Step
	// openNulls counts the aliases that read as null because the decoder
	// was reading their anchor. It also counts each alias under a "!!null"
	// tag that reads as null because its anchor leads to an open anchor.
	openNulls int
	// startValue, from StartValue, gives the value that each value the
	// decoder creates starts from.
	startValue func(reflect.Type, ast.Node) reflect.Value
	// anchorStarts holds, under StartValue, the value that a place of each
	// anchor started from. That place gave the value in anchorValueMap, so
	// it is not an any place under ResolveAlias. The map does not hold an
	// entry when nodeToValue gave that value.
	anchorStarts map[string]placeStart
	// freshAnchor is set for the decodeValue of an anchor whose place
	// does not hold a value of its own, so that the place starts from the
	// start of its type.
	freshAnchor bool
	// allowUnknownField, from AllowUnknownField, reports whether the
	// decoder accepts an unknown field by the node of its key and its name.
	allowUnknownField func(key ast.Node, name string) bool
	// frame is the anchor frame of the context that isOpen read last.
	frame *anchorFrame
	// entered counts, for the name of each anchor, the frames of frame and
	// of the frames that it comes from that entered that anchor.
	entered map[string]int
	// handles holds the handles that the %TAG directives of the document
	// that the decoder reads declare. The text that the decoder hands an
	// unmarshaler does not hold those directives, so it writes each tag of
	// such a handle in its verbatim form.
	handles yamlscan.TagHandles
	// docHandles holds the handles of each document of the stream, in the
	// order of parsedFile.Docs.
	docHandles []yamlscan.TagHandles
	// holders holds the tag right above each anchor that comes after a
	// tag, as in "!!str &k 5". The parser puts such an anchor under the
	// tag, but YAML puts the tag and the anchor on one node. So an alias
	// of the anchor reads the tag too, as it does where the anchor comes
	// first. The decoder binds the anchor to the tag.
	holders map[*ast.AnchorNode]*ast.TagNode
	// ends holds the result of endOf for each node that an alias reads
	// under ResolveAlias.
	ends map[ast.Node]nodeEnd
	// inlineSources holds the node that a struct decodes from, by the
	// mapping that decodeStruct builds for an inline field of the struct
	// while the decoder reads that field.
	inlineSources map[ast.Node]inlineSource
	// inlineUnread holds the keys that the read of an inline field left,
	// by the mapping that decodeStruct builds for the field. Those are the
	// keys that the struct read from the mapping does not declare, and the
	// map is empty when the struct declares every key. A read that does not
	// decode a struct takes every key and does not leave a map, such as the
	// read of a map or of an unmarshaler that parses its text. Each key is
	// one that nodeFill.key returns.
	inlineUnread map[ast.Node]map[any]ast.Node
	// callbackUnmarshalers holds, by the pointer to its type, each function
	// from CallbackUnmarshaler.
	callbackUnmarshalers map[reflect.Type]func(context.Context, interface{}, func(interface{}) error) error
	// callbackError, from CallbackError, returns the error that the
	// callback of an unmarshaler returns for an error of the decoder.
	callbackError func(error) error
	// through counts, for each anchor in holders, the reads of its tag
	// that bind the anchor. Such a read reads the anchor below the tag as
	// its value alone.
	through map[*ast.AnchorNode]int
	// anyTagHandle makes the parse read a tag with a named handle that no %TAG
	// directive of its document declares. The text that the decoder writes
	// from a node for an unmarshaler can hold such a tag.
	anyTagHandle bool
	// tagText, from TagText, returns the text that the decoder writes in
	// place of the text of a tag token in the text of an unmarshaler.
	tagText func(*token.Token) (string, bool)
	// sharedOrigins, from SharedOrigins, returns the Origins that the
	// decoder reads beside its own.
	sharedOrigins func() []*format.Origins
}

// inlineSource describes the mapping that decodeStruct builds for an inline
// field.
type inlineSource struct {
	// node is the node that the struct decodes from.
	node ast.Node
	// parts holds, for each entry of the mapping, the number of the mapping
	// that the entry comes from, as [mapFill] numbers the mappings of the
	// merge keys of node. It is nil when every entry comes from node itself.
	parts []int
}

// placeStart is the value that the place of an anchor started from under
// StartValue.
type placeStart struct {
	// value is the copy of the start that copyStart makes.
	value reflect.Value
	// fresh is set when the place did not hold a value of its own, so that
	// it started from the start of the type of value.
	fresh bool
}

// keeps reports whether the decoder keeps the value of an anchor that it
// read since openNulls held mark. With a resolver from [ResolveAlias], it
// keeps the value only when no alias in the read read as null because its
// anchor was open. Such a null depends on the anchors open around the read,
// so a read from another place can give another value. Without a resolver,
// keeps reports true for every anchor, as go-yaml keeps each value. The
// decoder does not keep a value for an anchor that createDecodedNewValue reads
// as a null, whether the anchor leads to a written null or to its own alias.
func (d *Decoder) keeps(mark int) bool {
	return d.resolveAlias == nil || d.openNulls == mark
}

// anchorKey returns the key under which the decoder holds the anchor n.
// Without a resolver from [ResolveAlias], the key is the name of n. With a
// resolver, it is the identity of the node that the aliases of n read, as
// anchored returns it.
func (d *Decoder) anchorKey(n *ast.AnchorNode) string {
	if d.resolveAlias == nil {
		return n.Name.GetToken().Value
	}
	return fmt.Sprintf("%p", d.anchored(n))
}

// anchored returns the node that each alias of anchor reads. That node is
// the tag right above anchor when holders records one, and the value of
// anchor otherwise.
func (d *Decoder) anchored(anchor *ast.AnchorNode) ast.Node {
	if tag := d.holders[anchor]; tag != nil {
		return tag
	}
	return anchor.Value
}

// heldAnchor returns the anchor right below node when node is a tag that
// comes before an anchor, as holders records it, and nil otherwise.
func (d *Decoder) heldAnchor(node ast.Node) *ast.AnchorNode {
	tag, ok := node.(*ast.TagNode)
	if !ok {
		return nil
	}
	anchor, ok := tag.Value.(*ast.AnchorNode)
	if !ok || d.holders[anchor] != tag {
		return nil
	}
	return anchor
}

// bindingAnchor returns the anchor that a read of node binds, and the node
// that the aliases of the anchor read. Node is an anchor, or a tag that
// comes before an anchor. A read of the tag binds the anchor, so a read
// of the anchor below the tag reads its value alone. bindingAnchor returns
// nil for any other node.
func (d *Decoder) bindingAnchor(node ast.Node) (*ast.AnchorNode, ast.Node) {
	if anchor := d.heldAnchor(node); anchor != nil && d.through[anchor] == 0 {
		return anchor, node
	}
	if anchor, ok := node.(*ast.AnchorNode); ok && d.through[anchor] == 0 {
		return anchor, anchor.Value
	}
	return nil, nil
}

// readThrough calls read with anchor in through. A tag sits right above
// anchor, so the reads in read take anchor as its value alone.
func (d *Decoder) readThrough(anchor *ast.AnchorNode, read func() error) error {
	if d.through == nil {
		d.through = map[*ast.AnchorNode]int{}
	}
	d.through[anchor]++
	defer func() {
		if d.through[anchor]--; d.through[anchor] == 0 {
			delete(d.through, anchor)
		}
	}()
	return read()
}

// noteHolders records in holders the tag above each anchor below node that
// comes after a tag. A node that it walks again records the same tags, so it
// does not keep a record of the nodes that it walked. It makes holders at the
// first such tag.
func (d *Decoder) noteHolders(node ast.Node) {
	ast.Walk(holderNoter{d}, node)
}

// holderNoter is the [ast.Visitor] of noteHolders.
type holderNoter struct{ d *Decoder }

// Visit records the anchor below node when node is a tag that comes
// before an anchor. It stops at a nil node.
func (v holderNoter) Visit(node ast.Node) ast.Visitor {
	if node == nil || reflect.ValueOf(node).IsNil() {
		return nil
	}
	if tag, ok := node.(*ast.TagNode); ok {
		if anchor, ok := tag.Value.(*ast.AnchorNode); ok && anchor != nil {
			if v.d.holders == nil {
				v.d.holders = map[*ast.AnchorNode]*ast.TagNode{}
			}
			v.d.holders[anchor] = tag
		}
	}
	return v
}

// aliasKey returns the key of the anchor that alias reads. Without a
// resolver, that is the name of the alias, the value of its name token. The
// text of the name node also holds a comment that follows the name. With a
// resolver, it is the key of the node that the resolver binds the alias to,
// and aliasKey registers that node. A decode of a node below the document
// thus does not need an earlier pass over the anchors outside the node.
func (d *Decoder) aliasKey(alias *ast.AliasNode) string {
	if d.resolveAlias == nil {
		return alias.Value.GetToken().Value
	}
	node, ok := d.resolveAlias(alias)
	if !ok || node == nil {
		return "\x00unbound"
	}
	key := fmt.Sprintf("%p", node)
	if _, exists := d.anchorNodeMap[key]; !exists {
		d.noteHolders(node)
		d.anchorNodeMap[key] = node
	}
	return key
}

// mergeAliasKey returns the key of the anchor that alias reads under a
// merge key. With a resolver from [ResolveMergeAlias] that binds alias, it
// is the key of the node that the resolver binds the alias to, and
// mergeAliasKey registers that node as aliasKey does. Otherwise it is the
// key that aliasKey returns.
func (d *Decoder) mergeAliasKey(alias *ast.AliasNode) string {
	if d.resolveAlias == nil || d.resolveMergeAlias == nil {
		return d.aliasKey(alias)
	}
	node, ok := d.resolveMergeAlias(alias)
	if !ok || node == nil {
		return d.aliasKey(alias)
	}
	key := fmt.Sprintf("%p", node)
	if _, exists := d.anchorNodeMap[key]; !exists {
		d.noteHolders(node)
		d.anchorNodeMap[key] = node
	}
	return key
}

// enterMerge returns ctx for the reads of the entries that node, the value
// of a merge key or an element of a sequence under a merge key, brings in.
// For an alias, the decoder reads those entries inside the anchor of the
// alias. It also reads them inside the anchor of each alias that the anchor
// holds in turn. A merge of an alias inside the anchor that it reads closes
// a loop, so it fails with a MergeLoopError. The decoder keys each alias here
// through mergeAliasKey, so an alias that the resolver from [ResolveAlias]
// binds to a null still closes the loop.
//
// The entries that a merge of an alias brings in repeat the text of its
// anchor. So the returned ctx marks their reads as reads through an alias,
// which charge the text budget of [AliasBudget]. The mark keeps the outermost
// alias of that text. That is the alias of the first merge outside the content
// of every alias that the decoder follows.
func (d *Decoder) enterMerge(ctx context.Context, node ast.Node) (context.Context, error) {
	for {
		alias, ok := nodeContent(node).(*ast.AliasNode)
		if !ok {
			return ctx, nil
		}
		key := d.mergeAliasKey(alias)
		if d.isOpen(ctx, key) {
			return ctx, &MergeLoopError{Alias: alias}
		}
		ctx = withAnchor(ctx, key)
		if frame := getAnchorFrame(ctx); frame.merged == nil && d.aliasDepth == 0 {
			frame.merged = alias
		}
		node = d.anchorNodeMap[key]
	}
}

// readsAliasTarget reports whether decodeValue reads an alias that src
// holds, under its tags, inside the anchor of that alias. An interface
// reads the alias through nodeToValue, which reads an alias inside its
// anchor as null, and an [ast.Node] interface holds the node itself. A
// pointer to the type of src, or to the [ast.Node] interface, points to
// the node itself too. A value of the type of src takes a copy of src. A
// type that decodes itself, as decodesItself reports it, or a pointer to
// one, hands that type the text of the alias, as createDecodedNewValue
// does. So a [time.Time] reads the alias as a struct does, and a
// [time.Duration] as an integer does, unless a custom unmarshaler reads it.
func (d *Decoder) readsAliasTarget(dst reflect.Value, src ast.Node) bool {
	if dst.Kind() == reflect.Interface {
		return false
	}
	if d.decodesItself(baseType(dst.Type())) {
		return false
	}
	if baseType(dst.Type()) == astNodeType {
		return false
	}
	if CopiesNode(dst.Type(), src) {
		return false
	}
	_, pointed := d.pointedNode(dst.Type(), src)
	return !pointed
}

// noteMergeKeyAnchor records the anchor of key, a merge key, as in
// "&x <<: {a: 1}". The anchor names the key, so each alias of it reads the
// text "<<". A merge reads the value of its key and never decodes the key,
// so the decode of an anchor does not record this one. The merges of
// nodeToValue call noteMergeKeyAnchor before they read the value. Every
// decode reads its node with nodeToValue before it decodes the node into a
// typed target, so the merges of a typed target find the anchor recorded.
func (d *Decoder) noteMergeKeyAnchor(key ast.Node) {
	for {
		switch n := key.(type) {
		case *ast.MappingKeyNode:
			key = n.Value
		case *ast.TagNode:
			key = n.Value
		case *ast.AnchorNode:
			// The anchor takes the place of each earlier anchor of the
			// same name, along with the value that the decoder kept for it.
			name := d.anchorKey(n)
			d.anchorNodeMap[name] = d.anchored(n)
			d.forget(name)
			key = n.Value
		default:
			return
		}
	}
}

// nodeContent returns node without the anchors and the tags around it.
func nodeContent(node ast.Node) ast.Node {
	for {
		switch n := node.(type) {
		case *ast.TagNode:
			node = n.Value
		case *ast.AnchorNode:
			node = n.Value
		default:
			return node
		}
	}
}

// mapEntries returns an iterator over the entries that a read of node visits,
// in order, as getMapNode returns them. Under a merge key, a sequence brings
// in the entries of each of its elements, and the decoder reads the entries of
// an element inside the anchor of that element alone. An alias under a merge
// key that reads a sequence brings in the elements of that sequence the same
// way. So a merge of an alias inside the anchor that it reads closes the loop
// in enterMerge, in a sequence too. The decoder reads the entries of any other
// node with ctx.
func (d *Decoder) mapEntries(ctx context.Context, node ast.Node, isMerge bool) (*entryIter, error) {
	if isMerge {
		d.stepIn()
		defer d.stepOut()
		if d.isExceededMaxDepth() {
			return nil, ErrExceededMaxDepth
		}
		switch n := node.(type) {
		case *ast.TagNode:
			if textOverWrittenNull(n) {
				return nil, errors.ErrUnexpectedNodeType(ast.StringType, ast.MappingType, n.Value.GetToken())
			}
			return d.mapEntries(ctx, n.Value, isMerge)
		case *ast.AnchorNode:
			d.anchorNodeMap[d.anchorKey(n)] = d.anchored(n)
			return d.mapEntries(ctx, n.Value, isMerge)
		case *ast.AliasNode:
			// The caller opened the anchor of the alias, and the anchor of
			// each alias that the anchor holds in turn. A sequence that the
			// alias reads brings in its elements as a sequence under the
			// merge key does.
			anchor := d.anchorNodeMap[d.aliasKey(n)]
			if anchor == nil {
				return nil, &MissingAnchorError{Alias: n}
			}
			switch content := nodeContent(anchor).(type) {
			case *ast.AliasNode:
				return d.mapEntries(ctx, content, isMerge)
			case *ast.SequenceNode:
				return d.mapEntries(ctx, anchor, isMerge)
			}
		case *ast.SequenceNode:
			it := &entryIter{parts: make([]entryPart, len(n.Values))}
			for i, value := range n.Values {
				valueCtx, err := d.enterMerge(ctx, value)
				if err != nil {
					return nil, d.located(err, Step{Index: i, IsIndex: true, Node: value})
				}
				it.parts[i].ctx = valueCtx
			}
			for i, value := range n.Values {
				mapNode, err := d.getMapNode(value, false)
				if err != nil {
					return nil, d.located(err, Step{Index: i, IsIndex: true, Node: value})
				}
				it.parts[i].node = mapNode
			}
			return it, nil
		}
	}
	mapNode, err := d.getMapNode(node, isMerge)
	if err != nil {
		return nil, err
	}
	return &entryIter{parts: []entryPart{{ctx: ctx, node: mapNode}}}, nil
}

type ctxEntryKey struct{}

// withEntryContexts returns ctx with ctxs, the context for the read of each
// value node of a mapping that decodeStruct builds for an inline field.
func withEntryContexts(ctx context.Context, ctxs map[ast.Node]context.Context) context.Context {
	return context.WithValue(ctx, ctxEntryKey{}, ctxs)
}

// entryContext returns the context for the read of node, the value of an
// entry: the one that withEntryContexts holds for node, or ctx.
func entryContext(ctx context.Context, node ast.Node) context.Context {
	ctxs, _ := ctx.Value(ctxEntryKey{}).(map[ast.Node]context.Context)
	if c, ok := ctxs[node]; ok {
		return c
	}
	return ctx
}

// entryPart is a mapping whose entries a read visits, with the context for the
// reads of those entries.
type entryPart struct {
	ctx  context.Context
	node ast.MapNode
}

// entryIter iterates over the entries of its parts in order. Its ctx is the
// context for the reads of the current entry.
type entryIter struct {
	*ast.MapNodeIter
	ctx   context.Context
	parts []entryPart
}

// Next advances the iterator to the next entry and reports whether there
// is one.
func (it *entryIter) Next() bool {
	for it.MapNodeIter == nil || !it.MapNodeIter.Next() {
		if len(it.parts) == 0 {
			return false
		}
		it.ctx, it.MapNodeIter = it.parts[0].ctx, it.parts[0].node.MapRange()
		it.parts = it.parts[1:]
	}
	return true
}

// mergeParts returns the mappings that value, the value of a merge key, brings
// in, in order. Each part holds the context for the reads of its entries, as
// mapEntries gives it. YAML's merge spec reads a key of the mapping that holds
// the merge key over a key that the merge brings in. It reads a key of an
// earlier mapping of the merge over one of a later mapping. So the callers
// take a key from each mapping only where neither the mapping that holds the
// merge key nor an earlier merged mapping sets that key.
func (d *Decoder) mergeParts(ctx context.Context, value ast.Node) ([]entryPart, error) {
	var it *entryIter
	err := d.at(Step{Merge: true, Node: value}, func() error {
		ctx, err := d.enterMerge(ctx, value)
		if err != nil {
			return err
		}
		it, err = d.mapEntries(ctx, value, true)
		return err
	})
	if err != nil {
		return nil, err
	}
	return it.parts, nil
}

// mergeToMapValue sets in m each key that value, the value of a merge key,
// brings in, as mergeParts describes. It numbers each mapping of the merge
// in fill, and it sets the entries of that mapping under its number.
func (d *Decoder) mergeToMapValue(ctx context.Context, value ast.Node, m map[string]interface{}, fill *mapFill[string]) error {
	parts, err := d.mergeParts(ctx, value)
	if err != nil {
		return err
	}
	for _, part := range parts {
		num := fill.newPart()
		iter := part.node.MapRange()
		for iter.Next() {
			if err := d.setToMapValue(part.ctx, iter.KeyValue(), m, fill, num); err != nil {
				return err
			}
		}
	}
	return nil
}

// mapFill tracks which mapping set each key of a map that one mapping fills.
// So the decoder writes the entries of every merged mapping straight into the
// map. The decoder numbers the mappings of the merge keys in the order that it
// starts to read them, and the mapping itself takes 0. While the decoder reads
// one mapping, other mappings can have set keys of the map already. It reached
// each one with a higher number through the merge keys of the mapping that it
// reads. Each one with a lower number wins over that mapping, as mergeParts
// describes. K is the type of the keys of the map.
//
// The mapping that decodeStruct builds for an inline field holds the entries
// of merged mappings beside those of the mapping itself, in the order of the
// document. The decoder reads each entry of it under the number that
// inlineSource.parts gives. So two of its keys can read as one key of the map,
// such as 1 and "1" in a map of string keys. They then replace each other as
// they do where the map reads the merge keys itself.
type mapFill[K comparable] struct {
	// from holds, for each key that a merged mapping set, the number of
	// the mapping that set it last.
	from map[K]int
	// parts holds the number of the last merged mapping.
	parts int
	// own holds the keys of the entries of each mapping, as setToMapValue
	// checks them.
	own map[ownKey[string]]struct{}
}

// newPart numbers the next merged mapping.
func (f *mapFill[K]) newPart() int {
	f.parts++
	return f.parts
}

// takes reports whether the entry with key of the mapping that num
// numbers sets the key in the map, and records the mapping that sets it.
// The held argument reports whether the map holds key. A key in the map
// that from does not hold comes from the mapping itself.
func (f *mapFill[K]) takes(key K, num int, held bool) bool {
	if num == 0 {
		// The key comes from the mapping itself from here on.
		delete(f.from, key)
		return true
	}
	if from, ok := f.from[key]; ok {
		if from < num {
			return false
		}
	} else if held {
		return false
	}
	if f.from == nil {
		f.from = map[K]int{}
	}
	f.from[key] = num
	return true
}

// takesValue reports whether the entry with key of the mapping that num
// numbers sets the key in m, a typed map, as [mapFill.takes] does.
func takesValue(fill *mapFill[any], m, key reflect.Value, num int) bool {
	if num == 0 && len(fill.from) == 0 {
		return true
	}
	return fill.takes(key.Interface(), num, m.MapIndex(key).IsValid())
}

// mergeToOrderedMapValue appends to m each item that value, the value of a
// merge key, brings in, as mergeParts describes. It numbers each mapping
// of the merge in merged, and it sets the entries of that mapping under
// its number.
func (d *Decoder) mergeToOrderedMapValue(ctx context.Context, value ast.Node, m *MapSlice, merged *mergedItems) error {
	parts, err := d.mergeParts(ctx, value)
	if err != nil {
		return err
	}
	for _, part := range parts {
		num := merged.newPart(*m)
		iter := part.node.MapRange()
		for iter.Next() {
			if err := d.setToOrderedMapValue(part.ctx, iter.KeyValue(), m, merged, num); err != nil {
				return err
			}
		}
	}
	return nil
}

// mergedItems tracks the keys of a MapSlice that the entries of one
// mapping fill, so that each item costs constant time. It numbers the
// merged mappings as [mapFill] does.
type mergedItems struct {
	// keys holds, after the first merged mapping, each comparable key of
	// the MapSlice.
	keys map[interface{}]mergedKey
	// parts holds the number of the last merged mapping.
	parts int
	// own holds the keys of the entries of each mapping, as
	// setToOrderedMapValue checks them.
	own map[ownKey[string]]struct{}
}

// mergedKey is a key of the MapSlice that [mergedItems] tracks.
type mergedKey struct {
	// at holds the indexes of the items with the key in the MapSlice, in
	// order, when a merged mapping set the key and no item of the mapping
	// itself replaced it. A merged mapping that repeats a key gives more
	// than one index. It is nil for a key of the mapping itself.
	at []int
	// from holds the number of the mapping that set the key last.
	from int
}

// newPart numbers the next merged mapping. The first call records the
// keys of m, the items that the mapping itself set so far.
func (r *mergedItems) newPart(m MapSlice) int {
	if r.keys == nil {
		r.keys = make(map[interface{}]mergedKey, len(m))
		for _, item := range m {
			if isComparable(item.Key) {
				r.keys[item.Key] = mergedKey{}
			}
		}
	}
	r.parts++
	return r.parts
}

// set sets item, an entry of the mapping that num numbers, in m. When a
// mapping with a higher number set items of m with the same key, item takes
// the place of the first one, and m drops the others. A key that the same
// mapping set gets another item, and a key that a mapping with a lower number
// set keeps its item.
func (r *mergedItems) set(m *MapSlice, item MapItem, num int) {
	if r.keys == nil || !isComparable(item.Key) {
		*m = append(*m, item)
		return
	}
	k, ok := r.keys[item.Key]
	switch {
	case !ok || k.from == num:
		if num > 0 {
			k.at = append(k.at, len(*m))
		}
		k.from = num
		r.keys[item.Key] = k
		*m = append(*m, item)
	case k.from > num:
		r.replace(m, item, k.at, num)
	}
}

// replace sets item, an entry of the mapping that num numbers, in place of the
// first item of m at the indexes at. A merged mapping set the items at those
// indexes, and replace drops the items at each later index.
func (r *mergedItems) replace(m *MapSlice, item MapItem, at []int, num int) {
	(*m)[at[0]] = item
	k := mergedKey{from: num}
	if num > 0 {
		k.at = at[:1]
	}
	r.keys[item.Key] = k
	if len(at) == 1 {
		return
	}
	// The merged mapping repeated the key. The later items leave m, and
	// the items after them take new indexes.
	drop := make(map[int]bool, len(at)-1)
	for _, i := range at[1:] {
		drop[i] = true
	}
	kept := (*m)[:0]
	for i, v := range *m {
		if !drop[i] {
			kept = append(kept, v)
		}
	}
	*m = kept
	for _, k := range r.keys {
		for j, i := range k.at {
			shift := 0
			for _, x := range at[1:] {
				if x < i {
					shift++
				}
			}
			k.at[j] = i - shift
		}
	}
}

// ownKey is a key that an entry of a mapping of a merge gave, with the
// number of the mapping, as [mapFill] numbers them. A key that two entries
// of one mapping give is a duplicate key. A key that a mapping and a
// mapping that it merges both give is not, and neither is a key that two
// mappings of one merge give. K is the type of the keys.
type ownKey[K comparable] struct {
	num int
	key K
}

// validateOwnKey records key, the key of an entry of the mapping that num
// numbers, in own, which holds the keys of the earlier entries of each
// mapping of a merge. A key that own holds for num is a duplicate key, at
// the node of keyNode. A decoder that allows duplicate keys does not record a
// key.
func (d *Decoder) validateOwnKey(own *map[ownKey[string]]struct{}, num int, key string, keyNode ast.MapKeyNode) error {
	if d.allowDuplicateMapKey {
		return nil
	}
	k := ownKey[string]{num: num, key: key}
	if _, exists := (*own)[k]; exists {
		return errors.ErrDuplicateKey(fmt.Sprintf(`duplicate key "%s"`, key), keyNodeOf(keyNode).GetToken())
	}
	if *own == nil {
		*own = map[ownKey[string]]struct{}{}
	}
	(*own)[k] = struct{}{}
	return nil
}

// keyNodeOf returns the node that the decoder decodes for key: the node of
// an explicit key after its "?", and key itself otherwise.
func keyNodeOf(key ast.Node) ast.Node {
	if explicit, ok := key.(*ast.MappingKeyNode); ok && explicit.Value != nil {
		return explicit.Value
	}
	return key
}

// ValueToken returns the token by which an error of the decoder names node,
// the value that the decoder refuses. For a block mapping whose first key
// is explicit, it is the "?" of that key. The token of such a mapping is
// the ":" after the key or, in "? a", which lacks a ":", a token of the
// key. An error at that token of the key can name the mapping or the key.
// Each error of the decoder for a key names the node after the "?", as
// keyNodeOf returns it. So the "?" in an error of the decoder names the
// mapping alone. For any other node, it is the token of the node. A
// mapping that the decoder builds for an inline field does not have a
// token, and ValueToken returns nil for it. The decoder finds a token for
// such a mapping with [Decoder.valueToken].
func ValueToken(node ast.Node) *token.Token {
	tk := node.GetToken()
	m, ok := node.(*ast.MappingNode)
	if !ok || tk == nil || m.IsFlowStyle || len(m.Values) == 0 {
		return tk
	}
	if explicit, ok := m.Values[0].Key.(*ast.MappingKeyNode); ok {
		return explicit.Start
	}
	return tk
}

// valueToken returns the token by which an error of d names node, the value
// that d refuses. For the mapping that decodeStruct builds for an inline
// field, it is the token of the mapping of the struct that holds the field.
// For any other node, it is the token that ValueToken returns.
func (d *Decoder) valueToken(node ast.Node) *token.Token {
	return ValueToken(d.written(node))
}

// written returns the node of the document that holds the entries of node.
// For the mapping that decodeStruct builds for an inline field, it is the
// node that the struct decodes from. For any other node, it is node.
func (d *Decoder) written(node ast.Node) ast.Node {
	if src, ok := d.inlineSources[node]; ok {
		return src.node
	}
	return node
}

// partOf returns the number of the mapping that the entry at index i of node
// comes from, as [mapFill] numbers it. For an entry of the mapping that
// decodeStruct builds for an inline field, it is the one that
// inlineSource.parts holds. For an entry of any other node, it is num, the
// number of node.
func (d *Decoder) partOf(node ast.Node, i, num int) int {
	if src, ok := d.inlineSources[node]; ok && i < len(src.parts) {
		return src.parts[i]
	}
	return num
}

// taggedToken returns the token by which an error names the value of tag.
// It is the token of the value, or the token of tag where ValueToken
// returns the "?" of a key. The token of tag names the value and never the
// key.
func taggedToken(tag *ast.TagNode) *token.Token {
	tk := tag.Value.GetToken()
	if ValueToken(tag.Value) != tk {
		return tag.GetToken()
	}
	return tk
}

// decodeKeyByUnmarshaler decodes key into k, a map key of a type that
// decodes itself. The unmarshaler reads the key as decodeValue hands it a
// value, through unmarshaledKey. A key that follows an alias reads its
// anchor again, as an alias value does. So each node of that read counts
// against [AliasBudget], and so does the text that the decoder writes.
func (d *Decoder) decodeKeyByUnmarshaler(ctx context.Context, k reflect.Value, key ast.Node) error {
	ctx, key, alias, held := d.unmarshaledKey(ctx, key)
	if alias != nil {
		if d.aliasDepth == 0 {
			d.aliasEntry = alias
		}
		d.aliasDepth++
		defer func() { d.aliasDepth-- }()
	}
	if err := d.tick(ctx); err != nil {
		return err
	}
	if held != nil {
		// The tag binds the anchor below it, so a read of the tag reads
		// that anchor as its value alone.
		return d.readThrough(held, func() error {
			return d.decodeByUnmarshaler(ctx, k, key)
		})
	}
	return d.decodeByUnmarshaler(ctx, k, key)
}

// unmarshaledKey returns the node that the unmarshaler of a map key reads
// for key, and the ctx of that read. It also returns the first alias that
// it followed to that node, or nil, and the anchor that a tag of that node
// binds, or nil.
//
// The unmarshaler reads a key as decodeValue hands it a value, past each
// anchor and through each alias. It reads a tag with the node under it.
// An anchor of the key binds each later alias of its name, as the anchor
// of a value does. So does an anchor after a tag, which binds the tag. An
// alias inside the anchor that it names, or an alias without an anchor,
// reaches the unmarshaler as it is. So does an alias that a resolver from
// ResolveAlias binds to a null of its own token, as it binds an alias
// inside its anchor.
func (d *Decoder) unmarshaledKey(ctx context.Context, key ast.Node) (context.Context, ast.Node, *ast.AliasNode, *ast.AnchorNode) {
	var first *ast.AliasNode
	for {
		if anchor, bound := d.bindingAnchor(key); anchor != nil {
			if anchor.Value == nil {
				return ctx, key, first, nil
			}
			name := d.anchorKey(anchor)
			// A later alias reads the node of this anchor, and not a value
			// that the decoder kept for an earlier anchor of the name.
			d.anchorNodeMap[name] = bound
			d.forget(name)
			ctx = withAnchor(ctx, name)
			if bound == key {
				return ctx, key, first, anchor
			}
			key = anchor.Value
			continue
		}
		alias, ok := key.(*ast.AliasNode)
		if !ok {
			return ctx, key, first, nil
		}
		name := d.aliasKey(alias)
		anchor := d.anchorNodeMap[name]
		if anchor == nil || d.isOpen(ctx, name) || anchor.GetToken() == alias.Start {
			return ctx, key, first, nil
		}
		if first == nil {
			first = alias
		}
		ctx = withAnchor(ctx, name)
		key = anchor
	}
}

// isComparable reports whether key can be a key of a Go map.
func isComparable(key interface{}) bool {
	return key == nil || reflect.TypeOf(key).Comparable()
}

// MissingAnchorError is the error of an alias under a merge key when the
// decoder does not hold the anchor of the alias. Its message is go-yaml's.
type MissingAnchorError struct {
	Alias *ast.AliasNode
}

func (e *MissingAnchorError) Error() string {
	return fmt.Sprintf("cannot find anchor by alias name %s", e.Alias.Value.GetToken().Value)
}

// MergeLoopError is the error of an alias under a merge key that the
// decoder reads inside the anchor that the alias names, alone or in a
// sequence. Such a merge brings in the entries of a mapping that the
// decoder has not finished reading.
type MergeLoopError struct {
	Alias *ast.AliasNode
}

func (e *MergeLoopError) Error() string {
	return fmt.Sprintf("merge key loops back to anchor %s", e.Alias.Value.GetToken().Value)
}

// ErrAliasBudget is the error of a decode that read more through aliases
// than [AliasBudget] allows.
var ErrAliasBudget = errors.New("aliases repeat more of the document than the alias budget allows")

// AliasBudgetError is the error of a decode whose text for aliases passes the
// text bound or the depth bound of [AliasBudget]. It matches [ErrAliasBudget].
type AliasBudgetError struct {
	// Alias is the outermost alias whose text the decoder was writing when the
	// text passed the bound. The text can also be that of a value that the
	// decoder reads through an alias, or that a merge of an alias brings in.
	// Alias is then the alias that the decoder followed to that value.
	Alias *ast.AliasNode
	// Depth reports that the text passed the depth bound and not the text
	// bound.
	Depth bool
}

// Error returns the message of e.
func (e *AliasBudgetError) Error() string {
	if e.Depth {
		return "aliases nest the text deeper than the alias budget allows"
	}
	return ErrAliasBudget.Error()
}

// Is reports whether target is [ErrAliasBudget].
func (e *AliasBudgetError) Is(target error) bool {
	return target == ErrAliasBudget
}

// tick counts one node that the decoder reads. It returns the error of ctx
// after ctx ends. It returns [ErrAliasBudget] after the decoder reads more
// nodes through aliases than its budget allows. After the text of aliases
// passes a bound of the budget, it returns the [*AliasBudgetError] of that
// bound.
//
// The decoder continues after the error of an element or a field. So every
// later tick returns the error of tick again, and the decode returns that
// error alone.
func (d *Decoder) tick(ctx context.Context) error {
	if d.stopped != nil {
		return d.stopped
	}
	d.steps++
	if d.steps&0xff == 0 {
		d.stopped = ctx.Err()
	}
	if d.bounded && d.aliasDepth > 0 {
		d.aliasNodesLeft--
	}
	if d.bounded && d.aliasNodesLeft < 0 {
		d.stopped = ErrAliasBudget
	}
	return d.stopped
}

// finish returns err, the error of a decode, with the errors of an
// [Errors] in the order of the document. A decode that tick stopped
// returns the error of tick alone.
func (d *Decoder) finish(err error) error {
	if d.stopped != nil {
		err, d.stopped = d.stopped, nil
		return err
	}
	err = d.located(err)
	if list, ok := err.(Errors); ok {
		sort.SliceStable(list, func(i, j int) bool { return offsetOf(list[i]) < offsetOf(list[j]) })
	}
	return err
}

// Step is one step on the way from the node of a decode to a value below it.
// It leads to the entry of a key, the element at an index, the key of an
// entry, or the value of a `<<` merge key.
type Step struct {
	// The name of the key, for an entry or a key.
	Key string
	// The index of the element, when IsIndex is set.
	Index   int
	IsIndex bool
	// Whether the step names the key of the entry and not its value.
	IsKey bool
	// Whether the key does not have a name, because it is a collection. Key
	// is then empty.
	Unnamed bool
	// Whether the step leads from a mapping to the value of a `<<` merge
	// key. No other field except Node is then set. An inline alias field
	// adds the step for the first merge key that names a single alias, and
	// it reads the entries of that value also when the mapping overrides
	// them. The step also marks the value of a merge that the decoder
	// rejects. An index step after it then names a rejected element of a
	// merged sequence.
	Merge bool
	// The node of the value or the key that the step leads to. Several
	// entries can have the same name or no name, and the node tells which
	// one the decoder read. It is nil for an element past the end of an
	// array.
	Node ast.Node
}

// PathError is an error of a decode under [CollectErrors] with the path of the
// value that it is about. The path names the way the decode read the value,
// through each alias and each `<<` merge key. So a value that several aliases
// read gives one error for each of them, each with its own path. An inline
// alias field adds a step with Merge set, and another inline field does not
// add a step. An entry that a merge brings in has the path of an entry of the
// mapping that holds the merge key. The value of a merge that the decoder
// rejects has a step with Merge set.
type PathError struct {
	Err  error
	Path []Step
}

func (e *PathError) Error() string { return e.Err.Error() }

func (e *PathError) Unwrap() error { return e.Err }

// located returns err with the path of the value that the decoder is in,
// and then steps. An error that holds a path already keeps it. Without
// [CollectErrors], located returns err unchanged.
func (d *Decoder) located(err error, steps ...Step) error {
	if !d.collectErrors || err == nil {
		return err
	}
	switch err := err.(type) {
	case *PathError:
		return err
	case Errors:
		for i := range err {
			err[i] = d.located(err[i], steps...)
		}
		return err
	}
	path := make([]Step, 0, len(d.path)+len(steps))
	return &PathError{Err: err, Path: append(append(path, d.path...), steps...)}
}

// keyStep returns the [Step] of the value of the entry with the key key. The
// step names the key by the text of the key past each anchor and each tag on
// it. A literal or folded block scalar key takes its content as its name, and
// not its header. An alias key takes the name of the node of its anchor. A key
// that is a collection does not have a name. Neither does an alias that reads
// its anchor from inside it, because that anchor holds a collection. A
// resolver from ResolveAlias can bind such an alias to a null of its own
// token, so the step does not take the text of that token as the name.
func (d *Decoder) keyStep(ctx context.Context, key ast.Node) Step {
	if alias, ok := key.(*ast.AliasNode); ok {
		if text := d.aliasKey(alias); !d.isOpen(ctx, text) {
			if node := d.anchorNodeMap[text]; node != nil && node.GetToken() != alias.Start {
				key = node
			}
		}
	}
	for {
		if n, ok := key.(*ast.AnchorNode); ok && n.Value != nil {
			key = n.Value
			continue
		}
		if n, ok := key.(*ast.TagNode); ok && n.Value != nil {
			key = n.Value
			continue
		}
		break
	}
	switch key := key.(type) {
	case *ast.MappingNode, *ast.MappingValueNode, *ast.SequenceNode, *ast.AliasNode:
		return Step{Unnamed: true}
	case *ast.LiteralNode:
		return Step{Key: key.Value.Value}
	}
	if tk := key.GetToken(); tk != nil {
		return Step{Key: tk.Value}
	}
	return Step{}
}

// below is createDecodedNewValue for a value at step below the value that
// the decoder is in.
func (d *Decoder) below(
	ctx context.Context, step Step, typ reflect.Type, defaultVal reflect.Value, node ast.Node,
) (reflect.Value, error) {
	step.Node = node
	var v reflect.Value
	err := d.at(step, func() (err error) {
		v, err = d.createDecodedNewValue(ctx, typ, defaultVal, node)
		return err
	})
	if err != nil {
		// The value of a read that fails holds only a part of its node.
		return reflect.Value{}, err
	}
	return v, nil
}

// at runs read with step on the path of the decoder, and returns the error
// of read with that path, as located adds it.
func (d *Decoder) at(step Step, read func() error) error {
	// The defer takes the step off the path when read panics too, because
	// an unmarshaler can recover a panic of its callback.
	depth := len(d.path)
	defer func() { d.path = d.path[:depth] }()
	d.path = append(d.path, step)
	return d.located(read())
}

// valueAt is nodeToValue for a value at step below the value that the
// decoder is in.
func (d *Decoder) valueAt(ctx context.Context, step Step, node ast.Node) (any, error) {
	step.Node = node
	var v any
	err := d.at(step, func() (err error) {
		v, err = d.nodeToValue(ctx, node)
		return err
	})
	return v, err
}

// captureUnknown runs read and returns the errors of the unknown fields
// that read reports through unknownField. When forward is set, it also
// hands each one on as it comes. Otherwise it holds them, and the caller
// decides whether to hand them on.
func (d *Decoder) captureUnknown(forward bool, read func() error) ([]error, error) {
	if d.unknownField == nil {
		return nil, read()
	}
	outer := d.unknownField
	defer func() { d.unknownField = outer }()
	var reports []error
	d.unknownField = func(err error) {
		reports = append(reports, err)
		if forward {
			outer(err)
		}
	}
	err := read()
	return reports, err
}

// reportUnknown hands each error of reports to unknownField.
func (d *Decoder) reportUnknown(reports []error) {
	for _, err := range reports {
		d.unknownField(err)
	}
}

// unknownReport is an unknown field that the decoder reported while it
// read the value of an anchor, with its path below the anchor.
type unknownReport struct {
	err  error
	path []Step
}

// keepUnknown records reports, the unknown fields that the decoder
// reported while it read the anchor with the key key at depth steps on
// the path. An alias that takes the value of the anchor in place of a read
// of its own reports them again, below its own path.
func (d *Decoder) keepUnknown(key string, depth int, reports []error) {
	if len(reports) == 0 {
		delete(d.anchorUnknown, key)
		return
	}
	if d.anchorUnknown == nil {
		d.anchorUnknown = map[string][]unknownReport{}
	}
	kept := make([]unknownReport, 0, len(reports))
	for _, err := range reports {
		r := unknownReport{err: err}
		if located, ok := err.(*PathError); ok && len(located.Path) >= depth {
			r.err, r.path = located.Err, slices.Clone(located.Path[depth:])
		}
		kept = append(kept, r)
	}
	d.anchorUnknown[key] = kept
}

// replayUnknown reports the unknown fields that keepUnknown recorded for
// the anchor with the key key, below the path of the alias that takes its
// value.
func (d *Decoder) replayUnknown(key string) {
	if d.unknownField == nil {
		return
	}
	for _, r := range d.anchorUnknown[key] {
		d.unknownField(d.located(r.err, r.path...))
	}
}

// Errors holds every error that a decode under [CollectErrors] found, in the
// order of the document. The errors without a place in the document come
// first.
type Errors []error

// Error returns the message of each error, one per line, as the join of
// the errors package of the standard library writes them.
func (e Errors) Error() string {
	msgs := make([]string, len(e))
	for i, err := range e {
		msgs[i] = err.Error()
	}
	return strings.Join(msgs, "\n")
}

func (e Errors) Unwrap() []error { return e }

// note adds err to found, with each error of an [Errors] on its own.
// Without [CollectErrors], found keeps the first error alone, as go-yaml
// does.
func (d *Decoder) note(found *[]error, err error) {
	if !d.collectErrors && len(*found) != 0 {
		return
	}
	if list, ok := err.(Errors); ok {
		*found = append(*found, list...)
		return
	}
	*found = append(*found, err)
}

// noted returns the error for found, with last after it when last is not nil.
// Without [CollectErrors], it returns last alone when last is not nil.
func (d *Decoder) noted(found []error, last error) error {
	if last != nil {
		if !d.collectErrors {
			return last
		}
		d.note(&found, last)
	}
	switch len(found) {
	case 0:
		return nil
	case 1:
		return found[0]
	}
	return Errors(found)
}

// noteField adds err, the error of the field called field of the struct
// type called typ, to found, as note does. It names the field in each
// TypeError of the decoder's own, as go-yaml does for the one error it
// keeps. For an inline field, a TypeError that names a field of the inline
// struct keeps that name under typ.
func (d *Decoder) noteField(found *[]error, err error, typ, field string, inline bool) {
	if !d.collectErrors && len(*found) != 0 {
		return
	}
	list, ok := err.(Errors)
	if !ok {
		list = Errors{err}
	}
	for _, err := range list {
		// The decoder names the field only in a TypeError of its own. So it
		// does not change an error that wraps a TypeError or the error of an
		// unmarshaler. A PathError can hold a TypeError of the decoder's own.
		own := err
		if located, ok := own.(*PathError); ok {
			own = located.Err
		}
		if te, ok := own.(*errors.TypeError); ok {
			fieldName := fmt.Sprintf("%s.%s", typ, field)
			if inline && te.StructFieldName != nil {
				fieldName = fmt.Sprintf("%s.%s", typ, *te.StructFieldName)
			}
			te.StructFieldName = &fieldName
		}
		*found = append(*found, err)
	}
}

// offsetOf returns where err lies in the document: at the node of an
// [UnmarshalerError], or at the token of an error of the decoder. It
// returns -1 for an error without a place.
func offsetOf(err error) int {
	var tk *token.Token
	for at := err; at != nil && tk == nil; at = errors.Unwrap(at) {
		switch e := at.(type) {
		case *UnmarshalerError:
			if e.Node != nil {
				tk = e.Node.GetToken()
			}
			if tk == nil {
				return -1
			}
		case errors.Error:
			tk = e.GetToken()
			if tk == nil {
				return -1
			}
		}
	}
	if tk == nil || tk.Position == nil {
		return -1
	}
	return tk.Position.Offset
}

// UnmarshalerError is the error of a value that decodes itself. Such a value
// has an unmarshaler method, or a function from [CustomUnmarshaler] or
// [CallbackUnmarshaler] decodes it, or it is a [time.Time] or a
// [time.Duration]. The error holds the node that the decoder handed the value
// and unwraps to the error of the unmarshaler. The decoder writes the name of
// a field only into a TypeError of its own, so a TypeError that an unmarshaler
// returns keeps the field of the decode that made it.
type UnmarshalerError struct {
	// The error that the unmarshaler returned.
	Err error
	// The node that the value decoded from. At an alias, it is the content
	// of the anchor.
	Node ast.Node

	dec *Decoder
}

func (e *UnmarshalerError) Error() string { return e.Err.Error() }

func (e *UnmarshalerError) Unwrap() error { return e.Err }

// unmarshalerError returns err, the error that the unmarshaler of a value
// that decodes from src returned, as an [UnmarshalerError] at src. The
// unmarshaler can return an error that its callback returned, unchanged. Such
// an error, one of passed, is the decoder's own. So unmarshalerError returns
// it unchanged, with the place where the decoder found it.
func (d *Decoder) unmarshalerError(err error, src ast.Node, passed ...error) error {
	for _, p := range passed {
		if sameError(err, p) {
			return err
		}
	}
	return &UnmarshalerError{Err: err, Node: src, dec: d}
}

// ownError returns err, the error of a value that decodes itself from src, as
// an [UnmarshalerError] at src. It returns an error that the decoder placed
// unchanged. Such an error is one at a token, or one of the decoder for a
// value inside this one.
func (d *Decoder) ownError(err error, src ast.Node) error {
	switch e := err.(type) {
	case errors.Error:
		if e.GetToken() != nil {
			return err
		}
	case *UnmarshalerError:
		if e.dec == d {
			return err
		}
	case Errors:
		return err
	case *PathError:
		return err
	}
	return &UnmarshalerError{Err: err, Node: src, dec: d}
}

// sameError reports whether a and b are the same error value.
func sameError(a, b error) bool {
	if a == nil || b == nil {
		return a == b
	}
	ta, tb := reflect.TypeOf(a), reflect.TypeOf(b)
	if ta != tb {
		return false
	}
	if !ta.Comparable() {
		va, vb := reflect.ValueOf(a), reflect.ValueOf(b)
		if ta.Kind() != reflect.Slice {
			return false
		}
		return va.Len() == vb.Len() && (va.Len() == 0 || va.Pointer() == vb.Pointer())
	}
	return a == b
}

// sameCallError reports whether err equals given, the error that a call of the
// callback returned, or is a copy of it. An error of [CallbackError] can
// report itself as a copy through a CopyOf method. A copy of an [Errors] holds
// a copy of each of its errors.
func sameCallError(err, given error) bool {
	if sameError(err, given) {
		return true
	}
	if c, ok := err.(interface{ CopyOf(error) bool }); ok {
		return c.CopyOf(given)
	}
	list, ok := err.(Errors)
	if !ok {
		return false
	}
	of, ok := given.(Errors)
	return ok && slices.EqualFunc(list, of, sameCallError)
}

// wraps reports whether err is target or wraps it, as sameCallError compares
// them. [errors.Is] does not find a target of a type that is not
// comparable, such as [Errors].
func wraps(err, target error) bool {
	if sameCallError(err, target) {
		return true
	}
	switch e := err.(type) {
	case interface{ Unwrap() error }:
		return wraps(e.Unwrap(), target)
	case interface{ Unwrap() []error }:
		return slices.ContainsFunc(e.Unwrap(), func(err error) bool { return wraps(err, target) })
	}
	return false
}

// NewDecoder returns a new decoder that reads from r.
func NewDecoder(r io.Reader, opts ...DecodeOption) *Decoder {
	return &Decoder{
		reader:               r,
		anchorNodeMap:        map[string]ast.Node{},
		anchorValueMap:       map[string]reflect.Value{},
		anchorAnyMap:         map[string]reflect.Value{},
		customUnmarshalerMap: map[reflect.Type]func(context.Context, interface{}, []byte) error{},
		opts:                 opts,
		referenceReaders:     []io.Reader{},
		referenceFiles:       []string{},
		referenceDirs:        []string{},
		isRecursiveDir:       false,
		isResolvedReference:  false,
		disallowUnknownField: false,
		allowDuplicateMapKey: false,
		useOrderedMap:        false,
	}
}

const maxDecodeDepth = 10000

// maxPointerDepth is the number of pointers that the decoder follows at most
// from a type to the type of the value that it decodes.
const maxPointerDepth = 64

func (d *Decoder) stepIn() {
	d.decodeDepth++
}

func (d *Decoder) stepOut() {
	d.decodeDepth--
}

func (d *Decoder) isExceededMaxDepth() bool {
	return d.decodeDepth > maxDecodeDepth
}

// castToFloat converts v to a float64, and reports whether v is a number
// or a string that spells one. A string out of the range of a float64
// converts to an infinity.
func (d *Decoder) castToFloat(v interface{}) (float64, bool) {
	switch vv := v.(type) {
	case int:
		return float64(vv), true
	case int8:
		return float64(vv), true
	case int16:
		return float64(vv), true
	case int32:
		return float64(vv), true
	case int64:
		return float64(vv), true
	case uint:
		return float64(vv), true
	case uint8:
		return float64(vv), true
	case uint16:
		return float64(vv), true
	case uint32:
		return float64(vv), true
	case uint64:
		return float64(vv), true
	case float32:
		return float64(vv), true
	case float64:
		return vv, true
	case string:
		// YAML spells an infinity and a NaN this way, and neither
		// token.ToNumber nor strconv.ParseFloat reads these spellings.
		switch vv {
		case ".inf", ".Inf", ".INF", "+.inf", "+.Inf", "+.INF":
			return math.Inf(1), true
		case "-.inf", "-.Inf", "-.INF":
			return math.Inf(-1), true
		case ".nan", ".NaN", ".NAN":
			return math.NaN(), true
		}
		if num := token.ToNumber(vv); num != nil {
			return d.castToFloat(num.Value)
		}
		f, err := strconv.ParseFloat(vv, 64)
		if err == nil || stderrors.Is(err, strconv.ErrRange) {
			return f, true
		}
	}
	return 0, false
}

// mapKeyNodeToString returns the name of node, the key of an entry. The step
// is that of the value of the entry, as keyStep returns it.
func (d *Decoder) mapKeyNodeToString(ctx context.Context, step Step, node ast.MapKeyNode) (string, error) {
	step.IsKey, step.Node = true, keyNodeOf(node)
	var key any
	err := d.at(step, func() (err error) {
		key, err = d.nodeToValue(ctx, node)
		return err
	})
	if err != nil {
		return "", err
	}
	if key == nil {
		return "null", nil
	}
	if k, ok := key.(string); ok {
		return k, nil
	}
	return fmt.Sprint(key), nil
}

// setToMapValue sets the entries of node in m. Node belongs to the mapping
// that num numbers in fill, and the entries set only the keys that
// [mapFill.takes] gives them. A key that an earlier entry of the same
// mapping gave is a duplicate key, unless the decoder allows duplicate
// keys. The check reads the key before the value of its entry, so an
// anchor in an earlier value reaches an alias in a later key.
func (d *Decoder) setToMapValue(ctx context.Context, node ast.Node, m map[string]interface{}, fill *mapFill[string], num int) error {
	d.stepIn()
	defer d.stepOut()
	if d.isExceededMaxDepth() {
		return ErrExceededMaxDepth
	}

	d.setPathToCommentMap(node)
	switch n := node.(type) {
	case *ast.MappingValueNode:
		if n.Key.IsMergeKey() {
			d.noteMergeKeyAnchor(n.Key)
			if err := d.mergeToMapValue(ctx, n.Value, m, fill); err != nil {
				return err
			}
		} else {
			step := d.keyStep(ctx, keyNodeOf(n.Key))
			key, err := d.mapKeyNodeToString(ctx, step, n.Key)
			if err != nil {
				return err
			}
			if err := d.validateOwnKey(&fill.own, num, key, n.Key); err != nil {
				step.IsKey, step.Node = true, keyNodeOf(n.Key)
				return d.located(err, step)
			}
			v, err := d.valueAt(ctx, step, n.Value)
			if err != nil {
				return err
			}
			if _, held := m[key]; fill.takes(key, num, held) {
				m[key] = v
			}
		}
	case *ast.MappingNode:
		for _, value := range n.Values {
			if err := d.setToMapValue(ctx, value, m, fill, num); err != nil {
				return err
			}
		}
	case *ast.AnchorNode:
		anchorName := d.anchorKey(n)
		d.anchorNodeMap[anchorName] = d.anchored(n)
	}
	return nil
}

// setToOrderedMapValue sets the entries of node in m. Node belongs to the
// mapping that num numbers in merged, and the entries set their items as
// [mergedItems.set] does. It refuses a key that an earlier entry of the
// same mapping gave, as setToMapValue does.
func (d *Decoder) setToOrderedMapValue(ctx context.Context, node ast.Node, m *MapSlice, merged *mergedItems, num int) error {
	d.stepIn()
	defer d.stepOut()
	if d.isExceededMaxDepth() {
		return ErrExceededMaxDepth
	}

	d.setPathToCommentMap(node)
	switch n := node.(type) {
	case *ast.MappingValueNode:
		if n.Key.IsMergeKey() {
			d.noteMergeKeyAnchor(n.Key)
			if err := d.mergeToOrderedMapValue(ctx, n.Value, m, merged); err != nil {
				return err
			}
		} else {
			step := d.keyStep(ctx, keyNodeOf(n.Key))
			key, err := d.mapKeyNodeToString(ctx, step, n.Key)
			if err != nil {
				return err
			}
			if err := d.validateOwnKey(&merged.own, num, key, n.Key); err != nil {
				step.IsKey, step.Node = true, keyNodeOf(n.Key)
				return d.located(err, step)
			}
			value, err := d.valueAt(ctx, step, n.Value)
			if err != nil {
				return err
			}
			merged.set(m, MapItem{Key: key, Value: value}, num)
		}
	case *ast.MappingNode:
		for _, value := range n.Values {
			if err := d.setToOrderedMapValue(ctx, value, m, merged, num); err != nil {
				return err
			}
		}
	}
	return nil
}

func (d *Decoder) setPathToCommentMap(node ast.Node) {
	if node == nil {
		return
	}
	if d.toCommentMap == nil {
		return
	}
	d.addHeadOrLineCommentToMap(node)
	d.addFootCommentToMap(node)
}

func (d *Decoder) addHeadOrLineCommentToMap(node ast.Node) {
	sequence, ok := node.(*ast.SequenceNode)
	if ok {
		d.addSequenceNodeCommentToMap(sequence)
		return
	}
	moved := movedAnchorLineComments(node)
	commentGroup := parser.ValueComment(node)
	if commentGroup == nil {
		if len(moved) != 0 {
			d.addCommentToMap(node.GetPath(), &Comment{Texts: moved, Position: CommentLinePosition})
		}
		return
	}
	texts := []string{}
	targetLine := node.GetToken().Position.Line
	minCommentLine := math.MaxInt
	// niceyaml: the parser keeps the line comment of a node below comment
	// lines after those lines, in one group, as in "a:\n  # d\n  b # e".
	// The comments above the token of node form the head comment, and
	// those on its line or after it form one line comment at the path of
	// node. Go-yaml's parser drops the line comment there.
	var head, line []string
	for _, comment := range commentGroup.Comments {
		if minCommentLine > comment.Token.Position.Line {
			minCommentLine = comment.Token.Position.Line
		}
		texts = append(texts, comment.Token.Value)
		if comment.Token.Position.Line < targetLine {
			head = append(head, comment.Token.Value)
		} else {
			line = append(line, comment.Token.Value)
		}
	}
	if len(texts) == 0 {
		return
	}
	commentPath := node.GetPath()
	if minCommentLine < targetLine {
		switch n := node.(type) {
		case *ast.MappingNode:
			if len(n.Values) != 0 {
				commentPath = n.Values[0].Key.GetPath()
			}
		case *ast.MappingValueNode:
			commentPath = n.Key.GetPath()
		}
		d.addCommentToMap(commentPath, HeadComment(head...))
		line = append(line, moved...)
		if len(line) != 0 {
			d.addCommentToMap(node.GetPath(), &Comment{Texts: line, Position: CommentLinePosition})
		}
	} else if len(moved) != 0 {
		d.addCommentToMap(commentPath, &Comment{Texts: append(line, moved...), Position: CommentLinePosition})
	} else {
		d.addCommentToMap(commentPath, LineComment(texts[0]))
	}
}

// niceyaml: movedAnchorLineComments returns the line comments that join
// the comment that the parser moved off the name of an anchor onto the
// anchor, as in "a: &x # l\n  1 # m". The map files them as one line
// comment at the path of node, in the order of the document. The later
// visit of the node below the anchor then skips its own line comment.
// For an anchor, they are the line comments of its node and of each tag
// and anchor in the chain below it. For a tag right above such an anchor,
// as in "a: !t &x # l\n  1", they start with the comment of the anchor.
// The map does not visit that anchor on its own. A block collection or a
// sequence ends the chain, because the map files their comments at their
// own entries. For any other node, movedAnchorLineComments returns nil.
// Go-yaml's decoder does not read the comment of the name.
func movedAnchorLineComments(node ast.Node) []string {
	var texts []string
	anchor, ok := node.(*ast.AnchorNode)
	if tag, isTag := node.(*ast.TagNode); isTag {
		anchor, ok = tag.Value.(*ast.AnchorNode)
		if ok && anchor != nil {
			texts = commentsFromLine(anchor)
		}
	}
	if !ok || anchor == nil || len(commentsFromLine(anchor)) == 0 {
		return nil
	}
	for value := anchor.Value; value != nil; {
		switch v := value.(type) {
		case *ast.SequenceNode:
			return texts
		case *ast.MappingNode:
			if !v.IsFlowStyle {
				return texts
			}
		}
		texts = append(texts, commentsFromLine(value)...)
		switch v := value.(type) {
		case *ast.TagNode:
			value = v.Value
		case *ast.AnchorNode:
			value = v.Value
		default:
			value = nil
		}
	}
	return texts
}

// niceyaml: commentsFromLine returns the texts of the comments of node on
// the line of its token or after it.
func commentsFromLine(node ast.Node) []string {
	tk := node.GetToken()
	g := parser.ValueComment(node)
	if tk == nil || tk.Position == nil || g == nil {
		return nil
	}
	var texts []string
	for _, c := range g.Comments {
		if c != nil && c.Token != nil && c.Token.Position.Line >= tk.Position.Line {
			texts = append(texts, c.Token.Value)
		}
	}
	return texts
}

func (d *Decoder) addSequenceNodeCommentToMap(node *ast.SequenceNode) {
	if len(node.ValueHeadComments) != 0 {
		for idx, headComment := range node.ValueHeadComments {
			if headComment == nil {
				continue
			}
			texts := make([]string, 0, len(headComment.Comments))
			for _, comment := range headComment.Comments {
				texts = append(texts, comment.Token.Value)
			}
			if len(texts) != 0 {
				d.addCommentToMap(node.Values[idx].GetPath(), HeadComment(texts...))
			}
		}
	}
	// niceyaml: when a flow sequence is the value of a pair of a block
	// mapping, the parser moves the comments after the first off the sequence.
	// The parser.ValueComment function gives those comments back, as its
	// comment describes.
	firstElemHeadComment := parser.ValueComment(node)
	if firstElemHeadComment != nil {
		texts := make([]string, 0, len(firstElemHeadComment.Comments))
		for _, comment := range firstElemHeadComment.Comments {
			texts = append(texts, comment.Token.Value)
		}
		if len(texts) != 0 {
			if len(node.Values) != 0 {
				d.addCommentToMap(node.Values[0].GetPath(), HeadComment(texts...))
			}
		}
	}
}

func (d *Decoder) addFootCommentToMap(node ast.Node) {
	var (
		footComment     *ast.CommentGroupNode
		footCommentPath = node.GetPath()
	)
	switch n := node.(type) {
	case *ast.SequenceNode:
		footComment = n.FootComment
		if n.FootComment != nil {
			footCommentPath = n.FootComment.GetPath()
		}
	case *ast.MappingNode:
		footComment = n.FootComment
		if n.FootComment != nil {
			footCommentPath = n.FootComment.GetPath()
		}
	case *ast.MappingValueNode:
		footComment = parser.ValueFootComment(n)
		if footComment != nil {
			footCommentPath = footComment.GetPath()
		}
	}
	if footComment == nil {
		return
	}
	var texts []string
	for _, comment := range footComment.Comments {
		texts = append(texts, comment.Token.Value)
	}
	if len(texts) != 0 {
		d.addCommentToMap(footCommentPath, FootComment(texts...))
	}
}

func (d *Decoder) addCommentToMap(path string, comment *Comment) {
	for _, c := range d.toCommentMap[path] {
		if c.Position == comment.Position {
			// already added same comment
			return
		}
	}
	d.toCommentMap[path] = append(d.toCommentMap[path], comment)
	sort.Slice(d.toCommentMap[path], func(i, j int) bool {
		return d.toCommentMap[path][i].Position < d.toCommentMap[path][j].Position
	})
}

func (d *Decoder) nodeToValue(ctx context.Context, node ast.Node) (any, error) {
	d.stepIn()
	defer d.stepOut()
	if d.isExceededMaxDepth() {
		return nil, ErrExceededMaxDepth
	}
	if err := d.tick(ctx); err != nil {
		return nil, err
	}

	d.setPathToCommentMap(node)
	switch n := node.(type) {
	case *ast.NullNode:
		return nil, nil
	case *ast.StringNode:
		return n.GetValue(), nil
	case *ast.MergeKeyNode:
		// An anchored merge key, as in "&x <<: {a: 1}", reads as the
		// text "<<" through an alias, as the scalar "<<" reads as a value.
		return n.GetValue(), nil
	case *ast.IntegerNode:
		return n.GetValue(), nil
	case *ast.FloatNode:
		return n.GetValue(), nil
	case *ast.BoolNode:
		return n.GetValue(), nil
	case *ast.InfinityNode:
		return n.GetValue(), nil
	case *ast.NanNode:
		return n.GetValue(), nil
	case *ast.TagNode:
		if anchor := d.heldAnchor(n); anchor != nil {
			if d.through[anchor] == 0 {
				return d.anchorToValue(ctx, anchor, n)
			}
			return d.tagToValue(ctx, n, anchor.Value)
		}
		return d.tagToValue(ctx, n, n.Value)
	case *ast.AnchorNode:
		if d.through[n] > 0 {
			return d.nodeToValue(ctx, n.Value)
		}
		return d.anchorToValue(ctx, n, n.Value)
	case *ast.AliasNode:
		text := d.aliasKey(n)
		if d.isOpen(ctx, text) {
			// self recursion.
			d.openNulls++
			return nil, nil
		}
		if v, exists := d.kept(text, true); exists {
			if !v.IsValid() {
				return nil, nil
			}
			return v.Interface(), nil
		}
		if node, exists := d.anchorNodeMap[text]; exists {
			// A resolver can bind an alias to an anchor that the decoder has
			// not read.
			return d.readAliasedAnchor(ctx, text, node)
		}
		return nil, errors.ErrSyntax(fmt.Sprintf("could not find alias %q", n.Value.GetToken().Value), n.Value.GetToken())
	case *ast.LiteralNode:
		return n.Value.GetValue(), nil
	case *ast.MappingKeyNode:
		return d.nodeToValue(ctx, n.Value)
	case *ast.MappingValueNode:
		if n.Key.IsMergeKey() {
			d.noteMergeKeyAnchor(n.Key)
			if d.useOrderedMap {
				m := MapSlice{}
				if err := d.mergeToOrderedMapValue(ctx, n.Value, &m, &mergedItems{}); err != nil {
					return nil, err
				}
				return m, nil
			}
			m := make(map[string]any)
			if err := d.mergeToMapValue(ctx, n.Value, m, &mapFill[string]{}); err != nil {
				return nil, err
			}
			return m, nil
		}
		step := d.keyStep(ctx, keyNodeOf(n.Key))
		key, err := d.mapKeyNodeToString(ctx, step, n.Key)
		if err != nil {
			return nil, err
		}
		if d.useOrderedMap {
			v, err := d.valueAt(ctx, step, n.Value)
			if err != nil {
				return nil, err
			}
			return MapSlice{{Key: key, Value: v}}, nil
		}
		v, err := d.valueAt(ctx, step, n.Value)
		if err != nil {
			return nil, err
		}
		return map[string]interface{}{key: v}, nil
	case *ast.MappingNode:
		if d.useOrderedMap {
			m := make(MapSlice, 0, len(n.Values))
			merged := &mergedItems{}
			for i, value := range n.Values {
				num := d.partOf(n, i, 0)
				if num > 0 && merged.keys == nil {
					merged.newPart(m)
				}
				if err := d.setToOrderedMapValue(ctx, value, &m, merged, num); err != nil {
					return nil, err
				}
			}
			return m, nil
		}
		m := make(map[string]interface{}, len(n.Values))
		fill := &mapFill[string]{}
		for i, value := range n.Values {
			if err := d.setToMapValue(ctx, value, m, fill, d.partOf(n, i, 0)); err != nil {
				return nil, err
			}
		}
		return m, nil
	case *ast.SequenceNode:
		v := make([]interface{}, 0, len(n.Values))
		for i, value := range n.Values {
			vv, err := d.valueAt(ctx, Step{Index: i, IsIndex: true}, value)
			if err != nil {
				return nil, err
			}
			v = append(v, vv)
		}
		return v, nil
	}
	return nil, nil
}

// tagToValue reads tag as nodeToValue reads it, with value as the node
// under the tag. Value is the value of tag, or the value of the anchor
// right below tag when a read of tag binds that anchor.
func (d *Decoder) tagToValue(ctx context.Context, n *ast.TagNode, value ast.Node) (any, error) {
	if n.Directive != nil && !yamlscan.CoreDirective(n) {
		v, err := d.nodeToValue(ctx, value)
		if err != nil {
			return nil, err
		}
		// A mapping or a sequence under a "!!" tag of a %TAG
		// directive reads as it does without the directive, also
		// under an anchor or through an alias. Only a scalar reads
		// as a string.
		if kind := reflect.ValueOf(v).Kind(); kind == reflect.Map || kind == reflect.Slice {
			return v, nil
		}
		if v == nil {
			return "", nil
		}
		return fmt.Sprint(v), nil
	}
	// niceyaml: a verbatim tag of the YAML core schema, such as
	// "!<tag:yaml.org,2002:int>", reads as its shorthand. So does a tag
	// whose %TAG handle maps to the prefix of that schema, such as
	// "!e!int" under "%TAG !e! tag:yaml.org,2002:".
	switch yamlscan.NodeTag(n) {
	case token.TimestampTag:
		t, err := d.castToTime(ctx, value)
		if err != nil {
			return nil, err
		}
		return t, nil
	case token.IntegerTag:
		v, err := d.nodeToValue(ctx, value)
		if err != nil {
			return nil, err
		}
		// An integer under a !!int tag, or a string that spells one,
		// reads as a Go int where it fits. Any other value fails.
		if s, ok := v.(string); ok {
			if num := token.ToNumber(s); num != nil && num.Type != token.NumberTypeFloat {
				v = num.Value
			}
		}
		switch vv := v.(type) {
		case int64:
			if int64(int(vv)) == vv {
				return int(vv), nil
			}
			return vv, nil
		case uint64:
			if vv <= math.MaxInt {
				return int(vv), nil
			}
			return vv, nil
		}
		return nil, errors.ErrTypeMismatch(reflect.TypeOf(0), reflect.TypeOf(v), taggedToken(n))
	case token.FloatTag:
		v, err := d.nodeToValue(ctx, value)
		if err != nil {
			return nil, err
		}
		// A number under a !!float tag, or a string that spells one,
		// reads as a Go float64. Any other value fails.
		if f, ok := d.castToFloat(v); ok {
			return f, nil
		}
		return nil, errors.ErrTypeMismatch(reflect.TypeOf(0.0), reflect.TypeOf(v), taggedToken(n))
	case token.NullTag:
		if src, ok := d.collectionType(ctx, n.Value); ok {
			return nil, errors.ErrTypeMismatch(nil, src, taggedToken(n))
		}
		if d.passesOpenAnchor(ctx, n.Value) {
			// From outside the open anchor, the tag refuses the collection
			// that the alias leads to. So the null depends on the place of
			// the read.
			d.openNulls++
			return nil, nil
		}
		// niceyaml: a "!!null" tag does not read the value of an alias, but
		// the alias must still name an anchor.
		if alias, ok := nodeContent(n.Value).(*ast.AliasNode); ok {
			key := d.aliasKey(alias)
			if _, exists := d.anchorNodeMap[key]; !exists && !d.isOpen(ctx, key) {
				tk := alias.Value.GetToken()
				return nil, errors.ErrSyntax(fmt.Sprintf("could not find alias %q", tk.Value), tk)
			}
		}
		return nil, nil
	case token.BinaryTag:
		v, err := d.nodeToValue(ctx, value)
		if err != nil {
			return nil, err
		}
		if src, ok := d.collectionType(ctx, n.Value); ok {
			return nil, errors.ErrTypeMismatch(reflect.TypeOf([]byte(nil)), src, taggedToken(n))
		}
		// niceyaml: the tag reads a plain scalar by its text, whatever
		// type that text spells, so "null" and "1234" are base64 text.
		// It reads an alias of a number or a boolean by its text too,
		// unless a tag on the way converts the scalar, as "!!int" does. It
		// then reads the string of the converted value. A null that the
		// document does not write, as in "a: !!binary", and an alias of a
		// null read as empty bytes, the value of the empty base64 text.
		// The parser gives the tag an empty string in a flow collection,
		// so "{a: !!binary }" reads the same.
		text, ok := writtenText(n.Value)
		if !ok && v != nil {
			if end := d.endOf(n.Value); !end.converted {
				text, ok = writtenText(end.node)
			}
			if !ok {
				text = fmt.Sprint(v)
			}
		}
		// The message leaves the text out, because it can hold a secret.
		b, err := yamlscan.DecodeBase64(text)
		if err != nil {
			return nil, errors.ErrSyntax("value is not base64", n.Value.GetToken())
		}
		return b, nil
	case token.BooleanTag:
		v, err := d.nodeToValue(ctx, value)
		if err != nil {
			return nil, err
		}
		str := strings.ToLower(fmt.Sprint(v))
		b, err := strconv.ParseBool(str)
		if err == nil {
			return b, nil
		}
		switch str {
		case "yes":
			return true, nil
		case "no":
			return false, nil
		}
		return nil, errors.ErrSyntax(fmt.Sprintf("cannot convert %q to boolean", fmt.Sprint(v)), taggedToken(n))
	case token.StringTag:
		v, err := d.nodeToValue(ctx, value)
		if err != nil {
			return nil, err
		}
		if text, ok := writtenText(n.Value); ok {
			return text, nil
		}
		if src, ok := d.collectionType(ctx, n.Value); ok {
			return nil, errors.ErrTypeMismatch(reflect.TypeOf(""), src, taggedToken(n))
		}
		if v == nil {
			return "", nil
		}
		return fmt.Sprint(v), nil
	case token.MappingTag:
		return d.nodeToValue(ctx, value)
	default:
		return d.nodeToValue(ctx, value)
	}
}

// anchorToValue reads anchor as nodeToValue reads it, and binds the anchor
// to the node that its aliases read, as anchored returns it. The read
// reads node, the value of anchor or that bound node. Where a tag comes
// before anchor, the bound node is the tag. The read of the tag then
// reads the anchor below it as its value alone. The decoder keeps the
// value for the aliases of anchor only when it read the bound node.
func (d *Decoder) anchorToValue(ctx context.Context, anchor *ast.AnchorNode, node ast.Node) (any, error) {
	anchorName := d.anchorKey(anchor)
	bound := d.anchored(anchor)

	// niceyaml: the anchor is bound during its read too, as decodeValue
	// binds it. An alias inside the anchor reads as null because the read
	// enters the anchor in its context. So the end that endOf finds for an
	// alias is the same during the read and after it.
	d.anchorNodeMap[anchorName] = bound
	mark := d.openNulls
	var anchorValue any
	read := func() error {
		var err error
		anchorValue, err = d.nodeToValue(withAnchor(ctx, anchorName), node)
		return err
	}
	var err error
	if node != anchor.Value {
		err = d.readThrough(anchor, read)
	} else {
		err = read()
	}
	if err != nil {
		delete(d.anchorNodeMap, anchorName)
		return nil, err
	}
	d.anchorNodeMap[anchorName] = bound
	if node == bound && d.keeps(mark) {
		d.keepAny(anchorName, reflect.ValueOf(anchorValue), placeStart{})
	}
	return anchorValue, nil
}

func (d *Decoder) getMapNode(node ast.Node, isMerge bool) (ast.MapNode, error) {
	d.stepIn()
	defer d.stepOut()
	if d.isExceededMaxDepth() {
		return nil, ErrExceededMaxDepth
	}

	switch n := node.(type) {
	case ast.MapNode:
		return n, nil
	case *ast.AnchorNode:
		anchorName := d.anchorKey(n)
		d.anchorNodeMap[anchorName] = d.anchored(n)
		return d.getMapNode(n.Value, isMerge)
	case *ast.AliasNode:
		node := d.anchorNodeMap[d.aliasKey(n)]
		if node == nil {
			return nil, &MissingAnchorError{Alias: n}
		}
		if m, ok := nodeContent(node).(*ast.MappingNode); ok && d.bounded {
			// The caller reads each entry of the anchor again.
			d.aliasNodesLeft -= len(m.Values)
		}
		return d.getMapNode(node, isMerge)
	case *ast.TagNode:
		if textOverWrittenNull(n) {
			return nil, errors.ErrUnexpectedNodeType(ast.StringType, ast.MappingType, n.Value.GetToken())
		}
		return d.getMapNode(n.Value, isMerge)
	case *ast.SequenceNode:
		if !isMerge {
			return nil, errors.ErrUnexpectedNodeType(node.Type(), ast.MappingType, d.valueToken(node))
		}
		var mapNodes []ast.MapNode
		for _, value := range n.Values {
			mapNode, err := d.getMapNode(value, false)
			if err != nil {
				return nil, err
			}
			mapNodes = append(mapNodes, mapNode)
		}
		return ast.SequenceMergeValue(mapNodes...), nil
	}
	return nil, errors.ErrUnexpectedNodeType(node.Type(), ast.MappingType, d.valueToken(node))
}

func (d *Decoder) getArrayNode(node ast.Node) (ast.ArrayNode, error) {
	d.stepIn()
	defer d.stepOut()
	if d.isExceededMaxDepth() {
		return nil, ErrExceededMaxDepth
	}

	if _, ok := node.(*ast.NullNode); ok {
		return nil, nil
	}
	if anchor, ok := node.(*ast.AnchorNode); ok {
		return d.getArrayNode(anchor.Value)
	}
	if alias, ok := node.(*ast.AliasNode); ok {
		node := d.anchorNodeMap[d.aliasKey(alias)]
		if node == nil {
			return nil, &MissingAnchorError{Alias: alias}
		}
		return d.getArrayNode(node)
	}
	if tag, ok := node.(*ast.TagNode); ok {
		if textOverWrittenNull(tag) {
			return nil, errors.ErrUnexpectedNodeType(ast.StringType, ast.SequenceType, tag.Value.GetToken())
		}
		return d.getArrayNode(tag.Value)
	}
	arrayNode, ok := node.(ast.ArrayNode)
	if !ok {
		return nil, errors.ErrUnexpectedNodeType(node.Type(), ast.SequenceType, d.valueToken(node))
	}
	return arrayNode, nil
}

func (d *Decoder) convertValue(v reflect.Value, typ reflect.Type, src ast.Node) (reflect.Value, error) {
	if typ.Kind() != reflect.String {
		if !v.Type().ConvertibleTo(typ) {

			// Special case for "strings -> floats" aka scientific notation
			// If the destination type is a float and the source type is a string, check if we can
			// use strconv.ParseFloat to convert the string to a float.
			if (typ.Kind() == reflect.Float32 || typ.Kind() == reflect.Float64) &&
				v.Type().Kind() == reflect.String {
				if f, err := strconv.ParseFloat(v.String(), 64); err == nil {
					if typ.Kind() == reflect.Float32 {
						return reflect.ValueOf(float32(f)), nil
					} else if typ.Kind() == reflect.Float64 {
						return reflect.ValueOf(f), nil
					}
					// else, fall through to the error below
				}
			}
			return reflect.Zero(typ), errors.ErrTypeMismatch(typ, v.Type(), d.valueToken(src))
		}
		return v.Convert(typ), nil
	}
	// cast value to string
	var strVal string
	switch v.Type().Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		strVal = strconv.FormatInt(v.Int(), 10)
	case reflect.Float32, reflect.Float64:
		strVal = fmt.Sprint(v.Float())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		strVal = strconv.FormatUint(v.Uint(), 10)
	case reflect.Bool:
		strVal = strconv.FormatBool(v.Bool())
	default:
		if !v.Type().ConvertibleTo(typ) {
			return reflect.Zero(typ), errors.ErrTypeMismatch(typ, v.Type(), d.valueToken(src))
		}
		return v.Convert(typ), nil
	}

	val := reflect.ValueOf(strVal)
	if val.Type() != typ {
		// Handle named types, e.g., `type MyString string`
		val = val.Convert(typ)
	}
	return val, nil
}

// readsInline reports whether node holds the mapping that an inline field
// reads. That mapping is one that decodeStruct builds.
func (d *Decoder) readsInline(node ast.Node) bool {
	if len(d.inlineSources) == 0 {
		return false
	}
	_, ok := d.inlineSources[nodeContent(node)]
	return ok
}

// leaveUnread records unread as the keys that a read of node left, when
// node holds the mapping that an inline field reads. A nil unread is that
// of a read that did not decode a struct.
func (d *Decoder) leaveUnread(node ast.Node, unread map[any]ast.Node) {
	if unread == nil || !d.readsInline(node) {
		return
	}
	if d.inlineUnread == nil {
		d.inlineUnread = map[ast.Node]map[any]ast.Node{}
	}
	d.inlineUnread[nodeContent(node)] = unread
}

// takeUnread returns the keys that leaveUnread recorded for node, and
// removes the record.
func (d *Decoder) takeUnread(node ast.Node) map[any]ast.Node {
	if len(d.inlineUnread) == 0 {
		return nil
	}
	node = nodeContent(node)
	unread := d.inlineUnread[node]
	delete(d.inlineUnread, node)
	return unread
}

// keepUnread removes each key from keys that unread does not hold.
func keepUnread(keys, unread map[any]ast.Node) {
	maps.DeleteFunc(keys, func(key any, _ ast.Node) bool {
		_, ok := unread[key]
		return !ok
	})
}

// textAlias returns the alias whose content the text of a node repeats when
// the decoder reads the node with ctx. The text does so below an alias that
// the decoder follows to its anchor, and in an entry that a merge of an alias
// brings in. For any other node, textAlias reports false.
func (d *Decoder) textAlias(ctx context.Context) (*ast.AliasNode, bool) {
	if alias := getAnchorFrame(ctx).mergedAlias(); alias != nil {
		return alias, true
	}
	if d.aliasDepth > 0 {
		return d.aliasEntry, true
	}
	return nil, false
}

// formatUnmarshalable returns the text of node that the decoder hands an
// unmarshaler. The formatter takes the text of each alias in node off the
// text budget of [AliasBudget], and counts the levels of that text against
// its depth bound. Where textAlias reports the text of node as the text of an
// alias, the formatter counts each level of node against the depth bound. The
// decoder then takes the rest of the text off the text budget. When a bound
// runs out, formatUnmarshalable keeps the [*AliasBudgetError] of that bound as
// the error of the decode and returns it.
//
// For the mapping that decodeStruct builds for an inline field, the text is
// that of the node that the struct decodes from, as written returns it.
func (d *Decoder) formatUnmarshalable(ctx context.Context, node ast.Node) (string, error) {
	node = d.written(node)
	if !d.bounded {
		return format.FormatNodeWithResolvedAlias(node, d.anchorNodeMap, getAnchorMap(ctx), d.aliasKey, nil, d.textOrigins(), d.textOfTag), nil
	}
	if err, ok := d.stopped.(*AliasBudgetError); ok {
		return "", err
	}
	alias, whole := d.textAlias(ctx)
	left := d.aliasText.Bytes
	d.aliasText.Whole = whole
	text := format.FormatNodeWithResolvedAlias(node, d.anchorNodeMap, getAnchorMap(ctx), d.aliasKey, &d.aliasText, d.textOrigins(), d.textOfTag)
	if whole && !d.aliasText.Spent() {
		if charged := left - d.aliasText.Bytes; charged < len(text) {
			d.aliasText.Bytes -= len(text) - charged
		}
	}
	if d.aliasText.Spent() {
		err := &AliasBudgetError{Alias: d.aliasText.Alias, Depth: d.aliasText.Deep}
		if whole && alias != nil {
			err.Alias = alias
		}
		d.stopped = err
		return "", err
	}
	return text, nil
}

// textOrigins returns the list of Origins that the formatter reads for each
// text of d. The first element belongs to d, and the others come from
// SharedOrigins. The first call builds the list.
func (d *Decoder) textOrigins() []*format.Origins {
	if d.origins == nil {
		d.origins = []*format.Origins{{}}
		if d.sharedOrigins != nil {
			d.origins = append(d.origins, d.sharedOrigins()...)
		}
	}
	return d.origins
}

func (d *Decoder) unmarshalableDocument(ctx context.Context, node ast.Node) ([]byte, error) {
	doc, err := d.formatUnmarshalable(ctx, node)
	if err != nil {
		return nil, err
	}
	return []byte(doc), nil
}

// textOfTag returns the text that the formatter writes in place of the
// text of tk, a tag token, or false to keep the text of tk. That is the
// text that the function of TagText returns, or else the verbatim form of
// a tag whose handle a %TAG directive of the document declares.
func (d *Decoder) textOfTag(tk *token.Token) (string, bool) {
	if d.tagText != nil {
		if text, ok := d.tagText(tk); ok {
			return text, true
		}
	}
	return d.handles.Verbatim(tk.Value)
}

func (d *Decoder) unmarshalableText(ctx context.Context, node ast.Node) ([]byte, bool, error) {
	doc, err := d.formatUnmarshalable(ctx, node)
	if err != nil {
		return nil, false, err
	}
	var v string
	// The node can come from a document whose %TAG directives the decoder
	// does not know, such as a reference document of an alias.
	if err := UnmarshalWithOptions([]byte(doc), &v, anyTagHandle()); err != nil {
		return nil, false, nil
	}
	return []byte(v), true, nil
}

type jsonUnmarshaler interface {
	UnmarshalJSON([]byte) error
}

func (d *Decoder) existsTypeInCustomUnmarshalerMap(t reflect.Type) bool {
	if _, exists := d.callbackUnmarshalers[t]; exists {
		return true
	}
	if _, exists := d.customUnmarshalerMap[t]; exists {
		return true
	}

	globalCustomUnmarshalerMu.Lock()
	defer globalCustomUnmarshalerMu.Unlock()
	if _, exists := globalCustomUnmarshalerMap[t]; exists {
		return true
	}
	return false
}

func (d *Decoder) unmarshalerFromCustomUnmarshalerMap(t reflect.Type) (func(context.Context, interface{}, []byte) error, bool) {
	if unmarshaler, exists := d.customUnmarshalerMap[t]; exists {
		return unmarshaler, exists
	}

	globalCustomUnmarshalerMu.Lock()
	defer globalCustomUnmarshalerMu.Unlock()
	if unmarshaler, exists := globalCustomUnmarshalerMap[t]; exists {
		return unmarshaler, exists
	}
	return nil, false
}

func (d *Decoder) canDecodeByUnmarshaler(dst reflect.Value) bool {
	ptrValue := dst.Addr()
	if d.existsTypeInCustomUnmarshalerMap(ptrValue.Type()) {
		return true
	}
	iface := ptrValue.Interface()
	switch iface.(type) {
	case BytesUnmarshalerContext,
		BytesUnmarshaler,
		InterfaceUnmarshalerContext,
		InterfaceUnmarshaler,
		NodeUnmarshaler,
		NodeUnmarshalerContext,
		*time.Time,
		*time.Duration,
		encoding.TextUnmarshaler:
		return true
	case jsonUnmarshaler:
		return d.useJSONUnmarshaler
	}
	return false
}

func (d *Decoder) decodeByUnmarshaler(ctx context.Context, dst reflect.Value, src ast.Node) error {
	ptrValue := dst.Addr()
	if unmarshaler, exists := d.callbackUnmarshalers[ptrValue.Type()]; exists {
		calls := &callbackCalls{d: d, ctx: ctx, src: src}
		return calls.result(unmarshaler(ctx, ptrValue.Interface(), calls.decode))
	}
	if unmarshaler, exists := d.unmarshalerFromCustomUnmarshalerMap(ptrValue.Type()); exists {
		b, err := d.unmarshalableDocument(ctx, src)
		if err != nil {
			return err
		}
		if err := unmarshaler(ctx, ptrValue.Interface(), b); err != nil {
			return d.unmarshalerError(err, src)
		}
		return nil
	}
	iface := ptrValue.Interface()

	if unmarshaler, ok := iface.(BytesUnmarshalerContext); ok {
		b, err := d.unmarshalableDocument(ctx, src)
		if err != nil {
			return err
		}
		if err := unmarshaler.UnmarshalYAML(ctx, b); err != nil {
			return d.unmarshalerError(err, src)
		}
		return nil
	}

	if unmarshaler, ok := iface.(BytesUnmarshaler); ok {
		b, err := d.unmarshalableDocument(ctx, src)
		if err != nil {
			return err
		}
		if err := unmarshaler.UnmarshalYAML(b); err != nil {
			return d.unmarshalerError(err, src)
		}
		return nil
	}

	if unmarshaler, ok := iface.(InterfaceUnmarshalerContext); ok {
		calls := &callbackCalls{d: d, ctx: ctx, src: src}
		return calls.result(unmarshaler.UnmarshalYAML(ctx, calls.decode))
	}

	if unmarshaler, ok := iface.(InterfaceUnmarshaler); ok {
		calls := &callbackCalls{d: d, ctx: ctx, src: src}
		return calls.result(unmarshaler.UnmarshalYAML(calls.decode))
	}

	if unmarshaler, ok := iface.(NodeUnmarshaler); ok {
		if err := unmarshaler.UnmarshalYAML(d.written(src)); err != nil {
			return d.unmarshalerError(err, src)
		}

		return nil
	}

	if unmarshaler, ok := iface.(NodeUnmarshalerContext); ok {
		if err := unmarshaler.UnmarshalYAML(ctx, d.written(src)); err != nil {
			return d.unmarshalerError(err, src)
		}

		return nil
	}

	if _, ok := iface.(*time.Time); ok {
		return d.decodeTime(ctx, dst, src)
	}

	if _, ok := iface.(*time.Duration); ok {
		return d.decodeDuration(ctx, dst, src)
	}

	if unmarshaler, isText := iface.(encoding.TextUnmarshaler); isText {
		b, ok, err := d.unmarshalableText(ctx, src)
		if err != nil {
			return err
		}
		if ok {
			if err := unmarshaler.UnmarshalText(b); err != nil {
				return d.unmarshalerError(err, src)
			}
			return nil
		}
	}

	if d.useJSONUnmarshaler {
		if unmarshaler, ok := iface.(jsonUnmarshaler); ok {
			b, err := d.unmarshalableDocument(ctx, src)
			if err != nil {
				return err
			}
			jsonBytes, err := YAMLToJSON(b, anyTagHandle())
			if err != nil {
				return err
			}
			jsonBytes = bytes.TrimRight(jsonBytes, "\n")
			if err := unmarshaler.UnmarshalJSON(jsonBytes); err != nil {
				return d.unmarshalerError(err, src)
			}
			return nil
		}
	}

	// A mapping, a sequence, or a "!!timestamp" does not have a text to
	// hand to an UnmarshalText method, so the decoder refuses it as it
	// refuses one for a string. For any other node whose text a string does
	// not read, the error names the node and not the kind of its value.
	typ, ok := d.collectionType(ctx, src)
	if !ok {
		v, err := d.nodeToValue(ctx, src)
		if err != nil {
			return err
		}
		if _, ok := v.(time.Time); !ok {
			return errors.ErrUnexpectedNodeType(src.Type(), ast.StringType, d.valueToken(src))
		}
		typ = reflect.TypeOf(v)
	}
	return errors.ErrTypeMismatch(reflect.TypeFor[string](), typ, d.valueToken(src))
}

// callbackCalls holds the calls of the callback that the decoder hands an
// InterfaceUnmarshaler, or a function from [CallbackUnmarshaler], for a
// value that decodes from src.
type callbackCalls struct {
	d   *Decoder
	ctx context.Context
	src ast.Node
	// The errors that the calls found, the error that the unmarshaler got
	// for each one, as callbackError gives it, and the unknown fields that
	// each of those calls reported. A call that fails holds its unknown
	// fields, because the unmarshaler can drop its result and read the
	// value another way.
	passed []error
	given  []error
	held   [][]error
	// The keys of the mapping of an inline field that each of those calls
	// left, and the keys that every other call left. The unmarshaler can
	// decode several structs, each with some keys of the mapping, so a key
	// that one of the structs declares is not an unknown field. A call that
	// does not decode a struct holds nil and does not count, because the
	// unmarshaler can read the mapping into a map beside a struct. When no
	// call decodes a struct, unread remains nil.
	heldUnread []map[any]ast.Node
	unread     map[any]ast.Node
}

// count adds a call that found err, reported the unknown fields of
// reports, and left the keys unread. It returns the error that the call
// returns.
func (c *callbackCalls) count(err error, reports []error, unread map[any]ast.Node) error {
	if err == nil {
		c.readKeys(unread)
		c.d.reportUnknown(reports)
		return nil
	}
	given := err
	if c.d.callbackError != nil {
		given = c.d.callbackError(err)
	}
	c.passed = append(c.passed, err)
	c.given = append(c.given, given)
	c.held = append(c.held, reports)
	c.heldUnread = append(c.heldUnread, unread)
	return given
}

// readKeys counts a call that left the keys unread, which is nil when the
// call did not decode a struct.
func (c *callbackCalls) readKeys(unread map[any]ast.Node) {
	switch {
	case unread == nil:
	case c.unread == nil:
		c.unread = unread
	default:
		keepUnread(c.unread, unread)
	}
}

// decode is the callback. It decodes src into v, which must be a pointer.
// An error of src itself holds the path of src when the unmarshaler gets
// it, as an error of a value below src does. The path then remains with
// the error when the unmarshaler wraps it.
//
// The callback reads a null as createDecodedNewValue does for a place below
// the root. So a map, a struct, or a number keeps its value at a null, where
// decodeValue refuses the null. A pointer and an interface read the null
// through decodeValue, which sets them to nil. A pointer to a type that
// decodes itself is the exception, because the unmarshaler of that type reads
// the null, as decodeAtNull describes. A value of the node type of src, such
// as [ast.TagNode] at a tagged null, takes a copy of src through decodeValue,
// and a pointer to that type points to src. The read that calls the
// unmarshaler binds the anchors of src, so the callback does not.
func (c *callbackCalls) decode(v interface{}) error {
	rv := reflect.ValueOf(v)
	if rv.Type().Kind() != reflect.Ptr {
		return ErrDecodeRequiredPointerType
	}
	reports, err := c.d.captureUnknown(false, func() error {
		dst := rv.Elem()
		switch dst.Kind() {
		case reflect.Ptr:
			if c.d.decodesItself(baseType(dst.Type())) && c.d.leadsToNull(c.src) {
				return c.decodeAtNull(dst)
			}
		case reflect.Invalid, reflect.Interface:
		default:
			_, null := c.d.readsNull(c.ctx, dst.Type(), c.src)
			if null && !CopiesNode(dst.Type(), c.src) {
				return c.d.tick(c.ctx)
			}
		}
		return c.d.decodeValue(c.ctx, dst, c.src)
	})
	unread := c.d.takeUnread(c.src)
	if err != nil {
		err = c.d.located(c.d.ownError(err, c.src))
	}
	return c.count(err, reports, unread)
}

// decodeAtNull decodes src, a null without a tag, into dst, a pointer to a
// type that decodes itself. The unmarshaler of the value ran at that null,
// so the null has an anchor or is a map key, and the unmarshaler of the
// type of dst reads it too. The decodeValue method sets such a pointer to
// nil.
func (c *callbackCalls) decodeAtNull(dst reflect.Value) error {
	v := c.d.startOf(dst.Type(), dst, c.src)
	if err := c.d.decodeValue(c.ctx, v, c.src); err != nil {
		return err
	}
	held, err := c.d.castToAssignableValue(v, dst.Type(), c.src)
	if err != nil {
		return err
	}
	dst.Set(held)
	return nil
}

// leadsToNull reports whether node is a null without a tag, or an alias
// that reads one.
func (d *Decoder) leadsToNull(node ast.Node) bool {
	node = d.aliased(node)
	return node != nil && node.Type() == ast.NullType
}

// result settles the calls of an unmarshaler that returned err. It returns nil
// for the nil error that settle returns, and the result of unmarshalerError
// for any other error.
func (c *callbackCalls) result(err error) error {
	err = c.settle(err)
	if err == nil {
		return nil
	}
	return c.d.unmarshalerError(err, c.src, c.passed...)
}

// settle ends the calls of an unmarshaler that returned err. When err is the
// error of a call, unchanged, it reports the unknown fields of that call.
// The unmarshaler got the error of the call as callbackError gives it. It
// can also return a copy of that error, as sameCallError describes, or take
// an error out of it, as errors.As and errors.Unwrap do. In each case,
// settle returns the error that the call found for err. For an inline field,
// settle records the keys that the calls left. A call that failed counts
// when err is its error. It also counts when err wraps its error and the
// decode rejects unknown fields, because the error of a call for a field
// that is not inline holds them.
func (c *callbackCalls) settle(err error) error {
	defer func() { c.d.leaveUnread(c.src, c.unread) }()
	if err == nil {
		return nil
	}
	for i, p := range c.passed {
		given := c.given[i]
		if at, ok := p.(*PathError); ok && sameError(err, at.Err) || sameCallError(err, given) || sameError(err, errors.Unwrap(given)) {
			err = p
		}
		if sameError(err, p) {
			c.d.reportUnknown(c.held[i])
			c.readKeys(c.heldUnread[i])
			break
		}
		if c.d.unknownField == nil && (wraps(err, given) || wraps(err, p)) {
			c.readKeys(c.heldUnread[i])
		}
	}
	return err
}

var (
	astNodeType = reflect.TypeOf((*ast.Node)(nil)).Elem()
)

// taggedAlias returns the alias below the tags of src when a place of type
// typ reads that alias as it reads the alias without the tags. Maps,
// structs, slices, and arrays read a mapping or a sequence under a tag as
// they read it without the tag. So such a place reads the alias through
// createDecodedNewValue, which reads inside the anchor of the alias, and
// which counts the text below the alias as repeated text. A go-yaml node
// type, as isNodeType reports it, takes a copy of the node under the tag, so
// it reads an alias of any content that way. taggedAlias returns nil for any
// other place, and for any other type at an alias of any other content. It
// also returns nil for an [ast.TagNode], which takes the tag itself, and for
// an [ast.AliasNode], which takes the alias.
func (d *Decoder) taggedAlias(ctx context.Context, typ reflect.Type, src ast.Node) *ast.AliasNode {
	if _, ok := src.(*ast.TagNode); !ok {
		return nil
	}
	switch typ.Kind() {
	case reflect.Map, reflect.Struct, reflect.Slice, reflect.Array:
	default:
		return nil
	}
	alias, ok := nodeContent(src).(*ast.AliasNode)
	if !ok {
		return nil
	}
	if _, ok := d.pointedNode(reflect.PointerTo(typ), src); ok {
		return nil
	}
	if _, ok := d.collectionType(ctx, alias); !ok && !isNodeType(typ) {
		return nil
	}
	return alias
}

func (d *Decoder) decodeValue(ctx context.Context, dst reflect.Value, src ast.Node) error {
	fresh := d.freshAnchor
	d.freshAnchor = false
	d.stepIn()
	defer d.stepOut()
	if d.isExceededMaxDepth() {
		return ErrExceededMaxDepth
	}
	if err := d.tick(ctx); err != nil {
		return err
	}
	if !dst.IsValid() {
		return nil
	}

	if anchor, node := d.bindingAnchor(src); anchor != nil {
		anchorName := d.anchorKey(anchor)
		bound := d.anchored(anchor)
		// An alias that a later read follows reads this anchor, and not a
		// later anchor of the same name.
		d.anchorNodeMap[anchorName] = bound
		if node == anchor.Value && baseType(dst.Type()) == anchorNodeType &&
			!d.decodesItself(anchorNodeType) && !d.ReadsNull(ctx, dst.Type(), src) {
			// The value takes a copy of the anchor itself, and a pointer
			// points to the anchor. An alias reads the content of the anchor,
			// so the decoder does not keep the value.
			setAnchorNode(dst, anchor)
			d.forget(anchorName)
			return nil
		}
		mark := d.openNulls
		var start placeStart
		if d.startValue != nil {
			// The copy keeps the start as it was, though the decode below
			// might change the maps and the pointer targets of the place.
			start = placeStart{value: copyStart(d.startOf(dst.Type(), dst, src)), fresh: fresh}
		}
		reports, err := d.captureUnknown(true, func() error {
			if node != anchor.Value {
				// The read of the tag reads the anchor below it as its
				// value alone.
				return d.readThrough(anchor, func() error {
					return d.decodeValue(withAnchor(ctx, anchorName), dst, node)
				})
			}
			return d.decodeValue(withAnchor(ctx, anchorName), dst, node)
		})
		if err != nil {
			return err
		}
		switch {
		case node != bound || !d.keeps(mark):
		case d.isAny(dst.Type()):
			d.keepAny(anchorName, dst, start)
		default:
			d.anchorValueMap[anchorName] = dst
			d.keepStart(anchorName, start)
			d.keepUnknown(anchorName, len(d.path), reports)
		}
		return nil
	}
	if d.readsOpenAlias(ctx, dst.Type(), src) && d.readsAliasTarget(dst, src) {
		// src leads, through its tags and aliases, to an alias inside the
		// anchor that it names.
		alias, _ := nodeContent(src).(*ast.AliasNode)
		key := d.aliasKey(alias)
		if !d.isOpen(ctx, key) && !underNullTag(src) {
			// The alias reads its anchor, which holds another alias. That
			// alias reads inside the anchor, so an alias that leads back
			// to the anchor reads as null. A "!!null" tag over the alias
			// reads it as null without the anchor, whose tags do not
			// apply.
			d.freshAnchor = fresh
			return d.decodeValue(withAnchor(ctx, key), dst, d.anchorNodeMap[key])
		}
		// An alias inside the anchor that it names reads as null, as
		// nodeToValue reads it, and so does an alias under a "!!null" tag. A
		// pointer reads the null as nil, and any other value keeps its start.
		d.openNulls++
		if dst.Kind() != reflect.Ptr {
			return nil
		}
		if !d.canDecodeByUnmarshaler(dst) {
			// A pointer to an [ast.NullNode] is nil too, as below the
			// root.
			dst.Set(reflect.Zero(dst.Type()))
			return nil
		}
		src = ast.Null(token.New("null", "null", alias.GetToken().Position))
	}
	if d.canDecodeByUnmarshaler(dst) {
		if err := d.decodeByUnmarshaler(ctx, dst, src); err != nil {
			return d.ownError(err, src)
		}
		return nil
	}
	valueType := dst.Type()
	if alias := d.taggedAlias(ctx, valueType, src); alias != nil {
		// Below another alias, the place continues at the last alias of a
		// chain, inside each anchor on the way. So the checks of
		// createDecodedNewValue, which follow the rest of the chain, do
		// not run at each alias of the chain. Outside another alias, the
		// alias of the document gives its position to a limit error, so
		// the place starts there.
		for d.aliasDepth > 0 {
			key := d.aliasKey(alias)
			next, ok := nodeContent(d.anchorNodeMap[key]).(*ast.AliasNode)
			if !ok {
				break
			}
			ctx = withAnchor(ctx, key)
			alias = next
		}
		v, err := d.createDecodedNewValue(ctx, valueType, dst, alias)
		if v.IsValid() {
			// A read that fails gives what it decoded before the error,
			// as a read of the content into dst leaves it there.
			dst.Set(v)
		}
		return err
	}
	switch valueType.Kind() {
	case reflect.Ptr:
		// An alias to a null is a null too.
		content := src
		if alias, ok := src.(*ast.AliasNode); ok {
			if node := d.anchorNodeMap[d.aliasKey(alias)]; node != nil {
				content = node
			}
		}
		if n, ok := d.pointedNode(valueType, content); ok {
			dst.Set(n)
			return nil
		}
		if content.Type() == ast.NullType {
			// set nil value to pointer
			dst.Set(reflect.Zero(valueType))
			return nil
		}
		// A node that reads as a null through its anchors, tags, and
		// aliases is a null too. The same rule holds below the root.
		if anchors, null := d.readsNull(ctx, valueType, src); null {
			// A later alias of each anchor reads the null from its node,
			// as createDecodedNewValue registers it.
			for _, anchor := range anchors {
				key := d.anchorKey(anchor)
				d.anchorNodeMap[key] = d.anchored(anchor)
				d.forget(key)
			}
			dst.Set(reflect.Zero(valueType))
			return nil
		}
		// The decode starts from the value that the pointer reaches, or
		// from the start of its type for a nil pointer.
		v := d.startOf(dst.Type(), dst, src)
		if v.Kind() == reflect.Ptr {
			srcValue, err := d.nodeToValue(ctx, src)
			if err != nil {
				return err
			}
			return errors.ErrTypeMismatch(valueType, reflect.TypeOf(srcValue), d.valueToken(src))
		}
		if err := d.decodeValue(ctx, v, src); err != nil {
			return err
		}
		if n, ok := d.pointedBelowAlias(valueType, src); ok {
			dst.Set(n)
			return nil
		}
		castedValue, err := d.castToAssignableValue(v, dst.Type(), src)
		if err != nil {
			return err
		}
		dst.Set(castedValue)
		return nil
	case reflect.Interface:
		if dst.Type() == astNodeType {
			dst.Set(reflect.ValueOf(d.written(src)))
			return nil
		}
		srcVal, err := d.nodeToValue(ctx, src)
		if err != nil {
			return err
		}
		v := reflect.ValueOf(srcVal)
		if v.IsValid() {
			if !v.Type().AssignableTo(valueType) {
				return errors.ErrTypeMismatch(valueType, v.Type(), d.valueToken(src))
			}
			dst.Set(v)
		} else {
			dst.Set(reflect.Zero(valueType))
		}
	case reflect.Map:
		return d.decodeMap(ctx, dst, src)
	case reflect.Array:
		return d.decodeArray(ctx, dst, src)
	case reflect.Slice:
		if mapSlice, ok := dst.Addr().Interface().(*MapSlice); ok {
			return d.decodeMapSlice(ctx, mapSlice, src)
		}
		return d.decodeSlice(ctx, dst, src)
	case reflect.Struct:
		if mapItem, ok := dst.Addr().Interface().(*MapItem); ok {
			return d.decodeMapItem(ctx, mapItem, src)
		}
		return d.decodeStruct(ctx, dst, src)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v, err := d.nodeToValue(ctx, src)
		if err != nil {
			return err
		}
		if i, ok := v.(int); ok {
			// nodeToValue reads an integer under a !!int tag as a Go int.
			v = int64(i)
		}
		switch vv := v.(type) {
		case int64:
			if !dst.OverflowInt(vv) {
				dst.SetInt(vv)
				return nil
			}
		case uint64:
			if vv <= math.MaxInt64 && !dst.OverflowInt(int64(vv)) {
				dst.SetInt(int64(vv))
				return nil
			}
		case float64:
			if vv <= math.MaxInt64 && !dst.OverflowInt(int64(vv)) {
				dst.SetInt(int64(vv))
				return nil
			}
		case string: // handle scientific notation
			if i, err := strconv.ParseFloat(vv, 64); err == nil {
				if 0 <= i && i <= math.MaxUint64 && !dst.OverflowInt(int64(i)) {
					dst.SetInt(int64(i))
					return nil
				}
			} else { // couldn't be parsed as float
				return errors.ErrTypeMismatch(valueType, reflect.TypeOf(v), d.valueToken(src))
			}
		default:
			return errors.ErrTypeMismatch(valueType, reflect.TypeOf(v), d.valueToken(src))
		}
		return errors.ErrOverflow(valueType, fmt.Sprint(v), d.valueToken(src))
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v, err := d.nodeToValue(ctx, src)
		if err != nil {
			return err
		}
		if i, ok := v.(int); ok {
			// nodeToValue reads an integer under a !!int tag as a Go int.
			v = int64(i)
		}
		switch vv := v.(type) {
		case int64:
			if 0 <= vv && !dst.OverflowUint(uint64(vv)) {
				dst.SetUint(uint64(vv))
				return nil
			}
		case uint64:
			if !dst.OverflowUint(vv) {
				dst.SetUint(vv)
				return nil
			}
		case float64:
			if 0 <= vv && vv <= math.MaxUint64 && !dst.OverflowUint(uint64(vv)) {
				dst.SetUint(uint64(vv))
				return nil
			}
		case string: // handle scientific notation
			if i, err := strconv.ParseFloat(vv, 64); err == nil {
				if 0 <= i && i <= math.MaxUint64 && !dst.OverflowUint(uint64(i)) {
					dst.SetUint(uint64(i))
					return nil
				}
			} else { // couldn't be parsed as float
				return errors.ErrTypeMismatch(valueType, reflect.TypeOf(v), d.valueToken(src))
			}

		default:
			return errors.ErrTypeMismatch(valueType, reflect.TypeOf(v), d.valueToken(src))
		}
		return errors.ErrOverflow(valueType, fmt.Sprint(v), d.valueToken(src))
	}
	srcVal, err := d.nodeToValue(ctx, src)
	if err != nil {
		return err
	}
	v := reflect.ValueOf(srcVal)
	if v.IsValid() {
		convertedValue, err := d.convertValue(v, dst.Type(), src)
		if err != nil {
			return err
		}
		dst.Set(convertedValue)
	}
	return nil
}

// createDecodableValue returns a new value of the type that typ reaches
// through its pointers, for the node that the decoder reads into it. Under
// StartValue, the value holds the start of its type.
func (d *Decoder) createDecodableValue(typ reflect.Type, node ast.Node) reflect.Value {
	// A type such as "type P *P" never ends in a type that is not a pointer.
	// So baseType stops after maxPointerDepth pointers, and the caller rejects
	// the pointer.
	typ = baseType(typ)
	v := reflect.New(typ).Elem()
	if d.startValue != nil {
		if start := d.startValue(typ, node); start.IsValid() && start.Type().AssignableTo(typ) {
			v.Set(start)
		}
	}
	return v
}

// startOf returns a new value of the type that typ reaches through its
// pointers, for a place of type typ that holds held and that the decoder
// reads node into. The value holds what held reaches through its pointers,
// as heldValue finds it. Otherwise it holds the start of the type, as
// createDecodableValue gives it.
func (d *Decoder) startOf(typ reflect.Type, held reflect.Value, node ast.Node) reflect.Value {
	if v, ok := heldValue(typ, held); ok {
		return v
	}
	return d.createDecodableValue(typ, node)
}

// heldValue returns a new value that holds what held reaches through its
// pointers, as a value of the type that typ reaches through its pointers.
// It reports false when held does not reach a value of that type, as
// heldTarget finds it.
func heldValue(typ reflect.Type, held reflect.Value) (reflect.Value, bool) {
	target, ok := heldTarget(typ, held)
	if !ok {
		return reflect.Value{}, false
	}
	v := reflect.New(baseType(typ)).Elem()
	v.Set(target)
	return v, true
}

// heldTarget returns the value that held reaches through its pointers. It
// reports false when that value cannot be a value of the type that typ
// reaches through its pointers, such as when held reaches a nil pointer.
func heldTarget(typ reflect.Type, held reflect.Value) (reflect.Value, bool) {
	for i := 0; held.Kind() == reflect.Ptr && i < maxPointerDepth; i++ {
		if held.IsNil() {
			return reflect.Value{}, false
		}
		held = held.Elem()
	}
	if !held.IsValid() || !held.Type().AssignableTo(baseType(typ)) {
		return reflect.Value{}, false
	}
	return held, true
}

// baseType returns the type that typ reaches through its pointers, as
// createDecodableValue finds it.
func baseType(typ reflect.Type) reflect.Type {
	for i := 0; typ.Kind() == reflect.Ptr && i < maxPointerDepth; i++ {
		typ = typ.Elem()
	}
	return typ
}

// copyStart returns a copy of v that does not share a map, a slice, an array,
// or a pointer target with v. So a decode into v does not change the copy. It
// copies the value that an interface holds the same way. The copy shares
// funcs, channels, map keys, and the unexported fields of structs with v. The
// copy of a zero value is the zero value of its type.
func copyStart(v reflect.Value) reflect.Value {
	if v.IsZero() {
		return reflect.Zero(v.Type())
	}
	return copyValue(v, map[copiedRef]reflect.Value{})
}

// copiedRef names a pointer, a map, or a slice that copyValue copied.
type copiedRef struct {
	typ reflect.Type
	ptr uintptr
	len int
}

// copyValue returns a copy of v, as copyStart describes. The copies map
// holds the copy of each pointer, map, and slice that copyValue copied
// before, so that a cycle copies to a cycle.
func copyValue(v reflect.Value, copies map[copiedRef]reflect.Value) reflect.Value {
	switch v.Kind() {
	case reflect.Ptr, reflect.Map, reflect.Slice:
		if v.IsNil() {
			return v
		}
		ref := copiedRef{typ: v.Type(), ptr: v.Pointer()}
		if v.Kind() == reflect.Slice {
			ref.len = v.Len()
		}
		if c, ok := copies[ref]; ok {
			return c
		}
		var c reflect.Value
		switch v.Kind() {
		case reflect.Ptr:
			c = reflect.New(v.Type().Elem())
			copies[ref] = c
			c.Elem().Set(copyValue(v.Elem(), copies))
		case reflect.Map:
			c = reflect.MakeMapWithSize(v.Type(), v.Len())
			copies[ref] = c
			iter := v.MapRange()
			for iter.Next() {
				c.SetMapIndex(iter.Key(), copyValue(iter.Value(), copies))
			}
		default:
			c = reflect.MakeSlice(v.Type(), v.Len(), v.Len())
			copies[ref] = c
			for i := 0; i < v.Len(); i++ {
				c.Index(i).Set(copyValue(v.Index(i), copies))
			}
		}
		return c
	case reflect.Array:
		c := reflect.New(v.Type()).Elem()
		for i := 0; i < v.Len(); i++ {
			c.Index(i).Set(copyValue(v.Index(i), copies))
		}
		return c
	case reflect.Struct:
		c := reflect.New(v.Type()).Elem()
		c.Set(v)
		for i := 0; i < c.NumField(); i++ {
			if f := c.Field(i); f.CanSet() {
				f.Set(copyValue(v.Field(i), copies))
			}
		}
		return c
	case reflect.Interface:
		if v.IsNil() {
			return v
		}
		c := reflect.New(v.Type()).Elem()
		c.Set(copyValue(v.Elem(), copies))
		return c
	default:
		return v
	}
}

// keepStart records start as the value that the place of the anchor with
// the key key started from, under [StartValue]. A start without a value
// records that the decoder read the anchor into an any value.
func (d *Decoder) keepStart(key string, start placeStart) {
	if d.startValue == nil {
		return
	}
	if !start.value.IsValid() {
		delete(d.anchorStarts, key)
		return
	}
	if d.anchorStarts == nil {
		d.anchorStarts = map[string]placeStart{}
	}
	d.anchorStarts[key] = start
}

// isAny reports whether a place of type typ reads the YAML value of its
// node. The type of such an any place is an interface type without methods
// that no custom unmarshaler of the decoder reads.
func (d *Decoder) isAny(typ reflect.Type) bool {
	return typ.Kind() == reflect.Interface && typ.NumMethod() == 0 && !d.decodesItself(typ)
}

// kept returns the value that the decoder keeps for a place at an alias of
// the anchor with the key key, and whether it keeps one. The anyPlace
// argument tells whether isAny reports true for the type of the place. With a
// resolver from [ResolveAlias], an any place gets only a value that another
// any place gave. Any other place then gets only a value that did not come
// from an any place.
func (d *Decoder) kept(key string, anyPlace bool) (reflect.Value, bool) {
	values := d.anchorValueMap
	if d.resolveAlias != nil && anyPlace {
		values = d.anchorAnyMap
	}
	v, ok := values[key]
	return v, ok
}

// keepAny keeps v, which an any place that started from start gave, as the
// value of the anchor with the key key. With a resolver from
// [ResolveAlias], it keeps v for any places alone. The start and the
// unknown fields that the decoder keeps for the anchor then belong to the
// value of a place of another type, so keepAny does not change them.
func (d *Decoder) keepAny(key string, v reflect.Value, start placeStart) {
	if d.resolveAlias != nil {
		d.anchorAnyMap[key] = v
		return
	}
	d.anchorValueMap[key] = v
	d.keepStart(key, start)
	delete(d.anchorUnknown, key)
}

// forget drops the values that the decoder keeps for the anchor with the
// key key.
func (d *Decoder) forget(key string) {
	delete(d.anchorValueMap, key)
	delete(d.anchorAnyMap, key)
	delete(d.anchorStarts, key)
	delete(d.anchorUnknown, key)
}

// startsApart reports whether a place of type typ starts from another value
// than the place of the anchor with the key key did, under [StartValue]. The
// place holds held, and the decoder reads the alias node into it. A place that
// starts from another value decodes the anchor again from its own start, which
// startsApart returns. Two places of one type that do not hold a value of
// their own start from the start of that type, and startsApart does not ask
// StartValue for it. A place that holds a value starts from that value, and
// startsApart copies it only for a place that decodes the anchor again.
// Without a resolver from [ResolveAlias], an anchor that the decoder read into
// an any value started from nil. Places of two types start from one value only
// when both start from zero. An interface value does not decode the anchor
// again for its start. It takes the value that kept returns.
func (d *Decoder) startsApart(
	key string, typ reflect.Type, held reflect.Value, node ast.Node,
) (reflect.Value, bool) {
	base := baseType(typ)
	if d.startValue == nil || base.Kind() == reflect.Interface {
		return reflect.Value{}, false
	}
	anchor, recorded := d.anchorStarts[key]
	sameType := recorded && anchor.value.Type() == base
	start, holds := heldTarget(typ, held)
	if !holds {
		if sameType && anchor.fresh {
			return reflect.Value{}, false
		}
		start = d.createDecodableValue(typ, node)
	}
	var apart bool
	switch {
	case !recorded:
		apart = !start.IsZero()
	case !sameType:
		apart = !start.IsZero() || !anchor.value.IsZero()
	case start.IsZero() && anchor.value.IsZero():
		apart = false
	default:
		apart = !sameStart(anchor.value, start, map[comparedRefs]bool{})
	}
	switch {
	case !apart:
		return reflect.Value{}, false
	case holds:
		return heldValue(typ, held)
	}
	return start, true
}

// comparedRefs names a pair of pointers, maps, or slices of one type that
// sameStart compares.
type comparedRefs struct {
	typ  reflect.Type
	a, b uintptr
}

// sameStart reports whether a and b, two values of one type, hold equal
// values. It follows the values as copyValue copies them, and it compares
// unexported fields too. Two funcs are equal when both are nil or both have
// the same code pointer. Two NaN floats are equal too. Starts that one
// function of defaults sets thus compare equal. The compared map holds each
// pair of pointers, maps, and slices that sameStart compares, so that two
// cycles compare equal.
func sameStart(a, b reflect.Value, compared map[comparedRefs]bool) bool {
	switch a.Kind() {
	case reflect.Ptr, reflect.Map, reflect.Slice:
		if a.IsNil() || b.IsNil() {
			return a.IsNil() == b.IsNil()
		}
		if a.Kind() != reflect.Ptr && a.Len() != b.Len() {
			return false
		}
		refs := comparedRefs{typ: a.Type(), a: a.Pointer(), b: b.Pointer()}
		if refs.a == refs.b || compared[refs] {
			return true
		}
		compared[refs] = true
		switch a.Kind() {
		case reflect.Ptr:
			return sameStart(a.Elem(), b.Elem(), compared)
		case reflect.Map:
			iter := a.MapRange()
			for iter.Next() {
				v := b.MapIndex(iter.Key())
				if !v.IsValid() || !sameStart(iter.Value(), v, compared) {
					return false
				}
			}
			return true
		}
		return sameElements(a, b, compared)
	case reflect.Array:
		return sameElements(a, b, compared)
	case reflect.Struct:
		for i := 0; i < a.NumField(); i++ {
			if !sameStart(a.Field(i), b.Field(i), compared) {
				return false
			}
		}
		return true
	case reflect.Interface:
		if a.IsNil() || b.IsNil() {
			return a.IsNil() == b.IsNil()
		}
		return a.Elem().Type() == b.Elem().Type() && sameStart(a.Elem(), b.Elem(), compared)
	case reflect.Func, reflect.Chan, reflect.UnsafePointer:
		return a.Pointer() == b.Pointer()
	case reflect.Float32, reflect.Float64:
		return sameFloat(a.Float(), b.Float())
	case reflect.Complex64, reflect.Complex128:
		x, y := a.Complex(), b.Complex()
		return sameFloat(real(x), real(y)) && sameFloat(imag(x), imag(y))
	case reflect.Bool:
		return a.Bool() == b.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return a.Int() == b.Int()
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return a.Uint() == b.Uint()
	case reflect.String:
		return a.String() == b.String()
	}
	return false
}

// sameElements reports whether the arrays or slices a and b, of one type
// and one length, hold equal elements, as sameStart compares them.
func sameElements(a, b reflect.Value, compared map[comparedRefs]bool) bool {
	for i := 0; i < a.Len(); i++ {
		if !sameStart(a.Index(i), b.Index(i), compared) {
			return false
		}
	}
	return true
}

// sameFloat reports whether x and y are equal or both NaN.
func sameFloat(x, y float64) bool {
	return x == y || math.IsNaN(x) && math.IsNaN(y)
}

func (d *Decoder) castToAssignableValue(value reflect.Value, target reflect.Type, src ast.Node) (reflect.Value, error) {
	if target.Kind() != reflect.Ptr {
		if !value.Type().AssignableTo(target) {
			return reflect.Value{}, errors.ErrTypeMismatch(target, value.Type(), d.valueToken(src))
		}
		if value.Type() != target {
			// The value takes the type of the target, as a value that
			// the decoder decodes into the target has it. So a kept
			// string under an interface target has the kind of that
			// interface, as a map of interface keys checks it.
			held := reflect.New(target).Elem()
			held.Set(value)
			return held, nil
		}
		return value, nil
	}

	const maxAddrCount = 5

	for i := 0; i < maxAddrCount; i++ {
		if value.Type().AssignableTo(target) {
			break
		}
		if !value.CanAddr() {
			// The inner pointer of a pointer to a pointer needs a place.
			held := reflect.New(value.Type())
			held.Elem().Set(value)
			value = held
			continue
		}
		value = value.Addr()
	}
	if !value.Type().AssignableTo(target) {
		return reflect.Value{}, errors.ErrTypeMismatch(target, value.Type(), d.valueToken(src))
	}
	return value, nil
}

// takesKept reports whether a place of type typ takes value, the value that
// the decoder kept for an anchor, at an alias of the anchor. When the type of
// the place decodes itself, the place takes only a value that the unmarshaler
// of that type gave. A place of another type does not take a value of a type
// that decodes itself, unless the place has an interface type.
func (d *Decoder) takesKept(value reflect.Value, typ reflect.Type) bool {
	place, kept := baseType(typ), baseType(value.Type())
	if d.decodesItself(place) {
		// decodeValue keeps the place that it fills, which has an address.
		// nodeToValue does not call an unmarshaler, and a value from it does
		// not have an address.
		return kept == place && value.CanAddr()
	}
	return place.Kind() == reflect.Interface || !d.decodesItself(kept)
}

func (d *Decoder) createDecodedNewValue(
	ctx context.Context, typ reflect.Type, defaultVal reflect.Value, node ast.Node,
) (reflect.Value, error) {
	// start is the value that the place starts from. It is not valid until the
	// decoder makes that value.
	var start reflect.Value
	// unmarshals is set for an alias of a null under an anchor, in a place of
	// a type that decodes itself. The unmarshaler reads that null, as it does
	// at the anchor.
	unmarshals := false
	if node.Type() == ast.AliasType {
		aliasName := d.aliasKey(node.(*ast.AliasNode))
		if d.isOpen(ctx, aliasName) {
			// An alias inside the anchor that it names reads as null, as
			// nodeToValue reads it.
			d.openNulls++
			return d.createDecodedNewValue(ctx, typ, defaultVal, ast.Null(token.New("null", "null", node.GetToken().Position)))
		}
		if anchor := d.anchorNodeMap[aliasName]; anchor != nil {
			// A pointer to the type of the anchor's node points to the
			// node itself, not to the value that the decoder keeps,
			// unless the type decodes itself.
			if n, ok := d.pointedNode(typ, anchor); ok {
				return n, nil
			}
		}
		anyPlace := d.isAny(typ)
		value, _ := d.kept(aliasName, anyPlace)
		if value.IsValid() && d.takesKept(value, typ) {
			v, err := d.castToAssignableValue(value, typ, node)
			// A place that starts from another value than the place of
			// the anchor decodes the anchor again from its own start.
			var apart bool
			if err == nil {
				start, apart = d.startsApart(aliasName, typ, defaultVal, node)
			}
			if err == nil && !apart {
				// The alias takes the value and does not read the
				// anchor, so it reports the unknown fields of that read.
				// An any place takes a value that accepts every key.
				if d.resolveAlias == nil || !anyPlace {
					d.replayUnknown(aliasName)
				}
				if n, ok := d.pointedBelowAlias(typ, d.anchorNodeMap[aliasName]); ok {
					return n, nil
				}
				return v, nil
			}
		}
		anchor, exists := d.anchorNodeMap[aliasName]
		if exists {
			// The alias reads its anchor, so an alias inside reads as null.
			if d.aliasDepth == 0 {
				d.aliasEntry = node.(*ast.AliasNode)
			}
			// A resolver binds an alias inside its own anchor to a null of
			// the token of the alias, which no anchor holds.
			unmarshals = anchor != nil && anchor.Type() == ast.NullType &&
				anchor.GetToken() != node.(*ast.AliasNode).Start &&
				d.decodesItself(baseType(typ))
			node = anchor
			ctx = withAnchor(ctx, aliasName)
			d.aliasDepth++
			defer func() { d.aliasDepth-- }()
		}
	}
	// A null sets a pointer to nil, and leaves any other value at its
	// start. So does a node that reads as a null, or that leads to an
	// anchor on its own alias. A pointer to the type of the node points to
	// the node instead, as pointedNode finds it, and an [ast.Node]
	// interface holds the node.
	null := node.Type() == ast.NullType && !unmarshals
	anchors, ok := d.readsNull(ctx, typ, node)
	if !ok && d.resolveAlias == nil && d.readsOpenAlias(ctx, typ, node) &&
		(d.readsAliasTarget(reflect.Zero(typ), node) || CopiesNode(typ, node)) {
		// With a resolver, the decoder does not keep a value for an anchor
		// that read an open alias, as keeps reports. So only a decode without
		// a resolver walks the node again here. A value that takes a copy of
		// the node forgets the anchors too, because a later alias in a place
		// of another type reads the null.
		anchors, ok = d.ownAliasAnchors(node)
	}
	if ok {
		null = true
		// A later alias of each anchor reads the null from its node. It
		// takes neither a value that the decoder kept for an earlier
		// anchor of the same name nor the node of a later one.
		for _, anchor := range anchors {
			key := d.anchorKey(anchor)
			d.anchorNodeMap[key] = d.anchored(anchor)
			d.forget(key)
		}
	}
	if !null && d.readsOpenNull(ctx, typ, node) {
		// The node leads to an alias that reads as null, so the pointer
		// reads the null as nil. A decode of the value under the pointer
		// leaves that value at its start, and the pointer then points to
		// that start. A pointer to the [ast.Node] interface points to the
		// node instead.
		d.openNulls++
		return reflect.Zero(typ), nil
	}
	if null && !d.decodesItself(typ) {
		// An [ast.Node] interface holds the node under the anchors, as
		// decodeValue gives it at any other node.
		if typ == astNodeType {
			held := reflect.New(typ).Elem()
			held.Set(reflect.ValueOf(belowAnchors(node)))
			return held, nil
		}
		// A value of the type of the node takes a copy of the node, as
		// decodeStruct gives it at any other node.
		if n, ok := copiedNode(typ, node); ok {
			return n, nil
		}
	}
	newValue := start
	switch {
	case null && typ.Kind() == reflect.Ptr:
		newValue = reflect.New(typ).Elem()
	case !newValue.IsValid():
		newValue = d.startOf(typ, defaultVal, node)
	}
	if !null {
		// The place of an anchor records whether it held a value of its
		// own, as startsApart reads it.
		if node.Type() == ast.AnchorType || d.heldAnchor(node) != nil {
			_, held := heldTarget(typ, defaultVal)
			d.freshAnchor = !held
		}
		err := d.decodeValue(ctx, newValue, node)
		d.freshAnchor = false
		if err != nil {
			// decodeValue sets a place that reads through a tagged alias
			// to what this read decoded before the error.
			return newValue, err
		}
	}
	if n, ok := d.pointedNode(typ, node); ok {
		return n, nil
	}
	if !null {
		if n, ok := d.pointedBelowAlias(typ, node); ok {
			return n, nil
		}
	}
	return d.castToAssignableValue(newValue, typ, node)
}

// ownAliasAnchors returns the anchors of node above its content, and
// reports whether node leads, through its tags, anchors, and aliases, to an
// alias inside an anchor on the way. Every alias of such an anchor reads as
// null. An alias inside an anchor that only holds node does not count,
// because a later alias of node reads that anchor from outside.
func (d *Decoder) ownAliasAnchors(node ast.Node) ([]*ast.AnchorNode, bool) {
	var anchors []*ast.AnchorNode
	read := map[string]struct{}{}
	aliased := false
	for {
		switch n := node.(type) {
		case *ast.TagNode:
			node = n.Value
		case *ast.AnchorNode:
			read[d.anchorKey(n)] = struct{}{}
			if !aliased {
				anchors = append(anchors, n)
			}
			node = n.Value
		case *ast.AliasNode:
			key := d.aliasKey(n)
			if _, inRead := read[key]; inRead {
				return anchors, true
			}
			read[key] = struct{}{}
			aliased = true
			node = d.anchorNodeMap[key]
		default:
			return nil, false
		}
	}
}

// readsOpenNull reports whether a read of node into a pointer of type typ
// sets the pointer to nil. Such a node leads to an alias inside the
// anchor that it names, as readsOpenAlias reports it, and the pointer
// reads the alias as readsAliasTarget reports it. So a pointer to a type
// that decodes itself, or to the [ast.Node] interface, does not count.
func (d *Decoder) readsOpenNull(ctx context.Context, typ reflect.Type, node ast.Node) bool {
	return typ.Kind() == reflect.Ptr && d.readsAliasTarget(reflect.Zero(typ), node) &&
		d.readsOpenAlias(ctx, typ, node)
}

// readsOpenAlias reports whether a read of node into a value of type typ
// takes node as null. Such a node leads, through its tags, anchors, and
// aliases, to an alias inside the anchor that it names. The anchors that
// ctx opens count, and so does each anchor that the walk reads. A tag on
// the walk that reads a null as another value, such as "!!str", still
// applies to a scalar, or to a pointer to one. nodeToValue reads the tag
// of the alias for those. Only maps, structs, slices, and arrays, and
// pointers to them, read an alias under such a tag as null. When no tag on the
// walk reads a null as another value, every target reads the alias as null.
// Every tag then keeps the null, as keepsNull reports it, such as "!t" or
// "!!null". A converting tag earlier on the walk still applies after such a
// tag. A tag after a "!!null" tag does not apply, because a "!!null" tag does
// not read what is under it.
func (d *Decoder) readsOpenAlias(ctx context.Context, typ reflect.Type, node ast.Node) bool {
	if d.resolveAlias != nil {
		// Only a walk that loops, or that passes a collection, can lead
		// to an open anchor.
		switch d.endOf(node).node.(type) {
		case nil, *ast.MappingNode, *ast.MappingValueNode, *ast.SequenceNode:
		default:
			return false
		}
	}
	read := map[string]struct{}{}
	isOpen := func(key string) bool {
		_, inRead := read[key]
		return inRead || d.isOpen(ctx, key)
	}
	nulled, converted := false, false
	for {
		switch n := node.(type) {
		case *ast.TagNode:
			nulled = nulled || isNullTag(n)
			converted = converted || !nulled && !keepsNull(n)
			node = n.Value
		case *ast.AnchorNode:
			read[d.anchorKey(n)] = struct{}{}
			node = n.Value
		case *ast.AliasNode:
			key := d.aliasKey(n)
			if isOpen(key) {
				if !converted {
					return true
				}
				switch baseType(typ).Kind() {
				case reflect.Map, reflect.Struct, reflect.Slice, reflect.Array:
					return true
				}
				return false
			}
			read[key] = struct{}{}
			node = d.anchorNodeMap[key]
		default:
			return false
		}
	}
}

// readsNull reports whether a read of node into a value of type typ takes
// node as a null, and returns the anchors on the way. Such a node leads,
// through the "?" of an explicit key and through its anchors, tags, and
// aliases, to a null. A tag on the way still applies to a scalar, or to a
// pointer to one. So a tag that reads a null as another value, such as
// "!!str", gives that value there. Maps, structs, slices, and arrays, and
// pointers to them, read a tagged null as null. They read a tagged alias that
// reads as null the same way. A "!!str" or "!!binary" tag over a written null,
// as textOverWrittenNull reports it, is the exception. Every target reads that
// node by the text of the null, so the node is not a null. A "!!null" tag
// reads every scalar as null, so it also makes a null of a scalar with text,
// such as "!!null x". No tag after it on the way applies. A go-yaml node type,
// as isNodeType reports it, or a pointer to one, takes the node of such a
// scalar instead. A type that decodes itself, as decodesItself reports it, or
// a pointer to one, reads the text of a null under an anchor or a tag. A value
// of the [ast.Node] interface holds the tag of a tagged null, and a pointer to
// one points to an interface that holds it. So neither one takes a tagged null
// as a null. An alias inside the anchor that it names does not count, because
// readsOpenAlias reads it.
func (d *Decoder) readsNull(ctx context.Context, typ reflect.Type, node ast.Node) ([]*ast.AnchorNode, bool) {
	var (
		read    map[string]struct{}
		anchors []*ast.AnchorNode
	)
	tagged, nulled, converted := false, false, false
	if d.resolveAlias != nil {
		// A walk to a null does not pass an open anchor. The content of
		// an open anchor holds node, so a walk through that anchor loops
		// or ends at a collection.
		for {
			key, ok := node.(*ast.MappingKeyNode)
			if !ok {
				break
			}
			node = key.Value
		}
		end := d.endOf(node)
		_, null := end.node.(*ast.NullNode)
		if !null && !end.nulled {
			return nil, false
		}
		node, anchors = end.node, end.anchors
		tagged, nulled, converted = end.tagged, end.nulled, end.converted
	}
	base := baseType(typ)
	// scalar returns the result for node, a null or a scalar with text.
	scalar := func() ([]*ast.AnchorNode, bool) {
		if _, null := node.(*ast.NullNode); !null && (!nulled || isNodeType(base)) {
			return nil, false
		}
		if d.decodesItself(base) || base == astNodeType && tagged {
			return nil, false
		}
		switch base.Kind() {
		case reflect.Map, reflect.Struct, reflect.Slice, reflect.Array:
			return anchors, true
		}
		return anchors, !converted
	}
	for {
		switch n := node.(type) {
		case nil, *ast.MappingNode, *ast.MappingValueNode, *ast.SequenceNode:
			return nil, false
		case *ast.MappingKeyNode:
			node = n.Value
		case *ast.TagNode:
			if textOverWrittenNull(n) {
				return scalar()
			}
			tagged = true
			nulled = nulled || isNullTag(n)
			converted = converted || !nulled && !keepsNull(n)
			node = n.Value
		case *ast.AnchorNode:
			if read == nil {
				read = map[string]struct{}{}
			}
			read[d.anchorKey(n)] = struct{}{}
			anchors = append(anchors, n)
			node = n.Value
		case *ast.AliasNode:
			key := d.aliasKey(n)
			if _, inRead := read[key]; inRead || d.isOpen(ctx, key) {
				return nil, false
			}
			if read == nil {
				read = map[string]struct{}{}
			}
			read[key] = struct{}{}
			node = d.anchorNodeMap[key]
		default:
			return scalar()
		}
	}
}

var (
	timeType       = reflect.TypeFor[time.Time]()
	durationType   = reflect.TypeFor[time.Duration]()
	anchorNodeType = reflect.TypeFor[ast.AnchorNode]()
)

// decodesItself reports whether a value of type typ decodes itself
// through an unmarshaler. The decoder reads a [time.Time] and a
// [time.Duration] itself, and that read refuses a null. So neither type
// counts, unless a custom unmarshaler of the decoder reads it. Without
// such an unmarshaler, a [time.Time] reads a null, or an alias inside the
// anchor that it names, as a struct does, and a [time.Duration] as an
// integer does.
func (d *Decoder) decodesItself(typ reflect.Type) bool {
	if (typ == timeType || typ == durationType) && !d.existsTypeInCustomUnmarshalerMap(reflect.PointerTo(typ)) {
		return false
	}
	return d.canDecodeByUnmarshaler(reflect.New(typ).Elem())
}

// ReadsNull reports whether a decode reads node, a value or a key below
// the document, as a null in a value of type typ. Such a read sets a
// pointer to nil, and it leaves any other value at its start. A value that
// takes a copy of the node, as [CopiesNode] reports it, does not read a
// null, unless its type decodes itself. Nor does an [ast.Node], which
// holds the node. A pointer does not read a null when pointedNode finds a
// node for it. A pointer to an [ast.Node] reads only a null without a tag
// as a null, because it points to an interface that holds any tag. The node
// can be a null, or a node that leads to one through the "?" of an
// explicit key and through its anchors, tags, and aliases. A scalar with
// text under a "!!null" tag is a null too, unless typ is a go-yaml node
// type or a pointer to one, which gets the node of the scalar. A pointer
// also reads an alias inside the anchor that it names as null, unless it
// points to a type that decodes itself or to the [ast.Node] interface. A
// value that is not a pointer reads such an alias as null too, unless it is
// an [ast.Node] or a type that decodes itself. So node can also be the root
// of a decode. A decoder that has not decoded yet first reads its options
// and its references with ctx, so an alias can lead to an anchor that the
// document sets before node. The decode of a map hands a key of a type
// that decodes itself to its unmarshaler instead, a null included.
func (d *Decoder) ReadsNull(ctx context.Context, typ reflect.Type, node ast.Node) bool {
	if !d.isInitialized() {
		if err := d.decodeInit(ctx); err != nil {
			return false
		}
	}
	d.noteHolders(node)
	if typ == astNodeType && !d.decodesItself(typ) {
		return false
	}
	if typ.Kind() == reflect.Ptr {
		// createDecodedNewValue looks behind the first alias for the node
		// that the pointer points to.
		if _, ok := d.pointedNode(typ, d.readNode(node)); ok {
			return false
		}
	} else if !d.decodesItself(typ) && CopiesNode(typ, d.aliased(node)) {
		return false
	}
	if node.Type() == ast.NullType || d.readsOpenNull(ctx, typ, node) {
		return true
	}
	// niceyaml: a value that is not a pointer reads an alias inside the
	// anchor that it names as null too, as readsOpenAlias reports it.
	if typ.Kind() != reflect.Ptr && !d.decodesItself(typ) &&
		d.readsOpenAlias(ctx, typ, node) {
		return true
	}
	_, null := d.readsNull(ctx, typ, node)
	return null
}

// readNode returns the node that a place at node reads: the value of an
// explicit key, and the node that an alias of either one reads. It returns
// an alias without an anchor as it is.
func (d *Decoder) readNode(node ast.Node) ast.Node {
	for {
		key, ok := node.(*ast.MappingKeyNode)
		if !ok {
			break
		}
		node = key.Value
	}
	if alias, ok := node.(*ast.AliasNode); ok {
		if anchor := d.anchorNodeMap[d.aliasKey(alias)]; anchor != nil {
			return anchor
		}
	}
	return node
}

// aliased returns the node that node leads to through the "?" of an
// explicit key and through its anchors and aliases. It returns nil when they
// do not lead to a node, or when they lead back to an alias on the way.
func (d *Decoder) aliased(node ast.Node) ast.Node {
	read := map[*ast.AliasNode]bool{}
	for {
		switch n := node.(type) {
		case *ast.MappingKeyNode:
			node = n.Value
		case *ast.AnchorNode:
			node = n.Value
		case *ast.AliasNode:
			if read[n] {
				return nil
			}
			read[n] = true
			node = d.anchorNodeMap[d.aliasKey(n)]
		default:
			return node
		}
	}
}

// writtenText returns the text of a number, a boolean, or a written null
// under the anchors of node, as the document writes it. The parser types a
// plain scalar by its text before the decoder reads its tag. So a "!!str"
// or a "!!binary" tag reads such a scalar by this text, such as "0x1" or
// "~", and not by its value, such as 1 or nil. The null that the parser puts
// where the document does not write a value does not have a text, so
// writtenText reports false for it. YAML refuses a tag on an alias, so
// writtenText does not follow one.
func writtenText(node ast.Node) (string, bool) {
	for {
		switch n := node.(type) {
		case *ast.AnchorNode:
			node = n.Value
		case *ast.NullNode:
			if !writtenNull(n) {
				return "", false
			}
			return n.Token.Value, true
		case *ast.IntegerNode, *ast.FloatNode, *ast.BoolNode,
			*ast.InfinityNode, *ast.NanNode:
			tk := n.GetToken()
			if tk == nil {
				return "", false
			}
			return tk.Value, true
		default:
			return "", false
		}
	}
}

// writtenNull reports whether node is a null that the document writes,
// such as "null" or "~". The parser marks the null that it puts where the
// document does not write a value, as in "k: !!str", with
// [token.ImplicitNullType].
func writtenNull(node *ast.NullNode) bool {
	return node.Token != nil && node.Token.Type != token.ImplicitNullType
}

// textOverWrittenNull reports whether tag is the "!!str" or the
// "!!binary" tag of the YAML core schema over a written null, under the
// anchors of the value of tag. Such a tag reads the null by its text, as
// writtenText returns it. So every target reads that node as a scalar with
// text, and a mapping, a sequence, or a struct refuses it as it refuses
// "!!str ''" or "!!binary ''".
func textOverWrittenNull(tag *ast.TagNode) bool {
	if tag.Directive != nil && !yamlscan.CoreDirective(tag) {
		return false
	}
	switch yamlscan.NodeTag(tag) {
	case token.StringTag, token.BinaryTag:
	default:
		return false
	}
	node := tag.Value
	for {
		switch n := node.(type) {
		case *ast.AnchorNode:
			node = n.Value
		case *ast.NullNode:
			return writtenNull(n)
		default:
			return false
		}
	}
}

// collectionType returns the type of the value that a decode into an
// interface reads from node, and true, when node holds a mapping or a
// sequence under its anchors and its tags. It follows each alias to the
// node of its anchor. It reports false at an alias of an anchor that the
// decoder does not hold, and at an alias that the walk has followed already.
// It also reports false at an alias of an anchor that ctx has entered,
// because the decoder reads that alias as null. YAML defines "!!str",
// "!!binary", and "!!null" as scalar tags, so the decoder refuses a
// collection under each of them. The walk looks at the nodes and not at
// the decoded value, so "!!str" still reads the bytes of a "!!binary"
// scalar.
func (d *Decoder) collectionType(ctx context.Context, node ast.Node) (reflect.Type, bool) {
	var typ reflect.Type
	switch d.endOf(node).node.(type) {
	case *ast.MappingNode, *ast.MappingValueNode:
		typ = reflect.TypeOf(map[string]any(nil))
	case *ast.SequenceNode:
		typ = reflect.TypeOf([]any(nil))
	default:
		return nil, false
	}
	if d.passesOpenAnchor(ctx, node) {
		return nil, false
	}
	return typ, true
}

// passesOpenAnchor reports whether node leads to a mapping or a sequence
// through an open anchor. The way there passes tags, anchors, and aliases, and
// the last alias on it names an anchor that ctx has entered. The decoder reads
// such an alias as null and not as the collection. The decoder enters each
// anchor that it reads a collection through. So with a resolver, when ctx has
// entered the anchor of any alias on the way, it has entered the anchor of the
// last one. Without a resolver, a later anchor can take the name of an open
// anchor and lead to another collection. passesOpenAnchor then reports false,
// so the tag refuses that collection. It also reports false for a node that
// leads anywhere else, such as to a scalar or back to an alias on the way.
func (d *Decoder) passesOpenAnchor(ctx context.Context, node ast.Node) bool {
	end := d.endOf(node)
	switch end.node.(type) {
	case *ast.MappingNode, *ast.MappingValueNode, *ast.SequenceNode:
		return end.last != "" && d.isOpen(ctx, end.last)
	}
	return false
}

// nodeEnd is a result of endOf.
type nodeEnd struct {
	// node is the node that the walk ends at. It is nil when the walk
	// loops, and at an alias of an anchor that the decoder does not hold.
	node ast.Node
	// tagged reports a tag on the walk, and nulled a "!!null" tag.
	// converted reports a tag on the walk that does not keep a null, as
	// keepsNull reports it. A tag after a "!!null" tag does not count,
	// because the decoder does not read what is under a "!!null" tag.
	tagged, nulled, converted bool
	// last is the key of the last alias on the walk, as aliasKey returns
	// it. It is empty when the walk does not reach an alias.
	last string
	// anchors holds the anchors on the walk, in the order of the walk.
	anchors []*ast.AnchorNode
}

// endOf follows node through its tags, its anchors, and its aliases to the
// first other node. It ends at a "!!str" or "!!binary" tag over a written
// null, as textOverWrittenNull reports it, because every target reads that
// tag by the text of the null.
//
// niceyaml: under ResolveAlias, the node that an alias reads does not
// depend on the place of the alias. So the walk from that node always
// ends the same way, and the decoder keeps the result for each node that
// a walk reached through an alias. A later walk stops at such a node.
// collectionType, readsNull, and readsOpenAlias all read these results. So
// their walks of a chain of n aliases under tags, as in
// "a1: &a1 !!str *a0", take time that grows with n and not with the
// square of n. The decoder also keeps each result without a node, so a
// later walk of a loop stops too. The walk passes an alias of an anchor
// that the decoder is reading, as it passes any other alias.
// passesOpenAnchor and readsOpenAlias find such an alias in the context of
// a read. passesOpenAnchor reads the last alias of the walk from the result,
// so it does not walk the chain again. Without a resolver, a later anchor can
// take the name of an alias, so endOf does not keep the result.
func (d *Decoder) endOf(node ast.Node) nodeEnd {
	// part is the walk from one node to the next alias. The walk has a
	// part for node, and one for each node that it reaches through an
	// alias. The key of a part is the key of the alias that ends it.
	type part struct {
		start                     ast.Node
		key                       string
		tagged, nulled, converted bool
		anchors                   []*ast.AnchorNode
	}
	parts := []part{{start: node}}
	followed := map[*ast.AliasNode]bool{}
	var end nodeEnd
walk:
	for {
		p := &parts[len(parts)-1]
		switch n := node.(type) {
		case *ast.TagNode:
			if textOverWrittenNull(n) {
				end.node = n
				break walk
			}
			p.tagged = true
			p.nulled = p.nulled || isNullTag(n)
			p.converted = p.converted || !p.nulled && !keepsNull(n)
			node = n.Value
		case *ast.AnchorNode:
			p.anchors = append(p.anchors, n)
			node = n.Value
		case *ast.AliasNode:
			if followed[n] {
				break walk
			}
			followed[n] = true
			p.key = d.aliasKey(n)
			node = d.anchorNodeMap[p.key]
			if node == nil {
				break walk
			}
			if kept, ok := d.ends[node]; ok {
				end = kept
				break walk
			}
			parts = append(parts, part{start: node})
		default:
			end.node = n
			break walk
		}
	}
	for i, p := range slices.Backward(parts) {
		end.tagged = end.tagged || p.tagged
		end.converted = !p.nulled && end.converted || p.converted
		end.nulled = end.nulled || p.nulled
		end.anchors = slices.Concat(p.anchors, end.anchors)
		if end.last == "" {
			end.last = p.key
		}
		if i > 0 && d.resolveAlias != nil {
			if d.ends == nil {
				d.ends = map[ast.Node]nodeEnd{}
			}
			d.ends[p.start] = end
		}
	}
	return end
}

// keepsNull reports whether tag reads a null under it as a null, as
// nodeToValue reads it. A tag that reads a scalar as a string, a number,
// a boolean, binary data, or a time does not. Nor does a "!!" tag of a
// %TAG directive with a custom prefix, which reads a null as "".
func keepsNull(tag *ast.TagNode) bool {
	if tag.Directive != nil && !yamlscan.CoreDirective(tag) {
		return false
	}
	switch yamlscan.NodeTag(tag) {
	case token.TimestampTag, token.IntegerTag, token.FloatTag,
		token.BinaryTag, token.BooleanTag, token.StringTag:
		return false
	}
	return true
}

// isNullTag reports whether tag is the "!!null" tag of the YAML core
// schema. The decoder reads each scalar under it as null.
func isNullTag(tag *ast.TagNode) bool {
	return (tag.Directive == nil || yamlscan.CoreDirective(tag)) &&
		yamlscan.NodeTag(tag) == token.NullTag
}

// underNullTag reports whether node holds its content under a "!!null" tag,
// as isNullTag reports it.
func underNullTag(node ast.Node) bool {
	for {
		switch n := node.(type) {
		case *ast.TagNode:
			if isNullTag(n) {
				return true
			}
			node = n.Value
		case *ast.AnchorNode:
			node = n.Value
		default:
			return false
		}
	}
}

// pointedNode returns node, or the value of the anchors and tags around
// node, when typ is a pointer to the type of that node. A pointer to the
// type of the node points to the node itself, and decodeStruct copies the
// node into a value of the type. A type that decodes itself, as
// decodesItself reports it, does not take the node, so pointedNode reports
// false for a pointer to one. The pointer then points to the value that the
// unmarshaler made. For the mapping that decodeStruct builds for an inline
// field, pointedNode looks at the node that the struct decodes from, as
// written returns it.
func (d *Decoder) pointedNode(typ reflect.Type, node ast.Node) (reflect.Value, bool) {
	node = d.written(node)
	for {
		if reflect.TypeOf(node) == typ {
			if d.decodesItself(typ.Elem()) {
				return reflect.Value{}, false
			}
			return reflect.ValueOf(node), true
		}
		switch n := node.(type) {
		case *ast.AnchorNode:
			node = n.Value
		case *ast.TagNode:
			node = n.Value
		default:
			return reflect.Value{}, false
		}
	}
}

// pointedBelowAlias returns the node that a pointer of type typ, a pointer
// to a go-yaml node type, points to when an alias lies below the anchors and
// tags of node. That is the node that pointedNode finds in the anchor of the
// alias, or in the anchor of a later alias of the chain. So the pointer
// points to the node of the document, as it does at an alias without a tag,
// and not to the copy that a decode of the value makes. pointedBelowAlias
// reports false without a resolver. A later anchor can then take the name of
// an alias in the chain, and with it the place of the anchor that the alias
// read. Call it only after a decode of node succeeded and gave a value other
// than a null, because the chain of aliases then ends. The chain of a type
// that decodes itself can lead back to itself, because the null checks do not
// cover such a type. So pointedBelowAlias reports false for that type before
// it follows the chain.
func (d *Decoder) pointedBelowAlias(typ reflect.Type, node ast.Node) (reflect.Value, bool) {
	if d.resolveAlias == nil || typ.Kind() != reflect.Ptr ||
		!isNodeType(typ.Elem()) || d.decodesItself(typ.Elem()) {
		return reflect.Value{}, false
	}
	for {
		alias, ok := nodeContent(node).(*ast.AliasNode)
		if !ok {
			return reflect.Value{}, false
		}
		node = d.anchorNodeMap[d.aliasKey(alias)]
		if n, ok := d.pointedNode(typ, node); ok {
			return n, true
		}
	}
}

// setAnchorNode sets dst, an [ast.AnchorNode] or a pointer to one, to a copy
// of anchor or to a pointer to anchor. A pointer to a pointer reaches anchor
// through new pointers.
func setAnchorNode(dst reflect.Value, anchor *ast.AnchorNode) {
	for dst.Kind() == reflect.Ptr && dst.Type().Elem().Kind() == reflect.Ptr {
		dst.Set(reflect.New(dst.Type().Elem()))
		dst = dst.Elem()
	}
	if dst.Kind() == reflect.Ptr {
		dst.Set(reflect.ValueOf(anchor))
		return
	}
	dst.Set(reflect.ValueOf(anchor).Elem())
}

// belowAnchors returns the node under the anchors of node.
func belowAnchors(node ast.Node) ast.Node {
	for {
		anchor, ok := node.(*ast.AnchorNode)
		if !ok {
			return node
		}
		node = anchor.Value
	}
}

// copiedNode returns a copy of node, or of the value of the anchor node,
// when typ is the type of that node. It does not look under a tag, so an
// [ast.NullNode] does not take a null under a tag.
func copiedNode(typ reflect.Type, node ast.Node) (reflect.Value, bool) {
	v := reflect.ValueOf(belowAnchors(node))
	if v.Kind() != reflect.Ptr || v.IsNil() || v.Type().Elem() != typ {
		return reflect.Value{}, false
	}
	n := reflect.New(typ).Elem()
	n.Set(v.Elem())
	return n, true
}

// CopiesNode reports whether a decode of node into a value of type typ
// gives the value a copy of node. It does when typ is the type of node, such
// as [ast.TagNode] for a node with a tag. For an anchor, the decode copies
// the value of the anchor. CopiesNode reports false for an [ast.AnchorNode],
// which takes a copy of an anchor whose content does not read as a null.
// CopiesNode does not follow an alias, and it does not know the custom
// unmarshalers of a decoder. It also does not look under a tag, where a
// decode copies only a node that does not read as a null.
func CopiesNode(typ reflect.Type, node ast.Node) bool {
	_, ok := copiedNode(typ, node)
	return ok
}

// isNodeType reports whether typ is a node type of the go-yaml ast package,
// such as [ast.MappingNode]. A pointer to such a type implements [ast.Node].
// Other types of the package, such as [ast.File], do not count.
func isNodeType(typ reflect.Type) bool {
	return typ.PkgPath() == anchorNodeType.PkgPath() && reflect.PointerTo(typ).Implements(astNodeType)
}

// refusesNode returns the error for a value of type typ at node when typ is
// a go-yaml node type, as isNodeType reports it. The error names typ as the
// expected node type. A node type does not name its Go fields in the
// document, so a read of the entries of a mapping leaves such a value at its
// start and drops the mapping. Call refusesNode only for a value that does
// not take a copy of the node, as pointedNode finds it. An alias without an
// anchor keeps the error of getMapNode. refusesNode returns nil for any
// other type.
func (d *Decoder) refusesNode(typ reflect.Type, node ast.Node) error {
	if !isNodeType(typ) {
		return nil
	}
	want := reflect.New(typ).Interface().(ast.Node).Type()
	switch got := d.endOf(node).node.(type) {
	case *ast.MappingNode, *ast.MappingValueNode:
		return errors.ErrUnexpectedNodeType(got.Type(), want, d.valueToken(node))
	}
	_, err := d.getMapNode(node, false)
	var unexpected *errors.UnexpectedNodeTypeError
	if errors.As(err, &unexpected) {
		unexpected.Expected = want
	}
	return err
}

// readAliasedAnchor reads node, the content of the anchor with the key key
// that an alias reads, as nodeToValue reads the alias. The alias reads its
// anchor, so an alias inside reads as null.
//
// With a resolver from [ResolveAlias], the key names one node. The decoder
// keeps the value under the rule of [Decoder.keeps], as it keeps the value
// of an anchor that it reads into an any value. Each later any place at an
// alias of the anchor takes the value and does not read the anchor again.
// A place of another type does not take it, as kept describes. The decoder
// thus treats an anchor outside the node that it decodes as one inside.
// Without a resolver, the key is a name that a later anchor can take, so the
// decoder does not keep the value.
func (d *Decoder) readAliasedAnchor(ctx context.Context, key string, node ast.Node) (any, error) {
	d.aliasDepth++
	defer func() { d.aliasDepth-- }()
	mark := d.openNulls
	v, err := d.nodeToValue(withAnchor(ctx, key), node)
	if err != nil {
		return nil, err
	}
	if d.resolveAlias != nil && d.keeps(mark) {
		d.keepAny(key, reflect.ValueOf(v), placeStart{})
	}
	return v, nil
}

// keyToNodeMap reads the entries of node. The result holds each entry by its
// key, as nodeFill.key returns it. It holds the context for the read of each
// entry by the value node of that entry. The decoder reads the entries that a
// merge key brings in inside the anchor of the merge. It reads each entry of a
// mapping built for an inline field in the context that entryContext returns.
//
// A key of a mapping wins over a key that a merge key of the mapping brings
// in. A key of an earlier mapping of a merge wins over a key of a later one,
// as mergeParts describes. Only a key that two entries of one mapping set is a
// duplicate key, as in a decode into a map. A key that a merge key brings in
// does not duplicate a key of the mapping that holds the merge key, or a key
// of another mapping of the merge.
//
// A struct field reads only a key that reads as a string. Every other key
// is one that no field declares.
func (d *Decoder) keyToNodeMap(ctx context.Context, node ast.Node, ignoreMergeKey bool) (*nodeFill, error) {
	f := &nodeFill{
		nodes:          map[any]*ast.MappingValueNode{},
		ctxs:           map[ast.Node]context.Context{},
		ignoreMergeKey: ignoreMergeKey,
	}
	if err := d.fillNodeMap(ctx, node, f, 0); err != nil {
		return nil, err
	}
	return f, nil
}

// nodeFill holds the state of one keyToNodeMap read. The decoder writes
// the nodes of each mapping that a merge key brings in straight into
// nodes, under a number from fill, as setToMapValue does. So a key that a
// chain of merges brings in costs the same however long the chain grows.
type nodeFill struct {
	nodes map[any]*ast.MappingValueNode
	ctxs  map[ast.Node]context.Context
	fill  mapFill[any]
	// texts counts, for each unmatchedKey with an n of 0, the keys with its
	// text in its mapping.
	texts          map[unmatchedKey]int
	ignoreMergeKey bool
}

// unmatchedKey stands in a nodeFill for a key that might not equal the same
// key of a Go map: a collection, binary data, a NaN, or a timestamp with
// a zone offset. Two reads of such a timestamp can give two values that
// differ, because each holds a pointer to a zone of its own. The text names
// the value of the key, and num numbers the mapping that holds the key, as
// [mapFill] numbers it. N counts the earlier keys with that text in that
// mapping. So each such key keeps an entry of its own. The mapping that
// decodeStruct builds for an inline field gives a key the same unmatchedKey as
// the mapping that it comes from. It does so although the two reads can meet
// the merged mappings in another order.
type unmatchedKey struct {
	text string
	num  int
	n    int
}

// key returns the key of nodes for value, the value of the key of an entry
// of the mapping that num numbers. That is value itself, or an unmatchedKey.
func (f *nodeFill) key(value any, num int) any {
	at, zoned := value.(time.Time)
	zoned = zoned && at.Location() != time.UTC
	if !zoned && isComparable(value) && value == value { //nolint:gocritic,staticcheck // A NaN differs from itself.
		return value
	}
	key := unmatchedKey{text: fmt.Sprint(value), num: num}
	n := f.texts[key]
	if f.texts == nil {
		f.texts = map[unmatchedKey]int{}
	}
	f.texts[key]++
	key.n = n
	return key
}

// inDocumentOrder returns the keys of nodes in the order of their values in
// the document. Values at one offset, such as those of two documents, take
// the order of the texts of their keys.
func (f *nodeFill) inDocumentOrder() []any {
	return slices.SortedFunc(maps.Keys(f.nodes), func(a, b any) int {
		if c := cmp.Compare(nodeOffset(f.nodes[a].Value), nodeOffset(f.nodes[b].Value)); c != 0 {
			return c
		}
		return compareKeys(a, b)
	})
}

// compareKeys orders two keys from nodeFill.key by their texts.
func compareKeys(a, b any) int {
	return cmp.Or(
		cmp.Compare(fmt.Sprint(a), fmt.Sprint(b)),
		cmp.Compare(fmt.Sprintf("%T", a), fmt.Sprintf("%T", b)),
	)
}

// fillNodeMap writes the nodes of the entries of node into f. Node belongs
// to the mapping that num numbers in f.fill.
func (d *Decoder) fillNodeMap(ctx context.Context, node ast.Node, f *nodeFill, num int) error {
	d.stepIn()
	defer d.stepOut()
	if d.isExceededMaxDepth() {
		return ErrExceededMaxDepth
	}

	mapNode, err := d.getMapNode(node, false)
	if err != nil {
		return err
	}
	keyMap := map[ownKey[any]]struct{}{}
	mapIter := mapNode.MapRange()
	for i := 0; mapIter.Next(); i++ {
		keyNode := mapIter.Key()
		if keyNode.IsMergeKey() {
			if f.ignoreMergeKey {
				continue
			}
			value := mapIter.Value()
			parts, err := d.mergeParts(ctx, value)
			if err != nil {
				return err
			}
			for _, part := range parts {
				if err := d.fillNodeMap(part.ctx, part.node.(ast.Node), f, f.fill.newPart()); err != nil {
					return err
				}
			}
			continue
		}
		entry := mapIter.KeyValue()
		entryCtx := entryContext(ctx, entry.Value)
		keyVal, err := d.nodeToValue(entryCtx, keyNode)
		if err != nil {
			return err
		}
		num := d.partOf(node, i, num)
		if err := d.validateDuplicateKey(keyMap, num, keyVal, keyNode); err != nil {
			step := d.keyStep(entryCtx, keyNodeOf(keyNode))
			step.IsKey, step.Node = true, keyNodeOf(keyNode)
			return d.located(err, step)
		}
		key := f.key(keyVal, num)
		if _, held := f.nodes[key]; f.fill.takes(key, num, held) {
			f.nodes[key] = entry
		}
		f.ctxs[entry.Value] = entryCtx
	}
	return nil
}

// readsFieldsByKey reports whether the decoder reads each Go field of a
// value of type typ from the key of a mapping that names the field. It
// reports false for a type that is not a struct. It also reports false for
// a go-yaml node type, as isNodeType reports it, and for a type that
// decodes itself, as decodesItself reports it. The keys of a mapping do not
// name the Go fields of such a type.
func (d *Decoder) readsFieldsByKey(typ reflect.Type) bool {
	return typ.Kind() == reflect.Struct && !isNodeType(typ) && !d.decodesItself(typ)
}

// namesInlineField reports whether fieldMap names a field of the inline
// struct that typ reaches through its pointers, so that
// setDefaultValueIfConflicted sets that field. It reports false for a type
// whose fields the decoder does not read by key, as readsFieldsByKey
// reports it. It ignores a field that is itself inline.
func (d *Decoder) namesInlineField(typ reflect.Type, fieldMap StructFieldMap) bool {
	typ = baseType(typ)
	if !d.readsFieldsByKey(typ) {
		return false
	}
	embeddedStructFieldMap, err := structFieldMap(typ)
	if err != nil {
		return false
	}
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		if isIgnoredStructField(field) {
			continue
		}
		structField := embeddedStructFieldMap[field.Name]
		if !structField.IsInline && fieldMap.isIncludedRenderName(structField.RenderName) {
			return true
		}
	}
	return false
}

// setDefaultValueIfConflicted sets each field of v, the struct of an inline
// field, that fieldMap names too. The field takes its value from start, or
// zero without one. A value whose fields the decoder does not read by key,
// as readsFieldsByKey reports it, keeps every field. Such a value can point
// to a node of the document, or hold what its unmarshaler stored. A field
// that is itself inline keeps its value too, because it does not read a key
// of its own name.
func (d *Decoder) setDefaultValueIfConflicted(v reflect.Value, fieldMap StructFieldMap, start reflect.Value) error {
	for v.Type().Kind() == reflect.Ptr {
		v = v.Elem()
	}
	typ := v.Type()
	if !d.readsFieldsByKey(typ) {
		return nil
	}
	embeddedStructFieldMap, err := structFieldMap(typ)
	if err != nil {
		return err
	}
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		if isIgnoredStructField(field) {
			continue
		}
		structField := embeddedStructFieldMap[field.Name]
		if structField.IsInline || !fieldMap.isIncludedRenderName(structField.RenderName) {
			continue
		}
		// if declared same key name, set default value
		fieldValue := v.Field(i)
		if !fieldValue.CanSet() {
			continue
		}
		// Under StartValue, the field keeps the value it started from.
		if d.startValue != nil && start.IsValid() && start.Type() == typ {
			fieldValue.Set(start.Field(i))
			continue
		}
		fieldValue.Set(reflect.Zero(fieldValue.Type()))
	}
	return nil
}

func (d *Decoder) castToTime(ctx context.Context, src ast.Node) (time.Time, error) {
	if src == nil {
		return time.Time{}, nil
	}
	v, err := d.nodeToValue(ctx, src)
	if err != nil {
		return time.Time{}, err
	}
	if t, ok := v.(time.Time); ok {
		return t, nil
	}
	s, ok := v.(string)
	if !ok {
		return time.Time{}, errors.ErrTypeMismatch(reflect.TypeOf(time.Time{}), reflect.TypeOf(v), d.valueToken(src))
	}
	if t, ok := yamlscan.ParseTimestamp(s); ok {
		return t, nil
	}
	return time.Time{}, errors.ErrTypeMismatch(reflect.TypeOf(time.Time{}), reflect.TypeOf(v), d.valueToken(src))
}

func (d *Decoder) decodeTime(ctx context.Context, dst reflect.Value, src ast.Node) error {
	t, err := d.castToTime(ctx, src)
	if err != nil {
		return err
	}
	dst.Set(reflect.ValueOf(t))
	return nil
}

func (d *Decoder) castToDuration(ctx context.Context, src ast.Node) (time.Duration, error) {
	if src == nil {
		return 0, nil
	}
	v, err := d.nodeToValue(ctx, src)
	if err != nil {
		return 0, err
	}
	if t, ok := v.(time.Duration); ok {
		return t, nil
	}
	s, ok := v.(string)
	if !ok {
		return 0, errors.ErrTypeMismatch(reflect.TypeOf(time.Duration(0)), reflect.TypeOf(v), d.valueToken(src))
	}
	t, err := time.ParseDuration(s)
	if err != nil {
		return 0, err
	}
	return t, nil
}

func (d *Decoder) decodeDuration(ctx context.Context, dst reflect.Value, src ast.Node) error {
	t, err := d.castToDuration(ctx, src)
	if err != nil {
		return err
	}
	dst.Set(reflect.ValueOf(t))
	return nil
}

// getMergeAlias returns the alias that a "<<" key of src names, or nil. It
// supports a single alias only.
func (d *Decoder) getMergeAlias(src ast.Node) *ast.AliasNode {
	mapNode, err := d.getMapNode(src, true)
	if err != nil {
		return nil
	}
	mapIter := mapNode.MapRange()
	for mapIter.Next() {
		key := mapIter.Key()
		value := mapIter.Value()
		if key.IsMergeKey() && value.Type() == ast.AliasType {
			return value.(*ast.AliasNode)
		}
	}
	return nil
}

func (d *Decoder) decodeStruct(ctx context.Context, dst reflect.Value, src ast.Node) error {
	if src == nil {
		return nil
	}
	d.stepIn()
	defer d.stepOut()
	if d.isExceededMaxDepth() {
		return ErrExceededMaxDepth
	}

	structType := dst.Type()
	if n, ok := d.pointedNode(reflect.PointerTo(structType), src); ok {
		// A value of a node type takes a copy of the node that a pointer
		// to the type points to, also when the node is under a tag.
		dst.Set(n.Elem())
		return nil
	}
	if err := d.refusesNode(structType, src); err != nil {
		return err
	}
	structFieldMap, err := structFieldMap(structType)
	if err != nil {
		return err
	}
	// An inline alias field reads only a "<<" key that names a single alias,
	// so the other fields read the content of any other "<<" key. The mapping
	// that decodeStruct builds for an inline field holds the entries of the
	// merges and not the "<<" keys, so the alias comes from the node that
	// the outer struct decodes from.
	mergeAlias := d.getMergeAlias(d.written(src))
	ignoreMergeKey := mergeAlias != nil && structFieldMap.hasMergeProperty()
	entries := src
	if ignoreMergeKey {
		// Only the written node tells its own entries from the merged ones.
		entries = d.written(src)
	}
	read, err := d.keyToNodeMap(ctx, entries, ignoreMergeKey)
	if err != nil {
		return err
	}
	keyToNodeMap, valueCtxs := read.nodes, read.ctxs
	var unknownFields map[any]ast.Node
	if d.disallowUnknownField {
		unknownFields = make(map[any]ast.Node, len(keyToNodeMap))
		for key, entry := range keyToNodeMap {
			unknownFields[key] = entry.Key
		}
	}

	var found []error

	for i := 0; i < structType.NumField(); i++ {
		field := structType.Field(i)
		if isIgnoredStructField(field) {
			continue
		}
		structField := structFieldMap[field.Name]
		if structField.IsInline {
			fieldValue := dst.FieldByName(field.Name)
			if !fieldValue.CanSet() {
				return fmt.Errorf("cannot set embedded type as unexported field %s.%s", field.PkgPath, field.Name)
			}
			if structField.IsAutoAlias {
				if mergeAlias != nil {
					if d.disallowUnknownField {
						// The read of the anchor reports each key of the
						// anchor that the field does not declare. A key of
						// the mapping itself or of another merge remains.
						entry := ast.MappingValue(nil, ast.MergeKey(nil), mergeAlias)
						anchor, err := d.keyToNodeMap(ctx, entry, false)
						if err != nil {
							return err
						}
						merged := make(map[*ast.MappingValueNode]bool, len(anchor.nodes))
						for _, node := range anchor.nodes {
							merged[node] = true
						}
						maps.DeleteFunc(unknownFields, func(key any, _ ast.Node) bool {
							return merged[keyToNodeMap[key]]
						})
					}
					// The field reads the anchor as a field at a plain
					// alias of the anchor does. So the entries of the
					// anchor do not take the contexts that they have as
					// entries of the mapping of an inline field.
					value, err := d.below(withEntryContexts(ctx, nil), Step{Merge: true}, fieldValue.Type(), fieldValue, mergeAlias)
					if err != nil {
						d.noteField(&found, err, structType.Name(), field.Name, true)
						continue
					}
					fieldValue.Set(value)
				}
				continue
			}
			if fieldValue.Type().Kind() == reflect.Ptr && src.Type() == ast.NullType {
				// set nil value to pointer
				fieldValue.Set(reflect.Zero(fieldValue.Type()))
				continue
			}
			// The mapping holds the entries of the document, so a map reads
			// the nodes of their keys, and a rejection of a key has a token.
			// The entries keep the order of the document, so each decode
			// reads them, and finds their errors, in the same order.
			mapNode := ast.Mapping(nil, false)
			var parts []int
			for _, k := range read.inDocumentOrder() {
				mapNode.Values = append(mapNode.Values, keyToNodeMap[k])
				if len(read.fill.from) != 0 {
					parts = append(parts, read.fill.from[k])
				}
			}
			// A field that the struct names too keeps the value that the
			// inline field started from there. The decode might write into
			// the maps and pointer targets of the start, so the field takes
			// them from a copy.
			start := d.startOf(fieldValue.Type(), fieldValue, src)
			kept := start
			if d.startValue != nil && d.namesInlineField(fieldValue.Type(), structFieldMap) {
				kept = copyStart(start)
			}
			// The mapping does not have a token. So the rejection of a type
			// that cannot hold a mapping takes the token of src. An
			// unmarshaler gets the text of src or src itself, and a field of
			// a node type gets src too.
			if d.inlineSources == nil {
				d.inlineSources = map[ast.Node]inlineSource{}
			}
			d.inlineSources[mapNode] = inlineSource{node: d.written(src), parts: parts}
			newFieldValue, err := d.createDecodedNewValue(withEntryContexts(ctx, valueCtxs), fieldValue.Type(), start, mapNode)
			delete(d.inlineSources, mapNode)
			keepUnread(unknownFields, d.takeUnread(mapNode))
			if err != nil {
				d.noteField(&found, err, structType.Name(), field.Name, true)
				continue
			}
			_ = d.setDefaultValueIfConflicted(newFieldValue, structFieldMap, kept)
			fieldValue.Set(newFieldValue)
			continue
		}
		entry, exists := keyToNodeMap[structField.RenderName]
		if !exists {
			continue
		}
		v := entry.Value
		delete(unknownFields, structField.RenderName)
		fieldValue := dst.FieldByName(field.Name)
		if fieldValue.Type().Kind() == reflect.Ptr && src.Type() == ast.NullType {
			// set nil value to pointer
			fieldValue.Set(reflect.Zero(fieldValue.Type()))
			continue
		}
		fieldCtx := ctx
		if c, ok := valueCtxs[v]; ok {
			fieldCtx = c
		}
		newFieldValue, err := d.below(fieldCtx, Step{Key: structField.RenderName}, fieldValue.Type(), fieldValue, v)
		if err != nil {
			d.noteField(&found, err, structType.Name(), field.Name, false)
			continue
		}
		fieldValue.Set(newFieldValue)
	}
	if len(found) != 0 && !d.collectErrors {
		return found[0]
	}

	// Ignore unknown fields when parsing an inline struct.
	// Unknown fields are expected (they could be fields from the parent struct).
	// The parent struct checks the keys that remain.
	d.leaveUnread(src, unknownFields)
	if len(unknownFields) != 0 && d.disallowUnknownField && !d.readsInline(src) {
		// The decoder takes the keys in the order of the document, so it names
		// the same field at every decode.
		keys := slices.SortedFunc(maps.Keys(unknownFields), func(x, y any) int {
			a, b := unknownFields[x].GetToken(), unknownFields[y].GetToken()
			if a == nil || b == nil || a.Position.Offset == b.Position.Offset {
				return compareKeys(x, y)
			}
			return cmp.Compare(a.Position.Offset, b.Position.Offset)
		})
		// Several mappings of a merge can bring in one entry, and each gives
		// its unmatchedKey another number.
		seen := make(map[ast.Node]bool, len(keys))
		keys = slices.DeleteFunc(keys, func(key any) bool {
			value := unknownFields[key]
			if seen[value] {
				return true
			}
			seen[value] = true
			return false
		})
		for _, key := range keys {
			keyNode := keyNodeOf(unknownFields[key])
			step, name := d.unknownStep(ctx, key, keyNode)
			var ok bool
			for _, prefix := range d.allowedFieldPrefixes {
				if strings.HasPrefix(name, prefix) {
					ok = true
					break
				}
			}
			if !ok && d.allowUnknownField != nil {
				ok = d.allowUnknownField(unknownFields[key], name)
			}
			if !ok {
				err := errors.ErrUnknownField(fmt.Sprintf(`unknown field "%s"`, name), keyNode.GetToken())
				if d.unknownField != nil {
					d.unknownField(d.located(err, step))
					continue
				}
				if !d.collectErrors {
					return err
				}
				found = append(found, d.located(err, step))
			}
		}
	}
	if len(found) != 0 {
		return d.noted(found, nil)
	}

	if d.validator != nil {
		if err := d.validator.Struct(dst.Interface()); err != nil {
			ev := reflect.ValueOf(err)
			if ev.Type().Kind() == reflect.Slice {
				for i := 0; i < ev.Len(); i++ {
					fieldErr, ok := ev.Index(i).Interface().(FieldError)
					if !ok {
						continue
					}
					fieldName := fieldErr.StructField()
					structField, exists := structFieldMap[fieldName]
					if !exists {
						continue
					}
					entry, exists := keyToNodeMap[structField.RenderName]
					if exists {
						node := entry.Value
						// TODO: to make FieldError message cutomizable
						return errors.ErrSyntax(
							fmt.Sprintf("%s", err),
							d.getParentMapTokenIfExistsForValidationError(node.Type(), node.GetToken()),
						)
					} else if t := src.GetToken(); t != nil && t.Prev != nil && t.Prev.Prev != nil {
						// A missing required field will not be in the keyToNodeMap
						// the error needs to be associated with the parent of the source node
						return errors.ErrSyntax(fmt.Sprintf("%s", err), t.Prev.Prev)
					}
				}
			}
			return err
		}
	}
	return nil
}

// unknownStep returns the [Step] of keyNode, the node of a key that no field
// of a struct declares, and the name of the key for an error. Key is the key
// of the entry, as nodeFill.key returns it. A string names itself. Any other
// key takes the name that keyStep gives it, as in a decode into a map. A key
// without such a name takes the text of its value, as in a map of string
// keys.
func (d *Decoder) unknownStep(ctx context.Context, key any, keyNode ast.Node) (Step, string) {
	if name, ok := key.(string); ok {
		return Step{Key: name, IsKey: true, Node: keyNode}, name
	}
	step := d.keyStep(ctx, keyNode)
	step.IsKey, step.Node = true, keyNode
	if !step.Unnamed {
		return step, step.Key
	}
	if k, ok := key.(unmatchedKey); ok {
		return step, k.text
	}
	return step, "null"
}

// nodeOffset returns the offset of the token of node in the document, or
// -1 for a node without a place.
func nodeOffset(node ast.Node) int {
	if tk := node.GetToken(); tk != nil && tk.Position != nil {
		return tk.Position.Offset
	}
	return -1
}

// getParentMapTokenIfExists if the NodeType is a container type such as MappingType or SequenceType,
// it is necessary to return the parent MapNode's colon token to represent the entire container.
func (d *Decoder) getParentMapTokenIfExistsForValidationError(typ ast.NodeType, tk *token.Token) *token.Token {
	if tk == nil {
		return nil
	}
	if typ == ast.MappingType {
		// map:
		//   key: value
		//      ^ current token ( colon )
		if tk.Prev == nil {
			return tk
		}
		key := tk.Prev
		if key.Prev == nil {
			return tk
		}
		return key.Prev
	}
	if typ == ast.SequenceType {
		// map:
		//   - value
		//   ^ current token ( sequence entry )
		if tk.Prev == nil {
			return tk
		}
		return tk.Prev
	}
	return tk
}

func (d *Decoder) decodeArray(ctx context.Context, dst reflect.Value, src ast.Node) error {
	d.stepIn()
	defer d.stepOut()
	if d.isExceededMaxDepth() {
		return ErrExceededMaxDepth
	}

	arrayNode, err := d.getArrayNode(src)
	if err != nil {
		return err
	}
	if arrayNode == nil {
		return nil
	}
	iter := arrayNode.ArrayRange()
	arrayValue := reflect.New(dst.Type()).Elem()
	arrayType := dst.Type()
	elemType := arrayType.Elem()
	idx := 0

	var found []error
	// pos counts the elements of the sequence. idx counts the slots of the
	// array, and it skips an element that does not decode.
	for pos := 0; iter.Next(); pos++ {
		v := iter.Value()
		if pos == arrayType.Len() {
			err := errors.ErrSyntax(
				fmt.Sprintf("sequence has %d items, maximum is %d", iter.Len(), pos),
				d.valueToken(v),
			)
			d.note(&found, d.located(err, Step{Index: pos, IsIndex: true}))
			break
		}
		dstValue, err := d.below(ctx, Step{Index: pos, IsIndex: true}, elemType, reflect.Value{}, v)
		if err != nil {
			d.note(&found, err)
			continue
		}
		arrayValue.Index(idx).Set(dstValue)
		idx++
	}
	dst.Set(arrayValue)
	return d.noted(found, nil)
}

func (d *Decoder) decodeSlice(ctx context.Context, dst reflect.Value, src ast.Node) error {
	d.stepIn()
	defer d.stepOut()
	if d.isExceededMaxDepth() {
		return ErrExceededMaxDepth
	}

	arrayNode, err := d.getArrayNode(src)
	if err != nil {
		// niceyaml: a scalar under a !!binary tag reads as the bytes of
		// its base64 text. The check for a collection comes first, so the
		// decoder does not read the entries of a mapping that it refuses.
		if dst.Type().Elem().Kind() == reflect.Uint8 {
			if _, ok := d.collectionType(ctx, src); !ok {
				v, verr := d.nodeToValue(ctx, src)
				if b, ok := v.([]byte); verr == nil && ok {
					dst.SetBytes(b)
					return nil
				}
			}
		}
		return err
	}
	if arrayNode == nil {
		return nil
	}
	iter := arrayNode.ArrayRange()
	sliceType := dst.Type()
	sliceValue := reflect.MakeSlice(sliceType, 0, iter.Len())
	elemType := sliceType.Elem()

	var found []error
	for idx := 0; iter.Next(); idx++ {
		v := iter.Value()
		dstValue, err := d.below(ctx, Step{Index: idx, IsIndex: true}, elemType, reflect.Value{}, v)
		if err != nil {
			d.note(&found, err)
			continue
		}
		sliceValue = reflect.Append(sliceValue, dstValue)
	}
	dst.Set(sliceValue)
	return d.noted(found, nil)
}

func (d *Decoder) decodeMapItem(ctx context.Context, dst *MapItem, src ast.Node) error {
	d.stepIn()
	defer d.stepOut()
	if d.isExceededMaxDepth() {
		return ErrExceededMaxDepth
	}

	mapIter, err := d.mapEntries(ctx, src, isMerge(ctx))
	if err != nil {
		return err
	}
	if !mapIter.Next() {
		return nil
	}
	ctx = mapIter.ctx
	key := mapIter.Key()
	value := mapIter.Value()
	if key.IsMergeKey() {
		mergeCtx, err := d.enterMerge(withMerge(ctx), value)
		if err != nil {
			return d.located(err, Step{Merge: true, Node: value})
		}
		if err := d.decodeMapItem(mergeCtx, dst, value); err != nil {
			return err
		}
		return nil
	}
	k, err := d.nodeToValue(ctx, key)
	if err != nil {
		return err
	}
	v, err := d.nodeToValue(ctx, value)
	if err != nil {
		return err
	}
	*dst = MapItem{Key: k, Value: v}
	return nil
}

// validateDuplicateKey records key, the key of an entry of the mapping that
// num numbers, in keyMap, which holds the keys of the earlier entries. A key
// that keyMap holds for num is a duplicate key, at the node that keyNodeOf
// returns for keyNode, unless the decoder allows duplicate keys. The check
// compares the keys as Go values. So it reaches a key of any comparable type,
// and it skips a key that a Go map cannot hold.
func (d *Decoder) validateDuplicateKey(keyMap map[ownKey[any]]struct{}, num int, key interface{}, keyNode ast.Node) error {
	if !isComparable(key) {
		return nil
	}
	k := ownKey[any]{num: num, key: key}
	if !d.allowDuplicateMapKey {
		if _, exists := keyMap[k]; exists {
			return errors.ErrDuplicateKey(fmt.Sprintf(`duplicate key "%v"`, key), keyNodeOf(keyNode).GetToken())
		}
	}
	keyMap[k] = struct{}{}
	return nil
}

func (d *Decoder) decodeMapSlice(ctx context.Context, dst *MapSlice, src ast.Node) error {
	mapSlice := MapSlice{}
	if err := d.fillMapSlice(ctx, &mapSlice, src, &mergedItems{}, 0); err != nil {
		return err
	}
	*dst = mapSlice
	return nil
}

// fillMapSlice sets the entries of src in mapSlice. Src belongs to the
// mapping that num numbers in merged, and the entries set their items as
// [mergedItems.set] does. The decoder writes the entries of each mapping
// that a merge key of src brings in straight into mapSlice too, under
// the part number of that mapping. So a key that a chain of merges
// brings in costs the same however long the chain grows.
func (d *Decoder) fillMapSlice(ctx context.Context, mapSlice *MapSlice, src ast.Node, merged *mergedItems, num int) error {
	d.stepIn()
	defer d.stepOut()
	if d.isExceededMaxDepth() {
		return ErrExceededMaxDepth
	}

	mapIter, err := d.mapEntries(ctx, src, isMerge(ctx))
	if err != nil {
		return err
	}
	keyMap := map[ownKey[any]]struct{}{}
	for i := 0; mapIter.Next(); i++ {
		num := d.partOf(src, i, num)
		if num > 0 && merged.keys == nil {
			merged.newPart(*mapSlice)
		}
		ctx := mapIter.ctx
		key := mapIter.Key()
		value := mapIter.Value()
		if key.IsMergeKey() {
			parts, err := d.mergeParts(withMerge(ctx), value)
			if err != nil {
				return err
			}
			// A key that the merge brings in is not a duplicate key of
			// the mapping, as in a decode into a map. A key of the
			// mapping and a key of an earlier mapping of the merge win,
			// as mergeParts describes.
			for _, part := range parts {
				if err := d.fillMapSlice(part.ctx, mapSlice, part.node.(ast.Node), merged, merged.newPart(*mapSlice)); err != nil {
					return err
				}
			}
			continue
		}
		k, err := d.nodeToValue(ctx, key)
		if err != nil {
			return err
		}
		if err := d.validateDuplicateKey(keyMap, num, k, key); err != nil {
			step := d.keyStep(ctx, keyNodeOf(key))
			step.IsKey, step.Node = true, keyNodeOf(key)
			return d.located(err, step)
		}
		v, err := d.nodeToValue(ctx, value)
		if err != nil {
			return err
		}
		merged.set(mapSlice, MapItem{Key: k, Value: v}, num)
	}
	return nil
}

func (d *Decoder) decodeMap(ctx context.Context, dst reflect.Value, src ast.Node) error {
	mapValue := reflect.MakeMap(dst.Type())
	read, err := d.fillMap(ctx, mapValue, src, &mapFill[any]{}, 0)
	if read {
		dst.Set(mapValue)
	}
	return err
}

// fillMap sets the entries of src in mapValue. Src belongs to the mapping
// that num numbers in fill, and the entries set only the keys that
// [mapFill.takes] gives them. The decoder writes the entries of each
// mapping that a merge key of src brings in straight into mapValue too,
// under a number of its own. So a key that a chain of merges brings in
// costs the same however long the chain grows. The read result reports
// whether fillMap read every entry of src, also when it returns the
// errors of the values of some of them.
func (d *Decoder) fillMap(ctx context.Context, mapValue reflect.Value, src ast.Node, fill *mapFill[any], num int) (read bool, err error) {
	d.stepIn()
	defer d.stepOut()
	if d.isExceededMaxDepth() {
		return false, ErrExceededMaxDepth
	}

	mapIter, err := d.mapEntries(ctx, src, isMerge(ctx))
	if err != nil {
		return false, err
	}
	keyType := mapValue.Type().Key()
	valueType := mapValue.Type().Elem()
	keyMap := map[ownKey[any]]struct{}{}
	var found []error
	for i := 0; mapIter.Next(); i++ {
		num := d.partOf(src, i, num)
		key := mapIter.Key()
		value := mapIter.Value()
		ctx := entryContext(mapIter.ctx, value)
		if key.IsMergeKey() {
			parts, err := d.mergeParts(withMerge(ctx), value)
			if err != nil {
				return false, d.noted(found, err)
			}
			// A key of the mapping and a key of an earlier mapping of the
			// merge win, as mergeParts describes. A key of the mapping
			// after the merge key replaces the merged key. With
			// CollectErrors, the decoder reads every mapping of the merge
			// before it stops at their errors.
			failed := false
			for _, part := range parts {
				if _, err := d.fillMap(part.ctx, mapValue, part.node.(ast.Node), fill, fill.newPart()); err != nil {
					if !d.collectErrors {
						return false, d.noted(found, err)
					}
					d.note(&found, err)
					failed = true
				}
			}
			if failed {
				return false, d.noted(found, nil)
			}
			continue
		}

		// The decoder decodes the node of an explicit key, and not the
		// key with its "?". The parser also puts a "?" in front of a flow
		// collection that is the implicit key of an entry of a flow
		// collection.
		keyNode := keyNodeOf(key)
		valueStep := d.keyStep(ctx, keyNode)
		keyStep := valueStep
		keyStep.IsKey, keyStep.Node = true, keyNode
		k := d.createDecodableValue(keyType, keyNode)
		// A key of a pointer type decodes as a pointer value does, whether or
		// not the type that it points to decodes itself. So a null gives a nil
		// pointer, and an alias takes the pointer of its anchor.
		if keyType.Kind() != reflect.Ptr && d.canDecodeByUnmarshaler(k) {
			// The step of the key is on the path before the unmarshaler
			// runs, because its callback adds the path to an error.
			err := d.at(keyStep, func() error {
				if err := d.decodeKeyByUnmarshaler(ctx, k, keyNode); err != nil {
					return d.ownError(err, keyNode)
				}
				return nil
			})
			if err != nil {
				return false, d.noted(found, err)
			}
		} else {
			keyVal, err := d.below(ctx, keyStep, keyType, k, keyNode)
			if err != nil {
				return false, d.noted(found, err)
			}
			k = keyVal
		}

		if k.IsValid() && !k.Comparable() {
			// A Go map panics on a key that is not comparable, such as a
			// sequence that an interface key holds.
			typ := k.Type()
			if k.Kind() == reflect.Interface {
				typ = k.Elem().Type()
			}
			return false, d.noted(found, d.located(errors.ErrSyntax(
				fmt.Sprintf("cannot use a key of type %s in a map of type %s", typ, mapValue.Type()),
				keyNode.GetToken(),
			), keyStep))
		}
		if k.IsValid() {
			if err := d.validateDuplicateKey(keyMap, num, k.Interface(), keyNode); err != nil {
				return false, d.noted(found, d.located(err, keyStep))
			}
		}
		dstValue, err := d.below(ctx, valueStep, valueType, reflect.Value{}, value)
		if err != nil {
			d.note(&found, err)
		}
		if !k.IsValid() {
			// expect nil key
			if k := d.createDecodableValue(keyType, keyNode); takesValue(fill, mapValue, k, num) {
				mapValue.SetMapIndex(k, dstValue)
			}
			continue
		}
		if keyType.Kind() != k.Kind() {
			return false, d.noted(found, d.located(errors.ErrSyntax(
				fmt.Sprintf("cannot convert %q type to %q type", k.Kind(), keyType.Kind()),
				keyNode.GetToken(),
			), keyStep))
		}
		if takesValue(fill, mapValue, k, num) {
			mapValue.SetMapIndex(k, dstValue)
		}
	}
	return true, d.noted(found, nil)
}

func (d *Decoder) fileToReader(file string) (io.Reader, error) {
	reader, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	return reader, nil
}

func (d *Decoder) isYAMLFile(file string) bool {
	ext := filepath.Ext(file)
	if ext == ".yml" {
		return true
	}
	if ext == ".yaml" {
		return true
	}
	return false
}

func (d *Decoder) readersUnderDir(dir string) ([]io.Reader, error) {
	pattern := fmt.Sprintf("%s/*", dir)
	matches, err := filepath.Glob(pattern)
	if err != nil {
		return nil, err
	}
	readers := []io.Reader{}
	for _, match := range matches {
		if !d.isYAMLFile(match) {
			continue
		}
		reader, err := d.fileToReader(match)
		if err != nil {
			return nil, err
		}
		readers = append(readers, reader)
	}
	return readers, nil
}

func (d *Decoder) readersUnderDirRecursive(dir string) ([]io.Reader, error) {
	readers := []io.Reader{}
	if err := filepath.Walk(dir, func(path string, info os.FileInfo, _ error) error {
		if !d.isYAMLFile(path) {
			return nil
		}
		reader, readerErr := d.fileToReader(path)
		if readerErr != nil {
			return readerErr
		}
		readers = append(readers, reader)
		return nil
	}); err != nil {
		return nil, err
	}
	return readers, nil
}

func (d *Decoder) resolveReference(ctx context.Context) error {
	for _, opt := range d.opts {
		if err := opt(d); err != nil {
			return err
		}
	}
	for _, file := range d.referenceFiles {
		reader, err := d.fileToReader(file)
		if err != nil {
			return err
		}
		d.referenceReaders = append(d.referenceReaders, reader)
	}
	for _, dir := range d.referenceDirs {
		if !d.isRecursiveDir {
			readers, err := d.readersUnderDir(dir)
			if err != nil {
				return err
			}
			d.referenceReaders = append(d.referenceReaders, readers...)
		} else {
			readers, err := d.readersUnderDirRecursive(dir)
			if err != nil {
				return err
			}
			d.referenceReaders = append(d.referenceReaders, readers...)
		}
	}
	for _, reader := range d.referenceReaders {
		bytes, err := io.ReadAll(reader)
		if err != nil {
			return err
		}

		// assign new anchor definition to anchorMap
		if _, err := d.parse(ctx, bytes); err != nil {
			return err
		}
	}
	d.isResolvedReference = true
	return nil
}

// trimInputEnd drops the blanks and the line breaks at the end of input
// from the Origin of the last token of f that comes from input. The
// scanner of internal/yamlscan gives them to that token, as in " 1\n" for
// "a: 1\n". Go-yaml's lexer leaves them out, so the text that the decoder
// hands an unmarshaler ends where the last node of the input ends. The
// implicit nulls that the parser appends do not come from input, so the
// token before them takes the trim, as in "-" for "- \n". The token keeps its
// text when its Origin does not end with the blanks and the line breaks that
// end input. That is the case when a comment follows the token and a parse
// without comments leaves the comment out of the token chain. The content of a
// block scalar keeps its line breaks, because they belong to its value, and so
// does a comment. A token of blanks and line breaks alone keeps its text.
func trimInputEnd(f *ast.File, input []byte) {
	var last *token.Token
	for i := len(f.Docs) - 1; i >= 0 && last == nil; i-- {
		last = lastToken(f.Docs[i])
	}
	if last == nil {
		return
	}
	for last.Next != nil {
		last = last.Next
	}
	for last.Type == token.ImplicitNullType && last.Prev != nil {
		last = last.Prev
	}
	src := string(input)
	if !strings.HasSuffix(last.Origin, src[len(strings.TrimRight(src, " \t\r\n")):]) {
		return
	}
	if last.Type == token.CommentType {
		return
	}
	prev := last.Prev
	for prev != nil && prev.Type == token.CommentType {
		prev = prev.Prev
	}
	if prev != nil && (prev.Type == token.LiteralType || prev.Type == token.FoldedType) {
		return
	}
	if text := strings.TrimRight(last.Origin, " \t\r\n"); strings.TrimSpace(text) != "" {
		last.Origin = text
	}
}

// lastToken returns a token of doc, or nil when doc does not hold one.
func lastToken(doc *ast.DocumentNode) *token.Token {
	if doc == nil {
		return nil
	}
	if doc.End != nil {
		return doc.End
	}
	if doc.Body != nil {
		if tk := doc.Body.GetToken(); tk != nil {
			return tk
		}
	}
	return doc.Start
}

func (d *Decoder) parse(ctx context.Context, bytes []byte) (*ast.File, error) {
	var parseMode parser.Mode
	if d.toCommentMap != nil {
		parseMode = parser.ParseComments
	}
	var opts []parser.Option
	if d.allowDuplicateMapKey {
		opts = append(opts, parser.AllowDuplicateMapKey())
	}
	if d.anyTagHandle {
		opts = append(opts, parser.AnyTagHandle())
	}
	f, err := parser.ParseBytes(bytes, parseMode, opts...)
	if err != nil {
		return nil, err
	}
	// niceyaml: the parser copy reads the tokens of the scanner of
	// internal/yamlscan, which ends the last token with the blanks and the
	// line breaks that end the input, as trimInputEnd describes.
	trimInputEnd(f, bytes)
	normalizedFile := &ast.File{}
	// The parser reads each directive as a document of its own. The %TAG
	// directives before a document declare handles for that document, and
	// for no later document.
	var docHandles []yamlscan.TagHandles
	var handles yamlscan.TagHandles
	for _, doc := range f.Docs {
		directive, isDirective := doc.Body.(*ast.DirectiveNode)
		if isDirective {
			trackDirective(&handles, directive)
		} else {
			handles.Track(&token.Token{Type: token.DocumentHeaderType})
		}
		d.noteHolders(doc.Body)
		// try to decode ast.Node to value and map anchor value to anchorMap
		v, err := d.nodeToValue(ctx, doc.Body)
		if err != nil {
			return nil, err
		}
		if v != nil || (doc.Body != nil && doc.Body.Type() == ast.NullType) {
			normalizedFile.Docs = append(normalizedFile.Docs, doc)
			docHandles = append(docHandles, handles)
			cm := CommentMap{}
			maps.Copy(cm, d.toCommentMap)
			d.commentMaps = append(d.commentMaps, cm)
		}
		if !isDirective {
			handles = yamlscan.TagHandles{}
		}
		for k := range d.toCommentMap {
			delete(d.toCommentMap, k)
		}
	}
	d.docHandles = docHandles
	return normalizedFile, nil
}

// trackDirective updates handles with the tokens of directive, so handles
// records the handle and the prefix of a %TAG directive.
func trackDirective(handles *yamlscan.TagHandles, directive *ast.DirectiveNode) {
	handles.Track(directive.Start)
	if directive.Name != nil {
		handles.Track(directive.Name.GetToken())
	}
	for _, value := range directive.Values {
		handles.Track(value.GetToken())
	}
}

func (d *Decoder) isInitialized() bool {
	return d.parsedFile != nil
}

func (d *Decoder) decodeInit(ctx context.Context) error {
	if !d.isResolvedReference {
		if err := d.resolveReference(ctx); err != nil {
			return err
		}
	}
	var buf bytes.Buffer
	if _, err := io.Copy(&buf, d.reader); err != nil {
		return err
	}
	file, err := d.parse(ctx, buf.Bytes())
	if err != nil {
		return err
	}
	d.parsedFile = file
	return nil
}

func (d *Decoder) decode(ctx context.Context, v reflect.Value) error {
	d.decodeDepth = 0
	d.anchorValueMap = make(map[string]reflect.Value)
	d.anchorAnyMap = make(map[string]reflect.Value)
	d.anchorUnknown = nil
	if len(d.parsedFile.Docs) == 0 {
		// empty document.
		dst := v.Elem()
		if dst.IsValid() {
			dst.Set(reflect.Zero(dst.Type()))
		}
	}
	if len(d.parsedFile.Docs) <= d.streamIndex {
		return io.EOF
	}
	body := d.parsedFile.Docs[d.streamIndex].Body
	if body == nil {
		return nil
	}
	if len(d.commentMaps) > d.streamIndex {
		maps.Copy(d.toCommentMap, d.commentMaps[d.streamIndex])
	}
	d.handles = d.docHandles[d.streamIndex]
	// An unmarshaler can drop the error of its callback, so tick can stop
	// a decode that does not return an error.
	if err := d.decodeValue(ctx, v.Elem(), body); err != nil || d.stopped != nil {
		return d.finish(err)
	}
	d.streamIndex++
	return nil
}

// Decode reads the next YAML-encoded value from its input
// and stores it in the value pointed to by v.
//
// See the documentation for Unmarshal for details about the
// conversion of YAML into a Go value.
func (d *Decoder) Decode(v interface{}) error {
	return d.DecodeContext(context.Background(), v)
}

// DecodeContext reads the next YAML-encoded value from its input
// and stores it in the value pointed to by v with context.Context.
func (d *Decoder) DecodeContext(ctx context.Context, v interface{}) error {
	rv := reflect.ValueOf(v)
	if !rv.IsValid() || rv.Type().Kind() != reflect.Ptr {
		return ErrDecodeRequiredPointerType
	}
	d.stopped, d.path = nil, d.path[:0]
	if d.isInitialized() {
		if err := d.decode(ctx, rv); err != nil {
			return err
		}
		return nil
	}
	if err := d.decodeInit(ctx); err != nil {
		return err
	}
	if err := d.decode(ctx, rv); err != nil {
		return err
	}
	return nil
}

// DecodeFromNode decodes node into the value pointed to by v.
func (d *Decoder) DecodeFromNode(node ast.Node, v interface{}) error {
	return d.DecodeFromNodeContext(context.Background(), node, v)
}

// DecodeFromNodeContext decodes node into the value pointed to by v with context.Context.
func (d *Decoder) DecodeFromNodeContext(ctx context.Context, node ast.Node, v interface{}) error {
	rv := reflect.ValueOf(v)
	if rv.Type().Kind() != reflect.Ptr {
		return ErrDecodeRequiredPointerType
	}
	d.stopped, d.path = nil, d.path[:0]
	if !d.isInitialized() {
		if err := d.decodeInit(ctx); err != nil {
			return err
		}
	}
	// The node can come from any document, so its tags do not read under the
	// directives of the stream.
	d.handles = yamlscan.TagHandles{}
	d.noteHolders(node)
	// resolve references to the anchor on the same file
	if _, err := d.nodeToValue(ctx, node); err != nil {
		return d.finish(err)
	}
	// An unmarshaler can drop the error of its callback, as in decode.
	if err := d.decodeValue(ctx, rv.Elem(), node); err != nil || d.stopped != nil {
		return d.finish(err)
	}
	return nil
}
