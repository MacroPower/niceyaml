package yamlencode_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	up "github.com/goccy/go-yaml"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/internal/docparse"
	yaml "go.jacobcolvin.com/niceyaml/internal/yamlencode"
)

// TestMarshal_skippedLine checks the marshaler texts where go-yaml's parser
// skips the token group after the anchored value of a scalar tag that it
// reserves. A decode of niceyaml reads a comment line in that group, and
// the copy reads the line below the comment, as the decode does. The copy
// writes the comment lines that the parser skips and no other comment, so
// a decode of its output reads the value of the input. A decode refuses a
// collection under a scalar tag, so a decode of the output then fails as
// the decode of the input does. The copy refuses a text where the parser
// skips a line that is not a comment, as the decode refuses it.
func TestMarshal_skippedLine(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  string
		err   string
		// Marshals the text as the value of a in a map with the key z
		// after it.
		inMap bool
	}{
		"comment line after a flow sequence": {
			input: stringtest.LinesLF("p: !!str &k [1]", "# l", "q: 1"),
			want:  stringtest.LinesLF("p: !!str &k [1]", "# l", "q: 1"),
		},
		"comment lines after a flow sequence": {
			// The parser skips "# l" and reads "# m" as the head comment
			// of q.
			input: stringtest.LinesLF("p: !!str &k [1]", "# l", "# m", "q: 1"),
			want:  stringtest.LinesLF("p: !!str &k [1]", "# l", "q: 1"),
		},
		"comment line after a flow mapping in a sequence entry": {
			input: stringtest.LinesLF("- a: !!null &k {x: 1}", "  # c", "  b: 2", "- 3"),
			want:  stringtest.LinesLF("- a: !!null &k {x: 1}", "  # c", "  b: 2", "- 3"),
		},
		"comment line after a scalar below the anchor": {
			input: stringtest.LinesLF("r: !!int &j", "  4", "# m", "s: 5"),
			want:  stringtest.LinesLF("r: !!int &j 4", "# m", "s: 5"),
		},
		"comment line after each of two values": {
			input: stringtest.LinesLF("p: !!str &k [1]", "# l", "q: 1", "r: !!int &j [2]", "# m", "s: 5"),
			want:  stringtest.LinesLF("p: !!str &k [1]", "# l", "q: 1", "r: !!int &j [2]", "# m", "s: 5"),
		},
		"other comments": {
			// The copy drops "# y", so the error of a decode of a
			// collection under the tag lands a line higher in the output.
			// A decode reads the scalar here.
			input: stringtest.LinesLF("a: 1 # x", "# y", "p: !!int &k", "  4", "# l", "q: 1 # z"),
			want:  stringtest.LinesLF("a: 1", "p: !!int &k 4", "# l", "q: 1"),
		},
		"line comment and comment line after a flow sequence": {
			// The parser takes "# c" as the line comment of the sequence,
			// and it skips "# l" in place of the line of q.
			input: stringtest.LinesLF("p: !!str &k [1] # c", "# l", "q: 1"),
			want:  stringtest.LinesLF("p: !!str &k [1]", "# l", "q: 1"),
		},
		"foot comment and comment line after a block sequence": {
			// The parser reads "# f" as the foot comment of the sequence,
			// and it skips "# l".
			input: stringtest.LinesLF("p: !!str &k", "  - 1", "  # f", "# l", "q: 1"),
			want:  stringtest.LinesLF("p: !!str &k", "  - 1", "# l", "q: 1"),
		},
		"comment line after a flow sequence before a sequence entry": {
			input: stringtest.LinesLF("- !!str &k [1]", "# c", "- 2"),
			want:  stringtest.LinesLF("- !!str &k [1]", "# c", "- 2"),
		},
		"line comment and comment line after a flow sequence before a sequence entry": {
			input: stringtest.LinesLF("- !!str &k [1] # c", "# l", "- 2"),
			want:  stringtest.LinesLF("- !!str &k [1]", "# l", "- 2"),
		},
		"comment line after a flow sequence in a nested sequence": {
			input: stringtest.LinesLF("- - !!str &k [1]", "  # c", "  - 2", "- 3"),
			want:  stringtest.LinesLF("- - !!str &k [1]", "  # c", "  - 2", "- 3"),
		},
		"comment line after a flow sequence in a mapping before a sequence entry": {
			input: stringtest.LinesLF("- a: !!str &k [1]", "  # c", "- 2"),
			want:  stringtest.LinesLF("- a: !!str &k [1]", "# c", "- 2"),
		},
		"comment line after each of two values before sequence entries": {
			input: stringtest.LinesLF("- !!str &k [1]", "# c", "- 2", "- !!int &j [3]", "# d", "- 4"),
			want:  stringtest.LinesLF("- !!str &k [1]", "# c", "- 2", "- !!int &j [3]", "# d", "- 4"),
		},
		"comment line after a scalar on the line of the anchor": {
			// The parser does not skip a group after "x", so "# c" stays
			// in the tree, and the copy leaves it out.
			input: stringtest.LinesLF("- !!str &k x", "# c", "- 2", "- !!int &j", "  1", "# d", "- 3"),
			want:  stringtest.LinesLF("- !!str &k x", "- 2", "- !!int &j 1", "# d", "- 3"),
		},
		"sequence entry after the second value": {
			// A decode refuses the text on line 5, and so does the copy.
			input: stringtest.LinesLF("- !!str &k [1]", "# c", "- 2", "- !!str &j [3]", "- 4"),
			err:   "[5:3] value is not allowed in this context",
		},
		"sequence entry after a flow sequence": {
			input: stringtest.LinesLF("- !!str &k [1]", "- 2"),
			err:   "value is not allowed in this context",
		},
		"line comment after a flow sequence before a sequence entry": {
			// The parser takes the comment as the line comment of the
			// sequence, so it skips the "-" of the entry below it.
			input: stringtest.LinesLF("- !!str &k [1] # c", "- 2"),
			err:   "value is not allowed in this context",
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
		"comment line after an anchor without a value": {
			// A decode reads {k1: ""}, because the parser takes "# c" as
			// the value of the anchor. The copy does not read the comment,
			// as it refuses the text without it. With the comment, the copy
			// writes the anchor alone, and a decode nests z in its value.
			input: stringtest.LinesLF("k1: !!str &e", "# c"),
			inMap: true,
			err:   "undefined anchor value",
		},
		"comment line after an anchor without a value in a sequence": {
			input: stringtest.LinesLF("- !!str &e", "# c"),
			inMap: true,
			err:   "undefined anchor value",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var value any = rawYAML(tc.input)

			if tc.inMap {
				value = map[string]any{"a": rawYAML(tc.input), "z": 1}
			}

			got, err := yaml.Marshal(value)
			if tc.err != "" {
				require.ErrorContains(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))

			// A decode refuses a collection under a scalar tag, so the
			// output then fails as the input does.
			var want, back any

			wantErr := niceyaml.NewSourceFromString(tc.input).DecodeInto(t.Context(), &want)
			backErr := niceyaml.NewSourceFromString(string(got)).DecodeInto(t.Context(), &back)

			if wantErr != nil {
				require.EqualError(t, backErr, wantErr.Error())

				return
			}

			require.NoError(t, backErr)
			assert.Equal(t, want, back)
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
		"comment alone": {
			input: "# c",
			err:   yaml.ErrNoNode,
		},
		"empty text": {
			input: "",
			err:   yaml.ErrNoNode,
		},
		"empty documents": {
			input: stringtest.LinesLF("# a", "---", "# b"),
			err:   yaml.ErrNoNode,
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
				require.ErrorContains(t, err, tc.msg)

				return
			}

			require.NoError(t, err)

			want, err := yaml.Marshal(map[string]any{"k": rawYAML(tc.want)})
			require.NoError(t, err)
			assert.Equal(t, string(want), string(got))
		})
	}
}

// TestMarshal_noNode checks that the copy refuses a marshaler text without
// a node in each place of a value. Go-yaml's encoder returns a nil node
// for such a text, which its printer writes as "<nil>" or as a panic
// message, and on which the encode of a struct field panics.
func TestMarshal_noNode(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input any
	}{
		"value": {
			input: rawYAML("# c"),
		},
		"map value": {
			input: map[string]rawYAML{"v": "# c"},
		},
		"sequence entry": {
			input: []rawYAML{"# c"},
		},
		"struct field": {
			input: struct{ V rawYAML }{V: "# c"},
		},
		"interface struct field": {
			input: struct{ V any }{V: rawYAML("---")},
		},
		"omitempty struct field": {
			input: struct {
				V rawYAML `yaml:",omitempty"`
			}{V: " "},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := yaml.Marshal(tc.input)
			require.ErrorIs(t, err, yaml.ErrNoNode)
			assert.Empty(t, got)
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
		"tag on an empty value in a compact mapping key before a key": {
			input: stringtest.LinesLF("? a: !t", "b: 1"),
			err:   "go-yaml nests the lines after the tag !t in its value, but YAML reads them outside it",
		},
		"misnested line before a line that the parse leaves out": {
			input: stringtest.LinesLF("a: !t", "b: 1", "p: !!str &k [1]", "q: 1"),
			err:   "go-yaml nests the lines after the tag !t in its value, but YAML reads them outside it",
		},
		// The parse without comments fails, so the copy parses the text
		// again with comments. An anchor on an empty value still nests a
		// line in that parse, and a decode refuses the text as misnested.
		"anchor on an empty value after an anchor on an empty value": {
			input: stringtest.LinesLF("k0: !!str &e", "# c", "k1: !!str &e", "# c"),
			err:   "go-yaml nests the lines after the anchor &e in its value, but YAML reads them outside it",
		},
		"anchor on an empty value after a skipped comment line": {
			input: stringtest.LinesLF("- !!null &n {x: 1}", "# c", "- !!str &e", "- 3"),
			err:   "go-yaml nests the lines after the anchor &e in its value, but YAML reads them outside it",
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

func TestParseDocument(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		err   error
		input string
		// The text of the node.
		want string
		msg  string
	}{
		"value": {
			input: stringtest.LinesLF("a: 1"),
			want:  "a: 1",
		},
		"byte order mark before a key": {
			input: "\ufeffa: 1",
			want:  "a: 1",
		},
		"comment alone": {
			input: "# c",
			err:   yaml.ErrNoNode,
			msg:   "marshaler YAML holds no node",
		},
		"two documents": {
			input: stringtest.LinesLF("a: 1", "---", "b: 2"),
			err:   yaml.ErrDocuments,
			msg:   "a document starts at line 3",
		},
		"directive": {
			input: stringtest.LinesLF("x: 1", "...", "%YAML 1.2", "---", "y: 2"),
			err:   yaml.ErrDirective,
			msg:   "marshaler YAML holds a directive: %YAML at line 3",
		},
		"misnested line": {
			input: stringtest.LinesLF("a: !t", "b: 1"),
			err:   yaml.ErrMisnested,
			msg:   "go-yaml nests the lines after the tag !t in its value, but YAML reads them outside it",
		},
		"line that the parse leaves out": {
			input: stringtest.LinesLF("p: !!str &k [1]", "q: 1"),
			err:   yaml.ErrDropped,
			msg:   "go-yaml leaves out line 2 after the value of the tag !!str, but YAML reads it",
		},
		"key below a single pair of a flow sequence": {
			input: stringtest.LinesLF("[a: b", " c: d]"),
			err:   docparse.ErrFlowPair,
			msg:   "',' or ']' must be specified",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := yaml.ParseDocument([]byte(tc.input))
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				require.ErrorContains(t, err, tc.msg)
				assert.Nil(t, got)

				for _, other := range []error{
					yaml.ErrDocuments, yaml.ErrNoNode, yaml.ErrDirective, yaml.ErrMisnested,
					yaml.ErrDropped, yaml.ErrParserPanic, docparse.ErrFlowPair,
				} {
					if !errors.Is(other, tc.err) {
						require.NotErrorIs(t, err, other)
					}
				}

				return
			}

			require.NoError(t, err)
			require.NotNil(t, got)
			assert.Equal(t, tc.want, got.String())
		})
	}
}

func TestParseDocument_directive(t *testing.T) {
	t.Parallel()

	_, err := yaml.ParseDocument([]byte(stringtest.LinesLF("%TAG !e! tag:example.com,2000:", "---", "!e!x a")))

	directive, ok := errors.AsType[*yaml.DirectiveError](err)
	require.True(t, ok)
	require.NotNil(t, directive.Directive)
	assert.Equal(t, 1, directive.Directive.Start.Position.Line)
	assert.Equal(t, "marshaler YAML holds a directive: %TAG at line 1", err.Error())
}

func TestParseDocument_syntaxError(t *testing.T) {
	t.Parallel()

	// The error of a misnested line reads as its syntax error, without the
	// text of the sentinel, and unwraps to it.
	_, err := yaml.ParseDocument([]byte(stringtest.LinesLF("a: !t", "b: 1")))

	syntax, ok := errors.AsType[*up.SyntaxError](err)
	require.True(t, ok)
	assert.Equal(t, syntax.Error(), err.Error())
	assert.Equal(t, 1, syntax.Token.Position.Line)
	assert.Equal(t, 4, syntax.Token.Position.Column)
}
