// Package caret lays out the rows of carets that a renderer draws below a
// line to annotate its columns. A label is a run of columns to mark, with
// or without a text. A row holds carets under the columns and can show the
// text of the labels beside them.
//
// Each run of columns that labels mark gets a row of its own. The row
// holds carets under the columns of the run, then a space and the text of
// its labels. Labels that mark the same columns share their row, with
// their texts joined by "; ". A run whose labels do not have text gets a
// row of carets alone. The rows come in the order that their runs start,
// and runs that start at the same column come shorter first.
//
// Carets mark whole grapheme clusters, the characters that a user sees. A
// run that holds any column of a cluster gets one caret for each cell that
// the cluster takes. So the carets line up with the content on a line that
// holds wide, combining, or control characters. A tab takes one cell, or
// the cells up to the next tab stop when the renderer sets a tab width. A
// cluster that does not take a cell, such as a zero-width space, passes
// its mark to the next column that takes one.
//
// On a line that wraps, a run gets a row beside each wrapped row that
// shows some of its columns, and those rows come together. The text
// follows the carets beside the wrapped row that holds the start of the
// run.
package caret

import (
	"cmp"
	"slices"
	"sort"
	"strings"

	"go.jacobcolvin.com/niceyaml/escape"
	"go.jacobcolvin.com/niceyaml/internal/cells"
	"go.jacobcolvin.com/niceyaml/position"
)

// Label is a run of columns of a line to mark, with the text that names
// it.
type Label struct {
	// Text is the text beside the carets, or the empty string for a label
	// without text.
	Text string
	// Cols are the columns of the line that the label marks. A span that
	// does not hold any column of the line, such as an empty one, marks the
	// one column at its start.
	Cols position.Span
}

// Row is one row below a line that marks a run of columns.
type Row struct {
	// Marker holds the carets of the row, from the first caret to the
	// last, with a space after them when the row holds text.
	Marker string
	// Text holds the texts of the labels of the run, joined with "; " and
	// escaped by [escape.Control].
	Text string
	// Col is the column of the line that a renderer pads the row to. The
	// first caret sits under the cell where that column starts.
	Col int
}

// Rows returns the rows that mark labels below content, in the order that
// a renderer draws them. Content is the text of a line without its line
// ending. A tabWidth of 0 or less measures each tab as its one-cell
// picture. A positive tabWidth measures each tab as the cells up to the
// next multiple of tabWidth, counted from the start of content.
//
// Wrapped holds the columns of content that each wrapped row of the line
// shows, in order. The columns leave out the spaces and tabs that the wrap
// drops. An empty wrapped stands for one row that shows the whole line.
// The wrapped row that holds the end of content also holds the columns
// past that end.
//
// A label marks the columns of its span that content holds. When the span
// does not hold any column of content, as with an empty span or one past
// the end, the label marks the column at the start of the span. That
// column can lie past the end of content. A start before column zero
// counts as zero. Callers must bound the start, because Rows allocates
// memory for every column before it and a renderer pads the row out to it.
func Rows(content string, tabWidth int, labels []Label, wrapped []position.Span) []Row {
	if len(labels) == 0 {
		return nil
	}

	l := newLayout(content, tabWidth, wrapped)

	var rows []Row

	for _, r := range l.runs(labels) {
		rows = append(rows, l.rows(r)...)
	}

	return rows
}

// run is the columns that one or more labels mark, with the text of each
// of those labels that has text.
type run struct {
	texts []string
	cols  position.Span
}

// layout holds the cells of the line that [Rows] marks, and the columns
// that each wrapped row of the line shows.
type layout struct {
	row     cells.Row
	wrapped []position.Span
	// The number of columns of the content.
	width int
}

// newLayout creates a new [layout] for content, with tabWidth and wrapped
// as [Rows] takes them.
func newLayout(content string, tabWidth int, wrapped []position.Span) layout {
	width := len([]rune(content))

	if len(wrapped) == 0 {
		wrapped = []position.Span{position.NewSpan(0, width)}
	}

	return layout{row: cells.NewRow(content, cells.Tabs{Width: tabWidth}), wrapped: wrapped, width: width}
}

// runs groups labels by the columns that they mark, which [layout.marked]
// finds. The runs come in the order that they start, and runs that start
// at the same column come shorter first. The texts of a run keep the order
// of their labels.
func (l layout) runs(labels []Label) []run {
	var out []run

	index := make(map[position.Span]int)

	for _, lb := range labels {
		cols := l.marked(lb.Cols)

		i, ok := index[cols]
		if !ok {
			i = len(out)
			index[cols] = i

			out = append(out, run{cols: cols})
		}

		if lb.Text != "" {
			out[i].texts = append(out[i].texts, lb.Text)
		}
	}

	slices.SortStableFunc(out, func(a, b run) int {
		return cmp.Or(cmp.Compare(a.cols.Start, b.cols.Start), cmp.Compare(a.cols.End, b.cols.End))
	})

	return out
}

// marked returns the columns that a label with the span cols marks, as
// [Rows] describes. The result holds at least one column and starts at
// column zero or later.
func (l layout) marked(cols position.Span) position.Span {
	start := max(0, cols.Start)
	end := min(cols.End, l.width)

	if end <= start {
		end = start + 1
	}

	return position.NewSpan(start, end)
}

// piece is one row of a run, with the index of the wrapped row that it
// sits beside.
type piece struct {
	row Row
	at  int
}

// rows returns the rows that mark r. Each wrapped row that has carets of r
// under it gets a caret row. The text of r follows the carets beside the
// wrapped row that holds the start of r. That wrapped row might not have
// any carets, as when the start falls on a space or a tab that the wrap
// drops. The text then gets a row of its own, where it follows the carets
// that [layout.single] draws at the start. A run that has neither text nor
// a caret row gets the row of layout.single alone.
func (l layout) rows(r run) []Row {
	start := r.cols.Start

	marks := make([]bool, r.cols.End)
	for col := start; col < r.cols.End; col++ {
		marks[col] = true
	}

	pieces := l.cut(l.render(marks))
	text := escape.Control(strings.Join(r.texts, "; "))
	at := l.rowOf(start)

	i := slices.IndexFunc(pieces, func(p piece) bool { return p.at >= at })

	switch {
	case i >= 0 && pieces[i].at == at:
		if text != "" {
			pieces[i].row.Marker += " "
			pieces[i].row.Text = text
		}

	case text != "" || len(pieces) == 0:
		single := piece{row: l.single(start), at: at}
		if text != "" {
			single.row.Marker += " "
			single.row.Text = text
		}

		if i < 0 {
			i = len(pieces)
		}

		pieces = slices.Insert(pieces, i, single)
	}

	out := make([]Row, 0, len(pieces))
	for _, p := range pieces {
		out = append(out, p.row)
	}

	return out
}

// rowOf returns the index of the wrapped row that holds col. That row is
// the last one that starts at or before col, or the first one when every
// row starts after col.
func (l layout) rowOf(col int) int {
	// The search finds the first row that starts after col. It compares
	// with > because a search for col+1 overflows at [math.MaxInt].
	return max(0, sort.Search(len(l.wrapped), func(i int) bool { return l.wrapped[i].Start > col })-1)
}

// single returns the row that marks col alone, with the carets that
// [layout.render] draws for it. A column past the end of the content gets
// one caret. A column that no wrapped row shows also gets one caret,
// because it does not take a cell of the output. Such a column holds a
// space or a tab that the wrap drops at a break.
func (l layout) single(col int) Row {
	if col < l.width && !l.shown(col) {
		return Row{Col: col, Marker: "^"}
	}

	marks := make([]bool, col+1)
	marks[col] = true

	return Row{Col: col, Marker: strings.Trim(l.render(marks), " ")}
}

// shown reports whether a wrapped row shows col.
func (l layout) shown(col int) bool {
	return slices.ContainsFunc(l.wrapped, func(w position.Span) bool {
		return w.Contains(col)
	})
}

// cut splits carets, the caret row of the whole line, at the wrapped rows.
// It returns, in order, one piece for each wrapped row that holds a caret.
// The wrapped row that holds the end of the content runs to the end of
// carets, so its piece holds the carets past the end of the content.
func (l layout) cut(carets string) []piece {
	var pieces []piece

	for r, w := range l.wrapped {
		lo := min(max(0, w.Start), l.width)
		hi := min(max(lo, w.End), l.width)

		// A wrapped row can start inside a grapheme cluster when the wrap
		// drops the space that begins the cluster and keeps the rest, such
		// as a combining accent. The carets of the whole cluster sit at the
		// space. So the cells of the wrapped row start at the first cluster
		// that starts on it.
		lo = l.row.Next(lo)
		from, to := l.row.Width(lo), l.row.Width(l.row.Next(hi))

		if hi == l.width {
			to = len(carets)
		}

		cut := carets[min(from, len(carets)):min(max(from, to), len(carets))]

		i := strings.IndexByte(cut, '^')
		if i < 0 {
			continue
		}

		// A renderer pads the row to Col, so Marker leaves out the padding
		// before the carets.
		pieces = append(pieces, piece{
			row: Row{
				Col:    l.row.Col(lo, from+i),
				Marker: strings.TrimRight(cut[i:], " "),
			},
			at: r,
		})
	}

	return pieces
}

// render renders marks as a row under the content, with one byte per cell.
// Each cell of a marked column gets a caret, and every other cell gets a
// space. The first column of a grapheme cluster takes all the cells of the
// cluster. The other columns of the cluster do not take a cell. A column
// past the end of the content takes one cell.
//
// A mark on any column of a cluster puts carets under the whole cluster. A
// cluster that does not take a cell, such as a zero-width space, does not
// have a cell to put a caret under. Its mark moves to the next column that
// takes a cell, which can lie past the end of the content.
func (l layout) render(marks []bool) string {
	marks = slices.Clone(marks)
	for col, marked := range marks {
		if marked {
			marks[l.row.Start(col)] = true
		}
	}

	for col := 0; col < len(marks); col++ {
		if !marks[col] || l.row.Start(col) != col || l.row.Cells(col) > 0 {
			continue
		}

		next := col + 1
		for l.row.Cells(next) == 0 {
			next++
		}

		// A mark can move past the last column of marks, so marks grows to
		// hold it.
		if next >= len(marks) {
			marks = append(marks, make([]bool, next+1-len(marks))...)
		}

		marks[next] = true
	}

	var sb strings.Builder

	for col, marked := range marks {
		cell := " "
		if marked {
			cell = "^"
		}

		sb.WriteString(strings.Repeat(cell, l.row.Cells(col)))
	}

	return sb.String()
}
