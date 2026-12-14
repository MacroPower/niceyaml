package yamltest_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"go.jacobcolvin.com/niceyaml/internal/yamltest"
)

func TestRequireReadsAsJSON(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		js   string
		yml  string
		want bool
	}{
		"a string":                         {js: `"\n"`, yml: `"\n"`, want: true},
		"a string that reads as another":   {js: `"\n"`, yml: "|\n\n"},
		"a tab inside a plain scalar":      {js: `{"a": "b\tc"}`, yml: "a: b\tc\n", want: true},
		"an integer that reads as uint64":  {js: `1`, yml: "1", want: true},
		"a negative integer":               {js: `-3`, yml: "-3", want: true},
		"a large integer":                  {js: `12345678901234567890`, yml: "12345678901234567890", want: true},
		"an integer of another value":      {js: `12345678901234567890`, yml: "12345678901234567891"},
		"a float in exponent form":         {js: `1e-07`, yml: "1.0e-07", want: true},
		"a float that reads as a string":   {js: `1e-07`, yml: "1e-07"},
		"a float that reads as an integer": {js: `1.5`, yml: "1"},
		"an object": {
			js:   `{"<<": {"a": [1, null, true]}}`,
			yml:  "\"<<\":\n  a: [1, null, true]",
			want: true,
		},
		"an object that reads as a merge":  {js: `{"<<": {"a": 1}}`, yml: "<<:\n  a: 1"},
		"an object that reads as a string": {js: `{"a": 1}`, yml: `"{a: 1}"`},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			rec := record(func(tb *recordingTB) { yamltest.RequireReadsAsJSON(tb, tc.js, tc.yml) })

			assert.Equal(t, tc.want, !rec.failed, rec.msg)
		})
	}
}
