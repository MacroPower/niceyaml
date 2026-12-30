package main

import (
	"context"
	"embed"
	"fmt"

	"charm.land/bubbles/v2/key"
	"charm.land/lipgloss/v2"

	tea "charm.land/bubbletea/v2"

	"go.jacobcolvin.com/niceyaml/bubbles/yamlmigrate"
	"go.jacobcolvin.com/niceyaml/edit"
	"go.jacobcolvin.com/niceyaml/examples/manifests/review/menu"
	"go.jacobcolvin.com/niceyaml/input"
	"go.jacobcolvin.com/niceyaml/manifest"
	"go.jacobcolvin.com/niceyaml/paths"
	"go.jacobcolvin.com/niceyaml/printer"
)

var (
	//go:embed config
	files embed.FS

	spec = paths.Doc().Child("spec")
	quit = key.NewBinding(key.WithKeys("q", "ctrl+c"), key.WithHelp("q", "quit"))

	// The registry declares the edits of v1 one time. A load runs them in
	// memory on each document of v1beta1, a rewrite writes their result,
	// and the walkthrough asks the user about each edit.
	registry = manifest.MustNewRegistry(
		manifest.WithAppName("cafe"),
		manifest.WithKinds(manifest.NewKind[menu.Item]("MenuItem",
			manifest.NameField(paths.Doc().Child("metadata", "name")),
			manifest.Version("cafe.jacobcolvin.com/v1beta1"),
			manifest.Version("cafe.jacobcolvin.com/v1",
				// The schema of v1 requires a price, so a plan blocks the
				// file when the user skips the rename of cost.
				manifest.Schema(menu.Schema),
				manifest.Migrate(spec.Child("cost"), renameCost),
				manifest.Migrate(spec.Child("diet"), dietaryList),
				manifest.Migrate(spec.Child("color"), removeColor),
			),
		)),
	)
)

// renameCost renames the cost of an item to price. Every edit can set the
// title and the reason that the walkthrough shows. It sets both on the
// node of its call, so they can name what the file holds.
func renameCost(_ context.Context, n *edit.Node) error {
	n.SetEditTitle("Rename " + n.Key() + " to price")
	n.SetEditReason("v1 reads the price of an item from price.")

	return n.SetKey("price")
}

// dietaryList renames diet to dietary and turns its value into a list.
func dietaryList(ctx context.Context, n *edit.Node) error {
	n.SetEditTitle("List the diets")
	n.SetEditReason("An item of v1 can carry more than one diet.")

	diet, err := n.Decode[string](ctx)
	if err != nil {
		return err
	}

	err = n.SetKey("dietary")
	if err != nil {
		return err
	}

	// Each call that edits the document can take a reason of its own. The
	// walkthrough shows that reason below the line that the call writes.
	return n.Set(ctx, []string{diet}, edit.Flow(), edit.WithReason("a list of one diet"))
}

// removeColor removes the color of an item.
func removeColor(_ context.Context, n *edit.Node) error {
	n.SetEditTitle("Remove " + n.Key())
	n.SetEditReason("The theme sets the colors of the menu in v1.")

	return n.Remove()
}

// model runs the walkthrough as the whole program.
type model struct {
	walk yamlmigrate.Model
}

// Init implements [tea.Model].
//
//nolint:gocritic // hugeParam: required for tea.Model interface.
func (m model) Init() tea.Cmd {
	return nil
}

// Update implements [tea.Model].
//
//nolint:gocritic // hugeParam: required for tea.Model interface.
func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.walk.SetWidth(msg.Width)
		m.walk.SetHeight(msg.Height)

		return m, nil

	case tea.KeyPressMsg:
		if key.Matches(msg, quit) {
			return m, tea.Quit
		}
	}

	var cmd tea.Cmd

	m.walk, cmd = m.walk.Update(msg)
	if m.walk.Confirmed() {
		return m, tea.Quit
	}

	return m, cmd
}

// View implements [tea.Model].
//
//nolint:gocritic // hugeParam: required for tea.Model interface.
func (m model) View() tea.View {
	v := tea.NewView(m.walk.View())
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion

	return v
}

func main() {
	ctx := context.Background()
	p := printer.New()

	// The planner plans the rewrite of every file of the input with the
	// registry. Each plan is one PlanMigration without the edits that the
	// user turned down, so the walkthrough shows what an Apply writes.
	planner := yamlmigrate.NewRegistryPlanner(registry, input.FS(files, "config"))

	walk := yamlmigrate.New(planner,
		yamlmigrate.WithContext(ctx),
		yamlmigrate.WithTitle("cafe config migrate"),
		yamlmigrate.WithHelpKeys(quit),
	)

	final, err := tea.NewProgram(model{walk: walk}, tea.WithContext(ctx)).Run()
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	m, ok := final.(model)
	if !ok || !m.walk.Confirmed() {
		fmt.Println("The migration stopped, and each file stays as it is.")

		return
	}

	// Last returns the plan that the user confirmed. An Apply of the plan
	// atomically writes each file that changes. This example embeds its
	// files, so it prints the plan and does not call Apply.
	plan := planner.Last()

	fmt.Println("\nPrint the plan that the user confirmed:")

	for _, f := range plan.Files() {
		fmt.Println(f.Header())

		hunks, err := f.Diff(ctx, 1)
		if err != nil {
			lipgloss.Println(p.PrintError(err))

			return
		}

		lipgloss.Println(p.Print(hunks))
	}

	fmt.Println(plan.Summary())

	// A plan runs the checks of a load on the result of the edits. When
	// the user skips an edit that a document needs, the document fails a
	// check. The plan then blocks its file, and Err returns the problem.
	if plan.Err() != nil {
		fmt.Println("\nPrint the problems of the plan:")
		lipgloss.Println(p.PrintError(plan.Err()))
	}
}
