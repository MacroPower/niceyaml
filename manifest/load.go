package manifest

import (
	"cmp"
	"context"
	"errors"
	"runtime/debug"
	"slices"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/escape"
	"go.jacobcolvin.com/niceyaml/input"
	"go.jacobcolvin.com/niceyaml/internal/hook"
	"go.jacobcolvin.com/niceyaml/internal/inputhook"
	"go.jacobcolvin.com/niceyaml/matcher"
	"go.jacobcolvin.com/niceyaml/position"
)

// LoadOption configures one load or plan.
//
// Available options:
//   - [WithWarningsAsErrors]
//   - [WithWarningFilter]
//   - [WithSetChecks]
//   - [WithSkips]
type LoadOption func(*loadConfig)

// loadConfig holds the settings that each [LoadOption] configures.
type loadConfig struct {
	// The edits and the places that [WithSkips] leaves out of a plan.
	skips map[skipKey]skipped
	// The functions of WithWarningFilter, in the order given.
	filters     []func(*Problem) bool
	strict      bool
	noSetChecks bool
	// Whether the checks run for a plan. A plan migrates a document at a
	// version that a removal names. The load reports each file after it
	// knows whether the plan rewrites the file.
	plan bool
}

// skipKey names one edit of one document of a file.
//
//nolint:unused // The fields make up the key of a map, which compares them.
type skipKey struct {
	file     string
	id       EditID
	document int
}

// skipped is what a plan leaves out of one edit of one document.
type skipped struct {
	// The places that the plan leaves out.
	places []int
	// Whether the plan leaves out the whole edit.
	whole bool
}

// Skip names one edit that a plan leaves out of one document, or places of
// that edit, as [WithSkips] takes it.
type Skip struct {
	// File is the name of the file that holds the document, as
	// [niceyaml.Source.Name] returns it and as [PlanEdit.File] holds it.
	File string
	// Edit names the edit.
	Edit EditID
	// Places holds the index of each place of the edit that the plan
	// leaves out, as [edit.Op.Place] counts the places. A Skip without
	// places leaves out the whole edit.
	Places []int
	// Document is the index of the document among the documents of the
	// file, from 0, as [PlanEdit.Document] holds it.
	Document int
}

// WithSkips is a [LoadOption] that leaves edits, or places of edits, out
// of the plan of [Registry.PlanMigration]. A program that reviews a
// migration with its user passes the edits that the user rejects. The plan
// still moves each document to its written version, and it still runs each
// check of a document on the result. A document that needs an edit that
// the plan left out thus fails its check and blocks its file, so
// [Plan.Apply] does not write it.
//
// A load ignores the option, because a load reads each file as every edit
// leaves it.
func WithSkips(skips ...Skip) LoadOption {
	return func(c *loadConfig) {
		if c.skips == nil {
			c.skips = make(map[skipKey]skipped, len(skips))
		}

		for _, s := range skips {
			k := skipKey{file: s.File, id: s.Edit, document: s.Document}
			was := c.skips[k]
			was.places = append(was.places, s.Places...)
			was.whole = was.whole || len(s.Places) == 0
			c.skips[k] = was
		}
	}
}

// newLoadConfig returns the settings of opts.
func newLoadConfig(opts []LoadOption) loadConfig {
	var c loadConfig

	for _, opt := range opts {
		opt(&c)
	}

	return c
}

// WithWarningsAsErrors is a [LoadOption] that turns each warning that the
// functions of [WithWarningFilter] keep into an error, as
// [niceyaml.AsErrors] does. The load then fails on a deprecation, and each
// message loses its "warning:" label. An app sets it from a flag, so a CI
// pipeline catches a deprecated file before a release removes support for
// it.
func WithWarningsAsErrors(strict bool) LoadOption {
	return func(c *loadConfig) {
		c.strict = strict
	}
}

// WithWarningFilter is a [LoadOption] that adds a function that decides
// which warnings a load keeps. A load keeps a warning only when every such
// function keeps it. A nil function adds nothing.
//
// The functions run in the order given. Each gets the warnings that the
// functions before it keep, one at a time in load order, each as a
// [*Problem]. It returns false to drop a warning. The functions run before
// [WithWarningsAsErrors] applies, so a dropped warning never fails a
// strict load. A filter that accepts a deprecated version for a while
// matches [ErrDeprecatedVersion] with the Kind and Version of the warning.
// A filter that accepts a deprecated field or value reads the schema path
// from the [*schema.Deprecation] that [errors.As] finds in the warning.
func WithWarningFilter(keep func(*Problem) bool) LoadOption {
	return func(c *loadConfig) {
		c.filters = append(c.filters, keep)
	}
}

// WithSetChecks is a [LoadOption] that sets whether a load runs the checks
// across the set: duplicate names, [Required], [Singleton], and
// [WithCheck]. An app turns them off when its input holds part of the set,
// such as the files that a commit changes.
func WithSetChecks(enabled bool) LoadOption {
	return func(c *loadConfig) {
		c.noSetChecks = !enabled
	}
}

// Load reads the documents of in and returns the [Set] of their manifests.
// It checks every file and every document before it returns, and a problem
// in one does not stop the others. A load that fails returns a nil set and
// a [*LoadError] that holds every error and every warning in load order. A
// load that passes returns its warnings from [Set.Warnings].
// [Registry.Check] runs the same checks and returns the manifests that
// pass beside the problems.
//
// Load also hands each warning that it keeps to the [niceyaml.Warnings]
// collector on ctx, whether the load passes or fails. A warning that
// [WithWarningsAsErrors] turns into an error does not reach the collector.
// The Warnings section of the package documentation describes the form of
// each warning.
//
// The heading of the error starts with the name of the input. The name is
// the path of a lone [input.Path] or [input.FS] input, or the name of a
// lone [input.Stdin] or [input.Reader] input. A lone [input.Sources] input
// that holds one [niceyaml.Source] gives the name of that Source. Any
// other load leaves the name out.
//
// Load fails before it reads a file for each problem that fails
// [input.Input.Files]. A pattern that the input rejects gives an error
// that matches [input.ErrInvalidPattern]. An input path that does not
// exist gives an error that matches [fs.ErrNotExist]. A load whose ctx
// ends fails with an error that matches ctx.Err().
func (r *Registry) Load(ctx context.Context, in input.Input, opts ...LoadOption) (*Set, error) {
	c, err := r.Check(ctx, in, opts...)
	if err != nil {
		return nil, err
	}

	return c.set, nil
}

// Check reads the documents of in and runs the checks of [Registry.Load].
// It returns the manifests that pass beside the problems of the load. An
// editor can thus show the problems of each file and still use the
// manifests that pass.
//
// The error that Check returns is the error that Load returns for the same
// input. When the documents hold a problem, Check returns a non-nil
// [*Checked] beside that error, and [Checked.Err] returns the same error.
// An editor that wants the manifests that pass thus tests the result for
// nil, not the error. Check returns a nil result only when it cannot
// finish. One such case is a ctx that ends. The other is an input that
// fails before Check reads a file, such as a pattern that Load rejects or
// an input path that does not exist.
//
// Check hands its warnings to the [niceyaml.Warnings] collector on ctx, as
// Load does.
func (r *Registry) Check(ctx context.Context, in input.Input, opts ...LoadOption) (*Checked, error) {
	cfg := newLoadConfig(opts)

	l, err := r.check(ctx, in, cfg)
	if err != nil {
		return nil, err
	}

	if !cfg.noSetChecks {
		l.checkNames()
		l.checkCounts()
	}

	set := l.newSet()

	if !cfg.noSetChecks && !l.failed() {
		err := l.runChecks(ctx, set)
		if err != nil {
			return nil, err
		}
	}

	rows := l.finishRows(l.rows)

	c := &Checked{}
	c.err, c.warnings = l.outcome(rows)

	deliver(ctx, rows)

	// Build a new set rather than filter the one that the functions of
	// WithCheck saw, because a function might keep that set. It holds each
	// document that passed its own checks, even one that a later error
	// binds in.
	if c.err != nil {
		l.reject(rows)

		set = l.newSet()
	}

	set.warnings = c.warnings
	c.set = set

	return c, c.err
}

// Checked is the outcome of [Registry.Check]: the manifests that pass,
// beside the problems of the load.
//
// The methods of a Checked are safe for concurrent use.
//
// Receive instances from [Registry.Check].
type Checked struct {
	set      *Set
	err      error
	warnings error
}

// Set returns the manifests of the documents that do not hold an error, in
// load order. A document holds an error when one of its own checks fails,
// or when a later error binds in it.
//
// The checks across the set bind an error in each manifest of a
// [Singleton] kind after the first. They also bind one in each manifest
// that repeats the name of an earlier manifest of its kind. An error that
// a function of [WithCheck] binds with [Object.Bind] binds in the document
// of the [Object]. [WithWarningsAsErrors] binds each error that it makes
// from a warning in the document of the warning. An error of a whole file
// or of the whole set does not bind in a document and does not remove a
// manifest. A [Required] kind that the set lacks causes such an error.
//
// When [Checked.Err] returns nil, the set is the one that [Registry.Load]
// returns. When Err returns an error, the set might lack a Required kind.
// It might also hold a manifest with a problem that only a function of
// WithCheck finds, such as a reference that dangles. Those functions run
// only when the load does not find an error in the files, the documents,
// or the checks of names and counts. They run before WithWarningsAsErrors
// turns warnings into errors.
func (c *Checked) Set() *Set {
	return c.set
}

// Err returns the problems of the load as a [*LoadError] that holds the
// warnings too, or nil when the load did not find an error. It is the
// error that [Registry.Check] and [Registry.Load] return.
func (c *Checked) Err() error {
	return c.err
}

// Warnings returns the warnings of the load as a [*LoadError], or nil when
// the load did not find a warning or [Checked.Err] returns an error. The
// Warnings method of the set from [Checked.Set] returns the same.
func (c *Checked) Warnings() error {
	return c.warnings
}

// loader holds the state of one load.
type loader struct {
	reg *Registry
	// The empty Source that a problem of the whole set binds to, named as
	// the heading of the load.
	named *niceyaml.Source
	// The number of calls of each edit that ran.
	calls map[EditID]int
	// The details of each directory input that did not select a file.
	empty []string
	files []*file
	docs  []*docState
	// The documents of docs, by the index of the file and of the document.
	byPlace map[docPlace]*docState
	rows    []*row
	cfg     loadConfig
}

// docPlace names a document of a load: the index of its file and its index
// within the file.
//
//nolint:unused // The fields tell the keys of a map apart.
type docPlace struct {
	file, index int
}

// row is one problem of a load, with the key that sorts it in load order.
type row struct {
	err error
	doc *docState
	// The index of the file of the problem, or the number of files for a
	// problem of the whole set.
	file int
	// The index of the document within its file, or -1 for a problem of
	// the whole file.
	index int
	pos   position.Position
	// Whether the problem lacks a position. Such a problem sorts first
	// within its document.
	unplaced bool
	// Whether the problem is a warning that strict mode leaves a warning.
	lenient bool
}

// check reads the files of in and runs the checks of each document.
func (r *Registry) check(ctx context.Context, in input.Input, cfg loadConfig) (*loader, error) {
	rd, err := inputhook.Read(ctx, in, r.cfg.typeRules)
	if err != nil {
		return nil, err //nolint:wrapcheck // The input names the problem.
	}

	l := &loader{
		reg:   r,
		cfg:   cfg,
		named: namedSource(rd.Heading),
		empty: rd.Empty,
		files: make([]*file, 0, len(rd.Files)),
	}

	for _, f := range rd.Files {
		l.files = append(l.files, newFile(f))
	}

	for i, f := range l.files {
		err := ctx.Err()
		if err != nil {
			return nil, err //nolint:wrapcheck // The load ends with the error of its context.
		}

		l.checkFile(ctx, i, f)
	}

	err = ctx.Err()
	if err != nil {
		return nil, err //nolint:wrapcheck // The load ends with the error of its context.
	}

	return l, nil
}

// checkFile runs the checks of each document of f, the file at index i.
func (l *loader) checkFile(ctx context.Context, i int, f *file) {
	if f.err != nil {
		l.add(&row{err: f.err, file: i, index: -1, unplaced: true})

		f.blocked = true

		return
	}

	docs := f.src.Documents()
	typed := slices.ContainsFunc(docs, l.writesTypeField)

	// The index of a document counts every document of the file, as a
	// binding reports it. It thus counts the empty documents that docs
	// leaves out.
	for _, doc := range docs {
		d := &docState{l: l, f: f, file: i, index: doc.DocumentIndex(), doc: doc, typedFile: typed}
		d.check(ctx)

		if d.skipped {
			continue
		}

		l.addDoc(d)

		f.docs = append(f.docs, d)

		if !l.cfg.plan {
			d.finish(ctx)
			d.report(false)
		}
	}

	if l.cfg.plan {
		l.rematchFile(ctx, f)

		for _, d := range f.docs {
			d.finish(ctx)
		}

		l.planFile(i, f)
	}
}

// file is one file that a load reads.
type file struct {
	// The problem of the file as a whole, bound, or nil.
	err error
	// The Source of the file, or nil when the read of the file failed.
	src *niceyaml.Source
	// The change of the file that a plan writes, or nil.
	plan *PlanFile
	// The name of the directory input whose walk found the file, or "".
	dir string
	// The name of the file, as the input gives it.
	name string
	// The documents of the file that the load checked, in order.
	docs []*docState
	// Where [WriteAtomic] writes the file.
	target target
	// The number of documents of the file that fail to route, so a plan
	// leaves them as they are.
	notMigrated int
	// Whether a problem blocks the rewrite of the file.
	blocked bool
}

// newFile returns the file of a load that the input package read as f.
func newFile(f inputhook.File) *file {
	return &file{
		err:  f.Err,
		src:  f.Source,
		dir:  f.Dir,
		name: f.Name,
		target: target{
			root:    f.Target.Root,
			path:    f.Target.Path,
			kind:    f.Target.Kind,
			outside: f.Target.Outside,
		},
	}
}

// label returns the name of f as the lines of a header or a summary show
// it. It escapes the name for one row, as a [*niceyaml.SourceError] draws
// the name of its source.
func (f *file) label() string {
	return escape.Line(f.name)
}

// namedSource returns an empty Source with the given name. A problem
// without a document of its own binds in such a Source.
func namedSource(name string) *niceyaml.Source {
	return niceyaml.NewSourceFromString("", niceyaml.WithName(name))
}

// writesTypeField reports whether doc writes a type field.
func (l *loader) writesTypeField(doc *niceyaml.Node) bool {
	if doc.Err() != nil || doc.IsEmpty() {
		return false
	}

	v := readTypeField(doc, l.reg.cfg.versionField)
	if v.found || v.err != nil {
		return true
	}

	if l.reg.cfg.versionOnly {
		return false
	}

	k := readTypeField(doc, l.reg.cfg.kindField)

	return k.found || k.err != nil
}

// add adds the problems of tmpl.err to the report, each as a row with the
// sort key of tmpl.
func (l *loader) add(tmpl *row) {
	for problem := range niceyaml.Problems(tmpl.err) {
		r := *tmpl
		r.err = problem.Err
		r.pos, r.unplaced = problem.Position()
		r.unplaced = !r.unplaced

		if r.doc == nil && r.file == len(l.files) && problem.Source() != nil {
			r.file, r.index = l.locate(problem)
		}

		l.rows = append(l.rows, &r)
	}
}

// locate returns the index of the file and of the document of problem, a
// row bound in a file of the load. For a problem that does not bind in a
// file of the load, it returns the number of files and -1.
func (l *loader) locate(problem niceyaml.ErrorTree) (int, int) {
	src := problem.Source()

	for i, f := range l.files {
		if f.src != nil && f.src == src {
			idx, ok := problem.DocumentIndex()
			if !ok {
				return i, -1
			}

			return i, idx
		}
	}

	return len(l.files), -1
}

// failed reports whether a row of the load is an error.
func (l *loader) failed() bool {
	return slices.ContainsFunc(l.rows, func(r *row) bool { return niceyaml.HasErrors(r.err) })
}

// reject marks each document that an error of rows binds in, so newSet
// leaves it out. The rows must be finished, so that strict mode has turned
// its warnings into errors.
func (l *loader) reject(rows []*row) {
	for _, r := range rows {
		if d := l.docOf(r); d != nil && niceyaml.HasErrors(r.err) {
			d.rejected = true
		}
	}
}

// docOf returns the document of the row r, or nil for a row of a whole
// file or of the whole set.
func (l *loader) docOf(r *row) *docState {
	if r.doc == nil && r.file < len(l.files) && r.index >= 0 {
		return l.docAt(r.file, r.index)
	}

	return r.doc
}

// finishRows returns rows in load order, and wraps each row in a
// [*Problem]. It applies the functions of [WithWarningFilter] and the
// strict mode of [WithWarningsAsErrors] to the warnings.
func (l *loader) finishRows(rows []*row) []*row {
	slices.SortStableFunc(rows, compareRows)

	out := make([]*row, 0, len(rows))

	for _, r := range rows {
		p := l.problemOf(r)
		wrapped := wrapIn(r.err, p)

		if !niceyaml.HasErrors(r.err) {
			if !l.keeps(p) {
				continue
			}

			if l.cfg.strict && !r.lenient {
				wrapped = niceyaml.AsErrors(wrapped)
			}
		}

		r.err = wrapped
		out = append(out, r)
	}

	return out
}

// keeps reports whether every function of [WithWarningFilter] keeps p. The
// functions run in order, and the first that drops p ends the check.
func (l *loader) keeps(p *Problem) bool {
	for _, keep := range l.cfg.filters {
		if keep != nil && !keep(p) {
			return false
		}
	}

	return true
}

// wrapProblem returns the error of r wrapped in a [*Problem]. It does not
// apply the filters or the strict mode.
func (l *loader) wrapProblem(r *row) error {
	return wrapIn(r.err, l.problemOf(r))
}

// wrapIn returns err, a bound problem, with p around the error that err
// binds.
func wrapIn(err error, p *Problem) error {
	//nolint:wrapcheck // The wrapper is the problem of the row.
	return hook.Rewrap(err, func(inner error) error {
		p.Err = inner

		return p
	})
}

// outcome returns a [*LoadError] that holds the finished rows. It returns
// the LoadError as the error when a row holds an error, and as the
// warnings otherwise. Both results are nil when rows is empty.
func (l *loader) outcome(rows []*row) (error, error) {
	errs := make([]error, 0, len(rows))
	for _, r := range rows {
		errs = append(errs, r.err)
	}

	if slices.ContainsFunc(errs, niceyaml.HasErrors) {
		return newLoadError(l.named, errs), nil
	}

	return nil, newLoadError(l.named, errs)
}

// deliver hands each warning of rows, the finished rows of a load, to the
// collectors of ctx. Strict mode has turned some warnings into errors, and
// those rows do not reach the collectors.
func deliver(ctx context.Context, rows []*row) {
	for _, r := range rows {
		if !niceyaml.HasErrors(r.err) {
			niceyaml.WarnValue(ctx, r.err)
		}
	}
}

// isolate returns a copy of ctx whose collector is w alone, as
// [hook.Isolate] describes. Each check of a load runs with such a copy.
// The warnings of the check thus reach the collectors of the caller only
// through [deliver], after the load filters them.
func isolate(ctx context.Context, w *niceyaml.Warnings) context.Context {
	return hook.Isolate(ctx, w)
}

// compareRows orders two rows in load order: by file, then by document,
// then by position, with the rows that lack a position first.
func compareRows(a, b *row) int {
	return cmp.Or(
		cmp.Compare(a.file, b.file),
		cmp.Compare(a.index, b.index),
		compareBool(b.unplaced, a.unplaced),
		a.pos.Compare(b.pos),
	)
}

// compareBool orders false before true.
func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	default:
		return -1
	}
}

// problemOf returns the [*Problem] that describes the row r. A plan gives
// the version that a document declares after Apply. Apply leaves a file
// that it does not write as it was, so the check after Apply gives the
// version that the file declares.
func (l *loader) problemOf(r *row) *Problem {
	p := &Problem{}

	tree := niceyaml.NewErrorTree(r.err)
	p.Path, p.HasPath = tree.Path()

	if src := tree.Source(); src != nil && r.file < len(l.files) {
		p.File = src.Name()
	}

	d := l.docOf(r)
	if d != nil && d.route.kind != nil {
		p.Kind = d.route.kind.kind.name

		v := d.route.version
		if d.rewritten && l.cfg.plan {
			v = d.route.kind.written
		}

		if v != nil && !v.cfg.unversioned {
			p.Version = v.cfg.name
		}
	}

	return p
}

// docAt returns the document at index of the file at file, or nil.
func (l *loader) docAt(file, index int) *docState {
	return l.byPlace[docPlace{file: file, index: index}]
}

// addDoc adds d to the documents of the load.
func (l *loader) addDoc(d *docState) {
	if l.byPlace == nil {
		l.byPlace = make(map[docPlace]*docState)
	}

	l.docs = append(l.docs, d)
	l.byPlace[docPlace{file: d.file, index: d.index}] = d
}

// runChecks runs the checks of [WithCheck] with set, and adds their
// problems to the report. A panic in a check fails the load with a
// [niceyaml.PanicError].
func (l *loader) runChecks(ctx context.Context, set *Set) error {
	warnings := niceyaml.NewWarnings()
	cctx := isolate(ctx, warnings)

	for _, check := range l.reg.cfg.checks {
		err := runCheck(cctx, check, set)
		if ctx.Err() != nil {
			return ctx.Err() //nolint:wrapcheck // The load ends with the error of its context.
		}

		l.addChecked(err)
	}

	l.addChecked(warnings.Err())

	return nil
}

// addChecked adds err, the result of a check of [WithCheck], to the
// report. A problem that does not bind in a Source binds to the heading of
// the load.
func (l *loader) addChecked(err error) {
	if err == nil {
		return
	}

	for problem := range niceyaml.Problems(err) {
		bound := problem.Err
		if problem.Source() == nil {
			bound = l.named.Bind(problem.Err)
		}

		l.add(&row{err: bound, file: len(l.files), index: -1, unplaced: true})
	}
}

// runCheck calls check with set and returns its error, or the
// [niceyaml.PanicError] of a panic in it.
func runCheck(ctx context.Context, check func(context.Context, *Set) error, set *Set) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = &panicError{in: "check", p: &niceyaml.PanicError{Value: v, Stack: debug.Stack()}}
		}
	}()

	return check(ctx, set)
}

// match reports whether m accepts doc and returns the error of m, or the
// [niceyaml.PanicError] of a panic in m.
func match(ctx context.Context, m matcher.Matcher, doc *niceyaml.Node) (bool, error) {
	var ok bool

	err := func() (err error) {
		defer func() {
			if v := recover(); v != nil {
				ok, err = false, &panicError{in: "matcher", p: &niceyaml.PanicError{Value: v, Stack: debug.Stack()}}
			}
		}()

		ok, err = m.Match(ctx, doc)

		return err //nolint:wrapcheck // The error of the matcher fails the document.
	}()

	return ok, err
}

// errHint returns the migrate hint of the registry as an error, or nil
// when the registry does not have one.
func (r *Registry) errHint() error {
	if r.cfg.migrateHint == "" {
		return nil
	}

	return errors.New(r.cfg.migrateHint)
}
