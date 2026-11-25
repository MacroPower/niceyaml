package yamlencode_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	yaml "go.jacobcolvin.com/niceyaml/internal/yamlencode"
)

// TestMarshal_skippedLine checks the marshaler texts where go-yaml's parser
// skips the token group after the anchored value of a scalar tag that it
// reserves. A decode of niceyaml reads a comment line in that group, and
// the copy reads the line below the comment, as the decode does. The copy
// refuses a text where the parser skips a line that is not a comment, as
// the decode refuses it.
func TestMarshal_skippedLine(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  string
		err   string
	}{
		"comment line after a flow sequence": {
			input: stringtest.LinesLF("p: !!str &k [1]", "# l", "q: 1"),
			want:  stringtest.LinesLF("p: !!str &k [1]", "q: 1"),
		},
		"comment lines after a flow sequence": {
			input: stringtest.LinesLF("p: !!str &k [1]", "# l", "# m", "q: 1"),
			want:  stringtest.LinesLF("p: !!str &k [1]", "q: 1"),
		},
		"comment line after a flow mapping in a sequence entry": {
			input: stringtest.LinesLF("- a: !!null &k {x: 1}", "  # c", "  b: 2", "- 3"),
			want:  stringtest.LinesLF("- a: !!null &k {x: 1}", "  b: 2", "- 3"),
		},
		"comment line after a scalar below the anchor": {
			input: stringtest.LinesLF("r: !!int &j", "  4", "# m", "s: 5"),
			want:  stringtest.LinesLF("r: !!int &j 4", "s: 5"),
		},
		"comment line after each of two values": {
			input: stringtest.LinesLF("p: !!str &k [1]", "# l", "q: 1", "r: !!int &j [2]", "# m", "s: 5"),
			want:  stringtest.LinesLF("p: !!str &k [1]", "q: 1", "r: !!int &j [2]", "s: 5"),
		},
		"other comments": {
			input: stringtest.LinesLF("a: 1 # x", "# y", "p: !!str &k [1]", "# l", "q: 1 # z"),
			want:  stringtest.LinesLF("a: 1", "p: !!str &k [1]", "q: 1"),
		},
		"line comment and comment line after a flow sequence": {
			// The parser takes "# c" as the line comment of the sequence,
			// and it skips "# l" in place of the line of q.
			input: stringtest.LinesLF("p: !!str &k [1] # c", "# l", "q: 1"),
			want:  stringtest.LinesLF("p: !!str &k [1]", "q: 1"),
		},
		"foot comment and comment line after a block sequence": {
			input: stringtest.LinesLF("p: !!str &k", "  - 1", "  # f", "# l", "q: 1"),
			want:  stringtest.LinesLF("p: !!str &k", "  - 1", "q: 1"),
		},
		"key after a flow sequence": {
			input: stringtest.LinesLF("p: !!str &k [1]", "q: 1"),
			err:   "go-yaml leaves out line 2 after the value of the tag !!str, but YAML reads it",
		},
		"line comment after a flow sequence": {
			// The parser takes the comment as the line comment of the
			// sequence, so it skips the line below it.
			input: stringtest.LinesLF("p: !!str &k [1] # l", "q: 1"),
			err:   "go-yaml leaves out line 2 after the value of the tag !!str, but YAML reads it",
		},
		"key after the second value": {
			input: stringtest.LinesLF("p: !!str &k [1]", "# l", "q: 1", "r: !!int &j [2]", "s: 5"),
			err:   "go-yaml leaves out line 5 after the value of the tag !!int, but YAML reads it",
		},
		"comment line inside a value below the anchor": {
			input: stringtest.LinesLF("r: !!int &j", "  # m", "  4", "s: 5"),
			err:   "go-yaml leaves out line 4 after the value of the tag !!int, but YAML reads it",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := yaml.Marshal(rawYAML(tc.input))
			if tc.err != "" {
				require.ErrorContains(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))
		})
	}
}

// TestMarshal_skippedLineTime checks that the time of a marshal of a
// text with many comment lines after anchored values of reserved scalar
// tags grows in proportion to those values. The copy looks for the
// comments between each such value and the line that the parser leaves
// out. A scan of the whole text for each value makes the time grow with
// the square of the values.
//
// Each turn times one marshal of a text of 4000 values and 16 marshals of
// a text of 250 values. Both sides marshal as many values and allocate
// about as much, and a load on the machine during the turn slows both
// sides. The test compares the median of the ratios of the turns, so a
// load that slows one side of a few turns does not move the bound. With
// a search that starts after each value, the ratio of a turn stays
// within about 0.5 to 1.2, with or without the race detector. With a
// scan of the whole text for each value, it reaches about 5 to 6. The
// bound of 2.5 sits between the two. The test measures time, so it does
// not run in parallel.
//
//nolint:paralleltest // See above.
func TestMarshal_skippedLineTime(t *testing.T) {
	const (
		small = 250
		large = 16 * small
		turns = 5
	)

	text := func(count int) rawYAML {
		var b strings.Builder

		for i := range count {
			fmt.Fprintf(&b, "p%[1]d: !!str &k%[1]d [1]\n# l\nq%[1]d: 1\n", i)
		}

		return rawYAML(b.String())
	}

	elapsed := func(input rawYAML, reps int) time.Duration {
		start := time.Now()

		for range reps {
			_, err := yaml.Marshal(input)
			require.NoError(t, err)
		}

		return time.Since(start)
	}

	smallText, largeText := text(small), text(large)
	ratios := make([]float64, 0, turns)

	for range turns {
		long := elapsed(largeText, 1)
		short := elapsed(smallText, large/small)
		ratios = append(ratios, float64(long)/float64(short))
	}

	slices.Sort(ratios)

	// The time of a value of the long text over that of the short text.
	ratio := ratios[turns/2]
	assert.Less(t, ratio, 2.5,
		"a marshal of %d values against %d marshals of %d values, ratios of the turns: %v",
		large, large/small, small, ratios)
}

// TestMarshal_documents checks that the copy writes the node of a
// marshaler text with one document that holds a node. It refuses a text
// with more than one such document and a text with a directive, where
// go-yaml's encoder writes the first document, or the directive alone.
func TestMarshal_documents(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		err   error
		input string
		want  string
		msg   string
	}{
		"document start": {
			input: stringtest.LinesLF("---", "a: 1"),
			want:  stringtest.LinesLF("a: 1"),
		},
		"empty document after the value": {
			input: stringtest.LinesLF("a: 1", "---"),
			want:  stringtest.LinesLF("a: 1"),
		},
		"empty document before the value": {
			input: stringtest.LinesLF("---", "---", "a: 1"),
			want:  stringtest.LinesLF("a: 1"),
		},
		"two documents": {
			input: stringtest.LinesLF("a: 1", "---", "b: 2"),
			err:   yaml.ErrDocuments,
			msg:   "a document starts at line 3",
		},
		"second document with an explicit key": {
			input: stringtest.LinesLF("a: 1", "---", "? x", ": y"),
			err:   yaml.ErrDocuments,
			msg:   "a document starts at line 3",
		},
		"two documents after an empty one": {
			input: stringtest.LinesLF("---", "a: 1", "...", "---", "b: 2"),
			err:   yaml.ErrDocuments,
			msg:   "a document starts at line 5",
		},
		"YAML directive": {
			input: stringtest.LinesLF("%YAML 1.2", "---", "a: 1"),
			err:   yaml.ErrDirective,
			msg:   "%YAML at line 1",
		},
		"TAG directive": {
			input: stringtest.LinesLF("%TAG !e! tag:example.com,2000:", "---", "!e!x a"),
			err:   yaml.ErrDirective,
			msg:   "%TAG at line 1",
		},
		"directive alone": {
			input: stringtest.LinesLF("%YAML 1.2", "---"),
			err:   yaml.ErrDirective,
		},
		"directive before the second document": {
			input: stringtest.LinesLF("a: 1", "...", "%YAML 1.2", "---", "b: 2"),
			err:   yaml.ErrDirective,
			msg:   "%YAML at line 3",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := yaml.Marshal(map[string]any{"k": rawYAML(tc.input)})
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				assert.ErrorContains(t, err, tc.msg)

				return
			}

			require.NoError(t, err)

			want, err := yaml.Marshal(map[string]any{"k": rawYAML(tc.want)})
			require.NoError(t, err)
			assert.Equal(t, string(want), string(got))
		})
	}
}

// TestMarshal_misnested checks that the copy refuses a marshaler text
// where go-yaml's parser nests the lines after a tag or an anchor on an
// empty value in that value, as a decode of niceyaml refuses it. Go-yaml's
// encoder writes the nested reading, which reads back as another value.
func TestMarshal_misnested(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  string
		err   string
	}{
		"anchor on an empty value before a sequence entry": {
			input: stringtest.LinesLF("- k1: !!str &e", "- 2"),
			err:   "go-yaml nests the lines after the anchor &e in its value, but YAML reads them outside it",
		},
		"anchor on an empty value before a comment and a sequence entry": {
			input: stringtest.LinesLF("- 1", "- k1: !!t &e", "  # d", "- 2"),
			err:   "go-yaml nests the lines after the anchor &e in its value, but YAML reads them outside it",
		},
		"anchor on an empty value before a comment line and a key": {
			input: stringtest.LinesLF("k1: !!str &e", "# c", "k2: 1"),
			err:   "go-yaml nests the lines after the anchor &e in its value, but YAML reads them outside it",
		},
		"tag on an empty value before a key": {
			input: stringtest.LinesLF("a: !t", "b: 1"),
			err:   "go-yaml nests the lines after the tag !t in its value, but YAML reads them outside it",
		},
		"anchor on an empty item before a key": {
			input: stringtest.LinesLF("r0:", "- &x0", "r1: 1"),
			err:   "go-yaml nests the lines after the anchor &x0 in its value, but YAML reads them outside it",
		},
		"misnested line before a line that the parse leaves out": {
			input: stringtest.LinesLF("a: !t", "b: 1", "p: !!str &k [1]", "q: 1"),
			err:   "go-yaml nests the lines after the tag !t in its value, but YAML reads them outside it",
		},
		"tag on an empty value before a nested key": {
			input: stringtest.LinesLF("a: !t", "  b: 1"),
			want:  stringtest.LinesLF("a: !t", "  b: 1"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := yaml.Marshal(rawYAML(tc.input))
			if tc.err != "" {
				require.ErrorContains(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))
		})
	}
}
