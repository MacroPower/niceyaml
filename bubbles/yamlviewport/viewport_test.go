package yamlviewport_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"

	"charm.land/bubbles/v2/key"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/exp/golden"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	tea "charm.land/bubbletea/v2"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/bubbles/yamlviewport"
	"go.jacobcolvin.com/niceyaml/diff"
	"go.jacobcolvin.com/niceyaml/diff/lcs"
	"go.jacobcolvin.com/niceyaml/finder"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/line"
	"go.jacobcolvin.com/niceyaml/position"
	"go.jacobcolvin.com/niceyaml/printer"
	"go.jacobcolvin.com/niceyaml/style"
	"go.jacobcolvin.com/niceyaml/style/kind"
	"go.jacobcolvin.com/niceyaml/style/theme"
)

func TestDiffMode_String(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		want string
		mode yamlviewport.DiffMode
	}{
		"adjacent":     {mode: yamlviewport.DiffModeAdjacent, want: "adjacent"},
		"origin":       {mode: yamlviewport.DiffModeOrigin, want: "origin"},
		"none":         {mode: yamlviewport.DiffModeNone, want: "none"},
		"out of range": {mode: yamlviewport.DiffMode(3), want: "DiffMode(3)"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, tc.mode.String())
		})
	}
}

func TestViewMode_String(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		want string
		mode yamlviewport.ViewMode
	}{
		"full":         {mode: yamlviewport.ViewModeFull, want: "full"},
		"hunks":        {mode: yamlviewport.ViewModeHunks, want: "hunks"},
		"side by side": {mode: yamlviewport.ViewModeSideBySide, want: "side-by-side"},
		"out of range": {mode: yamlviewport.ViewMode(-1), want: "ViewMode(-1)"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, tc.mode.String())
		})
	}
}

func TestDiffMode_MarshalText(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		err  error
		want string
		mode yamlviewport.DiffMode
	}{
		"adjacent":     {mode: yamlviewport.DiffModeAdjacent, want: "adjacent"},
		"origin":       {mode: yamlviewport.DiffModeOrigin, want: "origin"},
		"none":         {mode: yamlviewport.DiffModeNone, want: "none"},
		"out of range": {mode: yamlviewport.DiffMode(3), err: yamlviewport.ErrUnknownDiffMode},
		"negative":     {mode: yamlviewport.DiffMode(-1), err: yamlviewport.ErrUnknownDiffMode},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := tc.mode.MarshalText()
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))
		})
	}
}

func TestDiffMode_UnmarshalText(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		err  error
		text string
		want yamlviewport.DiffMode
	}{
		"adjacent":         {text: "adjacent", want: yamlviewport.DiffModeAdjacent},
		"origin":           {text: "origin", want: yamlviewport.DiffModeOrigin},
		"none":             {text: "none", want: yamlviewport.DiffModeNone},
		"capitalized name": {text: "Origin", err: yamlviewport.ErrUnknownDiffMode},
		"unknown name":     {text: "first", err: yamlviewport.ErrUnknownDiffMode},
		"number":           {text: "1", err: yamlviewport.ErrUnknownDiffMode},
		"string form":      {text: "DiffMode(3)", err: yamlviewport.ErrUnknownDiffMode},
		"empty":            {text: "", err: yamlviewport.ErrUnknownDiffMode},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Each case starts from a value that no text names, so a
			// failing case shows that it leaves the value in place.
			got := yamlviewport.DiffMode(3)

			err := got.UnmarshalText([]byte(tc.text))
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				require.ErrorContains(t, err, fmt.Sprintf("%q", tc.text))
				require.ErrorContains(t, err, "adjacent, origin, or none")
				assert.Equal(t, yamlviewport.DiffMode(3), got)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestViewMode_MarshalText(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		err  error
		want string
		mode yamlviewport.ViewMode
	}{
		"full":         {mode: yamlviewport.ViewModeFull, want: "full"},
		"hunks":        {mode: yamlviewport.ViewModeHunks, want: "hunks"},
		"side by side": {mode: yamlviewport.ViewModeSideBySide, want: "side-by-side"},
		"out of range": {mode: yamlviewport.ViewMode(3), err: yamlviewport.ErrUnknownViewMode},
		"negative":     {mode: yamlviewport.ViewMode(-1), err: yamlviewport.ErrUnknownViewMode},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := tc.mode.MarshalText()
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))
		})
	}
}

func TestViewMode_UnmarshalText(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		err  error
		text string
		want yamlviewport.ViewMode
	}{
		"full":             {text: "full", want: yamlviewport.ViewModeFull},
		"hunks":            {text: "hunks", want: yamlviewport.ViewModeHunks},
		"side by side":     {text: "side-by-side", want: yamlviewport.ViewModeSideBySide},
		"capitalized name": {text: "Hunks", err: yamlviewport.ErrUnknownViewMode},
		"unknown name":     {text: "sidebyside", err: yamlviewport.ErrUnknownViewMode},
		"number":           {text: "2", err: yamlviewport.ErrUnknownViewMode},
		"string form":      {text: "ViewMode(3)", err: yamlviewport.ErrUnknownViewMode},
		"empty":            {text: "", err: yamlviewport.ErrUnknownViewMode},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Each case starts from a value that no text names, so a
			// failing case shows that it leaves the value in place.
			got := yamlviewport.ViewMode(3)

			err := got.UnmarshalText([]byte(tc.text))
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				require.ErrorContains(t, err, fmt.Sprintf("%q", tc.text))
				require.ErrorContains(t, err, "full, hunks, or side-by-side")
				assert.Equal(t, yamlviewport.ViewMode(3), got)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestModes_Encoding(t *testing.T) {
	t.Parallel()

	type settings struct {
		View yamlviewport.ViewMode `json:"view" yaml:"view"`
		Diff yamlviewport.DiffMode `json:"diff" yaml:"diff"`
	}

	t.Run("JSON round trip", func(t *testing.T) {
		t.Parallel()

		var got settings

		require.NoError(t, json.Unmarshal([]byte(`{"view":"side-by-side","diff":"origin"}`), &got))
		assert.Equal(t, settings{View: yamlviewport.ViewModeSideBySide, Diff: yamlviewport.DiffModeOrigin}, got)

		out, err := json.Marshal(got)
		require.NoError(t, err)
		assert.JSONEq(t, `{"view":"side-by-side","diff":"origin"}`, string(out))
	})

	t.Run("YAML document", func(t *testing.T) {
		t.Parallel()

		source := niceyaml.NewSourceFromString("view: hunks\ndiff: none\n")

		got, err := source.Decode[settings](t.Context())
		require.NoError(t, err)
		assert.Equal(t, settings{View: yamlviewport.ViewModeHunks, Diff: yamlviewport.DiffModeNone}, got)
	})

	tcs := map[string]struct {
		err  error
		text string
		path string
	}{
		"unknown view name": {
			text: "view: sidebyside\n",
			err:  yamlviewport.ErrUnknownViewMode,
			path: "$.view",
		},
		"view number": {
			text: "view: 2\n",
			err:  yamlviewport.ErrUnknownViewMode,
			path: "$.view",
		},
		"unknown diff name": {
			text: "view: full\ndiff: first\n",
			err:  yamlviewport.ErrUnknownDiffMode,
			path: "$.diff",
		},
		"diff number": {
			text: "diff: 7\n",
			err:  yamlviewport.ErrUnknownDiffMode,
			path: "$.diff",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString(tc.text, niceyaml.WithName("viewer.yaml"))

			_, err := source.Decode[settings](t.Context())
			require.ErrorIs(t, err, tc.err)
			assert.Equal(t, tc.path, yamltest.PathOf(t, yamltest.RequireError(t, err)).String())
		})
	}

	t.Run("flag", func(t *testing.T) {
		t.Parallel()

		fs := flag.NewFlagSet("viewer", flag.ContinueOnError)
		fs.SetOutput(io.Discard)

		view := yamlviewport.ViewModeFull
		fs.TextVar(&view, "view", view, "full, hunks, or side-by-side")

		diffMode := yamlviewport.DiffModeAdjacent
		fs.TextVar(&diffMode, "diff", diffMode, "adjacent, origin, or none")

		require.NoError(t, fs.Parse([]string{"-view", "side-by-side", "-diff", "origin"}))
		assert.Equal(t, yamlviewport.ViewModeSideBySide, view)
		assert.Equal(t, yamlviewport.DiffModeOrigin, diffMode)

		// The flag package formats the error of UnmarshalText with %v, so
		// the error that it returns carries the text but does not wrap the
		// sentinel.
		err := fs.Parse([]string{"-view", "split"})
		require.ErrorContains(t, err, yamlviewport.ErrUnknownViewMode.Error())
		assert.Equal(t, yamlviewport.ViewModeSideBySide, view)
	})
}

func TestViewport_SearchDecorationRefreshesRowCounts(t *testing.T) {
	t.Parallel()

	// A highlight style can transform the text that it styles and change
	// its width. So the row counts must follow the decoration of the
	// current term and selection rather than the one before it.
	widen := bracketStyle("<<", ">>")
	p := yamltest.NewPlainPrinter(printer.WithStyles(highlightStyles(widen, widen)))

	m := testModel(p, 24, 2)
	m.SetWordWrap(true)
	setRevision(&m, stringtest.LinesLF("k: aaaa aaaa aaaa aaaa", "v: aaaa aaaa aaaa aaaa"))

	_ = m.View()

	before := m.TotalRowCount()

	m.SetSearchTerm("aaaa")

	cached := m.TotalRowCount()
	fresh := remeasured(m)

	assert.Equal(t, fresh.TotalRowCount(), cached)
	assert.Greater(t, cached, before, "the widened highlights should wrap more rows")
}

func TestViewport_SearchNextRefreshesRowCounts(t *testing.T) {
	t.Parallel()

	// Only the selected match widens. So each move of the selection
	// changes the rows and the width of the line that it leaves and of the
	// line that it reaches. The row counts and the horizontal scroll bound
	// follow both.
	p := yamltest.NewPlainPrinter(printer.WithStyles(highlightStyles(bracketStyle("<<", ">>"), lipgloss.NewStyle())))

	// Line i is 9+i columns wide, or 13+i with the selected match, so the
	// widest row and the lines that wrap change with the selection.
	before, after := termRevisions()

	const height = 5

	tcs := map[string]struct {
		viewMode yamlviewport.ViewMode
		width    int
		wrap     bool
	}{
		"unified wrapped": {
			viewMode: yamlviewport.ViewModeFull,
			width:    20,
			wrap:     true,
		},
		"unified unwrapped": {
			viewMode: yamlviewport.ViewModeFull,
			width:    12,
		},
		"side by side wrapped": {
			viewMode: yamlviewport.ViewModeSideBySide,
			width:    43, // Two panes of 20 columns.
			wrap:     true,
		},
		"side by side unwrapped": {
			viewMode: yamlviewport.ViewModeSideBySide,
			width:    27, // Two panes of 12 columns.
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(p, tc.width, height)
			m.SetWordWrap(tc.wrap)
			addRevisions(&m, before, after)
			m.SetViewMode(tc.viewMode)
			m.SetSearchTerm("term")
			require.Positive(t, m.SearchCount())

			check := func(step int) {
				t.Helper()

				// The selected match sits on the center row unless the
				// offset stops at either end.
				at := rowIndex(m.View(), "<<")
				require.NotEqual(t, -1, at, "step %d: the selected match is on screen", step)

				if top := m.YOffset(); top > 0 && top < m.TotalRowCount()-height {
					assert.Equal(t, (height-1)/2, at, "step %d", step)
				}

				fresh := remeasured(m)

				assert.Equal(t, fresh.TotalRowCount(), m.TotalRowCount(), "step %d", step)
				assert.Equal(t, maxXOffset(fresh), maxXOffset(m), "step %d", step)
			}

			for step := range m.SearchCount() + 2 {
				check(step)
				m.SearchNext()
			}

			for step := range 3 {
				m.SearchPrevious()
				check(-step - 1)
			}
		})
	}
}

// TestViewport_SearchNextCostIndependentOfContent checks that a move of the
// selection allocates about the same in a long diff as in a short one.
//
// The test reads the allocations of the whole process, so neither it nor
// its subtests run in parallel. The allocations of a parallel test can
// exceed the growth that the test looks for.
//
//nolint:paralleltest // See above.
func TestViewport_SearchNextCostIndependentOfContent(t *testing.T) {
	const (
		smallLen = 1000
		largeLen = 10000
		batches  = 5
		runs     = 50
	)

	tcs := map[string]struct {
		viewMode yamlviewport.ViewMode
	}{
		"unified": {
			viewMode: yamlviewport.ViewModeFull,
		},
		"side by side": {
			viewMode: yamlviewport.ViewModeSideBySide,
		},
	}

	for name, tc := range tcs {
		//nolint:paralleltest // See above.
		t.Run(name, func(t *testing.T) {
			// The newModel closure returns a Model that shows the diff of
			// two revisions of n lines that each hold a match of the term.
			// The default highlight styles change only color, so no move
			// of the selection changes a row count or width.
			newModel := func(n int) *yamlviewport.Model {
				src := yamltest.GenerateYAML(n)

				m := testModel(printer.New(), 120, 40)
				addRevisions(&m, src, src+"extra: value\n")
				m.SetViewMode(tc.viewMode)
				m.SetSearchTerm("value")
				require.Greater(t, m.SearchCount(), n)

				m.TotalRowCount()

				return &m
			}

			// The moveBytes closure returns the bytes that one move of
			// the selection allocates, averaged over a batch of moves.
			moveBytes := func(m *yamlviewport.Model) uint64 {
				return yamltest.AllocatedBytes(func() {
					for range runs {
						m.SearchNext()
					}
				}) / runs
			}

			// The bytes per move vary from one batch to the next, so each
			// size keeps its lowest batch.
			smallModel, largeModel := newModel(smallLen), newModel(largeLen)
			small, large := uint64(math.MaxUint64), uint64(math.MaxUint64)

			for range batches {
				small = min(small, moveBytes(smallModel))
				large = min(large, moveBytes(largeModel))
			}

			// A move that copies even one int per line grows by 8 bytes
			// for each line that the larger content adds, which is 72 KB.
			// The batches of a move that copies nothing per line vary by
			// about 20 KB. The bound of 4 bytes per line sits between the
			// two.
			assert.Less(t, large, small+4*(largeLen-smallLen),
				"move in %d lines allocates %d B, move in %d lines allocates %d B",
				smallLen, small, largeLen, large)
		})
	}
}

func TestViewport_SearchTermRefreshesRowCounts(t *testing.T) {
	t.Parallel()

	// Both highlight styles widen the text that they style. So a new term
	// changes the rows and the width of the lines that its matches leave
	// and of the lines that they reach. The row counts, the horizontal
	// scroll bound, and the render follow every change of term.
	widen := bracketStyle("<<", ">>")
	p := yamltest.NewPlainPrinter(
		printer.WithStyles(highlightStyles(widen, widen)),
		printer.WithContainerStyle(normalBorder().Padding(0, 1)),
	)

	before, after := termRevisions()

	// Terms that match on every line, on a few, across a line break, and
	// on none.
	terms := []string{"term", "aaaa", "k1", "term\nk", "zzz", "a", "changed"}

	tcs := map[string]struct {
		viewMode yamlviewport.ViewMode
		width    int
		wrap     bool
	}{
		"unified wrapped": {
			viewMode: yamlviewport.ViewModeFull,
			width:    24,
			wrap:     true,
		},
		"unified unwrapped": {
			viewMode: yamlviewport.ViewModeFull,
			width:    16,
		},
		"hunks wrapped": {
			viewMode: yamlviewport.ViewModeHunks,
			width:    24,
			wrap:     true,
		},
		"side by side wrapped": {
			viewMode: yamlviewport.ViewModeSideBySide,
			width:    51, // Two panes of 24 columns.
			wrap:     true,
		},
		"side by side unwrapped": {
			viewMode: yamlviewport.ViewModeSideBySide,
			width:    35, // Two panes of 16 columns.
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(p, tc.width, 5)
			m.SetWordWrap(tc.wrap)
			addRevisions(&m, before, after)
			m.SetViewMode(tc.viewMode)

			_ = m.View()

			check := func(step string) {
				t.Helper()

				fresh := remeasured(m)

				assert.Equal(t, fresh.TotalRowCount(), m.TotalRowCount(), step)
				assert.Equal(t, maxXOffset(fresh), maxXOffset(m), step)
				assert.Equal(t, fresh.View(), m.View(), step)
			}

			for _, term := range terms {
				m.SetSearchTerm(term)
				check(fmt.Sprintf("term %q", term))
			}

			m.ClearSearch()
			check("clear")
		})
	}
}

func TestViewport_SearchHighlightsMatchAcrossLines(t *testing.T) {
	t.Parallel()

	// A match that runs across a line break highlights its part of each
	// line, including when the window starts on the second of them. The
	// last line differs between the revisions, so every other line sits at
	// the same index in each view mode.
	before := yamltest.GenerateLines(30, "k%[1]d: v%[1]d")
	after := replaceLine(before, 29, "k29: changed")

	tcs := map[string]struct {
		want     string
		viewMode yamlviewport.ViewMode
		offset   int
		panes    int
	}{
		"window starts on the first line": {
			viewMode: yamlviewport.ViewModeFull,
			offset:   10,
			want:     "<genericHighlight>v10</genericHighlight>",
			panes:    1,
		},
		"window starts on the second line": {
			viewMode: yamlviewport.ViewModeFull,
			offset:   11,
			want:     "<genericHighlight>k11</genericHighlight>",
			panes:    1,
		},
		"side by side window starts on the second line": {
			viewMode: yamlviewport.ViewModeSideBySide,
			offset:   11,
			want:     "<genericHighlight>k11</genericHighlight>",
			panes:    2,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinterWithSearch(), 160, 5)
			addRevisions(&m, before, after)
			m.SetViewMode(tc.viewMode)
			m.SetSearchTerm("v10\nk11")
			require.Equal(t, 1, m.SearchCount())

			m.SetYOffset(tc.offset)

			top := firstRow(m.View())
			assert.Equal(t, tc.panes, strings.Count(top, tc.want), top)

			fresh := remeasured(m)
			assert.Equal(t, fresh.TotalRowCount(), m.TotalRowCount())
			assert.Equal(t, fresh.View(), m.View())
		})
	}
}

// testPrinter returns a printer without styles, line numbers, or a
// container frame, for predictable golden output. Its gutter marks the
// lines of a diff.
func testPrinter() *printer.Printer {
	return yamltest.NewPlainPrinter(printer.WithGutter(printer.DiffGutter()))
}

// testPrinterWithLineNumbers returns [testPrinter] with the default
// gutter, which numbers the lines.
func testPrinterWithLineNumbers() *printer.Printer {
	return testPrinter().With(printer.WithGutter(printer.DefaultGutter()))
}

// testPrinterWithColors returns [testPrinterWithLineNumbers] with the
// default syntax highlighting.
func testPrinterWithColors() *printer.Printer {
	return testPrinterWithLineNumbers().With(printer.WithStyles(theme.Charm().Styles()))
}

// testPrinterWithSearch returns [testPrinter] with styles that wrap the
// search highlights in XML tags.
func testPrinterWithSearch() *printer.Printer {
	return testPrinter().With(printer.WithStyles(yamltest.NewXMLStyles(
		yamltest.XMLStyleInclude(kind.GenericHighlightDim, kind.GenericHighlight),
	)))
}

// framedPrinter returns [testPrinter] with the given container style.
//
//nolint:gocritic // hugeParam: value semantics match lipgloss.
func framedPrinter(container lipgloss.Style) *printer.Printer {
	return testPrinter().With(printer.WithContainerStyle(container))
}

// normalBorder returns a style that draws a border one cell wide on every
// side.
func normalBorder() lipgloss.Style {
	return lipgloss.NewStyle().Border(lipgloss.NormalBorder())
}

// bracketStyle returns a style that renders text between left and right,
// so the text takes more cells than its content.
func bracketStyle(left, right string) lipgloss.Style {
	return lipgloss.NewStyle().Transform(func(s string) string {
		return left + s + right
	})
}

// highlightStyles returns styles that render the selected search match
// with selected, every other match with dim, and the rest of the text as
// it is.
//
//nolint:gocritic // hugeParam: value semantics match lipgloss.
func highlightStyles(selected, dim lipgloss.Style) style.Styles {
	return style.New(lipgloss.NewStyle(),
		style.Set(kind.GenericHighlight, selected),
		style.Set(kind.GenericHighlightDim, dim),
	)
}

// countingStyle returns a style that renders text as it is and adds one to
// n for each piece of text that it styles.
func countingStyle(n *int) lipgloss.Style {
	return lipgloss.NewStyle().Transform(func(s string) string {
		*n++

		return s
	})
}

// firstRow returns the first row of a rendered view.
func firstRow(view string) string {
	row, _, _ := strings.Cut(view, "\n")

	return row
}

// lastRow returns the last row of a rendered view.
func lastRow(view string) string {
	return view[strings.LastIndex(view, "\n")+1:]
}

// rowIndex returns the index of the first row of a rendered view that
// contains substr, or -1 when no row does.
func rowIndex(view, substr string) int {
	return slices.IndexFunc(strings.Split(view, "\n"), func(row string) bool {
		return strings.Contains(row, substr)
	})
}

// requireRows returns the rows of a rendered view. The test fails unless
// the view holds n rows.
func requireRows(t *testing.T, view string, n int, msgAndArgs ...any) []string {
	t.Helper()

	rows := strings.Split(view, "\n")
	require.Len(t, rows, n, msgAndArgs...)

	return rows
}

// panes returns the text of a side-by-side row on each side of the pane
// separator, without its styling. The test fails when the row has no
// separator.
func panes(t *testing.T, row string) (string, string) {
	t.Helper()

	left, right, ok := strings.Cut(ansi.Strip(row), "│")
	require.True(t, ok, "no pane separator in %q", row)

	return left, right
}

// selectedPanes returns the panes of the row of a side-by-side view that
// shows the selected search match, as [testPrinterWithSearch] tags it. The
// test fails when no row shows it.
func selectedPanes(t *testing.T, view string) (string, string) {
	t.Helper()

	i := rowIndex(view, "<genericHighlight>")
	require.NotEqual(t, -1, i, "no selected match in:\n%s", view)

	return panes(t, strings.Split(view, "\n")[i])
}

// requireFrame requires that every row of the view of m is as wide as m.
// Each row must show the left side of a border in each of the columns
// left, and the right side of one in each of the columns right.
func requireFrame(t *testing.T, m *yamlviewport.Model, left, right []int) {
	t.Helper()

	for i, row := range strings.Split(m.View(), "\n") {
		plain := []rune(ansi.Strip(row))
		require.Len(t, plain, m.Width(), "offset %d, row %d: %q", m.YOffset(), i, row)

		for _, col := range left {
			assert.Contains(t, "┌│└", string(plain[col]), "offset %d, row %d, col %d: %q", m.YOffset(), i, col, row)
		}

		for _, col := range right {
			assert.Contains(t, "┐│┘", string(plain[col]), "offset %d, row %d, col %d: %q", m.YOffset(), i, col, row)
		}
	}
}

// framedRows returns the n rows of the view of m without their styling. It
// requires that every row between the top and bottom borders is as wide as
// the top border. Each such row must show a side border in each column
// where the top border shows a corner.
func framedRows(t *testing.T, m *yamlviewport.Model, n int) []string {
	t.Helper()

	rows := requireRows(t, ansi.Strip(m.View()), n)
	top := rows[0]

	for i, row := range rows[1 : len(rows)-1] {
		require.Equal(t, ansi.StringWidth(top), ansi.StringWidth(row), "x offset %d, row %d: %q", m.XOffset(), i, row)

		for col, r := range []rune(top) {
			if r == '┌' || r == '┐' {
				assert.Equal(t, "│", printer.Cut(row, col, col+1),
					"x offset %d, row %d, col %d: %q", m.XOffset(), i, col, row)
			}
		}
	}

	return rows
}

// replaceLine returns doc with the line at index i replaced by text.
func replaceLine(doc string, i int, text string) string {
	lines := strings.SplitAfter(doc, "\n")
	lines[i] = text + "\n"

	return strings.Join(lines, "")
}

// termRevisions returns two revisions of 12 lines that each end in "term".
// Line i is 9+i columns wide, and the second revision changes line 3.
func termRevisions() (string, string) {
	var before strings.Builder

	for i := range 12 {
		fmt.Fprintf(&before, "k%d: %s term\n", i, strings.Repeat("a", i))
	}

	return before.String(), replaceLine(before.String(), 3, "k3: changed term")
}

// needleRevisions returns a document of 40 lines that holds "needle" on
// lines 20 and 30, and a second revision that changes line 5 and keeps
// both matches.
func needleRevisions() (string, string) {
	before := yamltest.GenerateLines(40, "key%d: value")
	before = replaceLine(before, 20, "key20: needle")
	before = replaceLine(before, 30, "key30: needle")

	return before, replaceLine(before, 5, "key5: changed")
}

// remeasured returns a copy of m that has dropped every cached row count
// through a width round trip. So it measures every line with the current
// decoration.
//
//nolint:gocritic // hugeParam: the helper changes a copy.
func remeasured(m yamlviewport.Model) yamlviewport.Model {
	width := m.Width()
	m.SetWidth(width + 1)
	m.SetWidth(width)

	return m
}

// maxXOffset returns the horizontal offset at which m stops scrolling
// right.
//
//nolint:gocritic // hugeParam: the helper scrolls a copy.
func maxXOffset(m yamlviewport.Model) int {
	m.SetXOffset(1 << 30)

	return m.XOffset()
}

// testModel returns a model of the given size that prints with p, or with
// [testPrinter] when p is nil.
func testModel(p *printer.Printer, width, height int, opts ...yamlviewport.Option) yamlviewport.Model {
	if p == nil {
		p = testPrinter()
	}

	m := yamlviewport.New(append([]yamlviewport.Option{yamlviewport.WithPrinter(p)}, opts...)...)
	m.SetWidth(width)
	m.SetHeight(height)

	return m
}

// setRevision replaces the history of m with one revision of doc, which
// has no name.
func setRevision(m *yamlviewport.Model, doc string) {
	m.SetRevisions(niceyaml.NewSourceFromString(doc))
}

// setUnchanged shows a diff of doc with itself in m, so every view mode
// shows a diff, and that diff does not hold any changes.
func setUnchanged(m *yamlviewport.Model, doc string) {
	source := niceyaml.NewSourceFromString(doc)
	m.SetRevisions(source, source)
}

// addRevisions adds a revision of each document to m and shows the last.
// It names each one after its place in the history, so revision n is vn,
// counted from 1.
func addRevisions(m *yamlviewport.Model, docs ...string) {
	for _, doc := range docs {
		name := fmt.Sprintf("v%d", m.RevisionCount()+1)
		addRevision(
			m,
			niceyaml.NewSourceFromString(doc, niceyaml.WithName(name), niceyaml.WithByteLimit(niceyaml.NoLimit)),
		)
	}
}

// addRevision appends r to the history of m and shows it.
func addRevision(m *yamlviewport.Model, r yamlviewport.Revision) {
	if m.AppendRevision(r) {
		m.GotoRevision(m.RevisionCount() - 1)
	}
}

// searchNext moves the selected match of m ahead by n matches.
func searchNext(m *yamlviewport.Model, n int) {
	for range n {
		m.SearchNext()
	}
}

// Documents that several tests share.
var (
	// Ten lines that each fit one row.
	verticalYAML = stringtest.Input(`
		line1: a
		line2: b
		line3: c
		line4: d
		line5: e
		line6: f
		line7: g
		line8: h
		line9: i
		line10: j
	`)

	// Three lines, the second of which runs past the width of the
	// viewport.
	wideYAML = stringtest.Input(`
		short: x
		very_long_key_name_that_requires_horizontal_scrolling: "This is a very long value that extends well beyond the viewport width and requires scrolling to see"
		another: y
	`)

	// Ten lines, the fifth of which wraps onto several rows of a narrow
	// viewport.
	wrapYAML = stringtest.Input(`
		line1: a
		line2: b
		line3: c
		line4: d
		line5: "a value long enough to wrap onto several rows of a narrow viewport"
		line6: f
		line7: g
		line8: h
		line9: i
		line10: j
	`)

	// One line that holds "alpha", and a second revision that adds
	// another.
	alphaYAML      = "key: alpha\n"
	alphaTwiceYAML = stringtest.LinesLF("key: alpha", "other: alpha")

	// Three short lines, and a second revision that changes the middle
	// one.
	threeYAML        = stringtest.LinesLF("a: 1", "b: 2", "c: 3")
	threeChangedYAML = stringtest.LinesLF("a: 1", "b: 9", "c: 3")

	// Revisions the golden tests of the view modes diff. The second
	// changes lines throughout the first.
	modeRev1YAML = stringtest.Input(`
		name: original
		count: 10
		enabled: true
		description: "This is the original description"
		tags:
		  - alpha
		  - beta
		settings:
		  timeout: 30
		  retries: 3
	`)

	modeRev2YAML = stringtest.Input(`
		name: modified
		count: 20
		enabled: true
		description: "This is the updated description"
		tags:
		  - alpha
		  - gamma
		settings:
		  timeout: 60
		  retries: 5
	`)

	// The third revision changes more lines and adds a list item.
	modeRev3YAML = stringtest.Input(`
		name: final
		count: 30
		enabled: false
		description: "This is the final description"
		tags:
		  - alpha
		  - gamma
		  - delta
		settings:
		  timeout: 90
		  retries: 10
	`)

	// Revisions the [yamlviewport.Model.HitAt] tests point into. The
	// second line of the first two holds wide characters, and each later
	// revision changes the lines between the first and the last.
	hitV1 = stringtest.LinesLF("a: 1", "b: 日本語 x", "c: 3")
	hitV2 = stringtest.LinesLF("a: 1", "b: 日本 y", "new: line here", "c: 3")
	hitV3 = stringtest.LinesLF("a: 1", "new: line here", "c: 3", "d: 4")

	// Revisions that differ in the padding of one line and the value of
	// another. The default differ counts both lines, and [paddingDiffer]
	// counts only the value.
	paddedBefore = stringtest.LinesLF("a: 1", "b:   2", "c: 3")
	paddedAfter  = stringtest.LinesLF("a: 1", "b: 2", "c: 30")
)

func TestViewport_Golden(t *testing.T) {
	t.Parallel()

	type goldenTest struct {
		setupFunc func(m *yamlviewport.Model)
		// The printer of the model, [testPrinter] when nil.
		printer *printer.Printer
		style   lipgloss.Style
		yaml    string
		// The viewport is 80 columns wide and 24 rows tall unless the case
		// sets width or height.
		width  int
		height int
	}

	fullYAML := yamltest.ReadFile(t, "testdata/full.yaml")

	simpleYAML := stringtest.Input(`
		key: value
		number: 42
		bool: true
		list:
		  - item1
		  - item2
		nested:
		  child: data
	`)

	diffBeforeYAML := stringtest.Input(`
		name: original
		count: 10
		enabled: true
	`)

	diffAfterYAML := stringtest.Input(`
		name: modified
		count: 20
		enabled: true
		new_field: added
	`)

	tcs := map[string]goldenTest{
		"WrapScrolledToBottom": {
			// Line 5 wraps to several rows. Scrolling by row reaches the
			// last line, which an offset counted in lines does not reach.
			yaml:   wrapYAML,
			width:  30,
			height: 5,
			setupFunc: func(m *yamlviewport.Model) {
				m.GotoBottom()
			},
		},
		"WrapScrolledIntoLine": {
			// An offset inside the wrapped line starts the view on one of
			// its continuation rows.
			yaml:   wrapYAML,
			width:  30,
			height: 5,
			setupFunc: func(m *yamlviewport.Model) {
				m.SetYOffset(6)
			},
		},
		"BasicView": {
			yaml: simpleYAML,
		},
		"WithLineNumbers": {
			printer: testPrinterWithLineNumbers(),
			yaml:    simpleYAML,
		},
		"DefaultColors": {
			printer: testPrinterWithColors(),
			yaml:    simpleYAML,
		},
		"FullYAML": {
			yaml: fullYAML,
		},
		"SearchHighlight": {
			printer: testPrinterWithSearch(),
			yaml:    simpleYAML,
			setupFunc: func(m *yamlviewport.Model) {
				m.SetSearchTerm("item")
			},
		},
		"DiffMode": {
			yaml: diffAfterYAML,
			setupFunc: func(m *yamlviewport.Model) {
				m.ClearRevisions()
				addRevisions(m, diffBeforeYAML, diffAfterYAML)
				m.GotoRevision(1) // Show diff between revision 0 and 1.
			},
		},
		"ScrolledContent": {
			yaml:   fullYAML,
			height: 10,
			setupFunc: func(m *yamlviewport.Model) {
				m.SetYOffset(15) // Scroll down to middle of content.
			},
		},
		"HorizontalScroll": {
			yaml:   wideYAML,
			width:  40,
			height: 10,
			setupFunc: func(m *yamlviewport.Model) {
				m.ToggleWordWrap() // Disable wrap (default is true).
				m.SetXOffset(20)   // Scroll right.
			},
		},
		"HorizontalScrollNoOffset": {
			yaml:   wideYAML,
			width:  40,
			height: 10,
			setupFunc: func(m *yamlviewport.Model) {
				m.ToggleWordWrap() // Disable wrap (default is true).

				// With wrap off and XOffset at 0, the viewport truncates
				// the lines at its right edge.
			},
		},
		"EmptyContent": {
			yaml: "",
		},
		"StyledContainer": {
			style: normalBorder().Padding(1),
			yaml:  simpleYAML,
		},
		"SmallViewport": {
			yaml:   simpleYAML,
			width:  20,
			height: 5,
		},
		"SearchNavigateNext": {
			// "i" matches four times, in list, item1, item2, and child, so
			// each navigation case selects a different match.
			printer: testPrinterWithSearch(),
			yaml:    simpleYAML,
			setupFunc: func(m *yamlviewport.Model) {
				m.SetSearchTerm("i")
				m.SearchNext() // Move to the second match, in item1.
			},
		},
		"SearchNoMatches": {
			printer: testPrinterWithSearch(),
			yaml:    simpleYAML,
			setupFunc: func(m *yamlviewport.Model) {
				m.SetSearchTerm("nonexistent")
			},
		},
		"SearchNavigatePrevious": {
			printer: testPrinterWithSearch(),
			yaml:    simpleYAML,
			setupFunc: func(m *yamlviewport.Model) {
				m.SetSearchTerm("i")
				m.SearchPrevious() // Wrap from the first match to the last, in child.
			},
		},
		"SearchWrapAroundNext": {
			printer: testPrinterWithSearch(),
			yaml:    simpleYAML,
			setupFunc: func(m *yamlviewport.Model) {
				m.SetSearchTerm("i")
				m.SearchNext() // Second match, in item1.
				m.SearchNext() // Third match, in item2.
				m.SearchNext() // Fourth match, in child.
				m.SearchNext() // Wrap to the first match, in list.
			},
		},
		"SearchWrapAroundPrevious": {
			printer: testPrinterWithSearch(),
			yaml:    simpleYAML,
			setupFunc: func(m *yamlviewport.Model) {
				m.SetSearchTerm("i")
				m.SearchPrevious() // Wrap to the last match, in child.
				m.SearchPrevious() // Move back to the third match, in item2.
			},
		},
		"SearchMultipleMatchesSameLine": {
			// The XML tags of the test styles take up columns, so the
			// viewport is wide enough that the highlighted line fits on
			// one row.
			printer: testPrinterWithSearch(),
			yaml: stringtest.Input(`
				item: item_value
				another: data
			`),
			width: 120,
			setupFunc: func(m *yamlviewport.Model) {
				m.SetSearchTerm("item") // Matches twice on the same line.
			},
		},
		"SearchClear": {
			printer: testPrinterWithSearch(),
			yaml:    simpleYAML,
			setupFunc: func(m *yamlviewport.Model) {
				m.SetSearchTerm("item")
				m.ClearSearch() // Clearing the search removes the highlights.
			},
		},
		"SearchScrollsToFirstMatch": {
			// With a small viewport, setting a search term scrolls to the
			// first match. "timeout" first appears on line 36 in
			// full.yaml.
			printer: testPrinterWithSearch(),
			yaml:    fullYAML,
			height:  10,
			setupFunc: func(m *yamlviewport.Model) {
				m.SetSearchTerm("timeout") // First match is on line 36.
			},
		},
		"SearchScrollsToNextMatch": {
			// Navigating to the next match scrolls the viewport. "timeout"
			// appears on lines 36 and 41 in full.yaml.
			printer: testPrinterWithSearch(),
			yaml:    fullYAML,
			height:  10,
			setupFunc: func(m *yamlviewport.Model) {
				m.SetSearchTerm("timeout")
				m.SearchNext() // Navigate to second match on line 41.
			},
		},
		"SearchScrollsToPreviousMatch": {
			// SearchPrevious scrolls to the previous match. The case steps
			// to the second "timeout" match and returns to the first.
			printer: testPrinterWithSearch(),
			yaml:    fullYAML,
			height:  10,
			setupFunc: func(m *yamlviewport.Model) {
				m.SetSearchTerm("timeout")
				m.SearchNext()     // Move to second match.
				m.SearchPrevious() // Move back to first match.
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(
				tc.printer,
				cmp.Or(tc.width, 80),
				cmp.Or(tc.height, 24),
				yamlviewport.WithContainerStyle(tc.style),
			)
			setRevision(&m, tc.yaml)

			if tc.setupFunc != nil {
				tc.setupFunc(&m)
			}

			golden.RequireEqual(t, m.View())
		})
	}
}

func TestViewport_Scrolling(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		setup func(m *yamlviewport.Model)
		test  func(t *testing.T, m *yamlviewport.Model)
		yaml  string
		// The viewport is 80 columns wide and 5 rows tall unless the case
		// sets width or height.
		width  int
		height int
	}{
		"Vertical/ScrollDown": {
			yaml: verticalYAML,
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				assert.Equal(t, 0, m.YOffset())
				assert.True(t, m.AtTop())
				assert.False(t, m.AtBottom())

				m.ScrollDown(2)
				assert.Equal(t, 2, m.YOffset())
				assert.False(t, m.AtTop())
			},
		},
		"Vertical/ScrollUp": {
			yaml: verticalYAML,
			setup: func(m *yamlviewport.Model) {
				m.SetYOffset(5)
			},
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				m.ScrollUp(2)
				assert.Equal(t, 3, m.YOffset())
			},
		},
		"Vertical/PageDown": {
			yaml: verticalYAML,
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				m.PageDown()
				assert.Equal(t, 5, m.YOffset())
			},
		},
		"Vertical/PageUp": {
			yaml: verticalYAML,
			setup: func(m *yamlviewport.Model) {
				m.GotoBottom()
			},
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				m.PageUp()
				assert.Equal(t, 0, m.YOffset())
			},
		},
		"Vertical/ScrollDownNegativeAtBottom": {
			yaml: verticalYAML,
			setup: func(m *yamlviewport.Model) {
				m.GotoBottom()
			},
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				m.ScrollDown(-3)
				assert.Equal(t, 2, m.YOffset())
			},
		},
		"Vertical/ScrollUpNegativeAtTop": {
			yaml: verticalYAML,
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				m.ScrollUp(-3)
				assert.Equal(t, 3, m.YOffset())
			},
		},
		"Vertical/HalfPageDown": {
			yaml:   verticalYAML,
			height: 6,
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				m.HalfPageDown()
				assert.Equal(t, 3, m.YOffset())
			},
		},
		"Vertical/HalfPageUp": {
			yaml:   verticalYAML,
			height: 6,
			setup: func(m *yamlviewport.Model) {
				m.GotoBottom()
			},
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				m.HalfPageUp()
				// The bottom of 10 lines at a height of 6 is offset 4, and
				// half a page is 3 rows.
				assert.Equal(t, 1, m.YOffset())
			},
		},
		"Vertical/GotoTopBottom": {
			yaml: verticalYAML,
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				m.GotoBottom()
				assert.True(t, m.AtBottom())

				m.GotoTop()
				assert.True(t, m.AtTop())
				assert.Equal(t, 0, m.YOffset())
			},
		},
		"Vertical/ScrollPercent": {
			yaml: verticalYAML,
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				assert.InDelta(t, 0.0, m.ScrollPercent(), 0.01)

				m.GotoBottom()
				assert.InDelta(t, 1.0, m.ScrollPercent(), 0.01)
			},
		},
		"Vertical/ScrollDownByZero": {
			yaml:   verticalYAML,
			height: 2,
			setup: func(m *yamlviewport.Model) {
				m.SetYOffset(1)
			},
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				require.False(t, m.AtBottom())
				m.ScrollDown(0)
				assert.Equal(t, 1, m.YOffset())
			},
		},
		"Vertical/ScrollUpByZero": {
			yaml:   verticalYAML,
			height: 2,
			setup: func(m *yamlviewport.Model) {
				m.SetYOffset(2)
			},
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				m.ScrollUp(0)
				assert.Equal(t, 2, m.YOffset())
			},
		},
		"Vertical/ScrollDownWithoutLines": {
			height: 10,
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				m.ScrollDown(1)
				assert.Equal(t, 0, m.YOffset())
			},
		},
		"Vertical/ScrollUpWithoutLines": {
			height: 10,
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				m.ScrollUp(1)
				assert.Equal(t, 0, m.YOffset())
			},
		},
		"Vertical/HalfPageOfOneRow": {
			// Half a page of one row of content still scrolls one row.
			yaml:   verticalYAML,
			height: 1,
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				m.HalfPageDown()
				assert.Equal(t, 1, m.YOffset())

				m.HalfPageUp()
				assert.Equal(t, 0, m.YOffset())
			},
		},
		"Horizontal/ToggleWordWrapResetsXOffset": {
			yaml:   "key: very long value that exceeds width\n",
			width:  20,
			height: 10,
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.ToggleWordWrap()
				assert.False(t, m.WordWrap())

				m.ScrollRight(5)
				assert.Equal(t, 5, m.XOffset())

				// Turning wrap back on returns the view to its first
				// column.
				m.ToggleWordWrap()
				assert.True(t, m.WordWrap())
				assert.Equal(t, 0, m.XOffset())
			},
		},
		"Horizontal/WordWrapDisablesScroll": {
			yaml:   "key: very long value that exceeds the viewport width\n",
			width:  20,
			height: 10,
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				require.True(t, m.WordWrap())

				before := m.View()

				// Rows that wrap within the width leave nothing to scroll,
				// so the offset remains at 0.
				m.ScrollRight(6)
				m.ScrollRight(6)
				assert.Equal(t, 0, m.XOffset())
				assert.Equal(t, before, m.View())
				assert.InDelta(t, 1.0, m.HorizontalScrollPercent(), 0.01)

				m.SetXOffset(12)
				assert.Equal(t, 0, m.XOffset())

				// Turning wrap off shows the lines from their first
				// column.
				m.SetWordWrap(false)
				assert.Equal(t, 0, m.XOffset())
				assert.Contains(t, m.View(), "key: very long")
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), cmp.Or(tc.width, 80), cmp.Or(tc.height, 5))

			// A case without YAML scrolls a model that does not hold a
			// revision.
			if tc.yaml != "" {
				setRevision(&m, tc.yaml)
			}

			if tc.setup != nil {
				tc.setup(&m)
			}

			tc.test(t, &m)
		})
	}
}

func TestViewport_ScrollingWithoutWrap(t *testing.T) {
	t.Parallel()

	// Each case scrolls wideYAML in a 40 by 10 viewport with word wrap
	// off, so its long line runs past the right edge.
	tcs := map[string]struct {
		test func(t *testing.T, m *yamlviewport.Model)
	}{
		"ScrollRight": {
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				assert.Equal(t, 0, m.XOffset())

				m.ScrollRight(10)
				assert.Equal(t, 10, m.XOffset())
			},
		},
		"ScrollLeft": {
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				m.SetXOffset(20)

				m.ScrollLeft(5)
				assert.Equal(t, 15, m.XOffset())
			},
		},
		"SetHorizontalStep": {
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				m.SetHorizontalStep(10)

				*m, _ = m.Update(tea.KeyPressMsg{Code: 'l'})
				assert.Equal(t, 10, m.XOffset())

				*m, _ = m.Update(tea.KeyPressMsg{Code: 'h'})
				assert.Equal(t, 0, m.XOffset())
			},
		},
		"HorizontalScrollPercent": {
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				assert.InDelta(t, 0.0, m.HorizontalScrollPercent(), 0.01)
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 40, 10)
			setRevision(&m, wideYAML)
			m.SetWordWrap(false)

			tc.test(t, &m)
		})
	}
}

func TestViewport_RowScrolling(t *testing.T) {
	t.Parallel()

	newModel := func(t *testing.T) *yamlviewport.Model {
		t.Helper()

		m := testModel(testPrinter(), 30, 5)
		setRevision(&m, wrapYAML)

		return &m
	}

	t.Run("counts rows and lines separately", func(t *testing.T) {
		t.Parallel()

		m := newModel(t)

		assert.Equal(t, 10, m.TotalLineCount())
		assert.Greater(t, m.TotalRowCount(), 10)
		assert.Equal(t, 5, m.VisibleRowCount())
		assert.Equal(t, 5, m.VisibleLineCount())

		// With wrapping off, every line is one row.
		m.SetWordWrap(false)
		assert.Equal(t, 10, m.TotalRowCount())
	})

	t.Run("top line counts lines", func(t *testing.T) {
		t.Parallel()

		m := newModel(t)
		assert.Equal(t, 0, m.TopLine())

		// Row 5 is the second row of line5, which wraps.
		m.SetYOffset(5)
		assert.Equal(t, 4, m.TopLine())

		// The last five rows hold line6 through line10.
		m.GotoBottom()
		assert.Greater(t, m.YOffset(), 5)
		assert.Equal(t, 5, m.TopLine())
	})

	t.Run("bottom shows the last line", func(t *testing.T) {
		t.Parallel()

		m := newModel(t)
		m.GotoBottom()

		assert.Equal(t, m.TotalRowCount()-5, m.YOffset())
		assert.True(t, m.AtBottom())
		assert.InDelta(t, 1.0, m.ScrollPercent(), 0.01)
		assert.Contains(t, lastRow(m.View()), "line10")

		// One row up still ends inside the document, not past it.
		m.ScrollUp(1)
		assert.False(t, m.AtBottom())
		assert.Contains(t, lastRow(m.View()), "line9")
	})

	t.Run("scrolls through a wrapped line one row at a time", func(t *testing.T) {
		t.Parallel()

		m := newModel(t)
		m.SetYOffset(4) // Line 5 starts at row 4.

		assert.Contains(t, firstRow(m.View()), "line5")

		m.ScrollDown(1)
		assert.Equal(t, 5, m.YOffset())

		top := firstRow(m.View())
		assert.NotContains(t, top, "line5")
		assert.NotContains(t, top, "line6")
		assert.Equal(t, 5, m.VisibleRowCount())
	})

	t.Run("mouse wheel scrolls by rows", func(t *testing.T) {
		t.Parallel()

		m := newModel(t)
		m.SetYOffset(4)

		updated, _ := m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
		assert.Equal(t, 4+updated.MouseWheelDelta, updated.YOffset())
	})

	t.Run("resize keeps the offset inside the rows", func(t *testing.T) {
		t.Parallel()

		m := newModel(t)
		m.GotoBottom()

		// A wider viewport wraps less, so the maximum offset drops and the
		// offset follows it.
		m.SetWidth(200)
		assert.Equal(t, 10, m.TotalRowCount())
		assert.Equal(t, 5, m.YOffset())
	})
}

func TestViewport_LayoutChangesKeepTopLine(t *testing.T) {
	t.Parallel()

	// The first 50 lines wrap to two rows at width 30 and fit one row at
	// width 60. So line k100 starts at row 150 when they wrap and at row
	// 100 when they do not.
	var src strings.Builder

	for i := range 200 {
		value := "v"
		if i < 50 {
			value = strings.TrimSpace(strings.Repeat("word ", 8))
		}

		fmt.Fprintf(&src, "k%d: %s\n", i, value)
	}

	tcs := map[string]struct {
		change     func(m *yamlviewport.Model)
		wantTop    string
		offset     int
		wantOffset int
	}{
		"wrap off": {
			offset:     150,
			change:     func(m *yamlviewport.Model) { m.SetWordWrap(false) },
			wantOffset: 100,
			wantTop:    "k100:",
		},
		"wider width": {
			offset:     150,
			change:     func(m *yamlviewport.Model) { m.SetWidth(60) },
			wantOffset: 100,
			wantTop:    "k100:",
		},
		"several changes before a read": {
			offset: 150,
			change: func(m *yamlviewport.Model) {
				m.SetWordWrap(false)
				m.SetWidth(60)
				m.SetWordWrap(true)
			},
			wantOffset: 100,
			wantTop:    "k100:",
		},
		"view renders first": {
			offset: 150,
			change: func(m *yamlviewport.Model) {
				m.SetWordWrap(false)

				// View has a value receiver, so the copy that it runs
				// on fills the row counts that m shares.
				_ = m.View()
			},
			wantOffset: 100,
			wantTop:    "k100:",
		},
		"second row of a wrapped line with the same layout": {
			offset:     21,
			change:     func(m *yamlviewport.Model) { m.SetPrinter(testPrinter()) },
			wantOffset: 21,
		},
		"second row of a line that stops wrapping": {
			offset:     21,
			change:     func(m *yamlviewport.Model) { m.SetWordWrap(false) },
			wantOffset: 10,
			wantTop:    "k10:",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 30, 5)
			setRevision(&m, src.String())
			require.Equal(t, 250, m.TotalRowCount())

			m.SetYOffset(tc.offset)
			tc.change(&m)

			assert.Equal(t, tc.wantOffset, m.YOffset())

			if tc.wantTop != "" {
				assert.Contains(t, firstRow(m.View()), tc.wantTop)
			}
		})
	}
}

func TestViewport_LayoutChangesKeepFrameRow(t *testing.T) {
	t.Parallel()

	border := normalBorder()
	padding := lipgloss.NewStyle().PaddingTop(2).PaddingBottom(2)
	tall := border.Padding(1, 1)

	// A view at the top remains at the top, so a frame that appears or
	// grows shows its outer row. A view whose top row lies in the frame
	// keeps the same row of that frame at the top, or its last row when
	// the frame shrinks.
	tcs := map[string]struct {
		container lipgloss.Style
		change    func(m *yamlviewport.Model)
		wantTop   string
		lines     int
		height    int
		offset    int
		want      int
		bottom    bool
	}{
		"top gains a border": {
			container: lipgloss.NewStyle(),
			lines:     50,
			height:    5,
			change:    func(m *yamlviewport.Model) { m.SetPrinter(framedPrinter(border)) },
			want:      0,
			wantTop:   "─",
		},
		"top frame grows": {
			container: border,
			lines:     50,
			height:    5,
			change:    func(m *yamlviewport.Model) { m.SetPrinter(framedPrinter(tall)) },
			want:      0,
			wantTop:   "─",
		},
		"top frame shrinks under its last row": {
			container: padding,
			lines:     50,
			height:    5,
			offset:    1,
			change:    func(m *yamlviewport.Model) { m.SetPrinter(framedPrinter(border)) },
			want:      0,
			wantTop:   "─",
		},
		"second row of the top padding with the same layout": {
			container: padding,
			lines:     50,
			height:    5,
			offset:    1,
			change:    func(m *yamlviewport.Model) { m.SetPrinter(framedPrinter(padding)) },
			want:      1,
		},
		"bottom padding with the same layout": {
			container: padding,
			lines:     5,
			height:    1,
			bottom:    true,
			change:    func(m *yamlviewport.Model) { m.SetPrinter(framedPrinter(padding)) },
			want:      8,
		},
		"bottom frame taller than height with the same layout": {
			container: tall,
			lines:     10,
			height:    2,
			bottom:    true,
			change:    func(m *yamlviewport.Model) { m.SetPrinter(framedPrinter(tall)) },
			want:      12,
		},
		"bottom frame taller than height at a new width": {
			container: tall,
			lines:     10,
			height:    2,
			bottom:    true,
			change:    func(m *yamlviewport.Model) { m.SetWidth(41) },
			want:      12,
		},
		"bottom frame taller than height with wrap off": {
			container: tall,
			lines:     10,
			height:    2,
			bottom:    true,
			change:    func(m *yamlviewport.Model) { m.SetWordWrap(false) },
			want:      12,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(framedPrinter(tc.container), 40, tc.height)
			setRevision(&m, yamltest.GenerateYAML(tc.lines))

			if tc.bottom {
				m.GotoBottom()
			} else {
				m.SetYOffset(tc.offset)
			}

			// A program renders the view before the layout changes.
			_ = m.View()

			tc.change(&m)

			assert.Equal(t, tc.want, m.YOffset())

			if tc.bottom {
				assert.True(t, m.AtBottom())
			}

			if tc.wantTop != "" {
				assert.Contains(t, firstRow(m.View()), tc.wantTop)
			}
		})
	}
}

func TestViewport_ContainerStyleKeepsTopLine(t *testing.T) {
	t.Parallel()

	// The new style makes the content area taller and narrower at the same
	// time. The taller area lowers the scroll limit of the old layout to
	// k17. But the lines wrap in the narrower area, so the new layout can
	// still show k20 at the top.
	m := testModel(testPrinter(), 40, 13)
	m.SetContainerStyle(lipgloss.NewStyle().PaddingTop(3))
	setRevision(&m, yamltest.GenerateLines(30, "k%02d: word word word word"))
	m.GotoBottom()
	require.Equal(t, 20, m.YOffset())

	m.SetContainerStyle(lipgloss.NewStyle().PaddingLeft(25))

	assert.Equal(t, 40, m.YOffset())

	assert.Contains(t, firstRow(m.View()), "k20:")
}

func TestViewport_ResizeClampsOffsetAtOnce(t *testing.T) {
	t.Parallel()

	// Each resize clamps the offset to the content area that it leaves.
	// So a larger area between two resizes lowers the offset whether or
	// not anything reads it in between.
	src := yamltest.GenerateYAML(30)

	// A top padding of 90 rows leaves a content area 10 rows tall in a
	// viewport 100 rows tall, and keeps the content width.
	padded := lipgloss.NewStyle().PaddingTop(90)

	// A border leaves a content area 10 rows tall in a viewport 12 rows
	// tall, and narrows the content width.
	bordered := normalBorder()

	tcs := map[string]struct {
		style  lipgloss.Style
		resize func(m *yamlviewport.Model)
		height int
		want   int
	}{
		"taller": {
			height: 10,
			resize: func(m *yamlviewport.Model) {
				m.SetHeight(100)
				m.SetHeight(10)
			},
			want: 0,
		},
		"taller with a read between": {
			height: 10,
			resize: func(m *yamlviewport.Model) {
				m.SetHeight(100)
				m.AtTop()
				m.SetHeight(10)
			},
			want: 0,
		},
		"taller with a view between": {
			height: 10,
			resize: func(m *yamlviewport.Model) {
				m.SetHeight(100)

				_ = m.View()

				m.SetHeight(10)
			},
			want: 0,
		},
		"partly taller": {
			height: 10,
			resize: func(m *yamlviewport.Model) {
				m.SetHeight(15)
				m.SetHeight(10)
			},
			want: 15,
		},
		"taller at a new width": {
			height: 10,
			resize: func(m *yamlviewport.Model) {
				m.SetWidth(70)
				m.SetHeight(100)
				m.SetHeight(10)
			},
			want: 0,
		},
		"taller at a new width with a read between": {
			height: 10,
			resize: func(m *yamlviewport.Model) {
				m.SetWidth(70)
				m.SetHeight(100)
				m.AtTop()
				m.SetHeight(10)
			},
			want: 0,
		},
		"container frame shrinks": {
			style:  padded,
			height: 100,
			resize: func(m *yamlviewport.Model) {
				m.SetContainerStyle(lipgloss.NewStyle())
				m.SetContainerStyle(padded)
			},
			want: 0,
		},
		"container frame shrinks with a read between": {
			style:  padded,
			height: 100,
			resize: func(m *yamlviewport.Model) {
				m.SetContainerStyle(lipgloss.NewStyle())
				m.AtTop()
				m.SetContainerStyle(padded)
			},
			want: 0,
		},
		"container border removed and restored": {
			style:  bordered,
			height: 12,
			resize: func(m *yamlviewport.Model) {
				m.SetContainerStyle(lipgloss.NewStyle())
				m.SetContainerStyle(bordered)
			},
			want: 18,
		},
		"container border removed and restored with a read between": {
			style:  bordered,
			height: 12,
			resize: func(m *yamlviewport.Model) {
				m.SetContainerStyle(lipgloss.NewStyle())
				m.AtTop()
				m.SetContainerStyle(bordered)
			},
			want: 18,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 80, tc.height, yamlviewport.WithContainerStyle(tc.style))
			setRevision(&m, src)
			m.SetYOffset(20)
			require.Equal(t, 20, m.YOffset())

			tc.resize(&m)

			assert.Equal(t, tc.want, m.YOffset())
		})
	}
}

func TestViewport_ScrollBeforeSize(t *testing.T) {
	t.Parallel()

	// A program sets the search term or reveals a position before its
	// first window size message. The scroll waits for the size, so the
	// view matches one that got its size first. The target sits on the
	// center row, and with wrap off the view scrolls sideways to it.
	const width, height = 30, 10

	plain := yamltest.GenerateLines(60, "key%d: value")
	wordy := yamltest.GenerateLines(60, "k%d: "+strings.TrimSpace(strings.Repeat("word ", 8)))
	deepLine := "k30: " + strings.Repeat("word ", 30) + "needle " + strings.Repeat("word ", 30)

	needle := replaceLine(plain, 40, "key40: needle")
	wrapped := replaceLine(wordy, 40, "needle: here")
	deep := replaceLine(wordy, 30, deepLine)

	search := func(_ *testing.T, m *yamlviewport.Model) { m.SetSearchTerm("needle") }
	clearSearch := func(m *yamlviewport.Model) { m.ClearSearch() }
	reveal := func(line, col int, want bool) func(t *testing.T, m *yamlviewport.Model) {
		return func(t *testing.T, m *yamlviewport.Model) {
			t.Helper()

			hit := yamlviewport.Hit{Revision: m.RevisionIndex(), Position: position.New(line, col)}
			require.Equal(t, want, m.Reveal(hit))
		}
	}

	tcs := map[string]struct {
		// Sets the content and the modes.
		setup  func(m *yamlviewport.Model)
		scroll func(t *testing.T, m *yamlviewport.Model)
		// Changes the layout. The Model that gets its size last changes it
		// after scroll, and the one that gets its size first before it.
		layout func(m *yamlviewport.Model)
		// Gives the content area room. The default sets the width and then
		// the height.
		size func(m *yamlviewport.Model)
		// Runs on both Models after the size. A search scroll that still
		// waits does not find a match after ClearSearch, and it leaves the
		// view at the top. So ClearSearch here shows whether the size ran
		// the scroll.
		after func(m *yamlviewport.Model)
		// Reports that the center row shows "needle".
		centered bool
	}{
		"search": {
			setup:    func(m *yamlviewport.Model) { setRevision(m, needle) },
			scroll:   search,
			centered: true,
		},
		"search in wrapped lines": {
			setup:    func(m *yamlviewport.Model) { setRevision(m, wrapped) },
			scroll:   search,
			centered: true,
		},
		"search deep in a wrapped line": {
			setup:    func(m *yamlviewport.Model) { setRevision(m, deep) },
			scroll:   search,
			centered: true,
		},
		"search past the right edge": {
			setup: func(m *yamlviewport.Model) {
				m.SetWordWrap(false)
				setRevision(m, replaceLine(plain, 40, "key40: "+strings.Repeat("-", 60)+"needle"))
			},
			scroll:   search,
			centered: true,
		},
		"search in the right pane": {
			setup: func(m *yamlviewport.Model) {
				addRevisions(m, plain, needle)
				m.SetViewMode(yamlviewport.ViewModeSideBySide)
			},
			scroll: search,
			size: func(m *yamlviewport.Model) {
				m.SetWidth(2*width + 1)
				m.SetHeight(height)
			},
			centered: true,
		},
		"next match": {
			setup:    func(m *yamlviewport.Model) { setRevision(m, replaceLine(needle, 20, "key20: needle")) },
			scroll:   func(_ *testing.T, m *yamlviewport.Model) { m.SetSearchTerm("needle"); m.SearchNext() },
			centered: true,
		},
		"reveal": {
			setup:    func(m *yamlviewport.Model) { setRevision(m, needle) },
			scroll:   reveal(40, 0, true),
			centered: true,
		},
		"reveal deep in a wrapped line": {
			setup:    func(m *yamlviewport.Model) { setRevision(m, deep) },
			scroll:   reveal(30, strings.Index(deepLine, "needle"), true),
			centered: true,
		},
		"reveal past the last line": {
			setup:  func(m *yamlviewport.Model) { setRevision(m, needle) },
			scroll: reveal(60, 0, false),
		},
		"wrap turned off before the size": {
			setup:    func(m *yamlviewport.Model) { setRevision(m, deep) },
			scroll:   search,
			layout:   func(m *yamlviewport.Model) { m.SetWordWrap(false) },
			centered: true,
		},
		"line numbers before the size": {
			setup:    func(m *yamlviewport.Model) { setRevision(m, wrapped) },
			scroll:   search,
			layout:   func(m *yamlviewport.Model) { m.SetPrinter(testPrinterWithLineNumbers()) },
			centered: true,
		},
		"height before width": {
			setup:  func(m *yamlviewport.Model) { setRevision(m, wrapped) },
			scroll: search,
			size: func(m *yamlviewport.Model) {
				m.SetHeight(height)
				m.SetWidth(width)
			},
			after:    clearSearch,
			centered: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			layout := func(m *yamlviewport.Model) {
				if tc.layout != nil {
					tc.layout(m)
				}
			}

			size := func(m *yamlviewport.Model) {
				m.SetWidth(width)
				m.SetHeight(height)
			}
			if tc.size != nil {
				size = tc.size
			}

			after := func(m *yamlviewport.Model) {
				if tc.after != nil {
					tc.after(m)
				}
			}

			want := yamlviewport.New(yamlviewport.WithPrinter(testPrinter()))
			tc.setup(&want)
			layout(&want)
			size(&want)
			tc.scroll(t, &want)
			after(&want)

			got := yamlviewport.New(yamlviewport.WithPrinter(testPrinter()))
			tc.setup(&got)
			tc.scroll(t, &got)
			layout(&got)
			size(&got)
			after(&got)

			assert.Equal(t, want.YOffset(), got.YOffset())
			assert.Equal(t, want.XOffset(), got.XOffset())

			view := got.View()
			assert.Equal(t, want.View(), view)

			if tc.centered {
				assert.Equal(t, (height-1)/2, rowIndex(view, "needle"), screenMessage(&got))
			}
		})
	}
}

func TestViewport_ScrollBeforeSizeWaits(t *testing.T) {
	t.Parallel()

	// A scroll that waits for the size waits until the size comes. A later
	// scroll takes its place, and an explicit offset or a change of
	// content drops it. A revision that AppendRevision adds or
	// ReplaceRevision swaps in leaves it waiting.
	//
	// The scroll runs in the views that the viewport shows when the size
	// comes. A search scrolls to the match that is current then, so a
	// search without a match leaves the view at the top. The size runs the
	// scroll in either order of width and height, so a step after the size
	// starts from the match. Every line takes one row, so the offset that
	// centers line n is n-4. A note takes one more row above its line.
	plain := yamltest.GenerateLines(60, "key%d: value")
	needle := replaceLine(plain, 40, "key40: needle")

	search := func(m *yamlviewport.Model) { m.SetSearchTerm("needle") }

	// Each case checks the offset, which shows whether Reveal found the
	// line.
	reveal := func(m *yamlviewport.Model) { m.Reveal(yamlviewport.Hit{Position: position.New(50, 0)}) }

	appendRevision := func(m *yamlviewport.Model) { m.AppendRevision(niceyaml.NewSourceFromString(plain)) }

	// The step swaps the only revision for one of doc that carries a note
	// of one row above each of the given lines.
	replace := func(doc string, notes ...int) func(m *yamlviewport.Model) {
		return func(m *yamlviewport.Model) { m.ReplaceRevision(0, notedRevision("noted", doc, notes...)) }
	}

	tcs := map[string]struct {
		// Run before the size.
		steps []func(m *yamlviewport.Model)
		// Run after the size.
		after []func(m *yamlviewport.Model)
		want  int
	}{
		"search": {
			steps: []func(m *yamlviewport.Model){search},
			want:  36,
		},
		"search cleared after the size": {
			steps: []func(m *yamlviewport.Model){search},
			after: []func(m *yamlviewport.Model){func(m *yamlviewport.Model) { m.ClearSearch() }},
			want:  36,
		},
		"term without a match after the size": {
			steps: []func(m *yamlviewport.Model){search},
			after: []func(m *yamlviewport.Model){func(m *yamlviewport.Model) { m.SetSearchTerm("absent") }},
			want:  36,
		},
		"horizontal offset set after the size": {
			steps: []func(m *yamlviewport.Model){search},
			after: []func(m *yamlviewport.Model){func(m *yamlviewport.Model) { m.SetXOffset(0) }},
			want:  36,
		},
		"offset set": {
			steps: []func(m *yamlviewport.Model){search, func(m *yamlviewport.Model) { m.SetYOffset(5) }},
			want:  5,
		},
		"horizontal offset set": {
			steps: []func(m *yamlviewport.Model){search, func(m *yamlviewport.Model) { m.SetXOffset(0) }},
			want:  0,
		},
		"scroll down": {
			steps: []func(m *yamlviewport.Model){search, func(m *yamlviewport.Model) { m.ScrollDown(3) }},
			want:  3,
		},
		"go to top": {
			steps: []func(m *yamlviewport.Model){search, func(m *yamlviewport.Model) { m.GotoTop() }},
			want:  0,
		},
		"search cleared": {
			steps: []func(m *yamlviewport.Model){search, func(m *yamlviewport.Model) { m.ClearSearch() }},
			want:  0,
		},
		"term without a match": {
			steps: []func(m *yamlviewport.Model){search, func(m *yamlviewport.Model) { m.SetSearchTerm("absent") }},
			want:  0,
		},
		"content without a match": {
			steps: []func(m *yamlviewport.Model){search, func(m *yamlviewport.Model) { setRevision(m, plain) }},
			want:  0,
		},
		"content with a match on another line": {
			steps: []func(m *yamlviewport.Model){search, func(m *yamlviewport.Model) {
				setRevision(m, replaceLine(plain, 20, "key20: needle"))
			}},
			want: 16,
		},
		"reveal": {
			steps: []func(m *yamlviewport.Model){reveal},
			want:  46,
		},
		"reveal then content": {
			steps: []func(m *yamlviewport.Model){reveal, func(m *yamlviewport.Model) { setRevision(m, plain) }},
			want:  0,
		},
		"reveal then term without a match": {
			steps: []func(m *yamlviewport.Model){reveal, func(m *yamlviewport.Model) { m.SetSearchTerm("absent") }},
			want:  46,
		},
		"search then reveal then search cleared": {
			steps: []func(m *yamlviewport.Model){search, reveal, func(m *yamlviewport.Model) { m.ClearSearch() }},
			want:  46,
		},
		"reveal then search": {
			steps: []func(m *yamlviewport.Model){reveal, search},
			want:  36,
		},
		"search then revision appended": {
			steps: []func(m *yamlviewport.Model){search, appendRevision},
			want:  36,
		},
		"reveal then revision appended": {
			steps: []func(m *yamlviewport.Model){reveal, appendRevision},
			want:  46,
		},
		"search then revision replaced": {
			steps: []func(m *yamlviewport.Model){search, replace(needle, 5, 10)},
			want:  38,
		},
		"search then revision replaced without a match": {
			steps: []func(m *yamlviewport.Model){search, replace(plain)},
			want:  0,
		},
		"search then revision replaced with a match on another line": {
			steps: []func(m *yamlviewport.Model){search, replace(replaceLine(plain, 20, "key20: needle"))},
			want:  16,
		},
		"reveal then revision replaced": {
			steps: []func(m *yamlviewport.Model){reveal, replace(needle, 5, 10)},
			want:  48,
		},
		"reveal then revision replaced without the line": {
			steps: []func(m *yamlviewport.Model){reveal, replace(yamltest.GenerateLines(30, "key%d: value"))},
			want:  0,
		},
	}

	sizes := map[string]func(m *yamlviewport.Model){
		"width first": func(m *yamlviewport.Model) {
			m.SetWidth(30)
			m.SetHeight(10)
		},
		"height first": func(m *yamlviewport.Model) {
			m.SetHeight(10)
			m.SetWidth(30)
		},
	}

	for name, tc := range tcs {
		for order, size := range sizes {
			t.Run(name+", "+order, func(t *testing.T) {
				t.Parallel()

				m := yamlviewport.New(yamlviewport.WithPrinter(testPrinter()))
				setRevision(&m, needle)

				for _, step := range tc.steps {
					step(&m)
				}

				size(&m)

				for _, step := range tc.after {
					step(&m)
				}

				assert.Equal(t, tc.want, m.YOffset(), screenMessage(&m))
			})
		}
	}
}

func TestViewport_PresentationChangeKeepsWaitingScroll(t *testing.T) {
	t.Parallel()

	// Revision 1 changes lines 10 and 150 of revision 0, so the hunks of
	// the diff leave out line 120. A presentation change keeps a Reveal
	// that waits for room. The Reveal is the last scroll that the caller
	// asked for, so it wins over the selected search match. When the area
	// has room, it scrolls to its Hit in the views on display then, or
	// leaves the view in place when they do not show the Hit. A search
	// scroll that waits scrolls to the match that the change selects.
	// Every line takes one row, so the offset that centers row n is n-4.
	reveal := func(hit yamlviewport.Hit) func(t *testing.T, m *yamlviewport.Model) {
		return func(t *testing.T, m *yamlviewport.Model) {
			t.Helper()

			require.True(t, m.Reveal(hit))
		}
	}

	// Each pane of a side-by-side diff at a width of 4 takes zero columns,
	// so a Reveal waits there at a height of 10. The full view has room.
	narrow := func(t *testing.T, m *yamlviewport.Model) {
		t.Helper()

		m.SetWordWrap(false)
		m.SetWidth(4)
		m.SetHeight(10)
		m.SetViewMode(yamlviewport.ViewModeSideBySide)
		reveal(lineHit(1, 120))(t, m)
		require.Equal(t, 0, m.YOffset())
	}

	tcs := map[string]struct {
		// Runs at a width of 80 and a height of 0, before the modes.
		setup func(t *testing.T, m *yamlviewport.Model)
		// The line of the selected match, as selectedLine reports it.
		selected *yamlviewport.Hit
		// The view modes that the viewport takes in turn. A height of 10
		// follows them.
		modes []yamlviewport.ViewMode
		// The Hits that the view shows, and the Hits that it does not
		// show.
		shows, hides []yamlviewport.Hit
		// The width that the viewport takes after the modes, when it is
		// more than 0.
		width int
		// The vertical offset.
		y int
		// Reports that the view does not show the selected match.
		hidden bool
	}{
		"reveal in side-by-side": {
			setup: reveal(lineHit(1, 150)),
			modes: []yamlviewport.ViewMode{yamlviewport.ViewModeSideBySide},
			y:     146,
			shows: []yamlviewport.Hit{lineHit(1, 150)},
		},
		"reveal outside every hunk": {
			setup: reveal(lineHit(1, 120)),
			modes: []yamlviewport.ViewMode{yamlviewport.ViewModeHunks},
			y:     0,
			hides: []yamlviewport.Hit{lineHit(1, 120)},
		},
		"reveal outside every hunk, then full": {
			// The Reveal waits through the hunks, and the full view shows
			// the line on row 121.
			setup: reveal(lineHit(1, 120)),
			modes: []yamlviewport.ViewMode{yamlviewport.ViewModeHunks, yamlviewport.ViewModeFull},
			y:     117,
			shows: []yamlviewport.Hit{lineHit(1, 120)},
		},
		"reveal outside every hunk, from row 100": {
			// The change keeps the line on row 100 at the top. The hunks
			// show neither that line nor the Hit, so they aim at line 147,
			// the first line of the hunks after it. The hunks end before
			// they can put that line at the top, so they scroll to their
			// bottom.
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetYOffset(100)
				reveal(lineHit(1, 120))(t, m)
			},
			modes: []yamlviewport.ViewMode{yamlviewport.ViewModeHunks},
			y:     8,
			hides: []yamlviewport.Hit{lineHit(1, 120)},
		},
		"reveal after a reveal with room": {
			// The Reveal of line 50 has room, so the viewport records it.
			// The Reveal of line 120 waits and takes the place of the
			// recorded one, so the change does not reveal line 50 again.
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetHeight(10)
				reveal(lineHit(1, 50))(t, m)
				m.SetHeight(0)
				reveal(lineHit(1, 120))(t, m)
			},
			modes: []yamlviewport.ViewMode{yamlviewport.ViewModeSideBySide},
			y:     116,
			shows: []yamlviewport.Hit{lineHit(1, 120)},
			hides: []yamlviewport.Hit{lineHit(1, 50)},
		},
		"reveal after a search": {
			// The search selects its first match, on line 0, and the
			// change keeps that match without a scroll to it.
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetSearchTerm("needle")
				reveal(lineHit(1, 120))(t, m)
			},
			modes:    []yamlviewport.ViewMode{yamlviewport.ViewModeSideBySide},
			y:        116,
			shows:    []yamlviewport.Hit{lineHit(1, 120)},
			selected: new(lineHit(0, 0)),
			hidden:   true,
		},
		"search": {
			// The hunks do not show line 140, so they select the first
			// match after it, the deleted line 150.
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetSearchTerm("needle")
				searchNext(m, 15)
				require.Equal(t, lineHit(1, 140), selectedLine(t, m))
			},
			modes:    []yamlviewport.ViewMode{yamlviewport.ViewModeHunks},
			y:        8,
			selected: new(lineHit(0, 150)),
		},
		"search without a match in the new rows": {
			// The hunks do not hold a match, so the change drops the
			// search scroll. It puts line 120 at the top, the first line
			// of the hunk after line 100. No scroll waits, so the new
			// width keeps line 120 at the top.
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetHunkContext(30)
				m.SetYOffset(100)
				m.SetSearchTerm("k100:")
			},
			modes: []yamlviewport.ViewMode{yamlviewport.ViewModeHunks},
			width: 12,
			y:     45,
			shows: []yamlviewport.Hit{lineHit(1, 120)},
		},
		"change that gives the area room": {
			// The Reveal runs with the change to the full view.
			setup: narrow,
			modes: []yamlviewport.ViewMode{yamlviewport.ViewModeFull},
			y:     117,
			shows: []yamlviewport.Hit{lineHit(1, 120)},
		},
		"change that gives the area room, then hunks": {
			// The Reveal runs with the change to the full view and leaves
			// line 116 at the top. The hunks do not show the Hit or line
			// 116, so they aim at line 147, the first line of the hunks
			// after it. The hunks end before they can put that line at the
			// top, so they scroll to their bottom.
			setup: narrow,
			modes: []yamlviewport.ViewMode{yamlviewport.ViewModeFull, yamlviewport.ViewModeHunks},
			y:     8,
			hides: []yamlviewport.Hit{lineHit(1, 120)},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 80, 0)
			addRevisions(&m, placeDoc(), placeDoc(10, 150))

			tc.setup(t, &m)

			for _, mode := range tc.modes {
				m.SetViewMode(mode)
			}

			if tc.width > 0 {
				m.SetWidth(tc.width)
			}

			m.SetHeight(10)

			assert.Equal(t, tc.y, m.YOffset(), screenMessage(&m))

			for _, hit := range tc.shows {
				assert.True(t, m.Shows(hit), "%v: %s", hit, screenMessage(&m))
			}

			for _, hit := range tc.hides {
				assert.False(t, m.Shows(hit), "%v: %s", hit, screenMessage(&m))
			}

			if tc.selected != nil {
				assert.Equal(t, *tc.selected, selectedLine(t, &m))

				match, ok := m.SearchMatch(m.SearchIndex())
				require.True(t, ok)
				assert.Equal(t, !tc.hidden, m.Shows(match.Hit), screenMessage(&m))
			}
		})
	}
}

func TestViewport_ScrollBeforeSizeThenLayout(t *testing.T) {
	t.Parallel()

	// A height and then a width give the content area room, and the Model
	// scrolls to the match then. View has a value receiver, so it renders
	// a copy of the Model. A layout change after that keeps the top line,
	// as it does for a Model that got its size before the search.
	doc := replaceLine(
		yamltest.GenerateLines(60, "k%d: "+strings.TrimSpace(strings.Repeat("word ", 8))),
		40,
		"needle: here",
	)

	tcs := map[string]struct {
		change func(m *yamlviewport.Model)
	}{
		"no change":    {},
		"wrap off":     {change: func(m *yamlviewport.Model) { m.SetWordWrap(false) }},
		"line numbers": {change: func(m *yamlviewport.Model) { m.SetPrinter(testPrinterWithLineNumbers()) }},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			size := func(m *yamlviewport.Model) {
				m.SetHeight(10)
				m.SetWidth(30)
			}

			want := yamlviewport.New(yamlviewport.WithPrinter(testPrinter()))
			setRevision(&want, doc)
			size(&want)
			want.SetSearchTerm("needle")

			got := yamlviewport.New(yamlviewport.WithPrinter(testPrinter()))
			setRevision(&got, doc)
			got.SetSearchTerm("needle")
			size(&got)

			copied := got.View()
			require.Equal(t, 4, rowIndex(copied, "needle"), "screen:\n%s", copied)
			require.Equal(t, want.View(), copied)

			if tc.change != nil {
				tc.change(&want)
				tc.change(&got)
			}

			assert.Equal(t, want.YOffset(), got.YOffset())
			assert.Equal(t, want.View(), got.View())
		})
	}
}

func TestViewport_ContainerFrame(t *testing.T) {
	t.Parallel()

	src := yamltest.GenerateLines(10, "line%d: v")

	// The frame of the printer's container style adds rows above the first
	// line and below the last. Each offset shows the frame and line rows
	// that it covers, so scrolling reaches the whole frame and every line.
	tcs := map[string]struct {
		container lipgloss.Style
		edge      string
		top       int
		bottom    int
		height    int
		mode      yamlviewport.ViewMode
	}{
		"vertical padding": {
			container: lipgloss.NewStyle().Padding(1, 0),
			top:       1,
			bottom:    1,
			height:    5,
		},
		"top padding": {
			container: lipgloss.NewStyle().PaddingTop(2),
			top:       2,
			height:    5,
		},
		"border": {
			container: normalBorder(),
			edge:      "─",
			top:       1,
			bottom:    1,
			height:    5,
		},
		"border side by side": {
			container: normalBorder(),
			edge:      "─",
			top:       1,
			bottom:    1,
			height:    5,
			mode:      yamlviewport.ViewModeSideBySide,
		},
		"frame taller than height": {
			container: normalBorder().Padding(1, 1),
			edge:      "─",
			top:       2,
			bottom:    2,
			height:    2,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			const lines = 10

			m := testModel(framedPrinter(tc.container), 40, tc.height)
			m.SetViewMode(tc.mode)
			setUnchanged(&m, src)

			total := tc.top + lines + tc.bottom
			require.Equal(t, total, m.TotalRowCount())

			m.GotoBottom()
			require.Equal(t, total-tc.height, m.YOffset())

			for offset := range total - tc.height + 1 {
				m.SetYOffset(offset)

				// A top row in the frame reports the nearest line.
				assert.Equal(t, min(max(offset-tc.top, 0), lines-1), m.TopLine(), "offset %d", offset)

				rows := requireRows(t, m.View(), tc.height)

				for i, row := range rows {
					r := offset + i
					if r < tc.top || r >= tc.top+lines {
						assert.NotContains(t, row, "line", "offset %d, row %d", offset, i)

						// The border is the outermost row of the frame.
						// The rest of the frame is padding, which has no
						// edge glyph to show.
						if r == 0 || r == total-1 {
							assert.Contains(t, row, tc.edge, "offset %d, row %d", offset, i)
						}

						continue
					}

					assert.Contains(t, row, fmt.Sprintf("line%d:", r-tc.top), "offset %d, row %d", offset, i)
				}
			}
		})
	}
}

func TestViewport_ContainerFrameWidth(t *testing.T) {
	t.Parallel()

	// Three lines that wrap at the viewport width, the last ending in END.
	src := stringtest.LinesLF(
		"a: "+strings.Repeat("x", 30),
		"b: "+strings.Repeat("y", 30),
		"c: "+strings.Repeat("z", 30)+" END",
	)

	// The horizontal frame of the printer's container style takes columns
	// from the content area. So lines wrap to what is left, and every
	// rendered row fits the viewport width. A row wider than the viewport
	// wraps again in the final render and pushes the last line out of
	// reach.
	tcs := map[string]struct {
		container lipgloss.Style
		last      string
	}{
		"border": {
			container: normalBorder(),
			last:      "└",
		},
		"horizontal padding": {
			container: lipgloss.NewStyle().Padding(0, 2),
			last:      "END",
		},
		"margin": {
			container: lipgloss.NewStyle().MarginLeft(3),
			last:      "END",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			const (
				width  = 20
				height = 6
			)

			m := testModel(framedPrinter(tc.container), width, height)
			setRevision(&m, src)

			for offset := range m.TotalRowCount() - height + 1 {
				m.SetYOffset(offset)

				rows := requireRows(t, m.View(), height, "offset %d", offset)

				for i, row := range rows {
					assert.Equal(t, width, lipgloss.Width(row), "offset %d, row %d", offset, i)
				}
			}

			m.GotoBottom()

			assert.Contains(t, lastRow(m.View()), tc.last)
			assert.Contains(t, m.View(), "END")
		})
	}
}

func TestViewport_ContainerBoxKeepsItsColumns(t *testing.T) {
	t.Parallel()

	// The printer sizes the container's box to the widest row that it
	// renders. So a box of that width around a window of only short lines
	// ends before the right edge of the viewport. The viewport sets the
	// box to the content width instead, so its border sits in the first
	// and last column of every row at every offset.
	src := stringtest.LinesLF("a: 1", "b: 2", "c: 3", "long: "+strings.Repeat("x", 40), "d: 4", "e: 5")

	tcs := map[string]struct {
		mode yamlviewport.ViewMode
		wrap bool
	}{
		"wrap on":              {wrap: true},
		"wrap off":             {wrap: false},
		"side by side wrap on": {wrap: true, mode: yamlviewport.ViewModeSideBySide},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			const (
				width  = 24
				height = 3
			)

			m := testModel(framedPrinter(normalBorder()), width, height)
			m.SetViewMode(tc.mode)
			m.SetWordWrap(tc.wrap)
			setUnchanged(&m, src)

			for offset := range m.TotalRowCount() - height + 1 {
				m.SetYOffset(offset)

				requireFrame(t, &m, []int{0}, []int{width - 1})
			}
		})
	}
}

func TestViewport_SideBySideSeparatorStyle(t *testing.T) {
	t.Parallel()

	// The divider between the panes draws in kind.UISeparator, as the one
	// of printer.Printer.PrintSideBySide does, so a theme styles the two
	// alike.
	divider := lipgloss.NewStyle().Foreground(lipgloss.Color("#ff0000"))
	styles := style.New(lipgloss.NewStyle(), style.Set(kind.UISeparator, divider))

	tcs := map[string]struct {
		width int
	}{
		"even width": {width: 41},
		"odd width":  {width: 42},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter().With(printer.WithStyles(styles)), tc.width, 3)
			m.SetViewMode(yamlviewport.ViewModeSideBySide)
			setUnchanged(&m, stringtest.LinesLF("a: 1", "b: 2"))

			rows := strings.Split(m.View(), "\n")
			require.GreaterOrEqual(t, len(rows), 2)

			for _, row := range rows[:2] {
				assert.Contains(t, row, divider.Render(" │ "))
				assert.Equal(t, tc.width, ansi.StringWidth(row))
			}
		})
	}
}

func TestViewport_SideBySideAlignsRowsAbove(t *testing.T) {
	t.Parallel()

	// The second line of each revision changes. The pane with fewer rows
	// above the first content row of that line gets blank rows above its
	// own. So both content rows of the line sit on one screen row.
	note := func(text string, k kind.Kind) line.Annotation {
		return line.Annotation{Content: text, Kind: k, Placement: line.Above, Cols: position.NewSpan(3, 3)}
	}

	tcs := map[string]struct {
		before, after line.Annotations
		want          string
		wantHits      string
	}{
		"note above the right pane": {
			after: line.Annotations{note("a note", "")},
			want: stringtest.JoinLF(
				"   1  a: 1      │    1  a: 1",
				"                │          a note",
				"   2 -b: 2      │    2 +b: 20",
				"   3  c: 3      │    3  c: 3",
			),
			wantHits: stringtest.JoinLF(
				"......0000..............1111.....",
				".................................",
				"......0000..............11111....",
				"......0000..............1111.....",
				".................................",
			),
		},
		"more notes above the left pane": {
			before: line.Annotations{note("one", ""), note("two", kind.TextWarn)},
			after:  line.Annotations{note("a note", "")},
			want: stringtest.JoinLF(
				"   1  a: 1      │    1  a: 1",
				"         one    │",
				"         two    │          a note",
				"   2 -b: 2      │    2 +b: 20",
				"   3  c: 3      │    3  c: 3",
			),
			wantHits: stringtest.JoinLF(
				"......0000..............1111.....",
				".................................",
				".................................",
				"......0000..............11111....",
				"......0000..............1111.....",
			),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			before := niceyaml.NewSourceFromString(stringtest.LinesLF("a: 1", "b: 2", "c: 3")).View()
			after := niceyaml.NewSourceFromString(stringtest.LinesLF("a: 1", "b: 20", "c: 3")).View()

			before.AnnotateLine(1, tc.before...)
			after.AnnotateLine(1, tc.after...)

			m := testModel(testPrinterWithLineNumbers(), 33, 5)
			m.SetViewMode(yamlviewport.ViewModeSideBySide)
			m.SetRevisions(yamlviewport.NewRevision("v1", before), yamlviewport.NewRevision("v2", after))

			assert.Equal(t, tc.want, plainRows(&m))
			assert.Equal(t, tc.wantHits, hitMap(&m), screenMessage(&m))
			assert.Equal(t, strings.Count(tc.want, "\n")+1, m.TotalRowCount())

			// Reveal centers the content row of the line, which both panes
			// show on one screen row.
			short := m
			short.SetHeight(3)

			for revision := range 2 {
				require.True(t, short.Reveal(yamlviewport.Hit{Revision: revision, Position: position.New(1, 0)}))

				rows := strings.Split(ansi.Strip(short.View()), "\n")
				assert.Contains(t, rows[1], "2 -b: 2", "revision %d", revision)
				assert.Contains(t, rows[1], "2 +b: 20", "revision %d", revision)
			}
		})
	}
}

func TestViewport_SideBySideAlignsFirstRows(t *testing.T) {
	t.Parallel()

	// A transform on the key adds text before column 0. That text wraps
	// onto a row of its own, so two wrapped rows of the line start at
	// column 0. The annotation above column 0 of the left pane sits above
	// the second of them, below the first content row. The panes align on
	// the rows above the first content row of the line. They thus match
	// printer.Printer.RenderSideBySide, and the right pane does not get
	// any blank rows above the line.
	styles := style.New(lipgloss.NewStyle(), style.Set(kind.NameTag, bracketStyle("longprefix=", "")))
	p := testPrinterWithLineNumbers().With(printer.WithStyles(styles))

	before := niceyaml.NewSourceFromString(stringtest.LinesLF("a: 1")).View()
	after := niceyaml.NewSourceFromString(stringtest.LinesLF("a: 1")).View()

	before.AnnotateLine(0, line.Annotation{Content: "x", Placement: line.Above, Cols: position.NewSpan(0, 1)})

	m := testModel(p, 33, 3)
	m.SetViewMode(yamlviewport.ViewModeSideBySide)
	m.SetRevisions(yamlviewport.NewRevision("v1", before), yamlviewport.NewRevision("v2", after))

	want := stringtest.JoinLF(
		"   1  longprefi │    1  longprefi",
		"      x         │    -  x=a: 1",
		"   -  x=a: 1    │",
	)
	assert.Equal(t, want, plainRows(&m))

	// The printer renders the same rows side by side at the same width.
	wide := p.With(printer.WithWrapWidth(33))
	printed := wide.RenderSideBySide(before, after).String()
	assert.Equal(t, want, strings.TrimRight(stringtest.TrimLineEnds(ansi.Strip(printed)), "\n"))
}

func TestViewport_SideBySideFillerRowsKeepTheFrame(t *testing.T) {
	t.Parallel()

	// A line that wraps taller in one pane leaves the other pane short of
	// rows. A filler row of plain spaces leaves a gap in the border of
	// that pane. So every row of both panes must carry the border of the
	// printer's container.
	const (
		width  = 31 // Two panes of 14 columns either side of a 3-column separator.
		height = 4
		pane   = 14
	)

	before := niceyaml.NewSourceFromString(stringtest.LinesLF("a: 1", "b: short", "c: 3"))
	after := niceyaml.NewSourceFromString(stringtest.LinesLF("a: 1", "b: "+strings.Repeat("y", 60), "c: 3"))

	m := testModel(framedPrinter(normalBorder()), width, height)
	m.SetViewMode(yamlviewport.ViewModeSideBySide)
	m.SetRevisions(before, after)

	// The wrapped line takes more rows in the right pane than in the left.
	// So the left pane runs out of rows partway down the window.
	require.Greater(t, m.TotalRowCount(), before.View().Count()+2)

	for offset := range m.TotalRowCount() - height + 1 {
		m.SetYOffset(offset)

		requireFrame(t, &m, []int{0, width - pane}, []int{pane - 1, width - 1})
	}
}

func TestViewport_HorizontalScrollKeepsFrame(t *testing.T) {
	t.Parallel()

	// With wrap off, horizontal scrolling cuts the content columns of each
	// row and leaves the border of the printer's container in place,
	// corners included. The gutter is the first content column, so an
	// offset of 5 starts the row at the fifth column of the line.
	tcs := map[string]struct {
		mode    yamlviewport.ViewMode
		width   int
		wantTop string
		wantRow string
	}{
		"full": {
			mode:    yamlviewport.ViewModeFull,
			width:   24,
			wantTop: "┌" + strings.Repeat("─", 22) + "┐",
			wantRow: "│123456789abcdefghijklm│",
		},
		"side by side": {
			mode:    yamlviewport.ViewModeSideBySide,
			width:   30,
			wantTop: "┌───────────┐ │  ┌───────────┐",
			wantRow: "│123456789ab│ │  │123456789ab│",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(framedPrinter(normalBorder()), tc.width, 3)
			m.SetViewMode(tc.mode)
			m.SetWordWrap(false)
			setUnchanged(&m, "k: 0123456789abcdefghijklmnopqrstuvwxyz\n")

			m.SetXOffset(5)
			require.Equal(t, 5, m.XOffset())

			rows := requireRows(t, m.View(), 3)
			assert.Equal(t, tc.wantTop, rows[0])
			assert.Equal(t, tc.wantRow, rows[1])
			assert.Equal(t, strings.ReplaceAll(strings.ReplaceAll(tc.wantTop, "┌", "└"), "┐", "┘"), rows[2])
		})
	}
}

func TestViewport_HorizontalScrollKeepsFrameOfNarrowerPane(t *testing.T) {
	t.Parallel()

	// The offset runs to the widest row of either pane, so the window can
	// reach past the content of the narrower pane. Its right border keeps
	// its column, as the top and bottom borders do.
	m := testModel(framedPrinter(normalBorder()), 31, 3)
	m.SetViewMode(yamlviewport.ViewModeSideBySide)
	m.SetWordWrap(false)
	setRevision(&m, stringtest.LinesLF("a: 1", "b: s", "c: 3"))
	addRevision(&m, niceyaml.NewSourceFromString(stringtest.LinesLF("a: 1", "b: "+strings.Repeat("y", 50), "c: 3")))

	for _, offset := range []int{1, 10, 40} {
		m.SetXOffset(offset)
		require.Equal(t, offset, m.XOffset())

		framedRows(t, &m, 3)
	}
}

func TestViewport_HorizontalScrollKeepsFrameAtWideCluster(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		// The line that holds the cluster, below a line of plain text.
		line string
		// The start of the row of that line at each horizontal offset.
		wants map[int]string
	}{
		// A wide character that begins before the horizontal offset has
		// only its right cell inside the window. A cut that keeps the
		// whole character pushes the rest of the row one column right and
		// the right border out of the view. The window shows that cell as
		// a space in the style of the character, so the border keeps its
		// column. The gutter and "k: " take four columns, so an offset of
		// 5 falls inside the character.
		"wide rune": {
			line:  "k: 日" + strings.Repeat("b", 36),
			wants: map[int]string{5: "│ b"},
		},
		// A keycap takes two cells, where ansi.Cut counts one for its
		// ASCII base. A cut that counts one cell takes an extra cell at an
		// offset before the keycap, which pushes the right border out of
		// the view. It also shows a blank row at an offset past it. The
		// gutter and "k: ab" take six columns, so the keycap takes columns
		// 6 and 7.
		"keycap": {
			line: "k: ab1\ufe0f\u20e3" + strings.Repeat("b", 36),
			wants: map[int]string{
				0: "│ k: ab1\ufe0f\u20e3bbb",
				7: "│ bbb",
				8: "│bbb",
			},
		},
	}

	modes := map[string]struct {
		mode  yamlviewport.ViewMode
		width int
	}{
		"full": {
			mode:  yamlviewport.ViewModeFull,
			width: 20,
		},
		"side by side": {
			mode:  yamlviewport.ViewModeSideBySide,
			width: 41,
		},
	}

	for name, tc := range tcs {
		for modeName, mode := range modes {
			t.Run(name+"/"+modeName, func(t *testing.T) {
				t.Parallel()

				m := testModel(framedPrinter(normalBorder()), mode.width, 4)
				m.SetViewMode(mode.mode)
				m.SetWordWrap(false)
				setUnchanged(&m, stringtest.LinesLF("a: "+strings.Repeat("a", 34), tc.line))

				for offset, want := range tc.wants {
					m.SetXOffset(offset)
					require.Equal(t, offset, m.XOffset())

					rows := framedRows(t, &m, 4)
					assert.True(t, strings.HasPrefix(rows[2], want), "offset %d: %q", offset, rows[2])
				}
			})
		}
	}
}

func TestViewport_KeycapRowsFitWidth(t *testing.T) {
	t.Parallel()

	// With wrap off, a row of keycaps runs past the width. The view cuts
	// it to the width by the two cells that each keycap takes.
	keycaps := strings.Repeat("1\ufe0f\u20e3", 10)

	tcs := map[string]struct {
		mode  yamlviewport.ViewMode
		width int
	}{
		"full": {
			mode:  yamlviewport.ViewModeFull,
			width: 30,
		},
		"side by side": {
			mode:  yamlviewport.ViewModeSideBySide,
			width: 61,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(printer.New(), tc.width, 2)
			m.SetViewMode(tc.mode)
			m.SetWordWrap(false)
			setUnchanged(&m, stringtest.LinesLF("k: "+keycaps+"abcdefghij", "other: plain"))

			for i, row := range strings.Split(m.View(), "\n") {
				assert.Equal(t, tc.width, ansi.StringWidth(row), "row %d: %q", i, ansi.Strip(row))
			}
		})
	}
}

func TestViewport_SearchScrollsPastKeycap(t *testing.T) {
	t.Parallel()

	// The search scrolls the match into view past a keycap. A cut that
	// measures the keycap as one cell renders a blank row.
	m := testModel(printer.New(), 40, 2)
	m.SetWordWrap(false)
	setRevision(&m, stringtest.LinesLF(
		"step: 1\ufe0f\u20e3 "+strings.Repeat("x", 60)+" needle",
		"other: plain",
	))

	m.SetSearchTerm("needle")
	require.Positive(t, m.XOffset())

	assert.Contains(t, ansi.Strip(m.View()), "needle")
}

func TestViewport_SideBySideWithoutPaneColumns(t *testing.T) {
	t.Parallel()

	// The separator takes three columns, so a width of 3 or 4 does not
	// leave a column for the panes. The view fills its height with blank
	// rows, and the counts of what is on screen agree with it.
	tcs := map[string]struct {
		width int
	}{
		"width 3": {width: 3},
		"width 4": {width: 4},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			const height = 5

			m := testModel(testPrinter(), tc.width, height)
			addRevisions(&m, threeYAML, threeChangedYAML)
			m.SetViewMode(yamlviewport.ViewModeSideBySide)

			rows := strings.Split(m.View(), "\n")
			require.Len(t, rows, height)

			for i, row := range rows {
				assert.Equal(t, strings.Repeat(" ", tc.width), ansi.Strip(row), "row %d", i)
			}

			assert.Equal(t, 0, m.VisibleLineCount())
			assert.Equal(t, 0, m.VisibleRowCount())
		})
	}
}

func TestViewport_DiffOfRevisionsOverPartOfTheSource(t *testing.T) {
	t.Parallel()

	// A diff compares the lines that each revision holds, as the other
	// view modes render them. So a change outside the held lines does not
	// show.
	slice := func(lines ...string) yamlviewport.Revision {
		source := niceyaml.NewSourceFromString(stringtest.LinesLF(lines...))

		return yamlviewport.NewRevision("part", source.View().Slice(position.NewSpan(1, 4)))
	}

	m := testModel(testPrinter(), 80, 10)
	m.SetRevisions(slice("a: 1", "b: 2", "c: 3", "d: 4", "e: 5"))
	addRevision(&m, slice("a: 9", "b: 2", "c: 3", "d: 4", "e: 9"))

	require.True(t, m.ShowingDiff())

	assert.Equal(t, diff.Stats{}, m.DiffStats())
	assert.Equal(t, 3, m.TotalLineCount())
	assert.NotContains(t, m.View(), "a: 9")
	assert.NotContains(t, m.View(), "e: 5")

	// A change inside the held lines shows as it does for a whole source.
	addRevision(&m, slice("a: 9", "b: 2", "c: 8", "d: 4", "e: 9"))

	assert.Equal(t, diff.Stats{Added: 1, Removed: 1}, m.DiffStats())
	assert.Contains(t, m.View(), "c: 8")
	assert.Contains(t, m.View(), "c: 3")
}

func TestViewport_DiffBaseIndex(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		mode yamlviewport.DiffMode
		show int
		want int
	}{
		"adjacent compares with the revision before": {
			mode: yamlviewport.DiffModeAdjacent,
			show: 2,
			want: 1,
		},
		"origin compares with the first revision": {
			mode: yamlviewport.DiffModeOrigin,
			show: 2,
			want: 0,
		},
		"first revision shows no diff": {
			mode: yamlviewport.DiffModeAdjacent,
			show: 0,
			want: -1,
		},
		"diff turned off": {
			mode: yamlviewport.DiffModeNone,
			show: 2,
			want: -1,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 40, 10)
			addRevisions(&m, "a: 1\n", "a: 2\n", "a: 3\n")
			m.SetDiffMode(tc.mode)
			m.GotoRevision(tc.show)

			assert.Equal(t, tc.want, m.DiffBaseIndex())
		})
	}

	t.Run("without revisions", func(t *testing.T) {
		t.Parallel()

		m := testModel(testPrinter(), 40, 10)

		assert.Equal(t, -1, m.DiffBaseIndex())
	})
}

func TestViewport_DiffResult(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		mode      yamlviewport.DiffMode
		viewMode  yamlviewport.ViewMode
		show      int
		wantStats diff.Stats
		wantOK    bool
	}{
		"adjacent": {
			mode:      yamlviewport.DiffModeAdjacent,
			show:      2,
			wantStats: diff.Stats{Added: 1, Removed: 1},
			wantOK:    true,
		},
		"origin": {
			mode:      yamlviewport.DiffModeOrigin,
			show:      2,
			wantStats: diff.Stats{Added: 2, Removed: 2},
			wantOK:    true,
		},
		"hunks": {
			mode:      yamlviewport.DiffModeOrigin,
			viewMode:  yamlviewport.ViewModeHunks,
			show:      2,
			wantStats: diff.Stats{Added: 2, Removed: 2},
			wantOK:    true,
		},
		"first revision": {
			mode: yamlviewport.DiffModeAdjacent,
			show: 0,
		},
		"diff turned off": {
			mode: yamlviewport.DiffModeNone,
			show: 2,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 40, 10)
			addRevisions(&m,
				stringtest.LinesLF("a: 1", "b: 2", "c: 3"),
				stringtest.LinesLF("a: 1", "b: 20", "c: 3"),
				stringtest.LinesLF("a: 1", "b: 20", "c: 30"),
			)
			m.SetDiffMode(tc.mode)
			m.SetViewMode(tc.viewMode)
			m.GotoRevision(tc.show)

			res, ok := m.DiffResult()
			require.Equal(t, tc.wantOK, ok)

			if !tc.wantOK {
				assert.Nil(t, res)

				return
			}

			require.NotNil(t, res)
			assert.Equal(t, tc.wantStats, res.Stats())
			assert.Equal(t, m.DiffStats(), res.Stats())

			again, ok := m.DiffResult()
			require.True(t, ok)
			assert.Same(t, res, again)

			// Each origin of the diff names a line of one of the two
			// revisions on display. Reveal takes the line of a change as a
			// Hit.
			unified := res.Unified()
			changes := 0

			for row := range unified.All() {
				origin, ok := res.UnifiedOrigin(row)
				require.True(t, ok, "row %d", row)

				rev := m.RevisionIndex()
				if origin.Side == diff.Before {
					rev = m.DiffBaseIndex()
				}

				r, ok := m.Revision(rev)
				require.True(t, ok)
				assert.Equal(t, unified.Line(row).Content(), r.View().Line(origin.Index).Content(), "row %d", row)

				if unified.Flag(row) == line.FlagDefault {
					continue
				}

				changes++

				hit := yamlviewport.Hit{Revision: rev, Position: position.New(origin.Index, 0)}
				assert.True(t, m.Reveal(hit), "row %d", row)
			}

			assert.Equal(t, tc.wantStats.Added+tc.wantStats.Removed, changes)
		})
	}
}

func TestViewport_DiffResultFollowsHistory(t *testing.T) {
	t.Parallel()

	m := testModel(testPrinter(), 40, 10)
	addRevisions(&m, "a: 1\n", "a: 2\n")

	res, ok := m.DiffResult()
	require.True(t, ok)

	// A swap of a revision of the diff drops the diff, and the viewport
	// computes and renders a new one.
	require.True(t, m.ReplaceRevision(1, niceyaml.NewSourceFromString("a: 2\nb: 3\n")))

	swapped, ok := m.DiffResult()
	require.True(t, ok)
	assert.NotSame(t, res, swapped)
	assert.Equal(t, diff.Stats{Added: 2, Removed: 1}, swapped.Stats())
	assert.Equal(t, m.DiffStats(), swapped.Stats())
}

// paddingDiffer returns a [*diff.Differ] that compares lines without the
// spaces between their tokens.
func paddingDiffer() *diff.Differ {
	return diff.New(diff.WithLineKey(func(l *line.Line) string {
		return strings.Join(strings.Fields(l.Content()), " ")
	}))
}

func TestViewport_WithDiffer(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		opts       []yamlviewport.Option
		want       diff.Stats
		showPadded bool
	}{
		"default": {
			want:       diff.Stats{Added: 2, Removed: 2},
			showPadded: true,
		},
		"nil selects the default": {
			opts:       []yamlviewport.Option{yamlviewport.WithDiffer(nil)},
			want:       diff.Stats{Added: 2, Removed: 2},
			showPadded: true,
		},
		"custom differ": {
			opts:       []yamlviewport.Option{yamlviewport.WithDiffer(paddingDiffer())},
			want:       diff.Stats{Added: 1, Removed: 1},
			showPadded: false,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 40, 10, tc.opts...)
			addRevisions(&m, paddedBefore, paddedAfter)

			require.True(t, m.ShowingDiff())
			assert.Equal(t, tc.want, m.DiffStats())

			res, ok := m.DiffResult()
			require.True(t, ok)
			assert.Equal(t, tc.want, res.Stats())

			// The unified diff and its hunks show the padded line of the
			// before revision only as a removed line.
			for _, mode := range []yamlviewport.ViewMode{yamlviewport.ViewModeFull, yamlviewport.ViewModeHunks} {
				m.SetViewMode(mode)
				assert.Equal(t, tc.showPadded, strings.Contains(m.View(), "b:   2"), "view mode %s", mode)
			}
		})
	}
}

func TestViewport_SetDiffer(t *testing.T) {
	t.Parallel()

	// SetDiffer drops the cached diff, so the diff that shows next uses
	// the new differ, whether the diff showed at the call or not.
	tcs := map[string]struct {
		hide func(m *yamlviewport.Model)
		show func(m *yamlviewport.Model)
	}{
		"while the diff shows": {
			hide: func(*yamlviewport.Model) {},
			show: func(*yamlviewport.Model) {},
		},
		"while the diff is off": {
			hide: func(m *yamlviewport.Model) { m.SetDiffMode(yamlviewport.DiffModeNone) },
			show: func(m *yamlviewport.Model) { m.SetDiffMode(yamlviewport.DiffModeAdjacent) },
		},
		"at the first revision": {
			hide: func(m *yamlviewport.Model) { m.GotoRevision(0) },
			show: func(m *yamlviewport.Model) { m.GotoRevision(1) },
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 40, 10)
			addRevisions(&m, paddedBefore, paddedAfter)
			require.Equal(t, diff.Stats{Added: 2, Removed: 2}, m.DiffStats())

			d := paddingDiffer()

			tc.hide(&m)
			m.SetDiffer(d)
			tc.show(&m)

			want := testModel(testPrinter(), 40, 10, yamlviewport.WithDiffer(d))
			addRevisions(&want, paddedBefore, paddedAfter)

			assert.Equal(t, diff.Stats{Added: 1, Removed: 1}, m.DiffStats())
			assert.Equal(t, want.View(), m.View())

			// A nil differ selects the default again.
			tc.hide(&m)
			m.SetDiffer(nil)
			tc.show(&m)

			assert.Equal(t, diff.Stats{Added: 2, Removed: 2}, m.DiffStats())
			assert.Contains(t, m.View(), "b:   2")
		})
	}
}

func TestViewport_SetDifferScrolls(t *testing.T) {
	t.Parallel()

	var lines []string

	for i := range 20 {
		lines = append(lines, fmt.Sprintf("k%d: %d", i, i))
	}

	before := stringtest.LinesLF(append(slices.Clone(lines), "b:   2", "c: 3")...)
	after := stringtest.LinesLF(append(slices.Clone(lines), "b: 2", "c: 30")...)
	d := paddingDiffer()

	m := testModel(testPrinter(), 40, 5)
	addRevisions(&m, before, after)
	m.SetYOffset(3)

	// Another differ changes the content, so the view returns to the top.
	m.SetDiffer(d)
	assert.Equal(t, 0, m.YOffset())
	assert.Equal(t, diff.Stats{Added: 1, Removed: 1}, m.DiffStats())

	// The differ already set leaves the view in place.
	m.SetYOffset(3)
	m.SetDiffer(d)
	assert.Equal(t, 3, m.YOffset())

	// Without a diff on display, SetDiffer does not move the view. The
	// diff that shows next uses the new differ.
	m.SetDiffMode(yamlviewport.DiffModeNone)
	m.SetYOffset(3)
	m.SetDiffer(nil)
	assert.Equal(t, 3, m.YOffset())

	m.SetDiffMode(yamlviewport.DiffModeAdjacent)
	assert.Equal(t, diff.Stats{Added: 2, Removed: 2}, m.DiffStats())
}

func TestViewport_ZeroValueSetDiffer(t *testing.T) {
	t.Parallel()

	// A Model not created with New does not have a differ, so it diffs
	// with the default until SetDiffer sets one.
	var m yamlviewport.Model

	m.SetRevisions(niceyaml.NewSourceFromString(paddedBefore), niceyaml.NewSourceFromString(paddedAfter))
	require.True(t, m.ShowingDiff())
	assert.Equal(t, diff.Stats{Added: 2, Removed: 2}, m.DiffStats())

	m.SetDiffer(paddingDiffer())
	assert.Equal(t, diff.Stats{Added: 1, Removed: 1}, m.DiffStats())

	m.SetDiffer(nil)
	assert.Equal(t, diff.Stats{Added: 2, Removed: 2}, m.DiffStats())
}

// errAlgorithm is an [lcs.Algorithm] that returns its err for every pair
// of inputs.
type errAlgorithm struct {
	err error
}

func (a errAlgorithm) Diff(context.Context, []string, []string) ([]lcs.Op, error) {
	return nil, a.err
}

func TestViewport_DifferError(t *testing.T) {
	t.Parallel()

	// The viewport panics when its differ returns an error, whether the
	// differ came from WithDiffer or from SetDiffer while a diff shows.
	errDiffer := diff.New(diff.WithAlgorithm(errAlgorithm{err: errors.New("boom")}))

	tcs := map[string]struct {
		opts []yamlviewport.Option
		run  func(m *yamlviewport.Model)
	}{
		"WithDiffer": {
			opts: []yamlviewport.Option{yamlviewport.WithDiffer(errDiffer)},
			run: func(m *yamlviewport.Model) {
				addRevisions(m, paddedBefore, paddedAfter)
			},
		},
		"SetDiffer while a diff shows": {
			run: func(m *yamlviewport.Model) {
				addRevisions(m, paddedBefore, paddedAfter)
				m.SetDiffer(errDiffer)
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 40, 10, tc.opts...)

			assert.PanicsWithValue(t, "yamlviewport: diff: boom", func() { tc.run(&m) })
		})
	}
}

func TestViewport_ViewFitsHeight(t *testing.T) {
	t.Parallel()

	border := normalBorder()

	// A view with a positive height is as tall and as wide as the set
	// size. When the frame of the container style or a zero width does not
	// leave room for the content, the view renders blank rows. A height of
	// 0 or less renders nothing at all.
	tcs := map[string]struct {
		style     lipgloss.Style
		width     int
		height    int
		wantRows  int
		wantBlank bool
	}{
		"negative height":                   {width: 20, height: -1},
		"zero height":                       {width: 20, height: 0},
		"zero width and height":             {width: 0, height: 0},
		"one row":                           {width: 20, height: 1, wantRows: 1},
		"zero width":                        {width: 0, height: 3, wantRows: 3, wantBlank: true},
		"border with no room":               {style: border, width: 20, height: 2, wantRows: 2, wantBlank: true},
		"border smaller than its own frame": {style: border, width: 20, height: 1, wantRows: 1, wantBlank: true},
		"border with no columns":            {style: border, width: 2, height: 4, wantRows: 4, wantBlank: true},
		"border with one row":               {style: border, width: 20, height: 3, wantRows: 3},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), tc.width, tc.height, yamlviewport.WithContainerStyle(tc.style))
			setRevision(&m, threeYAML)

			view := m.View()
			if tc.wantRows == 0 {
				assert.Empty(t, view)

				return
			}

			rows := strings.Split(view, "\n")
			require.Len(t, rows, tc.wantRows)

			for i, row := range rows {
				assert.Equal(t, tc.width, ansi.StringWidth(row), "row %d", i)

				if tc.wantBlank {
					assert.Empty(t, strings.TrimSpace(ansi.Strip(row)), "row %d", i)
				}
			}

			if tc.wantBlank {
				assert.Equal(t, 0, m.VisibleLineCount())
				assert.Equal(t, 0, m.VisibleRowCount())
			}
		})
	}
}

func TestViewport_ContainerStyleSizeIgnored(t *testing.T) {
	t.Parallel()

	box := normalBorder().Margin(1, 2)

	// The viewport owns the size and the alignment of its container. A
	// style that sets them, or rewrites the rows that it wraps, renders
	// the same view as its frame alone. So each content row maps to one
	// row of the view, and a page moves by the rows on screen.
	tcs := map[string]struct {
		style lipgloss.Style
	}{
		"fixed size":   {style: box.Width(30).Height(8)},
		"max size":     {style: box.MaxWidth(12).MaxHeight(6)},
		"align":        {style: box.Align(lipgloss.Right, lipgloss.Bottom)},
		"wide width":   {style: box.Width(80).Align(lipgloss.Center)},
		"inline":       {style: box.Inline(true)},
		"transform":    {style: box.Transform(strings.ToUpper)},
		"string":       {style: box.SetString("prefix")},
		"all of these": {style: box.Width(5).Height(3).MaxWidth(4).MaxHeight(2).Align(lipgloss.Center).Inline(true)},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			content := yamltest.GenerateLines(50, "k%d: v")

			want := testModel(testPrinter(), 40, 12, yamlviewport.WithContainerStyle(box))
			setRevision(&want, content)

			// The option and the setter drop the same properties.
			for _, m := range []yamlviewport.Model{
				testModel(testPrinter(), 40, 12, yamlviewport.WithContainerStyle(tc.style)),
				func() yamlviewport.Model {
					m := testModel(testPrinter(), 40, 12)
					m.SetContainerStyle(tc.style)

					return m
				}(),
			} {
				setRevision(&m, content)

				assert.Equal(t, box.Render("a\nbb"), m.ContainerStyle().Render("a\nbb"))
				assert.Equal(t, want.View(), m.View())
				assert.Equal(t, 40, lipgloss.Width(m.View()))
				assert.Equal(t, 12, lipgloss.Height(m.View()))
				assert.Equal(t, 8, m.VisibleRowCount())

				m.PageDown()
				assert.Equal(t, 8, m.YOffset())
				assert.Equal(t, want.TotalRowCount(), m.TotalRowCount())
			}
		})
	}
}

func TestViewport_PrinterContainerSizeIgnored(t *testing.T) {
	t.Parallel()

	// The viewport sizes the printer's container to the content area. A
	// fixed size on that container wraps, pads, or cuts the rows after the
	// viewport counted them. So the viewport drops it, and a scroll to the
	// bottom shows the last row.
	tcs := map[string]struct {
		container lipgloss.Style
		line      string
		lines     int
		width     int
		height    int
		wantTotal int
		wantLast  string
	}{
		"width": {
			container: lipgloss.NewStyle().Width(30),
			line:      "k%d: aaaa bbbb cccc dddd eeee ffff gggg hhhh",
			lines:     20,
			width:     50,
			height:    6,
			wantTotal: 20,
			wantLast:  "k19:",
		},
		"max width": {
			container: lipgloss.NewStyle().MaxWidth(30),
			line:      "k%d: aaaa bbbb cccc dddd eeee ffff gggg hhhh",
			lines:     20,
			width:     50,
			height:    6,
			wantTotal: 20,
			wantLast:  "hhhh",
		},
		"height": {
			container: normalBorder().Height(8),
			line:      "k%d: v",
			lines:     10,
			width:     20,
			height:    4,
			wantTotal: 12,
			wantLast:  "└",
		},
		"max height": {
			container: normalBorder().MaxHeight(4),
			line:      "k%d: v",
			lines:     10,
			width:     20,
			height:    4,
			wantTotal: 12,
			wantLast:  "└",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(framedPrinter(tc.container), tc.width, tc.height)
			m.SetWordWrap(true)
			setRevision(&m, yamltest.GenerateLines(tc.lines, tc.line))

			assert.Equal(t, tc.wantTotal, m.TotalRowCount())

			m.GotoBottom()

			rows := requireRows(t, m.View(), tc.height)
			assert.Contains(t, rows[len(rows)-1], tc.wantLast)
		})
	}
}

func TestViewport_ViewFillsContentArea(t *testing.T) {
	t.Parallel()

	// Every view fills the content area, whether it shows zero lines,
	// fewer lines than the height, or more.
	var long strings.Builder

	for i := range 20 {
		fmt.Fprintf(&long, "k%d: %s\n", i, strings.Repeat("word ", i))
	}

	tcs := map[string]struct {
		yaml string
		mode yamlviewport.ViewMode
		// Shows a diff of yaml with itself, so side-by-side mode draws two
		// panes.
		diff bool
	}{
		"empty":                    {},
		"fewer lines than height":  {yaml: "a: 1\n"},
		"more lines than height":   {yaml: long.String()},
		"side by side empty":       {mode: yamlviewport.ViewModeSideBySide, diff: true},
		"side by side fewer lines": {yaml: "a: 1\n", mode: yamlviewport.ViewModeSideBySide, diff: true},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			const width, height = 40, 6

			m := testModel(testPrinterWithColors(), width, height)
			m.SetViewMode(tc.mode)

			switch {
			case tc.diff:
				setUnchanged(&m, tc.yaml)
				require.True(t, m.ShowingDiff())

			case tc.yaml != "":
				setRevision(&m, tc.yaml)
			}

			rows := requireRows(t, m.View(), height)

			for i, row := range rows {
				assert.Equal(t, width, lipgloss.Width(row), "row %d", i)
			}
		})
	}
}

func TestViewport_ViewFitsWidth(t *testing.T) {
	t.Parallel()

	// A gutter keeps a rendered row at its own width plus a content
	// column, however narrow the wrap width is. So a viewport of a few
	// columns gets rows wider than it asked for. The view clips them to
	// its width.
	tcs := map[string]struct {
		printer *printer.Printer
		mode    yamlviewport.ViewMode
	}{
		"diff gutter":  {printer: testPrinter()},
		"line numbers": {printer: testPrinterWithLineNumbers()},
		"side by side": {printer: testPrinter(), mode: yamlviewport.ViewModeSideBySide},
		"hunks":        {printer: testPrinter(), mode: yamlviewport.ViewModeHunks},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			const height = 3

			for width := 1; width <= 12; width++ {
				m := testModel(tc.printer, width, height)
				m.SetViewMode(tc.mode)
				addRevisions(
					&m,
					stringtest.LinesLF("name: original", "count: 10"),
					stringtest.LinesLF("name: modified", "count: 20"),
				)

				view := m.View()
				if view == "" {
					continue
				}

				for i, row := range strings.Split(view, "\n") {
					assert.LessOrEqual(t, lipgloss.Width(row), width, "width %d, row %d", width, i)
				}
			}
		})
	}
}

func TestViewport_Search(t *testing.T) {
	t.Parallel()

	yaml := stringtest.Input(`
		item1: first
		item2: second
		other: third
		item3: fourth
	`)

	lines := niceyaml.NewSourceFromString(yaml)

	tcs := map[string]struct {
		test       func(t *testing.T, m *yamlviewport.Model)
		searchTerm string
	}{
		"SetSearchTerm": {
			searchTerm: "item",
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				assert.Equal(t, 3, m.SearchCount())
				assert.Equal(t, 0, m.SearchIndex())
				assert.Equal(t, "item", m.SearchTerm())
			},
		},
		"SearchNext": {
			searchTerm: "item",
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				m.SearchNext()
				assert.Equal(t, 1, m.SearchIndex())

				m.SearchNext()
				assert.Equal(t, 2, m.SearchIndex())

				// Wraps around.
				m.SearchNext()
				assert.Equal(t, 0, m.SearchIndex())
			},
		},
		"SearchPrevious": {
			searchTerm: "item",
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				// Wraps around from 0 to last.
				m.SearchPrevious()
				assert.Equal(t, 2, m.SearchIndex())

				m.SearchPrevious()
				assert.Equal(t, 1, m.SearchIndex())
			},
		},
		"ClearSearch": {
			searchTerm: "item",
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				m.ClearSearch()
				assert.Equal(t, 0, m.SearchCount())
				assert.Equal(t, -1, m.SearchIndex())
				assert.Empty(t, m.SearchTerm())
			},
		},
		"SetSearchTerm/Empty": {
			searchTerm: "item",
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				assert.Positive(t, m.SearchCount())

				// An empty term clears the search.
				m.SetSearchTerm("")
				assert.Empty(t, m.SearchTerm())
				assert.Equal(t, 0, m.SearchCount())
			},
		},
		"NoMatches": {
			searchTerm: "nonexistent",
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				assert.Equal(t, 0, m.SearchCount())
				assert.Equal(t, -1, m.SearchIndex())

				// Without matches, SearchNext does nothing.
				m.SearchNext()
				assert.Equal(t, -1, m.SearchIndex())
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 80, 24)
			m.SetRevisions(lines)
			m.SetSearchTerm(tc.searchTerm)

			tc.test(t, &m)
		})
	}
}

func TestViewport_Revisions(t *testing.T) {
	t.Parallel()

	rev1 := stringtest.Input(`
		name: original
		value: 10
	`)

	rev2 := stringtest.Input(`
		name: modified
		value: 20
	`)

	rev3 := stringtest.Input(`
		name: final
		value: 30
		new: added
	`)

	revs := []string{rev1, rev2, rev3}

	same := stringtest.Input(`
		name: same
		value: 10
	`)

	different := stringtest.Input(`
		name: different
		value: 20
	`)

	// The first two revisions hold identical content.
	dupes := []string{same, same, different}

	// The rev closure returns revision n under the name that
	// addRevisions gives it.
	rev := func(n int) *niceyaml.Source {
		return niceyaml.NewSourceFromString(revs[n-1], niceyaml.WithName(fmt.Sprintf("v%d", n)))
	}

	tcs := map[string]struct {
		setup func(m *yamlviewport.Model)
		test  func(t *testing.T, m *yamlviewport.Model)
		// The documents that the model holds a revision of before setup
		// runs.
		docs []string
	}{
		"Empty": {
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				// Without revisions, both checks return true.
				assert.True(t, m.AtFirstRevision())
				assert.True(t, m.AtLatestRevision())
				assert.Empty(t, m.RevisionNames())

				// Clearing an empty history leaves it empty.
				m.ClearRevisions()
				assert.Equal(t, 0, m.RevisionCount())
				assert.Equal(t, 0, m.RevisionIndex())
				assert.False(t, m.ShowingDiff())
				assert.Empty(t, m.RevisionName())
			},
		},
		"AtFirstRevision/Multiple": {
			docs: revs[:2],
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				// At the latest revision, not at the first.
				assert.False(t, m.AtFirstRevision())
				assert.True(t, m.AtLatestRevision())

				m.GotoRevision(0)
				assert.True(t, m.AtFirstRevision())
				assert.False(t, m.AtLatestRevision())
			},
		},
		"SetRevisions/Single": {
			docs: revs[:1],
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				assert.Equal(t, 1, m.RevisionCount())
				assert.Equal(t, 0, m.RevisionIndex()) // At the only revision.
				assert.True(t, m.AtLatestRevision())
				assert.False(t, m.ShowingDiff()) // Only one revision, no diff possible.
				assert.Equal(t, "v1", m.RevisionName())
				assert.Equal(t, []string{"v1"}, m.RevisionNames())
			},
		},
		"SetRevisions/Multiple": {
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				require.True(t, m.SetRevisions(rev(1), rev(2), rev(3)))

				assert.Equal(t, 3, m.RevisionCount())
				assert.Equal(t, 2, m.RevisionIndex()) // At latest (0-indexed).
				assert.True(t, m.AtLatestRevision())
				assert.True(t, m.ShowingDiff()) // At index > 0 with default diffMode.
				assert.Equal(t, "v3", m.RevisionName())
				assert.Equal(t, []string{"v1", "v2", "v3"}, m.RevisionNames())
				assert.Positive(t, m.TotalLineCount())
			},
		},
		"SetRevisions/ReplacesHistory": {
			docs: revs[:3],
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				m.GotoRevision(0)
				require.True(t, m.SetRevisions(rev(2), rev(3)))

				assert.Equal(t, []string{"v2", "v3"}, m.RevisionNames())
				assert.Equal(t, 1, m.RevisionIndex())
				assert.Equal(t, diff.Stats{Added: 3, Removed: 2}, m.DiffStats())
			},
		},
		"SetRevisions/KeepsItsOwnSlice": {
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				// The caller can reuse the slice that it passed.
				rs := []yamlviewport.Revision{rev(1), rev(2)}
				require.True(t, m.SetRevisions(rs...))

				rs[0] = rev(3)

				assert.Equal(t, []string{"v1", "v2"}, m.RevisionNames())
			},
		},
		"SetRevisions/RejectsNil": {
			docs: revs[:2],
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				m.GotoRevision(0)

				// A nil entry shifts every index after it, so SetRevisions
				// refuses the call and keeps the history.
				assert.False(t, m.SetRevisions(nil, rev(3)))
				assert.False(t, m.SetRevisions(rev(3), (*niceyaml.Source)(nil)))

				assert.Equal(t, []string{"v1", "v2"}, m.RevisionNames())
				assert.Equal(t, 0, m.RevisionIndex())
			},
		},
		"SetRevisions/Empty": {
			docs: revs[:2],
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				require.True(t, m.SetRevisions())

				assert.Equal(t, 0, m.RevisionCount())
				assert.Equal(t, 0, m.RevisionIndex())
				assert.Empty(t, m.RevisionNames())
				assert.Equal(t, 0, m.TotalLineCount())
			},
		},
		"AppendRevision/ShowsTheFirst": {
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				require.True(t, m.AppendRevision(rev(1)))

				assert.Equal(t, 1, m.RevisionCount())
				assert.Equal(t, "v1", m.RevisionName())
				assert.Equal(t, 2, m.TotalLineCount())
				assert.Contains(t, m.View(), "name: original")
			},
		},
		"AppendRevision/StaysOnTheRevisionOnDisplay": {
			docs: revs[:2],
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				for _, index := range []int{1, 0} {
					m.GotoRevision(index)

					view := m.View()
					count := m.RevisionCount()

					require.True(t, m.AppendRevision(rev(3)))

					assert.Equal(t, count+1, m.RevisionCount())
					assert.Equal(t, index, m.RevisionIndex())
					assert.False(t, m.AtLatestRevision())
					assert.Equal(t, view, m.View())
				}

				// The parent moves to the revision when it follows the
				// latest one.
				m.GotoRevision(m.RevisionCount() - 1)
				assert.Equal(t, "v3", m.RevisionName())
				assert.Contains(t, m.View(), "new: added")
			},
		},
		"AppendRevision/RejectsNil": {
			docs: revs[:1],
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				assert.False(t, m.AppendRevision(nil))
				assert.False(t, m.AppendRevision((*niceyaml.Source)(nil)))
				assert.Equal(t, 1, m.RevisionCount())
			},
		},
		"ReplaceRevision/Reports": {
			docs: revs[:2],
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				assert.False(t, m.ReplaceRevision(-1, rev(3)))
				assert.False(t, m.ReplaceRevision(2, rev(3)))
				assert.False(t, m.ReplaceRevision(0, nil))
				assert.False(t, m.ReplaceRevision(0, (*niceyaml.Source)(nil)))
				assert.Equal(t, []string{"v1", "v2"}, m.RevisionNames())

				assert.True(t, m.ReplaceRevision(0, rev(3)))
				assert.Equal(t, []string{"v3", "v2"}, m.RevisionNames())
				assert.Equal(t, 1, m.RevisionIndex())
			},
		},
		"Revision": {
			docs: revs[:2],
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				r := rev(3)
				require.True(t, m.ReplaceRevision(1, r))

				got, ok := m.Revision(1)
				require.True(t, ok)
				assert.Same(t, r, got)

				for _, i := range []int{-1, 2} {
					got, ok := m.Revision(i)
					assert.False(t, ok, "index %d", i)
					assert.Nil(t, got, "index %d", i)
				}
			},
		},
		"ClearRevisions": {
			docs: revs[:2],
			setup: func(m *yamlviewport.Model) {
				m.ClearRevisions()
			},
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				assert.Equal(t, 0, m.RevisionCount())
				assert.Equal(t, 0, m.RevisionIndex())
				assert.Empty(t, m.RevisionName())
			},
		},
		"GotoRevision/EachIndex": {
			docs: revs[:3],
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				// Index 2 is the latest, so the view shows a diff in the
				// default mode.
				assert.True(t, m.ShowingDiff())
				assert.Equal(t, "v3", m.RevisionName())

				m.GotoRevision(0)
				assert.Equal(t, 0, m.RevisionIndex())
				assert.True(t, m.AtFirstRevision())
				assert.False(t, m.ShowingDiff()) // First revision, no diff.
				assert.Equal(t, "v1", m.RevisionName())

				m.GotoRevision(1)
				assert.Equal(t, 1, m.RevisionIndex())
				assert.True(t, m.ShowingDiff()) // Between 0 and 1.
				assert.Equal(t, "v2", m.RevisionName())

				m.GotoRevision(2)
				assert.True(t, m.ShowingDiff()) // Between 1 and 2.
				assert.Equal(t, "v3", m.RevisionName())
			},
		},
		"GotoRevision/Clamped": {
			docs: revs[:2],
			setup: func(m *yamlviewport.Model) {
				m.GotoRevision(100) // Should clamp to max (N-1).
			},
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				assert.Equal(t, 1, m.RevisionIndex()) // Clamped to last index (0-indexed).
				assert.True(t, m.AtLatestRevision())
				assert.Equal(t, "v2", m.RevisionName())
			},
		},
		"NextRevision": {
			docs: revs[:3],
			setup: func(m *yamlviewport.Model) {
				m.GotoRevision(0)
			},
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				assert.Equal(t, "v1", m.RevisionName())
				m.NextRevision()
				assert.Equal(t, 1, m.RevisionIndex())
				assert.True(t, m.ShowingDiff())
				assert.Equal(t, "v2", m.RevisionName())
			},
		},
		"NextRevision/AtLatest": {
			docs: revs[:2], // Already at latest (index 1).
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				m.NextRevision()
				assert.Equal(t, 1, m.RevisionIndex()) // Should not change.
				assert.Equal(t, "v2", m.RevisionName())
			},
		},
		"PreviousRevision": {
			docs: revs[:3],
			setup: func(m *yamlviewport.Model) {
				m.GotoRevision(2)
			},
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				assert.Equal(t, "v3", m.RevisionName())
				m.PreviousRevision()
				assert.Equal(t, 1, m.RevisionIndex())
				assert.Equal(t, "v2", m.RevisionName())
			},
		},
		"PreviousRevision/AtFirst": {
			docs: revs[:2],
			setup: func(m *yamlviewport.Model) {
				m.GotoRevision(0)
			},
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				m.PreviousRevision()
				assert.Equal(t, 0, m.RevisionIndex()) // Should not change.
				assert.Equal(t, "v1", m.RevisionName())
			},
		},
		"SetRevisions/One": {
			setup: func(m *yamlviewport.Model) {
				setRevision(m, rev1)
			},
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				assert.Equal(t, 2, m.TotalLineCount())
				assert.Equal(t, 1, m.RevisionCount())
				assert.False(t, m.ShowingDiff())
			},
		},
		"SetRevisions/ReplacesRevisionsWithOne": {
			docs: revs[:2],
			setup: func(m *yamlviewport.Model) {
				setRevision(m, rev3) // The revision takes the Source's name.
			},
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				assert.Equal(t, 1, m.RevisionCount())
				assert.Equal(t, 0, m.RevisionIndex()) // Only one revision at index 0.
				assert.Empty(t, m.RevisionName())     // A source without a name.
				assert.False(t, m.ShowingDiff())
				assert.Equal(t, 3, m.TotalLineCount())
			},
		},
		"ToggleDiffMode/FullCycle": {
			docs: revs[:2],
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				// The mode starts as DiffModeAdjacent.
				assert.Equal(t, yamlviewport.DiffModeAdjacent, m.DiffMode())

				m.ToggleDiffMode()
				assert.Equal(t, yamlviewport.DiffModeOrigin, m.DiffMode())

				m.ToggleDiffMode()
				assert.Equal(t, yamlviewport.DiffModeNone, m.DiffMode())

				m.ToggleDiffMode()
				assert.Equal(t, yamlviewport.DiffModeAdjacent, m.DiffMode())
			},
		},
		"SetDiffMode/OutOfRange": {
			docs: revs[:2],
			setup: func(m *yamlviewport.Model) {
				m.SetDiffMode(yamlviewport.DiffMode(3))
			},
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				// An undefined mode falls back to the default.
				assert.Equal(t, yamlviewport.DiffModeAdjacent, m.DiffMode())
				assert.True(t, m.ShowingDiff())
				assert.Equal(t, diff.Stats{Added: 2, Removed: 2}, m.DiffStats())
			},
		},
		"ToggleDiffMode/FromOutOfRange": {
			docs: revs[:2],
			setup: func(m *yamlviewport.Model) {
				m.SetDiffMode(yamlviewport.DiffMode(-1))
				m.ToggleDiffMode()
			},
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				assert.Equal(t, yamlviewport.DiffModeOrigin, m.DiffMode())
			},
		},
		"DiffModeNone/NotShowingDiff": {
			docs: revs[:3],
			setup: func(m *yamlviewport.Model) {
				m.GotoRevision(1)
				m.SetDiffMode(yamlviewport.DiffModeNone)
			},
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				// At index 1, DiffModeNone turns the diff off.
				assert.False(t, m.ShowingDiff())
				assert.Equal(t, yamlviewport.DiffModeNone, m.DiffMode())
			},
		},
		"DiffModeAtIndex0/NoEffect": {
			docs: revs[:3],
			setup: func(m *yamlviewport.Model) {
				m.GotoRevision(0)
				m.SetDiffMode(yamlviewport.DiffModeOrigin)
			},
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				// At index 0, the view does not show a diff in any mode.
				assert.False(t, m.ShowingDiff())
				assert.Equal(t, yamlviewport.DiffModeOrigin, m.DiffMode())
			},
		},
		"DiffModeAtLatest/ShowsDiff": {
			docs: revs[:2],
			setup: func(m *yamlviewport.Model) {
				// The viewport is already at the latest revision, index 1.
				m.SetDiffMode(yamlviewport.DiffModeOrigin)
			},
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				// The latest revision has index > 0, so the view shows a
				// diff.
				assert.True(t, m.ShowingDiff())
				assert.Equal(t, yamlviewport.DiffModeOrigin, m.DiffMode())
			},
		},
		"DuplicateRevisions/CountIsCorrect": {
			docs: dupes[:2],
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				// The history counts two revisions, although their content
				// is identical.
				assert.Equal(t, 2, m.RevisionCount())
				assert.True(t, m.AtLatestRevision())
				// At the latest revision, index 1, RevisionName returns
				// its name.
				assert.Equal(t, "v2", m.RevisionName())
			},
		},
		"DuplicateRevisions/NavigationWorks": {
			docs: dupes[:2],
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				// GotoRevision and NextRevision reach both revisions.
				m.GotoRevision(0)
				assert.Equal(t, 0, m.RevisionIndex())
				assert.True(t, m.AtFirstRevision())
				assert.Equal(t, "v1", m.RevisionName())

				m.NextRevision()
				assert.Equal(t, 1, m.RevisionIndex())
				assert.Equal(t, "v2", m.RevisionName())
				assert.True(t, m.AtLatestRevision())

				// At the latest revision, NextRevision does nothing.
				m.NextRevision()
				assert.Equal(t, 1, m.RevisionIndex())
				assert.Equal(t, "v2", m.RevisionName())
			},
		},
		"DuplicateRevisions/ContentRendersCorrectly": {
			docs: dupes[:2],
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.GotoRevision(0)

				// The content renders without a panic.
				view := m.View()
				assert.Contains(t, view, "name")
				assert.Contains(t, view, "same")
				assert.Equal(t, "v1", m.RevisionName())
			},
		},
		"MixedRevisions/Works": {
			docs: dupes[:3], // Two identical + one different.
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				assert.Equal(t, 3, m.RevisionCount())

				// The latest revision has index 2.
				assert.True(t, m.AtLatestRevision())
				assert.Equal(t, "v3", m.RevisionName())
				assert.True(t, m.ShowingDiff()) // Index > 0 shows a diff.
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 80, 24)
			addRevisions(&m, tc.docs...)

			if tc.setup != nil {
				tc.setup(&m)
			}

			tc.test(t, &m)
		})
	}
}

func TestViewport_NilRevision(t *testing.T) {
	t.Parallel()

	// A revision that is nil, or that holds a nil pointer or a nil
	// func, has no view to show. So the model refuses it and keeps the
	// history that it has.
	tcs := map[string]struct {
		revision yamlviewport.Revision
	}{
		"nil":        {revision: nil},
		"nil source": {revision: (*niceyaml.Source)(nil)},
		"nil func":   {revision: funcRevision(nil)},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 80, 24)

			assert.False(t, m.AppendRevision(tc.revision))
			assert.False(t, m.SetRevisions(tc.revision))

			assert.Equal(t, 0, m.RevisionCount())
			assert.Empty(t, m.RevisionName())
			assert.Empty(t, m.RevisionNames())

			setRevision(&m, "key: value\n")

			assert.False(t, m.AppendRevision(tc.revision))
			assert.False(t, m.SetRevisions(tc.revision))
			assert.False(t, m.ReplaceRevision(0, tc.revision))

			assert.Equal(t, 1, m.RevisionCount())
			assert.Contains(t, m.View(), "key: value")
		})
	}
}

func TestViewport_RevisionPastByteLimit(t *testing.T) {
	t.Parallel()

	// A source keeps the lines of a text past its byte limit, so the
	// viewport shows, searches, and diffs them.
	revision := func(lines ...string) *niceyaml.Source {
		return niceyaml.NewSourceFromString(stringtest.LinesLF(lines...), niceyaml.WithByteLimit(8))
	}

	m := testModel(testPrinter(), 80, 24)
	require.True(t, m.SetRevisions(revision("name: app", "port: 80", "host: a")))

	assert.Equal(t, 3, m.TotalLineCount())
	assert.Contains(t, m.View(), "port: 80")

	m.SetSearchTerm("port")
	assert.Equal(t, 1, m.SearchCount())

	addRevision(&m, revision("name: app", "port: 81", "host: a"))

	require.True(t, m.ShowingDiff())
	assert.Equal(t, diff.Stats{Added: 1, Removed: 1}, m.DiffStats())
}

func TestViewport_SameDiffBaseKeepsPosition(t *testing.T) {
	t.Parallel()

	// At revision index 1, adjacent and origin both compare against the
	// first revision. So a change between them shows the same diff and
	// leaves the scroll offset and the selected match where they are.
	v1 := yamltest.GenerateLines(50, "k%d: v")

	m := testModel(testPrinter(), 40, 10)
	addRevisions(&m, v1, replaceLine(v1, 20, "k20: w"))
	m.SetSearchTerm("v")
	searchNext(&m, 2)
	m.SetYOffset(30)

	require.Equal(t, 1, m.RevisionIndex())
	require.Equal(t, 2, m.SearchIndex())
	require.Equal(t, 30, m.YOffset())

	m.ToggleDiffMode()
	require.Equal(t, yamlviewport.DiffModeOrigin, m.DiffMode())
	assert.Equal(t, 2, m.SearchIndex(), "adjacent to origin")
	assert.Equal(t, 30, m.YOffset(), "adjacent to origin")

	m.SetDiffMode(yamlviewport.DiffModeAdjacent)
	assert.Equal(t, 2, m.SearchIndex(), "origin to adjacent")
	assert.Equal(t, 30, m.YOffset(), "origin to adjacent")

	// At revision index 2, origin compares against another revision than
	// adjacent does, so the change is a presentation change. It keeps the
	// selected match. The view left the match after the search step, so
	// the change keeps the line at the top rather than scrolling to the
	// match.
	addRevisions(&m, replaceLine(v1, 40, "k40: w"))
	m.SearchNext()
	m.SetYOffset(30)

	require.Equal(t, 1, m.SearchIndex())
	require.Equal(t, 30, m.YOffset())
	require.Equal(t, lineHit(2, 29), topHit(t, &m))

	m.SetDiffMode(yamlviewport.DiffModeOrigin)
	assert.Equal(t, 1, m.SearchIndex(), "adjacent to origin at index 2")
	assert.Equal(t, lineHit(2, 1), selectedLine(t, &m), "adjacent to origin at index 2")
	assert.Equal(t, lineHit(2, 29), topHit(t, &m), "adjacent to origin at index 2")
}

// notedRevision returns a revision named name over doc. Each line in notes
// carries an annotation above it that reads "note" and takes one row.
func notedRevision(name, doc string, notes ...int) yamlviewport.Revision {
	view := niceyaml.NewSourceFromString(doc, niceyaml.WithName(name), niceyaml.WithByteLimit(niceyaml.NoLimit)).View()

	for _, i := range notes {
		view.AnnotateLine(i, line.Annotation{Content: "note", Placement: line.Above})
	}

	return yamlviewport.NewRevision(name, view)
}

func TestViewport_ReplaceRevisionKeepsPosition(t *testing.T) {
	t.Parallel()

	// A revision that comes back with marks holds the lines that it held.
	// So the swap keeps the line at the top, the horizontal offset, and
	// the selected match. Each note takes a row above its line, and both
	// notes lie above the top line. So the offset grows by the notes that
	// show. A diff shows a mark of the revision that it compares with on a
	// deleted line. A side-by-side diff also shows one on every line of
	// its left pane.
	v1 := yamltest.GenerateLines(50, "k%d: v")
	v2 := replaceLine(v1, 20, "k20: w")
	docs := []string{v1, v2}

	tcs := map[string]struct {
		setup func(m *yamlviewport.Model)
		// The revision on display and the one to replace.
		show, replace int
		// The horizontal offset that the view holds at the swap.
		x int
		// The rows that the visible notes add above the top line.
		wantRows int
	}{
		"first revision": {
			show:     0,
			replace:  0,
			wantRows: 2,
		},
		"current revision of a diff": {
			show:     1,
			replace:  1,
			wantRows: 2,
		},
		"base of a diff": {
			show:     1,
			replace:  0,
			wantRows: 1,
		},
		"base of a side-by-side diff": {
			setup:    func(m *yamlviewport.Model) { m.SetViewMode(yamlviewport.ViewModeSideBySide) },
			show:     1,
			replace:  0,
			wantRows: 2,
		},
		"current revision without a diff": {
			setup:    func(m *yamlviewport.Model) { m.SetDiffMode(yamlviewport.DiffModeNone) },
			show:     1,
			replace:  1,
			wantRows: 2,
		},
		"wrap off": {
			setup: func(m *yamlviewport.Model) {
				m.SetWordWrap(false)
				m.SetWidth(4)
			},
			show:     0,
			replace:  0,
			x:        2,
			wantRows: 2,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 40, 10)
			addRevisions(&m, docs...)
			m.GotoRevision(tc.show)

			if tc.setup != nil {
				tc.setup(&m)
			}

			m.SetSearchTerm("k")
			searchNext(&m, 2)
			m.SetYOffset(30)
			// The scroll to a match moves the horizontal offset, so the
			// case sets its offset after the search.
			m.SetXOffset(tc.x)
			require.Equal(t, tc.x, m.XOffset())

			top, ok := m.TopHit()
			require.True(t, ok)

			y, rows := m.YOffset(), m.TotalRowCount()
			first := firstRow(m.View())
			snap := m

			require.True(t, m.ReplaceRevision(tc.replace, notedRevision("noted", docs[tc.replace], 5, 20)))

			got, ok := m.TopHit()
			require.True(t, ok)

			assert.Equal(t, top, got)
			assert.Equal(t, first, firstRow(m.View()))
			assert.Equal(t, y+tc.wantRows, m.YOffset())
			assert.Equal(t, tc.x, m.XOffset())
			assert.Equal(t, 2, m.SearchIndex())
			assert.Equal(t, tc.show, m.RevisionIndex())

			assert.Equal(t, rows+tc.wantRows, m.TotalRowCount())

			// A copy from before the swap keeps the revision that it
			// held.
			assert.Equal(t, y, snap.YOffset())
			assert.Equal(t, rows, snap.TotalRowCount())
			assert.Equal(t, first, firstRow(snap.View()))
		})
	}
}

func TestViewport_ReplaceRevisionAfterLayoutChange(t *testing.T) {
	t.Parallel()

	// A narrower width wraps every line, and the viewport restores the top
	// line when it next counts the rows. A swap before that point keeps
	// the line that the layout change recorded.
	doc := yamltest.GenerateLines(50, "k%d: word word word word")

	m := testModel(testPrinter(), 40, 10)
	setRevision(&m, doc)
	m.SetYOffset(30)
	require.Equal(t, 30, m.TopLine())

	m.SetWidth(20)
	require.True(t, m.ReplaceRevision(0, notedRevision("noted", doc, 5, 20)))

	assert.Equal(t, 30, m.TopLine())
	assert.Greater(t, m.YOffset(), 32)
	assert.Contains(t, firstRow(m.View()), "k30:")
}

func TestViewport_ReplaceRevisionOffDisplay(t *testing.T) {
	t.Parallel()

	// A swap of a revision that is not on display stores the revision and
	// does not read any view. The screen therefore does not change. It
	// does not show a mark that a view on display got after the viewport
	// read that view.
	v1 := yamltest.GenerateLines(50, "k%d: v")
	docs := []string{v1, replaceLine(v1, 20, "k20: w"), replaceLine(v1, 40, "k40: w")}

	tcs := map[string]struct {
		setup func(m *yamlviewport.Model)
		// Steps that bring the new revision into a diff.
		reach func(m *yamlviewport.Model)
		// The stats of the diff that shows after reach.
		want diff.Stats
		// The revision on display and the one to replace.
		show, replace int
	}{
		"before the revisions of a diff": {
			show:    2,
			replace: 0,
			reach:   func(m *yamlviewport.Model) { m.SetDiffMode(yamlviewport.DiffModeOrigin) },
			want:    diff.Stats{Added: 50, Removed: 1},
		},
		"after the first revision": {
			show:    0,
			replace: 1,
			reach:   func(m *yamlviewport.Model) { m.GotoRevision(1) },
			want:    diff.Stats{Added: 1, Removed: 50},
		},
		// The revision before the current one is on display only while a
		// diff shows.
		"before the current revision without a diff": {
			setup:   func(m *yamlviewport.Model) { m.SetDiffMode(yamlviewport.DiffModeNone) },
			show:    2,
			replace: 1,
			reach:   func(m *yamlviewport.Model) { m.SetDiffMode(yamlviewport.DiffModeAdjacent) },
			want:    diff.Stats{Added: 50, Removed: 1},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 40, 10)

			views := make([]*line.View, len(docs))
			revs := make([]*countingRevision, len(docs))
			names := make([]string, len(docs))

			for i, doc := range docs {
				names[i] = fmt.Sprintf("v%d", i+1)
				views[i] = niceyaml.NewSourceFromString(doc, niceyaml.WithName(names[i])).View()
				revs[i] = &countingRevision{Revision: yamlviewport.NewRevision(names[i], views[i])}
				addRevision(&m, revs[i])
			}

			m.GotoRevision(tc.show)

			if tc.setup != nil {
				tc.setup(&m)
			}

			m.SetSearchTerm("v")
			searchNext(&m, 2)
			m.SetYOffset(30)

			view := m.View()

			// Every view gets a mark on a line that is on the screen.
			for _, v := range views {
				v.AnnotateLine(31, line.Annotation{Content: "late", Placement: line.Above})
			}

			for _, r := range revs {
				r.views = 0
			}

			other := &countingRevision{
				Revision: niceyaml.NewSourceFromString("other: doc\n", niceyaml.WithName("other")),
			}
			require.True(t, m.ReplaceRevision(tc.replace, other))

			assert.Zero(t, other.views)

			for i, r := range revs {
				assert.Zero(t, r.views, "revision %d", i)
			}

			assert.NotContains(t, m.View(), "late")
			assert.Equal(t, view, m.View())
			assert.Equal(t, 30, m.YOffset())
			assert.Equal(t, 2, m.SearchIndex())
			assert.Equal(t, tc.show, m.RevisionIndex())

			names[tc.replace] = "other"
			assert.Equal(t, names, m.RevisionNames())

			// The revision shows when the viewport gets to it.
			tc.reach(&m)

			assert.Positive(t, other.views)
			assert.Equal(t, tc.want, m.DiffStats())

			m.SetDiffMode(yamlviewport.DiffModeNone)
			m.GotoRevision(tc.replace)

			assert.Equal(t, 1, m.TotalLineCount())
			assert.Contains(t, m.View(), "other: doc")
		})
	}
}

func TestViewport_ReplaceRevisionDropsCachedDiff(t *testing.T) {
	t.Parallel()

	// The viewport keeps the last diff that it computed while it shows a
	// view without one. A swap of either revision of that diff drops it,
	// so the diff that shows next compares the new revision.
	before := stringtest.LinesLF("a: 1", "b: 2", "c: 3")
	after := stringtest.LinesLF("a: 1", "b: 20", "c: 3")
	other := stringtest.LinesLF("a: 10", "b: 2", "c: 30", "d: 4")

	tcs := map[string]struct {
		hide    func(m *yamlviewport.Model)
		show    func(m *yamlviewport.Model)
		replace int
	}{
		"base while the diff is off": {
			hide:    func(m *yamlviewport.Model) { m.SetDiffMode(yamlviewport.DiffModeNone) },
			show:    func(m *yamlviewport.Model) { m.SetDiffMode(yamlviewport.DiffModeAdjacent) },
			replace: 0,
		},
		"current revision while the diff is off": {
			hide:    func(m *yamlviewport.Model) { m.SetDiffMode(yamlviewport.DiffModeNone) },
			show:    func(m *yamlviewport.Model) { m.SetDiffMode(yamlviewport.DiffModeAdjacent) },
			replace: 1,
		},
		"base at the first revision": {
			hide:    func(m *yamlviewport.Model) { m.GotoRevision(0) },
			show:    func(m *yamlviewport.Model) { m.GotoRevision(1) },
			replace: 0,
		},
		"current revision at the first revision": {
			hide:    func(m *yamlviewport.Model) { m.GotoRevision(0) },
			show:    func(m *yamlviewport.Model) { m.GotoRevision(1) },
			replace: 1,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			docs := []string{before, after}

			m := testModel(testPrinter(), 40, 10)
			addRevisions(&m, docs...)
			require.Equal(t, diff.Stats{Added: 1, Removed: 1}, m.DiffStats())

			tc.hide(&m)
			require.True(t, m.ReplaceRevision(tc.replace, niceyaml.NewSourceFromString(other)))
			tc.show(&m)

			docs[tc.replace] = other

			want := testModel(testPrinter(), 40, 10)
			addRevisions(&want, docs...)

			assert.Equal(t, want.DiffStats(), m.DiffStats())
			assert.Equal(t, want.View(), m.View())
		})
	}
}

func TestViewport_ReplaceRevisionWithOtherContent(t *testing.T) {
	t.Parallel()

	// The viewport does not compare the revision that it gets with the
	// one that it held. It keeps the index of the top line and of the
	// selected match, whatever line and match the new content has
	// there.
	doc := yamltest.GenerateLines(50, "k%d: v")

	tcs := map[string]struct {
		replace     string
		wantTop     string
		wantOffset  int
		wantMatches int
		wantIndex   int
	}{
		"same number of lines": {
			replace:     yamltest.GenerateLines(50, "n%d: v"),
			wantTop:     "n30: v",
			wantOffset:  30,
			wantMatches: 50,
			wantIndex:   25,
		},
		"more lines": {
			replace:     yamltest.GenerateLines(80, "n%d: v"),
			wantTop:     "n30: v",
			wantOffset:  30,
			wantMatches: 80,
			wantIndex:   25,
		},
		"fewer lines than the top line": {
			replace:     yamltest.GenerateLines(26, "n%d: v"),
			wantTop:     "n16: v",
			wantOffset:  16,
			wantMatches: 26,
			wantIndex:   25,
		},
		// The indexes count from 0, so a view of 30 lines does not have a
		// line at index 30.
		"as many lines as the index of the top line": {
			replace:     yamltest.GenerateLines(30, "n%d: v"),
			wantTop:     "n20: v",
			wantOffset:  20,
			wantMatches: 30,
			wantIndex:   25,
		},
		"fewer matches than the selected one": {
			replace:     yamltest.GenerateLines(40, "n%d: v") + yamltest.GenerateLines(10, "x%d: w"),
			wantTop:     "n30: v",
			wantOffset:  30,
			wantMatches: 40,
			wantIndex:   25,
		},
		"selected match out of range": {
			replace:     yamltest.GenerateLines(20, "n%d: v") + yamltest.GenerateLines(30, "x%d: w"),
			wantTop:     "x10: w",
			wantOffset:  30,
			wantMatches: 20,
			wantIndex:   0,
		},
		// A search of 25 matches does not have a match at index 25.
		"as many matches as the index of the selected one": {
			replace:     yamltest.GenerateLines(25, "n%d: v") + yamltest.GenerateLines(25, "x%d: w"),
			wantTop:     "x5: w",
			wantOffset:  30,
			wantMatches: 25,
			wantIndex:   0,
		},
		"without a match": {
			replace:     yamltest.GenerateLines(50, "x%d: w"),
			wantTop:     "x30: w",
			wantOffset:  30,
			wantMatches: 0,
			wantIndex:   -1,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 40, 10)
			setRevision(&m, doc)
			m.SetSearchTerm("v")
			searchNext(&m, 25)
			m.SetYOffset(30)

			require.True(t, m.ReplaceRevision(0, niceyaml.NewSourceFromString(tc.replace)))

			assert.Equal(t, tc.wantOffset, m.YOffset())
			assert.Equal(t, tc.wantTop, strings.TrimSpace(ansi.Strip(firstRow(m.View()))))
			assert.Equal(t, tc.wantMatches, m.SearchCount())
			assert.Equal(t, tc.wantIndex, m.SearchIndex())

			// A caller that wants the top of the new content calls
			// GotoTop.
			m.GotoTop()
			assert.Equal(t, 0, m.YOffset())
		})
	}
}

func TestViewport_ReplaceRevisionKeepsWaitingReveal(t *testing.T) {
	t.Parallel()

	// A Reveal that waits for the size names a place in a revision. A swap
	// of the revision that the diff compares with moves the row that shows
	// that place. The scroll runs to the row that it has when the size
	// comes. Every line takes one row, so the offset that centers row n is
	// n-4.
	after := yamltest.GenerateLines(60, "key%d: value")
	hit := yamlviewport.Hit{Revision: 1, Position: position.New(50, 0)}

	m := yamlviewport.New(yamlviewport.WithPrinter(testPrinter()))
	addRevisions(&m, after, after)

	require.True(t, m.Reveal(hit))

	// The diff shows the ten lines that the new revision 0 holds above the
	// rest as deleted lines, above the line of the Hit.
	before := yamltest.GenerateLines(10, "old%d: value") + after
	require.True(t, m.ReplaceRevision(0, niceyaml.NewSourceFromString(before)))

	m.SetWidth(30)
	m.SetHeight(10)

	assert.Equal(t, 56, m.YOffset(), screenMessage(&m))
	assert.True(t, m.Shows(hit))
}

func TestViewport_AppendRevisionKeepsView(t *testing.T) {
	t.Parallel()

	// A revision at the end of the history shows only when the viewport
	// moves to it. The append therefore does not read a view, and it
	// leaves the screen, the offsets, and the selected match as they are.
	v1 := yamltest.GenerateLines(50, "k%d: "+strings.Repeat("v", 30))
	docs := []string{v1, replaceLine(v1, 20, "k20: w")}

	for name, show := range map[string]int{"first revision": 0, "latest revision": 1} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 20, 10)
			m.SetWordWrap(false)

			revs := make([]*countingRevision, len(docs))
			for i, doc := range docs {
				revs[i] = &countingRevision{Revision: niceyaml.NewSourceFromString(doc)}
			}

			m.SetRevisions(revs[0], revs[1])
			m.GotoRevision(show)
			m.SetSearchTerm("k")
			searchNext(&m, 2)
			m.SetYOffset(30)
			m.SetXOffset(5)

			view := m.View()

			for _, r := range revs {
				r.views = 0
			}

			added := &countingRevision{
				Revision: niceyaml.NewSourceFromString("other: doc\n", niceyaml.WithName("added")),
			}
			require.True(t, m.AppendRevision(added))

			assert.Zero(t, added.views)

			for i, r := range revs {
				assert.Zero(t, r.views, "revision %d", i)
			}

			assert.Equal(t, 3, m.RevisionCount())
			assert.Equal(t, show, m.RevisionIndex())
			assert.False(t, m.AtLatestRevision())
			assert.Equal(t, 30, m.YOffset())
			assert.Equal(t, 5, m.XOffset())
			assert.Equal(t, 2, m.SearchIndex())
			assert.Equal(t, view, m.View())

			// A parent that follows the latest revision moves to it.
			m.GotoRevision(m.RevisionCount() - 1)

			assert.Equal(t, "added", m.RevisionName())
			assert.Equal(t, 0, m.YOffset())
			assert.Equal(t, diff.Stats{Added: 1, Removed: 50}, m.DiffStats())
		})
	}
}

func TestViewport_ViewModeWithoutDiffKeepsPosition(t *testing.T) {
	t.Parallel()

	// Without a diff every view mode shows the same lines, so a change of
	// view mode keeps the top line and the selected match. With a diff the
	// hunks do not show line 20, the line of the selected match, so the
	// change selects the first match after it. That match is the first
	// match of the hunks, and the hunks fit the screen, so the view
	// remains at its first row.
	tcs := map[string]struct {
		from   yamlviewport.ViewMode
		to     yamlviewport.ViewMode
		diff   bool
		toggle bool
	}{
		"set full to hunks": {
			from: yamlviewport.ViewModeFull,
			to:   yamlviewport.ViewModeHunks,
		},
		"set full to side-by-side": {
			from: yamlviewport.ViewModeFull,
			to:   yamlviewport.ViewModeSideBySide,
		},
		"set side-by-side to full": {
			from: yamlviewport.ViewModeSideBySide,
			to:   yamlviewport.ViewModeFull,
		},
		"toggle full to hunks": {
			from:   yamlviewport.ViewModeFull,
			to:     yamlviewport.ViewModeHunks,
			toggle: true,
		},
		"toggle hunks to side-by-side": {
			from:   yamlviewport.ViewModeHunks,
			to:     yamlviewport.ViewModeSideBySide,
			toggle: true,
		},
		"toggle side-by-side to full": {
			from:   yamlviewport.ViewModeSideBySide,
			to:     yamlviewport.ViewModeFull,
			toggle: true,
		},
		"set full to hunks with diff": {
			from: yamlviewport.ViewModeFull,
			to:   yamlviewport.ViewModeHunks,
			diff: true,
		},
		"toggle full to hunks with diff": {
			from:   yamlviewport.ViewModeFull,
			to:     yamlviewport.ViewModeHunks,
			diff:   true,
			toggle: true,
		},
	}

	v1 := yamltest.GenerateLines(50, "k%d: v")

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 40, 10)
			m.SetViewMode(tc.from)
			addRevisions(&m, v1)

			if tc.diff {
				addRevisions(&m, replaceLine(v1, 45, "k45: w"))
			}

			m.SetSearchTerm("v")
			searchNext(&m, 20)

			require.Equal(t, tc.diff, m.ShowingDiff())
			require.Equal(t, 20, m.SearchIndex())

			topLine := m.TopLine()
			require.Positive(t, topLine)

			if tc.toggle {
				m.ToggleViewMode()
			} else {
				m.SetViewMode(tc.to)
			}

			require.Equal(t, tc.to, m.ViewMode())

			if tc.diff {
				assert.Equal(t, 0, m.SearchIndex())
				assert.Equal(t, 0, m.TopLine())
			} else {
				assert.Equal(t, 20, m.SearchIndex())
				assert.Equal(t, topLine, m.TopLine())
			}
		})
	}
}

func TestViewport_State(t *testing.T) {
	t.Parallel()

	lineCountYAML := stringtest.Input(`
		line1: a
		line2: b
		line3: c
		line4: d
		line5: e
	`)

	tcs := map[string]struct {
		setup  func(m *yamlviewport.Model)
		test   func(t *testing.T, m *yamlviewport.Model)
		yaml   string
		width  int
		height int
	}{
		"Dimensions/SetWidth": {
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				m.SetWidth(100)
				assert.Equal(t, 100, m.Width())
			},
		},
		"Dimensions/SetHeight": {
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				m.SetHeight(50)
				assert.Equal(t, 50, m.Height())
			},
		},
		"LineCounts/VisibleLineCount": {
			yaml:   lineCountYAML,
			width:  80,
			height: 3,
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				assert.Equal(t, 3, m.VisibleLineCount())
			},
		},
		"LineCounts/EmptyContent": {
			yaml:   "",
			width:  80,
			height: 24,
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				assert.Equal(t, 0, m.TotalLineCount())
				assert.Equal(t, 0, m.TopLine())
			},
		},
		"Init/ReturnsNil": {
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				assert.Nil(t, m.Init())
			},
		},
		"AtBottom/SetHeightReclamps": {
			yaml:   lineCountYAML,
			width:  80,
			height: 3,
			setup: func(m *yamlviewport.Model) {
				m.GotoBottom()
			},
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				assert.Equal(t, 2, m.YOffset())

				// Growing the viewport lowers the maximum offset, so the
				// offset follows it instead of overshooting the content.
				m.SetHeight(4)
				assert.Equal(t, 1, m.YOffset())
				assert.True(t, m.AtBottom())

				m.SetHeight(10)
				assert.Equal(t, 0, m.YOffset())
			},
		},
		"Search/ClearRevisionsResetsMatches": {
			yaml:   lineCountYAML,
			width:  80,
			height: 24,
			setup: func(m *yamlviewport.Model) {
				m.SetSearchTerm("line")
			},
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				assert.Equal(t, 5, m.SearchCount())

				m.ClearRevisions()
				assert.Equal(t, 0, m.TotalLineCount())
				assert.Equal(t, 0, m.SearchCount())
				assert.Equal(t, -1, m.SearchIndex())
				assert.Equal(t, "line", m.SearchTerm())

				// The term survives, so the search runs again on new
				// content.
				setRevision(m, "line: a\n")
				assert.Equal(t, 1, m.SearchCount())
				assert.Equal(t, 0, m.SearchIndex())
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), tc.width, tc.height)

			if tc.yaml != "" {
				setRevision(&m, tc.yaml)
			}

			if tc.setup != nil {
				tc.setup(&m)
			}

			tc.test(t, &m)
		})
	}
}

func TestViewport_Update(t *testing.T) {
	t.Parallel()

	// The change closure returns a second revision of verticalYAML.
	change := func() *niceyaml.Source {
		return niceyaml.NewSourceFromString(
			stringtest.JoinLF("line1: modified", "line2: changed"),
			niceyaml.WithName("change"),
		)
	}

	tcs := map[string]struct {
		msg   tea.Msg
		setup func(m *yamlviewport.Model)
		// The checks of the updated model. A case without test compares
		// the updated view with its golden file.
		test func(t *testing.T, m *yamlviewport.Model)
		yaml string
		// The viewport is 40 columns wide and 5 rows tall unless the case
		// sets width or height.
		width  int
		height int
	}{
		// These cases compare the rendered view with a golden file.
		"KeyDown": {
			msg:  tea.KeyPressMsg{Code: 'j'},
			yaml: verticalYAML,
		},
		"KeyUp": {
			msg:  tea.KeyPressMsg{Code: 'k'},
			yaml: verticalYAML,
			setup: func(m *yamlviewport.Model) {
				m.SetYOffset(3)
			},
		},
		"KeyPageDown": {
			msg:  tea.KeyPressMsg{Code: 'f'},
			yaml: verticalYAML,
		},
		"KeyPageUp": {
			msg:  tea.KeyPressMsg{Code: 'b'},
			yaml: verticalYAML,
			setup: func(m *yamlviewport.Model) {
				m.GotoBottom()
			},
		},
		"KeyHalfPageDown": {
			msg:    tea.KeyPressMsg{Code: 'd'},
			yaml:   verticalYAML,
			height: 6,
		},
		"KeyHalfPageUp": {
			msg:    tea.KeyPressMsg{Code: 'u'},
			yaml:   verticalYAML,
			height: 6,
			setup: func(m *yamlviewport.Model) {
				m.GotoBottom()
			},
		},
		"KeyRight": {
			msg:  tea.KeyPressMsg{Code: 'l'},
			yaml: wideYAML,
			setup: func(m *yamlviewport.Model) {
				m.ToggleWordWrap() // Disable wrap.
			},
		},
		"KeyLeft": {
			msg:  tea.KeyPressMsg{Code: 'h'},
			yaml: wideYAML,
			setup: func(m *yamlviewport.Model) {
				m.ToggleWordWrap() // Disable wrap.
				m.SetXOffset(20)
			},
		},
		"MouseWheelDown": {
			msg:  tea.MouseWheelMsg{Button: tea.MouseWheelDown},
			yaml: verticalYAML,
		},
		"MouseWheelUp": {
			msg:  tea.MouseWheelMsg{Button: tea.MouseWheelUp},
			yaml: verticalYAML,
			setup: func(m *yamlviewport.Model) {
				m.SetYOffset(5)
			},
		},
		// These cases check the state of the updated model.
		"Behavior/TabNextRevision": {
			msg:   tea.KeyPressMsg{Code: tea.KeyTab},
			yaml:  verticalYAML,
			width: 80,
			setup: func(m *yamlviewport.Model) {
				// Add a second revision and go to revision 0.
				addRevision(m, change())
				m.GotoRevision(0)
			},
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				assert.Equal(t, 1, m.RevisionIndex())
				assert.True(t, m.ShowingDiff())
				assert.Equal(t, "change", m.RevisionName())
			},
		},
		"Behavior/ShiftTabPrevRevision": {
			msg:   tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift},
			yaml:  verticalYAML,
			width: 80,
			setup: func(m *yamlviewport.Model) {
				// Add a second revision, which the viewport shows at
				// index 1.
				addRevision(m, change())

				// The viewport is now at index 1, the latest revision.
			},
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				// PreviousRevision moves to index 0, the revision that
				// SetRevisions set.
				assert.Equal(t, 0, m.RevisionIndex())
				assert.False(t, m.ShowingDiff())  // First revision, no diff.
				assert.Empty(t, m.RevisionName()) // The revision takes the Source's name, which is empty.
			},
		},
		"Behavior/GGotoTop": {
			msg:  tea.KeyPressMsg{Code: 'g', Text: "g"},
			yaml: verticalYAML,
			setup: func(m *yamlviewport.Model) {
				m.SetYOffset(3)
			},
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				assert.True(t, m.AtTop())
			},
		},
		"Behavior/HomeGotoTop": {
			msg:  tea.KeyPressMsg{Code: tea.KeyHome},
			yaml: verticalYAML,
			setup: func(m *yamlviewport.Model) {
				m.SetYOffset(3)
			},
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				assert.True(t, m.AtTop())
			},
		},
		"Behavior/ShiftGGotoBottom": {
			msg:  tea.KeyPressMsg{Code: 'G', Text: "G"},
			yaml: verticalYAML,
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				assert.Positive(t, m.YOffset())
				assert.True(t, m.AtBottom())
			},
		},
		"Behavior/EndGotoBottom": {
			msg:  tea.KeyPressMsg{Code: tea.KeyEnd},
			yaml: verticalYAML,
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				assert.Positive(t, m.YOffset())
				assert.True(t, m.AtBottom())
			},
		},
		"Behavior/NSearchNext": {
			msg:  tea.KeyPressMsg{Code: 'n', Text: "n"},
			yaml: verticalYAML,
			setup: func(m *yamlviewport.Model) {
				m.SetSearchTerm("line")
			},
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				assert.Equal(t, 1, m.SearchIndex())
			},
		},
		"Behavior/ShiftNSearchPrevious": {
			msg:  tea.KeyPressMsg{Code: 'N', Text: "N"},
			yaml: verticalYAML,
			setup: func(m *yamlviewport.Model) {
				m.SetSearchTerm("line")
				m.SetSearchIndex(2)
			},
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				assert.Equal(t, 1, m.SearchIndex())
			},
		},
		"Behavior/MToggleDiffMode": {
			msg:   tea.KeyPressMsg{Code: 'm'},
			yaml:  verticalYAML,
			width: 80,
			setup: func(m *yamlviewport.Model) {
				addRevision(m, change())
			},
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()
				assert.Equal(t, yamlviewport.DiffModeOrigin, m.DiffMode())
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), cmp.Or(tc.width, 40), cmp.Or(tc.height, 5))
			setRevision(&m, tc.yaml)

			if tc.setup != nil {
				tc.setup(&m)
			}

			updated, _ := m.Update(tc.msg)

			if tc.test == nil {
				golden.RequireEqual(t, updated.View())

				return
			}

			tc.test(t, &updated)
		})
	}
}

func TestViewport_UpdateVerticalWheel(t *testing.T) {
	t.Parallel()

	// A vertical wheel scrolls by MouseWheelDelta rows. A negative delta
	// turns the wheel around, and a disabled wheel does not scroll.
	tcs := map[string]struct {
		setup  func(m *yamlviewport.Model)
		button tea.MouseButton
		want   int
	}{
		"disabled": {
			setup:  func(m *yamlviewport.Model) { m.MouseWheelEnabled = false },
			button: tea.MouseWheelDown,
			want:   0,
		},
		"custom delta": {
			setup:  func(m *yamlviewport.Model) { m.MouseWheelDelta = 5 },
			button: tea.MouseWheelDown,
			want:   5,
		},
		"inverted at top": {
			setup:  func(m *yamlviewport.Model) { m.MouseWheelDelta = -3 },
			button: tea.MouseWheelUp,
			want:   3,
		},
		"inverted at bottom": {
			setup: func(m *yamlviewport.Model) {
				m.MouseWheelDelta = -3
				m.GotoBottom()
			},
			button: tea.MouseWheelDown,
			want:   2,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 80, 5)
			setRevision(&m, verticalYAML)
			tc.setup(&m)

			m, _ = m.Update(tea.MouseWheelMsg{Button: tc.button})

			assert.Equal(t, tc.want, m.YOffset())
		})
	}
}

func TestViewport_UpdateHorizontalWheel(t *testing.T) {
	t.Parallel()

	// A horizontal wheel scrolls sideways by the horizontal step, which is
	// 6 columns by default, and so does a vertical wheel with Shift held.
	// Shift remaps the vertical wheel alone, so a horizontal wheel with
	// Shift held scrolls as it does without it.
	tcs := map[string]struct {
		msg  tea.MouseWheelMsg
		want int
	}{
		"down with shift":  {msg: tea.MouseWheelMsg{Button: tea.MouseWheelDown, Mod: tea.ModShift}, want: 26},
		"up with shift":    {msg: tea.MouseWheelMsg{Button: tea.MouseWheelUp, Mod: tea.ModShift}, want: 14},
		"left":             {msg: tea.MouseWheelMsg{Button: tea.MouseWheelLeft}, want: 14},
		"right":            {msg: tea.MouseWheelMsg{Button: tea.MouseWheelRight}, want: 26},
		"left with shift":  {msg: tea.MouseWheelMsg{Button: tea.MouseWheelLeft, Mod: tea.ModShift}, want: 14},
		"right with shift": {msg: tea.MouseWheelMsg{Button: tea.MouseWheelRight, Mod: tea.ModShift}, want: 26},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 40, 10)
			m.SetWordWrap(false)
			setRevision(&m, wideYAML)
			m.SetXOffset(20)

			m, _ = m.Update(tc.msg)

			assert.Equal(t, tc.want, m.XOffset())
			assert.Equal(t, 0, m.YOffset())
		})
	}
}

func TestViewport_KeyMap(t *testing.T) {
	t.Parallel()

	lines := niceyaml.NewSourceFromString(stringtest.JoinLF("key: value", "key2: value2", "key3: value3"))

	rebind := func(km *yamlviewport.KeyMap) { km.Down = key.NewBinding(key.WithKeys("x")) }

	// Each case changes the Down binding, which 'j' triggers by default,
	// and presses one key.
	tcs := map[string]struct {
		change func(km *yamlviewport.KeyMap)
		key    rune
		want   int
	}{
		"custom binding drops the default key": {
			change: rebind,
			key:    'j',
			want:   0,
		},
		"custom binding scrolls on its key": {
			change: rebind,
			key:    'x',
			want:   1,
		},
		"disabled binding": {
			change: func(km *yamlviewport.KeyMap) { km.Down.SetEnabled(false) },
			key:    'j',
			want:   0,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 80, 2)
			m.SetRevisions(lines)
			tc.change(&m.KeyMap)

			m, _ = m.Update(tea.KeyPressMsg{Code: tc.key})

			assert.Equal(t, tc.want, m.YOffset())
		})
	}
}

func TestViewModeHunks_Golden(t *testing.T) {
	t.Parallel()

	// The hunks closure returns a setup func that adds a revision of each
	// doc and shows the diff at the revision index in diffMode as hunks.
	hunks := func(index int, diffMode yamlviewport.DiffMode, docs ...string) func(m *yamlviewport.Model) {
		return func(m *yamlviewport.Model) {
			addRevisions(m, docs...)
			m.GotoRevision(index)
			m.SetDiffMode(diffMode)
			m.SetViewMode(yamlviewport.ViewModeHunks)
		}
	}

	// The diff of the first two revisions.
	basic := hunks(1, yamlviewport.DiffModeAdjacent, modeRev1YAML, modeRev2YAML)

	type goldenTest struct {
		setupFunc func(m *yamlviewport.Model)
		// The viewport is 80 columns wide and 30 rows tall unless the case
		// sets width or height.
		width  int
		height int
	}

	tcs := map[string]goldenTest{
		"BasicHunks": {
			setupFunc: basic,
		},
		"AtFirstRevision": {
			setupFunc: hunks(0, yamlviewport.DiffModeAdjacent, modeRev1YAML, modeRev2YAML),
		},
		"DiffModeOrigin": {
			setupFunc: hunks(2, yamlviewport.DiffModeOrigin, modeRev1YAML, modeRev2YAML, modeRev3YAML),
		},
		"DiffModeNone": {
			setupFunc: hunks(1, yamlviewport.DiffModeNone, modeRev1YAML, modeRev2YAML),
		},
		"MultipleRevisions": {
			setupFunc: hunks(2, yamlviewport.DiffModeAdjacent, modeRev1YAML, modeRev2YAML, modeRev3YAML),
		},
		"HunksScrolled": {
			// The offset counts rows, and the hunk header is a row.
			setupFunc: func(m *yamlviewport.Model) {
				basic(m)
				m.SetYOffset(2)
			},
			height: 5,
		},
		"HunksScrolledToBottom": {
			setupFunc: func(m *yamlviewport.Model) {
				basic(m)
				m.GotoBottom()
			},
			height: 5,
		},
		"HunksSearch": {
			setupFunc: func(m *yamlviewport.Model) {
				m.SetPrinter(testPrinterWithSearch())
				basic(m)
				m.SetSearchTerm("name")
			},
		},
		"HunksSearchNavigate": {
			setupFunc: func(m *yamlviewport.Model) {
				m.SetPrinter(testPrinterWithSearch())
				basic(m)
				m.SetSearchTerm("name")
				m.SearchNext() // Navigate to second match.
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), cmp.Or(tc.width, 80), cmp.Or(tc.height, 30))
			tc.setupFunc(&m)

			golden.RequireEqual(t, m.View())
		})
	}
}

func TestViewModeSideBySide_Golden(t *testing.T) {
	t.Parallel()

	// The first two revisions end in a block that the second changes on
	// every line, and the third revision leaves the block out.
	rev1YAML := stringtest.JoinLF(modeRev1YAML, "extra:", "  key1: value1", "  key2: value2")
	rev2YAML := stringtest.JoinLF(modeRev2YAML, "extra:", "  key1: changed1", "  key2: changed2")

	// The sideBySide closure returns a setup func that adds a revision of
	// each doc and shows the diff at the revision index in diffMode in two
	// panes.
	sideBySide := func(index int, diffMode yamlviewport.DiffMode, docs ...string) func(m *yamlviewport.Model) {
		return func(m *yamlviewport.Model) {
			addRevisions(m, docs...)
			m.GotoRevision(index)
			m.SetDiffMode(diffMode)
			m.SetViewMode(yamlviewport.ViewModeSideBySide)
		}
	}

	// The diff of the first two revisions.
	basic := sideBySide(1, yamlviewport.DiffModeAdjacent, rev1YAML, rev2YAML)

	// The search closure returns a setup func that shows the same diff
	// with tagged search highlights, searches for term, and moves the
	// selection next matches ahead. The XML tags of the test styles take
	// columns. So its cases use a viewport wide enough that highlighted
	// lines fit on one row.
	search := func(term string, next int) func(m *yamlviewport.Model) {
		return func(m *yamlviewport.Model) {
			m.SetPrinter(testPrinterWithSearch())
			basic(m)
			m.SetSearchTerm(term)
			searchNext(m, next)
		}
	}

	type goldenTest struct {
		setupFunc func(m *yamlviewport.Model)
		// The viewport is 80 columns wide and 24 rows tall unless the case
		// sets width or height.
		width  int
		height int
	}

	tcs := map[string]goldenTest{
		"SideBySide": {
			setupFunc: basic,
		},
		"SideBySideNoChanges": {
			// Same content on both sides renders identical panes.
			setupFunc: sideBySide(1, yamlviewport.DiffModeAdjacent, rev1YAML, rev1YAML),
		},
		"SideBySideAtOrigin": {
			// Revision 0 does not show a diff, so it renders one time at
			// full width.
			setupFunc: sideBySide(0, yamlviewport.DiffModeAdjacent, rev1YAML, rev2YAML),
		},
		"SideBySideScrolled": {
			// The two panes scroll vertically together.
			setupFunc: func(m *yamlviewport.Model) {
				basic(m)
				m.SetYOffset(3)
			},
			height: 10,
		},
		"SideBySideDiffModeOrigin": {
			// DiffModeOrigin compares with the first revision.
			setupFunc: sideBySide(2, yamlviewport.DiffModeOrigin, rev1YAML, rev2YAML, modeRev3YAML),
		},
		"SideBySideDiffModeNone": {
			// DiffModeNone does not show a diff, so the revision renders
			// one time at full width.
			setupFunc: sideBySide(1, yamlviewport.DiffModeNone, rev1YAML, rev2YAML),
		},
		"SideBySideNarrow": {
			// A narrow viewport splits its width between the two panes.
			setupFunc: basic,
			width:     60,
			height:    16,
		},
		"SideBySideMinimal": {
			// At a width of 5, each pane takes (5-3)/2 = 1 column, the
			// least that renders content.
			setupFunc: basic,
			width:     5,
			height:    10,
		},
		"SideBySideMoreDeletions": {
			// With more deletions than insertions, the right pane gets
			// placeholders.
			setupFunc: sideBySide(1, yamlviewport.DiffModeAdjacent,
				stringtest.Input(`
					keep: start
					del1: a
					del2: b
					del3: c
					del4: d
					keep: end
				`),
				stringtest.Input(`
					keep: start
					ins1: x
					keep: end
				`),
			),
			height: 16,
		},
		"SideBySideMoreInsertions": {
			// With more insertions than deletions, the left pane gets
			// placeholders.
			setupFunc: sideBySide(1, yamlviewport.DiffModeAdjacent,
				stringtest.Input(`
					keep: start
					del1: a
					keep: end
				`),
				stringtest.Input(`
					keep: start
					ins1: w
					ins2: x
					ins3: y
					ins4: z
					keep: end
				`),
			),
			height: 16,
		},
		"SideBySideSearchNavigate": {
			// SearchNext moves the selection through both panes. "key"
			// matches on the changed key1 and key2 lines of both panes.
			// The matches run in row order, and the before pane comes
			// first within a row, so the third match is key2 in the before
			// pane.
			setupFunc: search("key", 2),
			width:     190,
		},
		"SideBySideSearchDeletedLine": {
			// The selected highlight shows on the deleted line, in the
			// before pane only.
			setupFunc: search("original", 0),
			width:     190,
		},
		"SideBySideSearchInsertedLine": {
			// The selected highlight shows on the inserted line, in the
			// after pane only.
			setupFunc: search("modified", 0),
			width:     190,
		},
		"SideBySideSearchBothSidesFirstSelected": {
			// The search term appears on both deleted and inserted lines.
			// The selection sits on the first match, in the before pane.
			setupFunc: search("name", 0),
			width:     190,
		},
		"SideBySideWrapAligned": {
			// The before pane wraps a long line that the after pane
			// replaced with a short one. The after pane gets blank rows so
			// each later line starts on the same row in both panes.
			setupFunc: sideBySide(1, yamlviewport.DiffModeAdjacent,
				stringtest.Input(`
					name: original
					description: "a long description that wraps inside a narrow pane"
					enabled: true
				`),
				stringtest.Input(`
					name: original
					description: short
					enabled: true
				`),
			),
			width:  50,
			height: 8,
		},
		"SideBySideSearchBothSidesSecondSelected": {
			// The search term appears on both deleted and inserted lines.
			// The selection sits on the second match, in the after pane.
			setupFunc: search("name", 1),
			width:     190,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), cmp.Or(tc.width, 80), cmp.Or(tc.height, 24))
			tc.setupFunc(&m)

			golden.RequireEqual(t, m.View())
		})
	}
}

func TestViewport_ViewMode(t *testing.T) {
	t.Parallel()

	rev1YAML := stringtest.Input(`
		name: original
		count: 10
		enabled: true
	`)

	rev2YAML := stringtest.Input(`
		name: modified
		count: 20
		enabled: true
	`)

	// Two revisions that differ in their last line alone, so the hunk
	// context decides how many of the lines above it show.
	fiveYAML := stringtest.Input(`
		first: one
		second: two
		third: three
		fourth: four
		fifth: five
	`)

	fiveChangedYAML := stringtest.Input(`
		first: one
		second: two
		third: three
		fourth: four
		fifth: changed
	`)

	// The hunks closure returns a setup func that shows the diff of two
	// revisions as hunks.
	hunks := func(before, after string) func(m *yamlviewport.Model) {
		return func(m *yamlviewport.Model) {
			addRevisions(m, before, after)
			m.SetViewMode(yamlviewport.ViewModeHunks)
		}
	}

	tcs := map[string]struct {
		setup  func(m *yamlviewport.Model)
		test   func(t *testing.T, m *yamlviewport.Model)
		width  int
		height int
	}{
		"DefaultViewModeIsFull": {
			width:  80,
			height: 24,
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				assert.Equal(t, yamlviewport.ViewModeFull, m.ViewMode())
			},
		},
		"HunksEmptyRevisions": {
			width:  80,
			height: 24,
			setup: func(m *yamlviewport.Model) {
				m.SetViewMode(yamlviewport.ViewModeHunks)
			},
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				// The viewport renders blank rows for empty content, so
				// the view does not hold a YAML key.
				assert.NotContains(t, m.View(), ":")
			},
		},
		"HunksZeroDimensions": {
			width:  0,
			height: 0,
			setup:  hunks(rev1YAML, rev2YAML),
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				assert.Empty(t, m.View())
			},
		},
		"HunksScrollingApplied": {
			width:  80,
			height: 3,
			setup:  hunks(rev1YAML, rev2YAML),
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				top := m.View()
				require.NotEmpty(t, top)

				// The hunk header, two deleted lines, and two inserted
				// lines make 6 rows, so the view scrolls.
				assert.Equal(t, 6, m.TotalRowCount())
				assert.Equal(t, 5, m.TotalLineCount())

				m.ScrollDown(1)
				assert.Equal(t, 1, m.YOffset())
				assert.NotEqual(t, top, m.View())

				m.GotoBottom()
				assert.Equal(t, 3, m.YOffset())
				assert.True(t, m.AtBottom())
				assert.Contains(t, m.View(), " enabled: true")
			},
		},
		"SetViewModeOutOfRange": {
			width:  80,
			height: 5,
			setup: func(m *yamlviewport.Model) {
				setRevision(m, yamltest.GenerateYAML(50))
				m.SetViewMode(yamlviewport.ViewMode(7))
			},
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				// An undefined mode falls back to the default.
				assert.Equal(t, yamlviewport.ViewModeFull, m.ViewMode())

				// The mode already set, or an undefined one that falls
				// back to it, leaves the view where it is.
				m.SetYOffset(10)
				m.SetViewMode(yamlviewport.ViewModeFull)
				assert.Equal(t, 10, m.YOffset())

				m.SetViewMode(yamlviewport.ViewMode(-1))
				assert.Equal(t, yamlviewport.ViewModeFull, m.ViewMode())
				assert.Equal(t, 10, m.YOffset())
			},
		},
		"ToggleCyclesThroughHunks": {
			width:  80,
			height: 24,
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.ToggleViewMode()
				assert.Equal(t, yamlviewport.ViewModeHunks, m.ViewMode())

				m.ToggleViewMode()
				assert.Equal(t, yamlviewport.ViewModeSideBySide, m.ViewMode())

				m.ToggleViewMode()
				assert.Equal(t, yamlviewport.ViewModeFull, m.ViewMode())
			},
		},
		"SetHunkContextRebuildsHunks": {
			width:  80,
			height: 24,
			setup:  hunks(fiveYAML, fiveChangedYAML),
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				// Three context lines, the deleted line, and the inserted
				// line.
				assert.Equal(t, 5, m.TotalLineCount())

				m.SetHunkContext(0)
				assert.Equal(t, 0, m.HunkContext())
				assert.Equal(t, 2, m.TotalLineCount())
				assert.NotContains(t, m.View(), "fourth")

				m.SetHunkContext(-1)
				assert.Equal(t, 0, m.HunkContext())
			},
		},
		"HunksSearchStaysInsideHunks": {
			width:  80,
			height: 5,
			setup: func(m *yamlviewport.Model) {
				m.SetHunkContext(1)
				hunks(fiveYAML, fiveChangedYAML)(m)
			},
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				// One context line, the deleted line, and the inserted
				// line.
				assert.Equal(t, 3, m.TotalLineCount())

				// "first" is in the diff but outside every hunk.
				m.SetSearchTerm("first")
				assert.Equal(t, 0, m.SearchCount())

				m.SetSearchTerm("fifth")
				assert.Equal(t, 2, m.SearchCount())
				assert.Equal(t, 0, m.YOffset())
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), tc.width, tc.height)

			if tc.setup != nil {
				tc.setup(&m)
			}

			tc.test(t, &m)
		})
	}
}

func TestViewport_CopiesKeepTheirRevisions(t *testing.T) {
	t.Parallel()

	rev := func(name string) *niceyaml.Source {
		return niceyaml.NewSourceFromString("key: "+name+"\n", niceyaml.WithName(name))
	}

	m := yamlviewport.New()
	for _, name := range []string{"a", "b", "c"} {
		m.AppendRevision(rev(name))
	}

	// A Model is a value, so a copy must keep its own history when either
	// side adds a revision afterward.
	snap := m
	m.AppendRevision(rev("d"))
	snap.AppendRevision(rev("e"))

	assert.Equal(t, []string{"a", "b", "c", "d"}, m.RevisionNames())
	assert.Equal(t, []string{"a", "b", "c", "e"}, snap.RevisionNames())

	// A swap in one of them does not change the other either.
	snap = m
	m.ReplaceRevision(1, rev("f"))
	snap.ReplaceRevision(2, rev("g"))

	assert.Equal(t, []string{"a", "f", "c", "d"}, m.RevisionNames())
	assert.Equal(t, []string{"a", "b", "g", "d"}, snap.RevisionNames())
}

func TestViewport_CopiesRenderConcurrently(t *testing.T) {
	t.Parallel()

	// A copy shares the row counts of the Model that it copied until a
	// layout change gives it its own. A new revision leaves those counts
	// empty, so copies that read the layout at the same time all fill the
	// same counts.
	tcs := map[string]struct {
		setup func(m *yamlviewport.Model)
		read  func(m yamlviewport.Model) string
	}{
		"view": {
			read: func(m yamlviewport.Model) string { return m.View() },
		},
		"view side by side": {
			setup: func(m *yamlviewport.Model) { m.SetViewMode(yamlviewport.ViewModeSideBySide) },
			read:  func(m yamlviewport.Model) string { return m.View() },
		},
		"scroll then view": {
			read: func(m yamlviewport.Model) string {
				m.SetYOffset(2)

				return m.View()
			},
		},
		"total row count": {
			read: func(m yamlviewport.Model) string { return fmt.Sprint(m.TotalRowCount()) },
		},
		"horizontal scroll bound": {
			setup: func(m *yamlviewport.Model) { m.SetWordWrap(false) },
			read: func(m yamlviewport.Model) string {
				m.SetXOffset(math.MaxInt)

				return fmt.Sprint(m.XOffset())
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			newModel := func() yamlviewport.Model {
				m := testModel(printer.New(), 20, 3)
				addRevisions(
					&m,
					stringtest.LinesLF("a: 1", "b: 2"),
					stringtest.LinesLF("a: aaaa bbbb cccc dddd eeee", "b: 3", "c: 4"),
				)

				if tc.setup != nil {
					tc.setup(&m)
				}

				return m
			}

			// A Model of its own reads the same layout alone.
			want := tc.read(newModel())

			m := newModel()
			got := make([]string, 4)

			var wg sync.WaitGroup

			for i := range got {
				wg.Go(func() { got[i] = tc.read(m) })
			}

			wg.Wait()

			for _, g := range got {
				assert.Equal(t, want, g)
			}
		})
	}
}

func TestViewport_ZeroValue(t *testing.T) {
	t.Parallel()

	// A Model not created with New does not have a printer. It renders
	// nothing and counts zero rows instead of panicking. Update passes
	// messages through.
	var m yamlviewport.Model

	m.SetHeight(3)
	m.SetWidth(20)
	setRevision(&m, "key: value\n")

	assert.Empty(t, m.View())

	assert.Equal(t, 0, m.YOffset())
	assert.Equal(t, 0, m.XOffset())
	assert.Equal(t, 1, m.TotalLineCount())
	assert.Equal(t, 0, m.TotalRowCount())
	assert.Equal(t, 0, m.VisibleLineCount())
	assert.Equal(t, 0, m.VisibleRowCount())
	assert.InDelta(t, 1.0, m.ScrollPercent(), 0.01)
	assert.InDelta(t, 1.0, m.HorizontalScrollPercent(), 0.01)
	assert.True(t, m.AtTop())
	assert.True(t, m.AtBottom())

	_, ok := m.HitAt(0, 0)
	assert.False(t, ok)
	assert.False(t, m.Reveal(yamlviewport.Hit{}))

	m.ScrollDown(1)
	m.PageDown()
	m.HalfPageDown()
	m.GotoBottom()
	m.ScrollRight(1)
	assert.Equal(t, 0, m.YOffset())
	assert.Equal(t, 0, m.XOffset())

	m.ScrollUp(1)
	m.PageUp()
	m.HalfPageUp()
	m.GotoTop()
	m.ScrollLeft(1)
	m.SetYOffset(1)
	assert.Equal(t, 0, m.YOffset())

	addRevision(&m, niceyaml.NewSourceFromString("key: other\n"))
	m.PreviousRevision()
	m.NextRevision()
	m.ToggleDiffMode()
	m.ToggleViewMode()
	m.ToggleWordWrap()
	assert.Equal(t, 0, m.YOffset())
	assert.Equal(t, 0, m.TotalRowCount())
	assert.Empty(t, m.View())

	// A zero Model does not have a searcher until SetSearcher runs. So it
	// does not find a match, and it does not panic on the nil one.
	for _, mode := range []yamlviewport.ViewMode{yamlviewport.ViewModeFull, yamlviewport.ViewModeSideBySide} {
		m.SetViewMode(mode)
		m.SetSearchTerm("key")
		m.SearchNext()
		m.SearchPrevious()

		assert.Equal(t, "key", m.SearchTerm())
		assert.Equal(t, 0, m.SearchCount())
		assert.Equal(t, -1, m.SearchIndex())
		assert.Equal(t, 0, m.YOffset())
		assert.Empty(t, m.View())
	}

	m, cmd := m.Update(tea.KeyPressMsg{Code: 'j'})
	assert.Nil(t, cmd)
	assert.Empty(t, m.View())
}

func TestViewport_ZeroValueSearchIndex(t *testing.T) {
	t.Parallel()

	// The stored index of a zero Model is 0. SearchIndex must still report
	// -1 until a search finds a match.
	tcs := map[string]struct {
		setup func(m *yamlviewport.Model)
	}{
		"untouched": {
			setup: func(*yamlviewport.Model) {},
		},
		"sized": {
			setup: func(m *yamlviewport.Model) {
				m.SetHeight(3)
				m.SetWidth(20)
			},
		},
		"empty search term": {
			setup: func(m *yamlviewport.Model) {
				m.SetSearchTerm("")
				m.SearchNext()
				m.SearchPrevious()
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var m yamlviewport.Model

			tc.setup(&m)

			assert.Equal(t, 0, m.SearchCount())
			assert.Equal(t, -1, m.SearchIndex())
		})
	}
}

func TestViewport_NilPrinterSelectsDefault(t *testing.T) {
	t.Parallel()

	// A Model without a printer renders a blank view and counts zero rows,
	// although its search counts matches. So a nil printer must select the
	// default one.
	setup := func(m *yamlviewport.Model) {
		m.SetWidth(40)
		m.SetHeight(5)
		setRevision(m, stringtest.LinesLF("a: 1", "b: foo", "c: foo"))
		m.SetSearchTerm("foo")
	}

	// The default printer draws the Charm theme in a box.
	ref := yamlviewport.New(yamlviewport.WithPrinter(
		printer.New(printer.WithStyles(theme.Charm()), printer.WithBox(true)),
	))
	setup(&ref)

	wantView := ref.View()
	wantRows := ref.TotalRowCount()

	tcs := map[string]struct {
		newModel func() yamlviewport.Model
	}{
		"WithPrinter(nil)": {
			newModel: func() yamlviewport.Model {
				return yamlviewport.New(yamlviewport.WithPrinter(nil))
			},
		},
		"SetPrinter(nil)": {
			newModel: func() yamlviewport.Model {
				m := yamlviewport.New(yamlviewport.WithPrinter(testPrinterWithColors()))
				m.SetPrinter(nil)

				return m
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := tc.newModel()
			setup(&m)

			assert.NotEmpty(t, m.View())
			assert.Equal(t, wantView, m.View())
			assert.Equal(t, wantRows, m.TotalRowCount())
			assert.Equal(t, 2, m.SearchCount())
		})
	}
}

// countingSearcher wraps a [finder.Finder] and counts its Load calls.
type countingSearcher struct {
	finder *finder.Finder
	loads  int
}

func (c *countingSearcher) Load(lines line.Sequence) yamlviewport.Index {
	c.loads++

	return c.finder.Load(lines)
}

func TestViewport_LayoutChangesKeepSearchIndex(t *testing.T) {
	t.Parallel()

	searcher := &countingSearcher{finder: finder.New()}
	m := testModel(testPrinter(), 80, 10, yamlviewport.WithSearcher(searcher))
	addRevisions(&m, alphaYAML, alphaTwiceYAML)

	m.SetSearchTerm("alpha")
	require.Equal(t, 2, m.SearchCount())
	require.Equal(t, 1, searcher.loads)

	// Printer, style, wrap, and dimension changes do not change the
	// content, so the searcher keeps its index and the matches survive.
	m.SetPrinter(testPrinterWithColors())
	m.SetContainerStyle(lipgloss.NewStyle().Padding(1))
	m.SetWordWrap(false)
	m.SetWidth(60)
	m.SetHeight(5)

	assert.Equal(t, 1, searcher.loads)
	assert.Equal(t, 2, m.SearchCount())
	assert.NotEmpty(t, m.View())

	// A revision change rebuilds the view and reloads the searcher.
	m.PreviousRevision()
	assert.Equal(t, 2, searcher.loads)
	assert.Equal(t, 1, m.SearchCount())
}

func TestViewport_UnchangedLayoutKeepsRowCache(t *testing.T) {
	t.Parallel()

	// A program might pass the current width on every window size message,
	// restyle the frame on every focus change, or push the value of its
	// search input on every update. A change that leaves the printer, the
	// pane width, and the search matches unchanged keeps the row counts.
	// So the next read lays out nothing. Without a diff, the full and
	// hunks view modes show the same lines at the same pane width.
	frame := normalBorder()

	tcs := map[string]struct {
		// Steps that run before the row counts fill, if any.
		setup  func(*yamlviewport.Model)
		change func(*yamlviewport.Model, *printer.Printer)
	}{
		"same width": {
			change: func(m *yamlviewport.Model, _ *printer.Printer) { m.SetWidth(m.Width()) },
		},
		"size and alignment on style": {
			change: func(m *yamlviewport.Model, _ *printer.Printer) {
				m.SetContainerStyle(frame.Width(10).MaxWidth(10).MaxHeight(4).Align(lipgloss.Center))
			},
		},
		"same word wrap": {
			change: func(m *yamlviewport.Model, _ *printer.Printer) { m.SetWordWrap(m.WordWrap()) },
		},
		"same container style": {
			change: func(m *yamlviewport.Model, _ *printer.Printer) { m.SetContainerStyle(m.ContainerStyle()) },
		},
		"border color only": {
			change: func(m *yamlviewport.Model, _ *printer.Printer) {
				m.SetContainerStyle(frame.BorderForeground(lipgloss.Color("#ff0000")))
			},
		},
		"same printer": {
			change: func(m *yamlviewport.Model, p *printer.Printer) { m.SetPrinter(p) },
		},
		"hunks view mode without diff": {
			change: func(m *yamlviewport.Model, _ *printer.Printer) { m.SetViewMode(yamlviewport.ViewModeHunks) },
		},
		"toggled view mode without diff": {
			change: func(m *yamlviewport.Model, _ *printer.Printer) { m.ToggleViewMode() },
		},
		"same search term": {
			setup: func(m *yamlviewport.Model) {
				m.SetSearchTerm("value")
				m.SearchNext()
			},
			change: func(m *yamlviewport.Model, _ *printer.Printer) { m.SetSearchTerm("value") },
		},
		"clear without search term": {
			change: func(m *yamlviewport.Model, _ *printer.Printer) { m.ClearSearch() },
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// The base style counts every piece of text that the printer
			// styles, which a layout of the view does for each line.
			renders := 0
			p := yamltest.NewPlainPrinter(printer.WithStyles(style.New(countingStyle(&renders))))

			m := testModel(p, 40, 10, yamlviewport.WithContainerStyle(frame))
			setRevision(&m, yamltest.GenerateYAML(50))

			if tc.setup != nil {
				tc.setup(&m)
			}

			m.SetYOffset(20)
			m.TotalRowCount()
			require.Positive(t, renders)

			index := m.SearchIndex()
			renders = 0

			tc.change(&m, p)
			m.TotalRowCount()

			assert.Zero(t, renders, "the row counts should come from the cache")
			assert.Equal(t, index, m.SearchIndex())
			assert.Equal(t, 20, m.YOffset())
		})
	}
}

func TestViewport_SideBySideLoadsSearcherOncePerContent(t *testing.T) {
	t.Parallel()

	// Side-by-side search indexes both panes, and like the unified view it
	// loads them once per change of content rather than on every
	// keystroke.
	searcher := &countingSearcher{finder: finder.New()}
	m := testModel(testPrinter(), 80, 10, yamlviewport.WithSearcher(searcher))
	addRevisions(&m, alphaYAML, alphaTwiceYAML)
	m.SetViewMode(yamlviewport.ViewModeSideBySide)

	for _, term := range []string{"a", "al", "alp", "alpha"} {
		m.SetSearchTerm(term)
	}

	assert.Equal(t, 2, searcher.loads, "one load per pane")
	assert.Equal(t, 2, m.SearchCount())

	// A revision change rebuilds the view and reloads the searcher: once
	// for the single first revision, then once per pane on the way back.
	m.PreviousRevision()
	m.NextRevision()
	assert.Equal(t, 5, searcher.loads)
}

// countingRevision wraps a [yamlviewport.Revision] and counts its View
// calls.
type countingRevision struct {
	yamlviewport.Revision

	views int
}

func (r *countingRevision) View() *line.View {
	r.views++

	return r.Revision.View()
}

// funcRevision is a [yamlviewport.Revision] whose View calls the func, so
// a nil one panics in View.
type funcRevision func() *line.View

func (funcRevision) Name() string { return "func" }

func (r funcRevision) View() *line.View { return r() }

func TestViewport_ViewModeReusesDiff(t *testing.T) {
	t.Parallel()

	docs := []string{
		threeYAML,
		stringtest.LinesLF("a: 1", "b: 20", "c: 3"),
		stringtest.LinesLF("a: 10", "b: 20", "c: 3", "d: 4"),
	}

	tcs := map[string]struct {
		// Steps that run on a viewport that holds a revision of each doc
		// and shows the diff at revision index 1.
		change func(m *yamlviewport.Model, revs []*countingRevision)
		// Indexes into docs of the revisions that the viewport holds after
		// change.
		history []int
		// Whether change reads the view of the revision on display again.
		reread bool
	}{
		"toggle view modes": {
			change: func(m *yamlviewport.Model, _ []*countingRevision) {
				m.ToggleViewMode()
				m.ToggleViewMode()
				m.ToggleViewMode()
			},
			history: []int{0, 1, 2},
		},
		"hunk context": {
			change: func(m *yamlviewport.Model, _ []*countingRevision) {
				m.SetViewMode(yamlviewport.ViewModeHunks)
				m.SetHunkContext(5)
			},
			history: []int{0, 1, 2},
		},
		"revision change": {
			change: func(m *yamlviewport.Model, _ []*countingRevision) {
				m.NextRevision()
				m.PreviousRevision()
			},
			history: []int{0, 1, 2},
			reread:  true,
		},
		"history replaced": {
			// The new history holds another revision at index 1, so the
			// diff at that index compares other content.
			change: func(m *yamlviewport.Model, revs []*countingRevision) {
				m.SetRevisions(revs[0], revs[2])
			},
			history: []int{0, 2},
			reread:  true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 80, 10)

			revs := make([]*countingRevision, len(docs))
			for i, doc := range docs {
				revs[i] = &countingRevision{Revision: niceyaml.NewSourceFromString(doc)}
				addRevision(&m, revs[i])
			}

			m.GotoRevision(1)

			for _, r := range revs {
				r.views = 0
			}

			tc.change(&m, revs)

			shown := revs[tc.history[m.RevisionIndex()]]
			if tc.reread {
				assert.Positive(t, shown.views)
			} else {
				for i, r := range revs {
					assert.Zero(t, r.views, "revision %d", i)
				}
			}

			want := testModel(testPrinter(), 80, 10)

			for _, i := range tc.history {
				addRevision(&want, niceyaml.NewSourceFromString(docs[i]))
			}

			want.GotoRevision(m.RevisionIndex())
			want.SetDiffMode(m.DiffMode())
			want.SetViewMode(m.ViewMode())
			want.SetHunkContext(m.HunkContext())

			assert.Equal(t, want.DiffStats(), m.DiffStats())
			assert.Equal(t, want.View(), m.View())
		})
	}
}

func TestViewport_SetRevisionsDiffsOnce(t *testing.T) {
	t.Parallel()

	m := testModel(testPrinter(), 80, 10)

	docs := make([]string, 5)
	revs := make([]*countingRevision, len(docs))
	batch := make([]yamlviewport.Revision, len(docs))

	for i := range docs {
		docs[i] = stringtest.LinesLF(fmt.Sprintf("a: %d", i), "b: 2")
		revs[i] = &countingRevision{
			Revision: niceyaml.NewSourceFromString(docs[i], niceyaml.WithName(fmt.Sprintf("v%d", i+1))),
		}
		batch[i] = revs[i]
	}

	m.SetRevisions(batch...)

	// Only the diff of the last revision against the one before it reads
	// views.
	for i, r := range revs[:3] {
		assert.Zero(t, r.views, "revision %d", i)
	}

	assert.Positive(t, revs[3].views)
	assert.Positive(t, revs[4].views)

	want := testModel(testPrinter(), 80, 10)
	addRevisions(&want, docs...)

	assert.Equal(t, want.RevisionNames(), m.RevisionNames())
	assert.Equal(t, want.DiffStats(), m.DiffStats())
	assert.Equal(t, want.View(), m.View())
}

func TestViewport_WithSearcher(t *testing.T) {
	t.Parallel()

	t.Run("custom searcher is used for search", func(t *testing.T) {
		t.Parallel()

		searcher := &countingSearcher{finder: finder.New()}
		m := testModel(testPrinter(), 80, 10, yamlviewport.WithSearcher(searcher))

		setRevision(&m, "key: value\n")

		m.SetSearchTerm("value")

		assert.Equal(t, "value", m.SearchTerm())
		assert.Positive(t, m.SearchCount())
		assert.Equal(t, 1, searcher.loads)
	})

	t.Run("WithFinder searches through the finder", func(t *testing.T) {
		t.Parallel()

		exact := finder.New(finder.Exact())
		m := testModel(testPrinter(), 80, 10, yamlviewport.WithFinder(exact))
		setRevision(&m, "key: Value\n")

		// The finder matches exactly, so the search is case-sensitive,
		// unlike the default finder.
		m.SetSearchTerm("value")
		assert.Equal(t, 0, m.SearchCount())

		m.SetSearchTerm("Value")
		assert.Equal(t, 1, m.SearchCount())
	})

	t.Run("a nil searcher or finder selects the default", func(t *testing.T) {
		t.Parallel()

		// An adapter around a nil finder is a non-nil Searcher, and a
		// search through it dereferences the finder. A Searcher that holds
		// a nil pointer also compares unequal to nil, and a search calls
		// Load on the pointer. So the constructor must select the default
		// searcher for both.
		tcs := map[string]yamlviewport.Option{
			"nil searcher":         yamlviewport.WithSearcher(nil),
			"nil finder":           yamlviewport.WithFinder(nil),
			"nil pointer searcher": yamlviewport.WithSearcher((*countingSearcher)(nil)),
		}

		for name, opt := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				m := testModel(testPrinter(), 80, 10, opt)
				setRevision(&m, "key: Value\n")

				// The default finder folds case.
				m.SetSearchTerm("value")
				assert.Equal(t, 1, m.SearchCount())
			})
		}
	})
}

func TestViewport_SetSearcher(t *testing.T) {
	t.Parallel()

	// Line 10 matches "value" exactly, and line 30 matches it only when
	// the search folds case.
	doc := yamltest.GenerateLines(40, "k%d: x")
	doc = replaceLine(doc, 10, "k10: value")
	doc = replaceLine(doc, 30, "k30: Value")

	exact := finder.New(finder.Exact())

	t.Run("a new searcher searches the term again", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]func(*yamlviewport.Model){
			"SetFinder":   func(m *yamlviewport.Model) { m.SetFinder(exact) },
			"SetSearcher": func(m *yamlviewport.Model) { m.SetSearcher(reverseSearcher{finder: exact}) },
		}

		for name, set := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				m := testModel(testPrinter(), 80, 5)
				setRevision(&m, doc)
				m.SetSearchTerm("value")
				require.Equal(t, 2, m.SearchCount())

				// The second match sits at line 30, so the view scrolls
				// away from the first.
				m.SearchNext()
				require.Equal(t, 1, m.SearchIndex())

				set(&m)

				// The search starts again at the first match of the new
				// searcher and scrolls to it, as on a fresh Model.
				want := testModel(testPrinter(), 80, 5, yamlviewport.WithFinder(exact))
				setRevision(&want, doc)
				want.SetSearchTerm("value")

				assert.Equal(t, "value", m.SearchTerm())
				assert.Equal(t, 1, m.SearchCount())
				assert.Equal(t, 0, m.SearchIndex())
				assert.Equal(t, want.YOffset(), m.YOffset())
				assert.Equal(t, want.TotalRowCount(), m.TotalRowCount())
				assert.Equal(t, want.View(), m.View())
			})
		}
	})

	t.Run("the search starts again at the first match", func(t *testing.T) {
		t.Parallel()

		// Every searcher finds "value" on the keys k10, k20, and k30, so
		// the second match is still a match after the call.
		same := yamltest.GenerateLines(40, "k%d: x")
		for _, i := range []int{10, 20, 30} {
			same = replaceLine(same, i, fmt.Sprintf("k%d: value", i))
		}

		tcs := map[string]func(*yamlviewport.Model){
			"another finder":    func(m *yamlviewport.Model) { m.SetFinder(exact) },
			"the default again": func(m *yamlviewport.Model) { m.SetFinder(nil) },
		}

		for name, set := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				m := testModel(testPrinter(), 80, 5)
				setRevision(&m, same)
				m.SetSearchTerm("value")
				require.Equal(t, 3, m.SearchCount())

				m.SearchNext()
				require.Equal(t, 1, m.SearchIndex())

				set(&m)

				want := testModel(testPrinter(), 80, 5)
				setRevision(&want, same)
				want.SetSearchTerm("value")

				assert.Equal(t, 3, m.SearchCount())
				assert.Equal(t, 0, m.SearchIndex())
				assert.Equal(t, want.YOffset(), m.YOffset())
				assert.Equal(t, want.View(), m.View())
			})
		}
	})

	t.Run("the row counts follow the new matches", func(t *testing.T) {
		t.Parallel()

		// Both highlight styles widen the text that they style, so the
		// lines whose matches change take a new number of rows and a new
		// width. The default finder matches all four words of a line, and
		// the exact one matches two. Lines 2, 5, and 8 match only the
		// default finder, so the switch to the exact one drops every match
		// on them.
		widen := bracketStyle("<<", ">>")
		p := yamltest.NewPlainPrinter(printer.WithStyles(highlightStyles(widen, widen)))

		before := yamltest.GenerateLines(12, "k%d: aaaa AAAA aaaa AAAA")
		for _, i := range []int{2, 5, 8} {
			before = replaceLine(before, i, fmt.Sprintf("k%d: AAAA AAAA AAAA AAAA", i))
		}

		after := replaceLine(before, 3, "k3: changed")

		tcs := map[string]struct {
			viewMode yamlviewport.ViewMode
			widths   []int
			wrap     bool
		}{
			"unified wrapped": {
				viewMode: yamlviewport.ViewModeFull,
				widths:   []int{13, 14, 15, 16, 17, 18, 20, 24},
				wrap:     true,
			},
			"unified unwrapped": {
				viewMode: yamlviewport.ViewModeFull,
				widths:   []int{16},
			},
			"side by side wrapped": {
				viewMode: yamlviewport.ViewModeSideBySide,
				widths:   []int{30, 32, 34, 36, 38, 40, 42, 44, 46, 48},
				wrap:     true,
			},
			"side by side unwrapped": {
				viewMode: yamlviewport.ViewModeSideBySide,
				widths:   []int{34},
			},
		}

		for name, tc := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				for _, width := range tc.widths {
					m := testModel(p, width, 5)
					m.SetWordWrap(tc.wrap)
					addRevisions(&m, before, after)
					m.SetViewMode(tc.viewMode)
					m.SetSearchTerm("aaaa")

					_ = m.View()

					for step, f := range []*finder.Finder{exact, nil} {
						m.SetFinder(f)

						fresh := remeasured(m)
						msg := fmt.Sprintf("width %d, step %d", width, step)

						assert.Equal(t, fresh.TotalRowCount(), m.TotalRowCount(), msg)
						assert.Equal(t, maxXOffset(fresh), maxXOffset(m), msg)
						assert.Equal(t, fresh.View(), m.View(), msg)
					}
				}
			})
		}
	})

	t.Run("a nil searcher or finder selects the default", func(t *testing.T) {
		t.Parallel()

		tcs := map[string]func(*yamlviewport.Model){
			"nil searcher":         func(m *yamlviewport.Model) { m.SetSearcher(nil) },
			"nil finder":           func(m *yamlviewport.Model) { m.SetFinder(nil) },
			"nil pointer searcher": func(m *yamlviewport.Model) { m.SetSearcher((*countingSearcher)(nil)) },
		}

		for name, set := range tcs {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				m := testModel(testPrinter(), 80, 5, yamlviewport.WithFinder(exact))
				setRevision(&m, doc)
				m.SetSearchTerm("value")
				require.Equal(t, 1, m.SearchCount())

				// The default finder folds case.
				set(&m)
				assert.Equal(t, 2, m.SearchCount())
				assert.Equal(t, 0, m.SearchIndex())
			})
		}
	})

	t.Run("the same searcher loads the content again", func(t *testing.T) {
		t.Parallel()

		// A searcher whose matches depend on state that the parent
		// changes refreshes when the parent passes it again.
		searcher := &countingSearcher{finder: finder.New()}
		m := testModel(testPrinter(), 80, 5, yamlviewport.WithSearcher(searcher))
		setRevision(&m, doc)
		m.SetSearchTerm("value")
		require.Equal(t, 1, searcher.loads)
		require.Equal(t, 2, m.SearchCount())

		searcher.finder = exact
		m.SetSearcher(searcher)

		assert.Equal(t, 2, searcher.loads)
		assert.Equal(t, 1, m.SearchCount())
	})

	t.Run("side by side loads both panes", func(t *testing.T) {
		t.Parallel()

		searcher := &countingSearcher{finder: exact}
		m := testModel(testPrinter(), 80, 5)
		addRevisions(&m, alphaYAML, alphaTwiceYAML)
		m.SetViewMode(yamlviewport.ViewModeSideBySide)
		m.SetSearchTerm("alpha")
		require.Equal(t, 2, m.SearchCount())

		m.SetSearcher(searcher)

		assert.Equal(t, 2, searcher.loads, "one load per pane")
		assert.Equal(t, 2, m.SearchCount())
		assert.Equal(t, yamlviewport.ViewModeSideBySide, m.ViewMode())
		assert.Equal(t, 1, m.RevisionIndex())
	})

	t.Run("without a term the searcher waits for one", func(t *testing.T) {
		t.Parallel()

		searcher := &countingSearcher{finder: exact}
		m := testModel(testPrinter(), 80, 5)
		setRevision(&m, doc)
		m.SetYOffset(20)

		m.SetSearcher(searcher)

		assert.Zero(t, searcher.loads)
		assert.Equal(t, 20, m.YOffset())
		assert.Equal(t, -1, m.SearchIndex())

		m.SetSearchTerm("value")
		assert.Equal(t, 1, searcher.loads)
		assert.Equal(t, 1, m.SearchCount())
	})

	t.Run("a zero Model searches after the call", func(t *testing.T) {
		t.Parallel()

		// A zero Model does not have a searcher, so it does not match any
		// term until SetSearcher gives it one.
		var m yamlviewport.Model

		setRevision(&m, doc)
		m.SetSearchTerm("value")
		require.Equal(t, 0, m.SearchCount())

		m.SetSearcher(nil)

		assert.Equal(t, 2, m.SearchCount())
		assert.Equal(t, 0, m.SearchIndex())

		// The calls that move a highlight remeasure lines, which a Model
		// without a printer must survive.
		require.NotPanics(t, func() { m.SearchNext() })
		assert.Equal(t, 1, m.SearchIndex())

		require.NotPanics(t, func() { m.SearchPrevious() })
		assert.Equal(t, 0, m.SearchIndex())

		require.NotPanics(t, func() { m.SetSearchIndex(1) })
		assert.Equal(t, 1, m.SearchIndex())

		require.NotPanics(t, func() { m.SetSearcher(nil) })
		assert.Equal(t, 2, m.SearchCount())
		assert.Equal(t, 0, m.SearchIndex())

		require.NotPanics(t, func() { m.SetSearchTerm("no such text") })
		assert.Equal(t, 0, m.SearchCount())

		require.NotPanics(t, func() { m.SetSearchTerm("value") })
		assert.Equal(t, 2, m.SearchCount())

		require.NotPanics(t, func() { m.ClearSearch() })
		assert.Equal(t, 0, m.SearchCount())

		require.NotPanics(t, func() { _ = m.View() })
	})
}

// reverseSearcher wraps a [finder.Finder] in an Index that returns its
// matches in reverse document order.
type reverseSearcher struct {
	finder *finder.Finder
}

func (r reverseSearcher) Load(lines line.Sequence) yamlviewport.Index {
	return reverseIndex{index: r.finder.Load(lines)}
}

type reverseIndex struct {
	index *finder.Index
}

func (r reverseIndex) Find(search string) position.Ranges {
	matches := slices.Clone(r.index.Find(search))
	slices.Reverse(matches)

	return matches
}

func TestViewport_SearchOrdersIndexMatches(t *testing.T) {
	t.Parallel()

	// The first and last lines hold a match, and the second revision
	// changes a line between them.
	before := yamltest.GenerateLines(40, "k%d: x")
	before = replaceLine(before, 0, "k0: needle")
	before = replaceLine(before, 39, "k39: needle")
	after := replaceLine(before, 20, "k20: y")

	// An Index can return matches in any order, and every view mode steps
	// through them from the top of the document.
	tcs := map[string]yamlviewport.ViewMode{
		"full":         yamlviewport.ViewModeFull,
		"side by side": yamlviewport.ViewModeSideBySide,
	}

	for name, mode := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 80, 5, yamlviewport.WithSearcher(reverseSearcher{finder: finder.New()}))
			addRevisions(&m, before, after)
			m.SetViewMode(mode)

			m.SetSearchTerm("needle")
			require.Equal(t, 2, m.SearchCount())
			assert.Equal(t, 0, m.SearchIndex())
			assert.Equal(t, 0, m.YOffset())
		})
	}
}

// indexSearcher is a [yamlviewport.Searcher] whose Load returns index,
// which might be nil or hold a nil pointer. It counts its Load calls.
type indexSearcher struct {
	index yamlviewport.Index
	loads int
}

func (s *indexSearcher) Load(line.Sequence) yamlviewport.Index {
	s.loads++

	return s.index
}

// ptrIndex is a [yamlviewport.Index] that finds the same ranges for every
// term. Find reads its receiver, so a call through a nil *ptrIndex panics.
type ptrIndex struct {
	matches position.Ranges
}

func (i *ptrIndex) Find(string) position.Ranges {
	return i.matches
}

func TestViewport_SearchLaysOutOnlyHighlightedLines(t *testing.T) {
	t.Parallel()

	rng := func(startLine, startCol, endLine, endCol int) position.Range {
		return position.NewRange(position.New(startLine, startCol), position.New(endLine, endCol))
	}

	// A match that ends at column 0 of a later line highlights nothing on
	// that line. A move of the highlights lays out the same lines and
	// renders the same view as the match that ends at the width of the
	// line before.
	tcs := map[string]struct {
		matches position.Ranges
		want    position.Ranges
	}{
		"ends at column 0 of the next line": {
			matches: position.Ranges{rng(0, 0, 1, 0), rng(2, 0, 3, 0)},
			want:    position.Ranges{rng(0, 0, 0, 4), rng(2, 0, 2, 4)},
		},
		"runs across a line break": {
			matches: position.Ranges{rng(0, 3, 2, 0), rng(2, 3, 3, 0)},
			want:    position.Ranges{rng(0, 3, 1, 4), rng(2, 3, 2, 4)},
		},
	}

	// The run closure makes each change of the highlights in turn. It
	// returns how often the base style ran as each change laid out the
	// rows, and the view after each change. The highlight styles keep the
	// base transform and add an attribute of their own, so the view shows
	// which cells each highlight marks.
	run := func(matches position.Ranges) ([]int, []string) {
		renders := 0
		base := countingStyle(&renders)
		p := yamltest.NewPlainPrinter(printer.WithStyles(style.New(base,
			style.Set(kind.GenericHighlight, base.Underline(true)),
			style.Set(kind.GenericHighlightDim, base.Italic(true)),
		)))

		m := testModel(p, 40, 10, yamlviewport.WithSearcher(&indexSearcher{index: &ptrIndex{matches: matches}}))
		setRevision(&m, stringtest.LinesLF("a: 1", "b: 2", "c: 3", "d: 4"))
		m.TotalRowCount()

		steps := []func(){
			func() { m.SetSearchTerm("x") },
			m.SearchNext,
			m.ClearSearch,
		}

		var counts []int

		var views []string

		for _, step := range steps {
			renders = 0

			step()
			m.TotalRowCount()

			counts = append(counts, renders)
			views = append(views, m.View())
		}

		return counts, views
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			gotCounts, gotViews := run(tc.matches)
			wantCounts, wantViews := run(tc.want)

			assert.Equal(t, wantCounts, gotCounts)
			assert.Equal(t, wantViews, gotViews)
		})
	}
}

func TestViewport_NilIndexFindsNothing(t *testing.T) {
	t.Parallel()

	// A nil Index still counts as loaded, so typing a term loads each pane
	// once rather than on every keystroke. An Index holding a nil pointer
	// compares unequal to nil, and it finds nothing as a nil Index does.
	tcs := map[string]struct {
		index     yamlviewport.Index
		viewMode  yamlviewport.ViewMode
		wantLoads int
	}{
		"nil index/unified": {
			viewMode:  yamlviewport.ViewModeFull,
			wantLoads: 1,
		},
		"nil index/side by side": {
			viewMode:  yamlviewport.ViewModeSideBySide,
			wantLoads: 2,
		},
		"nil pointer index/unified": {
			index:     (*ptrIndex)(nil),
			viewMode:  yamlviewport.ViewModeFull,
			wantLoads: 1,
		},
		"nil pointer index/side by side": {
			index:     (*ptrIndex)(nil),
			viewMode:  yamlviewport.ViewModeSideBySide,
			wantLoads: 2,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			searcher := &indexSearcher{index: tc.index}
			m := testModel(testPrinter(), 80, 10, yamlviewport.WithSearcher(searcher))
			addRevisions(&m, "a: 1\n", "a: 2\n")
			m.SetViewMode(tc.viewMode)

			assert.NotPanics(t, func() { m.SetSearchTerm("a") })
			assert.Equal(t, 0, m.SearchCount())
			assert.Equal(t, -1, m.SearchIndex())

			for _, term := range []string{"ab", "abc", "abcd"} {
				m.SetSearchTerm(term)
			}

			assert.Equal(t, tc.wantLoads, searcher.loads)
		})
	}
}

func TestViewport_SideBySideSelectedMatch(t *testing.T) {
	t.Parallel()

	const (
		selected = "<genericHighlight>"
		dim      = "<genericHighlightDim>"
	)

	twoLines := stringtest.LinesLF("a: 1", "b: 2")
	withBlank := stringtest.LinesLF("a: 1", "", "b: 2")

	// The panes sit either side of a vertical bar. When the search steps
	// through every match, each view draws the selected highlight one
	// time. Each pane draws it as many times as it holds a match.
	tcs := map[string]struct {
		before    string
		after     string
		term      string
		wantLeft  int
		wantRight int
	}{
		"match on an inserted line": {
			// The diff pads the left pane opposite an inserted line with
			// an empty line that carries the default flag, the same flag
			// an equal line carries. A match selected on the inserted line
			// belongs to the right pane alone, so only the right pane
			// draws the selected highlight.
			before:    twoLines,
			after:     stringtest.LinesLF("a: 1", "find: me", "b: 2"),
			term:      "find",
			wantRight: 1,
		},
		// A term with a leading newline starts its match on the line
		// before the text. So on a blank inserted or deleted line, the
		// match in the other pane starts on the padding opposite it. Both
		// matches count.
		"match starting on padding opposite an inserted line": {
			before:    twoLines,
			after:     withBlank,
			term:      "\nb",
			wantLeft:  1,
			wantRight: 1,
		},
		"match starting on padding opposite a deleted line": {
			before:    withBlank,
			after:     twoLines,
			term:      "\nb",
			wantLeft:  1,
			wantRight: 1,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinterWithSearch(), 100, 8)
			addRevisions(&m, tc.before, tc.after)
			m.SetViewMode(yamlviewport.ViewModeSideBySide)

			m.SetSearchTerm(tc.term)
			require.Equal(t, tc.wantLeft+tc.wantRight, m.SearchCount())

			var leftCount, rightCount int

			for range m.SearchCount() {
				view := m.View()
				require.Equal(t, 1, strings.Count(view, selected))

				// Every other match draws the dim highlight.
				assert.Equal(t, m.SearchCount()-1, strings.Count(view, dim))

				left, right := selectedPanes(t, view)
				leftCount += strings.Count(left, selected)
				rightCount += strings.Count(right, selected)

				m.SearchNext()
			}

			assert.Equal(t, tc.wantLeft, leftCount)
			assert.Equal(t, tc.wantRight, rightCount)
		})
	}
}

func TestViewport_OffsetWithNoContentHeight(t *testing.T) {
	t.Parallel()

	// The offset is the index of the row at the top of the view. A content
	// area without height must not let it reach the row count itself, one
	// row past the last row of the view. The scroll percentage must still
	// reach 1 at the last row.
	tcs := map[string]struct {
		container lipgloss.Style
		height    int
		lines     int
	}{
		"no height": {
			container: lipgloss.NewStyle(),
			height:    0,
			lines:     20,
		},
		"frame as tall as height": {
			container: normalBorder(),
			height:    2,
			lines:     20,
		},
		"no height single row": {
			container: lipgloss.NewStyle(),
			height:    0,
			lines:     1,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 40, tc.height, yamlviewport.WithContainerStyle(tc.container))
			setRevision(&m, yamltest.GenerateYAML(tc.lines))

			require.Equal(t, tc.lines, m.TotalRowCount())

			m.GotoBottom()
			assert.Equal(t, m.TotalRowCount()-1, m.YOffset())
			assert.True(t, m.AtBottom())
			assert.InDelta(t, 1.0, m.ScrollPercent(), 0.01)

			m.SetYOffset(1000)
			assert.Equal(t, m.TotalRowCount()-1, m.YOffset())
		})
	}
}

func TestViewport_ScrollByExtremeSteps(t *testing.T) {
	t.Parallel()

	// A step past either end stops at that end, however large the step is.
	tcs := map[string]struct {
		scroll   func(m *yamlviewport.Model)
		vertical bool
		wantEnd  bool
	}{
		"down by MaxInt": {
			scroll:   func(m *yamlviewport.Model) { m.ScrollDown(math.MaxInt) },
			vertical: true,
			wantEnd:  true,
		},
		"up by MinInt": {
			scroll:   func(m *yamlviewport.Model) { m.ScrollUp(math.MinInt) },
			vertical: true,
			wantEnd:  true,
		},
		"up by MaxInt": {
			scroll:   func(m *yamlviewport.Model) { m.ScrollUp(math.MaxInt) },
			vertical: true,
		},
		"down by MinInt": {
			scroll:   func(m *yamlviewport.Model) { m.ScrollDown(math.MinInt) },
			vertical: true,
		},
		"wheel down by MaxInt": {
			scroll: func(m *yamlviewport.Model) {
				m.MouseWheelDelta = math.MaxInt
				*m, _ = m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
			},
			vertical: true,
			wantEnd:  true,
		},
		"right by MaxInt": {
			scroll:  func(m *yamlviewport.Model) { m.ScrollRight(math.MaxInt) },
			wantEnd: true,
		},
		"left by MinInt": {
			scroll:  func(m *yamlviewport.Model) { m.ScrollLeft(math.MinInt) },
			wantEnd: true,
		},
		"left by MaxInt": {
			scroll: func(m *yamlviewport.Model) { m.ScrollLeft(math.MaxInt) },
		},
		"right by MinInt": {
			scroll: func(m *yamlviewport.Model) { m.ScrollRight(math.MinInt) },
		},
		"wheel right by MaxInt": {
			scroll: func(m *yamlviewport.Model) {
				m.SetHorizontalStep(math.MaxInt)

				*m, _ = m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelRight})
			},
			wantEnd: true,
		},
	}

	src := "long: " + strings.Repeat("x", 200) + "\n" + yamltest.GenerateYAML(50)

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 40, 5)
			m.SetWordWrap(false)
			setRevision(&m, src)
			m.SetYOffset(10)
			m.SetXOffset(10)

			offset := func(m *yamlviewport.Model) int {
				if tc.vertical {
					return m.YOffset()
				}

				return m.XOffset()
			}

			// A copy finds the far end without scrolling m.
			far := m
			far.SetYOffset(math.MaxInt)
			far.SetXOffset(math.MaxInt)
			require.Greater(t, offset(&far), offset(&m))

			want := 0
			if tc.wantEnd {
				want = offset(&far)
			}

			tc.scroll(&m)

			assert.Equal(t, want, offset(&m))
		})
	}
}

func TestViewport_WrapKeepsFrameOfOverflowingRow(t *testing.T) {
	t.Parallel()

	// An annotation column past the end of a short line keeps its cell
	// even past the wrap width. The printer moves the message within the
	// width, but it keeps the "^" marker in that cell. So the row of the
	// marker runs past the pane with wrap on.
	//
	// The viewport must cut such a row itself. When the content area
	// truncates the row instead, every row of the window loses its right
	// border. Horizontal scrolling must also reach the marker.
	const width = 40

	tcs := map[string]struct {
		// The columns of the container's right border.
		cols []int
		mode yamlviewport.ViewMode
	}{
		"full": {
			cols: []int{width - 1},
		},
		"side by side": {
			// Two panes of 18 columns either side of a 4-column separator.
			cols: []int{17, width - 1},
			mode: yamlviewport.ViewModeSideBySide,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// The lines fill the pane, so every row of the view is a row
			// of the frame.
			source := niceyaml.NewSourceFromString(stringtest.LinesLF(
				"a: 1", "k: v", "c: 3", "d: 4", "e: 5", "f: 6", "g: 7", "h: 8", "i: 9", "j: 10",
			))
			view := source.View()
			view.AnnotateLine(1, line.Annotation{Content: "BAD", Placement: line.Below, Cols: position.NewSpan(50, 50)})

			p := testPrinterWithLineNumbers().With(
				printer.WithContainerStyle(normalBorder()),
			)
			m := testModel(p, width, 10)
			m.SetViewMode(tc.mode)

			// A diff of the revision with itself shows two panes in
			// side-by-side mode.
			revision := yamlviewport.NewRevision(source.Name(), view)
			m.SetRevisions(revision, revision)
			require.True(t, m.WordWrap())

			out := m.View()
			requireFrame(t, &m, nil, tc.cols)
			assert.NotContains(t, out, "^")
			assert.Less(t, m.HorizontalScrollPercent(), 1.0)

			m.SetXOffset(1000)
			assert.Positive(t, m.XOffset())
			assert.InDelta(t, 1.0, m.HorizontalScrollPercent(), 0.01)

			out = m.View()
			requireFrame(t, &m, nil, tc.cols)
			assert.Contains(t, out, "^")

			// Wrapped content fits the width, so moving to a search match
			// returns the view to its first column.
			m.SetSearchTerm("a")
			assert.Equal(t, 0, m.XOffset())
		})
	}
}

func TestViewport_HorizontalScrollReachesEnd(t *testing.T) {
	t.Parallel()

	// A 42-column line and a 63-column one, both ending in END.
	short := "k: " + strings.Repeat("x", 36) + "END\n"
	long := "k: " + strings.Repeat("y", 57) + "END\n"

	// The maximum offset brings the last column of the widest rendered row
	// into view. The row is gutter plus content, the visible width is the
	// pane less the container frame, and in side-by-side mode both panes
	// count.
	tcs := map[string]struct {
		printer *printer.Printer
		setup   func(m *yamlviewport.Model)
		// The text at the end of the widest row, "END" when unset.
		tail    string
		width   int
		wantMax int
	}{
		"line number gutter": {
			printer: testPrinterWithLineNumbers(),
			width:   20,
			setup: func(m *yamlviewport.Model) {
				setRevision(m, short)
			},
			// Gutter 6 + content 42 - width 20.
			wantMax: 28,
		},
		"line number gutter and border": {
			printer: testPrinterWithLineNumbers().With(
				printer.WithContainerStyle(normalBorder()),
			),
			width: 20,
			setup: func(m *yamlviewport.Model) {
				setRevision(m, short)
			},
			// Gutter 6 + content 42 - (width 20 - border 2).
			wantMax: 30,
		},
		"side by side": {
			printer: testPrinter(),
			width:   60,
			setup: func(m *yamlviewport.Model) {
				before := strings.ReplaceAll(short, "x", "z")
				addRevisions(m, before, short)
				m.SetViewMode(yamlviewport.ViewModeSideBySide)
			},
			// Gutter 1 + content 42 - pane (60 - 3) / 2.
			wantMax: 15,
		},
		"side by side with a longer right pane": {
			printer: testPrinter(),
			width:   40,
			setup: func(m *yamlviewport.Model) {
				addRevisions(m, "k: short\n", long)
				m.SetViewMode(yamlviewport.ViewModeSideBySide)
			},
			// Gutter 1 + content 63 - pane (40 - 3) / 2.
			wantMax: 46,
		},
		"wide characters": {
			printer: testPrinterWithLineNumbers(),
			width:   21,
			setup: func(m *yamlviewport.Model) {
				setRevision(m, "k: "+strings.Repeat("\u65e5", 20)+"END\n")
			},
			// Gutter 6 plus content 46 cells, minus width 21. Each wide
			// glyph takes two cells, so a rune count leaves END out of
			// reach.
			wantMax: 31,
		},
		"hunk header wider than content": {
			printer: testPrinter(),
			width:   14,
			setup: func(m *yamlviewport.Model) {
				addRevisions(m, threeYAML, threeChangedYAML)
				m.SetViewMode(yamlviewport.ViewModeHunks)
			},
			// Gutter 1 + hunk header 15 - width 14. The header is an
			// annotation row wider than any line of the hunk.
			tail:    "+1,3 @@",
			wantMax: 2,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(tc.printer, tc.width, 5)
			m.SetWordWrap(false)
			tc.setup(&m)

			assert.InDelta(t, 0.0, m.HorizontalScrollPercent(), 0.01)

			tail := cmp.Or(tc.tail, "END")

			m.SetXOffset(1000)
			assert.Equal(t, tc.wantMax, m.XOffset())
			assert.InDelta(t, 1.0, m.HorizontalScrollPercent(), 0.01)
			assert.Contains(t, m.View(), tail)

			// One column short of the end cuts the last letter.
			m.SetXOffset(tc.wantMax - 1)
			assert.Less(t, m.HorizontalScrollPercent(), 1.0)
			assert.NotContains(t, m.View(), tail)
		})
	}
}

func TestViewport_SideBySidePanesShareGutterWidth(t *testing.T) {
	t.Parallel()

	// The before revision numbers its gutter for five digits and the after
	// revision for two. But the panes cut at one shared horizontal offset,
	// so they need one gutter width. Sized per pane, the narrower gutter
	// runs out first and the panes show different columns of the same
	// line.
	//
	// A first line long enough to scroll past the widest gutter.
	first := "k0: " + strings.Repeat("0123456789", 4)
	before := replaceLine(yamltest.GenerateLines(10005, "k%d: v"), 0, first)

	m := testModel(testPrinterWithLineNumbers(), 60, 5)
	m.SetWordWrap(false)
	addRevisions(&m, before, stringtest.LinesLF(first, "last: v"))
	m.SetViewMode(yamlviewport.ViewModeSideBySide)

	m.SetXOffset(7)
	require.Equal(t, 7, m.XOffset())

	// The first line is equal in both revisions, so both panes show it
	// from the same column.
	left, right := panes(t, firstRow(m.View()))
	assert.Equal(t, strings.TrimSpace(left), strings.TrimSpace(right))
	assert.Contains(t, left, "k0: ")
}

func TestViewport_SideBySideWithoutDiff(t *testing.T) {
	t.Parallel()

	// A view mode presents a diff. Without one, side-by-side mode renders
	// the revision one time at full width, as full mode does. HitAt maps
	// each cell as full mode does.
	tcs := map[string]struct {
		setup func(m *yamlviewport.Model)
	}{
		"single revision": {
			setup: func(m *yamlviewport.Model) {
				setRevision(m, wrapYAML)
			},
		},
		"first revision": {
			setup: func(m *yamlviewport.Model) {
				addRevisions(m, wrapYAML, threeYAML)
				m.GotoRevision(0)
			},
		},
		"diff mode none": {
			setup: func(m *yamlviewport.Model) {
				addRevisions(m, threeYAML, wrapYAML)
				m.SetDiffMode(yamlviewport.DiffModeNone)
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			full := testModel(testPrinterWithLineNumbers(), 40, 6)
			tc.setup(&full)
			require.False(t, full.ShowingDiff())

			m := testModel(testPrinterWithLineNumbers(), 40, 6)
			tc.setup(&m)
			m.SetYOffset(2)
			m.SetViewMode(yamlviewport.ViewModeSideBySide)

			// SetViewMode stores the mode and does not move the view.
			assert.Equal(t, yamlviewport.ViewModeSideBySide, m.ViewMode())
			assert.Equal(t, 2, m.YOffset())

			full.SetYOffset(2)

			assert.Equal(t, full.View(), m.View())
			assert.NotContains(t, m.View(), "│")
			assert.Equal(t, full.TotalRowCount(), m.TotalRowCount())
			assert.Equal(t, hitMap(&full), hitMap(&m))
		})
	}
}

func TestViewport_SideBySideAppliesWhenDiffShows(t *testing.T) {
	t.Parallel()

	// The mode set without a diff takes effect when the viewport moves to
	// a revision that shows one.
	m := testModel(testPrinterWithLineNumbers(), 40, 4)
	addRevisions(&m, stringtest.LinesLF("name: app", "replicas: 3"))
	m.ToggleViewMode()
	m.ToggleViewMode()
	require.Equal(t, yamlviewport.ViewModeSideBySide, m.ViewMode())

	assert.Equal(t, stringtest.JoinLF(
		"   1  name: app",
		"   2  replicas: 3",
	), plainRows(&m))

	addRevisions(&m, stringtest.LinesLF("name: app", "replicas: 5"))
	require.True(t, m.ShowingDiff())

	left, right := panes(t, firstRow(m.View()))
	assert.Contains(t, left, "name: app")
	assert.Contains(t, right, "name: app")

	m.GotoRevision(0)
	assert.NotContains(t, m.View(), "│")
}

func TestViewport_SideBySideSearchCountsEqualLineOnce(t *testing.T) {
	t.Parallel()

	// Both panes show the equal line "bar: b", but its match counts once.
	// TestViewport_ClearSearchSideBySide counts a match on each side of a
	// changed line.
	m := testModel(testPrinter(), 80, 24)
	addRevisions(&m, stringtest.JoinLF("foo: a", "bar: b"), stringtest.JoinLF("foo: c", "bar: b"))
	m.GotoRevision(1)
	m.SetViewMode(yamlviewport.ViewModeSideBySide)
	m.SetSearchTerm("bar")

	assert.Equal(t, 1, m.SearchCount())
}

func TestViewport_DoesNotMutateSource(t *testing.T) {
	t.Parallel()

	m := testModel(testPrinter(), 80, 10)

	source := niceyaml.NewSourceFromString("key: value\n")

	m.SetRevisions(source)
	m.SetSearchTerm("value")
	require.Positive(t, m.SearchCount())

	_ = m.View()

	m.SetSearchTerm("")

	_ = m.View()

	// Search highlighting never reaches a fresh view of the caller's
	// Source.
	assert.Empty(t, source.View().Overlays(0))
}

func TestViewport_RevisionOverPartOfTheSource(t *testing.T) {
	t.Parallel()

	// A view over part of a source keeps the indices of the source. So the
	// viewport windows it by those indices. A search covers the whole
	// source but keeps the matches on the lines that the view holds.
	p := testPrinterWithSearch().With(printer.WithGutter(printer.LineNumberGutter()))

	m := testModel(p, 80, 2)

	source := niceyaml.NewSourceFromString(stringtest.Input(`
		a: item
		b: two
		c: item
		d: four
		e: item
		f: six
	`), niceyaml.WithName("part"))

	m.SetRevisions(yamlviewport.NewRevision(source.Name(), source.View().Slice(position.NewSpan(2, 5))))

	out := m.View()

	assert.Contains(t, out, "3 c: item")
	assert.Contains(t, out, "4 d: four")
	assert.NotContains(t, out, "a: item")
	assert.NotContains(t, out, "e: item")

	m.ScrollDown(1)

	out = m.View()

	assert.Contains(t, out, "4 d: four")
	assert.Contains(t, out, "5 e: item")
	assert.NotContains(t, out, "f: six")

	// The source holds three matches, and the view two of them.
	m.SetSearchTerm("item")

	assert.Equal(t, 2, m.SearchCount())
	assert.Equal(t, 0, m.SearchIndex())

	m.GotoTop()

	out = m.View()

	assert.Contains(t, out, "3 c: <genericHighlight>item</genericHighlight>")

	m.SearchNext()

	out = m.View()

	assert.Contains(t, out, "5 e: <genericHighlight>item</genericHighlight>")
	assert.Equal(t, 1, m.SearchIndex())
}

func TestViewport_RevisionKeepsDecoration(t *testing.T) {
	t.Parallel()

	p := yamltest.NewPlainPrinter(
		printer.WithStyles(yamltest.NewXMLStyles(yamltest.XMLStyleInclude(kind.GenericHighlight, kind.GenericError))),
	)

	m := testModel(p, 80, 10)

	source := niceyaml.NewSourceFromString(
		stringtest.LinesLF("key: value", "other: thing"),
		niceyaml.WithName("marked"),
	)
	view := source.View()
	view.AnnotateLine(0, line.Annotation{Content: "note", Placement: line.Below})
	view.AddOverlay(kind.GenericError, yamltest.LineRange(1, 0, 5))

	m.SetRevisions(yamlviewport.NewRevision(source.Name(), view))
	assert.Equal(t, "marked", m.RevisionName())

	// The marks that the caller added show as they are.
	out := m.View()

	assert.Contains(t, out, "^ note")
	assert.Contains(t, out, "<genericError>other</genericError>")

	// Search highlights sit beside the marks rather than replacing them.
	m.SetSearchTerm("value")

	out = m.View()

	assert.Contains(t, out, "<genericHighlight>value</genericHighlight>")
	assert.Contains(t, out, "^ note")
	assert.Contains(t, out, "<genericError>other</genericError>")

	// Clearing the search keeps the marks.
	m.ClearSearch()

	out = m.View()

	assert.NotContains(t, out, "genericHighlight")
	assert.Contains(t, out, "^ note")
	assert.Contains(t, out, "<genericError>other</genericError>")

	// The caller's view never changes.
	assert.Empty(t, view.Overlays(0))
	assert.Len(t, view.Overlays(1), 1)
}

func TestViewport_RevisionIgnoresLaterMarks(t *testing.T) {
	t.Parallel()

	// A mark that the caller adds after setting the revision shows after
	// the caller passes the revision to ReplaceRevision. No search action
	// brings it in sooner.
	tcs := map[string]struct {
		act func(*yamlviewport.Model)
	}{
		"new term": {
			act: func(m *yamlviewport.Model) { m.SetSearchTerm("other") },
		},
		"term without match": {
			act: func(m *yamlviewport.Model) { m.SetSearchTerm("zzz") },
		},
		"same term": {
			act: func(m *yamlviewport.Model) { m.SetSearchTerm("value") },
		},
		"search next": {
			act: func(m *yamlviewport.Model) { m.SearchNext() },
		},
		"search previous": {
			act: func(m *yamlviewport.Model) { m.SearchPrevious() },
		},
		"clear search": {
			act: func(m *yamlviewport.Model) { m.ClearSearch() },
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			p := yamltest.NewPlainPrinter(
				printer.WithStyles(yamltest.NewXMLStyles(yamltest.XMLStyleInclude(kind.GenericHighlight))),
			)

			m := testModel(p, 80, 10)

			source := niceyaml.NewSourceFromString(
				stringtest.LinesLF("key: value", "other: value"),
				niceyaml.WithName(name),
			)
			view := source.View()

			m.SetRevisions(yamlviewport.NewRevision(name, view))
			m.SetSearchTerm("value")
			require.Equal(t, 2, m.SearchCount())

			_ = m.View()
			rows := m.TotalRowCount()

			view.AnnotateLine(0, line.Annotation{Content: "late", Placement: line.Below})

			tc.act(&m)

			assert.NotContains(t, m.View(), "^ late")
			assert.Equal(t, rows, m.TotalRowCount())

			require.True(t, m.ReplaceRevision(0, yamlviewport.NewRevision(name, view)))

			assert.Contains(t, m.View(), "^ late")
			assert.Equal(t, rows+1, m.TotalRowCount())
		})
	}
}

// markedRevision returns a revision named name over doc. Each line in
// marks carries an error overlay on its key and an annotation below the
// key. The annotation reads name and the key, so a mark on screen names
// the revision that it came from.
func markedRevision(name, doc string, marks ...int) yamlviewport.Revision {
	view := niceyaml.NewSourceFromString(doc, niceyaml.WithName(name)).View()

	for _, i := range marks {
		field, _, _ := strings.Cut(view.Line(i).Content(), ":")

		view.AddOverlay(kind.GenericError, yamltest.LineRange(i, 0, len(field)))
		view.AnnotateLine(i, line.Annotation{
			Content:   name + " " + field,
			Placement: line.Below,
			Cols:      position.NewSpan(0, len(field)),
		})
	}

	return yamlviewport.NewRevision(name, view)
}

// markPrinter returns [testPrinter] with styles that show the text under
// an error overlay in upper case.
func markPrinter() *printer.Printer {
	upper := lipgloss.NewStyle().Transform(strings.ToUpper)

	return testPrinter().With(printer.WithStyles(
		style.New(lipgloss.NewStyle(), style.Set(kind.GenericError, upper)),
	))
}

// plainRows returns the rows of the view of m down to the last one that
// shows text, without their styling or the padding at the end of each.
func plainRows(m *yamlviewport.Model) string {
	return strings.TrimRight(stringtest.TrimLineEnds(ansi.Strip(m.View())), "\n")
}

func TestViewport_DiffKeepsMarks(t *testing.T) {
	t.Parallel()

	// Each revision marks the line that every revision changes, an
	// unchanged line beside it, and an unchanged line that a hunk context
	// of 1 leaves out.
	doc := func(replicas int) string {
		return stringtest.LinesLF(
			"name: app",
			fmt.Sprintf("replicas: %d", replicas),
			"port: 80",
			"mode: x",
			"image: old",
		)
	}

	// The viewport shows v3. A deleted line and every line of the left
	// pane carry the marks of the revision that the diff compares with.
	// That revision is v2 for an adjacent diff and v1 for a diff with the
	// origin. Every other line carries the marks of v3.
	tcs := map[string]struct {
		want     string
		diffMode yamlviewport.DiffMode
		viewMode yamlviewport.ViewMode
	}{
		"adjacent full": {
			diffMode: yamlviewport.DiffModeAdjacent,
			viewMode: yamlviewport.ViewModeFull,
			want: stringtest.JoinLF(
				" name: app",
				"-REPLICAS: 2",
				" ^^^^^^^^ v2 replicas",
				"+REPLICAS: 3",
				" ^^^^^^^^ v3 replicas",
				" PORT: 80",
				" ^^^^ v3 port",
				" mode: x",
				" IMAGE: old",
				" ^^^^^ v3 image",
			),
		},
		"adjacent hunks": {
			diffMode: yamlviewport.DiffModeAdjacent,
			viewMode: yamlviewport.ViewModeHunks,
			want: stringtest.JoinLF(
				" @@ -1,3 +1,3 @@",
				" name: app",
				"-REPLICAS: 2",
				" ^^^^^^^^ v2 replicas",
				"+REPLICAS: 3",
				" ^^^^^^^^ v3 replicas",
				" PORT: 80",
				" ^^^^ v3 port",
			),
		},
		"adjacent side by side": {
			diffMode: yamlviewport.DiffModeAdjacent,
			viewMode: yamlviewport.ViewModeSideBySide,
			want: stringtest.JoinLF(
				" name: app               │  name: app",
				"-REPLICAS: 2             │ +REPLICAS: 3",
				" ^^^^^^^^ v2 replicas    │  ^^^^^^^^ v3 replicas",
				" PORT: 80                │  PORT: 80",
				" ^^^^ v2 port            │  ^^^^ v3 port",
				" mode: x                 │  mode: x",
				" IMAGE: old              │  IMAGE: old",
				" ^^^^^ v2 image          │  ^^^^^ v3 image",
			),
		},
		"origin full": {
			diffMode: yamlviewport.DiffModeOrigin,
			viewMode: yamlviewport.ViewModeFull,
			want: stringtest.JoinLF(
				" name: app",
				"-REPLICAS: 1",
				" ^^^^^^^^ v1 replicas",
				"+REPLICAS: 3",
				" ^^^^^^^^ v3 replicas",
				" PORT: 80",
				" ^^^^ v3 port",
				" mode: x",
				" IMAGE: old",
				" ^^^^^ v3 image",
			),
		},
		"origin hunks": {
			diffMode: yamlviewport.DiffModeOrigin,
			viewMode: yamlviewport.ViewModeHunks,
			want: stringtest.JoinLF(
				" @@ -1,3 +1,3 @@",
				" name: app",
				"-REPLICAS: 1",
				" ^^^^^^^^ v1 replicas",
				"+REPLICAS: 3",
				" ^^^^^^^^ v3 replicas",
				" PORT: 80",
				" ^^^^ v3 port",
			),
		},
		"origin side by side": {
			diffMode: yamlviewport.DiffModeOrigin,
			viewMode: yamlviewport.ViewModeSideBySide,
			want: stringtest.JoinLF(
				" name: app               │  name: app",
				"-REPLICAS: 1             │ +REPLICAS: 3",
				" ^^^^^^^^ v1 replicas    │  ^^^^^^^^ v3 replicas",
				" PORT: 80                │  PORT: 80",
				" ^^^^ v1 port            │  ^^^^ v3 port",
				" mode: x                 │  mode: x",
				" IMAGE: old              │  IMAGE: old",
				" ^^^^^ v1 image          │  ^^^^^ v3 image",
			),
		},
		"no diff": {
			diffMode: yamlviewport.DiffModeNone,
			viewMode: yamlviewport.ViewModeFull,
			want: stringtest.JoinLF(
				" name: app",
				" REPLICAS: 3",
				" ^^^^^^^^ v3 replicas",
				" PORT: 80",
				" ^^^^ v3 port",
				" mode: x",
				" IMAGE: old",
				" ^^^^^ v3 image",
			),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(markPrinter(), 51, 12)
			m.SetHunkContext(1)
			m.SetDiffMode(tc.diffMode)
			m.SetViewMode(tc.viewMode)
			m.SetRevisions(
				markedRevision("v1", doc(1), 1, 2, 4),
				markedRevision("v2", doc(2), 1, 2, 4),
				markedRevision("v3", doc(3), 1, 2, 4),
			)

			assert.Equal(t, tc.want, plainRows(&m))

			// Search highlights sit beside the marks rather than replacing
			// them.
			m.SetSearchTerm("app")
			require.Equal(t, 1, m.SearchCount())

			assert.Equal(t, tc.want, plainRows(&m))
		})
	}
}

func TestViewport_DiffKeepsMarksOfSharedLines(t *testing.T) {
	t.Parallel()

	// Two views of one source hold the same lines, so the line alone
	// does not tell which revision a mark belongs to. Each line of the
	// diff still carries the marks of one revision.
	tcs := map[string]struct {
		want     string
		viewMode yamlviewport.ViewMode
	}{
		"full": {
			viewMode: yamlviewport.ViewModeFull,
			want: stringtest.JoinLF(
				" x: 1",
				" ^ after",
				" y: 2",
			),
		},
		"hunks": {
			viewMode: yamlviewport.ViewModeHunks,
			want:     "",
		},
		"side by side": {
			viewMode: yamlviewport.ViewModeSideBySide,
			want: stringtest.JoinLF(
				" x: 1                 │  x: 1",
				" ^ before             │  ^ after",
				" y: 2                 │  y: 2",
			),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			source := niceyaml.NewSourceFromString(stringtest.LinesLF("x: 1", "y: 2"))

			before, after := source.View(), source.View()
			before.AnnotateLine(0, line.Annotation{Content: "before", Placement: line.Below})
			after.AnnotateLine(0, line.Annotation{Content: "after", Placement: line.Below})

			m := testModel(testPrinter(), 45, 5)
			m.SetViewMode(tc.viewMode)
			m.SetRevisions(
				yamlviewport.NewRevision("before", before),
				yamlviewport.NewRevision("after", after),
			)
			require.True(t, m.ShowingDiff())

			assert.Equal(t, tc.want, plainRows(&m))
		})
	}
}

func TestViewport_DiffKeepsHunkHeaderAboveMarks(t *testing.T) {
	t.Parallel()

	// The first line of a hunk carries the header of the hunk, and an
	// annotation that a revision puts above that line renders below the
	// header.
	after := niceyaml.NewSourceFromString(threeChangedYAML).View()
	after.AnnotateLine(0, line.Annotation{Content: "note", Placement: line.Above})

	m := testModel(testPrinter(), 30, 8)
	m.SetViewMode(yamlviewport.ViewModeHunks)
	m.SetRevisions(niceyaml.NewSourceFromString(threeYAML), yamlviewport.NewRevision("after", after))

	want := stringtest.JoinLF(
		" @@ -1,3 +1,3 @@",
		" note",
		" a: 1",
		"-b: 2",
		"+b: 9",
		" c: 3",
	)

	assert.Equal(t, want, plainRows(&m))
}

func TestViewport_DiffIgnoresLaterMarks(t *testing.T) {
	t.Parallel()

	// The viewport keeps the marks that the views carried when it computed
	// the diff, so every view of that diff shows the same marks. A mark
	// that the caller adds later shows after the caller passes its
	// revision to ReplaceRevision, which reads both views of the diff
	// again.
	tcs := map[string]struct {
		act func(*yamlviewport.Model)
	}{
		"hunks": {
			act: func(m *yamlviewport.Model) { m.SetViewMode(yamlviewport.ViewModeHunks) },
		},
		"side by side": {
			act: func(m *yamlviewport.Model) { m.SetViewMode(yamlviewport.ViewModeSideBySide) },
		},
		"hunk context": {
			act: func(m *yamlviewport.Model) {
				m.SetViewMode(yamlviewport.ViewModeHunks)
				m.SetHunkContext(1)
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			before := niceyaml.NewSourceFromString(threeYAML).View()
			after := niceyaml.NewSourceFromString(threeChangedYAML).View()

			revisions := []yamlviewport.Revision{
				yamlviewport.NewRevision("before", before),
				yamlviewport.NewRevision("after", after),
			}

			m := testModel(testPrinter(), 45, 10)
			m.SetRevisions(revisions...)

			before.AnnotateLine(1, line.Annotation{Content: "late before", Placement: line.Below})
			after.AnnotateLine(1, line.Annotation{Content: "late after", Placement: line.Below})

			tc.act(&m)

			assert.NotContains(t, m.View(), "late")

			viewMode := m.ViewMode()

			require.True(t, m.ReplaceRevision(0, revisions[0]))

			require.Equal(t, viewMode, m.ViewMode())
			assert.Contains(t, m.View(), "^ late before")
			assert.Contains(t, m.View(), "^ late after")
		})
	}
}

func TestViewport_ContentChangesResetSearch(t *testing.T) {
	t.Parallel()

	before, after := needleRevisions()

	tcs := map[string]struct {
		change func(m *yamlviewport.Model)
	}{
		"add revision": {
			change: func(m *yamlviewport.Model) {
				addRevisions(m, before)
			},
		},
		"set source": {
			change: func(m *yamlviewport.Model) {
				setRevision(m, after)
			},
		},
		"previous revision": {
			change: func(m *yamlviewport.Model) { m.PreviousRevision() },
		},
		"goto revision": {
			change: func(m *yamlviewport.Model) {
				m.GotoRevision(0)
				m.SearchNext()
				m.GotoRevision(1)
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 80, 5)
			addRevisions(&m, before, after)

			m.SetSearchTerm("needle")
			m.SearchNext()
			require.Equal(t, 1, m.SearchIndex())

			// New content starts over at its first match and scrolls to
			// it. An index into the old content points at an arbitrary
			// line.
			tc.change(&m)

			assert.Equal(t, 2, m.SearchCount())
			assert.Equal(t, 0, m.SearchIndex())
			assert.Contains(t, m.View(), "key20: needle")
		})
	}
}

func TestViewport_FirstRevisionScrollsToFirstMatch(t *testing.T) {
	t.Parallel()

	doc, _ := needleRevisions()

	tcs := map[string]struct {
		load func(m *yamlviewport.Model, r yamlviewport.Revision) bool
	}{
		"set revisions": {
			load: func(m *yamlviewport.Model, r yamlviewport.Revision) bool { return m.SetRevisions(r) },
		},
		"append to an empty history": {
			load: func(m *yamlviewport.Model, r yamlviewport.Revision) bool { return m.AppendRevision(r) },
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 80, 5)
			m.SetSearchTerm("needle")

			// A term set before the content has a match in it, so the
			// content starts at that match and not at its first row.
			require.True(t, tc.load(&m, niceyaml.NewSourceFromString(doc)))

			assert.Equal(t, 2, m.SearchCount())
			assert.Equal(t, 0, m.SearchIndex())
			assert.False(t, m.AtTop())
			assert.Contains(t, m.View(), "key20: needle")
		})
	}
}

func TestViewport_SearchScrollsToWrappedRow(t *testing.T) {
	t.Parallel()

	// A long line wraps to many rows at width 20, and the match sits on
	// the last of them.
	long := func(value string) string {
		return value + ": " + strings.Repeat("word ", 40) + "needle"
	}

	// One long line whose match sits in the middle, after the separator.
	separated := func(separator string) string {
		return "key: " + strings.Repeat("a", 40) + separator +
			strings.Repeat("b", 10) + "needle" + strings.Repeat("c", 200) + "\n"
	}

	tcs := map[string]struct {
		setup   func(m *yamlviewport.Model)
		printer *printer.Printer
		// The view row holding the match, or -1 when the offset clamps.
		wantRow int
	}{
		"wrapped line": {
			setup: func(m *yamlviewport.Model) {
				setRevision(m, stringtest.LinesLF("a: 1", long("k"), "y: 2", "z: 3"))
			},
			wantRow: 1,
		},
		"middle row with line numbers": {
			printer: testPrinterWithLineNumbers(),
			setup: func(m *yamlviewport.Model) {
				m.SetWidth(30)
				setRevision(m, stringtest.LinesLF(
					"a: 1",
					"k: "+strings.Repeat("word ", 20)+"needle "+strings.Repeat("word ", 20),
					"z: 2",
				))
			},
			wantRow: 1,
		},
		"hunk header above the line": {
			setup: func(m *yamlviewport.Model) {
				addRevisions(m, "k: old\n", long("k")+"\n")
				m.SetViewMode(yamlviewport.ViewModeHunks)
			},
			wantRow: -1,
		},
		"right pane": {
			setup: func(m *yamlviewport.Model) {
				addRevisions(m, "k: old\n", long("k")+"\n")
				m.SetViewMode(yamlviewport.ViewModeSideBySide)
				m.SetWidth(43)
			},
			wantRow: -1,
		},
		// The renderer escapes a control character to one rune. So the row
		// that the match lands on is the same as with a printable
		// character in its place. Walking the raw content instead stops at
		// the control character and centers the last row of the line.
		"printable character before the match": {
			setup: func(m *yamlviewport.Model) {
				setRevision(m, separated("x"))
			},
			wantRow: 1,
		},
		"control character before the match": {
			setup: func(m *yamlviewport.Model) {
				setRevision(m, separated("\a"))
			},
			wantRow: 1,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(tc.printer, 20, 4)
			tc.setup(&m)

			m.SetSearchTerm("needle")
			require.Equal(t, 1, m.SearchCount())

			// The view centers the row that holds the match, not the first
			// row of its line.
			assert.Positive(t, m.YOffset())

			got := rowIndex(m.View(), "needle")
			require.NotEqual(t, -1, got, "match not on screen:\n%s", m.View())

			if tc.wantRow >= 0 {
				assert.Equal(t, tc.wantRow, got)
			}
		})
	}
}

func TestViewport_ContentChangesScrollToTop(t *testing.T) {
	t.Parallel()

	before := yamltest.GenerateLines(100, "key%d: value")
	after := replaceLine(before, 60, "key60: changed")

	tcs := map[string]struct {
		change  func(m *yamlviewport.Model)
		wantTop string
	}{
		"add revision": {
			change: func(m *yamlviewport.Model) {
				addRevisions(m, after)
			},
			wantTop: "key0: value",
		},
		"set source": {
			change: func(m *yamlviewport.Model) {
				setRevision(m, after)
			},
			wantTop: "key0: value",
		},
		"previous revision": {
			change: func(m *yamlviewport.Model) {
				addRevisions(m, after)
				m.SetYOffset(50)
				m.PreviousRevision()
			},
			wantTop: "key0: value",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 80, 4)
			addRevisions(&m, before)
			m.SetYOffset(50)
			require.Equal(t, 50, m.YOffset())

			// The row offset of the old content points at an arbitrary
			// line of the new, so the new content starts at its first row.
			tc.change(&m)

			assert.Equal(t, 0, m.YOffset())

			assert.Contains(t, firstRow(m.View()), tc.wantTop)
		})
	}
}

// placeDoc returns a document of 200 lines. Line i is "k<i>: v", and every
// tenth line, from line 0, holds "needle" in place of "v". Each line in
// changed ends in " changed".
func placeDoc(changed ...int) string {
	return changedDoc(func(i int) string {
		if i%10 == 0 {
			return "needle"
		}

		return "v"
	}, changed...)
}

// wideDoc returns a document of 200 lines. Line i is "k<i>: " followed by
// 100 runes of "y", and each line in changed ends in " changed".
func wideDoc(changed ...int) string {
	return changedDoc(func(int) string { return strings.Repeat("y", 100) }, changed...)
}

// changedDoc returns a document of 200 lines. Line i is "k<i>: " followed
// by value(i), and each line in changed ends in " changed".
func changedDoc(value func(i int) string, changed ...int) string {
	var b strings.Builder

	for i := range 200 {
		text := value(i)
		if slices.Contains(changed, i) {
			text += " changed"
		}

		fmt.Fprintf(&b, "k%d: %s\n", i, text)
	}

	return b.String()
}

// lineHit returns the [yamlviewport.Hit] of the start of line i of
// revision rev.
func lineHit(rev, i int) yamlviewport.Hit {
	return yamlviewport.Hit{Revision: rev, Position: position.New(i, 0)}
}

// topHit returns the Hit that [yamlviewport.Model.TopHit] reports for m.
// The test fails when it reports false.
func topHit(t *testing.T, m *yamlviewport.Model) yamlviewport.Hit {
	t.Helper()

	hit, ok := m.TopHit()
	require.True(t, ok)

	return hit
}

// selectedLine returns the Hit of the start of the line that the selected
// search match of m starts on. The test fails when
// [yamlviewport.Model.SearchMatch] reports false for the selected match.
func selectedLine(t *testing.T, m *yamlviewport.Model) yamlviewport.Hit {
	t.Helper()

	match, ok := m.SearchMatch(m.SearchIndex())
	require.True(t, ok)

	return lineHit(match.Revision, match.Position.Line)
}

func TestViewport_PresentationChangeKeepsTopLine(t *testing.T) {
	t.Parallel()

	// Revision 1 changes lines 10 and 150 of revision 0. The hunks of the
	// diff cover lines 7 through 13 and 147 through 153 of revision 1,
	// inclusive.
	twoRevs := []string{placeDoc(), placeDoc(10, 150)}

	// The third revision also changes line 100.
	threeRevs := []string{placeDoc(), placeDoc(10, 150), placeDoc(10, 100, 150)}

	// The second revision holds lines 0 through 180 of the first,
	// inclusive, so the diff ends in deleted lines.
	head := strings.Join(strings.SplitAfter(placeDoc(), "\n")[:181], "")

	// The second revision does not hold line 100 and changes line 150, so
	// it holds that line at index 149.
	withoutLine := strings.Join(slices.Delete(strings.SplitAfter(placeDoc(150), "\n"), 100, 101), "")

	// Every line wraps.
	wideRevs := []string{wideDoc(), wideDoc(10, 150, 170)}

	// The container of the printer has two rows of frame above the lines
	// and two below them.
	padded := yamlviewport.WithPrinter(framedPrinter(lipgloss.NewStyle().Padding(2, 0)))

	pressV := func(m *yamlviewport.Model) {
		*m, _ = m.Update(tea.KeyPressMsg{Code: 'v', Text: "v"})
	}

	pressM := func(m *yamlviewport.Model) {
		*m, _ = m.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
	}

	setMode := func(mode yamlviewport.ViewMode) func(m *yamlviewport.Model) {
		return func(m *yamlviewport.Model) { m.SetViewMode(mode) }
	}

	tcs := map[string]struct {
		setup  func(t *testing.T, m *yamlviewport.Model)
		change func(m *yamlviewport.Model)
		test   func(t *testing.T, m *yamlviewport.Model)
		docs   []string
		opts   []yamlviewport.Option
		width  int
		height int
	}{
		"key binding": {
			// The default KeyMap toggles the view mode inside Update. Line
			// 76 lies outside every hunk, so the first hunk line after it
			// takes its place.
			docs:  twoRevs,
			width: 80, height: 4,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetYOffset(77)
				require.Equal(t, lineHit(1, 76), topHit(t, m))
			},
			change: pressV,
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				require.Equal(t, yamlviewport.ViewModeHunks, m.ViewMode())
				assert.Equal(t, lineHit(1, 147), topHit(t, m))
			},
		},
		"before the first hunk": {
			docs:  twoRevs,
			width: 80, height: 6,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetYOffset(3)
			},
			change: setMode(yamlviewport.ViewModeHunks),
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				assert.Equal(t, 0, m.YOffset())
				assert.Equal(t, lineHit(1, 7), topHit(t, m))
			},
		},
		"after the last hunk": {
			// The last line of the last hunk takes the place of the line,
			// and the hunks end before they can put it at the top.
			docs:  twoRevs,
			width: 80, height: 6,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetYOffset(190)
			},
			change: setMode(yamlviewport.ViewModeHunks),
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				assert.True(t, m.AtBottom())
				assert.True(t, m.Shows(lineHit(1, 153)))
			},
		},
		"after the last hunk in a frame": {
			// The bottom frame is taller than the content area. An anchor
			// past the last line shows only a row of the frame. The last
			// line of the last hunk takes the place of the line instead.
			docs:  twoRevs,
			opts:  []yamlviewport.Option{padded},
			width: 80, height: 1,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetYOffset(190)
			},
			change: setMode(yamlviewport.ViewModeHunks),
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				assert.Equal(t, 19, m.YOffset())
				assert.True(t, m.Shows(lineHit(1, 153)))
			},
		},
		"deleted line at the top": {
			// The inserted line after the deleted one takes its place.
			docs:  twoRevs,
			width: 80, height: 6,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetYOffset(151)
				require.Equal(t, lineHit(0, 150), topHit(t, m))
			},
			change: setMode(yamlviewport.ViewModeSideBySide),
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				assert.Equal(t, 150, m.YOffset())
				assert.True(t, m.Shows(lineHit(1, 150)))
			},
		},
		"placeholder at the top": {
			// The right pane shows a placeholder beside the deleted line
			// 100, so the line after it takes its place.
			docs:  []string{placeDoc(), withoutLine},
			width: 80, height: 4,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetViewMode(yamlviewport.ViewModeSideBySide)
				m.SetYOffset(100)
				require.Equal(t, lineHit(0, 100), topHit(t, m))
			},
			change: setMode(yamlviewport.ViewModeFull),
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				assert.Equal(t, lineHit(1, 100), topHit(t, m))
			},
		},
		"deleted line before shifted lines": {
			// The changed line after the deleted line 150 takes its place.
			// The second revision holds that line at index 149, so the
			// index of the deleted line names the line after it.
			docs:  []string{placeDoc(), withoutLine},
			width: 80, height: 4,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetYOffset(150)
				require.Equal(t, lineHit(0, 150), topHit(t, m))
			},
			change: setMode(yamlviewport.ViewModeSideBySide),
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				assert.Equal(t, 150, m.YOffset())
				assert.Equal(t, lineHit(0, 150), topHit(t, m))
				assert.True(t, m.Shows(lineHit(1, 149)))
			},
		},
		"deleted lines at the end": {
			// Only deleted lines follow the top row, so the last line of
			// the current revision before them takes its place. The view
			// ends before it can put that line at the top.
			docs:  []string{placeDoc(), head},
			width: 80, height: 6,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.GotoBottom()
				require.Equal(t, 0, topHit(t, m).Revision)
			},
			change: func(m *yamlviewport.Model) { m.SetDiffMode(yamlviewport.DiffModeNone) },
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				assert.True(t, m.AtBottom())
				assert.Equal(t, lineHit(1, 175), topHit(t, m))
			},
		},
		"placeholders at the end": {
			docs:  []string{placeDoc(), head},
			width: 80, height: 6,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetViewMode(yamlviewport.ViewModeSideBySide)
				m.GotoBottom()
				require.Equal(t, lineHit(0, 194), topHit(t, m))
			},
			change: func(m *yamlviewport.Model) { m.SetDiffMode(yamlviewport.DiffModeNone) },
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				assert.True(t, m.AtBottom())
				assert.Equal(t, lineHit(1, 175), topHit(t, m))
			},
		},
		"diff without lines of the current revision": {
			// The diff deletes every line, so the new view starts at its
			// first row.
			docs:  []string{placeDoc(), ""},
			width: 80, height: 4,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetYOffset(50)
				require.Equal(t, lineHit(0, 50), topHit(t, m))
			},
			change: setMode(yamlviewport.ViewModeSideBySide),
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				assert.Equal(t, 0, m.YOffset())
			},
		},
		"diff mode key binding": {
			// Each diff of the third revision keeps the rows of its lines.
			docs:  threeRevs,
			width: 80, height: 4,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetViewMode(yamlviewport.ViewModeSideBySide)
				m.SetYOffset(90)
			},
			change: pressM,
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				require.Equal(t, yamlviewport.DiffModeOrigin, m.DiffMode())
				assert.Equal(t, 90, m.YOffset())

				pressM(m)
				require.Equal(t, yamlviewport.DiffModeNone, m.DiffMode())
				assert.Equal(t, 90, m.YOffset())

				pressM(m)
				require.Equal(t, yamlviewport.DiffModeAdjacent, m.DiffMode())
				assert.Equal(t, 90, m.YOffset())
			},
		},
		"diff mode in full": {
			// The adjacent diff compares two equal revisions, so it does
			// not have deleted rows. The origin diff puts the deleted line
			// 10 above line 77, so the line moves down a row.
			docs:  []string{placeDoc(), placeDoc(10, 150), placeDoc(10, 150)},
			width: 80, height: 4,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetYOffset(77)
				require.Equal(t, lineHit(2, 77), topHit(t, m))
			},
			change: func(m *yamlviewport.Model) { m.SetDiffMode(yamlviewport.DiffModeOrigin) },
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				assert.Equal(t, 78, m.YOffset())
				assert.Equal(t, lineHit(2, 77), topHit(t, m))
			},
		},
		"two changes in a row": {
			// The second change starts from the line that the first one
			// kept, before any read measures the rows of the view.
			docs:  twoRevs,
			width: 80, height: 4,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetYOffset(77)
			},
			change: func(m *yamlviewport.Model) {
				m.SetViewMode(yamlviewport.ViewModeSideBySide)
				m.SetViewMode(yamlviewport.ViewModeFull)
			},
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				assert.Equal(t, lineHit(1, 76), topHit(t, m))
			},
		},
		"full to side-by-side": {
			// The left pane shows an unchanged line as a line of the
			// revision that the diff compares with.
			docs:  twoRevs,
			width: 80, height: 4,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetYOffset(12)
			},
			change: setMode(yamlviewport.ViewModeSideBySide),
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				assert.Equal(t, lineHit(0, 11), topHit(t, m))
			},
		},
		"side-by-side to full": {
			docs:  twoRevs,
			width: 80, height: 4,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetViewMode(yamlviewport.ViewModeSideBySide)
				m.SetYOffset(12)
			},
			change: setMode(yamlviewport.ViewModeFull),
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				assert.Equal(t, lineHit(1, 12), topHit(t, m))
			},
		},
		"hunks to full": {
			docs:  twoRevs,
			width: 80, height: 4,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetViewMode(yamlviewport.ViewModeHunks)
				m.SetYOffset(12)
			},
			change: setMode(yamlviewport.ViewModeFull),
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				assert.Equal(t, lineHit(1, 149), topHit(t, m))
			},
		},
		"hunks to side-by-side": {
			docs:  twoRevs,
			width: 80, height: 4,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetViewMode(yamlviewport.ViewModeHunks)
				m.SetYOffset(12)
			},
			change: setMode(yamlviewport.ViewModeSideBySide),
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				assert.Equal(t, lineHit(0, 149), topHit(t, m))
			},
		},
		"hunk header above the line": {
			// Line 147 is the first line of its hunk. The view shows the
			// line from the header above it.
			docs:  twoRevs,
			width: 80, height: 4,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetYOffset(77)
			},
			change: setMode(yamlviewport.ViewModeHunks),
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				assert.Equal(t, lineHit(1, 147), topHit(t, m))
				assert.Contains(t, firstRow(ansi.Strip(m.View())), "@@")
			},
		},
		"hunk context": {
			docs:  twoRevs,
			width: 80, height: 4,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetViewMode(yamlviewport.ViewModeHunks)
				m.SetYOffset(12)
			},
			change: func(m *yamlviewport.Model) { m.SetHunkContext(8) },
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				assert.Equal(t, lineHit(1, 149), topHit(t, m))
			},
		},
		"hunk of a deleted line": {
			// The first hunk holds only the deleted line 100, so the line
			// after it takes its place, whether or not a hunk holds it.
			docs:  []string{placeDoc(), withoutLine},
			width: 80, height: 1,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetHunkContext(0)
				m.SetViewMode(yamlviewport.ViewModeHunks)
				m.SetYOffset(1)
				require.Equal(t, lineHit(0, 100), topHit(t, m))
			},
			change: setMode(yamlviewport.ViewModeFull),
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				assert.Equal(t, lineHit(1, 100), topHit(t, m))
			},
		},
		"top frame": {
			docs:  twoRevs,
			opts:  []yamlviewport.Option{padded},
			width: 80, height: 1,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetYOffset(1)
			},
			change: setMode(yamlviewport.ViewModeSideBySide),
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				assert.Equal(t, 0, m.YOffset())
			},
		},
		"bottom frame": {
			// A row of the bottom frame stands for the last line.
			docs:  twoRevs,
			opts:  []yamlviewport.Option{padded},
			width: 80, height: 1,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.GotoBottom()
			},
			change: setMode(yamlviewport.ViewModeSideBySide),
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				assert.Equal(t, lineHit(0, 199), topHit(t, m))
			},
		},
		"wrapped line": {
			// The top row is the third row of line 32, and the new view
			// shows the line from its first row.
			docs:  wideRevs,
			width: 80, height: 4,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetYOffset(101)
				require.Equal(t, lineHit(1, 32), topHit(t, m))
				require.NotContains(t, firstRow(ansi.Strip(m.View())), "k32:")
			},
			change: setMode(yamlviewport.ViewModeSideBySide),
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				assert.Equal(t, 160, m.YOffset())
				assert.Equal(t, lineHit(0, 32), topHit(t, m))
				assert.Contains(t, firstRow(ansi.Strip(m.View())), "k32:")
			},
		},
		"horizontal offset": {
			docs:  wideRevs,
			width: 30, height: 4,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetWordWrap(false)
				m.SetYOffset(77)
				m.SetXOffset(5)
			},
			change: setMode(yamlviewport.ViewModeSideBySide),
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				assert.Equal(t, 5, m.XOffset())
				assert.Equal(t, lineHit(0, 76), topHit(t, m))
			},
		},
		"horizontal offset from the first row": {
			// The new view starts at its first row and keeps the
			// horizontal offset.
			docs:  wideRevs,
			width: 30, height: 4,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetWordWrap(false)
				m.SetXOffset(5)
			},
			change: setMode(yamlviewport.ViewModeSideBySide),
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				assert.Equal(t, 0, m.YOffset())
				assert.Equal(t, 5, m.XOffset())
			},
		},
		"view mode from the first row": {
			docs:   twoRevs,
			width:  80,
			height: 4,
			setup:  func(*testing.T, *yamlviewport.Model) {},
			change: setMode(yamlviewport.ViewModeSideBySide),
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				assert.Equal(t, 0, m.YOffset())
			},
		},
		"diff mode from the first row": {
			docs:   threeRevs,
			width:  80,
			height: 4,
			setup:  func(*testing.T, *yamlviewport.Model) {},
			change: func(m *yamlviewport.Model) { m.SetDiffMode(yamlviewport.DiffModeOrigin) },
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				assert.Equal(t, 0, m.YOffset())
			},
		},
		"hunk context from the first row": {
			docs:  twoRevs,
			width: 80, height: 4,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetViewMode(yamlviewport.ViewModeHunks)
			},
			change: func(m *yamlviewport.Model) { m.SetHunkContext(8) },
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				assert.Equal(t, 0, m.YOffset())
			},
		},
		"setup from the first row": {
			// Each change starts at the first row, so none of them holds a
			// line for the next.
			docs:  twoRevs,
			width: 80, height: 4,
			setup: func(*testing.T, *yamlviewport.Model) {},
			change: func(m *yamlviewport.Model) {
				m.SetViewMode(yamlviewport.ViewModeHunks)
				m.SetHunkContext(8)
				m.SetViewMode(yamlviewport.ViewModeSideBySide)
			},
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				assert.Equal(t, 0, m.YOffset())
			},
		},
		"hunks without changes": {
			// The hunks of two equal revisions do not hold any lines.
			docs:  []string{placeDoc(), placeDoc()},
			width: 80, height: 4,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetYOffset(77)
			},
			change: setMode(yamlviewport.ViewModeHunks),
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				assert.Equal(t, 0, m.YOffset())
			},
		},
		"search term without a match": {
			// The hunks do not hold line 100, so the term does not match
			// in them.
			docs:  twoRevs,
			width: 80, height: 4,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetSearchTerm("k100:")
				require.Equal(t, 1, m.SearchCount())
				m.SetYOffset(77)
			},
			change: setMode(yamlviewport.ViewModeHunks),
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				assert.Equal(t, 0, m.SearchCount())
				assert.Equal(t, lineHit(1, 147), topHit(t, m))
			},
		},
		"reveal that waits": {
			// The change keeps the Reveal that waits for room, and the
			// Reveal runs in the new views when the area has room.
			docs:  twoRevs,
			width: 80, height: 0,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				require.True(t, m.Reveal(lineHit(1, 150)))
			},
			change: setMode(yamlviewport.ViewModeSideBySide),
			test: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetHeight(10)
				assert.True(t, m.Shows(lineHit(1, 150)), screenMessage(m))
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := yamlviewport.New(tc.opts...)
			m.SetWidth(tc.width)
			m.SetHeight(tc.height)
			addRevisions(&m, tc.docs...)

			tc.setup(t, &m)
			tc.change(&m)
			tc.test(t, &m)
		})
	}
}

func TestViewport_ViewModeCycleKeepsPlace(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		// A step that runs while the hunks show and leaves them at their
		// first row.
		onHunks func(m *yamlviewport.Model)
	}{
		"key binding": {
			onHunks: func(*yamlviewport.Model) {},
		},
		"scroll that keeps the top line": {
			onHunks: func(m *yamlviewport.Model) {
				*m, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
			},
		},
		"resize": {
			onHunks: func(m *yamlviewport.Model) {
				m.SetWidth(60)
				m.SetHeight(30)
			},
		},
		"go to top at the first row": {
			// GotoTop leaves the same line at the top, so the hunks still
			// hold line 147.
			onHunks: func(m *yamlviewport.Model) { m.GotoTop() },
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := yamlviewport.New()
			m.SetWidth(80)
			m.SetHeight(20)
			addRevisions(&m, placeDoc(), placeDoc(10, 150))

			m.SetYOffset(77)
			require.Equal(t, lineHit(1, 76), topHit(t, &m))

			pressV := func() {
				m, _ = m.Update(tea.KeyPressMsg{Code: 'v', Text: "v"})
			}

			// Line 76 lies outside every hunk, so the hunks aim at
			// line 147. They fit the screen, so they show from their first
			// row.
			pressV()
			require.Equal(t, yamlviewport.ViewModeHunks, m.ViewMode())
			assert.Equal(t, 0, m.YOffset())

			tc.onHunks(&m)
			require.Equal(t, 0, m.YOffset())

			// The next modes start from line 147 rather than from the top.
			pressV()
			require.Equal(t, yamlviewport.ViewModeSideBySide, m.ViewMode())
			assert.Equal(t, lineHit(0, 147), topHit(t, &m))

			pressV()
			require.Equal(t, yamlviewport.ViewModeFull, m.ViewMode())
			assert.Equal(t, lineHit(1, 147), topHit(t, &m))
		})
	}
}

func TestViewport_ViewModeCycleWithoutChangesKeepsPlace(t *testing.T) {
	t.Parallel()

	m := yamlviewport.New()
	m.SetWidth(80)
	m.SetHeight(20)
	addRevisions(&m, placeDoc(), placeDoc())

	m.SetYOffset(76)
	require.Equal(t, lineHit(1, 76), topHit(t, &m))

	pressV := func() {
		m, _ = m.Update(tea.KeyPressMsg{Code: 'v', Text: "v"})
	}

	// The revisions match, so the hunks show zero lines.
	pressV()
	require.Equal(t, yamlviewport.ViewModeHunks, m.ViewMode())
	assert.Equal(t, 0, m.YOffset())

	// The next modes start from the line that the hunks could not show.
	pressV()
	require.Equal(t, yamlviewport.ViewModeSideBySide, m.ViewMode())
	assert.Equal(t, lineHit(0, 76), topHit(t, &m))

	pressV()
	require.Equal(t, yamlviewport.ViewModeFull, m.ViewMode())
	assert.Equal(t, lineHit(1, 76), topHit(t, &m))
}

func TestViewport_ScrollEndsKeptPlace(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		// A step that runs while the hunks show and brings another line to
		// their top.
		step   func(t *testing.T, m *yamlviewport.Model)
		want   yamlviewport.Hit
		mode   yamlviewport.ViewMode
		height int
		y      int
	}{
		"scroll to another line": {
			// The full view starts from the line at the new top of the
			// hunks rather than from line 147.
			height: 4, y: 77,
			step: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				require.Equal(t, lineHit(1, 147), topHit(t, m))
				m.ScrollUp(5)
				require.Equal(t, lineHit(0, 10), topHit(t, m))
			},
			mode: yamlviewport.ViewModeFull,
			want: lineHit(1, 10),
		},
		"go to top": {
			// A caller that wants the next view at its top calls GotoTop
			// after the change that put line 147 at the top.
			height: 4, y: 77,
			step: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				require.Equal(t, lineHit(1, 147), topHit(t, m))
				m.GotoTop()
			},
			mode: yamlviewport.ViewModeSideBySide,
			want: lineHit(0, 0),
		},
		"taller window at the bottom": {
			// The hunks end before they can put line 153 at the top. The
			// taller window shows more rows, so another line comes to the
			// top.
			height: 10, y: 190,
			step: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				require.Equal(t, 8, m.YOffset())
				require.True(t, m.AtBottom())
				m.SetHeight(14)
				require.Equal(t, 4, m.YOffset())
			},
			mode: yamlviewport.ViewModeSideBySide,
			want: lineHit(0, 10),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 80, tc.height)
			addRevisions(&m, placeDoc(), placeDoc(10, 150))

			m.SetYOffset(tc.y)
			m.SetViewMode(yamlviewport.ViewModeHunks)

			tc.step(t, &m)

			m.SetViewMode(tc.mode)
			assert.Equal(t, tc.want, topHit(t, &m))
		})
	}
}

func TestViewport_ContentChangeEndsKeptPlace(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		change func(m *yamlviewport.Model)
	}{
		"another revision": {
			change: func(m *yamlviewport.Model) {
				m.GotoRevision(0)
				m.GotoRevision(1)
			},
		},
		"new revisions": {
			change: func(m *yamlviewport.Model) {
				m.SetRevisions(
					niceyaml.NewSourceFromString(placeDoc(), niceyaml.WithName("v1")),
					niceyaml.NewSourceFromString(placeDoc(10, 150), niceyaml.WithName("v2")),
				)
			},
		},
		"another differ": {
			change: func(m *yamlviewport.Model) { m.SetDiffer(paddingDiffer()) },
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := yamlviewport.New()
			m.SetWidth(80)
			m.SetHeight(20)
			addRevisions(&m, placeDoc(), placeDoc(10, 150))

			// The hunks fit the screen, so they aim at line 147 from their
			// first row.
			m.SetYOffset(77)
			m.SetViewMode(yamlviewport.ViewModeHunks)
			require.Equal(t, 0, m.YOffset())

			// The new content starts at its first row, and so does the
			// next view.
			tc.change(&m)
			require.Equal(t, yamlviewport.ViewModeHunks, m.ViewMode())

			m.SetViewMode(yamlviewport.ViewModeSideBySide)
			assert.Equal(t, 0, m.YOffset())
		})
	}
}

func TestViewport_ReplaceRevisionKeepsPlace(t *testing.T) {
	t.Parallel()

	// The short revision holds the first 100 lines of revision 1, so the
	// diff does not hold line 147 of the current revision.
	short := strings.Join(strings.SplitAfter(placeDoc(10, 150), "\n")[:100], "")

	tcs := map[string]struct {
		replacement string
		wantHunks   yamlviewport.Hit
		want        yamlviewport.Hit
	}{
		"same content keeps the line": {
			replacement: placeDoc(10, 150),
			wantHunks:   lineHit(1, 7),
			want:        lineHit(0, 147),
		},
		"line outside the content starts from the top row": {
			replacement: short,
			wantHunks:   lineHit(1, 99),
			want:        lineHit(0, 99),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := yamlviewport.New()
			m.SetWidth(80)
			m.SetHeight(20)
			addRevisions(&m, placeDoc(), placeDoc(10, 150))

			m.SetYOffset(141)

			// The hunks fit the screen, so the full view returns to the
			// line that they aimed at.
			m.SetViewMode(yamlviewport.ViewModeHunks)
			require.Equal(t, 0, m.YOffset())
			m.SetViewMode(yamlviewport.ViewModeFull)
			require.Equal(t, lineHit(1, 147), topHit(t, &m))

			require.True(t, m.ReplaceRevision(1, niceyaml.NewSourceFromString(tc.replacement, niceyaml.WithName("v2"))))

			m.SetViewMode(yamlviewport.ViewModeHunks)
			assert.Equal(t, tc.wantHunks, topHit(t, &m))

			m.SetViewMode(yamlviewport.ViewModeSideBySide)
			assert.Equal(t, tc.want, topHit(t, &m))
		})
	}
}

func TestViewport_ReplaceRevisionKeepsPlaceWithoutDiff(t *testing.T) {
	t.Parallel()

	// The short revision holds the first 100 lines of revision 1, so it
	// does not hold line 140.
	short := strings.Join(strings.SplitAfter(placeDoc(10, 150), "\n")[:100], "")

	tcs := map[string]struct {
		replacement string
		want        yamlviewport.Hit
	}{
		"same content keeps the line": {
			replacement: placeDoc(10, 150),
			want:        lineHit(1, 140),
		},
		"line outside the content starts from the top row": {
			replacement: short,
			want:        lineHit(1, 80),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := yamlviewport.New()
			m.SetWidth(80)
			m.SetHeight(20)
			addRevisions(&m, placeDoc(), placeDoc(10, 150))

			m.SetYOffset(141)
			require.Equal(t, lineHit(1, 140), topHit(t, &m))

			m.SetDiffMode(yamlviewport.DiffModeNone)
			require.Equal(t, 140, topHit(t, &m).Position.Line)

			require.True(t, m.ReplaceRevision(1, niceyaml.NewSourceFromString(tc.replacement, niceyaml.WithName("v2"))))

			m.SetDiffMode(yamlviewport.DiffModeAdjacent)
			assert.Equal(t, tc.want, topHit(t, &m))
		})
	}
}

func TestViewport_ReplaceRevisionKeepsPlaceOnFittingHunks(t *testing.T) {
	t.Parallel()

	m := yamlviewport.New()
	m.SetWidth(80)
	m.SetHeight(20)
	addRevisions(&m, placeDoc(), placeDoc(10, 150))

	// Line 76 lies outside every hunk, so the hunks aim at line 147. They
	// fit the screen, so they show from their first row.
	m.SetYOffset(77)
	m.SetViewMode(yamlviewport.ViewModeHunks)
	require.Equal(t, 0, m.YOffset())

	// The swap leaves the same line at the top of the hunks, and the
	// revision still holds line 147.
	require.True(t, m.ReplaceRevision(1, niceyaml.NewSourceFromString(placeDoc(10, 150), niceyaml.WithName("v2"))))
	require.Equal(t, 0, m.YOffset())

	m.SetViewMode(yamlviewport.ViewModeSideBySide)
	assert.Equal(t, lineHit(0, 147), topHit(t, &m))
}

func TestViewport_ReplaceRevisionKeepsPlaceAtBottomWithoutDiff(t *testing.T) {
	t.Parallel()

	// The second revision holds lines 0 through 180 of the first,
	// inclusive, so the diff ends in deleted lines.
	head := strings.Join(strings.SplitAfter(placeDoc(), "\n")[:181], "")

	// The wrapped revision holds lines 0 through 179 of the first
	// revision, and its line 179 wraps to several rows. Line 175 thus
	// remains at the top of the view, which does not hold line 180.
	lines := strings.SplitAfter(placeDoc(), "\n")[:180]
	lines[179] = "k179: " + strings.Repeat("y", 400) + "\n"
	wrapped := strings.Join(lines, "")

	tcs := map[string]struct {
		replacement string
		want        yamlviewport.Hit
	}{
		"same content keeps the line": {
			replacement: head,
			want:        lineHit(1, 180),
		},
		"line outside the content starts from the top row": {
			replacement: wrapped,
			want:        lineHit(1, 175),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 80, 6)
			addRevisions(&m, placeDoc(), head)

			// Only deleted lines follow the top row, so the view without a
			// diff aims at line 180. It ends before it can put that line
			// at the top.
			m.GotoBottom()
			m.SetDiffMode(yamlviewport.DiffModeNone)
			require.True(t, m.AtBottom())
			require.Equal(t, lineHit(1, 175), topHit(t, &m))

			require.True(t, m.ReplaceRevision(1, niceyaml.NewSourceFromString(tc.replacement, niceyaml.WithName("v2"))))
			require.Equal(t, lineHit(1, 175), topHit(t, &m))

			m.SetDiffMode(yamlviewport.DiffModeAdjacent)
			assert.Equal(t, tc.want, topHit(t, &m))
		})
	}
}

func TestViewport_ReflowKeepsPlace(t *testing.T) {
	t.Parallel()

	// The second revision holds lines 0 through 180 of the first,
	// inclusive, so only deleted lines follow line 180 in the diff.
	head := strings.Join(strings.SplitAfter(placeDoc(), "\n")[:181], "")

	m := testModel(testPrinter(), 80, 6)
	addRevisions(&m, placeDoc(), head)

	// The view without a diff aims at line 180. It ends before it can put
	// that line at the top.
	m.GotoBottom()
	m.SetDiffMode(yamlviewport.DiffModeNone)
	require.Equal(t, lineHit(1, 175), topHit(t, &m))

	// A narrow width wraps the lines above the top line. The row offset
	// changes, and line 175 remains at the top.
	y := m.YOffset()
	m.SetWidth(10)
	require.NotEqual(t, y, m.YOffset())
	require.Equal(t, lineHit(1, 175), topHit(t, &m))

	m.SetDiffMode(yamlviewport.DiffModeAdjacent)
	assert.Equal(t, lineHit(1, 180), topHit(t, &m))
}

func TestViewport_PresentationChangeKeepsMatch(t *testing.T) {
	t.Parallel()

	// Revision 1 changes lines 10 and 150 of revision 0. Both revisions
	// hold "needle" on every tenth line, so the full diff holds 22
	// matches, and its hunks hold the 4 matches on lines 10 and 150.
	twoRevs := []string{placeDoc(), placeDoc(10, 150)}

	// The third revision also changes line 100.
	threeRevs := []string{placeDoc(), placeDoc(10, 150), placeDoc(10, 100, 150)}

	// The second revision holds lines 0 through 180 of the first,
	// inclusive, so the diff ends in deleted lines.
	head := strings.Join(strings.SplitAfter(placeDoc(), "\n")[:181], "")

	// The second revision does not hold lines 100 through 119 of the
	// first, inclusive. Each later line of the first revision moves up 20
	// lines in the second.
	lines := strings.SplitAfter(placeDoc(), "\n")
	gap := strings.Join(append(slices.Clone(lines[:100]), lines[120:]...), "")

	// The second revision changes line 110 of the first. The deleted line
	// holds its match at column 13, and the inserted line at column 6.
	laterCol := []string{
		replaceLine(placeDoc(), 110, "k110: aaaaaa needle"),
		replaceLine(placeDoc(), 110, "k110: needle"),
	}

	pressV := func(m *yamlviewport.Model) {
		*m, _ = m.Update(tea.KeyPressMsg{Code: 'v', Text: "v"})
	}

	setMode := func(mode yamlviewport.ViewMode) func(m *yamlviewport.Model) {
		return func(m *yamlviewport.Model) { m.SetViewMode(mode) }
	}

	setDiff := func(mode yamlviewport.DiffMode) func(m *yamlviewport.Model) {
		return func(m *yamlviewport.Model) { m.SetDiffMode(mode) }
	}

	// A step is a presentation change and the search state that it
	// leaves.
	type step struct {
		change func(m *yamlviewport.Model)
		// The vertical offset after the change, when set.
		y *int
		// The line at the top of the view after the change, as TopHit
		// reports it, when set.
		top *yamlviewport.Hit
		// The line of the selected match, as selectedLine reports it. When
		// count is 0, the line at the top of the view, as TopHit reports
		// it.
		want         yamlviewport.Hit
		index, count int
		// Reports that the view does not show the selected match.
		hidden bool
	}

	tcs := map[string]struct {
		setup  func(t *testing.T, m *yamlviewport.Model)
		docs   []string
		steps  []step
		width  int
		height int
	}{
		"view mode key binding": {
			// The hunks do not show line 50, so they select the first
			// match after it. Each later mode shows that match.
			docs:  twoRevs,
			width: 80, height: 20,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetSearchTerm("needle")
				searchNext(m, 6)
				require.Equal(t, lineHit(1, 50), selectedLine(t, m))
			},
			steps: []step{
				{change: pressV, want: lineHit(0, 150), index: 2, count: 4},
				{change: pressV, want: lineHit(0, 150), index: 16, count: 22},
				{change: pressV, want: lineHit(0, 150), index: 16, count: 22},
			},
		},
		"line of the current revision": {
			// The left pane of a side-by-side diff names the revision that
			// it compares with for line 70. Every other view names the
			// current revision.
			docs:  threeRevs,
			width: 80, height: 20,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetSearchTerm("needle")
				require.True(t, m.SetSearchIndex(7))
				require.Equal(t, lineHit(2, 70), selectedLine(t, m))
			},
			steps: []step{
				{change: setDiff(yamlviewport.DiffModeOrigin), want: lineHit(2, 70), index: 8, count: 23},
				{change: setMode(yamlviewport.ViewModeSideBySide), want: lineHit(0, 70), index: 8, count: 23},
				{change: setDiff(yamlviewport.DiffModeNone), want: lineHit(2, 70), index: 7, count: 20},
				{change: setDiff(yamlviewport.DiffModeAdjacent), want: lineHit(1, 70), index: 7, count: 21},
				{change: setMode(yamlviewport.ViewModeFull), want: lineHit(2, 70), index: 7, count: 21},
			},
		},
		"deleted line": {
			// The inserted line 10 follows the deleted one, so the view
			// without a diff selects the match on it.
			docs:  threeRevs,
			width: 80, height: 20,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.GotoRevision(1)
				m.SetSearchTerm("needle")
				require.True(t, m.SetSearchIndex(1))
				require.Equal(t, lineHit(0, 10), selectedLine(t, m))
			},
			steps: []step{
				{change: setDiff(yamlviewport.DiffModeNone), want: lineHit(1, 10), index: 1, count: 20},
			},
		},
		"deleted line in the left pane": {
			// The right pane shows the inserted line 150 beside the
			// deleted one. The view without a diff therefore selects the
			// match on the inserted line.
			docs:  twoRevs,
			width: 80, height: 20,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetViewMode(yamlviewport.ViewModeSideBySide)
				m.SetSearchTerm("needle")
				require.True(t, m.SetSearchIndex(16))
				require.Equal(t, lineHit(0, 150), selectedLine(t, m))
			},
			steps: []step{
				{change: setDiff(yamlviewport.DiffModeNone), want: lineHit(1, 150), index: 15, count: 20},
			},
		},
		"deleted lines that shift the revision": {
			// After the deleted line 110, the first line of revision 1 is
			// its line 100. The view without a diff therefore selects the
			// match on line 100, not the one on line 110.
			docs:  []string{placeDoc(), gap},
			width: 80, height: 20,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetSearchTerm("needle")
				require.True(t, m.SetSearchIndex(11))
				require.Equal(t, lineHit(0, 110), selectedLine(t, m))
			},
			steps: []step{
				{change: setDiff(yamlviewport.DiffModeNone), want: lineHit(1, 100), index: 10, count: 18},
			},
		},
		"deleted line with a later column in full": {
			// The place of the deleted line 110 is column 0 of the
			// inserted line 110, not the column of its own match. The view
			// without a diff therefore selects the match on line 110
			// rather than the one on line 120.
			docs:  laterCol,
			width: 80, height: 20,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetSearchTerm("needle")
				require.True(t, m.SetSearchIndex(11))
				require.Equal(t, lineHit(0, 110), selectedLine(t, m))
			},
			steps: []step{
				{change: setDiff(yamlviewport.DiffModeNone), want: lineHit(1, 110), index: 11, count: 20},
			},
		},
		"deleted line with a later column in the left pane": {
			// The right pane shows the inserted line 110 beside the
			// deleted one. The place of the deleted line is column 0 of
			// the inserted line, not the column of its own match. The view
			// without a diff therefore selects the match on line 110
			// rather than the one on line 120.
			docs:  laterCol,
			width: 80, height: 20,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetViewMode(yamlviewport.ViewModeSideBySide)
				m.SetSearchTerm("needle")
				require.True(t, m.SetSearchIndex(12))
				require.Equal(t, lineHit(0, 110), selectedLine(t, m))
			},
			steps: []step{
				{change: setDiff(yamlviewport.DiffModeNone), want: lineHit(1, 110), index: 11, count: 20},
			},
		},
		"deleted lines at the end": {
			// Only deleted lines follow line 190, so the view without a
			// diff selects its first match and scrolls back to the top.
			docs:  []string{placeDoc(), head},
			width: 80, height: 6,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetSearchTerm("needle")
				require.True(t, m.SetSearchIndex(m.SearchCount()-1))
				require.Equal(t, lineHit(0, 190), selectedLine(t, m))
			},
			steps: []step{
				{change: setDiff(yamlviewport.DiffModeNone), want: lineHit(1, 0), index: 0, count: 19, y: new(0)},
			},
		},
		"no match after the place": {
			// The hunks do not show line 190, and no match follows it. The
			// hunks therefore select their first match, as SearchNext
			// wraps from the last match to the first.
			docs:  twoRevs,
			width: 80, height: 20,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetSearchTerm("needle")
				require.True(t, m.SetSearchIndex(m.SearchCount()-1))
				require.Equal(t, lineHit(1, 190), selectedLine(t, m))
			},
			steps: []step{
				{change: setMode(yamlviewport.ViewModeHunks), want: lineHit(0, 10), index: 0, count: 4},
			},
		},
		"without a selected match": {
			// The hunks do not have a match, so the full view selects the
			// first match after line 150, the line at the top of the
			// hunks. The view did not scroll to a match before the change,
			// so it keeps line 150 at the top rather than scrolling to the
			// match.
			docs:  twoRevs,
			width: 80, height: 4,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetViewMode(yamlviewport.ViewModeHunks)
				m.SetSearchTerm("k16")
				require.Equal(t, 0, m.SearchCount())
				m.GotoBottom()
				require.Equal(t, 150, topHit(t, m).Position.Line)
			},
			steps: []step{
				{
					change: setMode(yamlviewport.ViewModeFull),
					want:   lineHit(1, 160), index: 1, count: 11,
					top: new(lineHit(1, 150)), hidden: true,
				},
			},
		},
		"without a selected match at the first row": {
			// The change starts the full view at its first row and does
			// not scroll to the first match.
			docs:  twoRevs,
			width: 80, height: 4,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetViewMode(yamlviewport.ViewModeHunks)
				m.SetSearchTerm("k16")
				require.Equal(t, 0, m.SearchCount())
			},
			steps: []step{
				{
					change: setMode(yamlviewport.ViewModeFull),
					want:   lineHit(1, 16),
					index:  0,
					count:  11,
					y:      new(0),
					hidden: true,
				},
			},
		},
		"without a selected match after hunks that fit the screen": {
			// The hunks repeat the scroll to the match on line 160. They
			// do not hold a match, and they fit the screen, so they show
			// from their first row. They hold line 151, the line at the
			// top of the full view before them. The full view therefore
			// starts from line 151, not from its first row. It selects the
			// first match after that line and scrolls to it.
			docs:  twoRevs,
			width: 80, height: 20,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetSearchTerm("k16")
				m.SearchNext()
				require.Equal(t, lineHit(1, 160), selectedLine(t, m))
			},
			steps: []step{
				{change: setMode(yamlviewport.ViewModeHunks), want: lineHit(1, 7)},
				{change: setMode(yamlviewport.ViewModeFull), want: lineHit(1, 160), index: 1, count: 11},
			},
		},
		"without a match in the new views": {
			// The hunks do not hold line 100, so they keep the line at the
			// top of the view. No match follows line 147, so the full view
			// selects its first match.
			docs:  twoRevs,
			width: 80, height: 4,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetSearchTerm("k100:")
				require.Equal(t, 1, m.SearchCount())
			},
			steps: []step{
				{change: setMode(yamlviewport.ViewModeHunks), want: lineHit(1, 147)},
				{change: setMode(yamlviewport.ViewModeFull), want: lineHit(1, 100), index: 0, count: 1},
			},
		},
		"scroll that waits": {
			// The hunks do not show line 140, so they select the first
			// match after it. Then the scroll to it waits for room.
			docs:  twoRevs,
			width: 80, height: 0,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetSearchTerm("needle")
				searchNext(m, 15)
				require.Equal(t, lineHit(1, 140), selectedLine(t, m))
			},
			steps: []step{
				{
					change: func(m *yamlviewport.Model) {
						m.SetViewMode(yamlviewport.ViewModeHunks)
						m.SetHeight(10)
					},
					want: lineHit(0, 150), index: 2, count: 4, y: new(8),
				},
			},
		},
		"view away from the match": {
			// The reader left the match after the search step, so each
			// change keeps the line at the top and the selected match.
			// Line 119 lies outside every hunk, so the hunks aim at
			// line 147. They fit the screen, so they show from their first
			// row, which shows the match.
			docs:  twoRevs,
			width: 80, height: 20,
			setup: func(t *testing.T, m *yamlviewport.Model) {
				t.Helper()

				m.SetSearchTerm("needle")
				m.SearchNext()
				require.Equal(t, lineHit(0, 10), selectedLine(t, m))
				m.SetYOffset(120)
				require.Equal(t, lineHit(1, 119), topHit(t, m))
			},
			steps: []step{
				{change: pressV, want: lineHit(0, 10), index: 0, count: 4, y: new(0)},
				{change: pressV, want: lineHit(0, 10), index: 1, count: 22, top: new(lineHit(0, 147)), hidden: true},
				{change: pressV, want: lineHit(0, 10), index: 1, count: 22, top: new(lineHit(1, 147)), hidden: true},
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := yamlviewport.New()
			m.SetWidth(tc.width)
			m.SetHeight(tc.height)
			addRevisions(&m, tc.docs...)

			tc.setup(t, &m)

			for i, s := range tc.steps {
				s.change(&m)

				require.Equal(t, s.count, m.SearchCount(), "step %d", i)

				if s.count == 0 {
					assert.Equal(t, -1, m.SearchIndex(), "step %d", i)
					assert.Equal(t, s.want, topHit(t, &m), "step %d", i)

					continue
				}

				assert.Equal(t, s.index, m.SearchIndex(), "step %d", i)
				assert.Equal(t, s.want, selectedLine(t, &m), "step %d", i)

				match, ok := m.SearchMatch(m.SearchIndex())
				require.True(t, ok)
				assert.Equal(t, !s.hidden, m.Shows(match.Hit), "step %d: %s", i, screenMessage(&m))

				if s.y != nil {
					assert.Equal(t, *s.y, m.YOffset(), "step %d", i)
				}

				if s.top != nil {
					assert.Equal(t, *s.top, topHit(t, &m), "step %d", i)
				}
			}
		})
	}
}

func TestViewport_PresentationChangeKeepsMatchInLine(t *testing.T) {
	t.Parallel()

	// Line 50 holds two matches in both documents, and the second one also
	// changes lines 10 and 150.
	twice := replaceLine(placeDoc(), 50, "k50: needle needle")
	changed := replaceLine(placeDoc(10, 150), 50, "k50: needle needle")

	// Line 5 holds two matches in every revision, and each revision
	// changes another line.
	before := replaceLine(yamltest.GenerateLines(40, "k%d: v"), 5, "k5: needle needle")
	middle := replaceLine(before, 20, "k20: changed")
	after := replaceLine(middle, 30, "k30: changed")

	sideBySide := func(m *yamlviewport.Model) { m.SetViewMode(yamlviewport.ViewModeSideBySide) }

	tcs := map[string]struct {
		// The presentation that the search starts in.
		from   func(m *yamlviewport.Model)
		change func(m *yamlviewport.Model)
		docs   []string
		// The Hit of the selected match before the change.
		match yamlviewport.Hit
		// The Hit of the selected match after the change.
		want yamlviewport.Hit
		next int
	}{
		"side-by-side to full": {
			// The left pane shows the unchanged line 50 of revision 0, and
			// the full view shows it as a line of revision 1.
			from:   sideBySide,
			docs:   []string{twice, changed},
			next:   7,
			match:  yamlviewport.Hit{Revision: 0, Position: position.New(50, 12)},
			change: func(m *yamlviewport.Model) { m.SetViewMode(yamlviewport.ViewModeFull) },
			want:   yamlviewport.Hit{Revision: 1, Position: position.New(50, 12)},
		},
		"adjacent to origin": {
			// The left pane shows the first revision after the change, so
			// the search keeps the column of the match rather than its
			// Hit.
			from:   sideBySide,
			docs:   []string{before, middle, after},
			next:   1,
			match:  yamlviewport.Hit{Revision: 1, Position: position.New(5, 11)},
			change: func(m *yamlviewport.Model) { m.SetDiffMode(yamlviewport.DiffModeOrigin) },
			want:   yamlviewport.Hit{Revision: 0, Position: position.New(5, 11)},
		},
		"right pane to origin": {
			// Revision 1 holds one match on line 50, so the right pane
			// shows line 50 of revision 2 beside a deleted line. After the
			// change, the left pane shows the unchanged line 50 as a line
			// of revision 0, so the search keeps the column of the match
			// rather than its Hit.
			from:   sideBySide,
			docs:   []string{twice, placeDoc(), twice},
			next:   7,
			match:  yamlviewport.Hit{Revision: 2, Position: position.New(50, 12)},
			change: func(m *yamlviewport.Model) { m.SetDiffMode(yamlviewport.DiffModeOrigin) },
			want:   yamlviewport.Hit{Revision: 0, Position: position.New(50, 12)},
		},
		"full to side-by-side": {
			// The full view shows line 50 of revision 1, and the left pane
			// shows it as a line of revision 0.
			from:   func(*yamlviewport.Model) {},
			docs:   []string{twice, changed},
			next:   7,
			match:  yamlviewport.Hit{Revision: 1, Position: position.New(50, 12)},
			change: sideBySide,
			want:   yamlviewport.Hit{Revision: 0, Position: position.New(50, 12)},
		},
		"without a diff to side-by-side": {
			// The view without a diff shows line 50 of revision 1, and the
			// left pane shows it as a line of revision 0.
			from: func(m *yamlviewport.Model) {
				m.SetViewMode(yamlviewport.ViewModeSideBySide)
				m.SetDiffMode(yamlviewport.DiffModeNone)
			},
			docs:   []string{twice, changed},
			next:   6,
			match:  yamlviewport.Hit{Revision: 1, Position: position.New(50, 12)},
			change: func(m *yamlviewport.Model) { m.SetDiffMode(yamlviewport.DiffModeAdjacent) },
			want:   yamlviewport.Hit{Revision: 0, Position: position.New(50, 12)},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 80, 6)
			tc.from(&m)
			addRevisions(&m, tc.docs...)

			m.SetSearchTerm("needle")
			searchNext(&m, tc.next)

			match, ok := m.SearchMatch(m.SearchIndex())
			require.True(t, ok)
			require.Equal(t, tc.match, match.Hit)

			tc.change(&m)

			match, ok = m.SearchMatch(m.SearchIndex())
			require.True(t, ok)
			assert.Equal(t, tc.want, match.Hit)
			assert.True(t, m.Shows(match.Hit), screenMessage(&m))
		})
	}
}

func TestViewport_PresentationChangeRepeatsScroll(t *testing.T) {
	t.Parallel()

	// Revision 1 changes lines 10 and 150 of revision 0. The hunks of the
	// diff cover lines 7 through 13 and 147 through 153, inclusive, and
	// fit a screen of 20 rows.
	twoRevs := []string{placeDoc(), placeDoc(10, 150)}

	// The third revision also changes line 100.
	threeRevs := []string{placeDoc(), placeDoc(10, 150), placeDoc(10, 100, 150)}

	// Each line takes one row at 140 columns and two rows at 80 columns.
	// Every tenth line holds "needle" before its run of "y".
	wide := func(changed ...int) string {
		y := strings.Repeat("y", 100)

		return changedDoc(func(i int) string {
			if i%10 == 0 {
				return "needle " + y
			}

			return y
		}, changed...)
	}

	pressV := func(_ *testing.T, m *yamlviewport.Model) {
		*m, _ = m.Update(tea.KeyPressMsg{Code: 'v', Text: "v"})
	}

	setMode := func(mode yamlviewport.ViewMode) func(*testing.T, *yamlviewport.Model) {
		return func(_ *testing.T, m *yamlviewport.Model) { m.SetViewMode(mode) }
	}

	reveal := func(hit yamlviewport.Hit) func(*testing.T, *yamlviewport.Model) {
		return func(t *testing.T, m *yamlviewport.Model) {
			t.Helper()

			require.True(t, m.Reveal(hit))
		}
	}

	// A step changes the viewport. The fields after change hold what the
	// viewport shows after it, and each pointer that is nil checks
	// nothing.
	type step struct {
		change func(t *testing.T, m *yamlviewport.Model)
		// The vertical offset.
		y *int
		// The line at the top of the view, as TopHit reports it.
		top *yamlviewport.Hit
		// The line of the selected match, as selectedLine reports it, and
		// the index of the match.
		selected *yamlviewport.Hit
		index    *int
		// The Hits that the view shows, and the Hits that it does not
		// show.
		shows, hides []yamlviewport.Hit
		// Reports that the view does not show the selected match.
		hidden bool
	}

	tcs := map[string]struct {
		// The search term, which the viewport takes before the first step.
		term          string
		docs          []string
		steps         []step
		width, height int
	}{
		"search step in hunks that fit the screen": {
			// The hunks remain at their first row after each search step.
			// Each step still holds the match for the next change.
			term: "needle", docs: twoRevs,
			width: 80, height: 20,
			steps: []step{
				{
					change: func(_ *testing.T, m *yamlviewport.Model) {
						m.SetYOffset(5)
						m.SetViewMode(yamlviewport.ViewModeHunks)
						searchNext(m, 3)
					},
					y: new(0), selected: new(lineHit(1, 150)),
				},
				{change: setMode(yamlviewport.ViewModeSideBySide), selected: new(lineHit(1, 150))},
				{change: setMode(yamlviewport.ViewModeFull), selected: new(lineHit(1, 150))},
			},
		},
		"reveal in hunks that fit the screen": {
			// The hunks show line 150 without a scroll. The Reveal still
			// holds its Hit for each later change.
			docs:  twoRevs,
			width: 80, height: 20,
			steps: []step{
				{
					change: func(t *testing.T, m *yamlviewport.Model) {
						t.Helper()

						m.SetYOffset(5)
						m.SetViewMode(yamlviewport.ViewModeHunks)
						reveal(lineHit(1, 150))(t, m)
					},
					y: new(0), shows: []yamlviewport.Hit{lineHit(1, 150)},
				},
				{change: setMode(yamlviewport.ViewModeSideBySide), shows: []yamlviewport.Hit{lineHit(1, 150)}},
				{change: setMode(yamlviewport.ViewModeHunks), shows: []yamlviewport.Hit{lineHit(1, 150)}},
				{change: setMode(yamlviewport.ViewModeFull), shows: []yamlviewport.Hit{lineHit(1, 150)}},
			},
		},
		"reveal outside the hunks": {
			// The hunks do not show line 100, so they keep the line at the
			// top. They still hold the Hit, so the side-by-side view
			// reveals it again.
			docs:  twoRevs,
			width: 80, height: 20,
			steps: []step{
				{change: reveal(lineHit(1, 100)), shows: []yamlviewport.Hit{lineHit(1, 100)}},
				{change: setMode(yamlviewport.ViewModeHunks), hides: []yamlviewport.Hit{lineHit(1, 100)}},
				{change: setMode(yamlviewport.ViewModeSideBySide), shows: []yamlviewport.Hit{lineHit(1, 100)}},
			},
		},
		"reveal across a view at its first row without the hit": {
			// The view without a diff starts at its first row and cannot
			// show the Hit. It still holds the Reveal, so the diff reveals
			// the Hit again.
			docs:  twoRevs,
			width: 80, height: 20,
			steps: []step{
				{
					change: func(t *testing.T, m *yamlviewport.Model) {
						t.Helper()

						m.SetYOffset(5)
						m.SetViewMode(yamlviewport.ViewModeHunks)
						reveal(lineHit(0, 150))(t, m)
					},
					y: new(0), shows: []yamlviewport.Hit{lineHit(0, 150)},
				},
				{
					change: func(_ *testing.T, m *yamlviewport.Model) { m.SetDiffMode(yamlviewport.DiffModeNone) },
					y:      new(0), hides: []yamlviewport.Hit{lineHit(0, 150)},
				},
				{
					change: func(_ *testing.T, m *yamlviewport.Model) {
						m.SetViewMode(yamlviewport.ViewModeFull)
						m.SetDiffMode(yamlviewport.DiffModeAdjacent)
					},
					shows: []yamlviewport.Hit{lineHit(0, 150)},
				},
			},
		},
		"search steps across every view mode": {
			// The hunks do not show line 50, so the first change selects
			// the match on line 150. Each later change keeps that match
			// and scrolls to it.
			term: "needle", docs: twoRevs,
			width: 80, height: 20,
			steps: []step{
				{change: func(_ *testing.T, m *yamlviewport.Model) { searchNext(m, 6) }, selected: new(lineHit(1, 50))},
				{change: pressV, selected: new(lineHit(0, 150))},
				{change: pressV, selected: new(lineHit(0, 150))},
				{change: pressV, selected: new(lineHit(0, 150))},
				{change: pressV, selected: new(lineHit(0, 150))},
				{change: pressV, selected: new(lineHit(0, 150))},
				{change: pressV, selected: new(lineHit(0, 150))},
			},
		},
		"go to top after a search step": {
			// GotoTop brings another line to the top, so the change starts
			// at the first row and does not scroll to the match.
			term: "needle", docs: twoRevs,
			width: 80, height: 20,
			steps: []step{
				{
					change: func(_ *testing.T, m *yamlviewport.Model) {
						searchNext(m, 6)
						m.GotoTop()
					},
					y: new(0), selected: new(lineHit(1, 50)), hidden: true,
				},
				{
					change: setMode(yamlviewport.ViewModeSideBySide),
					y:      new(0), selected: new(lineHit(0, 50)), index: new(6), hidden: true,
				},
			},
		},
		"reveal after a search step": {
			// The Reveal replaces the scroll to the match, so the change
			// reveals line 125 again and keeps the match on line 10
			// selected.
			term: "needle", docs: twoRevs,
			width: 80, height: 20,
			steps: []step{
				{
					change: func(t *testing.T, m *yamlviewport.Model) {
						t.Helper()

						m.SearchNext()
						reveal(lineHit(1, 125))(t, m)
					},
					selected: new(lineHit(0, 10)), hidden: true,
				},
				{
					change:   setMode(yamlviewport.ViewModeSideBySide),
					selected: new(lineHit(0, 10)), hidden: true,
					shows: []yamlviewport.Hit{lineHit(1, 125)},
				},
			},
		},
		"clear search after a search step": {
			// The new views do not have a match, so the change keeps the
			// line at the top that the search step left there.
			term: "needle", docs: twoRevs,
			width: 80, height: 20,
			steps: []step{
				{
					change: func(_ *testing.T, m *yamlviewport.Model) {
						searchNext(m, 6)
						m.ClearSearch()
					},
					top: new(lineHit(1, 41)),
				},
				{change: setMode(yamlviewport.ViewModeSideBySide), top: new(lineHit(0, 41))},
			},
		},
		"search scroll across views without a match": {
			// The hunks do not hold the match on line 95, so they aim at
			// line 147 and hold it with the scroll to the match. They fit
			// the screen, so they show from their first row. The hunks
			// with more context also lack a match, so they start from line
			// 147 rather than from the first row.
			term: "k95", docs: twoRevs,
			width: 80, height: 20,
			steps: []step{
				{change: setMode(yamlviewport.ViewModeHunks), y: new(0)},
				{
					change: func(_ *testing.T, m *yamlviewport.Model) { m.SetHunkContext(20) },
					top:    new(lineHit(1, 147)),
				},
				{change: setMode(yamlviewport.ViewModeSideBySide), selected: new(lineHit(0, 95))},
			},
		},
		"clear search after a search step in hunks that fit the screen": {
			// The search step replaces the line that the hunks held,
			// line 147. The new views do not have a match, so the change
			// keeps the first row of the hunks at the top.
			term: "needle", docs: twoRevs,
			width: 80, height: 20,
			steps: []step{
				{
					change: func(_ *testing.T, m *yamlviewport.Model) {
						m.SetYOffset(141)
						m.SetViewMode(yamlviewport.ViewModeHunks)
						m.SearchNext()
						m.ClearSearch()
					},
					y: new(0),
				},
				{change: setMode(yamlviewport.ViewModeFull), y: new(0)},
			},
		},
		"replace revision after a search step": {
			// ReplaceRevision keeps the line at the top and the selected
			// match, so the change still scrolls to the match.
			term: "needle", docs: twoRevs,
			width: 80, height: 20,
			steps: []step{
				{
					change: func(t *testing.T, m *yamlviewport.Model) {
						t.Helper()

						searchNext(m, 6)
						require.True(
							t,
							m.ReplaceRevision(
								1,
								niceyaml.NewSourceFromString(placeDoc(10, 150), niceyaml.WithName("v2")),
							),
						)
					},
					selected: new(lineHit(1, 50)),
				},
				{change: setMode(yamlviewport.ViewModeSideBySide), selected: new(lineHit(0, 50))},
			},
		},
		"another revision": {
			// The move to another revision scrolls to its first match, and
			// the change repeats that scroll.
			term: "needle", docs: threeRevs,
			width: 80, height: 20,
			steps: []step{
				{
					change: func(_ *testing.T, m *yamlviewport.Model) {
						m.SearchNext()
						m.GotoRevision(1)
					},
					selected: new(lineHit(1, 0)), index: new(0),
				},
				{change: setMode(yamlviewport.ViewModeSideBySide), selected: new(lineHit(0, 0)), index: new(0)},
			},
		},
		"reveal that waits": {
			// The change keeps the Reveal that waits for room and the
			// selected match. The Reveal is the last scroll, so it runs in
			// the new views when the area has room. The view does not show
			// the match.
			term: "k170:", docs: twoRevs,
			width: 80, height: 0,
			steps: []step{
				{
					change: func(t *testing.T, m *yamlviewport.Model) {
						t.Helper()

						reveal(lineHit(1, 20))(t, m)
						m.SetViewMode(yamlviewport.ViewModeSideBySide)
						m.SetHeight(10)
					},
					selected: new(lineHit(0, 170)), hidden: true,
					shows: []yamlviewport.Hit{lineHit(1, 20)},
				},
			},
		},
		"sideways scroll after a search step": {
			// The sideways scroll hides the match but keeps the line at
			// the top, so the change still scrolls back to the match.
			term: "needle", docs: []string{wide(), wide(10, 150)},
			width: 40, height: 10,
			steps: []step{
				{
					change: func(_ *testing.T, m *yamlviewport.Model) {
						m.SetWordWrap(false)
						searchNext(m, 6)
						m.ScrollRight(12)
					},
					selected: new(lineHit(1, 50)), hidden: true,
				},
				{change: setMode(yamlviewport.ViewModeSideBySide), selected: new(lineHit(0, 50))},
			},
		},
		"new width that reflows the rows": {
			// The new width moves the row offset but keeps line 116 at the
			// top, so the change still repeats the search step.
			term: "needle", docs: []string{wide(), wide(10, 150, 170)},
			width: 140, height: 10,
			steps: []step{
				{
					change: func(_ *testing.T, m *yamlviewport.Model) { searchNext(m, 13) },
					y:      new(117), selected: new(lineHit(1, 120)),
				},
				{
					change: func(_ *testing.T, m *yamlviewport.Model) { m.SetWidth(80) },
					y:      new(351), top: new(lineHit(1, 116)), selected: new(lineHit(1, 120)), hidden: true,
				},
				{change: setMode(yamlviewport.ViewModeHunks), selected: new(lineHit(0, 150))},
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := yamlviewport.New()
			m.SetWidth(tc.width)
			m.SetHeight(tc.height)
			addRevisions(&m, tc.docs...)
			m.SetSearchTerm(tc.term)

			for i, s := range tc.steps {
				s.change(t, &m)

				if s.y != nil {
					assert.Equal(t, *s.y, m.YOffset(), "step %d", i)
				}

				if s.top != nil {
					assert.Equal(t, *s.top, topHit(t, &m), "step %d", i)
				}

				if s.selected != nil {
					assert.Equal(t, *s.selected, selectedLine(t, &m), "step %d", i)

					match, ok := m.SearchMatch(m.SearchIndex())
					require.True(t, ok)
					assert.Equal(t, !s.hidden, m.Shows(match.Hit), "step %d: %s", i, screenMessage(&m))
				}

				if s.index != nil {
					assert.Equal(t, *s.index, m.SearchIndex(), "step %d", i)
				}

				for _, hit := range s.shows {
					assert.True(t, m.Shows(hit), "step %d: %v: %s", i, hit, screenMessage(&m))
				}

				for _, hit := range s.hides {
					assert.False(t, m.Shows(hit), "step %d: %v: %s", i, hit, screenMessage(&m))
				}
			}
		})
	}
}

func TestViewport_ScrollToTargetEndsKeptPlace(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		// Moves to a target that the hunks show, and returns its Hit.
		target func(t *testing.T, m *yamlviewport.Model) yamlviewport.Hit
		mode   yamlviewport.ViewMode
	}{
		"search match": {
			mode: yamlviewport.ViewModeSideBySide,
			target: func(t *testing.T, m *yamlviewport.Model) yamlviewport.Hit {
				t.Helper()

				m.SearchNext()
				m.SearchPrevious()

				match, ok := m.SearchMatch(m.SearchIndex())
				require.True(t, ok)

				return match.Hit
			},
		},
		"search term": {
			mode: yamlviewport.ViewModeFull,
			target: func(t *testing.T, m *yamlviewport.Model) yamlviewport.Hit {
				t.Helper()

				m.SetSearchTerm("k8:")

				match, ok := m.SearchMatch(m.SearchIndex())
				require.True(t, ok)

				return match.Hit
			},
		},
		"reveal": {
			mode: yamlviewport.ViewModeFull,
			target: func(t *testing.T, m *yamlviewport.Model) yamlviewport.Hit {
				t.Helper()

				require.True(t, m.Reveal(lineHit(1, 9)))

				return lineHit(1, 9)
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := yamlviewport.New()
			m.SetWidth(80)
			m.SetHeight(20)
			addRevisions(&m, placeDoc(), placeDoc(10, 150))
			m.SetSearchTerm("needle")

			// The hunks fit the screen, so they show from their first row
			// and hold line 147 for the next change of presentation.
			m.SetYOffset(77)
			m.SetViewMode(yamlviewport.ViewModeHunks)
			require.Equal(t, 0, m.YOffset())

			// The hunks already show the target, so the view does not
			// move.
			hit := tc.target(t, &m)
			require.Equal(t, 0, m.YOffset())
			require.True(t, m.Shows(hit))

			// The scroll to the target replaces the held line, so the new
			// view still shows the target.
			m.SetViewMode(tc.mode)
			assert.True(t, m.Shows(hit), screenMessage(&m))
		})
	}
}

func TestViewport_SearchAcrossRevisions(t *testing.T) {
	t.Parallel()

	m := testModel(testPrinter(), 80, 10)

	addRevisions(&m, alphaYAML)
	m.SetSearchTerm("alpha")
	assert.Equal(t, 1, m.SearchCount())

	// A new revision changes the displayed content, so the viewport
	// recomputes the matches against the diff rather than the stale index.
	addRevisions(&m, alphaTwiceYAML)
	assert.Equal(t, 2, m.SearchCount())

	m.SetSearchTerm("other")
	assert.Equal(t, 1, m.SearchCount())
}

func TestViewport_NewSearchTermStartsAtFirstMatch(t *testing.T) {
	t.Parallel()

	m := testModel(testPrinter(), 80, 5)
	setRevision(&m, yamltest.GenerateLines(40, "k%d: needle"))

	m.SetSearchTerm("needle")
	searchNext(&m, 7)
	require.Equal(t, 7, m.SearchIndex())

	// Setting the same term again keeps the current match and the scroll
	// position. So a view whose parent pushes the term on each update does
	// not move back to the match.
	m.SetSearchTerm("needle")
	assert.Equal(t, 7, m.SearchIndex())

	m.GotoBottom()

	bottom := m.YOffset()
	require.NotEqual(t, 0, bottom)

	m.SetSearchTerm("needle")
	assert.Equal(t, 7, m.SearchIndex())
	assert.Equal(t, bottom, m.YOffset())

	// Another term starts over at its first match, k1 on line 1, rather
	// than carrying the ordinal of the old term into the new match list.
	m.SetSearchTerm("k1")
	assert.Equal(t, 11, m.SearchCount())
	assert.Equal(t, 0, m.SearchIndex())
	assert.Contains(t, m.View(), "k1: needle")
	assert.NotContains(t, m.View(), "k16: needle")
}

func TestViewport_SetSearchIndex(t *testing.T) {
	t.Parallel()

	newModel := func() yamlviewport.Model {
		m := testModel(testPrinter(), 80, 5)
		setRevision(&m, yamltest.GenerateLines(40, "k%d: needle"))
		m.SetSearchTerm("needle")

		return m
	}

	m := newModel()
	require.Equal(t, 40, m.SearchCount())

	// An index outside the matches changes neither the selection nor the
	// scroll position.
	m.SetYOffset(10)

	for _, i := range []int{-1, m.SearchCount()} {
		assert.False(t, m.SetSearchIndex(i), "index %d", i)
		assert.Equal(t, 0, m.SearchIndex(), "index %d", i)
		assert.Equal(t, 10, m.YOffset(), "index %d", i)
	}

	// SetSearchIndex selects the match and scrolls to it as SearchNext
	// does.
	want := newModel()

	searchNext(&want, 30)
	require.Equal(t, 30, want.SearchIndex())

	require.True(t, m.SetSearchIndex(30))
	assert.Equal(t, 30, m.SearchIndex())
	assert.Equal(t, want.YOffset(), m.YOffset())
	assert.Equal(t, want.View(), m.View())

	// A step back from the selected match lands on the match before it.
	m.SearchPrevious()
	assert.Equal(t, 29, m.SearchIndex())

	// Selecting the current match again scrolls back to it, so the same
	// term followed by index 0 restarts the search at its first match.
	require.True(t, m.SetSearchIndex(0))
	m.GotoBottom()
	require.NotContains(t, m.View(), "k0: needle")

	m.SetSearchTerm("needle")
	require.True(t, m.SetSearchIndex(0))
	assert.Equal(t, 0, m.SearchIndex())
	assert.Equal(t, 0, m.YOffset())
	assert.Contains(t, m.View(), "k0: needle")

	// Without matches, every index is outside them.
	m.SetSearchTerm("missing")
	assert.False(t, m.SetSearchIndex(0))
	assert.Equal(t, -1, m.SearchIndex())
}

func TestViewport_SetSearchIndexWithoutRoom(t *testing.T) {
	t.Parallel()

	// Before the content area has room for a row, the scroll to the
	// selected match waits until the area has room.
	m := testModel(testPrinter(), 80, 0)
	setRevision(&m, yamltest.GenerateLines(40, "k%d: needle"))
	m.SetSearchTerm("needle")

	require.True(t, m.SetSearchIndex(30))
	assert.Equal(t, 30, m.SearchIndex())

	m.SetHeight(5)
	assert.Contains(t, m.View(), "k30: needle", screenMessage(&m))
}

func TestViewport_SetSearchIndexOnPlaceholder(t *testing.T) {
	t.Parallel()

	// The current revision inserts two lines at line 5, so the left pane
	// shows placeholders beside them. The term matches from the end of the
	// second placeholder into the next line, so its first match starts on
	// a placeholder.
	m := testModel(testPrinter(), 80, 5)
	addRevisions(&m,
		yamltest.GenerateLines(10, "key%d: value"),
		replaceLine(
			yamltest.GenerateLines(10, "key%d: value"),
			5,
			stringtest.JoinLF("new: 1", "new: 2", "key5: value"),
		),
	)
	m.SetViewMode(yamlviewport.ViewModeSideBySide)
	m.SetSearchTerm("\nkey5")
	require.Equal(t, 2, m.SearchCount())

	_, ok := m.SearchMatch(0)
	require.False(t, ok)

	// The index space is the one that SearchNext steps through, so the
	// match that SearchMatch reports false for is still one to select.
	require.True(t, m.SetSearchIndex(1))
	assert.True(t, m.SetSearchIndex(0))
	assert.Equal(t, 0, m.SearchIndex())
}

func TestViewport_SideBySideSearchOrder(t *testing.T) {
	t.Parallel()

	// Every line changes. So each line holds a deleted match in the left
	// pane and an inserted match at the same position in the right pane.
	m := testModel(testPrinterWithSearch(), 160, 3)
	addRevisions(&m, yamltest.GenerateLines(20, "k%02d: needle a"), yamltest.GenerateLines(20, "k%02d: needle b"))
	m.SetViewMode(yamlviewport.ViewModeSideBySide)

	m.SetSearchTerm("needle")
	require.Equal(t, 40, m.SearchCount())

	// Matches step through the panes left, right on each line in turn.
	for i := range m.SearchCount() {
		require.Equal(t, i, m.SearchIndex())

		left, right := selectedPanes(t, m.View())
		assert.Contains(t, left+right, fmt.Sprintf("k%02d:", i/2), "match %d", i)

		if i%2 == 0 {
			assert.Contains(t, left, "<genericHighlight>", "match %d", i)
		} else {
			assert.Contains(t, right, "<genericHighlight>", "match %d", i)
		}

		m.SearchNext()
	}
}

func TestViewport_ClearSearchSideBySide(t *testing.T) {
	t.Parallel()

	// The XML tags of the test styles take up columns, so the viewport is
	// wide enough that highlighted lines still fit on one row.
	newModel := func() yamlviewport.Model {
		m := testModel(testPrinterWithSearch(), 120, 5)
		addRevisions(&m, stringtest.LinesLF("foo: a", "bar: b"), stringtest.LinesLF("foo: c", "bar: b"))
		m.SetViewMode(yamlviewport.ViewModeSideBySide)

		return m
	}

	plain := newModel()
	m := newModel()

	// The deleted and the inserted side of the changed line each hold a
	// match.
	m.SetSearchTerm("foo")
	require.Equal(t, 2, m.SearchCount())
	require.NotEqual(t, plain.View(), m.View())

	// Clearing the search removes the highlights from both panes.
	m.ClearSearch()
	assert.Equal(t, 0, m.SearchCount())
	assert.Equal(t, plain.View(), m.View())
}

func TestViewport_SearchScrollsToHorizontalMatch(t *testing.T) {
	t.Parallel()

	// With wrap off, a match past the right edge of the frame scrolls the
	// view horizontally so the match is on screen, centered as the Y
	// offset centers its row. A match whose cells all fit the first screen
	// leaves the offset at 0, even right of center. So does wrap, which
	// has no horizontal scroll.
	tcs := map[string]struct {
		revisions  []string
		mode       yamlviewport.ViewMode
		width      int
		wrap       bool
		wantScroll bool
	}{
		"match past the right edge": {
			revisions:  []string{stringtest.LinesLF("k: "+strings.Repeat("-", 60)+"NEEDLE", "z: 1")},
			width:      30,
			wantScroll: true,
		},
		"wide runes before the match": {
			// Each rune before the needle takes two cells. So the cell of
			// the match is twice its column, and an offset counted in
			// runes leaves the needle off screen.
			revisions:  []string{stringtest.LinesLF("k: "+strings.Repeat("日本", 15)+"NEEDLE", "z: 1")},
			width:      30,
			wantScroll: true,
		},
		"match inside the first screen": {
			revisions:  []string{stringtest.LinesLF("k: NEEDLE "+strings.Repeat("-", 60), "z: 1")},
			width:      30,
			wantScroll: false,
		},
		"match right of center inside the first screen": {
			revisions: []string{
				stringtest.LinesLF("key: "+strings.Repeat("-", 20)+"NEEDLE"+strings.Repeat("-", 40), "z: 1"),
			},
			width:      40,
			wantScroll: false,
		},
		"match that ends at the edge of the first screen": {
			// The one-cell gutter, "key: ", and the dashes take 34 cells,
			// so the needle ends on the last of the 40.
			revisions: []string{
				stringtest.LinesLF("key: "+strings.Repeat("-", 28)+"NEEDLE"+strings.Repeat("-", 40), "z: 1"),
			},
			width:      40,
			wantScroll: false,
		},
		"match that ends one cell past the first screen": {
			revisions: []string{
				stringtest.LinesLF("key: "+strings.Repeat("-", 29)+"NEEDLE"+strings.Repeat("-", 40), "z: 1"),
			},
			width:      40,
			wantScroll: true,
		},
		"match in the right pane": {
			revisions: []string{
				"k: short\n",
				"k: " + strings.Repeat("-", 60) + "NEEDLE\n",
			},
			mode:       yamlviewport.ViewModeSideBySide,
			width:      60,
			wantScroll: true,
		},
		"wrap on": {
			revisions:  []string{stringtest.LinesLF("k: "+strings.Repeat("-", 60)+"NEEDLE", "z: 1")},
			width:      30,
			wrap:       true,
			wantScroll: false,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), tc.width, 5)
			m.SetViewMode(tc.mode)
			m.SetWordWrap(tc.wrap)

			addRevisions(&m, tc.revisions...)

			m.SetSearchTerm("NEEDLE")
			require.Equal(t, 1, m.SearchCount())

			if tc.wantScroll {
				assert.Positive(t, m.XOffset())
			} else {
				assert.Equal(t, 0, m.XOffset())
			}

			assert.Contains(t, m.View(), "NEEDLE")
		})
	}
}

func TestViewport_SearchScrollsToTransformedMatch(t *testing.T) {
	t.Parallel()

	// The highlight styles add brackets around every match. So each match
	// before the selected one pushes it two cells further right than its
	// column in the content. The X offset counts those cells, so the
	// selected match remains on screen with wrap off.
	p := yamltest.NewPlainPrinter(printer.WithStyles(highlightStyles(bracketStyle("{", "}"), bracketStyle("[", "]"))))

	tcs := map[string]struct {
		next int
	}{
		"first match":  {next: 0},
		"middle match": {next: 12},
		"far match":    {next: 24},
		"last match":   {next: 29},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(p, 40, 3)
			m.SetWordWrap(false)
			setRevision(&m, "k: "+strings.Repeat("ab ", 30)+"\n")

			m.SetSearchTerm("ab")
			require.Equal(t, 30, m.SearchCount())

			searchNext(&m, tc.next)

			assert.Contains(t, ansi.Strip(m.View()), "{ab}")
		})
	}
}

func TestViewport_ContentChangeResetsHorizontalScroll(t *testing.T) {
	t.Parallel()

	// A search match scrolls the view to the right. Content without a
	// match starts from the first column again rather than keeping an
	// offset that described other lines.
	m := testModel(testPrinter(), 30, 5)
	m.SetWordWrap(false)
	setRevision(&m, "k: "+strings.Repeat("-", 60)+"NEEDLE\n")

	m.SetSearchTerm("NEEDLE")
	require.Positive(t, m.XOffset())

	setRevision(&m, "k: "+strings.Repeat("-", 60)+"\n")
	assert.Equal(t, 0, m.XOffset())
	assert.Contains(t, m.View(), "k: ---")
}

func TestViewport_ClipsRowsWiderThanContent(t *testing.T) {
	t.Parallel()

	// The gutter alone fills a viewport of a few columns, so every printed
	// row is wider than the content. The view cuts such a row to the width
	// rather than wrapping it onto a second screen row, which the scroll
	// math does not count. The view keeps one screen row per printed row,
	// so a scroll to the bottom shows the last rows.
	m := testModel(testPrinterWithLineNumbers(), 6, 4)
	m.SetRevisions(niceyaml.NewSourceFromString(stringtest.LinesLF("a: 1", "b: 2", "c: 3", "d: 4", "e: 5")))

	// Every screen row opens with the gutter, which a wrapped row does
	// not. The last row of the view at the largest offset is a row of the
	// last line.
	gutterRows := func() []string {
		t.Helper()

		rows := requireRows(t, m.View(), 4)

		for _, row := range rows {
			assert.True(t, strings.HasPrefix(row, "   "), "row %q", row)
		}

		return rows
	}

	rows := gutterRows()
	assert.True(t, strings.HasPrefix(rows[0], "   1"), "row %q", rows[0])

	m.SetYOffset(100)

	rows = gutterRows()
	assert.True(t, strings.HasPrefix(rows[len(rows)-1], "   -"), "row %q", rows[len(rows)-1])
}

func TestViewport_UnchangedModeKeepsPosition(t *testing.T) {
	t.Parallel()

	// A mode change that shows the same content leaves the scroll offset
	// and the selected match where they are. The Model doc promises both
	// for anything but a change of content or a presentation change.
	m := testModel(testPrinter(), 40, 10)
	m.SetRevisions(niceyaml.NewSourceFromString(yamltest.GenerateLines(50, "k%d: v")))
	m.SetSearchTerm("v")
	searchNext(&m, 3)
	m.SetYOffset(30)

	require.Equal(t, 3, m.SearchIndex())
	require.Equal(t, 30, m.YOffset())

	// The changes run in turn on the one model.
	steps := []struct {
		name   string
		change func()
	}{
		// One revision does not show a diff in any diff mode.
		{name: "toggle diff mode", change: m.ToggleDiffMode},
		{name: "set diff mode", change: func() { m.SetDiffMode(yamlviewport.DiffModeNone) }},
		{name: "same view mode", change: func() { m.SetViewMode(m.ViewMode()) }},
		{name: "same revision", change: func() { m.GotoRevision(m.RevisionIndex()) }},
		{name: "same hunk context", change: func() { m.SetHunkContext(m.HunkContext()) }},

		// Without a diff, hunks mode shows the same lines and the hunk
		// context changes nothing on screen.
		{name: "hunks mode without diff", change: func() { m.SetViewMode(yamlviewport.ViewModeHunks) }},
		{name: "hunk context without diff", change: func() { m.SetHunkContext(m.HunkContext() + 2) }},
	}

	for _, step := range steps {
		step.change()

		assert.Equal(t, 3, m.SearchIndex(), step.name)
		assert.Equal(t, 30, m.YOffset(), step.name)
	}
}

// screenMessage returns the view of m without its styling, as the message
// of an assertion about what the view shows.
func screenMessage(m *yamlviewport.Model) string {
	return "screen:\n" + ansi.Strip(m.View())
}

// hitMap returns one row for each row of the viewport, with one
// character for each of its cells. The character is the index of the
// revision that [yamlviewport.Model.HitAt] finds there, or "." for a
// cell that it reports false for.
func hitMap(m *yamlviewport.Model) string {
	rows := make([]string, 0, m.Height())

	for y := range m.Height() {
		var sb strings.Builder

		for x := range m.Width() {
			if hit, ok := m.HitAt(x, y); ok {
				fmt.Fprint(&sb, hit.Revision)
			} else {
				sb.WriteByte('.')
			}
		}

		rows = append(rows, sb.String())
	}

	return stringtest.JoinLF(rows...)
}

// screenCells returns the grapheme cluster that each cell of each row of
// screen shows, a rendered view. A cluster two cells wide fills both of
// its cells.
func screenCells(screen string) [][]string {
	var cells [][]string

	for row := range strings.SplitSeq(ansi.Strip(screen), "\n") {
		var rowCells []string

		for row != "" {
			cluster, width := ansi.FirstGraphemeCluster(row, ansi.GraphemeWidth)
			for range width {
				rowCells = append(rowCells, cluster)
			}

			row = row[len(cluster):]
		}

		cells = append(cells, rowCells)
	}

	return cells
}

func TestViewport_HitAt_Screen(t *testing.T) {
	t.Parallel()

	framed := testPrinterWithLineNumbers().With(printer.WithContainerStyle(normalBorder().Padding(0, 1)))

	// Each want holds the hit map of the screen above it, which the
	// comments draw with "·" for a space.
	tcs := map[string]struct {
		setup     func(m *yamlviewport.Model)
		printer   *printer.Printer
		style     lipgloss.Style
		want      string
		revisions []string
		clip      int
		width     int
		height    int
	}{
		"clipped lines": {
			revisions: []string{hitV1},
			clip:      4,
			width:     16,
			height:    3,
			want: stringtest.JoinLF(
				".0000...........", // ·a: 1
				".00000..........", // ·b: 日...
				".0000...........", // ·c: 3
			),
		},
		"clipped lines scrolled sideways": {
			revisions: []string{hitV1},
			clip:      4,
			width:     6,
			height:    3,
			setup: func(m *yamlviewport.Model) {
				m.SetWordWrap(false)
				m.SetXOffset(3)
			},
			want: stringtest.JoinLF(
				"00....", // ·1
				"000...", // ·日...
				"00....", // ·3
			),
		},
		"one revision": {
			revisions: []string{hitV1},
			width:     16,
			height:    4,
			want: stringtest.JoinLF(
				".0000...........", // ·a: 1
				".00000000000....", // ·b: 日本語 x
				".0000...........", // ·c: 3
				"................",
			),
		},
		// The window shows a space in place of the half of a wide
		// character that it cuts, and the space gives that character.
		"wide character the right edge cuts": {
			revisions: []string{hitV1},
			width:     8,
			height:    3,
			setup: func(m *yamlviewport.Model) {
				m.SetWordWrap(false)
				m.SetXOffset(1)
			},
			want: stringtest.JoinLF(
				"0000....", // a: 1
				"00000000", // b: 日本·
				"0000....", // c: 3
			),
		},
		"wide character the left edge cuts": {
			revisions: []string{hitV1},
			width:     6,
			height:    3,
			setup: func(m *yamlviewport.Model) {
				m.SetWordWrap(false)
				m.SetXOffset(5)
			},
			want: stringtest.JoinLF(
				"......",
				"000000", // ·本語·
				"......",
			),
		},
		"scrolled down": {
			revisions: []string{hitV2},
			width:     16,
			height:    2,
			setup: func(m *yamlviewport.Model) {
				m.SetYOffset(2)
			},
			want: stringtest.JoinLF(
				".00000000000000.", // ·new: line here
				".0000...........", // ·c: 3
			),
		},
		"wrapped": {
			revisions: []string{hitV2},
			width:     11,
			height:    5,
			want: stringtest.JoinLF(
				".0000......", // ·a: 1
				".000000000.", // ·b: 日本 y
				".000000000.", // ·new: line
				".0000......", // ·here
				".0000......", // ·c: 3
			),
		},
		"unified diff": {
			revisions: []string{hitV1, hitV2},
			width:     20,
			height:    6,
			want: stringtest.JoinLF(
				".1111...............", // ·a: 1
				".00000000000........", // -b: 日本語 x
				".111111111..........", // +b: 日本 y
				".11111111111111.....", // +new: line here
				".1111...............", // ·c: 3
				"....................",
			),
		},
		"hunks": {
			revisions: []string{hitV1, hitV2},
			width:     20,
			height:    5,
			setup: func(m *yamlviewport.Model) {
				m.SetViewMode(yamlviewport.ViewModeHunks)
				m.SetHunkContext(0)
			},
			want: stringtest.JoinLF(
				"....................", // ·@@ -2 +2,2 @@
				".00000000000........", // -b: 日本語 x
				".111111111..........", // +b: 日本 y
				".11111111111111.....", // +new: line here
				"....................",
			),
		},
		"side by side": {
			revisions: []string{hitV1, hitV2},
			width:     31,
			height:    6,
			setup: func(m *yamlviewport.Model) {
				m.SetViewMode(yamlviewport.ViewModeSideBySide)
			},
			want: stringtest.JoinLF(
				".0000.............1111.........", // ·a: 1          │  a: 1
				".00000000000......111111111....", // -b: 日本語 x   │ +b: 日本 y
				"..................111111111....", //                │ +new: line
				"..................1111.........", //                │  here
				".0000.............1111.........", // ·c: 3          │  c: 3
				"...............................",
			),
		},
		"side by side without a diff": {
			revisions: []string{hitV1, hitV2},
			width:     31,
			height:    5,
			setup: func(m *yamlviewport.Model) {
				m.SetViewMode(yamlviewport.ViewModeSideBySide)
				m.SetDiffMode(yamlviewport.DiffModeNone)
			},
			want: stringtest.JoinLF(
				".1111..........................", // ·a: 1
				".111111111.....................", // ·b: 日本 y
				".11111111111111................", // ·new: line here
				".1111..........................", // ·c: 3
				"...............................",
			),
		},
		"frames of both container styles": {
			revisions: []string{hitV2},
			printer:   framed,
			style:     lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Margin(1, 2),
			width:     30,
			height:    10,
			want: stringtest.JoinLF(
				"..............................",
				"..............................", // ··╭────────────────────────╮
				"..............................", // ··│┌──────────────────────┐│
				"...........0000...............", // ··││    1  a: 1           ││
				"...........000000000..........", // ··││    2  b: 日本 y      ││
				"...........00000000000000.....", // ··││    3  new: line here ││
				"...........0000...............", // ··││    4  c: 3           ││
				"..............................", // ··│└──────────────────────┘│
				"..............................", // ··╰────────────────────────╯
				"..............................",
			),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(tc.printer, tc.width, tc.height, yamlviewport.WithContainerStyle(tc.style))

			sources := make([]*niceyaml.Source, 0, len(tc.revisions))
			for _, text := range tc.revisions {
				source := niceyaml.NewSourceFromString(text)

				sources = append(sources, source)

				if tc.clip > 0 {
					addRevision(&m, yamlviewport.NewRevision(source.Name(), source.View().Clip(tc.clip)))
				} else {
					addRevision(&m, source)
				}
			}

			if tc.setup != nil {
				tc.setup(&m)
			}

			require.Equal(t, tc.want, hitMap(&m), screenMessage(&m))

			// Every hit names the rune that its cell shows. A space stands
			// in for the half of a wide character that an edge of the
			// window cuts, and its hit names that character.
			cells := screenCells(m.View())

			for y := -1; y <= m.Height(); y++ {
				for x := -1; x <= m.Width(); x++ {
					hit, ok := m.HitAt(x, y)
					if !ok {
						continue
					}

					require.GreaterOrEqual(t, y, 0)
					require.Less(t, y, len(cells))
					require.GreaterOrEqual(t, x, 0)
					require.Less(t, x, len(cells[y]))

					var want string

					for col, r := range sources[hit.Revision].Lines().Line(hit.Position.Line).Runes() {
						if col == hit.Position.Col {
							want = string(r)
						}
					}

					if cells[y][x] == " " && ansi.StringWidth(want) > 1 {
						continue
					}

					require.Equal(t, want, cells[y][x], "cell %d,%d gives %s of revision %d",
						x, y, hit.Position, hit.Revision)
				}
			}
		})
	}
}

func TestViewport_HitAt(t *testing.T) {
	t.Parallel()

	source := func(text string) yamlviewport.Revision {
		return niceyaml.NewSourceFromString(text)
	}

	sideBySide := func(m *yamlviewport.Model) {
		m.SetViewMode(yamlviewport.ViewModeSideBySide)
	}

	hunks := func(m *yamlviewport.Model) {
		m.SetViewMode(yamlviewport.ViewModeHunks)
		m.SetHunkContext(0)
	}

	annotated := niceyaml.NewSourceFromString(hitV1).View()
	annotated.AnnotateLine(0, line.Annotation{Content: "bad", Placement: line.Below})

	// The mark at column 20 centers the window of the long line, which
	// shows as "...mnopqrstuv..." behind the gutter.
	marked := niceyaml.NewSourceFromString(stringtest.LinesLF("a: 1", "k: abcdefghijklmnopqrstuvwxyz", "c: 3")).View()
	marked.AnnotateLine(1, line.Annotation{Content: "x", Placement: line.Below, Cols: position.NewSpan(20, 20)})

	clipped := yamlviewport.NewRevision("clipped", marked.Clip(10))

	bracketed := testPrinter().With(
		printer.WithStyles(highlightStyles(bracketStyle("[", "]"), lipgloss.NewStyle())),
	)

	framed := testPrinterWithLineNumbers().With(printer.WithContainerStyle(normalBorder().Padding(0, 1)))

	// The default test printer draws a gutter one cell wide, so the
	// content of a row starts at cell 1. A case with a nil want expects
	// HitAt to find nothing at the cell.
	tcs := map[string]struct {
		setup     func(m *yamlviewport.Model)
		printer   *printer.Printer
		style     lipgloss.Style
		revisions []yamlviewport.Revision
		width     int
		height    int
		x         int
		y         int
		want      *yamlviewport.Hit
	}{
		"first column of a line": {
			revisions: []yamlviewport.Revision{source(hitV1)},
			width:     16,
			height:    4,
			x:         1,
			y:         1,
			want:      &yamlviewport.Hit{Position: position.New(1, 0)},
		},
		"second cell of a wide character": {
			revisions: []yamlviewport.Revision{source(hitV1)},
			width:     16,
			height:    4,
			x:         5,
			y:         1,
			want:      &yamlviewport.Hit{Position: position.New(1, 3)},
		},
		"gutter": {
			revisions: []yamlviewport.Revision{source(hitV1)},
			width:     16,
			height:    4,
			x:         0,
			y:         1,
		},
		"past the end of a row": {
			revisions: []yamlviewport.Revision{source(hitV1)},
			width:     16,
			height:    4,
			x:         5,
			y:         0,
		},
		"below the last row": {
			revisions: []yamlviewport.Revision{source(hitV1)},
			width:     16,
			height:    4,
			x:         1,
			y:         3,
		},
		"left of the viewport": {
			revisions: []yamlviewport.Revision{source(hitV1)},
			width:     16,
			height:    4,
			x:         -1,
			y:         1,
		},
		"right of the viewport": {
			revisions: []yamlviewport.Revision{source(hitV1)},
			width:     4,
			height:    4,
			x:         4,
			y:         1,
			setup:     func(m *yamlviewport.Model) { m.SetWordWrap(false) },
		},
		"above the viewport": {
			revisions: []yamlviewport.Revision{source(hitV1)},
			width:     16,
			height:    4,
			x:         1,
			y:         -1,
		},
		"below the viewport": {
			revisions: []yamlviewport.Revision{source(hitV1)},
			width:     16,
			height:    2,
			x:         1,
			y:         2,
		},
		"row a line wraps onto": {
			revisions: []yamlviewport.Revision{source(hitV2)},
			width:     11,
			height:    5,
			x:         1,
			y:         3,
			want:      &yamlviewport.Hit{Position: position.New(2, 10)},
		},
		"scrolled down": {
			revisions: []yamlviewport.Revision{source(hitV2)},
			width:     16,
			height:    2,
			x:         3,
			y:         1,
			setup:     func(m *yamlviewport.Model) { m.SetYOffset(2) },
			want:      &yamlviewport.Hit{Position: position.New(3, 2)},
		},
		"scrolled sideways": {
			revisions: []yamlviewport.Revision{source(hitV1)},
			width:     8,
			height:    3,
			x:         0,
			y:         1,
			setup: func(m *yamlviewport.Model) {
				m.SetWordWrap(false)
				m.SetXOffset(4)
			},
			want: &yamlviewport.Hit{Position: position.New(1, 3)},
		},
		"frames of both container styles": {
			revisions: []yamlviewport.Revision{source(hitV2)},
			printer:   framed,
			style:     lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Margin(1, 2),
			width:     30,
			height:    10,
			x:         11,
			y:         4,
			want:      &yamlviewport.Hit{Position: position.New(1, 0)},
		},
		"frame of the printer": {
			revisions: []yamlviewport.Revision{source(hitV2)},
			printer:   framed,
			style:     lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Margin(1, 2),
			width:     30,
			height:    10,
			x:         11,
			y:         2,
		},
		"deleted line of a diff": {
			revisions: []yamlviewport.Revision{source(hitV1), source(hitV2)},
			width:     20,
			height:    6,
			x:         10,
			y:         1,
			want:      &yamlviewport.Hit{Revision: 0, Position: position.New(1, 6)},
		},
		"inserted line of a diff": {
			revisions: []yamlviewport.Revision{source(hitV1), source(hitV2)},
			width:     20,
			height:    6,
			x:         1,
			y:         3,
			want:      &yamlviewport.Hit{Revision: 1, Position: position.New(2, 0)},
		},
		"line below the changes keeps the index of its revision": {
			revisions: []yamlviewport.Revision{source(hitV1), source(hitV2)},
			width:     20,
			height:    6,
			x:         1,
			y:         4,
			want:      &yamlviewport.Hit{Revision: 1, Position: position.New(3, 0)},
		},
		"deleted line of a diff with the first revision": {
			revisions: []yamlviewport.Revision{source(hitV1), source(hitV2), source(hitV3)},
			width:     20,
			height:    6,
			x:         1,
			y:         1,
			setup:     func(m *yamlviewport.Model) { m.SetDiffMode(yamlviewport.DiffModeOrigin) },
			want:      &yamlviewport.Hit{Revision: 0, Position: position.New(1, 0)},
		},
		"deleted line of a diff with the revision before": {
			revisions: []yamlviewport.Revision{source(hitV1), source(hitV2), source(hitV3)},
			width:     20,
			height:    6,
			x:         1,
			y:         1,
			want:      &yamlviewport.Hit{Revision: 1, Position: position.New(1, 0)},
		},
		"later revision without a diff": {
			revisions: []yamlviewport.Revision{source(hitV1), source(hitV2)},
			width:     20,
			height:    6,
			x:         1,
			y:         2,
			setup:     func(m *yamlviewport.Model) { m.SetDiffMode(yamlviewport.DiffModeNone) },
			want:      &yamlviewport.Hit{Revision: 1, Position: position.New(2, 0)},
		},
		"hunk header": {
			revisions: []yamlviewport.Revision{source(hitV1), source(hitV2)},
			width:     20,
			height:    5,
			x:         3,
			y:         0,
			setup:     hunks,
		},
		"line of a hunk": {
			revisions: []yamlviewport.Revision{source(hitV1), source(hitV2)},
			width:     20,
			height:    5,
			x:         1,
			y:         3,
			setup:     hunks,
			want:      &yamlviewport.Hit{Revision: 1, Position: position.New(2, 0)},
		},
		"left pane holds the revision the diff compares with": {
			revisions: []yamlviewport.Revision{source(hitV1), source(hitV2)},
			width:     31,
			height:    6,
			x:         1,
			y:         4,
			setup:     sideBySide,
			want:      &yamlviewport.Hit{Revision: 0, Position: position.New(2, 0)},
		},
		"right pane holds the current revision": {
			revisions: []yamlviewport.Revision{source(hitV1), source(hitV2)},
			width:     31,
			height:    6,
			x:         18,
			y:         4,
			setup:     sideBySide,
			want:      &yamlviewport.Hit{Revision: 1, Position: position.New(3, 0)},
		},
		"row a line wraps onto in the right pane": {
			revisions: []yamlviewport.Revision{source(hitV1), source(hitV2)},
			width:     31,
			height:    6,
			x:         18,
			y:         3,
			setup:     sideBySide,
			want:      &yamlviewport.Hit{Revision: 1, Position: position.New(2, 10)},
		},
		"filler beside a taller pane": {
			revisions: []yamlviewport.Revision{source(hitV1), source(hitV2)},
			width:     31,
			height:    6,
			x:         1,
			y:         2,
			setup:     sideBySide,
		},
		"separator between the panes": {
			revisions: []yamlviewport.Revision{source(hitV1), source(hitV2)},
			width:     31,
			height:    6,
			x:         15,
			y:         0,
			setup:     sideBySide,
		},
		"gutter of the right pane": {
			revisions: []yamlviewport.Revision{source(hitV1), source(hitV2)},
			width:     31,
			height:    6,
			x:         17,
			y:         0,
			setup:     sideBySide,
		},
		"side by side without a diff": {
			// Without a diff the revision shows once at full width, so a
			// cell right of the middle lies past the end of the line.
			revisions: []yamlviewport.Revision{source(hitV1)},
			width:     31,
			height:    6,
			x:         22,
			y:         1,
			setup:     sideBySide,
		},
		"line of a slice keeps its index in the content": {
			revisions: []yamlviewport.Revision{
				yamlviewport.NewRevision(
					"slice",
					niceyaml.NewSourceFromString(hitV2).View().Slice(position.NewSpan(2, 4)),
				),
			},
			width:  20,
			height: 4,
			x:      1,
			y:      0,
			want:   &yamlviewport.Hit{Position: position.New(2, 0)},
		},
		"annotation row": {
			revisions: []yamlviewport.Revision{yamlviewport.NewRevision("annotated", annotated)},
			width:     16,
			height:    5,
			x:         1,
			y:         1,
		},
		"line below an annotation row": {
			revisions: []yamlviewport.Revision{yamlviewport.NewRevision("annotated", annotated)},
			width:     16,
			height:    5,
			x:         1,
			y:         2,
			want:      &yamlviewport.Hit{Position: position.New(1, 0)},
		},
		"first column a clipped line shows": {
			revisions: []yamlviewport.Revision{clipped},
			width:     20,
			height:    5,
			x:         4,
			y:         1,
			want:      &yamlviewport.Hit{Position: position.New(1, 15)},
		},
		"last column a clipped line shows": {
			revisions: []yamlviewport.Revision{clipped},
			width:     20,
			height:    5,
			x:         13,
			y:         1,
			want:      &yamlviewport.Hit{Position: position.New(1, 24)},
		},
		"ellipsis at the start of a clipped line": {
			revisions: []yamlviewport.Revision{clipped},
			width:     20,
			height:    5,
			x:         3,
			y:         1,
		},
		"ellipsis at the end of a clipped line": {
			revisions: []yamlviewport.Revision{clipped},
			width:     20,
			height:    5,
			x:         14,
			y:         1,
		},
		"clipped line scrolled sideways": {
			revisions: []yamlviewport.Revision{clipped},
			width:     8,
			height:    5,
			x:         0,
			y:         1,
			setup: func(m *yamlviewport.Model) {
				m.SetWordWrap(false)
				m.SetXOffset(6)
			},
			want: &yamlviewport.Hit{Position: position.New(1, 17)},
		},
		"clipped line with a search match in another window": {
			revisions: []yamlviewport.Revision{clipped},
			width:     24,
			height:    5,
			x:         17,
			y:         1,
			setup:     func(m *yamlviewport.Model) { m.SetSearchTerm("yz") },
			want:      &yamlviewport.Hit{Position: position.New(1, 28)},
		},
		"line below a clipped line": {
			revisions: []yamlviewport.Revision{clipped},
			width:     20,
			height:    5,
			x:         4,
			y:         3,
			want:      &yamlviewport.Hit{Position: position.New(2, 3)},
		},
		"bracket a highlight adds before a match": {
			revisions: []yamlviewport.Revision{source("k: ab cd\n")},
			printer:   bracketed,
			width:     16,
			height:    2,
			x:         4,
			y:         0,
			setup:     func(m *yamlviewport.Model) { m.SetSearchTerm("ab") },
			want:      &yamlviewport.Hit{Position: position.New(0, 3)},
		},
		"bracket a highlight adds after a match": {
			revisions: []yamlviewport.Revision{source("k: ab cd\n")},
			printer:   bracketed,
			width:     16,
			height:    2,
			x:         7,
			y:         0,
			setup:     func(m *yamlviewport.Model) { m.SetSearchTerm("ab") },
			want:      &yamlviewport.Hit{Position: position.New(0, 4)},
		},
		"column after a highlight that adds brackets": {
			revisions: []yamlviewport.Revision{source("k: ab cd\n")},
			printer:   bracketed,
			width:     16,
			height:    2,
			x:         9,
			y:         0,
			setup:     func(m *yamlviewport.Model) { m.SetSearchTerm("ab") },
			want:      &yamlviewport.Hit{Position: position.New(0, 6)},
		},
		"no revision": {
			width:  16,
			height: 4,
			x:      1,
			y:      0,
		},
		"no height": {
			revisions: []yamlviewport.Revision{source(hitV1)},
			width:     16,
			height:    0,
			x:         1,
			y:         0,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(tc.printer, tc.width, tc.height, yamlviewport.WithContainerStyle(tc.style))
			m.SetRevisions(tc.revisions...)

			if tc.setup != nil {
				tc.setup(&m)
			}

			got, ok := m.HitAt(tc.x, tc.y)
			if tc.want == nil {
				assert.False(t, ok, screenMessage(&m))
				assert.Zero(t, got)

				return
			}

			assert.True(t, ok, screenMessage(&m))
			assert.Equal(t, *tc.want, got)
		})
	}
}

func TestViewport_HitAt_PathAt(t *testing.T) {
	t.Parallel()

	// A parent names the value under the pointer from the hit. The
	// revision picks the document, and PathAt takes the position
	// unchanged, whatever the diff shows around the line.
	before := niceyaml.NewSourceFromString(stringtest.LinesLF(
		"spec:",
		"  replicas: 3",
		"  paused: false",
	))
	after := niceyaml.NewSourceFromString(stringtest.LinesLF(
		"spec:",
		"  replicas: 5",
		"  image: app",
		"  paused: false",
	))

	m := testModel(testPrinter(), 24, 6)
	m.SetRevisions(before, after)

	sources := []*niceyaml.Source{before, after}

	tcs := map[string]struct {
		want string
		x    int
		y    int
	}{
		"deleted value": {
			x:    13,
			y:    1,
			want: "$.spec.replicas", // -  replicas: 3
		},
		"inserted value": {
			x:    13,
			y:    2,
			want: "$.spec.replicas", // +  replicas: 5
		},
		"inserted key": {
			x:    3,
			y:    3,
			want: "$.spec.image~", // +  image: app
		},
		"value below the changes": {
			x:    11,
			y:    4,
			want: "$.spec.paused", //    paused: false
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Each subtest reads a copy, because HitAt fills the row
			// counts of the Model that it reads.
			m := m

			hit, ok := m.HitAt(tc.x, tc.y)
			require.True(t, ok, screenMessage(&m))

			doc := yamltest.Document(t, sources[hit.Revision])

			path, ok := doc.PathAt(hit.Position)
			require.True(t, ok)
			assert.Equal(t, tc.want, path.String())
		})
	}
}

// hitRow returns the first row of the viewport with a cell that shows
// want, as [yamlviewport.Model.HitAt] reports it, and true. It reports
// false when no cell on screen shows want.
func hitRow(m *yamlviewport.Model, want yamlviewport.Hit) (int, bool) {
	for y := range m.Height() {
		for x := range m.Width() {
			if hit, ok := m.HitAt(x, y); ok && hit == want {
				return y, true
			}
		}
	}

	return 0, false
}

func TestViewport_Reveal(t *testing.T) {
	t.Parallel()

	// The viewport shows revision 2. Revision 1 holds three lines in place
	// of line 20, and another line 40. Its lines past the first change
	// therefore sit two below the lines that they match in revision 2.
	origin := yamltest.GenerateLines(60, "key%d: value")
	before := replaceLine(replaceLine(origin, 40, "old: x"), 20, stringtest.JoinLF("gone: 1", "gone: 2", "gone: 3"))
	after := replaceLine(origin, 40, "new: y")

	const height = 5

	hunks := func(m *yamlviewport.Model) { m.SetViewMode(yamlviewport.ViewModeHunks) }
	sideBySide := func(m *yamlviewport.Model) { m.SetViewMode(yamlviewport.ViewModeSideBySide) }
	withOrigin := func(m *yamlviewport.Model) { m.SetDiffMode(yamlviewport.DiffModeOrigin) }
	noDiff := func(m *yamlviewport.Model) { m.SetDiffMode(yamlviewport.DiffModeNone) }

	// Each case that wants true names in shows a Hit that the center row
	// holds once Reveal returns. A case without shows wants the center row
	// to hold its hit.
	tcs := map[string]struct {
		setup func(m *yamlviewport.Model)
		hit   yamlviewport.Hit
		shows yamlviewport.Hit
		want  bool
	}{
		"unchanged line": {
			hit:  yamlviewport.Hit{Revision: 2, Position: position.New(50, 0)},
			want: true,
		},
		"inserted line": {
			hit:  yamlviewport.Hit{Revision: 2, Position: position.New(40, 0)},
			want: true,
		},
		"deleted line": {
			hit:  yamlviewport.Hit{Revision: 1, Position: position.New(21, 0)},
			want: true,
		},
		"unchanged line of the compared revision": {
			// The unified diff shows the line as line 50 of revision 2.
			hit:   yamlviewport.Hit{Revision: 1, Position: position.New(52, 0)},
			shows: yamlviewport.Hit{Revision: 2, Position: position.New(50, 0)},
			want:  true,
		},
		"end of a line": {
			// No cell shows the column past the last rune, so the row
			// shows the rune before it.
			hit:   yamlviewport.Hit{Revision: 2, Position: position.New(50, 12)},
			shows: yamlviewport.Hit{Revision: 2, Position: position.New(50, 11)},
			want:  true,
		},
		"column past the end of a line": {
			hit: yamlviewport.Hit{Revision: 2, Position: position.New(50, 13)},
		},
		"negative column": {
			hit: yamlviewport.Hit{Revision: 2, Position: position.New(50, -1)},
		},
		"line past the last": {
			hit: yamlviewport.Hit{Revision: 2, Position: position.New(60, 0)},
		},
		"negative line": {
			hit: yamlviewport.Hit{Revision: 2, Position: position.New(-1, 0)},
		},
		"revision the diff leaves out": {
			hit: yamlviewport.Hit{Revision: 0, Position: position.New(50, 0)},
		},
		"revision past the history": {
			hit: yamlviewport.Hit{Revision: 3, Position: position.New(50, 0)},
		},
		"negative revision": {
			hit: yamlviewport.Hit{Revision: -1, Position: position.New(50, 0)},
		},
		"no revision": {
			setup: func(m *yamlviewport.Model) { m.ClearRevisions() },
			hit:   yamlviewport.Hit{},
		},
		"hunks inserted line": {
			setup: hunks,
			hit:   yamlviewport.Hit{Revision: 2, Position: position.New(40, 0)},
			want:  true,
		},
		"hunks deleted line": {
			setup: hunks,
			hit:   yamlviewport.Hit{Revision: 1, Position: position.New(21, 0)},
			want:  true,
		},
		"hunks unchanged line of the compared revision": {
			setup: hunks,
			hit:   yamlviewport.Hit{Revision: 1, Position: position.New(41, 0)},
			shows: yamlviewport.Hit{Revision: 2, Position: position.New(39, 0)},
			want:  true,
		},
		"hunks line outside every hunk": {
			setup: hunks,
			hit:   yamlviewport.Hit{Revision: 2, Position: position.New(50, 0)},
		},
		"hunks line of the compared revision outside every hunk": {
			setup: hunks,
			hit:   yamlviewport.Hit{Revision: 1, Position: position.New(52, 0)},
		},
		"side by side left pane": {
			setup: sideBySide,
			hit:   yamlviewport.Hit{Revision: 1, Position: position.New(52, 0)},
			want:  true,
		},
		"side by side right pane": {
			setup: sideBySide,
			hit:   yamlviewport.Hit{Revision: 2, Position: position.New(50, 0)},
			want:  true,
		},
		"origin deleted line": {
			setup: withOrigin,
			hit:   yamlviewport.Hit{Revision: 0, Position: position.New(40, 0)},
			want:  true,
		},
		"origin revision the diff leaves out": {
			setup: withOrigin,
			hit:   yamlviewport.Hit{Revision: 1, Position: position.New(21, 0)},
		},
		"no diff": {
			setup: noDiff,
			hit:   yamlviewport.Hit{Revision: 2, Position: position.New(50, 0)},
			want:  true,
		},
		"no diff side by side": {
			setup: func(m *yamlviewport.Model) {
				noDiff(m)
				sideBySide(m)
			},
			hit:  yamlviewport.Hit{Revision: 2, Position: position.New(50, 0)},
			want: true,
		},
		"no diff compared revision": {
			setup: noDiff,
			hit:   yamlviewport.Hit{Revision: 1, Position: position.New(21, 0)},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 44, height)
			addRevisions(&m, origin, before, after)

			if tc.setup != nil {
				tc.setup(&m)
			}

			m.SetYOffset(3)

			y, x := m.YOffset(), m.XOffset()
			revision, viewMode, diffMode := m.RevisionIndex(), m.ViewMode(), m.DiffMode()

			require.Equal(t, tc.want, m.Reveal(tc.hit), screenMessage(&m))

			assert.Equal(t, revision, m.RevisionIndex())
			assert.Equal(t, viewMode, m.ViewMode())
			assert.Equal(t, diffMode, m.DiffMode())

			if !tc.want {
				assert.Equal(t, y, m.YOffset())
				assert.Equal(t, x, m.XOffset())

				return
			}

			row, ok := hitRow(&m, cmp.Or(tc.shows, tc.hit))
			require.True(t, ok, screenMessage(&m))
			assert.Equal(t, (height-1)/2, row, screenMessage(&m))
		})
	}
}

func TestViewport_Reveal_SharedLines(t *testing.T) {
	t.Parallel()

	// Both revisions hold the lines of one source, and the current one
	// moves the first line to the middle. The unified diff shows that line
	// twice, deleted at the top and inserted in the middle. A Hit of the
	// current revision reveals the inserted row.
	lines := niceyaml.NewSourceFromString(yamltest.GenerateLines(30, "key%d: value")).Lines()

	moved := make([]*line.Line, 0, lines.Len())
	for i := 1; i < lines.Len(); i++ {
		moved = append(moved, lines.Line(i))
		if i == 15 {
			moved = append(moved, lines.Line(0))
		}
	}

	hit := yamlviewport.Hit{Revision: 1, Position: position.New(15, 0)}

	const height = 5

	// Each case wants the row of the screen that shows hit.
	tcs := map[string]struct {
		viewMode yamlviewport.ViewMode
		want     int
	}{
		"full": {viewMode: yamlviewport.ViewModeFull, want: (height - 1) / 2},
		// The number of the moved line does not follow the numbers of the
		// lines around it, so its hunk holds it alone. It ends the view
		// and shows on the last row.
		"hunks":        {viewMode: yamlviewport.ViewModeHunks, want: height - 1},
		"side by side": {viewMode: yamlviewport.ViewModeSideBySide, want: (height - 1) / 2},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 44, height)
			m.SetViewMode(tc.viewMode)
			m.SetRevisions(
				yamlviewport.NewRevision("before", line.NewView(lines)),
				yamlviewport.NewRevision("after", line.NewView(line.Collect(moved...))),
			)
			require.True(t, m.ShowingDiff())

			require.True(t, m.Reveal(hit), screenMessage(&m))

			row, ok := hitRow(&m, hit)
			require.True(t, ok, screenMessage(&m))
			assert.Equal(t, tc.want, row, screenMessage(&m))
		})
	}
}

func TestViewport_Reveal_Sideways(t *testing.T) {
	t.Parallel()

	// With wrap off, a position past the right edge of the first screen
	// scrolls the view sideways, as a search match there does. A position
	// whose cell fits the first screen returns the view to it, and so does
	// wrap, which has no horizontal scroll.
	dashes := "k: " + strings.Repeat("-", 60) + "NEEDLE"

	tcs := map[string]struct {
		revisions  []string
		hit        yamlviewport.Hit
		mode       yamlviewport.ViewMode
		width      int
		wrap       bool
		wantScroll bool
	}{
		"column past the right edge": {
			revisions:  []string{stringtest.LinesLF(dashes, "z: 1")},
			hit:        yamlviewport.Hit{Position: position.New(0, 63)},
			width:      30,
			wantScroll: true,
		},
		"wide runes before the column": {
			// Each rune before the needle takes two cells, so the cell of
			// the column is twice its distance from the key.
			revisions:  []string{stringtest.LinesLF("k: "+strings.Repeat("日本", 15)+"NEEDLE", "z: 1")},
			hit:        yamlviewport.Hit{Position: position.New(0, 33)},
			width:      30,
			wantScroll: true,
		},
		"column inside the first screen": {
			revisions: []string{stringtest.LinesLF(dashes, "z: 1")},
			hit:       yamlviewport.Hit{Position: position.New(0, 3)},
			width:     30,
		},
		"column on the last cell of the first screen": {
			// The gutter takes one cell, so column 38 takes the last of
			// the 40.
			revisions: []string{stringtest.LinesLF(dashes, "z: 1")},
			hit:       yamlviewport.Hit{Position: position.New(0, 38)},
			width:     40,
		},
		"column one cell past the first screen": {
			revisions:  []string{stringtest.LinesLF(dashes, "z: 1")},
			hit:        yamlviewport.Hit{Position: position.New(0, 39)},
			width:      40,
			wantScroll: true,
		},
		"column in the right pane": {
			revisions:  []string{"k: short\n", dashes + "\n"},
			hit:        yamlviewport.Hit{Revision: 1, Position: position.New(0, 63)},
			mode:       yamlviewport.ViewModeSideBySide,
			width:      60,
			wantScroll: true,
		},
		"wrap on": {
			revisions: []string{stringtest.LinesLF(dashes, "z: 1")},
			hit:       yamlviewport.Hit{Position: position.New(0, 63)},
			width:     30,
			wrap:      true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), tc.width, 5)
			m.SetViewMode(tc.mode)
			m.SetWordWrap(tc.wrap)

			addRevisions(&m, tc.revisions...)

			// The view starts away from the first screen wherever it can
			// scroll.
			m.SetXOffset(10)

			require.True(t, m.Reveal(tc.hit))

			if tc.wantScroll {
				assert.Positive(t, m.XOffset())
			} else {
				assert.Equal(t, 0, m.XOffset())
			}

			_, ok := hitRow(&m, tc.hit)
			assert.True(t, ok, screenMessage(&m))
		})
	}
}

func TestViewport_SearchMatch(t *testing.T) {
	t.Parallel()

	// The second revision changes the first line. So a diff shows a
	// deleted line and an inserted line that each hold a match, and an
	// unchanged line that holds one.
	before := stringtest.LinesLF("k0: old term", "k1: same", "k2: same term")
	after := stringtest.LinesLF("k0: new term", "k1: same", "k2: same term")

	hunks := func(m *yamlviewport.Model) {
		m.SetViewMode(yamlviewport.ViewModeHunks)
		m.SetHunkContext(1)
	}
	sideBySide := func(m *yamlviewport.Model) { m.SetViewMode(yamlviewport.ViewModeSideBySide) }

	tcs := map[string]struct {
		setup func(m *yamlviewport.Model)
		docs  []string
		term  string
		index int
		want  yamlviewport.Match
		count int
		ok    bool
	}{
		"single revision": {
			docs:  []string{stringtest.LinesLF("a: item", "b: item")},
			term:  "item",
			index: 1,
			count: 2,
			want: yamlviewport.Match{
				Hit: yamlviewport.Hit{Position: position.New(1, 3)},
				End: position.New(1, 7),
			},
			ok: true,
		},
		"match crossing a line break": {
			docs:  []string{stringtest.LinesLF("k0: v0", "k1: v1")},
			term:  "v0\nk1",
			count: 1,
			want: yamlviewport.Match{
				Hit: yamlviewport.Hit{Position: position.New(0, 4)},
				End: position.New(1, 2),
			},
			ok: true,
		},
		"unified deleted line": {
			docs:  []string{before, after},
			term:  "term",
			count: 3,
			want: yamlviewport.Match{
				Hit: yamlviewport.Hit{Revision: 0, Position: position.New(0, 8)},
				End: position.New(0, 12),
			},
			ok: true,
		},
		"unified inserted line": {
			docs:  []string{before, after},
			term:  "term",
			index: 1,
			count: 3,
			want: yamlviewport.Match{
				Hit: yamlviewport.Hit{Revision: 1, Position: position.New(0, 8)},
				End: position.New(0, 12),
			},
			ok: true,
		},
		"unified unchanged line": {
			// The unified diff shows the line on its fourth row, as line 2
			// of the current revision.
			docs:  []string{before, after},
			term:  "term",
			index: 2,
			count: 3,
			want: yamlviewport.Match{
				Hit: yamlviewport.Hit{Revision: 1, Position: position.New(2, 9)},
				End: position.New(2, 13),
			},
			ok: true,
		},
		"unified match crossing into the next line of the revision": {
			docs:  []string{before, after},
			term:  "same\nk2",
			count: 1,
			want: yamlviewport.Match{
				Hit: yamlviewport.Hit{Revision: 1, Position: position.New(1, 4)},
				End: position.New(2, 2),
			},
			ok: true,
		},
		"unified match crossing into a line of the other revision": {
			// The match runs from the deleted line into the inserted one.
			// So for the compared revision, it ends with the line break of
			// the deleted line.
			docs:  []string{before, after},
			term:  "old term\nk0",
			count: 1,
			want: yamlviewport.Match{
				Hit: yamlviewport.Hit{Revision: 0, Position: position.New(0, 4)},
				End: position.New(1, 0),
			},
			ok: true,
		},
		"hunks inserted line": {
			// The hunk leaves out the last line, and the match on the
			// inserted line names the line of the current revision.
			setup: hunks,
			docs:  []string{before, after},
			term:  "term",
			index: 1,
			count: 2,
			want: yamlviewport.Match{
				Hit: yamlviewport.Hit{Revision: 1, Position: position.New(0, 8)},
				End: position.New(0, 12),
			},
			ok: true,
		},
		"side by side left pane": {
			setup: sideBySide,
			docs:  []string{before, after},
			term:  "term",
			count: 3,
			want: yamlviewport.Match{
				Hit: yamlviewport.Hit{Revision: 0, Position: position.New(0, 8)},
				End: position.New(0, 12),
			},
			ok: true,
		},
		"side by side right pane": {
			setup: sideBySide,
			docs:  []string{before, after},
			term:  "term",
			index: 1,
			count: 3,
			want: yamlviewport.Match{
				Hit: yamlviewport.Hit{Revision: 1, Position: position.New(0, 8)},
				End: position.New(0, 12),
			},
			ok: true,
		},
		"side by side unchanged line": {
			// The search counts the match once, in the left pane, which
			// names the revision that the diff compares with.
			setup: sideBySide,
			docs:  []string{before, after},
			term:  "term",
			index: 2,
			count: 3,
			want: yamlviewport.Match{
				Hit: yamlviewport.Hit{Revision: 0, Position: position.New(2, 9)},
				End: position.New(2, 13),
			},
			ok: true,
		},
		"index past the matches": {
			docs:  []string{before, after},
			term:  "term",
			index: 3,
			count: 3,
		},
		"negative index": {
			docs:  []string{before, after},
			term:  "term",
			index: -1,
			count: 3,
		},
		"no match": {
			docs: []string{before, after},
			term: "missing",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 60, 5)
			addRevisions(&m, tc.docs...)

			if tc.setup != nil {
				tc.setup(&m)
			}

			m.SetSearchTerm(tc.term)
			require.Equal(t, tc.count, m.SearchCount())

			match, ok := m.SearchMatch(tc.index)
			require.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.want, match)

			if !ok {
				return
			}

			// The match is one that the viewport reveals and then shows.
			searchNext(&m, tc.index)
			require.Equal(t, tc.index, m.SearchIndex())
			assert.True(t, m.Shows(match.Hit), screenMessage(&m))

			m.GotoBottom()
			require.True(t, m.Reveal(match.Hit))
			assert.True(t, m.Shows(match.Hit), screenMessage(&m))
		})
	}
}

func TestViewport_SearchMatches(t *testing.T) {
	t.Parallel()

	// Each line holds a deleted match in the left pane and an inserted
	// match in the right pane, so the matches alternate between the
	// revisions.
	m := testModel(testPrinter(), 60, 5)
	addRevisions(&m, stringtest.LinesLF("k0: a", "k1: a"), stringtest.LinesLF("k0: b", "k1: b"))
	m.SetViewMode(yamlviewport.ViewModeSideBySide)
	m.SetSearchTerm("k")

	want := []yamlviewport.Match{
		{Revision: 0, Position: position.New(0, 0), End: position.New(0, 1)},
		{Revision: 1, Position: position.New(0, 0), End: position.New(0, 1)},
		{Revision: 0, Position: position.New(1, 0), End: position.New(1, 1)},
		{Revision: 1, Position: position.New(1, 0), End: position.New(1, 1)},
	}
	assert.Equal(t, want, slices.Collect(m.SearchMatches()))

	for i, match := range want {
		got, ok := m.SearchMatch(i)
		require.True(t, ok)
		assert.Equal(t, match, got, "match %d", i)
	}

	// A sequence stops where its consumer does.
	var first []yamlviewport.Match

	for match := range m.SearchMatches() {
		first = append(first, match)

		break
	}

	assert.Equal(t, want[:1], first)

	m.ClearSearch()
	assert.Empty(t, slices.Collect(m.SearchMatches()))
}

func TestViewport_Shows(t *testing.T) {
	t.Parallel()

	// The viewport shows revision 2. Revision 1 holds three lines in place
	// of line 20, so its lines past that sit two below the lines that they
	// match in revision 2.
	origin := yamltest.GenerateLines(60, "key%d: value")
	before := replaceLine(origin, 20, stringtest.JoinLF("gone: 1", "gone: 2", "gone: 3"))
	dashes := "k: " + strings.Repeat("-", 60) + "NEEDLE"

	tcs := map[string]struct {
		setup  func(m *yamlviewport.Model)
		docs   []string
		hit    yamlviewport.Hit
		reveal bool
		want   bool
	}{
		"revealed hit": {
			docs:   []string{origin, before, origin},
			hit:    yamlviewport.Hit{Revision: 2, Position: position.New(50, 0)},
			reveal: true,
			want:   true,
		},
		"hit below the window": {
			docs: []string{origin, before, origin},
			hit:  yamlviewport.Hit{Revision: 2, Position: position.New(50, 0)},
		},
		"hit inside the window": {
			setup: func(m *yamlviewport.Model) { m.SetYOffset(10) },
			docs:  []string{origin, before, origin},
			hit:   yamlviewport.Hit{Revision: 2, Position: position.New(14, 0)},
			want:  true,
		},
		"hit above the window": {
			setup: func(m *yamlviewport.Model) { m.SetYOffset(10) },
			docs:  []string{origin, before, origin},
			hit:   yamlviewport.Hit{Revision: 2, Position: position.New(9, 0)},
		},
		"revealed deleted line": {
			docs:   []string{origin, before, origin},
			hit:    yamlviewport.Hit{Revision: 1, Position: position.New(21, 0)},
			reveal: true,
			want:   true,
		},
		"revealed unchanged line of the compared revision": {
			// The unified diff shows the line as line 50 of revision 2,
			// and Shows reports true for the Hit Reveal took.
			docs:   []string{origin, before, origin},
			hit:    yamlviewport.Hit{Revision: 1, Position: position.New(52, 0)},
			reveal: true,
			want:   true,
		},
		"revealed end of a line": {
			docs:   []string{origin, before, origin},
			hit:    yamlviewport.Hit{Revision: 2, Position: position.New(50, 12)},
			reveal: true,
			want:   true,
		},
		"column past the end of a line": {
			setup: func(m *yamlviewport.Model) { m.SetYOffset(51) },
			docs:  []string{origin, before, origin},
			hit:   yamlviewport.Hit{Revision: 2, Position: position.New(50, 13)},
		},
		"revision the diff leaves out": {
			docs: []string{origin, before, origin},
			hit:  yamlviewport.Hit{Revision: 0, Position: position.New(0, 0)},
		},
		"hunks line outside every hunk": {
			setup: func(m *yamlviewport.Model) { m.SetViewMode(yamlviewport.ViewModeHunks) },
			docs:  []string{origin, before, origin},
			hit:   yamlviewport.Hit{Revision: 2, Position: position.New(50, 0)},
		},
		"revealed side by side left pane": {
			setup:  func(m *yamlviewport.Model) { m.SetViewMode(yamlviewport.ViewModeSideBySide) },
			docs:   []string{origin, before, origin},
			hit:    yamlviewport.Hit{Revision: 1, Position: position.New(21, 0)},
			reveal: true,
			want:   true,
		},
		"wrap off column past the right edge": {
			setup: func(m *yamlviewport.Model) { m.SetWordWrap(false) },
			docs:  []string{stringtest.LinesLF(dashes, "z: 1")},
			hit:   yamlviewport.Hit{Position: position.New(0, 63)},
		},
		"wrap off revealed column past the right edge": {
			setup:  func(m *yamlviewport.Model) { m.SetWordWrap(false) },
			docs:   []string{stringtest.LinesLF(dashes, "z: 1")},
			hit:    yamlviewport.Hit{Position: position.New(0, 63)},
			reveal: true,
			want:   true,
		},
		"wrap off revealed end of the widest line": {
			// Reveal clamps the X offset to the end of the content, so the
			// cell past the last rune lies past the right edge. Shows
			// tests the last cell of the content instead.
			setup:  func(m *yamlviewport.Model) { m.SetWordWrap(false) },
			docs:   []string{stringtest.LinesLF("k: "+strings.Repeat("-", 80), "z: 1")},
			hit:    yamlviewport.Hit{Position: position.New(0, 83)},
			reveal: true,
			want:   true,
		},
		"wrap off revealed end of a line as wide as the screen": {
			// The gutter and the line fill the scroll width, so Reveal
			// keeps the first screen, and the last rune takes the last
			// cell.
			setup:  func(m *yamlviewport.Model) { m.SetWordWrap(false) },
			docs:   []string{stringtest.LinesLF(strings.Repeat("a", 43))},
			hit:    yamlviewport.Hit{Position: position.New(0, 43)},
			reveal: true,
			want:   true,
		},
		"wrap off revealed end of the widest line in the right pane": {
			// The right pane holds the widest line. The end of that line
			// takes the cell past the right edge of the content.
			setup: func(m *yamlviewport.Model) {
				m.SetWordWrap(false)
				m.SetViewMode(yamlviewport.ViewModeSideBySide)
			},
			docs: []string{
				stringtest.LinesLF("k: 1", "z: 1"),
				stringtest.LinesLF("k: "+strings.Repeat("-", 80), "z: 1"),
			},
			hit:    yamlviewport.Hit{Revision: 1, Position: position.New(0, 83)},
			reveal: true,
			want:   true,
		},
		"wrap off end of an empty line": {
			setup: func(m *yamlviewport.Model) { m.SetWordWrap(false) },
			docs:  []string{stringtest.LinesLF("a: 1", "", "b: 2")},
			hit:   yamlviewport.Hit{Position: position.New(1, 0)},
			want:  true,
		},
		"wrap off revealed end of a line on a screen one cell wide": {
			// Reveal centers the cell past the last rune of the shorter
			// line, so the screen shows that cell and not the last rune.
			setup: func(m *yamlviewport.Model) {
				m.SetWordWrap(false)
				m.SetWidth(1)
			},
			docs:   []string{stringtest.LinesLF("k: abc", "k: "+strings.Repeat("-", 80))},
			hit:    yamlviewport.Hit{Position: position.New(0, 6)},
			reveal: true,
			want:   true,
		},
		"wrap off revealed end of the widest line after a zero-width rune": {
			// The zero-width rune and the end of the line take the same
			// cell, past the right edge of the content.
			setup:  func(m *yamlviewport.Model) { m.SetWordWrap(false) },
			docs:   []string{stringtest.LinesLF("k: "+strings.Repeat("-", 80)+"\u200b", "z: 1")},
			hit:    yamlviewport.Hit{Position: position.New(0, 84)},
			reveal: true,
			want:   true,
		},
		"wrap off revealed zero-width rune at the end of the widest line": {
			// The rune takes the cell past the right edge of the content,
			// as the end of the line does.
			setup:  func(m *yamlviewport.Model) { m.SetWordWrap(false) },
			docs:   []string{stringtest.LinesLF("k: "+strings.Repeat("-", 80)+"\u200b", "z: 1")},
			hit:    yamlviewport.Hit{Position: position.New(0, 83)},
			reveal: true,
			want:   true,
		},
		"wrap off revealed end of the widest line after a wide rune on a screen one cell wide": {
			// The screen shows the second cell of the wide rune.
			setup: func(m *yamlviewport.Model) {
				m.SetWordWrap(false)
				m.SetWidth(1)
			},
			docs:   []string{stringtest.LinesLF("k: "+strings.Repeat("-", 80)+"日", "z: 1")},
			hit:    yamlviewport.Hit{Position: position.New(0, 84)},
			reveal: true,
			want:   true,
		},
		"wrap off column before the window": {
			setup: func(m *yamlviewport.Model) {
				m.SetWordWrap(false)
				m.SetXOffset(10)
			},
			docs: []string{stringtest.LinesLF(dashes, "z: 1")},
			hit:  yamlviewport.Hit{Position: position.New(0, 3)},
		},
		"wrapped column past the right edge": {
			docs: []string{stringtest.LinesLF(dashes, "z: 1")},
			hit:  yamlviewport.Hit{Position: position.New(0, 63)},
			want: true,
		},
		"no room for a row": {
			setup:  func(m *yamlviewport.Model) { m.SetHeight(0) },
			docs:   []string{origin},
			hit:    yamlviewport.Hit{Position: position.New(0, 0)},
			reveal: true,
		},
		"no revision": {
			hit: yamlviewport.Hit{},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 44, 5)
			addRevisions(&m, tc.docs...)

			if tc.setup != nil {
				tc.setup(&m)
			}

			if tc.reveal {
				require.True(t, m.Reveal(tc.hit))
			}

			assert.Equal(t, tc.want, m.Shows(tc.hit), screenMessage(&m))
		})
	}
}

func TestViewport_TopHit(t *testing.T) {
	t.Parallel()

	// Revision 1 holds three lines in place of line 20 of revision 0, so
	// the unified diff shows three deleted rows before the inserted one.
	origin := yamltest.GenerateLines(60, "key%d: value")
	before := replaceLine(origin, 20, stringtest.JoinLF("gone: 1", "gone: 2", "gone: 3"))

	tcs := map[string]struct {
		setup   func(m *yamlviewport.Model)
		docs    []string
		offset  int
		topLine int
		want    yamlviewport.Hit
		ok      bool
	}{
		"first line": {
			docs: []string{origin},
			want: yamlviewport.Hit{Position: position.New(0, 0)},
			ok:   true,
		},
		"scrolled": {
			docs:    []string{origin},
			offset:  7,
			topLine: 7,
			want:    yamlviewport.Hit{Position: position.New(7, 0)},
			ok:      true,
		},
		"wrapped row": {
			// The top row is the second row of the line, and the Hit names
			// the first column of the line.
			docs:   []string{stringtest.LinesLF("k: "+strings.Repeat("-", 60), "z: 1")},
			offset: 1,
			want:   yamlviewport.Hit{Position: position.New(0, 0)},
			ok:     true,
		},
		"unified deleted line": {
			docs:    []string{before, origin},
			offset:  21,
			topLine: 21,
			want:    yamlviewport.Hit{Revision: 0, Position: position.New(21, 0)},
			ok:      true,
		},
		"unified inserted line": {
			docs:    []string{before, origin},
			offset:  23,
			topLine: 23,
			want:    yamlviewport.Hit{Revision: 1, Position: position.New(20, 0)},
			ok:      true,
		},
		"hunks": {
			// The hunk starts at row 17 of the unified diff. The first
			// held line is thus line 17 of the current revision, and
			// TopLine counts it as line 0.
			setup: func(m *yamlviewport.Model) { m.SetViewMode(yamlviewport.ViewModeHunks) },
			docs:  []string{before, origin},
			want:  yamlviewport.Hit{Revision: 1, Position: position.New(17, 0)},
			ok:    true,
		},
		"side by side left pane": {
			setup:   func(m *yamlviewport.Model) { m.SetViewMode(yamlviewport.ViewModeSideBySide) },
			docs:    []string{before, origin},
			offset:  30,
			topLine: 30,
			want:    yamlviewport.Hit{Revision: 0, Position: position.New(30, 0)},
			ok:      true,
		},
		"side by side placeholder in the left pane": {
			// The current revision inserts two lines at line 5, so the
			// left pane shows placeholders beside them.
			setup: func(m *yamlviewport.Model) { m.SetViewMode(yamlviewport.ViewModeSideBySide) },
			docs: []string{
				yamltest.GenerateLines(10, "key%d: value"),
				replaceLine(
					yamltest.GenerateLines(10, "key%d: value"),
					5,
					stringtest.JoinLF("new: 1", "new: 2", "key5: value"),
				),
			},
			offset:  6,
			topLine: 6,
			want:    yamlviewport.Hit{Revision: 1, Position: position.New(6, 0)},
			ok:      true,
		},
		"no revision": {},
		"no room for a row": {
			setup: func(m *yamlviewport.Model) { m.SetHeight(0) },
			docs:  []string{origin},
			want:  yamlviewport.Hit{Position: position.New(0, 0)},
			ok:    true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(testPrinter(), 44, 5)
			addRevisions(&m, tc.docs...)

			if tc.setup != nil {
				tc.setup(&m)
			}

			m.SetYOffset(tc.offset)

			hit, ok := m.TopHit()
			require.Equal(t, tc.ok, ok, screenMessage(&m))
			assert.Equal(t, tc.want, hit)

			if !ok {
				return
			}

			assert.Equal(t, tc.topLine, m.TopLine())

			// The Hit is one that the viewport reveals. A content area
			// without room for a row defers the scroll and shows nothing.
			require.True(t, m.Reveal(hit), screenMessage(&m))
			assert.Equal(t, m.VisibleRowCount() > 0, m.Shows(hit), screenMessage(&m))
		})
	}
}

func TestViewport_TopHit_Frame(t *testing.T) {
	t.Parallel()

	// A row in the frame of the printer's container style does not belong
	// to any line. TopHit names the nearest line for it, as TopLine does.
	m := testModel(framedPrinter(normalBorder()), 44, 5)
	setRevision(&m, yamltest.GenerateLines(20, "key%d: value"))

	hit, ok := m.TopHit()
	require.True(t, ok)
	assert.Equal(t, yamlviewport.Hit{Position: position.New(0, 0)}, hit)
	assert.Equal(t, 0, m.TopLine())

	// A window one row tall scrolls to the bottom frame row, which names
	// the last line.
	m.SetHeight(1)
	m.GotoBottom()

	hit, ok = m.TopHit()
	require.True(t, ok)
	assert.Equal(t, yamlviewport.Hit{Position: position.New(19, 0)}, hit)
	assert.Equal(t, 19, m.TopLine())
}

func TestViewport_TopHit_ZeroValue(t *testing.T) {
	t.Parallel()

	var m yamlviewport.Model

	_, ok := m.TopHit()
	assert.False(t, ok)
	assert.False(t, m.Shows(yamlviewport.Hit{}))

	_, ok = m.SearchMatch(0)
	assert.False(t, ok)
	assert.Empty(t, slices.Collect(m.SearchMatches()))
	assert.False(t, m.SetSearchIndex(0))
}
