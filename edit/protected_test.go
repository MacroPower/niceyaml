package edit_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/niceyaml/edit"
	"go.jacobcolvin.com/niceyaml/internal/edithook"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/paths"
)

func TestSetField_Empty(t *testing.T) {
	t.Parallel()

	// An empty document does not hold a value, so the write creates the
	// root mapping with the field.
	field := paths.Doc().Child("v")
	nested := paths.Doc().Child("m").Child("v")

	tcs := map[string]struct {
		path  paths.Path
		input string
		text  string
		want  string
	}{
		"empty text":              {input: "", path: field, text: "new", want: "v: new\n"},
		"comment alone":           {input: "# c\n", path: field, text: "new", want: "# c\nv: new\n"},
		"comment without newline": {input: "# c", path: field, text: "new", want: "# c\nv: new"},
		"comment with CRLF":       {input: "# c\r\n", path: field, text: "new", want: "# c\r\nv: new\r\n"},
		"header alone":            {input: "---\n", path: field, text: "new", want: "---\nv: new\n"},
		"header and comment":      {input: "---\n# c\n", path: field, text: "new", want: "---\n# c\nv: new\n"},
		"end marker": {
			input: "---\n# c\n...\n",
			path:  field,
			text:  "new",
			want:  "---\n# c\nv: new\n...\n",
		},
		"nested field in empty text":   {input: "", path: nested, text: "new", want: "m:\n  v: new\n"},
		"nested field below a comment": {input: "# c\n", path: nested, text: "new", want: "# c\nm:\n  v: new\n"},
		"text that needs quotes":       {input: "# c\n", path: field, text: "1", want: "# c\nv: \"1\"\n"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			d, err := edit.New(yamltest.FirstDocument(t, tc.input), edit.WithProtected(tc.path))
			require.NoError(t, err)

			err = edithook.SetField(t.Context(), d, "v2", tc.path, tc.text)
			require.NoError(t, err)
			assert.Equal(t, tc.want, d.Text())

			// The field reads back, so a second write replaces it.
			err = edithook.SetField(t.Context(), d, "v3", tc.path, "newer")
			require.NoError(t, err)

			n, err := d.Node().At(tc.path)
			require.NoError(t, err)

			got, err := n.Decode[string](t.Context())
			require.NoError(t, err)
			assert.Equal(t, "newer", got)
		})
	}
}
