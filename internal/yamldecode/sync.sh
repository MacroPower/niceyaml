#!/usr/bin/env bash
# Copies go-yaml's decoder into this package from a checkout of go-yaml.
#
# Usage: sync.sh /path/to/go-yaml [commit]
#
# The checkout must sit at the commit that go.mod requires, because the copy
# builds on that module for the ast and token packages. The script rewrites the
# package clause and the import paths of go-yaml's internal packages. It points
# the import of go-yaml's parser at the copy in internal/yamlparse, so the
# decoder parses its input with that copy. The script also copies the license
# of go-yaml, and it writes the commit of the checkout to UPSTREAM_COMMIT.
#
# The script ports go-yaml's decoder and fuzz tests too. The ported decoder
# tests use go-yaml's own Marshal and FormatError, and not the encoder copy in
# internal/yamlencode. The printf check of go vet refuses %q for an int, and go
# test runs that check. So two failure messages of the port print an int with
# %v in place of %q.
#
# The script then applies each diff under patches, in the order of their
# numbers. A diff can change the ported tests too, so the script ports them
# before it applies the diffs. A diff that does not apply stops the script.
#
# A directory without a git history serves too, such as the one that go mod
# download fills, when the second argument names its commit. PATCH_OUTPUT
# replaces the --quiet flag of patch. go:vendor:renumber sets it to --verbose
# to read the line where each hunk applies.
#
# To check that the script reproduces this package, run task go:vendor:check.
set -euo pipefail

up=${1:?usage: sync.sh /path/to/go-yaml [commit]}
commit=${2:-$(git -C "$up" rev-parse HEAD)}
dir=$(cd "$(dirname "$0")" && pwd)
pkg=go.jacobcolvin.com/niceyaml/internal/yamldecode
parse=go.jacobcolvin.com/niceyaml/internal/yamlparse

rewrite() {
	sed -e 's#^package yaml$#package yamldecode#' \
		-e "s#\"github.com/goccy/go-yaml/internal/errors\"#\"$pkg/errors\"#" \
		-e "s#\"github.com/goccy/go-yaml/internal/format\"#\"$pkg/format\"#" \
		-e "s#\"github.com/goccy/go-yaml/parser\"#parser \"$parse\"#" \
		"$1"
}

mkdir -p "$dir/format" "$dir/testdata"
rewrite "$up/decode.go" >"$dir/decode.go"
rewrite "$up/context.go" >"$dir/context.go"
rewrite "$up/struct.go" >"$dir/struct.go"
cp "$up/internal/format/format.go" "$dir/format/format.go"
cp "$up/LICENSE" "$dir/LICENSE"
echo "$commit" >"$dir/UPSTREAM_COMMIT"

sed -e 's#^package yaml_test$#package yamldecode_test#' \
	-e "s#^\t\"github.com/goccy/go-yaml\"\$#\tup \"github.com/goccy/go-yaml\"\n\tyaml \"$pkg\"#" \
	-e "s#\"github.com/goccy/go-yaml/internal/errors\"#\"$pkg/errors\"#" \
	-e 's#yaml\.Marshal(#up.Marshal(#g' \
	-e 's#yaml\.FormatError(#up.FormatError(#g' \
	-e '/^func TestUnmarshalablePtrInt(/,/^}/s#but %q is set#but %v is set#' \
	"$up/decode_test.go" >"$dir/decode_test.go"
cp "$up/testdata/anchor.yml" "$dir/testdata/anchor.yml"

sed -e 's#^package yaml_test$#package yamldecode_test#' \
	-e "s#^\t\"github.com/goccy/go-yaml\"\$#\tyaml \"$pkg\"#" \
	"$up/fuzz_test.go" >"$dir/yaml_fuzz_test.go"

# A glob puts "100-a.diff" before "11-b.diff", so sort -V orders the diffs
# by their numbers.
while IFS= read -r diff; do
	patch "${PATCH_OUTPUT:---quiet}" --forward --no-backup-if-mismatch -p1 -d "$dir" <"$diff" || {
		echo "sync.sh: ${diff##*/} does not apply" >&2
		exit 1
	}
done < <(printf '%s\n' "$dir"/patches/*.diff | sort -V)
