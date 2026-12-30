package main

import (
	"fmt"

	"charm.land/lipgloss/v2"

	_ "embed"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/finder"
	"go.jacobcolvin.com/niceyaml/printer"
	"go.jacobcolvin.com/niceyaml/style/kind"
	"go.jacobcolvin.com/niceyaml/style/theme"
)

// highlightKind is a custom [kind.Kind] for search matches. Its parent is
// [kind.GenericHighlight], so a theme that does not set highlightKind draws
// the matches in its highlight style.
const highlightKind = kind.GenericHighlight + ".match"

//go:embed demo.yaml
var example string

func main() {
	source := niceyaml.NewSourceFromString(example)

	// Create a printer with a built-in theme. The box fills the rectangle
	// around the rows with the surface color of the theme.
	p := printer.New(
		printer.WithStyles(theme.Charm()),
		printer.WithBox(true),
	)

	// Finders ignore case and diacritics by default.
	f := finder.New()

	// Load the source lines to build a search index.
	idx := f.Load(source.Lines())

	// Find all occurrences of "cafe" in the source.
	results := idx.Find("cafe")

	// Highlight the matches on a view of the source.
	view := source.View()
	view.AddOverlay(highlightKind, results...)

	fmt.Println("\nPrint with matches highlighted:")
	lipgloss.Println(p.Print(view))

	fmt.Println("\nMatch characters exactly:")

	// A fold makes a search ignore one kind of difference, such as case.
	// The finder.Exact option turns off every built-in fold, so "Café"
	// finds "Café", but "cafe" does not.
	exact := finder.New(finder.Exact()).Load(source.Lines())

	for _, search := range []string{"cafe", "Café"} {
		fmt.Printf("%q matches: %d\n", search, len(exact.Find(search)))
	}

	fmt.Println("\nFold case but keep diacritics:")

	// Each built-in fold has an option that turns it on or off, such as
	// finder.WithDiacriticFold. Without the diacritic fold, "CAFÉ" finds
	// "Café", but "cafe" does not.
	cased := finder.New(finder.WithDiacriticFold(false)).Load(source.Lines())

	for _, search := range []string{"cafe", "CAFÉ"} {
		fmt.Printf("%q matches: %d\n", search, len(cased.Find(search)))
	}
}
