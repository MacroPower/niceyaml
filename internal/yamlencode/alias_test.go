package yamlencode_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	yaml "go.jacobcolvin.com/niceyaml/internal/yamlencode"
)

// TestEncoderAliasOfReplacedAnchor checks marshaler texts with an anchor in
// an entry that the encoder leaves out. The encode fails when an alias in the
// entries that remain reads that anchor.
func TestEncoderAliasOfReplacedAnchor(t *testing.T) {
	t.Parallel()

	const lost = "alias *x reads an anchor in an entry that another field replaces"

	type replacing struct {
		V yamlText `yaml:",inline"`
		C int      `yaml:"c"`
	}

	type document struct {
		A int       `yaml:"a,anchor=x"`
		B replacing `yaml:"b"`
	}

	type withoutAnchor struct {
		B replacing `yaml:"b"`
	}

	type inner struct {
		V yamlText `yaml:",inline"`
	}

	type outer struct {
		N inner `yaml:",inline"`
		C int   `yaml:"c"`
	}

	type nested struct {
		A int   `yaml:"a,anchor=x"`
		B outer `yaml:"b"`
	}

	type pointed struct {
		W int      `yaml:"w"`
		V yamlText `yaml:",inline"`
	}

	type beside struct {
		M map[string]int `yaml:",inline"`
		P *pointed       `yaml:",inline"`
	}

	// The anchor q on y takes the name from the anchor on x, so the encoder
	// writes the pointer in b in full.
	type copied struct {
		X *pointed `yaml:"x,anchor=q"`
		Y int      `yaml:"y,anchor=q"`
		A int      `yaml:"a,anchor=x"`
		B beside   `yaml:"b"`
	}

	type withLater struct {
		A int       `yaml:"a,anchor=x"`
		B replacing `yaml:"b"`
		D yamlText  `yaml:"d"`
	}

	after := func(a int, text string) document {
		return document{A: a, B: replacing{V: yamlText(text), C: 4}}
	}

	pointer := &pointed{W: 5, V: "c: &x 1\ne: *x"}

	tcs := map[string]struct {
		input any
		want  string
		err   string
	}{
		"anchor on the value": {input: after(7, "c: &x 1\ne: *x"), err: lost},
		"anchor on the key":   {input: after(7, "&x c: 1\ne: *x"), err: lost},
		"anchor and alias inside collections": {
			input: after(7, "c: {k: [&x 1]}\ne: [{f: *x}]"),
			err:   lost,
		},
		"alias under a merge key": {input: after(7, "c: &x {q: 1}\ne: {<<: *x}"), err: lost},
		"alias as a key":          {input: after(7, "c: &x 1\n*x : 2"), err: lost},
		"other anchor with an equal value": {
			input: after(1, "c: &x 1\ne: *x"),
			err:   lost,
		},
		"other anchor with an equal text and another tag": {
			input: after(1, "c: !!str &x 1\ne: *x"),
			err:   lost,
		},
		"no other anchor": {
			input: withoutAnchor{B: replacing{V: "c: &x 1\ne: *x", C: 4}},
			err:   lost,
		},
		"other anchor in the same YAML": {
			input: withoutAnchor{B: replacing{V: "b: &x 1\nc: &x 2\ne: *x", C: 4}},
			err:   lost,
		},
		"first of two aliases": {
			input: after(7, "c: {k: &x 1, l: &y 2}\ne: *x\nf: *y"),
			err:   lost,
		},
		"nested inline struct": {
			input: nested{A: 7, B: outer{N: inner{V: "c: &x 1\ne: *x"}, C: 4}},
			err:   lost,
		},
		"entry of a pointer in full": {
			input: copied{
				X: pointer,
				Y: 6,
				A: 7,
				B: beside{M: map[string]int{"c": 9}, P: pointer},
			},
			err: lost,
		},
		"alias of a later anchor that remains": {
			input: after(7, "c: &x 1\nd: &x 2\ne: *x"),
			want:  stringtest.LinesLF("a: &x 7", "b:", "  d: &x 2", "  e: *x", "  c: 4"),
		},
		"alias of an anchor of the document": {
			input: after(7, "c: 1\ne: *x"),
			want:  stringtest.LinesLF("a: &x 7", "b:", "  e: *x", "  c: 4"),
		},
		"alias in the YAML of a later marshaler": {
			input: withLater{A: 7, B: replacing{V: "c: &x 1\ne: 2", C: 4}, D: "*x"},
			want:  stringtest.LinesLF("a: &x 7", "b:", "  e: 2", "  c: 4", "d: *x"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := yaml.Marshal(tc.input)
			if tc.err != "" {
				require.EqualError(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))
		})
	}
}
