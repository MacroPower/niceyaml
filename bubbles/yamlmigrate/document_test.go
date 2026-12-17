package yamlmigrate_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/bubbles/yamlmigrate"
	"go.jacobcolvin.com/niceyaml/edit"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/paths"
)

func TestDocumentPlanner_Plan(t *testing.T) {
	t.Parallel()

	t.Run("runs each step on the text of the steps before it", func(t *testing.T) {
		t.Parallel()

		plan, err := menuPlanner(t, testSteps()...).Plan(t.Context(), nil)
		require.NoError(t, err)
		require.NoError(t, plan.Err)
		require.Len(t, plan.Steps, 5)

		titles := testTitles()

		for i, s := range plan.Steps {
			require.NoError(t, s.Err)
			assert.Equal(t, "menu.yaml", s.Before.Name())
			assert.Equal(t, "menu.yaml", s.After.Name())
			assert.Empty(t, s.Group)

			got := [3]string{s.Title, s.Reason, s.Path.String()}
			assert.Equal(t, titles[i], got)

			if i > 0 {
				assert.Same(t, plan.Steps[i-1].After, s.Before)
			}
		}

		assert.Equal(t, menu, plan.Steps[0].Before.Text())
		assert.Equal(t, []fileText{{
			Name:   "menu.yaml",
			Before: menu,
			After:  plan.Steps[4].After.Text(),
		}}, fileTexts(plan.Files))

		// The record of a step holds its calls that changed the text and
		// each place that its path selected.
		require.Len(t, plan.Steps[0].Ops, 3)
		assert.Equal(t, edit.OpRename, plan.Steps[0].Ops[0].Kind)
		assert.Empty(t, plan.Steps[0].Ops[0].Reason)
		require.Len(t, plan.Steps[0].Places, 3)
		assert.Equal(t, "$.menu[0].cost", plan.Steps[0].Places[0].Before.String())
		assert.Equal(t, "$.menu[0].price", plan.Steps[0].Places[0].After.String())

		// The step leaves the price in another currency, so it has two
		// Ops for its three places.
		require.Len(t, plan.Steps[1].Ops, 2)
	})

	t.Run("leaves out the skips", func(t *testing.T) {
		t.Parallel()

		plan, err := menuPlanner(t, testSteps()...).Plan(t.Context(), []yamlmigrate.Skip{
			{Step: "0", Places: []int{1}},
			{Step: "3"},
			{Step: "9"},
		})
		require.NoError(t, err)

		after := plan.Files[0].After.Text()
		assert.Contains(t, after, "price: 45")
		assert.Contains(t, after, `cost: "55 kr"`)
		assert.Contains(t, after, "stars: 4")

		// A step that the plan leaves out keeps its place in the list,
		// and it does not change the text.
		require.Len(t, plan.Steps, 5)
		assert.Equal(t, plan.Steps[3].Before.Text(), plan.Steps[3].After.Text())
		assert.Empty(t, plan.Steps[3].Ops)
		assert.Len(t, plan.Steps[0].Ops, 2)

		// The calls of a step name it, so a step that the plan leaves
		// out does not have a title.
		assert.Equal(t, "Rename cost to price", plan.Steps[0].Title)
		assert.Empty(t, plan.Steps[3].Title)
	})

	t.Run("names a step from the document", func(t *testing.T) {
		t.Parallel()

		// The last call of a step names it. A step that does not name
		// itself does not have a title, and neither does a step whose
		// path does not select a place.
		priced := func(_ context.Context, n *edit.Node) error {
			price, _ := n.Scalar()
			n.SetEditTitle("Read " + price)
			n.SetEditReason("the last price is " + price)

			return nil
		}

		quiet := func(context.Context, *edit.Node) error {
			return nil
		}

		planner := menuPlanner(t,
			yamlmigrate.WithStep(paths.MustParse("$.menu[*].cost"), priced),
			yamlmigrate.WithStep(paths.MustParse("$.version"), quiet),
			yamlmigrate.WithStep(paths.MustParse("$.absent"), priced),
		)

		plan, err := planner.Plan(t.Context(), nil)
		require.NoError(t, err)

		got := make([][]string, 0, len(plan.Steps))
		for _, s := range plan.Steps {
			got = append(got, []string{s.Title, s.Reason})
		}

		assert.Equal(t, [][]string{{"Read 8 EUR", "the last price is 8 EUR"}, {"", ""}, {"", ""}}, got)

		// A step takes its title from the places that the plan runs.
		plan, err = planner.Plan(t.Context(), []yamlmigrate.Skip{{Step: "0", Places: []int{2}}})
		require.NoError(t, err)
		assert.Equal(t, "Read 55 kr", plan.Steps[0].Title)
	})

	t.Run("reports a step that fails and runs the steps after it", func(t *testing.T) {
		t.Parallel()

		steps := append([]yamlmigrate.DocumentOption{failing()}, testSteps()[4:]...)

		plan, err := menuPlanner(t, steps...).Plan(t.Context(), nil)
		require.NoError(t, err)
		require.Len(t, plan.Steps, 2)

		// The calls of a step that fails still name it.
		require.ErrorIs(t, plan.Steps[0].Err, errStep)
		assert.Equal(t, "Fail", plan.Steps[0].Title)
		assert.Equal(t, menu, plan.Steps[0].After.Text())
		require.NoError(t, plan.Steps[1].Err)
		assert.Contains(t, plan.Files[0].After.Text(), "version: 2")
	})

	t.Run("edits the document that it takes", func(t *testing.T) {
		t.Parallel()

		source := niceyaml.NewSourceFromString("version: 1\n---\nversion: 1\n")
		planner := yamlmigrate.NewDocumentPlanner(yamltest.AllDocuments(t, source, 2)[1], testSteps()[4:]...)

		plan, err := planner.Plan(t.Context(), nil)
		require.NoError(t, err)

		// Each step shows the text of the whole file, and it names the
		// document that its paths read.
		assert.Equal(t, "version: 1\n---\nversion: 2\n", plan.Files[0].After.Text())
		assert.Equal(t, "version: 1\n---\nversion: 2\n", plan.Steps[0].After.Text())
		assert.Equal(t, 1, plan.Steps[0].Document)
	})
}

func TestNewDocumentPlanner(t *testing.T) {
	t.Parallel()

	t.Run("plans without a step", func(t *testing.T) {
		t.Parallel()

		plan, err := menuPlanner(t).Plan(t.Context(), nil)
		require.NoError(t, err)
		assert.Empty(t, plan.Steps)
		assert.Equal(t, []fileText{{Name: "menu.yaml", Before: menu, After: menu}}, fileTexts(plan.Files))
	})

	t.Run("keeps the settings of the source", func(t *testing.T) {
		t.Parallel()

		// The texts of a plan parse as the file does, so they keep the
		// name and the limits of its Source.
		source := niceyaml.NewSourceFromString(menu, niceyaml.WithName("menu.yaml"), niceyaml.WithByteLimit(1<<21))
		planner := yamlmigrate.NewDocumentPlanner(yamltest.AllDocuments(t, source, 1)[0], testSteps()...)

		plan, err := planner.Plan(t.Context(), nil)
		require.NoError(t, err)

		for _, s := range plan.Steps {
			assert.Equal(t, 1<<21, s.Before.ByteLimit())
			assert.Equal(t, 1<<21, s.After.ByteLimit())
		}

		assert.Same(t, source, plan.Files[0].Before)
		assert.Equal(t, 1<<21, plan.Files[0].After.ByteLimit())
		assert.Equal(t, "menu.yaml", plan.Files[0].After.Name())
	})

	t.Run("refuses a document that the edit package refuses", func(t *testing.T) {
		t.Parallel()

		source := niceyaml.NewSourceFromString("a: [1, 2\n")
		planner := yamlmigrate.NewDocumentPlanner(yamltest.AllDocuments(t, source, 1)[0], testSteps()...)

		plan, err := planner.Plan(t.Context(), nil)
		require.Error(t, err)
		assert.Nil(t, plan)
	})
}

func TestWithLabel(t *testing.T) {
	t.Parallel()

	plan, err := menuPlanner(t, append(testSteps(), yamlmigrate.WithLabel("v2"))...).Plan(t.Context(), nil)
	require.NoError(t, err)

	for _, s := range plan.Steps {
		assert.Equal(t, "v2", s.Label)
	}

	// Without the option, a step does not have a label.
	plan, err = menuPlanner(t, testSteps()...).Plan(t.Context(), nil)
	require.NoError(t, err)
	assert.Empty(t, plan.Steps[0].Label)
}

func TestWithEditOptions(t *testing.T) {
	t.Parallel()

	// A step cannot edit a protected value, so the step fails.
	protect := yamlmigrate.WithEditOptions(edit.WithProtected(paths.MustParse("$.version")))

	plan, err := menuPlanner(t, append(testSteps()[4:], protect)...).Plan(t.Context(), nil)
	require.NoError(t, err)
	require.ErrorIs(t, plan.Steps[0].Err, edit.ErrProtected)

	// The step gets the context of the plan.
	type ctxKey struct{}

	var got any

	step := yamlmigrate.WithStep(paths.MustParse("$.version"), func(ctx context.Context, _ *edit.Node) error {
		got = ctx.Value(ctxKey{})

		return nil
	})

	_, err = menuPlanner(t, step).Plan(context.WithValue(t.Context(), ctxKey{}, "value"), nil)
	require.NoError(t, err)
	assert.Equal(t, "value", got)
}
