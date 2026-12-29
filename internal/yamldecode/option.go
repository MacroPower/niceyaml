// The decode options below are copies of go-yaml's option.go. Go-yaml's
// options set unexported fields of go-yaml's Decoder, so they cannot set
// the fields of the copy.

package yamldecode

import (
	"context"
	"io"
	"reflect"
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/internal/yamldecode/format"
)

// DecodeOption functional option type for Decoder
type DecodeOption func(d *Decoder) error

// ReferenceReaders pass to Decoder that reference to anchor defined by
// passed readers
func ReferenceReaders(readers ...io.Reader) DecodeOption {
	return func(d *Decoder) error {
		d.referenceReaders = append(d.referenceReaders, readers...)
		return nil
	}
}

// ReferenceFiles pass to Decoder that reference to anchor defined by
// passed files
func ReferenceFiles(files ...string) DecodeOption {
	return func(d *Decoder) error {
		d.referenceFiles = files
		return nil
	}
}

// ReferenceDirs pass to Decoder that reference to anchor defined by files
// under the passed dirs
func ReferenceDirs(dirs ...string) DecodeOption {
	return func(d *Decoder) error {
		d.referenceDirs = dirs
		return nil
	}
}

// RecursiveDir search yaml file recursively from passed dirs by
// ReferenceDirs option
func RecursiveDir(isRecursive bool) DecodeOption {
	return func(d *Decoder) error {
		d.isRecursiveDir = isRecursive
		return nil
	}
}

// Validator set StructValidator instance to Decoder
func Validator(v StructValidator) DecodeOption {
	return func(d *Decoder) error {
		d.validator = v
		return nil
	}
}

// Strict enable DisallowUnknownField
func Strict() DecodeOption {
	return func(d *Decoder) error {
		d.disallowUnknownField = true
		return nil
	}
}

// DisallowUnknownField causes the Decoder to return an error when the
// destination is a struct and the input contains object keys that do not
// match any non-ignored, exported fields in the destination. A map that a
// struct holds inline takes every key that the struct does not name, so
// such a struct does not have unknown fields. An inline field that decodes
// itself takes every key too, except where it decodes a struct through the
// callback of the decoder. It then takes the keys that the struct
// declares, even when it also decodes a map there.
func DisallowUnknownField() DecodeOption {
	return func(d *Decoder) error {
		d.disallowUnknownField = true
		return nil
	}
}

// AllowFieldPrefixes, when paired with [DisallowUnknownField], allows
// fields with the specified prefixes to bypass the unknown field check.
func AllowFieldPrefixes(prefixes ...string) DecodeOption {
	return func(d *Decoder) error {
		d.allowedFieldPrefixes = append(d.allowedFieldPrefixes, prefixes...)
		return nil
	}
}

// AllowUnknownField has a decode under [DisallowUnknownField] or
// [ReportUnknownField] accept each unknown field for which allow reports
// true. The decoder passes allow the node of the key and the name that it
// read from the key. A field that allow accepts does not fail the decode,
// and the decode does not report it. A field with a prefix of
// [AllowFieldPrefixes] does not reach allow.
//
// The decoder asks allow each time that it reads the mapping of the key.
// An alias that takes the value that the decoder read for its anchor does
// not read the mapping again. So allow must give one answer for a key at
// every read.
func AllowUnknownField(allow func(key ast.Node, name string) bool) DecodeOption {
	return func(d *Decoder) error {
		d.allowUnknownField = allow
		return nil
	}
}

// AllowDuplicateMapKey ignore syntax error when mapping keys that are
// duplicates.
func AllowDuplicateMapKey() DecodeOption {
	return func(d *Decoder) error {
		d.allowDuplicateMapKey = true
		return nil
	}
}

// UseOrderedMap makes the decoder read a mapping into a MapSlice, an
// ordered map, when the target does not specify a type.
func UseOrderedMap() DecodeOption {
	return func(d *Decoder) error {
		d.useOrderedMap = true
		return nil
	}
}

// UseJSONUnmarshaler makes the decoder call the `UnmarshalJSON([]byte)
// error` method of a type that implements neither `BytesUnmarshaler` nor
// `InterfaceUnmarshaler`. The decoder converts the YAML to JSON before the
// call.
func UseJSONUnmarshaler() DecodeOption {
	return func(d *Decoder) error {
		d.useJSONUnmarshaler = true
		return nil
	}
}

// CustomUnmarshaler overrides any decoding process for the type specified
// in generics.
//
// NOTE: When a program gives one type to both RegisterCustomUnmarshaler
// and the CustomUnmarshaler option, the option takes precedence.
func CustomUnmarshaler[T any](unmarshaler func(*T, []byte) error) DecodeOption {
	return func(d *Decoder) error {
		var typ *T
		d.customUnmarshalerMap[reflect.TypeOf(typ)] = func(ctx context.Context, v interface{}, b []byte) error {
			return unmarshaler(v.(*T), b)
		}
		return nil
	}
}

// CustomUnmarshalerContext overrides any decoding process for the type
// specified in generics. Similar to CustomUnmarshaler, but allows passing
// a context to the unmarshaler function.
func CustomUnmarshalerContext[T any](unmarshaler func(context.Context, *T, []byte) error) DecodeOption {
	return func(d *Decoder) error {
		var typ *T
		d.customUnmarshalerMap[reflect.TypeOf(typ)] = func(ctx context.Context, v interface{}, b []byte) error {
			return unmarshaler(ctx, v.(*T), b)
		}
		return nil
	}
}

// CallbackUnmarshaler has the decoder decode each value of type T with
// unmarshaler, ahead of a function from [CustomUnmarshaler] for T and of
// any unmarshaler method of T. The function gets the callback that the
// decoder hands an [InterfaceUnmarshalerContext]. The callback decodes the
// node of the value into the pointer that it gets, so the function reads
// the value as such a method does. The callback shares the state of the
// decoder. So the function must not call it from several goroutines or
// after it returns.
func CallbackUnmarshaler[T any](unmarshaler func(context.Context, *T, func(interface{}) error) error) DecodeOption {
	return func(d *Decoder) error {
		if d.callbackUnmarshalers == nil {
			d.callbackUnmarshalers = map[reflect.Type]func(context.Context, interface{}, func(interface{}) error) error{}
		}
		d.callbackUnmarshalers[reflect.TypeFor[*T]()] = func(ctx context.Context, v interface{}, decode func(interface{}) error) error {
			return unmarshaler(ctx, v.(*T), decode)
		}
		return nil
	}
}

// CallbackError has the callback of each unmarshaler return the result of
// wrap in place of an error of the decoder. The function wrap must return
// an error, and the result should unwrap to the error that wrap gets. An
// unmarshaler that returns the result unchanged returns the error of the
// decoder, so the decode returns that error without the result of wrap. An
// unmarshaler that wraps the result wraps the error of that call.
//
// An error that the unmarshaler returns can have a CopyOf(error) bool
// method. It reports whether the error is a copy of the result of wrap that
// it gets, and the decode then reads the copy as that result.
func CallbackError(wrap func(err error) error) DecodeOption {
	return func(d *Decoder) error {
		d.callbackError = wrap
		return nil
	}
}

// CommentToMap apply the position and content of comments in a YAML
// document to a CommentMap.
func CommentToMap(cm CommentMap) DecodeOption {
	return func(d *Decoder) error {
		if cm == nil {
			return ErrInvalidCommentMapValue
		}
		d.toCommentMap = cm
		return nil
	}
}

// AliasBudget bounds what one decoder reads through aliases. The argument
// nodes counts the nodes that the decoder can decode again below an alias.
// A decode past it fails with [ErrAliasBudget]. An alias that takes the
// value the decoder holds for its anchor costs nothing.
//
// The arguments textBytes and depth bound the text that the decoder hands
// to unmarshalers, as the formatter writes it. The argument textBytes
// counts the bytes that the formatter can write for aliases. Those bytes
// are the text of each alias inside that text, with its indent. They also
// include the whole text of a value that the decoder reads through an
// alias or that a merge of an alias brings in. Each byte counts once, also
// inside the text of an outer alias. The argument depth counts the levels
// of mappings and sequences that the text of an alias can nest, from the
// root of the text that an unmarshaler reads. A decode past either bound
// fails with an [*AliasBudgetError] at the outermost alias whose text
// passed the bound. That error comes back alone, also under
// [CollectErrors]. A map key that the decoder reads through an alias
// counts against the budget as an alias value does.
func AliasBudget(nodes, textBytes, depth int) DecodeOption {
	return func(d *Decoder) error {
		d.bounded, d.aliasNodesLeft = true, nodes
		d.aliasText = format.Budget{Bytes: textBytes, Depth: depth}
		return nil
	}
}

// ResolveAlias has the decoder ask resolve for the node that each alias
// reads, in place of the last anchor of the alias's name that the decoder
// read. The function returns the value of the anchor that the alias reads,
// or false for an alias without one. Where a tag comes before the anchor,
// as in "!!str &k 5", the function returns the tag right above the anchor
// in place of the value, because the alias reads the tag too. An alias
// that resolve binds to a null node that holds the token of the alias
// reads as null, in a target and in the text that the decoder hands an
// unmarshaler.
//
// The decoder then holds each anchor by the node that its aliases read and
// not by its name. So two anchors of one name stay apart. The decoder also
// reads an anchor outside the node that it decodes without an earlier pass
// over that anchor. It keeps the value of an anchor that an alias reads
// into an any value, as it keeps the value of an anchor that it reads.
// Each later alias of the anchor takes that value, but an any value takes
// only a value that another any value read. A place of another type, such
// as map[string]any, does not take a value that an any value read, because
// an any value names some map keys differently. An alias in a place whose
// type decodes itself takes only a value that the unmarshaler of that type
// gave. A place that does not take a value reads the anchor again. The
// decoder does not keep the value of a read in which an alias inside its
// open anchor read as null, because that null depends on where the read
// starts. An inline field with the alias option reads the anchor of its
// merge key in the same way.
func ResolveAlias(resolve func(alias *ast.AliasNode) (ast.Node, bool)) DecodeOption {
	return func(d *Decoder) error {
		d.resolveAlias = resolve
		return nil
	}
}

// ResolveMergeAlias has the decoder ask resolve for the node of each alias
// that it enters under a `<<` merge key. Such an alias is the value of the
// key, an element of a sequence under the key, or an alias that the anchor
// of such an alias holds. The function returns the node that the alias
// reads, as one from [ResolveAlias] does. Where a tag comes before the
// anchor, as in "!!str &k 5", that node is the tag right above the anchor.
// Otherwise it is the value of the anchor. For an alias that resolve does
// not bind, the decoder asks the resolver from ResolveAlias. The option
// takes effect only beside ResolveAlias.
//
// So a resolver from ResolveAlias can bind an alias inside its own anchor
// to a null, and resolve can bind it to the anchor. A merge that reads
// such an alias inside the anchor then fails with a [MergeLoopError], and
// every read outside a merge still reads the null.
func ResolveMergeAlias(resolve func(alias *ast.AliasNode) (ast.Node, bool)) DecodeOption {
	return func(d *Decoder) error {
		d.resolveMergeAlias = resolve
		return nil
	}
}

// CollectErrors has a decode go on past the error of a field, an element,
// or an entry. The decode returns every error it finds as an [Errors] in
// the order of the document, with each unknown field under
// [DisallowUnknownField] among them. A decode that finds one error returns
// that error alone. Each error comes in a [PathError] with the path on
// which the decoder read its value. The path names a key with an anchor or
// a tag by its text, and a block scalar key by its content. It names an
// alias key by the text of the node of its anchor. A key that is a
// collection does not have a name, and [Step.Unnamed] marks its step. A map
// still stops at the error of a key or of a `<<` merge key, as go-yaml
// does. Without CollectErrors, a decode returns the first error it finds.
func CollectErrors() DecodeOption {
	return func(d *Decoder) error {
		d.collectErrors = true
		return nil
	}
}

// ReportUnknownField has a decode find the unknown fields of each struct,
// as [DisallowUnknownField] does, and hand the error of each one to fn.
// The decode does not return those errors, so an unknown field does not
// fail it, and an unmarshaler whose callback reads a mapping with such a
// field does not see the error. Each struct hands its fields in the order
// of the document. Under [CollectErrors], each error comes in a
// [PathError] with the path on which the decoder read the key.
//
// The decode hands fn the same fields that [DisallowUnknownField] fails
// for. An alias that takes the value that the decoder read for its anchor
// hands on the fields of that read again, at its own path. A call of the
// callback of an unmarshaler that fails holds its fields. The decode hands
// them on only when the unmarshaler returns the error of that call as it
// is, or the error inside its [PathError], because an unmarshaler that
// drops the error can read the value another way.
func ReportUnknownField(fn func(err error)) DecodeOption {
	return func(d *Decoder) error {
		d.disallowUnknownField = true
		d.unknownField = fn
		return nil
	}
}

// StartValue has the decoder start each value that it creates from the
// value that start returns for its type. The decoder creates each element
// of a slice or an array, and each key and value of a map. It also creates
// the target of each pointer that it fills, such as an inline field behind
// a nil pointer. The decoder passes start the node that it reads into the
// value. For an inline field, that node is the mapping of the struct that
// holds the field. A value that decodes itself sees that start. An invalid
// value from start, or one of another type, means the zero value. A struct
// field still starts from the value that the field holds, and a pointer
// that holds a value decodes from that value. A null sets a pointer to nil
// and leaves any other value at its start. A field of an inline struct
// that the struct that holds it names too keeps the value that it started
// from, where go-yaml sets it to zero. An inline struct that decodes itself
// keeps what its unmarshaler stores in such a field instead. A field that
// is itself inline does not read a key of its own name, so it takes its
// value from the mapping. An inline struct with the alias option reads
// the anchor that a merge key names, so the anchor can set such a field.
//
// The decoder gives an alias the value that it decoded for the anchor when
// the place of the alias starts from the value that the place of the
// anchor started from. A place that starts from another value decodes the
// anchor again from its own start. Two places of one type that do not hold
// a value of their own, such as two elements, count as places with one
// start. The decoder does not call start to compare them. Places of two
// types start from one value only when both start from zero.
//
// Without [ResolveAlias], an interface value takes the value of the anchor
// as go-yaml gives it, and an anchor that the decoder read into an any
// value started from nil. With it, an any value takes only the value that
// another any value read from the anchor, and a place of another type does
// not take that value.
//
// Equal starts are not enough when a type decodes itself. A place of such
// a type takes only a value that the unmarshaler of that type gave. A
// place of another type, other than an interface type, does not take a
// value that an unmarshaler gave. A place that does not take the value
// decodes the anchor again.
//
// The decoder compares the start of the place of the alias with a copy of
// the start of the place of the anchor, made before it decodes the anchor.
// The copy shares funcs, channels, and the unexported fields of structs
// with the start. An unmarshaler that writes into an unexported map or
// pointer target of its start thus can make an alias after it decode the
// anchor again. Two funcs count as equal when they have one code pointer,
// and two NaN floats count as equal.
func StartValue(start func(reflect.Type, ast.Node) reflect.Value) DecodeOption {
	return func(d *Decoder) error {
		d.startValue = start
		return nil
	}
}

// anyTagHandle makes the decoder read a tag with a named handle, such as
// "!e!" in "!e!int", that no %TAG directive of its document declares. The
// decoder reads the text that it writes from a node for an unmarshaler
// with it, because the text can lack the directives of the document of the
// node.
func anyTagHandle() DecodeOption {
	return func(d *Decoder) error {
		d.anyTagHandle = true
		return nil
	}
}

// Directives gives the decoder the %TAG lines of the document of the node
// that it decodes with [Decoder.DecodeFromNode], each line ending in a
// line break. The text that the decoder hands an unmarshaler then starts
// with those lines and a "---" line, so each tag in the text reads as the
// document reads it. The text leaves out a "%TAG !!" line with the prefix
// "tag:yaml.org,2002:", because go-yaml reads the token after every tag as
// a string under any "%TAG !!" line. Empty text, or text of only such a
// line, leaves the text of each value as the decoder writes it.
// [Decoder.Decode] reads the %TAG lines of each document of its stream and
// uses them in place of the lines of Directives.
func Directives(text string) DecodeOption {
	return func(d *Decoder) error {
		var lines strings.Builder
		for line := range strings.Lines(text) {
			fields := strings.Fields(line)
			if len(fields) == 3 && fields[0] == "%TAG" && coreSecondaryDirective(fields[1], fields[2]) {
				continue
			}
			lines.WriteString(line)
		}
		d.nodeDirectives = lines.String()
		return nil
	}
}

// coreSecondaryDirective reports whether a %TAG directive gives handle the
// prefix prefix, when handle is "!!" and prefix is "tag:yaml.org,2002:",
// the default prefix of that handle. The parser reads such a directive as
// no directive, so a tag such as "!!int" reads as it does without the
// directive. Go-yaml reads the token after every tag as a string under any
// "%TAG !!" line, so it reads "a: !!int 1" under such a line as {a: "1"}.
// The text that the decoder hands an unmarshaler therefore leaves the line
// out.
func coreSecondaryDirective(handle, prefix string) bool {
	return handle == "!!" && prefix == "tag:yaml.org,2002:"
}

// TagText has the decoder ask text for the text of each tag token that it
// writes in the text that it hands an unmarshaler. The function returns
// the text that the decoder writes in place of the text of the token, or
// false to keep the text of the token. An alias can read a node of another
// document, such as a reference document, whose %TAG directives the text
// does not hold. So the function can return a form of each tag of such a
// node that names its tag under the directives of the text, such as
// "!<tag:x,2000:x>" for "!e!x" when a directive of that document gives
// "!e!" the prefix "tag:x,2000:".
func TagText(text func(tag *token.Token) (string, bool)) DecodeOption {
	return func(d *Decoder) error {
		d.tagText = text
		return nil
	}
}
