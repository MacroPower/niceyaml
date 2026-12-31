package yamlencode

import (
	"context"
	"encoding"
	"fmt"
	"io"
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"github.com/goccy/go-yaml/ast"
	"go.jacobcolvin.com/niceyaml/internal/yamldecode/errors"
	"github.com/goccy/go-yaml/printer"
	"github.com/goccy/go-yaml/token"
)

const (
	// DefaultIndentSpaces default number of space for indent
	DefaultIndentSpaces = 2
)

// Encoder writes YAML values to an output stream.
type Encoder struct {
	writer                     io.Writer
	opts                       []EncodeOption
	singleQuote                bool
	isFlowStyle                bool
	isJSONStyle                bool
	useJSONMarshaler           bool
	enableSmartAnchor          bool
	aliasRefToName             map[anchorRef]string
	anchorRefToName            map[anchorRef]string
	anchorNameMap              map[string]struct{}
	anchorCallback             func(*ast.AnchorNode, interface{}) error
	customMarshalerMap         map[reflect.Type]func(context.Context, interface{}) ([]byte, error)
	refusedValues              map[reflect.Type]struct{} // the types of RefuseValue.
	omitZero                   bool
	omitEmpty                  bool
	autoInt                    bool
	useLiteralStyleIfMultiline bool
	commentMap                 map[*Path][]*Comment
	written                    bool

	line           int
	column         int
	offset         int
	indentNum      int
	indentLevel    int
	indentSequence bool

	// The pointer that encodes as an alias of each anchor name. When an alias
	// of a name reads another value than the last pointer that anchorRefToName
	// gives the name, the map does not hold the name. These entries are the
	// exceptions:
	//
	//   - [inlineAnchor.keepsAlias] keeps some names.
	//   - When the mapping of an unnamed inline anchor holds every entry of a
	//     pointer to a struct and entries of other fields, the map holds the
	//     pointer with the mixed mark. Only an inline alias field, or an inline
	//     field inside one, encodes such a pointer as an alias.
	//   - An anchor can lie in the value of another anchor of the same name.
	//     The map can then hold the pointer of the inner anchor, although
	//     anchorRefToName gives the name to the pointer of the outer anchor
	//     last.
	//   - The map holds the zero anchorRef for a name that the mapping of a
	//     struct might take.
	anchorNameToRef map[string]anchorRef
	// The innermost struct around the value whose mapping might take the name
	// of an unnamed inline anchor from another pointer, or nil.
	pending *pendingInlineAnchor
	// Reports whether the encoder ignores the anchor options of the fields.
	noAnchors bool
	// The keys to leave out of the mapping that the encoder writes next, or
	// nil. The mapping holds the entries of an inline field.
	replaced *replacedKeys
	// The values that the encoder is inside.
	open *openValues
	// The anchor that each alias of a marshaler's YAML reads in that YAML.
	aliases aliasAnchors
}

// replacedKeys holds the keys that replace the entries of an inline field,
// which are the names of the other fields of the struct. The encoder does
// not encode a replaced entry, because an anchor in it never reaches the
// text.
type replacedKeys struct {
	// The struct that holds the inline field, its fields, and the inline
	// field itself.
	value    reflect.Value
	fieldMap StructFieldMap
	field    *StructField
	// The keys that replace the entries of the struct, or nil when the
	// struct is not the value of an inline field.
	outer *replacedKeys
	// Reports whether the encoder left out an entry.
	found bool
	// The keys that an earlier inline field wrote and that the field, or an
	// inline field inside it, holds with the same value.
	shared []ast.MapKeyNode
	// Reports whether the encoder wrote the pointer of the field in full.
	isCopy bool
	// The keys of the mapping that inline fields inside the field copied.
	copied copiedKeys
	// The merge key of the mapping, which the fields of outer share.
	merge *mergeKey
	// The entries that inline fields wrote into the mapping, which the
	// fields of outer share.
	written writtenEntries
	// Reports whether the encoder checked each entry of the field against
	// written. It does not check the YAML of a marshaler.
	checked bool
}

// mergeKey is the "<<" key of the mapping of a struct. A decode refuses a
// second one in a mapping.
type mergeKey struct {
	// The key, or nil when the mapping does not hold one.
	key ast.MapKeyNode
	// The pointer whose alias the key merges, or the zero anchorRef when the
	// key comes from the YAML of a marshaler or merges the pointer that a
	// marshaler returns.
	ref anchorRef
}

// mergeNeed tells how much an inline field needs the merge key of its mapping.
// An inline struct needs the key as much as its inline fields do.
type mergeNeed int

const (
	// The field does not need the merge key.
	mergeUnneeded mergeNeed = iota
	// The field is an inline alias field that does not write the merge key,
	// and an alias in the key sets it. Or it has a marshaler, whose YAML can
	// hold the key.
	mergePossible
	// The field is an inline alias field that leads to an anchored pointer. Or
	// it is an inline pointer whose text in full takes the key or loses the
	// value of an inline alias field.
	mergeNeeded
)

// errTwoMergeKeys is the error for a mapping that needs two merge keys.
var errTwoMergeKeys = errors.New("inline fields put two merge keys into one mapping")

// set records key as the merge key of the mapping. It returns an error when
// the mapping holds another merge key.
func (m *mergeKey) set(key ast.MapKeyNode, ref anchorRef) error {
	if m.key != nil && m.key != key {
		return errTwoMergeKeys
	}
	if m.key == nil {
		m.key, m.ref = key, ref
	}
	return nil
}

// writtenEntry is an entry that an inline field wrote into the mapping of a
// struct.
type writtenEntry struct {
	// The inline field that wrote the entry.
	field *replacedKeys
	key   ast.MapKeyNode
	// The value of the entry, or the zero value for the YAML of a marshaler.
	value reflect.Value
	// The node of the value, without the anchor that the option of its field
	// or of its map entry puts on it.
	node ast.Node
}

// writtenEntries holds the entries that the inline fields of a struct wrote
// into its mapping. A decode refuses a second entry of one key. The map does
// not hold the entries of a pointer in full, because dropCopiedEntries removes
// each repeated one.
type writtenEntries map[entryKey]writtenEntry

// earlier returns the entry of key that another inline field wrote into the
// mapping ahead of the field of r.
func (r *replacedKeys) earlier(key ast.MapKeyNode) (writtenEntry, bool) {
	if r == nil || r.isInCopy() {
		return writtenEntry{}, false
	}
	entry, exists := r.written[newEntryKey(key)]
	return entry, exists && entry.field != r
}

// record adds the entry of key to the entries of the mapping.
func (r *replacedKeys) record(key ast.MapKeyNode, value reflect.Value, node ast.Node) {
	if r == nil || r.isInCopy() {
		return
	}
	id := newEntryKey(key)
	if _, exists := r.written[id]; !exists {
		r.written[id] = writtenEntry{field: r, key: key, value: value, node: node}
	}
}

// share records that the field of r, and each inline field around it, holds
// the entry that an earlier inline field wrote under key.
func (r *replacedKeys) share(key ast.MapKeyNode) {
	for ; r != nil; r = r.outer {
		r.shared = append(r.shared, key)
	}
}

// isInCopy reports whether the encoder writes the pointer of the field of r,
// or of an inline field around it, in full.
func (r *replacedKeys) isInCopy() bool {
	for ; r != nil; r = r.outer {
		if r.isCopy {
			return true
		}
	}
	return false
}

// errTwoEntries returns the error for two different entries for key in one
// mapping, when an inline field writes at least one of them.
func errTwoEntries(key ast.MapKeyNode) error {
	return fmt.Errorf("inline fields put two different entries for the key %q into one mapping", newEntryKey(key).text)
}

// repeatsEntry reports whether an earlier inline field wrote the entry of key
// and v, an entry of the inline field of replaced, into the mapping. The
// encoder then leaves out the entry, because a decode reads the first one into
// both fields. repeatsEntry returns an error when the first entry of the key
// differs, because no mapping holds both.
//
// Two equal Go values of one type write one value, also when an anchor in the
// first makes the second an alias. For any other two values, repeatsEntry
// compares the YAML of v with that of the first entry, as sameNode does. The
// encode of that YAML does not write an anchor or record one, because the YAML
// does not reach the document.
func (e *Encoder) repeatsEntry(ctx context.Context, replaced *replacedKeys, key ast.MapKeyNode, v reflect.Value, column int) (bool, error) {
	first, exists := replaced.earlier(key)
	if !exists {
		return false, nil
	}
	if !sameNode(first.key, key) {
		return false, errTwoEntries(key)
	}
	if !equalValues(first.value, v) {
		ve := *e
		ve.noAnchors, ve.enableSmartAnchor = true, false
		node, err := ve.encodeValue(ctx, v, column)
		if err != nil {
			return false, err
		}
		if !sameNode(first.node, node) {
			return false, errTwoEntries(key)
		}
	}
	replaced.share(first.key)
	return true, nil
}

// equalValues reports whether a and b hold deeply equal values of one type.
func equalValues(a, b reflect.Value) bool {
	return a.IsValid() && b.IsValid() && a.CanInterface() && b.CanInterface() &&
		reflect.DeepEqual(a.Interface(), b.Interface())
}

// copiedKeys holds the keys of the entries that a pointer in full wrote into
// the mapping of a struct. Each key maps to the anchor of the inline field
// that holds the entry, or to nil when the field does not have one.
type copiedKeys map[ast.MapKeyNode]*inlineAnchor

// replace reports whether r holds key, and it records that the encoder
// leaves out the entry of the key.
func (r *replacedKeys) replace(key ast.MapKeyNode) bool {
	id := newEntryKey(key)
	for ; r != nil && id.isScalar; r = r.outer {
		if r.fieldMap.isIncludedRenderName(id.text) {
			r.found = true
			return true
		}
	}
	return false
}

// leavesOut reports whether the encoder can leave out the entry of key, because
// r holds the key or an earlier inline field wrote it.
func (r *replacedKeys) leavesOut(key ast.MapKeyNode) bool {
	id := newEntryKey(key)
	for o := r; o != nil && id.isScalar; o = o.outer {
		if o.fieldMap.isIncludedRenderName(id.text) {
			return true
		}
	}
	_, exists := r.earlier(key)
	return exists
}

// takeReplaced returns the keys to leave out of the mapping that e starts,
// and it clears them for the values inside the mapping. The caller checks each
// entry of the mapping with repeatsEntry.
func (e *Encoder) takeReplaced() *replacedKeys {
	replaced := e.replaced
	e.replaced = nil
	if replaced != nil {
		replaced.checked = true
	}
	return replaced
}

// anchorRef identifies the value that an anchor or an alias stands for. A
// struct and its first field share one address, as an array and its first
// element do, so the type of the reference tells them apart. The pointer
// keeps the value alive, so no value that a marshaler creates later in the
// encode gets its address.
type anchorRef struct {
	typ reflect.Type
	ptr unsafe.Pointer
	// Reports whether the mapping of the anchor also holds entries of other
	// fields. Only the values of anchorNameToRef set it.
	mixed bool
}

// newAnchorRef returns the anchorRef of v, a pointer, a slice, or a map. A
// pointer of a named pointer type refers to the same value as an unnamed
// pointer at its address, so both get the same anchorRef.
func newAnchorRef(v reflect.Value) anchorRef {
	typ := v.Type()
	if typ.Kind() == reflect.Ptr {
		typ = reflect.PointerTo(typ.Elem())
	}
	return anchorRef{typ: typ, ptr: v.UnsafePointer()}
}

// equalValue reports whether the pointers a and b are the same, or have one
// type and lead to deeply equal values. An alias of either one then reads the
// value of both.
func (a anchorRef) equalValue(b anchorRef) bool {
	return a == b || a.typ != nil && a.typ == b.typ && reflect.DeepEqual(
		reflect.NewAt(a.typ.Elem(), a.ptr).Interface(),
		reflect.NewAt(b.typ.Elem(), b.ptr).Interface(),
	)
}

// NewEncoder returns a new encoder that writes to w.
// The Encoder should be closed after use to flush all data to w.
func NewEncoder(w io.Writer, opts ...EncodeOption) *Encoder {
	return &Encoder{
		writer:             w,
		opts:               opts,
		customMarshalerMap: map[reflect.Type]func(context.Context, interface{}) ([]byte, error){},
		line:               1,
		column:             1,
		offset:             0,
		indentNum:          DefaultIndentSpaces,
		anchorRefToName:    make(map[anchorRef]string),
		anchorNameMap:      make(map[string]struct{}),
		anchorNameToRef:    make(map[string]anchorRef),
		aliasRefToName:     make(map[anchorRef]string),
		open:               &openValues{},
		aliases:            make(aliasAnchors),
	}
}

// Close closes the encoder by writing any remaining data.
// It does not write a stream terminating string "...".
func (e *Encoder) Close() error {
	return nil
}

// Encode writes the YAML encoding of v to the stream.
// If multiple items are encoded to the stream,
// the second and subsequent document will be preceded with a "---" document separator,
// but the first will not.
//
// See the documentation for Marshal for details about the conversion of Go values to YAML.
func (e *Encoder) Encode(v interface{}) error {
	return e.EncodeContext(context.Background(), v)
}

// EncodeContext writes the YAML encoding of v to the stream with context.Context.
func (e *Encoder) EncodeContext(ctx context.Context, v interface{}) error {
	node, err := e.EncodeToNodeContext(ctx, v)
	if err != nil {
		return err
	}
	if err := e.setCommentByCommentMap(node); err != nil {
		return err
	}
	if !e.written {
		e.written = true
	} else {
		// write document separator
		_, _ = e.writer.Write([]byte("---\n"))
	}
	var p printer.Printer
	_, _ = e.writer.Write(p.PrintNode(node))
	return nil
}

// EncodeToNode convert v to ast.Node.
func (e *Encoder) EncodeToNode(v interface{}) (ast.Node, error) {
	return e.EncodeToNodeContext(context.Background(), v)
}

// EncodeToNodeContext convert v to ast.Node with context.Context.
func (e *Encoder) EncodeToNodeContext(ctx context.Context, v interface{}) (ast.Node, error) {
	for _, opt := range e.opts {
		if err := opt(e); err != nil {
			return nil, err
		}
	}
	if e.enableSmartAnchor {
		// during the first encoding, store all mappings between alias addresses and their names.
		if _, err := e.encodeValue(ctx, reflect.ValueOf(v), 1); err != nil {
			return nil, err
		}
		e.clearSmartAnchorRef()
	}
	node, err := e.encodeValue(ctx, reflect.ValueOf(v), 1)
	if err != nil {
		return nil, err
	}
	if err := e.aliases.check(node); err != nil {
		return nil, err
	}
	return node, nil
}

func (e *Encoder) setCommentByCommentMap(node ast.Node) error {
	if e.commentMap == nil {
		return nil
	}
	for path, comments := range e.commentMap {
		n, err := path.FilterNode(node)
		if err != nil {
			return err
		}
		if n == nil {
			continue
		}
		for _, comment := range comments {
			commentTokens := []*token.Token{}
			for _, text := range comment.Texts {
				commentTokens = append(commentTokens, token.New(text, text, nil))
			}
			commentGroup := ast.CommentGroup(commentTokens)
			switch comment.Position {
			case CommentHeadPosition:
				if err := e.setHeadComment(node, n, commentGroup); err != nil {
					return err
				}
			case CommentLinePosition:
				if err := e.setLineComment(node, n, commentGroup); err != nil {
					return err
				}
			case CommentFootPosition:
				if err := e.setFootComment(node, n, commentGroup); err != nil {
					return err
				}
			default:
				return ErrUnknownCommentPositionType
			}
		}
	}
	return nil
}

func (e *Encoder) setHeadComment(node ast.Node, filtered ast.Node, comment *ast.CommentGroupNode) error {
	parent := ast.Parent(node, filtered)
	if parent == nil {
		return ErrUnsupportedHeadPositionType(node)
	}
	switch p := parent.(type) {
	case *ast.MappingValueNode:
		if err := p.SetComment(comment); err != nil {
			return err
		}
	case *ast.MappingNode:
		if err := p.SetComment(comment); err != nil {
			return err
		}
	case *ast.SequenceNode:
		if len(p.ValueHeadComments) == 0 {
			p.ValueHeadComments = make([]*ast.CommentGroupNode, len(p.Values))
		}
		var foundIdx int
		for idx, v := range p.Values {
			if v == filtered {
				foundIdx = idx
				break
			}
		}
		p.ValueHeadComments[foundIdx] = comment
	default:
		return ErrUnsupportedHeadPositionType(node)
	}
	return nil
}

func (e *Encoder) setLineComment(node ast.Node, filtered ast.Node, comment *ast.CommentGroupNode) error {
	switch filtered.(type) {
	case *ast.MappingValueNode, *ast.SequenceNode:
		// Line comment cannot be set for mapping value node.
		// It should probably be set for the parent map node
		if err := e.setLineCommentToParentMapNode(node, filtered, comment); err != nil {
			return err
		}
	default:
		if err := filtered.SetComment(comment); err != nil {
			return err
		}
	}
	return nil
}

func (e *Encoder) setLineCommentToParentMapNode(node ast.Node, filtered ast.Node, comment *ast.CommentGroupNode) error {
	parent := ast.Parent(node, filtered)
	if parent == nil {
		return ErrUnsupportedLinePositionType(node)
	}
	switch p := parent.(type) {
	case *ast.MappingValueNode:
		if err := p.Key.SetComment(comment); err != nil {
			return err
		}
	case *ast.MappingNode:
		if err := p.SetComment(comment); err != nil {
			return err
		}
	default:
		return ErrUnsupportedLinePositionType(parent)
	}
	return nil
}

func (e *Encoder) setFootComment(node ast.Node, filtered ast.Node, comment *ast.CommentGroupNode) error {
	parent := ast.Parent(node, filtered)
	if parent == nil {
		return ErrUnsupportedFootPositionType(node)
	}
	switch n := parent.(type) {
	case *ast.MappingValueNode:
		n.FootComment = comment
	case *ast.MappingNode:
		n.FootComment = comment
	case *ast.SequenceNode:
		n.FootComment = comment
	default:
		return ErrUnsupportedFootPositionType(n)
	}
	return nil
}

// encodeDocument returns the node of doc, the YAML text of a marshaler. An
// alias after the text reads an anchor in the text in place of an earlier
// anchor of the same name. The outermost block collection of the node starts
// at the column that alignCollection describes.
func (e *Encoder) encodeDocument(doc []byte) (ast.Node, error) {
	node, err := ParseDocument(doc)
	if err != nil {
		return nil, err
	}
	if node != nil {
		for _, anchor := range ast.Filter(ast.AnchorType, node) {
			delete(e.anchorNameToRef, anchor.(*ast.AnchorNode).Name.String())
		}
		e.aliases.record(node)
		e.alignCollection(node)
	}
	return node, nil
}

// alignCollection moves node so that its block mapping or block sequence,
// under the tags and anchors on it, starts at the column where the encoder
// starts a collection of its own. The parse of a marshaler text keeps the
// columns of the text. alignCollection leaves a flow collection in place,
// because a line of it can start left of its brace, and the printer panics
// on a node left of the first column.
func (e *Encoder) alignCollection(node ast.Node) {
	column := e.column
	switch n := keyCollection(node).(type) {
	case *ast.MappingNode:
		if n.IsFlowStyle || len(n.Values) == 0 {
			return
		}
		node.AddColumn(column - n.Values[0].Key.GetToken().Position.Column)
	case *ast.SequenceNode:
		if n.IsFlowStyle {
			return
		}
		if e.indentSequence {
			column += e.indentNum
		}
		node.AddColumn(column - n.Start.Position.Column)
	}
}

func (e *Encoder) isInvalidValue(v reflect.Value) bool {
	if !v.IsValid() {
		return true
	}
	kind := v.Type().Kind()
	if kind == reflect.Ptr && v.IsNil() {
		return true
	}
	if kind == reflect.Interface && v.IsNil() {
		return true
	}
	return false
}

type jsonMarshaler interface {
	MarshalJSON() ([]byte, error)
}

func (e *Encoder) existsTypeInCustomMarshalerMap(t reflect.Type) bool {
	if _, exists := e.customMarshalerMap[t]; exists {
		return true
	}

	globalCustomMarshalerMu.Lock()
	defer globalCustomMarshalerMu.Unlock()
	if _, exists := globalCustomMarshalerMap[t]; exists {
		return true
	}
	return false
}

func (e *Encoder) marshalerFromCustomMarshalerMap(t reflect.Type) (func(context.Context, interface{}) ([]byte, error), bool) {
	if marshaler, exists := e.customMarshalerMap[t]; exists {
		return marshaler, exists
	}

	globalCustomMarshalerMu.Lock()
	defer globalCustomMarshalerMu.Unlock()
	if marshaler, exists := globalCustomMarshalerMap[t]; exists {
		return marshaler, exists
	}
	return nil, false
}

func (e *Encoder) canEncodeByMarshaler(v reflect.Value) bool {
	if !v.CanInterface() {
		return false
	}
	if e.existsTypeInCustomMarshalerMap(v.Type()) {
		return true
	}
	iface := v.Interface()
	switch iface.(type) {
	case BytesMarshalerContext:
		return true
	case BytesMarshaler:
		return true
	case InterfaceMarshalerContext:
		return true
	case InterfaceMarshaler:
		return true
	case time.Time, *time.Time:
		return true
	case time.Duration:
		return true
	case encoding.TextMarshaler:
		return true
	case jsonMarshaler:
		return e.useJSONMarshaler
	}
	return false
}

func (e *Encoder) encodeByMarshaler(ctx context.Context, v reflect.Value, column int) (ast.Node, error) {
	iface := v.Interface()

	if marshaler, exists := e.marshalerFromCustomMarshalerMap(v.Type()); exists {
		doc, err := marshaler(ctx, iface)
		if err != nil {
			return nil, err
		}
		node, err := e.encodeDocument(doc)
		if err != nil {
			return nil, err
		}
		return node, nil
	}

	if marshaler, ok := iface.(BytesMarshalerContext); ok {
		doc, err := marshaler.MarshalYAML(ctx)
		if err != nil {
			return nil, err
		}
		node, err := e.encodeDocument(doc)
		if err != nil {
			return nil, err
		}
		return node, nil
	}

	if marshaler, ok := iface.(BytesMarshaler); ok {
		doc, err := marshaler.MarshalYAML()
		if err != nil {
			return nil, err
		}
		node, err := e.encodeDocument(doc)
		if err != nil {
			return nil, err
		}
		return node, nil
	}

	if marshaler, ok := iface.(InterfaceMarshalerContext); ok {
		marshalV, err := marshaler.MarshalYAML(ctx)
		if err != nil {
			return nil, err
		}
		return e.encodeValue(ctx, reflect.ValueOf(marshalV), column)
	}

	if marshaler, ok := iface.(InterfaceMarshaler); ok {
		marshalV, err := marshaler.MarshalYAML()
		if err != nil {
			return nil, err
		}
		return e.encodeValue(ctx, reflect.ValueOf(marshalV), column)
	}

	if t, ok := iface.(time.Time); ok {
		return e.encodeTime(t, column), nil
	}
	// Handle *time.Time explicitly since it implements TextMarshaler and shouldn't be treated as plain text
	if t, ok := iface.(*time.Time); ok && t != nil {
		return e.encodeTime(*t, column), nil
	}

	if t, ok := iface.(time.Duration); ok {
		return e.encodeDuration(t, column), nil
	}

	if marshaler, ok := iface.(encoding.TextMarshaler); ok {
		text, err := marshaler.MarshalText()
		if err != nil {
			return nil, err
		}
		node := e.encodeString(string(text), column)
		return node, nil
	}

	if e.useJSONMarshaler {
		if marshaler, ok := iface.(jsonMarshaler); ok {
			jsonBytes, err := marshaler.MarshalJSON()
			if err != nil {
				return nil, err
			}
			value, err := JSONValue(jsonBytes)
			if err != nil {
				return nil, err
			}
			return e.encodeValue(ctx, reflect.ValueOf(value), column)
		}
	}

	return nil, errors.New("does not implemented Marshaler")
}

func (e *Encoder) encodeValue(ctx context.Context, v reflect.Value, column int) (ast.Node, error) {
	if e.isInvalidValue(v) {
		return e.encodeNil(), nil
	}
	if v.Kind() == reflect.Interface && e.existsTypeInCustomMarshalerMap(v.Elem().Type()) {
		// The marshaler of the type of the value inside the interface
		// applies ahead of a method of that value, as it does in a slot
		// of that type.
		return e.encodeValue(ctx, v.Elem(), column)
	}
	content, marshals := v, e.canEncodeByMarshaler(v)
	if marshals && v.Kind() == reflect.Interface {
		// the marshaler is a method of the value inside the interface.
		content = v.Elem()
	}
	opened, ok := e.open.enter(content)
	if !ok {
		return nil, fmt.Errorf("%w through a %s", ErrSelfReference, content.Type())
	}
	defer e.open.leave(opened)
	if marshals {
		if err := e.open.enterMarshaler(content.Type()); err != nil {
			return nil, err
		}
		defer e.open.leaveMarshaler()
		node, err := e.encodeByMarshaler(ctx, v, column)
		if err != nil {
			return nil, err
		}
		return node, nil
	}
	switch v.Type().Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return e.encodeInt(v.Int()), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return e.encodeUint(v.Uint()), nil
	case reflect.Float32:
		return e.encodeFloat(v.Float(), 32), nil
	case reflect.Float64:
		return e.encodeFloat(v.Float(), 64), nil
	case reflect.Ptr:
		if value := e.encodePtrAnchor(v, column); value != nil {
			return value, nil
		}
		if _, exists := e.getAnchor(newAnchorRef(v)); exists {
			// An alias of the anchor of v reads another value, or it needs
			// a second merge key. The copy of the value leaves out its
			// anchors, because each of them changes what a later alias of
			// its name reads.
			if e.replaced != nil {
				e.replaced.isCopy = true
			}
			ve := *e
			ve.noAnchors = true
			return ve.encodeValue(ctx, v.Elem(), column)
		}
		return e.encodeValue(ctx, v.Elem(), column)
	case reflect.Interface:
		return e.encodeValue(ctx, v.Elem(), column)
	case reflect.String:
		return e.encodeString(v.String(), column), nil
	case reflect.Bool:
		return e.encodeBool(v.Bool()), nil
	case reflect.Slice:
		if mapSlice, ok := v.Interface().(MapSlice); ok {
			return e.encodeMapSlice(ctx, mapSlice, column)
		}
		if value := e.encodePtrAnchor(v, column); value != nil {
			return value, nil
		}
		return e.encodeSlice(ctx, v)
	case reflect.Array:
		return e.encodeArray(ctx, v)
	case reflect.Struct:
		if v.CanInterface() {
			if mapItem, ok := v.Interface().(MapItem); ok {
				if e.replaced != nil {
					return e.encodeMapSlice(ctx, MapSlice{mapItem}, column)
				}
				mv, err := e.encodeMapItem(ctx, mapItem, column)
				if err != nil {
					return nil, err
				}
				return ast.Mapping(token.New("", "", e.pos(column)), false, mv), nil
			}
			if t, ok := v.Interface().(time.Time); ok {
				return e.encodeTime(t, column), nil
			}
		}
		return e.encodeStruct(ctx, v, column)
	case reflect.Map:
		if value := e.encodePtrAnchor(v, column); value != nil {
			return value, nil
		}
		return e.encodeMap(ctx, v, column)
	default:
		return nil, fmt.Errorf("unknown value type %s", v.Type().String())
	}
}

// encodePtrAnchor returns an alias of the anchor that holds the pointer v,
// or nil when no anchor holds v or an alias of that anchor does not read v back.
//
// A decode reads an inline alias field, and each inline field inside it, only
// from the merge key of the mapping. So mergeReadsBack decides for a pointer in
// such a field. When the merge key already holds an alias of a pointer with an
// equal value, a later anchor of the name does not matter. The encodeStruct
// method then does not write the alias again.
//
// For any other pointer, anchorNameToRef must give the name of the anchor to v.
// A later anchor of the name does not matter to an inline field that shares the
// merge key with an inline alias field, when the key already holds an alias of
// v. The result is nil for the pointer of an inline field that leaves the merge
// key to another field.
//
// The result is nil for a pointer whose anchor forgetAnchorName removed. The
// encodeStruct method relies on that result, because it does not find an
// anchored pointer in the field then.
func (e *Encoder) encodePtrAnchor(v reflect.Value, column int) ast.Node {
	ref := newAnchorRef(v)
	if _, exists := e.getAnchor(ref); !exists {
		return nil
	}
	switch r := e.replaced; {
	case r.inAliasField():
		// mergeReadsBack clears the unnamed anchors of the structs around the
		// field when it reports true, so its call comes last.
		if !r.merge.ref.equalValue(ref) && !e.mergeReadsBack(ref) {
			return nil
		}
	case !e.aliasReadsBack(ref):
		if r == nil || r.merge.ref != ref || !e.sharesMergeKey(r, v, e.inlineEntries(v, &openValues{})) {
			return nil
		}
	case r != nil && e.leavesMergeKey(r, v):
		return nil
	}
	return e.encodeAlias(ref, column)
}

// aliasReadsBack reports whether an anchor holds ref and an alias of the
// anchor reads the value of ref.
func (e *Encoder) aliasReadsBack(ref anchorRef) bool {
	anchorName, exists := e.getAnchor(ref)
	return exists && e.anchorNameToRef[anchorName] == ref
}

// mergeReadsBack reports whether the pointer ref encodes as a merge of an alias
// in an inline alias field or in an inline field inside one. The last anchor of
// the name must hold the pointer, or one of the same type to a deeply equal
// value. The entries of other fields in the mapping of an unnamed inline anchor
// do not count, because a decode reads both fields only from a merge.
//
// A struct around the field might still put an unnamed anchor of that name on
// its mapping. When spareInlineAnchors reports that no such struct needs the
// anchor, mergeReadsBack clears the anchor of its inline fields. The alias then
// reads the anchor ahead of the struct.
func (e *Encoder) mergeReadsBack(ref anchorRef) bool {
	last, exists := e.anchorNameToRef[e.anchorRefToName[ref]]
	var spare []*StructField
	if exists && last == (anchorRef{}) && e.pending != nil {
		var ok bool
		if spare, ok = e.spareInlineAnchors(); !ok {
			return false
		}
		last = e.pending.ref
	}
	last.mixed = false
	if !last.equalValue(ref) {
		return false
	}
	for _, sf := range spare {
		// an earlier field can still make the encoder forget the pointer, and
		// the field of sf then writes a copy.
		sf.IsAutoAnchor = false
	}
	return true
}

// encodeAlias returns an alias of the last anchor that held ref.
func (e *Encoder) encodeAlias(ref anchorRef, column int) ast.Node {
	aliasName := e.anchorRefToName[ref]
	alias := ast.Alias(token.New("*", "*", e.pos(column)))
	alias.Value = ast.String(token.New(aliasName, aliasName, e.pos(column)))
	e.setSmartAlias(aliasName, ref)
	return alias
}

// anchoredPointer returns the pointer that encodeValue reaches first in v
// and that an anchor held. It reports false when v does not lead to such a
// pointer before a marshaler, a value of another kind, or a pointer that leads
// back to itself.
func (e *Encoder) anchoredPointer(v reflect.Value) (anchorRef, bool) {
	return e.firstPointer(v, func(ref anchorRef) bool {
		_, exists := e.getAnchor(ref)
		return exists
	})
}

// firstPointer returns the first pointer in v for which matches reports true. It
// searches the pointers that anchoredPointer does.
func (e *Encoder) firstPointer(v reflect.Value, matches func(ref anchorRef) bool) (anchorRef, bool) {
	var open openValues
	for !e.isInvalidValue(v) && !e.canEncodeByMarshaler(v) {
		if _, ok := open.enter(v); !ok {
			return anchorRef{}, false
		}
		switch v.Kind() {
		case reflect.Ptr:
			if ref := newAnchorRef(v); matches(ref) {
				return ref, true
			}
		case reflect.Interface:
		default:
			return anchorRef{}, false
		}
		v = v.Elem()
	}
	return anchorRef{}, false
}

func (e *Encoder) pos(column int) *token.Position {
	return &token.Position{
		Line:        e.line,
		Column:      column,
		Offset:      e.offset,
		IndentNum:   e.indentNum,
		IndentLevel: e.indentLevel,
	}
}

func (e *Encoder) encodeNil() *ast.NullNode {
	value := "null"
	return ast.Null(token.New(value, value, e.pos(e.column)))
}

func (e *Encoder) encodeInt(v int64) *ast.IntegerNode {
	value := strconv.FormatInt(v, 10)
	return ast.Integer(token.New(value, value, e.pos(e.column)))
}

func (e *Encoder) encodeUint(v uint64) *ast.IntegerNode {
	value := strconv.FormatUint(v, 10)
	return ast.Integer(token.New(value, value, e.pos(e.column)))
}

func (e *Encoder) encodeFloat(v float64, bitSize int) ast.Node {
	if v == math.Inf(0) {
		value := ".inf"
		return ast.Infinity(token.New(value, value, e.pos(e.column)))
	} else if v == math.Inf(-1) {
		value := "-.inf"
		return ast.Infinity(token.New(value, value, e.pos(e.column)))
	} else if math.IsNaN(v) {
		value := ".nan"
		return ast.Nan(token.New(value, value, e.pos(e.column)))
	}
	value := strconv.FormatFloat(v, 'g', -1, bitSize)
	if !strings.Contains(value, ".") && !strings.Contains(value, "e") {
		if e.autoInt {
			return ast.Integer(token.New(value, value, e.pos(e.column)))
		}
		// append x.0 suffix to keep float value context
		value = fmt.Sprintf("%s.0", value)
	}
	return ast.Float(token.New(value, value, e.pos(e.column)))
}

func (e *Encoder) isNeedQuoted(v string) bool {
	if e.isJSONStyle {
		return true
	}
	if e.useLiteralStyleIfMultiline && strings.ContainsAny(v, "\n\r") {
		return false
	}
	if e.isFlowStyle && strings.ContainsAny(v, `]},'"`) {
		return true
	}
	if e.isFlowStyle {
		for i := 0; i < len(v); i++ {
			if v[i] != ':' {
				continue
			}
			if i+1 < len(v) && v[i+1] == '/' {
				continue
			}
			return true
		}
	}
	if token.IsNeedQuoted(v) {
		return true
	}
	return false
}

func (e *Encoder) encodeString(v string, column int) *ast.StringNode {
	if e.isNeedQuoted(v) {
		if e.singleQuote {
			v = quoteWith(v, '\'')
		} else {
			v = strconv.Quote(v)
		}
	}
	return ast.String(token.New(v, v, e.pos(column)))
}

func (e *Encoder) encodeBool(v bool) *ast.BoolNode {
	value := strconv.FormatBool(v)
	return ast.Bool(token.New(value, value, e.pos(e.column)))
}

func (e *Encoder) encodeSlice(ctx context.Context, value reflect.Value) (*ast.SequenceNode, error) {
	if e.indentSequence {
		e.column += e.indentNum
		defer func() { e.column -= e.indentNum }()
	}
	column := e.column
	sequence := ast.Sequence(token.New("-", "-", e.pos(column)), e.isFlowStyle)
	for i := 0; i < value.Len(); i++ {
		node, err := e.encodeValue(ctx, value.Index(i), column)
		if err != nil {
			return nil, err
		}
		sequence.Values = append(sequence.Values, node)
	}
	return sequence, nil
}

func (e *Encoder) encodeArray(ctx context.Context, value reflect.Value) (*ast.SequenceNode, error) {
	if e.indentSequence {
		e.column += e.indentNum
		defer func() { e.column -= e.indentNum }()
	}
	column := e.column
	sequence := ast.Sequence(token.New("-", "-", e.pos(column)), e.isFlowStyle)
	for i := 0; i < value.Len(); i++ {
		node, err := e.encodeValue(ctx, value.Index(i), column)
		if err != nil {
			return nil, err
		}
		sequence.Values = append(sequence.Values, node)
	}
	return sequence, nil
}

// encodeMapItem encodes the key ahead of the value, in the order of the
// text, because an anchor in the value takes the name of one in the key.
func (e *Encoder) encodeMapItem(ctx context.Context, item MapItem, column int) (*ast.MappingValueNode, error) {
	keyNode, err := e.encodeMapKey(ctx, item.Key, column)
	if err != nil {
		return nil, err
	}
	return e.encodeMapItemValue(ctx, keyNode, item, column)
}

func (e *Encoder) encodeMapItemValue(ctx context.Context, keyNode ast.MapKeyNode, item MapItem, column int) (*ast.MappingValueNode, error) {
	v := reflect.ValueOf(item.Value)
	value, err := e.encodeValue(ctx, v, column)
	if err != nil {
		return nil, err
	}
	if e.isMapNode(value) {
		value.AddColumn(e.indentNum)
	}
	return ast.MappingValue(
		token.New("", "", e.pos(column)),
		keyNode,
		value,
	), nil
}

func (e *Encoder) encodeMapSlice(ctx context.Context, value MapSlice, column int) (*ast.MappingNode, error) {
	node := ast.Mapping(token.New("", "", e.pos(column)), e.isFlowStyle)
	replaced := e.takeReplaced()
	for _, item := range value {
		keyNode, err := e.encodeMapKey(ctx, item.Key, column)
		if err != nil {
			return nil, err
		}
		if replaced.replace(keyNode) {
			continue
		}
		itemValue := reflect.ValueOf(item.Value)
		if repeated, err := e.repeatsEntry(ctx, replaced, keyNode, itemValue, column); err != nil {
			return nil, err
		} else if repeated {
			continue
		}
		encoded, err := e.encodeMapItemValue(ctx, keyNode, item, column)
		if err != nil {
			return nil, err
		}
		replaced.record(keyNode, itemValue, encoded.Value)
		node.Values = append(node.Values, encoded)
	}
	return node, nil
}

// isMapNode reports whether node is a mapping, under the tags and anchors on
// it. The encoder indents such a node below its key.
func (e *Encoder) isMapNode(node ast.Node) bool {
	_, ok := keyCollection(node).(*ast.MappingNode)
	return ok
}

// keyCollection returns the sequence or the mapping of node, under the tags
// and anchors on it. It returns nil when node does not hold a collection
// there.
func keyCollection(node ast.Node) ast.Node {
	for {
		switch n := node.(type) {
		case *ast.AnchorNode:
			node = n.Value
		case *ast.TagNode:
			node = n.Value
		case *ast.SequenceNode, *ast.MappingNode:
			return n
		default:
			return nil
		}
	}
}

// explicitKey writes a map key whose node is a collection, under tags or
// anchors or bare, as an explicit key, in flow style. Go-yaml's parser
// refuses an implicit key of that form in a block mapping, as in
// "!t [a]: c" or "[a]: c". Go-yaml's parser refuses a block collection in
// an explicit key, as in "? - a", so the collection takes flow style. The
// "?" of the key sits at pos, the column of the mapping, because the
// position of the collection can lie at another column.
func explicitKey(node ast.Node, pos *token.Position) ast.MapKeyNode {
	switch n := keyCollection(node).(type) {
	case *ast.SequenceNode:
		n.IsFlowStyle = true
	case *ast.MappingNode:
		n.IsFlowStyle = true
	}
	key := ast.MappingKey(token.MappingKey(pos))
	key.Value = node
	return key
}

// encodeMapKey encodes key, the key of an entry of a Go map or of a
// MapItem, as a key node. It writes a key whose node is a collection as an
// explicit key, as explicitKey describes. It fails with the error of the
// encode of key, and it fails when the node of key is not a key node.
func (e *Encoder) encodeMapKey(ctx context.Context, key any, column int) (ast.MapKeyNode, error) {
	kn, err := e.encodeValue(ctx, reflect.ValueOf(key), column)
	if err != nil {
		return nil, err
	}
	if keyCollection(kn) != nil {
		return explicitKey(kn, e.pos(column)), nil
	}
	keyNode, ok := kn.(ast.MapKeyNode)
	if !ok {
		return nil, fmt.Errorf("a map key of type %T encodes to a %T, which is not a key", key, kn)
	}
	return keyNode, nil
}

func (e *Encoder) encodeMap(ctx context.Context, value reflect.Value, column int) (ast.Node, error) {
	node := ast.Mapping(token.New("", "", e.pos(column)), e.isFlowStyle)
	replaced := e.takeReplaced()
	type entry struct {
		k, v reflect.Value
		// The text that the entries sort by.
		text string
	}
	entries := make([]entry, 0, value.Len())
	for iter := value.MapRange(); iter.Next(); {
		entries = append(entries, entry{iter.Key(), iter.Value(), sortText("%v", iter.Key().Interface())})
	}
	sort.Slice(entries, func(i, j int) bool {
		if a, b := entries[i].text, entries[j].text; a != b {
			return a < b
		}
		ki, kj := entries[i].k.Interface(), entries[j].k.Interface()
		if a, b := fmt.Sprintf("%T", ki), fmt.Sprintf("%T", kj); a != b {
			return a < b
		}
		if a, b := sortText("%#v", ki), sortText("%#v", kj); a != b {
			return a < b
		}
		return sortText("%#v", entries[i].v.Interface()) < sortText("%#v", entries[j].v.Interface())
	})
	for _, ent := range entries {
		key, v := ent.k.Interface(), ent.v
		// the text holds the key first, and an anchor in the value takes
		// the name of one in the key.
		keyNode, err := e.encodeMapKey(ctx, key, column)
		if err != nil {
			return nil, err
		}
		if replaced.replace(keyNode) {
			continue
		}
		if repeated, err := e.repeatsEntry(ctx, replaced, keyNode, v, column); err != nil {
			return nil, err
		} else if repeated {
			continue
		}
		encoded, err := e.encodeValue(ctx, v, column)
		if err != nil {
			return nil, err
		}
		if e.isMapNode(encoded) {
			encoded.AddColumn(e.indentNum)
		}
		replaced.record(keyNode, v, encoded)
		keyText := ent.text
		vRef := e.toPointer(v)

		// during the second encoding, an anchor is assigned if it is found to be used by an alias.
		if aliasName, exists := e.getSmartAlias(vRef); exists {
			anchorName := aliasName
			anchorNode := ast.Anchor(token.New("&", "&", e.pos(column)))
			anchorNode.Name = ast.String(token.New(anchorName, anchorName, e.pos(column)))
			anchorNode.Value = encoded
			encoded = anchorNode
		}

		node.Values = append(node.Values, ast.MappingValue(
			nil,
			keyNode,
			encoded,
		))
		e.setSmartAnchor(vRef, keyText)
	}
	return node, nil
}

// IsZeroer is used to check whether an object is zero to determine
// whether it should be omitted when marshaling with the omitempty flag.
// One notable implementation is time.Time.
type IsZeroer interface {
	IsZero() bool
}

func (e *Encoder) isOmittedByOmitZero(v reflect.Value) bool {
	if e.refusesValue(v.Type()) {
		return v.IsZero()
	}
	kind := v.Kind()
	if v.CanInterface() {
		if z, ok := v.Interface().(IsZeroer); ok {
			if (kind == reflect.Ptr || kind == reflect.Interface) && v.IsNil() {
				return true
			}
			return z.IsZero()
		}
	}
	switch kind {
	case reflect.String:
		return len(v.String()) == 0
	case reflect.Interface, reflect.Ptr, reflect.Slice, reflect.Map:
		return v.IsNil()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return v.Int() == 0
	case reflect.Float32, reflect.Float64:
		return v.Float() == 0
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return v.Uint() == 0
	case reflect.Bool:
		return !v.Bool()
	case reflect.Struct:
		vt := v.Type()
		for i := v.NumField() - 1; i >= 0; i-- {
			if vt.Field(i).PkgPath != "" {
				continue // private field
			}
			if !e.isOmittedByOmitZero(v.Field(i)) {
				return false
			}
		}
		return true
	}
	return false
}

func (e *Encoder) isOmittedByOmitEmptyOption(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.String:
		return len(v.String()) == 0
	case reflect.Interface, reflect.Ptr:
		return v.IsNil()
	case reflect.Slice, reflect.Map:
		return v.Len() == 0
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return v.Int() == 0
	case reflect.Float32, reflect.Float64:
		return v.Float() == 0
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return v.Uint() == 0
	case reflect.Bool:
		return !v.Bool()
	}
	return false
}

// The current implementation of the omitempty tag combines the functionality of encoding/json's omitempty and omitzero tags.
// This stems from a historical decision to respect the implementation of gopkg.in/yaml.v2, but it has caused confusion,
// so we are working to integrate it into the functionality of encoding/json. (However, this will take some time.)
// In the current implementation, in addition to the exclusion conditions of omitempty,
// if a type implements IsZero, that implementation will be used.
// Furthermore, for non-pointer structs, if all fields are eligible for exclusion,
// the struct itself will also be excluded. These behaviors are originally the functionality of omitzero.
func (e *Encoder) isOmittedByOmitEmptyTag(v reflect.Value) bool {
	if e.refusesValue(v.Type()) {
		return v.IsZero()
	}
	kind := v.Kind()
	if z, ok := v.Interface().(IsZeroer); ok {
		if (kind == reflect.Ptr || kind == reflect.Interface) && v.IsNil() {
			return true
		}
		return z.IsZero()
	}
	switch kind {
	case reflect.String:
		return len(v.String()) == 0
	case reflect.Interface, reflect.Ptr:
		return v.IsNil()
	case reflect.Slice, reflect.Map:
		return v.Len() == 0
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return v.Int() == 0
	case reflect.Float32, reflect.Float64:
		return v.Float() == 0
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return v.Uint() == 0
	case reflect.Bool:
		return !v.Bool()
	case reflect.Struct:
		vt := v.Type()
		for i := v.NumField() - 1; i >= 0; i-- {
			if vt.Field(i).PkgPath != "" {
				continue // private field
			}
			if !e.isOmittedByOmitEmptyTag(v.Field(i)) {
				return false
			}
		}
		return true
	}
	return false
}

func (e *Encoder) encodeTime(v time.Time, column int) *ast.StringNode {
	value := v.Format(time.RFC3339Nano)
	if e.isJSONStyle {
		value = strconv.Quote(value)
	}
	return ast.String(token.New(value, value, e.pos(column)))
}

func (e *Encoder) encodeDuration(v time.Duration, column int) *ast.StringNode {
	value := v.String()
	if e.isJSONStyle {
		value = strconv.Quote(value)
	}
	return ast.String(token.New(value, value, e.pos(column)))
}

// newAnchor returns an anchor on value and the name that the callback of the
// MarshalAnchor option leaves on it. YAML allows one anchor on a node, so
// newAnchor returns an error for a value that already holds an anchor.
func (e *Encoder) newAnchor(anchorName string, value ast.Node, fieldValue reflect.Value, column int) (*ast.AnchorNode, string, error) {
	if inner, ok := value.(*ast.AnchorNode); ok {
		return nil, "", fmt.Errorf("the anchors %q and %q sit on one value", anchorName, inner.Name.String())
	}
	anchorNode := ast.Anchor(token.New("&", "&", e.pos(column)))
	anchorNode.Name = ast.String(token.New(anchorName, anchorName, e.pos(column)))
	anchorNode.Value = value
	if e.anchorCallback != nil {
		if err := e.anchorCallback(anchorNode, fieldValue.Interface()); err != nil {
			return nil, "", err
		}
		if snode, ok := anchorNode.Name.(*ast.StringNode); ok {
			anchorName = snode.Value
		}
	}
	return anchorNode, anchorName, nil
}

// encodeAnchor puts an anchor on value, the node of fieldValue. An alias after
// the value reads the last anchor of its name in the text, which can be one
// inside the value. So the encoder writes a later use of the pointer
// fieldValue in full when value holds an anchor of the same name.
func (e *Encoder) encodeAnchor(anchorName string, value ast.Node, fieldValue reflect.Value, column int) (*ast.AnchorNode, error) {
	anchorNode, anchorName, err := e.newAnchor(anchorName, value, fieldValue, column)
	if err != nil {
		return nil, err
	}
	e.takeAnchorName(anchorName, value, fieldValue)
	return anchorNode, nil
}

// takeAnchorName records that an anchor of the name sits on node, the node of
// v. A later use of a pointer v then encodes as an alias of the anchor. It
// reports false when node holds an anchor of the same name. An alias after
// node reads that inner anchor, so the name keeps the pointer of the inner
// anchor, and a later use of v encodes in full.
func (e *Encoder) takeAnchorName(name string, node ast.Node, v reflect.Value) bool {
	innerRef, isAliased := e.anchorNameToRef[name]
	delete(e.anchorNameToRef, name)
	if v.Kind() == reflect.Ptr {
		e.setAnchor(newAnchorRef(v), name)
	}
	if !holdsAnchor(node, name) {
		return true
	}
	delete(e.anchorNameToRef, name)
	if isAliased {
		e.anchorNameToRef[name] = innerRef
	}
	return false
}

// holdsAnchor reports whether an anchor of the name lies in node.
func holdsAnchor(node ast.Node, name string) bool {
	for _, anchor := range ast.Filter(ast.AnchorType, node) {
		if anchor.(*ast.AnchorNode).Name.String() == name {
			return true
		}
	}
	return false
}

// autoInlineAnchorName is the name of the anchor that the anchor option of an
// inline field puts on the mapping of the struct when it does not name one.
const autoInlineAnchorName = "anchor"

// inlineAnchor is the anchor that the anchor option of an inline field puts
// on the mapping of the struct, which holds the entries of the field.
type inlineAnchor struct {
	name string
	// The value of the inline field.
	value reflect.Value
	// The number of entries that the field wrote.
	written int
	// The keys of the field in the mapping. An earlier field can write a key
	// with the same value, and the key then belongs to both fields.
	keys map[ast.MapKeyNode]struct{}
	// Reports whether the field wrote a merge key.
	merges bool
	// Reports whether the key of another field replaced an entry.
	replaced bool
}

// newInlineAnchor returns the anchor of the name for the inline field that holds
// value.
func newInlineAnchor(name string, value reflect.Value) *inlineAnchor {
	return &inlineAnchor{name: name, value: value, keys: make(map[ast.MapKeyNode]struct{})}
}

// holdsOnlyField reports whether node, the mapping that holds the anchor,
// holds every entry of the field and no other entry. An alias after the
// mapping then reads the value of the field.
func (a *inlineAnchor) holdsOnlyField(node *ast.MappingNode) bool {
	return !a.replaced && a.written == len(node.Values)
}

// keepsAlias reports whether a later use of the pointer of the field encodes
// as an alias although node, the mapping that holds the anchor, holds
// entries of other fields. It does so when the type of the field can hold an
// inline alias field and node holds a merge key at any depth. The text of the
// pointer in full loses the value of such a field when a later anchor took the
// name of the alias. An alias of the pointer reads the merge key in node.
//
// The check does not tell which field wrote the merge key, and it runs before
// the encoder knows whether a later anchor takes the name. So the alias can
// read another value where the pointer in full reads back equal. The alias
// sets a nil inline alias field when only a sibling field wrote the merge
// key. It also reads the key of a sibling field in place of the same key of
// the merge.
func (a *inlineAnchor) keepsAlias(node *ast.MappingNode) bool {
	return a.readsBackInStruct() &&
		holdsInlineAlias(a.value.Type(), make(map[reflect.Type]struct{})) &&
		len(ast.Filter(ast.MergeKeyType, node)) > 0
}

// replacesMerged reports whether another field can replace an entry that the
// field merges. It does so when the field needs the merge key of node, the
// mapping that holds the anchor, and another field wrote a key of entries, the
// entries of the field. A decode reads that key in place of the merged one. A
// key does not count when the field holds the same entry.
//
// An inline alias field that holds a value merges keys that entries does not
// name, so each key of another field counts then. Such an inline alias field can
// also share the merge key that an earlier field wrote.
func (a *inlineAnchor) replacesMerged(node *ast.MappingNode, entries *inlineEntries) bool {
	merges := a.merges
	for _, entry := range node.Values {
		merges = merges || len(entries.set) > 0 && entry.Key.IsMergeKey()
	}
	if !merges {
		return false
	}
	for _, entry := range node.Values {
		if _, isOwn := a.keys[entry.Key]; isOwn || entry.Key.IsMergeKey() {
			continue
		}
		key := newEntryKey(entry.Key)
		if _, exists := entries.names[key.text]; entries.hasOthers || len(entries.set) > 0 || key.isScalar && exists {
			return true
		}
	}
	return false
}

// readsBackInStruct reports whether the field leads to a struct and no key of
// another field replaced an entry of it. A struct ignores the entries that it
// does not have a field for, but a map reads each entry as its own.
func (a *inlineAnchor) readsBackInStruct() bool {
	t := a.value.Type()
	for t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	return !a.replaced && t.Kind() == reflect.Struct
}

// holdsInlineAlias reports whether a value of type t can hold a struct with
// an inline alias field. The seen map holds the types that the search has
// reached.
func holdsInlineAlias(t reflect.Type, seen map[reflect.Type]struct{}) bool {
	if _, exists := seen[t]; exists {
		return false
	}
	seen[t] = struct{}{}
	switch t.Kind() {
	case reflect.Ptr, reflect.Slice, reflect.Array, reflect.Map:
		return holdsInlineAlias(t.Elem(), seen)
	case reflect.Struct:
		for i := 0; i < t.NumField(); i++ {
			field := t.Field(i)
			if isIgnoredStructField(field) {
				continue
			}
			if sf := structField(field); sf.IsInline && sf.IsAutoAlias || holdsInlineAlias(field.Type, seen) {
				return true
			}
		}
	}
	return false
}

// forgetInlineAnchorNames forgets each pointer whose anchor has the name of
// an anchor that an inline field of value puts on the mapping of the struct.
// A decode reads an alias of that name inside the mapping as null, and it
// does not read the earlier anchor after the mapping. So the encoder writes a
// later use of such a pointer in full. After the mapping, an inline alias
// field, or an inline field inside one, still merges an alias of an unnamed
// anchor that holds an equal value.
//
// It also clears the unnamed anchor of an inline field whose pointer an
// anchor holds already, because such a field writes an alias or a copy.
//
// It returns the pending anchor of value when the mapping might take the name
// of an unnamed anchor from another pointer, and nil otherwise. The replaced
// keys are those that the struct leaves out.
func (e *Encoder) forgetInlineAnchorNames(value reflect.Value, fieldMap StructFieldMap, replaced *replacedKeys) *pendingInlineAnchor {
	var pending *pendingInlineAnchor
	structType := value.Type()
	for i := 0; i < value.NumField(); i++ {
		field := structType.Field(i)
		if isIgnoredStructField(field) {
			continue
		}
		sf := fieldMap[field.Name]
		fieldValue := value.FieldByName(field.Name)
		if e.isOmittedField(sf, fieldValue) {
			// the field does not write its anchor.
			continue
		}
		if !sf.IsInline || sf.AnchorName == "" && !sf.IsAutoAnchor {
			continue
		}
		if sf.AnchorName != "" {
			e.forgetAnchorName(sf.AnchorName, anchorRef{})
			continue
		}
		if _, exists := e.anchoredPointer(fieldValue); exists {
			// an earlier field can still make the encoder forget the
			// pointer, and the field then writes a copy.
			sf.IsAutoAnchor = false
			continue
		}
		if ref, exists := e.anchorNameToRef[autoInlineAnchorName]; exists && pending == nil {
			pending = &pendingInlineAnchor{value: value, fieldMap: fieldMap, replaced: replaced, ref: ref}
			if ref == (anchorRef{}) && e.pending != nil {
				// a struct around value might take the name too.
				pending.ref, pending.outer = e.pending.ref, e.pending
			}
			// encodeStruct gives the name its pointer back when the mapping
			// does not get the anchor.
			e.anchorNameToRef[autoInlineAnchorName] = anchorRef{}
		}
	}
	return pending
}

// pendingInlineAnchor is a struct that the encoder writes and whose unnamed
// inline anchor might take the name from another pointer. The encoder does not
// know this before it reaches the inline field, because a value ahead of the
// field can anchor the pointer of the field.
type pendingInlineAnchor struct {
	value    reflect.Value
	fieldMap StructFieldMap
	// The keys that the struct leaves out.
	replaced *replacedKeys
	// The pointer that had the name ahead of the mapping.
	ref anchorRef
	// Reports whether an inline field put the anchor on the mapping.
	written bool
	// The pending struct around value that took the name from ref first, or nil
	// when ref got its anchor inside every such struct.
	outer *pendingInlineAnchor
	// The unnamed inline anchor fields whose pointer an earlier field of value
	// anchors, or nil before the first call of anchorsEarlier.
	earlier map[*StructField]struct{}
}

// spareInlineAnchors returns the unnamed inline anchor fields of the pending
// structs that took the name from the pointer ref of e.pending. It reports
// false when one of the mappings needs the anchor. That is so when the mapping
// holds the anchor already, or when no other anchor holds the pointer of a
// field and no earlier field of the struct anchors it.
func (e *Encoder) spareInlineAnchors() ([]*StructField, bool) {
	var spare []*StructField
	for p := e.pending; p != nil; p = p.outer {
		if p.written {
			return nil, false
		}
		for i := 0; i < p.value.NumField(); i++ {
			field := p.value.Type().Field(i)
			if isIgnoredStructField(field) {
				continue
			}
			sf, v := p.fieldMap[field.Name], p.value.Field(i)
			if !sf.IsInline || !sf.IsAutoAnchor || e.isOmittedField(sf, v) {
				continue
			}
			if _, anchored := e.anchoredPointer(v); !anchored && !e.anchorsEarlier(p, sf) {
				return nil, false
			}
			spare = append(spare, sf)
		}
	}
	return spare, true
}

// anchorsEarlier reports whether an earlier field of p anchors the pointer of
// the inline field sf, at any depth.
func (e *Encoder) anchorsEarlier(p *pendingInlineAnchor, sf *StructField) bool {
	if p.earlier == nil {
		p.earlier = make(map[*StructField]struct{})
		refs := make(map[anchorRef]struct{})
		var seen openValues
		for i := 0; i < p.value.NumField(); i++ {
			field := p.value.Type().Field(i)
			if isIgnoredStructField(field) {
				continue
			}
			sf, v := p.fieldMap[field.Name], p.value.Field(i)
			if e.isOmittedField(sf, v) || !sf.IsInline && p.replaced.leavesOut(e.encodeString(sf.RenderName, e.column)) {
				continue
			}
			if sf.IsInline {
				if _, exists := e.firstPointer(v, func(ref anchorRef) bool {
					_, exists := refs[ref]
					return exists
				}); exists {
					p.earlier[sf] = struct{}{}
				}
			}
			e.addFieldAnchors(refs, sf, v, &seen)
		}
	}
	_, exists := p.earlier[sf]
	return exists
}

// addFieldAnchors adds to refs each pointer that the field sf with the value v
// anchors, or that a field inside v does. The seen values are those that the
// search has reached, and it does not search them again.
func (e *Encoder) addFieldAnchors(refs map[anchorRef]struct{}, sf *StructField, v reflect.Value, seen *openValues) {
	if v.Kind() == reflect.Ptr && (sf.AnchorName != "" || sf.IsAutoAnchor) {
		refs[newAnchorRef(v)] = struct{}{}
	}
	e.addAnchors(refs, v, seen)
}

// addAnchors adds to refs each pointer that a field inside v anchors, as
// addFieldAnchors does.
func (e *Encoder) addAnchors(refs map[anchorRef]struct{}, v reflect.Value, seen *openValues) {
	if e.isInvalidValue(v) || e.canEncodeByMarshaler(v) {
		return
	}
	if _, ok := seen.enter(v); !ok {
		return
	}
	switch v.Kind() {
	case reflect.Ptr, reflect.Interface:
		e.addAnchors(refs, v.Elem(), seen)
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			e.addAnchors(refs, v.Index(i), seen)
		}
	case reflect.Map:
		for iter := v.MapRange(); iter.Next(); {
			e.addAnchors(refs, iter.Key(), seen)
			e.addAnchors(refs, iter.Value(), seen)
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			field := v.Type().Field(i)
			if isIgnoredStructField(field) {
				continue
			}
			if sf := structField(field); !e.isOmittedField(sf, v.Field(i)) {
				e.addFieldAnchors(refs, sf, v.Field(i), seen)
			}
		}
	}
}

// forgetAnchorName forgets each pointer whose anchor has the name, except
// for the pointer keep. The zero anchorRef keeps none.
func (e *Encoder) forgetAnchorName(name string, keep anchorRef) {
	for ref, anchorName := range e.anchorRefToName {
		if anchorName == name && ref != keep {
			delete(e.anchorRefToName, ref)
		}
	}
}

// encodeInlineAnchor puts anchor on node, the mapping of the struct. An alias
// after the mapping reads an anchor of the same name inside the mapping, or
// the whole mapping when the mapping does not hold one. A later use of the
// field's pointer can encode as an alias of this anchor only when the mapping
// holds exactly the entries of the field and no anchor of that name.
//
// The method forgets the pointers of the other anchors of the name, because an
// alias does not read them. A later field can then anchor such a pointer again.
func (e *Encoder) encodeInlineAnchor(anchor *inlineAnchor, node *ast.MappingNode, column int) (*ast.AnchorNode, error) {
	anchorNode, anchorName, err := e.newAnchor(anchor.name, node, anchor.value, column)
	if err != nil {
		return nil, err
	}
	if holdsAnchor(node, anchorName) {
		e.forgetAnchorName(anchorName, e.anchorNameToRef[anchorName])
		return anchorNode, nil
	}
	e.forgetAnchorName(anchorName, anchorRef{})
	if anchor.value.Kind() != reflect.Ptr || !anchor.holdsOnlyField(node) {
		return anchorNode, nil
	}
	e.setAnchor(newAnchorRef(anchor.value), anchorName)
	return anchorNode, nil
}

// isOmittedField reports whether the tag of the field sf or an option omits
// the field for the value v.
func (e *Encoder) isOmittedField(sf *StructField, v reflect.Value) bool {
	if (e.omitZero || sf.IsOmitZero) && e.isOmittedByOmitZero(v) {
		// omit encoding by omitzero tag or OmitZero option.
		return true
	}
	if e.omitEmpty && e.isOmittedByOmitEmptyOption(v) {
		// omit encoding by OmitEmpty option.
		return true
	}
	// omit encoding by omitempty tag.
	return sf.IsOmitEmpty && e.isOmittedByOmitEmptyTag(v)
}

// leavesMergeKey reports whether the encoder writes v, the pointer of the
// inline field of r, in full. It does so when the merge key of the mapping
// belongs to another field, or when a merge gives an inline alias field of v
// another value. It reports false when the other field merges an alias of v
// too and the text of v in full takes the merge key.
func (e *Encoder) leavesMergeKey(r *replacedKeys, v reflect.Value) bool {
	need := mergeNeeded
	if r.merge.key == nil {
		need = mergeUnneeded
		for o := r; o != nil; o = o.outer {
			need = max(need, e.fieldsNeedMergeKey(o.value, o.fieldMap, o.field.FieldName, &openValues{}))
		}
	}
	entries := e.inlineEntries(v, &openValues{})
	changesField := e.mergeChangesField(entries) && !e.siblingReadsMerge(r, entries)
	if need == mergeUnneeded && !entries.mergeSetsZeroField() && !changesField {
		return false
	}
	if e.sharesMergeKey(r, v, entries) {
		return false
	}
	// a pointer whose text in full loses the value of an inline alias field
	// keeps its alias, also when another field needs the merge key or the merge
	// sets a zero field. When the merge changes a field that holds a value, v
	// does not leave the merge key to the other field, because the alias takes
	// the key too.
	isInline := need == mergePossible && !changesField
	return !e.copyNeedsAlias(reflect.Indirect(v), isInline, &openValues{})
}

// inAliasField reports whether the field of r is an inline alias field or sits
// inside one. A decode reads such a field only from the merge key.
func (r *replacedKeys) inAliasField() bool {
	for o := r; o != nil; o = o.outer {
		if o.field.IsAutoAlias {
			return true
		}
	}
	return false
}

// sharesMergeKey reports whether one merge key reads back both v, the pointer of
// the inline field of r, and an inline alias field beside it that merges an
// alias of v. It reports false when the text of v in full leaves the merge key
// to the other field. It also reports false when the merge can change an inline
// alias field inside v, whose entries are n. The encode then fails in place of a
// merge that can read back another value.
func (e *Encoder) sharesMergeKey(r *replacedKeys, v reflect.Value, n *inlineEntries) bool {
	if !e.copyNeedsAlias(reflect.Indirect(v), true, &openValues{}) {
		return false
	}
	if e.mergeChangesInner(n, &openValues{}) {
		return false
	}
	return e.siblingAlias(r, func(field reflect.Value) bool {
		ref, exists := e.mergedPointer(field, &openValues{})
		return exists && ref == newAnchorRef(v)
	})
}

// mergeChangesInner reports whether a merge of an alias of the pointer can
// change an inline alias field of the pointer, or one inside such a field at any
// depth. In the anchored value, an inline alias field reads the mapping that the
// merge key around it names. Below the merge, it reads the mapping that holds
// that merge key, which can add an entry of its own. So the function compares
// the fields of each level with the names of the level around it. The open
// values are the places of the fields around n.
func (e *Encoder) mergeChangesInner(n *inlineEntries, open *openValues) bool {
	for _, t := range n.zero {
		if n.changeRead(t, make(map[reflect.Type]struct{})) {
			return true
		}
	}
	for _, field := range n.set {
		if n.readsEntry(field.Type(), true, make(map[reflect.Type]struct{})) {
			return true
		}
		if !field.CanAddr() {
			// an interface holds the struct of the field, so a decode does
			// not read the struct back.
			return true
		}
		opened, ok := open.enter(field.Addr())
		if !ok {
			return true
		}
		inner := e.inlineEntries(field, &openValues{})
		inner.addOuter(n)
		// the mapping of n holds a merge key, and a zero field of inner reads
		// it.
		changes := inner.mergeSetsZeroField() || e.mergeChangesInner(inner, open)
		open.leave(opened)
		if changes {
			return true
		}
	}
	return false
}

// inlineEntries tells what the pointer of an inline field holds. The fields of
// the pointer decode from the mapping that holds the entry of the inline field.
// So an inline alias field of the pointer reads the merge key of that mapping,
// also when the key merges an alias of the pointer.
type inlineEntries struct {
	// The types of the inline alias fields that are zero.
	zero []reflect.Type
	// The inline alias fields that hold a value.
	set []reflect.Value
	// The names of the fields that are not inline, also of those that the
	// encoder omits.
	names map[string]struct{}
	// Reports whether an inline map or an inline marshaler can write keys
	// that names does not hold.
	hasOthers bool
	// Reports whether an inline field without the alias option holds a
	// pointer. The text of the entries can hold a merge of that pointer.
	hasPointer bool
}

// addOuter adds the names of outer, the entries around the inline alias field
// that n belongs to, when an inline field of outer holds a pointer. A merge of
// that pointer puts one more mapping between the merge key of outer and the
// mapping that the fields of n read. The names of outer hold the keys of that
// mapping.
func (n *inlineEntries) addOuter(outer *inlineEntries) {
	if !outer.hasPointer {
		return
	}
	n.hasPointer = true
	n.hasOthers = n.hasOthers || outer.hasOthers
	for name := range outer.names {
		n.names[name] = struct{}{}
	}
}

// mergeSetsZeroField reports whether a merge of an alias of the pointer sets an
// inline alias field that is zero in it. It reports false when another inline
// alias field holds a value, because the pointer in full loses that value or
// merges an alias too.
func (n *inlineEntries) mergeSetsZeroField() bool {
	return len(n.zero) > 0 && len(n.set) == 0
}

// mergeChangesField reports whether a merge of an alias of the pointer can give
// an inline alias field that holds a value another one. The field then reads
// the other entries of the pointer too. It reports false when one such field
// writes more than a merge of one alias, because the text in full loses the
// other entries of that field.
func (e *Encoder) mergeChangesField(n *inlineEntries) bool {
	changes := false
	for _, v := range n.set {
		ref, exists := e.mergedPointer(v, &openValues{})
		if !exists || !e.writesOnlyMerge(v, ref, &openValues{}) {
			return false
		}
		changes = changes || n.changeRead(v.Type(), make(map[reflect.Type]struct{}))
	}
	return changes
}

// siblingReadsMerge reports whether an inline alias field beside the field of r
// holds a value and can read an entry of n. Without an anchor, such a field can
// read its value back only from a merge of the pointer. The text of the pointer
// in full holds the entries as plain keys, so the field loses them.
func (e *Encoder) siblingReadsMerge(r *replacedKeys, n *inlineEntries) bool {
	return e.siblingAlias(r, func(field reflect.Value) bool {
		return !field.IsZero() && n.changeRead(field.Type(), make(map[reflect.Type]struct{}))
	})
}

// siblingAlias reports whether matches reports true for the value of an inline
// alias field beside the field of r. It also passes the inline alias fields
// inside an inline field beside the field of r, at any inline depth.
func (e *Encoder) siblingAlias(r *replacedKeys, matches func(field reflect.Value) bool) bool {
	for o := r; o != nil; o = o.outer {
		for name, sf := range o.fieldMap {
			if !sf.IsInline || name == o.field.FieldName {
				continue
			}
			v := o.value.FieldByName(name)
			if e.isOmittedField(sf, v) {
				continue
			}
			set := []reflect.Value{v}
			if !sf.IsAutoAlias {
				set = e.inlineEntries(v, &openValues{}).set
			}
			for _, field := range set {
				if matches(field) {
					return true
				}
			}
		}
	}
	return false
}

// writesOnlyMerge reports whether v, the value of an inline alias field, does
// not write an entry that a merge of an alias of ref leaves out. It reports
// false for a struct with an inline alias field that holds a value. A decode
// reads that inner field from the merge key of the mapping that the merge
// names, so an alias of ref does not read it back. The open values are the
// pointers around v.
func (e *Encoder) writesOnlyMerge(v reflect.Value, ref anchorRef, open *openValues) bool {
	if got, anchored := e.anchoredPointer(v); anchored {
		return got == ref
	}
	for !e.isInvalidValue(v) && !e.canEncodeByMarshaler(v) && (v.Kind() == reflect.Ptr || v.Kind() == reflect.Interface) {
		opened, ok := open.enter(v)
		if !ok {
			return false
		}
		defer open.leave(opened)
		v = v.Elem()
	}
	switch {
	case e.isInvalidValue(v):
		return true
	case e.canEncodeByMarshaler(v):
		return false
	case v.Kind() == reflect.Map:
		return v.Len() == 0
	case v.Kind() != reflect.Struct:
		return false
	}
	for i := 0; i < v.NumField(); i++ {
		field := v.Type().Field(i)
		if isIgnoredStructField(field) {
			continue
		}
		sf, fieldValue := structField(field), v.Field(i)
		if e.isOmittedField(sf, fieldValue) || sf.IsInline && sf.IsAutoAlias && fieldValue.IsZero() {
			// the text in full does not write the field.
			continue
		}
		if !sf.IsInline || sf.IsAutoAlias || !e.writesOnlyMerge(fieldValue, ref, open) {
			return false
		}
	}
	return true
}

// changeRead reports whether an inline alias field of type t can read one value
// from the mapping of the pointer and another from the mapping that its merge
// key names. The values can differ when a field of t reads an entry of n. They
// can also differ when t has an inline alias field, because that field reads
// the merge key itself, which the two mappings do not share. An unmarshaler
// reads the whole mapping, so it can read a key that no field of t names. The
// seen map holds the types that the search has reached.
func (n *inlineEntries) changeRead(t reflect.Type, seen map[reflect.Type]struct{}) bool {
	return n.readsEntry(t, false, seen)
}

// readsEntry reports whether a field of type t can read an entry of n, as
// changeRead does. When skipAlias is true, it does not count the inline alias
// fields inside t.
func (n *inlineEntries) readsEntry(t reflect.Type, skipAlias bool, seen map[reflect.Type]struct{}) bool {
	if _, exists := seen[t]; exists {
		return false
	}
	seen[t] = struct{}{}
	if canDecodeByUnmarshaler(t) {
		return true
	}
	switch t.Kind() {
	case reflect.Ptr:
		return n.readsEntry(t.Elem(), skipAlias, seen)
	case reflect.Struct:
	default:
		// a map reads each entry.
		return n.hasOthers || len(n.names) > 0
	}
	if n.hasOthers {
		return true
	}
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		if isIgnoredStructField(field) {
			continue
		}
		sf := structField(field)
		switch {
		case !sf.IsInline:
			if _, exists := n.names[sf.RenderName]; exists {
				return true
			}
		case sf.IsAutoAlias:
			if !skipAlias {
				return true
			}
		case n.readsEntry(field.Type, skipAlias, seen):
			return true
		}
	}
	return false
}

// canDecodeByUnmarshaler reports whether a decode hands the mapping of a value
// of type t to a method of the type. It does not count an UnmarshalText method,
// which a decode does not call for a mapping.
func canDecodeByUnmarshaler(t reflect.Type) bool {
	switch reflect.New(t).Interface().(type) {
	case BytesUnmarshalerContext,
		BytesUnmarshaler,
		InterfaceUnmarshalerContext,
		InterfaceUnmarshaler,
		NodeUnmarshaler,
		NodeUnmarshalerContext:
		return true
	}
	return false
}

// inlineEntries returns the entries of v, the value of an inline field. It
// searches the inline fields of v at any depth, also those that the encoder
// omits, because a decode reads them. It does not search the open values, which
// are the pointers around v.
func (e *Encoder) inlineEntries(v reflect.Value, open *openValues) *inlineEntries {
	entries := &inlineEntries{names: make(map[string]struct{})}
	e.addInlineEntries(entries, v, open)
	return entries
}

// addInlineEntries adds the entries of v to entries, as inlineEntries does.
func (e *Encoder) addInlineEntries(entries *inlineEntries, v reflect.Value, open *openValues) {
	for !e.isInvalidValue(v) && !e.canEncodeByMarshaler(v) && (v.Kind() == reflect.Ptr || v.Kind() == reflect.Interface) {
		opened, ok := open.enter(v)
		if !ok {
			return
		}
		defer open.leave(opened)
		v = v.Elem()
	}
	if e.isInvalidValue(v) {
		return
	}
	if v.Kind() != reflect.Struct || e.canEncodeByMarshaler(v) {
		entries.hasOthers = true
		return
	}
	for i := 0; i < v.NumField(); i++ {
		field := v.Type().Field(i)
		if isIgnoredStructField(field) {
			continue
		}
		sf, fieldValue := structField(field), v.Field(i)
		switch {
		case !sf.IsInline:
			entries.names[sf.RenderName] = struct{}{}
		case !sf.IsAutoAlias:
			entries.hasPointer = entries.hasPointer || fieldValue.Kind() != reflect.Struct
			e.addInlineEntries(entries, fieldValue, open)
		case fieldValue.IsZero():
			entries.zero = append(entries.zero, fieldValue.Type())
		default:
			entries.set = append(entries.set, fieldValue)
		}
	}
}

// needsMergeKey returns how much v, the value of the inline field sf, needs
// the merge key of the mapping. A decode reads an inline alias field only
// from that key. It gives an alias in the key to such a field also when the
// encoder omits the field. An inline struct needs the key as much as its
// inline fields do. An omitted inline struct counts when it has a zero inline
// alias field, because a merge sets that field.
//
// An inline pointer needs the key when an alias reads it back and its text in
// full has one of two faults. The text does not leave the key to another field,
// or it loses the value of an inline alias field.
//
// The open values are the pointers around v. The fields of a pointer among them
// do not count again.
func (e *Encoder) needsMergeKey(sf *StructField, v reflect.Value, open *openValues) mergeNeed {
	isOmitted := e.isOmittedField(sf, v)
	switch {
	case sf.IsAutoAlias && (isOmitted || e.isInvalidValue(v)):
		return mergePossible
	case sf.IsAutoAlias:
		if _, exists := e.mergedPointer(v, &openValues{}); exists {
			return mergeNeeded
		}
		return mergePossible
	case isOmitted:
		if len(e.inlineEntries(v, open).zero) > 0 {
			return mergePossible
		}
		return mergeUnneeded
	}
	if ref, anchored := e.anchoredPointer(v); anchored && e.aliasReadsBack(ref) && e.copyNeedsAlias(v, true, &openValues{}) {
		return mergeNeeded
	}
	for !e.isInvalidValue(v) {
		if e.canEncodeByMarshaler(v) {
			return mergePossible
		}
		switch v.Kind() {
		case reflect.Ptr, reflect.Interface:
			opened, ok := open.enter(v)
			if !ok {
				return mergeUnneeded
			}
			defer open.leave(opened)
			v = v.Elem()
			continue
		case reflect.Struct:
			// encodeStruct returns the error of a type without a field map.
			if fieldMap, err := structFieldMap(v.Type()); err == nil {
				return e.fieldsNeedMergeKey(v, fieldMap, "", open)
			}
		}
		break
	}
	return mergeUnneeded
}

// fieldsNeedMergeKey returns the highest result of needsMergeKey for the
// inline fields of the struct value other than the one named except. The open
// values are the pointers around the struct.
func (e *Encoder) fieldsNeedMergeKey(value reflect.Value, fieldMap StructFieldMap, except string, open *openValues) mergeNeed {
	need := mergeUnneeded
	for name, sf := range fieldMap {
		if sf.IsInline && name != except {
			need = max(need, e.needsMergeKey(sf, value.FieldByName(name), open))
		}
	}
	return need
}

// mergedPointer returns the anchored pointer that v, the value of an inline
// alias field, merges into the mapping. The pointer is v itself, or the value
// of an inline field of the struct that v leads to, at any inline depth. The
// open values are the pointers around v, whose fields it does not search again.
func (e *Encoder) mergedPointer(v reflect.Value, open *openValues) (anchorRef, bool) {
	if ref, anchored := e.anchoredPointer(v); anchored {
		return ref, true
	}
	for v.Kind() == reflect.Ptr || v.Kind() == reflect.Interface {
		if e.isInvalidValue(v) || e.canEncodeByMarshaler(v) {
			return anchorRef{}, false
		}
		opened, ok := open.enter(v)
		if !ok {
			return anchorRef{}, false
		}
		defer open.leave(opened)
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct || e.canEncodeByMarshaler(v) {
		return anchorRef{}, false
	}
	for i := 0; i < v.NumField(); i++ {
		field := v.Type().Field(i)
		if isIgnoredStructField(field) {
			continue
		}
		sf := structField(field)
		if !sf.IsInline || e.isOmittedField(sf, v.Field(i)) {
			continue
		}
		if ref, exists := e.mergedPointer(v.Field(i), open); exists {
			return ref, true
		}
	}
	return anchorRef{}, false
}

// copyNeedsAlias reports whether v, written in full, holds an inline alias
// field that makes an alias of v the better text. After a later anchor took the
// name of the pointer in that field, the field can write the pointer in full. A
// decode reads the field only from a merge, so that text loses its value. When
// isInline reports that v writes its entries into the mapping of a struct, a
// merge in the field takes the merge key of that mapping. The text in full then
// does not leave the key to another field. The open values are the pointers, the
// maps, and the slices around v, which it does not search again.
func (e *Encoder) copyNeedsAlias(v reflect.Value, isInline bool, open *openValues) bool {
	if e.isInvalidValue(v) || e.canEncodeByMarshaler(v) {
		return false
	}
	opened, ok := open.enter(v)
	if !ok {
		return false
	}
	defer open.leave(opened)
	switch v.Kind() {
	case reflect.Ptr, reflect.Slice, reflect.Map:
		if !isInline && e.aliasReadsBack(newAnchorRef(v)) {
			// the text in full holds an alias of v.
			return false
		}
	}
	switch v.Kind() {
	case reflect.Ptr, reflect.Interface:
		return e.copyNeedsAlias(v.Elem(), isInline, open)
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			if e.copyNeedsAlias(v.Index(i), false, open) {
				return true
			}
		}
	case reflect.Map:
		for iter := v.MapRange(); iter.Next(); {
			if e.copyNeedsAlias(iter.Key(), false, open) || e.copyNeedsAlias(iter.Value(), false, open) {
				return true
			}
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			field := v.Type().Field(i)
			if isIgnoredStructField(field) {
				continue
			}
			sf, fieldValue := structField(field), v.Field(i)
			if e.isOmittedField(sf, fieldValue) {
				continue
			}
			if sf.IsInline && sf.IsAutoAlias {
				if ref, exists := e.mergedPointer(fieldValue, &openValues{}); exists {
					if isInline || !e.aliasReadsBack(ref) {
						return true
					}
					continue
				}
			}
			if e.copyNeedsAlias(fieldValue, isInline && sf.IsInline, open) {
				return true
			}
		}
	}
	return false
}

// dropCopiedEntries removes from node each entry of copied whose key another
// entry repeats. The entries of copied stand in for a merge of an alias, and
// a key of the mapping overrides a merged one. When only entries of copied
// share a key, it keeps the first of them.
func dropCopiedEntries(node *ast.MappingNode, copied copiedKeys) {
	if len(copied) == 0 {
		return
	}
	// The keys that a later entry of copied must not repeat.
	own := make(map[entryKey]struct{})
	for _, entry := range node.Values {
		if _, exists := copied[entry.Key]; !exists {
			own[newEntryKey(entry.Key)] = struct{}{}
		}
	}
	values := make([]*ast.MappingValueNode, 0, len(node.Values))
	for _, entry := range node.Values {
		anchor, isCopied := copied[entry.Key]
		if isCopied {
			key := newEntryKey(entry.Key)
			if _, exists := own[key]; exists {
				if anchor != nil {
					anchor.replaced = true
				}
				continue
			}
			own[key] = struct{}{}
		}
		values = append(values, entry)
	}
	node.Values = values
}

// checkMergeKey returns an error when node, the mapping of merge, holds the
// string key "<<". A decode reads that key and the merge key as one, so one
// mapping cannot hold both. The check reads the key of merge and not a merge
// key in node, because the string key can replace the merge key in node.
func checkMergeKey(node *ast.MappingNode, merge *mergeKey) error {
	if merge.key == nil {
		return nil
	}
	for _, entry := range node.Values {
		if !entry.Key.IsMergeKey() && newEntryKey(entry.Key) == newEntryKey(merge.key) {
			return errTwoEntries(merge.key)
		}
	}
	return nil
}

// checkAliasName returns an error when the alias option of the field sf names
// another anchor than got.
func checkAliasName(sf *StructField, got string) error {
	if sf.AliasName != got {
		return fmt.Errorf("expected alias name is %q but got %q", sf.AliasName, got)
	}
	return nil
}

func (e *Encoder) encodeStruct(ctx context.Context, value reflect.Value, column int) (ast.Node, error) {
	node := ast.Mapping(token.New("", "", e.pos(column)), e.isFlowStyle)
	structType := value.Type()
	fieldMap, err := structFieldMap(structType)
	if err != nil {
		return nil, err
	}
	if e.noAnchors {
		for _, sf := range fieldMap {
			sf.AnchorName, sf.IsAutoAnchor = "", false
		}
	}
	replaced := e.takeReplaced()
	autoInlineRef := e.anchorNameToRef[autoInlineAnchorName]
	pending := e.forgetInlineAnchorNames(value, fieldMap, replaced)
	if pending != nil {
		outer := e.pending
		e.pending = pending
		defer func() { e.pending = outer }()
	}
	merge := &mergeKey{}
	var written writtenEntries
	if replaced != nil {
		merge, written = replaced.merge, replaced.written
	}
	var autoAnchor, namedAnchor *inlineAnchor
	copied := make(copiedKeys)
	for i := 0; i < value.NumField(); i++ {
		field := structType.Field(i)
		if isIgnoredStructField(field) {
			continue
		}
		fieldValue := value.FieldByName(field.Name)
		sf := fieldMap[field.Name]
		if e.isOmittedField(sf, fieldValue) {
			continue
		}
		if sf.IsInline && sf.IsAutoAlias && fieldValue.IsZero() && replaced.isInCopy() {
			// a decode reads the field only from a merge, so its zero
			// entries do not read back. They can hide the entries of
			// another field.
			continue
		}
		var key ast.MapKeyNode = e.encodeString(sf.RenderName, column)
		if !sf.IsInline && replaced.replace(key) {
			continue
		}
		if !sf.IsInline {
			if repeated, err := e.repeatsEntry(ctx, replaced, key, fieldValue, column); err != nil {
				return nil, err
			} else if repeated {
				continue
			}
		}
		ve := e
		if !e.isFlowStyle && sf.IsFlow {
			ve = &Encoder{}
			*ve = *e
			ve.isFlowStyle = true
		}
		var fieldReplaced *replacedKeys
		if sf.IsInline {
			if written == nil {
				written = make(writtenEntries)
			}
			fieldReplaced = &replacedKeys{
				value:    value,
				fieldMap: fieldMap,
				field:    sf,
				outer:    replaced,
				merge:    merge,
				written:  written,
			}
			inline := *ve
			inline.replaced = fieldReplaced
			ve = &inline
		}
		ref, anchored := e.anchoredPointer(fieldValue)
		switch {
		case anchored:
			// the field writes an alias or a copy without an anchor.
			sf.AnchorName, sf.IsAutoAnchor = "", false
			if sf.IsInline && sf.AliasName != "" && e.aliasReadsBack(ref) {
				// the check also covers a pointer that the field writes in
				// full, because it leaves the merge key to another field.
				if err := checkAliasName(sf, e.anchorRefToName[ref]); err != nil {
					return nil, err
				}
			}
		case sf.IsInline:
		case sf.AnchorName != "":
			delete(e.anchorNameToRef, sf.AnchorName)
		case sf.IsAutoAnchor:
			delete(e.anchorNameToRef, sf.RenderName)
		}
		encoded, err := ve.encodeValue(ctx, fieldValue, column)
		if err != nil {
			return nil, err
		}
		if e.isMapNode(encoded) {
			encoded.AddColumn(e.indentNum)
		}
		if !sf.IsInline {
			replaced.record(key, fieldValue, encoded)
		}
		switch {
		case encoded.Type() == ast.AliasType:
			if sf.AliasName != "" {
				alias, ok := encoded.(*ast.AliasNode)
				if !ok {
					return nil, errors.ErrUnexpectedNodeType(encoded.Type(), ast.AliasType, encoded.GetToken())
				}
				if err := checkAliasName(sf, alias.Value.String()); err != nil {
					return nil, err
				}
			}
			if sf.IsInline {
				if anchored && (merge.ref == ref || fieldReplaced.inAliasField() && merge.ref.equalValue(ref)) {
					// a decode reads the field from the merge key of the
					// mapping, whose alias reads the same value.
					continue
				}
				// if both used alias and inline, output `<<: *alias`
				key = ast.MergeKey(token.New("<<", "<<", e.pos(column)))
				if err := merge.set(key, ref); err != nil {
					return nil, err
				}
				fieldReplaced.record(key, reflect.Value{}, encoded)
			}
		case sf.AnchorName != "" && !sf.IsInline:
			anchorNode, err := e.encodeAnchor(sf.AnchorName, encoded, fieldValue, column)
			if err != nil {
				return nil, err
			}
			encoded = anchorNode
		case sf.IsInline:
			prevAnchor := namedAnchor
			var fieldAnchor *inlineAnchor
			switch {
			case sf.AnchorName != "":
				fieldAnchor = newInlineAnchor(sf.AnchorName, fieldValue)
				namedAnchor = fieldAnchor
			case sf.IsAutoAnchor:
				fieldAnchor = newInlineAnchor(autoInlineAnchorName, fieldValue)
				autoAnchor = fieldAnchor
				if pending != nil {
					pending.written = true
				}
			}
			if namedAnchor != nil && (autoAnchor != nil || prevAnchor != nil && prevAnchor.name != namedAnchor.name) {
				return nil, fmt.Errorf("inline fields put the anchor %q and another anchor on one mapping", namedAnchor.name)
			}
			if anchor, ok := encoded.(*ast.AnchorNode); ok {
				return nil, fmt.Errorf("inline value holds the anchor %q on its mapping", anchor.Name.String())
			}
			mapNode, ok := encoded.(ast.MapNode)
			if !ok {
				// if an inline field is null, skip encoding it
				if _, ok := encoded.(*ast.NullNode); ok {
					continue
				}
				return nil, errors.New("inline value is must be map or struct type")
			}
			mapIter := mapNode.MapRange()
			for mapIter.Next() {
				mapKey := mapIter.Key()
				mapValue := mapIter.Value()
				if fieldReplaced.replace(mapKey) {
					// if declared the same key name, skip encoding this field
					continue
				}
				if mapKey.IsMergeKey() {
					if err := merge.set(mapKey, anchorRef{}); err != nil {
						return nil, err
					}
				}
				mapKey.AddColumn(-e.indentNum)
				mapValue.AddColumn(-e.indentNum)
				// each entry of a flow mapping starts at a column of its own.
				mapKey.GetToken().Position.Column = column
				if !fieldReplaced.checked {
					if first, exists := fieldReplaced.earlier(mapKey); !exists {
						fieldReplaced.record(mapKey, reflect.Value{}, mapValue)
					} else if sameNode(first.key, mapKey) && sameNode(first.node, mapValue) {
						// the mapping holds the same entry.
						fieldReplaced.share(first.key)
						continue
					} else {
						return nil, errTwoEntries(mapKey)
					}
				}
				node.Values = append(node.Values, ast.MappingValue(nil, mapKey, mapValue))
				if _, isCopied := fieldReplaced.copied[mapKey]; isCopied || fieldReplaced.isCopy {
					copied[mapKey] = fieldAnchor
				}
				if fieldAnchor != nil {
					fieldAnchor.written++
					fieldAnchor.keys[mapKey] = struct{}{}
					fieldAnchor.merges = fieldAnchor.merges || mapKey.IsMergeKey()
				}
			}
			if fieldAnchor != nil {
				fieldAnchor.replaced = fieldReplaced.found
				for _, key := range fieldReplaced.shared {
					fieldAnchor.keys[key] = struct{}{}
				}
			}
			continue
		case sf.IsAutoAnchor:
			anchorNode, err := e.encodeAnchor(sf.RenderName, encoded, fieldValue, column)
			if err != nil {
				return nil, err
			}
			encoded = anchorNode
		}
		node.Values = append(node.Values, ast.MappingValue(nil, key, encoded))
	}
	dropCopiedEntries(node, copied)
	if replaced != nil {
		// a field of the outer struct can still replace an entry of node, so
		// the encode of that struct checks the merge key.
		replaced.copied = copied
	} else if err := checkMergeKey(node, merge); err != nil {
		return nil, err
	}
	if ref, exists := e.anchorNameToRef[autoInlineAnchorName]; exists && ref == (anchorRef{}) && autoAnchor == nil {
		// the mapping has no unnamed anchor, and no value in it took the
		// name.
		e.anchorNameToRef[autoInlineAnchorName] = autoInlineRef
	}
	if namedAnchor != nil {
		return e.encodeInlineAnchor(namedAnchor, node, column)
	}
	if autoAnchor != nil {
		anchorName := autoAnchor.name
		anchorNode := ast.Anchor(token.New("&", "&", e.pos(column)))
		anchorNode.Name = ast.String(token.New(anchorName, anchorName, e.pos(column)))
		anchorNode.Value = node
		if e.anchorCallback != nil {
			if err := e.anchorCallback(anchorNode, value.Addr().Interface()); err != nil {
				return nil, err
			}
			if snode, ok := anchorNode.Name.(*ast.StringNode); ok {
				anchorName = snode.Value
			}
		}
		if ref, exists := e.anchorNameToRef[autoInlineAnchorName]; exists && ref == (anchorRef{}) && anchorName != autoInlineAnchorName {
			// the callback gave the anchor another name.
			e.anchorNameToRef[autoInlineAnchorName] = autoInlineRef
		}
		if e.takeAnchorName(anchorName, node, autoAnchor.value) &&
			!autoAnchor.holdsOnlyField(node) && !autoAnchor.keepsAlias(node) {
			// only an inline alias field, or an inline field inside one, can
			// still merge the anchor.
			ref, exists := e.anchorNameToRef[anchorName]
			delete(e.anchorNameToRef, anchorName)
			if exists && autoAnchor.replacesMerged(node, e.inlineEntries(autoAnchor.value, &openValues{})) {
				autoAnchor.replaced = true
			}
			if exists && autoAnchor.readsBackInStruct() {
				ref.mixed = true
				e.anchorNameToRef[anchorName] = ref
			}
		}
		return anchorNode, nil
	}
	return node, nil
}

func (e *Encoder) toPointer(v reflect.Value) anchorRef {
	if e.isInvalidValue(v) {
		return anchorRef{}
	}

	switch v.Type().Kind() {
	case reflect.Ptr:
		return newAnchorRef(v)
	case reflect.Interface:
		return e.toPointer(v.Elem())
	case reflect.Slice:
		return newAnchorRef(v)
	case reflect.Map:
		return newAnchorRef(v)
	}
	return anchorRef{}
}

func (e *Encoder) clearSmartAnchorRef() {
	if !e.enableSmartAnchor {
		return
	}
	e.anchorRefToName = make(map[anchorRef]string)
	e.anchorNameMap = make(map[string]struct{})
	e.anchorNameToRef = make(map[string]anchorRef)
}

func (e *Encoder) setSmartAnchor(ref anchorRef, name string) {
	if !e.enableSmartAnchor {
		return
	}
	e.setAnchor(ref, e.generateAnchorName(name))
}

func (e *Encoder) setAnchor(ref anchorRef, name string) {
	if ref.ptr == nil {
		return
	}
	if name == "" {
		return
	}
	e.anchorRefToName[ref] = name
	e.anchorNameMap[name] = struct{}{}
	e.anchorNameToRef[name] = ref
}

func (e *Encoder) generateAnchorName(base string) string {
	if _, exists := e.anchorNameMap[base]; !exists {
		return base
	}
	for i := 1; i < 100; i++ {
		name := base + strconv.Itoa(i)
		if _, exists := e.anchorNameMap[name]; exists {
			continue
		}
		return name
	}
	return ""
}

func (e *Encoder) getAnchor(ref anchorRef) (string, bool) {
	anchorName, exists := e.anchorRefToName[ref]
	return anchorName, exists
}

func (e *Encoder) setSmartAlias(name string, ref anchorRef) {
	if !e.enableSmartAnchor {
		return
	}
	e.aliasRefToName[ref] = name
}

func (e *Encoder) getSmartAlias(ref anchorRef) (string, bool) {
	if !e.enableSmartAnchor {
		return "", false
	}
	aliasName, exists := e.aliasRefToName[ref]
	return aliasName, exists
}
