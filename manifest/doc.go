// Package manifest loads configuration that users write the way they write
// Kubernetes manifests. An app reads every YAML file in a directory that
// the user names. Each document declares what it is with an `apiVersion`
// field and a `kind` field. A load decodes each document into the Go type
// that the app registered for its kind.
//
// # Registries
//
// A [Registry] holds the kinds of an app. Each kind has one Go type, for
// its current version, and lists its versions oldest first:
//
//	var Registry = manifest.MustNewRegistry(
//		manifest.WithAppName("cafe"),
//		manifest.WithKinds(
//			manifest.NewKind[Cafe]("Cafe",
//				manifest.NameField(paths.Doc().Child("metadata", "name")),
//				manifest.Required(),
//				manifest.Singleton(),
//				manifest.Version("cafe.jacobcolvin.com/v1",
//					manifest.Schema(schema.FileFS(schemas, "schemas/cafe.v1.json")),
//				),
//			),
//		),
//	)
//
// [NewRegistry] returns an error for a registry that contradicts itself,
// such as a kind that lists a version twice, and [MustNewRegistry] panics
// on one. [Registry.Verify] loads and compiles the schema of each version,
// so a test catches a broken schema before a user meets it. It also
// catches a deprecated field that the user cannot remove.
//
// [Registry.Kinds] lists the kinds and versions that a registry reads, and
// [Registry.VersionField] and [Registry.KindField] give the paths of the
// type fields. A test, a command that lists the kinds, or a generator of
// docs thus reads the declaration of the registry and does not keep a copy
// of it:
//
//	for _, k := range Registry.Kinds() {
//		for _, v := range k.Versions {
//			fmt.Println(k.Name, v.Name, v.Deprecated)
//		}
//	}
//
// # Versions
//
// Each version except the oldest can hold edits that bring a document from
// the version before it. [Migrate] adds each edit. A load runs the edits
// of each version after the one that a document declares, in order. The
// app thus reads one version of each kind, and a load does not change the
// file of the user. The author of a new version writes its edits against
// the previous version alone:
//
//	manifest.Version("cafe.jacobcolvin.com/v1",
//		manifest.Migrate(spec.Child("cost"), func(_ context.Context, n *edit.Node) error {
//			return n.SetKey("price")
//		}),
//	),
//
// An edit is a path and a [go.jacobcolvin.com/niceyaml/edit.Func]. Each
// edit of a version runs as one
// [go.jacobcolvin.com/niceyaml/edit.Doc.Apply], which calls the Func once
// for each place that the path selects, in document order. Each call gets
// a node that reads the value there and changes the document. Each call
// sees the changes of the calls before it. A call can also give the edit
// a title and a reason for the user, with
// [go.jacobcolvin.com/niceyaml/edit.Node.SetEditTitle] and
// [go.jacobcolvin.com/niceyaml/edit.Node.SetEditReason]. A document
// that moves into the next version gets the type fields of that version,
// so an edit never writes them. An error from an edit fails the document,
// and a panic in an edit fails it with a [niceyaml.PanicError].
//
// The edits change a subset of YAML, as the Supported YAML section of the
// edit package lists it. A document that migrates fails with an error that
// matches [go.jacobcolvin.com/niceyaml/edit.ErrUnsupported] in each of
// these cases:
//
//   - It holds a construct that [go.jacobcolvin.com/niceyaml/edit.New]
//     refuses.
//   - An edit returns the error of a call that refuses a construct.
//   - The check of the text after a call refuses a construct that the call
//     wrote.
//
// An edit reads and changes the document as niceyaml's decode reads it.
//
// An edit must make the same changes for the same document. A load runs it at
// each load of an older document, and a plan runs it again. An edit that
// reads the clock, the environment, or a random source thus gives each run
// a different document.
//
// An edit should build the values that it sets from types that it declares
// itself and from the standard library. A Go type of the app might change
// in a later version, and the edit must still write what it wrote before.
//
// Every error and every warning about a migrated document binds at the
// line that the user wrote. Its path can use the names of a later version
// than the file declares. So after an edit renames old to spec, a decode
// error at the port shows $.spec.port.
//
// An edit removes a value of the file with
// [go.jacobcolvin.com/niceyaml/edit.Node.Remove], with
// [go.jacobcolvin.com/niceyaml/edit.Node.Update], or with a
// [go.jacobcolvin.com/niceyaml/edit.Node.Set] that drops an entry of a
// mapping. Each such value warns with an error that matches [ErrRemoved],
// and it has a row in [PlanFile.Header] and in [PlanFile.Removals]. A Set
// can also delete values without a warning and without a row, as its doc
// comment describes. So an edit that writes a decoded value back uses
// Update.
//
// An edit that renames or relocates a field calls
// [go.jacobcolvin.com/niceyaml/edit.Node.SetKey] or
// [go.jacobcolvin.com/niceyaml/edit.Node.Move] before a Set of the
// mapping. An edit that drops a field on purpose calls Remove with
// [go.jacobcolvin.com/niceyaml/edit.WithReason] before the Set. The
// warning then shows the reason as a detail.
//
// An error at a value that an edit set carries a detail that names the
// edit, as in "cafe.jacobcolvin.com/v1 sets $.spec.dietary from this
// value". The detail gives the version of the edit and the path that the
// edit gave its call. It keeps that path when a later edit moves or
// renames the value. The error shows the path where its check found the
// problem, such as $.spec.dietary[0] for an item of the list that the edit
// set.
//
// Versions compare by their place in the list and never by their text. A
// rewrite writes the current version of each kind, or the older version
// that [Written] marks. [Object.UpToDate] reports whether a document
// declares that version or a newer one.
//
// A load decodes each manifest from the defaults that
// [niceyaml.TypeDefaults] gives its Go type, through
// [niceyaml.OverrideTypeRules] in the options of [WithDecodeOptions] and
// [DecodeOptions]. The defaults belong to the current version, so do not
// pass them to [WithTypeRules]. The rules there also reach the decodes of
// the edits. A changed default changes the meaning of every file that
// leaves the field out. The author thus ships the change as a new version,
// whose edit writes the old default where the field is missing.
//
// # Rewriting Files
//
// A rewrite moves each document to the written version of its kind. A user
// who upgrades thus gets files that the new release reads without edits.
// [Registry.PlanMigration] runs the checks of a load on each document and
// computes the new text of each file, but it does not write a file.
// [Plan.Apply] writes the files that change. When a document holds a
// problem, PlanMigration returns the plan beside the error. A program that
// migrates the other files thus tests the plan for nil, not the error:
//
//	plan, err := config.Registry.PlanMigration(ctx, input.Path(dir))
//	if plan == nil {
//		return err
//	}
//
//	for _, f := range plan.Files() {
//		fmt.Println(f.Header())
//
//		hunks, err := f.Diff(ctx, 3)
//		if err != nil {
//			return err
//		}
//
//		lipgloss.Println(printer.New().Print(hunks))
//	}
//
//	res, err := plan.Apply(ctx)
//	fmt.Println(res.Summary())
//
//	return err
//
// A rewrite keeps every byte that an edit leaves alone: the comments, the
// blank lines, the key order, the quoting, and the line endings. A
// document that fails to parse, or that routes and then fails a check,
// blocks its file. A rewrite thus never migrates a document that fails a
// check. A document that fails to route keeps its text, and a rewrite
// still migrates the other documents of its file.
//
// A value that an edit removes appears in [PlanFile.Header] and
// [PlanFile.Removals]. The Versions section names the calls of an edit
// that remove a value, and it says which call can delete a value without a
// row.
//
// Header, [Plan.Summary], and [Result.Summary] write lines for a terminal.
// A program that renders a plan another way, such as a JSON report or a
// table, reads the same facts as fields. [PlanFile.Documents] gives the
// kind, the name, the versions, and the removed values of each document
// that migrates. [Plan.Counts] and [Result.Counts] give the numbers that a
// summary counts:
//
//	for _, f := range plan.Files() {
//		for _, d := range f.Documents() {
//			report.Add(f.Source().Name(), d.Kind, d.Name, d.From, d.To)
//		}
//	}
//
// A program that reviews a rewrite with its user reads [Plan.Edits]. It
// holds each edit of the rewrite, the text of the document before and
// after the edit, and each call of the edit that changed that text. It
// also holds the title and the reason that the calls gave the edit. The
// program passes the edits that the user rejects to [WithSkips] and plans
// again:
//
//	plan, err := config.Registry.PlanMigration(ctx, input.Path(dir),
//		manifest.WithSkips(manifest.Skip{File: e.File, Document: e.Document, Edit: e.ID}))
//
// The plan without those edits still runs each check of a document, and
// [Plan.Apply] still writes each file atomically. A document that needs an
// edit that the plan left out fails its check and blocks its file. The
// yamlmigrate bubble of the bubbles module is such a review.
//
// By default, Apply writes each file with [WriteAtomic], whose doc comment
// gives the rules of a write. A file that WriteAtomic cannot rewrite fails
// with an error that matches [ErrReadOnly], such as a file that an
// [input.Path] input did not read from disk. The plan of such a file still
// holds its new text, so a dry run shows the diff. A file that changed
// after the plan read it fails with an error that matches [ErrChanged]
// instead.
//
// An app that keeps its files elsewhere passes Apply a [WriteFunc] through
// [WithWriter], and the [Result] counts the files that the WriteFunc
// writes. A WriteFunc can also try WriteAtomic first and store a file
// another way when the error matches ErrReadOnly:
//
//	write := func(ctx context.Context, f *manifest.PlanFile) error {
//		err := manifest.WriteAtomic(ctx, f)
//		if !errors.Is(err, manifest.ErrReadOnly) {
//			return err
//		}
//
//		return store.Swap(ctx, f.Source().Name(), f.Source().Text(), f.After())
//	}
//
//	res, err := plan.Apply(ctx, manifest.WithWriter(write))
//
// # Loading
//
// [Registry.Load] reads the files of an [input.Input] and returns a [Set]:
//
//	set, err := config.Registry.Load(ctx, input.Path(dir))
//	if err != nil {
//		return err
//	}
//
// The [go.jacobcolvin.com/niceyaml/input] package builds the Input. It
// reads a file or a directory on disk or in an [io/fs.FS], standard input,
// an [io.Reader], or Sources that the app built. It also joins several
// inputs in order. Its options select the files of a directory and decide
// which symbolic links a walk follows. A program that reads the files
// without kinds, such as a linter, reads the same Input with
// [input.Input.Files].
//
// The first load or plan that reads an [input.Stdin] or [input.Reader]
// input reads its text, and every later one reuses that text. One Input
// thus serves [Registry.PlanMigration] and the Load after it.
//
// A load reads the files in the order of the input, and the documents of
// each file in order. Every report and every iteration of a set follows
// that load order. A file that the input could not read, such as a link
// that a walk does not follow, fails the load with the error of its
// [input.File]. A load fails each file that is not UTF-8 with an error
// that matches [ErrEncoding]. The text of an [input.Stdin],
// [input.Reader], or [input.Sources] input counts as a file.
//
// A directory input that does not select a file adds a detail to the
// problem of a [Required] kind that the load misses. The detail names the
// directory and its patterns.
//
// A load applies the limits of each [niceyaml.Source], as
// [niceyaml.WithByteLimit], [niceyaml.WithDocumentByteLimit],
// [niceyaml.WithDepthLimit], and [niceyaml.WithAliasLimit] describe. The
// migration of a document fails with an error that matches
// [niceyaml.ErrLimit] when its edits take the file past the byte limit. It
// fails the same way when they take the document past the document byte
// limit or the depth limit. [niceyaml.IsInvalid] does not report that
// error, because the text that the user wrote keeps the limits.
//
// [WithTypeRules] sets how the Go types of the kinds read YAML, such as a
// type of another package that a document writes as text. Every decode
// that the load runs on a document applies the rules. The decode of a
// manifest, the decode inside a validator, and the decode inside an edit
// thus read the types alike.
//
// [WithMarshalers] sets how the Go types of the kinds write YAML. Each
// edit writes its values through them. An edit can thus decode a value
// through the rules and set it back as text that the rules read.
//
// # Routing
//
// A load reads the type fields of each document and picks the kind and the
// version whose names match the text that the document writes. A type
// field must be a string, or a plain scalar that a decode reads back as
// the document writes it, such as the number 2. A decode reads the plain
// number 1.10 as "1.1", so a document writes that version in quotes. Any
// other type field fails with an error that matches [ErrMissingTypeField],
// except a null, which leaves the field out.
//
// A migration writes each type field that the document lacks.
// [WithVersionField] and [WithKindField] move the type fields, and
// [WithVersionOnly] gives a registry of one kind a version field alone.
// [WithIgnore] skips the documents of other tools.
//
// A type field must sit in the document itself. A field that comes from an
// alias, from a `<<` merge key, or from another spelling of its key fails
// with an error that matches [ErrFieldAlias].
//
// The error about an unknown kind suggests the closest name. The error
// about an unknown version lists the versions that the app reads.
//
// A load picks the kind and the version of a document separately. The kind
// field names the kind. For a document without a kind field, the load asks
// each [Claim] in turn, and the first kind whose claim accepts the
// document takes it.
//
// The version field names the version. A document without a version field
// declares the layout that [Unversioned] gives its kind, and that layout
// takes the name of the kind. A load fails such a document in these cases:
//
//   - The kind lists Unversioned, and the document writes a name from
//     [KindName]. The error matches [ErrKindMismatch].
//   - [WithRemoved] names that layout of the kind, whether or not the
//     registry holds the kind. The error matches [ErrRemovedVersion].
//   - The kind does not list Unversioned, and WithRemoved does not name
//     the layout. The error matches [ErrMissingTypeField].
//
// A load routes a document without type fields that no claim accepts to
// the kind that lists Unversioned without a Claim. An app that already
// reads plain YAML can thus adopt manifests. When several kinds list
// Unversioned without a Claim, the load cannot pick one of them. The
// document then fails with an error that matches ErrMissingTypeField and
// lists those kinds.
//
// A format that names its kinds and does not version them lists
// Unversioned alone on each kind:
//
//	manifest.WithKindField(paths.Doc().Child("type")),
//	manifest.WithKinds(
//		manifest.NewKind[Source]("source", manifest.Unversioned()),
//		manifest.NewKind[Sink]("sink", manifest.Unversioned()),
//	),
//
// The format gains versions when a kind lists a [Version] after
// Unversioned, and the files that leave the version out still load.
//
// The format retires a kind when the registry drops the kind and
// WithRemoved names it with an empty version. A document that names the
// kind then fails at its kind field, with the details of that WithRemoved:
//
//	pipeline/pipe.yaml:2:7: $.type: removed kind "legacy"
//	`-- pipectl 2 removed legacy, write a source
//
// A document might name a kind that lists a Version and leave its version
// field out. Such a document might have lost the field by mistake, so its
// first error carries a detail that says how the load read it:
//
//	the document has no apiVersion, so cafe reads it as an unversioned Cafe
//
// # Checks
//
// A load runs these checks on each document, and the first that fails ends
// the checks of that document:
//
//  1. The document must parse. A document that go-yaml's parser refuses
//     fails with the error of the parse.
//  2. The document must write its type fields in place. They must name a
//     kind and a version that the registry holds and that [WithRemoved]
//     does not name.
//  3. The document must pass the schema of the version that it declares.
//  4. For each later version in turn, up to the current version, the edits
//     of the version run. The result must pass the schema of the version.
//  5. The result decodes into the Go type of its kind, and every value
//     that implements [niceyaml.SelfValidator] or
//     [niceyaml.SelfValidatorContext] validates itself.
//  6. The document must hold a name, when its kind has [NameField].
//
// The check of each schema sees only the type fields that the schema
// declares, with the names of its version. A closed schema that leaves the
// type fields out thus passes. [SchemaTypeFields] says which declarations
// count. [Registry.Verify] reports each schema that fails documents
// because of a type field.
//
// The decode admits the type fields, and by default rejects every other
// key that the Go type does not declare. A [niceyaml.WithUnknownFields]
// among the options of [WithDecodeOptions] or [DecodeOptions] replaces
// that mode, so [niceyaml.UnknownFieldsWarn] makes each such key a warning
// of the load.
//
// A Go type that reads the type fields, such as one that embeds the
// TypeMeta of Kubernetes or a map[string]any, gets the names of the
// current version. Each validator of [WithDecodeOptions] and
// [DecodeOptions] sees them too.
//
// A value that decodes itself sees each type field below it as well,
// whether it decodes through a method such as UnmarshalYAML or through a
// [niceyaml.CustomUnmarshaler] of [WithTypeRules]. A kind whose own decode
// rejects the type fields thus fails to load, such as one with an
// UnmarshalJSON method that rejects unknown fields. The callback of an
// UnmarshalYAML method and the decode function that a CustomUnmarshaler
// gets admit the type fields, even when the value that they fill does not
// declare them. Every error and every warning binds in the file of the
// user.
//
// Each validator of [WithDecodeOptions] and [DecodeOptions], and each
// function of [niceyaml.WithNodeCheck] among those options, gets a
// [niceyaml.Node] in the layout of the current version. The
// [niceyaml.Node.FilePath] and [niceyaml.Node.FS] of such a Node name the
// file of the user. Its lines and positions can differ from those of the
// file, because the Node can belong to a copy of the document.
// [Object.Current] says which documents a load copies.
//
// A merged Source that [input.Sources] reads has the file path and the
// file system of the layer that [niceyaml.MergeAs] names, or else of the
// lowest layer. A function that resolves a file beside its value thus
// calls [niceyaml.Node.Origin] for the Node in the layer that set the
// value. It reads the directory from that Node. In a copy, Origin returns
// the Node of the copy itself. A value that a higher layer set then
// resolves against the directory of the MergeAs layer or the lowest layer.
//
// After each document has run its checks, the load compares the names of
// the manifests of each kind with [NameField]. It counts the manifests of
// each kind that [Required] or [Singleton] marks. When the load has not
// found an error in a file, a document, or these checks, it calls the
// functions of [WithCheck] with the set. A warning does not stop them,
// even in strict mode. A function can thus rely on the counts of each
// Required and Singleton kind. A reference that it cannot resolve never
// points at a manifest that failed its own checks. [WithSetChecks] turns
// off the checks of names and counts and the functions of [WithCheck], for
// a load of part of a set.
//
// # Typed Access
//
// A [Set] returns its manifests as [Object] values of the Go type of their
// kind. [Set.One] returns the manifest of a [Singleton] kind, [Set.All]
// yields the manifests of a kind in load order, and [Set.Get] returns one
// by its name, for a kind with [NameField]:
//
//	cafe, _ := set.One[config.Cafe]()
//	fmt.Printf("%s seats %d\n", cafe.Name, cafe.Value.Spec.Seats)
//
//	for item := range set.All[config.MenuItem]() {
//		fmt.Printf("%s: %d kr\n", item.Name, item.Value.Spec.Price)
//	}
//
// Each of these methods panics on a call that cannot succeed on any set,
// such as a type that is not the Go type of a kind. The first test that
// runs the line thus fails.
//
// Several kinds can share a Go type, such as kinds that a tool reads from
// a catalog at run time and decodes into map[string]any. [Set.All] then
// yields the manifests of each of those kinds, and [Object.Kind] tells
// them apart. [Set.One] and [Set.Get] address one kind, so they panic on a
// type that several kinds share. [Set.Objects] yields every manifest of
// every kind, for a tool that does not know the Go types.
//
// An Object holds its document in two layouts. [Object.Current] holds the
// document in the layout of the current version, which [Object.Value]
// decoded from. A function of [WithCheck] reads it to decode another Go
// type, to run a [niceyaml.Validator], or to resolve a path. A path of the
// current version resolves there, whatever version the file declares:
//
//	for item := range set.All[config.MenuItem]() {
//		errs = append(errs, item.Current.Validate(ctx, affordable))
//	}
//
// [Object.Original] holds the document as the file writes it, in the
// layout of [Object.Version]. It gives the name of the file and the place
// of the document there. A path of the current version might not resolve
// in it, because an edit might have renamed or moved the value.
//
// # Problems
//
// A load checks every file and every document before it returns. A load
// that fails returns a [*LoadError], which holds every error and every
// warning in load order under one heading:
//
//	config: 2 errors, 1 warning
//	|-- config/hours.yaml:1:13: warning: $.apiVersion: deprecated version "cafe.jacobcolvin.com/v1alpha1"
//	|   `-- cafe 4.0 removes cafe.jacobcolvin.com/v1alpha1
//	|-- config/menu.yaml:7:9: $.spec.price: 0 is less than 1
//	`-- config/specials.yaml:2:7: $.kind: unknown kind "Menuitem"
//	    `-- did you mean "MenuItem"?
//
// A load that passes returns its warnings from [Set.Warnings], which the
// app prints with the renderers that it uses for errors. The Warnings
// section describes how a load also hands them to a [niceyaml.Warnings]
// collector. Each problem that a check of this package finds matches its
// sentinel with [errors.Is], such as [ErrUnknownKind] or [ErrDeprecated].
// Every other problem keeps the errors of its cause. A value that breaks a
// schema, for example, matches [schema.ErrViolation]. [niceyaml.IsInvalid]
// reports each problem that the files of the user cause.
//
// Each problem of the [*LoadError] that a load returns wraps a [*Problem],
// which names the file, the kind, the version, and the path. A tool that
// reports by kind, such as a CI annotator, finds it with [errors.As] in
// each row that [niceyaml.Problems] yields:
//
//	for row := range niceyaml.Problems(err) {
//		if p, ok := errors.AsType[*manifest.Problem](row.Err); ok {
//			path := ""
//			if p.HasPath {
//				path = p.Path.String()
//			}
//
//			annotate(p.File, p.Kind, p.Version, path, row.Message())
//		}
//	}
//
// The kind is the registered name of the kind that the document routed to,
// even when the document writes an old name from [KindName] or does not
// write a kind field. It is empty for a document that did not route, such
// as one with an unknown kind or a syntax error. It is empty for a problem
// of a whole file or of the whole set too.
//
// [Problem.HasPath] reports whether the problem names a path, so the loop
// passes an empty path for a row without one. A syntax error, a problem of
// the whole set, and a warning that binds to a document without a location
// do not name a path. Their Path is the zero Path, which prints as `@`, so
// a reporter must read HasPath before it shows Path.
//
// [Registry.Check] runs the checks of a load and returns the manifests
// that pass beside the problems, for an editor or a terminal UI that shows
// both. A nil error from Check means that the documents pass the checks of
// a load. A plan skips the checks across the set, so a nil error from
// [Registry.PlanMigration] does not cover duplicate names, [Required],
// [Singleton], or [WithCheck].
//
// Check and PlanMigration each return a report beside the error. A non-nil
// report beside a non-nil error holds what passed. A nil report means that
// the call did not run to the end, such as for an input path that does not
// exist. A program that wants what passed thus tests the report for nil,
// not the error:
//
//	checked, err := config.Registry.Check(ctx, input.Path(dir))
//	if checked == nil {
//		return err
//	}
//
//	for item := range checked.Set().All[config.MenuItem]() {
//		menu.Add(item.Value)
//	}
//
//	problems := err
//	if problems == nil {
//		problems = checked.Warnings()
//	}
//
//	diagnostics.Show(problems)
//
// # Warnings
//
// [Deprecated] marks a version deprecated, and a load warns about each
// document that declares it. [DeprecatedKind] marks a whole kind
// deprecated, and a load warns about each document of the kind.
// [WithWarningFilter] decides which warnings a load keeps, so a team can
// accept one deprecation for a while. Its function gets the [*Problem] of
// each warning. [WithWarningsAsErrors] turns each warning that the load
// keeps into an error, so a strict load in CI fails on a deprecated file:
//
//	set, err := config.Registry.Load(ctx, input.Path(dir),
//		manifest.WithWarningsAsErrors(strict))
//
// When [Written] marks a version older than the current one, an edit of a
// later version can remove a value. The warning about that value remains a
// warning in strict mode, because a rewrite does not delete the value
// before [Written] moves. Every other value that an edit removes fails a
// strict load, because a rewrite deletes it. The Versions section names
// the calls of an edit that remove a value.
//
// The schema of the current version marks a field or a value deprecated
// with the deprecated keyword, as the Deprecations section of
// [go.jacobcolvin.com/niceyaml/schema] describes. A load warns about each
// value that such a schema applies to. The gen tool of
// [go.jacobcolvin.com/x/jsonschema] sets the keyword on each field whose
// doc comment holds a Deprecated: paragraph:
//
//	// LegacyPricing rounds each price to whole kronor.
//	//
//	// Deprecated: legacyPricing has no effect. Remove it.
//	LegacyPricing bool `json:"legacyPricing,omitzero"`
//
// The omitzero option keeps the field out of required, so the user can
// follow the warning. Only the schema of the current version warns. The
// schema of an older version still checks a document, but a later release
// might drop one of its marks and keep the field.
//
// The warning about such a value wraps a [*schema.Deprecation] beside its
// [*Problem]. The Deprecation holds the schema path of each schema that
// marks the value, so a filter accepts one rule of a schema by that path.
// The warning about a deprecated version or kind does not wrap one.
//
// [Registry.Load] and [Registry.Check] hand each warning that they keep to
// the [niceyaml.Warnings] collector on their context. Each warning reaches
// the collector as the result reports it. The functions of
// [WithWarningFilter] have kept it, a [*Problem] wraps it, and it binds in
// the file of the user. A warning that [WithWarningsAsErrors] converts to
// an error does not reach the collector. One collector thus gathers the
// warnings of every load and every decode of a program:
//
//	warnings := niceyaml.NewWarnings()
//	ctx = warnings.Context(ctx)
//
//	set, err := config.Registry.Load(ctx, input.Path(dir))
//	if err != nil {
//		return warnings.Report(err)
//	}
//
//	for w := range warnings.All() {
//		emit(w)
//	}
//
// The result holds the same warnings, so a program that prints both the
// result and the collector shows each warning twice.
// [niceyaml.Warnings.Report] shows a warning once when both the error and
// the collector hold it.
//
// Each check of a load collects its warnings apart from the collectors of
// the context. A load inside a call of niceyaml, such as in a
// [niceyaml.Validator], thus hands each warning that it keeps to the
// collectors of that call once, after the filters.
//
// [Registry.PlanMigration] and [Plan.Apply] do not hand their warnings to
// a collector. Their warnings describe the files before and after Apply
// writes them, so [Plan.Warnings] and [Result.Warnings] return them.
package manifest
