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
// A Position is not an offset of [token.Position] values. It names a line
// and a column of some content, such as the lines of a file or the rows of
// a diff. A diff can hold two instances of one token, and each gets a
// position of its own. Each position applies to the content that produced
// it. [go.jacobcolvin.com/niceyaml/diff.Result] maps between the rows of a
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
// coordinates this package uses.
//
// The token comes from [go.jacobcolvin.com/niceyaml/tokens.Tokenize] or
// from a parse over such tokens. The Line and Column of such a token name
// the rune where its text starts, so the result names the same rune in the
// lines of the source. NewFromToken returns the zero position when tk or
// its position is nil. That position names the first rune of the text. To
// locate an error at a token that might be nil, use
// [go.jacobcolvin.com/niceyaml.AtToken]. AtToken sets no position for such
// a token.
func NewFromToken(tk *token.Token) Position {
	var line, col int

	if tk != nil && tk.Position != nil {
		line = max(0, tk.Position.Line-1)
		col = max(0, tk.Position.Column-1)
	}

	return Position{Line: line, Col: col}
}

// String returns the position as "line:col" with the fields unchanged.
// Both fields count from 0, like every value in this package, so a logged
// position matches the values the fields hold. An error bound to a source
// prints its position counted from 1 in its message, in the form that
// [Position.OneBased] returns.
func (p Position) String() string {
	return fmt.Sprintf("%d:%d", p.Line, p.Col)
}

// OneBased returns the position as "line:col" with both fields counted
// from 1, the way editors and build tools count, so position.New(1, 6)
// returns "2:7". An error bound to a source prints its position in this
// form. A field that holds [math.MaxInt] prints as the decimal text of
// [math.MaxInt] + 1, and not as the negative number the int sum wraps to.
func (p Position) OneBased() string {
	return oneBased(p.Line) + ":" + oneBased(p.Col)
}

// Compare orders the position against q by line, then by column. It
// returns -1 when p comes before q, 0 when they are equal, and +1 when p
// comes after q. To sort positions into document order, pass the method
// expression position.Position.Compare to [slices.SortFunc].
//
// Two positions are comparable only when they come from the same content.
// A position of a diff row and a position of a revision line name places
// in different content, so their order does not mean anything.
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

// LastLine returns the last line the [Range] covers. A multi-line range
// that ends at column 0 does not hold any position on its end line, so
// LastLine returns the line before. An empty range, whose end is its
// start, covers the line it sits on, although [Range.Contains] reports
// false for every position.
//
// An inverted range ends before its start, on an earlier line or at an
// earlier column of the same line. For an inverted range, LastLine returns
// a line before Start.Line, so the range does not cover any line. Line
// [math.MinInt] is the lowest line, so LastLine returns that line for an
// inverted range on it rather than wrapping around.
func (r Range) LastLine() int {
	if r.Start.Line == r.End.Line && r.End.Col < r.Start.Col {
		return subSat(r.Start.Line, 1)
	}

	if r.End.Col == 0 && r.End.Line > r.Start.Line {
		return r.End.Line - 1
	}

	return r.End.Line
}

// LineSpan returns the [Span] of the lines the [Range] covers, from
// Start.Line through [Range.LastLine], inclusive. The span suits
// [go.jacobcolvin.com/niceyaml/line.View.Slice] and the other functions
// that take spans of lines.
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
// earlier line or at an earlier column of the same line, so it does not
// cover any line.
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
// negative for a span whose Start is past its End. It saturates at
// [math.MinInt] and [math.MaxInt] instead of wrapping around, so it keeps
// the sign of a span wider than the int range.
func (s Span) Len() int {
	return subSat(s.End, s.Start)
}

// Contains reports whether v is within this [Span] [Start, End).
func (s Span) Contains(v int) bool {
	return v >= s.Start && v < s.End
}

// Overlaps reports whether this [Span] overlaps with another. Empty spans,
// whose Start equals their End, never overlap any span.
func (s Span) Overlaps(other Span) bool {
	if s.Start >= s.End || other.Start >= other.End {
		return false
	}

	return s.Start < other.End && s.End > other.Start
}

// String returns the span in "start-end" format (0-indexed).
func (s Span) String() string {
	return fmt.Sprintf("%d-%d", s.Start, s.End)
}

// Spans represents a slice of [Span] values with chainable transformation
// methods.
type Spans []Span

// Expand returns new spans with each span expanded by amount on both
// sides. It decreases Start by amount and increases End by amount, and
// each value saturates at the int limits rather than wrapping around. A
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

// Clamp returns new spans with all values clamped to [lower, upper). It
// drops every span that does not hold any value within the bounds: one
// that lies outside them, one that is empty, and one whose Start is past
// its End. Every span it returns has a positive [Span.Len] and lies within
// the bounds. Clamp returns nil when it drops every span.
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

// UniqueValues returns all unique [Range] values in the collection, in
// insertion order.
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

// LineIndices returns all line indices the [Ranges] cover. Each range
// contributes the lines from its start line through [Range.LastLine],
// inclusive. A multi-line range therefore skips an end line that it
// touches only at column 0, and an empty range contributes the line it
// sits on. A range that ends before its start does not contribute any
// line. A line that multiple ranges cover appears once per range.
func (rs Ranges) LineIndices() []int {
	if len(rs) == 0 {
		return nil
	}

	var result []int

	for _, r := range rs {
		// LastLine cannot come before math.MinInt, so an inverted range on
		// that line would still cover it by LastLine alone. Every other
		// range starts at or before its last line.
		if r.inverted() {
			continue
		}

		// The loop stops at last rather than testing past it, since the
		// line after math.MaxInt wraps around.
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

// String returns all [Range] values as a comma-separated list.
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
// threshold. The threshold saturates at [math.MaxInt], so a huge context
// merges every index into one span.
//
// GroupIndices returns half-open [Spans] [Start, End).
//
// For example, with context=2 (threshold=5):
//   - Indices [0, 4] merge into span [0, 5) because 4 < 0+1+5.
//   - Indices [0, 6] form spans [0, 1) and [6, 7) because 6 >= 0+1+5.
func GroupIndices(indices []int, context int) Spans {
	if len(indices) == 0 {
		return nil
	}

	context = max(0, context)

	// Merge indices when their context windows would be adjacent or
	// overlapping. Index at I1 has context [I1-C, I1+C], index at I2 has
	// context [I2-C, I2+C]. Merge if I2-C <= I1+C+1, i.e., I2 < I1 +
	// 2C + 2. Since spans are half-open [Start, End), we use End (which is
	// I1+1) + threshold.
	threshold := addSat(addSat(context, context), 1)

	indices = slices.Clone(indices)
	slices.Sort(indices)

	spans := Spans{NewSpan(indices[0], addSat(indices[0], 1))}

	for _, idx := range indices[1:] {
		lastSpan := &spans[len(spans)-1]

		// A limit that saturated reaches every index, so merge on it too.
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

// ContextSpans returns the spans of lines to show around indices. It gives
// each index context lines on either side, merges windows that overlap or
// touch, and clamps the result to [0, total). It runs [GroupIndices],
// [Spans.Expand], and [Spans.Clamp] in turn. Error excerpts and diff hunks
// use it to pick the lines they render. A negative context counts as 0,
// and a context of at least total covers every line. Every span it returns
// holds at least one index of [0, total), so an index outside that range
// does not add any line. ContextSpans returns nil when indices does not
// hold an index of [0, total), such as when indices is empty.
func ContextSpans(indices []int, context, total int) Spans {
	context = max(0, context)

	// Expand runs before Clamp, so an index just outside the bounds would
	// otherwise pull a window back inside them. Drop it first.
	inRange := make([]int, 0, len(indices))

	for _, idx := range indices {
		if idx >= 0 && idx < total {
			inRange = append(inRange, idx)
		}
	}

	return GroupIndices(inRange, context).Expand(context).Clamp(0, total)
}
