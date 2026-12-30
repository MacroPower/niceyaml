package printer

import (
	"math"
	"slices"
	"sort"
	"sync"
	"unicode"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"go.jacobcolvin.com/niceyaml/internal/cells"
	"go.jacobcolvin.com/niceyaml/line"
	"go.jacobcolvin.com/niceyaml/position"
)

// Layout is the row structure of a view as [Printer.Print] renders it. It
// tells how many rows each line takes after its content wraps and its
// annotations take rows of their own. It also tells which row a position
// in the view lands on, and how wide the rows are. A viewer that scrolls
// by rendered row maps rows to lines and back through it. A viewer that
// scrolls horizontally reads the width of the widest row. A viewer that
// takes a pointer maps the cell under it back to a position.
//
// A Layout styles and wraps each line as [Printer.Print] does, because a
// style can transform the text it styles and change its width. It does not
// assemble output, so one Layout replaces a render for every question
// about rows. It remains valid until the view changes, and it holds only
// for the printer that computed it.
//
// [Layout.CellOf] and [Layout.PositionAt] measure the cells of a line the
// first time a call asks about that line. The layout keeps the measures,
// and each later call searches them. A viewer can thus ask for the cell of
// every match on a line of any length. Every copy of a Layout shares the
// measures, and goroutines can call the methods of one Layout at the same
// time.
//
// A viewer that draws the rows too takes them with their layout from
// [Printer.Render]. Both then come from one pass over the view, and row n
// of [Rendered.Rows] is row n of the layout. [Printer.RenderSideBySide]
// returns the same for two panes beside each other.
//
// The layout speaks in the coordinates of the view. [Layout.LineRows],
// [Layout.LineWidth], [Layout.LineStart], and [Layout.LineAt] take and
// return the index of a line in the content of the view. Every [line.View]
// method takes that same index, so a viewer that finds the line at a row
// reaches its decoration through the view with it. [Layout.RowOf] and
// [Layout.CellOf] take a position in the content, as a search yields one,
// and [Layout.PositionAt] returns one.
//
// On a line the view clips, as a view from [line.View.Clip] does, a column
// the row leaves out takes the row and the cell of the "..." that stands
// for it. [Layout.PositionAt] does not return that column for any cell.
//
// A line the view does not hold takes zero rows and does not start on any
// row. [Layout.LineStart], [Layout.RowOf], and [Layout.CellOf] report
// false for it. Rows count from 0 at the first row of the first line and
// leave the container style out. An empty view takes zero rows, but
// [Printer.Print] draws one empty row for it to carry the container.
//
// The rows and cells of the layout are thus those of [Rendered.Rows],
// which leave the container out too:
//
//	r := p.Render(view)
//	layout := r.Layout()
//	if at, ok := layout.RowOf(pos); ok {
//		c, _ := layout.CellOf(pos) // The layout holds the line, as RowOf reports.
//		row := r.Rows()[at]
//		cell := layout.GutterWidth() + c
//		// ...
//	}
//
// [Printer.Print] draws the frame of the container style around those
// rows. A top margin, border, or padding of the frame puts rows before the
// first row, and a left one puts cells before each row. The printed rows
// and cells then sit that far past the rows and cells of the layout. A
// frame that has neither leaves them in place. The box of [WithBox] adds
// only right padding, so its printed rows and cells match the layout.
//
// Those offsets hold under every container style, because the printer
// ignores the properties of [WithContainerStyle] that size or align the
// container. Row r of the layout prints as row r+top of Print, where top
// is the rows the top of the frame takes.
//
// Create instances with [Printer.Layout] or [Printer.Render].
type Layout struct {
	lines       []lineLayout
	indices     []int // indices[k] is the index in the view's content of the k-th line, ascending.
	starts      []int // starts[k] is the first row of the k-th line, and starts[len(lines)] is the row count.
	width       int
	gutterWidth int
}

// lineLayout is the row structure of one line. It holds the column of the
// content at which each wrapped content row begins and the row each
// content row takes among the line's rows. It also holds the number of
// rows the line takes, annotation rows included, and the width of the
// widest of them. Its shown text maps a column of the content to the cell
// it takes on its row. For a line the view clips, the content is the text
// of its row. Its clip maps a column of the line to a column of the row
// and back.
type lineLayout struct {
	clip    line.ClipMap
	cols    []int
	offsets []int
	shown   shownLine
	rows    int
	width   int
}

// col returns the column of the content of the row that shows col, a
// column of the line.
func (ll lineLayout) col(col int) int {
	return ll.clip.Col(col)
}

// lineCol returns the column of the line that col, a column of the content
// of the row, shows, and true. It reports false for a column of a "..." on
// a line the view clips, because a "..." does not show a column of the
// line.
func (ll lineLayout) lineCol(col int) (int, bool) {
	return ll.clip.LineCol(col)
}

// shownLine is the shown text of one line, the rendered line without its
// escape sequences, with the runs it renders in. It holds the offset in
// the text at which each wrapped row begins, and the offset after the last
// rune each row shows. Its measures hold the cells that the text takes,
// which [Layout.CellOf] and [Layout.PositionAt] read.
type shownLine struct {
	measures   *shownMeasures
	text       string
	runs       []runSpan
	starts     []int
	ends       []int
	contentLen int
}

// shownMeasures holds the runes of the shown text of one line and the
// measures of the cells that those runes take on each row. It keeps what a
// call makes, so a later call that asks for the same cells reads them and
// does not measure the text again. It does not measure a line that no
// caller asks about.
//
// It keeps three things:
//
//   - The runes of the text, which the first call that reads them makes.
//   - For each row, one measure for [Layout.CellOf]. The first call for a
//     column of the row makes it, and it covers the row and one rune more.
//     A call for an offset past the start of the next row replaces it with
//     a measure from the start of the row to the end of the text.
//   - For each row, one measure for [Layout.PositionAt], which the first
//     call for a cell of the row makes.
//
// Every copy of a [Layout] shares the measures of its lines. The mutex
// guards them, so goroutines can read one layout at the same time.
type shownMeasures struct {
	// The runes of the shown text, or nil before the first call reads
	// them.
	runes []rune
	// For each row, the cells of the shown text from the start of the row,
	// as [Layout.CellOf] counts them.
	from []cellsFrom
	// For each row, the cells of the runes the row shows, as
	// [Layout.PositionAt] counts them, or nil before the first call reads
	// the row.
	rows []*cells.Row
	mu   sync.Mutex
}

// cellsFrom measures the shown text of a line from the start of one row up
// to the offset end. An end of 0 marks a row that no call has measured.
type cellsFrom struct {
	row cells.Row
	end int
}

// shownRunes returns the runes of the shown text. The caller must not
// change them.
func (sl shownLine) shownRunes() []rune {
	m := sl.measures

	m.mu.Lock()
	defer m.mu.Unlock()

	return m.runesOf(sl.text)
}

// runesOf returns the runes of text, the shown text of the line. The
// caller holds the mutex.
func (m *shownMeasures) runesOf(text string) []rune {
	if m.runes == nil {
		m.runes = []rune(text)
	}

	return m.runes
}

// cellsBefore returns the cells that the shown text takes from the start
// of row r up to offset. It measures the text from that start as one row,
// so it counts the spaces that the wrapper dropped after the row too. A
// line without rows counts from the start of the text. An offset at or
// before the start of the row does not take any cell.
func (sl shownLine) cellsBefore(r, offset int) int {
	slot, from := 0, 0
	if r < len(sl.starts) {
		slot, from = r, sl.starts[r]
	}

	if offset <= from {
		return 0
	}

	m := sl.measures

	m.mu.Lock()
	defer m.mu.Unlock()

	shown := m.runesOf(sl.text)

	if m.from == nil {
		m.from = make([]cellsFrom, max(1, len(sl.starts)))
	}

	// Where a grapheme cluster ends depends on the runes up to the one
	// after it and not on any later rune. A measure that ends past offset
	// thus counts the cells before offset as a measure of the whole text
	// does. The offset of a column that the row holds does not pass the
	// start of the next row. A measure that ends one rune past that start
	// therefore serves every such column. Its size depends on the length
	// of the row and not on that of the line. Any other offset takes a
	// measure of the whole text.
	end := len(shown)
	if slot+1 < len(sl.starts) && offset <= sl.starts[slot+1] {
		end = min(end, sl.starts[slot+1]+1)
	}

	f := &m.from[slot]
	if f.end < end {
		f.row, f.end = cells.NewRow(string(shown[from:end]), cells.Tabs{}), end
	}

	return f.row.Width(offset - from)
}

// rowCells returns the cells of the runes that row j shows, measured on
// their own as the terminal draws the row.
func (sl shownLine) rowCells(j int) cells.Row {
	m := sl.measures

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.rows == nil {
		m.rows = make([]*cells.Row, len(sl.starts))
	}

	if m.rows[j] == nil {
		row := cells.NewRow(string(m.runesOf(sl.text)[sl.starts[j]:sl.ends[j]]), cells.Tabs{})
		m.rows[j] = &row
	}

	return *m.rows[j]
}

// Layout computes the [Layout] of view as [Printer.Print] renders it. It
// measures the rows and does not assemble them. [Printer.Render] returns
// the same layout with the rows it measures.
func (p *Printer) Layout(view *line.View) Layout {
	gutterWidth := p.gutterWidth(p.MaxNumber(view))
	l := newLayout(view.Count(), gutterWidth)

	for idx, ln := range view.All() {
		l = l.withLine(idx, p.layLine(newViewLine(view, idx, ln), gutterWidth, true).layout)
	}

	return l
}

// newLayout creates a new [Layout] with room for count lines behind a
// gutter gutterWidth cells wide.
func newLayout(count, gutterWidth int) Layout {
	return Layout{
		lines:       make([]lineLayout, 0, count),
		indices:     make([]int, 0, count),
		starts:      make([]int, 1, count+1),
		gutterWidth: gutterWidth,
	}
}

// withLine returns l with ll, the row structure of line idx of the
// content, after the lines it holds. The lines come in ascending order.
func (l Layout) withLine(idx int, ll lineLayout) Layout {
	l.width = max(l.width, ll.width)
	l.lines = append(l.lines, ll)
	l.indices = append(l.indices, idx)
	l.starts = append(l.starts, l.starts[len(l.starts)-1]+ll.rows)

	return l
}

// laidLine is one line as the printer lays it out behind the gutter. It
// holds the wrapped rows of the content and the blocks of annotation rows
// above and below each of them, as [Printer.annotationRows] returns them.
// Its layout is the row structure those rows give the line. A line that
// [Printer.layLine] lays out without its measures has the zero layout.
type laidLine struct {
	pieces []string
	above  [][]string
	below  [][]string
	layout lineLayout
}

// layLine renders the content of vl, wraps it to the printer width, and
// renders its annotation rows. With measure set, it also computes the row
// structure of the line from those rows. [Printer.Layout] keeps the
// structure, and [Printer.renderLine] writes the rows, so both count the
// same rows.
//
// The measures do not change a row. Without measure, layLine thus skips
// the work that only the row structure reads.
func (p *Printer) layLine(vl viewLine, gutterWidth int, measure bool) laidLine {
	// The content wraps as the rendered line does, styles included,
	// because the transform of a style can change the shown text. The wrap
	// is ANSI-aware and measures the shown cells.
	rendered, runs := p.renderRuns(vl)
	w := wrappedLine{pieces: p.wrapContent(rendered, gutterWidth)}

	// The annotations and the row structure read the columns each row
	// shows. A line with neither leaves its rows unmapped.
	if measure || len(vl.row.Annotations) > 0 {
		w = mapRows(vl.row.Width, rendered, runs, w.pieces)
	}

	laid := laidLine{
		pieces: w.pieces,
		above:  p.annotationRows(vl, gutterWidth, line.Above, w),
		below:  p.annotationRows(vl, gutterWidth, line.Below, w),
	}

	if !measure {
		return laid
	}

	ll := lineLayout{
		clip:    vl.clip,
		shown:   w.shown,
		cols:    w.starts,
		offsets: make([]int, len(w.pieces)),
	}

	ll.shown.measures = &shownMeasures{}

	for j, piece := range w.pieces {
		ll.rows += len(rowsAt(laid.above, j))
		ll.offsets[j] = ll.rows
		ll.rows += 1 + len(rowsAt(laid.below, j))
		ll.width = max(ll.width, gutterWidth+lipgloss.Width(piece))
	}

	for _, block := range slices.Concat(laid.above, laid.below) {
		for _, row := range block {
			ll.width = max(ll.width, gutterWidth+lipgloss.Width(row))
		}
	}

	laid.layout = ll

	return laid
}

// wrappedLine is the content of one line wrapped to the printer width.
type wrappedLine struct {
	pieces []string  // The wrapped rows of the rendered content.
	starts []int     // The column of the content at which each piece begins.
	ends   []int     // The column of the content after the last rune each piece shows.
	shown  shownLine // The shown text of the line.
}

// mapRows returns pieces with the columns of the content each piece shows.
// The pieces are the rows the wrap cut from rendered, the rendered content
// of a line that holds contentLen columns. The slice runs holds the runs
// that style rendered.
func mapRows(contentLen int, rendered string, runs []runSpan, pieces []string) wrappedLine {
	// The wrap cuts the pieces from the shown text of the line, so each
	// piece matches the shown text at the offset where it begins. The runs
	// then map each offset back to a column of the content. A transform
	// that rewrites its text thus does not shift a column outside the run
	// that it styles.
	plain := make([]string, len(pieces))
	for i, piece := range pieces {
		plain[i] = ansi.Strip(piece)
	}

	shownText := ansi.Strip(rendered)
	shown := []rune(shownText)

	offsets, endOffsets := rowBounds(shownText, plain)
	starts := make([]int, len(offsets))
	ends := make([]int, len(endOffsets))

	for i, offset := range offsets {
		starts[i] = sourceCol(runs, shown, offset, contentLen)
		ends[i] = sourceCol(runs, shown, endOffsets[i], contentLen)
	}

	return wrappedLine{
		pieces: pieces,
		starts: starts,
		ends:   ends,
		shown: shownLine{
			text:       shownText,
			runs:       runs,
			starts:     offsets,
			ends:       endOffsets,
			contentLen: contentLen,
		},
	}
}

// shownOffset returns the offset in shown, the shown text of a line, at
// which col, a column of the content, begins. It inverts [sourceCol] with
// the same runs and contentLen. It thus returns the first offset that
// sourceCol maps to col or past it. A column at or past the end of the
// content maps to the end of shown.
//
// In a run that shows as many runes as it covers, the offset moves rune
// for rune. The first column of any other run begins where the run begins.
// It thus takes the runes a transform adds before the text of the run,
// such as an opening bracket. A later column of a run that shows its text
// verbatim begins at its rune within that text. The textAt field of
// [runSpan] holds the offset where that text starts. In a run whose
// transform rewrites the text, the shown runes match against the text of
// the run as sourceCol matches them.
func shownOffset(runs []runSpan, shown []rune, col, contentLen int) int {
	switch {
	case col <= 0 || len(runs) == 0:
		return 0
	case col >= contentLen:
		return len(shown)
	}

	// The last run that starts at or before col, which covers it. Search
	// finds the first run that starts past col, and the first run starts
	// at column 0.
	run := runs[sort.Search(len(runs), func(i int) bool { return runs[i].col > col })-1]
	if run.shownLen == run.cols {
		return run.shown + col - run.col
	}

	want := col - run.col
	if want == 0 {
		return run.shown
	}

	if run.textAt >= 0 {
		return run.shown + run.textAt + want
	}

	text := []rune(run.text)
	next := 0

	for i, r := range shown[run.shown : run.shown+run.shownLen] {
		if next >= want {
			return run.shown + i
		}

		next = skipDropped(text, nil, next, r)
		if next < len(text) && text[next] == r {
			next++
		}
	}

	return run.shown + run.shownLen
}

// sourceCol returns the column of the content at which offset in shown,
// the shown text of a line, falls. The slice runs holds the runs the line
// renders in, and contentLen is the number of columns of the content.
// Offset 0 is column 0, and an offset at or past the end of shown is
// contentLen.
//
// The run that shows the rune at offset decides the column. The column
// lies in the run or immediately past it. A run that shows as many runes
// as it covers maps rune for rune, as a style that only colors its text or
// changes its case does. A run that shows its text verbatim among runes a
// transform adds maps rune for rune from the textAt field of [runSpan].
// That field holds the offset where the text starts. An added rune before
// the text takes the first column of the run, and one after it takes the
// column past the run. In a run whose transform rewrites the text, the
// shown runes before offset match against the text of the run as
// [rowBounds] matches pieces.
func sourceCol(runs []runSpan, shown []rune, offset, contentLen int) int {
	switch {
	case offset <= 0:
		return 0
	case offset >= len(shown):
		return contentLen
	}

	// The last run that starts at or before offset, which shows the rune
	// there. Search finds the first run that starts past offset, and the
	// first run starts at offset 0.
	run := runs[sort.Search(len(runs), func(i int) bool { return runs[i].shown > offset })-1]
	if run.shownLen == run.cols {
		return run.col + offset - run.shown
	}

	if run.textAt >= 0 {
		return run.col + min(max(offset-run.shown-run.textAt, 0), run.cols)
	}

	text := []rune(run.text)
	next := 0

	// The shown text comes before the wrap, so it keeps the runes the
	// wrapper drops after a space, and no rune counts as a tail.
	for _, r := range shown[run.shown:offset] {
		next = skipDropped(text, nil, next, r)
		if next < len(text) && text[next] == r {
			next++
		}
	}

	return run.col + min(next, run.cols)
}

// shownCol returns the column of the content that the rune at offset in
// shown, the shown text of a line, shows. It is the column [sourceCol]
// returns, kept inside the run that shows the rune. A rune a transform
// adds after the text of a run thus takes the last column of the run.
// [sourceCol] gives such a rune the column past the run.
func shownCol(runs []runSpan, shown []rune, offset, contentLen int) int {
	col := sourceCol(runs, shown, offset, contentLen)
	if len(runs) == 0 {
		return col
	}

	run := runs[max(0, sort.Search(len(runs), func(i int) bool { return runs[i].shown > offset })-1)]

	return max(run.col, min(col, run.col+run.cols-1))
}

// nbsp is the non-breaking space, the one Unicode space the wrapper keeps
// at a break.
const nbsp = '\u00a0'

// isBreakSpace reports whether r is a space the wrapper drops at a break:
// any Unicode space but [nbsp].
func isBreakSpace(r rune) bool {
	return unicode.IsSpace(r) && r != nbsp
}

// rowBounds returns the rune offset in text at which each piece of its
// wrapped form begins. It also returns the offset after the last rune of
// text that each piece shows. It matches the runes of each piece against
// text in order, and skips the runes of text the wrapper drops.
//
// The wrapper drops every Unicode space but [nbsp] at a break and at the
// end of the text. From a grapheme cluster that starts with such a space
// outside ASCII, it keeps at most the space and drops the runes after it
// wherever the cluster falls. The first piece begins after any leading
// spaces the wrapper drops. The wrapper drops them when the first word
// does not fit beside them.
//
// The caller escapes the text, so a tab never reaches rowBounds. The
// content of a line shows a tab as its control picture, or as the spaces
// up to its tab stop with [WithTabWidth]. The text of an error shows it as
// the spaces [go.jacobcolvin.com/niceyaml/escape.Tabs] puts in its place.
func rowBounds(text string, pieces []string) ([]int, []int) {
	runes := []rune(text)
	tails := spaceTails(text, len(runes))
	starts := make([]int, len(pieces))
	ends := make([]int, len(pieces))
	next := 0

	for i, piece := range pieces {
		for j, r := range piece {
			next = skipDropped(runes, tails, next, r)

			if j == 0 {
				starts[i] = next
			}

			if next < len(runes) && runes[next] == r {
				next++
			}
		}

		if piece == "" {
			starts[i] = next
		}

		// The spaces the wrapper drops after the piece come after next, so
		// the piece ends before them.
		ends[i] = next
	}

	return starts, ends
}

// spaceTails marks the runes of text that follow the first rune of a
// grapheme cluster starting with a break space outside ASCII. The text
// holds n runes. The wrapper segments text into clusters wherever a rune
// outside ASCII starts one, and it takes each ASCII byte alone. It thus
// keeps a rune after an ASCII space, such as a combining mark.
func spaceTails(text string, n int) []bool {
	tails := make([]bool, n)
	col := 0

	for off := 0; off < len(text); {
		r, size := utf8.DecodeRuneInString(text[off:])
		if r < utf8.RuneSelf || !isBreakSpace(r) {
			off += size
			col++

			continue
		}

		cluster, _ := ansi.FirstGraphemeCluster(text[off:], ansi.GraphemeWidth)
		count := utf8.RuneCountInString(cluster)

		for i := col + 1; i < col+count; i++ {
			tails[i] = true
		}

		off += len(cluster)
		col += count
	}

	return tails
}

// skipDropped returns the index of the first rune of runes at or after
// next that r can match. It skips every break space other than r, and
// every rune that tails marks. The wrapper always drops the runes that
// tails marks. A nil tails does not mark any rune.
func skipDropped(runes []rune, tails []bool, next int, r rune) int {
	for next < len(runes) {
		tail := next < len(tails) && tails[next]
		if !tail && (runes[next] == r || !isBreakSpace(runes[next])) {
			break
		}

		next++
	}

	return next
}

// rowIndex returns the index of the row that holds col, given the column
// at which each row begins. The row is the last one that begins at or
// before col, or the first row when col comes before them all.
func rowIndex(starts []int, col int) int {
	// Search finds the first row that begins past col. It compares with >
	// rather than searching for col+1, which overflows at [math.MaxInt].
	return max(0, sort.Search(len(starts), func(i int) bool { return starts[i] > col })-1)
}

// Rows returns the number of rows the view takes.
func (l Layout) Rows() int {
	if len(l.starts) == 0 {
		return 0
	}

	return l.starts[len(l.starts)-1]
}

// Count returns the number of lines the layout holds, the
// [line.View.Count] of the view it came from.
func (l Layout) Count() int {
	return len(l.lines)
}

// position returns the position of line i of the content among the lines
// the layout holds, and whether the layout holds that line.
func (l Layout) position(i int) (int, bool) {
	return slices.BinarySearch(l.indices, i)
}

// LineRows returns the number of rows line i of the content takes. The
// line takes one row for each wrapped piece of its content and one for
// each row its styled annotations take. A line the layout does not hold
// takes zero rows.
func (l Layout) LineRows(i int) int {
	k, ok := l.position(i)
	if !ok {
		return 0
	}

	return l.lines[k].rows
}

// LineStart returns the first row of line i of the content, and true. It
// reports false when the layout does not hold the line.
func (l Layout) LineStart(i int) (int, bool) {
	k, ok := l.position(i)
	if !ok {
		return 0, false
	}

	return l.starts[k], true
}

// LineLead returns the number of rows line i of the content takes above
// its first content row, such as the rows of the annotations above it. The
// first content row of the line is thus row [Layout.LineStart] plus
// LineLead. A line the layout does not hold has a lead of 0.
func (l Layout) LineLead(i int) int {
	k, ok := l.position(i)
	if !ok {
		return 0
	}

	return l.lines[k].offsets[0]
}

// LineAt returns the index in the content of the line that holds row, and
// true. A row before the first belongs to the first line, and a row past
// the last belongs to the last line. A scroll offset thus always names a
// line. LineAt reports false only when the layout does not hold any lines,
// so false does not mean that row lies outside the layout.
func (l Layout) LineAt(row int) (int, bool) {
	n := len(l.lines)
	if n == 0 {
		return 0, false
	}

	// The line whose first row is the last start at or before row. The
	// last entry of starts is the row count rather than a line, so the
	// lookup leaves it out.
	return l.indices[rowIndex(l.starts[:n], row)], true
}

// RowOf returns the row that holds column pos.Col of line pos.Line of the
// content, and true. The row is the content row the column wraps onto. The
// line's annotation rows sit beside the wrapped rows that hold their
// columns. The rows before the content row thus include the earlier
// wrapped rows with their annotation rows, and the annotation rows above
// the content row.
//
// A column in the spaces the wrapper dropped at a break belongs to the row
// before the break. A column past the end of the content belongs to the
// last row. A column a clipped line leaves out belongs to the row that
// holds the "..." in its place. RowOf reports false when the layout does
// not hold the line.
func (l Layout) RowOf(pos position.Position) (int, bool) {
	k, ok := l.position(pos.Line)
	if !ok {
		return 0, false
	}

	ll := l.lines[k]

	return l.starts[k] + ll.offsets[rowIndex(ll.cols, ll.col(pos.Col))], true
}

// CellOf returns the cell that column pos.Col of line pos.Line of the
// content takes on the row that [Layout.RowOf] puts it on, and true. The
// cell counts from the start of that row with the gutter left out. A
// viewer that scrolls horizontally adds [Layout.GutterWidth] to find the
// cell of a column. CellOf reports false when the layout does not hold the
// line.
//
// The cell comes from the shown text, so it counts the cells a style's
// transform adds or removes before the column. The first column of a run
// takes the cell where the run begins. The column thus covers any rune a
// transform adds before the text of the run, such as an opening bracket.
//
// A column inside a grapheme cluster takes the cell where its cluster
// starts. A column past the end of the content takes one cell for every
// column past it, as [ColWidth] counts them. On a clipped line, the cell
// counts the row the line renders as. A column the row leaves out takes
// the cell where the "..." in its place begins.
func (l Layout) CellOf(pos position.Position) (int, bool) {
	k, ok := l.position(pos.Line)
	if !ok {
		return 0, false
	}

	ll := l.lines[k]
	sl := ll.shown
	col := ll.col(max(0, pos.Col))

	offset := shownOffset(sl.runs, sl.shownRunes(), col, sl.contentLen)
	cell := sl.cellsBefore(rowIndex(ll.cols, col), offset)
	past := max(0, col-sl.contentLen)

	return cell + min(past, math.MaxInt-cell), true
}

// PositionAt returns the position in the content of the column that cell
// of row shows, and true. It inverts [Layout.LineAt], [Layout.RowOf], and
// [Layout.CellOf], so a viewer finds the content under a pointer with it.
// The cell counts from the start of the row with the gutter left out, as
// [Layout.CellOf] counts it. A viewer thus subtracts [Layout.GutterWidth]
// from a cell of the rendered row.
//
// Any cell of a grapheme cluster gives the column where the cluster
// starts. The second cell of a wide rune thus gives the column of that
// rune. [Cut] shows a cluster that an edge of a window splits as spaces in
// its style. Each of those cells gives the column of that cluster too. A
// style's transform can add runes around the run it styles, such as
// brackets. A cell that shows such a rune gives a column of that run. A
// rune before the text of the run gives its first column, and a rune after
// the text gives its last.
//
// PositionAt reports false for a cell that does not show content. Such a
// cell lies on a row outside the layout, on an annotation row, or past the
// last rune the row shows. The line ending, the spaces the wrapper dropped
// at a break, and every rune of zero width, such as a zero-width space, do
// not take a cell. PositionAt thus never returns their columns.
//
// A negative cell reports false too. The cell counts in the layout, not in
// a window that a viewer shows of it. A viewer whose gutter scrolls with
// the content subtracts [Layout.GutterWidth] from the cell of the printed
// row. A cell of the gutter thus comes out negative. A viewer that keeps
// the gutter in place and scrolls the content beside it tests for a cell
// of the gutter before it adds its scroll offset. After the offset, a cell
// of the gutter lands on content.
//
// On a line the view clips, a cell gives the column of the line it shows,
// whatever the row leaves out before it. A cell of a "..." does not show a
// column of the line, so PositionAt reports false for it.
// [line.View.Windows] returns the columns the row keeps.
func (l Layout) PositionAt(row, cell int) (position.Position, bool) {
	if row < 0 || row >= l.Rows() || cell < 0 {
		return position.Position{}, false
	}

	k := rowIndex(l.starts[:len(l.lines)], row)
	ll := l.lines[k]

	// The content rows of the line sit at the offsets, and every other row
	// of the line belongs to an annotation.
	j, ok := slices.BinarySearch(ll.offsets, row-l.starts[k])
	if !ok {
		return position.Position{}, false
	}

	sl := ll.shown
	from, to := sl.starts[j], sl.ends[j]
	cellsRow := sl.rowCells(j)

	if cell >= cellsRow.Width(to-from) {
		return position.Position{}, false
	}

	// The first rune whose cluster ends past the cell belongs to the
	// cluster that covers it.
	at := cellsRow.Start(sort.Search(to-from, func(i int) bool { return cellsRow.Width(i+1) > cell }))

	col, ok := ll.lineCol(shownCol(sl.runs, sl.shownRunes(), from+at, sl.contentLen))
	if !ok {
		return position.Position{}, false
	}

	return position.New(l.indices[k], col), true
}

// Width returns the width in cells of the widest row, gutter included,
// before the container style applies. A viewer that scrolls horizontally
// uses it to find how far the content reaches.
func (l Layout) Width() int {
	return l.width
}

// LineWidth returns the width in cells of the widest row of line i of the
// content, annotation rows and gutter included, before the container style
// applies. [Layout.Width] is the largest of these widths. A line the
// layout does not hold has width 0.
func (l Layout) LineWidth(i int) int {
	k, ok := l.position(i)
	if !ok {
		return 0
	}

	return l.lines[k].width
}

// GutterWidth returns the width in cells of the gutter on every row. A
// viewer that scrolls horizontally subtracts it from [Layout.Width] to
// find the width of the content.
func (l Layout) GutterWidth() int {
	return l.gutterWidth
}
