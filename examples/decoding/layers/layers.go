package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"charm.land/lipgloss/v2"

	_ "embed"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/encoder"
	"go.jacobcolvin.com/niceyaml/paths"
	"go.jacobcolvin.com/niceyaml/printer"
)

var (
	//go:embed base.yaml
	exampleBase string

	//go:embed prod.yaml
	exampleProd string
)

// config is the type that the merged document decodes into.
type config struct {
	Terrace *struct {
		Seats int `yaml:"seats"`
	} `yaml:"terrace"`
	Cafe struct {
		Name  string `yaml:"name"`
		Seats int    `yaml:"seats"`
	} `yaml:"cafe"`
	Hours struct {
		Open  string `yaml:"open"`
		Close string `yaml:"close"`
	} `yaml:"hours"`
	Wifi struct {
		Network  string `yaml:"network"`
		Password string `yaml:"password"`
	} `yaml:"wifi"`
	Currency string   `yaml:"currency"`
	Menu     []string `yaml:"menu"`
}

func main() {
	ctx := context.Background()
	p := printer.New()

	// NewSourceFromFile names a layer after its file. These layers come
	// from embedded strings, so WithName names each one.
	base := niceyaml.NewSourceFromString(exampleBase, niceyaml.WithName("base.yaml"))
	prod := niceyaml.NewSourceFromString(exampleProd, niceyaml.WithName("prod.yaml"))

	// Pass the lowest layer first, so that prod.yaml overrides base.yaml.
	// A mapping merges key by key. A sequence or a scalar replaces the
	// value of the layers below it. A null that a layer writes as ~ or null
	// removes its key.
	merged, err := niceyaml.NewSourceFromLayers(ctx, []*niceyaml.Source{base, prod})
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	fmt.Println("\nPrint the merged document:")
	lipgloss.Println(p.Print(merged.View()))

	// The merged Source holds one document, and Document returns its root.
	doc, err := merged.Document()
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	fmt.Println("\nTrace each value to the layer that set it:")

	// The recursive wildcard selects every node below the root.
	nodes, err := doc.Nodes(paths.Doc().RecursiveAll())
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	for _, node := range nodes {
		// A mapping can hold keys from several layers, so trace only
		// scalars.
		if node.Kind() != niceyaml.NodeScalar {
			continue
		}

		// Origin returns the Node that holds the value in the file of its
		// layer.
		origin, err := node.Origin()
		if err != nil {
			lipgloss.Println(p.PrintError(err))

			return
		}

		fmt.Printf("%-18s %s:%d\n", node.Path(), origin.Source().Name(), origin.Span().Start+1)
	}

	fmt.Println("\nAppend the menu of each layer:")

	err = appendMenu(ctx, base, prod)
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	fmt.Println("\nValidate the merged document:")

	// The validator reads the merged document, and its error binds in the
	// layer that set the value.
	rule := niceyaml.WithValidator(niceyaml.ValidatorFunc(closesBy8))
	_, err = merged.Decode[config](ctx, rule)
	lipgloss.Println(p.PrintError(err))

	fmt.Println("\nOverride a value from the environment:")

	late, err := environment(ctx, "23:00")
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	merged, err = niceyaml.NewSourceFromLayers(ctx, []*niceyaml.Source{base, prod, late})
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	// The error binds in the environment layer, whose positions are off. It
	// shows the path of the value without a line number or an excerpt.
	_, err = merged.Decode[config](ctx, rule)
	lipgloss.Println(p.PrintError(err))

	fmt.Println("\nDecode with an optional file:")

	// The file user.yaml does not exist, so NewSourceFromFile returns a nil
	// Source. NewSourceFromLayers skips a nil layer, so the program passes
	// the Source without a check for nil.
	user, err := niceyaml.NewSourceFromFile("user.yaml")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		lipgloss.Println(p.PrintError(err))

		return
	}

	early, err := environment(ctx, "19:00")
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	merged, err = niceyaml.NewSourceFromLayers(ctx, []*niceyaml.Source{base, prod, user, early})
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	// DecodeInto decodes into a value that already holds defaults. A field
	// that no layer sets keeps its default.
	cfg := config{Currency: "SEK"}

	err = merged.DecodeInto(ctx, &cfg, rule)
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	fmt.Printf("%s seats %d and closes at %s.\n", cfg.Cafe.Name, cfg.Cafe.Seats, cfg.Hours.Close)
	fmt.Printf("Terrace: %t, wifi: %s, currency: %s\n", cfg.Terrace != nil, cfg.Wifi.Network, cfg.Currency)
}

// appendMenu merges layers and appends the menu of each layer to the menu of
// the layers below it. It prints each dish of the merged menu with the file
// that wrote it.
func appendMenu(ctx context.Context, layers ...*niceyaml.Source) error {
	menu := paths.Doc().Child("menu")

	// MergeAppend names the sequences that add their elements to the
	// sequence below them. Every other sequence replaces the one below it.
	merged, err := niceyaml.NewSourceFromLayers(ctx, layers, niceyaml.MergeAppend(menu))
	if err != nil {
		return fmt.Errorf("merge layers: %w", err)
	}

	doc, err := merged.Document()
	if err != nil {
		return fmt.Errorf("read merged document: %w", err)
	}

	dishes, err := doc.Nodes(menu.IndexAll())
	if err != nil {
		return fmt.Errorf("select menu: %w", err)
	}

	for _, dish := range dishes {
		name, err := dish.Decode[string](ctx)
		if err != nil {
			return fmt.Errorf("decode dish: %w", err)
		}

		// The origin of an element lies in the file that wrote it, at the
		// index that the element has in that file.
		origin, err := dish.Origin()
		if err != nil {
			return fmt.Errorf("trace dish: %w", err)
		}

		fmt.Printf("%-10s %-12s %s %s\n", dish.Path(), name, origin.Source().Name(), origin.Path())
	}

	return nil
}

// environment returns a layer that stands for the values that a program reads
// from its environment. It sets the given closing time and a password.
func environment(ctx context.Context, closing string) (*niceyaml.Source, error) {
	// Encode a map that holds only the keys that the environment sets. For
	// a struct, Marshal writes each nil pointer field without omitempty as
	// null, and that null removes the value that the files set.
	data, err := encoder.Marshal(ctx, map[string]any{
		"hours": map[string]any{"close": closing},
		"wifi":  map[string]any{"password": "kanelbulle"},
	})
	if err != nil {
		return nil, fmt.Errorf("encode environment: %w", err)
	}

	// The program wrote this text, so the user cannot open it to find a
	// line that an error names. WithPositions(false) keeps the positions
	// and the lines of this layer out of every error. One of those lines
	// holds the password.
	env := niceyaml.NewSourceFromBytes(data,
		niceyaml.WithName("environment"), niceyaml.WithPositions(false))

	return env, nil
}

// closesBy8 rejects a closing time past 20:00.
func closesBy8(ctx context.Context, n *niceyaml.Node) error {
	closePath := paths.Current().Child("hours", "close")

	node, err := n.At(closePath)
	if err != nil {
		return fmt.Errorf("select closing time: %w", err)
	}

	text, err := node.Decode[string](ctx)
	if err != nil {
		return fmt.Errorf("decode closing time: %w", err)
	}

	closing, err := time.Parse("15:04", text)
	if err != nil {
		// A decode presumes the document at fault for a plain error of a
		// validator, but a direct call of closesBy8 does not. Invalid
		// declares the fault, so IsInvalid reports it for both.
		return niceyaml.Invalid(err, niceyaml.AtPath(closePath))
	}

	// Parse reads a clock time as a time on January 1 of year 0.
	lastClose := time.Date(0, time.January, 1, 20, 0, 0, 0, time.UTC)
	if closing.After(lastClose) {
		return niceyaml.NewError("closing time is past 20:00", niceyaml.AtPath(closePath))
	}

	return nil
}
