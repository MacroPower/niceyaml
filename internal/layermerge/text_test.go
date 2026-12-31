package layermerge_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	"go.jacobcolvin.com/niceyaml/internal/layermerge"
	"go.jacobcolvin.com/niceyaml/paths"
)

func TestText(t *testing.T) {
	t.Parallel()

	// Each case holds the value under the key a, as the layer spells it,
	// and the text that the merged document writes for it.
	tcs := map[string]struct {
		value string
		want  string
	}{
		"a plain scalar":           {value: "x", want: "x"},
		"a number keeps its text":  {value: "0x10", want: "0x10"},
		"a single-quoted string":   {value: "'it''s'", want: "'it''s'"},
		"a double-quoted string":   {value: `"x"`, want: `"x"`},
		"a tab takes an escape":    {value: `"a\tb"`, want: `"a\tb"`},
		"a dash and a space":       {value: `"- x"`, want: `"- x"`},
		"a colon and a space":      {value: `"a: b"`, want: `"a: b"`},
		"a comment marker":         {value: `"a #b"`, want: `"a #b"`},
		"a document marker":        {value: `"---"`, want: `"---"`},
		"a block scalar":           {value: stringtest.JoinLF("|", "    two", "    lines"), want: `"two\nlines\n"`},
		"a tag":                    {value: "!!str 1", want: "!!str 1"},
		"an empty mapping":         {value: "{}", want: "{}"},
		"an empty sequence":        {value: "[]", want: "[]"},
		"a null with no text":      {value: "", want: ""},
		"a leading flow indicator": {value: `"[x"`, want: `"[x"`},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			v, err := read(t, "a: "+tc.value+"\n", 0)
			require.NoError(t, err)

			want := "a: " + tc.want + "\n"
			if tc.want == "" {
				want = "a:\n"
			}

			assert.Equal(t, want, layermerge.Text("", v))

			// Text writes "a:" and then the bytes that Size counts for a
			// value under a key of the root.
			a, found := v.Find(paths.Current().Child("a"))
			require.True(t, found)

			size, _ := layermerge.Size(a, 2, false)
			assert.Len(t, layermerge.Text("", v), len("a:")+size)
		})
	}
}

func TestSize(t *testing.T) {
	t.Parallel()

	// Each case holds the value under the key a, and the text that Text
	// writes for that value at its place.
	tcs := map[string]struct {
		value   string
		want    string
		levels  int
		element bool
	}{
		"a block mapping under a key": {
			value:  stringtest.JoinLF("", "  b: 1", "  c: [x, y]"),
			want:   stringtest.LinesLF("", "  b: 1", "  c:", "    - x", "    - y"),
			levels: 2,
		},
		"a block mapping as an element": {
			value:   stringtest.JoinLF("", "  - b: 1", "    c: 2"),
			want:    stringtest.LinesLF(" b: 1", "    c: 2"),
			levels:  1,
			element: true,
		},
		"a scalar as an element": {
			value:   "[x]",
			want:    " x\n",
			element: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			v, err := read(t, "a: "+tc.value+"\n", 0)
			require.NoError(t, err)

			path := paths.Current().Child("a")
			if tc.element {
				path = path.Index(0)
			}

			a, found := v.Find(path)
			require.True(t, found)

			indent := 2
			if tc.element {
				indent = 4
			}

			size, levels := layermerge.Size(a, indent, tc.element)
			assert.Equal(t, len(tc.want), size)
			assert.Equal(t, tc.levels, levels)
			assert.Contains(t, layermerge.Text("", v), tc.want)
		})
	}

	size, levels := layermerge.Size(nil, 0, false)
	assert.Zero(t, size)
	assert.Zero(t, levels)
}

func TestText_Preamble(t *testing.T) {
	t.Parallel()

	v, err := read(t, stringtest.LinesLF("a:", "  - b: 1", "    c: !t {}"), 0)
	require.NoError(t, err)

	assert.Equal(t,
		stringtest.LinesLF("# head", "a:", "  - b: 1", "    c: !t {}"),
		layermerge.Text("# head\n", v),
	)
	assert.Equal(t, "# head\n", layermerge.Text("# head\n", nil))
}
