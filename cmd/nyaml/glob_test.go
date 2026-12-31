package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/niceyaml/internal/filepaths"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
)

// makeDir creates the empty directory that elem names under dir, with any
// parent it lacks, and returns the path of the directory.
func makeDir(t *testing.T, dir string, elem ...string) string {
	t.Helper()

	path := filepath.Join(append([]string{dir}, elem...)...)
	require.NoError(t, os.MkdirAll(path, 0o755))

	return path
}

// fixedMTime is the modification time that tests give files whose
// modification times must match.
var fixedMTime = time.Date(2024, 1, 2, 3, 4, 5, 6, time.UTC)

func TestContainsGlobChars(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  bool
	}{
		"asterisk":           {input: "*.yaml", want: true},
		"question mark":      {input: "file?.yaml", want: true},
		"bracket":            {input: "file[0-9].yaml", want: true},
		"multiple globs":     {input: "**/[a-z]*.yaml", want: true},
		"brace alternation":  {input: "{a,b}.yaml", want: true},
		"no glob chars":      {input: "file.yaml", want: false},
		"empty string":       {input: "", want: false},
		"path without globs": {input: "/path/to/file.yaml", want: false},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := containsGlobChars(tc.input)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestExpand(t *testing.T) {
	t.Parallel()

	// Create a temporary directory with test files.
	tmpDir := t.TempDir()

	// Create test files with predictable names for sorting. The files
	// share one size and modification time, so a comparison of those two
	// cannot distinguish them.
	files := []string{"002.yaml", "000.yaml", "001.yaml"}
	for _, name := range files {
		path := yamltest.WriteFile(t, tmpDir, name, "test")
		require.NoError(t, os.Chtimes(path, fixedMTime, fixedMTime))
	}

	// Create a subdirectory with a file for recursive glob testing. Create
	// another subdirectory whose path sorts between the files of its
	// parent directory. A directory walk reports the subdirectory after
	// those files.
	subdir := filepath.Join(tmpDir, "subdir")
	yamltest.WriteFile(t, tmpDir, "subdir/003.yaml", "test")
	yamltest.WriteFile(t, tmpDir, "000dir/x.yaml", "test")

	// Create a file whose name contains a glob metacharacter, and a file
	// that this name matches as a pattern.
	bracketFile := yamltest.WriteFile(t, tmpDir, "cfg[1].txt", "test")
	yamltest.WriteFile(t, tmpDir, "cfg1.txt", "test")

	// Create a directory whose name contains a glob metacharacter.
	bracketDir := makeDir(t, tmpDir, "data[1]")

	// Create a file whose name is not a valid pattern, in a subdirectory
	// that the wildcard cases do not match.
	strayFile := yamltest.WriteFile(t, tmpDir, "stray/report[2024.txt", "test")

	tcs := map[string]struct {
		args      []string
		wantNames []string
		err       error
	}{
		"single file": {
			args:      []string{filepath.Join(tmpDir, "000.yaml")},
			wantNames: []string{"000.yaml"},
		},
		"multiple explicit files keep their order": {
			args:      []string{filepath.Join(tmpDir, "002.yaml"), filepath.Join(tmpDir, "000.yaml")},
			wantNames: []string{"002.yaml", "000.yaml"},
		},
		"repeated file appears once": {
			args:      []string{filepath.Join(tmpDir, "000.yaml"), filepath.Join(tmpDir, "000.yaml")},
			wantNames: []string{"000.yaml"},
		},
		"invalid pattern names an existing file": {
			args:      []string{strayFile},
			wantNames: []string{"report[2024.txt"},
		},
		"literal directory is an error": {
			args: []string{subdir},
			err:  errIsDirectory,
		},
		"overlapping globs name each file once": {
			args:      []string{filepath.Join(tmpDir, "00[01].yaml"), filepath.Join(tmpDir, "*.yaml")},
			wantNames: []string{"000.yaml", "001.yaml", "002.yaml"},
		},
		"explicit file before a glob keeps its place": {
			args:      []string{filepath.Join(tmpDir, "002.yaml"), filepath.Join(tmpDir, "00[01].yaml")},
			wantNames: []string{"002.yaml", "000.yaml", "001.yaml"},
		},
		"glob pattern": {
			args:      []string{filepath.Join(tmpDir, "*.yaml")},
			wantNames: []string{"000.yaml", "001.yaml", "002.yaml"},
		},
		"glob with question mark": {
			args:      []string{filepath.Join(tmpDir, "00?.yaml")},
			wantNames: []string{"000.yaml", "001.yaml", "002.yaml"},
		},
		"glob with bracket": {
			args:      []string{filepath.Join(tmpDir, "00[01].yaml")},
			wantNames: []string{"000.yaml", "001.yaml"},
		},
		"mixed glob and explicit": {
			args:      []string{filepath.Join(tmpDir, "00[01].yaml"), filepath.Join(tmpDir, "002.yaml")},
			wantNames: []string{"000.yaml", "001.yaml", "002.yaml"},
		},
		"recursive glob": {
			args:      []string{tmpDir + "/**/*.yaml"},
			wantNames: []string{"000.yaml", "x.yaml", "001.yaml", "002.yaml", "003.yaml"},
		},
		"wildcard skips directories": {
			args:      []string{filepath.Join(tmpDir, "*")},
			wantNames: []string{"000.yaml", "001.yaml", "002.yaml", "cfg1.txt", "cfg[1].txt"},
		},
		"literal name with metacharacter": {
			// The name also matches cfg1.txt as a pattern, but expandPaths
			// selects the file that the name names.
			args:      []string{bracketFile},
			wantNames: []string{"cfg[1].txt"},
		},
		"glob with brace alternation": {
			args:      []string{filepath.Join(tmpDir, "{000,002}.yaml")},
			wantNames: []string{"000.yaml", "002.yaml"},
		},
		"no matches": {
			args: []string{filepath.Join(tmpDir, "*.json")},
			err:  errNoMatch,
		},
		"no matches among explicit files": {
			args: []string{filepath.Join(tmpDir, "000.yaml"), filepath.Join(tmpDir, "*.json")},
			err:  errNoMatch,
		},
		"only directories match": {
			args: []string{filepath.Join(tmpDir, "sub*")},
			err:  errNoMatch,
		},
		"trailing separator after a wildcard": {
			args: []string{tmpDir + "/*/"},
			err:  errNoMatch,
		},
		"literal directory with metacharacter": {
			args: []string{bracketDir},
			err:  errIsDirectory,
		},
		"nonexistent file passes": {
			// A path without metacharacters that does not name a file
			// joins the list, and the read reports it.
			args:      []string{filepath.Join(tmpDir, "nonexistent.yaml")},
			wantNames: []string{"nonexistent.yaml"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			paths, err := expandPaths(tc.args...)

			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)

				return
			}

			require.NoError(t, err)

			names := make([]string, 0, len(paths))
			for _, path := range paths {
				names = append(names, filepath.Base(path))
			}

			assert.Equal(t, tc.wantNames, names)
		})
	}
}

func TestExpandPathsSymlinks(t *testing.T) {
	t.Parallel()

	// Create a directory structure with symlinks:
	// tmpDir/
	//   sub/
	//     deep/
	//     x.yaml
	//   x.yaml
	//   link.yaml -> sub/x.yaml
	//   dangling.yaml -> missing.yaml
	//   ldir -> sub
	//   deeplink -> sub/deep
	//   cfg1.txt
	//   cfg[1].txt -> missing.txt
	//   only[1].txt -> missing.txt
	tmpDir := t.TempDir()
	subdir := filepath.Join(tmpDir, "sub")
	link := filepath.Join(tmpDir, "link.yaml")
	dangling := filepath.Join(tmpDir, "dangling.yaml")
	throughDir := filepath.Join(tmpDir, "ldir", "x.yaml")

	// Each name reads as a pattern too, and only cfg[1].txt matches
	// another file that way.
	danglingMeta := filepath.Join(tmpDir, "cfg[1].txt")
	danglingMetaAlone := filepath.Join(tmpDir, "only[1].txt")

	// The OS steps up from the directory that deeplink leads to, so this
	// name reaches sub/x.yaml. A call of filepath.Join cleans such a name
	// to x.yaml.
	dotDot := tmpDir + "/deeplink/../x.yaml"

	makeDir(t, subdir, "deep")

	target := yamltest.WriteFile(t, subdir, "x.yaml", "x")
	top := yamltest.WriteFile(t, tmpDir, "x.yaml", "top")

	yamltest.SymlinkOrSkip(t, filepath.Join("sub", "x.yaml"), link)

	require.NoError(t, os.Symlink("missing.yaml", dangling))
	require.NoError(t, os.Symlink("sub", filepath.Join(tmpDir, "ldir")))
	require.NoError(t, os.Symlink(filepath.Join("sub", "deep"), filepath.Join(tmpDir, "deeplink")))
	yamltest.WriteFile(t, tmpDir, "cfg1.txt", "cfg")
	require.NoError(t, os.Symlink("missing.txt", danglingMeta))
	require.NoError(t, os.Symlink("missing.txt", danglingMetaAlone))

	tcs := map[string]struct {
		args []string
		want []string
	}{
		"dangling symlink with metacharacter beside a pattern match": {
			args: []string{danglingMeta},
			want: []string{danglingMeta},
		},
		"dangling symlink with metacharacter and no pattern match": {
			args: []string{danglingMetaAlone},
			want: []string{danglingMetaAlone},
		},
		"dangling symlink in a brace alternative": {
			args: []string{tmpDir + "/{dangling,none}.yaml"},
			want: []string{dangling},
		},
		"recursive glob with symlinked file": {
			args: []string{tmpDir + "/**/*.yaml"},
			want: []string{dangling, link, top},
		},
		"dangling symlink matched by two spellings": {
			args: []string{tmpDir + "/./dangling*", tmpDir + "/dangling*"},
			want: []string{tmpDir + "/./dangling.yaml"},
		},
		"dangling symlink through symlinked directory and directly": {
			args: []string{tmpDir + "/ldir/../dangling.yaml", dangling},
			want: []string{tmpDir + "/ldir/../dangling.yaml"},
		},
		"symlink and target named explicitly": {
			args: []string{link, target},
			want: []string{link},
		},
		"target and symlink named explicitly": {
			args: []string{target, link},
			want: []string{target},
		},
		"file through symlinked directory and directly": {
			args: []string{throughDir, target},
			want: []string{throughDir},
		},
		"dot-dot after a symlinked directory and another file": {
			args: []string{dotDot, top},
			want: []string{dotDot, top},
		},
		"dot-dot after a symlinked directory and the file it reaches": {
			args: []string{dotDot, target},
			want: []string{dotDot},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			paths, err := expandPaths(tc.args...)
			require.NoError(t, err)
			assert.Equal(t, tc.want, paths)
		})
	}
}

func TestFileSet(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		// The second func can change the file named first or create
		// another file. It returns the name to add next.
		second func(t *testing.T, first string) string
		want   bool
	}{
		"same file": {
			second: func(_ *testing.T, first string) string {
				return first
			},
			want: false,
		},
		"same file changed between stats": {
			second: func(t *testing.T, first string) string {
				t.Helper()

				f, err := os.OpenFile(first, os.O_APPEND|os.O_WRONLY, 0)
				require.NoError(t, err)

				_, err = f.WriteString("b: 2\n")
				require.NoError(t, err)
				require.NoError(t, f.Close())

				later := fixedMTime.Add(time.Hour)
				require.NoError(t, os.Chtimes(first, later, later))

				return first
			},
			want: false,
		},
		"other file with the same size and modification time": {
			second: func(t *testing.T, first string) string {
				t.Helper()

				other := yamltest.WriteFile(t, filepath.Dir(first), "b.yaml", "a: 1\n")
				require.NoError(t, os.Chtimes(other, fixedMTime, fixedMTime))

				return other
			},
			want: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			first := yamltest.WriteFile(t, t.TempDir(), "a.yaml", "a: 1\n")
			require.NoError(t, os.Chtimes(first, fixedMTime, fixedMTime))

			var set fileSet

			info, err := os.Stat(first)
			require.NoError(t, err)
			require.True(t, set.add(info))

			info, err = os.Stat(tc.second(t, first))
			require.NoError(t, err)
			assert.Equal(t, tc.want, set.add(info))
		})
	}
}

func TestGlob(t *testing.T) {
	t.Parallel()

	// Create temporary directory structure for testing.
	tmpDir := t.TempDir()

	// Create test directory structure:
	// tmpDir/
	//   a.yaml
	//   b.yml
	//   subdir/
	//     c.yaml
	//     deep/
	//       d.yaml
	//   k8s/
	//     deploy.yaml
	subdir := filepath.Join(tmpDir, "subdir")
	subdirDeep := filepath.Join(subdir, "deep")
	k8sDir := filepath.Join(tmpDir, "k8s")

	yamltest.WriteFiles(t, tmpDir, map[string]string{
		"a.yaml":             "a",
		"b.yml":              "b",
		"subdir/c.yaml":      "c",
		"subdir/deep/d.yaml": "d",
		"k8s/deploy.yaml":    "k8s",
	})

	tcs := map[string]struct {
		pattern   string
		wantFiles []string
		err       error
	}{
		"simple wildcard": {
			pattern:   filepath.Join(tmpDir, "*.yaml"),
			wantFiles: []string{filepath.Join(tmpDir, "a.yaml")},
		},
		"simple wildcard yml": {
			pattern:   filepath.Join(tmpDir, "*.yml"),
			wantFiles: []string{filepath.Join(tmpDir, "b.yml")},
		},
		"recursive yaml": {
			pattern: tmpDir + "/**/*.yaml",
			wantFiles: []string{
				filepath.Join(tmpDir, "a.yaml"),
				filepath.Join(k8sDir, "deploy.yaml"),
				filepath.Join(subdir, "c.yaml"),
				filepath.Join(subdirDeep, "d.yaml"),
			},
		},
		"subdir only": {
			pattern:   subdir + "/*.yaml",
			wantFiles: []string{filepath.Join(subdir, "c.yaml")},
		},
		"subdir recursive": {
			pattern: subdir + "/**/*.yaml",
			wantFiles: []string{
				filepath.Join(subdir, "c.yaml"),
				filepath.Join(subdirDeep, "d.yaml"),
			},
		},
		"k8s specific": {
			pattern:   k8sDir + "/*.yaml",
			wantFiles: []string{filepath.Join(k8sDir, "deploy.yaml")},
		},
		"double star k8s": {
			pattern:   tmpDir + "/**/k8s/*.yaml",
			wantFiles: []string{filepath.Join(k8sDir, "deploy.yaml")},
		},
		"no matches": {
			pattern:   filepath.Join(tmpDir, "*.json"),
			wantFiles: []string{},
		},
		"directories excluded": {
			pattern: filepath.Join(tmpDir, "*"),
			wantFiles: []string{
				filepath.Join(tmpDir, "a.yaml"),
				filepath.Join(tmpDir, "b.yml"),
			},
		},
		"recursive wildcard excludes directories": {
			pattern: tmpDir + "/**",
			wantFiles: []string{
				filepath.Join(tmpDir, "a.yaml"),
				filepath.Join(tmpDir, "b.yml"),
				filepath.Join(k8sDir, "deploy.yaml"),
				filepath.Join(subdir, "c.yaml"),
				filepath.Join(subdirDeep, "d.yaml"),
			},
		},
		"brace alternatives with dot-dot and dot": {
			pattern: subdir + "/{../k8s,.}/*.yaml",
			wantFiles: []string{
				subdir + "/../k8s/deploy.yaml",
				subdir + "/./c.yaml",
			},
		},
		"brace alternative with a leading dot": {
			pattern: tmpDir + "/{./a,k8s/deploy}.yaml",
			wantFiles: []string{
				tmpDir + "/./a.yaml",
				filepath.Join(k8sDir, "deploy.yaml"),
			},
		},
		"separator before the wildcard is not doubled": {
			pattern:   tmpDir + "//*.yaml",
			wantFiles: []string{filepath.Join(tmpDir, "a.yaml")},
		},
		"dot and empty elements after a wildcard": {
			pattern:   tmpDir + "/*//./c.yaml",
			wantFiles: []string{filepath.Join(subdir, "c.yaml")},
		},
		"trailing separator after a wildcard": {
			pattern:   tmpDir + "/*/",
			wantFiles: []string{},
		},
		"trailing separator after a recursive wildcard": {
			pattern:   tmpDir + "/**/",
			wantFiles: []string{},
		},
		"trailing dot after a wildcard": {
			pattern:   tmpDir + "/*/.",
			wantFiles: []string{},
		},
		"trailing separator after a file pattern": {
			pattern:   tmpDir + "/*.yaml/",
			wantFiles: []string{},
		},
		"trailing separator after a brace alternative": {
			pattern:   tmpDir + "/{a.yaml,k8s}/",
			wantFiles: []string{},
		},
		"dot-dot after a wildcard": {
			pattern: tmpDir + "/sub*/../a.yaml",
			err:     errDotDotAfterMeta,
		},
		"braces past the expansion limit": {
			// Doublestar expands such braces again and loses the ".."
			// alternative, so glob rejects the pattern.
			pattern: subdir + "/{../k8s,.}/" + strings.Repeat("{a,b,c,d}", 5) + ".yaml",
			err:     filepaths.ErrBraceLimit,
		},
		"brace alternatives matching one file": {
			pattern:   tmpDir + "/{a,[a]}.yaml",
			wantFiles: []string{filepath.Join(tmpDir, "a.yaml")},
		},
		"relative pattern without a literal part": {
			pattern:   "mai[n].go",
			wantFiles: []string{"main.go"},
		},
		"leading dot element before a wildcard": {
			pattern:   "./mai[n].go",
			wantFiles: []string{filepath.FromSlash("./main.go")},
		},
		"leading dot element before a literal name": {
			pattern:   "./{main,zz}.go",
			wantFiles: []string{filepath.FromSlash("./main.go")},
		},
		"invalid pattern": {
			pattern: "[",
			err:     doublestar.ErrBadPattern,
		},
		"invalid pattern with a trailing separator": {
			pattern: "[/",
			err:     doublestar.ErrBadPattern,
		},
		"invalid pattern with a trailing dot": {
			pattern: "[/.",
			err:     doublestar.ErrBadPattern,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			matches, err := glob(tc.pattern)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.ElementsMatch(t, tc.wantFiles, matches)
		})
	}
}

func TestGlobEscapes(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("a backslash is a separator on Windows")
	}

	// Create a directory structure with names that need escapes:
	// tmpDir/
	//   a,b.yaml
	//   c.yaml
	//   d,e/
	//     x.yaml
	//   b\s/
	//     y.yaml
	tmpDir := t.TempDir()
	commaDir := filepath.Join(tmpDir, "d,e")
	backslashDir := tmpDir + `/b\s`

	yamltest.WriteFiles(t, tmpDir, map[string]string{
		"a,b.yaml":   "a",
		"c.yaml":     "c",
		"d,e/x.yaml": "x",
		`b\s/y.yaml`: "y",
	})

	tcs := map[string]struct {
		pattern   string
		wantFiles []string
	}{
		"escaped comma in a brace alternative": {
			pattern: tmpDir + `/{a\,b,c}.yaml`,
			wantFiles: []string{
				filepath.Join(tmpDir, "a,b.yaml"),
				filepath.Join(tmpDir, "c.yaml"),
			},
		},
		"escaped comma before a wildcard": {
			pattern:   tmpDir + `/d\,e/*.yaml`,
			wantFiles: []string{filepath.Join(commaDir, "x.yaml")},
		},
		"escaped comma in a brace alternative before a wildcard": {
			pattern:   tmpDir + `/{d\,e,zz}/*.yaml`,
			wantFiles: []string{filepath.Join(commaDir, "x.yaml")},
		},
		"escaped backslash before a wildcard": {
			pattern:   tmpDir + `/b\\s/*.yaml`,
			wantFiles: []string{filepath.Join(backslashDir, "y.yaml")},
		},
		"escaped comma in a wildcard element": {
			pattern:   tmpDir + `/a\,b*.yaml`,
			wantFiles: []string{filepath.Join(tmpDir, "a,b.yaml")},
		},
		"escaped metacharacter names no file": {
			pattern:   tmpDir + `/\*.yaml`,
			wantFiles: []string{},
		},
		"escaped trailing separator after a wildcard": {
			pattern:   tmpDir + `/*\/`,
			wantFiles: []string{},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			matches, err := glob(tc.pattern)
			require.NoError(t, err)
			assert.ElementsMatch(t, tc.wantFiles, matches)
		})
	}

	t.Run("expand paths", func(t *testing.T) {
		t.Parallel()

		paths, err := expandPaths(tmpDir + `/d\,e/*.yaml`)
		require.NoError(t, err)
		assert.Equal(t, []string{filepath.Join(commaDir, "x.yaml")}, paths)
	})
}

func TestGlobSymlinks(t *testing.T) {
	t.Parallel()

	// Create a directory structure with symlinks:
	// tmpDir/
	//   sub/
	//     deep/
	//     x.yaml
	//     up -> ..
	//     up2 -> ..
	//   deeplink -> sub/deep
	//   dir.yaml -> sub
	//   file.yaml -> sub/x.yaml
	tmpDir := t.TempDir()
	subdir := filepath.Join(tmpDir, "sub")

	makeDir(t, subdir, "deep")
	yamltest.WriteFile(t, subdir, "x.yaml", "x")

	yamltest.SymlinkOrSkip(t, "..", filepath.Join(subdir, "up"))

	require.NoError(t, os.Symlink("..", filepath.Join(subdir, "up2")))
	require.NoError(t, os.Symlink("sub", filepath.Join(tmpDir, "dir.yaml")))
	require.NoError(t, os.Symlink(filepath.Join("sub", "x.yaml"), filepath.Join(tmpDir, "file.yaml")))
	require.NoError(t, os.Symlink(filepath.Join("sub", "deep"), filepath.Join(tmpDir, "deeplink")))

	tcs := map[string]struct {
		pattern   string
		wantFiles []string
	}{
		"recursive glob skips symlinked directories": {
			pattern: tmpDir + "/**/*.yaml",
			wantFiles: []string{
				filepath.Join(tmpDir, "file.yaml"),
				filepath.Join(subdir, "x.yaml"),
			},
		},
		"wildcard skips symlinked directories": {
			pattern:   filepath.Join(tmpDir, "*.yaml"),
			wantFiles: []string{filepath.Join(tmpDir, "file.yaml")},
		},
		"dot-dot after a symlinked directory": {
			// The OS steps up from the directory that deeplink leads to,
			// so the pattern matches sub/x.yaml rather than file.yaml.
			pattern:   tmpDir + "/deeplink/../*.yaml",
			wantFiles: []string{tmpDir + "/deeplink/../x.yaml"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			matches, err := glob(tc.pattern)
			require.NoError(t, err)
			assert.ElementsMatch(t, tc.wantFiles, matches)
		})
	}
}
