package matcher_test

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/matcher"
)

// matchPath runs m on a document whose file path is filePath.
func matchPath(t *testing.T, m matcher.Matcher, filePath string) bool {
	t.Helper()

	return match(t, m, yamltest.FirstDocumentWithPath(t, "kind: Test", filePath))
}

func TestFilePath(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		pattern  string
		filePath string
		want     bool
	}{
		"exact match":    {pattern: "config.yaml", filePath: "config.yaml", want: true},
		"exact no match": {pattern: "config.yaml", filePath: "settings.yaml", want: false},
		"match in root":  {pattern: "*.yaml", filePath: "config.yaml", want: true},
		"root pattern does not match deep path": {
			pattern:  "*.yaml",
			filePath: "deep/path/config.yaml",
			want:     false,
		},
		"root pattern matches dot slash prefix": {pattern: "*.yaml", filePath: "./config.yaml", want: true},
		"pattern with a dot element": {
			pattern:  "k8s/./*.yaml",
			filePath: "deploy/../k8s/app.yaml",
			want:     true,
		},
		"pattern no match":                 {pattern: "**/*.json", filePath: "config.yaml", want: false},
		"k8s directory match":              {pattern: "**/k8s/*.yaml", filePath: "deploy/k8s/app.yaml", want: true},
		"k8s deep match":                   {pattern: "**/k8s/*.yaml", filePath: "a/b/c/k8s/app.yaml", want: true},
		"k8s no match":                     {pattern: "**/k8s/*.yaml", filePath: "deploy/other/app.yaml", want: false},
		"any yaml file":                    {pattern: "**/*.yaml", filePath: "any/path/file.yaml", want: true},
		"any yaml file in root":            {pattern: "**/*.yaml", filePath: "file.yaml", want: true},
		"parent after double star":         {pattern: "**/../x.yaml", filePath: "../x.yaml", want: true},
		"double star matches no parent":    {pattern: "**/x.yaml", filePath: "../x.yaml", want: false},
		"empty file path":                  {pattern: "**/*.yaml", filePath: "", want: false},
		"empty file path with dot pattern": {pattern: ".", filePath: "", want: false},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, matchPath(t, matcher.MustFilePath(tc.pattern), tc.filePath))
		})
	}
}

func TestFilePath_Describe(t *testing.T) {
	t.Parallel()

	base := t.TempDir()

	tcs := map[string]struct {
		matcher matcher.Matcher
		want    string
	}{
		"relative pattern": {
			matcher: matcher.MustFilePath("configs/*.yaml"),
			want:    `file path matches "configs/*.yaml"`,
		},
		"braces stay as written": {
			matcher: matcher.MustFilePath("menus/*.{yaml,yml}"),
			want:    `file path matches "menus/*.{yaml,yml}"`,
		},
		// The base directory does not appear.
		"base directory": {
			matcher: matcher.MustFilePath("configs/*.yaml", matcher.WithBaseDir(base)),
			want:    `file path matches "configs/*.yaml"`,
		},
		// An absolute pattern names its own directory.
		"absolute pattern": {
			matcher: matcher.MustFilePath("/etc/app/*.yaml"),
			want:    `file path matches "/etc/app/*.yaml"`,
		},
		"pattern with a quote": {
			matcher: matcher.MustFilePath(`a"b/*.yaml`),
			want:    `file path matches "a\"b/*.yaml"`,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := description(t, tc.matcher)
			assert.Equal(t, tc.want, got)
			assert.NotContains(t, got, base)
		})
	}
}

func TestFilePath_InvalidPattern(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		pattern string
	}{
		"bad syntax":         {pattern: "["},
		"parent after star":  {pattern: "configs/*/../x.yaml"},
		"empty":              {pattern: ""},
		"empty brace group":  {pattern: "{}"},
		"empty alternatives": {pattern: "{,}"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := matcher.FilePath(tc.pattern)
			require.ErrorIs(t, err, matcher.ErrInvalidPattern)

			assert.Panics(t, func() {
				matcher.MustFilePath(tc.pattern)
			})
		})
	}
}

func TestFilePath_BaseDir(t *testing.T) {
	t.Parallel()

	// Match compares paths as text, so no path here names a file. The
	// temporary directory gives each a root that is absolute on every
	// platform.
	root := t.TempDir()
	base := filepath.Join(root, "repo")
	globBase := filepath.Join(root, "proj[1]{a,b}")

	// A rooted pattern opens with the volume of the paths it matches,
	// which is empty except on Windows.
	anywhere := filepath.ToSlash(filepath.VolumeName(root)) + "/**/configs/*.yaml"
	other := filepath.ToSlash(filepath.Join(root, "other"))

	tcs := map[string]struct {
		pattern  string
		base     string
		filePath string
		want     bool
	}{
		"relative pattern under the base": {
			pattern:  "configs/*.yaml",
			base:     base,
			filePath: filepath.Join(base, "configs", "app.yaml"),
			want:     true,
		},
		"relative pattern deeper under the base": {
			pattern:  "configs/*.yaml",
			base:     base,
			filePath: filepath.Join(base, "sub", "configs", "app.yaml"),
			want:     false,
		},
		"relative pattern outside the base": {
			pattern:  "configs/*.yaml",
			base:     base,
			filePath: filepath.Join(root, "other", "configs", "app.yaml"),
			want:     false,
		},
		"root pattern in the base": {
			pattern:  "*.yaml",
			base:     base,
			filePath: filepath.Join(base, "app.yaml"),
			want:     true,
		},
		"root pattern below the base": {
			pattern:  "*.yaml",
			base:     base,
			filePath: filepath.Join(base, "configs", "app.yaml"),
			want:     false,
		},
		"star pattern one directory below the base": {
			pattern:  "*/app.yaml",
			base:     base,
			filePath: filepath.Join(base, "configs", "app.yaml"),
			want:     true,
		},
		"star pattern above the base": {
			pattern:  "*/app.yaml",
			base:     base,
			filePath: filepath.Join(root, "app.yaml"),
			want:     false,
		},
		"star pattern beside the base": {
			pattern:  "*/*/app.yaml",
			base:     base,
			filePath: filepath.Join(root, "other", "app.yaml"),
			want:     false,
		},
		"double star in the base": {
			pattern:  "**/*.yaml",
			base:     base,
			filePath: filepath.Join(base, "app.yaml"),
			want:     true,
		},
		"double star deeper under the base": {
			pattern:  "**/configs/*.yaml",
			base:     base,
			filePath: filepath.Join(base, "sub", "configs", "app.yaml"),
			want:     true,
		},
		"double star beside the base": {
			pattern:  "**/configs/*.yaml",
			base:     base,
			filePath: filepath.Join(root, "other", "configs", "app.yaml"),
			want:     false,
		},
		"double star above the base": {
			pattern:  "**/*.yaml",
			base:     base,
			filePath: filepath.Join(root, "app.yaml"),
			want:     false,
		},
		"double star after a parent beside the base": {
			pattern:  "../**/configs/*.yaml",
			base:     base,
			filePath: filepath.Join(root, "other", "configs", "app.yaml"),
			want:     true,
		},
		"double star after a parent above the parent": {
			pattern:  "../**/*.yaml",
			base:     filepath.Join(base, "sub"),
			filePath: filepath.Join(root, "app.yaml"),
			want:     false,
		},
		"rooted double star outside the base": {
			pattern:  anywhere,
			base:     base,
			filePath: filepath.Join(root, "other", "configs", "app.yaml"),
			want:     true,
		},
		"rooted double star under the base": {
			pattern:  anywhere,
			base:     base,
			filePath: filepath.Join(base, "configs", "app.yaml"),
			want:     true,
		},
		"braces match outside the base through the rooted alternative": {
			pattern:  "{" + other + ",configs}/*.yaml",
			base:     base,
			filePath: filepath.Join(root, "other", "app.yaml"),
			want:     true,
		},
		"braces match under the base through the relative alternative": {
			pattern:  "{" + other + ",configs}/*.yaml",
			base:     base,
			filePath: filepath.Join(base, "configs", "app.yaml"),
			want:     true,
		},
		"braces keep the relative alternative under the base": {
			pattern:  "{" + other + ",**/configs}/*.yaml",
			base:     base,
			filePath: filepath.Join(root, "third", "configs", "app.yaml"),
			want:     false,
		},
		"parent pattern beside the base": {
			pattern:  "../shared/*.yaml",
			base:     base,
			filePath: filepath.Join(root, "shared", "app.yaml"),
			want:     true,
		},
		"parent pattern under the base": {
			pattern:  "../shared/*.yaml",
			base:     base,
			filePath: filepath.Join(base, "shared", "app.yaml"),
			want:     false,
		},
		"path with dot elements": {
			pattern:  "configs/*.yaml",
			base:     base,
			filePath: base + "/sub/../configs/./app.yaml",
			want:     true,
		},
		"base with dot elements": {
			pattern:  "configs/*.yaml",
			base:     base + "/sub/..",
			filePath: filepath.Join(base, "configs", "app.yaml"),
			want:     true,
		},
		"base with glob characters": {
			pattern:  "configs/*.yaml",
			base:     globBase,
			filePath: filepath.Join(globBase, "configs", "app.yaml"),
			want:     true,
		},
		"absolute pattern outside the base": {
			pattern:  other + "/*.yaml",
			base:     base,
			filePath: filepath.Join(root, "other", "app.yaml"),
			want:     true,
		},
		"absolute pattern that names another directory": {
			pattern:  other + "/*.yaml",
			base:     base,
			filePath: filepath.Join(base, "app.yaml"),
			want:     false,
		},
		"relative path matches as written": {
			pattern:  "configs/*.yaml",
			base:     base,
			filePath: "configs/app.yaml",
			want:     true,
		},
		"relative path that the pattern does not match": {
			pattern:  "configs/*.yaml",
			base:     base,
			filePath: "other/app.yaml",
			want:     false,
		},
		"relative path matches a double star as written": {
			pattern:  "**/configs/*.yaml",
			base:     base,
			filePath: "sub/configs/app.yaml",
			want:     true,
		},
		"empty file path": {
			pattern:  "*.yaml",
			base:     base,
			filePath: "",
			want:     false,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := matcher.MustFilePath(tc.pattern, matcher.WithBaseDir(tc.base))

			assert.Equal(t, tc.want, matchPath(t, m, tc.filePath))
		})
	}
}

func TestWithBaseDir(t *testing.T) {
	t.Parallel()

	t.Run("the last option wins", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		first, last := filepath.Join(root, "first"), filepath.Join(root, "last")

		m, err := matcher.FilePath("*.yaml", matcher.WithBaseDir(first), matcher.WithBaseDir(last))
		require.NoError(t, err)

		assert.True(t, matchPath(t, m, filepath.Join(last, "app.yaml")))
		assert.False(t, matchPath(t, m, filepath.Join(first, "app.yaml")))
	})

	t.Run("panics on an empty directory", func(t *testing.T) {
		t.Parallel()

		assert.PanicsWithValue(t, "matcher.WithBaseDir: dir is empty", func() {
			matcher.WithBaseDir("")
		})
	})
}

// The base directory is the working directory when FilePath runs, and a
// relative directory from WithBaseDir resolves against it then too. A
// later change of directory does not move either of them. The test changes
// the working directory of the process, so it does not run in parallel.
//
//nolint:paralleltest // The test changes the working directory.
func TestFilePath_WorkingDirectory(t *testing.T) {
	at, after := t.TempDir(), t.TempDir()

	t.Chdir(at)

	matchers := map[string]matcher.Matcher{
		"default base":  matcher.MustFilePath("configs/*.yaml"),
		"relative base": matcher.MustFilePath("*.yaml", matcher.WithBaseDir("configs")),
	}

	t.Chdir(after)

	for name, m := range matchers {
		//nolint:paralleltest // The test changes the working directory.
		t.Run(name, func(t *testing.T) {
			assert.True(t, matchPath(t, m, filepath.Join(at, "configs", "app.yaml")))
			assert.False(t, matchPath(t, m, filepath.Join(after, "configs", "app.yaml")))
		})
	}
}

// A pattern matches a file on disk however the caller spelled its path and
// whatever directory the read ran in. NewSourceFromFile gives the document
// the absolute path of the file. A pattern with another base does not
// match the file, even when it starts with "**". The test changes the
// working directory of the process, so it does not run in parallel.
//
//nolint:paralleltest // The test changes the working directory.
func TestFilePath_FileOnDisk(t *testing.T) {
	root := t.TempDir()
	proj := filepath.Join(root, "proj")
	file := yamltest.WriteFile(t, proj, "configs/app.yaml", "kind: Test\n")

	tcs := map[string]struct {
		// The working directory of the read.
		dir  string
		path string
	}{
		"from the base":                       {dir: proj, path: "configs/app.yaml"},
		"with a dot element":                  {dir: proj, path: "./configs/app.yaml"},
		"absolute":                            {dir: proj, path: file},
		"from the directory of the file":      {dir: filepath.Dir(file), path: "app.yaml"},
		"through the parent of the directory": {dir: filepath.Dir(file), path: "../configs/app.yaml"},
		"from above the base":                 {dir: root, path: "proj/configs/app.yaml"},
	}

	for name, tc := range tcs {
		//nolint:paralleltest // The test changes the working directory.
		t.Run(name, func(t *testing.T) {
			t.Chdir(proj)

			under := matcher.MustFilePath("configs/*.yaml")
			anyDepth := matcher.MustFilePath("**/configs/*.yaml")
			elsewhere := matcher.MustFilePath("other/*.yaml")
			otherBase := matcher.MustFilePath("**/configs/*.yaml", matcher.WithBaseDir(filepath.Join(root, "other")))

			t.Chdir(tc.dir)

			source, err := niceyaml.NewSourceFromFile(tc.path)
			require.NoError(t, err)

			doc := yamltest.Document(t, source)

			assert.True(t, match(t, under, doc))
			assert.True(t, match(t, anyDepth, doc))
			assert.False(t, match(t, elsewhere, doc))
			assert.False(t, match(t, otherBase, doc))
		})
	}
}

// A ".." after a symbolic link gives the file a path with the links of its
// prefix resolved. A base that a link names then does not hold the path,
// and a base with its links resolved does. A base that climbs out of a
// symlinked working directory climbs as the OS does. So it holds the files
// that a path climbing the same way reads. The test changes the working
// directory of the process, so it does not run in parallel.
//
//nolint:paralleltest // The test changes the working directory.
func TestFilePath_DotDotAfterSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows drops a .. element as text before it follows a symlink")
	}

	dir := t.TempDir()
	yamltest.WriteFiles(t, dir, map[string]string{
		"phys/proj/configs/sub/.keep": "",
		"phys/proj/configs/app.yaml":  "kind: Test\n",
		"phys/proj/work/.keep":        "",
	})

	proj := filepath.Join(dir, "proj")
	yamltest.SymlinkOrSkip(t, filepath.Join("phys", "proj"), proj)
	yamltest.SymlinkOrSkip(t, "sub", filepath.Join(dir, "phys", "proj", "configs", "link"))
	yamltest.SymlinkOrSkip(t, filepath.Join("phys", "proj", "work"), filepath.Join(dir, "work"))

	physical, err := filepath.EvalSymlinks(proj)
	require.NoError(t, err)

	tcs := map[string]struct {
		// The working directory of the read.
		dir  string
		path string
		base string
		want bool
	}{
		"dot-dot after a plain directory": {
			dir:  proj,
			path: "configs/sub/../app.yaml",
			base: proj,
			want: true,
		},
		"dot-dot after a link under a base that a link names": {
			dir:  proj,
			path: "configs/link/../app.yaml",
			base: proj,
			want: false,
		},
		"dot-dot after a link under a base with its links resolved": {
			dir:  proj,
			path: "configs/link/../app.yaml",
			base: physical,
			want: true,
		},
		"base and path out of a symlinked working directory": {
			dir:  filepath.Join(dir, "work"),
			path: "../configs/app.yaml",
			base: "..",
			want: true,
		},
	}

	for name, tc := range tcs {
		//nolint:paralleltest // The test changes the working directory.
		t.Run(name, func(t *testing.T) {
			t.Chdir(tc.dir)

			m := matcher.MustFilePath("configs/*.yaml", matcher.WithBaseDir(tc.base))

			// The test builds each path as text, because filepath.Join
			// cleans it.
			source, err := niceyaml.NewSourceFromFile(tc.path)
			require.NoError(t, err)

			assert.Equal(t, tc.want, match(t, m, yamltest.Document(t, source)))
		})
	}
}

// When the working directory of a process no longer exists, a relative
// base does not resolve to an absolute path. A matcher then cannot decide
// whether a relative pattern matches an absolute path. It decides every
// other case as it does with a base. The test removes the working
// directory of the process, so it does not run in parallel.
//
//nolint:paralleltest // The test changes the working directory.
func TestFilePath_NoWorkingDirectory(t *testing.T) {
	base := t.TempDir()
	file := filepath.Join(base, "configs", "app.yaml")

	yamltest.RemoveWorkingDirectory(t)

	// A rooted pattern opens with the volume of the paths it matches,
	// which is empty except on Windows.
	volume := filepath.ToSlash(filepath.VolumeName(base))
	rootedBase := filepath.ToSlash(base)

	tcs := map[string]struct {
		err      error
		pattern  string
		filePath string
		opts     []matcher.FilePathOption
		want     bool
	}{
		"relative pattern and absolute path": {
			pattern:  "configs/*.yaml",
			filePath: file,
			err:      matcher.ErrUnresolvedBase,
		},
		"relative base": {
			pattern:  "*.yaml",
			opts:     []matcher.FilePathOption{matcher.WithBaseDir("configs")},
			filePath: file,
			err:      matcher.ErrUnresolvedBase,
		},
		"absolute base": {
			pattern:  "configs/*.yaml",
			opts:     []matcher.FilePathOption{matcher.WithBaseDir(base)},
			filePath: file,
			want:     true,
		},
		"double star pattern and absolute path": {
			pattern:  "**/configs/*.yaml",
			filePath: file,
			err:      matcher.ErrUnresolvedBase,
		},
		"rooted double star pattern": {
			pattern:  volume + "/**/configs/*.yaml",
			filePath: file,
			want:     true,
		},
		"rooted pattern": {
			pattern:  rootedBase + "/other/*.yaml",
			filePath: file,
			want:     false,
		},
		"braces whose rooted alternative matches": {
			pattern:  "{" + rootedBase + "/configs,other}/*.yaml",
			filePath: file,
			want:     true,
		},
		"braces whose rooted alternative does not match": {
			pattern:  "{" + rootedBase + "/other,configs}/*.yaml",
			filePath: file,
			err:      matcher.ErrUnresolvedBase,
		},
		"double star pattern and relative path": {
			pattern:  "**/configs/*.yaml",
			filePath: "sub/configs/app.yaml",
			want:     true,
		},
		"relative path": {
			pattern:  "configs/*.yaml",
			filePath: "configs/app.yaml",
			want:     true,
		},
		"relative path that the pattern does not match": {
			pattern:  "configs/*.yaml",
			filePath: "other/app.yaml",
			want:     false,
		},
	}

	for name, tc := range tcs {
		//nolint:paralleltest // The test changes the working directory.
		t.Run(name, func(t *testing.T) {
			m, err := matcher.FilePath(tc.pattern, tc.opts...)
			require.NoError(t, err)

			doc := yamltest.FirstDocumentWithPath(t, "kind: Test", tc.filePath)

			got, err := m.Match(t.Context(), doc)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}
