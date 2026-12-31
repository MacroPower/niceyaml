package niceyaml_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"iter"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"testing/iotest"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/goccy/go-yaml/token"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/diff"
	"go.jacobcolvin.com/niceyaml/encoder"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/line"
	"go.jacobcolvin.com/niceyaml/matcher"
	"go.jacobcolvin.com/niceyaml/paths"
	"go.jacobcolvin.com/niceyaml/position"
	"go.jacobcolvin.com/niceyaml/printer"
	"go.jacobcolvin.com/niceyaml/schema"
	"go.jacobcolvin.com/niceyaml/style"
	"go.jacobcolvin.com/niceyaml/style/kind"
	"go.jacobcolvin.com/niceyaml/tokens"
)

var (
	// The error a failing reader reports.
	errReadFailed = errors.New("read failed")

	// A mapping of five keys, one on each line.
	sourceFiveLines = stringtest.LinesLF(
		"a: 1",
		"b: 2",
		"c: 3",
		"d: 4",
		"e: 5",
	)

	// Two documents with a byte order mark in front of the header between
	// them.
	sourceMarkedHeader = stringtest.LinesLF("a: 1", "\ufeff---", "b: 2")
)

func TestSource_View_Annotate(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input       string
		annotations map[int]line.Annotation // Line index -> annotation.
		want        string
	}{
		"single line with annotation": {
			input: "key: value\n",
			annotations: map[int]line.Annotation{
				0: {Content: "error", Placement: line.Below},
			},
			want: stringtest.JoinLF(
				"   1 | key: value",
				"     | ^ error",
			),
		},
		"multiple lines one annotation": {
			input: stringtest.Input(`
				first: 1
				second: 2
			`),
			annotations: map[int]line.Annotation{
				1: {Content: "here", Placement: line.Below},
			},
			want: stringtest.JoinLF(
				"   1 | first: 1",
				"   2 | second: 2",
				"     | ^ here",
			),
		},
		"multiple lines multiple annotations": {
			input: stringtest.Input(`
				first: 1
				second: 2
				third: 3
			`),
			annotations: map[int]line.Annotation{
				0: {Content: "start", Placement: line.Below},
				2: {Content: "end", Placement: line.Below},
			},
			want: stringtest.JoinLF(
				"   1 | first: 1",
				"     | ^ start",
				"   2 | second: 2",
				"   3 | third: 3",
				"     | ^ end",
			),
		},
		"mixed annotated and non-annotated": {
			input: stringtest.Input(`
				a: 1
				b: 2
				c: 3
				d: 4
			`),
			annotations: map[int]line.Annotation{
				1: {Content: "middle", Placement: line.Below, Cols: position.NewSpan(2, 2)},
			},
			want: stringtest.JoinLF(
				"   1 | a: 1",
				"   2 | b: 2",
				"     |   ^ middle",
				"   3 | c: 3",
				"   4 | d: 4",
			),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			view := niceyaml.NewSourceFromString(tc.input, niceyaml.WithName("test")).View()

			for idx, ann := range tc.annotations {
				require.Less(t, idx, view.Count(), "annotation index out of range")

				view.AnnotateLine(idx, ann)
			}

			assert.Equal(t, tc.want, view.String())
		})
	}
}

type runePosition struct {
	R   rune
	Pos position.Position
}

// runePositions returns each rune that seq yields, with its position, in
// order.
func runePositions(seq iter.Seq2[position.Position, rune]) []runePosition {
	var got []runePosition

	for pos, r := range seq {
		got = append(got, runePosition{R: r, Pos: pos})
	}

	return got
}

func TestSource_ZeroValue(t *testing.T) {
	t.Parallel()

	// A report reads the Source of each bound error, and a nil SourceError
	// returns a nil Source. Each read in the table answers for a nil
	// Source as it does for an empty Source, and so does each read of the
	// zero value. Offset and PositionAt tell a nil Source from the zero
	// value. The zero value holds an empty text, and a nil Source does not
	// hold text at all.
	var bound *niceyaml.SourceError

	require.Nil(t, bound.Source())

	sources := map[string]*niceyaml.Source{
		"nil":        bound.Source(),
		"zero value": new(niceyaml.Source),
	}

	tcs := map[string]struct {
		read func(s *niceyaml.Source) any
		want any
	}{
		"name": {
			read: func(s *niceyaml.Source) any { return s.Name() },
			want: "",
		},
		"file path": {
			read: func(s *niceyaml.Source) any { return s.FilePath() },
			want: "",
		},
		"tokens": {
			read: func(s *niceyaml.Source) any { return s.Tokens() },
			want: token.Tokens(nil),
		},
		"lines": {
			read: func(s *niceyaml.Source) any { return s.Lines().Len() },
			want: 0,
		},
		"view": {
			read: func(s *niceyaml.Source) any { return s.View().Count() },
			want: 0,
		},
		"excerpts": {
			read: func(s *niceyaml.Source) any { return s.ShowsExcerpts() },
			want: true,
		},
		"positions": {
			read: func(s *niceyaml.Source) any { return s.ReportsPositions() },
			want: true,
		},
		"text": {
			read: func(s *niceyaml.Source) any { return s.Text() },
			want: "",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for via, source := range sources {
				assert.Equal(t, tc.want, tc.read(source), via)
			}
		})
	}

	t.Run("nil Source holds no text to count in", func(t *testing.T) {
		t.Parallel()

		_, ok := bound.Source().Offset(position.New(0, 0))
		assert.False(t, ok)
	})

	t.Run("methods that need a document panic on a nil Source", func(t *testing.T) {
		t.Parallel()

		var s *niceyaml.Source

		tcs := map[string]func(ctx context.Context) error{
			"Documents": func(context.Context) error {
				s.Documents()

				return nil
			},
			"AllDocuments": func(context.Context) error {
				s.AllDocuments()

				return nil
			},
			"Document": func(context.Context) error {
				_, err := s.Document()

				return err //nolint:wrapcheck // The call panics.
			},
			"File": func(context.Context) error {
				_, err := s.File()

				return err //nolint:wrapcheck // The call panics.
			},
			"DecodeInto": func(ctx context.Context) error {
				var v any

				return s.DecodeInto(ctx, &v)
			},
			"Decode": func(ctx context.Context) error {
				_, err := s.Decode[any](ctx)

				return err //nolint:wrapcheck // The call panics.
			},
			"SelfValidate": func(ctx context.Context) error {
				return s.SelfValidate(ctx, &struct{}{})
			},
			"ValidateDocuments": func(ctx context.Context) error {
				return s.ValidateDocuments(ctx, niceyaml.NoValidator())
			},
			"Bind": func(context.Context) error {
				return s.Bind(niceyaml.NewError("bad"))
			},
		}

		for name, call := range tcs {
			assert.Panics(t, func() { assert.NoError(t, call(t.Context())) }, name)
		}

		require.NoError(t, s.Bind(nil))
	})

	t.Run("zero value counts in an empty text", func(t *testing.T) {
		t.Parallel()

		// The zero value holds an empty text, as a Source of "" does, so
		// the start of that text is its one position and its one offset.
		var s niceyaml.Source

		got, ok := s.Offset(position.New(0, 0))
		assert.True(t, ok)
		assert.Equal(t, 0, got)

		_, ok = s.Offset(position.New(0, 1))
		assert.False(t, ok)

		pos, ok := s.PositionAt(0)
		assert.True(t, ok)
		assert.Equal(t, position.New(0, 0), pos)

		_, ok = s.PositionAt(1)
		assert.False(t, ok)
	})

	t.Run("zero value holds one empty document", func(t *testing.T) {
		t.Parallel()

		var s niceyaml.Source

		file, err := s.File()
		require.NoError(t, err)
		assert.NotNil(t, file)

		assert.True(t, yamltest.Documents(t, &s, 1)[0].IsEmpty())
	})
}

func TestSource_Runes(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input  string
		ranges []position.Range
		// The rune after which the loop stops, or 0 to read every rune.
		stop rune
		want []runePosition
	}{
		"simple key-value": {
			input: "a: b\n",
			want: []runePosition{
				{R: 'a', Pos: position.New(0, 0)},
				{R: ':', Pos: position.New(0, 1)},
				{R: ' ', Pos: position.New(0, 2)},
				{R: 'b', Pos: position.New(0, 3)},
				{R: '\n', Pos: position.New(0, 4)},
			},
		},
		"multi-line": {
			input: stringtest.LinesLF("a: 1", "b: 2"),
			want: []runePosition{
				{R: 'a', Pos: position.New(0, 0)},
				{R: ':', Pos: position.New(0, 1)},
				{R: ' ', Pos: position.New(0, 2)},
				{R: '1', Pos: position.New(0, 3)},
				{R: '\n', Pos: position.New(0, 4)},
				{R: 'b', Pos: position.New(1, 0)},
				{R: ':', Pos: position.New(1, 1)},
				{R: ' ', Pos: position.New(1, 2)},
				{R: '2', Pos: position.New(1, 3)},
				{R: '\n', Pos: position.New(1, 4)},
			},
		},
		"utf8 - multibyte char": {
			input: "k: ü\n",
			want: []runePosition{
				{R: 'k', Pos: position.New(0, 0)},
				{R: ':', Pos: position.New(0, 1)},
				{R: ' ', Pos: position.New(0, 2)},
				{R: 'ü', Pos: position.New(0, 3)},
				{R: '\n', Pos: position.New(0, 4)},
			},
		},
		"utf8 - japanese": {
			input: "k: 日本\n",
			want: []runePosition{
				{R: 'k', Pos: position.New(0, 0)},
				{R: ':', Pos: position.New(0, 1)},
				{R: ' ', Pos: position.New(0, 2)},
				{R: '日', Pos: position.New(0, 3)},
				{R: '本', Pos: position.New(0, 4)},
				{R: '\n', Pos: position.New(0, 5)},
			},
		},
		"nested with indent": {
			input: stringtest.LinesLF(
				"p:",
				"  c: v",
			),
			want: []runePosition{
				{R: 'p', Pos: position.New(0, 0)},
				{R: ':', Pos: position.New(0, 1)},
				{R: '\n', Pos: position.New(0, 2)},
				{R: ' ', Pos: position.New(1, 0)},
				{R: ' ', Pos: position.New(1, 1)},
				{R: 'c', Pos: position.New(1, 2)},
				{R: ':', Pos: position.New(1, 3)},
				{R: ' ', Pos: position.New(1, 4)},
				{R: 'v', Pos: position.New(1, 5)},
				{R: '\n', Pos: position.New(1, 6)},
			},
		},
		// The content of a literal block lies on the lines below its
		// header, and the block keeps its final line break.
		"literal block": {
			input: stringtest.LinesLF(
				"s: |",
				"  a",
				"  b",
			),
			want: []runePosition{
				{R: 's', Pos: position.New(0, 0)},
				{R: ':', Pos: position.New(0, 1)},
				{R: ' ', Pos: position.New(0, 2)},
				{R: '|', Pos: position.New(0, 3)},
				{R: '\n', Pos: position.New(0, 4)},
				{R: ' ', Pos: position.New(1, 0)},
				{R: ' ', Pos: position.New(1, 1)},
				{R: 'a', Pos: position.New(1, 2)},
				{R: '\n', Pos: position.New(1, 3)},
				{R: ' ', Pos: position.New(2, 0)},
				{R: ' ', Pos: position.New(2, 1)},
				{R: 'b', Pos: position.New(2, 2)},
				{R: '\n', Pos: position.New(2, 3)},
			},
		},
		"empty": {
			input: "",
			want:  nil,
		},
		"empty with a range": {
			input:  "",
			ranges: []position.Range{yamltest.LineRange(0, 0, 5)},
		},
		// The range covers "b: 2" on line 1, and leaves its end out.
		"single range filters runes correctly": {
			input:  sourceFiveLines,
			ranges: []position.Range{yamltest.LineRange(1, 0, 4)},
			want: []runePosition{
				{R: 'b', Pos: position.New(1, 0)},
				{R: ':', Pos: position.New(1, 1)},
				{R: ' ', Pos: position.New(1, 2)},
				{R: '2', Pos: position.New(1, 3)},
			},
		},
		// Line 1 from column 2 through its newline at column 4, then
		// columns 0 and 1 of line 2.
		"range spanning multiple lines": {
			input:  sourceFiveLines,
			ranges: []position.Range{position.NewRange(position.New(1, 2), position.New(2, 2))},
			want: []runePosition{
				{R: ' ', Pos: position.New(1, 2)},
				{R: '2', Pos: position.New(1, 3)},
				{R: '\n', Pos: position.New(1, 4)},
				{R: 'c', Pos: position.New(2, 0)},
				{R: ':', Pos: position.New(2, 1)},
			},
		},
		"out-of-range yields nothing": {
			input:  sourceFiveLines,
			ranges: []position.Range{yamltest.LineRange(100, 0, 10)},
		},
		"multiple ranges": {
			input: sourceFiveLines,
			ranges: []position.Range{
				yamltest.LineRange(0, 0, 1),
				yamltest.LineRange(2, 0, 1),
			},
			want: []runePosition{
				{R: 'a', Pos: position.New(0, 0)},
				{R: 'c', Pos: position.New(2, 0)},
			},
		},
		"early break": {
			input: "abc\n",
			stop:  'b',
			want: []runePosition{
				{R: 'a', Pos: position.New(0, 0)},
				{R: 'b', Pos: position.New(0, 1)},
			},
		},
		"early break with a range": {
			input:  sourceFiveLines,
			ranges: []position.Range{position.NewRange(position.New(0, 0), position.New(2, 10))},
			stop:   ':',
			want: []runePosition{
				{R: 'a', Pos: position.New(0, 0)},
				{R: ':', Pos: position.New(0, 1)},
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString(tc.input)

			// A case without ranges reads every rune.
			seq := source.Lines().Runes()
			if tc.ranges != nil {
				seq = source.Lines().RunesIn(tc.ranges...)
			}

			var got []runePosition

			for pos, r := range seq {
				got = append(got, runePosition{R: r, Pos: pos})
				if r == tc.stop {
					break
				}
			}

			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("no range and a range past both ends return all runes", func(t *testing.T) {
		t.Parallel()

		source := niceyaml.NewSourceFromString(sourceFiveLines)
		require.Equal(t, 5, source.Lines().Len())

		all := runePositions(source.Lines().Runes())
		require.NotEmpty(t, all)
		assert.Equal(t, runePosition{R: 'a', Pos: position.New(0, 0)}, all[0])

		rng := position.NewRange(position.New(-5, 0), position.New(100, 100))
		assert.Equal(t, all, runePositions(source.Lines().RunesIn(rng)))
	})
}

func TestSource_Runes_DiffBuiltLines(t *testing.T) {
	t.Parallel()

	// When a diff builds Lines, Position.Line follows the visual line
	// index within Lines, not the source token position. Finder maps its
	// matches back onto those visual lines.
	before := niceyaml.NewSourceFromString("key: old\n", niceyaml.WithName("before"))
	after := niceyaml.NewSourceFromString("key: new\n", niceyaml.WithName("after"))

	// The diff holds the deleted line above the inserted one. Both come
	// from line 1 of their source, and each has a visual line of its own.
	lines := yamltest.DiffLines(t, before.Lines(), after.Lines()).Unified()
	require.Equal(t, 2, lines.Count())

	// The first character of each line.
	var got []position.Position

	for pos, r := range lines.Held().Runes() {
		if r == 'k' {
			got = append(got, pos)
		}
	}

	assert.Equal(t, []position.Position{position.New(0, 0), position.New(1, 0)}, got)
}

func TestSource_Lines_All(t *testing.T) {
	t.Parallel()

	source := niceyaml.NewSourceFromString(sourceFiveLines)

	require.Equal(t, 5, source.Lines().Len())

	tcs := map[string]struct {
		spans []position.Span
		// The number of lines the loop reads before it stops, or 0 to read
		// every line.
		limit int
		want  []int
	}{
		"no spans returns all lines": {
			want: []int{0, 1, 2, 3, 4},
		},
		"single span filters lines": {
			spans: []position.Span{position.NewSpan(1, 3)},
			want:  []int{1, 2},
		},
		"multiple spans iterate in order": {
			spans: []position.Span{position.NewSpan(0, 1), position.NewSpan(3, 5)},
			want:  []int{0, 3, 4},
		},
		"span clamped to bounds": {
			spans: []position.Span{position.NewSpan(-5, 100)},
			want:  []int{0, 1, 2, 3, 4},
		},
		"empty span yields nothing": {
			spans: []position.Span{position.NewSpan(2, 2)},
		},
		"span beyond length yields nothing": {
			spans: []position.Span{position.NewSpan(10, 20)},
		},
		"early break": {
			limit: 2,
			want:  []int{0, 1},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// A case without spans reads every line.
			seq := source.Lines().All()
			if tc.spans != nil {
				seq = source.Lines().Within(tc.spans...)
			}

			var got []int

			for idx := range seq {
				got = append(got, idx)
				if len(got) == tc.limit {
					break
				}
			}

			assert.Equal(t, tc.want, got)
		})
	}
}

func TestSource_Lines(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The content of each line.
		want []string
	}{
		"single line": {
			input: "key: value\n",
			want:  []string{"key: value"},
		},
		"no final line ending": {
			input: "key: value\nfoo: bar",
			want:  []string{"key: value", "foo: bar"},
		},
		"multiple lines": {
			input: stringtest.LinesLF("a: 1", "b: 2", "c: 3"),
			want:  []string{"a: 1", "b: 2", "c: 3"},
		},
		"empty": {input: ""},
		"nested yaml": {
			input: stringtest.LinesLF(
				"parent:",
				"  child: value",
			),
			want: []string{"parent:", "  child: value"},
		},
		"literal block": {
			input: stringtest.LinesLF(
				"key: |",
				"  line1",
				"  line2",
			),
			want: []string{"key: |", "  line1", "  line2"},
		},
		"blank line before an explicit key": {
			input: stringtest.LinesLF("tags: [a, b]", "", "? key", ": value"),
			want:  []string{"tags: [a, b]", "", "? key", ": value"},
		},
		"explicit key after a leading blank line": {
			input: stringtest.LinesLF("", "? key", ": value"),
			want:  []string{"", "? key", ": value"},
		},
		"text after a block scalar header at the end": {
			input: "key: |abc",
			want:  []string{"key: |abc"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			lines := niceyaml.NewSourceFromString(tc.input).Lines()

			require.Equal(t, len(tc.want), lines.Len())
			assert.Equal(t, len(tc.want) == 0, lines.IsEmpty())

			for i, want := range tc.want {
				assert.Equal(t, want, lines.Line(i).Content(), "line %d", i)
			}

			assert.Equal(t, stringtest.JoinLF(tc.want...), lines.Content())
			require.NoError(t, yamltest.ValidateLines(lines))

			// A Source built from the bytes of the input holds the same
			// lines.
			fromBytes := niceyaml.NewSourceFromBytes([]byte(tc.input)).Lines()
			assert.Equal(t, lines.Content(), fromBytes.Content())
		})
	}
}

func TestSource_Tokens(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
	}{
		"mapping": {input: stringtest.LinesLF("key: value", "foo: bar")},
		"block scalar": {
			input: stringtest.LinesLF(
				"key: |",
				"  one",
				"  two",
				"foo: bar",
			),
		},
		"documents": {input: stringtest.LinesLF("a: 1", "---", "b: 2")},
		"empty":     {input: ""},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			src := niceyaml.NewSourceFromString(tc.input)

			first := src.Tokens()
			second := src.Tokens()

			require.Len(t, second, len(first))

			for i := range first {
				assert.Same(t, first[i], second[i], "token %d", i)
			}

			if len(first) == 0 {
				return
			}

			first[0] = nil

			third := src.Tokens()
			require.Len(t, third, len(second))

			for i := range second {
				assert.Same(t, second[i], third[i], "token %d", i)
			}
		})
	}
}

func TestSource_Lines_Whitespace(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input   string
		numbers []int
		want    position.Span
	}{
		"line break":          {input: "\n", numbers: []int{1}, want: position.NewSpan(0, 1)},
		"two line breaks":     {input: "\n\n", numbers: []int{1, 2}, want: position.NewSpan(0, 2)},
		"spaces":              {input: "  ", numbers: []int{1}, want: position.NewSpan(0, 1)},
		"spaces then a break": {input: "   \n", numbers: []int{1}, want: position.NewSpan(0, 1)},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			src := niceyaml.NewSourceFromString(tc.input)

			assert.Equal(t, tc.numbers, yamltest.LineNumbers(src.Lines()))
			assert.Equal(t, tc.want, yamltest.Document(t, src).Span())
		})
	}
}

func TestSource_Lines_TokenLookup(t *testing.T) {
	t.Parallel()

	input := stringtest.Input(`
		key: |
		  line1
		  line2
	`)
	source := niceyaml.NewSourceFromString(input)
	require.Equal(t, 3, source.Lines().Len())

	// The view resolves a position inside the block to the lexer's token
	// and reports one range per line the token occupies.
	tk := source.Lines().TokenAt(position.New(1, 0))
	require.NotNil(t, tk)

	ranges := source.Lines().TokenRanges(tk)
	require.Len(t, ranges, 2)
	assert.Equal(t, 1, ranges[0].Start.Line)
	assert.Equal(t, 2, ranges[1].Start.Line)

	content := source.Lines().ContentRanges(tk)
	assert.Equal(t, position.Ranges{
		yamltest.LineRange(1, 2, 7),
		yamltest.LineRange(2, 2, 7),
	}, content)
}

func TestSource_Lines_DroppedText(t *testing.T) {
	t.Parallel()

	// The lexer drops trailing spaces, the whitespace of a blank line, the
	// space in front of a ":" after a quoted key, and the code of an
	// escape in a double-quoted scalar. The lines still hold the whole
	// source, and the position of each token leads back to it. A blank
	// line with a tab before the first key still parses. The key after an
	// escaped scalar keeps its own line, so the parser reads the mapping
	// the source holds.
	tcs := map[string]struct {
		input string
	}{
		"code of an escape in a double-quoted scalar": {input: `m: {a: "\u00e9", b: xx, c: yy}` + "\n"},
		"code of an escape after a tag":               {input: stringtest.LinesLF(`name: !!str "Caf\u00e9"`, "age: 3")},
		"blank line with a tab before the first key":  {input: stringtest.LinesLF(" \t", "a: 1")},
		"blank line of a tab before the first key":    {input: stringtest.LinesLF("\t", "a: 1")},
		"space before a colon after a quoted key":     {input: `{"a" : 1, "b" : "x"}` + "\n"},
		"trailing spaces":                             {input: stringtest.LinesLF("a: 1   ", "b: 2")},
		"blank line of spaces":                        {input: stringtest.LinesLF("a: 1", "   ", "b: 2")},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString(tc.input)

			assert.Equal(t, strings.TrimSuffix(tc.input, "\n"), source.Lines().Content())

			for _, tk := range source.Tokens() {
				assert.Same(t, tk, source.Lines().TokenAt(position.NewFromToken(tk)), "token %q", tk.Origin)
			}

			// The documents of the file parse.
			_, err := source.File()
			require.NoError(t, err)
		})
	}
}

func TestSource_File_BlankLineBeforeFirstKey(t *testing.T) {
	t.Parallel()

	// The parser reads the first key without the spaces and tabs of the
	// blank line above it. The tree still holds a copy of the Source's own
	// first token. So the key finds its lines, a scope keeps it, and a
	// decode error binds to it.
	tcs := map[string]struct {
		input string
	}{
		"blank line of spaces":  {input: stringtest.LinesLF("  ", "a: 1", "b: 2")},
		"blank line with a tab": {input: stringtest.LinesLF(" \t", "a: 1", "b: 2")},
		"blank line of a tab":   {input: stringtest.LinesLF("\t", "a: 1", "b: 2")},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString(tc.input)

			doc := yamltest.Document(t, source)

			keyTk, err := paths.NewResolver(doc.DocumentAST()).Token(paths.Doc().Child("a").Key())
			require.NoError(t, err)
			require.NotNil(t, keyTk)

			original := source.Lines().TokenAt(position.NewFromToken(keyTk))
			require.NotNil(t, original)
			assert.Equal(t, original.Origin, keyTk.Origin)
			assert.Equal(t, position.Ranges{
				yamltest.LineRange(1, 0, 1),
			}, source.Lines().ContentRanges(keyTk))

			assert.Equal(t,
				yamltest.DumpTokenOrigins(source.Tokens()),
				yamltest.DumpTokenOrigins(yamltest.At(t, doc, paths.Current()).Tokens()),
			)
			assert.Len(t, yamltest.At(t, doc, paths.Current().Child("a").Key()).Tokens(), 1)

			_, err = doc.Decode[struct{ B int }](t.Context(), niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject))
			require.ErrorIs(t, err, niceyaml.ErrDecode)
		})
	}
}

func TestSource_File_SecondSource(t *testing.T) {
	t.Parallel()

	// The File of a second Source of the same text parses as File does,
	// and no Node of the first Source shares it. The go-yaml parser
	// accepts each text from ForParser only when go-yaml accepts it.
	tcs := map[string]struct {
		input string
		// The error that the go-yaml parser reports for the stream that
		// ForParser returns, or empty when it parses.
		parserErr string
	}{
		"blank line of a tab": {
			input: stringtest.LinesLF("\t", "key: v"),
		},
		"comment below a flow collection": {
			input:     stringtest.LinesLF("[a, b]", "# trailing"),
			parserErr: "value is not allowed in this context",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString(tc.input)

			shared, err := source.File()
			require.NoError(t, err)

			own, err := source.WithText(source.Text()).File()
			require.NoError(t, err)

			assert.NotSame(t, shared, own)
			assert.Equal(t, shared.String(), own.String())

			_, err = parser.Parse(tokens.ForParser(source.Tokens()), parser.ParseComments)
			if tc.parserErr != "" {
				require.ErrorContains(t, err, tc.parserErr)

				return
			}

			require.NoError(t, err)
		})
	}
}

func TestSource_File_BlankBlockScalarContent(t *testing.T) {
	t.Parallel()

	// The parser reads the blank content of a block scalar on the line
	// after the header, so the parser gives a comment below the content to
	// the next key. The tree still holds each copy at the position of the
	// Source's own token, and the scalar's node holds its content.
	tcs := map[string]struct {
		input       string
		wantComment string
	}{
		"comment below the content": {
			input:       stringtest.LinesLF("a: |+", "  ", "# c", "b: 1"),
			wantComment: "# c",
		},
		"key below the content": {
			input: stringtest.LinesLF("a: |+", "  ", "b: 1"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString(tc.input)

			file, err := source.File()
			require.NoError(t, err)

			var copies token.Tokens

			for _, doc := range file.Docs {
				ast.Walk(tokenCollector(func(tk *token.Token) { copies = append(copies, tk) }), doc)
			}

			require.NotEmpty(t, copies)

			for _, tk := range copies {
				matches := slices.ContainsFunc(source.Tokens(), func(original *token.Token) bool {
					return len(yamltest.DiffTokenFields(original, tk)) == 0
				})
				assert.True(t, matches, "copy %s matches no token of the Source", yamltest.FormatToken(tk))
			}

			doc := yamltest.Document(t, source)

			yamltest.RequireTokensEqual(t,
				source.Tokens()[2:4],
				yamltest.At(t, doc, paths.Current().Child("a")).Tokens(),
			)

			mapping, ok := file.Docs[0].Body.(*ast.MappingNode)
			require.True(t, ok)
			require.Len(t, mapping.Values, 2)

			var comment string

			if group := mapping.Values[1].GetComment(); group != nil {
				comment = group.String()
			}

			assert.Equal(t, tc.wantComment, comment)
		})
	}
}

func TestSource_File_BlockScalarHeaderComment(t *testing.T) {
	t.Parallel()

	// A comment after a block scalar header keeps its last rune, also when
	// it ends the text.
	tcs := map[string]struct {
		input string
		want  string
	}{
		"comment after a space at the end": {
			input: "a: | #c",
			want:  "a: | #c\n\n",
		},
		"comment after a tab at the end": {
			input: "a: |-\t#c",
			want:  "a: |- #c\n\n",
		},
		"comment before a line break": {
			input: "a: | #c\n",
			want:  "a: | #c\n\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			file, err := niceyaml.NewSourceFromString(tc.input).File()
			require.NoError(t, err)
			assert.Equal(t, tc.want, file.String())
		})
	}
}

func TestSource_File_LineCommentOfTagWithoutContent(t *testing.T) {
	t.Parallel()

	// The line comment after a tag without content prints after the tag,
	// outside a flow collection.
	tcs := map[string]struct {
		input string
		want  string
	}{
		"tag of a value": {
			input: "a: !t # l\n",
			want:  "a: !t # l\n",
		},
		"secondary tag of a value": {
			input: "a: !!str # l\n",
			want:  "a: !!str # l\n",
		},
		"tag of an item": {
			input: "- !t # l\n",
			want:  "- !t # l\n",
		},
		"tag of the root": {
			input: "!t # l\n",
			want:  "!t # l\n",
		},
		"tag of a value above a comment line": {
			input: "a: !t # l\n# c\n",
			want:  "a: !t # l\n# c\n",
		},
		"tag in a flow sequence": {
			input: "a: [!t # l\n  ]\n",
			want:  "a: [!t ]\n",
		},
		"tag of a mapping above the colon of its empty key": {
			input: "!t # l\n: v\n",
			want:  "!t\n: v\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			file, err := niceyaml.NewSourceFromString(tc.input).File()
			require.NoError(t, err)
			assert.Equal(t, tc.want, file.String())

			_, err = niceyaml.NewSourceFromString(file.String()).File()
			require.NoError(t, err, "printed text reads back")
		})
	}
}

func TestSource_File_LineCommentOfAnchorAboveNode(t *testing.T) {
	t.Parallel()

	// The printed tree leaves out the comment after an anchor whose node
	// starts on a later line when the node prints on the line of the
	// anchor. Go-yaml's printer writes a comment that the name of the
	// anchor holds in front of the node, and there the comment takes in
	// the node.
	tcs := map[string]struct {
		input string
		want  string
		value any
	}{
		"scalar value": {
			input: "a: &x # l\n  1\n",
			want:  "a: &x 1\n",
			value: map[string]any{"a": uint64(1)},
		},
		"literal scalar": {
			input: "a: &x # l\n  |\n  x\n",
			want:  "a: &x |\n  x\n",
			value: map[string]any{"a": "x\n"},
		},
		"folded scalar": {
			input: "a: &x # l\n  >\n  x\n  y\n",
			want:  "a: &x >\n  x\n  y\n",
			value: map[string]any{"a": "x y\n"},
		},
		"quoted scalar": {
			input: "a: &x # l\n  \"q\"\n",
			want:  "a: &x \"q\"\n",
			value: map[string]any{"a": "q"},
		},
		"flow mapping": {
			input: "a: &x # l\n  {b: 1}\n",
			want:  "a: &x {b: 1}\n",
			value: map[string]any{"a": map[string]any{"b": uint64(1)}},
		},
		"anchor after a core tag": {
			input: "a: !!str &x # l\n  1\n",
			want:  "a: !!str &x 1\n",
			value: map[string]any{"a": "1"},
		},
		"anchor after a collection tag": {
			input: "a: !!map &x # l\n  {b: 1}\n",
			want:  "a: !!map &x {b: 1}\n",
			value: map[string]any{"a": map[string]any{"b": uint64(1)}},
		},
		"tag above a block mapping": {
			input: "a: &x # l\n  !t\n  b: 1\n",
			want:  "a: &x !t\n  b: 1\n",
			value: map[string]any{"a": map[string]any{"b": uint64(1)}},
		},
		"block mapping": {
			input: "a: &x # l\n  b: 1\n",
			want:  "a: &x # l\n  b: 1\n",
			value: map[string]any{"a": map[string]any{"b": uint64(1)}},
		},
		"anchor without a node": {
			input: "a: &x # l\nb: 1\n",
			want:  "a: &x # l\nb: 1\n",
			value: map[string]any{"a": nil, "b": uint64(1)},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			file, err := niceyaml.NewSourceFromString(tc.input).File()
			require.NoError(t, err)
			assert.Equal(t, tc.want, file.String())

			got, err := niceyaml.NewSourceFromString(tc.input).Decode[any](t.Context())
			require.NoError(t, err)
			assert.Equal(t, tc.value, got)

			reread, err := niceyaml.NewSourceFromString(file.String()).Decode[any](t.Context())
			require.NoError(t, err, "printed text reads back")
			assert.Equal(t, tc.value, reread)
		})
	}
}

func TestSource_File_CommentLinesBelowTagWithoutContent(t *testing.T) {
	t.Parallel()

	// The comment lines below a tag without content, at the end of the
	// document, print on their own lines, as they do below a scalar. The
	// tag prints with a space after it, for its empty null. In a flow
	// collection that never closes, File refuses the text as it refuses it
	// without the comment lines.
	tcs := map[string]struct {
		input string
		want  string
		err   string
	}{
		"secondary tag of a value": {
			input: "a: !!str\n# c\n",
			want:  "a: !!str \n# c\n",
		},
		"tag of an item": {
			input: "- !t\n# c\n",
			want:  "- !t \n# c\n",
		},
		"tag of a nested value": {
			input: "a:\n  b: !t\n# c\n",
			want:  "a:\n  b: !t \n# c\n",
		},
		"tag after an anchor": {
			input: "a: &x !t\n# c\n",
			want:  "a: &x !t \n# c\n",
		},
		"tag in an unclosed flow sequence": {
			input: "a: [!t\n# c\n",
			err:   "1:4: sequence end token ']' not found",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			file, err := niceyaml.NewSourceFromString(tc.input).File()
			if tc.err != "" {
				require.EqualError(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, file.String())

			_, err = niceyaml.NewSourceFromString(file.String()).File()
			require.NoError(t, err, "printed text reads back")
		})
	}
}

func TestSource_File_ColonCommentAboveValue(t *testing.T) {
	t.Parallel()

	// Take the line comment after the ":" of an implicit block key whose
	// value starts on a later line. The comment prints after the value
	// when the printer writes the value on the line of the key. The
	// printed text reads back as the input reads, except for an explicit
	// key. The key of an explicit key keeps the comment, which the printer
	// leaves out.
	tcs := map[string]struct {
		input string
		// The value that the printed text reads as, when it differs from
		// the value of the input. YAML reads "? K: V" as a key that holds
		// the mapping {K: V}.
		read any
		want string
	}{
		"scalar": {
			input: "a: # d\n  b\n",
			want:  "a: b # d\n",
		},
		"scalar above another key": {
			input: "a: # d\n  b\nc: e\n",
			want:  "a: b # d\nc: e\n",
		},
		"alias": {
			input: "x: &y 1\na: # d\n  *y\n",
			want:  "x: &y 1\na: *y # d\n",
		},
		"block scalar": {
			input: "a: # d\n  |\n    b\n",
			want:  "a: | # d\n    b\n",
		},
		"scalar below a comment line": {
			input: "a: # d\n  # d2\n  b\n",
			want:  "a: b # d\n# d2\n",
		},
		"anchor of a scalar": {
			input: "a: # d\n  &x b\n",
			want:  "a: &x b # d\n",
		},
		"anchor of a scalar below a comment line": {
			input: "a: # d\n  # d2\n  &x b\n",
			want:  "a: &x b # d\n",
		},
		"tag of a scalar below a comment line": {
			input: "a: # d\n  # d2\n  !t b\n",
			want:  "a: !t b # d\n",
		},
		"alias below a comment line": {
			input: "x: &y 1\na: # d\n  # d2\n  *y\n",
			want:  "x: &y 1\na: *y # d\n",
		},
		"tag of a flow sequence below a comment line": {
			input: "a: # d\n  # d2\n  !t [b]\n",
			want:  "a: !t [b] # d\n",
		},
		"anchor of a block mapping below a comment line": {
			input: "a: # d\n  # d2\n  &x\n  b: c\n",
			want:  "a: &x # d\n  b: c\n",
		},
		"tag of a scalar": {
			input: "a: # d\n  !t b\n",
			want:  "a: !t b # d\n",
		},
		"anchor of a block mapping": {
			input: "a: # d\n  &x\n  b: c\n",
			want:  "a: &x # d\n  b: c\n",
		},
		"tag of a block mapping": {
			input: "a: # d\n  !t\n  b: c\n",
			want:  "a: !t\n  b: c\n",
		},
		"tag of a flow sequence": {
			input: "a: # d\n  !t [b]\n",
			want:  "a: !t [b] # d\n",
		},
		"anchor of a flow sequence": {
			input: "a: # d\n  &x [b]\n",
			want:  "a: &x [b] # d\n",
		},
		"scalar with a line comment": {
			input: "a: # d\n  b # e\n",
			want:  "a: b # d\n# e\n",
		},
		"literal scalar with a line comment": {
			input: "a: # d\n  | # e\n    b\n",
			want:  "a: | # d\n    b\n",
		},
		"folded scalar with a line comment": {
			input: "a: # d\n  > # e\n    b\n",
			want:  "a: > # d\n    b\n",
		},
		"folded scalar below a comment line": {
			input: "a: # d\n  # d2\n  >\n    b\n",
			want:  "a: > # d\n    b\n",
		},
		"literal scalar below a comment line in a nested mapping": {
			input: "p:\n  a: # d\n    # d2\n    |\n      b\n",
			want:  "p:\n  a: | # d\n      b\n",
		},
		"anchor of a literal scalar with a line comment": {
			input: "a: # d\n  &x | # e\n    b\n",
			want:  "a: &x | # d\n    b\n",
		},
		"scalar in a nested mapping": {
			input: "p:\n  a: # d\n    b\n",
			want:  "p:\n  a: b # d\n",
		},
		"scalar in a sequence item": {
			input: "- a: # d\n    b\n",
			want:  "- a: b # d\n",
		},
		"scalar with a line comment in a sequence item": {
			input: "- a: # d\n    b # e\n",
			want:  "- a: b # d\n  # e\n",
		},
		"scalar below a comment line in a sequence item": {
			input: "- a: # d\n    # d2\n    b\n",
			want:  "- a: b # d\n  # d2\n",
		},
		"anchor of a scalar with a line comment in a sequence item": {
			input: "- a: # d\n    &x b # e\n",
			want:  "- a: &x b # d\n  # e\n",
		},
		"tag of a scalar with a line comment in a sequence item": {
			input: "- a: # d\n    !!str b # e\n",
			want:  "- a: !!str b # d\n  # e\n",
		},
		"alias with a line comment in a sequence item": {
			input: "x: &x 1\ny:\n  - a: # d\n      *x # e\n",
			want:  "x: &x 1\ny:\n  - a: *x # d\n    # e\n",
		},
		"alias of a merge key": {
			input: "x: &x {k: 1}\n<<: # d\n  *x\n",
			want:  "x: &x {k: 1}\n<<: *x # d\n",
		},
		"deeper block sequence": {
			input: "a: # d\n  - b\n",
			want:  "a: # d\n  - b\n",
		},
		"block sequence at the column of the key": {
			input: "a: # d\n- b\n",
			want:  "a: # d\n- b\n",
		},
		"deeper flow sequence": {
			input: "a: # d\n  [b]\n",
			want:  "a: # d\n  [b]\n",
		},
		"block mapping": {
			input: "a: # d\n  b: c\n",
			want:  "a: # d\n  b: c\n",
		},
		"explicit key": {
			input: "? a\n: # d\n  1\n",
			want:  "? a: 1\n",
			read:  map[string]any{"map[a:1]": nil},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			file, err := niceyaml.NewSourceFromString(tc.input).File()
			require.NoError(t, err)
			assert.Equal(t, tc.want, file.String())

			want, err := niceyaml.NewSourceFromString(tc.input).Decode[any](t.Context())
			require.NoError(t, err)

			if tc.read != nil {
				want = tc.read
			}

			got, err := niceyaml.NewSourceFromString(file.String()).Decode[any](t.Context())
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}
}

func TestSource_File_CommentLinesAboveValue(t *testing.T) {
	t.Parallel()

	// The printer writes a scalar, a flow collection, a block scalar, or
	// an alias value of a block key after the ":", with its first comment.
	// The other comments of the value print below it at the column of the
	// key, so the printed text reads back as the input reads.
	tcs := map[string]struct {
		// The value that the printed text reads as, when it differs from
		// the value of the input. YAML reads "? K: V" as a key that holds
		// the mapping {K: V}.
		read  any
		input string
		want  string
		// The error of reading the printed text, or empty when it reads
		// back as the input reads.
		readErr string
	}{
		"sequence item": {
			input: "- b:\n    # t\n    # u\n    1\n",
			want:  "- b: 1 # t\n  # u\n",
		},
		"root mapping": {
			input: "b:\n  # t\n  # u\n  1\n",
			want:  "b: 1 # t\n# u\n",
		},
		"nested mapping": {
			input: "a:\n  b:\n    # t\n    # u\n    1\n",
			want:  "a:\n  b: 1 # t\n  # u\n",
		},
		"nested sequence item": {
			input: "- - b:\n      # t\n      # u\n      1\n",
			want:  "- - b: 1 # t\n    # u\n",
		},
		"sequence item with another key": {
			input: "- b:\n    # t\n    # u\n    1\n  c: 2\n",
			want:  "- b: 1 # t\n  # u\n  c: 2\n",
		},
		"sequence item with a foot comment": {
			input: "- b:\n    # t\n    # u\n    1\n  # f\n",
			want:  "- b: 1 # t\n  # u\n  # f\n",
		},
		"empty line between the comment lines": {
			input: "- b:\n    # t\n\n    # u\n    1\n",
			want:  "- b: 1 # t\n\n  # u\n",
		},
		"quoted scalar": {
			input: "- b:\n    # t\n    # u\n    \"s\"\n",
			want:  "- b: \"s\" # t\n  # u\n",
		},
		"null": {
			input: "- b:\n    # t\n    # u\n    null\n",
			want:  "- b: null # t\n  # u\n",
		},
		"commented colon": {
			input: "- b: # k\n    # t\n    # u\n    1\n",
			want:  "- b: 1 # k\n  # t\n  # u\n",
		},
		"anchor": {
			input: "- b: &x\n    # t\n    # k: v\n    1\n",
			want:  "- b: &x 1 # t\n  # k: v\n",
		},
		"anchor with another key": {
			input: "- b: &x\n    # t\n    # u\n    1\n  c: *x\n",
			want:  "- b: &x 1 # t\n  # u\n  c: *x\n",
		},
		"tag": {
			input: "- b: !!str\n    # t\n    # k: v\n    1\n",
			want:  "- b: !!str 1 # t\n  # k: v\n",
		},
		"anchor and tag": {
			input: "- b: &x !!str\n    # t\n    # u\n    v\n",
			want:  "- b: &x !!str v # t\n  # u\n",
		},
		"anchor below a commented colon": {
			input: "- b: # k\n    &x\n    # t\n    # u\n    1\n",
			want:  "- b: &x 1 # k\n  # t\n  # u\n",
		},
		// The printer drops the comment line above the anchor.
		"comment lines above and below an anchor": {
			input: "- b:\n    # t\n    &x\n    # u\n    # w\n    1\n",
			want:  "- b: &x 1 # u\n  # w\n",
		},
		// The comments that follow the header of a block scalar print
		// below its content.
		"literal scalar": {
			input: "- b:\n    # t\n    # k: v\n    |\n      lit\n",
			want:  "- b: | # t\n      lit\n  # k: v\n",
		},
		"literal scalar in the root mapping": {
			input: "b:\n  # t\n  # u\n  |\n    lit\n",
			want:  "b: | # t\n    lit\n# u\n",
		},
		"folded scalar with another key": {
			input: "- b:\n    # t\n    # k: v\n    >\n      lit\n  c: 2\n",
			want:  "- b: > # t\n      lit\n  # k: v\n  c: 2\n",
		},
		"literal scalar with a foot comment": {
			input: "- b:\n    # t\n    # u\n    |-\n      l1\n      l2\n    # f\n  c: 2\n",
			want:  "- b: |- # t\n      l1\n      l2\n  # u\n  # f\n  c: 2\n",
		},
		"anchor of a literal scalar": {
			input: "- b: &x\n    # t\n    # u\n    |\n      lit\n  c: *x\n",
			want:  "- b: &x | # t\n      lit\n  # u\n  c: *x\n",
		},
		"flow sequence": {
			input: "- b:\n    # t\n    # u\n    [1]\n",
			want:  "- b:\n    [1] # t\n  # u\n",
		},
		// The comment after the closing bracket follows the comment after
		// the opening bracket.
		"comments after the brackets of a flow sequence": {
			input: "- b: [ # t\n    1] # u\n",
			want:  "- b: [1] # t\n  # u\n",
		},
		"comments after the brackets of a flow mapping": {
			input: "- b: { # t\n    k: 1} # u\n  c: 2\n",
			want:  "- b: {k: 1} # t\n  # u\n  c: 2\n",
		},
		"comment lines above the colon of an explicit key": {
			input: "- ? b\n  # t\n  # u\n  : 1\n",
			want:  "- ? b: 1 # t\n  # u\n",
			read:  []any{map[string]any{"map[b:1]": nil}},
		},
		"comment lines below the colon of an explicit key": {
			input: "- ? b\n  :\n    # t\n    # u\n    1\n",
			want:  "- ? b: 1 # t\n  # u\n",
			read:  []any{map[string]any{"map[b:1]": nil}},
		},
		// The printed tree drops the comment lines above the ":" of an
		// explicit key when the value is an alias or has an anchor or a
		// tag.
		"comment lines above the colon of an explicit key with an anchored value": {
			input: "- ? b\n  # t\n  # u\n  : &x 1\n",
			want:  "- ? b: &x 1\n",
			read:  []any{map[string]any{"map[b:1]": nil}},
		},
		"comment lines above the colon of an explicit key with a tagged value": {
			input: "- ? b\n  # t\n  # u\n  : !!str 1\n",
			want:  "- ? b: !!str 1\n",
			read:  []any{map[string]any{"map[b:1]": nil}},
		},
		"comment line above the colon of an explicit key with an alias value": {
			input: "x: &y 1\n? b\n# t\n: *y\n",
			want:  "x: &y 1\n? b: *y\n",
			read:  map[string]any{"x": uint64(1), "map[b:1]": nil},
		},
		// The line comment of the value follows the comment lines above
		// the ":" of an explicit key.
		"comment lines above the colon of an explicit key and a line comment": {
			input: "- ? b\n  # t\n  # u\n  : 1 # e\n",
			want:  "- ? b: 1 # t\n  # u\n  # e\n",
			read:  []any{map[string]any{"map[b:1]": nil}},
		},
		"comment lines above the colon of an explicit key and a quoted scalar with a line comment": {
			input: "- ? b\n  # t\n  # u\n  : '1' # e\n",
			want:  "- ? b: '1' # t\n  # u\n  # e\n",
			read:  []any{map[string]any{"map[b:1]": nil}},
		},
		"blank line between the comment lines above the colon of an explicit key": {
			input: "- ? b\n  # t\n\n  # u\n  : 1 # e\n",
			want:  "- ? b: 1 # t\n\n  # u\n  # e\n",
			read:  []any{map[string]any{"map[b:1]": nil}},
		},
		"comment lines above the colon of an explicit key in a nested sequence": {
			input: "k:\n- ? b\n  # t\n  # u\n  : 1 # e\n",
			want:  "k:\n- ? b: 1 # t\n  # u\n  # e\n",
			read:  map[string]any{"k": []any{map[string]any{"map[b:1]": nil}}},
		},
		"line comment below a comment line": {
			input: "- b:\n    # t\n    1 # e\n",
			want:  "- b: 1 # t\n  # e\n",
		},
		"flow sequence with a line comment below a comment line": {
			input: "- b:\n    # t\n    [1] # e\n",
			want:  "- b:\n    [1] # t\n  # e\n",
		},
		// Below the content of a block scalar with "+", a comment line
		// ends the blank lines that the scalar keeps. So the printer
		// writes its later comments above its content, which does not read
		// back.
		"literal scalar with the keep indicator": {
			input:   "b:\n  # t\n  # u\n  |+\n    lit\n\nc: 2\n",
			want:    "b: |+ # t\n# u\n    lit\n\nc: 2\n",
			readErr: "value is not allowed in this context",
		},
		"folded scalar with the keep indicator in a sequence item": {
			input:   "- b:\n    # t\n    # u\n    >+\n      lit\n\n\n  c: 2\n",
			want:    "- b: >+ # t\n  u\n      lit\n      \n\n  c: 2\n",
			readErr: "non-map value is specified",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			file, err := niceyaml.NewSourceFromString(tc.input).File()
			require.NoError(t, err)
			assert.Equal(t, tc.want, file.String())

			want, err := niceyaml.NewSourceFromString(tc.input).Decode[any](t.Context())
			require.NoError(t, err)

			if tc.read != nil {
				want = tc.read
			}

			got, err := niceyaml.NewSourceFromString(file.String()).Decode[any](t.Context())
			if tc.readErr != "" {
				require.ErrorContains(t, err, tc.readErr)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}
}

func TestSource_File_String(t *testing.T) {
	t.Parallel()

	// The String of a tree prints it with go-yaml's printer, which moves
	// or drops some comments and some ":" indicators. Read holds the value
	// that the printed text reads as.
	tcs := map[string]struct {
		read  any
		input string
		want  string
		// The message of the refusal, when the printed text does not read
		// back.
		readErr string
	}{
		"comment after a scalar in a flow sequence": {
			// The comment turns the "]" into comment text.
			input:   "a: [1 # c\n  ]\n",
			want:    "a: [1 # c]\n",
			readErr: "sequence end token ']' not found",
		},
		"comment above the first pair of a flow sequence": {
			input:   "[\n# c\na: 1]\n",
			want:    "[# c\na: 1]\n",
			readErr: "a comment must follow white space",
		},
		"comment above a later pair of a flow sequence": {
			input: "[x,\n# c\nb: 1]\n",
			want:  "[x, # c\nb: 1]\n",
			read:  []any{"x", map[string]any{"b": uint64(1)}},
		},
		"comment after a tag in a flow sequence": {
			// The printer does not write the comment of a tag.
			input: "[!t # c\n x]\n",
			want:  "[!t x]\n",
			read:  []any{"x"},
		},
		"comment line below an anchor without a value in a flow sequence": {
			input:   "[&x\n# c\n]\n",
			want:    "[&x # c]\n",
			readErr: "sequence end token ']' not found",
		},
		"comment after the closing bracket of a flow sequence": {
			input: "a: [1] # c\n",
			want:  "a: [1] # c\n",
			read:  map[string]any{"a": []any{uint64(1)}},
		},
		"comment after the tag of a block explicit key": {
			// The tag keeps the comment, and the printer writes the ":" right after the tag.
			input: "? !t # c\n: v\n",
			want:  "? !t : v\n",
			read:  map[string]any{"map[null:v]": nil},
		},
		"comment after a tag with content below": {
			input: "a: !t # c\n  b: 1\n",
			want:  "a: !t\n  b: 1\n",
			read:  map[string]any{"a": map[string]any{"b": uint64(1)}},
		},
		"comment after a block explicit key": {
			// The comment turns the ":" and the value into comment text.
			input: "? A # c\n: v\n",
			want:  "? A # c: v\n",
			read:  map[string]any{"A": nil},
		},
		"flow sequence as a block explicit key": {
			// YAML reads "? K: V" as a key that holds the mapping {K: V}.
			input: "? [1]\n: v\n",
			want:  "? [1]: v\n",
			read:  map[string]any{"map[[1]:v]": nil},
		},
		"literal block scalar as a block explicit key": {
			// The ":" and the value print as a line of the block.
			input: "? |\n  a\n: v\n",
			want:  "? |\n  a: v\n",
			read:  map[string]any{"a: v\n": nil},
		},
		"compact mapping with a scalar value as a block explicit key": {
			input:   "? A: 1\n: v\n",
			want:    "?   A: 1: v\n",
			readErr: "mapping value is not allowed in this context",
		},
		"comment after a colon above a scalar": {
			input: "a: # c\n  b\n",
			want:  "a: b # c\n",
			read:  map[string]any{"a": "b"},
		},
		"comment after a colon above an anchored mapping": {
			input: "a: # c\n  &x\n  b: 1\n",
			want:  "a: &x # c\n  b: 1\n",
			read:  map[string]any{"a": map[string]any{"b": uint64(1)}},
		},
		"comment after a colon above a tagged mapping": {
			input: "a: # c\n  !t\n  b: 1\n",
			want:  "a: !t\n  b: 1\n",
			read:  map[string]any{"a": map[string]any{"b": uint64(1)}},
		},
		"comment after a colon above an anchored scalar with a line comment": {
			input: "- a: # c\n    &x b # d\n",
			want:  "- a: &x b # c\n  # d\n",
			read:  []any{map[string]any{"a": "b"}},
		},
		"comment lines above a block scalar value": {
			input: "- a:\n    # t\n    # u\n    |\n      l\n",
			want:  "- a: | # t\n      l\n  # u\n",
			read:  []any{map[string]any{"a": "l\n"}},
		},
		"comment lines between an explicit key and its colon": {
			input: "- ? A\n  # d\n  # d2\n  : b\n",
			want:  "- ? A: b # d\n  # d2\n",
			read:  []any{map[string]any{"map[A:b]": nil}},
		},
		"comments after both brackets of a flow sequence": {
			input: "- a: [ # c\n    b] # e\n",
			want:  "- a: [b] # c\n  # e\n",
			read:  []any{map[string]any{"a": []any{"b"}}},
		},
		"comment line between an explicit key and an anchored value": {
			// The printed tree drops the comment line.
			input: "? A\n# d\n: &x b\n",
			want:  "? A: &x b\n",
			read:  map[string]any{"map[A:b]": nil},
		},
		"comment lines above an anchored scalar after a colon comment": {
			input: "a: # c\n  # d\n  &x b\n",
			want:  "a: &x b # c\n",
			read:  map[string]any{"a": "b"},
		},
		"comment after the colon of an explicit key above a flow sequence": {
			// The printed tree drops the comment.
			input: "? B\n: # c\n  [1]\n",
			want:  "? B: [1]\n",
			read:  map[string]any{"map[B:[1]]": nil},
		},
		"comment after the colon of an explicit key above a scalar": {
			input: "? B\n: # c\n  1\n",
			want:  "? B: 1\n",
			read:  map[string]any{"map[B:1]": nil},
		},
		"comment after the colon of an explicit key above an indented flow sequence": {
			// The value starts right of the key, so it prints on a line of its own.
			input: "? B\n: # c\n    [1]\n",
			want:  "? B: # c\n    [1]\n",
			read:  map[string]any{"map[B:[1]]": nil},
		},
		"comment after the colon of a block sequence key above a flow sequence": {
			input: "? - A\n: # c\n      [1]\n",
			want:  "?   - A: [1]\n",
			read:  map[string]any{"[map[A:[1]]]": nil},
		},
		"comment lines above a kept block scalar": {
			input:   "b:\n  # t\n  # u\n  |+\n    l\n\nc: 2\n",
			want:    "b: |+ # t\n# u\n    l\n\nc: 2\n",
			readErr: "value is not allowed in this context",
		},
		"kept block scalar with two empty lines before a key": {
			input: "b: |+\n  lit\n\n\nc: 2\n",
			want:  "b: |+\n  lit\n  \n\nc: 2\n",
			read:  map[string]any{"b": "lit\n\n\n", "c": uint64(2)},
		},
		"kept block scalar at column 1": {
			// The scalar does not have an indent, so the printed tree loses its empty lines.
			input: "|+\nlit\n\n",
			want:  "|+\nlit\n",
			read:  "lit\n",
		},
		"comment lines above a block scalar item": {
			// The second comment line prints between the header and the content.
			input: "-\n  # c\n  # d\n  |\n    b\n",
			want:  "- | # c\n  # d\n    b\n",
			read:  []any{"# d\n  b\n"},
		},
		"comment lines above a root block scalar": {
			input: "# c\n# d\n|\n  b\n",
			want:  "| # c\n# d\n  b\n",
			read:  "# d\n  b\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			file, err := niceyaml.NewSourceFromString(tc.input).File()
			require.NoError(t, err)
			assert.Equal(t, tc.want, file.String())

			got, err := niceyaml.NewSourceFromString(file.String()).Decode[any](t.Context())
			if tc.readErr != "" {
				require.ErrorIs(t, err, niceyaml.ErrSyntax)
				require.ErrorContains(t, err, tc.readErr)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.read, got)
		})
	}
}

func TestSource_File_FlowValueOfExplicitKey(t *testing.T) {
	t.Parallel()

	// The printer writes a flow collection value of a block explicit key
	// after the ":", as it writes a scalar. YAML reads "? K: V" as a key
	// that holds the mapping {K: V}, so read holds the value that the
	// printed text reads as.
	tcs := map[string]struct {
		read  any
		input string
		want  string
		// The message of the refusal, when the printed text does not read
		// back.
		readErr string
	}{
		"flow sequence on the line of the colon in a sequence item": {
			input: "- ? b\n  : [1]\n",
			want:  "- ? b: [1]\n",
			read:  []any{map[string]any{"map[b:[1]]": nil}},
		},
		"flow mapping on the line of the colon in a sequence item": {
			input: "- ? b\n  : {a: 1}\n",
			want:  "- ? b: {a: 1}\n",
			read:  []any{map[string]any{"map[b:map[a:1]]": nil}},
		},
		"flow sequence below the colon in a sequence item": {
			input: "- ? b\n  :\n    [1]\n",
			want:  "- ? b: [1]\n",
			read:  []any{map[string]any{"map[b:[1]]": nil}},
		},
		"flow sequence below the colon in the root mapping": {
			input: "? b\n:\n  [1]\n",
			want:  "? b: [1]\n",
			read:  map[string]any{"map[b:[1]]": nil},
		},
		"flow sequence on several lines": {
			input: "- ? b\n  : [1,\n    2]\n",
			want:  "- ? b: [1, 2]\n",
			read:  []any{map[string]any{"map[b:[1 2]]": nil}},
		},
		"empty flow sequence": {
			input: "- ? b\n  : []\n",
			want:  "- ? b: []\n",
			read:  []any{map[string]any{"map[b:[]]": nil}},
		},
		// The parse gives a flow collection key the "?" of an explicit
		// key.
		"flow sequence below the colon of a flow sequence key": {
			input: "- [a]:\n    [1]\n",
			want:  "- ? [a]: [1]\n",
			read:  []any{map[string]any{"map[[a]:[1]]": nil}},
		},
		"comment lines above the colon": {
			input: "- ? b\n  # t\n  # u\n  : [1] # e\n",
			want:  "- ? b: [1] # t\n  # u\n  # e\n",
			read:  []any{map[string]any{"map[b:[1]]": nil}},
		},
		"comment lines below the colon": {
			input: "- ? b\n  :\n    # t\n    # u\n    [1] # e\n",
			want:  "- ? b: [1] # t\n  # u\n  # e\n",
			read:  []any{map[string]any{"map[b:[1]]": nil}},
		},
		// On the line of the ":", the comment of the key turns the value
		// into comment text, so the printer keeps the value on a line of
		// its own. The comment ends the key, and the line below does not
		// hold a ":", so the printed text does not read back.
		"line comment of the key": {
			input:   "- ? A # c\n  : [1]\n",
			want:    "- ? A # c:\n    [1]\n",
			readErr: "value is not allowed in this context",
		},
		"line comment of the key with the value below the colon": {
			input:   "- ? b # k\n  :\n    [1]\n",
			want:    "- ? b # k:\n    [1]\n",
			readErr: "value is not allowed in this context",
		},
		"line comment of the key in the root mapping": {
			input:   "? b # k\n:\n  {a: 1}\n",
			want:    "? b # k:\n  {a: 1}\n",
			readErr: "value is not allowed in this context",
		},
		"quoted key that holds a hash": {
			input: "- ? \"A # c\"\n  : [1]\n",
			want:  "- ? \"A # c\": [1]\n",
			read:  []any{map[string]any{"map[A # c:[1]]": nil}},
		},
		// The printer drops the comment after the ":" when it writes the
		// value on the line of the ":".
		"line comment after the colon": {
			input: "? b\n: # c\n  [1]\n",
			want:  "? b: [1]\n",
			read:  map[string]any{"map[b:[1]]": nil},
		},
		// Right of the printed node of the key, the value reads back on a
		// line of its own, where the printer keeps the comment after the
		// ":".
		"line comment after the colon with the value right of the key": {
			input: "? b\n: # c\n    [1]\n",
			want:  "? b: # c\n    [1]\n",
			read:  map[string]any{"map[b:[1]]": nil},
		},
		"line comment after the colon in a sequence item with the value right of the key": {
			input: "- ? b\n  : # c\n      [1]\n",
			want:  "- ? b: # c\n      [1]\n",
			read:  []any{map[string]any{"map[b:[1]]": nil}},
		},
		// The printer moves a block sequence key right. A value right of
		// the key node in the input can then stand at the printed node of
		// the key. On a line of its own, that value does not read back. So
		// the printer writes it on the line of the ":" and drops the
		// comment.
		"line comment after the colon with the value at the printed node of a block sequence key": {
			input: "? - a\n: # c\n      [1]\n",
			want:  "?   - a: [1]\n",
			read:  map[string]any{"[map[a:[1]]]": nil},
		},
		"line comment after the colon with the value at the printed node of a nested block sequence key": {
			input: "? - - a\n: # c\n        [1]\n",
			want:  "?   - - a: [1]\n",
			read:  map[string]any{"[[map[a:[1]]]]": nil},
		},
		// The printer writes the ":" of the outer key after the value of
		// the inner key, so it keeps the inner value on a line of its own.
		"explicit key inside the node of an explicit key": {
			input: "? ? b\n  : [1]\n: [2]\n",
			want:  "?   ? b:\n    [1]: [2]\n",
			read: map[string]any{
				"map[[1]:[2] map[b:<nil>]:<nil>]": nil,
			},
		},
		// The printer writes the ":" of a key that holds a block mapping
		// after the last node of that mapping, on the same line. A Source
		// refuses such text.
		"flow sequence of a pair in a block sequence key": {
			input:   "? - a: [1]\n",
			want:    "?   - a: [1]:\n",
			readErr: "found an invalid key for this map",
		},
		"flow sequence below the colon of a pair in a block sequence key": {
			input:   "? - a:\n     [1]\n",
			want:    "?   - a:\n     [1]:\n",
			readErr: "value is not allowed in this context",
		},
		// The plain key of a pair with an empty null value takes the ":"
		// of the outer key. The printed text then reads as a different
		// key.
		"empty null value of a pair in a block mapping key": {
			input: "? A:\n: v\n",
			want:  "?   A:: v\n",
			read:  map[string]any{"map[A::v]": nil},
		},
		// A quoted key cannot take the ":" of the outer key, so the
		// printed text does not read back.
		"empty null value of a pair with a quoted key in a block mapping key": {
			input:   "? \"a\":\n: v\n",
			want:    "?   \"a\":: v\n",
			readErr: "mapping value is not allowed in this context",
		},
		// The printer moves only the first line of the key two columns
		// right. A sequence item at the column of the moved key takes the
		// ":" of the outer key as a pair key.
		"scalar item of a block sequence in a block mapping key": {
			input: "? A:\n    - 1\n: v\n",
			want:  "?   A:\n    - 1: v\n",
			read:  map[string]any{"map[A:[map[1:v]]]": nil},
		},
		// A line of a block scalar at the column of the moved key leaves
		// the block and takes the ":" of the outer key as a pair key.
		"block scalar at the column of the moved key": {
			input: "? A: |\n    x\n: v\n",
			want:  "?   A: |\n    x: v\n",
			read:  map[string]any{"map[A: x:v]": nil},
		},
		// The line comment of the last pair ends the key. The line below
		// does not hold a ":", so the printed text does not read back.
		"flow sequence below a line comment of a pair in a block mapping key": {
			input:   "? A: 1 # c\n:\n  [1]\n",
			want:    "?   A: 1 # c:\n  [1]\n",
			readErr: "value is not allowed in this context",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			file, err := niceyaml.NewSourceFromString(tc.input).File()
			require.NoError(t, err)
			assert.Equal(t, tc.want, file.String())

			got, err := niceyaml.NewSourceFromString(file.String()).Decode[any](t.Context())
			if tc.readErr != "" {
				require.ErrorIs(t, err, niceyaml.ErrSyntax)
				require.ErrorContains(t, err, tc.readErr)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.read, got)
		})
	}
}

func TestSource_File_KeptEmptyLines(t *testing.T) {
	t.Parallel()

	// The printed tree writes each empty line that a block scalar with the
	// keep indicator "+" keeps, so the printed text reads back as the
	// input reads. Each of those lines holds the indentation of the
	// scalar. Before a key or a comment line, the printer writes a blank
	// line that stands for the last of them.
	tcs := map[string]struct {
		input string
		want  string
	}{
		"folded scalar before a key": {
			input: "b: >+\n  lit\n\n\nc: 2\n",
			want:  "b: >+\n  lit\n  \n\nc: 2\n",
		},
		"literal scalar before a key": {
			input: "b: |+\n  lit\n\n\n\nc: 2\n",
			want:  "b: |+\n  lit\n  \n  \n\nc: 2\n",
		},
		"literal scalar with one empty line before a key": {
			input: "b: |+\n  lit\n\nc: 2\n",
			want:  "b: |+\n  lit\n\nc: 2\n",
		},
		"literal scalar with indented empty lines before a key": {
			input: "b: |+\n  lit\n  \n  \nc: 2\n",
			want:  "b: |+\n  lit\n  \n\nc: 2\n",
		},
		"folded scalar in a sequence item": {
			input: "- b: >+\n    lit\n\n\n  c: 2\n",
			want:  "- b: >+\n    lit\n    \n\n  c: 2\n",
		},
		"literal scalar in a nested mapping": {
			input: "a:\n  b: |+\n    lit\n\n\nc: 1\n",
			want:  "a:\n  b: |+\n    lit\n    \n\nc: 1\n",
		},
		"literal scalar before a comment line": {
			input: "b: |+\n  lit\n\n\n# c\nc: 2\n",
			want:  "b: |+\n  lit\n  \n\n# c\nc: 2\n",
		},
		"literal scalar with an indentation indicator": {
			input: "b: |2+\n   lit\n\n\nc: 2\n",
			want:  "b: |2+\n   lit\n  \n\nc: 2\n",
		},
		"literal scalar with lines of content": {
			input: "b: |+\n  a\n\n  b\n\n\nc: 2\n",
			want:  "b: |+\n  a\n\n  b\n  \n\nc: 2\n",
		},
		"literal scalar at the end of the document": {
			input: "b: |+\n  lit\n\n\n",
			want:  "b: |+\n  lit\n  \n  \n",
		},
		"literal scalar before a document end marker": {
			input: "b: |+\n  lit\n\n\n...\n",
			want:  "b: |+\n  lit\n  \n  \n...\n",
		},
		"literal scalar before a sequence entry": {
			input: "- |+\n  lit\n\n\n- x\n",
			want:  "- |+\n  lit\n\n\n- x\n",
		},
		"literal scalar with CRLF line breaks": {
			input: "b: |+\r\n  lit\r\n\r\n\r\nc: 2\r\n",
			want:  "b: |+\n  lit\r\n  \n\nc: 2\n",
		},
		// A last line of content that holds only spaces does not leave an
		// empty line for the blank line to stand for. So the printer does
		// not write one.
		"literal scalar with a last line of spaces before a key": {
			input: "b: |+\n  lit\n   \nc: 2\n",
			want:  "b: |+\n  lit\n   \nc: 2\n",
		},
		"folded scalar with a last line of spaces before a comment line": {
			input: "b: >+\n  lit\n   \n# c\nc: 2\n",
			want:  "b: >+\n  lit\n   \n# c\nc: 2\n",
		},
		"literal scalar with a last line of spaces in a sequence item": {
			input: "- a: |+\n    lit\n     \n  c: 2\n",
			want:  "- a: |+\n    lit\n     \n  c: 2\n",
		},
		"literal scalar with a last line of spaces before a sequence entry": {
			input: "- |+\n  lit\n   \n- c: 2\n",
			want:  "- |+\n  lit\n   \n- c: 2\n",
		},
		"literal scalar with a last line of spaces before an empty line": {
			input: "b: |+\n  lit\n   \n\nc: 2\n",
			want:  "b: |+\n  lit\n   \n\nc: 2\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			file, err := niceyaml.NewSourceFromString(tc.input).File()
			require.NoError(t, err)
			assert.Equal(t, tc.want, file.String())

			want, err := niceyaml.NewSourceFromString(tc.input).Decode[any](t.Context())
			require.NoError(t, err)

			got, err := niceyaml.NewSourceFromString(file.String()).Decode[any](t.Context())
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}
}

func TestSource_File_KeptEmptyLinesBeforeFlowKey(t *testing.T) {
	t.Parallel()

	// The printer checks a key that a flow collection opens at a token of
	// its own, which the Next chain does not reach. A block scalar with
	// the keep indicator that ends in a line of spaces keeps that line as
	// its last before such a key, without a blank line after it.
	tcs := map[string]struct {
		input string
		want  string
	}{
		"flow sequence key": {
			input: "b: |+\n  lit\n   \n[c]: 2\n",
			want:  "b: |+\n  lit\n   \n",
		},
		"flow mapping key": {
			input: "b: |+\n  lit\n   \n{c: 1}: 2\n",
			want:  "b: |+\n  lit\n   \n",
		},
		"flow sequence key in a sequence entry": {
			input: "- |+\n  lit\n   \n- [c]: 2\n",
			want:  "- |+\n  lit\n   \n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			file, err := niceyaml.NewSourceFromString(tc.input).File()
			require.NoError(t, err)

			got := file.String()
			assert.True(t, strings.HasPrefix(got, tc.want), "printed %q", got)
			assert.NotContains(t, got, "\n\n")
		})
	}
}

func TestSource_File_ClosingComment(t *testing.T) {
	t.Parallel()

	// The comment lines below the root node of a document close it. The
	// tree keeps them, and a node below them fails the parse at that node.
	tcs := map[string]struct {
		input string
		// The text of the file, when the input parses.
		want string
		// The message of the error, when the input does not parse.
		err string
	}{
		"left of an indented root mapping": {
			input: stringtest.LinesLF("  a: 1", "# c"),
			want:  stringtest.LinesLF("  a: 1", "  # c"),
		},
		// Below a scalar, the document node holds the comment, which the
		// text of the file leaves out.
		"below a scalar root": {
			input: stringtest.LinesLF("a", "# c"),
			want:  stringtest.LinesLF("a"),
		},
		"below a tag without a value": {
			input: stringtest.LinesLF("!!str", "# c"),
			want:  "!!str \n",
		},
		"above a scalar": {
			input: stringtest.LinesLF("a", "# c", "b"),
			err:   "3:1: value is not allowed in this context",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, err := niceyaml.NewSourceFromString(tc.input).File()
			if tc.err != "" {
				require.EqualError(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, f.String())
		})
	}
}

func TestSource_File_CommentAfterCommaInFlowMapping(t *testing.T) {
	t.Parallel()

	// The line comment after a "," of a flow mapping belongs to the pair
	// after the ",". The printer writes it on the line of the mapping,
	// before that pair, which leaves the "}" outside the comment. A Source
	// reads the printed text without an error.
	input := "{a: 1, # l\n b: 2}\n"
	want := "{a: 1, # l\n b: 2}\n"

	f, err := niceyaml.NewSourceFromString(input).File()
	require.NoError(t, err)
	assert.Equal(t, want, f.String())

	_, err = niceyaml.NewSourceFromString(f.String()).File()
	require.NoError(t, err)
}

func TestSource_File_CommentBelowAnchor(t *testing.T) {
	t.Parallel()

	// A comment line below an anchor that directly follows a "-", or a key
	// and its ":", on its line does not change the value that the parser
	// gives the anchor. So the tree keeps the comment.
	tcs := map[string]struct {
		want  any
		input string
		err   string
		kept  bool
	}{
		"comment left of the key above the next entry of an outer sequence": {
			input: stringtest.LinesLF(
				"- a: &x",
				"# c",
				"- 1",
			),
			want: []any{map[string]any{"a": nil}, uint64(1)},
			kept: true,
		},
		"comment left of the key above the next key": {
			input: stringtest.LinesLF(
				"a:",
				"  b: &x",
				"# c",
				"  d: 1",
			),
			want: map[string]any{"a": map[string]any{"b": nil, "d": uint64(1)}},
			kept: true,
		},
		"comment left of the entry above a key of an outer mapping": {
			input: stringtest.LinesLF(
				"a:",
				"  - &x",
				"# c",
				"b: 1",
			),
			want: map[string]any{"a": []any{nil}, "b": uint64(1)},
			kept: true,
		},
		"comment left of the entry above a key in its column": {
			input: stringtest.LinesLF(
				"p:",
				"  q:",
				"  - &x",
				"# c",
				"  n: 1",
			),
			want: map[string]any{"p": map[string]any{"q": []any{nil}, "n": uint64(1)}},
			kept: true,
		},
		"comment left of the key above the value": {
			input: stringtest.LinesLF(
				"a:",
				"  b: &x",
				"# c",
				"    d: 1",
			),
			want: map[string]any{"a": map[string]any{"b": map[string]any{"d": uint64(1)}}},
			kept: true,
		},
		"comment left of the key above a sequence in the column of the key": {
			input: stringtest.LinesLF(
				"a:",
				"  b: &x",
				"# c",
				"  - 1",
			),
			want: map[string]any{"a": map[string]any{"b": []any{uint64(1)}}},
			kept: true,
		},
		"comment left of the entry above the value": {
			input: stringtest.LinesLF(
				"- - &x",
				"# c",
				"    - 1",
			),
			want: []any{[]any{[]any{uint64(1)}}},
			kept: true,
		},
		"comment in the column of the key above the value": {
			input: stringtest.LinesLF(
				"a: &x",
				"# c",
				"  b: 1",
			),
			want: map[string]any{"a": map[string]any{"b": uint64(1)}},
			kept: true,
		},
		"comment in the column of the key above a sequence in that column": {
			input: stringtest.LinesLF(
				"a: &x",
				"# c",
				"- 1",
			),
			want: map[string]any{"a": []any{uint64(1)}},
			kept: true,
		},
		"comment right of the entry above the value": {
			input: stringtest.LinesLF(
				"- &x",
				"    # c",
				"  b: 1",
			),
			want: []any{map[string]any{"b": uint64(1)}},
			kept: true,
		},
		"comment in the column of the key above the next key": {
			input: stringtest.LinesLF(
				"a: &x",
				"# c",
				"b: 1",
			),
			want: map[string]any{"a": nil, "b": uint64(1)},
			kept: true,
		},
		"comment in the column of the entry above the next entry": {
			input: stringtest.LinesLF(
				"- &x",
				"# c",
				"- 1",
			),
			want: []any{nil, uint64(1)},
			kept: true,
		},
		"comment right of the key above a key of an outer mapping": {
			input: stringtest.LinesLF(
				"a:",
				"  b: &x",
				"    # c",
				"d: 1",
			),
			want: map[string]any{"a": map[string]any{"b": nil}, "d": uint64(1)},
			kept: true,
		},
		"comment right of the entry above an entry of an outer sequence": {
			input: stringtest.LinesLF(
				"- - &x",
				"    # c",
				"- 1",
			),
			want: []any{[]any{nil}, uint64(1)},
			kept: true,
		},
		// A key and its ":" after a "?" make up a compact mapping, the
		// node of the explicit key. So the key of the anchor starts past
		// the "?".
		"comment in the column of the ? above the next key": {
			input: stringtest.LinesLF(
				"? a: &x",
				"# c",
				"b: 1",
			),
			want: map[string]any{"map[a:<nil>]": nil, "b": uint64(1)},
			kept: true,
		},
		"comment between the ? and its key above the next key": {
			input: stringtest.LinesLF(
				"p:",
				"  ? a: &x",
				"   # c",
				"  b: 1",
			),
			want: map[string]any{"p": map[string]any{"map[a:<nil>]": nil, "b": uint64(1)}},
			kept: true,
		},
		"comment in the column of the ? above the next key of a sequence entry": {
			input: stringtest.LinesLF(
				"- ? a: &x",
				"  # c",
				"  b: 1",
			),
			want: []any{map[string]any{"map[a:<nil>]": nil, "b": uint64(1)}},
			kept: true,
		},
		"comment in the column of the ? above the value": {
			input: stringtest.LinesLF(
				"? a: &x",
				"# c",
				"    b: 1",
			),
			want: map[string]any{"map[a:map[b:1]]": nil},
			kept: true,
		},
		"comment right of the ? above a value left of its key": {
			input: stringtest.LinesLF(
				"p:",
				"  ? a: &x",
				"    # c",
				"   b: 1",
			),
			// YAML refuses b, which stands left of a and right of the "?".
			err: "4:4: value is not allowed in this context",
		},
		"comment left of the ? above the value": {
			input: stringtest.LinesLF(
				"p:",
				"  ? a: &x",
				"# c",
				"   b: 1",
			),
			err: "4:4: value is not allowed in this context",
		},
		// The key of a compact mapping on a line below its "?" holds the
		// anchor the same way.
		"comment below an anchor after a key whose ? is on the line above": {
			input: stringtest.LinesLF(
				"? ",
				" a: &x",
				"  # c",
				" b: 1",
			),
			want: map[string]any{"map[a:<nil> b:1]": nil},
			kept: true,
		},
		// The parser gives the anchor a null value, and the tree keeps the
		// comment that closes the document below the anchor.
		"closing comment below an anchor after a key whose ? is on the line above": {
			input: stringtest.LinesLF(
				"  ? ",
				"    a: &x",
				"# c",
				"---",
			),
			want: map[string]any{"map[a:<nil>]": nil},
			kept: true,
		},
		"comment left of the key below an anchor after a tag": {
			input: stringtest.LinesLF(
				"a:",
				"  b: !t &x",
				"# c",
				"    d: 1",
			),
			want: map[string]any{"a": map[string]any{"b": map[string]any{"d": uint64(1)}}},
			kept: true,
		},
		"comment left of the key below an anchor on a line of its own": {
			input: stringtest.LinesLF(
				"a:",
				"  b:",
				"    &x",
				"# c",
				"    d: 1",
			),
			want: map[string]any{"a": map[string]any{"b": map[string]any{"d": uint64(1)}}},
			kept: true,
		},
		// Above a comment left of its key that closes the document, the
		// parser itself gives the anchor a null value. The tree keeps the
		// comment, also left of the first key of the root.
		"closing comment left of the key": {
			input: stringtest.LinesLF(
				"a:",
				"  b: &x",
				"# c",
			),
			want: map[string]any{"a": map[string]any{"b": nil}},
			kept: true,
		},
		"closing comment left of the root above a header": {
			input: stringtest.LinesLF(
				"  a: &x",
				"# c",
				"---",
			),
			want: map[string]any{"a": nil},
			kept: true,
		},
		"closing comment left of the root": {
			input: stringtest.LinesLF(
				"  a: &x",
				"# c",
			),
			want: map[string]any{"a": nil},
			kept: true,
		},
		// Below a comment left of the root, the tree keeps a closing
		// comment too, left of the key of the anchor or in its column.
		"closing comment left of the key below one left of the root": {
			input: stringtest.LinesLF(
				"  - a: &x",
				"# d",
				"  # c",
				"---",
			),
			want: []any{map[string]any{"a": nil}},
			kept: true,
		},
		"closing comment in the column of the key below one left of the root": {
			input: stringtest.LinesLF(
				"  a: &x",
				"# d",
				"  # c",
				"---",
			),
			want: map[string]any{"a": nil},
			kept: true,
		},
		"closing comments in and left of the column of the root": {
			input: stringtest.LinesLF(
				"  a: &x",
				"# d",
				"  # c",
			),
			want: map[string]any{"a": nil},
			kept: true,
		},
		// Below an anchor after the ":" of an empty key, the tree also
		// keeps the comment above a ":" at another column.
		"comment above a colon right of the colon of the anchor": {
			input: stringtest.LinesLF(
				"- : &y",
				"# c",
				"    : 1",
			),
			want: []any{map[string]any{"null": map[string]any{"null": uint64(1)}}},
			kept: true,
		},
		"comment left of the key above a colon right of the colon of the anchor": {
			input: stringtest.LinesLF(
				"x:",
				"  : &y",
				"# c",
				"    : 1",
			),
			want: map[string]any{"x": map[string]any{"null": map[string]any{"null": uint64(1)}}},
			kept: true,
		},
		"comment above a colon left of the colon of the anchor": {
			input: stringtest.LinesLF(
				"x:",
				"  : &y",
				"  # c",
				": 1",
			),
			want: map[string]any{"null": uint64(1), "x": map[string]any{"null": nil}},
			kept: true,
		},
		"comment above a colon left of the colon of the anchor after an entry": {
			input: stringtest.LinesLF(
				"x:",
				"  - : &y",
				"    # c",
				": 1",
			),
			want: map[string]any{"null": uint64(1), "x": []any{map[string]any{"null": nil}}},
			kept: true,
		},
		"comment above a colon left of the entry of the anchor": {
			input: stringtest.LinesLF(
				"- : &y",
				"  # c",
				": 1",
			),
			err: "3:1: value is not allowed in this context",
		},
		// YAML puts the name of an anchor right after the "&", so the
		// parse fails at a "&" with no name. The comment and the token
		// below the "&" do not change the error.
		"no name, comment left of the key above a scalar": {
			input: stringtest.LinesLF(
				"p:",
				"  a: &",
				"# c",
				"   1",
			),
			err: "2:6: an anchor or an alias needs a name",
		},
		"no name, comment left of the key above a scalar and the next key": {
			input: stringtest.LinesLF(
				"p:",
				"  a: &",
				"# c",
				"   1",
				"z: 2",
			),
			err: "2:6: an anchor or an alias needs a name",
		},
		"no name, comment in the column of the key above a tagged scalar left of it": {
			input: stringtest.LinesLF(
				"p:",
				"   q: 1",
				"   a: &",
				"   # c",
				"!t 1",
			),
			err: "3:7: an anchor or an alias needs a name",
		},
		"no name, comment left of the entry above a scalar and the next entry": {
			input: stringtest.LinesLF(
				"- - &",
				"# c",
				"    1",
				"- 2",
			),
			err: "1:5: an anchor or an alias needs a name",
		},
		"no name, comment above the end of a flow sequence": {
			input: stringtest.LinesLF(
				"[&",
				"# c",
				"]",
			),
			err: "1:2: an anchor or an alias needs a name",
		},
		"no name, comment above a colon": {
			input: stringtest.LinesLF(
				"a: &",
				"# c",
				": 1",
			),
			err: "1:4: an anchor or an alias needs a name",
		},
		"no name, closing comment left of the root above a header": {
			input: stringtest.LinesLF(
				"  a: &",
				"# c",
				"---",
			),
			err: "1:6: an anchor or an alias needs a name",
		},
		// The parse also fails at a "&" with no name after a collection
		// tag, and not at the tag or at the collection below it.
		"no name, comment after a map tag above a key": {
			input: stringtest.LinesLF(
				"key: !!map & # c",
				"  a: b",
			),
			err: "1:12: an anchor or an alias needs a name",
		},
		"no name, comment after a map tag above a flow mapping": {
			input: stringtest.LinesLF(
				"key: !!map & # c",
				"  {a: b}",
			),
			err: "1:12: an anchor or an alias needs a name",
		},
		"no name, comment after a seq tag above an entry": {
			input: stringtest.LinesLF(
				"- !!seq & # c",
				"  - a",
			),
			err: "1:9: an anchor or an alias needs a name",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if tc.err != "" {
				_, err := niceyaml.NewSourceFromString(tc.input).File()
				require.EqualError(t, err, tc.err)

				return
			}

			dd := yamltest.FirstDocument(t, tc.input)

			got, err := dd.Decode[any](t.Context())
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)

			assert.Equal(t, tc.kept, strings.Contains(dd.DocumentAST().String(), "# c"))
		})
	}
}

// tokenCollector is an [ast.Visitor] that passes the token of each node it
// visits to its function.
type tokenCollector func(tk *token.Token)

func (c tokenCollector) Visit(node ast.Node) ast.Visitor {
	if tk := node.GetToken(); tk != nil {
		c(tk)
	}

	return c
}

func TestSource_File_TokensFindLines(t *testing.T) {
	t.Parallel()

	t.Run("a token from a node finds its ranges", func(t *testing.T) {
		t.Parallel()

		input := stringtest.Input(`
			key: |
			  line1
			  line2
			other: value
		`)
		source := niceyaml.NewSourceFromString(input)
		doc := yamltest.FirstDocument(t, input)

		// The parser holds copies of the Source's tokens, and a copy finds
		// the ranges the original does.
		tk, err := paths.NewResolver(doc.DocumentAST()).Token(paths.Doc().Child("other"))
		require.NoError(t, err)
		require.NotNil(t, tk)

		original := source.Lines().TokenAt(position.NewFromToken(tk))
		require.NotNil(t, original)
		assert.NotSame(t, original, tk)

		assert.Equal(t, position.Ranges{
			yamltest.LineRange(3, 7, 12),
		}, source.Lines().ContentRanges(tk))
		assert.Equal(t, source.Lines().TokenRanges(original), source.Lines().TokenRanges(tk))

		// A path to a key resolves to the key token, and a block scalar to
		// its indicator, each of which finds its own columns.
		keyTk, err := paths.NewResolver(doc.DocumentAST()).Token(paths.Doc().Child("other").Key())
		require.NoError(t, err)
		assert.Equal(t, position.Ranges{
			yamltest.LineRange(3, 0, 5),
		}, source.Lines().ContentRanges(keyTk))

		blockTk, err := paths.NewResolver(doc.DocumentAST()).Token(paths.Doc().Child("key"))
		require.NoError(t, err)
		assert.Equal(t, position.Ranges{
			yamltest.LineRange(0, 5, 6),
		}, source.Lines().ContentRanges(blockTk))
	})

	t.Run("every token of the file finds its ranges", func(t *testing.T) {
		t.Parallel()

		source := niceyaml.NewSourceFromString(yamltest.ReadFile(t, filepath.Join("testdata", "full.yaml")))

		file, err := source.File()
		require.NoError(t, err)

		lines := source.Lines()
		checked := 0

		for _, doc := range file.Docs {
			for _, node := range ast.Filter(ast.StringType, doc) {
				tk := node.GetToken()
				if tk == nil || strings.TrimSpace(tk.Origin) == "" {
					continue
				}

				assert.NotEmpty(t, lines.TokenRanges(tk), "token %q at %s", tk.Value, tk.Position)

				checked++
			}
		}

		assert.Positive(t, checked)
	})
}

func TestNewSourceFromString_ByteOrderMark(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		want  map[string]any
		lines string
	}{
		"before a comment": {
			input: stringtest.LinesLF("\ufeff# yaml-language-server: $schema=foo.json", "a: 1"),
			want:  map[string]any{"a": uint64(1)},
			lines: stringtest.JoinLF("# yaml-language-server: $schema=foo.json", "a: 1"),
		},
		"before a key": {
			input: "\ufeffa: 1\n",
			want:  map[string]any{"a": uint64(1)},
			lines: "a: 1",
		},
		"before a document marker": {
			input: stringtest.LinesLF("\ufeff---", "a: 1"),
			want:  map[string]any{"a": uint64(1)},
			lines: stringtest.JoinLF("---", "a: 1"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString(tc.input)

			got, err := source.Decode[map[string]any](t.Context())
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.lines, source.Lines().Content())
		})
	}
}

func TestNewSourceFromString_ByteOrderMarkLaterDocument(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		lines string
		err   string
	}{
		"after a document marker": {
			input: stringtest.LinesLF("a: 1", "---", "\ufeffb: 2"),
			lines: stringtest.JoinLF("a: 1", "---", "b: 2"),
			err:   "3:4: $.b: bad",
		},
		"before each document marker": {
			input: stringtest.LinesLF("\ufeff---", "a: 1", "\ufeff---", "b: 2"),
			lines: stringtest.JoinLF("---", "a: 1", "---", "b: 2"),
			err:   "4:4: $.b: bad",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString(tc.input)
			assert.Equal(t, tc.lines, source.Lines().Content())

			docs := yamltest.Documents(t, source, 2)

			got, err := docs[1].Decode[map[string]any](t.Context())
			require.NoError(t, err)
			assert.Equal(t, map[string]any{"b": uint64(2)}, got)

			// The positions count in the text without the marks, so an
			// error at the value of b points at it.
			err = docs[1].Bind(yamltest.ErrorAt("bad", "b"))
			assert.EqualError(t, err, tc.err)
		})
	}
}

func TestSource_Text(t *testing.T) {
	t.Parallel()

	// The lines and the token Origins each change some of these texts, and
	// Text returns every one as the Source read it.
	tcs := map[string]string{
		"empty":                     "",
		"LF":                        stringtest.LinesLF("a: 1", "b: 2"),
		"no final line ending":      "a: 1\nb: 2",
		"CRLF":                      stringtest.LinesCRLF("a: 1", "b: 2"),
		"bare CR":                   "a: 1\rb: 2\r",
		"trailing blank lines":      stringtest.LinesLF("a: 1", "", ""),
		"byte order mark":           "\ufeffa: 1\n",
		"mark at a document marker": sourceMarkedHeader,
		"invalid UTF-8":             "a: \"x\xffy\"\n",
		"tag that ends its line":    stringtest.LinesLF("a: !t", "b: 1"),
		"tag that ends the file":    "a: 1\nb: !t",
	}

	for name, text := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, text, niceyaml.NewSourceFromString(text).Text())
			assert.Equal(t, text, niceyaml.NewSourceFromBytes([]byte(text)).Text())

			fromReader, err := niceyaml.NewSourceFromReader(strings.NewReader(text))
			require.NoError(t, err)
			assert.Equal(t, text, fromReader.Text())

			fromFS, err := niceyaml.NewSourceFromFS(yamltest.MapFS(map[string]string{"a.yaml": text}), "a.yaml")
			require.NoError(t, err)
			assert.Equal(t, text, fromFS.Text())

			fromFile, err := niceyaml.NewSourceFromFile(yamltest.WriteFile(t, t.TempDir(), "a.yaml", text))
			require.NoError(t, err)
			assert.Equal(t, text, fromFile.Text())
		})
	}
}

func TestSource_DocumentAt(t *testing.T) {
	t.Parallel()

	source := niceyaml.NewSourceFromString(stringtest.JoinLF(
		"a: 1",
		"---",
		"b: 2",
		"---",
		"",
	))
	docs := yamltest.AllDocuments(t, source, 3)

	tcs := map[string]struct {
		pos  position.Position
		want int
		ok   bool
	}{
		"first line":             {pos: position.New(0, 0), want: 0, ok: true},
		"column past the end":    {pos: position.New(0, 40), want: 0, ok: true},
		"header of the second":   {pos: position.New(1, 0), want: 1, ok: true},
		"second document":        {pos: position.New(2, 3), want: 1, ok: true},
		"header of an empty one": {pos: position.New(3, 0), want: 2, ok: true},
		"line before the source": {pos: position.New(-1, 0)},
		"line past the source":   {pos: position.New(4, 0)},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, ok := source.DocumentAt(tc.pos)
			require.Equal(t, tc.ok, ok)

			if !tc.ok {
				assert.Nil(t, got)

				return
			}

			assert.Same(t, docs[tc.want], got)

			// Bind routes an error at the position to the same document.
			bound := yamltest.RequireSourceError(t, source.Bind(niceyaml.NewError("m", niceyaml.AtPosition(tc.pos))))
			assert.Same(t, got, yamltest.BoundDocument(t, bound))
		})
	}
}

func TestSource_DocumentAt_NilSource(t *testing.T) {
	t.Parallel()

	var source *niceyaml.Source

	got, ok := source.DocumentAt(position.New(0, 0))
	assert.False(t, ok)
	assert.Nil(t, got)
}

func TestSource_Offset(t *testing.T) {
	t.Parallel()

	// Two lines, each of which ends in a line break.
	lf := stringtest.LinesLF("a: 1", "b: 2")
	crlf := stringtest.LinesCRLF("a: 1", "b: 2")

	tcs := map[string]struct {
		input string
		line  int
		col   int
		want  int
		ok    bool
	}{
		"start of the text": {
			input: lf,
			want:  0,
			ok:    true,
		},
		"column of a later line": {
			input: lf,
			line:  1,
			col:   3,
			want:  8,
			ok:    true,
		},
		"rune of several bytes takes one column": {
			input: "é: 日本\n",
			line:  0,
			col:   4,
			want:  7,
			ok:    true,
		},
		"LF takes the column after the content": {
			input: lf,
			line:  0,
			col:   4,
			want:  4,
			ok:    true,
		},
		"column past a LF is the next line": {
			input: lf,
			line:  0,
			col:   5,
			want:  5,
			ok:    true,
		},
		"CRLF takes one column": {
			input: crlf,
			line:  0,
			col:   4,
			want:  4,
			ok:    true,
		},
		"column past a CRLF is the next line": {
			input: crlf,
			line:  0,
			col:   5,
			want:  6,
			ok:    true,
		},
		"line after a CRLF": {
			input: crlf,
			line:  1,
			col:   0,
			want:  6,
			ok:    true,
		},
		"line after a bare CR": {
			input: "a: 1\rb: 2\r",
			line:  1,
			col:   0,
			want:  5,
			ok:    true,
		},
		"end of a text with no final line ending": {
			input: "a: 1",
			line:  0,
			col:   4,
			want:  4,
			ok:    true,
		},
		"past the end of a text with no final line ending": {
			input: "a: 1",
			line:  0,
			col:   5,
		},
		"line after a text with no final line ending": {
			input: "a: 1",
			line:  1,
			col:   0,
		},
		"end of a text after its final line ending": {
			input: "a: 1\n",
			line:  1,
			col:   0,
			want:  5,
			ok:    true,
		},
		"past the end of a text after its final line ending": {
			input: "a: 1\n",
			line:  1,
			col:   1,
		},
		"line past the last": {
			input: "a: 1\n",
			line:  2,
			col:   0,
		},
		"column past a line ending": {
			input: lf,
			line:  0,
			col:   6,
		},
		"empty text": {
			input: "",
			want:  0,
			ok:    true,
		},
		"past the end of an empty text": {
			input: "",
			line:  0,
			col:   1,
		},
		"negative line": {
			input: "a: 1\n",
			line:  -1,
			col:   0,
		},
		"negative column": {
			input: "a: 1\n",
			line:  0,
			col:   -1,
		},
		"byte order mark lies before column 0": {
			input: "\ufeffa: 1\n",
			want:  3,
			ok:    true,
		},
		"column after a byte order mark": {
			input: "\ufeffa: 1\n",
			line:  0,
			col:   3,
			want:  6,
			ok:    true,
		},
		"mark at a document marker lies before column 0": {
			input: sourceMarkedHeader,
			line:  1,
			col:   0,
			want:  8,
			ok:    true,
		},
		"line after a mark at a document marker": {
			input: sourceMarkedHeader,
			line:  2,
			col:   3,
			want:  15,
			ok:    true,
		},
		"mark between a bare CR and a LF": {
			input: "\r\ufeff\na: 1\n",
			line:  1,
			col:   3,
			want:  8,
			ok:    true,
		},
		"line ending around a mark": {
			input: "\r\ufeff\na: 1\n",
			want:  0,
			ok:    true,
		},
		"mark the tokenizer keeps takes one column": {
			input: "a: 1\n\ufeffb: 2\n",
			line:  1,
			col:   1,
			want:  8,
			ok:    true,
		},
		"invalid UTF-8 byte takes one column": {
			input: "a: \"x\xffy\"\n",
			line:  0,
			col:   6,
			want:  6,
			ok:    true,
		},
		"line after a tag that ends its line": {
			input: stringtest.LinesLF("a: !t", "b: 1"),
			line:  1,
			col:   3,
			want:  9,
			ok:    true,
		},
		"text the lexer drops": {
			input: "a: 1\nb: !t",
			line:  1,
			col:   4,
			want:  9,
			ok:    true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString(tc.input)

			got, ok := source.Offset(position.New(tc.line, tc.col))
			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestSource_Offset_Runes(t *testing.T) {
	t.Parallel()

	tcs := map[string]string{
		"LF": stringtest.LinesLF(
			"a: 1",
			"b:",
			"  - x",
			"  - y",
		),
		"CRLF": stringtest.LinesCRLF(
			"a: 1",
			"b:",
			"  - x",
			"  - y",
		),
		"bare CR":                   "a: 1\rb: 2\r",
		"no final line ending":      "a: 1\nb: 2",
		"byte order mark":           stringtest.LinesLF("\ufeff# c", "a: 1"),
		"mark at a document marker": sourceMarkedHeader,
		"wide runes":                stringtest.LinesLF(`é: "日本語" # 😀`, "b: 2"),
		"invalid UTF-8":             stringtest.LinesLF("a: \"x\xffy\"", "b: 2"),
		"block scalar": stringtest.LinesCRLF(
			"a: |",
			"  x",
			"",
			"  y",
			"b: 2",
		),
		"tag that ends its line": stringtest.LinesLF(
			"a: !t",
			"  - x",
			"b: 1",
		),
		"full.yaml": yamltest.ReadFile(t, filepath.Join("testdata", "full.yaml")),
	}

	for name, input := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString(input)
			text := source.Text()

			var count int

			for pos, want := range source.Lines().Runes() {
				offset, ok := source.Offset(pos)
				require.True(t, ok, "position %s", pos)
				require.Less(t, offset, len(text), "position %s", pos)

				got, _ := utf8.DecodeRuneInString(text[offset:])
				if got == '\r' {
					// The lines yield every line ending as "\n".
					got = '\n'
				}

				require.Equal(t, string(want), string(got), "position %s", pos)

				count++
			}

			assert.Positive(t, count)
		})
	}
}

func TestSource_Offset_Range(t *testing.T) {
	t.Parallel()

	// Each case writes 5 over the 3 of its replicas, between the offsets
	// of the range the path resolves to.
	tcs := map[string]struct {
		input string
		path  paths.Path
	}{
		"plain scalar": {
			input: stringtest.LinesLF(
				"spec:",
				"  replicas: 3 # scaled",
				"  paused: false",
			),
			path: paths.Doc().Child("spec", "replicas"),
		},
		"CRLF and a byte order mark": {
			input: stringtest.LinesCRLF(
				"\ufeffspec:",
				"  replicas: 3",
			),
			path: paths.Doc().Child("spec", "replicas"),
		},
		"after a tag that ends its line": {
			input: stringtest.LinesLF(
				"value: !Join",
				"  - a",
				"  - b",
				"replicas: 3",
			),
			path: paths.Doc().Child("replicas"),
		},
		"last value of a text with no final line ending": {
			input: "name: é日本\nreplicas: 3",
			path:  paths.Doc().Child("replicas"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString(tc.input)

			doc := yamltest.Document(t, source)

			ranges, err := doc.Ranges(tc.path)
			require.NoError(t, err)
			require.Len(t, ranges, 1)

			start, ok := source.Offset(ranges[0].Start)
			require.True(t, ok)

			end, ok := source.Offset(ranges[0].End)
			require.True(t, ok)

			text := source.Text()
			want := strings.Replace(tc.input, "replicas: 3", "replicas: 5", 1)
			assert.Equal(t, want, text[:start]+"5"+text[end:])
		})
	}
}

func TestSource_Parse(t *testing.T) {
	t.Parallel()

	t.Run("valid YAML", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			input string
			// The number of documents in the file, and the number
			// AllDocuments returns.
			want, all int
		}{
			"simple key-value": {
				input: "key: value\n",
				want:  1,
				all:   1,
			},
			"nested map": {
				input: stringtest.Input(`
					parent:
					  child: value
				`),
				want: 1,
				all:  1,
			},
			"multiple documents": {
				input: stringtest.Input(`
					---
					doc1: value1
					---
					doc2: value2
				`),
				want: 2,
				all:  2,
			},
			"consecutive headers": {
				input: stringtest.Input(`
					---
					---
				`),
				want: 2,
				all:  2,
			},
			"consecutive headers before more documents": {
				input: stringtest.Input(`
					---
					---
					kind: A
					---
					kind: B
				`),
				want: 3,
				all:  3,
			},
			"consecutive headers after an end marker": {
				input: stringtest.Input(`
					a: 1
					...
					---
					---
					b: 2
				`),
				want: 3,
				all:  3,
			},
			"consecutive headers after a directive": {
				// The parser puts the directive in a node of its own.
				input: stringtest.Input(`
					%YAML 1.2
					---
					---
					a: 1
				`),
				want: 3,
				all:  2,
			},
			"comment between headers": {
				input: stringtest.Input(`
					a: 1
					---
					# c
					---
					b: 2
				`),
				want: 3,
				all:  3,
			},
			"anchor with no value before a header": {
				input: stringtest.Input(`
					a: &x
					---
					b: 1
				`),
				want: 2,
				all:  2,
			},
			"anchored entry with no value before a header": {
				input: stringtest.Input(`
					- &x
					---
				`),
				want: 2,
				all:  2,
			},
			"tag directive for the secondary handle": {
				// The directive holds for the first document alone. A
				// parser that carries it into the second document panics
				// on the !!str tag with no value. The parser puts the
				// directive in a node of its own.
				input: stringtest.LinesLF(
					"%TAG !! tag:example.com,2000:app/",
					"---",
					"!!int 1 - 3",
					"---",
					"- !!str",
				),
				want: 3,
				all:  2,
			},
			"list": {
				input: stringtest.Input(`
					items:
					  - one
					  - two
				`),
				want: 1,
				all:  1,
			},
			// The go-yaml parser returns one empty document for an empty
			// input.
			"empty source": {
				input: "",
				want:  1,
				all:   1,
			},
			// The parser merges a header that an end marker closes into
			// the next document, which then holds two headers.
			"end marker between headers": {
				input: stringtest.Input(`
					---
					...
					---
					a: 1
				`),
				want: 2,
				all:  2,
			},
			"end marker between headers with a comment": {
				input: stringtest.Input(`
					--- # c
					...
					---
				`),
				want: 2,
				all:  2,
			},
			"end marker between headers after a document": {
				input: stringtest.Input(`
					a: 0
					---
					...
					---
					a: 1
				`),
				want: 3,
				all:  3,
			},
			"consecutive headers before an end marker": {
				input: stringtest.Input(`
					---
					---
					...
					---
				`),
				want: 3,
				all:  3,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				source := niceyaml.NewSourceFromString(tc.input)
				file, err := source.File()
				require.NoError(t, err)
				assert.Len(t, file.Docs, tc.want)
				assert.Len(t, source.AllDocuments(), tc.all)
			})
		}
	})

	t.Run("syntax error comes back bound to the source", func(t *testing.T) {
		t.Parallel()

		source := niceyaml.NewSourceFromString("a: b: c\n")

		_, err := source.File()
		require.Error(t, err)

		bound, ok := err.(*niceyaml.SourceError) //nolint:errorlint // The top-level value is the bound error.
		require.True(t, ok, "want *niceyaml.SourceError, got %T", err)
		assert.Same(t, source, bound.Source())

		excerpt, ok := bound.Excerpt()
		require.True(t, ok)

		detail := yamltest.NewXMLPrinter().Print(excerpt)
		assert.Contains(t, detail, "<genericError>b</genericError>", "the offending token is highlighted")

		// The document returns the same bound error.
		assert.Same(t, bound, yamltest.Documents(t, source, 1)[0].Err())
	})

	t.Run("syntax error names a rejected tab by its picture", func(t *testing.T) {
		t.Parallel()

		// The go-yaml scanner spells the tab as a raw tab, which a
		// renderer lays out as four spaces. The message names the
		// character the excerpt shows instead.
		tcs := map[string]struct {
			input string
			err   string
			want  string
		}{
			"tab indents a key": {
				input: stringtest.LinesLF(
					"a:",
					"\tb: 1",
				),
				err: "t.yaml:2:2: found character '\u2409' that cannot start any token",
				want: stringtest.JoinLF(
					"t.yaml:2:2: found character '\u2409' that cannot start any token",
					"",
					"   1 | a:",
					"   2 | \u2409b: 1",
					"     |  ^",
				),
			},
			"tab indents a sequence entry": {
				input: stringtest.LinesLF(
					"a: 1",
					"\t- x",
				),
				err: "t.yaml:1:4: found character '\u2409' that cannot start any token",
				want: stringtest.JoinLF(
					"t.yaml:1:4: found character '\u2409' that cannot start any token",
					"",
					"   1 | a: 1",
					"     |    ^",
					"   2 | \u2409- x",
				),
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				_, err := niceyaml.NewSourceFromString(tc.input, niceyaml.WithName("t.yaml")).File()
				require.EqualError(t, err, tc.err)

				assert.Equal(t, tc.want, niceyaml.FormatError(err, niceyaml.WithContextLines(1)))
			})
		}
	})

	t.Run("tab that indents the last line of a block scalar at the end of the text", func(t *testing.T) {
		t.Parallel()

		// A tab inside the indent of a block scalar is invalid, with or
		// without a line break after it.
		tcs := map[string]struct {
			input string
		}{
			"empty literal block":               {input: "a: |\n\t"},
			"literal block":                     {input: "a: |\n  x\n\t"},
			"tab after a space":                 {input: "a: |\n  x\n \t"},
			"folded block":                      {input: "a: >\n  x\n\t"},
			"literal block with strip chomping": {input: "a: |-\n  x\n\t"},
			"literal block in a sequence":       {input: "- |\n\t"},
			"literal block with an explicit indent": {
				input: "a: |2\n\t",
			},
			"nested literal block with a tab at the indent of its parent": {
				input: "a:\n  b: |\n  \t",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				_, want := niceyaml.NewSourceFromString(tc.input + "\n").File()
				require.ErrorContains(t, want, "found a tab character where an indentation space is expected")

				_, err := niceyaml.NewSourceFromString(tc.input).File()
				require.EqualError(t, err, want.Error())
			})
		}
	})

	t.Run("tab at or left of the parent of a block scalar", func(t *testing.T) {
		t.Parallel()

		// The content of a block scalar sits right of its parent node. So
		// a tab at or left of the parent's column is inside the indent
		// until the first content line sets the indent of the block.
		tcs := map[string]struct {
			input string
		}{
			"nested literal block":             {input: "a:\n  b: |\n  \tfoo\n"},
			"nested literal block above a key": {input: "a:\n  b: |\n  \tfoo\n  c: 1\n"},
			"literal block in a sequence entry mapping": {
				input: "- a: |\n  \tfoo\n",
			},
			"literal block in a sequence entry mapping above a key": {
				input: "- a: |\n  \tfoo\n  b: 1\n",
			},
			"nested folded block":                {input: "a:\n  b: >\n  \tfoo\n"},
			"literal block in a nested sequence": {input: "- - |\n  \tfoo\n"},
			"nested literal block after an empty line": {
				input: "a:\n  b: |\n\n  \tfoo\n",
			},
			"tab line in a nested literal block": {input: "a:\n  b: |\n  \t\n"},
			"tab line in a nested literal block above a key": {
				input: "a:\n  b: |\n  \t\n  c: 1\n",
			},
			"tab before a comment in a nested literal block": {
				input: "a:\n  b: |\n  \t# x\n",
			},
			"tab line left of the parent key": {input: "a:\n  b: |\n \t\n"},
			"tab line left of the parent key above a key": {
				input: "a:\n  b: |\n \t\n  c: 1\n",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				_, err := niceyaml.NewSourceFromString(tc.input).File()
				require.ErrorIs(t, err, niceyaml.ErrSyntax)
				require.ErrorContains(t, err, "found a tab character where an indentation space is expected")
			})
		}
	})

	t.Run("blank line with more spaces than a content rune that ends the text", func(t *testing.T) {
		t.Parallel()

		// A leading blank line of a block scalar with more spaces than its
		// first content line is invalid, with or without a line break
		// after that content.
		tcs := map[string]struct {
			input string
		}{
			"literal block":                     {input: "a: |\n    \n  x"},
			"folded block":                      {input: "a: >\n    \n  x"},
			"literal block in a sequence":       {input: "- |\n    \n  x"},
			"literal block with strip chomping": {input: "a: |-\n    \n  x"},
			"multibyte rune":                    {input: "a: |\n    \n  é"},
			"crlf":                              {input: "a: |\r\n    \r\n  x"},
			"nested literal block":              {input: "a:\n  b: |\n      \n    x"},
			"tab":                               {input: "a: |\n    \n  \t"},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				_, want := niceyaml.NewSourceFromString(tc.input + "\n").File()
				require.ErrorContains(t, want, "invalid number of indent is specified after space only")

				_, err := niceyaml.NewSourceFromString(tc.input).File()
				require.EqualError(t, err, want.Error())
			})
		}
	})

	t.Run("tab that indents a line stays refused", func(t *testing.T) {
		t.Parallel()

		// A tab line is a blank line only where the scalar before it ends.
		// Inside a plain scalar that the next line continues, and in front
		// of a key or an entry, the tab indents the line.
		tcs := map[string]struct {
			input string
		}{
			"tab line inside a plain scalar": {input: "a: x\n\t\n  y\n"},
			"tab line inside a nested plain scalar": {
				input: "a:\n  b: x\n\t\n   y\n",
			},
			"tab indents a key":                  {input: "a: 1\n\tb: 2\n"},
			"tab indents an entry":               {input: "- 1\n\t- 2\n"},
			"tab indents a nested key":           {input: "a:\n\tb: 1\n"},
			"tab indents a key after a tab line": {input: "a: 1\n\t\n\tb: 2\n"},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				_, err := niceyaml.NewSourceFromString(tc.input).File()
				require.ErrorContains(t, err, "found character '\u2409' that cannot start any token")
			})
		}
	})

	t.Run("syntax error inside a token names the start of its text", func(t *testing.T) {
		t.Parallel()

		// The package doc quotes these places. A fault that the scanner
		// finds after the first rune of a token's text names the start of
		// that text, or the place of a token without text.
		tcs := map[string]struct {
			input, err string
		}{
			"tab on a later line of a block scalar": {
				input: "a: |\n  x\n  y\n  z\n\t\n",
				err:   "2:3: found a tab character where an indentation space is expected",
			},
			"tab line at the end of the text": {
				input: "a: |\n\t\n",
				err:   "2:2: found a tab character where an indentation space is expected",
			},
			"tab line before the next key": {
				input: "a: |\n\t\nb: 1\n",
				err:   "3:1: found a tab character where an indentation space is expected",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				_, err := niceyaml.NewSourceFromString(tc.input).File()
				require.EqualError(t, err, tc.err)
			})
		}
	})
}

func TestSource_File_ErrSyntax(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		opts  []niceyaml.SourceOption
		// Whether each document fails to parse, in file order.
		want []bool
	}{
		"verbatim tag without its closing bracket": {
			input: "a: !<a b\n",
			want:  []bool{true},
		},
		"tag shorthand with a rune that is not a URI character under a named handle": {
			input: "%TAG !e! tag:x,2000:\n---\na: !e!café 1\n",
			want:  []bool{true},
		},
		"tag shorthand with a less-than sign under a named handle": {
			input: "%TAG !e! tag:x,2000:\n---\na: !e!a<b 1\n",
			want:  []bool{true},
		},
		"tag shorthand with a greater-than sign under a named handle": {
			input: "%TAG !e! tag:x,2000:\n---\na: !e!a>b 1\n",
			want:  []bool{true},
		},
		"tag shorthand with an exclamation mark in its suffix": {
			input: "%TAG !e! tag:x,2000:\n---\na: !e!a!b 1\n",
			want:  []bool{true},
		},
		"tag shorthand with a comma in block context": {
			input: "%TAG !e! tag:x,2000:\n---\na: !e!a,b 1\n",
			want:  []bool{true},
		},
		"named tag handle without a suffix": {
			input: "%TAG !e! tag:x,2000:\n---\na: !e! 1\n",
			want:  []bool{true},
		},
		"tag shorthand with a percent sign without hex digits under a named handle": {
			input: "%TAG !e! tag:x,2000:\n---\na: !e!a%zz 1\n",
			want:  []bool{true},
		},
		"tag shorthand with a bracket in a flow sequence": {
			input: "%TAG !e! tag:x,2000:\n---\n[!e!a[b]\n",
			want:  []bool{true},
		},
		"tag shorthand with a rune that is not a URI character": {
			input: "a: !café 1\n",
			want:  []bool{true},
		},
		"secondary tag handle with a less-than sign in its suffix": {
			input: "a: !!a<b 1\n",
			want:  []bool{true},
		},
		"tag shorthand with a percent sign without hex digits": {
			input: "a: !a%zz 1\n",
			want:  []bool{true},
		},
		"tag shorthand with a percent sign and one hex digit": {
			input: "a: !a%4 1\n",
			want:  []bool{true},
		},
		"tag shorthand with a bracket in block context": {
			input: "a: !a[b 1\n",
			want:  []bool{true},
		},
		"secondary tag handle without a suffix": {
			input: "a: !! 1\n",
			want:  []bool{true},
		},
		"tag directive with a prefix that holds a greater-than sign": {
			input: "%TAG !e! tag:a>b:\n---\na: !e!x 1\n",
			want:  []bool{true},
		},
		"tag directive with a prefix that holds a percent sign without hex digits": {
			input: "%TAG !e! tag:x%zz:\n---\na: !e!x 1\n",
			want:  []bool{true},
		},
		"tag directive with a prefix that holds a rune that is not a URI character": {
			input: "%TAG !e! tag:café:\n---\na: !e!x 1\n",
			want:  []bool{true},
		},
		"tag directive with a local prefix that holds a less-than sign": {
			input: "%TAG !e! !a<b\n---\na: !e!x 1\n",
			want:  []bool{true},
		},
		"tag directive with a double-quoted prefix": {
			input: "%TAG !e! \"tag:x:\"\n---\na: !e!x 1\n",
			want:  []bool{true},
		},
		"tag directive with a single-quoted prefix": {
			input: "%TAG !e! 'tag:x:'\n---\na: !e!x 1\n",
			want:  []bool{true},
		},
		"unknown version after an unknown directive that ends with a pipe": {
			// Go-yaml reads the %YAML directive as the text of a block
			// scalar.
			input: "%FOO |\n%YAML 9.9\n---\na: 1\n",
			want:  []bool{true},
		},
		"empty verbatim tag": {
			input: "a: !<> b\n",
			want:  []bool{true},
		},
		"verbatim tag with text after its closing bracket": {
			input: "a: !<a>x b\n",
			want:  []bool{true},
		},
		"verbatim tag without its closing bracket in a flow sequence": {
			input: "[!<a b]\n",
			want:  []bool{true},
		},
		"verbatim tag with text after its closing bracket in a flow sequence": {
			input: "[!<a>x, y]\n",
			want:  []bool{true},
		},
		"verbatim tag that a bracket cuts in a flow sequence": {
			input: "[!<a] b]\n",
			want:  []bool{true},
		},
		"verbatim tag that a comma cuts in a flow sequence": {
			input: "[!<a, b]\n",
			want:  []bool{true},
		},
		"verbatim tag with a comma and text after its closing bracket in a flow sequence": {
			input: "[!<a,b>x, y]\n",
			want:  []bool{true},
		},
		"verbatim tag without its closing bracket before a line break": {
			input: "a: !<a\n",
			want:  []bool{true},
		},
		"verbatim tag with two closing brackets": {
			input: "a: !<a>> b\n",
			want:  []bool{true},
		},
		"verbatim tag with an opening bracket": {
			input: "a: !<a<b> c\n",
			want:  []bool{true},
		},
		"verbatim tag with a bad escape": {
			input: "a: !<a%zz> b\n",
			want:  []bool{true},
		},
		"verbatim tag that a tab cuts": {
			input: "a: !<a\tb> c\n",
			want:  []bool{true},
		},
		"verbatim tag with a comment marker after its closing bracket": {
			input: "a: !<a>#c\n",
			want:  []bool{true},
		},
		"verbatim tag with a colon after its closing bracket": {
			input: "!<a>: b\n",
			want:  []bool{true},
		},
		"verbatim tag with a colon after its closing bracket in a flow mapping": {
			input: "{!<a>: b}\n",
			want:  []bool{true},
		},
		"verbatim tags that name neither a local tag nor a URI": {
			input: "- !<!> foo\n- !<$:?> bar\n",
			want:  []bool{true},
		},
		"verbatim tag without a scheme": {
			input: "- !<$:?> bar\n",
			want:  []bool{true},
		},
		"verbatim tag without a colon": {
			input: "a: !<a> b\n",
			want:  []bool{true},
		},
		"verbatim tag with a digit before its colon": {
			input: "a: !<1a:x> b\n",
			want:  []bool{true},
		},
		"verbatim tag with a colon first": {
			input: "a: !<:d> b\n",
			want:  []bool{true},
		},
		"verbatim tag that starts with an asterisk and holds a comma in a flow sequence": {
			input: "v: [!<*a,b> foo]\n",
			want:  []bool{true},
		},
		"verbatim non-specific tag in a flow sequence": {
			input: "[!<!>]\n",
			want:  []bool{true},
		},
		"verbatim non-specific tag on an implicit key": {
			input: "!<!> a: b\n",
			want:  []bool{true},
		},
		"tag directive with a prefix without a scheme": {
			input: "%TAG !e! foo/\n---\na: !e!x 1\n",
			want:  []bool{true},
		},
		"tag directive with a prefix that starts with a symbol": {
			input: "%TAG !e! $:\n---\na: !e!? 1\n",
			want:  []bool{true},
		},
		"tag directive of the primary handle with a prefix without a scheme": {
			input: "%TAG ! foo/\n---\na: !x 1\n",
			want:  []bool{true},
		},
		"tag directive with a prefix that starts with a digit": {
			input: "%TAG !e! 1a:\n---\na: !e!x 1\n",
			want:  []bool{true},
		},
		"unclosed flow sequence": {
			input: "a: [1\n",
			want:  []bool{true},
		},
		"duplicate key": {
			input: stringtest.LinesLF("a: 1", "a: 2"),
			want:  []bool{true},
		},
		"scalar at the column of the key below an anchor": {
			input: "a: &x\nfoo\n",
			want:  []bool{true},
		},
		"scalar at the column of the key below a tag": {
			input: "a: !t\nfoo\n",
			want:  []bool{true},
		},
		"flow sequence at the column of the key below a sequence tag and an anchor": {
			input: "a: !!seq &x\n[x]\n",
			want:  []bool{true},
		},
		"block sequence at the column of the key below an anchor": {
			input: "a: &x\n- b\n",
			want:  []bool{false},
		},
		"duplicate key the source allows": {
			input: stringtest.LinesLF("a: 1", "a: 2"),
			opts:  []niceyaml.SourceOption{niceyaml.WithAllowDuplicateKeys(true)},
			want:  []bool{false},
		},
		"tab indents a key": {
			input: stringtest.LinesLF(
				"a:",
				"\tb: 1",
			),
			want: []bool{true},
		},
		"tab indents a merge key": {
			input: "\t<<: {q: 1}\n",
			want:  []bool{true},
		},
		"tab indents a merge key after a sequence entry": {
			input: "-\t<<: {q: 1}\n",
			want:  []bool{true},
		},
		"tab indents a key after a document header": {
			input: "---\n\tb: 2\n",
			want:  []bool{true},
		},
		"tab indents a key after a blank line": {
			input: "\n\tb: 2\n",
			want:  []bool{true},
		},
		"tab indents an entry after a document header": {
			input: "---\n\t- 1\n",
			want:  []bool{true},
		},
		"space and a tab indent a key": {
			input: "a:\n \tb: 1\n",
			want:  []bool{true},
		},
		"two spaces and a tab indent a key": {
			input: "  \tb: 1\n",
			want:  []bool{true},
		},
		"two spaces and a tab indent a key after a document header": {
			input: "---\n  \tb: 2\n",
			want:  []bool{true},
		},
		"two spaces and a tab indent a key in a block mapping": {
			input: "a:\n  \tb: 1\n",
			want:  []bool{true},
		},
		"three spaces and a tab indent a key in a block mapping": {
			input: "a:\n   \tb: 1\n",
			want:  []bool{true},
		},
		"two spaces and a tab indent a key after a sequence entry": {
			input: "-  \tb: 1\n",
			want:  []bool{true},
		},
		"two spaces and a tab indent a key after an explicit key indicator": {
			input: "?  \tb: 1\n",
			want:  []bool{true},
		},
		"two spaces and a tab indent a key after a nested sequence entry": {
			input: "a:\n  -  \tb: 1\n",
			want:  []bool{true},
		},
		"two spaces and a tab indent a key after a mapping value": {
			input: "? a\n:  \tb: 1\n",
			want:  []bool{true},
		},
		"two spaces and a tab indent a key after a comment line": {
			input: "  # c\n  \tb: 1\n",
			want:  []bool{true},
		},
		"two spaces and a tab before a key on a value line": {
			input: "a:  \tb: 1\n",
			want:  []bool{true},
		},
		"two spaces and a tab before a key on a value line in a sequence entry": {
			input: "- a:  \tb: 1\n",
			want:  []bool{true},
		},
		"two spaces and a tab before a key on a document header line": {
			input: "---  \tb: 1\n",
			want:  []bool{true},
		},
		"two spaces and a tab indent an entry": {
			input: "  \t- 1\n",
			want:  []bool{true},
		},
		"two spaces and a tab indent an entry in a block mapping": {
			input: "a:\n  \t- 1\n",
			want:  []bool{true},
		},
		"two spaces and a tab indent an entry after a sequence entry": {
			input: "-  \t- 1\n",
			want:  []bool{true},
		},
		"two spaces and a tab before an entry in a flow sequence": {
			input: "[\n  \t- 1]\n",
			want:  []bool{true},
		},
		"two spaces and a tab before an entry on a value line": {
			input: "a:  \t- 1\n",
			want:  []bool{true},
		},
		"two spaces and a tab before an entry on a document header line": {
			input: "---  \t- 1\n",
			want:  []bool{true},
		},
		"two spaces and a tab indent an entry after an explicit key indicator": {
			input: "?  \t- 1\n",
			want:  []bool{true},
		},
		"two spaces and a tab indent an entry after a mapping value": {
			input: "? a\n:  \t- 1\n",
			want:  []bool{true},
		},
		"two spaces and a tab indent an empty entry": {
			input: "  \t-\n",
			want:  []bool{true},
		},
		"two spaces and a tab indent an empty entry after a sequence entry": {
			input: "-  \t-\n",
			want:  []bool{true},
		},
		"two spaces and a tab indent an explicit key": {
			input: "  \t?  b\n",
			want:  []bool{true},
		},
		"two spaces and a tab between a quoted key and its colon": {
			input: "\"a\"  \t: 1\n",
			want:  []bool{false},
		},
		"tab indents a key after an anchor": {
			input: "&x\n\ta: 1\n",
			want:  []bool{true},
		},
		"tab indents a key after a tag": {
			input: "!t\n\ta: 1\n",
			want:  []bool{true},
		},
		"tab indents a key after a comment that ends with a crlf": {
			input: "# c\r\n\ta: 1\n",
			want:  []bool{true},
		},
		"tab indents a double-quoted key": {
			input: "\t\"b\": 2\n",
			want:  []bool{true},
		},
		"tab indents a single-quoted key": {
			input: "\t'b': 2\n",
			want:  []bool{true},
		},
		"tab indents a quoted key after a document header": {
			input: "---\n\t\"b\": 2\n",
			want:  []bool{true},
		},
		"space and a tab indent a quoted key": {
			input: " \t\"b\": 2\n",
			want:  []bool{true},
		},
		"tab indents a quoted key after a sequence entry": {
			input: "- \t\"b\": 2\n",
			want:  []bool{true},
		},
		"tab indents a quoted key after a nested sequence entry": {
			input: "a:\n  - \t\"b\": 1\n",
			want:  []bool{true},
		},
		"tab indents a quoted key after an explicit key indicator": {
			input: "?\t\"b\": 2\n",
			want:  []bool{true},
		},
		"tab indents a tagged key": {
			input: "\t!t b: 2\n",
			want:  []bool{true},
		},
		"tab indents an anchored key": {
			input: "\t&x b: 2\n",
			want:  []bool{true},
		},
		"tab indents an anchored quoted key": {
			input: "\t&x \"b\": 2\n",
			want:  []bool{true},
		},
		"tab indents a tagged quoted key": {
			input: "\t!t \"b\": 2\n",
			want:  []bool{true},
		},
		"tab indents an alias key": {
			input: "\t*x : 2\n",
			want:  []bool{true},
		},
		"tab indents a quoted key after a blank line": {
			input: "\n\t\"b\": 2\n",
			want:  []bool{true},
		},
		"tab indents a quoted key after a comment": {
			input: "# c\n\t\"b\": 2\n",
			want:  []bool{true},
		},
		"tab indents a quoted key after a tag": {
			input: "!t\n\t\"b\": 2\n",
			want:  []bool{true},
		},
		"tab indents a quoted key after a comment that ends with a crlf": {
			input: "# c\r\n\t\"b\": 2\n",
			want:  []bool{true},
		},
		"tab indents a quoted key after an anchor": {
			input: "&x\n\t\"b\": 2\n",
			want:  []bool{true},
		},
		"tab indents an alias key after an anchor": {
			input: "&x\n\t*y : 1\n",
			want:  []bool{true},
		},
		"space and a tab indent a quoted key in a block mapping": {
			input: "a:\n \t\"b\": 1\n",
			want:  []bool{true},
		},
		"tab indents an empty key with a null tag": {
			input: "\t!!null : a\n",
			want:  []bool{true},
		},
		"tab indents an empty key with a str tag": {
			input: "\t!!str : a\n",
			want:  []bool{true},
		},
		"tab indents an empty tagged key after a sequence entry": {
			input: "- \t!!null : a\n",
			want:  []bool{true},
		},
		"tab indents an empty tagged key after a document header": {
			input: "---\n\t!!null : a\n",
			want:  []bool{true},
		},
		"tab indents an empty key with a local tag": {
			input: "\t!t : 1\n",
			want:  []bool{true},
		},
		"tab indents an empty anchored key": {
			input: "\t&x : 1\n",
			want:  []bool{true},
		},
		"tab indents a quoted key after a mapping value": {
			input: "? a\n: \t\"b\": 1\n",
			want:  []bool{true},
		},
		"tab indents a tagged key after a sequence entry": {
			input: "- \t!t b: 1\n",
			want:  []bool{true},
		},
		"tab indents a quoted key without a value": {
			input: "\t\"b\":\n",
			want:  []bool{true},
		},
		"tab indents a tagged and anchored quoted key": {
			input: "\t!t &x \"b\": 1\n",
			want:  []bool{true},
		},
		"tab indents an anchored and tagged quoted key": {
			input: "\t&x !t \"b\": 1\n",
			want:  []bool{true},
		},
		"two spaces and a tab indent a quoted key": {
			input: "  \t\"b\": 2\n",
			want:  []bool{true},
		},
		"two spaces and a tab indent a quoted key in a block mapping": {
			input: "a:\n  \t\"b\": 1\n",
			want:  []bool{true},
		},
		"two spaces and a tab indent a tagged key": {
			input: "  \t!t b: 1\n",
			want:  []bool{true},
		},
		"two spaces and a tab indent an anchored key": {
			input: "  \t&x b: 1\n",
			want:  []bool{true},
		},
		"two spaces and a tab indent an alias key": {
			input: "  \t*x : 1\n",
			want:  []bool{true},
		},
		"two spaces and a tab indent an empty tagged key": {
			input: "  \t!!null : a\n",
			want:  []bool{true},
		},
		"two spaces and a tab indent a tagged key after a sequence entry": {
			input: "-  \t!t b: 1\n",
			want:  []bool{true},
		},
		"two spaces and a tab indent a quoted key after a sequence entry": {
			input: "-  \t\"b\": 1\n",
			want:  []bool{true},
		},
		"tab indents a quoted root scalar": {
			input: "\t\"b\"\n",
			want:  []bool{false},
		},
		"tab separates a quoted key in a flow mapping": {
			input: "{\n\t\"b\": 2}\n",
			want:  []bool{false},
		},
		"tab separates a quoted key in a flow sequence": {
			input: "[\n\t\"b\": 2]\n",
			want:  []bool{false},
		},
		"tab separates an anchor and a quoted key": {
			input: "&x \t\"b\": 2\n",
			want:  []bool{false},
		},
		"tab separates an anchor and a key": {
			input: "&x\tb: 2\n",
			want:  []bool{false},
		},
		"tab separates a tag and a key": {
			input: "!t \tb: 2\n",
			want:  []bool{false},
		},
		"tab indents an anchor on the line above a key": {
			input: "\t&x\nb: 1\n",
			want:  []bool{false},
		},
		"tab indents a tag on the line above a quoted key": {
			input: "\t!t\n\"b\": 1\n",
			want:  []bool{false},
		},
		"tab separates a quoted explicit key": {
			input: "? \t\"b\"\n: 1\n",
			want:  []bool{false},
		},
		"tab separates an alias explicit key after a sequence entry": {
			input: "- &x a\n- ? \t*x\n  : 1\n",
			want:  []bool{false},
		},
		"tab indents a flow sequence key": {
			input: "\t[a]: 1\n",
			want:  []bool{true},
		},
		"tab indents a flow mapping key": {
			input: "\t{a: b}: 1\n",
			want:  []bool{true},
		},
		"tab indents a flow sequence key after a sequence entry": {
			input: "- \t[a]: 1\n",
			want:  []bool{true},
		},
		"tab indents a flow mapping key after a document header": {
			input: "---\n\t{a: b}: 1\n",
			want:  []bool{true},
		},
		"space and a tab indent a flow sequence key in a block mapping": {
			input: "a:\n \t[b]: 1\n",
			want:  []bool{true},
		},
		"tab indents a tagged flow sequence key": {
			input: "\t!t [a]: 1\n",
			want:  []bool{true},
		},
		"tab indents a nested flow collection key": {
			input: "\t[[a], {b: c}]: 1\n",
			want:  []bool{true},
		},
		"tab separates the items of a flow sequence key": {
			input: "[\ta]: 1\n",
			want:  []bool{false},
		},
		"tab separates a flow sequence key in a flow sequence": {
			input: "[\n\t[a]: 1]\n",
			want:  []bool{false},
		},
		"tab separates a tag and a flow sequence key": {
			input: "!t \t[a]: 1\n",
			want:  []bool{false},
		},
		"tab indents an explicit key": {
			input: "\t? a\n: 1\n",
			want:  []bool{true},
		},
		"space and a tab indent an explicit key": {
			input: " \t? b\n: 1\n",
			want:  []bool{true},
		},
		"tab indents an explicit key after a document header": {
			input: "---\n\t? a\n: 1\n",
			want:  []bool{true},
		},
		"tab indents an explicit key after a tag": {
			input: "!t\n\t? a\n: 1\n",
			want:  []bool{true},
		},
		"tab indents an explicit key after a comment that ends with a crlf": {
			input: "# c\r\n\t? a\n: 1\n",
			want:  []bool{true},
		},
		"tab indents an explicit key after a blank line": {
			input: "\n\t? a\n: 1\n",
			want:  []bool{true},
		},
		"space and a tab indent an explicit key in a block mapping": {
			input: "a:\n \t? b\n : 1\n",
			want:  []bool{true},
		},
		"tab indents an explicit key after a sequence entry and a space": {
			input: "- \t? a\n  : 1\n",
			want:  []bool{true},
		},
		"tab indents an explicit key after a sequence entry": {
			input: "-\t? a\n  : 1\n",
			want:  []bool{true},
		},
		"tab indents an explicit key after a mapping value": {
			input: "? a\n:\t? b\n",
			want:  []bool{true},
		},
		"tab indents an explicit key after a mapping value and a space": {
			input: "? a\n: \t? b\n",
			want:  []bool{true},
		},
		"tab indents an explicit key after a nested sequence entry": {
			input: "x:\n- \t? a\n",
			want:  []bool{true},
		},
		"tab separates an explicit key in a flow mapping": {
			input: "{\t? a : 1}\n",
			want:  []bool{false},
		},
		"tab separates an explicit key in a flow sequence": {
			input: "[ \t? a]\n",
			want:  []bool{false},
		},
		"tab separates an explicit key after a flow sequence entry": {
			input: "[1, \t? a]\n",
			want:  []bool{false},
		},
		"tab indents a key of the second document": {
			input: "a: 1\n---\n\tb: 2\n",
			want:  []bool{false, true},
		},
		"blank line with more spaces than a content rune that ends the text": {
			input: "a: |\n    \n  x",
			want:  []bool{true},
		},
		"unknown escape": {
			input: `a: "\q"` + "\n",
			want:  []bool{true},
		},
		"second of three documents": {
			input: stringtest.LinesLF(
				"a: 1",
				"---",
				"b: [",
				"---",
				"c: 3",
			),
			want: []bool{false, true, false},
		},
		"first and third of three documents": {
			input: stringtest.LinesLF(
				"a: [",
				"---",
				"b: 2",
				"---",
				"c: @x",
			),
			want: []bool{true, false, true},
		},
		// YAML puts a line break between the tag of a block sequence and
		// its first "-". The go-yaml parser takes the "-" on the line of
		// the tag, and the Source refuses it.
		"sequence entry on the line of a tag": {
			input: stringtest.LinesLF("a: !t - 1", "b: 1"),
			want:  []bool{true},
		},
		"sequence entry on the line of a tag in the second document": {
			input: stringtest.LinesLF("a: 1", "---", "- !t - 1", "---", "c: 3"),
			want:  []bool{false, true, false},
		},
		"sequence entry on the line below a tag": {
			input: stringtest.LinesLF("a: !t", "  - 1", "b: 1"),
			want:  []bool{false},
		},
		// A flow collection does not hold a block sequence. The go-yaml
		// parser reads the "-" as the start of one, and the Source refuses
		// it.
		"sequence entry in a flow sequence": {
			input: "[- 1]\n",
			want:  []bool{true},
		},
		"sequence entry in a flow mapping": {
			input: "{a: - 1}\n",
			want:  []bool{true},
		},
		"sequence entry in a flow sequence in the second document": {
			input: stringtest.LinesLF("a: 1", "---", "b: [c, - d]", "---", "e: 3"),
			want:  []bool{false, true, false},
		},
		// A flow mapping holds an entry before its first ",", as a flow
		// sequence does.
		"comma before the first entry of a flow mapping": {
			input: "{, a: 1}\n",
			want:  []bool{true},
		},
		"comma without an entry in a flow mapping": {
			input: "{,}\n",
			want:  []bool{true},
		},
		"comma before the first entry of a flow sequence": {
			input: "[,]\n",
			want:  []bool{true},
		},
		"comma after the last entry of a flow mapping": {
			input: "{a: 1,}\n",
			want:  []bool{false},
		},
		"comma after a secondary tag without content in a flow mapping": {
			input: "{!!str , a: b}\n",
			want:  []bool{false},
		},
		// Three dots are a document end marker only before a blank, a line
		// break, or the end of the text. Before another rune they start a
		// plain scalar, and the text after a marker on its line is
		// refused.
		"three dots before a rune of a plain scalar": {
			input: "...x\n",
			want:  []bool{false},
		},
		"scalar after a document end marker on its line": {
			input: "... x\n",
			want:  []bool{true},
		},
		// YAML does not let an alias carry a tag or an anchor, and it
		// gives a node one tag at most. So the tag and the anchor of an
		// explicit key cannot stand above an alias or a second tag.
		"tag and anchor of an explicit key above an alias in a flow sequence": {
			input: stringtest.LinesLF("[&y b, ? !t &x", " *y]"),
			want:  []bool{true},
		},
		"tag and anchor of an explicit key above an alias in a flow mapping": {
			input: stringtest.LinesLF("{a: &y b, ? !t &x", " *y}"),
			want:  []bool{true},
		},
		"tag and anchor of an explicit key above a tagged alias": {
			input: stringtest.LinesLF("[&y b, ? !t &x", " !u *y]"),
			want:  []bool{true},
		},
		"anchor and tag of an explicit key above a tagged alias": {
			input: stringtest.LinesLF("{a: &y b, ? &x", " !t !u *y}"),
			want:  []bool{true},
		},
		"two tags and an anchor of an explicit key above an alias": {
			input: stringtest.LinesLF("{a: &y b, ? !t !u &x", " *y}"),
			want:  []bool{true},
		},
		// In a flow collection, a tag that follows a tag gives one node
		// two tags, also across a line break or a comment line.
		"tag of an explicit key above a second tag in a flow sequence": {
			input: stringtest.LinesLF("[? !t", " !u a]"),
			want:  []bool{true},
		},
		"tag of an explicit key above a comment and a second tag": {
			input: stringtest.LinesLF("[? !t", " # c", " !u a]"),
			want:  []bool{true},
		},
		"two tags of an explicit key on one line": {
			input: "[? !t !u a]\n",
			want:  []bool{true},
		},
		"tag of an explicit key above a second tag in a flow mapping": {
			input: stringtest.LinesLF("{? !t", " !u a}"),
			want:  []bool{true},
		},
		"tag above a second tag in a flow sequence": {
			input: stringtest.LinesLF("[!t", " !u a]"),
			want:  []bool{true},
		},
		"tag above a second tag in a flow sequence of a block mapping": {
			input: stringtest.LinesLF("k: [!t", "  !u a]"),
			want:  []bool{true},
		},
		// Outside a flow collection, a tag that follows a tag gives one
		// node two tags too, unless the second tag tags the first key of a
		// block mapping on a later line. An anchor can stand between the
		// tags.
		"tag of a value above a second tag in a block mapping": {
			input: stringtest.LinesLF("a: !t", "  !u b"),
			want:  []bool{true},
		},
		"tag of a value above a comment and a second tag": {
			input: stringtest.LinesLF("a: !t", "  # c", "  !u b"),
			want:  []bool{true},
		},
		"tag of an entry above a second tag in a block sequence": {
			input: stringtest.LinesLF("- !t", "  !u b"),
			want:  []bool{true},
		},
		"tag and anchor of a value above a second tag": {
			input: stringtest.LinesLF("a: !t &x", "  !u b"),
			want:  []bool{true},
		},
		"tag above a tagged key in a block mapping": {
			input: stringtest.LinesLF("!t", "!u a: b"),
			want:  []bool{false},
		},
		"tag of a value above a tagged key of a nested block mapping": {
			input: stringtest.LinesLF("a: !t", "  !u b: c"),
			want:  []bool{false},
		},
		"tag and anchor of a value above a tagged key": {
			input: stringtest.LinesLF("a: !t &x", "  !u b: c"),
			want:  []bool{false},
		},
		// YAML folds a line that starts with a "-" into the plain scalar
		// above it in a flow collection. The go-yaml lexer cuts the "-"
		// out of the scalar, but the Source reads the line as YAML does.
		"plain scalar on two lines of an explicit key in a flow mapping": {
			input: stringtest.LinesLF("{? a", " - b}"),
			want:  []bool{false},
		},
		"plain scalar on two lines of a value in a flow mapping": {
			input: stringtest.LinesLF("{a: b", " - c}"),
			want:  []bool{false},
		},
		// A ":" on the last line of the node of a block explicit key that
		// spans lines starts an implicit key inside the node. YAML limits
		// an implicit key to one line.
		"colon on the last line of a plain explicit key": {
			input: "? a\n  b: 1\n",
			want:  []bool{true},
		},
		"colon on the last line of a tagged explicit key": {
			input: "? !t a\n  b: 1\n",
			want:  []bool{true},
		},
		"colon on the last line of a double-quoted explicit key": {
			input: "? \"a\n  b\": 1\n",
			want:  []bool{true},
		},
		"colon below the last line of an explicit key": {
			input: "? a\n  b\n: 1\n",
			want:  []bool{false},
		},
		// YAML ends a plain value at a ":" that a blank or a flow
		// indicator follows, so a comma must come between the two entries.
		// The go-yaml lexer reads the ":" into the value.
		"key on the line of a value in a flow mapping": {
			input: "{a: b c: d}\n",
			want:  []bool{true},
		},
		"key on the line of a value in a nested flow mapping": {
			input: "{a: {b: c d: e}}\n",
			want:  []bool{true},
		},
		"key with a tab on the line of a value in a flow mapping": {
			input: "{a: b c:\td}\n",
			want:  []bool{true},
		},
		"key without a value before a comma on the line of a value in a flow mapping": {
			input: "{a: b c:, x: y}\n",
			want:  []bool{true},
		},
		"key without a value before the end on the line of a value in a flow mapping": {
			input: "{a: b c:}\n",
			want:  []bool{true},
		},
		"spaced colon on the line of a value in a flow mapping": {
			input: "{a: b c : d}\n",
			want:  []bool{true},
		},
		"key before a comma on the line of a value in a flow mapping": {
			input: "{a: b c: d, e: f}\n",
			want:  []bool{true},
		},
		"key before a trailing comma on the line of a value in a flow mapping": {
			input: "{a: b c: d,}\n",
			want:  []bool{true},
		},
		"key of one word on the line of a value in a flow mapping": {
			input: "{a: b: c, d: e}\n",
			want:  []bool{true},
		},
		"key on the line of a value in a flow mapping in a flow sequence": {
			input: "[{a: b c: d, e: f}]\n",
			want:  []bool{true},
		},
		"key with a flow sequence value on the line of a value in a flow mapping": {
			input: "{a: b c: [d], e: f}\n",
			want:  []bool{true},
		},
		"colon before a flow sequence on the line of a value in a flow mapping": {
			input: "{a: b c:[d]}\n",
			want:  []bool{true},
		},
		"colon before a flow mapping on the line of a value in a flow mapping": {
			input: "{a: b c:{d}}\n",
			want:  []bool{true},
		},
		"colon before a flow sequence and a comma on the line of a value in a flow mapping": {
			input: "{a: b c:[d], e: f}\n",
			want:  []bool{true},
		},
		"empty key at the start of a value in a flow mapping": {
			input: "{a: : b}\n",
			want:  []bool{true},
		},
		// A tag or an anchor in front of the value does not change where
		// YAML ends it. The go-yaml lexer reads the ":" after a tag or an
		// anchor as an indicator, so its parser reads a nested mapping.
		"key on the line of a tagged value in a flow mapping": {
			input: "{a: !t b c: d, e: f}\n",
			want:  []bool{true},
		},
		"key on the line of an anchored value in a flow mapping": {
			input: "{a: &x b c: d, e: f}\n",
			want:  []bool{true},
		},
		"key on the line of a tagged and anchored value in a flow mapping": {
			input: "{a: !t &x b c: d, e: f}\n",
			want:  []bool{true},
		},
		"key without a value before a comma on the line of a tagged value in a flow mapping": {
			input: "{a: !t b c:, e: f}\n",
			want:  []bool{true},
		},
		// YAML reads a ":" before a "," or a "]" as an indicator, so the
		// value of a single pair in a flow sequence cannot end with one.
		// The go-yaml lexer reads the ":" into the value.
		"colon before the end after a value of a single pair": {
			input: "[a: b:]\n",
			want:  []bool{true},
		},
		"colon before a comma after a value of a single pair": {
			input: "[a: b:, c]\n",
			want:  []bool{true},
		},
		"spaced colon after a value of a single pair": {
			input: "[a: b :]\n",
			want:  []bool{true},
		},
		"colon after a value of a pair with an explicit key": {
			input: "[? a: b:]\n",
			want:  []bool{true},
		},
		"colon after a tagged value of a single pair": {
			input: "[a: !t b:]\n",
			want:  []bool{true},
		},
		"colon after an anchored value of a single pair": {
			input: "[a: &x b:]\n",
			want:  []bool{true},
		},
		"colon after a value below a comment line of a single pair": {
			input: stringtest.LinesLF("[a: # c", " b:]"),
			want:  []bool{true},
		},
		"colon after a value of a single pair in a block mapping": {
			input: "x: [a: b:]\n",
			want:  []bool{true},
		},
		"colon after a value of a single pair in a flow mapping": {
			input: "{x: [a: b:]}\n",
			want:  []bool{true},
		},
		"colon after a tagged value of a single pair in a flow mapping": {
			input: "{x: [a: !t b:]}\n",
			want:  []bool{true},
		},
		// A plain value cannot start with a ":" that a "," or a "]"
		// follows, so such a ":" after the ":" of a pair ends an empty
		// value.
		"colon as the whole value of a single pair": {
			input: "[a: :]\n",
			want:  []bool{true},
		},
		"colon before a comma as the whole value of a single pair": {
			input: "[a: :, b]\n",
			want:  []bool{true},
		},
		"colon as the whole value of a pair with an explicit key": {
			input: "[? a: :]\n",
			want:  []bool{true},
		},
		"colon after a tag as the whole value of a single pair": {
			input: "[a: !t :]\n",
			want:  []bool{true},
		},
		"colon as the whole value of a single pair in a flow mapping": {
			input: "{x: [a: :]}\n",
			want:  []bool{true},
		},
		// YAML takes an implicit key of a flow sequence on one line only.
		// So a ":" below a quoted key cannot be the indicator of its
		// value. The go-yaml lexer reads such a ":" before a blank as an
		// indicator.
		"colon and a value below a quoted implicit key": {
			input: "['a'\n: b]\n",
			want:  []bool{true},
		},
		"colon before the end below a quoted implicit key": {
			input: "['a'\n:]\n",
			want:  []bool{true},
		},
		"colon before a comma below a double-quoted implicit key": {
			input: "[x, \"a\"\n :, c]\n",
			want:  []bool{true},
		},
		"colon and a value below a blank line below a quoted implicit key": {
			input: "['a'\n\n: b]\n",
			want:  []bool{true},
		},
		"colon and a value below a comment after a quoted implicit key": {
			input: stringtest.LinesLF("['a' # c", ": b]"),
			want:  []bool{true},
		},
		"colon and a value below an anchored quoted implicit key": {
			input: "[&x 'a'\n: b]\n",
			want:  []bool{true},
		},
		"colon and a value below a quoted implicit key in a block mapping": {
			input: "x: ['a'\n  : b]\n",
			want:  []bool{true},
		},
		// A quoted implicit key that spans lines breaks the same rule.
		"colon and a value after a quoted implicit key over two lines": {
			input: "['a\n b': c]\n",
			want:  []bool{true},
		},
		"colon before a comma after a quoted implicit key over two lines": {
			input: "['a\n b':, c]\n",
			want:  []bool{true},
		},
		"colon and a value after a double-quoted implicit key over two lines": {
			input: "[\"a\\\n b\": c]\n",
			want:  []bool{true},
		},
		// An alias implicit key and its ":" stand on one line too.
		"colon and a value below an alias implicit key": {
			input: "[&x a, *x\n: b]\n",
			want:  []bool{true},
		},
		"colon and a value below an alias implicit key on its own line": {
			input: "[&x a,\n*x\n: b]\n",
			want:  []bool{true},
		},
		"colon before the end below an alias implicit key": {
			input: "[&x a, *x\n:]\n",
			want:  []bool{true},
		},
		"colon before a comma below an alias implicit key": {
			input: "[&x a, *x\n:, c]\n",
			want:  []bool{true},
		},
		"colon and a value below a comment after an alias implicit key": {
			input: stringtest.LinesLF("[&x a, *x # c", ": b]"),
			want:  []bool{true},
		},
		"colon and a value below an alias implicit key in a block mapping": {
			input: "x: [&x a, *x\n  : b]\n",
			want:  []bool{true},
		},
		"colon and a value after an alias implicit key on one line": {
			input: "[&x a, *x : b]\n",
			want:  []bool{false},
		},
		"colon and a value below an alias explicit key": {
			input: "[&x a, ? *x\n: b]\n",
			want:  []bool{false},
		},
		"colon and a value below an alias key of a flow mapping": {
			input: "{&x a: 1, *x\n: b}\n",
			want:  []bool{false},
		},
		// An explicit key and a key of a flow mapping can stand on a line
		// above their ":".
		"colon and a value below a quoted explicit key": {
			input: "[? 'a'\n: b]\n",
			want:  []bool{false},
		},
		"colon and a value below a quoted key of a flow mapping": {
			input: "{'a'\n: b}\n",
			want:  []bool{false},
		},
		"colon and a value below a quoted key of a flow mapping in a flow sequence": {
			input: "[{'a'\n: b}]\n",
			want:  []bool{false},
		},
		"colon and a value below a plain key of a flow mapping": {
			input: "{a\n: b}\n",
			want:  []bool{false},
		},
		"colon and a value below a plain key of a flow mapping in a flow sequence": {
			input: "[{a\n: b}]\n",
			want:  []bool{false},
		},
		"colon and a value below a plain key in a flow sequence in a flow mapping": {
			input: "{x: [a\n: b]}\n",
			want:  []bool{true},
		},
		// The tags and anchors of an implicit key of a flow sequence stand
		// on the line of the key too.
		"quoted implicit key below its anchor": {
			input: "[&x\n'a': b]\n",
			want:  []bool{true},
		},
		"quoted implicit key below its tag": {
			input: "[!t\n'a': b]\n",
			want:  []bool{true},
		},
		"quoted implicit key and its anchor below its tag": {
			input: "[!t\n&x 'a': b]\n",
			want:  []bool{true},
		},
		"quoted implicit key below its tag and anchor": {
			input: "[!t &x\n'a': b]\n",
			want:  []bool{true},
		},
		"quoted implicit key below a comment after its anchor": {
			input: stringtest.LinesLF("[&x # c", "'a': b]"),
			want:  []bool{true},
		},
		"quoted implicit key before text below its anchor": {
			input: "[&x\n'a':b]\n",
			want:  []bool{true},
		},
		"double-quoted implicit key below its anchor after a comma": {
			input: "[x, &x\n\"a\": b]\n",
			want:  []bool{true},
		},
		"anchored quoted implicit key below the start of a flow sequence": {
			input: "[\n&x 'a': b]\n",
			want:  []bool{false},
		},
		"anchored quoted implicit key below a comment": {
			input: stringtest.LinesLF("[ # c", "&x 'a': b]"),
			want:  []bool{false},
		},
		"quoted explicit key below its anchor": {
			input: "[? &x\n'a': b]\n",
			want:  []bool{false},
		},
		"quoted entry below its anchor": {
			input: "[&x\n'a', b]\n",
			want:  []bool{false},
		},
		"plain implicit key below its anchor": {
			input: "[&x\na: b]\n",
			want:  []bool{true},
		},
		"plain implicit key below its tag": {
			input: "[!t\na: b]\n",
			want:  []bool{true},
		},
		"plain implicit key and its anchor below its tag": {
			input: "[!t\n&x a: b]\n",
			want:  []bool{true},
		},
		"plain implicit key below its tag and anchor": {
			input: "[!t &x\na: b]\n",
			want:  []bool{true},
		},
		"plain implicit key below a comment after its anchor": {
			input: stringtest.LinesLF("[&x # c", "a: b]"),
			want:  []bool{true},
		},
		"plain implicit key below its anchor after a comma": {
			input: "[x, &x\na: b]\n",
			want:  []bool{true},
		},
		"plain implicit key below its anchor before the end": {
			input: "[&x\na:]\n",
			want:  []bool{true},
		},
		"plain implicit key below its anchor in a flow mapping": {
			input: "{x: [&x\na: b]}\n",
			want:  []bool{true},
		},
		"plain implicit key below its anchor in a block mapping": {
			input: "x: [&x\n  a: b]\n",
			want:  []bool{true},
		},
		"plain implicit key of two words below its anchor": {
			input: "[&x\n a b: c]\n",
			want:  []bool{true},
		},
		"anchored plain implicit key below the start of a flow sequence": {
			input: "[\n&x a: b]\n",
			want:  []bool{false},
		},
		"anchored plain implicit key below a comment": {
			input: stringtest.LinesLF("[ # c", "&x a: b]"),
			want:  []bool{false},
		},
		"plain explicit key below its anchor": {
			input: "[? &x\na: b]\n",
			want:  []bool{false},
		},
		"plain entry below its anchor": {
			input: "[&x\na, b]\n",
			want:  []bool{false},
		},
		"plain entry with a colon below its anchor": {
			input: "[&x\na:b]\n",
			want:  []bool{false},
		},
		"anchored plain implicit key above its colon": {
			input: "[&x a\n: b]\n",
			want:  []bool{true},
		},
		"tagged plain implicit key above its colon": {
			input: "[!t a\n: b]\n",
			want:  []bool{true},
		},
		"tagged and anchored plain implicit key above its colon": {
			input: "[!t &x a\n: b]\n",
			want:  []bool{true},
		},
		"anchored plain implicit key with a comment above its colon": {
			input: stringtest.LinesLF("[&x a # c", ": b]"),
			want:  []bool{true},
		},
		"anchored plain implicit key above a comment line and its colon": {
			input: stringtest.LinesLF("[&x a", "# c", ": b]"),
			want:  []bool{true},
		},
		"anchored plain implicit key above its colon after a comma": {
			input: "[x, &x a\n: b]\n",
			want:  []bool{true},
		},
		"anchored plain implicit key above its colon before the end": {
			input: "[&x a\n:]\n",
			want:  []bool{true},
		},
		"anchored plain implicit key above its colon in a block mapping": {
			input: "x: [&x a\n  : b]\n",
			want:  []bool{true},
		},
		"indented colon below an anchored plain implicit key": {
			input: "[&x a\n  : b]\n",
			want:  []bool{true},
		},
		"colon before a comma below a tagged and anchored plain implicit key": {
			input: "[x, !t &x a\n:, c]\n",
			want:  []bool{true},
		},
		"colon below a tagged plain key after an alias in a nested flow sequence": {
			input: "[*y[!t a\n: ]\n",
			want:  []bool{true},
		},
		"anchored plain implicit key on the line of its colon": {
			input: "[&x a : b]\n",
			want:  []bool{false},
		},
		"anchored plain explicit key above its colon": {
			input: "[? &x a\n: b]\n",
			want:  []bool{false},
		},
		"anchored plain implicit key of a flow mapping above its colon": {
			input: "[{&x a\n: b}]\n",
			want:  []bool{false},
		},
		"anchored plain entry above a colon before text": {
			input: "[&x a\n:b]\n",
			want:  []bool{false},
		},
		"integer implicit key above its colon": {
			input: "[1\n: b]\n",
			want:  []bool{true},
		},
		"boolean implicit key above its colon": {
			input: "[true\n: b]\n",
			want:  []bool{true},
		},
		"null implicit key above its colon": {
			input: "[~\n: b]\n",
			want:  []bool{true},
		},
		"float implicit key above its colon after a comma": {
			input: "[x, 1.5\n: b]\n",
			want:  []bool{true},
		},
		"integer implicit key with a comment above its colon": {
			input: stringtest.LinesLF("[1 # c", ": b]"),
			want:  []bool{true},
		},
		"integer implicit key above its colon before the end": {
			input: "[1\n:]\n",
			want:  []bool{true},
		},
		"integer implicit key on the line of its colon": {
			input: "[1 : b]\n",
			want:  []bool{false},
		},
		"integer explicit key above its colon": {
			input: "[? 1\n: b]\n",
			want:  []bool{false},
		},
		"integer implicit key of a flow mapping above its colon": {
			input: "[{1\n: b}]\n",
			want:  []bool{false},
		},
		"integer entry above a colon before text": {
			input: "[1\n:b]\n",
			want:  []bool{false},
		},
		// A ":" that text follows starts the plain value.
		"colon before text as the start of a value of a single pair": {
			input: "[a: :b]\n",
			want:  []bool{false},
		},
		// YAML keeps a ":" that text follows in the plain value.
		"colon before text in a value of a single pair": {
			input: "[a: b:c, d: e::f]\n",
			want:  []bool{false},
		},
		// YAML keeps a ":" that text follows in the plain value.
		"colon before text in a value of a flow mapping": {
			input: "{a: b c:d, e: 12:30}\n",
			want:  []bool{false},
		},
		// A "?" before a line break in a flow collection is an explicit
		// key indicator, so it cannot start a node where no key starts.
		// The go-yaml lexer reads it as a plain scalar.
		"question mark before a line break as a value in a flow mapping": {
			input: stringtest.LinesLF("{a: ?", "}"),
			want:  []bool{true},
		},
		"question mark before a crlf as a value in a flow mapping": {
			input: stringtest.LinesCRLF("{a: ?", "}"),
			want:  []bool{true},
		},
		"question mark before a line break as a value of a single pair": {
			input: stringtest.LinesLF("[a: ?", "]"),
			want:  []bool{true},
		},
		"question mark before a line break after an anchor in a flow sequence": {
			input: stringtest.LinesLF("[&a ?", "]"),
			want:  []bool{true},
		},
		"question mark before a line break after a tag in a flow sequence": {
			input: stringtest.LinesLF("[ !!str ?", "]"),
			want:  []bool{true},
		},
		// A block collection cannot start on the line of the properties of
		// its node. So a "?" after an anchor or a tag on its line cannot
		// start a key. The go-yaml lexer reads a "?" before a line break
		// as a plain scalar.
		"explicit key before a line break after an anchor in a pair value": {
			input: "a: &x ?\n",
			want:  []bool{true},
		},
		"explicit key before a line break after a tag in a pair value": {
			input: "a: !t ?\n",
			want:  []bool{true},
		},
		"explicit key before a line break after an anchor": {
			input: "&a ?\n",
			want:  []bool{true},
		},
		"explicit key before a line break after an anchor in a block sequence": {
			input: "- &a ?\n",
			want:  []bool{true},
		},
		"explicit key before a line break after an anchor on a document header": {
			input: "--- &a ?\n",
			want:  []bool{true},
		},
		"explicit key before a line break after a tag on a document header": {
			input: "--- !t ?\n",
			want:  []bool{true},
		},
		// The anchor after a collection tag remains after it, so the "?"
		// follows the anchor.
		"explicit key after a mapping tag and an anchor in a pair value": {
			input: "a: !!map &x ? b\n",
			want:  []bool{true},
		},
		"explicit key after a mapping tag and an anchor in a block sequence": {
			input: "- !!map &x ? b\n",
			want:  []bool{true},
		},
		// A pair in a flow collection cannot carry node properties before
		// its "?", on the line of the properties or on a later line.
		"explicit key below a tag in a flow sequence": {
			input: stringtest.LinesLF("[!t", " ? a : 1]"),
			want:  []bool{true},
		},
		"explicit key after an anchor in a flow sequence": {
			input: "[&x ? a : 1]\n",
			want:  []bool{true},
		},
		"explicit key below a mapping tag in a flow sequence": {
			input: stringtest.LinesLF("[!!map", " ? a : 1]"),
			want:  []bool{true},
		},
		"explicit key after a scalar tag and an anchor in a flow sequence": {
			input: "[!!str &x ? a : 1]\n",
			want:  []bool{true},
		},
		"question mark before a line break as a value in a nested flow mapping": {
			input: stringtest.LinesLF("x: {a: ?", "  }"),
			want:  []bool{true},
		},
		// A "?" before a line break in a block mapping is an explicit key
		// indicator too. So it cannot start the value of a pair on the
		// line of its key, as "a: ? B" cannot.
		"question mark before a line break as a value in a block mapping": {
			input: "a: ?\n",
			want:  []bool{true},
		},
		"question mark at the end of the text as a value in a block mapping": {
			input: "a: ?",
			want:  []bool{true},
		},
		"question mark before a line break as a value in a block sequence": {
			input: "- a: ?\n",
			want:  []bool{true},
		},
		"explicit key without a node as a value in a block mapping": {
			input: "a: ? \n",
			want:  []bool{true},
		},
		"explicit key without a node twice": {
			input: stringtest.LinesLF("? ", "? "),
			want:  []bool{true},
		},
		// No key starts on the line of a tag, so the "?" fails.
		"tagged explicit key without a node above a value": {
			input: stringtest.LinesLF("!t ? ", ": b"),
			want:  []bool{true},
		},
		"tagged explicit key without a node in a block sequence above a value": {
			input: stringtest.LinesLF("- !t ? ", ": b"),
			want:  []bool{true},
		},
		// No key starts on the line of a document header.
		"explicit key without a node on the line of a document header": {
			input: "--- ? \n",
			want:  []bool{true},
		},
		"question mark before a line break on the line of a document header": {
			input: "--- ?\n",
			want:  []bool{true},
		},
		// Control: an explicit key without a node parses.
		"explicit key without a node": {
			input: stringtest.LinesLF("? ", ": b"),
			want:  []bool{false},
		},
		// YAML reads each line of a flow collection past the indent of the
		// block node that holds the collection.
		"end of a flow sequence at the indent of its key": {
			input: stringtest.LinesLF("key: [a", "]"),
			want:  []bool{true},
		},
		"end of a flow mapping at the indent of its key": {
			input: stringtest.LinesLF("key: {a: b", "}"),
			want:  []bool{true},
		},
		"end of a flow sequence after a trailing comma at the indent of its key": {
			input: stringtest.LinesLF("key: [a,", "]"),
			want:  []bool{true},
		},
		"colon at the indent of the key of a flow mapping": {
			input: stringtest.LinesLF("key: {? a", ":}"),
			want:  []bool{true},
		},
		"entries after commas at the indent of the key of a flow sequence": {
			input: stringtest.LinesLF("flow: [a,", "b,", "c]"),
			want:  []bool{true},
		},
		"end of a flow sequence after a tab at the indent of its key": {
			input: stringtest.LinesLF("key: [a,", "\t]"),
			want:  []bool{true},
		},
		"end of a flow sequence at the indent of a nested key": {
			input: stringtest.LinesLF("a:", "  key: [b", "  ]"),
			want:  []bool{true},
		},
		"end of a flow sequence at the indent of its sequence entry": {
			input: stringtest.LinesLF("- [a", "]"),
			want:  []bool{true},
		},
		"end of a flow sequence at the indent of its key above another document": {
			input: stringtest.LinesLF("key: [a", "]", "---", "b: c"),
			want:  []bool{true, false},
		},
		"end of a flow sequence past the indent of its key": {
			input: stringtest.LinesLF("key: [a", " ]"),
			want:  []bool{false},
		},
		"end of a flow sequence past the indent of a nested key": {
			input: stringtest.LinesLF("a:", "  key: [b", "   ]"),
			want:  []bool{false},
		},
		"end of a flow sequence on the line below its key": {
			input: stringtest.LinesLF("key:", "  [a", " ]"),
			want:  []bool{false},
		},
		"end of a root flow sequence at the start of a line": {
			input: stringtest.LinesLF("[a", "]"),
			want:  []bool{false},
		},
		"comment line at the indent of the key of a flow sequence": {
			input: stringtest.LinesLF("key: [a,", "# c", " b]"),
			want:  []bool{false},
		},
		"double-quoted item with a line at the indent of the key of a flow sequence": {
			input: stringtest.LinesLF(`key: ["a`, `b", d]`),
			want:  []bool{true},
		},
		"single-quoted key with a line at the indent of the key of a flow mapping": {
			input: stringtest.LinesLF(`key: {'a`, `b': c}`),
			want:  []bool{true},
		},
		"double-quoted item with a line past the indent of the key of a flow sequence": {
			input: stringtest.LinesLF(`key: ["a`, ` b"`, ` , d]`),
			want:  []bool{false},
		},
		"double-quoted item of a root flow sequence with a line at the start": {
			input: stringtest.LinesLF(`["a`, `b"]`),
			want:  []bool{false},
		},
		// Outside a flow collection, YAML reads each line of a quoted
		// scalar past the indent of the block node that holds the scalar.
		"double-quoted value with a line at the indent of its key": {
			input: stringtest.LinesLF(`key: "a`, `b"`),
			want:  []bool{true},
		},
		"double-quoted value that closes at the indent of its key": {
			input: stringtest.LinesLF(`key: "a`, `"`),
			want:  []bool{true},
		},
		"single-quoted value with a line at the indent of its key": {
			input: stringtest.LinesLF("key: 'a", "b'"),
			want:  []bool{true},
		},
		"single-quoted value with a line at the indent of a nested key": {
			input: stringtest.LinesLF("a:", "  key: 'b", "  c'"),
			want:  []bool{true},
		},
		"double-quoted item with a line at the indent of its sequence entry": {
			input: stringtest.LinesLF(`- "a`, `b"`),
			want:  []bool{true},
		},
		"single-quoted value with a line at the indent of its key after a sequence entry": {
			input: stringtest.LinesLF("- key: 'a", "  b'"),
			want:  []bool{true},
		},
		"single-quoted value with a line at the indent of its key above another document": {
			input: stringtest.LinesLF("key: 'a", "b'", "---", "c: d"),
			want:  []bool{true, false},
		},
		"double-quoted value with a line past the indent of its key": {
			input: stringtest.LinesLF(`key: "a`, ` b"`),
			want:  []bool{false},
		},
		"single-quoted value with a line past the indent of its key after a sequence entry": {
			input: stringtest.LinesLF("- key: 'a", "   b'"),
			want:  []bool{false},
		},
		"double-quoted value below its key with a line right of the key": {
			input: stringtest.LinesLF("key:", `  "a`, ` b"`),
			want:  []bool{false},
		},
		"root double-quoted scalar with a line at the start": {
			input: stringtest.LinesLF(`"a`, `b"`),
			want:  []bool{false},
		},
		// A key without content starts at its tag, so a line right of the
		// tag passes the indent, as it does for a plain key.
		"double-quoted value of a tagged key without content with a line right of the tag": {
			input: stringtest.LinesLF("v:", `  !t : "a`, `   b"`, "  c: 3"),
			want:  []bool{false},
		},
		"single-quoted value of a tagged key without content with a line at the indent of the tag": {
			input: stringtest.LinesLF("v:", "  !t : 'a", "  b'", "  c: 3"),
			want:  []bool{true},
		},
		// YAML ends the value at the ":" of the key below it, so a comma
		// must come between the two entries.
		"key on the line below a value in a flow mapping": {
			input: stringtest.LinesLF("{a: b", " c: d}"),
			want:  []bool{true},
		},
		"key on the line below an anchored value in a flow mapping": {
			input: stringtest.LinesLF("{a: &x b", " c: d}"),
			want:  []bool{true},
		},
		"key on the line below a value below a comment line in a flow mapping": {
			input: stringtest.LinesLF("{a: # c", " b", " c: d}"),
			want:  []bool{true},
		},
		"key on the line below a value with a number anchor name in a flow mapping": {
			input: stringtest.LinesLF("{a: &1 b", " c: d}"),
			want:  []bool{true},
		},
		// YAML does not take an implicit key on two lines in a flow
		// sequence.
		"key on two lines of a flow sequence after a flow mapping": {
			input: stringtest.LinesLF("{x: [{y: z}, a", " b: c]}"),
			want:  []bool{true},
		},
		"key on two lines of a flow sequence": {
			input: stringtest.LinesLF("[a", " b: c]"),
			want:  []bool{true},
		},
		// YAML ends a value at the ":" of a key on a line that continues
		// it, at any indent.
		"key below a value on two lines of a single pair in a flow sequence": {
			input: stringtest.LinesLF("[a: b", " c", " d: e]"),
			want:  []bool{true},
		},
		"key below a value on two lines with a tab of a single pair in a flow sequence": {
			input: stringtest.LinesLF("[a: b", "\tc", " d: e]"),
			want:  []bool{true},
		},
		// A single pair in a flow sequence holds one key, so a comma must
		// come before the key below it. The parser refuses a key at the
		// column of the first key.
		"key below a value of a single pair in a flow sequence": {
			input: stringtest.LinesLF("[a: b", " c: d]"),
			want:  []bool{true},
		},
		"key below a value of a single pair before another entry": {
			input: stringtest.LinesLF("[a: b", " c: d, e]"),
			want:  []bool{true},
		},
		"key below a key without a value of a single pair": {
			input: stringtest.LinesLF("[a:", " c: d]"),
			want:  []bool{true},
		},
		"key indented below a key without a value of a single pair": {
			input: stringtest.LinesLF("[a:", "  c: d]"),
			want:  []bool{true},
		},
		"key indented below an explicit key without a value of a single pair": {
			input: stringtest.LinesLF("[? a :", "  c: d]"),
			want:  []bool{true},
		},
		"explicit key below a value of a single pair": {
			input: stringtest.LinesLF("[a: b", " ? c : d]"),
			want:  []bool{true},
		},
		"key below a single pair in the second document": {
			input: stringtest.LinesLF("[a: b]", "---", "[a: b", " c: d]"),
			want:  []bool{false, true},
		},
		"single pair below a single pair with a comma": {
			input: stringtest.LinesLF("[a: b,", " c: d]"),
			want:  []bool{false},
		},
		"value on two lines of a single pair": {
			input: stringtest.LinesLF("[a: b", " c]"),
			want:  []bool{false},
		},
		"key right of the key of a value in a flow mapping": {
			input: stringtest.LinesLF("{a: b", "    c: d}"),
			want:  []bool{true},
		},
		"key on a dash line right of the key of a value in a flow mapping": {
			input: stringtest.LinesLF("{a: b", "    - c: d}"),
			want:  []bool{true},
		},
		"key on a dash line below an item of a nested flow sequence": {
			input: stringtest.LinesLF("{a: [b", "    - c: d]}"),
			want:  []bool{true},
		},
		"key without a value below a value of a single pair": {
			input: stringtest.LinesLF("[a: b", " c:]"),
			want:  []bool{true},
		},
		"key without a value on a dash line below a value of a single pair": {
			input: stringtest.LinesLF("[a: b", " - c:]"),
			want:  []bool{true},
		},
		"key on a dash line below a value of a single pair": {
			input: stringtest.LinesLF("[a: b", " - c: d]"),
			want:  []bool{true},
		},
		"tagged key on a dash line below a value of a single pair": {
			input: stringtest.LinesLF("[a: b", " - !t c: d]"),
			want:  []bool{true},
		},
		"key on a dash line with a tab below a value of a single pair": {
			input: stringtest.LinesLF("[a: b", " -\tc: d]"),
			want:  []bool{true},
		},
		"key on a question mark line with a tab below a value of a single pair": {
			input: stringtest.LinesLF("[a: b", " ?\tc: d]"),
			want:  []bool{true},
		},
		// YAML folds a line of a flow collection only when the line is
		// indented past the block node that holds the collection.
		"dash line at the indent of the key of a flow sequence": {
			input: stringtest.LinesLF("key: [a", "- c]"),
			want:  []bool{true},
		},
		"dash line at the indent of the key of a nested flow mapping": {
			input: stringtest.LinesLF("x:", "  key: {a: b", "  - c}"),
			want:  []bool{true},
		},
		"line of a flow sequence right of a tagged key without content": {
			input: stringtest.LinesLF("v:", "  !t : [1,", "    2]", "  c: 3"),
			want:  []bool{false},
		},
		"line of a flow mapping right of a tagged and anchored key without content": {
			input: stringtest.LinesLF("v:", "  &x !t : {a: 1,", "   b: 2}", "  c: 3"),
			want:  []bool{false},
		},
		"line of a flow sequence at the indent of a tagged key without content": {
			input: stringtest.LinesLF("v:", "  !t : [1,", "  2]", "  c: 3"),
			want:  []bool{true},
		},
		// The go-yaml parser reads the "-" as the value of the explicit
		// key, but YAML refuses the line.
		"dash line at the indent of the key of a flow mapping after an explicit key": {
			input: stringtest.LinesLF("key: {? a", "- b}"),
			want:  []bool{true},
		},
		"line at the indent of the sequence entry of a flow mapping": {
			input: stringtest.LinesLF("- {a: b", "c}"),
			want:  []bool{true},
		},
		"negative number in a flow sequence": {
			input: "[-1]\n",
			want:  []bool{false},
		},
		// YAML does not start a plain scalar with a "-" right before a
		// flow indicator. The go-yaml parser reads the string "-", and the
		// Source refuses it.
		"dash before the end of a flow sequence": {
			input: "[-]\n",
			want:  []bool{true},
		},
		"dash before an entry of a flow sequence": {
			input: "[-, 1]\n",
			want:  []bool{true},
		},
		"dash before the end of a flow mapping": {
			input: "{a: -}\n",
			want:  []bool{true},
		},
		"dash before a flow indicator in the second document": {
			input: stringtest.LinesLF("a: 1", "---", "b: [c, -]", "---", "e: 3"),
			want:  []bool{false, true, false},
		},
		// Inside a flow collection, YAML reads a "?" right before a ",", a
		// "]", or a "}" neither as a key indicator nor as the start of a
		// plain scalar. The go-yaml parser reads the string "?", and the
		// Source refuses it.
		"question mark before the end of a flow sequence": {
			input: "[?]\n",
			want:  []bool{true},
		},
		"question mark before an entry of a flow sequence": {
			input: "[!t ?, b]\n",
			want:  []bool{true},
		},
		"question mark before the end of a flow mapping": {
			input: "{x: ?}\n",
			want:  []bool{true},
		},
		"question mark before a space in a flow sequence": {
			input: "[? ]\n",
			want:  []bool{false},
		},
		"question mark that starts a plain scalar in a flow sequence": {
			input: "[?x]\n",
			want:  []bool{false},
		},
		"question mark after a plain scalar in a flow sequence": {
			input: "[a ?]\n",
			want:  []bool{false},
		},
		"key of a dash in a flow mapping": {
			input: "{-: 1}\n",
			want:  []bool{false},
		},
		// YAML ends a plain scalar in a flow collection at each flow
		// indicator. The go-yaml parser reads a "}" in a flow sequence and
		// a "]" in a flow mapping into the scalar, and the Source refuses
		// it.
		"brace in a plain scalar of a flow sequence": {
			input: "[a}]\n",
			want:  []bool{true},
		},
		"bracket in a plain scalar of a flow mapping": {
			input: "{a: b]}\n",
			want:  []bool{true},
		},
		"brace in a plain scalar of a flow sequence in the second document": {
			input: stringtest.LinesLF("a: 1", "---", "b: [c, d}]", "---", "e: 3"),
			want:  []bool{false, true, false},
		},
		"brace in a plain scalar of a block mapping": {
			input: "a: b}\n",
			want:  []bool{false},
		},
		// YAML does not allow a flow indicator in the name of an anchor or
		// an alias. The go-yaml parser reads a "}" in a flow sequence into
		// the name, and a "," outside a flow collection, and the Source
		// refuses the name.
		"brace in an anchor and an alias of a flow sequence": {
			input: "[&x} 1, *x}]\n",
			want:  []bool{true},
		},
		"anchor without a name in a block mapping": {
			input: "a: & 1\nb: 2\n",
			want:  []bool{true},
		},
		"anchor without a name in a flow sequence": {
			input: "[&, 1]\n",
			want:  []bool{true},
		},
		"alias without a name": {
			input: "x: &x 1\na: * x\n",
			want:  []bool{true},
		},
		"anchor without a name before a flow sequence": {
			input: "a: &[1]\n",
			want:  []bool{true},
		},
		// A quote after a "&" is the name of the anchor. So the quote on
		// the second line opens a quoted scalar that does not end. The
		// go-yaml parser reads the quoted text as the name.
		"anchor named with a quote above an unterminated quoted scalar": {
			input: "&'\n'b: 1\n",
			want:  []bool{true},
		},
		"brace right after the ampersand of an anchor": {
			input: "a: &}x 1\n",
			want:  []bool{true},
		},
		"bracket in an anchor of a flow mapping": {
			input: "{a: &x] 1}\n",
			want:  []bool{true},
		},
		"comma in an anchor and an alias of a block mapping": {
			input: stringtest.LinesLF("a: &x, 1", "b: *x,"),
			want:  []bool{true},
		},
		"brace in an anchor of a flow sequence in the second document": {
			input: stringtest.LinesLF("a: 1", "---", "b: [&c} 1]", "---", "e: 3"),
			want:  []bool{false, true, false},
		},
		// YAML allows a block scalar only in block context. The go-yaml
		// parser takes one in a flow collection, and the Source refuses
		// it.
		"folded scalar in a flow sequence": {
			input: stringtest.LinesLF("[x, >", "  a", "]"),
			want:  []bool{true},
		},
		"literal scalar in a flow mapping": {
			input: stringtest.LinesLF("{k: |", "  a]", "}"),
			want:  []bool{true},
		},
		"literal scalar in a flow sequence in the second document": {
			input: stringtest.LinesLF("a: 1", "---", "b: [|-", "    -", "  ]", "---", "e: 3"),
			want:  []bool{false, true, false},
		},
		"literal scalar in a block mapping": {
			input: stringtest.LinesLF("a: |", "  [b}"),
			want:  []bool{false},
		},
		// YAML refuses a leading blank line of a block scalar that holds
		// more spaces than the first content line.
		"literal block with a leading blank line one space past its content": {
			input: "a: |\n   \n  foo\n",
			want:  []bool{true},
		},
		"folded block with a leading blank line one space past its content": {
			input: "a: >\n   \n  foo\n",
			want:  []bool{true},
		},
		"literal block in a sequence with a leading blank line one space past its content": {
			input: "- |\n   \n  foo\n",
			want:  []bool{true},
		},
		"strip literal block with a leading blank line one space past its content": {
			input: "a: |-\n   \n  foo\n",
			want:  []bool{true},
		},
		"keep literal block with a leading blank line one space past its content": {
			input: "a: |+\n   \n  foo\n",
			want:  []bool{true},
		},
		"nested literal block with a leading blank line one space past its content": {
			input: "a:\n  b: |\n     \n    foo\n",
			want:  []bool{true},
		},
		"root literal block with a leading blank line one space past its content": {
			input: "--- |\n \nfoo\n",
			want:  []bool{true},
		},
		"root literal block with a leading blank line one space past a content rune that ends the text": {
			input: "--- |\n  \n x",
			want:  []bool{true},
		},
		"literal block with a long leading blank line above an empty line": {
			input: "a: |\n    \n\n  foo\n",
			want:  []bool{true},
		},
		"literal block with a long leading blank line above a short one": {
			input: "a: |\n    \n  \n  foo\n",
			want:  []bool{true},
		},
		"literal block with a crlf leading blank line one space past its content": {
			input: "a: |\r\n   \r\n  foo\r\n",
			want:  []bool{true},
		},
		"literal block with a crlf long leading blank line above an empty line": {
			input: "a: |\r\n    \r\n\r\n  foo\r\n",
			want:  []bool{true},
		},
		"literal block with a long leading blank line above a tab line": {
			input: "a: |\n   \n  \t\n  foo\n",
			want:  []bool{true},
		},
		"literal block with a long leading blank line above a line that opens with a tab": {
			input: "a: |\n   \n  \tfoo\n",
			want:  []bool{true},
		},
		"root literal block with a leading blank line above a tab in column 1": {
			input: "|\n  \n\tfoo\n",
			want:  []bool{true},
		},
		"literal block with a long leading blank line above a tab that ends the text": {
			input: "a: |\n    \n  \t",
			want:  []bool{true},
		},
		// YAML takes the indent of a block scalar from the spaces that
		// open its first line that is not empty, and a line with a tab is
		// not empty. So a later line with fewer spaces ends the block.
		"literal block with a tab line past its next line": {
			input: "a: |\n   \t\n  foo\n",
			want:  []bool{true},
		},
		"literal block with a short tab line below a tab line": {
			input: "a: |\n  \t\n \t\n  foo\n",
			want:  []bool{true},
		},
		"literal block with a tab line past a line that opens with a tab": {
			input: "a: |\n   \t\n  \tfoo\n",
			want:  []bool{true},
		},
		"literal block in a sequence with a tab line past its next line": {
			input: "- |\n  \t\n x\n",
			want:  []bool{true},
		},
		"nested literal block with a tab line past its next line": {
			input: "a:\n  b: |\n    \t\n   c\n",
			want:  []bool{true},
		},
		// A comment must follow white space or open a line. The go-yaml
		// lexer reads a "#" right after a flow indicator, a closing quote,
		// or the ":" of a JSON-like key as a comment, and the Source
		// refuses it.
		"hash right after a comma of a flow sequence after a header": {
			input: "---\n[ a, b, c,#invalid\n]\n",
			want:  []bool{true},
		},
		"hash right after a comma of a flow sequence": {
			input: "[a,#c\n]\n",
			want:  []bool{true},
		},
		"hash right after a comma of a flow mapping": {
			input: "{a: 1,#c\n}\n",
			want:  []bool{true},
		},
		"hash right after the bracket that opens a flow sequence": {
			input: "[#c\n]\n",
			want:  []bool{true},
		},
		"hash right after the brace that opens a flow mapping": {
			input: "{#c\n}\n",
			want:  []bool{true},
		},
		"hash right after the bracket that ends a flow sequence": {
			input: "---\n[ a, b, c, ]#invalid\n",
			want:  []bool{true},
		},
		"hash right after a double-quoted value": {
			input: "key: \"value\"# invalid comment\n",
			want:  []bool{true},
		},
		"hash right after a single-quoted value": {
			input: "key: 'x'#c\n",
			want:  []bool{true},
		},
		"hash right after the colon of a JSON-like key": {
			input: "{\"a\":#c\n}\n",
			want:  []bool{true},
		},
		"hash right after three dots": {
			// YAML reads the plain scalar "...#c".
			input: "...#c\n",
			want:  []bool{false},
		},
		"hash right after a comma of a flow sequence in the second document": {
			input: "a: 1\n---\n[a,#c\n]\n---\nb: 2\n",
			want:  []bool{false, true, false},
		},
		"hash after a space after a comma of a flow sequence": {
			input: "[a, #c\n]\n",
			want:  []bool{false},
		},
		"hash after a tab after a comma of a flow sequence": {
			input: "[a,\t#c\n]\n",
			want:  []bool{false},
		},
		"hash on the line after a comma of a flow sequence": {
			input: "[a,\n#c\n]\n",
			want:  []bool{false},
		},
		"hash inside a plain scalar of a flow sequence": {
			input: "[a#c\n]\n",
			want:  []bool{false},
		},
		"hash at the start of the text": {
			input: "#c\na: 1\n",
			want:  []bool{false},
		},
		"hash after a byte order mark": {
			input: "\xef\xbb\xbf# c\na: 1\n",
			want:  []bool{false},
		},
		// A comment after a block scalar header must follow a space or a
		// tab. The go-yaml lexer reads a "#" right after the indicator of
		// the header as a comment, and the Source refuses it.
		"hash right after the chomping indicator of a header": {
			input: "a: >-#c\n  x\n",
			want:  []bool{true},
		},
		"hash right after the indentation indicator of a header": {
			input: "a: |2#c\n  x\n",
			want:  []bool{true},
		},
		"hash right after the keep indicator of a header": {
			input: "a: >+#c\n  x\n",
			want:  []bool{true},
		},
		"hash right after the chomping indicator of a header at the end": {
			input: "a: >-#",
			want:  []bool{true},
		},
		"hash right after a header at the end": {
			input: "a: |#",
			want:  []bool{true},
		},
		"comment after a space in a header": {
			input: "a: >- #c\n  x\n",
			want:  []bool{false},
		},
		"comment after a tab in a header": {
			input: "a: >-\t#c\n  x\n",
			want:  []bool{false},
		},
		"comment after a space in a header at the end": {
			input: "a: | #c",
			want:  []bool{false},
		},
		// The parser takes an alias with no anchor, and a decode rejects
		// it.
		"alias with no anchor": {
			input: "a: *x\n",
			want:  []bool{false},
		},
		// A node on a line below a key, at the column of the key, starts a
		// new entry. The go-yaml parser takes it as the value of the key,
		// and the Source refuses it. A "-" there holds the value after a
		// ":".
		"scalar at the column of a key below it": {
			input: "a:\nfoo\n",
			want:  []bool{true},
		},
		"sequence entry at the column of an explicit key below it": {
			input: "? a\n- b\n",
			want:  []bool{true},
		},
		"sequence entry at the column of a key below it": {
			input: "a:\n- b\n",
			want:  []bool{false},
		},
		// YAML takes an implicit key of a block mapping on the line of its
		// ":", whatever the type and the properties of the key. Properties
		// alone on a line above the ":" go to the mapping, so a secondary
		// scalar tag there fails, and so do properties after an earlier
		// pair.
		"tagged key above its colon": {
			input: "!t a\n: 1\n",
			want:  []bool{true},
		},
		"quoted key above its colon": {
			input: "'a'\n: 1\n",
			want:  []bool{true},
		},
		"number key above its colon": {
			input: "1\n: 1\n",
			want:  []bool{true},
		},
		"tagged key above a comment line and its colon": {
			input: "x: 1\n!t a\n# c\n: 1\n",
			want:  []bool{true},
		},
		"tagged key above its colon after an explicit key without a node": {
			input: "?\n!!str a\n: 1\n",
			want:  []bool{true},
		},
		"key of only a tag above a comment line and its colon": {
			input: "!!str\n# c\n: 1\n",
			want:  []bool{true},
		},
		"key of only a tag above its colon after a pair": {
			input: "a: 1\n!!str\n: 2\n",
			want:  []bool{true},
		},
		"local tag above a comment line and the colon of an empty key": {
			input: "!t\n# c\n: 1\n",
			want:  []bool{false},
		},
		// YAML indents a block scalar past the key, "?", or "-" that holds
		// it, so a header at the column of its key is invalid.
		"block scalar header in column 1 under a key": {
			input: "a:\n|\n",
			want:  []bool{true},
		},
		"block scalar header at the column of a nested key": {
			input: "a:\n  b:\n  |\n\n  c: 1\n",
			want:  []bool{true},
		},
		"block scalar header in column 1 above its text and a key": {
			input: "a:\n|\n foo\nb: 1\n",
			want:  []bool{true},
		},
		// YAML allows only "!", "!!", or a named handle of ASCII letters,
		// digits, and "-" as the handle of a %TAG directive.
		"tag handle with a rune outside the word characters": {
			input: "%TAG !é! tag:x:\n---\na: 1\n",
			want:  []bool{true},
		},
		"tag handle with a shorthand of the handle": {
			input: "%TAG !é! tag:x:\n---\na: !é!x 1\n",
			want:  []bool{true},
		},
		"tag handle without its closing indicator": {
			input: "%TAG !e tag:x:\n---\na: 1\n",
			want:  []bool{true},
		},
		"tag handle without its opening indicator": {
			input: "%TAG e! tag:x:\n---\na: 1\n",
			want:  []bool{true},
		},
		"tag handle without indicators": {
			input: "%TAG e tag:x:\n---\na: 1\n",
			want:  []bool{true},
		},
		"tag handle with an underscore": {
			input: "%TAG !a_b! tag:x:\n---\na: 1\n",
			want:  []bool{true},
		},
		"tag handle with an indicator inside its name": {
			input: "%TAG !e!f! tag:x:\n---\na: 1\n",
			want:  []bool{true},
		},
		"tag handle of three indicators": {
			input: "%TAG !!! tag:x:\n---\na: 1\n",
			want:  []bool{true},
		},
		"double-quoted tag handle": {
			input: "%TAG \"!e!\" tag:x:\n---\na: !e!x 1\n",
			want:  []bool{true},
		},
		"single-quoted tag handle": {
			input: "%TAG '!e!' tag:x:\n---\na: !e!x 1\n",
			want:  []bool{true},
		},
		// Go-yaml reads the rest of a plain scalar after a line that opens
		// with "-" as a folded block. So it reads each of these texts as a
		// string.
		"key on a dash line that continues a plain value": {
			input: "a: b\n  -c: d",
			want:  []bool{true},
		},
		"entry with a key on a line that continues a plain value": {
			input: "a: b\n  - c: d",
			want:  []bool{true},
		},
		"key below a dash line that continues a plain value": {
			input: "a: b\n  -c \n  d: 1",
			want:  []bool{true},
		},
		"line below a comment on a dash line that continues a plain value": {
			input: "a: b\n  -c\t # x\n  d",
			want:  []bool{true},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString(tc.input, tc.opts...)

			all := yamltest.AllDocuments(t, source, len(tc.want))

			for i, doc := range all {
				if !tc.want[i] {
					require.NoError(t, doc.Err())

					_, decodeErr := doc.Decode[any](t.Context())
					require.NotErrorIs(t, decodeErr, niceyaml.ErrSyntax)

					continue
				}

				require.ErrorIs(t, doc.Err(), niceyaml.ErrSyntax)

				_, decodeErr := doc.Decode[any](t.Context())
				require.ErrorIs(t, decodeErr, niceyaml.ErrSyntax)

				// [errors.As] still finds the go-yaml error.
				var syntaxErr *yaml.SyntaxError

				require.ErrorAs(t, doc.Err(), &syntaxErr)
			}

			file, fileErr := source.File()
			docs := source.Documents()

			if !slices.Contains(tc.want, true) {
				require.NoError(t, fileErr)
				assert.NotNil(t, file)

				assert.Equal(t, all, docs)

				return
			}

			// One error or a join of several, which matches through each.
			require.ErrorIs(t, fileErr, niceyaml.ErrSyntax)
			assert.Nil(t, file)

			// Documents returns every document with content, whether it
			// parsed or not.
			assert.Equal(t, all, docs)

			_, err := source.Document()
			require.ErrorIs(t, err, niceyaml.ErrSyntax)

			_, err = source.Decode[any](t.Context())
			require.ErrorIs(t, err, niceyaml.ErrSyntax)
		})
	}
}

func TestSource_File_SyntaxErrorPlace(t *testing.T) {
	t.Parallel()

	// The scanner finds some faults right after the end of the Origin of
	// the invalid token. The error names the rune of the fault, and the
	// token keeps its place at the start of its text.
	tcs := map[string]struct {
		input string
		err   string
		// The index of the document that holds the invalid token.
		doc int
	}{
		"unknown escape": {
			input: "a: \"xyz \\q\"\n",
			err:   "1:10: found unknown escape character 'q'",
		},
		"unknown escape on a later line": {
			input: "a: \"x\n  \\q\"\n",
			err:   "2:4: found unknown escape character 'q'",
		},
		"unknown escape after a crlf": {
			input: "a: \"x\r\n  \\q\"\r\n",
			err:   "2:4: found unknown escape character 'q'",
		},
		"header inside a double-quoted scalar": {
			input: "a: \"x\n---\nb: 2\n",
			err:   "2:1: found unexpected document separator",
		},
		"header inside a double-quoted scalar after a crlf": {
			input: "a: \"x\r\n---\r\nb: 2\r\n",
			err:   "2:1: found unexpected document separator",
		},
		"header inside a single-quoted scalar": {
			input: "a: 'x\n---\nb: 2\n",
			err:   "2:1: found unexpected document separator",
		},
		"end marker inside a double-quoted scalar": {
			input: "a: \"x\n...\nb: 2\n",
			err:   "2:1: found unexpected document separator",
		},
		"header after a short utf-16 escape": {
			input: "\"\\u\n- b\n---\n",
			err:   "3:1: found unexpected document separator",
		},
		"short utf-16 escape": {
			input: "a: \"\\u00e9\\u\"",
			err:   "1:11: not enough length for escaped UTF-16 character",
		},
		"short utf-32 escape": {
			input: "a: \"\\U0000\"",
			err:   "1:5: not enough length for escaped UTF-32 character",
		},
		"short surrogate pair": {
			input: "a: \"\\uD83D\"",
			err:   "1:5: not enough length for escaped UTF-16 surrogate pair",
		},
		"character after a high surrogate": {
			input: "a: \"\\uD83Dxxxxxxxxx\"\n",
			err:   "1:5: found unexpected character after high surrogate for UTF-16 surrogate pair",
		},
		"high surrogate before a character that is not a low surrogate": {
			input: "a: \"\\uD83D\\u0041\"\n",
			err:   "1:5: found unexpected low surrogate after high surrogate",
		},
		"tab inside the token keeps the start of its text": {
			input: "a: \"x\n\ty\"\n",
			err:   "1:4: tab character cannot be used for indentation in double-quoted text",
		},
		"tab after a crlf inside the token keeps the start of its text": {
			input: "a: \"x\r\n\ty\"\r\n",
			err:   "1:4: tab character cannot be used for indentation in double-quoted text",
		},
		"block scalar header left of its parent keeps the start of its text": {
			input: "a:\n|+\nb: 1\n",
			err:   "2:1: a block scalar header must be indented past the block node that holds it",
		},
		"header past a run that an anchor joins": {
			input: "a: &x\n---\nb: \"x\n---\nc: 1\n",
			err:   "4:1: found unexpected document separator",
			doc:   1,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := niceyaml.NewSourceFromString(tc.input).File()
			require.EqualError(t, err, tc.err)
			require.ErrorIs(t, err, niceyaml.ErrSyntax)

			var bound *niceyaml.SourceError

			require.ErrorAs(t, err, &bound)

			doc, ok := bound.DocumentIndex()
			require.True(t, ok)
			assert.Equal(t, tc.doc, doc)
		})
	}
}

func TestSource_DecodeInto_NodeAtKeyColumnBelowKey(t *testing.T) {
	t.Parallel()

	// In a block mapping, a node on a line below a key, at the column of
	// the key, starts a new entry. So the key does not take the node as
	// its value when the key has no ":", or when nothing but a comment
	// follows its ":". A "-" there holds the value only after a ":".
	tcs := map[string]struct {
		input string
		want  any
		err   string
	}{
		"scalar below a literal key": {
			input: "? |\nfoo\n",
			err:   "2:1: non-map value is specified",
		},
		"scalar below a folded key": {
			input: "? >\nfoo\n",
			err:   "2:1: non-map value is specified",
		},
		"scalar below an explicit key": {
			input: "? a\nfoo\n",
			err:   "2:1: non-map value is specified",
		},
		"scalar that starts with a document marker below an explicit key": {
			input: "? a\n---x\n",
			err:   "2:1: non-map value is specified",
		},
		"scalar that starts with three dots below an explicit key": {
			input: "? a\n...x\n",
			err:   "2:1: non-map value is specified",
		},
		"scalar below a quoted explicit key": {
			input: "? \"a\"\nfoo\n",
			err:   "2:1: non-map value is specified",
		},
		"quoted scalar below an explicit key": {
			input: "? a\n\"q\"\n",
			err:   "2:1: non-map value is specified",
		},
		"flow sequence below an explicit key": {
			input: "? a\n[x]\n",
			err:   "2:1: non-map value is specified",
		},
		"block sequence below an explicit key": {
			input: "? a\n- b\n",
			err:   "2:1: non-map value is specified",
		},
		"block sequence below an explicit key above a key": {
			input: "? a\n- b\nc: 1\n",
			err:   "2:1: non-map value is specified",
		},
		"block sequence below a literal key": {
			input: "? |\n- b\n",
			err:   "2:1: non-map value is specified",
		},
		"scalar below a key with a tag": {
			input: "? !t\na\n",
			err:   "2:1: non-map value is specified",
		},
		"scalar below an implicit key": {
			input: "a:\nfoo\n",
			err:   "2:1: non-map value is specified",
		},
		"block sequence below a literal key and a blank line": {
			input: "? |\n\n- b\n",
			err:   "3:1: non-map value is specified",
		},
		"flow sequence below a literal key and a blank line": {
			input: "? |\n\n[b]\n",
			err:   "3:1: non-map value is specified",
		},
		"scalar below a literal key in a nested mapping": {
			input: "a:\n  ? |\n  foo\n",
			err:   "3:3: non-map value is specified",
		},
		"scalar below a literal key in a block sequence": {
			input: "- ? |\n  foo\n",
			err:   "2:3: non-map value is specified",
		},
		"scalar below a key with a secondary tag": {
			input: "? !!str\na\n",
			err:   "2:1: non-map value is specified",
		},
		"quoted scalar below a key with a tag": {
			input: "? !t\n\"a\"\n",
			err:   "2:1: non-map value is specified",
		},
		"flow sequence below a key with a tag": {
			input: "? !t\n[a]\n",
			err:   "2:1: non-map value is specified",
		},
		"scalar below a key with a tag and a comment": {
			input: "? !t # c\na\n",
			err:   "2:1: non-map value is specified",
		},
		"anchored scalar below a key with a tag": {
			input: "? !t\n&x a\n",
			err:   "2:1: non-map value is specified",
		},
		"scalar below a key with a tag and a comment line": {
			input: "? !t\n# c\na\n",
			err:   "3:1: non-map value is specified",
		},
		"scalar below a key with a tag in a nested mapping": {
			input: "x:\n  ? !t\n  a\n",
			err:   "3:3: non-map value is specified",
		},
		"scalar below a key with a tag in a block sequence": {
			input: "- ? !t\n  a\n",
			err:   "2:3: non-map value is specified",
		},
		"alias below an implicit key": {
			input: "x: &x 1\na:\n*x\n",
			err:   "3:1: non-map value is specified",
		},
		"alias below an explicit key": {
			input: "x: &x 1\n? a\n*x\n",
			err:   "3:1: non-map value is specified",
		},
		"block sequence below the text of a literal key": {
			input: "? |\n  t\n- b\n",
			err:   "3:1: non-map value is specified",
		},
		"scalar below a key of two lines": {
			input: "? a\n  b\nfoo\n",
			err:   "3:1: non-map value is specified",
		},
		"scalar below a key whose node stands below the ?": {
			input: "?\n  a\nfoo\n",
			err:   "3:1: non-map value is specified",
		},
		"block sequence below a key whose node stands below the ?": {
			input: "?\n  a\n- b\n",
			err:   "3:1: non-map value is specified",
		},
		"flow sequence below an implicit key and a comment": {
			input: "a: # d\n[1]\n",
			err:   "2:1: non-map value is specified",
		},
		"scalar below an implicit key and a comment": {
			input: "a: # c\nfoo\n",
			err:   "2:1: non-map value is specified",
		},
		"flow sequence below an implicit key and a comment in a nested mapping": {
			input: "v:\n  a: # d\n  [1]\n",
			err:   "3:3: non-map value is specified",
		},
		"block sequence below an implicit key": {
			input: "a:\n- b\n",
			want:  map[string]any{"a": []any{"b"}},
		},
		"value of an explicit key": {
			input: "? a\n: b\n",
			want:  map[string]any{"a": "b"},
		},
		"value of a literal key": {
			input: "? |\n foo\n: bar\n",
			want:  map[string]any{"foo\n": "bar"},
		},
		"indented scalar below an implicit key": {
			input: "a:\n  b\n",
			want:  map[string]any{"a": "b"},
		},
		"indented alias below an implicit key": {
			input: "x: &x 1\na:\n  *x\n",
			want:  map[string]any{"x": uint64(1), "a": uint64(1)},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got any

			err := niceyaml.NewSourceFromString(tc.input).DecodeInto(t.Context(), &got)
			if tc.err != "" {
				require.EqualError(t, err, tc.err)
				require.ErrorIs(t, err, niceyaml.ErrSyntax)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestSource_DecodeInto_NodeAtKeyColumnBelowEmptyProperties(t *testing.T) {
	t.Parallel()

	// A tag or an anchor without content leaves the value of a key empty
	// when the next node stands on a later line at the column of the key.
	// That node starts a new entry, so the decode refuses it. A "-" there
	// holds the value after a ":".
	tcs := map[string]struct {
		input string
		want  any
		err   string
	}{
		"scalar below an anchor": {
			input: "a: &x\nfoo\n",
			err:   "2:1: non-map value is specified",
		},
		"scalar below a tag": {
			input: "a: !t\nfoo\n",
			err:   "2:1: non-map value is specified",
		},
		"scalar below an anchor after the colon of an explicit key": {
			input: "? a\n: &x\nfoo\n",
			err:   "3:1: non-map value is specified",
		},
		"scalar below a tag and an anchor of an explicit key": {
			input: "? !t &x\na\n",
			err:   "2:1: non-map value is specified",
		},
		"flow sequence below a tag and an anchor of an explicit key": {
			input: "? !t &x\n[a]\n",
			err:   "2:1: non-map value is specified",
		},
		"quoted scalar below a tag and an anchor of an explicit key": {
			input: "? !t &x\n\"a\"\n",
			err:   "2:1: non-map value is specified",
		},
		"scalar below a tag, an anchor, and a comment of an explicit key": {
			input: "? !t &x # c\na\n",
			err:   "2:1: non-map value is specified",
		},
		"scalar below a tag and an anchor of an explicit key and a comment line": {
			input: "? !t &x\n# c\na\n",
			err:   "3:1: non-map value is specified",
		},
		"scalar below a tag and an anchor of an explicit key in a nested mapping": {
			input: "x:\n  ? !t &x\n  a\n",
			err:   "3:3: non-map value is specified",
		},
		"scalar below a tag and an anchor of an explicit key in a block sequence": {
			input: "- ? !t &x\n  a\n",
			err:   "2:3: non-map value is specified",
		},
		"scalar below a tag and an anchor": {
			input: "a: !t &x\nfoo\n",
			err:   "2:1: non-map value is specified",
		},
		"scalar below an anchor and a tag": {
			input: "a: &x !t\nfoo\n",
			err:   "2:1: non-map value is specified",
		},
		"scalar below an anchor and a comment": {
			input: "a: &x # c\nfoo\n",
			err:   "2:1: non-map value is specified",
		},
		"scalar below an anchor and a comment line": {
			input: "a: &x\n# c\nfoo\n",
			err:   "3:1: non-map value is specified",
		},
		"scalar below an anchor in a nested mapping": {
			input: "x:\n  a: &x\n  foo\n",
			err:   "3:3: non-map value is specified",
		},
		"scalar below an anchor on its own line": {
			input: "a:\n  &x\nfoo\n",
			err:   "3:1: non-map value is specified",
		},
		"scalar below an anchor and a tag on a later line": {
			input: "a: &x\n  !t\nfoo\n",
			err:   "3:1: non-map value is specified",
		},
		"flow sequence below a sequence tag": {
			input: "a: !!seq\n[x]\n",
			err:   "2:1: non-map value is specified",
		},
		"flow sequence below an anchor and a sequence tag": {
			input: "a: &x !!seq\n[x]\n",
			err:   "2:1: non-map value is specified",
		},
		"flow sequence below a sequence tag and an anchor": {
			input: "a: !!seq &x\n[x]\n",
			err:   "2:1: non-map value is specified",
		},
		"flow sequence below an ordered map tag and an anchor": {
			input: "a: !!omap &x\n[x]\n",
			err:   "2:1: non-map value is specified",
		},
		"scalar below a string tag and an anchor": {
			input: "a: !!str &x\nfoo\n",
			err:   "2:1: non-map value is specified",
		},
		"scalar below an integer tag and an anchor": {
			input: "a: !!int &x\n1\n",
			err:   "2:1: non-map value is specified",
		},
		"scalar below a string tag and an anchor of an explicit key": {
			input: "? !!str &x\na\n",
			err:   "2:1: non-map value is specified",
		},
		"scalar below a string tag": {
			input: "a: !!str\nfoo\n",
			err:   "2:1: non-map value is specified",
		},
		"scalar below a null tag": {
			input: "a: !!null\nfoo\n",
			err:   "2:1: non-map value is specified",
		},
		"anchored scalar below a tag": {
			input: "a: !t\n&y foo\n",
			err:   "2:1: non-map value is specified",
		},
		"alias below an anchor": {
			input: "b: &y 1\na: &x\n*y\n",
			err:   "3:1: non-map value is specified",
		},
		"scalar below a set tag": {
			input: "a: !!set\nfoo\n",
			err:   "2:1: non-map value is specified",
		},
		"flow sequence below an ordered map tag": {
			input: "a: !!omap\n[x]\n",
			err:   "2:1: non-map value is specified",
		},
		"scalar below a verbatim mapping tag": {
			input: "a: !<tag:yaml.org,2002:map>\nfoo\n",
			err:   "2:1: non-map value is specified",
		},
		"flow sequence below a verbatim sequence tag": {
			input: "a: !<tag:yaml.org,2002:seq>\n[x]\n",
			err:   "2:1: non-map value is specified",
		},
		"block scalar below an anchor": {
			input: "a: &x\n|\n  b\n",
			err:   "2:1: a block scalar header must be indented past the block node that holds it",
		},
		"block sequence below an anchor": {
			input: "a: &x\n- b\n",
			want:  map[string]any{"a": []any{"b"}},
		},
		"block sequence below a tag": {
			input: "a: !t\n- b\n",
			want:  map[string]any{"a": []any{"b"}},
		},
		"key below an anchor": {
			input: "a: &x\nb: 1\n",
			want:  map[string]any{"a": nil, "b": uint64(1)},
		},
		"scalar below an anchor in a flow mapping": {
			input: "{a: &x\nfoo}\n",
			want:  map[string]any{"a": "foo"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got any

			err := niceyaml.NewSourceFromString(tc.input).DecodeInto(t.Context(), &got)
			if tc.err != "" {
				require.EqualError(t, err, tc.err)
				require.ErrorIs(t, err, niceyaml.ErrSyntax)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestSource_DecodeInto_DefaultSecondaryTagPrefix(t *testing.T) {
	t.Parallel()

	// A %TAG directive that gives "!!" its default prefix,
	// "tag:yaml.org,2002:", changes nothing. So each reserved tag types
	// its scalar as it does without the directive. A directive with any
	// other prefix reads the scalar as a string.
	const prefix = "%TAG !! tag:yaml.org,2002:\n---\n"

	tcs := map[string]struct {
		input string
		want  any
	}{
		"int": {
			input: prefix + "a: !!int 3\n",
			want:  map[string]any{"a": 3},
		},
		"null": {
			input: prefix + "a: !!null null\n",
			want:  map[string]any{"a": nil},
		},
		"bool": {
			input: prefix + "a: !!bool true\n",
			want:  map[string]any{"a": true},
		},
		"float": {
			input: prefix + "a: !!float 1.5\n",
			want:  map[string]any{"a": 1.5},
		},
		"binary": {
			input: prefix + "a: !!binary aGk=\n",
			want:  map[string]any{"a": []byte("hi")},
		},
		"int with an anchor": {
			input: prefix + "a: !!int &x 3\n",
			want:  map[string]any{"a": 3},
		},
		"custom prefix": {
			input: "%TAG !! tag:a,2000:\n---\na: !!int 3\n",
			want:  map[string]any{"a": "3"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got any

			err := niceyaml.NewSourceFromString(tc.input).DecodeInto(t.Context(), &got)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestSource_DecodeInto_TagUnderSecondaryTagDirective(t *testing.T) {
	t.Parallel()

	// A %TAG directive that gives "!!" a custom prefix makes the scalar
	// under a "!!" tag a string. A "!!" tag without content reads as "". A
	// mapping or a sequence under such a tag, and every tag with another
	// handle, reads as it does without the directive.
	const prefix = "%TAG !! tag:a,2000:\n---\n"

	tcs := map[string]struct {
		input string
		want  any
		// The error, with its position, when the decode fails.
		err string
	}{
		"tag without content": {
			input: prefix + "!!x\n",
			want:  "",
		},
		"scalar on the line of the tag": {
			input: prefix + "!!x y\n",
			want:  "y",
		},
		"scalar below the tag": {
			input: prefix + "!!x\ny\n",
			want:  "y",
		},
		"tag of a value without content": {
			input: prefix + "a: !!x\n",
			want:  map[string]any{"a": ""},
		},
		"tag before a comma in a flow sequence": {
			input: prefix + "[!!x , a]\n",
			want:  []any{"", "a"},
		},
		"tag before a comma in a flow mapping": {
			input: prefix + "{a: !!x , b: c}\n",
			want:  map[string]any{"a": "", "b": "c"},
		},
		"primary tag before a comma in a flow sequence": {
			input: prefix + "[!t , a]\n",
			want:  []any{nil, "a"},
		},
		"null scalar": {
			input: prefix + "e: !!null null\n",
			want:  map[string]any{"e": "null"},
		},
		"flow sequence": {
			input: prefix + "!!x [a]\n",
			want:  []any{"a"},
		},
		"mapping below a reserved tag": {
			input: prefix + "!!map\na: 1\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"anchored flow sequence": {
			input: prefix + "!!x &a [a]\n",
			want:  []any{"a"},
		},
		"anchored flow mapping": {
			input: prefix + "!!x &a {a: 1}\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"alias of a sequence": {
			input: prefix + "a: &a [1]\nb: !!x *a\n",
			want:  map[string]any{"a": []any{uint64(1)}, "b": []any{uint64(1)}},
		},
		"alias of an anchored integer": {
			input: prefix + "- !!x &a 3\n- *a\n",
			want:  []any{"3", "3"},
		},
		"verbatim integer tag": {
			// A verbatim tag names its tag in full, so the directive does
			// not change it.
			input: prefix + "a: !<tag:yaml.org,2002:int> 3\n",
			want:  map[string]any{"a": 3},
		},
		"scalar under a verbatim mapping tag": {
			input: prefix + "a: !<tag:yaml.org,2002:map> b\n",
			err:   "3:29: could not find map",
		},
		"anchor after a verbatim mapping tag": {
			input: prefix + "a: !<tag:yaml.org,2002:map> &x {b: c}\n",
			want:  map[string]any{"a": map[string]any{"b": "c"}},
		},
		"anchor after a verbatim sequence tag": {
			input: prefix + "a: !<tag:yaml.org,2002:seq> &x [b]\n",
			want:  map[string]any{"a": []any{"b"}},
		},
		"tag of an item before an item": {
			// The tag holds a null, which the decoder reads as "" under
			// the tag of the custom prefix.
			input: prefix + "- !!x\n- b\n",
			want:  []any{"", "b"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got any

			err := niceyaml.NewSourceFromString(tc.input).DecodeInto(t.Context(), &got)
			if tc.err != "" {
				require.EqualError(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("tag without content into typed maps", func(t *testing.T) {
		t.Parallel()

		src := niceyaml.NewSourceFromString(prefix + "a: !!x\n")

		var anys map[string]any

		require.NoError(t, src.DecodeInto(t.Context(), &anys))
		assert.Equal(t, map[string]any{"a": ""}, anys)

		var strs map[string]string

		require.NoError(t, src.DecodeInto(t.Context(), &strs))
		assert.Equal(t, map[string]string{"a": ""}, strs)

		var ptrs map[string]*string

		require.NoError(t, src.DecodeInto(t.Context(), &ptrs))
		assert.Equal(t, map[string]*string{"a": new("")}, ptrs)
	})

	t.Run("line comment of a reserved tag", func(t *testing.T) {
		t.Parallel()

		n := yamltest.FirstDocument(t, prefix+"a: !!int 3 # c\n")

		comments, err := n.YAMLComments(t.Context())
		require.NoError(t, err)
		assert.Equal(t, []*yaml.Comment{yaml.LineComment(" c")}, comments["$.a"])
	})

	t.Run("aliases of a tagged sequence", func(t *testing.T) {
		t.Parallel()

		// The decoder shares the sequence at each alias, so the aliases
		// are within the alias limit.
		input := prefix + "s: &s !!foo [" + strings.Repeat("x", 2000) + "]\n" +
			"l: " + yamltest.FlowSequence("*s", 500) + "\n"

		var got any

		require.NoError(t, niceyaml.NewSourceFromString(input).DecodeInto(t.Context(), &got))
	})
}

func TestSource_DecodeInto_VerbatimCoreTag(t *testing.T) {
	t.Parallel()

	// A verbatim tag of the YAML core schema, such as
	// "!<tag:yaml.org,2002:int>", reads as its shorthand, such as "!!int".
	// So each input decodes as the same text with the shorthand does, or
	// both fail with the same error. Go-yaml reads a verbatim core tag as
	// a local tag, so it decodes "a: !<tag:yaml.org,2002:int> 3" as {a:
	// "3"}.
	shorthand := regexp.MustCompile(`!<tag:yaml\.org,2002:([^>]*)>`)

	tcs := map[string]struct {
		input string
		want  any
		// The error without its position, when the decode fails. The
		// position differs between the verbatim and the shorthand text.
		err string
	}{
		"integer": {
			input: "a: !<tag:yaml.org,2002:int> 3\n",
			want:  map[string]any{"a": 3},
		},
		"hexadecimal integer": {
			input: "a: !<tag:yaml.org,2002:int> 0x10\n",
			want:  map[string]any{"a": 16},
		},
		"binary": {
			input: "a: !<tag:yaml.org,2002:binary> aGk=\n",
			want:  map[string]any{"a": []byte("hi")},
		},
		"null": {
			input: "a: !<tag:yaml.org,2002:null> null\n",
			want:  map[string]any{"a": nil},
		},
		"boolean": {
			input: "a: !<tag:yaml.org,2002:bool> true\n",
			want:  map[string]any{"a": true},
		},
		"float": {
			input: "a: !<tag:yaml.org,2002:float> 1\n",
			want:  map[string]any{"a": 1.0},
		},
		"timestamp": {
			input: "a: !<tag:yaml.org,2002:timestamp> 2001-12-14\n",
			want:  map[string]any{"a": time.Date(2001, 12, 14, 0, 0, 0, 0, time.UTC)},
		},
		"string without content": {
			input: "a: !<tag:yaml.org,2002:str>\n",
			want:  map[string]any{"a": ""},
		},
		"anchored string of an explicit key without content": {
			input: "? &x !<tag:yaml.org,2002:str>\n: b\n",
			want:  map[string]any{"": "b"},
		},
		"anchored mapping under a string tag": {
			input: "a: !<tag:yaml.org,2002:str> &x {b: 1}\n",
			err:   "$.a: expected string, got mapping",
		},
		"alias of a binary scalar": {
			input: "x: &b !<tag:yaml.org,2002:binary> aGk=\ny: *b\n",
			want:  map[string]any{"x": []byte("hi"), "y": []byte("hi")},
		},
		"scalar under a mapping tag": {
			input: "a: !<tag:yaml.org,2002:map> b\n",
			err:   "could not find map",
		},
		"scalar under a merge tag": {
			input: "a: !<tag:yaml.org,2002:merge> <<\n",
			err:   "could not find merge key",
		},
		"merge key under a merge tag": {
			input: "x: &b {c: 1}\ny:\n  !<tag:yaml.org,2002:merge> <<: *b\n",
			want: map[string]any{
				"x": map[string]any{"c": uint64(1)},
				"y": map[string]any{"c": uint64(1)},
			},
		},
		"explicit merge key under a merge tag": {
			input: "x: &b {c: 1}\ny:\n  ? !<tag:yaml.org,2002:merge> <<\n  : *b\n",
			want: map[string]any{
				"x": map[string]any{"c": uint64(1)},
				"y": map[string]any{"c": uint64(1)},
			},
		},
		"anchored value under an integer tag on the next line": {
			input: "p: !<tag:yaml.org,2002:int> &k\n  5\nq: 1\n",
			want:  map[string]any{"p": 5, "q": uint64(1)},
		},
		"anchored flow mapping under a mapping tag": {
			input: "a: !<tag:yaml.org,2002:map> &x {b: c}\n",
			want:  map[string]any{"a": map[string]any{"b": "c"}},
		},
		"anchored flow sequence under a sequence tag": {
			input: "a: !<tag:yaml.org,2002:seq> &x [b]\n",
			want:  map[string]any{"a": []any{"b"}},
		},
		"integer in a flow sequence": {
			input: "a: [!<tag:yaml.org,2002:int> 3]\n",
			want:  map[string]any{"a": []any{3}},
		},
		"integer without content before a comma": {
			input: "{a: !<tag:yaml.org,2002:int> , b: c}\n",
			err:   "$.a: expected integer, got null",
		},
		"string of an explicit key without content": {
			input: "[? !<tag:yaml.org,2002:str> ]\n",
			want:  []any{map[string]any{"": nil}},
		},
		"unreserved name on a key": {
			input: "!<tag:yaml.org,2002:x> a: 1\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"unreserved name before an explicit key": {
			input: "!<tag:yaml.org,2002:x> ? a\n",
			err:   "mapping keys are not allowed after tag on the same line",
		},
		"local tag": {
			input: "a: !foo 3\n",
			want:  map[string]any{"a": "3"},
		},
		"verbatim tag of another prefix": {
			input: "a: !<tag:x> 3\n",
			want:  map[string]any{"a": "3"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for _, input := range []string{tc.input, shorthand.ReplaceAllString(tc.input, "!!$1")} {
				var got any

				err := niceyaml.NewSourceFromString(input).DecodeInto(t.Context(), &got)
				if tc.err != "" {
					require.ErrorContains(t, err, tc.err, input)

					continue
				}

				require.NoError(t, err, input)
				assert.Equal(t, tc.want, got, input)
			}
		})
	}

	t.Run("string without content before a later line", func(t *testing.T) {
		t.Parallel()

		// Go-yaml reads the verbatim tag as a local tag, so it reads the
		// lines after the tag as its content. The decode reads the empty
		// string beside the lines, as it does with the shorthand.
		tcs := map[string]struct {
			input string
			want  any
		}{
			"item": {
				input: "- !<tag:yaml.org,2002:str>\n- x\n",
				want:  []any{"", "x"},
			},
			"anchored nested item": {
				input: "m:\n- &y !<tag:yaml.org,2002:str>\n- x\n",
				want:  map[string]any{"m": []any{"", "x"}},
			},
		}

		for name, tc := range tcs {
			for _, input := range []string{tc.input, shorthand.ReplaceAllString(tc.input, "!!$1")} {
				var got any

				require.NoError(t, niceyaml.NewSourceFromString(input).DecodeInto(t.Context(), &got), name)
				assert.Equal(t, tc.want, got, name)
			}
		}
	})

	t.Run("string without content into a string pointer", func(t *testing.T) {
		t.Parallel()

		// The decoder keeps the empty string under the tag, where it
		// leaves a nil pointer for a null.
		for _, input := range []string{"a: !<tag:yaml.org,2002:str>\n", "a: !!str\n"} {
			var got map[string]*string

			require.NoError(t, niceyaml.NewSourceFromString(input).DecodeInto(t.Context(), &got), input)
			assert.Equal(t, map[string]*string{"a": new("")}, got, input)
		}
	})
}

func TestSource_DecodeInto_ReservedTagUnderSecondaryTagDirective(t *testing.T) {
	t.Parallel()

	// A %TAG directive that gives "!!" a custom prefix makes a reserved
	// name such as "!!map", "!!int", or "!!merge" a tag of that prefix. So
	// the text reads as the same text with "!!x" in place of the name.
	const prefix = "%TAG !! tag:a,2000:\n---\n"

	tcs := map[string]struct {
		input string
		want  any
		// The error, with its position, when the decode fails.
		err string
	}{
		"scalar under a mapping tag": {
			input: prefix + "!!map y\n",
			want:  "y",
		},
		"scalar under a set tag": {
			input: prefix + "!!set y\n",
			want:  "y",
		},
		"scalar under a sequence tag": {
			input: prefix + "!!seq y\n",
			want:  "y",
		},
		"scalar under an omap tag": {
			input: prefix + "!!omap y\n",
			want:  "y",
		},
		"flow sequence under a mapping tag": {
			input: prefix + "!!map [a]\n",
			want:  []any{"a"},
		},
		"flow mapping under a sequence tag": {
			input: prefix + "!!seq {a: 1}\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"block mapping under a mapping tag": {
			input: prefix + "!!map\na: 1\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"integer tag before a comma": {
			input: prefix + "[!!int , a]\n",
			want:  []any{"", "a"},
		},
		"bool tag before a comma": {
			input: prefix + "[!!bool , a]\n",
			want:  []any{"", "a"},
		},
		"sequence tag before a comma": {
			input: prefix + "[!!seq , a]\n",
			want:  []any{"", "a"},
		},
		"integer tag of a value without content in a flow mapping": {
			input: prefix + "{a: !!int }\n",
			want:  map[string]any{"a": ""},
		},
		"scalar under a merge tag": {
			input: prefix + "!!merge y\n",
			want:  "y",
		},
		"merge key under a merge tag": {
			input: prefix + "a: !!merge <<\n",
			want:  map[string]any{"a": "<<"},
		},
		"string tag on a flow mapping key": {
			input: prefix + "{!!str a: 1}\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"binary tag on a flow mapping key": {
			input: prefix + "{!!binary aGk=: 1}\n",
			want:  map[string]any{"aGk=": uint64(1)},
		},
		"binary tag": {
			input: prefix + "a: !!binary &k aGk=\n",
			want:  map[string]any{"a": "aGk="},
		},
		"null tag": {
			input: prefix + "!!null null\n",
			want:  "null",
		},
		"anchored flow mapping under a string tag": {
			input: prefix + "a: !!str &k {x: 1}\nd: 2\n",
			want:  map[string]any{"a": map[string]any{"x": uint64(1)}, "d": uint64(2)},
		},
		"anchored integer tag before a comma": {
			input: prefix + "[!!int &x , a]\n",
			want:  []any{"", "a"},
		},
		"integer tag of an explicit key before its colon": {
			input: prefix + "{? !!int : b}\n",
			want:  map[string]any{"": "b"},
		},
		"integer tag of a block key before its colon": {
			input: prefix + "!!int : b\n",
			want:  map[string]any{"": "b"},
		},
		"integer tag of a flow mapping key without content": {
			input: prefix + "{!!int , a: b}\n",
			want:  map[string]any{"": nil, "a": "b"},
		},
		"unreserved tag of a flow mapping key without content": {
			input: prefix + "{!!x , a: b}\n",
			want:  map[string]any{"": nil, "a": "b"},
		},
		"sequence tag before an anchor on an empty key": {
			input: prefix + "!!seq &a : 1\n",
			want:  map[string]any{"": uint64(1)},
		},
		"mapping tag before an anchor on an empty key": {
			input: prefix + "!!map &a : 1\n",
			want:  map[string]any{"": uint64(1)},
		},
		"set tag before an anchor on an empty key in a sequence": {
			input: prefix + "- !!set &a : 1\n",
			want:  []any{map[string]any{"": uint64(1)}},
		},
		"mapping tag before an anchor on a flow mapping": {
			input: prefix + "!!map &a {a: 1}\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"default prefix keeps the mapping tag": {
			input: "%TAG !! tag:yaml.org,2002:\n---\n!!map y\n",
			err:   "3:7: could not find map",
		},
		"default prefix keeps the integer tag": {
			input: "%TAG !! tag:yaml.org,2002:\n---\n[!!int , a]\n",
			err:   "3:2: $[0]: expected integer, got null",
		},
		"merge tag without the directive": {
			input: "!!merge y\n",
			err:   "1:9: could not find merge key",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var got any

			err := niceyaml.NewSourceFromString(tc.input).DecodeInto(t.Context(), &got)
			if tc.err != "" {
				require.EqualError(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("aliases to a tag over an alias to a binary scalar", func(t *testing.T) {
		t.Parallel()

		// The decoder reads the scalar under a !!binary tag of the
		// directive as text, and it shares that text at each alias, as it
		// does for !!str. Without the directive, the decoder reads the
		// scalar as bytes, and the aliases copy them past the limit.
		input := "b: &b !!binary " + strings.Repeat("A", 2000) + "\n" +
			"s: &s !foo *b\n" +
			"l: " + yamltest.FlowSequence("*s", 500) + "\n"

		var got any

		require.NoError(t, niceyaml.NewSourceFromString(prefix+input).DecodeInto(t.Context(), &got))

		err := niceyaml.NewSourceFromString(input).DecodeInto(t.Context(), &got)
		require.ErrorIs(t, err, niceyaml.ErrExcessiveAliasing)
	})
}

func TestSource_DecodeInto_TagDirectiveCoreHandle(t *testing.T) {
	t.Parallel()

	// A %TAG directive that maps a handle to "tag:yaml.org,2002:" makes
	// each tag of that handle a tag of the YAML core schema. So "!e!int"
	// names the tag that "!!int" names. So each input decodes as the same
	// text with "!!" in place of "!e!" and without the directive, or both
	// fail with the same error. Go-yaml reads such a tag as a local tag,
	// so it decodes "a: !e!int 3" as {a: "3"}.
	const prefix = "%TAG !e! tag:yaml.org,2002:\n---\n"

	tcs := map[string]struct {
		input string
		want  any
		// The error without its position, when the decode fails. The
		// position differs between the two texts.
		err string
	}{
		"integer": {
			input: "a: !e!int 3\n",
			want:  map[string]any{"a": 3},
		},
		"hexadecimal integer": {
			input: "x: !e!int 0x10\n",
			want:  map[string]any{"x": 16},
		},
		"binary": {
			input: "a: !e!binary aGk=\n",
			want:  map[string]any{"a": []byte("hi")},
		},
		"null": {
			input: "a: !e!null null\n",
			want:  map[string]any{"a": nil},
		},
		"boolean": {
			input: "a: !e!bool true\n",
			want:  map[string]any{"a": true},
		},
		"float": {
			input: "a: !e!float 1.5\n",
			want:  map[string]any{"a": 1.5},
		},
		"timestamp": {
			input: "a: !e!timestamp 2001-12-14\n",
			want:  map[string]any{"a": time.Date(2001, 12, 14, 0, 0, 0, 0, time.UTC)},
		},
		"string without content": {
			input: "a: !e!str\n",
			want:  map[string]any{"a": ""},
		},
		"anchored string of an explicit key without content": {
			input: "? &x !e!str\n: b\n",
			want:  map[string]any{"": "b"},
		},
		"anchored integer without content in a flow sequence": {
			input: "a: [!e!int &x ]\n",
			err:   "$.a[0]: expected integer, got null",
		},
		"integer tag of a block key without content": {
			input: "!e!int : b\n",
			err:   "$.null~: expected integer, got null",
		},
		"integer tag of a flow mapping key without content": {
			input: "{!e!int , a: b}\n",
			err:   "$.null~: expected integer, got null",
		},
		"integer without content before a comma": {
			input: "{a: !e!int , b: c}\n",
			err:   "$.a: expected integer, got null",
		},
		"integer in a flow sequence": {
			input: "a: [!e!int 3]\n",
			want:  map[string]any{"a": []any{3}},
		},
		"anchored flow mapping under a mapping tag": {
			input: "a: !e!map &x {b: c}\n",
			want:  map[string]any{"a": map[string]any{"b": "c"}},
		},
		"alias of a binary scalar": {
			input: "x: &b !e!binary aGk=\ny: *b\n",
			want:  map[string]any{"x": []byte("hi"), "y": []byte("hi")},
		},
		"anchored value under an integer tag on the next line": {
			input: "p: !e!int &k\n  5\nq: 1\n",
			want:  map[string]any{"p": 5, "q": uint64(1)},
		},
		"merge key under a merge tag": {
			input: "x: &b {c: 1}\ny:\n  !e!merge <<: *b\n",
			want: map[string]any{
				"x": map[string]any{"c": uint64(1)},
				"y": map[string]any{"c": uint64(1)},
			},
		},
		"explicit merge key under a merge tag": {
			input: "x: &b {c: 1}\ny:\n  ? !e!merge <<\n  : *b\n",
			want: map[string]any{
				"x": map[string]any{"c": uint64(1)},
				"y": map[string]any{"c": uint64(1)},
			},
		},
		"scalar under a mapping tag": {
			input: "a: !e!map b\n",
			err:   "could not find map",
		},
		"scalar under a sequence tag": {
			input: "a: !e!seq b\n",
			err:   "value is not allowed in this context",
		},
		"scalar under a merge tag": {
			input: "a: !e!merge <<\n",
			err:   "could not find merge key",
		},
		"integer without content": {
			input: "a: !e!int\n",
			err:   "$.a: expected integer, got null",
		},
		"anchored mapping under a string tag": {
			input: "a: !e!str &k {x: 1}\nd: 2\n",
			err:   "$.a: expected string, got mapping",
		},
		"unreserved name on a key": {
			input: "!e!x a: 1\n",
			want:  map[string]any{"a": uint64(1)},
		},
		"unreserved name on a scalar": {
			input: "a: !e!x 3\n",
			want:  map[string]any{"a": "3"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for _, input := range []string{prefix + tc.input, strings.ReplaceAll(tc.input, "!e!", "!!")} {
				var got any

				err := niceyaml.NewSourceFromString(input).DecodeInto(t.Context(), &got)
				if tc.err != "" {
					require.ErrorContains(t, err, tc.err, input)

					continue
				}

				require.NoError(t, err, input)
				assert.Equal(t, tc.want, got, input)
			}
		})
	}

	t.Run("string without content before a later line", func(t *testing.T) {
		t.Parallel()

		// Go-yaml reads "!e!str" as a local tag, so it reads the lines
		// after the tag as its content. The decode reads the empty string
		// beside the lines, as it does with "!!str".
		tcs := map[string]struct {
			input string
			want  any
		}{
			"next key": {
				input: "a: !e!str\nb: 1\n",
				want:  map[string]any{"a": "", "b": uint64(1)},
			},
			"anchored next key": {
				input: "a: &x !e!str\nb: 1\n",
				want:  map[string]any{"a": "", "b": uint64(1)},
			},
			"anchored next entry": {
				input: "- &x !e!str\n- a\n",
				want:  []any{"", "a"},
			},
		}

		for name, tc := range tcs {
			for _, input := range []string{prefix + tc.input, strings.ReplaceAll(tc.input, "!e!", "!!")} {
				var got any

				require.NoError(t, niceyaml.NewSourceFromString(input).DecodeInto(t.Context(), &got), name)
				assert.Equal(t, tc.want, got, name)
			}
		}
	})

	others := map[string]struct {
		input string
		// The value of each document.
		want []any
	}{
		"primary handle": {
			input: "%TAG ! tag:yaml.org,2002:\n---\na: !int 3\n",
			want:  []any{map[string]any{"a": 3}},
		},
		"non-specific tag under the primary handle": {
			input: "%TAG ! tag:yaml.org,2002:\n---\na: ! 3\n",
			want:  []any{map[string]any{"a": "3"}},
		},
		"handle of another prefix": {
			input: "%TAG !e! tag:a,2000:\n---\na: !e!int 3\n",
			want:  []any{map[string]any{"a": "3"}},
		},
		"document after a document end marker": {
			// The "..." ends the document that the directive governs, so
			// "!int" of the next document is a local tag.
			input: "%TAG ! tag:yaml.org,2002:\n---\na: !int 3\n...\nb: !int 4\n",
			want:  []any{map[string]any{"a": 3}, map[string]any{"b": "4"}},
		},
		// Only a named handle needs a directive.
		"local tag without a directive": {
			input: "a: !local 3\n",
			want:  []any{map[string]any{"a": "3"}},
		},
		"secondary handle without a directive": {
			input: "a: !!int 3\n",
			want:  []any{map[string]any{"a": 3}},
		},
		"verbatim tag without a directive": {
			input: "a: !<tag:x> 3\n",
			want:  []any{map[string]any{"a": "3"}},
		},
		"verbatim local tag without a directive": {
			input: "a: !<!bar> baz\n",
			want:  []any{map[string]any{"a": "baz"}},
		},
	}

	for name, tc := range others {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString(tc.input)
			docs := yamltest.AllDocuments(t, source, len(tc.want))

			for i, doc := range docs {
				var got any

				require.NoError(t, doc.DecodeInto(t.Context(), &got))
				assert.Equal(t, tc.want[i], got)
			}
		})
	}

	t.Run("alias inside its own anchor", func(t *testing.T) {
		t.Parallel()

		// A tag of the core prefix that keeps a null as a null reads the
		// alias inside its own anchor as a null, as the "!!" form does. A
		// "!!" tag under a custom prefix reads the null as "" instead.
		for _, tag := range []string{"!e!null", "!e!x"} {
			input := prefix + "a: &x " + tag + " *x\nb: *x\n"

			var got map[string]int

			require.NoError(t, niceyaml.NewSourceFromString(input).DecodeInto(t.Context(), &got), input)
			assert.Equal(t, map[string]int{"a": 0, "b": 0}, got, input)
		}
	})
}

func TestSource_File_ErrEncoding(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		opts  []niceyaml.SourceOption
		// The error the parse returns, with its details and its excerpt,
		// or "" when the text parses.
		err string
	}{
		"utf-8": {
			input: "name: caf\u00e9\n",
		},
		"utf-8 with a byte order mark": {
			input: "\ufeffname: caf\u00e9\n",
		},
		"latin-1 byte": {
			input: stringtest.LinesLF("name: caf\xe9", "port: 80"),
			opts:  []niceyaml.SourceOption{niceyaml.WithName("latin1.yaml")},
			err: stringtest.JoinLF(
				"latin1.yaml:1:10: byte 0xe9 is not UTF-8",
				"`-- encode the text as UTF-8",
				"",
				"   1 | name: caf\ufffd",
				"     |          ^",
				"   2 | port: 80",
			),
		},
		"latin-1 byte in a comment": {
			input: stringtest.LinesLF("# caf\xe9", "port: 80"),
			opts:  []niceyaml.SourceOption{niceyaml.WithName("latin1.yaml")},
			err: stringtest.JoinLF(
				"latin1.yaml:1:6: byte 0xe9 is not UTF-8",
				"`-- encode the text as UTF-8",
				"",
				"   1 | # caf\ufffd",
				"     |      ^",
				"   2 | port: 80",
			),
		},
		"latin-1 byte of a file": {
			input: "name: caf\xe9\n",
			opts:  []niceyaml.SourceOption{niceyaml.WithFilePath("latin1.yaml")},
			err: stringtest.JoinLF(
				"latin1.yaml:1:10: byte 0xe9 is not UTF-8",
				"`-- save the file as UTF-8",
				"",
				"   1 | name: caf\ufffd",
				"     |          ^",
			),
		},
		"latin-1 byte of a later document": {
			input: stringtest.LinesLF("a: 1", "---", "b: caf\xe9"),
			opts:  []niceyaml.SourceOption{niceyaml.WithName("latin1.yaml")},
			err: stringtest.JoinLF(
				"latin1.yaml:3:7: byte 0xe9 is not UTF-8",
				"`-- encode the text as UTF-8",
				"",
				"   1 | a: 1",
				"   2 | ---",
				"   3 | b: caf\ufffd",
				"     |       ^",
			),
		},
		"utf-16 byte order mark": {
			input: "\xff\xfen\x00:\x00 \x00a\x00\n\x00",
			opts:  []niceyaml.SourceOption{niceyaml.WithName("utf16.yaml")},
			err:   stringtest.JoinLF("utf16.yaml: text is UTF-16, not UTF-8", "`-- encode the text as UTF-8"),
		},
		"utf-16 without a byte order mark": {
			input: "\x00n\x00:",
			opts:  []niceyaml.SourceOption{niceyaml.WithFilePath("utf16.yaml")},
			err:   stringtest.JoinLF("utf16.yaml: file is UTF-16, not UTF-8", "`-- save the file as UTF-8"),
		},
		"utf-32 byte order mark": {
			input: "\xff\xfe\x00\x00n\x00\x00\x00",
			opts:  []niceyaml.SourceOption{niceyaml.WithName("utf32.yaml")},
			err:   stringtest.JoinLF("utf32.yaml: text is UTF-32, not UTF-8", "`-- encode the text as UTF-8"),
		},
		"utf-32 without a byte order mark": {
			input: "n\x00\x00\x00",
			opts:  []niceyaml.SourceOption{niceyaml.WithName("utf32.yaml")},
			err:   stringtest.JoinLF("utf32.yaml: text is UTF-32, not UTF-8", "`-- encode the text as UTF-8"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString(tc.input, tc.opts...)

			_, fileErr := source.File()
			if tc.err == "" {
				require.NoError(t, fileErr)

				return
			}

			require.ErrorIs(t, fileErr, niceyaml.ErrEncoding)
			require.NotErrorIs(t, fileErr, niceyaml.ErrSyntax)
			assert.True(t, niceyaml.IsInvalid(fileErr))
			assert.Equal(t, tc.err, niceyaml.FormatError(fileErr))

			// The whole text is one document that carries the error, and
			// the lines keep the text.
			doc := yamltest.AllDocuments(t, source, 1)[0]
			assert.Same(t, fileErr, doc.Err())
			assert.Nil(t, doc.AST())
			assert.Equal(t, source.Tokens(), doc.Tokens())
			assert.Equal(t, tc.input, source.Text())

			_, err := source.Document()
			assert.Same(t, fileErr, err)

			_, err = source.Decode[any](t.Context())
			require.ErrorIs(t, err, niceyaml.ErrEncoding)

			err = source.ValidateDocuments(t.Context(), niceyaml.NoValidator())
			require.ErrorIs(t, err, niceyaml.ErrEncoding)
		})
	}
}

func TestSource_File_ErrEncodingPastByteLimit(t *testing.T) {
	t.Parallel()

	source := niceyaml.NewSourceFromString("name: caf\xe9\n", niceyaml.WithName("big.yaml"), niceyaml.WithByteLimit(4))

	_, err := source.File()
	require.ErrorIs(t, err, niceyaml.ErrLimit)
	require.NotErrorIs(t, err, niceyaml.ErrEncoding)
	assert.Equal(t, "big.yaml: file is larger than 4 bytes", err.Error())
}

func TestSource_File_ErrEncodingLossyRead(t *testing.T) {
	t.Parallel()

	// The function strings.ToValidUTF8 puts one U+FFFD in place of each
	// run of bytes that UTF-8 does not allow. So the run of two reads as
	// one.
	text := "name: caf\xe9\xe9\n"

	_, err := niceyaml.NewSourceFromString(text).Decode[map[string]string](t.Context())
	require.ErrorIs(t, err, niceyaml.ErrEncoding)

	lossy := niceyaml.NewSourceFromString(strings.ToValidUTF8(text, "\ufffd"))

	got, err := lossy.Decode[map[string]string](t.Context())
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"name": "caf\ufffd"}, got)
}

func TestSource_File_ErrCharacter(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The message of the error, with the position of the character, or
		// "" when the text parses.
		err string
	}{
		"plain scalar": {
			input: "k: x\x01y\n",
			err:   "1:5: found character U+0001 that YAML does not allow",
		},
		"plain scalar after a tab": {
			input: "k:\tx\x01y\n",
			err:   "1:5: found character U+0001 that YAML does not allow",
		},
		"plain scalar after a byte order mark": {
			input: "\ufeffk: x\x01y\n",
			err:   "1:5: found character U+0001 that YAML does not allow",
		},
		"plain scalar after a multi-byte rune": {
			input: "k: \u00e9\x01\n",
			err:   "1:5: found character U+0001 that YAML does not allow",
		},
		"line comment": {
			input: "k: v # x\x01y\n",
			err:   "1:9: found character U+0001 that YAML does not allow",
		},
		"head comment": {
			input: "# x\x01y\nk: v\n",
			err:   "1:4: found character U+0001 that YAML does not allow",
		},
		"double-quoted scalar": {
			input: "k: \"x\x01y\"\n",
			err:   "1:6: found character U+0001 that YAML does not allow",
		},
		"multi-line double-quoted scalar": {
			input: "k: \"a\n  x\x01y\"\n",
			err:   "2:4: found character U+0001 that YAML does not allow",
		},
		"single-quoted scalar": {
			input: "k: 'x\x01y'\n",
			err:   "1:6: found character U+0001 that YAML does not allow",
		},
		"literal block": {
			input: "k: |\n  x\x01y\n",
			err:   "2:4: found character U+0001 that YAML does not allow",
		},
		"key": {
			input: "x\x01y: 1\n",
			err:   "1:2: found character U+0001 that YAML does not allow",
		},
		"tag": {
			input: "!t\x01 k: v\n",
			err:   "1:3: found character U+0001 that YAML does not allow",
		},
		"anchor": {
			input: "&a\x01 k: v\n",
			err:   "1:3: found character U+0001 that YAML does not allow",
		},
		"directive": {
			input: "%YAML 1.2\x01\n---\nk: v\n",
			err:   "1:10: found character U+0001 that YAML does not allow",
		},
		"flow sequence": {
			input: "k: [a, b\x01]\n",
			err:   "1:9: found character U+0001 that YAML does not allow",
		},
		"null in a plain scalar": {
			input: "k: x\x00y\n",
			err:   "1:5: found character U+0000 that YAML does not allow",
		},
		"escape in a plain scalar": {
			input: "k: x\x1by\n",
			err:   "1:5: found character U+001B that YAML does not allow",
		},
		"delete in a plain scalar": {
			input: "k: x\x7fy\n",
			err:   "1:5: found character U+007F that YAML does not allow",
		},
		"c1 control in a plain scalar": {
			input: "k: x\u0080y\n",
			err:   "1:5: found character U+0080 that YAML does not allow",
		},
		"noncharacter in a plain scalar": {
			input: "k: x\ufffey\n",
			err:   "1:5: found character U+FFFE that YAML does not allow",
		},
		"delete in an unterminated double-quoted scalar": {
			input: "k: \"x\x7f\n",
			err:   "1:4: could not find end character of double-quoted text",
		},
		"c1 control in an unterminated single-quoted scalar": {
			input: "k: 'x\u0080\n",
			err:   "1:4: could not find end character of single-quoted text",
		},
		"non-c0 characters in a double-quoted scalar": {
			input: "k: \"x\x7f\u0080\ufffe\uffffy\"\n",
		},
		"non-c0 characters in a single-quoted scalar": {
			input: "k: 'x\x7f\u0080\ufffe\uffffy'\n",
		},
		"tab in a double-quoted scalar": {
			input: "k: \"x\ty\"\n",
		},
		"tab in a single-quoted scalar": {
			input: "k: 'x\ty'\n",
		},
		"tab in a plain scalar": {
			input: "k: x\ty\n",
		},
		"tab in a literal block": {
			input: "k: |\n  x\ty\n",
		},
		"next line in a plain scalar": {
			input: "k: x\u0085y\n",
		},
		"byte order mark in a plain scalar": {
			input: "k: x\ufeffy\n",
		},
		"escape of a control character": {
			input: "k: \"x\\x01y\"\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := niceyaml.NewSourceFromString(tc.input).File()
			if tc.err == "" {
				require.NoError(t, err)

				return
			}

			require.ErrorIs(t, err, niceyaml.ErrSyntax)
			require.NotErrorIs(t, err, niceyaml.ErrEncoding)
			assert.True(t, niceyaml.IsInvalid(err))
			assert.Equal(t, tc.err, err.Error())
		})
	}
}

func TestSource_File_ErrCharacterExcerpt(t *testing.T) {
	t.Parallel()

	_, err := niceyaml.NewSourceFromString("a: 1\nk: x\x01y\n", niceyaml.WithName("c.yaml")).File()
	require.ErrorIs(t, err, niceyaml.ErrSyntax)
	assert.Equal(t, stringtest.JoinLF(
		"c.yaml:2:5: found character U+0001 that YAML does not allow",
		"",
		"   1 | a: 1",
		"   2 | k: x\u2401y",
		"     |     ^",
	), niceyaml.FormatError(err))
}

func TestSource_AllDocuments_ErrCharacter(t *testing.T) {
	t.Parallel()

	source := niceyaml.NewSourceFromString("a: 1\n---\nk: x\x01y\n")

	docs := yamltest.AllDocuments(t, source, 2)
	require.NoError(t, docs[0].Err())
	require.ErrorIs(t, docs[1].Err(), niceyaml.ErrSyntax)
	assert.Equal(t, "3:5: found character U+0001 that YAML does not allow", docs[1].Err().Error())

	// A byte order mark before a later header does not move the column.
	source = niceyaml.NewSourceFromString("a: 1\n\ufeff---\nk: x\x01y\n")

	docs = yamltest.AllDocuments(t, source, 2)
	require.NoError(t, docs[0].Err())
	assert.Equal(t, "3:5: found character U+0001 that YAML does not allow", docs[1].Err().Error())
}

func TestSource_File_ErrCharacterNotUTF8(t *testing.T) {
	t.Parallel()

	// The encoding check runs first, so the text fails whole.
	_, err := niceyaml.NewSourceFromString("k: \x01\xff\n").File()
	require.ErrorIs(t, err, niceyaml.ErrEncoding)
	require.NotErrorIs(t, err, niceyaml.ErrSyntax)
	assert.Equal(t, "1:5: byte 0xff is not UTF-8", err.Error())
}

func TestSource_AllDocuments(t *testing.T) {
	t.Parallel()

	t.Run("file with a syntax error holds every document", func(t *testing.T) {
		t.Parallel()

		source := niceyaml.NewSourceFromString(
			stringtest.LinesLF(
				"a: 1",
				"---",
				"b: 2",
				"---",
				"a: [",
				"---",
				"c: 3",
			),
			niceyaml.WithName("cfg.yaml"),
		)

		_, fileErr := source.File()
		require.EqualError(t, fileErr, "cfg.yaml:5:4: "+unclosedSequence)

		// Documents returns the document that did not parse beside the
		// others, with its error on the Node.
		assert.Same(t, fileErr, yamltest.Documents(t, source, 4)[2].Err())

		all := yamltest.AllDocuments(t, source, 4)

		require.NoError(t, all[0].Err())
		require.NoError(t, all[1].Err())
		assert.Same(t, fileErr, all[2].Err())
		require.NoError(t, all[3].Err())

		// The document below the one that did not parse decodes.
		last, err := all[3].Decode[map[string]int](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]int{"c": 3}, last)
	})

	t.Run("anchor without a value before a header or a marker", func(t *testing.T) {
		t.Parallel()

		// The anchor holds a null in the document above the header or the
		// marker, and each document decodes.
		tcs := map[string]struct {
			input string
			want  []any
		}{
			"root anchor before a header": {
				input: "&x\n---\nc: 1\n",
				want:  []any{nil, map[string]any{"c": uint64(1)}},
			},
			"root anchor before a marker": {
				input: "&x\n...\n",
				want:  []any{nil},
			},
			"anchor after a tag in a sequence": {
				input: "- !t &x\n---\n",
				want:  []any{[]any{nil}, nil},
			},
			"anchor after a tag in a mapping": {
				input: "b: !t &x\n---\nc: 1\n",
				want:  []any{map[string]any{"b": nil}, map[string]any{"c": uint64(1)}},
			},
			"anchor of an explicit key": {
				input: "? &x\n---\n",
				want:  []any{map[string]any{"null": nil}, nil},
			},
			"anchor of the value of an explicit key": {
				input: "? a\n: &x\n---\n",
				want:  []any{map[string]any{"a": nil}, nil},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				all := yamltest.AllDocuments(t, niceyaml.NewSourceFromString(tc.input), len(tc.want))

				for i, doc := range all {
					got, err := doc.Decode[any](t.Context())
					require.NoError(t, err)
					assert.Equal(t, tc.want[i], got, "document %d", i)
				}
			})
		}
	})

	t.Run("two documents that parse together return one syntax error", func(t *testing.T) {
		t.Parallel()

		// The directive after the first document keeps the header in the
		// parse of that document.
		source := niceyaml.NewSourceFromString(stringtest.LinesLF("---", "%YAML 1.2", "---", "b: ["))

		all := yamltest.AllDocuments(t, source, 2)

		require.ErrorIs(t, all[0].Err(), niceyaml.ErrSyntax)
		assert.Same(t, all[0].Err(), all[1].Err())

		// ValidateDocuments reports the error both documents return once.
		assert.Same(t, all[0].Err(), source.ValidateDocuments(t.Context(), niceyaml.NoValidator()))

		// The one error is bound to the document that holds its location,
		// whichever of the two returns it.
		var cfg map[string]any

		bound := yamltest.RequireSourceError(t, all[0].DecodeInto(t.Context(), &cfg))
		assert.Same(t, all[1], yamltest.BoundDocument(t, bound))
	})

	t.Run("each syntax error is bound to the document that holds it", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			input string
			// The index of the document each syntax error of the file is
			// bound to, in file order.
			want []int
		}{
			"only document": {
				input: "a: [1\n",
				want:  []int{0},
			},
			"first of three": {
				input: stringtest.LinesLF(
					"a: [1",
					"---",
					"b: 2",
					"---",
					"c: 3",
				),
				want: []int{0},
			},
			"second of three": {
				input: stringtest.LinesLF(
					"a: 1",
					"---",
					"b: [1, 2",
					"---",
					"c: 3",
				),
				want: []int{1},
			},
			"last of three": {
				input: stringtest.LinesLF(
					"a: 1",
					"---",
					"b: 2",
					"---",
					"c: [3",
				),
				want: []int{2},
			},
			"first and last of three": {
				input: stringtest.LinesLF(
					"a: [1",
					"---",
					"b: 2",
					"---",
					"c: [3",
				),
				want: []int{0, 2},
			},
			"second of two that a directive joins": {
				input: stringtest.LinesLF("---", "%YAML 1.2", "---", "b: [1"),
				want:  []int{1},
			},
			"first of two that a directive joins": {
				input: stringtest.LinesLF("a: 1", "%YAML 1.2", "---", "b: [1"),
				want:  []int{0},
			},
			"second of two that a directive joins below another": {
				input: stringtest.LinesLF(
					"k: 1",
					"---",
					"%YAML 1.2",
					"---",
					"b: [1",
					"---",
					"c: 2",
				),
				want: []int{2},
			},
			"each of two documents around an anchor without a value": {
				input: stringtest.LinesLF("a: [1", "b: &x", "---", "c: [1"),
				want:  []int{0, 1},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				source := niceyaml.NewSourceFromString(tc.input)

				_, err := source.File()
				require.ErrorIs(t, err, niceyaml.ErrSyntax)

				docs := source.AllDocuments()

				var got []int

				for bound := range niceyaml.Bindings(err) {
					doc := yamltest.BoundDocument(t, bound)
					assert.Same(t, yamltest.BoundNode(t, bound), doc)
					assert.Same(t, docs[doc.DocumentIndex()], doc)
					assert.Same(t, error(bound), doc.Err(), "the document returns the error bound to it")
					assert.True(t, doc.Span().Contains(yamltest.RangeOf(t, bound).Start.Line))

					got = append(got, doc.DocumentIndex())
				}

				assert.Equal(t, tc.want, got)
			})
		}
	})

	t.Run("a syntax error past two joined documents binds in the later one", func(t *testing.T) {
		t.Parallel()

		// The error lies at the "---" that ends the quoted scalar, which
		// opens a document of its own.
		source := niceyaml.NewSourceFromString(stringtest.LinesLF(
			"a: 1",
			"%YAML 1.2",
			"---",
			`b: "x`,
			"---",
			"c: 1",
		))

		docs := yamltest.AllDocuments(t, source, 3)

		err := docs[0].Err()
		require.ErrorIs(t, err, niceyaml.ErrSyntax)
		assert.Same(t, err, docs[1].Err())
		require.NoError(t, docs[2].Err())

		bound := yamltest.RequireSourceError(t, err)
		assert.Equal(t, docs[2].Span().Start, yamltest.RangeOf(t, bound).Start.Line)
		assert.Same(t, docs[1], yamltest.BoundDocument(t, bound))
	})

	t.Run("File and AllDocuments from two goroutines return the bound error", func(t *testing.T) {
		t.Parallel()

		// Binding a syntax error to its document writes to the error. The
		// race detector fails the test when one goroutine reads the error
		// File returned while the other still builds the documents.
		for range 20 {
			source := niceyaml.NewSourceFromString(stringtest.LinesLF(
				"a: 1",
				"---",
				"b: [1, 2",
				"---",
				"c: 3",
			))

			var (
				wg                 sync.WaitGroup
				fromFile, fromDocs *niceyaml.Node
			)

			wg.Go(func() {
				_, err := source.File()

				for bound := range niceyaml.Bindings(err) {
					fromFile, _ = bound.Document()
				}
			})

			wg.Go(func() {
				for bound := range niceyaml.Bindings(source.AllDocuments()[1].Err()) {
					fromDocs, _ = bound.Document()
				}
			})

			wg.Wait()

			require.NotNil(t, fromFile)
			assert.Same(t, fromFile, fromDocs)
			assert.Same(t, source.AllDocuments()[1], fromFile)
		}
	})
}

// unclosedSequence is the message of the syntax error for a flow sequence
// with no "]".
const unclosedSequence = "sequence end token ']' not found"

func TestSource_Documents_CollectErrors(t *testing.T) {
	t.Parallel()

	// A caller that reports on each document collects the error of every
	// document Documents returns, parsed or not.
	tolerant := func(t *testing.T, source *niceyaml.Source, wrap func(error) error) error {
		t.Helper()

		var errs []error

		for _, doc := range source.Documents() {
			_, err := doc.Decode[map[string]any](t.Context())
			if err != nil {
				errs = append(errs, wrap(err))
			}
		}

		return errors.Join(errs...)
	}

	// A caller that needs the whole file to parse returns the error of
	// File, and decodes each document Documents returns otherwise.
	strict := func(t *testing.T, source *niceyaml.Source, wrap func(error) error) error {
		t.Helper()

		_, err := source.File()
		if err != nil {
			return wrap(err)
		}

		return tolerant(t, source, wrap)
	}

	wraps := map[string]func(error) error{
		"as returned": func(err error) error { return err },
		"wrapped":     func(err error) error { return fmt.Errorf("load: %w", err) },
	}

	tcs := map[string]struct {
		input string
		// The message of each binding the strict caller collects.
		strict []string
		// The message of each binding a loop over Documents collects.
		tolerant []string
	}{
		"file that parses": {input: stringtest.LinesLF("a: 1", "---", "b: 2")},
		"one syntax error": {
			input: stringtest.LinesLF(
				"a: 1",
				"---",
				"b: 2",
				"---",
				"a: [",
				"---",
				"c: 3",
			),
			strict:   []string{"cfg.yaml:5:4: " + unclosedSequence},
			tolerant: []string{"cfg.yaml:5:4: " + unclosedSequence},
		},
		"two syntax errors": {
			input: stringtest.LinesLF(
				"a: [",
				"---",
				"b: 1",
				"---",
				"c: [",
			),
			strict:   []string{"cfg.yaml:1:4: " + unclosedSequence, "cfg.yaml:5:4: " + unclosedSequence},
			tolerant: []string{"cfg.yaml:1:4: " + unclosedSequence, "cfg.yaml:5:4: " + unclosedSequence},
		},
		// The directive keeps the header in the parse of the document
		// above it, so both documents return the one error.
		"syntax error two documents share": {
			input:    stringtest.LinesLF("---", "%YAML 1.2", "---", "b: ["),
			strict:   []string{"cfg.yaml:4:4: " + unclosedSequence},
			tolerant: []string{"cfg.yaml:4:4: " + unclosedSequence, "cfg.yaml:4:4: " + unclosedSequence},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for wrapName, wrap := range wraps {
				t.Run(wrapName, func(t *testing.T) {
					t.Parallel()

					source := niceyaml.NewSourceFromString(tc.input, niceyaml.WithName("cfg.yaml"))

					// Each binding reads as one line of the message.
					err := strict(t, source, wrap)
					assert.Equal(t, tc.strict, bindingMessages(err))
					assert.Len(t, messageLines(err), len(tc.strict))

					err = tolerant(t, source, wrap)
					assert.Equal(t, tc.tolerant, bindingMessages(err))
					assert.Len(t, messageLines(err), len(tc.tolerant))
				})
			}
		})
	}
}

// messageLines returns the lines of the message of err, which are none for
// a nil err.
func messageLines(err error) []string {
	if err == nil {
		return nil
	}

	return strings.Split(err.Error(), "\n")
}

func TestSource_AllDocuments_SyntaxError(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The syntax error of each document in file order, empty for a
		// document that parsed.
		want []string
		// The lines each document covers.
		spans []position.Span
	}{
		"verbatim tag without its closing bracket": {
			input: "a: !<a b\n",
			want:  []string{"f.yaml:1:4: found invalid verbatim tag \"!<a\""},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"empty verbatim tag": {
			input: "a: !<> b\n",
			want:  []string{"f.yaml:1:4: found invalid verbatim tag \"!<>\""},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"verbatim tag with text after its closing bracket": {
			input: "a: !<a>x b\n",
			want:  []string{"f.yaml:1:4: found invalid verbatim tag \"!<a>x\""},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"verbatim tag without its closing bracket in a flow sequence": {
			input: "[!<a b]\n",
			want:  []string{"f.yaml:1:2: found invalid verbatim tag \"!<a\""},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"verbatim tag with text after its closing bracket in a flow sequence": {
			input: "[!<a>x, y]\n",
			want:  []string{"f.yaml:1:2: found invalid verbatim tag \"!<a>x\""},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"verbatim tag that a bracket cuts in a flow sequence": {
			input: "[!<a] b]\n",
			want:  []string{"f.yaml:1:2: found invalid verbatim tag \"!<a]\""},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"verbatim tag that a comma cuts in a flow sequence": {
			input: "[!<a, b]\n",
			want:  []string{"f.yaml:1:2: found invalid verbatim tag \"!<a,\""},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"verbatim tag with a comma and text after its closing bracket in a flow sequence": {
			input: "[!<a,b>x, y]\n",
			want:  []string{"f.yaml:1:2: found invalid verbatim tag \"!<a,b>x\""},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"verbatim tag without its closing bracket before a quoted hash after a map tag": {
			// The scan of the plain value must not take the line as text.
			input: "!!map a: 1\n      [!<tag:x,'b # c']: 2\n",
			want:  []string{"f.yaml:2:8: found invalid verbatim tag \"!<tag:x,'b\""},
			spans: []position.Span{position.NewSpan(0, 2)},
		},
		"verbatim tag with a blank before its closing bracket and a quoted hash after a map tag": {
			input: "!!map a: 1\n      [!<tag:x,'b c> # d']: 2\n",
			want:  []string{"f.yaml:2:8: found invalid verbatim tag \"!<tag:x,'b\""},
			spans: []position.Span{position.NewSpan(0, 2)},
		},
		"verbatim tag with text after its closing bracket and a quoted hash after a map tag": {
			input: "!!map a: 1\n      [!<tag:x,'b>c # d']: 2\n",
			want:  []string{"f.yaml:2:8: found invalid verbatim tag \"!<tag:x,'b>c\""},
			spans: []position.Span{position.NewSpan(0, 2)},
		},
		"verbatim tag with a quote that a URI cannot hold and a quoted hash after a map tag": {
			input: "!!map a: 1\n      [!<tag:x\",,'b> # },'b]: 2\n",
			want:  []string{"f.yaml:2:8: found invalid verbatim tag \"!<tag:x\\\",,'b>\""},
			spans: []position.Span{position.NewSpan(0, 2)},
		},
		"verbatim tag without its closing bracket before a line break": {
			input: "a: !<a\n",
			want:  []string{"f.yaml:1:4: found invalid verbatim tag \"!<a\""},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"empty verbatim tag before the end of a flow sequence": {
			input: "[!<>]\n",
			want:  []string{"f.yaml:1:2: found invalid verbatim tag \"!<>\""},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"verbatim tag without its closing bracket at the end of the input": {
			input: "a: !<a",
			want:  []string{"f.yaml:1:4: found invalid verbatim tag \"!<a\""},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"verbatim tag with two closing brackets": {
			input: "a: !<a>> b\n",
			want:  []string{"f.yaml:1:4: found invalid verbatim tag \"!<a>>\""},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"verbatim tag with an opening bracket": {
			input: "a: !<a<b> c\n",
			want:  []string{"f.yaml:1:4: found invalid verbatim tag \"!<a<b>\""},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"verbatim tag with a bad escape": {
			input: "a: !<a%zz> b\n",
			want:  []string{"f.yaml:1:4: found invalid verbatim tag \"!<a%zz>\""},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"verbatim tag that a tab cuts": {
			input: "a: !<a\tb> c\n",
			want:  []string{"f.yaml:1:4: found invalid verbatim tag \"!<a\""},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"verbatim tag with a comment marker after its closing bracket": {
			input: "a: !<a>#c\n",
			want:  []string{"f.yaml:1:4: found invalid verbatim tag \"!<a>#c\""},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"verbatim tag with a colon after its closing bracket": {
			input: "!<a>: b\n",
			want:  []string{"f.yaml:1:1: found invalid verbatim tag \"!<a>:\""},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"verbatim tag with a colon after its closing bracket in a flow mapping": {
			input: "{!<a>: b}\n",
			want:  []string{"f.yaml:1:2: found invalid verbatim tag \"!<a>:\""},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"verbatim non-specific tag": {
			input: "- !<!> foo\n",
			want:  []string{"f.yaml:1:3: found invalid verbatim tag \"!<!>\""},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"verbatim tag without a scheme": {
			input: "- !<$:?> bar\n",
			want:  []string{"f.yaml:1:3: found invalid verbatim tag \"!<$:?>\""},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"verbatim tag without a colon": {
			input: "a: !<a> b\n",
			want:  []string{"f.yaml:1:4: found invalid verbatim tag \"!<a>\""},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"verbatim non-specific tag on an implicit key": {
			input: "!<!> a: b\n",
			want:  []string{"f.yaml:1:1: found invalid verbatim tag \"!<!>\""},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tag directive with a prefix without a scheme": {
			input: "%TAG !e! foo/\n---\na: !e!x 1\n",
			want:  []string{"f.yaml:1:10: found invalid %TAG prefix \"foo/\""},
			spans: []position.Span{position.NewSpan(0, 3)},
		},
		"tag directive of the primary handle with a prefix without a scheme": {
			input: "%TAG ! foo/\n---\na: !x 1\n",
			want:  []string{"f.yaml:1:8: found invalid %TAG prefix \"foo/\""},
			spans: []position.Span{position.NewSpan(0, 3)},
		},
		"tag shorthand with a rune that is not a URI character under a named handle": {
			input: "%TAG !e! tag:x,2000:\n---\na: !e!café 1\n",
			want:  []string{"f.yaml:3:4: found invalid tag \"!e!café\""},
			spans: []position.Span{position.NewSpan(0, 3)},
		},
		"tag shorthand with a less-than sign under a named handle": {
			input: "%TAG !e! tag:x,2000:\n---\na: !e!a<b 1\n",
			want:  []string{"f.yaml:3:4: found invalid tag \"!e!a<b\""},
			spans: []position.Span{position.NewSpan(0, 3)},
		},
		"tag shorthand with a greater-than sign under a named handle": {
			input: "%TAG !e! tag:x,2000:\n---\na: !e!a>b 1\n",
			want:  []string{"f.yaml:3:4: found invalid tag \"!e!a>b\""},
			spans: []position.Span{position.NewSpan(0, 3)},
		},
		"tag shorthand with an exclamation mark in its suffix": {
			input: "%TAG !e! tag:x,2000:\n---\na: !e!a!b 1\n",
			want:  []string{"f.yaml:3:4: found invalid tag \"!e!a!b\""},
			spans: []position.Span{position.NewSpan(0, 3)},
		},
		"tag shorthand with a comma in block context": {
			input: "%TAG !e! tag:x,2000:\n---\na: !e!a,b 1\n",
			want:  []string{"f.yaml:3:4: found invalid tag \"!e!a,b\""},
			spans: []position.Span{position.NewSpan(0, 3)},
		},
		"named tag handle without a suffix": {
			input: "%TAG !e! tag:x,2000:\n---\na: !e! 1\n",
			want:  []string{"f.yaml:3:4: found invalid tag \"!e!\""},
			spans: []position.Span{position.NewSpan(0, 3)},
		},
		"tag shorthand with a percent sign without hex digits under a named handle": {
			input: "%TAG !e! tag:x,2000:\n---\na: !e!a%zz 1\n",
			want:  []string{"f.yaml:3:4: found invalid tag \"!e!a%zz\""},
			spans: []position.Span{position.NewSpan(0, 3)},
		},
		"tag shorthand with a bracket in a flow sequence": {
			input: "%TAG !e! tag:x,2000:\n---\n[!e!a[b]\n",
			want:  []string{"f.yaml:3:2: found invalid tag \"!e!a[b\""},
			spans: []position.Span{position.NewSpan(0, 3)},
		},
		"tag shorthand with a rune that is not a URI character": {
			input: "a: !café 1\n",
			want:  []string{"f.yaml:1:4: found invalid tag \"!café\""},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"secondary tag handle with a less-than sign in its suffix": {
			input: "a: !!a<b 1\n",
			want:  []string{"f.yaml:1:4: found invalid tag \"!!a<b\""},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tag shorthand with a percent sign without hex digits": {
			input: "a: !a%zz 1\n",
			want:  []string{"f.yaml:1:4: found invalid tag \"!a%zz\""},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tag shorthand with a percent sign and one hex digit": {
			input: "a: !a%4 1\n",
			want:  []string{"f.yaml:1:4: found invalid tag \"!a%4\""},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tag shorthand with a bracket in block context": {
			input: "a: !a[b 1\n",
			want:  []string{"f.yaml:1:4: found invalid tag \"!a[b\""},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"secondary tag handle without a suffix": {
			input: "a: !! 1\n",
			want:  []string{"f.yaml:1:4: found invalid tag \"!!\""},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tag directive with a prefix that holds a greater-than sign": {
			input: "%TAG !e! tag:a>b:\n---\na: !e!x 1\n",
			want:  []string{"f.yaml:1:10: found invalid %TAG prefix \"tag:a>b:\""},
			spans: []position.Span{position.NewSpan(0, 3)},
		},
		"tag directive with a prefix that holds a percent sign without hex digits": {
			input: "%TAG !e! tag:x%zz:\n---\na: !e!x 1\n",
			want:  []string{"f.yaml:1:10: found invalid %TAG prefix \"tag:x%zz:\""},
			spans: []position.Span{position.NewSpan(0, 3)},
		},
		"tag directive with a prefix that holds a rune that is not a URI character": {
			input: "%TAG !e! tag:café:\n---\na: !e!x 1\n",
			want:  []string{"f.yaml:1:10: found invalid %TAG prefix \"tag:café:\""},
			spans: []position.Span{position.NewSpan(0, 3)},
		},
		"tag directive with a local prefix that holds a less-than sign": {
			input: "%TAG !e! !a<b\n---\na: !e!x 1\n",
			want:  []string{"f.yaml:1:10: found invalid %TAG prefix \"!a<b\""},
			spans: []position.Span{position.NewSpan(0, 3)},
		},
		"tag directive with a double-quoted prefix": {
			input: "%TAG !e! \"tag:x:\"\n---\na: !e!x 1\n",
			want:  []string{"f.yaml:1:10: found invalid %TAG prefix \"\\\"tag:x:\\\"\""},
			spans: []position.Span{position.NewSpan(0, 3)},
		},
		"tag directive with a single-quoted prefix": {
			input: "%TAG !e! 'tag:x:'\n---\na: !e!x 1\n",
			want:  []string{"f.yaml:1:10: found invalid %TAG prefix \"'tag:x:'\""},
			spans: []position.Span{position.NewSpan(0, 3)},
		},
		"tag directive with a dash after a tab": {
			// The tab ends the handle, so the "-" is the prefix and not a
			// sequence entry.
			input: "%TAG !e!\t-\n---\na: 1\n",
			want:  []string{"f.yaml:1:10: found invalid %TAG prefix \"-\""},
			spans: []position.Span{position.NewSpan(0, 3)},
		},
		"only document": {
			input: "a: [\n",
			want:  []string{"f.yaml:1:4: " + unclosedSequence},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"first of two": {
			input: stringtest.LinesLF("a: [", "---", "b: 1"),
			want:  []string{"f.yaml:1:4: " + unclosedSequence, ""},
			spans: []position.Span{position.NewSpan(0, 1), position.NewSpan(1, 3)},
		},
		"last of three": {
			input: stringtest.LinesLF(
				"a: 1",
				"---",
				"b: 2",
				"---",
				"c: [",
			),
			want:  []string{"", "", "f.yaml:5:4: " + unclosedSequence},
			spans: []position.Span{position.NewSpan(0, 1), position.NewSpan(1, 3), position.NewSpan(3, 5)},
		},
		"second and fourth of five": {
			input: stringtest.LinesLF(
				"a: 1",
				"---",
				"b: [",
				"---",
				"c: 3",
				"---",
				"d: @x",
				"---",
				"e: 5",
			),
			want: []string{
				"",
				"f.yaml:3:4: " + unclosedSequence,
				"",
				"f.yaml:7:4: '@' is a reserved character",
				"",
			},
			spans: []position.Span{
				position.NewSpan(0, 1),
				position.NewSpan(1, 3),
				position.NewSpan(3, 5),
				position.NewSpan(5, 7),
				position.NewSpan(7, 9),
			},
		},
		"unclosed quote ends at the next header": {
			input: stringtest.LinesLF(`a: "x`, "---", "b: 2"),
			want:  []string{"f.yaml:2:1: found unexpected document separator", ""},
			spans: []position.Span{position.NewSpan(0, 1), position.NewSpan(1, 3)},
		},
		"document without a header after an end marker": {
			input: stringtest.LinesLF(
				"a: 1",
				"...",
				"b: [",
				"...",
				"c: 3",
			),
			want:  []string{"", "f.yaml:3:4: " + unclosedSequence, ""},
			spans: []position.Span{position.NewSpan(0, 2), position.NewSpan(2, 4), position.NewSpan(4, 5)},
		},
		"comment and directive above the header": {
			input: stringtest.LinesLF(
				"a: 1",
				"...",
				"# top",
				"%YAML 1.2",
				"---",
				"b: [",
				"---",
				"c: 3",
			),
			want:  []string{"", "f.yaml:6:4: " + unclosedSequence, ""},
			spans: []position.Span{position.NewSpan(0, 2), position.NewSpan(2, 6), position.NewSpan(6, 8)},
		},
		"repeated version directive after a comment line": {
			input: stringtest.LinesLF("%YAML 1.2", "# c", "%YAML 1.2", "---", "a: 1"),
			want:  []string{"f.yaml:3:7: YAML version has already been specified"},
			spans: []position.Span{position.NewSpan(0, 5)},
		},
		"directive that no document follows": {
			input: stringtest.LinesLF("a: 1", "...", "%YAML 1.2"),
			want:  []string{"", "f.yaml:3:1: unexpected directive value. document not started"},
			spans: []position.Span{position.NewSpan(0, 2), position.NewSpan(2, 3)},
		},
		// The document of the anchor parses on its own, so the error of
		// the document after it does not fail it.
		"header after an anchor with no value": {
			input: stringtest.LinesLF(
				"a: &x",
				"---",
				"b: [",
				"---",
				"c: 3",
			),
			want:  []string{"", "f.yaml:3:4: " + unclosedSequence, ""},
			spans: []position.Span{position.NewSpan(0, 1), position.NewSpan(1, 3), position.NewSpan(3, 5)},
		},
		"header after a root anchor with no value": {
			input: stringtest.LinesLF("&x", "---", "b: [", "---", "c: 3"),
			want:  []string{"", "f.yaml:3:4: " + unclosedSequence, ""},
			spans: []position.Span{position.NewSpan(0, 1), position.NewSpan(1, 3), position.NewSpan(3, 5)},
		},
		"header after an item anchor with no value": {
			input: stringtest.LinesLF("- &x", "---", "b: [", "---", "c: 3"),
			want:  []string{"", "f.yaml:3:4: " + unclosedSequence, ""},
			spans: []position.Span{position.NewSpan(0, 1), position.NewSpan(1, 3), position.NewSpan(3, 5)},
		},
		"header after a tagged anchor with no value": {
			input: stringtest.LinesLF("a: !t &x", "---", "b: [", "---", "c: 3"),
			want:  []string{"", "f.yaml:3:4: " + unclosedSequence, ""},
			spans: []position.Span{position.NewSpan(0, 1), position.NewSpan(1, 3), position.NewSpan(3, 5)},
		},
		"header after an explicit key anchor with no value": {
			input: stringtest.LinesLF("? &x", "---", "b: [", "---", "c: 3"),
			want:  []string{"", "f.yaml:3:4: " + unclosedSequence, ""},
			spans: []position.Span{position.NewSpan(0, 1), position.NewSpan(1, 3), position.NewSpan(3, 5)},
		},
		"header after a comment below an anchor with no value": {
			input: stringtest.LinesLF("a: &x", "# c", "---", "b: [", "---", "c: 3"),
			want:  []string{"", "f.yaml:4:4: " + unclosedSequence, ""},
			spans: []position.Span{position.NewSpan(0, 1), position.NewSpan(1, 4), position.NewSpan(4, 6)},
		},
		// A tab separates a key inside a flow collection, but it cannot
		// indent a block key or a line of a flow collection.
		"tab that indents a block key": {
			input: "\tb: 2\n",
			want:  []string{"f.yaml:1:2: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tab that indents a quoted block key": {
			input: "\t\"b\": 2\n",
			want:  []string{"f.yaml:1:2: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tab that indents a tagged block key": {
			input: "\t!t b: 2\n",
			want:  []string{"f.yaml:1:2: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tab that indents an alias block key": {
			input: "\t*x : 2\n",
			want:  []string{"f.yaml:1:2: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tab that indents an empty tagged block key": {
			input: "\t!!null : a\n",
			want:  []string{"f.yaml:1:2: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tab that indents a tagged and anchored quoted block key": {
			input: "\t!t &x \"b\": 1\n",
			want:  []string{"f.yaml:1:2: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"space and a tab that indent a quoted block key": {
			input: " \t\"b\": 2\n",
			want:  []string{"f.yaml:1:3: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tab that indents a quoted block key after a sequence entry": {
			input: "- \t\"b\": 2\n",
			want:  []string{"f.yaml:1:4: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tab that indents a flow sequence block key": {
			input: "\t[a]: 1\n",
			want:  []string{"f.yaml:1:2: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tab that indents a flow mapping block key": {
			input: "\t{a: b}: 1\n",
			want:  []string{"f.yaml:1:2: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tab that indents a flow sequence block key after a sequence entry": {
			input: "- \t[a]: 1\n",
			want:  []string{"f.yaml:1:4: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tab that indents a tagged flow sequence block key": {
			input: "\t!t [a]: 1\n",
			want:  []string{"f.yaml:1:2: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tab before a quoted block key on a value line": {
			input: "a: \t\"b\": 1\n",
			want:  []string{"f.yaml:1:5: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tab that indents a quoted block key after a document header": {
			input: "---\n\t\"b\": 2\n",
			want:  []string{"f.yaml:2:2: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 2)},
		},
		"tab that indents a quoted block key below an anchor": {
			input: "&x\n\t\"b\": 2\n",
			want:  []string{"f.yaml:2:2: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 2)},
		},
		"space and a tab that indent a quoted key in a block mapping": {
			input: "a:\n \t\"b\": 1\n",
			want:  []string{"f.yaml:2:3: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 2)},
		},
		"tab that indents a quoted block key after a mapping value": {
			input: "? a\n: \t\"b\": 1\n",
			want:  []string{"f.yaml:2:4: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 2)},
		},
		"tab that indents a quoted block key after a nested sequence entry": {
			input: "a:\n  - \t\"b\": 1\n",
			want:  []string{"f.yaml:2:6: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 2)},
		},
		"two spaces and a tab that indent a quoted block key": {
			input: "  \t\"b\": 2\n",
			want:  []string{"f.yaml:1:4: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"two spaces and a tab that indent a quoted key in a block mapping": {
			input: "a:\n  \t\"b\": 1\n",
			want:  []string{"f.yaml:2:4: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 2)},
		},
		"two spaces and a tab that indent a tagged block key after a sequence entry": {
			input: "-  \t!t b: 1\n",
			want:  []string{"f.yaml:1:5: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tab that indents an explicit key": {
			input: "\t? a\n: 1\n",
			want:  []string{"f.yaml:1:2: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 2)},
		},
		"tab that indents an explicit key after a sequence entry": {
			input: "- \t? a\n  : 1\n",
			want:  []string{"f.yaml:1:4: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 2)},
		},
		"tab that indents an explicit key after a document header": {
			input: "---\n\t? a\n: 1\n",
			want:  []string{"f.yaml:2:2: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 3)},
		},
		"tab that indents a key after a document end marker": {
			input: "a: 1\n...\n\tb: 2\n",
			want:  []string{"", "f.yaml:3:2: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 2), position.NewSpan(2, 3)},
		},
		"tab after the indicator of an explicit key": {
			input: "? \t? a\n",
			want:  []string{"f.yaml:1:4: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tab that indents an explicit key after an indicator without a space": {
			input: "?\t? a\n",
			want:  []string{"f.yaml:1:3: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tab that indents an explicit key on a document header line": {
			input: "--- \t? a\n: 1\n",
			want:  []string{"f.yaml:1:6: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 2)},
		},
		"tab that indents an explicit key after a mapping value": {
			input: "a: \t? b\n",
			want:  []string{"f.yaml:1:5: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tab that indents an explicit key right after a mapping value": {
			input: "a:\t? b\n",
			want:  []string{"f.yaml:1:4: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tab that indents a block key after two spaces": {
			input: "  \tb: 1\n",
			want:  []string{"f.yaml:1:4: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tab that indents a block key after three spaces in a block mapping": {
			input: "a:\n   \tb: 1\n",
			want:  []string{"f.yaml:2:5: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 2)},
		},
		"tab that indents a block key after a sequence entry and two spaces": {
			input: "-  \tb: 1\n",
			want:  []string{"f.yaml:1:5: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tab that indents a block key after spaces and another tab": {
			input: "  \t \tb: 1\n",
			want:  []string{"f.yaml:1:6: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tab that indents a sequence entry after two spaces": {
			input: "  \t- 1\n",
			want:  []string{"f.yaml:1:4: tab character cannot use as a sequence delimiter"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tab that indents a sequence entry after a sequence entry and two spaces": {
			input: "-  \t- 1\n",
			want:  []string{"f.yaml:1:5: tab character cannot use as a sequence delimiter"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tab that indents a block key after a value indicator and two spaces": {
			input: "a:  \tb: 1\n",
			want:  []string{"f.yaml:1:6: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tab that indents a block key after a value indicator and two spaces in a sequence entry": {
			input: "- a:  \tb: 1\n",
			want:  []string{"f.yaml:1:8: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tab that indents a block key after a document header and two spaces": {
			input: "---  \tb: 1\n",
			want:  []string{"f.yaml:1:7: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tab that indents a sequence entry after a value indicator and two spaces": {
			input: "a:  \t- 1\n",
			want:  []string{"f.yaml:1:6: tab character cannot use as a sequence delimiter"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tab that indents a sequence entry after a document header and two spaces": {
			input: "---  \t- 1\n",
			want:  []string{"f.yaml:1:7: tab character cannot use as a sequence delimiter"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tab that indents a sequence entry after an explicit key and two spaces": {
			input: "?  \t- 1\n",
			want:  []string{"f.yaml:1:5: tab character cannot use as a sequence delimiter"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tab that indents an empty key after a sequence entry and two spaces": {
			input: "-  \t: 1\n",
			want:  []string{"f.yaml:1:5: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tab that indents an empty key after an explicit key and two spaces": {
			input: "?  \t: 1\n",
			want:  []string{"f.yaml:1:5: tab character cannot use as a map key directly"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tab that indents a flow line below a comment": {
			input: stringtest.LinesLF("x:", "  [a, # c", "\tb: 2]"),
			want: []string{
				"f.yaml:3:2: a line of a flow collection must be indented past the block node that holds it",
			},
			spans: []position.Span{position.NewSpan(0, 3)},
		},
		"empty documents around the failure": {
			input: stringtest.LinesLF(
				"---",
				"---",
				"a: [",
				"---",
				"---",
			),
			want: []string{"", "f.yaml:3:4: " + unclosedSequence, "", ""},
			spans: []position.Span{
				position.NewSpan(0, 1),
				position.NewSpan(1, 3),
				position.NewSpan(3, 4),
				position.NewSpan(4, 5),
			},
		},
		"hash right after a comma of a flow sequence": {
			input: "---\n[ a, b, c,#invalid\n]\n",
			want:  []string{"f.yaml:2:11: a comment must follow white space"},
			spans: []position.Span{position.NewSpan(0, 3)},
		},
		"hash right after a closing quote": {
			input: "key: \"value\"# invalid comment\n",
			want:  []string{"f.yaml:1:13: a comment must follow white space"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"hash right after the chomping indicator of a header": {
			input: "a: >-#c\n  x\n",
			want:  []string{`f.yaml:1:4: invalid header option: "-#c"`},
			spans: []position.Span{position.NewSpan(0, 2)},
		},
		"hash right after a header at the end": {
			input: "a: |#",
			want:  []string{`f.yaml:1:4: invalid header option: "#"`},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"comma before the first entry of a flow mapping": {
			input: "{, a: 1}\n",
			want:  []string{"f.yaml:1:2: expected map entry, but found ','"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"tag handle with a rune outside the word characters": {
			input: "%TAG !é! tag:x:\n---\na: 1\n",
			want:  []string{"f.yaml:1:6: found invalid %TAG handle \"!é!\""},
			spans: []position.Span{position.NewSpan(0, 3)},
		},
		"double-quoted tag handle": {
			input: "%TAG \"!e!\" tag:x:\n---\na: !e!x 1\n",
			want:  []string{"f.yaml:1:6: found invalid %TAG handle \"\\\"!e!\\\"\""},
			spans: []position.Span{position.NewSpan(0, 3)},
		},
		"tag handle with a rune outside the word characters after a tab": {
			input: "%TAG\t!é!\ttag:x:\n---\na: 1\n",
			want:  []string{"f.yaml:1:6: found invalid %TAG handle \"!é!\""},
			spans: []position.Span{position.NewSpan(0, 3)},
		},
		"unknown version after a tab": {
			input: "%YAML\t9.9\n---\na: 1\n",
			want:  []string{"f.yaml:1:7: unknown YAML version \"9.9\""},
			spans: []position.Span{position.NewSpan(0, 3)},
		},
		"unknown version after an unknown directive that ends with a pipe": {
			input: "%FOO |\n%YAML 9.9\n---\na: 1\n",
			want:  []string{"f.yaml:2:7: unknown YAML version \"9.9\""},
			spans: []position.Span{position.NewSpan(0, 4)},
		},
		"version directive with a word after the version": {
			input: "%YAML 1.2 |x\n---\na: 1\n",
			want:  []string{"f.yaml:1:1: unexpected format YAML directive"},
			spans: []position.Span{position.NewSpan(0, 3)},
		},
		"percent sign in a flow sequence": {
			input: "[%x]\n",
			want:  []string{"f.yaml:1:2: a flow collection cannot hold a directive"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		// The scan refuses a token after the "%" as well, but the error
		// names the "%", which comes first.
		"percent sign before a reserved character in a flow mapping": {
			input: "{% @ %}\n",
			want:  []string{"f.yaml:1:2: a flow collection cannot hold a directive"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"percent sign before an unclosed quote in a flow mapping": {
			input: "{% 'a %}\n",
			want:  []string{"f.yaml:1:2: a flow collection cannot hold a directive"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"percent sign in a flow sequence on an indented line": {
			input: "a:\n  b: [%x]\n",
			want:  []string{"f.yaml:2:7: a flow collection cannot hold a directive"},
			spans: []position.Span{position.NewSpan(0, 2)},
		},
		// Go-yaml reads the "%" as text on an indented line.
		"percent sign that opens a value on an indented line": {
			input: "a:\n  b: %x\n",
			want:  []string{"f.yaml:2:6: a plain scalar cannot start with a \"%\""},
			spans: []position.Span{position.NewSpan(0, 2)},
		},
		"percent sign that opens a key on an indented line": {
			input: "a:\n  %x: 1\n",
			want:  []string{"f.yaml:2:3: a plain scalar cannot start with a \"%\""},
			spans: []position.Span{position.NewSpan(0, 2)},
		},
		// Go-yaml reads a directive there and drops the value.
		"percent sign that opens a value before a document header": {
			input: "a: %x\n---\nb: 1\n",
			want:  []string{"f.yaml:1:4: a plain scalar cannot start with a \"%\"", ""},
			spans: []position.Span{position.NewSpan(0, 1), position.NewSpan(1, 3)},
		},
		// YAML allows a named tag handle only under a %TAG directive of
		// its document that declares it.
		"named tag handle without a directive": {
			input: "a: !e!int 3\n",
			want:  []string{"f.yaml:1:4: no %TAG directive declares the tag handle !e!"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"named tag handle without a directive in a flow sequence": {
			input: "a: [!e!x 1]\n",
			want:  []string{"f.yaml:1:5: no %TAG directive declares the tag handle !e!"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"named tag handle without a directive on the root": {
			input: "!e!x\na: 1\n",
			want:  []string{"f.yaml:1:1: no %TAG directive declares the tag handle !e!"},
			spans: []position.Span{position.NewSpan(0, 2)},
		},
		"named tag handle without a suffix or a directive": {
			// YAML requires a suffix after a named handle, so the scanner
			// refuses the tag before the parser reads its handle.
			input: "a: !e! 3\n",
			want:  []string{"f.yaml:1:4: found invalid tag \"!e!\""},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"named tag handle without a directive on an empty flow value": {
			input: "{a: !e!x , b: c}\n",
			want:  []string{"f.yaml:1:5: no %TAG directive declares the tag handle !e!"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"named tag handle without a directive after an anchor": {
			input: "a: &x !e!x 1\n",
			want:  []string{"f.yaml:1:7: no %TAG directive declares the tag handle !e!"},
			spans: []position.Span{position.NewSpan(0, 1)},
		},
		"named tag handle without a directive on an explicit key": {
			input: "? !e!x a\n: 1\n",
			want:  []string{"f.yaml:1:3: no %TAG directive declares the tag handle !e!"},
			spans: []position.Span{position.NewSpan(0, 2)},
		},
		"named tag handle under a directive of another handle": {
			input: "%TAG !! tag:example.com,2000:\n---\na: !e!int 3\n",
			want:  []string{"f.yaml:3:4: no %TAG directive declares the tag handle !e!"},
			spans: []position.Span{position.NewSpan(0, 3)},
		},
		"named tag handle that a directive declares for an earlier document": {
			// A %TAG directive governs only the document after it.
			input: "%TAG !prefix! tag:example.com,2011:\n--- !prefix!A\na: b\n--- !prefix!B\nc: d\n--- !prefix!C\ne: f\n",
			want: []string{
				"",
				"f.yaml:4:5: no %TAG directive declares the tag handle !prefix!",
				"f.yaml:6:5: no %TAG directive declares the tag handle !prefix!",
			},
			spans: []position.Span{position.NewSpan(0, 3), position.NewSpan(3, 5), position.NewSpan(5, 7)},
		},
		"named tag handle after a document end marker": {
			input: "%TAG !e! tag:example.com,2000:\n---\na: !e!int 3\n...\n---\nb: !e!int 4\n",
			want:  []string{"", "f.yaml:6:4: no %TAG directive declares the tag handle !e!"},
			spans: []position.Span{position.NewSpan(0, 4), position.NewSpan(4, 6)},
		},
		"named tag handle after an empty document": {
			input: "%TAG !e! tag:example.com,2000:\n---\n---\na: !e!int 3\n",
			want:  []string{"", "f.yaml:4:4: no %TAG directive declares the tag handle !e!"},
			spans: []position.Span{position.NewSpan(0, 2), position.NewSpan(2, 4)},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString(tc.input, niceyaml.WithName("f.yaml"))

			docs := yamltest.AllDocuments(t, source, len(tc.want))

			// The syntax errors in file order. The two documents of one
			// run share its error.
			var failed []error

			for i, doc := range docs {
				assert.Equal(t, i, doc.DocumentIndex())
				assert.Equal(t, tc.spans[i], doc.Span())

				if tc.want[i] == "" {
					require.NoError(t, doc.Err())

					_, decodeErr := doc.Decode[any](t.Context())
					require.NoError(t, decodeErr)

					continue
				}

				require.EqualError(t, doc.Err(), tc.want[i])

				bound, ok := doc.Err().(*niceyaml.SourceError) //nolint:errorlint // The value itself is the bound error.
				require.True(t, ok, "want *niceyaml.SourceError, got %T", doc.Err())
				assert.Same(t, source, bound.Source())

				if !slices.Contains(failed, doc.Err()) {
					failed = append(failed, doc.Err())
				}
			}

			// File returns one syntax error as it is, and several in one
			// binding of the Source, which Bindings walks in file order.
			file, err := source.File()
			require.Error(t, err)
			assert.Nil(t, file)

			if len(failed) == 1 {
				assert.Same(t, failed[0], err)
			} else {
				bound, ok := err.(*niceyaml.SourceError) //nolint:errorlint // The value itself is the bound error.
				require.True(t, ok, "want *niceyaml.SourceError, got %T", err)
				assert.Same(t, source, bound.Source())
				assert.Same(t, err, source.Bind(err))

				_, inDoc := bound.DocumentIndex()
				assert.False(t, inDoc)

				// The binding of the file stops errors.As, so the error of
				// each document comes from Bindings.
				var target *niceyaml.SourceError

				require.ErrorAs(t, err, &target)
				assert.Same(t, bound, target)

				parts := slices.Collect(niceyaml.Bindings(err))
				require.Len(t, parts, len(failed))

				for i, part := range parts {
					assert.Same(t, failed[i], part)
				}
			}

			// The other methods that need the whole file to parse return
			// the same error and nothing beside it.
			doc, docErr := source.Document()
			assert.Nil(t, doc)
			assert.Same(t, err, docErr)

			_, decodeErr := source.Decode[any](t.Context())
			assert.Same(t, err, decodeErr)

			assert.Equal(t, docs, source.AllDocuments())
		})
	}
}

func TestSource_AllDocuments_UnclosedFlow(t *testing.T) {
	t.Parallel()

	// A "{" or "[" that nothing closes fails its own document. The
	// documents after it decode to the values they hold in a file of their
	// own, where the lexer alone would read them as the inside of that
	// flow collection.
	tcs := map[string]struct {
		input string
		// The value of each document in file order, nil for a document
		// with a syntax error.
		want []any
	}{
		"nested mapping after an open mapping": {
			input: stringtest.LinesLF(
				"name: web",
				"labels: {app: web",
				"---",
				"name: worker",
				"spec:",
				"  tier: db",
			),
			want: []any{
				nil,
				map[string]any{"name": "worker", "spec": map[string]any{"tier": "db"}},
			},
		},
		"comma in a plain scalar after an open mapping": {
			input: stringtest.LinesLF(
				"name: web",
				"labels: {app: web",
				"---",
				"name: worker",
				"command: sleep 1, 2",
			),
			want: []any{
				nil,
				map[string]any{"name": "worker", "command": "sleep 1, 2"},
			},
		},
		"comma in a plain scalar after an open sequence": {
			input: stringtest.LinesLF("ports: [80, 443", "---", "command: sleep 1, 2"),
			want: []any{
				nil,
				map[string]any{"command": "sleep 1, 2"},
			},
		},
		"flow sequence after a sequence end that closes nothing": {
			input: stringtest.LinesLF("a: ]", "---", "x: [a, b]"),
			want: []any{
				nil,
				map[string]any{"x": []any{"a", "b"}},
			},
		},
		"document end marker": {
			input: stringtest.LinesLF(
				"a: [b",
				"...",
				"spec:",
				"  tier: db",
				"command: sleep 1, 2",
			),
			want: []any{
				nil,
				map[string]any{"spec": map[string]any{"tier": "db"}, "command": "sleep 1, 2"},
			},
		},
		"crlf": {
			input: stringtest.LinesCRLF(
				"a: {b",
				"---",
				"spec:",
				"  tier: db",
				"command: sleep 1, 2",
			),
			want: []any{
				nil,
				map[string]any{"spec": map[string]any{"tier": "db"}, "command": "sleep 1, 2"},
			},
		},
		"each of several documents leaves a flow open": {
			input: stringtest.LinesLF(
				"a: {",
				"---",
				"b: [",
				"---",
				"spec:",
				"  tier: db",
				"---",
				"z: ]",
				"---",
				"x: [a, b]",
			),
			want: []any{
				nil,
				nil,
				map[string]any{"spec": map[string]any{"tier": "db"}},
				nil,
				map[string]any{"x": []any{"a", "b"}},
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			docs := yamltest.AllDocuments(t, niceyaml.NewSourceFromString(tc.input), len(tc.want))

			for i, doc := range docs {
				if tc.want[i] == nil {
					require.ErrorIs(t, doc.Err(), niceyaml.ErrSyntax, "document %d", i)

					continue
				}

				require.NoError(t, doc.Err(), "document %d", i)

				got, err := doc.Decode[any](t.Context())
				require.NoError(t, err, "document %d", i)
				assert.Equal(t, tc.want[i], got, "document %d", i)
			}
		})
	}
}

func TestSource_AllDocuments_SyntaxErrorTokens(t *testing.T) {
	t.Parallel()

	// A document that did not parse keeps the tokens a document in its
	// place has when the file parses, and so do the documents around it.
	tcs := map[string]struct {
		// The lines of each document, which together are the lines of the
		// file.
		want [][]string
		// The values of the tokens in the preamble of each document.
		preambles [][]string
	}{
		"comment above the header": {
			want: [][]string{
				{"a: 1"},
				{"# lifted", "---", "b: ["},
				{"---", "c: 3"},
			},
			preambles: [][]string{
				nil,
				{" lifted", "---"},
				{"---"},
			},
		},
		"comments around an end marker": {
			want: [][]string{
				{"a: 1", "... # same"},
				{"# below", "---", "b: [", "...", "# after"},
			},
			preambles: [][]string{
				nil,
				{" below", "---"},
			},
		},
		"directive above the header": {
			want: [][]string{
				{"%YAML 1.2", "---", "a: ["},
				{"---", "b: 1"},
			},
			preambles: [][]string{
				{"%", "YAML", "1.2", "---"},
				{"---"},
			},
		},
		"comment-only document after the failure": {
			want: [][]string{
				{"# top", "---", "a: ["},
				{"---", "# mid"},
				{"---", "b: 1"},
			},
			preambles: [][]string{
				{" top", "---"},
				{"---", " mid"},
				{"---"},
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString(stringtest.LinesLF(slices.Concat(tc.want...)...))

			_, err := source.File()
			require.Error(t, err)

			var all token.Tokens

			for i, doc := range yamltest.AllDocuments(t, source, len(tc.want)) {
				assert.Equal(t, stringtest.JoinLF(tc.want[i]...), doc.View().Held().Content())
				assert.Equal(t, tc.preambles[i], yamltest.TokenValues(doc.Preamble()))

				all = append(all, doc.Tokens()...)
			}

			// The documents share out every token of the source, in order.
			yamltest.RequireTokensEqual(t, source.Tokens(), all)
		})
	}
}

// requireName is a [niceyaml.Validator] that rejects a document without a
// name key at the root of the document, and counts its calls in calls.
func requireName(calls *atomic.Int32) niceyaml.Validator {
	return niceyaml.ValidatorFunc(func(_ context.Context, n *niceyaml.Node) error {
		calls.Add(1)

		_, err := n.At(paths.Current().Child("name"))
		if err != nil {
			return yamltest.ErrorAt("name is required")
		}

		return nil
	})
}

func TestSource_Documents_LeavesOutEmpty(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The index in the file of each document Documents returns.
		want []int
		// The number of documents AllDocuments returns.
		all int
	}{
		"no empty document": {
			input: stringtest.LinesLF("a: 1", "---", "b: 2"),
			want:  []int{0, 1},
			all:   2,
		},
		"trailing header": {
			input: stringtest.LinesLF("a: 1", "---"),
			want:  []int{0},
			all:   2,
		},
		"comment below a trailing header": {
			input: stringtest.LinesLF("a: 1", "---", "# Source: t.yaml"),
			want:  []int{0},
			all:   2,
		},
		"header that follows another": {
			input: stringtest.LinesLF("---", "---", "b: 2"),
			want:  []int{1},
			all:   2,
		},
		"directive above an empty document": {
			input: stringtest.LinesLF("%YAML 1.2", "---", "---", "b: 2"),
			want:  []int{1},
			all:   2,
		},
		"empty document between two": {
			input: stringtest.LinesLF("a: 1", "---", "---", "b: 2"),
			want:  []int{0, 2},
			all:   3,
		},
		"empty documents on both sides": {
			input: stringtest.LinesLF(
				"--- # head",
				"---",
				"a: 1",
				"---",
				"---",
			),
			want: []int{1},
			all:  4,
		},
		// A document that holds a value is not empty, whatever the value.
		"explicit null": {
			input: stringtest.LinesLF("a: 1", "--- ~"),
			want:  []int{0, 1},
			all:   2,
		},
		"empty mapping": {
			input: stringtest.LinesLF("a: 1", "---", "{}"),
			want:  []int{0, 1},
			all:   2,
		},
		"empty string": {
			input: stringtest.LinesLF("a: 1", "---", `""`),
			want:  []int{0, 1},
			all:   2,
		},
		// A file with no content holds its first document alone.
		"empty file": {
			input: "",
			want:  []int{0},
			all:   1,
		},
		"comments alone": {
			input: "# a\n",
			want:  []int{0},
			all:   1,
		},
		"header alone": {
			input: "---\n",
			want:  []int{0},
			all:   1,
		},
		"headers alone": {
			input: stringtest.LinesLF("---", "---"),
			want:  []int{0},
			all:   2,
		},
		"comments below headers alone": {
			input: stringtest.LinesLF("---", "# a", "---", "# b"),
			want:  []int{0},
			all:   2,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString(tc.input)

			all := yamltest.AllDocuments(t, source, tc.all)

			docs := source.Documents()

			got := make([]int, 0, len(docs))
			for _, doc := range docs {
				got = append(got, doc.DocumentIndex())

				// Documents hands out the Nodes AllDocuments does.
				assert.Same(t, all[doc.DocumentIndex()], doc)
			}

			assert.Equal(t, tc.want, got)
		})
	}
}

// bindingMessages returns the message of each binding in the tree of err,
// in order.
func bindingMessages(err error) []string {
	var msgs []string

	for b := range niceyaml.Bindings(err) {
		msgs = append(msgs, b.Error())
	}

	return msgs
}

func TestSource_ValidateDocuments(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The message of each binding the result holds, in file order.
		want []string
	}{
		"every document valid": {input: stringtest.LinesLF("name: a", "---", "name: b")},
		"one document": {
			input: "value: 1\n",
			want:  []string{"f.yaml:1:1: $: name is required"},
		},
		"first and last document invalid": {
			input: stringtest.LinesLF(
				"value: 1",
				"---",
				"name: b",
				"---",
				"value: 3",
			),
			want: []string{"f.yaml:1:1: $: name is required", "f.yaml:5:1: $: name is required"},
		},
		"syntax error beside violations": {
			input: stringtest.LinesLF(
				"value: 1",
				"---",
				"name: [",
				"---",
				"value: 3",
			),
			want: []string{
				"f.yaml:1:1: $: name is required",
				"f.yaml:3:7: " + unclosedSequence,
				"f.yaml:5:1: $: name is required",
			},
		},
		"two syntax errors": {
			input: stringtest.LinesLF(
				"a: [",
				"---",
				"name: b",
				"---",
				"c: [",
			),
			want: []string{"f.yaml:1:4: " + unclosedSequence, "f.yaml:5:4: " + unclosedSequence},
		},
		"syntax errors of adjacent documents": {
			input: stringtest.LinesLF("a: [", "---", "b: ["),
			want:  []string{"f.yaml:1:4: " + unclosedSequence, "f.yaml:3:4: " + unclosedSequence},
		},
		// The directive keeps the header in the parse of the empty
		// document above it, so both documents carry the one error.
		"syntax error two documents share": {
			input: stringtest.LinesLF(
				"---",
				"%YAML 1.2",
				"---",
				"name: [",
				"---",
				"value: 5",
			),
			want: []string{"f.yaml:4:7: " + unclosedSequence, "f.yaml:6:1: $: name is required"},
		},
		"empty document beside one with content": {input: stringtest.LinesLF("name: x", "---")},
		"empty documents alone": {
			input: stringtest.LinesLF("---", "---"),
			want:  []string{"f.yaml:1:1: $: name is required"},
		},
		"empty file": {
			input: "",
			want:  []string{"f.yaml: $: name is required"},
		},
		"stream of markers alone": {
			input: "...\n",
			want:  []string{"f.yaml: $: name is required"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString(tc.input, niceyaml.WithName("f.yaml"))

			var calls atomic.Int32

			err := source.ValidateDocuments(t.Context(), requireName(&calls))
			if len(tc.want) == 0 {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}

			assert.Equal(t, tc.want, bindingMessages(err))
			yamltest.AssertBoundTo(t, source, err)

			// Every document that parsed runs the validator, with two
			// exceptions. An empty document in a file that holds a
			// document with content skips it. Each empty document past the
			// first in a file of empty documents alone skips it too.
			docs := source.AllDocuments()
			content := slices.ContainsFunc(docs, func(doc *niceyaml.Node) bool { return !doc.IsEmpty() })

			var ran int32

			for i, doc := range docs {
				switch {
				case doc.Err() != nil:
				case content && doc.IsEmpty():
				case !content && i > 0:
				default:
					ran++
				}
			}

			assert.Equal(t, ran, calls.Load())
		})
	}

	t.Run("NoValidator() returns the error File returns", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]string{
			"every document valid": stringtest.LinesLF("name: a", "---", "name: b"),
			"one syntax error":     "a: [\n",
			"two syntax errors": stringtest.LinesLF(
				"a: [",
				"---",
				"b: 1",
				"---",
				"c: [",
			),
			"syntax error two documents share": stringtest.LinesLF("---", "%YAML 1.2", "---", "b: ["),
			"shared syntax error beside another": stringtest.LinesLF(
				"---",
				"%YAML 1.2",
				"---",
				"b: [",
				"---",
				"c: 1",
				"---",
				"d: @x",
			),
			"stream of markers alone": "...\n",
		}

		// A validator that passes every Node of its own returns the same.
		validators := map[string]niceyaml.Validator{
			"NoValidator()": niceyaml.NoValidator(),
			"ValidatorFunc": niceyaml.ValidatorFunc(func(context.Context, *niceyaml.Node) error { return nil }),
		}

		for name, input := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				source := niceyaml.NewSourceFromString(input, niceyaml.WithName("f.yaml"))

				_, fileErr := source.File()

				// The call returns the very error File returns, not an
				// equal one built anew.
				for via, v := range validators {
					err := source.ValidateDocuments(t.Context(), v)
					if fileErr == nil {
						require.NoError(t, err, via)

						continue
					}

					assert.Same(t, fileErr, err, via)
				}
			})
		}
	})

	t.Run("panics for a nil validator", func(t *testing.T) {
		t.Parallel()

		// A file that does not parse panics too, so the call fails the
		// same way for every file.
		inputs := map[string]string{
			"a file that parses":         "name: a\n",
			"a file that does not parse": "a: [\n",
			"an empty file":              "",
		}

		for name, v := range nilValidators() {
			for of, input := range inputs {
				t.Run(name+" on "+of, func(t *testing.T) {
					t.Parallel()

					source := niceyaml.NewSourceFromString(input)

					assert.PanicsWithValue(t, "niceyaml.Source.ValidateDocuments: validator is nil", func() {
						//nolint:errcheck // The call panics before it returns.
						_ = source.ValidateDocuments(t.Context(), v)
					})
				})
			}
		}
	})

	t.Run("the validator decides how many violations a document reports", func(t *testing.T) {
		t.Parallel()

		// The function rejects returns a validator that reports msg at the
		// name of a document whose name is one of bad.
		rejects := func(msg string, bad ...string) niceyaml.Validator {
			return niceyaml.ValidatorFunc(func(ctx context.Context, n *niceyaml.Node) error {
				name, err := n.DecodeAt[string](ctx, paths.Current().Child("name"))
				if err != nil {
					return err
				}

				if slices.Contains(bad, name) {
					return yamltest.ErrorAt(msg, "name")
				}

				return nil
			})
		}

		// The first document breaks both rules, and the last breaks the
		// second alone.
		input := stringtest.LinesLF(
			"name: root",
			"---",
			"name: [",
			"---",
			"name: ok",
			"---",
			"name: admin",
		)

		reserved := rejects("reserved name", "root")
		privileged := rejects("privileged name", "root", "admin")

		tcs := map[string]struct {
			v niceyaml.Validator
			// The message of each binding the result holds, in file order.
			want []string
		}{
			"NoValidator() reports the syntax alone": {
				v:    niceyaml.NoValidator(),
				want: []string{"f.yaml:3:7: " + unclosedSequence},
			},
			"one validator": {
				v:    reserved,
				want: []string{"f.yaml:1:7: $.name: reserved name", "f.yaml:3:7: " + unclosedSequence},
			},
			"ChainValidator stops at the first failure of each document": {
				v: niceyaml.ChainValidator(reserved, privileged),
				want: []string{
					"f.yaml:1:7: $.name: reserved name",
					"f.yaml:3:7: " + unclosedSequence,
					"f.yaml:7:7: $.name: privileged name",
				},
			},
			// One binding holds the failures of one document.
			"MultiValidator reports every failure of each document": {
				v: niceyaml.MultiValidator(reserved, privileged),
				want: []string{
					stringtest.JoinLF(
						"f.yaml:1:7: $.name: reserved name",
						"f.yaml:1:7: $.name: privileged name",
					),
					"f.yaml:3:7: " + unclosedSequence,
					"f.yaml:7:7: $.name: privileged name",
				},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				source := niceyaml.NewSourceFromString(input, niceyaml.WithName("f.yaml"))

				err := source.ValidateDocuments(t.Context(), tc.v)
				require.ErrorIs(t, err, niceyaml.ErrSyntax)
				assert.Equal(t, tc.want, bindingMessages(err))
			})
		}
	})
}

func TestSource_ValidateDocuments_SeveralDocuments(t *testing.T) {
	t.Parallel()

	short := schema.MustCompile([]byte(`{"additionalProperties": {"maxLength": 1}}`))

	// The documents of many lists one violation per document, more than
	// the message lists.
	var (
		many     strings.Builder
		manyRows []string
	)

	for i := range niceyaml.ErrorListLimit + 5 {
		many.WriteString("---\na: xx\n")

		if i < niceyaml.ErrorListLimit {
			manyRows = append(manyRows, fmt.Sprintf("f.yaml:%d:4: $.a: string length 2 is greater than 1", 2*i+2))
		}
	}

	tcs := map[string]struct {
		input string
		// The message of the result.
		want string
		// The number of documents that fail.
		docs int
	}{
		// The heading of each document does not carry a position, and
		// still comes before the syntax error of a later document.
		"violations of several documents beside a syntax error": {
			input: stringtest.LinesLF(
				"a: xx",
				"b: xx",
				"---",
				"a: xx",
				"b: xx",
				"---",
				"x: [",
			),
			want: stringtest.JoinLF(
				"f.yaml:1: document 1: 2 schema violations",
				"f.yaml:1:4: $.a: string length 2 is greater than 1",
				"f.yaml:2:4: $.b: string length 2 is greater than 1",
				"f.yaml:3: document 2: 2 schema violations",
				"f.yaml:4:4: $.a: string length 2 is greater than 1",
				"f.yaml:5:4: $.b: string length 2 is greater than 1",
				"f.yaml:7:4: "+unclosedSequence,
			),
			docs: 3,
		},
		"more violations than the message lists": {
			input: many.String(),
			want:  stringtest.JoinLF(append(manyRows, "f.yaml: and 5 more")...),
			docs:  niceyaml.ErrorListLimit + 5,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString(tc.input, niceyaml.WithName("f.yaml"))

			err := source.ValidateDocuments(t.Context(), short)
			require.EqualError(t, err, tc.want)

			// One binding of the Source heads the binding of each
			// document, whatever the number of documents.
			bound, ok := err.(*niceyaml.SourceError) //nolint:errorlint // The value itself is the bound error.
			require.True(t, ok, "want *niceyaml.SourceError, got %T", err)
			assert.Same(t, source, bound.Source())
			assert.Same(t, err, source.Bind(err))

			_, inDoc := bound.DocumentIndex()
			assert.False(t, inDoc)

			var indexes []int

			for part := range niceyaml.Bindings(err) {
				index, ok := part.DocumentIndex()
				require.True(t, ok)

				indexes = append(indexes, index)
			}

			want := make([]int, tc.docs)
			for i := range want {
				want[i] = i
			}

			assert.Equal(t, want, indexes)

			// Warnings.Report returns the binding as it is when it does
			// not hold a warning.
			assert.Same(t, err, niceyaml.NewWarnings().Report(err))
		})
	}
}

func TestSource_ValidateDocuments_SkipEmpty(t *testing.T) {
	t.Parallel()

	const (
		notNull = `$: expected "object", got "null"`
		noMatch = "no matching schema"
	)

	// The schema wants a mapping with a kind. The registry picks it for
	// the kinds it knows and requires a schema of every other document.
	manifest := schema.MustCompile([]byte(`{"type": "object", "required": ["kind"]}`))
	kindPath := paths.Doc().Child("kind")

	var known []matcher.Matcher

	for _, kind := range []string{"A", "Pod", "ConfigMap", "Service"} {
		known = append(known, matcher.Content(kindPath, kind))
	}

	registry := schema.NewRegistry(schema.WithResolvers(schema.When(matcher.Any(known...), manifest)))

	// A chart renders each template below a header and a comment that
	// names it, and a template that renders nothing else leaves an empty
	// document.
	helm := stringtest.LinesLF(
		"---",
		"# Source: demo/templates/cm.yaml",
		"apiVersion: v1",
		"kind: ConfigMap",
		"metadata:",
		"  name: demo",
		"",
		"---",
		"# Source: demo/templates/ingress.yaml",
		"# Ingress is optional.",
		"---",
		"# Source: demo/templates/svc.yaml",
		"apiVersion: v1",
		"kind: Service",
	)

	// A manifest above a template that renders only the comment that names
	// it.
	sourced := stringtest.LinesLF("kind: A", "---", "# Source: t.yaml")

	// Two manifests with an empty document between them.
	spaced := stringtest.LinesLF("kind: A", "---", "---", "kind: B")

	// The output of a chart whose one template renders a comment alone.
	commentAlone := stringtest.LinesLF(
		"---",
		"# Source: demo/templates/ingress.yaml",
		"# Ingress is optional.",
		"",
	)

	tcs := map[string]struct {
		v     niceyaml.Validator
		input string
		// The message of each binding the result holds, in file order,
		// with v alone and with v inside SkipEmpty.
		strict []string
		want   []string
	}{
		// An empty document beside one with content passes with v alone.
		"schema, trailing header": {
			v:     manifest,
			input: stringtest.LinesLF("kind: Pod", "---"),
		},
		"registry, trailing header": {
			v:     registry,
			input: stringtest.LinesLF("kind: Pod", "---"),
		},
		"schema, empty file": {
			v:      manifest,
			input:  "",
			strict: []string{"f.yaml: " + notNull},
		},
		"registry, empty file": {
			v:      registry,
			input:  "",
			strict: []string{"f.yaml: " + noMatch},
		},
		"schema, comment after a manifest": {
			v:     manifest,
			input: sourced,
		},
		"registry, comment after a manifest": {
			v:     registry,
			input: sourced,
		},
		"schema, chart output": {
			v:     manifest,
			input: helm,
		},
		"registry, chart output": {
			v:     registry,
			input: helm,
		},
		// A file that holds empty documents alone validates the first of
		// them with v alone.
		"schema, headers alone": {
			v:      manifest,
			input:  stringtest.LinesLF("---", "---"),
			strict: []string{"f.yaml:1:1: " + notNull},
		},
		"registry, headers alone": {
			v:      registry,
			input:  stringtest.LinesLF("---", "---"),
			strict: []string{"f.yaml:1: document 1: " + noMatch},
		},
		"schema, template that renders a comment alone": {
			v:      manifest,
			input:  commentAlone,
			strict: []string{"f.yaml:1:1: " + notNull},
		},
		"registry, template that renders a comment alone": {
			v:      registry,
			input:  commentAlone,
			strict: []string{"f.yaml: " + noMatch},
		},
		// A document that holds a value answers to the validator.
		"schema, explicit null": {
			v:      manifest,
			input:  stringtest.LinesLF("kind: Pod", "--- null"),
			strict: []string{"f.yaml:2:5: " + notNull},
			want:   []string{"f.yaml:2:5: " + notNull},
		},
		"registry, explicit null": {
			v:      registry,
			input:  stringtest.LinesLF("kind: Pod", "--- null"),
			strict: []string{"f.yaml:2: document 2: " + noMatch},
			want:   []string{"f.yaml:2: document 2: " + noMatch},
		},
		"schema, alias with no anchor": {
			v:      manifest,
			input:  stringtest.LinesLF("kind: Pod", "--- *nope"),
			strict: []string{`f.yaml:2:5: $: could not find alias "nope"`},
			want:   []string{`f.yaml:2:5: $: could not find alias "nope"`},
		},
		"registry, alias with no anchor": {
			v:      registry,
			input:  stringtest.LinesLF("kind: Pod", "--- *nope"),
			strict: []string{"f.yaml:2:5: $: resolve $.kind: alias does not resolve: *nope has no anchor before it"},
			want:   []string{"f.yaml:2:5: $: resolve $.kind: alias does not resolve: *nope has no anchor before it"},
		},
		// The message counts every document of the file, so the one below
		// an empty document keeps its number.
		"registry, document below an empty one": {
			v:      registry,
			input:  spaced,
			strict: []string{"f.yaml:3: document 3: " + noMatch},
			want:   []string{"f.yaml:3: document 3: " + noMatch},
		},
		"registry, syntax error beside an empty document": {
			v: registry,
			input: stringtest.LinesLF(
				"kind: A",
				"---",
				"kind: [",
				"---",
				"---",
				"kind: B",
			),
			strict: []string{"f.yaml:3:7: " + unclosedSequence, "f.yaml:5: document 4: " + noMatch},
			want:   []string{"f.yaml:3:7: " + unclosedSequence, "f.yaml:5: document 4: " + noMatch},
		},
		// A document that did not parse is not empty, so the empty one
		// beside it passes.
		"schema, empty document beside one that did not parse": {
			v:      manifest,
			input:  stringtest.LinesLF("kind: [", "---"),
			strict: []string{"f.yaml:1:7: " + unclosedSequence},
			want:   []string{"f.yaml:1:7: " + unclosedSequence},
		},
		// The directive keeps the header in the parse of the document
		// above it, so both documents carry the one error, which the
		// result holds once.
		"schema, syntax error two documents share": {
			v: manifest,
			input: stringtest.LinesLF(
				"---",
				"%YAML 1.2",
				"---",
				"name: [",
				"---",
				"---",
				"value: 5",
			),
			strict: []string{"f.yaml:4:7: " + unclosedSequence, `f.yaml:7:1: $.kind: missing required property "kind"`},
			want:   []string{"f.yaml:4:7: " + unclosedSequence, `f.yaml:7:1: $.kind: missing required property "kind"`},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString(tc.input, niceyaml.WithName("f.yaml"))

			err := source.ValidateDocuments(t.Context(), tc.v)
			if len(tc.strict) == 0 {
				require.NoError(t, err)
			}

			assert.Equal(t, tc.strict, bindingMessages(err))

			err = source.ValidateDocuments(t.Context(), niceyaml.SkipEmpty(tc.v))
			if len(tc.want) == 0 {
				require.NoError(t, err)
			}

			assert.Equal(t, tc.want, bindingMessages(err))
		})
	}

	type manifestKind struct {
		Kind string `yaml:"kind"`
	}

	t.Run("agrees with a loop over the documents", func(t *testing.T) {
		t.Parallel()

		files := map[string]struct {
			input string
			// The kind each document Documents returns decodes to.
			want []string
		}{
			"trailing header":             {input: stringtest.LinesLF("kind: Pod", "---"), want: []string{"Pod"}},
			"comment after a manifest":    {input: sourced, want: []string{"A"}},
			"chart output":                {input: helm, want: []string{"ConfigMap", "Service"}},
			"document below an empty one": {input: spaced, want: []string{"A", "B"}},
			"headers alone":               {input: stringtest.LinesLF("---", "---"), want: []string{""}},
			"template that renders no content": {
				input: stringtest.LinesLF("---", "# Source: demo/templates/ingress.yaml"),
				want:  []string{""},
			},
			"empty file": {input: "", want: []string{""}},
		}

		for name, v := range map[string]niceyaml.Validator{"schema": manifest, "registry": registry} {
			for file, tc := range files {
				t.Run(name+", "+file, func(t *testing.T) {
					t.Parallel()

					source := niceyaml.NewSourceFromString(tc.input, niceyaml.WithName("f.yaml"))

					docs := source.Documents()

					// A loop that validates each document reports what
					// ValidateDocuments does, and a decode with the
					// validator fails the documents the loop fails.
					var (
						errs  []error
						kinds []string
					)

					for _, doc := range docs {
						err := doc.Validate(t.Context(), v)
						if err != nil {
							errs = append(errs, err)
						}

						_, decodeErr := doc.Decode[manifestKind](t.Context(), niceyaml.WithValidator(v))
						assert.Equal(t, err == nil, decodeErr == nil)

						got, err := doc.Decode[manifestKind](t.Context())
						require.NoError(t, err)

						kinds = append(kinds, got.Kind)
					}

					assert.Equal(t, tc.want, kinds)
					assert.Equal(t,
						bindingMessages(source.ValidateDocuments(t.Context(), v)),
						bindingMessages(errors.Join(errs...)),
					)
				})
			}
		}
	})

	t.Run("an empty document from AllDocuments runs the validator", func(t *testing.T) {
		t.Parallel()

		for name, v := range map[string]niceyaml.Validator{"schema": manifest, "registry": registry} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				source := niceyaml.NewSourceFromString(sourced, niceyaml.WithName("f.yaml"))

				docs := yamltest.AllDocuments(t, source, 2)
				require.True(t, docs[1].IsEmpty())

				// ValidateDocuments leaves the empty document out, and the
				// document itself fails v alone, in a decode too.
				require.NoError(t, source.ValidateDocuments(t.Context(), v))

				strict := docs[1].Validate(t.Context(), v)
				require.Error(t, strict)

				_, err := docs[1].Decode[manifestKind](t.Context(), niceyaml.WithValidator(v))
				require.EqualError(t, err, strict.Error())

				// Inside SkipEmpty it passes and decodes to the zero
				// value.
				skip := niceyaml.SkipEmpty(v)
				require.NoError(t, docs[1].Validate(t.Context(), skip))

				got, err := docs[1].Decode[manifestKind](t.Context(), niceyaml.WithValidator(skip))
				require.NoError(t, err)
				assert.Empty(t, got.Kind)
			})
		}
	})
}

func TestSource_ValidateDocuments_Context(t *testing.T) {
	t.Parallel()

	input := stringtest.LinesLF(
		"value: 1",
		"---",
		"value: 2",
		"---",
		"value: 3",
		"---",
		"value: 4",
	)

	t.Run("ended before the call", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		source := niceyaml.NewSourceFromString(input, niceyaml.WithName("f.yaml"))

		var calls atomic.Int32

		err := source.ValidateDocuments(ctx, requireName(&calls))
		require.ErrorIs(t, err, context.Canceled)
		assert.Equal(t, int32(0), calls.Load())
		assert.Equal(t, []string{"f.yaml: context canceled"}, bindingMessages(err))

		assert.Same(t, source, yamltest.RequireSourceError(t, err).Source())

		// With the Validator from NoValidator, the ended ctx still fails
		// the call.
		err = source.ValidateDocuments(ctx, niceyaml.NoValidator())
		require.ErrorIs(t, err, context.Canceled)
		assert.Equal(t, []string{"f.yaml: context canceled"}, bindingMessages(err))
	})

	t.Run("ended by the second call of a validator", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			// The error the validator returns from the call that ends ctx.
			result func(ctx context.Context) error
			// The message of each binding the result holds, in file order.
			want []string
		}{
			"validator that reports it": {
				result: func(ctx context.Context) error { return ctx.Err() },
				want:   []string{"f.yaml:1:1: $: bad", "f.yaml:2: document 2: context canceled"},
			},
			"validator that passes": {
				result: func(context.Context) error { return nil },
				want:   []string{"f.yaml:1:1: $: bad", "f.yaml: context canceled"},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				ctx, cancel := context.WithCancel(t.Context())
				t.Cleanup(cancel)

				var calls atomic.Int32

				v := niceyaml.ValidatorFunc(func(ctx context.Context, _ *niceyaml.Node) error {
					if calls.Add(1) == 2 {
						cancel()

						return tc.result(ctx)
					}

					return yamltest.ErrorAt("bad")
				})

				source := niceyaml.NewSourceFromString(input, niceyaml.WithName("f.yaml"))

				err := source.ValidateDocuments(ctx, v)
				require.ErrorIs(t, err, context.Canceled)
				assert.Equal(t, int32(2), calls.Load())
				assert.Equal(t, tc.want, bindingMessages(err))
				assert.Equal(t, 1, strings.Count(err.Error(), context.Canceled.Error()), err.Error())
			})
		}
	})

	t.Run("a deadline of a validator's own fails its document alone", func(t *testing.T) {
		t.Parallel()

		var calls atomic.Int32

		v := niceyaml.ValidatorFunc(func(ctx context.Context, _ *niceyaml.Node) error {
			calls.Add(1)

			short, cancel := context.WithTimeout(ctx, 0)
			defer cancel()

			<-short.Done()

			return short.Err()
		})

		source := niceyaml.NewSourceFromString(input, niceyaml.WithName("f.yaml"))

		err := source.ValidateDocuments(t.Context(), v)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.NotErrorIs(t, err, context.Canceled)
		assert.Equal(t, int32(4), calls.Load())
		assert.Len(t, bindingMessages(err), 4)
	})
}

func TestSource_MarshalYAML(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		err   error
		input string
		want  string
		opts  []niceyaml.SourceOption
	}{
		"one document": {
			input: "b: 1\na: [x]\n",
			want:  stringtest.LinesLF("b: 1", "a:", "- x"),
		},
		"key that the document repeats": {
			input: "a: 1\nb: 2\na: 3\n",
			opts:  []niceyaml.SourceOption{niceyaml.WithAllowDuplicateKeys(true)},
			want:  stringtest.LinesLF("a: 3", "b: 2"),
		},
		"empty source": {
			input: "",
			want:  "null\n",
		},
		"more than one document": {
			input: "a: 1\n---\nb: 2\n",
			err:   niceyaml.ErrMultipleDocuments,
		},
		"document that does not parse": {
			input: "a: [\n",
			err:   niceyaml.ErrSyntax,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString(tc.input, tc.opts...)

			got, err := encoder.Marshal(t.Context(), source)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				require.ErrorIs(t, err, encoder.ErrEncode)

				// The error is the one that Document returns.
				_, want := source.Document()
				_, err = source.MarshalYAML(t.Context())
				assert.Equal(t, want, err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))
		})
	}

	t.Run("nil source encodes as null", func(t *testing.T) {
		t.Parallel()

		var source *niceyaml.Source

		v, err := source.MarshalYAML(t.Context())
		require.NoError(t, err)
		assert.Nil(t, v)

		got, err := encoder.Marshal(t.Context(), map[string]any{"a": source})
		require.NoError(t, err)
		assert.Equal(t, "a: null\n", string(got))
	})

	t.Run("source held by value", func(t *testing.T) {
		t.Parallel()

		// A copy of a Source copies its locks, which vet refuses, so
		// reflection makes the copy.
		held := reflect.ValueOf(niceyaml.NewSourceFromString("a: 1\n")).Elem().Interface()

		_, err := encoder.Marshal(t.Context(), map[string]any{"x": held})
		require.ErrorIs(t, err, encoder.ErrEncode)
		require.ErrorContains(t, err,
			"the type niceyaml.Source does not encode without a pointer: hold a value of type *niceyaml.Source instead")
	})

	t.Run("zero source held by value encodes as null", func(t *testing.T) {
		t.Parallel()

		var v struct {
			X niceyaml.Source `yaml:"x"`
		}

		got, err := encoder.Marshal(t.Context(), &v)
		require.NoError(t, err)
		assert.Equal(t, "x: null\n", string(got))
	})
}

func TestSource_Name(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		name     string
		filePath string
		want     string
	}{
		"with name": {
			name: "test.yaml",
			want: "test.yaml",
		},
		"empty name": {},
		"path-like name": {
			name: "/path/to/file.yaml",
			want: "/path/to/file.yaml",
		},
		"file path without name": {
			filePath: "/path/to/file.yaml",
			want:     "/path/to/file.yaml",
		},
		"name wins over file path": {
			name:     "custom",
			filePath: "/path/to/file.yaml",
			want:     "custom",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString("key: value",
				niceyaml.WithName(tc.name),
				niceyaml.WithFilePath(tc.filePath),
			)

			assert.Equal(t, tc.want, source.Name())
		})
	}
}

func TestSource_TokenAt(t *testing.T) {
	t.Parallel()

	source := niceyaml.NewSourceFromString("key: value\n")

	tcs := map[string]struct {
		pos position.Position
		// The value of the token at pos, empty where no token lies.
		want string
	}{
		"key token at start":      {pos: position.New(0, 0), want: "key"},
		"key token at end of key": {pos: position.New(0, 2), want: "key"},
		"colon token":             {pos: position.New(0, 3), want: ":"},
		"value token":             {pos: position.New(0, 5), want: "value"},
		"out of bounds line":      {pos: position.New(10, 0)},
		"negative line":           {pos: position.New(-1, 0)},
		"out of bounds column":    {pos: position.New(0, 100)},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := source.Lines().TokenAt(tc.pos)
			if tc.want == "" {
				assert.Nil(t, got)

				return
			}

			require.NotNil(t, got)
			assert.Equal(t, tc.want, got.Value)
		})
	}
}

func TestSource_View_IsIndependent(t *testing.T) {
	t.Parallel()

	source := niceyaml.NewSourceFromString("key: value\n")

	// A change to one view reaches neither the Source nor another view.
	view := source.View()
	view.AddOverlay("test1", yamltest.LineRange(0, 0, 5))
	view.AnnotateLine(0, line.Annotation{Content: "note", Placement: line.Below})

	assert.Empty(t, source.View().Overlays(0))
	assert.Empty(t, source.View().Annotations(0))

	// The view keeps its overlay and annotation.
	require.Len(t, view.Overlays(0), 1)
	assert.Equal(t, kind.Kind("test1"), view.Overlays(0)[0].Kind)
	assert.NotEmpty(t, view.Annotations(0))
	assert.Equal(t, "key: value", view.Held().Content())

	// An overlay on one line of the view does not reach the Source either.
	for i := range view.All() {
		view.AddLineOverlay(i, line.Overlay{Cols: position.NewSpan(0, 3), Kind: kind.GenericError})
	}

	assert.Empty(t, source.View().Overlays(0))

	// A fresh view renders the pristine document.
	plain := yamltest.NewXMLPrinter(printer.WithStyles(style.Styles{}))
	assert.Equal(t, "key: value", plain.Print(source.View()))
}

func TestSource_Bind(t *testing.T) {
	t.Parallel()

	// Two documents, so Source.Document refuses to pick one.
	source := niceyaml.NewSourceFromString(stringtest.LinesLF(
		"a: 1",
		"---",
		"b: 22",
	), niceyaml.WithName("two.yaml"))

	t.Run("range error binds to the document its line falls in", func(t *testing.T) {
		t.Parallel()

		docs := source.Documents()

		rng := yamltest.LineRange(2, 3, 5)
		err := source.Bind(niceyaml.NewError("too wide", niceyaml.AtRange(rng)))

		bound := yamltest.RequireSourceError(t, err)
		assert.Same(t, source, bound.Source())
		assert.Same(t, docs[1], yamltest.BoundDocument(t, bound))
		assert.Equal(t, "two.yaml:3:4: too wide", err.Error())
		assert.Equal(t, rng, yamltest.RangeOf(t, bound))

		assert.Equal(t, stringtest.JoinLF(
			"two.yaml:3:4: too wide",
			"",
			"   1 | a: 1",
			"   2 | ---",
			"   3 | b: 22",
			"     |    ^^",
		), fmt.Sprintf("%+v", err))
	})

	t.Run("position error binds to the document that holds its line", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			// The reason the position resolves to no range, when it does
			// not.
			unresolved error
			want       string
			rng        position.Range
			pos        position.Position
			// The index of the document the error binds to, or -1 for
			// none.
			doc int
		}{
			"position in the first document": {
				pos:  position.New(0, 3),
				doc:  0,
				want: "two.yaml:1:4: bad",
				rng:  yamltest.LineRange(0, 3, 4),
			},
			"position in the second document resolves to its token": {
				pos:  position.New(2, 3),
				doc:  1,
				want: "two.yaml:3:4: bad",
				rng:  yamltest.LineRange(2, 3, 5),
			},
			"position outside the source binds to no document": {
				pos:        position.New(9, 0),
				doc:        -1,
				want:       "two.yaml: bad",
				unresolved: niceyaml.ErrOutOfRange,
			},
			"column before the first binds to the document holding the line": {
				pos:        position.New(2, -3),
				doc:        1,
				want:       "two.yaml:2: document 2: bad",
				unresolved: niceyaml.ErrOutOfRange,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				err := source.Bind(niceyaml.NewError("bad", niceyaml.AtPosition(tc.pos)))
				require.EqualError(t, err, tc.want)

				bound := yamltest.RequireSourceError(t, err)

				if tc.doc < 0 {
					_, ok := bound.Document()
					assert.False(t, ok)
				} else {
					assert.Same(t, source.Documents()[tc.doc], yamltest.BoundDocument(t, bound))
				}

				got, ok := bound.Range()
				assert.Equal(t, tc.unresolved == nil, ok)
				assert.Equal(t, tc.rng, got)
				require.ErrorIs(t, bound.Unresolved(), tc.unresolved)
			})
		}
	})

	t.Run("position in a source with a syntax error binds to the document holding the line", func(t *testing.T) {
		t.Parallel()

		// The second document of three does not parse.
		broken := niceyaml.NewSourceFromString(stringtest.LinesLF(
			"a: 1",
			"---",
			"b: [1, 2",
			"---",
			"c: 3",
		), niceyaml.WithName("broken.yaml"))

		docs := yamltest.AllDocuments(t, broken, 3)
		require.NoError(t, docs[0].Err())
		require.ErrorIs(t, docs[1].Err(), niceyaml.ErrSyntax)
		require.NoError(t, docs[2].Err())

		tcs := map[string]struct {
			opt niceyaml.ErrorOption
			// The index of the document the error binds to.
			want int
			msg  string
		}{
			"position in the document above the syntax error": {
				opt:  niceyaml.AtPosition(position.New(0, 0)),
				want: 0,
				msg:  "broken.yaml:1:1: bad",
			},
			"position in the document that did not parse": {
				opt:  niceyaml.AtPosition(position.New(2, 0)),
				want: 1,
				msg:  "broken.yaml:3:1: bad",
			},
			"position in the document below the syntax error": {
				opt:  niceyaml.AtPosition(position.New(4, 3)),
				want: 2,
				msg:  "broken.yaml:5:4: bad",
			},
			"range in the document below the syntax error": {
				opt:  niceyaml.AtRange(yamltest.LineRange(4, 0, 1)),
				want: 2,
				msg:  "broken.yaml:5:1: bad",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				err := broken.Bind(niceyaml.NewError("bad", tc.opt))

				bound := yamltest.RequireSourceError(t, err)
				assert.Same(t, docs[tc.want], yamltest.BoundDocument(t, bound))
				assert.Equal(t, tc.msg, err.Error())
				require.NoError(t, bound.Unresolved())
			})
		}
	})

	t.Run("position in a source of one document that does not parse binds to it", func(t *testing.T) {
		t.Parallel()

		broken := niceyaml.NewSourceFromString("a: [\n", niceyaml.WithName("broken.yaml"))
		err := broken.Bind(niceyaml.NewError("bad", niceyaml.AtPosition(position.New(0, 0))))

		bound := yamltest.RequireSourceError(t, err)
		assert.Same(t, broken.AllDocuments()[0], yamltest.BoundDocument(t, bound))
		assert.Equal(t, "broken.yaml:1:1: bad", err.Error())
	})

	t.Run("path error resolves in the one document", func(t *testing.T) {
		t.Parallel()

		// A path resolves in the document Source.Document returns, so a
		// caller holding a configuration file binds through the source.
		one := niceyaml.NewSourceFromString(stringtest.LinesLF(
			"# header",
			"a: 1",
			"b: 22",
		), niceyaml.WithName("one.yaml"))
		doc := yamltest.Document(t, one)

		err := one.Bind(yamltest.ErrorAt("bad", "b"))

		bound := yamltest.RequireSourceError(t, err)
		assert.Equal(t, "one.yaml:3:4: $.b: bad", err.Error())
		assert.Same(t, doc, yamltest.BoundDocument(t, bound))
		assert.Equal(t, yamltest.LineRange(2, 3, 5), yamltest.RangeOf(t, bound))

		assert.Equal(t, stringtest.JoinLF(
			"one.yaml:3:4: $.b: bad",
			"",
			"   1 | # header",
			"   2 | a: 1",
			"   3 | b: 22",
			"     |    ^^",
		), fmt.Sprintf("%+v", err))
	})

	t.Run("missing path binds to the one document", func(t *testing.T) {
		t.Parallel()

		one := niceyaml.NewSourceFromString(stringtest.LinesLF("a: 1", "b: 2"), niceyaml.WithName("one.yaml"))
		doc := yamltest.Document(t, one)

		err := one.Bind(niceyaml.NewError("bad", niceyaml.AtPath(paths.Current().Child("zz").Index(0))))

		bound := yamltest.RequireSourceError(t, err)
		assert.Equal(t, "one.yaml:1:1: $.zz[0]: bad", err.Error())
		assert.Same(t, doc, yamltest.BoundDocument(t, bound))
		require.NoError(t, bound.Unresolved())

		near, ok := bound.Nearest()
		require.True(t, ok)
		assert.Equal(t, "$", near.String())
	})

	t.Run("wildcard path binds to the one document", func(t *testing.T) {
		t.Parallel()

		one := niceyaml.NewSourceFromString(stringtest.LinesLF("a: 1", "b: 2"), niceyaml.WithName("one.yaml"))
		doc := yamltest.Document(t, one)

		err := one.Bind(niceyaml.NewError("bad", niceyaml.AtPath(paths.Current().Child("zz").IndexAll())))

		bound := yamltest.RequireSourceError(t, err)
		assert.Equal(t, "one.yaml: $.zz[*]: bad", err.Error())
		assert.Same(t, doc, yamltest.BoundDocument(t, bound))
		require.ErrorIs(t, bound.Unresolved(), paths.ErrWildcard)

		_, ok := bound.Range()
		assert.False(t, ok)
	})

	t.Run("path error after a blank line before an explicit key", func(t *testing.T) {
		t.Parallel()

		// The lexer drops the blank line between the flow sequence and the
		// "?", but the source keeps it. So the key after the explicit
		// entry keeps its line number and the excerpt shows its line.
		keyed := niceyaml.NewSourceFromString(
			stringtest.LinesLF(
				"tags: [a, b]",
				"",
				"? key",
				": value",
				"port: http",
			),
			niceyaml.WithName("f.yaml"),
		)

		err := keyed.Bind(yamltest.ErrorAt("bad port", "port"))

		bound := yamltest.RequireSourceError(t, err)
		assert.Equal(t, "f.yaml:5:7: $.port: bad port", err.Error())
		assert.Equal(t, yamltest.LineRange(4, 6, 10), yamltest.RangeOf(t, bound))

		assert.Equal(t, stringtest.JoinLF(
			"f.yaml:5:7: $.port: bad port",
			"",
			"   3 | ? key",
			"   4 | : value",
			"   5 | port: http",
			"     |       ^^^^",
		), fmt.Sprintf("%+v", err))
	})

	t.Run("path error resolves nowhere in several documents", func(t *testing.T) {
		t.Parallel()

		// The source holds two documents and Bind picks neither. So the
		// error keeps its message and name and no position, and names the
		// reason in place of the excerpt.
		err := source.Bind(yamltest.ErrorAt("bad", "b"))

		bound := yamltest.RequireSourceError(t, err)
		assert.Equal(t, "two.yaml: $.b: bad", err.Error())

		_, ok := bound.Document()
		assert.False(t, ok)

		rangeErr := bound.Unresolved()
		require.ErrorIs(t, rangeErr, niceyaml.ErrPathNeedsDocument)
		require.ErrorIs(t, rangeErr, niceyaml.ErrMultipleDocuments)

		assert.Equal(t, stringtest.JoinLF(
			"two.yaml: $.b: bad",
			"",
			"no excerpt: path needs a document to resolve in: $.b: multiple documents in source: 2 documents",
		), fmt.Sprintf("%+v", err))
	})

	t.Run("path error binds to the document Document returns", func(t *testing.T) {
		t.Parallel()

		// The empty documents do not count, so the path resolves in the
		// document with content, wherever it sits in the file. A stream of
		// "..." markers alone holds one empty document, as an empty file
		// does, so a path resolves in that document and finds nothing
		// there.
		tcs := map[string]struct {
			input string
			want  string
			// The reason the path resolves to no range, when it does not.
			unresolved error
		}{
			"empty document below": {
				input: stringtest.LinesLF("b: 2", "---"),
				want:  "one.yaml:1:4: $.b: bad",
			},
			"empty documents above": {
				input: stringtest.LinesLF("---", "---", "b: 2"),
				want:  "one.yaml:3:4: $.b: bad",
			},
			"stream of markers alone": {
				input:      "...\n",
				want:       "one.yaml: $.b: bad",
				unresolved: paths.ErrNoDocument,
			},
			"empty file": {
				input:      "",
				want:       "one.yaml: $.b: bad",
				unresolved: paths.ErrNoDocument,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				src := niceyaml.NewSourceFromString(tc.input, niceyaml.WithName("one.yaml"))
				err := src.Bind(yamltest.ErrorAt("bad", "b"))
				require.EqualError(t, err, tc.want)

				bound := yamltest.RequireSourceError(t, err)
				assert.Same(t, yamltest.Document(t, src), yamltest.BoundDocument(t, bound))
				require.ErrorIs(t, bound.Unresolved(), tc.unresolved)
				require.NotErrorIs(t, bound.Unresolved(), niceyaml.ErrPathNeedsDocument)
			})
		}
	})

	t.Run("path error in a source that does not parse names the parse error", func(t *testing.T) {
		t.Parallel()

		broken := niceyaml.NewSourceFromString("a: [\n", niceyaml.WithName("broken.yaml"))
		_, parseErr := broken.File()
		require.Error(t, parseErr)

		err := broken.Bind(yamltest.ErrorAt("bad", "a"))

		bound := yamltest.RequireSourceError(t, err)

		_, ok := bound.Document()
		assert.False(t, ok)

		rangeErr := bound.Unresolved()
		require.ErrorIs(t, rangeErr, niceyaml.ErrPathNeedsDocument)
		assert.Contains(t, rangeErr.Error(), parseErr.Error())
	})

	t.Run("each location in a tree finds its own document", func(t *testing.T) {
		t.Parallel()

		docs := source.Documents()

		err := source.Bind(errors.Join(
			niceyaml.NewError("bad a", niceyaml.AtPosition(position.New(0, 3))),
			niceyaml.NewError("bad b", niceyaml.AtPosition(position.New(2, 3))),
		))

		bound := yamltest.RequireSourceError(t, err)

		_, ok := bound.Document()
		assert.False(t, ok)

		children := yamltest.ProblemsOf(bound)
		require.Len(t, children, 2)
		assert.Same(t, docs[0], yamltest.BoundDocument(t, children[0].Bound))
		assert.Same(t, docs[1], yamltest.BoundDocument(t, children[1].Bound))
	})

	t.Run("nested path errors resolve nowhere in several documents", func(t *testing.T) {
		t.Parallel()

		err := source.Bind(niceyaml.NewSummary("2 problems",
			yamltest.ErrorAt("bad a", "a"),
			yamltest.ErrorAt("bad b", "b"),
		))

		bound := yamltest.RequireSourceError(t, err)

		for _, child := range yamltest.ProblemsOf(bound) {
			rangeErr := child.Bound.Unresolved()
			require.ErrorIs(t, rangeErr, niceyaml.ErrPathNeedsDocument)
		}

		// The root does not carry a location of its own, so the %+v verb
		// lists the children and does not print an excerpt line.
		assert.Equal(t, stringtest.JoinLF(
			"two.yaml: 2 problems",
			"|-- $.a: bad a",
			"`-- $.b: bad b",
		), fmt.Sprintf("%+v", err))
	})

	t.Run("error without a location names the source", func(t *testing.T) {
		t.Parallel()

		err := source.Bind(errors.New("plain"))

		assert.Same(t, source, yamltest.RequireSourceError(t, err).Source())
		assert.Equal(t, "two.yaml: plain", err.Error())
	})

	t.Run("nil and bound errors come back as they are", func(t *testing.T) {
		t.Parallel()

		require.NoError(t, source.Bind(nil))

		docs := source.Documents()

		bound := docs[1].Bind(yamltest.ErrorAt("bad", "b"))
		assert.Same(t, bound, source.Bind(bound))
	})
}

// rewordError wraps an error under a text of its own.
type rewordError struct {
	err  error
	text string
}

func (e *rewordError) Error() string { return e.text }

func (e *rewordError) Unwrap() error { return e.err }

func TestSource_Bind_GoYAMLError(t *testing.T) {
	t.Parallel()

	src := niceyaml.NewSourceFromString(stringtest.LinesLF("a: 1", "---", "b: x"),
		niceyaml.WithName("f.yaml"), niceyaml.WithExcerpts(false))
	docs := yamltest.Documents(t, src, 2)

	var target struct {
		B int `yaml:"b"`
	}

	// The go-yaml decoder rejects the value of b at a token of the second
	// document. The source holds two documents, so the error binds in the
	// one that holds the token, at the path of the value.
	err := src.Bind(yaml.NodeToValue(docs[1].AST(), &target))
	require.EqualError(t, err, "f.yaml:3:4: $.b: cannot unmarshal string into Go struct field .B of type int")

	var typeErr *yaml.TypeError

	require.ErrorAs(t, err, &typeErr)
	assert.Same(t, docs[1], yamltest.BoundDocument(t, yamltest.RequireSourceError(t, err)))

	// A wrapper of its own type takes the message without the excerpt of
	// go-yaml, as a wrapper that fmt.Errorf builds does.
	t.Run("a wrapper of its own type with several branches", func(t *testing.T) {
		t.Parallel()

		err := src.Bind(listError{yaml.NodeToValue(docs[1].AST(), &target), errNameRequired})
		require.EqualError(t, err, stringtest.JoinLF(
			"f.yaml: cannot unmarshal string into Go struct field .B of type int; name is required",
			"f.yaml:3:4: $.b: cannot unmarshal string into Go struct field .B of type int",
		))
		assert.NotContains(t, niceyaml.FormatError(err), "b: x")
	})

	// Excerpts are off, but a message keeps the excerpt of go-yaml where a
	// wrapper rewrites the text of the go-yaml error.
	t.Run("a wrapper that rewrites the text keeps the excerpt of go-yaml", func(t *testing.T) {
		t.Parallel()

		raw := yaml.NodeToValue(docs[1].AST(), &struct {
			B int `yaml:"b"`
		}{})

		tcs := map[string]struct {
			err  error
			want bool
		}{
			"unchanged text": {err: fmt.Errorf("load: %w", raw)},
			"indented text": {
				err: &rewordError{
					text: "load:\n  " + strings.ReplaceAll(raw.Error(), "\n", "\n  "),
					err:  raw,
				},
				want: true,
			},
			"quoted text": {
				err:  &rewordError{text: fmt.Sprintf("load: %q", raw.Error()), err: raw},
				want: true,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				assert.Equal(t, tc.want, strings.Contains(src.Bind(tc.err).Error(), "b: x"))
			})
		}
	})

	// The Source builds the tokens of Source.Tokens and Node.Tokens apart
	// from its parse. A go-yaml error at one of them thus binds as an
	// error without a location does. AtToken locates an Error at such a
	// token.
	t.Run("an error at a token of Source.Tokens has no location", func(t *testing.T) {
		t.Parallel()

		srcTokens, docTokens := src.Tokens(), docs[1].Tokens()

		bound := src.Bind(&yaml.SyntaxError{Message: "m", Token: srcTokens[len(srcTokens)-1]})
		require.EqualError(t, bound, "f.yaml: m")

		_, placed := yamltest.RequireSourceError(t, bound).Position()
		assert.False(t, placed)

		// The document binds an error without a location at itself.
		unlocated := docs[1].Bind(errors.New("m"))
		require.EqualError(t, docs[1].Bind(&yaml.SyntaxError{Message: "m", Token: docTokens[len(docTokens)-1]}),
			unlocated.Error())

		located := src.Bind(niceyaml.NewError("m", niceyaml.AtToken(srcTokens[len(srcTokens)-1])))
		require.EqualError(t, located, "f.yaml:3:4: m")
	})

	// The "?" of an explicit key is the token of the key node, so an error
	// there names the key. A rejection of a value names the mapping that
	// the "?" starts.
	t.Run("an error at the question mark of a key", func(t *testing.T) {
		t.Parallel()

		src := niceyaml.NewSourceFromString(stringtest.LinesLF("i:", "  ? a", "  : 1", "  ? b", "  : 2"))

		inner, err := yamltest.Document(t, src).At(paths.Current().Child("i"))
		require.NoError(t, err)

		mapping, ok := inner.AST().(*ast.MappingNode)
		require.True(t, ok)

		first, second := mapping.Values[0].Key.GetToken(), mapping.Values[1].Key.GetToken()

		require.EqualError(t, src.Bind(&yaml.SyntaxError{Message: "m", Token: first}), "2:5: $.i.a~: m")
		require.EqualError(t, src.Bind(&yaml.SyntaxError{Message: "m", Token: second}), "4:5: $.i.b~: m")
		require.EqualError(t, src.Bind(&yaml.UnexpectedNodeTypeError{
			Actual: ast.MappingType, Expected: ast.StringType, Token: first,
		}), "1:1: $.i: mapping was used where string is expected")
	})

	// A go-yaml error without a token has nothing to locate, so it binds
	// with its message alone.
	t.Run("an error without a token has no location", func(t *testing.T) {
		t.Parallel()

		err := src.Bind(fmt.Errorf("check: %w", &yaml.SyntaxError{Message: "must be a number"}))
		require.EqualError(t, err, "f.yaml: check: must be a number")

		var syntaxErr *yaml.SyntaxError

		require.ErrorAs(t, err, &syntaxErr)

		_, placed := yamltest.RequireSourceError(t, err).Position()
		assert.False(t, placed)
	})
}

func TestSource_Bind_RoutesDocuments(t *testing.T) {
	t.Parallel()

	// Four documents, the second holding a comment alone.
	commented := stringtest.LinesLF(
		"a: 1",
		"---",
		"# only",
		"---",
		"b: 2",
		"---",
		"c: 3",
	)
	// Three documents, each a header alone.
	headers := stringtest.LinesLF("---", "---", "---")
	// Two documents, the first of which ends at a marker with a comment.
	marked := stringtest.LinesLF("a: 1", "... # e", "k: v")

	tcs := map[string]struct {
		input string
		line  int
		// The index of the document the error binds to, or -1 for none.
		want int
	}{
		"first line of the first document":   {input: commented, line: 0, want: 0},
		"header of a comment-only document":  {input: commented, line: 1, want: 1},
		"comment of a comment-only document": {input: commented, line: 2, want: 1},
		"header of a middle document":        {input: commented, line: 3, want: 2},
		"content of a middle document":       {input: commented, line: 4, want: 2},
		"last line of the last document":     {input: commented, line: 6, want: 3},
		"line past the last document":        {input: commented, line: 7, want: -1},
		"first of several headers":           {input: headers, line: 0, want: 0},
		"middle of several headers":          {input: headers, line: 1, want: 1},
		"last of several headers":            {input: headers, line: 2, want: 2},
		"line of an empty source":            {input: "", line: 0, want: -1},
		"commented end marker of a document": {input: marked, line: 1, want: 0},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString(tc.input)

			// A line of an empty document binds to that document, which
			// Documents leaves out beside one with content.
			docs := source.AllDocuments()

			rng := yamltest.LineRange(tc.line, 0, 1)

			bound := yamltest.RequireSourceError(t, source.Bind(niceyaml.NewError("bad", niceyaml.AtRange(rng))))

			if tc.want < 0 {
				_, ok := bound.Document()
				assert.False(t, ok)

				return
			}

			assert.Same(t, docs[tc.want], yamltest.BoundDocument(t, bound))
		})
	}
}

func TestNewSourceFromReader(t *testing.T) {
	t.Parallel()

	t.Run("reads to the end", func(t *testing.T) {
		t.Parallel()

		source, err := niceyaml.NewSourceFromReader(strings.NewReader("key: value\n"), niceyaml.WithName("<stdin>"))
		require.NoError(t, err)
		assert.Equal(t, "<stdin>", source.Name())
		assert.Empty(t, source.FilePath())

		doc := yamltest.Document(t, source)

		got, err := doc.Decode[map[string]string](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"key": "value"}, got)
	})

	t.Run("reports a read error", func(t *testing.T) {
		t.Parallel()

		denied := &fs.PathError{Op: "open", Path: "/cache/app.yaml", Err: fs.ErrPermission}

		tcs := map[string]struct {
			err      error
			is       error
			want     string
			wantName string
			opts     []niceyaml.SourceOption
		}{
			"named": {
				err:      errReadFailed,
				is:       errReadFailed,
				opts:     []niceyaml.SourceOption{niceyaml.WithName("<stdin>")},
				want:     "<stdin>: read failed",
				wantName: "<stdin>",
			},
			"unnamed": {
				err:  errReadFailed,
				is:   errReadFailed,
				want: "read failed",
			},
			"path error": {
				// The name of the Source replaces the path in the message.
				err:      denied,
				is:       fs.ErrPermission,
				opts:     []niceyaml.SourceOption{niceyaml.WithName("remote")},
				want:     "remote: " + fs.ErrPermission.Error(),
				wantName: "remote",
			},
			"path error under the context of the reader": {
				// The message keeps the context that the reader put around
				// the path error, and the path with it.
				err:      fmt.Errorf("fetch https://example.com/app.yaml: %w", denied),
				is:       fs.ErrPermission,
				opts:     []niceyaml.SourceOption{niceyaml.WithName("remote")},
				want:     "remote: fetch https://example.com/app.yaml: open /cache/app.yaml: " + fs.ErrPermission.Error(),
				wantName: "remote",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				_, err := niceyaml.NewSourceFromReader(iotest.ErrReader(tc.err), tc.opts...)
				require.ErrorIs(t, err, tc.is)
				assert.Equal(t, tc.want, err.Error())
				assert.False(t, niceyaml.IsInvalid(err))

				bound := slices.Collect(niceyaml.Bindings(err))
				require.Len(t, bound, 1)
				assert.Equal(t, tc.wantName, bound[0].Name())
			})
		}
	})
}

// NewSourceFromFile names the Source by the path as given and gives it the
// absolute path of the file, built from the working directory at the time
// of the read. The test changes the process's working directory, so it
// does not run in parallel.
//
//nolint:paralleltest // See above.
func TestNewSourceFromFile(t *testing.T) {
	dir := t.TempDir()
	file := yamltest.WriteFile(t, dir, "configs/app.yaml", "key: value\n")

	t.Chdir(dir)

	tcs := map[string]struct {
		path         string
		wantName     string
		wantFilePath string
		opts         []niceyaml.SourceOption
	}{
		"relative path": {
			path:         "configs/app.yaml",
			wantName:     "configs/app.yaml",
			wantFilePath: file,
		},
		"relative path with dot elements": {
			path:         "./configs/../configs/app.yaml",
			wantName:     "./configs/../configs/app.yaml",
			wantFilePath: file,
		},
		"absolute path": {
			path:         file,
			wantName:     file,
			wantFilePath: file,
		},
		"name option": {
			path:         "configs/app.yaml",
			opts:         []niceyaml.SourceOption{niceyaml.WithName("app")},
			wantName:     "app",
			wantFilePath: file,
		},
		"file path option": {
			path:         "configs/app.yaml",
			opts:         []niceyaml.SourceOption{niceyaml.WithFilePath("virtual/app.yaml")},
			wantName:     "configs/app.yaml",
			wantFilePath: "virtual/app.yaml",
		},
	}

	for name, tc := range tcs {
		//nolint:paralleltest // See above.
		t.Run(name, func(t *testing.T) {
			source, err := niceyaml.NewSourceFromFile(tc.path, tc.opts...)
			require.NoError(t, err)

			// The Source keeps the path at which the read found the file,
			// also after the working directory changes.
			t.Chdir(t.TempDir())

			assert.Equal(t, tc.wantName, source.Name())
			assert.Equal(t, tc.wantFilePath, source.FilePath())

			doc := yamltest.Document(t, source)
			assert.Equal(t, tc.wantFilePath, doc.FilePath())

			got, err := doc.Decode[map[string]string](t.Context())
			require.NoError(t, err)
			assert.Equal(t, map[string]string{"key": "value"}, got)
		})
	}

	// The message opens with the name of the Source, drawn as escape.Line
	// draws it. The reason that the system gives follows the name.
	readErrs := map[string]struct {
		is           error
		path         string
		wantPrefix   string
		wantName     string
		wantFilePath string
		opts         []niceyaml.SourceOption
		unix         bool
	}{
		"missing file": {
			path:         "configs/missing.yaml",
			is:           fs.ErrNotExist,
			wantPrefix:   "configs/missing.yaml: ",
			wantName:     "configs/missing.yaml",
			wantFilePath: filepath.Join(dir, "configs", "missing.yaml"),
		},
		"missing file with a line feed and an escape in its name": {
			path:         "no\nsuch\x1b[31m.yaml",
			is:           fs.ErrNotExist,
			wantPrefix:   "no\u240asuch\u241b[31m.yaml: ",
			wantName:     "no\nsuch\x1b[31m.yaml",
			wantFilePath: dir + string(filepath.Separator) + "no\nsuch\x1b[31m.yaml",
		},
		"missing file with options": {
			path: "configs/missing.yaml",
			opts: []niceyaml.SourceOption{
				niceyaml.WithName("defaults"),
				niceyaml.WithFilePath("virtual/app.yaml"),
			},
			is:           fs.ErrNotExist,
			wantPrefix:   "defaults: ",
			wantName:     "defaults",
			wantFilePath: "virtual/app.yaml",
		},
		"directory": {
			// The open of a directory succeeds, and the read that follows
			// it fails.
			path:         "configs",
			wantPrefix:   "configs: ",
			wantName:     "configs",
			wantFilePath: filepath.Join(dir, "configs"),
			unix:         true,
		},
	}

	for name, tc := range readErrs {
		//nolint:paralleltest // See above.
		t.Run(name, func(t *testing.T) {
			if tc.unix && runtime.GOOS == "windows" {
				t.Skip("Windows does not open a directory as a file")
			}

			_, err := niceyaml.NewSourceFromFile(tc.path, tc.opts...)
			require.Error(t, err)

			if tc.is != nil {
				require.ErrorIs(t, err, tc.is)
			}

			assert.False(t, niceyaml.IsInvalid(err))

			pathErr, ok := errors.AsType[*fs.PathError](err)
			require.True(t, ok, "the chain keeps the error of the system")
			assert.Equal(t, tc.path, pathErr.Path)
			assert.Equal(t, tc.wantPrefix+pathErr.Err.Error(), err.Error())

			bound := slices.Collect(niceyaml.Bindings(err))
			require.Len(t, bound, 1)
			assert.Equal(t, tc.wantName, bound[0].Name())
			assert.Equal(t, tc.wantFilePath, bound[0].FilePath())
		})
	}
}

func TestNewSourceFromFile_DotDotAfterSymlink(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("Windows drops a .. element as text before it follows a symlink")
	}

	// With link leading to real/sub, the OS reads link/../doc.yaml as
	// real/doc.yaml, whose directive names real/schema.json. The
	// schema.json beside link, which cleaning the path as text names,
	// accepts any document.
	dir := t.TempDir()
	yamltest.WriteFiles(t, dir, map[string]string{
		"real/doc.yaml":       yamltest.SchemaDirective("./schema.json", "name: 1\n"),
		"real/schema.json":    `{"properties": {"name": {"type": "string"}}}`,
		"real/sub/inner.yaml": yamltest.SchemaDirective("./inner.json", "name: a\n"),
		"real/sub/inner.json": `{"properties": {"name": {"type": "string"}}}`,
		"schema.json":         `{}`,
	})
	yamltest.SymlinkOrSkip(t, filepath.Join("real", "sub"), filepath.Join(dir, "link"))

	physical, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)

	tcs := map[string]struct {
		path         string
		wantFilePath string
		invalid      bool
	}{
		// The test builds each path as text, because filepath.Join cleans
		// it.
		"dot-dot after a symlink": {
			path:         dir + "/link/../doc.yaml",
			wantFilePath: filepath.Join(physical, "real", "doc.yaml"),
			invalid:      true,
		},
		"symlinked name without a dot-dot": {
			path:         dir + "/link/inner.yaml",
			wantFilePath: filepath.Join(dir, "link", "inner.yaml"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source, err := niceyaml.NewSourceFromFile(tc.path)
			require.NoError(t, err)

			assert.Equal(t, tc.path, source.Name())
			assert.Equal(t, tc.wantFilePath, source.FilePath())

			reg := schema.NewRegistry(
				schema.WithAccess(schema.Unrestricted()),
				schema.WithResolvers(schema.Directive()),
			)

			err = source.ValidateDocuments(t.Context(), reg)
			if !tc.invalid {
				require.NoError(t, err)

				return
			}

			require.Error(t, err)
			assert.True(t, niceyaml.IsInvalid(err), err.Error())
			assert.Contains(t, err.Error(), tc.path+`:2:7: $.name: expected "string", got "integer"`)
		})
	}
}

func TestSource_FS(t *testing.T) {
	t.Parallel()

	const text = "key: value\n"

	// A pointer compares by identity, so the test tells this file system
	// from any other.
	fsys := yamltest.MapFS(map[string]string{"configs/app.yaml": text})
	bundle := &fsys

	fromFS, err := niceyaml.NewSourceFromFS(bundle, "configs/app.yaml")
	require.NoError(t, err)

	replaced, err := niceyaml.NewSourceFromFS(bundle, "configs/app.yaml", niceyaml.WithFS(nil))
	require.NoError(t, err)

	tcs := map[string]struct {
		source *niceyaml.Source
		want   fs.FS
	}{
		"NewSourceFromFS keeps its file system": {
			source: fromFS,
			want:   bundle,
		},
		"WithFS sets it for a source built from bytes": {
			source: niceyaml.NewSourceFromBytes([]byte(text),
				niceyaml.WithFilePath("configs/app.yaml"), niceyaml.WithFS(bundle)),
			want: bundle,
		},
		"WithFS sets it for a source with no path": {
			source: niceyaml.NewSourceFromString(text, niceyaml.WithFS(bundle)),
			want:   bundle,
		},
		"a later option replaces it": {
			source: replaced,
		},
		"a source with a path alone has none": {
			source: niceyaml.NewSourceFromString(text, niceyaml.WithFilePath("configs/app.yaml")),
		},
		"a source with no path has none": {
			source: niceyaml.NewSourceFromString(text),
		},
		"a nil source has none": {},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if tc.want == nil {
				assert.Nil(t, tc.source.FS())
			} else {
				assert.Same(t, tc.want, tc.source.FS())
			}

			if tc.source == nil {
				return
			}

			doc := yamltest.Document(t, tc.source)

			if tc.want == nil {
				assert.Nil(t, doc.FS())
			} else {
				assert.Same(t, tc.want, doc.FS())
			}
		})
	}
}

func TestNewSourceFromFS(t *testing.T) {
	t.Parallel()

	fsys := yamltest.MapFS(map[string]string{"configs/app.yaml": "key: value\n"})

	t.Run("reads the file and sets its path", func(t *testing.T) {
		t.Parallel()

		source, err := niceyaml.NewSourceFromFS(fsys, "configs/app.yaml")
		require.NoError(t, err)
		assert.Equal(t, "configs/app.yaml", source.FilePath())
		assert.Equal(t, "configs/app.yaml", source.Name())

		doc := yamltest.Document(t, source)
		assert.Equal(t, "configs/app.yaml", doc.FilePath())
	})

	t.Run("options apply after the path", func(t *testing.T) {
		t.Parallel()

		source, err := niceyaml.NewSourceFromFS(fsys, "configs/app.yaml", niceyaml.WithName("app"))
		require.NoError(t, err)
		assert.Equal(t, "app", source.Name())
		assert.Equal(t, "configs/app.yaml", source.FilePath())
	})

	t.Run("reports a missing file", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			want     string
			wantName string
			opts     []niceyaml.SourceOption
		}{
			"by its path": {
				want:     "configs/missing.yaml: " + fs.ErrNotExist.Error(),
				wantName: "configs/missing.yaml",
			},
			"by its name": {
				opts:     []niceyaml.SourceOption{niceyaml.WithName("defaults")},
				want:     "defaults: " + fs.ErrNotExist.Error(),
				wantName: "defaults",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				_, err := niceyaml.NewSourceFromFS(fsys, "configs/missing.yaml", tc.opts...)
				require.ErrorIs(t, err, fs.ErrNotExist)
				assert.Equal(t, tc.want, err.Error())
				assert.False(t, niceyaml.IsInvalid(err))

				var pathErr *fs.PathError

				require.ErrorAs(t, err, &pathErr, "the chain keeps the error of the file system")

				bound := slices.Collect(niceyaml.Bindings(err))
				require.Len(t, bound, 1)
				assert.Equal(t, tc.wantName, bound[0].Name())
				assert.Equal(t, "configs/missing.yaml", bound[0].FilePath())
			})
		}
	})

	t.Run("reports a file that opens and does not read", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			want     string
			wantName string
			opts     []niceyaml.SourceOption
		}{
			"by its path": {
				want:     "configs/app\u240a.yaml: " + fs.ErrPermission.Error(),
				wantName: "configs/app\n.yaml",
			},
			"by its name": {
				opts:     []niceyaml.SourceOption{niceyaml.WithName("defaults")},
				want:     "defaults: " + fs.ErrPermission.Error(),
				wantName: "defaults",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				fsys := unreadableFS{err: fs.ErrPermission}

				_, err := niceyaml.NewSourceFromFS(fsys, "configs/app\n.yaml", tc.opts...)
				require.ErrorIs(t, err, fs.ErrPermission)
				assert.Equal(t, tc.want, err.Error())
				assert.False(t, niceyaml.IsInvalid(err))

				pathErr, ok := errors.AsType[*fs.PathError](err)
				require.True(t, ok, "the chain keeps the error of the file system")
				assert.Equal(t, "read", pathErr.Op)

				bound := slices.Collect(niceyaml.Bindings(err))
				require.Len(t, bound, 1)
				assert.Equal(t, tc.wantName, bound[0].Name())
				assert.Equal(t, "configs/app\n.yaml", bound[0].FilePath())
			})
		}
	})
}

// unreadableFS is a file system whose every file opens, and whose every
// read of a file fails with a [*fs.PathError] that holds err.
type unreadableFS struct{ err error }

func (f unreadableFS) Open(name string) (fs.File, error) {
	return unreadableFile{name: name, err: f.err}, nil
}

// unreadableFile is a file of an [unreadableFS].
type unreadableFile struct {
	err  error
	name string
}

func (f unreadableFile) Stat() (fs.FileInfo, error) {
	return nil, &fs.PathError{Op: "stat", Path: f.name, Err: f.err}
}

func (f unreadableFile) Read([]byte) (int, error) {
	return 0, &fs.PathError{Op: "read", Path: f.name, Err: f.err}
}

func (unreadableFile) Close() error { return nil }

func TestSource_Decode(t *testing.T) {
	t.Parallel()

	type config struct {
		Name string `yaml:"name"`
	}

	t.Run("decodes the one document", func(t *testing.T) {
		t.Parallel()

		called := false

		source := niceyaml.NewSourceFromString("name: test\n")

		got, err := source.Decode[config](t.Context(), niceyaml.WithValidator(
			niceyaml.ValidatorFunc(func(_ context.Context, n *niceyaml.Node) error {
				called = true

				assert.True(t, n.Path().IsRoot())

				return nil
			}),
		))
		require.NoError(t, err)
		assert.Equal(t, config{Name: "test"}, got)
		assert.True(t, called, "the validator of the call runs on the root")
	})

	t.Run("starts from the defaults that Node.Decode starts from", func(t *testing.T) {
		t.Parallel()

		source := niceyaml.NewSourceFromString("seats: 40\n")

		got, err := source.Decode[defaultsCafe](t.Context(), defaultsDecoding)
		require.NoError(t, err)

		want, err := yamltest.Document(t, source).Decode[defaultsCafe](t.Context(), defaultsDecoding)
		require.NoError(t, err)
		assert.Equal(t, want, got)
		assert.Equal(t, 40, got.Seats)
		assert.Equal(t, "SEK", got.Currency)
		assert.Equal(t, 9101, got.Kitchen.Port)
	})

	t.Run("DecodeInto keeps the fields the document leaves out", func(t *testing.T) {
		t.Parallel()

		source := niceyaml.NewSourceFromString("{}\n")

		cfg := config{Name: "default"}
		require.NoError(t, source.DecodeInto(t.Context(), &cfg))
		assert.Equal(t, config{Name: "default"}, cfg)
	})

	t.Run("decodes the one document beside an empty one", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]string{
			"empty document below":  stringtest.LinesLF("name: a", "---"),
			"empty documents above": stringtest.LinesLF("---", "# head", "---", "name: a"),
		}

		for name, input := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				source := niceyaml.NewSourceFromString(input)

				got, err := source.Decode[config](t.Context())
				require.NoError(t, err)
				assert.Equal(t, config{Name: "a"}, got)

				cfg := config{Name: "default"}
				require.NoError(t, source.DecodeInto(t.Context(), &cfg))
				assert.Equal(t, config{Name: "a"}, cfg)
			})
		}
	})

	t.Run("several documents return the error Document returns", func(t *testing.T) {
		t.Parallel()

		source := niceyaml.NewSourceFromString(stringtest.LinesLF(
			"name: a",
			"---",
			"name: b",
		), niceyaml.WithName("two.yaml"))

		got, err := source.Decode[config](t.Context())
		require.ErrorIs(t, err, niceyaml.ErrMultipleDocuments)
		assert.Equal(t, config{}, got)
		assert.Equal(t, "two.yaml:2:1: multiple documents in source: 2 documents", err.Error())
	})

	t.Run("a hash right after a comma fails at the hash", func(t *testing.T) {
		t.Parallel()

		// YAML opens a comment only after white space, and yaml.Unmarshal
		// reads this text as [a, b, c].
		source := niceyaml.NewSourceFromString("---\n[ a, b, c,#invalid\n]\n")

		_, err := source.Decode[any](t.Context())
		require.ErrorIs(t, err, niceyaml.ErrSyntax)
		assert.Equal(t, "2:11: a comment must follow white space", err.Error())
	})

	t.Run("a decode error binds to the source", func(t *testing.T) {
		t.Parallel()

		source := niceyaml.NewSourceFromString("name: [1]\n", niceyaml.WithName("x.yaml"))

		_, err := source.Decode[config](t.Context())
		assert.Same(t, source, yamltest.RequireSourceError(t, err).Source())
	})
}

func TestSource_SelfValidate(t *testing.T) {
	t.Parallel()

	type config struct {
		Servers []minPort `yaml:"servers"`
	}

	// The second server does not set a port, whatever the Source holds.
	failing := func() *config {
		return &config{Servers: []minPort{{Port: 80}, {}}}
	}

	// The file that holds the value failing returns.
	held := stringtest.LinesLF(
		"servers:",
		"  - port: 80",
		"  - {}",
	)

	// The walk runs through the one document of the Source, so one call
	// validates a value with a file behind it and a value with none. An
	// empty Source does not hold a line for the error, so its text is the
	// path and the message.
	tcs := map[string]struct {
		source string
		name   string
		want   string
		// Whether the Source holds the second server, whose line the
		// excerpt of the error then shows.
		located bool
	}{
		"no file": {
			want: "$.servers[1].port: port must be at least 1",
		},
		"no file under a name": {
			name: "defaults",
			want: "defaults: $.servers[1].port: port must be at least 1",
		},
		"file of comments alone": {
			source: "# every default applies\n",
			name:   "app.yaml",
			want:   "app.yaml: $.servers[1].port: port must be at least 1",
		},
		"file that holds the value": {
			source:  held,
			name:    "app.yaml",
			want:    "app.yaml:3:3: $.servers[1].port: port must be at least 1",
			located: true,
		},
		"file that holds the value above a trailing header": {
			source:  held + "---\n",
			name:    "app.yaml",
			want:    "app.yaml:3:3: $.servers[1].port: port must be at least 1",
			located: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString(tc.source, niceyaml.WithName(tc.name))

			wantFormat := tc.want
			if tc.located {
				wantFormat = stringtest.JoinLF(tc.want, "", "   3 |   - {}", "     |   ^")
			}

			err := source.SelfValidate(t.Context(), failing())
			require.EqualError(t, err, tc.want)
			assert.True(t, niceyaml.IsInvalid(err))
			assert.Equal(t, wantFormat, niceyaml.FormatError(err, niceyaml.WithContextLines(0)))

			bound := yamltest.RequireSourceError(t, err)
			assert.Same(t, source, bound.Source())

			_, ok := bound.Position()
			assert.Equal(t, tc.located, ok)

			// The root Node of the document returns the same error.
			doc := yamltest.Document(t, source)
			require.EqualError(t, doc.SelfValidate(t.Context(), failing()), tc.want)

			// The walk runs whatever WithSelfValidation says.
			require.EqualError(t,
				source.SelfValidate(t.Context(), failing(), niceyaml.WithSelfValidation(false)),
				tc.want,
			)

			require.NoError(t, source.SelfValidate(t.Context(), &config{Servers: []minPort{{Port: 80}}}))
		})
	}

	t.Run("validates the layers over a file that may not exist", func(t *testing.T) {
		t.Parallel()

		layers := map[string]struct {
			source string
		}{
			"no file": {},
			"file":    {source: held},
		}

		for name, tc := range layers {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				source := niceyaml.NewSourceFromString(tc.source)

				// The decode of an empty Source leaves the defaults as
				// they were, and the file sets the same value.
				cfg := failing()
				require.NoError(t, source.DecodeInto(t.Context(), cfg, niceyaml.WithSelfValidation(false)))
				assert.Equal(t, failing(), cfg)
				require.Error(t, source.SelfValidate(t.Context(), cfg))

				// A later layer sets the port, and the value passes.
				cfg.Servers[1].Port = 8080
				require.NoError(t, source.SelfValidate(t.Context(), cfg))
			})
		}
	})

	t.Run("several documents return the error DecodeInto returns", func(t *testing.T) {
		t.Parallel()

		source := niceyaml.NewSourceFromString(stringtest.LinesLF(
			"servers: []",
			"---",
			"servers: []",
		), niceyaml.WithName("two.yaml"))

		err := source.SelfValidate(t.Context(), failing())
		require.ErrorIs(t, err, niceyaml.ErrMultipleDocuments)
		require.EqualError(t, err, "two.yaml:2:1: multiple documents in source: 2 documents")
		require.EqualError(t, source.DecodeInto(t.Context(), failing()), err.Error())

		// A value that passes meets the same error.
		require.ErrorIs(t, source.SelfValidate(t.Context(), &config{}), niceyaml.ErrMultipleDocuments)
	})

	t.Run("document that does not parse returns its syntax error", func(t *testing.T) {
		t.Parallel()

		source := niceyaml.NewSourceFromString("servers: [\n", niceyaml.WithName("bad.yaml"))

		_, fileErr := source.File()
		require.ErrorIs(t, fileErr, niceyaml.ErrSyntax)

		err := source.SelfValidate(t.Context(), failing())
		require.ErrorIs(t, err, niceyaml.ErrSyntax)
		require.EqualError(t, err, fileErr.Error())
	})

	t.Run("nil target", func(t *testing.T) {
		t.Parallel()

		err := niceyaml.NewSourceFromString("").SelfValidate(t.Context(), nil)
		require.ErrorIs(t, err, niceyaml.ErrSelfValidateTarget)
		assert.False(t, niceyaml.IsInvalid(err))
	})
}

func TestWithReferences(t *testing.T) {
	t.Parallel()

	type server struct {
		Port int `yaml:"port"`
	}

	type config struct {
		Name   string `yaml:"name"`
		Server server `yaml:"server"`
	}

	// The schema decodes the node it checks, so it reads an alias as the
	// decodes of the source read it.
	serverSchema := schema.MustCompile([]byte(`{
		"type": "object",
		"properties": {
			"name": {"type": "string"},
			"server": {
				"type": "object",
				"required": ["port"],
				"properties": {"port": {"type": "integer"}}
			}
		}
	}`))

	defaults := niceyaml.NewSourceFromString(stringtest.LinesLF(
		"base: &base",
		"  port: 8080",
	), niceyaml.WithName("defaults.yaml"))

	// The server of this reference merges its own base, so an alias to the
	// server reads port 443 whatever base the document defines.
	merged := niceyaml.NewSourceFromString(stringtest.LinesLF(
		"base: &base {port: 443}",
		"server: &server {<<: *base}",
	))

	t.Run("every decode and validation agrees", func(t *testing.T) {
		t.Parallel()

		// Each check runs v on the one document of src through one entry
		// point.
		checks := map[string]func(ctx context.Context, src *niceyaml.Source, doc *niceyaml.Node, v niceyaml.Validator) error{
			"Node.Decode": func(ctx context.Context, _ *niceyaml.Source, doc *niceyaml.Node, v niceyaml.Validator) error {
				_, err := doc.Decode[config](ctx, niceyaml.WithValidator(v))

				return err
			},
			"Source.Decode": func(ctx context.Context, src *niceyaml.Source, _ *niceyaml.Node, v niceyaml.Validator) error {
				_, err := src.Decode[config](ctx, niceyaml.WithValidator(v))

				return err
			},
			"Node.Validate": func(ctx context.Context, _ *niceyaml.Source, doc *niceyaml.Node, v niceyaml.Validator) error {
				return doc.Validate(ctx, v)
			},
			"Source.ValidateDocuments": func(ctx context.Context, src *niceyaml.Source, _ *niceyaml.Node, v niceyaml.Validator) error {
				return src.ValidateDocuments(ctx, v)
			},
		}

		tcs := map[string]struct {
			input string
			refs  []*niceyaml.Source
			// The message of each binding the result holds.
			want []string
		}{
			"alias to a mapping of the reference": {
				input: "server: *base\n",
				refs:  []*niceyaml.Source{defaults},
			},
			"merge of a mapping of the reference": {
				input: stringtest.LinesLF(
					"server:",
					"  <<: *base",
				),
				refs: []*niceyaml.Source{defaults},
			},
			"violation beside an alias to the reference": {
				input: stringtest.LinesLF("name: 1", "server: *base"),
				refs:  []*niceyaml.Source{defaults},
				want:  []string{`app.yaml:1:7: $.name: expected "string", got "integer"`},
			},
			"violation beside a merge of the reference": {
				input: stringtest.LinesLF(
					"server:",
					"  <<: *base",
					"  port: x",
				),
				refs: []*niceyaml.Source{defaults},
				want: []string{`app.yaml:3:9: $.server.port: expected "integer", got "string"`},
			},
			"alias without the reference": {
				input: "server: *base\n",
				want:  []string{`app.yaml:1:9: $.server: could not find alias "base"`},
			},
		}

		for name, tc := range tcs {
			for checkName, check := range checks {
				t.Run(name+"/"+checkName, func(t *testing.T) {
					t.Parallel()

					src := niceyaml.NewSourceFromString(tc.input,
						niceyaml.WithName("app.yaml"),
						niceyaml.WithReferences(tc.refs...),
					)

					doc := yamltest.Document(t, src)

					// The validator records the Node each run gets.
					var seen []*niceyaml.Node

					v := niceyaml.ValidatorFunc(func(ctx context.Context, n *niceyaml.Node) error {
						seen = append(seen, n)

						return n.Validate(ctx, serverSchema)
					})

					err := check(t.Context(), src, doc, v)
					assert.Equal(t, tc.want, bindingMessages(err))

					require.Len(t, seen, 1)
					assert.Same(t, doc, seen[0], "the validator got a Node other than the caller's")
					assert.Same(t, doc, seen[0].Document())
				})
			}
		}
	})

	t.Run("a file of several documents reports the real violation alone", func(t *testing.T) {
		t.Parallel()

		src := niceyaml.NewSourceFromString(
			stringtest.LinesLF("server: *base", "---", "server: {port: x}"),
			niceyaml.WithName("app.yaml"),
			niceyaml.WithReferences(defaults),
		)

		want := []string{`app.yaml:3:16: $.server.port: expected "integer", got "string"`}

		err := src.ValidateDocuments(t.Context(), serverSchema)
		assert.Equal(t, want, bindingMessages(err))

		docs := yamltest.Documents(t, src, 2)

		_, err = docs[0].Decode[config](t.Context(), niceyaml.WithValidator(serverSchema))
		require.NoError(t, err)

		_, err = docs[1].Decode[config](t.Context(), niceyaml.WithValidator(serverSchema))
		assert.Equal(t, want, bindingMessages(err))
	})

	t.Run("anchors of the references", func(t *testing.T) {
		t.Parallel()

		first := niceyaml.NewSourceFromString(stringtest.LinesLF("old: &old 1", "x: &x 1"))
		second := niceyaml.NewSourceFromString("x: &x 2\n")
		nested := niceyaml.NewSourceFromString("list: &list [*x, 3]\n", niceyaml.WithReferences(second))

		tcs := map[string]struct {
			input string
			refs  []*niceyaml.Source
			want  map[string]any
		}{
			"later reference overrides an earlier one": {
				input: stringtest.LinesLF("a: *old", "b: *x"),
				refs:  []*niceyaml.Source{first, second},
				want:  map[string]any{"a": uint64(1), "b": uint64(2)},
			},
			"reference brings its own references": {
				input: stringtest.LinesLF("a: *list", "b: *x"),
				refs:  []*niceyaml.Source{nested},
				want:  map[string]any{"a": []any{uint64(2), uint64(3)}, "b": uint64(2)},
			},
			"nil reference is skipped": {
				input: "a: *x\n",
				refs:  []*niceyaml.Source{nil, second, nil},
				want:  map[string]any{"a": uint64(2)},
			},
			"anchor of the document before the alias wins": {
				input: stringtest.LinesLF("x: &x 5", "a: *x"),
				refs:  []*niceyaml.Source{second},
				want:  map[string]any{"x": uint64(5), "a": uint64(5)},
			},
			"reference with CRLF line endings": {
				input: "a: *y\n",
				refs: []*niceyaml.Source{
					niceyaml.NewSourceFromString(stringtest.LinesCRLF(
						"y: &y",
						"  k: v",
					)),
				},
				want: map[string]any{"a": map[string]any{"k": "v"}},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocument(t, tc.input, niceyaml.WithReferences(tc.refs...))

				got, err := doc.Decode[map[string]any](t.Context())
				require.NoError(t, err)
				assert.Equal(t, tc.want, got)
			})
		}
	})

	t.Run("alias inside a reference reads the anchors of the references", func(t *testing.T) {
		t.Parallel()

		type target struct {
			Base   server `yaml:"base"`
			Server server `yaml:"server"`
			V      []int  `yaml:"v"`
			W      []int  `yaml:"w"`
			X      int    `yaml:"x"`
		}

		list := niceyaml.NewSourceFromString(stringtest.LinesLF("x: &x 1", "list: &list [*x]"))

		tcs := map[string]struct {
			ref   *niceyaml.Source
			input string
			want  target
		}{
			"anchor of the document before the alias": {
				ref:   list,
				input: stringtest.LinesLF("x: &x 9", "v: *list"),
				want:  target{X: 9, V: []int{1}},
			},
			"anchor of the document after the alias": {
				ref:   list,
				input: stringtest.LinesLF("v: *list", "x: &x 9"),
				want:  target{X: 9, V: []int{1}},
			},
			"alias of the document to its own anchor": {
				ref:   list,
				input: stringtest.LinesLF("x: &x 9", "v: *list", "w: [*x]"),
				want:  target{X: 9, V: []int{1}, W: []int{9}},
			},
			"two anchors of the document": {
				ref:   list,
				input: stringtest.LinesLF("w: [&x 8, *x, &x 9, *x]", "v: *list"),
				want:  target{V: []int{1}, W: []int{8, 8, 9, 9}},
			},
			"merge inside the reference": {
				ref:   merged,
				input: stringtest.LinesLF("base: &base {port: 80}", "server: *server"),
				want:  target{Base: server{Port: 80}, Server: server{Port: 443}},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocument(t, tc.input, niceyaml.WithReferences(tc.ref))

				got, err := doc.Decode[target](t.Context())
				require.NoError(t, err)
				assert.Equal(t, tc.want, got)

				// A decode into any reads each alias as the typed decode
				// does. The text it encodes to does not hold an alias, so
				// go-yaml reads that text into the target on its own.
				untyped, err := doc.Decode[any](t.Context())
				require.NoError(t, err)

				text, err := yaml.Marshal(untyped)
				require.NoError(t, err)

				var again target

				require.NoError(t, yaml.Unmarshal(text, &again))
				assert.Equal(t, tc.want, again)
			})
		}
	})

	t.Run("schema checks the value the decode returns", func(t *testing.T) {
		t.Parallel()

		type target struct {
			Server server `yaml:"server"`
		}

		secure := schema.MustCompile([]byte(`{
			"type": "object",
			"required": ["server"],
			"properties": {
				"server": {
					"type": "object",
					"required": ["port"],
					"properties": {"port": {"const": 443}}
				}
			}
		}`))

		tcs := map[string]struct {
			input string
			want  int
			err   []string
		}{
			"alias inside the reference reads the reference": {
				input: stringtest.LinesLF("base: &base {port: 80}", "server: *server"),
				want:  443,
			},
			"alias of the document reads the document": {
				input: stringtest.LinesLF("base: &base {port: 80}", "server: *base"),
				err:   []string{`app.yaml:1:20: $.server.port: value does not match const`},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocument(t, tc.input,
					niceyaml.WithName("app.yaml"),
					niceyaml.WithReferences(merged),
				)

				got, err := doc.Decode[target](t.Context(), niceyaml.WithValidator(secure))
				assert.Equal(t, tc.err, bindingMessages(err))
				assert.Equal(t, tc.want, got.Server.Port)
			})
		}
	})

	t.Run("merge of a reference does not set a key the document sets before it", func(t *testing.T) {
		t.Parallel()

		// A key of the mapping wins over a key that a `<<` merge key
		// brings in, as YAML's merge spec reads it.
		doc := yamltest.FirstDocument(t, stringtest.LinesLF("kind: Deployment", "<<: *base"),
			yamltest.References("base: &base {kind: Bogus, replicas: 1}\n"))

		got, err := doc.Decode[map[string]any](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"kind": "Deployment", "replicas": uint64(1)}, got)
	})

	t.Run("last anchor of a name in the references wins", func(t *testing.T) {
		t.Parallel()

		// The References section of the package documentation states the
		// rule. An alias inside a reference reads the last anchor of its
		// name, in a decode into any as in a typed decode.
		tcs := map[string]struct {
			refs []*niceyaml.Source
		}{
			"in one reference": {
				refs: []*niceyaml.Source{
					niceyaml.NewSourceFromString(stringtest.LinesLF(
						"x: &x 1",
						"list: &list [*x]",
						"y: &x 2",
					)),
				},
			},
			"in two references": {
				refs: []*niceyaml.Source{
					niceyaml.NewSourceFromString(stringtest.LinesLF("x: &x 1", "list: &list [*x]")),
					niceyaml.NewSourceFromString("x: &x 2\n"),
				},
			},
			"anchor after the alias in its reference": {
				refs: []*niceyaml.Source{
					niceyaml.NewSourceFromString(stringtest.LinesLF("list: &list [*x]", "x: &x 2")),
				},
			},
			"in a reference of the reference": {
				refs: []*niceyaml.Source{
					niceyaml.NewSourceFromString("list: &list [*x]\n",
						yamltest.References(stringtest.LinesLF("x: &x 1", "y: &x 2"))),
				},
			},
			"anchor inside an anchor of its name": {
				refs: []*niceyaml.Source{
					niceyaml.NewSourceFromString(stringtest.LinesLF("outer: &x [&x 2]", "list: &list [*x]")),
				},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocument(t, "v: *list\n", niceyaml.WithReferences(tc.refs...))

				untyped, err := doc.Decode[map[string]any](t.Context())
				require.NoError(t, err)
				assert.Equal(t, map[string]any{"v": []any{uint64(2)}}, untyped)

				typed, err := doc.Decode[map[string][]int](t.Context())
				require.NoError(t, err)
				assert.Equal(t, map[string][]int{"v": {2}}, typed)
			})
		}
	})

	t.Run("last anchor of a name wins at every read", func(t *testing.T) {
		t.Parallel()

		// A decode that reads an anchor of the reference documents reads
		// each alias after it by the rule as well. It does so even where
		// the anchor holds an anchor of the name of the alias. A typed
		// decode, a decode into an any value, and a merge of layers read
		// alike.
		tcs := map[string]struct {
			ref     string
			input   string
			untyped map[string]any
			typed   map[string][]int
		}{
			"alias read after the outer anchor": {
				ref:     stringtest.LinesLF("base: &base [&x 1, *x]", "z: &x 9"),
				input:   stringtest.LinesLF("a: *base", "b: [*x]"),
				untyped: map[string]any{"a": []any{uint64(1), uint64(9)}, "b": []any{uint64(9)}},
				typed:   map[string][]int{"a": {1, 9}, "b": {9}},
			},
			"typed decode of an anchor read before the outer anchor": {
				ref:     stringtest.LinesLF("outer: &outer [&x 1]", "y: &x 2", "list: &list [*x]"),
				input:   stringtest.LinesLF("l: *list", "o: *outer"),
				untyped: map[string]any{"l": []any{uint64(2)}, "o": []any{uint64(1)}},
				typed:   map[string][]int{"l": {2}, "o": {1}},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				src := niceyaml.NewSourceFromString(tc.input, yamltest.References(tc.ref))
				doc := yamltest.Document(t, src)

				untyped, err := doc.Decode[map[string]any](t.Context())
				require.NoError(t, err)
				assert.Equal(t, tc.untyped, untyped)

				typed, err := doc.Decode[map[string][]int](t.Context())
				require.NoError(t, err)
				assert.Equal(t, tc.typed, typed)

				merged, err := niceyaml.NewSourceFromLayers(t.Context(), []*niceyaml.Source{src})
				require.NoError(t, err)

				layered, err := yamltest.Document(t, merged).Decode[map[string]any](t.Context())
				require.NoError(t, err)
				assert.Equal(t, tc.untyped, layered)
			})
		}
	})

	t.Run("scoped node reads the anchors of the references first", func(t *testing.T) {
		t.Parallel()

		// The anchor of the document outside the scoped node reads an
		// anchor of the reference, so the decode reads that one first.
		doc := yamltest.FirstDocument(t, stringtest.LinesLF("d: &d {p: *base}", "svc: {x: *d}"),
			yamltest.References("base: &base {port: 80}\n"))

		got, err := yamltest.AtOrSelf(t, doc, paths.Doc().Child("svc")).Decode[map[string]any](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"x": map[string]any{"p": map[string]any{"port": uint64(80)}}}, got)
	})

	t.Run("references serve every decode from any goroutine", func(t *testing.T) {
		t.Parallel()

		// Two sources share the parse of one reference.
		ref := niceyaml.NewSourceFromString("base: &x 1\n")

		docs := slices.Concat(
			yamltest.Documents(t, niceyaml.NewSourceFromString(
				stringtest.LinesLF("b: *x", "---", "c: *x"),
				niceyaml.WithReferences(ref),
			), 2),
			yamltest.Documents(t, niceyaml.NewSourceFromString("d: *x\n", niceyaml.WithReferences(ref)), 1),
		)

		var wg sync.WaitGroup

		for range 4 {
			for i, doc := range docs {
				key := []string{"b", "c", "d"}[i]

				wg.Go(func() {
					got, err := doc.Decode[map[string]int](t.Context())
					if assert.NoError(t, err) {
						assert.Equal(t, map[string]int{key: 1}, got)
					}
				})

				wg.Go(func() {
					untyped, err := doc.Decode[any](t.Context())
					if assert.NoError(t, err) {
						assert.Equal(t, map[string]any{key: uint64(1)}, untyped)
					}
				})
			}
		}

		wg.Wait()
	})

	t.Run("a path through a key beside a merge of a reference", func(t *testing.T) {
		t.Parallel()

		// The mapping of base holds host and port. A key that it does not
		// hold resolves as it does in a mapping without the merge key. The
		// value of a key that it holds lies in defaults.yaml.
		defs := niceyaml.NewSourceFromString(stringtest.LinesLF("base: &base", "  host: localhost", "  port: 80"),
			niceyaml.WithName("defaults.yaml"))

		doc := yamltest.FirstDocument(t,
			stringtest.LinesLF("version: v1", "<<: *base", "other:", "  name: web", "  <<: *base"),
			niceyaml.WithName("app.yaml"),
			niceyaml.WithReferences(defs),
		)

		var version string

		ok, err := doc.DecodeIfPresent(t.Context(), paths.Doc().Child("version"), &version)
		require.NoError(t, err)
		assert.True(t, ok)
		assert.Equal(t, "v1", version)

		var tls string

		ok, err = doc.DecodeIfPresent(t.Context(), paths.Doc().Child("other", "tls"), &tls)
		require.NoError(t, err)
		assert.False(t, ok)

		name := paths.Doc().Child("other", "name")

		ranges, err := doc.Ranges(name)
		require.NoError(t, err)
		assert.Equal(t, "3:8-3:11", ranges.String())
		require.EqualError(
			t,
			doc.Bind(niceyaml.NewError("bad", niceyaml.AtPath(name))),
			"app.yaml:4:9: $.other.name: bad",
		)

		names, err := doc.Nodes(paths.Doc().Child("other").Recursive("name"))
		require.NoError(t, err)
		require.Len(t, names, 1)
		assert.Equal(t, "$.other.name", names[0].Path().String())

		// The merge key brings in host from defaults.yaml.
		host := paths.Doc().Child("other", "host")

		_, err = doc.DecodeAt[string](t.Context(), host)
		require.ErrorIs(t, err, paths.ErrReferenceAlias)
		require.EqualError(t, err,
			"app.yaml:5:7: $.other: resolve $.other.host: alias reads a reference document: *base")
		assert.False(t, niceyaml.IsInvalid(err))

		err = doc.Bind(niceyaml.NewError("bad", niceyaml.AtPath(host)))
		require.EqualError(t, err, "app.yaml:5:7: $.other.host: bad")

		bound := yamltest.RequireSourceError(t, err)
		require.ErrorIs(t, bound.Unresolved(), paths.ErrReferenceAlias)

		// A decode of the mapping reads the entries of defaults.yaml.
		other, err := doc.At(paths.Doc().Child("other"))
		require.NoError(t, err)

		got, err := other.Decode[map[string]any](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"name": "web", "host": "localhost", "port": uint64(80)}, got)
	})

	t.Run("a path resolves in the document alone", func(t *testing.T) {
		t.Parallel()

		src := niceyaml.NewSourceFromString(stringtest.LinesLF("name: app", "server: *base"),
			niceyaml.WithName("app.yaml"),
			niceyaml.WithReferences(defaults),
		)

		doc := yamltest.Document(t, src)

		merged := yamltest.Document(t, niceyaml.NewSourceFromString(
			stringtest.LinesLF("name: app", "server: {<<: *base}"),
			niceyaml.WithName("app.yaml"),
			niceyaml.WithReferences(defaults),
		))

		alias := paths.Current().Child("server")
		port := alias.Child("port")

		// The error of each read that enters the alias, the position of
		// the alias, and the path that the error binds under. Each error
		// binds at the alias, under the path of the value that reads it. A
		// merge key is that value for a `.*` that lists the keys that it
		// brings in.
		type read struct {
			err  error
			at   position.Position
			path string
		}

		ifPresent := func(doc *niceyaml.Node) error {
			var v int

			_, err := doc.DecodeIfPresent(t.Context(), port, &v)

			return err //nolint:wrapcheck // The test reads the error of the decode.
		}

		_, atBelow := doc.At(port)
		_, decodeBelow := doc.DecodeAt[int](t.Context(), port)
		_, nodesBelow := doc.Nodes(alias.ChildAll())
		_, rangesBelow := doc.Ranges(port)
		_, matchBelow := matcher.Content(port, 8080).Match(t.Context(), doc)
		_, atMerge := merged.At(port)
		_, decodeMerge := merged.DecodeAt[int](t.Context(), port)
		_, nodesMerge := merged.Nodes(alias.ChildAll())

		at, mergeAt := position.New(1, 8), position.New(1, 13)

		tcs := map[string]read{
			"At below the alias":                         {err: atBelow, at: at},
			"DecodeAt below the alias":                   {err: decodeBelow, at: at},
			"DecodeIfPresent below the alias":            {err: ifPresent(doc), at: at},
			"Nodes below the alias":                      {err: nodesBelow, at: at},
			"Ranges below the alias":                     {err: rangesBelow, at: at},
			"Content matcher below the alias":            {err: matchBelow, at: at},
			"At below a merge of the alias":              {err: atMerge, at: mergeAt},
			"DecodeAt below a merge of the alias":        {err: decodeMerge, at: mergeAt},
			"DecodeIfPresent below a merge of the alias": {err: ifPresent(merged), at: mergeAt},
			"Nodes below a merge of the alias":           {err: nodesMerge, at: mergeAt, path: "$.server.<<"},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				require.ErrorIs(t, tc.err, paths.ErrAlias)
				require.ErrorIs(t, tc.err, paths.ErrReferenceAlias)
				require.ErrorContains(t, tc.err, "alias reads a reference document: *base")
				assert.False(t, niceyaml.IsInvalid(tc.err))
				assert.Len(t, slices.Collect(niceyaml.Problems(tc.err)), 1)

				want := tc.path
				if want == "" {
					want = "$.server"
				}

				bound := yamltest.RequireSourceError(t, tc.err)
				assert.Equal(t, tc.at, yamltest.PositionOf(t, bound))
				assert.Equal(t, want, yamltest.PathOf(t, bound).String())
			})
		}

		t.Run("At below a merge of an anchor that merges an undefined one", func(t *testing.T) {
			t.Parallel()

			doc := yamltest.FirstDocument(t, "server: {<<: *base}\n", yamltest.References(
				stringtest.LinesLF("base: &base", "  <<: *nope", "  host: localhost"),
			))

			_, err := doc.At(alias.Child("missing"))
			require.ErrorIs(t, err, paths.ErrReferenceAlias)
			assert.False(t, niceyaml.IsInvalid(err))
		})

		t.Run("Ranges at the alias", func(t *testing.T) {
			t.Parallel()

			got, err := doc.Ranges(alias)
			require.NoError(t, err)
			assert.Equal(t, position.Ranges{
				yamltest.LineRange(1, 8, 9),
			}, got)
		})

		t.Run("At and Nodes at the alias", func(t *testing.T) {
			t.Parallel()

			// The path selects the alias, and a decode of its Node reads
			// the anchor of the reference.
			at := yamltest.At(t, doc, alias)

			nodes, err := doc.Nodes(alias)
			require.NoError(t, err)
			require.Len(t, nodes, 1)

			for _, n := range []*niceyaml.Node{at, nodes[0]} {
				assert.Equal(t, paths.Doc().Child("server"), n.Path())
				assert.Equal(t, "*base", n.AST().String())
				assert.Equal(t, position.NewSpan(1, 2), n.Span())

				got, err := n.Decode[server](t.Context())
				require.NoError(t, err)
				assert.Equal(t, server{Port: 8080}, got)
			}
		})
	})

	t.Run("a path names an alias key of a reference anchor", func(t *testing.T) {
		t.Parallel()

		// The decode reads the key of the anchor k at the alias key, and
		// so does a path.
		keys := niceyaml.NewSourceFromString("&k name: 1\n")

		tcs := map[string]struct {
			input string
		}{
			"block mapping": {input: "m:\n  x: 1\n  *k : 2\n"},
			"flow mapping":  {input: "m: {x: 1, *k : 2}\n"},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocument(t, tc.input, niceyaml.WithName("app.yaml"), niceyaml.WithReferences(keys))

				got, err := doc.Decode[map[string]map[string]int](t.Context())
				require.NoError(t, err)
				assert.Equal(t, map[string]map[string]int{"m": {"x": 1, "name": 2}}, got)

				value, err := doc.DecodeAt[int](t.Context(), paths.Current().Child("m", "name"))
				require.NoError(t, err)
				assert.Equal(t, 2, value)
			})
		}
	})

	t.Run("error under an alias to a reference binds at the alias", func(t *testing.T) {
		t.Parallel()

		type target struct {
			Server minPort `yaml:"server"`
		}

		tcs := map[string]struct {
			reference string
			validator niceyaml.Validator
			want      string
		}{
			"error of a SelfValidator": {
				reference: stringtest.LinesLF(
					"base: &base",
					"  port: 0",
				),
				validator: niceyaml.NoValidator(),
				want:      "app.yaml:2:9: $.server.port: port must be at least 1",
			},
			"key the reference leaves out": {
				reference: stringtest.LinesLF(
					"base: &base",
					"  host: localhost",
				),
				validator: niceyaml.NoValidator(),
				want:      "app.yaml:2:9: $.server.port: port must be at least 1",
			},
			"violation of a schema": {
				reference: stringtest.LinesLF(
					"base: &base",
					"  port: oops",
				),
				validator: serverSchema,
				want:      `app.yaml:2:9: $.server.port: expected "integer", got "string"`,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocument(t, stringtest.LinesLF("name: app", "server: *base"),
					niceyaml.WithName("app.yaml"),
					yamltest.References(tc.reference),
				)

				_, err := doc.Decode[target](t.Context(), niceyaml.WithValidator(tc.validator))
				require.EqualError(t, err, tc.want)
				assert.True(t, niceyaml.IsInvalid(err))

				// The excerpt marks the alias under every message.
				assert.Equal(t, stringtest.JoinLF(
					tc.want,
					"",
					"   2 | server: *base",
					"     |         ^",
				), niceyaml.FormatError(err, niceyaml.WithContextLines(0)))

				bound := yamltest.RequireSourceError(t, err)

				near, ok := bound.Nearest()
				require.True(t, ok)
				assert.Equal(t, paths.Doc().Child("server"), near)
				require.ErrorIs(t, bound.Unresolved(), paths.ErrAlias)
				assert.Equal(t, paths.Doc().Child("server", "port"), yamltest.PathOf(t, bound))
			})
		}
	})

	t.Run("value that decodes itself at a root alias binds at the alias", func(t *testing.T) {
		t.Parallel()

		// A time.Duration reports its own error, which does not carry a
		// token. The decode places it at the alias, as it places the error
		// of a scalar that the document writes.
		doc := yamltest.FirstDocument(t, "*wait\n",
			niceyaml.WithName("app.yaml"),
			yamltest.References("wait: &wait soon\n"),
		)

		_, err := doc.Decode[time.Duration](t.Context())
		require.EqualError(t, err, `app.yaml:1:1: $: time: invalid duration "soon"`)
		require.ErrorIs(t, err, niceyaml.ErrDecode)
		assert.True(t, niceyaml.IsInvalid(err))
	})

	t.Run("error at a key before a merge of a reference binds at the key", func(t *testing.T) {
		t.Parallel()

		// The merge does not set a kind, so the decode keeps the
		// misspelled one, and the caret points at the typo.
		doc := yamltest.FirstDocument(t, stringtest.LinesLF("kind: Deploymnet", "<<: *base"),
			niceyaml.WithName("app.yaml"),
			yamltest.References(stringtest.LinesLF(
				"base: &base",
				"  replicas: 1",
			)),
		)

		kinds := schema.MustCompile([]byte(`{"properties": {"kind": {"enum": ["Deployment", "Service"]}}}`))

		err := doc.Validate(t.Context(), kinds)
		require.EqualError(t, err, "app.yaml:1:7: $.kind: value does not match any enum member")
		assert.Equal(t, stringtest.JoinLF(
			"app.yaml:1:7: $.kind: value does not match any enum member",
			"",
			"   1 | kind: Deploymnet",
			"     |       ^^^^^^^^^^",
		), niceyaml.FormatError(err, niceyaml.WithContextLines(0)))

		bound := yamltest.RequireSourceError(t, err)

		_, ok := bound.Nearest()
		assert.False(t, ok)
		require.NoError(t, bound.Unresolved())
	})

	t.Run("error beside a merge of a reference binds by the keys of the reference", func(t *testing.T) {
		t.Parallel()

		// The anchor base sets the replicas and leaves out the name. The
		// fallback is an alias to a reference document itself.
		doc := yamltest.FirstDocument(t,
			stringtest.LinesLF("kind: a", "list: [1]", "spec: {q: 1}", "fallback: *base", "<<: *base"),
			niceyaml.WithName("app.yaml"),
			yamltest.References(stringtest.LinesLF(
				"base: &base",
				"  replicas: 1",
			)),
		)

		tcs := map[string]struct {
			path paths.Path
			want string
			// The path that Nearest reports, or empty for none.
			near string
			// The text of the error that Unresolved returns, or empty for
			// none.
			unresolved string
			// Whether that error wraps paths.ErrReferenceAlias.
			reference bool
		}{
			"key the mapping writes": {
				path: paths.Doc().Child("kind"),
				want: "app.yaml:1:7: $.kind: bad",
			},
			"key the merge brings in": {
				path:       paths.Doc().Child("replicas"),
				want:       "app.yaml:5:5: $.replicas: bad",
				near:       "$",
				unresolved: "resolve $.replicas: alias reads a reference document: *base",
				reference:  true,
			},
			"key that neither writes": {
				path: paths.Doc().Child("name"),
				want: "app.yaml:1:1: $.name: bad",
				near: "$",
			},
			"key below an alias that the mapping writes": {
				path:       paths.Doc().Child("fallback", "replicas"),
				want:       "app.yaml:4:11: $.fallback.replicas: bad",
				near:       "$.fallback",
				unresolved: "resolve $.fallback.replicas: alias reads a reference document: *base",
				reference:  true,
			},
			// No entry has a real key "<<", so the name selects the merge
			// key.
			"merge key": {
				path: paths.Doc().Child("<<"),
				want: "app.yaml:5:5: $.<<: bad",
			},
			"key below the merge key": {
				path:       paths.Doc().Child("<<", "replicas"),
				want:       "app.yaml:5:5: $.<<.replicas: bad",
				near:       "$.<<",
				unresolved: "resolve $.<<.replicas: alias reads a reference document: *base",
				reference:  true,
			},
			// A path that selects nothing below a key that the merge does
			// not bring in reads as it reads in a mapping without the
			// merge key. So it binds at the nearest node the document
			// holds.
			"index past the end of a sequence that the mapping writes": {
				path: paths.Doc().Child("list").Index(5),
				want: "app.yaml:2:1: $.list[5]: bad",
				near: "$.list",
			},
			"index into a scalar that the mapping writes": {
				path: paths.Doc().Child("kind").Index(0),
				want: "app.yaml:1:7: $.kind[0]: bad",
				near: "$.kind",
			},
			"key below a scalar that the mapping writes": {
				path: paths.Doc().Child("spec", "q", "r"),
				want: "app.yaml:3:11: $.spec.q.r: bad",
				near: "$.spec.q",
			},
			"entry of a key that neither writes": {
				path: paths.Doc().Child("missing").Key(),
				want: "app.yaml:1:1: $.missing~: bad",
				near: "$",
			},
			"key of an entry that the mapping writes": {
				path: paths.Doc().Child("list").Key().Key(),
				want: "app.yaml:2:1: $.list~: bad",
			},
			// A key is a scalar, so a selector after its `~` binds at the
			// key.
			"index into a key that the mapping writes": {
				path: paths.Doc().Child("list").Key().Index(0),
				want: "app.yaml:2:1: $.list~[0]: bad",
				near: "$.list~",
			},
			"name below a key that the mapping writes": {
				path: paths.Doc().Child("kind").Key().Child("x"),
				want: "app.yaml:1:1: $.kind~.x: bad",
				near: "$.kind~",
			},
			// An element does not have a key, so a selector after its `~`
			// binds at the element.
			"name below the key of an element": {
				path: paths.Doc().Child("list").Index(0).Key().Child("x"),
				want: "app.yaml:2:8: $.list[0]~.x: bad",
				near: "$.list[0]",
			},
			"key of an element": {
				path: paths.Doc().Child("list").Index(0).Key(),
				want: "app.yaml:2:8: $.list[0]~: bad",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				err := doc.Bind(niceyaml.NewError("bad", niceyaml.AtPath(tc.path)))
				require.EqualError(t, err, tc.want)

				bound := yamltest.RequireSourceError(t, err)

				near, ok := bound.Nearest()
				if tc.near == "" {
					assert.False(t, ok)
				} else {
					require.True(t, ok)
					assert.Equal(t, tc.near, near.String())
				}

				if tc.unresolved == "" {
					require.NoError(t, bound.Unresolved())

					return
				}

				require.EqualError(t, bound.Unresolved(), tc.unresolved)
				assert.Equal(t, tc.reference, errors.Is(bound.Unresolved(), paths.ErrReferenceAlias))
			})
		}
	})

	t.Run("selector after the key of an element alias binds at the alias with or without a merge", func(t *testing.T) {
		t.Parallel()

		// The `~` of an element selects nothing whatever the element
		// holds, so a path through it does not read the alias of the
		// element.
		docs := map[string]*niceyaml.Node{}
		for name, merge := range map[string]string{"merge": "<<: *base", "plain": "spec: b"} {
			docs[name] = yamltest.FirstDocument(t,
				stringtest.LinesLF("kind: a", "list: [*base, *nope]", merge),
				niceyaml.WithName("app.yaml"),
				yamltest.References(stringtest.LinesLF(
					"base: &base",
					"  replicas: 1",
				)),
			)
		}

		tcs := map[string]struct {
			path paths.Path
			want string
			// The path that Nearest reports, or empty for none.
			near string
		}{
			"name below the key of an alias to a reference document": {
				path: paths.Doc().Child("list").Index(0).Key().Child("x"),
				want: "app.yaml:2:8: $.list[0]~.x: bad",
				near: "$.list[0]",
			},
			"name below the key of an alias without an anchor": {
				path: paths.Doc().Child("list").Index(1).Key().Child("x"),
				want: "app.yaml:2:15: $.list[1]~.x: bad",
				near: "$.list[1]",
			},
			"key of an alias to a reference document": {
				path: paths.Doc().Child("list").Index(0).Key(),
				want: "app.yaml:2:8: $.list[0]~: bad",
			},
		}

		for name, tc := range tcs {
			for docName, doc := range docs {
				t.Run(name+"/"+docName, func(t *testing.T) {
					t.Parallel()

					err := doc.Bind(niceyaml.NewError("bad", niceyaml.AtPath(tc.path)))
					require.EqualError(t, err, tc.want)

					bound := yamltest.RequireSourceError(t, err)
					require.NoError(t, bound.Unresolved())

					near, ok := bound.Nearest()
					if tc.near == "" {
						assert.False(t, ok)

						return
					}

					require.True(t, ok)
					assert.Equal(t, tc.near, near.String())
				})
			}
		}
	})

	t.Run("error beside a merge of a reference in a document past the alias limit", func(t *testing.T) {
		t.Parallel()

		// The path reads the mapping of the merge key as a path reads a
		// merge of the document, which the alias limit does not stop. The
		// error thus binds as it does with the limit off.
		const merge = "x:\n  kind: a\n  <<: *base\n"

		tcs := map[string]struct {
			input string
			refs  string
			want  string
		}{
			"aliases to anchors of the document": {
				input: yamltest.AliasLevels(5) + merge,
				refs:  "base: &base {replicas: 1}\n",
				want:  "app.yaml:9:9: $.x.kind: bad",
			},
			"aliases to an anchor of a reference document": {
				input: "v: " + yamltest.FlowSequence("*d", 500) + "\n" + merge,
				refs:  "base: &base {replicas: 1}\nd: &d " + yamltest.FlowSequence("x", 1000) + "\n",
				want:  "app.yaml:3:9: $.x.kind: bad",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				refs := yamltest.References(tc.refs)
				path := paths.Doc().Child("x", "kind")

				doc := yamltest.FirstDocument(t, tc.input, niceyaml.WithName("app.yaml"), refs)

				_, err := doc.Decode[any](t.Context())
				require.ErrorIs(t, err, niceyaml.ErrExcessiveAliasing)

				err = doc.Bind(niceyaml.NewError("bad", niceyaml.AtPath(path)))
				require.EqualError(t, err, tc.want)

				// A validator binds its error before any decode counts the
				// aliases, and it binds the same way.
				fresh := yamltest.FirstDocument(t, tc.input, niceyaml.WithName("app.yaml"), refs)

				err = fresh.Validate(t.Context(), niceyaml.ValidatorFunc(func(context.Context, *niceyaml.Node) error {
					return niceyaml.NewError("bad", niceyaml.AtPath(path))
				}))
				require.EqualError(t, err, tc.want)

				trusted := yamltest.FirstDocument(t, tc.input,
					niceyaml.WithName("app.yaml"), refs, niceyaml.WithAliasLimit(false))

				err = trusted.Bind(niceyaml.NewError("bad", niceyaml.AtPath(path)))
				require.EqualError(t, err, tc.want)
			})
		}
	})

	t.Run("goroutines bind beside a merge of a reference at once", func(t *testing.T) {
		t.Parallel()

		// The reference keeps the keys that the merge key brings in, so
		// bindings on many goroutines read and keep them at once.
		doc := yamltest.FirstDocument(t,
			stringtest.LinesLF("kind: a", "<<: *base"),
			niceyaml.WithName("app.yaml"),
			yamltest.References("base: &base {replicas: 1}\n"),
		)

		bad := errors.Join(
			yamltest.ErrorAt("bad", "kind"),
			yamltest.ErrorAt("bad", "replicas"),
			yamltest.ErrorAt("bad", "name"),
		)

		var wg sync.WaitGroup

		for range 8 {
			wg.Go(func() {
				assert.EqualError(t, doc.Bind(bad), stringtest.JoinLF(
					"app.yaml:1:1: $.name: bad",
					"app.yaml:1:7: $.kind: bad",
					"app.yaml:2:5: $.replicas: bad",
				))
			})
		}

		wg.Wait()
	})

	t.Run("documents bind beside merges of one reference anchor at once", func(t *testing.T) {
		t.Parallel()

		// The documents of a Source share the keys of a reference anchor
		// that their merge keys read. So the bindings of many documents,
		// each on a goroutine of its own, read and keep those keys at
		// once.
		source := niceyaml.NewSourceFromString(
			strings.Repeat("---\nx: {kind: a, <<: *base}\n", 8),
			niceyaml.WithName("app.yaml"),
			yamltest.References("base: &base {replicas: 1}\n"),
		)

		bad := errors.Join(
			yamltest.ErrorAt("bad", "x", "kind"),
			yamltest.ErrorAt("bad", "x", "replicas"),
		)

		var wg sync.WaitGroup

		for i, doc := range yamltest.Documents(t, source, 8) {
			wg.Go(func() {
				row := 2*i + 2
				assert.EqualError(t, doc.Bind(bad), stringtest.JoinLF(
					fmt.Sprintf("app.yaml:%d:11: $.x.kind: bad", row),
					fmt.Sprintf("app.yaml:%d:18: $.x.replicas: bad", row),
				))
			})
		}

		wg.Wait()
	})

	t.Run("sources that share a reference read its alias keys apart", func(t *testing.T) {
		t.Parallel()

		// An alias key of a reference anchor reads the anchor that the
		// references of each Source pick. Two Sources that read one
		// reference can thus find different keys in one anchor. Each binds
		// the key that its own decode reads at the alias.
		shared := niceyaml.NewSourceFromString(stringtest.LinesLF("k: &k a", "u: &u {*k : 1}"))
		later := niceyaml.NewSourceFromString("k: &k b\n")

		tcs := map[string]struct {
			refs       []*niceyaml.Source
			key, other string
		}{
			"one reference":   {refs: []*niceyaml.Source{shared}, key: "a", other: "b"},
			"later reference": {refs: []*niceyaml.Source{shared, later}, key: "b", other: "a"},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocument(t, "x: {<<: *u}\n",
					niceyaml.WithName("d.yaml"),
					niceyaml.WithReferences(tc.refs...),
				)

				got, err := doc.Decode[map[string]map[string]int](t.Context())
				require.NoError(t, err)
				assert.Equal(t, map[string]map[string]int{"x": {tc.key: 1}}, got)

				err = doc.Bind(yamltest.ErrorAt("bad", "x", tc.key))
				require.EqualError(t, err, "d.yaml:1:9: $.x."+tc.key+": bad")

				err = doc.Bind(yamltest.ErrorAt("bad", "x", tc.other))
				require.EqualError(t, err, "d.yaml:1:1: $.x."+tc.other+": bad")
			})
		}
	})

	t.Run("sources that share a reference find the last entry of a key beside its alias keys", func(t *testing.T) {
		t.Parallel()

		// The alias key *k names a for a Source that reads the shared
		// reference alone. It names b for a Source that also reads the
		// later one. The merge key between the two entries of a reads the
		// anchor m, which only the later reference defines. The first
		// Source thus cannot read that merge key, which might bring in any
		// key. It binds every key at the alias, as the second Source does.
		later := niceyaml.NewSourceFromString(stringtest.LinesLF("k: &k b", "m: &m {c: 3}"))

		tcs := map[string]struct {
			anchor string
		}{
			"alias key after a key of its name":  {anchor: "{a: 1, <<: *m, *k : 2}"},
			"alias key before a key of its name": {anchor: "{*k : 1, <<: *m, a: 2}"},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				shared := niceyaml.NewSourceFromString(stringtest.LinesLF("k: &k a", "u: &u "+tc.anchor))

				readers := []struct {
					refs []*niceyaml.Source
					want []string
				}{
					{
						refs: []*niceyaml.Source{shared},
						want: []string{"d.yaml:1:9: $.x.a: bad", "d.yaml:1:9: $.x.b: bad", "d.yaml:1:9: $.x.c: bad"},
					},
					{
						refs: []*niceyaml.Source{shared, later},
						want: []string{"d.yaml:1:9: $.x.a: bad", "d.yaml:1:9: $.x.b: bad", "d.yaml:1:9: $.x.c: bad"},
					},
				}

				for _, reader := range readers {
					doc := yamltest.FirstDocument(t, "x: {<<: *u}\n",
						niceyaml.WithName("d.yaml"),
						niceyaml.WithReferences(reader.refs...),
					)

					for i, key := range []string{"a", "b", "c"} {
						require.EqualError(t, doc.Bind(yamltest.ErrorAt("bad", "x", key)), reader.want[i])
					}
				}
			})
		}
	})

	t.Run("sources that share a reference bind beside merges of its anchor at once", func(t *testing.T) {
		t.Parallel()

		// Every Source that reads one reference shares the keys of its
		// anchors, other than the names of alias keys. So the bindings of
		// many Sources, each on a goroutine of its own, read and keep
		// those keys at once.
		shared := niceyaml.NewSourceFromString(stringtest.LinesLF("k: &k kind", "base: &base {replicas: 1, *k : a}"))

		bad := errors.Join(
			yamltest.ErrorAt("bad", "x", "kind"),
			yamltest.ErrorAt("bad", "x", "replicas"),
			yamltest.ErrorAt("bad", "x", "name"),
		)

		var wg sync.WaitGroup

		for range 8 {
			wg.Go(func() {
				doc := yamltest.FirstDocument(t, "x: {<<: *base}\n",
					niceyaml.WithName("app.yaml"),
					niceyaml.WithReferences(shared),
				)

				assert.EqualError(t, doc.Bind(bad), stringtest.JoinLF(
					"app.yaml:1:1: $.x.name: bad",
					"app.yaml:1:9: $.x.kind: bad",
					"app.yaml:1:9: $.x.replicas: bad",
				))
			})
		}

		wg.Wait()
	})

	t.Run("references read from the files of a directory", func(t *testing.T) {
		t.Parallel()

		// A program reads each file of a directory into a Source, in the
		// order it picks. An anchor of a later file wins a name two files
		// define.
		fsys := yamltest.MapFS(map[string]string{
			"refs/a.yaml": stringtest.LinesLF(
				"base: &base",
				"  port: 80",
			),
			"refs/b.yaml": stringtest.LinesLF(
				"base: &base",
				"  port: 443",
				"name: &name api",
			),
			"refs/note.md": "no reference",
		})

		names, err := fs.Glob(fsys, "refs/*.yaml")
		require.NoError(t, err)

		refs := make([]*niceyaml.Source, 0, len(names))

		for _, name := range names {
			ref, err := niceyaml.NewSourceFromFS(fsys, name)
			require.NoError(t, err)

			refs = append(refs, ref)
		}

		doc := yamltest.FirstDocument(
			t,
			stringtest.LinesLF("name: *name", "server: *base"),
			niceyaml.WithReferences(refs...),
		)

		got, err := doc.Decode[config](t.Context(), niceyaml.WithValidator(serverSchema))
		require.NoError(t, err)
		assert.Equal(t, config{Name: "api", Server: server{Port: 443}}, got)
	})

	t.Run("reference that does not parse fails every decode", func(t *testing.T) {
		t.Parallel()

		ref := niceyaml.NewSourceFromString("x: [\n", niceyaml.WithName("ref.yaml"))
		doc := yamltest.FirstDocument(t, "a: 1\n", niceyaml.WithReferences(ref))

		// Every decode returns the error of the parse of the reference.
		_, want := ref.File()

		_, err := doc.Decode[map[string]int](t.Context())
		require.ErrorIs(t, err, niceyaml.ErrSyntax)
		assert.Equal(t, want, err)
		assert.Equal(t, "ref.yaml:1:4: "+unclosedSequence, err.Error())
	})

	t.Run("alias with no anchor in a reference fails the decodes that reach it", func(t *testing.T) {
		t.Parallel()

		ref := yamltest.References(stringtest.LinesLF(
			"good: &good {port: 80}",
			"bad: &bad {port: *missing}",
		))

		tcs := map[string]struct {
			input string
			want  map[string]any
			err   string
		}{
			"alias to the anchor that reads no alias": {
				input: "server: *good\n",
				want:  map[string]any{"server": map[string]any{"port": uint64(80)}},
			},
			"alias to the anchor that holds the alias": {
				input: "server: *bad\n",
				err:   `app.yaml:1:9: $.server.port: could not find alias "missing"`,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocument(t, tc.input, niceyaml.WithName("app.yaml"), ref)

				got, err := doc.Decode[map[string]any](t.Context())
				if tc.err != "" {
					require.EqualError(t, err, tc.err)
					require.ErrorIs(t, err, niceyaml.ErrDecode)

					return
				}

				require.NoError(t, err)
				assert.Equal(t, tc.want, got)
			})
		}
	})
}

// minPort is a server whose port must be at least 1, for the test of an
// error under an alias to a reference document.
type minPort struct {
	Port int `yaml:"port"`
}

// Validate implements [niceyaml.SelfValidator].
func (s minPort) Validate() error {
	if s.Port < 1 {
		return yamltest.ErrorAt("port must be at least 1", "port")
	}

	return nil
}

func ExampleWithTypeRules() {
	ctx := context.Background()

	type policy struct {
		Allow []net.IPNet `yaml:"allow"`
		Port  int         `yaml:"port"`
	}

	cidr := niceyaml.CustomUnmarshaler(func(_ context.Context, n *net.IPNet, decode func(any) error) error {
		var s string

		err := decode(&s)
		if err != nil {
			return err
		}

		_, parsed, err := net.ParseCIDR(s)
		if err != nil {
			return err //nolint:wrapcheck // The decode binds the error at the value.
		}

		*n = *parsed

		return nil
	})

	allowPath := paths.Current().Child("allow")

	// The validator does not pass an option to its decode, and the Source
	// gives that decode the function for a net.IPNet.
	private := niceyaml.ValidatorFunc(func(ctx context.Context, n *niceyaml.Node) error {
		nets, err := n.DecodeAt[[]net.IPNet](ctx, allowPath)
		if err != nil {
			return err
		}

		for i, allowed := range nets {
			if !allowed.IP.IsPrivate() {
				return niceyaml.NewError(allowed.String()+" is not private", niceyaml.AtPath(allowPath.Index(i)))
			}
		}

		return nil
	})

	inputs := []string{
		stringtest.LinesLF("port: 8080", "allow:", "  - 10.0.0.0/8"),
		stringtest.LinesLF("port: 8080", "allow:", "  - 10.0.0.0/8", "  - 8.8.8.0/24"),
	}

	for _, input := range inputs {
		source := niceyaml.NewSourceFromString(input,
			niceyaml.WithName("policy.yaml"), niceyaml.WithTypeRules(cidr))

		p, err := source.Decode[policy](ctx, niceyaml.WithValidator(private))
		if err != nil {
			fmt.Println(err)

			continue
		}

		fmt.Println(p.Port, p.Allow[0].String())
	}

	// Output:
	// 8080 10.0.0.0/8
	// policy.yaml:4:5: $.allow[1]: 8.8.8.0/24 is not private
}

func TestWithTypeRules(t *testing.T) {
	t.Parallel()

	levels := niceyaml.CustomUnmarshaler(decodeLevel)

	t.Run("every decode of the documents applies them", func(t *testing.T) {
		t.Parallel()

		type config struct {
			Level plainLevel `yaml:"level"`
		}

		input := stringtest.LinesLF(
			"level: high",
			"spans:",
			"  - {from: 1, to: 2, level: low}",
		)

		levelPath := paths.Current().Child("level")
		spansPath := paths.Current().Child("spans")

		// Each decode reads a level, which decodes from its name only
		// through the function of the Source.
		tcs := map[string]struct {
			decode func(ctx context.Context, source *niceyaml.Source, doc *niceyaml.Node) (any, error)
			want   any
		}{
			"Source.Decode": {
				decode: func(ctx context.Context, source *niceyaml.Source, _ *niceyaml.Node) (any, error) {
					return source.Decode[config](ctx)
				},
				want: config{Level: levelHigh},
			},
			"Source.DecodeInto": {
				decode: func(ctx context.Context, source *niceyaml.Source, _ *niceyaml.Node) (any, error) {
					var got config

					err := source.DecodeInto(ctx, &got)

					return got, err
				},
				want: config{Level: levelHigh},
			},
			"Node.Decode": {
				decode: func(ctx context.Context, _ *niceyaml.Source, doc *niceyaml.Node) (any, error) {
					return doc.Decode[config](ctx)
				},
				want: config{Level: levelHigh},
			},
			"Node.DecodeInto": {
				decode: func(ctx context.Context, _ *niceyaml.Source, doc *niceyaml.Node) (any, error) {
					var got config

					err := doc.DecodeInto(ctx, &got)

					return got, err //nolint:wrapcheck // The test reads the error as the decode returns it.
				},
				want: config{Level: levelHigh},
			},
			"Node.DecodeAt": {
				decode: func(ctx context.Context, _ *niceyaml.Source, doc *niceyaml.Node) (any, error) {
					return doc.DecodeAt[plainLevel](ctx, levelPath)
				},
				want: levelHigh,
			},
			"Node.DecodeIfPresent": {
				decode: func(ctx context.Context, _ *niceyaml.Source, doc *niceyaml.Node) (any, error) {
					var got plainLevel

					_, err := doc.DecodeIfPresent(ctx, levelPath, &got)

					return got, err //nolint:wrapcheck // The test reads the error as the decode returns it.
				},
				want: levelHigh,
			},
			"the decode of a validator": {
				decode: func(ctx context.Context, _ *niceyaml.Source, doc *niceyaml.Node) (any, error) {
					var got plainLevel

					read := niceyaml.ValidatorFunc(func(ctx context.Context, n *niceyaml.Node) error {
						var err error

						got, err = n.DecodeAt[plainLevel](ctx, levelPath)

						return err
					})

					_, err := doc.Decode[map[string]any](ctx, niceyaml.WithValidator(read))

					return got, err
				},
				want: levelHigh,
			},
			"the decode function of a custom unmarshaler": {
				decode: func(ctx context.Context, _ *niceyaml.Source, doc *niceyaml.Node) (any, error) {
					return doc.DecodeAt[[]plainSpan](
						ctx,
						spansPath,
						niceyaml.OverrideTypeRules(niceyaml.CustomUnmarshaler(decodeSpan)),
					)
				},
				want: []plainSpan{{From: 1, To: 2, Level: levelLow}},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				source := niceyaml.NewSourceFromString(input, niceyaml.WithTypeRules(levels))

				got, err := tc.decode(t.Context(), source, yamltest.Document(t, source))
				require.NoError(t, err)
				assert.Equal(t, tc.want, got)

				// A Source without the option reads a level as an integer.
				plain := niceyaml.NewSourceFromString(input)

				_, err = tc.decode(t.Context(), plain, yamltest.Document(t, plain))
				require.ErrorIs(t, err, niceyaml.ErrWrongKind)
			})
		}
	})

	t.Run("self-validation spells each map key as the document does", func(t *testing.T) {
		t.Parallel()

		input := stringtest.Input(`
			by_grade:
			  high: {url: http://h}
		`)

		// A grade decodes from its name only through gradeNames, so the
		// key of the document matches the key of the map only when the
		// walk has it.
		tcs := map[string]struct {
			sourceOpts []niceyaml.SourceOption
			decodeOpts []niceyaml.DecodeOption
			err        string
		}{
			"the Source gives the function of the key": {
				sourceOpts: []niceyaml.SourceOption{niceyaml.WithTypeRules(gradeNames)},
				err:        `app.yaml:2:15: $.by_grade.high.url: url "ftp://h" is not http`,
			},
			"without it, the error binds at the key of the map": {
				decodeOpts: []niceyaml.DecodeOption{niceyaml.OverrideTypeRules(gradeNames)},
				err:        `app.yaml:1:1: $.by_grade.3.url: url "ftp://h" is not http`,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				source := niceyaml.NewSourceFromString(input,
					append([]niceyaml.SourceOption{niceyaml.WithName("app.yaml")}, tc.sourceOpts...)...)

				var cfg gradedConfig

				err := source.DecodeInto(t.Context(), &cfg,
					append([]niceyaml.DecodeOption{niceyaml.WithSelfValidation(false)}, tc.decodeOpts...)...)
				require.NoError(t, err)

				cfg.ByGrade[gradeHigh] = upstream{URL: "ftp://h"}

				require.EqualError(t, source.SelfValidate(t.Context(), &cfg), tc.err)
				require.EqualError(t, yamltest.Document(t, source).SelfValidate(t.Context(), &cfg), tc.err)
			})
		}
	})

	t.Run("SelfValidateValue reads no Source", func(t *testing.T) {
		t.Parallel()

		source := niceyaml.NewSourceFromString("by_grade:\n  high: {url: http://h}\n",
			niceyaml.WithTypeRules(gradeNames))

		var cfg gradedConfig

		err := source.DecodeInto(t.Context(), &cfg, niceyaml.WithSelfValidation(false))
		require.NoError(t, err)

		cfg.ByGrade[gradeHigh] = upstream{URL: "ftp://h"}

		require.EqualError(t, source.SelfValidate(t.Context(), &cfg),
			`2:15: $.by_grade.high.url: url "ftp://h" is not http`)
		require.EqualError(t, niceyaml.SelfValidateValue(t.Context(), &cfg),
			`$.by_grade.3.url: url "ftp://h" is not http`)
	})

	t.Run("each constructor takes the option", func(t *testing.T) {
		t.Parallel()

		const input = "level: high\n"

		path := filepath.Join(t.TempDir(), "app.yaml")
		require.NoError(t, os.WriteFile(path, []byte(input), 0o600))

		fsys := fstest.MapFS{"app.yaml": &fstest.MapFile{Data: []byte(input)}}

		tcs := map[string]func(opts ...niceyaml.SourceOption) (*niceyaml.Source, error){
			"NewSourceFromFile": func(opts ...niceyaml.SourceOption) (*niceyaml.Source, error) {
				return niceyaml.NewSourceFromFile(path, opts...)
			},
			"NewSourceFromFS": func(opts ...niceyaml.SourceOption) (*niceyaml.Source, error) {
				return niceyaml.NewSourceFromFS(fsys, "app.yaml", opts...)
			},
			"NewSourceFromReader": func(opts ...niceyaml.SourceOption) (*niceyaml.Source, error) {
				return niceyaml.NewSourceFromReader(strings.NewReader(input), opts...)
			},
			"NewSourceFromBytes": func(opts ...niceyaml.SourceOption) (*niceyaml.Source, error) {
				return niceyaml.NewSourceFromBytes([]byte(input), opts...), nil
			},
			"NewSourceFromString": func(opts ...niceyaml.SourceOption) (*niceyaml.Source, error) {
				return niceyaml.NewSourceFromString(input, opts...), nil
			},
		}

		for name, build := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				source, err := build(niceyaml.WithTypeRules(levels))
				require.NoError(t, err)

				got, err := source.Decode[map[string]plainLevel](t.Context())
				require.NoError(t, err)
				assert.Equal(t, map[string]plainLevel{"level": levelHigh}, got)
			})
		}
	})

	t.Run("a call replaces or removes the function of a type", func(t *testing.T) {
		t.Parallel()

		seven := niceyaml.CustomUnmarshaler(func(_ context.Context, l *plainLevel, _ func(any) error) error {
			*l = 7

			return nil
		})

		removed := niceyaml.CustomUnmarshaler[plainLevel](nil)

		tcs := map[string]struct {
			input string
			err   string
			opts  []niceyaml.DecodeOption
			want  plainLevel
		}{
			"the function of the Source": {
				input: "level: high\n",
				want:  levelHigh,
			},
			"a function of the call replaces it": {
				input: "level: high\n",
				opts:  []niceyaml.DecodeOption{niceyaml.OverrideTypeRules(seven)},
				want:  7,
			},
			"a nil function removes it": {
				input: "level: 2\n",
				opts:  []niceyaml.DecodeOption{niceyaml.OverrideTypeRules(removed)},
				want:  levelHigh,
			},
			"a type with no function reads by its kind": {
				input: "level: high\n",
				opts:  []niceyaml.DecodeOption{niceyaml.OverrideTypeRules(removed)},
				err:   "1:8: $.level: expected integer, got string",
			},
			"a function after a nil one gives the type a function again": {
				input: "level: high\n",
				opts:  []niceyaml.DecodeOption{niceyaml.OverrideTypeRules(removed, seven)},
				want:  7,
			},
			"a function in a later option replaces one in an earlier option": {
				input: "level: high\n",
				opts: []niceyaml.DecodeOption{
					niceyaml.OverrideTypeRules(removed),
					niceyaml.OverrideTypeRules(seven),
				},
				want: 7,
			},
			"a bundle of decode options applies the unmarshalers it holds": {
				input: "level: high\n",
				opts: []niceyaml.DecodeOption{
					niceyaml.DecodeOptions(
						niceyaml.WithUnknownFields(niceyaml.UnknownFieldsReject),
						niceyaml.OverrideTypeRules(seven),
					),
				},
				want: 7,
			},
			"a nil function for another type keeps it": {
				input: "level: high\n",
				opts:  []niceyaml.DecodeOption{niceyaml.OverrideTypeRules(niceyaml.CustomUnmarshaler[net.IPNet](nil))},
				want:  levelHigh,
			},
			"the zero TypeRule keeps it": {
				input: "level: high\n",
				opts:  []niceyaml.DecodeOption{niceyaml.OverrideTypeRules(niceyaml.TypeRule{})},
				want:  levelHigh,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocument(t, tc.input, niceyaml.WithTypeRules(levels))

				got, err := doc.Decode[map[string]plainLevel](t.Context(), tc.opts...)
				if tc.err != "" {
					require.EqualError(t, err, tc.err)

					return
				}

				require.NoError(t, err)
				assert.Equal(t, map[string]plainLevel{"level": tc.want}, got)
			})
		}
	})

	t.Run("a call turns the JSON methods of the Source off", func(t *testing.T) {
		t.Parallel()

		type config struct {
			Size jsonSize `yaml:"size"`
		}

		doc := yamltest.FirstDocument(t, "size: 4k\n",
			niceyaml.WithTypeRules(niceyaml.JSONUnmarshalers(true)))

		got, err := doc.Decode[config](t.Context())
		require.NoError(t, err)
		assert.Equal(t, 4096, got.Size.Bytes)

		_, err = doc.Decode[config](t.Context(), niceyaml.OverrideTypeRules(niceyaml.JSONUnmarshalers(false)))
		require.EqualError(t, err, "1:7: $.size: expected mapping, got string")
	})

	t.Run("several unmarshalers add to each other in order", func(t *testing.T) {
		t.Parallel()

		type config struct {
			Size  jsonSize   `yaml:"size"`
			Level plainLevel `yaml:"level"`
		}

		seven := niceyaml.CustomUnmarshaler(func(_ context.Context, l *plainLevel, _ func(any) error) error {
			*l = 7

			return nil
		})

		jsonOn := niceyaml.JSONUnmarshalers(true)

		tcs := map[string]struct {
			input string
			err   string
			opts  []niceyaml.SourceOption
			want  config
		}{
			"each option gives what it sets": {
				input: "level: high\nsize: 4k\n",
				opts: []niceyaml.SourceOption{
					niceyaml.WithTypeRules(levels),
					niceyaml.WithTypeRules(jsonOn),
				},
				want: config{Level: levelHigh, Size: jsonSize{Bytes: 4096}},
			},
			"one option gives each unmarshaler it holds": {
				input: "level: high\nsize: 4k\n",
				opts:  []niceyaml.SourceOption{niceyaml.WithTypeRules(levels, jsonOn)},
				want:  config{Level: levelHigh, Size: jsonSize{Bytes: 4096}},
			},
			"a later function for a type replaces an earlier one": {
				input: "level: high\n",
				opts: []niceyaml.SourceOption{
					niceyaml.WithTypeRules(levels),
					niceyaml.WithTypeRules(seven),
				},
				want: config{Level: 7},
			},
			"a later function in one option replaces an earlier one": {
				input: "level: high\n",
				opts:  []niceyaml.SourceOption{niceyaml.WithTypeRules(levels, seven)},
				want:  config{Level: 7},
			},
			"a later nil function removes an earlier one": {
				input: "level: 2\n",
				opts: []niceyaml.SourceOption{
					niceyaml.WithTypeRules(levels),
					niceyaml.WithTypeRules(niceyaml.CustomUnmarshaler[plainLevel](nil)),
				},
				want: config{Level: levelHigh},
			},
			"the last JSON setting applies": {
				input: "size: 4k\n",
				opts: []niceyaml.SourceOption{
					niceyaml.WithTypeRules(jsonOn),
					niceyaml.WithTypeRules(niceyaml.JSONUnmarshalers(false)),
				},
				err: "1:7: $.size: expected mapping, got string",
			},
			"a later option without a JSON setting keeps the earlier one": {
				input: "size: 4k\n",
				opts: []niceyaml.SourceOption{
					niceyaml.WithTypeRules(jsonOn),
					niceyaml.WithTypeRules(levels),
				},
				want: config{Size: jsonSize{Bytes: 4096}},
			},
			"the zero TypeRule changes nothing": {
				input: "level: high\nsize: 4k\n",
				opts: []niceyaml.SourceOption{
					niceyaml.WithTypeRules(levels, jsonOn),
					niceyaml.WithTypeRules(niceyaml.TypeRule{}),
				},
				want: config{Level: levelHigh, Size: jsonSize{Bytes: 4096}},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				got, err := yamltest.FirstDocument(t, tc.input, tc.opts...).Decode[config](t.Context())
				if tc.err != "" {
					require.EqualError(t, err, tc.err)

					return
				}

				require.NoError(t, err)
				assert.Equal(t, tc.want, got)
			})
		}
	})

	t.Run("keeps its unmarshalers when the caller changes the slice", func(t *testing.T) {
		t.Parallel()

		us := []niceyaml.TypeRule{levels}
		opt := niceyaml.WithTypeRules(us...)
		us[0] = niceyaml.CustomUnmarshaler[plainLevel](nil)

		got, err := yamltest.FirstDocument(t, "level: high\n", opt).Decode[map[string]plainLevel](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]plainLevel{"level": levelHigh}, got)
	})
}

func TestWithTypeRules_Defaults(t *testing.T) {
	t.Parallel()

	type item struct {
		Name  string `yaml:"name"`
		Price int    `yaml:"price"`
	}

	type menu struct {
		Items []item `yaml:"items"`
	}

	price := niceyaml.TypeDefaults(func(i *item) { i.Price = 100 })
	items := paths.Current().Child("items").IndexAll()

	tcs := map[string]struct {
		source        []niceyaml.TypeRule
		decode        []niceyaml.DecodeOption
		validate      []niceyaml.DecodeOption
		wantValidator int
		wantDecode    int
	}{
		"defaults of the Source reach the decode of a validator": {
			source:        []niceyaml.TypeRule{price},
			wantValidator: 100,
			wantDecode:    100,
		},
		"defaults of a call do not reach the decode of a validator": {
			decode:        []niceyaml.DecodeOption{niceyaml.OverrideTypeRules(price)},
			wantValidator: 0,
			wantDecode:    100,
		},
		"a validator removes the defaults of the Source for its own call": {
			source:        []niceyaml.TypeRule{price},
			validate:      []niceyaml.DecodeOption{niceyaml.OverrideTypeRules(niceyaml.TypeDefaults[item](nil))},
			wantValidator: 0,
			wantDecode:    100,
		},
		"a call replaces the defaults of the Source": {
			source: []niceyaml.TypeRule{price},
			decode: []niceyaml.DecodeOption{
				niceyaml.OverrideTypeRules(niceyaml.TypeDefaults(func(i *item) { i.Price = 5 })),
			},
			wantValidator: 100,
			wantDecode:    5,
		},
		"a nil function of a call removes the defaults of the Source": {
			source:        []niceyaml.TypeRule{price},
			decode:        []niceyaml.DecodeOption{niceyaml.OverrideTypeRules(niceyaml.TypeDefaults[item](nil))},
			wantValidator: 100,
			wantDecode:    0,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString("items:\n  - name: tea\n", niceyaml.WithTypeRules(tc.source...))

			var read []int

			check := niceyaml.ValidatorFunc(func(ctx context.Context, n *niceyaml.Node) error {
				got, err := n.Decode[item](ctx, tc.validate...)
				read = append(read, got.Price)

				return err
			})

			opts := append([]niceyaml.DecodeOption{niceyaml.WithValidator(niceyaml.Each(items, check))}, tc.decode...)

			got, err := source.Decode[menu](t.Context(), opts...)
			require.NoError(t, err)
			assert.Equal(t, []int{tc.wantValidator}, read)
			assert.Equal(t, menu{Items: []item{{Name: "tea", Price: tc.wantDecode}}}, got)

			// DecodeAt reads the defaults of the Source as the validator
			// does.
			at, err := source.Document()
			require.NoError(t, err)

			first, err := at.DecodeAt[item](t.Context(), paths.Current().Child("items").Index(0), tc.validate...)
			require.NoError(t, err)
			assert.Equal(t, tc.wantValidator, first.Price)
		})
	}
}

func TestWithTypeRules_DefaultsOfFields(t *testing.T) {
	t.Parallel()

	type printer struct {
		Host string `yaml:"host"`
		Port int    `yaml:"port"`
	}

	type item struct {
		Name    string  `yaml:"name"`
		Printer printer `yaml:"printer"`
		Price   int     `yaml:"price"`
	}

	defaults := niceyaml.WithTypeRules(
		niceyaml.TypeDefaults(func(i *item) { i.Price = 100 }),
		niceyaml.TypeDefaults(func(p *printer) { p.Port = 9100 }),
	)

	tcs := map[string]struct {
		rules []niceyaml.TypeRule
		want  item
	}{
		"the rules of the Source": {
			want: item{Name: "tea", Printer: printer{Host: "lp", Port: 9100}, Price: 100},
		},
		"a nil function keeps the defaults of the types of the fields": {
			rules: []niceyaml.TypeRule{niceyaml.TypeDefaults[item](nil)},
			want:  item{Name: "tea", Printer: printer{Host: "lp", Port: 9100}},
		},
		"a nil function for each type the value holds removes every default": {
			rules: []niceyaml.TypeRule{niceyaml.TypeDefaults[item](nil), niceyaml.TypeDefaults[printer](nil)},
			want:  item{Name: "tea", Printer: printer{Host: "lp"}},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString("name: tea\nprinter:\n  host: lp\n", defaults)

			got, err := source.Decode[item](t.Context(), niceyaml.OverrideTypeRules(tc.rules...))
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestWithExcerpts(t *testing.T) {
	t.Parallel()

	// The anchor of the reference document holds a secret, and its Source
	// has excerpts off.
	refs := niceyaml.NewSourceFromString("port: &port hunter2\n", niceyaml.WithExcerpts(false))

	// The excerpt of an error at a port of 0.
	zero := stringtest.JoinLF(
		"   1 | port: 0",
		"     |       ^",
	)

	tcs := map[string]struct {
		input string
		// The excerpt of an error at the port, which is empty when the
		// Source shows none.
		want string
		opts []niceyaml.SourceOption
	}{
		"no option": {
			input: "port: 0\n",
			want:  zero,
		},
		"on": {
			input: "port: 0\n",
			opts:  []niceyaml.SourceOption{niceyaml.WithExcerpts(true)},
			want:  zero,
		},
		"off": {
			input: "port: 0\n",
			opts:  []niceyaml.SourceOption{niceyaml.WithExcerpts(false)},
		},
		"the last option wins": {
			input: "port: 0\n",
			opts:  []niceyaml.SourceOption{niceyaml.WithExcerpts(false), niceyaml.WithExcerpts(true)},
			want:  zero,
		},
		// The lines of the Source hold the alias and none of the text of
		// the reference document, so its own option decides.
		"a reference document with excerpts off": {
			input: "port: *port\n",
			opts:  []niceyaml.SourceOption{niceyaml.WithReferences(refs)},
			want: stringtest.JoinLF(
				"   1 | port: *port",
				"     |       ^",
			),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString(tc.input, tc.opts...)
			assert.Equal(t, tc.want != "", source.ShowsExcerpts())

			err := yamltest.Bind(t, source, niceyaml.NewError("bad port", niceyaml.AtPath(paths.Doc().Child("port"))))

			bound := yamltest.RequireSourceError(t, err)

			excerpt, ok := bound.Excerpt(niceyaml.WithContextLines(0))
			require.Equal(t, tc.want != "", ok)

			got := ""
			if ok {
				got = excerpt.String()
			}

			assert.Equal(t, tc.want, got)
		})
	}
}

func TestWithPositions(t *testing.T) {
	t.Parallel()

	const input = "server:\n  port: http\n"

	port := paths.Doc().Child("server", "port")

	tcs := map[string]struct {
		// The error the case binds in the Source.
		err error
		// FormatError of the bound error.
		want string
		opts []niceyaml.SourceOption
	}{
		"no option": {
			err: niceyaml.NewError("bad port", niceyaml.AtPath(port)),
			want: stringtest.JoinLF(
				"env:2:9: $.server.port: bad port",
				"",
				"   1 | server:",
				"   2 |   port: http",
				"     |         ^^^^",
			),
		},
		"on": {
			err:  niceyaml.NewError("bad port", niceyaml.AtPath(port)),
			opts: []niceyaml.SourceOption{niceyaml.WithPositions(true), niceyaml.WithExcerpts(false)},
			want: "env:2:9: $.server.port: bad port",
		},
		"off": {
			err:  niceyaml.NewError("bad port", niceyaml.AtPath(port)),
			opts: []niceyaml.SourceOption{niceyaml.WithPositions(false)},
			want: "env: $.server.port: bad port",
		},
		"off with a position alone": {
			err:  niceyaml.NewError("bad port", niceyaml.AtPosition(position.New(1, 8))),
			opts: []niceyaml.SourceOption{niceyaml.WithPositions(false)},
			want: "env: $.server.port: bad port",
		},
		"off with a range alone": {
			err: niceyaml.NewError(
				"bad port",
				niceyaml.AtRange(position.NewRange(position.New(1, 8), position.New(1, 12))),
			),
			opts: []niceyaml.SourceOption{niceyaml.WithPositions(false)},
			want: "env: $.server.port: bad port",
		},
		"off with a position at a key": {
			err:  niceyaml.NewError("bad key", niceyaml.AtPosition(position.New(1, 2))),
			opts: []niceyaml.SourceOption{niceyaml.WithPositions(false)},
			want: "env: $.server.port~: bad key",
		},
		"off at a key the mapping lacks": {
			err:  niceyaml.NewError("host is required", niceyaml.AtPath(paths.Doc().Child("server", "host"))),
			opts: []niceyaml.SourceOption{niceyaml.WithPositions(false)},
			want: "env: $.server.host: host is required",
		},
		"the last option wins": {
			err:  niceyaml.NewError("bad port", niceyaml.AtPath(port)),
			opts: []niceyaml.SourceOption{niceyaml.WithPositions(true), niceyaml.WithPositions(false)},
			want: "env: $.server.port: bad port",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString(
				input,
				append([]niceyaml.SourceOption{niceyaml.WithName("env")}, tc.opts...)...,
			)

			err := yamltest.Bind(t, source, tc.err)
			assert.Equal(t, tc.want, niceyaml.FormatError(err))

			bound := yamltest.RequireSourceError(t, err)
			assert.Same(t, source, bound.Source())
			require.NoError(t, bound.Unresolved())

			_, located := bound.Position()
			assert.Equal(t, source.ReportsPositions(), located)

			_, ranged := bound.Range()
			assert.Equal(t, located, ranged)

			_, excerpted := bound.Excerpt()
			assert.Equal(t, source.ShowsExcerpts(), excerpted)
		})
	}

	t.Run("off with a position below a tag that converts a collection", func(t *testing.T) {
		t.Parallel()

		// The path does not select anything, but it names the value at
		// fault in place of the position.
		source := niceyaml.NewSourceFromString("a: !!str [x, 4]\n", niceyaml.WithPositions(false))

		err := yamltest.Bind(t, source, niceyaml.NewError("bad x", niceyaml.AtPosition(position.New(0, 10))))
		assert.EqualError(t, err, "$.a[0]: bad x")
	})

	t.Run("positions off turn excerpts off", func(t *testing.T) {
		t.Parallel()

		source := niceyaml.NewSourceFromString(input, niceyaml.WithPositions(false))
		assert.False(t, source.ReportsPositions())
		assert.False(t, source.ShowsExcerpts())

		source = niceyaml.NewSourceFromString(input)
		assert.True(t, source.ReportsPositions())
		assert.True(t, source.ShowsExcerpts())
	})

	t.Run("a bound error keeps its node and path", func(t *testing.T) {
		t.Parallel()

		source := niceyaml.NewSourceFromString(input, niceyaml.WithName("env"), niceyaml.WithPositions(false))
		host := paths.Doc().Child("server", "host")

		err := yamltest.Bind(t, source, niceyaml.NewError("host is required", niceyaml.AtPath(host)))
		bound := yamltest.RequireSourceError(t, err)

		node, ok := bound.Node()
		require.True(t, ok)
		assert.Same(t, source, node.Source())

		path, ok := bound.Path()
		require.True(t, ok)
		assert.Equal(t, host, path)

		_, near := bound.Nearest()
		assert.False(t, near)

		// No line of the view gets a mark, because the error lacks a
		// position.
		assert.False(t, niceyaml.Annotate(err, source.View()))

		// No report lists the error as one without an excerpt.
		rep := niceyaml.NewErrorReport(err)
		assert.Empty(t, rep.Excerpts)
		assert.Empty(t, rep.Unresolved)
		assert.Equal(t, "env: $.server.host: host is required", niceyaml.FormatError(niceyaml.Detach(err)))
	})

	t.Run("a position alone names the value there", func(t *testing.T) {
		t.Parallel()

		source := niceyaml.NewSourceFromString("# env\n"+input, niceyaml.WithName("env"), niceyaml.WithPositions(false))

		err := yamltest.Bind(t, source, niceyaml.NewError("bad port", niceyaml.AtPosition(position.New(2, 8))))
		bound := yamltest.RequireSourceError(t, err)

		path, ok := bound.Path()
		require.True(t, ok)
		assert.Equal(t, port, path)

		// A comment does not hold a value, so the error keeps only the
		// name.
		err = yamltest.Bind(t, source, niceyaml.NewError("bad comment", niceyaml.AtPosition(position.New(0, 2))))
		assert.Equal(t, "env: bad comment", niceyaml.FormatError(err))

		_, ok = yamltest.RequireSourceError(t, err).Path()
		assert.False(t, ok)

		// A path of the error itself wins over the value at its position.
		err = yamltest.Bind(t, source, niceyaml.NewError("bad server",
			niceyaml.AtPath(paths.Doc().Child("server")), niceyaml.AtPosition(position.New(2, 8))))
		assert.Equal(t, "env: $.server: bad server", niceyaml.FormatError(err))
	})

	t.Run("a located error gives way to the binding", func(t *testing.T) {
		t.Parallel()

		source := niceyaml.NewSourceFromString(input, niceyaml.WithName("env"), niceyaml.WithPositions(false))
		inner := yamltest.Bind(t, source, niceyaml.NewError("bad port", niceyaml.AtPath(port)))

		err := yamltest.Bind(
			t,
			source,
			niceyaml.Locate(fmt.Errorf("read: %w", inner), niceyaml.AtPath(paths.Doc().Child("server"))),
		)
		assert.Equal(t, "env: $.server.port: read: bad port", niceyaml.FormatError(err))
	})

	t.Run("a problem without a location binds at its heading", func(t *testing.T) {
		t.Parallel()

		source := niceyaml.NewSourceFromString(input, niceyaml.WithName("env"), niceyaml.WithPositions(false))

		err := yamltest.Bind(t, source, niceyaml.NewError("bad server",
			niceyaml.AtPath(paths.Doc().Child("server")),
			niceyaml.WithDetails(errors.New("port is not a number")),
		))
		assert.Equal(t, stringtest.JoinLF(
			"env: $.server: bad server",
			"`-- port is not a number",
		), niceyaml.FormatError(err))

		for bound := range niceyaml.Bindings(err) {
			_, located := bound.Position()
			assert.False(t, located)
			require.NoError(t, bound.Unresolved())
		}
	})

	t.Run("a document of several names its index", func(t *testing.T) {
		t.Parallel()

		source := niceyaml.NewSourceFromString("a: 1\n---\nport: http\n",
			niceyaml.WithName("env"), niceyaml.WithPositions(false))

		err := source.AllDocuments()[1].Bind(niceyaml.NewError("bad port", niceyaml.AtPath(paths.Doc().Child("port"))))
		assert.Equal(t, "env: document 2: $.port: bad port", niceyaml.FormatError(err))

		// A problem about the whole document names the document without
		// its first line.
		whole := source.AllDocuments()[1].Bind(errors.New("no matching schema"))
		assert.Equal(t, "env: document 2: no matching schema", whole.Error())
		assert.Equal(t, "env: document 2: no matching schema", niceyaml.FormatError(whole))

		// The lines of the source name nothing the user can find, so the
		// binding does not report any line of its document, detached or
		// not.
		for _, e := range []error{err, niceyaml.Detach(err)} {
			bound := yamltest.RequireSourceError(t, e)

			_, ok := bound.DocumentSpan()
			assert.False(t, ok)

			index, ok := bound.DocumentIndex()
			require.True(t, ok)
			assert.Equal(t, 1, index)
		}
	})

	t.Run("a syntax error names the document of its line", func(t *testing.T) {
		t.Parallel()

		// The directive joins documents 2 and 3 in one parse, so they
		// share one error, which the line of document 3 holds.
		source := niceyaml.NewSourceFromString("k: 1\n---\n%YAML 1.2\n---\nb: [1\n---\nc: 2\n",
			niceyaml.WithName("env"), niceyaml.WithPositions(false))

		_, err := source.File()
		require.Error(t, err)
		assert.Equal(t, "env: document 3: sequence end token ']' not found", niceyaml.FormatError(err))

		var bindings int

		for bound := range niceyaml.Bindings(err) {
			bindings++

			doc, ok := bound.Document()
			require.True(t, ok)
			assert.Equal(t, 2, doc.DocumentIndex())

			_, located := bound.Position()
			assert.False(t, located)
			require.NoError(t, bound.Unresolved())
		}

		assert.Equal(t, 1, bindings)
	})
}

func TestWithAliasLimit(t *testing.T) {
	t.Parallel()

	// Each item of the bomb lists ten aliases to the item above it, so the
	// last one expands to 10^5 scalars. The first alias of the last item
	// repeats the most, so every refusal binds there.
	bomb := yamltest.AliasLevels(5)
	last := paths.Current().Child("a").Index(5)

	// The schema accepts the root and the last item, and it decodes the
	// node it checks, which a schema that accepts everything skips.
	shape := schema.MustCompile([]byte(`{"type": ["object", "array"]}`))

	// The registry routes a document on the content of the last item, so
	// its matcher reads a node that holds an alias. No document matches,
	// and the registry then passes it.
	routed := schema.NewRegistry(
		schema.WithResolvers(schema.When(matcher.Content(paths.Doc().Child("a").Index(5), "x"), shape.Ref())),
		schema.WithRequireSchema(false),
	)

	// A reader reads a node and returns the error of the read.
	type reader = func(ctx context.Context, n *niceyaml.Node) error

	decode := func(opts ...niceyaml.DecodeOption) reader {
		return func(ctx context.Context, n *niceyaml.Node) error {
			_, err := n.Decode[any](ctx, opts...)

			return err
		}
	}

	validate := func(v niceyaml.Validator) reader {
		return func(ctx context.Context, n *niceyaml.Node) error { return n.Validate(ctx, v) }
	}

	tcs := map[string]struct {
		read reader
		path paths.Path
		// The message of the refusal with the limit on.
		want string
		// The refusal comes from a resolver of a registry.
		resolve bool
	}{
		"decode": {
			read: decode(),
			want: "bomb.yaml:7:10: aliases expand the document past the alias limit",
		},
		"decode with a schema validator": {
			read: decode(niceyaml.WithValidator(shape)),
			want: "bomb.yaml:7:10: aliases expand the document past the alias limit",
		},
		"schema validation": {
			read: validate(shape),
			want: "bomb.yaml:7:10: aliases expand the document past the alias limit",
		},
		"validation of every document": {
			read: func(ctx context.Context, n *niceyaml.Node) error {
				return n.Source().ValidateDocuments(ctx, shape)
			},
			want: "bomb.yaml:7:10: aliases expand the document past the alias limit",
		},
		"registry with a content matcher": {
			read:    validate(routed),
			want:    "resolve schema: bomb.yaml:7:10: aliases expand the document past the alias limit",
			resolve: true,
		},
		// The decode checks the limit before its validators, so the
		// registry does not run.
		"decode with a registry with a content matcher": {
			read: decode(niceyaml.WithValidator(routed)),
			want: "bomb.yaml:7:10: aliases expand the document past the alias limit",
		},
		// The decode binds its refusal at the position of the alias that
		// repeats the most, so a scoped node does not name a path in front
		// of it.
		"decode of a scoped node": {
			path: last,
			read: decode(),
			want: "bomb.yaml:7:10: aliases expand the document past the alias limit",
		},
		"schema validation of a scoped node": {
			path: last,
			read: validate(shape),
			want: "bomb.yaml:7:10: aliases expand the document past the alias limit",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// The node of the case, in a Source of the bomb with opts.
			node := func(opts ...niceyaml.SourceOption) *niceyaml.Node {
				doc := yamltest.FirstDocument(t, bomb, append(opts, niceyaml.WithName("bomb.yaml"))...)

				return yamltest.AtOrSelf(t, doc, tc.path)
			}

			limited := map[string]*niceyaml.Node{
				"default":  node(),
				"limit on": node(niceyaml.WithAliasLimit(true)),
			}

			for via, n := range limited {
				// Every reader reports the aliases of the document as a
				// fault of the document.
				err := tc.read(t.Context(), n)
				require.EqualError(t, err, tc.want, via)
				require.ErrorIs(t, err, niceyaml.ErrExcessiveAliasing, via)
				require.NotErrorIs(t, err, schema.ErrValidate, via)
				require.NotErrorIs(t, err, niceyaml.ErrDecode, via)
				assert.Equal(t, tc.resolve, errors.Is(err, schema.ErrResolve), via)
				assert.True(t, niceyaml.IsInvalid(err), via)
			}

			// With the limit off, the same reader reads the document.
			require.NoError(t, tc.read(t.Context(), node(niceyaml.WithAliasLimit(false))))
		})
	}

	t.Run("every document of the source", func(t *testing.T) {
		t.Parallel()

		source := niceyaml.NewSourceFromString(bomb+"---\n"+bomb, niceyaml.WithAliasLimit(false))

		for _, doc := range yamltest.Documents(t, source, 2) {
			require.NoError(t, decode(niceyaml.WithValidator(shape))(t.Context(), doc))
		}
	})

	t.Run("the limit that stays on", func(t *testing.T) {
		t.Parallel()

		trusted := yamltest.FirstDocument(t, bomb, niceyaml.WithName("bomb.yaml"), niceyaml.WithAliasLimit(false))

		data, err := trusted.Decode[any](t.Context(), niceyaml.WithValidator(shape))
		require.NoError(t, err)

		// ValidateValue takes a Go value and no source, so it applies the
		// limit to the value the source decoded.
		err = shape.ValidateValue(t.Context(), data)
		require.EqualError(t, err, "excessive aliasing")
		require.ErrorIs(t, err, niceyaml.ErrExcessiveAliasing)
		require.NotErrorIs(t, err, schema.ErrValidate)
		assert.True(t, niceyaml.IsInvalid(err))
	})
}

func TestWithAliasLimit_References(t *testing.T) {
	t.Parallel()

	// The reference document anchors a sequence of 1000 scalars. The
	// upload lists 500 aliases to it, so a decode of the upload reads half
	// a million nodes through them.
	defaults := "d: &d " + yamltest.FlowSequence("x", 1000) + "\n"
	upload := "v: " + yamltest.FlowSequence("*d", 500) + "\n"

	const want = "upload.yaml:1:5: aliases expand the document past the alias limit"

	type config struct {
		V [][]string `yaml:"v"`
	}

	shape := schema.MustCompile([]byte(`{"type": "object"}`))

	// Each reader takes the test that runs it, so a helper that fails
	// inside a reader fails that test.
	tcs := map[string]func(t *testing.T, n *niceyaml.Node) error{
		"typed decode": func(t *testing.T, n *niceyaml.Node) error {
			t.Helper()

			_, err := n.Decode[config](t.Context())

			return err
		},
		"decode into any": func(t *testing.T, n *niceyaml.Node) error {
			t.Helper()

			_, err := n.Decode[any](t.Context())

			return err
		},
		"decode with a schema validator": func(t *testing.T, n *niceyaml.Node) error {
			t.Helper()

			_, err := n.Decode[config](t.Context(), niceyaml.WithValidator(shape))

			return err
		},
		"schema validation": func(t *testing.T, n *niceyaml.Node) error {
			t.Helper()

			return n.Validate(t.Context(), shape)
		},
		"decode of a scoped node": func(t *testing.T, n *niceyaml.Node) error {
			t.Helper()

			_, err := yamltest.At(t, n, paths.Current().Child("v")).Decode[[][]string](t.Context())

			return err
		},
		// An encode decodes the document, so it gets the error of that
		// decode.
		"encode of a node": func(t *testing.T, n *niceyaml.Node) error {
			t.Helper()

			_, err := n.MarshalYAML(t.Context())

			return err //nolint:wrapcheck // The test inspects the error as it is.
		},
		"encode of a source": func(t *testing.T, n *niceyaml.Node) error {
			t.Helper()

			_, err := n.Source().MarshalYAML(t.Context())

			return err
		},
	}

	for name, read := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// The node of the upload, in a Source with opts that reads a
			// reference Source with refOpts.
			node := func(refOpts []niceyaml.SourceOption, opts ...niceyaml.SourceOption) *niceyaml.Node {
				shared := niceyaml.NewSourceFromString(defaults, refOpts...)
				opts = append(opts, niceyaml.WithName("upload.yaml"), niceyaml.WithReferences(shared))

				return yamltest.FirstDocument(t, upload, opts...)
			}

			// The option of the reference Source does not reach the
			// upload.
			limited := map[string]*niceyaml.Node{
				"default":             node(nil),
				"limit on":            node(nil, niceyaml.WithAliasLimit(true)),
				"reference limit off": node([]niceyaml.SourceOption{niceyaml.WithAliasLimit(false)}),
			}

			for via, n := range limited {
				err := read(t, n)
				require.EqualError(t, err, want, via)
				require.ErrorIs(t, err, niceyaml.ErrExcessiveAliasing, via)
				require.NotErrorIs(t, err, niceyaml.ErrLimit, via)
				require.NotErrorIs(t, err, niceyaml.ErrDecode, via)
				assert.True(t, niceyaml.IsInvalid(err), via)
			}

			// With the limit off, the same reader reads the upload.
			require.NoError(t, read(t, node(nil, niceyaml.WithAliasLimit(false))))
		})
	}

	t.Run("the same anchor inside the document", func(t *testing.T) {
		t.Parallel()

		// A document that defines the anchor gets the same verdict, one
		// line further down.
		doc := yamltest.FirstDocument(t, defaults+upload, niceyaml.WithName("upload.yaml"))

		_, err := doc.Decode[any](t.Context())
		require.EqualError(t, err, "upload.yaml:2:5: aliases expand the document past the alias limit")
	})

	t.Run("shared defaults", func(t *testing.T) {
		t.Parallel()

		type service struct {
			Host string `yaml:"host"`
			Port int    `yaml:"port"`
		}

		shared := niceyaml.NewSourceFromString("d: &d {host: localhost, port: 80}\n")
		doc := yamltest.FirstDocument(t,
			stringtest.LinesLF("server: {<<: *d}", "worker: {<<: *d, port: 81}"),
			niceyaml.WithReferences(shared),
		)

		got, err := doc.Decode[map[string]service](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]service{
			"server": {Host: "localhost", Port: 80},
			"worker": {Host: "localhost", Port: 81},
		}, got)
	})

	t.Run("one alias to a large anchor", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, "v: [*d]\n", yamltest.References(defaults))

		got, err := doc.Decode[config](t.Context())
		require.NoError(t, err)
		require.Len(t, got.V, 1)
		assert.Len(t, got.V[0], 1000)
	})

	t.Run("text of a typed decode", func(t *testing.T) {
		t.Parallel()

		// The decoder writes the node of a value that reads text out as
		// text, so the aliases must fit the document byte limit of the
		// upload.
		type texts struct {
			V []aliasText `yaml:"v"`
		}

		shared := niceyaml.NewSourceFromString("s: &s " + strings.Repeat("x", 1000) + "\n")
		doc := yamltest.FirstDocument(t, "v: "+yamltest.FlowSequence("*s", 20)+"\n",
			niceyaml.WithName("upload.yaml"),
			niceyaml.WithDocumentByteLimit(4096),
			niceyaml.WithReferences(shared),
		)

		_, err := doc.Decode[texts](t.Context())
		require.EqualError(t, err, "upload.yaml:1:21: aliases repeat more than 4 KiB of text")
		require.ErrorIs(t, err, niceyaml.ErrLimit)
		require.ErrorIs(t, err, niceyaml.ErrExcessiveAliasing)
		assert.True(t, niceyaml.IsInvalid(err))
	})
}

func TestWithAliasLimit_ReferenceLoop(t *testing.T) {
	t.Parallel()

	const want = "upload.yaml:1:4: aliases expand the document past the alias limit"

	// Each reader ends at a loop of aliases, a decode into a recursive
	// type too. The alias limit still rejects every document whose aliases
	// reach the loop.
	type tree map[string]tree

	readers := map[string]func(t *testing.T, n *niceyaml.Node) error{
		"decode into a recursive type": func(t *testing.T, n *niceyaml.Node) error {
			t.Helper()

			_, err := n.Decode[tree](t.Context())

			return err
		},
		"decode into a type that reads text": func(t *testing.T, n *niceyaml.Node) error {
			t.Helper()

			_, err := n.Decode[map[string]aliasText](t.Context())

			return err
		},
		"decode into any": func(t *testing.T, n *niceyaml.Node) error {
			t.Helper()

			_, err := n.Decode[any](t.Context())

			return err
		},
		"layer merge": func(t *testing.T, n *niceyaml.Node) error {
			t.Helper()

			base := yamltest.FirstDocument(t, "base: 1\n")
			_, err := niceyaml.NewSourceFromLayers(t.Context(), []*niceyaml.Node{base, n})

			return err
		},
	}

	// Each reference document holds an alias inside an anchor of its own
	// name, and the alias of the upload reaches that anchor.
	tcs := map[string]struct {
		refs  string
		input string
	}{
		"anchor around aliases of its name": {
			refs:  "m: &m {k: *m, j: *m}\n",
			input: "v: *m\n",
		},
		"anchor on a tagged alias of its name": {
			refs:  "e: &e !t *e\n",
			input: "v: *e\n",
		},
		"anchor inside another around aliases to the outer": {
			refs:  "a: &a {b: &b {k: *a, j: *a}}\n",
			input: "v: *b\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for via, read := range readers {
				doc := yamltest.FirstDocument(t, tc.input,
					niceyaml.WithName("upload.yaml"), yamltest.References(tc.refs))

				err := read(t, doc)
				require.EqualError(t, err, want, via)
				require.ErrorIs(t, err, niceyaml.ErrExcessiveAliasing, via)
				require.NotErrorIs(t, err, niceyaml.ErrDecode, via)
				assert.True(t, niceyaml.IsInvalid(err), via)
			}
		})
	}

	const loop = "m: &m {k: *m, j: *m}\n"

	t.Run("anchor beside the loop", func(t *testing.T) {
		t.Parallel()

		// The aliases of the document do not reach the anchor m.
		doc := yamltest.FirstDocument(t, "v: *d\n", yamltest.References(loop+"d: &d {k: {}}\n"))

		got, err := doc.Decode[tree](t.Context())
		require.NoError(t, err)
		assert.Equal(t, tree{"v": {"k": {}}}, got)
	})

	t.Run("anchor inside another before the last of its name", func(t *testing.T) {
		t.Parallel()

		// The anchor a inside o holds aliases of its own name. A read of o
		// follows each of them to the last anchor a, which does not hold
		// an alias.
		doc := yamltest.FirstDocument(t, "v: *o\n", yamltest.References("o: &o {k: &a [*a, *a]}\nb: &a [x, y]\n"))

		got, err := doc.Decode[any](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]any{
			"v": map[string]any{"k": []any{[]any{"x", "y"}, []any{"x", "y"}}},
		}, got)
	})

	t.Run("loop of one name without the limit", func(t *testing.T) {
		t.Parallel()

		// A decode takes the alias inside the anchor of its name as null,
		// whatever its target, so it ends at the loop.
		type node struct {
			K *node `yaml:"k"`
			J *node `yaml:"j"`
		}

		type pair struct {
			K map[string]any `yaml:"k"`
			J map[string]any `yaml:"j"`
		}

		tcs := map[string]struct {
			read  func(t *testing.T, n *niceyaml.Node) (any, error)
			want  any
			input string
		}{
			"decode into a recursive map": {
				read: func(t *testing.T, n *niceyaml.Node) (any, error) {
					t.Helper()

					return n.Decode[tree](t.Context())
				},
				input: "v: *m\n",
				want:  tree{"v": {"k": nil, "j": nil}},
			},
			"decode into a recursive struct": {
				read: func(t *testing.T, n *niceyaml.Node) (any, error) {
					t.Helper()

					return n.Decode[map[string]*node](t.Context())
				},
				input: "v: *m\n",
				want:  map[string]*node{"v": {}},
			},
			"decode into a struct": {
				read: func(t *testing.T, n *niceyaml.Node) (any, error) {
					t.Helper()

					return n.Decode[map[string]pair](t.Context())
				},
				input: "v: *m\n",
				want:  map[string]pair{"v": {}},
			},
			"decode into a type that reads text": {
				read: func(t *testing.T, n *niceyaml.Node) (any, error) {
					t.Helper()

					return n.Decode[map[string]rawString](t.Context())
				},
				input: "v: *m\n",
				want:  map[string]rawString{"v": "{k: null, j: null}\n"},
			},
			"merge into a recursive map": {
				read: func(t *testing.T, n *niceyaml.Node) (any, error) {
					t.Helper()

					return n.Decode[tree](t.Context())
				},
				input: "v: {<<: *m}\n",
				want:  tree{"v": {"k": nil, "j": nil}},
			},
			"merge into any": {
				read: func(t *testing.T, n *niceyaml.Node) (any, error) {
					t.Helper()

					return n.Decode[any](t.Context())
				},
				input: "v: {<<: *m}\n",
				want:  map[string]any{"v": map[string]any{"k": nil, "j": nil}},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocument(t, tc.input,
					yamltest.References(loop), niceyaml.WithAliasLimit(false))

				got, err := tc.read(t, doc)
				require.NoError(t, err)
				assert.Equal(t, tc.want, got)
			})
		}
	})

	t.Run("tagged alias of a loop without the limit", func(t *testing.T) {
		t.Parallel()

		// A map, a struct, a slice, and an array read the loop at a tagged
		// alias as they read it at the alias without the tag.
		type list []list

		type node struct {
			X *node `yaml:"x"`
			Y *node `yaml:"y"`
		}

		const (
			tagged   = "x: &a0 {x: !t *a0}\n"
			untagged = "x: &a0 {x: *a0}\n"
			both     = "x: &a0 {x: !t *a0, y: !t *a0}\n"
			sequence = "x: &a0 [!t *a0]\n"
		)

		tcs := map[string]struct {
			target func() any
			want   any
			refs   string
			// The text of the document, which holds the alias under the
			// tag "!t".
			input string
		}{
			"tagged loop into a recursive map": {
				refs:   tagged,
				input:  "k: !t *a0\n",
				target: func() any { return new(tree) },
				want:   &tree{"k": {"x": nil}},
			},
			"tagged loop into a map of maps": {
				refs:   tagged,
				input:  "k: !t *a0\n",
				target: func() any { return new(map[string]map[string]any) },
				want:   &map[string]map[string]any{"k": {"x": nil}},
			},
			"tagged loop into a recursive struct": {
				refs:   tagged,
				input:  "k: !t *a0\n",
				target: func() any { return new(map[string]node) },
				want:   &map[string]node{"k": {}},
			},
			"tagged loop into a recursive map at the root": {
				refs:   tagged,
				input:  "!t *a0\n",
				target: func() any { return new(tree) },
				want:   &tree{"x": nil},
			},
			"loop without a tag into a recursive map": {
				refs:   untagged,
				input:  "k: !t *a0\n",
				target: func() any { return new(tree) },
				want:   &tree{"k": {"x": nil}},
			},
			"loop without a tag into a map of maps": {
				refs:   untagged,
				input:  "k: !t *a0\n",
				target: func() any { return new(map[string]map[string]any) },
				want:   &map[string]map[string]any{"k": {"x": nil}},
			},
			"loop without a tag into a recursive struct": {
				refs:   untagged,
				input:  "k: !t *a0\n",
				target: func() any { return new(map[string]node) },
				want:   &map[string]node{"k": {}},
			},
			"two tagged loops into a recursive map": {
				refs:   both,
				input:  "k: !t *a0\n",
				target: func() any { return new(tree) },
				want:   &tree{"k": {"x": nil, "y": nil}},
			},
			"two tagged loops into a map of maps": {
				refs:   both,
				input:  "k: !t *a0\n",
				target: func() any { return new(map[string]map[string]any) },
				want:   &map[string]map[string]any{"k": {"x": nil, "y": nil}},
			},
			"two tagged loops into a recursive struct": {
				refs:   both,
				input:  "k: !t *a0\n",
				target: func() any { return new(map[string]node) },
				want:   &map[string]node{"k": {}},
			},
			"tagged loop of a sequence into a recursive slice": {
				refs:   sequence,
				input:  "k: !t *a0\n",
				target: func() any { return new(map[string]list) },
				want:   &map[string]list{"k": {nil}},
			},
			"tagged loop of a sequence into a slice": {
				refs:   sequence,
				input:  "k: !t *a0\n",
				target: func() any { return new(map[string][]any) },
				want:   &map[string][]any{"k": {nil}},
			},
			"tagged loop of a sequence into an array": {
				refs:   sequence,
				input:  "k: !t *a0\n",
				target: func() any { return new(map[string][1]any) },
				want:   &map[string][1]any{"k": {nil}},
			},
			"loop through two anchors": {
				refs:   "a: &a0 {x: !t *b}\nb: &b !u *a0\n",
				input:  "k: !t *b\n",
				target: func() any { return new(tree) },
				want:   &tree{"k": {"x": nil}},
			},
			"loop through an anchor in the middle of a chain": {
				// The alias c reaches the anchor a through b, and a holds
				// an alias of b. So the pointer at x is nil.
				refs:   "a: &a {x: *b}\nb: &b !t *a\nc: &c !t *b\n",
				input:  "k: !t *c\n",
				target: func() any { return new(map[string]map[string]*rawText) },
				want:   &map[string]map[string]*rawText{"k": {"x": nil}},
			},
		}

		for name, tc := range tcs {
			inputs := map[string]string{
				"with the tag":    tc.input,
				"without the tag": strings.ReplaceAll(tc.input, "!t ", ""),
			}

			for kind, input := range inputs {
				t.Run(name+"/"+kind, func(t *testing.T) {
					t.Parallel()

					doc := yamltest.FirstDocument(t, input,
						yamltest.References(tc.refs), niceyaml.WithAliasLimit(false))

					got := tc.target()
					require.NoError(t, doc.DecodeInto(t.Context(), got))
					assert.Equal(t, tc.want, got)
				})
			}
		}
	})

	t.Run("anchor on a locally tagged alias of its name without the limit", func(t *testing.T) {
		t.Parallel()

		// The anchor e holds the alias *e itself under a local tag. A
		// decode into any, into a type that reads text, or into a typed
		// target takes that alias as null. A type that reads text reads
		// the null without the local tag, which the decoder reads the
		// alias through.
		const refs = "e: &e !t *e\n"

		doc := yamltest.FirstDocument(t, "v: *e\n",
			yamltest.References(refs), niceyaml.WithAliasLimit(false))

		got, err := doc.Decode[any](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"v": nil}, got)

		text, err := doc.Decode[map[string]rawString](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]rawString{"v": "null"}, text)

		type inner struct {
			A int `yaml:"a"`
		}

		maps, err := doc.Decode[map[string]map[string]int](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]map[string]int{"v": nil}, maps)

		structs, err := doc.Decode[map[string]inner](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]inner{"v": {}}, structs)

		field, err := doc.Decode[struct {
			V inner `yaml:"v"`
		}](t.Context())
		require.NoError(t, err)
		assert.Equal(t, inner{}, field.V)

		list, err := doc.Decode[map[string][]int](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string][]int{"v": nil}, list)

		pointers, err := doc.Decode[map[string]*inner](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]*inner{"v": nil}, pointers)

		pointerField, err := doc.Decode[struct {
			V *inner `yaml:"v"`
		}](t.Context())
		require.NoError(t, err)
		assert.Nil(t, pointerField.V)

		// A scalar takes the null as a null value, and a pointer to a
		// scalar takes it as nil.
		ints, err := doc.Decode[map[string]int](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]int{"v": 0}, ints)

		intPointers, err := doc.Decode[map[string]*int](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]*int{"v": nil}, intPointers)

		// The alias at the root of a document reads as null too, so a
		// pointer of the document reads it as nil.
		root := yamltest.FirstDocument(t, "*e\n",
			yamltest.References(refs), niceyaml.WithAliasLimit(false))

		rootPointer, err := root.Decode[*inner](t.Context())
		require.NoError(t, err)
		assert.Nil(t, rootPointer)

		// The anchor e holds a tag over the alias, so the root reads as a
		// tagged null, and DecodeInto keeps a filled pointer.
		filled := &inner{A: 1}
		require.NoError(t, root.DecodeInto(t.Context(), &filled))
		assert.Equal(t, &inner{A: 1}, filled)

		// A pointer to a type that reads text reads the text of the null.
		rootText, err := root.Decode[*rawString](t.Context())
		require.NoError(t, err)
		require.NotNil(t, rootText)
		assert.Equal(t, rawString("null"), *rootText)

		// The decode fills the value that a filled pointer points to.
		heldText := rawString("keep")
		textPointer := &heldText
		require.NoError(t, root.DecodeInto(t.Context(), &textPointer))
		assert.Same(t, &heldText, textPointer)
		assert.Equal(t, rawString("null"), heldText)

		// A pointer to the AST node interface points to the tag over the
		// alias.
		rootNode, err := root.Decode[*ast.Node](t.Context())
		require.NoError(t, err)
		require.NotNil(t, rootNode)
		require.IsType(t, &ast.TagNode{}, *rootNode)
		assert.Equal(t, "!t *e", (*rootNode).String())

		// A filled pointer to the node interface takes the tag in place.
		var heldNode ast.Node = ast.Null(nil)

		nodePointer := &heldNode
		require.NoError(t, root.DecodeInto(t.Context(), &nodePointer))
		assert.Same(t, &heldNode, nodePointer)
		require.IsType(t, &ast.TagNode{}, heldNode)

		// A tag on the alias of the document applies to a scalar.
		tagged := yamltest.FirstDocument(t, "v: !!str *e\n",
			yamltest.References(refs), niceyaml.WithAliasLimit(false))

		_, err = tagged.Decode[map[string]int](t.Context())
		require.ErrorIs(t, err, niceyaml.ErrDecode)
		require.ErrorContains(t, err, "expected integer, got string")

		taggedStructs, err := tagged.Decode[map[string]inner](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]inner{"v": {}}, taggedStructs)
	})

	t.Run("anchor on a tagged alias of its name without the limit", func(t *testing.T) {
		t.Parallel()

		// The anchor e holds the alias *e under a tag. A decode into any
		// or into a scalar reads the tag of the null, and a map, a struct,
		// or a pointer to one takes the alias as null.
		const refs = "e: &e !!str *e\n"

		doc := yamltest.FirstDocument(t, "v: *e\n",
			yamltest.References(refs), niceyaml.WithAliasLimit(false))

		got, err := doc.Decode[map[string]any](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"v": ""}, got)

		_, err = doc.Decode[map[string]int](t.Context())
		require.ErrorIs(t, err, niceyaml.ErrDecode)
		require.ErrorContains(t, err, "expected integer, got string")

		_, err = doc.Decode[map[string]*int](t.Context())
		require.ErrorIs(t, err, niceyaml.ErrDecode)
		require.ErrorContains(t, err, "expected integer, got string")

		type inner struct {
			A int `yaml:"a"`
		}

		maps, err := doc.Decode[map[string]map[string]int](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]map[string]int{"v": nil}, maps)

		structs, err := doc.Decode[map[string]inner](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]inner{"v": {}}, structs)

		pointers, err := doc.Decode[map[string]*inner](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]*inner{"v": nil}, pointers)

		root := yamltest.FirstDocument(t, "*e\n",
			yamltest.References(refs), niceyaml.WithAliasLimit(false))

		rootPointer, err := root.Decode[*inner](t.Context())
		require.NoError(t, err)
		assert.Nil(t, rootPointer)

		// A pointer to a scalar at the root reads the tag too.
		_, err = root.Decode[*int](t.Context())
		require.ErrorIs(t, err, niceyaml.ErrDecode)
		require.ErrorContains(t, err, "expected integer, got string")

		rootString, err := root.Decode[*string](t.Context())
		require.NoError(t, err)
		require.NotNil(t, rootString)
		assert.Empty(t, *rootString)

		// The decode fills the string that a filled pointer points to.
		heldString := "keep"
		stringPointer := &heldString
		require.NoError(t, root.DecodeInto(t.Context(), &stringPointer))
		assert.Same(t, &heldString, stringPointer)
		assert.Empty(t, heldString)
	})

	t.Run("anchor on an alias of its name under a tag that keeps the null without the limit", func(t *testing.T) {
		t.Parallel()

		// A local tag or "!!null" on the way to the alias keeps the null.
		// So an integer and a pointer to a scalar read the alias as null,
		// as they do when the anchor sits in the document.
		tcs := map[string]struct {
			refs  string
			input string
		}{
			"local tag": {
				refs:  "e: &e !t *e\n",
				input: "v: *e\n",
			},
			"local tag on the next line": {
				refs:  "e: &e\n  !t *e\n",
				input: "v: *e\n",
			},
			"null tag": {
				refs:  "e: &e !!null *e\n",
				input: "v: *e\n",
			},
			"local tag on the alias of the document over a null tag": {
				refs:  "e: &e !!null *e\n",
				input: "v: !t *e\n",
			},
			"anchors on aliases of each other": {
				refs:  "x: &x !t *y\ny: &y !t *x\n",
				input: "v: *x\n",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocument(t, tc.input,
					yamltest.References(tc.refs), niceyaml.WithAliasLimit(false))

				ints, err := doc.Decode[map[string]int](t.Context())
				require.NoError(t, err)
				assert.Equal(t, map[string]int{"v": 0}, ints)

				uints, err := doc.Decode[map[string]uint](t.Context())
				require.NoError(t, err)
				assert.Equal(t, map[string]uint{"v": 0}, uints)

				intPointers, err := doc.Decode[map[string]*int](t.Context())
				require.NoError(t, err)
				assert.Equal(t, map[string]*int{"v": nil}, intPointers)

				stringPointers, err := doc.Decode[map[string]*string](t.Context())
				require.NoError(t, err)
				assert.Equal(t, map[string]*string{"v": nil}, stringPointers)

				boolPointers, err := doc.Decode[map[string]*bool](t.Context())
				require.NoError(t, err)
				assert.Equal(t, map[string]*bool{"v": nil}, boolPointers)

				floatPointers, err := doc.Decode[map[string]*float64](t.Context())
				require.NoError(t, err)
				assert.Equal(t, map[string]*float64{"v": nil}, floatPointers)
			})
		}

		// A converting tag on the alias of the document still applies,
		// though the local tag of the anchor follows it on the walk.
		converted := yamltest.FirstDocument(t, "v: !!str *e\n",
			yamltest.References("e: &e !t *e\n"), niceyaml.WithAliasLimit(false))

		convertedPointers, err := converted.Decode[map[string]*string](t.Context())
		require.NoError(t, err)
		require.NotNil(t, convertedPointers["v"])
		assert.Empty(t, *convertedPointers["v"])

		// The alias at the root of a document reads as null too.
		root := yamltest.FirstDocument(t, "*e\n",
			yamltest.References("e: &e !t *e\n"), niceyaml.WithAliasLimit(false))

		rootInt, err := root.Decode[int](t.Context())
		require.NoError(t, err)
		assert.Zero(t, rootInt)

		rootPointer, err := root.Decode[*int](t.Context())
		require.NoError(t, err)
		assert.Nil(t, rootPointer)
	})

	t.Run("time at an anchor on a tagged alias of its name without the limit", func(t *testing.T) {
		t.Parallel()

		// A time and a duration read the alias as null, as an integer
		// does. The decode leaves them at their zero value, and a pointer
		// to either reads nil, as when the anchor sits in the document.
		tcs := map[string]struct {
			refs  string
			input string
		}{
			"local tag": {
				refs:  "e: &e !t *e\n",
				input: "v: *e\n",
			},
			"local tag on the next line": {
				refs:  "e: &e\n  !t *e\n",
				input: "v: *e\n",
			},
			"null tag": {
				refs:  "e: &e !!null *e\n",
				input: "v: *e\n",
			},
			"anchors on aliases of each other": {
				refs:  "x: &x !t *y\ny: &y !t *x\n",
				input: "v: *x\n",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocument(t, tc.input,
					yamltest.References(tc.refs), niceyaml.WithAliasLimit(false))

				times, err := doc.Decode[map[string]time.Time](t.Context())
				require.NoError(t, err)
				assert.Equal(t, map[string]time.Time{"v": {}}, times)

				durations, err := doc.Decode[map[string]time.Duration](t.Context())
				require.NoError(t, err)
				assert.Equal(t, map[string]time.Duration{"v": 0}, durations)

				timePointers, err := doc.Decode[map[string]*time.Time](t.Context())
				require.NoError(t, err)
				assert.Equal(t, map[string]*time.Time{"v": nil}, timePointers)

				durationPointers, err := doc.Decode[map[string]*time.Duration](t.Context())
				require.NoError(t, err)
				assert.Equal(t, map[string]*time.Duration{"v": nil}, durationPointers)
			})
		}

		// A "!!timestamp" tag refuses the null, as it does when the anchor
		// sits in the document.
		timestamp := yamltest.FirstDocument(t, "v: *e\n",
			yamltest.References("e: &e !!timestamp *e\n"), niceyaml.WithAliasLimit(false))

		_, err := timestamp.Decode[map[string]*time.Time](t.Context())
		require.ErrorIs(t, err, niceyaml.ErrDecode)
		require.ErrorContains(t, err, "1:4: $.v: expected timestamp, got null")

		// Under "!!str", a time reads the alias as null, as a struct does,
		// and a duration reads the tag, as an integer does. One file reads
		// the anchor the same way.
		str := yamltest.FirstDocument(t, "v: *e\n",
			yamltest.References("e: &e !!str *e\n"), niceyaml.WithAliasLimit(false))

		strTimes, err := str.Decode[map[string]time.Time](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]time.Time{"v": {}}, strTimes)

		strTimePointers, err := str.Decode[map[string]*time.Time](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]*time.Time{"v": nil}, strTimePointers)

		_, err = str.Decode[map[string]time.Duration](t.Context())
		require.ErrorIs(t, err, niceyaml.ErrDecode)
		require.ErrorContains(t, err, `1:4: $.v: time: invalid duration ""`)

		// The alias at the root of a document reads as null too.
		root := yamltest.FirstDocument(t, "*e\n",
			yamltest.References("e: &e !t *e\n"), niceyaml.WithAliasLimit(false))

		rootTime, err := root.Decode[time.Time](t.Context())
		require.NoError(t, err)
		assert.Zero(t, rootTime)

		rootDuration, err := root.Decode[time.Duration](t.Context())
		require.NoError(t, err)
		assert.Zero(t, rootDuration)

		rootTimePointer, err := root.Decode[*time.Time](t.Context())
		require.NoError(t, err)
		assert.Nil(t, rootTimePointer)

		rootDurationPointer, err := root.Decode[*time.Duration](t.Context())
		require.NoError(t, err)
		assert.Nil(t, rootDurationPointer)

		// The anchor e holds a tag over the alias, so the root reads as a
		// tagged null, and DecodeInto keeps a filled pointer.
		filled := new(time.Unix(5, 0))
		require.NoError(t, root.DecodeInto(t.Context(), &filled))
		assert.Equal(t, new(time.Unix(5, 0)), filled)

		// The alias limit stops the root before the decode reads it.
		limited := yamltest.FirstDocument(t, "*e\n",
			yamltest.References("e: &e !t *e\n"))

		_, err = limited.Decode[time.Time](t.Context())
		require.ErrorContains(t, err, "1:1: aliases expand the document past the alias limit")
	})

	t.Run("anchors on tagged aliases of each other without the limit", func(t *testing.T) {
		t.Parallel()

		// The anchors x and y each hold the alias of the other under a
		// tag. The read of x reads y, and the alias *x inside y reads as
		// null.
		const refs = "x: &x !t *y\ny: &y !t *x\n"

		doc := yamltest.FirstDocument(t, "v: *x\n",
			yamltest.References(refs), niceyaml.WithAliasLimit(false))

		got, err := doc.Decode[map[string]map[string]int](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]map[string]int{"v": nil}, got)

		type inner struct {
			A int `yaml:"a"`
		}

		structs, err := doc.Decode[map[string]inner](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]inner{"v": {}}, structs)

		pointers, err := doc.Decode[map[string]*inner](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]*inner{"v": nil}, pointers)

		pointerField, err := doc.Decode[struct {
			V *inner `yaml:"v"`
		}](t.Context())
		require.NoError(t, err)
		assert.Nil(t, pointerField.V)

		root := yamltest.FirstDocument(t, "*x\n",
			yamltest.References(refs), niceyaml.WithAliasLimit(false))

		rootPointer, err := root.Decode[*inner](t.Context())
		require.NoError(t, err)
		assert.Nil(t, rootPointer)

		merged := yamltest.FirstDocument(t, "v: {<<: *x}\n",
			yamltest.References(refs), niceyaml.WithAliasLimit(false))

		_, err = merged.Decode[map[string]map[string]int](t.Context())
		require.ErrorIs(t, err, niceyaml.ErrDecode)
		assert.ErrorContains(t, err, "merge key loops back to anchor x")
	})

	t.Run("loop of more names without the limit", func(t *testing.T) {
		t.Parallel()

		// A decode into any takes an alias as null where it is still
		// reading the anchor of the alias, so it ends at each loop.
		const (
			apart  = "x: &x [*y]\ny: &y [*x]\n"
			nested = "a: &a {b: &b {k: *a}, c: *b}\n"
		)

		tcs := map[string]struct {
			want  any
			refs  string
			input string
		}{
			"anchors apart": {
				refs:  apart,
				input: "v: *x\n",
				want:  map[string]any{"v": []any{[]any{nil}}},
			},
			"anchor inside another read at the outer": {
				refs:  nested,
				input: "v: *a\n",
				want: map[string]any{"v": map[string]any{
					"b": map[string]any{"k": nil},
					"c": map[string]any{"k": nil},
				}},
			},
			"anchor inside another read at the inner": {
				refs:  nested,
				input: "v: *b\n",
				want: map[string]any{"v": map[string]any{
					"k": map[string]any{
						"b": map[string]any{"k": nil},
						"c": nil,
					},
				}},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				doc := yamltest.FirstDocument(t, tc.input,
					yamltest.References(tc.refs), niceyaml.WithAliasLimit(false))

				got, err := doc.Decode[any](t.Context())
				require.NoError(t, err)
				assert.Equal(t, tc.want, got)
			})
		}
	})

	t.Run("the same anchor inside the document", func(t *testing.T) {
		t.Parallel()

		// One file reads an alias inside the anchor of its name as null,
		// so its decode ends.
		doc := yamltest.FirstDocument(t, loop+"v: *m\n")

		got, err := doc.Decode[tree](t.Context())
		require.NoError(t, err)
		assert.Equal(t, tree{
			"m": {"k": nil, "j": nil},
			"v": {"k": nil, "j": nil},
		}, got)
	})
}

func TestSource_Documents(t *testing.T) {
	t.Parallel()

	source := niceyaml.NewSourceFromString(stringtest.Input(`
		---
		a: 1
		---
		b: 2
	`), niceyaml.WithFilePath("two.yaml"))

	// The file does not hold an empty document, so both methods return its
	// two documents.
	tcs := map[string]struct {
		docs func() []*niceyaml.Node
	}{
		"Documents":    {docs: source.Documents},
		"AllDocuments": {docs: source.AllDocuments},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			docs := tc.docs()
			require.Len(t, docs, 2)

			second := docs[1]
			assert.Equal(t, 1, second.DocumentIndex())
			assert.Equal(t, "two.yaml", second.FilePath())
			assert.Same(t, source, second.Source())
			assert.NotNil(t, second.Tokens())

			// Every call hands out the same root Node for an index, in a
			// slice of its own.
			again := tc.docs()
			assert.Same(t, second, again[1])

			again[1] = nil

			assert.Same(t, second, tc.docs()[1])
		})
	}
}

func TestSource_Document(t *testing.T) {
	t.Parallel()

	t.Run("rejects several documents", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			input string
			want  string
		}{
			"at the second header": {
				input: stringtest.JoinLF("a: 1", "---", "b: 2"),
				want:  "2:1: multiple documents in source: 2 documents",
			},
			// A "..." marker ends the first document, so the second has no
			// header, and the error points at its first token instead.
			"at a second document without a header": {
				input: stringtest.JoinLF("a: 1", "...", "b: 2"),
				want:  "3:1: multiple documents in source: 2 documents",
			},
			// The empty document between the two does not count, and the
			// error points at the header of the second document with
			// content.
			"past an empty one between them": {
				input: stringtest.JoinLF("a: 1", "---", "---", "b: 2"),
				want:  "3:1: multiple documents in source: 2 documents",
			},
			// The comments after a "..." marker fold into the document
			// below them as its preamble, and the error points past them
			// at the first token of its content.
			"past the comments above the second": {
				input: stringtest.JoinLF("a: 1", "...", "# tail", "b: 2"),
				want:  "4:1: multiple documents in source: 2 documents",
			},
			"below a comment block": {
				input: stringtest.JoinLF(
					"# Copyright notice.",
					"---",
					"a: 1",
					"---",
					"b: 2",
				),
				want: "4:1: multiple documents in source: 2 documents",
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				source := niceyaml.NewSourceFromString(tc.input)

				_, err := source.Document()
				require.ErrorIs(t, err, niceyaml.ErrMultipleDocuments)
				require.EqualError(t, err, tc.want)
				assert.Same(t, source, yamltest.RequireSourceError(t, err).Source())
			})
		}
	})

	t.Run("returns the one document Documents lists", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			input string
			// The index in the file of the document Document returns, and
			// the value it decodes to.
			index int
			want  map[string]int
		}{
			"single document": {
				input: "a: 1",
				want:  map[string]int{"a": 1},
			},
			"trailing header": {
				input: stringtest.LinesLF("b: 2", "---"),
				want:  map[string]int{"b": 2},
			},
			"comment below a trailing header": {
				input: stringtest.LinesLF("b: 2", "---", "# Source: t.yaml"),
				want:  map[string]int{"b": 2},
			},
			// The first header holds an empty document, so the second
			// header starts another one.
			"header that follows another": {
				input: stringtest.LinesLF("---", "---", "b: 2"),
				index: 1,
				want:  map[string]int{"b": 2},
			},
			"empty documents on both sides": {
				input: stringtest.LinesLF(
					"--- # head",
					"---",
					"b: 2",
					"---",
					"---",
				),
				index: 1,
				want:  map[string]int{"b": 2},
			},
			"comment block above the first header": {
				input: stringtest.JoinLF("# Copyright notice.", "---", "a: 1"),
				want:  map[string]int{"a": 1},
			},
			"directive above the first header": {
				input: stringtest.JoinLF("%YAML 1.2", "---", "a: 1"),
				want:  map[string]int{"a": 1},
			},
			// A file of empty documents alone reads as an empty file does.
			"empty file":                         {input: ""},
			"several empty documents":            {input: stringtest.JoinLF("---", "# a", "---", "# b")},
			"comments on both sides of a header": {input: stringtest.JoinLF("# a", "---", "# b")},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				source := niceyaml.NewSourceFromString(tc.input)

				doc := yamltest.Document(t, source)
				assert.Equal(t, tc.index, doc.DocumentIndex())
				assert.Same(t, source.AllDocuments()[tc.index], doc)
				assert.Equal(t, tc.want == nil, doc.IsEmpty())
				assert.Same(t, yamltest.Documents(t, source, 1)[0], doc)

				got, err := source.Decode[map[string]int](t.Context())
				require.NoError(t, err)
				assert.Equal(t, tc.want, got)
			})
		}
	})

	t.Run("returns the empty document of a stream of markers alone", func(t *testing.T) {
		t.Parallel()

		// The parser does not find a document in a stream of "..." markers
		// alone. The Source gives it one empty document, as it gives an
		// empty file. The markers and any comment on their lines are the
		// preamble of that document.
		tcs := map[string]struct {
			input string
			lines int
		}{
			"lone marker": {
				input: "...\n",
				lines: 1,
			},
			"marker without a line break": {
				input: "...",
				lines: 1,
			},
			"marker with comment": {
				input: "... # license\n",
				lines: 1,
			},
			"two markers": {
				input: "...\n...\n",
				lines: 2,
			},
			"blank lines above a marker": {
				input: "\n\n...\n",
				lines: 3,
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				source := niceyaml.NewSourceFromString(tc.input)

				doc := yamltest.Document(t, source)
				assert.Same(t, yamltest.Documents(t, source, 1)[0], doc)

				file, err := source.File()
				require.NoError(t, err)
				require.Len(t, file.Docs, 1)
				assert.Same(t, file.Docs[0], doc.DocumentAST())

				assert.Nil(t, doc.AST())
				assert.Equal(t, source.Tokens(), doc.Tokens())
				assert.Equal(t, doc.Tokens(), doc.Preamble())
				assert.Equal(t, position.NewSpan(0, tc.lines), doc.Span())

				got, err := source.Decode[map[string]int](t.Context())
				require.NoError(t, err)
				assert.Nil(t, got)
			})
		}
	})
}

func TestWithByteLimit(t *testing.T) {
	t.Parallel()

	text := "name: " + strings.Repeat("x", 2000) + "\n"

	t.Run("a text past the limit keeps its lines and fails its document", func(t *testing.T) {
		t.Parallel()

		opts := []niceyaml.SourceOption{niceyaml.WithName("big.yaml"), niceyaml.WithByteLimit(1024)}

		tcs := map[string]struct {
			source *niceyaml.Source
		}{
			"string": {source: niceyaml.NewSourceFromString(text, opts...)},
			"bytes":  {source: niceyaml.NewSourceFromBytes([]byte(text), opts...)},
			"text of another source": {
				source: niceyaml.NewSourceFromString("name: x\n", opts...).WithText(text),
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				source := tc.source

				assert.Equal(t, text, source.Text())
				assert.Equal(t, strings.TrimSuffix(text, "\n"), source.Lines().Content())
				assert.Equal(t, 1024, source.ByteLimit())

				_, err := source.Document()
				require.ErrorIs(t, err, niceyaml.ErrLimit)
				assert.Equal(t, "big.yaml: file is larger than 1 KiB", err.Error())
				assert.True(t, niceyaml.IsInvalid(err))

				_, fileErr := source.File()
				assert.Same(t, err, fileErr)

				doc := yamltest.Documents(t, source, 1)[0]
				require.ErrorIs(t, doc.Err(), niceyaml.ErrLimit)
				require.NotErrorIs(t, doc.Err(), niceyaml.ErrSyntax)
				assert.Nil(t, doc.AST())
				assert.Equal(t, position.NewSpan(0, 1), doc.Span())
				assert.Equal(t, source.Tokens(), doc.Tokens())

				_, err = source.Decode[map[string]any](t.Context())
				require.ErrorIs(t, err, niceyaml.ErrLimit)
			})
		}
	})

	t.Run("texts past the limit diff by their lines", func(t *testing.T) {
		t.Parallel()

		before := niceyaml.NewSourceFromString(text+"port: 80\n", niceyaml.WithByteLimit(1024))
		after := niceyaml.NewSourceFromString(text+"port: 81\n", niceyaml.WithByteLimit(1024))

		result := yamltest.DiffLines(t, before.Lines(), after.Lines())

		assert.Len(t, result.Changes(), 1)
		assert.Equal(t, diff.Stats{Added: 1, Removed: 1}, result.Stats())
	})

	t.Run("a text of several documents past the limit fails as one document", func(t *testing.T) {
		t.Parallel()

		source := niceyaml.NewSourceFromString(
			stringtest.LinesLF("# first", "a: "+strings.Repeat("x", 600), "---", "b: "+strings.Repeat("y", 600), "---"),
			niceyaml.WithName("big.yaml"), niceyaml.WithByteLimit(1024),
		)

		_, fileErr := source.File()
		require.ErrorIs(t, fileErr, niceyaml.ErrLimit)
		assert.Equal(t, "big.yaml: file is larger than 1 KiB", fileErr.Error())

		doc := yamltest.AllDocuments(t, source, 1)[0]
		assert.Same(t, fileErr, doc.Err())
		assert.Equal(t, position.NewSpan(0, source.Lines().Len()), doc.Span())
		assert.Equal(t, source.Tokens(), doc.Tokens())
		assert.Same(t, doc, yamltest.BoundDocument(t, yamltest.RequireSourceError(t, fileErr)))

		at, ok := source.DocumentAt(position.New(3, 0))
		require.True(t, ok)
		assert.Same(t, doc, at)

		err := source.ValidateDocuments(t.Context(), niceyaml.NoValidator())
		assert.Same(t, fileErr, err)
	})

	t.Run("a text of exactly the limit parses", func(t *testing.T) {
		t.Parallel()

		yamltest.Document(t, niceyaml.NewSourceFromString(text, niceyaml.WithByteLimit(len(text))))
	})

	t.Run("NoLimit turns the check off", func(t *testing.T) {
		t.Parallel()

		yamltest.Document(t, niceyaml.NewSourceFromString(text, niceyaml.WithByteLimit(niceyaml.NoLimit)))
	})

	t.Run("a limit of zero or less keeps the default", func(t *testing.T) {
		t.Parallel()

		big := "name: " + strings.Repeat("x", niceyaml.DefaultByteLimit) + "\n"

		for _, n := range []int{0, -1} {
			_, err := niceyaml.NewSourceFromReader(strings.NewReader(big), niceyaml.WithByteLimit(n))
			require.ErrorIs(t, err, niceyaml.ErrLimit)
			assert.ErrorContains(t, err, "file is larger than 256 KiB")
		}
	})

	t.Run("a limit after WithoutLimits applies", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			source *niceyaml.Source
		}{
			"options": {
				source: niceyaml.NewSourceFromString(text, niceyaml.WithoutLimits(), niceyaml.WithByteLimit(1024)),
			},
			"text of a source without limits": {
				source: niceyaml.NewSourceFromString("name: x\n", niceyaml.WithoutLimits()).
					WithText(text, niceyaml.WithByteLimit(1024)),
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				assert.Equal(t, 1024, tc.source.ByteLimit())

				_, err := tc.source.Document()
				require.ErrorIs(t, err, niceyaml.ErrLimit)
			})
		}
	})

	t.Run("readers stop one byte past the limit", func(t *testing.T) {
		t.Parallel()

		path := yamltest.WriteFile(t, t.TempDir(), "big.yaml", text)
		fsys := yamltest.MapFS(map[string]string{"big.yaml": text})

		// Each error names the Source as the constructor or WithName names
		// it, as the error of a string past the limit does.
		tcs := map[string]struct {
			read func() (*niceyaml.Source, error)
			// The name of the Source that the error binds to.
			name string
		}{
			"file": {
				read: func() (*niceyaml.Source, error) {
					return niceyaml.NewSourceFromFile(path, niceyaml.WithByteLimit(1000))
				},
				name: path,
			},
			"file system": {
				read: func() (*niceyaml.Source, error) {
					return niceyaml.NewSourceFromFS(fsys, "big.yaml", niceyaml.WithByteLimit(1000))
				},
				name: "big.yaml",
			},
			"named file system": {
				read: func() (*niceyaml.Source, error) {
					return niceyaml.NewSourceFromFS(fsys, "big.yaml",
						niceyaml.WithByteLimit(1000), niceyaml.WithName("bundle.yaml"))
				},
				name: "bundle.yaml",
			},
			"named reader": {
				read: func() (*niceyaml.Source, error) {
					return niceyaml.NewSourceFromReader(strings.NewReader(text),
						niceyaml.WithByteLimit(1000), niceyaml.WithName("upload.yaml"))
				},
				name: "upload.yaml",
			},
			"reader": {
				read: func() (*niceyaml.Source, error) {
					return niceyaml.NewSourceFromReader(strings.NewReader(text), niceyaml.WithByteLimit(1000))
				},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				source, err := tc.read()
				require.ErrorIs(t, err, niceyaml.ErrLimit)
				assert.True(t, niceyaml.IsInvalid(err))
				assert.Nil(t, source)

				want := "file is larger than 1000 bytes"
				if tc.name != "" {
					want = tc.name + ": " + want
				}

				assert.Equal(t, want, err.Error())

				var bound *niceyaml.SourceError

				require.ErrorAs(t, err, &bound)
				assert.Equal(t, tc.name, bound.Source().Name())
			})
		}
	})

	t.Run("readers read the whole text with NoLimit", func(t *testing.T) {
		t.Parallel()

		path := yamltest.WriteFile(t, t.TempDir(), "big.yaml", text)
		fsys := yamltest.MapFS(map[string]string{"big.yaml": text})

		tcs := map[string]struct {
			read func(opt niceyaml.SourceOption) (*niceyaml.Source, error)
		}{
			"file": {read: func(opt niceyaml.SourceOption) (*niceyaml.Source, error) {
				return niceyaml.NewSourceFromFile(path, opt)
			}},
			"file system": {read: func(opt niceyaml.SourceOption) (*niceyaml.Source, error) {
				return niceyaml.NewSourceFromFS(fsys, "big.yaml", opt)
			}},
			"reader": {read: func(opt niceyaml.SourceOption) (*niceyaml.Source, error) {
				return niceyaml.NewSourceFromReader(strings.NewReader(text), opt)
			}},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				source, err := tc.read(niceyaml.WithByteLimit(niceyaml.NoLimit))
				require.NoError(t, err)
				assert.Equal(t, text, source.Text())
			})
		}
	})

	t.Run("the merged text of layers skips the limit", func(t *testing.T) {
		t.Parallel()

		half := "a: " + strings.Repeat("x", 700) + "\n"
		other := "b: " + strings.Repeat("y", 700) + "\n"

		merged := yamltest.Layers(t,
			niceyaml.NewSourceFromString(half, niceyaml.WithByteLimit(1024)),
			niceyaml.NewSourceFromString(other, niceyaml.WithByteLimit(1024)),
		)

		yamltest.Document(t, merged)
	})

	t.Run("a reference past the limit fails every decode", func(t *testing.T) {
		t.Parallel()

		ref := niceyaml.NewSourceFromString("base: &base {port: 1}\n"+strings.Repeat("#\n", 600),
			niceyaml.WithByteLimit(1024))
		source := niceyaml.NewSourceFromString("server: *base\n", niceyaml.WithReferences(ref))

		_, err := source.Decode[map[string]any](t.Context())
		require.ErrorIs(t, err, niceyaml.ErrLimit)
	})
}

func TestWithDocumentByteLimit(t *testing.T) {
	t.Parallel()

	// The large document holds more than 1 KiB, and each other document
	// holds a few bytes.
	large := "name: " + strings.Repeat("x", 2000) + "\n"

	tcs := map[string]struct {
		input string
		// The message of the error of the document at index bad, or none.
		want string
		opts []niceyaml.SourceOption
		bad  int
	}{
		"a document past a limit": {
			input: large,
			opts:  []niceyaml.SourceOption{niceyaml.WithDocumentByteLimit(1024)},
			want:  "big.yaml:1:1: document is larger than 1 KiB",
		},
		"a document after a header past a limit": {
			input: "a: 1\n---\n" + large,
			opts:  []niceyaml.SourceOption{niceyaml.WithDocumentByteLimit(1024)},
			want:  "big.yaml:2:1: document is larger than 1 KiB",
			bad:   1,
		},
		"a document binds past its comments": {
			input: "# note\n" + large,
			opts:  []niceyaml.SourceOption{niceyaml.WithDocumentByteLimit(1024)},
			want:  "big.yaml:2:1: document is larger than 1 KiB",
		},
		"a document of comments past a limit": {
			input: "# " + strings.Repeat("x", 2000) + "\n",
			opts:  []niceyaml.SourceOption{niceyaml.WithDocumentByteLimit(1024)},
			want:  "big.yaml:1:1: document is larger than 1 KiB",
		},
		"a document past the default": {
			input: "name: " + strings.Repeat("x", niceyaml.DefaultDocumentByteLimit) + "\n",
			opts:  []niceyaml.SourceOption{niceyaml.WithByteLimit(niceyaml.NoLimit)},
			want:  "big.yaml:1:1: document is larger than 256 KiB",
		},
		"a document of exactly the limit": {
			input: large,
			opts:  []niceyaml.SourceOption{niceyaml.WithDocumentByteLimit(len(large))},
		},
		"a tagged document of exactly both limits": {
			// The line ending after the tag counts once.
			input: "a: !!str\n  x\n",
			opts: []niceyaml.SourceOption{
				niceyaml.WithByteLimit(len("a: !!str\n  x\n")),
				niceyaml.WithDocumentByteLimit(len("a: !!str\n  x\n")),
			},
		},
		"a tagged document past a limit": {
			input: "a: !!str\n  x\n",
			opts:  []niceyaml.SourceOption{niceyaml.WithDocumentByteLimit(len("a: !!str\n  x\n") - 1)},
			want:  "big.yaml:1:1: document is larger than 12 bytes",
		},
		"comments below a marker count in the next document": {
			input: "a: 1\n...\n# " + strings.Repeat("x", 2000) + "\nb: 2\n",
			opts:  []niceyaml.SourceOption{niceyaml.WithDocumentByteLimit(1024)},
			want:  "big.yaml:4:1: document is larger than 1 KiB",
			bad:   1,
		},
		"documents that each fit a limit": {
			input: large + "---\n" + large,
			opts:  []niceyaml.SourceOption{niceyaml.WithDocumentByteLimit(len(large) + 4)},
		},
		"an anchor without a value before a header counts alone": {
			input: "a: &x\n---\nb: 1\n",
			opts:  []niceyaml.SourceOption{niceyaml.WithDocumentByteLimit(10)},
		},
		"NoLimit turns the check off": {
			input: large,
			opts:  []niceyaml.SourceOption{niceyaml.WithDocumentByteLimit(niceyaml.NoLimit)},
		},
		"a limit of zero keeps an earlier limit": {
			input: large,
			opts: []niceyaml.SourceOption{
				niceyaml.WithDocumentByteLimit(1024),
				niceyaml.WithDocumentByteLimit(0),
			},
			want: "big.yaml:1:1: document is larger than 1 KiB",
		},
		"a negative limit keeps an earlier limit": {
			input: large,
			opts: []niceyaml.SourceOption{
				niceyaml.WithDocumentByteLimit(1024),
				niceyaml.WithDocumentByteLimit(-1),
			},
			want: "big.yaml:1:1: document is larger than 1 KiB",
		},
		"WithoutLimits turns the check off": {
			input: large,
			opts:  []niceyaml.SourceOption{niceyaml.WithDocumentByteLimit(1024), niceyaml.WithoutLimits()},
		},
		"a limit after WithoutLimits": {
			input: large,
			opts:  []niceyaml.SourceOption{niceyaml.WithoutLimits(), niceyaml.WithDocumentByteLimit(1024)},
			want:  "big.yaml:1:1: document is larger than 1 KiB",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			opts := append([]niceyaml.SourceOption{niceyaml.WithName("big.yaml")}, tc.opts...)
			source := niceyaml.NewSourceFromString(tc.input, opts...)

			_, err := source.File()
			if tc.want == "" {
				require.NoError(t, err)

				return
			}

			require.ErrorIs(t, err, niceyaml.ErrLimit)
			require.NotErrorIs(t, err, niceyaml.ErrSyntax)
			assert.Equal(t, tc.want, err.Error())
			assert.True(t, niceyaml.IsInvalid(err))

			doc := source.AllDocuments()[tc.bad]
			assert.Same(t, err, doc.Err())
			assert.Nil(t, doc.AST())
		})
	}

	t.Run("the other documents still parse", func(t *testing.T) {
		t.Parallel()

		source := niceyaml.NewSourceFromString("a: 1\n---\n"+large+"---\nb: 2\n",
			niceyaml.WithDocumentByteLimit(1024))

		docs := yamltest.Documents(t, source, 3)
		require.NoError(t, docs[0].Err())
		require.ErrorIs(t, docs[1].Err(), niceyaml.ErrLimit)
		require.NoError(t, docs[2].Err())

		got, err := docs[2].Decode[map[string]int](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]int{"b": 2}, got)
	})

	t.Run("a raised byte limit reads a stream of documents that each fit", func(t *testing.T) {
		t.Parallel()

		// The stream holds more than the default byte limit, and each
		// document but the last holds less than the default document byte
		// limit. A raised byte limit thus reads it whole, and the one
		// document past the document byte limit fails alone.
		item := "a: " + strings.Repeat("x", 64<<10) + "\n"
		stream := strings.Repeat(item+"---\n", 5) + "big: " + strings.Repeat("y", niceyaml.DefaultDocumentByteLimit)
		require.Greater(t, len(stream), niceyaml.DefaultByteLimit)

		_, err := niceyaml.NewSourceFromReader(strings.NewReader(stream), niceyaml.WithName("stream.yaml"))
		require.ErrorIs(t, err, niceyaml.ErrLimit)
		assert.Equal(t, "stream.yaml: file is larger than 256 KiB", err.Error())

		source, err := niceyaml.NewSourceFromReader(strings.NewReader(stream),
			niceyaml.WithName("stream.yaml"), niceyaml.WithByteLimit(4<<20))
		require.NoError(t, err)

		docs := yamltest.Documents(t, source, 6)
		for _, doc := range docs[:5] {
			require.NoError(t, doc.Err())
		}

		require.ErrorIs(t, docs[5].Err(), niceyaml.ErrLimit)
		assert.Equal(t, "stream.yaml:10:1: document is larger than 256 KiB", docs[5].Err().Error())
	})

	t.Run("the byte limit does not bound the aliases", func(t *testing.T) {
		t.Parallel()

		// The two aliases write 1200 bytes of text, past a byte limit of 1
		// KiB, and the text holds less.
		text := "a: &a " + strings.Repeat("x", 600) + "\nb: [*a]\nc: [*a]\n"

		got, err := niceyaml.NewSourceFromString(text, niceyaml.WithByteLimit(1024)).
			Decode[map[string]rawText](t.Context())
		require.NoError(t, err)
		assert.Len(t, got, 3)

		_, err = niceyaml.NewSourceFromString(text, niceyaml.WithDocumentByteLimit(1024)).
			Decode[map[string]rawText](t.Context())
		require.ErrorIs(t, err, niceyaml.ErrLimit)
		assert.Equal(t, "3:5: aliases repeat more than 1 KiB of text", err.Error())
	})

	t.Run("a reference past the limit fails every decode", func(t *testing.T) {
		t.Parallel()

		ref := niceyaml.NewSourceFromString("base: &base {port: 1}\n"+strings.Repeat("#\n", 600),
			niceyaml.WithName("ref.yaml"), niceyaml.WithDocumentByteLimit(1024))
		source := niceyaml.NewSourceFromString("server: *base\n", niceyaml.WithReferences(ref))

		_, err := source.Decode[map[string]any](t.Context())
		require.ErrorIs(t, err, niceyaml.ErrLimit)
		assert.Equal(t, "ref.yaml:1:1: document is larger than 1 KiB", err.Error())
	})
}

func TestSource_DocumentByteLimit(t *testing.T) {
	t.Parallel()

	var nilSource *niceyaml.Source

	tcs := map[string]struct {
		source *niceyaml.Source
		want   int
	}{
		"default": {source: niceyaml.NewSourceFromString("a: 1\n"), want: niceyaml.DefaultDocumentByteLimit},
		"set": {
			source: niceyaml.NewSourceFromString("a: 1\n", niceyaml.WithDocumentByteLimit(10)),
			want:   10,
		},
		"off": {
			source: niceyaml.NewSourceFromString("a: 1\n", niceyaml.WithDocumentByteLimit(niceyaml.NoLimit)),
			want:   niceyaml.NoLimit,
		},
		"zero keeps the default": {
			source: niceyaml.NewSourceFromString("a: 1\n", niceyaml.WithDocumentByteLimit(0)),
			want:   niceyaml.DefaultDocumentByteLimit,
		},
		"the byte limit leaves it": {
			source: niceyaml.NewSourceFromString("a: 1\n", niceyaml.WithByteLimit(10)),
			want:   niceyaml.DefaultDocumentByteLimit,
		},
		"WithoutLimits": {
			source: niceyaml.NewSourceFromString("a: 1\n",
				niceyaml.WithDocumentByteLimit(10), niceyaml.WithoutLimits()),
			want: niceyaml.NoLimit,
		},
		"text of another source": {
			source: niceyaml.NewSourceFromString("a: 1\n", niceyaml.WithDocumentByteLimit(10)).WithText("b: 2\n"),
			want:   10,
		},
		"zero value": {source: &niceyaml.Source{}, want: niceyaml.DefaultDocumentByteLimit},
		"nil":        {source: nilSource, want: niceyaml.NoLimit},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, tc.source.DocumentByteLimit())
		})
	}

	t.Run("layers", func(t *testing.T) {
		t.Parallel()

		merged := yamltest.Layers(
			t,
			yamltest.Document(t, niceyaml.NewSourceFromString("a: 1\n", niceyaml.WithDocumentByteLimit(10))),
		)

		assert.Equal(t, niceyaml.NoLimit, merged.DocumentByteLimit())
	})
}

func TestWithDepthLimit(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		input string
		// The message of the error of the first document, or none.
		want string
		opts []niceyaml.SourceOption
	}{
		"flow brackets past the default": {
			input: "a: " + strings.Repeat("[", 101) + strings.Repeat("]", 101) + "\n",
			want:  "deep.yaml:1:103: document nests more than 100 levels",
		},
		"block mappings past a limit": {
			input: stringtest.Input(`
				a:
				  b:
				    c:
				      d: 1
			`),
			opts: []niceyaml.SourceOption{niceyaml.WithDepthLimit(3)},
			want: "deep.yaml:4:7: document nests more than 3 levels",
		},
		"a sequence in the column of its key opens a level": {
			input: stringtest.Input(`
				a:
				- b:
				  - 1
			`),
			opts: []niceyaml.SourceOption{niceyaml.WithDepthLimit(3)},
			want: "deep.yaml:3:3: document nests more than 3 levels",
		},
		"block mappings within a limit": {
			input: stringtest.LinesLF(
				"a:",
				"  b:",
				"    c: 1",
			),
			opts: []niceyaml.SourceOption{niceyaml.WithDepthLimit(3)},
		},
		"an alias opens no level": {
			input: stringtest.LinesLF("a: &a [[1]]", "b: [*a, *a]"),
			opts:  []niceyaml.SourceOption{niceyaml.WithDepthLimit(3)},
		},
		"a key after an anchor joins its mapping": {
			input: stringtest.LinesLF("a: 1", "&x b: 2"),
			opts:  []niceyaml.SourceOption{niceyaml.WithDepthLimit(1)},
		},
		"a key after an anchor and a tag joins its mapping": {
			input: stringtest.LinesLF("a: 1", "&x !t b: 2", "!t &y c: 3"),
			opts:  []niceyaml.SourceOption{niceyaml.WithDepthLimit(1)},
		},
		"an empty key with a tag and an anchor joins its mapping": {
			input: stringtest.LinesLF("a: 1", "!t &x : 2"),
			opts:  []niceyaml.SourceOption{niceyaml.WithDepthLimit(1)},
		},
		"an empty key after a dash opens a level": {
			input: "- : 1\n",
			opts:  []niceyaml.SourceOption{niceyaml.WithDepthLimit(1)},
			want:  "deep.yaml:1:3: document nests more than 1 levels",
		},
		"an empty key after a question mark opens a level": {
			input: "? : 1\n",
			opts:  []niceyaml.SourceOption{niceyaml.WithDepthLimit(1)},
			want:  "deep.yaml:1:3: document nests more than 1 levels",
		},
		"an empty key after the colon of an explicit key opens a level": {
			input: stringtest.LinesLF("? a", ": : 1"),
			opts:  []niceyaml.SourceOption{niceyaml.WithDepthLimit(1)},
			want:  "deep.yaml:2:3: document nests more than 1 levels",
		},
		"an empty key after two dashes opens a level": {
			input: "- - : 1\n",
			opts:  []niceyaml.SourceOption{niceyaml.WithDepthLimit(2)},
			want:  "deep.yaml:1:5: document nests more than 2 levels",
		},
		"a sequence in the column of an empty key after a dash opens a level": {
			input: stringtest.LinesLF("- :", "  - 1"),
			opts:  []niceyaml.SourceOption{niceyaml.WithDepthLimit(2)},
			want:  "deep.yaml:2:3: document nests more than 2 levels",
		},
		"keys after an empty key in a sequence entry join its mapping": {
			input: stringtest.LinesLF("- : 1", "  a: 2", "- : 3"),
			opts:  []niceyaml.SourceOption{niceyaml.WithDepthLimit(2)},
		},
		"the value of an explicit empty mapping key joins the outer mapping": {
			input: stringtest.LinesLF("? : 1", ": 2"),
			opts:  []niceyaml.SourceOption{niceyaml.WithDepthLimit(2)},
		},
		"a key after an anchor in a sequence entry starts the mapping": {
			input: stringtest.LinesLF("- &x b: 1", "  c: 2"),
			opts:  []niceyaml.SourceOption{niceyaml.WithDepthLimit(1)},
			want:  "deep.yaml:1:3: document nests more than 1 levels",
		},
		"an alias key joins its mapping": {
			input: stringtest.LinesLF("x: &x k", "*x : 2"),
			opts:  []niceyaml.SourceOption{niceyaml.WithDepthLimit(1)},
		},
		"a sequence in the column of its flow collection key opens a level": {
			input: stringtest.LinesLF("a:", "  [b]:", "  - - 1"),
			opts:  []niceyaml.SourceOption{niceyaml.WithDepthLimit(3)},
			want:  "deep.yaml:3:5: document nests more than 3 levels",
		},
		"a flow collection key opens a level in its mapping": {
			input: "[a]: 1\n",
			opts:  []niceyaml.SourceOption{niceyaml.WithDepthLimit(1)},
			want:  "deep.yaml:1:1: document nests more than 1 levels",
		},
		"a flow collection inside a key past a limit": {
			input: "&x {a: {b: 1}}: 1\n",
			opts:  []niceyaml.SourceOption{niceyaml.WithDepthLimit(2)},
			want:  "deep.yaml:1:8: document nests more than 2 levels",
		},
		"a flow collection key ends the deeper mapping before it": {
			input: stringtest.LinesLF("a:", "  b: 1", "&x [c]: 2", "!t {d: 1}: 3"),
			opts:  []niceyaml.SourceOption{niceyaml.WithDepthLimit(2)},
		},
		"a flow collection key joins its mapping": {
			input: stringtest.LinesLF("a: 1", "[b, c]: {d: 1}", "&x [e]: {f: 1}"),
			opts:  []niceyaml.SourceOption{niceyaml.WithDepthLimit(2)},
		},
		"an explicit flow collection key opens one level in its mapping": {
			input: stringtest.LinesLF("? [a]", ": 1"),
			opts:  []niceyaml.SourceOption{niceyaml.WithDepthLimit(2)},
		},
		"a key does not start at an anchor on the line before it": {
			input: stringtest.LinesLF("a: &x", "  b:", "  - 1"),
			opts:  []niceyaml.SourceOption{niceyaml.WithDepthLimit(2)},
			want:  "deep.yaml:3:3: document nests more than 2 levels",
		},
		"a key does not start at a tag on the line before it": {
			input: stringtest.LinesLF("a: !t", "  b:", "  - 1"),
			opts:  []niceyaml.SourceOption{niceyaml.WithDepthLimit(2)},
			want:  "deep.yaml:3:3: document nests more than 2 levels",
		},
		"a closing bracket without a partner before a colon": {
			input: stringtest.LinesLF("]:", "  a: 1"),
			opts:  []niceyaml.SourceOption{niceyaml.WithDepthLimit(1)},
			want:  "deep.yaml:2:3: document nests more than 1 levels",
		},
		"NoLimit turns the check off": {
			input: "a: " + strings.Repeat("[", 200) + strings.Repeat("]", 200) + "\n",
			opts:  []niceyaml.SourceOption{niceyaml.WithDepthLimit(niceyaml.NoLimit)},
		},
		"a limit of zero keeps the default": {
			input: "a: " + strings.Repeat("[", 101) + strings.Repeat("]", 101) + "\n",
			opts:  []niceyaml.SourceOption{niceyaml.WithDepthLimit(0)},
			want:  "deep.yaml:1:103: document nests more than 100 levels",
		},
		"a negative limit keeps the default": {
			input: "a: " + strings.Repeat("[", 101) + strings.Repeat("]", 101) + "\n",
			opts:  []niceyaml.SourceOption{niceyaml.WithDepthLimit(-1)},
			want:  "deep.yaml:1:103: document nests more than 100 levels",
		},
		"a limit after WithoutLimits": {
			input: stringtest.LinesLF("a:", "  b:", "    c: 1"),
			opts:  []niceyaml.SourceOption{niceyaml.WithoutLimits(), niceyaml.WithDepthLimit(2)},
			want:  "deep.yaml:3:5: document nests more than 2 levels",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			opts := append([]niceyaml.SourceOption{niceyaml.WithName("deep.yaml")}, tc.opts...)
			source := niceyaml.NewSourceFromString(tc.input, opts...)

			_, err := source.Document()
			if tc.want == "" {
				require.NoError(t, err)

				return
			}

			require.ErrorIs(t, err, niceyaml.ErrLimit)
			require.NotErrorIs(t, err, niceyaml.ErrSyntax)
			assert.Equal(t, tc.want, err.Error())
			assert.True(t, niceyaml.IsInvalid(err))
		})
	}

	t.Run("the other documents still parse", func(t *testing.T) {
		t.Parallel()

		source := niceyaml.NewSourceFromString(
			stringtest.LinesLF("a: [[[1]]]", "---", "b: 1"),
			niceyaml.WithDepthLimit(2),
		)

		docs := yamltest.Documents(t, source, 2)
		require.ErrorIs(t, docs[0].Err(), niceyaml.ErrLimit)
		require.NotErrorIs(t, docs[0].Err(), niceyaml.ErrSyntax)
		assert.Nil(t, docs[0].AST())
		require.NoError(t, docs[1].Err())
	})

	t.Run("a reference past the limit fails every decode", func(t *testing.T) {
		t.Parallel()

		ref := niceyaml.NewSourceFromString(stringtest.LinesLF("base: &base {port: 1}", "deep: [[[1]]]"),
			niceyaml.WithName("ref.yaml"), niceyaml.WithDepthLimit(2))
		source := niceyaml.NewSourceFromString("server: *base\n", niceyaml.WithReferences(ref))

		_, err := source.Decode[map[string]any](t.Context())
		require.ErrorIs(t, err, niceyaml.ErrLimit)
		assert.Equal(t, "ref.yaml:2:8: document nests more than 2 levels", err.Error())
	})
}

func TestSource_WithText(t *testing.T) {
	t.Parallel()

	t.Run("keeps every setting", func(t *testing.T) {
		t.Parallel()

		type port int

		um := niceyaml.CustomUnmarshaler(func(_ context.Context, v *port, _ func(any) error) error {
			*v = 7

			return nil
		})

		source := niceyaml.NewSourceFromString("a: *x\n",
			niceyaml.WithName("app.yaml"), niceyaml.WithFilePath("/app.yaml"), niceyaml.WithFS(fstest.MapFS{}),
			yamltest.References("x: &x 1\n"), niceyaml.WithAllowDuplicateKeys(true),
			niceyaml.WithByteLimit(100), niceyaml.WithDocumentByteLimit(50), niceyaml.WithDepthLimit(3),
			niceyaml.WithTypeRules(um), niceyaml.WithExcerpts(false))

		next := source.WithText("b: *x\nb: 0\n")

		assert.Equal(t, "app.yaml", next.Name())
		assert.Equal(t, "/app.yaml", next.FilePath())
		assert.Equal(t, source.FS(), next.FS())
		assert.Equal(t, source.References(), next.References())
		assert.True(t, next.AllowsDuplicateKeys())
		assert.Equal(t, 100, next.ByteLimit())
		assert.Equal(t, 50, next.DocumentByteLimit())
		assert.Equal(t, 3, next.DepthLimit())
		assert.False(t, next.ShowsExcerpts())
		assert.Equal(t, "b: *x\nb: 0\n", next.Text())

		// The reference resolves, the repeated key parses, and the
		// unmarshaler reads the value.
		got, err := next.Decode[map[string]port](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]port{"b": 7}, got)
	})

	t.Run("applies opts over the settings", func(t *testing.T) {
		t.Parallel()

		source := niceyaml.NewSourceFromString("a: 1\n", niceyaml.WithName("app.yaml"), niceyaml.WithByteLimit(100))

		next := source.WithText("b: 2\n", niceyaml.WithName("formatted"), niceyaml.WithByteLimit(4))

		assert.Equal(t, "formatted", next.Name())
		assert.Equal(t, 4, next.ByteLimit())
		assert.Equal(t, "app.yaml", source.Name())
		assert.Equal(t, 100, source.ByteLimit())

		_, err := next.Document()
		require.ErrorIs(t, err, niceyaml.ErrLimit)
		assert.Equal(t, "formatted: file is larger than 4 bytes", err.Error())
	})

	t.Run("refuses a repeated key in the text of a merged Source", func(t *testing.T) {
		t.Parallel()

		merged := layerFiles(t, "m: {a: 1}\n", "m: {b: 2}\n")

		for name, next := range map[string]*niceyaml.Source{
			"WithText":             merged.WithText("a: 1\na: 2\n"),
			"NewSourceFromDerived": niceyaml.NewSourceFromDerived("a: 1\na: 2\n", yamltest.Document(t, merged), nil),
		} {
			_, err := next.File()
			require.ErrorIs(t, err, niceyaml.ErrSyntax, name)

			_, err = next.Decode[any](t.Context())
			require.ErrorIs(t, err, niceyaml.ErrSyntax, name)
		}
	})

	t.Run("adds references of its own", func(t *testing.T) {
		t.Parallel()

		// Three references leave room past the length of the slice, which
		// each copy must not share.
		source := niceyaml.NewSourceFromString("a: *x\n",
			yamltest.References("r1: &r1 1\n"), yamltest.References("r2: &r2 2\n"),
			yamltest.References("r3: &r3 3\n"))

		first := niceyaml.NewSourceFromString("x: &x 10\n")
		second := niceyaml.NewSourceFromString("x: &x 20\n")

		one := source.WithText("a: *x\n", niceyaml.WithReferences(first))
		two := source.WithText("a: *x\n", niceyaml.WithReferences(second))

		assert.Same(t, first, one.References()[3])
		assert.Same(t, second, two.References()[3])
		assert.Len(t, source.References(), 3)

		got, err := one.Decode[map[string]int](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]int{"a": 10}, got)
	})

	t.Run("keeps the default limits", func(t *testing.T) {
		t.Parallel()

		next := niceyaml.NewSourceFromString("a: 1\n").WithText("b: 2\n")

		assert.Equal(t, niceyaml.DefaultByteLimit, next.ByteLimit())
		assert.Equal(t, niceyaml.DefaultDocumentByteLimit, next.DocumentByteLimit())
		assert.Equal(t, niceyaml.DefaultDepthLimit, next.DepthLimit())
	})

	t.Run("the text of one document gives it a Source of its own", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			values map[string]any
			input  string
			want   string
			doc    int
		}{
			"final line break": {
				input:  "kind: A\nport: 1\n---\nkind: B\r\nport: 2\n",
				doc:    1,
				want:   "---\nkind: B\r\nport: 2\n",
				values: map[string]any{"kind": "B", "port": uint64(2)},
			},
			"no final line break": {
				input:  "kind: A\nport: 1\n---\nkind: B\nport: 2",
				doc:    1,
				want:   "---\nkind: B\nport: 2",
				values: map[string]any{"kind": "B", "port": uint64(2)},
			},
			"byte order mark at the start of the text": {
				input:  "\uFEFFkind: A\nport: 1\n---\nkind: B\nport: 2\n",
				doc:    0,
				want:   "\uFEFFkind: A\nport: 1\n",
				values: map[string]any{"kind": "A", "port": uint64(1)},
			},
			"byte order mark before the next header": {
				input:  "kind: A\nport: 1\n\uFEFF---\nkind: B\nport: 2\n",
				doc:    0,
				want:   "kind: A\nport: 1\n",
				values: map[string]any{"kind": "A", "port": uint64(1)},
			},
			"byte order mark before its header": {
				input:  "kind: A\nport: 1\n\uFEFF---\nkind: B\nport: 2\n",
				doc:    1,
				want:   "\uFEFF---\nkind: B\nport: 2\n",
				values: map[string]any{"kind": "B", "port": uint64(2)},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				source := niceyaml.NewSourceFromString(tc.input)
				doc := yamltest.Documents(t, source, 2)[tc.doc]

				one := source.WithText(doc.Text())
				assert.Equal(t, tc.want, one.Text())

				pos, ok := one.PositionAt(len(one.Text()))
				require.True(t, ok)

				off, ok := one.Offset(pos)
				require.True(t, ok)
				assert.Equal(t, len(tc.want), off)

				got, err := one.Decode[map[string]any](t.Context())
				require.NoError(t, err)
				assert.Equal(t, tc.values, got)
			})
		}
	})

	t.Run("a Source of layers gives a Source of text", func(t *testing.T) {
		t.Parallel()

		base := yamltest.Document(t, niceyaml.NewSourceFromString("a: 1\n", niceyaml.WithName("base.yaml")))
		over := yamltest.Document(t, niceyaml.NewSourceFromString("b: 2\n", niceyaml.WithName("over.yaml")))
		merged := yamltest.Layers(t, base, over)

		next := merged.WithText("c: x\n")

		// The merged Source skips the limits, and so does the next one.
		assert.Equal(t, niceyaml.NoLimit, next.ByteLimit())
		assert.Equal(t, niceyaml.NoLimit, next.DepthLimit())

		_, err := next.Decode[struct {
			C int `yaml:"c"`
		}](t.Context())
		require.Error(t, err)
		yamltest.AssertBoundTo(t, next, err)
	})

	t.Run("a derived Source gives a Source that binds in itself", func(t *testing.T) {
		t.Parallel()

		home := niceyaml.NewSourceFromString("a: 1\n", niceyaml.WithName("home.yaml"))
		work := niceyaml.NewSourceFromDerived("a: 2\n", yamltest.Document(t, home), nil)

		next := work.WithText("a: x\n")

		_, err := next.Decode[struct {
			A int `yaml:"a"`
		}](t.Context())
		require.Error(t, err)
		yamltest.AssertBoundTo(t, next, err)
		assert.Equal(t, "home.yaml", next.Name())
	})

	t.Run("a derived Source keeps the alias bounds of home", func(t *testing.T) {
		t.Parallel()

		// The two aliases write 1200 bytes of text, past the 1 KiB that
		// the document byte limit of home allows.
		text := "a: &a " + strings.Repeat("x", 600) + "\nb: [*a]\nc: [*a]\n"
		home := niceyaml.NewSourceFromString(text, niceyaml.WithDocumentByteLimit(1024))
		work := niceyaml.NewSourceFromDerived(text, yamltest.Document(t, home), nil, niceyaml.WithoutLimits())

		next := work.WithText(text)

		assert.Equal(t, niceyaml.NoLimit, next.ByteLimit())

		_, err := next.Decode[map[string]rawText](t.Context())
		require.ErrorIs(t, err, niceyaml.ErrLimit)
		assert.Equal(t, "3:5: aliases repeat more than 1 KiB of text", err.Error())
	})

	t.Run("a derived Source with limits keeps the alias bounds of home", func(t *testing.T) {
		t.Parallel()

		// The derived Source keeps the limits of home, a document byte
		// limit of 1 KiB, and its copy turns that limit off. The copy
		// still holds the aliases of home, so the 1 KiB that the document
		// byte limit of home allows bounds them.
		text := "a: &a " + strings.Repeat("x", 600) + "\nb: [*a]\nc: [*a]\n"
		home := niceyaml.NewSourceFromString(text, niceyaml.WithDocumentByteLimit(1024))
		work := niceyaml.NewSourceFromDerived(text, yamltest.Document(t, home), nil)

		next := work.WithText(text, niceyaml.WithDocumentByteLimit(niceyaml.NoLimit))

		assert.Equal(t, niceyaml.NoLimit, next.DocumentByteLimit())

		_, err := next.Decode[map[string]rawText](t.Context())
		require.ErrorIs(t, err, niceyaml.ErrLimit)
		assert.Equal(t, "3:5: aliases repeat more than 1 KiB of text", err.Error())
	})

	t.Run("nil Source", func(t *testing.T) {
		t.Parallel()

		var source *niceyaml.Source

		next := source.WithText("a: 1\n", niceyaml.WithName("new"))

		assert.Equal(t, "new", next.Name())
		assert.Equal(t, "a: 1\n", next.Text())
	})
}

func TestSource_ByteLimit(t *testing.T) {
	t.Parallel()

	var nilSource *niceyaml.Source

	tcs := map[string]struct {
		source *niceyaml.Source
		want   int
	}{
		"default": {source: niceyaml.NewSourceFromString("a: 1\n"), want: niceyaml.DefaultByteLimit},
		"set":     {source: niceyaml.NewSourceFromString("a: 1\n", niceyaml.WithByteLimit(10)), want: 10},
		"off": {
			source: niceyaml.NewSourceFromString("a: 1\n", niceyaml.WithByteLimit(niceyaml.NoLimit)),
			want:   niceyaml.NoLimit,
		},
		"zero keeps the default": {
			source: niceyaml.NewSourceFromString("a: 1\n", niceyaml.WithByteLimit(0)),
			want:   niceyaml.DefaultByteLimit,
		},
		"negative keeps the default": {
			source: niceyaml.NewSourceFromString("a: 1\n", niceyaml.WithByteLimit(-1)),
			want:   niceyaml.DefaultByteLimit,
		},
		"zero keeps an earlier limit": {
			source: niceyaml.NewSourceFromString("a: 1\n", niceyaml.WithByteLimit(10), niceyaml.WithByteLimit(0)),
			want:   10,
		},
		"WithoutLimits": {
			source: niceyaml.NewSourceFromString("a: 1\n", niceyaml.WithByteLimit(10), niceyaml.WithoutLimits()),
			want:   niceyaml.NoLimit,
		},
		"a limit after WithoutLimits": {
			source: niceyaml.NewSourceFromString("a: 1\n", niceyaml.WithoutLimits(), niceyaml.WithByteLimit(10)),
			want:   10,
		},
		"zero value": {source: &niceyaml.Source{}, want: niceyaml.DefaultByteLimit},
		"nil":        {source: nilSource, want: niceyaml.NoLimit},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, tc.source.ByteLimit())
		})
	}

	t.Run("layers", func(t *testing.T) {
		t.Parallel()

		merged := yamltest.Layers(
			t,
			yamltest.Document(t, niceyaml.NewSourceFromString("a: 1\n", niceyaml.WithByteLimit(10))),
		)

		assert.Equal(t, niceyaml.NoLimit, merged.ByteLimit())
	})
}

func TestSource_DepthLimit(t *testing.T) {
	t.Parallel()

	var nilSource *niceyaml.Source

	tcs := map[string]struct {
		source *niceyaml.Source
		want   int
	}{
		"default": {source: niceyaml.NewSourceFromString("a: 1\n"), want: niceyaml.DefaultDepthLimit},
		"set":     {source: niceyaml.NewSourceFromString("a: 1\n", niceyaml.WithDepthLimit(10)), want: 10},
		"off": {
			source: niceyaml.NewSourceFromString("a: 1\n", niceyaml.WithDepthLimit(niceyaml.NoLimit)),
			want:   niceyaml.NoLimit,
		},
		"zero keeps the default": {
			source: niceyaml.NewSourceFromString("a: 1\n", niceyaml.WithDepthLimit(0)),
			want:   niceyaml.DefaultDepthLimit,
		},
		"negative keeps the default": {
			source: niceyaml.NewSourceFromString("a: 1\n", niceyaml.WithDepthLimit(-1)),
			want:   niceyaml.DefaultDepthLimit,
		},
		"zero keeps an earlier limit": {
			source: niceyaml.NewSourceFromString("a: 1\n", niceyaml.WithDepthLimit(10), niceyaml.WithDepthLimit(0)),
			want:   10,
		},
		"WithoutLimits": {
			source: niceyaml.NewSourceFromString("a: 1\n", niceyaml.WithDepthLimit(10), niceyaml.WithoutLimits()),
			want:   niceyaml.NoLimit,
		},
		"a limit after WithoutLimits": {
			source: niceyaml.NewSourceFromString("a: 1\n", niceyaml.WithoutLimits(), niceyaml.WithDepthLimit(10)),
			want:   10,
		},
		"zero value": {source: &niceyaml.Source{}, want: niceyaml.DefaultDepthLimit},
		"nil":        {source: nilSource, want: niceyaml.NoLimit},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, tc.source.DepthLimit())
		})
	}

	t.Run("layers", func(t *testing.T) {
		t.Parallel()

		merged := yamltest.Layers(
			t,
			yamltest.Document(t, niceyaml.NewSourceFromString("a: 1\n", niceyaml.WithDepthLimit(10))),
		)

		assert.Equal(t, niceyaml.NoLimit, merged.DepthLimit())
	})
}

func TestSource_AllowsDuplicateKeys(t *testing.T) {
	t.Parallel()

	var nilSource *niceyaml.Source

	tcs := map[string]struct {
		source *niceyaml.Source
		want   bool
	}{
		"default": {source: niceyaml.NewSourceFromString("a: 1\n")},
		"allowed": {
			source: niceyaml.NewSourceFromString("a: 1\n", niceyaml.WithAllowDuplicateKeys(true)),
			want:   true,
		},
		"refused": {
			source: niceyaml.NewSourceFromString(
				"a: 1\n",
				niceyaml.WithAllowDuplicateKeys(true),
				niceyaml.WithAllowDuplicateKeys(false),
			),
		},
		"zero value": {source: &niceyaml.Source{}},
		"nil":        {source: nilSource},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, tc.source.AllowsDuplicateKeys())
		})
	}
}

func TestSource_LimitsAliases(t *testing.T) {
	t.Parallel()

	var nilSource *niceyaml.Source

	tcs := map[string]struct {
		source *niceyaml.Source
		want   bool
	}{
		"default": {source: niceyaml.NewSourceFromString("a: 1\n"), want: true},
		"off":     {source: niceyaml.NewSourceFromString("a: 1\n", niceyaml.WithAliasLimit(false))},
		"on again": {
			source: niceyaml.NewSourceFromString(
				"a: 1\n",
				niceyaml.WithAliasLimit(false),
				niceyaml.WithAliasLimit(true),
			),
			want: true,
		},
		"zero value": {source: &niceyaml.Source{}, want: true},
		"nil":        {source: nilSource, want: true},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, tc.source.LimitsAliases())
		})
	}
}

func TestSource_References(t *testing.T) {
	t.Parallel()

	t.Run("in the order given", func(t *testing.T) {
		t.Parallel()

		first := niceyaml.NewSourceFromString("x: &x 1\n")
		second := niceyaml.NewSourceFromString("y: &y 2\n")
		source := niceyaml.NewSourceFromString(
			"a: *x\n",
			niceyaml.WithReferences(first, nil),
			niceyaml.WithReferences(second),
		)

		assert.Equal(t, []*niceyaml.Source{first, second}, source.References())
	})

	t.Run("a copy", func(t *testing.T) {
		t.Parallel()

		ref := niceyaml.NewSourceFromString("x: &x 1\n")
		source := niceyaml.NewSourceFromString("a: *x\n", niceyaml.WithReferences(ref))

		refs := source.References()
		refs[0] = nil

		assert.Equal(t, []*niceyaml.Source{ref}, source.References())

		got, err := source.Decode[map[string]int](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]int{"a": 1}, got)
	})

	t.Run("none", func(t *testing.T) {
		t.Parallel()

		var nilSource *niceyaml.Source

		assert.Nil(t, niceyaml.NewSourceFromString("a: 1\n").References())
		assert.Nil(t, (&niceyaml.Source{}).References())
		assert.Nil(t, nilSource.References())
	})
}

func TestSource_Layers(t *testing.T) {
	t.Parallel()

	t.Run("documents lowest first", func(t *testing.T) {
		t.Parallel()

		base := niceyaml.NewSourceFromString("a: 1\n", niceyaml.WithName("base.yaml"))
		prod := niceyaml.NewSourceFromString("b: 2\n", niceyaml.WithName("prod.yaml"))

		merged, err := niceyaml.NewSourceFromLayers(t.Context(), []*niceyaml.Source{base, nil, prod},
			niceyaml.MergeAs(prod))
		require.NoError(t, err)

		got := merged.Layers()
		require.Len(t, got, 2)
		assert.Same(t, yamltest.Document(t, base), got[0])
		assert.Same(t, yamltest.Document(t, prod), got[1])
	})

	t.Run("scoped nodes as given", func(t *testing.T) {
		t.Parallel()

		doc := yamltest.FirstDocument(t, "app: {a: 1}\n", niceyaml.WithName("base.yaml"))
		app, err := doc.At(paths.Doc().Child("app"))
		require.NoError(t, err)

		top := yamltest.FirstDocument(t, "b: 2\n", niceyaml.WithName("prod.yaml"))

		merged := yamltest.Layers(t, app, top)

		assert.Equal(t, []*niceyaml.Node{app, top}, merged.Layers())
	})

	t.Run("nested merge as it is", func(t *testing.T) {
		t.Parallel()

		inner := yamltest.Layers(t,
			niceyaml.NewSourceFromString("a: 1\n", niceyaml.WithName("base.yaml")),
			niceyaml.NewSourceFromString("b: 2\n", niceyaml.WithName("mid.yaml")),
		)
		top := niceyaml.NewSourceFromString("c: 3\n", niceyaml.WithName("prod.yaml"))

		got := yamltest.Layers(t, inner, top).Layers()
		require.Len(t, got, 2)
		assert.Same(t, yamltest.Document(t, inner), got[0])
		assert.Len(t, got[0].Source().Layers(), 2)
		assert.Empty(t, got[1].Source().Layers())
	})

	t.Run("a copy", func(t *testing.T) {
		t.Parallel()

		base := niceyaml.NewSourceFromString("a: 1\n", niceyaml.WithName("base.yaml"))
		merged := yamltest.Layers(t, base)

		layers := merged.Layers()
		layers[0] = nil

		assert.Equal(t, []*niceyaml.Node{yamltest.Document(t, base)}, merged.Layers())
	})

	t.Run("none", func(t *testing.T) {
		t.Parallel()

		var nilSource *niceyaml.Source

		merged := yamltest.Layers(t, niceyaml.NewSourceFromString("a: 1\n"))

		assert.Nil(t, niceyaml.NewSourceFromString("a: 1\n").Layers())
		assert.Nil(t, merged.WithText(merged.Text()).Layers())
		assert.Nil(t, (&niceyaml.Source{}).Layers())
		assert.Nil(t, nilSource.Layers())
	})
}

func TestSource_TypeRules(t *testing.T) {
	t.Parallel()

	type level int

	unmarshalerOf := func(want level) niceyaml.TypeRule {
		return niceyaml.CustomUnmarshaler(func(_ context.Context, v *level, _ func(any) error) error {
			*v = want

			return nil
		})
	}

	t.Run("in the order given", func(t *testing.T) {
		t.Parallel()

		source := niceyaml.NewSourceFromString("a: x\n",
			niceyaml.WithTypeRules(unmarshalerOf(1)),
			niceyaml.WithTypeRules(unmarshalerOf(2)),
		)

		us := source.TypeRules()
		require.Len(t, us, 2)

		// Each function decodes as the Source gives it, and the later one
		// applies.
		for i, want := range []level{1, 2} {
			got, err := niceyaml.NewSourceFromString("a: x\n", niceyaml.WithTypeRules(us[i])).
				Decode[map[string]level](t.Context())
			require.NoError(t, err)
			assert.Equal(t, map[string]level{"a": want}, got)
		}

		got, err := niceyaml.NewSourceFromString("a: x\n", niceyaml.WithTypeRules(us...)).
			Decode[map[string]level](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]level{"a": 2}, got)
	})

	t.Run("a copy", func(t *testing.T) {
		t.Parallel()

		source := niceyaml.NewSourceFromString("a: x\n", niceyaml.WithTypeRules(unmarshalerOf(1)))

		us := source.TypeRules()
		us[0] = unmarshalerOf(2)

		got, err := source.Decode[map[string]level](t.Context())
		require.NoError(t, err)
		assert.Equal(t, map[string]level{"a": 1}, got)
		assert.Len(t, source.TypeRules(), 1)
	})

	t.Run("the unmarshalers of a merge", func(t *testing.T) {
		t.Parallel()

		layer := niceyaml.NewSourceFromString("a: x\n", niceyaml.WithTypeRules(unmarshalerOf(1)))

		merged, err := niceyaml.NewSourceFromLayers(t.Context(), []*niceyaml.Source{layer},
			niceyaml.MergeTypeRules(unmarshalerOf(2), unmarshalerOf(3)))
		require.NoError(t, err)
		assert.Len(t, merged.TypeRules(), 2)
	})

	t.Run("none", func(t *testing.T) {
		t.Parallel()

		var nilSource *niceyaml.Source

		assert.Nil(t, niceyaml.NewSourceFromString("a: 1\n").TypeRules())
		assert.Nil(t, (&niceyaml.Source{}).TypeRules())
		assert.Nil(t, nilSource.TypeRules())
	})
}

func TestSource_WithoutLimits(t *testing.T) {
	t.Parallel()

	source := niceyaml.NewSourceFromString("a: {b: {c: 123456}}\n",
		niceyaml.WithByteLimit(8), niceyaml.WithDocumentByteLimit(8), niceyaml.WithDepthLimit(1),
		niceyaml.WithoutLimits())

	got, err := source.Decode[map[string]any](t.Context())
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"a": map[string]any{"b": map[string]any{"c": uint64(123456)}}}, got)
}

func TestSource_PositionAt(t *testing.T) {
	t.Parallel()

	// Two lines, each of which ends in a line break.
	lf := stringtest.LinesLF("a: 1", "b: 2")
	crlf := stringtest.LinesCRLF("a: 1", "b: 2")

	tcs := map[string]struct {
		input string
		off   int
		want  position.Position
		ok    bool
	}{
		"start of the text": {
			input: lf,
			ok:    true,
		},
		"byte of a later line": {
			input: lf,
			off:   8,
			want:  position.New(1, 3),
			ok:    true,
		},
		"first byte of a rune of several bytes": {
			input: "é: 日本\n",
			off:   7,
			want:  position.New(0, 4),
			ok:    true,
		},
		"later byte of a rune of several bytes": {
			input: "é: 日本\n",
			off:   8,
			want:  position.New(0, 4),
			ok:    true,
		},
		"LF has the column after the content": {
			input: lf,
			off:   4,
			want:  position.New(0, 4),
			ok:    true,
		},
		"byte past a LF is on the next line": {
			input: lf,
			off:   5,
			want:  position.New(1, 0),
			ok:    true,
		},
		"CR of a CRLF has the column after the content": {
			input: crlf,
			off:   4,
			want:  position.New(0, 4),
			ok:    true,
		},
		"LF of a CRLF has the same column": {
			input: crlf,
			off:   5,
			want:  position.New(0, 4),
			ok:    true,
		},
		"byte past a CRLF is on the next line": {
			input: crlf,
			off:   6,
			want:  position.New(1, 0),
			ok:    true,
		},
		"bare CR ends a line": {
			input: "a: 1\rb: 2",
			off:   5,
			want:  position.New(1, 0),
			ok:    true,
		},
		"length of a text with a final line ending": {
			input: lf,
			off:   10,
			want:  position.New(2, 0),
			ok:    true,
		},
		"length of a text without a final line ending": {
			input: "a: 1",
			off:   4,
			want:  position.New(0, 4),
			ok:    true,
		},
		"empty text": {
			input: "",
			ok:    true,
		},
		"byte of a dropped mark": {
			input: "\ufeffa: 1\n",
			off:   1,
			ok:    true,
		},
		"byte after a dropped mark": {
			input: "\ufeffa: 1\n",
			off:   4,
			want:  position.New(0, 1),
			ok:    true,
		},
		"byte that is not UTF-8 takes one column": {
			input: "a: \xffb\n",
			off:   4,
			want:  position.New(0, 4),
			ok:    true,
		},
		"negative offset": {
			input: lf,
			off:   -1,
		},
		"offset past the text": {
			input: lf,
			off:   11,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString(tc.input)

			got, ok := source.PositionAt(tc.off)
			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("nil Source", func(t *testing.T) {
		t.Parallel()

		var source *niceyaml.Source

		got, ok := source.PositionAt(0)
		assert.False(t, ok)
		assert.Equal(t, position.Position{}, got)
	})
}

func TestSource_PositionAt_Offset(t *testing.T) {
	t.Parallel()

	tcs := map[string]string{
		"LF":           stringtest.LinesLF("a: 1", "b: é", "c: 日本"),
		"CRLF":         stringtest.LinesCRLF("a: 1", "b: é", "c: 日本"),
		"bare CR":      "a: 1\rb: é\rc: 日本\r",
		"no final LF":  "a: 1\nb: 日本",
		"mark":         "\ufeffa: 1\n\ufeff---\nb: 2\n",
		"invalid byte": "a: \xff\nb: 2\n",
	}

	for name, input := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString(input)
			text := source.Text()

			var count int

			// PositionAt returns the position of each rune of the lines
			// from its offset, and from each later byte of the rune.
			for pos := range source.Lines().Runes() {
				off, ok := source.Offset(pos)
				require.True(t, ok, "position %s", pos)

				_, size := utf8.DecodeRuneInString(text[off:])
				for i := range size {
					got, ok := source.PositionAt(off + i)
					require.True(t, ok, "offset %d", off+i)
					assert.Equal(t, pos, got, "offset %d", off+i)
				}

				count++
			}

			assert.Positive(t, count)

			// PositionAt returns the position past the last rune for the
			// length of the text, and Offset returns the length for that
			// position.
			end, ok := source.PositionAt(len(text))
			require.True(t, ok)

			off, ok := source.Offset(end)
			require.True(t, ok)
			assert.Equal(t, len(text), off)
		})
	}
}

func TestSource_UTF16Column(t *testing.T) {
	t.Parallel()

	tags := `tags: ["😀", 2]` + "\n"

	tcs := map[string]struct {
		input string
		line  int
		col   int
		want  int
		ok    bool
	}{
		"start of the text": {
			input: "a: 1\n",
			want:  0,
			ok:    true,
		},
		"rune inside the Basic Multilingual Plane takes one unit": {
			input: "é: 日本\n",
			col:   4,
			want:  4,
			ok:    true,
		},
		"rune outside the Basic Multilingual Plane takes two units": {
			input: tags,
			col:   12,
			want:  13,
			ok:    true,
		},
		"end of a range after a rune of two units": {
			input: tags,
			col:   13,
			want:  14,
			ok:    true,
		},
		"rune of two units on a later line": {
			input: stringtest.LinesLF("😀: 1", "b: 😀"),
			line:  1,
			col:   4,
			want:  5,
			ok:    true,
		},
		"LF takes the unit after the content": {
			input: "a: 😀\n",
			col:   4,
			want:  5,
			ok:    true,
		},
		"column past a LF": {
			input: "a: 😀\n",
			col:   5,
			want:  6,
			ok:    true,
		},
		"CRLF takes one unit": {
			input: "a: 😀\r\nb: 2",
			col:   5,
			want:  6,
			ok:    true,
		},
		"end of a text with no final line ending": {
			input: "a: 😀",
			col:   4,
			want:  5,
			ok:    true,
		},
		"past the end of a text with no final line ending": {
			input: "a: 😀",
			col:   5,
		},
		"column past a line ending": {
			input: "a: 1\n",
			col:   6,
		},
		"byte order mark lies before unit 0": {
			input: "\ufeffa: 😀\n",
			col:   4,
			want:  5,
			ok:    true,
		},
		"mark at a document marker lies before unit 0": {
			input: sourceMarkedHeader,
			line:  1,
			col:   3,
			want:  3,
			ok:    true,
		},
		"mark the tokenizer keeps takes one unit": {
			input: "a: 1\n\ufeffb: 2\n",
			line:  1,
			col:   1,
			want:  1,
			ok:    true,
		},
		"invalid UTF-8 byte takes one unit": {
			input: "a: \"\xff😀\"\n",
			col:   6,
			want:  7,
			ok:    true,
		},
		"empty text": {
			input: "",
			want:  0,
			ok:    true,
		},
		"line past the last": {
			input: "a: 1\n",
			line:  2,
		},
		"negative line": {
			input: "a: 1\n",
			line:  -1,
		},
		"negative column": {
			input: "a: 1\n",
			col:   -1,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString(tc.input)

			got, ok := source.UTF16Column(position.New(tc.line, tc.col))
			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("nil Source", func(t *testing.T) {
		t.Parallel()

		var source *niceyaml.Source

		got, ok := source.UTF16Column(position.New(0, 0))
		assert.False(t, ok)
		assert.Zero(t, got)
	})
}

func TestSource_PositionAtUTF16(t *testing.T) {
	t.Parallel()

	tags := `tags: ["😀", 2]` + "\n"

	tcs := map[string]struct {
		input string
		line  int
		col   int
		want  position.Position
		ok    bool
	}{
		"start of the text": {
			input: "a: 1\n",
			ok:    true,
		},
		"unit after a rune of two units": {
			input: tags,
			col:   13,
			want:  position.New(0, 12),
			ok:    true,
		},
		"end of a range after a rune of two units": {
			input: tags,
			col:   14,
			want:  position.New(0, 13),
			ok:    true,
		},
		"first unit of a surrogate pair": {
			input: "a: 😀\n",
			col:   3,
			want:  position.New(0, 3),
			ok:    true,
		},
		"second unit of a surrogate pair names its rune": {
			input: "a: 😀\n",
			col:   4,
			want:  position.New(0, 3),
			ok:    true,
		},
		"unit past the content names the line ending": {
			input: "a: 😀\n",
			col:   5,
			want:  position.New(0, 4),
			ok:    true,
		},
		"unit past a line ending": {
			input: "a: 😀\n",
			col:   6,
			want:  position.New(0, 5),
			ok:    true,
		},
		"unit past the column past a line ending": {
			input: "a: 😀\n",
			col:   7,
		},
		"later line": {
			input: stringtest.LinesCRLF("😀: 1", "b: 😀"),
			line:  1,
			col:   5,
			want:  position.New(1, 4),
			ok:    true,
		},
		"end of a text with no final line ending": {
			input: "a: 😀",
			col:   5,
			want:  position.New(0, 4),
			ok:    true,
		},
		"past the end of a text with no final line ending": {
			input: "a: 😀",
			col:   6,
		},
		"byte order mark lies before unit 0": {
			input: "\ufeffa: 😀\n",
			col:   5,
			want:  position.New(0, 4),
			ok:    true,
		},
		"invalid UTF-8 byte takes one unit": {
			input: "a: \"\xff😀\"\n",
			col:   7,
			want:  position.New(0, 6),
			ok:    true,
		},
		"empty text": {
			input: "",
			ok:    true,
		},
		"line past the last": {
			input: "a: 1\n",
			line:  2,
		},
		"negative line": {
			input: "a: 1\n",
			line:  -1,
		},
		"negative column": {
			input: "a: 1\n",
			col:   -1,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString(tc.input)

			got, ok := source.PositionAtUTF16(tc.line, tc.col)
			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("nil Source", func(t *testing.T) {
		t.Parallel()

		var source *niceyaml.Source

		got, ok := source.PositionAtUTF16(0, 0)
		assert.False(t, ok)
		assert.Equal(t, position.Position{}, got)
	})
}

func TestSource_UTF16Column_PositionAtUTF16(t *testing.T) {
	t.Parallel()

	tcs := map[string]string{
		"LF":           stringtest.LinesLF("a: 1", `b: "😀é"`, "c: 日本 # 😀😀"),
		"CRLF":         stringtest.LinesCRLF("a: 1", `b: "😀é"`, "c: 日本 # 😀😀"),
		"bare CR":      "a: 😀\rb: é\rc: 日本\r",
		"no final LF":  "a: 1\nb: 😀",
		"mark":         "\ufeffa: 😀\n\ufeff---\nb: 😀\n",
		"kept mark":    "a: 1\n\ufeffb: 😀\n",
		"invalid byte": "a: \xff😀\nb: 2\n",
	}

	for name, input := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString(input)
			text := source.Text()

			var count int

			for pos := range source.Lines().Runes() {
				// The column in units counts the text in front of the
				// position on its line, from column 0.
				start, ok := source.Offset(position.New(pos.Line, 0))
				require.True(t, ok, "position %s", pos)

				off, ok := source.Offset(pos)
				require.True(t, ok, "position %s", pos)

				units, ok := source.UTF16Column(pos)
				require.True(t, ok, "position %s", pos)
				assert.Len(t, utf16.Encode([]rune(text[start:off])), units, "position %s", pos)

				// PositionAtUTF16 returns the position of the rune for
				// each of its units.
				r, _ := utf8.DecodeRuneInString(text[off:])
				for i := range max(utf16.RuneLen(r), 1) {
					got, ok := source.PositionAtUTF16(pos.Line, units+i)
					require.True(t, ok, "position %s unit %d", pos, i)
					assert.Equal(t, pos, got, "position %s unit %d", pos, i)
				}

				count++
			}

			assert.Positive(t, count)
		})
	}
}
