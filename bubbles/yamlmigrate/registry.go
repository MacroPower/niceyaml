package yamlmigrate

import (
	"context"
	"fmt"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/input"
	"go.jacobcolvin.com/niceyaml/manifest"
)

// RegistryPlanner is a [Planner] that plans the rewrite of the files of an
// input with a [manifest.Registry]. Each plan is one
// [manifest.Registry.PlanMigration], so each step of the walkthrough is an
// edit of a version of the registry. The plan also runs the checks that a
// load runs on each document. The user thus reviews what
// [manifest.Plan.Apply] writes.
//
// Create instances with [NewRegistryPlanner].
type RegistryPlanner struct {
	in   input.Input
	reg  *manifest.Registry
	last *manifest.Plan
	// The edit of each [PlanStep.ID] that a plan returned.
	known map[string]manifest.Skip
	// The last name that a plan read from each document, by the file and
	// the index of the document.
	names map[string]string
	opts  []manifest.LoadOption
}

// NewRegistryPlanner creates a new [RegistryPlanner] that plans the
// migration of in with reg and opts.
func NewRegistryPlanner(reg *manifest.Registry, in input.Input, opts ...manifest.LoadOption) *RegistryPlanner {
	return &RegistryPlanner{
		reg:   reg,
		in:    in,
		opts:  opts,
		known: map[string]manifest.Skip{},
		names: map[string]string{},
	}
}

// Last returns the plan of the last call of [RegistryPlanner.Plan] that
// returned one, or nil before that call. After the user confirms the
// walkthrough, it is the plan that leaves out what the user turned down,
// and the program writes it:
//
//	if m.walk.Confirmed() {
//		res, err := planner.Last().Apply(ctx)
//	}
func (p *RegistryPlanner) Last() *manifest.Plan {
	return p.last
}

// Plan implements [Planner]. Each step shows the text of its document, and
// the group of a step names its file and its document. A plan does not
// read the name of a document that fails a check, so the group keeps the
// name that an earlier plan read.
func (p *RegistryPlanner) Plan(ctx context.Context, skips []Skip) (*Plan, error) {
	out := make([]manifest.Skip, 0, len(skips))

	for _, s := range skips {
		if skip, ok := p.known[s.Step]; ok {
			skip.Places = s.Places
			out = append(out, skip)
		}
	}

	opts := append(append([]manifest.LoadOption(nil), p.opts...), manifest.WithSkips(out...))

	// PlanMigration returns the plan beside the problems of its files. It
	// returns a nil plan only when it cannot finish, such as for an input
	// that it cannot read.
	mp, err := p.reg.PlanMigration(ctx, p.in, opts...)
	if mp == nil {
		return nil, err //nolint:wrapcheck // The error names the input.
	}

	p.last = mp
	plan := &Plan{Err: mp.Err()}

	sources := map[string]*niceyaml.Source{}
	for _, src := range mp.Sources() {
		sources[src.Name()] = src
	}

	edits := mp.Edits()

	for i := range edits {
		s := &edits[i]
		id := fmt.Sprintf("%s\x00%d\x00%s", s.File, s.Document, s.ID)
		p.known[id] = manifest.Skip{File: s.File, Document: s.Document, Edit: s.ID}

		doc := fmt.Sprintf("%s\x00%d", s.File, s.Document)
		if s.Name != "" {
			p.names[doc] = s.Name
		}

		// Two documents of one kind without a name must not share a group.
		// So the group of a document without a name holds its number in
		// the file, except for the first document.
		group := fmt.Sprintf("%s: %s", s.File, s.ID.Kind)
		if name := p.names[doc]; name != "" {
			group += " " + name
		} else if s.Document > 0 {
			group += fmt.Sprintf(" document %d", s.Document+1)
		}

		// Each step shows its document alone, with the settings of the
		// file of the document.
		src := sources[s.File]

		plan.Steps = append(plan.Steps, PlanStep{
			Applied: s.Applied,
			ID:      id,
			Group:   group,
			Before:  src.WithText(s.Before),
			After:   src.WithText(s.After),
		})
	}

	blocked := map[string]bool{}
	for _, name := range mp.Blocked() {
		blocked[name] = true
	}

	rewritten := map[string]string{}
	for _, f := range mp.Files() {
		rewritten[f.Source().Name()] = f.After()

		for _, d := range f.Documents() {
			plan.Removals = append(plan.Removals, d.Removals...)
		}
	}

	// The plan holds each file that it rewrites and each file that a
	// problem blocks. It leaves out each file that is up to date.
	for _, src := range mp.Sources() {
		after, ok := rewritten[src.Name()]

		switch {
		case ok:
			plan.Files = append(plan.Files, PlanFile{Before: src, After: src.WithText(after)})
		case blocked[src.Name()]:
			plan.Files = append(plan.Files, PlanFile{Before: src, After: src, Blocked: true})
		}
	}

	return plan, nil
}
