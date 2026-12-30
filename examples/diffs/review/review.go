package main

import (
	"context"
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"

	_ "embed"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/diff"
	"go.jacobcolvin.com/niceyaml/escape"
	"go.jacobcolvin.com/niceyaml/line"
	"go.jacobcolvin.com/niceyaml/paths"
	"go.jacobcolvin.com/niceyaml/printer"
)

// exampleBefore holds the before revision as its author wrote it, with
// padding that aligns the values of the menu. Prettier formats the YAML
// files of the examples and strips such padding, so a constant holds this
// revision instead of a file.
const exampleBefore = `---
restaurant:
  name: Café Yamüll
  opens: "07:00"
---
menu:
  - item:  "Småkakor & Kaffe"
    price: "200 kr"
  - item:  "Kanelbulle"
    price: "45 SEK"
  - item:  "Prinsesstårta"
    price: "8 EUR"
  - item:  "Kardemummabulle"
    price: "45 kr"
`

var (
	//go:embed after.yaml
	exampleAfter string

	// A [diff.Side] prints as "before" or "after". This map gives each
	// revision a file name instead.
	sides = map[diff.Side]string{diff.Before: "before.yaml", diff.After: "after.yaml"}
)

func main() {
	ctx := context.Background()
	p := printer.New()

	before := niceyaml.NewSourceFromString(exampleBefore, niceyaml.WithName(sides[diff.Before]))
	after := niceyaml.NewSourceFromString(exampleAfter, niceyaml.WithName(sides[diff.After]))

	// The second document of each revision holds the menu. The change also
	// edits the first document, but this review covers only the menu.
	menuBefore, menuAfter := before.Documents()[1], after.Documents()[1]

	// Check each revision, then mark its errors on a view of its menu.
	rule := niceyaml.Each(paths.Current().Child("menu").IndexAll(), niceyaml.ValidatorFunc(inKronor))
	errBefore := menuBefore.Validate(ctx, rule)
	errAfter := menuAfter.Validate(ctx, rule)

	viewBefore, viewAfter := menuBefore.View(), menuAfter.View()
	niceyaml.Annotate(errBefore, viewBefore)
	niceyaml.Annotate(errAfter, viewAfter)

	fmt.Println("\nCount the changes to the menu:")

	// The view of a document holds only the lines of that document, with
	// the line numbers that they have in the file. A diff of two such views
	// thus covers one document. The printed gutter and the hunk headers
	// show the line numbers of the file.
	exactResult, err := diff.Diff(ctx, viewBefore, viewAfter)
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	exact := exactResult.Stats()
	fmt.Printf("default:        +%d -%d\n", exact.Added, exact.Removed)

	// A formatter removed the padding from the after revision, so the
	// default diff counts every `item:` line as changed. A diff compares
	// the keys of two lines, and the default key is the content of the
	// line. With a key that ignores the amount of whitespace, the diff
	// counts only the edits. Such a diff also hides a change to the amount
	// of whitespace inside a quoted value. The rest of the review uses the
	// diff with this key.
	differ := diff.New(diff.WithLineKey(spacing))
	result, err := differ.Diff(ctx, viewBefore, viewAfter)
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	loose := result.Stats()
	fmt.Printf("ignore spacing: +%d -%d\n", loose.Added, loose.Removed)

	fmt.Println("\nPrint the hunks with the errors of both revisions:")

	// A diff reads the lines of its inputs and ignores their marks. Carry
	// copies the marks of each input view onto the rows of the unified
	// view that show its lines. An unchanged row shows the line of the
	// after revision, so it takes the marks of that revision alone.
	//
	// HunksOf forms a hunk around each change and around each mark, so the
	// hunks also show an error on an unchanged line.
	unified := result.Unified()
	result.Carry(unified, viewBefore, viewAfter)

	hunks := result.HunksOf(unified, 1)
	lipgloss.Println(p.Print(hunks))

	fmt.Println("\nFind the row that shows each error:")

	// A line of a revision and the row that shows it have different
	// indexes. A row is an index of the unified view, and row 0 is the
	// `---` that opens the menu document. The hunks keep the rows of the
	// unified view, but their gutter prints the line numbers of the file.
	//
	// UnifiedRow maps the line of an error to its row. A viewer can use the
	// row to scroll to the error. The Index of an Origin counts from the
	// first line of the file, because each input is the view of a Node. The
	// position of an error counts from the same line, so its Line is the
	// Index. An unchanged line has one row, so an error of either revision
	// on that line maps to the same row.
	//
	// UnifiedRow reports false for a line that its input does not hold. The
	// loop skips such an error, and it also skips an error without a
	// position.
	//
	// HunksOf forms a hunk around each error that the unified view shows,
	// so the hunks hold the row of each such error. Contains reports
	// whether the hunks hold a row.
	errs := map[diff.Side]error{diff.Before: errBefore, diff.After: errAfter}
	for _, side := range []diff.Side{diff.Before, diff.After} {
		for problem := range niceyaml.Problems(errs[side]) {
			pos, ok := problem.Position()
			if !ok {
				continue
			}

			row, ok := result.UnifiedRow(diff.Origin{Side: side, Index: pos.Line})
			if !ok {
				continue
			}

			// Each problem reports the name of its source. Here each name
			// comes from sides, but a program that names its sources after
			// files prints names that it did not write. Those names can
			// hold control characters, such as a line feed. Control draws
			// each control character as one visible rune, so a line feed
			// in a name cannot split an entry of the listing.
			name := escape.Control(problem.Name())
			fmt.Printf("%s:%d\trow %2d\tin a hunk: %t\n", name, pos.Line+1, row, hunks.Contains(row))
		}
	}

	fmt.Println("\nName the line that each changed row shows:")

	// UnifiedOrigin maps a row to the revision and the index of the line
	// that the row shows. A viewer can use them to find the line of a row
	// that a reader clicks. The index counts from the first line of the
	// file, as the positions of the errors do. UnifiedOrigin reports false
	// for a row outside the view, such as the row of a click below the last
	// line.
	for row := range hunks.All() {
		if hunks.Flag(row) == line.FlagDefault {
			continue
		}

		origin, ok := result.UnifiedOrigin(row)
		if !ok {
			continue
		}

		fmt.Printf("row %2d\t%s:%d\n", row, sides[origin.Side], origin.Index+1)
	}

	fmt.Println("\nPrint the revisions side by side:")

	// Result.Before and Result.After return panes of equal length. When a
	// run of changes holds more lines in one revision, empty lines fill the
	// pane of the other revision. Each pane shows every line of the menu
	// document in its revision and takes the marks of that revision.
	//
	// PrintSideBySide prints line i of one pane beside line i of the other.
	// When a line has an error below it in only one pane, the other pane
	// gets a blank row beside the error.
	left, right := result.Before(), result.After()
	result.Carry(left, viewBefore, viewAfter)
	result.Carry(right, viewBefore, viewAfter)
	lipgloss.Println(p.PrintSideBySide(left, right))
}

// spacing is a line key for [diff.WithLineKey] that ignores changes in the
// amount of whitespace inside a line. The key keeps the indentation of the
// line. In the text after the indentation, it replaces each run of
// whitespace with one space, and it drops the whitespace at the end.
//
// Unlike diff -b, a diff with this key compares the indentation exactly,
// because the indentation carries meaning in YAML. The key decides only
// which lines are equal, so the diff shows each line as its revision wrote
// it.
func spacing(l *line.Line) string {
	text := l.Content()
	body := strings.TrimLeft(text, " ")

	return text[:len(text)-len(body)] + strings.Join(strings.Fields(body), " ")
}

// inKronor rejects a menu item whose price is not in kr.
func inKronor(ctx context.Context, n *niceyaml.Node) error {
	pricePath := paths.Current().Child("price")

	price, err := n.DecodeAt[string](ctx, pricePath)
	if err != nil {
		return fmt.Errorf("decode price: %w", err)
	}

	if !strings.HasSuffix(price, " kr") {
		return niceyaml.NewError("price is not in kr", niceyaml.AtPath(pricePath))
	}

	return nil
}
