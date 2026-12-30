// Package inputhook holds what the input package hands to the manifest
// package without adding it to the API of input.
//
// The input package sets each variable when it loads, so a package that
// imports input finds every variable set. The input package imports this
// package, so this package cannot import input. A parameter that names a
// type of input, such as an input.Input, thus has the type any here.
package inputhook

import (
	"context"

	"go.jacobcolvin.com/niceyaml"
)

// Kind names the place that a file came from. The manifest package
// rewrites only [Disk] files.
type Kind int

// The places that a file comes from.
const (
	// Disk is a file of an input.Path input.
	Disk Kind = iota + 1
	// Stdin is the text of an input.Stdin input.
	Stdin
	// Reader is the text of an input.Reader input.
	Reader
	// FS is a file of an input.FS input.
	FS
	// Source is a [niceyaml.Source] of an input.Sources input.
	Source
)

// Target is where a file came from, and where a rewrite writes it. The
// input package sets only Kind for a file that is not a [Disk] file.
//
// A [File] with Err set can stand for a directory on disk. What the input
// package sets in its Target depends on the directory:
//
//   - For a directory input that the package cannot open, or whose absolute
//     path it cannot resolve, it sets only Kind.
//   - For a directory input that the package opens but cannot list, it sets
//     Kind and Root, and Path is "".
//   - For a subdirectory that a recursive walk cannot open or list, it sets
//     Kind, Root, and Path, as for a file that the walk found.
type Target struct {
	// The path of the directory input whose walk found the file or the
	// subdirectory, or "" for a file that an input names directly.
	Root string
	// The slash path of the file or the subdirectory below Root, or the
	// path of a file that an input names directly. Path is "" when the
	// File stands for the directory input itself.
	Path string
	// The place that the file came from.
	Kind Kind
	// Whether a walk reached the file through a link that leads outside
	// the input directory.
	Outside bool
}

// File is one file that a read found.
type File struct {
	// The problem of the file as a whole, bound to Name, or nil.
	Err error
	// The Source of the file, or nil when Err is set.
	Source *niceyaml.Source
	// The name of the file, as messages show it.
	Name string
	// The name of the directory input whose walk found the file, or "" for
	// a file that an input names directly. Dir can also be "" when Err is
	// set, even for a file that a walk found.
	Dir string
	// Where the file came from.
	Target Target
}

// Result is what a read of an input found.
type Result struct {
	// The name that starts the heading of a report of the read, or "" when
	// the read does not have one. It is the path of a lone input.Path or
	// input.FS input, the name of a lone input.Stdin or input.Reader
	// input, or the name of a lone Source.
	Heading string
	// The files of the read, in read order.
	Files []File
	// One sentence for each directory input whose walk did not select a
	// file. Each sentence names the directory and its include patterns.
	Empty []string
}

// Read reads the files of in, an input.Input, in read order, as
// input.Input.Files does. Each Source that it builds takes the type rules
// in rules ahead of the source options of its input. Read does not build
// the Sources of an input.Sources input, so they do not take rules.
var Read func(ctx context.Context, in any, rules []niceyaml.TypeRule) (*Result, error)
