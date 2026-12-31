#!/usr/bin/env bash
# Merges go-yaml's scanner into this package from a git checkout of go-yaml.
#
# Usage: sync.sh /path/to/go-yaml [commit]
#
# The checkout must sit at the commit that go.mod requires, because the copy
# emits the token values of that module. Its history must hold the commit
# that UPSTREAM_COMMIT names, because the script reads the unchanged copy of
# that commit from it.
#
# The script rewrites each upstream file the same way for both commits. The
# files of the scanner package get the package clause of this package. The
# lexer gets it too, and it calls the Scanner of this package in place of
# the one that it imports. The script then merges three ways. The base is
# the unchanged copy of the commit that UPSTREAM_COMMIT names. One side is
# the copy in this package with its patches. The other side is the
# unchanged copy of the checkout. git merge-file writes the merge over the
# copy, so each patch carries over to the new commit. The script also copies
# LICENSE from the checkout and writes the commit of the checkout to
# UPSTREAM_COMMIT. It exits with status 1 when a merge has a conflict.
#
# When UPSTREAM_COMMIT already names the commit of the checkout, the script
# has nothing to merge. It then writes a Go file only when that file is
# missing, and it still writes LICENSE and UPSTREAM_COMMIT. A directory
# without a git history serves too in that case, such as the one that go mod
# download fills, when the second argument names its commit.
#
# task go:vendor:check runs the script that way. The patches of this package
# are not in diffs, so the task finds only a LICENSE or an UPSTREAM_COMMIT
# that differs, and a missing file.
set -euo pipefail

up=${1:?usage: sync.sh /path/to/go-yaml [commit]}
dir=$(cd "$(dirname "$0")" && pwd)
new=${2:-$(git -C "$up" rev-parse HEAD)}
old=$new
if [[ -f "$dir/UPSTREAM_COMMIT" ]]; then
	old=$(<"$dir/UPSTREAM_COMMIT")
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir "$tmp/base" "$tmp/new"

rewrite() {
	sed -e 's#^package scanner$#package yamlscan#' \
		-e 's#^package lexer$#package yamlscan#' \
		-e '\#^\t"github.com/goccy/go-yaml/scanner"$#d' \
		-e 's#\bscanner\.Scanner\b#Scanner#g'
}

conflicts=0
for path in scanner/scanner.go scanner/context.go scanner/error.go lexer/lexer.go; do
	name=$(basename "$path")
	rewrite <"$up/$path" >"$tmp/new/$name"
	if [[ "$old" == "$new" ]]; then
		cp "$tmp/new/$name" "$tmp/base/$name"
	else
		git -C "$up" show "$old:$path" | rewrite >"$tmp/base/$name"
	fi
	if [[ ! -f "$dir/$name" ]]; then
		cp "$tmp/base/$name" "$dir/$name"
	fi
	if [[ "$old" != "$new" ]] && ! git merge-file -L copy -L "$old" -L "$new" \
		"$dir/$name" "$tmp/base/$name" "$tmp/new/$name"; then
		echo "conflict: $dir/$name" >&2
		conflicts=1
	fi
done

cp "$up/LICENSE" "$dir/LICENSE"
echo "$new" >"$dir/UPSTREAM_COMMIT"
exit "$conflicts"
