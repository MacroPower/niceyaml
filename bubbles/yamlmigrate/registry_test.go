package yamlmigrate_test

import (
	"context"
	"testing"
	"testing/fstest"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/exp/golden"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/niceyaml/bubbles/yamlmigrate"
	"go.jacobcolvin.com/niceyaml/edit"
	"go.jacobcolvin.com/niceyaml/input"
	"go.jacobcolvin.com/niceyaml/manifest"
	"go.jacobcolvin.com/niceyaml/paths"
	"go.jacobcolvin.com/niceyaml/schema"
)

// configRegistry returns a registry of one kind, Config, whose documents
// have a version field and do not have a kind field. Version 2 renames
// port to listen and removes debug. Its schema refuses a document that
// still writes port.
func configRegistry() *manifest.Registry {
	return manifest.MustNewRegistry(
		manifest.WithVersionOnly(paths.Doc().Child("version")),
		manifest.WithKinds(manifest.NewKind[map[string]any]("Config",
			manifest.NameField(paths.Doc().Child("name")),
			manifest.Version("1"),
			manifest.Version(
				"2",
				manifest.Schema(schema.Embedded([]byte(`{"not": {"required": ["port"]}}`))),
				manifest.Migrate(paths.Doc().Child("port"), func(_ context.Context, n *edit.Node) error {
					n.SetEditTitle("Rename " + n.Key() + " to listen")
					n.SetEditReason("2 reads the port from listen.")

					return n.SetKey("listen")
				}),
				manifest.Migrate(paths.Doc().Child("debug"), func(_ context.Context, n *edit.Node) error {
					return n.Remove(edit.WithReason("2 logs through the flag"))
				}),
			),
		)),
	)
}

// configFiles returns an input of two files of version 1 and one file of
// version 2.
func configFiles() input.Input {
	return input.FS(fstest.MapFS{
		"config/api.yaml": {Data: []byte("version: \"1\"\nname: api\nport: 80\ndebug: true\n")},
		"config/web.yaml": {Data: []byte("version: \"1\"\nname: web\nport: 8080\n")},
		"config/new.yaml": {Data: []byte("version: \"2\"\nname: new\nlisten: 1\n")},
	}, "config")
}

func TestRegistryPlanner_Plan(t *testing.T) {
	t.Parallel()

	planner := yamlmigrate.NewRegistryPlanner(configRegistry(), configFiles())
	assert.Nil(t, planner.Last())

	plan, err := planner.Plan(t.Context(), nil)
	require.NoError(t, err)
	require.NoError(t, plan.Err)
	require.NotNil(t, planner.Last())

	// The plan holds the steps of each document that migrates, grouped by
	// its file and its document. A step that does not name itself does not
	// have a title.
	got := make([][]string, 0, len(plan.Steps))
	for _, s := range plan.Steps {
		got = append(got, []string{s.Group, s.Before.Name(), s.Title, s.Reason})
	}

	assert.Equal(t, [][]string{
		{"config/api.yaml: Config api", "config/api.yaml", "Rename port to listen", "2 reads the port from listen."},
		{"config/api.yaml: Config api", "config/api.yaml", "", ""},
		{"config/web.yaml: Config web", "config/web.yaml", "Rename port to listen", "2 reads the port from listen."},
		{"config/web.yaml: Config web", "config/web.yaml", "", ""},
	}, got)

	// Each step shows the text of its document, and the files hold what
	// the plan writes. The plan leaves out a file that is up to date.
	assert.Equal(t, "version: \"1\"\nname: api\nlisten: 80\ndebug: true\n", plan.Steps[0].After.Text())
	assert.Equal(t, []fileText{
		{
			Name:   "config/api.yaml",
			Before: "version: \"1\"\nname: api\nport: 80\ndebug: true\n",
			After:  "version: \"2\"\nname: api\nlisten: 80\n",
		},
		{
			Name:   "config/web.yaml",
			Before: "version: \"1\"\nname: web\nport: 8080\n",
			After:  "version: \"2\"\nname: web\nlisten: 8080\n",
		},
	}, fileTexts(plan.Files))

	// A skip names a step by the ID of an earlier plan. The schema needs
	// the rename, so a plan without it blocks the file.
	plan, err = planner.Plan(t.Context(), []yamlmigrate.Skip{
		{Step: plan.Steps[1].ID},
		{Step: plan.Steps[2].ID},
		{Step: "unknown"},
	})
	require.NoError(t, err)
	require.Error(t, plan.Err)

	assert.Equal(t, "version: \"2\"\nname: api\nlisten: 80\ndebug: true\n", plan.Files[0].After.Text())
	assert.Equal(t, fileText{
		Name:    "config/web.yaml",
		Before:  "version: \"1\"\nname: web\nport: 8080\n",
		After:   "version: \"1\"\nname: web\nport: 8080\n",
		Blocked: true,
	}, fileTexts(plan.Files)[1])
	assert.Equal(t, []string{"config/web.yaml"}, planner.Last().Blocked())

	// A plan does not read the name of a document that fails a check, so
	// the group keeps the name of the earlier plan.
	require.Len(t, plan.Steps, 4)
	assert.Empty(t, planner.Last().Edits()[2].Name)
	assert.Equal(t, "config/web.yaml: Config web", plan.Steps[2].Group)
}

func TestRegistryPlanner_Plan_Groups(t *testing.T) {
	t.Parallel()

	// Two documents of one kind that do not hold a name each have a group
	// of their own. The group of the second one holds the number of the
	// document in its file.
	files := input.FS(fstest.MapFS{
		"config/api.yaml": {Data: []byte("version: \"1\"\nport: 80\n---\nversion: \"1\"\nport: 81\n")},
	}, "config")

	plan, err := yamlmigrate.NewRegistryPlanner(configRegistry(), files).Plan(t.Context(), nil)
	require.NoError(t, err)

	var groups []string

	for _, s := range plan.Steps {
		groups = append(groups, s.Group)
	}

	assert.Equal(t, []string{
		"config/api.yaml: Config",
		"config/api.yaml: Config",
		"config/api.yaml: Config document 2",
		"config/api.yaml: Config document 2",
	}, groups)
}

func TestRegistryPlanner_Plan_Input(t *testing.T) {
	t.Parallel()

	// A planner that cannot read its input does not return a plan.
	planner := yamlmigrate.NewRegistryPlanner(configRegistry(), input.FS(fstest.MapFS{}, "missing"))

	plan, err := planner.Plan(t.Context(), nil)
	require.Error(t, err)
	assert.Nil(t, plan)
	assert.Nil(t, planner.Last())
}

func TestRegistryPlanner_View_Golden(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		keys []string
	}{
		"FirstDocument":  {},
		"SecondDocument": {keys: []string{"y", "y"}},
		"Summary":        {keys: []string{"y", "y", "y"}},
		"SummaryFile":    {keys: []string{"y", "y", "y", "down"}},
		"SummaryBlocked": {keys: []string{"y", "y", "n"}},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			planner := yamlmigrate.NewRegistryPlanner(configRegistry(), configFiles())
			m := sized(yamlmigrate.New(planner, yamlmigrate.WithPrinter(testPrinter())))
			m = send(m, keys(tc.keys...)...)

			golden.RequireEqual(t, ansi.Strip(m.View()))
		})
	}
}

func TestRegistryPlanner_Last(t *testing.T) {
	t.Parallel()

	// After the user confirms, the last plan of the planner leaves out
	// what the user turned down, and the program applies it.
	planner := yamlmigrate.NewRegistryPlanner(configRegistry(), configFiles())
	m := sized(yamlmigrate.New(planner, yamlmigrate.WithPrinter(testPrinter())))
	m = send(m, keys("y", "n", "y", "y")...)
	require.True(t, m.Confirmed())

	files := planner.Last().Files()
	require.Len(t, files, 2)
	assert.Equal(t, "version: \"2\"\nname: api\nlisten: 80\ndebug: true\n", files[0].After())
	assert.Equal(t, "version: \"2\"\nname: web\nlisten: 8080\n", files[1].After())
}
