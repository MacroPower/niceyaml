package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/lipgloss/v2"

	_ "embed"

	tea "charm.land/bubbletea/v2"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/bubbles/yamlmigrate"
	"go.jacobcolvin.com/niceyaml/diff"
	"go.jacobcolvin.com/niceyaml/edit"
	"go.jacobcolvin.com/niceyaml/paths"
	"go.jacobcolvin.com/niceyaml/printer"
)

var (
	//go:embed demo.yaml
	example string

	restaurantPath = paths.Doc().Child("restaurant")
	wifiPath       = restaurantPath.Child("wifi")
	quit           = key.NewBinding(key.WithKeys("q", "ctrl+c"), key.WithHelp("q", "quit"))
)

// Each [edit.Func] of this file makes the edit of one step from v1 to v2.
// A step pairs a Func with a path, as an edit of a manifest registry does.
// The Func runs once on each place that the path selects, so the user can
// turn single places off. The Func sets the title and the reason of its
// step through the node that it gets, so both can name what the file holds.

// renameCost renames the cost of an item to price.
func renameCost(_ context.Context, n *edit.Node) error {
	n.SetEditTitle("Rename " + n.Key() + " to price")
	n.SetEditReason("The v2 menu board reads the price of each item from price. It ignores " + n.Key() + ".")

	// SetKey keeps the value and the comments of the entry. The edit
	// package records each call that changes the text, so the walkthrough
	// shows the step as a rename.
	return n.SetKey("price")
}

// kronor turns a price such as "45 kr" into the number 45.
func kronor(ctx context.Context, n *edit.Node) error {
	n.SetEditTitle("Make prices numbers")
	n.SetEditReason("v2 does arithmetic on prices, so each price is a number of kronor " +
		"and not a text such as \"45 kr\".")

	text, _ := n.Scalar()

	amount, ok := amountOf(text)
	if !ok {
		// A Func can return nil without an edit. The step then does not
		// change the place, here a price in another currency.
		return nil
	}

	// A Set of a number replaces the quoted scalar with a plain one, and it
	// keeps the comment after the value.
	return n.Set(ctx, amount)
}

// amountOf returns the number of kronor in a price such as "45 kr". It also
// accepts a price without the suffix, such as "45". It reports false when
// the rest of the text is not a whole number.
func amountOf(price string) (int, bool) {
	amount, err := strconv.Atoi(strings.TrimSuffix(price, " kr"))

	return amount, err == nil
}

// currency adds an entry for the currency of the prices to the restaurant.
func currency(ctx context.Context, n *edit.Node) error {
	n.SetEditTitle("Add the currency")
	n.SetEditReason("Prices do not name their currency in v2, so the file names it one time.")

	// At reaches a place that does not hold a value yet, and Set creates
	// the entry at the indent of the entries beside it.
	code := n.At(paths.Current().Child("currency"))

	// WithReason gives this call a reason of its own. The walkthrough shows
	// that reason below the line that the call writes.
	err := code.Set(ctx, "SEK", edit.After("name"), edit.WithReason("the currency of every price"))
	if err != nil {
		return err
	}

	return code.SetLineComment("ISO 4217 code")
}

// moveWifi moves the wifi network under the restaurant.
func moveWifi(_ context.Context, n *edit.Node) error {
	n.SetEditTitle("Move " + n.Key())
	n.SetEditReason("v2 keeps every setting of the venue under restaurant.")

	// Move takes the value and its comment to the new path.
	return n.Move(wifiPath)
}

// removeStars removes the rating of the restaurant.
func removeStars(_ context.Context, n *edit.Node) error {
	n.SetEditTitle("Remove " + n.Key())
	n.SetEditReason("The v2 menu board does not show ratings, " +
		"and it refuses a file with a key that it does not know.")

	// This call does not have a reason of its own, so the summary lists the
	// removal with the reason of the step.
	return n.Remove()
}

// setVersion sets the version of the file to 2.
func setVersion(ctx context.Context, n *edit.Node) error {
	n.SetEditTitle("Set the version")
	n.SetEditReason("The version tells the menu board how to read the file, " +
		"and it tells this program that the migration ran.")

	return n.Set(ctx, 2)
}

// model is the [tea.Model] of the program. It shows only the walkthrough.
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
	// The parent sizes the walkthrough, as it sizes any bubble.
	case tea.WindowSizeMsg:
		m.walk.SetWidth(msg.Width)
		m.walk.SetHeight(msg.Height)

		return m, nil

	// The walkthrough leaves the key that quits to its parent.
	case tea.KeyPressMsg:
		if key.Matches(msg, quit) {
			return m, tea.Quit
		}
	}

	var cmd tea.Cmd

	m.walk, cmd = m.walk.Update(msg)

	// Confirmed reports true after the user accepts the summary.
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
	source := niceyaml.NewSourceFromString(example, niceyaml.WithName("cafe.yaml"))
	p := printer.New()

	// The planner edits one document, and Document returns the only
	// document of the source.
	doc, err := source.Document()
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	// The planner plans the migration without the steps and the places that
	// the user turned down, and the walkthrough shows each plan. The
	// planner runs its steps in the order of the WithStep options, and the
	// walkthrough offers them in the same order. The label names the edits
	// in the errors and the removals of the edit package. The label of this
	// migration is the version that it brings the file to.
	planner := yamlmigrate.NewDocumentPlanner(doc,
		yamlmigrate.WithLabel("v2"),
		yamlmigrate.WithStep(paths.MustParse("$.menu.*[*].cost"), renameCost),
		yamlmigrate.WithStep(paths.MustParse("$.menu.*[*].price"), kronor),
		yamlmigrate.WithStep(restaurantPath, currency),
		yamlmigrate.WithStep(paths.Doc().Child("wifi"), moveWifi),
		yamlmigrate.WithStep(restaurantPath.Child("stars"), removeStars),
		yamlmigrate.WithStep(paths.Doc().Child("version"), setVersion),
	)

	// The help row lists the quit key of the program after the keys of
	// the walkthrough.
	walk := yamlmigrate.New(planner,
		yamlmigrate.WithContext(ctx),
		yamlmigrate.WithTitle("v1 → v2"),
		yamlmigrate.WithHelpKeys(quit),
	)

	final, err := tea.NewProgram(model{walk: walk}, tea.WithContext(ctx)).Run()
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	m, ok := final.(model)
	if !ok || !m.walk.Confirmed() {
		fmt.Println("The migration stopped, and cafe.yaml stays as the owner wrote it.")

		return
	}

	// After is the Source of the file with the edits of the accepted steps.
	// Other programs write its text back to the file. This example prints
	// what the steps changed instead, because it embeds the file.
	plan := m.walk.Plan()
	migrated := plan.Files[0].After

	result, err := diff.Diff(ctx, source.Lines(), migrated.Lines())
	if err != nil {
		lipgloss.Println(p.PrintError(err))

		return
	}

	fmt.Println("\nPrint what the accepted steps changed:")
	lipgloss.Println(p.Print(result.Hunks(1)))

	fmt.Println("\nList the outcome of each step:")

	// Outcomes returns what the user decided for each step.
	for _, out := range m.walk.Outcomes() {
		fmt.Printf("%s: %s, %d of %d places\n", out.Title, out.Status, out.Changed, out.Places)
	}

	fmt.Println("\nList what the plan removes:")

	// The plan holds each value that it removes, with the label and the
	// reason of the edit that removes it.
	for _, rm := range plan.Removals {
		fmt.Printf("%s removes %s: %s\n", rm.Label, rm.Path.Value(), rm.Reason)
	}
}
