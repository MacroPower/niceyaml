package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"syscall"

	"charm.land/lipgloss/v2"

	"go.jacobcolvin.com/niceyaml/edit"
	"go.jacobcolvin.com/niceyaml/input"
	"go.jacobcolvin.com/niceyaml/manifest"
	"go.jacobcolvin.com/niceyaml/paths"
	"go.jacobcolvin.com/niceyaml/printer"
	"go.jacobcolvin.com/niceyaml/schema"
)

// MenuItem is the Go type of v1, the current version of the kind. It stands
// in for a type that the config package of an app exports. A load moves each
// document of v1beta1 to v1 before it decodes the document, so the app does
// not need a Go type for v1beta1.
type MenuItem struct {
	Metadata struct {
		Name string `yaml:"name"`
	} `yaml:"metadata"`
	Spec struct {
		Dietary []string `yaml:"dietary"`
		Price   int      `yaml:"price"`
	} `yaml:"spec"`
}

var (
	//go:embed config broken.yaml menu-item.v1.json
	files embed.FS

	spec = paths.Doc().Child("spec")

	// A kind lists its versions oldest first, so the last one is the
	// current version. The edits of each version move a document from the
	// version before it. The author of a new version thus writes only the
	// edits that move a document from the previous version.
	registry = manifest.MustNewRegistry(
		manifest.WithAppName("cafe"),
		manifest.WithMigrateHint(`run "cafe config migrate" to update this file`),
		manifest.WithKinds(manifest.NewKind[MenuItem]("MenuItem",
			manifest.NameField(paths.Doc().Child("metadata", "name")),
			// Documents of v1beta1 write the kind as Dish, its old name.
			manifest.Version("cafe.jacobcolvin.com/v1beta1", manifest.KindName("Dish")),
			// A rewrite writes the current version by default. The
			// option manifest.Written on an older version makes a
			// rewrite write that version instead. An author sets it while
			// users might go back to a release that does not read the
			// current version.
			manifest.Version("cafe.jacobcolvin.com/v1",
				manifest.Schema(schema.FileFS(files, "menu-item.v1.json")),
				manifest.Migrate(spec.Child("diet"), func(_ context.Context, n *edit.Node) error {
					return n.SetKey("dietary")
				}),
				// Each edit sees the changes of the edits before it, so
				// dietaryList finds the value under its new key.
				manifest.Migrate(spec.Child("dietary"), dietaryList),
				// A load warns about each value that an edit removes, and
				// the reason of the edit becomes a detail of the warning.
				manifest.Migrate(spec.Child("color"), func(_ context.Context, n *edit.Node) error {
					n.SetEditReason("the theme sets the menu colors")

					return n.Remove()
				}),
			),
		)),
	)
)

func main() {
	// Ctrl-C cancels ctx instead of ending the process. So does a write to
	// a closed pipe, such as the one that head leaves when it exits. The
	// next call that takes ctx then fails, and the deferred call of leave
	// removes the temporary directory.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGPIPE)
	defer stop()

	p := printer.New()

	// The default writer of Apply rewrites only the files that a Path
	// input reads from disk. The program thus copies its embedded files to
	// a temporary directory. Each message names a file by the path that
	// the input gives. So the program loads relative paths from inside
	// that directory, and the messages do not name it.
	leave, err := enterCopy(files)
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	defer leave()

	fmt.Println("\nLoad files that declare an older version:")

	// The edits of a load change a copy of the document in memory, not the
	// file. The Version of kanelbulle is thus v1beta1, which its file
	// declares.
	set, err := registry.Load(ctx, input.Path("config"))
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	listMenu(set)

	fmt.Println("\nWarn about each value that an edit removes:")

	// Warnings returns the warnings of a load that passes. The hint of
	// WithMigrateHint is the last detail of each warning that a rewrite
	// clears.
	lipgloss.Println(p.PrintError(set.Warnings()))
	fmt.Println("Matches ErrRemoved:", errors.Is(set.Warnings(), manifest.ErrRemoved))

	fmt.Println("\nCheck the result of the edits against the schema:")

	// The load checks each document against the schema of v1 after the
	// edits run. The schema rejects the value that dietaryList set from
	// Lactose. The error points at the line of the file that holds
	// Lactose, and its detail names the version of the edit.
	_, err = registry.Load(ctx, input.Path("broken.yaml"))
	lipgloss.Println(p.PrintError(err))

	fmt.Println("\nPlan the rewrite:")

	// PlanMigration runs the checks of a load on each document and
	// computes the new text of each file that changes. It does not write a
	// file. When a document holds a problem, PlanMigration returns an
	// error and a plan that still migrates the other files. The example
	// thus stops here only when the plan is nil. Apply returns the
	// problems that remain.
	plan, err := registry.PlanMigration(ctx, input.Path("config"))
	if plan == nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	for _, f := range plan.Files() {
		fmt.Println(f.Header())

		// The rewrite changes the type fields to those of v1 and makes the
		// changes of the edits. It keeps every other byte, so the comments
		// and the order of the keys do not change.
		hunks, err := f.Diff(ctx, 1)
		if err != nil {
			lipgloss.Println(p.PrintError(err))

			return
		}

		lipgloss.Println(p.Print(hunks))
	}

	fmt.Println(plan.Summary())

	fmt.Println("\nApply the plan:")

	// Apply continues past each file that it cannot write, such as one
	// that changed after the plan read it. Its error names each such file
	// and each problem that remains in the files.
	res, err := plan.Apply(ctx)
	fmt.Println(res.Summary())

	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	fmt.Println("\nLoad the rewritten files:")

	set, err = registry.Load(ctx, input.Path("config"))
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	// Every document declares v1 after the rewrite, so each one is up to
	// date and the load does not run any edit.
	listMenu(set)
}

// dietaryList turns the single value of v1beta1 into the list of v1. A
// later change to MenuItem must not change what this edit writes, so the
// edit sets a []string and not a type of the app. The files of the menu
// write their lists in flow style, so the edit passes [edit.Flow] to write
// the new list in that style.
func dietaryList(ctx context.Context, n *edit.Node) error {
	value, err := n.Decode[string](ctx)
	if err != nil {
		return err
	}

	return n.Set(ctx, []string{value}, edit.Flow())
}

// listMenu prints each item of set with the version that its document
// declares in the file, and whether that version is up to date.
func listMenu(set *manifest.Set) {
	for item := range set.All[MenuItem]() {
		dietary := fmt.Sprint(item.Value.Spec.Dietary)
		fmt.Printf("%-14s %3d kr  %-17s %s up-to-date=%t\n",
			item.Name, item.Value.Spec.Price, dietary, item.Version, item.UpToDate)
	}
}

// enterCopy copies fsys into a new temporary directory and makes that
// directory the working directory. The function that it returns restores the
// old working directory and then removes the temporary one. The order matters
// because Windows cannot remove the working directory of a process.
func enterCopy(fsys fs.FS) (func(), error) {
	wd, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("find working directory: %w", err)
	}

	dir, err := os.MkdirTemp("", "cafe-")
	if err != nil {
		return nil, fmt.Errorf("create directory: %w", err)
	}

	leave := func() {
		err := os.Chdir(wd)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
		}

		os.RemoveAll(dir)
	}

	err = os.CopyFS(dir, fsys)
	if err == nil {
		err = os.Chdir(dir)
	}

	if err != nil {
		leave()

		return nil, fmt.Errorf("enter copy: %w", err)
	}

	return leave, nil
}
