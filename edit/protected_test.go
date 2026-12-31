package edit_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/edit"
	"go.jacobcolvin.com/niceyaml/internal/edithook"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/paths"
)

func TestSetField(t *testing.T) {
	t.Parallel()

	field := paths.Doc().Child("v")
	nested := paths.Doc().Child("m").Child("v")

	tcs := map[string]struct {
		path  paths.Path
		input string
		text  string
		want  string
	}{
		"plain scalar":         {input: "v: old # c\n", path: field, text: "new", want: "v: new # c\n"},
		"double-quoted scalar": {input: "v: \"old\"\n", path: field, text: "new", want: "v: \"new\"\n"},
		"single-quoted scalar": {input: "v: 'old'\n", path: field, text: "new", want: "v: 'new'\n"},
		"single-quoted scalar and a text with a line break": {
			input: "v: 'old'\n",
			path:  field,
			text:  "a\nb",
			want:  "v: \"a\\nb\"\n",
		},
		"block scalar": {
			input: "v: |-\n  old\nx: 1\n",
			path:  field,
			text:  "new",
			want:  "v: new\nx: 1\n",
		},
		"block scalar that reads as the text": {
			input: "v: |-\n  new\nx: 1\n",
			path:  field,
			text:  "new",
			want:  "v: |-\n  new\nx: 1\n",
		},
		"integer that reads as the text": {input: "v: 2\n", path: field, text: "2", want: "v: 2\n"},
		"field that reads as the text beside a value that does not decode": {
			input: "v: new\nx: !!int x\n",
			path:  field,
			text:  "new",
			want:  "v: new\nx: !!int x\n",
		},
		"anchor that an alias reads": {
			input: "v: &a old\nx: *a\n",
			path:  field,
			text:  "new",
			want:  "v: &a new\nx: *a\n",
		},
		"tag after an anchor": {
			input: "v: &a !!str old\n",
			path:  field,
			text:  "new",
			want:  "v: &a new\n",
		},
		"missing field below a comment": {
			input: "# c\nx: 1\n",
			path:  field,
			text:  "new",
			want:  "# c\nv: new\nx: 1\n",
		},
		"missing field of a nested mapping": {
			input: "m:\n  x: 1\n",
			path:  nested,
			text:  "new",
			want:  "m:\n  v: new\n  x: 1\n",
		},
		"missing field of a null": {
			input: "m:\nx: 1\n",
			path:  nested,
			text:  "new",
			want:  "m:\n  v: new\nx: 1\n",
		},
		"missing field and mapping": {
			input: "x: 1\ny: 2\n",
			path:  nested,
			text:  "new",
			want:  "x: 1\ny: 2\nm:\n  v: new\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			d, err := edit.New(yamltest.FirstDocument(t, tc.input), edit.WithProtected(tc.path))
			require.NoError(t, err)

			err = edithook.SetField(t.Context(), d, "v2", tc.path, tc.text)
			require.NoError(t, err)
			assert.Equal(t, tc.want, d.Text())
		})
	}
}

func TestSetField_Fails(t *testing.T) {
	t.Parallel()

	field := paths.Doc().Child("v")
	nested := paths.Doc().Child("m").Child("v")

	tcs := map[string]struct {
		path  paths.Path
		opts  []niceyaml.SourceOption
		input string
		// The text of the write, or "" for "new".
		text string
		err  string
		// The sentinels that the error matches, of those that the doc of
		// SetField names. A nil list means that it does not match any.
		matches []error
	}{
		"alias of a reference document": {
			input:   "m: *r\n",
			path:    nested,
			opts:    []niceyaml.SourceOption{yamltest.References("r: &r {x: 1}\n")},
			err:     "1:4: $.m: v2 sets $.m.v, which goes through *r, an alias of a reference document",
			matches: []error{paths.ErrReferenceAlias},
		},
		"merge key of a reference document that holds the field": {
			input: "<<: *r\n",
			path:  field,
			opts:  []niceyaml.SourceOption{yamltest.References("r: &r {v: 1}\n")},
			err: "1:5: $: v2 sets $.v, which goes through <<: *r at 1:1, a merge key that reads a " +
				"reference document, so that document decides which names $ reads",
			matches: []error{paths.ErrReferenceAlias},
		},
		"merge key without its anchor": {
			input: "x: 1\n<<: *x\n",
			path:  field,
			err:   "2:5: $: v2 sets $.v, which goes through *x, an alias that does not resolve",
		},
		"scalar above the field": {
			input: "x: 1\nm: a\n",
			path:  nested,
			err:   "2:4: $.m: v2 sets $.m.v, but m holds a scalar",
		},
		"sequence above the field": {
			input: "x: 1\nm: [a]\n",
			path:  nested,
			err:   "2:1: $.m: v2 sets $.m.v, but m holds a sequence",
		},
		"nested scalar above the field": {
			input: "m:\n  n: 1\n",
			path:  paths.Doc().Child("m").Child("n").Child("o").Child("v"),
			err:   "2:6: $.m.n: v2 sets $.m.n.o.v, but n holds a scalar",
		},
		"value that does not decode after a replaced field": {
			input: "v: old\nx: !!int x\n",
			path:  field,
			err:   "2:10: $.x: expected integer, got string",
		},
		"value that does not decode after a created field": {
			input: "x: !!int x\n",
			path:  field,
			err:   "1:10: $.x: expected integer, got string",
		},
		"key that spells the field another way": {
			input: "0x10: old\n",
			path:  paths.Doc().Child("16"),
			err: "1:1: $.0x10: v2 sets $.16, which changes the keys that read as 0x10 does, a key that " +
				"reads as 16 rather than as its text, and this program does not change the keys that " +
				"read as such a key",
			matches: []error{edit.ErrUnsupported},
		},
		"text past the byte limit": {
			input:   "v: old\n",
			path:    field,
			opts:    []niceyaml.SourceOption{niceyaml.WithByteLimit(8)},
			text:    "newer",
			err:     "1:1: $: file is larger than 8 bytes",
			matches: []error{niceyaml.ErrLimit},
		},
		"replaced field whose text is not UTF-8": {
			input:   "v: old\n",
			path:    field,
			text:    "\xff",
			err:     "1:4: $.v: value does not encode: string holds the byte 0xff, which is not UTF-8",
			matches: []error{edit.ErrEngine},
		},
		"created field whose text is not UTF-8": {
			input: "x: 1\n",
			path:  field,
			text:  "\xff",
			err: "1:1: $: v2 cannot write the value of $.v: value does not encode: string holds the byte " +
				"0xff, which is not UTF-8",
			matches: []error{edit.ErrValue},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			d, err := edit.New(yamltest.FirstDocument(t, tc.input, tc.opts...), edit.WithProtected(tc.path))
			require.NoError(t, err)

			text := tc.text
			if text == "" {
				text = "new"
			}

			err = edithook.SetField(t.Context(), d, "v2", tc.path, text)
			require.Error(t, err)
			assert.Equal(t, tc.err, err.Error())

			var matches []error

			for _, target := range []error{
				paths.ErrReferenceAlias, edit.ErrEngine, edit.ErrUnsupported, edit.ErrValue, niceyaml.ErrLimit,
			} {
				if errors.Is(err, target) {
					matches = append(matches, target)
				}
			}

			assert.Equal(t, tc.matches, matches)

			// A write that fails leaves the document as it found it.
			assert.Equal(t, tc.input, d.Text())
		})
	}
}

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
