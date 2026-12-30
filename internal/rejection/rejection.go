// Package rejection words the errors that the go-yaml decoder returns when
// it rejects a value. Its messages address a reader of the document, who
// might not know the Go target.
//
// The decoder words the messages of a [yaml.TypeError] and a
// [yaml.OverflowError] for the Go target. They name the Go type of the
// target. The message of a [yaml.TypeError] can also name a struct field.
// That field is the outermost one on the way to the value, not the field
// that holds the value. Both errors also have fields that hold the type of
// the target and the type or the number that they refuse. [Classify]
// writes its message from these fields, and it names kinds of YAML values
// in place of Go types. It also gives each rejection a [Label], which a
// caller maps to an error that a reader matches.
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

	// WrongKind labels a value of a kind that its target does not take. It
	// also labels a value of the same kind as its target but of another
	// type.
	WrongKind

	// Overflow labels a number outside the range of the integer type of its
	// target.
	Overflow

	// UnknownField labels a mapping key that does not match any field of
	// the target.
	UnknownField
)

// The names that a message gives to the kinds of YAML values.
const (
	kindMapping  = "mapping"
	kindSequence = "sequence"
	kindString   = "string"
	kindInteger  = "integer"
	kindFloat    = "float"
	kindBoolean  = "boolean"
	kindNull     = "null"

	// The name of a target of type [ast.MappingValueNode]. Such a target
	// refuses a mapping, even one with a single entry.
	kindMappingEntry = "mapping entry"

	// The name of a target that takes only a null, such as a channel. An
	// interface that rejects a value has this name too.
	kindNone = "no value"
)

// bytesType is the type of the value that the decoder reads under a
// !!binary tag. [kindOfType] calls it "binary" and not a sequence.
var bytesType = reflect.TypeFor[[]byte]()

// Classify returns a message for err, worded for the document, and the
// [Label] of err. The error is a rejection that the go-yaml decoder
// returned:
//
//   - A [yaml.TypeError] or a [yaml.UnexpectedNodeTypeError] refuses a
//     value of the wrong kind. Its message reads "expected integer, got
//     string", and its label is [WrongKind].
//   - A [yaml.OverflowError] refuses a number that overflows an integer
//     type. Its message gives the range of the type, as in "expected
//     integer from -128 to 127, got 300". Its label is [Overflow].
//   - A [yaml.UnknownFieldError] refuses an unknown field. It keeps the
//     message that the decoder gave it, which names the field as the
//     document does. Its label is [UnknownField].
//
// The decoder can also reject a value for its Go type alone, when that type
// and the type of the target hold the same kind of value, such as int8 and
// int. The kind does not tell the two types apart, so the message reads
// "expected integer, got integer of another type". It does not name either
// type. A target of a go-yaml node type can also refuse a node of its own
// kind, such as an [ast.StringNode] at a block scalar. That message has the
// same form.
//
// Any other error keeps the message that the decoder gave it, and its label
// is [None].
func Classify(err yaml.Error) (string, Label) {
	switch e := err.(type) { //nolint:errorlint // The decoder returns these types unwrapped.
	case *yaml.TypeError:
		return wrongKind(kindOfType(e.DstType), kindOfType(e.SrcType)), WrongKind

	case *yaml.UnexpectedNodeTypeError:
		want, got := kindOfNode(e.Expected), kindOfNode(e.Actual)
		if e.Expected == ast.MappingValueType {
			// The parser reads every mapping as an [ast.MappingNode], so a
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

// RefusesMapping reports whether [Classify] labels err [WrongKind] and
// calls the refused value a mapping. Such an error is a [yaml.TypeError] or
// a [yaml.UnexpectedNodeTypeError].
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

// kindOfType returns the name that a message gives to the kind of YAML
// value that the Go type t holds. It does not use the Go name of t. A nil t
// stands for a null, and a pointer has the kind of the type that it points
// to. A channel, a function, a complex number, or an unsafe pointer takes
// only a null, so its kind is [kindNone]. The kind of an interface is
// [kindNone] too. The decoder rejects a value for an interface only when
// the interface has methods that the Go type of the value lacks.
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

// kindOfNode returns the name that a message gives to the kind of YAML
// value that a node of type t holds. For a type that does not hold a value,
// such as an anchor, it returns the name that go-yaml gives the type.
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
// type t in decimal, and true. It returns false when t is nil or not an
// integer type.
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
