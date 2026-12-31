package main

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"

	_ "embed"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/finder"
	"go.jacobcolvin.com/niceyaml/line"
	"go.jacobcolvin.com/niceyaml/printer"
	"go.jacobcolvin.com/niceyaml/style/kind"
	"go.jacobcolvin.com/niceyaml/style/theme"
)

// width and height size the window of the viewer. The width counts cells,
// and the height counts rows.
const (
	width  = 40
	height = 7
)

//go:embed demo.yaml
var example string

func main() {
	source := niceyaml.NewSourceFromString(example)

	// The Charm theme paints a surface behind every token.
	p := printer.New(printer.WithStyles(theme.Charm()))

	doc, err := source.Document()
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	// By default, a finder ignores case and diacritics, so "raksmorgas"
	// finds the lunch item that the menu spells "Räksmörgås".
	idx := finder.New().Load(source.Lines())
	dish := idx.Find("raksmorgas")[0]
	lemon := idx.Find("lemon")[0]

	// The annotation above the dish takes a row of its own, and that row
	// does not show any content of the source.
	view := source.View()
	view.BlendOverlay(kind.GenericHighlight, dish, lemon)
	view.Annotate(line.Annotation{
		Content:   "Dagens lunch",
		Kind:      kind.TextOK,
		Placement: line.Above,
	}, dish)

	fmt.Println("\nCount the rows of a wrapped view:")

	// Render returns the rows of the view with the layout that measures
	// them, from one pass over the view. A long line takes a row for each
	// piece it wraps into, and an annotation takes a row of its own. Rows
	// count from 0. The output numbers lines and columns from 1, as the
	// gutter numbers lines.
	wrapped := p.With(printer.WithWrapWidth(width))
	rendered := wrapped.Render(view)
	layout := rendered.Layout()
	fmt.Printf("%d lines take %d rows at a width of %d cells.\n", layout.Count(), layout.Rows(), width)

	for i := range view.All() {
		if n := layout.LineRows(i); n > 1 {
			start, _ := layout.LineStart(i) // A line that takes rows starts on one.
			fmt.Printf("Line %d takes rows %d to %d.\n", i+1, start, start+n-1)
		}
	}

	fmt.Println("\nScroll to a search match:")

	// RowOf gives the row that a position lands on. The viewer centers the
	// window on that row, and clamp keeps the window inside the rows of the
	// view. RowOf reports false for a line that the view does not hold. A
	// view of only some lines can leave out the line of the match.
	dishRow, ok := layout.RowOf(dish.Start)
	if !ok {
		return
	}

	top := clamp(dishRow-height/2, layout.Rows()-height)

	// The rendered rows leave out the container of the printer, so row n
	// of the rows is row n of the layout. Each row is as wide as its
	// content. Pad adds spaces in kind.Text up to the width of the window,
	// so the surface of the theme covers the whole row. When the view takes
	// fewer rows than height, the example draws a shorter window.
	rows := rendered.Rows()
	rows = rows[top:min(top+height, len(rows))]

	for i, row := range rows {
		rows[i] = p.Pad(row, width)
	}

	frame(rows)

	// LineAt maps a row back to its line, such as for a status bar. Each
	// row of a wrapped line belongs to that line, and the row of an
	// annotation belongs to the line that it annotates. LineAt reports
	// false only for a view without lines.
	first, _ := layout.LineAt(top)
	last, _ := layout.LineAt(top + height - 1)
	fmt.Printf("Lines %d to %d of %d.\n", first+1, last+1, layout.Count())

	fmt.Println("\nScroll sideways to a search match:")

	// Without wrapping, the content of each line takes one row, and long
	// lines run past the window. An annotation still takes a row of its
	// own. The first row of this window is the row of the annotation above
	// the dish. It looks empty because the text of the annotation ends to
	// the left of the window.
	//
	// The viewer keeps the gutter in place and scrolls the content beside
	// it, until the match ends at the right edge of the window. CellOf
	// counts cells from the end of the gutter. The scroll offset is thus
	// the cell of the end of the match less the room beside the gutter.
	rendered = p.Render(view)
	layout = rendered.Layout()
	gutter := layout.GutterWidth()
	room := width - gutter
	lemonRow, ok := layout.RowOf(lemon.Start)
	if !ok {
		return
	}

	// RowOf reported that the layout holds the line, so CellOf finds it
	// too.
	lemonEnd, _ := layout.CellOf(lemon.End)
	left := clamp(lemonEnd-room, layout.Width()-gutter-room)
	top = clamp(lemonRow-height/2, layout.Rows()-height)

	from, to := gutter+left, gutter+left+room
	rows = rendered.Rows()
	rows = rows[top:min(top+height, len(rows))]

	for i, row := range rows {
		// Cut keeps every escape sequence of the row. So text in the window
		// keeps its color when its token starts to the left of the window.
		// Each rune in the window also keeps the cell that the layout gives
		// it. Pad fills the rest of a short row with the surface of the
		// theme.
		rows[i] = printer.Cut(row, 0, gutter) + p.Pad(printer.Cut(row, from, to), room)
	}

	frame(rows)

	fmt.Println("\nMap a click in the window to a path:")

	// A click names a row of the window and a cell inside its frame, both
	// counted from 0. The left edge of this window splits the cucumber
	// emoji in the note of Köttbullar. Cut shows the part of the emoji
	// inside the window as a space in its style. That space is cell 6 of
	// row 6, and PositionAt gives the column of the emoji for it. The lemon
	// match and the width of the window set that edge, so after a change to
	// either, the edge might not split the emoji.
	clicks := []struct{ row, cell int }{{3, 20}, {6, 8}, {6, 6}, {0, 20}, {2, 20}, {3, 2}}
	for _, c := range clicks {
		at := fmt.Sprintf("Row %d, cell %2d:", c.row, c.cell)
		row := top + c.row

		// The gutter does not scroll with the content. So the viewer tests
		// for a gutter cell before it adds the scroll offset, as the doc of
		// PositionAt describes. For a gutter cell, LineAt still gives the
		// line of the row.
		i, _ := layout.LineAt(row)
		if c.cell < gutter {
			fmt.Println(at, "the gutter of line", i+1)

			continue
		}

		// PositionAt counts cells from the end of the gutter, as CellOf
		// does. It reports false for a cell of an annotation row and for
		// one past the end of its row.
		cell := c.cell - gutter
		pos, ok := layout.PositionAt(row, left+cell)
		if !ok {
			fmt.Println(at, "no content beside line", i+1)

			continue
		}

		// A column counts runes of the line, and PathAt returns the path of
		// the innermost node at that column. PathAt reports false where the
		// column does not belong to a node, such as in a comment or a "---"
		// header.
		r := []rune(view.Line(pos.Line).Content())[pos.Col]
		path, ok := doc.PathAt(pos)
		if !ok {
			fmt.Printf("%s %q on line %d, outside any node\n", at, r, pos.Line+1)

			continue
		}

		fmt.Printf("%s %q at %s, in %s\n", at, r, pos.OneBased(), path)
	}
}

// clamp keeps a scroll offset between 0 and limit, inclusive. A window
// larger than the content has a negative limit, so its offset is 0.
func clamp(offset, limit int) int {
	return max(0, min(offset, limit))
}

// frame prints rows inside a border, as a viewer draws its window.
func frame(rows []string) {
	border := lipgloss.NewStyle().Border(lipgloss.RoundedBorder())
	lipgloss.Println(border.Render(strings.Join(rows, "\n")))
}
