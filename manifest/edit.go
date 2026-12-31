package manifest

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"slices"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/edit"
	"go.jacobcolvin.com/niceyaml/internal/edithook"
	"go.jacobcolvin.com/niceyaml/paths"
)

// EditID names one edit of a version, as [Migrate] adds it.
type EditID struct {
	// Kind is the name of the kind, as [NewKind] gives it.
	Kind string
	// Version is the name of the version that holds the edit.
	Version string
	// Edit counts the edits of the version from 1, in the order of
	// [Migrate].
	Edit int
}

// String returns the edit as a message names it, such as "Hours
// cafe.jacobcolvin.com/v2 edit 3".
func (id EditID) String() string {
	return fmt.Sprintf("%s %s edit %d", id.Kind, id.Version, id.Edit)
}

// migrate runs the edits of each version after the one that the document
// reached, through the version last. It checks the result against the
// schema of each. The working copy then holds the document in the layout
// of last. The function does not change a document that reached last or a
// later version before the call. It reports whether the document reached
// last.
func (d *docState) migrate(ctx context.Context, last *versionEntry) bool {
	entry := d.route.kind
	current := entry.versions[len(entry.versions)-1]

	if d.reached.index >= last.index {
		return true
	}

	reg := d.l.reg

	if d.ed == nil {
		ed, err := d.editor(d.doc)
		if err != nil {
			d.fail(err)

			return false
		}

		d.ed = ed
	}

	ed := d.ed

	for _, v := range entry.versions[d.reached.index+1 : last.index+1] {
		seen := len(ed.Removals())
		ok := d.runEdits(ctx, ed, v) && d.setTypeFields(ctx, ed, v)

		d.removals(ed.Removals()[seen:], v)

		if !ok {
			return false
		}

		// The schema of the written version reads the text that a rewrite
		// writes, as the next load of the file does.
		if v == entry.written {
			d.after = ed.Text()
			d.afterStart, d.afterEnd = edithook.Bounds(ed)
			d.earlyWarned = len(d.warned)
		}

		if !d.prepareWork(ed.Node()) {
			return false
		}

		var detail error

		if v != current {
			detail = fmt.Errorf("%s rejects this value on the way to %s", reg.label(v), reg.label(current))
		}

		if !d.checkSchema(ctx, v, detail) {
			return false
		}

		d.reached = v
	}

	return true
}

// editor returns an [edit.Doc] that edits doc with the rules of the
// registry.
func (d *docState) editor(doc *niceyaml.Node) (*edit.Doc, error) {
	reg := d.l.reg

	//nolint:wrapcheck // The caller reports the error as the problem of the document.
	return edit.New(doc,
		edit.WithAppName(reg.app()),
		edit.WithProtected(reg.typeFields()...),
		edit.WithTypeRules(reg.cfg.typeRules...),
		edit.WithMarshalers(reg.cfg.marshalers...),
	)
}

// runEdits runs the edits of v on ed, each as one [edit.Doc.Apply], and
// reports whether each passed.
func (d *docState) runEdits(ctx context.Context, ed *edit.Doc, v *versionEntry) bool {
	label := edit.WithLabel(d.l.reg.label(v))

	// A plan reports each edit up to the written version, with the text of
	// the document before and after it. A load does not keep such reports.
	reports := d.l.cfg.plan && v.index <= d.route.kind.written.index

	for i, s := range v.cfg.edits {
		id := EditID{Kind: v.kind.kind.name, Version: v.cfg.name, Edit: i + 1}
		skip := d.l.cfg.skips[skipKey{file: d.f.name, id: id, document: d.index}]

		if !d.l.cfg.plan {
			skip = skipped{}
		}

		rep := PlanEdit{
			Path:     s.path,
			File:     d.f.name,
			Document: d.index,
			ID:       id,
			Skipped:  skip.whole,
			Without:  slices.Clone(skip.places),
		}

		if reports {
			rep.Before = ed.Text()
		}

		if !skip.whole {
			err := ed.Apply(ctx, s.path, func(ctx context.Context, n *edit.Node) error {
				d.l.countCall(id)

				warnings := niceyaml.NewWarnings()

				err := callEdit(isolate(ctx, warnings), id, s.fn, n)

				d.warn(warnings.Err())

				return err
			}, label, edit.WithoutPlaces(skip.places...))

			// The record of an Apply that fails holds its problem, and
			// the title that its calls gave the edit.
			if reports {
				rep.Applied = ed.LastApply()
			}

			if err != nil {
				// An edit that fails leaves the document as it found it,
				// and the plan reports the edit with its problem.
				if reports {
					rep.After = rep.Before
					d.edits = append(d.edits, rep)
				}

				d.fail(err)

				return false
			}
		}

		if reports {
			rep.After = ed.Text()
			d.edits = append(d.edits, rep)
		}
	}

	return true
}

// countCall counts one call of the edit id.
func (l *loader) countCall(id EditID) {
	if l.calls == nil {
		l.calls = make(map[EditID]int)
	}

	l.calls[id]++
}

// callEdit calls fn with n, and returns its error, or the
// [niceyaml.PanicError] of a panic in it.
func callEdit(ctx context.Context, id EditID, fn edit.Func, n *edit.Node) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = &panicError{in: id.String(), p: &niceyaml.PanicError{Value: v, Stack: debug.Stack()}}
		}
	}()

	return fn(ctx, n)
}

// setTypeFields sets the type fields of ed to those of v, and reports
// whether the writes passed. It sets the kind field first. A write puts a
// field that the document lacks first in its mapping, so a missing version
// field then comes before the kind field.
func (d *docState) setTypeFields(ctx context.Context, ed *edit.Doc, v *versionEntry) bool {
	cfg := &d.l.reg.cfg
	label := d.l.reg.label(v)

	if !cfg.versionOnly {
		err := edithook.SetField(ctx, ed, label, cfg.kindField, v.kindName)
		if err != nil {
			d.fail(unwritten(err))

			return false
		}
	}

	err := edithook.SetField(ctx, ed, label, cfg.versionField, v.cfg.name)
	if err != nil {
		d.fail(unwritten(err))

		return false
	}

	return true
}

// unwritten returns err, the error of a type field that a migration does
// not write. When a `<<` merge key on the path of the field reads a
// reference document, err is a problem of the document, as
// [edithook.SetField] describes. The result then matches [ErrFieldAlias]
// too. The function returns every other error unchanged, such as these:
//
//   - The error of a bug in the engine.
//   - The problem of a write that changes what an alias reads.
//   - The problem of a field whose key repeats a key of its mapping.
//   - The problem of a field that a `<<` merge key hides.
//   - The problem of a field that cannot sit in any mapping of the
//     document.
func unwritten(err error) error {
	if errors.Is(err, edit.ErrEngine) || !errors.Is(err, paths.ErrReferenceAlias) {
		return err
	}

	return markProblem(ErrFieldAlias, err)
}

// removals adds the warning of each value that an edit of v removed. A
// value that a rewrite deletes carries the migrate hint. A rewrite does
// not delete a value that an edit of a version later than the written
// version removes. The warning about such a value thus remains a warning
// in strict mode.
func (d *docState) removals(removed []edit.Removal, v *versionEntry) {
	written := v.index <= d.route.kind.written.index

	for _, rm := range removed {
		msg := fmt.Sprintf("%s ignores field %q", rm.Label, rm.Key)
		if rm.Item {
			msg = rm.Label + " ignores this item"
		}

		var details []error

		if rm.Reason != "" {
			details = append(details, errors.New(rm.Reason))
		}

		if written {
			details = append(details, d.hint()...)
		}

		w := d.doc.Bind(newWarning([]error{ErrRemoved}, msg, niceyaml.AtPath(rm.Path), niceyaml.AtRange(rm.Range),
			niceyaml.WithDetails(details...)))

		if written {
			d.removed = append(d.removed, w)
			d.removedValues = append(d.removedValues, rm)
		} else {
			d.lenient = append(d.lenient, w)
		}
	}
}

// typeFields returns the paths of the type fields of the registry.
func (r *Registry) typeFields() []paths.Path {
	fields := []paths.Path{r.cfg.versionField}
	if !r.cfg.versionOnly {
		fields = append(fields, r.cfg.kindField)
	}

	return fields
}
