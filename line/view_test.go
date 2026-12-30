package line_test

import (
	"fmt"
	"iter"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/line"
	"go.jacobcolvin.com/niceyaml/position"
	"go.jacobcolvin.com/niceyaml/style/kind"
)

// newView creates a view over the lines of input.
func newView(input string) *line.View {
	return line.NewView(newLines(input))
}

// indicesOf returns the index of each line that seq yields.
func indicesOf(seq iter.Seq2[int, *line.Line]) []int {
	var got []int

	for i := range seq {
		got = append(got, i)
	}

	return got
}

// contentsOf returns the content of each line that seq yields.
func contentsOf(seq iter.Seq2[int, *line.Line]) []string {
	var got []string

	for _, ln := range seq {
		got = append(got, ln.Content())
	}

	return got
}

// letterRows returns n rows of YAML that map the letters of the alphabet
// to their places in it, from "a: 1" on.
func letterRows(n int) []string {
	rows := make([]string, n)
	for i := range rows {
		rows[i] = fmt.Sprintf("%c: %d", 'a'+i, i+1)
	}

	return rows
}

func TestNewView(t *testing.T) {
	t.Parallel()

	t.Run("over lines", func(t *testing.T) {
		t.Parallel()

		lines := newLines(stringtest.LinesLF("key: value", "other: data"))
		view := line.NewView(lines)

		assert.Equal(t, 2, view.Count())
		assert.Same(t, lines.Line(0), view.Line(0))
		assert.Same(t, lines.Line(1), view.Line(1))
		assert.Panics(t, func() { view.Line(2) }, "the content ends where lines ends")
	})

	t.Run("zero value", func(t *testing.T) {
		t.Parallel()

		var view line.View

		assert.Equal(t, 0, view.Count())
		assert.Panics(t, func() { view.Line(0) })
		assert.Empty(t, view.String())

		// Range-taking methods are safe on an empty view.
		view.AddOverlay("test1", yamltest.LineRange(0, 0, 5))

		assert.Equal(t, 0, view.Slice(position.NewSpan(0, 5)).Count())
	})
}

func TestView_Nil(t *testing.T) {
	t.Parallel()

	var view *line.View

	assert.Equal(t, 0, view.Count())
	assert.Panics(t, func() { view.Line(0) })
	assert.Nil(t, view.Clone())
	assert.Equal(t, 0, view.Held().Len())

	for range view.All() {
		t.Fatal("expected no lines")
	}

	// Hunks and Clip return an empty view and not nil.
	tcs := map[string]*line.View{
		"Hunks": view.Hunks(2),
		"Clip":  view.Clip(10),
	}

	for name, got := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			require.NotNil(t, got)
			assert.Equal(t, 0, got.Count())
			assert.Empty(t, got.String())
		})
	}
}

func TestView_Contains(t *testing.T) {
	t.Parallel()

	view := newView(stringtest.LinesLF(letterRows(3)...))
	sliced := view.Slice(position.NewSpan(1, 3))

	var nilView *line.View

	tcs := map[string]struct {
		view *line.View
		i    int
		want bool
	}{
		"held by the whole view":  {view: view, i: 0, want: true},
		"held by a slice":         {view: sliced, i: 1, want: true},
		"dropped by a slice":      {view: sliced, i: 0, want: false},
		"before the content":      {view: view, i: -1, want: false},
		"past the content":        {view: view, i: 3, want: false},
		"nil view":                {view: nilView, i: 0, want: false},
		"zero view":               {view: &line.View{}, i: 0, want: false},
		"empty slice of the view": {view: view.Slice(position.NewSpan(0, 0)), i: 0, want: false},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, tc.view.Contains(tc.i))
		})
	}
}

func TestView_Over(t *testing.T) {
	t.Parallel()

	lines := newLines(stringtest.LinesLF(letterRows(3)...))
	view := line.NewView(lines)

	var nilView *line.View

	tcs := map[string]struct {
		view  *line.View
		lines line.Lines
		want  bool
	}{
		"view of the lines":      {view: view, lines: lines, want: true},
		"view within spans":      {view: line.NewViewWithin(lines, position.NewSpan(1, 2)), lines: lines, want: true},
		"slice":                  {view: view.Slice(position.NewSpan(0, 1)), lines: lines, want: true},
		"clone":                  {view: view.Clone(), lines: lines, want: true},
		"hunks":                  {view: view.Hunks(1), lines: lines, want: true},
		"clip":                   {view: view.Clip(4), lines: lines, want: true},
		"collect of the lines":   {view: view, lines: line.Collect(lines.Line(0), lines.Line(1), lines.Line(2))},
		"held lines":             {view: view, lines: view.Held()},
		"other content":          {view: view, lines: newLines("a: 1\n")},
		"zero view and no lines": {view: &line.View{}, lines: line.Lines{}, want: true},
		"nil view and no lines":  {view: nilView, lines: line.Lines{}, want: true},
		"nil view and lines":     {view: nilView, lines: lines},
		"view and no lines":      {view: view, lines: line.Lines{}},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, tc.view.Over(tc.lines))
		})
	}
}

func TestView_All(t *testing.T) {
	t.Parallel()

	// This view holds lines 0, 2, and 5 alone, so All yields those lines
	// with the indices that they have in the content.
	view := newView(stringtest.JoinLF(letterRows(6)...)).Slice(
		position.NewSpan(0, 1),
		position.NewSpan(2, 3),
		position.NewSpan(5, 6),
	)

	assert.Equal(t, []int{0, 2, 5}, indicesOf(view.All()))
}

func TestView_Within(t *testing.T) {
	t.Parallel()

	// TestSequence checks how Within selects lines from a view of every
	// line. This view holds lines 0, 2, and 5 alone, so Within yields
	// those of them that the spans select.
	view := newView(stringtest.JoinLF(letterRows(6)...)).Slice(
		position.NewSpan(0, 1),
		position.NewSpan(2, 3),
		position.NewSpan(5, 6),
	)

	tcs := map[string]struct {
		spans []position.Span
		want  []int
	}{
		"no spans yields no line": {},
		"span over the content yields the lines the view holds": {
			spans: []position.Span{position.NewSpan(0, 6)},
			want:  []int{0, 2, 5},
		},
		"span over lines the view skips": {
			spans: []position.Span{position.NewSpan(1, 5)},
			want:  []int{2},
		},
		"overlapping spans": {
			spans: []position.Span{position.NewSpan(4, 6), position.NewSpan(2, 5), position.NewSpan(0, 3)},
			want:  []int{0, 2, 5},
		},
		"spans over lines the view does not hold": {
			spans: []position.Span{position.NewSpan(3, 5), position.NewSpan(1, 2)},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, indicesOf(view.Within(tc.spans...)))
		})
	}
}

func TestView_Flag(t *testing.T) {
	t.Parallel()

	view := newView(stringtest.LinesLF(letterRows(3)...))
	assert.Equal(t, []line.Flag{line.FlagDefault, line.FlagDefault, line.FlagDefault}, flagsOf(view))

	view.SetFlag(1, line.FlagInserted)
	view.SetFlag(1, line.FlagDeleted)
	assert.Equal(
		t,
		[]line.Flag{line.FlagDefault, line.FlagDeleted, line.FlagDefault},
		flagsOf(view),
		"the last flag set on a line replaces the one before, on that line alone",
	)

	// FlagDefault clears the flag of a line, so no line counts as
	// decorated.
	view.SetFlag(1, line.FlagDefault)
	view.SetFlag(2, line.FlagDefault)
	assert.Equal(t, []line.Flag{line.FlagDefault, line.FlagDefault, line.FlagDefault}, flagsOf(view))
	assert.Equal(t, line.FlagDefault, view.Clone().Flag(1))
	assert.Equal(t, 0, view.Hunks(0).Count())
}

// flagsOf returns the flag of every line of the content of view.
func flagsOf(view *line.View) []line.Flag {
	flags := make([]line.Flag, view.Count())
	for i := range flags {
		flags[i] = view.Flag(i)
	}

	return flags
}

func TestView_AnnotateLine(t *testing.T) {
	t.Parallel()

	view := newView(stringtest.LinesLF(letterRows(2)...))
	assert.Nil(t, view.Annotations(1))

	first := line.Annotation{Content: "first", Placement: line.Above}
	second := line.Annotation{Content: "second", Placement: line.Below}
	third := line.Annotation{Content: "third"}
	// These columns reach past the width of the line, and Annotate must
	// not cut them.
	wide := line.Annotation{Content: "wide", Cols: position.NewSpan(-2, 99)}

	// Each call adds to the annotations of its line and keeps their
	// columns.
	view.AnnotateLine(1, first)
	view.AnnotateLine(1, second, third, wide)

	assert.Equal(t, line.Annotations{first, second, third, wide}, view.Annotations(1))
	assert.Nil(t, view.Annotations(0))
}

func TestView_Annotate(t *testing.T) {
	t.Parallel()

	three := stringtest.Input(`
		key1: value1
		key2: value2
		key3: value3
	`)

	// Annotate adds the annotation that label returns on the first line
	// that a range covers, and the one that mark returns on each later
	// line.
	label := func(start, end int) line.Annotation {
		return line.Annotation{
			Content:   "note",
			Kind:      kind.TextWarn,
			Placement: line.Below,
			Cols:      position.NewSpan(start, end),
		}
	}
	mark := func(start, end int) line.Annotation {
		return line.Annotation{Kind: kind.TextWarn, Placement: line.Below, Cols: position.NewSpan(start, end)}
	}

	tcs := map[string]struct {
		input  string
		ranges []position.Range
		want   []line.Annotations // The annotations on each line.
	}{
		"no ranges add nothing": {
			input: "key: value\n",
			want:  []line.Annotations{nil},
		},
		"single line range": {
			input:  "key: value\n",
			ranges: []position.Range{yamltest.LineRange(0, 5, 10)},
			want:   []line.Annotations{{label(5, 10)}},
		},
		"columns are clamped to the line": {
			input:  "key: value\n",
			ranges: []position.Range{yamltest.LineRange(0, -3, 99)},
			want:   []line.Annotations{{label(0, len("key: value"))}},
		},
		// The first line takes column 3 to its end, the middle line all of
		// its columns, and the last line its start to column 5. Only the
		// first carries the content.
		"multi-line range labels its first line": {
			input:  three,
			ranges: []position.Range{position.NewRange(position.New(0, 3), position.New(2, 5))},
			want: []line.Annotations{
				{label(3, len("key1: value1"))},
				{mark(0, len("key2: value2"))},
				{mark(0, 5)},
			},
		},
		"each range carries the content": {
			input: three,
			ranges: []position.Range{
				yamltest.LineRange(0, 0, 4),
				position.NewRange(position.New(0, 6), position.New(1, 4)),
			},
			want: []line.Annotations{
				{label(0, 4), label(6, len("key1: value1"))},
				{mark(0, 4)},
				nil,
			},
		},
		// A range that ends at column 0 of the next line does not cover a
		// column of that line.
		"range ending at column 0 stops on the line before": {
			input:  three,
			ranges: []position.Range{position.NewRange(position.New(0, 0), position.New(1, 0))},
			want:   []line.Annotations{{label(0, len("key1: value1"))}, nil, nil},
		},
		// The range does not cover a column of the line that it starts on,
		// so the next line is the first it covers.
		"range starting at the end of a line labels the next line": {
			input:  three,
			ranges: []position.Range{position.NewRange(position.New(0, len("key1: value1")), position.New(1, 4))},
			want:   []line.Annotations{nil, {label(0, 4)}, nil},
		},
		"empty range labels its start": {
			input:  "key: value\n",
			ranges: []position.Range{yamltest.LineRange(0, 3, 3)},
			want:   []line.Annotations{{label(3, 3)}},
		},
		// The ranges start past the end of the line, at its end, and
		// before its first column.
		"empty range is clamped to the line": {
			input: "key: value\n",
			ranges: []position.Range{
				yamltest.LineRange(0, 50, 60),
				position.NewRange(position.New(0, len("key: value")), position.New(1, 0)),
				yamltest.LineRange(0, -5, -2),
			},
			want: []line.Annotations{{
				label(len("key: value"), len("key: value")),
				label(len("key: value"), len("key: value")),
				label(0, 0),
			}},
		},
		// Both ranges end before they start, one on an earlier line and
		// one on the same line.
		"inverted range labels its start": {
			input: three,
			ranges: []position.Range{
				position.NewRange(position.New(2, 4), position.New(1, 3)),
				yamltest.LineRange(1, 6, 2),
			},
			want: []line.Annotations{nil, {label(6, 6)}, {label(4, 4)}},
		},
		// A range that starts before the first line and ends past the last
		// applies only to the lines that exist. A range outside the
		// content adds nothing, whether or not it covers a column.
		"out of range lines are skipped": {
			input: stringtest.LinesLF(letterRows(2)...),
			ranges: []position.Range{
				position.NewRange(position.New(-1, 0), position.New(5, 3)),
				yamltest.LineRange(7, 0, 3),
				yamltest.LineRange(7, 2, 2),
				yamltest.LineRange(-1, 2, 2),
				position.NewRange(position.New(2, 0), position.New(1, 0)),
			},
			want: []line.Annotations{{label(0, 4)}, {mark(0, 4)}},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			view := newView(tc.input)
			require.Equal(t, len(tc.want), view.Count())

			// Annotate sets the columns from each range, so the view does
			// not get the columns of the annotation that Annotate takes.
			view.Annotate(line.Annotation{
				Content:   "note",
				Kind:      kind.TextWarn,
				Placement: line.Below,
				Cols:      position.NewSpan(40, 50),
			}, tc.ranges...)

			for i, want := range tc.want {
				assert.Equal(t, want, view.Annotations(i), "line %d", i)
			}
		})
	}
}

func TestView_Annotate_Renders(t *testing.T) {
	t.Parallel()

	input := stringtest.Input(`
		menu:
		  note: fresh
		  bread: daily
	`)

	// The range covers "fresh" and the "  bread" of the next line.
	stale := position.NewRange(position.New(1, 8), position.New(2, 7))
	note := line.Annotation{Content: "stale", Kind: kind.TextError, Placement: line.Below}

	t.Run("range across lines", func(t *testing.T) {
		t.Parallel()

		view := newView(input)
		view.Annotate(note, stale)

		assert.Equal(t, stringtest.JoinLF(
			"   1 | menu:",
			"   2 |   note: fresh",
			"     |         ^^^^^ stale",
			"   3 |   bread: daily",
			"     | ^^^^^^^",
		), view.String())
	})

	t.Run("point", func(t *testing.T) {
		t.Parallel()

		view := newView(input)
		view.Annotate(note, position.NewRange(position.New(1, 2), position.New(1, 2)))

		assert.Equal(t, stringtest.JoinLF(
			"   2 |   note: fresh",
			"     |   ^ stale",
		), view.Hunks(0).String())
	})

	t.Run("above", func(t *testing.T) {
		t.Parallel()

		// Above a line, only an annotation with content renders, so the
		// later lines of the range do not get a row.
		view := newView(input)
		view.Annotate(line.Annotation{Content: "stale", Placement: line.Above}, stale)

		assert.Equal(t, stringtest.JoinLF(
			"   1 | menu:",
			"     |         stale",
			"   2 |   note: fresh",
			"   3 |   bread: daily",
		), view.String())
	})

	t.Run("slice", func(t *testing.T) {
		t.Parallel()

		// A range from the content applies to a view that holds some of
		// its lines. This slice does not hold the first line that the
		// range covers, so the content does not render. Slicing after the
		// annotation renders the same.
		sliced := newView(input).Slice(position.NewSpan(2, 3))
		sliced.Annotate(note, stale)

		whole := newView(input)
		whole.Annotate(note, stale)

		want := stringtest.JoinLF(
			"   3 |   bread: daily",
			"     | ^^^^^^^",
		)

		assert.Equal(t, want, sliced.String())
		assert.Equal(t, want, whole.Slice(position.NewSpan(2, 3)).String())
	})
}

func TestView_AddLineOverlay(t *testing.T) {
	t.Parallel()

	view := newView(stringtest.LinesLF(letterRows(2)...))
	assert.Nil(t, view.Overlays(1))

	first := line.Overlay{Cols: position.NewSpan(0, 3), Kind: "test1"}
	second := line.Overlay{Cols: position.NewSpan(5, 10), Kind: "test2"}
	// These columns reach past the width of the line, and AddOverlay must
	// not cut them.
	wide := line.Overlay{Cols: position.NewSpan(-2, 99), Kind: "test1"}

	// Each call adds to the overlays of its line and keeps their columns.
	view.AddLineOverlay(1, first)
	view.AddLineOverlay(1, second, wide)

	assert.Equal(t, line.Overlays{first, second, wide}, view.Overlays(1))
	assert.Nil(t, view.Overlays(0))
}

func TestView_AddOverlay(t *testing.T) {
	t.Parallel()

	three := stringtest.Input(`
		key1: value1
		key2: value2
		key3: value3
	`)

	tcs := map[string]struct {
		input  string
		ranges []position.Range
		want   []position.Spans // Columns of the overlays on each line.
	}{
		"single line range": {
			input:  "key: value\n",
			ranges: []position.Range{yamltest.LineRange(0, 0, 5)},
			want:   []position.Spans{{position.NewSpan(0, 5)}},
		},
		"columns are clamped to the line": {
			input:  "key: value\n",
			ranges: []position.Range{yamltest.LineRange(0, -3, 99)},
			want:   []position.Spans{{position.NewSpan(0, len("key: value"))}},
		},
		// An empty range at a column inside the line, and a range that
		// starts past the end.
		"range covering no columns adds nothing": {
			input:  "key: value\n",
			ranges: []position.Range{yamltest.LineRange(0, 3, 3), yamltest.LineRange(0, 50, 60)},
			want:   []position.Spans{nil},
		},
		// The first line takes column 3 to its end, the middle line all of
		// its columns, and the last line its start to column 5.
		"multi-line range splits across lines": {
			input:  three,
			ranges: []position.Range{position.NewRange(position.New(0, 3), position.New(2, 5))},
			want: []position.Spans{
				{position.NewSpan(3, len("key1: value1"))},
				{position.NewSpan(0, len("key2: value2"))},
				{position.NewSpan(0, 5)},
			},
		},
		"multiple ranges": {
			input:  three,
			ranges: []position.Range{yamltest.LineRange(0, 0, 4), yamltest.LineRange(1, 0, 4)},
			want:   []position.Spans{{position.NewSpan(0, 4)}, {position.NewSpan(0, 4)}, nil},
		},
		// A range that starts before the first line and ends past the last
		// applies only to the lines that exist. A range entirely outside
		// the content adds nothing.
		"out of range lines are skipped": {
			input: stringtest.LinesLF(letterRows(2)...),
			ranges: []position.Range{
				position.NewRange(position.New(-1, 0), position.New(5, 3)),
				yamltest.LineRange(7, 0, 3),
			},
			want: []position.Spans{{position.NewSpan(0, 4)}, {position.NewSpan(0, 4)}},
		},
		// Both ranges end on the line before they start, one at column 0
		// and one past it.
		"inverted ranges add nothing": {
			input: stringtest.LinesLF(letterRows(3)...),
			ranges: []position.Range{
				position.NewRange(position.New(2, 0), position.New(1, 0)),
				position.NewRange(position.New(2, 0), position.New(1, 3)),
			},
			want: []position.Spans{nil, nil, nil},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			view := newView(tc.input)
			require.Equal(t, len(tc.want), view.Count())
			view.AddOverlay("test1", tc.ranges...)

			blended := newView(tc.input)
			blended.BlendOverlay("test1", tc.ranges...)

			for i, cols := range tc.want {
				// Each overlay carries the kind. One from AddOverlay
				// replaces the style under it, and one from BlendOverlay
				// blends with it.
				var want, wantBlended line.Overlays

				for _, span := range cols {
					want = append(want, line.Overlay{Kind: "test1", Cols: span})
					wantBlended = append(wantBlended, line.Overlay{Kind: "test1", Cols: span, Blend: true})
				}

				assert.Equal(t, want, view.Overlays(i), "line %d", i)
				assert.Equal(t, wantBlended, blended.Overlays(i), "line %d blended", i)
			}
		})
	}
}

func TestView_BlendOverlay(t *testing.T) {
	t.Parallel()

	// TestView_AddOverlay runs its ranges through BlendOverlay too. The
	// two kinds of overlay mix on one line in the order of the calls.
	view := newView("key: value\n")
	view.AddOverlay("test1", yamltest.LineRange(0, 0, 3))
	view.BlendOverlay("test2", yamltest.LineRange(0, 0, 3))

	assert.Equal(t, line.Overlays{
		{Kind: "test1", Cols: position.NewSpan(0, 3)},
		{Kind: "test2", Cols: position.NewSpan(0, 3), Blend: true},
	}, view.Overlays(0))
}

// TestView_Clone checks Clone together with Slice and Clip, which also
// return a copy of the view. A slice by a span over every line holds every
// line of the view, and a clip at least as wide as its lines shows them
// whole. Each copy shares the lines of the view and owns its decoration.
func TestView_Clone(t *testing.T) {
	t.Parallel()

	input := stringtest.Input(`
		key: value
		list:
		  - one
	`)

	tcs := map[string]func(*line.View) *line.View{
		"Clone": (*line.View).Clone,
		"Slice": func(v *line.View) *line.View { return v.Slice(position.NewSpan(0, 3)) },
		"Clip":  func(v *line.View) *line.View { return v.Clip(10) },
	}

	for name, copyOf := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			t.Run("shares lines", func(t *testing.T) {
				t.Parallel()

				view := newView(input)
				got := copyOf(view)

				require.NotSame(t, view, got)
				require.Equal(t, 3, got.Count())
				assert.Equal(t, view.Held().Content(), got.Held().Content())

				for i, ln := range view.All() {
					j, ok := got.Index(ln)
					require.True(t, ok, "line %d", i)
					assert.Equal(t, i, j)
				}
			})

			t.Run("carries decoration of its own", func(t *testing.T) {
				t.Parallel()

				overlay := line.Overlay{Cols: position.NewSpan(0, 5), Kind: "test1"}
				note := line.Annotation{Content: "original note", Placement: line.Below}

				view := newView(input)
				view.SetFlag(1, line.FlagDeleted)
				view.AddLineOverlay(1, overlay)
				view.AnnotateLine(1, note)

				got := copyOf(view)

				assert.Equal(t, flagsOf(view), flagsOf(got))
				assert.Equal(t, line.Overlays{overlay}, got.Overlays(1))
				assert.Equal(t, line.Annotations{note}, got.Annotations(1))

				// The copy takes decoration on a line that has some and on
				// a line that does not. The original does not change.
				got.SetFlag(1, line.FlagInserted)
				got.SetFlag(2, line.FlagInserted)
				got.AddLineOverlay(1, line.Overlay{Cols: position.NewSpan(5, 10), Kind: "test2"})
				got.AnnotateLine(1, line.Annotation{Content: "modified", Placement: line.Above})

				assert.Equal(t, []line.Flag{line.FlagDefault, line.FlagDeleted, line.FlagDefault}, flagsOf(view))
				assert.Equal(t, line.Overlays{overlay}, view.Overlays(1))
				assert.Equal(t, line.Annotations{note}, view.Annotations(1))
				assert.Len(t, got.Overlays(1), 2)
				assert.Len(t, got.Annotations(1), 2)
			})

			t.Run("decoration is independent in both directions", func(t *testing.T) {
				t.Parallel()

				view := newView(input)
				got := copyOf(view)

				got.AddOverlay(kind.GenericHighlight, yamltest.LineRange(0, 0, 3))
				got.AnnotateLine(1, line.Annotation{Content: "note", Placement: line.Below})
				got.SetFlag(2, line.FlagInserted)

				assert.Empty(t, view.Overlays(0))
				assert.Empty(t, view.Annotations(1))
				assert.Equal(t, line.FlagDefault, view.Flag(2))

				view.AddOverlay(kind.GenericError, yamltest.LineRange(1, 0, 3))
				view.AnnotateLine(0, line.Annotation{Content: "other", Placement: line.Above})
				view.SetFlag(0, line.FlagDeleted)

				assert.Empty(t, got.Overlays(1))
				assert.Empty(t, got.Annotations(0))
				assert.Equal(t, line.FlagDefault, got.Flag(0))

				// Decorating one does not change the other.
				require.Len(t, got.Overlays(0), 1)
			})

			t.Run("undecorated", func(t *testing.T) {
				t.Parallel()

				got := copyOf(newView(input))

				for i := range got.All() {
					assert.Equal(t, line.FlagDefault, got.Flag(i))
					assert.Nil(t, got.Overlays(i))
					assert.Nil(t, got.Annotations(i))
				}
			})
		})
	}

	t.Run("empty", func(t *testing.T) {
		t.Parallel()

		clone := line.NewView(line.Lines{}).Clone()

		require.NotNil(t, clone)
		assert.Equal(t, 0, clone.Count())
	})
}

func TestView_Index(t *testing.T) {
	t.Parallel()

	input := stringtest.JoinLF(letterRows(4)...)

	view := newView(input)
	other := newView(input)

	a, b := view.Line(0), view.Line(1)
	repeated := line.NewView(line.Collect(a, b, a, b, a))

	tcs := map[string]struct {
		view *line.View
		line *line.Line
		want int
		ok   bool
	}{
		"line of the view": {
			view: view,
			line: view.Line(2),
			want: 2,
			ok:   true,
		},
		"line of a view over held lines": {
			view: line.NewView(view.Slice(position.NewSpan(1, 3)).Held()),
			line: view.Line(2),
			want: 1,
			ok:   true,
		},
		"first copy of a repeated line": {
			view: repeated,
			line: a,
			want: 0,
			ok:   true,
		},
		"later copy of a repeated line a slice holds": {
			view: repeated.Slice(position.NewSpan(1, 5)),
			line: a,
			want: 2,
			ok:   true,
		},
		"last copy of a repeated line a slice holds": {
			view: repeated.Slice(position.NewSpan(3, 5)),
			line: a,
			want: 4,
			ok:   true,
		},
		"repeated line a slice holds no copy of": {
			view: repeated.Slice(position.NewSpan(1, 2), position.NewSpan(3, 4)),
			line: a,
		},
		"line a slice holds through overlapping spans": {
			view: view.Slice(position.NewSpan(2, 4), position.NewSpan(2, 3)),
			line: view.Line(2),
			want: 2,
			ok:   true,
		},
		"line of a slice that dropped it": {
			view: view.Slice(position.NewSpan(0, 2)),
			line: view.Line(2),
		},
		"line of other content with the same text": {
			view: view,
			line: other.Line(2),
		},
		"nil line": {
			view: view,
			line: nil,
		},
		"nil view": {
			view: nil,
			line: view.Line(0),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, ok := tc.view.Index(tc.line)
			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestView_Slice(t *testing.T) {
	t.Parallel()

	// TestSequence checks the lines that a slice holds, and TestView_Clone
	// checks that a slice is a copy that owns its decoration.
	input := stringtest.JoinLF(letterRows(4)...)

	// Decorated returns a view with a distinct flag, overlay, and
	// annotation on every line so a test can check a slice against its
	// source.
	decorated := func() *line.View {
		view := newView(input)

		for i, ln := range view.All() {
			view.SetFlag(i, line.Flag(i))
			view.AddLineOverlay(i, line.Overlay{Cols: position.NewSpan(0, i+1), Kind: "test"})
			view.AnnotateLine(i, line.Annotation{
				Content:   ln.Content(),
				Placement: line.Below,
				Cols:      position.NewSpan(0, i+1),
			})
		}

		return view
	}

	t.Run("carries decoration", func(t *testing.T) {
		t.Parallel()

		view := decorated()
		got := view.Slice(position.NewSpan(3, 4), position.NewSpan(1, 2))

		require.Equal(t, 2, got.Count())

		// The slice keeps the indices of the source.
		assert.Equal(t, line.Flag(3), got.Flag(3))
		require.Len(t, got.Overlays(3), 1)
		assert.Equal(t, position.NewSpan(0, 4), got.Overlays(3)[0].Cols)
		require.Len(t, got.Annotations(3), 1)
		assert.Equal(t, "d: 4", got.Annotations(3)[0].Content)

		assert.Equal(t, line.Flag(1), got.Flag(1))
		require.Len(t, got.Overlays(1), 1)
		assert.Equal(t, position.NewSpan(0, 2), got.Overlays(1)[0].Cols)
		require.Len(t, got.Annotations(1), 1)
		assert.Equal(t, "b: 2", got.Annotations(1)[0].Content)

		// The slice drops the decoration of a line that it does not hold.
		assert.Equal(t, line.FlagDefault, got.Flag(2))
		assert.Empty(t, got.Overlays(2))
		assert.Empty(t, got.Annotations(2))
	})

	t.Run("keeps the coordinates of the content", func(t *testing.T) {
		t.Parallel()

		// Decorating before or after slicing renders the same, because a
		// slice takes ranges and indices in the coordinates of its
		// content.
		rng := yamltest.LineRange(2, 3, 4)
		ann := line.Annotation{Content: "here", Placement: line.Below, Cols: position.NewSpan(3, 4)}

		before := newView(input)
		before.AddOverlay("test", rng)
		before.AnnotateLine(2, ann)

		before = before.Slice(position.NewSpan(2, 4))

		after := newView(input).Slice(position.NewSpan(2, 4))
		after.AddOverlay("test", rng)
		after.AnnotateLine(2, ann)

		want := stringtest.JoinLF(
			"   3 | c: 3",
			"     |    ^ here",
			"   4 | d: 4",
		)
		assert.Equal(t, want, before.String())
		assert.Equal(t, want, after.String())
	})

	t.Run("a slice of a slice narrows it", func(t *testing.T) {
		t.Parallel()

		view := newView(input)
		got := view.Slice(position.NewSpan(1, 4)).Slice(position.NewSpan(0, 3))

		assert.Equal(t, []string{"b: 2", "c: 3"}, contentsOf(got.All()))
		assert.True(t, got.Contains(1))
		assert.False(t, got.Contains(0))
		assert.False(t, got.Contains(3))
	})

	t.Run("decoration on a line the slice does not hold never renders", func(t *testing.T) {
		t.Parallel()

		view := newView(input).Slice(position.NewSpan(0, 2))
		view.AddOverlay("test", yamltest.LineRange(3, 0, 4))
		view.AnnotateLine(3, line.Annotation{Content: "hidden", Placement: line.Below})

		assert.Len(t, view.Overlays(3), 1)
		assert.Equal(t, stringtest.JoinLF("   1 | a: 1", "   2 | b: 2"), view.String())
	})

	t.Run("String renders the sliced lines", func(t *testing.T) {
		t.Parallel()

		view := decorated()
		got := view.Slice(position.NewSpan(2, 3))

		assert.Equal(t, stringtest.JoinLF("   3 - c: 3", "     | ^^^ c: 3"), got.String())
	})
}

// TestView_Slice_CostIndependentOfContent checks that a slice of a view
// allocates about the same in a long view as in a short one. The test
// reads the allocations of the whole process, so it does not run in
// parallel.
//
//nolint:paralleltest // See above.
func TestView_Slice_CostIndependentOfContent(t *testing.T) {
	const (
		smallLen = 1000
		largeLen = 20000
	)

	// SliceBytes returns the bytes that a slice of the same 50-line window
	// of a decorated view over n lines allocates.
	sliceBytes := func(t *testing.T, n int) int64 {
		t.Helper()

		view := line.NewView(newLines(yamltest.GenerateYAML(n)))
		view.SetFlag(110, line.FlagInserted)
		view.AddLineOverlay(120, line.Overlay{Cols: position.NewSpan(0, 3), Kind: kind.GenericHighlight})
		view.AnnotateLine(130, line.Annotation{Content: "note", Placement: line.Below})

		var got *line.View

		allocated := yamltest.AllocatedBytes(func() {
			got = view.Slice(position.NewSpan(100, 150))
		})

		require.Equal(t, 50, got.Count())
		assert.Equal(t, line.FlagInserted, got.Flag(110))
		assert.Len(t, got.Overlays(120), 1)
		assert.Len(t, got.Annotations(130), 1)

		return int64(allocated)
	}

	small := sliceBytes(t, smallLen)
	large := sliceBytes(t, largeLen)

	// A slice that allocates even one byte per line of content grows by
	// the number of lines that the larger content adds.
	assert.Less(t, large-small, int64(largeLen-smallLen),
		"slice of %d lines allocates %d B, slice of %d lines allocates %d B",
		smallLen, small, largeLen, large)
}

func TestView_String_Flags(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		decorate func(view *line.View) *line.View
		input    string
		want     string
	}{
		"inserted line": {
			input: stringtest.LinesLF("a: 1", "b: 2"),
			decorate: func(view *line.View) *line.View {
				view.SetFlag(1, line.FlagInserted)

				return view
			},
			want: stringtest.JoinLF(
				"   1 | a: 1",
				"   2 + b: 2",
			),
		},
		"deleted line": {
			input: stringtest.LinesLF("a: 1", "b: 2"),
			decorate: func(view *line.View) *line.View {
				view.SetFlag(0, line.FlagDeleted)

				return view
			},
			want: stringtest.JoinLF(
				"   1 - a: 1",
				"   2 | b: 2",
			),
		},
		"flag set back to the default": {
			input: stringtest.LinesLF("a: 1", "b: 2"),
			decorate: func(view *line.View) *line.View {
				view.SetFlag(0, line.FlagDeleted)
				view.SetFlag(0, line.FlagDefault)

				return view
			},
			want: stringtest.JoinLF(
				"   1 | a: 1",
				"   2 | b: 2",
			),
		},
		"flag without a marker keeps the bar": {
			input: stringtest.LinesLF("a: 1", "b: 2"),
			decorate: func(view *line.View) *line.View {
				view.SetFlag(1, line.Flag(7))

				return view
			},
			want: stringtest.JoinLF(
				"   1 | a: 1",
				"   2 | b: 2",
			),
		},
		"deleted sequence item": {
			input: stringtest.LinesLF("ports:", "  - 80"),
			decorate: func(view *line.View) *line.View {
				view.SetFlag(1, line.FlagDeleted)

				return view
			},
			want: stringtest.JoinLF(
				"   1 | ports:",
				"   2 -   - 80",
			),
		},
		"annotation rows of a flagged line keep the bar": {
			input: stringtest.LinesLF("a: 1", "b: 2"),
			decorate: func(view *line.View) *line.View {
				view.SetFlag(1, line.FlagInserted)
				view.AnnotateLine(
					1,
					line.Annotation{Content: "@@ -1 +1,2 @@", Kind: kind.UIHunkHeader, Placement: line.Above},
				)
				view.AnnotateLine(
					1,
					line.Annotation{Content: "new", Placement: line.Below, Cols: position.NewSpan(3, 4)},
				)

				return view
			},
			want: stringtest.JoinLF(
				"   1 | a: 1",
				"     | @@ -1 +1,2 @@",
				"   2 + b: 2",
				"     |    ^ new",
			),
		},
		"overlay on a flagged line": {
			input: stringtest.LinesLF("a: 1", "b: 2"),
			decorate: func(view *line.View) *line.View {
				view.SetFlag(0, line.FlagDeleted)
				view.AddOverlay(kind.GenericHighlight, yamltest.LineRange(0, 0, 1))

				return view
			},
			want: stringtest.JoinLF(
				"   1 - a: 1",
				"   2 | b: 2",
			),
		},
		"number column wider than four": {
			input: strings.Repeat("a: 1\n", 10000),
			decorate: func(view *line.View) *line.View {
				view.SetFlag(9998, line.FlagDeleted)
				view.SetFlag(9999, line.FlagInserted)

				return view.Slice(position.NewSpan(9997, 10000))
			},
			want: stringtest.JoinLF(
				" 9998 | a: 1",
				" 9999 - a: 1",
				"10000 + a: 1",
			),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := tc.decorate(newView(tc.input))

			assert.Equal(t, tc.want, got.String())
		})
	}
}

func TestView_String(t *testing.T) {
	t.Parallel()

	t.Run("multiple lines", func(t *testing.T) {
		t.Parallel()

		input := stringtest.Input(`
			key1: value1
			key2: value2
		`)
		view := newView(input)

		assert.Equal(t, view.Held().String(), view.String())
		assert.Equal(t, stringtest.JoinLF("   1 | key1: value1", "   2 | key2: value2"), view.String())
	})

	t.Run("annotations on several lines", func(t *testing.T) {
		t.Parallel()

		view := newView(stringtest.LinesLF(letterRows(3)...))
		view.AnnotateLine(0, line.Annotation{Content: "top", Placement: line.Above})
		view.AnnotateLine(2, line.Annotation{Content: "bottom", Placement: line.Below, Cols: position.NewSpan(3, 4)})

		want := stringtest.JoinLF(
			"     | top",
			"   1 | a: 1",
			"   2 | b: 2",
			"   3 | c: 3",
			"     |    ^ bottom",
		)

		assert.Equal(t, want, view.String())
	})

	t.Run("overlays do not render", func(t *testing.T) {
		t.Parallel()

		view := newView("key: value\n")
		view.AddOverlay("test1", yamltest.LineRange(0, 0, 3))
		view.BlendOverlay("test2", yamltest.LineRange(0, 5, 7))

		assert.Equal(t, "   1 | key: value", view.String())
	})

	t.Run("annotations and marks on one line", func(t *testing.T) {
		t.Parallel()

		// The marks of a line that holds a price below its bound and a
		// deprecated field.
		const spec = "spec: {price: 0, legacyPricing: true}"

		errorOverlay := line.Overlay{Kind: kind.GenericError, Cols: position.NewSpan(14, 15)}
		warnOverlay := line.Overlay{Kind: kind.GenericWarn, Cols: position.NewSpan(17, 30)}
		errorAnn := line.Annotation{
			Content:   "0 is less than 1",
			Kind:      kind.TextError,
			Placement: line.Below,
			Cols:      errorOverlay.Cols,
		}
		warnAnn := line.Annotation{
			Content:   `warning: deprecated field "legacyPricing"`,
			Kind:      kind.TextWarn,
			Placement: line.Below,
			Cols:      warnOverlay.Cols,
		}

		// Below returns an annotation below the line that labels the
		// columns from start up to end with msg.
		below := func(start, end int, msg string) line.Annotation {
			return line.Annotation{Content: msg, Placement: line.Below, Cols: position.NewSpan(start, end)}
		}

		tcs := map[string]struct {
			input       string
			want        string
			ranges      []position.Range // Ranges that AddOverlay marks with the kind test1.
			overlays    line.Overlays    // Overlays that AddLineOverlay adds as they are.
			annotations []line.Annotation
		}{
			"an empty span marks the column at the end of the line": {
				input:       "key: value",
				annotations: []line.Annotation{below(10, 10, "")},
				want:        stringtest.JoinLF("   1 | key: value", "     |           ^"),
			},
			"a span past the content marks its start": {
				input:       "key: value",
				annotations: []line.Annotation{below(12, 14, "")},
				want:        stringtest.JoinLF("   1 | key: value", "     |             ^"),
			},
			"a span that runs past the content stops at its end": {
				input:       "key: value",
				annotations: []line.Annotation{below(5, 14, "")},
				want:        stringtest.JoinLF("   1 | key: value", "     |      ^^^^^"),
			},
			"a span that starts before the first column starts at it": {
				input:       "key: value",
				annotations: []line.Annotation{below(-2, 3, "")},
				want:        stringtest.JoinLF("   1 | key: value", "     | ^^^"),
			},
			// Overlays style the columns and do not draw a caret, so a
			// blend and a replacing overlay alike leave the line without a
			// row below.
			"overlays render no row": {
				input:    "key: value",
				ranges:   []position.Range{yamltest.LineRange(0, 0, 3)},
				overlays: line.Overlays{{Kind: "test2", Cols: position.NewSpan(5, 7), Blend: true}},
				want:     "   1 | key: value",
			},
			"each severity gets its own row, errors first": {
				input:       spec,
				overlays:    line.Overlays{warnOverlay, errorOverlay},
				annotations: []line.Annotation{warnAnn, errorAnn},
				want: stringtest.JoinLF(
					"   1 | spec: {price: 0, legacyPricing: true}",
					"     |               ^ 0 is less than 1",
					`     |                  ^^^^^^^^^^^^^ warning: deprecated field "legacyPricing"`,
				),
			},
			"a warning alone marks its own columns": {
				input:       spec,
				overlays:    line.Overlays{warnOverlay, errorOverlay},
				annotations: []line.Annotation{warnAnn},
				want: stringtest.JoinLF(
					"   1 | spec: {price: 0, legacyPricing: true}",
					`     |                  ^^^^^^^^^^^^^ warning: deprecated field "legacyPricing"`,
				),
			},
			"empty annotations draw the carets of their own columns": {
				input:    spec,
				overlays: line.Overlays{warnOverlay, errorOverlay},
				annotations: []line.Annotation{
					{Kind: kind.TextWarn, Placement: line.Below, Cols: warnOverlay.Cols},
					{Kind: kind.TextError, Placement: line.Below, Cols: errorOverlay.Cols},
				},
				want: stringtest.JoinLF(
					"   1 | spec: {price: 0, legacyPricing: true}",
					"     |               ^",
					"     |                  ^^^^^^^^^^^^^",
				),
			},
			// A document minified onto one line holds several problems,
			// and each message sits beside the carets of its own run.
			"each run gets a row of its own in column order": {
				input: `{"a": "x", "b": true, "c": -1}`,
				annotations: []line.Annotation{
					below(27, 29, "must be positive"),
					below(6, 9, "must be a number"),
					below(16, 20, "must be a string"),
				},
				want: stringtest.JoinLF(
					`   1 | {"a": "x", "b": true, "c": -1}`,
					"     |       ^^^ must be a number",
					"     |                 ^^^^ must be a string",
					"     |                            ^^ must be positive",
				),
			},
			"messages on one run share its row": {
				input:       "key: value",
				annotations: []line.Annotation{below(5, 10, "bad value"), below(5, 10, ""), below(5, 10, "too long")},
				want:        stringtest.JoinLF("   1 | key: value", "     |      ^^^^^ bad value; too long"),
			},
			"a run without a message draws its carets alone": {
				input:       "key: value",
				annotations: []line.Annotation{below(5, 10, "bad value"), below(0, 3, "")},
				want: stringtest.JoinLF(
					"   1 | key: value",
					"     | ^^^",
					"     |      ^^^^^ bad value",
				),
			},
			"runs that start at one column come shorter first": {
				input:       "key: value",
				annotations: []line.Annotation{below(5, 10, "long"), below(5, 7, "short")},
				want: stringtest.JoinLF(
					"   1 | key: value",
					"     |      ^^ short",
					"     |      ^^^^^ long",
				),
			},
			"overlapping runs get a row each": {
				input:       "key: v",
				annotations: []line.Annotation{below(1, 3, ""), below(2, 5, "")},
				want: stringtest.JoinLF(
					"   1 | key: v",
					"     |  ^^",
					"     |   ^^^",
				),
			},
			// Each CJK rune renders two cells wide, so the columns before
			// the marked ones are worth two carets each.
			"carets sit under wide runes": {
				input:       "名前: value",
				annotations: []line.Annotation{below(4, 9, "bad")},
				want: stringtest.JoinLF(
					"   1 | 名前: value",
					"     |       ^^^^^ bad",
				),
			},
			"a wide rune gets two carets": {
				input:       "名前: v",
				annotations: []line.Annotation{below(1, 2, "")},
				want:        stringtest.JoinLF("   1 | 名前: v", "     |   ^^"),
			},
			// The row above the line starts at the column of the
			// annotation as the content row renders it. Its padding thus
			// counts two cells for each wide character, as that of the
			// caret row does.
			"annotation above sits over wide runes": {
				input: "名前: v",
				annotations: []line.Annotation{
					{Content: "above", Placement: line.Above, Cols: position.NewSpan(2, 2)},
					below(2, 2, "below"),
				},
				want: stringtest.JoinLF(
					"     |     above",
					"   1 | 名前: v",
					"     |     ^ below",
				),
			},
			// The acute accent renders on the e before it, so a mark on
			// the accent's column sits under the e, and the message
			// follows.
			"carets on a combining mark sit under its base": {
				input:       "k: e\u0301x",
				annotations: []line.Annotation{below(4, 5, "here")},
				want: stringtest.JoinLF(
					"   1 | k: e\u0301x",
					"     |    ^ here",
				),
			},
			"a lone combining mark marks the next column": {
				input:       "\u0301x",
				annotations: []line.Annotation{below(0, 1, "")},
				want:        stringtest.JoinLF("   1 | \u0301x", "     | ^"),
			},
			"a zero-width space marks the next column": {
				input:       "k: a\u200bb",
				annotations: []line.Annotation{below(4, 5, "")},
				want:        stringtest.JoinLF("   1 | k: a\u200bb", "     |     ^"),
			},
			"a zero-width space at the end marks the column past it": {
				input:       "k: a\u200b",
				annotations: []line.Annotation{below(4, 5, "")},
				want:        stringtest.JoinLF("   1 | k: a\u200b", "     |     ^"),
			},
			// The content row renders a zero-width joiner (ZWJ) sequence
			// or a keycap as one cluster of two cells. So the columns
			// before x count exactly two cells, and the caret lands under
			// x, at the column where x starts in the row above.
			"carets sit under a zwj sequence": {
				input: "a: \"\U0001F468\u200d\U0001F469\" x",
				annotations: []line.Annotation{
					{Content: "above", Placement: line.Above, Cols: position.NewSpan(9, 10)},
					below(9, 10, "below"),
				},
				want: stringtest.JoinLF(
					"     |         above",
					"   1 | a: \"\U0001F468\u200d\U0001F469\" x",
					"     |         ^ below",
				),
			},
			"carets sit under a keycap": {
				input: "a: 1\ufe0f\u20e3 x",
				annotations: []line.Annotation{
					{Content: "above", Placement: line.Above, Cols: position.NewSpan(7, 8)},
					below(7, 8, "below"),
				},
				want: stringtest.JoinLF(
					"     |       above",
					"   1 | a: 1\ufe0f\u20e3 x",
					"     |       ^ below",
				),
			},
			// The joiner and the second emoji render as part of the
			// cluster that the first emoji starts, so a mark on either
			// sits under it.
			"a mark inside a grapheme cluster sits under its first rune": {
				input:       "a: \U0001F468\u200d\U0001F469 x",
				annotations: []line.Annotation{below(5, 6, "")},
				want: stringtest.JoinLF(
					"   1 | a: \U0001F468\u200d\U0001F469 x",
					"     |    ^^",
				),
			},
			"control characters render as pictures": {
				input: "a: \"x\ty\x1b\"",
				annotations: []line.Annotation{
					{Content: "tab\x1bhere", Placement: line.Above},
					below(3, 9, "a\x1bb"),
				},
				want: stringtest.JoinLF(
					"     | tab\u241bhere",
					"   1 | a: \"x\u2409y\u241b\"",
					"     |    ^^^^^^ a\u241bb",
				),
			},
			"no annotation": {
				input:       "key: value",
				annotations: nil,
				want:        "   1 | key: value",
			},
			"annotation below at start": {
				input:       "key: value",
				annotations: []line.Annotation{{Content: "error here", Placement: line.Below}},
				want:        stringtest.JoinLF("   1 | key: value", "     | ^ error here"),
			},
			"annotation below with padding": {
				input:       "key: value",
				annotations: []line.Annotation{below(4, 4, "note")},
				want:        stringtest.JoinLF("   1 | key: value", "     |     ^ note"),
			},
			"annotation above": {
				input:       "key: value",
				annotations: []line.Annotation{{Content: "@@ hunk header @@", Placement: line.Above}},
				want:        stringtest.JoinLF("     | @@ hunk header @@", "   1 | key: value"),
			},
			"annotation above without content adds no row": {
				input:       "key: value",
				annotations: []line.Annotation{{Content: "", Placement: line.Above, Cols: position.NewSpan(2, 2)}},
				want:        "   1 | key: value",
			},
			"annotations below without content get a caret each": {
				input:       "key: value",
				annotations: []line.Annotation{below(4, 4, ""), below(2, 2, "")},
				want:        stringtest.JoinLF("   1 | key: value", "     |   ^", "     |     ^"),
			},
			"annotations above of each kind get a row of their own": {
				input: "key: value",
				annotations: []line.Annotation{
					{Content: "@@ hunk header @@", Kind: kind.UIHunkHeader, Placement: line.Above},
					{Content: "first", Placement: line.Above, Cols: position.NewSpan(5, 9)},
					{Content: "", Kind: kind.UISeparator, Placement: line.Above},
					{Content: "second", Kind: kind.UIAnnotation, Placement: line.Above, Cols: position.NewSpan(2, 3)},
				},
				want: stringtest.JoinLF(
					"     | @@ hunk header @@",
					"     |   second; first",
					"   1 | key: value",
				),
			},
			"a separator below labels the line without carets": {
				input: "key: value",
				annotations: []line.Annotation{
					{
						Content:   "and 2 more",
						Kind:      kind.UISeparator,
						Placement: line.Below,
						Cols:      position.NewSpan(5, 10),
					},
					below(5, 10, "note"),
					{Content: "error", Kind: kind.TextError, Placement: line.Below},
				},
				want: stringtest.JoinLF(
					"   1 | key: value",
					"     | ^ error",
					"     |      ^^^^^ note",
					"     | and 2 more",
				),
			},
			"labels of the line below share a row for each kind": {
				input: "key: value",
				annotations: []line.Annotation{
					{Content: "second", Kind: kind.UISeparator, Placement: line.Below, Cols: position.NewSpan(5, 10)},
					{Content: "first\tcut", Kind: kind.UISeparator, Placement: line.Below},
					{Content: "", Kind: kind.UISeparator, Placement: line.Below},
					{Content: "header", Kind: kind.UIHunkHeader, Placement: line.Below},
				},
				want: stringtest.JoinLF(
					"   1 | key: value",
					"     | first\u2409cut; second",
					"     | header",
				),
			},
			"a separator below without content adds no row": {
				input:       "key: value",
				annotations: []line.Annotation{{Kind: kind.UISeparator, Placement: line.Below}},
				want:        "   1 | key: value",
			},
			"annotations above and below": {
				input: "key: value",
				annotations: []line.Annotation{
					{Content: "@@ hunk header @@", Placement: line.Above},
					below(2, 2, "note"),
				},
				want: stringtest.JoinLF(
					"     | @@ hunk header @@",
					"   1 | key: value",
					"     |   ^ note",
				),
			},
			"annotations below of each kind get rows of their own, errors first": {
				input: "key: value",
				annotations: []line.Annotation{
					below(0, 0, "hint"),
					{Content: "bad value", Kind: kind.TextError, Placement: line.Below, Cols: position.NewSpan(5, 5)},
				},
				want: stringtest.JoinLF(
					"   1 | key: value",
					"     |      ^ bad value",
					"     | ^ hint",
				),
			},
			"one run of two kinds gets a row for each": {
				input: "key: value",
				annotations: []line.Annotation{
					below(5, 10, "hint"),
					{Content: "bad value", Kind: kind.TextError, Placement: line.Below, Cols: position.NewSpan(5, 10)},
				},
				want: stringtest.JoinLF(
					"   1 | key: value",
					"     |      ^^^^^ bad value",
					"     |      ^^^^^ hint",
				),
			},
			"negative column is not padded": {
				input:       "key: value",
				annotations: []line.Annotation{below(-3, -3, "note")},
				want:        stringtest.JoinLF("   1 | key: value", "     | ^ note"),
			},

			// A column more than 1024 columns past the end of the content
			// starts 1024 columns past it, after every cell of the
			// content, as the printer starts it.
			"below at the max column": {
				input:       "a: 1",
				annotations: []line.Annotation{below(math.MaxInt, math.MaxInt, "msg")},
				want:        stringtest.JoinLF("   1 | a: 1", "     | "+strings.Repeat(" ", 4+1024)+"^ msg"),
			},
			"above at the max column": {
				input: "a: 1",
				annotations: []line.Annotation{
					{Content: "msg", Placement: line.Above, Cols: position.NewSpan(math.MaxInt, math.MaxInt)},
				},
				want: stringtest.JoinLF("     | "+strings.Repeat(" ", 4+1024)+"msg", "   1 | a: 1"),
			},
			"below past the bound": {
				input:       "a: 1",
				annotations: []line.Annotation{below(1<<32, 1<<32, "msg")},
				want:        stringtest.JoinLF("   1 | a: 1", "     | "+strings.Repeat(" ", 4+1024)+"^ msg"),
			},
			"above past the bound": {
				input: "a: 1",
				annotations: []line.Annotation{
					{Content: "msg", Placement: line.Above, Cols: position.NewSpan(1<<32, 1<<32)},
				},
				want: stringtest.JoinLF("     | "+strings.Repeat(" ", 4+1024)+"msg", "   1 | a: 1"),
			},
			"below at the bound": {
				input:       "a: 1",
				annotations: []line.Annotation{below(4+1024, 4+1024, "msg")},
				want:        stringtest.JoinLF("   1 | a: 1", "     | "+strings.Repeat(" ", 4+1024)+"^ msg"),
			},
			"below at the max column after wide runes": {
				input:       "k: 日本語",
				annotations: []line.Annotation{below(math.MaxInt, math.MaxInt, "msg")},
				want:        stringtest.JoinLF("   1 | k: 日本語", "     | "+strings.Repeat(" ", 9+1024)+"^ msg"),
			},
			"above at the max column after wide runes": {
				input: "k: 日本語",
				annotations: []line.Annotation{
					{Content: "msg", Placement: line.Above, Cols: position.NewSpan(math.MaxInt, math.MaxInt)},
				},
				want: stringtest.JoinLF("     | "+strings.Repeat(" ", 9+1024)+"msg", "   1 | k: 日本語"),
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				view := newView(tc.input + "\n")
				view.AddOverlay("test1", tc.ranges...)
				view.AddLineOverlay(0, tc.overlays...)
				view.AnnotateLine(0, tc.annotations...)

				assert.Equal(t, tc.want, view.String())
			})
		}
	})
}

func TestView_OutOfRange(t *testing.T) {
	t.Parallel()

	tcs := map[string]func(v *line.View, i int){
		"Flag":           func(v *line.View, i int) { v.Flag(i) },
		"SetFlag":        func(v *line.View, i int) { v.SetFlag(i, line.FlagInserted) },
		"Annotations":    func(v *line.View, i int) { v.Annotations(i) },
		"AnnotateLine":   func(v *line.View, i int) { v.AnnotateLine(i, line.Annotation{Content: "x"}) },
		"Overlays":       func(v *line.View, i int) { v.Overlays(i) },
		"AddLineOverlay": func(v *line.View, i int) { v.AddLineOverlay(i, line.Overlay{}) },
		"Windows":        func(v *line.View, i int) { v.Windows(i) },
	}

	for name, call := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for _, i := range []int{-1, 2, 99} {
				// Undecorated, so the check happens before any slice
				// exists.
				view := newView(stringtest.LinesLF(letterRows(2)...))

				assert.Panics(t, func() { call(view, i) }, "index %d on undecorated view", i)

				// Decorated, so every slice exists and is bounds-checked.
				view.SetFlag(0, line.FlagInserted)
				view.AnnotateLine(0, line.Annotation{Content: "x"})
				view.AddLineOverlay(0, line.Overlay{})

				assert.Panics(t, func() { call(view, i) }, "index %d on decorated view", i)
			}

			assert.Panics(t, func() { call(line.NewView(line.Lines{}), 0) }, "index 0 on empty view")
		})
	}
}

func TestView_Hunks(t *testing.T) {
	t.Parallel()

	input := stringtest.JoinLF(letterRows(8)...)

	separators := func(v *line.View) []int {
		var out []int

		for i := range v.All() {
			for _, ann := range v.Annotations(i) {
				if ann.Kind == kind.UISeparator {
					out = append(out, i)
				}
			}
		}

		return out
	}

	t.Run("keeps context around every kind of decoration", func(t *testing.T) {
		t.Parallel()

		view := newView(input)
		view.SetFlag(0, line.FlagInserted)
		view.AddOverlay("test", yamltest.LineRange(7, 0, 1))
		view.AnnotateLine(4, line.Annotation{Content: "here", Placement: line.Below})

		got := view.Hunks(1)

		assert.Equal(t, []string{"a: 1", "b: 2", "d: 4", "e: 5", "f: 6", "g: 7", "h: 8"}, contentsOf(got.All()))
		assert.Equal(t, []int{3}, separators(got), "one separator, above the second hunk")
		assert.Equal(t, line.FlagInserted, got.Flag(0))
		assert.Len(t, got.Overlays(7), 1)
		assert.Len(t, got.Annotations(4), 1)
	})

	t.Run("holds the context around each annotated line", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]struct {
			held           []position.Span // Spans the view holds, or none for every line.
			annotated      []int           // Lines that get an annotation.
			want           []string
			wantSeparators []int
			context        int
		}{
			"touching windows share a hunk": {
				annotated: []int{1, 5},
				context:   2,
				want:      []string{"a: 1", "b: 2", "c: 3", "d: 4", "e: 5", "f: 6", "g: 7", "h: 8"},
			},
			"a negative context shows the decorated lines alone": {
				annotated:      []int{1, 6},
				context:        -1,
				want:           []string{"b: 2", "g: 7"},
				wantSeparators: []int{6},
			},
			"a slice yields hunks within the slice": {
				held:           []position.Span{position.NewSpan(2, 8)},
				annotated:      []int{2, 7},
				context:        1,
				want:           []string{"c: 3", "d: 4", "g: 7", "h: 8"},
				wantSeparators: []int{6},
			},
			// The view skips line d, so the context of the second hunk
			// starts on a line that the view does not hold.
			"the separator goes above the first line the hunk holds": {
				held:           []position.Span{position.NewSpan(0, 3), position.NewSpan(4, 8)},
				annotated:      []int{0, 4},
				context:        1,
				want:           []string{"a: 1", "b: 2", "e: 5", "f: 6"},
				wantSeparators: []int{4},
			},
			// The view skips lines c through f, so both contexts hold
			// lines a, b, g, and h. A context of 1 keeps two hunks, and a
			// context of 3 merges them into one across the gap. The same
			// lines get the same separators at either context.
			"two hunks beside a gap the view skips": {
				held:           []position.Span{position.NewSpan(0, 2), position.NewSpan(6, 8)},
				annotated:      []int{1, 6},
				context:        1,
				want:           []string{"a: 1", "b: 2", "g: 7", "h: 8"},
				wantSeparators: []int{6},
			},
			"one hunk across a gap the view skips": {
				held:           []position.Span{position.NewSpan(0, 2), position.NewSpan(6, 8)},
				annotated:      []int{1, 6},
				context:        3,
				want:           []string{"a: 1", "b: 2", "g: 7", "h: 8"},
				wantSeparators: []int{6},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				// Without held spans, the view holds every line.
				view := newView(input)
				if tc.held != nil {
					view = view.Slice(tc.held...)
				}

				for _, i := range tc.annotated {
					view.AnnotateLine(i, line.Annotation{Content: "note", Placement: line.Below})
				}

				got := view.Hunks(tc.context)

				assert.Equal(t, tc.want, contentsOf(got.All()))
				assert.Equal(t, tc.wantSeparators, separators(got))
			})
		}
	})

	t.Run("no decoration yields no line", func(t *testing.T) {
		t.Parallel()

		view := newView(input)

		got := view.Hunks(2)

		assert.Equal(t, 0, got.Count())
		assert.Same(t, view.Line(7), got.Line(7), "the content is still the whole")
		assert.Panics(t, func() { got.Line(8) })
	})

	t.Run("hunks of hunks match hunks of the view", func(t *testing.T) {
		t.Parallel()

		// The hunks at context 2 hold a separator above line g, a context
		// line, which must not count as decoration when narrowed.
		view := newView(stringtest.JoinLF(letterRows(10)...))
		view.AnnotateLine(1, line.Annotation{Content: "x", Placement: line.Below})
		view.AnnotateLine(8, line.Annotation{Content: "y", Placement: line.Below})

		hunks := view.Hunks(2)
		require.Equal(t, []int{6}, separators(hunks))

		for _, context := range []int{0, 1, 2} {
			want := view.Hunks(context)
			got := hunks.Hunks(context)

			assert.Equal(t, want.String(), got.String(), "context %d", context)
			assert.Equal(t, separators(want), separators(got), "context %d", context)
		}

		assert.Equal(t, []int{6}, separators(hunks), "narrowing leaves the hunks as they were")
	})

	t.Run("drops a hunk header above a line", func(t *testing.T) {
		t.Parallel()

		// A diff view of hunks carries a header above the first line of
		// each hunk, here a context line. The header does not mark the
		// line, and its counts do not match a narrower hunk.
		view := newView(input)
		header := line.Annotation{Content: "@@ -2,4 +2,4 @@", Kind: kind.UIHunkHeader, Placement: line.Above}
		view.AnnotateLine(1, header)
		view.AnnotateLine(3, line.Annotation{Content: "one", Placement: line.Below})

		want := stringtest.JoinLF(
			"   4 | d: 4",
			"     | ^ one",
		)

		assert.Equal(t, want, view.Hunks(0).String())
		assert.Equal(t, []string{"c: 3", "d: 4", "e: 5"}, contentsOf(view.Hunks(1).All()))
		assert.Empty(t, view.Hunks(2).Annotations(1), "the header stays out at a context that holds its line")
	})

	t.Run("keeps a separator below a line", func(t *testing.T) {
		t.Parallel()

		view := newView(input)
		view.AnnotateLine(
			1,
			line.Annotation{Content: "one", Placement: line.Below},
			line.Annotation{Content: "and 2 more", Kind: kind.UISeparator, Placement: line.Below},
		)
		view.AnnotateLine(6, line.Annotation{Content: "two", Placement: line.Below})

		want := stringtest.JoinLF(
			"   2 | b: 2",
			"     | ^ one",
			"     | and 2 more",
			"     | ...",
			"   7 | g: 7",
			"     | ^ two",
		)

		hunks := view.Hunks(0)

		assert.Equal(t, want, hunks.String())
		assert.Equal(t, want, hunks.Hunks(0).String(), "the hunks of hunks keep it too")
	})

	t.Run("renders as an excerpt", func(t *testing.T) {
		t.Parallel()

		one := line.Annotation{Content: "one", Placement: line.Below}
		two := line.Annotation{Content: "two", Placement: line.Below}

		tcs := map[string]struct {
			held        []position.Span         // Spans the view holds, or none for every line.
			annotations map[int]line.Annotation // The annotation of each annotated line.
			want        []string                // Rows of the rendered hunks.
			context     int
		}{
			"hunks with their context": {
				annotations: map[int]line.Annotation{1: one, 6: two},
				context:     1,
				want: []string{
					"   1 | a: 1",
					"   2 | b: 2",
					"     | ^ one",
					"   3 | c: 3",
					"     | ...",
					"   6 | f: 6",
					"   7 | g: 7",
					"     | ^ two",
					"   8 | h: 8",
				},
			},
			// The context windows of lines c and e overlap across line d,
			// so the two lines share a hunk. The view skips line d, so the
			// hunk holds a gap from c to e.
			"a gap the view skips inside a hunk gets a separator": {
				held:        []position.Span{position.NewSpan(0, 3), position.NewSpan(4, 8)},
				annotations: map[int]line.Annotation{2: one, 4: two},
				context:     1,
				want: []string{
					"   2 | b: 2",
					"   3 | c: 3",
					"     | ^ one",
					"     | ...",
					"   5 | e: 5",
					"     | ^ two",
					"   6 | f: 6",
				},
			},
			"separator sits above an annotated first line": {
				annotations: map[int]line.Annotation{1: one, 6: {Content: "two", Placement: line.Above}},
				want: []string{
					"   2 | b: 2",
					"     | ^ one",
					"     | ...",
					"     | two",
					"   7 | g: 7",
				},
			},
			"a separator below a line does not decorate it": {
				annotations: map[int]line.Annotation{
					1: one,
					6: {Content: "and 2 more", Kind: kind.UISeparator, Placement: line.Below},
				},
				want: []string{
					"   2 | b: 2",
					"     | ^ one",
				},
			},
			"separator keeps the column of an annotation above": {
				annotations: map[int]line.Annotation{
					1: one,
					6: {Content: "hint", Placement: line.Above, Cols: position.NewSpan(3, 4)},
				},
				want: []string{
					"   2 | b: 2",
					"     | ^ one",
					"     | ...",
					"     |    hint",
					"   7 | g: 7",
				},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				// Without held spans, the view holds every line.
				view := newView(input)
				if tc.held != nil {
					view = view.Slice(tc.held...)
				}

				for i, ann := range tc.annotations {
					view.AnnotateLine(i, ann)
				}

				assert.Equal(t, stringtest.JoinLF(tc.want...), view.Hunks(tc.context).String())
			})
		}
	})
}

func TestView_Clip(t *testing.T) {
	t.Parallel()

	const (
		letters = "key: abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
		couple  = "\U0001F468\u200d\U0001F469"
	)

	a := func(n int) string { return strings.Repeat("a", n) }
	b := func(n int) string { return strings.Repeat("b", n) }

	tcs := map[string]struct {
		input   string
		want    []string
		windows position.Spans
		// Spans that each get an overlay and an annotation without content
		// below the line, as an excerpt marks a location.
		marks       []position.Span
		annotations []line.Annotation
		cols        int
	}{
		"line that fits stays whole": {
			input: "key: value",
			cols:  10,
			want:  []string{"   1 | key: value"},
		},
		"line with no mark keeps its first columns": {
			input:   letters,
			cols:    10,
			windows: position.Spans{position.NewSpan(0, 10)},
			want:    []string{"   1 | key: abcde..."},
		},
		"window centers on its mark": {
			input:   letters,
			cols:    10,
			marks:   []position.Span{position.NewSpan(30, 32)},
			windows: position.Spans{position.NewSpan(25, 35)},
			want: []string{
				"   1 | ...uvwxyzABCD...",
				"     |         ^^",
			},
		},
		"window near the start stays inside the line": {
			input:   letters,
			cols:    10,
			marks:   []position.Span{position.NewSpan(2, 3)},
			windows: position.Spans{position.NewSpan(0, 10)},
			want: []string{
				"   1 | key: abcde...",
				"     |   ^",
			},
		},
		"window near the end stays inside the line": {
			input:   letters,
			cols:    10,
			marks:   []position.Span{position.NewSpan(55, 57)},
			windows: position.Spans{position.NewSpan(47, 57)},
			want: []string{
				"   1 | ...QRSTUVWXYZ",
				"     |            ^^",
			},
		},
		"two marks far apart get a window each": {
			input: letters,
			cols:  10,
			marks: []position.Span{position.NewSpan(15, 16), position.NewSpan(45, 46)},
			annotations: []line.Annotation{
				{Content: "first", Kind: kind.TextError, Placement: line.Below, Cols: position.NewSpan(15, 16)},
				{Content: "second", Kind: kind.TextError, Placement: line.Below, Cols: position.NewSpan(45, 46)},
			},
			windows: position.Spans{position.NewSpan(10, 20), position.NewSpan(40, 50)},
			want: []string{
				"   1 | ...fghijklmno...JKLMNOPQRS...",
				"     |         ^ first",
				"     |                      ^ second",
			},
		},
		"windows three columns apart join": {
			input:   letters,
			cols:    10,
			marks:   []position.Span{position.NewSpan(20, 21), position.NewSpan(33, 34)},
			windows: position.Spans{position.NewSpan(15, 38)},
			want: []string{
				"   1 | ...klmnopqrstuvwxyzABCDEFG...",
				"     |         ^",
				"     |                      ^",
			},
		},
		"windows four columns apart stay apart": {
			input:   letters,
			cols:    10,
			marks:   []position.Span{position.NewSpan(20, 21), position.NewSpan(34, 35)},
			windows: position.Spans{position.NewSpan(15, 25), position.NewSpan(29, 39)},
			want: []string{
				"   1 | ...klmnopqrst...yzABCDEFGH...",
				"     |         ^",
				"     |                      ^",
			},
		},
		"window three columns from an end reaches it": {
			input:   letters,
			cols:    10,
			marks:   []position.Span{position.NewSpan(8, 9), position.NewSpan(49, 50)},
			windows: position.Spans{position.NewSpan(0, 13), position.NewSpan(44, 57)},
			want: []string{
				"   1 | key: abcdefgh...NOPQRSTUVWXYZ",
				"     |         ^",
				"     |                      ^",
			},
		},
		"line three columns longer than the clip stays whole": {
			input: "key: abcdefgh",
			cols:  10,
			marks: []position.Span{position.NewSpan(5, 6)},
			want: []string{
				"   1 | key: abcdefgh",
				"     |      ^",
			},
		},
		"long mark shows the columns from its start": {
			input:   letters,
			cols:    10,
			marks:   []position.Span{position.NewSpan(20, 57)},
			windows: position.Spans{position.NewSpan(15, 25)},
			want: []string{
				"   1 | ...klmnopqrst...",
				"     |         ^^^^^",
			},
		},
		"mark that spans two windows runs through the ellipsis between them": {
			input:   letters,
			cols:    10,
			marks:   []position.Span{position.NewSpan(15, 47), position.NewSpan(45, 46)},
			windows: position.Spans{position.NewSpan(10, 20), position.NewSpan(40, 50)},
			want: []string{
				"   1 | ...fghijklmno...JKLMNOPQRS...",
				"     |         ^^^^^^^^^^^^^^^",
				"     |                      ^",
			},
		},
		"annotation alone marks its column": {
			input:       letters,
			cols:        10,
			annotations: []line.Annotation{{Content: "here", Placement: line.Below, Cols: position.NewSpan(40, 41)}},
			windows:     position.Spans{position.NewSpan(35, 45)},
			want: []string{
				"   1 | ...EFGHIJKLMN...",
				"     |         ^ here",
			},
		},
		"annotation above sits over its column": {
			input:       letters,
			cols:        10,
			annotations: []line.Annotation{{Content: "above", Placement: line.Above, Cols: position.NewSpan(40, 41)}},
			windows:     position.Spans{position.NewSpan(35, 45)},
			want: []string{
				"     |         above",
				"   1 | ...EFGHIJKLMN...",
			},
		},
		"annotation past the end marks the end": {
			input:       letters,
			cols:        10,
			annotations: []line.Annotation{{Content: "end", Placement: line.Below, Cols: position.NewSpan(58, 58)}},
			windows:     position.Spans{position.NewSpan(47, 57)},
			want: []string{
				"   1 | ...QRSTUVWXYZ",
				"     |               ^ end",
			},
		},
		"mark of no width at the end marks the end": {
			input:   letters,
			cols:    10,
			marks:   []position.Span{position.NewSpan(57, 57)},
			windows: position.Spans{position.NewSpan(47, 57)},
			want: []string{
				"   1 | ...QRSTUVWXYZ",
				"     |              ^",
			},
		},
		"separator is no mark and starts at the ellipsis": {
			input: letters,
			cols:  10,
			marks: []position.Span{position.NewSpan(40, 41)},
			annotations: []line.Annotation{
				{Content: "---", Kind: kind.UISeparator, Placement: line.Above, Cols: position.NewSpan(20, 20)},
			},
			windows: position.Spans{position.NewSpan(35, 45)},
			want: []string{
				"     | ---",
				"   1 | ...EFGHIJKLMN...",
				"     |         ^",
			},
		},
		"separator below is no mark and starts at the first column": {
			input: letters,
			cols:  10,
			marks: []position.Span{position.NewSpan(40, 41)},
			annotations: []line.Annotation{
				{Content: "and 2 more", Kind: kind.UISeparator, Placement: line.Below, Cols: position.NewSpan(20, 20)},
			},
			windows: position.Spans{position.NewSpan(35, 45)},
			want: []string{
				"   1 | ...EFGHIJKLMN...",
				"     |         ^",
				"     | and 2 more",
			},
		},
		"hunk header is no mark": {
			input: letters,
			cols:  10,
			marks: []position.Span{position.NewSpan(40, 41)},
			annotations: []line.Annotation{
				{Content: "@@ -1 +1 @@", Kind: kind.UIHunkHeader, Placement: line.Above},
			},
			windows: position.Spans{position.NewSpan(35, 45)},
			want: []string{
				"     | @@ -1 +1 @@",
				"   1 | ...EFGHIJKLMN...",
				"     |         ^",
			},
		},
		"wide runes count one column and take two cells": {
			input:   "k: " + strings.Repeat("日本語", 8),
			cols:    8,
			marks:   []position.Span{position.NewSpan(15, 16)},
			windows: position.Spans{position.NewSpan(11, 19)},
			want: []string{
				"   1 | ...語日本語日本語日...",
				"     |            ^^",
			},
		},
		"tab counts one column and shows as its picture": {
			input:   "k: a\tb\tc\td\te\tf\tg\th\ti\tj\tk\tl\tm",
			cols:    8,
			marks:   []position.Span{position.NewSpan(15, 16)},
			windows: position.Spans{position.NewSpan(11, 19)},
			want: []string{
				"   1 | ...e␉f␉g␉h␉...",
				"     |        ^",
			},
		},
		"mark inside a grapheme cluster shows the cluster": {
			input:   "k: " + couple + a(12) + couple + b(24),
			cols:    8,
			marks:   []position.Span{position.NewSpan(20, 21)},
			windows: position.Spans{position.NewSpan(16, 24)},
			want: []string{
				"   1 | ...aa" + couple + "bbb...",
				"     |      ^^",
			},
		},
		"window grows to hold a grapheme cluster at its end": {
			input:   "k: " + a(25) + couple + b(24),
			cols:    8,
			marks:   []position.Span{position.NewSpan(25, 26)},
			windows: position.Spans{position.NewSpan(21, 31)},
			want: []string{
				"   1 | ...aaaaaaa" + couple + "...",
				"     |        ^",
			},
		},
		"window grows to hold a grapheme cluster at its start": {
			input:   "k: " + a(25) + couple + b(24),
			cols:    8,
			marks:   []position.Span{position.NewSpan(33, 34)},
			windows: position.Spans{position.NewSpan(28, 37)},
			want: []string{
				"   1 | ..." + couple + "bbbbbb...",
				"     |        ^",
			},
		},
		"combining marks stay with their letters": {
			input:   "k: " + a(25) + strings.Repeat("e\u0301", 5) + b(24),
			cols:    6,
			marks:   []position.Span{position.NewSpan(31, 32)},
			windows: position.Spans{position.NewSpan(28, 34)},
			want: []string{
				"   1 | ..." + strings.Repeat("e\u0301", 3) + "...",
				"     |     ^",
			},
		},
		"clip of one column keeps the mark": {
			input:   letters,
			cols:    1,
			marks:   []position.Span{position.NewSpan(30, 31)},
			windows: position.Spans{position.NewSpan(30, 31)},
			want: []string{
				"   1 | ...z...",
				"     |    ^",
			},
		},
		"clip of zero shows the whole line": {
			input: letters,
			cols:  0,
			marks: []position.Span{position.NewSpan(30, 31)},
			want: []string{
				"   1 | " + letters,
				"     | " + strings.Repeat(" ", 30) + "^",
			},
		},
		"negative clip shows the whole line": {
			input: letters,
			cols:  -1,
			want:  []string{"   1 | " + letters},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			view := newView(tc.input + "\n")

			for _, cols := range tc.marks {
				view.AddLineOverlay(0, line.Overlay{Kind: kind.GenericError, Cols: cols})
				view.AnnotateLine(0, line.Annotation{Kind: kind.TextError, Placement: line.Below, Cols: cols})
			}

			view.AnnotateLine(0, tc.annotations...)

			clipped := view.Clip(tc.cols)

			assert.Equal(t, tc.windows, clipped.Windows(0))
			assert.Equal(t, stringtest.JoinLF(tc.want...), clipped.String())

			// The view that Clip copied still shows every line whole.
			assert.Nil(t, view.Windows(0))
		})
	}
}

func TestView_Clip_KeepsView(t *testing.T) {
	t.Parallel()

	// TestView_Clone checks that a clip is a copy that owns its
	// decoration.
	long := "key: " + strings.Repeat("x", 40)
	input := stringtest.LinesLF("a: 1", long, "c: 3", "d: 4")

	newMarked := func() *line.View {
		view := newView(input)
		view.SetFlag(1, line.FlagInserted)
		view.AddOverlay(kind.GenericError, yamltest.LineRange(1, 30, 32))
		view.AnnotateLine(1, line.Annotation{Content: "bad", Placement: line.Below, Cols: position.NewSpan(30, 32)})

		return view
	}

	window := position.Spans{position.NewSpan(25, 35)}

	t.Run("mark added after the clip gets a window", func(t *testing.T) {
		t.Parallel()

		clipped := newMarked().Clip(10)
		require.Equal(t, window, clipped.Windows(1))

		clipped.AnnotateLine(1, line.Annotation{Content: "more", Placement: line.Below, Cols: position.NewSpan(12, 12)})

		assert.Equal(t, position.Spans{position.NewSpan(7, 17), position.NewSpan(25, 35)}, clipped.Windows(1))
		assert.Equal(t, stringtest.JoinLF(
			"   1 | a: 1",
			"   2 + ...xxxxxxxxxx...xxxxxxxxxx...",
			"     |         ^ more",
			"     |                      ^^ bad",
			"   3 | c: 3",
			"   4 | d: 4",
		), clipped.String())
	})

	t.Run("clone, slice, and hunks keep the clip", func(t *testing.T) {
		t.Parallel()

		clipped := newMarked().Clip(10)

		assert.Equal(t, window, clipped.Clone().Windows(1))
		assert.Equal(t, window, clipped.Slice(position.NewSpan(1, 2)).Windows(1))
		assert.Equal(t, stringtest.JoinLF(
			"   2 + ...xxxxxxxxxx...",
			"     |         ^^ bad",
		), clipped.Hunks(0).String())
	})

	t.Run("clip of the hunks matches the hunks of the clip", func(t *testing.T) {
		t.Parallel()

		view := newMarked()

		assert.Equal(t, view.Clip(10).Hunks(1).String(), view.Hunks(1).Clip(10).String())
	})

	t.Run("second clip replaces the first", func(t *testing.T) {
		t.Parallel()

		clipped := newMarked().Clip(10)

		assert.Equal(t, position.Spans{position.NewSpan(20, 40)}, clipped.Clip(20).Windows(1))
		assert.Nil(t, clipped.Clip(0).Windows(1))
		assert.Equal(t, window, clipped.Windows(1))
	})
}

func TestView_ClipCols(t *testing.T) {
	t.Parallel()

	input := stringtest.LinesLF("a: 1", "b: 2")
	marked := func() *line.View {
		view := newView(input)
		view.SetFlag(1, line.FlagInserted)

		return view
	}

	tcs := map[string]struct {
		view func() *line.View
		want int
	}{
		"view without a clip": {view: marked, want: 0},
		"clipped view":        {view: func() *line.View { return marked().Clip(10) }, want: 10},
		"negative clip":       {view: func() *line.View { return marked().Clip(-3) }, want: 0},
		"clip of zero undoes a clip": {
			view: func() *line.View { return marked().Clip(10).Clip(0) },
			want: 0,
		},
		"slice keeps the clip": {
			view: func() *line.View { return marked().Clip(10).Slice(position.NewSpan(1, 2)) },
			want: 10,
		},
		"hunks keep the clip":  {view: func() *line.View { return marked().Clip(10).Hunks(0) }, want: 10},
		"clone keeps the clip": {view: func() *line.View { return marked().Clip(10).Clone() }, want: 10},
		"nil view":             {view: func() *line.View { return nil }, want: 0},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, tc.view().ClipCols())
		})
	}
}
