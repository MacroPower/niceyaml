package niceyaml

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"index/suffixarray"
	"io"
	"iter"
	"log/slog"
	"math"
	"runtime/debug"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"weak"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/escape"
	"go.jacobcolvin.com/niceyaml/internal/aliasing"
	"go.jacobcolvin.com/niceyaml/internal/aliaslimit"
	"go.jacobcolvin.com/niceyaml/internal/datapath"
	"go.jacobcolvin.com/niceyaml/internal/docparse"
	"go.jacobcolvin.com/niceyaml/internal/excerpt"
	"go.jacobcolvin.com/niceyaml/internal/fault"
	"go.jacobcolvin.com/niceyaml/internal/multierr"
	"go.jacobcolvin.com/niceyaml/internal/nilness"
	"go.jacobcolvin.com/niceyaml/internal/pathindex"
	"go.jacobcolvin.com/niceyaml/internal/quantity"
	"go.jacobcolvin.com/niceyaml/internal/rejection"
	"go.jacobcolvin.com/niceyaml/line"
	"go.jacobcolvin.com/niceyaml/paths"
	"go.jacobcolvin.com/niceyaml/position"
)

var (
	// ErrNoLocation indicates that a path resolves to a token that does
	// not carry a position. [Node.Ranges] returns it, and
	// [SourceError.Unresolved] reports it for an error bound at such a
	// path.
	ErrNoLocation = errors.New("no location provided")

	// ErrMultipleDocuments indicates a [Source] that holds more than one
	// YAML document where a caller expects one. The count covers the
	// documents [Source.Documents] returns. [Source.Document] returns it,
	// located at the second of them. The document is at fault for it, as
	// [IsInvalid] describes.
	ErrMultipleDocuments = errors.New("multiple documents in source")

	// ErrDecodeTarget indicates that the value given to [Node.DecodeInto],
	// [Node.DecodeIfPresent], [DefaultsInto], or [Source.DefaultsInto] is
	// nil, a nil pointer, or not a pointer. The call then cannot write
	// into it. Node.DecodeInto and Node.DecodeIfPresent return the error
	// bound to the source as a [SourceError] with no location.
	// DefaultsInto and Source.DefaultsInto do not read a document, so they
	// return the error unbound. It is a mistake of the caller, so the
	// error comes inside [Unchecked]. [IsInvalid] does not report it, even
	// from a check that returns it as it is.
	ErrDecodeTarget = errors.New("decode target is not a non-nil pointer")

	// ErrSelfValidateTarget indicates that the value given to
	// [Node.SelfValidate], [Source.SelfValidate], or [SelfValidateValue]
	// is nil or a nil pointer, so the call does not have a value to
	// validate. Node.SelfValidate and Source.SelfValidate return the error
	// bound to the source as a [SourceError] with no location.
	// SelfValidateValue binds it with [BindValue], outside any document.
	// It is a mistake of the caller, so the error comes inside
	// [Unchecked]. [IsInvalid] does not report it, even from a check that
	// returns it as it is.
	ErrSelfValidateTarget = errors.New("self-validation target is nil")

	// ErrNoWarnings indicates a decode under [UnknownFieldsWarn] whose
	// context does not carry a [Warnings] collector, so the decode has
	// nowhere to report its unknown fields. [Node.Decode],
	// [Node.DecodeInto], and the methods that call them return it before
	// the decode runs a function of [TypeDefaults], a [Validator], or the
	// decoder. [Node.DecodeIfPresent] returns it before it resolves its
	// path. Each returns the error bound to the source as a [SourceError]
	// with no location. It is a mistake of the caller, so the error comes
	// inside [Unchecked]. [IsInvalid] does not report it, even from a
	// check that returns it as it is.
	ErrNoWarnings = errors.New("no Warnings collector on the context")

	// ErrDecode indicates that the go-yaml decoder did not decode a node
	// into its target. [Node.Decode] and [Node.DecodeInto] return it, and
	// so does a [Validator] that decodes the node it checks, as a
	// [go.jacobcolvin.com/niceyaml/schema.Schema] does. These errors
	// match:
	//
	//   - A value the decoder rejects, such as one of the wrong kind, a
	//     number that overflows its type, an alias with no anchor, or a
	//     field the target lacks under [UnknownFieldsReject].
	//   - The error that a value's own UnmarshalYAML or UnmarshalText
	//     method returns, unless it holds an [Error] from [Unchecked]
	//     around an error that does not match. The chain still holds
	//     that error.
	//   - The error for a target type whose definition the decoder
	//     refuses, such as a struct with two fields of one name.
	//
	// The error of a context that ended does not match, even when an
	// unmarshaler wraps it. Neither does a [PanicError],
	// [ErrDecodeTarget], [ErrNoWarnings], or [ErrExcessiveAliasing]. An
	// error from [Unchecked] that an unmarshaler or a [CustomUnmarshaler]
	// function returns matches only when the error inside it matches, such
	// as a rejection of the decoder. The error for a target of type
	// [Node], [Source], [go.jacobcolvin.com/niceyaml/edit.Doc], or
	// [go.jacobcolvin.com/niceyaml/edit.Node] comes inside Unchecked and
	// does not match. An error that a [Validator], a [SelfValidator], a
	// [SelfValidatorContext], or a function from [WithValueCheck] reports
	// about the value it checks does not match.
	//
	// Text the parser rejects matches [ErrSyntax] instead.
	// [ErrUnknownField], [ErrWrongKind], and [ErrOverflow] label some of
	// the rejections, and a problem with a label matches ErrDecode too.
	// The document is at fault for each problem that matches, as
	// [IsInvalid] describes. The Decoding section of the package
	// documentation describes where each error binds.
	//
	// [errors.Is] reports whether any problem of an error matches
	// ErrDecode, so an error that matches can hold a problem of another
	// kind beside it. A detail from [WithDetails] is not a problem, so an
	// error that names a decode error only among its details does not
	// match.
	ErrDecode = errors.New("value does not decode")

	// ErrUnknownField indicates a mapping key that does not match any
	// field of the target struct. A decode reports such a key under
	// [WithUnknownFields], as an error with [UnknownFieldsReject] or as a
	// warning with [UnknownFieldsWarn]. The problem reads `unknown field
	// "replicsa"` and carries the path of the key.
	//
	// ErrUnknownField, [ErrWrongKind], and [ErrOverflow] each label some
	// of the problems that match [ErrDecode], and a problem with a label
	// matches ErrDecode too. A label follows the message the decode
	// writes, not the go-yaml error behind it. A problem that keeps the
	// text of go-yaml or of an unmarshaler does not match any label. An
	// alias with no anchor and text that does not parse as a
	// [time.Duration] are such problems. A [CustomUnmarshaler] function
	// that returns or wraps the rejection of its decode function keeps the
	// label of that rejection. So does an UnmarshalYAML method that returns
	// or wraps the rejection of its callback, such as with [fmt.Errorf] or
	// [Invalid].
	//
	// [errors.Is] reports whether any problem of an error matches a label.
	// A caller that sorts the problems of a decode thus tests the Err of
	// each node [Problems] yields, with ErrDecode last:
	//
	//	for problem := range niceyaml.Problems(err) {
	//		switch {
	//		case errors.Is(problem.Err, niceyaml.ErrUnknownField):
	//			code = "unknown_field"
	//		case errors.Is(problem.Err, niceyaml.ErrWrongKind):
	//			code = "wrong_kind"
	//		case errors.Is(problem.Err, niceyaml.ErrOverflow):
	//			code = "out_of_range"
	//		case errors.Is(problem.Err, niceyaml.ErrDecode):
	//			code = "invalid"
	//		}
	//	}
	ErrUnknownField = errors.New("unknown field")

	// ErrUnknownFieldsMode indicates a value or a text that does not name
	// an [UnknownFieldsMode]. [UnknownFieldsMode.MarshalText] and
	// [UnknownFieldsMode.UnmarshalText] return it. The caller of such a
	// call passed the value or the text, so [IsInvalid] does not report
	// its error. A decode of a document whose text does not name a mode
	// wraps the error beside [ErrDecode], and IsInvalid reports that
	// error.
	ErrUnknownFieldsMode = errors.New("not an unknown fields mode")

	// ErrWrongKind indicates a value of a kind its target does not take,
	// such as a string for an integer or a sequence for a mapping. The
	// problem reads "expected integer, got string", with the kinds the
	// Decoding section of the package documentation lists. A value the
	// decoder rejects for its Go type alone matches too, and reads
	// "expected integer, got integer of another type".
	//
	// ErrWrongKind is a label on a problem that matches [ErrDecode], as
	// [ErrUnknownField] describes. A number outside the range of its
	// integer type matches [ErrOverflow] instead.
	ErrWrongKind = errors.New("value of the wrong kind")

	// ErrOverflow indicates a number outside the range of the integer type
	// that reads it, such as 300 for an int8. The problem reads "expected
	// integer from -128 to 127, got 300". An infinity for an integer
	// matches too. A float field does not report an overflow, so `1e400`
	// there reads "expected float, got string" and matches [ErrWrongKind].
	//
	// ErrOverflow is a label on a problem that matches [ErrDecode], as
	// [ErrUnknownField] describes. [ErrOutOfRange] is about a location
	// outside the source, not about a number.
	ErrOverflow = errors.New("number outside the range of its type")

	// ErrExcessiveAliasing indicates a node whose document holds so many
	// nested aliases that decoding the node reads far more than the
	// document holds. The go-yaml decoder can take minutes on such a
	// document of a few hundred bytes.
	//
	// [Node.Decode] and [Node.DecodeInto] refuse to decode a node that
	// holds an alias when the aliases of its document exceed the limit
	// that gopkg.in/yaml.v3 applies. A [Validator] that decodes the node
	// it checks returns the same error, as a
	// [go.jacobcolvin.com/niceyaml/schema.Schema] does. [WithAliasLimit]
	// on the [Source] disables the limit for each of them. Each returns
	// the error bound as a [SourceError] at the alias of the document that
	// repeats the most nodes, as in "app.yaml:14:30: aliases expand the
	// document past the alias limit". The count covers the whole document,
	// so that alias can lie outside the node that the call decodes. The
	// document is at fault for the error, as [IsInvalid] describes, and it
	// does not match [ErrDecode].
	//
	// For a value that reads text, a decode writes the text of the aliases
	// of the document. Such a decode also fails when that text passes the
	// document byte limit of the Source. So does [NewSourceFromLayers].
	// They fail as well when that text nests past the depth limit. Either
	// error matches [ErrLimit] too, and it binds at the outermost alias
	// whose text passed the bound, as ErrLimit describes. WithAliasLimit
	// disables those bounds along with the limit. The alias limit does not
	// have a size, so the error of that limit alone does not match
	// ErrLimit, as ErrLimit describes.
	//
	// [Node.Nodes] returns ErrExcessiveAliasing too, bound to its receiver
	// with no location, when aliases lead a selector of the path to far
	// more nodes than the document holds. The document is at fault for
	// that error too, and WithAliasLimit disables that limit as well. The
	// paths and schema packages export the same error value.
	ErrExcessiveAliasing = aliaslimit.ErrExcessiveAliasing

	// ErrSyntax indicates text the go-yaml parser rejects, such as a flow
	// sequence with no closing bracket, a tab that indents a key, or a key
	// a mapping holds twice without [WithAllowDuplicateKeys]. Every error
	// the parser returns matches it. [Source.File] and [Source.Document]
	// return it, and [Node.Err] returns it for each document that the
	// parser rejected among the documents [Source.Documents] returns. When
	// a reference document from [WithReferences] does not parse, every
	// decode of a [Source] that reads it returns the error of that
	// document.
	//
	// ErrSyntax also indicates a token that go-yaml reads but YAML refuses:
	//
	//   - A "-" right after a tag on its line, as in "a: !t - 1".
	//   - A "-" that starts an entry inside a flow collection, as in
	//     "[- 1]".
	//   - A "-" in a flow collection right before a flow indicator, as in
	//     "[-]".
	//   - A plain scalar in a flow collection that holds a flow indicator,
	//     as in "[a}]".
	//   - A "?" in a flow collection right before a ",", a "]", or a "}",
	//     as in "[?]" and "{x: ?}".
	//   - The name of an anchor or an alias that holds a flow indicator, as
	//     in "[&x} 1]" and "a: &x, 1".
	//   - A "&" or a "*" without a name, as in "a: & 1" and "[*]".
	//   - A "%" that opens a plain scalar, as in "a:\n  b: %x" and
	//     "a:\n  - [%x]".
	//   - A block scalar in a flow collection, as in "[x, |\n  a\n]".
	//   - A line of a flow collection that does not pass the indent of the
	//     block node that holds the collection, as in "key: [a\n]".
	//   - A quoted scalar with a line that does not pass the indent of the
	//     block node that holds the scalar, as in "key: 'a\nb'".
	//   - A block scalar header that does not pass the indent of the block
	//     node that holds the scalar, as in "key:\n|\n x".
	//   - A "#" that no white space precedes outside a plain scalar, as in
	//     "[a,#c]" and "key: \"v\"#c".
	//   - A verbatim tag that does not match the production "!<"
	//     ns-uri-char+ ">" of YAML, as in "a: !<a b" and "a: !<a>x b".
	//   - A verbatim tag that names neither a local tag nor a URI, as in
	//     "- !<!> a" and "a: !<$:?> b".
	//   - A tag shorthand that does not match the production
	//     c-ns-shorthand-tag of YAML, as in "a: !café 1" and "a: !e!a!b 1".
	//
	// The tokenizer reports each such token as an invalid token, so the
	// parse of a Source fails the document with a syntax error at the first
	// of them. The error binds there also when the parser refuses an
	// earlier token of the document. That error matches ErrSyntax, as the
	// errors of the parser do.
	//
	// The parser refuses a key on the line below a single pair of a flow
	// sequence without a "," before it, as in "[a: b\n c: d]". YAML holds
	// one key in such a pair.
	//
	// ErrSyntax also indicates a character that YAML does not allow.
	// Outside a quoted scalar, YAML refuses each character outside its
	// printable set, such as U+0001 in "k: x\x01y" or U+007F in a comment.
	// Inside a single-quoted or a double-quoted scalar, it refuses only a
	// C0 control character other than the tab, LF, and CR. Go-yaml's
	// parser reads such a character. So the parse of a Source fails the
	// document with a syntax error that names the character, as in "found
	// character U+0001 that YAML does not allow". That error binds at the
	// character, not at its token. The text is UTF-8, so the error does
	// not match [ErrEncoding].
	//
	// A document past the depth limit of [WithDepthLimit] or the byte
	// limit of [WithDocumentByteLimit] does not parse either. Neither does
	// the one document of a text past the byte limit of [WithByteLimit].
	// The errors of each match [ErrLimit] instead. The one document of a
	// text that is not UTF-8 does not parse either, and its error matches
	// [ErrEncoding] instead.
	//
	// Each of these calls returns the error bound as a [SourceError] at
	// the offending token, or at the offending character. A file with
	// several such documents returns one SourceError bound to the Source
	// instead. That error heads the error of each document and matches
	// through each of them, and [Bindings] yields each one. For an error
	// of the go-yaml parser, [errors.As] still finds the go-yaml error,
	// although the chain does not unwrap to it. The error of a character
	// that YAML does not allow does not hold a go-yaml error. The document
	// is at fault for each problem the parse reports with ErrSyntax, as
	// [IsInvalid] describes.
	//
	// A panic in the parser does not match. The same calls return the
	// panic as a [PanicError], bound at the first token with a position
	// among the tokens the parser was reading. When a document holds a "-"
	// right after an anchor or a tag on its line, the calls return the
	// syntax error of that "-" in place of the panic. They do the same for
	// a "-" that starts an entry inside a flow collection or a line of
	// such a collection. That error matches ErrSyntax.
	//
	// [errors.Is] reports whether any problem of an error matches
	// ErrSyntax, so an error that matches can hold a problem of another
	// kind beside it. A detail from [WithDetails] is not a problem, so an
	// error that names a syntax error only among its details does not
	// match.
	ErrSyntax = errors.New("invalid YAML syntax")

	// ErrOutOfRange indicates that the location of an error lies outside
	// the source. The location starts on a line past the last or before
	// the first, or at a column before the first. A position or a range
	// that came from other text can start on such a line.
	// [SourceError.Unresolved] reports it. A number outside the range of
	// its integer type matches [ErrOverflow] instead.
	ErrOutOfRange = errors.New("location outside source")

	// ErrPathNeedsDocument indicates that [Source.Bind] bound an error
	// that carries a path in a source that does not hold exactly one
	// parsed document to resolve the path in. It wraps the reason
	// [Source.Document] gives: [ErrMultipleDocuments], or the error the
	// file fails to parse with. [SourceError.Unresolved] reports it. Bind
	// such an error through [Node.Bind] with the document the check ran
	// against. Node.Bind reports it too for a path bound through a
	// document that did not parse, where it wraps the error that
	// [Node.Err] returns.
	ErrPathNeedsDocument = errors.New("path needs a document to resolve in")

	// ErrScopedNode indicates a [*Node] below the root of its document,
	// passed to a function that takes only the root. Such a function reads
	// the whole document, as [go.jacobcolvin.com/niceyaml/edit.New] and
	// [go.jacobcolvin.com/niceyaml/schema.Registry] do. A Node is the root
	// exactly when it is the Node that [Node.Document] returns, which is
	// also the one Node whose [Node.Path] is [paths.Doc]. The program is
	// at fault for the error, so [IsInvalid] does not report it.
	ErrScopedNode = errors.New("node is not the root of its document")

	// ErrAmbiguousPath indicates a path that names the entries of more
	// than one key of a decoded map. Keys of different types that the
	// document spells with one text share one path, such as 1 and "1" in a
	// map[any]T. Several NaN keys share one path too. Such a path resolves
	// to the document entry of one of them at most. A decode binds the
	// errors a [SelfValidator] or a [SelfValidatorContext] reports under
	// such a path without a position. Those errors thus do not point at
	// the line of another entry. [SourceError.Unresolved] reports it.
	//
	// An error below a slice, an array, or a map that decodes itself binds
	// at that value instead, as the Validation section of the package
	// documentation describes.
	ErrAmbiguousPath = errors.New("path names the entries of several keys")

	// ErrLimit indicates a text past a limit of its [Source]. A file or a
	// reader that holds more bytes than [WithByteLimit] allows fails as a
	// file that does not read. A text that the program holds, as
	// [NewSourceFromString] takes one, fails past that limit as one
	// document that does not parse. A document that holds more bytes than
	// [WithDocumentByteLimit] allows, or that nests more levels than
	// [WithDepthLimit] allows, fails as a document that does not parse
	// too, as [Node.Err] reports. The error of each such document matches
	// ErrLimit and not [ErrSyntax]. The document is at fault for each, as
	// [IsInvalid] describes.
	//
	// The same limits bound the text that the aliases of a document expand
	// to, where a decode writes the text of a value that reads text and
	// where [NewSourceFromLayers] writes a layer. Such a decode or merge
	// fails when the text that it writes for aliases passes the document
	// byte limit. It also fails when that text nests more levels than the
	// depth limit allows. Either error also matches [ErrExcessiveAliasing]
	// and binds at the outermost alias whose text passed the bound, as in
	// "aliases repeat more than 256 KiB of text". The Limits section of
	// the package documentation describes the bounds.
	//
	// A decode into a type that reads text also fails when the document
	// passes its byte limit with each tag prefix written out, and
	// NewSourceFromLayers fails when a layer does. That error does not
	// match ErrExcessiveAliasing. It binds at the first tag that takes the
	// document past the limit.
	//
	// Errors that match ErrLimit name a limit that the caller sets as a
	// size, and a larger limit lets the same text pass. Each holds a
	// [*LimitError], whose Kind names the setting and whose Max holds its
	// value. The alias limit of [WithAliasLimit] does not have a size, so
	// an error of that limit alone matches [ErrExcessiveAliasing] and not
	// ErrLimit. Programs that refuse both kinds, such as servers that
	// answer 413, test for both sentinels.
	//
	// The error of a schema past its load limit, as
	// [go.jacobcolvin.com/niceyaml/schema.WithLoadLimit] describes,
	// matches ErrLimit too. So does the error of a schema catalog past its
	// limit. The schema or the catalog is at fault for that error, not the
	// document, so IsInvalid reports false for it.
	ErrLimit = fault.ErrLimit

	// ErrEncoding indicates a text that is not UTF-8, such as a file with
	// a Latin-1 byte or a file in UTF-16. A [Source] keeps such a text
	// with its tokens and its lines. It thus renders, diffs, and searches
	// the text as it does any other. The parser does not read the text, so
	// the whole text is one document that fails with the error, as a
	// document that does not parse does. [Source.File], [Source.Document],
	// [Node.Err], and every decode and validation of the Source thus
	// return it.
	//
	// The error matches ErrEncoding and not [ErrSyntax]. The document is
	// at fault for it, as [IsInvalid] describes. A text past the byte
	// limit of [WithByteLimit] fails with an error that matches [ErrLimit]
	// instead. A UTF-8 text with a character that YAML does not allow,
	// such as U+0001, fails only the document that holds it, with an error
	// that matches ErrSyntax.
	//
	// A UTF-8 byte order mark can start the text. A text whose byte order
	// mark or leading zero bytes show UTF-16 or UTF-32 fails with no
	// location, as in "app.yaml: file is UTF-16, not UTF-8". Any other
	// text fails at its first byte that UTF-8 does not allow, as in
	// "app.yaml:1:10: byte 0xe9 is not UTF-8". The detail of the error
	// says "save the file as UTF-8" for a Source with a file path, as
	// [Source.FilePath] reports. It says "encode the text as UTF-8" for
	// any other Source.
	//
	// A program that accepts such a text replaces those bytes itself
	// before it builds the Source. For example, [strings.ToValidUTF8] puts
	// one U+FFFD in place of each run of them:
	//
	//	src := niceyaml.NewSourceFromString(strings.ToValidUTF8(text, "\uFFFD"))
	ErrEncoding = errors.New("text is not UTF-8")

	// The details of an error that matches [ErrEncoding]: one for a Source
	// with a file path, and one for a Source without one.
	errSaveUTF8   = errors.New("save the file as UTF-8")
	errEncodeUTF8 = errors.New("encode the text as UTF-8")

	// The reason of a [SourceError] whose error does not carry a location.
	// A missing location is not a failure to resolve one, so
	// [SourceError.Unresolved] reports nil for it.
	errUnlocated = errors.New("no location")

	// The reason of a [SourceError] whose location resolved in a Source
	// with positions off, as [WithPositions] sets them. The location
	// resolved, so [SourceError.Unresolved] reports nil for it, and a
	// located Error above the binding gives way to it.
	errPositionsOff = errors.New("positions off")

	// The mark of a problem the document is at fault for, which an error
	// matches from its Is method. It lives in an internal package because
	// the schema package matches the same value.
	errInvalid = fault.ErrInvalid

	// The empty source [BindValue] binds to, so an error bound to it reads
	// as its path and its message. Every call shares it, because it never
	// changes.
	valueSource = sync.OnceValue(func() *Source {
		return NewSourceFromString("")
	})

	// The targets an error from [panicked] never matches, even when the
	// [*PanicError] it holds does.
	panicRefused = []error{ErrDecode, ErrUnknownField, ErrWrongKind, ErrOverflow, ErrSyntax, errInvalid}
)

// Error is an error that points at a location in a YAML document. The
// location is a path to the value the error is about, a position or a
// range of the characters at fault, or a path with either. An Error holds
// what a check knows but not a source, so a validator builds one from a
// path alone. Binding the Error through a [Node] resolves the location and
// produces a [*SourceError], which puts the position and the path in front
// of the message. [Error.Error] returns the message alone.
//
// An Error is one problem. [WithDetails] adds the errors that explain it,
// and [NewSummary] heads several problems with one message. The
// constructor says whether the document is at fault for the Error, as
// [IsInvalid] describes. The Errors section of the package documentation
// describes these roles, the locations, and the faults.
//
// [errors.Is] and [errors.As] search the error an Error wraps and each
// problem a summary heads, as [Error.Unwrap] returns them, and skip the
// details. An Error never changes after its creation, and [Error.With]
// returns a copy with more options applied.
//
// Create instances with [NewError], [Invalid], [Unchecked], [Locate], or
// [NewSummary].
type Error struct {
	err  error
	move *move
	// The Error that [replaceUnplaced] copied this one from, to put
	// another error below it. A copy of this Error, such as one from
	// [Error.With], keeps it. It is nil for every other Error.
	// [originals] reads it, so the copy counts as the warning that it
	// copies.
	copyOf *Error
	// The text that the wrappers of the headings above the Error wrote, in
	// the error that a [Warnings] or a hook of a call took the Error from.
	// The Error does not write that text. [ErrorTree.Context] reports it
	// for each problem of the Error. A problem thus has one context below
	// those headings and outside them. It is empty for every other Error.
	headings wrapperText
	errors   []error
	errorConfig
	fault declaration
	// The severity mark of the Error, which decides the severity of the
	// problem below it, as [severityOf] reads it.
	severity severity
	// The Error is a heading that counts the errors and the warnings it
	// heads, so [AsErrors] counts them again.
	tally bool
}

// declaration is what an [Error] declares about the fault of the document.
// The values rise in strength, so where two apply to one error, the larger
// one holds.
type declaration uint8

const (
	// Like an Error from [Rebase] or [Locate], the Error does not declare
	// anything.
	undeclared declaration = iota
	// The Error comes from [Unchecked], so its check could not run. A
	// fault that a check presumes does not reach the error the Error
	// wraps.
	unchecked
	// Niceyaml presumes the document at fault for an error that a check it
	// runs returns. A decode does so for each error of an unmarshaler, a
	// [SelfValidator], a [SelfValidatorContext], or a function from
	// [WithValueCheck]. [Node.Validate] does so for each error of a
	// [Validator].
	presumed
	// [NewError] or [Invalid] declared the fault.
	declared
)

// invalid reports whether the document is at fault under d.
func (d declaration) invalid() bool {
	return d >= presumed
}

// on returns the declaration d puts on err. A presumed fault does not
// reach an err that holds an Error from [Unchecked] on its cause chain,
// and any other d reaches it unchanged.
func (d declaration) on(err error) declaration {
	if d == presumed && holdsUnchecked(err) {
		return undeclared
	}

	return d
}

// under returns the declaration that the errors below x take when d comes
// from above x. A fault that x declares passes down when it is stronger
// than d. An x from [Unchecked] stops a presumed fault, and the errors
// below it take its declaration in its place. Each of them thus stops a
// presumed fault on its own, even apart from x.
func (d declaration) under(x *Error) declaration {
	switch {
	case x.fault == unchecked && d <= presumed:
		return unchecked
	case x.fault.invalid() && x.fault > d:
		return x.fault
	default:
		return d
	}
}

// move is how an [Error] from [Rebase] moves the paths below it.
type move struct {
	// The names of decoded data that base stands for, or nil when base is
	// a path of the document. The self-validation walk of a value outside
	// any document sets them, so a binding reads the base as [AtData]
	// reads its names.
	data *dataLocus
	// The position of the value that base names, as a [position.Position],
	// when base selects another entry of the document, or nil. A decode
	// sets it for a value whose key a later entry repeats. Each problem
	// below that does not carry a location binds at the position.
	loc any
	// Translates the names of decoded data below base into a path of the
	// document, or nil. The self-validation walk of a document sets it, so
	// it reads the names from the typed value that the check saw.
	typed *typedNames
	// The move that applies after this one, or nil. [move.then] chains two
	// moves where [move.chains] reports true for one of them, because their
	// fields do not join into one move.
	next *move
	// The path that the errors below write their `@` paths from. A path
	// with no selectors is a base like any other.
	base paths.Path
	// Where a path below binds when the document does not hold it. Its
	// paths read from the node that base reads from. The rebase of the
	// self-validation walk sets it below a value that decodes itself.
	fallback fallback
	// Like the move of a detail, the move shifts paths alone and does not
	// point an error at its base. A detail takes the base of the problem
	// it explains.
	movesOnly bool
	// The move repeats the moves of Rebase Errors below a heading on a
	// problem of that heading, as [childBase.inherit] repeats them. The
	// walk of the heading read the bases of those Rebase Errors already.
	// So [childBase.cross] skips the base of the move in the walk of the
	// problem.
	repeats bool
	// The move comes from a binding in a layer of a merged [Source]. Its
	// base is the path of the bound error as that layer holds it, so the
	// base replaces the `$` path below it. A Rebase leaves such a path as
	// it is.
	replaces bool
	// The move comes from a binding in a Source with positions off, as
	// [WithPositions] sets them. Its base is the path of the value that
	// the position or the range of the error points at. An error without a
	// path of its own reports the base as its path, because the binding
	// does not report the position. The move does not change a path below.
	names bool
	// The base names the entries of several keys of a decoded map, so it
	// does not resolve in any document. [SourceError.Unresolved] reports
	// ErrAmbiguousPath for every error below.
	ambiguous bool
	// The errors below read their `@` paths from a value that no path
	// selects, such as one inside a key that is a collection or one whose
	// key a later entry repeats. The base is the path of the nearest value
	// above it, or the path that the other entry takes. Each `@` path below
	// thus gives way to the base, and to loc when the move has one.
	nearest bool
	// The self-validation walk set base at or below a slice, an array, or
	// a map that decodes itself. Every error below binds at that value. So
	// each name of decoded data that an error reads from a value under
	// base keeps the selector that the error shows for it.
	seals bool
}

// NewError creates a new [*Error] with the given message. The Error is a
// problem the document is at fault for, so [IsInvalid] reports it. Use
// [Invalid] instead to declare the document at fault for an existing
// error.
//
// An Error can carry a location without a message, as a detail that marks
// a related location does. NewError builds such an Error from an empty
// message:
//
//	niceyaml.NewError("", niceyaml.AtPath(firstUse))
//
// Its binding names the position and the path alone, and an excerpt marks
// the location with a caret run alone.
func NewError(msg string, opts ...ErrorOption) *Error {
	e := wrapUndeclared(errors.New(msg), opts...)
	e.fault = declared

	return e
}

// Invalid creates a new [*Error] that wraps err and declares the document
// at fault for it, so [IsInvalid] reports it. The document is at fault for
// each problem the Error heads too, such as each branch of a join it
// wraps, bound or not. An err that matches [context.Canceled] or
// [context.DeadlineExceeded], or a join with such a branch, gets the
// options but not the declaration. Such an error is about the call, not
// the document. A detail of err does not decide the fault. Use [NewError]
// instead to create an error from a message, [Unchecked] to declare that a
// check could not run, and [Locate] to add a location without a
// declaration.
//
// Invalid returns nil for a nil err, and for a nil [*Error] or
// [*SourceError] pointer, whatever the options. It returns an error rather
// than an [*Error], so the nil compares equal to nil in every caller. A
// check thus returns the result as it is:
//
//	return niceyaml.Invalid(spec.Check())
//
// An err that is a join remains a list of problems. The options give
// their location to each problem of the join that no source bound and
// that does not carry a location of its own. A problem with a location of
// its own keeps it, so the first problem here binds at sizePath and the
// second at namePath:
//
//	return niceyaml.Invalid(errors.Join(
//		errors.New("too big"),
//		niceyaml.NewError("name is taken", niceyaml.AtPath(namePath)),
//	), niceyaml.AtPath(sizePath))
//
// The join does not have a line of its own, so the location shows only on
// the lines of the problems that take it. An err that is one located
// [*Error] keeps its location as well, as [Locate] describes. The Errors
// section of the package documentation describes a location on a heading.
// [Locate] describes the location that an err that is bound already keeps.
func Invalid(err error, opts ...ErrorOption) error {
	if isNothing(err) {
		return nil
	}

	e := wrapUndeclared(err, opts...)
	if !contextEnded(err) {
		e.fault = declared
	}

	return e
}

// Unchecked creates a new [*Error] that wraps err, gives it the location
// and the details of the options, and declares that the check could not
// run. A check whose I/O fails returns its error this way, at the value it
// read:
//
//	return niceyaml.Unchecked(fmt.Errorf("stat license: %w", err),
//		niceyaml.AtRange(licenseRange), niceyaml.WithDetails(why))
//
// The result binds and prints as one from [Invalid] with the same options
// does. Unchecked does not declare a fault, so [IsInvalid] reports the
// result only when it reports err. An err the document is at fault for
// through its own chain, such as an Error from [NewError] or a decode
// rejection, remains a fault inside Unchecked. An Unchecked inside
// Invalid is a fault too.
//
// Niceyaml presumes the document at fault for an error that a check it
// runs returns and that does not declare anything, as the Errors section
// of the package documentation describes. An Error from Unchecked on the
// cause chain of the error cancels that presumption. An I/O error that a
// [Validator], a Validate method, a ValidateContext method of a
// [SelfValidatorContext], a function from [WithValueCheck], or an
// unmarshaler wraps in Unchecked is thus not a fault. Such an error from
// an unmarshaler does not match [ErrDecode] either.
//
// An Unchecked around a join cancels the presumption for each branch it
// heads. A branch that declares a fault itself remains a fault. An
// Unchecked in one branch of a join cancels the presumption for that
// branch alone. So does an Unchecked in one branch of a wrapper that
// [fmt.Errorf] builds with several %w verbs and that heads several
// problems.
//
// The result of a check is an exception when any branch of it matches
// [context.Canceled] or [context.DeadlineExceeded], or holds a
// [PanicError]. Niceyaml then does not presume a fault for any of its
// branches, with Unchecked or without it. Only a branch that declares a
// fault, as one from [NewError] or Invalid does, remains a fault. The
// Cancellation section of the package documentation describes that rule.
//
// Unchecked returns nil for a nil err, and for a nil [*Error] or
// [*SourceError] pointer, whatever the options. It returns an error rather
// than an [*Error] for the reason Invalid gives. An err that is a join
// remains a list of problems, as Invalid describes. The options give their
// location to each problem of the join that no source bound and that does
// not carry a location of its own.
func Unchecked(err error, opts ...ErrorOption) error {
	if isNothing(err) {
		return nil
	}

	e := wrapUndeclared(err, opts...)
	e.fault = unchecked

	return e
}

// Locate creates a new [*Error] that wraps err and gives it the location
// and the details of the options. It does not declare anything, so err
// alone decides the fault. A check that calls a helper adds the location
// of the value to the error of the helper this way. The error keeps what
// the helper declared:
//
//	if err := checkName(cfg.Name); err != nil {
//		return niceyaml.Locate(err, niceyaml.AtPath(paths.Current().Child("name")))
//	}
//
// The location of the options reaches the error of the helper only when
// that error does not carry a location of its own. A located [*Error] on
// the cause chain of err lies nearer the problem. Its location wins whole,
// as the location of each problem of a join does. A [Rebase] on that chain
// lies nearer the problem too. A problem below it without a location takes
// its base, as it does in a join.
//
// A path of the options thus never joins a range of err. A caller that
// wants the path beside that range calls [Error.With] on the Error of the
// helper. With replaces the location of each located Error on the cause
// chain of that Error, down to the first heading. A binding below whose
// location resolved keeps its location. With keeps the range of the Error
// itself:
//
//	var e *niceyaml.Error
//	if errors.As(err, &e) {
//		return e.With(niceyaml.AtPath(paths.Current().Child("name")))
//	}
//
// With a location or details, the result binds and prints as one from
// [Invalid] or [Unchecked] with the same options does. A result with
// neither reads as err does in a wrapper with several %w verbs. A result
// around a plain error thus reads as a sentinel there.
//
// [IsInvalid] reports the result only when it reports err. Niceyaml
// presumes a fault for the result of a check exactly when it presumes one
// for err, as the Errors section of the package documentation describes. A
// plain I/O error that a [Validator], a Validate method, a ValidateContext
// method of a [SelfValidatorContext], or a function from [WithValueCheck]
// returns inside Locate is thus a fault. Such a check should wrap the
// error in Unchecked instead.
//
// Locate returns nil for a nil err, and for a nil [*Error] or
// [*SourceError] pointer, whatever the options. It returns an error rather
// than an [*Error] for the reason Invalid gives. An err that is a join
// remains a list of problems, as Invalid describes. The options give their
// location to each problem of the join that no source bound and that does
// not carry a location of its own. To move the `@` paths of an error under
// the path of a value, use [Rebase].
//
// An err that is bound already, such as an error of a [Node] method, keeps
// the location of its binding when that location resolved in the source
// that binds the result. The binding names the value at fault, and its
// excerpt marks that value. The location of the options thus does not
// show, and the details still do.
//
// The options give their location to any other binding outside a join,
// such as one whose location did not resolve or one of an included file.
// The line of that binding then follows the location in the message. It
// keeps the path of the binding, as in the message "$.license.owner: no
// owner" of a result located at $.license. [Invalid] and [Unchecked] treat
// a bound err the same way.
//
// The line of that binding leaves out the "warning:" label, because the
// row shows the severity of the result. A warning of an included file thus
// reads "main.yaml:1:10: warning: $.include: inc.yaml:2:9: $.y.deep:
// old deep". When the source of that binding binds the result, the line
// leaves out the name of that source too, because the location names that
// source already. The line leaves out the document of the binding when the
// result is bound to that same document. It leaves out the path of the
// binding when the row of the result shows that path and the line does not
// name a document.
//
// When a source binds a result with a location, each binding in err that
// [Detach] detached from that source counts as a binding of that source.
// Err holds such a binding when err leads to it through wrappers, joins,
// and errors that no source bound, as [Bindings] finds it. Such bindings
// include err itself, a problem of a join or a summary in err, and a
// detail of an [*Error] in err. Each binding below it that the same call
// of Detach detached from that source counts as one too, such as a detail.
// Their lines read as the lines of live bindings do, as in "m.yaml:4:4:
// $.c: plain".
//
// These bindings share an excerpt with the other bindings of that source,
// and [Annotate] marks them on a view of the source. When err is such a
// binding and its location resolved, the bound result keeps that location
// and binds in that source again, as it does for a live binding. For each
// binding that binds in the source again, [SourceError.Node] reports the
// Node at the path of the Node that its detached copy was bound to, as
// [Node.At] returns it. A detached detail of the options and a detached
// binding below a live binding in err each render as a binding of a source
// of their own, as Detach describes.
//
// A problem of a join that a source bound keeps its own place, whether the
// source bound the whole join or that problem alone. The location of the
// options does not show on it. A join of "a" and "b" that main.yaml binds
// thus reads "main.yaml: a" and "main.yaml: b" inside Locate too. So does
// a join of main.Bind(a) and main.Bind(b).
//
// Before a source binds the result, the result reads as the binding inside
// it when the location of that binding resolved, whatever its source. It
// reads as that binding too when the options name the path of the binding
// and its location did not resolve. The line of the binding shows that
// path already. The message of the result, [Problems], [NewErrorTree], and
// [FormatError] show that binding at its own location.
//
// Other located results can sit between the binding and the result, as
// when a helper locates the error at a parent value and its caller at the
// path of the binding. The located result nearest the binding wins, before
// the bind and after it, as it does above any other located error. The
// result thus reads as the result of the helper alone, and the location of
// its caller does not show.
//
// [Error.Path] of the result reports the path of a binding whose location
// resolved, before and after the bind. For a binding of another source,
// [SourceError.Path] of the bound result reports the location of the
// options. A program that reports one problem of an included file at the
// place of the include thus binds the result to the including source, as
// [Node.Validate] does.
func Locate(err error, opts ...ErrorOption) error {
	if isNothing(err) {
		return nil
	}

	return wrapUndeclared(err, opts...)
}

// holdsUnchecked reports whether an [Error] from [Unchecked] sits on the
// cause chain of err. The walk skips details and the problems a summary
// heads, and it stops at a join, whose branches each answer for
// themselves. A wrapper with several %w verbs that heads several problems
// stops the walk as a join does. A wrapper with a single problem among its
// branches continues through that problem. An Error from Unchecked is
// always a problem, so the walk never drops one as a sentinel. Any other
// error with several branches is one problem, so an Unchecked in any of
// its branches counts.
func holdsUnchecked(err error) bool {
	for cur := err; !isNothing(cur); {
		switch x := cur.(type) { //nolint:errorlint // Walks the chain one node at a time.
		case *Error:
			if x.fault == unchecked {
				return true
			}

			cur = x.err

		case interface{ Unwrap() error }:
			cur = x.Unwrap()

		case interface{ Unwrap() []error }:
			branches := x.Unwrap()

			if multierr.IsWrapErrors(cur) {
				_, cur = followBranches(cur, branches)

				continue
			}

			if multierr.IsJoin(cur) || multierr.JoinMessage(cur.Error(), branches) {
				return false
			}

			return slices.ContainsFunc(branches, holdsUnchecked)

		default:
			return false
		}
	}

	return false
}

// wrapUndeclared returns an [*Error] around err with opts applied. The
// Error does not match [errInvalid] itself, so it does not declare
// anything about err. [NewError], [Invalid], [Unchecked], [Locate], and
// [relocated] build on it, and [binder.yamlProblem] uses it to put a
// location on a go-yaml error.
func wrapUndeclared(err error, opts ...ErrorOption) *Error {
	e := &Error{err: err}
	for _, opt := range opts {
		opt(&e.errorConfig)
	}

	return e
}

// relocated returns an [Error] around err at the location of opts. Unlike
// one from [Locate], the Error keeps that location when err holds a
// located Error on its cause chain, as [relocating] describes.
func relocated(err error, opts ...ErrorOption) *Error {
	return wrapUndeclared(err, append(opts, relocating())...)
}

// NewSummary creates a new summary of errs: an [*Error] whose message msg
// heads several separate problems, such as "3 schema violations" above one
// error per violation. The summary is a heading and never a problem
// itself. [SourceError.Error] lists each of errs below the line of the
// summary. [ErrorTree.Problems] yields each of them and never the summary,
// and [FormatError] draws each as a branch.
//
// [Rebase] and a scoped [Node.Bind] do not give a location to a summary.
// They locate each of errs on its own, as they locate each branch of a
// join. A validator's summary above violations without a location thus
// binds each violation at the value it checked. A location that
// [Error.With] puts on a summary stands in front of the line of the
// summary. Each of errs that does not carry a location takes that location
// in place of the base of a Rebase or a scoped Node.Bind.
//
// NewSummary skips a nil error in errs. When errs is empty or holds only
// nil errors, it returns nil. When one error is left, it returns that
// error alone, because a heading such as a count does not add information
// to one error. It returns an error rather than an [*Error], as
// [errors.Join] does, so the nil compares equal to nil in every caller. A
// validator therefore returns the result for any number of violations:
//
//	return niceyaml.NewSummary(fmt.Sprintf("%d violations", len(errs)), errs...)
//
// A location around the result does not move a lone violation that no
// source bound and that carries a location of its own, as [Locate]
// describes. Such a violation thus binds at the same place for one
// violation as for several. A lone binding of another source, or one whose
// location did not resolve, takes the location around the result instead,
// as Locate describes for a binding outside a join.
//
// [errors.Join] lists several problems without a heading. An error built
// with [WithDetails] is one problem, with the errors that explain it below
// it.
func NewSummary(msg string, errs ...error) error {
	var members []error

	for _, err := range errs {
		if !isNothing(err) {
			members = append(members, err)
		}
	}

	switch len(members) {
	case 0:
		return nil
	case 1:
		return members[0]
	}

	return &Error{err: errors.New(msg), errors: members}
}

// Is reports whether target is the mark of a problem the document is at
// fault for and the [Error] declares that fault. The module keeps the mark
// internal, so the method does not match any target that a caller can
// name. A caller asks [IsInvalid] or [ErrorTree.IsInvalid] instead of
// [errors.Is].
//
// An Error from [NewError] or [Invalid] declares the fault, with a
// location or without. So does the Error that niceyaml puts around the
// result of a check it runs, such as a [Validator], a [SelfValidator], a
// [SelfValidatorContext], or a function from [WithValueCheck], with three
// exceptions. That Error does not declare the fault when an Error from
// [Unchecked] sits on the cause chain of the result. It does not declare
// the fault either when any branch of the result matches
// [context.Canceled] or [context.DeadlineExceeded]. The Cancellation
// section of the package documentation describes that rule. Nor does it
// declare the fault when any branch of the result holds a [PanicError].
//
// An Error from Unchecked, [Locate], or [Rebase], a summary from
// [NewSummary], and the Error a scoped [Node.Bind] puts around an error do
// not declare a fault. Neither does an Error from Invalid around the error
// of a context that ended. Any other target matches through the errors the
// Error wraps, as [Error.Unwrap] returns them.
func (e *Error) Is(target error) bool {
	return target == errInvalid && e != nil && e.fault.invalid()
}

// IsInvalid reports whether the document is at fault for every problem of
// err. Callers use it to pick a status code or an exit code. The problems
// are the nodes that [ErrorTree.Problems] yields for err, so
// IsInvalid(err) and NewErrorTree(err).IsInvalid() agree. One problem that
// is not a fault makes IsInvalid report false for the whole error.
// Headings and details do not decide the result. IsInvalid also reports
// false for a nil err and for an error that does not hold a problem, such
// as one with an empty message.
//
// A retry does not clear a fault of the document. Errors that hold a fault
// beside a problem of another kind thus fail again, although IsInvalid
// reports false for them. Callers that decide whether to retry ask
// [ErrorTree.IsInvalid] of each problem instead.
//
// The code that builds an error declares the fault, as the Errors section
// of the package documentation describes. Beside the errors that section
// names, the document is at fault for [ErrMultipleDocuments] and for a
// value that [Node.At] or [Node.Ranges] does not find. It is also at fault
// for a schema violation, for the
// [go.jacobcolvin.com/niceyaml/schema.ErrNoMatch] of a schema registry,
// and for [ErrExcessiveAliasing]. It is at fault for a path that `<<`
// merge keys take past the limit behind [paths.ErrExcessiveMerging] as
// well.
//
// Servers ask IsInvalid before they test for a sentinel, because
// [errors.Is] reports whether any problem matches:
//
//	switch {
//	case err == nil:
//	case !niceyaml.IsInvalid(err):
//		status = 500 // schema load, canceled context, Unchecked I/O, panic
//	case errors.Is(err, niceyaml.ErrSyntax):
//		status = 400
//	default:
//		status = 422 // decode rejection, violation, validator, self-validation, value check
//	}
func IsInvalid(err error) bool {
	return NewErrorTree(err).IsInvalid()
}

// With returns a copy of the [Error] with the given options applied. The
// receiver does not change, so each caller that shares an Error can
// specialize a copy for its own use:
//
//	located := err.With(niceyaml.AtPath(namePath))
//
// A location in the options replaces the location of the receiver, and a
// path joins a range that the receiver carries. The location of the copy
// also replaces the location of each located Error on the cause chain of
// the receiver. The first heading on that chain ends it. Such a heading is
// a join, a summary, or an Error from [Invalid] around a join. Each
// problem of the heading keeps its own location or takes the location of
// the copy. With thus moves the single problem that the receiver wraps,
// and it moves the problems of a heading the same way.
//
// A located heading below a [Rebase] on the chain keeps its location, on
// its own line and on the lines of its problems, because the Rebase moves
// that location, as Rebase describes. An Error that niceyaml places at a
// value that no path selects replaces the location of such a heading too,
// and so does each copy of that Error. An error of an edit below an entry
// that a later entry of its key hides is one. When the receiver is the
// Error from Rebase, the copy replaces the location of a heading below it,
// and the Rebase moves the location of the copy. A binding below whose
// location resolved keeps its location too, as [Locate] describes.
//
// A caller can thus find the Error of one problem with [errors.As] and
// move it to a coarser place:
//
//	var e *niceyaml.Error
//	if errors.As(err, &e) {
//		return e.With(niceyaml.AtPath(sectionPath))
//	}
//
// A location on a summary from [NewSummary] reaches each problem it heads
// that does not carry one, as NewSummary describes.
func (e *Error) With(opts ...ErrorOption) *Error {
	if e == nil {
		return nil
	}

	c := *e
	c.errors = slices.Clone(e.errors)
	c.details = slices.Clone(e.details)

	// The options apply to an empty config as well, which shows whether
	// they set a location. Options that set only details leave the
	// location of the receiver as it was.
	var set errorConfig

	for _, opt := range opts {
		opt(&c.errorConfig)
		opt(&set)
	}

	if set.hasPath || set.loc != nil {
		c.relocates = true
	}

	return &c
}

// Rebase returns err with base in front of every `@` path in its tree. The
// paths it moves are those on the [*Error] that anchors err, on each
// problem that a summary or a join heads, and on each detail. Rebase does
// not move a `$` path, as [paths.Path.Join] does not, and it does not move
// a position or a range.
//
// Each problem that does not carry a location points at base itself, and a
// heading or a detail does not gain a location. A heading inside err that
// carries a location gives that location, in place of base, to each
// problem below it that does not carry one. Rebases compose, and a `$`
// base stops the bases above it from moving the paths below it. The Errors
// section of the package documentation describes rebasing.
//
// A check written for a type writes `@` paths from the value it checks. A
// caller that runs it on a value inside a document rebases the result
// under the path of that value before it binds the result:
//
//	return doc.Bind(niceyaml.Rebase(checkHours(&cfg.Hours), paths.Doc().Child("hours")))
//
// A path names a map key as the document spells it, so a base built from a
// decoded key might miss. The key 0x10 of a map[int]Server decodes to 16,
// and an error under `$.ports.16` then binds at the `ports:` key, as
// [SourceError.Nearest] describes. A base that passes through a map key
// thus stops at the map, and [AtData] names the entry by its decoded key
// below it. The names then read from the value at the base, as AtData
// describes for an error from a check of a decode:
//
//	niceyaml.Rebase(niceyaml.NewError("no host", niceyaml.AtData(strconv.Itoa(k), "host")), paths.Doc().Child("ports"))
//
// The result keeps the message of err, and [errors.Is] and [errors.As] see
// through it, including through a join that Rebase rebuilds branch by
// branch. Rebase does not declare anything, so [IsInvalid] reports the
// result only when it reports err. Rebase returns nil for a nil err, and
// for a nil [*Error] or [*SourceError] pointer. It returns an error that
// is bound already as it is, except the result of [BindValue], which it
// rebases as the error that BindValue bound.
func Rebase(err error, base paths.Path) error {
	return rebase(err, move{base: base}, undeclared)
}

// rebase is [Rebase] with the paths of err moved as m moves them. Each
// Error it builds declares d, as [declaration.on] puts d on the error it
// wraps. A binding does not take a base, and one that does not stand in a
// document rebases as [placeable] returns it.
func rebase(err error, m move, d declaration) error {
	if isNothing(err) {
		return nil
	}

	err = placeable(err)
	if isNothing(err) {
		return nil
	}

	if isBound(err) {
		return markFault(err, d)
	}

	d = d.on(err)

	// An Error that adds nothing to the join it wraps rebases as the join,
	// with its mark on each branch, and the copy keeps what the Error
	// declared.
	x, ok := err.(*Error) //nolint:errorlint // The node itself, not a chain search.
	if ok && x.addsNothing() {
		if _, _, joined := joinBranches(x.err); joined {
			below := d.under(x)

			return &Error{err: rebase(x.err, m, below), fault: max(x.fault, below)}
		}
	}

	joined := mapJoin(err, func(branch error) error {
		return rebase(branch, m, d)
	})
	if joined != nil {
		return joined
	}

	return &Error{err: err, move: &m, fault: d}
}

// markFault returns err with d on it, as [declaration.on] puts d on err.
// It returns err unchanged when err is an Error that declares as much, or
// when d does not declare anything for err. The mark of [Unchecked] does
// not reach an err that holds one already or that declares a fault. A
// binding gets the mark below it, as [SourceError.withMark] puts it there,
// so the binding remains the outermost error. It wraps any other err in an
// Error that adds only the mark. The result keeps the text, location,
// severity, and children of err, and [isBound] still reports it.
func markFault(err error, d declaration) error {
	if isNothing(err) {
		return err
	}

	d = d.on(err)

	switch {
	case d == undeclared:
		return err
	case d == unchecked && (holdsUnchecked(err) || declaresInvalid(err)):
		return err
	}

	switch x := err.(type) { //nolint:errorlint // The node itself, not a chain search.
	case *Error:
		if x.fault >= d {
			return err
		}

	case *SourceError:
		return x.withMark(d, func(err error) error { return markFault(err, d) })
	}

	return &Error{err: err, fault: d}
}

// ErrorOption configures an [Error]. [NewError], [Invalid], [Unchecked],
// [Locate], and [Error.With] take the same options. [AtPath] sets the path
// of the Error, and [AtData] and [AtDataKey] set it by the names of
// decoded data. Of these three, the last one given wins. [AtPosition],
// [AtToken], or [AtRange] sets its position or range, and the last one
// given wins. [WithDetails] adds the errors that explain it.
//
// Available options:
//   - [AtPath]
//   - [AtData]
//   - [AtDataKey]
//   - [AtPosition]
//   - [AtToken]
//   - [AtRange]
//   - [WithDetails]
type ErrorOption func(*errorConfig)

// errorConfig holds the settings an [ErrorOption] configures. An option
// takes it in place of the [Error] that embeds it, so only a constructor
// and [Error.With] can apply one.
type errorConfig struct {
	// The position or the range: a position.Position or a position.Range,
	// or nil when no option sets either.
	loc any
	// The names of decoded data that path stands for, when [AtData] or
	// [AtDataKey] set it. Path then holds the names as an `@` path.
	data *dataNames
	// The errors from WithDetails, without the nil ones.
	details []error
	// The path, when hasPath is true. A path with no selectors is a path
	// like any other, so hasPath marks whether an option set a path.
	path    paths.Path
	hasPath bool
	// The location of the Error replaces each location below it on its
	// cause chain, down to the first heading. Each problem of that heading
	// without a location of its own takes the location of the Error, as
	// [childBase.cross] passes it down. A located heading below a Rebase
	// keeps its location, on its own line and on the lines of its
	// problems, unless crosses is set. A binding below whose location
	// resolved keeps its location too. A located Error otherwise gives way
	// to a located Error or a Rebase below it, as [findAnchor] describes.
	// [replacing] and [relocating] set it, and so does [Error.With] for an
	// option that sets a location.
	relocates bool
	// The replacement that relocates marks continues across each Rebase
	// below, so a located heading below a Rebase does not keep its
	// location. [replacing] and [relocating] set it, and the copy that
	// [Error.With] makes keeps it.
	crosses bool
	// The replacement that crosses marks also replaces the base of each
	// Rebase below that no located Error lies below. Without the mark,
	// such a Rebase points each problem below it that does not carry a
	// location at its base, as [childBase.cross] passes it down.
	// [replacing] sets it, and the copy that [Error.With] makes keeps it.
	replacesBases bool
}

// replacing is an [ErrorOption] that makes the location of the Error
// replace each location below it on its cause chain, down to the first
// heading, as [Error.With] describes. Unlike With, the location also
// replaces the location of a heading below a [Rebase], on the line of the
// heading and on the lines of its problems. A binding below whose location
// resolved keeps its location, as [findAnchor] describes. The location
// replaces the base of a Rebase too, so each problem below that does not
// carry a location takes the location of the Error. The edit package uses
// the option where it moves an error whose paths read from a place that no
// path selects. The option is not part of the API, because a caller
// replaces the location of an Error with [Error.With].
func replacing() ErrorOption {
	return func(c *errorConfig) {
		c.relocates = true
		c.crosses = true
		c.replacesBases = true
	}
}

// relocating is an [ErrorOption] like [replacing], except that a Rebase
// below that no located Error lies below keeps its base. Each problem
// below that Rebase that does not carry a location thus binds at the base.
// [SourceError.relocate] uses the option, through [relocated], where it
// moves an error whose positions count lines of a derived text. The paths
// of that error still name places in the document, so the base that a
// Rebase gives remains correct.
func relocating() ErrorOption {
	return func(c *errorConfig) {
		c.relocates = true
		c.crosses = true
	}
}

// AtPath is an [ErrorOption] that sets the YAML path of the value the
// error is about. It replaces a path that an earlier option set. An `@`
// path resolves from the [Node] that binds the [Error] and a `$` path from
// the root of the document, as the Errors section of the package
// documentation describes.
//
// The error points at the node the path selects, which for a mapping entry
// is its value. A mapping or a sequence spans many lines, so an error
// there points at the token that introduces it, as [paths.Resolver.Token]
// describes. That token is the key of the entry that holds it, or the "-"
// of its element in a block sequence. Without either, it is the "{" or "["
// of a flow collection, or the first key or element of a block collection
// at the root. A path from [paths.Path.Key] points at the key of the entry
// whatever its value holds. Such a path suits an error about the key
// itself:
//
//	niceyaml.NewError("unknown field", niceyaml.AtPath(paths.Current().Child("spec", "foo").Key()))
//
// A sequence element and the root do not have a key. A path that ends in a
// `~` after either points where the path before the `~` does.
//
// A path that the document does not hold binds at the nearest node that
// the document holds along it. For example, the path that a check for a
// required field names binds at the key of the mapping that lacks the
// value. A path that enters an alias the document cannot follow binds at
// the alias, as [SourceError.Nearest] describes. With [AtPosition] or
// [AtRange], the error binds there instead, and the path names the value
// in the message alone. [AtData] locates an error by the names of decoded
// data instead.
func AtPath(p paths.Path) ErrorOption {
	return func(c *errorConfig) {
		c.path, c.hasPath, c.data = p, true, nil
	}
}

// AtPosition is an [ErrorOption] that sets the 0-indexed position where
// the error occurred. It replaces a position or a range that an earlier
// option set. The position is in the coordinates of the lines
// [Source.Lines] returns, which count the first line of the text as 0.
// [SourceError.Excerpt] highlights the content of the token at that
// position. A path from [AtPath] on the same [Error] names the value in
// the message, and the position locates the error. A producer that holds a
// go-yaml token sets the position with [AtToken], and one that does not
// hold a token builds the position itself.
func AtPosition(p position.Position) ErrorOption {
	return func(c *errorConfig) {
		c.loc = p
	}
}

// AtToken is an [ErrorOption] that sets the position where the token tk
// starts, as [AtPosition] of [position.NewFromToken] sets it. When tk or
// its position is nil, AtToken does not set anything, so the [Error] keeps
// the position or range that an earlier option set, or has no location.
// The token of a go-yaml error can be nil, and the Start of an
// [*ast.DocumentNode] without a "---" header is nil. A zero position puts
// the error at the first character of the text instead.
//
// The token must come from the [Source] that binds the Error, such as a
// token of [Source.Tokens], of [Node.AST], or of [paths.Resolver.Token]. A
// token of another parse holds the line and column that the parse counted.
// A parse might count the text of the Source another way. Then the Error
// binds at the wrong place and nothing reports the mistake, or it binds
// without a location when the position lies past the end of the text. A
// parse of part of the text counts lines from the start of that part. The
// bytes that an UnmarshalYAML method decodes again and the text of
// [Node.Text] are such parts.
//
// The lexer of go-yaml can also count the whole text another way than the
// Source does. For example, it counts one line more for each comment line
// that ends in CRLF, and it can count a column fewer after a tab. A caller
// can decode the whole text of the Source with go-yaml, through a
// [yaml.Decoder] for a stream of several documents. It converts a go-yaml
// error of that decode only when it knows that go-yaml counts that text as
// the Source does:
//
//	var ye yaml.Error
//	if errors.As(err, &ye) {
//		err = niceyaml.NewError(ye.GetMessage(), niceyaml.AtToken(ye.GetToken()))
//	}
//
//	return source.Bind(err)
func AtToken(tk *token.Token) ErrorOption {
	if tk == nil || tk.Position == nil {
		return func(*errorConfig) {}
	}

	return AtPosition(position.NewFromToken(tk))
}

// AtRange is an [ErrorOption] that sets the 0-indexed range the error
// covers. It replaces a position or a range that an earlier option set.
// The range is in the coordinates of the lines [Source.Lines] returns,
// which count the first line of the text as 0. [SourceError.Excerpt]
// highlights the whole range rather than one token. AtRange thus suits a
// check that knows the columns an error covers, such as one that runs on
// rendered lines.
//
// A path from [AtPath] on the same [Error] names the value in the message,
// and the range locates the error. A check on the characters inside a
// value thus names the value and highlights the characters:
//
//	niceyaml.NewError("invalid character", niceyaml.AtPath(namePath), niceyaml.AtRange(charRange))
//
// A range that ends before its start does not cover any text, so it binds
// as the empty range at its start.
func AtRange(r position.Range) ErrorOption {
	return func(c *errorConfig) {
		c.loc = r
	}
}

// WithDetails is an [ErrorOption] that adds errors that explain the
// [Error], such as the reasons for it, the forms a value failed to match,
// or a related location:
//
//	niceyaml.NewError("port 80 conflicts", niceyaml.AtPath(b),
//		niceyaml.WithDetails(niceyaml.NewError("first declared here", niceyaml.AtPath(a))))
//
// The Error remains one problem, and a detail is never a problem of its
// own. [ErrorTree.Problems] yields the Error once, with its details as the
// Children of its node. [SourceError.Error] leaves the details out of its
// message, but [FormatError] draws each as a branch.
//
// Binding binds each detail at the location its own error carries, if it
// carries one. A detail that is or wraps a [*SourceError] keeps its own
// binding, so it can point into another file. [Rebase] and a scoped
// [Node.Bind] move the paths of a detail but do not give it a location. A
// location on the Error or on a heading above it does not reach a detail
// either. A join does not have a line of its own, so the details that
// [Invalid], [Unchecked], or [Locate] put on a join sit beside its
// problems.
//
// [errors.Is] and [errors.As] on the Error skip its details, so a sentinel
// that a detail wraps never matches for the problem it explains.
// WithDetails skips a nil error. To report several separate problems, join
// them with [errors.Join] or head them with [NewSummary].
func WithDetails(errs ...error) ErrorOption {
	return func(c *errorConfig) {
		for _, n := range errs {
			if !isNothing(n) {
				c.details = append(c.details, n)
			}
		}
	}
}

// Error returns the message of the error the [Error] wraps, without a
// location in it. A wrapper such as [fmt.Errorf] around the Error thus
// holds the message alone. The [SourceError] that binds the Error puts the
// position and the path that [Error.Path] reports in front of the whole
// text. The message also leaves out the errors a summary heads and the
// details. An Error from [NewError] with an empty message and a nil Error
// both return an empty string. [FormatError] and [BindValue] put the path
// in front of an Error that a binding does not hold.
func (e *Error) Error() string {
	if e == nil || e.err == nil {
		return ""
	}

	return e.err.Error()
}

// Format implements [fmt.Formatter].
//
// The %v and %s verbs print [Error.Error], which does not hold a location.
// The %+v verb prints what [FormatError] renders for the error: its
// message behind its path, with the errors below it as a tree. The tree
// shows at most [ErrorListLimit] problems and a last row that counts the
// rest. The excerpt of a binding below the error takes the default
// options, or, for a detached binding, the options [Detach] received.
// Every other verb formats [Error.Error] as it formats a string, with the
// width, precision, and flags given, so %q quotes the message.
func (e *Error) Format(f fmt.State, verb rune) {
	formatVerb(f, verb, e)
}

// LogValue implements [slog.LogValuer].
//
// The value is the tree [FormatError] prints for the error, as a string
// without a source excerpt. It shows at most [ErrorListLimit] problems and
// a last row that counts the rest. A wrapper such as [fmt.Errorf] around
// the Error logs as its own message, which does not hold a path. A program
// that wants the path of any error thus logs the string FormatError
// returns.
//
// The value is one string for every error, so a log store reads the
// attribute of an error as text. A program that wants the fields of each
// problem logs the nodes that [Problems] yields under a key of its own. A
// JSON handler writes each node through [ErrorTree.MarshalJSON]. Unlike
// the string, the slice holds every problem with all of its details. A
// program that logs errors from untrusted input thus caps the slice
// itself, for example at ErrorListLimit problems:
//
//	problems := slices.Collect(niceyaml.Problems(err))
//	problems = problems[:min(len(problems), niceyaml.ErrorListLimit)]
//	logger.Error("decode", slog.Any("err", err), slog.Any("problems", problems))
func (e *Error) LogValue() slog.Value {
	return logValue(e)
}

// locus is the location an [Error] carries: a path when hasPath, a
// position or a range in loc, or both. An ambiguous path names entries of
// several keys of a decoded map, so [locate] does not resolve it in any
// document.
type locus struct {
	loc  any
	path paths.Path
	// The names of decoded data that path stands for, or nil when path is
	// a path of the document. A binding translates them, as
	// [binder.translate] describes.
	data      *dataLocus
	fallback  fallback
	hasPath   bool
	ambiguous bool
}

// rebase returns l with base joined in front of its path and its fallback
// paths, as [paths.Path.Join] joins them. It joins the base in front of
// the path that the names of decoded data read from too. It returns a
// locus without a path unchanged, because a base moves paths alone.
func (l locus) rebase(base paths.Path) locus {
	if l.hasPath {
		l.path = base.Join(l.path)
		l.fallback = l.fallback.rebase(base)

		if l.data != nil {
			d := *l.data
			d.base = base.Join(d.base)
			l.data = &d
		}
	}

	return l
}

// fallback is where an error binds when its path does not bind at any node
// of the document, such as a wildcard path. The nearest node that the
// document holds along the path of the error wins over the fallback. The
// self-validation walk sets one below a value that decodes itself, because
// the fields of such a value do not have to mirror the document.
type fallback struct {
	// The paths of the values above the error that decode themselves, the
	// nearest first. When the path of the error does not bind, the error
	// binds at the first one that binds.
	at []paths.Path
	// The first of at is a slice, an array, or a map, and field tags do
	// not place its elements. The error thus binds at the first of at that
	// the document holds, even when the document holds the path of the
	// error.
	only bool
}

// rebase returns f with base in front of each of its paths, as
// [locus.rebase] puts it in front of the path they stand in for.
func (f fallback) rebase(base paths.Path) fallback {
	if len(f.at) == 0 {
		return f
	}

	at := make([]paths.Path, 0, len(f.at))
	for _, p := range f.at {
		at = append(at, base.Join(p))
	}

	f.at = at

	return f
}

// relative reports whether f holds an `@` path, which a base still moves.
func (f fallback) relative() bool {
	return slices.ContainsFunc(f.at, func(p paths.Path) bool { return !p.IsAbsolute() })
}

// then returns f followed by outer, the fallback of an [Error] above, when
// the paths of both read from one node. The values of f come first because
// they lie lower. An outer that binds every error below it stands alone.
func (f fallback) then(outer fallback) fallback {
	if outer.only {
		return outer
	}

	return fallback{at: slices.Concat(f.at, outer.at), only: f.only}
}

// locus returns the location e carries itself, without looking through its
// cause chain or applying its base.
func (e *Error) locus() locus {
	return locus{loc: e.loc, path: e.path, hasPath: e.hasPath, data: e.data.locus()}
}

// apply returns l moved as m moves the errors below it, and then as each
// move that m chains moves them.
func (m *move) apply(l locus) locus {
	l = m.applyOwn(l)
	if m.next != nil {
		l = m.next.apply(l)
	}

	return l
}

// applyOwn returns l moved as m alone moves it. A base that names gives a
// path to l when l does not have one. A base that replaces stands in place
// of the path of l, because the base is that path as a layer holds it. An
// only fallback stands in for the path, so m alone sets ambiguous. The
// base of a nearest move stands in for an `@` path of l too, at the
// position in loc when l does not carry a position or a range. The names of
// decoded data that l reads from the value at the base become a path where
// m translates them. Where m seals, the names that m does not translate
// become the path that l shows for them. Where the base of m names decoded
// data, l reads below those names.
func (m *move) applyOwn(l locus) locus {
	l.ambiguous = l.ambiguous || m.ambiguous

	if m.names {
		if !l.hasPath {
			l.path, l.hasPath = m.base, true
		}

		return l
	}

	if m.replaces && l.hasPath {
		l.path, l.data = m.base, nil

		return l
	}

	if !l.hasPath || l.path.IsAbsolute() {
		return l.rebase(m.base)
	}

	if m.nearest {
		loc := l.loc
		if loc == nil {
			loc = m.loc
		}

		l = locus{loc: loc, path: paths.Current(), hasPath: true, ambiguous: m.ambiguous}
	}

	l = m.typed.translate(l)
	if m.seals {
		l.data = nil
	}

	var data *dataLocus

	if m.data != nil {
		data = m.data.over(l)
	}

	l = l.rebase(m.base)
	l.fallback = l.fallback.then(m.fallback)

	if m.data != nil {
		l.data = data
	}

	if m.fallback.only {
		l.ambiguous = m.ambiguous
	}

	return l
}

// at returns the location that an [Error] that moves paths as m does gives
// each problem below it that does not carry a location of its own. That
// location is the base of m, with the position, the fallback, the names of
// decoded data, and the ambiguous mark of m, moved by each move that m
// chains.
func (m *move) at() locus {
	l := locus{
		loc:       m.loc,
		path:      m.base,
		hasPath:   true,
		ambiguous: m.ambiguous,
		fallback:  m.fallback,
		data:      m.data,
	}
	if m.next != nil {
		l = m.next.apply(l)
	}

	return l
}

// chains reports whether m holds a field that [move.then] cannot join into
// one move. Such fields are data, loc, typed, nearest, seals, and next.
func (m *move) chains() bool {
	return m != nil &&
		(m.data != nil || m.loc != nil || m.typed != nil || m.nearest || m.seals || m.next != nil)
}

// then returns the move of a child below m and then inner, with the bases,
// fallbacks, and marks joined as [move.apply] joins them from below. A nil
// inner does not move anything, and the result never names or replaces.
// Where m or inner [move.chains], the result is inner with m chained after
// it. The inner move is the move of one [Error], which never chains a move
// of its own, so m follows inner directly.
//
// The inner move alone decides whether the result points an error at its
// base. A Rebase inside a detail thus still locates the problems below it.
func (m *move) then(inner *move) *move {
	if inner == nil {
		return m
	}

	if m.chains() || inner.chains() {
		joined := *inner
		joined.names, joined.replaces = false, false

		if m != nil {
			// An only fallback of m covers the ambiguous mark of inner, as
			// in the join below, unless the `$` base of inner stops m from
			// reaching the paths below.
			covered := m.fallback.only && !inner.base.IsAbsolute()

			joined.ambiguous = joined.ambiguous && !covered
			joined.next = m
		}

		return &joined
	}

	var outer move

	if m != nil {
		outer = *m
	}

	covered := outer.fallback.only && !inner.base.IsAbsolute()

	joined := move{
		base:      outer.base.Join(inner.base),
		movesOnly: inner.movesOnly,
		ambiguous: outer.ambiguous || inner.ambiguous && !covered,
	}

	if inner.base.IsAbsolute() {
		joined.fallback = inner.fallback
	} else {
		joined.fallback = inner.fallback.rebase(outer.base).then(outer.fallback)
	}

	return &joined
}

// addsNothing reports whether e does not add anything to the error it
// wraps, so e has the text and the children of that error.
func (e *Error) addsNothing() bool {
	return e != nil && e.move == nil && !e.hasLocation() && !e.nests()
}

// nests reports whether e holds errors below it of its own: the errors a
// summary heads or the details from [WithDetails].
func (e *Error) nests() bool {
	return len(e.errors) > 0 || len(e.details) > 0
}

// hasLocation reports whether e carries a location of its own: a path, a
// position, or a range.
func (e *Error) hasLocation() bool {
	return e.hasPath || e.loc != nil
}

// Unwrap returns the errors [errors.Is] and [errors.As] search: the error
// the [Error] wraps, then each error a summary from [NewSummary] heads. A
// match thus means that the problem matches, or a problem the summary
// heads.
//
// Unwrap leaves out the details from [WithDetails], which explain a
// problem and are not problems themselves. A sentinel or a typed error
// that a detail wraps thus never matches for the problem it explains. In
// the tree that [NewErrorTree] builds, the details are the children of the
// node of the Error that have Detail set. A nil Error does not unwrap to
// any error, so a caller can safely walk a chain that holds one.
func (e *Error) Unwrap() []error {
	if e == nil || (e.err == nil && len(e.errors) == 0) {
		return nil
	}

	result := make([]error, 0, 1+len(e.errors))
	if e.err != nil {
		result = append(result, e.err)
	}

	return append(result, e.errors...)
}

// location returns the locus of the located Error nearest the problem
// along the chain of e, as [anchorOf] finds it. A [*SourceError] there
// reports the locus it bound, without a base from above, so e and its
// binding agree.
func (e *Error) location() locus {
	if e == nil {
		return locus{}
	}

	a := anchorOf(e)
	if x, ok := a.err.(*SourceError); ok { //nolint:errorlint // The anchor itself, found by the walk.
		return boundLocus(x)
	}

	return a.locus
}

// Path returns the [paths.Path] the [Error] is about and true, or the zero
// Path and false when the Error does not carry one. The location is the
// one that [AtPath], [AtData], or [AtDataKey] set on the located Error
// nearest the problem, as [Locate] describes. An Error built with
// [Invalid] around a located Error thus reports the location of the inner
// Error, with the base of every [Rebase] on the way joined in front. A
// location that [Error.With] set replaces the location of each located
// Error below it. The Error that With returns thus reports its own
// location, unless a binding below it resolved its location.
// [Error.Position] and [Error.Range] read the same Error, so the path of
// one Error never stands beside the position of another.
//
// Before a [*Node] binds the Error, the names of [AtData] show as an `@`
// path, and the path of [AtDataKey] ends in `~`. So AtDataKey("ports",
// "16") reports `@.ports.16~`, and a Rebase onto `$.cfg` reports
// `$.cfg.ports.16~`. A binding writes the names as the document spells
// them, as AtData describes.
//
// A [*SourceError] along the chain ends the walk. The Error then reports
// the path [SourceError.Path] reports for that binding, without the base
// of a Rebase above the binding. A binding whose location resolved reports
// that location even below an Error with a location of its own. [Locate]
// describes the location that such an Error takes when a source binds it.
// An Error that carries a position or a range beside the path reports
// both. A nil Error does not have a path.
func (e *Error) Path() (paths.Path, bool) {
	l := e.location()

	return l.path, l.hasPath
}

// Position returns the [position.Position] the [Error] points at and true,
// or the zero Position and false when the Error does not carry a position,
// such as when it carries a range. It looks through wrapping as
// [Error.Path] does.
func (e *Error) Position() (position.Position, bool) {
	p, ok := e.location().loc.(position.Position)

	return p, ok
}

// Range returns the [position.Range] the [Error] covers and true, or the
// zero Range and false when the Error does not carry a range, such as when
// it carries a position. It looks through wrapping as [Error.Path] does.
// The range is the one [AtRange] set, in the coordinates of
// [Source.Lines]. [SourceError.Range] returns the range a location of any
// kind resolved to after a binding holds the Error.
func (e *Error) Range() (position.Range, bool) {
	r, ok := e.location().loc.(position.Range)

	return r, ok
}

// location is a resolved error location. A path can bind at a node other
// than its own, for a missing key, an alias, or a fallback. Such a path
// sets tk to the token of that node and near to its path, and an alias
// also sets unfollowed.
type location struct {
	unfollowed error
	rng        *position.Range
	tk         *token.Token
	near       *paths.Path
	// The path of the error as the layer that the location resolved in
	// holds it. It is set when the location resolved in a layer of a
	// [NewSourceFromLayers] document and the error carries a path.
	held *paths.Path
	// The path of the value that a position or a range resolved to in a
	// layer of a [NewSourceFromLayers] document, as that layer holds it.
	at  *paths.Path
	pos position.Position
}

// highlight returns the ranges to highlight for l in lines, as
// [excerpt.Ranges] finds them.
func (l location) highlight(lines line.Lines) position.Ranges {
	return excerpt.Ranges(lines, l.rng, l.tk, l.pos)
}

// locate resolves l, the location of an [Error], and returns the node it
// binds to. The path must start at `$`, with every base and the scope
// joined in already. A position or a range wins over a path beside it.
func locate(b binder, l locus) (location, *Node, error) {
	switch loc := l.loc.(type) {
	case position.Range:
		node := b.nodeAt(loc.Start.Line)
		if node.merges() {
			return locateMerged(b, node, loc.Start, l)
		}

		return location{pos: loc.Start, rng: &loc}, node, nil

	case position.Position:
		node := b.nodeAt(loc.Line)
		if node.merges() {
			return locateMerged(b, node, loc, l)
		}

		return location{pos: loc}, node, nil
	}

	if l.hasPath {
		if l.ambiguous {
			return location{}, b.node, fmt.Errorf("%w: %s", ErrAmbiguousPath, l.path)
		}

		return locateBelow(b, l)
	}

	return location{}, b.node, errUnlocated
}

// locateBelow resolves the path of l, or else the first fallback path that
// resolves, which becomes near unless it equals the path. Near is that
// path as the node it resolved in holds it. When every path fails to
// resolve, it returns the result of the first path it tried.
func locateBelow(b binder, l locus) (location, *Node, error) {
	var (
		loc   location
		node  *Node
		err   error
		tried bool
	)

	if !l.fallback.only {
		loc, node, _, err = locatePath(b, l.path, l)
		if err == nil {
			return loc, node, nil
		}

		tried = true
	}

	for _, path := range l.fallback.at {
		floc, fnode, held, ferr := locatePath(b, path, l)
		if ferr == nil {
			if floc.near == nil && !path.Equal(l.path) {
				floc.near = &held
			}

			return floc, fnode, nil
		}

		if !tried {
			loc, node, err, tried = floc, fnode, ferr, true
		}
	}

	return loc, node, err
}

// locatePath resolves path, which starts at `$`, in the document b binds
// with, or the one document of the source when b routes. A merged document
// resolves it in a layer, whose node belongs to another source than b. It
// picks that layer for the path of l, the location of the error, as
// [layering.layer] describes. The location then holds the path of l as
// that layer holds it. The third result is path as the returned node holds
// it.
func locatePath(b binder, path paths.Path, l locus) (location, *Node, paths.Path, error) {
	node := b.node

	if node == nil && b.route {
		doc, err := b.src.single()
		if err != nil {
			return location{}, nil, path, fmt.Errorf("%w: %s: %w", ErrPathNeedsDocument, path, err)
		}

		node = doc
	}

	if node == nil {
		return location{}, nil, path, fmt.Errorf("%w: %s", ErrPathNeedsDocument, path)
	}

	through := path
	if l.hasPath {
		through = l.path
	}

	layer, held := node.source.layers.layer(node, path, through)
	at := held(path)

	loc, err := layer.node.resolveLocation(at)
	if layer.node != node && l.hasPath {
		own := held(l.path)
		loc.held = &own
	}

	return loc, layer.node, at, err
}

// locateMerged resolves the position at in node, a merged document. The
// text of that document is not a file of the caller, so the error binds at
// the value at that position in the layer that holds it. A position in the
// spaces after the text of a token names the value of that token, as
// [Node.tokenPathAt] resolves it. Without a value there, the path of l
// locates the error.
func locateMerged(b binder, node *Node, at position.Position, l locus) (location, *Node, error) {
	b.node = node

	path, ok := node.tokenPathAt(at)
	if !ok && l.hasPath && !l.ambiguous {
		path, ok = l.path, true
	}

	if !ok {
		return location{}, node, errUnlocated
	}

	loc, layer, held, err := locatePath(b, path, l)
	loc.at = &held

	return loc, layer, err
}

// SourceError is an error bound to the [*Source] it occurred in. Binding
// resolves the location of the error against the source once, so a
// SourceError never changes and every method reads that result.
// [SourceError.Error] puts the position and the `$` path in front of the
// message and lists the problems a heading heads, one per line.
// [SourceError.Excerpt] returns the surrounding lines with the location
// highlighted. A SourceError unwraps to the error it binds, so [errors.Is]
// and [errors.As] see through it.
//
// Binding binds the whole tree of the error. Each problem that a summary
// or a join heads, and each detail, binds as a SourceError of its own at
// the location its own error carries. [NewErrorTree] arranges them as a
// tree.
//
// A problem that does not carry a location binds at the location of the
// nearest heading above it that carries one, unless a [Rebase] lies
// between them. A path that the document does not hold binds at the
// nearest node above it, as [SourceError.Nearest] describes. Any other
// location that does not resolve leaves the SourceError without a
// position, for the reason [SourceError.Unresolved] returns. A location
// that resolves in a Source with positions off, as [WithPositions] sets
// them, does not have a position either. The Errors section of the package
// documentation describes these cases.
//
// [FormatError] prints the tree and the excerpts as plain text, however a
// caller wrapped or joined the error:
//
//	if _, err := source.File(); err != nil {
//		log.Print(niceyaml.FormatError(err))
//	}
//
// A SourceError keeps its Source alive, with every line, token, and parse
// of it, until the program drops the error. A program that keeps the error
// longer than the Source calls [Detach]. Detach returns a copy that keeps
// what renders the error but not the Source.
//
// Create instances with [Node.Bind] or [Source.Bind], or receive them from
// the [Source] and [Node] methods. [BindValue] creates one for a value
// that did not come from a document.
type SourceError struct {
	err error
	// The error that a [BindValue] binding, or a binding below one, bound.
	// [placeable] hands it to a later binding in place of this one. It is
	// nil for every other binding. [SourceError.holdFree] sets it.
	free error
	// The reason the location did not resolve, or nil when it did:
	// errUnlocated, the error of a path, or ErrOutOfRange.
	locErr error
	source *Source
	// The node that paths resolved from. It is nil for an error that the
	// Source did not bind to a document.
	node *Node
	// The binding the first line of the message comes from when Error
	// leaves the message as it is. It is nil when Error puts a position or
	// a name in front, or when the first line did not come from a binding.
	lead *SourceError
	// The binding that [SourceError.copied] copied this one from. It is nil
	// for every other binding. [heldErrors.collect] reads it, so a copy
	// with a severity counts as the warning that it copies.
	copyOf *SourceError
	// What a detached binding keeps of the source and the document it was
	// bound in, in place of source and node, which are nil. Both are nil
	// for a binding that holds its source. A detached binding that was not
	// bound to a document has a nil keptDoc.
	kept    *keptSource
	keptDoc *keptDocument
	// The location, which binding resolved.
	loc location
	// The error that ends the cause chain with children below it.
	end chainEnd
	// The ranges the excerpt highlights.
	ranges position.Ranges
	// The bound children in the order the cause chain reaches them: the
	// problems a summary or the join that ends the chain heads, and the
	// details of every Error along the chain.
	below []boundChild
	// The texts of the binding, which texts builds the first time a caller
	// asks for one.
	built boundTexts
	// The range the location covers in the source.
	rng position.Range
	// Makes passedLead find lead once, the first time a message asks.
	leadOnce sync.Once
	// Makes texts set built once.
	builtOnce sync.Once
	// Makes marksWarning set marked once.
	markedOnce sync.Once
	// The error wraps a binding, whose location, source, and children this
	// one adopted, and whose position its message carries already.
	adopted bool
	// Whether the error or a child carries the mark of a warning, which
	// marksWarning finds the first time a caller asks.
	marked bool
}

// boundChild is a child of a [SourceError]. A located child is a new
// binding of an [*Error] whose location its text lacks. An unbound child
// is a new binding of an error that did not hold a binding, so its text
// omits the problems a summary heads.
type boundChild struct {
	bound   *SourceError
	detail  bool
	located bool
	unbound bool
}

// DefaultContextLines is the number of context lines the %+v verb of an
// [*Error] or a [*SourceError] shows on either side of each marked line.
// [Detach] keeps that many by default. A binding that Detach detached
// shows the context lines of the options Detach received in place of the
// default, and at most those.
const DefaultContextLines = 2

// DefaultExcerptWidth is the number of columns an error excerpt shows
// around each location it marks on a line longer than that.
// [WithExcerptWidth] sets another width for the excerpt. Given to
// [Detach], it sets the width that a detached binding renders at in place
// of the default.
const DefaultExcerptWidth = 160

// DefaultExcerptMarks is the number of problems an error excerpt marks on
// one line. A line that holds more gets a row that counts the rest.
// [WithExcerptMarks] sets another number for the excerpt. Given to
// [Detach], it sets the number that a detached binding renders with in
// place of the default.
const DefaultExcerptMarks = ErrorListLimit

// ExcerptOption configures the excerpts of an error, which [FormatError],
// [NewErrorReport], and [SourceError.Excerpt] build and [Detach] keeps. An
// excerpt is a view of the lines of a source around the locations an error
// marks in it. The options say how many lines it keeps around each one and
// how much of a long line it shows. They also say how many problems it
// marks on one line. The renderer of an error chooses all of them. One
// program can thus render the same error with whole lines in a terminal
// and with bounded rows in a log.
//
// Given to Detach, the options set what a detached error renders with when
// the renderer does not set them. The context lines that Detach keeps also
// bound those that any renderer shows, as [Detach] describes.
//
// [WithProblemLimit] cuts the whole report instead, the tree and the
// excerpts together. [FormatError] and [NewErrorReport] apply it.
// SourceError.Excerpt and Detach ignore it, because neither builds a tree.
//
// Available options:
//   - [WithContextLines]
//   - [WithExcerptWidth]
//   - [WithExcerptMarks]
//   - [WithProblemLimit]
//
// [go.jacobcolvin.com/niceyaml/printer.Printer.PrintError] takes the same
// options for the excerpts it draws with styles, and
// [go.jacobcolvin.com/niceyaml/printer.Printer.PrintReport] draws the
// report [NewErrorReport] builds with them.
type ExcerptOption func(*excerptConfig)

// excerptConfig holds the settings an [ExcerptOption] configures.
type excerptConfig struct {
	// The lines of unchanged content an excerpt keeps on either side of
	// each marked line.
	context int
	// The columns an excerpt shows around each mark on a long line, where
	// 0 shows every line whole.
	width int
	// The problems an excerpt marks on one line, where 0 marks every
	// problem.
	marks int
	// The problems a report keeps, where 0 and [NoLimit] keep every
	// problem.
	problems int
	// Whether an option set context, width, or marks. A detached binding
	// renders with the options of [Detach] in place of those that no
	// option set.
	contextSet, widthSet, marksSet bool
}

// defaultExcerptConfig returns the settings an excerpt has when no
// [ExcerptOption] changes them: [DefaultContextLines] lines of context,
// [DefaultExcerptWidth] columns of width, and [DefaultExcerptMarks] marks
// on one line.
func defaultExcerptConfig() excerptConfig {
	return excerptConfig{context: DefaultContextLines, width: DefaultExcerptWidth, marks: DefaultExcerptMarks}
}

// newExcerptConfig returns the settings of opts applied in order over
// [defaultExcerptConfig].
func newExcerptConfig(opts []ExcerptOption) excerptConfig {
	cfg := defaultExcerptConfig()

	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	return cfg
}

// WithContextLines is an [ExcerptOption] that sets how many lines of
// unchanged content an excerpt keeps on either side of each marked line,
// as [line.View.Hunks] keeps them. The default is [DefaultContextLines]. A
// count of 0 shows the marked lines alone, and a negative count counts as
// 0:
//
//	log.Print(niceyaml.FormatError(err, niceyaml.WithContextLines(0)))
func WithContextLines(n int) ExcerptOption {
	return func(c *excerptConfig) {
		c.context = max(0, n)
		c.contextSet = true
	}
}

// WithExcerptWidth is an [ExcerptOption] that sets how many columns of a
// long line an excerpt shows around each location it marks. The default is
// [DefaultExcerptWidth]. A line of cols columns or fewer prints whole. A
// longer line prints a window of cols columns around each mark, with "..."
// in place of the rest, as [line.View.Clip] cuts a view. A context line
// without a mark keeps its first cols columns. A cols of 0 shows every
// line whole, and a negative cols counts as 0:
//
//	fmt.Print(niceyaml.FormatError(err, niceyaml.WithExcerptWidth(0)))
//
// The width drops the columns outside each window, so it bounds each
// window and not the row. A long line shows one window for each problem
// the excerpt marks on it, and [WithExcerptMarks] bounds that number. With
// n marks and cols columns, the row of a long line holds at most n
// windows. Each of the n caret rows below it pads to the column of its
// mark. The line thus adds about n x n x cols bytes at most, whatever it
// holds.
//
// To fit rows to a terminal, wrap them with
// [go.jacobcolvin.com/niceyaml/printer.WithWrapWidth] instead. The %+v
// verb of an [*Error] or a [*SourceError] does not take an option, so it
// renders at the default width.
func WithExcerptWidth(cols int) ExcerptOption {
	return func(c *excerptConfig) {
		c.width = max(0, cols)
		c.widthSet = true
	}
}

// WithExcerptMarks is an [ExcerptOption] that sets how many problems an
// excerpt marks on one line. The default is [DefaultExcerptMarks]. On a
// line that holds more, the excerpt marks the first n in the order of
// their columns. A row below the carets of that line counts the rest. With
// an n of 2, [FormatError] renders a line that holds four problems as:
//
//	4 schema violations
//	|-- 1:2: $[0]: expected "string", got "integer"
//	|-- 1:4: $[1]: expected "string", got "integer"
//	|-- 1:6: $[2]: expected "string", got "integer"
//	`-- 1:8: $[3]: expected "string", got "integer"
//
//	   1 | [0,1,2,3]
//	     |  ^ expected "string", got "integer"
//	     |    ^ expected "string", got "integer"
//	     | and 2 more on this line
//
// The tree above the excerpt still shows every problem that the report
// keeps with its position and its path, so the option cuts only carets. A
// problem counts on the line of its position, and so does each detail of a
// problem. An n of 0 marks every problem, and a negative n counts as 0:
//
//	fmt.Print(niceyaml.FormatError(err, niceyaml.WithExcerptMarks(0)))
//
// Each mark adds a caret row padded to its column, so the rows of one line
// grow with the square of the marks on it. A document minified onto one
// line can hold thousands of problems on that line, such as a JSON array
// whose every item fails a schema. A program that renders the errors of an
// input it does not trust thus keeps n small. The %+v verb of an [*Error]
// or a [*SourceError] does not take an option, so it renders at the
// default.
func WithExcerptMarks(n int) ExcerptOption {
	return func(c *excerptConfig) {
		c.marks = max(0, n)
		c.marksSet = true
	}
}

// WithProblemLimit is an [ExcerptOption] that sets how many problems a
// report keeps. With a positive n, [NewErrorReport] keeps the first n
// problems of the tree, each with its details, and the headings above
// them. It counts the rest in [ErrorReport.Omitted]. The excerpts then
// mark only the problems that the tree keeps, and [ErrorReport.Unresolved]
// leaves out the bindings of the rest. With an n of 3, [FormatError]
// renders an error with five problems as:
//
//	app.yaml: 5 schema violations
//	|-- 1:4: $.a: expected "string", got "integer"
//	|-- 2:4: $.b: expected "string", got "integer"
//	|-- 3:4: $.c: expected "string", got "integer"
//	`-- and 2 more
//
// The excerpt below the tree marks only lines 1, 2, and 3.
//
// By default a report keeps every problem, as [NoLimit] sets. An n of
// zero or less does not change the limit. Given more than once, the last
// option with a positive limit wins, so a program that forwards options
// turns the limit off with NoLimit:
//
//	opts = append(opts, niceyaml.WithProblemLimit(niceyaml.NoLimit))
//	fmt.Print(niceyaml.FormatError(err, opts...))
//
// The limit counts the problems in the order of the tree, the warnings
// among them, and it counts them across every source of the error. A file
// whose first n problems are warnings thus shows those warnings and counts
// its errors in Omitted. A program that wants the errors first collects
// the warnings apart from err with [Warnings], renders err with the limit,
// and renders [Warnings.Err] after it.
//
// [SourceError.Excerpt] and [Detach] ignore the option, because neither
// builds a tree. A renderer applies its own limit to a detached error. The
// %+v verb of an [*Error] or a [*SourceError] does not take an option, so
// it renders with a limit of [ErrorListLimit].
func WithProblemLimit(n int) ExcerptOption {
	return func(c *excerptConfig) {
		if n > 0 {
			c.problems = n
		}
	}
}

// ErrorListLimit is the number of errors [SourceError.Error] lists below
// its first line. A message that holds more ends with a line that counts
// the rest.
//
// It also caps the problems that the %+v verb and the LogValue method of
// an [*Error] or a [*SourceError] show, each with its details. A last row
// below them counts the rest. A logger calls those two for a program, so
// an error with thousands of problems reaches a log as a short text.
// [FormatError] and
// [go.jacobcolvin.com/niceyaml/printer.Printer.PrintError] show every
// problem in the tree unless [WithProblemLimit] sets a limit. Their
// excerpts mark [DefaultExcerptMarks] problems on one line, as
// [WithExcerptMarks] describes.
const ErrorListLimit = 10

// boundTexts holds the texts that the methods of a [SourceError] return,
// built once. The message of a binding holds the messages of the bindings
// below it, so building them on every call rebuilds each message once per
// binding above it.
type boundTexts struct {
	// The binding whose position, path, and warning label the line of the
	// binding writes, as [SourceError.line] writes them. For an adopted
	// binding whose wrapper keeps the line of the binding it adopted, it
	// is the rows of that binding. It is nil for an adopted binding whose
	// wrapper rewrote that line, so its line keeps the text of the
	// wrapper. It is the binding itself for every other binding.
	rows *SourceError
	// The message that rows writes when wraps is set: the text of the
	// wrapper with the message of the binding it wraps in place of the
	// line of that binding.
	wrapped string
	// The text of the bound error without the part the children show, as
	// [chainEnd.cut] returns it, behind the path [SourceError.ownPath]
	// returns, if it returns one.
	own string
	// The line of the binding itself: own behind the position or the name.
	// It is empty for a binding that does not have text of its own, such
	// as the binding of a join.
	head string
	// The parts of head, which the node of the binding in an [ErrorTree]
	// holds as its row.
	row ErrorRow
	// The message [SourceError.Error] returns.
	msg string
	// The first lines of the list, [ErrorListLimit] at most.
	entries []string
	// The number of lines the whole list holds. It is zero when msg does
	// not list an error below the binding.
	count int
	// The number of children at the end of the list of children whose text
	// own holds already, so the list leaves out each of them that the
	// binding did not locate.
	shown int
	// The number of children at the end of the list whose text the message
	// of the bound error holds, as [chainEnd.cut] counts them, join
	// branches included.
	held int
	// Whether the line of the binding holds the line of a binding below
	// it, which wrapped replaces.
	wraps bool
}

// binder is where an error binds: a source, and a node that is nil for
// [Source.Bind]. A binder that routes picks a document per location. The
// binder of the parser must not route, because the parse builds the
// documents only when it ends.
type binder struct {
	src  *Source
	node *Node
	// The index of each document that the bind call translated names of
	// decoded data in, as [binder.translate] reads them. Every binding of
	// one call shares it, so the reads of `<<` merge keys share one budget
	// while the alias limit of the Source is on.
	indexes  map[*document]*datapath.Index
	route    bool
	locate   bool
	unplaced bool
	// Whether the error stands in the error that an [*Error] with a
	// location wraps, as the err of a [Locate] result does. A binding in
	// it that [Detach] detached from src then binds in src again, as
	// [reattached] binds it.
	rebinds bool
}

// located returns err rebased under [paths.Current] for a binder that
// locates. Each problem without a location then binds at the Node, and a
// scoped bind agrees with a [Rebase] under the path of the Node.
func (b binder) located(err error) error {
	if !b.locate || b.node == nil || b.node.base.IsRoot() || contextEnded(err) {
		return err
	}

	return Rebase(err, paths.Current())
}

// scopedError is an error as a binding holds it, with the `@` paths it
// carries under the scope of the binding, and the anchor of that error, as
// [anchorOf] finds it.
type scopedError struct {
	err    error
	anchor anchor
}

// scoped returns err under the scope of the node b binds with, or under
// [paths.Doc] when b does not hold a node. The `@` paths of err then start
// at `$`. The anchor is the one that [binder.yields] lets b find.
func (b binder) scoped(err error) scopedError {
	scope := paths.Doc()
	if b.node != nil {
		scope = b.node.base
	}

	scoped, _ := underScope(err, scope, b.yields)

	return scoped
}

// yields reports whether a located [*Error] above bound gives way to bound
// when b binds the Error. It does when the location of bound resolved in a
// source that b binds in, as [Source.holds] reports it. The location of
// the Error then names a place in that source too, and bound names the
// value at fault better. In another source, the location of the Error
// names a place that bound does not, so the Error keeps it.
func (b binder) yields(bound *SourceError) bool {
	return resolved(bound) && b.src.holds(bound.origin())
}

// holds reports whether src is s, a layer that s merges, or the source of
// the document that s stands for as a derived text. An error that a
// binding of s resolves lands in one of them. The text that a detached
// binding kept of one of them counts as that source, as [sameSource]
// compares them.
func (s *Source) holds(src excerptSource) bool {
	switch {
	case s == nil || src == nil:
		return false

	case sameSource(s, src):
		return true

	case s.relocation != nil && s.relocation.home.source.holds(src):
		return true

	case s.layers == nil:
		return false
	}

	return slices.ContainsFunc(s.layers.layers, func(l resolvedLayer) bool { return l.source.holds(src) })
}

// underScope returns err with scope in front of each `@` path it carries,
// and reports whether that changed err. It finds the anchor as it walks,
// with a located [*Error] that gives way to a binding below it where
// yields reports so, as [findAnchor] describes. A binding thus reads the
// chain of err once.
func underScope(err error, scope paths.Path, yields func(*SourceError) bool) (scopedError, bool) {
	if isNothing(err) {
		return scopedError{err: err}, false
	}

	a, _ := findAnchor(err, yields)
	if a.err != nil {
		_, located := a.err.(*Error) //nolint:errorlint // The anchor itself, found by the walk.

		// The walk can write the path of a value that an inline alias
		// struct read as a `$` path beside `@` fallback paths.
		fixed := a.path.IsAbsolute() && !a.fallback.relative()
		if !located || !a.hasPath || fixed {
			return scopedError{err: err, anchor: a}, false
		}

		// The anchor of the Error from Rebase is the anchor below it, with
		// the base in front of its path, as anchorOf reads it.
		a.locus = a.rebase(scope)

		return scopedError{err: &Error{err: err, move: &move{base: scope}}, anchor: a}, true
	}

	unchanged := scopedError{err: err, anchor: a}

	// An Error that adds nothing to the join it wraps reads as the join.
	x, ok := err.(*Error) //nolint:errorlint // The node itself, not a chain search.
	if ok && x.addsNothing() {
		if _, _, joined := joinBranches(x.err); joined {
			inner, changed := underScope(x.err, scope, yields)
			if !changed {
				return unchanged, false
			}

			// The copy keeps what the Error declared.
			return anchored(&Error{err: inner.err, fault: x.fault}, yields), true
		}
	}

	changed := false

	joined := mapJoin(err, func(branch error) error {
		s, c := underScope(branch, scope, yields)
		changed = changed || c

		return s.err
	})
	if joined == nil || !changed {
		return unchanged, false
	}

	return anchored(joined, yields), true
}

// mapJoin applies f to each non-nil branch of the join err and rejoins the
// results that are not nil. It returns nil when err does not read as a
// join or when every result is nil.
func mapJoin(err error, f func(error) error) error {
	branches, _, ok := joinBranches(err)
	if !ok {
		return nil
	}

	mapped := make([]error, 0, len(branches))

	for _, branch := range branches {
		if branch == nil {
			continue
		}

		m := f(branch)
		if m != nil {
			mapped = append(mapped, m)
		}
	}

	if len(mapped) == 0 {
		return nil
	}

	return multierr.Rejoin(err, mapped)
}

// anchored returns err with its anchor, as [findAnchor] finds it with
// yields.
func anchored(err error, yields func(*SourceError) bool) scopedError {
	a, _ := findAnchor(err, yields)

	return scopedError{err: err, anchor: a}
}

// nodeAt returns the node that an error on line idx binds to. That node is
// the node of b or, when b routes, the root of the document whose span
// holds the line. The spans are in line order and contiguous, so a binary
// search finds it.
func (b binder) nodeAt(idx int) *Node {
	if b.node != nil || !b.route {
		return b.node
	}

	docs := b.src.documents()

	if b.src.layers != nil {
		return docs[0]
	}

	i := sort.Search(len(docs), func(i int) bool {
		return docs[i].span.End > idx
	})
	if i < len(docs) && docs[i].span.Contains(idx) {
		return docs[i]
	}

	return nil
}

// BindValue binds err outside any document, for a check on a value that
// did not come from a document, such as the body of a request or a value
// the program built. [Error.Error] does not write a path. The error
// BindValue returns puts each path in its text, so it names every failing
// location through %v, inside a wrapper, in a join, and in a log. A
// summary of two violations reads:
//
//	2 violations
//	$.port: 0 is less than 1
//	$.name: name is required
//
// Each path starts at `$`, which here is the value the check ran on. A
// line does not start with a file or a position.
// [go.jacobcolvin.com/niceyaml/schema.Schema.ValidateValue] returns its
// violations this way, and [SelfValidateValue] binds what it finds the
// same way.
//
// The result does not stand in a document, so a document can still place
// it. [Rebase], every Bind, and a decode read the result as the error that
// BindValue bound, as the Errors section of the package documentation
// describes. Placing builds a new error and leaves the result as it is.
//
// The result is a [*SourceError] that is not bound to a [Node], and so is
// each binding below it. Its methods that report a document, a position,
// or a range report false, and [SourceError.Source] returns a source
// without a name or lines. [SourceError.Unresolved] returns a reason that
// wraps [go.jacobcolvin.com/niceyaml/paths.ErrNoDocument] for a path, and
// [ErrOutOfRange] for a position or a range.
//
// BindValue returns nil for a nil err, and for a nil [*Error] or
// [*SourceError] pointer. It returns an error that is bound already as it
// is, whether a document bound it or BindValue did.
func BindValue(err error) error {
	return bindTree(err, binder{src: valueSource(), route: true, unplaced: true})
}

// bindTree binds err to b. It returns an untyped nil for an err that
// [isNothing] reports, and err as it is when [isBound] reports it. Only an
// unplaced binder counts a [BindValue] binding as bound, and any other
// binder places it.
func bindTree(err error, b binder) error {
	if isNothing(err) {
		return nil
	}

	if b.unplaced && isBound(err) {
		return err
	}

	err = placeable(err)
	if isNothing(err) {
		return nil
	}

	if isBound(err) {
		return err
	}

	if b.indexes == nil {
		b.indexes = map[*document]*datapath.Index{}
	}

	read, _ := b.readYAML(err)
	bound := newSourceError(b.located(read), b)
	if b.unplaced {
		bound.holdFree(err)
	}

	return bound
}

// holdFree sets the error that a document places in place of e to err. It
// holds a warning as [withIdentity] returns it. Each placement of e thus
// holds the same pointer, by which [heldErrors.holds] finds the warning of
// a collector. A collector does not hold an error that is not a warning,
// so holdFree keeps such an error as it is. An [*Error] above it might be
// the only one on its chain, and [problemOf] then takes a wrapper of e out
// of the message.
func (e *SourceError) holdFree(err error) {
	if isWarning(err) {
		err = withIdentity(err)
	}

	e.free = err
}

// placeable returns err with a [BindValue] binding replaced by the error
// that BindValue bound, so a document can place it. Each wrapper above it
// becomes a stand-in, as [replaceBelow] and [mapWrapper] build them.
func placeable(err error) error {
	placed, _ := replaceUnplaced(err)

	return placed
}

// replaceUnplaced is [placeable], and it reports whether it replaced a
// binding.
func replaceUnplaced(err error) (error, bool) {
	switch x := err.(type) { //nolint:errorlint // Walks the chain one node at a time.
	case *SourceError:
		if x == nil || x.free == nil {
			return err, false
		}

		return x.free, true

	case *Error:
		if x == nil {
			return err, false
		}

		placed, ok := replaceUnplaced(x.err)
		if !ok {
			return err, false
		}

		// The copy keeps what the Error declared and writes the message of
		// the placed error.
		c := *x
		c.err, c.copyOf = placed, x

		return &c, true

	case interface{ Unwrap() error }:
		return replaceBelow(err, x.Unwrap(), nil)

	case interface{ Unwrap() []error }:
		// Neither check reads a message. So a wrapper without such a
		// binding costs a walk of its errors and formats nothing. Nearly
		// every wrapper lacks such a binding.
		if !multierr.IsWrapErrors(err) || !holdsUnplaced(err) {
			return err, false
		}

		branches := x.Unwrap()

		_, below := followBranches(err, branches)
		if below == nil {
			// The wrapper heads several problems, so each of them gets its
			// binding replaced.
			return mapWrapper(err, branches, replaceUnplaced)
		}

		return replaceBelow(err, below, branches)

	default:
		return err, false
	}
}

// holdsUnplaced reports, without formatting any message, whether
// [replaceUnplaced] can find a binding below err that does not stand in a
// document.
func holdsUnplaced(err error) bool {
	for {
		switch x := err.(type) { //nolint:errorlint // Walks the chain one node at a time.
		case *SourceError:
			return x != nil && x.free != nil

		case *Error:
			if x == nil {
				return false
			}

			err = x.err

		case interface{ Unwrap() error }:
			err = x.Unwrap()

		case interface{ Unwrap() []error }:
			return multierr.IsWrapErrors(err) && slices.ContainsFunc(x.Unwrap(), holdsUnplaced)

		default:
			return false
		}
	}
}

// replaceBelow is [replaceUnplaced] for wrapper, whose chain continues
// through below. Branches holds every error wrapper unwraps to, when it
// unwraps to several. The stand-in keeps the leaves among them so that it
// matches as wrapper does.
func replaceBelow(wrapper, below error, branches []error) (error, bool) {
	if below == nil {
		return wrapper, false
	}

	placed, ok := replaceUnplaced(below)
	if !ok {
		return wrapper, false
	}

	// The placed error does not name a path, so its text takes the place
	// of the text of the binding.
	msg := replaceText(wrapper.Error(), below.Error(), placed.Error())

	var beside []error

	for _, branch := range branches {
		if !isNothing(branch) && isLeaf(branch) {
			beside = append(beside, branch)
		}
	}

	// The stand-in unwraps to the placed error and matches the wrapper,
	// because the wrapper still unwraps to the binding.
	return multierr.Replace(wrapper, placed, msg, beside), true
}

// mapWrapper applies f to each problem among branches, the errors that
// wrapper unwraps to. Wrapper is a wrapper that [fmt.Errorf] builds with
// several %w verbs, or an error of another type whose Unwrap method
// returns several errors. In a wrapper from [fmt.Errorf], [isLeaf] picks
// the sentinels, which f never sees. Every branch of an error of another
// type is a problem.
//
// When f reports a change, mapWrapper returns true and a stand-in for
// wrapper over the results and the sentinels. The message of the stand-in
// has the text of each changed branch replaced. Otherwise mapWrapper
// returns wrapper and false.
func mapWrapper(wrapper error, branches []error, f func(error) (error, bool)) (error, bool) {
	msg := wrapper.Error()
	mapped := slices.Clone(branches)
	wrapErrors := multierr.IsWrapErrors(wrapper)
	changed := false

	var swaps []textSwap

	for i, branch := range branches {
		if isNothing(branch) || (wrapErrors && isLeaf(branch)) {
			continue
		}

		m, ok := f(branch)
		if !ok {
			continue
		}

		if old, with := branch.Error(), m.Error(); old != "" && old != with {
			swaps = append(swaps, textSwap{old: old, with: with})
		}

		mapped[i], changed = m, true
	}

	if !changed {
		return wrapper, false
	}

	msg = swapTexts(msg, swaps)

	if !wrapErrors {
		// The stand-in of a wrapper of any other type reads as that wrapper
		// does, so it splits into the same children.
		return multierr.Rebranch(wrapper, mapped, msg), true
	}

	return multierr.Rewrap(wrapper, mapped, msg), true
}

// replaceText returns msg with old, the text of an error that msg holds,
// replaced by with. A message that holds old exactly once shows where that
// text stands, so replaceText returns any other message as it is.
func replaceText(msg, old, with string) string {
	if !placesText(msg, old) {
		return msg
	}

	return strings.Replace(msg, old, with, 1)
}

// textSwap pairs the text of an error with the text that replaces it.
type textSwap struct {
	old, with string
	// The offset of old in the message.
	at int
}

// swapTexts returns msg with the old text of each swap replaced by its
// new text. It takes the longest text first, and it replaces a text only
// when msg holds that text exactly once outside the texts it replaced
// before. So a text that also stands in a longer one, such as "bad" beside
// "bad item", still gets its new text.
//
// A call of [replaceText] for each swap searches and copies the whole
// message each time. For a long list of errors, that takes time that grows
// with the square of the length of the list. So swapTexts finds every text
// in one index of msg and builds the result in one pass.
func swapTexts(msg string, swaps []textSwap) string {
	if len(swaps) == 0 {
		return msg
	}

	// Swaps of one text find the same places, so one of them is enough.
	slices.SortStableFunc(swaps, func(a, b textSwap) int {
		return cmp.Or(cmp.Compare(len(b.old), len(a.old)), cmp.Compare(a.old, b.old))
	})

	swaps = slices.CompactFunc(swaps, func(a, b textSwap) bool { return a.old == b.old })

	index := suffixarray.New([]byte(msg))
	taken := make([]bool, len(msg))

	var placed []textSwap

	for _, s := range swaps {
		// Each text replaced before is at least as long as this one, so a
		// place that overlaps such a text starts or ends in it.
		free := slices.DeleteFunc(index.Lookup([]byte(s.old), -1), func(at int) bool {
			return taken[at] || taken[at+len(s.old)-1]
		})
		if len(free) != 1 {
			continue
		}

		s.at = free[0]
		placed = append(placed, s)

		for i := range len(s.old) {
			taken[s.at+i] = true
		}
	}

	slices.SortFunc(placed, func(a, b textSwap) int { return cmp.Compare(a.at, b.at) })

	var sb strings.Builder

	end := 0

	for _, s := range placed {
		sb.WriteString(msg[end:s.at])
		sb.WriteString(s.with)

		end = s.at + len(s.old)
	}

	sb.WriteString(msg[end:])

	return sb.String()
}

// placesText reports whether [replaceText] replaces old in msg.
func placesText(msg, old string) bool {
	return old != "" && strings.Count(msg, old) == 1
}

// readYAML returns err with each go-yaml error on its chain read as
// [binder.yamlProblem] reads it, and reports whether it read one. The walk
// stops at a binding, and it leaves each branch of a join to the binding
// of that branch. Each wrapper above a go-yaml error becomes a stand-in
// whose message is the message of the wrapper with the text of that error
// replaced. The heading of the binding cuts the text of the error below a
// wrapper out of the message of that wrapper. So the stand-in keeps that
// copy whole. The heading prints any other copy of the text of a go-yaml
// error in a join below a wrapper. A wrapper whose message holds such a
// copy becomes a stand-in too, and readYAML reports it as read.
func (b binder) readYAML(err error) (error, bool) {
	var texts []yamlText

	return b.readYAMLText(err, &texts)
}

// yamlText pairs the full text of a go-yaml error, which holds the excerpt
// that go-yaml draws, with the text that [binder.yamlProblem] reads it as.
type yamlText struct {
	full, read string
}

// replaceYAMLText returns msg with each occurrence of each full text in
// texts replaced by its read text. A message can hold the text of a
// go-yaml error more than once, as a wrapper that formats it with both %v
// and %w does. [replaceText] leaves such a message as it is. The full text
// of a go-yaml error at a token holds its excerpt, so that text does not
// match other text by accident.
func replaceYAMLText(msg string, texts []yamlText) string {
	for _, t := range texts {
		if t.full != "" {
			msg = strings.ReplaceAll(msg, t.full, t.read)
		}
	}

	return msg
}

// replaceOwnYAMLText returns msg with each full text of texts replaced by
// its read text, except in the last copy of link, the message of the error
// that msg wraps. The heading of the binding cuts that copy out of msg.
// Only the copies that the wrapper writes itself thus take the shorter
// text. An empty link does not leave any copy whole.
func replaceOwnYAMLText(msg, link string, texts []yamlText) string {
	i := strings.LastIndex(msg, link)
	if link == "" || i < 0 {
		return replaceYAMLText(msg, texts)
	}

	return replaceYAMLText(msg[:i], texts) + link + replaceYAMLText(msg[i+len(link):], texts)
}

// errorText returns the message of err, or "" for a nil err, such as a nil
// pointer of an error type.
func errorText(err error) string {
	if nilness.IsNil(err) {
		return ""
	}

	return err.Error()
}

// readYAMLText reads err as [binder.readYAML] does, and appends the text
// of each go-yaml error that it reads to texts.
func (b binder) readYAMLText(err error, texts *[]yamlText) (error, bool) {
	switch x := err.(type) { //nolint:errorlint // Walks the chain one node at a time.
	case nil, *SourceError:
		return err, false

	case *Error:
		if x == nil {
			return err, false
		}

		read, ok := b.readYAMLText(x.err, texts)
		if !ok {
			return err, false
		}

		// The copy keeps what the Error declared.
		c := *x
		c.err = read

		return &c, true

	case yaml.Error:
		if nilness.IsNil(x) {
			return err, false
		}

		read := b.yamlProblem(x)
		*texts = append(*texts, yamlText{full: x.Error(), read: read.Error()})

		return read, true

	case interface{ Unwrap() error }:
		below := x.Unwrap()
		held := len(*texts)

		read, ok := b.readYAMLText(below, texts)
		if !ok {
			// A join below binds each of its branches on its own. The
			// heading of the binding leaves out the text of the join. It
			// prints any other copy of a go-yaml text in the message.
			if len(*texts) == held {
				return err, false
			}

			msg := err.Error()

			// A wrapper that keeps its message does not count as read.
			// A wrapper above it then keeps the last copy of its text
			// whole even when that wrapper writes the text twice.
			own := replaceOwnYAMLText(msg, errorText(below), *texts)
			if own == msg {
				return err, false
			}

			return multierr.Replace(err, below, own, nil), true
		}

		msg := err.Error()
		if link := below.Error(); placesText(msg, link) {
			// The heading cuts the text of read out of the message, so the
			// stand-in keeps that copy whole.
			msg = replaceOwnYAMLText(replaceText(msg, link, read.Error()), read.Error(), *texts)
		} else {
			msg = replaceYAMLText(msg, *texts)
		}

		return multierr.Replace(err, read, msg, nil), true

	case interface{ Unwrap() []error }:
		branches := x.Unwrap()

		// Each branch of a join binds on its own.
		if multierr.IsJoin(err) {
			b.readJoinText(branches, texts)

			return err, false
		}

		// Unlike mapWrapper, the walk reads the sentinels too, because a
		// go-yaml error without a location reads as one.
		var (
			mapped []error
			msg    string
			whole  []bool
		)

		wrapErrors := multierr.IsWrapErrors(err)
		held := len(*texts)

		for i, branch := range branches {
			r, ok := b.readYAMLText(branch, texts)
			if !ok {
				continue
			}

			if mapped == nil {
				mapped, msg, whole = slices.Clone(branches), err.Error(), wholeBranches(len(branches))

				// A wrapper of a type of its own whose message is the
				// messages of its branches one per line is a join too. It
				// keeps its text as a join from errors.Join does. A
				// wrapper that fmt.Errorf builds takes the shorter text
				// whatever its message holds. The walk formats the message
				// only after a branch reads as a go-yaml error.
				if !wrapErrors && multierr.JoinMessage(msg, branches) {
					*texts = (*texts)[:held]
					b.readJoinText(branches, texts)

					return err, false
				}
			}

			// The message holds the read text of the branch only when
			// replaceText places it.
			whole[i] = placesText(msg, branch.Error())
			msg = replaceText(msg, branch.Error(), r.Error())
			mapped[i] = r
		}

		if mapped == nil {
			// No branch reads, but a join among them can hold a go-yaml
			// error. A wrapper that reads as a join keeps its text.
			if len(*texts) == held {
				return err, false
			}

			own := err.Error()
			if multierr.JoinMessage(own, branches) {
				return err, false
			}

			// A wrapper that keeps its message does not count as read, as
			// for a wrapper of one error.
			msg = replaceBranchesYAMLText(err, own, branches, wholeBranches(len(branches)), *texts)
			if msg == own {
				return err, false
			}

			mapped = slices.Clone(branches)
		} else {
			msg = replaceBranchesYAMLText(err, msg, mapped, whole, *texts)
		}

		if !wrapErrors {
			// The stand-in of a wrapper of any other type reads as that
			// wrapper does, so it splits into the same children.
			return multierr.Rebranch(err, mapped, msg), true
		}

		return multierr.Rewrap(err, mapped, msg), true

	default:
		return err, false
	}
}

// wholeBranches returns a report for n branches that each hold their text
// in the message of their wrapper, as [replaceBranchesYAMLText] takes it.
func wholeBranches(n int) []bool {
	whole := make([]bool, n)
	for i := range whole {
		whole[i] = true
	}

	return whole
}

// replaceBranchesYAMLText returns msg, the message of the stand-in for
// wrapper over branches, with each full text of texts replaced by its read
// text. The heading of the binding prints the message of a wrapper of a
// type of its own whole. It cuts the text of the one branch that a wrapper
// from [fmt.Errorf] links to, as [keepBranches] picks it, and prints the
// rest. So the copy of that branch keeps its text when whole reports that
// msg holds that copy. A wrapper from [fmt.Errorf] whose message lists its
// branches one per line reads as a join, so its stand-in keeps msg.
func replaceBranchesYAMLText(wrapper error, msg string, branches []error, whole []bool, texts []yamlText) string {
	if !multierr.IsWrapErrors(wrapper) {
		return replaceYAMLText(msg, texts)
	}

	if multierr.JoinMessage(msg, branches) {
		return msg
	}

	_, at := keepBranches(multierr.Rewrap(wrapper, branches, msg), branches)
	if at < 0 || !whole[at] {
		return replaceYAMLText(msg, texts)
	}

	return replaceOwnYAMLText(msg, errorText(branches[at]), texts)
}

// readJoinText appends to texts the text of each go-yaml error that
// branches, the branches of a join, hold. It leaves the branches as they
// are, because each binds on its own. A wrapper above the join that writes
// the message of the join thus takes the shorter text.
func (b binder) readJoinText(branches []error, texts *[]yamlText) {
	for _, branch := range branches {
		_, _ = b.readYAMLText(branch, texts) //nolint:errcheck // The walk reads the texts alone.
	}
}

// yamlProblem returns err, a go-yaml error, as b binds it. Its message is
// the message of err without the excerpt that go-yaml draws. Go-yaml
// copies document text into messages, so the message escapes each control
// character. A message about a token of a document spells each anchor name
// as that document does, so the text matches the text of a decode. The
// result seals that message as [yamlMessage] seals it, so [errors.As]
// still finds err. An err at a token that b holds binds at that token, by
// the `$` path that [Node.rejectionLocation] gives its node. An err at any
// other token does not carry a location, so it binds as any error without
// one does. A token of a parse that UnmarshalYAML ran is such a token.
func (b binder) yamlProblem(err yaml.Error) error {
	opts, ok := b.yamlLocation(err)

	msg := yamlMessage(err, escape.Control(err.GetMessage()))
	if !ok {
		return msg
	}

	return wrapUndeclared(msg, opts...)
}

// yamlLocation returns the options that locate err at its token, and
// reports false when b does not hold that token. A binder with a node
// reads the path from that node. A binder that routes reads it from the
// document that holds the token, and adds the position of the node of the
// token. The error then binds in that document even in a source of several
// documents. A binder that does not find a document at the line of the
// token locates the error at the token alone.
//
// An unmarshaler can take an error of the decoder out of its wrapper, and
// it can build a go-yaml error itself. So err tells how to read the "?" of
// the first key of a block mapping. The decoder puts it in the error that
// refuses the mapping, so yamlLocation reads it as
// [pathindex.Index.OfValues] does when [rejection.RefusesMapping] reports
// true. In any other error, it names the key. Go-yaml puts the same "?" in
// the error of the key. When that key is a mapping itself, the two errors
// look alike, and yamlLocation reads both as the error of the outer
// mapping.
func (b binder) yamlLocation(err yaml.Error) ([]ErrorOption, bool) {
	tk := err.GetToken()

	indexOf := func(n *Node) *pathindex.Index {
		index := n.doc.pathIndex()
		if rejection.RefusesMapping(err) {
			return index.OfValues()
		}

		return index
	}

	if b.node != nil {
		if !b.node.holdsToken(tk) {
			return nil, false
		}

		return b.node.rejectionLocation(indexOf(b.node), tk), true
	}

	if !b.src.holdsToken(tk) || tk.Position == nil {
		return nil, false
	}

	node := b.nodeAt(position.NewFromToken(tk).Line)
	if node == nil {
		return []ErrorOption{AtToken(tk)}, true
	}

	index := indexOf(node)
	opts := append([]ErrorOption{AtToken(index.OwnerToken(tk))}, node.rejectionLocation(index, tk)...)

	return opts, true
}

// isBound reports whether err is a [*SourceError] or wraps one without an
// [*Error] above it that adds a location, problems, or details. Such an
// Error binds anew around the binding.
func isBound(err error) bool {
	for cur := err; ; {
		switch x := cur.(type) { //nolint:errorlint // Walks the chain one node at a time.
		case *SourceError:
			return x != nil

		case *Error:
			if x == nil || x.hasLocation() || x.nests() {
				return false
			}

			cur = x.err

		case interface{ Unwrap() error }:
			cur = x.Unwrap()

		case interface{ Unwrap() []error }:
			_, cur = followBranches(cur, x.Unwrap())

		default:
			return false
		}
	}
}

// leadingBinding returns the binding that wrote the first line of the
// message of err, or nil. It follows the text each error writes, not the
// structure [isBound] reads, because an [*Error] leaves the errors below
// it out of its text.
func leadingBinding(err error) *SourceError {
	for cur := err; ; {
		switch x := cur.(type) { //nolint:errorlint // Walks the chain one node at a time.
		case *SourceError:
			lead := x.passedLead()
			if lead != nil {
				return lead
			}

			return x

		case *Error:
			if x == nil {
				return nil
			}

			cur = x.err

		case interface{ Unwrap() error }:
			cur = x.Unwrap()

		case interface{ Unwrap() []error }:
			branches := x.Unwrap()

			switch {
			case multierr.IsJoin(cur):
				cur = multierr.First(branches)

			case multierr.IsWrapErrors(cur):
				if multierr.JoinMessage(cur.Error(), branches) {
					cur = multierr.First(branches)

					continue
				}

				kept, next := followBranches(cur, branches)
				if next == nil && len(kept) > 0 {
					next = kept[0]
				}

				cur = next

			default:
				// A message that reads as a join starts with the message
				// of its first branch too, so one read of the message
				// covers both.
				lead := multierr.First(branches)
				if lead == nil || !strings.HasPrefix(cur.Error(), lead.Error()) {
					return nil
				}

				cur = lead
			}

		default:
			return nil
		}
	}
}

// passedLead returns the binding that wrote the first line of the message
// of e, for an e that does not write a position or a path. It finds the
// lead a single time, because a search per message walks each binding once
// per binding above it.
func (e *SourceError) passedLead() *SourceError {
	if e == nil {
		return nil
	}

	e.leadOnce.Do(func() {
		if e.locErr == nil && !e.adopted {
			return
		}

		if _, ok := e.ownPath(); ok {
			return
		}

		lead := leadingBinding(e.err)
		if lead != nil && (e.Name() == "" || sameSource(lead.origin(), e.origin()) || !holdsSource(e, e.origin())) {
			e.lead = lead
		}
	})

	return e.lead
}

// ownPath returns the path that e puts in front of the text it binds, from
// the anchor of the bound error. It returns false when e does not put a
// path there, as for an adopted binding whose text names its own path
// already.
func (e *SourceError) ownPath() (paths.Path, bool) {
	a := e.anchor()

	return a.path, a.hasPath
}

// keepsMessage reports whether [SourceError.Error] returns the message of
// e without a position, a name, or a document in front. Error does so when
// e did not resolve a location and either a lead names the source already
// or e does not have a place.
func (e *SourceError) keepsMessage() bool {
	if e.locErr == nil && !e.adopted {
		return false
	}

	return e.passedLead() != nil || e.place() == ""
}

// place returns what stands in front of the message of a binding that does
// not write a position, without the colon after it. It names the source,
// the first line of the document, and the document, and leaves out each
// part that e does not have. A name without the line reads "cafe.yaml:
// document 3".
func (e *SourceError) place() string {
	name, doc := e.label(), e.documentPlace()

	switch {
	case doc == "":
		return name
	case name == "":
		return doc
	case e.documentLine() != "":
		return name + ":" + doc
	default:
		return name + ": " + doc
	}
}

// documentPlace returns the document of e as the row of e names it, with
// the first line of the document in front, as "11: document 3". It reads
// "document 3" when e does not report the lines of its document, and ""
// when [SourceError.documentLabel] returns "".
func (e *SourceError) documentPlace() string {
	doc := e.documentLabel()

	first := e.documentLine()
	if first == "" {
		return doc
	}

	return first + ": " + doc
}

// documentLine returns the first line of the document of e, counted from
// 1, for an e that [SourceError.documentLabel] names a document for. It
// returns "" for any other e, and for one whose [SourceError.DocumentSpan]
// reports false.
func (e *SourceError) documentLine() string {
	if e.documentLabel() == "" {
		return ""
	}

	span, ok := e.DocumentSpan()
	if !ok {
		return ""
	}

	return oneBased(span.Start)
}

// suffixed returns s with a colon after it, or "" for an empty s.
func suffixed(s string) string {
	if s == "" {
		return ""
	}

	return s + ":"
}

// documentLabel returns "document 3" for an e without a position that is
// bound in the third document of a file of several. The label does not
// hold a line, and [SourceError.documentPlace] puts the first line of the
// document in front of it. The number counts every document of the file,
// as [Source.AllDocuments] does. A detached binding reads the label it
// kept.
func (e *SourceError) documentLabel() string {
	switch {
	case e.locErr == nil:
		return ""
	case e.keptDoc != nil:
		return e.keptDoc.label
	case e.node == nil:
		return ""
	default:
		return documentName(e.node)
	}
}

// documentName returns "document 3" for node in the third document of a
// file of several, or "" for node in a file of one document.
func documentName(node *Node) string {
	if len(node.source.documents()) < 2 {
		return ""
	}

	return "document " + oneBased(node.doc.index)
}

// holdsSource reports whether a child of e is bound to src. It looks
// through a child that binds a join to its branches, because such a child
// does not have text of its own.
func holdsSource(e *SourceError, src excerptSource) bool {
	for _, c := range e.below {
		joined := joinBinding(c.bound)
		if joined != nil {
			if holdsSource(joined, src) {
				return true
			}

			continue
		}

		if c.bound.origin() == src {
			return true
		}
	}

	return false
}

// anchor is the error along a cause chain that carries the location, and
// that location with every base above it joined in. A [*SourceError]
// resolved its location already, so its anchor holds the zero locus.
type anchor struct {
	err error
	locus
	// Whether err is a binding that a located [*Error] above it gave way
	// to, as [findAnchor] lets an Error give way.
	gaveWay bool
	// Whether err heads several problems, as a summary or a join below it
	// does. Each problem that does not carry a location takes the location
	// of err.
	heads bool
	// Whether err is an Error from [Rebase] that carries a location of
	// its own, or a Rebase lies between err and the error that the walk
	// began at.
	rebased bool
}

// anchorOf returns the located [*Error] or the [*SourceError] nearest the
// problem along the cause chain of err. A located Error above a binding
// whose location resolved gives way to that binding, because no source
// binds err yet. A [Rebase] without a located error below it anchors at
// its base, unless the chain below heads several problems.
func anchorOf(err error) anchor {
	a, _ := findAnchor(err, resolved)

	return a
}

// resolved reports whether the location of e resolved, with a position or
// in a Source with positions off.
func resolved(e *SourceError) bool {
	return e.locErr == nil || errors.Is(e.locErr, errPositionsOff)
}

// anchor returns the anchor of the error that e binds. A located [*Error]
// along it gives way to the binding below it only when e adopted that
// binding, as [newSourceError] decided when it bound e.
func (e *SourceError) anchor() anchor {
	var yields func(*SourceError) bool

	if e.adopted {
		yields = resolved
	}

	a, _ := findAnchor(e.err, yields)

	return a
}

// findAnchor returns the anchor of err and, when it does not find one,
// whether the chain heads separate problems. One walk answers both, so a
// chain of [Rebase] Errors reads the chain below each once.
//
// A located [*Error] gives way to the anchor of a located Error or a
// Rebase below it, unless it relocates the error, as
// [errorConfig.relocates] marks it. Even an Error from [Error.With] gives
// way to a located heading below a Rebase. The problems of that heading
// take the location of the heading, as [childBase.cross] passes it down.
// An Error with the mark of [replacing] or [relocating] does not give way
// to such a heading, as [errorConfig.crosses] marks it. Its location
// replaces the location of the heading for the problems too. The location
// nearest the problem thus wins whole. A located Error above a binding
// gives way to that binding when yields reports true for it, and a nil
// yields never gives way.
func findAnchor(err error, yields func(*SourceError) bool) (anchor, bool) {
	switch x := err.(type) { //nolint:errorlint // Walks the chain one node at a time.
	case *SourceError:
		if x == nil {
			return anchor{}, false
		}

		return anchor{err: x}, false

	case *Error:
		if x == nil {
			return anchor{}, false
		}

		heading := false

		if x.hasLocation() {
			var below anchor

			below, heading = findAnchor(x.err, yields)

			switch b := below.err.(type) { //nolint:errorlint // The anchor itself, found by the walk.
			case *Error:
				// A located Error below is nearer the problem, and so is a
				// Rebase that anchors at its base. Its location wins
				// whole, unless x relocates the error. A heading below a
				// Rebase gives its location to its problems, unless x
				// replaces it across the Rebase, as [childBase.cross]
				// passes it down. So the heading wins for its own line
				// too.
				if !x.relocates || (below.heads && below.rebased && !x.crosses) {
					if x.move != nil {
						below.locus = x.move.apply(below.locus)
					}

					return below, false
				}

				heading = below.heads

			case *SourceError:
				// A binding below that resolved its location in the source
				// that x binds in names the value at fault already, so the
				// location of x does not move it.
				if yields != nil && yields(b) {
					below.gaveWay = true

					return below, false
				}
			}
		}

		if x.hasLocation() {
			l := x.locus()
			if x.move != nil {
				l = x.move.apply(l)
			}

			return anchor{
				err:     x,
				locus:   l,
				heads:   heading || len(x.errors) > 0,
				rebased: x.move != nil,
			}, false
		}

		a, heading := findAnchor(x.err, yields)
		if a.err != nil {
			if x.move != nil {
				a.locus = x.move.apply(a.locus)
				a.rebased = true
			}

			return a, false
		}

		heading = heading || len(x.errors) > 0

		if x.move != nil && !x.move.movesOnly && !heading {
			return anchor{err: x, locus: x.move.at()}, false
		}

		return anchor{}, heading

	case interface{ Unwrap() error }:
		return findAnchor(x.Unwrap(), yields)

	case interface{ Unwrap() []error }:
		branches, next := followBranches(err, x.Unwrap())
		if next == nil {
			return anchor{}, len(branches) > 0
		}

		return findAnchor(next, yields)

	default:
		return anchor{}, false
	}
}

// boundLocus returns the location e resolved its position from, with every
// base inside e joined in and without a base from above. A binding that
// wraps another reports the one it wraps.
func boundLocus(e *SourceError) locus {
	found := e.anchor()

	if inner, ok := found.err.(*SourceError); ok { //nolint:errorlint // The anchor itself, found by the walk.
		return boundLocus(inner)
	}

	return found.locus
}

// newSourceError binds err to b and resolves its location. The binding
// holds err scoped, so its paths start at `$`. It takes the source of the
// node it resolved in, which is a layer in a merged document.
func newSourceError(err error, b binder) *SourceError {
	scoped := b.scoped(err)
	found := scoped.anchor

	e := &SourceError{err: scoped.err, source: b.src, node: b.node, locErr: errUnlocated}

	var (
		relocated []relocatedDetails
		// Whether the error that the binding locates carries a path.
		hasPath bool
	)

	switch a := found.err.(type) { //nolint:errorlint // The anchor itself, found by the walk.
	case *Error:
		l, translated := b.translate(found.locus)
		hasPath = l.hasPath
		e.loc, e.node, e.locErr = locate(b, l)

		// An unplaced binder resolves the path in the one document of an
		// empty source, but its binding does not stand in a document.
		if b.unplaced {
			e.node = nil
		}

		if e.node != nil {
			e.source = e.node.source
		}

		// The path of the error reads from the value the layers hold. The
		// binding reports it as the layer it bound in holds it, as a bind
		// through that layer reports it. A path that the binding
		// translated from the names of decoded data replaces those names
		// the same way.
		path := l.path
		if held := e.loc.held; held != nil {
			translated = translated || !held.Equal(path)
			path = *held
		}

		if translated {
			e.err = &Error{err: e.err, move: &move{base: path, movesOnly: true, replaces: true}}
		}

		// No error binds in a derived Source, which is not a file of
		// the caller. A derived layer takes the path as its text holds
		// it.
		relocated = e.relocateAll(path, l.hasPath)

	case *SourceError:
		// The error wraps a binding, so it takes over what the binding
		// resolved, and its message holds the binding's position.
		e.adopted = true
		e.source = a.source
		e.node = a.node
		e.kept, e.keptDoc = a.kept, a.keptDoc
		e.loc, e.locErr = a.loc, a.locErr
		e.rng, e.ranges = a.rng, a.ranges

		// The binding of a located Error is a binding of the source that
		// binds it, as when the Error does not give way. So is a binding
		// in the error that a located Error wraps.
		if found.gaveWay || b.rebinds {
			e.reattach(b)
		}
	}

	if !e.adopted {
		// An error with no location binds in the document that a derived
		// Source stands for, through each derived Source on the way.
		for r := e.source.relocation; r != nil; r = e.source.relocation {
			e.source, e.node = r.home.source, r.home
		}

		// No error binds in the text [mergeLayers] merged, which is not a
		// file of the caller. One that did not find a layer binds in the
		// layer the merged Source stands for.
		if home := e.source.layers.home(); home.source != nil {
			e.source, e.node = home.source, home.node
		}

		if e.locErr == nil {
			e.locErr = checkInRange(e.loc, e.source.lines)
		}

		// A Source with positions off keeps the node and the path of the
		// error but not its position.
		if e.locErr == nil && !e.source.ReportsPositions() {
			e.dropPosition(hasPath)
		}

		if e.locErr == nil {
			e.ranges = e.loc.highlight(e.source.lines)
			e.rng = excerpt.Cover(e.ranges, e.loc.pos)
		}
	}

	e.collect(err, b)

	e.addRelocatedDetails(relocated)

	return e
}

// dropPosition drops the position of e, whose location resolved in a
// Source with positions off. When the error that e binds does not carry a
// path, as hasPath reports, dropPosition gives it the path of the value
// that its position or its range points at. That path names the value at
// fault in place of the position. A position in a merged document takes
// the path that the value has in the layer that holds it. A position that
// does not point at a value leaves the error without a path.
func (e *SourceError) dropPosition(hasPath bool) {
	e.locErr = errPositionsOff

	if hasPath {
		return
	}

	var (
		path paths.Path
		ok   bool
	)

	if e.loc.at != nil {
		path, ok = *e.loc.at, true
	} else {
		path, ok = e.node.tokenPathAt(e.loc.pos)
	}

	if ok {
		e.err = &Error{err: e.err, move: &move{base: path, movesOnly: true, names: true}}
	}
}

// reattach binds e in the [Source] that the binding e adopted came from,
// for a binding that [Detach] detached. It does so when b binds in that
// Source, as [reattachable] reports it. The Source has the lines that the
// detached binding resolved its location in, so e keeps that location. It
// binds to the Node that [keptNode] finds, because a detached binding
// does not keep the Node it was bound to. [SourceError.collect] binds the
// bindings below it in the Source again too.
func (e *SourceError) reattach(b binder) {
	src := reattachable(e.kept, b)
	if src == nil {
		return
	}

	e.source, e.node = src, keptNode(src, e.keptDoc)
	e.kept, e.keptDoc = nil, nil
}

// reattachable returns the [Source] that k, what a detached binding kept,
// came from, when b binds in that Source as [Source.holds] reports it. It
// returns nil for a nil k, for a Source that the program dropped, and for
// any other Source.
func reattachable(k *keptSource, b binder) *Source {
	if k == nil {
		return nil
	}

	src := k.from.Value()
	if src == nil || !b.src.holds(src) {
		return nil
	}

	return src
}

// keptNode returns the [*Node] of src that doc names, for a binding that
// [Detach] detached from src. The Node sits at the path of the Node that
// the binding was bound to, in the document at the index that doc kept.
// When the path does not resolve there, the result is the root of that
// document. A binding outside every document keeps a nil doc, and the
// result for it is nil.
func keptNode(src *Source, doc *keptDocument) *Node {
	if doc == nil {
		return nil
	}

	docs := src.documents()
	if doc.index >= len(docs) {
		return nil
	}

	root := docs[doc.index]
	if doc.path.IsRoot() {
		return root
	}

	node, err := root.At(doc.path)
	if err != nil {
		return root
	}

	return node
}

// collect binds the children [walkChildren] finds below err and keeps the
// end of its chain. A [*SourceError] that ends the chain is a cause, not a
// problem, so its children join those of e, as [SourceError.adoptChildren]
// returns them.
func (e *SourceError) collect(err error, b binder) {
	e.end = walkChildren(err,
		func(x *SourceError, _ childBase) { e.below = append(e.below, e.adoptChildren(x, b)...) },
		func(n error, base childBase, detail bool) { e.addChild(n, b, base, detail) },
	)
}

// adoptChildren returns the children of x, the binding that ends the cause
// chain of e. When e binds in a Source and x is a binding that [Detach]
// detached from the Source that b binds in, x reads as a binding of that
// Source. The bindings below x that the same call of Detach detached from
// that Source then come back bound in it again, as a [reattacher] binds
// them. Every other child comes back as it is.
func (e *SourceError) adoptChildren(x *SourceError, b binder) []boundChild {
	if e.kept != nil {
		return x.below
	}

	src := reattachable(x.kept, b)
	if src == nil {
		return x.below
	}

	r := newReattacher(x.kept, src)
	below, _ := r.children(x.below)

	return below
}

// reattached returns x bound in the [Source] of b again when x is a
// binding that [Detach] detached from that Source, as [reattachable]
// reports it. The bindings below x that the same call of Detach detached
// from that Source come back bound in it too, as a [reattacher] binds
// them. Any other x comes back as it is.
func reattached(x *SourceError, b binder) *SourceError {
	src := reattachable(x.kept, b)
	if src == nil {
		return x
	}

	r := newReattacher(x.kept, src)
	c, _ := r.binding(x)

	return c
}

// reattacher binds bindings that one call of [Detach] detached from src in
// src again. The keptSource from stands for what that call kept of src.
// The reattacher copies each binding that it binds again and each binding
// with one of those below it. The reattacher thus does not change the
// detached error that holds them. It does not copy any other binding.
type reattacher struct {
	from *keptSource
	src  *Source
	// The copy of each binding that the walk met, or the binding itself
	// when it does not need a copy.
	done map[*SourceError]*SourceError
}

// newReattacher creates a new [reattacher] that binds in src the bindings
// that the call of [Detach] that kept from detached.
func newReattacher(from *keptSource, src *Source) *reattacher {
	return &reattacher{from: from, src: src, done: make(map[*SourceError]*SourceError)}
}

// binding returns the copy of x with x and each binding below it bound in
// src again, as [reattacher] describes, and whether x needed one. The copy
// keeps the location x resolved and the errors x wraps.
func (r *reattacher) binding(x *SourceError) (*SourceError, bool) {
	if c, ok := r.done[x]; ok {
		return c, c != x
	}

	below, heads := r.children(x.below)

	if x.kept != r.from && !heads {
		r.done[x] = x

		return x, false
	}

	c := &SourceError{
		err:     x.err,
		free:    x.free,
		locErr:  x.locErr,
		source:  x.source,
		node:    x.node,
		lead:    x.passedLead(),
		kept:    x.kept,
		keptDoc: x.keptDoc,
		loc:     x.loc,
		end:     x.end,
		ranges:  x.ranges,
		below:   below,
		rng:     x.rng,
		adopted: x.adopted,
	}

	// The lead of x stands for the lead of the copy, so the copy finds
	// none of its own.
	c.leadOnce.Do(func() {})

	if x.kept == r.from {
		c.source, c.node = r.src, keptNode(r.src, x.keptDoc)
		c.kept, c.keptDoc = nil, nil
	}

	r.done[x] = c

	return c, true
}

// children returns below, the children of a binding, with each bound child
// walked as [reattacher.binding] walks it, and whether the walk changed
// any of them.
func (r *reattacher) children(below []boundChild) ([]boundChild, bool) {
	var out []boundChild

	for i, child := range below {
		bound, changed := r.binding(child.bound)
		if changed && out == nil {
			out = slices.Clone(below)
		}

		if out != nil {
			out[i].bound = bound
		}
	}

	if out == nil {
		return below, false
	}

	return out, true
}

// addChild binds n as a detail or a problem of e. A child under a [Rebase]
// binds rebased at base, so its message and path carry the joined path as
// the message of the root does.
func (e *SourceError) addChild(n error, b binder, base childBase, detail bool) {
	// The base returns a binding as it is unless it marks the binding
	// invalid, so the child is a binding when n is one that does not gain
	// a mark. A binding that does not stand in a document binds here as
	// its error does.
	placed := placeable(n)
	read, changed := b.readYAML(placed)

	child := base.rebase(read, detail)
	if isNothing(child) {
		return
	}

	// A child in the error that a located Error wraps stands in that
	// error, and so does each error below it. A binding there that Detach
	// detached from the source of b binds in that source again.
	b.rebinds = b.rebinds || base.inLocated

	bound, ok := child.(*SourceError) //nolint:errorlint // The node itself, not a chain search.

	switch {
	case ok && b.rebinds:
		bound = reattached(bound, b)

	case !ok:
		bound = newSourceError(child, b)

		// A child that took over a binding of a document stands where that
		// binding does. Any other child keeps each go-yaml error as it
		// was, so a document that places the child reads the token of that
		// error.
		if b.unplaced && !bound.adopted {
			free := child
			if changed {
				free = base.rebase(placed, detail)
			}

			bound.holdFree(free)
		}
	}

	// A binding that takes its location from an Error never reports
	// errUnlocated, which only an error with no location gets.
	unbound := !ok && !bound.adopted
	located := unbound && !errors.Is(bound.locErr, errUnlocated)

	e.below = append(e.below, boundChild{bound: bound, detail: detail, located: located, unbound: unbound})
}

// heads reports whether e heads separate problems: whether a child of e is
// not a detail.
func (e *SourceError) heads() bool {
	return slices.ContainsFunc(e.below, func(c boundChild) bool { return !c.detail })
}

// headsAlone reports whether e heads separate problems and does not have a
// line of its own, such as the binding of a join. Each problem below such
// a binding that does not carry a location takes the location of the
// binding. The binding itself thus does not mark anything in an excerpt,
// even with a location.
func (e *SourceError) headsAlone() bool {
	return e.heads() && e.headline() == ""
}

// withMark returns a copy of e with mark applied to each of its problems, as
// [SourceError.markedBelow] applies it. The function mark puts d on an
// error. The error that [BindValue] bound gets the mark too, because a
// document places that error. The copy keeps the bindings below e, and with
// them the severity that [AsWarnings] or [AsErrors] marked there.
func (e *SourceError) withMark(d declaration, mark func(error) error) *SourceError {
	c := e.markedBelow(d, mark)

	if e.free != nil && e.heads() {
		c.free = mark(e.free)
	}

	return c
}

// markedBelow returns a copy of e with mark applied to each of its problems.
// A binding of one problem gets the mark on the error it binds, so it keeps
// its location, its text, and its children. A binding that heads several
// problems passes the mark to the binding of each problem. The mark does
// not reach a detail or a problem that stops d, as [declaration.on]
// describes.
//
// A binding that heads several problems keeps the error that [BindValue]
// bound without the mark. A mark on that error at each level doubles the
// time with each nested BindValue, so [SourceError.withMark] marks it only
// for the binding on top.
func (e *SourceError) markedBelow(d declaration, mark func(error) error) *SourceError {
	c := e.copied()

	if !e.heads() {
		c.err = mark(e.err)

		if e.free != nil {
			c.free = mark(e.free)
		}

		return c
	}

	c.below = slices.Clone(e.below)

	for i, child := range c.below {
		if !child.detail && d.on(child.bound) != undeclared {
			c.below[i].bound = child.bound.markedBelow(d, mark)
		}
	}

	return c
}

// Source returns the [*Source] the error is bound to. It returns nil for a
// binding that [Detach] detached, which does not keep a Source, and for a
// nil SourceError. [SourceError.Name] and [SourceError.FilePath] report
// the name and the file path of the Source for a live binding and a
// detached one alike.
func (e *SourceError) Source() *Source {
	if e == nil {
		return nil
	}

	return e.source
}

// Name returns the name of the [Source] the error was bound to, as
// [Source.Name] returns it. A binding that [Detach] detached returns the
// name its Source had. A nil SourceError returns an empty name.
func (e *SourceError) Name() string {
	if e == nil {
		return ""
	}

	return e.origin().Name()
}

// FilePath returns the file path of the [Source] the error was bound to,
// as [Source.FilePath] returns it. A binding that [Detach] detached
// returns the file path its Source had. A nil SourceError returns an empty
// file path.
func (e *SourceError) FilePath() string {
	if e == nil {
		return ""
	}

	return e.origin().FilePath()
}

// label returns the name of the source of e as messages show it. The label
// draws the name as [escape.Line] draws it, so a file name that holds a
// line feed takes one line.
func (e *SourceError) label() string {
	return escape.Line(e.Name())
}

// origin returns the text the excerpts of e show: its Source, or what a
// detached binding kept of one. Bindings with the same origin share an
// excerpt, and a child with the origin of its parent drops the name the
// row of the parent shows. It returns nil for a nil e.
func (e *SourceError) origin() excerptSource {
	switch {
	case e == nil:
		return nil
	case e.kept != nil:
		return e.kept
	default:
		return e.source
	}
}

// sameDocument reports whether a and b, two bindings of one source, are
// bound to one document, or whether neither is bound to a document. Each
// compares by the index of its document, as [SourceError.DocumentIndex]
// reports it. A binding that [Detach] detached thus shares a document with
// a live binding of the source it came from.
func sameDocument(a, b *SourceError) bool {
	ia, inA := a.DocumentIndex()
	ib, inB := b.DocumentIndex()

	return inA == inB && ia == ib
}

// Node returns the [*Node] the error is bound to and true, or nil and
// false for an error that is not bound to a Node. The Node is the one
// whose methods and validators produced the error or whose [Node.Bind]
// bound it, and an `@` path in the error resolves from it. [Source.Bind]
// binds to the root of the document the location falls in, and the error
// keeps that root when its location does not resolve there. A position
// or a range falls in the document whose [Node.Span] holds its line,
// whether or not that document parsed. A path falls in the one document
// of the source.
//
// Source.Bind does not bind an error to a Node when the error lacks a
// location, or when its position or range lies on a line outside every
// document. It does not bind an error with a path to a Node either when
// the source holds several documents or has a YAML syntax error.
//
// The parse binds a YAML syntax error to the root of the document whose
// span holds its location. When the location lies past the documents that
// the error fails, the error binds to the last of those documents that
// starts before it. The "---" of a quoted scalar that does not close lies
// there, on the header line of the next document. A syntax error that does
// not have a location in the source binds to the first document it fails.
//
// An error that wraps a binding keeps the Node of that binding. An error
// bound in a merged [Source] is bound to the Node of the layer its
// location resolved in. When it does not carry a location, it is bound to
// the Node of the layer [MergeAs] names, or else to the Node of the lowest
// layer.
//
// The error [BindValue] returns and each binding below it are not bound to
// a Node. A binding that [Detach] detached and a nil SourceError are not
// bound to a Node either.
func (e *SourceError) Node() (*Node, bool) {
	if e == nil || e.node == nil {
		return nil, false
	}

	return e.node, true
}

// Document returns the root [*Node] of the document the error is bound to
// and true, or nil and false where [SourceError.Node] reports false. The
// root is the [Node.Document] of the Node that SourceError.Node returns,
// the one [Source.AllDocuments] returns at the index of the document. The
// syntax error of the second document of three thus returns the root of
// that document, as a violation there does. [SourceError.DocumentIndex]
// reports the index of the document.
func (e *SourceError) Document() (*Node, bool) {
	node, ok := e.Node()
	if !ok {
		return nil, false
	}

	return node.Document(), true
}

// DocumentIndex returns the 0-indexed position within the file of the
// document the error is bound to and true, or 0 and false for a binding
// that is not in a document. It is the [Node.DocumentIndex] of the root
// that [SourceError.Document] returns. A binding that [Detach] detached
// reports the index of the document it was bound to, although
// SourceError.Document reports false for it.
//
// The message of a bound error counts documents from 1, as it counts
// lines, so "document 3" in [SourceError.Error] is the document at index
// 2. The line in front of that label is the first line of
// [SourceError.DocumentSpan]. A report that groups the problems of a file
// by document reads the index of each:
//
//	for problem := range niceyaml.Problems(err) {
//		if index, ok := problem.DocumentIndex(); ok {
//			byDocument[index] = append(byDocument[index], problem.Message())
//		}
//	}
func (e *SourceError) DocumentIndex() (int, bool) {
	if e != nil && e.keptDoc != nil {
		return e.keptDoc.index, true
	}

	doc, ok := e.Document()
	if !ok {
		return 0, false
	}

	return doc.DocumentIndex(), true
}

// DocumentSpan returns the lines of the document the error is bound to and
// true. It is the [Node.Span] of the root that [SourceError.Document]
// returns, so it covers the "---" line and the comments before the content
// of the document. A binding that [Detach] detached reports the span of
// the document it was bound to, as it reports its index.
//
// An error bound at the root of a document without a location, such as a
// document that no schema matches, does not have a position. A report that
// gives each problem a line reads the first line of the span for such an
// error, as [SourceError.Error] does in a file of several documents:
//
//	line := 0
//	if pos, ok := problem.Position(); ok {
//		line = pos.Line
//	} else if span, ok := problem.DocumentSpan(); ok {
//		line = span.Start
//	}
//
// DocumentSpan reports false where [SourceError.DocumentIndex] reports
// false. It also reports false for an error bound in a [Source] with
// positions off, as [WithPositions] sets them. The lines of such a Source
// do not name anything the user can find.
func (e *SourceError) DocumentSpan() (position.Span, bool) {
	if e != nil && e.keptDoc != nil {
		return e.keptDoc.span, e.keptDoc.spans
	}

	doc, ok := e.Document()
	if !ok || !e.source.ReportsPositions() {
		return position.Span{}, false
	}

	return doc.Span(), true
}

// Message returns the text of the bound error without its own position,
// document, or path in front. It is the message [NewError] or [Invalid]
// gave an [*Error], or the text of any other error as it is, with any text
// a wrapper such as [fmt.Errorf] added around it. [SourceError.Excerpt]
// annotates a location with it. A structured report reads
// [ErrorTree.Message] and [ErrorTree.Context] of each node that [Problems]
// yields instead, which hold the message and the text of the wrappers
// apart.
//
// The errors [SourceError.Error] lists below the message are not part of
// it, so the message of a summary is its heading alone. A binding of a
// join does not have a line of its own. Its message holds the message of
// each problem of the join, one per line, in the order of the join. A
// heading inside the join, such as a summary, adds its own message above
// the messages of its problems. A nil SourceError has an empty message.
//
// A binding that wraps another binding leaves out the location of the
// inner one, unless the inner one takes the location of a [Locate],
// [Invalid], or [Unchecked] result. So the binding of a wrapper from
// [fmt.Errorf] that adds "decode price:" to an error of [Node.DecodeAt]
// has the message "decode price: not found". A wrapper whose text does not
// hold the line of the inner binding, such as one that rewrites it, has
// the message of the inner binding. A wrapper around the binding of a join
// keeps its own text, because the join does not have a line.
//
// [Locate] describes when its result gives its location to the binding
// inside it. The binding of a Locate, [Invalid], or [Unchecked] result
// that does so keeps the path of the inner binding in its message, as in
// "$.license.owner: no owner". The message leaves that path out when the
// row of the result shows it and the message does not name a document. It
// names the document of the inner binding when the result is not bound to
// that same document, as in "document 2: no owner". For an inner binding
// of another source, the message holds the line of that binding without
// the "warning:" label, as in "inc.yaml:1:6: $.key: bad key".
func (e *SourceError) Message() string {
	return e.text()
}

// Path returns the [paths.Path] the bound error is about and true, or the
// zero Path and false when it does not carry one. It is the path that
// [Error.Path] reports for the [*Error] that gave the binding its
// location. An `@` path gets the [Node.Path] of the [Node] that bound it
// in front, so the result starts at `$`. An error written as `@.price` and
// bound through the Node at `$.items[1]` reports `$.items[1].price`.
//
// The Decoding section of the package documentation lists the rejections
// of the go-yaml decoder that report the path where the document writes
// the value. That path might lie outside the scope of the Node, as the
// Scoped Nodes section describes. An error that binds at a range or a
// position beside its path reports that path, resolved or not. An error
// that binds at a range or a position without a path, in a [Source] with
// positions off as [WithPositions] sets them, reports the path of the
// value there. A binding that wraps another reports the path of the one it
// wraps, and a nil SourceError does not have a path.
func (e *SourceError) Path() (paths.Path, bool) {
	if e == nil {
		return paths.Path{}, false
	}

	l := boundLocus(e)

	return l.path, l.hasPath
}

// Unwrap returns the error the [SourceError] binds. A nil SourceError
// unwraps to nil, so a caller can safely walk a chain that holds one.
func (e *SourceError) Unwrap() error {
	if e == nil {
		return nil
	}

	return e.err
}

// Error returns the message of the bound error with its resolved position
// in front. The message reads "name:line:col: $.path: msg" when the error
// carries a path, and "name:line:col: msg" when it does not. The name is
// [Source.Name], and the message of a source without a name starts with
// "line:col:". An error without a position reads "name: msg". In a source
// that holds several documents, such an error names its document behind
// the name, counted from 1 among [Source.AllDocuments]. The first line of
// [SourceError.DocumentSpan] stands between the name and the document, as
// "name:11: document 3: msg". The error does not point at a place inside
// the document, so the line does not have a column. In a [Source] with
// positions off, the message leaves the line out, as in "name: document 3:
// msg".
//
// The text a wrapper added to the bound error sits behind the path. A
// binding that wraps another binding reads the same way. Its line takes
// the position and the path of the inner binding, and the text of the
// wrapper follows them. The line thus reads
// "cfg.yaml:4:3: $.price: decode price: not found" for a wrapper that adds
// "decode price:". A first line that a wrapper rewrote around a binding of
// the same source does not gain a second position.
//
// The message holds one line per problem and leaves out the details. A
// heading is a summary, a join, or a wrapper around either. It lists the
// problems it heads below its own line in the order of their positions, at
// most [ErrorListLimit] of them, with a last line that counts the rest:
//
//	cafe.yaml: 2 schema violations
//	cafe.yaml:6:8: $.spec.sla: string does not match pattern
//	cafe.yaml:22:11: $.spec.hours.days: expected "array", got "string"
//
// Each problem of a join that does not carry a location takes the location
// that [Invalid], [Unchecked], or [Locate] gives the join. The join thus
// does not have a line of its own, even with a location. Any other error
// that unwraps to several errors keeps its own message. Each branch
// follows as a line unless that message holds its text already, as a
// message that lists the texts of its branches does. A branch located from
// an [*Error] follows either way, because its line names a position the
// message lacks.
//
// The name, each path, and the text of a decode rejection reach the
// message with their control characters drawn or escaped. Error does not
// change a message the caller wrote. The message does not hold source
// lines, so it remains short in a log. Error builds the message on its
// first call and returns the same message on every later call. A nil
// SourceError has an empty message.
func (e *SourceError) Error() string {
	return e.texts().msg
}

// headline returns the line of e itself, without the errors below it, as
// the label of the node that [NewErrorTree] gives e. It is empty for a
// binding that does not have text of its own.
func (e *SourceError) headline() string {
	return e.texts().head
}

// headRow returns the line of e itself in parts, the row that
// [NewErrorTree] gives the node of e. It is zero for a binding that does
// not have text of its own.
func (e *SourceError) headRow() ErrorRow {
	return e.texts().row
}

// texts returns the texts of e, which it builds the first time a caller
// asks for them. It returns empty texts for a nil e.
func (e *SourceError) texts() boundTexts {
	if e == nil {
		return boundTexts{}
	}

	e.builtOnce.Do(func() { e.built = e.buildTexts() })

	return e.built
}

// buildTexts builds the texts of e, with the problems it heads listed
// under its own line. Its line drops the text of the errors that the chain
// end shows, unless a wrapper rewrote that text. The line keeps a
// rewritten text as the wrapper wrote it.
func (e *SourceError) buildTexts() boundTexts {
	var (
		t    boundTexts
		full string
		cut  = true
	)

	// The scoped error, not the chain end, says whether e binds a join. A
	// join reads its message only when it lists nothing, because its list
	// stands in for it and a read of it builds every join below again.
	_, _, joined := joinBranches(e.err)
	if joined {
		t.held = e.end.branches
	} else {
		full = e.err.Error()
		t.own, t.shown, t.held, cut = e.end.cut(full)
	}

	if cut && e.heads() {
		t.entries, t.count = e.list(t.shown)
	}

	// An adopted binding writes its line as the binding it adopted writes
	// one, with the text of the wrapper in its message, when the wrapper
	// keeps that line. Any other adopted binding keeps the text of its
	// wrapper as it is.
	t.rows = e

	switch {
	case e.adopted:
		t.rows = nil

		if cut && !joined {
			inner := e.inner()
			t.rows, t.wrapped = wrapLine(t.own, inner, inner.text())
			t.wraps = t.rows != nil
		}

	case cut && !joined:
		// A located Error above a binding that it does not give way to
		// gives that binding its location. When both name one source, the
		// line of e then holds the line of the binding without the name of
		// that source. It also leaves out what the row of e shows already.
		// The line of a binding of another source keeps its name and its
		// position, and leaves out the "warning:" label, which the row of
		// e shows.
		inner, ok := e.end.err.(*SourceError) //nolint:errorlint // The end of the chain, found by the walk.

		var (
			shown    string
			rewrites bool
		)

		switch {
		case !ok:
		case sameSource(inner.origin(), e.origin()):
			shown, rewrites = inner.unnamedLine(e, inner.text()), true
		case inner.labels():
			shown, rewrites = inner.unlabeledLine(inner.text()), true
		}

		if rewrites {
			rows, msg := wrapLine(t.own, inner, shown)
			t.wrapped, t.wraps = msg, rows != nil
		}
	}

	// No error below e reaches the list, so the text stands as it is.
	if t.count == 0 {
		if joined {
			full = e.err.Error()
		}

		if t.own == "" {
			t.own = full
		}

		if t.wraps {
			t.setRow(t.rows.lineAs(t.wrapped, e.isWarning()))

			t.msg = t.head

			return t
		}

		pathed := e.pather(e.warns())
		t.setRow(e.located(pathed(t.own)))

		t.msg = e.located(pathed(full)).String()

		return t
	}

	lines := make([]string, 0, len(t.entries)+2)

	// A heading without text of its own does not add a line, even with a
	// location. Each problem below it that does not carry a location takes
	// that location and names it.
	switch {
	case t.wraps:
		t.setRow(t.rows.lineAs(t.wrapped, e.isWarning()))

		lines = append(lines, t.head)

	case t.own != "":
		t.setRow(e.line(t.own))

		lines = append(lines, t.head)
	}

	lines = append(lines, t.entries...)

	if more := t.count - len(t.entries); more > 0 {
		lines = append(lines, e.more(more))
	}

	t.msg = strings.Join(lines, "\n")

	return t
}

// setRow sets the line of the binding to row: row in parts, its text, and
// its text without the location.
func (t *boundTexts) setRow(row ErrorRow) {
	t.row = row
	t.head = row.String()

	row.Location = ""
	t.own = row.String()
}

// line returns msg as the line of e above the problems it lists, with the
// "warning:" label when [SourceError.warns] reports it. Each problem below
// shows its own line, so msg holds the line of the lead of e only when a
// wrapper rewrote the text of the problems. When e has a lead and msg does
// not hold its line, the line names the place of e, as the line of each
// problem names its own. Otherwise the line reads as [SourceError.lineAs]
// writes it.
func (e *SourceError) line(msg string) ErrorRow {
	row := e.pather(e.warns())(msg)

	lead := e.passedLead()
	if lead != nil && !holdsLine(msg, lead) {
		row.Location = e.place()

		return row
	}

	return e.located(row)
}

// holdsLine reports whether text holds the line of x. It reports false
// for a binding that does not have a line of its own, such as that of a
// join.
func holdsLine(text string, x *SourceError) bool {
	head := x.headline()

	return head != "" && strings.Contains(text, head)
}

// lineAs returns msg as the line of e, with the "warning:" label when
// warns is true. The line holds msg behind the path and the label that
// [SourceError.pather] puts in front, and the position or the place of e
// in front of those. A binding that writes its line as the binding it
// adopted writes one passes its own severity, because the line holds its
// own message.
func (e *SourceError) lineAs(msg string, warns bool) ErrorRow {
	return e.located(e.pather(warns)(msg))
}

// pather returns a function that makes a row of a message, with the path
// that [SourceError.ownPath] returns, if it returns one, and the
// "warning:" label when warns is true. The row does not have a location.
// The label sits between the position and the path, where compilers put
// it, so editors and problem matchers read it. Finding the path takes a
// walk of the chain, so pather finds it one time, and the function it
// returns reuses it for every message.
func (e *SourceError) pather(warns bool) func(string) ErrorRow {
	path, hasPath := e.ownPath()

	var row ErrorRow

	if hasPath {
		row.Path = path.String()
	}

	if warns {
		row.Severity = warningSeverity
	}

	return func(msg string) ErrorRow {
		out := row
		out.Text = msg

		return out
	}
}

// warningSeverity is the severity that the row of a warning shows, as
// [ErrorRow.Severity] holds it.
const warningSeverity = "warning"

// inner returns the binding that e adopted, or nil for a binding that did
// not adopt one.
func (e *SourceError) inner() *SourceError {
	if !e.adopted {
		return nil
	}

	inner, ok := e.anchor().err.(*SourceError) //nolint:errorlint // The anchor itself, found by the walk.
	if !ok {
		return nil
	}

	return inner
}

// innermost follows the bindings that e adopted, each inside the last, and
// returns the first one that did not adopt a binding. It returns e when e
// did not adopt one. The message of the result leaves out the text of
// every wrapper on the way. A wrapped copy of a binding thus has the
// message of that binding, however many times a source bound the wrapper.
func (e *SourceError) innermost() *SourceError {
	for inner := e.inner(); inner != nil; inner = e.inner() {
		e = inner
	}

	return e
}

// wrapLine returns the rows and the message of a wrapper around inner, as
// [boundTexts] holds them, when own holds the line of inner once. Own is
// the text of the wrapper without the part that the children show. The
// message is own with msg in place of that line. So the text
// "decode price: cfg.yaml:4:3: $.price: not found" with the message of
// inner as msg has the message "decode price: not found". The function
// returns nil for a wrapper that rewrote the line of inner. It returns nil
// for an inner that does not have a line of its own too, such as the
// binding of a join.
func wrapLine(own string, inner *SourceError, msg string) (*SourceError, string) {
	if inner == nil {
		return nil, ""
	}

	t := inner.texts()
	if t.rows == nil || t.head == "" || strings.Count(own, t.head) != 1 {
		return nil, ""
	}

	before, after, _ := strings.Cut(own, t.head)

	return t.rows, strings.TrimRightFunc(before+msg+after, unicode.IsSpace)
}

// unnamedLine returns the line of e with the message msg, without the name
// of its source and without the "warning:" label. Outer is a binding of
// the same source that gives e its location. It writes this line behind
// that location with the [SourceError.text] of e as msg, as [Locate]
// describes. The line leaves out the document of e when outer is bound to
// that same document, because the location of outer names it already. The
// line leaves out the path of e when the row of outer shows that path and
// the line does not name a document. A document label sets the two paths
// apart, so the line keeps the path behind it.
func (e *SourceError) unnamedLine(outer *SourceError, msg string) string {
	rows := e.lineRows()

	var document string

	if !sameDocument(e, outer) {
		document = e.documentLabel()
	}

	path, hasPath := rows.ownPath()
	if hasPath {
		shown, shows := outer.ownPath()
		if !shows || !shown.Equal(path) || document != "" {
			msg = withPath(path, msg)
		}
	}

	return prefix(suffixed(document), msg)
}

// unlabeledLine returns the line of e with the message msg, without the
// "warning:" label. The binding of a [Locate] result in another source
// writes this line behind the location that it gives e, with the
// [SourceError.text] of e as msg. The row of that binding shows the
// severity, so the line leaves the label out.
func (e *SourceError) unlabeledLine(msg string) string {
	return e.lineRows().lineAs(msg, false).String()
}

// lineRows returns the binding whose position and path stand in front of
// the message in a line of e, as [SourceError.unnamedLine] and
// [SourceError.unlabeledLine] write that line. When the line of e holds
// the message of a binding below it, the result is the rows of e, as
// [boundTexts] holds them. A wrapper that rewrote the line of the binding
// that e adopted is context, so the result is the rows of that binding.
// The binding of a join does not have a line, so a binding that adopted
// one keeps its own rows. So does every other binding.
func (e *SourceError) lineRows() *SourceError {
	for {
		t := e.texts()
		if t.wraps {
			return t.rows
		}

		inner := e.inner()
		if t.rows != nil || inner == nil || joinBinding(inner) != nil {
			return e
		}

		e = inner
	}
}

// labels reports whether the line of e carries the "warning:" label. A
// line that holds the message of a binding below e in place of its line
// takes the label as [SourceError.isWarning] reports it. Any other line
// takes it as [SourceError.warns] reports it. A binding that adopted a
// warning thus labels its line too, although warns reports false for it.
func (e *SourceError) labels() bool {
	if e.texts().wraps {
		return e.isWarning()
	}

	return e.warns()
}

// warns reports whether e binds one problem that is a warning, so a line
// that keeps the text of its wrapper carries the "warning:" label. A
// heading does not take the label, and neither does a binding that adopted
// a warning and keeps the text of its wrapper, which holds the label
// already. A line that holds the message of a binding below e in place of
// its line takes the label of e instead, as [SourceError.isWarning]
// reports it.
func (e *SourceError) warns() bool {
	if e.heads() || !isWarning(e.err) {
		return false
	}

	inner := e.inner()

	return inner == nil || !inner.warns()
}

// bare reports whether e has neither a message nor a position, so it does
// not add a line to the list of the binding above it. The line of an
// adopted binding that keeps the text of its wrapper holds the position
// the wrapper wrote, if any.
func (e *SourceError) bare() bool {
	t := e.texts()

	return t.count == 0 && t.own == "" && (e.locErr != nil || (e.adopted && t.rows == nil))
}

// more returns the line that ends a list that leaves n errors out. It
// names the source of e, as every other line of the list names its own.
func (e *SourceError) more(n int) string {
	rest := "and " + strconv.Itoa(n) + " more"

	name := e.label()
	if name == "" {
		return rest
	}

	return name + ": " + rest
}

// withPath returns msg behind p, as "$.path: msg", or p and a colon alone
// for an empty msg.
func withPath(p paths.Path, msg string) string {
	return prefix(p.String()+":", msg)
}

// located returns row with the position, or the place, of e as its
// location, by the rules [SourceError.Error] documents.
func (e *SourceError) located(row ErrorRow) ErrorRow {
	switch {
	case e.locErr == nil && !e.adopted:
		row.Location = formatPosition(e.label(), e.loc.pos)

	case e.keepsMessage():
		row.Location = ""

	default:
		row.Location = e.place()
	}

	return row
}

// list returns the lines [SourceError.Error] lists below the line of e,
// [ErrorListLimit] at most, and the count of the whole list. It reads as
// the rows [ErrorTree.Problems] yields, with each heading above its own.
func (e *SourceError) list(shown int) ([]string, int) {
	var (
		entries []string
		count   int
	)

	add := func(lines ...string) {
		count += len(lines)
		entries = append(entries, lines[:min(len(lines), ErrorListLimit-len(entries))]...)
	}

	for _, child := range e.ordered(shown) {
		t := child.texts()

		switch {
		case child.bare():
			continue

		case t.count == 0:
			add(t.msg)

			continue
		}

		if t.head != "" {
			add(t.head)
		}

		add(t.entries...)

		count += t.count - len(t.entries)
	}

	return entries, count
}

// ordered returns the problems e heads in [NewErrorTree] order, minus the
// last shown ones e did not locate, because the text of e holds them. An
// unbound child among those gives the problems below it in its place.
func (e *SourceError) ordered(shown int) []*SourceError {
	held := len(e.below) - shown

	var listed []*SourceError

	for i, c := range e.below {
		switch {
		case c.detail:
			continue

		case i < held || c.located:
			listed = append(listed, c.bound)

		case c.unbound:
			// A child that lists nothing under its own line does not give
			// a line here, and neither does one that a wrapper rewrote.
			if t := c.bound.texts(); t.count > 0 {
				listed = append(listed, c.bound.ordered(t.held)...)
			}
		}
	}

	children := make([]boundChild, 0, len(listed))
	for _, bound := range listed {
		children = append(children, boundChild{bound: bound})
	}

	// A detail is not a problem, and the order numbers each source where
	// it first appears among the problems alone.
	kids := slices.DeleteFunc(flatten(nil, children, e, false, false), func(kid positioned) bool {
		return kid.detail || kid.underDetail
	})

	kids = arrange(kids)

	out := make([]*SourceError, 0, len(kids))
	for i := range kids {
		out = append(out, kids[i].bound)
	}

	return out
}

// formatPosition returns pos as "name:line:col", the format editors and
// build tools read, or "line:col" when name is empty.
func formatPosition(name string, pos position.Position) string {
	if name == "" {
		return pos.OneBased()
	}

	return name + ":" + pos.OneBased()
}

// oneBased returns the decimal text of n + 1. It prints [math.MaxInt] + 1
// through a uint64, because the sum wraps to a negative int.
func oneBased(n int) string {
	if n == math.MaxInt {
		return strconv.FormatUint(uint64(n)+1, 10)
	}

	return strconv.Itoa(n + 1)
}

// prefix returns p and msg separated by a space, or the other one alone
// when either is empty.
func prefix(p, msg string) string {
	if p == "" || msg == "" {
		return p + msg
	}

	return p + " " + msg
}

// isNothing reports whether err is nil or a nil [*Error] or [*SourceError]
// pointer, which does not carry a message or a location.
func isNothing(err error) bool {
	switch x := err.(type) { //nolint:errorlint // The node itself, not a chain search.
	case nil:
		return true
	case *Error:
		return x == nil
	case *SourceError:
		return x == nil
	default:
		return false
	}
}

// text returns the text that the excerpt annotates e with, which
// [SourceError.Message] returns. The caret marks the location, so the text
// leaves out the position and the path. An adopted binding that keeps the
// text of its wrapper as it is has the message of the binding it adopted,
// unless that binding is the binding of a join. A join does not have a
// line of its own, so the text of the wrapper is the message then. The
// binding of a join itself has the lines that [SourceError.joinText]
// builds.
func (e *SourceError) text() string {
	for e != nil {
		t := e.texts()
		if t.wraps {
			return t.wrapped
		}

		inner := e.inner()
		if t.rows != nil || inner == nil || joinBinding(inner) != nil {
			break
		}

		e = inner
	}

	if e == nil {
		return ""
	}

	if msg := e.joinText(); msg != "" {
		return msg
	}

	return bareMessage(e.err, e.end)
}

// problemMessage returns the message of the problem that e binds, as
// [ErrorTree.Message] reports it. That message is the message of e without
// the text of each wrapper above the innermost [*Error] or binding that e
// binds. A binding that reads as the binding of a join does not have a
// message.
//
// A located [*Error] that keeps its location above a binding is the
// problem. Its message holds the line of that binding as
// [SourceError.Message] describes, with the message of the problem of that
// binding in place of its text. The message thus leaves out the text of
// each wrapper that the binding binds, as it leaves out the text of a
// wrapper above the binding. A binding without a message gives the located
// Error an empty message too.
func (e *SourceError) problemMessage() string {
	if e == nil || joinBinding(e) != nil {
		return ""
	}

	wrappers, core := problemOf(e.err)
	inner := asBinding(core)

	switch {
	case inner != nil && e.adopted:
		return inner.problemMessage()

	case inner != nil:
		return e.lineBelow(inner)

	case len(wrappers) > 0:
		return ownMessage(core)

	default:
		return e.text()
	}
}

// lineBelow returns the line of inner as e writes it behind the location
// that it gives inner, with the message of the problem of inner in place
// of the text of inner. The binding inner stands below a located [*Error]
// that e binds, and e did not adopt it. The line is empty when inner does
// not have such a message, as a binding of a wrapper around a join does
// not.
//
// When inner and e name one source, the line reads as
// [SourceError.unnamedLine] writes it. Otherwise it reads as
// [SourceError.unlabeledLine] writes it. A wrapper between e and inner
// does not change the line, whether or not its text holds the line of
// inner.
func (e *SourceError) lineBelow(inner *SourceError) string {
	msg := inner.problemMessage()

	switch {
	case msg == "":
		return ""

	case sameSource(inner.origin(), e.origin()):
		return inner.unnamedLine(e, msg)

	default:
		return inner.unlabeledLine(msg)
	}
}

// problemLine returns the line of e with the message of its problem, as
// [SourceError.problemMessage] returns it, in place of the text that the
// line holds. It is empty for a binding without such a message. The line
// reads as [SourceError.unlabeledLine] writes it, so it leaves out the
// "warning:" label. The node of a located [*Error] that no source bound
// has this line as its message, and reports the severity beside it.
func (e *SourceError) problemLine() string {
	msg := e.problemMessage()
	if msg == "" {
		return ""
	}

	return e.unlabeledLine(msg)
}

// wrapperText returns the text that the wrappers above the problem that e
// binds wrote around its message, as [SourceError.problemMessage] finds
// that problem. The wrappers are those that e binds and those that the
// binding at the end of them binds. That binding is the one that e
// adopted, or the one below a located [*Error] that keeps its location.
func (e *SourceError) wrapperText() wrapperText {
	if e == nil || joinBinding(e) != nil {
		return wrapperText{}
	}

	wrappers, core := problemOf(e.err)

	// The binding at the end holds the wrappers below the ones e binds.
	return asBinding(core).wrapperText().around(wrappers)
}

// joinText returns the text of each binding that [SourceError.Error] lists
// for e, one per line, in the order of the join and without the limit of
// [ErrorListLimit]. It does so for an e that reads as the binding of a
// join, as [joinBinding] finds it. Each line leaves out the location of
// its binding, as [SourceError.text] does. The binding of a join thus
// reads the same whether a [Node] bound its problems before the join or
// not. It returns "" for any other e, and for a join whose problems do not
// have text.
func (e *SourceError) joinText() string {
	if joinBinding(e) != e {
		return ""
	}

	return strings.Join(e.listedTexts(nil, 0), "\n")
}

// listedTexts returns lines with the text of each binding that
// [SourceError.Error] lists below the line of e appended, in the order of
// the children of e. It leaves out the last shown children that e did not
// locate, as [SourceError.ordered] does. An unbound child among those adds
// the texts of the bindings it lists in its place. A child that heads
// problems adds its own text, when it has any, and then the texts of the
// bindings it lists. A child that binds a join adds the texts of the
// bindings the join lists.
func (e *SourceError) listedTexts(lines []string, shown int) []string {
	held := len(e.below) - shown

	for i, c := range e.below {
		switch {
		case c.detail:
			continue

		case i < held || c.located:
			joined := joinBinding(c.bound)
			if joined != nil {
				lines = joined.listedTexts(lines, 0)

				continue
			}

			if msg := c.bound.text(); msg != "" {
				lines = append(lines, msg)
			}

			if t := c.bound.texts(); t.count > 0 {
				lines = c.bound.listedTexts(lines, t.shown)
			}

		case c.unbound:
			if t := c.bound.texts(); t.count > 0 {
				lines = c.bound.listedTexts(lines, t.held)
			}
		}
	}

	return lines
}

// bareMessage returns the message of err without the part that end removes
// for the errors below it. When the whole message is such a part, as for a
// join, bareMessage returns the whole message.
func bareMessage(err error, end chainEnd) string {
	msg := err.Error()
	if own, _, _, _ := end.cut(msg); own != "" {
		return own
	}

	return msg
}

// all yields e and every binding below it in depth-first order, and
// reports whether the caller wants more. It yields each binding once,
// however many times the tree reaches it. A nil e does not yield anything.
func (e *SourceError) all(seen map[*SourceError]bool, yield func(*SourceError) bool) bool {
	if e == nil || seen[e] {
		return true
	}

	seen[e] = true

	if !yield(e) {
		return false
	}

	for _, c := range e.below {
		if !c.bound.all(seen, yield) {
			return false
		}
	}

	return true
}

// Bindings returns an iterator over each [*SourceError] that the wrappers
// and joins around err lead to, in depth-first order. The outermost comes
// first, and each branch of an [errors.Join] follows the one before it. It
// does not look below a binding, so each binding comes as one unit, with
// one exception. A binding of an [errors.Join] whose branches are all
// bindings gives its place to those bindings, when it is not bound to a
// document. [Source.ValidateDocuments] and [Source.File] return such a
// binding for a file in which several documents fail, so the iterator
// yields the binding of each document, in file order. A caller that
// renders each binding on its own, such as one section per document of a
// file, walks it:
//
//	for bound := range niceyaml.Bindings(err) {
//		fmt.Println(niceyaml.FormatError(bound))
//	}
//
// The iterator does not yield a binding for a nil err.
func Bindings(err error) iter.Seq[*SourceError] {
	return func(yield func(*SourceError) bool) {
		for x := range outerBindings(err) {
			if !x.eachPart(yield) {
				return
			}
		}
	}
}

// eachPart yields e, or the part each binding below e yields when e joins
// bindings, as [SourceError.joinsBindings] reports. It reports whether
// yield wanted more.
func (e *SourceError) eachPart(yield func(*SourceError) bool) bool {
	if !e.joinsBindings() {
		return yield(e)
	}

	for _, c := range e.below {
		if !c.bound.eachPart(yield) {
			return false
		}
	}

	return true
}

// joinsBindings reports whether e binds a join whose branches are all
// bindings, and is not bound to a document. Such a binding does not have a
// line of its own and heads the binding of each branch, which it did not
// bind itself. The binding of a join of the errors of several documents is
// one. It reads the error e binds rather than the texts of e, because the
// texts of e read it.
func (e *SourceError) joinsBindings() bool {
	if _, _, joined := joinBranches(e.err); !joined || len(e.below) == 0 {
		return false
	}

	if _, ok := e.DocumentIndex(); ok {
		return false
	}

	return !slices.ContainsFunc(e.below, func(c boundChild) bool {
		return c.detail || c.unbound
	})
}

// outerBindings returns an iterator over each [*SourceError] that the
// wrappers and joins around err lead to, in depth-first order. Unlike
// [Bindings], it does not look below any binding, so each binding comes as
// one unit.
func outerBindings(err error) iter.Seq[*SourceError] {
	return func(yield func(*SourceError) bool) {
		for below := range errorsBelow(err) {
			x, ok := below.(*SourceError) //nolint:errorlint // The node itself, not a chain search.
			if ok && !yield(x) {
				return
			}
		}
	}
}

// errorsBelow returns an iterator over err and every error below it, in
// depth-first order, including the details [Error.Unwrap] leaves out. It
// stops at a [*SourceError], which holds its own children.
func errorsBelow(err error) iter.Seq[error] {
	return func(yield func(error) bool) {
		eachBelow(err, yield)
	}
}

// eachBelow yields what [errorsBelow] yields and reports whether yield
// wanted more. It passes yield down, because nested iterators take time
// quadratic in the depth of a chain of joins.
func eachBelow(err error, yield func(error) bool) bool {
	if isNothing(err) {
		return true
	}

	if !yield(err) {
		return false
	}

	switch x := err.(type) { //nolint:errorlint // Walks the tree one node at a time.
	case *SourceError:
		return true

	case *Error:
		if !eachBelow(x.err, yield) {
			return false
		}

		for _, inner := range x.errors {
			if !eachBelow(inner, yield) {
				return false
			}
		}

		for _, inner := range x.details {
			if !eachBelow(inner, yield) {
				return false
			}
		}

	case interface{ Unwrap() error }:
		return eachBelow(x.Unwrap(), yield)

	case interface{ Unwrap() []error }:
		for _, inner := range x.Unwrap() {
			if !eachBelow(inner, yield) {
				return false
			}
		}
	}

	return true
}

// allBindings returns an iterator over each binding [outerBindings] yields
// and every binding below it, depth first, with each binding once however
// many times the tree reaches it.
func allBindings(err error) iter.Seq[*SourceError] {
	return func(yield func(*SourceError) bool) {
		seen := make(map[*SourceError]bool)

		for x := range outerBindings(err) {
			if !x.all(seen, yield) {
				return
			}
		}
	}
}

// Format implements [fmt.Formatter].
//
// The %v and %s verbs print [SourceError.Error]. The %+v verb prints what
// [FormatError] renders for the error at [DefaultContextLines] lines of
// context, [DefaultExcerptWidth] columns, and [DefaultExcerptMarks] marks
// on one line. The tree shows at most [ErrorListLimit] problems and a last
// row that counts the rest. A binding that [Detach] detached renders at
// the options Detach received instead. Every other verb formats
// [SourceError.Error] as it formats a string, with the width, precision,
// and flags given, so %q quotes the message.
//
// A wrapper such as [fmt.Errorf] around a SourceError formats as its own
// message under every verb. A program that holds any error thus calls
// FormatError for the excerpt. A source with excerpts off, as
// [WithExcerpts] sets it, does not show a source line under any verb.
func (e *SourceError) Format(f fmt.State, verb rune) {
	formatVerb(f, verb, e)
}

// LogValue implements [slog.LogValuer].
//
// The value is the tree [FormatError] prints for the error, as a string
// with each error behind its own position and without a source excerpt. It
// shows at most [ErrorListLimit] problems and a last row that counts the
// rest. A wrapper such as [fmt.Errorf] around a SourceError logs as its
// own message, which holds the list [SourceError.Error] returns.
//
// The value is one string, and a program that wants the fields of each
// problem logs the nodes that [Problems] yields, as [Error.LogValue]
// describes.
func (e *SourceError) LogValue() slog.Value {
	return logValue(e)
}

// FormatError renders err as plain text for a log or a terminal without
// color. Its message comes first as the tree [ErrorReport.Tree] holds,
// with a connector in front of each error below another and each error
// behind the position its location resolved to:
//
//	cafe.yaml: 2 schema violations
//	|-- 6:8: $.spec.sla: string does not match pattern
//	`-- 22:11: $.spec.hours.days: expected "array", got "string"
//
// An excerpt follows for each source the bindings in err touch, led by the
// name of its source when err touches several. Each excerpt shows the
// marked lines with context lines on either side, carets under each
// location, and the message of each error below a binding beside its
// caret. A source whose every mark repeats a warning that another excerpt
// marks does not get an excerpt, as [ErrorReport.Tree] describes. The
// context lines, the width of long lines, and the number of problems an
// excerpt marks on one line come from opts, as [ExcerptOption] describes.
// An excerpt of a binding that [Detach] detached takes each one that opts
// does not set from the options Detach received. It shows at most the
// context lines that Detach kept.
//
// A line starting "no excerpt:" follows the excerpts for each binding
// [Bindings] yields whose tree does not resolve any location, with the
// reason [SourceError.Unresolved] returns for it. A binding without a
// reason, and one whose reason wraps
// [go.jacobcolvin.com/niceyaml/paths.ErrNoDocument], does not get such a
// line. A source with excerpts off, as [WithExcerpts] sets it, does not
// add an excerpt or a line in its place. Neither does a source with
// positions off, as [WithPositions] sets it.
//
// FormatError looks through the wrappers and joins around a [SourceError]
// and renders every problem in the tree, however many err holds. With
// [WithProblemLimit], it renders the first problems of the tree. A last
// row counts the rest from [ErrorReport.Omitted], as "and 1950 more". An
// excerpt marks the first problems of one line and counts the rest of that
// line, as [WithExcerptMarks] describes. An error that is not bound to a
// source renders as its tree alone, with the path of its [*Error] in
// front, as "@.open: closes before it opens". An error whose tree renders
// as empty text renders its message instead.
//
// Each message of the tree renders as
// [go.jacobcolvin.com/niceyaml/escape.Message] draws it, so a tab renders
// as spaces and a line feed starts a new row. The name of a source, each
// "no excerpt:" line, and the message beside a caret render as
// [go.jacobcolvin.com/niceyaml/escape.Line] draws them. Every control
// character of the source lines of an excerpt renders as
// [go.jacobcolvin.com/niceyaml/escape.Control] draws it. A tab in a line
// of the source thus shows as a picture, and the output does not hold
// escape sequences. The text ends with its last row and no line feed, so a
// program that writes it into a file or a fenced block adds that line feed
// itself. A nil err renders as "".
func FormatError(err error, opts ...ExcerptOption) string {
	rep := NewErrorReport(err, opts...)

	parts := make([]string, 0, 1+len(rep.Excerpts)+len(rep.Unresolved))
	parts = append(parts, renderErrorTree(withOmitted(rep.Tree, rep.Omitted)))

	for _, shown := range rep.Excerpts {
		part := shown.View.String()

		// The name is the caller's text, so its control characters render
		// as those of the tree do.
		if shown.Named {
			part = escape.Line(shown.Name) + "\n" + part
		}

		parts = append(parts, part)
	}

	for _, bound := range rep.Unresolved {
		// The output promises text without escape sequences, so the reason
		// draws its control characters and its tabs as the tree draws
		// them.
		parts = append(parts, "no excerpt: "+escape.Line(bound.Unresolved().Error()))
	}

	return joinParts(parts...)
}

// renderErrorTree renders t as plain text, each child behind a connector
// as [FormatError] shows. Each text passes through [escape.Message], so
// text the library did not write cannot send escape sequences.
func renderErrorTree(t ErrorTree) string {
	var sb strings.Builder

	label := t.Label()
	if label != "" {
		sb.WriteString(escape.Message(label))
	}

	writeErrorBranches(&sb, t.Children, "", label != "")

	return sb.String()
}

// formatVerb formats err for verb, as [Error.Format] and
// [SourceError.Format] describe.
func formatVerb(f fmt.State, verb rune, err error) {
	switch {
	case verb == 'v' && f.Flag('+'):
		writeString(f, FormatError(err, WithProblemLimit(ErrorListLimit)))

	default:
		//nolint:errcheck // Formatter has no error channel.
		_, _ = fmt.Fprintf(f, fmt.FormatString(f, verb), err.Error())
	}
}

// logValue returns the tree of err cut to [ErrorListLimit] problems. It
// returns the [messageTree] of err instead when the tree does not have a
// row, such as for a bound join of typed-nil errors.
func logValue(err error) slog.Value {
	tree, left := limitTree(NewErrorTree(err), ErrorListLimit)

	return slog.StringValue(renderErrorTree(messageTree(withOmitted(tree, len(left)), err)))
}

// writeErrorBranches writes children behind their connectors, indented by
// indent, with a line break before each unless the first is the first row
// of the output.
func writeErrorBranches(sb *strings.Builder, children []ErrorTree, indent string, broken bool) {
	for i, child := range children {
		connector, below := "|-- ", "|   "
		if i == len(children)-1 {
			connector, below = "`-- ", "    "
		}

		for j, row := range strings.Split(escape.Message(child.Label()), "\n") {
			if broken {
				sb.WriteByte('\n')
			}

			broken = true

			if j == 0 {
				sb.WriteString(indent + connector + row)
			} else {
				sb.WriteString(indent + below + row)
			}
		}

		writeErrorBranches(sb, child.Children, indent+below, broken)
	}
}

// writeString writes s to f. It drops write errors, as [fmt] itself does
// for a [fmt.Formatter].
func writeString(f fmt.State, s string) {
	_, _ = io.WriteString(f, s) //nolint:errcheck // Formatter has no error channel.
}

// Range returns the range in the source that the error points at and true.
// It is the range the error carries, or the content of the token at its
// position or at the node its path resolves to. For a token that spans
// several lines, the range spans them too. The range is in the coordinates
// of [Source.Lines].
//
// A position from [AtPosition] can fall inside a token, on the spaces
// before it, or on a later line of a multi-line token. The range then
// starts where the content of the token starts, so it might differ from
// [SourceError.Position]. For a path the document does not hold, or one
// that enters an alias it cannot follow, the range covers the token
// [SourceError.Nearest] describes.
//
// Range reports false when the error does not carry a location or its
// location did not resolve, as [SourceError.Unresolved] explains. It also
// reports false for an error bound in a [Source] with positions off, as
// [WithPositions] sets them, and for a nil SourceError.
func (e *SourceError) Range() (position.Range, bool) {
	if e == nil || e.locErr != nil {
		return position.Range{}, false
	}

	return e.rng, true
}

// Position returns the position [SourceError.Error] puts in front of the
// message and true. It counts from 0 as [position.Position] does, so a
// message that opens with "3:9:" has the position `{Line: 2, Col: 8}`, and
// [position.Position.OneBased] returns the "3:9" of the message. For a
// range or a path, it is the start of [SourceError.Range]. Position
// returns a position from [AtPosition] as the error gave it, but Range
// starts at the content of the token the position falls in. A report that
// names the place of an error as its message does reads Position, and one
// that marks the text reads Range.
//
// Position reports false when Range does, for an error that does not carry
// a location or whose location did not resolve. It reports false for an
// error bound in a [Source] with positions off, as [WithPositions] sets
// them, and [SourceError.Unresolved] then returns nil, because the
// location resolved. It also reports false for a nil SourceError.
func (e *SourceError) Position() (position.Position, bool) {
	if e == nil || e.locErr != nil {
		return position.Position{}, false
	}

	return e.loc.pos, true
}

// Unresolved returns why the location of the bound error did not resolve.
// It returns nil when the location resolved, which includes a location in
// a [Source] with positions off, as [WithPositions] sets them. It also
// returns nil when the error does not carry a location, such as an error
// from [fmt.Errorf] bound through the root of a document. The reason is
// one of these:
//
//   - [ErrOutOfRange] for a location on a line the source does not hold or
//     at a column before the first.
//   - [ErrPathNeedsDocument] for a path without a single document to
//     resolve in.
//   - The resolution error from [go.jacobcolvin.com/niceyaml/paths] for a
//     path that does not select anything and does not have a nearest node
//     to bind at. Such paths include a wildcard path and a path in a
//     document without content.
//   - [ErrNoLocation] for a path whose token does not carry a position.
//   - [ErrAmbiguousPath] for a path that names the entries of several keys
//     of a decoded map.
//
// A path that misses a node of the document binds at the nearest node the
// document holds, as [SourceError.Nearest] describes, and does not have a
// reason. A path that enters an alias the document cannot follow binds
// with both a position and a reason. It binds at the alias, and the reason
// wraps [go.jacobcolvin.com/niceyaml/paths.ErrAlias], so a caller can
// distinguish that position from one at the value itself. For an alias
// that reads a reference document of [WithReferences], the reason wraps
// [go.jacobcolvin.com/niceyaml/paths.ErrReferenceAlias] too. So does the
// reason of a path through a key that a `<<` merge key brings in from such
// a document, which binds at the alias of the merge key. Unresolved
// returns nil for a nil SourceError.
func (e *SourceError) Unresolved() error {
	if e == nil || errors.Is(e.locErr, errUnlocated) || errors.Is(e.locErr, errPositionsOff) {
		return nil
	}

	if e.locErr == nil {
		return e.loc.unfollowed
	}

	return e.locErr
}

// Nearest returns the path of the node the error is bound at, and true,
// when the document does not hold the value the path of the error names.
// Binding then locates the error at the nearest node above the path that
// the document holds. [SourceError.Path] and the message keep the path the
// error carries. Nearest reports false for an error bound at the node its
// path selects, for one that lacks either a path or a position, and for a
// nil SourceError. An error bound in a [Source] with positions off, as
// [WithPositions] sets them, lacks a position. The nearest node is one of
// these:
//
//   - The longest part of the path that the document holds, whatever
//     selector after it misses. That node can be a mapping that lacks a
//     key for a required field or a misspelled name. It can also be a
//     sequence too short for an index, or a scalar that a name or an index
//     enters. The range covers the key of a mapping, a sequence, or a
//     null, or the token [AtPath] describes for one without a key. It
//     covers the text of a scalar, and the alias where the document writes
//     one, whatever the content of its anchor. [SourceError.Unresolved]
//     returns nil.
//   - An alias on the path that the document cannot follow, such as one to
//     an anchor of a reference document from [WithReferences]. The range
//     covers the `*` of the alias, and SourceError.Unresolved returns a
//     reason that wraps [go.jacobcolvin.com/niceyaml/paths.ErrAlias].
//   - The mapping that holds a `<<` merge key, for a path through a key
//     that the merge key brings in from a reference document. The range
//     covers the `*` of the alias of the merge key, and
//     SourceError.Unresolved returns a reason that wraps
//     [go.jacobcolvin.com/niceyaml/paths.ErrReferenceAlias].
//   - A value that decodes itself, for an error a [SelfValidator] or a
//     [SelfValidatorContext] returns at or below it, because its fields do
//     not have to mirror the document. The range covers the text of the
//     value. Every error below a slice, an array, or a map that decodes
//     itself binds at it. An error below any other such value binds at the
//     longest part of its path that the document holds, as for any path.
//     It binds at the value only when its path does not have such a part.
//
// An error about a required field thus binds at the key of the mapping
// that lacks the field:
//
//	niceyaml.NewError("name is required", niceyaml.AtPath(paths.Doc().Child("server", "name")))
//	// cfg.yaml:3:1: $.server.name: name is required
//
// A `<<` merge key might also set a key from an alias that does not
// resolve. The document does not show which line holds the value of such a
// key, so the key does not have a position.
func (e *SourceError) Nearest() (paths.Path, bool) {
	if e == nil || e.locErr != nil || e.loc.near == nil {
		return paths.Path{}, false
	}

	return *e.loc.near, true
}

// Annotate marks the error and every binding below it on view, as
// [Annotate] marks them, and reports whether it marked any line. A caller
// that holds one binding, such as one [Bindings] yields or [errors.As]
// finds, thus marks its whole tree with one call. A binding without a
// location, such as the binding of a summary that does not carry one, does
// not add a mark for itself. Neither does a binding without a line of its
// own, such as the binding of a join, even with a location. The bindings
// below either one still mark their lines. A binding that [Detach]
// detached does not mark anything, and neither does a nil SourceError.
func (e *SourceError) Annotate(view *line.View) bool {
	return Annotate(e, view)
}

// Annotate marks every binding in the tree of err on view, once each, on
// the lines of its source that view holds. It reports whether it marked
// any line. A viewer that shows a document with its errors in place marks
// its view and renders it as it is:
//
//	view := source.View()
//	niceyaml.Annotate(err, view)
//	lipgloss.Println(p.Print(view))
//
// Each binding highlights its location with
// [go.jacobcolvin.com/niceyaml/style/kind.GenericError] and labels the
// same columns with an annotation in
// [go.jacobcolvin.com/niceyaml/style/kind.TextError] below each line the
// highlight covers. A renderer draws a caret run under the columns of each
// annotation. The first annotation on the line of the location carries the
// message that the row of the binding shows, with each tab as four spaces.
// The other annotations do not carry a message. That message is the
// [SourceError.Message] of the binding, with the text that a wrapper
// around the binding added. An error without a message thus gets caret
// runs alone.
//
// Problems whose node is a warning highlight in
// [go.jacobcolvin.com/niceyaml/style/kind.GenericWarn] and annotate in
// [go.jacobcolvin.com/niceyaml/style/kind.TextWarn] instead, and so do
// their details. [ErrorTree.Warning] reports whether a node is a warning.
// A warning that [AsErrors] marks above a wrapper around its binding thus
// draws as an error, as its row does.
//
// A location whose highlight leaves out its own line, such as a position
// past the end of a line, gets a zero-width annotation at its column. The
// annotation makes [line.View.Hunks] keep the line. A column past the end
// of its line moves to the column after its last rune. A binding whose
// location did not resolve does not add a mark. Each problem of a join
// that does not carry a location marks the location of the join. The
// binding of the join does not have a line of its own, so it does not add
// a mark even with a location.
//
// Annotate finds each line by identity, so the view can be the whole
// source, a slice of it, or a diff against another revision. A binding
// marks only the lines of its own source. A line keeps each mark once, so
// marking a view again, or with a binding inside an error that marked it
// already, does not double a message.
//
// Annotate marks a source with excerpts off too, because the caller
// decides who sees the view. A binding in a source with positions off, as
// [WithPositions] sets them, does not have a position, so it does not add
// a mark. A binding that [Detach] detached does not keep a line of any
// view, so it does not mark anything. Annotate reports true when it marked
// a line, counting one that held the marks already, and false for a nil
// err.
//
// Annotate marks every problem, however many one line holds, because the
// caller chose to render that view. [WithExcerptMarks] bounds only the
// excerpts of an error. Each mark adds a row below its line. A caller that
// marks the errors of an input it does not trust thus counts the problems
// first, as [Problems] yields them.
//
// A unified diff shows each unchanged line as the line of the after
// revision, so a binding of the before revision marks only the lines the
// diff deletes from it.
// [go.jacobcolvin.com/niceyaml/diff.Result.UnifiedRow] maps each line of
// the before revision to its row.
func Annotate(err error, view *line.View) bool {
	wrappers := wrapperMarks(NewErrorTree(err))
	sources, positions := treePositions(slices.Collect(Bindings(err)), true, nil, nil, wrappers)

	marked := false

	for _, origin := range sources {
		src := origin.live()
		if src != nil && excerpt.Annotate(view, src.lines, positions[origin]) {
			marked = true
		}
	}

	return marked
}

// Excerpt returns a [line.View] of the source the error is bound to around
// the locations of its tree, and true. It marks a fresh [Source.View] as
// [Annotate] does. The location of the root gets a caret run alone,
// because the tree that [FormatError] prints above the excerpt names the
// root. [line.View.Hunks] then keeps the context lines that opts sets on
// either side of each marked line, with distant locations in separate
// hunks. [line.View.Clip] cuts long lines to the width that opts sets, as
// [ExcerptOption] describes.
//
// On a line that holds more problems than opts sets, the view marks the
// first of them, as [WithExcerptMarks] describes. An annotation of kind
// [go.jacobcolvin.com/niceyaml/style/kind.UISeparator] below that line
// counts the rest. Excerpt does not build a report, so it ignores
// [WithProblemLimit] and marks the locations of the whole tree. The lines
// keep their numbers in the source, so any
// [go.jacobcolvin.com/niceyaml/printer.Printer] renders the excerpt with
// the line numbers of the file.
//
// Excerpt leaves out a node bound to another source and a node whose
// location does not resolve. It returns a nil view and false for a nil
// SourceError and for a source with excerpts off, as [WithExcerpts] and
// [WithPositions] describe. It does the same for a tree in which every
// location fails to resolve in the source.
//
// A binding that [Detach] detached builds its excerpt from the lines it
// kept. It takes the context lines, the width, and the marks that opts
// does not set from the options Detach received. It shows at most the
// context lines that Detach kept. The view holds those lines alone, so its
// indices differ from those of [Source.Lines]. Each line keeps its number
// in the file.
func (e *SourceError) Excerpt(opts ...ExcerptOption) (*line.View, bool) {
	if e == nil {
		return nil, false
	}

	// The location of a lone binding does not carry a message, because the
	// tree above the excerpt names it. So the excerpt gives it a caret run
	// alone.
	_, positions := treePositions([]*SourceError{e}, false, nil, nil, nil)

	src := e.origin()

	return src.excerpt(positions[src], newExcerptConfig(opts))
}

// excerptSource is the text that the excerpts of a binding show. It is the
// [*Source] the binding is bound to, or the [*keptSource] that a detached
// binding holds in its place.
type excerptSource interface {
	// Name returns the name of the text, as [Source.Name] returns it.
	Name() string
	// FilePath returns the file path of the text, as [Source.FilePath]
	// returns it.
	FilePath() string
	// The excerpt method returns a view of the text with marks on it, cut
	// to hunks and clipped as cfg sets, or as the options the text kept.
	// It reports false when it did not mark a line.
	excerpt(marks []excerpt.Mark, cfg excerptConfig) (*line.View, bool)
	// The live method returns the Source of the text, or nil for the text
	// a detached binding kept.
	live() *Source
	// The identity method returns a weak pointer to the Source the text
	// came from: the Source itself, or the Source that a detached binding
	// kept the text of. The texts of one Source return equal pointers.
	identity() weak.Pointer[Source]
}

// live returns s, the Source of its own text.
func (s *Source) live() *Source {
	return s
}

// identity returns a weak pointer to s, the Source of its own text.
func (s *Source) identity() weak.Pointer[Source] {
	return weak.Make(s)
}

// sameSource reports whether a and b are texts of one [Source]: that
// Source itself, or what a binding that [Detach] detached kept of it. It
// reports false when either is nil.
func sameSource(a, b excerptSource) bool {
	return a != nil && b != nil && a.identity() == b.identity()
}

// excerpt returns a fresh view of s with positions marked, cut to hunks
// and clipped as cfg sets. It marks at most the number of positions that
// cfg sets on each line and counts the rest, as [WithExcerptMarks]
// describes. Every error excerpt of a Source comes from here, so each
// passes the [WithExcerpts] check.
func (s *Source) excerpt(positions []excerpt.Mark, cfg excerptConfig) (*line.View, bool) {
	if !s.ShowsExcerpts() {
		return nil, false
	}

	view := s.View()

	if !excerpt.Annotate(view, s.lines, excerpt.Limit(positions, cfg.marks)) {
		return nil, false
	}

	return view.Hunks(cfg.context).Clip(cfg.width), true
}

// marks reports whether the location of e, or of a binding below it,
// resolved, so an excerpt marks a line for the tree of e. A binding that
// [SourceError.headsAlone] reports does not mark a line.
func (e *SourceError) marks() bool {
	found := false

	e.all(map[*SourceError]bool{}, func(n *SourceError) bool {
		found = n.locErr == nil && !n.headsAlone()

		return !found
	})

	return found
}

// joinParts joins the parts that are not empty with a blank line between
// each pair.
func joinParts(parts ...string) string {
	kept := make([]string, 0, len(parts))

	for _, part := range parts {
		if part != "" {
			kept = append(kept, part)
		}
	}

	return strings.Join(kept, "\n\n")
}

// treePositions returns the sources the trees of bindings touch, as
// [SourceError.origin] gives them, in walk order, with the resolved
// locations bound to each. A root carries its message only when labeled is
// true, and a node in skipped does not add anything. A node in quiet adds
// its source but not a mark. For a binding in wrappers, the mark carries
// the message and the severity of the node of the wrapper around it, as
// [wrapperMarks] finds them. The mark of a warning carries the "warning:"
// label beside its message. A detail takes the severity of the problem it
// explains but never the label.
func treePositions(
	bindings []*SourceError,
	labeled bool,
	skipped, quiet map[*SourceError]bool,
	wrappers map[*SourceError]wrapperMark,
) ([]excerptSource, map[excerptSource][]excerpt.Mark) {
	var (
		sources []excerptSource
		walk    func(n, root *SourceError, warning, detail bool)
	)

	touched := make(map[excerptSource]bool)
	positions := make(map[excerptSource][]excerpt.Mark)
	seen := make(map[*SourceError]bool)

	walk = func(n, root *SourceError, warning, detail bool) {
		if n == nil || seen[n] {
			return
		}

		seen[n] = true

		if !detail {
			warning = n.isWarning()
			if w, ok := wrappers[n]; ok {
				warning = w.warning
			}
		}

		src := n.origin()

		if !skipped[n] && !touched[src] {
			touched[src] = true
			sources = append(sources, src)
		}

		if !skipped[n] && !quiet[n] && n.locErr == nil && !n.headsAlone() {
			positions[src] = append(positions[src], n.mark(labeled || n != root, warning, detail, wrappers))
		}

		for _, c := range n.below {
			walk(c.bound, root, warning, detail || c.detail)
		}
	}

	for _, root := range bindings {
		walk(root, root, false, false)
	}

	return sources, positions
}

// mark returns the excerpt mark of e, a binding whose location resolved,
// with its message when labeled. The message is the one that wrappers
// holds for e, or the [SourceError.Message] of e. The mark of a warning
// carries the "warning:" label beside its message unless it is a detail.
func (e *SourceError) mark(labeled, warning, detail bool, wrappers map[*SourceError]wrapperMark) excerpt.Mark {
	at := excerpt.Mark{Pos: e.loc.pos, Ranges: e.ranges, Warning: warning}
	if !labeled {
		return at
	}

	at.Message = e.text()
	if w, ok := wrappers[e]; ok {
		at.Message = w.message
	}

	if warning && !detail {
		at.Message = prefix("warning:", at.Message)
	}

	return at
}

// isWarning reports whether e binds one problem that is a warning, as
// opposed to an error or a heading.
func (e *SourceError) isWarning() bool {
	return !e.heads() && isWarning(e.err)
}

// checkInRange reports [ErrOutOfRange] when loc starts on a line that
// lines does not hold or at a column before the first. The message counts
// lines and columns from 1, as the text does.
func checkInRange(loc location, lines line.Lines) error {
	if loc.pos.Line < 0 || loc.pos.Line >= lines.Len() {
		if lines.Len() == 0 {
			return fmt.Errorf("%w: line %s of an empty source", ErrOutOfRange, oneBased(loc.pos.Line))
		}

		return fmt.Errorf("%w: line %s not in lines 1-%d", ErrOutOfRange, oneBased(loc.pos.Line), lines.Len())
	}

	if loc.pos.Col < 0 {
		return fmt.Errorf("%w: column %d of line %s", ErrOutOfRange, loc.pos.Col+1, oneBased(loc.pos.Line))
	}

	return nil
}

// PanicError is the error of a panic that a call recovered and returned.
// Value holds the value the code passed to panic, and Stack holds the
// stack of the goroutine at the panic, as [debug.Stack] formats it. The
// message leaves the stack out.
//
// A call of this package recovers a panic in the go-yaml parser and
// decoder, in an unmarshaler, and in a function of [CustomUnmarshaler] or
// [TypeDefaults] that a decode runs. It also recovers a panic in a
// [Validator], in a Validate method of a [SelfValidator] or a
// ValidateContext method of a [SelfValidatorContext], and in a function of
// [WithValueCheck] or [WithNodeCheck]. The call returns the panic as an
// error that holds a PanicError. The message names the step that panicked,
// as in "decoder panicked: registry not initialized" or "validator
// panicked: registry not initialized":
//
//	if p, ok := errors.AsType[*niceyaml.PanicError](err); ok {
//		slog.Error("decode panicked", "value", p.Value, "stack", string(p.Stack))
//	}
//
// A panic is a bug in code, not a fault of the document. The error does
// not match [ErrDecode], [ErrSyntax], or a decode label such as
// [ErrWrongKind], and [IsInvalid] does not report it.
//
// Each step whose panic a call recovers owns the code that it runs, so the
// call recovers a panic in that code too. For example, a
// [go.jacobcolvin.com/niceyaml/schema.Registry] raises a panic of its
// schema loader again in the caller of Check. A decode that runs that
// Registry as a Validator thus returns such a panic as "validator
// panicked: ...".
//
// A panic anywhere else reaches the caller, such as a panic in one of
// these:
//
//   - An [io.Reader] or an [io/fs.FS] that the program supplies.
//   - A function of TypeDefaults that [Defaults], [DefaultsInto],
//     [Source.Defaults], or [Source.DefaultsInto] runs.
//   - A call that reports a misuse with a panic, such as [WithValueCheck]
//     for a pointer type.
//
// The self-validation walk, [MultiValidator], and [Each] return the error
// of a context that ended in place of the errors that they found, as the
// Cancellation section of the package documentation describes. The error
// of a panic is one of those errors, so the error of the context replaces
// it too.
//
// A program that wants the crash calls panic(p) with the PanicError p.
type PanicError struct {
	// Value is the value the code passed to panic.
	Value any
	// Stack is the stack of the goroutine at the panic.
	Stack []byte
}

// Error returns the value of the panic behind "panic: ", formatted as the
// %v verb of [fmt.Sprintf] formats it.
func (e *PanicError) Error() string {
	return fmt.Sprintf("panic: %v", e.Value)
}

// Unwrap returns Value when it is an error, and nil for any other value.
// [errors.Is] and [errors.As] thus reach an error the code panicked with.
func (e *PanicError) Unwrap() error {
	if err, ok := e.Value.(error); ok {
		return err
	}

	return nil
}

// LimitKind names the setting that a [LimitError] reports.
type LimitKind int

const (
	// LimitBytes names the byte limit of a [Source], as [WithByteLimit]
	// sets it.
	LimitBytes LimitKind = iota + 1
	// LimitDocumentBytes names the document byte limit of a [Source], as
	// [WithDocumentByteLimit] sets it. The text that the aliases of a
	// document repeat passes the bound of this limit. So does a document
	// that passes the limit only with each tag prefix written out, in a
	// decode into a type that reads text and as a layer of
	// [NewSourceFromLayers].
	LimitDocumentBytes
	// LimitDepth names the depth limit of a [Source], as [WithDepthLimit]
	// sets it. The levels that the aliases of a document nest pass the
	// bound of this limit.
	LimitDepth
	// LimitLoad names the load limit of a schema or a schema catalog, as
	// [go.jacobcolvin.com/niceyaml/schema.WithLoadLimit] and
	// [go.jacobcolvin.com/niceyaml/schema/schemastore.WithLoadLimit] set
	// it. It also names the fixed bound of
	// [go.jacobcolvin.com/niceyaml/schema.DefaultLoadLimit] that
	// [go.jacobcolvin.com/niceyaml/schema.Compile] puts on YAML text. No
	// option raises that bound. A program that compiles larger YAML loads
	// it through a registry with a larger load limit instead.
	LimitLoad
)

// LimitError is the error of a text past a limit that the caller sets as a
// size. It matches [ErrLimit], and every error that matches ErrLimit holds
// one. Kind names the setting, so a program can tell which limit to raise:
//
//	if le, ok := errors.AsType[*niceyaml.LimitError](err); ok && le.Kind == niceyaml.LimitDepth {
//		return fmt.Errorf("%w (raise --depth-limit above %d)", err, le.Max)
//	}
//
// Each limit binds as ErrLimit describes. The error of a [Source] limit
// comes inside a [SourceError]. The error of a load limit comes inside a
// [go.jacobcolvin.com/niceyaml/schema.FetchError] or the error of a schema
// read. The error of YAML text that a compile refuses for its size, from
// [go.jacobcolvin.com/niceyaml/schema.Compile] or from a registry, comes
// inside an error that matches
// [go.jacobcolvin.com/niceyaml/schema.ErrCompile]. An error that joins
// several problems, such as the error of [Source.ValidateDocuments], can
// hold several LimitErrors, and [errors.As] finds the first of them.
type LimitError struct {
	// Kind names the setting that the text passes.
	Kind LimitKind
	// Max is the value of the setting, in bytes or in levels. For an error
	// of the aliases of a document, the text of the document passes the
	// setting only with each alias written out. Max is then the setting,
	// not the size of that text, which the decoder or the merge counts as
	// the Limits section of the package documentation describes. The same
	// holds for a document that passes the setting only with each tag
	// prefix written out.
	Max int
	// Aliases reports that the aliases of the document, written out in
	// full, take the text past the bound of the setting. The error then
	// matches [ErrExcessiveAliasing] too. The text of the document itself
	// does not pass the setting.
	Aliases bool
}

// Error returns the message of e, such as "file is larger than 256 KiB",
// "document nests more than 100 levels", or "aliases repeat more than 256
// KiB of text".
func (e *LimitError) Error() string {
	switch e.Kind {
	case LimitBytes:
		return "file is larger than " + quantity.Bytes(e.Max)
	case LimitDocumentBytes:
		if e.Aliases {
			return (&aliasing.ExpansionError{Limit: e.Max}).Error()
		}

		return (&docparse.SizeError{Limit: e.Max}).Error()

	case LimitDepth:
		if e.Aliases {
			return (&aliasing.ExpansionError{Limit: e.Max, Depth: true}).Error()
		}

		return (&docparse.DepthError{Limit: e.Max}).Error()

	default:
		return "text is larger than " + quantity.Bytes(e.Max)
	}
}

// Is reports whether target is [ErrLimit], or [ErrExcessiveAliasing] for
// an e whose Aliases field is true.
func (e *LimitError) Is(target error) bool {
	return target == ErrLimit || e.Aliases && target == ErrExcessiveAliasing
}

// panicked returns p sealed with marks on top. The message starts with in,
// the name of the code that panicked, as in "decoder panicked: boom". The
// seal keeps a panic value, even an [*Error], from adding a location, a
// problem, or a fault.
func panicked(in string, p *PanicError, marks ...error) *markedError {
	return &markedError{
		err:     p,
		msg:     fmt.Sprintf("%s panicked: %v", in, p.Value),
		marks:   marks,
		refused: panicRefused,
		sealed:  true,
	}
}

// recovered returns the [*PanicError] of p, a value that recover returned.
// The deferred function that called recover calls recovered, so the stack
// that the PanicError holds is the stack of the goroutine at the panic.
func recovered(p any) *PanicError {
	return &PanicError{Value: p, Stack: debug.Stack()}
}

// guard runs fn, a hook of a call, and returns what fn returns. A panic in
// fn comes back as the error that [panicked] gives it under in, the name
// of the hook, as in "validator panicked: boom". That error comes inside
// [Unchecked], as the error of a check that could not run.
func guard(in string, fn func() error) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = Unchecked(panicked(in, recovered(v)))
		}
	}()

	return fn()
}

// holdsPanic reports whether err is, or wraps, a [*PanicError]. The
// document is not at fault for such an error, so a decode and the parse
// return it as they return the error of a context that ended.
func holdsPanic(err error) bool {
	var p *PanicError

	return errors.As(err, &p)
}

// markedError is an error with marks of its own on top of the error it
// holds. A sealed one does not unwrap to an error. A chain walk thus does
// not print the position and the excerpt that go-yaml writes into the text
// of that error.
type markedError struct {
	err error
	// The text that stands in for the message of err. A sealed error
	// always returns it.
	msg string
	// The errors the error matches on top of what err matches.
	marks []error
	// The targets the Is method never matches through err.
	refused []error
	// The error does not unwrap to err.
	sealed bool
	// The callback of an unmarshaler returned err, and
	// [Node.placeRejections] placed it.
	callback bool
}

func (e *markedError) Error() string {
	if e.sealed || e.msg != "" {
		return e.msg
	}

	return e.err.Error()
}

// Unwrap returns the error e holds, or nil when e is sealed.
func (e *markedError) Unwrap() error {
	if e.sealed {
		return nil
	}

	return e.err
}

// Is reports whether target is one of the marks of e, or, for a sealed e,
// what the error it holds matches apart from the refused targets.
func (e *markedError) Is(target error) bool {
	if slices.Contains(e.marks, target) {
		return true
	}

	if !e.sealed || slices.Contains(e.refused, target) {
		return false
	}

	return errors.Is(e.err, target)
}

// As sets target to the first error in the chain of the error a sealed e
// holds that matches it, as [errors.As] does. It reports false for an e
// that is not sealed, whose error [errors.As] reads through Unwrap.
func (e *markedError) As(target any) bool {
	return e.sealed && errors.As(e.err, target)
}

// contextEnded reports whether err is, or wraps, the error of a context
// that ended: [context.Canceled] or [context.DeadlineExceeded].
func contextEnded(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// holdsLocation reports whether err or any error below it, details
// included, is a [*SourceError] or an [*Error] with a location or a move.
func holdsLocation(err error) bool {
	for below := range errorsBelow(err) {
		switch x := below.(type) { //nolint:errorlint // The node itself, not a chain search.
		case *SourceError:
			return true

		case *Error:
			if x.hasLocation() || x.move != nil {
				return true
			}
		}
	}

	return false
}
