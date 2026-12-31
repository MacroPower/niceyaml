# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Commands

```bash
task format    # Format and tidy code, run generators
task lint      # golangci-lint, go mod tidy check, prettier, go:vendor:check
task test      # Run all tests
task check     # Local gate: lint + test (tools on the devbox PATH, no Dagger)
task check:all # Everything CI runs (adds security, GitHub config, and generated bindings via Dagger, and go:build:pinned)

task go:build:pinned # Build bubbles, fangs, and nyaml against the module versions each requires
task go:vendor:check # Check that each sync.sh reproduces its copy of go-yaml
task docs:tapes      # Record the screenshots and GIFs of the examples and of nyaml with vhs
```

Devbox provides all required tools on PATH automatically.

When you run `golangci-lint run --fix` directly, always add `--disable govet`.
The fix of the `fieldalignment` check of govet reorders the fields of a struct
and deletes their comments, and the run then reports `0 issues`. `task format`
passes the flag, so it does not report the findings of govet. When `task lint`
reports `fieldalignment`, reorder the fields by hand and keep their comments.

The workspace builds `bubbles`, `fangs`, and `cmd/nyaml` against the checkout.
Outside the repo, Go builds each against the versions of niceyaml, `bubbles`,
and `fangs` that its `go.mod` requires, and `task go:build:pinned` builds them
that way. When one of them starts to use code newer than a required version,
require a pushed commit that has it. `task --summary go:build:pinned` lists the
commands.

Users install the CLI with `go install`, which refuses a module whose `go.mod`
has a `replace` directive, so `cmd/nyaml/go.mod` must not have one. `go mod
tidy` ignores the workspace. `task lint` therefore fails when the CLI imports a
niceyaml, `bubbles`, or `fangs` package that the required versions lack. Push
the commit that adds the package, then require it in `cmd/nyaml/go.mod`. The
`replace` directives in `bubbles/go.mod` and `fangs/go.mod` keep `go mod tidy`
on the checkout for those two modules.

`internal/yamldecode`, `internal/yamlencode`, `internal/yamlparse`, and
`internal/yamlscan` hold patched copies of go-yaml that the `sync.sh` of each
package writes. In a package with a `patches` directory, `sync.sh` builds each
copied file from go-yaml and the diffs in that directory. When you change a
copied file there, make the same change in the diff that owns the lines, and
correct each later diff that shows them as context. The patches of
`internal/yamlscan` are only in its Go files.

`task go:vendor:check` runs each `sync.sh` on a temporary copy and fails when
the result differs from the package. It does not find a change to the patches
of `internal/yamlscan`. A merge or an edit can leave a wrong line count in a
hunk header. The check then reports a malformed patch, a hunk that `FAILED`, or
a difference. `task go:vendor:renumber PKG=yamldecode` corrects the hunk
headers of that package.

The examples are a module of their own at `examples`, so an example can import
`bubbles` and Bubble Tea, which the library module does not require. Its
`go.mod` replaces niceyaml and `bubbles` with the checkout. Keep the versions
that it requires of the other dependencies equal to those of the root and
`bubbles` modules, because the workspace builds every module against the
highest version that one of them requires.

Each example sits two directories deep, at `examples/<group>/<name>`, and most
groups take the name of the package that their examples show. Each example has
a `README.md` and one or more vhs tapes beside its code. Each tape writes an
image of the same name beside itself, and the README embeds that image. The
tape of an example that prints and exits takes a PNG screenshot, and the tape
of a Bubble Tea example records a GIF. The tapes of the `nyaml` CLI sit in
`cmd/nyaml`.

`task docs:tapes` records every tape, and
`task docs:tapes TAPE=examples/printer/basics/demo.tape` records one. Both run
only on Linux, because vhs does not find the pinned fonts on macOS. The tape
of an example that prints and exits sets `Rows` to the rows of the output plus
two. When the output of such an example changes, set `Rows` again and record
the tape.

GitHub shows README images at most 838 px wide. The tapes of the GIFs
therefore set the font size, the letter spacing, and 98 columns for a width of
1646 px, so a 2x screen draws about one GIF pixel per screen pixel. When a vhs
update changes the width, adjust `LetterSpacing` in every tape and record them
again.

CI runs these same tasks inside the devbox environment via the `ci` Dagger
module (`dagger check dag://ci/<task>`), so local and CI execute identical
commands. Use the devbox tools directly for local work. Only the checks whose
tools are not on the devbox PATH call Dagger locally. The commit-msg hook runs
`commitlint` from devbox.

The `ci` module composes the shared toolchains from github.com/MacroPower/x
(devbox, security, zizmor). The root `dagger.toml` lists them, and `dagger.lock`
pins their commits. Dagger loads the `ci` module from its committed generated
code, so run `dagger generate -y` after every edit of `ci/main.go`, and commit
the result. `task dagger:update VERSION=<tag>` bumps every Dagger version pin.

## Architecture

```bash
task docs # Print all package docs
```

## Code Style

### Go Conventions

- Document all exported items with doc comments.
- Package documentation in `doc.go` files, if multiple files exist.
- Wrap errors with `fmt.Errorf("context: %w", err)`, or `fmt.Errorf("%w: %w", ErrSentinel, err)`.
- Avoid using "failed" or "error" in library error messages.
- Use global error variables for common errors.
- Use constructors with functional options.
- Accept interfaces, return concrete types.

### Code Patterns

- The codebase uses the functional options pattern throughout (e.g., `printer.Option`, `SourceOption`, `ErrorOption`).
- 0-indexed positioning convention for `position.Position` (line and column start at 0).
- Half-open ranges `[Start, End)` for `position.Range`.
- Setting enums are those that a program passes in as an option or setter argument, which a user names in a flag or a file. They implement `String`, `MarshalText`, and `UnmarshalText`. Their text methods return an error that wraps a sentinel such as `ErrUnknownViewMode`, and `UnmarshalText` leaves the receiver unchanged on text that names no constant. Enums that the library only reports implement `String` alone.
- Prefer consistency over performance. Avoid "fast paths" that could lead to unpredictable behavior.

### Documentation

- Use `[Name]` syntax for Go doc links. Use `[*Name]` for pointer types. Do not put a letter directly after the closing bracket, because Go then does not make a link.
- Constructors should always begin: `// NewThing creates a new [Thing].`
- Types with constructors should always note: `// Create instances with [NewThing].`
- Interfaces should note: `// See [Thing] for an implementation.`
- Interfaces should have sensible names: `type Builder interface { Build() Thing } // Builder builds [Thing] values.`
- Functional option types should have a list linking to all functions of that type.
- Functional options should always have a link to their type.
- Package docs should explain concepts and usage patterns. **Do not enumerate exports.**
- Never explain internals in docs that a caller reads, which are package docs, docs of exported symbols, and READMEs. Before you write a sentence there, ask whether a caller or an implementer needs it to use the API correctly. Keep behavior, options, errors, limits, trust rules, and examples.
- Encode each edge case as a row of a table test that calls the public API. Examples are YAML scanning and encoding cases, differences from go-yaml, and precedence rules for rare combinations. When the reason needs prose, put it in a comment on the unexported code that handles the case. Explain an algorithm in a comment on the unexported code that implements it.
- State each rule in one doc, and link to it from the others. The doc of a symbol owns the rule of that symbol. The package doc owns a rule that several symbols share.

**IMPORTANT:** Clear, accurate, natural, and readable language is far more important
than achieving perfect compliance with the above. As an example, do not say
`NewThings creates a new [Thing].` Say `NewThings creates new [Thing] values.` instead.

### Testing

- Use `github.com/stretchr/testify/assert` and `require`.
- Table-driven tests with `map[string]struct{}` format.
- Field names: prefer `want` for expected output, `err` for expected errors.
- For inputs, use clear contextual names (e.g., `before`/`after` for diffs, `line`/`col` for positions).
- Always use `t.Parallel()` in all tests.
- Create test packages (`package foo_test`) testing public API.
- Never test unexported code, whether through an in-package test file or an `export_test.go` hook. Cover it through the public API, and leave a branch no public call reaches untested. Only `package main` tests sit in their own package.
- Name each test file after the source file it tests, so the tests for `foo.go` go in `foo_test.go`.
- A test file name takes one qualifier at most: `foo_bench_test.go` for benchmarks, or a build-constraint suffix such as `foo_unix_test.go`.
- Never name a test file for a topic, as in `helpers_test.go`. Put a shared helper in the test file of the source it exercises.
- Use `require.ErrorIs` for sentinel error checking.
- Use `require.ErrorAs` for error type extraction.
- Use the `yamltest` helpers whenever possible.

### Key Dependencies

- `github.com/goccy/go-yaml`: YAML parsing, AST, tokens, and paths.
- `charm.land/lipgloss/v2`: Terminal styling.
- `charm.land/bubbletea/v2`: Terminal UI framework.
- `charm.land/bubbles/v2`: UI components for Bubble Tea.
- `go.jacobcolvin.com/x/jsonschema`: JSON schema generation from Go types and validation.
