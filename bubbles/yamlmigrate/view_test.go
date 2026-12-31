package yamlmigrate_test

import (
	"cmp"
	"context"
	"strings"
	"testing"

	"charm.land/bubbles/v2/key"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/exp/golden"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	tea "charm.land/bubbletea/v2"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/bubbles/yamlmigrate"
	"go.jacobcolvin.com/niceyaml/edit"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/paths"
)

// helpKeys returns the key that each binding shows in a help row.
func helpKeys(bindings []key.Binding) []string {
	got := make([]string, len(bindings))

	for i, b := range bindings {
		got[i] = b.Help().Key + " " + b.Help().Desc
	}

	return got
}

func TestModel_View_Golden(t *testing.T) {
	t.Parallel()

	quit := key.NewBinding(key.WithKeys("q"), key.WithHelp("q", "quit"))

	tcs := map[string]struct {
		steps  []yamlmigrate.DocumentOption
		opts   []yamlmigrate.Option
		keys   []tea.Msg
		width  int
		height int
	}{
		"Rename": {},
		"RenameSideBySide": {
			keys:  keys("v", "v"),
			width: 120,
		},
		"RenameHunks": {
			keys: keys("v"),
		},
		"Places": {
			keys: keys("enter", "down", "space"),
		},
		"SetLeavesPlace": {
			keys: keys("y"),
		},
		"PassedOver": {
			keys: keys("n"),
		},
		"Move": {
			keys: keys("y", "y"),
		},
		"Remove": {
			keys: keys("y", "y", "y"),
		},
		"SetScalar": {
			keys: keys("y", "y", "y", "y"),
		},
		"Summary": {
			keys:   keys("y", "enter", "space", "y", "n", "y", "y"),
			height: 30,
		},
		"Problem": {
			steps: []yamlmigrate.DocumentOption{failing()},
		},
		"NoSteps": {
			steps: []yamlmigrate.DocumentOption{},
		},
		"Narrow": {
			width: 60,
		},
		"Short": {
			height: 6,
		},
		"TitleAndHelpKeys": {
			opts: []yamlmigrate.Option{
				yamlmigrate.WithTitle("v1 to v2"),
				yamlmigrate.WithHelpKeys(quit),
			},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			steps := tc.steps
			if steps == nil {
				steps = testSteps()
			}

			m := testModel(t, steps, tc.opts...)
			m.SetWidth(cmp.Or(tc.width, 90))
			m.SetHeight(cmp.Or(tc.height, 24))

			m = send(m, tc.keys...)

			// The current step renders in bold with every printer, so
			// the test strips the escape sequences.
			golden.RequireEqual(t, ansi.Strip(m.View()))
		})
	}
}

func TestModel_View(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		width, height int
		want          int
	}{
		"fills its rows":           {width: 90, height: 24, want: 24},
		"fills a tall window":      {width: 90, height: 60, want: 60},
		"fills a narrow window":    {width: 20, height: 10, want: 10},
		"needs a row for the body": {width: 90, height: 2, want: 1},
		"needs a width":            {width: 0, height: 24, want: 1},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := testModel(t, testSteps())
			m.SetWidth(tc.width)
			m.SetHeight(tc.height)

			rows := strings.Split(ansi.Strip(m.View()), "\n")
			assert.Len(t, rows, tc.want)

			for _, row := range rows {
				assert.LessOrEqual(t, ansi.StringWidth(row), tc.width)
			}
		})
	}
}

func TestModel_ShortHelp(t *testing.T) {
	t.Parallel()

	quit := key.NewBinding(key.WithKeys("q"), key.WithHelp("q", "quit"))

	tcs := map[string]struct {
		keys []tea.Msg
		want []string
	}{
		"step": {
			want: []string{"y accept", "n skip", "u undo", "enter places", "v view", "q quit"},
		},
		"places": {
			keys: keys("enter"),
			want: []string{"↑/↓ select", "space toggle", "a all on", "y accept", "n skip", "esc close", "q quit"},
		},
		"summary": {
			keys: keys("n", "n", "n", "n", "n"),
			want: []string{"y confirm", "u undo", "v view", "q quit"},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := send(testModel(t, testSteps(), yamlmigrate.WithHelpKeys(quit)), tc.keys...)

			assert.Equal(t, tc.want, helpKeys(m.ShortHelp()))
			assert.Equal(t, [][]string{tc.want}, [][]string{helpKeys(m.FullHelp()[0])})
		})
	}
}

func TestModel_View_KeyMap(t *testing.T) {
	t.Parallel()

	// A binding of the KeyMap that the parent changes acts and shows in
	// the help row, and one that the parent disables leaves the row.
	m := testModel(t, testSteps())
	m.KeyMap.Accept = key.NewBinding(key.WithKeys("o"), key.WithHelp("o", "ok"))
	m.KeyMap.Undo.SetEnabled(false)

	view := ansi.Strip(m.View())
	assert.Contains(t, view, "o ok")
	assert.NotContains(t, view, "u undo")

	m = send(m, keys("y", "u")...)
	assert.Equal(t, 0, m.StepIndex())

	m = send(m, keys("o")...)
	assert.Equal(t, 1, m.StepIndex())
}

func TestModel_View_Said(t *testing.T) {
	t.Parallel()

	// The calls of a step name it. With every place off, the step does not
	// make a call. The walkthrough then keeps the title and the reason of
	// the last plan that had them.
	m := send(testModel(t, testSteps()), keys("enter", "space", "down", "space", "down", "space")...)
	assert.Empty(t, m.Plan().Steps[0].Ops)

	view := ansi.Strip(m.View())
	assert.Contains(t, view, "▸ Rename cost to price")
	assert.Contains(t, view, "v2 reads the price of each item from price.")
}

func TestModel_View_Removals(t *testing.T) {
	t.Parallel()

	// A Set of a mapping drops the entries that its value lacks. The
	// summary lists each value that the plan removes, including such an
	// entry.
	m := testModel(t, []yamlmigrate.DocumentOption{
		yamlmigrate.WithStep(paths.MustParse("$.restaurant"), func(ctx context.Context, n *edit.Node) error {
			return n.Set(ctx, map[string]string{"title": "Cafe"}, edit.WithReason("v2 calls it a title"))
		}),
	})
	m = send(m, keys("y")...)

	require.True(t, m.AtSummary())
	require.Len(t, m.Plan().Removals, 1)
	assert.Contains(t, ansi.Strip(m.View()), "✗ Removes $.restaurant.name: v2 calls it a title")
}

func TestModel_View_Escapes(t *testing.T) {
	t.Parallel()

	// The name of a file, a title, and a reason come from outside the
	// walkthrough, so it draws their control characters as pictures.
	source := niceyaml.NewSourceFromString(menu, niceyaml.WithName("a\x1b[2J.yaml"))
	planner := yamlmigrate.NewDocumentPlanner(yamltest.AllDocuments(t, source, 1)[0],
		yamlmigrate.WithStep(paths.MustParse("$.version"), func(ctx context.Context, n *edit.Node) error {
			n.SetEditTitle("Set\x1b[2J the version")
			n.SetEditReason("v2\rreads it")

			return n.Set(ctx, 2)
		}),
	)

	view := sized(yamlmigrate.New(planner, yamlmigrate.WithPrinter(testPrinter()))).View()
	assert.NotContains(t, view, "\x1b[2J")
	assert.NotContains(t, view, "\r")
	assert.Contains(t, view, "a␛[2J.yaml")
	assert.Contains(t, view, "Set␛[2J the version")
	assert.Contains(t, view, "v2␍reads it")
}

func TestModel_View_Path(t *testing.T) {
	t.Parallel()

	// A path that Apply refuses is a problem of the step.
	m := testModel(t, []yamlmigrate.DocumentOption{
		yamlmigrate.WithStep(paths.MustParse("$.version~"), func(context.Context, *edit.Node) error {
			return errStep
		}),
	})

	view := ansi.Strip(m.View())
	assert.Contains(t, view, "This step cannot run")

	// The step did not name itself, so the list of steps shows its path.
	assert.Contains(t, view, "▸ $.version~")
}
