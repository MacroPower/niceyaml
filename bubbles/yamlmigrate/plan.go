package yamlmigrate

import (
	"cmp"
	"context"
	"slices"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/edit"
)

// Planner plans a migration without the steps and the places that its user
// turned down. The walkthrough calls Plan for the first view, and again
// each time the user changes the skips. Each view thus shows what a write
// of the current plan does. A Planner must plan the same migration for the
// same skips, because the walkthrough keeps the plan that Plan returned
// until the skips change.
//
// See [DocumentPlanner] and [RegistryPlanner] for implementations.
type Planner interface {
	// Plan returns the plan of the migration that leaves out skips. It
	// returns an error only when it cannot plan at all, such as for an
	// input that it cannot read. The [Plan] holds a problem of one step or
	// one file.
	Plan(ctx context.Context, skips []Skip) (*Plan, error)
}

// Skip names one step that a plan leaves out, or places of that step.
type Skip struct {
	// Step is the [PlanStep.ID] of the step.
	Step string
	// Places holds the index of each place of the step that the plan
	// leaves out, as [edit.Op.Place] counts the places. A Skip without
	// places leaves out the whole step.
	Places []int
}

// equal reports whether s and other leave out the same step and the same
// places of it.
func (s Skip) equal(other Skip) bool {
	return s.Step == other.Step && slices.Equal(s.Places, other.Places)
}

// Plan is one plan of a migration, as a [Planner] returns it.
type Plan struct {
	// Err holds the problems of the plan, or nil. The plan does not write
	// a file that such a problem blocks. A plan that leaves out a step
	// that a document needs has a problem, and the summary of the
	// walkthrough shows it.
	Err error
	// Steps holds each step of the migration in the order that the
	// walkthrough offers them, including each step that the plan left out.
	Steps []PlanStep
	// Files holds each file that the plan read and that the migration
	// can change.
	Files []PlanFile
	// Removals holds each value that the plan removes from a file that it
	// writes, as [edit.Doc.Removals] reports them. The summary of the
	// walkthrough lists them.
	Removals []edit.Removal
}

// PlanStep is one step of a [Plan].
type PlanStep struct {
	// Before is the text before the step, and After is the text after it.
	// The walkthrough shows the diff of the two. A [Planner] gives each
	// the settings of the file that it reads, as
	// [niceyaml.Source.WithText] keeps them, so the walkthrough parses the
	// text as a read of the file does.
	Before, After *niceyaml.Source
	// ID names the step for a [Skip]. A [Planner] gives a step the same ID
	// in each of its plans.
	ID string
	// Group names what the step edits, such as a file and the document
	// in it. The walkthrough lists the steps of one group at a time.
	Group string
	// Applied is the record of the Apply that ran the step, as
	// [edit.Doc.LastApply] returns it. Its paths read the document at the
	// index Document of Before and of After.
	//
	// Its Title names the step in the list of steps, and its Reason says
	// why the migration makes the step. The calls of a step give it both,
	// so a step that a plan leaves out comes without them. The
	// walkthrough then keeps what an earlier plan gave the step. It shows
	// the Path of a step that never had a title. The Err of the record is
	// the problem that failed the step, or nil. The only decision that the
	// user can make for a step that failed is to skip it.
	edit.Applied

	// Document is the index, from 0, of the document that the step edits
	// among the documents of Before and of After.
	Document int
}

// title returns the title of the step as the walkthrough shows it, which
// is the path of a step without a title.
func (s *PlanStep) title() string {
	return cmp.Or(s.Title, s.Path.String())
}

// PlanFile is one file of a [Plan].
type PlanFile struct {
	// Before is the file as the plan read it, and After is the file as
	// the plan writes it. The two hold the same text for a file that the
	// plan leaves as it is.
	Before, After *niceyaml.Source
	// Blocked reports whether a problem of [Plan.Err] keeps the plan from
	// writing the file.
	Blocked bool
}
