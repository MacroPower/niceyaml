package layermerge_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	"go.jacobcolvin.com/niceyaml/internal/aliasing"
	"go.jacobcolvin.com/niceyaml/internal/layermerge"
	"go.jacobcolvin.com/niceyaml/internal/reftable"
	"go.jacobcolvin.com/niceyaml/internal/yamlscan"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/paths"
)

func TestReader_Read(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		refs  []string
		want  string
		err   error
		// Whether the error carries a token.
		located bool
	}{
		"an alias to a reference document": {
			input: "a: *r\n",
			refs:  []string{"r: &r {x: 1}\n"},
			want:  stringtest.LinesLF("a:", "  x: 1"),
		},
		"an alias inside its anchor reads as null": {
			input: "a: &a [1, *a]\n",
			want:  stringtest.LinesLF("a:", "  - 1", "  - null"),
		},
		"a key with no name": {
			input:   stringtest.LinesLF("x: &x {a: 1}", "? *x", ": v"),
			err:     errUnnamed,
			located: true,
		},
		"an alias with no anchor": {
			input:   "a: *x\n",
			err:     paths.ErrAlias,
			located: true,
		},
		"an alias in a reference document with no anchor": {
			input: "a: *r\n",
			refs:  []string{"r: &r [*missing]\n"},
			err:   paths.ErrAlias,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			v, err := read(t, tc.input, 0, tc.refs...)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)

				nodeErr, ok := errors.AsType[*layermerge.NodeError](err)
				require.True(t, ok)
				assert.Equal(t, tc.located, nodeErr.Token != nil)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, layermerge.Text("", v))
		})
	}

	t.Run("an ended context stops the read", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		doc := yamltest.FirstDocument(t, "a: 1\n")
		r := layermerge.Reader{Ctx: ctx, Resolver: doc.DocumentResolver()}

		_, err := r.Read(doc.AST())
		require.ErrorIs(t, err, context.Canceled)
	})
}

func TestReader_Read_Tags(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  string
		// Whether the reader finds the %TAG directives of the document.
		handles bool
	}{
		"a named handle": {
			input:   "%TAG !e! tag:x,2000:\n---\na: !e!x 1\n",
			handles: true,
			want:    "a: !<tag:x,2000:x> 1\n",
		},
		"a named handle of a key": {
			input:   "%TAG !e! tag:x,2000:\n---\n!e!k a: 1\n",
			handles: true,
			want:    "!<tag:x,2000:k> a: 1\n",
		},
		"the primary handle": {
			input:   "%TAG ! tag:x,2000:\n---\na: !y 1\n",
			handles: true,
			want:    "a: !<tag:x,2000:y> 1\n",
		},
		"local tags under a directive of a named handle": {
			input:   "%TAG !e! tag:x,2000:\n---\nb: !y 2\nc: ! 3\n",
			handles: true,
			want:    "b: !y 2\nc: ! 3\n",
		},
		"a named handle without the directives": {
			input: "%TAG !e! tag:x,2000:\n---\na: !e!x 1\n",
			want:  "a: !e!x 1\n",
		},
		"a secondary handle of another prefix": {
			input:   "%TAG !! tag:a,2000:\n---\na: !!int 1\n",
			handles: true,
			want:    "a: !<tag:a,2000:int> 1\n",
		},
		"a secondary handle of the core prefix": {
			input:   "%TAG !! tag:yaml.org,2002:\n---\na: !!int 1\n",
			handles: true,
			want:    "a: !!int 1\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)
			r := layermerge.Reader{Ctx: t.Context(), Resolver: doc.DocumentResolver()}

			if tc.handles {
				var handles yamlscan.TagHandles

				for _, tk := range doc.Preamble() {
					handles.Track(tk)
				}

				r.Handles = func(*token.Token) *yamlscan.TagHandles { return &handles }
			}

			v, err := r.Read(doc.AST())
			require.NoError(t, err)
			assert.Equal(t, tc.want, layermerge.Text("", v))
		})
	}
}

func TestReader_Read_Budget(t *testing.T) {
	t.Parallel()

	// Each input holds the anchor a of a flow mapping whose key k holds
	// 1000 bytes. After it, 40 mappings each merge a. They name a as an
	// alias in merges, and as a sequence of one alias in seqMerges.
	var merges, seqMerges strings.Builder

	merges.WriteString("a: &a {k: " + strings.Repeat("x", 1000) + "}\n")
	seqMerges.WriteString("a: &a {k: " + strings.Repeat("x", 1000) + "}\n")

	for i := range 40 {
		fmt.Fprintf(&merges, "b%d: {<<: *a}\n", i)
		fmt.Fprintf(&seqMerges, "b%d: {<<: [*a]}\n", i)
	}

	// The input holds the anchor a of a scalar of 1000 bytes, and 40
	// mappings whose one key is an alias of a.
	var keys strings.Builder

	keys.WriteString("a: &a " + strings.Repeat("x", 1000) + "\n")

	for i := range 40 {
		fmt.Fprintf(&keys, "b%d:\n  *a : 1\n", i)
	}

	tcs := map[string]struct {
		input  string
		refs   []string
		budget aliasing.Budget
		// The error without its Alias, or nil for a layer that passes.
		err *aliasing.ExpansionError
		// The line and the column of the Alias of the error, as in "2:5".
		alias string
	}{
		"aliases past the byte bound": {
			// Each alias writes 102 bytes, which are a space, the 100 bytes
			// of a, and a line break. So the eleventh alias passes 1 KiB.
			input:  yamltest.AliasedScalar(100, 20),
			budget: aliasing.Budget{Bytes: 1024},
			err:    &aliasing.ExpansionError{Limit: 1024},
			alias:  "13:5",
		},
		"aliases within the byte bound": {
			input:  yamltest.AliasedScalar(100, 10),
			budget: aliasing.Budget{Bytes: 1024},
		},
		"nested aliases past the byte bound": {
			// The aliases of b take 204 bytes, and each *b writes 211. The
			// aliases inside each copy take most of those bytes, so the
			// second *b passes 600 bytes.
			input:  stringtest.LinesLF("a: &a "+strings.Repeat("x", 100), "b: &b [*a, *a]", "l: [*b, *b]"),
			budget: aliasing.Budget{Bytes: 600},
			err:    &aliasing.ExpansionError{Limit: 600},
			alias:  "3:9",
		},
		"merges past the byte bound": {
			// Each merge writes the entry k of a, with its 1000 bytes, so
			// the fifth merge passes 4 KiB.
			input:  merges.String(),
			budget: aliasing.Budget{Bytes: 4096},
			err:    &aliasing.ExpansionError{Limit: 4096},
			alias:  "6:10",
		},
		"merges of a sequence of aliases past the byte bound": {
			// Each alias in the sequence of a merge writes the entry k of
			// a, so the fifth merge passes 4 KiB.
			input:  seqMerges.String(),
			budget: aliasing.Budget{Bytes: 4096},
			err:    &aliasing.ExpansionError{Limit: 4096},
			alias:  "6:11",
		},
		"key aliases past the byte bound": {
			// Each key writes the 1000 bytes of a, so the fifth key passes
			// 4 KiB.
			input:  keys.String(),
			budget: aliasing.Budget{Bytes: 4096},
			err:    &aliasing.ExpansionError{Limit: 4096},
			alias:  "11:3",
		},
		"key aliases within the byte bound": {
			input:  keys.String(),
			budget: aliasing.Budget{Bytes: 40 * 1000},
		},
		"alias at the root of the layer past the byte bound": {
			// The layer is the copy of b. Text writes it at the root as
			// three lines of "- " and the 100 bytes of a, 309 bytes.
			input:  "*b\n",
			refs:   []string{stringtest.LinesLF("a: &a "+strings.Repeat("x", 100), "b: &b [*a, *a, *a]")},
			budget: aliasing.Budget{Bytes: 308},
			err:    &aliasing.ExpansionError{Limit: 308},
			alias:  "1:1",
		},
		"alias at the root of the layer at the byte bound": {
			input:  "*b\n",
			refs:   []string{stringtest.LinesLF("a: &a "+strings.Repeat("x", 100), "b: &b [*a, *a, *a]")},
			budget: aliasing.Budget{Bytes: 309},
		},
		"alias chain past the depth bound": {
			// The alias *c8 sits two levels deep and writes nine levels.
			input:  yamltest.AliasChain(20),
			budget: aliasing.Budget{Depth: 10},
			err:    &aliasing.ExpansionError{Limit: 10, Depth: true},
			alias:  "10:10",
		},
		"alias chain at the depth bound": {
			input:  yamltest.AliasChain(8),
			budget: aliasing.Budget{Depth: 10},
		},
		"alias to a reference anchor that nests aliases past the byte bound": {
			// The aliases inside the reference anchor are not aliases of
			// the layer, so the error lies at the alias of the layer.
			input:  "v: *b\n",
			refs:   []string{stringtest.LinesLF("a: &a "+strings.Repeat("x", 100), "b: &b [*a, *a, *a]")},
			budget: aliasing.Budget{Bytes: 250},
			err:    &aliasing.ExpansionError{Limit: 250},
			alias:  "1:4",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, tc.input)
			r := layermerge.Reader{
				Ctx:      t.Context(),
				Resolver: doc.DocumentResolver(),
				Enclosed: aliasing.NewFacts(doc.AST(), doc.DocumentResolver()).Enclosed,
				Budget:   tc.budget,
			}

			var bodies []ast.Node

			for _, ref := range tc.refs {
				bodies = append(bodies, yamltest.FirstDocument(t, ref).AST())
			}

			if len(bodies) > 0 {
				r.References = reftable.New(bodies)
			}

			_, err := r.Read(doc.AST())
			if tc.err == nil {
				require.NoError(t, err)

				return
			}

			got, ok := errors.AsType[*aliasing.ExpansionError](err)
			require.True(t, ok, "got %v", err)

			pos := got.Alias.GetToken().Position
			assert.Equal(t, tc.alias, fmt.Sprintf("%d:%d", pos.Line, pos.Column))
			assert.Equal(t, tc.err.Limit, got.Limit)
			assert.Equal(t, tc.err.Depth, got.Depth)
		})
	}
}
