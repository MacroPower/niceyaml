package line

import "iter"

// Sequence is the lines of some content in order, each with its index in
// that content. The diff and finder packages read one, so they take both
// [Lines] and a [*View].
//
// Lines yields every line that it holds. A View yields the lines that it
// holds, each with the index that the line has in the content of the View.
// [View.Line] takes that index. Where the View skips lines of its content,
// the indices skip too. A [position.Range] built from those indices
// therefore applies to the View and to every other View over that content.
//
// See [Lines] and [*View] for implementations.
type Sequence interface {
	// All returns an iterator over every line of the sequence, in
	// ascending order of index. It yields each index one time. Each
	// iteration yields the index of the line in the content and the
	// [*Line].
	All() iter.Seq2[int, *Line]
}
