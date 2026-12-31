package yamlmigrate_test

import (
	"context"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/bubbles/yamlmigrate"
	"go.jacobcolvin.com/niceyaml/edit"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/paths"
)

// items is a document whose step removes the item a and sets x of each
// other item, so the removal moves the items after it.
const items = "items:\n  - name: a\n    x: 1\n  - name: b\n    x: 2\n  - name: c\n    x: 3\n"

// itemsModel returns a walkthrough of one step on [items].
func itemsModel(t *testing.T) yamlmigrate.Model {
	t.Helper()

	source := niceyaml.NewSourceFromString(items, niceyaml.WithName("items.yaml"))
	planner := yamlmigrate.NewDocumentPlanner(yamltest.AllDocuments(t, source, 1)[0],
		yamlmigrate.WithStep(paths.MustParse("$.items[*]"), func(ctx context.Context, n *edit.Node) error {
			name, _ := n.At(paths.Current().Child("name")).Scalar()
			if name == "a" {
				return n.Remove()
			}

			return n.At(paths.Current().Child("x")).Set(ctx, 99)
		}),
	)

	return sized(yamlmigrate.New(planner, yamlmigrate.WithPrinter(testPrinter())))
}

// rowAfter returns the row of view after the first row that holds text.
func rowAfter(t *testing.T, view, text string) string {
	t.Helper()

	rows := strings.Split(view, "\n")
	for i, row := range rows[:len(rows)-1] {
		if strings.Contains(row, text) {
			return rows[i+1]
		}
	}

	require.Fail(t, "no row holds "+text)

	return ""
}

func TestModel_View_Marks(t *testing.T) {
	t.Parallel()

	t.Run("a place names its value in the text before the step", func(t *testing.T) {
		t.Parallel()

		// The removal of the first item moves the items after it. The
		// list still names each value by its path before the step, with
		// the value that the path holds there.
		view := ansi.Strip(send(itemsModel(t), keys("enter")...).View())

		assert.Contains(t, view, "$.items[0]  removed")
		assert.Contains(t, view, "$.items[1].x  2 → 99")
		assert.Contains(t, view, "$.items[2].x  3 → 99")
	})

	t.Run("a note marks a place that is off where the text holds it", func(t *testing.T) {
		t.Parallel()

		// Without the last place, the step still removes the first item,
		// so the last item moves up. The view shows the note below the
		// value of that item, and the value that the step set does not get
		// one.
		view := ansi.Strip(send(itemsModel(t), keys("enter", "down", "down", "space")...).View())

		assert.Contains(t, rowAfter(t, view, "x: 3"), "skipped")
		assert.NotContains(t, rowAfter(t, view, "x: 99"), "skipped")
	})

	t.Run("a note marks each place that is off", func(t *testing.T) {
		t.Parallel()

		// Without the removal, each item keeps its path.
		m := send(itemsModel(t), keys("enter", "space", "down", "down", "space")...)
		view := ansi.Strip(m.View())

		assert.Contains(t, rowAfter(t, view, "- name: a"), "skipped")
		assert.Contains(t, rowAfter(t, view, "x: 3"), "skipped")
		assert.NotContains(t, rowAfter(t, view, "x: 99"), "skipped")
	})
}
