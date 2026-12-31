package main

import (
	"context"
	"embed"
	"errors"
	"fmt"

	"charm.land/lipgloss/v2"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/input"
	"go.jacobcolvin.com/niceyaml/manifest"
	"go.jacobcolvin.com/niceyaml/paths"
	"go.jacobcolvin.com/niceyaml/printer"
	"go.jacobcolvin.com/niceyaml/schema"
)

// The Go types of the kinds stand in for types that the config package of
// an app exports.

// Metadata holds the name of a manifest.
type Metadata struct {
	Name string `yaml:"name"`
}

// Cafe describes the cafe.
type Cafe struct {
	Metadata Metadata `yaml:"metadata"`
	Spec     struct {
		Title    string `yaml:"title"`
		Featured string `yaml:"featured"`
		Seats    int    `yaml:"seats"`
	} `yaml:"spec"`
}

// MenuItem is one dish on the menu.
type MenuItem struct {
	Metadata Metadata `yaml:"metadata"`
	Spec     struct {
		Dietary []string `yaml:"dietary"`
		Price   int      `yaml:"price"`
	} `yaml:"spec"`
}

// Hours holds the opening hours.
type Hours struct {
	Metadata Metadata `yaml:"metadata"`
	Spec     struct {
		Open  string `yaml:"open"`
		Close string `yaml:"close"`
	} `yaml:"spec"`
}

var (
	//go:embed config broken menu-item.v1.json
	files embed.FS

	// Each manifest of a kind that takes this option gets its name from
	// metadata.name. Two manifests of one such kind must not share a name.
	// The kinds share one option, because each keeps its names at that
	// path.
	named = manifest.NameField(paths.Doc().Child("metadata", "name"))

	// The registry holds the kinds of the app. A load routes each document
	// by its apiVersion and kind fields to the Go type of its kind. The
	// decode rejects each key that the Go type does not declare, apart
	// from apiVersion and kind.
	registry = manifest.MustNewRegistry(
		// The messages of a load name the app, such as the hint under an
		// unknown kind.
		manifest.WithAppName("cafe"),
		manifest.WithKinds(
			// A load fails when the set does not hold exactly one Cafe.
			manifest.NewKind[Cafe]("Cafe",
				named,
				manifest.Required(),
				manifest.Singleton(),
				manifest.Version("cafe.jacobcolvin.com/v1"),
			),
			manifest.NewKind[MenuItem]("MenuItem",
				named,
				manifest.Version("cafe.jacobcolvin.com/v1",
					manifest.Schema(schema.FileFS(files, "menu-item.v1.json")),
				),
			),
			// A kind lists its versions oldest first, so the last one is
			// the current version. The Go type of the kind follows the
			// layout of that version. A rewrite moves each document off
			// the deprecated version to the current one.
			manifest.NewKind[Hours]("Hours",
				named,
				manifest.Version("cafe.jacobcolvin.com/v1alpha1",
					manifest.Deprecated("cafe 2.0 removes cafe.jacobcolvin.com/v1alpha1"),
				),
				manifest.Version("cafe.jacobcolvin.com/v1"),
			),
		),
		manifest.WithCheck(featuredOnMenu),
	)
)

func main() {
	ctx := context.Background()
	p := printer.New()

	// FS reads the *.yaml and *.yml files of a directory in an fs.FS in
	// path order. A CLI passes the directory that its flag names to Path
	// instead.
	config := input.FS(files, "config")

	fmt.Println("\nLoad a directory of manifests:")

	set, err := registry.Load(ctx, config)
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	// One returns the manifest of a Singleton kind, and Get finds a
	// manifest by its name. Each also reports whether the set holds the
	// manifest. The example ignores both reports, because the load fails
	// without a Cafe and featuredOnMenu fails it without the featured item.
	cafe, _ := set.One[Cafe]()
	featured, _ := set.Get[MenuItem](cafe.Value.Spec.Featured)
	fmt.Printf("%s seats %d and features %s at %d kr.\n",
		cafe.Value.Spec.Title, cafe.Value.Spec.Seats, featured.Name, featured.Value.Spec.Price)

	// All yields the manifests of a kind in load order.
	for item := range set.All[MenuItem]() {
		fmt.Printf("%-12s %3d kr  %v\n", item.Name, item.Value.Spec.Price, item.Value.Spec.Dietary)
	}

	fmt.Println("\nPrint the warnings of a load that passes:")

	// The hours declare a deprecated version, so the load passes with a
	// warning. Warnings returns every warning of the load as one error, so
	// PrintError can print them.
	lipgloss.Println(p.PrintError(set.Warnings()))

	fmt.Println("\nFail on a warning in strict mode:")

	// WithWarningsAsErrors turns each warning into an error, so a strict
	// load in CI fails on the deprecated file before a release removes the
	// version. A report of one problem does not have a heading that counts
	// the problems.
	strict := manifest.WithWarningsAsErrors(true)
	_, err = registry.Load(ctx, config, strict)
	lipgloss.Println(p.PrintError(err, niceyaml.WithContextLines(0)))

	fmt.Println("\nAccept a deprecation with a filter:")

	// A team might accept the deprecated version of the hours until it
	// rewrites the file. The filter returns false to drop the warning about
	// that version, which it matches by the sentinel, the kind, and the
	// version. The load keeps every other warning about the hours, such as
	// one about a deprecated field. The filter runs before strict mode
	// applies, so the strict load passes and reads the hours from v1alpha1.
	acceptV1alpha1 := manifest.WithWarningFilter(func(problem *manifest.Problem) bool {
		accepted := errors.Is(problem, manifest.ErrDeprecatedVersion) && problem.Kind == "Hours" &&
			problem.Version == "cafe.jacobcolvin.com/v1alpha1"

		return !accepted
	})

	accepted, err := registry.Load(ctx, config, strict, acceptV1alpha1)
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	for hours := range accepted.All[Hours]() {
		fmt.Printf("%s hours from %s: %s to %s\n",
			hours.Name, hours.Version, hours.Value.Spec.Open, hours.Value.Spec.Close)
	}

	fmt.Println("\nReport every problem of a broken directory:")

	// A load checks every document before it returns, so one error holds
	// every problem in load order.
	broken := input.FS(files, "broken")
	_, err = registry.Load(ctx, broken)
	lipgloss.Println(p.PrintError(err, niceyaml.WithContextLines(0)))

	// The unknown kind, the duplicate name, and the missing Cafe each
	// match a sentinel of the manifest package. The schema violation
	// matches schema.ErrViolation. A program can thus branch on the cause
	// without reading the message. The *schema.Violation that
	// errors.AsType finds names the keyword that the value breaks.
	fmt.Println("Matches ErrUnknownKind:", errors.Is(err, manifest.ErrUnknownKind))
	fmt.Println("Matches ErrDuplicateName:", errors.Is(err, manifest.ErrDuplicateName))
	fmt.Println("Matches ErrMissingManifest:", errors.Is(err, manifest.ErrMissingManifest))
	fmt.Println("Matches schema.ErrViolation:", errors.Is(err, schema.ErrViolation))

	if v, ok := errors.AsType[*schema.Violation](err); ok {
		fmt.Println("Breaks the schema keyword:", v.Keyword)
	}

	fmt.Println("\nKeep the manifests that pass:")

	// Check runs the checks of Load and returns the manifests that pass
	// beside the problems, so an editor can show both. Checked.Set leaves
	// out each manifest whose document holds an error. The error about the
	// duplicate name binds in the second kanelbulle, so the set keeps the
	// first. Check returns an error for the problems even when it returns a
	// result. The example thus stops here only when the result is nil.
	checked, err := registry.Check(ctx, broken)
	if checked == nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	for o := range checked.Set().Objects() {
		fmt.Printf("%s %q from %s\n", o.Kind, o.Name, o.Original.Source().Name())
	}

	fmt.Println("\nCheck a reference across manifests:")

	// A load calls featuredOnMenu only when the documents and the checks of
	// names and counts pass. The broken directory thus never reaches it.
	// This load excludes the file of the menu. The other documents pass
	// those checks, but the cafe features a MenuItem that the set does not
	// hold. The filter keeps the warning about the deprecated hours out of
	// the report.
	withoutMenu := input.FS(files, "config", input.WithExclude("menu.yaml"))
	_, err = registry.Load(ctx, withoutMenu, acceptV1alpha1)
	lipgloss.Println(p.PrintError(err))
}

// featuredOnMenu returns an error when the cafe features an item that the
// menu does not hold. The Required and Singleton checks pass before it
// runs, so the set holds one Cafe.
func featuredOnMenu(_ context.Context, set *manifest.Set) error {
	cafe, _ := set.One[Cafe]()
	if _, ok := set.Get[MenuItem](cafe.Value.Spec.Featured); ok {
		return nil
	}

	// Bind points the error at the featured value in the file of the cafe.
	return cafe.Bind(niceyaml.NewError(
		fmt.Sprintf("no MenuItem %q", cafe.Value.Spec.Featured),
		niceyaml.AtPath(paths.Doc().Child("spec", "featured")),
	))
}
