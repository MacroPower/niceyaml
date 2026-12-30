package schema

import (
	"bytes"
	"context"
	"encoding"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"
	"go.jacobcolvin.com/x/jsonschema"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/encoder"
	"go.jacobcolvin.com/niceyaml/internal/aliaslimit"
	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/internal/datapath"
	"go.jacobcolvin.com/niceyaml/internal/hook"
	"go.jacobcolvin.com/niceyaml/internal/httpfetch"
	"go.jacobcolvin.com/niceyaml/internal/mapkey"
	"go.jacobcolvin.com/niceyaml/internal/taggedscalar"
	"go.jacobcolvin.com/niceyaml/paths"
)

var (
	// ErrValidate indicates that a validation against a schema could not
	// run, because of a failure such as a reference resolution problem or a
	// Go value that the encoder does not write. A [Schema] returns each
	// schema constraint violation as a [*niceyaml.Error] with path
	// information. Such an error matches [ErrViolation] and does not wrap
	// this sentinel. [niceyaml.IsInvalid] reports a violation. The document
	// is not at fault for an error that wraps ErrValidate, so the error
	// comes inside [niceyaml.Unchecked]. IsInvalid therefore never reports
	// it, even when a check returns it as it is or a scoped
	// [niceyaml.Node.Bind] places it at the value that the check read.
	ErrValidate = errors.New("validate schema")

	// ErrViolation indicates a value that breaks a constraint of a schema.
	// Each violation that [Schema.Check] and [Schema.ValidateValue] report
	// matches it through the [*Violation] that it wraps. So [errors.Is]
	// finds it in the error of a check, of a decode with
	// [niceyaml.WithValidator], and of a manifest load. [errors.As] finds
	// the Violation itself, which names the keyword. A deprecation matches
	// [ErrDeprecated] instead. An error that wraps [ErrValidate], whose
	// validation could not run, does not match ErrViolation.
	ErrViolation = errors.New("schema violation")

	// ErrExcessiveAliasing indicates a value that shares pointers, maps,
	// slices, or byte slices so heavily that a validation reads far more
	// data than the value holds. Aliases in a YAML document make a decode
	// share them that way. ErrExcessiveAliasing also indicates a document
	// whose aliases make the decoder itself read that much. The text that
	// the encoder writes for a typed value is such a document when its
	// aliases expand that far. [Schema.Check] and [Schema.ValidateValue]
	// return it. A [matcher.Content] or [matcher.Text] guard refuses such
	// a document with it too, and [Registry.Lookup] then returns it
	// wrapped together with [ErrResolve]. The document or the value is at
	// fault in every case, so [niceyaml.IsInvalid] reports each of these
	// errors, and they do not wrap [ErrValidate].
	//
	// [niceyaml.WithAliasLimit] on the source of a document turns the
	// limit off for Check and for the guard. ValidateValue does not take a
	// source, so it applies the limit to every value. ErrExcessiveAliasing
	// is the same error value as [niceyaml.ErrExcessiveAliasing].
	ErrExcessiveAliasing = aliaslimit.ErrExcessiveAliasing

	// ErrCompile indicates a schema document that does not compile.
	// [Compile] returns it, and a [Registry] returns it as the Phase of a
	// [*LoadError]. Without a ref resolver, a schema with a $ref to
	// another document fails to compile, as [WithRequireRefs] describes.
	ErrCompile = errors.New("compile schema")

	// ErrDeprecated indicates the warning about a value that a schema with
	// "deprecated": true applies to. [Schema.Check] and
	// [Schema.ValidateValue] report each such value as a warning that
	// matches it through the [*Deprecation] that it wraps. [errors.As]
	// finds the Deprecation itself, which names each schema.
	ErrDeprecated = errors.New("deprecated")
)

// AcceptAll returns a [*Schema] that passes every document and value
// without reading it. For the directive "$schema=none", [Directive] names
// such a Schema too. A resolver names the Schema from AcceptAll for the
// documents that a registry must not check:
//
//	reg := schema.NewRegistry(
//	    schema.WithAccess(schema.Unrestricted()),
//	    schema.WithResolvers(
//	        schema.When(matcher.Exists(paths.Doc().Child("x-skip")), schema.AcceptAll()),
//	        schema.Directive(),
//	    ),
//	)
//
// [Schema.Check] on the Schema returns only the error of the document,
// without a decode, so a document with an undefined alias passes.
// [Schema.ValidateValue] returns nil for every value. A schema that a
// program compiled from "true" also passes every document, but its check
// decodes the document first. [Schema.JSONSchema] on the Schema returns
// nil.
//
// Each call returns a new Schema, so a program tests for one with
// [Schema.AcceptsAll] rather than by comparing pointers.
func AcceptAll() *Schema {
	return &Schema{acceptAll: true}
}

// CompileOption configures [Compile] and [MustCompile], and
// [WithCompileOptions] gives the same options to a [Registry].
//
// Available options:
//   - [WithJSONSchemaOptions]
//   - [WithRequireRefs]
type CompileOption func(*compileConfig)

// compileConfig holds the settings that a [CompileOption] configures.
type compileConfig struct {
	jsonOpts []jsonschema.ValidateOption
	// Whether a compile fails when it leaves a $ref to another document
	// unresolved.
	requireRefs bool
}

// newCompileConfig applies opts over the defaults.
func newCompileConfig(opts []CompileOption) compileConfig {
	cfg := compileConfig{requireRefs: true}

	for _, opt := range opts {
		opt(&cfg)
	}

	return cfg
}

// WithJSONSchemaOptions is a [CompileOption] that passes
// [jsonschema.ValidateOption] values to the underlying
// [jsonschema.Compile]. Use it for settings of the JSON Schema library
// that this package does not offer as options, such as format assertions
// or a custom format validator:
//
//	v, err := schema.Compile(ctx, data, schema.WithJSONSchemaOptions(jsonschema.WithFormats(true)))
//
// A [Registry] resolves the $refs of a schema from [File], [FileFS], or
// [URL] with a resolver of its own. A [jsonschema.WithRefResolver] among
// opts does not replace that resolver. Such a ref resolver serves the $refs
// of [Compile] and of a registry schema from [Embedded] or [Loadable], as
// [WithCompileOptions] describes. A compile does not check which documents
// such a resolver serves, as [WithRequireRefs] describes.
//
// The option keeps its own copy of opts. A later write to the caller's
// slice does not change the option, even for a [Registry] that compiles
// later.
func WithJSONSchemaOptions(opts ...jsonschema.ValidateOption) CompileOption {
	opts = slices.Clone(opts)

	return func(cfg *compileConfig) {
		cfg.jsonOpts = append(cfg.jsonOpts, opts...)
	}
}

// WithRequireRefs is a [CompileOption] that sets whether a schema compiles
// only when each $ref to another document resolves. The default is true. A
// compile resolves every $ref in the schema, whether or not a document can
// reach it. A schema with a $ref that does not resolve therefore fails
// once, when it compiles. [Compile] does not have a ref resolver of its
// own. It returns an error that wraps [ErrCompile] for such a $ref unless
// [WithJSONSchemaOptions] gives it a resolver. A [Registry] returns an
// error that wraps [ErrLoad] for a document that it cannot load, as
// [Registry.Schema] describes.
//
// With false, such a schema compiles. Each document whose validation
// reaches the $ref then fails with an error that wraps [ErrValidate], and a
// document that never reaches it passes. A registry of schemas that the
// program does not maintain takes false, because a public schema might name
// a missing document under a rare branch:
//
//	reg := schema.NewRegistry(
//	    schema.WithAccess(schema.Unrestricted()),
//	    schema.WithResolvers(schema.Directive(), schemastore.New()),
//	    schema.WithCompileOptions(schema.WithRequireRefs(false)),
//	)
//
// A ref resolver from [WithJSONSchemaOptions] answers the JSON Schema
// library itself, so the compile cannot tell which documents that resolver
// serves. A schema with a $ref to a document that the resolver does not
// serve compiles under either setting. Each document whose validation
// reaches that $ref fails with an error that wraps [ErrValidate]. Such a
// resolver serves [Compile] and the schemas of a registry that do not have
// a location, such as one from [Embedded]. A registry resolves the $refs of
// a schema from [File], [FileFS], or [URL] itself, so the option holds for
// such a schema whatever resolver the options give.
func WithRequireRefs(require bool) CompileOption {
	return func(cfg *compileConfig) {
		cfg.requireRefs = require
	}
}

// Compile creates a new [*Schema] from a JSON schema document. Compile
// passes ctx to the reference resolver for each $ref that it resolves. Each
// error that Compile returns wraps [ErrCompile].
//
// Compile suits a program that holds one schema, such as one embedded in
// the binary:
//
//	//go:embed config.schema.json
//	var schemaJSON []byte
//
//	v, err := schema.Compile(ctx, schemaJSON)
//
// The document holds JSON or YAML. Compile reads data whose first byte
// after white space is '{' as JSON, and any other data as YAML:
//
//	//go:embed config.schema.yaml
//	var schemaYAML []byte
//
//	v, err := schema.Compile(ctx, schemaYAML)
//
// Only that byte picks the reader. JSON that does not parse fails as JSON,
// and Compile does not read it again as YAML. A YAML schema is one
// document, and Compile refuses a duplicate key, a second document, and
// aliases past the limit that [niceyaml.WithAliasLimit] describes. Its
// error for YAML that does not parse names the position in data:
//
//	compile schema: YAML decode: 3:9: ...
//
// The data is at fault for that error, and a document that the schema
// validates is not. So every error of Compile comes inside
// [niceyaml.Unchecked], and [niceyaml.IsInvalid] does not report it, even
// from a check that returns it as it is. A YAML schema holds the values
// that a decode into any yields. The package documentation says how that
// decode reads numbers such as 1e3 and 010.
//
// The go-yaml decoder takes several hundred times the size of the text in
// memory, so Compile refuses YAML of more than [DefaultLoadLimit] bytes.
// Its error matches [niceyaml.ErrLimit], and IsInvalid does not report it
// either. Compile reads JSON of any size. A [Registry] refuses YAML from
// [Embedded] of more than the limit that [WithLoadLimit] sets, and it reads
// JSON from Embedded of any size.
//
// For a schema that is part of the program, use [MustCompile] at package
// scope. A registry compiles the schemas that its resolvers name as bytes
// the same way, with the options that [WithCompileOptions] gives it. It
// takes a compiled Schema as it is.
//
// Compile does not read files or fetch URLs. A $ref to another document,
// such as "server.json" or an https URL, resolves only through a ref
// resolver from [WithJSONSchemaOptions]. Without one, the schema does not
// compile, and the error names the document:
//
//	compile schema: no ref resolver for $ref to "server.json": schema URI not resolved
//
// The schema fails wherever the $ref stands, even under a branch that
// documents never take. [WithRequireRefs] lets such a schema compile, and
// then each document that reaches the $ref fails. A $ref to a document that
// the schema holds under an $id resolves there and does not need a
// resolver. A $ref to a location that the document does not have, such as
// "#/$defs/missing", fails the compile under either setting.
//
// A schema whose $refs name files or URLs beside it loads through a
// [Registry] instead. [Registry.Schema] loads the schema that a [File] or
// [URL] names and resolves each $ref against that location:
//
//	v, err := schema.NewRegistry().Schema(ctx, schema.File("schemas/root.json"))
func Compile(ctx context.Context, data []byte, opts ...CompileOption) (*Schema, error) {
	compiled, err := compileDocument(ctx, data, DefaultLoadLimit, opts)
	if err != nil {
		return nil, niceyaml.Unchecked(fmt.Errorf("%w: %w", ErrCompile, err))
	}

	return compiled, nil
}

// compileDocument is [Compile] without the [ErrCompile] wrap. It refuses
// YAML text of more than limit bytes.
func compileDocument(ctx context.Context, data []byte, limit int, opts []CompileOption) (*Schema, error) {
	doc, err := parseDocument(ctx, data, limit)
	if err != nil {
		return nil, err
	}

	cfg := newCompileConfig(opts)
	jsonOpts := cfg.jsonOpts
	rec := &refRecorder{}

	// The recording resolver comes first, so a ref resolver among the
	// options replaces it. It then answers only for a compile that does not
	// have any other resolver, where no $ref to another document can
	// resolve.
	if cfg.requireRefs {
		jsonOpts = slices.Concat(
			[]jsonschema.ValidateOption{
				jsonschema.WithRefResolver(rec.resolver(jsonschema.RefResolverFunc(noRefResolver))),
			},
			jsonOpts,
		)
	}

	compiled, err := jsonschema.Compile(ctx, doc, jsonOpts...)
	if err != nil {
		//nolint:wrapcheck // Callers wrap the error with ErrCompile.
		return nil, err
	}

	err = rec.stop()
	if err != nil {
		return nil, err
	}

	return FromJSONSchema(compiled), nil
}

// parseDocument reads data as one schema document without compiling it. It
// reads data that [isJSONObject] reports as JSON, and any other data as
// YAML through [decodeYAML] within limit. One byte picks the reader, so
// parseDocument never passes data that one reader refused to the other.
// Some malformed JSON is also valid YAML, which reads a member without a
// value as null. The schema library reads a null keyword as absent. The
// JSON reader refuses such data instead of compiling it as YAML.
func parseDocument(ctx context.Context, data []byte, limit int) (*jsonschema.Schema, error) {
	if isJSONObject(data) {
		//nolint:wrapcheck // Callers wrap the error with ErrCompile.
		return jsonschema.ParseSchema(data)
	}

	doc, err := decodeYAML(ctx, data, limit)
	if err != nil {
		return nil, err
	}

	// Normalize spells each integer as the schema library reads a JSON
	// number, so an integer past 2^53 remains exact.
	//nolint:wrapcheck // Callers wrap the error with ErrCompile.
	return jsonschema.ParseSchemaValue(jsonschema.Normalize(doc))
}

// isJSONObject reports whether the first byte of data after JSON white
// space is '{'. A schema document in JSON is an object or a boolean. YAML
// reads a boolean as JSON does, so only an object requires the JSON reader.
func isJSONObject(data []byte) bool {
	return bytes.HasPrefix(bytes.TrimLeft(data, " \t\r\n"), []byte("{"))
}

// decodeYAML decodes data, the text of a schema document in YAML, into the
// value that a decode into any yields. The text must be one document of at
// most limit bytes, or of any size when limit is [niceyaml.NoLimit]. The
// decode refuses a duplicate key and aliases past the limit that
// [niceyaml.WithAliasLimit] describes.
//
// The error of a text past limit wraps the error of [httpfetch.TooLarge],
// which matches [niceyaml.ErrLimit] and does not declare a fault. The
// schema is at fault for any other decode error, not the document that the
// schema validates. The error that decodeYAML returns for it holds the
// text of the decode error but does not wrap it. [niceyaml.IsInvalid]
// therefore does not report that error.
//
// The decode takes the context without its cancellation. Each decode error
// becomes text here, and the error of a context that has ended must not
// become text. A JSON read does not check the context either. So a context
// that ends stops the compile at the same step for JSON and for YAML.
func decodeYAML(ctx context.Context, data []byte, limit int) (any, error) {
	// The go-yaml decoder takes several hundred times the size of the text
	// in memory, so the decode refuses text past limit.
	if len(data) > limit {
		return nil, fmt.Errorf("YAML decode: %w", httpfetch.TooLarge("text", limit))
	}

	// The text is one document, so the document byte limit takes the limit
	// too.
	source := niceyaml.NewSourceFromBytes(data, niceyaml.WithByteLimit(limit), niceyaml.WithDocumentByteLimit(limit))

	doc, err := source.Decode[any](context.WithoutCancel(ctx))
	if err != nil {
		return nil, errors.New("YAML decode: " + err.Error())
	}

	return doc, nil
}

// noRefResolver is the ref resolver of a compile whose options do not hold
// one. Like the schema library without a resolver, it does not serve any
// document, but its error says why the $ref does not resolve.
func noRefResolver(_ context.Context, uri string) (*jsonschema.Schema, error) {
	return nil, fmt.Errorf("no ref resolver for $ref to %q: %w", httpfetch.Redacted(uri), jsonschema.ErrNotResolved)
}

// refRecorder records the errors that a ref resolver returns while a schema
// compiles. The schema library compiles a schema whose $ref names a
// document that the resolver does not serve. It reports the $ref only to a
// validation that reaches it. The recorder lets the compile fail for such a
// document instead. The compiled schema keeps the resolver for its
// validations, which run concurrently. [refRecorder.stop] therefore ends
// the recording when the compile returns.
type refRecorder struct {
	errs    []error
	mu      sync.Mutex
	stopped bool
}

// resolver returns a resolver that answers as next does and records each
// error that next returns until [refRecorder.stop] runs.
func (rec *refRecorder) resolver(next jsonschema.RefResolver) jsonschema.RefResolver {
	return jsonschema.RefResolverFunc(func(ctx context.Context, uri string) (*jsonschema.Schema, error) {
		s, err := next.ResolveRef(ctx, uri)
		if err != nil {
			rec.record(err)
		}

		//nolint:wrapcheck // The recorder answers as the resolver does.
		return s, err
	})
}

// record keeps err unless the recording has stopped.
func (rec *refRecorder) record(err error) {
	rec.mu.Lock()
	defer rec.mu.Unlock()

	if !rec.stopped {
		rec.errs = append(rec.errs, err)
	}
}

// stop ends the recording and returns the errors that rec recorded as one
// error, or nil when the resolver did not return an error.
func (rec *refRecorder) stop() error {
	rec.mu.Lock()
	defer rec.mu.Unlock()

	rec.stopped = true

	errs := rec.errs
	rec.errs = nil

	if len(errs) == 1 {
		return errs[0]
	}

	return errors.Join(errs...)
}

// MustCompile is [Compile] with a background context, and it panics when
// the schema does not compile. Use it for a package-scope schema that the
// program compiles from an embedded document:
//
//	var Config = schema.MustCompile(schemaJSON)
//
// A schema with a $ref to another document compiles only through a ref
// resolver, as [Compile] describes. Without one, MustCompile panics for
// such a schema when the package initializes.
func MustCompile(data []byte, opts ...CompileOption) *Schema {
	v, err := Compile(context.Background(), data, opts...)
	if err != nil {
		panic(err)
	}

	return v
}

// FromJSONSchema creates a new [*Schema] from a compiled
// [*jsonschema.Validator], such as one that the program built from a Go
// type with [jsonschema.Compile]. For JSON or YAML text, use [Compile] or
// [MustCompile] instead.
//
// FromJSONSchema panics if v is nil.
func FromJSONSchema(v *jsonschema.Validator) *Schema {
	if v == nil {
		panic("schema.FromJSONSchema: validator is nil")
	}

	return &Schema{compiled: v}
}

// Schema is a compiled JSON schema. It is a [niceyaml.Validator] that
// checks a document against the schema. It reports constraint violations
// as [*niceyaml.Error] values that carry the YAML path to each failing
// location. The errors bind to the source, so
// [go.jacobcolvin.com/niceyaml/printer.Printer] can display them. Each one
// wraps a [*Violation] that names the keyword that the value fails, so it
// matches [ErrViolation]. For each value that a deprecated schema applies
// to, a Schema reports a warning to the [niceyaml.Warnings] collector of
// the context. The warning wraps a [*Deprecation] that names each such
// schema, so it matches [ErrDeprecated].
//
// [Schema.Check] checks a node. The root [niceyaml.Node] of a document
// stands for the whole document, and a Node from [niceyaml.Node.At] stands
// for one value inside it. [Schema.ValidateValue] checks a Go value, such
// as the body of a request or a configuration that the program changed
// after its decode. It checks a typed value as the document that the
// encoder writes for it, so each path names a key of that document.
// [niceyaml.Node.Bind] then places the result. The text of its error names
// the path of each violation. A caller that knows where the value stands
// inside a document places that error there with [niceyaml.Rebase] and
// Node.Bind. It places the warnings the same way, as the Placement section
// of ValidateValue describes.
//
// A Schema is the validator for a program that holds one schema and
// compiles it itself. It is also a [Resolver] that names itself for every
// document. A [Registry] therefore takes a Schema as it is, on its own or
// behind a [When] guard. The registry then validates with it without
// loading or compiling anything:
//
//	var Config = schema.MustCompile(schemaJSON)
//
//	reg := schema.NewRegistry(schema.WithResolvers(
//	    schema.When(matcher.Content(kindPath, "Config"), Config),
//	    schema.When(matcher.Content(kindPath, "Pod"), schema.FromJSONSchema(podValidator)),
//	))
//
// [Schema.JSONSchema] returns the compiled validator, for a program that
// reads the schema itself, such as an editor that completes keys from its
// properties. [Schema.WithoutDeprecations] returns a Schema that checks
// with the same validator and does not report deprecations.
// [Schema.WithoutFields] returns a Schema that checks with the same
// validator and does not see the fields that it names.
//
// A Schema is safe for concurrent use. Create instances with [Compile],
// [MustCompile], or [FromJSONSchema]. A Schema from [AcceptAll] passes
// every document.
type Schema struct {
	compiled *jsonschema.Validator
	// The documents that the compile of a registry reached, and those that
	// each validation since then reached. It is nil for a schema that no
	// registry compiled.
	reach *reach
	// The fields that a check removes from the value before the validator
	// reads it, as [Schema.WithoutFields] sets. Each holds the selectors
	// of its path.
	hidden [][]paths.Selector
	// Whether the schema passes every document and value without reading
	// it, as the schema that a "$schema=none" directive names does.
	acceptAll bool
	// Whether a check runs without deprecation records, as
	// [Schema.WithoutDeprecations] sets.
	noDeprecations bool
}

// JSONSchema returns the compiled validator that the schema checks with.
// It returns the validator that [FromJSONSchema] took, or the one that
// [Compile] built. A program reads the validator for what the schema
// declares, such as the properties that an editor completes. It returns nil
// for a schema from [AcceptAll], which does not check anything.
func (s *Schema) JSONSchema() *jsonschema.Validator {
	return s.compiled
}

// AcceptsAll reports whether s passes every document and value without
// reading it. It reports true for a schema from [AcceptAll] and for a
// schema that a program derived from one, such as by
// [Schema.WithoutDeprecations]. A "$schema=none" directive of [Directive]
// names such a schema. A program calls it to find a document whose
// validation is off:
//
//	m, err := reg.Lookup(ctx, doc)
//	if err == nil && m.Schema.AcceptsAll() {
//	    fmt.Printf("%s: validation off\n", doc.FilePath())
//	}
//
// It reports false for a schema that a program compiled from "true". Such a
// schema also passes every document but decodes the document first.
func (s *Schema) AcceptsAll() bool {
	return s.acceptAll
}

// WithoutDeprecations returns a [*Schema] that checks with the same
// compiled validator as s and does not report deprecations to the
// [niceyaml.Warnings] collector of the context. The returned schema returns
// the same violations as s, and [Schema.JSONSchema] on it returns the
// validator of s. A program can check a document against the schema of a
// version that it has moved past. With WithoutDeprecations, the deprecated
// keywords of that version do not warn. A server that does not read
// warnings uses WithoutDeprecations to skip the work of the deprecation
// records. WithoutDeprecations does not change s.
func (s *Schema) WithoutDeprecations() *Schema {
	derived := *s
	derived.noDeprecations = true

	return &derived
}

// WithoutFields returns a [*Schema] that checks with the same compiled
// validator as s, and removes the entry at each of fields from the value
// before the validator reads it. [Schema.Check] removes the entries from
// the value that it decodes, and [Schema.ValidateValue] removes them from
// a copy of the data that it takes. A closed schema that does not declare
// such a field thus passes a value that holds it. Some documents carry
// envelope keys, such as apiVersion and kind. A program can check the rest
// of each such document against a schema of the body:
//
//	body := sch.WithoutFields(paths.Doc().Child("apiVersion"), paths.Doc().Child("kind"))
//
//	err := doc.Validate(ctx, body)
//
// Each path reads from the value that the call checks, whether the path
// starts at `$` or `@`. The path holds only the `.name` and `[n]`
// selectors, and it ends in a `.name` selector. Each name matches a key of
// the value as the decoder spells it, such as 16 for a key that the
// document spells 0x10. A path that the value does not hold does not remove
// anything. The removal does not change the node of [Schema.Check], so
// every other violation keeps its location. The value loses the entry with
// every other value of its key, such as one that a `<<` merge key brings
// in. A mapping that held only the removed fields becomes an empty mapping.
// The schema does not report a deprecation of a removed field.
//
// The returned schema also removes the fields that s removes.
// [Schema.JSONSchema] on it returns the validator of s. WithoutFields does
// not change s.
//
// Panics if a path does not end in a `.name` selector, or if it holds a
// selector other than `.name` and `[n]`, such as a wildcard.
func (s *Schema) WithoutFields(fields ...paths.Path) *Schema {
	hidden := slices.Clone(s.hidden)

	for _, p := range fields {
		sels := slices.Collect(p.Selectors())

		last, ok := p.Last()
		if !ok || last.Kind != paths.SelectorChild {
			panic(fmt.Sprintf("schema.Schema.WithoutFields: path %s does not end in a name", p))
		}

		for _, sel := range sels {
			if sel.Kind != paths.SelectorChild && sel.Kind != paths.SelectorIndex {
				panic(fmt.Sprintf("schema.Schema.WithoutFields: path %s holds the %s selector %s", p, sel.Kind, sel))
			}
		}

		hidden = append(hidden, sels)
	}

	derived := *s
	derived.hidden = hidden

	return &derived
}

// withoutFields returns data without the entry at each of fields, which
// [Schema.WithoutFields] checked. It copies each map and slice on the path
// to an entry that it removes, and returns the rest of data without a copy.
// So it never writes into data.
func withoutFields(data any, fields [][]paths.Selector) any {
	for _, sels := range fields {
		data, _ = withoutField(data, sels)
	}

	return data
}

// withoutField returns data without the entry at sels, and reports whether
// data held the entry.
func withoutField(data any, sels []paths.Selector) (any, bool) {
	sel := sels[0]

	switch v := data.(type) {
	case map[string]any:
		if sel.Kind != paths.SelectorChild {
			return data, false
		}

		elem, ok := v[sel.Name]
		if !ok {
			return data, false
		}

		if len(sels) == 1 {
			out := maps.Clone(v)
			delete(out, sel.Name)

			return out, true
		}

		elem, ok = withoutField(elem, sels[1:])
		if !ok {
			return data, false
		}

		out := maps.Clone(v)
		out[sel.Name] = elem

		return out, true

	case []any:
		if sel.Kind != paths.SelectorIndex || sel.Index >= len(v) || len(sels) == 1 {
			return data, false
		}

		elem, ok := withoutField(v[sel.Index], sels[1:])
		if !ok {
			return data, false
		}

		out := slices.Clone(v)
		out[sel.Index] = elem

		return out, true
	}

	return data, false
}

// Dependencies returns a [Ref] for each document that s reads. Its own
// document comes first, then each document that a $ref of s reached during
// its compile or during a validation since. A program that watches its
// schema files, such as an editor, watches each of these documents. It
// passes each one that changes to [Registry.Invalidate]:
//
//	for _, dep := range s.Dependencies() {
//	    w.watch(dep) // service.json, and ../shared/defs.json beside it
//	}
//
// Each Ref spells its document as the registry reads it, so
// Registry.Invalidate drops the schema for it whatever path or URL the
// request named. A Ref from [File] holds the absolute path that the
// registry reads. A Ref from [FileFS] holds the file system and the path
// in it. A Ref from [URL] holds the URL without its userinfo. The schema of
// a Ref from [Loadable] or [Embedded] depends only on that Ref.
//
// The result is a snapshot. When [WithRequireRefs] is false, a validation
// can load a $ref document that the compile could not. A $ref in that
// document can reach further documents. So a program reads Dependencies
// again after each check. The result also holds each document that did not
// load, so a program can watch a file that a $ref names before the file
// exists.
//
// Dependencies returns nil for a schema that no [Registry] compiled, such
// as one from [Compile] or [FromJSONSchema]. A schema that a registry
// returned keeps the registry state that Dependencies reads, and for a
// schema from FileFS its file system, for as long as the program holds the
// schema.
func (s *Schema) Dependencies() []Ref {
	if s.reach == nil {
		return nil
	}

	return s.reach.dependencies()
}

// Ref returns the [Ref] that carries the compiled schema, which
// [Ref.Schema] returns and a [Registry] validates with as it is. A
// resolver that picks among compiled schemas returns one:
//
//	schema.ResolverFunc(func(ctx context.Context, doc *niceyaml.Node) (schema.Ref, error) {
//	    if strings.HasSuffix(doc.FilePath(), ".pod.yaml") {
//	        return Pod.Ref(), nil
//	    }
//
//	    return schema.Ref{}, fmt.Errorf("%w: not a pod file", schema.ErrNoMatch)
//	})
//
// The [Ref.Key] of the Ref is empty, because the registry does not load or
// cache anything for it. [Registry.Schema] returns the schema as it is, and
// [Registry.Load] returns an error that wraps [ErrLoad].
func (s *Schema) Ref() Ref {
	return Ref{schema: s}
}

// Resolve implements [Resolver]. It names the schema for every document
// and never reports [ErrNoMatch].
func (s *Schema) Resolve(_ context.Context, _ *niceyaml.Node) (Ref, error) {
	return s.Ref(), nil
}

// Check implements [niceyaml.Validator]. It reads n as any through
// [niceyaml.Node.Decode] and checks the result against the schema as
// [Schema.ValidateValue] does. [niceyaml.WithValidator] runs the schema
// before a decode, and [niceyaml.Node.Validate] runs it on its own. A
// [niceyaml.Node] from [niceyaml.Node.At] decodes to the node that it
// selects, so the schema checks that node and a violation's `@` path reads
// from it. Check binds each violation at n, as [niceyaml.Node.Bind] binds
// an error, so a direct call returns the error that Node.Validate returns
// for the schema. A validator that runs the schema on a node that it picks,
// such as each element of a list, thus returns the result of Check as its
// own. For a document past the alias limit, Check returns an error that
// matches [ErrExcessiveAliasing]. [Schema.ValidateValue] checks data for a
// caller that places the violations itself.
//
// # Deprecations
//
// Check reports each value that a schema with the deprecated keyword
// applies to as a warning, as the Deprecations section of the package
// documentation describes. It reports its warnings with
// [niceyaml.Node.Warn] whether n passes or fails, and it returns only its
// errors.
//
// # Unparsed Documents
//
// A document that did not parse does not have data to check. Check returns
// the error that [niceyaml.Node.Err] returns for it, whatever the schema
// accepts.
//
// # Empty Documents
//
// An empty document, such as an empty file, decodes to null, so a schema
// that wants a mapping rejects it. [niceyaml.Source.Documents] omits the
// empty document that a trailing "---" leaves beside one with content.
// [niceyaml.SkipEmpty] wraps the schema so that it passes an empty
// document wherever it runs.
//
// # Key Spelling
//
// Check holds the node, so it spells each key in a violation's path as the
// source does. A key that the decoder respells, such as the hexadecimal
// 0x10 for the member name 16, still names its member. Where another key
// with the same spelling wins a path lookup, a path through that spelling
// selects that key. Such a key can be a later key of the mapping, which a
// Source allows only under [niceyaml.WithAllowDuplicateKeys]. It can also
// be a key of the mapping beside the merge key that brings in the member,
// or a key of an earlier merge source. The path then names the member and
// each key under it as the decoder does. Such a path does not select the
// member, so the violation carries the position of the value beside the
// path and binds there.
//
// A violation about a member that the mapping omits, such as one of
// required, carries the path of the missing member, as [Violation]
// describes. The path names the member as the schema does, because the
// source does not spell a key for it. The mapping can hold a key with that
// spelling for a member of another name, as the key 0x10 sets the member
// 16 under a schema that requires 0x10. The path then selects the entry of
// that key, so the violation carries the position of the mapping beside
// the path and binds there.
//
// To tell which key a spelling selects, Check reads the sources of the
// `<<` merge keys of a mapping that does not write that spelling itself.
// For the violations of one call, Check can read as many nodes that way as
// [paths.ErrExcessiveMerging] allows one path selector. Past that limit,
// Check still reports every violation. A path through such a key names the
// member and each key under it as the decoder does. With
// [niceyaml.WithAliasLimit] set to false on the [niceyaml.Source], Check
// reads every merge source that it looks up.
//
// # Timestamps
//
// The node also shows which !!timestamp values the source wrote as a bare
// date. Check gives the schema each of those as an RFC 3339 full-date, so
// !!timestamp 2001-12-14 matches format "date" as the untagged 2001-12-14
// does. Check finds that scalar behind an alias or a merge key as it finds
// the key that it spells in a violation's path. Where Check cannot tell
// which scalar a timestamp came from, the timestamp keeps the date-time
// spelling that [Schema.ValidateValue] gives it. A timestamp behind an
// alias that does not resolve keeps that spelling. So does a timestamp at
// any depth under a mapping with a key whose member name Check cannot tell,
// when that key might set the member that leads to the timestamp. A key
// after that member might set it. When a `<<` merge key brings in the
// member, any such key of the mapping might set it. A merge key whose
// sources do not resolve might set each member that the mapping and the
// earlier merge keys do not set.
//
// # Alias Limit
//
// The decode applies the alias limit to the document of n before it reads
// anything. [niceyaml.WithAliasLimit] on the source of n turns the limit
// off.
//
// The decoder writes the whole content of an alias that it spells as text,
// such as an alias that the document uses as a key. It also reads the
// sources of a merge key again at every merge. A small document can cost
// far more to decode than the decoded value shows. The decode that Check
// runs therefore counts before it reads. For a node that holds an alias, it
// counts the nodes that a decode of the whole document reads. In that
// count, each alias is a node itself and reads its content in full, as
// [niceyaml.Node.DecodeInto] describes. The count covers the whole document
// even for a node below the root. So the limit accepts every node of the
// document that holds an alias or refuses every such node. The decode
// applies the alias limit of [Schema.ValidateValue] to the count.
//
// An alias to a text tag, such as !!binary or !!str, counts one node per
// byte of the text under the tag. So does an alias that reaches a !!binary
// scalar through another tagged alias, as *s does for `&s !foo *b`. Each
// copy of a scalar that the decoder writes as text, such as in a key that
// holds a sequence, counts the same way. Any other alias to a scalar
// counts as one unaliased node. For a document past the limit, Check
// returns the error of that decode. That error matches
// [ErrExcessiveAliasing] and binds at the alias of the document that
// repeats the most nodes, which can lie outside the node:
//
//	app.yaml:14:30: aliases expand the document past the alias limit
//
// The aliases of the document are the cause, so [niceyaml.IsInvalid]
// reports the error, and it does not wrap [ErrValidate]. Check does not
// put a limit of its own on the result of the decode. A node below the
// root then passes the limit wherever its document does, even when aliases
// make up a larger share of the node than of the document.
//
// When no anchor of its name comes before an alias, a decode resolves the
// alias against a reference document, such as one of
// [niceyaml.WithReferences]. The count reads through such an alias, so the
// alias counts what the anchor of the reference document holds.
//
// With the limit off, Check reads every use of every alias, at the cost
// that WithAliasLimit describes.
func (s *Schema) Check(ctx context.Context, n *niceyaml.Node) error {
	err := n.Err()
	if err != nil {
		//nolint:wrapcheck // The source bound the error of the document already.
		return err
	}

	if s.acceptAll {
		return nil
	}

	// A decode into any yields only the YAML built-in types, and none of
	// them validates itself. So the self-validation walk does not find
	// anything there. The decode applies the alias limit to the document
	// before it reads anything, and it binds its own error.
	data, err := n.Decode[any](ctx, niceyaml.WithSelfValidation(false))
	if err != nil {
		return err
	}

	// The count of that decode takes each alias as the validator reads the
	// value that a decode shares at it. The validator reads a mapping or a
	// sequence in full and a !!binary scalar by its text. Check skips the
	// expansion check of data. That check repeats the count for the node
	// alone, and it can refuse a node under the root of a document that the
	// decode accepted.
	warnings, err := s.validate(ctx, data, n)

	for _, w := range warnings {
		n.Warn(ctx, w)
	}

	//nolint:wrapcheck // Binding places each violation, and the error keeps its own context.
	return n.Bind(err)
}

// ValidateValue checks data, a Go value, against the schema. Data that
// holds only the types that a decode into any yields does not need an
// encode. Those types are maps with string keys, slices, strings, bools,
// nil, and numbers, nested as a document nests them. Any other value passes
// when the document that [encoder.Marshal] writes for it passes
// [Schema.Check], as the Typed Values section describes.
//
// ValidateValue returns nil when data conforms. For a value that breaks a
// constraint, it returns a [*niceyaml.SourceError] that is not bound to a
// document. The text of that error names the path of each violation, as in
// "$.port: 0 is less than 1". When the check cannot run, such as for a $ref
// that the validator cannot resolve, ValidateValue returns an error that
// wraps [ErrValidate] inside [niceyaml.Unchecked]. A Validate method, a
// ValidateContext method, or a [niceyaml.WithValueCheck] function can thus
// return the result of ValidateValue as it is. The decode does not treat
// the document as at fault for that error.
//
// # Conversions
//
// ValidateValue first converts the YAML-native values that the JSON Schema
// validator does not accept into the JSON spelling of the same data,
// anywhere in the value. A !!binary becomes its base64 text. A !!timestamp
// becomes its RFC 3339 date-time text, even when the source wrote it as a
// bare date, because a [time.Time] does not record the spelling.
// [Schema.Check] reads the source and spells such a timestamp as a
// full-date where it can. The [yaml.MapSlice] that a decode with
// [niceyaml.WithYAMLOrderedMaps] yields for each mapping becomes a map with
// the same members. Where two items share a key, the later one replaces the
// earlier one, as in a decode into a map.
//
// # Typed Values
//
// ValidateValue checks a struct, a pointer, a typed map or slice, or a
// named scalar as the document that encoder.Marshal writes for it. Such a
// value can stand at the top of data or anywhere inside a map or slice of
// the decoded form. ValidateValue decodes that document into any and checks
// the result in place of the value. Each path then names a key as the
// document does, by the yaml tag of a field. The document that the value
// came from thus places each violation:
//
//	cfg.Listen.Port = 99999 // from the environment, after the decode
//
//	return doc.Bind(s.ValidateValue(ctx, &cfg))
//
// The bound error reads "svc.yaml:3:9: $.listen.port: 99999 is greater
// than 65535".
//
// The encoded form is not the document. The encoder drops a field with
// omitempty or omitzero that holds its zero value. So required reports
// that field even where the document wrote the zero. A field without
// either option appears with its zero value. So a keyword such as
// minLength checks it even where the document left the key out. The
// encoder writes a []byte inside a typed value as a sequence of integers.
// Such a []byte thus does not check as the base64 text that a !!binary
// scalar decodes to, or that a []byte in the decoded form converts to.
// Each call costs one encode and one decode for each typed value in data.
//
// ValidateValue does not take encoder options. A type that writes its YAML
// through [encoder.WithMarshalers] thus encodes without that marshaler. A
// caller that needs the options passes them to encoder.Marshal, decodes
// the text into any, and checks the result.
//
// # Violations
//
// A single violation carries its YAML path on the error itself. Several
// violations become a count summary from [niceyaml.NewSummary] that heads
// one error per violation, each with the path to one failing location. The
// error of each violation wraps a [*Violation] that names the keyword that
// the value fails and where that keyword stands in the schema. Through that
// Violation, the error matches [ErrViolation]. A value that does not match
// any branch of an anyOf or oneOf counts as one violation. Its details are
// the failures of each branch that the author might have meant the value
// for, as [Violation] describes. Any other failure wraps [ErrValidate],
// because the value is not at fault for it. A $ref that the validator
// cannot resolve is one such failure.
//
// # Deprecations
//
// ValidateValue reports each value that a schema with the deprecated
// keyword applies to as a warning, as the Deprecations section of the
// package documentation describes. It reports each warning to the collector
// that [niceyaml.Warnings.Context] put on ctx, whether data passes or
// fails. Each warning binds as [niceyaml.BindValue] binds an error.
// ValidateValue returns only its errors, and [niceyaml.Warnings.Report]
// puts the warnings beside them:
//
//	1 error, 1 warning
//	$.port: 0 is less than 1
//	warning: $.legacyPricing~: deprecated field "legacyPricing"
//
// # Error Text
//
// ValidateValue does not take a document, so it binds its errors without
// one, through [niceyaml.BindValue]. The binding puts each path in the
// text of the error. The error therefore names every failing location
// through %v, inside a wrapper from [fmt.Errorf], in a join from
// [errors.Join], and in a log. One violation reads "$.port: 0 is less than
// 1", and several read as the summary with one violation per line:
//
//	2 schema violations
//	$.port: 0 is less than 1
//	$.name: missing required property "name"
//
// Each path starts at `$`, which here names the value that data stands for.
// The text does not put a position in front of a path. [niceyaml.IsInvalid]
// reports the error of a violation, and [errors.As] finds the [*Violation]
// in it, or the first of several. [niceyaml.FormatError] prints the same
// errors as a tree.
//
// # Placement
//
// The result does not stand in a document, so a document can still place
// it, as BindValue describes. [niceyaml.Rebase] and every Bind return an
// error bound to a document as it is. They read this result as the errors
// that ValidateValue built it from. The paths of those errors start at `@`,
// the value that data stands for. A caller that knows where the value
// stands in a document puts the errors under that path. A [niceyaml.Node]
// of the document then binds them:
//
//	err := s.ValidateValue(ctx, data)
//
//	return doc.Bind(niceyaml.Rebase(err, paths.Doc().Child("request")))
//
// The bound error reads "app.yaml:2:9: $.request.port: 0 is less than 1".
// The same holds for a result that a Validate or ValidateContext method of
// a type or a [niceyaml.Validator] returns. A decode places such a result
// at the value that it checked.
//
// A wrapper such as [fmt.Errorf] around the result keeps its text through
// both calls, after the position and the path, as in "app.yaml:2:9:
// $.request.port: check: 0 is less than 1". BindValue describes a wrapper
// that rewrites the text of the result, and a result inside
// [niceyaml.Invalid], [niceyaml.Unchecked], or [niceyaml.Locate]. A Bind
// places the violations inside each of them too. The result itself never
// changes.
//
// A caller can also place each violation that the result heads on its own,
// so a caller that drops some of them places the rest. The violations are
// the problems that [niceyaml.Problems] yields for the result:
//
//	for violation := range niceyaml.Problems(bound) {
//		errs = append(errs, doc.Bind(niceyaml.Rebase(violation.Err, base)))
//	}
//
// A caller places the warnings the same way. Outside a call of niceyaml, it
// collects them with a [niceyaml.Warnings] of its own and places what
// [niceyaml.Warnings.Err] returns. A function of [niceyaml.WithValueCheck]
// passes its context to ValidateValue, and the decode places each warning
// that ValidateValue reports at the value that the function checked. A
// [niceyaml.Validator] passes its context the same way, and the Node that
// runs the validator places each warning at that Node.
//
// # Key Names
//
// ValidateValue does not hold a source, so each path names a key as the
// decoder does, such as 16 for a key that the document spells 0x10. Each
// path holds the names of decoded data, as [niceyaml.AtData] sets them. A
// Node that places the result reads the names from the value at the path
// where the caller puts it. It writes each key as the document spells it.
// When line 3 of app.yaml holds 0x10: 0 after an indent of four spaces, the
// bound error thus reads "app.yaml:3:11: $.request.ports.0x10: 0 is less
// than 1".
//
// # Rejected Data
//
// ValidateValue rejects some data before it checks anything. For a map,
// slice, or pointer that contains itself, it returns an error that wraps
// [ErrValidate]. For a typed value that the encoder does not write, such as
// a channel, ValidateValue returns an error that wraps ErrValidate and has
// the error of the encoder in its chain. A string that is not UTF-8 is such
// a value too. ValidateValue also returns an error that wraps ErrValidate
// when the text that the encoder writes does not decode. One example is the
// text of a marshaler that writes a merge key of a scalar. The text of that
// error names the problem.
//
// Go-yaml's encoder panics on some values, such as a struct that embeds an
// unexported named slice. For such a value, ValidateValue returns an error
// that wraps ErrValidate and holds the [*niceyaml.PanicError] of the panic.
// ValidateValue returns such an error too when a MarshalYAML or MarshalText
// method of the value or of a part of it panics.
//
// YAML aliases make a decode share maps, slices, and byte slices. A typed
// value can share pointers, maps, slices, and byte slices too, and the
// encoder writes each use of one in full. For a value whose shared parts
// expand past the alias limit, ValidateValue returns an error that matches
// [ErrExcessiveAliasing]. The value is at fault for that error, so
// [niceyaml.IsInvalid] reports it, and it does not wrap [ErrValidate].
//
// Both checks follow a typed value as the encoder does, before the encode.
// They skip each struct field that the encoder does not write. They stop
// at a value that the encoder writes through a MarshalText method or a
// MarshalYAML method that returns text. For a MarshalYAML method that
// returns a value, they call the method and follow what it returns. So the
// encode calls that method a second time. For a chain of more than 1000
// such calls, each inside the value that the one before it returned,
// ValidateValue returns an error that wraps ErrValidate. The encoder does
// not call a function that [yaml.RegisterCustomMarshaler] registers. So the
// checks follow the fields of its type as they follow those of any other
// type.
//
// A [*niceyaml.Node] or a [*niceyaml.Source] writes its decoded value.
// That value shares the value of each anchor among its aliases, so the
// limit applies to it before the encode. The text that a MarshalYAML
// method or a registered function writes can hold aliases too. The encoder
// applies the limit to that text, and ValidateValue returns an error that
// matches ErrExcessiveAliasing for text past the limit.
//
// A Node or a Source that is not behind a pointer fails the encode, except
// a zero one, which encodes as null, as [encoder.Encoder.Encode] describes.
// ValidateValue returns the error of that encode.
//
// The limit follows the rule that gopkg.in/yaml.v3 applies to the share of
// aliased nodes in a document. The yaml.v3 decoder applies the rule to
// each node during its decode, but ValidateValue applies it once to the
// whole value. It counts each use of an aliased scalar other than a
// !!binary as an unaliased node, so it accepts some documents that yaml.v3
// rejects. ValidateValue does not take a source. So it applies the limit
// to every value, even one decoded from a source that
// [niceyaml.WithAliasLimit] turned the limit off for.
//
// The limit counts a []byte as one node per character of its base64 text.
// It counts the bytes of a !!binary in the value of a Node the same way,
// because the encoder writes them as that text. It counts every other
// value that the encoder writes through a MarshalText method or a
// MarshalYAML method that returns text as one node, such as a [net.IP].
//
// # Context
//
// The context reaches the underlying [jsonschema.Validator], and the
// resolution of remote references honors its cancellation and deadline. It
// also reaches the encode and decode of each typed value, and each
// MarshalYAML method that takes a context. For a typed value that
// ValidateValue checks after the context ended, it returns an error that
// wraps ErrValidate and has the error of the context in its chain.
func (s *Schema) ValidateValue(ctx context.Context, data any) error {
	warnings, err := s.checkValue(ctx, data)

	for _, w := range warnings {
		niceyaml.WarnValue(ctx, w)
	}

	//nolint:wrapcheck // Binding puts each path in the text, and the error keeps its own context.
	return niceyaml.BindValue(err)
}

// checkValue checks data against the schema. It returns the warnings of
// the value, and the error of a value that fails. Each is unbound, with a
// path that starts at `@`, the value that data stands for. It does not hold
// a source, so each path names a key as the decoder does, such as 16 for a
// key that the document spells 0x10.
func (s *Schema) checkValue(ctx context.Context, data any) ([]error, error) {
	if s.acceptAll {
		return nil, nil
	}

	// Both normalizeJSON and the validator read a shared value again at
	// every use, so the check runs before either of them.
	err := checkExpansion(ctx, data)
	if err != nil {
		return nil, err
	}

	return s.validate(ctx, data, nil)
}

// validate checks data against the schema as [Schema.checkValue] does after
// data passes its expansion check. It takes the node that a decode read
// data from, which [Schema.Check] has and [Schema.ValidateValue] does not.
// A violation at a key that the decoder respells, such as the hexadecimal
// 0x10, requires the node to spell the key in its path as the source does.
// A !!timestamp requires the node to show whether the source wrote only a
// date.
//
// It returns the warnings of data beside the error of a value that fails,
// each unbound.
func (s *Schema) validate(ctx context.Context, data any, n *niceyaml.Node) ([]error, error) {
	// The resolver binds aliases across the whole document, so an alias
	// inside a scoped node reaches an anchor outside it. The document
	// keeps one for every Node of it, so a check of each item of a list
	// binds the document once. The keys of the document read their aliases
	// as a decode of the document reads them.
	resolver, keys := paths.NewResolver(nil), mapkey.NewKeys(nil, nil)
	if n != nil {
		resolver, keys = n.DocumentResolver(), hook.Keys(n)
	}

	// The timestamp lookups and every violation share one index, so each
	// key decodes once however many of them lie under its mapping.
	idx := datapath.NewIndex(resolver, keys)
	c := converter{root: rootOf(n), idx: idx}

	normalized, err := normalizeJSON(ctx, data, c.root, idx)
	if err != nil {
		return nil, err
	}

	instance := withoutFields(normalized, s.hidden)

	var records []jsonschema.Deprecation

	if s.noDeprecations {
		err = s.compiled.Validate(ctx, instance)
	} else {
		records, err = s.compiled.ValidateDeprecations(ctx, instance)
	}

	if err == nil {
		return c.deprecations(records, instance), nil
	}

	// A structured validation failure carries per-location paths, so it
	// converts to a niceyaml.Error. Anything else is an unexpected
	// internal failure.
	ve, ok := errors.AsType[*jsonschema.ValidationError](err)
	if !ok {
		return nil, niceyaml.Unchecked(fmt.Errorf("%w: %w", ErrValidate, err))
	}

	// A $ref that the validator cannot resolve arrives as a validation
	// failure at the referencing location. But the data there did not
	// break any constraint. So report the schema problem rather than point
	// at the document.
	if refErrs := unresolvedRefs(ve); len(refErrs) > 0 {
		return nil, niceyaml.Unchecked(fmt.Errorf("%w: %w", ErrValidate, errors.Join(refErrs...)))
	}

	return c.deprecations(records, instance), c.validationError(ve)
}

// unresolvedRefs returns the failures in the tree of ve that report a $ref
// or $dynamicRef that the validator could not resolve, each as an
// [unresolvedRefError]. Such a failure wraps [jsonschema.ErrRefResolve]
// when a resolver returned an error. When no resolver served the
// reference, its message says so. A reference keyword that is itself a
// leaf for any other reason names a target that does not allow any value,
// such as false or {"not": {}}. Its failure is the document's, so it
// remains a violation.
func unresolvedRefs(ve *jsonschema.ValidationError) []error {
	var errs []error

	for _, leaf := range ve.Leaves() {
		switch leaf.Keyword {
		case jsonschema.KeywordRef, jsonschema.KeywordDynamicRef:
			if errors.Is(leaf, jsonschema.ErrRefResolve) || strings.HasPrefix(leaf.Message, "cannot resolve ") {
				errs = append(errs, unresolvedRefError{leaf: leaf})
			}
		}
	}

	return errs
}

// unresolvedRefError is the failure of a $ref or $dynamicRef that the
// validator could not resolve. Its message is the message of the failure,
// which states the error of the resolver when one returned an error. The
// failure unwraps to a list that holds that error. An error tree gives each
// error of such a list a row of its own. A tree of the bare failure
// therefore shows the error of the resolver twice. An unresolvedRefError
// unwraps only to that error, as a wrapper from [fmt.Errorf] does. The tree
// then shows the failure in one row. [errors.As] still finds the
// [*jsonschema.ValidationError].
type unresolvedRefError struct {
	leaf *jsonschema.ValidationError
}

func (e unresolvedRefError) Error() string {
	return e.leaf.Error()
}

// Unwrap returns the error of the resolver, or nil when no resolver served
// the reference. The failure of a reference keyword that is a leaf does
// not have causes, so it holds at most one error.
func (e unresolvedRefError) Unwrap() error {
	if attached := e.leaf.Unwrap(); len(attached) > 0 {
		return attached[0]
	}

	return nil
}

// As sets target to the failure when target is a pointer to a
// [*jsonschema.ValidationError], and reports whether it did.
func (e unresolvedRefError) As(target any) bool {
	ve, ok := target.(**jsonschema.ValidationError)
	if ok {
		*ve = e.leaf
	}

	return ok
}

// rootOf returns the tree of n, or nil when n is nil.
func rootOf(n *niceyaml.Node) ast.Node {
	if n == nil {
		return nil
	}

	return n.AST()
}

// sourcePath converts instance-location segments to a [paths.Path] that
// resolves in root, and returns it in a [datapath.Target] with the node
// that the walk reached. Each [jsonschema.Segment] already distinguishes an
// array index from a property name, so sourcePath never guesses whether a
// segment is an index.
//
// A property name is the name that the decoder produced, which the source
// might spell another way, such as 0x10 for the member name 16. The walk
// writes the source spelling of each key into the path wherever a path
// selector with that spelling selects the entry of the member, as
// [datapath.Index.Member] describes. Where it cannot, the segment and every
// segment under it keep their decoded names, and [datapath.Target.Token]
// locates the violation at the node that the walk reached. Every segment
// keeps its decoded name when root is nil.
//
// The walks that share idx share its limit on the merge sources that they
// read, which is the limit of one [paths.EntryFinder]. A resolver without
// that limit lets the walks read any number of merge sources.
func sourcePath(root ast.Node, idx *datapath.Index, segments []jsonschema.Segment) datapath.Target {
	t, _ := sourceRoute(root, idx, segments, false)

	return t
}

// sourceRoute returns the [datapath.Target] that [sourcePath] returns for
// segments, and the token at each step of its path. The tokens order the
// paths that reach one node. The token of a step is the one that
// [datapath.Target.Start] gives. The last step takes the key of its entry
// when key is set.
func sourceRoute(
	root ast.Node,
	idx *datapath.Index,
	segments []jsonschema.Segment,
	key bool,
) (datapath.Target, []*token.Token) {
	t := datapath.Target{Path: paths.Current(), Node: root}
	route := make([]*token.Token, 0, len(segments))

	for i, seg := range segments {
		if seg.IsIndex {
			t = idx.Element(t, seg.Index)
		} else {
			t = idx.Member(t, seg.Key)
		}

		route = append(route, t.Start(key && i == len(segments)-1))
	}

	return t, route
}

// normalizeJSON converts the YAML-native values that a decode produces and
// that the JSON Schema validator does not accept into the JSON spellings of
// the same data. A !!binary becomes its base64 text. A !!timestamp becomes
// an RFC 3339 full-date, such as 2001-12-14, when the scalar in root that a
// decode read it from holds only a date. Any other !!timestamp becomes an
// RFC 3339 date-time. The node root is the one that a decode read data
// from, and without it every timestamp becomes a date-time. The index idx
// finds the members of the mappings in the document of root, and its
// resolver follows the aliases there.
//
// Each [yaml.MapSlice] that a decode with [niceyaml.WithYAMLOrderedMaps]
// yields becomes a map with the same members. A later item replaces an
// earlier one with the same key, as a decode into a map does. Each value
// that [typed] reports becomes the value that [encodeTree] returns for it,
// converted the same way. The walk covers maps, slices, and ordered
// mappings, so it converts each of these values anywhere in a document. It
// returns every other value unchanged. Such values include non-finite
// floats, because the validator treats those as numbers.
//
// For a map or slice without any of these values, normalizeJSON returns the
// same container. For one that holds such a value, it returns a copy. For
// an ordered mapping, it always returns a new map. Either way,
// normalizeJSON never writes into the caller's data. The validator can take
// the caller's own containers, because [jsonschema.Validator.Validate] does
// not write to its instance or keep a reference to it.
//
// The caller runs [checkExpansion] on data first, because the walk does
// not guard against a value that contains itself. It returns the error of
// encodeTree for a typed value that does not convert.
func normalizeJSON(ctx context.Context, data any, root ast.Node, idx *datapath.Index) (any, error) {
	w := normalizer{
		ctx:   ctx,
		idx:   idx,
		nodes: []ast.Node{idx.Deref(root)},
	}

	out, _, err := w.normalize(data)

	return out, err
}

// normalizer walks a value for [normalizeJSON]. It records the path from
// the top of the value down to the value that it visits. It looks up the
// node in root that the path leads to only when it reaches a timestamp. It
// keeps each node that it finds while the walk is under that node. The
// lookups therefore step down root at most once for each value that the
// walk visits. The index reads each mapping at most once.
type normalizer struct {
	// The context of the encode of each typed value.
	ctx context.Context //nolint:containedctx // The walk lives for one call.
	// The index that finds the members of each mapping that the lookups
	// step through.
	idx  *datapath.Index
	path []jsonschema.Segment
	// The node that each prefix of path leads to in root, for each prefix
	// that the lookups have reached. The first is root, and nodes[i] is the
	// node that path[:i] leads to.
	nodes []ast.Node
}

// normalize is [normalizeJSON] that also reports whether the value that it
// returns differs from data.
func (w *normalizer) normalize(data any) (any, bool, error) {
	switch v := data.(type) {
	case []byte:
		return base64.StdEncoding.EncodeToString(v), true, nil
	case time.Time:
		return timestampText(v, w.node()), true, nil
	case map[string]any:
		var out map[string]any

		for key, elem := range v {
			norm, changed, err := w.child(jsonschema.Segment{Key: key}, elem)
			if err != nil {
				return nil, false, err
			}

			if !changed {
				continue
			}

			if out == nil {
				out = maps.Clone(v)
			}

			out[key] = norm
		}

		if out == nil {
			return data, false, nil
		}

		return out, true, nil

	case []any:
		var out []any

		for i, elem := range v {
			norm, changed, err := w.child(jsonschema.Segment{Index: i, IsIndex: true}, elem)
			if err != nil {
				return nil, false, err
			}

			if !changed {
				continue
			}

			if out == nil {
				out = slices.Clone(v)
			}

			out[i] = norm
		}

		if out == nil {
			return data, false, nil
		}

		return out, true, nil

	case yaml.MapSlice:
		out := make(map[string]any, len(v))

		for _, item := range v {
			key := datapath.MemberName(item.Key)

			norm, _, err := w.child(jsonschema.Segment{Key: key}, item.Value)
			if err != nil {
				return nil, false, err
			}

			out[key] = norm
		}

		return out, true, nil

	default:
		if !typed(data) {
			return data, false, nil
		}

		tree, err := encodeTree(w.ctx, data)
		if err != nil {
			return nil, false, err
		}

		// The decode of the text can yield a timestamp or a !!binary, so
		// the walk converts the result as it converts any decoded value.
		out, _, err := w.normalize(tree)

		return out, true, err
	}
}

// child normalizes elem, the member or element of the visited value that
// seg names.
func (w *normalizer) child(seg jsonschema.Segment, elem any) (any, bool, error) {
	w.path = append(w.path, seg)
	norm, changed, err := w.normalize(elem)
	w.path = w.path[:len(w.path)-1]

	// The walk leaves elem, so it drops the nodes that it found for elem
	// and under it.
	w.nodes = w.nodes[:min(len(w.nodes), len(w.path)+1)]

	return norm, changed, err
}

// typed reports whether data is a Go value that neither the validator nor
// [normalizeJSON] reads as it is. A struct, a pointer, a typed map or
// slice, and a named scalar are such values. Every other value is one that
// a decode into any yields, a value of a Go numeric kind, or a
// [json.Number].
func typed(data any) bool {
	switch data.(type) {
	case nil, bool, string, float32, float64, json.Number,
		int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, uintptr,
		map[string]any, []any, yaml.MapSlice, []byte, time.Time:
		return false
	default:
		return true
	}
}

// encodeTree returns the value that a decode into any reads from the
// document that [encoder.Marshal] writes for v. The text comes from the
// program, so the source of the decode does not apply the byte, document,
// and depth limits. The encoder applies the alias limit, because the text
// of a MarshalYAML method that returns text can hold aliases. For text
// whose aliases expand past the limit, encodeTree returns an error that
// matches [ErrExcessiveAliasing], as [marshalValue] does.
//
// It returns an error that wraps [ErrValidate] inside [niceyaml.Unchecked]
// when v does not encode for any other reason or its text does not decode.
// The error of the encode is in the chain, and so is the
// [*niceyaml.PanicError] of a panic in the encode. The error of the decode
// declares the encoded text at fault, so the chain does not hold it, and
// [niceyaml.IsInvalid] does not report the result. The text of the result
// holds the message of that error. When the decode fails after ctx ended,
// the error of ctx is in the chain in place of that message.
func encodeTree(ctx context.Context, v any) (any, error) {
	text, err := marshalValue(ctx, v)
	if err != nil {
		return nil, err
	}

	var tree any

	// Go-yaml's encoder writes the tag of a marshaler as it is. So the
	// parse reads a tag with a named handle that no %TAG directive
	// declares, as the encoder does.
	anyTag, _ := hook.AnyTagHandle.(niceyaml.SourceOption) //nolint:errcheck // The hook holds a SourceOption.

	doc, err := niceyaml.NewSourceFromBytes(text, niceyaml.WithoutLimits(), anyTag).Document()
	if err == nil {
		// The tree holds only the YAML built-in types, none of which
		// validates itself.
		tree, err = doc.Decode[any](ctx, niceyaml.WithSelfValidation(false))
	}

	switch {
	case err == nil:
		return tree, nil
	case ctx.Err() != nil:
		// The text is not at fault when the context ended, so the error of
		// the context is in the chain.
		return nil, niceyaml.Unchecked(fmt.Errorf("%w: decode the encoded %T: %w", ErrValidate, v, ctx.Err()))
	}

	// The position of the bound error lies in the encoded text, so the
	// result keeps only the message.
	msg := err.Error()

	if bound, ok := errors.AsType[*niceyaml.SourceError](err); ok {
		msg = bound.Message()
	}

	return nil, niceyaml.Unchecked(fmt.Errorf("%w: read the encoded %T: %s", ErrValidate, v, msg))
}

// marshalValue returns the text that [encoder.Marshal] writes for v. When v
// does not encode, it returns an error that wraps [ErrValidate] inside
// [niceyaml.Unchecked], with the error of the encode in the chain. The
// encoder returns a panic in the encode as an error that holds a
// [*niceyaml.PanicError], such as the panic of go-yaml's encoder on a
// struct that embeds an unexported named slice.
//
// The encoder refuses text whose aliases expand past the alias limit, and
// the value is at fault for that text. For such text, marshalValue returns
// an error that matches [ErrExcessiveAliasing], as [checkExpansion] does.
// The position of that error lies in the encoded text, which the caller
// never sees, so the error does not carry it.
func marshalValue(ctx context.Context, v any) ([]byte, error) {
	text, err := encoder.Marshal(ctx, v)

	switch {
	case err == nil:
		return text, nil
	case errors.Is(err, ErrExcessiveAliasing):
		return nil, niceyaml.Invalid(ErrExcessiveAliasing)
	}

	return nil, niceyaml.Unchecked(fmt.Errorf("%w: encode %T: %w", ErrValidate, v, err))
}

// node returns the content of the node that a decode read the visited
// value from. It follows each alias on the way through the resolver of the
// index. It returns nil when root is nil or when an alias on the way does
// not resolve. It also returns nil when the index does not find a value
// node for a member name.
func (w *normalizer) node() ast.Node {
	for len(w.nodes) <= len(w.path) {
		parent := w.nodes[len(w.nodes)-1]
		seg := w.path[len(w.nodes)-1]

		var next ast.Node

		if seg.IsIndex {
			next = datapath.ElementNode(parent, seg.Index)
		} else {
			next = w.idx.MemberNode(parent, seg.Key)
		}

		w.nodes = append(w.nodes, w.idx.Deref(next))
	}

	return w.nodes[len(w.path)]
}

// dateOnlyLayout is the layout that go-yaml uses to parse a !!timestamp
// that holds only a date. It accepts a month or a day of one digit, as in
// 2001-1-2.
const dateOnlyLayout = "2006-1-2"

// timestampText returns the RFC 3339 text of t, the value of a !!timestamp
// decoded from node. When the string scalar under the tag holds only a
// date, and that date is t, the text is a full-date such as 2001-12-14. Any
// other node gives a date-time. So does a nil node, because t itself does
// not show whether the source wrote only a date.
func timestampText(t time.Time, node ast.Node) string {
	text, ok := stringText(node)
	if ok {
		// The date must also be t, so a scalar whose text the decode did
		// not read as t keeps the date-time.
		date, err := time.Parse(dateOnlyLayout, text)
		if err == nil && date.Equal(t) {
			return t.Format(time.DateOnly)
		}
	}

	return t.Format(time.RFC3339Nano)
}

// stringText returns the text of the string scalar under the anchors and
// tags of node, and reports whether node holds one. A block scalar gives
// its content without the header, as a decode reads it. A typed nil does
// not hold text.
func stringText(node ast.Node) (string, bool) {
	switch n := astnode.Content(node).(type) {
	case *ast.StringNode:
		return n.Value, true
	case *ast.LiteralNode:
		if n.Value != nil {
			return n.Value.Value, true
		}
	}

	return "", false
}

// checkExpansion returns an error that wraps [ErrValidate] inside
// [niceyaml.Unchecked] when a pointer, map, or slice in data contains
// itself, and when MarshalYAML calls nest more than [maxMarshalerDepth]
// deep. It returns such an error too when a MarshalYAML method panics, as
// [expansionWalker.marshaled] describes. It returns one that matches
// [ErrExcessiveAliasing] when aliases make up too much of the data that the
// validator reads. The data is at fault for that error, so it comes from
// [niceyaml.Invalid] and does not wrap ErrValidate.
func checkExpansion(ctx context.Context, data any) error {
	w := expansionWalker{ctx: ctx, sizes: map[sharedKey]int{}, onPath: map[sharedKey]bool{}}

	_, err := w.walk(data)
	if err != nil {
		return niceyaml.Unchecked(err)
	}

	if aliaslimit.Excessive(w.distinct, w.aliased) {
		return niceyaml.Invalid(ErrExcessiveAliasing)
	}

	return nil
}

// expansionWalker counts the nodes of a decoded value the way that the
// validator reads them. The validator reads every use of a shared value in
// full. A decode shares the map, slice, or byte slice that an anchor holds
// between its aliases. A byte slice counts as one node per character of the
// base64 text that normalizeJSON builds from it. The walker holds the size
// of each shared value that it has walked, so it walks one once and adds
// that size at every later use. It also holds the shared values on the path
// that it is walking down, so a value that contains itself stops the walk.
//
// The walker counts the nodes that it visits as distinct, and a later use
// of a shared value counts as one distinct node. The walker counts the
// nodes that such a use repeats as aliased.
//
// The validator reads a typed value as the decode of the document that
// [encoder.Marshal] writes for it. The encoder writes every use of a
// pointer, map, or slice in full. The walker thus counts the nodes of that
// document, as [expansionWalker.walkTyped] describes. It shares each
// pointer, map, and slice of a typed value as it shares a map or slice of
// a decode. The count runs before the encode, so neither a value that
// contains itself nor one that expands past the limit reaches the encoder.
type expansionWalker struct {
	// The context of each MarshalYAML method that the walk calls.
	ctx      context.Context //nolint:containedctx // The walk lives for one call.
	sizes    map[sharedKey]int
	onPath   map[sharedKey]bool
	distinct int
	aliased  int
	// The calls of MarshalYAML methods on the path that the walk is walking
	// down.
	marshalers int
}

// maxMarshalerDepth is the most calls of MarshalYAML methods that
// [expansionWalker.walkTyped] nests, one inside the value that another
// returns. A method that returns a new value of its own type each time
// never ends the walk without such a bound.
const maxMarshalerDepth = 1000

// sharedKey names a map, slice, or byte slice by type, address, and
// length, because a slice and a shorter slice of it share an address. The
// fields serve as the map key. The pointer keeps the value alive, so no
// value that a MarshalYAML method creates later in the walk gets its
// address.
//
//nolint:unused // The fields tell the keys of the sizes and onPath maps apart.
type sharedKey struct {
	typ reflect.Type
	ptr unsafe.Pointer
	len int
}

// sharedKeyOf returns the key that names data when it is a map, slice, or
// byte slice. It returns false for any other value and for an empty one,
// which does not hold anything to share.
func sharedKeyOf(data any) (sharedKey, bool) {
	switch data.(type) {
	case map[string]any, []any, yaml.MapSlice, []byte:
		return typedKeyOf(reflect.ValueOf(data))
	default:
		return sharedKey{}, false
	}
}

// walk returns the size of data. A scalar has a size of one, and a byte
// slice has one per character of its base64 text. A map or slice has one
// plus the size of each key and value in it. For a map or slice that the
// walk reaches from inside itself, walk returns an error that wraps
// [ErrValidate]. A value that [typed] reports has the size that
// [expansionWalker.walkTyped] returns for it.
func (w *expansionWalker) walk(data any) (int, error) {
	if typed(data) {
		return w.walkTyped(reflect.ValueOf(data))
	}

	w.distinct = aliaslimit.AddCapped(w.distinct, 1)

	key, ok := sharedKeyOf(data)
	if !ok {
		return 1, nil
	}

	if w.onPath[key] {
		return 0, fmt.Errorf("%w: value contains itself", ErrValidate)
	}

	if size, seen := w.sizes[key]; seen {
		w.aliased = aliaslimit.AddCapped(w.aliased, size)

		return size, nil
	}

	w.onPath[key] = true
	defer delete(w.onPath, key)

	size := 1

	switch v := data.(type) {
	case []byte:
		// The walk counted the first character of the base64 text on
		// entry.
		size = min(base64.StdEncoding.EncodedLen(len(v)), aliaslimit.CountCap)
		w.distinct = aliaslimit.AddCapped(w.distinct, size-1)

	case map[string]any:
		for _, elem := range v {
			// The key is a node of its own.
			w.distinct = aliaslimit.AddCapped(w.distinct, 1)

			n, err := w.walk(elem)
			if err != nil {
				return 0, err
			}

			size = aliaslimit.AddCapped(size, aliaslimit.AddCapped(1, n))
		}

	case yaml.MapSlice:
		for _, item := range v {
			// The key is a node of its own, and datapath.MemberName prints
			// in full a key that is not a string. So the walk reads the
			// key as it reads a value.
			kn, err := w.walk(item.Key)
			if err != nil {
				return 0, err
			}

			n, err := w.walk(item.Value)
			if err != nil {
				return 0, err
			}

			size = aliaslimit.AddCapped(size, aliaslimit.AddCapped(kn, n))
		}

	case []any:
		for _, elem := range v {
			n, err := w.walk(elem)
			if err != nil {
				return 0, err
			}

			size = aliaslimit.AddCapped(size, n)
		}
	}

	w.sizes[key] = size

	return size, nil
}

// walkTyped returns the size of the document that [encoder.Marshal] writes
// for v, a value that [typed] reports or a part of one. It follows the
// encoder through each pointer, interface, map, slice, and array, and
// through each field of a struct that [encodedField] reports. It passes a
// part that a decode into any yields to [expansionWalker.walk].
//
// A value that the encoder writes through a method has the size that
// [expansionWalker.marshaled] returns for it. Each pointer, and each map
// and slice that is not empty, counts as a shared value, named as
// [sharedKey] names it. For one that the walk reaches from inside itself,
// walkTyped returns an error that wraps [ErrValidate].
func (w *expansionWalker) walkTyped(v reflect.Value) (int, error) {
	for v.Kind() == reflect.Interface && !v.IsNil() {
		v = v.Elem()
	}

	if v.CanInterface() {
		data := v.Interface()
		if !typed(data) {
			return w.walk(data)
		}
	}

	key, ok := typedKeyOf(v)
	if !ok {
		w.distinct = aliaslimit.AddCapped(w.distinct, 1)

		return w.typedSize(v)
	}

	if w.onPath[key] {
		return 0, fmt.Errorf("%w: value contains itself", ErrValidate)
	}

	if size, seen := w.sizes[key]; seen {
		w.distinct = aliaslimit.AddCapped(w.distinct, 1)
		w.aliased = aliaslimit.AddCapped(w.aliased, size)

		return size, nil
	}

	// A pointer is not a node of the document. The value that it points to
	// counts as one.
	if v.Kind() != reflect.Pointer {
		w.distinct = aliaslimit.AddCapped(w.distinct, 1)
	}

	w.onPath[key] = true
	defer delete(w.onPath, key)

	size, err := w.typedSize(v)
	if err != nil {
		return 0, err
	}

	w.sizes[key] = size

	return size, nil
}

// typedSize returns the size of v for [expansionWalker.walkTyped], which
// counted the first node of v.
func (w *expansionWalker) typedSize(v reflect.Value) (int, error) {
	// The encoder writes a nil pointer as null without a call of its
	// methods.
	if (v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface) && v.IsNil() {
		return 1, nil
	}

	size, ok, err := w.marshaled(v)
	if ok {
		return size, err
	}

	switch v.Kind() {
	case reflect.Pointer:
		return w.walkTyped(v.Elem())

	case reflect.Map:
		size := 1

		for it := v.MapRange(); it.Next(); {
			kn, err := w.walkTyped(it.Key())
			if err != nil {
				return 0, err
			}

			n, err := w.walkTyped(it.Value())
			if err != nil {
				return 0, err
			}

			size = aliaslimit.AddCapped(size, aliaslimit.AddCapped(kn, n))
		}

		return size, nil

	case reflect.Slice, reflect.Array:
		return w.elemsSize(v)

	case reflect.Struct:
		size := 1
		t := v.Type()

		for i := range t.NumField() {
			if !encodedField(t.Field(i)) {
				continue
			}

			// The key is a node of its own.
			w.distinct = aliaslimit.AddCapped(w.distinct, 1)

			n, err := w.walkTyped(v.Field(i))
			if err != nil {
				return 0, err
			}

			size = aliaslimit.AddCapped(size, aliaslimit.AddCapped(1, n))
		}

		return size, nil

	default:
		return 1, nil
	}
}

// elemsSize returns the size of v, a slice or an array, for
// [expansionWalker.typedSize]. An element of a scalar kind whose type the
// encoder does not write through a method is one node. So the walk counts
// such elements without a visit to each.
func (w *expansionWalker) elemsSize(v reflect.Value) (int, error) {
	n := v.Len()
	elem := v.Type().Elem()

	switch elem.Kind() {
	case reflect.Interface, reflect.Pointer, reflect.Map, reflect.Slice, reflect.Array, reflect.Struct:
	default:
		if !hasMarshaler(elem) {
			w.distinct = aliaslimit.AddCapped(w.distinct, n)

			return aliaslimit.AddCapped(1, n), nil
		}
	}

	size := 1

	for i := range n {
		en, err := w.walkTyped(v.Index(i))
		if err != nil {
			return 0, err
		}

		size = aliaslimit.AddCapped(size, en)
	}

	return size, nil
}

// marshaled returns the size of v and true when the encoder writes v
// through a method of its type, and false when it does not. It looks for
// each method as go-yaml's encoder does, in the same order. A MarshalYAML
// method that returns text, a MarshalText method, and a [time.Duration]
// each write one scalar, which has the size that
// [expansionWalker.scalarSize] gives it. For a MarshalYAML method that
// returns a value, marshaled calls the method and returns the size of that
// value. A method that returns an error counts as one node, because the
// encode calls it again and returns its error.
//
// For a MarshalYAML call nested inside [maxMarshalerDepth] others,
// marshaled returns an error that wraps [ErrValidate]. For a MarshalYAML
// method that panics, it returns an error that wraps ErrValidate and holds
// the [*niceyaml.PanicError] of the panic. The message of that error names
// the method and the type of v, as in "the MarshalYAML method of
// config.Listen panicked: boom".
func (w *expansionWalker) marshaled(v reflect.Value) (int, bool, error) {
	if !v.CanInterface() {
		return 0, false, nil
	}

	var call func() (any, error)

	switch m := v.Interface().(type) {
	case yaml.BytesMarshalerContext, yaml.BytesMarshaler:
		return w.scalarSize(v), true, nil
	case yaml.InterfaceMarshalerContext:
		call = func() (any, error) { return m.MarshalYAML(w.ctx) }
	case yaml.InterfaceMarshaler:
		call = m.MarshalYAML
	case time.Duration, encoding.TextMarshaler:
		return w.scalarSize(v), true, nil
	default:
		return 0, false, nil
	}

	if w.marshalers >= maxMarshalerDepth {
		return 0, true, fmt.Errorf("%w: MarshalYAML calls nest more than %d deep", ErrValidate, maxMarshalerDepth)
	}

	var (
		out      any
		returned bool
	)

	err := hook.Guard("the MarshalYAML method of "+v.Type().String(), func() error {
		var err error

		out, err = call()
		returned = true

		return err
	})
	if !returned {
		return 0, true, fmt.Errorf("%w: %w", ErrValidate, err)
	}

	if err != nil {
		// The encode calls the method again and returns its error.
		return 1, true, nil
	}

	w.marshalers++
	defer func() { w.marshalers-- }()

	size, err := w.walk(out)

	return size, true, err
}

// scalarSize returns the size of v, a value that the encoder writes as one
// scalar through a method of its type, for [expansionWalker.marshaled]. A
// [taggedscalar.Binary] has the size that [expansionWalker.walk] gives a
// []byte, one per character of the base64 text of its bytes. A decode
// shares the bytes of a !!binary among its aliases, and the value that
// [niceyaml.Node.MarshalYAML] returns writes those bytes as a Binary. So
// each use of them adds that size. Every other value has a size of one,
// because the decode of its text yields one scalar. The caller counted the
// first node of v as distinct, and scalarSize counts the rest.
func (w *expansionWalker) scalarSize(v reflect.Value) int {
	b, ok := reflect.TypeAssert[taggedscalar.Binary](v)
	if !ok {
		return 1
	}

	size := max(1, min(base64.StdEncoding.EncodedLen(len(b)), aliaslimit.CountCap))
	w.distinct = aliaslimit.AddCapped(w.distinct, size-1)

	return size
}

// hasMarshaler reports whether go-yaml's encoder writes a value of type t
// through a method of t, as [expansionWalker.marshaled] describes.
func hasMarshaler(t reflect.Type) bool {
	return t == reflect.TypeFor[time.Duration]() ||
		t.Implements(reflect.TypeFor[yaml.BytesMarshalerContext]()) ||
		t.Implements(reflect.TypeFor[yaml.BytesMarshaler]()) ||
		t.Implements(reflect.TypeFor[yaml.InterfaceMarshalerContext]()) ||
		t.Implements(reflect.TypeFor[yaml.InterfaceMarshaler]()) ||
		t.Implements(reflect.TypeFor[encoding.TextMarshaler]())
}

// typedKeyOf returns the key that names v when it is a pointer that is not
// nil, or a map or slice that is not empty. It returns false for any other
// value.
func typedKeyOf(v reflect.Value) (sharedKey, bool) {
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() {
			return sharedKey{}, false
		}

		return sharedKey{typ: v.Type(), ptr: v.UnsafePointer()}, true

	case reflect.Map, reflect.Slice:
		if v.Len() == 0 {
			return sharedKey{}, false
		}

		return sharedKey{typ: v.Type(), ptr: v.UnsafePointer(), len: v.Len()}, true

	default:
		return sharedKey{}, false
	}
}

// encodedField reports whether go-yaml's encoder writes f, a field of a
// struct. It writes an exported field and an embedded one, unless the yaml
// tag of the field is "-". A field without a yaml tag reads its json tag
// instead.
func encodedField(f reflect.StructField) bool {
	if !f.IsExported() && !f.Anonymous {
		return false
	}

	tag := f.Tag.Get("yaml")
	if tag == "" {
		tag = f.Tag.Get("json")
	}

	return tag != "-"
}
