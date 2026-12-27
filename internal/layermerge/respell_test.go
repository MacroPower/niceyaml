package layermerge_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	"go.jacobcolvin.com/niceyaml/internal/layermerge"
)

func TestReader_Read_TaggedAlias(t *testing.T) {
	t.Parallel()

	// Each input holds the alias in its last line, and want is the text of
	// that line in the merged document.
	tcs := map[string]struct {
		input string
		refs  []string
		want  string
	}{
		"a string tag on a hexadecimal number": {
			input: stringtest.LinesLF("x: &x 0x10", "a: !!str *x"),
			want:  `a: !!str "16"`,
		},
		"a string tag on a float": {
			input: stringtest.LinesLF("x: &x !!float 1e3", "a: !!str *x"),
			want:  `a: !!str "1000"`,
		},
		"a string tag on a boolean": {
			input: stringtest.LinesLF("x: &x !!bool yes", "a: !!str *x"),
			want:  `a: !!str "true"`,
		},
		"a string tag on not a number": {
			input: stringtest.LinesLF("x: &x .NaN", "a: !!str *x"),
			want:  `a: !!str "NaN"`,
		},
		"a string tag on a scalar under a null tag": {
			input: stringtest.LinesLF("x: &x !!null hi", "a: !!str *x"),
			want:  `a: !!str ""`,
		},
		"a string tag on binary data": {
			input: stringtest.LinesLF("x: &x !!binary aGk=", "a: !!str *x"),
			want:  `a: !!str "[104 105]"`,
		},
		"a string tag on a block of binary data": {
			input: stringtest.LinesLF("x: &x !!binary |", "  aGk=", "a: !!str *x"),
			want:  `a: !!str "[104 105]"`,
		},
		"a verbatim string tag": {
			input: stringtest.LinesLF("x: &x 0x10", "a: !<tag:yaml.org,2002:str> *x"),
			want:  `a: !<tag:yaml.org,2002:str> "16"`,
		},
		"a string tag on a reference document": {
			input: "a: !!str *r\n",
			refs:  []string{"r: &r 0x10\n"},
			want:  `a: !!str "16"`,
		},
		"a string tag on an alias in a reference document": {
			input: "a: !!str *r\n",
			refs:  []string{stringtest.LinesLF("n: &n 0x10", "r: &r !!int *n")},
			want:  `a: !!str "16"`,
		},
		"a scalar that reads the same keeps its spelling": {
			input: stringtest.LinesLF("x: &x 5", "a: !!str *x"),
			want:  "a: !!str 5",
		},
		"a float tag keeps the spelling of a number": {
			input: stringtest.LinesLF("x: &x 0x10", "a: !!float *x"),
			want:  "a: !!float 0x10",
		},
		"a boolean tag on a float": {
			input: stringtest.LinesLF(`x: &x !!float "1.0"`, "a: !!bool *x"),
			want:  `a: !!bool "1"`,
		},
		"a binary tag on a string that spells a null": {
			input: stringtest.LinesLF("x: &x !!str null", "a: !!binary *x"),
			want:  "a: !!binary null",
		},
		"a binary tag on a null": {
			input: stringtest.LinesLF("x: &x null", "a: !!binary *x"),
			want:  "a: !!binary",
		},
		"a binary tag on a number that spells base64": {
			input: stringtest.LinesLF("x: &x 0x10", "a: !!binary *x"),
			want:  "a: !!binary 0x10",
		},
		"a binary tag on a converted number": {
			input: stringtest.LinesLF("x: &x !!int 0x1234", "a: !!binary *x"),
			want:  `a: !!binary "4660"`,
		},
		"a string tag on binary data that spells a null": {
			input: stringtest.LinesLF("x: &x !!binary null", "a: !!str *x"),
			want:  `a: !!str "[158 233 101]"`,
		},
		"a string tag on empty bytes": {
			input: stringtest.LinesLF("x: &x !!binary", "a: !!str *x"),
			want:  `a: !!str "[]"`,
		},
		"a local tag on empty bytes": {
			input: stringtest.LinesLF("x: &x !!binary", "a: !t *x"),
			want:  "a: !!binary",
		},
		"a local tag on binary data that spells a null": {
			input: stringtest.LinesLF("x: &x !!binary null", "a: !t *x"),
			want:  "a: !!binary null",
		},
		"a local tag on a string keeps the tag": {
			input: stringtest.LinesLF("x: &x hi", "a: !t *x"),
			want:  "a: !t hi",
		},
		"a local tag on a number leaves out the tag": {
			input: stringtest.LinesLF("x: &x 0x10", "a: !t *x"),
			want:  "a: 0x10",
		},
		"a chain of local tags on a number leaves out the tags": {
			input: stringtest.LinesLF("x: &x !!int 0x10", "y: &y !u *x", "z: &z !v *y", "a: !t *z"),
			want:  "a: !!int 0x10",
		},
		"a string tag below local tags": {
			input: stringtest.LinesLF("x: &x 0x10", "y: &y !!str *x", "z: &z !t *y", "a: !u *z"),
			want:  `a: !u "16"`,
		},
		"a local tag on an integer tag": {
			input: stringtest.LinesLF(`x: &x !!int "5"`, "a: !t *x"),
			want:  `a: !!int "5"`,
		},
		"a local tag on a null": {
			input: stringtest.LinesLF("x: &x null", "a: !t *x"),
			want:  "a: !t",
		},
		"a local tag on a mapping keeps the tag": {
			input: stringtest.LinesLF("x: &x {}", "a: !t *x"),
			want:  "a: !t {}",
		},
		"a string tag inside its own anchor": {
			input: stringtest.LinesLF("a: &a", "  b: !!str *a"),
			want:  "  b: !!str",
		},
		"a binary tag through a null tag on a local tag": {
			input: stringtest.LinesLF("n: &n !x null", "m: &m !!null *n", "a: !!binary *m"),
			want:  `a: !!binary ""`,
		},
		"a string tag through a null tag on a string tag": {
			input: stringtest.LinesLF("n: &n !!str null", "m: &m !!null *n", "a: !!str *m"),
			want:  `a: !!str ""`,
		},
		"an untagged alias of a tagged alias": {
			input: stringtest.LinesLF("n: &n 0x10", "m: &m !!str *n", "a: *m"),
			want:  `a: !!str "16"`,
		},
		"a key": {
			input: stringtest.LinesLF("x: &x 0x10", "!!str *x : 1"),
			want:  `!!str "16": 1`,
		},
		"a key at a local tag on a number": {
			input: stringtest.LinesLF("x: &x 0x10", "!t *x : 1"),
			want:  "0x10: 1",
		},
		"a key through a null tag": {
			input: stringtest.LinesLF("n: &n !x null", "m: &m !!null *n", "!!binary *m : 1"),
			want:  `!!binary "": 1`,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			v, err := read(t, tc.input, 0, tc.refs...)
			require.NoError(t, err)

			lines := stringtest.LinesLF(tc.want)
			got := layermerge.Text("", v)

			require.GreaterOrEqual(t, len(got), len(lines), got)
			assert.Equal(t, lines, got[len(got)-len(lines):], got)
		})
	}
}
