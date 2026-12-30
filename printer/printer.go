package printer

import (
	"fmt"
	"image/color"
	"iter"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"go.jacobcolvin.com/niceyaml/escape"
	"go.jacobcolvin.com/niceyaml/internal/caret"
	"go.jacobcolvin.com/niceyaml/internal/cellcut"
	"go.jacobcolvin.com/niceyaml/internal/cells"
	"go.jacobcolvin.com/niceyaml/internal/colors"
	"go.jacobcolvin.com/niceyaml/internal/nilness"
	"go.jacobcolvin.com/niceyaml/line"
	"go.jacobcolvin.com/niceyaml/position"
	"go.jacobcolvin.com/niceyaml/style"
	"go.jacobcolvin.com/niceyaml/style/kind"
)

// breakpoints are the characters other than a space that the wrap breaks
// after. The wrap keeps each with the word before it.
const breakpoints = "/-"

// wrapOnCharacters are the characters the wrap breaks on.
const wrapOnCharacters = " " + breakpoints

// Printer prints YAML with syntax highlighting for terminal output.
//
// It accepts a [line.View], such as the view of a [niceyaml.Source], and
// renders its YAML tokens as styled terminal output with [lipgloss.Style]
// values. Options customize its gutters, annotations, styled overlays, and
// word wrapping, and the package documentation covers each of them.
//
// A Printer is immutable after construction and safe for concurrent use.
// Every setting is an [Option]. To change one on an existing Printer,
// derive a copy with [Printer.With]:
//
//	narrow := p.With(printer.WithWrapWidth(40))
//
// Create instances with [New].
//
// # Rendering
//
// Use [Printer.Print] to render every line of a view. To render part of a
// document, such as the lines around an error or the hunks of a diff,
// print the view [line.View.Slice] returns. Its lines keep their numbers:
//
//	p.Print(view)                       // All lines.
//	p.Print(view.Slice(span1, span2))   // The lines of two spans.
//
// [Printer.PrintSideBySide] renders two views as panes beside each other,
// such as the two revisions of a side-by-side diff.
//
// A viewer that scrolls the output or maps a pointer to it needs rows and
// their geometry, not one string. [Printer.Render] returns the rows of a
// view with the [Layout] that measures them, and
// [Printer.RenderSideBySide] returns the same for two panes.
//
// The output holds 24-bit color escape sequences whatever the destination
// supports. The package documentation covers the functions that fit them
// to a terminal, a pipe, or a file.
//
// # Errors
//
// [Printer.PrintError] renders any error as a tree, with a connector in
// front of each error below another. It adds the source excerpt of every
// [niceyaml.SourceError] in the error. It draws both with the printer's
// styles and width, and it cuts each excerpt as the
// [niceyaml.ExcerptOption] values it receives set. A program configures
// one printer with its terminal width and theme and prints its errors
// through it.
type Printer struct {
	config
}

// New creates a new [*Printer]. By default it uses the dark palette of
// [style.Default], the gutter from [DefaultGutter], [DefaultAnnotation],
// and an empty container style. So each row of the output is as wide as
// its content. [WithContainerWidth] pins a width instead. [WithStyles]
// covers the styles for a light terminal.
func New(opts ...Option) *Printer {
	p := &Printer{
		styles:         style.Default(true),
		gutter:         defaultGutter,
		annotationFunc: DefaultAnnotation,
		blends:         newBlendCache(),
	}

	p.apply(opts)

	return p
}

// With returns a copy of the [Printer] with the given options applied.
// With does not change the receiver, so callers can specialize a shared
// Printer per call:
//
//	wrapped := p.With(printer.WithWrapWidth(80))
//
// The copy shares the receiver's cache of blended styles unless
// [WithStyles] is among the options. The cache is safe for concurrent use.
func (p *Printer) With(opts ...Option) *Printer {
	c := *p
	c.apply(opts)

	return &c
}

// apply runs opts and then derives the container style from the frame of
// [WithContainerStyle], the box of [WithBox], and the styles they leave.
// The box thus follows a [WithStyles] on either side of it, and the
// options compose in any order.
func (p *Printer) apply(opts []Option) {
	for _, opt := range opts {
		opt(&p.config)
	}

	container := p.frameStyle
	if p.box {
		container = boxStyle(container, p.styles.Style(kind.Text))
	}

	p.style = containerFrame(container)
}

// boxStyle returns frame filled as the box of [WithBox] fills it. The
// properties that frame sets win, and text fills the rest, apart from the
// margins and the padding. The box adds one cell to the right padding of
// frame. The background of text fills the area inside the margins, and it
// leaves the margins as frame colors them.
//
//nolint:gocritic // hugeParam: Copying.
func boxStyle(frame, text lipgloss.Style) lipgloss.Style {
	// Inherit also copies a background into the margins, so the background
	// of text joins after it.
	box := frame.Inherit(text.UnsetBackground()).
		PaddingRight(frame.GetPaddingRight() + 1)

	if bg := text.GetBackground(); isNoColor(frame.GetBackground()) && !isNoColor(bg) {
		box = box.Background(bg)
	}

	return box
}

// isNoColor reports whether c is the [lipgloss.NoColor] that a style
// returns for a color it does not set.
func isNoColor(c color.Color) bool {
	_, ok := c.(lipgloss.NoColor)

	return ok
}

// containerFrame returns s without the properties that size, align, or
// rewrite the rows it wraps. It drops the width, the height, the maximum
// width and height, the alignment, Inline, the transform, and the string
// that [lipgloss.Style.SetString] sets. It keeps every other property of
// s. Those properties do not change the rows of the output, so each row of
// a [Layout] prints as one row of [Printer.Print].
//
//nolint:gocritic // hugeParam: Copying.
func containerFrame(s lipgloss.Style) lipgloss.Style {
	return s.
		UnsetWidth().
		UnsetHeight().
		UnsetMaxWidth().
		UnsetMaxHeight().
		UnsetAlign().
		UnsetInline().
		UnsetTransform().
		UnsetString()
}

// Option configures a [Printer].
//
// Available options:
//   - [WithStyles]
//   - [WithBox]
//   - [WithContainerStyle]
//   - [WithContainerWidth]
//   - [WithGutter]
//   - [WithAnnotation]
//   - [WithWrapWidth]
//   - [WithMaxNumber]
//   - [WithFlagBlend]
//   - [WithTabWidth]
type Option func(*config)

// config holds the settings an [Option] configures, and the cache of
// blended styles that [WithStyles] replaces. An option takes it in place
// of the [Printer] that embeds it, so only [New] and [Printer.With] can
// apply one.
type config struct {
	styles style.Styler
	// The style WithContainerStyle sets, as the caller passed it.
	frameStyle lipgloss.Style
	// The container style apply derives from the frame, the box, and the
	// styles.
	style          lipgloss.Style
	gutter         Gutter
	annotationFunc AnnotationFunc
	// The cache of blended styles, keyed by the kinds that produce them.
	// WithStyles replaces it, because the kinds then resolve to other
	// styles.
	blends         *blendCache
	wrap           int
	containerWidth int
	maxNumber      int
	// The distance between two tab stops of the content, as WithTabWidth
	// sets it, or 0 for the picture of a tab.
	tabWidth int
	// Whether apply fills the container with the kind.Text style, as
	// WithBox sets it.
	box bool
	// Whether a flagged line keeps the kind of each segment and tints it
	// with the diff kind of the flag, as WithFlagBlend sets it.
	flagBlend bool
}

// GutterContext describes the current row for gutter rendering. The
// printer passes it to [Gutter.Render], and the gutter renders its text
// for the row from it.
//
// Index, Number, and Flag describe the line the row belongs to. MaxNumber
// is the number the gutter sizes its line number column for. It is the
// larger of the view's largest line number and the one [WithMaxNumber]
// sets, so every row of the view lines up. Annotation marks a row that
// holds one of the line's annotations rather than its content. The
// built-in gutters leave the line number and the diff marker off such a
// row.
//
// Soft marks a row that continues the one above it. On a content row, Soft
// marks a wrapped continuation of the line. On an annotation row, Soft
// marks every row after the first in its block. A block holds the
// annotation rows of a line at one placement beside one wrapped row of its
// content. The soft rows include the first row of a later [AnnotationRow]
// and a row that starts at a newline in its Text. A gutter that draws a
// wrap marker only beside wrapped content checks Annotation before Soft.
type GutterContext struct {
	Styles     style.Styler
	Index      int
	Number     int
	MaxNumber  int
	Flag       line.Flag
	Soft       bool
	Annotation bool
}

// styler returns the styles a gutter renders with. It returns the styles
// the context carries, or the dark palette of [style.Default] when the
// context carries nil or a nil pointer. A gutter called with a zero
// context thus renders rather than panics.
func (c GutterContext) styler() style.Styler {
	if nilness.IsNil(c.Styles) {
		return style.Default(true)
	}

	return c.Styles
}

// Gutter renders the left edge of each row. The printer asks it for the
// width of the gutter once per view and budgets word wrapping and
// [Layout.GutterWidth] from that width. The printer renders every row's
// gutter at that width. It pads narrower text with spaces in [kind.Text]
// and cuts wider text. The content of every row thus starts in the same
// column, whatever the gutter renders for the row.
//
// The gutter takes one row. When its text holds a newline, as text in a
// style with a margin or a border does, the printer keeps only the first
// row.
//
// Because the printer pads narrower text, a gutter can show a marker on
// some rows and nothing on others. Such a gutter declares the width of the
// marker. [FixedGutter] builds one from a width and a function:
//
//	marker := printer.FixedGutter(2, func(ctx printer.GutterContext) string {
//		if ctx.Flag == line.FlagInserted {
//			return "+ "
//		}
//
//		return ""
//	})
//	p := printer.New(printer.WithGutter(marker))
//
// [DefaultGutter], [DiffGutter], [LineNumberGutter], and [NoGutter] return
// ready-made gutters. [FixedGutter] and [GutterFunc] adapt a function.
// [WithGutter] sets the gutter a printer uses.
type Gutter interface {
	// Width returns the width in cells of the gutter on every row of a
	// view. The context holds the styles the gutter renders with. Both
	// Number and MaxNumber hold the number the gutter sizes for, the
	// larger of the view's largest line number and the one [WithMaxNumber]
	// sets. The printer leaves every other field zero, because the width
	// must not depend on the row.
	Width(ctx GutterContext) int
	// Render returns the gutter text for a row. The printer keeps its
	// first row and pads or cuts that row to Width.
	Render(ctx GutterContext) string
}

// GutterFunc adapts a function to the [Gutter] interface. It fits a
// function whose width follows the largest line number and the styles
// alone, such as a custom line number format. Its width is the width of
// what the function renders for the context [Gutter.Width] receives. That
// context holds the default flag and index, with Soft and Annotation
// false. The printer pads or cuts every row to that width. So a function
// that renders a marker only for some flags, indexes, or rows loses the
// marker. Use [FixedGutter] for a function whose text varies with the
// flag, the index, Soft, or Annotation.
//
//	p := printer.New(printer.WithGutter(printer.GutterFunc(func(ctx printer.GutterContext) string {
//		return fmt.Sprintf("%*d ", len(strconv.Itoa(ctx.MaxNumber)), ctx.Number)
//	})))
type GutterFunc func(GutterContext) string

// Width implements [Gutter] by measuring what f renders for ctx.
func (f GutterFunc) Width(ctx GutterContext) int {
	return lipgloss.Width(f(ctx))
}

// Render implements [Gutter].
func (f GutterFunc) Render(ctx GutterContext) string {
	return f(ctx)
}

// FixedGutter returns a [Gutter] that takes width cells on every row and
// renders fn for each row. The printer pads or cuts what fn renders to
// width, so fn can render a marker on some rows and nothing on others. A
// negative width counts as zero. A nil fn renders nothing, so the gutter
// is a blank column of width cells.
//
// A gutter that shows line numbers takes [GutterFunc] instead, because the
// width of the largest number depends on the view.
func FixedGutter(width int, fn func(GutterContext) string) Gutter {
	return fixedGutter{width: max(0, width), fn: fn}
}

// fixedGutter is the [Gutter] behind [FixedGutter].
type fixedGutter struct {
	fn    func(GutterContext) string
	width int
}

// Width implements [Gutter].
func (g fixedGutter) Width(GutterContext) int {
	return g.width
}

// Render implements [Gutter].
func (g fixedGutter) Render(ctx GutterContext) string {
	if g.fn == nil {
		return ""
	}

	return g.fn(ctx)
}

// AnnotationContext is what the printer passes to an [AnnotationFunc] for
// the annotations of one line and placement that render in one kind, as
// [line.Annotation.RenderKind] reports it. Each annotation keeps its Kind
// as given, so a context for [kind.UIAnnotation] can hold annotations of
// the zero [kind.Kind] alongside ones of that kind. The func returns the
// [AnnotationRow] values for them, and the printer pads, escapes, wraps,
// and styles each one.
//
// Every column the context holds counts runes of Content. Content,
// Overlays, and Annotations come from the [line.Row] that [line.View.Row]
// returns for the line. For a line the view clips, as a view from
// [line.View.Clip] does, Content is the text of the row. Overlays,
// Annotations, RowStarts, and RowEnds then hold the columns of that row. A
// func thus marks a clipped line as it marks any other.
type AnnotationContext struct {
	// Content is the text of the annotated line, without its line ending.
	// Annotation columns count runes of this text. The display width of
	// the text before a column gives the padding that puts a marker under
	// it. The text of a clipped line is [line.Row.Content]: the windows
	// [line.View.Windows] returns, with "..." in place of each run of
	// columns that the windows leave out.
	Content string

	// Overlays are the overlays of the annotated line, the styles its
	// columns render in. [DefaultAnnotation] does not read the overlays. A
	// func can read them to match the colors of the line. Each context
	// holds a copy, so the func can change it without changing the view.
	Overlays line.Overlays

	// RowStarts holds the column of Content at which each row of the line
	// begins after the printer wraps it, in row order. A func that marks
	// columns can thus return a row for each wrapped row it marks. The
	// first row begins after any leading spaces the wrap drops, so it can
	// begin past column 0. RowStarts holds the single column 0 when the
	// line fits one row as it is, and a nil RowStarts means the same. Each
	// context holds a copy.
	RowStarts []int

	// RowEnds holds the column of Content after the last rune each row of
	// the line shows when the printer wraps it, one for each entry of
	// RowStarts. A row thus ends before the spaces the wrap drops at its
	// break or at the end of the line. When RowEnds is nil, each row ends
	// where the next begins, less the spaces the wrap drops before that
	// start. The last row then ends at the end of Content. Each context
	// holds a copy.
	RowEnds []int

	// Annotations are the annotations the func renders, each with the
	// columns of Content it labels in [line.Annotation.Cols].
	Annotations line.Annotations
	Placement   line.Placement

	// TabWidth is the tab width of the printer, as [WithTabWidth] sets it.
	// A tab in Content takes the cells up to the next multiple of
	// TabWidth, counted from the start of Content. A TabWidth of 0
	// measures each tab as its one-cell picture.
	// [AnnotationContext.ColWidth] and [DefaultAnnotation] measure with
	// it.
	TabWidth int
}

// ColWidth returns the display width of the first col runes of
// ctx.Content, plus one cell for every column past the end of the content.
// A marker padded by that width lands under the rune at col, whatever the
// width of the runes before it. On a line that fits one row, the printer
// pads an [AnnotationRow] whose Col is col by that width. On a wrapped
// line, the printer measures the padding from the start of the wrapped row
// that holds Col instead, as the AnnotationRow doc describes. Like the
// printer, ColWidth stops at [line.MaxColPastEnd] columns past the end, so
// a stray column such as [math.MaxInt] pads a bounded row. It measures by
// the rules of [ColWidth], except that a tab takes the cells that
// [AnnotationContext.TabWidth] gives it.
func (ctx AnnotationContext) ColWidth(col int) int {
	return cells.NewRow(ctx.Content, cells.Tabs{Width: ctx.TabWidth}).Width(annotationCol(ctx.Content, col))
}

// annotationCol returns the column the printer starts an [AnnotationRow]
// at when its Col is col and the row sits beside content. The column lies
// between 0 and [line.MaxColPastEnd] columns past the end of the content,
// inclusive.
func annotationCol(content string, col int) int {
	return min(max(0, col), utf8.RuneCountInString(content)+line.MaxColPastEnd)
}

// ColWidth returns the display width of the first col runes of content,
// plus one cell for every column past the end of the content. The content
// is the text of a line without its line ending.
//
// The width is that of the row the printer renders. In that row, each
// control character and each bidirectional embedding, override, or isolate
// shows as the one-cell rune that
// [go.jacobcolvin.com/niceyaml/escape.Control] draws for it. A grapheme
// cluster, such as a letter with a combining mark or an emoji ZWJ
// sequence, takes its display width once. A column inside a cluster does
// not have a cell of its own, so it measures up to the start of its
// cluster.
//
// ColWidth measures the content alone. A viewer that scrolls horizontally
// asks [Layout.CellOf] for the cell of a column instead, because that
// method also counts the cells a style's transform adds. ColWidth does not
// know the tab width of a printer, so it measures each tab as its picture
// whatever [WithTabWidth] sets. [AnnotationContext.ColWidth] measures with
// the tab width of the printer that calls the func.
func ColWidth(content string, col int) int {
	return cells.NewRow(content, cells.Tabs{}).Width(col)
}

// Cut returns cells left through right-1 of row, or "" when right is at or
// before left. A negative left counts as 0. The row is one row of what
// [Printer.Print] returns, with the escape sequences of its styles. Cut
// counts the cells of the row as [Layout.CellOf] and [Layout.GutterWidth]
// do, so cell left+k of the row is cell k of the result. A viewer that
// scrolls horizontally thus cuts each row to its window from the cells
// those methods return. Every rune in the window keeps the cell the layout
// gives it.
//
// A grapheme cluster that straddles either edge, such as a wide rune that
// the window shows half of, becomes a space for each of its cells inside
// the window. The spaces take the place of the cluster, so they keep its
// style, such as the background of a search highlight. [Layout.PositionAt]
// gives the column of that cluster for each of them. A zero-width cluster
// at cell right falls outside the result. A keycap takes two cells here,
// but [ansi.Cut] counts one for its ASCII base. Cut keeps every escape
// sequence, so a style the row opens still closes. The result spans
// right-left cells when the row reaches cell right, and fewer when the row
// ends before it. [Printer.Pad] pads such a result to the window.
func Cut(row string, left, right int) string {
	return cellcut.Cut(row, left, right)
}

// CutWidth returns what [Cut] returns along with its width in cells. Like
// Cut, it counts a negative left as 0. The width is right-left when the
// row reaches cell right, and the cells the row has past left otherwise. A
// viewer that pads the cut to its window pads right-left less that width.
func CutWidth(row string, left, right int) (string, int) {
	return cellcut.CutWidth(row, left, right)
}

// AnnotationRow is a row an [AnnotationFunc] renders for the annotations
// of one line and placement that render in one kind, as
// [line.Annotation.RenderKind] reports it. One [kind.UIAnnotation] row can
// thus hold annotations of the zero [kind.Kind] alongside ones of that
// kind.
//
// The printer pads the row to Col as [AnnotationContext.ColWidth] measures
// it, and it writes Marker, then Text. It styles the row in the kind the
// annotations render in. The func thus decides what the row says and where
// it starts, and the printer decides how it looks.
//
// When the content wraps, the printer writes the row beside the wrapped
// row that holds Col, above it for [line.Above] and below it for
// [line.Below]. It measures the padding from the start of that wrapped
// row, so the row starts in the cell Col takes on it.
type AnnotationRow struct {
	// Marker is the text between the padding and Text on the first row,
	// such as the carets and the space [DefaultAnnotation] puts before the
	// text of a [line.Below] annotation. The printer keeps the Marker
	// whole on one row, even when it runs past the width. A func that
	// marks columns thus puts the marks in the Marker, as
	// [DefaultAnnotation] does with its carets.
	//
	// When Text wraps, its continuation rows indent past the Marker, so
	// they align under the start of Text. When the column leaves Text less
	// room than its widest word, the Marker keeps its column on a row of
	// its own. Text then moves to the rows below under a smaller indent.
	// That indent leaves Text 20 cells, or its widest word when that is
	// wider, and shrinks to zero when the printer width has less room.
	Marker string

	// Text is the body of the row. A newline in it starts a new row. Every
	// other control character renders as
	// [go.jacobcolvin.com/niceyaml/escape.Control] draws it, so an escape
	// sequence in a message shows as text rather than styling the output.
	Text string

	// Kind is the kind the row renders in, in place of the kind its
	// annotations render in. The zero Kind keeps the kind of the
	// annotations.
	Kind kind.Kind

	// Col is the column of the content the row starts under, in runes of
	// [AnnotationContext.Content]. A negative Col starts at column zero. A
	// Col more than [line.MaxColPastEnd] columns past the end of the
	// content starts that many columns past it.
	Col int
}

// AnnotationFunc renders the annotations an [AnnotationContext] holds as
// [AnnotationRow] values, in the order the printer writes them. A func
// that returns zero rows leaves the annotations out of the output. A func
// that describes the annotations returns one row. The printer writes each
// row beside one wrapped row. A func that marks columns of a wrapped line
// thus returns a row for each wrapped row it marks, as [DefaultAnnotation]
// does.
//
// The printer pads, escapes, wraps, and styles each row, so a func returns
// the text of each row and the column it starts under:
//
//	func(ctx printer.AnnotationContext) []printer.AnnotationRow {
//		kept := ctx.Annotations.WithContent()
//		if len(kept) == 0 {
//			return nil
//		}
//
//		return []printer.AnnotationRow{{
//			Col:    kept.Start(),
//			Marker: "-> ",
//			Text:   strings.Join(kept.Contents(), " | "),
//		}}
//	}
type AnnotationFunc func(AnnotationContext) []AnnotationRow

// NoAnnotation is an [AnnotationFunc] that renders nothing, so the printer
// leaves annotations out of the output.
func NoAnnotation(AnnotationContext) []AnnotationRow {
	return nil
}

// DefaultAnnotation is the [AnnotationFunc] [New] uses. Annotations with
// empty content do not add text.
//
// Above the line, it joins the contents of the annotations with "; " in
// column order, as [line.Annotations.WithContent] sorts them. The row
// starts at the first column they start at, which [line.Annotations.Start]
// reports. Annotations without content do not render above the line.
// [line.Annotation.String] also returns "" for them.
//
// Below the line, each run of columns that the annotations label in their
// [line.Annotation.Cols] gets a row of its own. A marked range thus shows
// its extent without color. The row holds a caret under each cell that the
// columns of the run take. A rune two cells wide thus gets two carets, and
// a combining mark gets none of its own. The contents of its annotations
// follow the carets after a space. Annotations that label the same columns
// share a row, with their contents joined with "; ". An annotation without
// content gets its carets alone.
//
// A run that does not cover a column of the content, such as an empty one,
// marks the one column at its start. It gets a caret under each cell of
// the rune there, so an empty run on a rune two cells wide gets two
// carets. A column past the end of the content gets one caret.
//
// The rows below the line come in the order their runs start, and runs
// that start at the same column come shorter first. [line.View.String]
// arranges the rows below a line the same way. DefaultAnnotation does not
// read the overlays, so the overlays of the line do not get carets.
//
// When the line wraps, a run gets a caret row beside each wrapped row that
// shows some of its columns. The contents follow the carets beside the
// wrapped row that holds the start of the run. That wrapped row might not
// show any column of the run, as when the run starts on a space the wrap
// drops. The contents then follow a single caret at the start of the run.
// A tab that [AnnotationContext.TabWidth] draws as spaces counts as such a
// space. Apart from that single caret, a space the wrap drops, at a break
// or at the end of the line, does not get a caret.
//
// An annotation of kind [kind.UISeparator] or [kind.UIHunkHeader] labels
// its line and not a column of it, as [line.Annotation] describes. Below
// the line, each of those kinds gets one row without carets. The row holds
// the contents of its annotations joined with "; ". It starts at the first
// column of the last wrapped row of the line, so it follows every caret
// row of the line. The row that counts the problems an error excerpt does
// not mark on a line, such as "and 5 more on this line", is such an
// annotation.
//
// Every control character in an annotation renders as
// [go.jacobcolvin.com/niceyaml/escape.Control] draws it, so a newline does
// not start a row. A tab in the content takes the cells that
// [AnnotationContext.TabWidth] gives it, so the carets under it and after
// it sit under their columns.
//
// Every row DefaultAnnotation returns starts at a column between 0 and
// [line.MaxColPastEnd] columns past the end of the content, inclusive,
// where the printer starts any row. A renderer that calls
// DefaultAnnotation itself pads each row by [AnnotationContext.ColWidth]
// of its Col and does not need a bound of its own.
func DefaultAnnotation(ctx AnnotationContext) []AnnotationRow {
	if ctx.Placement != line.Below {
		// Filter the annotations rather than their contents, so the column
		// comes from the ones that remain.
		kept := ctx.Annotations.WithContent()
		if len(kept) == 0 {
			return nil
		}

		return []AnnotationRow{{
			Col:  annotationCol(ctx.Content, kept.Start()),
			Text: escape.Control(strings.Join(kept.Contents(), "; ")),
		}}
	}

	if labelsLine(ctx.Annotations) {
		kept := ctx.Annotations.WithContent()
		if len(kept) == 0 {
			return nil
		}

		// The printer writes a row beside the wrapped row that holds its
		// column. So the start of the last wrapped row puts the text below
		// the whole line.
		col := 0
		if n := len(ctx.RowStarts); n > 0 {
			col = ctx.RowStarts[n-1]
		}

		return []AnnotationRow{{
			Col:  annotationCol(ctx.Content, col),
			Text: escape.Control(strings.Join(kept.Contents(), "; ")),
		}}
	}

	labels := make([]caret.Label, 0, len(ctx.Annotations))

	for _, a := range ctx.Annotations {
		cols := a.Cols
		cols.Start = annotationCol(ctx.Content, cols.Start)

		labels = append(labels, caret.Label{Text: a.Content, Cols: cols})
	}

	caretRows := caret.Rows(ctx.Content, ctx.TabWidth, labels, wrappedRows(ctx))
	if len(caretRows) == 0 {
		return nil
	}

	rows := make([]AnnotationRow, 0, len(caretRows))

	for _, r := range caretRows {
		rows = append(rows, AnnotationRow{Col: r.Col, Marker: r.Marker, Text: r.Text})
	}

	return rows
}

// labelsLine reports whether anns, the annotations of one kind, label
// their line and not a column of it. Annotations that do not
// [line.Annotation.Marks] do, as [line.Annotation] describes.
func labelsLine(anns line.Annotations) bool {
	return len(anns) > 0 && !anns[0].Marks()
}

// wrappedRows returns the columns of ctx.Content each wrapped row of the
// line shows, from [AnnotationContext.RowStarts] and
// [AnnotationContext.RowEnds]. A row without an entry in RowEnds ends
// where the next row begins, less the spaces the wrap drops before that
// start. The last such row ends at the end of the content. First,
// wrappedRows escapes the content as the printer shows it. A tab thus
// counts as its picture rather than a space, unless
// [AnnotationContext.TabWidth] draws it as spaces. It returns nil when
// RowStarts is empty. [caret.Rows] reads nil as one row that shows the
// whole line.
func wrappedRows(ctx AnnotationContext) []position.Span {
	if len(ctx.RowStarts) == 0 {
		return nil
	}

	shown := []rune(escapeContent(ctx.Content, ctx.TabWidth))
	rows := make([]position.Span, 0, len(ctx.RowStarts))

	for r, lo := range ctx.RowStarts {
		lo = min(max(0, lo), len(shown))
		hi := len(shown)

		switch {
		case r < len(ctx.RowEnds):
			hi = min(max(lo, ctx.RowEnds[r]), hi)

		case r+1 < len(ctx.RowStarts):
			hi = min(max(lo, ctx.RowStarts[r+1]), hi)

			for hi > lo && isBreakSpace(shown[hi-1]) {
				hi--
			}
		}

		rows = append(rows, position.NewSpan(lo, hi))
	}

	return rows
}

// escapeContent returns content as [escape.Control] draws it, rune for
// rune, but it keeps each tab when tabWidth is positive. The printer draws
// such a tab as spaces, which the wrap drops at a break.
func escapeContent(content string, tabWidth int) string {
	if tabWidth <= 0 {
		return escape.Control(content)
	}

	pieces := strings.Split(content, "\t")
	for i, piece := range pieces {
		pieces[i] = escape.Control(piece)
	}

	return strings.Join(pieces, "\t")
}

// renderLineNumber renders the line number portion of a gutter. The number
// column is at least four cells wide and grows to fit the largest line
// number in the view. Every row of the view thus lines up. A line without
// a number, such as the placeholder a side-by-side diff inserts opposite
// an inserted or deleted line, gets a blank column.
func renderLineNumber(ctx GutterContext) string {
	lineNumStyle := ctx.styler().Style(kind.UILineNumber)

	width := numberWidth(ctx.MaxNumber)

	switch {
	case ctx.Annotation:
		return lineNumStyle.Render(strings.Repeat(" ", width+1))
	case ctx.Soft:
		return lineNumStyle.Render(strings.Repeat(" ", width-1) + "- ")
	case ctx.Number <= 0:
		return lineNumStyle.Render(strings.Repeat(" ", width+1))
	default:
		return lineNumStyle.Render(fmt.Sprintf("%*d ", width, ctx.Number))
	}
}

// renderDiffMarker renders the diff marker portion of a gutter, which is
// the [line.Flag.Marker] of the line. An annotation row does not carry a
// marker, and it renders in [kind.Text] whatever its flag. A soft-wrapped
// continuation row keeps the color of its line but not the marker.
func renderDiffMarker(ctx GutterContext) string {
	k, marker := kind.Text, " "

	if !ctx.Annotation {
		switch ctx.Flag {
		case line.FlagInserted:
			k = kind.GenericInserted
		case line.FlagDeleted:
			k = kind.GenericDeleted
		case line.FlagDefault:
		}

		if !ctx.Soft {
			marker = ctx.Flag.Marker()
		}
	}

	return ctx.styler().Style(k).Render(marker)
}

// numberWidth returns the width of the line number column for a view whose
// largest line number is maxNumber. The width is the larger of four and
// the number of digits in maxNumber.
func numberWidth(maxNumber int) int {
	return max(4, len(strconv.Itoa(maxNumber)))
}

// DefaultGutter returns the [Gutter] [New] uses. It renders the line
// number followed by the diff marker.
func DefaultGutter() Gutter {
	return defaultGutter
}

// DiffGutter returns a [Gutter] that renders only diff markers (" ", "+",
// "-"), styled with [kind.GenericInserted] and [kind.GenericDeleted].
func DiffGutter() Gutter {
	return diffGutter{}
}

// LineNumberGutter returns a [Gutter] that renders only line numbers, in
// [kind.UILineNumber]. Soft-wrapped continuation rows show " - ".
func LineNumberGutter() Gutter {
	return numberGutter{}
}

// NoGutter returns a [Gutter] that renders nothing.
func NoGutter() Gutter {
	return noGutter{}
}

// The gutter behind [DefaultGutter], which [New] and [WithGutter] read
// directly.
var defaultGutter Gutter = numberGutter{marker: true}

// numberGutter is the [Gutter] behind [DefaultGutter] and
// [LineNumberGutter]. It renders the line number column, followed by the
// diff marker when marker is set.
type numberGutter struct {
	marker bool
}

// Width implements [Gutter] by measuring what the gutter renders for ctx,
// as [GutterFunc] does, so it measures with the styles it renders with.
func (g numberGutter) Width(ctx GutterContext) int {
	return lipgloss.Width(g.Render(ctx))
}

// Render implements [Gutter].
func (g numberGutter) Render(ctx GutterContext) string {
	if g.marker {
		return renderLineNumber(ctx) + renderDiffMarker(ctx)
	}

	return renderLineNumber(ctx)
}

// diffGutter is the [Gutter] behind [DiffGutter].
type diffGutter struct{}

// Width implements [Gutter] by measuring what the gutter renders for ctx.
func (g diffGutter) Width(ctx GutterContext) int {
	return lipgloss.Width(g.Render(ctx))
}

// Render implements [Gutter].
func (diffGutter) Render(ctx GutterContext) string {
	return renderDiffMarker(ctx)
}

// noGutter is the [Gutter] behind [NoGutter].
type noGutter struct{}

// Width implements [Gutter].
func (noGutter) Width(GutterContext) int {
	return 0
}

// Render implements [Gutter].
func (noGutter) Render(GutterContext) string {
	return ""
}

// WithContainerStyle is an [Option] that sets the [lipgloss.Style] the
// printer wraps around the whole rendered output. By default the container
// is an empty style, which leaves each row as the printer renders it. A
// container that sets any property the printer keeps, such as a border, a
// background, or bold text, pads every row to the widest one.
//
// The printer owns the size and the alignment of the container. It ignores
// the width, the height, the maximum width and height, the alignment,
// Inline, the transform, and the string that [lipgloss.Style.SetString]
// sets. It draws s with every other property, such as the margins, the
// border, the padding, the colors, and the text attributes. Each row of a
// [Layout] thus prints as one row of [Printer.Print]. Use
// [WithContainerWidth] to pin the width.
//
// The box of [WithBox] fills the frame of s, in either order of the two
// options. To set the theme, which styles the tokens inside, use
// [WithStyles].
//
//nolint:gocritic // hugeParam: Copying.
func WithContainerStyle(s lipgloss.Style) Option {
	return func(c *config) {
		c.frameStyle = s
	}
}

// WithBox is an [Option] that, when enabled, draws the output as a box in
// the [kind.Text] style of the theme. The box adds one cell of right
// padding to the container. Every row reaches the width of the widest row
// plus one cell. When [WithContainerWidth] pins a width, every row reaches
// that width instead. A theme that sets a surface, such as the one from
// [go.jacobcolvin.com/niceyaml/style/theme.Charm], fills the box with that
// color. Use WithBox for a full-screen viewer, where the document shows as
// one block of the theme's background. WithBox(false), the default, turns
// the box off.
//
// The box fills the frame of [WithContainerStyle], so a border surrounds a
// filled box:
//
//	p := printer.New(
//		printer.WithStyles(theme.Charm()),
//		printer.WithBox(true),
//		printer.WithContainerStyle(lipgloss.NewStyle().Border(lipgloss.RoundedBorder())),
//	)
//
// The colors and the other properties that the container style sets win
// over those of [kind.Text]. The background of [kind.Text] does not fill
// the margins. The box takes its style from the styles the printer holds
// after every option applies. It thus follows a [WithStyles] that comes
// before or after it.
func WithBox(enabled bool) Option {
	return func(c *config) {
		c.box = enabled
	}
}

// WithContainerWidth is an [Option] that pins the width of the container
// to n columns. [Printer.Print] pads every row it renders with [kind.Text]
// spaces out to n less the container's horizontal frame. The frame thus
// sits in the same columns whatever the widest row of the view is. A width
// of 0, the default, does not pin a width, so a container such as the box
// of [WithBox] shrinks to the widest row.
//
// The printer pads rows but never cuts them. A row can still run past n.
// An annotation column can push the layout wider than [WithWrapWidth], and
// a style transform can widen a row after it wraps. A viewer that scrolls
// horizontally cuts the rows itself and pads each cut row to its window
// with [Printer.Pad].
//
// Use it for a viewer that renders one window of a document at a time.
// Without a pinned width, a window of short lines draws a narrower
// container than a window of long lines.
func WithContainerWidth(n int) Option {
	return func(c *config) {
		c.containerWidth = max(0, n)
	}
}

// WithStyles is an [Option] that sets the [style.Styler] that styles
// tokens, gutters, and annotations. The styler is typically a theme from
// [go.jacobcolvin.com/niceyaml/style/theme]. A nil s, or one holding a nil
// pointer such as a nil [*style.Styles], selects the dark palette of
// [style.Default].
//
// The printer does not read the terminal, so it cannot tell a light
// background from a dark one. A program that prints on either detects the
// background and passes the palette for it:
//
//	isDark := lipgloss.HasDarkBackground(os.Stdin, os.Stdout)
//	p := printer.New(printer.WithStyles(style.Default(isDark)))
//
// To draw the output as a box in the theme's colors, use [WithBox]. To
// style the frame around the output, use [WithContainerStyle].
func WithStyles(s style.Styler) Option {
	return func(c *config) {
		if nilness.IsNil(s) {
			s = style.Default(true)
		}

		c.styles = s
		c.blends = newBlendCache()
	}
}

// WithGutter is an [Option] that sets the [Gutter] the printer renders
// with. By default, the gutter from [DefaultGutter] renders line numbers
// and diff markers. A nil g, or a g that is itself a nil func or nil
// pointer such as a nil [GutterFunc], selects that same default. A
// [FixedGutter] with a nil function keeps its blank column of the width it
// declares instead. The gutter from [NoGutter] turns the gutter off.
func WithGutter(g Gutter) Option {
	return func(c *config) {
		if nilness.IsNil(g) {
			g = defaultGutter
		}

		c.gutter = g
	}
}

// WithAnnotation is an [Option] that sets the [AnnotationFunc] that
// renders annotations. By default, [DefaultAnnotation] joins the
// annotations above a line onto one row and gives each run of columns
// below a line a caret row of its own. [NoAnnotation] leaves annotations
// out. A nil fn selects [DefaultAnnotation].
func WithAnnotation(fn AnnotationFunc) Option {
	return func(c *config) {
		if fn == nil {
			fn = DefaultAnnotation
		}

		c.annotationFunc = fn
	}
}

// WithWrapWidth is an [Option] that sets the width the output fits, in
// columns. The gutter, the content, and the horizontal frame of the
// container share the width. A row that [Printer.Print] renders, frame
// included, thus takes at most width columns. The printer wraps the
// content of a line at the columns the gutter and the frame leave. A row
// can still run past the width, as [WithContainerWidth] describes.
// [Printer.PrintError] fits its tree and each excerpt to the same width.
//
// A width of 0, the default, disables wrapping, and a negative width
// counts as 0. [WithContainerWidth] pins the container to a width instead
// of wrapping to it.
func WithWrapWidth(width int) Option {
	return func(c *config) {
		c.wrap = max(0, width)
	}
}

// WithMaxNumber is an [Option] that sets the smallest line number the
// gutter sizes itself for. The gutter fits the larger of n and the largest
// number in the view, so a number the view holds never overflows it. A max
// number of 0, the default, takes the number from the view alone.
//
// Use it to give two views the same gutter width, as a viewer that draws a
// side-by-side diff itself needs when one revision is longer than the
// other. [Printer.PrintSideBySide] sizes both gutters itself.
func WithMaxNumber(n int) Option {
	return func(c *config) {
		c.maxNumber = max(0, n)
	}
}

// WithFlagBlend is an [Option] that sets how the printer draws a line that
// carries [line.FlagInserted] or [line.FlagDeleted]. By default, and with
// WithFlagBlend(false), each segment of such a line takes the style of
// [kind.GenericInserted] or [kind.GenericDeleted]. That style takes the
// place of the style of its own Kind. The line thus loses the colors of
// its keys, strings, and comments.
//
// With WithFlagBlend(true), each segment keeps the style of its own Kind.
// The diff kind of the flag tints it before the overlays of the segment
// apply. The tint mixes the foreground and underline colors of the diff
// kind into those of the token, so the line keeps its token colors. The
// background of the diff kind replaces the background of the token. The
// line thus keeps the full diff fill, even under a theme that gives every
// kind the background of its surface.
//
// Like a blending overlay, the tint also turns on each text attribute the
// diff kind sets, such as bold or italic. It composes the transform of the
// diff kind with the one of the token as well. A theme with a bold
// [kind.GenericInserted] thus draws every token of an inserted line in
// bold. The overlays of the view apply over the tint, as they apply over
// the diff kind by default. The option does not change the gutter, so the
// gutter from [DefaultGutter] draws the marker of the flag in the diff
// kind. The marker sits on the same fill as the line.
//
// The tint suits a theme that gives the two diff kinds a background, such
// as [style.Default]. A theme that sets only a foreground for them mixes
// that color into each token color and keeps the token background. So
// changed lines look much like the lines around them. A program that wants
// the token colors unmixed sets each diff kind to a style with only a
// background.
func WithFlagBlend(enabled bool) Option {
	return func(c *config) {
		c.flagBlend = enabled
	}
}

// WithTabWidth is an [Option] that sets the distance between the tab stops
// of the content, in cells. With a positive n, each tab in the content of
// a line renders as the spaces up to the next multiple of n cells. The
// stops count from the start of the content, after the gutter. The spaces
// take the colors of the segment that holds the tab, but not its
// transform. A width of 0, the default, draws each tab as its picture "␉"
// in one cell, as [go.jacobcolvin.com/niceyaml/escape.Control] draws it. A
// negative width counts as 0.
//
// Use it for a viewer of a valid document. In such a document, a tab in a
// block scalar aligns the text after it, as in an embedded Makefile or a
// table of tab-separated values:
//
//	p := printer.New(printer.WithTabWidth(4))
//
// A tab counts as one column of the content and takes between 1 and n
// cells, inclusive, as a wide rune counts as one column and takes two
// cells. Positions, overlays, and annotations thus keep the columns of the
// source. [Layout.CellOf] gives the cell where a tab starts, and
// [Layout.PositionAt] gives the column of the tab for each of its cells.
// [AnnotationContext.TabWidth] carries the width to an [AnnotationFunc],
// so [DefaultAnnotation] draws its carets under their columns.
//
// The tab stops count the cells of the content, without the cells that the
// transform of a style adds or removes. On a line that wraps, each tab
// keeps the cells it takes on the whole line. The wrap drops the spaces of
// a tab at a break, as it drops any other space there. An annotation that
// starts on such a tab gets a single caret.
//
// The tab width applies to every view the printer renders, the excerpts of
// [Printer.PrintError] included, so an excerpt shows a tab as blank space.
// An error such as the one a YAML parser reports for a tab in the
// indentation points at such a tab. A program that prints both derives a
// printer that shows the picture for its errors:
//
//	errPrinter := p.With(printer.WithTabWidth(0))
//
// [ColWidth] and [line.View.String] always measure and draw the picture.
func WithTabWidth(n int) Option {
	return func(c *config) {
		c.tabWidth = max(0, n)
	}
}

// WrapWidth returns the width the output of the printer fits, as
// [WithWrapWidth] sets it, or 0 when the printer does not wrap.
func (p *Printer) WrapWidth() int {
	return p.wrap
}

// TabWidth returns the distance between the tab stops of the content, as
// [WithTabWidth] sets it, or 0 when the printer draws each tab as its
// picture.
func (p *Printer) TabWidth() int {
	return p.tabWidth
}

// ContainerWidth returns the width [WithContainerWidth] pins the container
// to, or 0 when the printer does not pin a width.
func (p *Printer) ContainerWidth() int {
	return p.containerWidth
}

// MaxNumber returns the line number the gutter sizes itself for when the
// printer renders view. It is the larger of the number [WithMaxNumber] set
// and the largest line number in the view.
func (p *Printer) MaxNumber(view *line.View) int {
	return max(p.maxNumber, maxNumber(view))
}

// ContainerStyle returns the [lipgloss.Style] the printer wraps around the
// whole rendered output. It holds the style of [WithContainerStyle]
// without the properties that option ignores, filled with the box of
// [WithBox]. By default it returns the empty style.
//
// Read the returned style for its frame size and its colors. It already
// holds the box, with its [kind.Text] colors and its extra cell of right
// padding. Passing it back to [WithContainerStyle] while the box is on
// adds the box a second time. The frame then also keeps the [kind.Text]
// colors after a later [WithStyles]. Pass [WithBox] with false together
// with it to keep the output the same.
func (p *Printer) ContainerStyle() lipgloss.Style {
	return p.style
}

// Style returns the [lipgloss.Style] for the given [kind.Kind] from the
// printer's [style.Styler].
func (p *Printer) Style(s kind.Kind) lipgloss.Style {
	return p.styles.Style(s)
}

// Segments returns an iterator over the segments of line i of view, as
// [line.View.Row] returns them, each with the style [Printer.Print] draws
// it in. The style starts from the style of the Kind of the segment. On a
// line that carries [line.FlagInserted] or [line.FlagDeleted], it starts
// from [kind.GenericInserted] or [kind.GenericDeleted] instead. With
// [WithFlagBlend] enabled, it keeps the style of the Kind and mixes the
// foreground of the diff kind into it. It then takes the background of the
// diff kind and turns on the text attributes the diff kind sets, such as
// bold. Each overlay of the segment then applies in order. A replacing
// overlay sets the properties its style sets. A blending overlay mixes its
// colors with the style under it, so a search highlight keeps the token
// color it covers.
//
// A renderer that writes another format, such as HTML with inline colors,
// reads the colors of each segment from its style. Its output then shows
// the colors that Print draws:
//
//	for seg, st := range p.Segments(view, i) {
//		fg, bg := st.GetForeground(), st.GetBackground()
//		// ...
//	}
//
// The style can hold a transform, which a format other than a terminal
// cannot apply as Print does. Print draws a grapheme cluster that two
// segments share in the style of the segment that holds its first rune.
//
// Segments yields the segments of the [line.Row] that [line.View.Row]
// returns for the line. So on a line that the view clips, as a view from
// [line.View.Clip] does, it yields what Print shows. Each "..." the clip
// inserts is a segment in [kind.UISeparator], and Print draws it in the
// style Segments yields for it. [line.View.Segments] yields the segments
// of the whole line instead. Segments panics if i is outside the content.
func (p *Printer) Segments(view *line.View, i int) iter.Seq2[line.Segment, lipgloss.Style] {
	segs := view.Row(i).Segments
	base := flagKind(view.Flag(i))

	return func(yield func(line.Segment, lipgloss.Style) bool) {
		for _, seg := range segs {
			styled, tint := p.flagged(seg, base)
			if !yield(seg, p.blended(blendKey(styled, tint), styled, tint)) {
				return
			}
		}
	}
}

// flagKind returns the diff kind of flag f. That kind is
// [kind.GenericDeleted] or [kind.GenericInserted] for a line a diff
// changed, and "" for any other line. [Printer.flagged] decides whether
// the diff kind replaces the kind of each segment or tints it.
func flagKind(f line.Flag) kind.Kind {
	switch f {
	case line.FlagDeleted:
		return kind.GenericDeleted
	case line.FlagInserted:
		return kind.GenericInserted
	default:
		return ""
	}
}

// flagged returns seg as the printer styles it on a line whose flag has
// the kind base, which [flagKind] returns. It also returns the kind that
// tints seg ahead of its overlays, as [Printer.blended] applies it. A base
// of "" leaves seg unchanged with no tint. Otherwise base replaces the
// Kind of seg, or with [WithFlagBlend] it becomes the tint.
func (p *Printer) flagged(seg line.Segment, base kind.Kind) (line.Segment, kind.Kind) {
	switch {
	case base == "":
		return seg, ""
	case p.flagBlend:
		return seg, base
	default:
		seg.Kind = base

		return seg, ""
	}
}

// Print renders view and wraps the result in the container style. Each
// line takes one row for each wrapped piece of its content and one for
// each row its styled annotations take. [Printer.Layout] counts the same
// rows, and [Printer.Render] returns them without the container. Print
// returns the [Rendered.String] of that render.
//
// To print part of a document, pass the view [line.View.Slice] returns. An
// empty view renders as the container around one empty row. The output
// ends with its last row and no line feed, as [line.View.String] does. A
// program that writes it into a file or a fenced block adds that line feed
// itself.
//
// A line the view clips, as a view from [line.View.Clip] does, renders as
// the [line.Row] that [line.View.Row] returns. The row holds the windows
// that [line.View.Windows] returns. A "..." in [kind.UISeparator] takes
// the place of each run of columns that the windows leave out. The
// overlays and the annotations of the line follow its columns onto that
// row.
//
// The default container leaves each row as wide as its content. A
// container that sets any property the printer keeps, such as the box of
// [WithBox], a border, or bold text, pads every row to the widest one.
// [WithContainerWidth] instead pads every row to the width it pins.
func (p *Printer) Print(view *line.View) string {
	return p.render(view, false).String()
}

// PrintSideBySide renders left and right as two panes beside each other.
// It shows a side-by-side diff of the panes that
// [go.jacobcolvin.com/niceyaml/diff.Result.Before] and
// [go.jacobcolvin.com/niceyaml/diff.Result.After] return. It also shows
// the hunks of both that
// [go.jacobcolvin.com/niceyaml/diff.Result.PaneHunks] returns. The views
// pair their lines by index, as the panes of a diff do, so line i of left
// sits beside line i of right. A line that one view holds and the other
// does not gets blank rows in the other pane.
//
// The rows above the first content row of a line, such as the annotations
// above it, end on one row in both panes. A pane with fewer rows there
// gets blank rows at the top. A pane with fewer rows after the first
// content row gets blank rows at the bottom. Each line thus takes the
// larger block of rows above its first content row, plus the larger number
// of rows from that row to the end of the line. A line can take more rows
// than it takes in either pane alone. The first content row of line i in
// each pane sits on one output row, and line i+1 starts on one row in both
// panes.
//
// Annotations, wrapped rows, and the marks that
// [go.jacobcolvin.com/niceyaml/diff.Result.Carry] copies keep the lines of
// the panes side by side. An annotation sits beside the wrapped row that
// holds its column, so the rows within a line that wraps might not line
// up.
//
// Both gutters size for the larger [Printer.MaxNumber] of the two views.
// With [WithWrapWidth], each pane wraps to half the width that the
// separator and the frame of the container leave. The left pane pads each
// of its rows in [kind.Text] to the wider of its widest row and that pane
// width. So the separator keeps its column on every row. The separator " │
// " in [kind.UISeparator] joins the panes. The container style wraps the
// joined rows, and [WithContainerWidth] pins their width, as in
// [Printer.Print]. The output ends with its last row and no line feed, as
// [Printer.Print] describes.
//
// PrintSideBySide returns the [SideBySide.String] of
// [Printer.RenderSideBySide]. A viewer that scrolls the panes or maps a
// pointer to them takes the rows and their geometry from the [*SideBySide]
// instead.
func (p *Printer) PrintSideBySide(left, right *line.View) string {
	return p.renderSideBySide(left, right, false).String()
}

// Pad returns row with spaces in [kind.Text] after it, out to width cells,
// as [WithContainerWidth] pads each row that [Printer.Print] renders. A
// theme that sets a surface, such as the one from
// [go.jacobcolvin.com/niceyaml/style/theme.Charm], fills the spaces with
// its background, which a plain space leaves out. A row that takes width
// cells or more comes back as it is, so Pad never cuts. A viewer that
// scrolls horizontally pads each row it cuts to its window:
//
//	window := p.Pad(printer.Cut(row, left, right), right-left)
func (p *Printer) Pad(row string, width int) string {
	pad := width - lipgloss.Width(row)
	if pad <= 0 {
		return row
	}

	return row + p.Style(kind.Text).Render(strings.Repeat(" ", pad))
}

// padRows returns rows, each padded with [Printer.Pad] out to the
// container width, less the horizontal frame of the container. It returns
// rows itself when the container width is 0, and it does not pad a row
// that already reaches the width. It leaves rows as they are.
func (p *Printer) padRows(rows []string) []string {
	if p.containerWidth == 0 {
		return rows
	}

	// An empty view renders as one empty row, which carries the width for
	// the frame around it.
	if len(rows) == 0 {
		rows = []string{""}
	}

	width := max(0, p.containerWidth-p.style.GetHorizontalFrameSize())
	padded := make([]string, len(rows))

	for i, row := range rows {
		padded[i] = p.Pad(row, width)
	}

	return padded
}

// maxNumber returns the largest line number in view, or 0 when the view is
// empty. A view built from part of a document, such as a diff hunk or a
// slice of its lines, numbers its lines past its length.
func maxNumber(view *line.View) int {
	n := 0

	for _, ln := range view.All() {
		n = max(n, ln.Number())
	}

	return n
}

// gutterWidth returns the width the [Gutter] declares for a context
// holding the printer's styles and maxNumber, the number
// [Printer.MaxNumber] returns for the view.
func (p *Printer) gutterWidth(maxNumber int) int {
	return max(0, p.gutter.Width(GutterContext{
		Styles:    p.styles,
		Number:    maxNumber,
		MaxNumber: maxNumber,
	}))
}

// renderGutter renders the gutter for ctx at width cells. It takes the
// first row of the text the [Gutter] renders, and it pads that row with
// spaces in [kind.Text] or cuts it to width. Every row of a view thus
// starts its content in the same column, whatever the gutter renders for
// the row. A style with a margin, vertical padding, a border, or a width
// can spread the text or the pad over several rows. The printer keeps only
// the first row of each, so the gutter never adds a row to the ones
// [Printer.Layout] counts.
func (p *Printer) renderGutter(ctx GutterContext, width int) string {
	// The cut shows a wide rune that straddles the width as a space in its
	// style. So only a row that falls short takes the pad.
	text, w := cellcut.CutWidth(firstRow(p.gutter.Render(ctx)), 0, width)
	if w < width {
		text += firstRow(p.styles.Style(kind.Text).Render(strings.Repeat(" ", width-w)))
	}

	return text
}

// firstRow returns the first row of text. It keeps the escape sequences of
// the rows that it drops, so a style that spans the newline still closes.
func firstRow(text string) string {
	first, rest, ok := strings.Cut(text, "\n")
	if !ok {
		return text
	}

	return first + cutText(rest, 0)
}

// render renders the lines of view as rows, with the gutter sized for
// [Printer.MaxNumber]. With measure set, it also computes the [Layout] of
// the rows in the same pass. The rows are the same either way.
func (p *Printer) render(view *line.View, measure bool) *Rendered {
	maxNumber := p.MaxNumber(view)
	gutterWidth := p.gutterWidth(maxNumber)

	// A viewer renders one window of a long document at a time.
	r := &Rendered{printer: p, rows: make([]string, 0, view.Count())}
	if measure {
		r.layout = newLayout(view.Count(), gutterWidth)
	}

	for idx, ln := range view.All() {
		lr := p.renderLine(view, idx, ln, maxNumber, gutterWidth, measure)

		r.rows = append(r.rows, lr.rows...)
		if measure {
			r.layout = r.layout.withLine(idx, lr.layout)
		}
	}

	return r
}

// lineRows is the rows of one line with the gutter in front of each, as
// [Printer.renderLine] returns them. Its lead is the number of rows above
// the first content row. Its layout is the row structure of the line. A
// line that renders without its measures has the zero layout.
type lineRows struct {
	rows   []string
	layout lineLayout
	lead   int
}

// renderLine renders ln, line idx of view, as rows. It puts the gutter in
// front of each row that [Printer.layLine] lays out. With measure set, it
// also returns the row structure of the line, which comes from the same
// pass as the rows.
func (p *Printer) renderLine(
	view *line.View,
	idx int,
	ln *line.Line,
	maxNumber, gutterWidth int,
	measure bool,
) lineRows {
	laid := p.layLine(newViewLine(view, idx, ln), gutterWidth, measure)

	gutterCtx := GutterContext{
		Index:     idx,
		Number:    ln.Number(),
		MaxNumber: maxNumber,
		Flag:      view.Flag(idx),
		Styles:    p.styles,
	}

	rows := make([]string, 0, len(laid.pieces))

	for j, piece := range laid.pieces {
		rows = append(rows, p.annotationGutters(rowsAt(laid.above, j), gutterCtx, gutterWidth)...)

		ctx := gutterCtx
		ctx.Soft = j > 0

		rows = append(rows, p.renderGutter(ctx, gutterWidth)+piece)
		rows = append(rows, p.annotationGutters(rowsAt(laid.below, j), gutterCtx, gutterWidth)...)
	}

	return lineRows{rows: rows, layout: laid.layout, lead: len(rowsAt(laid.above, 0))}
}

// viewLine is one line of a view as the printer shows it. It holds the
// [line.Row] that [line.View.Row] returns for it, with the view and the
// index that reach its flag. Everything the printer lays out for the line
// counts the columns of that row. Those are the columns of the line,
// except where the view clips it, as a view from [line.View.Clip] does.
//
// Create instances with [newViewLine].
type viewLine struct {
	view *line.View
	// The map from a column of the line to a column of the row and back.
	clip line.ClipMap
	row  line.Row
	idx  int
}

// newViewLine creates a new [viewLine] for ln, line idx of view.
func newViewLine(view *line.View, idx int, ln *line.Line) viewLine {
	row := view.Row(idx)

	return viewLine{
		view: view,
		row:  row,
		clip: line.NewClipMap(ln.Width(), row.Windows),
		idx:  idx,
	}
}

// runSpan places one styled run of a line in both the content and the
// shown text, the rendered line without its escape sequences. Offsets and
// lengths count runes.
type runSpan struct {
	text     string // The escaped content the run covers, or the spaces of a tab.
	col      int    // The column of the content at which the run starts.
	cols     int    // The number of columns of the content the run covers.
	shown    int    // The offset in the shown text at which the run starts.
	shownLen int    // The number of runes the run shows.

	// The offset, counted from shown, at which the shown runes of the run
	// hold its text verbatim, or -1 when they do not. A transform that
	// adds runes around the text, such as brackets or a prefix, keeps it
	// verbatim. A transform that rewrites the text itself does not. The
	// printer matches the text as a whole, so an added rune that equals a
	// rune of the text does not count as that rune. When the added runes
	// hold the text too, as "a"+s does for "a", the first occurrence
	// counts.
	textAt int
}

// renderRuns renders the content of vl with its overlays, one styled run
// per run of its segments that style the same. Each segment takes the kind
// and the tint that [Printer.flagged] gives it for the flag of the line. A
// run never ends inside a grapheme cluster, so an escape sequence never
// splits one. A cluster that segments of different styles share renders in
// the style of the segment holding its first rune, the one [cells.Row]
// measures it by. With a tab width, each tab is a run of its own that
// covers one column. The run shows the spaces up to its tab stop, in the
// style of its segment without the transform. It returns the rendered
// content and a [runSpan] for each run, in order.
func (p *Printer) renderRuns(vl viewLine) (string, []runSpan) {
	base := flagKind(vl.view.Flag(vl.idx))

	var (
		sb      strings.Builder
		run     strings.Builder
		runKey  string
		runSeg  line.Segment
		runTint kind.Kind
		started bool
		spans   []runSpan
		col     int
		shown   int
	)

	row := cells.NewRow(vl.row.Content, cells.Tabs{Width: p.tabWidth})

	// The emit func renders text, which covers cols columns of the
	// content, in st.
	emit := func(st lipgloss.Style, text string, cols int) {
		rendered := st.Render(text)
		runShown := ansi.Strip(rendered)
		span := runSpan{
			text:     text,
			col:      col,
			cols:     cols,
			shown:    shown,
			shownLen: utf8.RuneCountInString(runShown),
			textAt:   -1,
		}

		if before, _, ok := strings.Cut(runShown, text); ok {
			span.textAt = utf8.RuneCountInString(before)
		}

		sb.WriteString(rendered)

		spans = append(spans, span)
		col += span.cols
		shown += span.shownLen
	}

	flush := func() {
		if !started {
			return
		}

		st := p.blended(runKey, runSeg, runTint)
		raw := run.String()
		run.Reset()

		// Each tab splits the run, so that it shows its own spaces. The
		// escape keeps one rune per rune of the content, so the escaped
		// text of each other piece counts its columns.
		for raw != "" {
			piece, rest, tab := raw, "", false
			if p.tabWidth > 0 {
				piece, rest, tab = strings.Cut(raw, "\t")
			}

			if piece != "" {
				text := escape.Control(piece)
				emit(st, text, utf8.RuneCountInString(text))
			}

			if tab {
				emit(st.UnsetTransform(), strings.Repeat(" ", row.Cells(col)), 1)
			}

			raw = rest
		}
	}

	at := 0 // The column of the content the next rune takes.

	for _, seg := range vl.row.Segments {
		seg, tint := p.flagged(seg, base)

		// The runes at the start of the segment that continue the last
		// cluster of the run belong to that run, whatever their style.
		cut := len(seg.Text)

		for i := range seg.Text {
			if row.Start(at) == at {
				cut = i

				break
			}

			at++
		}

		run.WriteString(seg.Text[:cut])

		text := seg.Text[cut:]
		at += utf8.RuneCountInString(text)

		if text == "" {
			continue
		}

		key := blendKey(seg, tint)
		if !started || key != runKey {
			flush()

			runKey, runSeg, runTint, started = key, seg, tint, true
		}

		run.WriteString(text)
	}

	flush()

	return sb.String(), spans
}

// annotationGutters puts an annotation gutter for the line gutterCtx
// describes in front of each of rows, the annotation rows at one placement
// beside one wrapped row of the line's content. Every row after the first
// is a continuation, whatever kind it renders in.
func (p *Printer) annotationGutters(rows []string, gutterCtx GutterContext, gutterWidth int) []string {
	out := make([]string, 0, len(rows))

	for i, row := range rows {
		ctx := gutterCtx
		ctx.Annotation = true
		ctx.Soft = i > 0

		out = append(out, p.renderGutter(ctx, gutterWidth)+row)
	}

	return out
}

// rowsAt returns the rows blocks holds for wrapped row j of a line, or nil
// when blocks does not hold an entry for j.
func rowsAt(blocks [][]string, j int) []string {
	if j < len(blocks) {
		return blocks[j]
	}

	return nil
}

// minAnnotationWidth is the fewest cells the text of an annotation wraps
// to after it moves off the marker row, when the printer width has room
// for them.
const minAnnotationWidth = 20

// annotationRows renders the annotations of vl at the given placement as
// terminal rows without the gutter. The wrapped line w holds the columns
// of the content each wrapped row of the line shows. The result holds a
// block of rows for each wrapped row, with the rows of each
// [AnnotationRow] whose column that wrapped row holds. It returns nil when
// the line does not have annotations at the placement.
//
// Within a block, the kinds come in the order [line.Annotations.Groups]
// gives them. Above a line, that is the order the kinds first appear.
// Below a line, a [kind.TextError] group comes first, then a
// [kind.TextWarn] group, then the other kinds in the order they first
// appear. The [kind.UISeparator] and [kind.UIHunkHeader] groups come last
// in that order, because they label the line. Within each kind, the rows
// the [AnnotationFunc] returns come in order, each wrapped to the printer
// width and styled in the style of its kind.
func (p *Printer) annotationRows(vl viewLine, gutterWidth int, placement line.Placement, w wrappedLine) [][]string {
	groups := vl.row.Annotations.Groups(placement)
	if len(groups) == 0 {
		return nil
	}

	starts := w.starts

	text := vl.row.Content
	content := []rune(text)
	out := make([][]string, max(1, len(starts)))

	// Each wrapped row gets a [cells.Row] of its own text the first time a
	// row of annotations sits beside it. So the work is linear in the
	// length of the line. A tab on a wrapped row keeps the cells it takes
	// on the whole line. So the row starts at the cell that the line takes
	// before it.
	rowCells := make([]*cells.Row, len(out))

	var lineCells *cells.Row

	for _, group := range groups {
		rows := p.annotationFunc(AnnotationContext{
			Annotations: group,
			Placement:   placement,
			Content:     text,
			Overlays:    slices.Clone(vl.row.Overlays),
			RowStarts:   slices.Clone(starts),
			RowEnds:     slices.Clone(w.ends),
			TabWidth:    p.tabWidth,
		})

		for _, row := range rows {
			k := row.Kind
			if k == "" {
				k = group[0].RenderKind()
			}

			// The row sits beside the wrapped row that holds its column.
			// Its padding runs from the start of that wrapped row, so the
			// marker lands in the cell the column takes on it. The column
			// stops at line.MaxColPastEnd columns past the end, so a stray
			// column such as math.MaxInt pads a bounded row.
			col := annotationCol(text, row.Col)

			j, from, to := 0, 0, len(content)
			if len(starts) > 0 {
				j = rowIndex(starts, col)
				from = min(max(0, starts[j]), len(content))

				if j+1 < len(starts) {
					to = min(max(from, starts[j+1]), len(content))
				}
			}

			// The padding measures the text of the wrapped row on its own,
			// as the terminal draws it. When the wrap drops the space that
			// begins a grapheme cluster, the rest of the cluster starts
			// the next row. The padding then counts the cells that rest
			// takes alone, such as none for a combining accent.
			if rowCells[j] == nil {
				tabs := cells.Tabs{Width: p.tabWidth}
				if p.tabWidth > 0 && from > 0 {
					if lineCells == nil {
						measured := cells.NewRow(text, tabs)
						lineCells = &measured
					}

					tabs.Start = lineCells.Width(from)
				}

				measured := cells.NewRow(string(content[from:to]), tabs)
				rowCells[j] = &measured
			}

			pad := rowCells[j].Width(col - from)
			out[j] = append(out[j], p.renderAnnotationRow(row, p.styles.Style(k), pad, gutterWidth)...)
		}
	}

	return out
}

// renderAnnotationRow renders row, an [AnnotationRow], as terminal rows
// without the gutter. It pads the row by pad cells, wraps it, and styles
// it with kindStyle.
//
//nolint:gocritic // hugeParam: value semantics match lipgloss.
func (p *Printer) renderAnnotationRow(row AnnotationRow, kindStyle lipgloss.Style, pad, gutterWidth int) []string {
	// The printer escapes the text. So a control character in a message
	// shows as the rune that escape.Control draws for it, and the wrap
	// measures the cells the terminal shows. The escape keeps each
	// newline, and the wrap starts a new row at each one.
	marker := escape.Control(row.Marker)
	mark := strings.TrimRight(marker, " ")
	padding := strings.Repeat(" ", pad)
	indent := padding + marker
	indentWidth := lipgloss.Width(indent)
	text := escape.Rows(row.Text)
	widest := widestWord(text)

	// The style of the kind might lay a row out over several terminal
	// rows, through a width, vertical padding, a margin, or a border. The
	// rows keep each terminal row apart, so Print puts the gutter on each
	// one and Layout counts each one.
	var rows []string

	add := func(s string) {
		rows = append(rows, strings.Split(kindStyle.Render(s), "\n")...)
	}

	// The indent is the padding to the column plus the marker, and the
	// wrap leaves it out. The first row keeps it as rendered. Continuation
	// rows get the same width in spaces, so every row of the text starts
	// under the start of the text.
	//
	// When the column leaves the text less room than its widest word, the
	// marker keeps its column on a row of its own, without its trailing
	// spaces. The text then moves to the rows below under a smaller
	// indent. The room is the width the content of a row has less the
	// indent, and none when the indent fills that width. A one-cell word
	// then moves too, but the marker row keeps text without a word. The
	// smaller indent leaves the text minAnnotationWidth cells, or its
	// widest word when that is wider. It shrinks to nothing when the width
	// has less room. A row without a marker keeps its text at the column,
	// because only the marker holds the column after the text moves. A
	// column past the end of the content keeps its cell even when that
	// cell lies past the width. The rows indented to it are then wider
	// than the width.
	if p.wrap > 0 && mark != "" && widest > max(0, p.contentWidth(gutterWidth)-indentWidth) {
		hang := max(0, p.contentWidth(gutterWidth)-max(minAnnotationWidth, widest))

		add(padding + mark)

		for _, wrapped := range p.wrapContent(text, gutterWidth+hang) {
			add(strings.Repeat(" ", hang) + wrapped)
		}
	} else {
		for j, wrapped := range p.wrapContent(text, gutterWidth+indentWidth) {
			prefix := indent
			if j > 0 {
				prefix = strings.Repeat(" ", indentWidth)
			}

			add(prefix + wrapped)
		}
	}

	return rows
}

// widestWord returns the width in cells of the widest word of text. Words
// run between newlines, the spaces the wrap breaks at, and [breakpoints].
// [isBreakSpace] reports the spaces the wrap breaks at. A word includes
// the '/' or '-' that ends it, because the wrap keeps that character with
// the word before it.
func widestWord(text string) int {
	widest := 0

	for field := range strings.FieldsFuncSeq(text, isBreakSpace) {
		for field != "" {
			word := field
			if i := strings.IndexAny(field, breakpoints); i >= 0 {
				word = field[:i+1]
			}

			widest = max(widest, lipgloss.Width(word))
			field = field[len(word):]
		}
	}

	return widest
}

// blendKey returns the cache key of the effective style of seg under tint,
// the kind [Printer.flagged] returns for it. The key holds the kind of
// seg, then the tint when there is one, then each overlay that covers seg,
// in order. A marker in front of the tint and of each overlay tells how it
// layers over the style underneath. Two segments with the same key render
// with the same style. The key quotes each name, so a name that contains a
// marker cannot collide with a different layer sequence.
func blendKey(seg line.Segment, tint kind.Kind) string {
	var sb strings.Builder

	sb.WriteString(strconv.Quote(string(seg.Kind)))

	if tint != "" {
		sb.WriteString("~")
		sb.WriteString(strconv.Quote(string(tint)))
	}

	for _, ov := range seg.Overlays {
		if ov.Blend {
			sb.WriteString("+")
		} else {
			sb.WriteString("!")
		}

		sb.WriteString(strconv.Quote(string(ov.Kind)))
	}

	return sb.String()
}

// blended returns the style for key, which [blendKey] built from seg and
// tint. It computes the style on the first request for key and returns the
// cached style after that. A tint other than "" applies first. It blends
// its foreground and underline colors with the style of the kind of seg,
// and its background replaces the one of that style. A flagged line thus
// has the same diff fill as its gutter marker, even under a theme that
// gives every kind the background of its surface. Like a blending overlay,
// the tint also adds the text attributes it sets and composes its
// transform with the one of that style. The overlays then apply in order.
// A blending overlay mixes with the result so far, and any other replaces
// it.
func (p *Printer) blended(key string, seg line.Segment, tint kind.Kind) lipgloss.Style {
	if st, ok := p.blends.get(key); ok {
		return st
	}

	result := p.styles.Style(seg.Kind)

	if tint != "" {
		over := p.styles.Style(tint)

		result = colors.BlendStyles(result, over)
		if bg := colors.Override(nil, over.GetBackground()); bg != nil {
			result = result.Background(bg)
		}
	}

	for _, ov := range seg.Overlays {
		if ov.Blend {
			result = colors.BlendStyles(result, p.styles.Style(ov.Kind))
		} else {
			result = colors.OverrideStyles(result, p.styles.Style(ov.Kind))
		}
	}

	return p.blends.put(key, result)
}

// blendCache holds the styles a [Printer] blends for overlays, keyed by
// [blendKey]. Copies of a Printer share one cache until [WithStyles] gives
// a copy its own. The cache is safe for concurrent use, so copies that
// share it can render at the same time.
type blendCache struct {
	styles map[string]lipgloss.Style
	mu     sync.RWMutex
}

// newBlendCache creates a new [*blendCache].
func newBlendCache() *blendCache {
	return &blendCache{styles: make(map[string]lipgloss.Style)}
}

// get returns the cached style for key.
func (c *blendCache) get(key string) (lipgloss.Style, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	st, ok := c.styles[key]

	return st, ok
}

// put stores st under key and returns it.
//
//nolint:gocritic // hugeParam: value semantics match lipgloss.
func (c *blendCache) put(key string, st lipgloss.Style) lipgloss.Style {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.styles[key] = st

	return st
}

// contentWidth returns the width left for the content of a row inside the
// container, after the horizontal frame of the container and a gutter
// gutterWidth wide. A positive printer width always wraps, so the result
// is at least one column even when the frame and the gutter alone fill the
// width. It returns 0 when the printer does not wrap.
func (p *Printer) contentWidth(gutterWidth int) int {
	if p.wrap <= 0 {
		return 0
	}

	return max(1, p.wrap-p.style.GetHorizontalFrameSize()-gutterWidth)
}

// textWidth returns the width left for text outside the container, such as
// the tree of an error, after indent columns in front of it. Like
// [Printer.contentWidth], it is at least one column when the printer wraps
// and 0 when it does not.
func (p *Printer) textWidth(indent int) int {
	if p.wrap <= 0 {
		return 0
	}

	return max(1, p.wrap-indent)
}

// wrapContent splits content into rows when the printer wraps, for a row
// inside the container after a gutter gutterWidth wide.
func (p *Printer) wrapContent(content string, gutterWidth int) []string {
	return p.wrapTo(content, p.contentWidth(gutterWidth))
}

// wrapTo splits content into rows of at most cw cells, or only at newlines
// when cw is 0 or less.
func (p *Printer) wrapTo(content string, cw int) []string {
	if cw <= 0 {
		// A newline in the content is a row of its own with or without
		// wrapping, so the row count matches what Print writes.
		return strings.Split(content, "\n")
	}

	var out []string

	for text := range strings.SplitSeq(content, "\n") {
		out = append(out, wrapText(text, cw)...)
	}

	return out
}

// wrapText wraps text, a line without a newline, to rows of at most cw
// cells. It keeps every grapheme cluster whole on one row. A cluster wider
// than cw takes a row of its own and runs past the width.
func wrapText(text string, cw int) []string {
	rows := wrapRows(text, cw, wrapOnCharacters)

	// The wrap can leave a row wider than cw. When a full row meets a
	// space and then a breakpoint, the row keeps the space. The loop drops
	// that space, as the wrap drops the space at any other break, and the
	// row then fits. A breakpoint can also fall immediately past the
	// width. A cluster that starts with an ASCII byte, such as a keycap,
	// can span more cells than the wrap counts for it. In these two cases,
	// a hard wrap cuts the row to the width. It does not reopen a style on
	// the rows that it cuts off, so a second pass of the wrap reopens it.
	out := make([]string, 0, len(rows))

	for _, row := range rows {
		if lipgloss.Width(row) <= cw {
			out = append(out, row)

			continue
		}

		// The row drops its trailing break spaces before the hard wrap as
		// well. So the hard wrap cannot put one on a row of its own. The
		// cut keeps the escape sequences after the dropped spaces, so a
		// style the row opens still closes.
		text := strings.TrimRightFunc(ansi.Strip(row), isBreakSpace)
		row = cutText(row, len(text))

		if lipgloss.Width(text) <= cw {
			out = append(out, row)

			continue
		}

		out = append(out, wrapRows(hardwrap(row, cw), cw, "")...)
	}

	// The wrap can leave rows without text, and the walk drops them. The
	// wrap emits them for a word that follows a run of breakpoints longer
	// than the width. Both wraps also break ahead of a lone cluster that
	// the width cannot fit even at the start of a row. After the hard
	// wrap, only a row that holds such a cluster is wider than cw. When a
	// style opens immediately before the cluster, the wrap also puts the
	// ASCII spaces ahead of it on rows of their own. So the walk also
	// drops the rows of only those spaces that lead up to the cluster. It
	// keeps every other rune, even one without width, because the layout
	// matches the rows against the content.
	tooWide := func(row string) bool { return lipgloss.Width(row) > cw }

	// The walk starts at the last row, so each row of spaces can check the
	// kept row that follows it.
	kept := make([]string, 0, len(out))
	beforeWide := false

	for _, row := range slices.Backward(out) {
		plain := ansi.Strip(row)
		if plain == "" {
			continue
		}

		if beforeWide && strings.Trim(plain, " ") == "" {
			continue
		}

		beforeWide = tooWide(row)
		kept = append(kept, row)
	}

	// Text with nothing to show, such as an empty line, still takes a row.
	if len(kept) == 0 {
		return out[:1]
	}

	slices.Reverse(kept)

	return kept
}

// cutText returns row with its text cut to the first n bytes. It counts
// bytes of text rather than cells, so a keycap cannot move the cut.
// [ansi.Truncate] counts a keycap as one cell for its ASCII base. The cut
// keeps every escape sequence, so a style the row opens still closes.
func cutText(row string, n int) string {
	var b strings.Builder

	for i := 0; i < len(row); {
		if row[i] == ansi.ESC {
			seq, _, size, _ := ansi.DecodeSequence(row[i:], ansi.NormalState, nil)
			b.WriteString(seq)

			i += size

			continue
		}

		if n > 0 {
			b.WriteByte(row[i])

			n--
		}

		i++
	}

	return b.String()
}

// hardwrap breaks row before each grapheme cluster that takes the row past
// cw cells, and returns the rows joined by newlines. It measures each
// cluster as [lipgloss.Width] does, so a keycap counts its two cells, but
// [ansi.Hardwrap] counts one for its ASCII base. The function puts a
// cluster wider than cw whole on a row of its own. It does not move the
// escape sequences, so a row that a break ends might leave a style open.
func hardwrap(row string, cw int) string {
	var b strings.Builder

	width := 0

	for i := 0; i < len(row); {
		if row[i] == ansi.ESC {
			seq, _, size, _ := ansi.DecodeSequence(row[i:], ansi.NormalState, nil)
			b.WriteString(seq)

			i += size

			continue
		}

		cluster, w := ansi.FirstGraphemeCluster(row[i:], ansi.GraphemeWidth)
		if width > 0 && width+w > cw {
			b.WriteByte('\n')

			width = 0
		}

		b.WriteString(cluster)

		width += w
		i += len(cluster)
	}

	return b.String()
}

// wrapRows wraps text to rows of at most cw cells with [lipgloss.Wrap] and
// returns the rows. The wrap breaks at the characters in breaks. It takes
// each ASCII byte as a cluster of its own. It can thus start a row with
// the runes that continue the cluster that ends the row before. The
// combining accent of an "e" and the rest of a keycap are two such runs.
//
// The function moves those runes back onto the last row with text on it.
// The move keeps the cluster whole even when the wrap puts empty rows
// between them. The function drops a row that the move leaves empty. The
// runes move only when that row ends where theirs begins in text. When the
// wrap drops a space between the two rows, as it does at a break, the
// runes continue the space rather than the last cluster of the row. The
// function then leaves them at the start of their row. A newline in text,
// such as one [hardwrap] adds, ends a row and does not drop anything.
func wrapRows(text string, cw int, breaks string) []string {
	rows := strings.Split(lipgloss.Wrap(text, cw, breaks), "\n")

	plain := make([]string, len(rows))
	for i, row := range rows {
		plain[i] = ansi.Strip(row)
	}

	starts, ends := rowBounds(strings.ReplaceAll(ansi.Strip(text), "\n", ""), plain)

	out := rows[:0]
	last, lastEnd := -1, 0

	for i, row := range rows {
		if last >= 0 && starts[i] == lastEnd {
			var moved bool

			out[last], row, moved = rejoinCluster(out[last], row)
			if moved && ansi.Strip(row) == "" {
				lastEnd = ends[i]

				continue
			}
		}

		if ansi.Strip(row) != "" {
			last, lastEnd = len(out), ends[i]
		}

		out = append(out, row)
	}

	return out
}

// rejoinCluster moves the runes at the start of row that continue the last
// grapheme cluster of prev onto the end of that cluster. It reports
// whether it moved any. It writes the runes before any escape sequences
// that close prev, so an escape sequence never splits the cluster. The
// cluster thus measures as the terminal draws it. The function leaves the
// escape sequences among those runes at the start of row, so the style
// they open still covers the rest of row.
func rejoinCluster(prev, row string) (string, string, bool) {
	plainPrev, plainRow := ansi.Strip(prev), ansi.Strip(row)
	if plainPrev == "" || plainRow == "" {
		return prev, row, false
	}

	last := plainPrev[len(cells.TrimLastCluster(plainPrev)):]
	joined, _ := ansi.FirstGraphemeCluster(last+plainRow, ansi.GraphemeWidth)

	n := len(joined) - len(last)
	if n <= 0 {
		return prev, row, false
	}

	var escapes, runes strings.Builder

	i := 0
	for runes.Len() < n && i < len(row) {
		if row[i] == ansi.ESC {
			seq, _, size, _ := ansi.DecodeSequence(row[i:], ansi.NormalState, nil)
			escapes.WriteString(seq)

			i += size

			continue
		}

		_, size := utf8.DecodeRuneInString(row[i:])
		runes.WriteString(row[i : i+size])

		i += size
	}

	end := textEnd(prev)

	return prev[:end] + runes.String() + prev[end:], escapes.String() + row[i:], true
}

// textEnd returns the byte offset in row after its last byte of text, so
// that only escape sequences follow it.
func textEnd(row string) int {
	end := 0

	for i := 0; i < len(row); {
		if row[i] == ansi.ESC {
			_, _, size, _ := ansi.DecodeSequence(row[i:], ansi.NormalState, nil)
			i += size

			continue
		}

		i++
		end = i
	}

	return end
}
