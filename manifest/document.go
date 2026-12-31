package manifest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/goccy/go-yaml/ast"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/edit"
	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/internal/hook"
	"go.jacobcolvin.com/niceyaml/internal/inputhook"
	"go.jacobcolvin.com/niceyaml/paths"
)

// docState is one document of a load, as its checks leave it.
type docState struct {
	// The decoded value, after the decode passed.
	value any
	// The warning of the deprecated version that the document declares, or
	// nil.
	versionWarning error
	l              *loader
	f              *file
	// The document as the user wrote it.
	doc *niceyaml.Node
	// The working copy of the document, in the layout of the current
	// version after the edits ran, or nil. The checks of the document read
	// it. It is doc itself, unless the document migrated or startWork
	// built a copy.
	work *niceyaml.Node
	// The name, when the document reached the layout of the current
	// version with a name that is a non-empty string.
	name string
	// The text of the document at the written version, for a document that
	// declares an older version and passed the edits up to it.
	after string
	// The editor of the migration, or nil before the first edit.
	ed *edit.Doc
	// The last version that the migration reached. It starts as the version
	// that the document declares.
	reached  *versionEntry
	route    route
	nameRead fieldRead
	// The values that the edits up to the written version removed, which a
	// rewrite deletes, and the warnings of the values.
	removedValues []edit.Removal
	removed       []error
	// The edits up to the written version that a plan ran or left out.
	edits []PlanEdit
	// The warnings that strict mode leaves warnings.
	lenient []error
	// The warnings of the checks, in check order.
	warned []error
	// The warnings of the [WithIgnore] matchers about the document at the
	// written version, which a plan collects. Only the report of a
	// rewritten document holds them.
	rematched []error
	// The problems of the checks, bound, in check order.
	problems []error
	// The index of the document within its file, and of the file.
	index int
	file  int
	// The number of warnings in warned when the edits up to the written
	// version ended. The report of a rewritten document leaves them out.
	earlyWarned int
	// The bytes [afterStart, afterEnd) of the text of the file that after
	// replaces, as the edit package bounds the document.
	afterStart, afterEnd int
	// Whether a document of the file writes a type field.
	typedFile bool
	// Whether the load skips the document, because the document is empty
	// or [WithIgnore] accepts it.
	skipped bool
	// Whether a [WithIgnore] matcher accepts the document at the written
	// version, so a load of the rewritten text skips it. Only a plan sets
	// it.
	skippedAfter bool
	// Whether the document routed to a kind and a version.
	routed bool
	// Whether the document reached the layout of the current version with
	// a name that is a non-empty string.
	hasName bool
	// Whether the document passed its checks up to the written version, so
	// [docState.finish] runs the rest.
	atWritten bool
	// Whether the document passed every check of its own.
	passed bool
	// Whether an error of the finished report binds in the document, so
	// the set of [Registry.Check] leaves it out.
	rejected bool
	// Whether a plan rewrites the document to the written version of its
	// kind.
	rewritten bool
}

// check runs the checks of the document up to the written version in
// order, and stops at the first that fails. [docState.finish] runs the
// rest.
func (d *docState) check(ctx context.Context) {
	doc := d.doc

	err := doc.Err()
	if err != nil {
		d.fail(err)

		return
	}

	if doc.IsEmpty() {
		d.skipped = true

		return
	}

	ignored, warned, err := d.ignored(ctx, doc)
	d.warned = append(d.warned, warned...)

	if err != nil {
		d.fail(err)

		return
	}

	if ignored {
		d.skipped = true

		return
	}

	if !d.routeDoc(ctx) {
		return
	}

	d.routed = true

	d.deprecations()

	d.reached = d.route.version
	d.atWritten = d.startWork() && d.checkSchema(ctx, d.route.version, nil) &&
		d.migrate(ctx, d.route.kind.written)
}

// finish runs the checks of the document after the written version, and
// stops at the first that fails. It does nothing for a document that did
// not pass the checks before them.
func (d *docState) finish(ctx context.Context) {
	if !d.atWritten {
		return
	}

	versions := d.route.kind.versions
	if !d.migrate(ctx, versions[len(versions)-1]) {
		return
	}

	d.readName(ctx)

	if !d.decode(ctx) || !d.checkName() {
		return
	}

	d.passed = true
}

// ignored reports whether a matcher of [WithIgnore] accepts doc, the
// document or its copy from [loader.rematchFile]. It asks the matchers in
// order, and stops at the first that accepts doc or returns an error. It
// also returns the warnings of each match, and binds the error in doc.
func (d *docState) ignored(ctx context.Context, doc *niceyaml.Node) (bool, []error, error) {
	var warned []error

	for _, m := range d.l.reg.cfg.ignores {
		warnings := niceyaml.NewWarnings()

		ok, err := match(isolate(ctx, warnings), m, doc)

		w := warnings.Err()
		if w != nil {
			warned = append(warned, w)
		}

		if err != nil {
			return false, warned, doc.Bind(err) //nolint:wrapcheck // The binding is the problem of the document.
		}

		if ok {
			return true, warned, nil
		}
	}

	return false, warned, nil
}

// rematch asks the matchers of [WithIgnore] about doc, the document at the
// written version in the new text of its file. An error of a matcher fails
// the document.
func (d *docState) rematch(ctx context.Context, doc *niceyaml.Node) {
	ignored, warned, err := d.ignored(ctx, doc)
	if err != nil {
		d.fail(err)

		d.atWritten = false

		return
	}

	d.skippedAfter = ignored
	d.rematched = warned
}

// fail adds err, a problem of a check, bound in the document.
func (d *docState) fail(err error) {
	d.problems = append(d.problems, d.doc.Bind(err))
}

// warn adds w, the warnings that a check collected, to those of the
// document. A nil w does not add a warning.
func (d *docState) warn(w error) {
	if w != nil {
		d.warned = append(d.warned, w)
	}
}

// report adds the problems of the document to the report of the load. The
// load reads some documents as a kind that they do not name, or as the
// unversioned layout of the kind that they name. The first error of such a
// document carries the details of that choice.
//
// A plan sets migrated for a document that it rewrites. The report then
// leaves out the warnings that the rewrite clears. These are the
// deprecation of the version, the warnings of the edits up to the written
// version, and the removals. The plan lists the removals with the file. A
// load of the new text still runs the edits after the written version, so
// the report keeps their warnings. That load also asks the matchers of
// [WithIgnore] about the new text. The report thus holds the warnings of
// that match in place of those about the old text. When a matcher accepts
// the new text, the load skips the document. The report is then empty.
func (d *docState) report(migrated bool) {
	if migrated && d.skippedAfter {
		return
	}

	adoption := d.route.adoption
	problems := slices.Concat(d.problems, d.removed, d.warned)

	if migrated {
		problems = slices.Concat(
			slices.DeleteFunc(slices.Clone(d.problems), func(e error) bool {
				return e == d.versionWarning //nolint:errorlint // The binding itself, not a chain search.
			}),
			d.rematched,
			d.warned[d.earlyWarned:],
		)
	}

	for _, err := range problems {
		for problem := range niceyaml.Problems(err) {
			e := problem.Err

			if len(adoption) > 0 && niceyaml.HasErrors(e) {
				e = d.doc.Bind(niceyaml.Locate(e, niceyaml.WithDetails(adoption...)))
				adoption = nil
			}

			d.l.add(&row{err: e, doc: d, file: d.file, index: d.index})
		}
	}

	for _, w := range d.lenient {
		d.l.add(&row{err: w, doc: d, file: d.file, index: d.index, lenient: true})
	}
}

// rewritable reports whether a rewrite can write the file of the document,
// so a problem that a rewrite clears carries the migrate hint.
func (d *docState) rewritable() bool {
	return d.f.target.kind == inputhook.Disk && !d.f.target.outside
}

// hint returns the migrate hint as the last detail of a problem that a
// rewrite clears. It returns nil when the registry does not have a hint,
// or when a rewrite cannot write the file of the document.
func (d *docState) hint() []error {
	h := d.l.reg.errHint()
	if h == nil || !d.rewritable() {
		return nil
	}

	return []error{h}
}

// skipDetail returns the detail that says how to skip the file of the
// document, which starts with what. It returns the detail for a file that
// a directory walk found, when the file does not hold a document that
// writes a type field. It returns nil for any other file.
func (d *docState) skipDetail(what string) error {
	if d.f.dir == "" || d.typedFile {
		return nil
	}

	return fmt.Errorf("%s, or move the file out of %s", what, d.f.dir)
}

// routeDoc reads the type fields of the document and picks its kind and
// its version. It reports whether the document routed.
func (d *docState) routeDoc(ctx context.Context) bool {
	reg := d.l.reg
	cfg := &reg.cfg
	doc := d.doc
	rt := &d.route

	err := d.checkLayers()
	if err != nil {
		d.fail(err)

		return false
	}

	rt.versionTxt = readTypeField(doc, cfg.versionField)
	if rt.versionTxt.err != nil {
		d.fail(rt.versionTxt.err)

		return false
	}

	if !cfg.versionOnly {
		rt.kindTxt = readTypeField(doc, cfg.kindField)
		if rt.kindTxt.err != nil {
			d.fail(rt.kindTxt.err)

			return false
		}
	}

	switch {
	case cfg.versionOnly:
		if len(reg.kinds) == 0 {
			d.fail(reg.missingTypeFields(doc, false, false, nil))

			return false
		}

		rt.counted = reg.kinds[0]

		return d.routeVersion(reg.kinds[0], "")

	case rt.kindTxt.found:
		name, version := rt.kindTxt.text, rt.versionTxt.text
		rt.wroteKind = name

		entry := reg.names[name]
		rt.counted = entry

		// The version is "" for a document without a version field, and
		// that text names the unversioned layout in a removal.
		if rm := reg.findRemoval(version, name); rm != nil && !listed(entry, rm) {
			d.fail(reg.removedProblem(doc, rm, true, false))

			return false
		}

		if entry == nil {
			d.fail(reg.unknownKind(name, version))

			return false
		}

		if !d.routeVersion(entry, name) {
			return false
		}

		// A document that names a kind with a named version, and leaves
		// the version field out, might have lost that field by mistake.
		if rt.version.cfg.unversioned && len(entry.byName) > 0 {
			rt.adoption = append(rt.adoption, fmt.Errorf("the document has no %s, so %s reads it as an unversioned %s",
				fieldName(cfg.versionField), reg.app(), entry.kind.name))
		}

		return true

	default:
		return d.adopt(ctx)
	}
}

// listed reports whether rm names a version that the kind of entry still
// lists, which a plan still migrates. The removal rm names the kind of
// entry under one of its names. Several removals can name the unversioned
// layout of a kind, each under another name, so the match is on the
// version that rm names.
func listed(entry *kindEntry, rm *removal) bool {
	if entry == nil {
		return false
	}

	for _, v := range entry.versions {
		if v.removal != nil && v.removal.version == rm.version {
			return true
		}
	}

	return false
}

// routeVersion picks the version of entry that the document declares. A
// document without a version field declares the unversioned layout of
// entry. The parameter wrote holds the kind name that the document writes,
// or "" when the document does not have a kind field. It reports whether
// the document routed.
func (d *docState) routeVersion(entry *kindEntry, wrote string) bool {
	reg := d.l.reg
	rt := &d.route
	rt.kind = entry

	if !rt.versionTxt.found {
		first := entry.versions[0]

		switch {
		case first.cfg.unversioned && wrote != "" && first.kindName != wrote:
			d.fail(reg.kindMismatch(first, wrote))

			return false

		case first.cfg.unversioned && first.removal != nil && !d.l.cfg.plan:
			d.fail(reg.removedProblem(d.doc, first.removal, wrote != "", d.rewritable()))

			return false

		case first.cfg.unversioned:
			rt.version = first

			return true

		case entry.removedUnversioned != nil:
			d.fail(reg.removedProblem(d.doc, entry.removedUnversioned, wrote != "", false))

			return false

		default:
			d.fail(reg.missingTypeFields(d.doc, false, true, nil))

			return false
		}
	}

	version := rt.versionTxt.text

	v := entry.byName[version]
	if v == nil {
		name := wrote
		if name == "" {
			name = entry.kind.name
		}

		if rm := reg.findRemoval(version, name); rm != nil {
			d.fail(reg.removedProblem(d.doc, rm, wrote != "", false))

			return false
		}

		d.fail(reg.unknownVersion(entry, version, wrote))

		return false
	}

	if wrote != "" && v.kindName != wrote {
		d.fail(reg.kindMismatch(v, wrote))

		return false
	}

	rt.version = v

	if v.removal != nil && !d.l.cfg.plan {
		d.fail(reg.removedProblem(d.doc, v.removal, wrote != "", d.rewritable()))

		return false
	}

	return true
}

// adopt picks the kind of a document without a kind field. It picks the
// first kind whose [Claim] accepts the document. For a document without
// type fields that no claim accepts, it picks the kind that can take such
// a document without a claim, when the registry holds one such kind. With
// several such kinds, the document fails with the problem of a missing
// kind field, which lists the kinds that [Registry.plainNames] returns.
// When that list is empty, the document fails with the problem of a
// document without type fields. It reports whether the document routed.
func (d *docState) adopt(ctx context.Context) bool {
	reg := d.l.reg
	rt := &d.route
	doc := d.doc
	hasVersion := rt.versionTxt.found

	var entry *kindEntry

	for _, e := range reg.kinds {
		ok, err := d.claims(ctx, e)
		if err != nil {
			d.fail(err)

			return false
		}

		if ok {
			entry = e

			break
		}
	}

	if entry == nil && !hasVersion {
		names := reg.plainNames()

		switch {
		case len(reg.plain) == 1:
			entry = reg.plain[0]

		case len(names) > 0:
			var details []error

			if d.f.dir != "" && !d.typedFile {
				other := "one of them"
				if len(names) == 1 {
					other = article(names[0])
				}

				details = append(details, fmt.Errorf("move the file out of %s if it is not %s", d.f.dir, other))
			}

			d.fail(reg.missingKind(doc, names, details))

			return false
		}
	}

	if entry == nil {
		var details []error

		skip := d.skipDetail("add " + reg.typeFieldsText())
		if skip != nil {
			details = append(details, skip)
		}

		d.fail(reg.missingTypeFields(doc, hasVersion, false, details))

		return false
	}

	rt.counted = entry

	if !d.routeVersion(entry, "") {
		return false
	}

	name := entry.kind.name
	kindField, versionField := fieldName(reg.cfg.kindField), fieldName(reg.cfg.versionField)

	switch {
	case hasVersion || !reg.versioned:
		rt.adoption = append(rt.adoption, fmt.Errorf("the document has no %s, so %s reads it as %s",
			kindField, reg.app(), article(name)))

	default:
		rt.adoption = append(rt.adoption, fmt.Errorf("the document has no %s and no %s, so %s reads it as an "+
			"unversioned %s", versionField, kindField, reg.app(), name))
	}

	if d.f.dir != "" && !d.typedFile {
		rt.adoption = append(rt.adoption, fmt.Errorf("move the file out of %s if it is not %s", d.f.dir,
			article(name)))
	}

	return true
}

// claims reports whether one of the matchers that [Claim] gives the kind
// of e accepts the document. It asks them in order, and stops at the first
// that accepts the document or returns an error. The warnings of each
// match join the warnings of the document.
func (d *docState) claims(ctx context.Context, e *kindEntry) (bool, error) {
	for _, m := range e.kind.cfg.claims {
		warnings := niceyaml.NewWarnings()

		ok, err := match(isolate(ctx, warnings), m, d.doc)

		d.warn(warnings.Err())

		if err != nil || ok {
			//nolint:wrapcheck // The error of the matcher fails the document.
			return ok, err
		}
	}

	return false, nil
}

// article returns name after "a", or after "an" when name starts with a
// vowel.
func article(name string) string {
	if name != "" && strings.ContainsRune("AEIOUaeiou", rune(name[0])) {
		return "an " + name
	}

	return "a " + name
}

// checkLayers checks that the layers of a merged document write the same
// text in each type field.
func (d *docState) checkLayers() error {
	layers := d.doc.Source().Layers()
	if len(layers) < 2 {
		return nil
	}

	reg := d.l.reg

	fields := []paths.Path{reg.cfg.versionField}
	if !reg.cfg.versionOnly {
		fields = append(fields, reg.cfg.kindField)
	}

	type writer struct {
		node *niceyaml.Node
		read fieldRead
	}

	for i, p := range fields {
		var writers []writer

		for _, n := range layers {
			if r := readTypeField(n, p); r.found {
				writers = append(writers, writer{node: n, read: r})
			}
		}

		if len(writers) < 2 {
			continue
		}

		top := writers[len(writers)-1]

		for _, w := range writers[:len(writers)-1] {
			if w.read.text == top.read.text {
				continue
			}

			what := "versions"
			if i == 1 {
				what = "kinds"
			}

			detail := top.node.Bind(niceyaml.NewError(fmt.Sprintf("%s overrides %s", top.read.text, w.read.text),
				niceyaml.AtPath(p)))

			//nolint:wrapcheck // The binding is the problem of the document.
			return w.node.Bind(newProblem(ErrMixedLayers, "layers declare different "+what,
				niceyaml.AtPath(p), niceyaml.WithDetails(detail)))
		}
	}

	return nil
}

// deprecations adds the warnings of a deprecated version and of a
// deprecated kind.
func (d *docState) deprecations() {
	reg := d.l.reg
	rt := &d.route
	v, entry := rt.version, rt.kind

	if v.cfg.deprecated {
		details := append(detailsOf(v.cfg.details), d.hint()...)
		marks := []error{ErrDeprecatedVersion, ErrDeprecated}

		if v.cfg.unversioned {
			d.fail(newWarning(marks, "deprecated unversioned layout of "+entry.kind.name,
				startOf(d.doc), niceyaml.WithDetails(details...)))
		} else {
			d.fail(newWarning(marks, fmt.Sprintf("deprecated version %q", v.cfg.name),
				niceyaml.AtPath(reg.cfg.versionField), niceyaml.WithDetails(details...)))
		}

		d.versionWarning = d.problems[len(d.problems)-1]
	}

	if kc := entry.kind.cfg; kc.deprecated {
		at := startOf(d.doc)

		switch {
		case rt.kindTxt.found:
			at = niceyaml.AtPath(reg.cfg.kindField)
		case rt.versionTxt.found:
			at = niceyaml.AtPath(reg.cfg.versionField)
		}

		marks := []error{ErrDeprecatedKind, ErrDeprecated}

		d.fail(newWarning(marks, fmt.Sprintf("deprecated kind %q", entry.kind.name),
			at, niceyaml.WithDetails(detailsOf(kc.details)...)))
	}
}

// detailsOf returns texts as errors, for the details of a problem.
func detailsOf(texts []string) []error {
	errs := make([]error, 0, len(texts))
	for _, t := range texts {
		errs = append(errs, errors.New(t))
	}

	return errs
}

// checkSchema checks the working copy against the schema of v, and reports
// whether it passed. A version without a schema passes. The check sees
// each type field that [Registry.schemaFields] does not hide, with the
// names of v. It does not see any other type field that the working copy
// writes in place. [schema.Schema.WithoutFields] removes such a field from
// the value that the schema reads.
//
// A schema with a type field that the registry is unsure about fails the
// document without a check. On the unversioned layout, such a schema fails
// only a document that writes the field. The check of every other document
// sees the same value whether or not the schema reads the field.
//
// Each problem of the check takes detail as its last detail, when detail
// is not nil. Only the schema of the current version reports deprecations.
func (d *docState) checkSchema(ctx context.Context, v *versionEntry, detail error) bool {
	if !v.cfg.hasSchema {
		return true
	}

	reg := d.l.reg

	sch, err := reg.schemas.Schema(ctx, v.cfg.schema)
	if err != nil {
		what := fmt.Sprintf("%s cannot load its schema of %s %s", reg.app(), v.kind.kind.name, v.label())
		d.fail(niceyaml.Unchecked(&problemError{msg: what, marks: []error{err}}, niceyaml.WithDetails(err)))

		return false
	}

	if v != v.kind.versions[len(v.kind.versions)-1] {
		sch = sch.WithoutDeprecations()
	}

	fields := reg.schemaFields(v, sch.JSONSchema())

	unsure := false

	for _, p := range fields.unsure {
		if v.cfg.unversioned && !readField(d.work, p).found {
			continue
		}

		d.fail(reg.unsureTypeField(v, p))

		unsure = true
	}

	if unsure {
		return false
	}

	// The load hides only a type field that the working copy writes in
	// place. The check still sees a type field that only a `<<` merge key
	// brings in.
	hide := make([]paths.Path, 0, len(fields.hidden))

	for _, p := range fields.hidden {
		if readField(d.work, p).found {
			hide = append(hide, p)
		}
	}

	if len(hide) > 0 {
		sch = sch.WithoutFields(hide...)
	}

	warnings := niceyaml.NewWarnings()

	err = d.work.Validate(isolate(ctx, warnings), sch)

	d.warn(warnings.Err())

	if err == nil {
		return true
	}

	if detail == nil {
		d.problems = append(d.problems, err)

		return false
	}

	for problem := range niceyaml.Problems(err) {
		d.problems = append(d.problems, d.doc.Bind(niceyaml.Locate(problem.Err, niceyaml.WithDetails(detail))))
	}

	return false
}

// decode decodes the working copy into a value of the Go type of the kind,
// and reports whether the decode passed. The decode admits the type
// fields, and fills each field of the Go type that reads one. When a value
// on the path of a type field decodes itself, that value sees the type
// field too. The decode fails when the value rejects the field. By
// default, the decode rejects every other key that the Go type does not
// declare. A [niceyaml.WithUnknownFields] among the decode options of the
// registry or the kind replaces that mode.
func (d *docState) decode(ctx context.Context) bool {
	reg := d.l.reg
	entry := d.route.kind

	opts := append([]niceyaml.DecodeOption{
		niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject),
		niceyaml.WithAllowedFields(reg.typeFields()...),
	},
		reg.cfg.decodeOptions...)
	opts = append(opts, entry.kind.cfg.decodeOptions...)

	warnings := niceyaml.NewWarnings()

	v, err := entry.kind.decode(isolate(ctx, warnings), d.work, opts)

	// A Validate method reports a field that the document leaves out at
	// the mapping that lacks it, with a detail that names the field.
	b := d.binder()
	d.warn(b.leftOut(warnings.Err()))

	if err != nil {
		d.problems = append(d.problems, b.leftOut(err))

		return false
	}

	d.value = v

	return true
}

// readName reads the name of a document that reached the layout of the
// current version, when its kind has a [NameField]. The name must be a
// non-empty string, as a decode into an any value reads it.
func (d *docState) readName(ctx context.Context) {
	kc := &d.route.kind.kind.cfg
	if !kc.hasNameField {
		return
	}

	d.nameRead = readField(d.work, kc.nameField)
	if d.nameRead.err != nil || !d.nameRead.found {
		return
	}

	v, err := d.work.DecodeAt[any](ctx, kc.nameField, niceyaml.WithSelfValidation(false))
	if s, ok := v.(string); err == nil && ok && s != "" {
		d.name, d.hasName = s, true
	}
}

// checkName reports whether the document holds a name, when its kind has a
// [NameField], and adds the problem of one that does not.
func (d *docState) checkName() bool {
	kc := &d.route.kind.kind.cfg
	if !kc.hasNameField {
		return true
	}

	switch {
	case d.nameRead.err != nil:
		d.problems = append(d.problems, d.work.Bind(d.nameRead.err))

		return false

	case !d.hasName:
		d.problems = append(d.problems, d.work.Bind(newProblem(ErrMissingName, "name must be a non-empty string",
			niceyaml.AtPath(kc.nameField))))

		return false
	}

	return true
}

// objectBinder binds errors in one document of a load, as [Object.Bind]
// does. It holds only what a binding reads, so an [Object] that a caller
// keeps does not keep the rest of its load in memory.
type objectBinder struct {
	// The document as the user wrote it.
	doc *niceyaml.Node
	// The working copy of the document, in the layout of the current
	// version. It is doc itself when the load did not build a copy.
	work *niceyaml.Node
	// The label of the current version of the kind, as messages name it.
	currentLabel string
	// Whether the document declares the current version of its kind.
	atCurrent bool
}

// binder returns a new [objectBinder] for d.
func (d *docState) binder() *objectBinder {
	current := d.route.kind.versions[len(d.route.kind.versions)-1]

	return &objectBinder{
		doc:          d.doc,
		work:         d.work,
		currentLabel: d.l.reg.label(current),
		atCurrent:    d.route.version == current,
	}
}

// bind binds err in the working copy of the document, as [Object.Bind]
// does.
func (b *objectBinder) bind(err error) error {
	return b.leftOut(b.work.Bind(err))
}

// leftOut returns err, an error bound in the document, with a detail on
// each problem at a field that the document leaves out. It returns err as
// it is when it does not add a detail. To build the detail, leftOut walks
// the path of the problem and names the first key that the document lacks.
// The check that reported the problem read the decoded value, so the
// detail also says that the field holds its default.
func (b *objectBinder) leftOut(err error) error {
	if err == nil {
		return nil
	}

	var problems []error

	changed := false

	for problem := range niceyaml.Problems(err) {
		e := problem.Err

		detail := b.leftOutDetail(problem)
		if detail != nil {
			e = b.doc.Bind(niceyaml.Locate(e, niceyaml.WithDetails(detail)))
			changed = true
		}

		problems = append(problems, e)
	}

	if !changed {
		return err
	}

	return b.doc.Bind(hook.Tally(problems)) //nolint:wrapcheck // The binding is the error of the caller.
}

// leftOutDetail returns the detail of problem when its path names a field
// that the document leaves out, and nil otherwise. It returns the detail
// only for a field below a mapping that the decode reads field by field.
// The path names the field as the current version does, so the detail
// names that version for a document that declares an older one. A field
// that a `<<` merge key brings in from a reference document does not count
// as left out. The document does not show what such a merge key brings in.
func (b *objectBinder) leftOutDetail(problem niceyaml.ErrorTree) error {
	p, ok := problem.Path()
	if !ok {
		return nil
	}

	if exists(b.doc, p) || exists(b.work, p) {
		return nil
	}

	res := b.work.DocumentResolver()
	prefix := paths.Doc()

	for sel := range p.Selectors() {
		if sel.Kind != paths.SelectorChild {
			return nil
		}

		next := prefix.Child(sel.Name)

		n, err := res.Node(next)
		if err == nil && !astnode.IsNil(n) {
			prefix = next

			continue
		}

		if errors.Is(err, paths.ErrReferenceAlias) {
			return nil
		}

		holder, err := res.Node(prefix)
		if err != nil || !isMapping(holder) {
			return nil
		}

		if b.atCurrent {
			return fmt.Errorf("the file leaves out %s, so it holds its default", sel.Name)
		}

		return fmt.Errorf("the file leaves out the field that %s names %s, so it holds its default",
			b.currentLabel, sel.Name)
	}

	return nil
}

// exists reports whether doc holds a value at p.
func exists(doc *niceyaml.Node, p paths.Path) bool {
	n, err := doc.DocumentResolver().Node(p)

	return err == nil && !astnode.IsNil(n)
}

// isMapping reports whether node holds a mapping under its anchors and
// tags.
func isMapping(node ast.Node) bool {
	_, ok := astnode.Entries(astnode.Content(node))

	return ok
}
