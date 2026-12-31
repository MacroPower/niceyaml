package main

import (
	"bytes"
	"context"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"
)

const (
	testCommit = "edee2f91616c6d73112a13e7c0dbde72ce938877"

	// The sync.sh of the test package. It copies one file from go-yaml and
	// applies the diffs, with the same arguments and the same call of patch
	// as the scripts of the real packages.
	testSync = `set -euo pipefail
dir=$(cd "$(dirname "$0")" && pwd)
cp "$1/code.txt" "$dir/code.txt"
echo "$2" >"$dir/UPSTREAM_COMMIT"
while IFS= read -r diff; do
	patch "${PATCH_OUTPUT:---quiet}" --forward --no-backup-if-mismatch -p1 -d "$dir" <"$diff" || {
		echo "sync.sh: ${diff##*/} does not apply" >&2
		exit 1
	}
done < <(printf '%s\n' "$dir"/patches/*.diff | sort -V)
`
)

// newRepo writes files, by their path in the package internal/copy, to a new
// repository. The package gets [testSync] and an UPSTREAM_COMMIT that names
// [testCommit]. A file with the text "-" is absent.
func newRepo(t *testing.T, files map[string]string) string {
	t.Helper()

	for _, tool := range []string{"bash", "sort", "patch", "diff"} {
		_, err := exec.LookPath(tool)
		if err != nil {
			t.Skipf("sync.sh needs %s: %v", tool, err)
		}
	}

	root := t.TempDir()
	all := map[string]string{"sync.sh": testSync, "UPSTREAM_COMMIT": testCommit + "\n"}

	maps.Copy(all, files)

	for name, text := range all {
		if text == "-" {
			continue
		}

		path := filepath.Join(root, "internal", "copy", filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
	}

	return root
}

// readRepo returns the text of a file of the package internal/copy.
func readRepo(t *testing.T, root, name string) string {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(root, "internal", "copy", filepath.FromSlash(name)))
	require.NoError(t, err)

	return string(data)
}

// runTool runs the tool on root with a go-yaml whose code.txt holds the
// letters from a to z, one on each line. It returns the report.
func runTool(t *testing.T, root string, args ...string) (string, error) {
	t.Helper()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "code.txt"), []byte(letters()), 0o600))

	var out bytes.Buffer

	err := run(t.Context(), root, args, func(context.Context, string) (upstream, error) {
		return upstream{dir: dir, commit: testCommit}, nil
	}, &out)

	return out.String(), err
}

// letters returns the letters from a to z, one on each line. Each pair of
// old and new in replace changes the text.
func letters(replace ...string) string {
	text := strings.Join(strings.Split("abcdefghijklmnopqrstuvwxyz", ""), "\n") + "\n"

	return strings.NewReplacer(replace...).Replace(text)
}

func TestRun(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		err  error
		args []string
	}{
		"no command":                 {err: errUsage},
		"unknown command":            {args: []string{"sync"}, err: errUsage},
		"renumber without a package": {args: []string{"renumber"}, err: errUsage},
		"unknown package":            {args: []string{"check", "other"}, err: errNoPackage},
		"every package":              {args: []string{"check"}},
		"named package":              {args: []string{"check", "copy"}},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root := newRepo(t, map[string]string{
				"code.txt": letters("b\n", "B\n"),
				"patches/01.diff": stringtest.JoinLF(
					"--- a/code.txt",
					"+++ b/code.txt",
					"@@ -1,3 +1,3 @@",
					" a",
					"-b",
					"+B",
					" c",
					"",
				),
			})

			out, err := runTool(t, root, tc.args...)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Contains(t, out, "sync.sh reproduces the package")
		})
	}
}

func TestRequiredUpstream(t *testing.T) {
	t.Parallel()

	root := filepath.Join("..", "..", "..")

	want, err := os.ReadFile(filepath.Join(root, "internal", "yamldecode", "UPSTREAM_COMMIT"))
	require.NoError(t, err)

	up, err := requiredUpstream(t.Context(), root)
	require.NoError(t, err)
	assert.Equal(t, strings.TrimSpace(string(want)), up.commit)
	assert.FileExists(t, filepath.Join(up.dir, "decode.go"))
}
