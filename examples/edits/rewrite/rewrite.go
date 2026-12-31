package main

import (
	"context"
	"fmt"
	"time"

	"charm.land/lipgloss/v2"

	_ "embed"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/diff"
	"go.jacobcolvin.com/niceyaml/edit"
	"go.jacobcolvin.com/niceyaml/paths"
	"go.jacobcolvin.com/niceyaml/printer"
)

var (
	//go:embed demo.yaml
	example string

	restaurantPath = paths.Doc().Child("restaurant")
	closePath      = restaurantPath.Child("hours", "close")
)

func main() {
	ctx := context.Background()
	source := niceyaml.NewSourceFromString(example, niceyaml.WithName("demo.yaml"))
	p := printer.New()

	// A Doc edits one document, so New takes the document of the source.
	doc, err := source.Document()
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	d, err := edit.New(doc)
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	// A label names the edits of an Apply in error messages and in the list
	// of removals. The edits with this label upgrade the file to v2, so
	// the label is that version.
	label := edit.WithLabel("v2")

	// Apply calls the Func once on each place that the path selects, so
	// one wildcard path renames the key of every item on the menu.
	err = d.Apply(ctx, paths.MustParse("$.menu.*[*].cost"), func(_ context.Context, n *edit.Node) error {
		return n.SetKey("price")
	}, label)
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	// An Apply at the root reaches any place through At, including a place
	// that does not hold a value yet.
	err = d.Apply(ctx, paths.Doc(), func(ctx context.Context, root *edit.Node) error {
		// Move takes the value and its comment to the new path. It also
		// deletes one of the two blank lines around wifi, so one blank
		// line still separates restaurant from menu.
		err := root.At(paths.Doc().Child("wifi")).Move(restaurantPath.Child("wifi"))
		if err != nil {
			return err
		}

		// Set creates the key at the indent of the other keys of
		// restaurant.
		currency := root.At(restaurantPath.Child("currency"))

		err = currency.Set(ctx, "SEK")
		if err != nil {
			return err
		}

		// The same node writes the comment of the new entry.
		err = currency.SetLineComment("ISO 4217 code")
		if err != nil {
			return err
		}

		// Remove deletes the entry with its comment, and Removals returns
		// the reason to the program.
		return root.At(restaurantPath.Child("stars")).Remove(edit.WithReason("the menu board does not show ratings"))
	}, label)
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	// This Apply stands in for a command such as cafe set, which writes a
	// value that its user typed. The value here is a closing time that does
	// not exist. The label names the command in the errors that the value
	// causes.
	//
	// An Apply at closePath calls the Func zero times on a file without
	// that key. So the command calls Apply at the root, and Set creates the
	// key when the file lacks it. When Set replaces a scalar with a Go
	// string, it keeps the quotes of the scalar and the comment after it.
	err = d.Apply(ctx, paths.Doc(), func(ctx context.Context, root *edit.Node) error {
		return root.At(closePath).Set(ctx, "25:00")
	}, edit.WithLabel("the cafe set command"))
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	// FileText returns the text to write back to the file. A file can hold
	// several documents, and each one that no Doc edits keeps its text.
	text, err := edit.FileText(source, d)
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	fmt.Println("\nPrint what the edits changed:")

	// The edits keep every byte that they do not target, so the diff finds
	// changes only on the lines that they edit. Hunks(1) shows each change
	// with one line of context on each side.
	edited := niceyaml.NewSourceFromString(text)

	result, err := diff.Diff(ctx, source.Lines(), edited.Lines())
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	lipgloss.Println(p.Print(result.Hunks(1)))

	fmt.Println("\nList the removals:")

	// The removal of stars holds the path of the entry and the range of its
	// key in the owner's text. A program can thus warn the owner about it.
	// The path of an entry ends in ~, which selects its key.
	for _, rm := range d.Removals() {
		fmt.Printf("line %d: %s removes %s: %s\n", rm.Range.Start.Line+1, rm.Label, rm.Path, rm.Reason)
	}

	fmt.Println("\nList the changes:")

	// Changes returns the net result of the edits. Each change holds a
	// 0-indexed range of the owner's text and the text that replaces it.
	// An editor or a review bot can thus take it as a text edit. The change
	// of the closing time replaces only the digits of the hour, because the
	// rest of the scalar and its comment do not change.
	for _, c := range d.Changes() {
		fmt.Printf("%s: %q\n", c.Range, c.Text)
	}

	fmt.Println("\nValidate the edited document:")

	// Node returns the edited document, and its errors bind in the text
	// that the owner wrote. An error keeps the path that the program
	// checked. So an error at a price binds where the owner wrote the
	// price under cost, and it shows $.menu.breakfast[0].price. An error
	// at a value that an edit wrote also names the edit by its label.
	//
	// The validator that Each returns runs affordable on every price and
	// reports each price that fails.
	prices := paths.MustParse("$.menu.*[*].price")
	rules := niceyaml.MultiValidator(
		niceyaml.Each(prices, niceyaml.ValidatorFunc(affordable)),
		niceyaml.ValidatorFunc(clock),
	)
	err = d.Node().Validate(ctx, rules)
	lipgloss.Println(p.PrintError(err))
}

// affordable rejects a price of more than 190 kr.
func affordable(ctx context.Context, n *niceyaml.Node) error {
	kr, err := n.Decode[int](ctx)
	if err != nil {
		return fmt.Errorf("decode price: %w", err)
	}

	if kr > 190 {
		// Each binds the error at the price that it checked.
		return niceyaml.NewError("costs more than 190 kr")
	}

	return nil
}

// clock rejects a closing time that is not a time of day.
func clock(ctx context.Context, n *niceyaml.Node) error {
	text, err := n.DecodeAt[string](ctx, closePath)
	if err != nil {
		return fmt.Errorf("decode closing time: %w", err)
	}

	_, err = time.Parse("15:04", text)
	if err != nil {
		return niceyaml.Invalid(err, niceyaml.AtPath(closePath))
	}

	return nil
}
