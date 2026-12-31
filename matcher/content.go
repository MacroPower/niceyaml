package matcher

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strconv"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/internal/hook"
	"go.jacobcolvin.com/niceyaml/internal/unmarshaler"
	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
	"go.jacobcolvin.com/niceyaml/paths"
)

// Scalar is the set of types that the want of [Content] can have. It holds
// the string, bool, integer, and float types, and every type defined on
// one of them, such as [time.Duration].
type Scalar interface {
	~string | ~bool |
		~int | ~int8 | ~int16 | ~int32 | ~int64 |
		~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64 | ~uintptr |
		~float32 | ~float64
}

// contentMatcher matches documents by a single YAML scalar.
type contentMatcher[T Scalar] struct {
	want T
	path paths.Path
}

// Content creates a new [Matcher] that matches documents whose scalar at
// path holds want. The type of want decides how Match reads the scalar:
//
//	// Matches kind: Deployment.
//	matcher.Content(paths.Doc().Child("kind"), "Deployment")
//
//	// Matches version: 1.0 and version: 1.
//	matcher.Content(paths.Doc().Child("version"), 1.0)
//
// A string matches the text of the scalar, quoted or plain, as [Text]
// reads it. A plain number or bool keeps its spelling, so "1.10" matches
// version: 1.10 and "1.1" does not.
//
// Numbers and bools match by value. A number matches a scalar that YAML
// reads as a number, and a bool matches one that YAML reads as a bool. So
// 16 matches version: 0x10 and 1.0 matches version: 1, but 2 does not
// match version: "2", which is a string. An integer does not match a value
// with a fraction, and a NaN matches .nan.
//
// A type defined on a string, a bool, or a number reads as that underlying
// type does. A type that decodes itself through an UnmarshalYAML or
// UnmarshalText method matches the value that its own decode gives. A
// [time.Duration] reads text such as 5s and does not read a number.
//
// A type that a rule of [niceyaml.WithTypeRules] decodes matches the value
// that the rule gives, which is the value of a decode into that type. Such
// a rule is a [niceyaml.CustomUnmarshaler] for the type of want. For a type
// with an UnmarshalJSON method and no UnmarshalYAML or UnmarshalText
// method, it is also [niceyaml.JSONUnmarshalers]. Match then compares want
// with that value alone. So the spelling of the scalar, its quotes, and its
// fraction do not decide the result.
//
// The decode of a type through such a rule or through a method starts from
// the value that a [niceyaml.TypeDefaults] rule of the source gives the
// type. A want equal to that value thus matches when the rule or the method
// keeps it.
//
// When the type of want has a Validate or ValidateContext method, Match
// validates the value that it reads, as a decode into that type does. It
// returns the error of a value that fails.
//
// A null does not match any want. A mapping or a sequence matches only a
// want whose type reads it through an UnmarshalYAML method of its own or
// through a rule of the source. Documents without the path do not match,
// and neither do scalars that do not read as the type of want. To match a
// null, use a [Func], as its example does. To test the text of a scalar
// rather than compare it, use [Text].
//
// The path resolves as [niceyaml.Node.At] resolves it. A `$` path starts
// from the root of the document, and an `@` path starts from the
// [niceyaml.Node] that the matcher gets.
//
// Match returns the error of a path that cannot resolve, so a registry
// stops at the document rather than routing it elsewhere. Such a path can
// hold a wildcard selector or reach an alias that does not resolve. An
// alias does not resolve when neither the document before it nor a
// reference document defines its anchor. A path also cannot enter an alias
// that lies inside the value of its own anchor. A path whose key lookups
// read far more nodes under `<<` merge keys than the document holds
// returns an error that wraps [paths.ErrExcessiveMerging].
//
// Match returns the error of a context that ended too. It also returns the
// error of a panic in a rule for the type of want, or in an UnmarshalYAML,
// UnmarshalText, Validate, or ValidateContext method of that type. That
// error holds a [*niceyaml.PanicError].
//
// An alias at the end of the path can read a reference document of
// [niceyaml.WithReferences]. Match then reads the scalar of its anchor,
// with the spelling and the quotes that the reference document gives it. A
// path through such an alias returns an error that wraps
// [paths.ErrReferenceAlias].
//
// Match refuses a document whose aliases make the read cost far more than
// the document holds, unless [niceyaml.WithAliasLimit] disabled the limit
// for its source. It refuses such a document before it decodes anything,
// as a decode does. The error marks the document at fault, as
// [niceyaml.IsInvalid] describes, and it matches
// [niceyaml.ErrExcessiveAliasing].
//
// For several conditions, use [All] (AND) or [Any] (OR):
//
//	// Matches kind: Deployment AND apiVersion: apps/v1.
//	matcher.All(
//	    matcher.Content(paths.Doc().Child("kind"), "Deployment"),
//	    matcher.Content(paths.Doc().Child("apiVersion"), "apps/v1"),
//	)
//
// The Matcher describes itself as `$.kind is "Deployment"`, through
// [Describer]. That description is the reason that
// [go.jacobcolvin.com/niceyaml/schema.When] gives when it declines.
//
// The description gives want as a value of its basic type, so a String
// method on the type of want does not change it. A string reads in quotes.
// A number or a bool reads as Go formats it, such as 3 or true. When the
// type of want decodes itself through an UnmarshalYAML or UnmarshalText
// method, want reads as Go formats it. Such a want of a string kind also
// reads in quotes. A [time.Duration] reads as Go formats it too, such as
// 5s. The rules of a source do not change the description.
func Content[T Scalar](path paths.Path, want T) Matcher {
	return &contentMatcher[T]{path: path, want: want}
}

// Describe implements [Describer].
func (m *contentMatcher[T]) Describe() string {
	return m.path.String() + " is " + describeScalar(m.want)
}

// describeScalar returns want as a description reads it. A string reads in
// quotes. A type that [isPlain] reports as plain reads as the basic type
// of its kind, so a defined type with a String method reads as the value
// that Match compares. Any other type, such as [time.Duration], reads as
// Go formats it.
func describeScalar[T Scalar](want T) string {
	v := reflect.ValueOf(want)

	if isPlain(v.Type()) {
		v = v.Convert(basicTypes[v.Kind()])
	}

	if v.Kind() == reflect.String {
		return fmt.Sprintf("%q", v.Interface())
	}

	return fmt.Sprint(v.Interface())
}

// Match implements [Matcher].
func (m *contentMatcher[T]) Match(ctx context.Context, doc *niceyaml.Node) (bool, error) {
	t := reflect.TypeFor[T]()

	node, raw, err := readScalar(ctx, doc, m.path)
	if err != nil || raw == nil {
		return false, err
	}

	ruled := decodesByRule(node, t)

	// The decoder reads some plain floats, such as 1e3, as strings. For a
	// time.Duration without a rule, it hands them to time.ParseDuration,
	// which returns its own error. A number never decodes into such a
	// time.Duration, so such a float does not match, as 1.5e3 does not.
	if t == unmarshaler.DurationType && !ruled && isFloatScalar(node, raw) {
		return false, nil
	}

	// A decode that fails means that the value does not read as T, which
	// is a no rather than a failure. The same is true of an error that the
	// UnmarshalYAML method of the value or a rule for T returns.
	got, err := decodeScalar[T](ctx, node, ruled)
	if declines(err) {
		return false, nil
	}

	if err != nil {
		return false, err
	}

	gotValue, wantValue := reflect.ValueOf(got), reflect.ValueOf(m.want)

	// A rule decides what the value of the scalar is, so the scalar as the
	// document writes it does not take part.
	if ruled {
		return scalarEqual(gotValue, wantValue), nil
	}

	return matchScalar(node, raw, gotValue, wantValue), nil
}

// readScalar returns the node at path, resolved from doc, and the value of
// that node as the YAML types name it. It returns a nil value and a nil
// error when doc does not hold a node at path, when the node holds a null,
// or when the decoder rejects the node. The matcher reports false in those
// cases.
//
// Each decode applies the alias limit of the document before the decoder
// reads the node. An alias error does not match [niceyaml.ErrDecode], so
// readScalar returns it.
func readScalar(ctx context.Context, doc *niceyaml.Node, path paths.Path) (*niceyaml.Node, any, error) {
	err := ctx.Err()
	if err != nil {
		//nolint:wrapcheck // The error of the context is the reason the matcher cannot decide.
		return nil, nil, err
	}

	node, err := doc.At(path)
	if errors.Is(err, paths.ErrNotFound) {
		return nil, nil, nil
	}

	if err != nil {
		//nolint:wrapcheck // The Node binds the error already.
		return nil, nil, err
	}

	// Read the value as the YAML types name it first. A decode into the
	// type of the matcher loses what tells a null from an empty string or
	// a false. It also loses the fraction of a value that it truncates to
	// an integer. A decode into any yields only the built-in types of
	// YAML, which do not validate themselves. So it does not need the
	// self-validation walk. A function of the source for any replaces the
	// value that YAML names, and a default for any replaces a null. So the
	// decode removes both rules.
	raw, err := node.Decode[any](ctx,
		niceyaml.WithSelfValidation(false),
		niceyaml.OverrideTypeRules(
			niceyaml.CustomUnmarshaler[any](nil),
			niceyaml.TypeDefaults[any](nil),
		),
	)
	if declines(err) {
		return nil, nil, nil
	}

	if err != nil {
		return nil, nil, err
	}

	return node, raw, nil
}

// declines reports whether err, the error of a decode that a matcher ran,
// says that the value does not read as the type that the matcher asked
// for. A matcher reads such an error as a no rather than a failure. It
// reports true for errors that match [niceyaml.ErrDecode] and do not hold
// a [*niceyaml.PanicError]. A panic marks a bug in code rather than a
// fault in the document, so a matcher returns its error.
func declines(err error) bool {
	var p *niceyaml.PanicError

	return !errors.As(err, &p) && errors.Is(err, niceyaml.ErrDecode)
}

// decodesByRule reports whether the rules that [niceyaml.WithTypeRules]
// gives the source of node decode a value of type t. Such a rule is a
// [niceyaml.CustomUnmarshaler] for t, which the decoder calls ahead of any
// unmarshaler method of t. For a t with an UnmarshalJSON method and none of
// the unmarshalers that every decode honors, it is also
// [niceyaml.JSONUnmarshalers].
func decodesByRule(node *niceyaml.Node, t reflect.Type) bool {
	rules := hook.Unmarshalers(node.Source().TypeRules())

	return rules.Custom(t) || (!unmarshaler.DecodesItself(t) && rules.Calls(t))
}

// decodeScalar returns the value that node decodes to as a T, validated as
// a decode of a T validates it. The ruled argument is the result of
// [decodesByRule] for T.
//
// When ruled is false and [isPlain] reports true for T, decodeScalar
// decodes into the basic type of the kind of T. The decoder reads that type
// the same way when the source does not have a rule for it. The go-yaml
// decoder cannot set a type defined on a float from a float that it reads
// as a string, such as 1e3. It can set the basic type from such a float.
func decodeScalar[T Scalar](ctx context.Context, node *niceyaml.Node, ruled bool) (T, error) {
	t := reflect.TypeFor[T]()

	// A rule or a method that decodes a T can keep the value that a
	// [niceyaml.TypeDefaults] rule gives T. Only a decode into a T itself
	// starts from that value.
	if ruled || !isPlain(t) {
		//nolint:wrapcheck // The Node binds the error already.
		return node.Decode[T](ctx)
	}

	var got T

	decoded := reflect.New(basicTypes[t.Kind()])

	// The basic type does not have the Validate or ValidateContext method
	// of T, so SelfValidate validates the value after the conversion to T.
	// A rule for the basic type does not decode a T.
	err := node.DecodeInto(ctx, decoded.Interface(), niceyaml.WithSelfValidation(false), withoutBasicRules)
	if err != nil {
		//nolint:wrapcheck // The Node binds the error already.
		return got, err
	}

	reflect.ValueOf(&got).Elem().Set(decoded.Elem().Convert(t))

	err = node.SelfValidate(ctx, &got)

	//nolint:wrapcheck // The Node binds the error already.
	return got, err
}

// scalarEqual reports whether got and want, two values of one [Scalar]
// type, hold the same value. It counts two NaNs as equal.
func scalarEqual(got, want reflect.Value) bool {
	if isFloat(got.Kind()) {
		return floatEqual(got.Float(), want.Float())
	}

	return got.Equal(want)
}

// matchScalar reports whether got, the value that node decoded to, matches
// want. The raw argument holds the value of node as the YAML types name
// it. Both got and want hold the type of the want that [Content] took. That
// type is one for which [decodesByRule] reports false.
func matchScalar(node *niceyaml.Node, raw any, got, want reflect.Value) bool {
	plain := isPlain(got.Type())

	switch kind := got.Kind(); {
	case kind == reflect.String:
		text := got.String()

		// A string type that decodes itself keeps the value its own decode
		// gave.
		if plain {
			text = writtenText(node, text)
		}

		return text == want.String()

	case kind == reflect.Bool:
		return got.Bool() == want.Bool()

	// The decoder converts a string that Go parses as a number, such as
	// "2", inf, or 0x1p-2, into a number type. YAML reads such a scalar as
	// a string, so it does not match a number want.
	case plain && isNonNumberString(node, raw):
		return false

	case isFloat(kind):
		if kind == reflect.Float32 && !floatHoldsFloat32(raw, got) {
			return false
		}

		return floatEqual(got.Float(), want.Float())

	default:
		return floatHoldsInteger(raw, got) && got.Equal(want)
	}
}

var (
	// The basicTypes map holds the basic type of each kind of [Scalar].
	basicTypes = map[reflect.Kind]reflect.Type{
		reflect.String:  reflect.TypeFor[string](),
		reflect.Bool:    reflect.TypeFor[bool](),
		reflect.Int:     reflect.TypeFor[int](),
		reflect.Int8:    reflect.TypeFor[int8](),
		reflect.Int16:   reflect.TypeFor[int16](),
		reflect.Int32:   reflect.TypeFor[int32](),
		reflect.Int64:   reflect.TypeFor[int64](),
		reflect.Uint:    reflect.TypeFor[uint](),
		reflect.Uint8:   reflect.TypeFor[uint8](),
		reflect.Uint16:  reflect.TypeFor[uint16](),
		reflect.Uint32:  reflect.TypeFor[uint32](),
		reflect.Uint64:  reflect.TypeFor[uint64](),
		reflect.Uintptr: reflect.TypeFor[uintptr](),
		reflect.Float32: reflect.TypeFor[float32](),
		reflect.Float64: reflect.TypeFor[float64](),
	}

	// The withoutBasicRules option removes the function that a source gives
	// any of the basicTypes.
	withoutBasicRules = niceyaml.OverrideTypeRules(
		niceyaml.CustomUnmarshaler[string](nil),
		niceyaml.CustomUnmarshaler[bool](nil),
		niceyaml.CustomUnmarshaler[int](nil),
		niceyaml.CustomUnmarshaler[int8](nil),
		niceyaml.CustomUnmarshaler[int16](nil),
		niceyaml.CustomUnmarshaler[int32](nil),
		niceyaml.CustomUnmarshaler[int64](nil),
		niceyaml.CustomUnmarshaler[uint](nil),
		niceyaml.CustomUnmarshaler[uint8](nil),
		niceyaml.CustomUnmarshaler[uint16](nil),
		niceyaml.CustomUnmarshaler[uint32](nil),
		niceyaml.CustomUnmarshaler[uint64](nil),
		niceyaml.CustomUnmarshaler[uintptr](nil),
		niceyaml.CustomUnmarshaler[float32](nil),
		niceyaml.CustomUnmarshaler[float64](nil),
	)

	// The floatSyntax pattern matches the decimal and exponent spellings
	// of a float in the YAML 1.2 core schema. It leaves out the infinity
	// and NaN spellings. The decoder reads most of those spellings as
	// floats, and it cannot convert the rest, such as +.inf, into a number
	// type.
	floatSyntax = regexp.MustCompile(`^[-+]?(\.\d+|\d+(\.\d*)?)([eE][-+]?\d+)?$`)
)

// isFloatScalar reports whether raw, the value of node as the YAML types
// name it, holds a float or a string in the YAML float syntax. Only the
// syntax decides, so 1e999, which overflows a float64, counts. A scalar
// that the document writes as a string, such as "1e3", does not count.
func isFloatScalar(node *niceyaml.Node, raw any) bool {
	if isExplicitString(node, raw) {
		return false
	}

	switch v := raw.(type) {
	case float64:
		return true
	case string:
		return floatSyntax.MatchString(v)
	default:
		return false
	}
}

// isPlain reports whether the decoder reads t as it reads the basic type
// of its kind. It reports true when t is not [time.Duration] and its
// pointer does not implement any of the unmarshalers that the decoder
// honors in every decode. Methods that do not take part in decoding, such
// as a String method, leave a type plain.
//
// A [time.Duration] decodes by a rule of its own, as a type with an
// unmarshaler does. A type defined on [time.Duration] does not get that
// rule.
//
// The result does not depend on the rules that [niceyaml.WithTypeRules]
// gives the source of a document. [decodesByRule] reports the types that
// those rules decode.
func isPlain(t reflect.Type) bool {
	return t != unmarshaler.DurationType &&
		!slices.ContainsFunc(unmarshaler.Interfaces, reflect.PointerTo(t).Implements)
}

// writtenText returns the text of the scalar that node holds. The decoded
// argument is the string that node decodes to. The decoder respells a
// number or a bool that it reads into a string, so 1.10 becomes "1.1",
// 0x10 becomes "16", and True becomes "true".
//
// For an integer, a float, an infinity, a NaN, or a bool, writtenText
// returns the text as the document spells it. For any other scalar, and
// for any scalar under a !!binary tag, it returns decoded. It finds the
// scalar with [valueNode].
func writtenText(node *niceyaml.Node, decoded string) string {
	n, tags := valueNode(node)
	if tags.binary {
		return decoded
	}

	switch v := n.(type) {
	case *ast.IntegerNode, *ast.FloatNode, *ast.InfinityNode, *ast.NanNode, *ast.BoolNode:
		return v.GetToken().Value
	default:
		return decoded
	}
}

// isExplicitString reports whether node holds a scalar that the document
// writes as a string: a quoted scalar, a block scalar, or a scalar with a
// !!str tag. It finds the scalar with [valueNode]. It reports false when
// raw, the value as the YAML types name it, is not a string. So a tag such
// as !!int on a quoted scalar decides the type.
func isExplicitString(node *niceyaml.Node, raw any) bool {
	if _, ok := raw.(string); !ok {
		return false
	}

	n, tags := valueNode(node)
	if tags.str {
		return true
	}

	switch v := n.(type) {
	case *ast.LiteralNode:
		return true
	case *ast.StringNode:
		t := v.GetToken().Type

		return t == token.SingleQuoteType || t == token.DoubleQuoteType

	default:
		return false
	}
}

// passedTags holds which tags [valueNode] passed. A tag that names one of
// them counts too, as !e!str does when a %TAG directive gives "!e!" the
// prefix "tag:yaml.org,2002:".
type passedTags struct {
	// Whether one of the tags is !!str.
	str bool
	// Whether one of the tags is !!binary. A "%TAG !!" directive with a
	// custom prefix makes a !!binary tag a tag of that prefix. Such a tag
	// does not count, because the decoder does not read base64 under it.
	binary bool
}

// valueNode looks through the anchors, tags, and aliases of node and
// returns the node that they wrap. It also returns the [passedTags] on the
// way. It follows each alias to the content of its anchor, in the document
// or in a reference document, as the decoder does. The first result is nil
// for an alias that does not resolve or that leads back to itself.
//
// [niceyaml.Node.At] scopes an alias at the end of a path as the document
// writes it. So the node of `version: *v` or `version: !t *v` holds the
// alias.
func valueNode(node *niceyaml.Node) (ast.Node, passedTags) {
	var (
		n        = node.AST()
		tags     passedTags
		followed []*ast.AliasNode
	)

	for !astnode.IsNil(n) {
		switch v := n.(type) {
		case *ast.AnchorNode:
			n = v.Value
		case *ast.TagNode:
			name := yamlscan.NodeTag(v)
			tags.str = tags.str || name == token.StringTag
			tags.binary = tags.binary ||
				name == token.BinaryTag && (v.Directive == nil || yamlscan.CoreDirective(v))

			n = v.Value

		case *ast.AliasNode:
			if slices.Contains(followed, v) {
				return nil, tags
			}

			followed = append(followed, v)

			target, err := hook.AliasContent(node, v)
			if err != nil {
				return nil, tags
			}

			n = target

		default:
			return n, tags
		}
	}

	return nil, tags
}

// isNonNumberString reports whether raw, the value of node as the YAML
// types name it, is a string that YAML does not read as a number. Such a
// string is a scalar that the document writes as a string, or a plain
// scalar outside the YAML float syntax, such as inf or 0x1p-2.
func isNonNumberString(node *niceyaml.Node, raw any) bool {
	if _, ok := raw.(string); !ok {
		return false
	}

	if isExplicitString(node, raw) {
		return true
	}

	_, ok := rawFloat(raw)

	return !ok
}

// floatEqual reports whether a and b hold the same value. It counts two
// NaNs as equal, so a NaN want matches a .nan in the document.
func floatEqual(a, b float64) bool {
	return a == b || (math.IsNaN(a) && math.IsNaN(b))
}

// floatEqualsInteger reports whether f holds exactly the value of the
// integer v. It compares the two as 64-bit integers, because a float64
// cannot hold every integer greater than 2^53.
func floatEqualsInteger(f float64, v reflect.Value) bool {
	if f != math.Trunc(f) {
		return false
	}

	if isUnsigned(v.Kind()) {
		if f < 0 || f >= math.MaxUint64 {
			return false
		}

		return uint64(f) == v.Uint()
	}

	if f < math.MinInt64 || f >= math.MaxInt64 {
		return false
	}

	return int64(f) == v.Int()
}

// floatHoldsInteger reports whether raw, the value as the YAML types name
// it, can match v, the integer that a decode of raw gave. It reports true
// for a raw value that does not hold a float. An integer never matches a
// float with a fraction. The decoder converts a float to an integer type
// without a range check. On some platforms, the conversion turns -.inf or
// 1e19 into the lowest or highest int64, so the float must also hold the
// value of v. A type that decodes itself reads the float its own way, so
// only the fraction counts for it.
func floatHoldsInteger(raw any, v reflect.Value) bool {
	f, ok := rawFloat(raw)
	if !ok {
		return true
	}

	if f != math.Trunc(f) {
		return false
	}

	return !isPlain(v.Type()) || floatEqualsInteger(f, v)
}

// floatHoldsFloat32 reports whether raw, the value as the YAML types name
// it, can match v, the float32 that a decode of raw gave. It reports true
// for a raw value that does not hold a float.
//
// The decoder converts a float to a float32 without a range check. The
// conversion turns a finite value too large for a float32, such as 1e39,
// into an infinity. So an infinite v matches only an infinite float. A
// type that decodes itself reads the float its own way, so
// floatHoldsFloat32 reports true for it.
func floatHoldsFloat32(raw any, v reflect.Value) bool {
	if !isPlain(v.Type()) || !math.IsInf(v.Float(), 0) {
		return true
	}

	f, ok := rawFloat(raw)

	return !ok || math.IsInf(f, 0)
}

// rawFloat returns the float that raw holds, and reports whether raw holds
// one. The raw argument is the value as the YAML types name it. The
// decoder reads some plain floats, such as 25e-1 and 1e19, as strings, and
// it converts them when it decodes them into an integer. So a string
// counts when it has the YAML float syntax. A string that only Go parses
// as a float, such as inf or 0x1p-2, does not count.
func rawFloat(raw any) (float64, bool) {
	switch v := raw.(type) {
	case float64:
		return v, true
	case string:
		if !floatSyntax.MatchString(v) {
			return 0, false
		}

		f, err := strconv.ParseFloat(v, 64)

		return f, err == nil

	default:
		return 0, false
	}
}

func isUnsigned(k reflect.Kind) bool {
	return k >= reflect.Uint && k <= reflect.Uintptr
}

func isFloat(k reflect.Kind) bool {
	return k == reflect.Float32 || k == reflect.Float64
}
