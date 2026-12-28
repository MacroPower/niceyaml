# ci

This directory holds the repository's own CI module, which the root
`dagger.toml` installs as `ci`. It serves only this repository. It
orchestrates the repo's `dagger -> devbox -> task` flow so CI runs the same
commands as `task check:all` runs locally.

## Functions

### Devbox Checks

- `lint`, `build-pinned`, `test`, and `test-integration` (all +check) run the
  matching Taskfile target inside the project's devbox environment through the
  `devbox` toolchain. The module mounts the Go module, Go checksum database,
  Go build, and golangci-lint caches for these runs.
- `build-pinned` runs `task go:build:pinned`, which builds bubbles, fangs, and
  the nyaml CLI against the module versions each requires. It fails until each
  required version is a pushed commit with every package and name the module
  uses. It also fails when `cmd/nyaml/go.mod` has a replace or an exclude
  directive, because `go install` refuses a module that has one.
- `test-coverage` runs the coverage target the same way and returns the
  coverage profile file.
- `lint-renovate` (+check) validates the Renovate configuration with
  renovate-config-validator at a pinned version in a Node container. It is the
  one gate that runs through neither devbox nor a shared toolchain, so Renovate
  can bump its own validator.

Because the gates are Taskfile targets that call local tools, CI runs the same
commands that developers run locally. A local run skips the container for
speed, and CI keeps it for reproducibility.

### Toolchain Checks

These functions compose a sibling toolchain directly rather than running
through devbox, because their tools are not on the devbox PATH.

- `lint-actions` (+check) lints the GitHub Actions workflows for security issues
  by composing the `zizmor` toolchain. It pins `.github/zizmor.yaml` as the
  config path rather than relying on zizmor's auto-discovery.
- `security` (+check) scans source dependencies for known vulnerabilities by
  composing the `security` toolchain (Trivy). `security-source-sarif` is the
  non-gating counterpart. It returns a SARIF file for upload to GitHub Code
  Scanning rather than failing on findings.

Both `security` functions leave out this module, because it never ships.

The commit-msg hook in `.lefthook.yaml` runs `commitlint` from the devbox PATH,
so a commit does not need a Dagger engine.

niceyaml ships as a library, and users `go install` the `nyaml` CLI, so this
module has no release pipeline.

## Layout

- `main.go` defines the `Ci` module (Go module path `dagger/ci`) and the check
  functions.
- The `ci` scope in the root `dagger.toml` lists the toolchains from
  `github.com/MacroPower/x` under `clients`. The `devbox` toolchain runs the
  task checks, the `security` toolchain runs the vulnerability scan, and the
  `zizmor` toolchain lints the Actions workflows. `dagger.lock` pins the commit
  of each toolchain.
- `.gitattributes` lists the generated code. Commit it, because Dagger loads
  the module from it. Run `dagger generate -y` after every edit of `main.go` and
  after every update of a toolchain. The generated code holds doc comments and
  line numbers of `main.go`, so an edit of a comment or an import can make it
  stale. The `generated` job in CI fails when the generated code is stale.
- The code calls the Dagger API through `dagger.io/dagger/core`, and it calls
  each toolchain through its package in `internal/dagger/clients/`. The module
  does not have a global `dag` client.
- The module has no `tests/` submodule.

The Go SDK that `dagger.lock` pins sets the Dagger API version that the module
targets. `task dagger:update VERSION=<tag>` bumps that SDK together with the CLI
version in `.github/workflows` and the Dagger package in `devbox.json`. It also
moves the toolchains to the latest commit of their repository.
