package main

import (
	"errors"
	"fmt"
	"os"

	"charm.land/lipgloss/v2"

	_ "embed"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/escape"
	"go.jacobcolvin.com/niceyaml/paths"
	"go.jacobcolvin.com/niceyaml/printer"
	"go.jacobcolvin.com/niceyaml/style"
)

// broken leaves a flow sequence open, so the parser rejects it.
// Prettier checks the YAML files of the examples and fails on a file that
// does not parse, so broken is a constant.
const broken = `table: 7
order: [kaffe, kanelbulle
`

//go:embed demo.yaml
var example string

func main() {
	// The default styles draw on the terminal's own background, and the
	// printer does not read the terminal. The program asks whether that
	// background is dark and passes the answer to style.Default, which
	// returns the palette that is readable on it. When the program cannot
	// ask, such as in a pipe, lipgloss.HasDarkBackground returns true.
	isDark := lipgloss.HasDarkBackground(os.Stdin, os.Stdout)
	p := printer.New(printer.WithStyles(style.Default(isDark)))

	fmt.Println("\nPrint a syntax error:")

	// The source binds the parser's error at the token that the parser
	// rejects.
	_, err := niceyaml.NewSourceFromString(broken, niceyaml.WithName("order.yaml")).Document()
	lipgloss.Println(p.PrintError(err))
	fmt.Println("Matches ErrSyntax:", errors.Is(err, niceyaml.ErrSyntax))

	fmt.Println("\nPrint errors built from paths:")

	// Each niceyaml.Error here holds a path but not a source, so a check
	// can build the error without the document. A detail explains the error
	// that carries it.
	breakfast := paths.Doc().Child("menu", "breakfast")
	duplicate := niceyaml.NewError("duplicate item",
		niceyaml.AtPath(breakfast.Index(2).Child("item")),
		niceyaml.WithDetails(
			niceyaml.NewError("first listed here", niceyaml.AtPath(breakfast.Index(0).Child("item"))),
		),
	)
	currency := niceyaml.NewError("price is not in kr", niceyaml.AtPath(breakfast.Index(1).Child("price")))

	// A summary heads several problems with one message. Bind resolves each
	// path to a position in the source, and the excerpt shows the lines
	// around each position.
	source := niceyaml.NewSourceFromString(example, niceyaml.WithName("demo.yaml"))
	err = source.Bind(niceyaml.NewSummary("2 menu problems", duplicate, currency))
	lipgloss.Println(p.PrintError(err, niceyaml.WithContextLines(1)))

	fmt.Println("\nFormat the same errors as plain text:")

	// FormatError does not write escape sequences, so its output suits a
	// log.
	fmt.Println(niceyaml.FormatError(err, niceyaml.WithContextLines(0)))

	fmt.Println("\nAnnotate the whole document:")

	// Annotate marks every bound error on a view of its source.
	view := source.View()
	niceyaml.Annotate(err, view)
	lipgloss.Println(p.Print(view))

	fmt.Println("\nList each problem as a row:")

	// A detail is not a problem of its own, so Problems does not yield the
	// "first listed here" error. Name and Message return their text as
	// written, and that text can hold a control character, such as a line
	// feed. Control replaces each control character with one visible rune,
	// so each problem takes one row.
	for problem := range niceyaml.Problems(err) {
		pos, _ := problem.Position()
		path, _ := problem.Path()
		name := escape.Control(problem.Name())
		msg := escape.Control(problem.Message())
		fmt.Printf("%s:%s\t%s\t%s\n", name, pos.OneBased(), path, msg)
	}
}
