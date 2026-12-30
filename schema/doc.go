// Package schema provides JSON Schema directive parsing and validation for
// YAML documents.
//
// # Schema Directives
//
// Schema directives let YAML files declare their own schema. The directive
// format follows the yaml-language-server convention, so editors such as
// VS Code read it:
//
//	# yaml-language-server: $schema=./config.schema.json
//	name: example
//
// The IntelliJ short form "# $schema: ./config.schema.json" also names a
// schema. The directive "# yaml-language-server: $schema=none" turns
// validation off for its document, as it does in yaml-language-server.
//
// Use [ParseDirective] to extract the schema path from a single comment,
// and [ParseDocumentDirective] to find the directive in one document's
// tokens.
//
// # Generation
//
// Generate JSON schemas from Go types with
// [go.jacobcolvin.com/x/jsonschema] directly, or at build time with its
// `cmd/gen` go:generate tool. A type customizes its generated schema by
// implementing a JSONSchemaExtend method that the library calls:
//
//	func (t MyType) JSONSchemaExtend(_ context.Context, _ jsonschema.TypeContext, ts *jsonschema.TypeSchema) error {
//	    f := ts.Value.Properties["myField"]
//	    f.Description = "Custom description"
//	    f.MinLength = new(1)
//
//	    return nil
//	}
//
// The generator names each property as encoding/json names the field. It
// reads the json tag, and takes the Go name of the field when the tag does
// not name one. The decoder names the key of each field as go-yaml does.
// It reads the yaml tag, or the json tag when the field does not have a
// yaml tag. When the tag that it reads does not name a key, it lowercases
// the Go name. The property and the key agree for every field of a type
// only when:
//
//   - Each field that the decoder reads by name has a json tag that names
//     it.
//   - Each yaml tag names the field as its json tag does. A yaml tag that
//     holds only options, such as yaml:",omitempty", hides the json tag.
//   - Each field with yaml:"-" that the generator reads carries json:"-"
//     too.
//   - Each field that the generator reads inline carries yaml:",inline",
//     and the other fields do not. The generator reads inline each
//     embedded struct without a JSON name, and each struct field with the
//     embed option of encoding/json/v2.
//   - Only struct fields carry the embed option.
//
// Where the generator and the decoder disagree, the schema rejects
// documents that decode. It also passes documents whose values the decoder
// leaves zero. [CheckFields] reports each field where they disagree. Call
// it in a test of the package that generates the schema, so the test
// catches the field before the schema ships:
//
//	func TestConfigFields(t *testing.T) {
//	    require.NoError(t, schema.CheckFields[Config]())
//	}
//
// A program that decodes a type whole through a
// [go.jacobcolvin.com/niceyaml.CustomUnmarshaler] or through
// [go.jacobcolvin.com/niceyaml.JSONUnmarshalers] passes CheckFields the
// type rules that it decodes with. The check then skips each such type, as
// it skips a type with an UnmarshalYAML method, and still checks the
// fields of every other struct:
//
//	require.NoError(t, schema.CheckFields[Config](rules...))
//
// The generator requires each field without the omitempty or omitzero
// option. A default from [go.jacobcolvin.com/niceyaml.TypeDefaults] on
// such a field never applies, because every document must write the field.
// [CheckType] reads the compiled schema beside the type and the type rules
// that the program decodes with. It reports each such default, and each
// property that the schema requires and deprecates:
//
//	func TestConfigSchema(t *testing.T) {
//	    require.NoError(t, schema.CheckFields[Config](rules...))
//	    require.NoError(t, schema.CheckType[Config](configSchema, rules...))
//	}
//
// The test fails for a Config whose schema requires a deprecated old field
// and a seats field that the rules default to 20:
//
//	$.old: required and deprecated
//	$.seats: required, so its default 20 never applies
//
// The generator describes a []byte field as a string that holds base64
// text. The decoder reads such a string as bytes only under a !!binary
// tag, such as "key: !!binary aGk=". A document that writes the text
// without the tag passes the schema and fails to decode.
//
// # Validation
//
// [Compile] turns a JSON schema document, in JSON or YAML, into a
// [*Schema], a [go.jacobcolvin.com/niceyaml.Validator] whose errors carry
// the YAML path to each failing location. [MustCompile] does the same at
// package scope for an embedded schema:
//
//	//go:embed config.schema.json
//	var schemaBytes []byte
//
//	var Config = schema.MustCompile(schemaBytes)
//
//	if err := doc.Validate(ctx, Config); err != nil {
//	    // err is a *niceyaml.SourceError, and niceyaml.FormatError prints the failing lines.
//	}
//
// A single violation is the error itself. Several violations arrive as one
// error that counts them. Its message lists each violation behind its own
// position, so a program that prints the error alone still names every
// violation:
//
//	config.yaml: 2 schema violations
//	config.yaml:2:7: $.port: 0 is less than 1
//	config.yaml:3:1: $.extra~: value is not allowed
//
// A violation carries the path of the value that breaks the schema. A
// violation of additionalProperties or of propertyNames is about the key
// of a member, so its path ends in `~`, as
// [go.jacobcolvin.com/niceyaml/paths.Path.Key] writes one. A violation
// about a mapping or a sequence as a whole, such as one of maxItems,
// carries the path of that value. It binds at the key that holds the
// value, as [go.jacobcolvin.com/niceyaml.AtPath] describes:
//
//	config.yaml:4:1: $.tags: array has 3 items, maximum is 2
//
// A violation about a required member that the document omits carries the
// path of the missing member, such as $.server.name. The error binds at
// the key of the mapping that lacks the member.
//
// [Schema.Check] binds its violations at the node that it gets, so a
// direct call returns the error that
// [go.jacobcolvin.com/niceyaml.Node.Validate] returns for the schema. A
// validator of the program's own can therefore run the schema on each
// element of a list and return those errors.
//
// [Schema.ValidateValue] checks a Go value, such as the body of a request
// or a configuration that the program changed after its decode. It checks
// a struct as the document that the encoder writes for it. The text of its
// error names the path of each violation from the value, so a program
// prints or returns the error as it is:
//
//	2 schema violations
//	$.port: 0 is less than 1
//	$.name: missing required property "name"
//
// That error does not stand in a document, so a caller that knows where
// the data stands in one places it there.
// [go.jacobcolvin.com/niceyaml.Rebase] or the
// [go.jacobcolvin.com/niceyaml.Node] of that value puts the errors under
// its path. The bound error then names the file and the position of each
// violation.
//
// To validate and decode in one step, pass the schema to
// [go.jacobcolvin.com/niceyaml.Node.Decode] with
// [go.jacobcolvin.com/niceyaml.WithValidator]. [FromJSONSchema] wraps a
// schema that [go.jacobcolvin.com/x/jsonschema] itself compiled, such as
// one built from a Go type.
//
// The error of each violation wraps a [*Violation], which names the JSON
// Schema keyword that the value fails and where that keyword stands in the
// schema. Through that Violation, the error matches [ErrViolation]. A
// program that suppresses a rule, rewords a message, or writes a report of
// its own reads the Violation instead of parsing the text of the message.
//
// Settings of the JSON Schema library pass through
// [WithJSONSchemaOptions]. Its JSONSchema prefix shows the dependency at
// the call site, as the YAML prefix does on the options of the root
// package that pass go-yaml values through.
//
// [Compile] does not read files or fetch URLs, so a $ref to another
// document resolves only through a ref resolver that the program gives with
// [WithJSONSchemaOptions]. Without one, the schema does not compile. A
// schema whose $refs name files or URLs beside it loads through a
// [Registry], which resolves each $ref against the location of the schema.
// [FileFS] names a schema in a file system, such as an [embed.FS]. The
// registry reads that schema and the files that its $refs name from that
// file system:
//
//	//go:embed schemas
//	var schemasFS embed.FS
//
//	reg := schema.NewRegistry()
//	root, err := reg.Schema(ctx, schema.FileFS(schemasFS, "schemas/root.json"))
//
// A schema loads only when each document that its $refs name loads too. A
// $ref to a missing file therefore fails the schema once, with an error
// that wraps [ErrLoad], rather than each document that reaches the $ref.
// [WithRequireRefs] turns the check off for schemas that the program does
// not maintain, such as the ones that a catalog names. Such a schema then
// compiles, and validation fails with an error that wraps [ErrValidate] for
// each document that reaches the $ref.
//
// # Deprecations
//
// A schema marks a field or a value deprecated with the deprecated
// keyword. [Schema.Check] and [Schema.ValidateValue] report each value
// that such a schema applies to as a warning that matches [ErrDeprecated],
// and the check still passes. The keyword marks the key of a member when it
// is on the subschema that properties, patternProperties,
// additionalProperties, or unevaluatedProperties gives the member. The
// keyword under propertyNames also marks the key. The warning binds at the
// key, and its path ends in `~`:
//
//	config.yaml:17:3: warning: $.legacyPricing~: deprecated field "legacyPricing"
//	`-- legacyPricing has no effect. Remove it.
//
// The keyword anywhere else marks the value, and the warning binds at the
// value. The keyword in a schema that a $ref reaches marks the value too.
// The headline quotes the scalar that the schema validated, as the decode
// reads it, so "!!str" alone gives "". It reads `deprecated value "wep"`
// for the scalar wep, and `deprecated value` alone for a mapping or a
// sequence. The detail comes from the deprecationMessage keyword of the
// schema, which the JSON language service of VS Code also reads. The
// generator of [go.jacobcolvin.com/x/jsonschema] writes that keyword from
// the Deprecated: paragraph of a doc comment. A schema without that keyword
// warns with only the headline.
//
// A choice in the schema decides whether a deprecation applies. A
// deprecation under a branch of anyOf or oneOf warns only when the value
// passes that branch. One under if warns only when the value passes if,
// and one under contains warns only for the items that match. A
// deprecation under not never warns.
// [go.jacobcolvin.com/x/jsonschema.Validator.ValidateDeprecations] lists
// the rules. Draft-07 ignores each sibling of a $ref, so under that draft
// a deprecated keyword beside a $ref does not warn.
//
// A check gives each node of the text at most one warning. The
// deprecations that reach a node through an alias, a merge key, or two
// schemas share its warning. The warning lists each distinct message once,
// in the order that the check evaluated them, and names the path that comes
// first in the document. A check reports its warnings to the
// [go.jacobcolvin.com/niceyaml.Warnings] collector on its context, whether
// the check passes or fails, as the Warnings section of
// [go.jacobcolvin.com/niceyaml] describes.
//
// Each warning wraps a [*Deprecation], which holds the schema path and the
// message of every deprecated schema that reaches the node. The schema
// path names the rule behind a warning. So a report groups the warnings of
// one rule, or accepts a rule, without matching on the path in the
// document or on the text of a message.
//
// # YAML Schemas
//
// A schema document holds JSON or YAML. [Compile] and a [Registry] read
// data whose first byte after white space is '{' as JSON, and any other
// data as YAML. The name of the file or URL does not change the reader. The
// rule covers the schema that a [Ref] names and each document that a $ref
// names. A directive therefore names a YAML schema as it does in
// yaml-language-server:
//
//	# yaml-language-server: $schema=./config.schema.yaml
//	name: example
//
// Only that byte picks the reader. JSON that does not parse fails as JSON,
// and the package does not read it again as YAML. YAML accepts some
// malformed JSON, because it allows a trailing comma and reads a member
// without a value as null.
//
// A YAML schema is one document. A duplicate key, a second document, and
// aliases past the limit that [go.jacobcolvin.com/niceyaml.WithAliasLimit]
// describes each fail the compile. A YAML schema that does not parse also
// fails it. The error names the position in the schema:
//
//	compile schema: "file:///etc/app/config.schema.yaml": YAML decode: 3:9: ...
//
// The schema is at fault for that error, so it comes inside
// [go.jacobcolvin.com/niceyaml.Unchecked].
// [go.jacobcolvin.com/niceyaml.IsInvalid] does not report it as a fault of
// the document that the schema validates.
//
// The go-yaml decoder takes several hundred times the size of the text in
// memory. A registry therefore refuses a schema file, URL, or YAML text of
// more than the limit that [WithLoadLimit] sets. [Compile] refuses YAML of
// more than [DefaultLoadLimit]. The error of a schema past the limit
// matches [go.jacobcolvin.com/niceyaml.ErrLimit] and holds a
// [*go.jacobcolvin.com/niceyaml.LimitError] whose Kind is
// [go.jacobcolvin.com/niceyaml.LimitLoad]. IsInvalid does not report that
// error either. Compile takes JSON text of any size, and so does a
// registry for the bytes of [Embedded] or [Loadable].
//
// A YAML schema holds the values that a decode into any yields, and
// [Schema.Check] reads the numbers of a document the same way. The go-yaml
// decoder reads these spellings of a number in its own way:
//
//   - A number with an exponent but without a decimal point, such as 1e3,
//     is the text "1e3". The number is 1.0e3.
//   - An integer with a leading zero, such as 010, is octal, so it is 8.
//   - An integer that does not fit in 64 bits, such as
//     18446744073709551616, is text.
//
// Text under a keyword that takes a number, such as maximum, fails the
// compile. Under const or enum, the schema compiles and accepts only that
// text. The YAML 1.2 core schema reads 1e3 as 1000 and 010 as 10, so an
// editor that follows it reads such a schema differently. The numbers .inf
// and .nan fail the compile, because JSON does not have them.
//
// # Resolution
//
// When the program does not know a document's schema in advance, a
// [Resolver] finds it. Its Resolve method inspects the document and returns
// a [Ref] that names the schema, or reports [ErrNoMatch] when the resolver
// does not apply. A [Registry] tries its resolvers in order and validates
// the document against the first schema that a resolver names. A Ref names
// either bytes under a key or a [*Schema] that is compiled already. The
// registry loads the bytes from a file, a URL, or the function that the
// program gives to [Loadable], and caches the compiled schema by the key. A
// Ref is itself a Resolver, so a program gives the Ref of each loader to a
// registry directly or behind a [When] guard:
//
//	kindPath := paths.Doc().Child("kind")
//	reg := schema.NewRegistry(
//	    // The documents come from the user of the program, so a directive
//	    // names any file or URL.
//	    schema.WithAccess(schema.Unrestricted()),
//	    schema.WithResolvers(
//	        // Directive matching first, for explicit user intent.
//	        schema.Directive(),
//	        // Content-based matching.
//	        schema.When(
//	            matcher.Content(kindPath, "Deployment"),
//	            schema.Embedded(deploymentSchema),
//	        ),
//	    ),
//	)
//
//	// Validate documents.
//	for _, doc := range docs {
//	    if err := doc.Validate(ctx, reg); err != nil {
//	        return err
//	    }
//	}
//
// A Registry implements [go.jacobcolvin.com/niceyaml.Validator], so
// [go.jacobcolvin.com/niceyaml.WithValidator] runs it before a decode.
// When every resolver reports [ErrNoMatch] for a document, the document
// fails with ErrNoMatch, which is the answer a validation command wants.
// [go.jacobcolvin.com/niceyaml.IsInvalid] reports that error, so the
// command counts it as a fault of the document. To check the documents that
// the registry recognizes and accept the rest, a program builds the
// registry with [WithRequireSchema] set false:
//
//	reg := schema.NewRegistry(
//	    schema.WithAccess(schema.Unrestricted()),
//	    schema.WithResolvers(schema.Directive(), schemastore.New()),
//	    schema.WithRequireSchema(false),
//	)
//
//	config, err := doc.Decode[Config](ctx, niceyaml.WithValidator(reg))
//
// [Directive] lets each document pick its own schema, so the registry
// loads that schema only under an [Access] from [WithAccess]. The Access
// states which files and URLs the documents can name. The Access from
// [Unrestricted] allows them all, which suits a program whose documents
// come from its own user. The Access from [NoAccess] suits documents in a
// file system, and the Untrusted Documents section covers documents from
// another trust domain. In a registry without the option, the schema of a
// directive fails to load with [ErrAccessNotSet].
//
// # Loaders
//
// [Embedded], [File], and [URL] each return a [Ref] that names one schema.
// [FileOrURL] returns one for a reference that might be either a file or a
// URL, such as one that a user writes on a command line. [RefBeside]
// returns one for a reference that a document holds, such as the one in a
// directive. A Ref is a resolver that names its schema for every document
// and never reports [ErrNoMatch]. A registry whose only resolver is a Ref
// validates every document against the schema of that Ref:
//
//	reg := schema.NewRegistry(schema.WithResolvers(schema.Embedded(schemaBytes)))
//
// A [*Schema] is a resolver of the same kind. A program gives a registry
// one that it compiled at package scope with [MustCompile], or built from a
// Go type with [FromJSONSchema]. The registry then validates with that
// Schema without loading or compiling anything:
//
//	var Config = schema.MustCompile(configJSON)
//
//	reg := schema.NewRegistry(
//	    schema.WithAccess(schema.Unrestricted()),
//	    schema.WithResolvers(
//	        schema.Directive(),
//	        schema.When(matcher.Content(kindPath, "Config"), Config),
//	    ),
//	)
//
// [WithCompileOptions] reaches the schemas that the registry compiles from
// bytes. A Schema that the program compiled elsewhere keeps the options of
// its own compile.
//
// The loaders return a [Ref] whose key identifies the schema and whose
// bytes the registry loads through [Registry.Load]. [Embedded] holds a copy
// of the bytes. The registry reads a file from the file system that its Ref
// names, or from disk. The [Access] of the registry decides which files on
// disk the registry reads. The registry fetches a URL with the client that
// [WithHTTPClient] gave it, or with the loader of [WithLoader] whose prefix
// covers the URL.
//
// [Registry.Schema] checks its cache by key before it loads and compiles
// those bytes. After a schema compiles, the registry serves it to every
// later document that names it without loading it again. With
// [WithRefreshAfter], the registry loads a schema that reached a URL again
// after an interval. The registry remembers a failed load or compile for
// the interval that [WithRetryAfter] sets, one minute by default. The
// documents that name a broken schema inside the interval cost one attempt
// between them. The first document after the interval loads the schema
// again. [WithCacheLimit] bounds the number of schemas that the cache
// keeps.
//
// The registry serves a schema from its cache after the file or URL that it
// came from changes. A program that watches its schema files, such as an
// editor, passes each file that changes to [Registry.Invalidate]. The
// registry then drops the schema of that file and each schema whose $refs
// reached the file. The next document that names one loads it again.
// [Registry.Purge] drops every schema that the registry keeps.
//
// [Schema.Dependencies] lists the documents that a schema read, such as a
// $ref target outside the directory that the program watches. The
// Dependencies field of a [*LoadError] lists the documents that a failed
// attempt read. The program watches each of them. When one changes, the
// program checks again each document whose schema read it.
//
// [WithRefreshAfter] makes the registry fetch each schema and $ref
// document from a URL again after an interval. When that fetch fails, the
// registry keeps validating with the copy that it holds. The interval
// covers only the registry that the option configures, but a release such
// as Purge also reaches each registry among its resolvers. A program that
// nests registries, as the Untrusted Documents section does, gives the
// option to each nested registry that fetches URLs.
//
// A caller that holds a Ref of its own takes the compiled schema from the
// same cache. A resolver that picks the schema from the document returns
// the same Refs:
//
//	schema.ResolverFunc(func(ctx context.Context, doc *niceyaml.Node) (schema.Ref, error) {
//	    var kind string
//
//	    found, err := doc.DecodeIfPresent(ctx, kindPath, &kind)
//	    if err != nil {
//	        return schema.Ref{}, err
//	    }
//
//	    if !found {
//	        return schema.Ref{}, fmt.Errorf("%w: document has no kind", schema.ErrNoMatch)
//	    }
//
//	    // The document picks kind, so keep it to a file name in schemas/.
//	    if strings.ContainsAny(kind, `/\`) {
//	        return schema.Ref{}, fmt.Errorf("kind %q: not a schema name", kind)
//	    }
//
//	    return schema.File("schemas/" + kind + ".json"), nil
//	})
//
// Embed a schema in the binary with go:embed:
//
//	//go:embed schema.json
//	var schemaBytes []byte
//
//	reg := schema.NewRegistry(schema.WithResolvers(schema.Embedded(schemaBytes)))
//
// Read a schema from disk or over HTTP. [File] and [URL] take a reference
// that the program itself writes and panic on an empty one, as [Loadable]
// panics on an empty key:
//
//	schema.File("./schemas/config.json")
//	schema.URL("https://example.com/schema.json")
//
// [Ref.WithFragment] names one subschema of such a file or URL, such as
// one definition of a bundle that holds many:
//
//	schema.File("./schemas/defs.json").WithFragment("/definitions/Config")
//
// A schema file lives on disk or in a file system, and each [Ref] says
// which. [File] names a file on disk, and [FileFS] names one in a file
// system, such as an [embed.FS]. A reference that a program or a file
// writes beside a document lives where the document does. [Directive] and
// [RefBeside] therefore read it from the file system of a document that
// [go.jacobcolvin.com/niceyaml.NewSourceFromFS] opened, and from disk for
// one that [go.jacobcolvin.com/niceyaml.NewSourceFromFile] opened. One
// registry thus serves bundled documents and documents on disk.
//
// A store that is not a disk, such as an object store, a container
// registry, or a git tree, serves its schemas through an [fs.FS] of the
// program's own. [FileFS] names a schema in it, and the registry reads
// each file that a relative $ref names from the same file system. So the
// schemas of the store reference each other as files on disk do. FileFS
// describes which file systems it takes. The file system must be a map or a
// value that Go can compare, such as a pointer.
//
// A schema resolves each relative $ref against its $id when it has one,
// and against its own location otherwise. A schema whose $id is the URL
// where its author publishes it thus names its siblings at that URL, even
// when the registry reads the schema from a file. [WithLoader] serves the
// URLs under a prefix from bytes that the program holds, such as a bundle
// in the binary. The registry then loads those siblings without the
// network, and keeps, limits, and releases them as it does a fetched
// document:
//
//	reg := schema.NewRegistry(
//	    schema.WithAccess(schema.NoAccess()),
//	    schema.WithLoader("https://schemas.example.com/v1/",
//	        func(_ context.Context, uri string) ([]byte, error) {
//	            return bundle.ReadFile("schemas/" + path.Base(uri))
//	        }),
//	)
//
// The loader serves the $refs of a schema from [File], [FileFS], or [URL].
// The registry does not resolve the $refs of a schema from [Embedded] or
// [Loadable], as [Registry.Schema] describes. So a program names the root
// schema of a bundle with FileFS, not with Embedded.
//
// [WithCompileOptions] does not change where the registry loads the $refs
// of a schema from a file or a URL.
//
// An [Access] from [WithAccess] decides which files a registry reads from
// disk and which URLs it fetches. [AllowRoot] confines the reads to the
// directory of an [os.Root]. A program can give one AllowRoot for each of
// several directories. A path outside those directories fails to load. The
// Untrusted Documents section pairs the Access with the other options that
// confine a registry for documents from another trust domain.
//
// A registry built without WithAccess loads only the schemas that the
// program names. It loads a Ref from [File], [URL], or [FileOrURL] as it
// does under the Access from [Unrestricted]. It loads each schema that a
// [go.jacobcolvin.com/niceyaml/schema/schemastore.Store] names from its
// catalog the same way. Before it reads or fetches anything, it refuses
// each Ref that [Directive] or [RefBeside] builds for a document. The error
// matches [ErrAccessNotSet].
//
// [FileOrURL] routes a reference that might be a file path or a URL, such
// as one that a user writes on a command line. [RefBeside] routes a
// reference that a document holds, such as the one in a directive. Each
// returns an error for an empty reference. The registry fetches every URL
// outside the prefixes of [WithLoader] with one client, which
// [WithHTTPClient] sets. So that client's timeout or proxy applies to every
// resolver that names such a URL. A
// [go.jacobcolvin.com/niceyaml/schema/schemastore.Store] fetches its
// catalog with a client of its own, so a program behind a proxy passes the
// client to [go.jacobcolvin.com/niceyaml/schema/schemastore.WithHTTPClient]
// too:
//
//	client := &http.Client{Timeout: 10 * time.Second}
//
//	reg := schema.NewRegistry(
//	    schema.WithAccess(schema.Unrestricted()),
//	    schema.WithHTTPClient(client),
//	    schema.WithResolvers(
//	        schema.Directive(),
//	        schemastore.New(schemastore.WithHTTPClient(client)),
//	    ),
//	)
//
// # Resolver Order
//
// The registry tries the resolvers of [WithResolvers] in their order, and
// the first that does not report [ErrNoMatch] wins. [When] guards any
// resolver with a [go.jacobcolvin.com/niceyaml/matcher.Matcher], so the
// schema applies only to documents that the matcher accepts. [Directive]
// reads the schema that a document names for itself in a
// yaml-language-server comment. A common order puts explicit user intent
// first, then content-based matching, then file path conventions:
//
//	reg := schema.NewRegistry(
//	    schema.WithAccess(schema.Unrestricted()),
//	    schema.WithResolvers(
//	        schema.Directive(),                                          // Explicit user intent.
//	        schema.When(matcher.Content(...), schema.Embedded(...)),     // By content.
//	        schema.When(matcher.MustFilePath(...), schema.File(...)),    // By path.
//	    ),
//	)
//
// Implement [Resolver], or wrap a function in [ResolverFunc], for
// resolution that decides and names the schema from the same inspection of
// the document.
//
// A resolver error that does not wrap [ErrNoMatch] ends the lookup, and
// the resolvers after it do not run. A resolver error that holds a
// [*niceyaml.PanicError] ends the lookup as well, even when the value of
// the panic wraps ErrNoMatch. An error that matches [ErrResolve],
// [ErrLoad], or [ErrCompile] ends it too, even when it wraps ErrNoMatch.
// The error of a [Registry] that is a resolver is one example. A
// [go.jacobcolvin.com/niceyaml/schema/schemastore.Store] that did not load
// a catalog yet and cannot load one ends the lookup this way too. Place the
// Store after each resolver that must apply without the catalog.
//
// # SchemaStore Integration
//
// For automatic schema discovery based on file paths, use the
// [go.jacobcolvin.com/niceyaml/schema/schemastore] package, whose Store
// type is a resolver:
//
//	reg := schema.NewRegistry(schema.WithResolvers(schemastore.New()))
//
// # Untrusted Documents
//
// [Directive] lets the author of a document pick the files that the
// registry reads and the URLs that it fetches. The schema that a directive
// names can name more files and URLs through its $refs. A registry
// therefore loads such a schema only under the [Access] that [WithAccess]
// gave it. A registry without the option refuses the schema with
// [ErrAccessNotSet]. The Access from [Unrestricted] allows any file and any
// URL, so it does not suit documents from another trust domain, such as
// uploads or pull requests. A program that validates those gives Directive
// a registry of its own. It confines that registry with [WithAccess],
// [WithCacheLimit], and [WithLoadLimit]. The Access acts on every load that
// the registry performs, which includes the schema that a [Ref] names, each
// $ref, and each redirect. The loaders of [WithLoader] are code of the
// program, so the Access does not apply to the URLs under their prefixes.
//
// A second registry, without those limits, holds the program's schemas,
// the catalog, and the confined registry as its first resolver. The
// confined registry gives it each schema already compiled, so the second
// registry works without WithAccess. The two registries serve the program
// for its whole lifetime:
//
//	root, err := os.OpenRoot(tenantDir)
//	if err != nil {
//	    return err
//	}
//	defer root.Close()
//
//	access, err := schema.NewAccess(
//	    schema.AllowRoot(root),
//	    schema.AllowURLPrefixes("https://schemas.example.com/"),
//	)
//	if err != nil {
//	    return err
//	}
//
//	untrusted := schema.NewRegistry(
//	    schema.WithAccess(access),
//	    schema.WithCacheLimit(1024),
//	    schema.WithLoadLimit(1<<20),
//	    schema.WithResolvers(schema.Directive()),
//	)
//
//	reg := schema.NewRegistry(schema.WithResolvers(
//	    untrusted,
//	    schemastore.New(),
//	    schema.File("/etc/app/schema.json"),
//	))
//
//	source, err := niceyaml.NewSourceFromFile(filepath.Join(tenantDir, "app.yaml"))
//
// The registry reg asks untrusted first. A document with a directive
// validates against the schema that untrusted loaded under the Access. For
// a document without one, reg tries the catalog and then the schema of the
// program. A directive that names a schema that the Access does not allow
// ends the lookup of reg with a load error. The registry reg then does not
// try any of its later resolvers. [Registry.Resolve] describes how the two
// registries pass errors.
//
// [AllowRoot] confines the reads from disk to tenantDir. A directive that
// names ./schema.json reads schema.json in tenantDir. One that names
// ../other/schema.json, or an absolute path outside tenantDir, fails to
// load, and so does a $ref that leads there. The confined registry reads
// through the [os.Root], which refuses a symbolic link that leads out of
// the tree. The program must keep the Root open while it uses the
// registry. An Access allows files on disk only through AllowRoot or
// [AllowAnyFile].
//
// A tenant whose schemas reference a shared directory of definitions takes
// a second AllowRoot for that directory in the same Access. A $ref from
// tenantDir then reads the shared file, and a directive can name it too.
// Every tenant that shares an Access can read the files of the others, so
// a program that keeps tenants apart builds one Access and one confined
// registry for each tenant.
//
// The Access confines every document on disk.
// [go.jacobcolvin.com/niceyaml.NewSourceFromFile] gives each document an
// absolute path. A program that builds a document from bytes should pass
// an absolute path to [go.jacobcolvin.com/niceyaml.WithFilePath]. A
// relative reference beside a document whose path is relative and that
// does not have a file system fails with [ErrNoBaseDir]. A document in the
// file system that [go.jacobcolvin.com/niceyaml.WithFS] gives it reads
// each schema file that it names from that file system. The Access does
// not apply to those reads, as [Access] describes. Give each upload a file
// system of its own, such as the FS of an [os.Root]. An [os.DirFS] follows
// symbolic links out of its directory. The Access still applies to the URLs
// that such a document and its schemas name. A registry whose uploads all
// live in file systems, and that must not fetch anything, takes the Access
// from [NoAccess].
//
// [AllowURLPrefixes] confines the fetches to the URLs under its prefixes.
// An Access allows URLs only through AllowURLPrefixes or [AllowAnyURL].
// The catalog sits in reg, which does not have an Access. The program
// picked the catalog, so reg fetches each schema that the catalog names.
// The prefixes therefore do not have to list the hosts of those schemas.
//
// A prefix names a host, not an address. A host whose DNS answer points at
// an internal address still receives the request, as in DNS rebinding. A
// program that must keep the fetches off its own network checks each
// address in the Dialer of the client that it gives [WithHTTPClient]. With
// that check, the program can pass [AllowAnyURL] in place of the prefixes.
// A directive then names any URL, as it does in yaml-language-server.
//
// [WithCacheLimit] bounds the number of schemas that the confined registry
// keeps. Without it, documents that name an unbounded number of distinct
// schemas, such as one URL with a new query string each time, grow the
// cache until the program calls [Registry.Purge].
//
// The confined registry holds the file system of a document from
// [go.jacobcolvin.com/niceyaml.WithFS] for as long as it keeps an entry
// from it, as [FileFS] describes. The limit thus bounds those file systems
// too. When a program opens each upload in a file system of its own, such
// as an [*archive/zip.Reader], the confined registry therefore holds a
// bounded number of uploads. Without a limit, it holds every upload whose
// directive named a schema beside it, until the program passes the upload
// to [Registry.Forget]:
//
//	defer reg.Forget(upload)
//
// A release of reg, such as Forget or [Registry.Invalidate], reaches
// untrusted too, as [Registry.Resolve] describes. So a program that
// watches the schema files of its tenants passes each file that changes to
// reg.Invalidate.
//
// [WithLoadLimit] bounds the bytes of each schema document that the
// confined registry reads, [DefaultLoadLimit] by default. A directive that
// names a YAML schema of 10 MiB can cost gigabytes to compile, as the YAML
// Schemas section describes. The example in this section lowers the limit
// to 1 MiB. The registry keeps each schema that it compiles, so the load
// limit and the cache limit together bound the memory of the cache.
//
// The options do not stop the author from turning validation off. A
// directive of "$schema=none" passes its document, and so does a directive
// that names a schema that accepts the document. A program that must check
// every document against a schema of its own omits Directive from the
// resolvers.
//
// The text of a load error names the file or URL that the registry tried,
// such as a path under tenantDir. A server that returns the formatted error
// to the author of the document reveals that path.
// [go.jacobcolvin.com/niceyaml.IsInvalid] reports false for a load error,
// so such a server can distinguish it from a fault of the document and
// return a message of its own.
//
// When every resolver declines a document, the error lists the reason of
// each resolver. A [When] guard gives the description of its matcher, such
// as its file path pattern. A
// [go.jacobcolvin.com/niceyaml/schema/schemastore.Store] quotes the file
// path of the document, whatever name
// [go.jacobcolvin.com/niceyaml.WithName] gives the document.
// [go.jacobcolvin.com/niceyaml.IsInvalid] reports that error, so a server
// that shows the faults of a document to its author shows those reasons
// too. Such a server keeps absolute patterns out of the guards of that
// registry, or words them with
// [go.jacobcolvin.com/niceyaml/matcher.Described]. It ends its resolvers
// with one that names a schema for every document, as reg does, or builds
// its own message for an error that matches [ErrNoMatch].
//
// A server builds the message of a load error from the sentinels that the
// error matches, not from its text:
//
//   - [ErrURLNotAllowed] and [ErrFileNotAllowed] for a schema that the
//     Access or the file system refused. The error of a symbolic link that
//     leads out of the [os.Root] of AllowRoot matches neither, as
//     [AllowRoot] describes.
//   - [ErrAccessNotSet] for a schema that a document named in a registry
//     that the program built without [WithAccess]. The program is at fault
//     for that error, not the document.
//   - [fs.ErrNotExist] for a missing file.
//   - [go.jacobcolvin.com/niceyaml.ErrLimit] for a schema past
//     [WithLoadLimit].
//   - [ErrCompile] for a schema that does not compile.
//
// Each [*FetchError] inside the error names a file or URL that did not
// load, including one that the Access refused. For a URL that the registry
// fetched, it holds the status of the response. The error holds a
// [*LoadError] with the [Ref] of the schema, and [errors.As] finds that
// LoadError. [Ref.Name] names that Ref without the password of a URL, and
// the Ref formats and logs as that name.
package schema
