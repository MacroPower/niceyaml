package niceyaml

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/escape"
	"go.jacobcolvin.com/niceyaml/internal/aliasing"
	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/internal/bom"
	"go.jacobcolvin.com/niceyaml/internal/docparse"
	"go.jacobcolvin.com/niceyaml/internal/filepaths"
	"go.jacobcolvin.com/niceyaml/internal/limitread"
	"go.jacobcolvin.com/niceyaml/internal/multierr"
	"go.jacobcolvin.com/niceyaml/internal/pathindex"
	"go.jacobcolvin.com/niceyaml/internal/reftable"
	"go.jacobcolvin.com/niceyaml/internal/reposition"
	"go.jacobcolvin.com/niceyaml/internal/yamldecode"
	"go.jacobcolvin.com/niceyaml/internal/yamlparse"
	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
	"go.jacobcolvin.com/niceyaml/line"
	"go.jacobcolvin.com/niceyaml/paths"
	"go.jacobcolvin.com/niceyaml/position"
	"go.jacobcolvin.com/niceyaml/tokens"
)

// Source is a YAML file, one stream of text that holds one or more YAML
// documents. It holds the text it read, the tokens that the lexer made
// from the text, and the [*ast.File] they parse into. It also holds the
// settings for parsing and for reporting errors. [Source.Documents]
// returns the root [*Node] of each document. [Source.Document] returns the
// root of a file that holds one document, and decoding and validation
// start at that root. The Documents section of the package documentation
// describes how a Source divides a file into documents. A Source never
// changes after creation, so it is safe for concurrent use.
//
// The zero Source holds an empty text and one empty document, and it does
// not hold any tokens. A nil Source does not hold any text, tokens, or
// options. [Source.Name], [Source.FilePath], [Source.FS], [Source.Text],
// [Source.Offset], [Source.PositionAt], [Source.Tokens], and
// [Source.Lines] return zero values or false for it, [Source.View] returns
// a view without lines, and [Source.ShowsExcerpts] and
// [Source.ReportsPositions] report true. The methods that need the parse
// panic on a nil Source. They are [Source.Documents],
// [Source.AllDocuments], [Source.Document], [Source.File],
// [Source.DecodeInto], [Source.Decode], [Source.SelfValidate],
// [Source.ValidateDocuments], and [Source.Bind] of an error that is not
// nil.
//
// [ErrorTree.Source] returns nil for an error that is not bound to a
// Source and for one that [Detach] detached. A report thus reads the lines
// of the Source of each problem without checking for nil. [ErrorTree.Name]
// returns the name of the source for a live binding and a detached one
// alike.
//
// Create instances with [NewSourceFromFile], [NewSourceFromFS],
// [NewSourceFromReader], [NewSourceFromBytes], [NewSourceFromString], or
// [NewSourceFromLayers].
type Source struct {
	// Holds the layers [NewSourceFromLayers] merged into the Source, or
	// nil. An error bound in the merged document binds in a layer instead.
	layers *layering
	// Sends each error bound in the Source to the document that its text
	// stands for, or nil. Only a Source of [NewSourceFromDerived] has a
	// relocation.
	relocation *relocation
	// Holds the text the Source read, which [Source.Text] returns.
	input string
	lines line.Lines
	// The parse of the tokens, made on the first call that needs it.
	parsed lazy[*parsedFile]
	// The index that maps a position to an offset in input, built on the
	// first call of [Source.Offset].
	offsets lazy[bom.Index]
	// The tokens that lines holds, in order, which [Source.Tokens]
	// returns.
	stream token.Tokens
	// The anchors an alias of the documents finds in the reference
	// documents, as referenceAnchors builds them.
	refAnchors lazy[*reftable.Table]
	// The anchors a Source that reads this one through WithReferences
	// finds in it, as exportedAnchors builds them.
	exported lazy[*reftable.Table]
	// The line breaks of the text that the edit package read, as
	// hook.LineBreaks keeps them.
	lineBreaks lazy[any]
	sourceConfig
}

// lazy holds a value that get computes on the first call. Its zero value
// is ready, so the zero [Source] works.
type lazy[T any] struct {
	v    T
	once sync.Once
}

// get returns the value, which f computes on the first call.
func (l *lazy[T]) get(f func() T) T {
	l.once.Do(func() { l.v = f() })

	return l.v
}

// SourceOption configures [Source] creation.
//
// Available options:
//   - [WithName]
//   - [WithFilePath]
//   - [WithFS]
//   - [WithAllowDuplicateKeys]
//   - [WithAliasLimit]
//   - [WithReferences]
//   - [WithTypeRules]
//   - [WithExcerpts]
//   - [WithPositions]
//   - [WithByteLimit]
//   - [WithDocumentByteLimit]
//   - [WithDepthLimit]
//   - [WithoutLimits]
//
// [WithAllowDuplicateKeys], [WithReferences], and [WithAliasLimit]
// describe the documents themselves, so the Source applies them to every
// decode and every validation of its documents. [WithTypeRules] states how
// the types of the program read the documents of this Source and what
// their values start from. Every decode of those documents applies it too,
// wherever the decode runs. Every setting that depends on the target of
// one decode, such as [WithUnknownFields], stays a [DecodeOption] of each
// call.
//
// [WithExcerpts] sets whether errors show the text in excerpts, for every
// renderer of the errors of the Source. [WithPositions] sets whether
// errors report positions in the text at all. [ExcerptOption] sets how the
// renderer draws an excerpt.
type SourceOption func(*sourceConfig)

// sourceConfig holds the settings a [SourceOption] configures. An option
// takes it in place of the [Source] that embeds it, so only a constructor
// can apply one.
type sourceConfig struct {
	// The error of the parse of a reference document from WithReferences.
	// The error fails every decode of the Source.
	referenceErr error
	// The file system that filePath names a file in, or nil when the
	// options did not set one. With nil, filePath names a file on disk.
	fsys     fs.FS
	name     string
	filePath string
	// Holds each Source that WithReferences gave, in the order given. Each
	// of them holds its own references.
	references []*Source
	// Holds the rules of WithTypeRules, in the order given. Every decode
	// of the documents applies them ahead of its own options.
	typeRules []TypeRule
	// The bounds on the text that aliases write out for a Source whose
	// text holds the aliases of another document, such as a Source of
	// [NewSourceFromDerived]. Each applies in place of a limit of the
	// Source that is NoLimit.
	aliasBudget aliasing.Budget
	// The limits from WithByteLimit, WithDocumentByteLimit, and
	// WithDepthLimit, or 0 when no option set them. NoLimit turns the
	// check off.
	depthLimit   int
	byteLimit    int
	docByteLimit int
	// Whether errors must not show the text. Excerpts then do not hold any
	// line of the Source.
	noExcerpts bool
	// Whether errors must not report a position in the text, for a text
	// that the program wrote and the user cannot open. Excerpts are then
	// off too.
	noPositions bool
	// Turns off the alias limit for every reader of the documents.
	skipAliasLimit bool
	// Whether a reference Source, or a Source that it reads, has excerpts
	// off, by [WithExcerpts] or [WithPositions]. Excerpts then do not hold
	// any line of the text of a reference document. The lines of the
	// Source do not hold that text, but the document that
	// [NewSourceFromLayers] builds does.
	noReferenceExcerpts bool
	// Whether the parser accepts a mapping that holds the same key twice.
	allowDuplicateKeys bool
	// Whether the parse reads a character that YAML does not allow, as in
	// the YAML of a marshaler, which the encoder repairs.
	anyCharacter bool
	// Whether the parse reads a tag with a named handle that no %TAG
	// directive of its document declares, as in the text that niceyaml
	// writes from a value. The document that gets the value can declare
	// the handle.
	anyTagHandle bool
}

// The limits a [Source] applies when its options do not set them.
const (
	// DefaultByteLimit is the most bytes a [Source] reads from a file or a
	// reader, and the most it parses, unless [WithByteLimit] sets another
	// limit.
	DefaultByteLimit = 256 << 10
	// DefaultDocumentByteLimit is the most bytes of text a document of a
	// [Source] holds unless [WithDocumentByteLimit] sets another limit.
	DefaultDocumentByteLimit = 256 << 10
	// DefaultDepthLimit is the most levels a document of a [Source] nests
	// unless [WithDepthLimit] sets another limit.
	DefaultDepthLimit = 100
)

// NoLimit is the limit that turns a check off. Every integer limit option
// of the module accepts it, such as [WithByteLimit], [WithDepthLimit], and
// [go.jacobcolvin.com/niceyaml/schema.WithLoadLimit]. A limit of zero or
// less keeps the limit as it is, so only NoLimit turns a check off:
//
//	src := niceyaml.NewSourceFromBytes(shipped, niceyaml.WithByteLimit(niceyaml.NoLimit))
//
// A method that reports a limit, such as [Source.ByteLimit], returns
// NoLimit when the check is off. A comparison of a size against the limit
// thus does not need a special case for the check that is off.
const NoLimit = math.MaxInt

// bytes returns the byte limit of c, or [NoLimit] when the check is off.
func (c *sourceConfig) bytes() int {
	if c.byteLimit > 0 {
		return c.byteLimit
	}

	return DefaultByteLimit
}

// docBytes returns the document byte limit of c, or [NoLimit] when the
// check is off.
func (c *sourceConfig) docBytes() int {
	if c.docByteLimit > 0 {
		return c.docByteLimit
	}

	return DefaultDocumentByteLimit
}

// depth returns the depth limit of c, or [NoLimit] when the check is off.
func (c *sourceConfig) depth() int {
	if c.depthLimit > 0 {
		return c.depthLimit
	}

	return DefaultDepthLimit
}

// budget returns the bounds that the limits of c put on the text that the
// aliases of a document write out, as [aliasing.Budget] describes. A limit
// that is [NoLimit] takes its bound from aliasBudget, which is zero, and
// thus off, unless the text holds the aliases of another document.
func (c *sourceConfig) budget() aliasing.Budget {
	b := aliasing.Budget{Bytes: c.docBytes(), Depth: c.depth()}

	if b.Bytes == NoLimit {
		b.Bytes = c.aliasBudget.Bytes
	}

	if b.Depth == NoLimit {
		b.Depth = c.aliasBudget.Depth
	}

	return b
}

// WithByteLimit is a [SourceOption] that sets the most bytes a [Source]
// reads from a file or a reader, and the most it parses. Without the
// option, the limit is [DefaultByteLimit]. [NoLimit] turns the check off.
// A limit of zero or less keeps the limit as it is. An unset field of a
// configuration thus keeps the default. Given more than once, the last
// option with a positive limit wins.
//
// The limit counts the whole text, whatever the number of documents it
// holds. [WithDocumentByteLimit] bounds each document, so the time and
// memory of a parse grow in proportion to the number of documents. The
// byte limit bounds that cost and the memory that the Source holds. A
// program that reads a stream of many small documents, such as the output
// of a Helm render, raises the byte limit alone:
//
//	source, err := niceyaml.NewSourceFromFile(path, niceyaml.WithByteLimit(4<<20))
//
// [NewSourceFromFile], [NewSourceFromFS], and [NewSourceFromReader] read
// at most one byte past the limit. When the text holds more, they return a
// nil Source and an error that matches [ErrLimit]. The error is a
// [*SourceError] that names the Source as [WithName] or the constructor
// names it, as in "app.yaml: file is larger than 256 KiB".
//
// [NewSourceFromString], [NewSourceFromBytes], [NewSourceFromDerived], and
// [Source.WithText] take a text that the program holds already. The Source
// thus keeps a text past the limit with its tokens and its lines. It
// renders, diffs, and searches that text as it does any other. The parser
// does not read the text, so the Source does not split it into documents.
// The whole text is one document that fails with the same error, as a
// document that does not parse does, however many documents the text
// holds.
//
// The lexer reads a text past the limit in time and memory that grow with
// its length. A program that takes text from a sender it does not trust
// bounds the text before it builds the Source, or reads the text through
// NewSourceFromReader.
//
// A reference document past a limit fails every decode of the Source that
// reads it through [WithReferences].
func WithByteLimit(n int) SourceOption {
	return func(c *sourceConfig) {
		if n > 0 {
			c.byteLimit = n
		}
	}
}

// WithDocumentByteLimit is a [SourceOption] that sets the most bytes of
// text that one document of the [Source] holds. Without the option, the
// limit is [DefaultDocumentByteLimit]. [NoLimit] turns the check off. A
// limit of zero or less keeps the limit as it is, as [WithByteLimit]
// describes. Given more than once, the last option with a positive limit
// wins.
//
// The go-yaml parser takes time and memory that grow faster than the text
// of one document, such as memory that grows with the square of the depth
// of nested collections. The limit thus bounds the slowest document that a
// program parses. A program that reads large documents, such as Kubernetes
// custom resource definitions, raises both byte limits, and its slowest
// document then takes longer:
//
//	source, err := niceyaml.NewSourceFromFile(path,
//		niceyaml.WithByteLimit(2<<20), niceyaml.WithDocumentByteLimit(2<<20))
//
// The check counts the bytes of the text of each document before the
// parser runs. It counts each byte of the text one time, as
// [WithByteLimit] counts the whole text. The comments below a "..." marker
// count in the document after them. A document after a directive that
// follows another document without a "..." marker between them parses
// together with that document, as the Documents section of the package
// documentation describes. It shares one count with that document.
//
// A document past the limit fails as a document that does not parse does.
// [Node.Err] returns its error, [Node.AST] returns nil, and the other
// documents of the Source still parse. Its error matches [ErrLimit] and
// not [ErrSyntax], because the check runs before the parser. The error
// binds at the first token of the document that is not a comment, as in
// "document is larger than 256 KiB". A reference document past the limit
// fails every decode of the Source that reads it through [WithReferences].
//
// The limit also bounds the text that the aliases of a document write. It
// applies where a decode writes the text of a value that reads text and
// where [NewSourceFromLayers] writes a layer. The decoder and the merge
// count that text as they write it, as the Limits section of the package
// documentation describes. The merged text of NewSourceFromLayers skips
// the limit, because it holds at most its layers and the text that the
// limit lets their aliases repeat.
func WithDocumentByteLimit(n int) SourceOption {
	return func(c *sourceConfig) {
		if n > 0 {
			c.docByteLimit = n
		}
	}
}

// WithDepthLimit is a [SourceOption] that sets the most levels a document
// of the [Source] nests. Without the option, the limit is
// [DefaultDepthLimit]. [NoLimit] turns the check off. A limit of zero or
// less keeps the limit as it is, as [WithByteLimit] describes. Given more
// than once, the last option with a positive limit wins.
//
// The depth counts each mapping and each sequence on the way from the root
// of the document to its deepest value. A flow collection opens a level at
// its "[" or "{", and a block collection opens one at its first key or
// "-". An alias does not open a level of the document. The memory that the
// go-yaml parser keeps grows with the square of the depth. So the check
// reads the tokens of each document before the parser runs.
//
// A document past the limit fails as a document that does not parse does.
// [Node.Err] returns its error, [Node.AST] returns nil, and the other
// documents of the Source still parse. Its error matches [ErrLimit] and
// not [ErrSyntax], because the check runs before the parser. The error
// binds at the token that opens the first level past the limit, as in
// "document nests more than 100 levels". A reference document past the
// limit fails every decode of the Source that reads it through
// [WithReferences].
//
// The limit also bounds the levels that the text of the aliases of a
// document nests. It applies where a decode writes the text of a value
// that reads text and where [NewSourceFromLayers] writes a layer. The
// decoder and the merge count those levels as they write the text, as the
// Limits section of the package documentation describes. The merged text
// of NewSourceFromLayers skips the limit, because each layer passed it
// with its aliases written out.
func WithDepthLimit(n int) SourceOption {
	return func(c *sourceConfig) {
		if n > 0 {
			c.depthLimit = n
		}
	}
}

// WithoutLimits is a [SourceOption] that turns off the byte limit, the
// document byte limit, and the depth limit of the [Source]. It does what
// [WithByteLimit], [WithDocumentByteLimit], and [WithDepthLimit] given
// [NoLimit] do. The options apply in order, so a later option of one of
// those limits sets that limit again. The option fits a text that passed
// the limits already, such as a copy of a document that keeps each of its
// lines. It also turns off the bounds that the limits put on the aliases
// of the documents. A Source of [NewSourceFromDerived] keeps the alias
// bounds of its home document.
func WithoutLimits() SourceOption {
	return func(c *sourceConfig) {
		c.noLimits()
	}
}

// noLimits turns off every limit of c, as [WithoutLimits] describes.
func (c *sourceConfig) noLimits() {
	c.byteLimit, c.docByteLimit, c.depthLimit = NoLimit, NoLimit, NoLimit
}

// newSourceConfig returns the settings of opts applied in order.
func newSourceConfig(opts []SourceOption) sourceConfig {
	var c sourceConfig

	for _, opt := range opts {
		opt(&c)
	}

	return c
}

// pinned returns the settings of c for a Source of another text. The
// result keeps the limits of c and its aliasBudget. A copy of a Source of
// [NewSourceFromDerived] thus keeps the alias bounds of its home document
// wherever a limit of the copy is [NoLimit].
//
// The references of the result have no room past their length. A
// [WithReferences] applied over the result thus appends to a slice of its
// own. The slice of c and of every other copy stays unchanged.
func (c *sourceConfig) pinned() sourceConfig {
	out := *c
	out.references = slices.Clip(c.references)
	// The text of the new Source is a text of its own, so its parse checks
	// each named tag handle against its own directives.
	out.anyTagHandle = false

	return out
}

// limitError returns the error of a text past the byte limit n, a
// [*LimitError] of [LimitBytes] that declares the document at fault.
func limitError(n int) error {
	return Invalid(&LimitError{Kind: LimitBytes, Max: n})
}

// readLimited reads r to its end, or to one byte past limit when limit is
// less than [NoLimit]. It returns the error of [limitError] for a text
// past the limit.
func readLimited(r io.Reader, limit int) ([]byte, error) {
	data, err := limitread.ReadAll(r, limit)
	if err != nil {
		return nil, err //nolint:wrapcheck // The caller binds the error.
	}

	if len(data) > limit {
		return nil, limitError(limit)
	}

	return data, nil
}

// WithName is a [SourceOption] that sets the name of the [Source].
// [SourceError.Error] puts the name in front of the position of every
// error bound to the Source, as in "name:line:col: msg". Without the
// option, [Source.Name] returns the path [NewSourceFromFile] took, or else
// the file path. A message draws the name as
// [go.jacobcolvin.com/niceyaml/escape.Line] draws it, so a file name that
// holds a line feed stays on one line. Source.Name returns the name as
// given.
//
// The name opens the error of a read that fails too, as in "defaults: no
// such file or directory". Such a message does not spell the path that the
// read tried. The [*fs.PathError] in the chain of the error holds that
// path. [SourceError.FilePath] reports the file path of the Source, which
// is the path that the constructor sets unless [WithFilePath] sets
// another.
func WithName(name string) SourceOption {
	return func(c *sourceConfig) {
		c.name = name
	}
}

// WithFilePath is a [SourceOption] that sets the file path for the
// [Source]. Each document of the Source reports the path from
// [Node.FilePath]. A [go.jacobcolvin.com/niceyaml/matcher.FilePath]
// matcher routes on the path, and a schema directive resolves beside it.
//
// The Source keeps path as given. A relative path suits a document that is
// not a file on disk, such as a request body or a blob of a repository. A
// file path pattern matches such a path as written. For a file on disk,
// pass an absolute path, because each later reader resolves a relative one
// against the working directory it finds.
//
// A schema directive resolves a relative reference beside a relative path
// only in the file system [WithFS] gives the Source. Without one, the
// reference fails with [go.jacobcolvin.com/niceyaml/schema.ErrNoBaseDir],
// whatever the working directory holds. A program that validates a
// document from another trust domain confines its schema registry, as the
// Untrusted Documents section of the [go.jacobcolvin.com/niceyaml/schema]
// package documentation describes.
//
// [NewSourceFromFile] sets the absolute path of the file it reads, and
// [NewSourceFromFS] sets the path in its file system, so neither needs the
// option.
func WithFilePath(path string) SourceOption {
	return func(c *sourceConfig) {
		c.filePath = path
	}
}

// WithFS is a [SourceOption] that sets the file system the file path of
// the [Source] names a file in. Each document of the Source reports the
// file system from [Node.FS]. A schema reference written beside the
// document, such as a yaml-language-server directive, then resolves in
// that file system rather than as a path on disk. A schema registry reads
// each path that a directive names from fsys, so fsys decides which files
// the directive can read. The [go.jacobcolvin.com/niceyaml/schema.Access]
// of the registry does not apply to those reads, but each URL still goes
// through it. An [os.DirFS] serves the files that its symbolic links lead
// to, wherever they are. The FS of an [os.Root] refuses a link that leads
// out of its directory.
//
// [NewSourceFromFS] sets the file system. A program that reads the bytes
// itself passes WithFS beside [WithFilePath], so a Source built from those
// bytes resolves as one that NewSourceFromFS opened:
//
//	source := niceyaml.NewSourceFromBytes(data,
//		niceyaml.WithFilePath("configs/app.yaml"), niceyaml.WithFS(bundle))
//
// A schema registry distinguishes one file system from another by its
// value, so fsys must be a value that Go can compare or a map. Values that
// Go can compare include an [embed.FS] and a pointer, and the registry
// knows a map by the map itself.
// [go.jacobcolvin.com/niceyaml/schema.FileFS] gives the rule. A schema
// beside a document in a file system of any other type does not load.
//
// A registry holds fsys for as long as it keeps an entry from it, as
// FileFS describes. A program that builds a file system per document
// therefore bounds the registry with
// [go.jacobcolvin.com/niceyaml/schema.WithCacheLimit]. It can instead pass
// each file system to [go.jacobcolvin.com/niceyaml/schema.Registry.Forget]
// after it stops using the file system.
//
// Without the option, and with a nil fsys, the file path names a file on
// disk.
func WithFS(fsys fs.FS) SourceOption {
	return func(c *sourceConfig) {
		c.fsys = fsys
	}
}

// WithAllowDuplicateKeys is a [SourceOption] that sets whether a mapping
// can hold the same key twice. With the option on, the last value wins.
// The default is false, and a duplicate key is then an error.
//
// The option reaches both the parser and the decoder. A decode reads each
// key under the name that a decode into an any value gives it. That name
// is the text of a string, null for a null, and the value as [fmt.Sprint]
// prints it for any other scalar. When [Source.File] parses the document,
// the parser compares the keys of a mapping by that name. It refuses a key
// that shares the name of an earlier key of the mapping with an error that
// matches [ErrSyntax]. So it refuses 1 beside 0x1 or "1", and null beside
// ~. It compares a flow collection key only with other flow collection
// keys, by the name of each scalar inside. It compares an alias key by the
// name of its anchor.
//
// Without the option, a decode refuses two entries of one mapping that it
// reads under one name with an error that matches [ErrDecode], at the
// later key. The parser reads some of these pairs as two keys. `&k name`
// beside `*k` is one such pair, and the error reads `duplicate key
// "name"`. The flow sequence key [a] beside the quoted key "[a]" is
// another, and the error reads `duplicate key "[a]"`. A decode keeps both
// entries of [a, b] beside "[a, b]", because it reads them under the names
// "[a b]" and "[a, b]". A decode into a typed map also refuses two keys
// that give one key of the map, such as "1.0" beside 1 in a map[float64]T.
// With the option, a decode into a map keeps the later entry, and a decode
// with [WithYAMLOrderedMaps] keeps both items.
//
// A key that a `<<` merge key brings in is no duplicate. The decode reads
// the merge in the order of YAML's merge spec. A key of the mapping
// overrides a key that the merge adds, before or after the merge key, so
// server and other both read port 8080:
//
//	defaults: &defaults {host: localhost, port: 80}
//	server:
//	  <<: *defaults
//	  port: 8080
//	other:
//	  port: 8080
//	  <<: *defaults
//
// Of two sources of one merge key, the earlier wins, so `<<: [*a, *b]`
// takes a key that both define from a.
//
// A reference document of [WithReferences] parses with the option of its
// own [Source]. A duplicate key there that its Source does not allow fails
// every decode of a Source that reads it. A decode checks the keys of each
// mapping that it reads from a reference document with the option of the
// Source that decodes. The error binds at the alias in the text of that
// Source.
func WithAllowDuplicateKeys(allow bool) SourceOption {
	return func(c *sourceConfig) {
		c.allowDuplicateKeys = allow
	}
}

// WithAliasLimit is a [SourceOption] that sets whether the alias limit
// applies to the documents of the [Source]. The default is true. The limit
// refuses a document whose aliases make a reader read far more than the
// document holds. With the limit on, a decode, a
// [go.jacobcolvin.com/niceyaml/schema.Schema], and a
// [go.jacobcolvin.com/niceyaml/matcher.Content] or
// [go.jacobcolvin.com/niceyaml/matcher.Text] matcher refuse to read a
// value of such a document that holds an alias. The value of a [Node] at a
// local alias without a tag that lies outside the content of its anchor is
// the content of the anchor. The Alias Limit section of the package
// documentation describes the value at other aliases. The error matches
// [ErrExcessiveAliasing], and [IsInvalid] reports it.
//
// The limit follows the rule of gopkg.in/yaml.v3, which weighs the share
// of the nodes that aliases repeat rather than a size. So the option takes
// a bool. [WithDocumentByteLimit] and [WithDepthLimit] set the sizes that
// also bound the text that aliases write out.
//
// With the limit off, a few hundred bytes of nested aliases can keep a
// decode running for minutes. A deadline does not stop the decoder while
// it writes out the text of those aliases for a type that reads its own
// text, such as one with an UnmarshalText method. The aliases can also
// keep a schema validation running for seconds and using hundreds of MiB.
// The checks of [go.jacobcolvin.com/niceyaml/edit.Doc.Apply] grow with the
// square of the length of a chain of `<<` merge keys, in which each
// mapping merges the one before it. The Transactions section of the
// package documentation of [go.jacobcolvin.com/niceyaml/edit] gives the
// cost of one Set on such a chain. Turn the limit off only for input the
// program trusts, such as a file it ships:
//
//	source, err := niceyaml.NewSourceFromFile(path, niceyaml.WithAliasLimit(false))
//
// The option also turns off the bounds that [WithDocumentByteLimit] and
// [WithDepthLimit] put on the text the aliases of a document write out.
// The option covers the documents of the Source alone. The limit of a
// Source counts what its aliases read in the reference documents of
// [WithReferences]. The option on a reference Source does not change that
// count. The option also turns off the limits of a path read, which
// [Node.Nodes], [Node.At], and [Each] apply, as
// [go.jacobcolvin.com/niceyaml/paths.WithAliasLimit] describes. That
// covers the limit on the reads of `<<` merge keys, which inline merges
// can pass without an alias.
// [go.jacobcolvin.com/niceyaml/schema.Schema.ValidateValue] keeps its
// limit whatever the option says. The Alias Limit section of the package
// documentation describes each limit.
func WithAliasLimit(enabled bool) SourceOption {
	return func(c *sourceConfig) {
		c.skipAliasLimit = !enabled
	}
}

// WithReferences is a [SourceOption] that lets an alias in the documents
// of the [Source] name an anchor that the documents of refs define, such
// as a file of shared defaults. Every decode and every validation of those
// documents reads the anchors. Those include [Node.Decode],
// [Node.Validate], [Node.SelfValidate], [Source.ValidateDocuments], and
// the decode a [Validator] runs on the Node it gets. Pass each reference
// file as a Source of its own:
//
//	source, err := niceyaml.NewSourceFromFile("app.yaml", niceyaml.WithReferences(defaults))
//
// When two of refs define the same anchor name, their order decides which
// anchor wins. WithReferences skips a nil Source. It parses each Source of
// refs, and a reference document that does not parse fails every decode of
// the Source with the error of that parse.
//
// The edit package does not edit a document that defines and aliases an
// anchor name that refs define too. [go.jacobcolvin.com/niceyaml/edit.New]
// refuses such a document with an error that matches
// [go.jacobcolvin.com/niceyaml/edit.ErrUnsupported]. A reference anchor
// that a server adds thus blocks the edits of each upload that defines and
// aliases its name. A document that defines the name and does not alias it
// stays editable.
//
// Every Source that reads a reference Source shares its parse. A decode
// reads the anchors of refs that its aliases reach, so its cost grows with
// those anchors rather than with the size of refs. One call to
// [Node.Decode] or [Node.Validate] can run several decodes. Those include
// one for each validator that decodes and one for each
// [go.jacobcolvin.com/niceyaml/matcher.Content] matcher of a schema
// registry. Each of them reads the anchors it reaches.
//
// The alias limit of the Source counts what its aliases read in refs. A
// document that repeats a large anchor of refs many times thus fails, as
// it does with the anchor defined inside it. [WithAliasLimit] set to false
// on the Source turns that count off, and the option on a Source of refs
// does not. The Alias Limit section of the package documentation describes
// the count.
//
// The References section of the package documentation describes how an
// alias finds its anchor and what a reference Source brings. It also
// describes how a path and an error treat an alias to a reference
// document.
func WithReferences(refs ...*Source) SourceOption {
	return func(c *sourceConfig) {
		for _, ref := range refs {
			if ref == nil {
				continue
			}

			c.references = append(c.references, ref)

			if c.referenceErr == nil {
				c.referenceErr = ref.referenceErr
			}

			if c.referenceErr == nil {
				_, c.referenceErr = ref.File()
			}

			if !ref.ShowsExcerpts() || ref.noReferenceExcerpts {
				c.noReferenceExcerpts = true
			}
		}
	}
}

// WithTypeRules is a [SourceOption] that gives every decode of the
// documents of the [Source] the rules. The rules set how the types of the
// program read YAML and what their values start from. With the cidr
// [TypeRule] that [CustomUnmarshaler] shows, every decode of the file
// reads a [net.IPNet] from its CIDR text:
//
//	source, err := niceyaml.NewSourceFromFile(path, niceyaml.WithTypeRules(cidr))
//
// Every decode of the documents applies them, wherever it runs. Those
// decodes include [Node.Decode], [Node.DecodeInto], [Node.DecodeAt],
// [Node.DecodeIfPresent], [Source.Decode], [Source.DecodeInto], the decode
// a [Validator] runs on the Node it gets, and the decode function that a
// CustomUnmarshaler function gets. [Node.SelfValidate] and
// [Source.SelfValidate] spell each map key with them, and
// [Source.Defaults] starts from them. The rules also reach a decode in
// code that did not build the Source, such as a library that the program
// passes the Source to. [SelfValidateValue] does not read a Source, so the
// rules do not reach it.
//
// The defaults of [TypeDefaults] reach each of those decodes too. Give
// them to the Source only when every decode of the documents must see
// them, as TypeDefaults describes.
//
// Each decode applies the rules first, and the rules of
// [OverrideTypeRules] in the call apply over them. A call can thus replace
// a function that the Source gives a type, or remove it with a nil
// function. It can also turn the UnmarshalJSON methods off with
// JSONUnmarshalers(false). Each such change holds for that call alone.
//
// Each WithTypeRules adds to the ones before it, as the options of one
// call do. A later function for a type thus replaces an earlier one of its
// kind, and the last [JSONUnmarshalers] applies. WithTypeRules copies the
// slice rules, so the option keeps its rules when the caller changes the
// slice it passed.
//
// A Source from [NewSourceFromLayers] applies the rules of
// [MergeTypeRules]. A merge without that option takes the rules of the
// layer [MergeAs] names, or else of the lowest layer.
func WithTypeRules(rules ...TypeRule) SourceOption {
	rules = slices.Clone(rules)

	return func(c *sourceConfig) {
		c.typeRules = slices.Concat(c.typeRules, rules)
	}
}

// WithExcerpts is a [SourceOption] that sets whether errors show the text
// of the [Source] in excerpts. The default is true. Pass false for a file
// whose text holds secrets, such as a file of credentials that a user
// edits. A text that the program writes itself, such as the values it read
// from its environment, takes [WithPositions] set to false instead, which
// turns excerpts off too.
//
// An error bound in a Source with excerpts off keeps its position, its
// path, and its message, as in "secrets.yaml:3:9: $.db.port: port must be
// at least 1". [SourceError.Excerpt] reports false for it, and its
// [ErrorReport] does not hold an excerpt of the Source. [FormatError], the
// %+v verb, and [go.jacobcolvin.com/niceyaml/printer.Printer.PrintError]
// print its tree and leave out the excerpt. An error with bindings in
// several sources keeps the excerpt of each other source. A renderer that
// builds an excerpt of its own checks [Source.ShowsExcerpts] first.
//
// The option covers the excerpts this module builds, but the text still
// reaches a reader in other ways. [Annotate], [Source.View],
// [Source.Lines], [Source.Tokens], and the methods of each [Node] hand the
// text to the caller as they do for any Source. A message quotes the value
// it rejects, as in `time: invalid duration "sk-live-abcdef"`. The path of
// an error spells each key above it. The message for a missing anchor or
// for a merge key that loops back to its own anchor names the alias. The
// go-yaml error that [errors.As] finds behind a syntax error or a decode
// error holds an excerpt that go-yaml builds. That excerpt prints when a
// program prints the go-yaml error itself. A bind writes each go-yaml
// error that it reaches through wrappers without that excerpt. Each
// wrapper above the error takes the shorter text when its message copies
// the full text of the go-yaml error unchanged. Wrappers that rewrite that
// text, such as one that indents each line or one that quotes the text
// with %q, keep the excerpt of go-yaml in their messages. The message of a
// join keeps the excerpt. But the bind prints each branch of the join on
// its own, as the Errors section of the package documentation describes.
// The result of [Detach] keeps the lines of that excerpt, so its go-yaml
// error prints the same excerpt.
//
// The Source that [NewSourceFromLayers] builds has excerpts off when the
// Source of any layer has them off, by this option or by [WithPositions].
// The same holds for the Source of a reference document that a layer reads
// through [WithReferences].
func WithExcerpts(enabled bool) SourceOption {
	return func(c *sourceConfig) {
		c.noExcerpts = !enabled
	}
}

// WithPositions is a [SourceOption] that sets whether errors report
// positions in the text of the [Source]. The default is true. Pass false
// for a text that the program writes and the user cannot open, such as the
// values it read from its environment or its flags and encoded with
// [go.jacobcolvin.com/niceyaml/encoder.Marshal]. A line and a column of
// such a text name nothing the user can find, so errors name the key at
// fault by its path:
//
//	env := niceyaml.NewSourceFromBytes(data,
//		niceyaml.WithName("environment"), niceyaml.WithPositions(false))
//
// An error bound in a Source with positions off keeps its Source, its
// [Node], its path, and its message, and loses its position, as in
// "environment: $.server.port: expected integer, got string". An error
// that carries a position, a range, or a token but no path takes the path
// of the value there, which [SourceError.Path] then reports. An error at a
// place that no path names, such as a comment or a key that is a
// collection, keeps only the name of the Source in front of its message.
// [SourceError.Position], [SourceError.Range], [SourceError.Nearest], and
// [SourceError.Excerpt] report false for it. [SourceError.DocumentSpan]
// reports false for every error bound in such a Source, although
// [SourceError.DocumentIndex] reports its document. The message of an
// error without a position names its document without a line, as in
// "environment: document 2: msg". [SourceError.Unresolved] returns nil,
// because the location resolved. A child of the error that does not carry
// a location binds at the same node, as it does in any Source.
//
// Positions off turn excerpts off too, as [WithExcerpts] set to false
// does, so [Source.ShowsExcerpts] reports false. Renderers print neither
// an excerpt nor a "no excerpt:" line for such an error. The text, the
// lines, and the Nodes of the Source stay as they are. [Annotate] does not
// mark an error that lacks a position, so it does not mark the errors of
// such a Source.
//
// [NewSourceFromLayers] binds an error at a mapping that several layers
// hold in the highest of them whose Source reports positions. So does an
// error for a key that the mapping lacks. A layer with positions off thus
// sets a key of a mapping and leaves the error about a missing key in the
// file of the user. The Layers section of the package documentation gives
// the rules. The Source that NewSourceFromLayers builds reports positions
// when the Source of any of its layers does. It has excerpts off when the
// Source of any layer, or of a reference document a layer reads, has
// positions off, because its text holds the values of that Source.
func WithPositions(enabled bool) SourceOption {
	return func(c *sourceConfig) {
		c.noPositions = !enabled
	}
}

// NewSourceFromFile creates a new [*Source] by reading a file from disk.
//
// It names the [Source] by path as given, so [Source.Name] and every
// message spell the file as the caller did. It sets the file path of the
// Source to an absolute form of path, built from the working directory at
// the time of the read. Schema routing reads that file path, and a schema
// directive resolves beside it on disk. A later change of working
// directory thus moves neither the name nor the file path. [WithName] and
// [WithFilePath] replace them.
//
// The file path names the file that the read opened. A ".." element that
// follows a symbolic link steps up from the directory that the link leads
// to, as the OS steps. The file path then holds the target of the link,
// all of its links resolved, in place of the path up to that link. So
// "link/../config.yaml" takes the path of the config.yaml beside the
// target of link. A path whose ".." elements do not follow a link keeps
// every element as written, so a symlinked name or working directory stays
// in the file path. On Windows, which drops each ".." element as text, the
// file path is the form that [path/filepath.Abs] builds. A program that
// wants that form everywhere passes it to WithFilePath.
//
// NewSourceFromFile returns a nil Source and an error when it cannot read
// the file. The error is a [*SourceError] that names the Source, as in
// "app.yaml: no such file or directory". So [Bindings] reports the name
// and the file path of a file that does not read. The error matches what
// the system returned, such as [fs.ErrNotExist] and a [*fs.PathError], and
// [IsInvalid] does not report it. A file past the byte limit gives an
// error that names the Source too, as [WithByteLimit] describes.
func NewSourceFromFile(path string, opts ...SourceOption) (*Source, error) {
	// Abs fails only when the working directory has no name, and the path
	// as given is then the closest one left.
	filePath, err := filepaths.Abs(path)
	if err != nil {
		filePath = path
	}

	// Prepend the name and file path options so user options override
	// them.
	cfg := newSourceConfig(append([]SourceOption{WithName(path), WithFilePath(filePath)}, opts...))

	data, err := readFile(path, cfg.bytes())
	if err != nil {
		return nil, readSourceError(cfg, err)
	}

	return newStringSource(string(data), cfg), nil
}

// NewSourceFromFS creates a new [*Source] by reading the file at path from
// fsys, such as an [embed.FS] that ships configuration with the binary or
// an [fs.FS] a test builds. It sets the file path of the [Source] to path
// as given, the path from the root of fsys. Each document reports that
// path for schema routing. It sets the file system too, as [WithFS] does,
// so a schema directive in a document resolves beside the document in
// fsys, whatever registry validates it:
//
//	source, err := niceyaml.NewSourceFromFS(bundle, "configs/app.yaml")
//
// A directive there that names ./schema.json reads configs/schema.json
// from bundle. A document that [NewSourceFromFile] opens resolves its
// directive on disk, so one registry validates both. The registry holds
// fsys for as long as it keeps an entry from it, as [WithFS] describes.
//
// NewSourceFromFS returns a nil Source and an error when it cannot read
// the file. The error is a [*SourceError] that names the Source, as the
// error of [NewSourceFromFile] does. It matches what fsys returned, and
// [IsInvalid] does not report it. A file past the byte limit gives an
// error that names the Source too, as [WithByteLimit] describes.
func NewSourceFromFS(fsys fs.FS, path string, opts ...SourceOption) (*Source, error) {
	cfg := newSourceConfig(append([]SourceOption{WithFilePath(path), WithFS(fsys)}, opts...))

	f, err := fsys.Open(path)
	if err != nil {
		return nil, readSourceError(cfg, err)
	}

	defer f.Close() //nolint:errcheck // A read-only file has nothing to flush.

	data, err := readLimited(f, cfg.bytes())
	if err != nil {
		return nil, readSourceError(cfg, err)
	}

	return newStringSource(string(data), cfg), nil
}

// NewSourceFromReader creates a new [*Source] by reading all of r, such as
// standard input or the body of an HTTP request. Only [WithFilePath] gives
// the Source a file path, and [WithName] names it in output:
//
//	source, err := niceyaml.NewSourceFromReader(os.Stdin, niceyaml.WithName("<stdin>"))
//
// NewSourceFromReader returns a nil Source and an error when it cannot
// read r. The error is a [*SourceError] that names the Source, as in
// "<stdin>: unexpected EOF". It matches the error of r, and [IsInvalid]
// does not report it. Without WithName, the message is the error of r
// alone. A text past the byte limit gives an error that names the Source
// too, as [WithByteLimit] describes.
func NewSourceFromReader(r io.Reader, opts ...SourceOption) (*Source, error) {
	cfg := newSourceConfig(opts)

	data, err := readLimited(r, cfg.bytes())
	if err != nil {
		return nil, readSourceError(cfg, err)
	}

	return newStringSource(string(data), cfg), nil
}

// NewSourceFromBytes creates a new [*Source] from raw YAML bytes.
func NewSourceFromBytes(data []byte, opts ...SourceOption) *Source {
	return NewSourceFromString(string(data), opts...)
}

// NewSourceFromString creates a new [*Source] from a YAML string using
// [tokens.Tokenize]. Tokenize drops the byte order marks YAML allows, so
// the tokens and lines of the Source do not hold any mark. A key thus does
// not read a mark as part of its text. The Source keeps src as it is, and
// [Source.Text] returns it with every mark.
//
// A Source of a text past the byte limit keeps the text, its tokens, and
// its lines. The parser does not read the text, so the Source holds one
// document, which fails with an error that matches [ErrLimit], as
// [WithByteLimit] describes.
func NewSourceFromString(src string, opts ...SourceOption) *Source {
	return newStringSource(src, newSourceConfig(opts))
}

// newStringSource returns the [Source] that [NewSourceFromString] creates
// from src with the settings cfg. Each constructor resolves its options
// once and hands the result here, so an option runs once per Source.
func newStringSource(src string, cfg sourceConfig) *Source {
	// Nothing else holds the stream that Tokenize returns, so the Source
	// shifts its tokens in place.
	tks := reposition.Reset(tokens.Tokenize(src))
	s := &Source{input: src, lines: line.NewLines(tks), sourceConfig: cfg}

	// The lines hold each token of tks, and tks does not hold a nil token,
	// so the lines give back tks. The stream of lines without a token is
	// nil.
	if len(tks) > 0 {
		s.stream = tks
	}

	return s
}

// WithText returns a new [*Source] of text that holds every setting of the
// [Source], with opts applied over them. The settings are its name, its
// file path, its file system, its references, its type rules, its limits,
// and its excerpts. A program that rewrites the file of the Source parses
// the new text through it, as the next read of the file does:
//
//	next := source.WithText(formatted)
//	next = source.WithText(formatted, niceyaml.WithName("formatted"))
//
// A program gives one document of a file a Source of its own through the
// [Node.Text] of the root of the document. That text holds the byte order
// mark that opens the document:
//
//	one := source.WithText(doc.Text())
//
// The limits of the new Source are those of the Source, as
// [Source.ByteLimit], [Source.DocumentByteLimit], and [Source.DepthLimit]
// report them. The new Source is a Source of text as [NewSourceFromString]
// builds one, whatever the Source is. A Source of layers thus gives a
// Source of text, not a merge. A Source of [NewSourceFromDerived] gives
// one that binds its errors in itself. It keeps the bounds that the limits
// of its home document put on the aliases of the text, as the Source does.
//
// A nil Source does not hold any settings, so WithText on it is
// NewSourceFromString.
func (s *Source) WithText(text string, opts ...SourceOption) *Source {
	if s == nil {
		return NewSourceFromString(text, opts...)
	}

	cfg := s.pinned()

	for _, opt := range opts {
		opt(&cfg)
	}

	return newStringSource(text, cfg)
}

// readSourceError returns err, the error of a read that failed, bound to a
// [Source] of cfg without text. The read did not take the text in, so the
// Source does not hold the text or any of its lines. The error names the
// Source as the error of a Source from [NewSourceFromString] names it.
//
// The error of a text past the byte limit declares the document at fault
// already. Any other err is no fault of the document, so the result wraps
// it in [Unchecked]. [os.Open] and a file read return a [*fs.PathError]
// itself. For such an err, the message is the reason that the system gives
// without the path, because the name of the Source opens the message. Any
// other err keeps its whole message, so the context that a reader adds
// around a [*fs.PathError] stays in it.
func readSourceError(cfg sourceConfig, err error) error {
	if !errors.Is(err, ErrLimit) {
		reason := err.Error()

		pathErr, ok := err.(*fs.PathError) //nolint:errorlint // Only the error itself, so a wrapper keeps its context.
		if ok && pathErr.Err != nil {
			reason = pathErr.Err.Error()
		}

		err = Unchecked(&markedError{err: err, msg: reason})
	}

	return (&Source{sourceConfig: cfg}).Bind(err)
}

// readFile reads the file at path from disk, to one byte past limit when
// limit is less than [NoLimit], as [readLimited] reads it.
func readFile(path string, limit int) ([]byte, error) {
	f, err := os.Open(path) //nolint:gosec // User-provided file paths are intentional.
	if err != nil {
		return nil, err //nolint:wrapcheck // The caller binds the error.
	}

	defer f.Close() //nolint:errcheck // A read-only file has nothing to flush.

	return readLimited(f, limit)
}

// parserOptions returns the options the Source parses its tokens with.
func (s *Source) parserOptions() []yamlparse.Option {
	var opts []yamlparse.Option

	if s.allowDuplicateKeys {
		opts = append(opts, yamlparse.AllowDuplicateMapKey())
	}

	if s.anyTagHandle {
		opts = append(opts, yamlparse.AnyTagHandle())
	}

	return opts
}

// decodeOptions returns the options of every decode of a document of the
// Source.
func (s *Source) decodeOptions() []yamldecode.DecodeOption {
	if s.allowDuplicateKeys {
		return []yamldecode.DecodeOption{yamldecode.AllowDuplicateMapKey()}
	}

	return nil
}

// referenceAnchors returns the anchors of the reference documents of the
// Source, or nil for a Source without reference documents. An alias of its
// documents reads them when it names an anchor that does not appear before
// it. The first call builds the table over the tables of the reference
// Sources, which each of them builds once.
//
// A Source with one reference Source reads the table of that Source
// itself, because a table over it alone holds the same anchors. Every
// Source that reads only that reference Source thus shares what the table
// keeps, such as the weights of its anchors for the alias limit.
func (s *Source) referenceAnchors() *reftable.Table {
	if len(s.references) == 0 {
		return nil
	}

	return s.refAnchors.get(func() *reftable.Table {
		if len(s.references) == 1 {
			return s.references[0].exportedAnchors()
		}

		tables := make([]*reftable.Table, len(s.references))
		for i, ref := range s.references {
			tables[i] = ref.exportedAnchors()
		}

		return reftable.New(nil, tables...)
	})
}

// referenceWeights returns what the alias limit weighs for the anchors of
// the reference documents of the Source, or nil for a Source without
// reference documents.
func (s *Source) referenceWeights() *aliasing.ReferenceWeights {
	return s.referenceAnchors().Weights()
}

// referenceValue returns the node that an alias of name reads in the
// anchor of name that the reference documents of the Source define, as
// [paths.WithReferenceAnchors] takes it. [reftable.Table.Value] gives that
// node. That node is the tag right above the anchor where a tag comes
// before the anchor, and the value of the anchor otherwise. The result
// reports false when the reference documents do not define the name.
func (s *Source) referenceValue(name string) (ast.Node, bool) {
	return s.referenceAnchors().Value(name)
}

// referenceAlias returns the node that alias reads in the reference
// documents of the Source, in the anchor of the name of alias, as
// [Source.referenceValue] finds it. It reports false when alias does not
// have a name or the reference documents do not define one.
func (s *Source) referenceAlias(alias *ast.AliasNode) (ast.Node, bool) {
	name, ok := astnode.Name(alias.Value)
	if !ok {
		return nil, false
	}

	return s.referenceValue(name)
}

// referenceName returns the name of the reference Source whose anchor of
// name the reference documents of s define, as [Source.referenceValue]
// finds it. A reference Source that reads the anchor through its own
// reference documents names it too. It reports false when the reference
// documents do not define name.
func (s *Source) referenceName(name string) (string, bool) {
	anchor, ok := s.referenceAnchors().Anchor(name)
	if !ok {
		return "", false
	}

	for _, ref := range slices.Backward(s.references) {
		if a, ok := ref.exportedAnchors().Anchor(name); ok && a == anchor {
			return ref.Name(), true
		}
	}

	return "", false
}

// referenceDocuments returns the documents of the reference Sources of s,
// and of their own reference Sources, once each. Seen holds the Sources
// that an earlier call read, so a Source that two references read counts
// once.
func (s *Source) referenceDocuments(seen map[*Source]bool) []*Node {
	var out []*Node

	for _, ref := range s.references {
		if seen[ref] {
			continue
		}

		seen[ref] = true

		out = append(out, ref.documents()...)
		out = append(out, ref.referenceDocuments(seen)...)
	}

	return out
}

// referenceDocumentHolding returns the root of the document of the
// reference documents of s that holds tk, as [Source.referenceDocuments]
// lists them, or nil when none of them holds it.
func (s *Source) referenceDocumentHolding(tk *token.Token) *Node {
	for _, doc := range s.referenceDocuments(map[*Source]bool{}) {
		if doc.doc.err == nil && doc.doc.holds(tk) {
			return doc
		}
	}

	return nil
}

// exportedAnchors returns the anchors a Source finds in s when it reads s
// through [WithReferences]. Those are the anchors of the documents of s
// over those of the reference documents of s.
func (s *Source) exportedAnchors() *reftable.Table {
	return s.exported.get(func() *reftable.Table {
		var bodies []ast.Node

		for _, doc := range s.documents() {
			if doc.doc.err == nil && doc.doc.root != nil {
				bodies = append(bodies, doc.doc.root.Body)
			}
		}

		return reftable.New(bodies, s.referenceAnchors())
	})
}

// Name returns the name of the [Source]: the one [WithName] set, the path
// [NewSourceFromFile] read as its caller gave it, or else the file path.
// It returns an empty string when the Source does not have any of them,
// and for a nil Source.
func (s *Source) Name() string {
	if s == nil {
		return ""
	}

	if s.name == "" {
		return s.filePath
	}

	return s.name
}

// FilePath returns the file path of the [Source], which schema routing
// reads. It is the absolute path of the file [NewSourceFromFile] read, the
// path in the file system [NewSourceFromFS] read from, or the path
// [WithFilePath] set, as given. A message or a report names the file with
// [Source.Name], which spells it as the caller did.
//
// A Source of [NewSourceFromLayers] has the file path of one layer, but
// its text is the merge of every layer, not the text of that file. A
// program that writes a file thus tests len(src.Layers()) > 0 first, as
// [Source.Layers] describes.
//
// FilePath returns an empty string when none of those set it, and for a
// nil Source.
func (s *Source) FilePath() string {
	if s == nil {
		return ""
	}

	return s.filePath
}

// FS returns the file system the file path of the [Source] names a file
// in, which [NewSourceFromFS] or [WithFS] sets. It returns nil when
// neither set one, and the file path then names a file on disk. It also
// returns nil for a nil Source. A Source that WithFS gave a file system
// but not a path returns that file system.
func (s *Source) FS() fs.FS {
	if s == nil {
		return nil
	}

	return s.fsys
}

// ShowsExcerpts reports whether errors show the text of the [Source] in
// excerpts, as [WithExcerpts] sets. It reports false for a Source with
// positions off, as [WithPositions] sets them. A renderer that builds an
// excerpt of its own, from [Source.View] and [Annotate], checks
// ShowsExcerpts first. A nil Source does not hold any text, so
// ShowsExcerpts reports true for it, as it does for a Source without
// options.
func (s *Source) ShowsExcerpts() bool {
	return s == nil || (!s.noExcerpts && !s.noPositions)
}

// ReportsPositions reports whether errors bound in the [Source] report
// positions in its text, as [WithPositions] sets. It reports true for a
// nil Source, as it does for a Source without options.
func (s *Source) ReportsPositions() bool {
	return s == nil || !s.noPositions
}

// ByteLimit returns the most bytes the [Source] reads from a file or a
// reader, and the most it parses, as [WithByteLimit] sets it, or
// [DefaultByteLimit] without the option. It returns [NoLimit] when the
// check is off, as for a Source whose text niceyaml wrote, such as one of
// [NewSourceFromLayers], and for a nil Source. A program that rewrites the
// file of the Source checks the new text against it before the write. So
// the next read of the file passes:
//
//	if len(next) > src.ByteLimit() {
//		return errTooLarge
//	}
func (s *Source) ByteLimit() int {
	if s == nil {
		return NoLimit
	}

	return s.bytes()
}

// DocumentByteLimit returns the most bytes of text a document of the
// [Source] holds, as [WithDocumentByteLimit] sets it, or
// [DefaultDocumentByteLimit] without the option. It returns [NoLimit] when
// the check is off, as for a Source whose text niceyaml wrote, such as one
// of [NewSourceFromLayers], and for a nil Source. A program that rewrites
// one document of the file of the Source checks the new text of the
// document against it, beside the text of the file against
// [Source.ByteLimit].
func (s *Source) DocumentByteLimit() int {
	if s == nil {
		return NoLimit
	}

	return s.docBytes()
}

// DepthLimit returns the most levels a document of the [Source] nests, as
// [WithDepthLimit] sets it, or [DefaultDepthLimit] without the option. It
// returns [NoLimit] when the check is off, as for a Source whose text
// niceyaml wrote, such as one of [NewSourceFromLayers], and for a nil
// Source.
func (s *Source) DepthLimit() int {
	if s == nil {
		return NoLimit
	}

	return s.depth()
}

// AllowsDuplicateKeys reports whether a document of the [Source] can hold
// a mapping with the same key twice, as [WithAllowDuplicateKeys] sets it.
// The setting reaches the parse of the document and each decode of the
// Source. It reports false for a nil Source.
func (s *Source) AllowsDuplicateKeys() bool {
	return s != nil && s.allowDuplicateKeys
}

// LimitsAliases reports whether the alias limit applies to the documents
// of the [Source], as [WithAliasLimit] sets it. It reports true for a nil
// Source, as it does for a Source without options.
func (s *Source) LimitsAliases() bool {
	return s == nil || !s.skipAliasLimit
}

// References returns the reference Sources of the [Source], those that
// [WithReferences] gave, in the order given. Each of them holds its own
// references. Each call returns a new slice, and References returns nil
// for a Source without references and for a nil Source.
func (s *Source) References() []*Source {
	if s == nil {
		return nil
	}

	return slices.Clone(s.references)
}

// Layers returns the layers that [NewSourceFromLayers] merged into the
// [Source], lowest first. Each layer is the [*Node] that the merge read.
// That Node is the document of a Source layer, or the Node that the caller
// passed, such as a scope of [Node.At]. A program that watches the files
// of a merge reads their paths there:
//
//	for _, layer := range merged.Layers() {
//		watch(layer.FilePath())
//	}
//
// A layer that is itself a merged Source comes back as it is. A caller
// that wants every file of such a merge calls Layers again on the
// [Node.Source] of that layer.
//
// The text of a Source with layers is text that niceyaml wrote, not the
// text of the file that [Source.FilePath] names. A program that writes a
// file checks len(src.Layers()) > 0 first. For such a Source, it edits the
// file that holds each value, which [Node.Origin] finds.
//
// Each call returns a new slice, and Layers returns nil for any other
// Source and for a nil Source.
func (s *Source) Layers() []*Node {
	if s == nil || s.layers == nil {
		return nil
	}

	nodes := make([]*Node, 0, len(s.layers.layers))
	for _, l := range s.layers.layers {
		nodes = append(nodes, l.node)
	}

	return nodes
}

// TypeRules returns the rules that every decode of the documents of the
// [Source] applies, those of each [WithTypeRules], in the order given. A
// Source of [NewSourceFromLayers] returns those that its merge takes. A
// program that derives a Source from this one, through [Source.WithText]
// or [NewSourceFromDerived], puts rules of its own under these by passing
// both lists in that order:
//
//	niceyaml.WithTypeRules(slices.Concat(own, src.TypeRules())...)
//
// Each call returns a new slice, and TypeRules returns nil for a Source
// without rules and for a nil Source.
func (s *Source) TypeRules() []TypeRule {
	if s == nil {
		return nil
	}

	return slices.Clone(s.typeRules)
}

// Text returns the text the [Source] read, byte for byte. It keeps the
// bytes that the lines of the Source drop or rewrite. Those are a byte
// order mark, the "\r" of a CRLF line ending, the final line ending, and
// each byte that is not valid UTF-8. A program that edits a file in place
// cuts the text at the offsets that [Source.Offset] returns. The example
// cuts around a scalar on one line:
//
//	ranges, err := doc.Ranges(paths.Doc().Child("spec", "replicas"))
//	if err != nil {
//		return err
//	}
//
//	start, _ := source.Offset(ranges[0].Start)
//	end, _ := source.Offset(ranges[0].End)
//
//	text := source.Text()
//	fixed := text[:start] + "5" + text[end:]
//
// The text of a Source with [Source.Layers] is the merge that niceyaml
// wrote from every layer, not the text of the file that [Source.FilePath]
// names. The test for such a Source is len(src.Layers()) > 0.
//
// A nil Source does not hold any text, so Text returns an empty string for
// it.
func (s *Source) Text() string {
	if s == nil {
		return ""
	}

	return s.input
}

// Offset returns the byte offset in [Source.Text] of the rune at pos, a
// position in the coordinates of [Source.Lines], and true. The offsets of
// the Start and the End of a [position.Range] cut the text the range
// covers out of Source.Text.
//
// A column counts runes, and a line ending takes one column whether it is
// LF, CRLF, or a bare CR, as [line.Lines.Runes] yields it. A byte that is
// not valid UTF-8 takes one column too. A byte order mark that
// [tokens.Tokenize] dropped lies before column 0 of its line, so the
// offset of column 0 is past the mark.
//
// A position can name the end of a line or of the text, as the End of a
// range does. The offset of the column past a line ending is where the
// next line starts. For a text without a final line ending, the offset of
// the column past the last rune is the length of the text. For a text with
// a final line ending, the offset of column 0 of the line after it is the
// length of the text.
//
// [Source.UTF16Column] counts the same column in UTF-16 code units, for a
// client of the Language Server Protocol.
//
// Offset reads the start of the line from an index and then walks the
// runes of that line up to the column. A column counts runes and an offset
// counts bytes, so a call takes time in proportion to the column. That
// time matters only on a line of many thousands of runes, such as a
// minified document.
//
// Offset reports false for a position outside the text. A position is
// outside the text when it has a negative line or column, a line past the
// last, or a column past the end of its line. Offset also reports false
// for a nil Source, which does not hold any text.
func (s *Source) Offset(pos position.Position) (int, bool) {
	if s == nil || pos.Line < 0 || pos.Col < 0 {
		return 0, false
	}

	return s.offsets.get(func() bom.Index { return bom.NewIndex(s.input) }).Offset(pos.Line, pos.Col)
}

// lineStart returns the byte offset in [Source.Text] where line ln starts,
// before a byte order mark that the tokenizer dropped from its start. It
// returns the length of the text for a line past the last.
func (s *Source) lineStart(ln int) int {
	off, ok := s.Offset(position.New(ln, 0))
	if !ok {
		return len(s.input)
	}

	// Column 0 of a line lies past a mark that the tokenizer dropped. The
	// line before it ends with a line break, so a mark in front of the
	// column is such a mark.
	if strings.HasSuffix(s.input[:off], bom.Mark) {
		off -= len(bom.Mark)
	}

	return off
}

// PositionAt returns the position in the coordinates of [Source.Lines] of
// the rune that holds the byte at off in [Source.Text], and true. It is
// the inverse of [Source.Offset], and it counts as Offset counts. A column
// counts runes. A line ending takes one column whether it is LF, CRLF, or
// a bare CR, and so does a byte that is not valid UTF-8. Each byte of a
// multi-byte rune thus has the position of that rune, and each byte of a
// line ending has the column after the content of its line. A byte of a
// byte order mark that [tokens.Tokenize] dropped has column 0 of its line,
// because the mark lies before that column.
//
// The length of the text is a valid offset, as the End of a range at the
// end of the text is. It has the column past the last rune, or column 0 of
// the line after a final line ending. A program with a byte offset from a
// regexp over Source.Text finds the path of the value there:
//
//	pos, ok := source.PositionAt(match[0])
//	if ok {
//		path, _ := doc.PathAt(pos)
//	}
//
// PositionAt finds the line by search and then walks the runes of that
// line up to off, as [Source.Offset] walks them up to a column. A call
// thus takes time in proportion to the column it returns.
//
// PositionAt reports false for a negative off and for one past the length
// of the text. It also reports false for a nil Source, which does not hold
// any text.
func (s *Source) PositionAt(off int) (position.Position, bool) {
	if s == nil {
		return position.Position{}, false
	}

	ln, col, ok := s.offsets.get(func() bom.Index { return bom.NewIndex(s.input) }).Position(off)
	if !ok {
		return position.Position{}, false
	}

	return position.New(ln, col), true
}

// UTF16Column returns the column of pos, a position in the coordinates of
// [Source.Lines], counted in the UTF-16 code units of its line, and true.
// A language server sends that column to a client of the Language Server
// Protocol (LSP). UTF-16 is the one position encoding that every LSP
// client supports. The line of pos stays the same, so a diagnostic
// converts the Start and the End of its range:
//
//	for p := range niceyaml.Problems(err) {
//		r, _ := p.Range()
//		start, _ := src.UTF16Column(r.Start)
//		end, _ := src.UTF16Column(r.End)
//		publish(r.Start.Line, start, r.End.Line, end, p.Message())
//	}
//
// UTF16Column counts the runes in front of pos as [Source.Offset] counts
// them. A rune outside the Basic Multilingual Plane, such as an emoji,
// takes two units, and every other rune takes one. A line ending takes one
// unit whether it is LF, CRLF, or a bare CR, and so does a byte that is
// not valid UTF-8. The two counts thus differ only on a line that holds a
// rune outside that plane in front of pos.
//
// A byte order mark that [tokens.Tokenize] dropped lies before column 0 of
// its line, so it does not take a unit. An editor strips a mark at the
// start of a file, so it agrees on that line. An editor that keeps a mark
// later in the file, such as one in front of a document marker, counts one
// unit more on that line than UTF16Column does.
//
// A column in UTF-8 bytes is Offset(pos) minus the offset of column 0 of
// its line. A report in the Static Analysis Results Interchange Format
// (SARIF) does not convert its columns. Its log sets columnKind to
// "unicodeCodePoints", and SARIF then counts columns in runes.
//
// UTF16Column walks the runes of the line up to the column, as Offset
// walks them, so a call takes time in proportion to the column.
//
// UTF16Column reports false where Offset does. Such a position has a
// negative line or column, a line past the last, or a column past the end
// of its line. A nil Source, which does not hold any text, reports false
// too.
func (s *Source) UTF16Column(pos position.Position) (int, bool) {
	if s == nil {
		return 0, false
	}

	return s.offsets.get(func() bom.Index { return bom.NewIndex(s.input) }).UTF16Column(pos.Line, pos.Col)
}

// PositionAtUTF16 returns the position of the rune that holds the UTF-16
// code unit at col on line ln, and true. Both ln and col count from 0, and
// the position is in the coordinates of [Source.Lines]. It is the inverse
// of [Source.UTF16Column], and it counts as UTF16Column counts. A language
// server converts a cursor from a client of the Language Server Protocol
// before it finds the value there:
//
//	if pos, ok := src.PositionAtUTF16(line, character); ok {
//		if doc, ok := src.DocumentAt(pos); ok {
//			path, _ := doc.PathAt(pos)
//		}
//	}
//
// The second unit of a surrogate pair names the rune of that pair, as a
// byte inside a rune does for [Source.PositionAt]. The unit after the
// content of a line names its line ending. The unit after the line ending
// names the column past it on the same line, and [Source.Offset] places
// that column where the next line starts. A byte order mark that
// [tokens.Tokenize] dropped lies before unit 0 of its line, as UTF16Column
// describes.
//
// PositionAtUTF16 walks the runes of the line up to col, so a call takes
// time in proportion to the column it returns.
//
// PositionAtUTF16 reports false for a negative ln or col, for a line past
// the last, and for a col past the end of its line. Such a col lies more
// than one unit after the content of a line with a line ending, or after
// the content of the last line of a text without one. It also reports
// false for a nil Source, which does not hold any text.
func (s *Source) PositionAtUTF16(ln, col int) (position.Position, bool) {
	if s == nil {
		return position.Position{}, false
	}

	idx := s.offsets.get(func() bom.Index { return bom.NewIndex(s.input) })

	runes, ok := idx.ColumnAtUTF16(ln, col)
	if !ok {
		return position.Position{}, false
	}

	return position.New(ln, runes), true
}

// DocumentAt returns the root [*Node] of the document whose [Node.Span]
// holds the line of pos, a position in the coordinates of [Source.Lines],
// and true. It picks the document as [Source.Bind] picks the one that a
// [position.Position] or a [position.Range] in an error binds to. A cursor
// in a file of several documents thus reaches the Node that [Node.PathAt]
// and [Node.NodeAt] answer for:
//
//	if doc, ok := src.DocumentAt(cursor); ok {
//		path, _ := doc.PathAt(cursor)
//	}
//
// The column of pos does not matter, so a column past the end of the line
// names the line too. The document might be an empty one that
// [Source.Documents] leaves out, or one that did not parse, as
// [Source.AllDocuments] describes. A Source that [NewSourceFromLayers]
// built holds one document, which every line of its text belongs to.
//
// DocumentAt reports false for a nil Source, for a line outside the lines
// of the Source, and for a line that no document spans.
func (s *Source) DocumentAt(pos position.Position) (*Node, bool) {
	if s == nil || pos.Line < 0 || pos.Line >= s.lines.Len() {
		return nil, false
	}

	node := binder{src: s, route: true}.nodeAt(pos.Line)

	return node, node != nil
}

// Tokens returns the full [token.Tokens] stream of the [Source], the
// tokens that its lines hold, in order, as [line.Lines.Tokens] rebuilds
// them. Each call returns a new slice that holds the same tokens. See
// [line.Lines.Tokens] for how a token cut across lines comes back whole.
//
// The Source keeps using the tokens, so treat them as read-only. The
// Source builds them from its text with [tokens.Tokenize], so the Line and
// Column of each token name the rune where its text starts.
//
// The go-yaml parser does not read these tokens as they are. It rejects
// some valid documents in them, such as one with a tab on a blank line
// ahead of the first key. Hand the parser the stream that
// [tokens.ForParser] returns. The parser then builds the tree that go-yaml
// builds from the text. Go-yaml rejects some documents that [Source.File]
// accepts, such as one with a comment below a flow collection at its root.
// For the tree that File builds, take the File of a second Source, as
// Source.File describes.
//
// A nil Source does not hold any tokens, so Tokens returns nil for it.
func (s *Source) Tokens() token.Tokens {
	if s == nil {
		return nil
	}

	return slices.Clone(s.stream)
}

// Documents returns the root [*Node] of each YAML document of this
// [Source] that holds content, in file order. It suits a caller that
// decodes or validates each document of a file that holds several:
//
//	for _, doc := range source.Documents() {
//		manifest, err := doc.Decode[Manifest](ctx, strict)
//		if err != nil {
//			return err
//		}
//	}
//
// It leaves out each empty document of a file that holds a document with
// content, such as the one a trailing "---" leaves. [Source.AllDocuments]
// returns every document. For a file without content, Documents returns
// one empty document, which decodes to the zero value. The Documents
// section of the package documentation describes which documents are
// empty.
//
// The Node of a document that did not parse keeps its place in the slice.
// [Node.Err] returns the error of its parse, and so do the methods that
// read its tree, such as [Node.Decode]. The loop in the example thus meets
// each such error where it meets the errors of the documents that parsed.
// [Source.File] returns every such error of the file at once, and
// [Source.ValidateDocuments] reports a single copy of an error that two
// documents share.
//
// The first call parses the Source. Every call returns the same Nodes in a
// new slice, so a caller that reorders the slice does not change the
// Source.
func (s *Source) Documents() []*Node {
	return slices.Clone(s.contentDocuments())
}

// AllDocuments returns the root [*Node] of every YAML document of this
// [Source], in file order, whether the document parsed or not and whether
// it holds content or not. It suits a caller that renders, diffs, or
// reports each document:
//
//	for _, doc := range source.AllDocuments() {
//		if err := doc.Err(); err != nil {
//			log.Print(niceyaml.FormatError(err))
//
//			continue
//		}
//
//		lipgloss.Println(p.Print(doc.View()))
//	}
//
// The Node at index i is the one whose [Node.DocumentIndex] is i. For a
// file in which every document parses, AllDocuments returns the Nodes that
// [Source.Documents] returns when each document of the file holds content,
// or when the file holds one empty document alone.
//
// A document that a directive follows, without a "..." marker that ends
// the document first, parses together with the document after the
// directive. A syntax error in either document fails both. Both return
// that error, bound to the one of the two that holds its location. When
// the location lies past both, as the "---" of a quoted scalar that does
// not close does, the error binds to the later of the two. A loop that
// collects the error of each document thus holds it twice.
// [Source.ValidateDocuments] reports it once.
//
// Every call returns the same Nodes in a new slice.
func (s *Source) AllDocuments() []*Node {
	return slices.Clone(s.documents())
}

// ValidateDocuments runs v on each document that [Source.Documents]
// returns, in file order, as [Node.Validate] runs it. A document that did
// not parse reports the error of its parse, and two documents that parse
// together report theirs once, as [Source.AllDocuments] describes. One
// call thus reports the error of each document that did not parse beside
// what v reports for each document that parsed:
//
//	err := source.ValidateDocuments(ctx, niceyaml.MultiValidator(schema, names))
//	if err != nil {
//		log.Print(niceyaml.FormatError(err))
//	}
//
// The result is the error of the one document that fails, or else one
// [*SourceError] bound to the Source. That binding heads the error of each
// document that fails, in file order. Its message and its %+v verb thus
// list at most [ErrorListLimit] problems, however many documents fail.
// [errors.As] with a *SourceError target finds that binding itself, and
// [Bindings] yields each error that the result heads. An error bound to a
// document reports its index through [SourceError.DocumentIndex]. The
// error of ctx is bound to the Source alone and does not report an index:
//
//	for bound := range niceyaml.Bindings(err) {
//		if index, ok := bound.DocumentIndex(); ok {
//			fmt.Printf("document %d\n", index+1)
//		}
//		fmt.Println(niceyaml.FormatError(bound))
//	}
//
// It leaves out the empty documents that Source.Documents leaves out. The
// validator v thus runs on the documents with content, or on the one empty
// document of a file without content. A schema that wants a mapping then
// rejects an empty file, unless [SkipEmpty] wraps v.
//
// ValidateDocuments panics if v is nil, including a v that holds a nil
// pointer or func. A caller that checks only the syntax of a file passes
// the Validator from [NoValidator]. With a ctx that has not ended,
// ValidateDocuments then returns the error [Source.File] returns.
//
// ValidateDocuments checks ctx before each document and one more time
// after the last. After ctx ends, ValidateDocuments does not validate
// another document. The result then holds the error of ctx bound to the
// Source, unless an error in the result already wraps it. A deadline that
// v reports of its own fails its document alone.
//
// ValidateDocuments takes any number of documents, so a file of two
// documents with content that passes it still fails [Source.Decode] with
// [ErrMultipleDocuments].
func (s *Source) ValidateDocuments(ctx context.Context, v Validator) error {
	mustValidator("Source.ValidateDocuments", v)

	var (
		errs []error
		// The error of the parse of the document before, which the next
		// document shares when a directive between the two made them parse
		// together.
		prev error
	)

	// Each document that did not parse reports the error of its own parse.
	for _, doc := range s.contentDocuments() {
		if ctx.Err() != nil {
			break
		}

		err := doc.Validate(ctx, v)

		shared := doc.doc.err != nil && errors.Is(doc.doc.err, prev)
		prev = doc.doc.err

		if err != nil && !shared {
			errs = append(errs, err)
		}
	}

	err := ctx.Err()
	if err != nil && !slices.ContainsFunc(errs, func(e error) bool { return errors.Is(e, err) }) {
		errs = append(errs, s.Bind(err))
	}

	// When the documents report the errors of the parse alone, the result
	// is the error that [Source.File] returns.
	if p := s.parsed.get(s.parse); slices.Equal(errs, p.errs) {
		return p.err
	}

	return s.Bind(multierr.Join(errs))
}

// documents returns the root [*Node] of each YAML document, as
// [Source.AllDocuments] does. It returns the slice that the Source keeps
// rather than a copy, so a caller must not change it.
func (s *Source) documents() []*Node {
	return s.parsed.get(s.parse).docs
}

// contentDocuments returns the roots [Source.Documents] returns, in the
// slice the Source keeps rather than a copy, so a caller must not change
// it.
func (s *Source) contentDocuments() []*Node {
	return s.parsed.get(s.parse).content
}

// pickContentDocuments returns the documents of docs that are not empty,
// or the first one when all are empty. A file of empty documents thus
// reads as an empty file. An empty document beside content is what a
// separator left.
func pickContentDocuments(docs []*Node) []*Node {
	if !slices.ContainsFunc(docs, func(doc *Node) bool { return !doc.IsEmpty() }) {
		// The result does not take any of the capacity of docs. So an
		// append to it does not replace any document of docs.
		return docs[:1:1]
	}

	return slices.DeleteFunc(slices.Clone(docs), (*Node).IsEmpty)
}

// Document returns the root [*Node] of a [Source] that holds a single YAML
// document among those that [Source.Documents] returns. [Source.Decode]
// decodes that document in one step. Document suits a caller that reads a
// configuration file in more than one step, such as one that scopes a Node
// with [Node.At] or binds a check with [Node.Bind]:
//
//	doc, err := niceyaml.NewSourceFromString(yamlContent).Document()
//	if err != nil {
//		return err
//	}
//
//	config, err := doc.Decode[Config](ctx, niceyaml.WithValidator(validator))
//
// A file that opens with a comment header, ends in "---", or does not hold
// any content still holds a single document, as the Documents section of
// the package documentation describes. [Node.DocumentIndex] gives the
// place of the document among every document of the file.
//
// For a file with a document that does not parse, Document returns the
// error that [Source.File] returns, however many of its other documents
// parse. For a file of more than one document, it returns an error that
// wraps [ErrMultipleDocuments]. The error binds to the Source at the
// header of the second document, or at the first token of its content when
// a "..." marker rather than a header opens it. Use Source.Documents for a
// file that might hold several.
func (s *Source) Document() (*Node, error) {
	_, err := s.File()
	if err != nil {
		return nil, err
	}

	doc, err := s.single()
	if err != nil {
		return nil, s.Bind(err)
	}

	return doc, nil
}

// DecodeInto validates and decodes the one document of the [Source] into
// v, as [Node.DecodeInto] decodes the root Node [Source.Document] returns.
// For a Source that holds more than one document, DecodeInto returns the
// error that Source.Document returns. A configuration file that must hold
// one document thus decodes in one step and reports a second document as
// an error.
func (s *Source) DecodeInto(ctx context.Context, v any, opts ...DecodeOption) error {
	doc, err := s.Document()
	if err != nil {
		return err
	}

	return doc.DecodeInto(ctx, v, opts...)
}

// SelfValidate runs the self-validation step of [Source.DecodeInto] on its
// own, on v through the one document of the [Source], as
// [Node.SelfValidate] runs it through the root Node [Source.Document]
// returns. For a Source that holds more than one document, or a document
// that does not parse, SelfValidate returns the error that Source.Document
// returns.
//
// A program that fills v after the decode, such as from its environment,
// runs the step after v is whole:
//
//	var cfg Config
//	if err := source.DecodeInto(ctx, &cfg, niceyaml.WithSelfValidation(false)); err != nil {
//		return err
//	}
//
//	applyEnv(&cfg)
//
//	return source.SelfValidate(ctx, &cfg)
//
// An empty Source, such as one from NewSourceFromString(""), represents an
// optional file that does not exist. Its decode leaves v as it was, and
// each error of the step binds without a position, as in
// "$.servers[1].port: port is required". Another document does not place
// such an error. [SelfValidateValue] validates a value that did not come
// from a document, and it leaves its errors free for a document to place.
func (s *Source) SelfValidate(ctx context.Context, v any, opts ...DecodeOption) error {
	doc, err := s.Document()
	if err != nil {
		return err
	}

	return doc.SelfValidate(ctx, v, opts...)
}

// Decode validates and decodes the one document of the [Source] into a new
// T, as [Node.Decode] decodes the root Node [Source.Document] returns. It
// reads a configuration file in one step:
//
//	source, err := niceyaml.NewSourceFromFile(path)
//	if err != nil {
//		return err
//	}
//
//	config, err := source.Decode[Config](ctx, niceyaml.WithValidator(schema))
//
// For a Source that holds more than one document, Decode returns the error
// that Source.Document returns. On error, the returned T is the zero
// value.
func (s *Source) Decode[T any](ctx context.Context, opts ...DecodeOption) (T, error) {
	doc, err := s.Document()
	if err != nil {
		var zero T

		return zero, err
	}

	return doc.Decode[T](ctx, opts...)
}

// MarshalYAML returns the value that go-yaml's encoder writes for the
// [Source]. That value is the value of its one document, as
// [Node.MarshalYAML] returns it for the root Node [Source.Document]
// returns. [go.jacobcolvin.com/niceyaml/encoder.Marshal] thus writes a
// Source as the value of its document. For a Source that holds more than
// one document, or a document that does not parse, MarshalYAML returns the
// error that Source.Document returns. A nil Source encodes as null.
func (s *Source) MarshalYAML(ctx context.Context) (any, error) {
	if s == nil {
		return nil, nil //nolint:nilnil // A nil pointer encodes as null.
	}

	doc, err := s.Document()
	if err != nil {
		return nil, err
	}

	return doc.MarshalYAML(ctx)
}

// single returns the one document [Source.Documents] returns. For a syntax
// error, it returns the error that [Source.File] returns, which the parse
// bound already. For more than one document, it returns an unbound error.
// Every Source holds at least one document, so docs[0] always exists.
func (s *Source) single() (*Node, error) {
	_, err := s.File()
	if err != nil {
		return nil, err
	}

	docs := s.contentDocuments()
	if len(docs) > 1 {
		return nil, Invalid(
			fmt.Errorf("%w: %d documents", ErrMultipleDocuments, len(docs)),
			AtToken(docs[1].doc.anchorToken()),
		)
	}

	return docs[0], nil
}

// File returns the [*ast.File] the tokens of the [Source] parse into, with
// the duplicate keys [WithAllowDuplicateKeys] allows. The first call
// parses the Source, and every later call returns the same tree or the
// same error. Every [Node] of the Source shares the tree. [Node.At],
// [Node.Ranges], and every error binding resolve against it, so a caller
// must not modify it. For a tree to modify, take the File of a second
// Source, as in src.WithText(src.Text()).File(). No Node of src shares
// that tree, and the second Source parses it as File parses the tree of
// src. A caller can also edit the document with the
// [go.jacobcolvin.com/niceyaml/edit] package, or edit the text and build a
// new Source.
//
// The tokens of the tree are copies of the tokens of the Source. The Lines
// section of the package documentation describes how the copies find their
// lines.
//
// The tree leaves out some comments that sit on lines of their own, in
// places where the go-yaml parser rejects or misreads them. Such a place
// is between an anchor and the node below it. The tokens of the Source and
// of each Node still hold those comments.
//
// A node inside a flow collection can hold a comment of the text.
// Go-yaml's printer joins the entries of a flow collection with ", " on
// one line. It writes the comment of a scalar, an alias, or a nested flow
// collection right after that node, and the comment after an anchor right
// after the anchor's name. Such a comment turns the rest of the line into
// comment text, so the String of the tree does not parse. The tree of "a:
// [1 # c\n  ]\n" prints "a: [1 # c]\n", and a Source of that text fails. A
// comment can sit above a flow mapping that holds a pair and has no anchor
// or tag, or above the first key-value pair of a flow sequence. Such a
// comment prints right after the "{" or "[". So the tree of "[\n# c\na:
// 1]\n" prints "[# c\na: 1]\n", which does not parse.
// [go.jacobcolvin.com/niceyaml/encoder.Encoder.Encode] refuses such a tree
// too, and each node of it that holds the node with such a comment.
//
// Other comments inside a flow collection read back. The printer ends the
// line after the comment above a key-value pair after the first. So the
// tree of "[x,\n# c\nb: 1]\n" prints "[x, # c\nb: 1]\n". It does not write
// a comment right after a tag, so the tree of "[!t # c\n x]\n" prints "[!t
// x]\n", which parses without the comment. It does not write the comment
// lines before the closing bracket of a flow collection either. So the
// tree of "[1\n# c\n]\n" prints "[1]\n". Such lines below a tag or an
// anchor without a value print right after that tag or anchor. So the tree
// of "[&x\n# c\n]\n" prints "[&x # c]\n", which does not parse. A comment
// after the closing bracket of a flow collection that no other flow
// collection holds, as in "a: [1] # c\n", prints where it stands.
//
// Outside a flow collection, the tree gives the line comment after a tag
// without content to the null of the tag. The printer writes the comment
// of that null after the tag, so the tree of "a: !t # c\n" prints "a: !t #
// c\n". The tag of an implicit key above its ":" keeps the comment, which
// the printer leaves out. So the tree of "!t # c\n: v\n" prints "!t :
// v\n". The tag of a block explicit key keeps it too, because the printer
// writes the ":" of the key right after the tag. So the tree of "? !t #
// c\n: v\n" prints "? !t : v\n". A tag with content on a later line keeps
// the comment as well. The tree of "a: !t # c\n  b: 1\n" prints "a:
// !t\n  b: 1\n".
//
// The node of a block explicit key can hold a line comment, as the key A
// holds "# c" in "? A # c\n: v\n". Go-yaml's printer writes that comment
// before the ":" of the pair. It writes a value such as a scalar, the
// header of a block scalar, or a flow collection on the same line. It also
// writes the tag or the anchor of a block collection on that line. The
// comment then turns the ":" and the rest of that line into comment text.
// The String of the tree of "? A # c\n: v\n" is "? A # c: v\n", and a
// decode of that text gives a null value for A. A tag or an anchor of a
// block collection is lost from the text, so a decode of an alias of that
// anchor fails. [Node.YAMLComments] still reports the comment.
//
// The printer writes some flow collection values on the line below such a
// key instead. Such a value has no tag or anchor, and it starts below the
// ":" or belongs to a mapping that is an item of a block sequence. The
// tree of "- ? A # c\n  : [1]\n" prints "- ? A # c:\n    [1]\n". YAML 1.2
// refuses that text, because the comment ends the key and the line below
// does not hold a ":". A Source refuses it too.
//
// Go-yaml's printer writes the ":" of an explicit key of a block mapping
// on the last line of the key. It writes a scalar or a flow collection
// value after the ":" on that line, as in "? K: V". YAML 1.2 reads such a
// line as a key that holds the mapping {K: V}, with a null value. The tree
// of "? [1]\n: v\n" prints "? [1]: v\n", and the tree of "- ?
// A\n  :\n    [1]\n" prints "- ? A: [1]\n". Neither reads back as the same
// value. The ":" and the value of a literal or folded block key print as
// lines of the block. The tree of "? |\n  a\n: v\n" prints "? |\n  a:
// v\n", which decodes as the key "a: v\n" with a null value.
//
// The node of an explicit key can be a block mapping, or a block sequence
// that holds one. The printer writes the ":" of the key after the last
// node of that mapping, on the same line. It moves the first line of the
// key two columns right, so "? A" prints as "?   A", but it leaves the
// later lines of the key at their own columns.
//
// Some last nodes take the ":" as text, so the printed tree reads back as
// a different value without an error. A line comment takes the ":" as
// comment text, and an anchor without a value takes it into the anchor
// name. A pair with a plain key and an empty null value gives the ":" to
// that key. The tree of "? A:\n: v\n" prints "?   A:: v\n", which reads as
// the key {"A:": v} with a null value.
//
// A scalar or flow collection item of a block sequence that starts at or
// right of the column of the moved key takes the ":" as a pair key. The
// tree of "? A:\n    - 1\n: v\n" prints "?   A:\n    - 1: v\n", which
// reads as the key {A: [{1: v}]} with a null value. A Source refuses the
// printed tree when the item starts left of that column.
//
// A block scalar takes the ":" as a line of its block when its lines start
// right of the column of the moved key. When its lines start at that
// column, they leave the block. The tree of "? A: |\n    x\n: v\n" prints
// "?   A: |\n    x: v\n", which reads as the key {A: "", x: v} with a null
// value. A Source refuses the printed tree when the lines start left of
// that column.
//
// After a line comment, the printer writes some flow collection values on
// the line below the ":", as it does for a scalar key that holds a line
// comment. A Source refuses that text too. The tree of "? A: 1 #
// c\n:\n  [1]\n" prints "?   A: 1 # c:\n  [1]\n".
//
// After many other last nodes the line does not parse, so a Source refuses
// the printed tree. The tree of "? A: 1\n: v\n" prints "?   A: 1: v\n". A
// quoted key of a pair with an empty null value cannot take the ":", so
// the tree of "? \"a\":\n: v\n" prints "?   \"a\":: v\n". The tree of "? -
// a:\n     [1]\n" prints "?   - a:\n     [1]:\n".
//
// To write the tree as YAML that reads back as the same value, encode it
// with [go.jacobcolvin.com/niceyaml/encoder.Encoder.Encode]. Encode takes
// a document of the tree, or a node of the tree that holds the anchor of
// each of its aliases.
//
// An implicit key in a block mapping can have a line comment after its ":"
// and its value on a later line. The tree gives that comment to a node of
// the value when go-yaml's printer writes the value on the line of the
// key. The printer does so for a scalar, the header of a block scalar, an
// alias, and a flow collection under an anchor or a tag. It does so for
// the anchor or the tag of a block collection too. The tree of "a: #
// c\n  b\n" prints "a: b # c\n", and the tree of "a: # c\n  &x\n  b: 1\n"
// prints "a: &x # c\n  b: 1\n". The printer does not write the comment of
// a tag, so the tree of "a: # c\n  !t\n  b: 1\n" prints "a: !t\n  b: 1\n".
// In every other case the key holds the comment, and the printer writes it
// after the ":".
//
// The printer writes some values of a key in a block mapping after the
// ":". These are a scalar, a flow collection, a block scalar, any of them
// under anchors and tags, and an alias. The first comment of such a value
// follows it on its line. That comment is the comment after the ":" of an
// implicit key, or else the first comment line between the ":" and the
// value. The other comment lines between the ":" and the value, and the
// line comment of a scalar or an alias, print below the value at the
// column of the key. Below a block scalar, they follow its content. The
// tree of "- b:\n    # t\n    # u\n    1\n" prints "- b: 1 # t\n  # u\n".
// The tree of "- a: # c\n    &x b # d\n" prints "- a: &x b # c\n  # d\n".
// The tree of "- a:\n    # t\n    # u\n    |\n      l\n" prints "- a: | #
// t\n      l\n  # u\n".
//
// The first comment line between an explicit key and its ":" follows a
// scalar, a flow collection, or a block scalar without an anchor or a tag.
// The other comment lines there print below the value at the column of the
// key. The tree of "- ? A\n  # d\n  # d2\n  : b\n" prints "- ? A: b #
// d\n  # d2\n". The comment after the opening bracket of a flow collection
// is its first comment, and the comment after its closing bracket prints
// below it. The tree of "- a: [ # c\n    b] # e\n" prints "- a: [b] #
// c\n  # e\n".
//
// The printed tree drops the comment lines between an explicit key and its
// ":" when the value is an alias or has an anchor or a tag. The tree of "?
// A\n# d\n: &x b\n" prints "? A: &x b\n". The printed tree also drops the
// comment lines above an anchor, a tag, or an alias below the ":". After a
// comment on the line of the ":", it drops the comment lines above the
// header of a block scalar too. The tree of "a: # c\n  # d\n  &x b\n"
// prints "a: &x b # c\n".
//
// The printed tree drops the comment after the ":" of a block explicit key
// when the printer writes the value on the line of that ":". The tree of
// "? B\n: # c\n  [1]\n" prints "? B: [1]\n", and the tree of "? B\n: #
// c\n  1\n" prints "? B: 1\n". The comment stays when a flow collection
// value starts right of the first node on the last printed line of the
// key. The printer then writes the value on a line of its own, so the tree
// of "? B\n: # c\n    [1]\n" prints "? B: # c\n    [1]\n". The printer
// moves a block sequence key right, past some values that start right of
// the key in the source. Those values print on the line of the ":" without
// the comment. The tree of "? - A\n: # c\n      [1]\n" prints "?   - A:
// [1]\n".
//
// The printer writes the comments of a block scalar with the keep
// indicator "+" after its header, and each comment after the first at
// column 0, above the content. A comment line below its content ends the
// blank lines that the scalar keeps. So the tree keeps those comments in
// the group of the scalar. In a block sequence, the printer cuts the
// indent of the item off each of those lines, and the rest of the comment
// prints as content. The tree of "b:\n  # t\n  # u\n  |+\n    l\n\nc: 2\n"
// prints "b: |+ # t\n# u\n    l\n\nc: 2\n", which does not parse.
//
// Go-yaml's printer drops the empty lines at the end of a block scalar. A
// block scalar with the keep indicator "+" reads those lines as line
// breaks of its value. So in the tree, each of those lines holds the
// indentation of the scalar, and the printer writes it. The tree of "b:
// |+\n  lit\n\n" prints "b: |+\n  lit\n  \n". Before a key or a comment
// line, the printer writes a blank line that stands for the last of those
// lines. That line stays bare. The tree of "b: |+\n  lit\n\n\nc: 2\n"
// prints "b: |+\n  lit\n  \n\nc: 2\n". A block scalar at column 0, such as
// the root of "|+\nlit\n\n", does not have any indentation, so its printed
// tree loses those lines.
//
// Such a scalar can end at a line of content that holds only spaces, with
// a key or a comment line right after it. Go-yaml's printer writes a blank
// line after the content of a scalar like that in the tree that the parser
// builds. The blank line reads as one more line break of the value. So in
// the tree, the key or the comment after that scalar links back to its
// content through a stub token with empty text. The printer then does not
// write the blank line, and the Next chain skips the stub. The tree of "b:
// |+\n  lit\n   \nc: 2\n" prints as the input.
//
// The text of a subtree, such as the node that [Node.AST] returns, lacks
// that bare line when the document has a key or a comment line after the
// subtree. The tree of "a:\n  b: |+\n    lit\n\n\nc: 1\n" prints the node
// at "$.a" as "  b: |+\n    lit\n    ", which holds one of the two empty
// lines.
//
// A block scalar that is an item of a block sequence or the body of a
// document holds the comment lines above its header. These are the comment
// lines below the line before them that holds a token, such as the line of
// the "-" of its item or of the "---" that starts its document. A tag or
// an anchor before the header on its line holds those comment lines
// instead, and the printer does not write them. Go-yaml's printer writes
// the comment lines of a block scalar on its header line. So each comment
// line after the first prints between the header and the content, where it
// reads as text of the block. The tree of "-\n  # c\n  # d\n  |\n    b\n"
// prints "- | # c\n  # d\n    b\n", which reads as ["# d\n  b\n"]. The
// tree of "# c\n# d\n|\n  b\n" prints "| # c\n# d\n  b\n", which reads as
// "# d\n  b\n". [Node.YAMLComments] still reports both comment lines.
//
// A file with a document that did not parse does not have a tree. For such
// a file, File returns nil and an error that covers every document that
// did not parse, as the Documents section of the package documentation
// describes. The error is a [*SourceError]. It is the error of the one
// document that did not parse, or else a binding to the Source that heads
// the error of each such document in file order. Each of those errors is
// bound to its own document, and [Bindings] yields them. Every syntax
// error matches [ErrSyntax], and its message draws each control character
// as [go.jacobcolvin.com/niceyaml/escape.Control] draws it. The error of a
// document past the depth limit or the document byte limit, or of a text
// past the byte limit, matches [ErrLimit] and not ErrSyntax. The error of
// a text that is not UTF-8 matches [ErrEncoding] and not ErrSyntax. The
// error of a document that holds a character that YAML does not allow,
// such as U+0001, matches ErrSyntax and binds at the character. A panic in
// the parser comes back as a SourceError too, bound at the first token
// with a position among those the parser was reading. It holds a
// [PanicError] and does not match ErrSyntax.
func (s *Source) File() (*ast.File, error) {
	p := s.parsed.get(s.parse)
	if p.err != nil {
		return nil, p.err
	}

	return p.result.File, nil
}

// parsedFile holds the result of the parse of the tokens of a [Source].
type parsedFile struct {
	// The file, the copies of the tokens the parser read, and the runs
	// that did not parse.
	result *docparse.Result
	// The error of each run that did not parse, in file order, each bound
	// to its document.
	errs []error
	// The binding of the join of errs, which heads the binding of each
	// run, or nil when every run parsed.
	err error
	// The root of each document of the file, in file order.
	docs []*Node
	// The documents among docs that [Source.Documents] returns, as
	// [pickContentDocuments] picks them.
	content []*Node
}

// parse parses the tokens of the Source and builds its documents. It
// builds them in the same step because [newDocuments] binds each syntax
// error to its document by writing to the error. That write must happen
// before any caller holds the error.
func (s *Source) parse() *parsedFile {
	tks := s.Tokens()
	r := s.parseTokens(tks)

	errs := make([]error, len(r.Failures))
	for i, f := range r.Failures {
		errs[i] = s.parseError(f)
	}

	docs := newDocuments(s, r.Documents(tks, s.lines.Len()), errs)

	// The documents bound each error, so the join binds after them. The
	// binder does not route, because routing reads the documents that this
	// parse builds.
	return &parsedFile{
		result:  r,
		errs:    errs,
		err:     bindTree(multierr.Join(errs), binder{src: s}),
		docs:    docs,
		content: pickContentDocuments(docs),
	}
}

// parseTokens returns the parse of tks, the tokens of the Source. A text
// past the byte limit fails whole with the error of [limitError], and a
// text that is not UTF-8 fails whole with the error of
// [Source.encodingError]. The parser does not read either text. The file
// then holds one document, which carries that error and every token of
// tks. The limit goes first, so the encoding check reads a bounded text.
// The parse applies the document byte limit and the depth limit to each
// run of documents, as [docparse.ParseLimits] describes. It also fails
// each run that holds a character that YAML does not allow, as
// [docparse.Unprintable] finds it, such as U+0001 in "k: x\x01y". The
// parser does not read such a run.
func (s *Source) parseTokens(tks token.Tokens) *docparse.Result {
	if limit := s.bytes(); len(s.input) > limit {
		return docparse.Fail(tks, limitError(limit))
	}

	err := s.encodingError()
	if err != nil {
		return docparse.Fail(tks, err)
	}

	limits := docparse.Limits{Bytes: s.docBytes(), Depth: s.depth(), Printable: !s.anyCharacter}

	return docparse.ParseLimits(tks, limits, s.parserOptions()...)
}

// encodingError returns the error of a text that the Source read and that
// is not UTF-8, or nil. A UTF-8 byte order mark can start the text. A text
// whose byte order mark or leading zero bytes show UTF-16 or UTF-32 fails
// with no location. Any other text fails at its first byte that UTF-8 does
// not allow. The message calls a Source with a file path a file, and any
// other Source a text. The error matches [ErrEncoding] and declares the
// document at fault.
func (s *Source) encodingError() error {
	text := s.input

	noun, fix := "file", errSaveUTF8
	if s.filePath == "" {
		noun, fix = "text", errEncodeUTF8
	}

	if enc := wideEncoding(text); enc != "" {
		return Invalid(encodingProblem(noun+" is "+enc+", not UTF-8"), WithDetails(fix))
	}

	off := invalidByte(text)
	if off < 0 {
		return nil
	}

	at, _ := s.PositionAt(off)

	return Invalid(encodingProblem(fmt.Sprintf("byte 0x%02x is not UTF-8", text[off])),
		AtRange(position.NewRange(at, position.New(at.Line, at.Col+1))),
		WithDetails(fix))
}

// encodingProblem returns the problem msg, which matches [ErrEncoding].
func encodingProblem(msg string) error {
	return &markedError{err: errors.New(msg), marks: []error{ErrEncoding}}
}

// wideEncoding returns "UTF-16" or "UTF-32" when the byte order mark or
// the leading zero bytes of text show that encoding, as the YAML
// specification detects it, or "" otherwise.
func wideEncoding(text string) string {
	switch {
	case strings.HasPrefix(text, "\x00\x00\xfe\xff"), strings.HasPrefix(text, "\xff\xfe\x00\x00"):
		return "UTF-32"
	case strings.HasPrefix(text, "\xfe\xff"), strings.HasPrefix(text, "\xff\xfe"):
		return "UTF-16"
	}

	if len(text) >= 4 {
		switch {
		case text[0] == 0 && text[1] == 0 && text[2] == 0 && text[3] != 0,
			text[0] != 0 && text[1] == 0 && text[2] == 0 && text[3] == 0:
			return "UTF-32"
		}
	}

	if len(text) >= 2 && (text[0] == 0) != (text[1] == 0) {
		return "UTF-16"
	}

	return ""
}

// invalidByte returns the offset of the first byte of text that UTF-8 does
// not allow, or -1 when text is valid.
func invalidByte(text string) int {
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		if r == utf8.RuneError && size <= 1 {
			return i
		}

		i += size
	}

	return -1
}

// parseError returns the error of f, a run the parser rejected, bound to
// the Source. A parser panic is not a fault of the text, so its
// [*PanicError] matches neither [ErrSyntax] nor [errInvalid].
func (s *Source) parseError(f docparse.Failure) error {
	var err error

	// The go-yaml scanner spells the tab it rejects as a raw tab, which
	// the renderers lay out as four spaces. So the message draws each
	// control character as escape.Control draws it.
	yamlErr, ok := errors.AsType[yaml.Error](f.Err)

	depthErr, deep := errors.AsType[*docparse.DepthError](f.Err)

	sizeErr, large := errors.AsType[*docparse.SizeError](f.Err)

	charErr, unprintable := errors.AsType[*docparse.CharacterError](f.Err)

	switch {
	case large:
		err = Invalid(&LimitError{Kind: LimitDocumentBytes, Max: sizeErr.Limit}, AtToken(sizeErr.Token))

	case deep:
		err = Invalid(&LimitError{Kind: LimitDepth, Max: depthErr.Limit}, AtToken(depthErr.Token))

	case unprintable:
		err = Invalid(markSyntax(errors.New(charErr.Error())), AtRange(s.characterRange(charErr)))

	case errors.Is(f.Err, ErrLimit), errors.Is(f.Err, ErrEncoding):
		err = f.Err

	case f.Panic != nil:
		var at *token.Token

		if i := slices.IndexFunc(f.Run, func(tk *token.Token) bool { return tk.Position != nil }); i >= 0 {
			at = f.Run[i]
		}

		err = Unchecked(panicked("parser", &PanicError{Value: f.Panic, Stack: f.Stack}), AtToken(at))

	case ok:
		msg := escape.Control(yamlErr.GetMessage())

		// The token sits where its text starts. A bad escape and some
		// other faults lie right after the end of its Origin. So the error
		// names the rune of such a fault in place of the token.
		at := AtToken(yamlErr.GetToken())
		if place := yamlscan.FaultPlace(yamlErr.GetToken()); place != nil {
			at = AtPosition(position.New(place.Line-1, place.Column-1))
		}

		err = Invalid(markSyntax(yamlMessage(yamlErr, msg)), at)

	default:
		err = markSyntax(f.Err)
	}

	// The documents come from the file this parse returns, so the error
	// binds to the source alone rather than routing to one of them.
	// [bindSyntaxErrors] gives it its document after the documents exist.
	return bindTree(err, binder{src: s})
}

// characterRange returns the range of the one character of e. The Position
// of the token of e names the first rune of its Origin after the leading
// spaces, tabs, and line breaks. A column counts runes, so the range comes
// from the byte offset of the character in the text.
func (s *Source) characterRange(e *docparse.CharacterError) position.Range {
	start, _ := s.Offset(position.NewFromToken(e.Token))
	lead := len(e.Token.Origin) - len(strings.TrimLeft(e.Token.Origin, " \t\r\n"))

	at, _ := s.PositionAt(start - lead + e.Index)

	return position.NewRange(at, position.New(at.Line, at.Col+1))
}

// markSyntax returns err as an error of the parse, which matches
// [ErrSyntax] and [errInvalid]. It reads as err and unwraps to it.
func markSyntax(err error) *markedError {
	return &markedError{err: err, marks: []error{ErrSyntax, errInvalid}}
}

// Bind binds err to the [Source] and to the document that each location in
// err falls in. A caller that holds the source thus binds without picking
// a document. In every other way Bind is [Node.Bind], which describes the
// result.
//
// A [position.Position] or a [position.Range], as a check that runs on
// [Source.Lines] produces, binds to the document whose [Node.Span] holds
// its line, even in a file with a YAML syntax error. That document might
// be an empty one that [Source.Documents] leaves out:
//
//	return source.Bind(niceyaml.NewError("line exceeds 120 columns", niceyaml.AtRange(rng)))
//
// A path, whether it starts at `$` or `@`, resolves from the root of the
// one document [Source.Document] returns, as [Node.Bind] of that root
// resolves it. In a source that does not hold a single document, a path
// does not resolve. The bound error keeps its message and the name of the
// source. [SourceError.Unresolved] returns an error that wraps
// [ErrPathNeedsDocument] and the reason Source.Document gives. Bind such
// an error through Node.Bind with the document the caller checked it
// against.
//
// [SourceError.Document] returns the document each location fell in,
// whether or not the location resolves there. It reports false for an
// error that did not fall in any document, as [SourceError.Node]
// describes.
func (s *Source) Bind(err error) error {
	return bindTree(err, binder{src: s, route: true})
}

// Lines returns the [line.Lines] of the [Source], which hold its tokens in
// one line per line of text. Line i holds line i+1 of the text, so
// [position.NewFromToken] converts any token of the Source to a position
// in the lines.
//
// The lines never change, so every call returns the same value. The
// [go.jacobcolvin.com/niceyaml/finder.Finder] and
// [go.jacobcolvin.com/niceyaml/diff.Differ] read that value as it is. To
// render the Source, take a [line.View] from [Source.View].
//
// A nil Source does not hold any lines, so Lines returns the zero
// [line.Lines] for it, as it does for a Source of empty text.
func (s *Source) Lines() line.Lines {
	if s == nil {
		return line.Lines{}
	}

	return s.lines
}

// View returns a new [*line.View] over [Source.Lines] without decoration.
// Each call returns a view of its own, so overlays and annotations added
// to one never reach the Source or another view. Render the view to see
// them. The view of a nil Source does not hold any lines.
func (s *Source) View() *line.View {
	return line.NewView(s.Lines())
}

// newDocuments creates the root [*Node] of each of docs, in file order. A
// document that did not parse gets a Node too, which carries the error of
// its run from errs.
func newDocuments(src *Source, docs []docparse.Document, errs []error) []*Node {
	nodes := make([]*Node, len(docs))

	for i, parsed := range docs {
		doc := &document{
			root:       parsed.Root,
			tokens:     parsed.Tokens,
			positioned: parsed.Positioned,
			index:      i,
			preamble:   parsed.Preamble,
		}

		if parsed.Failure >= 0 {
			doc.err = errs[parsed.Failure]
		}

		doc.node = &Node{source: src, doc: doc, content: doc.tokens, base: paths.Doc(), span: parsed.Span}
		doc.tree = sync.OnceValue(doc.newDecodeTree)
		doc.pathIndex = sync.OnceValue(func() *pathindex.Index { return pathindex.New(doc.root.Body) })
		doc.resolver = sync.OnceValue(doc.newResolver)
		doc.state = aliasing.NewState(!src.skipAliasLimit, src.budget(), func() (ast.Node, *paths.Resolver) {
			return doc.root.Body, doc.pathResolver()
		}, src.referenceWeights)
		nodes[i] = doc.node
	}

	bindSyntaxErrors(nodes)

	return nodes
}

// bindSyntaxErrors binds each syntax error to the document of its run
// whose span holds its line. When the line lies past the documents of the
// run, the error binds to the last document of the run that starts before
// it. The "---" of a quoted scalar that does not close lies there, on the
// header line of the next document. An error that lacks a location binds
// to the first document of the run. The parser bound each such error to
// the source alone.
func bindSyntaxErrors(docs []*Node) {
	for i, doc := range docs {
		if doc.doc.err == nil {
			continue
		}

		for bound := range allBindings(doc.doc.err) {
			// An earlier document of the run bound the error already.
			if bound.node != nil {
				continue
			}

			bound.node = doc

			if !resolved(bound) {
				continue
			}

			// The parse hands every document of a run the one binding of
			// its error. So the documents that follow with that error are
			// the rest of the run.
			for _, other := range docs[i:] {
				if !errors.Is(other.doc.err, doc.doc.err) {
					break
				}

				if other.span.Start <= bound.loc.pos.Line {
					bound.node = other
				}

				if other.span.Contains(bound.loc.pos.Line) {
					break
				}
			}
		}
	}
}
