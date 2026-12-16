// Package lcs computes minimal edit sequences between string slices.
//
// A YAML diff shows which lines one version adds, removes, or keeps from
// the other. An [Algorithm] computes that edit sequence, and callers can
// supply an Algorithm of their own. [Hirschberg] is the default, and it
// reuses its memory across repeated comparisons.
//
// # Complexity
//
// [Hirschberg] finds a longest common subsequence (LCS) of the two inputs.
// The standard dynamic programming approach fills an m by n table, so it
// takes O(m*n) time and space whatever the inputs hold. [Hirschberg]
// splits the inputs at a point that some shortest edit script passes
// through and solves each half the same way. It finds each split point
// with Myers' O(ND) search, which spends time in proportion to the input
// lengths times the number of changed lines. A diff of large inputs that
// differ in a few lines therefore runs in close to linear time, however
// far apart those lines sit.
//
// A line that only one input holds is always a change, so [Hirschberg]
// marks it and excludes it from the search. Such lines do not add search
// time. Inputs that share many lines in a different order still take time
// close to the square of their length.
//
// The context that [Algorithm.Diff] takes bounds that time. [Hirschberg]
// checks the context before each round of its search and returns the error
// of the context after the context ends. It keeps the result exact, so a
// diff that runs out of time fails rather than returning a longer edit
// sequence.
//
// The search keeps O(m+n) working memory, and the result holds one
// operation per line, so [Hirschberg] takes O(m+n) space as well.
//
// # Usage
//
// Create a [Hirschberg] instance once and reuse it for multiple
// comparisons, from any number of goroutines.
//
// The instance pools its working buffers, so each call borrows one set
// from the pool and releases the set to the pool when it finishes. Each
// call returns a fresh slice:
//
//	h := lcs.NewHirschberg()
//	ops, err := h.Diff(ctx, before, after)
//
// Each [Op] in the result keeps a line that both inputs share, deletes a
// line from before, or inserts a line from after. It holds the line's
// index in each input slice, or -1 for the input it does not touch.
//
// The package does not depend on the rest of niceyaml, so you can develop
// and test an [Algorithm] on plain string slices. The diff package passes
// an Algorithm the key of each line, which is the content of the line
// unless the caller sets another key. It maps each [OpKind] to a line flag
// when it builds rendering views from the operations.
//
// An [Algorithm] of your own should check the context it takes as it
// works, so a deadline of the caller stops it. It should return the error
// of the context after the context ends.
//
// The operations must hold every element of each input once, in order, as
// [Algorithm] states. The diff package panics on operations that drop,
// repeat, or reorder an element.
package lcs
