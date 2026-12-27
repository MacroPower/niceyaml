package reftable_test

import (
	"testing"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/internal/astnode"
	"go.jacobcolvin.com/niceyaml/internal/reftable"
	"go.jacobcolvin.com/niceyaml/paths"
)

// newTable returns a [*reftable.Table] of the documents of each of inputs,
// in order, over refs.
func newTable(tb testing.TB, inputs []string, refs ...*reftable.Table) *reftable.Table {
	tb.Helper()

	var bodies []ast.Node

	for _, input := range inputs {
		for _, doc := range niceyaml.NewSourceFromString(input).AllDocuments() {
			require.NoError(tb, doc.Err())

			bodies = append(bodies, doc.AST())
		}
	}

	return reftable.New(bodies, refs...)
}

func TestTable_Anchor(t *testing.T) {
	t.Parallel()

	one := newTable(t, []string{"a: &x 1\n"})
	two := newTable(t, []string{"b: &x 2\n"})

	tcs := map[string]struct {
		table *reftable.Table
		name  string
		// The text of the anchor the table holds for name, or empty for
		// none.
		want string
	}{
		"anchor of a document": {
			table: one,
			name:  "x",
			want:  "&x 1",
		},
		"last anchor of a name in one document": {
			table: newTable(t, []string{stringtest.LinesLF("a: &x 1", "b: &x 2")}),
			name:  "x",
			want:  "&x 2",
		},
		"anchor inside an anchor of its name comes after it": {
			table: newTable(t, []string{"a: &x [&x 2]\n"}),
			name:  "x",
			want:  "&x 2",
		},
		"later document": {
			table: newTable(t, []string{stringtest.LinesLF("a: &x 1", "---", "b: &x 2")}),
			name:  "x",
			want:  "&x 2",
		},
		"documents of the table hide those of the tables it reads": {
			table: newTable(t, []string{"a: &x 1\n"}, two),
			name:  "x",
			want:  "&x 1",
		},
		"later table hides an earlier one": {
			table: reftable.New(nil, one, two),
			name:  "x",
			want:  "&x 2",
		},
		"anchor of a table it reads": {
			table: reftable.New(nil, nil, one),
			name:  "x",
			want:  "&x 1",
		},
		"name of no anchor": {
			table: one,
			name:  "y",
		},
		"nil table": {
			name: "x",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, ok := tc.table.Anchor(tc.name)
			if tc.want == "" {
				assert.False(t, ok)

				return
			}

			require.True(t, ok)
			assert.Equal(t, tc.want, got.String())
		})
	}
}

func TestTable_Value(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		table *reftable.Table
		name  string
		// The text of the node that an alias of name reads, or empty for
		// none.
		want string
	}{
		"anchor before a tag": {
			table: newTable(t, []string{"a: &x !!str 1\n"}),
			name:  "x",
			want:  "!!str 1",
		},
		"tag before an anchor": {
			table: newTable(t, []string{"a: !!str &x 1\n"}),
			name:  "x",
			want:  "!!str &x 1",
		},
		"tag before an anchor of a table it reads": {
			table: reftable.New(nil, newTable(t, []string{"a: !!str &x 1\n"})),
			name:  "x",
			want:  "!!str &x 1",
		},
		"anchor without a tag": {
			table: newTable(t, []string{"a: &x 1\n"}),
			name:  "x",
			want:  "1",
		},
		"name of no anchor": {
			table: newTable(t, []string{"a: &x 1\n"}),
			name:  "y",
		},
		"nil table": {
			name: "x",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, ok := tc.table.Value(tc.name)
			if tc.want == "" {
				assert.False(t, ok)

				return
			}

			require.True(t, ok)
			assert.Equal(t, tc.want, got.String())
		})
	}
}

func TestTable_Weights(t *testing.T) {
	t.Parallel()

	table := newTable(t, []string{"a: &x 1\n"})

	// The table keeps its weights, and a table over it keeps its own.
	weights := table.Weights()
	require.NotNil(t, weights)
	assert.Same(t, weights, table.Weights())
	assert.NotSame(t, weights, reftable.New(nil, table).Weights())

	var none *reftable.Table

	assert.Nil(t, none.Weights())
}

func TestPlaces_Paths(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The name of the anchor the paths start at.
		from string
		// The name of the anchor that holds the token, and the text of the
		// token. Paths finds the first token of that text there.
		in, token string
		want      []string
	}{
		"value of an entry": {
			input: "x: &x {a: {b: bad}}\n",
			from:  "x", in: "x", token: "bad",
			want: []string{"@.a.b"},
		},
		"key of an entry": {
			input: "x: &x {a: {extra: 1}}\n",
			from:  "x", in: "x", token: "extra",
			want: []string{"@.a.extra~"},
		},
		"mapping that the decoder reports by its token": {
			input: "x: &x {a: {b: 1}}\n",
			from:  "x", in: "x", token: "{",
			want: []string{"@"},
		},
		"element of a sequence": {
			input: "x: &x [1, bad]\n",
			from:  "x", in: "x", token: "bad",
			want: []string{"@[1]"},
		},
		"token through an alias": {
			input: stringtest.LinesLF("y: &y {p: bad}", "x: &x {s: *y}"),
			from:  "x", in: "y", token: "bad",
			want: []string{"@.s.p"},
		},
		"entry that a merge key brings in": {
			input: stringtest.LinesLF("y: &y {p: bad}", "x: &x {<<: *y, q: 1}"),
			from:  "x", in: "y", token: "bad",
			want: []string{"@.p"},
		},
		"entry of a sequence of merge sources": {
			input: "x: &x {<<: [{a: 1}, {p: bad}]}\n",
			from:  "x", in: "x", token: "bad",
			want: []string{"@.p"},
		},
		"two aliases of one anchor": {
			input: stringtest.LinesLF("y: &y bad", "x: &x [*y, *y]"),
			from:  "x", in: "y", token: "bad",
			want: []string{"@[0]", "@[1]"},
		},
		// Paths stops at the second place.
		"three aliases of one anchor": {
			input: stringtest.LinesLF("y: &y bad", "x: &x [*y, *y, *y]"),
			from:  "x", in: "y", token: "bad",
			want: []string{"@[0]", "@[1]"},
		},
		"anchors whose aliases repeat each other": {
			input: stringtest.LinesLF("a: &a {k: 1, v: bad}", "b: &b [*a, *a, *a]", "x: &x {p: *b, q: *b}"),
			from:  "x", in: "a", token: "bad",
			want: []string{"@.p[0].v", "@.p[1].v"},
		},
		"anchor that the token of its value names": {
			input: stringtest.LinesLF("a: &a {k: 1}", "b: &b [*a, *a]", "x: &x {p: *b, q: *b}"),
			from:  "x", in: "x", token: "{",
			want: []string{"@"},
		},
		"alias to an anchor without the token": {
			input: stringtest.LinesLF("a: &a {k: 1}", "x: &x {p: *a, q: bad}"),
			from:  "x", in: "x", token: "bad",
			want: []string{"@.q"},
		},
		// The decoder reads an alias inside its own anchor as null, so the
		// path from x through y does not read x again.
		"loop of anchors": {
			input: stringtest.LinesLF("x: &x {a: *y, b: bad}", "y: &y {c: *x}"),
			from:  "x", in: "x", token: "bad",
			want: []string{"@.b"},
		},
		"alias that closes a loop of anchors": {
			input: stringtest.LinesLF("x: &x {a: *y}", "y: &y {c: *x}"),
			from:  "x", in: "y", token: "*",
			want: []string{"@.a.c"},
		},
		"alias key": {
			input: stringtest.LinesLF("k: &k p", "x: &x {*k : bad}"),
			from:  "x", in: "x", token: "bad",
			want: []string{"@.p"},
		},
		"alias inside its own anchor": {
			input: "x: &x {a: *x, b: bad}\n",
			from:  "x", in: "x", token: "bad",
			want: []string{"@.b"},
		},
		// The alias reads the last anchor of its name, not the anchor of
		// its name that holds it.
		"alias inside an anchor of its name that a later anchor hides": {
			input: stringtest.LinesLF("o: &o {i: &x {a: *x}}", "z: &x {b: bad}"),
			from:  "o", in: "x", token: "bad",
			want: []string{"@.i.a.b"},
		},
		"token outside the anchor": {
			input: stringtest.LinesLF("y: &y bad", "x: &x {a: 1}"),
			from:  "x", in: "y", token: "bad",
		},
		// The decoder reports a block mapping whose first key is explicit
		// by the "?" of that key.
		"block mapping with an explicit first key": {
			input: stringtest.LinesLF("x: &x", "  a:", "    ? b", "    : 1"),
			from:  "x", in: "x", token: "?",
			want: []string{"@.a"},
		},
		"explicit key without a colon": {
			input: stringtest.LinesLF("x: &x", "  ? bad"),
			from:  "x", in: "x", token: "bad",
			want: []string{"@.bad~"},
		},
		// No path spells a collection key, so the mapping that holds the
		// key is the place.
		"token inside a block sequence key": {
			input: stringtest.LinesLF("x: &x", "  ? - bad"),
			from:  "x", in: "x", token: "bad",
			want: []string{"@"},
		},
		"token inside a flow mapping key of an entry": {
			input: stringtest.LinesLF("x: &x", "  a:", "    b: 1", "    ? {c: bad}", "    : 1"),
			from:  "x", in: "x", token: "bad",
			want: []string{"@.a"},
		},
		"tag of a key": {
			input: stringtest.LinesLF("x: &x", "  !!str a: 1"),
			from:  "x", in: "x", token: "!!str",
			want: []string{"@.a~"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			table := newTable(t, []string{tc.input})

			from, ok := table.Anchor(tc.from)
			require.True(t, ok, "no anchor %s", tc.from)

			tk := anchorToken(t, table, tc.in, tc.token)

			assert.Equal(t, tc.want, pathTexts(table.Places(tk).Paths(from)))

			// Places that found the token as a merge source first, and so
			// counted its places that way, answer the same.
			places := table.Places(tk)
			places.MergePaths(from)
			assert.Equal(t, tc.want, pathTexts(places.Paths(from)))
		})
	}
}

func TestPlaces_MergePaths(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The name of the anchor that a merge key reads.
		from string
		// The name of the anchor that holds the token, and the text of the
		// token. MergePaths finds the first token of that text there.
		in, token string
		want      []string
	}{
		"entry of a mapping": {
			input: "x: &x {a: {b: bad}}\n",
			from:  "x", in: "x", token: "bad",
			want: []string{"@.a.b"},
		},
		// The merge brings in the entries of each element, so the path
		// does not name the index.
		"entry of an element of a sequence": {
			input: "x: &x [{a: 1}, {p: bad}]\n",
			from:  "x", in: "x", token: "bad",
			want: []string{"@.p"},
		},
		"entry of an element through an alias": {
			input: stringtest.LinesLF("y: &y {p: bad}", "x: &x [{a: 1}, *y]"),
			from:  "x", in: "y", token: "bad",
			want: []string{"@.p"},
		},
		"entry that a merge key of the anchor brings in": {
			input: stringtest.LinesLF("y: &y {p: bad}", "x: &x {<<: *y}"),
			from:  "x", in: "y", token: "bad",
			want: []string{"@.p"},
		},
		// The decoder reports an element that is not a mapping by its
		// token.
		"element that is not a mapping": {
			input: "x: &x [{a: 1}, bad]\n",
			from:  "x", in: "x", token: "bad",
			want: []string{"@"},
		},
		"token outside the anchor": {
			input: stringtest.LinesLF("y: &y bad", "x: &x [{a: 1}]"),
			from:  "x", in: "y", token: "bad",
		},
		// MergePaths stops at the second place.
		"entry of each of three elements through an alias": {
			input: stringtest.LinesLF("y: &y {p: bad}", "x: &x [*y, *y, *y]"),
			from:  "x", in: "y", token: "bad",
			want: []string{"@.p", "@.p"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			table := newTable(t, []string{tc.input})

			from, ok := table.Anchor(tc.from)
			require.True(t, ok, "no anchor %s", tc.from)

			tk := anchorToken(t, table, tc.in, tc.token)

			assert.Equal(t, tc.want, pathTexts(table.Places(tk).MergePaths(from)))

			// Places that found the token as a value first, and so counted
			// its places that way, answer the same.
			places := table.Places(tk)
			places.Paths(from)
			assert.Equal(t, tc.want, pathTexts(places.MergePaths(from)))
		})
	}
}

func TestTable_KeyPlaces(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The name of the anchor the paths start at.
		from string
		// The name of the anchor that holds the token, and the text of the
		// token. The lookups find the first token of that text there.
		in, token string
		// The paths that the places of [reftable.Table.Places],
		// [reftable.Table.KeyPlaces], and [reftable.Table.EveryPlace] give.
		places, keys, every []string
	}{
		"key of an entry": {
			input: "x: &x {a: {k: 1}}\n",
			from:  "x", in: "x", token: "k",
			places: []string{"@.a.k~"},
			keys:   []string{"@.a.k~"},
			every:  []string{"@.a.k~"},
		},
		"value of an entry": {
			input: "x: &x {a: bad}\n",
			from:  "x", in: "x", token: "bad",
			places: []string{"@.a"},
			every:  []string{"@.a"},
		},
		"alias key": {
			input: stringtest.LinesLF("z: &z k", "x: &x {a: {*z : 1}}"),
			from:  "x", in: "z", token: "k",
			keys:  []string{"@.a.k~"},
			every: []string{"@.a.k~"},
		},
		"explicit alias key without a colon": {
			input: stringtest.LinesLF("z: &z k", "x: &x", "  ? *z"),
			from:  "x", in: "z", token: "k",
			keys:  []string{"@.k~"},
			every: []string{"@.k~"},
		},
		"token of the alias of an alias key": {
			input: stringtest.LinesLF("z: &z k", "x: &x {*z : 1}"),
			from:  "x", in: "x", token: "*",
			places: []string{"@.k~"},
			keys:   []string{"@.k~"},
			every:  []string{"@.k~"},
		},
		"alias key to a tagged scalar": {
			input: stringtest.LinesLF("z: &z !!str k", "x: &x {*z : 1}"),
			from:  "x", in: "z", token: "!!str",
			keys:  []string{"@.k~"},
			every: []string{"@.k~"},
		},
		"alias key and alias value of one anchor": {
			input: stringtest.LinesLF("z: &z k", "x: &x {a: *z, *z : 1}"),
			from:  "x", in: "z", token: "k",
			places: []string{"@.a"},
			keys:   []string{"@.k~"},
			every:  []string{"@.a", "@.k~"},
		},
		"alias key through aliases": {
			input: stringtest.LinesLF("z: &z k", "y: &y {*z : 1}", "x: &x [*y, *y, *y]"),
			from:  "x", in: "z", token: "k",
			keys:  []string{"@[0].k~", "@[1].k~"},
			every: []string{"@[0].k~", "@[1].k~"},
		},
		"alias key that a merge key brings in": {
			input: stringtest.LinesLF("z: &z k", "y: &y {*z : 1}", "x: &x {<<: *y}"),
			from:  "x", in: "z", token: "k",
			keys:  []string{"@.k~"},
			every: []string{"@.k~"},
		},
		// The mapping that holds a key that no path spells is the place of
		// each read below that key.
		"alias key to a collection": {
			input: stringtest.LinesLF("z: &z {k: 1}", "x: &x {a: {*z : 1}}"),
			from:  "x", in: "z", token: "{",
			every: []string{"@.a"},
		},
		"alias inside a collection key": {
			input: stringtest.LinesLF("z: &z k", "x: &x {a: {? {b: *z} : 1}}"),
			from:  "x", in: "z", token: "k",
			every: []string{"@.a"},
		},
		"token of a collection key": {
			input: "x: &x {a: {? [1] : 1}}\n",
			from:  "x", in: "x", token: "[",
			places: []string{"@.a"},
			every:  []string{"@.a"},
		},
		"alias key below a collection key": {
			input: stringtest.LinesLF("z: &z k", "x: &x {a: {? {b: 1} : {c: [{*z : 1}]}}}"),
			from:  "x", in: "z", token: "k",
			every: []string{"@.a"},
		},
		"named entry after a collection key": {
			input: stringtest.LinesLF("z: &z k", "x: &x {? {b: 1} : 1, c: {*z : 1}}"),
			from:  "x", in: "z", token: "k",
			keys:  []string{"@.c.k~"},
			every: []string{"@.c.k~"},
		},
		// The decoder reads an alias inside its own anchor as null.
		"alias key inside its own anchor": {
			input: "x: &x {? *x : 1}\n",
			from:  "x", in: "x", token: "{",
			places: []string{"@"},
			every:  []string{"@"},
		},
		"token outside the anchor": {
			input: stringtest.LinesLF("z: &z k", "x: &x {? {b: 1} : 1}"),
			from:  "x", in: "z", token: "k",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			table := newTable(t, []string{tc.input})

			from, ok := table.Anchor(tc.from)
			require.True(t, ok, "no anchor %s", tc.from)

			tk := anchorToken(t, table, tc.in, tc.token)

			assert.Equal(t, tc.places, pathTexts(table.Places(tk).Paths(from)), "Places")
			assert.Equal(t, tc.keys, pathTexts(table.KeyPlaces(tk).Paths(from)), "KeyPlaces")
			assert.Equal(t, tc.every, pathTexts(table.EveryPlace(tk).Paths(from)), "EveryPlace")
		})
	}
}

// pathTexts returns the text of each of ps, or nil when ps is empty.
func pathTexts(ps []paths.Path) []string {
	var texts []string

	for _, p := range ps {
		texts = append(texts, p.String())
	}

	return texts
}

// anchorToken returns the first token with the text text under the anchor
// that table holds for name, as the decoder reads it.
func anchorToken(tb testing.TB, table *reftable.Table, name, text string) *token.Token {
	tb.Helper()

	in, ok := table.Anchor(name)
	require.True(tb, ok, "no anchor %s", name)

	var tk *token.Token

	astnode.Inspect(in, func(n ast.Node) bool {
		if tk == nil && n.GetToken() != nil && n.GetToken().Value == text {
			tk = n.GetToken()
		}

		return tk == nil
	})
	require.NotNil(tb, tk, "no token %q", text)

	return tk
}
