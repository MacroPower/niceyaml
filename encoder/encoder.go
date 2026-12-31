package encoder

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/internal/aliasing"
	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/internal/hook"
	"go.jacobcolvin.com/niceyaml/internal/marshaler"
	"go.jacobcolvin.com/niceyaml/internal/rejection"
	"go.jacobcolvin.com/niceyaml/internal/yamlencode"
	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
)

var (
	// ErrEncode indicates a value that does not encode to YAML.
	// [Encoder.Encode] and [Marshal] return it. These errors match:
	//
	//   - A value of a type that go-yaml does not encode, such as a
	//     channel or a function.
	//   - A [go.jacobcolvin.com/niceyaml.Node] or another type of niceyaml
	//     that the value holds without a pointer, as [Encoder.Encode]
	//     describes.
	//   - The error that a value's own MarshalYAML, MarshalText, or
	//     MarshalJSON method returns, or a function of [CustomMarshaler]. The
	//     error of the encode wraps that error.
	//   - A value that encodes to no YAML node, which [ErrNoNode] labels.
	//   - A value that contains itself, as [Encoder.Encode] describes.
	//   - A string that is not UTF-8, as a value or as a key. An AST node
	//     that holds such a string matches too.
	//   - An AST node from the go-yaml parser with a mapping key that holds
	//     the blank lines of a block scalar, as [Encoder.Encode] describes.
	//   - A marshaler's YAML of more than one document that holds a node,
	//     or with a directive.
	//   - The JSON of a MarshalJSON method under [JSONMarshalers] that the
	//     encoder does not decode. The encoder refuses text that is not one
	//     JSON value. It refuses an object that repeats a key, an integer
	//     outside the range of int64 and uint64, and a number beyond the range
	//     of float64.
	//   - A document that a decode of niceyaml refuses. The encoder
	//     decodes the text of each document before it writes the text,
	//     with the reference documents from [WithReferences]. A
	//     marshaler's YAML and an AST node in the value can make such a
	//     document, as [Encoder.Encode] describes.
	//
	// That decode applies the alias limit of a decode of niceyaml unless
	// [WithAliasLimit] turns the limit off. The error of the limit matches
	// [go.jacobcolvin.com/niceyaml.ErrExcessiveAliasing] too. The decode
	// does not apply the byte limits or the depth limit, because the
	// [niceyaml.Source] that reads the document sets them. It takes a
	// mapping with two keys that it reads as one, such as the int 1 and the
	// string "1" of a map[any]any. That Source decides whether it allows such
	// keys. The decode also takes a tag with a named handle that no %TAG
	// directive of the document declares. The document that gets the value can
	// declare the handle, and the edit package checks the edited document.
	//
	// The error of the context of the call does not match after that
	// context ended, even when a marshaler returns it. A context error
	// that a marshaler returns while that context lives matches. An
	// [ErrComment] error and an [ErrWrite] error do not match. The error
	// of a panic matches ErrEncode when the value of the panic does, as
	// [Encoder.Encode] describes, so a caller tests for the
	// [*go.jacobcolvin.com/niceyaml.PanicError] first.
	ErrEncode = errors.New("value does not encode")

	// ErrNoNode is a label on an [ErrEncode] error for a value that
	// go-yaml does not encode to a YAML node. Such values include a
	// marshaler that does not return a YAML document and an AST node that
	// holds only comments. An error that matches ErrNoNode matches
	// ErrEncode too.
	ErrNoNode = errors.New("value encodes to no YAML node")

	// ErrComment indicates a comment from [WithYAMLComments] that the encoder
	// cannot place in the document. [Encoder.Encode] and [Marshal] return it
	// for each of these faults, whatever value they encode:
	//
	//   - A key that is not a YAML path. The error then wraps
	//     [yaml.ErrInvalidPathString].
	//   - A comment position that go-yaml does not define.
	//   - A comment text that holds a byte that is not UTF-8.
	//   - A comment text that holds a line break ("\n", "\r", or "\r\n").
	//   - A comment text that holds a character that YAML does not allow in a
	//     text, such as U+0001.
	//
	// They also return it for a node that cannot hold a comment in the
	// position it got. They return it for a path that names a group of nodes,
	// such as "$..name", as [WithYAMLComments] describes. The errors of
	// go-yaml for a comment position, such as
	// [yaml.ErrUnknownCommentPositionType], remain in the chain.
	//
	// A path of keys and indexes that does not select a node in a document
	// does not cause the error. The encoder skips its comments, but it still
	// checks their texts. So a text with a byte that is not UTF-8, a line
	// break, or a character that YAML does not allow fails on that path too.
	ErrComment = errors.New("comment does not apply")

	// ErrWrite indicates a write that the writer of an [Encoder] refused. The
	// error wraps the error of the writer. [Encoder.Encode] returns it for the
	// refused write and for every call after it.
	ErrWrite = errors.New("writer refused the document")

	// EmptyRefusedTags holds the tags under which a decode of niceyaml
	// refuses an empty node as a value in every form that [Encoder.Encode] can
	// write. So [emptyScalarFinder] reports an empty node under such a tag. A
	// verbatim core tag, such as "!<tag:yaml.org,2002:bool>", counts as its
	// shorthand.
	emptyRefusedTags = map[token.ReservedTagKeyword]bool{
		token.BooleanTag:   true,
		token.IntegerTag:   true,
		token.FloatTag:     true,
		token.TimestampTag: true,
	}
)

// labeled is an error that matches [ErrEncode] beside the label it holds,
// such as [ErrNoNode]. Its message is the message of the label.
type labeled struct {
	label error
}

// Error returns the message of the label.
func (e *labeled) Error() string {
	return e.label.Error()
}

// Unwrap returns the label.
func (e *labeled) Unwrap() error {
	return e.label
}

// Is reports whether target is [ErrEncode].
func (e *labeled) Is(target error) bool {
	return target == ErrEncode
}

// Pretty is an [Option] that makes the encoder write the layout that
// prettier writes. That layout indents by two spaces and indents each
// sequence one level below its parent key. A sequence at the root of a
// document starts at the first column, as [WithIndentSequence] describes.
// The outermost block collection of the YAML that a marshaler returns takes
// this layout. A collection inside that one keeps its indentation relative
// to it, so a sequence inside it might sit at the indent of its parent key.
//
// Pretty applies [WithIndent] with 2 and [WithIndentSequence] with true.
// Options apply in order, and the last one to set a value wins. New(w,
// Pretty(), WithIndent(4)) thus indents by four spaces, and New(w,
// WithIndent(4), Pretty()) indents by two.
func Pretty() Option {
	return func(c *config) {
		WithIndent(2)(c)
		WithIndentSequence(true)(c)
	}
}

// Encoder writes values as YAML.
//
// Create instances with [New].
type Encoder struct {
	w io.Writer
	// Holds the first error w returned.
	err error
	// Holds the settings of the options of New. Each encode applies its
	// own options to a copy.
	cfg config
	// Reports whether a document has reached w.
	written bool
}

// Option configures an encode. [New] takes options for every document an
// [Encoder] writes, [Encoder.Encode] takes options for one document, and
// [Marshal] takes options for the document it returns.
//
// Available options:
//   - [Pretty]
//   - [WithAliasLimit]
//   - [WithAutoInt]
//   - [WithFlow]
//   - [WithIndent]
//   - [WithIndentSequence]
//   - [WithLiteralBlocks]
//   - [WithMarshalers]
//   - [WithOmitEmpty]
//   - [WithOmitZero]
//   - [WithReferences]
//   - [WithYAMLComments]
type Option func(*config)

// config collects the settings, the marshalers, the comments, and the
// reference documents of an encode. A copy of a config does not share a value
// that an [Option] changes in place, so each encode can apply its own options
// to a copy.
type config struct {
	comments yaml.CommentMap
	// Holds the reference documents, whose anchors the aliases of the
	// output can name.
	refs       []*niceyaml.Source
	marshalers marshaler.Options
	// Holds the spaces per indentation level, or 0 for the default of
	// go-yaml.
	indent         int
	indentSequence bool
	flow           bool
	literalBlocks  bool
	omitEmpty      bool
	omitZero       bool
	autoInt        bool
	// Reports whether the encode leaves out the check of the alias limit,
	// which [WithAliasLimit] turns off.
	skipAliasLimit bool
}

// newConfig returns the config of opts, applied in order.
func newConfig(opts []Option) config {
	var c config

	for _, opt := range opts {
		opt(&c)
	}

	return c
}

// yamlOptions returns the go-yaml options of the settings of c.
func (c *config) yamlOptions() []yamlencode.EncodeOption {
	opts := []yamlencode.EncodeOption{
		yamlencode.IndentSequence(c.indentSequence),
		yamlencode.Flow(c.flow),
		yamlencode.UseLiteralStyleIfMultiline(c.literalBlocks),
	}

	if c.indent > 0 {
		opts = append(opts, yamlencode.Indent(c.indent))
	}

	if c.omitEmpty {
		opts = append(opts, yamlencode.OmitEmpty())
	}

	if c.omitZero {
		opts = append(opts, yamlencode.OmitZero())
	}

	if c.autoInt {
		opts = append(opts, yamlencode.AutoInt())
	}

	return opts
}

// WithIndent is an [Option] that sets the number of spaces per indentation
// level. It panics when spaces is less than 1, because the encoder then
// writes nested values at the indent of their parent. That YAML reads back
// as a different value.
func WithIndent(spaces int) Option {
	if spaces < 1 {
		panic(fmt.Sprintf("encoder.WithIndent: %d spaces is below 1", spaces))
	}

	return func(c *config) {
		c.indent = spaces
	}
}

// WithIndentSequence is an [Option] that sets whether the encoder indents
// sequence entries one level below their parent key. The default is false,
// and entries then sit at the indent of their parent key. A sequence at
// the root of a document does not have a parent key, so it starts at the
// first column either way.
func WithIndentSequence(indent bool) Option {
	return func(c *config) {
		c.indentSequence = indent
	}
}

// WithFlow is an [Option] that sets whether the encoder writes the
// mappings and sequences it builds from Go values in flow style, as in {a:
// [1, 2]}. The default is false, and the encoder then writes those
// collections in block style. Under the default, the encoder writes an
// empty collection and a struct field with the flow option in its yaml tag
// in flow style. A collection in the YAML that a marshaler returns keeps
// the style it has in that text, except in a flow collection. A flow
// collection holds only flow collections. The entries of an inline field
// take the style of the mapping of the struct. Under [JSONMarshalers], the
// value of the JSON of a MarshalJSON method follows WithFlow and the flow
// option of a struct field, as a Go value does.
func WithFlow(flow bool) Option {
	return func(c *config) {
		c.flow = flow
	}
}

// WithLiteralBlocks is an [Option] that sets whether the encoder writes
// every string with a line break as a literal block, as in "|-". The
// default is false, and the encoder then writes most of those strings as
// literal blocks too. It double-quotes the ones that go-yaml quotes, such
// as a string that holds ": ". Under true, the encoder writes those
// strings as literal blocks as well. Under either setting, the encoder
// double-quotes a string that does not read back from a literal block, as
// [Encoder.Encode] describes.
func WithLiteralBlocks(enabled bool) Option {
	return func(c *config) {
		c.literalBlocks = enabled
	}
}

// WithOmitEmpty is an [Option] that sets whether the encoder leaves out
// every struct field with an empty value. The default is false. A value is
// empty when it is an empty string, a nil pointer or interface, a zero
// number, false, or a slice or map of length zero. Unlike the omitempty
// option of encoding/json, WithOmitEmpty keeps every array, even one of
// length zero. The omitempty option in a yaml tag applies a wider rule,
// and WithOmitEmpty does not follow it. It does not call IsZero, and it
// keeps every struct value, even one whose fields are all empty.
func WithOmitEmpty(enabled bool) Option {
	return func(c *config) {
		c.omitEmpty = enabled
	}
}

// WithOmitZero is an [Option] that sets whether the encoder leaves out
// every struct field with a zero value, as if each field had the omitzero
// option in its yaml tag. The default is false. A value is zero when it is
// a nil pointer or interface, or when its IsZero method reports true. A
// value of a type without an IsZero method is also zero when it is an
// empty string, a nil slice or map, a zero number, or false. A struct
// without an IsZero method is zero when each of its exported fields is
// zero, even when an unexported field is not. A
// [go.jacobcolvin.com/niceyaml.Node] and the other types of niceyaml that
// [Encoder.Encode] refuses without a pointer are zero only when every
// field is. The encoder keeps every array, even one whose elements are all
// zero. It also keeps a slice or map of length zero that is not nil.
func WithOmitZero(enabled bool) Option {
	return func(c *config) {
		c.omitZero = enabled
	}
}

// WithReferences is an [Option] that adds refs to the reference documents
// of the encode, after those of the options before it. An alias in the
// output can name an anchor of a reference document, as the alias `server:
// *base` names the anchor of `base: &base {port: 80}`. Such an alias reads
// the anchor of the reference document only when the output does not
// define an anchor of its name before it, as a decode reads it. The
// anchors of a reference document include those of its own reference
// documents. Without the reference document, the encode refuses such an
// alias, as [Encoder.Encode] describes.
//
// A program that encodes the AST of a [niceyaml.Source] with reference
// documents, or a value whose marshaler writes an alias of a reference
// anchor, passes the reference documents of that Source:
//
//	err := encoder.New(w).Encode(ctx, file.Docs[0].Body, encoder.WithReferences(refs...))
//
// A decode of the output reads it back with the same reference documents,
// as the References section of the [go.jacobcolvin.com/niceyaml] package
// documentation describes. The encode decodes its output with them too. A
// reference document that does not parse then fails the encode with an
// error that matches [ErrEncode] and holds the message and the position of
// that parse error. The error does not wrap the parse error.
// WithReferences skips each nil Source. It copies the slice refs, so the
// option keeps its Sources when the caller changes the slice it passed.
func WithReferences(refs ...*niceyaml.Source) Option {
	refs = slices.DeleteFunc(slices.Clone(refs), func(ref *niceyaml.Source) bool {
		return ref == nil
	})

	return func(c *config) {
		c.refs = append(slices.Clip(c.refs), refs...)
	}
}

// WithAliasLimit is an [Option] that sets whether the encoder refuses a
// document whose aliases expand it past the alias limit of a decode of
// niceyaml. The default is true. The Alias Limit section of the
// [go.jacobcolvin.com/niceyaml] package documentation describes that
// limit, and [Encoder.Encode] describes the error. A marshaler's YAML and
// an AST node in the value can hold such aliases.
//
// With the limit off, the encoder writes such a document. A decode of the
// output then fails unless its [niceyaml.Source] turns the limit off too.
// A program that encodes the AST of a Source passes the setting of that
// Source, as [go.jacobcolvin.com/niceyaml.Source.LimitsAliases] reports
// it:
//
//	err := encoder.New(w).Encode(ctx, file.Docs[0].Body, encoder.WithAliasLimit(src.LimitsAliases()))
//
// Turn the limit off only for a value whose YAML the program trusts, as
// [go.jacobcolvin.com/niceyaml.WithAliasLimit] describes for a Source.
func WithAliasLimit(enabled bool) Option {
	return func(c *config) {
		c.skipAliasLimit = !enabled
	}
}

// WithAutoInt is an [Option] that sets whether the encoder writes a whole
// float with a magnitude of less than one million as an integer, such as
// 1.0 as 1. The default is false, and 1.0 then writes as 1.0. The encoder
// writes a whole float with a magnitude of one million or more with an
// exponent under either setting, such as 1e6 as 1.0e+06.
func WithAutoInt(enabled bool) Option {
	return func(c *config) {
		c.autoInt = enabled
	}
}

// WithYAMLComments is an [Option] that adds the comments in cm to the
// documents of the encode. Each key of cm is a YAML path, such as "$.a.b"
// or "$.items[0]", and the encoder puts its comments on the node that the path
// selects. Build each comment with [yaml.HeadComment], [yaml.LineComment], or
// [yaml.FootComment]. The encoder ignores a nil comment. The last
// WithYAMLComments option replaces the earlier ones, and WithYAMLComments(nil)
// leaves out the comments of those before it.
//
// Given to [New], the option adds cm to every document the [Encoder]
// writes, so a "$" head comment repeats on each document. A stream of
// documents that share their fields can share one map that way. Given to
// [Encoder.Encode], it replaces the map of New for that one document. A
// stream of documents that each have their own comments passes each map to
// the call that writes its document:
//
//	enc := encoder.New(w, encoder.Pretty())
//	for i, v := range values {
//		err := enc.Encode(ctx, v, encoder.WithYAMLComments(comments[i]))
//		if err != nil {
//			return err
//		}
//	}
//
// # Skipped Paths
//
// A path of keys and indexes names one node. So does a path that ends in
// "[*]", which names the sequence it steps into. When such a path does not
// select a node in the document, the encoder skips its comments. It still
// checks their texts. These paths do not select a node:
//
//   - A path to a key that its mapping does not have.
//   - A path to an index past the end of its sequence.
//   - A path that steps into a node of another kind, such as an index into
//     a mapping or a key of a scalar or a null.
//   - A path that steps into a value that has an anchor or a tag, or into
//     an alias. A go-yaml path selects such a value and does not select
//     the keys and items in it. A struct field with the anchor option in
//     its yaml tag encodes to such a value. So does a struct with an
//     inline field that has the anchor option.
//
// One comment map thus serves documents with different contents, and a
// value that lost a commented entry still encodes. An index path names a
// position in a sequence, so the encoder puts its comment on the item that
// holds that position in the document.
//
// # Refused Comments
//
// [Encoder.Encode] returns an error that matches [ErrComment] and does not
// write the document when any of these holds:
//
//   - A key is not a YAML path.
//   - A comment has a position that go-yaml does not define.
//   - A comment text holds a byte that is not UTF-8, such as 0xff. YAML
//     cannot hold such a byte, and go-yaml writes the text byte for byte.
//     The encode fails even when the path does not select a node.
//   - A comment text holds a line break ("\n", "\r", or "\r\n"). Go-yaml
//     writes a comment as "#" and its text, so the rest of the text after
//     the line break becomes YAML content. Write a comment of more than
//     one line as one text per line in [yaml.Comment.Texts]. The encode
//     fails even when the path does not select a node.
//   - A comment text holds a character that YAML does not allow in a text,
//     such as U+0001 or U+007F. A comment does not have an escape, so YAML
//     cannot hold such a text. The encode fails even when the path does not
//     select a node.
//   - The selected node cannot hold a comment in that position.
//   - A line comment or a foot comment selects a node inside a flow
//     mapping or a flow sequence, such as a value of a mapping that
//     [WithFlow] writes. The encoder writes a flow collection on one line.
//     A line comment inside it, or a foot comment inside a flow mapping,
//     turns the closing bracket or brace into comment text. Go-yaml does
//     not write the foot comment of an item of a flow sequence.
//   - A head comment selects an item of a flow sequence other than the
//     first item of a root sequence. Go-yaml writes a flow sequence on one
//     line and does not write the head comment of an item.
//   - A head comment selects the first key-value pair of a flow mapping
//     that is not the root. Go-yaml writes that comment right after the
//     "{", where YAML does not open a comment.
//   - A foot comment selects a root sequence that the encoder writes in
//     flow style or that is empty, as with the path "$". Go-yaml does not
//     write the foot comment of such a sequence.
//   - A foot comment selects a root mapping that the encoder writes in
//     flow style or that is empty, as with the path "$". Go-yaml does not
//     write the foot comment of such a mapping.
//   - A path names a group of nodes. A recursive step names a group, as in
//     "$..name". So does "[*]" with a step after it, as in
//     "$.items[*].name". No position holds a comment on a group, so the
//     encode fails even when the group is empty.
//
// The encoder skips a path that names a group in a document where a step
// before the group does not select a node. It also skips the path where
// "[*]" or a step after it steps into a node of another kind, such as
// "[*]" into a scalar or a null. It skips the path where a step after
// "[*]" steps to an index past the end of a sequence. A step after "[*]"
// to a key that an item does not have is not such a step, so that encode
// fails. The encoder still checks the texts of each path that it skips.
//
// Encode checks the keys of cm, the positions, and the texts before it encodes
// the value. So a comment map with a fault in any of them fails every document
// it applies to.
//
// # Shared Places
//
// When two comments of cm share one place, the encoder writes the texts of
// both there, as one comment. Two comments of one position at one path share a
// place. So do some comments at two paths, such as foot comments at "$[0]" and
// "$[1]", which the encoder writes below the sequence. The texts follow the
// byte order of the keys of cm, so "$[10]" comes before "$[9]", and then the
// order of each slice. A comment of cm still replaces a comment that the value
// holds in that place, such as a comment line in the YAML of a marshaler.
//
// # Differences from WithComment
//
// The paths are those of [yaml.WithComment], except that the encoder also
// reads a path with a `\` escape in a quoted step before a later step,
// such as `$.foo.'bar.baz\'s value'.hoge`. [yaml.WithComment] refuses such
// a path. The placement of each comment is that of [yaml.WithComment],
// except for these comments:
//
//   - [yaml.WithComment] writes the line comment of a flow sequence under
//     a block mapping key between the key and the sequence, as in `a # x:
//     []`. The sequence then becomes comment text. The encoder writes the
//     comment after the sequence, as in `a: [] # x`. Go-yaml writes an
//     empty sequence in flow style.
//   - [yaml.WithComment] writes a line comment inside a flow collection, as in
//     `{a: 1 # x}`. It writes a foot comment inside a flow mapping on a new
//     line before the `}`. It drops the foot comment of an item of a flow
//     sequence and of a flow or empty root sequence. The encoder fails on each
//     of these comments.
//   - [yaml.WithComment] drops the head comment of an item of a flow
//     sequence. The encoder writes the head comment of the first item of a
//     flow root sequence on the line above the sequence. It fails on the
//     head comment of any other item.
//   - [yaml.WithComment] writes the head comment of the first key-value
//     pair of a flow mapping right after the "{", as in `{# c\na: 1}`.
//     YAML does not open a comment there. The encoder writes that comment
//     on the line above a flow root mapping, and it fails on it in any
//     other flow mapping.
//   - [yaml.WithComment] drops the line comment of a scalar or a flow
//     collection that has an anchor or a tag. The encoder writes the
//     comment after the value, as in `k: !!str x # c` or `k: &a [1] # c`.
//     As with [yaml.WithComment], the line comment of a block mapping or a
//     block sequence that has an anchor or a tag does not reach the
//     output. The encoder writes such a collection on the lines after its
//     anchor or tag, and no comment can follow the anchor or the tag.
//   - [yaml.WithComment] drops the line comment of an alias. The encoder
//     writes the comment after the alias, as in `b: *x # c`.
//   - [yaml.WithComment] fails on the line comment of a sequence at the
//     root or as an item of a block sequence. The encoder writes the
//     comment of a block sequence where it writes that of a block mapping. For
//     a root sequence, that place is above the first item, as in `# c` above
//     `- 1`. For an item, it is after the dash, as in `- # c`. The encoder
//     writes the comment of a flow or empty sequence after the `]`, as in `[]
//     # c`.
//   - [yaml.WithComment] writes the "$" head comment of a flow or empty root
//     mapping after the closing brace, as in `{} # h`. It keeps only the later
//     of a "$" head comment and a "$" line comment of any root mapping. The
//     encoder writes the head comment on the line above the mapping and keeps
//     the line comment too.
//   - [yaml.WithComment] drops the "$" head comment of a flow root
//     sequence and panics on that of an empty root sequence. With a "$[0]"
//     head comment on a block root sequence, it keeps only one of the two.
//     The encoder writes the "$" head comment on the line above the
//     sequence and keeps the "$[0]" one too.
//   - [yaml.WithComment] fails on the "$" head comment of a root scalar,
//     or of a root under a tag or an anchor, as in `unsupported comment
//     head position for String`. The encoder writes the comment on the
//     line above the root, as in `# h` above `x`.
//   - [yaml.WithComment] drops a foot comment at "$" of a root mapping.
//     The encoder writes it below the last entry of a block mapping, as in
//     `b: 2` followed by `# f`, and fails on a flow or empty mapping.
//   - [yaml.WithComment] writes each text of a line comment after the
//     first on a line of its own. The line starts at the first column, or
//     after the `-` of the outermost block sequence item that holds the
//     entry. A decode of the output can file that line at another path,
//     such as at the path of the mapping that holds the entry. The encoder
//     starts such a line below the value of a mapping entry at the column
//     of the key, as in `b: 1 # x` above `# y` at the column of `b`. Above
//     a block sequence under a key, it starts the line at the column of
//     the `-`.
//   - [yaml.WithComment] misplaces the line comment of a block mapping below
//     a blank line. The YAML of a marshaler can hold such a blank line
//     between a key and its mapping, or above an item of a block sequence.
//     For a mapping under a key, it writes the comment at the first column.
//     When that key is in an item of a block sequence, the output loses the
//     "#" of the comment or the whole comment. For a mapping that is an
//     item, it writes the comment after the `-` and the entries too far to
//     the right. The encoder writes the comment above the blank line, at the
//     column of the first key or after the `-` of the item. The entries keep
//     their columns.
//   - [yaml.WithComment] keeps one of the comments that share one place. It
//     keeps the last comment of a path. For two paths, it keeps the comment of
//     the path it applies last, which changes from run to run. The encoder
//     writes the texts of each.
//
// A root block mapping does not have a line of its own. The encoder writes the
// "$" line comment of a root block mapping without an anchor or a tag on the
// line above its first entry, as [yaml.WithComment] does. A decode of the
// output reads the comment as the head comment of the first key.
//
// # Key Names
//
// A path names each key by the name that a decode into an any value gives the
// key, as [go.jacobcolvin.com/niceyaml.Node.YAMLComments] does. So the path
// "$.1" selects the value of `0x1: 2`, and "$.'1.5'" selects that of `1.50:
// 2`. The path "$.0x1" selects the value of `"0x1": 2`. The path "$.a" selects
// the value of `!!str a: 2`, of `&x a: 2`, and of `{? "a" : 2}`. A path names
// an alias key the same way. When two keys of a mapping have one name, as 1
// and "1" do, the path selects the value of the first one.
//
// [yaml.WithComment] compares a path with the text of the first token of
// the key instead. So there "$.0x1" selects the value of `0x1: 2`, and
// "$.1" does not. For a key such as `!!str a`, that token is the tag, the
// "&", the "*", or the "?", so [yaml.WithComment] skips the path. It strips
// single quotes from around the text of a key, so it takes the key
// `"'x'"` for x. It fails on a path past a key such as `'"x'`, whose text
// starts with a double quote and is not a quoted string.
//
// [Encoder.Encode] writes the key after the "?" of an explicit key in a
// block mapping as an implicit key when the key does not hold a
// collection. So a path also reaches that key. Encode keeps the "?" of an
// explicit key that holds a collection, and it skips a path to that key.
// A key of a Go map, a [yaml.MapSlice], or a [yaml.MapItem] whose node is
// a collection, such as an array or a struct key, writes as such a key. So
// Encode skips a path to it too. It also skips a path to an alias key that
// reads a collection. Encode still checks the texts of such a path.
//
// The step "?", as in "$.?", names only the key "?" of a mapping.
// [yaml.WithComment] puts the comments of such a path on the value of the
// first explicit key that has its "?" in the output, unless the key "?"
// comes before that key.
//
// # Errors
//
// For a key that is not a path, the error wraps [yaml.ErrInvalidPathString].
// The other errors of go-yaml remain in the chain. Of the paths that do not
// select a node, [yaml.WithComment] skips only a path to a key that its
// mapping does not have. It fails on the others.
//
// # Literal Blocks
//
// As with [yaml.WithComment], a line comment on a string that go-yaml writes
// as a literal block does not reach the output. A literal or folded block in
// the YAML that a marshaler returns is the exception. Encode writes its line
// comment after the header of the block, as in `k: |- # c`. Encode
// double-quotes the text of such a block when the text ends in more than one
// line break or the comment has more than one line. The comment then follows
// the quotes.
func WithYAMLComments(cm yaml.CommentMap) Option {
	return func(c *config) {
		c.comments = cm
	}
}

// New creates a new [*Encoder] that writes to w. The options apply to
// every document the encoder writes.
func New(w io.Writer, opts ...Option) *Encoder {
	return &Encoder{w: w, cfg: newConfig(opts)}
}

// docEncoder encodes one document under the settings of a config.
//
// Create instances with [newDocEncoder].
type docEncoder struct {
	// Holds the comments of the document, keyed by YAML path.
	comments yaml.CommentMap
	// Holds the go-yaml options of the encode, the options that register
	// the marshalers last.
	opts []yamlencode.EncodeOption
	// Holds the spaces per indentation level of the encode.
	indent int
}

// newDocEncoder creates a new [*docEncoder] with the settings of c.
func newDocEncoder(c config) *docEncoder {
	d := &docEncoder{comments: c.comments, indent: c.indent}
	if d.indent == 0 {
		d.indent = yamlencode.DefaultIndentSpaces
	}

	// The value that the function of a type returns encodes with the same
	// options, so the functions of the encoder reach it too. The
	// marshalers of the options come after the marshalers of AST nodes. A
	// function of the options for a type of node thus replaces the
	// marshaler of the encoder.
	d.opts = append(c.yamlOptions(), astMarshalers()...)

	// The refusals of types such as niceyaml.Node come ahead of the marshalers
	// of the options too. So a function of the options for such a type
	// replaces its refusal.
	d.opts = append(d.opts, marshaler.Refusals()...)

	// The encoder of marshalText runs inside the encoder of the document. The
	// two share the values that they are inside, so they find a value that
	// contains itself through the function of a type.
	d.opts = append(d.opts, yamlencode.ShareOpenValues())
	d.opts = append(d.opts, c.marshalers.YAMLOptions(d.marshalText)...)

	return d
}

// Encode encodes v as YAML and writes it to the underlying writer as one
// document. Every document after the first starts with a "---" separator.
//
// The options apply to this document only, after the options of [New], as
// if they came last in the call to New. A [WithIndent] of the call
// replaces the indent of New for this document. A [WithMarshalers] of the
// call adds its marshalers after those of New.
//
// A stream of documents that each have their own comments, such as the
// documents of a file that [go.jacobcolvin.com/niceyaml.Node.YAMLComments]
// read, passes each map with [WithYAMLComments] to the call that writes
// its document. WithYAMLComments of a call replaces the map of New for its
// document, and WithYAMLComments(nil) writes the document without the
// comments of New.
//
// Encode makes one Write call for each document, separator included, and
// does not buffer output, so the document has reached the writer when
// Encode returns. Each document defines its own anchors, so a later
// document never aliases an anchor from an earlier one.
//
// When the writer refuses a write, Encode returns an error that matches
// [ErrWrite], and every later call returns that same error without
// encoding v. The encoder passes ctx to every marshaler that accepts one,
// such as a [yaml.InterfaceMarshalerContext] or a function of
// [CustomMarshaler]. It does not call a function that
// [yaml.RegisterCustomMarshalerContext] registers.
//
// # Types of Niceyaml
//
// A [go.jacobcolvin.com/niceyaml.Node], a
// [go.jacobcolvin.com/niceyaml.Source], a
// [go.jacobcolvin.com/niceyaml/edit.Node], and a
// [go.jacobcolvin.com/niceyaml/edit.Doc] each encode as the value that they
// decode to, as [go.jacobcolvin.com/niceyaml.Node.MarshalYAML] describes. The
// encode does not write the comments, the quotes, or the block and flow styles
// of their text. Of the tags of their text, it writes only !!binary and
// !!timestamp.
//
// A program holds each of these types behind a pointer. A value of one of
// them that is not behind a pointer, such as an element of a
// []niceyaml.Node, fails the encode with an error that names the pointer
// type to hold. The zero value encodes as null, because a decode leaves it
// in a field whose key the document does not hold. An omitempty or an
// omitzero option of a field omits the zero value alone. A function of
// [CustomMarshaler] for the type writes both values. Without such a
// function, a pointer to a zero value of one of these types encodes as
// null.
//
// # Strings and Floats
//
// Encode double-quotes each string that go-yaml otherwise writes unquoted or
// as a literal block in a form that reads back as a different value or does
// not parse. Such strings include ".inf", a one-line string with a tab, and
// any string with a carriage return. Encode also double-quotes a string
// without a tag that the core schema of YAML 1.2 reads as another value when
// it is unquoted. An example is "1e3", which go-yaml reads as a string and
// YAML 1.2 reads as a float. The tag of a scalar in the YAML that a marshaler
// returns decides how a reader reads the scalar. So Encode does not quote a
// tagged scalar for such a text.
//
// A decode reads a written null under "!!str" or "!!binary" by its text, so
// "!!str ~" reads "~". Go-yaml writes every written null as "null", which
// reads back as "null". So Encode writes the text of such a null in double
// quotes, as in "!!str \"~\"", for a marshaler's YAML and for an AST node in
// v. It does so under an anchor below the tag too.
//
// Encode writes each float with an exponent with a decimal point too, so
// 1000000.0 writes as 1.0e+06 and 0.00001 as 1.0e-05. Go-yaml's encoder
// writes such a float in the form of [strconv.FormatFloat], such as 1e+06.
// Go-yaml reads that text as a string.
//
// YAML allows only its printable characters in a text. Encode
// double-quotes each UTF-8 string that holds another character, such as
// U+0001 or U+007F, and the quotes write that character as an escape.
//
// # Block Scalars
//
// Encode writes each literal or folded block in the YAML that a marshaler
// returns as a string that holds the text of the block. Encode writes each
// block of an AST node in v the same way. The string holds the value of
// the block, with each line break at the end of that value. Encode indents
// that string as it does a Go string. It writes a string with a line break
// as a literal block wherever a literal block of its text reads back. It
// does so even where go-yaml double-quotes a Go string of the same text, such
// as one that holds ": ".
//
// Encode double-quotes the string in a flow collection and as a key with a
// line break. It does the same with a plain string with a line break in the
// YAML or in the node. It also double-quotes the string where a literal block
// of its text does not read back. Outside a flow collection, it writes a
// string without a line break as it writes a Go string of that text. So the
// block reads back wherever it sits. The string loses the folded style and the
// indentation indicator of the block. Encode writes a line comment from
// [WithYAMLComments] on such a block after the header of the block, as that
// option describes.
//
// YAML folds a line break in single quotes. So Encode also double-quotes a
// single-quoted string with a line break in a marshaler's YAML or in an AST
// node in v.
//
// # Collections and Empty Nodes
//
// The outermost block collection of a marshaler's YAML starts where Encode
// starts a collection of its own. A collection inside that one keeps its
// indentation relative to it. YAML forbids block style in a flow
// collection, such as one that [WithFlow] produces. Encode writes each
// collection there in flow style, and it quotes the strings in that
// collection by the rules of a flow collection. A flow collection takes
// one line, so Encode drops the blank lines of the marshaler's YAML from it.
//
// Go-yaml does not write any text for an empty node. In a flow collection,
// Encode writes an empty node as null. Under the tag of a scalar type,
// such as !!str, it writes an empty quoted string under the tag, as in
// "[!!str \"\"]". It does so under an anchor below the tag too, as in
// "[!!str &a \"\"]".
//
// Go-yaml reads an empty node under any other tag, such as !!map or a custom
// tag, as null. So Encode drops such a tag from an empty node in a flow
// collection. It keeps an anchor below the tag, as in "{a: &a null}" for
// "{a: !t &a }".
//
// A decode of go-yaml refuses an empty node under the !!binary tag in block
// style too. Encode writes an empty quoted string under that tag in every
// style, and go-yaml reads that string as empty bytes.
//
// # Explicit Keys
//
// Outside a flow collection, Encode writes each explicit key that does not
// hold a collection, as in "? 1", without its "?". A marshaler's YAML and
// an AST node in v can hold such a key. Encode quotes the key by the rules
// of an implicit key. Go-yaml writes the value of an explicit key on the
// line of the key, as in "? 1: 2", and reads that line as the key 1 with
// the value 2. YAML 1.2 reads it as a key that holds the mapping {1: 2},
// with a null value. In a flow collection, Encode keeps the "?", because
// YAML 1.2 reads "{? 1: 2}" as the key 1 with the value 2.
//
// Outside a flow collection, Encode keeps the "?" of an explicit key that
// holds a collection. It writes the ":" of such a key on the line below
// the key, at the column of the "?", as in "? [a]\n: c". A decode of
// niceyaml reads that text as the key [a] with the value c. The function
// [yaml.Unmarshal] refuses it, because go-yaml's parser refuses the ":"
// after the "]" or the "}" of such a key. Go-yaml's parser refuses the
// implicit key "[a]: c" too.
//
// Encode writes a block sequence key on the line below the "?", as in
// `? \n  - a\n: c`. It writes a block mapping key there too, as in
// `? \n  a: b\n: c`.
//
// Under a tag or an anchor, Encode writes a mapping key in flow style when an
// entry of the mapping has an explicit key or a collection key, as in
// "? !t {? [a]: b}\n: c". When such an entry comes first, a decode reads its
// "?" in block style as the start of the node of the outer key. The decode then
// refuses the text or does not find the anchor.
//
// # Collection Keys
//
// Encode writes each map key whose node is a collection as an explicit
// key, with or without a tag or an anchor on the collection. A Go array, a
// struct, and a marshaler that returns a sequence or a mapping give such a
// node. So do marshaler texts such as "!t [a]" or "&x {a: b}". The key
// [2]int{1, 2} writes as "? [1, 2]\n: x" in a block mapping, and the key "!t
// [a]" writes as "{? !t [a]: c}" in a flow mapping.
//
// Go-yaml writes a bare collection key as the string that fmt prints for the
// Go value, as in "\"[1 2]\": x". It writes a collection key under a tag or an
// anchor as an implicit key, as in "!t [a]: c". Go-yaml's parser refuses that
// key. A decode of niceyaml reads a block collection under the tag as a
// collection of its own. It reads "!t\n- a: c" as a sequence that holds the
// mapping {a: c}.
//
// Go-yaml's parser refuses a block collection in an explicit key, as in "? -
// a", though YAML allows one. So Encode writes the collection of such a key in
// flow style, as it writes each collection in a flow collection. A decode does
// not read such a key back as the Go key.
//
// # Empty Keys
//
// Go-yaml does not read an empty implicit key under the tag of a collection or
// under a custom tag, such as "!!map" or "!t". Go-yaml reads the empty node
// under such a tag as null. So Encode writes such a key in block style as
// null, as in "null: c" for "!t : c" and for "? !t\n: c".
//
// Go-yaml does not read an empty implicit key under an anchor either. The
// go-yaml printer writes only the anchor for such a key, as in "&a: c". YAML
// 1.2 reads that line as the anchor "a:" on the scalar c. So Encode writes the
// empty node of such a key in block style as null too. It writes "&a null: c"
// for "&a : c", for "!t &a : c", and for "? !t &a\n: c". It keeps a tag such
// as "!!str" before the anchor. A decode reads "!!str null" as "null". So
// under "!!str" or "!!binary", Encode writes the empty string in place of
// null, as in "!!str &a \"\": c" for "? !!str &a\n: c".
//
// In a flow mapping, YAML 1.2 reads "{&a: c}" as the anchor "a:" on the key c.
// So Encode writes "{&a null: c}" for "{&a : c}", with the empty node of the
// anchored key as null. It does the same for an explicit key, as in "{? &a
// null: c}". It drops a collection tag or a custom tag above the anchor of
// such a key, as it does in block style. So "? !!merge &a\n: c" in a flow
// mapping gives "{? &a null: c}". A marshaler's YAML and an AST node in v can
// hold each of these keys.
//
// # Alias Keys
//
// Encode writes a space between an alias that is a key and the ":" of the key,
// as in "*a : c". It writes the space after an alias key with a tag on it too,
// as in "!!str *a : c". A marshaler's YAML can hold such a key. YAML 1.2
// allows ":" in the name of an anchor. So go-yaml and other YAML 1.2 parsers
// read "*a: c" as the alias of "a:" and reject that line.
//
// An AST node in v can hold such a key too, in a block or a flow mapping, and
// as an explicit key such as "? *a". Encode writes the space for a node
// anywhere in v, such as v itself, an entry of a map[string]any, or a field of
// type [ast.Node]. It does not change the node.
//
// # Refused Values
//
// Encode returns an error that matches [ErrEncode] when v does not encode to
// YAML. A value of a type go-yaml does not encode and a marshaler that returns
// an error are such values, also as a map key. So is a string that is not
// UTF-8, as a value or as a key, because YAML cannot hold such a string. A
// marshaler that returns such a string as its value, such as a function of
// [CustomMarshaler], fails the encode too. So does an AST node that holds such
// a string, also as the name of an anchor or an alias.
//
// A marshaler's YAML is text, and Encode reads each byte of that text that is
// not UTF-8 as U+FFFD. A value is one node, so a marshaler's YAML of more than
// one document with a node fails. Go-yaml's parser reads a directive as a
// document of its own, so a marshaler's YAML with a directive fails too, as in
// `%YAML 1.2\n---\na: 1`.
//
// Encode decodes the text of each document before it writes the text. It fails
// on a document that a decode of niceyaml refuses, as [ErrEncode] describes.
// Its own checks find these refusals first, with a message that names each of
// them:
//
//   - An empty node under the !!bool, !!int, !!float, or !!timestamp tag.
//   - A scalar that its tag does not convert, as in "a: !!int x".
//   - A mapping or a sequence under a scalar tag that go-yaml reserves, as
//     in "p: !!str [1]".
//   - A "<<" merge key whose value is not a mapping or a sequence of
//     mappings, as in "z: {<<: 1}".
//   - An alias without an anchor of its name before it, as in "*x" alone.
//
// Encode reads a marshaler's YAML as a decode reads a text, so "{a: b c:
// d}" fails too. The decode of the document refuses the rest. Its error
// holds the message of the decode and the path of the problem, without the
// position in the text that the caller does not see. Apart from the alias
// limit, the error does not wrap the error of the decode.
//
// Encode follows anchors and aliases as a decode does. So "k: &k x\na:
// !!int *k" fails, and so do "k: &k\na: !!int *k" and "a: &k [1]\nb: !!str
// *k". A decode reads an alias inside its own anchor as null, so Encode
// writes "a: &k [!!str *k]". The merge key of "x: &x {s: &s [*x]}\nz: {<<:
// *s}" reads the entry *x as null, so that text fails.
//
// A decode merges a mapping under a scalar tag as the value of a "<<"
// merge key, so Encode writes "<<: !!str {a: 1}". An alias that reads such
// a merged value as a value fails, as in "<<: &n [!!str {a: 1}]\nz: *n". A
// merge key that enters its own anchor again fails, as in "m: &m {<<: *m}"
// and "m: &m [*m]\nz: {<<: *m}". An alias of an anchor in a reference document
// from [WithReferences] reads the value of that anchor. So "z: {<<: *n}" fails
// with the reference "s: &n [1]".
//
// The decode of the document applies the alias limit of a decode of niceyaml.
// The Alias Limit section of the [go.jacobcolvin.com/niceyaml] package
// documentation describes that limit. A chain of eight anchors fails when each
// anchor lists ten aliases of the anchor before it. A decode weighs an alias
// of a reference anchor whose aliases loop back to its own name past the
// limit. So "z: *m" and "z: {<<: *m}" fail with the reference "m: &m {k: *m}",
// but "m: &m {k: *m}\nz: *m" encodes.
//
// The error matches [go.jacobcolvin.com/niceyaml.ErrExcessiveAliasing] too.
// Encode does not take the Source of an AST node. So it applies the limit even
// when [go.jacobcolvin.com/niceyaml.WithAliasLimit] turned the limit off for
// that Source. [WithAliasLimit] set to false turns the limit off for the
// encode.
//
// Encode takes a tag with a named handle such as "!e!" that no %TAG directive
// of the YAML declares. The document that gets the value can declare the
// handle. The edit package checks the handles of the edited document. Encode
// also takes a mapping with two keys that a decode reads as one, such as the
// int 1 and the string "1" of a map[any]any. The Source that reads the
// document decides whether it allows such keys.
//
// Encode returns an error for a value that contains itself through a
// pointer, a map, or a slice, or through the value that a marshaler
// returns. A struct whose field points to the struct is one, also when the
// field has the anchor option. A decode reads an alias inside its own
// anchor as null, so such an alias does not read back as the value. An
// encode nests at most 10,000 marshalers, each inside the value that
// another returns, so a marshaler that returns an equal value each time
// fails too. A marshaler that calls [Marshal] starts an encode of its own,
// so Encode does not find a value that contains itself through that call.
// An AST node that contains itself fails as well, such as a mapping that a
// program sets as the value of one of its own entries.
//
// # AST Nodes
//
// Encode drops every comment of an AST node in v, as it drops the comments of
// a marshaler's YAML. So the node of "[a # c\n, b]" writes as "[a, b]".
//
// Go-yaml's parser reads an explicit key that is a literal or folded block of
// only blank lines as two entries. For "? |\n\n: 1", it gives the key "" an
// empty value and adds the key "\n" with the value 1. Encode writes the one
// entry of the source for such a pair, as in "\"\": 1". The source does not
// hold the key "\n". So Encode fails when a program changed the value of the
// first entry or removed that entry. It also fails for a node that go-yaml's
// parser read from "a: |\n\n: 1", which holds an empty key below such a block.
//
// An AST node fails when a decode refuses its printed text. A program can
// build such a node, as when it puts the plain string "b: c" under the key
// k. Go-yaml's printer writes that string without quotes, as in "k: b: c".
//
// A program can also give a key of a block mapping a value from another
// column, such as a node of another document. A collection or a block scalar
// can then sit too far left for the key. Encode writes a block collection or a
// block scalar there two columns right of the key. It writes a flow collection
// on the line of the key. So the root of "b: 1" as the value of a writes as
// "a:\n  b: 1".
//
// Encode also moves a collection that sits too far left after the "?" of an
// explicit key. A block mapping then sits right of the "?", and so do the
// later lines of a flow collection. A block sequence can sit at the column of
// the "?".
//
// A program can also put a block collection, or a flow collection of more than
// one line, under a tag or an anchor of a key without a "?". Encode writes the
// "?" of such a key, as in "? !t\n  b: 1\n: c".
//
// A program can also put an [*ast.MappingValueNode] without a mapping under
// a tag or an anchor. Encode writes the mapping that holds only that entry
// there, as in "- &x\n  b: 1". So an alias of the anchor reads the mapping.
// Encode also writes that mapping for such an entry as the value of a key.
// The mapping has the style of the entry. So the entry "b: 1" as the value
// of a writes as "a: {b: 1}" when its IsFlowStyle field is true. Otherwise
// it writes as "a:\n  b: 1".
//
// An entry with an explicit key can have its IsFlowStyle field set to true
// outside a flow collection. Encode writes such an entry in block style. The
// entry can be the root or an entry of a block sequence or a block mapping, or
// it can stand after the "?" of another explicit key. So the entry "? A\n: 1"
// writes as "- A: 1" in a block sequence.
//
// A program can also remove every entry of a block mapping or a block
// sequence. Encode writes the empty collection on the line of its key, as in
// "a: {}" and "a: []". It writes a block sequence that holds only nil
// entries as "[]" too.
//
// A program can also put a block scalar in a flow collection, which cannot
// hold one. Encode writes the text of the block there as a string in
// double quotes, as in "{a: \"p\\nq\"}". A flow collection cannot hold a
// block mapping or a block sequence either, so Encode writes one there in
// flow style. For example, the root of "- 1\n- 2" as the value of a in
// "{a: 1}" writes as "{a: [1, 2]}". A plain string of a block collection
// can hold text that has another meaning in a flow collection, such as the
// "," in "x, y". Encode double-quotes such a string there, as in
// "{a: \"x, y\"}". It writes a plain string such as "b: c" without quotes
// there too.
//
// A program can also put a whole [*ast.DocumentNode] in an AST node. The
// document can be the value of a key, an entry of a sequence, or the node
// under a tag or an anchor. It can also be the node after the "?" of an
// explicit key. Encode writes the body of the document there, without the
// "---" and "..." markers. It writes null there for a document that is
// empty or holds only comments. Under a "!!str" or "!!binary" tag, such a
// document writes as the empty string. Under every other tag, it writes as
// an empty node does, as in "a: !t", because a decode reads "!t null" as
// the string "null".
//
// A program can add an entry from any column to a block mapping, such as an
// entry of another document or of a flow mapping. Encode writes each entry
// of a block mapping at the column of the first entry. So "- a: 1" with
// the entry of "b: 2" added to its mapping writes as "- a: 1\n  b: 2".
//
// # Anchors
//
// Encode writes a later use of a pointer in a struct field with the anchor
// option, such as `yaml:"a,anchor=x"`, as an alias of the anchor. It does so
// only for a pointer to the same value. A pointer to the first field of an
// anchored struct has the address of the struct but points to a value of
// another type. So Encode writes that pointer in full.
//
// Encode also writes a pointer in full, without the anchors of its fields,
// when the alias reads another value. The alias does so inside and after a
// later anchor of the same name. An alias reads the last anchor of its name
// before it. So it also reads another value when the value of the anchor holds
// an anchor of the same name. It also reads another value when the anchor of a
// field tagged `yaml:",inline,anchor"` sits on a mapping that holds other
// entries than those of the field. In a field tagged `yaml:",inline"`, the
// pointer in full leaves out each key that another field of the struct has,
// also when Encode omits that field.
//
// # Inline Fields
//
// A field tagged `yaml:",inline,alias"` keeps the merge of the alias, as in
// "<<: *x". It does so when the last anchor of the name holds a pointer of the
// same type to a deeply equal value. The anchor of a field tagged
// `yaml:",inline,anchor"` can sit on a mapping that also holds entries of
// other fields. Encode keeps the merge of such an anchor when the pointer
// leads to a struct and the mapping holds every entry that the pointer
// wrote. It writes the pointer in full when another field replaced one of
// these entries, or when the pointer leads to a map. The same rules hold for
// the pointer of a field tagged `yaml:",inline"` inside the
// `yaml:",inline,alias"` field.
//
// When the pointer wrote a "<<" key, or shares that of an earlier field,
// another field can replace an entry of that merge. Encode then also writes
// the pointer in full when another field wrote a key that a field of the
// struct has. When the struct holds an inline map or marshaler, any key of
// another field has this effect. So does any key when an inline interface
// field holds a struct whose `yaml:",inline,alias"` field holds a value. A key
// of an inline field does not count when the pointer itself holds the same
// entry outside the merge. Beside such a key, Encode still writes the alias
// when the type of the struct, or a type nested in it, has a field tagged
// `yaml:",inline,alias"`.
//
// Two fields of a struct tagged `yaml:",inline"` can hold the same key. When
// both write the key with the same value, Encode writes the entry once, and a
// decode reads it into both fields. When they write different values, Encode
// returns an error that names the key. Encode compares two values of different
// types by the YAML that it writes for them, so the int 1 and the float 1.0
// differ. Two such values also differ when that YAML holds an anchor or an
// alias.
//
// When only one of the two fields writes the key, itself or through a merge of
// an alias, Encode does not return an error. A decode then reads the entry into
// the other field too, and it fails when the entry does not fit the type of
// that field. A field does not write the key when it omits its zero value, is
// a nil pointer, or is a map without the key.
//
// Encode does not compare the entries of a pointer that an anchor holds,
// whether it writes the pointer as a merge of an alias or in full. An entry of
// the other field then replaces the entry of the pointer, so a decode reads
// the value of the other field into both. A field tagged
// `yaml:",inline,alias"` still reads its own value, because a decode reads the
// field only from the merge. When a field beside a merge omits its zero value,
// a decode reads the merged value of its key into that field.
//
// An entry of a `yaml:",inline"` field can have the key of another field of
// the struct. Encode then leaves out the entry of the inline field. When the
// value of the inline field has a marshaler or is an [ast.Node], the entry can
// hold an anchor. Encode returns an error that names the alias when an alias in
// another entry of the same YAML or node reads that anchor. An example is the
// text "c: &x 1\ne: *x" beside a field with the key c. The encode also fails
// when another anchor x holds an equal value. The error covers only an anchor
// and an alias in the YAML of one marshaler or in one node. An alias elsewhere
// of an anchor that Encode leaves out can read another value without an error.
//
// A mapping holds one "<<" key. So Encode writes the pointer of one inline
// field of a struct as a merge of an alias, as in "<<: *x". It writes the
// pointer of each later inline field in full. When two pointers in full hold
// the same key, the mapping keeps the first entry of the key. Encode fails
// when these rules still put two "<<" keys into the mapping, such as for two
// `yaml:",inline,alias"` fields that merge aliases of two different values.
// The key of a field tagged `yaml:"<<"` counts as one of them.
//
// A `yaml:",inline"` field and a `yaml:",inline,alias"` field can hold one
// anchored pointer, whose struct has a `yaml:",inline,alias"` field with an
// anchored pointer of its own. Encode then writes one merge of the outer
// pointer for both fields. It fails when that merge can change a
// `yaml:",inline,alias"` field inside the struct at any depth. The merge can
// change such a field when a struct around the field has a key of the field
// too. It can also change the field when the field and each
// `yaml:",inline,alias"` field beside it hold the zero value. Encode compares
// the names of the keys and not their values, so it can also fail for a value
// that the merge reads back equal.
//
// A field tagged `yaml:",inline"` or `yaml:",inline,alias=x"` leaves the
// "<<" key to an inline field that is tagged `yaml:",inline,alias"` or has a
// marshaler. An inline field inside a `yaml:",inline,alias"` field does not
// leave the key, because a decode reads it only from a merge.
//
// The text in full of a pointer can hold an alias that takes the "<<" key.
// It can also lose the value of a `yaml:",inline,alias"` field in the
// pointer, when a later anchor took the name of that field's alias. An
// earlier inline field leaves the "<<" key to such a pointer. The pointer
// also encodes as a merge beside a marshaler or a `yaml:",inline,alias"` field
// that is nil or whose pointer does not have an anchor. But Encode writes the
// pointer in full when that text keeps an inner field that the merge
// changes.
//
// The struct of an anchored pointer can have a `yaml:",inline,alias"` field
// of its own. In a field tagged `yaml:",inline"`, a merge of the alias sets
// that inner field, because a decode reads it from the "<<" key of the
// mapping. So Encode writes the pointer in full when the inner field holds the
// zero value of its type, such as nil. The text in full leaves out the entries
// of a zero inner field.
//
// A merge of the alias can also change an inner field that holds an anchored
// pointer, or a struct with only such a pointer in an inline field. The inner
// field then reads the entries of the outer struct. One of them can have a key
// that the inner field or its UnmarshalYAML method reads. So Encode writes the
// outer pointer in full, with a merge of the inner one. For example, the
// anchor x can hold the mapping "{w: 5, <<: *y}", and the struct at the anchor
// y can have the key w too. Encode then writes that mapping in place of "<<:
// *x".
//
// A decode sets a field tagged `yaml:",inline,alias"` only from a "<<" key
// that names one alias, and not from plain keys. The same holds for a field
// tagged `yaml:",inline"` inside that field. Encode writes the key for the
// pointer in either field only when an earlier anchor holds the pointer and
// the alias reads its value. Otherwise it writes the entries of the value,
// such as "w: 1" or a merge of a pointer inside the value. The value then
// might not read back, and Encode does not return an error for it.
//
// To write a value that reads back, hold it in a pointer. Set the same
// pointer in an earlier field with an anchor name that no other field has,
// as in `yaml:"base,anchor=base"`. The last anchor of that name before the
// `yaml:",inline,alias"` field must hold the pointer. When the value has a
// `yaml:",inline,alias"` field of its own, the pointer in that field needs
// such an anchor too, in a field before the one that anchors the value.
//
// Encode writes the entries of a struct field tagged `yaml:",inline,anchor=x"`
// beside the other fields of the struct. It writes the anchor x on the mapping
// of the struct. A later use of the pointer in that field encodes as an alias
// only when the mapping holds exactly the entries of the field. The mapping
// must not hold an anchor x inside it either.
//
// A pointer that an earlier anchor x holds encodes in full in the mapping and
// after it. A pointer that the last anchor x inside the mapping holds encodes
// as an alias after the mapping. A pointer that another anchor x inside the
// mapping holds encodes in full after the mapping, and a later field can anchor
// it again.
//
// A mapping holds one anchor, so Encode fails when a second one must sit on
// that mapping. An example is a struct with another inline field that names the
// anchor y, or a struct in a field tagged `yaml:"a,anchor=y"`.
//
// # Aliases of Other Values
//
// Encode writes an alias that might read another value in these cases, and it
// does not return an error for any of them:
//
//   - A field tagged `yaml:",inline,alias"`, or a field tagged
//     `yaml:",inline"` inside it, holds the pointer to a struct of an
//     earlier field tagged `yaml:",inline,anchor"`. Encode writes the
//     merge of the alias also when the mapping of the anchor holds entries
//     of other fields beside every entry of the pointer. The merge then
//     brings in those entries too. Such an entry sets a field of the struct
//     that has its key and that Encode omitted at the anchor, such as a zero
//     field with omitempty. An inline map in the struct reads each of those
//     entries.
//   - A field tagged `yaml:",inline,anchor"` points to a struct whose type,
//     or a type nested in it, has a field tagged `yaml:",inline,alias"`. A
//     later use of the pointer still encodes as an alias when the mapping of
//     the anchor holds every entry of the field and a merge key. The mapping
//     must not hold an anchor of the same name. The merge key counts also when
//     another field wrote it. The alias also reads the entries of the other
//     fields. So a decode can set a `yaml:",inline,alias"` field that was nil.
//     It can also read the key of another field in place of the same key of
//     the merge.
//   - A field tagged `yaml:",inline"` holds an anchored pointer to a struct
//     with a zero `yaml:",inline,alias"` field. The pointer still encodes as
//     a merge of the alias when its text in full loses the value of a
//     `yaml:",inline,alias"` field, or when another `yaml:",inline,alias"`
//     field of the struct holds a value. A decode of the merge then sets the
//     zero field. A pointer in full that merges the value of the other field
//     sets the zero field too.
//   - A field tagged `yaml:",inline"` holds an anchored pointer to a struct
//     with a `yaml:",inline,alias"` field that holds a value. The pointer
//     still encodes as a merge of the alias when the inner field writes an
//     entry other than a merge of one alias. It does so too when a later
//     anchor took the name of that alias. It also does so when no anchor holds
//     the struct in the inner field, and that struct has a
//     `yaml:",inline,alias"` field that holds a value. The inner field then
//     reads the entries of the outer struct.
//   - A field tagged `yaml:",inline"` holds an anchored pointer to a struct
//     with a `yaml:",inline,alias"` field that holds a value. Another
//     `yaml:",inline,alias"` field beside the pointer holds a value without an
//     anchor. A decode can read the value of the other field only from the
//     merge. So the pointer still encodes as a merge of the alias when the
//     other field can read a key of the outer struct. The inner field then
//     reads the entries of the outer struct.
//   - An AST node in v holds an alias of an anchor outside the node, as a
//     field of type [ast.Node] can after a decode. The alias reads the last
//     anchor of its name before it in the output. Without such an anchor, it
//     reads the one that a document of [WithReferences] defines. The anchor
//     that it reads can hold another value than the anchor in the decoded
//     document. For example, a decode of "a: {k: &p 80}\nb: &p 90\nc: {k:
//     *p}" can fill an int field b and ast.Node fields a and c. Encode
//     writes b without its anchor, so the alias in c reads 80 in place of
//     90. To keep the value, encode the Node that
//     [go.jacobcolvin.com/niceyaml.Node.At] returns for c in place of the
//     AST node.
//
// # Errors
//
// An error that matches [ErrEncode] matches [ErrNoNode] too when a value in v
// does not encode to a YAML node. That value is v itself, or an entry of a
// sequence, a key of a map, the value of a map key, or the value of a struct
// field in v. After ctx ended, Encode returns the error of ctx as it is. A
// marshaler can return a context error of its own while ctx lives, and that
// error matches ErrEncode. Encode returns an error that matches [ErrComment]
// for a comment from [WithYAMLComments] that it cannot place. When Encode
// returns an error, it does not write to the writer, except for a refused
// write.
//
// # Panics
//
// A panic in a marshaler of v, in go-yaml's encoder, or in go-yaml's
// printer fails the encode. Such a marshaler can be a MarshalYAML,
// MarshalText, or MarshalJSON method or a function of [CustomMarshaler],
// for a value or for a map key. The error holds a
// [*go.jacobcolvin.com/niceyaml.PanicError] with the value and the stack
// of the panic. Its message reads "encoder panicked: " and the value, as
// in "encoder panicked: boom", whichever of that code panicked. A panic in
// the decode of the text of the document fails the encode with the error
// of that decode, which holds a PanicError too.
//
// A panic is a bug in code, not a fault of v, so
// [go.jacobcolvin.com/niceyaml.IsInvalid] does not report its error.
// Encode returns that error after ctx ended too. The error matches what
// the value of the panic matches, such as ErrEncode for a value that wraps it.
// It does not match [go.jacobcolvin.com/niceyaml.ErrDecode],
// [go.jacobcolvin.com/niceyaml.ErrSyntax], or a decode label of the niceyaml
// package, even when the value matches one. A caller thus tests for the
// PanicError first.
//
// A panic in the writer reaches the caller.
func (e *Encoder) Encode(ctx context.Context, v any, opts ...Option) error {
	var text []byte

	// The guard recovers a panic in every step of the build. Go-yaml calls
	// the marshalers of v, so a panic in one of them unwinds through
	// go-yaml's encoder to the guard.
	err := hook.Guard("encoder", func() error {
		var err error

		text, _, err = e.build(ctx, v, opts, true)

		return err
	})
	if err != nil {
		return err //nolint:wrapcheck // The build and the guard name the cause.
	}

	return e.write(text)
}

// build returns the text of the document that [Encoder.Encode] writes for
// v, without a separator, and the node that it printed for v. The scalars
// of the node hold the values that go-yaml's encoder gave them. The node
// does not hold the head comment at "$" of the root, because build writes
// that comment above the printed text. It returns the errors of Encode,
// except the error of its own write. After a refused write it returns the
// error of that write, and v does not reach go-yaml. It does not recover a
// panic.
//
// Build decodes the text, as [selfDecode] does, when decode is true. The edit
// package checks the text of an encode with its own reads of go-yaml. It
// reports a refusal there as a problem of go-yaml. So its encode sets decode
// to false, and build then checks the text only for the alias limit, as
// [excessiveAliasing] does.
func (e *Encoder) build(ctx context.Context, v any, opts []Option, decode bool) ([]byte, ast.Node, error) {
	// After a refused write, v never reaches go-yaml, so its marshalers do
	// not run and an encoding error cannot hide the write error.
	err := e.writeErr()
	if err != nil {
		return nil, nil, err
	}

	c := e.cfg
	for _, opt := range opts {
		opt(&c)
	}

	d := newDocEncoder(c)

	// A fault in the comment map is an error before v reaches go-yaml, as
	// [parseComments] describes. The WithComment option of go-yaml also fails
	// on a key that is not a path and on a position that go-yaml does not
	// define. It does not refuse a text. The comment map alone decides these
	// errors, so every document that the encoder writes with the same map gets
	// the same answer.
	comments, err := parseComments(d.comments)
	if err != nil {
		return nil, nil, err
	}

	node, blocks, err := d.node(ctx, v, c.refs)
	if err != nil {
		// The value is not at fault when its context ended, so build returns
		// that error as it is. It does the same with an error that already
		// names its cause, such as one of the encode of the value of a
		// marshaler function.
		if contextEnded(ctx, err) || errors.Is(err, ErrEncode) {
			return nil, nil, err
		}

		return nil, nil, fmt.Errorf("%w: %w", ErrEncode, err)
	}

	// The check reads the whole document, because the anchor of an alias
	// can sit in the YAML of another marshaler.
	err = unanchoredAlias(node, c.refs)
	if err != nil {
		return nil, nil, err
	}

	// SetComments runs after the quoting, because the quoting can replace a
	// node.
	head, err := setComments(node, comments, c.refs)
	if err != nil {
		return nil, nil, err
	}

	// A block of a marshaler's YAML keeps its line comment in the output.
	node = commentBlocks(node, blocks)

	text := render(node)

	// The printer writes the comment of a scalar after the value and that of a
	// flow or empty mapping after the closing brace. So build puts the head
	// comment of the root above the text. The check of the text then parses
	// all of it.
	if head != nil {
		text = append([]byte(head.String()+"\n"), text...)
	}

	switch {
	case decode:
		err = selfDecode(ctx, text, c)
	case !c.skipAliasLimit:
		err = excessiveAliasing(node, text, c.refs)
	}

	if err != nil {
		return nil, nil, err
	}

	return text, node, nil
}

// excessiveAliasing returns an error that matches [ErrEncode] and
// [niceyaml.ErrExcessiveAliasing] when the aliases of text expand it past
// the alias limit of a decode, or nil. The decode reads refs as its
// reference documents, and text is the text of node. The check counts the
// aliases as [selfDecode] counts them, without the rest of that decode. A
// text that does not parse passes. So does a node without an alias, and
// the check does not parse its text.
func excessiveAliasing(node ast.Node, text []byte, refs []*niceyaml.Source) error {
	aliased := false

	astnode.Inspect(node, func(n ast.Node) bool {
		_, isAlias := n.(*ast.AliasNode)
		aliased = aliased || isAlias

		return !aliased
	})

	if !aliased {
		return nil
	}

	// Go-yaml's encoder writes the tag and the anchor of a marshaler as they
	// are. So the parse must accept a character that YAML does not allow and a
	// tag with a named handle that no %TAG directive declares.
	anyChar, _ := hook.AnyCharacter.(niceyaml.SourceOption) //nolint:errcheck // The hook holds a SourceOption.
	anyTag, _ := hook.AnyTagHandle.(niceyaml.SourceOption)  //nolint:errcheck // The hook holds a SourceOption.

	doc, err := niceyaml.NewSourceFromBytes(text, niceyaml.WithoutLimits(), niceyaml.WithReferences(refs...),
		anyChar, anyTag).Document()
	if err != nil {
		return nil //nolint:nilerr // The checks of the edit package decide on a text that does not parse.
	}

	err = aliasing.CheckDecode(doc)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrEncode, err)
	}

	return nil
}

// selfDecode returns an error that matches [ErrEncode] when a decode of
// niceyaml refuses text, the text of the document that the encode of c
// writes. The checks of the encode before it refuse each form that they
// know with a message that names the form, and selfDecode refuses the
// rest.
//
// The decode reads the reference documents of c, and it applies the alias
// limit unless [WithAliasLimit] turned the limit off. For aliases that
// expand the text past the limit, the error matches
// [niceyaml.ErrExcessiveAliasing] too. The decode leaves out each check that
// the Source of a reader sets. These checks are the byte limits, the depth
// limit, and the refusal of a key that a mapping repeats. The parse takes a
// tag with a named handle that no %TAG directive of text declares. The
// document that gets the value can declare the handle.
//
// The position of the error of the decode lies in text, which the caller does
// not see. The value is also at fault rather than a document. So the error
// that selfDecode returns holds the message of the error of the decode without
// its position, and it does not wrap that error. After ctx ended, selfDecode
// returns the error of ctx, because the error of the decode binds in text. For
// a panic in the decode, it returns the error of the decode as it is.
func selfDecode(ctx context.Context, text []byte, c config) error {
	anyTag, _ := hook.AnyTagHandle.(niceyaml.SourceOption) //nolint:errcheck // The hook holds a SourceOption.

	src := niceyaml.NewSourceFromBytes(text, niceyaml.WithoutLimits(), niceyaml.WithAllowDuplicateKeys(true),
		niceyaml.WithReferences(c.refs...), niceyaml.WithAliasLimit(!c.skipAliasLimit), anyTag)

	doc, err := src.Document()
	if err != nil {
		return refusedText(src, err)
	}

	// The alias check runs on its own first, so its error does not hold a
	// position. The document keeps the count, so the decode does not count
	// the aliases again.
	err = aliasing.CheckDecode(doc)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrEncode, err)
	}

	var v any

	err = doc.DecodeInto(ctx, &v, niceyaml.WithSelfValidation(false))
	if err == nil {
		return nil
	}

	// The text is not at fault for the error of a context that ended or of
	// a panic in the decode. A marshaler of the value can end ctx while
	// the encode runs, and the decode then fails with the error of ctx.
	if contextEnded(ctx, err) {
		return ctx.Err() //nolint:wrapcheck // The error of the context names its cause.
	}

	if errors.As(err, new(*niceyaml.PanicError)) {
		return err //nolint:wrapcheck // The decode names the cause.
	}

	return refusedText(src, err)
}

// refusedText returns an error that matches [ErrEncode] and holds the
// message of err, the error of a decode of src, the text of an encode. The
// message leaves out a position in src, as [selfDecode] describes. An
// error of a reference document keeps its position, which the caller can
// see.
func refusedText(src *niceyaml.Source, err error) error {
	bound, ok := errors.AsType[*niceyaml.SourceError](err)
	if !ok || bound.Source() != src {
		return fmt.Errorf("%w: %s", ErrEncode, err.Error())
	}

	msg := bound.Message()

	path, ok := bound.Path()
	if ok {
		msg = path.String() + ": " + msg
	}

	return fmt.Errorf("%w: %s", ErrEncode, msg)
}

// unanchoredAlias returns an error that matches [ErrEncode] for the first
// alias in node without an anchor of its name before it, or nil. A decode
// refuses such an alias. A marshaler's YAML or an AST node in the value
// can put one in node, as in "*x" alone. An alias whose name only refs
// define passes, because a decode with refs as its reference documents
// reads it. [ast.Walk] visits an anchor before its value and a key before
// its value. That order is the order of the text, so an anchor after its
// alias does not count.
func unanchoredAlias(node ast.Node, refs []*niceyaml.Source) error {
	anchors := map[string]bool{}

	var err error

	astnode.Inspect(node, func(n ast.Node) bool {
		if err != nil {
			return false
		}

		switch n := n.(type) {
		case *ast.AnchorNode:
			if name, ok := astnode.Name(n.Name); ok {
				anchors[name] = true
			}

		case *ast.AliasNode:
			// The quoter puts the name of an alias key in an aliasName,
			// whose String adds a space, so the name comes from its token.
			name, ok := astnode.Name(n.Value)
			if !ok || anchors[name] {
				return true
			}

			if _, ok := referenceValue(refs, name); ok {
				return true
			}

			err = fmt.Errorf("%w: alias *%s has no anchor before it", ErrEncode, name)

			return false
		}

		return true
	})

	return err
}

// referenceValue returns the node that a decode with refs as its reference
// documents reads for an alias of name without an anchor of its name before
// it. Where a tag comes before the anchor of name, as in `!!str &k 5`, that
// node is the tag right above the anchor. Otherwise it is the value of the
// anchor. A later document of refs hides an earlier one. It reports false when
// no document of refs defines name.
func referenceValue(refs []*niceyaml.Source, name string) (ast.Node, bool) {
	for _, ref := range slices.Backward(refs) {
		if value, ok := hook.ReferenceValue(ref, name); ok {
			return value, true
		}
	}

	return nil, false
}

// write writes text, the text of a document that [Encoder.build] returned,
// to the writer of e. Every document after the first starts with a "---"
// separator. It keeps the error of a refused write, so it returns an error
// that matches [ErrWrite].
func (e *Encoder) write(text []byte) error {
	if e.written {
		text = append([]byte("---\n"), text...)
	}

	_, err := e.w.Write(text)
	if err != nil {
		e.err = err

		return e.writeErr()
	}

	e.written = true

	return nil
}

// node returns the node of v that the encoder prints, quoted and laid out
// as [Encoder.Encode] describes. It also returns the blocks of a
// marshaler's YAML that it replaced with strings, as [quoter.unblock]
// describes. It returns the error of go-yaml's encoder as it is, and an
// error that matches [ErrNoNode] for a value that encodes to no node. It
// refuses a string that is not UTF-8, and an empty node under a tag that
// [emptyScalarFinder] reports. It also refuses each value that [refusedValue]
// finds with refs, the reference documents of the encode.
func (d *docEncoder) node(ctx context.Context, v any, refs []*niceyaml.Source) (ast.Node, []block, error) {
	// A go-yaml encoder keeps every anchor it has seen, even from a call
	// that failed, so each call marshals with a fresh one.
	node, err := yamlencode.NewEncoder(io.Discard, d.opts...).EncodeToNodeContext(ctx, v)
	if errors.Is(err, yamlencode.ErrNoNode) {
		return nil, nil, &labeled{label: ErrNoNode}
	}

	if err != nil {
		return nil, nil, err //nolint:wrapcheck // The caller names the cause.
	}

	// The decoder rejects an empty node under the !!bool, !!int, !!float, or
	// !!timestamp tag. The quoting cannot make that node read back as a value
	// of the tag.
	var empty emptyScalarFinder

	ast.Walk(&empty, node)

	if empty.found != "" {
		return nil, nil, fmt.Errorf("%w: empty node under the %s tag", ErrEncode, empty.found)
	}

	// The quoter replaces the blocks of a marshaler's YAML with strings,
	// so the check runs before it.
	err = refusedValue(node, refs)
	if err != nil {
		return nil, nil, err
	}

	// Go-yaml's encoder writes some floats with an exponent and without a
	// decimal point. Its decoder reads such text as a string.
	ast.Walk(floatPointer{}, node)

	// A key of a marshaler's YAML can hold only a tag above its colon. Such a
	// key sits at the column of the tag, where the printer writes it. The
	// quoter reads the columns that the visitor sets.
	ast.Walk(tagKeyAligner{}, node)

	// The go-yaml encoder leaves some strings unquoted in a form that reads
	// back as a different value. So the quoter quotes them before the encoder
	// prints the node. The quoter replaces each block of a marshaler's
	// YAML with a string. Go-yaml places a string at the root in the first
	// column.
	var blocks []block

	q := quoter{blocks: &blocks, indent: d.indent}
	node = q.unblock(node, 1, nil)

	ast.Walk(q, node)

	// Prettier starts a sequence at the root of a document in the first
	// column, where go-yaml indents it under IndentSequence.
	outdentRoot(node)

	// YAML cannot hold a byte that is not UTF-8 in a string. The go-yaml
	// printer writes such a byte as it is, and go-yaml's decoder reads the
	// byte as U+FFFD. In double quotes, the printer writes an escape of Go,
	// such as \xff. YAML reads that escape as another character, such as
	// U+00FF. The finder runs after the quoter, which can put a string in
	// double quotes.
	var invalid utf8Finder

	ast.Walk(&invalid, node)

	if invalid.found {
		return nil, nil, notUTF8(invalid.b)
	}

	return node, blocks, nil
}

// marshalText returns the YAML text of v, the value that the function of a
// [CustomMarshaler] returns, as the encoder prints it without comments.
// Go-yaml's encoder calls marshalText and reads that text as the YAML of a
// marshaler. MarshalText does not recover a panic in the encode of v. The
// panic unwinds through go-yaml's encoder to the caller of the encode, such as
// the guard of [Encoder.Encode].
func (d *docEncoder) marshalText(ctx context.Context, v any) ([]byte, error) {
	// The anchor of an alias in v can sit outside v, so the check of the
	// scalar tags does not read the reference documents here. The check of
	// the whole document reads them.
	node, _, err := d.node(ctx, v, nil)
	if err != nil {
		return nil, err
	}

	return render(node), nil
}

// Marshal returns v as one YAML document that ends in a line break. The
// document is what a new [Encoder] with opts writes for v.
// [Encoder.Encode] describes how Marshal encodes v, where it passes ctx,
// and which errors it returns. Marshal returns nil bytes with an error.
func Marshal(ctx context.Context, v any, opts ...Option) ([]byte, error) {
	var buf bytes.Buffer

	err := New(&buf, opts...).Encode(ctx, v)
	if err != nil {
		return nil, err
	}

	return buf.Bytes(), nil
}

// init sets the calls that the encoder hands to the edit package, as the
// package [hook] describes.
//
//nolint:gochecknoinits // The hooks do not reach an API, so only init can set them.
func init() {
	hook.Marshal = func(ctx context.Context, v, opts any) ([]byte, ast.Node, error) {
		o, _ := opts.([]Option) //nolint:errcheck // The hook takes the options of Marshal.

		var buf bytes.Buffer

		enc := New(&buf, o...)

		// The build runs without the guard of Encode, so a panic in it
		// reaches the edit package. Doc.Apply there recovers the panic
		// when the panic leaves a call of its Func.
		text, node, err := enc.build(ctx, v, nil, false)
		if err != nil {
			return nil, nil, err
		}

		err = enc.write(text)
		if err != nil {
			return nil, nil, err
		}

		return buf.Bytes(), node, nil
	}

	hook.EncodeNode = func(ctx context.Context, v, opts any) (ast.Node, error) {
		o, _ := opts.([]Option) //nolint:errcheck // The hook takes the options of Marshal.

		//nolint:wrapcheck // The hook returns the error of go-yaml.
		return yamlencode.NewEncoder(io.Discard, newDocEncoder(newConfig(o)).opts...).EncodeToNodeContext(ctx, v)
	}

	hook.Marshalers = func(opts any) marshaler.Options {
		o, _ := opts.([]Option) //nolint:errcheck // The hook takes the options of Marshal.

		return newConfig(o).marshalers
	}

	hook.NodeMarshaler = astMarshaler
}

// render returns the YAML text of node, as [printable] returns node. A
// panic of the go-yaml printer on a node that it cannot lay out reaches
// the caller. The PrintNode method of that printer formats the node with
// fmt. Fmt writes the panic into the text instead, so render calls the
// String method of node.
func render(node ast.Node) []byte {
	return []byte(printable(node).String() + "\n")
}

// outdentRoot moves a block sequence at the root of a document to the
// first column. Under [yaml.IndentSequence], go-yaml indents every
// sequence one level, including the root sequence, which does not have a
// parent key to indent below. The function looks through the tags and the
// anchors on the sequence.
//
// The printer writes each entry relative to the first line of the entry,
// so the function can move the sequence without its entries. Go-yaml prints a
// multi-line string at the column of its node, though. So the function moves
// an entry with the sequence when every node of the entry then still has a
// column of 1 or more. Go-yaml leaves the flow collections and the scalars
// that a marshaler returns at the columns they had in that text. Such a column
// can lie left of the sequence that holds the node. So the function might not
// move an entry that holds such a node.
func outdentRoot(node ast.Node) {
	seq, ok := propsValue(node).(*ast.SequenceNode)
	if !ok || seq.IsFlowStyle {
		return
	}

	shift := seq.Start.Position.Column - 1
	if shift <= 0 {
		return
	}

	seq.Start.AddColumn(-shift)
	seq.End.AddColumn(-shift)

	for _, entry := range seq.Values {
		lowest := lowestColumn{column: math.MaxInt}

		ast.Walk(&lowest, entry)

		if lowest.column > shift {
			entry.AddColumn(-shift)
		}
	}
}

// lowestColumn is an [ast.Visitor] that finds the lowest column of the
// nodes in a tree.
type lowestColumn struct {
	column int
}

// Visit implements [ast.Visitor].
func (l *lowestColumn) Visit(node ast.Node) ast.Visitor {
	if node == nil {
		return nil
	}

	if tk := node.GetToken(); tk != nil {
		l.column = min(l.column, tk.Position.Column)
	}

	return l
}

// tagKeyAligner is an [ast.Visitor] that lays out each key of a block mapping
// that holds only a tag on a line above its colon. The printer then writes
// text that reads back. An example is the key "!t" in "a: !t\n : b\n c: d". A
// mapping that starts with such a key takes the column of the colon in the
// parser. The printer writes each key at the column of its first token, the
// tag, which can sit right of the other keys.
//
// The visitor moves such a first key to the column of the next key of its
// mapping. It moves a collection in the value of such a key right of the key
// when the collection starts at or left of the tag. Examples are
// `a: !t\n : !u\n  : c` and `a: !t\n :\n - x`. Go-yaml's encoder moves the
// colon of the first entry of a mapping twice as far as the other tokens. So
// the visitor does not read the column of a colon. It leaves everything in a
// flow collection as it is.
type tagKeyAligner struct {
	// Reports whether the visited node sits in a flow collection.
	flow bool
}

// Visit implements [ast.Visitor].
func (v tagKeyAligner) Visit(node ast.Node) ast.Visitor {
	switch n := node.(type) {
	case *ast.SequenceNode:
		return tagKeyAligner{flow: v.flow || n.IsFlowStyle}

	case *ast.MappingNode:
		flow := v.flow || n.IsFlowStyle
		if !flow && len(n.Values) > 1 {
			if tag := tagAboveColon(n.Values[0]); tag != nil {
				n.Values[0].Key.AddColumn(n.Values[1].Key.GetToken().Position.Column - tag.Start.Position.Column)
			}
		}

		return tagKeyAligner{flow: flow}

	case *ast.MappingValueNode:
		if v.flow || n.IsFlowStyle {
			return v
		}

		tag := tagAboveColon(n)
		if tag == nil {
			return v
		}

		var col int

		switch inner := propsValue(n.Value).(type) {
		case *ast.MappingNode:
			switch {
			case inner.IsFlowStyle:
				col = inner.Start.Position.Column
			case len(inner.Values) == 0:
				return v
			default:
				col = inner.Values[0].Key.GetToken().Position.Column
			}

		case *ast.SequenceNode:
			col = inner.Start.Position.Column

		default:
			return v
		}

		if col <= tag.Start.Position.Column {
			n.Value.AddColumn(tag.Start.Position.Column + 1 - col)
		}
	}

	return v
}

// tagAboveColon returns the key of mv when the key holds only a tag on a
// line above the colon of mv, or nil.
func tagAboveColon(mv *ast.MappingValueNode) *ast.TagNode {
	tag, ok := mv.Key.(*ast.TagNode)
	if !ok || mv.Start == nil || mv.Start.Position == nil || mv.Start.Type != token.MappingValueType ||
		mv.Start.Position.Line <= tag.Start.Position.Line {
		return nil
	}

	return tag
}

// propsValue returns the node under the tags and the anchors of n.
func propsValue(n ast.Node) ast.Node {
	for {
		switch nn := n.(type) {
		case *ast.TagNode:
			n = nn.Value
		case *ast.AnchorNode:
			n = nn.Value
		default:
			return n
		}
	}
}

// floatPointer is an [ast.Visitor] that writes a decimal point into each
// float of a tree whose text has an exponent and no decimal point, as in
// 1.0e+06 for 1e+06. Go-yaml's encoder writes a Go float that way when
// [strconv.FormatFloat] does, such as 1000000.0 and 0.00001. Go-yaml's decoder
// reads such text as a string. It reads the text with the decimal point as the
// float. The encoder reads such text in a marshaler's YAML as a string. So a
// float node of such text comes only from the encoder. The visitor also gives
// the node the value of its text, where the encoder gave it 0.
type floatPointer struct{}

// Visit implements [ast.Visitor].
func (p floatPointer) Visit(node ast.Node) ast.Visitor {
	n, ok := node.(*ast.FloatNode)
	if !ok {
		return p
	}

	text := n.Token.Value

	e := strings.IndexAny(text, "eE")
	if e < 0 || strings.Contains(text, ".") {
		return p
	}

	pointed := text[:e] + ".0" + text[e:]

	n.Token.Origin = strings.Replace(n.Token.Origin, text, pointed, 1)
	n.Token.Value = pointed
	n.Token.Type = token.FloatType

	if num := token.ToNumber(pointed); num != nil {
		if v, ok := num.Value.(float64); ok {
			n.Value = v
		}
	}

	return p
}

// emptyScalarFinder is an [ast.Visitor] that finds the first empty node
// under the "!!bool", "!!int", "!!float", or "!!timestamp" tag in a tree,
// and records its tag. It looks through the anchors between the tag and
// the node, as in "? !!bool &x\n: c". A marshaler's YAML or an AST node in
// the value can put such a node in the tree.
type emptyScalarFinder struct {
	found token.ReservedTagKeyword
}

// Visit implements [ast.Visitor].
func (f *emptyScalarFinder) Visit(node ast.Node) ast.Visitor {
	// [ast.Walk] visits the siblings of a node whose Visit returned nil,
	// so Visit skips every node after it records a tag. The error then
	// names the first such node in walk order.
	if f.found != "" {
		return nil
	}

	tag, ok := node.(*ast.TagNode)
	if !ok || !emptyRefusedTags[yamlscan.CoreTag(tag.Start.Value)] {
		return f
	}

	null, ok := unanchor(tag.Value).(*ast.NullNode)
	if ok && null.Token.Type == token.ImplicitNullType {
		f.found = yamlscan.CoreTag(tag.Start.Value)

		return nil
	}

	return f
}

// refusedValue returns an error that matches [ErrEncode] for the first of
// these values in node, or nil. A decode of niceyaml refuses each of them.
// RefusedValue looks for them in this order:
//
//   - A mapping or a sequence under a scalar tag that go-yaml reserves, such
//     as "!!str" or "!!int". In the same walk, it looks for a scalar that its
//     tag does not convert, such as "!!int x", as [scalarTagFinder.scalar]
//     finds it. It also looks there for a "<<" merge key whose value a decode
//     does not merge, such as "<<: 1", as [scalarTagFinder.mergeValue] finds
//     it.
//   - A "<<" merge key that loops back to its own anchor, such as "m: &m {<<:
//     *m}", as [mergeLoopFinder] finds it.
//   - A "<<" merge key whose value leads to an alias that reads as null. An
//     example is the entry *x of the sequence in "x: &x {s: &s [*x]}\nz: {<<:
//     *s}". A decode reports a loop of a merge key before it reads an entry of
//     the merge.
//
// A decode refuses a collection under a scalar tag also through an alias, as
// in "!!str *k" and in "*k" where the anchor of k holds "!!str [1]". The check
// follows the anchors, the tags, and the aliases from a node to its content,
// as the decoder does.
//
// An alias reads the last anchor of its name before it in node. Without one,
// it reads the anchor of refs that a decode with refs as its reference
// documents reads. An alias inside that anchor reads refs too. A decode reads
// an alias inside the anchor that it reads as null. So such an alias does not
// lead to a collection, wherever the check reaches it. Neither does an alias
// that does not read an anchor.
//
// A decode merges a mapping under a scalar tag as the value of a "<<" merge
// key, or as an entry of a sequence there. So the check skips the tags and the
// aliases of such a value. The entries of the mapping are still values of
// their own. An alias elsewhere can read the merged value as a value. The
// check then follows that value, and the entries of a sequence that the alias
// reads, as a decode does.
//
// The walk of the tree does not enter a reference document. So the check walks
// the value of each anchor of refs that an alias reads, as
// [scalarTagFinder.reference] describes.
func refusedValue(node ast.Node, refs []*niceyaml.Source) error {
	f := newScalarTagFinder(node, refs)

	err := f.walk(node, nil)
	if err != nil {
		return err
	}

	err = newMergeLoopFinder(f).find(node)
	if err != nil {
		return err
	}

	return f.nullMerge
}

// scalarTagFinder follows nodes to their content for [refusedValue].
//
// Create instances with [newScalarTagFinder].
type scalarTagFinder struct {
	// The error for the first "<<" merge key whose value leads to an alias
	// that reads as null, or nil. [refusedValue] returns it after the
	// check of merge loops.
	nullMerge error
	// The node that each alias of the tree reads in its anchor of the tree. It
	// is nil for an alias inside that anchor, because such an alias reads as
	// null. Where a tag comes before the anchor, the node is the tag right
	// above the anchor. Otherwise it is the value of the anchor. An alias that
	// bound lacks reads the reference documents.
	bound map[*ast.AliasNode]ast.Node
	// The value of the anchor of the tree that each alias of the tree
	// names, also for an alias inside that anchor. A merge reads that
	// value for each alias that it enters.
	named map[*ast.AliasNode]ast.Node
	// The tags and the aliases of each value that a "<<" merge key merges.
	merged map[ast.Node]bool
	// The sequences whose entries the check has followed.
	checked map[*ast.SequenceNode]bool
	// The values of the anchors of the reference documents that the check
	// has walked.
	walked map[ast.Node]bool
	// What follow found below each node that it reached through an alias.
	found map[ast.Node]tagContent
	// What resolve found below the value that each alias reads.
	aliasReads map[ast.Node]scalarRead
	// What tagRead decoded from each tag that resolve reached without an
	// alias.
	tagReads map[*ast.TagNode]scalarRead
	// What tagRead decoded from each tag that resolve reached through an
	// alias.
	aliasedTagReads map[*ast.TagNode]scalarRead
	// The keys of walked, in the order of the walk.
	walkOrder []ast.Node
	// The reference documents of the encode.
	refs []*niceyaml.Source
}

// tagContent is what [scalarTagFinder.follow] finds below a node.
type tagContent struct {
	// The sequence at the end of the walk, or nil.
	seq *ast.SequenceNode
	// The first scalar tag that go-yaml reserves on the way to the
	// content, or empty.
	tag string
	// "mapping" or "sequence" when the content is one, or empty.
	kind string
}

// newScalarTagFinder creates a new [*scalarTagFinder] for node, the tree
// of an encode with refs as its reference documents. It binds each alias of
// node to the node that a decode reads for it in its anchor. It also records
// the values that "<<" merge keys merge. YAML puts the tag and the anchor of
// `!!str &k 5` on one node. So where a tag comes before the anchor, an alias
// reads the tag right above the anchor. Otherwise it reads the value of the
// anchor.
func newScalarTagFinder(node ast.Node, refs []*niceyaml.Source) *scalarTagFinder {
	f := &scalarTagFinder{
		bound:   map[*ast.AliasNode]ast.Node{},
		named:   map[*ast.AliasNode]ast.Node{},
		merged:  map[ast.Node]bool{},
		checked: map[*ast.SequenceNode]bool{},
		walked:  map[ast.Node]bool{},
		found:   map[ast.Node]tagContent{},
		refs:    refs,

		aliasReads: map[ast.Node]scalarRead{},
		tagReads:   map[*ast.TagNode]scalarRead{},

		aliasedTagReads: map[*ast.TagNode]scalarRead{},
	}

	var (
		// The last anchor of each name that the walk has reached.
		anchors = map[string]*ast.AnchorNode{}
		// The anchors that the walk is inside.
		open = map[*ast.AnchorNode]bool{}
		// The tag right above each anchor that comes after a tag.
		holders = map[*ast.AnchorNode]*ast.TagNode{}
		visit   func(ast.Node) bool
	)

	// [ast.Walk] visits an anchor before its value and a key before its value,
	// which is the order of the text. So an alias reads the last anchor of its
	// name before it. It visits a tag before the anchor below it.
	visit = func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.TagNode:
			if anchor, ok := n.Value.(*ast.AnchorNode); ok && !astnode.IsNil(anchor) {
				holders[anchor] = n
			}

		case *ast.AnchorNode:
			if name, ok := astnode.Name(n.Name); ok {
				anchors[name] = n
			}

			open[n] = true

			astnode.Inspect(n.Value, visit)
			delete(open, n)

			return false

		case *ast.MappingValueNode:
			if n.Key != nil && n.Key.IsMergeKey() {
				merge(f.merged, n.Value)
			}

		case *ast.AliasNode:
			name, ok := astnode.Name(n.Value)
			if !ok || anchors[name] == nil {
				return true
			}

			// A merge reads the anchor of an alias inside that anchor, and
			// the decode refuses the loop. The merge skips the tags above
			// the mapping that it reads, so named holds the value of the
			// anchor, which [mergeLoopFinder] keys the anchor by.
			anchor := anchors[name]
			f.named[n] = anchor.Value

			switch {
			case open[anchor] && !f.merged[n]:
				f.bound[n] = nil
			case holders[anchor] != nil:
				f.bound[n] = holders[anchor]
			default:
				f.bound[n] = anchor.Value
			}
		}

		return true
	}

	astnode.Inspect(node, visit)

	return f
}

// walk returns an error that matches [ErrEncode] for the first value in
// node that [refusedValue] refuses, or nil. Such a value is one of these:
//
//   - A mapping or a sequence under a scalar tag that go-yaml reserves.
//   - A scalar that its tag does not convert.
//   - The value of a "<<" merge key that a decode does not merge.
//
// It skips the tags and the aliases that merged or skip holds. It walks
// the value of the anchor of a reference document that each alias in node
// reads, as [scalarTagFinder.reference] describes.
func (f *scalarTagFinder) walk(node ast.Node, skip map[ast.Node]bool) error {
	var err error

	astnode.Inspect(node, func(n ast.Node) bool {
		if err != nil {
			return false
		}

		switch n := n.(type) {
		case *ast.MappingValueNode:
			if n.Key != nil && n.Key.IsMergeKey() {
				err = f.mergeValue(n.Value)
			}

		case *ast.TagNode, *ast.AliasNode:
			if !f.merged[n] && !skip[n] {
				err = f.value(n)
			}

			if tag, ok := n.(*ast.TagNode); ok && err == nil {
				err = f.scalar(tag)
			}

			if alias, ok := n.(*ast.AliasNode); ok && err == nil {
				err = f.reference(alias)
			}
		}

		return err == nil
	})

	return err
}

// value returns nil, or an error that matches [ErrEncode] when node leads
// to a mapping or a sequence under a scalar tag that go-yaml reserves.
// Node is a tag or an alias that a decode reads as a value.
func (f *scalarTagFinder) value(node ast.Node) error {
	found := f.follow(node)
	if found.tag != "" && found.kind != "" {
		return fmt.Errorf("%w: %s under the %s tag", ErrEncode, found.kind, found.tag)
	}

	// A decode reads each entry of a sequence that it reads as a value as
	// a value too. The walk skips the tags and the aliases of the entries
	// of a sequence that a "<<" merge key merges. It also skips those of a
	// sequence that is the value of an anchor of a reference document. So
	// the check follows the entries of each sequence that it reaches, and
	// those of each sequence that such an entry leads to in turn. It
	// follows the entries of each sequence once, which ends a loop of
	// aliases.
	if found.seq == nil || f.checked[found.seq] {
		return nil
	}

	f.checked[found.seq] = true

	for _, entry := range found.seq.Values {
		err := f.value(entry)
		if err != nil {
			return err
		}
	}

	return nil
}

// scalar returns an error that matches [ErrEncode] when tag holds a scalar
// that the tag does not convert, as in "!!int x", or nil. A decode of
// niceyaml refuses such a scalar. The decoder answers, through a decode of
// the tag on its own over the scalar that it reads, as
// [scalarTagFinder.tagRead] describes. The check finds that scalar below
// the anchors and the aliases of tag. So a tag over an alias of "&k x"
// fails too. So does a tag over an alias that reads as null, as in "k:
// &k\na: !!int *k" and "a: &a [!!int *a]".
//
// The check skips a tag over a collection, because [scalarTagFinder.value]
// checks that collection. It also skips a tag directly over an empty node.
// [emptyScalarFinder] checks such a node, and the quoter writes it as an empty
// quoted string.
func (f *scalarTagFinder) scalar(tag *ast.TagNode) error {
	read := f.tagRead(tag, false)
	if read.msg == "" {
		return nil
	}

	return fmt.Errorf("%w: scalar under the %s tag: %s", ErrEncode, tag.Start.Value, read.msg)
}

// scalarRead is what [scalarTagFinder.resolve] finds below a node.
type scalarRead struct {
	// A scalar node that a decode reads as it reads the node, without an
	// anchor, an alias, or a tag above it, or nil after an error.
	node ast.Node
	// The message of the error of the decode of the node, or empty.
	msg string
	// Reports whether the node leads to a scalar.
	ok bool
}

// resolve returns what a decode reads from node when node leads to a
// scalar. A decode reads the value of an anchor and the value that an
// alias reads in their place. So the node of the result leaves out the
// anchors and the aliases on the way.
//
// An alias that reads as null leads to a null scalar. So does a null or an
// empty node that resolve reaches through an alias. A tag on the alias does not
// read the text of the null, such as "~". So the node of the result is then a
// null that a document leaves out. A tag leads to the value that
// [scalarTagFinder.tagRead] decodes.
//
// The result is not ok when node does not lead to a scalar. Such a node is a
// collection, an empty node that no alias leads to, an alias that does not read
// an anchor, or a loop of aliases. Aliased reports whether resolve has followed
// an alias on the way to node.
//
// Resolve keeps what it finds below the value that each alias reads, and
// [scalarTagFinder.tagRead] keeps what it decodes from each tag. So a check of
// the tags of an encode decodes each tag once. It does so also along a chain
// of aliases such as "b: &b !!str *a\nc: &c !!str *b".
func (f *scalarTagFinder) resolve(node ast.Node, aliased bool) scalarRead {
	switch n := node.(type) {
	case nil, *ast.MappingNode, *ast.MappingValueNode, *ast.SequenceNode:
		return scalarRead{}

	case *ast.NullNode:
		if aliased {
			return scalarRead{node: valueNode(nil, n.Token), ok: true}
		}

		return scalarRead{node: n, ok: n.Token.Type != token.ImplicitNullType}

	case *ast.AnchorNode:
		return f.resolve(n.Value, aliased)

	case *ast.AliasNode:
		if value, bound := f.bound[n]; bound && value == nil {
			return scalarRead{node: valueNode(nil, n.GetToken()), ok: true}
		}

		value, ok := f.target(n)
		if !ok {
			return scalarRead{}
		}

		if read, done := f.aliasReads[value]; done {
			return read
		}

		// A loop of aliases reaches value again before resolve returns, and it
		// does not lead to a scalar.
		f.aliasReads[value] = scalarRead{}
		read := f.resolve(value, true)
		f.aliasReads[value] = read

		return read

	case *ast.TagNode:
		return f.tagRead(n, aliased)

	default:
		return scalarRead{node: n, ok: true}
	}
}

// tagRead returns what a decode reads from tag when tag holds a scalar, as
// [scalarTagFinder.resolve] finds it with aliased. It decodes a copy of
// tag over the node of that scalar with the decoder of niceyaml. The
// result holds the message of the error of that decode, or a node that the
// decoder reads as the value of that decode.
//
// A decode of a tag reads only three facts of the node below it. They are the
// value of the node, the text of a scalar node, and whether the node holds a
// collection. So a decode of an outer tag reads the same over the node of the
// result as over tag. It does not decode tag again. An outer tag over a tag
// that fails reads that failure, as a decode of it does. The "!!null" tag does
// not read the value below it, so it decodes to null even then.
func (f *scalarTagFinder) tagRead(tag *ast.TagNode, aliased bool) scalarRead {
	reads := f.tagReads
	if aliased {
		reads = f.aliasedTagReads
	}

	if read, done := reads[tag]; done {
		return read
	}

	read := f.resolve(tag.Value, aliased)
	if read.ok {
		cp := *tag
		cp.Value = read.node

		switch {
		case read.msg == "":
			// The tag decodes over the node of the scalar.

		case astnode.IsNullTag(tag):
			// The tag reads null whatever the value below it fails with.
			cp.Value = valueNode(nil, tag.GetToken())

		default:
			// An alias of no anchor fails the decode of a tag that reads
			// the value below it.
			pos := tag.GetToken().Position
			alias := ast.Alias(token.Alias("*", pos))
			alias.Value = ast.String(token.New("unread", "unread", pos))
			cp.Value = alias
		}

		decoded := decodeRead(&cp)
		if decoded.msg != "" && read.msg != "" {
			decoded.msg = read.msg
		}

		// A tag that is not a scalar tag, such as a local tag, does not
		// convert the scalar. An outer "!!binary" tag then reads the text
		// of the scalar and not the text of its value.
		_, null := read.node.(*ast.NullNode)
		if null || decoded.msg != "" || scalarTags[yamlscan.CoreTag(tag.Start.Value)] {
			read = decoded
		}
	}

	reads[tag] = read

	return read
}

// decodeRead returns what the decoder of niceyaml reads from node. The result
// holds the message of the error of the decode, or a node that the decoder
// reads as the value of node.
func decodeRead(node ast.Node) scalarRead {
	var v any

	err := astnode.NodeToValue(node, &v)
	if err != nil {
		msg := err.Error()

		if yerr, ok := errors.AsType[yaml.Error](err); ok {
			msg, _ = rejection.Classify(yerr)
		}

		return scalarRead{msg: msg, ok: true}
	}

	return scalarRead{node: valueNode(v, node.GetToken()), ok: true}
}

// valueNode returns a scalar node that a decode reads as v, at the
// position of tk. A decode reads a null node as nil. The null has the type of
// one that a document leaves out. So a tag that reads a written null by its
// text does not read this null by its text. A decode reads an integer node as
// the value that the node holds, whatever its type. The text of the integer
// node is the text that "!!str" gives v.
func valueNode(v any, tk *token.Token) ast.Node {
	pos := &token.Position{}
	if tk != nil && tk.Position != nil {
		pos = tk.Position
	}

	if v == nil {
		null := token.New("null", "null", pos)
		null.Type = token.ImplicitNullType

		return ast.Null(null)
	}

	text := fmt.Sprint(v)

	return &ast.IntegerNode{
		BaseNode: &ast.BaseNode{},
		Token:    &token.Token{Type: token.IntegerType, Value: text, Origin: text, Position: pos},
		Value:    v,
	}
}

// mergeValue returns an error that matches [ErrEncode] when value, the
// value of a "<<" merge key, holds content that a decode does not merge,
// or nil. A decode merges a mapping, and a sequence whose entries are each
// a mapping. The check reaches that content through the anchors, the tags,
// and the aliases of value and of each entry, as [scalarTagFinder.content]
// does. So it refuses "<<: 1", "<<: [[1]]", and "<<: *n" where the anchor
// of n holds "[1]". It skips a value or an entry that leads to an alias
// that does not read an anchor. The encoder checks the YAML of a
// [CustomMarshaler] on its own. The anchor of an alias there can sit in the
// YAML of another marshaler. The check of the whole document then reads that
// alias.
//
// A value or an entry that leads to an alias that reads as null ends the
// check of value. The first such merge key sets an error in nullMerge,
// which [refusedValue] returns when the tree does not have another error that
// it finds. A merge enters the anchor of such an alias, also through a sequence
// that an alias reads, as in "x: &x {s: &s [*x]}\nz: {<<: *s}". So the merge
// can loop back to that anchor, and a decode then refuses the loop before it
// reads the null.
func (f *scalarTagFinder) mergeValue(value ast.Node) error {
	content, ok := f.content(value)
	if !ok {
		return nil
	}

	if f.readsNull(content, "merge key reads a null, not a mapping") {
		return nil
	}

	switch c := content.(type) {
	case *ast.MappingNode, *ast.MappingValueNode:
		return nil

	case *ast.SequenceNode:
		for _, entry := range c.Values {
			inner, ok := f.content(entry)
			if !ok {
				continue
			}

			if f.readsNull(inner, "merge key reads a sequence with a null entry, not a mapping") {
				return nil
			}

			switch inner.(type) {
			case *ast.MappingNode, *ast.MappingValueNode:
			default:
				return fmt.Errorf("%w: merge key reads a sequence with a %s entry, not a mapping",
					ErrEncode, contentKind(inner))
			}
		}

		return nil
	}

	return fmt.Errorf("%w: merge key reads a %s, not a mapping", ErrEncode, contentKind(content))
}

// readsNull reports whether content, as [scalarTagFinder.content] returns
// it, is an alias of the tree that reads as null. Then it sets nullMerge
// to an error with msg, unless an earlier merge key set it.
func (f *scalarTagFinder) readsNull(content ast.Node, msg string) bool {
	if _, ok := content.(*ast.AliasNode); !ok {
		return false
	}

	if f.nullMerge == nil {
		f.nullMerge = fmt.Errorf("%w: %s", ErrEncode, msg)
	}

	return true
}

// content follows node through its anchors, tags, and aliases to its
// content, and returns that content. For an alias of the tree that reads
// as null, it returns that alias. It reports false for a nil node, for an
// alias that does not read an anchor, and for a loop of aliases.
func (f *scalarTagFinder) content(node ast.Node) (ast.Node, bool) {
	var seen map[ast.Node]bool

	for {
		switch n := node.(type) {
		case nil:
			return nil, false

		case *ast.TagNode:
			node = n.Value

		case *ast.AnchorNode:
			node = n.Value

		case *ast.AliasNode:
			if value, bound := f.bound[n]; bound && value == nil {
				return n, true
			}

			value, ok := f.target(n)
			if !ok || seen[value] {
				return nil, false
			}

			if seen == nil {
				seen = map[ast.Node]bool{}
			}

			seen[value] = true
			node = value

		default:
			return node, true
		}
	}
}

// contentKind names the kind of node, the content of a value, as an error
// of [scalarTagFinder.mergeValue] names it: "mapping", "sequence", "null",
// or "scalar".
func contentKind(node ast.Node) string {
	switch node.(type) {
	case *ast.MappingNode, *ast.MappingValueNode:
		return "mapping"
	case *ast.SequenceNode:
		return "sequence"
	case *ast.NullNode:
		return "null"
	default:
		return "scalar"
	}
}

// reference walks the value of the anchor of a reference document that
// alias reads, and returns what [scalarTagFinder.walk] returns for it. It
// returns nil for an alias of the tree and for an alias that does not read an
// anchor. It also returns nil for a value that it has walked already, so it
// walks each value once. It records the values that the "<<" merge keys in the
// value merge. The walk skips the tags and the aliases on the way to the
// content of the value. When the content is a sequence, it skips those of each
// entry too. An alias reads the value either as a value, which
// [scalarTagFinder.value] checks, or as the value of a "<<" merge key, which a
// decode merges.
func (f *scalarTagFinder) reference(alias *ast.AliasNode) error {
	if _, ok := f.bound[alias]; ok {
		return nil
	}

	value, ok := f.target(alias)
	if !ok || f.walked[value] {
		return nil
	}

	f.walked[value] = true
	f.walkOrder = append(f.walkOrder, value)

	astnode.Inspect(value, func(n ast.Node) bool {
		if mv, ok := n.(*ast.MappingValueNode); ok && mv.Key != nil && mv.Key.IsMergeKey() {
			merge(f.merged, mv.Value)
		}

		return true
	})

	skip := map[ast.Node]bool{}
	merge(skip, value)

	return f.walk(value, skip)
}

// merge records in set the tags and the aliases of value, the value of a
// "<<" merge key, down to its content. When that content is a sequence, it
// records those of each entry too, because a decode merges each entry.
func merge(set map[ast.Node]bool, value ast.Node) {
	content := mark(set, value)
	if seq, ok := content.(*ast.SequenceNode); ok {
		for _, entry := range seq.Values {
			mark(set, entry)
		}
	}
}

// mark records in set the tags and the aliases above the content of node,
// and returns that content. It stops at an alias.
func mark(set map[ast.Node]bool, node ast.Node) ast.Node {
	for {
		switch n := node.(type) {
		case *ast.TagNode:
			set[n] = true
			node = n.Value

		case *ast.AnchorNode:
			node = n.Value

		case *ast.AliasNode:
			set[n] = true

			return nil

		default:
			return node
		}
	}
}

// follow follows node through its anchors, tags, and aliases to its
// content. It returns the first scalar tag that go-yaml reserves on the
// way, and "mapping" or "sequence" when the content is one. It stops at an
// alias that does not read an anchor or reads as null. It also stops at an
// alias of a reference document that leads back to a node that the walk
// has reached already. It keeps what it finds below node and below each
// node that it reaches through an alias. So a later walk that reaches such
// a node stops there, and the check follows the value of each anchor once.
func (f *scalarTagFinder) follow(node ast.Node) tagContent {
	var (
		// The nodes that the walk reached through an alias.
		reached []ast.Node
		// The first tag of each part of the walk, the part before the
		// first alias first, then the part after each node of reached.
		tags = []string{""}
		// The nodes of reached, for a walk that reaches one of them again.
		seen map[ast.Node]bool
		// What the walk finds at its end.
		end tagContent
	)

	start := node

walk:
	for {
		if found, ok := f.found[node]; ok {
			end = found

			break
		}

		switch n := node.(type) {
		case *ast.TagNode:
			last := len(tags) - 1
			if tags[last] == "" && n.Directive == nil && n.Start != nil &&
				scalarTags[yamlscan.CoreTag(n.Start.Value)] {
				tags[last] = n.Start.Value
			}

			node = n.Value

		case *ast.AnchorNode:
			node = n.Value

		case *ast.AliasNode:
			value, ok := f.target(n)
			if !ok || seen[value] {
				break walk
			}

			if seen == nil {
				seen = map[ast.Node]bool{}
			}

			seen[value] = true
			reached = append(reached, value)
			tags = append(tags, "")
			node = value

		case *ast.MappingNode, *ast.MappingValueNode:
			end.kind = "mapping"

			break walk

		case *ast.SequenceNode:
			end.kind = "sequence"
			end.seq = n

			break walk

		default:
			break walk
		}
	}

	tag := end.tag
	for i, r := range slices.Backward(reached) {
		if tags[i+1] != "" {
			tag = tags[i+1]
		}

		f.found[r] = tagContent{tag: tag, kind: end.kind, seq: end.seq}
	}

	if tags[0] != "" {
		tag = tags[0]
	}

	f.found[start] = tagContent{tag: tag, kind: end.kind, seq: end.seq}

	return f.found[start]
}

// target returns the node that alias reads, and false for an alias that
// does not read an anchor or reads as null. An alias of the tree reads the
// anchor that [newScalarTagFinder] bound it to. Any other alias reads the
// reference documents by its name.
func (f *scalarTagFinder) target(alias *ast.AliasNode) (ast.Node, bool) {
	if value, ok := f.bound[alias]; ok {
		return value, value != nil
	}

	name, ok := astnode.Name(alias.Value)
	if !ok {
		return nil, false
	}

	return referenceValue(f.refs, name)
}

// mergeRead is a read of the value of an anchor, or of the tree, by a
// decode. A decode reads the value of an anchor where the document defines it.
// It reads that value again for each alias that a "<<" merge key enters.
type mergeRead struct {
	// The value of the anchor, or the tree.
	value ast.Node
	// Reports whether a merge key entered the anchor through an alias.
	merged bool
}

// mergeReadState is the state of a [mergeRead] in a [mergeLoopFinder].
type mergeReadState int

const (
	// The finder has not reached the read.
	readUnseen mergeReadState = iota
	// The finder is inside the read.
	readOpen
	// The finder has followed every read that the read leads to.
	readDone
)

// openRead is a [mergeRead] that a [mergeLoopFinder] is inside, with the
// alias that entered it, or nil for a read that no alias entered.
type openRead struct {
	alias *ast.AliasNode
	read  mergeRead
}

// mergeLoopFinder finds a "<<" merge key that loops back to an anchor that
// a decode is reading, for [refusedValue]. A decode reads the value of an
// anchor inside that anchor, also where a merge key enters the anchor
// through an alias. A merge key there that enters the anchor again closes
// a loop, and the decode refuses it, as in "m: &m {<<: *m}".
//
// The finder walks the reads that a decode makes, depth first. A read of a
// value leads to a merged read of each anchor that a merge key in the
// value enters. It leads to the read of each anchor that the value
// defines, too. A merged read of an anchor also leads to a merged read of
// each anchor that a decode enters through the content of the value. The
// decode enters such an anchor as an alias or as an alias in a sequence. A
// decode merges each entry of such a sequence. A loop is a read that leads
// back to a read that the finder is inside, so the finder walks each read
// once.
//
// Create instances with [newMergeLoopFinder].
type mergeLoopFinder struct {
	// Binds the aliases.
	f *scalarTagFinder
	// The state of each read that the finder has reached.
	state map[mergeRead]mergeReadState
	// The reads that the finder is inside, outermost first.
	stack []openRead
}

// newMergeLoopFinder creates a new [*mergeLoopFinder] that binds aliases
// as f does.
func newMergeLoopFinder(f *scalarTagFinder) *mergeLoopFinder {
	return &mergeLoopFinder{
		f:     f,
		state: map[mergeRead]mergeReadState{},
	}
}

// find returns an error that matches [ErrEncode] for the first "<<" merge
// key that loops back to its own anchor, or nil. It walks the reads of
// node, the tree. It also walks those of the value of each anchor of a
// reference document that [scalarTagFinder.walk] walked. A decode reads each
// such value through an alias.
func (l *mergeLoopFinder) find(node ast.Node) error {
	err := l.enter(mergeRead{value: node}, nil)
	if err != nil {
		return err
	}

	for _, value := range l.f.walkOrder {
		err := l.enter(mergeRead{value: value}, nil)
		if err != nil {
			return err
		}
	}

	return nil
}

// enter walks the reads that read leads to. It returns an error that matches
// [ErrEncode] when one of them leads back to a read that the finder is inside.
// Alias is the alias of a merge key that entered read, or nil.
func (l *mergeLoopFinder) enter(read mergeRead, alias *ast.AliasNode) error {
	switch l.state[read] {
	case readUnseen:
	case readOpen:
		return l.loop(read, alias)
	case readDone:
		return nil
	}

	l.state[read] = readOpen
	l.stack = append(l.stack, openRead{alias: alias, read: read})

	var err error

	if read.merged {
		err = l.mergedRead(read.value)
	} else {
		err = l.definedRead(read.value)
	}

	l.stack = l.stack[:len(l.stack)-1]
	l.state[read] = readDone

	return err
}

// definedRead walks the reads that the read of value leads to. They are a
// merged read for each alias that a "<<" merge key in value enters, and the
// read of each anchor in value. The read of an anchor in value holds the reads
// below that anchor.
func (l *mergeLoopFinder) definedRead(value ast.Node) error {
	var err error

	astnode.Inspect(value, func(n ast.Node) bool {
		if err != nil {
			return false
		}

		switch n := n.(type) {
		case *ast.AnchorNode:
			err = l.enter(mergeRead{value: n.Value}, nil)

			return false

		case *ast.MappingValueNode:
			if n.Key != nil && n.Key.IsMergeKey() {
				err = l.mergeAliases(n.Value)
			}
		}

		return err == nil
	})

	return err
}

// mergedRead walks the reads that a merged read of value, the value of an
// anchor, leads to. A decode reads value inside its anchor, as a read
// where the document defines value does. It also enters the aliases of the
// content of value, as it enters those of the value of a merge key.
func (l *mergeLoopFinder) mergedRead(value ast.Node) error {
	err := l.mergeAliases(value)
	if err != nil {
		return err
	}

	return l.enter(mergeRead{value: value}, nil)
}

// mergeAliases walks the merged read of each anchor that a decode enters
// for value, the value of a "<<" merge key. A decode enters the anchor of an
// alias at the content of value. For a sequence there, it enters the anchor of
// an alias at the content of each entry.
func (l *mergeLoopFinder) mergeAliases(value ast.Node) error {
	switch c := astnode.Content(value).(type) {
	case *ast.AliasNode:
		return l.mergeAlias(c)

	case *ast.SequenceNode:
		for _, entry := range c.Values {
			if a, ok := astnode.Content(entry).(*ast.AliasNode); ok {
				err := l.mergeAlias(a)
				if err != nil {
					return err
				}
			}
		}
	}

	return nil
}

// mergeAlias walks the merged read of the anchor that alias, an alias that
// a merge key enters, names. A merge key enters the anchor that an alias
// names also from inside that anchor, where the alias reads as null as a
// value. It skips an alias that does not name an anchor.
func (l *mergeLoopFinder) mergeAlias(alias *ast.AliasNode) error {
	value, ok := l.f.named[alias]
	if !ok {
		value, ok = l.f.target(alias)
	}

	if !ok {
		return nil
	}

	// The read of the value where the document defines it holds the merge
	// key, so the merge reads the value inside itself.
	if l.state[mergeRead{value: value}] == readOpen {
		return l.loop(mergeRead{value: value}, alias)
	}

	return l.enter(mergeRead{value: value, merged: true}, alias)
}

// loop returns an error that matches [ErrEncode] for a loop that closes at
// read, a read that the finder is inside. Alias is the alias that closed
// the loop. For a loop that closes at the read of an anchor where the
// document defines it, alias is nil. A decode then refuses the first alias
// that entered a read inside read, because it enters that read again.
func (l *mergeLoopFinder) loop(read mergeRead, alias *ast.AliasNode) error {
	if alias == nil {
		inside := false

		for _, open := range l.stack {
			inside = inside || open.read == read
			if inside && open.alias != nil {
				alias = open.alias

				break
			}
		}
	}

	name := ""
	if alias != nil {
		name, _ = astnode.Name(alias.Value)
	}

	return fmt.Errorf("%w: merge key loops back to anchor %s", ErrEncode, name)
}

// collection reports whether node is a collection under the tags and
// anchors on node, if any.
func collection(node ast.Node) bool {
	inner := unanchor(node)
	for tag, ok := inner.(*ast.TagNode); ok; tag, ok = inner.(*ast.TagNode) {
		inner = unanchor(tag.Value)
	}

	switch inner.(type) {
	case *ast.SequenceNode, *ast.MappingNode:
		return true
	}

	return false
}

// utf8Finder is an [ast.Visitor] that finds the first byte that is not
// UTF-8 in the strings of a tree, as [stringText] reads them.
type utf8Finder struct {
	// Holds the first byte that is not UTF-8.
	b byte
	// Reports whether the finder found such a byte.
	found bool
}

// Visit implements [ast.Visitor].
func (f *utf8Finder) Visit(node ast.Node) ast.Visitor {
	if f.found {
		return nil
	}

	n, ok := node.(*ast.StringNode)
	if !ok {
		return f
	}

	f.b, f.found = invalidUTF8(stringText(n))
	if f.found {
		return nil
	}

	return f
}

// stringText returns the string that n holds. Go-yaml's encoder gives a
// string that it quotes the text that [strconv.Quote] writes for the
// string, quotes included. StringText reads the string from that text.
func stringText(n *ast.StringNode) string {
	if n.Token.Type == token.StringType && strings.HasPrefix(n.Value, `"`) {
		text, err := strconv.Unquote(n.Value)
		if err == nil {
			return text
		}
	}

	return n.Value
}

// notUTF8 returns an error that matches [ErrEncode] for a string that holds
// b, a byte that is not UTF-8.
func notUTF8(b byte) error {
	return fmt.Errorf("%w: string holds the byte %#x, which is not UTF-8", ErrEncode, b)
}

// invalidUTF8 returns the first byte of s that is not UTF-8 and reports
// whether s holds such a byte.
func invalidUTF8(s string) (byte, bool) {
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			return s[i], true
		}

		i += size
	}

	return 0, false
}

// writeErr returns the first error the writer returned, wrapped with
// [ErrWrite], or nil when every write succeeded.
func (e *Encoder) writeErr() error {
	if e.err != nil {
		return fmt.Errorf("%w: %w", ErrWrite, e.err)
	}

	return nil
}

// contextEnded reports whether ctx ended and err is, or wraps, the error
// of a context that ended: [context.Canceled] or
// [context.DeadlineExceeded]. A marshaler can return such an error from a
// context of its own while ctx lives. That error is a failure of the
// value, so contextEnded reports false for it.
func contextEnded(ctx context.Context, err error) bool {
	if ctx.Err() == nil {
		return false
	}

	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}
