// Package hook holds the calls and the options that the niceyaml package
// hands to its manifest, schema, edit, encoder, and matcher packages
// without adding them to its API. It also holds the calls that the encoder
// package hands to the edit package.
//
// The niceyaml and encoder packages each set their variables when they
// load. So a package that imports one of them finds the variables of that
// package set. This package cannot import either of them. So a variable, a
// parameter, or a result of a type of theirs, such as a *niceyaml.Source,
// has the type any here.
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
	// It skips each nil member. It returns the member itself when one
	// member remains, and nil when none remains.
	Tally func(members []error) error

	// Isolate returns a copy of ctx whose only collector is w, a
	// *niceyaml.Warnings. The collectors of ctx do not get the warnings of
	// a call that runs with the copy. The caller can thus filter those
	// warnings and deliver them later with niceyaml.WarnValue. The copy
	// counts as the context of a call of niceyaml, as the context of a
	// validator does. A collector that code derives from the copy with
	// niceyaml.Warnings.Context thus hands its warnings to w as well.
	Isolate func(ctx context.Context, w any) context.Context

	// Guard runs fn, which calls code of the program, and returns what fn
	// returns. A panic in fn comes back as an error that holds a
	// *niceyaml.PanicError with the value and the stack of the panic. The
	// message of the error starts with in, the name of the code that
	// panicked, as in "encoder panicked: boom". The document is not at
	// fault for that error, so niceyaml.IsInvalid does not report it.
	Guard func(in string, fn func() error) error

	// Rewrap returns a copy of err with wrap applied to the error that err
	// binds, when err is a *niceyaml.SourceError. For any other err, it
	// returns wrap(err). The copy keeps the location, the source, and the
	// children of the binding. So a wrapper whose message is the message
	// of the error it wraps adds a type to the chain and does not change
	// anything that a renderer shows.
	Rewrap func(err error, wrap func(error) error) error

	// ReferenceName returns the name of the reference Source that gives
	// the document of n, a *niceyaml.Node, the anchor of name. An alias of
	// name in that document reads this anchor when no anchor of name comes
	// before the alias. The name is the one that niceyaml.Source.Name
	// returns. When the reference Source takes the anchor from a reference
	// document of its own, the name is still that of the reference Source.
	// ReferenceName reports false when no reference document defines name.
	ReferenceName func(n any, name string) (string, bool)

	// ReferenceValue returns the node that an alias of name reads when its
	// Source reads src, a *niceyaml.Source, as a reference document. The
	// anchor of name comes from the documents of src or from the reference
	// documents of src. ReferenceValue reports false when none of them
	// defines name. The node is the tag right above the anchor where a tag
	// comes before the anchor, as in "!!str &k 5", and the value of the
	// anchor otherwise.
	ReferenceValue func(src any, name string) (ast.Node, bool)

	// ReferenceError returns the error that every decode of n, a
	// *niceyaml.Node, returns for the reference documents of its Source.
	// It returns nil when the reference documents have no error. The error
	// is bound in the reference document that it concerns. For a reference
	// document that does not parse, it is the error of the parse.
	ReferenceError func(n any) error

	// AliasContent returns the node that alias reads in its anchor. The
	// alias belongs to the document of n, a *niceyaml.Node, or to one of
	// the reference documents of its Source. An alias that reads a
	// reference document reads the anchor there, as a decode does. Where a
	// tag comes before the anchor, as in "!!str &k 5", the node is the tag
	// right above the anchor. Otherwise it is the value of the anchor.
	//
	// The node can hold an alias inside the value of its own anchor, as in
	// "&k !!str *k", which a decode reads as null. A caller that follows
	// such an alias again comes back to the same node. For an alias that
	// does not find an anchor, AliasContent returns the error of
	// [paths.Resolver.Anchor].
	AliasContent func(n any, alias *ast.AliasNode) (ast.Node, error)

	// Content returns the mapping, sequence, or scalar under node, a node
	// of the document of n, a *niceyaml.Node. It follows each alias to the
	// content of its anchor, as AliasContent reads it. It returns an alias
	// inside the content of its own anchor as it is, because a decode
	// reads such an alias as null. For a tag that converts the collection
	// under it, as in "!!str *k" where k anchors a sequence, it returns
	// the tag, because a decode does not read the collection there. It
	// returns nil for an alias that does not resolve.
	Content func(n any, node ast.Node) ast.Node

	// Scope returns n, a *niceyaml.Node, scoped at node, a node of its
	// document, under path, as niceyaml.Node.At scopes the node that a
	// path selects. A decode of the result reads node even when path does
	// not select it, as for the value of an entry that a later entry of
	// its key hides.
	Scope func(n any, path paths.Path, node ast.Node) any

	// AtData returns a niceyaml.ErrorOption that locates an error at the
	// value that names lead to in decoded data, as niceyaml.AtData does.
	// When key is true, it locates the error at the key of the entry of
	// that value, as niceyaml.AtDataKey does. Shown is the path that the
	// error shows before a binding translates the names. It holds one
	// selector for each name, such as `[n]` for an index. When key is
	// true, the error adds a `~` to the end of that path.
	AtData func(shown paths.Path, names []string, key bool) any

	// Replacing is a niceyaml.ErrorOption that makes the location of an
	// error replace each location below it on its cause chain, down to the
	// first heading. The location also replaces those below a Rebase on
	// the way. Each problem of that heading without a location of its own
	// takes the location of the error. A binding below whose location
	// resolved keeps its location. Without the option, a located error
	// gives way to a located error or a Rebase below it, as
	// niceyaml.Locate describes.
	Replacing any

	// AnyCharacter is a niceyaml.SourceOption that makes the parse of the
	// Source accept characters that YAML does not allow, such as U+0001.
	// Without the option, the parse returns a syntax error for them. A
	// reader of the YAML of a marshaler sets it, because the encoder takes
	// such YAML and repairs it.
	AnyCharacter any

	// AnyTagHandle is a niceyaml.SourceOption that makes the parse of the
	// Source accept a tag with a named handle that no %TAG directive of
	// its document declares, such as "!e!" in "!e!int". A reader of the
	// text that niceyaml writes from a value sets it, because the document
	// that gets the value can declare the handle.
	AnyTagHandle any

	// Unmarshalers returns the unmarshalers that rules, a
	// []niceyaml.TypeRule, give a decode. It applies each rule in turn to
	// the zero [unmarshaler.Options], as niceyaml.WithTypeRules applies
	// them.
	Unmarshalers func(rules any) unmarshaler.Options

	// Marshal returns v as encoder.Marshal returns it under opts, a
	// []encoder.Option. It also returns the node that go-yaml's encoder
	// made for v and that the encoder printed. Each scalar of the node
	// holds the value that go-yaml's encoder gave it, which a parse of the
	// text might read otherwise.
	//
	// A panic in the encode reaches the caller of Marshal, but
	// encoder.Marshal returns such a panic as an error. Marshal does not
	// decode the text, as encoder.Marshal does, because the edit package
	// reads the text with its own checks. It still refuses a text whose
	// aliases expand it past the alias limit.
	Marshal func(ctx context.Context, v, opts any) ([]byte, ast.Node, error)

	// EncodeNode returns the node that go-yaml's encoder makes for v under
	// opts, a []encoder.Option, with the marshalers of the options. It
	// returns the error of go-yaml's encoder as it is. So for a value
	// whose marshaler returns YAML without a node, such as only a comment,
	// it returns an error that matches yamlencode.ErrNoNode.
	EncodeNode func(ctx context.Context, v, opts any) (ast.Node, error)

	// Marshalers returns the marshalers that opts, a []encoder.Option,
	// give an encode.
	Marshalers func(opts any) marshaler.Options

	// NodeMarshaler returns the function that writes the YAML of an AST
	// node of type t, when t is a type of node that the encoder gives a
	// marshaler of its own. It reports false for any other type. That
	// marshaler applies ahead of the MarshalYAML method of the node, and a
	// function of the options of an encode for the type replaces it. The
	// encoder writes a nil node of such a type inside an interface as null
	// and does not call the marshaler.
	//
	// The YAML differs from the text of the method in ways such as these:
	//
	//   - An alias that is a key has a space after it, as in "*a : c". The
	//     method prints "*a: c".
	//   - The empty node of an implicit key is null, as in "&a null: c".
	//     The method prints "&a: c". Under the tag of a scalar type other
	//     than "!!null", such as "!!str", the node is not null.
	//   - A literal or folded block keeps the line breaks at its end. The
	//     method drops them.
	//   - A single-quoted string with a line break is in double quotes,
	//     because YAML folds the line breaks that the method writes in
	//     single quotes.
	//   - In a flow collection, a plain string with a line break is in
	//     double quotes. The method writes a literal block there.
	//
	// The YAML holds only some comments of the node. In a block
	// collection, those are the comments on lines of their own above or
	// below an entry. In a flow mapping, they are the comments above each
	// entry after the first. The method also writes other comments, even
	// where they hide the rest of a flow collection, as in "[a # c, b]".
	//
	// For a node that contains itself, the function returns an error that
	// matches yamlencode.ErrSelfReference. The method overflows the stack
	// for such a node. For a node that holds a string that is not UTF-8,
	// the function returns an error that matches encoder.ErrEncode.
	NodeMarshaler func(t reflect.Type) (func(node ast.Node) ([]byte, error), bool)

	// OwnDecode decodes the first document of text into an any with
	// go-yaml's decoder alone, as yaml.Unmarshal decodes it. The decoder
	// reads the reference documents of the Source of n, a *niceyaml.Node.
	// It accepts a key that a mapping repeats only when that Source allows
	// duplicate keys. A panic of the decoder comes back as a
	// *niceyaml.PanicError.
	OwnDecode func(ctx context.Context, n any, text string) (any, error)

	// DecodeChanges reports whether go-yaml's decoder alone can read the
	// document of n, a *niceyaml.Node, otherwise than a decode of n reads
	// it. That decoder binds each alias by its name. DecodeChanges thus
	// reports true when two anchors of the document share a name, and when
	// an alias comes before the only anchor of its name. It also reports
	// true for an alias inside the anchor that the alias names. For a
	// document with both an anchor and reference documents, it reports
	// true because a reference document might define the same name.
	//
	// DecodeChanges covers only the binding of aliases. The parse of
	// yaml.Unmarshal, which drops comments, can still read a document
	// otherwise when DecodeChanges reports false.
	DecodeChanges func(n any) bool

	// SitePath returns the path of the node that holds the token at pos in
	// the document of n, a *niceyaml.Node. The node is the innermost entry
	// or element around the token. When key is true, it is the collection
	// that holds that entry or element. The documentation of
	// pathindex.Index.SitePath gives the exceptions, such as a token in a
	// `<<` merge entry. The position is in the coordinates of
	// niceyaml.Source.Lines, as for niceyaml.Node.PathAt.
	//
	// InKey reports whether pos lies in the key of the entry that the path
	// names. Ok is false where no token lies at pos and for a document
	// that did not parse.
	SitePath func(n any, pos position.Position, key bool) (path paths.Path, inKey, ok bool)

	// LineBreaks returns what read returns for the text of src, a
	// *niceyaml.Source. It calls read only on its first call for src, and
	// each later call for src returns the same result. So the edit package
	// reads the line breaks of a Source once for all of its documents.
	LineBreaks func(src any, read func(text string) any) any
)
