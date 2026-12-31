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
	// SetField does not change a field that already reads as text. It puts
	// a field that the document lacks first in its mapping. Where the
	// document lacks that mapping too, SetField creates it after the last
	// entry of the mapping that takes it.
	//
	// SetField fails with a problem of the document when the document
	// cannot take the field, as in "m: 1" for the path $.m.v. It also
	// fails with one when the write changes the document and leaves a
	// value in it that does not decode. Such a problem does not match
	// edit.ErrEngine. It matches [paths.ErrReferenceAlias] only when path
	// leads through an alias of a reference document, or when a `<<` merge
	// key brings in a name of path from one.
	//
	// A write that reaches YAML that the engine does not edit fails with
	// edit.ErrUnsupported. A write whose new text passes a limit of the
	// Source fails with niceyaml.ErrLimit. A text that is not UTF-8 fails
	// with edit.ErrEngine where the write replaces a value, and with
	// edit.ErrValue where it creates the field. A write that the engine
	// makes wrong fails with edit.ErrEngine. A write that fails leaves the
	// document as it found it.
	SetField func(ctx context.Context, d any, label string, path paths.Path, text string) error
)
