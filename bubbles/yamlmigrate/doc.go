// Package yamlmigrate provides a Bubble Tea component that walks a user
// through the steps of a migration of YAML files. It shows the diff of
// each step with the reason for it, and the user accepts or skips each
// one. The decisions of the user make a plan, and the program writes that
// plan after the user confirms it.
//
// # Usage
//
// A [Planner] plans the migration without what the user turned down. A
// [DocumentPlanner] runs the steps of [WithStep] on one document. A step
// is a path and a [go.jacobcolvin.com/niceyaml/edit.Func], which runs once
// for each place that the path selects. Create a walkthrough from a
// planner, and set its dimensions:
//
//	doc, err := source.Document()
//	if err != nil {
//		return err
//	}
//
//	rename := func(_ context.Context, n *edit.Node) error {
//		n.SetEditTitle("Rename " + n.Key() + " to price")
//		n.SetEditReason("v2 reads the price of each item from price.")
//
//		return n.SetKey("price")
//	}
//
//	planner := yamlmigrate.NewDocumentPlanner(doc,
//		yamlmigrate.WithStep(paths.MustParse("$.menu.*[*].cost"), rename),
//	)
//
//	m := yamlmigrate.New(planner)
//	m.SetWidth(80)
//	m.SetHeight(24)
//
// The Func of a step names it for the user with
// [go.jacobcolvin.com/niceyaml/edit.Node.SetEditTitle], and it says why
// the migration makes the step with
// [go.jacobcolvin.com/niceyaml/edit.Node.SetEditReason]. Both take what
// the node of a call reads, so a title can name a value of the document.
// The walkthrough shows the path of a step that does not name itself.
//
// The walkthrough is a component in the Bubbles convention rather than a
// [tea.Model]. [Model.Update] returns the updated [Model], so hold it as a
// field of your own model. Forward messages to Update, and store the Model
// that it returns. The parent owns the key that quits the program.
//
// [Model.Confirmed] reports true after the user accepts the summary. The
// parent then writes the plan that [Model.Plan] returns:
//
//	m.walk, cmd = m.walk.Update(msg)
//	if m.walk.Confirmed() {
//		return m, tea.Quit
//	}
//
// The walkthrough never writes a file. A user who quits before the summary
// leaves each file as it is.
//
// # Plans
//
// The walkthrough does not edit a text itself. It asks its planner for a
// [Plan] of the whole migration, and again each time a decision changes
// what the user turned down. Each call takes the steps and the places
// that the user turned down as a list of [Skip] values. The diff of a step
// thus shows what the plan of the moment does at that step. A step that
// the user did not decide yet runs in each plan. A step sees the edits of
// each accepted step before it and none of a skipped one. The walkthrough
// passes over a step that does not change its text, because such a step
// does not need a decision.
//
// A [RegistryPlanner] plans with a registry of
// [go.jacobcolvin.com/niceyaml/manifest], so each step of the walkthrough
// is an edit of a version of the registry. A program thus declares its
// edits one time, in its registry. Each plan runs every check of a load.
// A document that needs a step that the user skipped fails its check, and
// the summary shows the problem before the user confirms. The program
// then applies the last plan of the planner, which writes each file
// atomically:
//
//	planner := yamlmigrate.NewRegistryPlanner(registry, input.Path(dir))
//	m := yamlmigrate.New(planner)
//
//	// After the user confirms:
//	res, err := planner.Last().Apply(ctx)
//
// A plan of several files groups its steps by file and document. The
// walkthrough lists the steps of one group at a time, and its summary
// lists the files. A program with a store of its own writes a [Planner]
// of its own.
//
// # Marks
//
// A step holds the record of its Apply, as
// [go.jacobcolvin.com/niceyaml/edit.Doc.LastApply] returns it. The record
// names each place of the step and each call that changed the text, with
// its path in the text before the step and in the text after it. The card
// above the diff shows what the calls of the step share as a badge and a
// trail, such as "RENAME $.menu.*[*].cost → price".
//
// The diff carries a note only where its rows do not show the whole edit.
// A moved value names the path that it came from, because the line that
// the diff deletes can be far from the new one. A call with a reason of
// its own, from [go.jacobcolvin.com/niceyaml/edit.WithReason], shows that
// reason. The card shows the reason of the step, so a call that takes it
// does not have a note. Neither does a place that the step leaves as the
// user wrote it.
//
// The diff also marks the columns that differ between a line that the
// step deletes and the line that it writes in its place. A step that
// changes one word of a line thus shows that word.
//
// # Places
//
// A path with a wildcard selects several places, and the user can turn
// off each place that the step changes. The Places key of the [KeyMap]
// opens the list of those places. The walkthrough then plans the step
// without the places that are off, and it scrolls the diff to the selected
// place. An accepted step with a place off has [StatusPartial].
//
// # Summary
//
// After the last step, the walkthrough shows the diff of each file of the
// plan. Its card counts the outcomes, and it names each skipped step, each
// value of [Plan.Removals], and the problems of the plan. The Accept
// key confirms the migration there, and the Undo key returns to the last
// step.
//
// # Customization
//
// Provide a [go.jacobcolvin.com/niceyaml/printer.Printer] via [WithPrinter]
// to set the theme and the gutter of the diff. The frame around the diff
// takes its styles from the same printer.
//
// Configure keybindings through the KeyMap field on [Model]. The help row
// lists the keys that act on what the walkthrough shows, and [WithHelpKeys]
// adds the keys of the parent to it. [Model.ShortHelp] returns the same
// keys to a parent that draws help of its own.
package yamlmigrate
