// Package lcs computes minimal edit sequences between string slices.
//
// A YAML diff shows which lines the later of two versions adds, removes,
// or keeps. An [Algorithm] computes that edit sequence, and callers can
// supply an Algorithm of their own. [Hirschberg] is the default, and it
// reuses its memory across repeated comparisons.
//
// # Complexity
//
// [Hirschberg] runs in close to linear time when large inputs differ in a
// few lines, wherever those lines sit. The same holds when each changed
// line appears in only one of the inputs. Inputs that share many lines in
// a different order take time close to the square of their length. A
// deadline on the context bounds that time, as [Hirschberg.Diff]
// describes.
//
// The memory of a diff grows with the number of lines in both inputs
// together.
//
// # Usage
//
// Create a [Hirschberg] instance once and reuse it for multiple
// comparisons, from any number of goroutines:
//
//	h := lcs.NewHirschberg()
//	ops, err := h.Diff(ctx, before, after)
//
// Each [Op] in the result keeps a line that both inputs share, deletes a
// line from before, or inserts a line from after. It holds the index of
// the line in each input slice, or -1 for the input that the operation
// does not touch.
//
// The package does not depend on the rest of niceyaml, so you can develop
// and test an [Algorithm] on plain string slices. The diff package passes
// an Algorithm the key of each line, which is the content of the line
// unless the caller sets another key. It maps each [OpKind] to a line flag
// when it builds rendering views from the operations.
//
// An [Algorithm] of your own should check its context during its work and
// return the error of the context when the context has ended. A deadline of
// the caller then stops it.
//
// The operations must hold every element of each input once, in order, as
// [Algorithm] states. The diff package panics on operations that drop,
// repeat, or reorder an element.
package lcs
