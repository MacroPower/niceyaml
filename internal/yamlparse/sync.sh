#!/usr/bin/env bash
# Copies go-yaml's parser into this package from a checkout of go-yaml.
#
# Usage: sync.sh /path/to/go-yaml [commit]
#
# The checkout must sit at the commit that go.mod requires, because the copy
# builds on that module for the ast and token packages. The script
# rewrites the package clause and the import path of go-yaml's internal
# errors package. It also ports go-yaml's parser tests and their test data.
# It then applies each diff under patches, in the order of their numbers, and
# it changes nothing else. A diff can change the ported tests too, so the
# script ports them before it applies the diffs. A diff that does not apply
# stops the script.
#
# A directory without a git history serves too, such as the one that go mod
# download fills, when the second argument names its commit. PATCH_OUTPUT
# replaces the --quiet flag of patch. go:vendor:renumber sets it to --verbose
# to read the line where each hunk applies.
#
# To check that the script reproduces this package, run task go:vendor:check.
set -euo pipefail
shopt -s nullglob

up=${1:?usage: sync.sh /path/to/go-yaml [commit]}
commit=${2:-$(git -C "$up" rev-parse HEAD)}
dir=$(cd "$(dirname "$0")" && pwd)
pkg=go.jacobcolvin.com/niceyaml/internal/yamlparse
errs=go.jacobcolvin.com/niceyaml/internal/yamldecode/errors

rewrite() {
	sed -e 's#^package parser$#package yamlparse#' \
		-e "s#\"github.com/goccy/go-yaml/internal/errors\"#\"$errs\"#" \
		"$1"
}

for name in parser.go token.go node.go context.go option.go color.go; do
	rewrite "$up/parser/$name" >"$dir/$name"
done
cp "$up/LICENSE" "$dir/LICENSE"
echo "$commit" >"$dir/UPSTREAM_COMMIT"

mkdir -p "$dir/testdata"
sed -e 's#^package parser_test$#package yamlparse_test#' \
	-e "s#^\t\"github.com/goccy/go-yaml/parser\"\$#\tparser \"$pkg\"#" \
	"$up/parser/parser_test.go" >"$dir/parser_test.go"
cp "$up"/parser/testdata/*.yml "$dir/testdata/"

# A glob puts "100-a.diff" before "11-b.diff", so sort -V orders the diffs
# by their numbers.
while IFS= read -r diff; do
	patch "${PATCH_OUTPUT:---quiet}" --forward --no-backup-if-mismatch -p1 -d "$dir" <"$diff" || {
		echo "sync.sh: ${diff##*/} does not apply" >&2
		exit 1
	}
done < <(printf '%s\n' "$dir"/patches/*.diff | sort -V)
