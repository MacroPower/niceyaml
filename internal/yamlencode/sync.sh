#!/usr/bin/env bash
# Copies go-yaml's encoder into this package from a checkout of go-yaml.
#
# Usage: sync.sh /path/to/go-yaml [commit]
#
# The checkout must sit at the commit that go.mod requires, because the copy
# builds on that module for the ast, printer, and token packages. The script
# rewrites the package clause and the import path of go-yaml's internal
# errors package. From option.go, it takes the encode options alone, from
# the EncodeOption type to OmitZero and the WithComment option. It then
# applies each diff under patches, in the order of their numbers. A diff that
# does not apply stops the script. The script also copies the license of
# go-yaml, and it writes the commit of the checkout to UPSTREAM_COMMIT.
#
# The script ports go-yaml's encoder tests too. The tests that decode YAML
# call go-yaml's own Unmarshal, because the copy does not hold a decoder. The
# port points the parser import of the tests at the parser copy in
# internal/yamlparse. MapItem is an alias of go-yaml's type, so go vet flags
# each MapItem literal without field names. The port names the Key and Value
# fields in those literals of the tests.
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
pkg=go.jacobcolvin.com/niceyaml/internal/yamlencode
parse=go.jacobcolvin.com/niceyaml/internal/yamlparse
errs=go.jacobcolvin.com/niceyaml/internal/yamldecode/errors

rewrite() {
	sed -e 's#^package yaml$#package yamlencode#' \
		-e "s#\"github.com/goccy/go-yaml/internal/errors\"#\"$errs\"#" \
		"$1"
}

rewrite "$up/encode.go" >"$dir/encode.go"
rewrite "$up/struct.go" >"$dir/struct.go"
rewrite "$up/stdlib_quote.go" >"$dir/stdlib_quote.go"
{
	sed -n '1,/^)$/p' "$up/option.go" |
		sed -e 's#^package yaml$#package yamlencode#' -e '/^\t"io"$/d'
	echo
	sed -n '/^\/\/ EncodeOption functional option type/,/^\/\/ CommentPosition type/p' "$up/option.go" | sed '$d'
	sed -n '/^\/\/ WithComment add a comment/,/^}$/p' "$up/option.go"
} >"$dir/option.go"
cp "$up/LICENSE" "$dir/LICENSE"
echo "$commit" >"$dir/UPSTREAM_COMMIT"

# A glob puts "100-a.diff" before "11-b.diff", so sort -V orders the diffs
# by their numbers.
while IFS= read -r diff; do
	patch "${PATCH_OUTPUT:---quiet}" --forward --no-backup-if-mismatch -p1 -d "$dir" <"$diff" || {
		echo "sync.sh: ${diff##*/} does not apply" >&2
		exit 1
	}
done < <(printf '%s\n' "$dir"/patches/*.diff | sort -V)

sed -e 's#^package yaml_test$#package yamlencode_test#' \
	-e "s#^\t\"github.com/goccy/go-yaml\"\$#\tup \"github.com/goccy/go-yaml\"\n\tyaml \"$pkg\"#" \
	-e "s#^\t\"github.com/goccy/go-yaml/parser\"\$#\tparser \"$parse\"#" \
	-e 's#yaml\.Unmarshal(#up.Unmarshal(#g' \
	-e 's#yaml\.MapItem{\("[^"]*"\), \("[^"]*"\)}#yaml.MapItem{Key: \1, Value: \2}#g' \
	-e '/^func (v FastMarshaler) MarshalYAML() /,/^}$/s#^\t\t{\("[^"]*"\), \(.*\)},$#\t\t{Key: \1, Value: \2},#' \
	"$up/encode_test.go" >"$dir/encode_test.go"
