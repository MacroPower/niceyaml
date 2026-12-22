<p align="center">
  <h1 align="center">Nice YAML!</h1>
</p>

<p align="center">
  <a href="https://pkg.go.dev/go.jacobcolvin.com/niceyaml"><img alt="Go Reference" src="https://pkg.go.dev/badge/go.jacobcolvin.com/niceyaml.svg"></a>
  <a href="https://goreportcard.com/report/go.jacobcolvin.com/niceyaml"><img alt="Go Report Card" src="https://goreportcard.com/badge/go.jacobcolvin.com/niceyaml"></a>
  <a href="https://codecov.io/gh/macropower/niceyaml"><img src="https://codecov.io/gh/macropower/niceyaml/graph/badge.svg?token=4TNYTL2WXV"/></a>
  <a href="#installation"><img alt="Latest tag" src="https://img.shields.io/github/v/tag/macropower/niceyaml?label=version&sort=semver"></a>
  <a href="https://github.com/macropower/niceyaml/blob/main/LICENSE"><img alt="License" src="https://img.shields.io/github/license/macropower/niceyaml"></a>
</p>

Package `niceyaml` combines the powers of [go-yaml][goccy/go-yaml], [bubbletea][bubbletea], and more.

It enables **friendly and predictable handling of YAML-compatible documents** in your **CLI** or **TUI** applications, and includes:

- [`line.View`][niceyaml/line.View] **style overlay** and **annotation** system over a [`Source`][niceyaml.Source]
- Pretty [`printer`][niceyaml/printer] with [themes][niceyaml/style/theme]
- Rich [`Error`][niceyaml.Error] display using the above systems
- Source [**diffs**][niceyaml/diff] between revisions of a file
- String [`finder`][niceyaml/finder] for load-once, search-many scenarios
- [`Node`][niceyaml.Node] decoding with validation hooks, and a matching [`encoder`][niceyaml/encoder]
- JSON schema [validation][niceyaml/schema.Schema] with YAML path errors
- Document [`edit`][niceyaml/edit]s that keep comments and formatting, with errors bound at the lines the user wrote
- [`input`][niceyaml/input] discovery of the YAML files in a path, a directory tree, or standard input, with link containment
- [`manifest`][niceyaml/manifest] loading and migration of configuration that declares its `apiVersion` and `kind`, as Kubernetes manifests do
- Bubbles [`yamlviewport`][niceyaml/bubbles/yamlviewport] and [`yamlmigrate`][niceyaml/bubbles/yamlmigrate] for Bubble Tea, in a module of their own
- [`fangs`][niceyaml/fangs] adapters for CLIs built with fang, in a module of their own
- Generic building blocks for your own bubbles

We use a **parse-once**, **style-once** approach. This means your users get a snappy UI, and you get a simple API. There's no need to employ multiple lexers, or perform any ANSI manipulation!

Every part of `niceyaml` shares one **positioning system**. Each position names a line of some content and a column on that line, counted in runes from zero. Slices of a view keep the positions of the whole, so a range from a search or an error applies to a slice as it is. Diffs render new content with rows of their own. The `diff.Result` of each diff maps each row to the line of the revision it shows, and each line of a revision to its row. Its `Changes` method returns each run of changes as the lines it deletes from one revision and inserts into the other.

## Features

### Search

![view](./cmd/nyaml/view.gif)

### Revision Diffs

![revisions](./cmd/nyaml/revisions.gif)

### Themes

![themes](./cmd/nyaml/themes.gif)

### Validation

![validate](./cmd/nyaml/validate.gif)

### Migrations

![migrate](./examples/edits/walkthrough/demo.gif)

## Installation

```sh
go get go.jacobcolvin.com/niceyaml@latest
```

`niceyaml` requires Go 1.27 or later, since `Decode[T]` on `Source` and
`Node` is a generic method, which Go 1.27 introduced.

## Usage

### Core Abstractions

Module `niceyaml` adds a few abstractions on top of [go-yaml][goccy/go-yaml]:

- [`line.Line`][niceyaml/line] - Tokens for a single line of YAML content
- [`line.Lines`][niceyaml/line] - A collection of `Line`s, which never changes after creation
- [`line.View`][niceyaml/line] - One rendering of a `Lines` value, which carries the overlays, annotations, and flags the printer draws
- [`niceyaml.Source`][niceyaml.Source] - A YAML file, which parses into one `Node` per document, decodes, wraps errors, exposes its `Lines`, and returns fresh `View`s over them

Most use cases will only need to interact with `Source`. Its `Lines` method returns the `line.Lines` that the [`finder`][niceyaml/finder] and [`diff`][niceyaml/diff] packages read, and its `View` method returns a fresh `line.View` over them for the [`printer`][niceyaml/printer]. Both packages read a view too, so a search or a diff of one document takes the `View` of its `Node` and reports the lines of the file. Diffs return plain views, since interleaved lines from two revisions are not a YAML document. A program that replaces a scalar on one line can splice the bytes of `Text` at the offsets that `Offset` gives. The [`edit`][niceyaml/edit] package renames keys and sets, moves, and removes values, and it keeps every byte that an edit leaves alone.

These abstractions let you iterate over arbitrary lines of tokens from one or more YAML documents, and they keep the original token details from the lexer. Multi-line and overlapping tokens cause common problems in diffs, partial rendering, and search, and these abstractions solve them.

```mermaid
flowchart LR
    A["Input"]
    subgraph Source
        B["Lexer"] --> C["Parser"]
    end
    A --> Source
    C --> D["Decoder"]
    D --> E["Struct"]
```

### Printer

- [examples/printer/basics](examples/printer/basics)
- [examples/printer/annotations](examples/printer/annotations)
- [examples/printer/renderer](examples/printer/renderer)

A [`line.View`][niceyaml/line.View] carries the notes and marks of one rendering, and the printer decides how they look. The annotations example annotates lines, marks ranges, and prints the same view wrapped to a width and with a gutter of its own.

Views do not depend on the printer. The renderer example writes an HTML renderer from the segments, flags, and annotations of a view. It renders a diff with the same function.

### Themes

- [examples/themes/catalog](examples/themes/catalog)
- [examples/themes/custom](examples/themes/custom)

The catalog example looks up a [theme][niceyaml/style/theme] by name for a `-theme` flag and sets the color profile for a `-color` flag. It also prints with the default styles for the terminal's background, light or dark. The custom example decodes a theme from a YAML file into a [`theme.Palette`][niceyaml/style/theme.Palette], which checks the mode, each color, and each style string. It then builds the theme with `Palette.Theme`.

### Diffs

- [examples/diffs/formats](examples/diffs/formats)
- [examples/diffs/review](examples/diffs/review)

The diffs example prints a diff in full, as hunks, and as plain text for a log. It then lists each run of changes from `Result.Changes` as the lines it deletes and inserts.

The review example diffs one document of a file, so the gutter keeps the line numbers of the file. It sets a line key, so the diff ignores the padding that a formatter removed. It carries the validation errors of each revision onto the diff, prints the hunks around the changes and the errors, and prints the two revisions side by side.

### Finder

- [examples/search/finder](examples/search/finder)

### Paths

- [examples/search/paths](examples/search/paths)

A [`paths.Path`][niceyaml/paths] such as `$.menu.lunch[0].price` names one node of a document, and a path with a wildcard names several. A [`Node`][niceyaml.Node] decodes the value at a path, lists the nodes a path selects, and returns the path at a position.

### Errors

- [examples/errors/render](examples/errors/render)
- [examples/errors/reports](examples/errors/reports)

An [`Error`][niceyaml.Error] names a path and holds no source. The errors example binds such errors to a `Source`. It then renders them as a styled excerpt, as plain text for a log, as marks on the whole document, and as one row per problem.

The reports example checks several files and keeps each error after [`niceyaml.Detach`][niceyaml.Detach] frees its `Source`. At the end, it reports every problem as an excerpt, as GitHub workflow commands, as JSON lines, and as Markdown.

### Warnings

- [examples/errors/warnings](examples/errors/warnings)

[`niceyaml.Warnings`][niceyaml.Warnings] collects the problems that do not fail a decode. The example reports warnings beside errors, turns them into errors for a strict mode, and reads the severity of each problem.

### Decoding

- [examples/decoding/defaults](examples/decoding/defaults)
- [examples/decoding/limits](examples/decoding/limits)

The decoding example starts each value that a document leaves out from the defaults of its type. It also reports every problem of a document at once. The limits example decodes uploads that a server does not trust. It caps the size, depth, and aliases of each upload, and it reads shared anchors from a file that the server ships. It then maps each error to an HTTP status with [`niceyaml.IsInvalid`][niceyaml.IsInvalid].

### Validators

- [examples/decoding/validators](examples/decoding/validators)

A validator checks a document before the decoder reads it. The example rejects an unknown field at decode time. It then runs rules of its own with `MultiValidator`, which reports every failure, and with `ChainValidator`, which stops at the first. One rule checks a single breakfast, and `Each` runs it on every breakfast, so its error names the breakfast that failed.

### Schemas

- [examples/schemas/cafe](examples/schemas/cafe)
- [examples/schemas/registry](examples/schemas/registry)
- [examples/schemas/resolvers](examples/schemas/resolvers)
- [examples/schemas/untrusted](examples/schemas/untrusted)
- [examples/schemas/deprecations](examples/schemas/deprecations)

Types declare their constraints with `jsonschema` struct tags. The `gen` tool from [go.jacobcolvin.com/x/jsonschema](https://pkg.go.dev/go.jacobcolvin.com/x/jsonschema) turns them into [cafe.v1.json](examples/schemas/cafe/cafe.v1.json). Run `go run ./examples/schemas/cafe/demo` to validate a config against that schema and render any failures as source-annotated errors.

`gen` names each property as `encoding/json` names the field. The decoder reads the `yaml` tag, or the `json` tag when a field has no `yaml` tag, and lowercases the Go name when that tag names none. Each field of the example has a `json` tag that names it, so each property matches the key that the decoder reads. The tests of the example call [`schema.CheckFields`][niceyaml/schema.CheckFields], which reports each field where the two disagree. A program that decodes a type whole through `niceyaml.CustomUnmarshaler` or `niceyaml.JSONUnmarshalers` passes the same type rules to `CheckFields`, which then skips that type.

The tests also call [`schema.CheckType`][niceyaml/schema.CheckType] with the schema and the type rules of the program. It reports each property that the schema requires and deprecates, and each default from `niceyaml.TypeDefaults` that a required property keeps from applying.

A [`schema.Registry`][niceyaml/schema.Registry] picks the schema of each document, so one file can hold documents of several kinds. Run `go run ./examples/schemas/registry` to route the documents of a stream by a `$schema` comment or by their `kind` and report the ones that fail.

The resolvers of a registry run in order, and the first one that does not decline picks the schema. The resolvers example puts a directive in the file ahead of a match on its path. When no resolver picks a schema, the error lists the reasons that the resolvers gave. Every registry needs [`schema.WithAccess`][niceyaml/schema.WithAccess] to load the schema that a directive names, because the option states which files and URLs a document can name. The untrusted example validates uploads whose directives name files and URLs that the server must not read. The deprecations example reports the `deprecated` keyword of a schema as a warning beside the violations. It then lists the schema path and the fix of each deprecation.

### Encoder

- [examples/encoder/comments](examples/encoder/comments)

[`encoder.Marshal`][niceyaml/encoder] writes a Go value as YAML. `encoder.Pretty` gives it the layout prettier writes, and `encoder.WithYAMLComments` puts a comment at each YAML path you name. A `Source` reads the result as it reads any document, so the printer highlights it. A `Node` encodes as the value that it decodes to, so `encoder.Marshal(ctx, nodes)` prints the nodes that a path selects, and `to.Set(ctx, from)` copies a value inside an edit. `encoder.WithMarshalers` sets how types you do not own write YAML, such as a `net.IPNet` as CIDR text or a JSON-only Kubernetes type through its `MarshalJSON` method, and `edit.WithMarshalers` and `manifest.WithMarshalers` take the same values.

### Layers

- [examples/decoding/layers](examples/decoding/layers)

[`niceyaml.NewSourceFromLayers`][niceyaml.NewSourceFromLayers] merges several files into one document, such as a base file with the file of one environment over it. The example merges two files and traces each value to the file that set it. It appends a list of one file to the list of the other. It then validates the merged document, overrides a value from the environment, skips a missing optional file, and decodes the result over defaults. The docs of `NewSourceFromLayers` list the merge rules.

### Edits

- [examples/edits/rewrite](examples/edits/rewrite)
- [examples/edits/guards](examples/edits/guards)

[`edit.Doc`][niceyaml/edit.Doc] renames keys, sets, moves, and removes values, and reads and writes the comments of an entry or an item. It keeps every byte that an edit leaves alone. The rewrite example edits a file and validates the result, so each error points at the line that the owner wrote. The guards example shows the checks that keep an edit from damaging a file. When an `Apply` fails, it drops every edit it made. Wildcards skip the protected keys, and only an `Apply` with `edit.WithoutProtection` can change them.

An `edit.Func` names its `Apply` for the user of the program with `edit.Node.SetEditTitle` and `edit.Node.SetEditReason`. Both take what the node reads, so a title can name a value of the file. `edit.Doc.LastApply` returns the record of the last `Apply`: its title and its reason, each place that its path selected, and each call that changed the text, with its kind and its path before and after the `Apply`. Every call that edits takes `edit.WithReason` for a reason of its own.

`edit.Node.Set` replaces a value whole, and it drops the comments inside the old value. `edit.Node.Update` writes a decoded and changed Go value back and rewrites only the text that changed, so the comments inside the value stay.

Edits through an alias or a `<<` merge key change the anchored value, so every alias of that anchor reads the change. `edit.Node.Own` returns the path of the place in the anchored value. It differs from `edit.Node.Path` when the path of the node leads through an alias or a merge key. Edits at a path in the anchored value itself change what every alias reads too, and `Own` equals `Path` there.

The `edit` package edits a subset of YAML and refuses the rest with `edit.ErrUnsupported`, whose detail says what to write instead. The guards example shows such a refusal for the removal of an anchored value that aliases still read. The engine reads and edits a document as niceyaml's decode reads it. That decode reads each `<<` merge key in the order of the YAML merge spec, so an own key of a mapping wins over a merged key, and an earlier source of a merge wins over a later one. The Supported YAML section of the [package documentation][niceyaml/edit] lists the subset.

The error of `edit.New` holds a problem for each instance that it refuses, in the order of the text.

### Manifests

- [examples/manifests/load](examples/manifests/load)
- [examples/manifests/migrate](examples/manifests/migrate)
- [examples/manifests/review](examples/manifests/review)

[`manifest.Registry`][niceyaml/manifest.Registry] declares the kinds of an app once and loads a directory of manifests into typed Go values. The [`input`][niceyaml/input] package names the files to load, and a tool without kinds, such as a linter, reads the same files with `input.Input.Files`. The load example reports every problem of a broken directory in one error. The migrate example reads files of version `v1beta1` as the current Go type, then plans, diffs, and applies the rewrite to `v1`. The review example asks its user about each edit of that rewrite before it plans the write.

### Viewport

- [examples/printer/viewport](examples/printer/viewport)

See [cmd/nyaml](cmd/nyaml) for a complete Bubble Tea application that loads, pages, searches, diffs, and validates YAML documents. Install it with `go install go.jacobcolvin.com/niceyaml/cmd/nyaml@latest`.

[`yamlviewport`][niceyaml/bubbles/yamlviewport] builds on the public API of `niceyaml` alone, so your own bubble has every building block it uses. [`Printer.Render`][niceyaml/printer.Printer.Render] returns the rows of a view with the [`printer.Layout`][niceyaml/printer.Layout] that measures them. The layout maps each position to its row and cell and each cell back to its position. [`printer.Cut`][niceyaml/printer.Cut] cuts a row to a window of those cells. [`Printer.RenderSideBySide`][niceyaml/printer.Printer.RenderSideBySide] returns the same for the two panes of a side-by-side diff.

### Migration Walkthrough

- [examples/edits/walkthrough](examples/edits/walkthrough)
- [examples/manifests/review](examples/manifests/review)

[`yamlmigrate`][niceyaml/bubbles/yamlmigrate] walks a user through the steps of a migration, and the decisions of the user make the plan that the program writes. A program declares each edit one time: a path and an `edit.Func`. The Func gives the edit its title and its reason with `n.SetEditTitle` and `n.SetEditReason`, from what the node reads. `manifest.Migrate` takes an edit for a version of a registry, `yamlmigrate.WithStep` takes one for a single document, and the bubble shows each edit as a step that the user accepts or skips.

The bubble shows the diff of each step with a badge for what the step does. It reads that from `edit.Doc.LastApply`, which records each call that changed the text, so the program does not describe an edit a second time. A note marks what the diff alone does not show, such as the old path of a moved value or the reason that a call gave with `edit.WithReason`. The user can turn single places of a step off, undo a step, and review the diff of each file before the program writes.

A `yamlmigrate.Planner` plans the migration without what the user turned down. The walkthrough example plans a list of steps on one document. The review example plans with a `manifest.Registry` through `manifest.WithSkips`, so each view shows what `manifest.Plan.Apply` writes, and that write stays atomic. A plan without an edit that a document needs fails the checks of a load, and the summary shows the problem before the user confirms. Run `go run ./examples/edits/walkthrough` to migrate a menu file from v1 to v2.

[goccy/go-yaml]: https://github.com/goccy/go-yaml
[lipgloss]: https://github.com/charmbracelet/lipgloss
[bubbletea]: https://github.com/charmbracelet/bubbletea
[go.jacobcolvin.com/x/jsonschema]: https://github.com/MacroPower/x/tree/main/jsonschema
[niceyaml.Detach]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml#Detach
[niceyaml.Error]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml#Error
[niceyaml.IsInvalid]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml#IsInvalid
[niceyaml.NewSourceFromLayers]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml#NewSourceFromLayers
[niceyaml.Node]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml#Node
[niceyaml.Source]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml#Source
[niceyaml.Warnings]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml#Warnings
[niceyaml/diff]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/diff
[niceyaml/edit]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/edit
[niceyaml/edit.Doc]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/edit#Doc
[niceyaml/encoder]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/encoder
[niceyaml/finder]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/finder
[niceyaml/line]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/line
[niceyaml/line.View]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/line#View
[niceyaml/input]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/input
[niceyaml/manifest]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/manifest
[niceyaml/manifest.Registry]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/manifest#Registry
[niceyaml/paths]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/paths
[niceyaml/printer]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/printer
[niceyaml/printer.Cut]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/printer#Cut
[niceyaml/printer.Layout]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/printer#Layout
[niceyaml/printer.Printer.Render]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/printer#Printer.Render
[niceyaml/printer.Printer.RenderSideBySide]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/printer#Printer.RenderSideBySide
[niceyaml/style/theme]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/style/theme
[niceyaml/style/theme.Palette]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/style/theme#Palette
[niceyaml/style/kind.Kind]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/style/kind#Kind
[niceyaml/bubbles/yamlviewport]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/bubbles/yamlviewport
[niceyaml/bubbles/yamlmigrate]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/bubbles/yamlmigrate
[niceyaml/fangs]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/fangs
[niceyaml/schema.CheckFields]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/schema#CheckFields
[niceyaml/schema.CheckType]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/schema#CheckType
[niceyaml/schema.Registry]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/schema#Registry
[niceyaml/schema.Schema]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/schema#Schema
[niceyaml/schema.WithAccess]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/schema#WithAccess
