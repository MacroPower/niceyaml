package yamlmigrate

import (
	"context"
	"strconv"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/edit"
	"go.jacobcolvin.com/niceyaml/paths"
)

// DocumentOption configures a [DocumentPlanner].
//
// Available options:
//   - [WithStep]
//   - [WithEditOptions]
//   - [WithLabel]
type DocumentOption func(*DocumentPlanner)

// WithStep is a [DocumentOption] that adds a step to the planner, after
// the steps before it. The step calls fn once for each place that path
// selects, as one [edit.Doc.Apply].
//
// Fn names the step for the user with [edit.Node.SetEditTitle] and says
// why the migration makes it with [edit.Node.SetEditReason]. Both take
// what the node of a call reads, so a title can name a value of the
// document. The walkthrough shows the path of a step that does not name
// itself.
func WithStep(path paths.Path, fn edit.Func) DocumentOption {
	return func(p *DocumentPlanner) {
		p.steps = append(p.steps, documentStep{fn: fn, path: path})
	}
}

// WithEditOptions is a [DocumentOption] that passes opts to the
// [edit.New] of each plan, such as the [edit.WithProtected] paths of the
// program.
func WithEditOptions(opts ...edit.Option) DocumentOption {
	return func(p *DocumentPlanner) {
		p.opts = append(p.opts, opts...)
	}
}

// WithLabel is a [DocumentOption] that names the edits of the steps in the
// messages, the removals, and the Ops of the edit package, as
// [edit.WithLabel] does for one Apply. A migration names its edits by the
// version that it brings the file to.
func WithLabel(label string) DocumentOption {
	return func(p *DocumentPlanner) {
		p.label = label
	}
}

// documentStep is one step of a [DocumentPlanner], which [WithStep] adds.
type documentStep struct {
	fn   edit.Func
	path paths.Path
}

// DocumentPlanner is a [Planner] that runs a list of steps on one document
// of a file. Each step runs as one [edit.Doc.Apply] on the text that the
// steps before it left. A step that fails leaves the text as it found it,
// and the steps after it still run.
//
// Create instances with [NewDocumentPlanner].
type DocumentPlanner struct {
	doc   *niceyaml.Node
	label string
	steps []documentStep
	opts  []edit.Option
}

// NewDocumentPlanner creates a new [DocumentPlanner] that runs the steps
// of [WithStep] on doc, the root of one document of a [niceyaml.Source].
// The steps edit that document, and every other document of the file
// keeps its text.
func NewDocumentPlanner(doc *niceyaml.Node, opts ...DocumentOption) *DocumentPlanner {
	p := &DocumentPlanner{doc: doc}
	for _, opt := range opts {
		opt(p)
	}

	return p
}

// Plan implements [Planner]. The [PlanStep.ID] of a step is its index in
// the list of steps. The plan holds the file of the document as its one
// file, and each step shows the text of the whole file. The calls of a
// step name it, so the plan does not hold the title of a step that it
// leaves out.
func (p *DocumentPlanner) Plan(ctx context.Context, skips []Skip) (*Plan, error) {
	d, err := edit.New(p.doc, p.opts...)
	if err != nil {
		return nil, err //nolint:wrapcheck // The error binds in the text of the document.
	}

	src := p.doc.Source()
	off := make(map[string]Skip, len(skips))

	for _, s := range skips {
		off[s.Step] = s
	}

	plan := &Plan{Steps: make([]PlanStep, 0, len(p.steps))}
	before := src

	for i, s := range p.steps {
		step := PlanStep{ID: strconv.Itoa(i), Document: p.doc.DocumentIndex(), Before: before, Path: s.path}

		// An Apply that fails leaves the Doc as it found it, so the steps
		// after it read the text of the steps before it. The record of
		// the Apply holds its problem, and the title that its calls gave
		// the step.
		if skip, skipped := off[step.ID]; !skipped || len(skip.Places) > 0 {
			//nolint:errcheck // The record of the Apply holds its error.
			_ = d.Apply(ctx, s.path, s.fn, edit.WithLabel(p.label), edit.WithoutPlaces(skip.Places...))

			step.Applied = d.LastApply()
		}

		// FileText returns the text of the whole file with the edits of
		// the Doc in place of the lines of its document.
		text, err := edit.FileText(src, d)
		if err != nil {
			return nil, err //nolint:wrapcheck // The error binds in the text of the document.
		}

		step.After = src.WithText(text)
		before = step.After
		plan.Steps = append(plan.Steps, step)
	}

	plan.Files = []PlanFile{{Before: src, After: before}}
	plan.Removals = d.Removals()

	return plan, nil
}
