package yamlmigrate

import (
	"cmp"
	"context"
	"strings"

	"charm.land/lipgloss/v2"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/diff"
	"go.jacobcolvin.com/niceyaml/edit"
	"go.jacobcolvin.com/niceyaml/line"
	"go.jacobcolvin.com/niceyaml/paths"
	"go.jacobcolvin.com/niceyaml/position"
	"go.jacobcolvin.com/niceyaml/style/kind"
)

// maxScalar is the widest scalar, in cells, that the label of a place or
// the trail of a step quotes.
const maxScalar = 32

// place is one place that a step changes when every place is on.
type place struct {
	// What the step makes of the place, for the list of places.
	label string
	// What the step made of the place: the new key of a rename, the new
	// path of a move, or the new text of a scalar.
	target string
	// The path of the value that the step changes at the place, before the
	// step and after it. The value can lie inside the place.
	from, to paths.Path
	// The index of the place among the places of the step, as
	// [edit.Op.Place] holds it.
	index int
	kind  edit.OpKind
}

// placesOf returns the places that s changes, in the order of their calls.
// It reads them from the Ops of s, so a place that the plan of s leaves
// out is not among them.
func placesOf(s *PlanStep) []place {
	return placesIn(s, documentOf(s.Before, s.Document), documentOf(s.After, s.Document))
}

// placesIn returns the places that s changes, as [placesOf] does. Before
// and after are the document that s edits in the text before the step and
// in the text after it.
func placesIn(s *PlanStep, before, after *niceyaml.Node) []place {
	var places []place

	seen := map[int]int{}

	for _, op := range s.Ops {
		i, ok := seen[op.Place]
		if !ok {
			i = len(places)
			seen[op.Place] = i
			places = append(places, place{index: op.Place, from: op.From, to: op.To, kind: op.Kind})
		}

		// The first call of a place that does not write a comment names
		// what the step does there. A comment names it only for a place
		// without such a call.
		pl := &places[i]
		if ok && (pl.kind != edit.OpComment || op.Kind == edit.OpComment) {
			continue
		}

		pl.from, pl.to, pl.kind = op.From, op.To, op.Kind
		pl.describe(op, s.Reason, before, after)
	}

	return places
}

// describe writes the label and the target of the place from op, the call
// that names what the step does there. Reason is the reason of the step,
// which a call without a reason of its own takes.
func (pl *place) describe(op edit.Op, reason string, before, after *niceyaml.Node) {
	pl.label, pl.target = op.Kind.String(), ""

	switch op.Kind {
	case edit.OpRename:
		if last, ok := op.To.Last(); ok {
			pl.target = last.Name
		}

	case edit.OpMove:
		pl.target = op.To.String()

	case edit.OpSet:
		pl.target, _ = scalar(after, op.To)

		if old, ok := scalar(before, op.From); ok && pl.target != "" {
			pl.label = old + " → " + pl.target

			return
		}

	case edit.OpRemove:
		pl.label = "removed"
		if why := cmp.Or(op.Reason, reason); why != "" {
			pl.label += ": " + why
		}

	case edit.OpAdd:
		pl.label = "added"

	case edit.OpComment:
	}

	if pl.target != "" {
		pl.label = "→ " + pl.target
	}
}

// trail returns the kind that the places share and the target that they
// share. Places of different kinds give 0, and places with different
// targets give "".
func trail(places []place) (edit.OpKind, string) {
	if len(places) == 0 {
		return 0, ""
	}

	shared, target := places[0].kind, places[0].target

	for i := range places[1:] {
		pl := &places[i+1]

		if pl.kind != shared {
			return 0, ""
		}

		if pl.target != target {
			target = ""
		}
	}

	return shared, target
}

// marks holds the two revisions of one step, each as a view that carries
// the marks of the step.
type marks struct {
	// The document that the step edits in the text before the step and
	// in the text after it, or nil for a text that does not parse.
	before, after *niceyaml.Node
	// Views of the two texts with the overlays and the annotations of
	// the step.
	beforeView, afterView *line.View
	// The step, and each place that it changes in this plan, by the index
	// of the place.
	step *PlanStep
	cur  map[int]place
}

// mark returns the marks of s. Places holds the places of the step in the
// plan with every place on, and off holds the index of each place that the
// user turned off.
func mark(ctx context.Context, s *PlanStep, places []place, off map[int]bool) *marks {
	m := &marks{
		before:     documentOf(s.Before, s.Document),
		after:      documentOf(s.After, s.Document),
		beforeView: s.Before.View(),
		afterView:  s.After.View(),
		step:       s,
		cur:        map[int]place{},
	}

	// The paths of an Op read the two texts of its own plan. A place that
	// the user turns off can change the paths of the places after it, so
	// cur holds each place as the Ops of s give it.
	for _, pl := range placesIn(s, m.before, m.after) {
		m.cur[pl.index] = pl
	}

	m.markWords(ctx, s.Before, s.After)

	// A note says what the rows of the diff do not show. A moved value
	// names the path that it came from, because the line that the diff
	// deletes can be far from the new one. A call with a reason of its
	// own shows it, and the card shows the reason of the step.
	for _, op := range s.Ops {
		own := op.Reason != ""

		switch op.Kind {
		case edit.OpRemove:
			// A diff shows a deleted line from the view of the text before
			// the step, so that view gets the note.
			if own {
				note(m.beforeView, m.before, op.From.Key(), op.Reason, kind.TextError)
			}

			continue

		case edit.OpMove:
			note(m.afterView, m.after, op.To.Key(), "moved from "+op.From.String(), kind.TextOK)

		case edit.OpSet, edit.OpAdd, edit.OpRename, edit.OpComment:
		}

		if !own {
			continue
		}

		at := op.To
		if op.Kind == edit.OpRename || op.Kind == edit.OpMove {
			at = at.Key()
		}

		note(m.afterView, m.after, at, op.Reason, kind.TextOK)
	}

	// The diff does not mark a place that the user turned off, so a note
	// shows where the step does not run.
	for i := range places {
		if off[places[i].index] {
			note(m.afterView, m.after, m.offPath(&places[i]), skippedText, kind.TextSubtle)
		}
	}

	return m
}

// offPath returns the path in the text after the step of the value of pl,
// a place that the user turned off. The step does not make a call there,
// so the path from the place to the value does not change. The record of
// the step holds the path of the place after the calls at the other
// places.
func (m *marks) offPath(pl *place) paths.Path {
	if pl.index >= len(m.step.Places) {
		return pl.from
	}

	at := &m.step.Places[pl.index]
	if rest, ok := pl.from.CutPrefix(at.Before); ok {
		return at.After.Join(rest)
	}

	return pl.from
}

// markWords puts an overlay on the columns that differ between a line that
// the step deletes and the line that it writes in its place. A diff tints
// each changed line whole, and the overlays show which part of the line
// differs.
func (m *marks) markWords(ctx context.Context, before, after *niceyaml.Source) {
	result, err := diff.Diff(ctx, before.Lines(), after.Lines())
	if err != nil {
		return
	}

	for _, c := range result.Changes() {
		// A run that deletes as many lines as it inserts replaces each
		// line with the line at the same index of the run. In any other
		// run, a deleted line does not have one line that replaces it.
		if c.Before.Len() != c.After.Len() {
			continue
		}

		for i := range c.Before.Len() {
			b, a := c.Before.Start+i, c.After.Start+i
			old, cur := []rune(m.beforeView.Line(b).Content()), []rune(m.afterView.Line(a).Content())
			head, tail := common(old, cur)

			if head+tail < len(old) {
				m.beforeView.BlendOverlay(kind.GenericDeleted,
					position.NewRange(position.New(b, head), position.New(b, len(old)-tail)))
			}

			if head+tail < len(cur) {
				m.afterView.BlendOverlay(kind.GenericInserted,
					position.NewRange(position.New(a, head), position.New(a, len(cur)-tail)))
			}
		}
	}
}

// common returns the number of runes that a and b share at their start,
// and the number that they share at their end after those.
func common(a, b []rune) (int, int) {
	head := 0
	for head < len(a) && head < len(b) && a[head] == b[head] {
		head++
	}

	tail := 0
	for tail < len(a)-head && tail < len(b)-head && a[len(a)-1-tail] == b[len(b)-1-tail] {
		tail++
	}

	return head, tail
}

// reveal returns where the two revisions show pl: the index of the
// revision, as the viewport counts them, and the line. Off tells whether
// the user turned the place off. It reports false when neither revision
// holds the place.
func (m *marks) reveal(pl *place, off bool) (int, int, bool) {
	// The text after the step holds a place that the step keeps, under
	// its new path, and a place that the user turned off. The text before
	// the step holds a place that the step removes.
	at, held := m.offPath(pl), off
	if cur, ok := m.cur[pl.index]; ok && !off {
		at, held = cur.to, cur.kind != edit.OpRemove
	}

	if held {
		if rs := ranges(m.after, at); len(rs) > 0 {
			return 1, rs[0].Start.Line, true
		}
	}

	if rs := ranges(m.before, pl.from); len(rs) > 0 {
		return 0, rs[0].Start.Line, true
	}

	return 0, 0, false
}

// note puts text below the token that path points at in doc, on view, the
// view of the text of doc. A text that does not hold the path does not get
// the note.
func note(view *line.View, doc *niceyaml.Node, path paths.Path, text string, style kind.Kind) {
	// A scalar of several lines has a range for each line, and the note
	// belongs below the first.
	rs := ranges(doc, path)
	if len(rs) == 0 {
		return
	}

	view.Annotate(line.Annotation{Content: text, Kind: style, Placement: line.Below}, rs[0])
}

// documentOf returns the document at index of src, or nil when src does
// not hold that document or the document does not parse.
func documentOf(src *niceyaml.Source, index int) *niceyaml.Node {
	docs := src.AllDocuments()
	if index < 0 || index >= len(docs) || docs[index].Err() != nil {
		return nil
	}

	return docs[index]
}

// ranges returns the ranges of the token that path points at in doc, or
// nil when doc is nil or does not hold the path.
func ranges(doc *niceyaml.Node, path paths.Path) position.Ranges {
	if doc == nil {
		return nil
	}

	rs, err := doc.Ranges(path)
	if err != nil {
		return nil
	}

	return rs
}

// scalar returns the text of the scalar at path as doc writes it, with its
// quotes. It reports false for a value that is not a scalar, and for a
// scalar of several lines or of more than [maxScalar] cells. It also
// reports false when doc is nil or does not hold the path.
func scalar(doc *niceyaml.Node, path paths.Path) (string, bool) {
	if doc == nil {
		return "", false
	}

	n, err := doc.At(path)
	if err != nil {
		return "", false
	}

	text := n.Text()
	if n.Kind() != niceyaml.NodeScalar || strings.ContainsAny(text, "\r\n") || lipgloss.Width(text) > maxScalar {
		return "", false
	}

	return text, true
}
