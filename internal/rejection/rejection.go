// Package rejection words the errors the go-yaml decoder returns when it
// rejects a value, for a reader of the document rather than of the Go
// target.
//
// The decoder words a [yaml.TypeError] and a [yaml.OverflowError] for the
// Go target. It names the outermost struct field on the way to the value
// rather than the field that holds it. Those errors carry what they
// compare in typed fields. So [Classify] writes the message from the
// fields, with the kinds of YAML values that the document holds in place
// of Go types. It also gives each rejection a [Label], which a caller maps
// to an error a reader matches.
package rejection

import (
	"fmt"
	"math"
	"reflect"
	"strconv"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"

	"go.jacobcolvin.com/niceyaml/internal/unmarshaler"
)

// Label names what a rejection says about its value. The zero Label is
// [None].
type Label int

const (
	// None labels a rejection that does not name a kind, a range, or a
	// field.
	None Label = iota

	// WrongKind labels a value of a kind its target does not take, or of
	// another type than its target.
	WrongKind

	// Overflow labels a number outside the range of its integer type.
	Overflow

	// UnknownField labels a mapping key that does not match any field of
	// the target.
	UnknownField
)

// The names a rejection gives the kinds of YAML values.
const (
	kindMapping  = "mapping"
	kindSequence = "sequence"
	kindString   = "string"
	kindInteger  = "integer"
	kindFloat    = "float"
	kindBoolean  = "boolean"
	kindNull     = "null"

	// The name of an [ast.MappingValueNode] target, which a mapping of one
	// entry does not fill either.
	kindMappingEntry = "mapping entry"

	// The name a target takes when only a null decodes into it, as for a
	// channel. An interface that rejects a value takes this name too.
	kindNone = "no value"
)

// bytesType is the byte slice type that a !!binary tag reads as.
// [kindOfType] names it apart from its kind.
var bytesType = reflect.TypeFor[[]byte]()

// Classify returns the message of err, a rejection the go-yaml decoder
// returned, worded for the document, and its [Label]:
//
//   - A value of the wrong kind, a [yaml.TypeError] or a
//     [yaml.UnexpectedNodeTypeError], reads "expected integer, got
//     string", labeled [WrongKind].
//   - A number that overflows an integer type, a [yaml.OverflowError],
//     reads "expected integer from -128 to 127, got 300", with the range
//     of the type, labeled [Overflow].
//   - An unknown field, a [yaml.UnknownFieldError], keeps the message that
//     the decoder gave it, labeled [UnknownField]. That message names the
//     field as the document does.
//
// The decoder can also reject a value for its Go type alone. The two types
// then hold the same kind of value, as int8 and int do. A message from
// kinds alone reads "expected integer, got integer", so the message reads
// "expected integer, got integer of another type" and does not name either
// type. A target of a go-yaml node type can refuse a node of its own kind
// too, such as an [ast.StringNode] at a block scalar, and that message
// reads the same way.
//
// Any other error keeps the message the decoder gave it and gets [None].
func Classify(err yaml.Error) (string, Label) {
	switch e := err.(type) { //nolint:errorlint // The decoder returns these types unwrapped.
	case *yaml.TypeError:
		return wrongKind(kindOfType(e.DstType), kindOfType(e.SrcType)), WrongKind

	case *yaml.UnexpectedNodeTypeError:
		want, got := kindOfNode(e.Expected), kindOfNode(e.Actual)
		if e.Expected == ast.MappingValueType {
			// The parser gives every mapping as an [ast.MappingNode], so a
			// target of this type refuses a mapping too.
			want = kindMappingEntry
		}

		return wrongKind(want, got), WrongKind

	case *yaml.OverflowError:
		lo, hi, ok := integerRange(e.DstType)
		if !ok {
			return fmt.Sprintf("expected %s, got %s", kindOfType(e.DstType), e.SrcNum), Overflow
		}

		return fmt.Sprintf("expected %s from %s to %s, got %s", kindInteger, lo, hi, e.SrcNum), Overflow

	case *yaml.UnknownFieldError:
		return err.GetMessage(), UnknownField

	default:
		return err.GetMessage(), None
	}
}

// wrongKind returns the message for a value of the kind got where the target
// takes the kind want.
func wrongKind(want, got string) string {
	if want == got {
		return fmt.Sprintf("expected %s, got %s of another type", want, got)
	}

	return fmt.Sprintf("expected %s, got %s", want, got)
}

// RefusesMapping reports whether err refuses a mapping for its kind. That
// is a [yaml.TypeError] or a [yaml.UnexpectedNodeTypeError] whose refused
// value [Classify] names a mapping.
func RefusesMapping(err yaml.Error) bool {
	switch e := err.(type) { //nolint:errorlint // The decoder returns these types unwrapped.
	case *yaml.TypeError:
		return kindOfType(e.SrcType) == kindMapping
	case *yaml.UnexpectedNodeTypeError:
		return kindOfNode(e.Actual) == kindMapping
	default:
		return false
	}
}

// kindOfType returns the kind of YAML value that the Go type t holds, for
// the message of a rejection, and never a Go type name. A nil t is a null,
// and a pointer names what it points to. A channel, a function, a complex
// number, or an unsafe pointer takes only a null, so it is [kindNone]. An
// interface is [kindNone] too. The decoder rejects a value for an interface
// only when the interface has methods that the Go type of the value lacks.
func kindOfType(t reflect.Type) string {
	if t == nil {
		return kindNull
	}

	t = unmarshaler.Base(t)

	switch t {
	case unmarshaler.TimeType:
		return "timestamp"
	case unmarshaler.DurationType:
		return "duration"
	case bytesType:
		return "binary"
	case unmarshaler.MapSliceType:
		return kindMapping
	}

	switch t.Kind() {
	case reflect.Bool:
		return kindBoolean
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return kindInteger
	case reflect.Float32, reflect.Float64:
		return kindFloat
	case reflect.String:
		return kindString
	case reflect.Slice, reflect.Array:
		return kindSequence
	case reflect.Map, reflect.Struct:
		return kindMapping
	default:
		return kindNone
	}
}

// kindOfNode returns the kind of YAML value a node of type t holds, for
// the message of a rejection. A type that does not hold a value, such as
// an anchor, has the name that go-yaml gives it.
func kindOfNode(t ast.NodeType) string {
	switch t {
	case ast.MappingType, ast.MappingValueType:
		return kindMapping
	case ast.SequenceType:
		return kindSequence
	case ast.StringType, ast.LiteralType:
		return kindString
	case ast.IntegerType:
		return kindInteger
	case ast.FloatType, ast.InfinityType, ast.NanType:
		return kindFloat
	case ast.BoolType:
		return kindBoolean
	case ast.NullType:
		return kindNull
	default:
		return t.YAMLName()
	}
}

// integerRange returns the lowest and the highest value of the integer
// type t in decimal, or false for a type of any other kind.
func integerRange(t reflect.Type) (string, string, bool) {
	if t == nil {
		return "", "", false
	}

	switch t.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		shift := 64 - t.Bits()

		return strconv.FormatInt(math.MinInt64>>shift, 10), strconv.FormatInt(math.MaxInt64>>shift, 10), true

	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return "0", strconv.FormatUint(math.MaxUint64>>(64-t.Bits()), 10), true

	default:
		return "", "", false
	}
}
