package line

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"go.jacobcolvin.com/niceyaml/position"
	"go.jacobcolvin.com/niceyaml/style/kind"
)

// Placement says where an [Annotation] sits relative to its [Line].
type Placement int

const (
	// Above places an annotation above its line.
	Above Placement = iota
	// Below places an annotation below its line.
	Below
)

// String returns "above" for [Above], "below" for [Below], and
// "Placement(n)" for any other value n.
func (p Placement) String() string {
	switch p {
	case Above:
		return "above"
	case Below:
		return "below"
	default:
		return "Placement(" + strconv.Itoa(int(p)) + ")"
	}
}

// Flag categorizes a [Line] for rendering.
type Flag int

const (
	// FlagDefault is the default category for normal lines.
	FlagDefault Flag = iota
	// FlagInserted marks a line that a diff inserted. Its [Flag.Marker] is
	// "+".
	FlagInserted
	// FlagDeleted marks a line that a diff deleted. Its [Flag.Marker] is
	// "-".
	FlagDeleted
)

// Marker returns the diff marker of the flag: "+" for [FlagInserted], "-"
// for [FlagDeleted], and " " for [FlagDefault] and any other value. Every
// marker is one cell wide, so a gutter that holds it keeps one width on
// every row. [View.String] and the printer mark a flagged line with it.
func (f Flag) Marker() string {
	switch f {
	case FlagInserted:
		return "+"
	case FlagDeleted:
		return "-"
	case FlagDefault:
	}

	return " "
}

// String returns "default" for [FlagDefault], "inserted" for
// [FlagInserted], "deleted" for [FlagDeleted], and "Flag(n)" for any other
// value n.
func (f Flag) String() string {
	switch f {
	case FlagDefault:
		return "default"
	case FlagInserted:
		return "inserted"
	case FlagDeleted:
		return "deleted"
	default:
		return "Flag(" + strconv.Itoa(int(f)) + ")"
	}
}

// MaxColPastEnd is the largest number of columns past the end of the
// content of a line at which a renderer starts an [Annotation].
// [View.String] and the printer start an annotation at this bound when its
// [Annotation.Cols] start further out. The bound limits the padding for a
// column such as [math.MaxInt]. [Annotation.String] and
// [Annotations.String] do not know the content of the line, so they pad by
// at most this many spaces.
const MaxColPastEnd = 1024

// annotationCol returns the column at which a renderer starts an
// annotation when its column is col and the content is width columns wide.
// The result lies between column 0 and [MaxColPastEnd] columns past the
// end of the content, inclusive.
func annotationCol(col, width int) int {
	return min(max(0, col), width+MaxColPastEnd)
}

// Annotation represents extra content around a [Line].
//
// An annotation adds comments or notes to the rendered output, outside the
// token stream. Kind names the style that the printer renders the
// annotation with, as [Overlay.Kind] does for an overlay. For example, an
// error message below a line renders in [kind.TextError], and a hunk
// header above one renders in [kind.UIHunkHeader]. The zero [kind.Kind]
// renders as [kind.UIAnnotation].
//
// Cols names the columns of the line that the annotation labels. Below the
// line, a renderer draws a caret under each cell of those columns, so a
// rune that takes two cells gets two carets. The content follows the
// carets, so it sits beside the run that it labels. A span that does not
// cover any column of the content, such as an empty one, marks the one
// column at its start. An annotation without content draws its carets
// alone. Above the line, the content starts at the first column of Cols,
// without carets.
//
// An annotation of kind [kind.UISeparator] or [kind.UIHunkHeader] labels
// the lines that a view holds and not a column of its line. The "..."
// above a gap and the header above a diff hunk are such annotations, and
// [Annotation.Marks] reports false for them. Below the line, a renderer
// draws the content of such an annotation on a row after the caret rows,
// from the first column and without carets.
//
// [View.Clip] does not center a window on such an annotation.
// [View.Hunks], [go.jacobcolvin.com/niceyaml/diff.Result.HunksOf], and
// [go.jacobcolvin.com/niceyaml/diff.Result.PaneHunksOf] do not form a hunk
// around it. Each of the hunk methods drops the ones above a line before
// it adds its own. So a separator or a header never states a gap or a
// count that the result does not have.
//
// To make a mark of your own look like a separator, give it a child of
// [kind.UISeparator], such as kind.UISeparator.Child("mark"). The child
// takes the style of the separator when the styles do not set the child.
//
// Add annotations to a [View] with [View.Annotate], which sets Cols from a
// [position.Range], or with [View.AnnotateLine], which keeps Cols as
// given.
type Annotation struct {
	Content   string
	Kind      kind.Kind
	Placement Placement
	// Cols counts columns from 0 and is half-open. A column is a rune of
	// the content, not a terminal cell. The zero span labels column 0. A
	// renderer that pads an annotation row to a column measures the cells
	// before it with
	// [go.jacobcolvin.com/niceyaml/printer.AnnotationContext.ColWidth].
	// Like the printer, that method stops at [MaxColPastEnd] columns past
	// the end. [go.jacobcolvin.com/niceyaml/printer.DefaultAnnotation]
	// draws a caret for each cell of the columns, as [View.String] does.
	Cols position.Span
}

// String returns the annotation content padded to the start of
// [Annotation.Cols]. It does not know the content of the line, so the
// padding stops at [MaxColPastEnd] spaces. String returns the empty string
// for an annotation without content.
func (a Annotation) String() string {
	if a.Content == "" {
		return ""
	}

	padding := strings.Repeat(" ", annotationCol(a.Cols.Start, 0))

	return padding + a.Content
}

// RenderKind returns the kind that the annotation renders in: its
// [Annotation.Kind], or [kind.UIAnnotation] for the zero [kind.Kind].
func (a Annotation) RenderKind() kind.Kind {
	if a.Kind == "" {
		return kind.UIAnnotation
	}

	return a.Kind
}

// Marks reports whether the annotation marks its line. It reports false
// for the kinds that label the lines that a view holds, [kind.UISeparator]
// and [kind.UIHunkHeader]. It reports true for every other kind, the zero
// [kind.Kind] included. A marked line carries a [Flag] other than
// [FlagDefault], an [Overlay], or an annotation for which Marks reports
// true. [View.Hunks] picks such lines with this test:
//
//	marked := view.Flag(i) != line.FlagDefault || len(view.Overlays(i)) > 0 ||
//		slices.ContainsFunc(view.Annotations(i), line.Annotation.Marks)
func (a Annotation) Marks() bool {
	return a.Kind != kind.UISeparator && a.Kind != kind.UIHunkHeader
}

// Annotations is a slice of [Annotation] values with helper methods.
type Annotations []Annotation

// Filter returns the annotations with the given [Placement].
func (a Annotations) Filter(p Placement) Annotations {
	var result Annotations

	for _, ann := range a {
		if ann.Placement == p {
			result = append(result, ann)
		}
	}

	return result
}

// Groups returns the annotations at placement p in groups, one for each
// kind that they render in, as [Annotation.RenderKind] reports it. The
// groups come in the order that a renderer draws them, and the annotations
// of a group keep their order. Each annotation keeps its Kind as given, so
// the [kind.UIAnnotation] group can mix annotations of the zero
// [kind.Kind] with ones of that kind.
//
// Below a line, the group of [kind.TextError] comes first, then the group
// of [kind.TextWarn], then the other groups in the order that their kinds
// first appear. The groups of [kind.UISeparator] and [kind.UIHunkHeader]
// come last, because their rows follow the caret rows. When a line has
// both, they too come in the order that their kinds first appear. At any
// other placement, such as [Above], every group comes in that order.
//
// [View.String] and the printer draw each group as rows of its own in this
// order. A custom renderer that ranges over Groups thus draws the rows of
// a line in the same order.
func (a Annotations) Groups(p Placement) []Annotations {
	var (
		groups []Annotations
		index  = make(map[kind.Kind]int)
	)

	for _, ann := range a {
		if ann.Placement != p {
			continue
		}

		k := ann.RenderKind()

		i, ok := index[k]
		if !ok {
			i = len(groups)
			index[k] = i

			groups = append(groups, nil)
		}

		groups[i] = append(groups[i], ann)
	}

	// The rows below a line come in order of severity, errors first, and
	// the rows that label the line come after the caret rows.
	if p == Below {
		slices.SortStableFunc(groups, func(x, y Annotations) int {
			return cmp.Compare(severity(x[0].RenderKind()), severity(y[0].RenderKind()))
		})
	}

	return groups
}

// severity returns the sort key of the group of annotations below a line
// that renders in k. The key is 0 for errors, 1 for warnings, 3 for the
// kinds that label the line, and 2 for every other kind.
func severity(k kind.Kind) int {
	switch k {
	case kind.TextError:
		return 0
	case kind.TextWarn:
		return 1
	case kind.UISeparator, kind.UIHunkHeader:
		return 3
	default:
		return 2
	}
}

// Start returns the first column that any of the annotations starts at, or
// 0 when the slice is empty. That column is the smallest start of their
// [Annotation.Cols].
func (a Annotations) Start() int {
	if len(a) == 0 {
		return 0
	}

	col := a[0].Cols.Start
	for _, v := range a[1:] {
		col = min(col, v.Cols.Start)
	}

	return col
}

// WithContent returns a new [Annotations] that holds the annotations that
// have content, sorted by the column that each starts at. Annotations that
// start at the same column keep their original order. An annotation
// without content does not render any text, so its column must not lower
// the result of [Annotations.Start]. Callers that pad to a column or join
// contents filter with WithContent first. The joined messages then read in
// the order of the columns that they mark.
func (a Annotations) WithContent() Annotations {
	var result Annotations

	for _, ann := range a {
		if ann.Content != "" {
			result = append(result, ann)
		}
	}

	slices.SortStableFunc(result, func(x, y Annotation) int {
		return cmp.Compare(x.Cols.Start, y.Cols.Start)
	})

	return result
}

// Contents returns the content of each annotation.
func (a Annotations) Contents() []string {
	contents := make([]string, len(a))

	for i, v := range a {
		contents[i] = v.Content
	}

	return contents
}

// String returns the combined annotation content for debugging. It joins
// the annotations with "; " in column order, as [Annotations.WithContent]
// sorts them. The result starts at the first column that an annotation
// with content starts at, and the padding stops at [MaxColPastEnd] spaces,
// as in [Annotation.String]. Annotations without content do not add any
// text. For a set without content, String returns the empty string, as
// [Annotation.String] does for a single such annotation.
func (a Annotations) String() string {
	kept := a.WithContent()
	if len(kept) == 0 {
		return ""
	}

	padding := strings.Repeat(" ", annotationCol(kept.Start(), 0))

	return padding + strings.Join(kept.Contents(), "; ")
}

// Overlay represents a styled column range within a single [Line].
//
// Overlays apply visual styles, such as highlighting and coloring, to
// specific portions of a line. Kind names the style that the printer
// renders the columns with, as its
// [go.jacobcolvin.com/niceyaml/style.Styles] resolves it. An overlay does
// not draw a caret, so a range shows in plain output only when an
// [Annotation] labels the same columns. [View.Annotate] labels the range
// that [View.AddOverlay] takes, on every line that the range covers.
//
// Add overlays to a [View] with [View.AddOverlay], [View.BlendOverlay], or
// [View.AddLineOverlay].
type Overlay struct {
	Kind kind.Kind
	Cols position.Span
	// Blend mixes the overlay style with the style underneath it instead
	// of replacing it, so a highlight keeps the token or diff color that
	// it covers.
	Blend bool
}

// Overlays is a slice of [Overlay] values for a single [Line].
type Overlays []Overlay
