// The decode options below are copies of go-yaml's option.go. Go-yaml's
// options set unexported fields of go-yaml's Decoder, so they cannot set
// the fields of the copy.

package yamldecode

import (
	"context"
	"io"
	"reflect"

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
// value that the decoder holds for its anchor does not count against it.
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
// passed the bound. The decode returns that error alone, also under
// [CollectErrors]. A map key that the decoder reads through an alias counts
// against the budget as an alias value does.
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
// not by its name. So an anchor does not take the place of an earlier
// anchor of its name. The decoder also reads an anchor outside the node
// that it decodes without an earlier pass over that anchor.
//
// An any value at an alias of a mapping gets a map, also when another place
// read the anchor into a struct. Without the option, the any value gets that
// struct, as in go-yaml.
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
// reads, as one from [ResolveAlias] does. For an alias that resolve does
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

// CollectErrors has a decode continue past the error of a field, an
// element, or an entry. The decode returns every error that it finds as an
// [Errors] in the order of the document, with each unknown field under
// [DisallowUnknownField] among them. A decode that finds one error returns
// that error alone. A map still stops at the error of a key or of a `<<`
// merge key, as go-yaml does. Without CollectErrors, a decode returns the
// first error that it finds.
//
// Each error comes in a [PathError] with the path on which the decoder read
// its value. The path names a key with an anchor or a tag by its text, and
// a block scalar key by its content. It names an alias key by the text of
// the node of its anchor. A key that is a collection does not have a name,
// and [Step.Unnamed] marks its step.
func CollectErrors() DecodeOption {
	return func(d *Decoder) error {
		d.collectErrors = true
		return nil
	}
}

// ReportUnknownField has a decode find the unknown fields of each struct,
// as [DisallowUnknownField] does, and hand the error of each one to fn. The
// decode does not return those errors, so an unknown field does not fail
// it. An unmarshaler whose callback reads a mapping with such a field does
// not see the error. The decode hands fn the fields of each struct in the
// order of the document. Under [CollectErrors], each error comes in a
// [PathError] with the path on which the decoder read the key.
//
// The decode hands fn the same fields that [DisallowUnknownField] fails
// for. It hands fn the fields below an anchor again for each alias that
// reads them. When a call of the callback of an unmarshaler fails, the
// decode holds the fields of that call. It hands them to fn only when the
// unmarshaler returns the error of the call unchanged, or the error inside
// the [PathError] of the call.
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
// value from start, or one of another type, means the zero value.
//
// A struct field still starts from the value that the field holds, and a
// pointer that holds a value decodes from that value. A null sets a pointer
// to nil and leaves any other value at its start. When a struct and its
// inline struct name one key, the field of the inline struct keeps its
// start, where go-yaml sets it to zero. An inline struct that decodes
// itself, or that has the alias option, can still change such a field.
//
// An alias can share the value that the decoder decoded for its anchor,
// with its maps, slices, and pointer targets. A place that is not an
// interface value shares it only when it starts from a value equal to the
// start of the place of the anchor. Otherwise it decodes the anchor again
// from its own start.
func StartValue(start func(reflect.Type, ast.Node) reflect.Value) DecodeOption {
	return func(d *Decoder) error {
		d.startValue = start
		return nil
	}
}

// anyTagHandle makes the decoder read a tag with a named handle, such as
// "!e!" in "!e!int", that no %TAG directive of its document declares. The
// decoder reads the text that it writes from a node for an unmarshaler
// with it. The text keeps such a tag when the decoder does not know the
// directives of the document of the node.
func anyTagHandle() DecodeOption {
	return func(d *Decoder) error {
		d.anyTagHandle = true
		return nil
	}
}

// TagText has the decoder ask text for the text of each tag token that it
// writes in the text that it hands an unmarshaler. The function returns
// the text that the decoder writes in place of the text of the token, or
// false to keep the text of the token. The text of the unmarshaler does
// not hold a %TAG directive. So the function returns the verbatim form of
// each tag whose handle a directive of its document declares, such as
// "!<tag:x,2000:y>" for "!e!y" when a directive gives "!e!" the prefix
// "tag:x,2000:". [Decoder.Decode] finds that form for the tags of its
// stream itself. A decode of a node with [Decoder.DecodeFromNode] needs
// the function, because the decoder does not read the directives of the
// document of the node.
func TagText(text func(tag *token.Token) (string, bool)) DecodeOption {
	return func(d *Decoder) error {
		d.tagText = text
		return nil
	}
}

// SharedOrigins has the decoder look up the tokens of the text that it
// hands an unmarshaler in the elements of the list that origins returns.
// The [format.ReadOrigins] function makes each element from the tokens of
// one parse. The decoder calls origins at the first text that it writes, so
// a decode without such a text does not read the tokens. It never writes to
// an element, so any number of decoders can share the list at the same time.
//
// The decoder itself reads a parse that no element holds, and it keeps the
// result for its later texts. So without the option, each new decoder reads
// every token of the parse again, also for the text of one small node.
func SharedOrigins(origins func() []*format.Origins) DecodeOption {
	return func(d *Decoder) error {
		d.sharedOrigins = origins
		return nil
	}
}
