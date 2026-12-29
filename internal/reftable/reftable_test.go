package reftable_test

import (
	"testing"

	"github.com/goccy/go-yaml/ast"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/internal/reftable"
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
