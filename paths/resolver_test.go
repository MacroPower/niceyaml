package paths_test

import (
	"cmp"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/internal/yamldecode"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/paths"
	"go.jacobcolvin.com/niceyaml/position"
)

var (
	// A merge key gives the mapping m the key k of base.
	mergedKeyDoc = stringtest.LinesLF(
		"base: &b {k: x}",
		"m:",
		"  <<: *b",
		"  own: 1",
	)

	// Two anchors hold the name x. The merge brings in the entry of base
	// but does not define its anchor again, so the alias under v refers to
	// the x of other.
	mergedAnchorDoc = stringtest.LinesLF(
		"base: &b",
		"  k: &x one",
		"other: &x two",
		"m:",
		"  <<: *b",
		"v: *x",
	)
)

// documentOf returns the first document of input, from a source created
// with opts. A table case that resolves in no document leaves its input
// empty, and documentOf returns a nil document for it.
func documentOf(tb testing.TB, input string, opts ...niceyaml.SourceOption) *ast.DocumentNode {
	tb.Helper()

	if input == "" {
		return nil
	}

	return yamltest.FirstDocument(tb, input, opts...).DocumentAST()
}

// requireAs returns node as a T. The test fails when node is not a T.
func requireAs[T ast.Node](t *testing.T, node ast.Node) T {
	t.Helper()

	got, ok := node.(T)
	require.True(t, ok, "want %T, got %T", *new(T), node)

	return got
}

// requireNoDocument asserts that err reports a document that does not hold
// content to resolve in.
func requireNoDocument(t *testing.T, err error, msgAndArgs ...any) {
	t.Helper()

	require.ErrorIs(t, err, paths.ErrNoDocument, msgAndArgs...)
	require.ErrorIs(t, err, paths.ErrNotFound, msgAndArgs...)
}

func TestResolver_Node(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		path  string
		want  string
	}{
		"plain child": {
			input: stringtest.LinesLF("a:", "  b: x"),
			path:  "$.a.b",
			want:  "x",
		},
		"index": {
			input: "a: [x, y]\n",
			path:  "$.a[1]",
			want:  "y",
		},
		"sequence": {
			input: stringtest.LinesLF("a:", "  b: [1, 2]"),
			path:  "$.a.b",
			want:  "[1, 2]",
		},
		"alias": {
			input: "base: &b {k: x}\nref: *b\n",
			path:  "$.ref.k",
			want:  "x",
		},
		"key a merge brings in": {
			input: mergedKeyDoc,
			path:  "$.m.k",
			want:  "x",
		},
		"last anchor of its name beside a merge of an earlier one": {
			input: stringtest.LinesLF(
				"base: &b",
				"  k: &x one",
				"other: &x two",
				"m:",
				"  <<: *b",
				"  v: *x",
			),
			path: "$.m.v",
			want: "two",
		},
		"last anchor of its name after a merge of an earlier one": {
			input: mergedAnchorDoc,
			path:  "$.v",
			want:  "two",
		},
		"last anchor of its name after a merge of a mapping that holds one of its name": {
			input: stringtest.LinesLF(
				"a: &x {w: 1, c: &x {w: 2}}",
				"e: {<<: *x}",
				"v: *x",
			),
			path: "$.v.w",
			want: "2",
		},
		"last anchor of its name for a merge after a merge of a sequence": {
			input: stringtest.LinesLF(
				"s: &s [&x {k: one}]",
				"other: &x {k: two}",
				"m: {<<: *s}",
				"v: {<<: *x}",
			),
			path: "$.v.k",
			want: "two",
		},
		"last anchor of its name beside a nested merge of an earlier one": {
			input: stringtest.LinesLF(
				"b1: &b1 {k: &x one}",
				"b2: &b2 {<<: *b1}",
				"other: &x two",
				"m:",
				"  <<: *b2",
				"  v: *x",
			),
			path: "$.m.v",
			want: "two",
		},
		"last anchor of its name beside a merge of two earlier ones": {
			input: stringtest.LinesLF(
				"a: &a {k: &x one}",
				"b: &b {k: &x two}",
				"other: &x three",
				"m:",
				"  <<: [*b, *a]",
				"  v: *x",
			),
			path: "$.m.v",
			want: "three",
		},
		"anchor of a later inline merge source": {
			input: stringtest.LinesLF(
				"base: &b {k: &x one}",
				"other: &x two",
				"m:",
				"  <<: [*b, {j: &x three}]",
				"  v: *x",
			),
			path: "$.m.v",
			want: "three",
		},
		"anchor of an inline merge source over an earlier anchor": {
			input: stringtest.LinesLF("a: &m 1", "b: {<<: &m {k: 2}}", "c: *m"),
			path:  "$.c.k",
			want:  "2",
		},
		"anchor of an inline merge source in a sequence over an earlier anchor": {
			input: stringtest.LinesLF(
				"a: &m 1",
				"b: {<<: [&m {k: 2}]}",
				"c: *m",
			),
			path: "$.c.k",
			want: "2",
		},
		"anchor of a block merge source over an earlier anchor": {
			input: stringtest.LinesLF(
				"a: &m 1",
				"b:",
				"  <<: &m",
				"    k: 2",
				"c: *m",
			),
			path: "$.c.k",
			want: "2",
		},
		"anchor of a merge source over the anchor of the mapping that holds it": {
			input: stringtest.LinesLF(
				"a: &m",
				"  <<: &m {k: 2}",
				"  c: *m",
			),
			path: "$.a.c.k",
			want: "2",
		},
		"later anchor over the anchor of an inline merge source": {
			input: stringtest.LinesLF("b: {<<: &m {k: 2}}", "a: &m {k: 1}", "c: *m"),
			path:  "$.c.k",
			want:  "1",
		},
		"last anchor of its name after a merge of the anchor of a merge source": {
			input: stringtest.LinesLF(
				"base: &b {x: {<<: &m {k: 2}}}",
				"a: &m 1",
				"d: {<<: *b}",
				"c: *m",
			),
			path: "$.c",
			want: "1",
		},
		"anchor of an inline merge source with no earlier anchor": {
			input: "b: {<<: &m {k: 2}}\nc: *m\n",
			path:  "$.c.k",
			want:  "2",
		},
		"value alias beside an anchor of an inline merge source": {
			input: stringtest.LinesLF(
				"a: &m {k: 1}",
				"b: {<<: &m {k: 2}}",
				"d: {<<: *m}",
				"c: *m",
			),
			path: "$.c.k",
			want: "2",
		},
		"merge alias to the anchor of an inline merge source": {
			input: stringtest.LinesLF(
				"a: &m {k: 1}",
				"b: {<<: &m {k: 2}}",
				"d: {<<: *m}",
				"c: *m",
			),
			path: "$.d.k",
			want: "2",
		},
		"merge alias in a tagged merge sequence to the anchor of an inline merge source": {
			input: stringtest.LinesLF(
				"a: &m {k: 1}",
				"b: {<<: &m {k: 2}}",
				"d: {<<: !t [*m]}",
			),
			path: "$.d.k",
			want: "2",
		},
		"merge alias in an anchored merge sequence to the anchor of an inline merge source": {
			input: stringtest.LinesLF(
				"a: &m {k: 1}",
				"b: {<<: &m {k: 2}}",
				"d: {<<: &s [*m]}",
			),
			path: "$.d.k",
			want: "2",
		},
		"merge alias to an anchor inside an earlier element of its sequence": {
			input: "m: {<<: [{a: &y {p: one}}, *y]}\n",
			path:  "$.m.p",
			want:  "one",
		},
		"merge alias to an anchor inside an earlier element over one before the merge": {
			input: stringtest.LinesLF(
				"y: &y {p: zero}",
				"m: {<<: [{a: &y {p: one}}, *y]}",
			),
			path: "$.m.p",
			want: "one",
		},
		"merge alias to an anchor inside an element over one of its name on that element": {
			input: "m: {<<: [&y {p: one, a: &y {p: two}}, *y]}\nv: {<<: *y}\n",
			path:  "$.v.p",
			want:  "two",
		},
		"value alias in a merge source before an anchor on a later element": {
			input: stringtest.LinesLF(
				"b: {<<: &y {p: one}}",
				"m: {<<: [{a: *y}, &y {p: two}]}",
			),
			path: "$.m.a.p",
			want: "one",
		},
		"merge alias in a merge source before an anchor on a later element": {
			input: stringtest.LinesLF(
				"y: &y {p: one}",
				"m: {<<: [{a: {<<: *y}}, &y {p: two}]}",
			),
			path: "$.m.a.p",
			want: "one",
		},
		"last anchor of its name beside a merge source that merges itself": {
			// The decoder rejects the merge of a mapping into itself.
			input: stringtest.LinesLF(
				"a: &a {k: &x one, i: {<<: *a}}",
				"other: &x two",
				"m:",
				"  <<: *a",
				"  v: *x",
			),
			path: "$.m.v",
			want: "two",
		},
		"anchor of a sequence that a merge inside it names": {
			// The decoder rejects the merge of *a inside &a, so the merge
			// brings in nothing. *x refers to the &x before it, not to the
			// &x of the mapping after it.
			input: stringtest.LinesLF(
				"x: &x zero",
				"a: &a [{<<: *a, v: *x}, {k: &x one}]",
			),
			path: "$.a[0].v",
			want: "zero",
		},
		"last anchor of its name after a merge source that merges a later one": {
			// No anchor a comes before *a, so the merge under &c brings in
			// nothing. *x refers to the &x before it, not to the &x of a.
			input: stringtest.LinesLF(
				"m:",
				"  <<:",
				"    - &c {<<: *a}",
				"    - &a {b: {<<: *c}, k: &x one}",
				"y: &x two",
				"n:",
				"  <<: *c",
				"  w: *x",
			),
			path: "$.n.w",
			want: "two",
		},
		"last anchor of its name beside a merge source with a merge of an earlier one": {
			input: stringtest.LinesLF(
				"c: &C {x: &N cval}",
				"m:",
				"  <<:",
				"    - <<: *B",
				"    - &B",
				"      <<: *C",
				"n: &N other",
				"v:",
				"  <<: *B",
				"  w: *N",
			),
			path: "$.v.w",
			want: "other",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			node, err := paths.NewResolver(documentOf(t, tc.input)).Node(paths.MustParse(tc.path))
			require.NoError(t, err)
			assert.Equal(t, tc.want, node.String())
		})
	}
}

func TestResolver_NodeFrom(t *testing.T) {
	t.Parallel()

	nested := stringtest.LinesLF("a:", "  b: x")

	tcs := map[string]struct {
		err   error
		input string
		from  string
		path  string
		want  string
	}{
		"child": {
			input: stringtest.LinesLF(
				"a:",
				"  b:",
				"    c: x",
			),
			from: "$.a",
			path: "@.b.c",
			want: "x",
		},
		"index": {
			input: "a: [x, [y, z]]\n",
			from:  "$.a",
			path:  "@[1][0]",
			want:  "y",
		},
		"current path selects the node itself": {
			input: nested,
			from:  "$.a.b",
			path:  "@",
			want:  "x",
		},
		"from a node an alias leads to": {
			input: stringtest.LinesLF("base: &b {k: {v: x}}", "ref: *b"),
			from:  "$.ref",
			path:  "@.k.v",
			want:  "x",
		},
		"key a merge brings in": {
			input: mergedKeyDoc,
			from:  "$.m",
			path:  "@.k",
			want:  "x",
		},
		"from a tagged mapping": {
			input: "a: !!map {b: x}\n",
			from:  "$.a",
			path:  "@.b",
			want:  "x",
		},
		"key of an entry": {
			input: nested,
			from:  "$.a",
			path:  "@.b~",
			want:  "b",
		},
		"leading key does not find the entry of the node": {
			input: nested,
			from:  "$.a.b",
			path:  "@~",
			err:   paths.ErrNotFound,
		},
		"selector after a leading key": {
			input: nested,
			from:  "$.a",
			path:  "@~.b",
			err:   paths.ErrNotFound,
		},
		"unknown alias": {
			input: stringtest.LinesLF("a:", "  b: *nope"),
			from:  "$.a",
			path:  "@.b",
			err:   paths.ErrAlias,
		},
		"missing path": {
			input: nested,
			from:  "$.a",
			path:  "@.c",
			err:   paths.ErrNotFound,
		},
		"absolute path reads from the root": {
			input: stringtest.LinesLF(
				"a:",
				"  b: x",
				"c: y",
			),
			from: "$.a",
			path: "$.c",
			want: "y",
		},
		"absolute path misses where the node holds the key": {
			input: nested,
			from:  "$.a",
			path:  "$.b",
			err:   paths.ErrNotFound,
		},
		"doc selects the root": {
			input: "a: x\n",
			from:  "$.a",
			path:  "$",
			want:  "a: x",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := documentOf(t, tc.input)

			r := paths.NewResolver(doc)
			from, path := paths.MustParse(tc.from), paths.MustParse(tc.path)

			start, err := r.Node(from)
			require.NoError(t, err)

			node, err := r.NodeFrom(start, path)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, node.String())

			joined, err := r.Node(from.Join(path))
			require.NoError(t, err)
			assert.Same(t, joined, node)
		})
	}

	t.Run("nil node", func(t *testing.T) {
		t.Parallel()

		doc := documentOf(t, "a: x\n")

		r := paths.NewResolver(doc)

		for _, path := range []paths.Path{paths.Current(), paths.Current().Child("a"), paths.Current().Key()} {
			_, err := r.NodeFrom(nil, path)
			require.ErrorIs(t, err, paths.ErrNotFound, path.String())
		}

		// A `$` path reads from the root, so a nil node does not matter.
		node, err := r.NodeFrom(nil, paths.Doc().Child("a"))
		require.NoError(t, err)
		assert.Equal(t, "x", node.String())
	})

	t.Run("joined path selects the key that a leading key misses", func(t *testing.T) {
		t.Parallel()

		r := paths.NewResolver(documentOf(t, "a:\n  b: x\n"))
		from := paths.Doc().Child("a", "b")

		start, err := r.Node(from)
		require.NoError(t, err)

		// NodeFrom gets the value without its entry.
		_, err = r.NodeFrom(start, paths.Current().Key())
		require.ErrorIs(t, err, paths.ErrNotFound)

		key, err := r.Node(from.Join(paths.Current().Key()))
		require.NoError(t, err)
		assert.Equal(t, "b", key.String())
	})
}

func TestResolver_MatchesFrom(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		err   error
		input string
		from  string
		path  string
		// The position of the alias that err names.
		at   position.Position
		want []string
	}{
		"entries": {
			input: "a: {b: 1, c: 2}\n",
			from:  "$.a",
			path:  "@.*",
			want:  []string{"@.b=1", "@.c=2"},
		},
		"items": {
			input: "a: [x, y]\n",
			from:  "$.a",
			path:  "@[*]",
			want:  []string{"@[0]=x", "@[1]=y"},
		},
		"every node below": {
			input: "a: {b: {c: 1}}\nd: 2\n",
			from:  "$.a",
			path:  "@..*",
			want:  []string{"@.b={c: 1}", "@.b.c=1"},
		},
		"from a node an alias leads to": {
			input: stringtest.LinesLF("base: &b {k: [1]}", "ref: *b"),
			from:  "$.ref",
			path:  "@.k[*]",
			want:  []string{"@.k[0]=1"},
		},
		"entries a merge brings in": {
			input: mergedKeyDoc,
			from:  "$.m",
			path:  "@.*",
			want:  []string{"@.k=x", "@.own=1"},
		},
		"leading key selects nothing": {
			input: "a: {b: 1}\n",
			from:  "$.a",
			path:  "@~",
		},
		"keys of the entries below": {
			input: "a: {b: [x], c: {d: 1}}\n",
			from:  "$.a",
			path:  "@..*~",
			want:  []string{"@.b~=b", "@.c~=c", "@.c.d~=d"},
		},
		"current path selects the node itself": {
			input: "a: [x]\n",
			from:  "$.a",
			path:  "@",
			want:  []string{"@=[x]"},
		},
		"nothing below a converting tag": {
			input: "p: !!str &k {a: 1}\n",
			from:  "$.p",
			path:  "@..*",
		},
		"absolute path reads from the root": {
			input: "a: {b: x}\nc: [y]\n",
			from:  "$.a",
			path:  "$.c[*]",
			want:  []string{"$.c[0]=y"},
		},
		"unknown alias": {
			// The error carries the alias.
			input: stringtest.LinesLF("a:", "  b: *nope"),
			from:  "$.a",
			path:  "@.*",
			err:   paths.ErrAnchorMissing,
			at:    position.Position{Line: 1, Col: 5},
		},
		"alias inside its own anchor on the way": {
			input: "a: &x {b: *x, c: 1}\n",
			from:  "$.a",
			path:  "@.b.z",
			err:   paths.ErrAliasCycle,
			at:    position.Position{Line: 0, Col: 10},
		},
		"wildcard at an alias inside its own anchor": {
			// The decoder reads the alias as null, and a wildcard selects
			// nothing there.
			input: "a: &x {b: *x, c: 1}\n",
			from:  "$.a.b",
			path:  "@.*",
		},
		"recursive wildcard at an alias of an anchor on an alias inside it": {
			input: stringtest.LinesLF("a: {k: &x !t *x}", "b: *x"),
			from:  "$.b",
			path:  "@..*",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := paths.NewResolver(documentOf(t, tc.input))
			from, path := paths.MustParse(tc.from), paths.MustParse(tc.path)

			start, err := r.Node(from)
			require.NoError(t, err)

			matches, err := r.MatchesFrom(start, path)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				assert.Equal(t, tc.at, aliasPosition(t, err))

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, matchValues(matches))

			// The path of each match, joined to the path of the start,
			// selects the node of the match.
			for _, m := range matches {
				node, err := r.Node(from.Join(m.Path))
				require.NoError(t, err)
				assert.Same(t, m.Node, node)
			}
		})
	}

	t.Run("nil node", func(t *testing.T) {
		t.Parallel()

		r := paths.NewResolver(documentOf(t, "a: [x]\n"))

		matches, err := r.MatchesFrom(nil, paths.Current().ChildAll())
		require.NoError(t, err)
		assert.Empty(t, matches)

		// A `$` path reads from the root, so a nil node does not matter.
		matches, err = r.MatchesFrom(nil, paths.Doc().Child("a").IndexAll())
		require.NoError(t, err)
		assert.Equal(t, []string{"$.a[0]=x"}, matchValues(matches))
	})
}

func TestResolver_Wildcard(t *testing.T) {
	t.Parallel()

	// Node, NodeFrom, and Token take only a path without a wildcard, which
	// needs Nodes. NodeFrom reads the `@` form of the path from the root.
	tcs := map[string]struct {
		input string
		path  string
	}{
		"sequence wildcard":  {input: "a: [x, y]\n", path: "$.a[*]"},
		"mapping wildcard":   {input: "a: {x: 1}\n", path: "$.a.*"},
		"recursive wildcard": {input: "a: {x: 1}\n", path: "$.a..*"},
		"recursive name":     {input: "a: [x, y]\n", path: "$..a"},
		"key of every entry": {input: "a: {x: 1}\n", path: "$.a.*~"},
		"key of every node":  {input: "a: {x: 1}\n", path: "$..*~"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := paths.NewResolver(documentOf(t, tc.input))
			path := paths.MustParse(tc.path)
			assert.True(t, path.HasWildcard())

			_, err := r.Node(path)
			require.ErrorIs(t, err, paths.ErrWildcard)

			_, err = r.Token(path)
			require.ErrorIs(t, err, paths.ErrWildcard)

			root, err := r.Node(paths.Doc())
			require.NoError(t, err)

			current := paths.MustParse("@" + tc.path[1:])
			assert.True(t, current.HasWildcard())

			_, err = r.NodeFrom(root, current)
			require.ErrorIs(t, err, paths.ErrWildcard)

			// Node and Token need a current node for an `@` path before
			// they look at its selectors.
			_, err = r.Node(current)
			require.ErrorIs(t, err, paths.ErrNoCurrentNode)
			require.NotErrorIs(t, err, paths.ErrWildcard)

			_, err = r.Token(current)
			require.ErrorIs(t, err, paths.ErrNoCurrentNode)
			require.NotErrorIs(t, err, paths.ErrWildcard)
		})
	}
}

func TestResolver_NoCurrentNode(t *testing.T) {
	t.Parallel()

	// The root holds name too, so a resolve of the `@` path from the root
	// finds a node.
	input := stringtest.LinesLF(
		"name: root",
		"spec:",
		"  containers:",
		"    - name: web",
		"    - name: db",
	)

	tcs := map[string]struct {
		path string
	}{
		"current node":        {path: "@"},
		"name":                {path: "@.name"},
		"key":                 {path: "@.name~"},
		"index":               {path: "@.spec.containers[0]"},
		"missing name":        {path: "@.missing"},
		"sequence wildcard":   {path: "@.spec.containers[*]"},
		"recursive name":      {path: "@..name"},
		"key of every entry":  {path: "@.*~"},
		"name below an index": {path: "@.spec.containers[1].name"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := paths.NewResolver(documentOf(t, input))
			path := paths.MustParse(tc.path)
			want := "resolve " + tc.path + ": @ path needs a current node"

			// Each method that starts at the root rejects the `@` path,
			// rather than read it from the root or report it missing.
			_, err := r.Node(path)
			require.EqualError(t, err, want)
			require.ErrorIs(t, err, paths.ErrNoCurrentNode)
			require.NotErrorIs(t, err, paths.ErrNotFound)

			_, err = r.Token(path)
			require.EqualError(t, err, want)
			require.ErrorIs(t, err, paths.ErrNoCurrentNode)

			_, err = r.Nodes(path)
			require.EqualError(t, err, want)
			require.ErrorIs(t, err, paths.ErrNoCurrentNode)

			_, err = r.Matches(path)
			require.EqualError(t, err, want)
			require.ErrorIs(t, err, paths.ErrNoCurrentNode)

			near, ok := r.Nearest(path)
			assert.False(t, ok)
			assert.Equal(t, paths.Path{}, near)

			// Doc joined with the path reads it from the root.
			_, err = r.Matches(paths.Doc().Join(path))
			require.NoError(t, err)
		})
	}

	t.Run("no document", func(t *testing.T) {
		t.Parallel()

		r := paths.NewResolver(nil)

		// The `@` path lacks a current node whatever the document holds.
		current := paths.Current().Child("name")

		_, err := r.Node(current)
		require.ErrorIs(t, err, paths.ErrNoCurrentNode)
		require.NotErrorIs(t, err, paths.ErrNoDocument)

		_, err = r.Token(current)
		require.ErrorIs(t, err, paths.ErrNoCurrentNode)
		require.NotErrorIs(t, err, paths.ErrNoDocument)

		_, err = r.Nodes(current)
		require.ErrorIs(t, err, paths.ErrNoCurrentNode)
		require.NotErrorIs(t, err, paths.ErrNoDocument)

		_, err = r.Matches(current)
		require.ErrorIs(t, err, paths.ErrNoCurrentNode)
		require.NotErrorIs(t, err, paths.ErrNoDocument)

		// The `$` path reports the missing document.
		root := paths.Doc().Child("name")

		_, err = r.Node(root)
		require.ErrorIs(t, err, paths.ErrNoDocument)
		require.NotErrorIs(t, err, paths.ErrNoCurrentNode)

		_, err = r.Token(root)
		require.ErrorIs(t, err, paths.ErrNoDocument)

		_, err = r.Nodes(root)
		require.ErrorIs(t, err, paths.ErrNoDocument)

		_, err = r.Matches(root)
		require.ErrorIs(t, err, paths.ErrNoDocument)
	})

	t.Run("doc joined with a path", func(t *testing.T) {
		t.Parallel()

		r := paths.NewResolver(documentOf(t, input))

		tk, err := r.Token(paths.Doc().Join(paths.Current().Child("name")))
		require.NoError(t, err)
		assert.Equal(t, "root", tk.Value)

		// The join leaves a `$` path as it is.
		tk, err = r.Token(paths.Doc().Join(paths.Doc().Child("spec", "containers").Index(0).Child("name")))
		require.NoError(t, err)
		assert.Equal(t, "web", tk.Value)
	})

	t.Run("path of a match from a node", func(t *testing.T) {
		t.Parallel()

		r := paths.NewResolver(documentOf(t, input))
		specPath := paths.Doc().Child("spec")

		spec, err := r.Node(specPath)
		require.NoError(t, err)

		matches, err := r.MatchesFrom(spec, paths.Current().Child("containers").IndexAll().Child("name"))
		require.NoError(t, err)
		require.Len(t, matches, 2)
		assertPathText(t, matches[0].Path, "@.containers[0].name")

		// The path of the match reads from spec, which the Resolver does
		// not have.
		_, err = r.Token(matches[0].Path)
		require.ErrorIs(t, err, paths.ErrNoCurrentNode)

		// Joined with the path of spec, it reads from the root.
		tk, err := r.Token(specPath.Join(matches[0].Path))
		require.NoError(t, err)
		assert.Equal(t, "web", tk.Value)
	})
}

func TestResolver_Nearest(t *testing.T) {
	t.Parallel()

	// Most cases look up a path in one of these two documents.
	server := stringtest.LinesLF("server:", "  port: 81")
	servers := stringtest.LinesLF(
		"servers:",
		"  web:",
		"    port: 80",
	)

	tcs := map[string]struct {
		input string
		path  string
		// The path of the nearest node the document holds, or "" when the
		// path does not miss a node below one.
		want string
	}{
		"key a mapping leaves out": {
			input: server,
			path:  "$.server.name",
			want:  "$.server",
		},
		"key the root leaves out": {
			input: server,
			path:  "$.name",
			want:  "$",
		},
		"key an element of a sequence leaves out": {
			input: stringtest.LinesLF(
				"servers:",
				"  - port: 80",
				"    name: a",
				"  - port: 81",
			),
			path: "$.servers[1].name",
			want: "$.servers[1]",
		},
		"several names below the mapping": {
			input: server,
			path:  "$.server.tls.cert.file",
			want:  "$.server",
		},
		"null stands where a mapping would": {
			input: "server:\n",
			path:  "$.server.name",
			want:  "$.server",
		},
		"explicit null": {
			input: "server: ~\n",
			path:  "$.server.name",
			want:  "$.server",
		},
		"empty flow mapping": {
			input: "{}\n",
			path:  "$.name",
			want:  "$",
		},
		"mapping behind an alias": {
			input: stringtest.LinesLF("base: &b {port: 81}", "server: *b"),
			path:  "$.server.name",
			want:  "$.server",
		},
		"mapping behind a tag": {
			input: "server: !srv {port: 81}\n",
			path:  "$.server.name",
			want:  "$.server",
		},
		"mapping a merge key fills": {
			input: stringtest.LinesLF(
				"base: &b {port: 81}",
				"server:",
				"  <<: *b",
			),
			path: "$.server.name",
			want: "$.server",
		},
		"path that resolves": {
			input: server,
			path:  "$.server.port",
		},
		"key a merge brings in": {
			input: stringtest.LinesLF(
				"base: &b {port: 81}",
				"server:",
				"  <<: *b",
			),
			path: "$.server.port",
		},
		"root": {
			input: server,
			path:  "$",
		},
		"name in a scalar": {
			input: "server: hello\n",
			path:  "$.server.name",
			want:  "$.server",
		},
		"name in a sequence": {
			input: "servers: [a, b]\n",
			path:  "$.servers.name",
			want:  "$.servers",
		},
		"index past the end": {
			input: "servers: [a, b]\n",
			path:  "$.servers[5]",
			want:  "$.servers",
		},
		"index in a mapping": {
			input: server,
			path:  "$.server[0]",
			want:  "$.server",
		},
		"index in the root scalar": {
			input: "hello\n",
			path:  "$[0]",
			want:  "$",
		},
		"name below an index past the end": {
			input: stringtest.LinesLF("servers:", "  - port: 80"),
			path:  "$.servers[5].name",
			want:  "$.servers",
		},
		"index below the missing key": {
			input: server,
			path:  "$.server.names[0]",
			want:  "$.server",
		},
		"index below a key the root leaves out": {
			input: server,
			path:  "$.missing[0]",
			want:  "$",
		},
		"key selector on the missing key": {
			input: server,
			path:  "$.server.name~",
			want:  "$.server",
		},
		"key selector on an element before the missing key": {
			input: stringtest.LinesLF("servers:", "  - port: 80"),
			path:  "$.servers[0]~.name",
			want:  "$.servers[0]",
		},
		"key selector on the root before the missing key": {
			input: server,
			path:  "$~.name",
			want:  "$",
		},
		"key selector on an element that is an alias that does not resolve": {
			input: "servers: [*nope]\n",
			path:  "$.servers[0]~.name",
			want:  "$.servers[0]",
		},
		"key selector on a root that is an alias that does not resolve": {
			input: "*nope\n",
			path:  "$~.name",
			want:  "$",
		},
		"key selector on an element": {
			input: stringtest.LinesLF("servers:", "  - port: 80"),
			path:  "$.servers[0]~",
		},
		"key selector on the root": {
			input: server,
			path:  "$~",
		},
		"wildcard": {
			input: stringtest.LinesLF("servers:", "  - port: 80"),
			path:  "$.servers[*].name",
		},
		"mapping wildcard": {
			input: servers,
			path:  "$.servers.*.name",
		},
		"mapping wildcard before the missing key": {
			input: servers,
			path:  "$.*.web.name",
		},
		"recursive wildcard before the missing key": {
			input: servers,
			path:  "$..*.name",
		},
		"recursive selector": {
			input: server,
			path:  "$..name",
		},
		"alias that does not resolve": {
			input: "server: *nope\n",
			path:  "$.server.name",
		},
		"document with no content": {
			input: "# only a comment\n",
			path:  "$.name",
		},
		"null document": {
			input: "---\n",
			path:  "$.name",
		},
		"nil document": {path: "$.name"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := paths.NewResolver(documentOf(t, tc.input))
			path := paths.MustParse(tc.path)

			got, ok := r.Nearest(path)
			assert.Equal(t, tc.want != "", ok)

			if !ok {
				assert.Equal(t, paths.Path{}, got)

				return
			}

			assertPathText(t, got, tc.want)

			// The nearest node has a token and the path below it does not
			// resolve.
			_, err := r.Token(got)
			require.NoError(t, err)

			_, err = r.Node(path)
			require.ErrorIs(t, err, paths.ErrNotFound)

			rest, ok := path.CutPrefix(got)
			require.True(t, ok)
			assert.Positive(t, rest.Len())

			// The resolver does not have a current node for an `@` path.
			fromCurrent, ok := r.Nearest(paths.MustParse("@" + tc.path[1:]))
			assert.False(t, ok)
			assert.Equal(t, paths.Path{}, fromCurrent)
		})
	}
}

func TestResolver_SeveralPaths(t *testing.T) {
	t.Parallel()

	// One Resolver resolves every path, including one it resolved before,
	// to the node, token, matches, and error that a Resolver made for that
	// path alone finds.
	doc := documentOf(t, stringtest.Input(`
		base: &base
		  name: shared
		items: [a, b]
		spec:
		  name: x
		ref: *base
		mixed:
		  <<: *base
		  extra: 1
		lit: {? &lt "<<" : 1}
		both:
		  *lt : {name: real}
		  <<: {name: merged}
		bad: *nope
	`))
	r := paths.NewResolver(doc)

	for _, expr := range []string{
		"$.spec.name",
		"$.items[1]",
		"$.ref.name",
		"$.mixed.name",
		"$.mixed.extra",
		"$.both.name",
		"$.both..name",
		"$.both.'<<'.name",
		"$.bad",
		"$.items[*]",
		"$..name",
		"$.mixed~",
		"$.spec.missing",
		"$.spec.name",
	} {
		p := paths.MustParse(expr)

		wantNode, wantErr := paths.NewResolver(doc).Node(p)
		gotNode, err := r.Node(p)

		if assertSameError(t, wantErr, err, expr) {
			assert.Same(t, wantNode, gotNode, expr)
		}

		wantToken, wantErr := paths.NewResolver(doc).Token(p)
		gotToken, err := r.Token(p)

		if assertSameError(t, wantErr, err, expr) {
			assert.Same(t, wantToken, gotToken, expr)
		}

		wantMatches, wantErr := paths.NewResolver(doc).Matches(p)
		gotMatches, err := r.Matches(p)

		if assertSameError(t, wantErr, err, expr) {
			require.Len(t, gotMatches, len(wantMatches), expr)

			for i, want := range wantMatches {
				assert.Same(t, want.Node, gotMatches[i].Node, expr)
				assert.Equal(t, want.Path, gotMatches[i].Path, expr)
			}
		}
	}
}

func TestResolver_ConcurrentUse(t *testing.T) {
	t.Parallel()

	// Several goroutines look up keys in the same mappings through one
	// Resolver, as the Nodes of one document do. Each finds the node that
	// a Resolver made for that path alone finds.
	input := "base: &base {shared: 1}\n" + yamltest.GenerateLines(50, "k%[1]d: {<<: *base, own: %[1]d}")
	doc := documentOf(t, input)

	want := map[string]ast.Node{}

	for i := range 50 {
		for _, name := range []string{"own", "shared"} {
			p := paths.Doc().Child(fmt.Sprintf("k%d", i), name)

			node, err := paths.NewResolver(doc).Node(p)
			require.NoError(t, err)

			want[p.String()] = node
		}
	}

	r := paths.NewResolver(doc)

	var wg sync.WaitGroup

	for range 8 {
		wg.Go(func() {
			for expr, node := range want {
				got, err := r.Node(paths.MustParse(expr))
				if assert.NoError(t, err, expr) {
					assert.Same(t, node, got, expr)
				}
			}
		})
	}

	wg.Wait()
}

// assertSameError asserts that err has the text of wantErr, or that both
// are nil. It reports whether both are nil, so the caller compares the
// results.
func assertSameError(t *testing.T, wantErr, err error, expr string) bool {
	t.Helper()

	if wantErr != nil {
		require.EqualError(t, err, wantErr.Error(), expr)

		return false
	}

	require.NoError(t, err, expr)

	return true
}

// writeMergeChain writes the mappings b1 and up to sb, each on a line of
// its own after indent. So the chain holds b0 and as many as links in all.
// Each bN merges the two mappings before it, and b1 merges b0 and the
// alias other.
func writeMergeChain(sb *strings.Builder, indent string, links int, other string) {
	fmt.Fprintf(sb, "%sb1: &b1 {<<: [*b0, %s]}\n", indent, other)

	for i := 2; i < links; i++ {
		fmt.Fprintf(sb, "%sb%d: &b%d {<<: [*b%d, *b%d]}\n", indent, i, i, i-1, i-2)
	}
}

// openMerges returns a document whose mapping m merges the mapping a.
// Mapping a holds the mapping c and the mappings b0 and up, as many as
// links. Mapping c merges a, and b0 merges c and holds the anchor x. The
// chain of merges that [writeMergeChain] writes follows b0. The merge of a
// in c and the merges of c thus lie inside a.
func openMerges(links int) string {
	var sb strings.Builder

	sb.WriteString(stringtest.LinesLF(
		"m:",
		"  <<:",
		"    - &a",
		"      c: &c {<<: *a}",
		"      b0: &b0 {<<: *c, k: &x one}",
	))

	writeMergeChain(&sb, "      ", links, "*c")

	return sb.String()
}

// pendingMerges returns a document whose mapping m merges the mappings b0
// and up, as many as links, then the mappings c and d. Mappings b0 and b1
// name c under a merge key, and c names d there. Mappings c and d stand
// after the aliases that name them, so those aliases do not have an anchor.
// The chain of merges that [writeMergeChain] writes follows b0. Mapping d
// holds the anchor x, and v refers to x after m.
func pendingMerges(links int) string {
	var sb strings.Builder

	sb.WriteString(stringtest.LinesLF(
		"other: &x two",
		"m:",
		"  <<:",
		"    - b0: &b0 {<<: *c}",
	))

	writeMergeChain(&sb, "      ", links, "*c")

	sb.WriteString(stringtest.LinesLF(
		"    - &c {<<: *d}",
		"    - &d {k: &x one}",
		"v: *x",
	))

	return sb.String()
}

// siblingMerges returns a document whose mapping m merges the mappings a0
// and up, as many as count. Each aN names every other mapping of the
// sequence under a merge key. Only the aliases of the mappings before aN
// have an anchor. The anchor x comes before m, and v refers to it after m.
func siblingMerges(count int) string {
	elements := make([]string, 0, count)

	for i := range count {
		aliases := make([]string, 0, count-1)

		for j := range count {
			if j != i {
				aliases = append(aliases, fmt.Sprintf("*a%d", j))
			}
		}

		elements = append(elements, fmt.Sprintf("&a%d {k%d: s, <<: [%s]}", i, i, strings.Join(aliases, ", ")))
	}

	return stringtest.LinesLF(
		"x: &x one",
		"m: {<<: ["+strings.Join(elements, ", ")+"]}",
		"v: *x",
	)
}

func TestResolver_NestedMerges(t *testing.T) {
	t.Parallel()

	// The mappings l0 through l39, where each later one merges the one
	// before it four times.
	var repeated strings.Builder

	repeated.WriteString(stringtest.LinesLF("other: &x two", "l0: &l0 {k: &x one}"))

	for i := 1; i < 40; i++ {
		fmt.Fprintf(&repeated, "l%d: &l%d {<<: [*l%d, *l%d, *l%d, *l%d]}\n", i, i, i-1, i-1, i-1, i-1)
	}

	repeated.WriteString("v: *x\n")

	// The mappings of a sequence under &c, where each one merges *c and
	// thus every mapping of the sequence.
	selfMerges := stringtest.LinesLF(
		"x: &x one",
		"c: &c ["+strings.TrimSuffix(strings.Repeat("{k: s, <<: *c}, ", 60), ", ")+"]",
		"v: *x",
	)

	// The alias at each path refers to the anchor &x one.
	tcs := map[string]struct {
		input string
		path  paths.Path
	}{
		// Reading each mapping again at every merge takes 4^39 reads.
		"merges of one mapping": {
			input: repeated.String(),
			path:  paths.Doc().Child("v"),
		},
		// The merge of *a in c and the merges of *c lie inside a. Reading
		// each mapping again at every merge takes about 1.6^60 reads.
		"merges inside an open anchor": {
			input: openMerges(60) + "      v: *x\n",
			path:  paths.Doc().Child("m", "v"),
		},
		// The alias *c comes before its anchor. Each bN from b2 merges the
		// two mappings before it. Reading each mapping again at every merge
		// takes about 1.6^60 reads.
		"merges beside an alias without an anchor before it": {
			input: pendingMerges(60),
			path:  paths.Doc().Child("v"),
		},
		// Reading the merges of each mapping in each order of the mappings
		// takes 60 factorial reads.
		"merges of the sequence that holds them": {
			input: selfMerges,
			path:  paths.Doc().Child("v"),
		},
		// Each mapping of the sequence merges every mapping before it.
		// Reading each mapping again at every merge takes about 2^60 reads.
		"merges of every earlier mapping of the sequence": {
			input: siblingMerges(60),
			path:  paths.Doc().Child("v"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := documentOf(t, tc.input)
			nodes := make(chan ast.Node, 1)

			go func() {
				node, err := paths.NewResolver(doc).Node(tc.path)
				assert.NoError(t, err)

				nodes <- node
			}()

			select {
			case node := <-nodes:
				require.NotNil(t, node)
				assert.Equal(t, "one", node.String())

			case <-time.After(10 * time.Second):
				require.FailNow(t, "binding the aliases did not return within 10s")
			}
		})
	}
}

// valueOfV returns the value of the entry v in the mapping at the root of
// doc, as the parser left it. So an alias there is still an alias.
func valueOfV(t *testing.T, doc *ast.DocumentNode) ast.Node {
	t.Helper()

	mapping := requireAs[*ast.MappingNode](t, doc.Body)

	var value ast.Node

	for _, entry := range mapping.Values {
		if entry.Key.GetToken().Value == "v" {
			value = entry.Value
		}
	}

	require.NotNil(t, value, "no entry v")

	return value
}

func TestResolver_Deref(t *testing.T) {
	t.Parallel()

	// Each case dereferences the value of the entry v.
	tcs := map[string]struct {
		input string
		want  string
		err   error
	}{
		"alias": {
			input: "a: &a {k: x}\nv: *a\n",
			want:  "{k: x}",
		},
		"last anchor of its name": {
			input: stringtest.LinesLF("a: &a one", "b: &a two", "v: *a"),
			want:  "two",
		},
		"last anchor of its name after a merge of an earlier one": {
			input: mergedAnchorDoc,
			want:  "two",
		},
		"anchor": {
			input: "v: &a {k: x}\n",
			want:  "{k: x}",
		},
		"tag on the content of the anchor": {
			input: "a: &a !!str 0x10\nv: *a\n",
			want:  "!!str 0x10",
		},
		"no alias": {
			input: "v: {k: x}\n",
			want:  "{k: x}",
		},
		"tagged alias": {
			input: "a: &a {k: x}\nv: !t *a\n",
			want:  "!t *a",
		},
		"alias with no anchor before it": {
			input: "v: *a\na: &a x\n",
			err:   paths.ErrAlias,
		},
		"tagged alias with no anchor before it": {
			input: "v: !t *a\na: &a x\n",
			err:   paths.ErrAlias,
		},
		"alias to a tagged alias with no anchor before it": {
			input: stringtest.LinesLF("a: &a !t *b", "v: *a", "b: &b x"),
			err:   paths.ErrAlias,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := documentOf(t, tc.input)

			got, err := paths.NewResolver(doc).Deref(valueOfV(t, doc))
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, got.String())
		})
	}

	t.Run("alias that leads back to itself", func(t *testing.T) {
		t.Parallel()

		// The parser never puts an alias right under an anchor, but a tree
		// built by hand might, and the alias then refers to itself.
		name := &ast.StringNode{Token: &token.Token{Value: "a"}, Value: "a"}
		alias := &ast.AliasNode{Value: name}
		doc := &ast.DocumentNode{Body: &ast.AnchorNode{Name: name, Value: alias}}

		_, err := paths.NewResolver(doc).Deref(alias)
		require.ErrorIs(t, err, paths.ErrAlias)
	})

	t.Run("nil content", func(t *testing.T) {
		t.Parallel()

		// A tree built by hand might hold a typed nil where the parser
		// always puts a node. The alias here refers to an anchor over one.
		anchorName := &ast.StringNode{Token: &token.Token{Value: "a"}, Value: "a"}
		alias := &ast.AliasNode{Value: anchorName}
		doc := &ast.DocumentNode{Body: &ast.SequenceNode{
			BaseNode: &ast.BaseNode{},
			Values: []ast.Node{
				&ast.AnchorNode{Name: anchorName, Value: (*ast.MappingNode)(nil)},
				alias,
			},
		}}

		tcs := map[string]struct {
			doc  *ast.DocumentNode
			node ast.Node
		}{
			"nil node":                {node: nil},
			"typed nil":               {node: (*ast.StringNode)(nil)},
			"anchor over a typed nil": {node: &ast.AnchorNode{Value: (*ast.MappingNode)(nil)}},
			"alias to an anchor over a typed nil": {
				doc:  doc,
				node: alias,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				got, err := paths.NewResolver(tc.doc).Deref(tc.node)
				require.NoError(t, err)

				// Compare against an untyped nil, because assert.Nil also
				// accepts a typed nil.
				assert.Equal(t, ast.Node(nil), got)
			})
		}
	})
}

func TestResolver_Content(t *testing.T) {
	t.Parallel()

	// Each case reads the content of the value of the entry v.
	tcs := map[string]struct {
		input string
		// The text of the content.
		want string
		// The type of the content.
		wantType ast.Node
		err      error
	}{
		"mapping": {
			input:    "v: {k: x}\n",
			want:     "{k: x}",
			wantType: &ast.MappingNode{},
		},
		"empty mapping": {
			input:    "v: {}\n",
			want:     "{}",
			wantType: &ast.MappingNode{},
		},
		"empty sequence": {
			input:    "v: []\n",
			want:     "[]",
			wantType: &ast.SequenceNode{},
		},
		"alias of a mapping": {
			input:    "a: &a {k: x}\nv: *a\n",
			want:     "{k: x}",
			wantType: &ast.MappingNode{},
		},
		"local tag on an alias of a mapping": {
			input:    "a: &a {k: x}\nv: !t *a\n",
			want:     "{k: x}",
			wantType: &ast.MappingNode{},
		},
		"local tag on an alias of a tagged alias": {
			input:    stringtest.LinesLF("a: &a [x]", "b: &b !t *a", "v: !u *b"),
			want:     "[x]",
			wantType: &ast.SequenceNode{},
		},
		"map tag on a mapping": {
			input:    "v: !!map {k: x}\n",
			want:     "{k: x}",
			wantType: &ast.MappingNode{},
		},
		"string tag on an alias of a mapping": {
			input:    "a: &a {k: x}\nv: !!str *a\n",
			want:     "!!str *a",
			wantType: &ast.TagNode{},
		},
		"null tag on an alias of a sequence": {
			input:    "a: &a [x]\nv: !!null *a\n",
			want:     "!!null *a",
			wantType: &ast.TagNode{},
		},
		"string tag before the anchor of a mapping": {
			input:    "v: !!str &a {k: x}\n",
			want:     "!!str &a {k: x}",
			wantType: &ast.TagNode{},
		},
		"anchor over a string tag on an alias of a mapping": {
			input:    "a: &a {k: x}\nv: &b !!str *a\n",
			want:     "!!str *a",
			wantType: &ast.TagNode{},
		},
		"string tag on a scalar": {
			input:    "v: !!str 5\n",
			want:     "5",
			wantType: &ast.IntegerNode{},
		},
		"int tag on a quoted scalar": {
			input:    "v: !!int \"3\"\n",
			want:     `"3"`,
			wantType: &ast.StringNode{},
		},
		"local tag on an alias of a scalar": {
			input:    "a: &a x\nv: !t *a\n",
			want:     "x",
			wantType: &ast.StringNode{},
		},
		"alias with no anchor before it": {
			input: "v: *a\na: &a {k: x}\n",
			err:   paths.ErrAlias,
		},
		"string tag on an alias with no anchor before it": {
			input: "v: !!str *a\na: &a {k: x}\n",
			err:   paths.ErrAlias,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := documentOf(t, tc.input)
			r := paths.NewResolver(doc)

			got, err := r.Content(valueOfV(t, doc))
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, got.String())
			assert.IsType(t, tc.wantType, got)

			// A wildcard selects one node for each entry or item of a
			// mapping or sequence result, and nothing below any other
			// result.
			v := paths.Doc().Child("v")

			entries, err := r.Nodes(v.ChildAll())
			require.NoError(t, err)

			items, err := r.Nodes(v.IndexAll())
			require.NoError(t, err)

			wantEntries, wantItems := 0, 0

			switch c := got.(type) {
			case *ast.MappingNode:
				wantEntries = len(c.Values)
			case *ast.SequenceNode:
				wantItems = len(c.Values)
			}

			assert.Len(t, entries, wantEntries)
			assert.Len(t, items, wantItems)
		})
	}

	t.Run("alias that reads a reference document", func(t *testing.T) {
		t.Parallel()

		refs := paths.WithReferenceAnchors(func(string) (ast.Node, bool) {
			return &ast.MappingNode{BaseNode: &ast.BaseNode{}}, true
		})

		for _, input := range []string{"v: *ref\n", "v: !!str *ref\n"} {
			doc := documentOf(t, input)

			_, err := paths.NewResolver(doc, refs).Content(valueOfV(t, doc))
			require.ErrorIs(t, err, paths.ErrReferenceAlias, input)
		}
	})

	t.Run("nil node", func(t *testing.T) {
		t.Parallel()

		got, err := paths.NewResolver(nil).Content(nil)
		require.NoError(t, err)

		// Compare against an untyped nil, because assert.Nil also accepts
		// a typed nil.
		assert.Equal(t, ast.Node(nil), got)
	})
}

func TestResolver_KeyName(t *testing.T) {
	t.Parallel()

	// Each case names the key of the first entry of the mapping at $.m. A
	// child selector with that name selects the value v, or the value the
	// case sets.
	tcs := map[string]struct {
		input string
		want  string
		value string
		ok    bool
	}{
		"plain": {
			input: "m: {k: v}\n",
			want:  "k",
			ok:    true,
		},
		"hexadecimal int": {
			input: "m: {0x10: v}\n",
			want:  "0x10",
			ok:    true,
		},
		"quoted empty": {
			input: stringtest.LinesLF(`m: {"": v}`),
			want:  "",
			ok:    true,
		},
		"block scalar": {
			input: stringtest.LinesLF(
				"m:",
				"  ? |-",
				"    k",
				"  : v",
			),
			want: "k",
			ok:   true,
		},
		"anchor and tag": {
			input: stringtest.LinesLF("m:", "  &a !!str k: v"),
			want:  "k",
			ok:    true,
		},
		"alias": {
			input: stringtest.LinesLF(
				"base: &k n",
				"m:",
				"  *k : v",
			),
			want: "n",
			ok:   true,
		},
		"tagged alias": {
			input: stringtest.LinesLF(
				"base: &k 0x10",
				"m:",
				"  !!int *k : v",
			),
			want: "0x10",
			ok:   true,
		},
		"alias to a tagged alias": {
			input: stringtest.LinesLF(
				"base: &k 0x10",
				"b: &j !!int *k",
				"m:",
				"  *j : v",
			),
			want: "0x10",
			ok:   true,
		},
		"alias with no anchor before it": {input: stringtest.LinesLF(
			"m:",
			"  *k : v",
			"base: &k n",
		)},
		"key a later merge key brings in": {
			// The key of the mapping wins over the merge, so the selector
			// selects the value of the mapping.
			input: stringtest.LinesLF(
				"m:",
				"  k: own",
				"  <<: {k: merged}",
			),
			want:  "k",
			ok:    true,
			value: "own",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := documentOf(t, tc.input)

			r := paths.NewResolver(doc)
			m := paths.Doc().Child("m")

			node, err := r.Node(m)
			require.NoError(t, err)

			mapping := requireAs[*ast.MappingNode](t, node)
			require.NotEmpty(t, mapping.Values)

			got, ok := r.KeyName(mapping.Values[0].Key)
			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.want, got)

			if !tc.ok {
				return
			}

			value, err := r.Node(m.Child(got))
			require.NoError(t, err)
			assert.Equal(t, cmp.Or(tc.value, "v"), value.String())
		})
	}

	// The parser rejects a sequence or mapping key, but a tree built by
	// hand might hold one.
	handBuilt := map[string]ast.Node{
		"nil":               nil,
		"typed nil":         (*ast.StringNode)(nil),
		"sequence":          &ast.SequenceNode{BaseNode: &ast.BaseNode{}},
		"explicit sequence": &ast.MappingKeyNode{Value: &ast.SequenceNode{BaseNode: &ast.BaseNode{}}},
		"mapping":           &ast.MappingNode{BaseNode: &ast.BaseNode{}},
	}

	for name, key := range handBuilt {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, ok := paths.NewResolver(nil).KeyName(key)
			assert.False(t, ok)
			assert.Empty(t, got)
		})
	}
}

func TestResolver_Entry(t *testing.T) {
	t.Parallel()

	// Each case reads the entry name selects in the mapping at $.m, and
	// names the entry by the text of its value.
	tcs := map[string]struct {
		input string
		name  string
		opts  []niceyaml.SourceOption
		want  string
		err   error
	}{
		"own key": {
			input: "m: {x: 1}\n",
			name:  "x",
			want:  "1",
		},
		"merged key": {
			input: "a: &a {x: 1}\nm: {<<: *a}\n",
			name:  "x",
			want:  "1",
		},
		"own key after the merge key": {
			input: "m: {<<: {x: 1}, x: 2}\n",
			name:  "x",
			want:  "2",
		},
		"merge key after the own key": {
			input: "m: {x: 1, <<: {x: 2}}\n",
			name:  "x",
			want:  "1",
		},
		"earlier source of one merge key": {
			input: "m: {<<: [{x: 1}, {x: 2}]}\n",
			name:  "x",
			want:  "1",
		},
		"earlier merge key": {
			input: "m: {<<: {x: 1}, <<: {x: 2}}\n",
			name:  "x",
			opts:  []niceyaml.SourceOption{niceyaml.WithAllowDuplicateKeys(true)},
			want:  "1",
		},
		"alias key": {
			input: stringtest.LinesLF(
				"k: &k x",
				"m:",
				"  *k : 1",
			),
			name: "x",
			want: "1",
		},
		"key text rather than member name": {
			input: "m: {0x10: 1}\n",
			name:  "0x10",
			want:  "1",
		},
		"member name of a respelled key": {
			input: "m: {0x10: 1}\n",
			name:  "16",
			err:   paths.ErrNotFound,
		},
		"missing name": {
			input: "m: {x: 1}\n",
			name:  "y",
			err:   paths.ErrNotFound,
		},
		"not a mapping": {
			input: "m: [x]\n",
			name:  "x",
			err:   paths.ErrNotFound,
		},
		"unknown alias in a merge key": {
			input: "m: {<<: *nope}\n",
			name:  "x",
			err:   paths.ErrAlias,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := documentOf(t, tc.input, tc.opts...)

			r := paths.NewResolver(doc)
			m := paths.MustParse("$.m")

			node, err := r.Node(m)
			require.NoError(t, err)

			got, err := r.Entry(node, tc.name)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				assert.Nil(t, got)

				return
			}

			require.NoError(t, err)

			entry := requireAs[*ast.MappingValueNode](t, got)
			assert.Equal(t, tc.want, entry.Value.String())

			// A child selector with the name selects the value of the
			// entry.
			value, err := r.Node(m.Child(tc.name))
			require.NoError(t, err)
			assert.Same(t, entry.Value, value)
		})
	}
}

func TestEntryFinder_Entry(t *testing.T) {
	t.Parallel()

	// Each document is that of [yamltest.WideMerge] with the key last
	// after the merge key of the mapping m. A lookup of each key before
	// the merge key reads its whole list. A lookup of last does not read
	// any merge key.
	tcs := map[string]struct {
		err  error
		keys int
	}{
		"few merge sources": {keys: 10},
		"many merge sources": {
			keys: 2000,
			err:  paths.ErrExcessiveMerging,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := documentOf(t, yamltest.WideMerge(tc.keys)+"  last: x\n")

			r := paths.NewResolver(doc)

			m, err := r.Node(paths.MustParse("$.m"))
			require.NoError(t, err)

			finder := r.EntryFinder()

			// The lookups share one limit, so no lookup of these keys
			// finds its entry after the one that passes the limit.
			found := 0

			for i := range tc.keys {
				entry, err := finder.Entry(m, fmt.Sprintf("%#x", 0x1000+i))
				if err != nil {
					require.ErrorIs(t, err, tc.err)
					assert.Nil(t, entry)

					continue
				}

				require.Equal(t, i, found, "lookup of key %d found its entry past the limit", i)

				found++
			}

			if tc.err == nil {
				assert.Equal(t, tc.keys, found)
			} else {
				assert.Positive(t, found)
				assert.Less(t, found, tc.keys)
			}

			// A lookup that does not read a merge key finds its entry past
			// the limit.
			got, err := finder.Entry(m, "last")
			require.NoError(t, err)

			entry := requireAs[*ast.MappingValueNode](t, got)
			assert.Equal(t, "x", entry.Value.String())

			// A call on the resolver and a new finder each count their own
			// reads.
			key := fmt.Sprintf("%#x", 0x1000+tc.keys-1)

			_, err = r.Entry(m, key)
			require.NoError(t, err)

			_, err = r.EntryFinder().Entry(m, key)
			require.NoError(t, err)
		})
	}
}

func TestWithAliasLimit(t *testing.T) {
	t.Parallel()

	// The document of sharedMerge holds the sequence s of n aliases to the
	// mapping a, and the mapping d, which merges n inline mappings that
	// each merge s. One lookup in d reads s once for each of them.
	sharedMerge := func(n int) string {
		return stringtest.LinesLF(
			"a: &a {z: 0}",
			"s: &s "+yamltest.FlowSequence("*a", n),
			"d: {<<: "+yamltest.FlowSequence("{<<: *s}", n)+"}",
		)
	}

	tcs := map[string]struct {
		err   error
		input string
		path  string
		opts  []paths.ResolverOption
		want  int
	}{
		"alias fan-out under the default": {
			input: yamltest.AliasLevels(5),
			path:  "$.a[5][*][*][*][*][*]",
			err:   paths.ErrExcessiveAliasing,
		},
		"alias fan-out with the limit on": {
			input: yamltest.AliasLevels(5),
			path:  "$.a[5][*][*][*][*][*]",
			opts:  []paths.ResolverOption{paths.WithAliasLimit(true)},
			err:   paths.ErrExcessiveAliasing,
		},
		"alias fan-out with the limit off": {
			input: yamltest.AliasLevels(5),
			path:  "$.a[5][*][*][*][*][*]",
			opts:  []paths.ResolverOption{paths.WithAliasLimit(false)},
			want:  100_000,
		},
		"merge reads under the default": {
			input: yamltest.WideMerge(2000),
			path:  "$.m.*",
			err:   paths.ErrExcessiveMerging,
		},
		"merge reads with the limit off": {
			input: yamltest.WideMerge(2000),
			path:  "$.m.*",
			opts:  []paths.ResolverOption{paths.WithAliasLimit(false)},
			want:  2001,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := documentOf(t, tc.input, yamltest.NoSizeLimits()...)

			matches, err := paths.NewResolver(doc, tc.opts...).Matches(paths.MustParse(tc.path))
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Len(t, matches, tc.want)
		})
	}

	t.Run("one lookup", func(t *testing.T) {
		t.Parallel()

		doc := documentOf(t, sharedMerge(1000), yamltest.NoSizeLimits()...)
		path := paths.MustParse("$.d.nope")

		_, err := paths.NewResolver(doc).Node(path)
		require.ErrorIs(t, err, paths.ErrExcessiveMerging)

		_, err = paths.NewResolver(doc, paths.WithAliasLimit(false)).Node(path)
		require.ErrorIs(t, err, paths.ErrNotFound)
		require.NotErrorIs(t, err, paths.ErrExcessiveMerging)
	})

	t.Run("entry finder", func(t *testing.T) {
		t.Parallel()

		doc := documentOf(t, yamltest.WideMerge(2000))

		for name, tc := range map[string]struct {
			err  error
			opts []paths.ResolverOption
		}{
			"default":   {err: paths.ErrExcessiveMerging},
			"limit off": {opts: []paths.ResolverOption{paths.WithAliasLimit(false)}},
		} {
			r := paths.NewResolver(doc, tc.opts...)

			m, err := r.Node(paths.MustParse("$.m"))
			require.NoError(t, err, name)

			finder := r.EntryFinder()

			var last error

			for i := range 2000 {
				_, err := finder.Entry(m, fmt.Sprintf("%#x", 0x1000+i))
				if err != nil {
					last = err
				}
			}

			if tc.err == nil {
				require.NoError(t, last, name)
			} else {
				require.ErrorIs(t, last, tc.err, name)
			}
		}
	})

	t.Run("no document", func(t *testing.T) {
		t.Parallel()

		// A resolver without a document does not read any alias, so the
		// merge list of m holds inline mappings.
		doc := documentOf(t, "m:\n  <<: "+yamltest.FlowSequence("{z: 0}", 2000)+"\n", yamltest.NoSizeLimits()...)

		m, err := paths.NewResolver(doc).Node(paths.MustParse("$.m"))
		require.NoError(t, err)

		for name, tc := range map[string]struct {
			err  error
			opts []paths.ResolverOption
		}{
			"default":   {err: paths.ErrExcessiveMerging},
			"limit off": {opts: []paths.ResolverOption{paths.WithAliasLimit(false)}},
		} {
			r := paths.NewResolver(nil, tc.opts...)
			finder := r.EntryFinder()

			// No mapping of the list holds these keys. So each lookup
			// reads the whole merge list and does not find an entry.
			var last error

			for i := range 2000 {
				_, err := finder.Entry(m, fmt.Sprintf("%#x", 0x1000+i))
				if err != nil && !errors.Is(err, paths.ErrNotFound) {
					last = err
				}
			}

			if tc.err == nil {
				require.NoError(t, last, name)
			} else {
				require.ErrorIs(t, last, tc.err, name)
			}
		}
	})
}

func TestResolver_Anchor(t *testing.T) {
	t.Parallel()

	// Each case looks up the anchor of the value of the entry v.
	tcs := map[string]struct {
		input string
		want  string
		line  int
		err   error
	}{
		"alias": {
			input: "a: &a {k: x}\nv: *a\n",
			want:  "&a {k: x}",
			line:  1,
		},
		"last anchor of its name": {
			input: stringtest.LinesLF("a: &a one", "b: &a two", "v: *a"),
			want:  "&a two",
			line:  2,
		},
		"last anchor of its name after a merge of an earlier one": {
			input: mergedAnchorDoc,
			want:  "&x two",
			line:  3,
		},
		"anchor that holds a tagged alias": {
			// Anchor stops at a and does not continue to b.
			input: stringtest.LinesLF(
				"b: &b one",
				"a: &a !t *b",
				"v: *a",
			),
			want: "&a !t *b",
			line: 2,
		},
		"alias with no anchor before it": {
			input: "v: *a\na: &a x\n",
			err:   paths.ErrAlias,
		},
		"alias under a tag": {
			// The tag holds the alias, which the caller passes to Anchor.
			input: "a: &a 1\nv: !!str *a\n",
			want:  "&a 1",
			line:  1,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := documentOf(t, tc.input)

			value := valueOfV(t, doc)
			if tag, ok := value.(*ast.TagNode); ok {
				value = tag.Value
			}

			got, err := paths.NewResolver(doc).Anchor(requireAs[*ast.AliasNode](t, value))
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)

				return
			}

			require.NoError(t, err)

			anchor := requireAs[*ast.AnchorNode](t, got)
			assert.Equal(t, tc.want, anchor.String())
			assert.Equal(t, tc.line, anchor.GetToken().Position.Line)
		})
	}

	t.Run("alias inside the content of its anchor", func(t *testing.T) {
		t.Parallel()

		// Anchor finds the anchor around the alias, but Deref cannot
		// follow the alias.
		doc := documentOf(t, "v: &a [*a]\n")
		aliases := ast.Filter(ast.AliasType, doc)
		require.Len(t, aliases, 1)

		r := paths.NewResolver(doc)

		got, err := r.Anchor(requireAs[*ast.AliasNode](t, aliases[0]))
		require.NoError(t, err)
		assert.Same(t, valueOfV(t, doc), got)

		_, err = r.Deref(aliases[0])
		require.ErrorIs(t, err, paths.ErrAliasCycle)
	})

	t.Run("anchors that share their content", func(t *testing.T) {
		t.Parallel()

		// The parser gives each anchor its own content, but a tree built
		// by hand might give two anchors one content node.
		doc := documentOf(t, stringtest.LinesLF("a: &x 1", "b: &y 2", "v: *x"))

		mapping := requireAs[*ast.MappingNode](t, doc.Body)
		require.Len(t, mapping.Values, 3)

		x := requireAs[*ast.AnchorNode](t, mapping.Values[0].Value)
		y := requireAs[*ast.AnchorNode](t, mapping.Values[1].Value)
		y.Value = x.Value

		got, err := paths.NewResolver(doc).Anchor(requireAs[*ast.AliasNode](t, mapping.Values[2].Value))
		require.NoError(t, err)
		assert.Same(t, x, got)
	})
}

func TestResolver_AliasValue(t *testing.T) {
	t.Parallel()

	// Each case looks up the node that the value of the entry v reads.
	tcs := map[string]struct {
		input string
		want  string
		err   error
	}{
		"anchor without a tag": {
			input: "a: &a {k: x}\nv: *a\n",
			want:  "{k: x}",
		},
		"anchor before a tag": {
			input: "a: &a !!str 5\nv: *a\n",
			want:  "!!str 5",
		},
		"tag before an anchor": {
			input: "a: !!str &a 5\nv: *a\n",
			want:  "!!str &a 5",
		},
		"alias with no anchor before it": {
			input: "v: *a\na: &a x\n",
			err:   paths.ErrAlias,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := documentOf(t, tc.input)

			got, err := paths.NewResolver(doc).AliasValue(requireAs[*ast.AliasNode](t, valueOfV(t, doc)))
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, got.String())
		})
	}
}

func TestResolver_Node_TagBeforeAnchor(t *testing.T) {
	t.Parallel()

	// An alias reads the tag before its anchor. So a selector stops at a
	// tag that converts a collection below the alias, as it stops below
	// the anchor.
	tcs := map[string]struct {
		input string
		path  paths.Path
		want  string
		err   error
	}{
		"alias": {
			input: "p: !!str &k 5\nq: *k\n",
			path:  paths.Doc().Child("q"),
			want:  "!!str &k 5",
		},
		"element below an alias of a sequence": {
			input: "p: !!str &k [1]\nq: *k\n",
			path:  paths.Doc().Child("q").Index(0),
			err:   paths.ErrNotFound,
		},
		"element below the anchor of a sequence": {
			input: "p: !!str &k [1]\nq: *k\n",
			path:  paths.Doc().Child("p").Index(0),
			err:   paths.ErrNotFound,
		},
		"key below an alias of a mapping": {
			input: "p: !!str &k {a: 1}\nq: *k\n",
			path:  paths.Doc().Child("q").Child("a"),
			err:   paths.ErrNotFound,
		},
		"element below an alias without a converting tag": {
			input: "p: !t &k [1]\nq: *k\n",
			path:  paths.Doc().Child("q").Index(0),
			want:  "1",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := paths.NewResolver(documentOf(t, tc.input)).Node(tc.path)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, got.String())
		})
	}
}

func TestResolver_MergeSources(t *testing.T) {
	t.Parallel()

	// Each case reads the merge sources of the mapping at $.m, and names
	// each source by its first key.
	tcs := map[string]struct {
		input string
		opts  []niceyaml.SourceOption
		want  []string
		err   error
	}{
		"one mapping": {
			input: stringtest.LinesLF("a: &a {x: 1}", "m: {<<: *a, own: 1}"),
			want:  []string{"x"},
		},
		"sequence of mappings": {
			input: stringtest.LinesLF(
				"a: &a {x: 1}",
				"b: &b {y: 2}",
				"m: {<<: [*a, *b]}",
			),
			want: []string{"x", "y"},
		},
		"alias to a sequence": {
			input: stringtest.LinesLF(
				"a: &a {x: 1}",
				"b: &b {y: 2}",
				"l: &l [*a, *b]",
				"m: {<<: *l}",
			),
			want: []string{"x", "y"},
		},
		"repeated merge keys": {
			input: stringtest.LinesLF(
				"a: &a {x: 1}",
				"b: &b {y: 2}",
				"m: {<<: *b, own: 1, <<: *a}",
			),
			opts: []niceyaml.SourceOption{niceyaml.WithAllowDuplicateKeys(true)},
			want: []string{"y", "x"},
		},
		"no merge key":  {input: "m: {k: x}\n"},
		"not a mapping": {input: "m: [x, y]\n"},
		"unknown alias": {
			input: "m: {<<: *nope}\n",
			err:   paths.ErrAlias,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := documentOf(t, tc.input, tc.opts...)

			r := paths.NewResolver(doc)

			node, err := r.Node(paths.MustParse("$.m"))
			require.NoError(t, err)

			sources, err := r.MergeSources(node)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)

				return
			}

			require.NoError(t, err)

			var got []string

			for _, src := range sources {
				mapping := requireAs[*ast.MappingNode](t, src)
				require.NotEmpty(t, mapping.Values)

				got = append(got, mapping.Values[0].Key.GetToken().Value)
			}

			assert.Equal(t, tc.want, got)
		})
	}
}

func TestResolver_MergeSources_HandBuilt(t *testing.T) {
	t.Parallel()

	// The parser never produces these keys, but MergeSources accepts any
	// node. So it must not panic on a mutated tree, and it returns the
	// sources that each case wants.
	source := mapNode(mapEntry(strNode("k"), strNode("x")))

	tcs := map[string]struct {
		key  ast.MapKeyNode
		want int
	}{
		"explicit key wrapping a typed nil anchor": {key: &ast.MappingKeyNode{Value: (*ast.AnchorNode)(nil)}},
		"anchor key wrapping a typed nil tag":      {key: &ast.AnchorNode{Value: (*ast.TagNode)(nil)}},
		"typed nil explicit key":                   {key: (*ast.MappingKeyNode)(nil)},
		"explicit merge key": {
			key:  &ast.MappingKeyNode{Value: &ast.MergeKeyNode{}},
			want: 1,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			mapping := mapNode(mapEntry(tc.key, source))
			doc := &ast.DocumentNode{Body: mapping}

			var (
				sources []*ast.MappingNode
				err     error
			)

			require.NotPanics(t, func() {
				sources, err = paths.NewResolver(doc).MergeSources(mapping)
			})
			require.NoError(t, err)
			require.Len(t, sources, tc.want)

			for _, src := range sources {
				assert.Same(t, source, src)
			}
		})
	}
}

func TestResolver_Token(t *testing.T) {
	t.Parallel()

	doc := documentOf(t, stringtest.Input(`
		name: test
		kind: Service
		metadata:
		  labels:
		    app: myapp
		items:
		  - first
		  - second
		tag_first:
		  !!str inner: 8
		anchor_first:
		  &ka inner: 9
		explicit_first:
		  ? inner
		  : 10
		list:
		  - name: first
		    items:
		      - a
		      - b
		  - name: second
		    items:
		      - c
		      - d
		nested:
		  deep:
		    deeper:
		      value: found
	`))

	// Each path points at a string token.
	tcs := map[string]struct {
		path string
		want string
	}{
		"root value returns the first key":                         {path: "$", want: "name"},
		"root key returns the first key":                           {path: "$~", want: "name"},
		"mapping value target returns the entry key":               {path: "$.metadata", want: "metadata"},
		"mapping with a tagged first key returns the entry key":    {path: "$.tag_first", want: "tag_first"},
		"mapping with an anchored first key returns the entry key": {path: "$.anchor_first", want: "anchor_first"},
		"mapping with an explicit first key returns the entry key": {
			path: "$.explicit_first",
			want: "explicit_first",
		},
		"mapping key target returns the entry key":                   {path: "$.metadata~", want: "metadata"},
		"sequence value target returns the entry key":                {path: "$.items", want: "items"},
		"sequence key target returns the entry key":                  {path: "$.items~", want: "items"},
		"simple key target returns key token":                        {path: "$.name~", want: "name"},
		"simple value target returns value token":                    {path: "$.name", want: "test"},
		"nested key target":                                          {path: "$.metadata.labels.app~", want: "app"},
		"nested value target":                                        {path: "$.metadata.labels.app", want: "myapp"},
		"array element value target":                                 {path: "$.items[0]", want: "first"},
		"array element key target returns value (no parent mapping)": {path: "$.items[1]~", want: "second"},
		"nested array first element name":                            {path: "$.list[0].name", want: "first"},
		"nested array second element items first":                    {path: "$.list[1].items[0]", want: "c"},
		"deeply nested value": {
			path: "$.nested.deep.deeper.value",
			want: "found",
		},
		"deeply nested key": {
			path: "$.nested.deep.deeper.value~",
			want: "value",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tk := resolveToken(t, doc, tc.path)
			assert.Equal(t, tc.want, tk.Value)
			assert.Equal(t, token.StringType, tk.Type)
		})
	}
}

func TestResolver_KeySelector(t *testing.T) {
	t.Parallel()

	doc := documentOf(t, stringtest.LinesLF(
		"name: x",
		"items:",
		"  - one",
		"  - k: v",
	))

	// Node selects the key of an entry or nothing. Token still points at
	// the element or the root for a path that ends in a `~` without a key.
	tcs := map[string]struct {
		path string
		// The text of the node, or "" when the path selects nothing.
		node string
		// The place of the token, or "" when the path points at nothing.
		token string
	}{
		"key of an entry":                          {path: "$.name~", node: "name", token: "name@1:1"},
		"key of an entry in an element":            {path: "$.items[1].k~", node: "k", token: "k@4:5"},
		"key of the root":                          {path: "$~", token: "name@1:1"},
		"key of a scalar element":                  {path: "$.items[0]~", token: "one@3:5"},
		"key of a mapping element":                 {path: "$.items[1]~", token: "-@4:3"},
		"child after the key of an element":        {path: "$.items[1]~.k"},
		"child after the key of the root":          {path: "$~.name"},
		"key of a child after the key of the root": {path: "$~.name~"},
		"index after the key of the root":          {path: "$~.items[0]"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := paths.NewResolver(doc)
			path := paths.MustParse(tc.path)

			node, err := r.Node(path)
			if tc.node == "" {
				require.ErrorIs(t, err, paths.ErrNotFound)
				require.NotErrorIs(t, err, paths.ErrNoDocument)
				require.EqualError(t, err, "resolve "+tc.path+": not found")
			} else {
				require.NoError(t, err)
				assert.Equal(t, tc.node, node.String())
			}

			nodes, err := r.Nodes(path)
			require.NoError(t, err)

			if tc.node == "" {
				assert.Empty(t, nodes)
			} else {
				require.Len(t, nodes, 1)
				assert.Same(t, node, nodes[0])
			}

			tk, err := r.Token(path)
			if tc.token == "" {
				require.ErrorIs(t, err, paths.ErrNotFound)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.token, yamltest.TokenPlace(tk))
		})
	}
}

func TestResolver_Token_Collections(t *testing.T) {
	t.Parallel()

	items := stringtest.LinesLF(
		"items:",
		"  - name: a",
		"  - name: b",
	)

	// A mapping or a sequence points at the token that introduces it. Each
	// want holds the text of the token and where it starts, counted
	// from 1.
	tcs := map[string]struct {
		input string
		path  string
		want  string
	}{
		"block mapping at the root starts at its first key": {
			input: "a: 1\n",
			path:  "$",
			want:  "a@1:1",
		},
		"block mapping at the root with a tagged first key": {
			input: "!!str inner: 8\n",
			path:  "$",
			want:  "inner@1:7",
		},
		"block mapping at the root with an anchored first key": {
			input: "&ka inner: 9\n",
			path:  "$",
			want:  "inner@1:5",
		},
		"block mapping at the root with an explicit first key": {
			input: "? inner\n: 10\n",
			path:  "$",
			want:  "inner@1:3",
		},
		"block sequence at the root starts at its first element": {
			input: "- x\n- y\n",
			path:  "$",
			want:  "x@1:3",
		},
		"block sequence of mappings at the root": {
			input: "- k: v\n",
			path:  "$",
			want:  "k@1:3",
		},
		"flow mapping at the root": {
			input: "{k: v}\n",
			path:  "$",
			want:  "{@1:1",
		},
		"flow sequence at the root": {
			input: "[x, y]\n",
			path:  "$",
			want:  "[@1:1",
		},
		"key selector on a flow sequence at the root": {
			input: "[x, y]\n",
			path:  "$~",
			want:  "[@1:1",
		},
		"block mapping under a key": {
			input: stringtest.LinesLF("spec:", "  replicas: 3"),
			path:  "$.spec",
			want:  "spec@1:1",
		},
		"key of a block mapping": {
			input: stringtest.LinesLF("spec:", "  replicas: 3"),
			path:  "$.spec~",
			want:  "spec@1:1",
		},
		"flow mapping under a key": {
			input: "spec: {replicas: 3}\n",
			path:  "$.spec",
			want:  "spec@1:1",
		},
		"block sequence under a key": {
			input: stringtest.LinesLF("items:", "  - a"),
			path:  "$.items",
			want:  "items@1:1",
		},
		"flow sequence under a key": {
			input: "items: [a, b]\n",
			path:  "$.items",
			want:  "items@1:1",
		},
		"tagged mapping under a key": {
			input: stringtest.LinesLF("spec: !!map", "  k: v"),
			path:  "$.spec",
			want:  "spec@1:1",
		},
		"mapping under an explicit key": {
			input: "? spec\n: {k: v}\n",
			path:  "$.spec",
			want:  "spec@1:3",
		},
		"mapping under a nested key": {
			input: stringtest.LinesLF(
				"a:",
				"  b:",
				"    k: v",
			),
			path: "$.a.b",
			want: "b@2:3",
		},
		"scalar under a key is its own token": {
			input: "a: v\n",
			path:  "$.a",
			want:  "v@1:4",
		},
		"block mapping element": {
			input: items,
			path:  "$.items[1]",
			want:  "-@3:3",
		},
		"key selector on a block mapping element": {
			input: items,
			path:  "$.items[1]~",
			want:  "-@3:3",
		},
		"first key of a block mapping element": {
			input: items,
			path:  "$.items[1].name~",
			want:  "name@3:5",
		},
		"block mapping element at the root": {
			input: "- k: v\n",
			path:  "$[0]",
			want:  "-@1:1",
		},
		"anchored block mapping element": {
			input: stringtest.LinesLF(
				"items:",
				"  - &x",
				"    name: a",
			),
			path: "$.items[0]",
			want: "-@2:3",
		},
		"flow mapping element of a block sequence": {
			input: stringtest.LinesLF("items:", "  - {name: a}"),
			path:  "$.items[0]",
			want:  "-@2:3",
		},
		"block sequence element of a block sequence": {
			input: stringtest.LinesLF("- - x", "  - y"),
			path:  "$[0]",
			want:  "-@1:1",
		},
		"scalar in a nested block sequence": {
			input: stringtest.LinesLF("- - x", "  - y"),
			path:  "$[0][1]",
			want:  "y@2:5",
		},
		"first flow mapping element of a flow sequence": {
			input: "items: [{a: 1}, {b: 2}]\n",
			path:  "$.items[0]",
			want:  "{@1:9",
		},
		"later flow mapping element of a flow sequence": {
			input: "items: [{a: 1}, {b: 2}]\n",
			path:  "$.items[1]",
			want:  "{@1:17",
		},
		"flow sequence element of a flow sequence": {
			input: "m: [[x], [y]]\n",
			path:  "$.m[1]",
			want:  "[@1:10",
		},
		"alias to a mapping is its own token": {
			input: stringtest.LinesLF(
				"base: &b",
				"  sub:",
				"    k: v",
				"other: *b",
			),
			path: "$.other",
			want: "*@4:8",
		},
		"mapping through an alias points at its key in the anchor": {
			input: stringtest.LinesLF(
				"base: &b",
				"  sub:",
				"    k: v",
				"other: *b",
			),
			path: "$.other.sub",
			want: "sub@2:3",
		},
		"mapping a merge key brings in points at its key in the source": {
			input: stringtest.LinesLF(
				"base: &b",
				"  sub:",
				"    k: v",
				"m:",
				"  <<: *b",
			),
			path: "$.m.sub",
			want: "sub@2:3",
		},
		"mapping element through an aliased sequence": {
			input: stringtest.LinesLF(
				"list: &l",
				"  - k: v",
				"copy: *l",
			),
			path: "$.copy[0]",
			want: "-@2:3",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := documentOf(t, tc.input)

			tk, err := paths.NewResolver(doc).Token(paths.MustParse(tc.path))
			require.NoError(t, err)

			assert.Equal(t, tc.want, yamltest.TokenPlace(tk))
		})
	}
}

func TestResolver_NoDocument(t *testing.T) {
	t.Parallel()

	// A nil document holds nothing to resolve in, and neither does a
	// document without a header or content. Node and Token report both,
	// with the path. Nodes and Matches list nothing in such a document,
	// and fail without one.
	tcs := map[string]struct {
		doc     *ast.DocumentNode
		listErr bool
	}{
		"nil document":              {listErr: true},
		"document without a header": {doc: &ast.DocumentNode{}},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := paths.NewResolver(tc.doc)

			for _, path := range []paths.Path{paths.Doc(), paths.Doc().Child("name")} {
				_, err := r.Node(path)
				requireNoDocument(t, err, path)
			}

			for _, path := range []paths.Path{paths.Doc().Child("name"), paths.Doc().Child("name").Key()} {
				_, err := r.Token(path)
				requireNoDocument(t, err, path)
				assert.Contains(t, err.Error(), "$.name")
			}

			for _, path := range []paths.Path{paths.Doc(), paths.Doc().Child("items").IndexAll()} {
				nodes, err := r.Nodes(path)
				matches, matchesErr := r.Matches(path)

				if tc.listErr {
					requireNoDocument(t, err, path)
					requireNoDocument(t, matchesErr, path)

					continue
				}

				require.NoError(t, err, path)
				assert.Empty(t, nodes, path)
				require.NoError(t, matchesErr, path)
				assert.Empty(t, matches, path)
			}
		})
	}
}

func TestResolver_NoContentDocument(t *testing.T) {
	t.Parallel()

	// No single node resolves in a document without content. A path does
	// not list any nodes or matches there. Each case reads the first
	// document of its input.
	tcs := map[string]struct {
		input string
		docs  int // Documents the input parses to. Zero means one.
	}{
		// A parse that keeps comments makes the comment group the body of
		// a document that holds nothing else.
		"comment": {input: "# just a comment\n"},
		// The tokenizer gives a source of whitespace alone one placeholder
		// token, which the parser reads as a plain scalar. That scalar is
		// not content.
		"newline":     {input: "\n"},
		"blank lines": {input: "\n\n"},
		"spaces":      {input: "   "},
		// The directive parses as a document of its own, ahead of the
		// content. It stands above the header, so its document does not
		// hold a header for the root path to select.
		"directive": {input: stringtest.LinesLF("%YAML 1.2", "---", "key: v"), docs: 2},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			file, err := niceyaml.NewSourceFromString(tc.input).File()
			require.NoError(t, err)
			require.Len(t, file.Docs, cmp.Or(tc.docs, 1))

			r := paths.NewResolver(file.Docs[0])

			_, err = r.Node(paths.Doc())
			requireNoDocument(t, err)

			for _, path := range []paths.Path{paths.Doc(), paths.Doc().Child("a")} {
				_, err = r.Token(path)
				requireNoDocument(t, err, path)
			}

			for _, path := range []paths.Path{paths.Doc(), paths.Doc().Child("a").IndexAll()} {
				nodes, err := r.Nodes(path)
				require.NoError(t, err, path)
				assert.Empty(t, nodes, path)

				matches, err := r.Matches(path)
				require.NoError(t, err, path)
				assert.Empty(t, matches, path)
			}
		})
	}
}

func TestResolver_DirectiveDocument(t *testing.T) {
	t.Parallel()

	// The directive parses as a document of its own, and the content
	// resolves in the document after it.
	file, err := niceyaml.NewSourceFromString(stringtest.LinesLF("%YAML 1.2", "---", "key: v")).File()
	require.NoError(t, err)
	require.Len(t, file.Docs, 2)

	node, err := paths.NewResolver(file.Docs[1]).Node(paths.Doc().Child("key"))
	require.NoError(t, err)
	assert.Equal(t, "v", node.String())
}

func TestResolver_MultipleDocuments(t *testing.T) {
	t.Parallel()

	docs := yamltest.Documents(
		t,
		niceyaml.NewSourceFromString(stringtest.LinesLF("name: first", "---", "name: second")),
		2,
	)
	path := paths.Doc().Child("name")

	tk, err := paths.NewResolver(docs[0].DocumentAST()).Token(path)
	require.NoError(t, err)
	assert.Equal(t, "first", tk.Value)

	tk, err = paths.NewResolver(docs[1].DocumentAST()).Token(path)
	require.NoError(t, err)
	assert.Equal(t, "second", tk.Value)
}

func TestResolver_Token_Anchors(t *testing.T) {
	t.Parallel()

	doc := documentOf(t, stringtest.Input(`
		base: &b
		  a: 1
		  b: 2
		flow: &f {x: 10, b: 200}
		other: *b
		list: &l
		  - one
		  - two
		copy: *l
		tagged: !!str 5
		merged:
		  <<: *b
		  b: 20
		  c: 3
		multi:
		  <<: [*b, *f]
		m: &m
		  <<: *b
		  d: 4
		chain:
		  <<: *m
		late:
		  b: 30
		  c: 31
		  <<: *b
	`))

	// Each want names the token and where it starts, counted from 1.
	tcs := map[string]struct {
		path string
		want string
	}{
		"child of anchored mapping":                           {path: "$.base.a", want: "1@2:6"},
		"key of anchored mapping entry":                       {path: "$.base.a~", want: "a@2:3"},
		"anchored mapping value target is the entry key":      {path: "$.base", want: "base@1:1"},
		"anchored flow mapping value target is the entry key": {path: "$.flow", want: "flow@4:1"},
		"anchored sequence value target is the entry key":     {path: "$.list", want: "list@6:1"},
		"child through alias lands in the anchor":             {path: "$.other.b", want: "2@3:6"},
		"alias value target is the alias token":               {path: "$.other", want: "*@5:8"},
		"alias key target is its key":                         {path: "$.other~", want: "other@5:1"},
		"index through anchored sequence":                     {path: "$.list[1]", want: "two@8:5"},
		"index through aliased sequence":                      {path: "$.copy[0]", want: "one@7:5"},
		"tagged scalar value target skips the tag":            {path: "$.tagged", want: "5@10:15"},
		"merged key resolves to the anchor":                   {path: "$.merged.a", want: "1@2:6"},
		"merged key target resolves to the anchor key":        {path: "$.merged.a~", want: "a@2:3"},
		"own key after merge wins":                            {path: "$.merged.b", want: "20@13:6"},
		"own key before merge wins":                           {path: "$.late.b", want: "30@23:6"},
		"own key before merge wins at the key":                {path: "$.late.b~", want: "b@23:3"},
		"own key before merge without that key":               {path: "$.late.c", want: "31@24:6"},
		"own key next to merge":                               {path: "$.merged.c", want: "3@14:6"},
		"merge sequence first source":                         {path: "$.multi.a", want: "1@2:6"},
		"merge sequence second source":                        {path: "$.multi.x", want: "10@4:14"},
		"merge sequence earlier source wins":                  {path: "$.multi.b", want: "2@3:6"},
		"merge of a merged mapping":                           {path: "$.chain.a", want: "1@2:6"},
		"merge of a merged mapping own key":                   {path: "$.chain.d", want: "4@19:6"},
		"merge key entry itself is addressable":               {path: "$.merged.<<~", want: "<<@12:3"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, yamltest.TokenPlace(resolveToken(t, doc, tc.path)))
		})
	}

	t.Run("merged key not present", func(t *testing.T) {
		t.Parallel()

		_, err := paths.NewResolver(doc).Token(paths.Doc().Child("merged", "zzz"))
		require.ErrorIs(t, err, paths.ErrNotFound)
	})
}

func TestResolver_Node_Anchors(t *testing.T) {
	t.Parallel()

	doc := documentOf(t, stringtest.LinesLF(
		"base: &b {a: 1}",
		"other: *b",
		"tagged: !!str 5",
	))

	tcs := map[string]struct {
		want ast.Node
		key  string
	}{
		"anchor is looked through": {key: "base", want: &ast.MappingNode{}},
		"alias is looked through":  {key: "other", want: &ast.MappingNode{}},
		"tag is kept":              {key: "tagged", want: &ast.TagNode{}},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			node, err := paths.NewResolver(doc).Node(paths.Doc().Child(tc.key))
			require.NoError(t, err)
			assert.IsType(t, tc.want, node)
		})
	}
}

func TestResolver_Node_TaggedKey(t *testing.T) {
	t.Parallel()

	// A `~` keeps a tag on the key, as a path to a value keeps a tag on
	// the value. The token of the key is still the key text.
	tcs := map[string]struct {
		input string
		want  string
	}{
		"plain key":           {input: "2: x\n", want: "2"},
		"tagged key":          {input: "!!str 2: x\n", want: "!!str 2"},
		"explicit tagged key": {input: "? !!str 2\n: x\n", want: "!!str 2"},
		"anchored tagged key": {input: "&k !!str 2: x\n", want: "!!str 2"},
		"anchored key":        {input: "&k 2: x\n", want: "2"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := documentOf(t, tc.input)
			path := paths.Doc().Child("2").Key()

			node, err := paths.NewResolver(doc).Node(path)
			require.NoError(t, err)
			assert.Equal(t, tc.want, node.String())

			nodes, err := paths.NewResolver(doc).Nodes(path)
			require.NoError(t, err)
			require.Len(t, nodes, 1)
			assert.Same(t, node, nodes[0])

			tk, err := paths.NewResolver(doc).Token(path)
			require.NoError(t, err)
			assert.Equal(t, "2", tk.Value)
		})
	}
}

func TestResolver_Alias(t *testing.T) {
	t.Parallel()

	// A path that ends at an alias points at the alias's own token. Node
	// looks through the alias to the last anchor of its name before it.
	// With no such anchor, Node reports that the alias names none. The
	// decoder reads an alias inside the content of the anchor it refers to
	// as null. So a path to such an alias selects the alias, or the tag on
	// it. A path to a tagged alias selects the tag. An alias under a tag
	// that does not resolve fails as one without a tag does. Node, Nodes,
	// and [niceyaml.Node.At] agree on which.
	tcs := map[string]struct {
		err   error
		input string
		want  string
		path  paths.Path
	}{
		"alias with no anchor of its name": {
			input: stringtest.LinesLF("base: &b {a: 1}", "other: *nope"),
			path:  paths.Doc().Child("other"),
			err:   paths.ErrAlias,
		},
		"alias before the anchor of its name": {
			input: stringtest.LinesLF(
				"b: *x",
				"a: &x",
				"  v: 1",
			),
			path: paths.Doc().Child("b"),
			err:  paths.ErrAlias,
		},
		"tagged alias to an anchor": {
			input: "x: &x {k: 1}\nb: !t *x\n",
			path:  paths.Doc().Child("b"),
			want:  "!t *x",
		},
		"tagged alias with no anchor before it": {
			input: "b: !t *nope\n",
			path:  paths.Doc().Child("b"),
			err:   paths.ErrAlias,
		},
		"tagged alias inside its own anchor": {
			input: "a: &x [!t *x]\n",
			path:  paths.Doc().Child("a").Index(0),
			want:  "!t *x",
		},
		"anchor over a tag on an alias to itself": {
			input: "a: &x !t *x\n",
			path:  paths.Doc().Child("a"),
			want:  "!t *x",
		},
		"alias inside its own mapping anchor": {
			input: "b: &x {s: *x, t: 1}\n",
			path:  paths.Doc().Child("b", "s"),
			want:  "*x",
		},
		"alias inside its own sequence anchor": {
			input: "a: &a [1, *a]\n",
			path:  paths.Doc().Child("a").Index(1),
			want:  "*a",
		},
		"alias inside its own anchor on a merge value": {
			input: "x: {<<: &m {k: *m, j: 1}}\n",
			path:  paths.Doc().Child("x", "k"),
			want:  "*m",
		},
		"alias in a nested sequence inside its own anchor on a merge value": {
			input: "x: {<<: &s [[*s]]}\n",
			path:  paths.Doc().Child("x", "<<").Index(0).Index(0),
			want:  "*s",
		},
		"alias of an anchor on an alias inside its own anchor": {
			// The decoder reads *x as null, so y holds null under the tag,
			// and so does c.
			input: "a: &x\n  b: &y !t *x\nc: *y\n",
			path:  paths.Doc().Child("c"),
			want:  "!t *x",
		},
		"alias a merge key names inside its own anchor": {
			// The decode leaves an alias that a `<<` merge key names
			// unchanged. So a path through the merge key reaches the
			// content of the anchor.
			input: "a: &a {k: 1, i: {<<: *a}}\n",
			path:  paths.Doc().Child("a", "i", "<<"),
			want:  "{k: 1, i: {<<: *a}}",
		},
		"alias after an anchor of the same name inside the content": {
			// The inner &x is the last anchor of its name before *x, and
			// *x lies outside the content of that anchor.
			input: "b: &x {a: &x 1, s: *x}\n",
			path:  paths.Doc().Child("b", "s"),
			want:  "1",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dd := yamltest.FirstDocument(t, tc.input)
			doc := dd.DocumentAST()

			tk, err := paths.NewResolver(doc).Token(tc.path)
			require.NoError(t, err)
			assert.Equal(t, token.AliasType, tk.Type)
			assert.Equal(t, "*", tk.Value)

			node, err := paths.NewResolver(doc).Node(tc.path)
			_, nodesErr := paths.NewResolver(doc).Nodes(tc.path)
			_, atErr := dd.At(tc.path)

			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				require.ErrorIs(t, nodesErr, tc.err)
				require.ErrorIs(t, atErr, tc.err)

				return
			}

			require.NoError(t, err)
			require.NoError(t, nodesErr)
			require.NoError(t, atErr)
			assert.Equal(t, tc.want, node.String())
		})
	}
}

func TestResolver_Node_Converted(t *testing.T) {
	t.Parallel()

	// The decoder reads a collection or an alias of one under !!str or
	// !!null as a scalar, so a path selects nothing below it. A local tag
	// keeps the collection, and a `<<` merge key reads its mapping through
	// any tag.
	tcs := map[string]struct {
		input string
		path  paths.Path
		// The node that the path selects, or "" for none.
		want string
	}{
		"item below a string tag on an alias of a sequence": {
			input: "a: &k [x, y]\nm: !!str *k\n",
			path:  paths.Doc().Child("m").Index(0),
		},
		"entry below a null tag on an alias of a mapping": {
			input: "a: &k {p: 1}\nm: !!null *k\n",
			path:  paths.Doc().Child("m", "p"),
		},
		"entry below an anchor over a string tag on an alias": {
			input: "a: &k {p: 1}\nm: &x !!str *k\n",
			path:  paths.Doc().Child("m", "p"),
		},
		"string tag on an alias of a sequence": {
			input: "a: &k [x, y]\nm: !!str *k\n",
			path:  paths.Doc().Child("m"),
			want:  "!!str *k",
		},
		"entry of a string tag before the anchor of a mapping": {
			input: "p: !!str &k {a: 1}\n",
			path:  paths.Doc().Child("p", "a"),
		},
		"item of a null tag before the anchor of a block sequence": {
			input: "p: !!null &k\n  - x\n",
			path:  paths.Doc().Child("p").Index(0),
		},
		"item below a local tag on an alias of a sequence": {
			input: "a: &k [x, y]\nm: !t *k\n",
			path:  paths.Doc().Child("m").Index(0),
			want:  "x",
		},
		"entry that a merge key brings in through a null tag": {
			input: "a: &k {p: 1}\nm:\n  <<: !!null *k\n  q: 2\n",
			path:  paths.Doc().Child("m", "p"),
			want:  "1",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)

			node, err := doc.DocumentResolver().Node(tc.path)
			if tc.want == "" {
				require.ErrorIs(t, err, paths.ErrNotFound)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, node.String())
		})
	}
}

func TestResolver_UnnamedKey(t *testing.T) {
	t.Parallel()

	// A key without a name does not have text that a selector can match.
	// So neither a `.''` nor a `..name` selector reaches its entry, and
	// the entry never hides a real empty key. The decoder never reads such
	// a key as the empty key. A lookup that passes the entry on the way to
	// another key still resolves.
	aliasKey := stringtest.LinesLF("b: 2", "*nope : 1")

	tcs := map[string]struct {
		err       error
		input     string
		path      string
		want      string
		recursive string
		matches   []string
		opts      []niceyaml.SourceOption
	}{
		"alias key with no anchor": {
			input:     aliasKey,
			path:      "$.''",
			err:       paths.ErrNotFound,
			recursive: "$..''",
		},
		"name of an alias key with no anchor": {
			input:     aliasKey,
			path:      "$.nope",
			err:       paths.ErrNotFound,
			recursive: "$..nope",
		},
		"indicator of an alias key with no anchor": {
			input:     aliasKey,
			path:      "$.'*'",
			err:       paths.ErrNotFound,
			recursive: "$..'*'",
		},
		"key beside an alias key with no anchor": {
			input:     aliasKey,
			path:      "$.b",
			want:      "2",
			recursive: "$..b",
			matches:   []string{"$.b=2"},
		},
		"alias key inside its own anchor": {
			input:     stringtest.LinesLF("x: &x", "  *x : v"),
			path:      "$.x.''",
			err:       paths.ErrNotFound,
			recursive: "$..''",
		},
		"alias key to a mapping": {
			input:     "a: &m {k: 1}\n*m : v\n",
			path:      "$.''",
			err:       paths.ErrNotFound,
			recursive: "$..''",
		},
		"alias key to a sequence": {
			input:     "a: &m [1]\n*m : v\n",
			path:      "$.''",
			err:       paths.ErrNotFound,
			recursive: "$..''",
		},
		"entry below an alias key with no anchor": {
			input:     stringtest.LinesLF("*nope : {name: 1}", "b: {name: 2}"),
			path:      "$.''.name",
			err:       paths.ErrNotFound,
			recursive: "$..name",
			matches:   []string{"$.b.name=2"},
		},
		"real empty key before an alias key with no name": {
			// The decoder keeps both entries, and reads the alias key as
			// null.
			opts: []niceyaml.SourceOption{niceyaml.WithAllowDuplicateKeys(true)},
			input: stringtest.LinesLF(
				"x: &x",
				`  "": {name: 1}`,
				"  *x : {name: 2}",
			),
			path:      "$.x.''",
			want:      "{name: 1}",
			recursive: "$..name",
			matches:   []string{"$.x.''.name=1"},
		},
		"real empty key": {
			input:     "'': v\n",
			path:      "$.''",
			want:      "v",
			recursive: "$..''",
			matches:   []string{"$.''=v"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := documentOf(t, tc.input, tc.opts...)

			node, err := paths.NewResolver(doc).Node(paths.MustParse(tc.path))
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tc.want, node.String())
			}

			matches := requireMatches(t, doc, tc.recursive)
			assert.Equal(t, tc.matches, matchValues(matches))
		})
	}
}

func TestResolver_UnresolvedAlias(t *testing.T) {
	t.Parallel()

	// A path through an alias that does not resolve fails with an
	// AliasError rather than with ErrNotFound. The AliasError wraps
	// ErrAlias and the reason, says why in its text, and carries the
	// alias. Token, Node, and Nodes agree.
	tcs := map[string]struct {
		input string
		want  string
		// The position of the alias that does not resolve.
		at position.Position
		// The reason the alias does not resolve.
		reason error
		path   paths.Path
	}{
		"alias with no anchor of its name": {
			input:  stringtest.LinesLF("base: &b {a: 1}", "other: *nope"),
			path:   paths.Doc().Child("other", "v"),
			want:   "*nope has no anchor before it",
			at:     position.Position{Line: 1, Col: 7},
			reason: paths.ErrAnchorMissing,
		},
		"alias before the anchor of its name": {
			input: stringtest.LinesLF(
				"b: *x",
				"a: &x",
				"  v: 1",
			),
			path:   paths.Doc().Child("b", "v"),
			want:   "*x has no anchor before it",
			at:     position.Position{Line: 0, Col: 3},
			reason: paths.ErrAnchorMissing,
		},
		"alias in a merge source before an anchor on a later element": {
			input:  "m: {<<: [{a: *x}, &x {v: 1}]}\n",
			path:   paths.Doc().Child("m", "a", "v"),
			want:   "*x has no anchor before it",
			at:     position.Position{Line: 0, Col: 13},
			reason: paths.ErrAnchorMissing,
		},
		"alias inside its own anchor through a tag": {
			input:  "a: &x !t *x\n",
			path:   paths.Doc().Child("a", "c"),
			want:   "*x forms a cycle",
			at:     position.Position{Line: 0, Col: 9},
			reason: paths.ErrAliasCycle,
		},
		"merge key through an alias inside its own anchor": {
			input: stringtest.LinesLF(
				"a: &x !t *x",
				"m:",
				"  <<: *x",
			),
			path:   paths.Doc().Child("m", "c"),
			want:   "*x forms a cycle",
			at:     position.Position{Line: 0, Col: 9},
			reason: paths.ErrAliasCycle,
		},
		"anchors whose tags alias each other": {
			// The alias *y comes before &y, so it does not name an anchor,
			// and resolution stops there.
			input:  "a: &x !t *y\nb: &y !t *x\n",
			path:   paths.Doc().Child("b", "c"),
			want:   "*y has no anchor before it",
			at:     position.Position{Line: 0, Col: 9},
			reason: paths.ErrAnchorMissing,
		},
		"alias inside its own mapping anchor": {
			input:  "b: &x {s: *x, t: 1}\n",
			path:   paths.Doc().Child("b", "s", "t"),
			want:   "*x forms a cycle",
			at:     position.Position{Line: 0, Col: 10},
			reason: paths.ErrAliasCycle,
		},
		"alias inside its own sequence anchor": {
			input:  "a: &a [1, *a]\n",
			path:   paths.Doc().Child("a").Index(1).Index(0),
			want:   "*a forms a cycle",
			at:     position.Position{Line: 0, Col: 10},
			reason: paths.ErrAliasCycle,
		},
		"alias inside its own anchor on a merge value": {
			input:  "x: {<<: &m {k: *m, j: 1}}\n",
			path:   paths.Doc().Child("x", "k", "j"),
			want:   "*m forms a cycle",
			at:     position.Position{Line: 0, Col: 15},
			reason: paths.ErrAliasCycle,
		},
		"alias inside its own anchor on a merge value after an earlier anchor of its name": {
			input:  "a: &m {j: 2}\nx: {<<: &m {k: *m, j: 1}}\n",
			path:   paths.Doc().Child("x", "k", "j"),
			want:   "*m forms a cycle",
			at:     position.Position{Line: 1, Col: 15},
			reason: paths.ErrAliasCycle,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := documentOf(t, tc.input)

			// Resolve in a goroutine so a loop that never returns fails
			// this test instead of stalling the run.
			errs := make(chan error, 3)

			go func() {
				_, err := paths.NewResolver(doc).Token(tc.path)
				errs <- err

				_, err = paths.NewResolver(doc).Node(tc.path)
				errs <- err

				_, err = paths.NewResolver(doc).Nodes(tc.path)
				errs <- err
			}()

			for range 3 {
				select {
				case err := <-errs:
					require.ErrorIs(t, err, paths.ErrAlias)
					require.ErrorIs(t, err, tc.reason)
					require.NotErrorIs(t, err, paths.ErrNotFound)
					assert.Contains(t, err.Error(), tc.want)
					assert.Equal(t, tc.at, aliasPosition(t, err))

				case <-time.After(10 * time.Second):
					require.FailNow(t, "path resolution did not return within 10s")
				}
			}
		})
	}
}

func TestResolver_Matches_UnresolvedAlias(t *testing.T) {
	t.Parallel()

	// A wildcard that reads through an alias that does not resolve fails
	// with an AliasError that carries the alias. A wildcard at an alias
	// that the decoder reads as null selects nothing there.
	tcs := map[string]struct {
		input string
		path  string
		// The position of the alias that does not resolve, for a path with
		// an error.
		at position.Position
		// The reason the alias does not resolve, or nil for a path without
		// an error.
		reason error
		want   []string
	}{
		"entry that holds an alias with no anchor": {
			input:  stringtest.LinesLF("a: *nope", "b: 1"),
			path:   "$.*",
			at:     position.Position{Line: 0, Col: 3},
			reason: paths.ErrAnchorMissing,
		},
		"alias with no anchor below the root": {
			input:  "a: {b: *nope}\n",
			path:   "$..*",
			at:     position.Position{Line: 0, Col: 7},
			reason: paths.ErrAnchorMissing,
		},
		"wildcard at an alias inside its own anchor": {
			input: "a: &x [*x, 1]\n",
			path:  "$.a[0][*]",
		},
		"wildcard at an alias of an anchor on a tagged alias inside it": {
			input: stringtest.LinesLF("a: {k: &x !t *x}", "b: *x"),
			path:  "$.b.*",
		},
		"recursive wildcard past an alias of an anchor on a tagged alias inside it": {
			input: stringtest.LinesLF("a: {k: &x !t *x}", "b: *x"),
			path:  "$.*..*",
			want:  []string{"$.a.k=!t *x"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			matches, err := paths.NewResolver(documentOf(t, tc.input)).Matches(paths.MustParse(tc.path))
			if tc.reason != nil {
				require.ErrorIs(t, err, paths.ErrAlias)
				require.ErrorIs(t, err, tc.reason)
				assert.Equal(t, tc.at, aliasPosition(t, err))

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, matchValues(matches))
		})
	}
}

// aliasPosition returns the position of the alias that err, an error that
// holds a paths.AliasError, names.
func aliasPosition(t *testing.T, err error) position.Position {
	t.Helper()

	var aliasErr *paths.AliasError

	require.ErrorAs(t, err, &aliasErr)

	pos, ok := aliasErr.Position()
	require.True(t, ok, "alias has no position")

	return pos
}

func TestWithReferenceAnchors(t *testing.T) {
	t.Parallel()

	// The reference document defines the anchors shared, key, and chain.
	// The anchor key holds the key "name", and chain reads key. The anchor
	// base merges shared, broken merges an alias that no reference
	// defines, and ca and cb merge each other. The anchor real holds a
	// real key with the text `<<`.
	refs := make(map[string]*ast.AnchorNode)

	ref := documentOf(t, stringtest.LinesLF(
		"shared: &shared {port: 1}",
		"&key name: 1",
		"chain: &chain !t *key",
		"base: &base {<<: *shared, host: h}",
		"broken: &broken {<<: *nope}",
		"ca: &ca {<<: *cb, a: 1}",
		"cb: &cb {<<: *ca, b: 2}",
		`lt: &lt "<<"`,
		"real: &real {*lt : x}",
	))
	for _, n := range ast.Filter(ast.AnchorType, ref) {
		anchor := requireAs[*ast.AnchorNode](t, n)
		refs[anchor.Name.GetToken().Value] = anchor
	}

	shared := paths.WithReferenceAnchors(func(name string) (ast.Node, bool) {
		anchor, ok := refs[name]
		if !ok {
			return nil, false
		}

		return anchor.Value, true
	})
	port := paths.Doc().Child("server", "port")

	tcs := map[string]struct {
		opt   paths.ResolverOption
		input string
		path  paths.Path
		// The text of the error, or empty for a path that resolves.
		want string
		// Whether the error wraps paths.ErrReferenceAlias.
		reference bool
	}{
		"path through an alias that reads a reference": {
			opt:       shared,
			input:     "server: *shared\n",
			path:      port,
			want:      "resolve $.server.port: alias reads a reference document: *shared",
			reference: true,
		},
		"path through a tagged alias that reads a reference": {
			opt:       shared,
			input:     "server: !t *shared\n",
			path:      port,
			want:      "resolve $.server.port: alias reads a reference document: *shared",
			reference: true,
		},
		"alias before the anchor of its name": {
			opt:       shared,
			input:     stringtest.LinesLF("server: *shared", "later: &shared {port: 1}"),
			path:      port,
			want:      "resolve $.server.port: alias reads a reference document: *shared",
			reference: true,
		},
		"path through a merge key that reads a reference": {
			opt:       shared,
			input:     "server: {<<: *shared}\n",
			path:      port,
			want:      "resolve $.server.port: alias reads a reference document: *shared",
			reference: true,
		},
		"alias that no reference defines": {
			opt:   shared,
			input: "server: *nope\n",
			path:  port,
			want:  "resolve $.server.port: alias does not resolve: *nope has no anchor before it",
		},
		"anchor of the document before the alias": {
			opt:   shared,
			input: stringtest.LinesLF("base: &shared {port: 1}", "server: *shared"),
			path:  port,
		},
		"nil function": {
			opt:   paths.WithReferenceAnchors(nil),
			input: "server: *shared\n",
			path:  port,
			want:  "resolve $.server.port: alias does not resolve: *shared has no anchor before it",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := paths.NewResolver(documentOf(t, tc.input), tc.opt)

			_, tokenErr := r.Token(tc.path)
			_, nodeErr := r.Node(tc.path)
			_, nodesErr := r.Nodes(tc.path)

			for _, err := range []error{tokenErr, nodeErr, nodesErr} {
				if tc.want == "" {
					require.NoError(t, err)

					continue
				}

				require.ErrorIs(t, err, paths.ErrAlias)
				assert.Equal(t, tc.reference, errors.Is(err, paths.ErrReferenceAlias))
				assert.EqualError(t, err, tc.want)
			}
		})
	}

	t.Run("path that ends at an alias that reads a reference", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			input string
			path  paths.Path
			// The text of the node that the path selects.
			want string
		}{
			"alias": {
				input: "server: *shared\n",
				path:  paths.Doc().Child("server"),
				want:  "*shared",
			},
			"tagged alias": {
				input: "server: !t *shared\n",
				path:  paths.Doc().Child("server"),
				want:  "!t *shared",
			},
			"anchored and tagged alias": {
				// The path looks through the anchor and stops at the tag,
				// as it does for any tagged value.
				input: "server: &s !t *shared\n",
				path:  paths.Doc().Child("server"),
				want:  "!t *shared",
			},
			"alias of the document that leads to one": {
				// The content of the anchor of the document lies at the
				// anchor, as it does for any alias.
				input: stringtest.LinesLF("x: &x !t *shared", "server: *x"),
				path:  paths.Doc().Child("server"),
				want:  "!t *shared",
			},
			"element of a sequence": {
				input: "items: [*shared, {port: 1}]\n",
				path:  paths.Doc().Child("items").Index(0),
				want:  "*shared",
			},
			"root": {
				input: "*shared\n",
				path:  paths.Doc(),
				want:  "*shared",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				r := paths.NewResolver(documentOf(t, tc.input), shared)

				got, err := r.Node(tc.path)
				require.NoError(t, err)
				assert.Equal(t, tc.want, got.String())

				matches, err := r.Matches(tc.path)
				require.NoError(t, err)
				require.Len(t, matches, 1)
				assert.Same(t, got, matches[0].Node)
				assert.Equal(t, tc.path, matches[0].Path)

				nodes, err := r.Nodes(tc.path)
				require.NoError(t, err)
				assert.Equal(t, []ast.Node{got}, nodes)

				from, err := r.NodeFrom(got, paths.Current())
				require.NoError(t, err)
				assert.Same(t, got, from)

				// The content of the anchor lies in the reference
				// document, so every read below the alias fails.
				_, derefErr := r.Deref(got)
				_, belowErr := r.Node(tc.path.Child("port"))
				_, fromErr := r.NodeFrom(got, paths.Current().Child("port"))

				for _, err := range []error{derefErr, belowErr, fromErr} {
					require.ErrorIs(t, err, paths.ErrAlias)
					require.ErrorIs(t, err, paths.ErrReferenceAlias)
					assert.ErrorContains(t, err, "alias reads a reference document: *shared")
				}
			})
		}
	})

	t.Run("wildcard that lists an alias that reads a reference", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			input string
			path  string
			// Each match as its path and the text of its node.
			want []string
		}{
			"element of a sequence": {
				input: "items: [*shared, {port: 1}]\n",
				path:  "$.items[*]",
				want:  []string{"$.items[0]=*shared", "$.items[1]={port: 1}"},
			},
			"entry of a mapping": {
				input: stringtest.LinesLF("a: *shared", "b: 1"),
				path:  "$.*",
				want:  []string{"$.a=*shared", "$.b=1"},
			},
			"every value": {
				input: stringtest.LinesLF("a: *shared", "b: [1]"),
				path:  "$..*",
				want:  []string{"$.a=*shared", "$.b=[1]", "$.b[0]=1"},
			},
			"value of a name": {
				input: stringtest.LinesLF("a: {port: *shared}", "b: {port: 2}"),
				path:  "$..port",
				want:  []string{"$.a.port=*shared", "$.b.port=2"},
			},
			"name after a merge key that reads a reference": {
				// A control: the entry after the merge key wins over every
				// entry that the merge key brings in.
				input: stringtest.LinesLF("<<: *shared", "a:", "  port: 1"),
				path:  "$..port",
				want:  []string{"$.a.port=1"},
			},
			"every value after a merge key that reads a reference": {
				// A control: the walk leaves out the entries that a merge
				// key brings in.
				input: stringtest.LinesLF("<<: *shared", "a: {port: 1}"),
				path:  "$..*",
				want:  []string{"$.a={port: 1}", "$.a.port=1"},
			},
			"mapping beside a mapping that merges a reference": {
				// A control: the merge key does not hold an entry that the
				// walk visits.
				input: "items: [{<<: *shared}, {port: 1}]\n",
				path:  "$..port",
				want:  []string{"$.items[1].port=1"},
			},
			"entries of a mapping whose own keys hide the reference": {
				// The entry after the merge key wins over the one of the
				// reference, so `.*` does not list an entry of the
				// reference.
				input: stringtest.LinesLF("<<: *shared", "port: 2", "b: 1"),
				path:  "$.*",
				want:  []string{"$.port=2", "$.b=1"},
			},
			"name below an entry before a merge key that reads a reference": {
				// The reference does not hold a, so the entry of the
				// mapping wins.
				input: stringtest.LinesLF("a:", "  port: 1", "<<: *shared"),
				path:  "$..port",
				want:  []string{"$.a.port=1"},
			},
			"every value with an entry before a merge key that reads a reference": {
				input: stringtest.LinesLF("a: {port: 1}", "<<: *shared"),
				path:  "$..*",
				want:  []string{"$.a={port: 1}", "$.a.port=1"},
			},
			"entry of a nested mapping before a merge key that reads a reference": {
				input: stringtest.LinesLF("m:", "  a: {port: 1}", "  <<: *shared", "  c: {port: 2}"),
				path:  "$..port",
				want:  []string{"$.m.a.port=1", "$.m.c.port=2"},
			},
			"entry before a merge key whose reference holds its key": {
				// The entry of the mapping wins over the reference.
				input: stringtest.LinesLF("port: [1]", "<<: *shared"),
				path:  "$..*",
				want:  []string{"$.port=[1]", "$.port[0]=1"},
			},
			"mapping written in the sequence of a merge key that reads a reference": {
				// The reference does not hold a real `<<` key, so a path
				// through `<<` selects the merge key.
				input: "<<: [*shared, {port: 1}]\n",
				path:  "$..port",
				want:  []string{"$.<<[1].port=1"},
			},
			"merge key that reads a reference under the name of the merge key": {
				input: stringtest.LinesLF("<<: *shared", "b: 1"),
				path:  "$..'<<'",
				want:  []string{"$.<<=*shared"},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				matches, err := paths.NewResolver(documentOf(t, tc.input), shared).Matches(paths.MustParse(tc.path))
				require.NoError(t, err)
				assert.Equal(t, tc.want, matchValues(matches))
			})
		}
	})

	t.Run("wildcard that reads through an alias that reads a reference", func(t *testing.T) {
		t.Parallel()

		// A `.*` reads every merge key of its mapping, and a `[*]` after
		// the alias applies below it. The error names the alias.
		tcs := map[string]struct {
			input string
			path  string
			want  string
		}{
			"entries of a mapping that merges the reference": {
				input: stringtest.LinesLF("<<: *shared", "b: 1"),
				path:  "$.*",
				want:  "resolve $.*: alias reads a reference document: *shared",
			},
			"elements below the alias": {
				input: "items: *shared\n",
				path:  "$.items[*]",
				want:  "resolve $.items[*]: alias reads a reference document: *shared",
			},
			"entries below the alias": {
				input: stringtest.LinesLF("name: app", "server: *shared"),
				path:  "$.server.*",
				want:  "resolve $.server.*: alias reads a reference document: *shared",
			},
			"entries of a mapping that merges a reference it cannot read": {
				input: stringtest.LinesLF("<<: *broken", "b: 1"),
				path:  "$.*",
				want:  "resolve $.*: alias reads a reference document: *broken",
			},
			"mapping written in the sequence of a merge key that reads a reference": {
				// The reference brings in a real `<<` key, which a path
				// through `<<` then selects in place of the merge key.
				input: "<<: [*real, {port: 1}]\n",
				path:  "$..port",
				want:  "resolve $..port: alias reads a reference document: *real",
			},
			"merge key that reads a reference under the name of the merge key": {
				input: stringtest.LinesLF("<<: *real", "b: 1"),
				path:  "$..'<<'",
				want:  "resolve $..<<: alias reads a reference document: *real",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				_, err := paths.NewResolver(documentOf(t, tc.input), shared).Matches(paths.MustParse(tc.path))
				require.ErrorIs(t, err, paths.ErrReferenceAlias)
				assert.EqualError(t, err, tc.want)
			})
		}
	})

	t.Run("key of a mapping that merges a reference", func(t *testing.T) {
		t.Parallel()

		// A merge key that reads a reference document brings in the keys
		// of its mapping. A path through such a key fails at the alias,
		// and a path through any other key selects what the document
		// holds.
		tcs := map[string]struct {
			input string
			path  string
			// The text of the node that the path selects, or empty when
			// the path does not select one.
			want string
			// The text of the error that wraps paths.ErrReferenceAlias, or
			// empty when the path resolves or does not find a node.
			err string
		}{
			"key before the merge key": {
				input: stringtest.LinesLF("server:", "  name: web", "  <<: *shared"),
				path:  "$.server.name",
				want:  "web",
			},
			"key after the merge key": {
				input: stringtest.LinesLF("server:", "  <<: *shared", "  port: 2"),
				path:  "$.server.port",
				want:  "2",
			},
			"key that no file holds": {
				input: stringtest.LinesLF("server:", "  <<: *shared", "  name: web"),
				path:  "$.server.tls",
			},
			"key below a key that no file holds": {
				input: stringtest.LinesLF("server:", "  <<: *shared"),
				path:  "$.server.tls.cert",
			},
			"key before the merge key that the reference brings in too": {
				input: stringtest.LinesLF("server:", "  port: 2", "  <<: *shared"),
				path:  "$.server.port",
				want:  "2",
			},
			"key that the reference brings in": {
				input: stringtest.LinesLF("server:", "  name: web", "  <<: *shared"),
				path:  "$.server.port",
				err:   "resolve $.server.port: alias reads a reference document: *shared",
			},
			"key below a key that the reference brings in": {
				input: stringtest.LinesLF("server:", "  <<: *shared"),
				path:  "$.server.port.x",
				err:   "resolve $.server.port.x: alias reads a reference document: *shared",
			},
			"key that a merge key inside the reference brings in": {
				input: stringtest.LinesLF("server:", "  name: web", "  <<: *base"),
				path:  "$.server.port",
				err:   "resolve $.server.port: alias reads a reference document: *base",
			},
			"key that neither the reference nor its sources hold": {
				input: stringtest.LinesLF("server:", "  name: web", "  <<: *base"),
				path:  "$.server.name",
				want:  "web",
			},
			"key of the mapping beside a reference that merges an alias that no reference defines": {
				input: stringtest.LinesLF("server:", "  name: web", "  <<: *broken"),
				path:  "$.server.name",
				want:  "web",
			},
			"reference that merges an alias that no reference defines": {
				input: stringtest.LinesLF("server:", "  name: web", "  <<: *broken"),
				path:  "$.server.port",
				err:   "resolve $.server.port: alias reads a reference document: *broken",
			},
			"merge keys of the reference that lead back to each other": {
				input: stringtest.LinesLF("server:", "  name: web", "  <<: *ca"),
				path:  "$.server.name",
				want:  "web",
			},
			"key that a merge key of the reference leads to": {
				input: stringtest.LinesLF("server:", "  name: web", "  <<: *ca"),
				path:  "$.server.b",
				err:   "resolve $.server.b: alias reads a reference document: *ca",
			},
			"source of the document after a source of the reference": {
				input: stringtest.LinesLF("server:", "  <<: [*shared, {port: 2, tls: on}]"),
				path:  "$.server.port",
				err:   "resolve $.server.port: alias reads a reference document: *shared",
			},
			"key that only a source of the document after the reference holds": {
				input: stringtest.LinesLF("server:", "  <<: [*shared, {port: 2, tls: on}]"),
				path:  "$.server.tls",
				want:  "on",
			},
			"source of the reference after a source of the document": {
				input: stringtest.LinesLF("server:", "  <<: [{port: 2, tls: on}, *shared]"),
				path:  "$.server.tls",
				want:  "on",
			},
			"alias of the document that leads to the reference": {
				input: stringtest.LinesLF("x: &x !t *shared", "server:", "  name: web", "  <<: *x"),
				path:  "$.server.name",
				want:  "web",
			},
			"real key with the text of a merge key": {
				input: stringtest.LinesLF("server:", "  <<: *real"),
				path:  "$.server.'<<'",
				err:   "resolve $.server.<<: alias reads a reference document: *real",
			},
			"merge key that the reference does not hide": {
				input: stringtest.LinesLF("server:", "  <<: *shared"),
				path:  "$.server.'<<'",
				want:  "*shared",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				got, err := paths.NewResolver(documentOf(t, tc.input), shared).Node(paths.MustParse(tc.path))

				switch {
				case tc.err != "":
					require.ErrorIs(t, err, paths.ErrReferenceAlias)
					require.EqualError(t, err, tc.err)

				case tc.want == "":
					require.ErrorIs(t, err, paths.ErrNotFound)
				default:
					require.NoError(t, err)
					assert.Equal(t, tc.want, got.String())
				}
			})
		}
	})

	t.Run("entry of a mapping that merges a reference", func(t *testing.T) {
		t.Parallel()

		r := paths.NewResolver(documentOf(t, stringtest.LinesLF("name: web", "<<: *shared")), shared)

		root, err := r.Node(paths.Doc())
		require.NoError(t, err)

		entry, err := r.Entry(root, "name")
		require.NoError(t, err)
		assert.Equal(t, "web", entry.Value.String())

		_, err = r.Entry(root, "tls")
		require.ErrorIs(t, err, paths.ErrNotFound)

		_, err = r.Entry(root, "port")
		require.ErrorIs(t, err, paths.ErrReferenceAlias)
		require.EqualError(t, err, `entry "port": alias reads a reference document: *shared`)
	})

	t.Run("merge sources of a mapping that merges a reference", func(t *testing.T) {
		t.Parallel()

		r := paths.NewResolver(documentOf(t, stringtest.LinesLF("name: web", "<<: [{a: 1}, *shared]")), shared)

		root, err := r.Node(paths.Doc())
		require.NoError(t, err)

		// MergeSources returns mappings of the document alone.
		_, err = r.MergeSources(root)
		require.ErrorIs(t, err, paths.ErrReferenceAlias)
	})

	t.Run("merge sources with references of a mapping that merges a reference", func(t *testing.T) {
		t.Parallel()

		r := paths.NewResolver(documentOf(t, stringtest.LinesLF("name: web", "<<: [{a: 1}, *shared]")), shared)

		root, err := r.Node(paths.Doc())
		require.NoError(t, err)

		sources, err := r.MergeSourcesWithReferences(root)
		require.NoError(t, err)
		require.Len(t, sources, 2)
		assert.Equal(t, "{a: 1}", sources[0].String())
		assert.Same(t, requireAs[*ast.MappingNode](t, refs["shared"].Value), sources[1])
	})

	t.Run("alias key that reads a reference", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			input string
			// The name of the key of the entry at the path $.m.name, or ""
			// when the key does not have a name.
			want string
		}{
			"block mapping": {
				input: stringtest.LinesLF("m:", "  *key : 2"),
				want:  "name",
			},
			"flow mapping": {
				input: "m: {x: 1, *key : 2}\n",
				want:  "name",
			},
			"explicit key": {
				input: stringtest.LinesLF("m:", "  ? *key", "  : 2"),
				want:  "name",
			},
			"alias of the reference document that reads another": {
				input: stringtest.LinesLF("m:", "  *chain : 2"),
				want:  "name",
			},
			"alias of the document that leads to one": {
				input: stringtest.LinesLF("x: &x !t *key", "m:", "  *x : 2"),
				want:  "name",
			},
			"anchor of the document before the alias": {
				input: stringtest.LinesLF("&key other: 1", "m:", "  *key : 2"),
			},
			"alias that no reference defines": {
				input: stringtest.LinesLF("m:", "  *nope : 2"),
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := documentOf(t, tc.input)
				r := paths.NewResolver(doc, shared)

				m, err := r.Node(paths.Doc().Child("m"))
				require.NoError(t, err)

				entries := requireAs[*ast.MappingNode](t, m).Values
				key, named := r.KeyName(entries[len(entries)-1].Key)

				got, err := r.Node(paths.Doc().Child("m", "name"))
				if tc.want == "" {
					assert.False(t, named && key == "name")
					require.ErrorIs(t, err, paths.ErrNotFound)

					return
				}

				assert.True(t, named)
				assert.Equal(t, tc.want, key)
				require.NoError(t, err)
				assert.Equal(t, "2", got.String())
			})
		}
	})

	t.Run("anchor of an alias that reads a reference", func(t *testing.T) {
		t.Parallel()

		doc := documentOf(t, "server: *shared\n")
		alias := requireAs[*ast.AliasNode](t, requireAs[*ast.MappingNode](t, doc.Body).Values[0].Value)

		_, err := paths.NewResolver(doc, shared).Anchor(alias)
		require.ErrorIs(t, err, paths.ErrAlias)
		require.ErrorIs(t, err, paths.ErrReferenceAlias)
		require.EqualError(t, err, "anchor: alias reads a reference document: *shared")
	})
}

func TestResolver_HandBuiltAST(t *testing.T) {
	t.Parallel()

	// The parser never produces these trees, but Node and Token accept any
	// *ast.DocumentNode, so a mutated tree must error rather than panic.
	t.Run("alias without a name", func(t *testing.T) {
		t.Parallel()

		doc := documentOf(t, "a: 1\n")

		mapping := requireAs[*ast.MappingNode](t, doc.Body)

		mapping.Values[0].Value = &ast.AliasNode{}

		_, err := paths.NewResolver(doc).Node(paths.Doc().Child("a"))
		require.ErrorIs(t, err, paths.ErrAlias)
		assert.Contains(t, err.Error(), "alias has no name")

		_, err = paths.NewResolver(doc).Token(paths.Doc().Child("a", "b"))
		require.ErrorIs(t, err, paths.ErrAlias)
	})

	t.Run("entry without a key", func(t *testing.T) {
		t.Parallel()

		doc := documentOf(t, "a: 1\n")

		mapping := requireAs[*ast.MappingNode](t, doc.Body)

		mapping.Values[0].Key = nil

		tk, err := paths.NewResolver(doc).Token(paths.Doc())
		require.NoError(t, err)
		assert.Equal(t, mapping.Values[0].GetToken(), tk)

		// An entry without a key does not have a name, so not even the
		// empty name selects it.
		_, err = paths.NewResolver(doc).Token(paths.Doc().Child("").Key())
		require.ErrorIs(t, err, paths.ErrNotFound)
	})
}

// mapNode builds a mapping node from entries, for a tree the parser never
// produces.
func mapNode(entries ...*ast.MappingValueNode) *ast.MappingNode {
	return &ast.MappingNode{Values: entries}
}

// mapEntry builds a mapping entry from key and value.
func mapEntry(key ast.MapKeyNode, value ast.Node) *ast.MappingValueNode {
	return &ast.MappingValueNode{Key: key, Value: value}
}

// strNode builds a string node with the text value and no token.
func strNode(value string) *ast.StringNode {
	return &ast.StringNode{Value: value}
}

func TestResolver_Node_HandBuiltTree(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		body ast.Node
		path paths.Path
		err  error
	}{
		"nil mapping entry": {
			body: mapNode(nil),
			path: paths.Doc().Child("a"),
			err:  paths.ErrNotFound,
		},
		"nil entry beside a real one": {
			body: mapNode(nil, mapEntry(strNode("a"), strNode("1"))),
			path: paths.Doc().Child("b"),
			err:  paths.ErrNotFound,
		},
		"key without a token": {
			body: mapNode(mapEntry(&ast.IntegerNode{}, strNode("1"))),
			path: paths.Doc().Child("a"),
			err:  paths.ErrNotFound,
		},
		"alias name holding a typed nil": {
			body: mapNode(mapEntry(strNode("a"), &ast.AliasNode{Value: (*ast.StringNode)(nil)})),
			path: paths.Doc().Child("a"),
			err:  paths.ErrAlias,
		},
		"anchor name without a token": {
			body: mapNode(mapEntry(strNode("a"), &ast.AnchorNode{Name: &ast.StringNode{}, Value: strNode("1")})),
			path: paths.Doc().Child("a", "b"),
			err:  paths.ErrNotFound,
		},
		"entry without a value": {
			body: mapNode(mapEntry(strNode("a"), nil)),
			path: paths.Doc().Child("a", "b"),
			err:  paths.ErrNotFound,
		},
		"path ending at an entry without a value": {
			body: mapNode(mapEntry(strNode("a"), nil)),
			path: paths.Doc().Child("a"),
			err:  paths.ErrNotFound,
		},
		"key holding a typed nil": {
			body: mapNode(mapEntry((*ast.StringNode)(nil), strNode("1"))),
			path: paths.Doc().Child("a"),
			err:  paths.ErrNotFound,
		},
		"key holding a typed nil anchor": {
			body: mapNode(mapEntry((*ast.AnchorNode)(nil), strNode("1"))),
			path: paths.Doc().Child("a"),
			err:  paths.ErrNotFound,
		},
		"key holding a typed nil tag": {
			body: mapNode(mapEntry((*ast.TagNode)(nil), strNode("1"))),
			path: paths.Doc().Child("a"),
			err:  paths.ErrNotFound,
		},
		"key holding a typed nil explicit key": {
			body: mapNode(mapEntry((*ast.MappingKeyNode)(nil), strNode("1"))),
			path: paths.Doc().Child("a"),
			err:  paths.ErrNotFound,
		},
		"explicit key wrapping a typed nil anchor": {
			body: mapNode(mapEntry(&ast.MappingKeyNode{Value: (*ast.AnchorNode)(nil)}, strNode("1"))),
			path: paths.Doc().Child("a"),
			err:  paths.ErrNotFound,
		},
		"child of a typed nil mapping": {
			body: mapNode(mapEntry(strNode("a"), (*ast.MappingNode)(nil))),
			path: paths.Doc().Child("a", "b"),
			err:  paths.ErrNotFound,
		},
		"index of a typed nil sequence": {
			body: mapNode(mapEntry(strNode("a"), (*ast.SequenceNode)(nil))),
			path: paths.Doc().Child("a").Index(0),
			err:  paths.ErrNotFound,
		},
		"path ending at a typed nil anchor": {
			body: mapNode(mapEntry(strNode("a"), (*ast.AnchorNode)(nil))),
			path: paths.Doc().Child("a"),
			err:  paths.ErrNotFound,
		},
		"child of a typed nil anchor": {
			body: mapNode(mapEntry(strNode("a"), (*ast.AnchorNode)(nil))),
			path: paths.Doc().Child("a", "b"),
			err:  paths.ErrNotFound,
		},
		"child of a typed nil tag": {
			body: mapNode(mapEntry(strNode("a"), (*ast.TagNode)(nil))),
			path: paths.Doc().Child("a", "b"),
			err:  paths.ErrNotFound,
		},
		"merge of a typed nil mapping": {
			body: mapNode(mapEntry(
				&ast.MergeKeyNode{},
				&ast.SequenceNode{BaseNode: &ast.BaseNode{}, Values: []ast.Node{(*ast.MappingNode)(nil)}},
			)),
			path: paths.Doc().Child("b"),
			err:  paths.ErrNotFound,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := &ast.DocumentNode{Body: tc.body}

			_, err := paths.NewResolver(doc).Node(tc.path)
			require.ErrorIs(t, err, tc.err)
		})
	}
}

func TestResolver_Matches_HandBuiltTree(t *testing.T) {
	t.Parallel()

	shared := strNode("1")
	sharedMap := mapNode(mapEntry(strNode("x"), shared))
	sharedSeq := &ast.SequenceNode{Values: []ast.Node{shared}}

	// Each value of this mapping is a typed nil, which does not hold a
	// node to list.
	typedNils := mapNode(
		mapEntry(strNode("m"), (*ast.MappingNode)(nil)),
		mapEntry(strNode("s"), (*ast.SequenceNode)(nil)),
		mapEntry(strNode("a"), (*ast.AnchorNode)(nil)),
		mapEntry(strNode("t"), (*ast.TagNode)(nil)),
	)

	tcs := map[string]struct {
		body ast.Node
		path string
		want []string
	}{
		"recursive keys of entries without a value": {
			body: mapNode(
				mapEntry(strNode("a"), nil),
				mapEntry(strNode("b"), mapNode(
					mapEntry(strNode("a"), nil),
				)),
			),
			path: "$..a~",
			want: []string{"$.a~", "$.b.a~"},
		},
		"entries sharing a value node": {
			body: mapNode(
				mapEntry(strNode("c"), mapNode(mapEntry(strNode("x"), shared))),
				mapEntry(strNode("d"), mapNode(mapEntry(strNode("x"), shared))),
			),
			path: "$..x",
			want: []string{"$.c.x", "$.d.x"},
		},
		"keys of entries sharing a value node": {
			body: mapNode(
				mapEntry(strNode("c"), mapNode(mapEntry(strNode("x"), shared))),
				mapEntry(strNode("d"), mapNode(mapEntry(strNode("x"), shared))),
			),
			path: "$..x~",
			want: []string{"$.c.x~", "$.d.x~"},
		},
		"every entry sharing a value node": {
			body: mapNode(
				mapEntry(strNode("c"), shared),
				mapEntry(strNode("d"), shared),
			),
			path: "$..*",
			want: []string{"$.c", "$.d"},
		},
		"elements sharing a value node": {
			body: mapNode(
				mapEntry(strNode("s"), &ast.SequenceNode{Values: []ast.Node{shared, shared}}),
			),
			path: "$..*",
			want: []string{"$.s", "$.s[0]", "$.s[1]"},
		},
		// A walk lists each entry and each element of a shared node once,
		// at the first place it reaches them.
		"entries of a mapping two entries share": {
			body: mapNode(
				mapEntry(strNode("c"), sharedMap),
				mapEntry(strNode("d"), sharedMap),
			),
			path: "$..*",
			want: []string{"$.c", "$.c.x", "$.d"},
		},
		"elements of a sequence two entries share": {
			body: mapNode(
				mapEntry(strNode("c"), sharedSeq),
				mapEntry(strNode("d"), sharedSeq),
			),
			path: "$..*",
			want: []string{"$.c", "$.c[0]", "$.d"},
		},
		// A `..name` selector passes the entries it cannot name.
		"recursive name past nil entries and keys with no name": {
			body: mapNode(
				nil,
				mapEntry(&ast.IntegerNode{}, mapNode(
					nil,
					mapEntry(&ast.IntegerNode{}, strNode("1")),
				)),
			),
			path: "$..b",
		},
		"nil entry and keys with no name": {
			body: mapNode(
				nil,
				mapEntry(nil, strNode("1")),
				mapEntry(&ast.IntegerNode{}, strNode("2")),
				mapEntry((*ast.StringNode)(nil), strNode("3")),
				mapEntry(&ast.MappingKeyNode{Value: (*ast.AnchorNode)(nil)}, strNode("4")),
				mapEntry(strNode("a"), strNode("5")),
			),
			path: "$.*",
			want: []string{"$.a"},
		},
		"entries without a value hold no node to list": {
			body: mapNode(
				mapEntry(strNode("a"), nil),
				mapEntry(strNode("b"), strNode("1")),
			),
			path: "$.*",
			want: []string{"$.b"},
		},
		"keys of every entry without a value": {
			body: mapNode(
				mapEntry(strNode("a"), nil),
				mapEntry(strNode("b"), nil),
			),
			path: "$.*~",
			want: []string{"$.a~", "$.b~"},
		},
		"merge of a typed nil mapping": {
			body: mapNode(
				mapEntry(
					&ast.MergeKeyNode{},
					&ast.SequenceNode{BaseNode: &ast.BaseNode{}, Values: []ast.Node{(*ast.MappingNode)(nil)}},
				),
				mapEntry(strNode("a"), strNode("1")),
			),
			path: "$.*",
			want: []string{"$.a"},
		},
		"merge key without a value": {
			body: mapNode(
				mapEntry(&ast.MergeKeyNode{}, nil),
				mapEntry(strNode("a"), strNode("1")),
			),
			path: "$.*",
			want: []string{"$.a"},
		},
		"merge source with a nil entry": {
			body: mapNode(
				mapEntry(&ast.MergeKeyNode{}, mapNode(
					nil,
					mapEntry(strNode("b"), strNode("1")),
				)),
				mapEntry(strNode("a"), strNode("2")),
			),
			path: "$.*",
			want: []string{"$.b", "$.a"},
		},
		"every element of a typed nil sequence": {body: typedNils, path: "$.s[*]"},
		"every entry of a typed nil mapping":    {body: typedNils, path: "$.m.*"},
		"every entry of each typed nil":         {body: typedNils, path: "$.*.*"},
		"recursive through typed nils":          {body: typedNils, path: "$..q"},
		"every node below typed nils":           {body: typedNils, path: "$..*"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := &ast.DocumentNode{Body: tc.body}
			path := paths.MustParse(tc.path)

			matches, err := paths.NewResolver(doc).Matches(path)
			require.NoError(t, err)
			assert.Equal(t, tc.want, matchPaths(matches))

			nodes, err := paths.NewResolver(doc).Nodes(path)
			require.NoError(t, err)
			assert.Len(t, nodes, len(tc.want))
		})
	}
}

func TestResolver_RedefinedAnchor(t *testing.T) {
	t.Parallel()

	// An alias refers to the last anchor of its name before it, so the *x
	// under b reaches `v: 1` and the *x under d reaches `v: 2`.
	doc := documentOf(t, stringtest.LinesLF(
		"a: &x",
		"  v: 1",
		"b: *x",
		"c: &x",
		"  v: 2",
		"d: *x",
	))

	// Each want names the token of the value of v and where it starts.
	tcs := map[string]struct {
		key  string
		want string
	}{
		"alias before the second anchor": {key: "b", want: "1@2:6"},
		"alias after the second anchor":  {key: "d", want: "2@5:6"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			tk, err := paths.NewResolver(doc).Token(paths.Doc().Child(tc.key, "v"))
			require.NoError(t, err)
			assert.Equal(t, tc.want, yamltest.TokenPlace(tk))

			node, err := paths.NewResolver(doc).Node(paths.Doc().Child(tc.key))
			require.NoError(t, err)

			mapping := requireAs[*ast.MappingNode](t, node)
			require.Len(t, mapping.Values, 1)

			assert.Equal(t, tc.want, yamltest.TokenPlace(mapping.Values[0].Value.GetToken()))
		})
	}

	t.Run("document decoder value matches the decoded document", func(t *testing.T) {
		t.Parallel()

		dd := yamltest.FirstDocument(t, stringtest.LinesLF("a: &x v1", "b: *x", "c: &x v2", "d: *x"))

		var decoded map[string]any

		require.NoError(t, dd.DecodeInto(t.Context(), &decoded))
		assert.Equal(t, map[string]any{"a": "v1", "b": "v1", "c": "v2", "d": "v2"}, decoded)

		for _, key := range []string{"b", "d"} {
			got, err := yamltest.At(t, dd, paths.Doc().Child(key)).Decode[string](t.Context())
			require.NoError(t, err)
			assert.Equal(t, decoded[key], got)
		}
	})

	t.Run("anchor of the same name inside the content", func(t *testing.T) {
		t.Parallel()

		// The inner anchor comes after the outer one in the text, so an
		// alias after both refers to it. Go-yaml records an anchor again
		// when it has read the content, so it reads the outer anchor.
		tcs := map[string]struct {
			decoded any
			input   string
			key     string
			want    string
		}{
			"mapping": {
				input:   "a: &y {b: &y 3}\nk: *y\n",
				key:     "k",
				want:    "3",
				decoded: uint64(3),
			},
			"sequence": {
				input:   "a: &y [1, &y 2]\nk: *y\n",
				key:     "k",
				want:    "2",
				decoded: uint64(2),
			},
			"two levels": {
				input:   "a: &y {b: &y {c: &y 3}}\nk: *y\n",
				key:     "k",
				want:    "3",
				decoded: uint64(3),
			},
			"anchor on a merge value": {
				input:   "a: {<<: &y {b: &y 3}}\nk: *y\n",
				key:     "k",
				want:    "3",
				decoded: uint64(3),
			},
			"merge of an aliased mapping": {
				input: stringtest.LinesLF(
					"base: &b {k: &x {j: &x 1}}",
					"m: {<<: *b}",
					"v: *x",
				),
				key:     "v",
				want:    "1",
				decoded: uint64(1),
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				dd := yamltest.FirstDocument(t, tc.input)

				node, err := paths.NewResolver(dd.DocumentAST()).Node(paths.Doc().Child(tc.key))
				require.NoError(t, err)
				assert.Equal(t, tc.want, node.String())

				got, err := yamltest.At(t, dd, paths.Doc().Child(tc.key)).Decode[any](t.Context())
				require.NoError(t, err)
				assert.Equal(t, tc.decoded, got)
			})
		}
	})
}

// TestResolver_GoYAMLAliasBinding checks documents in which the decoder
// of goccy/go-yaml binds an alias of a reused anchor name to another
// anchor than a decode of niceyaml does. The node at the path of the key
// decodes as the decode of niceyaml reads the key.
func TestResolver_GoYAMLAliasBinding(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		want   any
		wantUp any
		input  string
		key    string
	}{
		// Go-yaml reads the last other anchor of the name in the
		// document, even one after the alias.
		"alias after an anchor on a merge value": {
			input:  stringtest.LinesLF("m: {<<: &x {p: 1}}", "b: *x", "c: &x 2"),
			key:    "b",
			want:   map[string]any{"p": uint64(1)},
			wantUp: uint64(2),
		},
		"alias after an anchor on a merge value and an earlier anchor of its name": {
			input:  stringtest.LinesLF("a: &m {k: 1}", "b: {<<: &m {k: 2}}", "c: *m"),
			key:    "c",
			want:   map[string]any{"k": uint64(2)},
			wantUp: map[string]any{"k": uint64(1)},
		},
		// Go-yaml looks up each alias of the merged mapping again at the
		// merge key.
		"alias in a mapping that a merge key brings in": {
			input:  stringtest.LinesLF("k1: &k 1", "b: &b {v: *k}", "k2: &k 2", "m: {<<: *b}"),
			key:    "m",
			want:   map[string]any{"v": uint64(1)},
			wantUp: map[string]any{"v": uint64(2)},
		},
		// Go-yaml reads the anchors inside the merged mapping again at the
		// merge key.
		"alias after a merge of an earlier anchor of its name": {
			input:  stringtest.LinesLF("a: &x {c: &y 1}", "b: &y 2", "c: {<<: *x}", "d: *y"),
			key:    "d",
			want:   uint64(2),
			wantUp: uint64(1),
		},
		// Go-yaml records the outer anchor again after its content.
		"alias after an anchor that holds one of its name": {
			input:  stringtest.LinesLF("a: &x {w: 1, c: &x 2}", "b: *x"),
			key:    "b",
			want:   uint64(2),
			wantUp: map[string]any{"w": uint64(1), "c": uint64(2)},
		},
		// Go-yaml reads null, even after the inner anchor of the name.
		"alias inside the content of an anchor of its name": {
			input:  "r1: &x0 {z1: [&x0 d, *x0]}\n",
			key:    "r1",
			want:   map[string]any{"z1": []any{"d", "d"}},
			wantUp: map[string]any{"z1": []any{"d", nil}},
		},
		// Go-yaml reads the alias key as the anchor where the merge key
		// brings the mapping in.
		"alias key inside the content of its anchor": {
			input:  stringtest.LinesLF("b: &b {*b : 1}", "m: {<<: *b}"),
			key:    "m",
			want:   map[string]any{"null": uint64(1)},
			wantUp: map[string]any{"map[null:1]": uint64(1)},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dd := yamltest.FirstDocument(t, tc.input)

			var decoded map[string]any

			require.NoError(t, dd.DecodeInto(t.Context(), &decoded))
			assert.Equal(t, tc.want, decoded[tc.key])

			got, err := yamltest.At(t, dd, paths.Doc().Child(tc.key)).Decode[any](t.Context())
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)

			// Go-yaml reads b of the first document as {p: 1} when it
			// decodes into a map, so the test decodes into an interface.
			var decodedUp any

			require.NoError(t, yaml.Unmarshal([]byte(tc.input), &decodedUp))

			upMap, ok := decodedUp.(map[string]any)
			require.True(t, ok)
			assert.Equal(t, tc.wantUp, upMap[tc.key])
		})
	}
}

func TestResolver_Token_NotFound(t *testing.T) {
	t.Parallel()

	doc := documentOf(t, "name: test\nitems: [a, b]\n")

	tcs := map[string]paths.Path{
		"missing key":                     paths.Doc().Child("nope"),
		"child of scalar":                 paths.Doc().Child("name", "x"),
		"index of mapping":                paths.Doc().Index(0),
		"index of scalar":                 paths.Doc().Child("name").Index(0),
		"index out of range":              paths.Doc().Child("items").Index(2),
		"child of sequence":               paths.Doc().Child("items", "a"),
		"missing key then index":          paths.Doc().Child("nope").Index(0),
		"missing key then child":          paths.Doc().Child("nope", "deeper"),
		"index then missing child":        paths.Doc().Child("items").Index(0).Child("x"),
		"child after the key of the root": paths.Doc().Key().Child("name"),
		"index after the key of the root": paths.Doc().Key().Child("items").Index(0),
	}

	for name, path := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := paths.NewResolver(doc).Token(path)
			require.ErrorIs(t, err, paths.ErrNotFound)
			assert.Contains(t, err.Error(), path.String())

			_, err = paths.NewResolver(doc).Token(path.Key())
			require.ErrorIs(t, err, paths.ErrNotFound)

			_, err = paths.NewResolver(doc).Node(path)
			require.ErrorIs(t, err, paths.ErrNotFound)

			nodes, err := paths.NewResolver(doc).Nodes(path)
			require.NoError(t, err)
			assert.Empty(t, nodes)
		})
	}
}

func TestResolver_Nodes(t *testing.T) {
	t.Parallel()

	doc := documentOf(t, stringtest.Input(`
		items:
		  - name: a
		    tags: [x, y]
		  - name: b
		    tags: [z]
		meta:
		  name: c
		  nested:
		    name: d
		ref: &r
		  name: e
		alias: *r
		chain:
		  a:
		    a:
		      a: 1
		merged:
		  <<: *r
		nestseq:
		  a:
		    - a: [x, y]
		    - z
		aliased: [&s [p, q], [r], *s]
		refs: [*r, *r]
	`))

	tcs := map[string]struct {
		path string
		want []string
	}{
		"index all":                                       {path: "$.items[*].name", want: []string{"a", "b"}},
		"index all then index all":                        {path: "$.items[*].tags[*]", want: []string{"x", "y", "z"}},
		"index all on a mapping matches nothing":          {path: "$.meta[*]", want: []string{}},
		"child all":                                       {path: "$.ref.*", want: []string{"e"}},
		"child all then child":                            {path: "$.meta.*.name", want: []string{"d"}},
		"child all on a sequence matches nothing":         {path: "$.items.*", want: []string{}},
		"child all on a scalar matches nothing":           {path: "$.meta.name.*", want: []string{}},
		"index all then child all then index all":         {path: "$.items[*].*[*]", want: []string{"x", "y", "z"}},
		"child all through an alias":                      {path: "$.alias.*", want: []string{"e"}},
		"child all sees a merged entry":                   {path: "$.merged.*", want: []string{"e"}},
		"child all through aliases repeats the anchor":    {path: "$.refs[*].*", want: []string{"e", "e"}},
		"recursive then child all":                        {path: "$..nested.*", want: []string{"d"}},
		"recursive visits anchors once and skips aliases": {path: "$..name", want: []string{"a", "b", "c", "d", "e"}},
		"recursive below a child":                         {path: "$.meta..name", want: []string{"c", "d"}},
		"recursive then index":                            {path: "$..tags[0]", want: []string{"x", "z"}},
		// The inner ..a reaches the scalar 1 from two outer matches. The
		// mapping {a: 1} prints as its ":" token.
		"chained recursive yields each node once": {path: "$.chain..a..a", want: []string{":", "1"}},
		// The mapping {a: [x, y]} prints as its ":" token.
		"recursive then index all keeps document order": {path: "$.nestseq..a[*]", want: []string{":", "x", "y", "z"}},
		"index all through an alias keeps path order": {
			path: "$.aliased[*][*]",
			want: []string{"p", "q", "r", "p", "q"},
		},
		"index all through aliases repeats the anchor":  {path: "$.refs[*].name", want: []string{"e", "e"}},
		"recursive looks through an alias at its start": {path: "$.alias..name", want: []string{"e"}},
		"recursive skips alias merge sources":           {path: "$.merged..name", want: []string{}},
		"single match":                                  {path: "$.meta.name", want: []string{"c"}},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			nodes, err := paths.NewResolver(doc).Nodes(paths.MustParse(tc.path))
			require.NoError(t, err)

			got := make([]string, 0, len(nodes))
			for _, n := range nodes {
				got = append(got, n.GetToken().Value)
			}

			assert.Equal(t, tc.want, got)
		})
	}
}

// missingFirst returns the document of [yamltest.WideMerge], except that
// its merge list starts with an alias that does not resolve. A lookup of
// each key of m stops at that alias.
func missingFirst(n int) string {
	return strings.Replace(yamltest.WideMerge(n), "<<: [", "<<: [*missing, ", 1)
}

// mergedRecords returns a document that holds as many mappings as sources,
// named d0 and up, and the sequence items of n mappings. Each of those
// holds the key name, then as many more keys of its own as keys. It then
// holds a merge key that lists an alias to each of the d mappings. A
// lookup of each key of a record reads that list. So a `..name` walk reads
// the same multiple of the nodes of the document however large n is.
func mergedRecords(n, sources, keys int) string {
	var (
		sb      strings.Builder
		aliases []string
	)

	for i := range sources {
		fmt.Fprintf(&sb, "d%d: &d%d {p%d: 0}\n", i, i, i)

		aliases = append(aliases, fmt.Sprintf("*d%d", i))
	}

	sb.WriteString("items:\n")

	for i := range n {
		fmt.Fprintf(&sb, "  - name: r%d\n", i)

		for k := range keys {
			fmt.Fprintf(&sb, "    k%d: %d\n", k, k)
		}

		sb.WriteString("    <<: [" + strings.Join(aliases, ", ") + "]\n")
	}

	return sb.String()
}

func TestResolver_Matches_AliasFanOut(t *testing.T) {
	t.Parallel()

	// The document of aliasList holds n scalars under the key a and n
	// aliases to a under the key b, so $.b[*][*] selects n*n nodes.
	aliasList := func(n int) string {
		return stringtest.LinesLF(
			"a: &a "+yamltest.FlowSequence("x", n),
			"b: "+yamltest.FlowSequence("*a", n),
		)
	}

	// The document of aliasMap holds n entries under the key a and n
	// entries that are aliases to a under the key b, so $.b.*.* selects
	// n*n nodes.
	aliasMap := func(n int) string {
		var entries, aliases []string

		for i := range n {
			entries = append(entries, fmt.Sprintf("k%d: x", i))
			aliases = append(aliases, fmt.Sprintf("j%d: *a", i))
		}

		return stringtest.LinesLF(
			"a: &a {"+strings.Join(entries, ", ")+"}",
			"b: {"+strings.Join(aliases, ", ")+"}",
		)
	}

	tcs := map[string]struct {
		err   error
		input string
		path  string
		want  int
	}{
		"wide mapping of aliases": {
			input: aliasMap(1000),
			path:  "$.b.*.*",
			err:   paths.ErrExcessiveAliasing,
		},
		"small mapping of aliases": {
			input: aliasMap(10),
			path:  "$.b.*.*",
			want:  100,
		},
		"nested alias levels": {
			input: yamltest.AliasLevels(5),
			path:  "$.a[5][*][*][*][*][*]",
			err:   paths.ErrExcessiveAliasing,
		},
		"wide list of aliases": {
			input: aliasList(500),
			path:  "$.b[*][*]",
			err:   paths.ErrExcessiveAliasing,
		},
		"few alias levels": {
			input: yamltest.AliasLevels(2),
			path:  "$.a[2][*][*]",
			want:  100,
		},
		"short list of aliases": {
			input: aliasList(10),
			path:  "$.b[*][*]",
			want:  100,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assertMatchCount(t, tc.input, tc.path, tc.want, tc.err)
		})
	}
}

// assertMatchCount asserts that the path expression expr selects want
// nodes in the first document of input. When wantErr is set, it asserts
// instead that Matches and Nodes fail with it, as Node does for a path
// without a wildcard.
func assertMatchCount(t *testing.T, input, expr string, want int, wantErr error) {
	t.Helper()

	doc := documentOf(t, input, yamltest.NoSizeLimits()...)
	path := paths.MustParse(expr)

	matches, err := paths.NewResolver(doc).Matches(path)
	if wantErr == nil {
		require.NoError(t, err)
		assert.Len(t, matches, want)

		return
	}

	require.ErrorIs(t, err, wantErr)

	_, err = paths.NewResolver(doc).Nodes(path)
	require.ErrorIs(t, err, wantErr)

	// Node takes only a path without a wildcard.
	_, err = paths.NewResolver(doc).Node(path)
	if !errors.Is(err, paths.ErrWildcard) {
		require.ErrorIs(t, err, wantErr)
	}
}

func TestResolver_Matches_MergeLookups(t *testing.T) {
	t.Parallel()

	// The document of mergeChain holds the mappings b0 through b<n-1>.
	// Each later mapping holds a key of its own and then merges the one
	// before it. So a lookup of a key that none of them hold reads every
	// mapping below the one it starts in.
	mergeChain := func(n int) string {
		var sb strings.Builder

		sb.WriteString("b0: &b0 {x0: 0}\n")

		for i := 1; i < n; i++ {
			fmt.Fprintf(&sb, "b%d: &b%d {x%d: %d, <<: *b%d}\n", i, i, i, i, i-1)
		}

		return sb.String()
	}

	// The document of inlineChain does not hold any aliases. Its mapping m
	// holds n keys and then a merge key whose value nests n merge keys
	// inline.
	inlineChain := func(n int) string {
		return "m:\n" + yamltest.GenerateLines(n, "  k%[1]d: %[1]d") +
			"  <<: " + strings.Repeat("{<<: ", n) + "{z: 0}" + strings.Repeat("}", n) + "\n"
	}

	// The document of aliasChain adds to mergeChain the key l, which lists
	// n aliases to the last mapping of the chain.
	aliasChain := func(n int) string {
		return mergeChain(n) + "l: " + yamltest.FlowSequence(fmt.Sprintf("*b%d", n-1), n) + "\n"
	}

	// The document of aliasWideMergeOf holds the mapping x, which merges n
	// times item and then each element of tail. It also holds the key l,
	// which lists n aliases to x. The document of aliasWideMerge merges n
	// aliases to the mapping a.
	aliasWideMergeOf := func(n int, item string, tail ...string) string {
		return stringtest.LinesLF(
			"a: &a {z: 0}",
			"x: &x {<<: "+yamltest.FlowSequence(item, n, tail...)+"}",
			"l: "+yamltest.FlowSequence("*x", n),
		)
	}

	aliasWideMerge := func(n int) string {
		return aliasWideMergeOf(n, "*a")
	}

	// The document of sharedMerge holds the sequence s of n aliases to the
	// mapping a, and the mapping d, which merges n inline mappings that
	// each merge s. One lookup in d reads s once for each of them.
	sharedMerge := func(n int) string {
		return stringtest.LinesLF(
			"a: &a {z: 0}",
			"s: &s "+yamltest.FlowSequence("*a", n),
			"d: {<<: "+yamltest.FlowSequence("{<<: *s}", n)+"}",
		)
	}

	tcs := map[string]struct {
		err   error
		input string
		path  string
		want  int
	}{
		"recursive key over a merge chain": {
			input: mergeChain(2000),
			path:  "$..nope",
			err:   paths.ErrExcessiveMerging,
		},
		"recursive key over an inline merge chain": {
			input: inlineChain(2000),
			path:  "$..nope",
			err:   paths.ErrExcessiveMerging,
		},
		"child key of each alias to a merge chain": {
			input: aliasChain(2000),
			path:  "$.l[*].nope",
			err:   paths.ErrExcessiveMerging,
		},
		// The mapping m does not write a key, so the walk looks up only
		// `<<` at its merge key, which reads the list one time.
		"recursive key over a merge of many aliases": {
			input: yamltest.WideMerge(2000),
			path:  "$..nope",
			want:  0,
		},
		"child key of each alias to a merge of many scalars": {
			input: aliasWideMergeOf(2000, "0"),
			path:  "$.l[*].nope",
			err:   paths.ErrExcessiveMerging,
		},
		"child key of each alias to a wide merge": {
			input: aliasWideMerge(2000),
			path:  "$.l[*].nope",
			err:   paths.ErrExcessiveMerging,
		},
		"child key over many merges of one sequence": {
			input: sharedMerge(1000),
			path:  "$.d.nope",
			err:   paths.ErrExcessiveMerging,
		},
		"every entry over a merge chain": {
			input: mergeChain(2000),
			path:  "$.b1999.*",
			err:   paths.ErrExcessiveMerging,
		},
		"every entry over a merge of many aliases": {
			input: yamltest.WideMerge(2000),
			path:  "$.m.*",
			err:   paths.ErrExcessiveMerging,
		},
		"every entry of each alias to a wide merge": {
			input: aliasWideMerge(2000),
			path:  "$.l[*].*",
			err:   paths.ErrExcessiveMerging,
		},
		"every node over a merge chain": {
			input: mergeChain(2000),
			path:  "$..*",
			err:   paths.ErrExcessiveMerging,
		},
		"every node over an inline merge chain": {
			input: inlineChain(2000),
			path:  "$..*",
			err:   paths.ErrExcessiveMerging,
		},
		// The walk lists the keys of b where b writes them, and it does
		// not look them up in m.
		"every node over a merge of many aliases": {
			input: yamltest.WideMerge(2000),
			path:  "$..*",
			want:  2004,
		},
		"every node over a short merge chain": {
			input: mergeChain(10),
			path:  "$..*",
			want:  20,
		},
		"every node over a merge of a few aliases": {
			input: yamltest.WideMerge(10),
			path:  "$..*",
			want:  14,
		},
		// The lookups of this walk read as many nodes under merge keys as
		// those of a `..name` walk do.
		"every node over many records that merge one list": {
			input: mergedRecords(400, 100, 100),
			path:  "$..*",
			want:  41001,
		},
		"every entry over a short merge chain": {
			input: mergeChain(10),
			path:  "$.b9.*",
			want:  10,
		},
		"every entry over a merge of a few aliases": {
			input: yamltest.WideMerge(10),
			path:  "$.m.*",
			want:  11,
		},
		"every entry of each alias to a narrow merge": {
			input: aliasWideMerge(10),
			path:  "$.l[*].*",
			want:  10,
		},
		"recursive key over a short merge chain": {
			input: mergeChain(10),
			path:  "$..x5",
			want:  1,
		},
		"child key of each alias to a short merge chain": {
			input: aliasChain(10),
			path:  "$.l[*].x0",
			want:  10,
		},
		"recursive key over a merge of a few aliases": {
			input: yamltest.WideMerge(10),
			path:  "$..0x1005",
			want:  1,
		},
		"recursive key over a merge of a few aliases and a missing one": {
			input: yamltest.WideMergeOf(10, "*a", "*missing"),
			path:  "$..0x1005",
			want:  1,
		},
		"recursive key over a merge that lists a missing alias first": {
			input: missingFirst(10),
			path:  "$..0x1005",
			want:  1,
		},
		"recursive key over a wide merge that lists a missing alias first": {
			input: missingFirst(2000),
			path:  "$..nope",
			want:  0,
		},
		"child key of each alias to a narrow merge": {
			input: aliasWideMerge(10),
			path:  "$.l[*].z",
			want:  10,
		},
		"child key over a few merges of one sequence": {
			input: sharedMerge(10),
			path:  "$.d.z",
			want:  1,
		},
		// The lookups of this walk read more than 4 million nodes under
		// merge keys, which is about 20 times the nodes of the document.
		"recursive key over many records that merge one list": {
			input: mergedRecords(400, 100, 100),
			path:  "$..name",
			want:  400,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assertMatchCount(t, tc.input, tc.path, tc.want, tc.err)
		})
	}
}

func TestResolver_Node_NestedMergeLists(t *testing.T) {
	t.Parallel()

	// The mapping c merges a list of three sources. The middle one, b,
	// merges a list of its own, and the last source of that list merges a
	// longer list. A lookup in c searches each list from its first source
	// on. So it searches the earlier sources of the two shorter lists
	// before the longest list. It searches the longest list before the
	// last source of c.
	doc := documentOf(t, stringtest.Input(`
		a: &a {k: A}
		b: &b
		  <<:
		    - {j: J}
		    - {i: I}
		    - <<: [*a, *a, *a, *a, *a, *a, *a, *a, *a, *a, *a, *a, *a, *a, *a, *a]
		c: &c
		  own: C
		  <<: [{h: H}, *b, {g: G}]
		l: [*c, *c, *c]
	`))

	tcs := map[string]struct {
		err  error
		name string
		want string
	}{
		"key of the last source":                     {name: "g", want: "G"},
		"key of the longest list":                    {name: "k", want: "A"},
		"key of a source before the longest list":    {name: "i", want: "I"},
		"key of the first source of the middle list": {name: "j", want: "J"},
		"key of the first source":                    {name: "h", want: "H"},
		"key of the mapping itself":                  {name: "own", want: "C"},
		"key that no source holds":                   {name: "nope", err: paths.ErrNotFound},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			node, err := paths.NewResolver(doc).Node(paths.Doc().Child("c", tc.name))
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, node.String())

			// The `[*]` selector shares one lookup state among the lookups
			// in each element, and each of them finds the same entry.
			nodes, err := paths.NewResolver(doc).Nodes(paths.Doc().Child("l").IndexAll().Child(tc.name))
			require.NoError(t, err)
			require.Len(t, nodes, 3)

			for _, n := range nodes {
				assert.Same(t, node, n)
			}
		})
	}
}

func TestResolver_Token_Keys(t *testing.T) {
	t.Parallel()

	doc := documentOf(t, stringtest.Input(`
		"quoted key": 1
		'single': 2
		plain.dotted: 3
		7: 4
		? complex
		: 5
		empty: {}
		none: []
		!!str tagged: 6
		&k anchored: 7
		base: &kk aliased_name
		*kk : 8
		? |
		  block
		: 9
	`))

	tcs := map[string]struct {
		path string
		want string
	}{
		"double quoted key": {path: "$.'quoted key'", want: "1"},
		"single quoted key": {path: "$.single", want: "2"},
		"dotted key":        {path: "$.'plain.dotted'", want: "3"},
		"integer key":       {path: "$.7", want: "4"},
		"explicit key":      {path: "$.complex", want: "5"},
		"explicit key target is the key itself, not the indicator": {path: "$.complex~", want: "complex"},
		"tagged key matches by content":                            {path: "$.tagged", want: "6"},
		"tagged key target skips the tag":                          {path: "$.tagged~", want: "tagged"},
		"anchored key matches by content":                          {path: "$.anchored", want: "7"},
		"anchored key target skips the anchor":                     {path: "$.anchored~", want: "anchored"},
		"alias key matches by its anchor's content":                {path: "$.aliased_name", want: "8"},
		"alias key target is the alias":                            {path: "$.aliased_name~", want: "*"},
		"block scalar key matches by its content":                  {path: `$.'block\n'`, want: "9"},
		"empty flow mapping value target is the entry key":         {path: "$.empty", want: "empty"},
		"empty flow sequence value target is the entry key":        {path: "$.none", want: "none"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, resolveToken(t, doc, tc.path).Value)
		})
	}

	t.Run("indicator, tag, anchor, and alias text are not key names", func(t *testing.T) {
		t.Parallel()

		for _, name := range []string{"!!str", "&k", "k", "&", "?", "*", "kk", "|"} {
			_, err := paths.NewResolver(doc).Node(paths.Doc().Child(name))
			require.ErrorIs(t, err, paths.ErrNotFound, "Child(%q)", name)
		}
	})
}

// resolveToken returns the token the path expression expr selects in doc.
// It fails the test when the path does not resolve.
func resolveToken(t *testing.T, doc *ast.DocumentNode, expr string) *token.Token {
	t.Helper()

	tk, err := paths.NewResolver(doc).Token(paths.MustParse(expr))
	require.NoError(t, err)
	require.NotNil(t, tk)

	return tk
}

func TestResolver_Token_HandBuiltMapping(t *testing.T) {
	t.Parallel()

	// A tree built by hand might hold a typed nil or a nil entry where the
	// parser always puts a node. Token returns a not-found error for such
	// a mapping rather than panicking, and names the path as other
	// resolution errors do.
	tcs := map[string]struct {
		body ast.Node
		path paths.Path
		want string
	}{
		"key holding a typed nil": {
			body: mapNode(mapEntry((*ast.StringNode)(nil), strNode("1"))),
			path: paths.Doc(),
			want: "resolve $: not found: node has no token",
		},
		"nil entry": {
			body: mapNode(nil),
			path: paths.Doc(),
			want: "resolve $: not found: node has no token",
		},
		"value holding a typed nil": {
			body: mapNode(mapEntry(strNode("a"), (*ast.StringNode)(nil))),
			path: paths.Doc().Child("a"),
			want: "resolve $.a: not found: node has no token",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := paths.NewResolver(&ast.DocumentNode{Body: tc.body}).Token(tc.path)
			require.ErrorIs(t, err, paths.ErrNotFound)
			require.EqualError(t, err, tc.want)
		})
	}
}

func TestResolver_Node_TwoMergeKeys(t *testing.T) {
	t.Parallel()

	// A mapping can hold two merge keys when the parser allows duplicates.
	// The decoder reads them in the order of the merge spec. It thus takes
	// the value of the earlier merge key, and a key of the mapping wins
	// over both. The path selects what the decoder takes.
	tcs := map[string]struct {
		input string
		want  string
		found []string
	}{
		"earlier merge key wins over the later one": {
			input: stringtest.LinesLF(
				"p: &p {k: P}",
				"q: &q {k: Q}",
				"t:",
				"  <<: *p",
				"  <<: *q",
			),
			want: "P",
		},
		"own key wins over an earlier merge key": {
			input: stringtest.LinesLF(
				"p: &p {k: P}",
				"q: &q {j: Q}",
				"t:",
				"  <<: *p",
				"  k: own",
				"  <<: *q",
			),
			want:  "own",
			found: []string{"$.t.k"},
		},
		"own key wins over a later merge key": {
			input: stringtest.LinesLF(
				"p: &p {k: P}",
				"q: &q {k: Q}",
				"t:",
				"  <<: *p",
				"  k: own",
				"  <<: *q",
			),
			want:  "own",
			found: []string{"$.t.k"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := documentOf(t, tc.input, niceyaml.WithAllowDuplicateKeys(true))

			var decoded struct {
				T map[string]string `yaml:"t"`
			}

			err := yamldecode.UnmarshalWithOptions([]byte(tc.input), &decoded, yamldecode.AllowDuplicateMapKey())
			require.NoError(t, err)
			assert.Equal(t, tc.want, decoded.T["k"])

			node, err := paths.NewResolver(doc).Node(paths.MustParse("$.t.k"))
			require.NoError(t, err)
			assert.Equal(t, tc.want, node.String())

			matches := requireMatches(t, doc, "$.t..k")
			assert.Equal(t, tc.found, matchPaths(matches))
		})
	}
}

func TestResolver_Matches_RepeatedMergeKey(t *testing.T) {
	t.Parallel()

	// The decoder merges both inline mappings, but a path through `<<`
	// selects the later one, so `..` visits only that mapping.
	src := stringtest.LinesLF(
		"t:",
		"  <<: {a: 1}",
		"  <<: {b: 2}",
	)

	doc := documentOf(t, src, niceyaml.WithAllowDuplicateKeys(true))

	assert.Empty(t, requireMatches(t, doc, "$..a"))
	assert.Equal(t, []string{"$.t.<<.b"}, matchPaths(requireMatches(t, doc, "$..b")))

	node, err := paths.NewResolver(doc).Node(paths.MustParse("$.t.a"))
	require.NoError(t, err)
	assert.Equal(t, "1", node.String())
}

func TestResolver_Matches_InlineMergeSource(t *testing.T) {
	t.Parallel()

	// A `..name` selector walks a mapping written under `<<` as any other
	// value and skips an alias there. It does so even when the decoder
	// takes the entry from an earlier source or from the mapping's own
	// key. It lists a key of the mapping that a merge brings in again,
	// because the key of the mapping wins. The path of each match selects
	// that match's node.
	tcs := map[string]struct {
		input string
		want  []string
		value string
	}{
		"earlier inline source wins over an alias source": {
			input: stringtest.LinesLF(
				"base: &b {name: y}",
				"m:",
				"  <<: [{name: x}, *b]",
			),
			want:  []string{"$.m.<<[0].name"},
			value: "x",
		},
		"earlier alias source wins over an inline source": {
			input: stringtest.LinesLF(
				"base: &b {name: y}",
				"m:",
				"  <<: [*b, {name: x}]",
			),
			want:  []string{"$.m.<<[1].name"},
			value: "y",
		},
		"own key overrides": {
			input: stringtest.LinesLF(
				"m:",
				"  <<: {name: x}",
				"  name: z",
			),
			want:  []string{"$.m.<<.name", "$.m.name"},
			value: "z",
		},
		"own key wins over a later merge": {
			input: stringtest.LinesLF(
				"m:",
				"  name: z",
				"  <<: {name: x}",
			),
			want:  []string{"$.m.name", "$.m.<<.name"},
			value: "z",
		},
		"own key wins over a later alias merge": {
			input: stringtest.LinesLF(
				"base: &b {name: y}",
				"m:",
				"  name: z",
				"  <<: *b",
			),
			want:  []string{"$.m.name"},
			value: "z",
		},
		"alias source alone": {
			input: stringtest.LinesLF(
				"base: &b {name: y}",
				"m:",
				"  <<: *b",
			),
			want:  nil,
			value: "y",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := documentOf(t, tc.input)

			matches := requireMatches(t, doc, "$.m..name")
			assert.Equal(t, tc.want, matchPaths(matches))

			node, err := paths.NewResolver(doc).Node(paths.MustParse("$.m.name"))
			require.NoError(t, err)
			assert.Equal(t, tc.value, node.String())
		})
	}
}

func TestResolver_MergeKeyAndLiteralMergeName(t *testing.T) {
	t.Parallel()

	// An alias key whose anchor holds the text `<<` is a real key, which
	// the decoder keeps apart from a merge key in the same mapping. A path
	// through `<<` selects the real key in either order. So `..k` lists
	// only the entry under the real key, and the path of each match
	// selects that match's node.
	tcs := map[string]string{
		"alias key first": stringtest.LinesLF(
			`a: {? &x "<<" : 1}`,
			"m:",
			"  *x : {k: 1}",
			"  <<: {k: 2}",
		),
		"merge key first": stringtest.LinesLF(
			`a: {? &x "<<" : 1}`,
			"m:",
			"  <<: {k: 2}",
			"  *x : {k: 1}",
		),
		"alias key before a source with a merge key": stringtest.LinesLF(
			`a: {? &x "<<" : 1}`,
			"b: &b {j: 3}",
			"m:",
			"  *x : {k: 1}",
			"  <<: {<<: *b, k: 2}",
		),
	}

	for name, input := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := documentOf(t, input)

			node, err := paths.NewResolver(doc).Node(paths.MustParse("$.m.'<<'.k"))
			require.NoError(t, err)
			assert.Equal(t, "1", node.String())

			node, err = paths.NewResolver(doc).Node(paths.MustParse("$.m.k"))
			require.NoError(t, err)
			assert.Equal(t, "2", node.String())

			matches := requireMatches(t, doc, "$.m..k")
			assert.Equal(t, []string{"$.m.<<.k=1"}, matchValues(matches))
		})
	}
}

func TestResolver_MergeBringsInLiteralMergeName(t *testing.T) {
	t.Parallel()

	// A merge source can hold a real key with the text `<<`, such as an
	// alias key whose anchor holds that text. The decoder brings that key
	// in as it does any other. So a path through `<<` selects it rather
	// than the merge key, and `..'<<'` skips the merge key and its inline
	// mapping. The path of each match selects that match's node.
	tcs := map[string]struct {
		input string
		want  []string
	}{
		"block source": {
			input: stringtest.LinesLF(
				`k: &k "<<"`,
				"inner: &inner",
				"  *k : real",
				"top:",
				"  <<: *inner",
			),
			want: []string{"$.inner.<<"},
		},
		"inline source": {input: stringtest.LinesLF(
			`k: &k "<<"`,
			"top:",
			"  <<: {*k : real}",
		)},
		"sequence source": {
			input: stringtest.LinesLF(
				`k: &k "<<"`,
				"inner: &inner",
				"  *k : real",
				"top:",
				"  <<: [*inner]",
			),
			want: []string{"$.inner.<<"},
		},
		"source that merges the key": {
			input: stringtest.LinesLF(
				`k: &k "<<"`,
				"base: &base {*k : real}",
				"mid: &mid {<<: *base}",
				"top:",
				"  <<: *mid",
			),
			want: []string{"$.base.<<"},
		},
		"earlier merge key": {input: stringtest.LinesLF(
			`k: &k "<<"`,
			"top:",
			"  <<: {*k : real}",
			"  <<: {a: 1}",
		)},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var decoded struct {
				Top map[string]any `yaml:"top"`
			}

			err := yamldecode.UnmarshalWithOptions([]byte(tc.input), &decoded, yamldecode.AllowDuplicateMapKey())
			require.NoError(t, err)
			require.Equal(t, "real", decoded.Top["<<"])

			doc := documentOf(t, tc.input, niceyaml.WithAllowDuplicateKeys(true))

			node, err := paths.NewResolver(doc).Node(paths.MustParse("$.top.'<<'"))
			require.NoError(t, err)
			assert.Equal(t, "real", node.String())

			matches := requireMatches(t, doc, "$..'<<'")
			assert.Equal(t, tc.want, matchPaths(matches))
		})
	}
}

func TestResolver_Node_LaterDuplicateKeyWins(t *testing.T) {
	t.Parallel()

	// A mapping can hold one key twice when the parser allows duplicates.
	// The decoder keeps the value of the later entry, so the path selects
	// it, and `..a` lists that entry alone.
	src := stringtest.LinesLF(
		"m:",
		"  a: 1",
		"  a: 2",
	)

	doc := documentOf(t, src, niceyaml.WithAllowDuplicateKeys(true))

	node, err := paths.NewResolver(doc).Node(paths.MustParse("$.m.a"))
	require.NoError(t, err)
	assert.Equal(t, "2", node.String())

	key, err := paths.NewResolver(doc).Token(paths.MustParse("$.m.a~"))
	require.NoError(t, err)
	assert.Equal(t, "a@3:3", yamltest.TokenPlace(key))

	assert.Equal(t, []string{"$.m.a"}, matchPaths(requireMatches(t, doc, "$..a")))
}

// nestedChain returns depth flow mappings nested in one another, each with
// the single key a.
func nestedChain(depth int) string {
	return strings.Repeat("{a: ", depth) + "1" + strings.Repeat("}", depth)
}

func TestResolver_Matches_RecursiveReachedTwice(t *testing.T) {
	t.Parallel()

	chain := nestedChain(400)

	// The paths of the entries of chain, from the outermost in.
	chainPaths := make([]string, 0, 400)
	for i := 1; i <= 400; i++ {
		chainPaths = append(chainPaths, "$"+strings.Repeat(".a", i))
	}

	tcs := map[string]struct {
		input string
		path  string
		want  []string
	}{
		"single recursive on a deep chain": {
			input: chain,
			path:  "$..a",
			want:  chainPaths,
		},
		"chained recursive on a deep chain": {
			// The second ..a reaches each entry below the first from every
			// enclosing match, and keeps the outermost path.
			input: chain,
			path:  "$..a..a",
			want:  chainPaths[1:],
		},
		"aliases to one anchor keep the first": {
			input: stringtest.LinesLF(
				"base: &b {c: {name: 1}}",
				"refs: [*b, *b]",
			),
			path: "$.refs[*]..name",
			want: []string{"$.refs[0].c.name"},
		},
		"outer match reaches an alias target first": {
			input: stringtest.LinesLF(
				"k:",
				"  y: &b",
				"    name: 1",
				"  k: *b",
			),
			path: "$..k..name",
			want: []string{"$.k.y.name"},
		},
		"merged entry comes before the outer walk": {
			// The walk from $.x.k reaches the anchor through the `<<`
			// entry, one place deeper than the order of the merged entry
			// $.x.k.x.k, so the merged entry's path comes first.
			input: stringtest.LinesLF(
				"x:",
				"  k:",
				"    x:",
				"      <<: {k: &c {name: 1}}",
			),
			path: "$..x.k..name",
			want: []string{"$.x.k.x.k.name"},
		},
		"later walk stops at an earlier match": {
			// The walk from $.b.k stops at the mapping that the walk from
			// $.a.k covers. Without the stop, the walk finds the entry
			// again, and resolve keeps only the copy that sorts first. So
			// the output alone does not show that the walk stopped.
			input: stringtest.LinesLF(
				"a: &x",
				"  k:",
				"    name: 1",
				"b:",
				"  k: *x",
			),
			path: "$..k..name",
			want: []string{"$.a.k.name"},
		},
		"later walk stops at an earlier match in a sequence": {
			input: stringtest.LinesLF(
				"a: &x",
				"  k:",
				"    - name: 1",
				"b:",
				"  k: *x",
			),
			path: "$..k..name",
			want: []string{"$.a.k[0].name"},
		},
		"walk that extends an earlier match keeps its own path": {
			// The merged $.a.k.v takes the place of the `<<` key, so the
			// walk from $.a.k.<<.k.v reaches the anchor at an order that
			// extends the order of $.a.k.v. The entry it finds there sorts
			// first, so the walk must not stop.
			input: stringtest.LinesLF(
				"s: &V {x: 0, name: 1}",
				"a:",
				"  k:",
				"    <<: {k: {v: *V}, v: *V}",
			),
			path: "$..k.v..name",
			want: []string{"$.a.k.<<.k.v.name"},
		},
		"tagged mapping is walked": {
			input: "a: !!map {name: 1}\n",
			path:  "$..name",
			want:  []string{"$.a.name"},
		},
		"tagged sequence is walked": {
			input: "a: !!seq [{name: 1}]\n",
			path:  "$..name",
			want:  []string{"$.a[0].name"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := documentOf(t, tc.input, niceyaml.WithDepthLimit(niceyaml.NoLimit))

			matches := requireMatches(t, doc, tc.path)

			assert.Equal(t, tc.want, matchPaths(matches))
		})
	}
}

// matchPaths returns the path of each match as text, and nil for no
// matches.
func matchPaths(matches []paths.Match) []string {
	var got []string

	for _, m := range matches {
		got = append(got, m.Path.String())
	}

	return got
}

// matchValues returns each match as its path and the text of its node,
// joined by "=", and nil for no matches.
func matchValues(matches []paths.Match) []string {
	var got []string

	for _, m := range matches {
		got = append(got, m.Path.String()+"="+m.Node.String())
	}

	return got
}

// requireMatches returns the matches of the path expression expr in doc.
// The test checks that Nodes lists the node of each match in the same
// order. It also checks that the path of each match selects the node of
// that match alone and reads back from its text.
func requireMatches(t *testing.T, doc *ast.DocumentNode, expr string) []paths.Match {
	t.Helper()

	path := paths.MustParse(expr)

	matches, err := paths.NewResolver(doc).Matches(path)
	require.NoError(t, err)

	nodes, err := paths.NewResolver(doc).Nodes(path)
	require.NoError(t, err)
	require.Len(t, nodes, len(matches))

	for i, m := range matches {
		assert.Same(t, nodes[i], m.Node)

		single, err := paths.NewResolver(doc).Node(m.Path)
		require.NoError(t, err)
		assert.Same(t, m.Node, single)

		parsed, err := paths.Parse(m.Path.String())
		require.NoError(t, err)
		assert.Equal(t, m.Path, parsed)
	}

	return matches
}

func TestResolver_Matches_Paths(t *testing.T) {
	t.Parallel()

	doc := documentOf(t, stringtest.Input(`
		items:
		  - a
		  - b
		spec:
		  name: x
		  deep:
		    - name: y
		    - other: z
		base: &base
		  name: merged
		mixed:
		  <<: *base
		  extra: 1
		ref: *base
		'dot.key':
		  - q
		label: &label tagline
		keyed:
		  ? >-
		    folded
		    text
		  : 1
		  *label : 2
		twice: [*base, *base]
		nest:
		  a:
		    b:
		      a:
		        c: 1
		    c: 2
		siblings:
		  a:
		    id: 1
		    x:
		      - id: 2
		  b:
		    id: 3
		levels:
		  one:
		    two: [p, q]
	`))

	tcs := map[string]struct {
		path string
		want []string
	}{
		"index all": {
			path: "$.items[*]",
			want: []string{"$.items[0]", "$.items[1]"},
		},
		"index all gives each element its own path below a long prefix": {
			path: "$.levels.one.two[*]",
			want: []string{"$.levels.one.two[0]", "$.levels.one.two[1]"},
		},
		"recursive": {
			path: "$..name",
			want: []string{"$.spec.name", "$.spec.deep[0].name", "$.base.name"},
		},
		"recursive below a child": {
			path: "$.spec..name",
			want: []string{"$.spec.name", "$.spec.deep[0].name"},
		},
		"recursive gives each sibling its own path": {
			path: "$..id",
			want: []string{"$.siblings.a.id", "$.siblings.a.x[0].id", "$.siblings.b.id"},
		},
		"recursive below a recursive match": {
			path: "$..a..id",
			want: []string{"$.siblings.a.id", "$.siblings.a.x[0].id"},
		},
		"single": {
			path: "$.spec.name",
			want: []string{"$.spec.name"},
		},
		"key of an entry": {
			path: "$.spec..name~",
			want: []string{"$.spec.name~", "$.spec.deep[0].name~"},
		},
		"through an alias keeps the path as written": {
			path: "$.ref.name",
			want: []string{"$.ref.name"},
		},
		"through a merge key keeps the path of the mapping": {
			path: "$.mixed.name",
			want: []string{"$.mixed.name"},
		},
		"each alias to one anchor is its own match": {
			path: "$.twice[*]",
			want: []string{"$.twice[0]", "$.twice[1]"},
		},
		"recursive then child keeps document order": {
			// The outer entry a comes first, but its c follows the c of
			// the inner one in the source.
			path: "$.nest..a.c",
			want: []string{"$.nest.a.b.a.c", "$.nest.a.c"},
		},
		"quoted name": {
			path: "$.'dot.key'[*]",
			want: []string{"$.'dot.key'[0]"},
		},
		"recursive finds an alias key by its anchor's content": {
			path: "$..tagline",
			want: []string{"$.keyed.tagline"},
		},
		"recursive finds a block scalar key by its content": {
			path: "$..'folded text'",
			want: []string{"$.keyed.'folded text'"},
		},
		"nothing": {
			path: "$.missing[*]",
			want: nil,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, matchPaths(requireMatches(t, doc, tc.path)))
		})
	}
}

// matchHolder describes what holds the node of m. It gives "entry k" for
// the entry with key k, "element i" for element i of a sequence, or
// "none". It adds "written alias" when the holder writes the node as an
// alias. It adds "line n" for the 1-based line of the key or the element
// as written.
func matchHolder(t *testing.T, m paths.Match) string {
	t.Helper()

	var (
		desc    string
		written ast.Node
	)

	switch {
	case m.Entry != nil:
		require.Nil(t, m.Sequence)

		desc, written = "entry "+m.Entry.Key.String(), m.Entry.Value

	case m.Sequence != nil:
		require.Less(t, m.Index, len(m.Sequence.Values))

		desc, written = fmt.Sprintf("element %d", m.Index), m.Sequence.Values[m.Index]

	default:
		return "none"
	}

	if _, ok := written.(*ast.AliasNode); ok {
		desc += " written alias"
	}

	return fmt.Sprintf("%s line %d", desc, written.GetToken().Position.Line)
}

func TestResolver_Matches_Holder(t *testing.T) {
	t.Parallel()

	doc := documentOf(t, stringtest.Input(`
		base: &b
		  name: x
		jobs:
		  build: {run: 1}
		  test: *b
		  mixed:
		    <<: *b
		list:
		  - a
		  - *b
		  - [c]
		inline:
		  <<: [{ia: 1}, *b]
	`))

	tcs := map[string]struct {
		path string
		want []string
	}{
		"entry of an inline merge lies in the inline mapping": {
			path: "$.inline.ia",
			want: []string{"entry ia line 13"},
		},
		"entry of a merge sequence lies in the anchor": {
			path: "$.inline.name",
			want: []string{"entry name line 2"},
		},
		"entries of a mapping": {
			path: "$.jobs.*",
			want: []string{
				"entry build line 4",
				"entry test written alias line 5",
				"entry mixed line 7",
			},
		},
		"elements of a sequence": {
			path: "$.list[*]",
			want: []string{
				"element 0 line 9",
				"element 1 written alias line 10",
				"element 2 line 11",
			},
		},
		"entry through an alias lies in the anchor": {
			path: "$.jobs.test.name",
			want: []string{"entry name line 2"},
		},
		"entry of a merge key lies in the anchor": {
			path: "$.jobs.mixed.name",
			want: []string{"entry name line 2"},
		},
		"element below an element": {
			path: "$.list[2][0]",
			want: []string{"element 0 line 11"},
		},
		"key": {
			path: "$.jobs.*~",
			want: []string{"none", "none", "none"},
		},
		"root": {
			path: "$",
			want: []string{"none"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got []string

			for _, m := range requireMatches(t, doc, tc.path) {
				got = append(got, matchHolder(t, m))
			}

			assert.Equal(t, tc.want, got)
		})
	}
}

func TestResolver_MatchesFrom_Holder(t *testing.T) {
	t.Parallel()

	doc := documentOf(t, stringtest.Input(`
		spec:
		  items: [a, b]
	`))

	r := paths.NewResolver(doc)

	spec, err := r.Node(paths.MustParse("$.spec"))
	require.NoError(t, err)

	start, err := r.MatchesFrom(spec, paths.Current())
	require.NoError(t, err)
	require.Len(t, start, 1)
	assert.Equal(t, "none", matchHolder(t, start[0]))

	items, err := r.MatchesFrom(spec, paths.MustParse("@.items[*]"))
	require.NoError(t, err)

	var got []string

	for _, m := range items {
		got = append(got, matchHolder(t, m))
	}

	assert.Equal(t, []string{"element 0 line 2", "element 1 line 2"}, got)
}

func TestResolver_Matches(t *testing.T) {
	t.Parallel()

	// The path of each match selects that match's node and reads back from
	// its text.
	dups := []niceyaml.SourceOption{niceyaml.WithAllowDuplicateKeys(true)}

	tcs := map[string]struct {
		input string
		path  string
		want  []string
		opts  []niceyaml.SourceOption
	}{
		// A `.*` selector lists the entry a `.name` selector resolves in a
		// mapping, once for each name.
		"each entry in document order": {
			input: stringtest.LinesLF(
				"jobs:",
				"  build: 1",
				"  test: 2",
				"  lint: 3",
			),
			path: "$.jobs.*",
			want: []string{"$.jobs.build=1", "$.jobs.test=2", "$.jobs.lint=3"},
		},
		"entries of the root": {
			input: "a: 1\nb: 2\n",
			path:  "$.*",
			want:  []string{"$.a=1", "$.b=2"},
		},
		"child of each entry": {
			input: stringtest.LinesLF(
				"jobs:",
				"  build:",
				"    runs-on: linux",
				"  docs:",
				"    uses: x",
				"  test:",
				"    runs-on: mac",
			),
			path: "$.jobs.*.runs-on",
			want: []string{"$.jobs.build.runs-on=linux", "$.jobs.test.runs-on=mac"},
		},
		"element of a sequence in each entry": {
			input: stringtest.LinesLF(
				"jobs:",
				"  a:",
				"    steps:",
				"      - uses: x",
				"      - run: y",
				"  b:",
				"    steps:",
				"      - uses: z",
			),
			path: "$.jobs.*.steps[*].uses",
			want: []string{"$.jobs.a.steps[0].uses=x", "$.jobs.b.steps[0].uses=z"},
		},
		"entries of each entry": {
			input: stringtest.LinesLF(
				"paths:",
				"  /a:",
				"    get: 1",
				"    post: 2",
				"  /b:",
				"    get: 3",
			),
			path: "$.paths.*.*",
			want: []string{"$.paths./a.get=1", "$.paths./a.post=2", "$.paths./b.get=3"},
		},
		"key of each entry": {
			input: stringtest.LinesLF(
				"jobs:",
				"  build: 1",
				"  test: 2",
			),
			path: "$.jobs.*~",
			want: []string{"$.jobs.build~=build", "$.jobs.test~=test"},
		},
		"entries below a recursive match": {
			input: stringtest.LinesLF(
				"x:",
				"  env: {A: 1}",
				"y:",
				"  env: {B: 2}",
			),
			path: "$..env.*",
			want: []string{"$.x.env.A=1", "$.y.env.B=2"},
		},
		"recursive below each entry": {
			input: stringtest.LinesLF(
				"jobs:",
				"  a:",
				"    steps:",
				"      - uses: x",
				"  b:",
				"    uses: y",
			),
			path: "$.jobs.*..uses",
			want: []string{"$.jobs.a.steps[0].uses=x", "$.jobs.b.uses=y"},
		},
		"keys the decoder respells keep their source text": {
			input: stringtest.LinesLF(
				"ports:",
				"  0x10: a",
				"  3.10: b",
				"  ~: c",
				"  yes: d",
				`  "": e`,
				"  a.b: f",
				"  1_000: g",
			),
			path: "$.ports.*",
			want: []string{
				"$.ports.0x10=a", "$.ports.'3.10'=b", "$.ports.'~'=c", "$.ports.yes=d",
				"$.ports.''=e", "$.ports.'a.b'=f", "$.ports.1_000=g",
			},
		},
		"key named star is one of the entries": {
			input: stringtest.LinesLF(
				"m:",
				`  "*": 1`,
				"  b: 2",
			),
			path: "$.m.*",
			want: []string{"$.m.'*'=1", "$.m.b=2"},
		},
		"quoted star selects the key named star alone": {
			input: stringtest.LinesLF(
				"m:",
				`  "*": 1`,
				"  b: 2",
			),
			path: "$.m.'*'",
			want: []string{"$.m.'*'=1"},
		},
		"alias key takes the name of its anchor": {
			input: stringtest.LinesLF(
				"k: &k name",
				"m:",
				"  *k : v",
			),
			path: "$.m.*",
			want: []string{"$.m.name=v"},
		},
		"key with no name is left out": {
			input: stringtest.LinesLF(
				"m:",
				"  b: 2",
				"  *nope : 1",
			),
			path: "$.m.*",
			want: []string{"$.m.b=2"},
		},
		"sequence has no entries": {
			input: "m: [1, 2]\n",
			path:  "$.m.*",
		},
		"scalar has no entries": {
			input: "m: x\n",
			path:  "$.m.*",
		},
		"null has no entries": {
			input: "m:\nn: 1\n",
			path:  "$.m.*",
		},
		"missing key has no entries": {
			input: "m: x\n",
			path:  "$.nope.*",
		},
		"empty mapping has no entries": {
			input: "m: {}\n",
			path:  "$.m.*",
		},
		"through an alias keeps the path as written": {
			input: "base: &b {a: 1}\nm: *b\n",
			path:  "$.m.*",
			want:  []string{"$.m.a=1"},
		},
		"through a tag": {
			input: "m: !!map {a: 1}\n",
			path:  "$.m.*",
			want:  []string{"$.m.a=1"},
		},
		"each alias to one mapping lists its entries": {
			input: stringtest.LinesLF("base: &b {a: 1}", "l: [*b, *b]"),
			path:  "$.l[*].*",
			want:  []string{"$.l[0].a=1", "$.l[1].a=1"},
		},
		"merged entry that no own key overrides": {
			input: stringtest.LinesLF(
				"base: &b {k: x}",
				"m:",
				"  <<: *b",
				"  0x10: y",
			),
			path: "$.m.*",
			want: []string{"$.m.k=x", "$.m.0x10=y"},
		},
		"merged entries take the place of a merge key before the own keys": {
			input: stringtest.LinesLF(
				"base: &base",
				"  lint: a",
				"  build: old",
				"jobs:",
				"  <<: *base",
				"  build: b",
				"  test: c",
			),
			path: "$.jobs.*",
			want: []string{"$.jobs.lint=a", "$.jobs.build=b", "$.jobs.test=c"},
			opts: dups,
		},
		"merged entries take the place of a merge key after the own keys": {
			input: stringtest.LinesLF(
				"base: &base",
				"  lint: a",
				"  build: old",
				"jobs:",
				"  build: b",
				"  test: c",
				"  <<: *base",
			),
			path: "$.jobs.*",
			want: []string{"$.jobs.build=b", "$.jobs.test=c", "$.jobs.lint=a"},
			opts: dups,
		},
		"earlier source of a merge list wins": {
			input: stringtest.LinesLF(
				"a: &a {x: 1, y: 1}",
				"b: &b {y: 2, z: 2}",
				"m:",
				"  <<: [*a, *b]",
				"  w: 0",
			),
			path: "$.m.*",
			want: []string{"$.m.x=1", "$.m.y=1", "$.m.z=2", "$.m.w=0"},
		},
		"merge of a mapping that merges another": {
			input: stringtest.LinesLF(
				"base: &base {a: 1}",
				"mid: &mid {<<: *base, b: 2}",
				"m:",
				"  <<: *mid",
				"  c: 3",
			),
			path: "$.m.*",
			want: []string{"$.m.a=1", "$.m.b=2", "$.m.c=3"},
		},
		"entries of an inline merge source": {
			input: stringtest.LinesLF(
				"m:",
				"  <<: {a: 1}",
				"  b: 2",
			),
			path: "$.m.*",
			want: []string{"$.m.a=1", "$.m.b=2"},
		},
		"key of a merged entry": {
			input: stringtest.LinesLF(
				"base: &base {a: 1}",
				"m:",
				"  <<: *base",
				"  b: 2",
			),
			path: "$.m.*~",
			want: []string{"$.m.a~=a", "$.m.b~=b"},
		},
		"each merge key holds the entries it wins": {
			input: stringtest.LinesLF(
				"a: &a {x: 1, y: 1}",
				"b: &b {y: 2}",
				"m:",
				"  <<: *a",
				"  k: 0",
				"  <<: *b",
			),
			path: "$.m.*",
			want: []string{"$.m.x=1", "$.m.y=1", "$.m.k=0"},
			opts: dups,
		},
		"one source under two merge keys counts at the earlier": {
			input: stringtest.LinesLF(
				"a: &a {x: 1}",
				"m:",
				"  <<: *a",
				"  k: 0",
				"  <<: *a",
			),
			path: "$.m.*",
			want: []string{"$.m.x=1", "$.m.k=0"},
			opts: dups,
		},
		"merge that leads back to its own mapping": {
			input: stringtest.LinesLF(
				"a: &a",
				"  x: 1",
				"  <<: *a",
			),
			path: "$.a.*",
			want: []string{"$.a.x=1"},
		},
		"later duplicate key wins among the entries": {
			input: stringtest.LinesLF(
				"m:",
				"  a: 1",
				"  b: 2",
				"  a: 3",
			),
			path: "$.m.*",
			want: []string{"$.m.b=2", "$.m.a=3"},
			opts: dups,
		},
		"real key with the text of a merge key is an entry": {
			input: stringtest.LinesLF(
				`a: {? &x "<<" : 1}`,
				"m:",
				"  <<: {k: 2}",
				"  *x : real",
			),
			path: "$.m.*",
			want: []string{"$.m.k=2", "$.m.<<=real"},
		},
		"merge brings in a real key with the text of a merge key": {
			input: stringtest.LinesLF(
				`k: &k "<<"`,
				"inner: &inner",
				"  j: 1",
				"  *k : real",
				"top:",
				"  <<: *inner",
			),
			path: "$.top.*",
			want: []string{"$.top.j=1", "$.top.<<=real"},
		},

		// A `..*` selector visits what a `..name` selector visits and
		// lists each node it visits.
		"every node in document order": {
			input: stringtest.LinesLF(
				"a: 1",
				"b: [x, {c: 2}]",
				"d: {e: {f: 3}}",
			),
			path: "$..*",
			want: []string{
				"$.a=1", "$.b=[x, {c: 2}]", "$.b[0]=x", "$.b[1]={c: 2}", "$.b[1].c=2",
				"$.d={e: {f: 3}}", "$.d.e={f: 3}", "$.d.e.f=3",
			},
		},
		"below a child": {
			input: "a: 1\nd: {e: {f: 3}}\n",
			path:  "$.d..*",
			want:  []string{"$.d.e={f: 3}", "$.d.e.f=3"},
		},
		"below a sequence": {
			input: "- [a]\n- b\n",
			path:  "$..*",
			want:  []string{"$[0]=[a]", "$[0][0]=a", "$[1]=b"},
		},
		"through a tag on the start": {
			input: "!!map {a: [1]}\n",
			path:  "$..*",
			want:  []string{"$.a=[1]", "$.a[0]=1"},
		},
		"through an alias on the start keeps the path as written": {
			input: "a: &x {k: [1]}\nb: *x\n",
			path:  "$.b..*",
			want:  []string{"$.b.k=[1]", "$.b.k[0]=1"},
		},
		"aliases below the start are not followed": {
			input: stringtest.LinesLF("a: &x {k: 1}", "b: *x", "c: [*x]"),
			path:  "$..*",
			want:  []string{"$.a={k: 1}", "$.a.k=1", "$.b={k: 1}", "$.c=[*x]", "$.c[0]={k: 1}"},
		},
		"anchors and tags below the start": {
			input: "a: &x !!map {k: !!str 1}\n",
			path:  "$..*",
			want:  []string{"$.a=!!map {k: !!str 1}", "$.a.k=!!str 1"},
		},
		"scalar has nothing below it": {
			input: "a: 1\n",
			path:  "$.a..*",
		},
		// The decoder reads a collection under a converting tag as a
		// scalar, so a recursive selector finds nothing below the tag.
		"converting tag below the start has nothing below it": {
			input: "q: 1\np: !!str &k {a: 1, b: [2]}\n",
			path:  "$..*",
			want:  []string{"$.q=1", "$.p=!!str &k {a: 1, b: [2]}"},
		},
		"converting tag below the start hides its names": {
			input: "r: {a: 3}\np: !!str &k {a: 1}\n",
			path:  "$..a",
			want:  []string{"$.r.a=3"},
		},
		"converting tag on the start has nothing below it": {
			input: "p: !!null &n {a: 1}\n",
			path:  "$.p..*",
		},
		"converting tag on an alias at the start has nothing below it": {
			input: "k: &k {a: 1}\np: !!str *k\n",
			path:  "$.p..a",
		},
		"local tag below the start keeps its collection": {
			input: "p: !t {a: 1}\n",
			path:  "$..a",
			want:  []string{"$.p.a=1"},
		},
		"empty collections have nothing below them": {
			input: "a: {}\nb: []\n",
			path:  "$..*",
			want:  []string{"$.a={}", "$.b=[]"},
		},
		"missing key has nothing below it": {
			input: "a: 1\n",
			path:  "$.b..*",
		},
		"key of each entry at any depth": {
			input: "a: [x]\nb: {c: 1}\n",
			path:  "$..*~",
			want:  []string{"$.a~=a", "$.b~=b", "$.b.c~=c"},
		},
		"key of each entry at any depth leaves out the elements": {
			input: "a: [x, {k: v}, [y]]\n",
			path:  "$..*~",
			want:  []string{"$.a~=a", "$.a[1].k~=k"},
		},
		"key of each entry at any depth leaves out a merge key": {
			// The `..*` selector leaves out the entry of a merge key, so
			// the `~` does not get an entry there to take the key of.
			input: "base: &b {k: x}\nm:\n  <<: *b\n  own: 1\nl:\n  - <<: *b\n",
			path:  "$..*~",
			want:  []string{"$.base~=base", "$.base.k~=k", "$.m~=m", "$.m.own~=own", "$.l~=l"},
		},
		"key of a merge key that the path names": {
			input: "base: &b {k: x}\nm:\n  <<: *b\n  own: 1\n",
			path:  "$.m.<<~",
			want:  []string{"$.m.<<~=<<"},
		},
		"key of each entry with a name": {
			input: "a: {n: 1}\nb: [{n: 2}]\n",
			path:  "$..n~",
			want:  []string{"$.a.n~=n", "$.b[0].n~=n"},
		},
		"key of each element selects nothing": {
			input: "a: [x, {k: v}]\n",
			path:  "$.a[*]~",
		},
		"key of one element selects nothing": {
			input: "a: [x, {k: v}]\n",
			path:  "$.a[1]~",
		},
		"key of the root selects nothing": {
			input: "a: [x]\n",
			path:  "$~",
		},
		"selector after the key of an element selects nothing": {
			input: "a: [{k: v}]\n",
			path:  "$.a[*]~.k",
		},
		"recursive selector after the key of the root selects nothing": {
			input: "a: [{k: v}]\n",
			path:  "$~..*",
		},
		"then a child": {
			input: "a: {b: 1}\nc: [{b: 2}]\n",
			path:  "$..*.b",
			want:  []string{"$.a.b=1", "$.c[0].b=2"},
		},
		"twice lists each node once": {
			input: "a: [x, [y]]\nb: {c: 1}\n",
			path:  "$..*..*",
			want:  []string{"$.a[0]=x", "$.a[1]=[y]", "$.a[1][0]=y", "$.b.c=1"},
		},
		"twice through an alias lists each node once": {
			input: "a: &x {k: 1}\nb: *x\n",
			path:  "$..*..*",
			want:  []string{"$.a.k=1"},
		},
		"below each recursive match": {
			input: stringtest.LinesLF(
				"x:",
				"  env: {A: 1}",
				"y:",
				"  env: {B: [2]}",
			),
			path: "$..env..*",
			want: []string{"$.x.env.A=1", "$.y.env.B=[2]", "$.y.env.B[0]=2"},
		},
		"keys the decoder respells keep the names a selector matches": {
			input: stringtest.LinesLF("0x10: a", "3.10: b", "'q x': c"),
			path:  "$..*",
			want:  []string{"$.0x10=a", "$.'3.10'=b", "$.'q x'=c"},
		},
		"key with no name is left out with everything below it": {
			input: stringtest.LinesLF("*nope : {name: 1}", "b: {name: 2}"),
			path:  "$..*",
			want:  []string{"$.b={name: 2}", "$.b.name=2"},
		},
		"merged entries are not listed under the mapping that merges them": {
			input: stringtest.LinesLF("base: &b {k: 1}", "m: {<<: *b, j: 2}"),
			path:  "$..*",
			want:  []string{"$.base={k: 1}", "$.base.k=1", "$.m={<<: *b, j: 2}", "$.m.j=2"},
		},
		"merged entries are not listed below a start that merges them": {
			input: stringtest.LinesLF(
				"base: &b {k: x}",
				"m:",
				"  <<: *b",
				"  l: [y]",
			),
			path: "$.m..*",
			want: []string{"$.m.l=[y]", "$.m.l[0]=y"},
		},
		"nodes of an inline merge source": {
			input: "m: {<<: {k: 1}, j: 2}\n",
			path:  "$..*",
			want:  []string{"$.m={<<: {k: 1}, j: 2}", "$.m.<<.k=1", "$.m.j=2"},
		},
		"sequence of merge sources": {
			input: stringtest.LinesLF(
				"b: &b {x: 1}",
				"m: {<<: [{k: 1}, *b], j: 2}",
			),
			path: "$..*",
			want: []string{"$.b={x: 1}", "$.b.x=1", "$.m={<<: [{k: 1}, *b], j: 2}", "$.m.<<[0].k=1", "$.m.j=2"},
		},
		"from the sources of a merge key": {
			input: stringtest.LinesLF("b: &b {x: 1}", "m: {<<: [{k: 1}, *b]}"),
			path:  "$.m.'<<'..*",
			want:  []string{"$.m.<<[0].k=1"},
		},
		"entry before a merge key that brings in its key": {
			input: stringtest.LinesLF("base: &b {k: 1}", "m: {k: 0, <<: *b}"),
			path:  "$..*",
			want:  []string{"$.base={k: 1}", "$.base.k=1", "$.m={k: 0, <<: *b}", "$.m.k=0"},
		},
		"real key with the text of a merge key": {
			input: stringtest.LinesLF("x: &m '<<'", "m: {<<: {k: 1}, *m : 2}"),
			path:  "$..*",
			want:  []string{"$.x='<<'", "$.m={<<: {k: 1}, *m: 2}", "$.m.<<=2"},
		},
		"later duplicate key wins among the nodes": {
			input: "a: {x: 1}\na: [2]\n",
			path:  "$..*",
			want:  []string{"$.a=[2]", "$.a[0]=2"},
			opts:  dups,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := documentOf(t, tc.input, tc.opts...)
			matches := requireMatches(t, doc, tc.path)

			assert.Equal(t, tc.want, matchValues(matches))
		})
	}
}

func TestResolver_Matches_EnclosedAlias(t *testing.T) {
	t.Parallel()

	// The decoder reads an alias inside the content of the anchor it
	// refers to as null. So a wildcard lists the alias and nothing below
	// it.
	tcs := map[string]struct {
		input string
		path  string
		want  []string
	}{
		"every node over an alias inside its own anchor": {
			input: "a: &x [*x]\nc: {name: 1}\n",
			path:  "$..*",
			want:  []string{"$.a", "$.a[0]", "$.c", "$.c.name"},
		},
		"every entry of a mapping that holds an alias of itself": {
			input: "a: &x {b: *x, c: 1}\n",
			path:  "$.a.*",
			want:  []string{"$.a.b", "$.a.c"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := documentOf(t, tc.input)
			assert.Equal(t, tc.want, matchPaths(requireMatches(t, doc, tc.path)))
		})
	}
}

func TestResolver_Matches_WildcardErrors(t *testing.T) {
	t.Parallel()

	// A wildcard returns the error of an alias that does not resolve where
	// the alias might hold a node it lists. The path named does not list
	// such a node, so it finds its one match, whose text is 1.
	tcs := map[string]struct {
		input string
		path  string
		named string
	}{
		// A merge key whose alias does not resolve might bring in any key.
		// So a `.*` selector returns the error even where a `.name`
		// selector finds a key of the mapping itself.
		"every entry over a merge alias with no anchor": {
			input: stringtest.LinesLF(
				"m:",
				"  <<: *missing",
				"  a: 1",
			),
			path:  "$.m.*",
			named: "$.m.a",
		},
		"every entry over a merge list with an alias with no anchor": {
			input: stringtest.LinesLF(
				"b: &b {x: 1}",
				"m:",
				"  <<: [*b, *missing]",
				"  a: 1",
			),
			path:  "$.m.*",
			named: "$.m.a",
		},
		"every entry over a merge source that merges an alias with no anchor": {
			input: stringtest.LinesLF(
				"b: &b {<<: *missing, x: 1}",
				"m:",
				"  <<: *b",
				"  a: 1",
			),
			path:  "$.m.*",
			named: "$.m.a",
		},
		"every entry of an alias with no anchor": {
			input: "m: *missing\n",
			path:  "$.m.*",
		},
		"every element of an alias with no anchor": {
			input: "a: *nope\n",
			path:  "$.a[*]",
		},
		// A `..*` selector lists every value below the node it starts
		// from. So an alias there that does not resolve is an error. A
		// `..name` selector that does not list such a value finds its
		// entries.
		"every node over an alias with no anchor": {
			input: stringtest.LinesLF("a: {b: *missing}", "c: {name: 1}"),
			path:  "$..*",
			named: "$..name",
		},
		"every node below an alias with no anchor": {
			input: "m: *missing\n",
			path:  "$.m..*",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := documentOf(t, tc.input)
			path := paths.MustParse(tc.path)

			_, err := paths.NewResolver(doc).Matches(path)
			require.ErrorIs(t, err, paths.ErrAlias)

			_, err = paths.NewResolver(doc).Nodes(path)
			require.ErrorIs(t, err, paths.ErrAlias)

			if tc.named == "" {
				return
			}

			named := requireMatches(t, doc, tc.named)
			require.Len(t, named, 1)
			assert.Equal(t, "1", named[0].Node.String())
		})
	}
}

// emptyDocument returns the last document of input, which the tests below
// write as an explicit "---" header with nothing under it.
func emptyDocument(t *testing.T, input string) *ast.DocumentNode {
	t.Helper()

	docs := niceyaml.NewSourceFromString(input).AllDocuments()
	require.NotEmpty(t, docs)

	node := docs[len(docs)-1].DocumentAST()
	require.Nil(t, node.Body, "the document should have no body")

	return node
}

func TestResolver_EmptyDocument(t *testing.T) {
	t.Parallel()

	t.Run("the root is the null below the header", func(t *testing.T) {
		t.Parallel()

		// A parse that keeps comments makes a comment group below the
		// header the body of the document, which still does not hold
		// content. Each want names the header token and where it starts.
		tcs := map[string]struct {
			input string
			want  string
		}{
			"header after a document": {input: "a: 1\n---\n", want: "---@2:1"},
			"header over a comment":   {input: "---\n# comment\n", want: "---@1:1"},
			"header over a comment after a document": {
				input: stringtest.LinesLF("a: 1", "---", "# comment"),
				want:  "---@2:1",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				docs := niceyaml.NewSourceFromString(tc.input).AllDocuments()
				require.NotEmpty(t, docs)

				doc := docs[len(docs)-1].DocumentAST()

				node, err := paths.NewResolver(doc).Node(paths.Doc())
				require.NoError(t, err)
				assert.Equal(t, ast.NullType, node.Type())

				// The root does not have a key, so a path that ends in `~`
				// points where the root path does.
				for _, path := range []paths.Path{paths.Doc(), paths.Doc().Key()} {
					tk, err := paths.NewResolver(doc).Token(path)
					require.NoError(t, err)
					assert.Equal(t, tc.want, yamltest.TokenPlace(tk))
				}

				_, err = paths.NewResolver(doc).Node(paths.Doc().Child("a"))
				requireNoDocument(t, err)
			})
		}
	})

	t.Run("a match keeps the path as given", func(t *testing.T) {
		t.Parallel()

		doc := emptyDocument(t, "---\n")

		matches, err := paths.NewResolver(doc).Matches(paths.Doc())
		require.NoError(t, err)
		require.Len(t, matches, 1)
		assert.Equal(t, "$", matches[0].Path.String())
	})

	t.Run("the key of the root selects nothing", func(t *testing.T) {
		t.Parallel()

		for name, input := range map[string]string{
			"header":    "---\n",
			"no header": "# comment\n",
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				r := paths.NewResolver(documentOf(t, input))

				matches, err := r.Matches(paths.Doc().Key())
				require.NoError(t, err)
				assert.Empty(t, matches)

				_, err = r.Node(paths.Doc().Key())
				requireNoDocument(t, err)
			})
		}
	})

	t.Run("a path with segments selects nothing", func(t *testing.T) {
		t.Parallel()

		doc := emptyDocument(t, "a: 1\n---\n")

		tcs := map[string]paths.Path{
			"child":         paths.Doc().Child("a"),
			"index":         paths.Doc().Index(0),
			"every element": paths.Doc().Child("items").IndexAll(),
			"every entry":   paths.Doc().ChildAll(),
			"every node":    paths.Doc().RecursiveAll(),
		}

		for name, path := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				nodes, err := paths.NewResolver(doc).Nodes(path)
				require.NoError(t, err)
				assert.Empty(t, nodes)

				matches, err := paths.NewResolver(doc).Matches(path)
				require.NoError(t, err)
				assert.Empty(t, matches)

				// Node takes only a path without a wildcard.
				_, err = paths.NewResolver(doc).Node(path)
				if !errors.Is(err, paths.ErrWildcard) {
					requireNoDocument(t, err)
				}
			})
		}
	})
}

func TestAliasError(t *testing.T) {
	t.Parallel()

	shared := paths.WithReferenceAnchors(func(name string) (ast.Node, bool) {
		if name != "shared" {
			return nil, false
		}

		return &ast.MappingNode{}, true
	})

	// A resolve through an alias that does not resolve returns an
	// AliasError under the path. The error wraps ErrAlias and one reason,
	// names the alias of the document, and gives its 0-indexed position.
	tcs := map[string]struct {
		opt    paths.ResolverOption
		input  string
		path   paths.Path
		reason error
		at     position.Position
		want   string
	}{
		"alias without an anchor of its name": {
			input:  "a: *nope\n",
			path:   paths.Doc().Child("a", "b"),
			reason: paths.ErrAnchorMissing,
			at:     position.Position{Line: 0, Col: 3},
			want:   "resolve $.a.b: alias does not resolve: *nope has no anchor before it",
		},
		"alias that leads back to itself": {
			input:  stringtest.LinesLF("x: 1", "a: &x [*x]"),
			path:   paths.Doc().Child("a").Index(0).Index(0),
			reason: paths.ErrAliasCycle,
			at:     position.Position{Line: 1, Col: 7},
			want:   "resolve $.a[0][0]: alias does not resolve: *x forms a cycle",
		},
		"alias at the root of an @ path": {
			input:  "*nope\n",
			path:   paths.Current(),
			reason: paths.ErrAnchorMissing,
			at:     position.Position{Line: 0, Col: 0},
			want:   "resolve @: alias does not resolve: *nope has no anchor before it",
		},
		"alias that reads a reference document": {
			opt:    shared,
			input:  "a: *shared\n",
			path:   paths.Doc().Child("a", "b"),
			reason: paths.ErrReferenceAlias,
			at:     position.Position{Line: 0, Col: 3},
			want:   "resolve $.a.b: alias reads a reference document: *shared",
		},
	}

	reasons := []error{paths.ErrAliasCycle, paths.ErrAnchorMissing, paths.ErrReferenceAlias}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := documentOf(t, tc.input)
			aliases := ast.Filter(ast.AliasType, doc)
			require.Len(t, aliases, 1)

			var opts []paths.ResolverOption

			if tc.opt != nil {
				opts = append(opts, tc.opt)
			}

			// NodeFrom reads an `@` path from the root it gets, and a `$`
			// path as Node does.
			_, err := paths.NewResolver(doc, opts...).NodeFrom(doc.Body, tc.path)
			require.EqualError(t, err, tc.want)
			require.ErrorIs(t, err, paths.ErrAlias)

			for _, reason := range reasons {
				assert.Equal(t, errors.Is(reason, tc.reason), errors.Is(err, reason), "matches %v", reason)
			}

			var aliasErr *paths.AliasError

			require.ErrorAs(t, err, &aliasErr)
			assert.True(t, tc.path.Equal(aliasErr.Path), "path %s", aliasErr.Path)
			assert.True(t, aliasErr.HasPath)
			assert.Same(t, aliases[0], aliasErr.Alias)
			require.ErrorIs(t, aliasErr.Cause, paths.ErrAlias)
			assert.Equal(t, strings.TrimPrefix(tc.want, "resolve "+tc.path.String()+": "), aliasErr.Cause.Error())

			pos, ok := aliasErr.Position()
			require.True(t, ok)
			assert.Equal(t, tc.at, pos)
		})
	}

	t.Run("call without a path", func(t *testing.T) {
		t.Parallel()

		// Deref does not take a path, so the error names the alias alone.
		doc := documentOf(t, "a: *nope\n")
		alias := ast.Filter(ast.AliasType, doc)[0]

		_, err := paths.NewResolver(doc).Deref(alias)
		require.EqualError(t, err, "deref: alias does not resolve: *nope has no anchor before it")
		require.ErrorIs(t, err, paths.ErrAnchorMissing)

		var aliasErr *paths.AliasError

		require.ErrorAs(t, err, &aliasErr)
		assert.True(t, aliasErr.Path.Equal(paths.Path{}), "path %s", aliasErr.Path)
		assert.False(t, aliasErr.HasPath)
		assert.Same(t, alias, aliasErr.Alias)

		pos, ok := aliasErr.Position()
		require.True(t, ok)
		assert.Equal(t, position.Position{Line: 0, Col: 3}, pos)
	})

	t.Run("anchor of a nil alias", func(t *testing.T) {
		t.Parallel()

		doc := documentOf(t, "a: 1\n")

		_, err := paths.NewResolver(doc).Anchor(nil)
		require.EqualError(t, err, "anchor: not found: nil alias")
		require.ErrorIs(t, err, paths.ErrNotFound)
		require.NotErrorIs(t, err, paths.ErrAlias)

		var aliasErr *paths.AliasError

		assert.NotErrorAs(t, err, &aliasErr)
	})

	t.Run("alias without a token", func(t *testing.T) {
		t.Parallel()

		// Only a hand-built tree holds an alias without a token. The error
		// names the alias, but it does not have a position.
		doc := documentOf(t, "a: 1\n")
		alias := &ast.AliasNode{}
		requireAs[*ast.MappingNode](t, doc.Body).Values[0].Value = alias

		_, err := paths.NewResolver(doc).Node(paths.Doc().Child("a"))
		require.EqualError(t, err, "resolve $.a: alias does not resolve: alias has no name")
		require.ErrorIs(t, err, paths.ErrAlias)

		for _, reason := range reasons {
			require.NotErrorIs(t, err, reason)
		}

		var aliasErr *paths.AliasError

		require.ErrorAs(t, err, &aliasErr)
		assert.Same(t, alias, aliasErr.Alias)

		_, ok := aliasErr.Position()
		assert.False(t, ok)
	})

	t.Run("nil cause", func(t *testing.T) {
		t.Parallel()

		// A program can build an AliasError itself. Without a Cause, it
		// reads and matches as ErrAlias.
		err := &paths.AliasError{}
		require.EqualError(t, err, "alias does not resolve")
		require.ErrorIs(t, err, paths.ErrAlias)

		// HasPath decides whether the message names Path.
		err = &paths.AliasError{Path: paths.Doc().Child("a"), HasPath: true}
		require.EqualError(t, err, "resolve $.a: alias does not resolve")

		err = &paths.AliasError{Path: paths.Current(), HasPath: true}
		require.EqualError(t, err, "resolve @: alias does not resolve")

		err = &paths.AliasError{Path: paths.Doc().Child("a")}
		require.EqualError(t, err, "alias does not resolve")
	})

	t.Run("nil alias", func(t *testing.T) {
		t.Parallel()

		// A program can build an AliasError without an Alias. It then
		// does not have a position to report.
		_, ok := (&paths.AliasError{}).Position()
		assert.False(t, ok)
	})
}
