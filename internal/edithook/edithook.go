// Package edithook holds the calls that the edit package gives the
// manifest package without adding them to the API of edit.
//
// The edit package sets each variable when it loads, so a package that
// imports edit finds every variable set. Each parameter that takes a
// *edit.Doc has the type any here, because this package cannot import
// edit.
package edithook

import (
	"context"

	"go.jacobcolvin.com/niceyaml/paths"
)

var (
	// Bounds returns the bytes [start, end) of the text of the Source of
	// d, a *edit.Doc, that the text of d stands for. The function
	// edit.FileText writes edit.Doc.Text in place of those bytes. A caller
	// that keeps the Doc.Text of one moment writes that text in place of
	// the same bytes. Its file then reads as FileText returned it at that
	// moment. The bytes hold the lines of niceyaml.Node.Span of the
	// document, without a byte order mark at the start of its first line.
	Bounds func(d any) (start, end int)

	// SetField sets the protected type field at path of d, a *edit.Doc, to
	// the string text, outside any Apply. The write reaches a value of
	// edit.WithProtected, as an Apply with edit.WithoutProtection does. So
	// the manifest package writes the type fields that its edits cannot
	// touch. Messages name that write by label.
	//
	// SetField does not change a field that already reads as text. A plain
	// or a quoted scalar keeps its style where text allows it. A block
	// scalar of another string does not keep its style. An old value with
	// an anchor keeps the anchor, so each alias of the anchor reads the new
	// value.
	//
	// SetField puts a field that the document lacks first in its mapping,
	// after the comment lines at the top of the document, as edit.Node.Set
	// with edit.First places it. A null on the way becomes a mapping, as
	// edit.Node.Set describes. Where the document lacks the mapping of the
	// field too, SetField creates the field as edit.Node.Set creates a
	// value, with the mappings above it that the document lacks. It puts
	// those mappings after the last entry of the mapping that takes them.
	// In an empty document, such as one that holds only comments, it puts
	// them after the comment lines, and before a "..." marker.
	//
	// SetField fails with a problem of the document in these cases:
	//
	//   - The path leads through an alias of a reference document, or a
	//     `<<` merge key brings in a name of path from one. The problem
	//     matches [paths.ErrReferenceAlias].
	//   - The lookup of path reads an alias that does not resolve, as in
	//     "<<: *x" without an anchor x. The problem binds at the alias.
	//   - A value above the field cannot hold it, such as a scalar or a
	//     sequence. The problem binds at the deepest value on path that the
	//     document holds, and it names what that value holds.
	//   - The write changes the document and leaves a value in it that does
	//     not decode, such as "!!int x". The problem is the error of the
	//     decode.
	//
	// None of those problems matches edit.ErrEngine, and only the first
	// matches [paths.ErrReferenceAlias].
	//
	// A write that reaches YAML that the engine does not edit fails with
	// edit.ErrUnsupported, as edit.Node.Set fails there. One example is a
	// mapping that spells the key of the field another way, as 0x10 spells
	// 16. A write whose new text passes a limit of the Source fails with
	// niceyaml.ErrLimit. A text that is not UTF-8 fails with edit.ErrEngine
	// where the write replaces a value, and with edit.ErrValue where it
	// creates the field. A write that the engine makes wrong fails with
	// edit.ErrEngine. A write that fails leaves the document as it found
	// it.
	SetField func(ctx context.Context, d any, label string, path paths.Path, text string) error
)
