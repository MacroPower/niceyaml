package manifest_test

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	"go.jacobcolvin.com/niceyaml"
	"go.jacobcolvin.com/niceyaml/diff"
	"go.jacobcolvin.com/niceyaml/edit"
	"go.jacobcolvin.com/niceyaml/input"
	"go.jacobcolvin.com/niceyaml/internal/yamltest"
	"go.jacobcolvin.com/niceyaml/line"
	"go.jacobcolvin.com/niceyaml/manifest"
	"go.jacobcolvin.com/niceyaml/matcher"
	"go.jacobcolvin.com/niceyaml/paths"
	"go.jacobcolvin.com/niceyaml/position"
	"go.jacobcolvin.com/niceyaml/printer"
	"go.jacobcolvin.com/niceyaml/schema"
)

// menuV1Doc holds the documents of menuDoc at cafe.jacobcolvin.com/v1.
var menuV1Doc = stringtest.LinesLF(
	"# Fika menu, updated each season.",
	"apiVersion: cafe.jacobcolvin.com/v1",
	"kind: MenuItem",
	"metadata:",
	"  name: kanelbulle",
	"spec:",
	"  price: 45 # kr",
	"  tags:",
	"    - vegan",
	"---",
	"apiVersion: cafe.jacobcolvin.com/v1",
	"kind: MenuItem",
	"metadata:",
	"  name: semla",
	"spec:",
	"  price: 65",
	"  tags: [seasonal]",
	"  legacyPricing: true",
)

// planOf plans the migration of files in the directory config of a file
// system, with the registry of opts.
func planOf(t *testing.T, opts []manifest.RegistryOption, files map[string]string,
	load ...manifest.LoadOption,
) *manifest.Plan {
	t.Helper()

	reg := manifest.MustNewRegistry(opts...)

	plan, err := reg.PlanMigration(t.Context(), configFS(files), load...)
	require.NotNil(t, plan)
	require.Equal(t, plan.Err(), err)
	requireReloads(t, reg, plan, nil, load...)

	return plan
}

// requireReloads loads the new text of each file of plan, with the text of
// each other file that the plan read, through reg with in and load. It
// skips the checks of the set. A rewrite never writes a document that a
// load then rejects. So the load of a plan without problems passes, and
// each object is up to date. Files of the directory config load as
// [configFS] reads them, so in applies to them.
func requireReloads(t *testing.T, reg *manifest.Registry, plan *manifest.Plan, in []input.Option,
	load ...manifest.LoadOption,
) {
	t.Helper()

	if plan.Err() != nil || len(plan.Files()) == 0 {
		return
	}

	after := make(map[string]string)
	for _, f := range plan.Files() {
		after[f.Source().Name()] = f.After()
	}

	var (
		srcs  []*niceyaml.Source
		files = make(map[string]string)
	)

	for _, src := range plan.Sources() {
		text, ok := after[src.Name()]
		if !ok {
			text = src.Text()
		}

		srcs = append(srcs, niceyaml.NewSourceFromString(text, niceyaml.WithName(src.Name())))

		if name, ok := strings.CutPrefix(src.Name(), "config/"); ok {
			files[name] = text
		}
	}

	src := input.Sources(srcs...)
	if len(files) == len(srcs) {
		src = configFS(files, in...)
	}

	set, err := reg.Load(t.Context(), src, append(load, manifest.WithSetChecks(false))...)
	require.NoError(t, err)

	for o := range set.Objects() {
		assert.True(t, o.UpToDate, "%s %q is up to date", o.Kind, o.Name)
	}
}

// rejects returns a [manifest.WithIgnore] whose matcher returns an error
// for each document that holds a value at p.
func rejects(p paths.Path) manifest.RegistryOption {
	exists := matcher.Exists(p)

	return manifest.WithIgnore(matcher.Func(func(ctx context.Context, doc *niceyaml.Node) (bool, error) {
		ok, err := exists.Match(ctx, doc)
		if err != nil || !ok {
			return false, err //nolint:wrapcheck // The load binds the error of a matcher.
		}

		return false, niceyaml.NewError("matcher fails", niceyaml.AtPath(p))
	}))
}

// oneVersion returns a [manifest.WithIgnore] whose matcher returns an
// error for each document of a file whose documents declare different
// versions.
func oneVersion() manifest.RegistryOption {
	version := paths.Doc().Child("apiVersion")

	return manifest.WithIgnore(matcher.Func(func(ctx context.Context, doc *niceyaml.Node) (bool, error) {
		own, err := doc.DecodeAt[string](ctx, version)
		if err != nil {
			return false, err //nolint:wrapcheck // The load binds the error of a matcher.
		}

		for _, other := range doc.Source().Documents() {
			got, err := other.DecodeAt[string](ctx, version)
			if err != nil {
				return false, err //nolint:wrapcheck // The load binds the error of a matcher.
			}

			if got != own {
				return false, errors.New("documents declare different versions")
			}
		}

		return false, nil
	}))
}

// headers returns the header of each file of plan.
func headers(plan *manifest.Plan) []string {
	var got []string

	for _, f := range plan.Files() {
		got = append(got, f.Header())
	}

	return got
}

// afters returns the new text of each file of plan.
func afters(plan *manifest.Plan) []string {
	var got []string

	for _, f := range plan.Files() {
		got = append(got, f.After())
	}

	return got
}

func TestRegistry_PlanMigration(t *testing.T) {
	t.Parallel()

	// A document whose kind is misspelled, after the documents of a file.
	misspelled := stringtest.LinesLF("---", "apiVersion: cafe.jacobcolvin.com/v1", "kind: Menuitem")

	// A registry that reads plain documents as Cafe, with the kind field
	// at kind.
	unversioned := func(opts ...manifest.RegistryOption) []manifest.RegistryOption {
		return append(opts, manifest.WithAppName("cafe"), manifest.WithKinds(manifest.NewKind[Cafe]("Cafe",
			manifest.Unversioned(),
			manifest.Version("cafe.jacobcolvin.com/v1"),
		)))
	}

	// A registry that reads plain documents as Cafe, with the version
	// field at meta.version and the kind field at kind.
	metaVersion := []manifest.RegistryOption{
		manifest.WithAppName("cafe"),
		manifest.WithVersionField(paths.MustParse("$.meta.version")),
		manifest.WithKindField(paths.Doc().Child("kind")),
		manifest.WithKinds(manifest.NewKind[map[string]any]("Cafe",
			manifest.Unversioned(),
			manifest.Version("v1"),
			manifest.Version("v2"),
		)),
	}

	// The input of a reference document whose anchor b holds a spec.
	baseReference := []input.Option{
		input.WithSourceOptions(niceyaml.WithReferences(
			niceyaml.NewSourceFromString("base: &b {spec: {seats: 5}}\n"),
		)),
	}

	tcs := map[string]struct {
		files   map[string]string
		opts    []manifest.RegistryOption
		in      []input.Option
		load    []manifest.LoadOption
		headers []string
		afters  []string
		blocked []string
		summary string
		err     string
		warns   string
	}{
		"example directory": {
			opts:  cafeOptions(),
			files: exampleFiles,
			headers: []string{
				`config/hours.yaml: Hours "weekday" from cafe.jacobcolvin.com/v1alpha1 to cafe.jacobcolvin.com/v1`,
				`config/menu.yaml: MenuItem "kanelbulle" from cafe.jacobcolvin.com/v1beta1 to cafe.jacobcolvin.com/v1`,
			},
			afters: []string{
				stringtest.LinesLF(
					"apiVersion: cafe.jacobcolvin.com/v1",
					"kind: Hours",
					"metadata:",
					"  name: weekday",
					"spec:",
					`  open: "07:00" # summer hours`,
					`  close: "19:00"`,
				),
				menuV1Doc,
			},
			summary: "2 files to migrate, 1 up to date, nothing written",
		},
		"byte order mark after the header of a later document": {
			// YAML does not allow a mark inside a document.
			opts:    cafeOptions(),
			files:   map[string]string{"hours.yaml": cafeDoc + "---\n\ufeff" + hoursDoc},
			blocked: []string{"config/hours.yaml"},
			summary: "1 file not migrated, nothing written",
			// The error of the mark, and the warning of the old version.
			err: "config: 1 error, 1 warning",
		},
		"field that a Set of its mapping drops": {
			opts:  seatOptions(dropMotto),
			files: map[string]string{"cafe.yaml": seatedDoc},
			headers: []string{
				stringtest.JoinLF(
					"config/cafe.yaml: Cafe from v1 to v2",
					"  removes $.spec.motto",
				),
			},
			afters: []string{stringtest.LinesLF(
				"apiVersion: v2",
				"kind: Cafe",
				"spec:",
				"  seats: 4",
			)},
			summary: "1 file to migrate, nothing written",
		},
		"removal": {
			opts: drinkOptions(false),
			files: map[string]string{
				"drink.yaml": drinkDoc + stringtest.LinesLF(
					"  # Matches the brand palette.",
					"  color: red # or hex",
					"  size: S",
				),
			},
			headers: []string{
				stringtest.JoinLF(
					"config/drink.yaml: Drink from cafe.jacobcolvin.com/v1beta1 to cafe.jacobcolvin.com/v1",
					"  removes $.spec.color: menu colors moved to the theme of the Cafe",
				),
			},
			afters: []string{stringtest.LinesLF(
				"apiVersion: cafe.jacobcolvin.com/v1",
				"kind: Drink",
				"metadata:",
				"  name: kaffe",
				"spec:",
				"  size: small",
			)},
			summary: "1 file to migrate, nothing written",
		},
		"quoted type fields": {
			opts: drinkOptions(false),
			files: map[string]string{
				"drink.yaml": stringtest.LinesLF(
					`apiVersion: "cafe.jacobcolvin.com/v1beta1" # since 2024`,
					"kind: 'Drink'",
					"spec:",
					"  size: S",
				),
			},
			headers: []string{
				"config/drink.yaml: Drink from cafe.jacobcolvin.com/v1beta1 to cafe.jacobcolvin.com/v1",
			},
			afters: []string{stringtest.LinesLF(
				`apiVersion: "cafe.jacobcolvin.com/v1" # since 2024`,
				"kind: 'Drink'",
				"spec:",
				"  size: small",
			)},
			summary: "1 file to migrate, nothing written",
		},
		"deprecations that no edit fixes": {
			opts:  deprecationOptions(),
			files: map[string]string{"menu.yaml": deprecatedMenu},
			headers: []string{
				`config/menu.yaml: MenuItem "kanelbulle" from cafe.jacobcolvin.com/v1beta1 to cafe.jacobcolvin.com/v1`,
			},
			afters: []string{
				stringtest.LinesLF(
					"apiVersion: cafe.jacobcolvin.com/v1",
					"kind: MenuItem",
					"metadata:",
					"  name: kanelbulle",
					"spec:",
					"  price: 45",
					"  legacyPricing: true",
					"---",
					"apiVersion: cafe.jacobcolvin.com/v1",
					"kind: MenuItem",
					"metadata:",
					"  name: semla",
					"spec:",
					"  price: 65",
					"  legacyPricing: true",
				),
			},
			summary: "1 file to migrate, nothing written",
			warns:   "config: 2 warnings",
		},
		"version field below a scalar": {
			// No mapping can hold the version field, so the plan blocks
			// the file rather than write a file that a load refuses.
			opts:    metaVersion,
			files:   map[string]string{"cafe.yaml": stringtest.LinesLF("meta: 1", "x: 1")},
			blocked: []string{"config/cafe.yaml"},
			summary: "1 file not migrated, nothing written",
			err:     "config/cafe.yaml:1:7: $.meta: v1 sets $.meta.version, but meta holds a scalar",
		},
		"version field below null": {
			// A null does not hold any content, so the plan writes a
			// mapping there for the version field.
			opts:    metaVersion,
			files:   map[string]string{"cafe.yaml": stringtest.LinesLF("meta:", "x: 1")},
			headers: []string{`config/cafe.yaml: Cafe from the unversioned layout of Cafe to v2`},
			afters:  []string{stringtest.LinesLF("kind: Cafe", "meta:", "  version: v2", "x: 1")},
			summary: "1 file to migrate, nothing written",
		},
		"version field below a sequence": {
			opts:    metaVersion,
			files:   map[string]string{"cafe.yaml": stringtest.LinesLF("meta: [1]", "x: 1")},
			blocked: []string{"config/cafe.yaml"},
			summary: "1 file not migrated, nothing written",
			err:     "config/cafe.yaml:1:1: $.meta: v1 sets $.meta.version, but meta holds a sequence",
		},
		"merge value that holds its alias": {
			// The alias lies inside the value of its own anchor, so the
			// plan blocks the file.
			opts:    metaVersion,
			files:   map[string]string{"cafe.yaml": stringtest.LinesLF("meta:", "  <<: &g [*g]")},
			blocked: []string{"config/cafe.yaml"},
			summary: "1 file not migrated, nothing written",
			err: "config/cafe.yaml:2:7: $.meta: cafe does not edit a document with an alias inside the value of " +
				"the anchor that it reads, such as *g",
		},
		"merge of an alias whose value holds the alias": {
			// The alias lies inside the value of its own anchor, so the
			// plan blocks the file.
			opts:    metaVersion,
			files:   map[string]string{"cafe.yaml": stringtest.LinesLF("k2: &g [*g]", "meta:", "  <<: *g")},
			blocked: []string{"config/cafe.yaml"},
			summary: "1 file not migrated, nothing written",
			err: "config/cafe.yaml:1:5: $.k2: cafe does not edit a document with an alias inside the value of " +
				"the anchor that it reads, such as *g",
		},
		"version field in a new mapping": {
			opts:    metaVersion,
			files:   map[string]string{"cafe.yaml": "x: 1\n"},
			headers: []string{`config/cafe.yaml: Cafe from the unversioned layout of Cafe to v2`},
			afters:  []string{stringtest.LinesLF("kind: Cafe", "x: 1", "meta:", "  version: v2")},
			summary: "1 file to migrate, nothing written",
		},
		"version field in an empty mapping": {
			opts:    metaVersion,
			files:   map[string]string{"cafe.yaml": stringtest.LinesLF("meta: {}", "x: 1")},
			headers: []string{`config/cafe.yaml: Cafe from the unversioned layout of Cafe to v2`},
			afters:  []string{stringtest.LinesLF("kind: Cafe", "meta:", "  version: v2", "x: 1")},
			summary: "1 file to migrate, nothing written",
		},
		"edit error blocks the file": {
			opts:    drinkOptions(false),
			files:   map[string]string{"drink.yaml": drinkDoc + "  size: XL\n"},
			blocked: []string{"config/drink.yaml"},
			summary: "1 file not migrated, nothing written",
			err:     `config/drink.yaml:6:9: $.spec.size: no cafe.jacobcolvin.com/v1 size for "XL"`,
		},
		"defaults of the type rules in the decode of an edit": {
			// The defaults of WithTypeRules reach the decode in the edit,
			// and those of the decode options do not.
			opts: append(seatOptions(func(ctx context.Context, n *edit.Node) error {
				v, err := n.Decode[greeted](ctx)
				if err != nil {
					return err
				}

				return n.Set(ctx, v)
			}),
				manifest.WithTypeRules(niceyaml.TypeDefaults(func(g *greeted) { g.Seats = 20 })),
				manifest.WithDecodeOptions(niceyaml.OverrideTypeRules(
					niceyaml.TypeDefaults(func(g *greeted) { g.Seats = 30 }),
				)),
			),
			files: map[string]string{
				"cafe.yaml": stringtest.LinesLF("apiVersion: v1", "kind: Cafe", "spec:", "  motto: hej"),
			},
			headers: []string{"config/cafe.yaml: Cafe from v1 to v2"},
			afters: []string{stringtest.LinesLF(
				"apiVersion: v2", "kind: Cafe", "spec:", "  motto: hej", "  seats: 20",
			)},
			summary: "1 file to migrate, nothing written",
		},
		"routing failure keeps its document": {
			opts: cafeOptions(),
			files: map[string]string{
				"menu.yaml": menuDoc + misspelled,
			},
			headers: []string{
				stringtest.JoinLF(
					`config/menu.yaml: MenuItem "kanelbulle" from cafe.jacobcolvin.com/v1beta1 to cafe.jacobcolvin.com/v1`,
					"config/menu.yaml: 1 document not migrated",
				),
			},
			afters: []string{
				menuV1Doc + misspelled,
			},
			summary: "1 file to migrate, 1 document not migrated, nothing written",
			err:     `config/menu.yaml:20:7: $.kind: unknown kind "Menuitem"`,
		},
		"up-to-date document beside one that migrates": {
			opts: drinkOptions(false),
			files: map[string]string{
				"drink.yaml": drinkDoc + stringtest.LinesLF(
					"  size: S",
					"---",
					"apiVersion: cafe.jacobcolvin.com/v1",
					"kind: Drink",
				),
			},
			headers: []string{
				"config/drink.yaml: document 1: Drink from cafe.jacobcolvin.com/v1beta1 to cafe.jacobcolvin.com/v1",
			},
			afters: []string{stringtest.LinesLF(
				"apiVersion: cafe.jacobcolvin.com/v1",
				"kind: Drink",
				"metadata:",
				"  name: kaffe",
				"spec:",
				"  size: small",
				"---",
				"apiVersion: cafe.jacobcolvin.com/v1",
				"kind: Drink",
			)},
			summary: "1 file to migrate, nothing written",
		},
		"blocked file beside a document that fails to route": {
			opts: drinkOptions(false),
			files: map[string]string{
				"a.yaml": drinkDoc + "  size: XL\n",
				"b.yaml": drinkDoc + stringtest.LinesLF(
					"  size: S",
					"---",
					"apiVersion: cafe.jacobcolvin.com/v9",
					"kind: Drink",
				),
			},
			headers: []string{
				stringtest.JoinLF(
					"config/b.yaml: document 1: Drink from cafe.jacobcolvin.com/v1beta1 to cafe.jacobcolvin.com/v1",
					"config/b.yaml: 1 document not migrated",
				),
			},
			afters: []string{stringtest.LinesLF(
				"apiVersion: cafe.jacobcolvin.com/v1",
				"kind: Drink",
				"metadata:",
				"  name: kaffe",
				"spec:",
				"  size: small",
				"---",
				"apiVersion: cafe.jacobcolvin.com/v9",
				"kind: Drink",
			)},
			blocked: []string{"config/a.yaml"},
			summary: "1 file to migrate, 1 document not migrated, 1 file not migrated, nothing written",
			err:     "config: 2 errors",
		},
		"up to date": {
			opts:    cafeOptions(),
			files:   map[string]string{"cafe.yaml": cafeDoc},
			summary: "1 file up to date, nothing written",
		},
		"removed version that the kind still lists": {
			opts:    configOptions(manifest.WithRemoved("1", "Config", "app 2.0 removed version 1")),
			files:   map[string]string{"config.yaml": stringtest.LinesLF("version: 1", "port: 80")},
			headers: []string{"config/config.yaml: Config from version 1 to version 2"},
			afters:  []string{stringtest.LinesLF("version: 2", "listen: 80")},
			summary: "1 file to migrate, nothing written",
		},
		"type fields of an unversioned document": {
			opts: adoptOptions(),
			files: map[string]string{"cafe.yaml": stringtest.LinesLF(
				"# Café Yamüll, the main room.",
				"name: yamull",
				"seats: 40",
			)},
			headers: []string{
				`config/cafe.yaml: Cafe "yamull" from the unversioned layout of Cafe to cafe.jacobcolvin.com/v1`,
			},
			afters: []string{stringtest.LinesLF(
				"# Café Yamüll, the main room.",
				"apiVersion: cafe.jacobcolvin.com/v1",
				"kind: Cafe",
				"metadata:",
				"  name: yamull",
				"spec:",
				"  seats: 40",
			)},
			summary: "1 file to migrate, nothing written",
		},
		"version field of a document that names its kind": {
			opts: unversioned(),
			files: map[string]string{"cafe.yaml": stringtest.LinesLF(
				"# Café Yamüll, the main room.",
				"kind: Cafe # the only one",
				"metadata:",
				"  name: yamull",
			)},
			headers: []string{`config/cafe.yaml: Cafe from the unversioned layout of Cafe to cafe.jacobcolvin.com/v1`},
			afters: []string{stringtest.LinesLF(
				"# Café Yamüll, the main room.",
				"apiVersion: cafe.jacobcolvin.com/v1",
				"kind: Cafe # the only one",
				"metadata:",
				"  name: yamull",
			)},
			summary: "1 file to migrate, nothing written",
		},
		"kinds without versions": {
			opts: withKinds(
				manifest.NewKind[Cafe]("Cafe", manifest.Unversioned()),
				manifest.NewKind[Hours]("Hours", manifest.Unversioned()),
			),
			files: map[string]string{
				"cafe.yaml": stringtest.LinesLF("kind: Cafe", "metadata:", "  name: yamull"),
			},
			summary: "1 file up to date, nothing written",
		},
		"documents without names": {
			opts: configOptions(),
			files: map[string]string{"config.yaml": stringtest.LinesLF(
				"version: 2",
				"listen: 80",
				"---",
				"version: 1",
				"port: 80",
			)},
			headers: []string{"config/config.yaml: document 2: Config from version 1 to version 2"},
			afters: []string{stringtest.LinesLF(
				"version: 2",
				"listen: 80",
				"---",
				"version: 2",
				"listen: 80",
			)},
			summary: "1 file to migrate, nothing written",
		},
		// The mapping of the reference document does not hold the type
		// fields, so the plan writes them beside the merge key.
		"plain document with a merge key that reads a reference document": {
			opts:    unversioned(),
			in:      baseReference,
			files:   map[string]string{"cafe.yaml": stringtest.LinesLF("# Cafe", "<<: *b # base", "", "metadata: {}")},
			headers: []string{`config/cafe.yaml: Cafe from the unversioned layout of Cafe to cafe.jacobcolvin.com/v1`},
			afters: []string{stringtest.LinesLF(
				"# Cafe",
				"apiVersion: cafe.jacobcolvin.com/v1",
				"kind: Cafe",
				"<<: *b # base",
				"",
				"metadata: {}",
			)},
			summary: "1 file to migrate, nothing written",
		},
		"plain flow document with a merge key that reads a reference document": {
			opts: unversioned(),
			in:   baseReference,
			files: map[string]string{
				"a.yaml": "{<<: *b, metadata: {}}\n",
				"b.yaml": "{metadata: {}, <<: *b}\n",
				"c.yaml": "{metadata: {}, <<: *b,}\n",
			},
			headers: []string{
				`config/a.yaml: Cafe from the unversioned layout of Cafe to cafe.jacobcolvin.com/v1`,
				`config/b.yaml: Cafe from the unversioned layout of Cafe to cafe.jacobcolvin.com/v1`,
				`config/c.yaml: Cafe from the unversioned layout of Cafe to cafe.jacobcolvin.com/v1`,
			},
			afters: []string{
				"{apiVersion: cafe.jacobcolvin.com/v1, kind: Cafe, <<: *b, metadata: {}}\n",
				"{apiVersion: cafe.jacobcolvin.com/v1, kind: Cafe, metadata: {}, <<: *b}\n",
				"{apiVersion: cafe.jacobcolvin.com/v1, kind: Cafe, metadata: {}, <<: *b,}\n",
			},
			summary: "3 files to migrate, nothing written",
		},
		"plain document with a merge key that reads a reference document, with a nested kind field": {
			opts:    unversioned(manifest.WithKindField(meta.Child("kind"))),
			in:      baseReference,
			files:   map[string]string{"cafe.yaml": "<<: *b\n"},
			headers: []string{`config/cafe.yaml: Cafe from the unversioned layout of Cafe to cafe.jacobcolvin.com/v1`},
			afters: []string{
				stringtest.LinesLF("apiVersion: cafe.jacobcolvin.com/v1", "<<: *b", "metadata:", "  kind: Cafe"),
			},
			summary: "1 file to migrate, nothing written",
		},
		// The mapping of the reference document holds metadata. So the
		// lookup of the kind field passes through the merge key, and the
		// plan blocks the file.
		"plain document whose merge key brings in the mapping of a nested kind field": {
			opts: unversioned(manifest.WithKindField(meta.Child("kind"))),
			in: []input.Option{
				input.WithSourceOptions(niceyaml.WithReferences(
					niceyaml.NewSourceFromString("base: &b {metadata: {name: yamull}}\n"),
				)),
			},
			files:   map[string]string{"cafe.yaml": "<<: *b\n"},
			blocked: []string{"config/cafe.yaml"},
			summary: "1 file not migrated, nothing written",
			err: "config/cafe.yaml:1:5: $: cafe.jacobcolvin.com/v1 sets $.metadata.kind, " +
				"which goes through <<: *b at 1:1, a merge key that reads a reference document, so that document decides which names $ reads",
		},
		// The decode reads the 0x10 of the reference document as the
		// version field 16. A write of 16 before the merge key does not
		// replace that entry. So the document fails to route, and the plan
		// leaves it as it is.
		"plain document whose merge key brings in the version under another key text": {
			opts: sixteenOptions(),
			in: []input.Option{
				input.WithSourceOptions(niceyaml.WithReferences(
					niceyaml.NewSourceFromString("base: &b {0x10: cafe.jacobcolvin.com/v9}\n"),
				)),
			},
			files:   map[string]string{"cafe.yaml": stringtest.LinesLF("kind: Cafe", "seats: 9", "<<: *b")},
			summary: "1 document not migrated, 1 file up to date, nothing written",
			err:     "config/cafe.yaml:3:1: $.16: 16 might come from a merge key that reads a reference document",
		},
		"version field with an anchor that an alias reads": {
			// The field keeps its anchor, so the alias reads the new
			// version.
			opts: metaVersion,
			files: map[string]string{
				"cafe.yaml": stringtest.LinesLF("kind: Cafe", "meta:", "  version: &v v1", "x: *v"),
			},
			headers: []string{`config/cafe.yaml: Cafe from v1 to v2`},
			afters:  []string{stringtest.LinesLF("kind: Cafe", "meta:", "  version: &v v2", "x: *v")},
			summary: "1 file to migrate, nothing written",
		},
		"version field with a tag after its anchor": {
			// The plan drops the tag of the old value. The field keeps the
			// anchor, and the new value keeps the quotes of the old one.
			opts: metaVersion,
			files: map[string]string{
				"cafe.yaml": stringtest.LinesLF("kind: Cafe", "meta:", "  version: &v !!str 'v1'", "x: *v"),
			},
			headers: []string{`config/cafe.yaml: Cafe from v1 to v2`},
			afters:  []string{stringtest.LinesLF("kind: Cafe", "meta:", "  version: &v 'v2'", "x: *v")},
			summary: "1 file to migrate, nothing written",
		},
		"removal by a version newer than the written one in strict mode": {
			opts:    drinkOptions(true),
			files:   map[string]string{"drink.yaml": colorDrinkDoc},
			load:    []manifest.LoadOption{manifest.WithWarningsAsErrors(true)},
			summary: "1 file up to date, nothing written",
			warns:   `config/drink.yaml:6:3: warning: $.spec.color~: cafe.jacobcolvin.com/v1 ignores field "color"`,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			reg := manifest.MustNewRegistry(tc.opts...)

			plan, err := reg.PlanMigration(t.Context(), configFS(tc.files, tc.in...), tc.load...)
			require.NotNil(t, plan)
			require.Equal(t, plan.Err(), err)
			requireReloads(t, reg, plan, tc.in, tc.load...)

			assert.Equal(t, tc.headers, headers(plan))
			assert.Equal(t, tc.afters, afters(plan))
			assert.Equal(t, tc.blocked, plan.Blocked())
			assert.Equal(t, tc.summary, plan.Summary())

			if tc.err != "" {
				require.Error(t, plan.Err())
				assert.Equal(t, tc.err, firstLine(plan.Err().Error()))
				require.NoError(t, plan.Warnings())
			} else {
				require.NoError(t, plan.Err())
			}

			if tc.warns != "" {
				require.Error(t, plan.Warnings())
				assert.Equal(t, tc.warns, firstLine(plan.Warnings().Error()))
			} else {
				require.NoError(t, plan.Warnings())
			}
		})
	}
}

func TestRegistry_PlanMigration_ReaderThenLoad(t *testing.T) {
	t.Parallel()

	reg := newCafeRegistry(t)
	in := input.Reader("menu.yaml", strings.NewReader(menuDoc))

	// The plan reads the text, and the load after it reuses that text.
	plan, err := reg.PlanMigration(t.Context(), in)
	require.NoError(t, err)
	require.Len(t, plan.Files(), 1)
	assert.Equal(t, menuV1Doc, plan.Files()[0].After())

	set, err := reg.Load(t.Context(), in, manifest.WithSetChecks(false))
	require.NoError(t, err)
	assert.Equal(t, []string{
		`MenuItem "kanelbulle" cafe.jacobcolvin.com/v1beta1 up-to-date=false`,
		`MenuItem "semla" cafe.jacobcolvin.com/v1 up-to-date=true`,
	}, listObjects(set))
}

func TestRegistry_PlanMigration_WarningFilter(t *testing.T) {
	t.Parallel()

	var (
		mu       sync.Mutex
		versions []string
	)

	// The filter gets the version that each document declares after Apply
	// writes it.
	keep := manifest.WithWarningFilter(func(w *manifest.Problem) bool {
		mu.Lock()
		defer mu.Unlock()

		versions = append(versions, w.Kind+" "+w.Version)

		return true
	})

	reg := manifest.MustNewRegistry(deprecationOptions()...)

	plan, err := reg.PlanMigration(t.Context(), configFS(map[string]string{"menu.yaml": deprecatedMenu}), keep)
	require.NoError(t, err)
	require.Error(t, plan.Warnings())

	want := "MenuItem cafe.jacobcolvin.com/v1"
	assert.Equal(t, []string{want, want}, versions)
	requireReloads(t, reg, plan, nil, keep)
}

func TestPlan_Warnings_Ignore(t *testing.T) {
	t.Parallel()

	opens, open := spec.Child("opens"), spec.Child("open")

	// WarnAt returns a matcher that warns about the value at p of each
	// document that holds one, and returns accept and err for it.
	warnAt := func(p paths.Path, accept bool, err error) matcher.Matcher {
		exists := matcher.Exists(p)

		return matcher.Func(func(ctx context.Context, doc *niceyaml.Node) (bool, error) {
			ok, matchErr := exists.Match(ctx, doc)
			if matchErr != nil || !ok {
				return false, matchErr //nolint:wrapcheck // The plan binds the error of a matcher.
			}

			doc.Warn(ctx, niceyaml.NewWarning("matcher warns", niceyaml.AtPath(p)))

			return accept, err
		})
	}

	// The edits of each plan rename opens to open. Each want names a
	// problem by its place in hours.yaml.
	tcs := map[string]struct {
		ignore matcher.Matcher
		file   string
		// Err is the error of the plan, and warns holds its warnings.
		err   string
		warns string
		// After holds the warnings that Apply finds in the new text.
		after string
	}{
		"warning about both layouts": {
			ignore: warnAt(meta.Child("name"), false, nil),
			warns:  "hours.yaml:4:9: warning: $.metadata.name: matcher warns",
			after:  "hours.yaml:4:9: warning: $.metadata.name: matcher warns",
		},
		"warning about the old layout": {
			ignore: warnAt(opens, false, nil),
		},
		"warning about the new layout": {
			ignore: warnAt(open, false, nil),
			warns:  "hours.yaml:6:10: warning: $.spec.open: matcher warns",
			after:  "hours.yaml:6:9: warning: $.spec.open: matcher warns",
		},
		"matcher that accepts the new layout": {
			ignore: warnAt(open, true, nil),
		},
		"matcher that rejects the new layout": {
			ignore: warnAt(open, false, niceyaml.NewError("matcher fails", niceyaml.AtPath(open))),
			err: stringtest.JoinLF(
				"config: 1 error, 1 warning",
				"config/hours.yaml:1:13: warning: $.apiVersion: deprecated version \"cafe.jacobcolvin.com/v1alpha1\"",
				"config/hours.yaml:6:10: $.spec.open: matcher fails",
			),
		},
		"blocked file": {
			ignore: warnAt(opens, false, nil),
			file:   hoursDoc + "  color: red\n",
			err: stringtest.JoinLF(
				"config: 1 error, 2 warnings",
				"config/hours.yaml:1:13: warning: $.apiVersion: deprecated version \"cafe.jacobcolvin.com/v1alpha1\"",
				"config/hours.yaml:6:10: warning: $.spec.opens: matcher warns",
				"config/hours.yaml:8:3: $.spec.color~: unknown field \"color\"",
			),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			reg := newCafeRegistry(t, manifest.WithIgnore(tc.ignore))

			if tc.err != "" {
				file := cmp.Or(tc.file, hoursDoc)

				plan, err := reg.PlanMigration(t.Context(), configFS(map[string]string{"hours.yaml": file}))
				require.EqualError(t, err, tc.err)
				require.NoError(t, plan.Warnings())
				assert.Equal(t, []string{"config/hours.yaml"}, plan.Blocked())

				return
			}

			requireWarns := func(want, config string, got error) {
				t.Helper()

				if want == "" {
					require.NoError(t, got)

					return
				}

				require.EqualError(t, got, filepath.Join(config, want))
			}

			plan, config := planDir(t, reg, map[string]string{"hours.yaml": hoursDoc})
			require.NoError(t, plan.Err())
			requireWarns(tc.warns, config, plan.Warnings())

			res, err := plan.Apply(t.Context())
			require.NoError(t, err)
			require.Len(t, res.Files(), 1)
			requireWarns(tc.after, config, res.Warnings())
		})
	}
}

func TestPlan_Warnings_IgnoreDocuments(t *testing.T) {
	t.Parallel()

	open := spec.Child("open")

	// At returns the matcher fn for the document at index, which passes
	// every other document.
	at := func(index int, fn matcher.Func) matcher.Matcher {
		return matcher.Func(func(ctx context.Context, doc *niceyaml.Node) (bool, error) {
			if doc.DocumentIndex() != index {
				return false, nil
			}

			return fn(ctx, doc)
		})
	}

	header, _, ok := strings.Cut(deprecatedMenu, "---\n")
	require.True(t, ok)

	twoHours := "# head\n" + hoursDoc + "# between\n---\n# lead\n" + hoursDoc + "# tail\n"

	tcs := map[string]struct {
		opts []manifest.RegistryOption
		file string
		// Warns holds the warnings of the plan, and after holds those that
		// Apply finds in the new text.
		warns string
		after string
	}{
		"matcher that skips the header document": {
			opts: append(deprecationOptions(), manifest.WithIgnore(at(0,
				func(context.Context, *niceyaml.Node) (bool, error) { return true, nil },
			))),
			file:  "title: header\n---\n" + header,
			warns: `menu.yaml:9:3: warning: $.spec.legacyPricing~: deprecated field "legacyPricing"`,
			after: `menu.yaml:9:3: warning: $.spec.legacyPricing~: deprecated field "legacyPricing"`,
		},
		"matcher that counts the documents": {
			opts: append(deprecationOptions(), manifest.WithIgnore(matcher.Func(
				func(_ context.Context, doc *niceyaml.Node) (bool, error) {
					if n := len(doc.Source().Documents()); n != 2 {
						return false, fmt.Errorf("file holds %d documents", n)
					}

					return false, nil
				},
			))),
			file: deprecatedMenu,
			warns: stringtest.JoinLF(
				"config: 2 warnings",
				`menu.yaml:7:3: warning: $.spec.legacyPricing~: deprecated field "legacyPricing"`,
				`menu.yaml:15:3: warning: $.spec.legacyPricing~: deprecated field "legacyPricing"`,
			),
			after: stringtest.JoinLF(
				"config: 2 warnings",
				`menu.yaml:7:3: warning: $.spec.legacyPricing~: deprecated field "legacyPricing"`,
				`menu.yaml:15:3: warning: $.spec.legacyPricing~: deprecated field "legacyPricing"`,
			),
		},
		"warning that names the index": {
			opts: cafeOptions(manifest.WithIgnore(matcher.Func(
				func(ctx context.Context, doc *niceyaml.Node) (bool, error) {
					doc.Warn(ctx, niceyaml.NewWarning(fmt.Sprintf("document %d", doc.DocumentIndex()),
						niceyaml.AtPath(open)))

					return false, nil
				},
			))),
			file: twoHours,
			warns: stringtest.JoinLF(
				"config: 2 warnings",
				"menu.yaml:7:10: warning: $.spec.open: document 0",
				"menu.yaml:17:10: warning: $.spec.open: document 1",
			),
			after: stringtest.JoinLF(
				"config: 2 warnings",
				"menu.yaml:7:9: warning: $.spec.open: document 0",
				"menu.yaml:17:9: warning: $.spec.open: document 1",
			),
		},
		"matcher that reads an earlier document": {
			opts: cafeOptions(manifest.WithIgnore(at(1,
				func(ctx context.Context, doc *niceyaml.Node) (bool, error) {
					hours, err := doc.Source().Documents()[0].DecodeAt[string](ctx, open)
					if err != nil {
						return false, nil //nolint:nilerr // The first document has the old layout.
					}

					doc.Warn(ctx, niceyaml.NewWarning("opens after "+hours, niceyaml.AtPath(open)))

					return false, nil
				},
			))),
			file:  twoHours,
			warns: "menu.yaml:17:10: warning: $.spec.open: opens after 07:00",
			after: "menu.yaml:17:9: warning: $.spec.open: opens after 07:00",
		},
		"matcher that reads a later document": {
			opts: cafeOptions(manifest.WithIgnore(at(0,
				func(ctx context.Context, doc *niceyaml.Node) (bool, error) {
					hours, err := doc.Source().Documents()[1].DecodeAt[string](ctx, open)
					if err != nil {
						return false, nil //nolint:nilerr // The second document has the old layout.
					}

					doc.Warn(ctx, niceyaml.NewWarning("next opens at "+hours, niceyaml.AtPath(open)))

					return false, nil
				},
			))),
			file:  twoHours,
			warns: "menu.yaml:7:10: warning: $.spec.open: next opens at 07:00",
			after: "menu.yaml:7:9: warning: $.spec.open: next opens at 07:00",
		},
		"matcher that rejects mixed versions": {
			opts: cafeOptions(oneVersion()),
			file: twoHours,
		},
		"warning at an earlier document": {
			// The plan binds the warning in the document that it matches,
			// which does not hold the position.
			opts: cafeOptions(manifest.WithIgnore(at(1,
				func(ctx context.Context, doc *niceyaml.Node) (bool, error) {
					doc.Source().Documents()[0].Warn(ctx, niceyaml.NewWarning("matcher warns", niceyaml.AtPath(open)))

					return false, nil
				},
			))),
			file:  twoHours,
			warns: "menu.yaml:9: document 2: warning: $.spec.open: matcher warns",
			after: "menu.yaml:7:9: warning: $.spec.open: matcher warns",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			reg := manifest.MustNewRegistry(tc.opts...)
			plan, config := planDir(t, reg, map[string]string{"menu.yaml": tc.file})
			require.NoError(t, plan.Err())
			require.Len(t, plan.Files(), 1)

			text := func(err error) string {
				if err == nil {
					return ""
				}

				return strings.NewReplacer(config+string(filepath.Separator), "", config, "config").Replace(err.Error())
			}

			assert.Equal(t, tc.warns, text(plan.Warnings()))

			res, err := plan.Apply(t.Context())
			require.NoError(t, err)
			require.NoError(t, res.Err())
			assert.Equal(t, tc.after, text(res.Warnings()))
		})
	}
}

func TestRegistry_PlanMigration_IgnoreSource(t *testing.T) {
	t.Parallel()

	var seen []*niceyaml.Source

	reg := newCafeRegistry(t, manifest.WithIgnore(matcher.Func(
		func(_ context.Context, doc *niceyaml.Node) (bool, error) {
			seen = append(seen, doc.Source())

			return false, nil
		},
	)))

	_, err := reg.PlanMigration(t.Context(), configFS(map[string]string{
		"hours.yaml": hoursDoc + "---\n" + hoursDoc,
	}))
	require.NoError(t, err)

	// The documents of the new text share one Source, as those of the file
	// do.
	require.Len(t, seen, 4)
	assert.Same(t, seen[0], seen[1])
	assert.Same(t, seen[2], seen[3])
	assert.NotSame(t, seen[0], seen[2])
}

func TestRegistry_PlanMigration_IgnoreBlocked(t *testing.T) {
	t.Parallel()

	// The rename of opens fails in the second document. The first document
	// has another version than the second only in a mixed text, which no
	// load reads.
	plan, err := newCafeRegistry(t, oneVersion()).PlanMigration(t.Context(), configFS(map[string]string{
		"hours.yaml": hoursDoc + "---\n" + hoursDoc + "  open: \"08:00\"\n",
	}))
	require.Error(t, err)
	require.NotContains(t, err.Error(), "different versions")
	assert.Equal(t, []string{"config/hours.yaml"}, plan.Blocked())
}

func TestRegistry_PlanMigration_IgnoreWritten(t *testing.T) {
	t.Parallel()

	move := func(from, to string) manifest.VersionOption {
		return manifest.Migrate(spec.Child(from), func(_ context.Context, n *edit.Node) error {
			return n.Move(spec.Child(to))
		})
	}

	// The edits move the field from a to b, c, and d. The matcher rejects
	// a document that holds the field at the key reject.
	tcs := map[string]struct {
		reject string
		err    string
	}{
		"layout before the written version": {reject: "b"},
		"layout of the written version": {
			reject: "c",
			err:    "config/cafe.yaml:4:6: $.spec.c: matcher fails",
		},
		"layout after the written version": {reject: "d"},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// The keys of the spec in each match, in the order of the
			// matches.
			var seen []string

			reg := manifest.MustNewRegistry(
				manifest.WithAppName("cafe"),
				manifest.WithIgnore(matcher.Func(func(ctx context.Context, doc *niceyaml.Node) (bool, error) {
					fields, err := doc.DecodeAt[map[string]any](ctx, spec)
					if err != nil {
						return false, err //nolint:wrapcheck // The plan binds the error of a matcher.
					}

					seen = slices.AppendSeq(seen, maps.Keys(fields))

					return false, nil
				})),
				rejects(spec.Child(tc.reject)),
				manifest.WithKinds(manifest.NewKind[map[string]any]("Cafe",
					manifest.Version("v1"),
					manifest.Version("v2", move("a", "b")),
					manifest.Version("v3", manifest.Written(), move("b", "c")),
					manifest.Version("v4", move("c", "d")),
				)),
			)

			plan, err := reg.PlanMigration(t.Context(), configFS(map[string]string{
				"cafe.yaml": stringtest.LinesLF("apiVersion: v1", "kind: Cafe", "spec:", "  a: 1"),
			}))
			assert.Equal(t, []string{"a", "c"}, seen)

			if tc.err != "" {
				require.EqualError(t, err, tc.err)
				assert.Equal(t, []string{"config/cafe.yaml"}, plan.Blocked())

				return
			}

			require.NoError(t, err)
			assert.Equal(t, []string{
				stringtest.LinesLF("apiVersion: v3", "kind: Cafe", "spec:", "  c: 1"),
			}, afters(plan))
		})
	}
}

func TestRegistry_PlanMigration_WarningFilterSkipsErrors(t *testing.T) {
	t.Parallel()

	var seen []error

	// A filter that drops every row it gets keeps each error, because it
	// sees only warnings.
	dropAll := manifest.WithWarningFilter(func(p *manifest.Problem) bool {
		seen = append(seen, p.Err)

		return false
	})

	reg := manifest.MustNewRegistry(deprecationOptions()...)

	_, err := reg.PlanMigration(t.Context(), configFS(map[string]string{
		"menu.yaml": deprecatedMenu,
		"zimtschnecke.yaml": stringtest.LinesLF(
			"apiVersion: cafe.jacobcolvin.com/v1",
			"kind: MenuItem",
			"metadata:",
			"  name: zimtschnecke",
			"spec:",
			"  price: 0",
		),
	}), dropAll)
	require.ErrorIs(t, err, schema.ErrViolation)
	assert.Equal(t, "config/zimtschnecke.yaml:6:10: $.spec.price: 0 is less than 1", err.Error())
	assert.Len(t, seen, 2)

	for _, w := range seen {
		assert.False(t, niceyaml.HasErrors(w), "filter got error %q", w)
	}
}

func TestRegistry_PlanMigration_Problems(t *testing.T) {
	t.Parallel()

	plan, err := newCafeRegistry(t).PlanMigration(t.Context(), configFS(map[string]string{
		"menu.yaml":     strings.Replace(menuDoc, "price: 65", "price: 0", 1),
		"specials.yaml": specialsDoc,
	}))
	require.Error(t, err)
	require.NotNil(t, plan)

	var got []string

	for row := range niceyaml.Problems(err) {
		p, ok := errors.AsType[*manifest.Problem](row.Err)
		require.True(t, ok, "row %q", row.Message())

		got = append(got, p.File+" "+p.Kind+" "+p.Version+": "+row.Message())
	}

	assert.Equal(t, []string{
		"config/menu.yaml MenuItem cafe.jacobcolvin.com/v1: 0 is less than 1",
		`config/specials.yaml  : unknown kind "Menuitem"`,
	}, got)
}

func TestRegistry_PlanMigration_VersionText(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		// The versions of the kind Config, the oldest first. Unversioned
		// gives the kind the layout without a version field before them.
		versions    []string
		unversioned bool
		text        string
		want        string
	}{
		"float with a zero": {
			versions: []string{"0.9", "1.0"},
			text:     stringtest.LinesLF("version: 0.9", "x: 1"),
			want:     stringtest.LinesLF(`version: "1.0"`, "x: 1"),
		},
		"float with a zero after the point": {
			versions: []string{"1.9", "1.10"},
			text:     "version: 1.9\n",
			want:     "version: \"1.10\"\n",
		},
		"float after a text": {
			versions: []string{"v1", "2.0"},
			text:     "version: v1\n",
			want:     "version: \"2.0\"\n",
		},
		"hex integer": {
			versions: []string{"v1", "0x10"},
			text:     "version: v1\n",
			want:     "version: \"0x10\"\n",
		},
		"null word": {
			versions: []string{"v1", "null"},
			text:     "version: v1\n",
			want:     "version: \"null\"\n",
		},
		"tilde": {
			versions: []string{"v1", "~"},
			text:     "version: v1\n",
			want:     "version: \"~\"\n",
		},
		"integer": {
			// Go-yaml's decoder reads the plain 2 into a string as "2".
			versions: []string{"1", "2"},
			text:     "version: 1\n",
			want:     "version: 2\n",
		},
		"float in a flow mapping": {
			versions: []string{"v1", "2.0"},
			text:     "{version: v1, x: 1}\n",
			want:     "{version: \"2.0\", x: 1}\n",
		},
		"float in single quotes": {
			versions: []string{"v1", "2.0"},
			text:     "version: 'v1'\n",
			want:     "version: '2.0'\n",
		},
		"control character": {
			// The label holds U+0001, which YAML does not allow in a text,
			// so the field takes double quotes and an escape.
			versions: []string{"v1", "v\x012"},
			text:     "version: v1\n",
			want:     "version: \"v\\x012\"\n",
		},
		"control character in single quotes": {
			// A single-quoted scalar cannot hold an escape, so the field
			// takes the double quotes of the edit package, which writes
			// \u0001.
			versions: []string{"v1", "v\x012"},
			text:     "version: 'v1'\n",
			want:     "version: \"v\\u00012\"\n",
		},
		"new field with a control character": {
			versions:    []string{"v\x012"},
			unversioned: true,
			text:        "x: 1\n",
			want:        stringtest.LinesLF(`version: "v\x012"`, "x: 1"),
		},
		"new float field": {
			versions:    []string{"1.0"},
			unversioned: true,
			text:        "x: 1\n",
			want:        stringtest.LinesLF(`version: "1.0"`, "x: 1"),
		},
		"new float field in a flow mapping": {
			versions:    []string{"1.0"},
			unversioned: true,
			text:        "{x: 1}\n",
			want:        "{version: \"1.0\", x: 1}\n",
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var kopts []manifest.KindOption

			if tc.unversioned {
				kopts = append(kopts, manifest.Unversioned())
			}

			for _, v := range tc.versions {
				kopts = append(kopts, manifest.Version(v))
			}

			reg := manifest.MustNewRegistry(
				manifest.WithVersionOnly(paths.Doc().Child("version")),
				manifest.WithKinds(manifest.NewKind[map[string]any]("Config", kopts...)),
			)

			plan, err := reg.PlanMigration(t.Context(), configFS(map[string]string{"config.yaml": tc.text}))
			require.NoError(t, err)
			require.NoError(t, plan.Err())
			assert.Equal(t, []string{tc.want}, afters(plan))
			requireReloads(t, reg, plan, nil)
		})
	}
}

func TestRegistry_PlanMigration_Misread(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		text string
		// The text of the file after the plan, or "".
		want string
		// The error of the plan, or "".
		err string
		// The sentinel that the error of the plan matches.
		errIs error
	}{
		"own key before a merge key that brings in the key": {
			// The engine reads the merge key in the order of the merge
			// spec, which keeps the own entry, so the document migrates.
			text: stringtest.LinesLF("a:", "  b: 1", "s: &s {x: 1}", "m:", "  x: 2", "  <<: *s"),
			want: stringtest.LinesLF("a:", "  version: v1", "  b: 1", "s: &s {x: 1}", "m:", "  x: 2", "  <<: *s"),
		},
		"tag alone on an empty value before a line at the column of its key": {
			// The tag holds a null, and x stands beside meta, as YAML
			// reads it, so the document migrates.
			text: stringtest.LinesLF("a:", "  b: 1", "meta: !t", "x: 1"),
			want: stringtest.LinesLF("a:", "  version: v1", "  b: 1", "meta: !t", "x: 1"),
		},
		"value after the tag": {
			// The control. Its tag holds a value of its own.
			text: stringtest.LinesLF("a:", "  b: 1", "meta: !t ''", "x: 1"),
			want: stringtest.LinesLF("a:", "  version: v1", "  b: 1", "meta: !t ''", "x: 1"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			reg := manifest.MustNewRegistry(
				manifest.WithVersionOnly(paths.MustParse("$.a.version")),
				manifest.WithKinds(manifest.NewKind[map[string]any]("Config",
					manifest.Unversioned(), manifest.Version("v1"))),
			)

			plan, err := reg.PlanMigration(t.Context(), configFS(map[string]string{"config.yaml": tc.text}))
			require.NotNil(t, plan)
			require.Equal(t, plan.Err(), err)

			if tc.err != "" {
				require.ErrorIs(t, plan.Err(), tc.errIs)
				require.NotErrorIs(t, plan.Err(), edit.ErrEngine)
				assert.Contains(t, plan.Err().Error(), tc.err)
				assert.True(t, niceyaml.IsInvalid(plan.Err()))

				return
			}

			require.NoError(t, plan.Err())
			assert.Equal(t, []string{tc.want}, afters(plan))
		})
	}
}

func TestRegistry_PlanMigration_Limits(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		opts      []manifest.RegistryOption
		limit     niceyaml.SourceOption
		text      string
		want      string
		wantLimit niceyaml.LimitError
	}{
		// The rename makes the 20 bytes of the text two bytes longer, so
		// the edit of the document fails. The byte limit is a limit of the
		// whole file, so the error binds at the site of the root.
		"new text past the byte limit": {
			opts:      configOptions(),
			limit:     niceyaml.WithByteLimit(21),
			want:      "config/config.yaml:1:1: $: file is larger than 21 bytes",
			wantLimit: niceyaml.LimitError{Kind: niceyaml.LimitBytes, Max: 21},
		},
		// The rename makes the 20 bytes of the document two bytes longer.
		// So the edit of the document fails, and the error binds at the
		// site of the root.
		"new text past the document byte limit": {
			opts:      configOptions(),
			limit:     niceyaml.WithDocumentByteLimit(21),
			want:      "config/config.yaml:1:1: $: document is larger than 21 bytes",
			wantLimit: niceyaml.LimitError{Kind: niceyaml.LimitDocumentBytes, Max: 21},
		},
		// Each rename makes the 44 bytes of the file two bytes longer, so
		// the edit of each document keeps the limit, and the file does
		// not.
		"new texts of two documents that together pass the byte limit": {
			opts:      configOptions(),
			limit:     niceyaml.WithByteLimit(46),
			text:      stringtest.LinesLF("version: 1", "port: 80", "---", "version: 1", "port: 80"),
			want:      "config/config.yaml: cannot rewrite a file whose new text holds more than 46 bytes",
			wantLimit: niceyaml.LimitError{Kind: niceyaml.LimitBytes, Max: 46},
		},
		"new text past the depth limit": {
			opts: []manifest.RegistryOption{
				manifest.WithVersionOnly(paths.Doc().Child("version")),
				manifest.WithKinds(manifest.NewKind[map[string]any]("Config",
					manifest.Version("1"),
					manifest.Version("2",
						manifest.Migrate(paths.Doc().Child("port"), func(ctx context.Context, n *edit.Node) error {
							return n.Set(ctx, map[string]any{"listen": map[string]any{"port": 80}})
						}),
					),
				)),
			},
			limit: niceyaml.WithDepthLimit(2),
			// The level past the limit lies in a value that the Set
			// created inside the mapping that it wrote over the port. So
			// the problem binds at the key of that mapping.
			want:      "config/config.yaml:2:1: $.port: document nests more than 2 levels",
			wantLimit: niceyaml.LimitError{Kind: niceyaml.LimitDepth, Max: 2},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			text := tc.text
			if text == "" {
				text = stringtest.LinesLF("version: 1", "port: 80")
			}

			in := configFS(map[string]string{"config.yaml": text}, input.WithSourceOptions(tc.limit))

			plan, err := manifest.MustNewRegistry(tc.opts...).PlanMigration(t.Context(), in)
			require.NotNil(t, plan)
			require.Equal(t, plan.Err(), err)
			assert.Empty(t, plan.Files())
			assert.Equal(t, []string{"config/config.yaml"}, plan.Blocked())
			require.ErrorIs(t, plan.Err(), niceyaml.ErrLimit)
			assert.False(t, niceyaml.IsInvalid(plan.Err()))
			assert.Equal(t, tc.want, plan.Err().Error())

			limit, ok := errors.AsType[*niceyaml.LimitError](plan.Err())
			require.True(t, ok)
			assert.Equal(t, tc.wantLimit, *limit)
		})
	}
}

func TestRegistry_PlanMigration_Fails(t *testing.T) {
	t.Parallel()

	files := map[string]string{"cafe.yaml": cafeDoc}

	tcs := map[string]struct {
		in     input.Input
		err    error
		cancel bool
	}{
		"ended context": {
			in:     configFS(files),
			cancel: true,
			err:    context.Canceled,
		},
		"bad pattern": {
			in:  configFS(files, input.WithExclude("[")),
			err: matcher.ErrInvalidPattern,
		},
		"include pattern for a dot entry without WithHidden": {
			in:  configFS(files, input.WithInclude(".cafe.yaml")),
			err: matcher.ErrInvalidPattern,
		},
		"input path that does not exist": {
			in:  input.Path(filepath.Join(t.TempDir(), "confg")),
			err: fs.ErrNotExist,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			if tc.cancel {
				cancel()
			}

			defer cancel()

			plan, err := newCafeRegistry(t).PlanMigration(ctx, tc.in)
			require.ErrorIs(t, err, tc.err)
			assert.Nil(t, plan)
		})
	}
}

func TestRegistry_PlanMigration_SetChecks(t *testing.T) {
	t.Parallel()

	// Two manifests of the Singleton kind Cafe, with the same name, fail
	// the checks across the set, which a plan skips.
	reg := newCafeRegistry(t)
	in := configFS(map[string]string{"a.yaml": cafeDoc, "b.yaml": cafeDoc})

	_, err := reg.Load(t.Context(), in)
	require.Error(t, err)

	plan, err := reg.PlanMigration(t.Context(), in)
	require.NoError(t, err)
	require.NotNil(t, plan)
	require.NoError(t, plan.Err())
}

func TestPlan_EditCalls(t *testing.T) {
	t.Parallel()

	plan := planOf(t, cafeOptions(), map[string]string{"hours.yaml": hoursDoc})

	assert.Equal(t, map[manifest.EditID]int{
		{Kind: "Hours", Version: "cafe.jacobcolvin.com/v1", Edit: 1}:    1,
		{Kind: "Hours", Version: "cafe.jacobcolvin.com/v1", Edit: 2}:    1,
		{Kind: "MenuItem", Version: "cafe.jacobcolvin.com/v1", Edit: 1}: 0,
		{Kind: "MenuItem", Version: "cafe.jacobcolvin.com/v1", Edit: 2}: 0,
	}, plan.EditCalls())
}

func TestPlan_Sources(t *testing.T) {
	t.Parallel()

	plan := planOf(t, cafeOptions(), map[string]string{"cafe.yaml": cafeDoc, "hours.yaml": hoursDoc})

	var names []string

	for _, src := range plan.Sources() {
		names = append(names, src.Name())
	}

	assert.Equal(t, []string{"config/cafe.yaml", "config/hours.yaml"}, names)

	// The plan keeps its order when a caller reorders the slice.
	slices.Reverse(plan.Sources())
	assert.Equal(t, "config/cafe.yaml", plan.Sources()[0].Name())
}

func TestPlan_Files(t *testing.T) {
	t.Parallel()

	plan, config := planDir(t, newCafeRegistry(t), exampleFiles)
	require.NoError(t, plan.Err())
	require.Len(t, plan.Files(), 2)

	// A caller that filters the slice in place keeps the files of the
	// plan.
	shown := slices.DeleteFunc(plan.Files(), func(f *manifest.PlanFile) bool {
		return filepath.Base(f.Source().Name()) != "menu.yaml"
	})
	require.Len(t, shown, 1)
	require.Len(t, plan.Files(), 2)

	res, err := plan.Apply(t.Context())
	require.NoError(t, err)
	assert.Len(t, res.Files(), 2)

	for _, f := range plan.Files() {
		assert.Equal(t, f.After(), yamltest.ReadFile(t, f.Source().Name()))
	}

	assert.Equal(t, cafeDoc, yamltest.ReadFile(t, filepath.Join(config, "cafe.yaml")))
}

func TestPlan_Blocked(t *testing.T) {
	t.Parallel()

	plan := planOf(t, cafeOptions(), map[string]string{"bad.yaml": "spec: [\n", "hours.yaml": hoursDoc})

	blocked := plan.Blocked()
	require.Equal(t, []string{"config/bad.yaml"}, blocked)

	// The plan keeps its names when a caller changes the slice.
	blocked[0] = "config/other.yaml"

	assert.Equal(t, []string{"config/bad.yaml"}, plan.Blocked())
}

func TestPlan_Counts(t *testing.T) {
	t.Parallel()

	plan := planOf(t, drinkOptions(false), map[string]string{
		"a.yaml": drinkDoc + "  size: XL\n",
		"b.yaml": drinkDoc + stringtest.LinesLF(
			"  size: S",
			"---",
			"apiVersion: cafe.jacobcolvin.com/v9",
			"kind: Drink",
		),
		"c.yaml": drinkDoc + "  size: M\n",
		"d.yaml": stringtest.LinesLF(
			"apiVersion: cafe.jacobcolvin.com/v1",
			"kind: Drink",
			"---",
			"apiVersion: cafe.jacobcolvin.com/v9",
			"kind: Drink",
		),
		"e.yaml": stringtest.LinesLF("apiVersion: cafe.jacobcolvin.com/v1", "kind: Drink"),
	})

	assert.Equal(t, manifest.Counts{Migrate: 2, Unrouted: 2, Blocked: 1, UpToDate: 2}, plan.Counts())
	assert.Equal(t,
		"2 files to migrate, 2 documents not migrated, 1 file not migrated, 2 up to date, nothing written",
		plan.Summary())
}

func TestPlanFile_Diff(t *testing.T) {
	t.Parallel()

	p := yamltest.NewPlainPrinter(printer.WithGutter(printer.DefaultGutter()))
	files := map[string]string{"hours.yaml": hoursDoc}

	plan := planOf(t, cafeOptions(), files)
	require.Len(t, plan.Files(), 1)

	assert.Equal(t, stringtest.JoinLF(
		"      @@ -1,7 +1,7 @@",
		"   1 -apiVersion: cafe.jacobcolvin.com/v1alpha1",
		"   1 +apiVersion: cafe.jacobcolvin.com/v1",
		"   2  kind: Hours",
		"   3  metadata:",
		"   4    name: weekday",
		"   5  spec:",
		`   6 -  opens: "07:00" # summer hours`,
		`   7 -  closes: "19:00"`,
		`   6 +  open: "07:00" # summer hours`,
		`   7 +  close: "19:00"`,
	), stringtest.TrimLineEnds(p.Print(requirePlanDiff(t, plan.Files()[0], 3))))

	// The plain text of the view marks the lines that the plan removes and
	// adds, so a log of it reads as a diff.
	assert.Equal(t, stringtest.JoinLF(
		"     | @@ -1,7 +1,7 @@",
		"   1 - apiVersion: cafe.jacobcolvin.com/v1alpha1",
		"   1 + apiVersion: cafe.jacobcolvin.com/v1",
		"   2 | kind: Hours",
		"   3 | metadata:",
		"   4 |   name: weekday",
		"   5 | spec:",
		`   6 -   opens: "07:00" # summer hours`,
		`   7 -   closes: "19:00"`,
		`   6 +   open: "07:00" # summer hours`,
		`   7 +   close: "19:00"`,
	), requirePlanDiff(t, plan.Files()[0], 3).String())

	hidden, err := newCafeRegistry(t).PlanMigration(t.Context(),
		configFS(files, input.WithSourceOptions(niceyaml.WithExcerpts(false))))
	require.NoError(t, err)
	require.Len(t, hidden.Files(), 1)

	// A Source that hides its excerpts leaves the lines of the file out,
	// so the view does not hold any rows.
	view := requirePlanDiff(t, hidden.Files()[0], 3)
	assert.Equal(t, 0, view.Count())
	assert.Empty(t, p.Print(view))
}

func TestPlanFile_Diff_Context(t *testing.T) {
	t.Parallel()

	plan := planOf(t, cafeOptions(), map[string]string{"hours.yaml": hoursDoc})
	require.Len(t, plan.Files(), 1)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	got, err := plan.Files()[0].Diff(ctx, 3)
	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, got)
}

func TestPlanFile_Stats(t *testing.T) {
	t.Parallel()

	files := map[string]string{"hours.yaml": hoursDoc}

	tcs := map[string]struct {
		opts []niceyaml.SourceOption
	}{
		"excerpts shown": {},
		"excerpts hidden": {
			opts: []niceyaml.SourceOption{niceyaml.WithExcerpts(false)},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			plan, err := newCafeRegistry(t).PlanMigration(t.Context(),
				configFS(files, input.WithSourceOptions(tc.opts...)))
			require.NoError(t, err)
			require.Len(t, plan.Files(), 1)

			got, err := plan.Files()[0].Stats(t.Context())
			require.NoError(t, err)
			assert.Equal(t, diff.Stats{Added: 3, Removed: 3}, got)
		})
	}
}

func TestPlanFile_Stats_Context(t *testing.T) {
	t.Parallel()

	plan := planOf(t, cafeOptions(), map[string]string{"hours.yaml": hoursDoc})
	require.Len(t, plan.Files(), 1)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	got, err := plan.Files()[0].Stats(ctx)
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, diff.Stats{}, got)
}

// requirePlanDiff returns the view that [manifest.PlanFile.Diff] returns
// for f with the context of t, and fails t when Diff returns an error.
func requirePlanDiff(t *testing.T, f *manifest.PlanFile, lines int) *line.View {
	t.Helper()

	view, err := f.Diff(t.Context(), lines)
	require.NoError(t, err)

	return view
}

func TestPlanFile_Removals(t *testing.T) {
	t.Parallel()

	plan := planOf(t, drinkOptions(false), map[string]string{"drink.yaml": colorDrinkDoc},
		manifest.WithWarningsAsErrors(true), manifest.WithWarningFilter(func(*manifest.Problem) bool { return false }))
	require.Len(t, plan.Files(), 1)

	removals := plan.Files()[0].Removals()
	require.ErrorIs(t, removals, manifest.ErrRemoved)
	assert.Equal(t, stringtest.JoinLF(
		`config/drink.yaml:6:3: warning: $.spec.color~: cafe.jacobcolvin.com/v1 ignores field "color"`,
		"`-- menu colors moved to the theme of the Cafe",
		"",
		"   4 |   name: kaffe",
		"   5 | spec:",
		"   6 |   color: red",
		"     |   ^^^^^",
	), niceyaml.FormatError(removals))

	var w *manifest.Problem

	require.ErrorAs(t, removals, &w)
	assert.Equal(t, "Drink", w.Kind)

	// A Set that drops an entry of a mapping removes it, as a Remove does.
	dropped := planOf(t, seatOptions(dropMotto), map[string]string{"cafe.yaml": seatedDoc})
	require.Len(t, dropped.Files(), 1)
	require.ErrorIs(t, dropped.Files()[0].Removals(), manifest.ErrRemoved)

	assert.NoError(t, planOf(t, cafeOptions(), map[string]string{"hours.yaml": hoursDoc}).Files()[0].Removals())
}

func TestPlanFile_Documents(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		opts  []manifest.RegistryOption
		files map[string]string
		want  []manifest.PlanDocument
	}{
		"removal and a document that fails to route": {
			opts: drinkOptions(false),
			files: map[string]string{"drink.yaml": colorDrinkDoc + stringtest.LinesLF(
				"---",
				"apiVersion: cafe.jacobcolvin.com/v9",
				"kind: Drink",
				"---",
				"apiVersion: cafe.jacobcolvin.com/v1beta1",
				"kind: Drink",
			)},
			want: []manifest.PlanDocument{
				{
					Kind: "Drink",
					From: "cafe.jacobcolvin.com/v1beta1",
					To:   "cafe.jacobcolvin.com/v1",
					Removals: []edit.Removal{{
						Reason: "menu colors moved to the theme of the Cafe",
						Label:  "cafe.jacobcolvin.com/v1",
						Key:    "color",
						Path:   paths.MustParse("$.spec.color~"),
						Range:  position.NewRange(position.New(5, 2), position.New(5, 7)),
					}},
				},
				{
					Kind:  "Drink",
					From:  "cafe.jacobcolvin.com/v1beta1",
					To:    "cafe.jacobcolvin.com/v1",
					Index: 2,
				},
			},
		},
		"name and the unversioned layout": {
			opts:  adoptOptions(),
			files: map[string]string{"cafe.yaml": stringtest.LinesLF("name: yamull", "seats: 40")},
			want: []manifest.PlanDocument{
				{Kind: "Cafe", Name: "yamull", To: "cafe.jacobcolvin.com/v1"},
			},
		},
		"version names without a group": {
			// The header names the versions as "version 1" and "version
			// 2".
			opts:  configOptions(),
			files: map[string]string{"config.yaml": stringtest.LinesLF("version: 1", "port: 80")},
			want:  []manifest.PlanDocument{{Kind: "Config", From: "1", To: "2"}},
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			plan := planOf(t, tc.opts, tc.files)
			require.Len(t, plan.Files(), 1)
			assert.Equal(t, tc.want, plan.Files()[0].Documents())
		})
	}
}

func TestPlanFile_Documents_Copy(t *testing.T) {
	t.Parallel()

	plan := planOf(t, drinkOptions(false), map[string]string{"drink.yaml": colorDrinkDoc})
	require.Len(t, plan.Files(), 1)

	f := plan.Files()[0]
	docs := f.Documents()
	require.Len(t, docs, 1)
	require.Len(t, docs[0].Removals, 1)

	// The plan keeps its documents when a caller changes the slice or the
	// removals of a document.
	docs[0].Kind = "Other"
	docs[0].Removals[0].Reason = "changed"

	assert.Equal(t, "Drink", f.Documents()[0].Kind)
	assert.Equal(t, "menu colors moved to the theme of the Cafe", f.Documents()[0].Removals[0].Reason)
}

func TestPlanDocument_String(t *testing.T) {
	t.Parallel()

	tcs := map[string]struct {
		doc  manifest.PlanDocument
		want string
	}{
		"kind": {
			doc:  manifest.PlanDocument{Kind: "Hours", Index: 1},
			want: "Hours",
		},
		"kind and name": {
			doc:  manifest.PlanDocument{Kind: "Hours", Name: "weekday"},
			want: `Hours "weekday"`,
		},
		"name with control characters": {
			doc:  manifest.PlanDocument{Kind: "Hours", Name: "week\x1b[2J\nday"},
			want: `Hours "week\x1b[2J\nday"`,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, tc.doc.String())
		})
	}
}

func TestPlanFile_Header(t *testing.T) {
	t.Parallel()

	remove := func(_ context.Context, n *edit.Node) error {
		return n.Remove(edit.WithReason("notes moved\n\x1b[1mto the menu"))
	}

	// A directory walk takes names from disk, so the name of a file can
	// hold control characters.
	plan := planOf(t, []manifest.RegistryOption{
		manifest.WithAppName("cafe"),
		manifest.WithKinds(manifest.NewKind[map[string]any]("Drink",
			manifest.Version("v1"),
			manifest.Version("v2", manifest.Migrate(spec.Child("note"), remove)),
		)),
	}, map[string]string{
		"a\x1b[2J\nb\t.yaml": stringtest.LinesLF(
			"apiVersion: v1",
			"kind: Drink",
			"spec:",
			"  note: hot",
			"---",
			"apiVersion: v9",
			"kind: Drink",
		),
		"c\x1b[1m\rz.yaml": "spec: [\n",
	})

	require.Len(t, plan.Files(), 1)
	assert.Equal(t, stringtest.JoinLF(
		"config/a␛[2J␊b    .yaml: document 1: Drink from v1 to v2",
		"  removes $.spec.note: notes moved␊␛[1mto the menu",
		"config/a␛[2J␊b    .yaml: 1 document not migrated",
	), plan.Files()[0].Header())
	assert.Equal(t, "config/a\x1b[2J\nb\t.yaml", plan.Files()[0].Source().Name())

	// Blocked keeps each name as the input gives it.
	assert.Equal(t, []string{"config/c\x1b[1m\rz.yaml"}, plan.Blocked())
	require.Len(t, plan.Sources(), 2)
	assert.Equal(t, plan.Blocked()[0], plan.Sources()[1].Name())
}

func TestPlanFile_After(t *testing.T) {
	t.Parallel()

	reg := manifest.MustNewRegistry(drinkOptions(false)...)
	files := map[string]string{"drink.yaml": drinkDoc + stringtest.LinesLF("  color: red", "  size: S")}

	tcs := map[string]struct {
		// In returns the input of files and the name that messages give
		// the file.
		in func(t *testing.T) (input.Input, string)
		// Hint reports whether the removal carries the migrate hint.
		hint bool
	}{
		"file of a file system": {
			in: func(*testing.T) (input.Input, string) {
				return configFS(files), "config/drink.yaml"
			},
		},
		"file of a directory": {
			in: func(t *testing.T) (input.Input, string) {
				t.Helper()

				config := filepath.Join(t.TempDir(), "config")
				yamltest.WriteFiles(t, config, files)

				return input.Path(config), filepath.Join(config, "drink.yaml")
			},
			hint: true,
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			in, file := tc.in(t)

			plan, err := reg.PlanMigration(t.Context(), in)
			require.NoError(t, err)
			require.Len(t, plan.Files(), 1)
			requireReloads(t, reg, plan, nil)

			f := plan.Files()[0]
			assert.Equal(t, file, f.Source().Name())
			assert.Equal(t, stringtest.LinesLF(
				"apiVersion: cafe.jacobcolvin.com/v1",
				"kind: Drink",
				"metadata:",
				"  name: kaffe",
				"spec:",
				"  size: small",
			), f.After())

			removals := niceyaml.FormatError(f.Removals())
			if tc.hint {
				assert.Contains(t, removals, migrateHint)
			} else {
				assert.NotContains(t, removals, migrateHint)
			}
		})
	}
}

func TestPlanFile_After_CommentsBetweenDocuments(t *testing.T) {
	t.Parallel()

	// Each file holds documents of [configOptions], whose version 2
	// renames port to listen. The plan keeps the comment lines before a
	// "---" header in place, whichever of the documents around them
	// migrates. It writes them only once.
	tcs := map[string]struct {
		text string
		want string
	}{
		"document before the comments migrates": {
			text: stringtest.LinesLF("version: 1", "port: 1", "# tail", "---", "version: 2", "listen: 2"),
			want: stringtest.LinesLF("version: 2", "listen: 1", "# tail", "---", "version: 2", "listen: 2"),
		},
		"document after the comments migrates": {
			text: stringtest.LinesLF("version: 2", "listen: 1", "# tail", "---", "version: 1", "port: 2"),
			want: stringtest.LinesLF("version: 2", "listen: 1", "# tail", "---", "version: 2", "listen: 2"),
		},
		"documents on both sides of the comments migrate": {
			text: stringtest.LinesLF("version: 1", "port: 1", "# tail", "---", "version: 1", "port: 2", "# end"),
			want: stringtest.LinesLF("version: 2", "listen: 1", "# tail", "---", "version: 2", "listen: 2", "# end"),
		},
		"document between two that migrate keeps its text": {
			text: stringtest.LinesLF(
				"# top",
				"---",
				"version: 1",
				"port: 1",
				"# tail",
				"",
				"# more",
				"--- # header",
				"version: 2",
				"listen: 2",
				"# between",
				"---",
				"version: 1",
				"port: 3",
			),
			want: stringtest.LinesLF(
				"# top",
				"---",
				"version: 2",
				"listen: 1",
				"# tail",
				"",
				"# more",
				"--- # header",
				"version: 2",
				"listen: 2",
				"# between",
				"---",
				"version: 2",
				"listen: 3",
			),
		},
		"comments after a document end marker": {
			text: stringtest.LinesLF("version: 1", "port: 1", "...", "# tail", "---", "version: 1", "port: 2"),
			want: stringtest.LinesLF("version: 2", "listen: 1", "...", "# tail", "---", "version: 2", "listen: 2"),
		},
		"byte order mark at the start of a file that migrates": {
			// The plan keeps the mark where the user wrote it.
			text: stringtest.LinesLF("\ufeffversion: 1", "port: 1"),
			want: stringtest.LinesLF("\ufeffversion: 2", "listen: 1"),
		},
		"byte order mark before the header of the document that migrates": {
			text: stringtest.LinesLF("version: 2", "listen: 1", "# tail", "\ufeff---", "version: 1", "port: 2"),
			want: stringtest.LinesLF("version: 2", "listen: 1", "# tail", "\ufeff---", "version: 2", "listen: 2"),
		},
	}

	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			plan := planOf(t, configOptions(), map[string]string{"config.yaml": tc.text})
			require.NoError(t, plan.Err())
			assert.Equal(t, []string{tc.want}, afters(plan))
		})
	}
}

// configOptions returns the options of a registry of one kind, Config,
// whose documents write a version field alone, followed by extra. Version
// 2 renames port to listen.
func configOptions(extra ...manifest.RegistryOption) []manifest.RegistryOption {
	return append([]manifest.RegistryOption{
		manifest.WithVersionOnly(paths.Doc().Child("version")),
		manifest.WithKinds(manifest.NewKind[map[string]any]("Config",
			manifest.Version("1"),
			manifest.Version("2", manifest.Migrate(paths.Doc().Child("port"), rename("listen"))),
		)),
	}, extra...)
}

// reviewOptions returns the options of a registry of one kind, Config,
// whose documents write a version field alone. Version 2 renames port to
// listen, removes debug, and doubles each host. Its schema refuses a
// document that still writes port.
func reviewOptions() []manifest.RegistryOption {
	// The edits name themselves, and double takes its title from the host
	// that it reads.
	listen := func(_ context.Context, n *edit.Node) error {
		n.SetEditTitle("Rename port to listen")
		n.SetEditReason("2 reads the port from listen")

		return n.SetKey("listen")
	}

	remove := func(_ context.Context, n *edit.Node) error {
		n.SetEditTitle("Remove " + n.Key())
		n.SetEditReason("2 logs through the flag")

		return n.Remove()
	}

	double := func(ctx context.Context, n *edit.Node) error {
		host, _ := n.Scalar()
		n.SetEditTitle("Double " + host)

		return n.Set(ctx, host+host)
	}

	return []manifest.RegistryOption{
		manifest.WithVersionOnly(paths.Doc().Child("version")),
		manifest.WithKinds(manifest.NewKind[map[string]any]("Config",
			manifest.Version("1"),
			manifest.Version("2",
				manifest.Schema(schema.Embedded([]byte(`{"not": {"required": ["port"]}}`))),
				manifest.Migrate(paths.Doc().Child("port"), listen),
				manifest.Migrate(paths.Doc().Child("debug"), remove),
				manifest.Migrate(paths.MustParse("$.hosts[*]"), double),
				manifest.Migrate(paths.Doc().Child("absent"), remove),
			),
		)),
	}
}

// reviewDoc is a document of version 1 that each edit of [reviewOptions]
// edits.
const reviewDoc = "version: \"1\"\nport: 80\ndebug: true\nhosts: [a, b, c]\n"

// editID returns the ID of edit i of version 2 of Config.
func editID(i int) manifest.EditID {
	return manifest.EditID{Kind: "Config", Version: "2", Edit: i}
}

func TestPlan_Edits(t *testing.T) {
	t.Parallel()

	plan := planOf(t, reviewOptions(), map[string]string{"a.yaml": reviewDoc, "b.yaml": "version: \"2\"\n"})
	require.NoError(t, plan.Err())

	edits := plan.Edits()
	require.Len(t, edits, 4)

	// An edit holds the title and the reason that its calls give it. The
	// last call names the edit, and an edit without a call holds neither.
	titles := make([]string, 0, len(edits))
	for _, s := range edits {
		assert.Equal(t, "config/a.yaml", s.File)
		assert.Equal(t, 0, s.Document)
		assert.Equal(t, "Config", s.ID.Kind)
		assert.False(t, s.Skipped)
		assert.Empty(t, s.Without)

		titles = append(titles, s.Title+": "+s.Reason)
	}

	assert.Equal(t, []string{
		"Rename port to listen: 2 reads the port from listen",
		"Remove debug: 2 logs through the flag",
		"Double c: ",
		": ",
	}, titles)
	assert.Equal(t, []manifest.EditID{editID(1), editID(2), editID(3), editID(4)}, []manifest.EditID{
		edits[0].ID, edits[1].ID, edits[2].ID, edits[3].ID,
	})

	// Each edit holds the text of the document around it, so the text
	// after one edit is the text before the next.
	assert.Equal(t, reviewDoc, edits[0].Before)
	assert.Equal(t, "version: \"1\"\nlisten: 80\ndebug: true\nhosts: [a, b, c]\n", edits[0].After)
	assert.Equal(t, edits[0].After, edits[1].Before)
	assert.Equal(t, edits[1].After, edits[2].Before)
	assert.Equal(t, "version: \"1\"\nlisten: 80\nhosts: [aa, bb, cc]\n", edits[2].After)
	assert.Equal(t, edits[2].After, edits[3].After)
	assert.Empty(t, edits[3].Ops)

	// The Ops of an edit name what its calls did, with the index of each
	// place. An Op holds the reason of its own call alone.
	require.Len(t, edits[0].Ops, 1)
	assert.Equal(t, edit.OpRename, edits[0].Ops[0].Kind)
	assert.Equal(t, "$.port", edits[0].Ops[0].From.String())
	assert.Equal(t, "$.listen", edits[0].Ops[0].To.String())
	assert.Empty(t, edits[0].Ops[0].Reason)
	assert.Equal(t, "version 2", edits[0].Label)

	// An edit holds each place that its path selected, with the path of
	// the place before the edit and after it.
	require.Len(t, edits[0].Places, 1)
	assert.Equal(t, "$.port", edits[0].Places[0].Before.String())
	assert.Equal(t, "$.listen", edits[0].Places[0].After.String())
	require.Len(t, edits[2].Places, 3)

	require.Len(t, edits[2].Ops, 3)
	assert.Equal(t, 2, edits[2].Ops[2].Place)
	assert.Equal(t, "$.hosts[*]", edits[2].Path.String())

	// The reason of an edit is the reason of the value that it removes.
	docs := plan.Files()[0].Documents()
	require.Len(t, docs, 1)
	require.Len(t, docs[0].Removals, 1)
	assert.Equal(t, "2 logs through the flag", docs[0].Removals[0].Reason)

	// The slice belongs to the caller.
	edits[0].Title = "changed"
	assert.Equal(t, "Rename port to listen", plan.Edits()[0].Title)
}

func TestPlan_Edits_Problem(t *testing.T) {
	t.Parallel()

	// The rename fails on a document that holds the new key already. The
	// plan reports the edit with its problem, and it does not hold the
	// edits after it.
	text := "version: \"1\"\nport: 80\nlisten: 81\ndebug: true\n"
	reg := manifest.MustNewRegistry(reviewOptions()...)

	plan, err := reg.PlanMigration(t.Context(), configFS(map[string]string{"a.yaml": text}))
	require.Error(t, err)
	require.NotNil(t, plan)

	edits := plan.Edits()
	require.Len(t, edits, 1)
	require.Error(t, edits[0].Err)
	assert.Equal(t, "Rename port to listen", edits[0].Title)
	assert.Equal(t, "2 reads the port from listen", edits[0].Reason)
	assert.Equal(t, text, edits[0].Before)
	assert.Equal(t, text, edits[0].After)
	assert.Empty(t, edits[0].Ops)

	// A plan without the edit runs the edits after it. The schema of the
	// version still refuses the document, which writes port.
	plan, err = reg.PlanMigration(t.Context(), configFS(map[string]string{"a.yaml": text}),
		manifest.WithSkips(manifest.Skip{File: "config/a.yaml", Edit: editID(1)}))
	require.Error(t, err)
	require.NotNil(t, plan)
	require.Len(t, plan.Edits(), 4)
	require.NoError(t, plan.Edits()[1].Err)

	// An edit that the plan leaves out does not run, so the plan does not
	// hold its title or its problem.
	assert.Empty(t, plan.Edits()[0].Title)
	assert.Empty(t, plan.Edits()[0].Reason)
	require.NoError(t, plan.Edits()[0].Err)
}
