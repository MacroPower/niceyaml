// Package position provides 0-indexed coordinates for locating and
// spanning regions within text documents.
//
// Code that processes YAML often tracks where tokens appear in source
// text, highlights search matches, or marks regions for visual styling.
// This package provides the coordinate types for that work.
//
// # Coordinate System
//
// All types use 0-indexed coordinates and half-open intervals [Start,
// End), where Start is inclusive and End is exclusive.
//
// Half-open intervals match Go slice semantics. A span from 5 to 10
// contains 5 elements (indices 5, 6, 7, 8, 9). Its length is End minus
// Start.
//
// The coordinates and lengths that this package computes saturate at
// [math.MinInt] and [math.MaxInt] instead of wrapping around.
//
// The tokens of go-yaml count lines and columns from 1. [NewFromToken]
// converts the position of such a token to the 0-indexed coordinates of
// this package. [Position.OneBased] returns the text of a position counted
// from 1, the way editors and the messages of bound errors count.
//
// The JSON encoding of each type keeps the 0-indexed coordinates. A
// [Position] encodes as {"line":0,"col":5}. A [Range] or a [Span] encodes
// as an object that holds its bounds under "start" and "end".
//
// # 2D Coordinates
//
// [Position] represents a line and column location.
//
// [Range] spans the region between two positions, such as a search match
// or the location of an error:
//
//	start := position.New(0, 5)     // Line 0, column 5.
//	end := position.New(0, 10)      // Line 0, column 10.
//	r := position.NewRange(start, end)
//
// [Position.Compare] orders positions by line, then by column. It follows
// the contract of [cmp.Compare], so [slices.SortFunc] takes its method
// expression to sort positions into document order:
//
//	slices.SortFunc(ps, position.Position.Compare)
//
// [Range.LineSpan] returns the lines that a range covers as a [Span]. Pass
// that span to [go.jacobcolvin.com/niceyaml/line.View.Slice] to get a view
// of only the lines of a match.
//
// A range holds only coordinates, so it does not know how long each line of
// the text is. To split a multi-line range into one range per line, call
// [go.jacobcolvin.com/niceyaml/line.Lines.SliceLines] on the lines that
// hold the text. The ranges that it returns do not extend past the ends of
// their lines.
//
// [Ranges] collects multiple ranges. Its methods include
// [Ranges.LineIndices], which lists the lines that the ranges cover, and
// [Ranges.UniqueValues], which drops duplicate ranges.
//
// # 1D Spans
//
// [Span] represents a half-open range of integers, such as the columns of
// a line or the lines of a document.
//
// [Spans] is a slice of spans. Its methods return new spans, so you can
// chain them:
//
//	spans := position.GroupIndices([]int{0, 2, 10, 12}, 2) // Group with context.
//	spans = spans.Expand(3).Clamp(0, 100)                  // Expand, then clamp.
//
// [GroupIndices] groups indices, such as those of matched lines. It puts
// two indices into one span when their context windows overlap or touch.
// [ContextSpans] runs the whole chain in one call. It groups the indices,
// expands each span by the context, and clamps the result to the document.
// Pass the spans to [go.jacobcolvin.com/niceyaml/line.View.Slice] to get a
// view of the lines that they cover:
//
//	hunks := position.ContextSpans(errorLines, 2, lines.Len())
//	lipgloss.Println(p.Print(view.Slice(hunks...)))
//
// ContextSpans returns nil when the indices do not include a line of the
// document. A view that Slice returns for that nil result does not hold
// any line, so it does not render anything.
package position
