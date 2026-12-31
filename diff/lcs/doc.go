// Package lcs computes minimal edit sequences between string slices.
//
// A YAML diff shows which lines the later of two versions adds, removes,
// or keeps. An [Algorithm] computes that edit sequence, and callers can
// supply an Algorithm of their own. [Hirschberg] is the default, and it
// reuses its memory across repeated comparisons.
//
// # Complexity
//
// [Hirschberg] finds a longest common subsequence (LCS) of the two inputs.
// For inputs of m and n lines, the standard dynamic programming approach
// fills an m by n table. So it takes O(m*n) time and space whatever the
// inputs hold. [Hirschberg] splits the inputs at a point that some
// shortest edit script passes through and solves each half the same way.
// It finds each split point with Myers' O(ND) search, which takes time in
// proportion to the input lengths times the number of changed lines. A
// diff of large inputs that differ in a few lines therefore runs in close
// to linear time, however far apart those lines sit.
//
// A line that only one input holds is always a change, so [Hirschberg]
// marks it and excludes it from the search. Such lines do not add search
// time. Inputs that share many lines in a different order still take time
// close to the square of their length.
//
// The context that [Algorithm.Diff] takes bounds that time. [Hirschberg]
// checks the context before each round of its search and returns the error
// of the context when the context has ended. A diff that runs out of time
// thus fails and does not return a longer edit sequence.
//
// [Hirschberg] takes O(m+n) space. Its working memory grows with the
// lengths of the inputs, and the result holds at most one operation per
// line of each input.
//
// # Usage
//
// Create a [Hirschberg] instance once and reuse it for multiple
// comparisons, from any number of goroutines.
//
// The instance pools its working buffers. Each call borrows one set from
// the pool, returns the set when it finishes, and gives the caller a fresh
// slice:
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
