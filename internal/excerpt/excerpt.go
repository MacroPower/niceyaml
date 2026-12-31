// Package excerpt marks the locations of errors on the lines of a source,
// as an excerpt of an error shows them.
//
// A location highlights the content of the token at it, or the range that
// an error carries. [Ranges] finds the ranges to highlight. [Annotate]
// puts each [Mark] on a view. It adds an overlay on each line of the text
// that the mark covers. It also adds an annotation below each of those
// lines that labels the same columns. A renderer draws each annotation as
// a caret run under its columns. The message of the mark sits beside the
// run on the line of the mark.
//
// An excerpt of an error draws at most a set number of marks on one line,
// because each mark can add a row as wide as its column. [Limit] keeps the
// first marks of each line and adds a mark that counts the rest. A
// renderer draws the count as a row without carets.
package excerpt

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml/token"

	"go.jacobcolvin.com/niceyaml/escape"
	"go.jacobcolvin.com/niceyaml/line"
	"go.jacobcolvin.com/niceyaml/position"
	"go.jacobcolvin.com/niceyaml/style/kind"
)

// Mark is the resolved location of one error, with the text that annotates
// its line.
type Mark struct {
	// Message is the text of the annotation, or the empty string when the
	// annotation does not have text.
	Message string
	// Ranges holds the ranges to highlight, as [Ranges] returns them.
	Ranges position.Ranges
	// Pos is the position of the error.
	Pos position.Position
	// More is the number of marks that [Limit] left out of the line of
	// Pos. A mark with a More greater than zero stands for those marks. It
	// does not highlight or label a column, and [Annotate] reads only its
	// Pos and its More.
	More int
	// Warning reports whether the mark belongs to a warning. A warning
	// mark highlights in [kind.GenericWarn] and annotates in
	// [kind.TextWarn] rather than in the kinds of an error.
	Warning bool
}

// overlayKind returns the kind in which m highlights its location.
func (m Mark) overlayKind() kind.Kind {
	if m.Warning {
		return kind.GenericWarn
	}

	return kind.GenericError
}

// textKind returns the kind in which m annotates its line.
func (m Mark) textKind() kind.Kind {
	if m.Warning {
		return kind.TextWarn
	}

	return kind.TextError
}

// Annotate puts each mark in marks on view and reports whether it marked
// any line. The marks hold the resolved locations of the errors in lines.
// Annotate does not change the view and reports false when marks is empty
// or when the view does not hold any line that the marks reach.
//
// The view can hold the lines at any indices, as a diff does, so Annotate
// finds the index in the view of each line that it marks. A mark adds an
// overlay to each line that its ranges cover, which highlights the
// columns. It also labels the same columns with an annotation below that
// line, so a renderer draws a caret run under them without color.
//
// The first annotation on the line of the mark, in the order of its
// ranges, carries its message. The other annotations of the mark do not
// carry a message. A mark with an empty message thus gets only caret runs.
// The highlight on the line of a mark might start past the column of the
// mark, as for a mark on the spaces before a token. The message then sits
// under the token.
//
// A mark whose highlight omits its own line labels the column of the mark
// with an annotation of zero width, which carries its message. The
// highlight omits that line in cases such as these:
//
//   - The mark does not have a token under it.
//   - The mark belongs to an empty value that the text does not spell out.
//   - The mark is on a line of only spaces inside a block scalar.
//   - The range of the mark covers zero columns of its lines.
//   - The range of the mark starts at the end of its first line.
//
// The annotation of zero width marks the line, so the line joins the hunks
// that [line.View.Hunks] keeps. When the column of the mark lies past the
// end of its line, the annotation moves to the column after the last rune
// of the line. A far column then costs a renderer the same number of cells
// as a column at the end.
//
// The mark of a warning highlights in [kind.GenericWarn] and annotates in
// [kind.TextWarn]. The mark of an error uses [kind.GenericError] and
// [kind.TextError]. The printer and [line.View.String] draw the rows of
// errors first.
//
// Each tab in a message becomes four spaces, as [escape.Tabs] returns it.
// A renderer draws the other control characters of an annotation as
// [escape.Control] draws them.
//
// Annotate adds each mark to a line one time. A repeat of a mark, in one
// call or across several, does not change the view. A message that repeats
// on one run therefore reads one time.
//
// A mark with a [Mark.More] greater than zero counts the marks that
// [Limit] left out of its line. It adds an annotation of kind
// [kind.UISeparator] below that line, such as "and 5 more on this line". A
// renderer draws that annotation as a row of text without carets, after
// the caret rows of the line. Such a mark does not mark a line, so it does
// not change what Annotate reports.
func Annotate(view *line.View, lines line.Lines, marks []Mark) bool {
	if len(marks) == 0 {
		return false
	}

	index := lineIndex(view, lines)
	marked := false

	for _, m := range marks {
		if m.More > 0 {
			if i, ok := index(m.Pos.Line); ok {
				addAnnotation(view, i, line.Annotation{
					Content:   "and " + strconv.Itoa(m.More) + " more on this line",
					Kind:      kind.UISeparator,
					Placement: line.Below,
				})
			}

			continue
		}

		var segments []position.Range

		for _, r := range m.Ranges {
			segments = append(segments, lines.SliceLines(r)...)
		}

		// The first segment on the line of the mark carries the message.
		// When no segment lies on that line, the column of the mark
		// carries it.
		labeled := slices.IndexFunc(segments, func(lr position.Range) bool {
			return lr.Start.Line == m.Pos.Line
		})

		if i, ok := index(m.Pos.Line); ok && labeled < 0 {
			col := min(m.Pos.Col, lines.Line(m.Pos.Line).Width())
			addAnnotation(view, i, line.Annotation{
				Content:   escape.Tabs(m.Message),
				Kind:      m.textKind(),
				Placement: line.Below,
				Cols:      position.NewSpan(col, col),
			})

			marked = true
		}

		// [line.Lines.SliceLines] already clamped each segment to its
		// line, which the view holds at index i.
		for j, lr := range segments {
			i, ok := index(lr.Start.Line)
			if !ok {
				continue
			}

			cols := position.NewSpan(lr.Start.Col, lr.End.Col)

			addOverlay(view, i, line.Overlay{Cols: cols, Kind: m.overlayKind()})

			ann := line.Annotation{Kind: m.textKind(), Placement: line.Below, Cols: cols}
			if j == labeled {
				ann.Content = escape.Tabs(m.Message)
			}

			addAnnotation(view, i, ann)

			marked = true
		}
	}

	return marked
}

// Lines returns the index in lines of each line that [Annotate] marks for
// marks on a view of every line of lines. The indices ascend, and each
// comes one time. They are the line of each mark that lines holds and each
// line on which a range of a mark covers a column. A mark that counts the
// marks that [Limit] left out does not mark a line, so Lines skips it.
//
// Lines reads every mark, however many one line holds. A caller thus
// learns which lines the marks reach without the cost of drawing each
// mark.
func Lines(lines line.Lines, marks []Mark) []int {
	var held []int

	for _, m := range marks {
		if m.More > 0 {
			continue
		}

		own := m.Pos.Line >= 0 && m.Pos.Line < lines.Len()
		if own {
			held = append(held, m.Pos.Line)
		}

		for _, r := range m.Ranges {
			// A range within the line of the mark does not reach another
			// line. Lines skips it, because SliceLines measures the line
			// for each mark on it. The cost adds up on a line that holds
			// thousands of marks.
			if own && r.Start.Line == m.Pos.Line && r.LastLine() <= m.Pos.Line {
				continue
			}

			for _, lr := range lines.SliceLines(r) {
				held = append(held, lr.Start.Line)
			}
		}
	}

	slices.Sort(held)

	return slices.Compact(held)
}

// Limit returns marks with at most n of them on each line, where the line
// of a mark is the line of its [Mark.Pos]. On a line that holds more,
// Limit keeps the first n in the order of their columns. Marks at one
// column keep the order that they come in. For each such line, Limit adds
// one mark whose [Mark.More] counts the marks that it left out. The marks
// that Limit keeps come first, in the order of marks. The marks that count
// follow them in the order of their lines.
//
// A mark that repeats an earlier mark of its line does not count toward n
// or toward the rest, because [Annotate] draws both as one. Limit leaves
// such a repeat out of a line that holds more than n marks, repeats
// included. When it leaves only repeats out of a line, it does not add a
// mark that counts them.
//
// An n of zero or less does not limit the marks, so Limit returns marks
// unchanged. It does the same when every line holds n marks or fewer.
func Limit(marks []Mark, n int) []Mark {
	if n <= 0 || len(marks) <= n {
		return marks
	}

	held := make(map[int][]int)
	for i, m := range marks {
		held[m.Pos.Line] = append(held[m.Pos.Line], i)
	}

	var (
		counts []Mark
		drop   = make([]bool, len(marks))
		drops  = 0
	)

	for ln, at := range held {
		if len(at) <= n {
			continue
		}

		slices.SortStableFunc(at, func(a, b int) int {
			return cmp.Compare(marks[a].Pos.Col, marks[b].Pos.Col)
		})

		var (
			seen = make(map[string]bool, len(at))
			kept = 0
			more = 0
		)

		for _, i := range at {
			key := markKey(marks[i])

			switch {
			case seen[key]:
				drop[i] = true
				drops++

			case kept < n:
				kept++

			default:
				drop[i] = true
				drops++
				more++
			}

			seen[key] = true
		}

		if more > 0 {
			counts = append(counts, Mark{Pos: position.New(ln, 0), More: more})
		}
	}

	if drops == 0 {
		return marks
	}

	out := make([]Mark, 0, len(marks)-drops+len(counts))

	for i, m := range marks {
		if !drop[i] {
			out = append(out, m)
		}
	}

	slices.SortFunc(counts, func(a, b Mark) int {
		return cmp.Compare(a.Pos.Line, b.Pos.Line)
	})

	return append(out, counts...)
}

// markKey returns a text that two marks of one line share only when one
// repeats the other. The message comes last, so a NUL in it cannot make
// the keys of two different marks equal.
func markKey(m Mark) string {
	return strings.Join([]string{
		strconv.Itoa(m.Pos.Col),
		strconv.Itoa(m.More),
		strconv.FormatBool(m.Warning),
		m.Ranges.String(),
		m.Message,
	}, "\x00")
}

// addOverlay adds o to line i of view, unless the line already holds an
// equal overlay.
func addOverlay(view *line.View, i int, o line.Overlay) {
	if !slices.Contains(view.Overlays(i), o) {
		view.AddLineOverlay(i, o)
	}
}

// addAnnotation adds a to line i of view, unless the line already holds an
// equal annotation.
func addAnnotation(view *line.View, i int, a line.Annotation) {
	if !slices.Contains(view.Annotations(i), a) {
		view.AnnotateLine(i, a)
	}
}

// lineIndex returns a lookup from a line index of lines to the index of
// view that holds that line. The lookup finds the line by identity. It
// reports false for a line index that lines does not hold, and for a line
// that the view does not hold.
func lineIndex(view *line.View, lines line.Lines) func(int) (int, bool) {
	return func(i int) (int, bool) {
		if i < 0 || i >= lines.Len() {
			return 0, false
		}

		return view.Index(lines.Line(i))
	}
}

// Ranges returns the ranges to highlight for a location in lines. When rng
// is not nil, the result is rng with its end cut to the last line of
// lines. A rng that ends before its start becomes the empty range at its
// start. Without rng, the result is the content of tk, the token that a
// path resolved to. When tk is nil too, the result is the content of the
// token at pos.
//
// The parser makes a token for an empty value that the text does not spell
// out, and lines does not hold that token. The ranges of a path to such a
// value are therefore empty. Ranges does not use the token at pos for it,
// because that token is not the value. It can be a comment or the colon
// before the value, for example.
func Ranges(lines line.Lines, rng *position.Range, tk *token.Token, pos position.Position) position.Ranges {
	if rng != nil {
		return position.Ranges{clampRange(lines, *rng)}
	}

	if tk != nil {
		return lines.ContentRanges(tk)
	}

	return lines.ContentRanges(lines.TokenAt(pos))
}

// clampRange returns r with its end cut to lines. A range that runs past
// the last line ends at the end of that line. A range that ends before its
// start, as given or after that cut, becomes the empty range at its start.
// An end at a negative column moves to the start of its line.
func clampRange(lines line.Lines, r position.Range) position.Range {
	if last := lines.Len() - 1; last >= 0 && r.End.Line > last {
		r.End = position.New(last, lines.Line(last).Width())
	}

	if r.End.Compare(r.Start) < 0 {
		return position.NewRange(r.Start, r.Start)
	}

	r.End.Col = max(r.End.Col, 0)

	return r
}

// Cover returns the one range that spans ranges, from the start of the
// first to the end of the last. When ranges is empty, it returns the empty
// range at pos.
func Cover(ranges position.Ranges, pos position.Position) position.Range {
	if len(ranges) == 0 {
		return position.NewRange(pos, pos)
	}

	return position.NewRange(ranges[0].Start, ranges[len(ranges)-1].End)
}
