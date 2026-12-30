package main

import (
	"context"
	"errors"
	"fmt"

	"charm.land/lipgloss/v2"

	_ "embed"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/diff"
	"go.jacobcolvin.com/niceyaml/edit"
	"go.jacobcolvin.com/niceyaml/paths"
	"go.jacobcolvin.com/niceyaml/printer"
)

//go:embed demo.yaml
var example string

// milk is the milk entry of the menu. Each drink reads the entry through
// an alias.
type milk struct {
	Name string `yaml:"name"`
	Cost int    `yaml:"cost"`
}

func main() {
	ctx := context.Background()
	source := niceyaml.NewSourceFromString(example, niceyaml.WithName("demo.yaml"))
	p := printer.New()

	doc, err := source.Document()
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	// WithProtected protects the type fields from the edits of each Apply
	// without WithoutProtection. The type fields tell a loader what the
	// document holds.
	d, err := edit.New(doc, edit.WithProtected(paths.Doc().Child("apiVersion"), paths.Doc().Child("kind")))
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	// The show function prints a diff from the text of the file to the
	// edited text of the Doc.
	show := func() {
		text, err := edit.FileText(source, d)
		if err != nil {
			lipgloss.Println(p.PrintError(err))

			return
		}

		edited := niceyaml.NewSourceFromString(text)

		result, err := diff.Diff(ctx, source.Lines(), edited.Lines())
		if err != nil {
			lipgloss.Println(p.PrintError(err))

			return
		}

		lipgloss.Println(p.Print(result.Hunks(1)))
	}

	// An Apply with this label names its edits "v2" in its error messages.
	label := edit.WithLabel("v2")
	drinks := paths.MustParse("$.drinks[*]")

	fmt.Println("\nRoll back an Apply that fails:")

	// The rename of cost to price succeeds in the Kaffe. It fails in the
	// Latte, which already holds a price. Each Apply is one transaction, so
	// the Doc drops the rename in the Kaffe too.
	err = d.Apply(ctx, drinks, func(_ context.Context, n *edit.Node) error {
		return n.At(paths.Current().Child("cost")).SetKey("price")
	}, label)
	lipgloss.Println(p.PrintError(err))
	fmt.Println("Edited:", d.Edited())

	fmt.Println("\nEdit a shared value through each alias:")

	// Both drinks read the milk through the alias *oat, so the first call
	// raises the cost of the milk for every drink. The calls act in order,
	// so the call for the Latte reads the cost that the first call wrote
	// and raises it again. A price rise does not belong to the migration
	// to v2, so it takes a label of its own.
	err = d.Apply(ctx, drinks, func(ctx context.Context, n *edit.Node) error {
		cost := n.At(paths.Current().Child("milk", "cost"))

		amount, err := cost.Decode[int](ctx)
		if err != nil {
			return fmt.Errorf("decode milk cost: %w", err)
		}

		return cost.Set(ctx, amount+1)
	}, edit.WithLabel("the price rise"))
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	cost, err := d.Node().At(paths.MustParse("$.milk.cost"))
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	amount, err := cost.Decode[int](ctx)
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	fmt.Println("The milk costs", amount)

	fmt.Println("\nProtect the type fields:")

	// A path that selects more than one value skips each protected value, so
	// this wildcard at the root does not visit the type fields.
	err = d.Apply(ctx, paths.Doc().ChildAll(), func(_ context.Context, n *edit.Node) error {
		fmt.Println("visit", n.Path())

		return nil
	})
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	// A Func still reaches a protected value through At, and each edit
	// there fails with ErrProtected. The program declares the protected
	// values, so the file is not at fault, and IsInvalid reports false.
	err = d.Apply(ctx, paths.Doc(), func(ctx context.Context, root *edit.Node) error {
		return root.At(paths.Doc().Child("kind")).Set(ctx, "Meny")
	}, label)
	lipgloss.Println(p.PrintError(err))
	fmt.Println("Protected:", errors.Is(err, edit.ErrProtected), "Invalid:", niceyaml.IsInvalid(err))

	fmt.Println("\nWrite a protected value:")

	// The program owns the type fields. In a separate Apply, it writes the
	// version that its edits migrate the file to. WithoutProtection lifts
	// the protection for that Apply alone, so the next Apply without the
	// option protects the fields again.
	version := paths.Doc().Child("apiVersion")

	err = d.Apply(ctx, version, func(ctx context.Context, n *edit.Node) error {
		return n.Set(ctx, "cafe.jacobcolvin.com/v2")
	}, label, edit.WithoutProtection())
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	stamp, err := d.Node().At(version)
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	apiVersion, err := stamp.Decode[string](ctx)
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	fmt.Println("The file declares", apiVersion)

	fmt.Println("\nReplace an anchored value:")

	// The milk entry defines the anchor that both drinks read. A Set there
	// keeps the anchor and writes the new value after it, so both drinks
	// read the new milk. The Set replaces the whole value, so it drops the
	// comment after the old cost.
	err = d.Apply(ctx, paths.Doc().Child("milk"), func(ctx context.Context, n *edit.Node) error {
		m, err := n.Decode[milk](ctx)
		if err != nil {
			return fmt.Errorf("decode milk: %w", err)
		}

		m.Name = "Havremjölk Barista"

		return n.Set(ctx, m)
	}, label)
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	name, err := d.Node().At(paths.MustParse("$.drinks[1].milk.name"))
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	latte, err := name.Decode[string](ctx)
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	fmt.Println("The Latte takes", latte)
	show()

	fmt.Println("\nRemove an anchored value:")

	// Both drinks still read the milk through their aliases, and the edit
	// package does not write a copy of the milk at an alias. So the Remove
	// fails with ErrUnsupported, and the Apply does not change the Doc.
	remove := func(_ context.Context, n *edit.Node) error {
		return n.Remove()
	}

	err = d.Apply(ctx, paths.Doc().Child("milk"), remove, label)
	lipgloss.Println(p.PrintError(err))
	fmt.Println("Unsupported:", errors.Is(err, edit.ErrUnsupported))

	// The error says to first set each alias to the value that it reads,
	// and its Related field holds the path of each alias. A Set at an alias
	// replaces the alias, so after those Sets, the document does not hold
	// an alias of the milk. A refused Remove does not change the Doc or end
	// the Apply, so the Func can make the Sets and then call Remove again.
	err = d.Apply(ctx, paths.Doc().Child("milk"), func(ctx context.Context, n *edit.Node) error {
		err := n.Remove()

		ue, ok := errors.AsType[*edit.UnsupportedError](err)
		if !ok {
			return err
		}

		for _, path := range ue.Related {
			alias := n.At(path)

			m, err := alias.Decode[milk](ctx)
			if err != nil {
				return fmt.Errorf("decode milk: %w", err)
			}

			err = alias.Set(ctx, m)
			if err != nil {
				return fmt.Errorf("set milk: %w", err)
			}
		}

		return n.Remove()
	}, label)
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	// Each Apply that failed left the Doc as it was. So the diff shows only
	// the price rise, the new version, the new milk, the Sets of the
	// aliases, and the removal. The Kaffe keeps the key cost, and the milk
	// costs 7.
	show()
}
