package position

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml/token"
)

// Position represents a 0-indexed line and column location. Col counts
// runes, which are Unicode code points, and not bytes or terminal cells.
//
// A Position names a line and a column of some content, such as the lines
// of a file or the rows of a diff. It does not identify a token or hold
// the Offset of a [token.Position]. A diff can hold two instances of one
// token, and each instance has a position of its own. Each position
// applies only to the content that produced it.
// [go.jacobcolvin.com/niceyaml/diff.Result] maps between the rows of a
// diff and the lines of each revision.
//
// Create instances with [New].
type Position struct {
	Line int `json:"line"`
	Col  int `json:"col"`
}

// New creates a new [Position].
func New(line, col int) Position {
	return Position{Line: line, Col: col}
}

// NewFromToken creates a new [Position] from a [*token.Token]. It converts
// the 1-indexed coordinates of [token.Position] to the 0-indexed
// coordinates that this package uses.
//
// Pass a token that comes from
// [go.jacobcolvin.com/niceyaml/tokens.Tokenize] or from a parse over such
// tokens. The Line and Column of such a token name the rune where its text
// starts. So the result names the same rune in the lines of the source.
//
// NewFromToken returns the zero position when tk or its position is nil.
// The zero position names the first rune of the text. To locate an error
// at a token that might be nil, use [go.jacobcolvin.com/niceyaml.AtToken].
// AtToken does not set a position when the token or its position is nil.
func NewFromToken(tk *token.Token) Position {
	var line, col int

	if tk != nil && tk.Position != nil {
		line = max(0, tk.Position.Line-1)
		col = max(0, tk.Position.Column-1)
	}

	return Position{Line: line, Col: col}
}

// String returns the position as "line:col" with the fields unchanged.
// Both fields count from 0, so a logged position matches the values that
// the fields hold. The message of an error bound to a source instead
// counts from 1, in the form that [Position.OneBased] returns.
func (p Position) String() string {
	return fmt.Sprintf("%d:%d", p.Line, p.Col)
}

// OneBased returns the position as "line:col" with both fields counted
// from 1, the way editors and build tools count. For example,
// position.New(1, 6).OneBased() returns "2:7". The message of an error
// bound to a source prints its position in this form. A field that holds
// [math.MaxInt] prints as the decimal text of [math.MaxInt] + 1, and not
// as the negative number that the int sum wraps to.
func (p Position) OneBased() string {
	return oneBased(p.Line) + ":" + oneBased(p.Col)
}

// Compare compares the position with q by line, then by column. It
// returns -1 when p comes before q, 0 when they are equal, and +1 when p
// comes after q. To sort positions into document order, pass the method
// expression position.Position.Compare to [slices.SortFunc].
//
// The order of two positions has a meaning only when both come from the
// same content. A position in the rows of a diff and a position in the
// lines of a revision come from different content.
func (p Position) Compare(q Position) int {
	return cmp.Or(cmp.Compare(p.Line, q.Line), cmp.Compare(p.Col, q.Col))
}

// oneBased returns the decimal text of n + 1. It prints [math.MaxInt] + 1
// through a uint64, because the sum wraps to a negative int.
func oneBased(n int) string {
	if n == math.MaxInt {
		return strconv.FormatUint(uint64(n)+1, 10)
	}

	return strconv.Itoa(n + 1)
}

// Range represents a half-open range [Start, End) between two [Position]
// values. Create instances with [NewRange].
type Range struct {
	Start Position `json:"start"`
	End   Position `json:"end"`
}

// NewRange creates a new [Range].
func NewRange(start, end Position) Range {
	return Range{Start: start, End: end}
}

// Contains reports whether the given [Position] is within this [Range].
// The range is half-open [Start, End), where Start is inclusive and End is
// exclusive.
func (r Range) Contains(pos Position) bool {
	return pos.Compare(r.Start) >= 0 && pos.Compare(r.End) < 0
}

// String returns the range as "startLine:startCol-endLine:endCol" with the
// fields unchanged and counted from 0, like [Position.String].
func (r Range) String() string {
	return fmt.Sprintf("%s-%s", r.Start.String(), r.End.String())
}

// LastLine returns the last line that the [Range] covers. A multi-line
// range that ends at column 0 does not hold any position on its end line,
// so LastLine returns the line before it. An empty range, whose end is its
// start, covers the line that it sits on, although [Range.Contains]
// reports false for every position.
//
// An inverted range ends before its start, on an earlier line or at an
// earlier column of the same line. An inverted range does not cover any
// line, so LastLine returns a line before Start.Line. When Start.Line is
// [math.MinInt], no line comes before it, so LastLine returns
// [math.MinInt] instead of wrapping around.
func (r Range) LastLine() int {
	if r.Start.Line == r.End.Line && r.End.Col < r.Start.Col {
		return subSat(r.Start.Line, 1)
	}

	if r.End.Col == 0 && r.End.Line > r.Start.Line {
		return r.End.Line - 1
	}

	return r.End.Line
}

// LineSpan returns the [Span] of the lines that the [Range] covers, from
// Start.Line through [Range.LastLine], inclusive. You can pass the span to
// functions that take spans of lines, such as
// [go.jacobcolvin.com/niceyaml/line.View.Slice].
//
// For an inverted range, which does not cover any line, LineSpan returns
// the empty span at Start.Line. The End of the span saturates at
// [math.MaxInt] instead of wrapping around. A half-open span cannot hold
// line [math.MaxInt], so the span of a range whose last line is
// [math.MaxInt] leaves that line out.
func (r Range) LineSpan() Span {
	if r.inverted() {
		return NewSpan(r.Start.Line, r.Start.Line)
	}

	return NewSpan(r.Start.Line, addSat(r.LastLine(), 1))
}

// inverted reports whether the [Range] ends before its start, on an
// earlier line or at an earlier column of the same line. Such a Range does
// not cover any line.
func (r Range) inverted() bool {
	return r.End.Compare(r.Start) < 0
}

// Span represents a half-open range [Start, End) of integers, such as a
// span of columns or a span of lines. Create instances with [NewSpan].
type Span struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// NewSpan creates a new [Span].
func NewSpan(start, end int) Span {
	return Span{Start: start, End: end}
}

// Len returns the length of the span, End minus Start. The length is
// negative for a span whose Start is after its End. It saturates at
// [math.MinInt] and [math.MaxInt] instead of wrapping around, so it keeps
// the sign of a span wider than the int range.
func (s Span) Len() int {
	return subSat(s.End, s.Start)
}

// Contains reports whether v is within this [Span] [Start, End).
func (s Span) Contains(v int) bool {
	return v >= s.Start && v < s.End
}

// Overlaps reports whether this [Span] overlaps other. A span that does not
// hold any value, because its Start equals its End or is after it, does not
// overlap any span.
func (s Span) Overlaps(other Span) bool {
	if s.Start >= s.End || other.Start >= other.End {
		return false
	}

	return s.Start < other.End && s.End > other.Start
}

// String returns the span as "start-end" with the fields unchanged and
// counted from 0, like [Position.String].
func (s Span) String() string {
	return fmt.Sprintf("%d-%d", s.Start, s.End)
}

// Spans represents a slice of [Span] values. Its methods return new Spans,
// so you can chain them.
type Spans []Span

// Expand returns new spans with each span expanded by amount on both
// sides. It decreases Start by amount and increases End by amount, and
// each bound saturates at the int limits instead of wrapping around. A
// negative amount shrinks the spans and can invert one. Expand does not
// clamp the spans, so call [Spans.Clamp] afterward to keep them within
// bounds.
func (s Spans) Expand(amount int) Spans {
	if len(s) == 0 {
		return nil
	}

	result := make(Spans, len(s))
	for i, span := range s {
		result[i] = NewSpan(subSat(span.Start, amount), addSat(span.End, amount))
	}

	return result
}

// Clamp returns new spans with each span clamped to [lower, upper). It
// drops every span that does not hold any value within the bounds. Such a
// span lies outside them, is empty, or has a Start after its End. Every
// span that it returns has a positive [Span.Len] and lies within the
// bounds. Clamp returns nil when it drops every span.
func (s Spans) Clamp(lower, upper int) Spans {
	var result Spans

	for _, span := range s {
		clamped := NewSpan(
			min(max(span.Start, lower), upper),
			min(max(span.End, lower), upper),
		)
		if clamped.Len() <= 0 {
			continue
		}

		result = append(result, clamped)
	}

	return result
}

// addSat returns a+b. The sum saturates at [math.MinInt] and [math.MaxInt]
// instead of wrapping around.
func addSat(a, b int) int {
	sum := a + b

	switch {
	case b > 0 && sum < a:
		return math.MaxInt

	case b < 0 && sum > a:
		return math.MinInt

	default:
		return sum
	}
}

// subSat returns a-b. The difference saturates at [math.MinInt] and
// [math.MaxInt] instead of wrapping around.
func subSat(a, b int) int {
	diff := a - b

	switch {
	case b > 0 && diff > a:
		return math.MinInt

	case b < 0 && diff < a:
		return math.MaxInt

	default:
		return diff
	}
}

// Ranges represents a slice of [Range] values.
type Ranges []Range

// UniqueValues returns each distinct [Range] value of the slice once, in
// the order in which the values first occur.
func (rs Ranges) UniqueValues() Ranges {
	if len(rs) == 0 {
		return nil
	}

	seen := make(map[Range]struct{})
	result := make(Ranges, 0, len(rs))

	for _, r := range rs {
		if _, exists := seen[r]; !exists {
			seen[r] = struct{}{}
			result = append(result, r)
		}
	}

	return result
}

// LineIndices returns the indices of all lines that the [Ranges] cover.
// Each range contributes the lines from its start line through
// [Range.LastLine], inclusive. So a multi-line range does not contribute
// an end line that it touches only at column 0. An empty range contributes
// the line that it sits on. A range that ends before its start does not
// contribute any line. A line that several ranges cover appears one time
// for each of them.
func (rs Ranges) LineIndices() []int {
	if len(rs) == 0 {
		return nil
	}

	var result []int

	for _, r := range rs {
		// The loop needs a start line at or before the last line. An
		// inverted range does not cover any line, but LastLine alone cannot
		// show that on line math.MinInt, where it returns the start line.
		if r.inverted() {
			continue
		}

		// The loop stops at last instead of testing line <= last, because
		// the line after math.MaxInt wraps around.
		last := r.LastLine()
		for line := r.Start.Line; ; line++ {
			result = append(result, line)

			if line == last {
				break
			}
		}
	}

	return result
}

// String returns the text of each [Range], as [Range.String] returns it, in
// a comma-separated list.
func (rs Ranges) String() string {
	if len(rs) == 0 {
		return ""
	}

	var b strings.Builder

	for i, r := range rs {
		if i > 0 {
			b.WriteString(", ")
		}

		b.WriteString(r.String())
	}

	return b.String()
}

// GroupIndices groups indices into [Span] values. Indices whose context
// windows overlap or touch share a span. GroupIndices accepts the indices
// in any order and treats a negative context as 0.
//
// The threshold is 2*context + 1. In sorted order, each index joins the
// span before it when the index is less than the End of that span plus the
// threshold. The threshold saturates at [math.MaxInt] instead of wrapping
// around, so a huge context merges all indices from 0 up into one span.
//
// The returned [Spans] are half-open [Start, End) and do not include the
// context. Call [Spans.Expand] to add it.
//
// For example, with context=2 (threshold=5):
//   - Indices [0, 4] merge into span [0, 5) because 4 < 0+1+5.
//   - Indices [0, 6] form spans [0, 1) and [6, 7) because 6 >= 0+1+5.
func GroupIndices(indices []int, context int) Spans {
	if len(indices) == 0 {
		return nil
	}

	context = max(0, context)

	// Merge two indices when their context windows overlap or touch. With
	// context C, the window of index I1 is [I1-C, I1+C], and the window of
	// index I2 is [I2-C, I2+C]. They overlap or touch when
	// I2-C <= I1+C+1, that is, I2 < I1 + 2C + 2. The End of the half-open
	// span of I1 is I1+1, so the test compares I2 with End plus 2C + 1.
	threshold := addSat(addSat(context, context), 1)

	indices = slices.Clone(indices)
	slices.Sort(indices)

	spans := Spans{NewSpan(indices[0], addSat(indices[0], 1))}

	for _, idx := range indices[1:] {
		lastSpan := &spans[len(spans)-1]

		// Every index lies within a limit that saturated, so merge then too.
		limit := addSat(lastSpan.End, threshold)
		if idx < limit || limit == math.MaxInt {
			// Merge into current span.
			lastSpan.End = addSat(idx, 1)
		} else {
			// Start a new span.
			spans = append(spans, NewSpan(idx, addSat(idx, 1)))
		}
	}

	return spans
}

// ContextSpans returns the spans of lines to show around indices, such as
// the lines of an error excerpt or of the hunks of a diff. It gives each
// index context lines on either side, merges windows that overlap or
// touch, and clamps the result to [0, total). To do so, it runs
// [GroupIndices], [Spans.Expand], and [Spans.Clamp] in turn. A negative
// context counts as 0.
//
// ContextSpans ignores each index outside [0, total), even one whose
// context reaches into that range. Every span that it returns therefore
// holds at least one of the other indices. When at least one index lies in
// [0, total), a context of at least total covers every line. When none
// does, such as when indices is empty, ContextSpans returns nil.
func ContextSpans(indices []int, context, total int) Spans {
	context = max(0, context)

	// Drop each index outside the bounds first. Expand runs before Clamp,
	// so the window of such an index can otherwise reach inside the bounds.
	inRange := make([]int, 0, len(indices))

	for _, idx := range indices {
		if idx >= 0 && idx < total {
			inRange = append(inRange, idx)
		}
	}

	return GroupIndices(inRange, context).Expand(context).Clamp(0, total)
}
