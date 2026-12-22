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

### Examples

Each example has a README that describes it and shows a screenshot or a recording of it. Run an example from the root of the repository with `go run`, such as `go run ./examples/printer/basics`.

| Example                                               | Shows                                                                                          |
| ----------------------------------------------------- | ---------------------------------------------------------------------------------------------- |
| [printer/basics](examples/printer/basics)             | Prints a document with syntax highlighting, then two spans of it.                              |
| [printer/annotations](examples/printer/annotations)   | Annotates lines, marks ranges, wraps the view, and draws a gutter of its own.                  |
| [printer/renderer](examples/printer/renderer)         | Renders a view and a diff as HTML without the printer.                                         |
| [printer/viewport](examples/printer/viewport)         | Draws the window of a viewer, scrolls to a match, and maps a click to a path.                  |
| [themes/catalog](examples/themes/catalog)             | Picks a built-in theme and a color profile from flags.                                         |
| [themes/custom](examples/themes/custom)               | Decodes a theme from a YAML file and checks it.                                                |
| [diffs/formats](examples/diffs/formats)               | Prints a diff in full, as hunks, and as plain text.                                            |
| [diffs/review](examples/diffs/review)                 | Diffs one document of a file and carries its validation errors onto the diff.                  |
| [search/finder](examples/search/finder)               | Searches a document and highlights each match.                                                 |
| [search/paths](examples/search/paths)                 | Decodes the value at a path, selects nodes with a wildcard, and finds the path at a position.  |
| [errors/render](examples/errors/render)               | Binds errors to a source and renders them as an excerpt, as plain text, as marks, and as rows. |
| [errors/reports](examples/errors/reports)             | Reports the problems of several files as GitHub workflow commands, JSON lines, and Markdown.   |
| [errors/warnings](examples/errors/warnings)           | Collects the problems that do not fail a decode.                                               |
| [decoding/defaults](examples/decoding/defaults)       | Decodes over the defaults of a type and reports every problem at once.                         |
| [decoding/limits](examples/decoding/limits)           | Caps the size, the depth, and the aliases of uploads that a server does not trust.             |
| [decoding/validators](examples/decoding/validators)   | Checks a document with rules of its own before the decoder reads it.                           |
| [decoding/layers](examples/decoding/layers)           | Merges several files into one document and traces each value to its file.                      |
| [schemas/cafe](examples/schemas/cafe)                 | Generates a JSON schema from Go types and validates a config against it.                       |
| [schemas/registry](examples/schemas/registry)         | Picks the schema of each document of a stream.                                                 |
| [schemas/resolvers](examples/schemas/resolvers)       | Orders the resolvers that pick a schema.                                                       |
| [schemas/untrusted](examples/schemas/untrusted)       | Limits the files and URLs that a `$schema` directive can name.                                 |
| [schemas/deprecations](examples/schemas/deprecations) | Reports the `deprecated` keyword of a schema as warnings.                                      |
| [encoder/comments](examples/encoder/comments)         | Writes a Go value as YAML with comments.                                                       |
| [edits/rewrite](examples/edits/rewrite)               | Edits a file and keeps its comments and formatting.                                            |
| [edits/guards](examples/edits/guards)                 | Shows the checks that keep an edit from damaging a file.                                       |
| [edits/walkthrough](examples/edits/walkthrough)       | Walks a user through the steps of a migration with `yamlmigrate`.                              |
| [manifests/load](examples/manifests/load)             | Loads a directory of manifests into typed Go values.                                           |
| [manifests/migrate](examples/manifests/migrate)       | Plans, diffs, and applies the rewrite of manifests to a new version.                           |
| [manifests/review](examples/manifests/review)         | Asks the user about each edit of a manifest migration.                                         |

### CLI

[cmd/nyaml](cmd/nyaml) is a complete Bubble Tea application that loads, pages, searches, diffs, and validates YAML documents. The recordings of search, revision diffs, themes, and validation under [Features](#features) show it.

```sh
go install go.jacobcolvin.com/niceyaml/cmd/nyaml@latest
```

[goccy/go-yaml]: https://github.com/goccy/go-yaml
[bubbletea]: https://github.com/charmbracelet/bubbletea
[niceyaml.Error]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml#Error
[niceyaml.Node]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml#Node
[niceyaml.Source]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml#Source
[niceyaml/diff]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/diff
[niceyaml/edit]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/edit
[niceyaml/encoder]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/encoder
[niceyaml/finder]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/finder
[niceyaml/line]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/line
[niceyaml/line.View]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/line#View
[niceyaml/input]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/input
[niceyaml/manifest]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/manifest
[niceyaml/printer]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/printer
[niceyaml/style/theme]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/style/theme
[niceyaml/bubbles/yamlviewport]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/bubbles/yamlviewport
[niceyaml/bubbles/yamlmigrate]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/bubbles/yamlmigrate
[niceyaml/fangs]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/fangs
[niceyaml/schema.Schema]: https://pkg.go.dev/go.jacobcolvin.com/niceyaml/schema#Schema
