// Package hook holds the calls that the niceyaml package hands to its
// manifest, schema, edit, and encoder packages without adding them to its
// API. It also holds the calls that the encoder package hands to the edit
// package.
//
// The niceyaml and encoder packages set each of their variables when they
// load, so a package that imports them finds every variable set. The
// encoder package calls Guard and imports the niceyaml package for it, so
// Guard is set before the encoder package loads. A parameter or a result
// that names a type of either, such as a *niceyaml.Source, has the type
// any here, because this package cannot import them.
package hook

import (
	"context"
	"reflect"

	"github.com/goccy/go-yaml/ast"

	"go.jacobcolvin.com/niceyaml/internal/marshaler"
	"go.jacobcolvin.com/niceyaml/internal/unmarshaler"
	"go.jacobcolvin.com/niceyaml/paths"
	"go.jacobcolvin.com/niceyaml/position"
)

var (
	// Tally returns the heading that niceyaml writes over members, which
	// counts their errors and their warnings, as in "2 errors, 1 warning".
	// It returns the member itself when members holds one error, and nil
	// when members is empty.
	Tally func(members []error) error

	// Isolate returns a copy of ctx whose collector is w, a
	// *niceyaml.Warnings, alone. The collectors of ctx do not get the
	// warnings of a call that runs with the copy. The caller can thus
	// filter those warnings and deliver them later with
	// niceyaml.WarnValue. The copy counts as the context of a call of
	// niceyaml, as the context of a hook does. A collector that code
	// derives from it with niceyaml.Warnings.Context thus hands its
	// warnings to w as well.
	Isolate func(ctx context.Context, w any) context.Context
	// Guard runs fn, a hook of a call, and returns what fn returns. A
	// panic in fn comes back as an error that holds a *niceyaml.PanicError
	// with the value and the stack of the panic. Its message names the
	// hook with in, as in "validator panicked: boom". The document is not
	// at fault for that error, as niceyaml.IsInvalid reads it.
	Guard func(in string, fn func() error) error

	// Rewrap returns err with wrap applied to the error that it binds,
	// when err is a *niceyaml.SourceError, and wrap(err) otherwise. The
	// result keeps the location, the source, and the children of the
	// binding. So a wrapper whose message is the message of the error it
	// wraps adds a type to the chain and does not change anything that a
	// renderer shows.
	Rewrap func(err error, wrap func(error) error) error

	// ReferenceName returns the name of the reference document that
	// defines the anchor of name for the document of n, a *niceyaml.Node.
	// An alias of name in that document reads this anchor when no anchor
	// of name comes before the alias. The name is the one that
	// niceyaml.Source.Name returns for the reference Source. ReferenceName
	// reports false when no reference document defines name.
	ReferenceName func(n any, name string) (string, bool)

	// ReferenceValue returns the node that an alias of name reads in the
	// anchor of name that src, a *niceyaml.Source, defines for a Source
	// that reads src as a reference document. It reports false when src
	// does not define one. Those anchors are the anchors of the documents
	// of src and of its own reference documents, which a decode with src
	// as a reference reads. The node is the tag right above the anchor
	// where a tag comes before the anchor, as in `!!str &k 5`, and the
	// value of the anchor otherwise.
	ReferenceValue func(src any, name string) (ast.Node, bool)

	// ReferenceError returns the error that every decode of n, a
	// *niceyaml.Node, returns for the reference documents of its Source,
	// bound in the reference document that it concerns, or nil. A
	// reference document that does not parse gives the error of its parse.
	ReferenceError func(n any) error

	// AliasContent returns the node that alias reads in its anchor. The
	// alias belongs to the document of n, a *niceyaml.Node, or to one of
	// the reference documents of its Source. An alias that reads a
	// reference document reads the anchor there, as a decode does. Where a
	// tag comes before the anchor, as in "!!str &k 5", the node is the tag
	// right above the anchor. Otherwise it is the value of the anchor. The
	// node can hold an alias inside the value of its own anchor, as in "&k
	// !!str *k", which a decode reads as null. A caller that follows such
	// an alias again comes back to the same node. AliasContent returns the
	// error of paths.Resolver.Anchor for an alias that does not find an
	// anchor.
	AliasContent func(n any, alias *ast.AliasNode) (ast.Node, error)

	// Content returns the mapping, sequence, or scalar under node, a node
	// of the document of n, a *niceyaml.Node. It follows each alias to the
	// content of its anchor, as AliasContent reads it. A decode does not
	// read a collection under a tag that converts it, as "!!str *k" does,
	// so Content returns the tag there. It returns nil for an alias that
	// does not resolve.
	Content func(n any, node ast.Node) ast.Node

	// Scope returns n, a *niceyaml.Node, scoped at node, a node of its
	// document, under path, as niceyaml.Node.At scopes the node that a
	// path selects. A decode of the result reads node. So it reads a node
	// that no path selects, such as the value of an entry that a later
	// entry of its key hides.
	Scope func(n any, path paths.Path, node ast.Node) any

	// AtData returns a niceyaml.ErrorOption that locates an error at the
	// value that names lead to in decoded data, as niceyaml.AtData does.
	// When key is set, it locates the error at the key of the entry of
	// that value, as niceyaml.AtDataKey does. Before a binding translates
	// the names, the error shows them as their path, with a `~` at its end
	// for a key. The path holds one selector for each name, such as `[n]`
	// for an index.
	AtData func(shown paths.Path, names []string, key bool) any

	// Replacing is a niceyaml.ErrorOption that makes the location of an
	// error replace each location below it on its cause chain, down to the
	// first heading, also across each Rebase on the way. Each problem of
	// that heading without a location of its own takes the location of the
	// error. A binding below whose location resolved keeps its location. A
	// located error otherwise gives way to a located error or a Rebase
	// below it, as niceyaml.Locate describes.
	Replacing any

	// AnyCharacter is a niceyaml.SourceOption that makes the parse of the
	// Source read a character that YAML does not allow, such as U+0001, in
	// place of a syntax error. A reader of the YAML of a marshaler sets
	// it, because the encoder takes such YAML and repairs it.
	AnyCharacter any

	// AnyTagHandle is a niceyaml.SourceOption that makes the parse of the
	// Source read a tag with a named handle, such as "!e!" in "!e!int",
	// that no %TAG directive of its document declares. A reader of the
	// text that niceyaml writes from a value sets it, because the document
	// that gets the value can declare the handle.
	AnyTagHandle any

	// Unmarshalers returns the unmarshalers that rules, a
	// []niceyaml.TypeRule, give a decode when it applies them, in order,
	// to the zero unmarshaler.Options, as niceyaml.WithTypeRules applies
	// them.
	Unmarshalers func(rules any) unmarshaler.Options

	// Marshal returns v as encoder.Marshal returns it under opts, a
	// []encoder.Option, with the node that go-yaml's encoder made for v
	// and that the encoder printed. Each scalar of the node holds the
	// value that go-yaml's encoder gave it, which a parse of the text
	// might read otherwise. Marshal lets a panic in the encode reach the
	// caller, and encoder.Marshal returns such a panic as an error.
	// Marshal does not decode the text, as encoder.Marshal does, because
	// the edit package reads the text with its own checks. It still
	// refuses a text whose aliases expand it past the alias limit.
	Marshal func(ctx context.Context, v, opts any) ([]byte, ast.Node, error)

	// EncodeNode returns the node that go-yaml's encoder makes for v under
	// opts, a []encoder.Option, with the marshalers of the options. It
	// returns the error of go-yaml's encoder as it is. So for a value
	// whose marshaler returns YAML without a node, such as a comment
	// alone, it returns an error that matches yamlencode.ErrNoNode.
	EncodeNode func(ctx context.Context, v, opts any) (ast.Node, error)

	// Marshalers returns the marshalers that opts, a []encoder.Option,
	// give an encode.
	Marshalers func(opts any) marshaler.Options

	// NodeMarshaler returns the function that writes the YAML of an AST
	// node of type t, when t is a type of node that the encoder gives a
	// marshaler of its own. It reports false for any other type. That
	// marshaler applies ahead of the MarshalYAML method of the node, and a
	// function of the options of an encode for the type replaces it. The
	// encoder writes a nil node of such a type inside an interface as
	// null, without a call of the marshaler. The YAML holds a space after
	// each alias that is a key, as in "*a : c", where the method of the
	// node prints "*a: c". It holds null for the empty node of an implicit
	// key of a block mapping, as in "&a null: c", where the method prints
	// "&a: c". It also keeps the line breaks at the end of each literal or
	// folded block, which the method of the node drops. It holds a
	// single-quoted string with a line break in double quotes, because YAML
	// folds the line breaks that the method writes in single quotes. In a
	// flow collection, it holds a plain string with a line break in double
	// quotes too, because the method writes a literal block there. Of the
	// comments of the node, it holds only those on lines of their own in a
	// block collection, and those above the second or a later entry of a
	// flow mapping. The method writes the other comments too, also where
	// they hide the rest of a flow collection, as in "[a # c, b]". For a
	// node that contains itself, the function returns an error that matches
	// yamlencode.ErrSelfReference, where the method overflows the stack.
	NodeMarshaler func(t reflect.Type) (func(node ast.Node) ([]byte, error), bool)

	// OwnDecode decodes the first document of text into an any with
	// go-yaml's decoder alone, as yaml.Unmarshal decodes it. The decoder
	// reads the reference documents of the Source of n, a *niceyaml.Node.
	// It takes a key that a mapping repeats only when that Source allows
	// duplicate keys. A panic of the decoder comes back as a
	// *niceyaml.PanicError.
	OwnDecode func(ctx context.Context, n any, text string) (any, error)

	// DecodeChanges reports whether go-yaml's decoder alone can read the
	// document of n, a *niceyaml.Node, otherwise than a decode of n. That
	// decoder binds each alias by its name, so it can read a document that
	// gives two anchors one name otherwise. Go-yaml's comment-free parse
	// of the text, which yaml.Unmarshal reads, can still read any other
	// document apart.
	DecodeChanges func(n any) bool

	// SitePath returns the path of the node of the document of n, a
	// *niceyaml.Node, that holds the token at pos, as
	// pathindex.Index.SitePath spells it with key. It also reports whether
	// pos lies in the key of the entry that the path names. The position
	// is in the coordinates of niceyaml.Source.Lines, as for
	// niceyaml.Node.PathAt. The last result reports false where no token
	// lies at pos.
	SitePath func(n any, pos position.Position, key bool) (path paths.Path, inKey, ok bool)

	// LineBreaks returns what read returns for the text of src, a
	// *niceyaml.Source. It calls read on its first call for src alone. So
	// the edit package reads the line breaks of a Source once for all of
	// its documents.
	LineBreaks func(src any, read func(text string) any) any
)
