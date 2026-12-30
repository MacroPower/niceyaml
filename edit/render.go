package edit

import (
	"context"
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/encoder"
	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/internal/hook"
	"go.jacobcolvin.com/niceyaml/internal/mapkey"
	"go.jacobcolvin.com/niceyaml/internal/marshaler"
	"go.jacobcolvin.com/niceyaml/internal/yamlencode"
)

// rendered is the text of a value that an edit writes.
type rendered struct {
	// The value as the model reads it, from the encode that gives the
	// text, and the tag of a collection there, as [graph.placeTag] reads
	// it.
	value *value
	tag   string
	// The parse of the encoded text, whose nodes the value reads.
	enc *Doc
	// The text in flow style, on one line, which a flow collection holds.
	flow string
	// The header of each block scalar of the block lines, with its string.
	headers []renderedHeader
	// The lines in block style, without a line break at the end, for a
	// collection or a block scalar. A plain or quoted scalar does not have
	// block lines.
	block []string
	// The instances of the constructs that a Set does not write, as
	// [Doc.valueInstances] gives them. The finder finds them in the YAML
	// of the value. Those of the YAML of its marshalers come first, and
	// those of the text of the encode follow.
	refused []instance
	// The block scalar that the block lines end with, as [Doc.scalarTail]
	// reads it.
	tail tailScalar
	// Whether the value is a mapping or a sequence.
	collection bool
	// Whether the value is a mapping.
	mapping bool
	// Whether the first of the block lines holds only the properties of a
	// block collection that starts on a later line, as in "!t\na: 1".
	head bool
	// Whether the value is an empty mapping or sequence.
	empty bool
	// Whether the block lines end with a block scalar, and whether it has
	// keep chomping.
	scalar, keeps bool
}

// renderedHeader is the header of a block scalar in the block lines of a
// [rendered] value. It holds its line, its column there, and its size,
// with the string of the scalar.
type renderedHeader struct {
	str             string
	line, col, size int
}

// render returns the text of v, from one encode of v under the marshalers
// ms. The encode refuses a value whose aliases expand past the alias limit
// when aliasLimit is true, as [encoder.WithAliasLimit] describes. A block
// collection indents by step, and a block sequence under a key indents its
// "-" by step when seqIndent is true.
//
// The flow text and the value of the model come from the same encode. Each
// Go string of the flow text takes the text that go-yaml's flow encoder
// writes for that string alone, as [Doc.flowRun] describes. Each other
// scalar keeps the text of the encode, such as the plain timestamp of a
// [time.Time].
//
// The model holds the value that go-yaml's encoder meant, as the node of
// the encode holds it. The text holds what the parse of niceyaml of the
// encoded text reads. When the two differ, render returns an error that
// matches errEncoder. Such an error also comes from encoded text that the
// tokenizer or the parser of niceyaml refuses. Its message names the one
// that refuses the text, as [refuser] gives it. A byte order mark in the
// encoded text gives such an error too, as [Doc.valueMisread] finds it. So
// do line breaks of both kinds in that text, when none of the marshalers
// of v writes YAML with both. The encoder wrote them then. For example, it
// writes the header of a block scalar of "\r\n" lines with a "\n".
//
// The finder reads the encoded text after the other checks and before the
// check of the line breaks. The rendered value holds the instances that it
// finds. A failed check leaves the instances that the finder found in the
// YAML of the marshalers of v, because a construct there can fail the
// encode. For example, the encoder refuses an alias whose anchor the YAML
// lacks. Render does not recover a panic of a marshaler of v or of
// go-yaml's encoder, as [encode] describes.
//
// Render writes the value in flow style from the depth fd on, as
// [flowDepth] describes. The block lines then end with the flow text of
// the value at that depth, on the line of its key.
//
//nolint:contextcheck // The flow text encodes the strings of the encode, which does not read any state that a context carries.
func render(
	ctx context.Context,
	v any,
	step int,
	seqIndent bool,
	fd flowDepth,
	ms []encoder.Marshaler,
	aliasLimit bool,
) (rendered, error) {
	data, meant, refused, err := encode(ctx, v,
		encoder.WithIndent(step), encoder.WithIndentSequence(seqIndent), encoder.WithMarshalers(ms...),
		encoder.WithAliasLimit(aliasLimit))
	if err != nil {
		return rendered{refused: refused}, err
	}

	// The string of a block scalar holds the line break that ends its
	// text, so the parse reads the encode with that line break.
	text := strings.TrimSuffix(string(data), "\n")

	enc, err := encodedDoc(string(data))
	if err != nil {
		return rendered{refused: refused}, goyamlProblem("%s refuses the text that go-yaml's encoder writes "+
			"for the value: %s", refuser(err), refusal(err, "that text"))
	}

	if f, ok := enc.valueMisread(); ok {
		return rendered{refused: refused}, misreadProblem(f, "the text that go-yaml's encoder writes for the value",
			"that text")
	}

	body := enc.node.AST()

	err = readsBack(meant, body)
	if err != nil {
		return rendered{refused: refused}, err
	}

	found := enc.valueInstances("")
	if lineBreaks(found) && !lineBreaks(refused) {
		return rendered{refused: refused}, fmt.Errorf(
			"%w writes the value with both \"\\n\" and \"\\r\\n\" line breaks, though the YAML of each marshaler "+
				"of the value writes one kind", errEncoder,
		)
	}

	// The flow text writes each Go string as go-yaml's flow encoder writes
	// it, as a move into a flow collection writes a string without quotes
	// of its own. A flow collection cannot hold a block scalar, so the
	// encoder writes a string with a line break in double quotes.
	g := newGraph(body, enc.node.DocumentResolver(), enc.keyReader(), enc.enclosedAliases(), 0)
	r := rendered{
		value: g.root, tag: g.tag, flow: enc.flowRunOf(body, 0, &flowStyle{encoded: true}).text,
		refused: append(refused, found...), enc: enc,
	}

	// The text of a marshaler can write the properties of a block
	// collection alone on its first line. The encoder starts the
	// collection below them at the first column.
	content := astnode.Content(body)
	s, spanned := enc.nodeSpan(content)

	switch {
	case spanned && isBlockCollection(content) && enc.lineOf(s.start) > 0:
		r.collection, r.mapping, r.head = true, isMapping(content), true
	case strings.HasPrefix(r.flow, "{"):
		r.collection, r.mapping = true, true
	case strings.HasPrefix(r.flow, "["):
		r.collection = true
	}

	r.empty = r.flow == "{}" || r.flow == "[]"

	// A collection that the encode writes in flow style, as the YAML of a
	// marshaler or a flow struct tag can write it, keeps that style. So it
	// does not have block lines.
	if (r.collection || strings.Contains(text, "\n")) && !r.empty && !isFlow(content) {
		r.block = strings.Split(text, "\n")

		if lit := endScalar(body); lit != nil {
			r.scalar = true
			r.keeps = endsKeeping(body)
			r.tail = enc.scalarTail(body, len(r.block)-1)
		}

		r.headers = enc.scalarHeaders()
	}

	if fd != noFlow {
		r.flowFrom(enc, body, int(fd))
	}

	return r, nil
}

// flowDepth is the depth in a value from which an edit writes it in flow
// style. It is the number of collections above the part that the edit
// writes in flow style, each a mapping of one entry or a block sequence of
// one item. A Set that creates collections above its value encodes the
// value inside them, and [Flow] writes the value alone in flow style. At
// the depth noFlow, the encode decides the style of each part.
type flowDepth int

// noFlow is the [flowDepth] of a value whose encode decides its style.
const noFlow flowDepth = -1

// flowFrom writes the value at depth in r, the text of body, the parse of
// an encode in enc, in flow style. Depth counts the collections above that
// value, as [flowDepth] describes. The value at depth 0 is r itself, which
// then does not have block lines. Otherwise the block lines end on the
// line of the key or the "-" of the value, with its flow text after the
// ":" or the "-".
func (r *rendered) flowFrom(enc *Doc, body ast.Node, depth int) {
	if depth == 0 {
		r.block, r.head = nil, false
		r.headers, r.scalar, r.keeps, r.tail = nil, false, false, tailScalar{}

		return
	}

	node := body
	end := 0

	for range depth {
		content := astnode.Content(node)

		if seq, ok := content.(*ast.SequenceNode); ok {
			if len(seq.Values) != 1 || seq.IsFlowStyle {
				return
			}

			node = seq.Values[0]

			// The block lines end with the "-" of the item.
			s, ok := enc.nodeSpan(node)
			if !ok {
				return
			}

			end = len(strings.TrimRight(enc.cur[:s.start], " "))

			continue
		}

		entries, _ := readEntries(content)
		if len(entries) != 1 {
			return
		}

		node = entries[0].Value

		var ok bool

		end, _, ok = enc.colonEnd(entries[0])
		if !ok {
			return
		}
	}

	inner := enc.flowRunOf(node, 0, &flowStyle{encoded: true}).text
	r.block = strings.Split(enc.cur[:end]+" "+inner, "\n")
	r.headers, r.scalar, r.keeps, r.tail = nil, false, false, tailScalar{}
}

// lineBreaks reports whether found, the instances of the finder in the
// YAML of a value, holds an instance of [ConstructLineBreaks].
func lineBreaks(found []instance) bool {
	return slices.ContainsFunc(found, func(in instance) bool { return in.construct == ConstructLineBreaks })
}

// scalarHeaders returns the header of each block scalar of the current
// text, with its string.
func (d *Doc) scalarHeaders() []renderedHeader {
	var headers []renderedHeader

	d.inspect(func(n ast.Node) bool {
		lit, ok := n.(*ast.LiteralNode)
		if !ok || lit.Start == nil || lit.Value == nil {
			return true
		}

		if hs, ok := d.tokenSpan(lit.Start); ok {
			line := d.lineOf(hs.start)
			headers = append(headers, renderedHeader{
				str: lit.Value.Value, line: line, col: hs.start - d.lineStart(line), size: hs.end - hs.start,
			})
		}

		return true
	})

	return headers
}

var (
	// The reason of a value that go-yaml's encoder cannot write so that
	// go-yaml reads it back. Such a value fails its Set with [ErrEngine].
	errEncoder = errors.New("go-yaml's encoder")
	// The problem of a value that holds itself, which does not have an end.
	errSelfReference = errors.New("it refers to itself")
	// The reason of a value with a scalar whose text go-yaml's decoder
	// reads as a value of another kind. It is also the reason of a value
	// with a key that go-yaml's encoder writes as a collection key. It
	// matches errEncoder.
	errScalarKind = fmt.Errorf("%w writes", errEncoder)
)

// maxMarshalers is the most marshalers that a chain of a Set can hold, in
// which each marshaler returns the value that the next marshals. A longer
// chain fails the Set. The check of the value calls each marshaler of the
// chain on the way, so a chain without end does not end the check either.
// The check compares the value of each marshaler with the values before
// it. Its work thus grows as the square of the length of the chain.
const maxMarshalers = 1000

// maxMarshalersText is maxMarshalers as a message writes it.
const maxMarshalersText = "1,000"

// encode returns the text of v that encoder.Marshal writes under opts, and
// the node that go-yaml's encoder made for v. Before the encoder runs, the
// check of [checkValue] reads v under the marshalers of opts. Encode
// returns the problem of the check as it is. It returns the instances that
// the check finds with the result of the encode.
//
// Encode does not recover a panic of a marshaler of v, in the check or in
// the encode, or a panic of go-yaml's encoder. [Doc.Apply] recovers such a
// panic after it leaves the [Func]. Encode returns any other error of the
// encode as the encoder package returns it. That error matches the
// sentinel of the encoder package that names its cause. The exception is
// the error of a context that ended, which the encoder package returns as
// it is.
func encode(ctx context.Context, v any, opts ...encoder.Option) ([]byte, ast.Node, []instance, error) {
	refused, err := checkValue(ctx, v, opts)
	if err != nil {
		return nil, nil, nil, err
	}

	data, node, err := hook.Marshal(ctx, v, opts)

	return data, node, refused, err //nolint:wrapcheck // The encoder names the cause of its error with a sentinel.
}

// valueCheck is the walk of [checkValue].
type valueCheck struct {
	ctx context.Context
	// The references that hold the value that the walk reads, each as its
	// type, its address, and its length. The address is an unsafe.Pointer,
	// which keeps the value of the reference alive, so no value that a
	// marshaler creates inside it gets its address.
	open map[[3]any]bool
	// The values on the way whose marshalers return the value that the
	// walk reads, in order.
	marshaling []reflect.Value
	// The instances of the constructs that a Set does not write, in the
	// order of the walk. The finder finds them in the YAML of each
	// marshaler.
	refused []instance
	// The options of the encode, with which the walk asks for the node of
	// a key of a map or of a go-yaml MapItem.
	opts []encoder.Option
	// The marshalers of the encode, which the walk calls as go-yaml's
	// encoder calls them.
	marshalers marshaler.Options
}

// checkValue returns the problem of v, a value of a Set, before go-yaml's
// encoder writes it. The check reads the values of v that the encoder
// reads. It reads each field of a struct that the encoder writes: an
// exported or an embedded field whose tag does not name "-".
//
// A MarshalYAML method of a value, or a function of the marshalers of
// opts, can marshal the value. The check then calls that method or
// function, as the encoder calls it, and reads what it returns instead.
// The encoder calls it again, so each such method or function runs twice.
// The encoder alone calls a MarshalText method. Under the JSON marshalers
// of opts, the check calls the MarshalJSON method of a value. It reads the
// value that the encoder decodes from that JSON, as it reads the value of
// a MarshalYAML method.
//
// The encoder gives a marshaler of its own to some types of AST node. They
// are the types that can hold a node, the node of a string, and the node
// of a literal or folded block. The encoder calls that marshaler ahead of
// their MarshalYAML method. At such a node, the check reads the YAML of
// that marshaler. That marshaler writes a space after each alias that is a
// key. It keeps the line breaks at the end of each block, in each
// single-quoted string, and in each plain string in a flow collection. It
// leaves out each comment of a key and each comment in a flow collection,
// except a comment above the second or a later entry of a flow mapping.
//
// The check returns errSelfReference for a value that holds itself through
// a map, a slice, or a pointer. Go-yaml's encoder writes the value of each
// reference again at each place, so the text of such a value does not end.
// Each reference counts as its type, its address, and its length, so a
// slice is the same reference as a slice of the same elements. Two places
// can hold one reference without a cycle.
//
// The check returns errSelfReference too for a value whose marshaler
// returns a value that holds it. It also returns errSelfReference for a
// marshaler that returns a value equal to one that a marshaler on the way
// marshals, as [reflect.DeepEqual] compares them. In a chain of
// marshalers, each marshaler returns the value that the next marshals. For
// a chain longer than maxMarshalers, the check returns a problem that
// names the type of the first marshaler and the limit. For an AST node
// that contains itself, it returns errSelfReference as well.
//
// The YAML that a marshaler writes, as MarshalYAML of
// [yaml.BytesMarshaler] does, must be a value of YAML that the encoder
// reads, as [marshaledYAML] checks. The check returns the instances that
// the finder finds in that YAML, as marshaledYAML finds them.
func checkValue(ctx context.Context, v any, opts []encoder.Option) ([]instance, error) {
	c := &valueCheck{ctx: ctx, marshalers: hook.Marshalers(opts), opts: opts, open: make(map[[3]any]bool)}

	err := c.walk(reflect.ValueOf(v))

	return c.refused, err
}

// walk returns the problem of v, as [checkValue] describes. Go-yaml's
// encoder writes a nil pointer or interface as null, without a call of its
// marshaler. For a value inside an interface, the encoder looks up the
// function of the marshalers of the encode by the type of the value
// inside. It looks up the marshaler that it gives an AST node by that type
// too. Both come ahead of the methods of that value. So the walk reads
// that value as it reads a value of its type, and a nil pointer there
// reads as null.
func (c *valueCheck) walk(v reflect.Value) error {
	if !v.IsValid() || (v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface) && v.IsNil() {
		return nil
	}

	if v.Kind() == reflect.Interface {
		_, ok := c.marshalers.Lookup(v.Elem().Type())
		if _, node := hook.NodeMarshaler(v.Elem().Type()); ok || node {
			return c.walk(v.Elem())
		}
	}

	if marshals, err := c.marshal(v); marshals {
		return err
	}

	var ref [3]any

	switch v.Kind() {
	case reflect.Interface:
		return c.walk(v.Elem())

	case reflect.Pointer, reflect.Map, reflect.Slice:
		if v.Kind() != reflect.Pointer && (v.IsNil() || v.Len() == 0) {
			return nil
		}

		ref = [3]any{v.Type(), v.UnsafePointer(), 0}
		if v.Kind() == reflect.Slice {
			ref[2] = v.Len()
		}

		if c.open[ref] {
			return errSelfReference
		}

		c.open[ref] = true
		defer delete(c.open, ref)

	case reflect.Array:
	case reflect.Struct:
		if v.Type() == reflect.TypeFor[yaml.MapItem]() {
			err := c.key(v.Field(0))
			if err != nil {
				return err
			}
		}

		for i := range v.NumField() {
			if !encodedField(v.Type().Field(i)) {
				continue
			}

			err := c.walk(v.Field(i))
			if err != nil {
				return err
			}
		}

		return nil

	default:
		return nil
	}

	switch v.Kind() {
	case reflect.Pointer:
		return c.walk(v.Elem())

	case reflect.Map:
		for it := v.MapRange(); it.Next(); {
			err := c.key(it.Key())
			if err == nil {
				err = c.walk(it.Key())
			}

			if err == nil {
				err = c.walk(it.Value())
			}

			if err != nil {
				return err
			}
		}

		return nil

	default:
		for i := range v.Len() {
			err := c.walk(v.Index(i))
			if err != nil {
				return err
			}
		}

		return nil
	}
}

// key returns the problem of k, a key of a map or the Key of a go-yaml
// MapItem of the value. It returns a problem when go-yaml's encoder, under
// the marshalers of the encode, writes k as a key that a decode does not
// read back as k. The encoder writes both by one rule. The encoder writes
// a key whose node is a bare collection, such as an array, a struct, or a
// go-yaml MapItem, as an explicit collection key. The check asks the
// encoder for the node of k alone, as the encoder asks for it before it
// writes the key.
//
// The problem matches errScalarKind. The encode of k can fail, for example
// with an error of the MarshalYAML method of k. The encode of the value
// then fails with that error, so key returns nil. After a panic of the
// encode of k, key returns nil too, because the encode of the value then
// panics.
func (c *valueCheck) key(k reflect.Value) (err error) {
	if !k.CanInterface() {
		return nil
	}

	defer func() {
		if recover() != nil {
			err = nil
		}
	}()

	key := k.Interface()

	node, err := hook.EncodeNode(c.ctx, key, c.opts)
	if err != nil {
		return nil //nolint:nilerr // The encode fails with the error of the marshaler.
	}

	if _, ok := node.(ast.MapKeyNode); ok {
		return nil
	}

	return fmt.Errorf("%w a key of type %s as a collection key, "+
		"which does not read back as a key of that type", errScalarKind, reflect.TypeOf(key))
}

// marshal calls the marshaler of v that go-yaml's encoder calls to marshal
// it, and returns the problem of what the marshaler returns. It reports
// whether v has a marshaler that the encoder calls. The encoder looks up
// the function of the marshalers of the encode by the type of v first. It
// then takes the marshaler that it gives an AST node, as
// [hook.NodeMarshaler] returns it, and then the methods of v, in the order
// of go-yaml's encoder. The encode fails with the error of a marshaler
// that fails, so marshal returns nil for such a marshaler. The encoder
// writes a duration and the text of MarshalText as strings, so the check
// does not call a marshaler for them.
func (c *valueCheck) marshal(v reflect.Value) (bool, error) {
	if !v.CanInterface() {
		return false, nil
	}

	if fn, ok := c.marshalers.Lookup(v.Type()); ok {
		return true, c.marshaled(v, func() (any, error) { return fn(c.ctx, v.Interface()) })
	}

	if fn, ok := hook.NodeMarshaler(v.Type()); ok {
		node, _ := reflect.TypeAssert[ast.Node](v) //nolint:errcheck // The hook names types of AST node alone.

		doc, err := fn(node)
		if errors.Is(err, yamlencode.ErrSelfReference) {
			return true, errSelfReference
		}

		return true, c.marshaledYAML(v, "encoder's marshaler", doc, err)
	}

	switch m := v.Interface().(type) {
	case yaml.BytesMarshalerContext:
		doc, err := m.MarshalYAML(c.ctx)

		return true, c.marshaledYAML(v, "MarshalYAML method", doc, err)

	case yaml.BytesMarshaler:
		doc, err := m.MarshalYAML()

		return true, c.marshaledYAML(v, "MarshalYAML method", doc, err)

	case yaml.InterfaceMarshalerContext:
		return true, c.marshaled(v, func() (any, error) { return m.MarshalYAML(c.ctx) })

	case yaml.InterfaceMarshaler:
		return true, c.marshaled(v, m.MarshalYAML)

	case time.Duration:
		// The encoder writes a duration without a function as its text.
		return true, nil

	case encoding.TextMarshaler:
		return true, nil

	case json.Marshaler:
		if !c.marshalers.JSON {
			return false, nil
		}

		// The encoder decodes the JSON of the method and writes the value
		// of the JSON as it writes the value of a MarshalYAML method. The
		// encode fails with the error of the method or of the decode.
		return true, c.marshaled(v, func() (any, error) {
			js, err := m.MarshalJSON()
			if err != nil {
				return nil, err //nolint:wrapcheck // The encode fails with the error of the method.
			}

			return yamlencode.JSONValue(js) //nolint:wrapcheck // The encode fails with the error of the decode.
		})

	default:
		return false, nil
	}
}

// marshaledYAML returns the problem of doc, the YAML that the marshaler of
// v writes, as [marshaledYAML] gives it, with the error of the marshaler.
// Name names the marshaler, as in "MarshalYAML method". The walk keeps the
// instances that the finder finds in doc.
func (c *valueCheck) marshaledYAML(v reflect.Value, name string, doc []byte, err error) error {
	refused, err := marshaledYAML(v, name, doc, err)
	c.refused = append(c.refused, refused...)

	return err
}

// marshaled returns the problem of the value that marshal, the marshaler
// of v, returns, as [checkValue] describes.
func (c *valueCheck) marshaled(v reflect.Value, marshal func() (any, error)) error {
	if len(c.marshaling) >= maxMarshalers {
		return fmt.Errorf("the marshalers of %s return values with marshalers more than %s levels deep",
			c.marshaling[0].Type(), maxMarshalersText)
	}

	for _, m := range c.marshaling {
		if m.Type() == v.Type() && reflect.DeepEqual(m.Interface(), v.Interface()) {
			return errSelfReference
		}
	}

	out, err := marshal()
	if err != nil {
		return nil //nolint:nilerr // The encode fails with the error of the marshaler.
	}

	c.marshaling = append(c.marshaling, v)
	defer func() { c.marshaling = c.marshaling[:len(c.marshaling)-1] }()

	return c.walk(reflect.ValueOf(out))
}

// encodedField reports whether go-yaml's encoder writes f, a field of a
// struct: an exported or an embedded field whose tag does not name "-".
// The tag is the "yaml" tag, or the "json" tag of a field without one, as
// go-yaml reads them.
func encodedField(f reflect.StructField) bool {
	tag := f.Tag.Get("yaml")
	if tag == "" {
		tag = f.Tag.Get("json")
	}

	return (f.IsExported() || f.Anonymous) && tag != "-"
}

// readsAs reports whether go-yaml's decoder reads node into a string as
// text, as a load of a type field reads the field.
func readsAs(node ast.Node, text string) bool {
	s, ok, err := mapkey.StringOf(node)

	return err == nil && ok && s == text
}

// readsBack returns an error that matches errEncoder when go-yaml's
// decoder refuses body, the parse of niceyaml of the text of an encode. It
// also returns one when body reads a value of another kind than meant
// holds at its place. Meant is the node that go-yaml's encoder made. The
// decoder refuses an alias inside its own anchor, as in "&a !!str *a",
// whose value does not end.
//
// The error names the first scalar of meant that the parse reads as
// another kind, by the type of its node and its text. For a scalar of the
// YAML of a marshaler, including a block scalar, the error is a
// [*marshalerError]. It names the scalar at its place in that YAML and the
// text that the encoder writes for it, with its tags.
//
// Go-yaml's encoder keeps the quotes of a string in its value, so the
// scalars of meant do not hold the values that a decode reads. The decoder
// still reads each of them as a value of the kind that the encoder meant.
// So the check compares the kinds of the two decodes.
func readsBack(meant, body ast.Node) error {
	var got any

	err := astnode.StockNodeToValue(body, &got)
	if err != nil {
		return fmt.Errorf("%w writes text that go-yaml's decoder refuses: %s", errEncoder, refusal(err, "that text"))
	}

	m, b := misread(meant, body)
	if m == nil {
		return nil
	}

	err = astnode.StockNodeToValue(b, &got)
	if err != nil {
		return fmt.Errorf("%w writes text that go-yaml's decoder refuses: %s", errEncoder, refusal(err, "that text"))
	}

	if keyMisread(m, b) {
		form := "a key of another form"

		switch _, explicit := b.(*ast.MappingKeyNode); {
		case astnode.IsMergeKey(b):
			form = "a merge key"
		case explicit:
			form = "an explicit key"
		}

		return fmt.Errorf("%w writes the key %s as text that go-yaml's decoder reads as %s",
			errEncoder, cut(shown(astnode.Token(m).Value)), form)
	}

	tk := m.GetToken()
	lit, isLiteral := m.(*ast.LiteralNode)

	var what string

	switch {
	case isLiteral:
		what = "the block scalar of " + cut(shown(lit.Value.Value))
	case tk != nil && astnode.IsScalar(m):
		what = fmt.Sprintf("the %s %s", strings.ToLower(m.Type().String()), tk.Value)
	default:
		return fmt.Errorf("%w writes a %s as text that go-yaml's decoder reads as %s",
			errEncoder, strings.ToLower(m.Type().String()), cut(shown(got)))
	}

	// Go-yaml's encoder makes each token of a Go value alone, and its
	// parser links the tokens of the YAML of a marshaler. The message then
	// names the scalar at its place in that YAML, and the text that the
	// encoder writes for it.
	if tk != nil && (tk.Prev != nil || tk.Next != nil) {
		written := cut(strconv.Quote(withProperties(body, b)))
		at := "of"

		if tk.Position != nil {
			at = fmt.Sprintf("at %d:%d of", tk.Position.Line, tk.Position.Column)
		}

		fix := fmt.Sprintf("write the scalar as %s in the YAML of the marshaler, so that go-yaml reads it as "+
			"it reads the text that the encoder writes", written)

		// The encoder writes a double-quoted string as go-yaml reads it,
		// so a block scalar can take that form and keep its string.
		if isLiteral {
			fix = fmt.Sprintf("write the string as %s in the YAML of the marshaler, a double-quoted string that "+
				"go-yaml's encoder writes as go-yaml reads it", cut(strconv.Quote(lit.Value.Value)))
		}

		return &marshalerError{
			msg: fmt.Sprintf("go-yaml reads %s %s the YAML that a marshaler of the value returns, but go-yaml's "+
				"encoder writes that scalar as %s, which go-yaml's decoder reads as %s", what, at, written,
				cut(shown(got))),
			fix: fix,
		}
	}

	return fmt.Errorf("%w %s as text that go-yaml's decoder reads as %s", errScalarKind, what, cut(shown(got)))
}

// marshalerError is the problem of a scalar of the YAML of a marshaler, as
// [readsBack] finds it. Go-yaml reads the text that go-yaml's encoder
// writes for the scalar as another value. It matches errScalarKind. The
// fix says what the author of the marshaler can write.
type marshalerError struct {
	msg, fix string
}

// Error returns the message of e.
func (e *marshalerError) Error() string {
	return e.msg
}

// Unwrap returns errScalarKind.
func (e *marshalerError) Unwrap() error {
	return errScalarKind
}

// withProperties returns the text of node, a node of body, with the tags
// and the anchors that body writes on it, as in "!t 1".
func withProperties(body, node ast.Node) string {
	holders := make(map[ast.Node]ast.Node)

	astnode.Inspect(body, func(n ast.Node) bool {
		switch p := n.(type) {
		case *ast.TagNode:
			holders[p.Value] = p
		case *ast.AnchorNode:
			holders[p.Value] = p
		}

		return true
	})

	for holder, ok := holders[node]; ok; holder, ok = holders[node] {
		node = holder
	}

	return node.String()
}

// misread returns the first node of meant whose decode has another type
// than the decode of its place in body, with that node of body. Meant is a
// node that go-yaml's encoder made, and body is the parse of its text. A
// collection whose node of body is not a collection of its kind and size
// differs whole. An alias differs when body does not hold an alias of the
// same name there. A tag differs when body does not hold the same tag
// there. A block scalar differs when its place decodes to another string.
// Another node that does not decode differs too. Misread returns nil nodes
// when each place decodes to a value of the type of the decode of meant.
func misread(meant, body ast.Node) (ast.Node, ast.Node) {
	var pairs [][2]ast.Node

	switch m := meant.(type) {
	case *ast.MappingNode:
		b, ok := body.(*ast.MappingNode)
		if !ok || len(m.Values) != len(b.Values) {
			return meant, body
		}

		for i, e := range m.Values {
			if keyMisread(e.Key, b.Values[i].Key) {
				return e.Key, b.Values[i].Key
			}

			pairs = append(pairs, [2]ast.Node{e.Key, b.Values[i].Key}, [2]ast.Node{e.Value, b.Values[i].Value})
		}

	case *ast.SequenceNode:
		b, ok := body.(*ast.SequenceNode)
		if !ok || len(m.Values) != len(b.Values) {
			return meant, body
		}

		for i, v := range m.Values {
			pairs = append(pairs, [2]ast.Node{v, b.Values[i]})
		}

	case *ast.AnchorNode:
		b, ok := body.(*ast.AnchorNode)
		if !ok {
			return meant, body
		}

		pairs = [][2]ast.Node{{m.Value, b.Value}}

	case *ast.TagNode:
		// One tag reads the values below it the same way, so they compare
		// as values without the tag do. A decode of the tagged node alone
		// does not find the anchors of its aliases outside it.
		b, ok := body.(*ast.TagNode)
		if !ok || b.Start.Value != m.Start.Value {
			return meant, body
		}

		pairs = [][2]ast.Node{{m.Value, b.Value}}

	case *ast.MappingValueNode:
		b, ok := body.(*ast.MappingValueNode)
		if !ok {
			return meant, body
		}

		if keyMisread(m.Key, b.Key) {
			return m.Key, b.Key
		}

		pairs = [][2]ast.Node{{m.Key, b.Key}, {m.Value, b.Value}}

	case *ast.AliasNode:
		// An alias reads the value of its anchor, which the walk compares
		// at the anchor. A decode of the alias alone does not find the
		// anchor.
		if b, ok := body.(*ast.AliasNode); !ok || b.Value.GetToken().Value != m.Value.GetToken().Value {
			return meant, body
		}

	case *ast.LiteralNode:
		// A block scalar of the encoder holds its string, so the decodes
		// compare by value. Go-yaml's encoder drops the blank lines at the
		// end of the text of a marshaler, which a block scalar with keep
		// chomping holds.
		var want, got any

		if astnode.StockNodeToValue(meant, &want) != nil || astnode.StockNodeToValue(body, &got) != nil || want != got {
			return meant, body
		}

	default:
		var want, got any

		if astnode.StockNodeToValue(meant, &want) != nil || astnode.StockNodeToValue(body, &got) != nil ||
			reflect.TypeOf(want) != reflect.TypeOf(got) {
			return meant, body
		}
	}

	for _, p := range pairs {
		if astnode.IsNil(p[0]) || astnode.IsNil(p[1]) {
			if astnode.IsNil(p[0]) != astnode.IsNil(p[1]) {
				return meant, body
			}

			continue
		}

		if m, b := misread(p[0], p[1]); m != nil {
			return m, b
		}
	}

	return nil, nil
}

// keyMisread reports whether body, a key of the parse of niceyaml of the
// text of an encode, takes another form than meant, the key that go-yaml's
// encoder made there. Go-yaml can read the text of a string key as a <<
// merge key or as an explicit key. The kinds of the two decodes compare as
// [misread] compares them. The keys of the encoder do not hold the strings
// that a decode reads, as [readsBack] describes, so their strings do not
// compare.
func keyMisread(meant, body ast.Node) bool {
	if astnode.IsMergeKey(meant) != astnode.IsMergeKey(body) {
		return true
	}

	_, explicit := meant.(*ast.MappingKeyNode)
	_, ok := body.(*ast.MappingKeyNode)

	return ok != explicit
}

// cut returns s cut to the bytes that a message shows, as [shownValue]
// cuts a value.
func cut(s string) string {
	if len(s) <= maxShown {
		return s
	}

	return strings.ToValidUTF8(s[:maxShown], "") + "..."
}

// encodedDoc returns a [Doc] that holds text, the encode of a value or the
// YAML of a marshaler. The writers of the edits then read it as they read
// the current text. The Doc reads text as the user's text too, so the
// words of its problems name the places of text. The document of the Doc
// is the first document of text with content, as go-yaml's encoder reads
// the YAML of a marshaler.
//
// The parse takes a key that the text repeats. The parse of the document
// then refuses such a key, unless its Source allows it. The parse reads a
// character that YAML does not allow, as the encoder does. The encoder
// repairs such a character in a scalar of a marshaler. The parse also
// reads a tag with a named handle that no %TAG directive of text declares,
// as the encoder does. The document of the edit can declare the handle.
func encodedDoc(text string) (*Doc, error) {
	anyChar, _ := hook.AnyCharacter.(niceyaml.SourceOption) //nolint:errcheck // The hook holds a SourceOption.
	anyTag, _ := hook.AnyTagHandle.(niceyaml.SourceOption)  //nolint:errcheck // The hook holds a SourceOption.

	src := niceyaml.NewSourceFromString(text, niceyaml.WithoutLimits(),
		niceyaml.WithAliasLimit(false), niceyaml.WithAllowDuplicateKeys(true), anyChar, anyTag)

	var node *niceyaml.Node

	for _, n := range src.AllDocuments() {
		err := n.Err()
		if err != nil {
			return nil, err //nolint:wrapcheck // The caller names the text.
		}

		if node == nil || node.IsEmpty() {
			node = n
		}

		if !n.IsEmpty() {
			break
		}
	}

	if node == nil {
		return nil, errNoDocument
	}

	lines := lineStarts(text)
	origin := make([]int, len(text))

	for i := range origin {
		origin[i] = i
	}

	return &Doc{
		src: src, user: node, node: node, cur: text, curLines: lines, orig: text, origLines: lines, origin: origin,
	}, nil
}

// scalarStyle returns the text of s, a Go string that replaces a scalar of
// the style of old, in that style when the text allows it. A single-quoted
// scalar does not have escapes. So a string with a line break or a
// character that YAML does not allow in a text takes double quotes. It
// reports false when the style of old does not apply.
func scalarStyle(s string, old *token.Token) (string, bool) {
	if old == nil {
		return "", false
	}

	switch old.Type {
	case token.DoubleQuoteType:
		return doubleQuoted(s), true

	case token.SingleQuoteType:
		if strings.ContainsAny(s, "\r\n") || strings.ContainsFunc(s, func(r rune) bool { return !printable(r) }) {
			return doubleQuoted(s), true
		}

		return "'" + strings.ReplaceAll(s, "'", "''") + "'", true

	default:
		return "", false
	}
}

// doubleQuoted returns s as a double-quoted YAML scalar. YAML does not
// have an escape for a byte that is not UTF-8, so doubleQuoted writes each
// such byte as it is. The check of the text then names the byte.
func doubleQuoted(s string) string {
	var b strings.Builder

	b.WriteByte('"')

	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size

		if r == utf8.RuneError && size == 1 {
			b.WriteByte(s[i-1])

			continue
		}

		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			// A \u escape takes four hex digits, so a rune past U+FFFF
			// takes the \U escape of eight.
			if !unicode.IsPrint(r) {
				if r > 0xffff {
					fmt.Fprintf(&b, `\U%08x`, r)
				} else {
					fmt.Fprintf(&b, `\u%04x`, r)
				}

				continue
			}

			b.WriteRune(r)
		}
	}

	b.WriteByte('"')

	return b.String()
}

// renderKey returns the text of key as a key of a mapping. The argument
// old is the token of the key that key replaces, or nil for a new key. A
// key that does not keep the style of old takes the text that go-yaml's
// encoder writes for it, in flow style inside a flow collection, as
// [encodedString] gives it.
func renderKey(ctx context.Context, key string, old *token.Token, flow bool) string {
	if s, ok := scalarStyle(key, old); ok {
		return s
	}

	return encodedString(ctx, key, true, flow)
}

// encodedString returns s as go-yaml's encoder writes a string. It writes
// s as a key of a mapping when key is true, and in flow style when flow is
// true. A string that is not a key is an item of a sequence. The encoder
// quotes a string that reads back as another value there, such as "x:y" in
// a flow collection. A string does not have a marshaler, so the encode
// fails only on a string that is not UTF-8 or after ctx ended. The text of
// a string that the encode does not write is the string in double quotes,
// as [doubleQuoted] writes it.
func encodedString(ctx context.Context, s string, key, flow bool) string {
	var opts []encoder.Option

	if flow {
		opts = append(opts, encoder.WithFlow(true))
	}

	var v any = []any{s}

	if key {
		v = map[string]any{s: nil}
	}

	data, err := encoder.Marshal(ctx, v, opts...)
	if err != nil {
		return doubleQuoted(s)
	}

	text := strings.TrimSuffix(string(data), "\n")

	if !key && flow {
		return strings.TrimSuffix(strings.TrimPrefix(text, "["), "]")
	}

	if !key {
		return strings.TrimPrefix(text, "- ")
	}

	text = strings.TrimSuffix(strings.TrimPrefix(text, "{"), "}")

	// The key itself might hold ": null", so the cut takes the suffix.
	head, ok := strings.CutSuffix(text, ": null")
	if !ok {
		return doubleQuoted(s)
	}

	return head
}

// plainText reports whether a load of a type field reads text, written as
// a plain scalar, as text. That holds when go-yaml's decoder reads the
// scalar alone as the string text, and the scalar holds text. A decode
// into any must read the plain text as YAML does. So where it reads a
// string, go-yaml's encoder must write the string plain too. The encoder
// does not write the string 1e3 plain, because 1e3 is a float of YAML. A
// type field thus keeps the plain style of the text that it replaces where
// a load reads it back.
//
// The parse of text runs go-yaml's own parser, and not the copy in
// internal/yamlparse. PlainText asks what a program that reads the text
// with go-yaml reads, as the decode with [astnode.StockNodeToValue] does.
func plainText(ctx context.Context, text string) bool {
	file, err := parser.ParseBytes([]byte(text), 0)
	if err != nil || len(file.Docs) != 1 || file.Docs[0] == nil || file.Docs[0].Body == nil {
		return false
	}

	body := file.Docs[0].Body
	own, _ := astnode.ScalarText(body)

	var read any

	_ = astnode.StockNodeToValue(body, &read) //nolint:errcheck // A text that does not decode fails readsAs.
	if s, ok := read.(string); ok && encodedString(ctx, s, false, false) != text {
		return false
	}

	return readsAs(body, text) && own == text
}

// fieldText returns the text of the value of a type field that holds the
// string text in place of old. For a nil old, it returns the text of a new
// field. The edit writes the text inside a flow collection when flow is
// true. The field keeps the quotes of old. Outside a flow collection, it
// takes the plain text where [plainText] reports true. Every other field
// takes the text that go-yaml's flow encoder writes for the string. The
// model holds the string itself, as [fieldScalar] gives it, so the check
// of the write compares the text that fieldText chose with the string.
func fieldText(ctx context.Context, text string, old *token.Token, flow bool) (string, error) {
	if s, quoted := scalarStyle(text, old); quoted {
		return s, nil
	}

	if !flow && plainText(ctx, text) {
		return text, nil
	}

	r, err := render(ctx, text, 2, false, noFlow, nil, true)
	if err != nil {
		return "", err
	}

	return r.flow, nil
}
