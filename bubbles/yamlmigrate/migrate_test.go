package yamlmigrate_test

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	tea "charm.land/bubbletea/v2"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/bubbles/yamlmigrate"
	"go.jacobcolvin.com/niceyaml/edit"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/paths"
	"go.jacobcolvin.com/niceyaml/printer"
)

// menu is the document that the tests migrate.
const menu = `# The menu of the cafe.
version: 1
stars: 4 # From the guide.
wifi: guest
restaurant:
  name: Cafe
menu:
  - item: Bulle
    cost: "45 kr" # Bestseller.
  - item: Semla
    cost: "55 kr"
  - item: Tårta
    cost: "8 EUR"
`

// errStep is the problem of the step that [failing] returns.
var errStep = errors.New("the step fails")

// testSteps returns the steps that the tests run on [menu]. They are a
// rename of several places, a set that leaves one place, a move, a
// removal, and a set of one scalar. Each step names itself in its calls.
func testSteps() []yamlmigrate.DocumentOption {
	return []yamlmigrate.DocumentOption{
		yamlmigrate.WithStep(paths.MustParse("$.menu[*].cost"),
			func(_ context.Context, n *edit.Node) error {
				n.SetEditTitle("Rename cost to price")
				n.SetEditReason("v2 reads the price of each item from price.")

				return n.SetKey("price")
			},
		),
		yamlmigrate.WithStep(paths.MustParse("$.menu[*].price"),
			func(ctx context.Context, n *edit.Node) error {
				n.SetEditTitle("Make prices numbers")
				n.SetEditReason("v2 does arithmetic on prices.")

				text, _ := n.Scalar()

				kronor, ok := kronorOf(text)
				if !ok {
					return nil
				}

				return n.Set(ctx, kronor)
			},
		),
		yamlmigrate.WithStep(paths.MustParse("$.wifi"),
			func(_ context.Context, n *edit.Node) error {
				n.SetEditTitle("Move wifi")
				n.SetEditReason("v2 keeps the settings of the venue under restaurant.")

				return n.Move(paths.MustParse("$.restaurant.wifi"))
			},
		),
		yamlmigrate.WithStep(paths.MustParse("$.stars"),
			func(_ context.Context, n *edit.Node) error {
				n.SetEditTitle("Remove " + n.Key())

				return n.Remove(edit.WithReason("v2 does not show ratings"))
			},
		),
		yamlmigrate.WithStep(paths.MustParse("$.version"),
			func(ctx context.Context, n *edit.Node) error {
				n.SetEditTitle("Set the version")

				return n.Set(ctx, 2)
			},
		),
	}
}

// testTitles returns the title, the reason, and the path of each step of
// [testSteps].
func testTitles() [][3]string {
	return [][3]string{
		{"Rename cost to price", "v2 reads the price of each item from price.", "$.menu[*].cost"},
		{"Make prices numbers", "v2 does arithmetic on prices.", "$.menu[*].price"},
		{"Move wifi", "v2 keeps the settings of the venue under restaurant.", "$.wifi"},
		{"Remove stars", "", "$.stars"},
		{"Set the version", "", "$.version"},
	}
}

// kronorOf returns the number of a price such as "45 kr". It reports false
// for any other text.
func kronorOf(price string) (int, bool) {
	kronor, err := strconv.Atoi(strings.TrimSuffix(price, " kr"))

	return kronor, err == nil
}

// failing returns a step whose Func fails after it names the step.
func failing() yamlmigrate.DocumentOption {
	return yamlmigrate.WithStep(paths.MustParse("$.version"), func(_ context.Context, n *edit.Node) error {
		n.SetEditTitle("Fail")

		return errStep
	})
}

// testPrinter returns a printer that renders without styles.
func testPrinter() *printer.Printer {
	return yamltest.NewPlainPrinter(printer.WithGutter(printer.DefaultGutter()))
}

// menuPlanner returns a planner that runs steps on [menu].
func menuPlanner(t *testing.T, steps ...yamlmigrate.DocumentOption) *yamlmigrate.DocumentPlanner {
	t.Helper()

	source := niceyaml.NewSourceFromString(menu, niceyaml.WithName("menu.yaml"))

	return yamlmigrate.NewDocumentPlanner(yamltest.AllDocuments(t, source, 1)[0], steps...)
}

// testModel returns a walkthrough of steps on [menu], with a printer that
// renders without styles.
func testModel(t *testing.T, steps []yamlmigrate.DocumentOption, opts ...yamlmigrate.Option) yamlmigrate.Model {
	t.Helper()

	return sized(yamlmigrate.New(
		menuPlanner(t, steps...),
		append([]yamlmigrate.Option{yamlmigrate.WithPrinter(testPrinter())}, opts...)...,
	))
}

// sized returns m at the size of the tests.
//
//nolint:gocritic // hugeParam: value semantics match the Bubbles convention.
func sized(m yamlmigrate.Model) yamlmigrate.Model {
	m.SetWidth(90)
	m.SetHeight(24)

	return m
}

// text returns the text that the plan of m writes to its one file.
func text(t *testing.T, m *yamlmigrate.Model) string {
	t.Helper()

	plan := m.Plan()
	require.NotNil(t, plan)
	require.Len(t, plan.Files, 1)

	return plan.Files[0].After.Text()
}

// fileText holds what the tests compare of a [yamlmigrate.PlanFile].
type fileText struct {
	Name, Before, After string
	Blocked             bool
}

// fileTexts returns the name and the two texts of each file of files.
func fileTexts(files []yamlmigrate.PlanFile) []fileText {
	got := make([]fileText, len(files))
	for i, f := range files {
		got[i] = fileText{Name: f.Before.Name(), Before: f.Before.Text(), After: f.After.Text(), Blocked: f.Blocked}
	}

	return got
}

// decided returns the text after only the steps that the user decided. The
// plan of a walkthrough runs each step that the user did not decide yet,
// so decided skips those steps on a copy of m.
//
//nolint:gocritic // hugeParam: value semantics match the Bubbles convention.
func decided(t *testing.T, m yamlmigrate.Model) string {
	t.Helper()

	for !m.AtSummary() {
		m.Skip()
	}

	return text(t, &m)
}

// press returns the message of a press of the key that types r.
func press(r rune) tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: r, Text: string(r)}
}

// keys returns the message of a press of each named key. A name of one
// rune is the key that types it, and the other names are "enter", "esc",
// "space", "up", and "down".
func keys(names ...string) []tea.Msg {
	codes := map[string]tea.KeyPressMsg{
		"enter": {Code: tea.KeyEnter},
		"esc":   {Code: tea.KeyEscape},
		"space": {Code: tea.KeySpace, Text: " "},
		"up":    {Code: tea.KeyUp},
		"down":  {Code: tea.KeyDown},
	}

	msgs := make([]tea.Msg, len(names))

	for i, name := range names {
		if msg, ok := codes[name]; ok {
			msgs[i] = msg

			continue
		}

		r, _ := utf8.DecodeRuneInString(name)
		msgs[i] = press(r)
	}

	return msgs
}

// send updates m with each message in turn.
//
//nolint:gocritic // hugeParam: value semantics match the Bubbles convention.
func send(m yamlmigrate.Model, msgs ...tea.Msg) yamlmigrate.Model {
	for _, msg := range msgs {
		m, _ = m.Update(msg)
	}

	return m
}

// statuses returns the status of each outcome of m, or nil before the first
// outcome.
func statuses(m *yamlmigrate.Model) []yamlmigrate.Status {
	var got []yamlmigrate.Status

	for _, out := range m.Outcomes() {
		got = append(got, out.Status)
	}

	return got
}

func TestModel_Update(t *testing.T) {
	t.Parallel()

	const (
		accepted = yamlmigrate.StatusAccepted
		partial  = yamlmigrate.StatusPartial
		skipped  = yamlmigrate.StatusSkipped
	)

	tcs := map[string]struct {
		keys      []tea.Msg
		want      string
		statuses  []yamlmigrate.Status
		confirmed bool
		summary   bool
	}{
		"no keys": {
			want: menu,
		},
		"accept every step": {
			keys: keys("y", "y", "y", "y", "y", "y"),
			want: `# The menu of the cafe.
version: 2
restaurant:
  name: Cafe
  wifi: guest
menu:
  - item: Bulle
    price: 45 # Bestseller.
  - item: Semla
    price: 55
  - item: Tårta
    price: "8 EUR"
`,
			statuses:  []yamlmigrate.Status{accepted, accepted, accepted, accepted, accepted},
			confirmed: true,
			summary:   true,
		},
		// Without the rename, the step that reads price does not change
		// the text, so the walkthrough passes over it.
		"skip every step": {
			keys:     keys("n", "n", "n", "n"),
			want:     menu,
			statuses: []yamlmigrate.Status{skipped, skipped, skipped, skipped},
			summary:  true,
		},
		"skip at the summary does nothing": {
			keys:     keys("n", "n", "n", "n", "n"),
			want:     menu,
			statuses: []yamlmigrate.Status{skipped, skipped, skipped, skipped},
			summary:  true,
		},
		"a later step sees an accepted step": {
			keys: keys("y", "y"),
			want: strings.NewReplacer(
				`cost: "45 kr"`, "price: 45",
				`cost: "55 kr"`, "price: 55",
				"cost:", "price:",
			).Replace(menu),
			statuses: []yamlmigrate.Status{accepted, accepted},
		},
		"a step that changes nothing takes no decision": {
			keys: keys("n", "y"),
			want: strings.NewReplacer(
				"wifi: guest\n", "",
				"  name: Cafe\n", "  name: Cafe\n  wifi: guest\n",
			).Replace(menu),
			statuses: []yamlmigrate.Status{skipped, accepted},
		},
		"a place that is off keeps its text": {
			keys: keys("enter", "down", "space", "y"),
			want: strings.NewReplacer(
				`cost: "45 kr"`, `price: "45 kr"`,
				`cost: "8 EUR"`, `price: "8 EUR"`,
			).Replace(menu),
			statuses: []yamlmigrate.Status{partial},
		},
		"a place that is off and on again changes": {
			keys:     keys("enter", "down", "space", "x", "y"),
			want:     strings.ReplaceAll(menu, "cost:", "price:"),
			statuses: []yamlmigrate.Status{accepted},
		},
		"all on turns each place on": {
			keys:     keys("enter", "space", "down", "space", "a", "esc", "y"),
			want:     strings.ReplaceAll(menu, "cost:", "price:"),
			statuses: []yamlmigrate.Status{accepted},
		},
		"a step with every place off is skipped": {
			keys:     keys("enter", "space", "down", "space", "down", "space", "y"),
			want:     menu,
			statuses: []yamlmigrate.Status{skipped},
		},
		"the selection stops at the last place": {
			keys: keys("enter", "down", "down", "down", "down", "space", "up", "up", "up", "up", "space", "y"),
			want: strings.NewReplacer(
				`cost: "55 kr"`, `price: "55 kr"`,
			).Replace(menu),
			statuses: []yamlmigrate.Status{partial},
		},
		"undo drops the outcome of a step": {
			keys:     keys("y", "y", "u"),
			want:     strings.ReplaceAll(menu, "cost:", "price:"),
			statuses: []yamlmigrate.Status{accepted},
		},
		"undo at the first step does nothing": {
			keys: keys("u"),
			want: menu,
		},
		"undo turns the places of a step on": {
			keys:     keys("enter", "space", "y", "u", "y"),
			want:     strings.ReplaceAll(menu, "cost:", "price:"),
			statuses: []yamlmigrate.Status{accepted},
		},
		"undo leaves the summary": {
			keys:     keys("n", "n", "n", "n", "y", "u", "n"),
			want:     menu,
			statuses: []yamlmigrate.Status{skipped, skipped, skipped, skipped},
			summary:  true,
		},
		"a key of the viewport changes nothing": {
			keys: keys("j", "k", "v", "g"),
			want: menu,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := send(testModel(t, testSteps()), tc.keys...)

			assert.Equal(t, tc.want, decided(t, m))
			assert.Equal(t, tc.statuses, statuses(&m))
			assert.Equal(t, tc.confirmed, m.Confirmed())
			assert.Equal(t, tc.summary, m.AtSummary())
			assert.Equal(t, tc.summary, m.StepIndex() == m.StepCount())
		})
	}
}

func TestModel_Outcomes(t *testing.T) {
	t.Parallel()

	m := send(testModel(t, testSteps()), keys("y", "enter", "space", "y", "n", "y")...)

	// The rename edits each of its places. The next step can change two
	// prices, and the user turned off one of them. That step leaves the
	// price in another currency as it is.
	assert.Equal(t, []yamlmigrate.Outcome{
		{Step: "0", Title: "Rename cost to price", Status: yamlmigrate.StatusAccepted, Places: 3, Changed: 3},
		{Step: "1", Title: "Make prices numbers", Status: yamlmigrate.StatusPartial, Places: 2, Changed: 1},
		{Step: "2", Title: "Move wifi", Status: yamlmigrate.StatusSkipped, Places: 1},
		{Step: "3", Title: "Remove stars", Status: yamlmigrate.StatusAccepted, Places: 1, Changed: 1},
	}, m.Outcomes())

	// The skips name what the user turned down, as the planner takes it.
	assert.Equal(t, []yamlmigrate.Skip{{Step: "1", Places: []int{0}}, {Step: "2"}}, m.Skips())
}

func TestModel_StepIndex(t *testing.T) {
	t.Parallel()

	m := testModel(t, testSteps())
	assert.Equal(t, 0, m.StepIndex())
	assert.Equal(t, 5, m.StepCount())

	// The step after the rename reads the key that the rename writes.
	// Without the rename it does not change the text, so the walkthrough
	// passes over it. An undo of the skip and an accept of the rename lead
	// to it again.
	m.Skip()
	assert.Equal(t, 2, m.StepIndex())

	m.Undo()
	m.Accept()
	assert.Equal(t, 1, m.StepIndex())
}

func TestModel_Skips(t *testing.T) {
	t.Parallel()

	// The places that are off at the current step count as skips before
	// the user decides the step.
	m := send(testModel(t, testSteps()), keys("enter", "down", "space", "down", "space")...)
	assert.Equal(t, []yamlmigrate.Skip{{Step: "0", Places: []int{1, 2}}}, m.Skips())
	assert.Empty(t, m.Outcomes())

	m = send(m, keys("a")...)
	assert.Empty(t, m.Skips())
}

func TestModel_Plan(t *testing.T) {
	t.Parallel()

	// The plan runs each step that the user did not decide yet, so its
	// file holds the whole migration before the first decision.
	m := testModel(t, testSteps())

	plan := m.Plan()
	require.NotNil(t, plan)
	require.Len(t, plan.Steps, 5)
	assert.Contains(t, text(t, &m), "version: 2")

	m = send(m, keys("n", "n", "n", "n", "n")...)
	assert.Equal(t, menu, text(t, &m))
}

func TestModel_Plan_Skips(t *testing.T) {
	t.Parallel()

	// A planner plans the same migration for the same skips, so the
	// walkthrough asks for a plan only when the skips change.
	inner := menuPlanner(t, testSteps()...)
	calls := 0

	planner := planFunc(func(ctx context.Context, skips []yamlmigrate.Skip) (*yamlmigrate.Plan, error) {
		calls++

		return inner.Plan(ctx, skips)
	})

	m := sized(yamlmigrate.New(planner, yamlmigrate.WithPrinter(testPrinter())))

	assert.Equal(t, 1, calls)

	// An accept of a whole step and its undo keep the skips.
	m = send(m, keys("y", "u", "y")...)

	assert.Equal(t, 1, calls)
	assert.Equal(t, 1, m.StepIndex())

	// A skip and a place that the user turns off change them.
	m = send(m, keys("n")...)

	assert.Equal(t, 2, calls)

	m = send(m, keys("enter", "space")...)

	assert.Equal(t, 3, calls)
	assert.Equal(t, "Move wifi", m.Plan().Steps[2].Title)
}

// planFunc is a function that implements [yamlmigrate.Planner].
type planFunc func(ctx context.Context, skips []yamlmigrate.Skip) (*yamlmigrate.Plan, error)

func (f planFunc) Plan(ctx context.Context, skips []yamlmigrate.Skip) (*yamlmigrate.Plan, error) {
	return f(ctx, skips)
}

func TestModel_Err(t *testing.T) {
	t.Parallel()

	m := sized(yamlmigrate.New(planFunc(func(context.Context, []yamlmigrate.Skip) (*yamlmigrate.Plan, error) {
		return nil, errStep
	}), yamlmigrate.WithPrinter(testPrinter())))

	require.ErrorIs(t, m.Err(), errStep)
	assert.Nil(t, m.Plan())
	assert.Equal(t, 0, m.StepCount())
	assert.False(t, m.AtSummary())
	assert.Contains(t, m.View(), "The migration cannot plan: the step fails")

	// A walkthrough without a plan does not take a decision.
	m = send(m, keys("y", "n", "u", "enter")...)
	assert.False(t, m.Confirmed())
	assert.Empty(t, m.Outcomes())
}

func TestWithContext(t *testing.T) {
	t.Parallel()

	type ctxKey struct{}

	var got []any

	planner := planFunc(func(ctx context.Context, _ []yamlmigrate.Skip) (*yamlmigrate.Plan, error) {
		got = append(got, ctx.Value(ctxKey{}))

		return &yamlmigrate.Plan{}, nil
	})

	m := yamlmigrate.New(planner, yamlmigrate.WithContext(context.WithValue(t.Context(), ctxKey{}, "value")))
	assert.Equal(t, []any{"value"}, got)

	// A plan without steps opens on its summary.
	assert.True(t, m.AtSummary())
}

func TestModel_Accept(t *testing.T) {
	t.Parallel()

	t.Run("a step with a problem stays", func(t *testing.T) {
		t.Parallel()

		m := testModel(t, []yamlmigrate.DocumentOption{failing()})

		m.Accept()
		assert.Equal(t, 0, m.StepIndex())
		assert.Contains(t, m.View(), "This step cannot run")

		// The list of places does not open on such a step.
		m = send(m, keys("enter", "space")...)
		assert.Empty(t, m.Skips())

		m.Skip()
		assert.True(t, m.AtSummary())
		assert.Equal(t, []yamlmigrate.Status{yamlmigrate.StatusSkipped}, statuses(&m))
	})

	t.Run("the summary confirms", func(t *testing.T) {
		t.Parallel()

		m := testModel(t, nil)
		require.True(t, m.AtSummary())
		assert.False(t, m.Confirmed())

		m.Accept()
		assert.True(t, m.Confirmed())
		assert.Equal(t, menu, text(t, &m))
	})

	t.Run("undo takes the confirmation back", func(t *testing.T) {
		t.Parallel()

		m := testModel(t, testSteps()[:1])
		m.Accept()
		m.Accept()
		require.True(t, m.Confirmed())

		m.Undo()
		assert.False(t, m.Confirmed())
		assert.Empty(t, m.Outcomes())
		assert.Equal(t, menu, decided(t, m))
	})
}

func TestModel_Update_Copies(t *testing.T) {
	t.Parallel()

	// Update returns a changed copy, and the Model that it ran on keeps
	// its own steps and places.
	m := send(testModel(t, testSteps()), keys("y", "enter")...)

	off := send(m, keys("space", "y")...)
	on := send(m, keys("y")...)

	assert.Equal(t, 1, m.StepIndex())
	assert.Equal(t, []yamlmigrate.Status{yamlmigrate.StatusAccepted, yamlmigrate.StatusPartial}, statuses(&off))
	assert.Equal(t, []yamlmigrate.Status{yamlmigrate.StatusAccepted, yamlmigrate.StatusAccepted}, statuses(&on))
	assert.Contains(t, text(t, &off), `price: "45 kr"`)
	assert.Contains(t, text(t, &on), "price: 45")
}

func TestModel_SetWidth(t *testing.T) {
	t.Parallel()

	m := testModel(t, testSteps())

	m.SetWidth(-1)
	m.SetHeight(-1)
	assert.Equal(t, 0, m.Width())
	assert.Equal(t, 0, m.Height())
	assert.Empty(t, m.View())

	m.SetWidth(120)
	m.SetHeight(40)
	assert.Equal(t, 120, m.Width())
	assert.Equal(t, 40, m.Height())
}

func TestModel_DiffStats(t *testing.T) {
	t.Parallel()

	m := testModel(t, testSteps())

	// The rename changes the line of each of its places.
	stats := m.DiffStats()
	assert.Equal(t, 3, stats.Added)
	assert.Equal(t, 3, stats.Removed)

	// The summary counts only the lines that the accepted steps change.
	m = send(m, keys("n", "n", "y", "n")...)
	stats = m.DiffStats()
	assert.Equal(t, 0, stats.Added)
	assert.Equal(t, 1, stats.Removed)
}

func TestModel_Init(t *testing.T) {
	t.Parallel()

	m := testModel(t, testSteps())
	assert.Nil(t, m.Init())
}
