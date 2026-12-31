package manifest

import (
	"errors"
	"fmt"
	"slices"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/internal/hook"
	"go.jacobcolvin.com/niceyaml/paths"
	"go.jacobcolvin.com/niceyaml/schema"
)

// Each of these sentinels names a cause that this package checks, and
// [errors.Is] finds it in each problem with that cause. A program can thus
// branch on the cause without reading the message. Every other problem of
// a load, a plan, or [Plan.Apply] keeps the errors of its own cause:
//
//   - A document that does not parse matches [niceyaml.ErrSyntax]. A
//     document past the document byte limit or the depth limit of its
//     [niceyaml.Source] does not parse either, but its error matches
//     [niceyaml.ErrLimit] instead.
//   - A value that does not decode matches [niceyaml.ErrDecode]. A key
//     that the Go type does not declare also matches
//     [niceyaml.ErrUnknownField].
//   - A value that breaks a schema matches [schema.ErrViolation], and
//     [errors.As] finds its [*schema.Violation].
//   - A schema that does not load or compile matches [schema.ErrLoad] or
//     [schema.ErrCompile].
//   - A file that a load cannot read keeps the error of the read, such as
//     [fs.ErrPermission]. A link to a file that does not exist matches
//     [fs.ErrNotExist]. A link that a directory walk does not follow
//     matches [input.ErrOutsideLink].
//   - A file or a new text can exceed a limit of its Source, such as that
//     of [niceyaml.WithByteLimit] or [niceyaml.WithDepthLimit]. Its error
//     matches [niceyaml.ErrLimit], and [errors.As] finds its
//     [*niceyaml.LimitError]. A document whose aliases expand past the
//     alias limit of [niceyaml.WithAliasLimit] matches
//     [niceyaml.ErrExcessiveAliasing], so a program that refuses oversized
//     input tests for both.
//   - A document that an edit cannot change keeps the error of the edit
//     package, as the Versions section of the package documentation
//     describes. A refusal of YAML outside the subset that the package
//     edits matches [go.jacobcolvin.com/niceyaml/edit.ErrUnsupported], for
//     example. An edit that passes an argument that the edit package does
//     not take matches [go.jacobcolvin.com/niceyaml/edit.ErrUsage]. An
//     edit that sets a Go value that the engine cannot write matches
//     [go.jacobcolvin.com/niceyaml/edit.ErrValue]. An edit that changes a
//     type field matches [go.jacobcolvin.com/niceyaml/edit.ErrProtected].
//     The author of the edit is at fault for an error that matches
//     ErrUsage, ErrValue, or ErrProtected, so [niceyaml.IsInvalid] does
//     not report it.
//   - An error that an edit, a validator, a matcher of [WithIgnore] or
//     [Claim], or a function of [WithCheck] returns keeps what it matched.
//     The error of a panic in any of them, or in a hook of a decode such
//     as an unmarshaler or a value check, wraps a [*niceyaml.PanicError].
//     [niceyaml.IsInvalid] does not report it.
//   - A file that Apply has not reached when its context ends matches
//     ctx.Err().
//
// [niceyaml.IsInvalid] reports each problem that the files of the user
// cause.
//
// Each row of [Registry.Verify] matches one sentinel too, and
// [niceyaml.IsInvalid] does not report any of them:
//
//   - A schema that does not load or compile matches [schema.ErrLoad] or
//     [schema.ErrCompile].
//   - A type field that a branch or a $ref to another document might read
//     matches [ErrSchemaTypeField].
//   - A type field that a schema requires and does not let its check see
//     matches [ErrUndeclaredTypeField].
//   - A deprecation that a user cannot follow matches
//     [ErrUnfollowableDeprecation].
//   - A default that never applies matches [ErrUnusedDefault].
//
// A test can thus accept the rows of one rule and still fail on the
// others.
var (
	// ErrEncoding indicates a text that is not UTF-8, such as a file with
	// a byte that UTF-8 does not allow or one in UTF-16. It is
	// [niceyaml.ErrEncoding], which the parse of each [niceyaml.Source] of
	// a load returns.
	ErrEncoding = niceyaml.ErrEncoding

	// ErrMissingTypeField indicates a document without a type field that
	// the load reads to pick its kind or its version. It also indicates a
	// type field that is not text, or that needs quotes, such as the
	// version 1.10. The Routing section of the package documentation
	// describes both.
	ErrMissingTypeField = errors.New("missing type field")

	// ErrFieldAlias indicates a type field or a name that comes from an
	// alias or a `<<` merge key. It also indicates a field in whose place
	// a decode might read another key of the mapping, such as 0x10 for 16.
	// The document must write the field itself, without another spelling
	// of its key beside it.
	ErrFieldAlias = errors.New("field comes from an alias")

	// ErrMixedLayers indicates the layers of a merged document that write
	// different text in a type field.
	ErrMixedLayers = errors.New("layers declare different type fields")

	// ErrSchemaTypeField indicates a schema that might read a type field
	// in a branch or behind a $ref to another document, on a version
	// without [SchemaTypeFields]. A load fails each document that it
	// checks against such a schema, as SchemaTypeFields describes. The
	// author of the registry is at fault for the problem, and
	// [Registry.Verify] reports it too.
	ErrSchemaTypeField = errors.New("schema might read a type field")

	// ErrUndeclaredTypeField indicates a type field that the schema of a
	// version requires and that the check of the schema does not see, as
	// [SchemaTypeFields] describes. Such a schema fails every document.
	// Only [Registry.Verify] reports the problem.
	ErrUndeclaredTypeField = errors.New("schema requires a type field that it does not see")

	// ErrUnfollowableDeprecation indicates a deprecated keyword in the
	// schema of the current version whose warning a user cannot follow,
	// such as one on a property that the schema also requires.
	// [Registry.Verify] reports the problem, as its Deprecations section
	// describes. It is the same error value as
	// [schema.ErrUnfollowableDeprecation], which [schema.CheckType]
	// reports.
	ErrUnfollowableDeprecation = schema.ErrUnfollowableDeprecation

	// ErrUnusedDefault indicates a property that the schema of the current
	// version requires, and whose default from [niceyaml.TypeDefaults] is
	// not zero. Every file must write such a property, so the default
	// never applies. [Registry.Verify] reports the problem, as its
	// Defaults section describes. It is the same error value as
	// [schema.ErrUnusedDefault], which [schema.CheckType] reports.
	ErrUnusedDefault = schema.ErrUnusedDefault

	// ErrUnknownKind indicates a kind that the registry does not hold.
	ErrUnknownKind = errors.New("unknown kind")

	// ErrUnknownVersion indicates a version that the kind does not have.
	ErrUnknownVersion = errors.New("unknown version")

	// ErrKindMismatch indicates a document that pairs a version with a
	// kind name that the version does not give. It also indicates a
	// document without a version field that writes a name from [KindName]
	// for a kind that lists [Unversioned]. Such a document declares the
	// layout of Unversioned, which takes the name of the kind.
	ErrKindMismatch = errors.New("version has no such kind name")

	// ErrRemovedVersion indicates a version or an unversioned layout that
	// [WithRemoved] names.
	ErrRemovedVersion = errors.New("removed version")

	// ErrMissingName indicates a manifest without a name that is a
	// non-empty string, of a kind with a [NameField].
	ErrMissingName = errors.New("missing name")

	// ErrDuplicateName indicates two manifests of one kind with one name.
	ErrDuplicateName = errors.New("duplicate name")

	// ErrMissingManifest indicates a kind that [Required] marks and that
	// the set lacks.
	ErrMissingManifest = errors.New("missing manifest")

	// ErrExtraManifest indicates a second manifest of a kind that
	// [Singleton] marks.
	ErrExtraManifest = errors.New("more than one manifest")

	// ErrReadOnly indicates a file that [WriteAtomic] cannot rewrite or
	// cannot replace whole. The doc comment of WriteAtomic lists those
	// files. [Plan.Apply] also refuses each file whose Source merges
	// layers with an error that matches ErrReadOnly. A [WriteFunc] can
	// store a file another way when the error of WriteAtomic matches
	// ErrReadOnly.
	ErrReadOnly = errors.New("read-only file")

	// ErrChanged indicates a file that changed or disappeared after the
	// plan read it.
	ErrChanged = errors.New("file changed")

	// ErrDeprecated indicates the warning about a deprecated version,
	// kind, field, or value. It is [schema.ErrDeprecated], which the
	// warning of a schema check about a deprecated field or value matches.
	// [ErrDeprecatedVersion] and [ErrDeprecatedKind] tell the warning
	// about a version and the warning about a kind apart from the others.
	// Only the warning of a schema check wraps a [*schema.Deprecation],
	// which names each schema that marks the field or the value.
	ErrDeprecated = schema.ErrDeprecated

	// ErrDeprecatedVersion indicates the warning about a version, or the
	// unversioned layout, that [Deprecated] marks. The warning also
	// matches [ErrDeprecated].
	ErrDeprecatedVersion = errors.New("deprecated version")

	// ErrDeprecatedKind indicates the warning about a kind that
	// [DeprecatedKind] marks. The warning also matches [ErrDeprecated].
	ErrDeprecatedKind = errors.New("deprecated kind")

	// ErrRemoved indicates the warning about a value that an edit removed.
	ErrRemoved = errors.New("removed by a migration")
)

// problemError is the error of a problem that a load writes itself. It
// holds the message of the problem, the errors that the problem matches,
// and the error that it wraps, or nil.
type problemError struct {
	err   error
	msg   string
	marks []error
}

// Error returns the message of e.
func (e *problemError) Error() string {
	return e.msg
}

// Is reports whether target matches one of the marks of e.
func (e *problemError) Is(target error) bool {
	return slices.ContainsFunc(e.marks, func(m error) bool { return errors.Is(m, target) })
}

// Unwrap returns the error that e wraps, or nil.
func (e *problemError) Unwrap() error {
	return e.err
}

// DetachErrors returns a copy of e with the error that it wraps and each
// of its marks detached by detach. [niceyaml.Detach] calls it.
func (e *problemError) DetachErrors(detach func(error) error) error {
	c := *e
	c.err = detach(e.err)

	c.marks = make([]error, len(e.marks))
	for i, m := range e.marks {
		c.marks[i] = detach(m)
	}

	return &c
}

// newProblem returns the problem msg, which matches mark, at the location
// of opts. The document is at fault for it.
func newProblem(mark error, msg string, opts ...niceyaml.ErrorOption) error {
	return niceyaml.Invalid(&problemError{msg: msg, marks: []error{mark}}, opts...)
}

// markProblem returns err, a bound problem, so that it matches mark too.
// The result has the text and the location of err.
func markProblem(mark, err error) error {
	//nolint:wrapcheck // The mark does not add text.
	return hook.Rewrap(err, func(inner error) error {
		return &problemError{err: inner, msg: inner.Error(), marks: []error{mark}}
	})
}

// newWarning returns the warning msg, which matches each of marks, at the
// location of opts.
func newWarning(marks []error, msg string, opts ...niceyaml.ErrorOption) error {
	problem := niceyaml.Invalid(&problemError{msg: msg, marks: marks}, opts...)

	return niceyaml.AsWarnings(problem) //nolint:wrapcheck // The mark does not add text.
}

// Problem describes one row of a [*LoadError] that a load, a plan, or
// [Plan.Apply] returns. Each error and each warning of the LoadError wraps
// one, so [errors.As] finds it in each row that [niceyaml.Problems]
// yields. For an error and for a warning, a reporter reads from the
// Problem the kind and the version that the document routed to. A filter
// from [WithWarningFilter] receives the Problem of each warning to decide
// whether the load keeps the warning.
//
// The message of a Problem is the message of Err. Problem does not hold a
// severity of its own, so a warning remains a warning inside it.
// [niceyaml.ErrorTree.Warning] and [niceyaml.HasErrors] tell a warning
// from an error. In strict mode, the row of a warning is an error, but its
// Problem still wraps the warning. [niceyaml.HasErrors] on the row, not on
// the Problem, thus tells whether the row fails the load.
type Problem struct { //nolint:errname // A Problem describes a row, and wraps the error of the row.
	// Err holds the problem that the check produced, with its message
	// unchanged. [errors.Is] finds a sentinel such as
	// [ErrDeprecatedVersion] or [ErrUnknownKind] through it.
	Err error
	// File is the name of the file that messages show, such as
	// "config/menu.yaml". It is empty for a row that does not bind in a
	// file.
	File string
	// Kind is the registered name of the kind that the document routed to,
	// as [Object.Kind] holds it, also for a document that writes an old
	// name from [KindName]. It is empty for a row of a whole file or of
	// the whole set. It is also empty for a document that did not route to
	// a kind, such as one with an unknown kind or a syntax error.
	Kind string
	// Version is the version that the document declares, as
	// [Object.Version] holds it. It is empty for an unversioned document,
	// for a document that did not route to a version, and wherever Kind is
	// empty. In a plan, it is the version that the document declares after
	// [Plan.Apply]. In the result of Apply, it is the version that the
	// file holds. A file that Apply did not write keeps its old version.
	Version string
	// Path is the path that the message shows when HasPath is true, such
	// as `$.spec.legacyPricing~`. It is the zero Path when HasPath is
	// false. A `~` at its end marks a problem about a key. For a migrated
	// document, the path can use the names of a later version, as the
	// Versions section of the package documentation describes. The warning
	// of a value that an edit removes names the value as the file spells
	// it. An edit that renames a key above such a value thus changes the
	// path that a load after [Plan.Apply] shows.
	Path paths.Path
	// HasPath reports whether the row names a path. The zero Path is also
	// the `@` path, so Path alone does not tell a row about a value from a
	// row without a path. Rows without a path include a syntax error, a
	// problem of the whole set, and a warning that binds to a document
	// without a location. A problem about the root value has HasPath set
	// and a Path of `$`.
	HasPath bool
}

// Error returns the message of Err, or an empty string for a nil Err.
func (p *Problem) Error() string {
	if p.Err == nil {
		return ""
	}

	return p.Err.Error()
}

// Unwrap returns Err.
func (p *Problem) Unwrap() error {
	return p.Err
}

// DetachErrors returns a copy of p with Err detached by detach. The copy
// keeps the other fields of p. [niceyaml.Detach] calls it.
func (p *Problem) DetachErrors(detach func(error) error) error {
	c := *p
	c.Err = detach(p.Err)

	return &c
}

// LoadError is the error of a load, a plan, or [Plan.Apply] that reports
// one problem or more. It holds every error and every warning in load
// order, under one heading that counts them, as in "config: 2 errors, 1
// warning". The heading starts with the name of the input when the load
// has one, as [Registry.Load] describes. A LoadError that holds one
// problem reads as that problem alone.
//
// [LoadError.Error] returns the heading, then one line per problem, with
// [niceyaml.ErrorListLimit] lines at most and a last line that counts the
// rest. Every renderer of niceyaml shows the heading above the problems,
// each with its details and its excerpt. [errors.Is], [errors.As], and
// [niceyaml.Problems] reach each problem, and each problem wraps a
// [*Problem].
type LoadError struct {
	// The one problem, or the heading bound over all of them.
	err error
}

// newLoadError returns a [LoadError] over rows, bound problems in load
// order, under a heading bound to named, or nil when rows is empty.
func newLoadError(named *niceyaml.Source, rows []error) error {
	if len(rows) == 0 {
		return nil
	}

	return &LoadError{err: named.Bind(hook.Tally(rows))}
}

// Error returns the heading of e and one line per problem.
func (e *LoadError) Error() string {
	return e.err.Error()
}

// Unwrap returns the error that holds the problems of e: the heading that
// counts them, or the one problem.
func (e *LoadError) Unwrap() []error {
	return []error{e.err}
}

// AsErrors returns a LoadError with an error mark above each warning of e.
// Each warning thus reads as an error, and the heading counts it as one.
// [niceyaml.AsErrors] calls it.
func (e *LoadError) AsErrors() error {
	return &LoadError{err: niceyaml.AsErrors(e.err)}
}

// DetachErrors returns a LoadError over the problems of e, with each
// binding detached by detach. [niceyaml.Detach] calls it.
func (e *LoadError) DetachErrors(detach func(error) error) error {
	return &LoadError{err: detach(e.err)}
}

// panicError is the error of a panic in a function of the app, such as an
// edit, with a message such as "check panicked: boom".
type panicError struct {
	p *niceyaml.PanicError
	// The name of the function that panicked.
	in string
}

// Error returns the name of the function and the value of the panic.
func (e *panicError) Error() string {
	return fmt.Sprintf("%s panicked: %v", e.in, e.p.Value)
}

// Unwrap returns the [niceyaml.PanicError] of the panic.
func (e *panicError) Unwrap() error {
	return e.p
}

// DetachErrors returns a copy of e with the [niceyaml.PanicError] of the
// panic detached by detach. When the app panicked with an error, the copy
// holds that error detached. [niceyaml.Detach] calls it.
func (e *panicError) DetachErrors(detach func(error) error) error {
	c := *e
	if p, ok := detach(e.p).(*niceyaml.PanicError); ok { //nolint:errorlint // The copy of e.p, not a chain search.
		c.p = p
	}

	return &c
}
